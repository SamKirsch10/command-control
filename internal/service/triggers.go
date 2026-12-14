package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/subst"
	"github.com/samkirsch10/command-control/internal/triggers"
)

// Execution triggers set by schedules, webhooks and chain rules.
const (
	TriggerSchedule = "schedule"
	TriggerWebhook  = "webhook"
	TriggerChain    = "chain"
	// TriggerStep: a job step of another execution started the run (D-111).
	TriggerStep = "step"
)

// upcomingFires is how many fire times a schedule view lists (TRG-S5).
const upcomingFires = 5

// ScheduleView is a schedule with its spec and next fire times.
type ScheduleView struct {
	store.Schedule
	Spec             triggers.ScheduleSpec
	OriginRepository string
	Upcoming         []time.Time
}

// WebhookView is a webhook with its spec.
type WebhookView struct {
	store.Webhook
	Spec             triggers.WebhookSpec
	OriginRepository string
	// Path is the URL path requests are sent to.
	Path string
}

// ChainRuleView is a chain rule with its spec.
type ChainRuleView struct {
	store.ChainRule
	Spec             triggers.ChainRuleSpec
	OriginRepository string
}

// ScheduleInput creates or changes a schedule (the name can't change).
type ScheduleInput struct {
	Name        string
	Description string
	Spec        triggers.ScheduleSpec
}

// WebhookInput creates or changes a webhook (the name can't change).
type WebhookInput struct {
	Name        string
	Description string
	Spec        triggers.WebhookSpec
}

// ChainRuleInput creates or changes a chain rule (the name can't change).
type ChainRuleInput struct {
	Name string
	Spec triggers.ChainRuleSpec
}

// HookPath is the URL path of a webhook (TRG-W1).
func HookPath(token string) string { return "/api/v1/hooks/" + token }

// WebhookSecretAAD is the associated data of a webhook's sealed secret.
func WebhookSecretAAD(id string) string { return secrets.WebhookAAD(id) }

// jobLookup finds a job's spec by name.
type jobLookup func(name string) (jobs.Spec, bool)

func (s *Service) storedJobs(ctx context.Context, projectID string) jobLookup {
	return func(name string) (jobs.Spec, bool) {
		j, err := s.store.GetJobByName(ctx, projectID, name)
		if err != nil {
			return jobs.Spec{}, false
		}
		v, err := toJobView(j)
		return v.Spec, err == nil
	}
}

func addProblems[T ~[]triggers.Problem](v *validator, probs T) {
	for _, p := range probs {
		v.add(p.Path, "%s", p.Message)
	}
}

// checkTriggerOptions checks the options a trigger sets against the job it
// runs: they exist, fixed values are valid, and required options are set.
// Values with ${...} are checked when the trigger fires.
func checkTriggerOptions(v *validator, path, jobName string, sp jobs.Spec, opts map[string]string, secretsAllowed bool) {
	declared := map[string]jobs.Option{}
	for _, o := range sp.Options {
		declared[o.Name] = o
	}
	for _, k := range slices.Sorted(maps.Keys(opts)) {
		o, ok := declared[k]
		switch {
		case !ok:
			v.add(path+"."+k, "job %s has no option %q", jobName, k)
		case o.Type == jobs.OptionSecret && !secretsAllowed:
			v.add(path+"."+k, "schedules can't set secret options: the value would be stored unencrypted")
		case o.Type == jobs.OptionSecret && len(subst.Refs(opts[k])) == 0 && strings.TrimSpace(opts[k]) != "":
			v.add(path+"."+k, "secret options must reference a dynamic value such as ${payload.*} or ${parent.*}, not a fixed value")
		case len(subst.Refs(opts[k])) == 0 && strings.TrimSpace(opts[k]) != "":
			if _, err := o.Coerce([]string{opts[k]}); err != nil {
				v.add(path+"."+k, "%v", err)
			}
		}
	}
	for _, o := range sp.Options {
		if o.Required && o.Default == "" && strings.TrimSpace(opts[o.Name]) == "" {
			v.add(path+"."+o.Name, "job %s requires this option", jobName)
		}
	}
}

func (s *Service) checkSchedule(v *validator, spec triggers.ScheduleSpec, lookup jobLookup) {
	addProblems(v, spec.Validate("spec"))
	if spec.Job == "" {
		return
	}
	sp, ok := lookup(spec.Job)
	if !ok {
		v.add("spec.job", "no job named %s", spec.Job)
		return
	}
	checkTriggerOptions(v, "spec.options", spec.Job, sp, spec.Options, false)
}

func (s *Service) checkWebhook(v *validator, spec triggers.WebhookSpec, lookup jobLookup) {
	addProblems(v, spec.Validate("spec"))
	if spec.Job == "" {
		return
	}
	sp, ok := lookup(spec.Job)
	if !ok {
		v.add("spec.job", "no job named %s", spec.Job)
		return
	}
	checkTriggerOptions(v, "spec.options", spec.Job, sp, spec.Options, true)
}

