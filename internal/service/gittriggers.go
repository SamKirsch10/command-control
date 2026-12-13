package service

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/resources"
	"github.com/samkirsch10/command-control/internal/store"
)

// gitTriggers are a repository's schedules, webhooks and chain rules as a
// sync found them, with the existing ones it updates or deletes.
type gitTriggers struct {
	resources []resources.Resource
	credIDs   map[string]*string // webhook name -> secret credential

	schedules map[string]store.Schedule
	webhooks  map[string]store.Webhook
	chains    map[string]store.ChainRule
	// adopted are local triggers the sync takes over (D-112).
	adopted []string
}

// planGitTriggers checks the triggers a repository defines. Jobs the
// repository defines may be their targets, as may jobs from elsewhere in
// the project.
func (s *Service) planGitTriggers(ctx context.Context, p store.Project, parsed []resources.Resource, ours, claims func(store.Origin) bool,
	owner func(store.Origin) string, addProb func(resources.Problem)) (gitTriggers, error) {
	t := gitTriggers{credIDs: map[string]*string{}, schedules: map[string]store.Schedule{}, webhooks: map[string]store.Webhook{}, chains: map[string]store.ChainRule{}}
	defined := map[string]jobs.Spec{}
	definedChains := map[string]bool{}
	for _, res := range parsed {
		switch res.Kind {
		case resources.KindJob:
			defined[strings.ToLower(res.Name)] = *res.Job
		case resources.KindChainRule:
			definedChains[strings.ToLower(res.Name)] = true
		}
	}
	stored, err := s.store.ListJobs(ctx, p.ID)
	if err != nil {
		return t, err
	}
	names := map[string]string{}
	storedSpec := map[string]jobs.Spec{}
	var edges []chainEdge
	for _, j := range stored {
		names[j.ID] = j.Name
		// The repository's own jobs that it no longer defines go away.
		if ours(j.Origin) {
			continue
		}
		if v, err := toJobView(j); err == nil {
			key := strings.ToLower(j.Name)
			// Adopted local jobs redefined in this repo use the new spec.
			if claims(j.Origin) {
				if _, ok := defined[key]; ok {
					continue
				}
			}
			storedSpec[key] = v.Spec
			for _, st := range v.Spec.Steps {
				if st.Job != nil && st.Job.Name != "" {
					edges = append(edges, chainEdge{from: j.Name, to: st.Job.Name})
				}
			}
		}
	}
	for _, res := range parsed {
		if res.Kind != resources.KindJob {
			continue
		}
		for _, st := range res.Job.Steps {
			if st.Job != nil && st.Job.Name != "" {
				edges = append(edges, chainEdge{from: res.Name, to: st.Job.Name})
			}
		}
	}
	lookup := func(name string) (jobs.Spec, bool) {
		key := strings.ToLower(name)
		if sp, ok := defined[key]; ok {
			return sp, true
		}
		sp, ok := storedSpec[key]
		return sp, ok
	}

	scs, err := s.store.ListSchedules(ctx, p.ID)
	if err != nil {
		return t, err
	}
	whs, err := s.store.ListWebhooks(ctx, p.ID)
	if err != nil {
		return t, err
	}
	crs, err := s.store.ListChainRules(ctx, p.ID)
	if err != nil {
		return t, err
	}
	existingSch := map[string]store.Schedule{}
	for _, x := range scs {
		existingSch[strings.ToLower(x.Name)] = x
	}
	existingHook := map[string]store.Webhook{}
	for _, x := range whs {
		existingHook[strings.ToLower(x.Name)] = x
	}
	existingChain := map[string]store.ChainRule{}
	for _, x := range crs {
		key := strings.ToLower(x.Name)
		existingChain[key] = x
		// Only drop edges of rules that will be deleted (ours) or replaced in this sync (claims && definedChains).
		willDeleteOrReplace := ours(x.Origin) || (claims(x.Origin) && definedChains[key])
		if !willDeleteOrReplace {
			edges = append(edges, chainEdge{id: x.ID, from: names[x.FromJobID], to: names[x.ToJobID]})
		}
	}

	// Chain rules are checked in order, each against the ones before it.
	sorted := slices.Clone(parsed)
	slices.SortStableFunc(sorted, func(a, b resources.Resource) int {
		if a.Name < b.Name {
			return -1
		}
		if a.Name > b.Name {
			return 1
		}
		return 0
	})
	for _, res := range sorted {
		at := resources.Problem{File: res.File, Line: res.Line}
		report := func(v *validator) {
			for _, fe := range v.errs {
				at.Message = fe.Field + ": " + fe.Message
				addProb(at)
			}
		}
		var v validator
		var o store.Origin
		exists := false
		switch res.Kind {
		case resources.KindSchedule:
			var cur store.Schedule
			cur, exists = existingSch[strings.ToLower(res.Name)]
			o = cur.Origin
			if exists && claims(o) {
				t.schedules[res.Name] = cur
			}
			s.checkSchedule(&v, *res.Schedule, lookup)
		case resources.KindWebhook:
			var cur store.Webhook
			cur, exists = existingHook[strings.ToLower(res.Name)]
			o = cur.Origin
			if exists && claims(o) {
				t.webhooks[res.Name] = cur
			}
			s.checkWebhook(&v, *res.Webhook, lookup)
			if res.Webhook.Auth.Credential == "" {
				v.add("spec.auth.credential", "webhooks defined in a repository need a generic credential holding the secret")
			} else {
				t.credIDs[res.Name] = s.webhookCredential(ctx, &v, p, res.Webhook.Auth)
			}
		case resources.KindChainRule:
			var cur store.ChainRule
			cur, exists = existingChain[strings.ToLower(res.Name)]
			o = cur.Origin
			if exists && claims(o) {
				t.chains[res.Name] = cur
			}
			s.checkChainRule(&v, *res.ChainRule, lookup, edges)
			if (!exists || claims(o)) && len(v.errs) == 0 {
				edges = append(edges, chainEdge{from: res.ChainRule.From, to: res.ChainRule.To})
			}
		default:
			continue
		}
		if exists && claims(o) && !ours(o) {
			t.adopted = append(t.adopted, res.Key())
		}
		if exists && !claims(o) {
			at.Message = fmt.Sprintf("%s %s already exists %s", kindNoun(res.Kind), res.Name, owner(o))
			addProb(at)
			continue
		}
		report(&v)
		t.resources = append(t.resources, res)
	}
	return t, nil
}

