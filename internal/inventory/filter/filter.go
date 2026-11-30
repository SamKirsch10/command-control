// Package filter implements the node filter language (D-044, sdd/inventory.md):
//
//	web-01                       node named web-01, or tagged web-01 (like Ansible's host or group)
//	name:web-*  hostname:10.0.*  glob on name or hostname (* and ?)
//	tags:web                     has a tag matching the glob
//	env=prod  env!=prod          attribute equals (glob) / not equal or missing
//	a && b   a || b   !a   (a)   boolean composition; ! > && > ||
//	*                            every node
//
// Values containing spaces or operators are double-quoted: owner="team a".
package filter

import (
	"fmt"
	"strings"
	"unicode"
)

// Target is what a filter is evaluated against.
type Target struct {
	Name       string
	Hostname   string
	Tags       []string
	Attributes map[string]string
}

// Expr is a parsed filter.
type Expr interface {
	Match(Target) bool
}

// Error is a syntax error at a 1-based column.
type Error struct {
	Column int
	Msg    string
}

func (e *Error) Error() string { return fmt.Sprintf("column %d: %s", e.Column, e.Msg) }

// MaxLength bounds filter size, keeping parsing cheap for untrusted input.
const MaxLength = 4096

// Parse parses a filter. An empty filter matches every node.
func Parse(s string) (Expr, error) {
	if len(s) > MaxLength {
		return nil, &Error{Column: MaxLength, Msg: fmt.Sprintf("filter longer than %d characters", MaxLength)}
	}
	toks, err := lex(s)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	if p.peek().kind == tokEOF {
		return all{}, nil
	}
	e, err := p.or(0)
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tokEOF {
		return nil, p.unexpected(t, "&&, || or end of filter")
	}
	return e, nil
}

// --- lexer

type tokKind int

const (
	tokEOF tokKind = iota
	tokWord
	tokString
	tokAnd
	tokOr
	tokNot
	tokLParen
	tokRParen
	tokColon
	tokEq
	tokNeq
)

var tokNames = map[tokKind]string{
	tokEOF: "end of filter", tokAnd: "&&", tokOr: "||", tokNot: "!", tokLParen: "(", tokRParen: ")",
	tokColon: ":", tokEq: "=", tokNeq: "!=",
}

type token struct {
	kind tokKind
	text string
	col  int // 1-based
}

func (t token) describe() string {
	switch t.kind {
	case tokWord:
		return fmt.Sprintf("%q", t.text)
	case tokString:
		return fmt.Sprintf("string %q", t.text)
	default:
		return fmt.Sprintf("%q", tokNames[t.kind])
	}
}

const special = `&|!()=:"`

func lex(s string) ([]token, error) {
	var toks []token
	rs := []rune(s)
	for i := 0; i < len(rs); {
		r, col := rs[i], i+1
		next := func() rune {
			if i+1 < len(rs) {
				return rs[i+1]
			}
			return 0
		}
		switch {
		case unicode.IsSpace(r):
			i++
		case r == '&':
			if next() != '&' {
				return nil, &Error{col, "use && for 'and'"}
			}
			toks, i = append(toks, token{tokAnd, "&&", col}), i+2
		case r == '|':
			if next() != '|' {
				return nil, &Error{col, "use || for 'or'"}
			}
			toks, i = append(toks, token{tokOr, "||", col}), i+2
		case r == '!' && next() == '=':
			toks, i = append(toks, token{tokNeq, "!=", col}), i+2
		case r == '!':
			toks, i = append(toks, token{tokNot, "!", col}), i+1
		case r == '(':
			toks, i = append(toks, token{tokLParen, "(", col}), i+1
		case r == ')':
			toks, i = append(toks, token{tokRParen, ")", col}), i+1
		case r == ':':
			toks, i = append(toks, token{tokColon, ":", col}), i+1
		case r == '=':
			toks, i = append(toks, token{tokEq, "=", col}), i+1
		case r == '"':
			var b strings.Builder
			j := i + 1
			for ; j < len(rs) && rs[j] != '"'; j++ {
				if rs[j] == '\\' && j+1 < len(rs) {
					j++
				}
				b.WriteRune(rs[j])
			}
			if j >= len(rs) {
				return nil, &Error{col, "unterminated string"}
			}
			toks, i = append(toks, token{tokString, b.String(), col}), j+1
		default:
			j := i
			for j < len(rs) && !unicode.IsSpace(rs[j]) && !strings.ContainsRune(special, rs[j]) {
				j++
			}
			toks, i = append(toks, token{tokWord, string(rs[i:j]), col}), j
		}
	}
	return append(toks, token{tokEOF, "", len(rs) + 1}), nil
}

// --- parser

