package main

import (
	_ "embed"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"strings"
	"time"

	engine "dialectql/engine"
)

//go:embed index.html
var indexHTML []byte

var recs []engine.Rec

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, msg string) {
	writeJSON(w, map[string]any{"ok": false, "error": msg})
}

func jval(v engine.Value) any {
	switch v.K {
	case engine.KNull:
		return nil
	case engine.KNum:
		return v.F
	}
	return v.S
}

// strs 保证空切片序列化为 [] 而不是 null
func strs(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func selectLabel(it engine.SelectItem) string {
	if it.Alias != "" {
		return it.Alias
	}
	switch it.Kind {
	case engine.SelCol:
		return it.Col
	case engine.SelAgg:
		return engine.AggText(it.Name, it.Args, it.Star)
	case engine.SelFunc:
		return (&engine.FuncExpr{Name: it.Name, Args: it.Args}).Text()
	}
	return "?"
}

func selectValue(p *engine.Plan, r *engine.OutRow, it engine.SelectItem, aggIdx map[string]int) engine.Value {
	switch it.Kind {
	case engine.SelCol:
		return r.Vals[p.Upos[it.Col]]
	case engine.SelAgg:
		return r.Aggs[aggIdx[engine.AggText(it.Name, it.Args, it.Star)]]
	case engine.SelFunc:
		rc := &engine.RowCtx{Upos: p.Upos, Vals: r.Vals, Gid: r.Gid}
		return (&engine.FuncExpr{Name: it.Name, Args: it.Args}).Eval(rc)
	}
	return engine.NullV
}

func handleSchema(w http.ResponseWriter, r *http.Request) {
	type col struct {
		Name string `json:"name"`
		Num  bool   `json:"num"`
	}
	var cols []col
	for _, c := range engine.Columns {
		cols = append(cols, col{c.Name, c.Num})
	}
	var fds []string
	for _, f := range engine.FDs {
		fds = append(fds, strings.Join(f.Det, ",")+" → "+f.Dep)
	}
	writeJSON(w, map[string]any{"rows": len(recs), "columns": cols, "fds": fds})
}

func handleQuery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, "请求格式错误")
		return
	}
	q, err := engine.ParseQuery(req.Query)
	if err != nil {
		writeErr(w, "解析错误: "+err.Error())
		return
	}
	p, err := engine.BuildPlan(q)
	if err != nil {
		writeErr(w, "计划错误: "+err.Error())
		return
	}
	res := engine.Execute(p, recs)

	insts := []map[string]any{}
	for i, inst := range p.Instances {
		insts = append(insts, map[string]any{"cols": strs(inst.Cols), "gid": inst.Gid, "dest": p.Dest[i]})
	}
	chains := []map[string]any{}
	for _, ch := range p.Chains {
		units := []map[string]any{}
		for _, u := range ch.Units {
			units = append(units, map[string]any{
				"cols": strs(u.Unit.Cols), "rowsIn": u.RowsIn, "groupsOut": u.GroupsOut,
				"instances": u.Unit.Insts,
			})
		}
		chains = append(chains, map[string]any{"key": strs(ch.Key), "rowsSorted": ch.RowsSorted, "units": units})
	}
	labels := []string{"_组合"}
	labels = append(labels, p.Universe...)
	labels = append(labels, "_gid")
	for _, it := range p.Q.Items {
		labels = append(labels, selectLabel(it))
	}
	aggIdx := map[string]int{}
	for i, sp := range p.Aggs {
		aggIdx[sp.Text] = i
	}
	const capRows = 1000
	outputs := map[string]any{}
	for dest, rows := range res.Outputs {
		jr := [][]any{}
		for i := range rows {
			if i >= capRows {
				break
			}
			r := &rows[i]
			inst := p.Instances[r.Inst]
			row := []any{"(" + strings.Join(inst.Cols, ", ") + ")"}
			for _, v := range r.Vals {
				row = append(row, jval(v))
			}
			row = append(row, r.Gid)
			for _, it := range p.Q.Items {
				row = append(row, jval(selectValue(p, r, it, aggIdx)))
			}
			jr = append(jr, row)
		}
		outputs[dest] = map[string]any{
			"columns": labels, "rows": jr, "total": len(rows), "truncated": len(rows) > capRows,
		}
	}
	writeJSON(w, map[string]any{
		"ok": true,
		"plan": map[string]any{
			"notes": p.Notes, "universe": p.Universe, "instances": insts, "chains": chains,
		},
		"outputs": outputs,
		"stats": map[string]any{
			"rows": res.Stats.RowsTotal, "sorts": res.Stats.Sorts,
			"rowsScanned": res.Stats.RowsScanned, "elapsedMs": res.Stats.ElapsedMs,
		},
	})
}

func main() {
	addr := flag.String("addr", ":8080", "监听地址")
	n := flag.Int("rows", 300000, "生成的记录数")
	seed := flag.Int64("seed", 42, "数据随机种子")
	flag.Parse()
	t0 := time.Now()
	recs = engine.Generate(*n, *seed)
	log.Printf("已生成 %d 行方言调查记录(种子 %d), 耗时 %v", *n, *seed, time.Since(t0))

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexHTML)
	})
	http.HandleFunc("/api/schema", handleSchema)
	http.HandleFunc("/api/query", handleQuery)
	log.Printf("网页已启动: http://localhost%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
