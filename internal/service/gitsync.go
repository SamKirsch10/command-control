package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/gitsync"
	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/names"
	"github.com/samkirsch10/command-control/internal/resources"
	"github.com/samkirsch10/command-control/internal/store"
)

// Sync triggers.
const (
	SyncManual   = "manual"
	SyncInterval = "interval"
	SyncWebhook  = "webhook"
	SyncCreated  = "created"
	// SyncStep: a job's sync step (D-111).
	SyncStep = "step"
)

// syncTimeout bounds one repository sync.
const syncTimeout = 2 * time.Minute

// SyncRepository syncs a repository now (job:edit) and returns the result.
func (s *Service) SyncRepository(ctx context.Context, project, name string) (store.RepositorySync, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermJobEdit)
	if err != nil {
		return store.RepositorySync{}, err
	}
	r, err := s.repositoryByName(ctx, p.ID, name)
	if err != nil {
		return store.RepositorySync{}, err
	}
	return s.syncRepository(ctx, p, r, SyncManual, false)
}

// AdoptRepository syncs a repository and lets it take over local
// resources with the names it defines (D-112): they keep their IDs,
// history and triggers, and are read-only from then on. Resources from
// another repository are never taken over.
func (s *Service) AdoptRepository(ctx context.Context, project, name string) (store.RepositorySync, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermRepositoryManage)
	if err != nil {
		return store.RepositorySync{}, err
	}
	r, err := s.repositoryByName(ctx, p.ID, name)
	if err != nil {
		return store.RepositorySync{}, err
	}
	return s.syncRepository(ctx, p, r, SyncManual, true)
}

// SyncDueRepositories syncs every repository whose interval has passed since
// lastAttempt, which the caller keeps. It runs without a user.
func (s *Service) SyncDueRepositories(ctx context.Context, lastAttempt map[string]time.Time) {
	if s.mirrors == nil {
		return
	}
	repos, err := s.store.ListAllRepositories(ctx)
	if err != nil {
		s.logger.Error("listing repositories", "error", err)
		return
	}
	seen := make(map[string]bool, len(repos))
	projects := map[string]store.Project{}
	for _, r := range repos {
		seen[r.ID] = true
		if r.SyncInterval <= 0 || time.Since(lastAttempt[r.ID]) < r.SyncInterval || ctx.Err() != nil {
			continue
		}
		if r.LastSyncAt != nil && time.Since(*r.LastSyncAt) < r.SyncInterval {
			lastAttempt[r.ID] = *r.LastSyncAt
			continue
		}
		lastAttempt[r.ID] = time.Now()
		p, ok := projects[r.ProjectID]
		if !ok {
			p, err = s.store.GetProject(ctx, r.ProjectID)
			if err != nil {
				continue
			}
			projects[r.ProjectID] = p
		}
		if _, err := s.syncRepository(ctx, p, r, SyncInterval, false); err != nil && ctx.Err() == nil {
			s.logger.Warn("repository sync failed", "project", p.Name, "repository", r.Name, "error", err)
		}
	}
	for id := range lastAttempt {
		if !seen[id] {
			delete(lastAttempt, id)
		}
	}
}

