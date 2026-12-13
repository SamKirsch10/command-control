package service

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/names"
	"github.com/samkirsch10/command-control/internal/store"
)

// Inventory sync triggers.
const (
	InventorySyncManual     = "manual"
	InventorySyncRepository = "repository-sync"
	InventorySyncInterval   = "interval"
	// InventorySyncStep: a job's refresh step (D-111).
	InventorySyncStep = "step"
)

// SystemJobPrefix names inventory sync executions ("inventory/<name>").
const SystemJobPrefix = "inventory/"

// RefreshInventory queues a sync of an Ansible inventory now (inventory:edit;
// plugin inventories need inventory:plugin:edit).
func (s *Service) RefreshInventory(ctx context.Context, project, name string) (store.Execution, error) {
	p, access, err := s.authorizeProject(ctx, project, auth.PermInventoryEdit)
	if err != nil {
		return store.Execution{}, err
	}
	inv, err := s.inventoryByName(ctx, p.ID, name)
	if err != nil {
		return store.Execution{}, err
	}
	if inv.Kind == store.InventoryAnsiblePlugin && !access.Can(auth.PermPluginInventoryEdit) {
		return store.Execution{}, errForbidden
	}
	pr, err := principal(ctx)
	if err != nil {
		return store.Execution{}, err
	}
	return s.queueInventorySync(ctx, p, inv, InventorySyncManual, pr, nil)
}

// stepParent links an execution to the step of another that started it.
type stepParent struct {
	executionID string
	step        int
	depth       int
}

// queueInventorySync queues an inventory sync, unless one is already waiting.
func (s *Service) queueInventorySync(ctx context.Context, p store.Project, inv store.Inventory, trigger string, pr *auth.Principal, parent *stepParent) (store.Execution, error) {
	if inv.Kind != store.InventoryAnsibleFile && inv.Kind != store.InventoryAnsiblePlugin {
		return store.Execution{}, conflict("not_ansible_inventory", "inventory "+inv.Name+" is static; only Ansible inventories sync")
	}
	if s.dispatcher == nil {
		return store.Execution{}, conflict("execution_unavailable", "executions are not available on this server")
	}
	var out store.Execution
	err := s.store.WithLock(ctx, "inv-sync:"+inv.ID, func() error {
		if cur, err := s.store.GetInventory(ctx, inv.ID); err == nil {
			inv = cur
		}
		if parent == nil && inv.SyncExecutionID != "" && inv.SyncStatus == store.InventorySyncQueued {
			if ex, err := s.store.GetExecution(ctx, inv.SyncExecutionID); err == nil && !store.ExecutionFinished(ex.Status) {
				out = ex
				return nil
			}
		}
		src, err := parseSource(inv)
		if err != nil {
			return fmt.Errorf("inventory %s: %w", inv.Name, err)
		}
		src.Normalize(inv.Kind)
		task, err := src.Task(inv.ID, inv.Kind)
		if err != nil {
			return err
		}
		spec := jobs.Spec{Targets: jobs.Targets{Inventory: inv.Name}, WorkerSelector: src.WorkerSelector, InventorySync: task}
		spec.Normalize()
		pins, err := s.pinRepositories(ctx, p.ID, spec.Repositories(), inv.Origin)
		if err != nil {
			s.recordInventorySync(ctx, inv.ID, store.InventorySync{Status: store.InventorySyncFailed, Error: AsError(err).Message, At: store.Now()})
			return err
		}
		raw, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		ne := store.NewExecution{
			ID: store.NewID(), ProjectID: p.ID, Kind: store.KindSystem, JobName: SystemJobPrefix + inv.Name, Spec: raw,
			Trigger: trigger, TriggeredByName: "command-control", Repositories: pins,
		}
		if pr != nil {
			ne.TriggeredBy, ne.TriggeredByName = &pr.User.ID, pr.User.Username
		}
		if parent != nil {
			step := parent.step
			ne.ParentExecutionID, ne.ParentStep, ne.ChainDepth = &parent.executionID, &step, parent.depth
		}
		ex, err := s.store.CreateExecution(ctx, ne)
		if err != nil {
			return err
		}
		s.recordInventorySync(ctx, inv.ID, store.InventorySync{Status: store.InventorySyncQueued, At: store.Now(), ExecutionID: ex.ID})
		s.dispatcher.Notify()
		out = ex
		return nil
	})
	return out, err
}