type parser struct {
	toks []token
	pos  int
}

// maxDepth bounds nesting so hostile input can't exhaust the stack.
const maxDepth = 100

func (p *parser) peek() token { return p.toks[p.pos] }
func (p *parser) next() token { t := p.toks[p.pos]; p.pos++; return t }

func (p *parser) unexpected(t token, want string) error {
	return &Error{t.col, fmt.Sprintf("expected %s, found %s", want, t.describe())}
}

func (p *parser) or(depth int) (Expr, error) {
	left, err := p.and(depth)
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.and(depth)
		if err != nil {
			return nil, err
		}
		left = or{left, right}
	}
	return left, nil
}

func (p *parser) and(depth int) (Expr, error) {
	left, err := p.unary(depth)
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.unary(depth)
		if err != nil {
			return nil, err
		}
		left = and{left, right}
	}
	return left, nil
}

func (p *parser) unary(depth int) (Expr, error) {
	if depth > maxDepth {
		return nil, &Error{p.peek().col, "filter nested too deeply"}
	}
	switch t := p.peek(); t.kind {
	case tokNot:
		p.next()
		e, err := p.unary(depth + 1)
		if err != nil {
			return nil, err
		}
		return not{e}, nil
	case tokLParen:
		p.next()
		e, err := p.or(depth + 1)
		if err != nil {
			return nil, err
		}
		if t := p.next(); t.kind != tokRParen {
			return nil, p.unexpected(t, ")")
		}
		return e, nil
	case tokWord, tokString:
		return p.term()
	default:
		return nil, p.unexpected(t, "a node name, field:value, key=value, !, ( or *")
	}
}

func (p *parser) term() (Expr, error) {
	first := p.next()
	switch op := p.peek(); op.kind {
	case tokColon:
		p.next()
		if first.kind != tokWord {
			return nil, &Error{first.col, "field names can't be quoted"}
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		switch first.text {
		case "name":
			return field{func(t Target) string { return t.Name }, v}, nil
		case "hostname":
			return field{func(t Target) string { return t.Hostname }, v}, nil
		case "tags":
			return tag{v}, nil
		default:
			return nil, &Error{first.col, fmt.Sprintf("unknown field %q: use name:, hostname: or tags:, or %s=value for attributes", first.text, first.text)}
		}
	case tokEq, tokNeq:
		p.next()
		if first.kind != tokWord {
			return nil, &Error{first.col, "attribute names can't be quoted"}
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		a := attr{key: first.text, glob: v}
		if op.kind == tokNeq {
			return not{a}, nil
		}
		return a, nil
	}
	if first.kind == tokWord && first.text == "*" {
		return all{}, nil
	}
	return exactName(first.text), nil
}

func (p *parser) value() (string, error) {
	t := p.next()
	if t.kind != tokWord && t.kind != tokString {
		return "", p.unexpected(t, "a value")
	}
	return t.text, nil
}

// --- evaluation

type all struct{}

func (all) Match(Target) bool { return true }

// exactName is a bare word: a node with that name, or with that tag, as
// Ansible's --limit matches a host or a group of that name.
type exactName string

func (n exactName) Match(t Target) bool {
	if t.Name == string(n) {
		return true
	}
	for _, tg := range t.Tags {
		if tg == string(n) {
			return true
		}
	}
	return false
}

type field struct {
	get  func(Target) string
	glob string
}

func (f field) Match(t Target) bool { return Glob(f.glob, f.get(t)) }

type tag struct{ glob string }

func (g tag) Match(t Target) bool {
	for _, tg := range t.Tags {
		if Glob(g.glob, tg) {
			return true
		}
	}
	return false
}

type attr struct{ key, glob string }

func (a attr) Match(t Target) bool {
	v, ok := t.Attributes[a.key]
	return ok && Glob(a.glob, v)
}

type not struct{ e Expr }

func (n not) Match(t Target) bool { return !n.e.Match(t) }

type and struct{ l, r Expr }

func (a and) Match(t Target) bool { return a.l.Match(t) && a.r.Match(t) }

type or struct{ l, r Expr }

func (o or) Match(t Target) bool { return o.l.Match(t) || o.r.Match(t) }

// Glob matches s against a pattern where * matches any run of characters
// (including none) and ? matches exactly one. Matching is case-sensitive.
func Glob(pattern, s string) bool {
	p, str := []rune(pattern), []rune(s)
	pi, si := 0, 0
	star, mark := -1, 0
	for si < len(str) {
		switch {
		case pi < len(p) && (p[pi] == '?' || p[pi] == str[si]):
			pi, si = pi+1, si+1
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, si
			pi++
		case star >= 0:
			pi, mark = star+1, mark+1
			si = mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}
