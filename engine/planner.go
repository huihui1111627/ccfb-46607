package engine

import (
	"fmt"
	"sort"
	"strings"
)

// AggSpec 一个需要计算的聚合函数
type AggSpec struct {
	Text string // 规范文本, 如 COUNT(*) / AVG(year)
	Func string
	Col  string
	Star bool
}

// Instance 展开后的一个分组组合(书写几次就有几个实例)
type Instance struct {
	Cols []string // 去重后的分组列(书写顺序)
	Gid  uint64   // 按位编码: Universe 中不在本组合的列对应 bit 为 1
}

func (in *Instance) hasCol(c string) bool {
	for _, x := range in.Cols {
		if x == c {
			return true
		}
	}
	return false
}

// Unit 计算单元: 闭包相同的组合合并为一个单元, 只算一次
type Unit struct {
	Cols  []string // 闭包列(表列顺序)
	Insts []int    // 属于本单元的实例下标
}

// UnitRt 链上的一个粒度(运行时带统计)
type UnitRt struct {
	Unit      *Unit
	PrefixLen int // 本粒度在排序键上的前缀长度
	RowsIn    int // 本步处理的行数(第 0 级是原始行, 之后是上一级的分组数)
	GroupsOut int // 本步输出的分组数
}

// Chain 一条链: 链上所有粒度共享同一个排序
type Chain struct {
	Key        []string // 排序键(每个粒度的闭包都是它的前缀)
	KeyIdx     []int
	Units      []*UnitRt // 从细到粗
	RowsSorted int
}

// Plan 执行计划
type Plan struct {
	Q         *Query
	Universe  []string // 所有组合出现过的分组列(首次出现顺序)
	Upos      map[string]int
	Instances []Instance
	Units     []*Unit
	Aggs      []AggSpec
	Chains    []*Chain
	Dest      []string // 每个实例的去向
	Notes     []string
}

func dedupeCols(cols []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range cols {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

func setKey(cols []string) string {
	s := append([]string{}, cols...)
	sort.Strings(s)
	return strings.Join(s, "\x01")
}

func setEq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]bool{}
	for _, x := range a {
		m[x] = true
	}
	for _, x := range b {
		if !m[x] {
			return false
		}
	}
	return true
}

func properSuperset(a, b []string) bool {
	if len(a) <= len(b) {
		return false
	}
	m := map[string]bool{}
	for _, x := range a {
		m[x] = true
	}
	for _, x := range b {
		if !m[x] {
			return false
		}
	}
	return true
}

// expandSets 展开 ROLLUP / CUBE / GROUPING SETS / 显式组合, 保留重复
func expandSets(items []GroupItem) [][]string {
	var sets [][]string
	var rec func(items []GroupItem)
	rec = func(items []GroupItem) {
		for _, it := range items {
			switch it.Kind {
			case GExplicit:
				sets = append(sets, dedupeCols(it.Cols))
			case GRollup:
				for i := len(it.Cols); i >= 0; i-- {
					sets = append(sets, dedupeCols(it.Cols[:i]))
				}
			case GCube:
				n := len(it.Cols)
				for size := n; size >= 0; size-- {
					var comb func(start, left int, acc []string)
					comb = func(start, left int, acc []string) {
						if left == 0 {
							sets = append(sets, dedupeCols(acc))
							return
						}
						for i := start; i <= n-left; i++ {
							comb(i+1, left-1, append(append([]string{}, acc...), it.Cols[i]))
						}
					}
					comb(0, size, nil)
				}
			case GSets:
				rec(it.Items)
			}
		}
	}
	rec(items)
	return sets
}