// syncRepository fetches a repository and applies its resources, all or
// nothing (GIT-5, GIT-6). A failed sync is recorded, not returned as an
// error; the error return is for problems recording it.
func (s *Service) syncRepository(ctx context.Context, p store.Project, r store.Repository, trigger string, adopt bool) (store.RepositorySync, error) {
	if s.mirrors == nil {
		return store.RepositorySync{}, conflict("git_unavailable", "Git sync is not available on this server")
	}
	var out store.RepositorySync
	err := s.store.WithLock(ctx, "repo-sync:"+r.ID, func() error {
		// Re-read: another server or request may have synced while waiting.
		if cur, err := s.store.GetRepository(ctx, r.ID); err == nil {
			r = cur
		}
		if trigger == SyncInterval && r.SyncInterval > 0 && r.LastSyncAt != nil && time.Since(*r.LastSyncAt) < r.SyncInterval {
			return nil
		}
		sctx, cancel := context.WithTimeout(ctx, syncTimeout)
		defer cancel()
		rec := store.RepositorySync{RepositoryID: r.ID, Trigger: trigger, PreviousCommit: r.LastCommit, StartedAt: store.Now()}
		finish := func(err error) error {
			rec.FinishedAt = store.Now()
			rec.Status = store.SyncSucceeded
			if err != nil {
				rec.Status, rec.Error = store.SyncFailed, err.Error()
				if s.gitSyncFailures != nil {
					s.gitSyncFailures.Inc()
				}
			}
			if rerr := s.store.RecordRepositorySync(context.WithoutCancel(sctx), rec); rerr != nil {
				out = rec
				return rerr
			}
			if err != nil || len(rec.Summary.Created)+len(rec.Summary.Updated)+len(rec.Summary.Deleted) > 0 || trigger == SyncManual {
				details := map[string]any{"trigger": trigger, "commit": rec.Commit, "status": rec.Status}
				for k, v := range map[string][]string{"created": rec.Summary.Created, "updated": rec.Summary.Updated, "deleted": rec.Summary.Deleted, "adopted": rec.Summary.Adopted} {
					if len(v) > 0 {
						details[k] = v
					}
				}
				s.audit(sctx, "repository.sync", "repository", r.Name, &p, details)
			}
			out = rec
			return nil
		}

		auth, err := s.gitAuth(sctx, r)
		if err != nil {
			return finish(err)
		}
		c, err := s.mirrors.Fetch(sctx, r.ID, r.URL, r.Ref, auth)
		if err != nil {
			return finish(err)
		}
		rec.Commit, rec.Author, rec.Message = c.SHA, c.Author, firstLine(c.Message)
		// Routine syncs that find nothing new aren't recorded (GIT-7 is about
		// changes); a failed previous sync is retried in full.
		if trigger == SyncInterval && c.SHA == r.LastCommit && r.LastSyncStatus == store.SyncSucceeded {
			out = rec
			return nil
		}
		files, err := s.mirrors.ResourceFiles(r.ID, c.SHA, r.ResourceDir)
		if err != nil {
			return finish(err)
		}
		summary, changedInventories, err := s.reconcile(sctx, p, r, c.SHA, files, adopt)
		rec.Summary = summary
		if err != nil {
			return finish(err)
		}
		if err := finish(nil); err != nil {
			return err
		}
		// After a new commit, re-read the Ansible inventories that come from it
		// (and those whose definition changed).
		s.queueInventorySyncsAfter(sctx, p, r, c.SHA != r.LastCommit, changedInventories)
		return nil
	})
	return out, err
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	if len(line) > 200 {
		line = line[:200]
	}
	return line
}

// maxProblems bounds the problems a failed sync reports.
const maxProblems = 25

