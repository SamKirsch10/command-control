package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/inventory/filter"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
)

// Dispatcher is the execution engine as the service sees it.
type Dispatcher interface {
	Notify()
	Cancel(ctx context.Context, id string) (bool, error)
}

// UseExecution connects the service to the execution engine and output
// storage. Without it, jobs can be defined but not run.
func (s *Service) UseExecution(d Dispatcher, logs logstore.Store, hub *logstore.Hub) {
	s.dispatcher, s.logs, s.hub = d, logs, hub
}

// JobView is a job with its parsed spec.
type JobView struct {
	store.Job
	Spec jobs.Spec
	// OriginRepository names the repository the job is defined in, or "".
	OriginRepository string
}

// JobInput creates a job.
type JobInput struct {
	Name        string
	Description string
	Spec        jobs.Spec
}

// JobUpdate changes a job's non-nil fields.
type JobUpdate struct {
	Description *string
	Spec        *jobs.Spec
}

func toJobView(j store.Job) (JobView, error) {
	sp, err := jobs.DecodeJSON(j.Spec)
	if err != nil {
		return JobView{}, fmt.Errorf("job %s: stored spec is invalid: %w", j.Name, err)
	}
	return JobView{Job: j, Spec: sp}, nil
}

// ListJobs lists a project's jobs.
func (s *Service) ListJobs(ctx context.Context, project string) ([]JobView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	list, err := s.store.ListJobs(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	repos, err := s.repoNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := make([]JobView, 0, len(list))
	for _, j := range list {
		v, err := toJobView(j)
		if err != nil {
			return nil, err
		}
		v.OriginRepository = originNameFrom(j.Origin, repos)
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) repoNames(ctx context.Context, projectID string) (map[string]string, error) {
	repos, err := s.store.ListRepositories(ctx, projectID)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(repos))
	for _, r := range repos {
		m[r.ID] = r.Name
	}
	return m, nil
}

func originNameFrom(o store.Origin, repos map[string]string) string {
	if !o.FromGit() {
		return ""
	}
	if name, ok := repos[*o.RepositoryID]; ok {
		return name
	}
	return "?"
}

// originName names the repository a resource comes from, or "".
func (s *Service) originName(ctx context.Context, o store.Origin) string {
	if !o.FromGit() {
		return ""
	}
	if r, err := s.store.GetRepository(ctx, *o.RepositoryID); err == nil {
		return r.Name
	}
	return "?"
}

// GetJob returns a job.
func (s *Service) GetJob(ctx context.Context, project, name string) (JobView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return JobView{}, err
	}
	j, err := s.jobByName(ctx, p.ID, name)
	if err != nil {
		return JobView{}, err
	}
	v, err := toJobView(j)
	v.OriginRepository = s.originName(ctx, j.Origin)
	return v, err
}

func (s *Service) jobByName(ctx context.Context, projectID, name string) (store.Job, error) {
	j, err := s.store.GetJobByName(ctx, projectID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Job{}, notFound("job " + name)
	}
	return j, err
}

// ValidateJobSpec normalizes and checks a spec for a project, returning
// field errors with paths like "spec.steps[0].command". The UI uses it to
// validate the editor without saving.
func (s *Service) ValidateJobSpec(ctx context.Context, p store.Project, sp *jobs.Spec) error {
	return s.validateSpec(ctx, p, sp, nil)
}