// BuildPlan 解析后的查询 -> 执行计划
func BuildPlan(q *Query) (*Plan, error) {
	p := &Plan{Q: q, Upos: map[string]int{}}

	// 1. 展开全部分组组合(保留重复)
	sets := expandSets(q.Groups)
	if len(sets) == 0 {
		return nil, fmt.Errorf("分组组合为空")
	}
	for _, s := range sets {
		for _, c := range s {
			if _, ok := ColIdx[c]; !ok {
				return nil, fmt.Errorf("未知列 %q", c)
			}
		}
	}

	// 2. Universe 与每个实例的 gid
	seen := map[string]bool{}
	for _, s := range sets {
		for _, c := range s {
			if !seen[c] {
				seen[c] = true
				p.Upos[c] = len(p.Universe)
				p.Universe = append(p.Universe, c)
			}
		}
	}
	for _, s := range sets {
		in := map[string]bool{}
		for _, c := range s {
			in[c] = true
		}
		var gid uint64
		for i, c := range p.Universe {
			if !in[c] {
				gid |= 1 << uint(i)
			}
		}
		p.Instances = append(p.Instances, Instance{Cols: s, Gid: gid})
	}
	dupCnt := map[string]int{}
	for _, s := range sets {
		dupCnt[setKey(s)]++
	}
	for _, s := range sets {
		k := setKey(s)
		if dupCnt[k] > 1 {
			p.Notes = append(p.Notes, fmt.Sprintf("组合 (%s) 书写了 %d 次: 计算一次, 输出 %d 份", strings.Join(s, ", "), dupCnt[k], dupCnt[k]))
			dupCnt[k] = 0 // 只记一次
		}
	}

	// 3. 函数依赖化简 + 按闭包合并计算单元
	unitOf := map[string]int{}
	normNoted := map[string]bool{}
	for i, s := range sets {
		cl := Closure(s)
		k := setKey(cl)
		ui, ok := unitOf[k]
		if !ok {
			ui = len(p.Units)
			unitOf[k] = ui
			p.Units = append(p.Units, &Unit{Cols: cl})
		}
		p.Units[ui].Insts = append(p.Units[ui].Insts, i)
		if n := Normalize(s); len(n) < len(s) && !normNoted[k] {
			normNoted[k] = true
			p.Notes = append(p.Notes, fmt.Sprintf("组合 (%s) 利用从属关系化简: 按 (%s) 计算, 其余列由依赖直接得出",
				strings.Join(s, ", "), strings.Join(n, ", ")))
		}
	}

	// 4. 最小链覆盖: 闭包有包含关系的才能共用一次排序, 链数 = 最少排序次数
	n := len(p.Units)
	adj := make([][]int, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if i != j && properSuperset(p.Units[i].Cols, p.Units[j].Cols) {
				adj[i] = append(adj[i], j)
			}
		}
	}
	matchR := make([]int, n)
	for i := range matchR {
		matchR[i] = -1
	}
	var try func(u int, vis []bool) bool
	try = func(u int, vis []bool) bool {
		for _, v := range adj[u] {
			if vis[v] {
				continue
			}
			vis[v] = true
			if matchR[v] == -1 || try(matchR[v], vis) {
				matchR[v] = u
				return true
			}
		}
		return false
	}
	for u := 0; u < n; u++ {
		try(u, make([]bool, n))
	}
	next := make([]int, n)
	prev := make([]int, n)
	for i := range next {
		next[i], prev[i] = -1, -1
	}
	for v, u := range matchR {
		if u != -1 {
			next[u] = v
			prev[v] = u
		}
	}
	var chains [][]int
	for i := 0; i < n; i++ {
		if prev[i] == -1 {
			var ch []int
			for x := i; x != -1; x = next[x] {
				ch = append(ch, x)
			}
			chains = append(chains, ch)
		}
	}
	sort.Slice(chains, func(a, b int) bool {
		la, lb := len(p.Units[chains[a][0]].Cols), len(p.Units[chains[b][0]].Cols)
		if la != lb {
			return la > lb
		}
		return setKey(p.Units[chains[a][0]].Cols) < setKey(p.Units[chains[b][0]].Cols)
	})

	// 5. 每条链构造排序键: 最粗粒度的列在前, 保证每个闭包都是前缀
	for ci, ch := range chains {
		c := &Chain{}
		inKey := map[string]bool{}
		for li := len(ch) - 1; li >= 0; li-- {
			for _, col := range p.Units[ch[li]].Cols {
				if !inKey[col] {
					inKey[col] = true
					c.Key = append(c.Key, col)
					c.KeyIdx = append(c.KeyIdx, ColIdx[col])
				}
			}
		}
		for _, ui := range ch {
			c.Units = append(c.Units, &UnitRt{Unit: p.Units[ui], PrefixLen: len(p.Units[ui].Cols)})
		}
		p.Chains = append(p.Chains, c)
		p.Notes = append(p.Notes, fmt.Sprintf("链 %d: 排序键 (%s), 排一次序级联计算 %d 个粒度",
			ci+1, strings.Join(c.Key, ", "), len(ch)))
	}
	p.Notes = append([]string{
		fmt.Sprintf("共 %d 个分组组合, 合并为 %d 个计算单元, 最少需要 %d 次排序(当前 %d 条链)",
			len(sets), len(p.Units), len(chains), len(p.Chains)),
	}, p.Notes...)

	// 6. 收集聚合函数(SELECT / HAVING / ORDER BY 里出现的都算)
	aggSeen := map[string]bool{}
	addAgg := func(name string, args []string, star bool) error {
		sp := AggSpec{Func: name, Star: star}
		if star {
			sp.Text = name + "(*)"
		} else {
			col := args[0]
			ci, ok := ColIdx[col]
			if !ok {
				return fmt.Errorf("未知列 %q", col)
			}
			if (name == "SUM" || name == "AVG") && !Columns[ci].Num {
				return fmt.Errorf("%s 只能用于数值列, %q 是文本列", name, col)
			}
			sp.Col = col
			sp.Text = name + "(" + col + ")"
		}
		if !aggSeen[sp.Text] {
			aggSeen[sp.Text] = true
			p.Aggs = append(p.Aggs, sp)
		}
		return nil
	}
	for _, it := range q.Items {
		if it.Kind == SelAgg {
			if err := addAgg(it.Name, it.Args, it.Star); err != nil {
				return nil, err
			}
		}
	}
	collect := func(e Expr) error {
		var err error
		WalkExpr(e, func(x Expr) {
			fe, ok := x.(*FuncExpr)
			if !ok {
				return
			}
			switch {
			case isAggName(fe.Name):
				if e2 := addAgg(fe.Name, fe.Args, fe.Star); e2 != nil && err == nil {
					err = e2
				}
			case fe.Name == "GROUPING" || fe.Name == "GROUPING_ID":
				for _, a := range fe.Args {
					if !seen[a] && err == nil {
						err = fmt.Errorf("%s 的列 %q 不在分组列中", fe.Name, a)
					}
				}
			}
		})
		return err
	}
	if q.Having != nil {
		if err := collect(q.Having); err != nil {
			return nil, err
		}
	}
	for _, oi := range q.Order {
		if err := collect(oi.E); err != nil {
			return nil, err
		}
	}

	// 7. 校验 SELECT 项与表达式里的列引用
	aliases := map[string]bool{}
	for _, it := range q.Items {
		if it.Alias != "" {
			if aliases[it.Alias] {
				return nil, fmt.Errorf("别名 %q 重复", it.Alias)
			}
			aliases[it.Alias] = true
		}
		switch it.Kind {
		case SelCol:
			if !seen[it.Col] {
				return nil, fmt.Errorf("SELECT 的列 %q 不在分组列中", it.Col)
			}
		case SelFunc:
			for _, a := range it.Args {
				if !seen[a] {
					return nil, fmt.Errorf("%s 的列 %q 不在分组列中", it.Name, a)
				}
			}
		}
	}
	checkRefs := func(e Expr) error {
		var err error
		WalkExpr(e, func(x Expr) {
			if ce, ok := x.(*ColExpr); ok {
				if !seen[ce.Name] && !aliases[ce.Name] && err == nil {
					err = fmt.Errorf("表达式中的 %q 既不是分组列也不是别名", ce.Name)
				}
			}
		})
		return err
	}
	if q.Having != nil {
		if err := checkRefs(q.Having); err != nil {
			return nil, err
		}
	}
	for _, oi := range q.Order {
		if err := checkRefs(oi.E); err != nil {
			return nil, err
		}
	}

	// 8. 路由: 每个实例按 DELIVER 子句决定去向
	for _, dl := range q.Delivers {
		for _, c := range dl.Cols {
			if _, ok := ColIdx[c]; !ok {
				return nil, fmt.Errorf("DELIVER 中的未知列 %q", c)
			}
		}
	}
	p.Dest = make([]string, len(p.Instances))
	for i, inst := range p.Instances {
		d := "default"
		for _, dl := range q.Delivers {
			if setEq(dl.Cols, inst.Cols) {
				d = dl.Dest
				break
			}
		}
		p.Dest[i] = d
	}
	return p, nil
}
