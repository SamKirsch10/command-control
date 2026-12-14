package service

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/samkirsch10/command-control/internal/jobs"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/inventory/filter"
	"github.com/samkirsch10/command-control/internal/store"
)

// HostKeyPolicies lists the valid inventory host key policies (D-020).
var HostKeyPolicies = []string{store.HostKeyTOFU, store.HostKeyStrict, store.HostKeyInsecure}

// InventoryView is an inventory with its references resolved for display.
type InventoryView struct {
	store.Inventory
	DefaultCredential string // credential name, or ""
	NodeCount         int64
	// OriginRepository names the repository the inventory is defined in.
	OriginRepository string
	// Source is an Ansible inventory's source.
	Source inventory.Source
}

// NodeView is a node with references and effective connection settings resolved.
type NodeView struct {
	store.Node
	Credential string // the node's own credential name, or ""
	// Effective settings after applying inventory defaults.
	EffectiveUsername   string
	EffectivePort       int
	EffectiveCredential string
}

// InventoryInput creates an inventory.
type InventoryInput struct {
	Name              string
	Description       string
	HostKeyPolicy     string // default tofu
	DefaultUsername   string
	DefaultPort       int    // default 22
	DefaultCredential string // credential name, or "" for none
	// Kind is static (default), ansible-file or ansible-plugin; Source
	// configures the Ansible kinds.
	Kind   string
	Source inventory.Source
}

// InventoryUpdate changes the non-nil fields of an inventory.
// DefaultCredential "" clears it.
type InventoryUpdate struct {
	Description       *string
	HostKeyPolicy     *string
	DefaultUsername   *string
	DefaultPort       *int
	DefaultCredential *string
	Source            *inventory.Source // Ansible inventories only
}

// NodeInput creates a node.
type NodeInput struct {
	Name       string
	Hostname   string
	Port       *int // nil: inventory default
	Username   string
	Tags       []string
	Attributes map[string]string
	Credential string // credential name, or "" for the inventory default
	HostKey    string
}

// NodeUpdate changes the non-nil fields of a node. Port 0, Credential "" and
// HostKey "" reset to the inventory default / none.
type NodeUpdate struct {
	Hostname   *string
	Port       *int
	Username   *string
	Tags       *[]string
	Attributes *map[string]string
	Credential *string
	HostKey    *string
}

