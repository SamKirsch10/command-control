// Package jobs defines job specifications (sdd/jobs.md): their YAML and JSON
// form (D-045), defaults, and structural validation. Checks that need the
// database (does the inventory exist?) live in internal/service.
package jobs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/samkirsch10/command-control/internal/inventory/filter"
	"github.com/samkirsch10/command-control/internal/names"
	"github.com/samkirsch10/command-control/internal/subst"
)

// Option types (D-047).
const (
	OptionString    = "string"
	OptionInt       = "int"
	OptionBool      = "bool"
	OptionEnum      = "enum"
	OptionMultiEnum = "multi-enum"
	OptionSecret    = "secret"
	OptionNodeList  = "node-list"
	// OptionNodeFilter is a node filter ANDed with targets.filter at run time.
	OptionNodeFilter = "node-filter"
)

// OptionTypes lists the option types in display order.
var OptionTypes = []string{OptionString, OptionInt, OptionBool, OptionEnum, OptionMultiEnum, OptionSecret, OptionNodeList, OptionNodeFilter}

// Strategy values (D-042, D-043) and policies.
const (
	OrderStepFirst = "step-first"
	OrderNodeFirst = "node-first"

	NodeFailureStop     = "stop"
	NodeFailureContinue = "continue"

	OnErrorFail     = "fail"
	OnErrorContinue = "continue"
	OnErrorRetry    = "retry"

	ConcurrencyAllow = "allow"
	ConcurrencySkip  = "skip"
	ConcurrencyQueue = "queue"
)

// Spec is a job definition's spec.
type Spec struct {
	Options     []Option `json:"options,omitempty" yaml:"options,omitempty"`
	Targets     Targets  `json:"targets" yaml:"targets"`
	Strategy    Strategy `json:"strategy" yaml:"strategy"`
	Timeout     Duration `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Concurrency string   `json:"concurrency,omitempty" yaml:"concurrency,omitempty"`
	// MaxConcurrent limits running executions of this job (0: no limit, D-033).
	MaxConcurrent int `json:"max_concurrent,omitempty" yaml:"max_concurrent,omitempty"`
	// Become and BecomeUser are defaults for every step (D-048).
	Become     bool   `json:"become,omitempty" yaml:"become,omitempty"`
	BecomeUser string `json:"become_user,omitempty" yaml:"become_user,omitempty"`
	// WorkerSelector labels must all be on the worker that runs the job.
	WorkerSelector map[string]string `json:"worker_selector,omitempty" yaml:"worker_selector,omitempty"`
	// Idempotent acknowledges that re-running the job is safe; RetryLost
	// requires it (D-037, RTY-2).
	Idempotent bool       `json:"idempotent,omitempty" yaml:"idempotent,omitempty"`
	RetryLost  *RetryLost `json:"retry_lost,omitempty" yaml:"retry_lost,omitempty"`
	Steps      []Step     `json:"steps" yaml:"steps"`
	// Outputs are the job's public outputs, templates over its steps and
	// options, evaluated when it finishes (D-026).
	Outputs map[string]string `json:"outputs,omitempty" yaml:"outputs,omitempty"`
	// InventorySync is the task of an inventory sync (an execution of kind
	// system, D-024). It is internal: job definitions can't set it.
	InventorySync *InventorySync `json:"inventory_sync,omitempty" yaml:"-"`
}

// InventorySync runs ansible-inventory --list for an Ansible inventory.
type InventorySync struct {
	InventoryID string `json:"inventory_id"`
	// Kind is ansible-file or ansible-plugin.
	Kind string `json:"kind"`
	// Repository and Path locate the inventory file or directory, or a
	// plugin config file. Config is an inline plugin config (YAML).
	Repository string `json:"repository,omitempty"`
	Path       string `json:"path,omitempty"`
	Plugin     string `json:"plugin,omitempty"`
	Config     string `json:"config,omitempty"`
	// EnvCredentials are generic credentials exported as environment
	// variables for plugins (INV-P3).
	EnvCredentials   []string `json:"env_credentials,omitempty"`
	VaultCredentials []string `json:"vault_credentials,omitempty"`
	Runtime          string   `json:"runtime"`
	Image            string   `json:"image,omitempty"`
	Pull             string   `json:"pull,omitempty"`
}

// RetryLost re-queues an execution whose worker was lost mid-run (D-037).
type RetryLost struct {
	Attempts int `json:"attempts" yaml:"attempts"`
}

// Worker capabilities (sdd/execution.md#dispatch).
const (
	CapabilitySSH              = "ssh"
	CapabilityAnsibleHost      = "ansible-host"
	CapabilityAnsibleContainer = "ansible-container"
	// CapabilityActions: the worker runs job, sync and refresh steps (D-111).
	CapabilityActions = "actions"
)

// Requirements lists what a worker must support to run the spec: each
// entry is a set of alternatives, one of which the worker must have.
func (s Spec) Requirements() [][]string {
	var out [][]string
	add := func(alts ...string) {
		for _, r := range out {
			if slices.Equal(r, alts) {
				return
			}
		}
		out = append(out, alts)
	}
	if t := s.InventorySync; t != nil {
		switch t.Runtime {
		case RuntimeHost:
			add(CapabilityAnsibleHost)
		case RuntimeContainer:
			add(CapabilityAnsibleContainer)
		default:
			add(CapabilityAnsibleHost, CapabilityAnsibleContainer)
		}
	}
	for _, st := range s.Steps {
		switch {
		case st.IsAction():
			add(CapabilityActions)
		case st.Ansible == nil:
			add(CapabilitySSH)
		case st.Ansible.Runtime == RuntimeHost:
			add(CapabilityAnsibleHost)
		case st.Ansible.Runtime == RuntimeContainer:
			add(CapabilityAnsibleContainer)
		default:
			add(CapabilityAnsibleHost, CapabilityAnsibleContainer)
		}
	}
	return out
}

// WorkerNameLabel is a label every worker has, set to its name, so a
// worker_selector can pick one worker. Workers and join tokens can't set it.
const WorkerNameLabel = "worker"

var (
	labelKeyRe   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._/-]{0,62})$`)
	labelValueRe = regexp.MustCompile(`^[A-Za-z0-9._:/-]{0,63}$`)
)