// validateSpec validates a job spec. gitInventories is set for a job from a
// repository: the inventories defined in the same sync, which it may target
// before they exist. Only such a job may use paths in "its own" repository.
func (s *Service) validateSpec(ctx context.Context, p store.Project, sp *jobs.Spec, gitInventories map[string]bool) error {
	sp.Normalize()
	var v validator
	for _, prob := range jobs.Validate(*sp) {
		v.add(prob.Path, "%s", prob.Message)
	}
	if inv := strings.TrimSpace(sp.Targets.Inventory); inv != "" && !gitInventories[strings.ToLower(inv)] {
		if _, err := s.store.GetInventoryByName(ctx, p.ID, inv); errors.Is(err, store.ErrNotFound) {
			v.add("spec.targets.inventory", "no inventory named %s in project %s", inv, p.Name)
		} else if err != nil {
			return err
		}
	}
	for i, st := range sp.Steps {
		repo, field := "", ""
		switch {
		case st.Ansible != nil && !strings.HasPrefix(st.Ansible.Playbook, "/") && st.Ansible.Playbook != "":
			repo, field = st.Ansible.Repository, fmt.Sprintf("spec.steps[%d].ansible.repository", i)
		case st.Script != nil && st.Script.Path != "":
			repo, field = st.Script.Repository, fmt.Sprintf("spec.steps[%d].script.repository", i)
		case st.Sync != nil:
			repo, field = st.Sync.Repository, fmt.Sprintf("spec.steps[%d].sync.repository", i)
			if repo == "" && gitInventories == nil {
				v.add(field, "required: this job isn't defined in a repository, so name the one to sync")
				continue
			}
		default:
			continue
		}
		switch {
		case repo == "" && gitInventories == nil:
			v.add(field, "required: name the repository the file is in")
		case repo != "":
			if _, err := s.store.GetRepositoryByName(ctx, p.ID, repo); errors.Is(err, store.ErrNotFound) {
				v.add(field, "no repository named %s in project %s", repo, p.Name)
			} else if err != nil {
				return err
			}
		}
	}
	if err := s.checkStepCredentials(ctx, p, *sp, &v); err != nil {
		return err
	}
	return v.err()
}

// validateJobActionStepsWith checks job and refresh steps against existing
// (plus optional batch-defined) jobs, inventories, and chain/step cycle edges.
func (s *Service) validateJobActionStepsWith(ctx context.Context, p store.Project, jobName string, sp jobs.Spec, v *validator,
	batchJobs map[string]jobs.Spec, batchInvs map[string]bool, edges []chainEdge) error {
	for i, st := range sp.Steps {
		if st.Refresh != nil {
			inv := strings.TrimSpace(st.Refresh.Inventory)
			if inv != "" && !batchInvs[strings.ToLower(inv)] {
				if _, err := s.store.GetInventoryByName(ctx, p.ID, inv); errors.Is(err, store.ErrNotFound) {
					v.add(fmt.Sprintf("spec.steps[%d].refresh.inventory", i), "no inventory named %s in project %s", inv, p.Name)
				} else if err != nil {
					return err
				}
			}
		}
		if st.Job != nil && st.Job.Name != "" {
			target := strings.TrimSpace(st.Job.Name)
			field := fmt.Sprintf("spec.steps[%d].job", i)
			var targetSpec jobs.Spec
			var found bool
			if spBatch, ok := batchJobs[strings.ToLower(target)]; ok {
				targetSpec, found = spBatch, true
			} else if tj, err := s.store.GetJobByName(ctx, p.ID, target); err == nil {
				if jv, jerr := toJobView(tj); jerr == nil {
					targetSpec, found = jv.Spec, true
				}
			} else if !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if !found {
				v.add(field+".name", "no job named %s in project %s", target, p.Name)
				continue
			}
			declared := make(map[string]bool, len(targetSpec.Options))
			for _, o := range targetSpec.Options {
				declared[o.Name] = true
			}
			for optName := range st.Job.Options {
				if !declared[optName] {
					v.add(field+".options", "job %s has no option %q", target, optName)
				}
			}
			if jobName != "" {
				if cyc := chainCycle(edges, chainEdge{from: jobName, to: target}); len(cyc) > 0 {
					v.add(field+".name", "would create a cycle: %s", strings.Join(cyc, " -> "))
				} else {
					edges = append(edges, chainEdge{from: jobName, to: target})
				}
			}
		}
	}
	return nil
}

// checkStepCredentials checks that credentials Ansible steps name exist and
// have the right type.
func (s *Service) checkStepCredentials(ctx context.Context, p store.Project, sp jobs.Spec, v *validator) error {
	creds, err := s.store.ListCredentials(ctx, p.ID)
	if err != nil {
		return err
	}
	types := map[string]string{}
	for _, c := range creds {
		types[strings.ToLower(c.Name)] = c.Type
	}
	check := func(path, name, want string) {
		switch t, ok := types[strings.ToLower(name)]; {
		case !ok:
			v.add(path, "no credential named %s in project %s", name, p.Name)
		case t != want:
			v.add(path, "credential %s is a %s credential, not %s", name, t, want)
		}
	}
	for i, st := range sp.Steps {
		a := st.Ansible
		if a == nil {
			continue
		}
		path := fmt.Sprintf("spec.steps[%d].ansible", i)
		for _, name := range a.VaultCredentials {
			check(path+".vault_credentials", name, store.CredentialAnsibleVault)
		}
		if a.RegistryCredential != "" {
			check(path+".registry_credential", a.RegistryCredential, store.CredentialRegistry)
		}
	}
	return nil
}

