package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/names"
	"github.com/samkirsch10/command-control/internal/resources"
	"github.com/samkirsch10/command-control/internal/store"
)

// ApplyFile is one YAML file given to apply.
type ApplyFile struct {
	Path    string
	Content []byte
}

// Apply actions.
const (
	ApplyCreated   = "created"
	ApplyUpdated   = "updated"
	ApplyUnchanged = "unchanged"
)

// ApplyResult is what apply did, or would do, to one resource.
type ApplyResult struct {
	Kind, Name string
	Action     string
	// Before and After are the resource as YAML ("" when it doesn't exist).
	Before, After string
	// Secret is a webhook's generated secret, shown once.
	Secret string
}

// applyOrder applies resources after what they refer to.
var applyOrder = map[string]int{
	resources.KindInventory: 0, resources.KindJob: 1, resources.KindSchedule: 2, resources.KindWebhook: 2, resources.KindChainRule: 3,
}

// Apply creates or updates local resources from YAML (CLI-3, D-095). It
// never deletes, and refuses resources defined in a repository. Everything
// is validated first and written in one transaction, so it applies all or
// nothing. With dryRun nothing is written.
func (s *Service) Apply(ctx context.Context, project string, files []ApplyFile, dryRun bool) ([]ApplyResult, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	pr, err := principal(ctx)
	if err != nil {
		return nil, err
	}

	// Parse, with the same envelope rules as Git sync.
	var v validator
	at := func(res resources.Resource) string { return fmt.Sprintf("%s:%d %s", res.File, res.Line, res.Key()) }
	var parsed []resources.Resource
	seen := map[string]resources.Resource{}
	for _, f := range files {
		rs, probs := resources.ParseFile(f.Path, f.Content)
		for _, pb := range probs {
			v.add(fmt.Sprintf("%s:%d", pb.File, pb.Line), "%s", pb.Message)
		}
		for _, res := range rs {
			switch {
			case res.Project != "" && res.Project != p.Name:
				v.add(at(res), "metadata.project is %q, but this is project %s", res.Project, p.Name)
				continue
			case !names.Valid(res.Name) || reservedName(res.Name):
				v.add(at(res), "metadata.name %q %s", res.Name, names.Rule)
				continue
			}
			if prev, dup := seen[foldKey(res.Kind, res.Name)]; dup {
				v.add(at(res), "also defined at %s:%d", prev.File, prev.Line)
				continue
			}
			seen[foldKey(res.Kind, res.Name)] = res
			parsed = append(parsed, res)
		}
	}
	if len(parsed) == 0 && len(v.errs) == 0 {
		return nil, invalid("files", "no resources found")
	}
	slices.SortStableFunc(parsed, func(a, b resources.Resource) int { return applyOrder[a.Kind] - applyOrder[b.Kind] })

	// Permissions for what is being applied.
	perms := map[auth.Permission]bool{}
	for _, res := range parsed {
		switch {
		case res.Kind == resources.KindInventory && res.Inventory.Kind == store.InventoryAnsiblePlugin:
			perms[auth.PermPluginInventoryEdit] = true
		case res.Kind == resources.KindInventory:
			perms[auth.PermInventoryEdit] = true
			if inv, err := s.store.GetInventoryByName(ctx, p.ID, res.Name); err == nil && inv.Kind == store.InventoryAnsiblePlugin {
				perms[auth.PermPluginInventoryEdit] = true
			} else if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
		case res.Kind == resources.KindJob:
			perms[auth.PermJobEdit] = true
			for _, st := range res.Job.Steps {
				if st.Refresh == nil || strings.TrimSpace(st.Refresh.Inventory) == "" {
					continue
				}
				if inv, err := s.store.GetInventoryByName(ctx, p.ID, strings.TrimSpace(st.Refresh.Inventory)); err == nil && inv.Kind == store.InventoryAnsiblePlugin {
					perms[auth.PermPluginInventoryEdit] = true
				} else if err != nil && !errors.Is(err, store.ErrNotFound) {
					return nil, err
				}
			}
		default:
			perms[auth.PermJobEdit] = true
		}
	}
	for perm := range perms {
		if _, _, err := s.authorizeProject(ctx, project, perm); err != nil {
			return nil, err
		}
	}

	pl, err := s.planApply(ctx, p, parsed, &v, at)
	if err != nil {
		return nil, err
	}
	if err := v.err(); err != nil {
		return nil, err
	}
	if dryRun {
		return pl.results, nil
	}
	var syncs []store.Inventory
	err = s.store.WithTx(ctx, func(q store.Queries) error {
		var err error
		syncs, err = s.writeApply(ctx, q, p, pl)
		return err
	})
	if err != nil {
		return nil, err
	}
	changes := map[string][]string{}
	for _, r := range pl.results {
		if r.Action != ApplyUnchanged {
			changes[r.Action] = append(changes[r.Action], r.Kind+"/"+r.Name)
		}
	}
	if len(changes) > 0 {
		s.audit(ctx, "apply", "project", p.Name, &p, map[string]any{"changes": changes})
	}
	for _, inv := range syncs {
		if _, err := s.queueInventorySync(ctx, p, inv, InventorySyncManual, pr, nil); err != nil {
			s.logger.Warn("queueing inventory sync after apply", "inventory", inv.Name, "error", err)
		}
	}
	return pl.results, nil
}