func checkRepositoryName(p *problems, path, name string) {
	if name != "" && !names.Valid(name) {
		p.add(path, "%q is not a repository name", name)
	}
}

// CleanRepoPath tidies a path in a repository as people type it:
// "./inventory/prod/" becomes "inventory/prod".
func CleanRepoPath(p string) string {
	p = strings.TrimSpace(p)
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	return p
}

// RepoPath reports whether p is a clean relative path inside a repository.
func RepoPath(p string) bool {
	return p != "" && !strings.HasPrefix(p, "/") && filepath.Clean(p) == p && p != "." &&
		!strings.HasPrefix(p, "../") && p != ".." && !strings.ContainsAny(p, "\x00\n\\")
}

// Repositories lists the repositories the spec's steps use; "" means the
// repository the job is defined in.
func (s Spec) Repositories() []string {
	var out []string
	add := func(name string) {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	for _, st := range s.Steps {
		switch {
		case st.Ansible != nil && !strings.HasPrefix(st.Ansible.Playbook, "/"):
			add(st.Ansible.Repository)
		case st.Script != nil && st.Script.Path != "":
			add(st.Script.Repository)
		case st.Sync != nil:
			add(st.Sync.Repository)
		}
	}
	if t := s.InventorySync; t != nil && t.Repository != "" {
		add(t.Repository)
	}
	return out
}

// ValidLabel checks a worker label or selector entry.
func ValidLabel(k, v string) error {
	if !labelKeyRe.MatchString(k) {
		return fmt.Errorf("label %q: keys are up to 63 letters, digits and . _ / -, starting with a letter or digit", k)
	}
	if !labelValueRe.MatchString(v) {
		return fmt.Errorf("label %s=%q: values are up to 63 letters, digits and . _ : / -", k, v)
	}
	return nil
}

// Option is a typed job input.
type Option struct {
	Name        string   `json:"name" yaml:"name"`
	Type        string   `json:"type,omitempty" yaml:"type,omitempty"`
	Description string   `json:"description,omitempty" yaml:"description,omitempty"`
	Required    bool     `json:"required,omitempty" yaml:"required,omitempty"`
	Default     string   `json:"default,omitempty" yaml:"default,omitempty"`
	Choices     []string `json:"choices,omitempty" yaml:"choices,omitempty"`
	Pattern     string   `json:"pattern,omitempty" yaml:"pattern,omitempty"`
}

// Targets selects the nodes a job runs on.
type Targets struct {
	Inventory string `json:"inventory" yaml:"inventory"`
	Filter    string `json:"filter,omitempty" yaml:"filter,omitempty"`
}

// TargetFilter is the filter a run with these option values targets:
// targets.filter narrowed by every node-filter option that has a value.
func (sp Spec) TargetFilter(options map[string]string) string {
	parts := []string{sp.Targets.Filter}
	for _, o := range sp.Options {
		if o.Type == OptionNodeFilter {
			parts = append(parts, options[o.Name])
		}
	}
	return AndFilters(parts...)
}

// AndFilters joins filters with &&; empty ones match everything and are
// left out.
func AndFilters(filters ...string) string {
	var parts []string
	for _, f := range filters {
		if f = strings.TrimSpace(f); f != "" {
			parts = append(parts, f)
		}
	}
	if len(parts) == 1 {
		return parts[0]
	}
	for i, f := range parts {
		parts[i] = "(" + f + ")"
	}
	return strings.Join(parts, " && ")
}

// Strategy controls how steps run across nodes.
type Strategy struct {
	Parallelism int    `json:"parallelism,omitempty" yaml:"parallelism,omitempty"`
	Order       string `json:"order,omitempty" yaml:"order,omitempty"`
	NodeFailure string `json:"node_failure,omitempty" yaml:"node_failure,omitempty"`
}

// Step is one unit of work. Exactly one of Command and Script is set.
type Step struct {
	ID         string   `json:"id,omitempty" yaml:"id,omitempty"`
	Name       string   `json:"name,omitempty" yaml:"name,omitempty"`
	Command    string   `json:"command,omitempty" yaml:"command,omitempty"`
	Script     *Script  `json:"script,omitempty" yaml:"script,omitempty"`
	Timeout    Duration `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	OnError    string   `json:"on_error,omitempty" yaml:"on_error,omitempty"`
	Retry      *Retry   `json:"retry,omitempty" yaml:"retry,omitempty"`
	Become     *bool    `json:"become,omitempty" yaml:"become,omitempty"`
	BecomeUser string   `json:"become_user,omitempty" yaml:"become_user,omitempty"`
	Ansible    *Ansible `json:"ansible,omitempty" yaml:"ansible,omitempty"`
	// Job, Sync and Refresh are action steps (D-111): the server carries
	// them out once for the whole job, and the step waits for the result.
	Job     *JobAction     `json:"job,omitempty" yaml:"job,omitempty"`
	Sync    *SyncAction    `json:"sync,omitempty" yaml:"sync,omitempty"`
	Refresh *RefreshAction `json:"refresh,omitempty" yaml:"refresh,omitempty"`
}

// JobAction runs another job in the project and waits for it; the step
// fails unless it succeeds, and the job's outputs become the step's.
type JobAction struct {
	Name string `json:"name" yaml:"name"`
	// Options are values or templates: ${option.x}, ${steps.<id>.outputs.<key>}.
	Options map[string]string `json:"options,omitempty" yaml:"options,omitempty"`
}

// SyncAction syncs a repository now; later steps use the synced commit.
type SyncAction struct {
	// Repository is "" for the repository the job is defined in.
	Repository string `json:"repository,omitempty" yaml:"repository,omitempty"`
}

// RefreshAction refreshes an Ansible inventory (re-reads its file or
// re-runs its plugin) and waits for it.
type RefreshAction struct {
	Inventory string `json:"inventory" yaml:"inventory"`
}

// Ansible runtimes (D-005, D-028) and image pull policies (D-023).
const (
	RuntimeAuto      = "auto"
	RuntimeHost      = "host"
	RuntimeContainer = "container"

	PullMissing = "missing"
	PullAlways  = "always"
	PullNever   = "never"
)

// Ansible runs ansible-playbook on the worker against the step's nodes.
// Unlike command and script steps it runs once for all nodes (or once per
// node in node-first order).
type Ansible struct {
	// Playbook is a path in Repository, or an absolute path on the worker
	// (D-081). The repository's root, or for a worker path the playbook's
	// directory, is the Ansible project directory: its ansible.cfg, roles/
	// and group_vars/ are used.
	Playbook string `json:"playbook" yaml:"playbook"`
	// Repository names a repository of the project. In a job defined in a
	// repository, a relative playbook without it is in that repository.
	Repository string `json:"repository,omitempty" yaml:"repository,omitempty"`
	Runtime    string `json:"runtime,omitempty" yaml:"runtime,omitempty"`
	// Image is the execution environment for the container runtime
	// (default: the worker's ansible.default_image).
	Image string `json:"image,omitempty" yaml:"image,omitempty"`
	Pull  string `json:"pull,omitempty" yaml:"pull,omitempty"`
	// ExtraVars values may use ${...} references; they reach Ansible through
	// a JSON file, never a shell.
	ExtraVars map[string]string `json:"extra_vars,omitempty" yaml:"extra_vars,omitempty"`
	Tags      []string          `json:"tags,omitempty" yaml:"tags,omitempty"`
	SkipTags  []string          `json:"skip_tags,omitempty" yaml:"skip_tags,omitempty"`
	Check     bool              `json:"check,omitempty" yaml:"check,omitempty"`
	Diff      bool              `json:"diff,omitempty" yaml:"diff,omitempty"`
	Verbosity int               `json:"verbosity,omitempty" yaml:"verbosity,omitempty"`
	// VaultCredentials name ansible-vault credentials in the project.
	VaultCredentials []string `json:"vault_credentials,omitempty" yaml:"vault_credentials,omitempty"`
	// RegistryCredential names a registry credential for pulling Image.
	RegistryCredential string `json:"registry_credential,omitempty" yaml:"registry_credential,omitempty"`
}

// Script is an inline script uploaded to each node.
type Script struct {
	Inline string `json:"inline,omitempty" yaml:"inline,omitempty"`
	// Path is a script file in Repository (or, in a job defined in a
	// repository, in that repository).
	Path        string   `json:"path,omitempty" yaml:"path,omitempty"`
	Repository  string   `json:"repository,omitempty" yaml:"repository,omitempty"`
	Interpreter string   `json:"interpreter,omitempty" yaml:"interpreter,omitempty"`
	Args        []string `json:"args,omitempty" yaml:"args,omitempty"`
}

// Retry configures on_error: retry.
type Retry struct {
	Attempts int      `json:"attempts" yaml:"attempts"`
	Delay    Duration `json:"delay,omitempty" yaml:"delay,omitempty"`
}

// Kind reports "command", "script", "ansible", "job", "sync" or "refresh".
func (s Step) Kind() string {
	switch {
	case s.Ansible != nil:
		return "ansible"
	case s.Script != nil:
		return "script"
	case s.Job != nil:
		return "job"
	case s.Sync != nil:
		return "sync"
	case s.Refresh != nil:
		return "refresh"
	}
	return "command"
}

// IsAction reports whether the server carries the step out (job, sync and
// refresh steps) rather than the worker running it on nodes.
func (s Step) IsAction() bool { return s.Job != nil || s.Sync != nil || s.Refresh != nil }

// Label is the step's name, or its ID.
func (s Step) Label() string {
	if s.Name != "" {
		return s.Name
	}
	return s.ID
}

// BecomeFor returns whether and as whom the step escalates privileges.
func (sp Spec) BecomeFor(st Step) (bool, string) {
	become, user := sp.Become, sp.BecomeUser
	if st.Become != nil {
		become = *st.Become
	}
	if st.BecomeUser != "" {
		user = st.BecomeUser
	}
	if user == "" {
		user = "root"
	}
	return become, user
}

// Duration is a time.Duration written as "30s", "5m", "1h30m".
type Duration time.Duration

func (d Duration) String() string {
	if d == 0 {
		return ""
	}
	return FormatDuration(time.Duration(d))
}

// FormatDuration writes a duration compactly: 15m rather than 15m0s, 1h30m
// rather than 1h30m0s.
func FormatDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

func (d *Duration) UnmarshalText(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "0" {
		*d = 0
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q (use e.g. 30s, 5m, 1h)", s)
	}
	*d = Duration(v)
	return nil
}

func (d Duration) IsZero() bool { return d == 0 }

// Normalize fills in defaults so stored specs are explicit.
func (sp *Spec) Normalize() {
	if sp.Strategy.Parallelism == 0 {
		sp.Strategy.Parallelism = 1
	}
	if sp.Strategy.Order == "" {
		sp.Strategy.Order = OrderStepFirst
	}
	if sp.Strategy.NodeFailure == "" {
		sp.Strategy.NodeFailure = NodeFailureStop
	}
	if sp.Concurrency == "" {
		sp.Concurrency = ConcurrencyAllow
	}
	for i := range sp.Options {
		if sp.Options[i].Type == "" {
			sp.Options[i].Type = OptionString
		}
	}
	used := map[string]bool{}
	for i := range sp.Steps {
		st := &sp.Steps[i]
		if st.ID == "" {
			st.ID = uniqueID(slug(st.Name), i, used)
		}
		used[st.ID] = true
		if st.OnError == "" {
			st.OnError = OnErrorFail
		}
		if st.Script != nil && st.Script.Interpreter == "" {
			st.Script.Interpreter = "/bin/sh"
		}
		if st.Script != nil && st.Script.Path != "" {
			st.Script.Path = CleanRepoPath(st.Script.Path)
		}
		if a := st.Ansible; a != nil && !strings.HasPrefix(a.Playbook, "/") && a.Playbook != "" {
			a.Playbook = CleanRepoPath(a.Playbook)
		}
		if a := st.Ansible; a != nil {
			if a.Runtime == "" {
				a.Runtime = RuntimeAuto
			}
			if a.Pull == "" {
				a.Pull = PullMissing
			}
		}
	}
}

func uniqueID(base string, i int, used map[string]bool) string {
	if base == "" {
		base = fmt.Sprintf("step-%d", i+1)
	}
	id := base
	for n := 2; used[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return id
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-")
	}
	return s
}

// Problem is one validation error at a path such as "spec.steps[1].command".
type Problem struct {
	Path    string
	Message string
}

type problems []Problem

func (p *problems) add(path, format string, args ...any) {
	*p = append(*p, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
}

var (
	optionNameRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,63}$`)
	stepIDRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

const (
	maxSteps    = 100
	maxOptions  = 50
	maxTimeout  = 7 * 24 * time.Hour
	maxParallel = 1000
)

// Validate checks a normalized spec. Template references are checked
// against the declared options and earlier steps.
func Validate(sp Spec) []Problem {
	var p problems
	names := map[string]bool{}
	nodeLists := 0
	if len(sp.Options) > maxOptions {
		p.add("spec.options", "at most %d options", maxOptions)
	}
	for i, o := range sp.Options {
		path := fmt.Sprintf("spec.options[%d]", i)
		switch {
		case !optionNameRe.MatchString(o.Name):
			p.add(path+".name", "must be lowercase letters, digits and _, not starting with a digit")
		case names[o.Name]:
			p.add(path+".name", "duplicate option %q", o.Name)
		}
		names[o.Name] = true
		if !slices.Contains(OptionTypes, o.Type) {
			p.add(path+".type", "must be one of %s", strings.Join(OptionTypes, ", "))
		}
		if (o.Type == OptionEnum || o.Type == OptionMultiEnum) && len(o.Choices) == 0 {
			p.add(path+".choices", "required for %s options", o.Type)
		}
		if len(o.Choices) > 0 && o.Type != OptionEnum && o.Type != OptionMultiEnum {
			p.add(path+".choices", "only enum and multi-enum options have choices")
		}
		if o.Pattern != "" {
			if o.Type != OptionString && o.Type != OptionSecret {
				p.add(path+".pattern", "only string and secret options have a pattern")
			} else if _, err := regexp.Compile(o.Pattern); err != nil {
				p.add(path+".pattern", "invalid regular expression: %v", err)
			}
		}
		if o.Type == OptionSecret && o.Default != "" {
			p.add(path+".default", "secret options can't have a default")
		}
		if o.Type == OptionNodeList {
			nodeLists++
			if o.Default != "" {
				p.add(path+".default", "node-list options can't have a default")
			}
		}
		if o.Default != "" && o.Type != OptionSecret && o.Type != OptionNodeList {
			if _, err := o.Coerce([]string{o.Default}); err != nil {
				p.add(path+".default", "%v", err)
			}
		}
	}
	if nodeLists > 1 {
		p.add("spec.options", "at most one node-list option")
	}

	if sp.InventorySync != nil {
		p.add("spec", "inventory_sync is internal to inventory syncs")
	}
	if strings.TrimSpace(sp.Targets.Inventory) == "" {
		p.add("spec.targets.inventory", "required")
	}
	if _, err := filter.Parse(sp.Targets.Filter); err != nil {
		p.add("spec.targets.filter", "%v", err)
	}

	st := sp.Strategy
	if st.Parallelism < 1 || st.Parallelism > maxParallel {
		p.add("spec.strategy.parallelism", "must be between 1 and %d", maxParallel)
	}
	if st.Order != OrderStepFirst && st.Order != OrderNodeFirst {
		p.add("spec.strategy.order", "must be step-first or node-first")
	}
	if st.NodeFailure != NodeFailureStop && st.NodeFailure != NodeFailureContinue {
		p.add("spec.strategy.node_failure", "must be stop or continue")
	}
	if !slices.Contains([]string{ConcurrencyAllow, ConcurrencySkip, ConcurrencyQueue}, sp.Concurrency) {
		p.add("spec.concurrency", "must be allow, skip or queue")
	}
	if sp.MaxConcurrent < 0 {
		p.add("spec.max_concurrent", "must not be negative")
	}
	checkTimeout(&p, "spec.timeout", sp.Timeout)
	if sp.BecomeUser != "" && !userRe.MatchString(sp.BecomeUser) {
		p.add("spec.become_user", "is not a valid user name")
	}
	for _, k := range slices.Sorted(maps.Keys(sp.WorkerSelector)) {
		if err := ValidLabel(k, sp.WorkerSelector[k]); err != nil {
			p.add("spec.worker_selector", "%v", err)
		}
	}
	if r := sp.RetryLost; r != nil {
		switch {
		case !sp.Idempotent:
			p.add("spec.retry_lost", "requires idempotent: true, to acknowledge that running the job twice is safe")
		case r.Attempts < 1 || r.Attempts > 5:
			p.add("spec.retry_lost.attempts", "must be between 1 and 5")
		}
	}

	if len(sp.Steps) == 0 {
		p.add("spec.steps", "a job needs at least one step")
	}
	if len(sp.Steps) > maxSteps {
		p.add("spec.steps", "at most %d steps", maxSteps)
	}
	seen := map[string]bool{}
	for i, s := range sp.Steps {
		path := fmt.Sprintf("spec.steps[%d]", i)
		switch {
		case !stepIDRe.MatchString(s.ID):
			p.add(path+".id", "must be 1-64 lowercase letters, digits, '_' or '-'")
		case seen[s.ID]:
			p.add(path+".id", "duplicate step id %q", s.ID)
		}
		kinds := 0
		for _, set := range []bool{s.Command != "", s.Script != nil, s.Ansible != nil, s.Job != nil, s.Sync != nil, s.Refresh != nil} {
			if set {
				kinds++
			}
		}
		switch {
		case kinds == 0:
			p.add(path, "set command, script, ansible, job, sync or refresh")
		case kinds > 1:
			p.add(path, "set only one of command, script, ansible, job, sync and refresh")
		case s.IsAction():
			validateAction(&p, path, s, sp.Strategy.Order, names, seen)
		case s.Ansible != nil:
			validateAnsible(&p, path+".ansible", *s.Ansible, sp.Strategy.Order, names, seen)
		case s.Script != nil && s.Script.Path != "" && s.Script.Inline != "":
			p.add(path+".script", "set only one of inline and path")
		case s.Script != nil && s.Script.Path != "":
			if !RepoPath(s.Script.Path) {
				p.add(path+".script.path", "must be a relative path in the repository, such as scripts/check.sh")
			}
			checkRepositoryName(&p, path+".script.repository", s.Script.Repository)
		case s.Script != nil && s.Script.Repository != "":
			p.add(path+".script.repository", "only used with path")
		case s.Script != nil && strings.TrimSpace(s.Script.Inline) == "":
			p.add(path+".script.inline", "required")
		}
		if s.Script != nil && strings.ContainsAny(s.Script.Interpreter, "\n'\"") {
			p.add(path+".script.interpreter", "must be a plain command such as /bin/bash or /usr/bin/env python3")
		}
		checkTimeout(&p, path+".timeout", s.Timeout)
		switch s.OnError {
		case OnErrorFail, OnErrorContinue:
			if s.Retry != nil {
				p.add(path+".retry", "only used with on_error: retry")
			}
		case OnErrorRetry:
			if s.Retry == nil || s.Retry.Attempts < 1 || s.Retry.Attempts > 10 {
				p.add(path+".retry.attempts", "must be between 1 and 10")
			} else {
				checkTimeout(&p, path+".retry.delay", s.Retry.Delay)
			}
		default:
			p.add(path+".on_error", "must be fail, continue or retry")
		}
		if s.BecomeUser != "" && !userRe.MatchString(s.BecomeUser) {
			p.add(path+".become_user", "is not a valid user name")
		}
		texts := map[string]string{path + ".command": s.Command}
		if s.Script != nil {
			for j, a := range s.Script.Args {
				texts[fmt.Sprintf("%s.script.args[%d]", path, j)] = a
			}
		}
		for field, text := range texts {
			checkRefs(&p, field, text, names, seen)
		}
		seen[s.ID] = true
	}
	slices.SortStableFunc(p, func(a, b Problem) int { return strings.Compare(a.Path, b.Path) })
	if len(sp.Outputs) > maxJobOutputs {
		p.add("spec.outputs", "at most %d outputs", maxJobOutputs)
	}
	allSteps := map[string]bool{}
	for _, st := range sp.Steps {
		allSteps[st.ID] = true
	}
	for _, k := range slices.Sorted(maps.Keys(sp.Outputs)) {
		path := "spec.outputs." + k
		if !outputNameRe.MatchString(k) {
			p.add("spec.outputs", "%q: names are letters, digits and _, not starting with a digit", k)
			continue
		}
		v := sp.Outputs[k]
		for _, r := range subst.Refs(v) {
			if r.Namespace == "node" {
				p.add(path, "%s: there is no node when the job finishes; use steps.<id>.nodes.<node>.outputs.<key>", r.Text)
			}
		}
		checkRefs(&p, path, v, names, allSteps)
	}
	return p
}

var (
	userRe       = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._@-]{0,63}$`)
	ansibleTagRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	varNameRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	imageRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,254}$`)
)

