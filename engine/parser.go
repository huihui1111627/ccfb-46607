package engine

import (
	"fmt"
	"strconv"
	"strings"
)

// ---------------- 词法 ----------------

const (
	tEOF = iota
	tIdent
	tNum
	tStr
	tPunct
)

type token struct {
	kind int
	s    string
}

func isAlpha(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isAlnum(c byte) bool {
	return isAlpha(c) || (c >= '0' && c <= '9')
}

func lex(src string) ([]token, error) {
	var toks []token
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ';':
			i++
		case c == '-' && i+1 < len(src) && src[i+1] == '-':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case isAlpha(c):
			j := i
			for j < len(src) && isAlnum(src[j]) {
				j++
			}
			toks = append(toks, token{tIdent, src[i:j]})
			i = j
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && ((src[j] >= '0' && src[j] <= '9') || src[j] == '.') {
				j++
			}
			toks = append(toks, token{tNum, src[i:j]})
			i = j
		case c == '\'':
			j := i + 1
			var sb strings.Builder
			for {
				if j >= len(src) {
					return nil, fmt.Errorf("字符串未闭合")
				}
				if src[j] == '\'' {
					if j+1 < len(src) && src[j+1] == '\'' {
						sb.WriteByte('\'')
						j += 2
						continue
					}
					break
				}
				sb.WriteByte(src[j])
				j++
			}
			toks = append(toks, token{tStr, sb.String()})
			i = j + 1
		case c == '<' || c == '>' || c == '=':
			if i+1 < len(src) && (src[i+1] == '=' || (c == '<' && src[i+1] == '>')) {
				toks = append(toks, token{tPunct, src[i : i+2]})
				i += 2
			} else {
				toks = append(toks, token{tPunct, string(c)})
				i++
			}
		case c == '!':
			if i+1 < len(src) && src[i+1] == '=' {
				toks = append(toks, token{tPunct, "!="})
				i += 2
			} else {
				return nil, fmt.Errorf("无法识别的 '!'")
			}
		case strings.IndexByte("(),*+-/", c) >= 0:
			toks = append(toks, token{tPunct, string(c)})
			i++
		default:
			return nil, fmt.Errorf("无法识别的字符 %q", string(c))
		}
	}
	toks = append(toks, token{tEOF, ""})
	return toks, nil
}

// ---------------- 语法树 ----------------

const (
	SelCol = iota
	SelAgg
	SelFunc
)

const (
	GExplicit = iota
	GRollup
	GCube
	GSets
)

type SelectItem struct {
	Kind  int
	Name  string // 函数名(大写)
	Col   string // SelCol 的列名
	Args  []string
	Star  bool
	Alias string
}

type GroupItem struct {
	Kind  int
	Cols  []string
	Items []GroupItem // GSets 的子项
}

type OrderItem struct {
	E    Expr
	Desc bool
}

type Deliver struct {
	Cols []string
	Dest string
}

type Query struct {
	Items    []SelectItem
	From     string
	Groups   []GroupItem
	Having   Expr
	Order    []OrderItem
	Delivers []Deliver
}

// ---------------- 递归下降解析 ----------------

type parser struct {
	toks []token
	pos  int
}

func (p *parser) peek() token { return p.toks[p.pos] }

func (p *parser) isKw(kw string) bool {
	t := p.peek()
	return t.kind == tIdent && strings.EqualFold(t.s, kw)
}

func (p *parser) acceptKw(kw string) bool {
	if p.isKw(kw) {
		p.pos++
		return true
	}
	return false
}

func (p *parser) expectKw(kw string) error {
	if !p.acceptKw(kw) {
		return fmt.Errorf("期望关键字 %s, 得到 %q", kw, p.peek().s)
	}
	return nil
}

func (p *parser) acceptPunct(s string) bool {
	t := p.peek()
	if t.kind == tPunct && t.s == s {
		p.pos++
		return true
	}
	return false
}

func (p *parser) expectPunct(s string) error {
	if !p.acceptPunct(s) {
		return fmt.Errorf("期望 %q, 得到 %q", s, p.peek().s)
	}
	return nil
}

func (p *parser) expectIdent() (string, error) {
	t := p.peek()
	if t.kind != tIdent {
		return "", fmt.Errorf("期望标识符, 得到 %q", t.s)
	}
	p.pos++
	return t.s, nil
}

var reserved = map[string]bool{
	"SELECT": true, "FROM": true, "GROUP": true, "BY": true, "HAVING": true,
	"ORDER": true, "ASC": true, "DESC": true, "DELIVER": true, "TO": true,
	"AND": true, "OR": true, "NOT": true, "IS": true, "NULL": true, "AS": true,
	"SETS": true, "ROLLUP": true, "CUBE": true, "WHERE": true,
}

func isAggName(up string) bool {
	switch up {
	case "COUNT", "SUM", "AVG", "MIN", "MAX":
		return true
	}
	return false
}

