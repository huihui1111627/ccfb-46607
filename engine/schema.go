package engine

import (
	"fmt"
	"math/rand"
)

// Column 表列定义
type Column struct {
	Name string
	Num  bool
}

// Columns 方言调查记录表的列
var Columns = []Column{
	{"id", true},
	{"word", false},
	{"reading", false},
	{"tone", false},
	{"province", false},
	{"city", false},
	{"county", false},
	{"township", false},
	{"year", true},
	{"age_group", false},
}

// ColIdx 列名 -> 列号
var ColIdx = func() map[string]int {
	m := map[string]int{}
	for i, c := range Columns {
		m[c.Name] = i
	}
	return m
}()

// IsNumCol 是否数值列
func IsNumCol(name string) bool { return Columns[ColIdx[name]].Num }

// FD 函数依赖: Det 决定 Dep
type FD struct {
	Det []string
	Dep string
}

// FDs 调查点行政层级的从属关系: 乡 → 县 → 市 → 省
var FDs = []FD{
	{[]string{"township"}, "county"},
	{[]string{"county"}, "city"},
	{[]string{"city"}, "province"},
}

// Rec 一行调查记录
type Rec struct {
	Nums []float64
	Strs []string
	Null []bool
}

func NewRec() *Rec {
	return &Rec{
		Nums: make([]float64, len(Columns)),
		Strs: make([]string, len(Columns)),
		Null: make([]bool, len(Columns)),
	}
}

func (r *Rec) Set(ci int, v Value) {
	if v.K == KNull {
		r.Null[ci] = true
		return
	}
	if Columns[ci].Num {
		r.Nums[ci] = v.F
	} else {
		r.Strs[ci] = v.S
	}
}

func (r *Rec) Get(ci int) Value {
	if r.Null[ci] {
		return NullV
	}
	if Columns[ci].Num {
		return NumV(r.Nums[ci])
	}
	return StrV(r.Strs[ci])
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func sortedBySchema(cols []string) []string {
	in := map[string]bool{}
	for _, c := range cols {
		in[c] = true
	}
	var out []string
	for _, c := range Columns {
		if in[c.Name] {
			out = append(out, c.Name)
		}
	}
	return out
}

// closureSet 在已知函数依赖下求列集合的闭包
func closureSet(cols map[string]bool) map[string]bool {
	out := map[string]bool{}
	for c := range cols {
		out[c] = true
	}
	for changed := true; changed; {
		changed = false
		for _, fd := range FDs {
			if out[fd.Dep] {
				continue
			}
			ok := true
			for _, d := range fd.Det {
				if !out[d] {
					ok = false
					break
				}
			}
			if ok {
				out[fd.Dep] = true
				changed = true
			}
		}
	}
	return out
}

// Closure 列集合的闭包(按表列顺序返回)
func Closure(cols []string) []string {
	m := map[string]bool{}
	for _, c := range cols {
		m[c] = true
	}
	return sortedBySchema(keysOf(closureSet(m)))
}

// Normalize 在函数依赖下求分组列的最小等价集合(只依赖集合本身, 与书写顺序无关)
func Normalize(cols []string) []string {
	s := map[string]bool{}
	for _, c := range cols {
		s[c] = true
	}
	for changed := true; changed; {
		changed = false
		for _, c := range cols {
			if !s[c] {
				continue
			}
			others := map[string]bool{}
			for x := range s {
				if x != c {
					others[x] = true
				}
			}
			if closureSet(others)[c] {
				delete(s, c)
				changed = true
			}
		}
	}
	return sortedBySchema(keysOf(s))
}

// Generate 用固定种子生成带空值、带层级从属关系的方言调查记录
func Generate(n int, seed int64) []Rec {
	rng := rand.New(rand.NewSource(seed))
	provs := []string{"冀", "鲁", "豫", "苏", "川", "陕"}
	type ts struct{ p, c, co, t string }
	var townships []ts
	for _, p := range provs {
		for ci := 0; ci < 5; ci++ {
			city := fmt.Sprintf("%s市%d", p, ci+1)
			for k := 0; k < 4; k++ {
				county := fmt.Sprintf("%s县%d", city, k+1)
				for j := 0; j < 3; j++ {
					townships = append(townships, ts{p, city, county, fmt.Sprintf("%s乡%d", county, j+1)})
				}
			}
		}
	}
	tones := []string{"阴平", "阳平", "上声", "去声", "入声", "轻声"}
	ages := []string{"老年", "中年", "青年"}
	syl := []string{"ka", "li", "mu", "ne", "po", "ri", "sa", "tu", "wo", "yi", "zhe", "gu"}
	runes := []rune("天地山水风火木金土人马牛羊鱼虫鸟日月星辰云雨田禾草木石")
	word := func() string {
		l := 1 + rng.Intn(3)
		r := make([]rune, l)
		for i := range r {
			r[i] = runes[rng.Intn(len(runes))]
		}
		return string(r)
	}
	reading := func() string {
		l := 1 + rng.Intn(2)
		s := ""
		for i := 0; i < l; i++ {
			s += syl[rng.Intn(len(syl))]
		}
		return s
	}
	recs := make([]Rec, n)
	for i := range recs {
		r := NewRec()
		recs[i] = *r
		t := townships[rng.Intn(len(townships))]
		recs[i].Set(ColIdx["id"], NumV(float64(i+1)))
		recs[i].Set(ColIdx["word"], StrV(word()))
		if rng.Intn(100) < 3 {
			recs[i].Set(ColIdx["reading"], NullV)
		} else {
			recs[i].Set(ColIdx["reading"], StrV(reading()))
		}
		if rng.Intn(100) < 6 {
			recs[i].Set(ColIdx["tone"], NullV)
		} else {
			recs[i].Set(ColIdx["tone"], StrV(tones[rng.Intn(len(tones))]))
		}
		recs[i].Set(ColIdx["province"], StrV(t.p))
		recs[i].Set(ColIdx["city"], StrV(t.c))
		recs[i].Set(ColIdx["county"], StrV(t.co))
		recs[i].Set(ColIdx["township"], StrV(t.t))
		if rng.Intn(100) < 6 {
			recs[i].Set(ColIdx["year"], NullV)
		} else {
			recs[i].Set(ColIdx["year"], NumV(float64(1956+rng.Intn(64))))
		}
		if rng.Intn(100) < 10 {
			recs[i].Set(ColIdx["age_group"], NullV)
		} else {
			recs[i].Set(ColIdx["age_group"], StrV(ages[rng.Intn(3)]))
		}
	}
	return recs
}
