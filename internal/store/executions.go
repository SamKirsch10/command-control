package store

import (
	"context"
	"encoding/json"
	"time"
)

// Execution statuses (sdd/execution.md).
const (
	ExecQueued     = "queued"
	ExecDispatched = "dispatched"
	ExecRunning    = "running"
	ExecSucceeded  = "succeeded"
	ExecFailed     = "failed"
	ExecCanceled   = "canceled"
	ExecTimedOut   = "timed_out"
	ExecLost       = "lost"
)

// ExecutionFinished reports whether status is terminal.
func ExecutionFinished(status string) bool {
	switch status {
	case ExecQueued, ExecDispatched, ExecRunning:
		return false
	}
	return true
}

// Execution kinds.
const (
	KindJob   = "job"
	KindAdhoc = "adhoc"
	// KindSystem is internal work such as inventory syncs (D-024).
	KindSystem = "system"
)

// Node and step result statuses.
const (
	ResultPending   = "pending"
	ResultRunning   = "running"
	ResultSucceeded = "succeeded"
	ResultFailed    = "failed"
	ResultSkipped   = "skipped"
	ResultCanceled  = "canceled"
	ResultTimedOut  = "timed_out"
)

// Job is a job definition. Spec is the normalized JSON spec (internal/jobs).
type Job struct {
	ID          string
	ProjectID   string
	Name        string
	Description string
	Spec        json.RawMessage
	Version     int
	Origin      Origin
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// NewJob holds the fields for creating a job.
type NewJob struct {
	ProjectID   string
	Name        string
	Description string
	Spec        json.RawMessage
	Origin      Origin
}

// Origin says where a resource defined in a repository comes from. Such
// resources are read-only (D-018).
type Origin struct {
	RepositoryID *string
	Path         string
	Commit       string
}

// FromGit reports whether the resource is defined in a repository.
func (o Origin) FromGit() bool { return o.RepositoryID != nil }

// PinnedRepository is a repository commit an execution runs with (GIT-3).
type PinnedRepository struct {
	ID     string `json:"id"`
	Commit string `json:"commit"`
}

// Execution is one run of a job or ad-hoc command.
type Execution struct {
	ID         string
	ProjectID  string
	JobID      *string
	Kind       string
	JobName    string
	JobVersion int
	// Spec is the snapshot that ran.
	Spec json.RawMessage
	// Options are the resolved options with secret values redacted.
	Options map[string]string
	// SecretOptions holds sealed secret option values until the execution finishes.
	SecretOptions   string
	Trigger         string
	TriggeredBy     *string
	TriggeredByName string
	Status          string
	Worker          string
	CancelRequested bool
	Error           string
	RetryOf         *string
	// AvoidWorker is a worker to prefer not to run on (a lost run's retry).
	AvoidWorker string
	// Repositories are pinned commits by repository name.
	Repositories map[string]PinnedRepository
	// Outputs are the declared job outputs, set when it finished (D-026).
	Outputs map[string]string
	// ParentExecutionID and ChainDepth link a chained execution to the one
	// that triggered it; TriggerID is the schedule, webhook or chain rule.
	ParentExecutionID *string
	ChainDepth        int
	TriggerID         string
	// ParentStep is the step of ParentExecutionID that started this one:
	// a job or refresh step (D-111); nil for chains.
	ParentStep   *int
	QueuedAt     time.Time
	DispatchedAt *time.Time
	StartedAt    *time.Time
	FinishedAt   *time.Time
}

// NewExecution holds the fields for queuing an execution. The caller picks
// the ID because sealed SecretOptions are bound to it.
type NewExecution struct {
	ID              string
	ProjectID       string
	JobID           *string
	Kind            string
	JobName         string
	JobVersion      int
	Spec            json.RawMessage
	Options         map[string]string
	SecretOptions   string
	Trigger         string
	TriggeredBy     *string
	TriggeredByName string
	RetryOf         *string
	AvoidWorker     string
	Repositories    map[string]PinnedRepository
	// ParentExecutionID, ChainDepth and TriggerID: see Execution.
	ParentExecutionID *string
	ChainDepth        int
	TriggerID         string
	// ParentStep: see Execution.
	ParentStep *int
}

// ExecutionFilter selects executions, newest first.
type ExecutionFilter struct {
	ProjectID string
	JobID     *string
	Status    string
	// Before is a cursor: only executions with a smaller ID.
	Before string
	Limit  int
}

// JobExecutionCounts counts a job's unfinished executions.
type JobExecutionCounts struct {
	Active  int64 // dispatched or running
	Pending int64 // queued, dispatched or running
}

// ExecutionNode is one target node of an execution.
type ExecutionNode struct {
	ExecutionID string
	Name        string
	Position    int
	Hostname    string
	Status      string
	Error       string
	StartedAt   *time.Time
	FinishedAt  *time.Time
}

// ExecutionSecret is an execution's sealed secret options.
type ExecutionSecret struct {
	ID            string
	SecretOptions string
}

// StepResult is one step's result on one node.
type StepResult struct {
	ExecutionID string
	StepIndex   int
	StepID      string
	NodeName    string
	Status      string
	ExitCode    *int
	Attempts    int
	Outputs     map[string]string
	Error       string
	StartedAt   *time.Time
	FinishedAt  *time.Time
}

// HostKey is an SSH host key trusted in a project (D-020).
type HostKey struct {
	ID          string
	ProjectID   string
	Host        string
	Port        int
	PublicKey   string
	Fingerprint string
	CreatedAt   time.Time
}

// NewHostKey holds the fields for recording a host key.
type NewHostKey struct {
	ProjectID   string
	Host        string
	Port        int
	PublicKey   string
	Fingerprint string
}

// JobQueries manages job definitions.
type JobQueries interface {
	CreateJob(ctx context.Context, j NewJob) (Job, error)
	GetJob(ctx context.Context, id string) (Job, error)
	GetJobByName(ctx context.Context, projectID, name string) (Job, error)
	ListJobs(ctx context.Context, projectID string) ([]Job, error)
	ListJobsByOrigin(ctx context.Context, repositoryID string) ([]Job, error)
	// UpdateJob saves Description, Spec and Origin and increments Version.
	UpdateJob(ctx context.Context, j Job) (Job, error)
	DeleteJob(ctx context.Context, id string) error
}

// ExecutionQueries manages executions and their results. Status changes are
// conditional on the current status; the bool results report whether the
// transition happened.
type ExecutionQueries interface {
	// GetStepChild returns the execution a parent's step started, or
	// ErrNotFound.
	GetStepChild(ctx context.Context, parentID string, step int) (Execution, error)
	// ListActiveStepChildren lists the queued or running executions a
	// parent's steps started.
	ListActiveStepChildren(ctx context.Context, parentID string) ([]Execution, error)
	SetExecutionRepositories(ctx context.Context, id string, repos map[string]PinnedRepository) error
	ListExecutionSecretOptions(ctx context.Context) ([]ExecutionSecret, error)
	SetExecutionSecretOptions(ctx context.Context, id, secretOptions string) error
	CreateExecution(ctx context.Context, e NewExecution) (Execution, error)
	GetExecution(ctx context.Context, id string) (Execution, error)
	ListExecutions(ctx context.Context, f ExecutionFilter) ([]Execution, error)
	ListQueuedExecutions(ctx context.Context, limit int) ([]Execution, error)
	ListQueuedExecutionsAfter(ctx context.Context, afterID string, limit int) ([]Execution, error)
	CountJobExecutions(ctx context.Context, jobID string) (JobExecutionCounts, error)
	// CountProjectExecutions counts non-system executions that are dispatched or running.
	CountProjectExecutions(ctx context.Context, projectID string) (int64, error)
	ListRunningExecutions(ctx context.Context, limit int) ([]Execution, error)
	CountActiveExecutionsByWorker(ctx context.Context) (map[string]int, error)
	ListProjectExecutionIDs(ctx context.Context, projectID string) ([]string, error)
	MarkExecutionDispatched(ctx context.Context, id, worker string, at time.Time) (bool, error)
	// RequeueExecution puts a dispatched execution back in the queue (its
	// lease expired or the worker turned it down).
	RequeueExecution(ctx context.Context, id, worker string) (bool, error)
	// ListStaleDispatchedExecutions lists executions dispatched before
	// before that their worker never started.
	ListStaleDispatchedExecutions(ctx context.Context, before time.Time) ([]Execution, error)
	// MarkExecutionRunning succeeds only for the worker it was dispatched to.
	MarkExecutionRunning(ctx context.Context, id, worker string, at time.Time) (bool, error)
	// FinishExecution sets a terminal status and discards sealed secret options.
	FinishExecution(ctx context.Context, id, status, errMsg string, at time.Time) (bool, error)
	RequestExecutionCancel(ctx context.Context, id string) (bool, error)
	ListActiveExecutionsForWorker(ctx context.Context, worker string) ([]Execution, error)

	// ListExpiredExecutions lists finished executions that finished before
	// cutoff (retention, STO-L4).
	ListExpiredExecutions(ctx context.Context, cutoff time.Time, limit int) ([]string, error)
	// ListExcessExecutions lists finished job executions (and inventory
	// syncs) beyond the newest keep of their job; running ones count
	// toward the newest but aren't listed.
	ListExcessExecutions(ctx context.Context, keep, limit int) ([]string, error)
	// DeleteFinishedExecution deletes a finished execution and its results;
	// false if it isn't finished (or is gone).
	DeleteFinishedExecution(ctx context.Context, id string) (bool, error)
	// SetExecutionOutputs stores an execution's job outputs.
	SetExecutionOutputs(ctx context.Context, id string, outputs map[string]string) error
	// ListChildExecutions lists executions a chain started from parentID.
	ListChildExecutions(ctx context.Context, parentID string) ([]Execution, error)
	// DeleteExecutionNodes removes resolved targets, before re-dispatching.
	DeleteExecutionNodes(ctx context.Context, executionID string) error
	CreateExecutionNode(ctx context.Context, n ExecutionNode) error
	// UpdateExecutionNode saves Status, Error, StartedAt (if not yet set) and FinishedAt.
	UpdateExecutionNode(ctx context.Context, n ExecutionNode) error
	ListExecutionNodes(ctx context.Context, executionID string) ([]ExecutionNode, error)
	// UpsertStepResult inserts or replaces a result, keeping the first StartedAt.
	UpsertStepResult(ctx context.Context, r StepResult) error
	ListStepResults(ctx context.Context, executionID string) ([]StepResult, error)
}

// HostKeyQueries manages known SSH host keys.
type HostKeyQueries interface {
	GetHostKey(ctx context.Context, projectID, host string, port int) (HostKey, error)
	// CreateHostKey fails with ErrConflict if the host already has a key.
	CreateHostKey(ctx context.Context, k NewHostKey) (HostKey, error)
	ListHostKeys(ctx context.Context, projectID string) ([]HostKey, error)
	DeleteHostKey(ctx context.Context, projectID, id string) error
}
