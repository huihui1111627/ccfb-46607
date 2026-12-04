package engine

import (
	"strconv"
	"strings"
)

// VKind 值类型: 空 / 数值 / 文本
type VKind int8

const (
	KNull VKind = iota
	KNum
	KStr
)

// Value 是引擎里统一的值表示
type Value struct {
	K VKind
	F float64
	S string
}

var NullV = Value{K: KNull}

func NumV(f float64) Value { return Value{K: KNum, F: f} }
func StrV(s string) Value  { return Value{K: KStr, S: s} }

func (v Value) IsNull() bool { return v.K == KNull }

func (v Value) Truthy() bool {
	switch v.K {
	case KNum:
		return v.F != 0
	case KStr:
		return v.S != ""
	}
	return false
}

// Compare 全序: NULL < 数值 < 文本
func Compare(a, b Value) int {
	if a.K != b.K {
		if a.K < b.K {
			return -1
		}
		return 1
	}
	switch a.K {
	case KNum:
		if a.F < b.F {
			return -1
		}
		if a.F > b.F {
			return 1
		}
	case KStr:
		return strings.Compare(a.S, b.S)
	}
	return 0
}

func (v Value) String() string {
	switch v.K {
	case KNull:
		return "NULL"
	case KNum:
		return strconv.FormatFloat(v.F, 'g', -1, 64)
	}
	return v.S
}

// Serial 规范序列化, 供测试逐字节比对
func (v Value) Serial() string {
	switch v.K {
	case KNull:
		return "∅"
	case KNum:
		return "n" + strconv.FormatFloat(v.F, 'g', -1, 64)
	}
	return "s" + v.S
}

func boolV(b bool) Value {
	if b {
		return NumV(1)
	}
	return NumV(0)
}

// Arith 数值四则运算, 任一侧为 NULL 则结果为 NULL
func Arith(op string, a, b Value) Value {
	if a.K != KNum || b.K != KNum {
		return NullV
	}
	switch op {
	case "+":
		return NumV(a.F + b.F)
	case "-":
		return NumV(a.F - b.F)
	case "*":
		return NumV(a.F * b.F)
	case "/":
		if b.F == 0 {
			return NullV
		}
		return NumV(a.F / b.F)
	}
	return NullV
}

// CompareOp 比较运算, 任一侧为 NULL 则结果为 NULL(假)
func CompareOp(op string, a, b Value) Value {
	if a.K == KNull || b.K == KNull {
		return NullV
	}
	c := Compare(a, b)
	var r bool
	switch op {
	case "=":
		r = c == 0
	case "!=", "<>":
		r = c != 0
	case "<":
		r = c < 0
	case "<=":
		r = c <= 0
	case ">":
		r = c > 0
	case ">=":
		r = c >= 0
	}
	return boolV(r)
}
