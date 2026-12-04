package engine

import (
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

func mustPlan(t *testing.T, src string) *Plan {
	t.Helper()
	q, err := ParseQuery(src)
	if err != nil {
		t.Fatalf("解析失败: %v\n%s", err, src)
	}
	p, err := BuildPlan(q)
	if err != nil {
		t.Fatalf("计划失败: %v\n%s", err, src)
	}
	return p
}

// ---------------- 展开与 gid ----------------

func TestExpansionAndGid(t *testing.T) {
	p := mustPlan(t, `SELECT COUNT(*) AS n FROM dialect
		GROUP BY ROLLUP(province, city), CUBE(tone), GROUPING SETS ((county), ())`)
	// ROLLUP: (p,c) (p) () ; CUBE: (tone) () ; SETS: (county) ()  → 共 7 个实例
	if len(p.Instances) != 7 {
		t.Fatalf("实例数 = %d, 期望 7", len(p.Instances))
	}
	// Universe 首次出现顺序: province, city, tone, county
	wantU := []string{"province", "city", "tone", "county"}
	if strings.Join(p.Universe, ",") != strings.Join(wantU, ",") {
		t.Fatalf("Universe = %v", p.Universe)
	}
	// gid: bit i = 1 表示 Universe[i] 被汇总掉
	gids := map[string]uint64{}
	for _, in := range p.Instances {
		gids[setKey(in.Cols)] = in.Gid
	}
	if gids[setKey([]string{"province", "city"})] != 0b1100 {
		t.Fatalf("(province,city) gid = %b", gids[setKey([]string{"province", "city"})])
	}
	if gids[setKey([]string{"province"})] != 0b1110 {
		t.Fatalf("(province) gid = %b", gids[setKey([]string{"province"})])
	}
	if gids[setKey([]string{"tone"})] != 0b1011 {
		t.Fatalf("(tone) gid = %b", gids[setKey([]string{"tone"})])
	}
	if gids[setKey([]string{})] != 0b1111 {
		t.Fatalf("() gid = %b", gids[setKey([]string{})])
	}
	// () 出现 3 次, 结果必须出 3 份
	cnt := 0
	for _, in := range p.Instances {
		if len(in.Cols) == 0 {
			cnt++
		}
	}
	if cnt != 3 {
		t.Fatalf("() 实例数 = %d, 期望 3", cnt)
	}
}

// ---------------- 函数依赖化简 ----------------

func TestNormalizeClosure(t *testing.T) {
	if got := Normalize([]string{"county", "city"}); strings.Join(got, ",") != "county" {
		t.Fatalf("Normalize(county,city) = %v", got)
	}
	if got := Normalize([]string{"province", "township"}); strings.Join(got, ",") != "township" {
		t.Fatalf("Normalize(province,township) = %v", got)
	}
	if got := Closure([]string{"county"}); strings.Join(got, ",") != "province,city,county" {
		t.Fatalf("Closure(county) = %v", got)
	}
	if got := Normalize([]string{"tone", "county"}); strings.Join(got, ",") != "tone,county" {
		t.Fatalf("Normalize(tone,county) = %v", got)
	}
}

// ---------------- 最小链覆盖 ----------------

func TestChainCoverMinSorts(t *testing.T) {
	p := mustPlan(t, `SELECT COUNT(*) AS n FROM dialect
		GROUP BY ROLLUP(province, city, county), CUBE(tone, age_group)`)
	// 单元: {p,c,co} {p,c} {p} {} {tone,age} {tone} {age} 共 7 个
	if len(p.Units) != 7 {
		t.Fatalf("计算单元数 = %d, 期望 7", len(p.Units))
	}
	// 最小链覆盖 = 3: [{p,c,co},{p,c},{p},{}] [{tone,age},{tone}] [{age}] 或对称形态
	if len(p.Chains) != 3 {
		t.Fatalf("链数 = %d, 期望 3", len(p.Chains))
	}
	// 每条链上每个粒度的闭包必须是排序键前缀
	for _, ch := range p.Chains {
		for _, u := range ch.Units {
			if u.PrefixLen > len(ch.Key) {
				t.Fatalf("前缀长度越界")
			}
			pre := map[string]bool{}
			for _, c := range ch.Key[:u.PrefixLen] {
				pre[c] = true
			}
			for _, c := range u.Unit.Cols {
				if !pre[c] {
					t.Fatalf("粒度 %v 不是排序键 %v 的前缀", u.Unit.Cols, ch.Key)
				}
			}
		}
	}
}

// ---------------- GROUPING / GROUPING_ID 函数 ----------------

func TestGroupingFuncs(t *testing.T) {
	rc := &RowCtx{Upos: map[string]int{"province": 0, "city": 1}, Gid: 0b10}
	if v := (&FuncExpr{Name: "GROUPING", Args: []string{"city"}}).Eval(rc); v.F != 1 {
		t.Fatalf("GROUPING(city) = %v", v)
	}
	if v := (&FuncExpr{Name: "GROUPING", Args: []string{"province"}}).Eval(rc); v.F != 0 {
		t.Fatalf("GROUPING(province) = %v", v)
	}
	if v := (&FuncExpr{Name: "GROUPING_ID", Args: []string{"province", "city"}}).Eval(rc); v.F != 1 {
		t.Fatalf("GROUPING_ID(province,city) = %v", v)
	}
	if v := (&FuncExpr{Name: "GROUPING_ID", Args: []string{"city", "province"}}).Eval(rc); v.F != 2 {
		t.Fatalf("GROUPING_ID(city,province) = %v", v)
	}
}

// ---------------- 重复组合出两遍 ----------------

func TestDuplicateInstances(t *testing.T) {
	recs := Generate(20000, 7)
	p := mustPlan(t, `SELECT tone, COUNT(*) AS n FROM dialect GROUP BY (tone), (tone)`)
	if len(p.Instances) != 2 {
		t.Fatalf("实例数 = %d", len(p.Instances))
	}
	res := Execute(p, recs)
	distinct := map[string]bool{}
	for i := range recs {
		distinct[recs[i].Get(ColIdx["tone"]).Serial()] = true
	}
	got := len(res.Outputs["default"])
	if got != 2*len(distinct) {
		t.Fatalf("行数 = %d, 期望 2×%d", got, len(distinct))
	}
}

// ---------------- HAVING 只影响命中的粒度 + DELIVER 路由 ----------------

func TestHavingAndDeliver(t *testing.T) {
	recs := Generate(20000, 7)
	p := mustPlan(t, `SELECT province, COUNT(*) AS n FROM dialect
		GROUP BY ROLLUP(province), (tone)
		HAVING GROUPING(province) = 0
		DELIVER (province) TO prov`)
	res := Execute(p, recs)
	if len(res.Outputs) != 1 {
		t.Fatalf("输出去向数 = %d, 期望 1: %v", len(res.Outputs), res.Outputs)
	}
	rows := res.Outputs["prov"]
	if len(rows) != 6 {
		t.Fatalf("prov 行数 = %d, 期望 6", len(rows))
	}
	for _, r := range rows {
		if r.Gid&1 != 0 {
			t.Fatalf("prov 里混入了 province 被汇总的行 gid=%b", r.Gid)
		}
	}
}

// ---------------- ORDER BY ----------------

func TestOrderBy(t *testing.T) {
	recs := Generate(20000, 7)
	p := mustPlan(t, `SELECT province, COUNT(*) AS n FROM dialect GROUP BY (province) ORDER BY n DESC`)
	res := Execute(p, recs)
	rows := res.Outputs["default"]
	for i := 1; i < len(rows); i++ {
		if rows[i-1].Aggs[0].F < rows[i].Aggs[0].F {
			t.Fatalf("ORDER BY n DESC 未生效: %v 在 %v 前", rows[i-1].Aggs[0], rows[i].Aggs[0])
		}
	}
}

// ---------------- 空值区分: 数据空 vs 汇总空 ----------------

func TestNullKinds(t *testing.T) {
	recs := Generate(20000, 7)
	p := mustPlan(t, `SELECT tone, COUNT(*) AS n FROM dialect GROUP BY (tone), ()`)
	res := Execute(p, recs)
	var dataNull, aggNull int
	for _, r := range res.Outputs["default"] {
		v := r.Vals[p.Upos["tone"]]
		if v.IsNull() {
			if r.Gid&1 == 1 {
				aggNull++
			} else {
				dataNull++
			}
		}
	}
	if dataNull != 1 {
		t.Fatalf("数据空值组应有 1 行, 得到 %d", dataNull)
	}
	if aggNull != 1 {
		t.Fatalf("汇总空(总计行)应有 1 行, 得到 %d", aggNull)
	}
}

// ---------------- 随机查询 vs 暴力对照 ----------------

func randomQuery(rng *rand.Rand) string {
	pool := []string{"province", "city", "county", "township", "tone", "age_group"}
	var used []string
	pickCols := func(n int) []string {
		perm := rng.Perm(len(pool))[:n]
		var out []string
		for _, i := range perm {
			out = append(out, pool[i])
			used = append(used, pool[i])
		}
		return out
	}
	var items []string
	nItems := 1 + rng.Intn(3)
	for i := 0; i < nItems; i++ {
		switch rng.Intn(4) {
		case 0:
			items = append(items, "("+strings.Join(pickCols(1+rng.Intn(3)), ", ")+")")
		case 1:
			items = append(items, "ROLLUP("+strings.Join(pickCols(2+rng.Intn(2)), ", ")+")")
		case 2:
			items = append(items, "CUBE("+strings.Join(pickCols(2+rng.Intn(2)), ", ")+")")
		case 3:
			var ss []string
			for j := 0; j < 1+rng.Intn(3); j++ {
				ss = append(ss, "("+strings.Join(pickCols(rng.Intn(3)), ", ")+")")
			}
			items = append(items, "GROUPING SETS ("+strings.Join(ss, ", ")+")")
		}
	}
	// 20% 概率重复书写一个分组项
	if rng.Intn(5) == 0 && len(items) > 0 {
		items = append(items, items[rng.Intn(len(items))])
	}
	// SELECT: 部分分组列 + GROUPING 函数 + 聚合
	var sel []string
	uniq := map[string]bool{}
	for _, c := range used {
		if !uniq[c] && len(sel) < 3 {
			uniq[c] = true
			sel = append(sel, c)
		}
	}
	if len(used) > 0 && rng.Intn(2) == 0 {
		sel = append(sel, fmt.Sprintf("GROUPING(%s) AS g", used[rng.Intn(len(used))]))
	}
	aggPool := []string{
		"COUNT(tone) AS cnt_tone", "SUM(year) AS sum_year", "AVG(year) AS avg_year",
		"MIN(year) AS min_year", "MAX(year) AS max_year", "COUNT(age_group) AS cnt_age",
	}
	sel = append(sel, "COUNT(*) AS n")
	for _, i := range rng.Perm(len(aggPool))[:1+rng.Intn(3)] {
		sel = append(sel, aggPool[i])
	}
	src := fmt.Sprintf("SELECT %s FROM dialect GROUP BY %s",
		strings.Join(sel, ", "), strings.Join(items, ", "))
	// HAVING 50%
	if rng.Intn(2) == 0 && len(used) > 0 {
		c := used[rng.Intn(len(used))]
		k := 1 + rng.Intn(50)
		switch rng.Intn(4) {
		case 0:
			src += fmt.Sprintf(" HAVING n >= %d", k)
		case 1:
			src += fmt.Sprintf(" HAVING GROUPING(%s) = 0 AND n >= %d", c, k)
		case 2:
			src += fmt.Sprintf(" HAVING GROUPING_ID(%s) >= 1 OR n < %d", c, k)
		case 3:
			src += fmt.Sprintf(" HAVING GROUPING(%s) = 1", c)
		}
	}
	// ORDER BY 50%
	if rng.Intn(2) == 0 {
		switch rng.Intn(3) {
		case 0:
			src += " ORDER BY n DESC"
		case 1:
			src += fmt.Sprintf(" ORDER BY %s ASC, n DESC", used[rng.Intn(len(used))])
		case 2:
			src += fmt.Sprintf(" ORDER BY GROUPING_ID(%s) DESC, n ASC", used[rng.Intn(len(used))])
		}
	}
	return src
}

func canonical(outs map[string][]OutRow, p *Plan) map[string][]string {
	m := map[string][]string{}
	for d, rs := range outs {
		var ss []string
		for _, r := range rs {
			ss = append(ss, r.Serial(p))
		}
		sort.Strings(ss)
		m[d] = ss
	}
	return m
}

func compareOutputs(p *Plan, a, b map[string][]OutRow) error {
	ca, cb := canonical(a, p), canonical(b, p)
	if len(ca) != len(cb) {
		var ka, kb []string
		for k := range ca {
			ka = append(ka, k)
		}
		for k := range cb {
			kb = append(kb, k)
		}
		return fmt.Errorf("去向集合不同: 引擎 %v vs 暴力 %v", ka, kb)
	}
	for d, sa := range ca {
		sb := cb[d]
		if len(sa) != len(sb) {
			return fmt.Errorf("去向 %q 行数不同: 引擎 %d vs 暴力 %d", d, len(sa), len(sb))
		}
		for i := range sa {
			if sa[i] != sb[i] {
				return fmt.Errorf("去向 %q 第 %d 行不同:\n引擎: %s\n暴力: %s", d, i, sa[i], sb[i])
			}
		}
	}
	return nil
}

func TestRandomQueriesVsBrute(t *testing.T) {
	const nRows = 30000
	const nQueries = 48
	recs := Generate(nRows, 42)
	rng := rand.New(rand.NewSource(43))

	var report strings.Builder
	report.WriteString("多粒度分组聚合引擎自测报告\n")
	report.WriteString(fmt.Sprintf("数据: %d 行(固定种子 42, 含空值与层级从属) · 随机查询 %d 条(固定种子 43)\n", nRows, nQueries))
	report.WriteString("每条查询同时用链式排序引擎和逐组合暴力计算各跑一遍, 逐字节比对全部输出\n\n")
	report.WriteString("编号  组合 单元 排序 引擎行次  暴力行次   引擎ms  暴力ms\n")

	var totEng, totBrute int64
	var totEngMs, totBruteMs float64
	for qi := 0; qi < nQueries; qi++ {
		src := randomQuery(rng)
		// DELIVER 40%: 从展开后的组合里挑 1~2 个指定去向
		if rng.Intn(5) < 2 {
			q0, err := ParseQuery(src)
			if err != nil {
				t.Fatalf("Q%d 解析失败: %v\n%s", qi, err, src)
			}
			p0, err := BuildPlan(q0)
			if err != nil {
				t.Fatalf("Q%d 计划失败: %v\n%s", qi, err, src)
			}
			seenD := map[string]bool{}
			var dels []string
			perm := rng.Perm(len(p0.Instances))
			for _, t2 := range perm {
				if len(dels) >= 2 {
					break
				}
				k := setKey(p0.Instances[t2].Cols)
				if seenD[k] {
					continue
				}
				seenD[k] = true
				dels = append(dels, fmt.Sprintf("DELIVER (%s) TO dest%d", strings.Join(p0.Instances[t2].Cols, ", "), len(dels)))
			}
			if len(dels) > 0 {
				src += " " + strings.Join(dels, " ")
			}
		}
		q, err := ParseQuery(src)
		if err != nil {
			t.Fatalf("Q%d 解析失败: %v\n%s", qi, err, src)
		}
		p, err := BuildPlan(q)
		if err != nil {
			t.Fatalf("Q%d 计划失败: %v\n%s", qi, err, src)
		}
		t0 := time.Now()
		res := Execute(p, recs)
		engMs := float64(time.Since(t0).Microseconds()) / 1000
		t0 = time.Now()
		bruteOut, bruteVisits := Brute(p, recs)
		bruteMs := float64(time.Since(t0).Microseconds()) / 1000

		if err := compareOutputs(p, res.Outputs, bruteOut); err != nil {
			t.Fatalf("Q%d 结果不一致: %v\n查询: %s", qi, err, src)
		}
		totEng += res.Stats.RowsScanned
		totBrute += bruteVisits
		totEngMs += engMs
		totBruteMs += bruteMs
		report.WriteString(fmt.Sprintf("Q%-4d %-4d %-4d %-4d %-9d %-9d %8.1f %8.1f\n",
			qi, len(p.Instances), len(p.Units), len(p.Chains),
			res.Stats.RowsScanned, bruteVisits, engMs, bruteMs))
	}
	summary := fmt.Sprintf("\n合计: 引擎处理 %d 行次, 暴力 %d 行次, 减少 %.1f%%; 引擎 %.1fms, 暴力 %.1fms\n全部 %d 条查询比对一致\n",
		totEng, totBrute, 100*(1-float64(totEng)/float64(totBrute)), totEngMs, totBruteMs, nQueries)
	report.WriteString(summary)
	if err := os.WriteFile("../selftest_report.txt", []byte(report.String()), 0644); err != nil {
		t.Fatalf("写报告失败: %v", err)
	}
	t.Log(summary)
}
