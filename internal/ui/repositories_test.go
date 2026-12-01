package ui

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/samkirsch10/command-control/internal/store"
)

func TestRepositoryPages(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)

	dir := t.TempDir()
	repo, _ := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	for name, content := range map[string]string{
		".command-control/jobs.yaml": "apiVersion: command-control/v1\nkind: Job\nmetadata: {name: uptime, description: From Git}\n" +
			"spec:\n  targets: {inventory: prod}\n  steps:\n    - script: {path: scripts/up.sh}\n",
		"scripts/up.sh":       "#!/bin/sh\necho up-from-git\n",
		"inventory/hosts.ini": "[web]\nweb-01\n",
	} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
	}
	wt, _ := repo.Worktree()
	wt.AddWithOptions(&git.AddOptions{All: true})
	wt.Commit("init", &git.CommitOptions{Author: &object.Signature{Name: "alice", When: time.Now()}})

	// Adding a repository shows its webhook secret once and syncs it.
	resp, body := e.do(pa, "POST", "/projects/web/repositories/new", url.Values{"name": {"infra"}, "url": {dir}, "ref": {"main"}, "sync_interval": {"0"}})
	if resp.StatusCode != http.StatusCreated || !strings.Contains(body, "Webhook secret") || !strings.Contains(body, "Synced") ||
		!strings.Contains(body, "+ Job/uptime") || !strings.Contains(body, "/sync-hook") {
		t.Fatalf("add repository: %d\n%s", resp.StatusCode, body)
	}
	if _, body = e.do(pa, "GET", "/projects/web/repositories", nil); !strings.Contains(body, `href="/projects/web/repositories/infra"`) {
		t.Fatal("repositories page doesn't list the repository")
	}

	// The job is read-only, with a way to detach it.
	_, body = e.do(pa, "GET", "/projects/web/jobs/uptime", nil)
	if !strings.Contains(body, "Defined in repository") || !strings.Contains(body, ".command-control/jobs.yaml") ||
		strings.Contains(body, "/jobs/uptime/edit") || !strings.Contains(body, "Detach from the repository") {
		t.Fatalf("job page:\n%s", body)
	}
	// It runs the script from the repository.
	resp, _ = e.do(pa, "POST", "/projects/web/jobs/uptime/run", url.Values{})
	m := executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if m == nil {
		t.Fatalf("run: %d", resp.StatusCode)
	}
	if summary := e.waitFinished(pa, m[1]); !strings.Contains(summary, "status-succeeded") {
		t.Fatalf("run summary:\n%s", summary)
	}
	if _, text := e.do(pa, "GET", "/projects/web/executions/"+m[1]+"/output.txt?timestamps=0", nil); !strings.Contains(text, "up-from-git") {
		t.Fatalf("output:\n%s", text)
	}
	resp, body = e.do(pa, "POST", "/projects/web/jobs/uptime/detach", url.Values{})
	wantRedirect(t, resp, body, "/projects/web/jobs/uptime")
	if _, body = e.do(pa, "GET", "/projects/web/jobs/uptime", nil); strings.Contains(body, "Defined in repository") || !strings.Contains(body, "/jobs/uptime/edit") {
		t.Fatal("detached job still read-only")
	}

	// Vault credentials are picked from the project's vault credentials.
	resp, body = e.do(pa, "POST", "/projects/web/credentials/new", url.Values{"type": {"ansible-vault"}, "name": {"vault-prod"}, "secret.vault_password": {"pw"}})
	wantRedirect(t, resp, body, "/projects/web/credentials/vault-prod")
	if _, body = e.do(pa, "GET", "/projects/web/inventories/new", nil); !strings.Contains(body, `<select id="vault_credentials" name="vault_credentials"`) ||
		!strings.Contains(body, `<option value="vault-prod" >vault-prod</option>`) || strings.Contains(body, `<option value="key" >key</option></select>`) {
		t.Fatalf("vault picker:\n%s", body)
	}

	// An ansible-file inventory from the form; refreshing queues a sync.
	resp, body = e.do(pa, "POST", "/projects/web/inventories/new", url.Values{
		"name": {"ansible"}, "kind": {"ansible-file"}, "repository": {"infra"}, "path": {"inventory/hosts.ini"}, "vault_credentials": {"vault-prod", ""},
		"runtime": {"auto"}, "host_key_policy": {"tofu"}, "default_port": {"22"},
	})
	wantRedirect(t, resp, body, "/projects/web/inventories/ansible")
	_, body = e.do(pa, "GET", "/projects/web/inventories/ansible", nil)
	if !strings.Contains(body, "Ansible inventory file") || !strings.Contains(body, `<dd class="mono">inventory/hosts.ini</dd>`) || !strings.Contains(body, `href="/projects/web/repositories/infra">infra</a>`) ||
		!strings.Contains(body, "Refresh now") || strings.Contains(body, "/nodes/new") {
		t.Fatalf("ansible inventory page:\n%s", body)
	}
	resp, _ = e.do(pa, "POST", "/projects/web/inventories/ansible/refresh", url.Values{})
	m = executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusSeeOther || m == nil {
		t.Fatalf("refresh: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, body = e.do(pa, "GET", "/projects/web/executions/"+m[1], nil); !strings.Contains(body, `Inventory sync: <a class="mono" href="/projects/web/inventories/ansible">`) {
		t.Fatalf("system execution page:\n%s", body)
	}
	_, body = e.do(pa, "GET", "/projects/web/inventories/ansible/edit", nil)
	if !strings.Contains(body, `value="inventory/hosts.ini"`) || !strings.Contains(body, `<option value="ansible-file" selected>`) ||
		!strings.Contains(body, `<option value="vault-prod" selected>vault-prod</option>`) || !strings.Contains(body, "Add another…") {
		t.Fatalf("edit form:\n%s", body)
	}
}
