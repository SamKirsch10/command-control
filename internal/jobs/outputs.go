package jobs

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/samkirsch10/command-control/internal/subst"
)

var outputNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

const maxJobOutputs = 50

// OutputContext is what job outputs are evaluated against when an
// execution finishes (D-026).
type OutputContext struct {
	Options     map[string]string
	JobName     string
	Project     string
	ExecutionID string
	Trigger     string
	User        string
	// Steps holds step outputs: step id -> node -> key -> value.
	Steps map[string]map[string]map[string]string
}

// EvalOutputs evaluates a spec's declared outputs. An output that can't be
// resolved (its step was skipped, or ran on several nodes and the template
// doesn't name one) is left out and explained in a warning (OUT-9).
func EvalOutputs(sp Spec, c OutputContext) (map[string]string, []string) {
	out := map[string]string{}
	var warnings []string
	resolve := func(r subst.Ref) (string, error) {
		fail := func(reason string) (string, error) { return "", &subst.ErrUnresolved{Ref: r, Reason: reason} }
		switch r.Namespace {
		case "option":
			if v, ok := c.Options[r.Path]; ok {
				return v, nil
			}
			return fail("no value")
		case "job":
			switch r.Path {
			case "name":
				return c.JobName, nil
			case "project":
				return c.Project, nil
			}
		case "execution":
			switch r.Path {
			case "id":
				return c.ExecutionID, nil
			case "trigger":
				return c.Trigger, nil
			case "user":
				return c.User, nil
			}
		case "steps":
			parts := strings.Split(r.Path, ".")
			switch {
			case len(parts) == 3 && parts[1] == "outputs":
				v, why := StepOutput(c.Steps[parts[0]], parts[0], parts[2])
				if why != "" {
					return fail(why)
				}
				return v, nil
			case len(parts) == 5 && parts[1] == "nodes" && parts[3] == "outputs":
				if outs, ok := c.Steps[parts[0]][parts[2]]; ok {
					if v, ok := outs[parts[4]]; ok {
						return v, nil
					}
				}
				return fail("step " + parts[0] + " set no output " + parts[4] + " on " + parts[2])
			}
		}
		return fail("not available in job outputs")
	}
	for _, k := range slices.Sorted(maps.Keys(sp.Outputs)) {
		v, err := subst.Expand(sp.Outputs[k], false, resolve)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("output %s is absent: %v", k, err))
			continue
		}
		out[k] = v
	}
	return out, warnings
}

// StepOutput is ${steps.<id>.outputs.<key>} for a step's outputs by node.
// A step that ran on several nodes must be named per node, unless every
// node has the same value (job, sync and refresh steps report theirs on
// each node, D-111). why explains a missing value.
func StepOutput(nodes map[string]map[string]string, stepID, key string) (value, why string) {
	switch len(nodes) {
	case 0:
		return "", "step " + stepID + " didn't run"
	case 1:
		for _, outs := range nodes {
			if v, ok := outs[key]; ok {
				return v, ""
			}
		}
		return "", "step " + stepID + " set no output " + key
	}
	names := slices.Sorted(maps.Keys(nodes))
	first, ok := nodes[names[0]][key]
	same := ok
	for _, n := range names[1:] {
		if v, ok := nodes[n][key]; !ok || v != first {
			same = false
		}
	}
	if same {
		return first, ""
	}
	return "", fmt.Sprintf("step %s ran on %d nodes (%s); name one: steps.%s.nodes.<node>.outputs.%s",
		stepID, len(nodes), strings.Join(names, ", "), stepID, key)
}
