// Code shared verbatim by the sqlite and postgres packages (only the package
// clause and gen import differ); dialect specifics live in cols.go.
// TestSharedAdaptersInSync (store/opener) fails if the copies drift apart.

package postgres

import (
	"context"
	"database/sql"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
	gen "github.com/samkirsch10/command-control/internal/store/postgres/gen"
)

// --- jobs

func toJob(r gen.Job) (store.Job, error) {
	var c conv
	j := store.Job{
		ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, Description: r.Description, Spec: c.raw(r.Spec),
		Version: int(r.Version), CreatedAt: c.time(r.CreatedAt), UpdatedAt: c.time(r.UpdatedAt),
		Origin: store.Origin{RepositoryID: fromNullString(r.OriginRepositoryID), Path: r.OriginPath, Commit: r.OriginCommit},
	}
	return j, c.err
}

func (q queries) CreateJob(ctx context.Context, j store.NewJob) (store.Job, error) {
	now := store.Now()
	r, err := q.q.CreateJob(ctx, gen.CreateJobParams{
		ID: store.NewID(), ProjectID: j.ProjectID, Name: j.Name, Description: j.Description, Spec: rawCol(j.Spec),
		OriginRepositoryID: nullString(j.Origin.RepositoryID), OriginPath: j.Origin.Path, OriginCommit: j.Origin.Commit,
		CreatedAt: timeCol(now), UpdatedAt: timeCol(now),
	})
	if err != nil {
		return store.Job{}, mapErr(err, "create job "+j.Name)
	}
	return toJob(r)
}

func (q queries) GetJob(ctx context.Context, id string) (store.Job, error) {
	r, err := q.q.GetJob(ctx, id)
	if err != nil {
		return store.Job{}, mapErr(err, "job "+id)
	}
	return toJob(r)
}

func (q queries) GetJobByName(ctx context.Context, projectID, name string) (store.Job, error) {
	r, err := q.q.GetJobByName(ctx, gen.GetJobByNameParams{ProjectID: projectID, Name: name})
	if err != nil {
		return store.Job{}, mapErr(err, "job "+name)
	}
	return toJob(r)
}