// checkRefreshStepAccess ensures callers without inventory:plugin:edit cannot
// create or update a job that refreshes an ansible-plugin inventory.
func (s *Service) checkRefreshStepAccess(ctx context.Context, p store.Project, access Access, sp jobs.Spec) error {
	if access.Can(auth.PermPluginInventoryEdit) {
		return nil
	}
	for _, st := range sp.Steps {
		if st.Refresh == nil || strings.TrimSpace(st.Refresh.Inventory) == "" {
			continue
		}
		inv, err := s.store.GetInventoryByName(ctx, p.ID, strings.TrimSpace(st.Refresh.Inventory))
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if inv.Kind == store.InventoryAnsiblePlugin {
			return errForbidden
		}
	}
	return nil
}

// CreateJob creates a job (job:edit).
func (s *Service) CreateJob(ctx context.Context, project string, in JobInput) (JobView, error) {
	p, access, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return JobView{}, err
	}
	if err := s.checkRefreshStepAccess(ctx, p, access, in.Spec); err != nil {
		return JobView{}, err
	}
	name := strings.TrimSpace(in.Name)
	var v validator
	validResourceName(&v, "name", name)
	v.check(utf8.RuneCountInString(in.Description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	specErr := s.ValidateJobSpec(ctx, p, &in.Spec)
	if specErr != nil && AsError(specErr).Kind != KindValidation {
		return JobView{}, specErr
	}
	if specErr != nil {
		v.errs = append(v.errs, AsError(specErr).Details...)
	}
	edges, err := s.chainEdges(ctx, p.ID, "", name)
	if err != nil {
		return JobView{}, err
	}
	if err := s.validateJobActionStepsWith(ctx, p, name, in.Spec, &v, nil, nil, edges); err != nil {
		return JobView{}, err
	}
	if err := v.err(); err != nil {
		return JobView{}, err
	}
	raw, err := json.Marshal(in.Spec)
	if err != nil {
		return JobView{}, err
	}
	j, err := s.store.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: name, Description: strings.TrimSpace(in.Description), Spec: raw})
	if errors.Is(err, store.ErrConflict) {
		return JobView{}, conflict("job_exists", "job "+name+" already exists in project "+project)
	}
	if err != nil {
		return JobView{}, err
	}
	s.audit(ctx, "job.create", "job", j.Name, &p, nil)
	return toJobView(j)
}

// UpdateJob changes a job's description or spec (job:edit). Each change
// increments the job's version.
func (s *Service) UpdateJob(ctx context.Context, project, name string, in JobUpdate) (JobView, error) {
	p, access, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return JobView{}, err
	}
	j, err := s.jobByName(ctx, p.ID, name)
	if err != nil {
		return JobView{}, err
	}
	if err := s.writable(ctx, "job", j.Name, j.Origin); err != nil {
		return JobView{}, err
	}
	if in.Description != nil {
		if utf8.RuneCountInString(*in.Description) > maxDescription {
			return JobView{}, invalid("description", "must be at most %d characters", maxDescription)
		}
		j.Description = strings.TrimSpace(*in.Description)
	}
	if in.Spec != nil {
		if err := s.checkRefreshStepAccess(ctx, p, access, *in.Spec); err != nil {
			return JobView{}, err
		}
		var v validator
		if err := s.ValidateJobSpec(ctx, p, in.Spec); err != nil {
			if AsError(err).Kind != KindValidation {
				return JobView{}, err
			}
			v.errs = append(v.errs, AsError(err).Details...)
		}
		edges, err := s.chainEdges(ctx, p.ID, "", j.Name)
		if err != nil {
			return JobView{}, err
		}
		if err := s.validateJobActionStepsWith(ctx, p, j.Name, *in.Spec, &v, nil, nil, edges); err != nil {
			return JobView{}, err
		}
		if err := v.err(); err != nil {
			return JobView{}, err
		}
		if j.Spec, err = json.Marshal(in.Spec); err != nil {
			return JobView{}, err
		}
	}
	j, err = s.store.UpdateJob(ctx, j)
	if err != nil {
		return JobView{}, err
	}
	s.audit(ctx, "job.update", "job", j.Name, &p, map[string]any{"version": j.Version})
	return toJobView(j)
}