// webhookCredential resolves a webhook's secret credential: a generic
// credential, and one of its secrets.
func (s *Service) webhookCredential(ctx context.Context, v *validator, p store.Project, a triggers.WebhookAuth) *string {
	if a.Credential == "" {
		return nil
	}
	c, err := s.store.GetCredentialByName(ctx, p.ID, a.Credential)
	switch {
	case errors.Is(err, store.ErrNotFound):
		v.add("spec.auth.credential", "no credential named %s in project %s", a.Credential, p.Name)
		return nil
	case err != nil:
		v.add("spec.auth.credential", "%v", err)
		return nil
	case c.Type != store.CredentialGeneric:
		v.add("spec.auth.credential", "credential %s is a %s credential, not generic", c.Name, c.Type)
		return nil
	}
	vals, err := s.open(c)
	if err != nil {
		v.add("spec.auth.credential", "%v", err)
		return nil
	}
	keys := slices.Sorted(maps.Keys(vals))
	switch {
	case a.Key == "" && len(keys) != 1:
		v.add("spec.auth.key", "credential %s has several secrets; name one: %s", c.Name, strings.Join(keys, ", "))
	case a.Key != "" && vals[a.Key] == "":
		v.add("spec.auth.key", "credential %s has no secret %s (it has %s)", c.Name, a.Key, strings.Join(keys, ", "))
	}
	return &c.ID
}

type chainEdge struct{ id, from, to string }

// chainCycle returns the cycle that adding edge e to an acyclic set of
// edges creates, as job names, or nil. Matching ignores case (D-104).
func chainCycle(edges []chainEdge, e chainEdge) []string {
	display := map[string]string{}
	record := func(s string) string {
		k := strings.ToLower(s)
		if _, ok := display[k]; !ok && s != "" {
			display[k] = s
		}
		return k
	}
	fromKey := record(e.from)
	toKey := record(e.to)
	next := map[string][]string{}
	for _, x := range edges {
		fk := record(x.from)
		tk := record(x.to)
		next[fk] = append(next[fk], tk)
	}
	// Is e.from reachable from e.to?
	prev := map[string]string{toKey: ""}
	queue := []string{toKey}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if n == fromKey {
			path := []string{display[n]}
			for p := prev[n]; p != ""; p = prev[p] {
				path = append(path, display[p])
			}
			slices.Reverse(path) // e.to ... e.from
			return append([]string{display[fromKey]}, path...)
		}
		for _, m := range next[n] {
			if _, seen := prev[m]; !seen {
				prev[m] = n
				queue = append(queue, m)
			}
		}
	}
	return nil
}