// ValidImage reports whether image is a safe, syntactically valid container image reference.
func ValidImage(image string) bool { return imageRe.MatchString(image) }

func validateAnsible(p *problems, path string, a Ansible, order string, options, priorSteps map[string]bool) {
	switch {
	case a.Playbook == "":
		p.add(path+".playbook", "required")
	case strings.HasPrefix(a.Playbook, "/"):
		if filepath.Clean(a.Playbook) != a.Playbook || strings.ContainsAny(a.Playbook, "\x00\n") {
			p.add(path+".playbook", "must be a clean absolute path on the worker, such as /srv/ansible/site.yml")
		}
		if a.Repository != "" {
			p.add(path+".playbook", "a playbook in a repository is a relative path, such as playbooks/site.yml")
		}
	case !RepoPath(a.Playbook):
		p.add(path+".playbook", "must be a path in the repository, such as playbooks/site.yml, or an absolute path on the worker")
	}
	checkRepositoryName(p, path+".repository", a.Repository)
	if !slices.Contains([]string{RuntimeAuto, RuntimeHost, RuntimeContainer}, a.Runtime) {
		p.add(path+".runtime", "must be auto, host or container")
	}
	if !slices.Contains([]string{PullMissing, PullAlways, PullNever}, a.Pull) {
		p.add(path+".pull", "must be missing, always or never")
	}
	if a.Image != "" && !ValidImage(a.Image) {
		p.add(path+".image", "is not a valid image reference")
	}
	if a.Verbosity < 0 || a.Verbosity > 4 {
		p.add(path+".verbosity", "must be between 0 and 4")
	}
	for _, t := range append(append([]string{}, a.Tags...), a.SkipTags...) {
		if !ansibleTagRe.MatchString(t) {
			p.add(path+".tags", "%q is not a valid tag", t)
		}
	}
	for k, v := range a.ExtraVars {
		if !varNameRe.MatchString(k) {
			p.add(path+".extra_vars", "%q is not a valid variable name", k)
		}
		vp := path + ".extra_vars." + k
		checkRefs(p, vp, v, options, priorSteps)
		if order != OrderNodeFirst {
			for _, r := range subst.Refs(v) {
				if r.Namespace == "node" {
					p.add(vp, "%s: node values are only available in node-first jobs (Ansible runs once for all nodes); use Ansible's own inventory variables", r.Text)
				}
			}
		}
	}
}