// DeleteJob deletes a job; its executions are kept (job:edit).
func (s *Service) DeleteJob(ctx context.Context, project, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return err
	}
	j, err := s.jobByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	if err := s.writable(ctx, "job", j.Name, j.Origin); err != nil {
		return err
	}
	if err := s.store.DeleteJob(ctx, j.ID); err != nil {
		return err
	}
	s.audit(ctx, "job.delete", "job", j.Name, &p, nil)
	return nil
}

// DetachJob makes a job defined in a repository local, so it can be edited
// here (GIT-11). Delete its file from the repository, or the next sync fails.
func (s *Service) DetachJob(ctx context.Context, project, name string) (JobView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return JobView{}, err
	}
	j, err := s.jobByName(ctx, p.ID, name)
	if err != nil {
		return JobView{}, err
	}
	if !j.Origin.FromGit() {
		return JobView{}, conflict("not_from_git", "job "+name+" isn't defined in a repository")
	}
	j.Origin = store.Origin{}
	if j, err = s.store.UpdateJob(ctx, j); err != nil {
		return JobView{}, err
	}
	s.audit(ctx, "job.detach", "job", j.Name, &p, nil)
	return toJobView(j)
}

// writable refuses changes to resources defined in a repository (D-018).
func (s *Service) writable(ctx context.Context, kind, name string, o store.Origin) error {
	if !o.FromGit() {
		return nil
	}
	repo := "a repository"
	if r, err := s.store.GetRepository(ctx, *o.RepositoryID); err == nil {
		repo = "repository " + r.Name
	}
	return conflict("read_only", fmt.Sprintf("%s %s is defined in %s (%s); change it there, or detach it to edit it here", kind, name, repo, o.Path))
}

// --- running

// RunInput holds option values for a run. Multi-valued options
// (multi-enum, node-list) may have several values or one comma-separated value.
type RunInput struct {
	Options map[string][]string
	Trigger string // default "manual"
}

// redacted replaces secret option values in stored executions.
const redacted = "****"

// RunJob queues an execution of a job (execution:run).
func (s *Service) RunJob(ctx context.Context, project, name string, in RunInput) (store.Execution, error) {
	p, pr, err := s.authorizeRun(ctx, project, auth.PermExecutionRun)
	if err != nil {
		return store.Execution{}, err
	}
	j, err := s.jobByName(ctx, p.ID, name)
	if err != nil {
		return store.Execution{}, err
	}
	trigger := in.Trigger
	if trigger == "" {
		trigger = "manual"
	}
	return s.startJob(ctx, p, j, trigger, byUser(pr), in.Options)
}

// startJob validates options and queues a run of a job, applying its
// concurrency policy (D-033). Callers have authorized it.
func (s *Service) startJob(ctx context.Context, p store.Project, j store.Job, trigger string, by runBy, given map[string][]string) (store.Execution, error) {
	if s.dispatcher == nil {
		return store.Execution{}, errors.New("execution engine not configured")
	}
	jv, err := toJobView(j)
	if err != nil {
		return store.Execution{}, err
	}
	options, secretValues, err := s.resolveOptions(ctx, p, jv.Spec, given)
	if err != nil {
		return store.Execution{}, err
	}
	if jv.Spec.Concurrency == jobs.ConcurrencySkip {
		var ex store.Execution
		err := s.store.WithLock(ctx, "job:"+j.ID, func() error {
			c, err := s.store.CountJobExecutions(ctx, j.ID)
			if err != nil {
				return err
			}
			if c.Pending > 0 {
				return conflict("job_running", "job "+j.Name+" is already queued or running (concurrency: skip)")
			}
			pins, err := s.pinRepositories(ctx, p.ID, jv.Spec.Repositories(), j.Origin)
			if err != nil {
				return err
			}
			ex, err = s.queue(ctx, p, by, &j.ID, store.KindJob, j.Name, j.Version, j.Spec, trigger, options, secretValues, nil, pins)
			return err
		})
		return ex, err
	}
	pins, err := s.pinRepositories(ctx, p.ID, jv.Spec.Repositories(), j.Origin)
	if err != nil {
		return store.Execution{}, err
	}
	return s.queue(ctx, p, by, &j.ID, store.KindJob, j.Name, j.Version, j.Spec, trigger, options, secretValues, nil, pins)
}