func (s *Service) checkChainRule(v *validator, spec triggers.ChainRuleSpec, lookup jobLookup, others []chainEdge) {
	probs, popts, pouts := spec.Validate("spec")
	addProblems(v, probs)
	if from, ok := lookup(spec.From); spec.From != "" && !ok {
		v.add("spec.from", "no job named %s", spec.From)
	} else if ok {
		declared := map[string]jobs.Option{}
		for _, o := range from.Options {
			declared[o.Name] = o
		}
		for _, name := range slices.Sorted(maps.Keys(popts)) {
			o, ok := declared[name]
			switch {
			case !ok:
				v.add("spec.options", "${parent.option.%s}: job %s has no option %s", name, spec.From, name)
			case o.Type == jobs.OptionSecret:
				v.add("spec.options", "${parent.option.%s}: secret options aren't passed on", name)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(pouts)) {
			if _, ok := from.Outputs[key]; !ok {
				v.add("spec.options", "${parent.outputs.%s}: job %s declares no output %s (add it under its spec.outputs)", key, spec.From, key)
			}
		}
	}
	if to, ok := lookup(spec.To); spec.To != "" && !ok {
		v.add("spec.to", "no job named %s", spec.To)
	} else if ok {
		checkTriggerOptions(v, "spec.options", spec.To, to, spec.Options, true)
	}
	if spec.From != "" && spec.To != "" {
		if cycle := chainCycle(others, chainEdge{from: spec.From, to: spec.To}); cycle != nil {
			v.add("spec.to", "this rule would make a cycle: %s", strings.Join(cycle, " → "))
		}
	}
}

// nextFire is a schedule's first fire time after now, or nil when it is
// disabled or never fires.
func nextFire(spec triggers.ScheduleSpec, now time.Time) *time.Time {
	if spec.Enabled != nil && !*spec.Enabled {
		return nil
	}
	if n := spec.Next(now, 1); len(n) == 1 {
		return &n[0]
	}
	return nil
}

func (s *Service) jobNames(ctx context.Context, projectID string) (map[string]string, error) {
	list, err := s.store.ListJobs(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(list))
	for _, j := range list {
		out[j.ID] = j.Name
	}
	return out, nil
}

func (s *Service) scheduleViewFrom(sc store.Schedule, names, repos map[string]string) ScheduleView {
	en := sc.Enabled
	v := ScheduleView{Schedule: sc, OriginRepository: originNameFrom(sc.Origin, repos), Spec: triggers.ScheduleSpec{
		Job: names[sc.JobID], Cron: sc.Cron, Timezone: sc.Timezone, Options: sc.Options, Enabled: &en, Misfire: sc.Misfire,
		MisfireGrace: jobs.Duration(sc.MisfireGrace),
	}}
	if sc.Enabled {
		v.Upcoming = v.Spec.Next(time.Now(), upcomingFires)
	}
	return v
}

func (s *Service) scheduleView(ctx context.Context, sc store.Schedule, names map[string]string) ScheduleView {
	return s.scheduleViewFrom(sc, names, map[string]string{ptrString(sc.Origin.RepositoryID): s.originName(ctx, sc.Origin)})
}

func (s *Service) webhookViewFrom(w store.Webhook, names, creds, repos map[string]string) WebhookView {
	en := w.Enabled
	spec := triggers.WebhookSpec{Job: names[w.JobID], Auth: triggers.WebhookAuth{Type: w.AuthType, Header: w.AuthHeader, Key: w.SecretKey},
		Filters: w.Filters, Options: w.Options, Enabled: &en}
	if w.SecretCredentialID != nil {
		spec.Auth.Credential = creds[*w.SecretCredentialID]
	}
	return WebhookView{Webhook: w, Spec: spec, OriginRepository: originNameFrom(w.Origin, repos), Path: HookPath(w.Token)}
}

func (s *Service) webhookView(ctx context.Context, w store.Webhook, names map[string]string) WebhookView {
	creds := map[string]string{}
	if w.SecretCredentialID != nil {
		if c, err := s.store.GetCredential(ctx, *w.SecretCredentialID); err == nil {
			creds[c.ID] = c.Name
		}
	}
	return s.webhookViewFrom(w, names, creds, map[string]string{ptrString(w.Origin.RepositoryID): s.originName(ctx, w.Origin)})
}

func (s *Service) chainRuleViewFrom(r store.ChainRule, names, repos map[string]string) ChainRuleView {
	en := r.Enabled
	return ChainRuleView{ChainRule: r, OriginRepository: originNameFrom(r.Origin, repos), Spec: triggers.ChainRuleSpec{
		From: names[r.FromJobID], To: names[r.ToJobID], On: r.On, Options: r.Options, Enabled: &en,
	}}
}

func (s *Service) chainRuleView(ctx context.Context, r store.ChainRule, names map[string]string) ChainRuleView {
	return s.chainRuleViewFrom(r, names, map[string]string{ptrString(r.Origin.RepositoryID): s.originName(ctx, r.Origin)})
}

func ptrString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// JobTriggers are the schedules, webhooks and chain rules of one job.
type JobTriggers struct {
	Schedules []ScheduleView
	Webhooks  []WebhookView
	// ChainsFrom start other jobs after this one; ChainsTo start this one.
	ChainsFrom []ChainRuleView
	ChainsTo   []ChainRuleView
}

// ListJobTriggers lists what runs a job, and what it runs.
func (s *Service) ListJobTriggers(ctx context.Context, project, job string) (JobTriggers, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return JobTriggers{}, err
	}
	j, err := s.jobByName(ctx, p.ID, job)
	if err != nil {
		return JobTriggers{}, err
	}
	names, err := s.jobNames(ctx, p.ID)
	if err != nil {
		return JobTriggers{}, err
	}
	repos, err := s.repoNames(ctx, p.ID)
	if err != nil {
		return JobTriggers{}, err
	}
	creds, err := s.credentialNames(ctx, p.ID)
	if err != nil {
		return JobTriggers{}, err
	}
	var out JobTriggers
	scs, err := s.store.ListSchedulesByJob(ctx, j.ID)
	if err != nil {
		return JobTriggers{}, err
	}
	for _, sc := range scs {
		out.Schedules = append(out.Schedules, s.scheduleViewFrom(sc, names, repos))
	}
	whs, err := s.store.ListWebhooksByJob(ctx, j.ID)
	if err != nil {
		return JobTriggers{}, err
	}
	for _, w := range whs {
		out.Webhooks = append(out.Webhooks, s.webhookViewFrom(w, names, creds, repos))
	}
	from, err := s.store.ListChainRulesFrom(ctx, j.ID)
	if err != nil {
		return JobTriggers{}, err
	}
	for _, r := range from {
		out.ChainsFrom = append(out.ChainsFrom, s.chainRuleViewFrom(r, names, repos))
	}
	to, err := s.store.ListChainRulesTo(ctx, j.ID)
	if err != nil {
		return JobTriggers{}, err
	}
	for _, r := range to {
		out.ChainsTo = append(out.ChainsTo, s.chainRuleViewFrom(r, names, repos))
	}
	return out, nil
}

// --- schedules

