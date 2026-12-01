package names

import "testing"

func TestValid(t *testing.T) {
	for _, s := range []string{"deploy", "Deploy web (prod)", "nightly backup: db", "Ünïcode Jöb", "a", "v1.2 rollout", "build+test", "R&D", "ops@eu", "x[1]", "it's fine"} {
		if !Valid(s) {
			t.Errorf("Valid(%q) = false", s)
		}
	}
	long := ""
	for range MaxLen + 1 {
		long += "a"
	}
	for _, s := range []string{"", " deploy", "deploy ", "two  spaces", "a/b", "a?b", "a#b", "a%20b", "${x}", "-deploy", ".hidden", "tab\there", "new\nline", "quote\"d", long} {
		if Valid(s) {
			t.Errorf("Valid(%q) = true", s)
		}
	}
}