func (p *parser) parseAlias() (string, error) {
	if p.acceptKw("AS") {
		return p.expectIdent()
	}
	t := p.peek()
	if t.kind == tIdent && !reserved[strings.ToUpper(t.s)] {
		p.pos++
		return t.s, nil
	}
	return "", nil
}

func (p *parser) parseSelectItem() (SelectItem, error) {
	t := p.peek()
	if t.kind != tIdent {
		return SelectItem{}, fmt.Errorf("SELECT 项期望标识符, 得到 %q", t.s)
	}
	// 函数调用?
	if p.pos+1 < len(p.toks) && p.toks[p.pos+1].kind == tPunct && p.toks[p.pos+1].s == "(" {
		p.pos += 2
		up := strings.ToUpper(t.s)
		it := SelectItem{Name: up}
		switch {
		case isAggName(up):
			it.Kind = SelAgg
			if p.acceptPunct("*") {
				if up != "COUNT" {
					return it, fmt.Errorf("%s 不支持 * 参数", up)
				}
				it.Star = true
			} else {
				c, err := p.expectIdent()
				if err != nil {
					return it, err
				}
				it.Args = []string{c}
			}
		case up == "GROUPING":
			it.Kind = SelFunc
			c, err := p.expectIdent()
			if err != nil {
				return it, err
			}
			it.Args = []string{c}
		case up == "GROUPING_ID":
			it.Kind = SelFunc
			for {
				c, err := p.expectIdent()
				if err != nil {
					return it, err
				}
				it.Args = append(it.Args, c)
				if !p.acceptPunct(",") {
					break
				}
			}
		default:
			return it, fmt.Errorf("未知函数 %s", t.s)
		}
		if err := p.expectPunct(")"); err != nil {
			return it, err
		}
		al, err := p.parseAlias()
		it.Alias = al
		return it, err
	}
	p.pos++
	it := SelectItem{Kind: SelCol, Col: t.s}
	al, err := p.parseAlias()
	it.Alias = al
	return it, err
}

func (p *parser) parseIdentList() ([]string, error) {
	var cols []string
	for {
		c, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		cols = append(cols, c)
		if !p.acceptPunct(",") {
			break
		}
	}
	return cols, nil
}

func (p *parser) parseGroupItem() (GroupItem, error) {
	if p.acceptPunct("(") {
		var cols []string
		if !p.acceptPunct(")") {
			var err error
			cols, err = p.parseIdentList()
			if err != nil {
				return GroupItem{}, err
			}
			if err := p.expectPunct(")"); err != nil {
				return GroupItem{}, err
			}
		}
		return GroupItem{Kind: GExplicit, Cols: cols}, nil
	}
	if p.isKw("ROLLUP") || p.isKw("CUBE") {
		kind := GRollup
		if p.isKw("CUBE") {
			kind = GCube
		}
		p.pos++
		if err := p.expectPunct("("); err != nil {
			return GroupItem{}, err
		}
		cols, err := p.parseIdentList()
		if err != nil {
			return GroupItem{}, err
		}
		if err := p.expectPunct(")"); err != nil {
			return GroupItem{}, err
		}
		return GroupItem{Kind: kind, Cols: cols}, nil
	}
	if p.isKw("GROUPING") {
		p.pos++
		if err := p.expectKw("SETS"); err != nil {
			return GroupItem{}, err
		}
		if err := p.expectPunct("("); err != nil {
			return GroupItem{}, err
		}
		gi := GroupItem{Kind: GSets}
		for {
			it, err := p.parseGroupItem()
			if err != nil {
				return gi, err
			}
			gi.Items = append(gi.Items, it)
			if !p.acceptPunct(",") {
				break
			}
		}
		if err := p.expectPunct(")"); err != nil {
			return gi, err
		}
		return gi, nil
	}
	return GroupItem{}, fmt.Errorf("无法解析的分组项 %q", p.peek().s)
}

func (p *parser) parseExpr() (Expr, error) { return p.parseOr() }

func (p *parser) parseOr() (Expr, error) {
	l, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.acceptKw("OR") {
		r, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l = &BinExpr{Op: "OR", L: l, R: r}
	}
	return l, nil
}

func (p *parser) parseAnd() (Expr, error) {
	l, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.acceptKw("AND") {
		r, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		l = &BinExpr{Op: "AND", L: l, R: r}
	}
	return l, nil
}

func (p *parser) parseNot() (Expr, error) {
	if p.acceptKw("NOT") {
		e, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return &NotExpr{E: e}, nil
	}
	return p.parseCmp()
}

func (p *parser) parseCmp() (Expr, error) {
	l, err := p.parseAdd()
	if err != nil {
		return nil, err
	}
	t := p.peek()
	if t.kind == tPunct {
		switch t.s {
		case "=", "!=", "<>", "<", "<=", ">", ">=":
			p.pos++
			r, err := p.parseAdd()
			if err != nil {
				return nil, err
			}
			return &BinExpr{Op: t.s, L: l, R: r}, nil
		}
	}
	if p.acceptKw("IS") {
		not := p.acceptKw("NOT")
		if err := p.expectKw("NULL"); err != nil {
			return nil, err
		}
		return &IsNullExpr{E: l, Not: not}, nil
	}
	return l, nil
}