// ListSchedules lists a project's schedules.
func (s *Service) ListSchedules(ctx context.Context, project string) ([]ScheduleView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	names, err := s.jobNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	repos, err := s.repoNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	list, err := s.store.ListSchedules(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := make([]ScheduleView, 0, len(list))
	for _, sc := range list {
		out = append(out, s.scheduleViewFrom(sc, names, repos))
	}
	return out, nil
}

func (s *Service) scheduleByName(ctx context.Context, projectID, name string) (store.Schedule, error) {
	sc, err := s.store.GetScheduleByName(ctx, projectID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Schedule{}, notFound("schedule " + name)
	}
	return sc, err
}

// GetSchedule returns a schedule.
func (s *Service) GetSchedule(ctx context.Context, project, name string) (ScheduleView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return ScheduleView{}, err
	}
	sc, err := s.scheduleByName(ctx, p.ID, name)
	if err != nil {
		return ScheduleView{}, err
	}
	names, err := s.jobNames(ctx, p.ID)
	if err != nil {
		return ScheduleView{}, err
	}
	return s.scheduleView(ctx, sc, names), nil
}

// CreateSchedule creates a schedule (job:edit).
func (s *Service) CreateSchedule(ctx context.Context, project string, in ScheduleInput) (ScheduleView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return ScheduleView{}, err
	}
	name := strings.TrimSpace(in.Name)
	var v validator
	validResourceName(&v, "name", name)
	v.check(utf8.RuneCountInString(in.Description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	in.Spec.Normalize()
	s.checkSchedule(&v, in.Spec, s.storedJobs(ctx, p.ID))
	if err := v.err(); err != nil {
		return ScheduleView{}, err
	}
	j, err := s.jobByName(ctx, p.ID, in.Spec.Job)
	if err != nil {
		return ScheduleView{}, err
	}
	sc, err := s.store.CreateSchedule(ctx, newSchedule(p.ID, j.ID, name, strings.TrimSpace(in.Description), in.Spec, store.Origin{}))
	if errors.Is(err, store.ErrConflict) {
		return ScheduleView{}, conflict("schedule_exists", "schedule "+name+" already exists in project "+project)
	}
	if err != nil {
		return ScheduleView{}, err
	}
	s.audit(ctx, "schedule.create", "schedule", sc.Name, &p, map[string]any{"job": j.Name, "cron": sc.Cron, "enabled": sc.Enabled})
	return s.scheduleView(ctx, sc, map[string]string{j.ID: j.Name}), nil
}

func newSchedule(projectID, jobID, name, description string, spec triggers.ScheduleSpec, o store.Origin) store.NewSchedule {
	return store.NewSchedule{
		ProjectID: projectID, JobID: jobID, Name: name, Description: description, Cron: spec.Cron, Timezone: spec.Timezone,
		Options: spec.Options, Enabled: *spec.Enabled, Misfire: spec.Misfire, MisfireGrace: time.Duration(spec.MisfireGrace),
		NextFireAt: nextFire(spec, time.Now()), Origin: o,
	}
}

// applySchedule copies a spec onto a stored schedule. The next fire time
// only moves when the timing changed, so an edit doesn't drop a due run.
func applySchedule(sc *store.Schedule, jobID, description string, spec triggers.ScheduleSpec) {
	timing := sc.Cron != spec.Cron || sc.Timezone != spec.Timezone || sc.Enabled != *spec.Enabled || (sc.Enabled && sc.NextFireAt == nil)
	sc.JobID, sc.Description, sc.Cron, sc.Timezone, sc.Options = jobID, description, spec.Cron, spec.Timezone, spec.Options
	sc.Enabled, sc.Misfire, sc.MisfireGrace = *spec.Enabled, spec.Misfire, time.Duration(spec.MisfireGrace)
	if timing {
		sc.NextFireAt = nextFire(spec, time.Now())
	}
}

// UpdateSchedule changes a schedule (job:edit).
func (s *Service) UpdateSchedule(ctx context.Context, project, name string, in ScheduleInput) (ScheduleView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return ScheduleView{}, err
	}
	sc, err := s.scheduleByName(ctx, p.ID, name)
	if err != nil {
		return ScheduleView{}, err
	}
	if err := s.writable(ctx, "schedule", sc.Name, sc.Origin); err != nil {
		return ScheduleView{}, err
	}
	var v validator
	v.check(utf8.RuneCountInString(in.Description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	in.Spec.Normalize()
	s.checkSchedule(&v, in.Spec, s.storedJobs(ctx, p.ID))
	if err := v.err(); err != nil {
		return ScheduleView{}, err
	}
	j, err := s.jobByName(ctx, p.ID, in.Spec.Job)
	if err != nil {
		return ScheduleView{}, err
	}
	applySchedule(&sc, j.ID, strings.TrimSpace(in.Description), in.Spec)
	if sc, err = s.store.UpdateSchedule(ctx, sc); err != nil {
		return ScheduleView{}, err
	}
	s.audit(ctx, "schedule.update", "schedule", sc.Name, &p, map[string]any{"job": j.Name, "cron": sc.Cron, "enabled": sc.Enabled})
	return s.scheduleView(ctx, sc, map[string]string{j.ID: j.Name}), nil
}

// SetScheduleEnabled pauses or resumes a schedule (job:edit).
func (s *Service) SetScheduleEnabled(ctx context.Context, project, name string, enabled bool) (ScheduleView, error) {
	v, err := s.GetSchedule(ctx, project, name)
	if err != nil {
		return ScheduleView{}, err
	}
	v.Spec.Enabled = &enabled
	return s.UpdateSchedule(ctx, project, name, ScheduleInput{Description: v.Description, Spec: v.Spec})
}

// DeleteSchedule deletes a schedule (job:edit).
func (s *Service) DeleteSchedule(ctx context.Context, project, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return err
	}
	sc, err := s.scheduleByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	if err := s.writable(ctx, "schedule", sc.Name, sc.Origin); err != nil {
		return err
	}
	if err := s.store.DeleteSchedule(ctx, sc.ID); err != nil {
		return err
	}
	s.audit(ctx, "schedule.delete", "schedule", sc.Name, &p, nil)
	return nil
}

// DetachSchedule makes a schedule defined in a repository local (GIT-11).
func (s *Service) DetachSchedule(ctx context.Context, project, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return err
	}
	sc, err := s.scheduleByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	if !sc.Origin.FromGit() {
		return conflict("not_from_git", "schedule "+name+" isn't defined in a repository")
	}
	sc.Origin = store.Origin{}
	if _, err = s.store.UpdateSchedule(ctx, sc); err == nil {
		s.audit(ctx, "schedule.detach", "schedule", sc.Name, &p, nil)
	}
	return err
}