// reconcile validates every resource, then creates, updates and deletes
// what the repository defines in one transaction. It returns the inventories
// it created or changed.
func (s *Service) reconcile(ctx context.Context, p store.Project, r store.Repository, sha string, files []gitsync.File, adopt bool) (store.SyncSummary, []string, error) {
	var parsed []resources.Resource
	var probs []string
	addProb := func(pr resources.Problem) {
		probs = append(probs, pr.Error())
	}
	seen := map[string]resources.Resource{}
	for _, f := range files {
		rs, ps := resources.ParseFile(f.Path, f.Data)
		for _, pr := range ps {
			addProb(pr)
		}
		for _, res := range rs {
			at := resources.Problem{File: res.File, Line: res.Line}
			switch {
			case res.Project != "" && res.Project != p.Name:
				at.Message = fmt.Sprintf("metadata.project is %q, but repository %s belongs to project %s", res.Project, r.Name, p.Name)
				addProb(at)
				continue
			case !names.Valid(res.Name) || reservedName(res.Name):
				at.Message = fmt.Sprintf("metadata.name %q %s", res.Name, names.Rule)
				addProb(at)
				continue
			}
			if prev, dup := seen[foldKey(res.Kind, res.Name)]; dup {
				at.Message = fmt.Sprintf("%s is also defined at %s:%d", res.Key(), prev.File, prev.Line)
				addProb(at)
				continue
			}
			seen[foldKey(res.Kind, res.Name)] = res
			parsed = append(parsed, res)
		}
	}

	// Existing resources: ours to update or delete; anyone else's is a
	// conflict (GIT-12).
	jobsHere, err := s.store.ListJobs(ctx, p.ID)
	if err != nil {
		return store.SyncSummary{}, nil, err
	}
	invsHere, err := s.store.ListInventories(ctx, p.ID)
	if err != nil {
		return store.SyncSummary{}, nil, err
	}
	ours := func(o store.Origin) bool { return o.RepositoryID != nil && *o.RepositoryID == r.ID }
	// claims is what the repository may update: its own resources and, when
	// adopting, local ones with the names it defines (D-112). Deleting what
	// it no longer defines still goes by ours.
	claims := func(o store.Origin) bool { return ours(o) || (adopt && !o.FromGit()) }
	var adopted []string
	owner := func(o store.Origin) string {
		if !o.FromGit() {
			return "locally (detached or created in the UI or API)"
		}
		if other, err := s.store.GetRepository(ctx, *o.RepositoryID); err == nil {
			return "in repository " + other.Name
		}
		return "in another repository"
	}
	// Names are unique ignoring case (D-104): a resource whose name only
	// changed case is the same resource, renamed.
	existingJob := map[string]store.Job{}
	for _, j := range jobsHere {
		existingJob[strings.ToLower(j.Name)] = j
	}
	existingInv := map[string]store.Inventory{}
	for _, inv := range invsHere {
		existingInv[strings.ToLower(inv.Name)] = inv
	}
	// Inventories and jobs the repository defines can be targets of its jobs.
	definedInv := map[string]bool{}
	definedJobs := map[string]jobs.Spec{}
	for _, res := range parsed {
		switch res.Kind {
		case resources.KindInventory:
			definedInv[strings.ToLower(res.Name)] = true
		case resources.KindJob:
			definedJobs[strings.ToLower(res.Name)] = *res.Job
		}
	}
	var actionEdges []chainEdge
	for _, j := range jobsHere {
		if ours(j.Origin) {
			continue
		}
		if claims(j.Origin) {
			if _, ok := definedJobs[strings.ToLower(j.Name)]; ok {
				continue
			}
		}
		if sp, err := jobs.DecodeJSON(j.Spec); err == nil {
			for _, st := range sp.Steps {
				if st.Job != nil && st.Job.Name != "" {
					actionEdges = append(actionEdges, chainEdge{from: j.Name, to: st.Job.Name})
				}
			}
		}
	}
	if ruleEdges, err := s.store.ListChainRules(ctx, p.ID); err == nil {
		jobNamesByID := make(map[string]string, len(jobsHere))
		for _, j := range jobsHere {
			jobNamesByID[j.ID] = j.Name
		}
		for _, cr := range ruleEdges {
			if !ours(cr.Origin) {
				actionEdges = append(actionEdges, chainEdge{id: cr.ID, from: jobNamesByID[cr.FromJobID], to: jobNamesByID[cr.ToJobID]})
			}
		}
	}
	for _, res := range parsed {
		if res.Kind == resources.KindJob {
			for _, st := range res.Job.Steps {
				if st.Job != nil && st.Job.Name != "" {
					actionEdges = append(actionEdges, chainEdge{from: res.Name, to: st.Job.Name})
				}
			}
		}
	}

	type planned struct {
		res  resources.Resource
		job  *store.Job       // existing, for updates
		inv  *store.Inventory // existing, for updates
		spec json.RawMessage
		src  json.RawMessage
		cred *string
		node []store.NewNode
	}
	var plan []planned
	for _, res := range parsed {
		at := resources.Problem{File: res.File, Line: res.Line}
		pl := planned{res: res}
		switch res.Kind {
		case resources.KindJob:
			if j, ok := existingJob[strings.ToLower(res.Name)]; ok {
				if claims(j.Origin) && !ours(j.Origin) {
					adopted = append(adopted, res.Key())
				}
				if !claims(j.Origin) {
					at.Message = fmt.Sprintf("job %s already exists %s", res.Name, owner(j.Origin))
					addProb(at)
					continue
				}
				pl.job = &j
			}
			for _, fe := range s.validateGitJob(ctx, p, r, sha, res, definedInv, definedJobs, actionEdges) {
				at.Message = fe
				addProb(at)
			}
			pl.spec, _ = json.Marshal(res.Job)
		case resources.KindInventory:
			if inv, ok := existingInv[strings.ToLower(res.Name)]; ok {
				if claims(inv.Origin) && !ours(inv.Origin) {
					adopted = append(adopted, res.Key())
				}
				if !claims(inv.Origin) {
					at.Message = fmt.Sprintf("inventory %s already exists %s", res.Name, owner(inv.Origin))
					addProb(at)
					continue
				}
				pl.inv = &inv
			}
			fes, cred, nodes := s.validateGitInventory(ctx, p, r, sha, res)
			for _, fe := range fes {
				at.Message = fe
				addProb(at)
			}
			pl.cred, pl.node = cred, nodes
			if res.Inventory.Kind != store.InventoryStatic {
				pl.src, _ = json.Marshal(res.Inventory.Source)
			}
		default:
			continue // triggers: planGitTriggers
		}
		plan = append(plan, pl)
	}
	trig, err := s.planGitTriggers(ctx, p, parsed, ours, claims, owner, addProb)
	if err != nil {
		return store.SyncSummary{}, nil, err
	}
	if len(probs) > 0 {
		if len(probs) > maxProblems {
			probs = append(probs[:maxProblems], fmt.Sprintf("… and %d more problems", len(probs)-maxProblems))
		}
		return store.SyncSummary{}, nil, errors.New(strings.Join(probs, "\n"))
	}

	var sum store.SyncSummary
	var changedInv []string
	origin := func(res resources.Resource) store.Origin {
		return store.Origin{RepositoryID: &r.ID, Path: res.File, Commit: sha}
	}
	err = s.store.WithTx(ctx, func(q store.Queries) error {
		for _, pl := range plan {
			res := pl.res
			switch {
			case res.Kind == resources.KindJob && pl.job == nil:
				if _, err := q.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: res.Name, Description: res.Description, Spec: pl.spec, Origin: origin(res)}); err != nil {
					return fmt.Errorf("creating job %s: %w", res.Name, err)
				}
				sum.Created = append(sum.Created, res.Key())
			case res.Kind == resources.KindJob:
				j := *pl.job
				if j.Name == res.Name && j.Description == res.Description && j.Origin.Path == res.File && jsonEqual(j.Spec, pl.spec) {
					continue
				}
				j.Name, j.Description, j.Spec, j.Origin = res.Name, res.Description, pl.spec, origin(res)
				if _, err := q.UpdateJob(ctx, j); err != nil {
					return fmt.Errorf("updating job %s: %w", res.Name, err)
				}
				sum.Updated = append(sum.Updated, res.Key())
			default:
				changed, err := s.applyInventory(ctx, q, p, res, pl.inv, pl.cred, pl.src, pl.node, origin(res))
				if err != nil {
					return fmt.Errorf("inventory %s: %w", res.Name, err)
				}
				switch {
				case pl.inv == nil:
					sum.Created = append(sum.Created, res.Key())
					changedInv = append(changedInv, res.Name)
				case changed:
					sum.Updated = append(sum.Updated, res.Key())
					changedInv = append(changedInv, res.Name)
				}
			}
		}
		if err := s.applyGitTriggers(ctx, q, p, r, trig, origin, &sum); err != nil {
			return err
		}
		for _, j := range jobsHere {
			if ours(j.Origin) && seen[foldKey(resources.KindJob, j.Name)].Name == "" {
				if err := q.DeleteJob(ctx, j.ID); err != nil {
					return err
				}
				sum.Deleted = append(sum.Deleted, resources.KindJob+"/"+j.Name)
			}
		}
		for _, inv := range invsHere {
			if ours(inv.Origin) && seen[foldKey(resources.KindInventory, inv.Name)].Name == "" {
				if err := q.DeleteInventory(ctx, inv.ID); err != nil {
					return err
				}
				sum.Deleted = append(sum.Deleted, resources.KindInventory+"/"+inv.Name)
			}
		}
		return nil
	})
	if err == nil {
		// Adopted resources were updated, but say so plainly.
		sum.Adopted = append(adopted, trig.adopted...)
		sum.Updated = slices.DeleteFunc(sum.Updated, func(k string) bool { return slices.Contains(sum.Adopted, k) })
	}
	return sum, changedInv, err
}

