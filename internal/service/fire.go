package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/subst"
	"github.com/samkirsch10/command-control/internal/triggers"
)

// --- schedules (TRG-S2, TRG-S3)

// onTime is how late a fire time may be handled and still count as on
// time rather than missed.
const onTime = time.Minute

// maxMissedEvents bounds the missed fire times recorded one by one.
const maxMissedEvents = 20

// RunDueSchedules starts the runs of schedules that are due. Every server
// may call it: each fire time is claimed with a conditional update, so it
// runs once however many servers there are (D-090).
func (s *Service) RunDueSchedules(ctx context.Context, now time.Time) {
	due, err := s.store.ListDueSchedules(ctx, now)
	if err != nil {
		s.logger.Error("listing due schedules", "error", err)
		return
	}
	for _, sc := range due {
		if ctx.Err() != nil {
			return
		}
		s.fireSchedule(ctx, sc, now)
	}
}

func (s *Service) fireSchedule(ctx context.Context, sc store.Schedule, now time.Time) {
	spec := triggers.ScheduleSpec{Cron: sc.Cron, Timezone: sc.Timezone}
	// Advance through all fire times <= now without retaining an unbounded slice.
	latest := *sc.NextFireAt
	prev := latest
	var missedHead []time.Time
	missedCount := 0
	for range 1_000_000 {
		n := spec.Next(latest, 1)
		if len(n) == 0 || n[0].After(now) {
			break
		}
		if len(missedHead) < maxMissedEvents {
			missedHead = append(missedHead, latest)
		}
		missedCount++
		prev = latest
		latest = n[0]
	}
	var next *time.Time
	if n := spec.Next(now, 1); len(n) == 1 {
		next = &n[0]
	}
	ok, err := s.store.AdvanceSchedule(ctx, sc.ID, *sc.NextFireAt, next, latest)
	if err != nil {
		s.logger.Error("advancing schedule", "schedule", sc.Name, "error", err)
		return
	}
	if !ok {
		return // another server has it, or it changed meanwhile
	}
	event := func(at time.Time, status, execID, msg string) {
		if err := s.store.CreateScheduleEvent(ctx, store.ScheduleEvent{ScheduleID: sc.ID, FireAt: at, Status: status, ExecutionID: execID, Message: msg}); err != nil {
			s.logger.Error("recording schedule event", "schedule", sc.Name, "error", err)
		}
	}
	run, note := false, ""
	totalMissed := missedCount + 1
	lastMissed := latest
	switch {
	case now.Sub(latest) <= onTime:
		totalMissed, lastMissed, run = missedCount, prev, true
	case sc.Misfire == store.MisfireRunOnce && now.Sub(latest) <= sc.MisfireGrace:
		totalMissed, lastMissed, run = missedCount, prev, true
		note = fmt.Sprintf("catch-up run: the scheduler wasn't running at %s (misfire: run-once)", latest.UTC().Format(time.RFC3339))
	}
	for i := 0; i < totalMissed; i++ {
		if i == maxMissedEvents-1 && totalMissed > maxMissedEvents {
			event(lastMissed, store.ScheduleMissed, "", fmt.Sprintf("and %d more fire times through this one; the scheduler wasn't running", totalMissed-i-1))
			break
		}
		var at time.Time
		if i < len(missedHead) {
			at = missedHead[i]
		} else {
			at = latest
		}
		event(at, store.ScheduleMissed, "", "the scheduler wasn't running")
	}
	if !run {
		return
	}
	status, execID, msg := store.ScheduleStarted, "", note
	ex, err := s.fireJob(ctx, sc.ProjectID, sc.JobID, TriggerSchedule, runBy{name: sc.Name, triggerID: sc.ID}, optionValues(sc.Options))
	switch {
	case err == nil:
		execID = ex.ID
	case AsError(err).Code == "job_running":
		status, msg = store.ScheduleSkipped, AsError(err).Message
	default:
		status, msg = store.ScheduleFailed, err.Error()
		s.logger.Warn("scheduled run failed to start", "schedule", sc.Name, "error", err)
	}
	event(latest, status, execID, msg)
}

func optionValues(m map[string]string) map[string][]string {
	out := make(map[string][]string, len(m))
	for k, v := range m {
		out[k] = []string{v}
	}
	return out
}

// fireJob starts a job for a trigger, without a user.
func (s *Service) fireJob(ctx context.Context, projectID, jobID, trigger string, by runBy, given map[string][]string) (store.Execution, error) {
	p, err := s.store.GetProject(ctx, projectID)
	if err != nil {
		return store.Execution{}, err
	}
	j, err := s.store.GetJob(ctx, jobID)
	if err != nil {
		return store.Execution{}, err
	}
	return s.startJob(ctx, p, j, trigger, by, given)
}

// --- webhooks (TRG-W1..W5)

// HookResult is how a webhook request was handled.
type HookResult struct {
	Status      int
	Message     string
	ExecutionID string
	// RetryAfter is set when the request was rate limited.
	RetryAfter time.Duration
}

