// Package workerapi is the contract between the server and workers
// (sdd/execution.md). The embedded worker uses it in-process; remote
// workers will use it over gRPC with mTLS (milestone 6).
package workerapi

import (
	"context"
	"io"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
)

// MaxMessageSize bounds one gRPC message (e.g., large execution plans or
// inventory results) sent between the server gateway and remote workers.
const MaxMessageSize = 64 << 20

// Plan is everything a worker needs to run an execution. It contains
// decrypted secrets: it must only travel in memory or over mTLS, and is
// never written to disk.
type Plan struct {
	ExecutionID string
	Project     string
	Kind        string
	JobName     string
	Trigger     string
	TriggeredBy string
	Spec        jobs.Spec
	// Options are the resolved option values, including secret ones.
	Options map[string]string
	Nodes   []Node
	// Credentials are credentials steps reference by name (Ansible vault
	// and registry credentials), decrypted.
	Credentials map[string]*Credential
	// Repositories are the repository commits the execution uses, by
	// name; "" is the repository a job is defined in (GIT-3).
	Repositories map[string]Repository
	// Masks are secret values to replace with **** in output (SEC-H1).
	Masks []string
}

// Node is a resolved target with effective connection settings.
type Node struct {
	Name     string
	Hostname string
	Port     int
	// OwnPort is set when the port is the node's own rather than the
	// inventory's default, which Ansible steps don't use (D-114).
	OwnPort    bool `json:",omitempty"`
	Username   string
	Tags       []string
	Attributes map[string]string
	Credential *Credential
	// HostKeyPolicy is tofu, strict or insecure (D-020).
	HostKeyPolicy string
	// HostKeys are trusted public keys (authorized_keys format): pre-loaded
	// on the node or learned on first use.
	HostKeys []string
}

// Credential is a decrypted credential.
type Credential struct {
	Name    string
	Type    string
	Fields  map[string]string
	Secrets map[string]string
}

// Repository is a repository commit pinned for an execution.
type Repository struct {
	ID     string `json:"id"`
	Commit string `json:"commit"`
}

// Assignment is a claimed execution. Cancel is closed when a user cancels it.
type Assignment struct {
	Plan   Plan
	Cancel <-chan struct{}
	// Snapshots fetches the execution's repository content.
	Snapshots Snapshots
	// Actions carries out job, sync and refresh steps (D-111).
	Actions Actions
}

// ActionRequest asks the server to carry out an execution's job, sync or
// refresh step. The server takes what to do from the execution's stored
// spec; the worker supplies only the job step's expanded options.
type ActionRequest struct {
	ExecutionID string
	StepIndex   int
	// Options are a job step's option values, templates expanded.
	Options map[string]string
}

// ActionResult is where a step's action stands. Asking again for the same
// execution and step returns the same action (a job step doesn't start a
// second run), so a worker can ask until Done.
type ActionResult struct {
	Done bool
	// Status is the step's result once Done: succeeded or failed.
	Status string
	// Message explains a failure, or says what happened.
	Message string
	// ChildExecutionID is the run a job or refresh step started.
	ChildExecutionID string
	// Outputs are a job step's job outputs, or a sync step's commit.
	Outputs map[string]string
	// Repositories replace the execution's pins after a sync step, by name.
	Repositories map[string]Repository
}

// ActionWait is how long the server holds a StepAction call before
// answering "not done yet".
const ActionWait = 20 * time.Second

// Actions carries out action steps on the server.
type Actions interface {
	StepAction(ctx context.Context, req ActionRequest) (ActionResult, error)
}

// Snapshots fetches a gzipped tar of a repository commit for an execution
// that pinned it.
type Snapshots interface {
	Snapshot(ctx context.Context, executionID, repositoryID, commit string) (io.ReadCloser, error)
}

// StepResult reports one step on one node.
type StepResult struct {
	StepIndex  int
	StepID     string
	Node       string
	Status     string
	ExitCode   *int
	Attempts   int
	Outputs    map[string]string
	Error      string
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// Reporter receives an execution's progress. Its methods may be called
// concurrently.
type Reporter interface {
	Started(ctx context.Context) error
	NodeStatus(ctx context.Context, node, status, errMsg string) error
	StepResult(ctx context.Context, r StepResult) error
	Output(ctx context.Context, chunks []logstore.Chunk) error
	// HostKeyLearned records a key accepted on first use.
	HostKeyLearned(ctx context.Context, host string, port int, publicKey string) error
	// InventoryResult delivers an inventory sync's ansible-inventory --list
	// output (system executions only).
	InventoryResult(ctx context.Context, data []byte) error
	Finished(ctx context.Context, status, errMsg string) error
}

// Gateway connects a worker to the server.
type Gateway interface {
	// Next blocks until the worker is assigned an execution or ctx ends.
	Next(ctx context.Context) (Assignment, Reporter, error)
}
