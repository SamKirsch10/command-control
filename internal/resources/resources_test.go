package resources

import (
	"strings"
	"testing"
)

func TestParseFile(t *testing.T) {
	data := `# jobs and inventories
apiVersion: command-control/v1
kind: Job
metadata:
  name: deploy
  description: Deploy the app
spec:
  targets: {inventory: prod}
  steps:
    - ansible: {playbook: playbooks/site.yml}
---
apiVersion: command-control/v1
kind: Inventory
metadata: {name: prod}
spec:
  kind: ansible-file
  repository: infra
  path: inventory/hosts.ini
---
apiVersion: command-control/v1
kind: Inventory
metadata: {name: lab}
spec:
  default_port: 2222
  nodes:
    - {name: lab-01, hostname: 10.0.0.1, tags: [lab]}
---
# only a comment
`
	rs, probs := ParseFile("jobs.yaml", []byte(data))
	if len(probs) != 0 {
		t.Fatalf("problems: %v", probs)
	}
	if len(rs) != 3 || rs[0].Key() != "Job/deploy" || rs[0].Description != "Deploy the app" || rs[0].Line != 2 {
		t.Fatalf("resources = %+v", rs)
	}
	if rs[0].Job.Strategy.Parallelism != 1 || rs[0].Job.Steps[0].Ansible.Runtime != "auto" {
		t.Errorf("job not normalized: %+v", rs[0].Job)
	}
	if inv := rs[1].Inventory; rs[1].Line != 12 || inv.Kind != "ansible-file" || inv.Repository != "infra" || inv.Runtime != "auto" {
		t.Errorf("inventory = %+v at line %d", inv, rs[1].Line)
	}
	if inv := rs[2].Inventory; inv.Kind != "static" || inv.DefaultPort != 2222 || inv.Nodes[0].Tags[0] != "lab" {
		t.Errorf("static inventory = %+v", inv)
	}
}

func TestParseProblems(t *testing.T) {
	data := `apiVersion: command-control/v1
kind: Job
metadata: {name: a}
spec:
  targets: {inventory: prod}
  stepz: []
---
apiVersion: command-control/v2
kind: Job
---
apiVersion: command-control/v1
kind: Cron
---
apiVersion: command-control/v1
kind: Inventory
metadata: {name: x}
spec:
  nodes: [oops
`
	rs, probs := ParseFile("bad.yaml", []byte(data))
	if len(rs) != 0 || len(probs) != 4 {
		t.Fatalf("resources %+v, problems %v", rs, probs)
	}
	want := []string{"bad.yaml:6: field stepz not found", "bad.yaml:8: apiVersion must be", "bad.yaml:11: kind must be Job, Inventory, Schedule, Webhook or ChainRule", "bad.yaml:17: did not find expected"}
	for i, w := range want {
		if !strings.HasPrefix(probs[i].Error(), w) {
			t.Errorf("problem %d = %q, want prefix %q", i, probs[i].Error(), w)
		}
	}
}

func TestParseTriggers(t *testing.T) {
	data := `apiVersion: command-control/v1
kind: Schedule
metadata: {name: nightly}
spec:
  job: backup
  cron: "0 2 * * *"
  timezone: Europe/Berlin
  options: {env: prod}
---
apiVersion: command-control/v1
kind: Webhook
metadata: {name: deploy-on-push}
spec:
  job: deploy-app
  auth: { type: hmac-sha256, header: X-Hub-Signature-256, credential: github-hook-secret }
  filters:
    - value: "${header.X-GitHub-Event}"
      equals: push
  options:
    commit: "${payload.after}"
---
apiVersion: command-control/v1
kind: ChainRule
metadata: {name: build-then-deploy}
spec:
  from: build-artifact
  to: deploy-artifact
  options:
    version: "${parent.outputs.version}"
`
	rs, probs := ParseFile("triggers.yaml", []byte(data))
	if len(probs) != 0 || len(rs) != 3 {
		t.Fatalf("resources %+v, problems %v", rs, probs)
	}
	if s := rs[0].Schedule; s == nil || s.Misfire != "skip" || !*s.Enabled || s.Options["env"] != "prod" {
		t.Fatalf("schedule = %+v", rs[0].Schedule)
	}
	if w := rs[1].Webhook; w == nil || w.Auth.Credential != "github-hook-secret" || *w.Filters[0].Equals != "push" {
		t.Fatalf("webhook = %+v", rs[1].Webhook)
	}
	if c := rs[2].ChainRule; c == nil || c.On != "succeeded" || c.Options["version"] == "" {
		t.Fatalf("chain rule = %+v", rs[2].ChainRule)
	}
}

func TestSplitDocumentsPreservesIndentedMarkers(t *testing.T) {
	data := `apiVersion: command-control/v1
kind: Job
metadata: {name: script-with-dashes}
spec:
  targets: {inventory: prod}
  steps:
    - id: s1
      command: |
        echo "---"
        ---
        ...
        echo done
`
	rs, probs := ParseFile("job.yaml", []byte(data))
	if len(probs) != 0 || len(rs) != 1 || rs[0].Job == nil {
		t.Fatalf("resources=%+v probs=%v", rs, probs)
	}
	if !strings.Contains(rs[0].Job.Steps[0].Command, "\n---\n") || !strings.Contains(rs[0].Job.Steps[0].Command, "\n...\n") {
		t.Fatalf("command lost indented markers: %q", rs[0].Job.Steps[0].Command)
	}
}