// ScheduleEvents lists a schedule's recent fire times, newest first.
func (s *Service) ScheduleEvents(ctx context.Context, project, name string, limit int) ([]store.ScheduleEvent, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	sc, err := s.scheduleByName(ctx, p.ID, name)
	if err != nil {
		return nil, err
	}
	return s.store.ListScheduleEvents(ctx, sc.ID, store.NormalizeLimit(limit))
}

// --- webhooks

// ListWebhooks lists a project's webhooks.
func (s *Service) ListWebhooks(ctx context.Context, project string) ([]WebhookView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	names, err := s.jobNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	repos, err := s.repoNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	creds, err := s.credentialNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	list, err := s.store.ListWebhooks(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := make([]WebhookView, 0, len(list))
	for _, w := range list {
		out = append(out, s.webhookViewFrom(w, names, creds, repos))
	}
	return out, nil
}

func (s *Service) webhookByName(ctx context.Context, projectID, name string) (store.Webhook, error) {
	w, err := s.store.GetWebhookByName(ctx, projectID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Webhook{}, notFound("webhook " + name)
	}
	return w, err
}

// GetWebhook returns a webhook.
func (s *Service) GetWebhook(ctx context.Context, project, name string) (WebhookView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return WebhookView{}, err
	}
	w, err := s.webhookByName(ctx, p.ID, name)
	if err != nil {
		return WebhookView{}, err
	}
	names, err := s.jobNames(ctx, p.ID)
	if err != nil {
		return WebhookView{}, err
	}
	return s.webhookView(ctx, w, names), nil
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CreateWebhook creates a webhook (job:edit). Without a credential it gets
// a generated secret, returned once.
func (s *Service) CreateWebhook(ctx context.Context, project string, in WebhookInput) (WebhookView, string, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return WebhookView{}, "", err
	}
	name := strings.TrimSpace(in.Name)
	var v validator
	validResourceName(&v, "name", name)
	v.check(utf8.RuneCountInString(in.Description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	in.Spec.Normalize()
	s.checkWebhook(&v, in.Spec, s.storedJobs(ctx, p.ID))
	credID, err := s.webhookCredentialFor(ctx, &v, p, in.Spec.Auth)
	if err != nil {
		return WebhookView{}, "", err
	}
	if err := v.err(); err != nil {
		return WebhookView{}, "", err
	}
	j, err := s.jobByName(ctx, p.ID, in.Spec.Job)
	if err != nil {
		return WebhookView{}, "", err
	}
	token, err := randomToken(24)
	if err != nil {
		return WebhookView{}, "", err
	}
	nw := newWebhook(p.ID, j.ID, name, strings.TrimSpace(in.Description), token, in.Spec, credID, store.Origin{})
	secret := ""
	if credID == nil {
		if secret, nw.Secret, err = s.newHookSecret(nw.ID); err != nil {
			return WebhookView{}, "", err
		}
	}
	w, err := s.store.CreateWebhook(ctx, nw)
	if errors.Is(err, store.ErrConflict) {
		return WebhookView{}, "", conflict("webhook_exists", "webhook "+name+" already exists in project "+project)
	}
	if err != nil {
		return WebhookView{}, "", err
	}
	s.audit(ctx, "webhook.create", "webhook", w.Name, &p, map[string]any{"job": j.Name, "auth": w.AuthType, "enabled": w.Enabled})
	return s.webhookView(ctx, w, map[string]string{j.ID: j.Name}), secret, nil
}

// webhookCredentialFor checks a webhook's credential for a user, who needs
// credential:use to reference one.
func (s *Service) webhookCredentialFor(ctx context.Context, v *validator, p store.Project, a triggers.WebhookAuth) (*string, error) {
	if a.Credential == "" {
		return nil, nil
	}
	if _, _, err := s.authorizeProject(ctx, p.Name, auth.PermCredentialUse); err != nil {
		return nil, err
	}
	return s.webhookCredential(ctx, v, p, a), nil
}

func newWebhook(projectID, jobID, name, description, token string, spec triggers.WebhookSpec, credID *string, o store.Origin) store.NewWebhook {
	return store.NewWebhook{
		ID: store.NewID(), ProjectID: projectID, JobID: jobID, Name: name, Description: description, Token: token,
		AuthType: spec.Auth.Type, AuthHeader: spec.Auth.Header, SecretCredentialID: credID, SecretKey: spec.Auth.Key,
		Filters: spec.Filters, Options: spec.Options, Enabled: *spec.Enabled, Origin: o,
	}
}

func (s *Service) newHookSecret(id string) (secret, sealed string, err error) {
	if secret, err = randomToken(24); err != nil {
		return "", "", err
	}
	sealed, err = s.keyring.Seal([]byte(secret), WebhookSecretAAD(id))
	return secret, sealed, err
}

// UpdateWebhook changes a webhook (job:edit). Its URL stays. Switching from
// a credential to a generated secret returns the new secret.
func (s *Service) UpdateWebhook(ctx context.Context, project, name string, in WebhookInput) (WebhookView, string, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return WebhookView{}, "", err
	}
	w, err := s.webhookByName(ctx, p.ID, name)
	if err != nil {
		return WebhookView{}, "", err
	}
	if err := s.writable(ctx, "webhook", w.Name, w.Origin); err != nil {
		return WebhookView{}, "", err
	}
	var v validator
	v.check(utf8.RuneCountInString(in.Description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	in.Spec.Normalize()
	s.checkWebhook(&v, in.Spec, s.storedJobs(ctx, p.ID))
	credID, err := s.webhookCredentialFor(ctx, &v, p, in.Spec.Auth)
	if err != nil {
		return WebhookView{}, "", err
	}
	if err := v.err(); err != nil {
		return WebhookView{}, "", err
	}
	j, err := s.jobByName(ctx, p.ID, in.Spec.Job)
	if err != nil {
		return WebhookView{}, "", err
	}
	secret := ""
	switch {
	case credID != nil:
		w.Secret = ""
	case w.Secret == "":
		if secret, w.Secret, err = s.newHookSecret(w.ID); err != nil {
			return WebhookView{}, "", err
		}
	}
	w.JobID, w.Description, w.AuthType, w.AuthHeader = j.ID, strings.TrimSpace(in.Description), in.Spec.Auth.Type, in.Spec.Auth.Header
	w.SecretCredentialID, w.SecretKey, w.Filters, w.Options, w.Enabled = credID, in.Spec.Auth.Key, in.Spec.Filters, in.Spec.Options, *in.Spec.Enabled
	if w, err = s.store.UpdateWebhook(ctx, w); err != nil {
		return WebhookView{}, "", err
	}
	s.audit(ctx, "webhook.update", "webhook", w.Name, &p, map[string]any{"job": j.Name, "auth": w.AuthType, "enabled": w.Enabled})
	return s.webhookView(ctx, w, map[string]string{j.ID: j.Name}), secret, nil
}

// SetWebhookEnabled turns a webhook on or off (job:edit).
func (s *Service) SetWebhookEnabled(ctx context.Context, project, name string, enabled bool) (WebhookView, error) {
	v, err := s.GetWebhook(ctx, project, name)
	if err != nil {
		return WebhookView{}, err
	}
	v.Spec.Enabled = &enabled
	out, _, err := s.UpdateWebhook(ctx, project, name, WebhookInput{Description: v.Description, Spec: v.Spec})
	return out, err
}

// RotateHookSecret replaces a webhook's generated secret and returns it
// (job:edit).
func (s *Service) RotateHookSecret(ctx context.Context, project, name string) (string, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return "", err
	}
	w, err := s.webhookByName(ctx, p.ID, name)
	if err != nil {
		return "", err
	}
	if w.SecretCredentialID != nil {
		return "", conflict("secret_from_credential", "webhook "+name+" reads its secret from a credential; change the credential instead")
	}
	secret, sealed, err := s.newHookSecret(w.ID)
	if err != nil {
		return "", err
	}
	w.Secret = sealed
	_, err = s.store.UpdateWebhook(ctx, w)
	if err == nil {
		s.audit(ctx, "webhook.secret_rotate", "webhook", w.Name, &p, nil)
	}
	return secret, err
}

// DeleteWebhook deletes a webhook (job:edit).
func (s *Service) DeleteWebhook(ctx context.Context, project, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return err
	}
	w, err := s.webhookByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	if err := s.writable(ctx, "webhook", w.Name, w.Origin); err != nil {
		return err
	}
	if err := s.store.DeleteWebhook(ctx, w.ID); err != nil {
		return err
	}
	s.audit(ctx, "webhook.delete", "webhook", w.Name, &p, nil)
	return nil
}

// DetachWebhook makes a webhook defined in a repository local (GIT-11).
func (s *Service) DetachWebhook(ctx context.Context, project, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return err
	}
	w, err := s.webhookByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	if !w.Origin.FromGit() {
		return conflict("not_from_git", "webhook "+name+" isn't defined in a repository")
	}
	w.Origin = store.Origin{}
	if _, err = s.store.UpdateWebhook(ctx, w); err == nil {
		s.audit(ctx, "webhook.detach", "webhook", w.Name, &p, nil)
	}
	return err
}