var (
	nodeNameRe     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,126}[A-Za-z0-9])?$`)
	hostnameRe     = regexp.MustCompile(`^[A-Za-z0-9._:%\[\]-]{1,253}$`)
	sshUserRe      = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._@\\-]{0,63}$`)
	tagRe          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,63}$`)
	attributeKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
)

const (
	maxTags            = 50
	maxAttributes      = 100
	maxAttributeLength = 1024
)

// --- inventories

// ListInventories lists a project's inventories.
func (s *Service) ListInventories(ctx context.Context, project string) ([]InventoryView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	invs, err := s.store.ListInventories(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	names, err := s.credentialNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	repos, err := s.repoNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	counts, err := s.store.CountNodesByProject(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := make([]InventoryView, 0, len(invs))
	for _, inv := range invs {
		out = append(out, s.inventoryViewFrom(inv, int64(counts[inv.ID]), names, repos))
	}
	return out, nil
}

// GetInventory returns an inventory.
func (s *Service) GetInventory(ctx context.Context, project, name string) (InventoryView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return InventoryView{}, err
	}
	inv, err := s.inventoryByName(ctx, p.ID, name)
	if err != nil {
		return InventoryView{}, err
	}
	names, err := s.credentialNames(ctx, p.ID)
	if err != nil {
		return InventoryView{}, err
	}
	return s.inventoryView(ctx, inv, names)
}

// CreateInventory creates a static inventory (inventory:edit; setting a
// default credential also needs credential:use).
func (s *Service) CreateInventory(ctx context.Context, project string, in InventoryInput) (InventoryView, error) {
	p, access, err := s.authorizeProject(ctx, project, auth.PermInventoryEdit)
	if err != nil {
		return InventoryView{}, err
	}
	if in.Kind == "" {
		in.Kind = store.InventoryStatic
	}
	// Plugins run code and call external APIs with stored credentials (INV-P7).
	if in.Kind == store.InventoryAnsiblePlugin && !access.Can(auth.PermPluginInventoryEdit) {
		return InventoryView{}, errForbidden
	}
	name := strings.TrimSpace(in.Name)
	if in.HostKeyPolicy == "" {
		in.HostKeyPolicy = store.HostKeyTOFU
	}
	if in.DefaultPort == 0 {
		in.DefaultPort = 22
	}
	var v validator
	validResourceName(&v, "name", name)
	validateInventorySettings(&v, in.Description, in.HostKeyPolicy, in.DefaultUsername, in.DefaultPort)
	credID, err := s.credentialRef(ctx, &v, p, "default_credential", in.DefaultCredential)
	if err != nil {
		return InventoryView{}, err
	}
	src, err := s.validateSource(ctx, &v, p, in.Kind, in.Source)
	if err != nil {
		return InventoryView{}, err
	}
	if err := v.err(); err != nil {
		return InventoryView{}, err
	}
	inv, err := s.store.CreateInventory(ctx, store.NewInventory{
		ProjectID: p.ID, Name: name, Kind: in.Kind, Description: strings.TrimSpace(in.Description),
		HostKeyPolicy: in.HostKeyPolicy, DefaultUsername: strings.TrimSpace(in.DefaultUsername),
		DefaultPort: in.DefaultPort, DefaultCredentialID: credID, Source: src,
	})
	if errors.Is(err, store.ErrConflict) {
		return InventoryView{}, conflict("inventory_exists", "inventory "+name+" already exists in project "+project)
	}
	if err != nil {
		return InventoryView{}, err
	}
	view := InventoryView{Inventory: inv, DefaultCredential: strings.TrimSpace(in.DefaultCredential)}
	if inv.Kind != store.InventoryStatic {
		view.Source, _ = parseSource(inv)
	}
	s.audit(ctx, "inventory.create", "inventory", view.Name, &p, map[string]any{"kind": view.Kind})
	return view, nil
}

// UpdateInventory changes an inventory's settings (inventory:edit).
func (s *Service) UpdateInventory(ctx context.Context, project, name string, in InventoryUpdate) (InventoryView, error) {
	p, access, err := s.authorizeProject(ctx, project, auth.PermInventoryEdit)
	if err != nil {
		return InventoryView{}, err
	}
	inv, err := s.inventoryByName(ctx, p.ID, name)
	if err != nil {
		return InventoryView{}, err
	}
	if inv.Kind == store.InventoryAnsiblePlugin && !access.Can(auth.PermPluginInventoryEdit) {
		return InventoryView{}, errForbidden
	}
	if err := s.writable(ctx, "inventory", inv.Name, inv.Origin); err != nil {
		return InventoryView{}, err
	}
	if in.Description != nil {
		inv.Description = strings.TrimSpace(*in.Description)
	}
	if in.HostKeyPolicy != nil {
		inv.HostKeyPolicy = *in.HostKeyPolicy
	}
	if in.DefaultUsername != nil {
		inv.DefaultUsername = strings.TrimSpace(*in.DefaultUsername)
	}
	if in.DefaultPort != nil {
		inv.DefaultPort = *in.DefaultPort
	}
	var v validator
	validateInventorySettings(&v, inv.Description, inv.HostKeyPolicy, inv.DefaultUsername, inv.DefaultPort)
	if in.DefaultCredential != nil {
		if inv.DefaultCredentialID, err = s.credentialRef(ctx, &v, p, "default_credential", *in.DefaultCredential); err != nil {
			return InventoryView{}, err
		}
	}
	if in.Source != nil {
		if inv.Kind == store.InventoryStatic {
			v.add("source", "static inventories have no source")
		} else {
			if inv.Kind == store.InventoryAnsiblePlugin && !access.Can(auth.PermPluginInventoryEdit) {
				return InventoryView{}, errForbidden
			}
			if inv.Source, err = s.validateSource(ctx, &v, p, inv.Kind, *in.Source); err != nil {
				return InventoryView{}, err
			}
		}
	}
	if err := v.err(); err != nil {
		return InventoryView{}, err
	}
	inv, err = s.store.UpdateInventory(ctx, inv)
	if err != nil {
		return InventoryView{}, err
	}
	names, err := s.credentialNames(ctx, p.ID)
	if err != nil {
		return InventoryView{}, err
	}
	s.audit(ctx, "inventory.update", "inventory", inv.Name, &p, nil)
	return s.inventoryView(ctx, inv, names)
}

// DeleteInventory deletes an inventory and its nodes (inventory:edit).
func (s *Service) DeleteInventory(ctx context.Context, project, name string) error {
	p, access, err := s.authorizeProject(ctx, project, auth.PermInventoryEdit)
	if err != nil {
		return err
	}
	inv, err := s.inventoryByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	if inv.Kind == store.InventoryAnsiblePlugin && !access.Can(auth.PermPluginInventoryEdit) {
		return errForbidden
	}
	if err := s.writable(ctx, "inventory", inv.Name, inv.Origin); err != nil {
		return err
	}
	if err := s.store.DeleteInventory(ctx, inv.ID); err != nil {
		return err
	}
	s.audit(ctx, "inventory.delete", "inventory", inv.Name, &p, nil)
	return nil
}

// DetachInventory makes an inventory defined in a repository local
// (GIT-11, inventory:edit).
func (s *Service) DetachInventory(ctx context.Context, project, name string) (InventoryView, error) {
	p, access, err := s.authorizeProject(ctx, project, auth.PermInventoryEdit)
	if err != nil {
		return InventoryView{}, err
	}
	inv, err := s.inventoryByName(ctx, p.ID, name)
	if err != nil {
		return InventoryView{}, err
	}
	if inv.Kind == store.InventoryAnsiblePlugin && !access.Can(auth.PermPluginInventoryEdit) {
		return InventoryView{}, errForbidden
	}
	if !inv.Origin.FromGit() {
		return InventoryView{}, conflict("not_from_git", "inventory "+name+" isn't defined in a repository")
	}
	inv.Origin = store.Origin{}
	if inv, err = s.store.UpdateInventory(ctx, inv); err != nil {
		return InventoryView{}, err
	}
	names, err := s.credentialNames(ctx, p.ID)
	if err != nil {
		return InventoryView{}, err
	}
	s.audit(ctx, "inventory.detach", "inventory", inv.Name, &p, nil)
	return s.inventoryView(ctx, inv, names)
}

// validateSource checks an Ansible inventory's source and encodes it.
func (s *Service) validateSource(ctx context.Context, v *validator, p store.Project, kind string, src inventory.Source) (json.RawMessage, error) {
	if !slices.Contains([]string{store.InventoryStatic, store.InventoryAnsibleFile, store.InventoryAnsiblePlugin}, kind) {
		v.add("kind", "must be static, ansible-file or ansible-plugin")
		return nil, nil
	}
	if kind == store.InventoryStatic {
		for _, pr := range src.Validate(kind, "source") {
			v.add(pr.Path, "%s", pr.Message)
		}
		return nil, nil
	}
	src.Normalize(kind)
	for _, pr := range src.Validate(kind, "source") {
		v.add(pr.Path, "%s", pr.Message)
	}
	if src.Repository != "" {
		r, err := s.store.GetRepositoryByName(ctx, p.ID, src.Repository)
		switch {
		case errors.Is(err, store.ErrNotFound):
			v.add("source.repository", "no repository named %s in project %s", src.Repository, p.Name)
		case err != nil:
			return nil, err
		case r.LastCommit != "" && s.mirrors != nil && jobs.RepoPath(src.Path):
			// Check against the synced commit (a later sync may add it).
			_ = s.ensureMirrorCommit(ctx, r, r.LastCommit)
			if ok, _, err := s.mirrors.Stat(r.ID, r.LastCommit, src.Path); err == nil && !ok {
				v.add("source.path", "no file or directory %s in repository %s (at %.10s)", src.Path, r.Name, r.LastCommit)
			}
		}
	}
	for _, name := range src.Credentials {
		s.checkCredentialType(ctx, v, p, "source.credentials", name, store.CredentialGeneric)
	}
	for _, name := range src.VaultCredentials {
		s.checkCredentialType(ctx, v, p, "source.vault_credentials", name, store.CredentialAnsibleVault)
	}
	return json.Marshal(src)
}

// nodesWritable refuses node changes in inventories defined in a repository
// and in Ansible inventories, whose nodes come from Ansible (INV-A2).
func (s *Service) nodesWritable(ctx context.Context, inv store.Inventory) error {
	if inv.Kind != store.InventoryStatic {
		return conflict("read_only", "the nodes of inventory "+inv.Name+" come from Ansible; change the inventory source instead")
	}
	return s.writable(ctx, "inventory", inv.Name, inv.Origin)
}

func validateInventorySettings(v *validator, description, policy, username string, port int) {
	v.check(utf8.RuneCountInString(description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	v.check(slices.Contains(HostKeyPolicies, policy), "host_key_policy", "must be one of %s", strings.Join(HostKeyPolicies, ", "))
	v.check(username == "" || sshUserRe.MatchString(username), "default_username", "is not a valid SSH username")
	v.check(port >= 1 && port <= 65535, "default_port", "must be between 1 and 65535")
}

func (s *Service) inventoryByName(ctx context.Context, projectID, name string) (store.Inventory, error) {
	inv, err := s.store.GetInventoryByName(ctx, projectID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Inventory{}, notFound("inventory " + name)
	}
	return inv, err
}

func (s *Service) inventoryView(ctx context.Context, inv store.Inventory, credNames map[string]string) (InventoryView, error) {
	n, err := s.store.CountNodes(ctx, inv.ID)
	if err != nil {
		return InventoryView{}, err
	}
	v := InventoryView{Inventory: inv, NodeCount: n, OriginRepository: s.originName(ctx, inv.Origin)}
	if inv.DefaultCredentialID != nil {
		v.DefaultCredential = credNames[*inv.DefaultCredentialID]
	}
	if inv.Kind != store.InventoryStatic {
		v.Source, _ = parseSource(inv)
	}
	return v, nil
}

func (s *Service) inventoryViewFrom(inv store.Inventory, count int64, credNames, repoNames map[string]string) InventoryView {
	v := InventoryView{Inventory: inv, NodeCount: count, OriginRepository: originNameFrom(inv.Origin, repoNames)}
	if inv.DefaultCredentialID != nil {
		v.DefaultCredential = credNames[*inv.DefaultCredentialID]
	}
	if inv.Kind != store.InventoryStatic {
		v.Source, _ = parseSource(inv)
	}
	return v
}

// credentialNames maps a project's credential IDs to names.
func (s *Service) credentialNames(ctx context.Context, projectID string) (map[string]string, error) {
	creds, err := s.store.ListCredentials(ctx, projectID)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(creds))
	for _, c := range creds {
		m[c.ID] = c.Name
	}
	return m, nil
}

// credentialRef resolves a credential name in the project to its ID. An
// empty name means no credential. Referencing one requires credential:use.
func (s *Service) credentialRef(ctx context.Context, v *validator, p store.Project, field, name string) (*string, error) {
	if strings.TrimSpace(name) == "" {
		return nil, nil
	}
	if _, _, err := s.authorizeProject(ctx, p.Name, auth.PermCredentialUse); err != nil {
		return nil, err
	}
	return s.resolveCredential(ctx, v, p, field, name)
}

// resolveCredential resolves a credential name like credentialRef, without
// checking the caller. Repository syncs use it: they often run without a
// user, and the repository was authorized when it was added (like a Git
// webhook's credential).
func (s *Service) resolveCredential(ctx context.Context, v *validator, p store.Project, field, name string) (*string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	c, err := s.store.GetCredentialByName(ctx, p.ID, name)
	if errors.Is(err, store.ErrNotFound) {
		v.add(field, "no credential named %s in project %s", name, p.Name)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c.ID, nil
}

// --- nodes

// ListNodes lists an inventory's nodes matching a node filter (D-044); an
// empty filter matches all.
func (s *Service) ListNodes(ctx context.Context, project, inventory, filterExpr string) ([]NodeView, error) {
	nodes, _, err := s.listNodes(ctx, project, inventory, filterExpr, store.Page{}, false)
	return nodes, err
}

// ListNodesPage returns one page of an inventory's filtered nodes ordered by
// name, with an opaque next cursor when more nodes exist (API-5).
func (s *Service) ListNodesPage(ctx context.Context, project, inventory, filterExpr string, page store.Page) ([]NodeView, string, error) {
	return s.listNodes(ctx, project, inventory, filterExpr, page, true)
}

func (s *Service) listNodes(ctx context.Context, project, inventory, filterExpr string, page store.Page, paginate bool) ([]NodeView, string, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, "", err
	}
	expr, err := filter.Parse(filterExpr)
	if err != nil {
		return nil, "", invalid("filter", "%s", err)
	}
	inv, err := s.inventoryByName(ctx, p.ID, inventory)
	if err != nil {
		return nil, "", err
	}
	nodes, err := s.store.ListNodes(ctx, inv.ID)
	if err != nil {
		return nil, "", err
	}
	creds, err := s.store.ListCredentials(ctx, p.ID)
	if err != nil {
		return nil, "", err
	}
	byID := make(map[string]store.Credential, len(creds))
	for _, c := range creds {
		byID[c.ID] = c
	}
	limit := store.NormalizeLimit(page.Limit)
	out := []NodeView{}
	next := ""
	for _, n := range nodes {
		if paginate && page.After != "" && n.Name <= page.After {
			continue
		}
		if !expr.Match(filter.Target{Name: n.Name, Hostname: n.Hostname, Tags: n.Tags, Attributes: n.Attributes}) {
			continue
		}
		if paginate && len(out) == limit {
			next = out[len(out)-1].Name
			break
		}
		out = append(out, nodeViewFrom(n, inv, byID))
	}
	return out, next, nil
}

// GetNode returns a node.
func (s *Service) GetNode(ctx context.Context, project, inventory, name string) (NodeView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return NodeView{}, err
	}
	inv, err := s.inventoryByName(ctx, p.ID, inventory)
	if err != nil {
		return NodeView{}, err
	}
	n, err := s.nodeByName(ctx, inv.ID, name)
	if err != nil {
		return NodeView{}, err
	}
	creds, err := s.store.ListCredentials(ctx, p.ID)
	if err != nil {
		return NodeView{}, err
	}
	return nodeView(n, inv, creds), nil
}

// CreateNode adds a node to a static inventory (inventory:edit).
func (s *Service) CreateNode(ctx context.Context, project, inventory string, in NodeInput) (NodeView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermInventoryEdit)
	if err != nil {
		return NodeView{}, err
	}
	inv, err := s.inventoryByName(ctx, p.ID, inventory)
	if err != nil {
		return NodeView{}, err
	}
	if err := s.nodesWritable(ctx, inv); err != nil {
		return NodeView{}, err
	}
	n := store.NewNode{
		InventoryID: inv.ID, Name: strings.TrimSpace(in.Name), Hostname: strings.TrimSpace(in.Hostname),
		Port: in.Port, Username: strings.TrimSpace(in.Username),
	}
	var v validator
	validNodeName(&v, "name", n.Name)
	validateNodeConnection(&v, n.Hostname, n.Port, n.Username)
	n.Tags = normalizeTags(&v, in.Tags)
	n.Attributes = normalizeAttributes(&v, in.Attributes)
	n.HostKey = normalizeHostKey(&v, in.HostKey)
	if n.CredentialID, err = s.credentialRef(ctx, &v, p, "credential", in.Credential); err != nil {
		return NodeView{}, err
	}
	if err := v.err(); err != nil {
		return NodeView{}, err
	}
	created, err := s.store.CreateNode(ctx, n)
	if errors.Is(err, store.ErrConflict) {
		return NodeView{}, conflict("node_exists", "node "+n.Name+" already exists in inventory "+inventory)
	}
	if err != nil {
		return NodeView{}, err
	}
	creds, err := s.store.ListCredentials(ctx, p.ID)
	if err != nil {
		return NodeView{}, err
	}
	s.audit(ctx, "node.create", "node", inv.Name+"/"+created.Name, &p, nil)
	return nodeView(created, inv, creds), nil
}

// UpdateNode changes a node (inventory:edit).
func (s *Service) UpdateNode(ctx context.Context, project, inventory, name string, in NodeUpdate) (NodeView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermInventoryEdit)
	if err != nil {
		return NodeView{}, err
	}
	inv, err := s.inventoryByName(ctx, p.ID, inventory)
	if err != nil {
		return NodeView{}, err
	}
	if err := s.nodesWritable(ctx, inv); err != nil {
		return NodeView{}, err
	}
	n, err := s.nodeByName(ctx, inv.ID, name)
	if err != nil {
		return NodeView{}, err
	}
	var v validator
	if in.Hostname != nil {
		n.Hostname = strings.TrimSpace(*in.Hostname)
	}
	if in.Port != nil {
		n.Port = in.Port
		if *in.Port == 0 {
			n.Port = nil
		}
	}
	if in.Username != nil {
		n.Username = strings.TrimSpace(*in.Username)
	}
	validateNodeConnection(&v, n.Hostname, n.Port, n.Username)
	if in.Tags != nil {
		n.Tags = normalizeTags(&v, *in.Tags)
	}
	if in.Attributes != nil {
		n.Attributes = normalizeAttributes(&v, *in.Attributes)
	}
	if in.HostKey != nil {
		n.HostKey = normalizeHostKey(&v, *in.HostKey)
	}
	if in.Credential != nil {
		if n.CredentialID, err = s.credentialRef(ctx, &v, p, "credential", *in.Credential); err != nil {
			return NodeView{}, err
		}
	}
	if err := v.err(); err != nil {
		return NodeView{}, err
	}
	if n, err = s.store.UpdateNode(ctx, n); err != nil {
		return NodeView{}, err
	}
	creds, err := s.store.ListCredentials(ctx, p.ID)
	if err != nil {
		return NodeView{}, err
	}
	s.audit(ctx, "node.update", "node", inv.Name+"/"+n.Name, &p, nil)
	return nodeView(n, inv, creds), nil
}

// DeleteNode removes a node (inventory:edit).
func (s *Service) DeleteNode(ctx context.Context, project, inventory, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermInventoryEdit)
	if err != nil {
		return err
	}
	inv, err := s.inventoryByName(ctx, p.ID, inventory)
	if err != nil {
		return err
	}
	if err := s.nodesWritable(ctx, inv); err != nil {
		return err
	}
	n, err := s.nodeByName(ctx, inv.ID, name)
	if err != nil {
		return err
	}
	if err := s.store.DeleteNode(ctx, n.ID); err != nil {
		return err
	}
	s.audit(ctx, "node.delete", "node", inventory+"/"+n.Name, &p, nil)
	return nil
}

func (s *Service) nodeByName(ctx context.Context, inventoryID, name string) (store.Node, error) {
	n, err := s.store.GetNodeByName(ctx, inventoryID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Node{}, notFound("node " + name)
	}
	return n, err
}

// nodeView resolves credential names and effective settings (D-067).
func nodeView(n store.Node, inv store.Inventory, creds []store.Credential) NodeView {
	byID := make(map[string]store.Credential, len(creds))
	for _, c := range creds {
		byID[c.ID] = c
	}
	return nodeViewFrom(n, inv, byID)
}

func nodeViewFrom(n store.Node, inv store.Inventory, byID map[string]store.Credential) NodeView {
	v := NodeView{Node: n}
	if n.CredentialID != nil {
		v.Credential = byID[*n.CredentialID].Name
	}
	var cred *store.Credential
	v.EffectiveUsername, v.EffectivePort, cred = inventory.Effective(n, inv, byID)
	if cred != nil {
		v.EffectiveCredential = cred.Name
	}
	return v
}

func validateNodeConnection(v *validator, hostname string, port *int, username string) {
	v.check(hostnameRe.MatchString(hostname), "hostname", "must be a host name or IP address")
	v.check(port == nil || (*port >= 1 && *port <= 65535), "port", "must be between 1 and 65535")
	v.check(username == "" || sshUserRe.MatchString(username), "username", "is not a valid SSH username")
}

// normalizeTags trims, de-duplicates and validates tags, keeping order.
func normalizeTags(v *validator, tags []string) []string {
	out := []string{}
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" || slices.Contains(out, t) {
			continue
		}
		v.check(tagRe.MatchString(t), "tags", "%q: tags are 1-64 letters, digits, '.', '_', ':', '/' or '-'", t)
		out = append(out, t)
	}
	v.check(len(out) <= maxTags, "tags", "at most %d tags", maxTags)
	return out
}

func normalizeAttributes(v *validator, attrs map[string]string) map[string]string {
	out := make(map[string]string, len(attrs))
	for k, val := range attrs {
		k = strings.TrimSpace(k)
		v.check(attributeKeyRe.MatchString(k), "attributes", "%q: keys are letters, digits, '_', '.' or '-', not starting with a digit", k)
		v.check(utf8.RuneCountInString(val) <= maxAttributeLength, "attributes."+k, "must be at most %d characters", maxAttributeLength)
		out[k] = val
	}
	v.check(len(out) <= maxAttributes, "attributes", "at most %d attributes", maxAttributes)
	return out
}

// normalizeHostKey validates an authorized_keys-format public key and drops
// its comment, keeping only "<type> <base64>".
func normalizeHostKey(v *validator, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		v.add("host_key", "must be a public key like \"ssh-ed25519 AAAA...\"")
		return key
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
}

// validNodeName checks a node name. Nodes keep identifier names: node
// filters and Ansible host names use them.
func validNodeName(v *validator, field, name string) {
	v.check(nodeNameRe.MatchString(name), field, "must be 1-128 letters, digits, '.', '_' or '-', starting and ending with a letter or digit")
	v.check(!reservedName(name), field, "%q is reserved", name)
}
