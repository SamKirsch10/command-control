package service

import (
	"strings"
	"testing"
)

func TestReplaceDocument(t *testing.T) {
	file := `# Shop resources
apiVersion: command-control/v1
kind: Inventory
metadata: {name: prod}
spec:
  nodes: [{name: web-01, hostname: 10.0.0.1}]   # keep me
---
# The deploy job: careful!
apiVersion: command-control/v1
kind: Job
metadata: {name: Deploy web app}
spec:
  targets: {inventory: prod}
  steps: [{command: old}]
--- # trailing
apiVersion: command-control/v1
kind: Job
metadata: {name: Other}
spec: {targets: {inventory: prod}, steps: [{command: other}]}
`
	doc := "apiVersion: command-control/v1\nkind: Job\nmetadata:\n  name: Deploy web app\nspec:\n  steps:\n    - command: new\n"
	out, ok := replaceDocument([]byte(file), "Job", "deploy WEB app", []byte(doc))
	if !ok {
		t.Fatal("not found")
	}
	got := string(out)
	for _, want := range []string{"# Shop resources\n", "# keep me", "# The deploy job: careful!\n" + doc, "--- # trailing\n", "command: other", "command: new"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "command: old") {
		t.Fatalf("the old document survived:\n%s", got)
	}
	if _, ok := replaceDocument([]byte(file), "Job", "Missing", []byte(doc)); ok {
		t.Fatal("replaced a document that isn't there")
	}
}
