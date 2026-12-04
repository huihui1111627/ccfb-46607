package engine

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// OutRow 一行汇总结果
type OutRow struct {
	Inst int     // 来自哪个分组组合实例
	Vals []Value // 按 Universe 排列的分组列值(被汇总掉的列为 NULL)
	Gid  uint64  // 按位编码的分组标识
	Aggs []Value // 聚合结果, 与 Plan.Aggs 对齐
}

func (r *OutRow) Serial(p *Plan) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "#%d gid=%d|", r.Inst, r.Gid)
	for _, v := range r.Vals {
		sb.WriteString(v.Serial())
		sb.WriteByte('|')
	}
	for _, v := range r.Aggs {
		sb.WriteString(v.Serial())
		sb.WriteByte('|')
	}
	return sb.String()
}

// Stats 执行统计
type Stats struct {
	RowsTotal   int
	Sorts       int
	RowsScanned int64 // 各链各层处理行次合计
	ElapsedMs   float64
}

// Result 执行结果
type Result struct {
	Plan    *Plan
	Outputs map[string][]OutRow
	Stats   Stats
}

// aState 单个聚合函数的累计状态(可合并, 支持级联上卷)
type aState struct {
	cnt int64
	sum float64
	nn  int64
	min Value
	max Value
	has bool
}

func (s *aState) update(sp AggSpec, v Value) {
	if sp.Star {
		s.cnt++
		return
	}
	if v.IsNull() {
		return
	}
	switch sp.Func {
	case "COUNT":
		s.cnt++
	case "SUM", "AVG":
		s.sum += v.F
		s.nn++
	case "MIN":
		if !s.has || Compare(v, s.min) < 0 {
			s.min = v
		}
		s.has = true
	case "MAX":
		if !s.has || Compare(v, s.max) > 0 {
			s.max = v
		}
		s.has = true
	}
}

func (s *aState) merge(o *aState) {
	s.cnt += o.cnt
	s.sum += o.sum
	s.nn += o.nn
	if o.has {
		if !s.has || Compare(o.min, s.min) < 0 {
			s.min = o.min
		}
		if !s.has || Compare(o.max, s.max) > 0 {
			s.max = o.max
		}
		s.has = true
	}
}

func (s *aState) value(sp AggSpec) Value {
	switch sp.Func {
	case "COUNT":
		return NumV(float64(s.cnt))
	case "SUM":
		if s.nn == 0 {
			return NullV
		}
		return NumV(s.sum)
	case "AVG":
		if s.nn == 0 {
			return NullV
		}
		return NumV(s.sum / float64(s.nn))
	case "MIN":
		if !s.has {
			return NullV
		}
		return s.min
	case "MAX":
		if !s.has {
			return NullV
		}
		return s.max
	}
	return NullV
}

// acc 一个分组的累计器
type acc struct {
	key []Value
	st  []aState
}

func keyEq(a, b []Value) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if Compare(a[i], b[i]) != 0 {
			return false
		}
	}
	return true
}