func (s *Service) recordInventorySync(ctx context.Context, id string, st store.InventorySync) {
	if err := s.store.UpdateInventorySync(context.WithoutCancel(ctx), id, st); err != nil {
		s.logger.Error("recording an inventory sync", "inventory", id, "error", err)
	}
}

// queueInventorySyncsAfter queues syncs of the Ansible inventories that
// read repository r: all of them after a new commit, else the ones whose
// definition changed (post-sync actions in git-sync.md).
func (s *Service) queueInventorySyncsAfter(ctx context.Context, p store.Project, r store.Repository, newCommit bool, changed []string) {
	invs, err := s.store.ListInventories(ctx, p.ID)
	if err != nil {
		s.logger.Error("listing inventories after a sync", "error", err)
		return
	}
	for _, inv := range invs {
		if inv.Kind == store.InventoryStatic {
			continue
		}
		src, err := parseSource(inv)
		if err != nil {
			continue
		}
		definedHere := inv.Origin.RepositoryID != nil && *inv.Origin.RepositoryID == r.ID
		readsRepo := names.Equal(src.Repository, r.Name) || (src.Repository == "" && src.Path != "" && definedHere)
		inChanged := slices.ContainsFunc(changed, func(c string) bool { return names.Equal(c, inv.Name) })
		if (newCommit && readsRepo) || inChanged {
			if _, err := s.queueInventorySync(ctx, p, inv, InventorySyncRepository, nil, nil); err != nil {
				s.logger.Warn("queueing an inventory sync", "inventory", inv.Name, "error", err)
			}
		}
	}
}

// RefreshDueInventories queues syncs of plugin inventories whose refresh
// interval has passed, and of Ansible inventories that never synced.
// lastAttempt is kept by the caller.
func (s *Service) RefreshDueInventories(ctx context.Context, lastAttempt map[string]time.Time) {
	if s.dispatcher == nil {
		return
	}
	seen := map[string]bool{}
	projects := map[string]store.Project{}
	for _, kind := range []string{store.InventoryAnsibleFile, store.InventoryAnsiblePlugin} {
		invs, err := s.store.ListAllInventories(ctx, kind)
		if err != nil {
			s.logger.Error("listing inventories", "error", err)
			return
		}
		for _, inv := range invs {
			seen[inv.ID] = true
			src, err := parseSource(inv)
			if err != nil {
				continue
			}
			src.Normalize(inv.Kind)
			due := inv.SyncStatus == ""
			if inv.Kind == store.InventoryAnsiblePlugin {
				last := lastAttempt[inv.ID]
				if inv.SyncedAt != nil && inv.SyncedAt.After(last) {
					last = *inv.SyncedAt
				}
				due = due || time.Since(last) >= time.Duration(src.RefreshInterval)
			}
			if !due || time.Since(lastAttempt[inv.ID]) < time.Minute {
				continue
			}
			lastAttempt[inv.ID] = time.Now()
			p, ok := projects[inv.ProjectID]
			if !ok {
				p, err = s.store.GetProject(ctx, inv.ProjectID)
				if err != nil {
					continue
				}
				projects[inv.ProjectID] = p
			}
			if _, err := s.queueInventorySync(ctx, p, inv, InventorySyncInterval, nil, nil); err != nil && ctx.Err() == nil {
				s.logger.Warn("queueing an inventory sync", "project", p.Name, "inventory", inv.Name, "error", err)
			}
		}
	}
	for id := range lastAttempt {
		if !seen[id] {
			delete(lastAttempt, id)
		}
	}
}

// --- results (called by the engine for system executions)

