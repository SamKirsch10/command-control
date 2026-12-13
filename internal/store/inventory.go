package store

import (
	"context"
	"encoding/json"
	"time"
)

// Credential types (D-049).
const (
	CredentialSSHKey       = "ssh-key"
	CredentialSSHPassword  = "ssh-password"
	CredentialAnsibleVault = "ansible-vault"
	CredentialGit          = "git"
	CredentialRegistry     = "registry"
	CredentialGeneric      = "generic"
)

// Host key policies (D-020).
const (
	HostKeyTOFU     = "tofu"
	HostKeyStrict   = "strict"
	HostKeyInsecure = "insecure"
)

// Inventory kinds: nodes managed here, or read by Ansible from a file in a
// repository or from an inventory plugin (sdd/inventory.md).
const (
	InventoryStatic        = "static"
	InventoryAnsibleFile   = "ansible-file"
	InventoryAnsiblePlugin = "ansible-plugin"
)

// Inventory sync statuses.
const (
	InventorySyncQueued    = "queued"
	InventorySyncSucceeded = "succeeded"
	InventorySyncFailed    = "failed"
)

// Credential is a typed secret. SecretData is sealed by internal/secrets
// with associated data bound to ID; the store never sees plaintext.
type Credential struct {
	ID          string
	ProjectID   string
	Name        string
	Type        string
	Description string
	// Fields are the non-secret fields, such as username or registry host.
	Fields map[string]string
	// SecretKeys lists which secret fields are set, for display.
	SecretKeys []string
	SecretData string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// NewCredential holds the fields for creating a credential. The caller picks
// the ID because the sealed SecretData is bound to it.
type NewCredential struct {
	ID          string
	ProjectID   string
	Name        string
	Type        string
	Description string
	Fields      map[string]string
	SecretKeys  []string
	SecretData  string
}

// CredentialSecret is a credential's sealed data, for master key rewrapping.
type CredentialSecret struct {
	ID         string
	SecretData string
}

// Inventory is a named collection of nodes in a project.
type Inventory struct {
	ID                  string
	ProjectID           string
	Name                string
	Kind                string
	Description         string
	HostKeyPolicy       string
	DefaultUsername     string
	DefaultPort         int
	DefaultCredentialID *string
	Origin              Origin
	// Source configures an Ansible inventory (internal/inventory.Source).
	Source json.RawMessage
	// The last inventory sync of an Ansible inventory.
	SyncStatus      string
	SyncError       string
	SyncedAt        *time.Time
	SyncedCommit    string
	SyncExecutionID string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// NewInventory holds the fields for creating an inventory.
type NewInventory struct {
	ProjectID           string
	Name                string
	Kind                string
	Description         string
	HostKeyPolicy       string
	DefaultUsername     string
	DefaultPort         int
	DefaultCredentialID *string
	Origin              Origin
	Source              json.RawMessage
}

// InventorySync records an inventory sync's outcome.
type InventorySync struct {
	Status      string
	Error       string
	At          time.Time
	Commit      string
	ExecutionID string
}

// Node is a target host. A nil Port or empty Username falls back to the
// inventory defaults, and a nil CredentialID to the inventory's credential.
type Node struct {
	ID           string
	InventoryID  string
	Name         string
	Hostname     string
	Port         *int
	Username     string
	Tags         []string
	Attributes   map[string]string
	CredentialID *string
	// HostKey is a pre-loaded SSH host key (authorized_keys format), used by
	// the strict host key policy.
	HostKey   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// NewNode holds the fields for creating a node.
type NewNode struct {
	InventoryID  string
	Name         string
	Hostname     string
	Port         *int
	Username     string
	Tags         []string
	Attributes   map[string]string
	CredentialID *string
	HostKey      string
}

// CredentialQueries manages credentials.
type CredentialQueries interface {
	CreateCredential(ctx context.Context, c NewCredential) (Credential, error)
	GetCredential(ctx context.Context, id string) (Credential, error)
	GetCredentialByName(ctx context.Context, projectID, name string) (Credential, error)
	ListCredentials(ctx context.Context, projectID string) ([]Credential, error)
	// UpdateCredential saves Description, Fields, SecretKeys and SecretData.
	UpdateCredential(ctx context.Context, c Credential) (Credential, error)
	// DeleteCredential fails with ErrConflict while inventories or nodes use it.
	DeleteCredential(ctx context.Context, id string) error
	// CountCredentialReferences counts inventories and nodes using the credential.
	CountCredentialReferences(ctx context.Context, id string) (int64, error)
	ListAllCredentialSecrets(ctx context.Context) ([]CredentialSecret, error)
	SetCredentialSecretData(ctx context.Context, id, secretData string) error
}

// InventoryQueries manages inventories.
type InventoryQueries interface {
	CreateInventory(ctx context.Context, i NewInventory) (Inventory, error)
	GetInventory(ctx context.Context, id string) (Inventory, error)
	GetInventoryByName(ctx context.Context, projectID, name string) (Inventory, error)
	ListInventories(ctx context.Context, projectID string) ([]Inventory, error)
	// UpdateInventory saves the settings, Origin and Source (not ID,
	// ProjectID, Name, Kind or the sync state).
	UpdateInventory(ctx context.Context, i Inventory) (Inventory, error)
	DeleteInventory(ctx context.Context, id string) error
	// ListAllInventories lists every project's inventories of a kind.
	ListAllInventories(ctx context.Context, kind string) ([]Inventory, error)
	ListInventoriesByOrigin(ctx context.Context, repositoryID string) ([]Inventory, error)
	// UpdateInventorySync records a sync; Commit and ExecutionID are kept
	// when empty.
	UpdateInventorySync(ctx context.Context, id string, s InventorySync) error
	// DeleteInventoryNodes removes all of an inventory's nodes (before an
	// Ansible inventory's sync replaces them).
	DeleteInventoryNodes(ctx context.Context, inventoryID string) error
}

// NodeQueries manages nodes.
type NodeQueries interface {
	CreateNode(ctx context.Context, n NewNode) (Node, error)
	GetNodeByName(ctx context.Context, inventoryID, name string) (Node, error)
	ListNodes(ctx context.Context, inventoryID string) ([]Node, error)
	// UpdateNode saves everything except ID, InventoryID and Name.
	UpdateNode(ctx context.Context, n Node) (Node, error)
	DeleteNode(ctx context.Context, id string) error
	CountNodes(ctx context.Context, inventoryID string) (int64, error)
	CountNodesByProject(ctx context.Context, projectID string) (map[string]int, error)
}

// EncodeJSON marshals v, mapping nil maps and slices to {} and [] so JSON
// columns never hold null. Backends use it for JSON columns.
func EncodeJSON[T any](v T, empty string) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return empty
	}
	return string(b)
}

// DecodeJSON unmarshals a JSON column into a T.
func DecodeJSON[T any](s string) (T, error) {
	var v T
	err := json.Unmarshal([]byte(s), &v)
	return v, err
}