// WebhookDeliveries lists a webhook's recent requests, newest first.
func (s *Service) WebhookDeliveries(ctx context.Context, project, name string, limit int) ([]store.WebhookDelivery, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	w, err := s.webhookByName(ctx, p.ID, name)
	if err != nil {
		return nil, err
	}
	return s.store.ListWebhookDeliveries(ctx, w.ID, store.NormalizeLimit(limit))
}

// --- chain rules

// ListChainRules lists a project's chain rules.
func (s *Service) ListChainRules(ctx context.Context, project string) ([]ChainRuleView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	names, err := s.jobNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	repos, err := s.repoNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	list, err := s.store.ListChainRules(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := make([]ChainRuleView, 0, len(list))
	for _, r := range list {
		out = append(out, s.chainRuleViewFrom(r, names, repos))
	}
	return out, nil
}

func (s *Service) chainRuleByName(ctx context.Context, projectID, name string) (store.ChainRule, error) {
	r, err := s.store.GetChainRuleByName(ctx, projectID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.ChainRule{}, notFound("chain rule " + name)
	}
	return r, err
}

// GetChainRule returns a chain rule.
func (s *Service) GetChainRule(ctx context.Context, project, name string) (ChainRuleView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return ChainRuleView{}, err
	}
	r, err := s.chainRuleByName(ctx, p.ID, name)
	if err != nil {
		return ChainRuleView{}, err
	}
	names, err := s.jobNames(ctx, p.ID)
	if err != nil {
		return ChainRuleView{}, err
	}
	return s.chainRuleView(ctx, r, names), nil
}