func (p *parser) parseAdd() (Expr, error) {
	l, err := p.parseMul()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.kind == tPunct && (t.s == "+" || t.s == "-") {
			p.pos++
			r, err := p.parseMul()
			if err != nil {
				return nil, err
			}
			l = &BinExpr{Op: t.s, L: l, R: r}
			continue
		}
		return l, nil
	}
}

func (p *parser) parseMul() (Expr, error) {
	l, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.kind == tPunct && (t.s == "*" || t.s == "/") {
			p.pos++
			r, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			l = &BinExpr{Op: t.s, L: l, R: r}
			continue
		}
		return l, nil
	}
}

func (p *parser) parseUnary() (Expr, error) {
	if p.acceptPunct("-") {
		e, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &NegExpr{E: e}, nil
	}
	return p.parsePrim()
}

func (p *parser) parsePrim() (Expr, error) {
	t := p.peek()
	switch t.kind {
	case tNum:
		p.pos++
		f, err := strconv.ParseFloat(t.s, 64)
		if err != nil {
			return nil, err
		}
		return &LitExpr{V: NumV(f)}, nil
	case tStr:
		p.pos++
		return &LitExpr{V: StrV(t.s)}, nil
	case tIdent:
		if strings.EqualFold(t.s, "NULL") {
			p.pos++
			return &LitExpr{V: NullV}, nil
		}
		if p.pos+1 < len(p.toks) && p.toks[p.pos+1].kind == tPunct && p.toks[p.pos+1].s == "(" {
			p.pos += 2
			up := strings.ToUpper(t.s)
			fe := &FuncExpr{Name: up}
			switch {
			case up == "COUNT":
				if p.acceptPunct("*") {
					fe.Star = true
				} else {
					c, err := p.expectIdent()
					if err != nil {
						return nil, err
					}
					fe.Args = []string{c}
				}
			case up == "SUM" || up == "AVG" || up == "MIN" || up == "MAX":
				c, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				fe.Args = []string{c}
			case up == "GROUPING":
				c, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				fe.Args = []string{c}
			case up == "GROUPING_ID":
				for {
					c, err := p.expectIdent()
					if err != nil {
						return nil, err
					}
					fe.Args = append(fe.Args, c)
					if !p.acceptPunct(",") {
						break
					}
				}
			default:
				return nil, fmt.Errorf("未知函数 %s", t.s)
			}
			if err := p.expectPunct(")"); err != nil {
				return nil, err
			}
			return fe, nil
		}
		p.pos++
		return &ColExpr{Name: t.s}, nil
	case tPunct:
		if t.s == "(" {
			p.pos++
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectPunct(")"); err != nil {
				return nil, err
			}
			return e, nil
		}
	}
	return nil, fmt.Errorf("表达式解析失败于 %q", t.s)
}

// ParseQuery 解析一条多粒度分组聚合查询
func ParseQuery(src string) (*Query, error) {
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	q := &Query{}
	if err := p.expectKw("SELECT"); err != nil {
		return nil, err
	}
	for {
		it, err := p.parseSelectItem()
		if err != nil {
			return nil, err
		}
		q.Items = append(q.Items, it)
		if !p.acceptPunct(",") {
			break
		}
	}
	if err := p.expectKw("FROM"); err != nil {
		return nil, err
	}
	from, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	q.From = from
	if err := p.expectKw("GROUP"); err != nil {
		return nil, err
	}
	if err := p.expectKw("BY"); err != nil {
		return nil, err
	}
	for {
		gi, err := p.parseGroupItem()
		if err != nil {
			return nil, err
		}
		q.Groups = append(q.Groups, gi)
		if !p.acceptPunct(",") {
			break
		}
	}
	if p.acceptKw("HAVING") {
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		q.Having = e
	}
	if p.acceptKw("ORDER") {
		if err := p.expectKw("BY"); err != nil {
			return nil, err
		}
		for {
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			oi := OrderItem{E: e}
			if p.acceptKw("DESC") {
				oi.Desc = true
			} else {
				p.acceptKw("ASC")
			}
			q.Order = append(q.Order, oi)
			if !p.acceptPunct(",") {
				break
			}
		}
	}
	for p.acceptKw("DELIVER") {
		if err := p.expectPunct("("); err != nil {
			return nil, err
		}
		var cols []string
		if !p.acceptPunct(")") {
			cols, err = p.parseIdentList()
			if err != nil {
				return nil, err
			}
			if err := p.expectPunct(")"); err != nil {
				return nil, err
			}
		}
		if err := p.expectKw("TO"); err != nil {
			return nil, err
		}
		dest, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		q.Delivers = append(q.Delivers, Deliver{Cols: cols, Dest: dest})
	}
	if p.peek().kind != tEOF {
		return nil, fmt.Errorf("查询末尾有多余内容 %q", p.peek().s)
	}
	return q, nil
}