func checkTimeout(p *problems, path string, d Duration) {
	if d < 0 || time.Duration(d) > maxTimeout {
		p.add(path, "must be between 0 and %s", maxTimeout)
	}
}

var (
	jobFields       = map[string]bool{"name": true, "project": true}
	executionFields = map[string]bool{"id": true, "trigger": true, "user": true}
	nodeFields      = map[string]bool{"name": true, "hostname": true, "port": true, "username": true, "tags": true}
)

// checkRefs validates template references in a step's text.
func checkRefs(p *problems, path, text string, options, priorSteps map[string]bool) {
	for _, r := range subst.Refs(text) {
		ok, why := true, ""
		switch r.Namespace {
		case "option":
			ok, why = options[r.Path], "no option named "+r.Path
		case "job":
			ok, why = jobFields[r.Path], "unknown job field "+r.Path
		case "execution":
			ok, why = executionFields[r.Path], "unknown execution field "+r.Path
		case "node":
			ok = nodeFields[r.Path] || (strings.HasPrefix(r.Path, "attr.") && len(r.Path) > 5)
			why = "unknown node field " + r.Path + " (use node.attr.<key> for attributes)"
		case "steps":
			id, rest, _ := strings.Cut(r.Path, ".")
			ok = priorSteps[id] && (strings.HasPrefix(rest, "outputs.") || strings.HasPrefix(rest, "nodes."))
			why = "steps references must name an earlier step: steps.<id>.outputs.<key>"
		default:
			ok, why = false, r.Namespace+" values aren't available in job steps"
		}
		if !ok {
			p.add(path, "%s: %s", r.Text, why)
		}
	}
}