// authorizeRun checks perm and that executions can run at all.
func (s *Service) authorizeRun(ctx context.Context, project string, perm auth.Permission) (store.Project, *auth.Principal, error) {
	p, _, err := s.authorizeProject(ctx, project, perm)
	if err != nil {
		return store.Project{}, nil, err
	}
	if s.dispatcher == nil {
		return store.Project{}, nil, errors.New("execution engine not configured")
	}
	pr, err := principal(ctx)
	return p, pr, err
}

// runBy is who or what started an execution: a user, or a trigger.
type runBy struct {
	userID    *string
	name      string
	triggerID string // schedule, webhook or chain rule
	parentID  *string
	depth     int
	// parentStep is the step of parentID that started the run (D-111).
	parentStep *int
}

func byUser(pr *auth.Principal) runBy {
	id := pr.User.ID
	return runBy{userID: &id, name: pr.User.Username}
}

func (s *Service) queue(ctx context.Context, p store.Project, by runBy, jobID *string, kind, jobName string, version int,
	spec json.RawMessage, trigger string, options, secretValues map[string]string, retryOf *string, pins map[string]store.PinnedRepository) (store.Execution, error) {
	id := store.NewID()
	sealed := ""
	if len(secretValues) > 0 {
		b, err := json.Marshal(secretValues)
		if err != nil {
			return store.Execution{}, err
		}
		if sealed, err = s.keyring.Seal(b, secrets.ExecutionAAD(id)); err != nil {
			return store.Execution{}, err
		}
	}
	ex, err := s.store.CreateExecution(ctx, store.NewExecution{
		ID: id, ProjectID: p.ID, JobID: jobID, Kind: kind, JobName: jobName, JobVersion: version, Spec: spec,
		Options: options, SecretOptions: sealed, Trigger: trigger, TriggeredBy: by.userID, TriggeredByName: by.name,
		RetryOf: retryOf, Repositories: pins, TriggerID: by.triggerID, ParentExecutionID: by.parentID, ChainDepth: by.depth,
		ParentStep: by.parentStep,
	})
	if err != nil {
		return store.Execution{}, err
	}
	s.dispatcher.Notify()
	a := actorOf(ctx)
	if by.userID == nil {
		a = actor{id: by.triggerID, name: trigger + " " + by.name, typ: store.ActorTrigger}
	}
	s.auditAs(ctx, a, "execution.start", "execution", ex.ID, &p, map[string]any{"job": jobName, "kind": kind, "trigger": trigger})
	return ex, nil
}