func kindNoun(kind string) string {
	switch kind {
	case resources.KindChainRule:
		return "chain rule"
	case resources.KindSchedule:
		return "schedule"
	case resources.KindWebhook:
		return "webhook"
	case resources.KindJob:
		return "job"
	case resources.KindInventory:
		return "inventory"
	}
	return kind
}

// applyGitTriggers creates and updates a repository's triggers, after its
// jobs, and deletes the ones it no longer defines.
func (s *Service) applyGitTriggers(ctx context.Context, q store.Queries, p store.Project, r store.Repository, t gitTriggers,
	origin func(resources.Resource) store.Origin, sum *store.SyncSummary) error {
	jobID := func(name string) (string, error) {
		j, err := q.GetJobByName(ctx, p.ID, name)
		if err != nil {
			return "", fmt.Errorf("job %s: %w", name, err)
		}
		return j.ID, nil
	}
	seen := map[string]bool{}
	for _, res := range t.resources {
		seen[foldKey(res.Kind, res.Name)] = true
		o := origin(res)
		switch res.Kind {
		case resources.KindSchedule:
			spec := *res.Schedule
			id, err := jobID(spec.Job)
			if err != nil {
				return err
			}
			cur, ok := t.schedules[res.Name]
			if !ok {
				if _, err := q.CreateSchedule(ctx, newSchedule(p.ID, id, res.Name, res.Description, spec, o)); err != nil {
					return fmt.Errorf("creating schedule %s: %w", res.Name, err)
				}
				sum.Created = append(sum.Created, res.Key())
				continue
			}
			next := cur
			next.Name = res.Name
			applySchedule(&next, id, res.Description, spec)
			next.Origin = o
			if sameSchedule(cur, next) {
				continue
			}
			if _, err := q.UpdateSchedule(ctx, next); err != nil {
				return fmt.Errorf("updating schedule %s: %w", res.Name, err)
			}
			sum.Updated = append(sum.Updated, res.Key())
		case resources.KindWebhook:
			spec := *res.Webhook
			id, err := jobID(spec.Job)
			if err != nil {
				return err
			}
			cur, ok := t.webhooks[res.Name]
			if !ok {
				token, err := randomToken(24)
				if err != nil {
					return err
				}
				if _, err := q.CreateWebhook(ctx, newWebhook(p.ID, id, res.Name, res.Description, token, spec, t.credIDs[res.Name], o)); err != nil {
					return fmt.Errorf("creating webhook %s: %w", res.Name, err)
				}
				sum.Created = append(sum.Created, res.Key())
				continue
			}
			next := cur
			next.Name = res.Name
			next.JobID, next.Description, next.AuthType, next.AuthHeader = id, res.Description, spec.Auth.Type, spec.Auth.Header
			next.Secret, next.SecretCredentialID, next.SecretKey = "", t.credIDs[res.Name], spec.Auth.Key
			next.Filters, next.Options, next.Enabled, next.Origin = spec.Filters, spec.Options, *spec.Enabled, o
			if sameWebhook(cur, next) {
				continue
			}
			if _, err := q.UpdateWebhook(ctx, next); err != nil {
				return fmt.Errorf("updating webhook %s: %w", res.Name, err)
			}
			sum.Updated = append(sum.Updated, res.Key())
		case resources.KindChainRule:
			spec := *res.ChainRule
			from, err := jobID(spec.From)
			if err != nil {
				return err
			}
			to, err := jobID(spec.To)
			if err != nil {
				return err
			}
			cur, ok := t.chains[res.Name]
			if !ok {
				if _, err := q.CreateChainRule(ctx, store.NewChainRule{ProjectID: p.ID, Name: res.Name, FromJobID: from, ToJobID: to,
					On: spec.On, Options: spec.Options, Enabled: *spec.Enabled, Origin: o}); err != nil {
					return fmt.Errorf("creating chain rule %s: %w", res.Name, err)
				}
				sum.Created = append(sum.Created, res.Key())
				continue
			}
			next := cur
			next.Name = res.Name
			next.FromJobID, next.ToJobID, next.On, next.Options, next.Enabled, next.Origin = from, to, spec.On, spec.Options, *spec.Enabled, o
			if sameChainRule(cur, next) {
				continue
			}
			if _, err := q.UpdateChainRule(ctx, next); err != nil {
				return fmt.Errorf("updating chain rule %s: %w", res.Name, err)
			}
			sum.Updated = append(sum.Updated, res.Key())
		}
	}

	ours := func(o store.Origin) bool { return o.RepositoryID != nil && *o.RepositoryID == r.ID }
	scs, err := q.ListSchedulesByOrigin(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, x := range scs {
		if key := resources.KindSchedule + "/" + x.Name; ours(x.Origin) && !seen[foldKey(resources.KindSchedule, x.Name)] {
			if err := q.DeleteSchedule(ctx, x.ID); err != nil {
				return err
			}
			sum.Deleted = append(sum.Deleted, key)
		}
	}
	whs, err := q.ListWebhooksByOrigin(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, x := range whs {
		if key := resources.KindWebhook + "/" + x.Name; ours(x.Origin) && !seen[foldKey(resources.KindWebhook, x.Name)] {
			if err := q.DeleteWebhook(ctx, x.ID); err != nil {
				return err
			}
			sum.Deleted = append(sum.Deleted, key)
		}
	}
	crs, err := q.ListChainRulesByOrigin(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, x := range crs {
		if key := resources.KindChainRule + "/" + x.Name; ours(x.Origin) && !seen[foldKey(resources.KindChainRule, x.Name)] {
			if err := q.DeleteChainRule(ctx, x.ID); err != nil {
				return err
			}
			sum.Deleted = append(sum.Deleted, key)
		}
	}
	return nil
}

// The same* functions compare what a sync sets, ignoring the commit (a new
// commit that doesn't touch a resource doesn't change it).

func sameSchedule(a, b store.Schedule) bool {
	return a.Name == b.Name && a.JobID == b.JobID && a.Description == b.Description && a.Cron == b.Cron && a.Timezone == b.Timezone &&
		reflect.DeepEqual(nonNilMap(a.Options), nonNilMap(b.Options)) && a.Enabled == b.Enabled && a.Misfire == b.Misfire &&
		a.MisfireGrace == b.MisfireGrace && a.Origin.Path == b.Origin.Path && sameTime(a.NextFireAt, b.NextFireAt)
}

func sameTime(a, b *time.Time) bool {
	return (a == nil) == (b == nil) && (a == nil || a.Equal(*b))
}

func sameWebhook(a, b store.Webhook) bool {
	return a.Name == b.Name && a.JobID == b.JobID && a.Description == b.Description && a.AuthType == b.AuthType && a.AuthHeader == b.AuthHeader &&
		a.Secret == b.Secret && reflect.DeepEqual(a.SecretCredentialID, b.SecretCredentialID) && a.SecretKey == b.SecretKey &&
		reflect.DeepEqual(nonNilFilters(a.Filters), nonNilFilters(b.Filters)) && reflect.DeepEqual(nonNilMap(a.Options), nonNilMap(b.Options)) &&
		a.Enabled == b.Enabled && a.Origin.Path == b.Origin.Path
}

func nonNilFilters(f []store.WebhookFilter) []store.WebhookFilter {
	if f == nil {
		return []store.WebhookFilter{}
	}
	return f
}

func sameChainRule(a, b store.ChainRule) bool {
	return a.Name == b.Name && a.FromJobID == b.FromJobID && a.ToJobID == b.ToJobID && a.On == b.On &&
		reflect.DeepEqual(nonNilMap(a.Options), nonNilMap(b.Options)) && a.Enabled == b.Enabled && a.Origin.Path == b.Origin.Path
}