// Coerce validates raw input for the option and returns its canonical
// string form (multi-valued options are comma-joined). It does not apply
// defaults or check required.
func (o Option) Coerce(values []string) (string, error) {
	var vals []string
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				vals = append(vals, part)
			}
		}
	}
	single := strings.Join(values, "")
	switch o.Type {
	case OptionInt:
		if _, err := strconv.Atoi(strings.TrimSpace(single)); err != nil {
			return "", fmt.Errorf("must be a whole number")
		}
		return strings.TrimSpace(single), nil
	case OptionBool:
		b, err := strconv.ParseBool(strings.TrimSpace(single))
		if err != nil {
			return "", fmt.Errorf("must be true or false")
		}
		return strconv.FormatBool(b), nil
	case OptionEnum:
		if !slices.Contains(o.Choices, strings.TrimSpace(single)) {
			return "", fmt.Errorf("must be one of %s", strings.Join(o.Choices, ", "))
		}
		return strings.TrimSpace(single), nil
	case OptionMultiEnum:
		for _, v := range vals {
			if !slices.Contains(o.Choices, v) {
				return "", fmt.Errorf("%q is not one of %s", v, strings.Join(o.Choices, ", "))
			}
		}
		return strings.Join(vals, ","), nil
	case OptionNodeList:
		return strings.Join(vals, ","), nil
	case OptionNodeFilter:
		f := strings.TrimSpace(single)
		if _, err := filter.Parse(f); err != nil {
			return "", fmt.Errorf("invalid filter: %v", err)
		}
		return f, nil
	default: // string, secret
		if o.Pattern != "" {
			re, err := regexp.Compile(o.Pattern)
			if err == nil && !re.MatchString(single) {
				return "", fmt.Errorf("must match %s", o.Pattern)
			}
		}
		return single, nil
	}
}

