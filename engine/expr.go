package engine

import "strings"

// RowCtx 表达式求值上下文: 一行汇总结果
type RowCtx struct {
	Upos  map[string]int   // 分组列名 -> Universe 下标
	Vals  []Value          // 各分组列的值(被汇总掉的列为 NULL)
	Gid   uint64           // 按位编码的分组标识
	Named map[string]Value // 聚合函数文本 / 别名 -> 值
}

func (rc *RowCtx) Lookup(name string) Value {
	if v, ok := rc.Named[name]; ok {
		return v
	}
	if i, ok := rc.Upos[name]; ok {
		return rc.Vals[i]
	}
	return NullV
}

// Expr 表达式
type Expr interface {
	Eval(rc *RowCtx) Value
}

type LitExpr struct{ V Value }

func (e *LitExpr) Eval(rc *RowCtx) Value { return e.V }

type ColExpr struct{ Name string }

func (e *ColExpr) Eval(rc *RowCtx) Value { return rc.Lookup(e.Name) }

// FuncExpr 函数调用: GROUPING / GROUPING_ID / 聚合函数
type FuncExpr struct {
	Name string
	Args []string
	Star bool
}

func AggText(name string, args []string, star bool) string {
	if star {
		return name + "(*)"
	}
	return name + "(" + strings.Join(args, ",") + ")"
}

func (e *FuncExpr) Text() string { return AggText(e.Name, e.Args, e.Star) }

func (e *FuncExpr) Eval(rc *RowCtx) Value {
	switch e.Name {
	case "GROUPING":
		// 单列判断函数: 该列被汇总掉为 1, 否则为 0
		if pos, ok := rc.Upos[e.Args[0]]; ok {
			return NumV(float64((rc.Gid >> uint(pos)) & 1))
		}
		return NullV
	case "GROUPING_ID":
		// 按位编码: 参数顺序即 bit 顺序(高位在前)
		var r uint64
		for _, a := range e.Args {
			r <<= 1
			if pos, ok := rc.Upos[a]; ok {
				r |= (rc.Gid >> uint(pos)) & 1
			}
		}
		return NumV(float64(r))
	}
	// 聚合函数: 查已算好的聚合值
	return rc.Lookup(e.Text())
}

type BinExpr struct {
	Op string
	L  Expr
	R  Expr
}

func (e *BinExpr) Eval(rc *RowCtx) Value {
	switch e.Op {
	case "AND":
		return boolV(e.L.Eval(rc).Truthy() && e.R.Eval(rc).Truthy())
	case "OR":
		return boolV(e.L.Eval(rc).Truthy() || e.R.Eval(rc).Truthy())
	case "+", "-", "*", "/":
		return Arith(e.Op, e.L.Eval(rc), e.R.Eval(rc))
	}
	return CompareOp(e.Op, e.L.Eval(rc), e.R.Eval(rc))
}

type NotExpr struct{ E Expr }

func (e *NotExpr) Eval(rc *RowCtx) Value { return boolV(!e.E.Eval(rc).Truthy()) }

type IsNullExpr struct {
	E   Expr
	Not bool
}

func (e *IsNullExpr) Eval(rc *RowCtx) Value {
	n := e.E.Eval(rc).IsNull()
	if e.Not {
		return boolV(!n)
	}
	return boolV(n)
}

type NegExpr struct{ E Expr }

func (e *NegExpr) Eval(rc *RowCtx) Value {
	v := e.E.Eval(rc)
	if v.K == KNum {
		return NumV(-v.F)
	}
	return NullV
}

// WalkExpr 遍历表达式树
func WalkExpr(e Expr, f func(Expr)) {
	if e == nil {
		return
	}
	f(e)
	switch x := e.(type) {
	case *BinExpr:
		WalkExpr(x.L, f)
		WalkExpr(x.R, f)
	case *NotExpr:
		WalkExpr(x.E, f)
	case *IsNullExpr:
		WalkExpr(x.E, f)
	case *NegExpr:
		WalkExpr(x.E, f)
	}
}
