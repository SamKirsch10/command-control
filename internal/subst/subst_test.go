package subst

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func resolver(values map[string]string) Resolver {
	return func(r Ref) (string, error) {
		v, ok := values[r.Namespace+"."+r.Path]
		if !ok {
			return "", &ErrUnresolved{Ref: r, Reason: "not defined"}
		}
		return v, nil
	}
}

func TestExpand(t *testing.T) {
	vals := map[string]string{"option.service": "nginx", "option.evil": "x; rm -rf / #'", "node.hostname": "10.0.0.1", "option.flags": "-v -n"}
	cases := []struct {
		in    string
		shell bool
		want  string
	}{
		{"systemctl restart ${option.service}", true, "systemctl restart 'nginx'"},
		{"echo ${option.evil}", true, `echo 'x; rm -rf / #'\'''`},
		{"ls ${raw:option.flags} /", true, "ls -v -n /"},
		{"echo $HOME ${HOME} ${PATH:-x}", true, "echo $HOME ${HOME} ${PATH:-x}"},
		{"echo $${option.service}", true, "echo ${option.service}"},
		{"${option.service}-${node.hostname}", false, "nginx-10.0.0.1"},
		{"unterminated ${option.service", true, "unterminated ${option.service"},
		{"", true, ""},
	}
	for _, c := range cases {
		got, err := Expand(c.in, c.shell, resolver(vals))
		if err != nil || got != c.want {
			t.Errorf("Expand(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	_, err := Expand("x ${option.missing}", true, resolver(vals))
	var ue *ErrUnresolved
	if !errors.As(err, &ue) || ue.Ref.Path != "missing" {
		t.Fatalf("missing ref: %v", err)
	}
}

func TestQuotedValuesAreInertInARealShell(t *testing.T) {
	values := []string{"plain", "a b", "it's", `"double"`, "$(whoami)", "`id`", "a;b", "*", "\n", "", "\\", `\"`, "$HOME", "'; echo pwned; '"}
	// Each template prints the value between brackets, however it is quoted.
	templates := []string{
		"printf '[%s]' ${option.v}",
		`printf '[%s]' "${option.v}"`,
		"printf '[%s]' '${option.v}'",
		`printf '[%s]' "pre ${option.v} post"`,
		"printf '[%s]' 'pre ${option.v} post'",
		`printf '[%s]' pre\'"${option.v}"`, // escaped quote outside, then a double-quoted ref
		`printf '[%s]' \${option.v}`,
		`printf '[%s]' "C:\${option.v}"`,
		`printf '[%s]' "\${option.v}"`,
		`printf '[%s]' \\${option.v}`,
	}
	wants := []func(v string) string{
		func(v string) string { return "[" + v + "]" },
		func(v string) string { return "[" + v + "]" },
		func(v string) string { return "[" + v + "]" },
		func(v string) string { return "[pre " + v + " post]" },
		func(v string) string { return "[pre " + v + " post]" },
		func(v string) string { return "[pre'" + v + "]" },
		func(v string) string { return "[\\" + v + "]" },
		func(v string) string { return "[C:\\" + v + "]" },
		func(v string) string { return "[\\" + v + "]" },
		func(v string) string { return "[\\" + v + "]" },
	}
	for i, tmpl := range templates {
		for _, v := range values {
			cmd, err := Expand(tmpl, true, resolver(map[string]string{"option.v": v}))
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("/bin/sh", "-c", cmd).Output()
			if want := wants[i](v); err != nil || string(out) != want {
				t.Errorf("template %q, value %q: got %q (%v), want %q, via %q", tmpl, v, out, err, want, cmd)
			}
		}
	}
}

func TestRefs(t *testing.T) {
	refs := Refs("a ${option.x} ${HOME} ${raw:steps.build.outputs.v} $${option.y}")
	if len(refs) != 2 || refs[0].Path != "x" || !refs[1].Raw || refs[1].Namespace != "steps" || refs[1].Path != "build.outputs.v" {
		t.Fatalf("refs = %+v", refs)
	}
	if !strings.HasPrefix(refs[1].Text, "${raw:") {
		t.Fatalf("text = %q", refs[1].Text)
	}
}