// resolveOptions validates run input against the spec's options and
// applies defaults. Secret values are returned separately (and redacted in
// the stored options).
func (s *Service) resolveOptions(ctx context.Context, p store.Project, sp jobs.Spec, given map[string][]string) (map[string]string, map[string]string, error) {
	var v validator
	declared := map[string]jobs.Option{}
	for _, o := range sp.Options {
		declared[o.Name] = o
	}
	for name := range given {
		if _, ok := declared[name]; !ok {
			v.add("options."+name, "the job has no option %q", name)
		}
	}
	options, secretValues := map[string]string{}, map[string]string{}
	for _, o := range sp.Options {
		vals := given[o.Name]
		empty := strings.TrimSpace(strings.Join(vals, "")) == ""
		if empty && o.Default != "" {
			vals, empty = []string{o.Default}, false
		}
		if empty {
			if o.Required {
				v.add("options."+o.Name, "is required")
			}
			options[o.Name] = ""
			continue
		}
		val, err := o.Coerce(vals)
		if err != nil {
			v.add("options."+o.Name, "%s", err)
			continue
		}
		if o.Type == jobs.OptionNodeList {
			if err := s.checkNodeNames(ctx, p, sp.Targets, val); err != nil {
				v.add("options."+o.Name, "%s", err)
				continue
			}
		}
		if o.Type == jobs.OptionSecret {
			secretValues[o.Name] = val
			options[o.Name] = redacted
		} else {
			options[o.Name] = val
		}
	}
	// node-filter and node-list options narrow the targets; refuse a run that
	// leaves no matching nodes (comparing node-filter intersected with node-list).
	if len(v.errs) == 0 {
		t := sp.TargetFilter(options)
		var only map[string]bool
		hasNodeList := false
		for _, o := range sp.Options {
			if o.Type == jobs.OptionNodeList && options[o.Name] != "" {
				hasNodeList = true
				set := map[string]bool{}
				for _, n := range strings.Split(options[o.Name], ",") {
					set[strings.TrimSpace(n)] = true
				}
				if only == nil {
					only = set
				} else {
					for k := range only {
						if !set[k] {
							delete(only, k)
						}
					}
				}
			}
		}
		hasFilter := t != strings.TrimSpace(sp.Targets.Filter)
		if hasFilter || hasNodeList {
			nodes, err := s.TargetNodes(ctx, p, jobs.Targets{Inventory: sp.Targets.Inventory, Filter: t})
			if err != nil {
				return nil, nil, err
			}
			matched := 0
			for _, n := range nodes {
				if only == nil || only[n.Name] {
					matched++
				}
			}
			if matched == 0 {
				if hasFilter {
					for _, o := range sp.Options {
						if o.Type == jobs.OptionNodeFilter && options[o.Name] != "" {
							v.add("options."+o.Name, "matches none of the job's target nodes")
						}
					}
				} else {
					for _, o := range sp.Options {
						if o.Type == jobs.OptionNodeList && options[o.Name] != "" {
							v.add("options."+o.Name, "matches none of the job's target nodes")
						}
					}
				}
			}
		}
	}
	return options, secretValues, v.err()
}