// InventoryResult maps ansible-inventory --list output to the inventory's
// nodes. Problems are recorded on the inventory and returned as notes for
// the execution's output, never as an error: a bad inventory mustn't make
// the worker retry its report.
func (s *Service) InventoryResult(ctx context.Context, ex store.Execution, data []byte) (notes []string) {
	spec, err := jobs.DecodeJSON(ex.Spec)
	if err != nil || spec.InventorySync == nil {
		return []string{"not an inventory sync"}
	}
	t := spec.InventorySync
	inv, err := s.store.GetInventory(ctx, t.InventoryID)
	if err != nil {
		return []string{"the inventory no longer exists"}
	}
	if inv.SyncExecutionID != "" && inv.SyncExecutionID != ex.ID {
		return []string{fmt.Sprintf("ignoring stale sync result (superseded by %s)", inv.SyncExecutionID)}
	}
	nodes, notes, err := mapAnsibleInventory(data)
	if err != nil {
		msg := "reading the ansible-inventory output: " + err.Error()
		s.recordInventorySync(ctx, inv.ID, store.InventorySync{Status: store.InventorySyncFailed, Error: msg, At: store.Now()})
		return append(notes, msg)
	}
	err = s.store.WithTx(ctx, func(q store.Queries) error {
		if err := q.DeleteInventoryNodes(ctx, inv.ID); err != nil {
			return err
		}
		for _, n := range nodes {
			n.InventoryID = inv.ID
			if _, err := q.CreateNode(ctx, n); err != nil {
				return fmt.Errorf("node %s: %w", n.Name, err)
			}
		}
		return nil
	})
	if err != nil {
		s.recordInventorySync(ctx, inv.ID, store.InventorySync{Status: store.InventorySyncFailed, Error: err.Error(), At: store.Now()})
		return append(notes, "saving the nodes: "+err.Error())
	}
	commit := ""
	if t.Repository != "" {
		if pin, ok := lookupPinnedRepo(ex.Repositories, t.Repository); ok {
			commit = pin.Commit
		}
	}
	s.recordInventorySync(ctx, inv.ID, store.InventorySync{Status: store.InventorySyncSucceeded, At: store.Now(), Commit: commit})
	return append(notes, fmt.Sprintf("inventory %s now has %d nodes", inv.Name, len(nodes)))
}

func lookupPinnedRepo(repos map[string]store.PinnedRepository, name string) (store.PinnedRepository, bool) {
	if p, ok := repos[name]; ok {
		return p, true
	}
	for k, p := range repos {
		if names.Equal(k, name) {
			return p, true
		}
	}
	return store.PinnedRepository{}, false
}

// SystemFinished records a failed inventory sync (a successful one was
// recorded with its result).
func (s *Service) SystemFinished(ctx context.Context, ex store.Execution, status, msg string) {
	spec, err := jobs.DecodeJSON(ex.Spec)
	if err != nil || spec.InventorySync == nil || status == store.ExecSucceeded {
		return
	}
	inv, err := s.store.GetInventory(ctx, spec.InventorySync.InventoryID)
	if err != nil || (inv.SyncExecutionID != "" && inv.SyncExecutionID != ex.ID) {
		return
	}
	if msg == "" {
		msg = "the sync " + strings.ReplaceAll(status, "_", " ")
	}
	s.recordInventorySync(ctx, spec.InventorySync.InventoryID, store.InventorySync{Status: store.InventorySyncFailed, Error: msg, At: store.Now()})
}