// Execute 跑执行计划。注意: 会就地对 recs 排序。
func Execute(p *Plan, recs []Rec) *Result {
	t0 := time.Now()
	res := &Result{Plan: p, Outputs: map[string][]OutRow{}}
	var all []OutRow

	for _, ch := range p.Chains {
		keyIdx := ch.KeyIdx
		sort.Slice(recs, func(a, b int) bool {
			ra, rb := &recs[a], &recs[b]
			for _, ci := range keyIdx {
				if c := Compare(ra.Get(ci), rb.Get(ci)); c != 0 {
					return c < 0
				}
			}
			return false
		})
		ch.RowsSorted = len(recs)

		keyPos := map[string]int{}
		for i, c := range ch.Key {
			keyPos[c] = i
		}
		nLevels := len(ch.Units)
		curs := make([]*acc, nLevels)
		full := len(ch.Key)
		newAcc := func(key []Value) *acc {
			k := make([]Value, len(key))
			copy(k, key)
			return &acc{key: k, st: make([]aState, len(p.Aggs))}
		}

		var closeLevel func(l int)
		closeLevel = func(l int) {
			a := curs[l]
			curs[l] = nil
			ur := ch.Units[l]
			ur.GroupsOut++
			aggs := make([]Value, len(p.Aggs))
			for i, sp := range p.Aggs {
				aggs[i] = a.st[i].value(sp)
			}
			// 同一分组为本单元上的每个实例各发一行(重复组合各发一遍)
			for _, instIdx := range ur.Unit.Insts {
				inst := &p.Instances[instIdx]
				vals := make([]Value, len(p.Universe))
				for ui, col := range p.Universe {
					if inst.hasCol(col) {
						vals[ui] = a.key[keyPos[col]]
					}
				}
				all = append(all, OutRow{Inst: instIdx, Vals: vals, Gid: inst.Gid, Aggs: aggs})
			}
			// 上卷: 合并进下一级(更粗粒度)的累计器
			if l+1 < nLevels {
				pl := ch.Units[l+1]
				pkey := a.key[:pl.PrefixLen]
				if curs[l+1] == nil {
					curs[l+1] = newAcc(pkey)
				} else if !keyEq(curs[l+1].key, pkey) {
					closeLevel(l+1)
					curs[l+1] = newAcc(pkey)
				}
				for i := range curs[l+1].st {
					curs[l+1].st[i].merge(&a.st[i])
				}
				pl.RowsIn++
			}
		}

		for i := range recs {
			r := &recs[i]
			diff := curs[0] == nil
			if !diff {
				for j, ci := range keyIdx {
					if Compare(curs[0].key[j], r.Get(ci)) != 0 {
						diff = true
						break
					}
				}
			}
			if diff {
				if curs[0] != nil {
					closeLevel(0)
				}
				k := make([]Value, full)
				for j, ci := range keyIdx {
					k[j] = r.Get(ci)
				}
				curs[0] = &acc{key: k, st: make([]aState, len(p.Aggs))}
			}
			for j, sp := range p.Aggs {
				var v Value
				if !sp.Star {
					v = r.Get(ColIdx[sp.Col])
				}
				curs[0].st[j].update(sp, v)
			}
			ch.Units[0].RowsIn++
		}
		if curs[0] != nil {
			closeLevel(0)
		}
		// 收尾: 把还开着的更粗粒度逐级关掉(如全国合计)
		for l := 1; l < nLevels; l++ {
			if curs[l] != nil {
				closeLevel(l)
			}
		}
	}

	var scanned int64
	for _, ch := range p.Chains {
		for _, u := range ch.Units {
			scanned += int64(u.RowsIn)
		}
	}
	res.Outputs = postProcess(p, all)
	res.Stats = Stats{
		RowsTotal:   len(recs),
		Sorts:       len(p.Chains),
		RowsScanned: scanned,
		ElapsedMs:   float64(time.Since(t0).Microseconds()) / 1000,
	}
	return res
}

// rowCtx 为一行汇总结果构造表达式求值上下文
func (p *Plan) rowCtx(r *OutRow) *RowCtx {
	rc := &RowCtx{Upos: p.Upos, Vals: r.Vals, Gid: r.Gid, Named: map[string]Value{}}
	for i, sp := range p.Aggs {
		rc.Named[sp.Text] = r.Aggs[i]
	}
	for _, it := range p.Q.Items {
		if it.Alias == "" {
			continue
		}
		switch it.Kind {
		case SelAgg:
			rc.Named[it.Alias] = rc.Named[AggText(it.Name, it.Args, it.Star)]
		case SelCol:
			rc.Named[it.Alias] = r.Vals[p.Upos[it.Col]]
		case SelFunc:
			fe := &FuncExpr{Name: it.Name, Args: it.Args, Star: it.Star}
			rc.Named[it.Alias] = fe.Eval(rc)
		}
	}
	return rc
}

// postProcess HAVING 过滤 -> DELIVER 路由 -> ORDER BY 排序(引擎与暴力对照共用)
func postProcess(p *Plan, rows []OutRow) map[string][]OutRow {
	outs := map[string][]OutRow{}
	for i := range rows {
		r := rows[i]
		if p.Q.Having != nil && !p.Q.Having.Eval(p.rowCtx(&r)).Truthy() {
			continue
		}
		d := p.Dest[r.Inst]
		outs[d] = append(outs[d], r)
	}
	if len(p.Q.Order) > 0 {
		for d := range outs {
			rs := outs[d]
			type keyed struct {
				keys   []Value
				serial string
			}
			ks := make([]keyed, len(rs))
			for i := range rs {
				rc := p.rowCtx(&rs[i])
				var kv []Value
				for _, oi := range p.Q.Order {
					kv = append(kv, oi.E.Eval(rc))
				}
				ks[i] = keyed{keys: kv, serial: rs[i].Serial(p)}
			}
			idx := make([]int, len(rs))
			for i := range idx {
				idx[i] = i
			}
			sort.SliceStable(idx, func(a, b int) bool {
				ka, kb := ks[idx[a]], ks[idx[b]]
				for i, oi := range p.Q.Order {
					if c := Compare(ka.keys[i], kb.keys[i]); c != 0 {
						if oi.Desc {
							return c > 0
						}
						return c < 0
					}
				}
				return ka.serial < kb.serial // 确定性决胜
			})
			sorted := make([]OutRow, len(rs))
			for i, j := range idx {
				sorted[i] = rs[j]
			}
			outs[d] = sorted
		}
	}
	return outs
}