// foldKey identifies a resource the way uniqueness does, ignoring case.
func foldKey(kind, name string) string { return kind + "/" + strings.ToLower(name) }

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(x, y)
}

// validateGitJob checks a job from a repository like one created in the UI,
// plus the repository paths its steps use.
func (s *Service) validateGitJob(ctx context.Context, p store.Project, r store.Repository, sha string, res resources.Resource, definedInv map[string]bool, definedJobs map[string]jobs.Spec, actionEdges []chainEdge) []string {
	var out []string
	sp := *res.Job
	if err := s.validateSpec(ctx, p, &sp, definedInv); err != nil {
		e := AsError(err)
		if e.Kind != KindValidation {
			return []string{e.Message}
		}
		for _, d := range e.Details {
			out = append(out, d.Field+": "+d.Message)
		}
	}
	var av validator
	jobEdges := make([]chainEdge, 0, len(actionEdges))
	for _, e := range actionEdges {
		if !strings.EqualFold(e.from, res.Name) {
			jobEdges = append(jobEdges, e)
		}
	}
	if err := s.validateJobActionStepsWith(ctx, p, res.Name, sp, &av, definedJobs, definedInv, jobEdges); err != nil {
		return []string{err.Error()}
	}
	for _, d := range av.errs {
		out = append(out, d.Field+": "+d.Message)
	}
	for i, st := range sp.Steps {
		repo, path, field := "", "", ""
		switch {
		case st.Ansible != nil && !strings.HasPrefix(st.Ansible.Playbook, "/"):
			repo, path, field = st.Ansible.Repository, st.Ansible.Playbook, fmt.Sprintf("spec.steps[%d].ansible.playbook", i)
		case st.Script != nil && st.Script.Path != "":
			repo, path, field = st.Script.Repository, st.Script.Path, fmt.Sprintf("spec.steps[%d].script.path", i)
		default:
			continue
		}
		// Paths in this repository are checked at this commit; paths in
		// others when the job runs.
		if repo != "" && !names.Equal(repo, r.Name) {
			if _, err := s.repositoryByName(ctx, p.ID, repo); err != nil {
				out = append(out, fmt.Sprintf("%s: no repository named %s in project %s", field, repo, p.Name))
			}
			continue
		}
		if ok, isDir, err := s.mirrors.Stat(r.ID, sha, path); err != nil || !ok || isDir {
			out = append(out, fmt.Sprintf("%s: no file %s in the repository", field, path))
		}
	}
	return out
}