// chainEdges lists a project's chain rules and job-step edges as job-name
// edges, leaving out the rule skipRule and job-step edges from skipJob.
func (s *Service) chainEdges(ctx context.Context, projectID, skipRule string, skipJobs ...string) ([]chainEdge, error) {
	names, err := s.jobNames(ctx, projectID)
	if err != nil {
		return nil, err
	}
	rules, err := s.store.ListChainRules(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var out []chainEdge
	for _, r := range rules {
		if r.ID != skipRule {
			out = append(out, chainEdge{id: r.ID, from: names[r.FromJobID], to: names[r.ToJobID]})
		}
	}
	jobList, err := s.store.ListJobs(ctx, projectID)
	if err != nil {
		return nil, err
	}
	skipSet := map[string]bool{}
	for _, jn := range skipJobs {
		if jn != "" {
			skipSet[strings.ToLower(jn)] = true
		}
	}
	for _, j := range jobList {
		if skipSet[strings.ToLower(j.Name)] {
			continue
		}
		sp, err := jobs.DecodeJSON(j.Spec)
		if err != nil {
			continue
		}
		for _, st := range sp.Steps {
			if st.Job != nil && st.Job.Name != "" {
				out = append(out, chainEdge{from: j.Name, to: st.Job.Name})
			}
		}
	}
	return out, nil
}

// CreateChainRule creates a chain rule (job:edit).
func (s *Service) CreateChainRule(ctx context.Context, project string, in ChainRuleInput) (ChainRuleView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return ChainRuleView{}, err
	}
	name := strings.TrimSpace(in.Name)
	var out ChainRuleView
	err = s.store.WithLock(ctx, "chain-rules:"+p.ID, func() error {
		var v validator
		validResourceName(&v, "name", name)
		in.Spec.Normalize()
		edges, err := s.chainEdges(ctx, p.ID, "")
		if err != nil {
			return err
		}
		s.checkChainRule(&v, in.Spec, s.storedJobs(ctx, p.ID), edges)
		if err := v.err(); err != nil {
			return err
		}
		from, err := s.jobByName(ctx, p.ID, in.Spec.From)
		if err != nil {
			return err
		}
		to, err := s.jobByName(ctx, p.ID, in.Spec.To)
		if err != nil {
			return err
		}
		r, err := s.store.CreateChainRule(ctx, store.NewChainRule{
			ProjectID: p.ID, Name: name, FromJobID: from.ID, ToJobID: to.ID, On: in.Spec.On, Options: in.Spec.Options, Enabled: *in.Spec.Enabled,
		})
		if errors.Is(err, store.ErrConflict) {
			return conflict("chain_rule_exists", "chain rule "+name+" already exists in project "+project)
		}
		if err != nil {
			return err
		}
		s.audit(ctx, "chain_rule.create", "chain_rule", r.Name, &p, map[string]any{"from": from.Name, "to": to.Name, "on": r.On, "enabled": r.Enabled})
		out = s.chainRuleView(ctx, r, map[string]string{from.ID: from.Name, to.ID: to.Name})
		return nil
	})
	return out, err
}

