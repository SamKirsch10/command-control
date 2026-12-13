// Package subst implements ${namespace.path} substitution (D-017) with
// automatic POSIX shell quoting (D-025):
//
//   - Only known namespaces are substituted; any other ${...} (such as shell
//     ${HOME}) is left untouched.
//   - $${...} produces a literal ${...}.
//   - In shell context values are quoted for where they appear (D-025):
//     outside quotes as one single-quoted word; inside "..." with \ " $ and
//     backtick escaped; inside '...' with each ' closed and reopened. So
//     echo ${option.x}, echo "hi ${option.x}" and echo 'hi ${option.x}' are
//     all safe and print the value. ${raw:...} inserts the value verbatim.
//   - A known reference that can't be resolved is an error.
package subst

import (
	"fmt"
	"strings"
)

// Namespaces lists the namespaces that are substituted.
var Namespaces = map[string]bool{
	"option": true, "job": true, "execution": true, "node": true, "steps": true,
	"parent": true, "payload": true, "header": true, "query": true,
}

// Ref is one ${...} reference.
type Ref struct {
	Text      string // the whole reference, e.g. "${raw:option.flags}"
	Raw       bool
	Namespace string // "option"
	Path      string // "flags"
}

// Resolver returns the value for a reference, or an error if it can't be resolved.
type Resolver func(r Ref) (string, error)

// ErrUnresolved wraps resolution failures.
type ErrUnresolved struct {
	Ref    Ref
	Reason string
}

func (e *ErrUnresolved) Error() string { return fmt.Sprintf("%s: %s", e.Ref.Text, e.Reason) }

// scan calls lit for literal text and ref for each known reference.
func scan(s string, lit func(string), ref func(Ref) error) error {
	for {
		i := strings.Index(s, "${")
		if i < 0 {
			lit(s)
			return nil
		}
		if i > 0 && s[i-1] == '$' {
			// $${ -> literal ${
			lit(s[:i-1] + "${")
			s = s[i+2:]
			continue
		}
		end := strings.IndexByte(s[i:], '}')
		if end < 0 {
			lit(s)
			return nil
		}
		text, inner := s[i:i+end+1], s[i+2:i+end]
		r := Ref{Text: text}
		if rest, ok := strings.CutPrefix(inner, "raw:"); ok {
			r.Raw, inner = true, rest
		}
		ns, path, _ := strings.Cut(inner, ".")
		lit(s[:i])
		if Namespaces[ns] {
			r.Namespace, r.Path = ns, path
			if err := ref(r); err != nil {
				return err
			}
		} else {
			lit(text)
		}
		s = s[i+end+1:]
	}
}

// Expand substitutes references in s. With shell true, values are quoted
// for their position in the command unless the reference is raw.
func Expand(s string, shell bool, resolve Resolver) (string, error) {
	var b strings.Builder
	var q quoteState
	err := scan(s, func(t string) { b.WriteString(t); q.advance(t) }, func(r Ref) error {
		v, err := resolve(r)
		if err != nil {
			return err
		}
		if shell && !r.Raw {
			v = q.quote(v)
		}
		b.WriteString(v)
		return nil
	})
	if err != nil {
		return "", err
	}
	return b.String(), nil
}

// Refs lists the known references in s.
func Refs(s string) []Ref {
	var out []Ref
	_ = scan(s, func(string) {}, func(r Ref) error { out = append(out, r); return nil })
	return out
}

// quoteState tracks POSIX shell quoting across literal text, so a value
// can be escaped for the context it lands in.
type quoteState struct {
	single, double, escaped bool
}

func (q *quoteState) advance(t string) {
	for _, c := range t {
		switch {
		case q.escaped:
			q.escaped = false
		case q.single:
			q.single = c != '\''
		case c == '\\':
			q.escaped = true
		case q.double:
			q.double = c != '"'
		case c == '\'':
			q.single = true
		case c == '"':
			q.double = true
		}
	}
}

func (q *quoteState) quote(v string) string {
	prefix := ""
	if q.escaped {
		prefix = `\`
		q.escaped = false
	}
	switch {
	case q.single:
		return prefix + strings.ReplaceAll(v, "'", `'\''`)
	case q.double:
		return prefix + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(v)
	default:
		return prefix + ShellQuote(v)
	}
}

// ShellQuote returns s as one POSIX shell word.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
