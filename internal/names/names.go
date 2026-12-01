// Package names checks the names of jobs, triggers, inventories,
// credentials and repositories, which people read and type (D-104).
package names

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxLen is the longest name, in characters.
const MaxLen = 100

// Rule describes a valid name, for error messages.
const Rule = "must be 1-100 letters, digits, spaces and . _ - ( ) [ ] : , ' + & @, starting with a letter or digit, " +
	"without spaces at the end or two in a row"

// punctuation may appear in names. Everything here is safe in a URL path
// segment once escaped, and none of it means anything in templates,
// node filters or YAML flow scalars once quoted.
const punctuation = "._-()[]:,'+&@"

// Valid reports whether s is a valid name.
func Valid(s string) bool {
	n := utf8.RuneCountInString(s)
	if n == 0 || n > MaxLen || strings.HasSuffix(s, " ") || strings.Contains(s, "  ") {
		return false
	}
	for i, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
		case i == 0:
			return false
		case r == ' ' || strings.ContainsRune(punctuation, r):
		default:
			return false
		}
	}
	return true
}

// Equal compares names the way uniqueness does: ignoring case.
func Equal(a, b string) bool { return strings.EqualFold(a, b) }