// --- YAML / JSON documents (D-045)

// APIVersion and Kind identify job documents.
const (
	APIVersion = "command-control/v1"
	KindJob    = "Job"
)

// Document is a job in the D-045 envelope.
type Document struct {
	APIVersion string   `json:"apiVersion" yaml:"apiVersion"`
	Kind       string   `json:"kind" yaml:"kind"`
	Metadata   Metadata `json:"metadata" yaml:"metadata"`
	Spec       Spec     `json:"spec" yaml:"spec"`
}

// Metadata names a job.
type Metadata struct {
	Name        string `json:"name" yaml:"name"`
	Project     string `json:"project,omitempty" yaml:"project,omitempty"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
}

// MarshalYAML renders a job document.
func MarshalYAML(doc Document) ([]byte, error) {
	doc.APIVersion, doc.Kind = APIVersion, KindJob
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

// ParseYAML strictly decodes a job document; unknown fields are errors.
func ParseYAML(data []byte) (Document, error) {
	var doc Document
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		var te *yaml.TypeError
		if errors.As(err, &te) {
			return doc, fmt.Errorf("%s", strings.Join(te.Errors, "; "))
		}
		return doc, err
	}
	if doc.APIVersion != APIVersion {
		return doc, fmt.Errorf("apiVersion must be %s", APIVersion)
	}
	if doc.Kind != KindJob {
		return doc, fmt.Errorf("kind must be %s", KindJob)
	}
	return doc, nil
}

// DecodeJSON strictly decodes a spec stored or received as JSON.
func DecodeJSON(data []byte) (Spec, error) {
	var sp Spec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	err := dec.Decode(&sp)
	return sp, err
}

// validateAction checks a job, sync or refresh step (D-111).
func validateAction(p *problems, path string, s Step, order string, options, priorSteps map[string]bool) {
	if order == OrderNodeFirst {
		p.add(path, "%s steps run once for the whole job, so they need strategy.order: step-first", s.Kind())
	}
	if s.OnError == OnErrorRetry {
		p.add(path+".on_error", "retry isn't available for %s steps; use fail or continue", s.Kind())
	}
	if s.Become != nil || s.BecomeUser != "" {
		p.add(path+".become", "%s steps don't run on nodes", s.Kind())
	}
	switch {
	case s.Job != nil:
		if !names.Valid(s.Job.Name) {
			p.add(path+".job.name", "%s", names.Rule)
		}
		if len(s.Job.Options) > maxStepOptions {
			p.add(path+".job.options", "at most %d options", maxStepOptions)
		}
		for k, v := range s.Job.Options {
			field := path + ".job.options." + k
			if !optionNameRe.MatchString(k) {
				p.add(field, "is not an option name")
			}
			checkRefs(p, field, v, options, priorSteps)
			for _, r := range subst.Refs(v) {
				if r.Namespace == "node" {
					p.add(field, "${node.%s}: job steps run once, not per node", r.Path)
				}
			}
		}
	case s.Sync != nil:
		checkRepositoryName(p, path+".sync.repository", s.Sync.Repository)
	case s.Refresh != nil:
		if !names.Valid(s.Refresh.Inventory) {
			p.add(path+".refresh.inventory", "%s", names.Rule)
		}
	}
}

// maxStepOptions bounds a job step's options.
const maxStepOptions = 50