// validateGitInventory checks an inventory from a repository and returns
// its default credential and (for static inventories) its nodes.
func (s *Service) validateGitInventory(ctx context.Context, p store.Project, r store.Repository, sha string, res resources.Resource) ([]string, *string, []store.NewNode) {
	spec := res.Inventory
	var v validator
	if spec.HostKeyPolicy == "" {
		spec.HostKeyPolicy = store.HostKeyTOFU
	}
	if spec.DefaultPort == 0 {
		spec.DefaultPort = 22
	}
	v.check(slices.Contains([]string{store.InventoryStatic, store.InventoryAnsibleFile, store.InventoryAnsiblePlugin}, spec.Kind),
		"spec.kind", "must be static, ansible-file or ansible-plugin")
	validateInventorySettings(&v, res.Description, spec.HostKeyPolicy, spec.DefaultUsername, spec.DefaultPort)
	cred, err := s.resolveCredential(ctx, &v, p, "spec.default_credential", spec.DefaultCredential)
	if err != nil {
		v.add("spec.default_credential", "%v", err)
	}
	for _, pr := range spec.Source.Validate(spec.Kind, "spec") {
		v.add(pr.Path, "%s", pr.Message)
	}
	var nodes []store.NewNode
	if spec.Kind == store.InventoryStatic {
		names := map[string]bool{}
		for i, n := range spec.Nodes {
			var nv validator
			nn := store.NewNode{Name: strings.TrimSpace(n.Name), Hostname: strings.TrimSpace(n.Hostname), Username: n.Username}
			if n.Port != 0 {
				port := n.Port
				nn.Port = &port
			}
			validNodeName(&nv, "name", nn.Name)
			validateNodeConnection(&nv, nn.Hostname, nn.Port, nn.Username)
			nn.Tags = normalizeTags(&nv, n.Tags)
			nn.Attributes = normalizeAttributes(&nv, n.Attributes)
			nn.HostKey = normalizeHostKey(&nv, n.HostKey)
			if nn.CredentialID, err = s.resolveCredential(ctx, &nv, p, "credential", n.Credential); err != nil {
				nv.add("credential", "%v", err)
			}
			if names[strings.ToLower(nn.Name)] {
				nv.add("name", "duplicate node %s", nn.Name)
			}
			names[strings.ToLower(nn.Name)] = true
			for _, fe := range nv.errs {
				v.add(fmt.Sprintf("spec.nodes[%d].%s", i, fe.Field), "%s", fe.Message)
			}
			nodes = append(nodes, nn)
		}
	} else {
		if len(spec.Nodes) > 0 {
			v.add("spec.nodes", "only static inventories list nodes; %s inventories read them with Ansible", spec.Kind)
		}
		src := spec.Source
		if src.Repository != "" && !names.Equal(src.Repository, r.Name) {
			if _, err := s.repositoryByName(ctx, p.ID, src.Repository); err != nil {
				v.add("spec.repository", "no repository named %s in project %s", src.Repository, p.Name)
			}
		} else if src.Path != "" && sha != "" && s.mirrors != nil && jobs.RepoPath(src.Path) {
			if ok, _, err := s.mirrors.Stat(r.ID, sha, src.Path); err != nil || !ok {
				v.add("spec.path", "no file or directory %s in the repository", src.Path)
			}
		}
		for _, name := range src.Credentials {
			s.checkCredentialType(ctx, &v, p, "spec.credentials", name, store.CredentialGeneric)
		}
		for _, name := range src.VaultCredentials {
			s.checkCredentialType(ctx, &v, p, "spec.vault_credentials", name, store.CredentialAnsibleVault)
		}
	}
	out := make([]string, len(v.errs))
	for i, fe := range v.errs {
		out[i] = fe.Field + ": " + fe.Message
	}
	return out, cred, nodes
}