// checkNodeNames verifies node-list values are among the job's targets.
func (s *Service) checkNodeNames(ctx context.Context, p store.Project, t jobs.Targets, csv string) error {
	nodes, err := s.TargetNodes(ctx, p, t)
	if err != nil {
		return err
	}
	var unknown []string
	for _, n := range strings.Split(csv, ",") {
		if !slices.ContainsFunc(nodes, func(x store.Node) bool { return x.Name == n }) {
			unknown = append(unknown, n)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("not among the job's target nodes: %s", strings.Join(unknown, ", "))
	}
	return nil
}

// TargetNodes lists the nodes a job's targets currently match.
func (s *Service) TargetNodes(ctx context.Context, p store.Project, t jobs.Targets) ([]store.Node, error) {
	inv, err := s.store.GetInventoryByName(ctx, p.ID, t.Inventory)
	if err != nil {
		return nil, err
	}
	expr, err := filter.Parse(t.Filter)
	if err != nil {
		return nil, err
	}
	all, err := s.store.ListNodes(ctx, inv.ID)
	if err != nil {
		return nil, err
	}
	var out []store.Node
	for _, n := range all {
		if expr.Match(filter.Target{Name: n.Name, Hostname: n.Hostname, Tags: n.Tags, Attributes: n.Attributes}) {
			out = append(out, n)
		}
	}
	return out, nil
}

// AdhocInput is a one-off command (D-021).
type AdhocInput struct {
	Inventory   string
	Filter      string
	Command     string
	Parallelism int
	Timeout     time.Duration
	Become      bool
}

// RunAdhoc queues an ad-hoc command (adhoc:run).
func (s *Service) RunAdhoc(ctx context.Context, project string, in AdhocInput) (store.Execution, error) {
	p, pr, err := s.authorizeRun(ctx, project, auth.PermAdhocRun)
	if err != nil {
		return store.Execution{}, err
	}
	if in.Parallelism == 0 {
		in.Parallelism = 5
	}
	sp := jobs.Spec{
		Targets:  jobs.Targets{Inventory: in.Inventory, Filter: in.Filter},
		Strategy: jobs.Strategy{Parallelism: in.Parallelism, NodeFailure: jobs.NodeFailureContinue},
		Timeout:  jobs.Duration(in.Timeout),
		Become:   in.Become,
		Steps:    []jobs.Step{{ID: "command", Name: "Command", Command: in.Command}},
	}
	if err := s.ValidateJobSpec(ctx, p, &sp); err != nil {
		return store.Execution{}, renameFields(err, map[string]string{
			"spec.steps[0].command": "command", "spec.steps[0]": "command", "spec.targets.inventory": "inventory",
			"spec.targets.filter": "filter", "spec.strategy.parallelism": "parallelism", "spec.timeout": "timeout",
		})
	}
	if _, err := s.TargetNodes(ctx, p, sp.Targets); err != nil {
		return store.Execution{}, err
	}
	raw, err := json.Marshal(sp)
	if err != nil {
		return store.Execution{}, err
	}
	return s.queue(ctx, p, byUser(pr), nil, store.KindAdhoc, "ad-hoc", 0, raw, "adhoc", nil, nil, nil, nil)
}

// RetryAdhoc queues a finished ad-hoc command again (adhoc:run), on all of
// its original targets or, with failedOnly, just the nodes that failed. The
// new execution records which one it retries.
func (s *Service) RetryAdhoc(ctx context.Context, project, id string, failedOnly bool) (store.Execution, error) {
	p, pr, err := s.authorizeRun(ctx, project, auth.PermAdhocRun)
	if err != nil {
		return store.Execution{}, err
	}
	ex, err := s.executionIn(ctx, project, id, auth.PermAdhocRun)
	if err != nil {
		return store.Execution{}, err
	}
	if ex.Kind != store.KindAdhoc {
		return store.Execution{}, conflict("not_adhoc", "only ad-hoc commands can be retried this way; run the job again instead")
	}
	if !store.ExecutionFinished(ex.Status) {
		return store.Execution{}, conflict("execution_running", "the execution hasn't finished yet")
	}
	sp, err := jobs.DecodeJSON(ex.Spec)
	if err != nil {
		return store.Execution{}, err
	}
	if failedOnly {
		nodes, err := s.store.ListExecutionNodes(ctx, ex.ID)
		if err != nil {
			return store.Execution{}, err
		}
		var failed []string
		for _, n := range nodes {
			if n.Status == store.ResultFailed {
				failed = append(failed, n.Name) // node names are valid bare filter terms
			}
		}
		if len(failed) == 0 {
			return store.Execution{}, conflict("no_failed_nodes", "no nodes failed in this execution")
		}
		// name: so that a node name doesn't also match nodes with that tag.
		for i, n := range failed {
			failed[i] = "name:" + n
		}
		sp.Targets.Filter = strings.Join(failed, " || ")
	}
	if err := s.ValidateJobSpec(ctx, p, &sp); err != nil {
		return store.Execution{}, err
	}
	raw, err := json.Marshal(sp)
	if err != nil {
		return store.Execution{}, err
	}
	return s.queue(ctx, p, byUser(pr), nil, store.KindAdhoc, "ad-hoc", 0, raw, "retry", nil, nil, &ex.ID, nil)
}

// renameFields maps spec paths to the input's own field names.
func renameFields(err error, names map[string]string) error {
	e := AsError(err)
	if e.Kind != KindValidation {
		return err
	}
	out := *e
	out.Details = nil
	for _, d := range e.Details {
		if n, ok := names[d.Field]; ok {
			d.Field = n
		}
		out.Details = append(out.Details, d)
	}
	return &out
}

// --- executions

// ExecutionView is an execution with its spec and results.
type ExecutionView struct {
	store.Execution
	Spec    jobs.Spec
	Nodes   []store.ExecutionNode
	Results []store.StepResult
	// QueueReason explains why a queued execution waits ("" if a connected
	// worker could run it).
	QueueReason string
	// WorkerDisconnected flags a running execution whose worker is away; it
	// keeps running and reports when it reconnects (D-052).
	WorkerDisconnected bool
}

// ExecutionFilter selects executions in a project.
type ExecutionFilter struct {
	Job    string // job name
	Status string
	Before string
	Limit  int
}

// ListExecutions lists a project's executions, newest first.
func (s *Service) ListExecutions(ctx context.Context, project string, f ExecutionFilter) ([]store.Execution, string, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, "", err
	}
	sf := store.ExecutionFilter{ProjectID: p.ID, Status: f.Status, Before: f.Before, Limit: f.Limit}
	if f.Job != "" {
		j, err := s.jobByName(ctx, p.ID, f.Job)
		if err != nil {
			return nil, "", err
		}
		sf.JobID = &j.ID
	}
	list, err := s.store.ListExecutions(ctx, sf)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(list) > 0 && len(list) >= store.NormalizeLimit(f.Limit) {
		next = list[len(list)-1].ID
	}
	return list, next, nil
}