func (q queries) ListJobs(ctx context.Context, projectID string) ([]store.Job, error) {
	rows, err := q.q.ListJobs(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list jobs")
	}
	out := make([]store.Job, 0, len(rows))
	for _, r := range rows {
		j, err := toJob(r)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, nil
}

func (q queries) UpdateJob(ctx context.Context, j store.Job) (store.Job, error) {
	r, err := q.q.UpdateJob(ctx, gen.UpdateJobParams{
		ID: j.ID, Name: j.Name, Description: j.Description, Spec: rawCol(j.Spec), UpdatedAt: timeCol(store.Now()),
		OriginRepositoryID: nullString(j.Origin.RepositoryID), OriginPath: j.Origin.Path, OriginCommit: j.Origin.Commit,
	})
	if err != nil {
		return store.Job{}, mapErr(err, "update job "+j.ID)
	}
	return toJob(r)
}

func (q queries) ListJobsByOrigin(ctx context.Context, repositoryID string) ([]store.Job, error) {
	rows, err := q.q.ListJobsByOrigin(ctx, nullString(&repositoryID))
	if err != nil {
		return nil, mapErr(err, "list jobs")
	}
	out := make([]store.Job, 0, len(rows))
	for _, r := range rows {
		j, err := toJob(r)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, nil
}

func (q queries) DeleteJob(ctx context.Context, id string) error {
	n, err := q.q.DeleteJob(ctx, id)
	return rowsOrNotFound(n, err, "delete job "+id)
}

// --- executions

func toExecution(r gen.Execution) (store.Execution, error) {
	var c conv
	e := store.Execution{
		ID: r.ID, ProjectID: r.ProjectID, JobID: fromNullString(r.JobID), Kind: r.Kind, JobName: r.JobName,
		JobVersion: int(r.JobVersion), Spec: c.raw(r.Spec), Options: decodeCol[map[string]string](&c, r.Options, "options"),
		SecretOptions: r.SecretOptions, Trigger: r.Trigger, TriggeredBy: fromNullString(r.TriggeredBy),
		TriggeredByName: r.TriggeredByName, Status: r.Status, Worker: r.Worker, CancelRequested: r.CancelRequested,
		Error: r.Error, RetryOf: fromNullString(r.RetryOf), AvoidWorker: r.AvoidWorker, QueuedAt: c.time(r.QueuedAt),
		Repositories:      decodeCol[map[string]store.PinnedRepository](&c, r.Repositories, "repositories"),
		Outputs:           decodeCol[map[string]string](&c, r.Outputs, "outputs"),
		ParentExecutionID: fromNullString(r.ParentExecutionID), ChainDepth: int(r.ChainDepth), TriggerID: r.TriggerID,
		ParentStep:   fromNullIntCol(r.ParentStep),
		DispatchedAt: c.nullTime(r.DispatchedAt), StartedAt: c.nullTime(r.StartedAt), FinishedAt: c.nullTime(r.FinishedAt),
	}
	return e, c.err
}

func toExecutions(rows []gen.Execution) ([]store.Execution, error) {
	out := make([]store.Execution, 0, len(rows))
	for _, r := range rows {
		e, err := toExecution(r)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (q queries) CreateExecution(ctx context.Context, e store.NewExecution) (store.Execution, error) {
	r, err := q.q.CreateExecution(ctx, gen.CreateExecutionParams{
		ID: e.ID, ProjectID: e.ProjectID, JobID: nullString(e.JobID), Kind: e.Kind, JobName: e.JobName,
		JobVersion: intCol(e.JobVersion), Spec: rawCol(e.Spec), Options: jsonCol(e.Options, "{}"),
		SecretOptions: e.SecretOptions, Trigger: e.Trigger, TriggeredBy: nullString(e.TriggeredBy),
		TriggeredByName: e.TriggeredByName, RetryOf: nullString(e.RetryOf), AvoidWorker: e.AvoidWorker, QueuedAt: timeCol(store.Now()),
		Repositories: jsonCol(e.Repositories, "{}"), ParentExecutionID: nullString(e.ParentExecutionID),
		ChainDepth: intCol(e.ChainDepth), TriggerID: e.TriggerID, ParentStep: nullIntCol(e.ParentStep),
	})
	if err != nil {
		return store.Execution{}, mapErr(err, "create execution")
	}
	return toExecution(r)
}

func (q queries) GetExecution(ctx context.Context, id string) (store.Execution, error) {
	r, err := q.q.GetExecution(ctx, id)
	if err != nil {
		return store.Execution{}, mapErr(err, "execution "+id)
	}
	return toExecution(r)
}

// maxCursor sorts after every ULID under any collation: ULIDs are
// uppercase Crockford base32 and at most "7ZZZ...". (A punctuation sentinel
// like "~" sorts before letters in Postgres' default collations.)
const maxCursor = "ZZZZZZZZZZZZZZZZZZZZZZZZZZZ"

func (q queries) ListExecutions(ctx context.Context, f store.ExecutionFilter) ([]store.Execution, error) {
	before := f.Before
	if before == "" {
		before = maxCursor
	}
	var status sql.NullString
	if f.Status != "" {
		status = sql.NullString{String: f.Status, Valid: true}
	}
	rows, err := q.q.ListExecutions(ctx, gen.ListExecutionsParams{
		ProjectID: f.ProjectID, JobID: nullString(f.JobID), Status: status, Before: before,
		MaxRows: intCol(store.NormalizeLimit(f.Limit)),
	})
	if err != nil {
		return nil, mapErr(err, "list executions")
	}
	return toExecutions(rows)
}

func (q queries) ListQueuedExecutions(ctx context.Context, limit int) ([]store.Execution, error) {
	rows, err := q.q.ListQueuedExecutions(ctx, intCol(store.NormalizeLimit(limit)))
	if err != nil {
		return nil, mapErr(err, "list queued executions")
	}
	return toExecutions(rows)
}

func (q queries) ListQueuedExecutionsAfter(ctx context.Context, afterID string, limit int) ([]store.Execution, error) {
	rows, err := q.q.ListQueuedExecutionsAfter(ctx, gen.ListQueuedExecutionsAfterParams{AfterID: afterID, MaxRows: intCol(store.NormalizeLimit(limit))})
	if err != nil {
		return nil, mapErr(err, "list queued executions")
	}
	return toExecutions(rows)
}

func (q queries) CountJobExecutions(ctx context.Context, jobID string) (store.JobExecutionCounts, error) {
	r, err := q.q.CountJobExecutions(ctx, sql.NullString{String: jobID, Valid: true})
	if err != nil {
		return store.JobExecutionCounts{}, mapErr(err, "count job executions")
	}
	return store.JobExecutionCounts{Active: int64(r.Active), Pending: int64(r.Pending)}, nil
}

func (q queries) CountProjectExecutions(ctx context.Context, projectID string) (int64, error) {
	n, err := q.q.CountProjectExecutions(ctx, projectID)
	return n, mapErr(err, "count project executions")
}

func (q queries) ListRunningExecutions(ctx context.Context, limit int) ([]store.Execution, error) {
	rows, err := q.q.ListRunningExecutions(ctx, intCol(store.NormalizeLimit(limit)))
	if err != nil {
		return nil, mapErr(err, "list running executions")
	}
	return toExecutions(rows)
}

func (q queries) CountActiveExecutionsByWorker(ctx context.Context) (map[string]int, error) {
	rows, err := q.q.CountActiveExecutionsByWorker(ctx)
	if err != nil {
		return nil, mapErr(err, "count active worker executions")
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Worker] = int(r.Cnt)
	}
	return out, nil
}

func (q queries) ListProjectExecutionIDs(ctx context.Context, projectID string) ([]string, error) {
	ids, err := q.q.ListProjectExecutionIDs(ctx, projectID)
	return ids, mapErr(err, "list project execution ids")
}

func transitioned(n int64, err error, what string) (bool, error) {
	if err != nil {
		return false, mapErr(err, what)
	}
	return n > 0, nil
}

func (q queries) MarkExecutionDispatched(ctx context.Context, id, worker string, at time.Time) (bool, error) {
	n, err := q.q.MarkExecutionDispatched(ctx, gen.MarkExecutionDispatchedParams{ID: id, Worker: worker, DispatchedAt: nullTimeCol(&at)})
	return transitioned(n, err, "dispatch execution "+id)
}

func (q queries) RequeueExecution(ctx context.Context, id, worker string) (bool, error) {
	n, err := q.q.RequeueExecution(ctx, gen.RequeueExecutionParams{ID: id, Worker: worker})
	return transitioned(n, err, "requeue execution "+id)
}

func (q queries) ListStaleDispatchedExecutions(ctx context.Context, before time.Time) ([]store.Execution, error) {
	rows, err := q.q.ListStaleDispatchedExecutions(ctx, nullTimeCol(&before))
	if err != nil {
		return nil, mapErr(err, "list stale dispatched executions")
	}
	return toExecutions(rows)
}

func (q queries) MarkExecutionRunning(ctx context.Context, id, worker string, at time.Time) (bool, error) {
	n, err := q.q.MarkExecutionRunning(ctx, gen.MarkExecutionRunningParams{ID: id, Worker: worker, StartedAt: nullTimeCol(&at)})
	return transitioned(n, err, "start execution "+id)
}

func (q queries) FinishExecution(ctx context.Context, id, status, errMsg string, at time.Time) (bool, error) {
	n, err := q.q.FinishExecution(ctx, gen.FinishExecutionParams{ID: id, Status: status, Error: errMsg, FinishedAt: nullTimeCol(&at)})
	return transitioned(n, err, "finish execution "+id)
}

func (q queries) RequestExecutionCancel(ctx context.Context, id string) (bool, error) {
	n, err := q.q.RequestExecutionCancel(ctx, id)
	return transitioned(n, err, "cancel execution "+id)
}

func (q queries) ListActiveExecutionsForWorker(ctx context.Context, worker string) ([]store.Execution, error) {
	rows, err := q.q.ListActiveExecutionsForWorker(ctx, worker)
	if err != nil {
		return nil, mapErr(err, "list worker executions")
	}
	return toExecutions(rows)
}

func (q queries) ListExpiredExecutions(ctx context.Context, cutoff time.Time, limit int) ([]string, error) {
	ids, err := q.q.ListExpiredExecutions(ctx, gen.ListExpiredExecutionsParams{Cutoff: nullTimeCol(&cutoff), MaxRows: intCol(limit)})
	return ids, mapErr(err, "list expired executions")
}

func (q queries) ListExcessExecutions(ctx context.Context, keep, limit int) ([]string, error) {
	ids, err := q.q.ListExcessExecutions(ctx, gen.ListExcessExecutionsParams{KeepRows: intCol(keep), MaxRows: intCol(store.NormalizeLimit(limit))})
	return ids, mapErr(err, "list excess executions")
}

func (q queries) DeleteFinishedExecution(ctx context.Context, id string) (bool, error) {
	n, err := q.q.DeleteFinishedExecution(ctx, id)
	return n > 0, mapErr(err, "delete execution "+id)
}

func (q queries) SetExecutionOutputs(ctx context.Context, id string, outputs map[string]string) error {
	n, err := q.q.SetExecutionOutputs(ctx, gen.SetExecutionOutputsParams{ID: id, Outputs: jsonCol(outputs, "{}")})
	return rowsOrNotFound(n, err, "execution "+id)
}

func (q queries) ListChildExecutions(ctx context.Context, parentID string) ([]store.Execution, error) {
	rows, err := q.q.ListChildExecutions(ctx, nullString(&parentID))
	if err != nil {
		return nil, mapErr(err, "list child executions")
	}
	return toExecutions(rows)
}

func (q queries) DeleteExecutionNodes(ctx context.Context, executionID string) error {
	return mapErr(q.q.DeleteExecutionNodes(ctx, executionID), "delete execution nodes")
}

func (q queries) CreateExecutionNode(ctx context.Context, n store.ExecutionNode) error {
	err := q.q.CreateExecutionNode(ctx, gen.CreateExecutionNodeParams{
		ExecutionID: n.ExecutionID, Name: n.Name, Position: intCol(n.Position), Hostname: n.Hostname, Status: n.Status,
	})
	return mapErr(err, "create execution node "+n.Name)
}

func (q queries) UpdateExecutionNode(ctx context.Context, n store.ExecutionNode) error {
	rows, err := q.q.UpdateExecutionNode(ctx, gen.UpdateExecutionNodeParams{
		ExecutionID: n.ExecutionID, Name: n.Name, Status: n.Status, Error: n.Error,
		StartedAt: nullTimeCol(n.StartedAt), FinishedAt: nullTimeCol(n.FinishedAt),
	})
	return rowsOrNotFound(rows, err, "update execution node "+n.Name)
}

func (q queries) ListExecutionNodes(ctx context.Context, executionID string) ([]store.ExecutionNode, error) {
	rows, err := q.q.ListExecutionNodes(ctx, executionID)
	if err != nil {
		return nil, mapErr(err, "list execution nodes")
	}
	var c conv
	out := make([]store.ExecutionNode, 0, len(rows))
	for _, r := range rows {
		out = append(out, store.ExecutionNode{
			ExecutionID: r.ExecutionID, Name: r.Name, Position: int(r.Position), Hostname: r.Hostname, Status: r.Status,
			Error: r.Error, StartedAt: c.nullTime(r.StartedAt), FinishedAt: c.nullTime(r.FinishedAt),
		})
	}
	return out, c.err
}

func (q queries) UpsertStepResult(ctx context.Context, r store.StepResult) error {
	err := q.q.UpsertStepResult(ctx, gen.UpsertStepResultParams{
		ExecutionID: r.ExecutionID, StepIndex: intCol(r.StepIndex), StepID: r.StepID, NodeName: r.NodeName,
		Status: r.Status, ExitCode: nullIntCol(r.ExitCode), Attempts: intCol(r.Attempts),
		Outputs: jsonCol(r.Outputs, "{}"), Error: r.Error, StartedAt: nullTimeCol(r.StartedAt), FinishedAt: nullTimeCol(r.FinishedAt),
	})
	return mapErr(err, "save step result")
}

func (q queries) ListStepResults(ctx context.Context, executionID string) ([]store.StepResult, error) {
	rows, err := q.q.ListStepResults(ctx, executionID)
	if err != nil {
		return nil, mapErr(err, "list step results")
	}
	var c conv
	out := make([]store.StepResult, 0, len(rows))
	for _, r := range rows {
		out = append(out, store.StepResult{
			ExecutionID: r.ExecutionID, StepIndex: int(r.StepIndex), StepID: r.StepID, NodeName: r.NodeName,
			Status: r.Status, ExitCode: fromNullIntCol(r.ExitCode), Attempts: int(r.Attempts),
			Outputs: decodeCol[map[string]string](&c, r.Outputs, "outputs"), Error: r.Error,
			StartedAt: c.nullTime(r.StartedAt), FinishedAt: c.nullTime(r.FinishedAt),
		})
	}
	return out, c.err
}

// --- host keys

func toHostKey(r gen.KnownHostKey) (store.HostKey, error) {
	var c conv
	k := store.HostKey{
		ID: r.ID, ProjectID: r.ProjectID, Host: r.Host, Port: int(r.Port), PublicKey: r.PublicKey,
		Fingerprint: r.Fingerprint, CreatedAt: c.time(r.CreatedAt),
	}
	return k, c.err
}

func (q queries) GetHostKey(ctx context.Context, projectID, host string, port int) (store.HostKey, error) {
	r, err := q.q.GetHostKey(ctx, gen.GetHostKeyParams{ProjectID: projectID, Host: host, Port: intCol(port)})
	if err != nil {
		return store.HostKey{}, mapErr(err, "host key "+host)
	}
	return toHostKey(r)
}

func (q queries) CreateHostKey(ctx context.Context, k store.NewHostKey) (store.HostKey, error) {
	r, err := q.q.CreateHostKey(ctx, gen.CreateHostKeyParams{
		ID: store.NewID(), ProjectID: k.ProjectID, Host: k.Host, Port: intCol(k.Port), PublicKey: k.PublicKey,
		Fingerprint: k.Fingerprint, CreatedAt: timeCol(store.Now()),
	})
	if err != nil {
		return store.HostKey{}, mapErr(err, "create host key "+k.Host)
	}
	return toHostKey(r)
}

func (q queries) ListHostKeys(ctx context.Context, projectID string) ([]store.HostKey, error) {
	rows, err := q.q.ListHostKeys(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list host keys")
	}
	out := make([]store.HostKey, 0, len(rows))
	for _, r := range rows {
		k, err := toHostKey(r)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, nil
}

func (q queries) DeleteHostKey(ctx context.Context, projectID, id string) error {
	n, err := q.q.DeleteHostKey(ctx, gen.DeleteHostKeyParams{ID: id, ProjectID: projectID})
	return rowsOrNotFound(n, err, "delete host key "+id)
}

func (q queries) GetStepChild(ctx context.Context, parentID string, step int) (store.Execution, error) {
	r, err := q.q.GetStepChild(ctx, gen.GetStepChildParams{ParentExecutionID: nullString(&parentID), ParentStep: nullIntCol(&step)})
	if err != nil {
		return store.Execution{}, mapErr(err, "step child")
	}
	return toExecution(r)
}

func (q queries) ListActiveStepChildren(ctx context.Context, parentID string) ([]store.Execution, error) {
	rows, err := q.q.ListActiveStepChildren(ctx, nullString(&parentID))
	if err != nil {
		return nil, mapErr(err, "step children")
	}
	out := make([]store.Execution, 0, len(rows))
	for _, r := range rows {
		e, err := toExecution(r)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (q queries) SetExecutionRepositories(ctx context.Context, id string, repos map[string]store.PinnedRepository) error {
	rows, err := q.q.SetExecutionRepositories(ctx, gen.SetExecutionRepositoriesParams{ID: id, Repositories: jsonCol(repos, "{}")})
	return rowsOrNotFound(rows, err, "set the repositories of execution "+id)
}

func (q queries) ListExecutionSecretOptions(ctx context.Context) ([]store.ExecutionSecret, error) {
	rows, err := q.q.ListExecutionSecretOptions(ctx)
	if err != nil {
		return nil, mapErr(err, "list execution secret options")
	}
	out := make([]store.ExecutionSecret, len(rows))
	for i, r := range rows {
		out[i] = store.ExecutionSecret{ID: r.ID, SecretOptions: r.SecretOptions}
	}
	return out, nil
}

func (q queries) SetExecutionSecretOptions(ctx context.Context, id, secretOptions string) error {
	n, err := q.q.SetExecutionSecretOptions(ctx, gen.SetExecutionSecretOptionsParams{ID: id, SecretOptions: secretOptions})
	return rowsOrNotFound(n, err, "execution "+id)
}
