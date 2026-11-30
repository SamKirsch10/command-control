package workerapi

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/samkirsch10/command-control/internal/jobs"
)

// ErrLeaseLost is returned by Reporter.Started when the execution is no
// longer assigned to the worker (its lease expired and it was requeued).
// The worker must not run it.
var ErrLeaseLost = errors.New("the execution is no longer assigned to this worker")

// WorkerInfo is what dispatch knows about a worker.
type WorkerInfo struct {
	Name string
	// Labels are effective labels (pinned labels already applied).
	Labels       map[string]string
	Capabilities []string
	Capacity     int
	// Embedded is the worker inside a standalone process.
	Embedded bool
}

// Ineligible explains why a worker can't run a spec, or returns "".
func (w WorkerInfo) Ineligible(sp jobs.Spec) string {
	for _, k := range slices.Sorted(maps.Keys(sp.WorkerSelector)) {
		want := sp.WorkerSelector[k]
		if k == jobs.WorkerNameLabel {
			if w.Name != want {
				return "not worker " + want
			}
			continue
		}
		if v, ok := w.Labels[k]; !ok || v != want {
			return fmt.Sprintf("no label %s=%s", k, want)
		}
	}
	for _, alts := range sp.Requirements() {
		if !slices.ContainsFunc(alts, func(c string) bool { return slices.Contains(w.Capabilities, c) }) {
			return "can't " + capabilityNeed(alts)
		}
	}
	return ""
}

func capabilityNeed(alts []string) string {
	switch {
	case len(alts) == 2:
		return "run Ansible (needs ansible-core or a container runtime)"
	case alts[0] == jobs.CapabilityAnsibleHost:
		return "run Ansible on the host (ansible-host)"
	case alts[0] == jobs.CapabilityAnsibleContainer:
		return "run Ansible in a container (ansible-container)"
	}
	return "use " + strings.Join(alts, " or ")
}