// noisePerMinute bounds how many refused requests (bad secret, rate
// limited) a webhook records a minute, so a flood can't fill its history.
const noisePerMinute = 10

// keepDeliveries is how many requests a webhook's history keeps.
const keepDeliveries = 50

// HandleHook runs a webhook's job for a request. The token in the URL finds
// the webhook and the signature or token header authenticates the request;
// no user is involved.
func (s *Service) HandleHook(ctx context.Context, token string, h http.Header, query url.Values, body []byte) HookResult {
	w, err := s.store.GetWebhookByToken(ctx, token)
	if errors.Is(err, store.ErrNotFound) {
		return HookResult{Status: http.StatusNotFound, Message: "no such webhook"}
	}
	if err != nil {
		s.logger.Error("finding webhook", "error", err)
		return HookResult{Status: http.StatusInternalServerError, Message: "internal error"}
	}
	received := store.Now()
	done := func(status string, res HookResult) HookResult {
		d := store.WebhookDelivery{WebhookID: w.ID, ReceivedAt: received, Status: status, HTTPStatus: res.Status, ExecutionID: res.ExecutionID, Message: res.Message}
		if err := s.store.RecordWebhookDelivery(context.WithoutCancel(ctx), d, keepDeliveries); err != nil {
			s.logger.Error("recording webhook delivery", "webhook", w.Name, "error", err)
		}
		return res
	}
	secret, err := s.hookSecret(ctx, w)
	if err != nil {
		s.logger.Error("webhook secret", "webhook", w.Name, "error", err)
		return done(store.DeliveryFailed, HookResult{Status: http.StatusServiceUnavailable, Message: "the webhook's secret is unavailable"})
	}
	req := &triggers.Request{Header: h, Query: query, Body: body}
	// Refusals are recorded only within a budget, so a flood can't fill
	// the webhook's history.
	refuse := func(res HookResult) HookResult {
		if ok, _ := s.hookNoise.allow(w.ID); ok {
			return done(store.DeliveryRejected, res)
		}
		return res
	}
	if !triggers.Authentic(w.AuthType, w.AuthHeader, req, secret) {
		return refuse(HookResult{Status: http.StatusUnauthorized, Message: "invalid or missing " + w.AuthHeader})
	}
	// The limit counts only authenticated requests: without the secret,
	// nobody can use up a webhook's budget (TRG-W6).
	if ok, wait := s.hookLimit.allow(w.ID); !ok {
		retry := max(time.Second, wait.Round(time.Second))
		return refuse(HookResult{Status: http.StatusTooManyRequests, RetryAfter: retry,
			Message: fmt.Sprintf("rate limited: retry after %s (the server's webhooks.rate_limit)", retry)})
	}
	if !w.Enabled {
		return done(store.DeliveryRejected, HookResult{Status: http.StatusConflict, Message: "the webhook is disabled"})
	}
	if ok, why := triggers.Match(w.Filters, req); !ok {
		return done(store.DeliveryFiltered, HookResult{Status: http.StatusNoContent, Message: why})
	}
	given, err := triggers.MapOptions(w.Options, req.Resolve)
	if err != nil {
		return done(store.DeliveryFailed, HookResult{Status: http.StatusUnprocessableEntity, Message: err.Error()})
	}
	ex, err := s.fireJob(ctx, w.ProjectID, w.JobID, TriggerWebhook, runBy{name: w.Name, triggerID: w.ID}, given)
	if err != nil {
		e := AsError(err)
		switch {
		case e.Code == "job_running":
			return done(store.DeliverySkipped, HookResult{Status: http.StatusConflict, Message: e.Message})
		case e.Kind == KindValidation || e.Kind == KindConflict:
			return done(store.DeliveryFailed, HookResult{Status: http.StatusUnprocessableEntity, Message: e.Error()})
		}
		s.logger.Error("webhook run", "webhook", w.Name, "error", err)
		return done(store.DeliveryFailed, HookResult{Status: http.StatusInternalServerError, Message: "the run couldn't be queued"})
	}
	return done(store.DeliveryAccepted, HookResult{Status: http.StatusAccepted, Message: "queued", ExecutionID: ex.ID})
}

// hookSecret returns a webhook's secret: generated and sealed, or a
// generic credential's secret.
func (s *Service) hookSecret(ctx context.Context, w store.Webhook) ([]byte, error) {
	if w.SecretCredentialID == nil {
		return s.keyring.Open(w.Secret, WebhookSecretAAD(w.ID))
	}
	c, err := s.store.GetCredential(ctx, *w.SecretCredentialID)
	if err != nil {
		return nil, err
	}
	vals, err := s.open(c)
	if err != nil {
		return nil, err
	}
	key := w.SecretKey
	if key == "" && len(vals) == 1 {
		for k := range vals {
			key = k
		}
	}
	if vals[key] == "" {
		return nil, fmt.Errorf("credential %s has no secret %q", c.Name, key)
	}
	return []byte(vals[key]), nil
}