// GetExecution returns an execution with its node and step results.
func (s *Service) GetExecution(ctx context.Context, project, id string) (ExecutionView, error) {
	ex, err := s.executionIn(ctx, project, id, auth.PermProjectView)
	if err != nil {
		return ExecutionView{}, err
	}
	v := ExecutionView{Execution: ex}
	if v.Spec, err = jobs.DecodeJSON(ex.Spec); err != nil {
		return ExecutionView{}, err
	}
	if v.Nodes, err = s.store.ListExecutionNodes(ctx, id); err != nil {
		return ExecutionView{}, err
	}
	if v.Results, err = s.store.ListStepResults(ctx, id); err != nil {
		return ExecutionView{}, err
	}
	s.executionNotes(ctx, &v)
	return v, nil
}

// executionIn loads an execution that belongs to the project, checking perm.
func (s *Service) executionIn(ctx context.Context, project, id string, perm auth.Permission) (store.Execution, error) {
	p, _, err := s.authorizeProject(ctx, project, perm)
	if err != nil {
		return store.Execution{}, err
	}
	ex, err := s.store.GetExecution(ctx, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && ex.ProjectID != p.ID) {
		return store.Execution{}, notFound("execution " + id)
	}
	return ex, err
}

// CancelExecution cancels a queued or running execution (execution:run).
func (s *Service) CancelExecution(ctx context.Context, project, id string) error {
	ex, err := s.executionIn(ctx, project, id, auth.PermExecutionRun)
	if err != nil {
		return err
	}
	if s.dispatcher == nil {
		return errors.New("execution engine not configured")
	}
	ok, err := s.dispatcher.Cancel(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return conflict("execution_finished", "the execution already finished")
	}
	if p, err := s.store.GetProject(ctx, ex.ProjectID); err == nil {
		s.audit(ctx, "execution.cancel", "execution", ex.ID, &p, map[string]any{"job": ex.JobName})
	}
	return nil
}

// ReadOutput returns stored output after a sequence number.
func (s *Service) ReadOutput(ctx context.Context, project, id string, after int64, limit int) ([]logstore.Chunk, bool, error) {
	if _, err := s.executionIn(ctx, project, id, auth.PermProjectView); err != nil {
		return nil, false, err
	}
	return s.logs.Read(ctx, id, after, limit)
}

// WatchExecution subscribes to an execution's live events. Callers should
// subscribe first and then read stored output, de-duplicating by Seq, so
// nothing falls between the two.
func (s *Service) WatchExecution(ctx context.Context, project, id string) (store.Execution, <-chan logstore.Event, func(), error) {
	ex, err := s.executionIn(ctx, project, id, auth.PermProjectView)
	if err != nil {
		return store.Execution{}, nil, nil, err
	}
	ch, unsub := s.hub.Subscribe(id)
	return ex, ch, unsub, nil
}

// --- host keys

// ListHostKeys lists the SSH host keys a project trusts.
func (s *Service) ListHostKeys(ctx context.Context, project string) ([]store.HostKey, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	return s.store.ListHostKeys(ctx, p.ID)
}

// ForgetHostKey removes a learned host key, so the next connection trusts
// the host's current key again (hostkey:accept, D-020).
func (s *Service) ForgetHostKey(ctx context.Context, project, id string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermHostKeyAccept)
	if err != nil {
		return err
	}
	err = s.store.DeleteHostKey(ctx, p.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("host key")
	}
	if err == nil {
		s.audit(ctx, "host_key.forget", "host_key", id, &p, nil)
	}
	return err
}
