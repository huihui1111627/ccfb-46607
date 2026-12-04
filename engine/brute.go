package engine

import "strings"

// Brute 暴力对照: 每个分组组合实例单独对全量数据跑一遍哈希分组,
// 不知道任何从属关系, 不做任何共享。返回 (路由后结果, 处理行次)。
func Brute(p *Plan, recs []Rec) (map[string][]OutRow, int64) {
	var rows []OutRow
	var visits int64
	for instIdx, inst := range p.Instances {
		type grp struct {
			vals []Value
			st   []aState
		}
		m := map[string]*grp{}
		var order []*grp
		for i := range recs {
			r := &recs[i]
			var sb strings.Builder
			var vals []Value
			for _, col := range inst.Cols {
				v := r.Get(ColIdx[col])
				vals = append(vals, v)
				sb.WriteString(v.Serial())
				sb.WriteByte(1)
			}
			k := sb.String()
			g := m[k]
			if g == nil {
				g = &grp{vals: vals, st: make([]aState, len(p.Aggs))}
				m[k] = g
				order = append(order, g)
			}
			for j, sp := range p.Aggs {
				var v Value
				if !sp.Star {
					v = r.Get(ColIdx[sp.Col])
				}
				g.st[j].update(sp, v)
			}
		}
		visits += int64(len(recs))
		for _, g := range order {
			vals := make([]Value, len(p.Universe))
			for ui, col := range p.Universe {
				for ci, cc := range inst.Cols {
					if cc == col {
						vals[ui] = g.vals[ci]
						break
					}
				}
			}
			aggs := make([]Value, len(p.Aggs))
			for j, sp := range p.Aggs {
				aggs[j] = g.st[j].value(sp)
			}
			rows = append(rows, OutRow{Inst: instIdx, Vals: vals, Gid: inst.Gid, Aggs: aggs})
		}
	}
	return postProcess(p, rows), visits
}