// --- job outputs and chains (D-026, TRG-C1..C4)

// JobFinished evaluates a finished job execution's declared outputs and
// starts the jobs chained to it. It returns notes for the execution's
// output: absent outputs, and what each chain rule did.
func (s *Service) JobFinished(ctx context.Context, ex store.Execution, status string) []string {
	ctx = context.WithoutCancel(ctx)
	spec, err := jobs.DecodeJSON(ex.Spec)
	if err != nil {
		return nil
	}
	var notes []string
	outputs := map[string]string{}
	if len(spec.Outputs) > 0 {
		var warnings []string
		outputs, warnings = s.evalOutputs(ctx, ex, spec)
		notes = append(notes, warnings...)
		if err := s.store.SetExecutionOutputs(ctx, ex.ID, outputs); err != nil {
			s.logger.Error("storing job outputs", "execution", ex.ID, "error", err)
		}
	}
	if ex.JobID == nil {
		return notes
	}
	rules, err := s.store.ListChainRulesFrom(ctx, *ex.JobID)
	if err != nil {
		s.logger.Error("listing chain rules", "execution", ex.ID, "error", err)
		return notes
	}
	for _, r := range rules {
		if !r.Enabled || !triggers.Fires(r.On, status) {
			continue
		}
		if ex.ChainDepth >= triggers.MaxChainDepth {
			notes = append(notes, fmt.Sprintf("chain trigger failed: %s: chains stop after %d jobs", r.Name, triggers.MaxChainDepth+1))
			continue
		}
		given, err := triggers.MapOptions(r.Options, parentResolver(ex, spec, status, outputs))
		if err != nil {
			notes = append(notes, fmt.Sprintf("chain trigger failed: %s: %v", r.Name, err))
			continue
		}
		child, err := s.fireJob(ctx, ex.ProjectID, r.ToJobID, TriggerChain, runBy{name: r.Name, triggerID: r.ID, parentID: &ex.ID, depth: ex.ChainDepth + 1}, given)
		if err != nil {
			notes = append(notes, fmt.Sprintf("chain trigger failed: %s: %s", r.Name, AsError(err).Error()))
			continue
		}
		notes = append(notes, fmt.Sprintf("chain %s started %s (execution %s)", r.Name, child.JobName, child.ID))
	}
	return notes
}

func (s *Service) evalOutputs(ctx context.Context, ex store.Execution, spec jobs.Spec) (map[string]string, []string) {
	results, err := s.store.ListStepResults(ctx, ex.ID)
	if err != nil {
		return map[string]string{}, []string{"job outputs: " + err.Error()}
	}
	steps := map[string]map[string]map[string]string{}
	for _, r := range results {
		if r.Status == store.ResultSkipped {
			continue
		}
		if steps[r.StepID] == nil {
			steps[r.StepID] = map[string]map[string]string{}
		}
		steps[r.StepID][r.NodeName] = r.Outputs
	}
	secret := map[string]bool{}
	for _, o := range spec.Options {
		secret[o.Name] = o.Type == jobs.OptionSecret
	}
	opts := make(map[string]string, len(ex.Options))
	for k, v := range ex.Options {
		if !secret[k] {
			opts[k] = v
		}
	}
	project := ""
	if p, err := s.store.GetProject(ctx, ex.ProjectID); err == nil {
		project = p.Name
	}
	return jobs.EvalOutputs(spec, jobs.OutputContext{
		Options: opts, JobName: ex.JobName, Project: project, ExecutionID: ex.ID, Trigger: ex.Trigger, User: ex.TriggeredByName, Steps: steps,
	})
}

// parentResolver resolves ${parent.…} in chain rule options.
func parentResolver(ex store.Execution, spec jobs.Spec, status string, outputs map[string]string) subst.Resolver {
	secret := map[string]bool{}
	for _, o := range spec.Options {
		secret[o.Name] = o.Type == jobs.OptionSecret
	}
	return func(r subst.Ref) (string, error) {
		fail := func(reason string) (string, error) { return "", &subst.ErrUnresolved{Ref: r, Reason: reason} }
		if r.Namespace != "parent" {
			return fail("chain rules can only use ${parent.…}")
		}
		kind, rest, _ := strings.Cut(r.Path, ".")
		switch kind {
		case "option":
			if secret[rest] {
				return fail("secret options aren't passed on")
			}
			if v, ok := ex.Options[rest]; ok {
				return v, nil
			}
			return fail("the parent has no option " + rest)
		case "outputs":
			if v, ok := outputs[rest]; ok {
				return v, nil
			}
			return fail("the parent has no output " + rest)
		case "execution":
			switch rest {
			case "id":
				return ex.ID, nil
			case "job":
				return ex.JobName, nil
			case "status":
				return status, nil
			case "trigger":
				return ex.Trigger, nil
			case "user":
				return ex.TriggeredByName, nil
			}
		}
		return fail("unknown parent field")
	}
}