// UpdateChainRule changes a chain rule (job:edit).
func (s *Service) UpdateChainRule(ctx context.Context, project, name string, in ChainRuleInput) (ChainRuleView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return ChainRuleView{}, err
	}
	var out ChainRuleView
	err = s.store.WithLock(ctx, "chain-rules:"+p.ID, func() error {
		r, err := s.chainRuleByName(ctx, p.ID, name)
		if err != nil {
			return err
		}
		if err := s.writable(ctx, "chain rule", r.Name, r.Origin); err != nil {
			return err
		}
		var v validator
		in.Spec.Normalize()
		edges, err := s.chainEdges(ctx, p.ID, r.ID)
		if err != nil {
			return err
		}
		s.checkChainRule(&v, in.Spec, s.storedJobs(ctx, p.ID), edges)
		if err := v.err(); err != nil {
			return err
		}
		from, err := s.jobByName(ctx, p.ID, in.Spec.From)
		if err != nil {
			return err
		}
		to, err := s.jobByName(ctx, p.ID, in.Spec.To)
		if err != nil {
			return err
		}
		r.FromJobID, r.ToJobID, r.On, r.Options, r.Enabled = from.ID, to.ID, in.Spec.On, in.Spec.Options, *in.Spec.Enabled
		if r, err = s.store.UpdateChainRule(ctx, r); err != nil {
			return err
		}
		s.audit(ctx, "chain_rule.update", "chain_rule", r.Name, &p, map[string]any{"from": from.Name, "to": to.Name, "on": r.On, "enabled": r.Enabled})
		out = s.chainRuleView(ctx, r, map[string]string{from.ID: from.Name, to.ID: to.Name})
		return nil
	})
	return out, err
}

// SetChainRuleEnabled turns a chain rule on or off (job:edit).
func (s *Service) SetChainRuleEnabled(ctx context.Context, project, name string, enabled bool) (ChainRuleView, error) {
	v, err := s.GetChainRule(ctx, project, name)
	if err != nil {
		return ChainRuleView{}, err
	}
	v.Spec.Enabled = &enabled
	return s.UpdateChainRule(ctx, project, name, ChainRuleInput{Spec: v.Spec})
}

// DeleteChainRule deletes a chain rule (job:edit).
func (s *Service) DeleteChainRule(ctx context.Context, project, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return err
	}
	r, err := s.chainRuleByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	if err := s.writable(ctx, "chain rule", r.Name, r.Origin); err != nil {
		return err
	}
	if err := s.store.DeleteChainRule(ctx, r.ID); err != nil {
		return err
	}
	s.audit(ctx, "chain_rule.delete", "chain_rule", r.Name, &p, nil)
	return nil
}

// DetachChainRule makes a chain rule defined in a repository local (GIT-11).
func (s *Service) DetachChainRule(ctx context.Context, project, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return err
	}
	r, err := s.chainRuleByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	if !r.Origin.FromGit() {
		return conflict("not_from_git", "chain rule "+name+" isn't defined in a repository")
	}
	r.Origin = store.Origin{}
	if _, err = s.store.UpdateChainRule(ctx, r); err == nil {
		s.audit(ctx, "chain_rule.detach", "chain_rule", r.Name, &p, nil)
	}
	return err
}

// ChainLinks are the executions a chain connects to one execution (TRG-C4).
type ChainLinks struct {
	Parent   *store.Execution
	Children []store.Execution
}

// ExecutionChain returns an execution's parent and the executions it
// started through chain rules.
func (s *Service) ExecutionChain(ctx context.Context, project, id string) (ChainLinks, error) {
	ex, err := s.executionIn(ctx, project, id, auth.PermProjectView)
	if err != nil {
		return ChainLinks{}, err
	}
	var out ChainLinks
	if ex.ParentExecutionID != nil {
		if parent, err := s.store.GetExecution(ctx, *ex.ParentExecutionID); err == nil {
			out.Parent = &parent
		}
	}
	out.Children, err = s.store.ListChildExecutions(ctx, ex.ID)
	return out, err
}