// mapAnsibleInventory turns ansible-inventory --list JSON into nodes (INV-A3):
// hosts become nodes, ansible_host/port/user their connection, group
// membership (with parent groups) their tags, and host variables (which
// include group variables) their attributes.
func mapAnsibleInventory(data []byte) ([]store.NewNode, []string, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, nil, err
	}
	var meta struct {
		HostVars map[string]map[string]any `json:"hostvars"`
	}
	if m, ok := raw["_meta"]; ok {
		if err := json.Unmarshal(m, &meta); err != nil {
			return nil, nil, fmt.Errorf("_meta: %w", err)
		}
	}
	for h, vars := range meta.HostVars {
		for k, v := range vars {
			vars[k] = unwrapUnsafe(v)
		}
		meta.HostVars[h] = vars
	}
	type group struct {
		Hosts    []string `json:"hosts"`
		Children []string `json:"children"`
	}
	groups := map[string]group{}
	for name, g := range raw {
		if name == "_meta" {
			continue
		}
		var gr group
		if err := json.Unmarshal(g, &gr); err != nil {
			return nil, nil, fmt.Errorf("group %s: %w", name, err)
		}
		groups[name] = gr
	}
	hostGroups := map[string][]string{}
	var walk func(name string, ancestors []string, depth int)
	walk = func(name string, ancestors []string, depth int) {
		g, ok := groups[name]
		if !ok || depth > 50 || slices.Contains(ancestors, name) {
			return
		}
		path := append(slices.Clone(ancestors), name)
		for _, h := range g.Hosts {
			for _, a := range path {
				if a != "all" && a != "ungrouped" && !slices.Contains(hostGroups[h], a) {
					hostGroups[h] = append(hostGroups[h], a)
				}
			}
			if _, ok := hostGroups[h]; !ok {
				hostGroups[h] = []string{}
			}
		}
		for _, c := range g.Children {
			walk(c, path, depth+1)
		}
	}
	walk("all", nil, 0)
	for h := range meta.HostVars {
		if _, ok := hostGroups[h]; !ok {
			hostGroups[h] = []string{}
		}
	}

	var nodes []store.NewNode
	var notes, badNames []string
	skippedVars := 0
	for _, host := range slices.Sorted(maps.Keys(hostGroups)) {
		if !nodeNameRe.MatchString(host) {
			badNames = append(badNames, host)
			continue
		}
		vars := meta.HostVars[host]
		n := store.NewNode{Name: host, Hostname: host, Attributes: map[string]string{}}
		if h := str(vars["ansible_host"]); h != "" {
			n.Hostname = h
		}
		if p, err := strconv.Atoi(str(vars["ansible_port"])); err == nil && p > 0 && p < 65536 {
			n.Port = &p
		}
		n.Username = str(vars["ansible_user"])
		if n.Username == "" {
			n.Username = str(vars["ansible_ssh_user"])
		}
		if !hostnameRe.MatchString(n.Hostname) || (n.Username != "" && !sshUserRe.MatchString(n.Username)) {
			badNames = append(badNames, host)
			continue
		}
		for _, g := range hostGroups[host] {
			if tagRe.MatchString(g) && len(n.Tags) < maxTags {
				n.Tags = append(n.Tags, g)
			}
		}
		for _, k := range slices.Sorted(maps.Keys(vars)) {
			switch k {
			case "ansible_host", "ansible_port", "ansible_user", "ansible_ssh_user":
				continue
			}
			v, ok := attributeValue(vars[k])
			if !ok || !attributeKeyRe.MatchString(k) || utf8.RuneCountInString(v) > maxAttributeLength || len(n.Attributes) >= maxAttributes {
				skippedVars++
				continue
			}
			n.Attributes[k] = v
		}
		nodes = append(nodes, n)
	}
	if len(badNames) > 0 {
		notes = append(notes, fmt.Sprintf("skipped %d hosts with names or connection settings command-control can't use: %s", len(badNames), strings.Join(first(badNames, 10), ", ")))
	}
	if skippedVars > 0 {
		notes = append(notes, fmt.Sprintf("left out %d host variables (vaulted, too long, or more than %d per host)", skippedVars, maxAttributes))
	}
	return nodes, notes, nil
}

func first(s []string, n int) []string {
	if len(s) > n {
		return append(slices.Clone(s[:n]), "…")
	}
	return s
}

// unwrapUnsafe removes the {"__ansible_unsafe": value} wrapper that
// ansible-inventory puts around values Ansible won't template, such as
// everything an inventory plugin gets from an API.
func unwrapUnsafe(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if inner, ok := x["__ansible_unsafe"]; ok && len(x) == 1 {
			return unwrapUnsafe(inner)
		}
		for k, e := range x {
			x[k] = unwrapUnsafe(e)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = unwrapUnsafe(e)
		}
		return x
	}
	return v
}

// str renders a scalar connection setting; lists and maps give "".
func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

// attributeValue renders a host variable. Vaulted values (still encrypted
// in ansible-inventory's output) are left out.
func attributeValue(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case map[string]any:
		if _, vaulted := x["__ansible_vault"]; vaulted {
			return "", false
		}
	case nil:
		return "", true
	}
	b, err := json.Marshal(v)
	return string(b), err == nil
}