type applyPlan struct {
	results []ApplyResult // in parsed order
	items   []applyItem
}

// applyItem is one resource to write.
type applyItem struct {
	res    *ApplyResult
	src    resources.Resource
	action string
	// Validated inventory parts.
	invCred  *string
	invSrc   json.RawMessage
	invNodes []store.NewNode
	invCur   *store.Inventory
	hookCred *string
}

func (s *Service) planApply(ctx context.Context, p store.Project, parsed []resources.Resource, v *validator, at func(resources.Resource) string) (*applyPlan, error) {
	pl := &applyPlan{results: make([]ApplyResult, len(parsed))}
	readOnly := func(res resources.Resource, o store.Origin) bool {
		if !o.FromGit() {
			return false
		}
		v.add(at(res), "%s %s is defined in repository %s (%s); change it there, or detach it to manage it here",
			kindNoun(res.Kind), res.Name, s.originName(ctx, o), o.Path)
		return true
	}
	report := func(res resources.Resource, sub *validator) {
		for _, fe := range sub.errs {
			v.add(at(res), "%s: %s", fe.Field, fe.Message)
		}
	}

	// What the applied resources may refer to (D-104: names ignore case).
	definedInv := map[string]bool{}
	appliedJobs := map[string]jobs.Spec{}
	replacedJobs := make([]string, 0)
	replacedChains := map[string]bool{}
	for _, res := range parsed {
		switch res.Kind {
		case resources.KindInventory:
			definedInv[strings.ToLower(res.Name)] = true
		case resources.KindJob:
			key := strings.ToLower(res.Name)
			appliedJobs[key] = *res.Job
			replacedJobs = append(replacedJobs, res.Name)
		case resources.KindChainRule:
			if cr, err := s.store.GetChainRuleByName(ctx, p.ID, res.Name); err == nil && !cr.Origin.FromGit() {
				replacedChains[cr.ID] = true
			} else if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
		}
	}
	stored := s.storedJobs(ctx, p.ID)
	lookup := func(name string) (jobs.Spec, bool) {
		if sp, ok := appliedJobs[strings.ToLower(name)]; ok {
			return sp, true
		}
		return stored(name)
	}
	baseEdges, err := s.chainEdges(ctx, p.ID, "", replacedJobs...)
	if err != nil {
		return nil, err
	}
	edges := make([]chainEdge, 0, len(baseEdges))
	for _, e := range baseEdges {
		if e.id != "" && replacedChains[e.id] {
			continue
		}
		edges = append(edges, e)
	}
	for _, res := range parsed {
		if res.Kind == resources.KindJob {
			for _, st := range res.Job.Steps {
				if st.Job != nil && st.Job.Name != "" {
					edges = append(edges, chainEdge{from: res.Name, to: st.Job.Name})
				}
			}
		}
	}
	names, err := s.jobNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}

	for i, res := range parsed {
		r := &pl.results[i]
		r.Kind, r.Name = res.Kind, res.Name
		meta := jobs.Metadata{Name: res.Name, Description: res.Description}
		var sub validator
		item := applyItem{res: r, src: res}
		var before, after []byte
		switch res.Kind {
		case resources.KindJob:
			sp := *res.Job
			if err := s.validateSpec(ctx, p, &sp, definedInv); err != nil {
				e := AsError(err)
				if e.Kind != KindValidation {
					return nil, err
				}
				sub.errs = append(sub.errs, e.Details...)
			}
			// Action step target & cycle checks against existing + batch resources.
			jobEdges := make([]chainEdge, 0, len(edges))
			for _, e := range edges {
				if !strings.EqualFold(e.from, res.Name) {
					jobEdges = append(jobEdges, e)
				}
			}
			if err := s.validateJobActionStepsWith(ctx, p, res.Name, sp, &sub, appliedJobs, definedInv, jobEdges); err != nil {
				return nil, err
			}
			s.checkApplyPaths(ctx, &sub, p, sp)
			res.Job = &sp
			item.src = res
			if j, err := s.store.GetJobByName(ctx, p.ID, res.Name); err == nil {
				if readOnly(res, j.Origin) {
					continue
				}
				cur, err := toJobView(j)
				if err != nil {
					return nil, err
				}
				before, _ = resources.Marshal(res.Kind, jobs.Metadata{Name: j.Name, Description: j.Description}, cur.Spec)
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			after, _ = resources.Marshal(res.Kind, meta, sp)

		case resources.KindInventory:
			spec := *res.Inventory
			fes, cred, nodes := s.validateGitInventory(ctx, p, store.Repository{}, "", res)
			for _, fe := range fes {
				field, msg, _ := strings.Cut(fe, ": ")
				sub.add(field, "%s", msg)
			}
			item.invCred, item.invNodes = cred, nodes
			if spec.Kind != store.InventoryStatic {
				item.invSrc, _ = json.Marshal(spec.Source)
			}
			if inv, err := s.store.GetInventoryByName(ctx, p.ID, res.Name); err == nil {
				if readOnly(res, inv.Origin) {
					continue
				}
				if inv.Kind != spec.Kind {
					sub.add("spec.kind", "its kind changed from %s to %s; rename it or delete and re-add it", inv.Kind, spec.Kind)
				}
				item.invCur = &inv
				if before, err = s.inventoryYAML(ctx, inv); err != nil {
					return nil, err
				}
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			after, _ = resources.Marshal(res.Kind, meta, desiredInventory(spec, nodes))

		case resources.KindSchedule:
			s.checkSchedule(&sub, *res.Schedule, lookup)
			if sc, err := s.store.GetScheduleByName(ctx, p.ID, res.Name); err == nil {
				if readOnly(res, sc.Origin) {
					continue
				}
				cur := s.scheduleView(ctx, sc, names)
				before, _ = resources.Marshal(res.Kind, jobs.Metadata{Name: sc.Name, Description: sc.Description}, cur.Spec)
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			after, _ = resources.Marshal(res.Kind, meta, res.Schedule)

		case resources.KindWebhook:
			s.checkWebhook(&sub, *res.Webhook, lookup)
			cred, err := s.webhookCredentialFor(ctx, &sub, p, res.Webhook.Auth)
			if err != nil {
				return nil, err
			}
			item.hookCred = cred
			if w, err := s.store.GetWebhookByName(ctx, p.ID, res.Name); err == nil {
				if readOnly(res, w.Origin) {
					continue
				}
				cur := s.webhookView(ctx, w, names)
				before, _ = resources.Marshal(res.Kind, jobs.Metadata{Name: w.Name, Description: w.Description}, cur.Spec)
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			after, _ = resources.Marshal(res.Kind, meta, res.Webhook)

		case resources.KindChainRule:
			if cr, err := s.store.GetChainRuleByName(ctx, p.ID, res.Name); err == nil {
				if readOnly(res, cr.Origin) {
					continue
				}
				cur := s.chainRuleView(ctx, cr, names)
				before, _ = resources.Marshal(res.Kind, jobs.Metadata{Name: cr.Name}, cur.Spec)
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			s.checkChainRule(&sub, *res.ChainRule, lookup, edges)
			if len(sub.errs) == 0 {
				edges = append(edges, chainEdge{from: res.ChainRule.From, to: res.ChainRule.To})
			}
			if res.Description != "" {
				sub.add("metadata.description", "chain rules have no description")
			}
			after, _ = resources.Marshal(res.Kind, jobs.Metadata{Name: res.Name}, res.ChainRule)
		}
		report(res, &sub)
		r.Before, r.After = string(before), string(after)
		switch {
		case r.Before == "":
			r.Action = ApplyCreated
		case r.Before == r.After:
			r.Action = ApplyUnchanged
		default:
			r.Action = ApplyUpdated
		}
		item.action = r.Action
		pl.items = append(pl.items, item)
	}
	return pl, nil
}

// checkApplyPaths checks the repository files a job's steps use. A job
// applied from a file isn't in a repository, so its steps must name one.
func (s *Service) checkApplyPaths(ctx context.Context, v *validator, p store.Project, sp jobs.Spec) {
	for i, st := range sp.Steps {
		repo, path, field := "", "", ""
		switch {
		case st.Ansible != nil && !strings.HasPrefix(st.Ansible.Playbook, "/"):
			repo, path, field = st.Ansible.Repository, st.Ansible.Playbook, fmt.Sprintf("spec.steps[%d].ansible", i)
		case st.Script != nil && st.Script.Path != "":
			repo, path, field = st.Script.Repository, st.Script.Path, fmt.Sprintf("spec.steps[%d].script", i)
		case st.Sync != nil:
			repo, path, field = st.Sync.Repository, "", fmt.Sprintf("spec.steps[%d].sync", i)
		default:
			continue
		}
		if repo == "" {
			if st.Sync != nil {
				v.add(field+".repository", "required: name the repository to sync, as this job isn't defined in one")
			} else {
				v.add(field+".repository", "required: the file %s is in a repository, and this job isn't defined in one", path)
			}
			continue
		}
		r, err := s.repositoryByName(ctx, p.ID, repo)
		if err != nil {
			v.add(field+".repository", "no repository named %s in project %s", repo, p.Name)
			continue
		}
		if path != "" && r.LastCommit != "" && s.mirrors != nil {
			_ = s.ensureMirrorCommit(ctx, r, r.LastCommit)
			if ok, isDir, err := s.mirrors.Stat(r.ID, r.LastCommit, path); err != nil || !ok || isDir {
				v.add(field, "no file %s in repository %s (at %.10s)", path, r.Name, r.LastCommit)
			}
		}
	}
}

// desiredInventory is an inventory spec as it will be stored, with defaults
// and normalized nodes, so it compares equal to an unchanged inventory.
func desiredInventory(spec resources.InventorySpec, nodes []store.NewNode) resources.InventorySpec {
	if spec.HostKeyPolicy == "" {
		spec.HostKeyPolicy = store.HostKeyTOFU
	}
	if spec.DefaultPort == 0 {
		spec.DefaultPort = 22
	}
	if spec.Kind != store.InventoryStatic {
		spec.Nodes = nil
		return spec
	}
	creds := map[string]string{}
	for _, n := range spec.Nodes {
		creds[strings.TrimSpace(n.Name)] = n.Credential
	}
	spec.Nodes = nil
	for _, n := range nodes {
		rn := resources.Node{Name: n.Name, Hostname: n.Hostname, Username: n.Username, Tags: n.Tags, Attributes: n.Attributes,
			Credential: creds[n.Name], HostKey: n.HostKey}
		if n.Port != nil {
			rn.Port = *n.Port
		}
		spec.Nodes = append(spec.Nodes, rn)
	}
	sortNodes(spec.Nodes)
	return spec
}

func sortNodes(ns []resources.Node) {
	slices.SortFunc(ns, func(a, b resources.Node) int { return strings.Compare(a.Name, b.Name) })
	for i := range ns {
		if len(ns[i].Tags) == 0 {
			ns[i].Tags = nil
		}
		if len(ns[i].Attributes) == 0 {
			ns[i].Attributes = nil
		}
	}
}

// inventoryYAML renders a stored inventory as a resource document.
func (s *Service) inventoryYAML(ctx context.Context, inv store.Inventory) ([]byte, error) {
	credNames, err := s.credentialNames(ctx, inv.ProjectID)
	if err != nil {
		return nil, err
	}
	return s.inventoryYAMLWith(ctx, inv, credNames)
}

func (s *Service) inventoryYAMLWith(ctx context.Context, inv store.Inventory, credNames map[string]string) ([]byte, error) {
	credName := func(id *string) string {
		if id == nil {
			return ""
		}
		return credNames[*id]
	}
	spec := resources.InventorySpec{
		Kind: inv.Kind, HostKeyPolicy: inv.HostKeyPolicy, DefaultUsername: inv.DefaultUsername, DefaultPort: inv.DefaultPort,
		DefaultCredential: credName(inv.DefaultCredentialID),
	}
	if inv.Kind == store.InventoryStatic {
		nodes, err := s.store.ListNodes(ctx, inv.ID)
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			rn := resources.Node{Name: n.Name, Hostname: n.Hostname, Username: n.Username, Tags: n.Tags, Attributes: n.Attributes,
				Credential: credName(n.CredentialID), HostKey: n.HostKey}
			if n.Port != nil {
				rn.Port = *n.Port
			}
			spec.Nodes = append(spec.Nodes, rn)
		}
		sortNodes(spec.Nodes)
	} else {
		src, err := parseSource(inv)
		if err != nil {
			return nil, err
		}
		spec.Source = src
	}
	return resources.Marshal(resources.KindInventory, jobs.Metadata{Name: inv.Name, Description: inv.Description}, spec)
}

// writeApply writes a validated plan and returns the Ansible inventories to
// sync.
func (s *Service) writeApply(ctx context.Context, q store.Queries, p store.Project, pl *applyPlan) ([]store.Inventory, error) {
	var syncs []store.Inventory
	jobID := func(name string) (string, error) {
		j, err := q.GetJobByName(ctx, p.ID, name)
		if err != nil {
			return "", fmt.Errorf("job %s: %w", name, err)
		}
		return j.ID, nil
	}
	for _, it := range pl.items {
		if it.action == ApplyUnchanged {
			continue
		}
		res := it.src
		switch res.Kind {
		case resources.KindInventory:
			if _, err := s.applyInventory(ctx, q, p, res, it.invCur, it.invCred, it.invSrc, it.invNodes, store.Origin{}); err != nil {
				return nil, fmt.Errorf("inventory %s: %w", res.Name, err)
			}
			if res.Inventory.Kind != store.InventoryStatic {
				inv, err := q.GetInventoryByName(ctx, p.ID, res.Name)
				if err != nil {
					return nil, err
				}
				syncs = append(syncs, inv)
			}
		case resources.KindJob:
			raw, err := json.Marshal(res.Job)
			if err != nil {
				return nil, err
			}
			if it.action == ApplyCreated {
				if _, err := q.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: res.Name, Description: res.Description, Spec: raw}); err != nil {
					return nil, fmt.Errorf("creating job %s: %w", res.Name, err)
				}
				continue
			}
			j, err := q.GetJobByName(ctx, p.ID, res.Name)
			if err != nil {
				return nil, err
			}
			j.Name, j.Description, j.Spec = res.Name, res.Description, raw // the file's spelling of the name wins
			if _, err := q.UpdateJob(ctx, j); err != nil {
				return nil, fmt.Errorf("updating job %s: %w", res.Name, err)
			}
		case resources.KindSchedule:
			spec := *res.Schedule
			id, err := jobID(spec.Job)
			if err != nil {
				return nil, err
			}
			if it.action == ApplyCreated {
				if _, err := q.CreateSchedule(ctx, newSchedule(p.ID, id, res.Name, res.Description, spec, store.Origin{})); err != nil {
					return nil, fmt.Errorf("creating schedule %s: %w", res.Name, err)
				}
				continue
			}
			sc, err := q.GetScheduleByName(ctx, p.ID, res.Name)
			if err != nil {
				return nil, err
			}
			sc.Name = res.Name
			applySchedule(&sc, id, res.Description, spec)
			if _, err := q.UpdateSchedule(ctx, sc); err != nil {
				return nil, fmt.Errorf("updating schedule %s: %w", res.Name, err)
			}
		case resources.KindWebhook:
			spec := *res.Webhook
			id, err := jobID(spec.Job)
			if err != nil {
				return nil, err
			}
			if it.action == ApplyCreated {
				token, err := randomToken(24)
				if err != nil {
					return nil, err
				}
				nw := newWebhook(p.ID, id, res.Name, res.Description, token, spec, it.hookCred, store.Origin{})
				if it.hookCred == nil {
					if it.res.Secret, nw.Secret, err = s.newHookSecret(nw.ID); err != nil {
						return nil, err
					}
				}
				if _, err := q.CreateWebhook(ctx, nw); err != nil {
					return nil, fmt.Errorf("creating webhook %s: %w", res.Name, err)
				}
				continue
			}
			w, err := q.GetWebhookByName(ctx, p.ID, res.Name)
			if err != nil {
				return nil, err
			}
			switch {
			case it.hookCred != nil:
				w.Secret = ""
			case w.Secret == "":
				if it.res.Secret, w.Secret, err = s.newHookSecret(w.ID); err != nil {
					return nil, err
				}
			}
			w.Name, w.JobID, w.Description, w.AuthType, w.AuthHeader = res.Name, id, res.Description, spec.Auth.Type, spec.Auth.Header
			w.SecretCredentialID, w.SecretKey, w.Filters, w.Options, w.Enabled = it.hookCred, spec.Auth.Key, spec.Filters, spec.Options, *spec.Enabled
			if _, err := q.UpdateWebhook(ctx, w); err != nil {
				return nil, fmt.Errorf("updating webhook %s: %w", res.Name, err)
			}
		case resources.KindChainRule:
			spec := *res.ChainRule
			from, err := jobID(spec.From)
			if err != nil {
				return nil, err
			}
			to, err := jobID(spec.To)
			if err != nil {
				return nil, err
			}
			if it.action == ApplyCreated {
				if _, err := q.CreateChainRule(ctx, store.NewChainRule{ProjectID: p.ID, Name: res.Name, FromJobID: from, ToJobID: to,
					On: spec.On, Options: spec.Options, Enabled: *spec.Enabled}); err != nil {
					return nil, fmt.Errorf("creating chain rule %s: %w", res.Name, err)
				}
				continue
			}
			cr, err := q.GetChainRuleByName(ctx, p.ID, res.Name)
			if err != nil {
				return nil, err
			}
			cr.Name, cr.FromJobID, cr.ToJobID, cr.On, cr.Options, cr.Enabled = res.Name, from, to, spec.On, spec.Options, *spec.Enabled
			if _, err := q.UpdateChainRule(ctx, cr); err != nil {
				return nil, fmt.Errorf("updating chain rule %s: %w", res.Name, err)
			}
		}
	}
	return syncs, nil
}
