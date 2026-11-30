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
kind: Schedule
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
	want := []string{"bad.yaml:6: field stepz not found", "bad.yaml:8: apiVersion must be", "bad.yaml:11: Schedule resources aren't supported yet", "bad.yaml:17: did not find expected"}
	for i, w := range want {
		if !strings.HasPrefix(probs[i].Error(), w) {
			t.Errorf("problem %d = %q, want prefix %q", i, probs[i].Error(), w)
		}
	}
}
