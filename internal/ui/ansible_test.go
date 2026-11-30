package ui

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/store"
)

func TestAnsibleStepInEditorAndRun(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	resp, body := e.do(pa, "POST", "/projects/web/credentials/new", url.Values{
		"type": {"ansible-vault"}, "name": {"vault"}, "secret.vault_password": {"pw"},
	})
	wantRedirect(t, resp, body, "/projects/web/credentials/vault")

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ansible.cfg"), []byte("[defaults]\ngathering = explicit\n[connection]\npipelining = True\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pb := filepath.Join(dir, "site.yml")
	if err := os.WriteFile(pb, []byte("- hosts: web\n  tasks:\n    - ansible.builtin.debug:\n        msg: \"deploying {{ version }} to {{ inventory_hostname }}\"\n    - ansible.builtin.set_stats:\n        data: {version: \"{{ version }}\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	form := url.Values{
		"name": {"deploy"}, "inventory": {"prod"}, "parallelism": {"2"}, "order": {"step-first"}, "node_failure": {"stop"}, "concurrency": {"allow"},
		"options_count": {"1"}, "opt.0.name": {"version"}, "opt.0.type": {"string"}, "opt.0.default": {"1.0"},
		"steps_count": {"1"}, "step.0.name": {"Deploy"}, "step.0.kind": {"ansible"}, "step.0.on_error": {"fail"},
		"step.0.playbook": {"site.yml"}, "step.0.runtime": {"host"}, "step.0.pull": {"missing"},
		"step.0.extra_vars": {"version=${option.version}\nbad-name=x"}, "step.0.skip_tags": {"a, b"}, "step.0.verbosity": {"7"},
		"step.0.vault_credentials": {"key"}, "step.0.registry_credential": {"nope"},
		"tab": {"form"}, "op": {"save"},
	}
	resp, body = e.do(pa, "POST", "/projects/web/jobs/new", form)
	for _, want := range []string{"required: name the repository the file is in", "is not a valid variable name", "must be between 0 and 4",
		"credential key is a ssh-key credential, not ansible-vault", "no credential named nope"} {
		if !strings.Contains(body, want) {
			t.Errorf("save with problems: %d, lacks %q", resp.StatusCode, want)
		}
	}

	// Ansible can't find Python on the test "hosts" by itself everywhere;
	// extra vars take precedence over everything.
	py, _ := filepath.Abs(filepath.Join(filepath.Dir(os.Getenv("COMMAND_CONTROL_TEST_ANSIBLE")), "python3"))
	form.Set("step.0.playbook", pb)
	form.Set("step.0.extra_vars", "version=${option.version}\nansible_python_interpreter="+py)
	form.Set("step.0.verbosity", "")
	form.Set("step.0.vault_credentials", "vault")
	form.Set("step.0.registry_credential", "")
	form.Set("op", "tab-yaml")
	_, body = e.do(pa, "POST", "/projects/web/jobs/new", form)
	yamlText := htmlTextarea(t, body, "yaml")
	for _, want := range []string{"ansible:", "playbook: " + pb, "runtime: host", "- a", "vault_credentials:"} {
		if !strings.Contains(yamlText, want) {
			t.Errorf("yaml lacks %q:\n%s", want, yamlText)
		}
	}
	form.Set("op", "save")
	resp, body = e.do(pa, "POST", "/projects/web/jobs/new", form)
	wantRedirect(t, resp, body, "/projects/web/jobs/deploy")
	if _, body = e.do(pa, "GET", "/projects/web/jobs/deploy", nil); !strings.Contains(body, "Ansible playbook <code>"+pb+"</code>") {
		t.Errorf("job page doesn't describe the Ansible step:\n%s", body)
	}
	_, body = e.do(pa, "GET", "/projects/web/jobs/deploy/edit", nil)
	if !strings.Contains(body, `value="`+pb+`"`) || !strings.Contains(body, `<option value="ansible" selected>`) || !strings.Contains(body, `value="a, b"`) {
		t.Fatalf("editor doesn't show the Ansible step:\n%s", body)
	}

	bin := os.Getenv("COMMAND_CONTROL_TEST_ANSIBLE")
	if bin == "" {
		t.Skip("set COMMAND_CONTROL_TEST_ANSIBLE to run the playbook")
	}
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	resp, _ = e.do(pa, "POST", "/projects/web/jobs/deploy/run", url.Values{"opt.version": {"2.5"}})
	m := executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusSeeOther || m == nil {
		t.Fatalf("run: %d", resp.StatusCode)
	}
	summary := e.waitFinished(pa, m[1])
	if _, page := e.do(pa, "GET", "/projects/web/executions/"+m[1], nil); !strings.Contains(page, `data-self-labeled-steps="0"`) {
		t.Errorf("Ansible step not marked as self-labeled")
	}
	_, text := e.do(pa, "GET", "/projects/web/executions/"+m[1]+"/output.txt", nil)
	if !strings.Contains(summary, "status-succeeded") || !strings.Contains(text, "deploying 2.5 to web-02") || !strings.Contains(summary, "2.5") {
		t.Fatalf("summary:\n%s\noutput:\n%s", summary, text)
	}
}