func (s *Service) checkCredentialType(ctx context.Context, v *validator, p store.Project, field, name, want string) {
	c, err := s.store.GetCredentialByName(ctx, p.ID, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		v.add(field, "no credential named %s in project %s", name, p.Name)
	case err != nil:
		v.add(field, "%v", err)
	case c.Type != want:
		v.add(field, "credential %s is a %s credential, not %s", name, c.Type, want)
	}
}

// applyInventory creates or updates an inventory from a repository, and
// replaces a static inventory's nodes. It reports whether anything changed.
func (s *Service) applyInventory(ctx context.Context, q store.Queries, p store.Project, res resources.Resource, cur *store.Inventory,
	cred *string, src json.RawMessage, nodes []store.NewNode, origin store.Origin) (bool, error) {
	spec := res.Inventory
	if spec.HostKeyPolicy == "" {
		spec.HostKeyPolicy = store.HostKeyTOFU
	}
	if spec.DefaultPort == 0 {
		spec.DefaultPort = 22
	}
	var inv store.Inventory
	var err error
	changed := false
	if cur == nil {
		inv, err = q.CreateInventory(ctx, store.NewInventory{
			ProjectID: p.ID, Name: res.Name, Kind: spec.Kind, Description: res.Description, HostKeyPolicy: spec.HostKeyPolicy,
			DefaultUsername: spec.DefaultUsername, DefaultPort: spec.DefaultPort, DefaultCredentialID: cred, Origin: origin, Source: src,
		})
		if err != nil {
			return false, err
		}
		changed = true
	} else {
		inv = *cur
		if inv.Kind != spec.Kind {
			return false, fmt.Errorf("its kind changed from %s to %s; rename it or delete and re-add it", inv.Kind, spec.Kind)
		}
		same := inv.Name == res.Name && inv.Description == res.Description && inv.HostKeyPolicy == spec.HostKeyPolicy && inv.DefaultUsername == spec.DefaultUsername &&
			inv.DefaultPort == spec.DefaultPort && reflect.DeepEqual(inv.DefaultCredentialID, cred) && inv.Origin.Path == origin.Path &&
			(spec.Kind == store.InventoryStatic || jsonEqual(inv.Source, src))
		if !same {
			inv.Name, inv.Description, inv.HostKeyPolicy, inv.DefaultUsername, inv.DefaultPort = res.Name, res.Description, spec.HostKeyPolicy, spec.DefaultUsername, spec.DefaultPort
			inv.DefaultCredentialID, inv.Origin, inv.Source = cred, origin, src
			if inv, err = q.UpdateInventory(ctx, inv); err != nil {
				return false, err
			}
			changed = true
		}
	}
	if spec.Kind != store.InventoryStatic {
		return changed, nil
	}
	existing, err := q.ListNodes(ctx, inv.ID)
	if err != nil {
		return false, err
	}
	if cur != nil && sameNodes(existing, nodes) {
		return changed, nil
	}
	if err := q.DeleteInventoryNodes(ctx, inv.ID); err != nil {
		return false, err
	}
	for _, n := range nodes {
		n.InventoryID = inv.ID
		if _, err := q.CreateNode(ctx, n); err != nil {
			return false, fmt.Errorf("node %s: %w", n.Name, err)
		}
	}
	return true, nil
}

func sameNodes(have []store.Node, want []store.NewNode) bool {
	if len(have) != len(want) {
		return false
	}
	byName := map[string]store.Node{}
	for _, n := range have {
		byName[strings.ToLower(n.Name)] = n
	}
	for _, w := range want {
		h, ok := byName[strings.ToLower(w.Name)]
		if !ok || h.Name != w.Name || h.Hostname != w.Hostname || !reflect.DeepEqual(h.Port, w.Port) || h.Username != w.Username ||
			!slices.Equal(h.Tags, w.Tags) || !reflect.DeepEqual(nonNilMap(h.Attributes), nonNilMap(w.Attributes)) ||
			!reflect.DeepEqual(h.CredentialID, w.CredentialID) || h.HostKey != w.HostKey {
			return false
		}
	}
	return true
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// parseSource reads an inventory's Ansible source.
func parseSource(inv store.Inventory) (inventory.Source, error) {
	return inventory.ParseSource(inv.Source)
}
