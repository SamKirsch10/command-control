package filter

import (
	"errors"
	"strings"
	"testing"
)

var nodes = []Target{
	{Name: "web-01", Hostname: "10.0.1.11", Tags: []string{"web", "nginx"}, Attributes: map[string]string{"env": "prod", "region": "us-east-1"}},
	{Name: "web-02", Hostname: "10.0.1.12", Tags: []string{"web"}, Attributes: map[string]string{"env": "staging", "region": "us-west-2"}},
	{Name: "db-01", Hostname: "10.0.2.21", Tags: []string{"db", "replica"}, Attributes: map[string]string{"env": "prod", "owner": "team a"}},
	{Name: "api 01", Hostname: "api.internal", Tags: nil, Attributes: nil},
}

func matching(t *testing.T, filter string) string {
	t.Helper()
	e, err := Parse(filter)
	if err != nil {
		t.Fatalf("Parse(%q): %v", filter, err)
	}
	var names []string
	for _, n := range nodes {
		if e.Match(n) {
			names = append(names, n.Name)
		}
	}
	return strings.Join(names, ",")
}

func TestMatching(t *testing.T) {
	cases := map[string]string{
		"":                         "web-01,web-02,db-01,api 01",
		"*":                        "web-01,web-02,db-01,api 01",
		"web-01":                   "web-01",
		"web":                      "web-01,web-02", // a bare word is a name or a tag, like an Ansible host or group
		"we":                       "",              // ... matched exactly, not as a glob
		"nginx || db-01":           "web-01,db-01",
		`"api 01"`:                 "api 01",
		"name:web-*":               "web-01,web-02",
		"name:*-0?":                "web-01,web-02,db-01",
		"hostname:10.0.1.*":        "web-01,web-02",
		"tags:web":                 "web-01,web-02",
		"tags:n*":                  "web-01",
		"env=prod":                 "web-01,db-01",
		"env!=prod":                "web-02,api 01", // missing attribute counts as not equal
		"region=us-*":              "web-01,web-02",
		`owner="team a"`:           "db-01",
		"tags:web && env=prod":     "web-01",
		"tags:db || tags:nginx":    "web-01,db-01",
		"!tags:web":                "db-01,api 01",
		"tags:db && !tags:replica": "",
		"(region=us-east-1 || region=us-west-2) && tags:web": "web-01,web-02",
		"tags:web || tags:db && env=prod":                    "web-01,web-02,db-01", // && binds tighter
		"!!tags:web":                                         "web-01,web-02",
		"  tags:web  &&env=staging ":                         "web-02",
	}
	for filter, want := range cases {
		if got := matching(t, filter); got != want {
			t.Errorf("%q matched [%s], want [%s]", filter, got, want)
		}
	}
}

func TestErrors(t *testing.T) {
	cases := map[string]struct {
		col  int
		frag string
	}{
		"tags:web & env=prod": {10, "use &&"},
		"a | b":               {3, "use ||"},
		"tags:":               {6, "expected a value"},
		"(tags:web":           {10, "expected )"},
		"tags:web)":           {9, "expected &&, || or end"},
		"color:red":           {1, `unknown field "color"`},
		`owner="team a`:       {7, "unterminated string"},
		"&& a":                {1, "expected a node name"},
		"a b":                 {3, "expected &&, || or end"},
		`"x":y`:               {1, "can't be quoted"},
		"env=":                {5, "expected a value"},
	}
	for filter, want := range cases {
		_, err := Parse(filter)
		var fe *Error
		if !errors.As(err, &fe) {
			t.Errorf("%q: err = %v, want *Error", filter, err)
			continue
		}
		if fe.Column != want.col || !strings.Contains(fe.Msg, want.frag) {
			t.Errorf("%q: got column %d %q, want column %d containing %q", filter, fe.Column, fe.Msg, want.col, want.frag)
		}
	}
	if _, err := Parse(strings.Repeat("(", 200) + "a" + strings.Repeat(")", 200)); err == nil {
		t.Error("deep nesting accepted")
	}
	if _, err := Parse(strings.Repeat("a||", 2000) + "a"); err == nil {
		t.Error("overlong filter accepted")
	}
}

func TestGlob(t *testing.T) {
	cases := []struct {
		p, s string
		want bool
	}{
		{"*", "", true}, {"*", "anything", true}, {"a*", "abc", true}, {"a*c", "abbbc", true},
		{"a*c", "abd", false}, {"?", "x", true}, {"?", "", false}, {"a?c", "abc", true},
		{"*.example.com", "web.example.com", true}, {"*.example.com", "example.com", false},
		{"a/b*", "a/b/c", true}, {"Web", "web", false}, {"**", "x", true}, {"*a*a*", "banana", true},
	}
	for _, c := range cases {
		if got := Glob(c.p, c.s); got != c.want {
			t.Errorf("Glob(%q, %q) = %v", c.p, c.s, got)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{"tags:web && env=prod", "!(a || b)", `owner="x y"`, "name:*", "*", "a&", "(((", `"\"`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		e, err := Parse(s)
		if err != nil {
			var fe *Error
			if !errors.As(err, &fe) {
				t.Fatalf("non-syntax error %v", err)
			}
			return
		}
		for _, n := range nodes {
			e.Match(n)
		}
	})
}
