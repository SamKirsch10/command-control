package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/obs"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

// The OpenAPI job spec mirrors jobs.Spec's JSON, so converting is a round trip.

func toAPISpec(sp jobs.Spec) (apigen.JobSpec, error) {
	var out apigen.JobSpec
	b, err := json.Marshal(sp)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	return out, err
}

func fromAPISpec(sp apigen.JobSpec) (jobs.Spec, error) {
	b, err := json.Marshal(sp)
	if err != nil {
		return jobs.Spec{}, err
	}
	out, err := jobs.DecodeJSON(b)
	if err != nil {
		return jobs.Spec{}, &service.Error{Kind: service.KindValidation, Code: "validation_failed", Message: "invalid job spec: " + err.Error()}
	}
	return out, nil
}

func toJob(v service.JobView) (apigen.Job, error) {
	spec, err := toAPISpec(v.Spec)
	return apigen.Job{
		Id: v.ID, Name: v.Name, Description: v.Description, Version: v.Version, Spec: spec,
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, Origin: toOrigin(v.OriginRepository, v.Origin),
	}, err
}

func toExecution(e store.Execution) apigen.Execution {
	opts := apigen.StringMap(e.Options)
	if opts == nil {
		opts = apigen.StringMap{}
	}
	out := apigen.Execution{
		Id: e.ID, Kind: apigen.ExecutionKind(e.Kind), JobVersion: e.JobVersion, Status: apigen.ExecutionStatus(e.Status),
		Trigger: e.Trigger, TriggeredBy: e.TriggeredByName, Worker: e.Worker, Error: e.Error,
		CancelRequested: e.CancelRequested, Options: opts, QueuedAt: e.QueuedAt, StartedAt: e.StartedAt, FinishedAt: e.FinishedAt,
		RetryOf: e.RetryOf, ParentExecution: e.ParentExecutionID,
	}
	if e.TriggerID != "" {
		// Started by a schedule, webhook or chain rule, not a user.
		out.TriggerName, out.TriggeredBy = &e.TriggeredByName, ""
	}
	if e.ChainDepth > 0 {
		out.ChainDepth = &e.ChainDepth
	}
	if len(e.Outputs) > 0 {
		outs := apigen.StringMap(e.Outputs)
		out.Outputs = &outs
	}
	if e.Kind != store.KindAdhoc {
		out.Job = &e.JobName
	}
	return out
}

func toChunk(c logstore.Chunk) apigen.OutputChunk {
	return apigen.OutputChunk{
		Seq: c.Seq, Ts: c.Time, Step: c.Step, Node: optional(c.Node), Stream: apigen.OutputChunkStream(c.Stream), Data: c.Data,
	}
}

// --- jobs

func (h *handlers) ListJobs(ctx context.Context, req apigen.ListJobsRequestObject) (apigen.ListJobsResponseObject, error) {
	list, err := h.svc.ListJobs(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Job, 0, len(list))
	for _, v := range list {
		j, err := toJob(v)
		if err != nil {
			return nil, err
		}
		items = append(items, j)
	}
	return apigen.ListJobs200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateJob(ctx context.Context, req apigen.CreateJobRequestObject) (apigen.CreateJobResponseObject, error) {
	spec, err := fromAPISpec(req.Body.Spec)
	if err != nil {
		return nil, err
	}
	v, err := h.svc.CreateJob(ctx, req.Project, service.JobInput{Name: req.Body.Name, Description: deref(req.Body.Description), Spec: spec})
	if err != nil {
		return nil, err
	}
	j, err := toJob(v)
	return apigen.CreateJob201JSONResponse(j), err
}

func (h *handlers) GetJob(ctx context.Context, req apigen.GetJobRequestObject) (apigen.GetJobResponseObject, error) {
	v, err := h.svc.GetJob(ctx, req.Project, req.Job)
	if err != nil {
		return nil, err
	}
	j, err := toJob(v)
	return apigen.GetJob200JSONResponse(j), err
}

func (h *handlers) UpdateJob(ctx context.Context, req apigen.UpdateJobRequestObject) (apigen.UpdateJobResponseObject, error) {
	in := service.JobUpdate{Description: req.Body.Description}
	if req.Body.Spec != nil {
		spec, err := fromAPISpec(*req.Body.Spec)
		if err != nil {
			return nil, err
		}
		in.Spec = &spec
	}
	v, err := h.svc.UpdateJob(ctx, req.Project, req.Job, in)
	if err != nil {
		return nil, err
	}
	j, err := toJob(v)
	return apigen.UpdateJob200JSONResponse(j), err
}

func (h *handlers) DeleteJob(ctx context.Context, req apigen.DeleteJobRequestObject) (apigen.DeleteJobResponseObject, error) {
	if err := h.svc.DeleteJob(ctx, req.Project, req.Job); err != nil {
		return nil, err
	}
	return apigen.DeleteJob204Response{}, nil
}

func (h *handlers) RunJob(ctx context.Context, req apigen.RunJobRequestObject) (apigen.RunJobResponseObject, error) {
	opts := map[string][]string{}
	if req.Body != nil && req.Body.Options != nil {
		for k, v := range *req.Body.Options {
			opts[k] = []string{v}
		}
	}
	ex, err := h.svc.RunJob(ctx, req.Project, req.Job, service.RunInput{Options: opts})
	if err != nil {
		return nil, err
	}
	return apigen.RunJob201JSONResponse(toExecution(ex)), nil
}

func (h *handlers) RunAdhoc(ctx context.Context, req apigen.RunAdhocRequestObject) (apigen.RunAdhocResponseObject, error) {
	b := req.Body
	in := service.AdhocInput{
		Inventory: b.Inventory, Filter: deref(b.Filter), Command: b.Command, Parallelism: deref(b.Parallelism), Become: deref(b.Become),
	}
	if b.Timeout != nil && *b.Timeout != "" {
		d, err := time.ParseDuration(*b.Timeout)
		if err != nil {
			return nil, &service.Error{Kind: service.KindValidation, Code: "validation_failed", Message: "invalid request",
				Details: []service.FieldError{{Field: "timeout", Message: "must be a duration such as 30s or 5m"}}}
		}
		in.Timeout = d
	}
	ex, err := h.svc.RunAdhoc(ctx, req.Project, in)
	if err != nil {
		return nil, err
	}
	return apigen.RunAdhoc201JSONResponse(toExecution(ex)), nil
}

// --- executions

func (h *handlers) ListExecutions(ctx context.Context, req apigen.ListExecutionsRequestObject) (apigen.ListExecutionsResponseObject, error) {
	f := service.ExecutionFilter{Job: deref(req.Params.Job), Status: string(deref(req.Params.Status)),
		Before: deref(req.Params.Cursor), Limit: deref(req.Params.Limit)}
	list, next, err := h.svc.ListExecutions(ctx, req.Project, f)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Execution, len(list))
	for i, e := range list {
		items[i] = toExecution(e)
	}
	return apigen.ListExecutions200JSONResponse{Items: items, NextCursor: optional(next)}, nil
}

func (h *handlers) GetExecution(ctx context.Context, req apigen.GetExecutionRequestObject) (apigen.GetExecutionResponseObject, error) {
	v, err := h.svc.GetExecution(ctx, req.Project, req.Execution)
	if err != nil {
		return nil, err
	}
	e := toExecution(v.Execution)
	spec, err := toAPISpec(v.Spec)
	if err != nil {
		return nil, err
	}
	d := apigen.ExecutionDetail{
		Id: e.Id, Kind: apigen.ExecutionDetailKind(e.Kind), Job: e.Job, JobVersion: e.JobVersion, Status: e.Status,
		Trigger: e.Trigger, TriggeredBy: e.TriggeredBy, Worker: e.Worker, Error: e.Error, CancelRequested: e.CancelRequested,
		Options: e.Options, QueuedAt: e.QueuedAt, StartedAt: e.StartedAt, FinishedAt: e.FinishedAt, Spec: spec, RetryOf: e.RetryOf,
		Nodes: make([]apigen.ExecutionNode, len(v.Nodes)), Steps: make([]apigen.StepResult, len(v.Results)),
		QueueReason: optional(v.QueueReason), TriggerName: e.TriggerName, ParentExecution: e.ParentExecution, ChainDepth: e.ChainDepth,
		Outputs: e.Outputs,
	}
	if chain, err := h.svc.ExecutionChain(ctx, req.Project, req.Execution); err == nil && len(chain.Children) > 0 {
		kids := make([]apigen.Execution, len(chain.Children))
		for i, c := range chain.Children {
			kids[i] = toExecution(c)
		}
		d.Chained = &kids
	}
	if v.WorkerDisconnected {
		d.WorkerDisconnected = &v.WorkerDisconnected
	}
	for i, n := range v.Nodes {
		d.Nodes[i] = apigen.ExecutionNode{Name: n.Name, Hostname: n.Hostname, Status: n.Status, Error: n.Error, StartedAt: n.StartedAt, FinishedAt: n.FinishedAt}
	}
	for i, r := range v.Results {
		outs := apigen.StringMap(r.Outputs)
		if outs == nil {
			outs = apigen.StringMap{}
		}
		d.Steps[i] = apigen.StepResult{
			Step: r.StepIndex, StepId: r.StepID, Node: r.NodeName, Status: r.Status, ExitCode: r.ExitCode, Attempts: r.Attempts,
			Outputs: outs, Error: r.Error, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
		}
	}
	return apigen.GetExecution200JSONResponse(d), nil
}

func (h *handlers) CancelExecution(ctx context.Context, req apigen.CancelExecutionRequestObject) (apigen.CancelExecutionResponseObject, error) {
	if err := h.svc.CancelExecution(ctx, req.Project, req.Execution); err != nil {
		return nil, err
	}
	return apigen.CancelExecution202Response{}, nil
}

func (h *handlers) RetryExecution(ctx context.Context, req apigen.RetryExecutionRequestObject) (apigen.RetryExecutionResponseObject, error) {
	failedOnly := req.Body != nil && deref(req.Body.FailedOnly)
	ex, err := h.svc.RetryAdhoc(ctx, req.Project, req.Execution, failedOnly)
	if err != nil {
		return nil, err
	}
	return apigen.RetryExecution201JSONResponse(toExecution(ex)), nil
}

func (h *handlers) GetExecutionOutput(ctx context.Context, req apigen.GetExecutionOutputRequestObject) (apigen.GetExecutionOutputResponseObject, error) {
	limit := deref(req.Params.Limit)
	if limit <= 0 || limit > 5000 {
		limit = 1000
	}
	chunks, more, err := h.svc.ReadOutput(ctx, req.Project, req.Execution, deref(req.Params.After), limit)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.OutputChunk, len(chunks))
	for i, c := range chunks {
		items[i] = toChunk(c)
	}
	return apigen.GetExecutionOutput200JSONResponse{Items: items, More: more}, nil
}

func (h *handlers) StreamExecutionOutput(ctx context.Context, req apigen.StreamExecutionOutputRequestObject) (apigen.StreamExecutionOutputResponseObject, error) {
	ex, events, unsub, err := h.svc.WatchExecution(ctx, req.Project, req.Execution)
	if err != nil {
		return nil, err
	}
	var after int64
	if r := requestFrom(ctx); r != nil {
		after, _ = strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	}
	return &OutputStream{ctx: ctx, svc: h.svc, project: req.Project, ex: ex, events: events, unsub: unsub, after: after}, nil
}

// OutputStream writes an execution's output as Server-Sent Events. The UI
// uses it too.
type OutputStream struct {
	ctx     context.Context
	svc     *service.Service
	project string
	ex      store.Execution
	events  <-chan logstore.Event
	unsub   func()
	after   int64
}

// NewOutputStream subscribes to an execution's output for streaming.
func NewOutputStream(ctx context.Context, svc *service.Service, project, id string, after int64) (*OutputStream, error) {
	ex, events, unsub, err := svc.WatchExecution(ctx, project, id)
	if err != nil {
		return nil, err
	}
	return &OutputStream{ctx: ctx, svc: svc, project: project, ex: ex, events: events, unsub: unsub, after: after}, nil
}

const heartbeat = 15 * time.Second

func (s *OutputStream) VisitStreamExecutionOutputResponse(w http.ResponseWriter) error {
	return s.Serve(w)
}

// Serve streams until the execution finishes or the client goes away.
func (s *OutputStream) Serve(w http.ResponseWriter) error {
	defer func() { s.unsub() }()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // disable proxy buffering (nginx)
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)

	write := func(event, id, data string) error {
		if id != "" {
			if _, err := fmt.Fprintf(w, "id: %s\n", id); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
			return err
		}
		return rc.Flush()
	}
	sendChunks := func(chunks []logstore.Chunk) error {
		for _, c := range chunks {
			if c.Seq <= s.after {
				continue
			}
			b, _ := json.Marshal(toChunk(c))
			if err := write("output", strconv.FormatInt(c.Seq, 10), string(b)); err != nil {
				return err
			}
			s.after = c.Seq
		}
		return nil
	}
	backlog := func() error {
		for {
			chunks, more, err := s.svc.ReadOutput(s.ctx, s.project, s.ex.ID, s.after, 1000)
			if err != nil {
				return err
			}
			if err := sendChunks(chunks); err != nil {
				return err
			}
			if !more {
				return nil
			}
		}
	}
	status := func() (string, error) {
		ex, err := s.svc.GetExecution(s.ctx, s.project, s.ex.ID)
		if err != nil {
			return "", err
		}
		return ex.Status, write("status", "", ex.Status)
	}

	// Response headers (200 text/event-stream) are already committed; return nil
	// on subsequent write/disconnect errors rather than letting the JSON error
	// handler write into the stream.
	if err := backlog(); err != nil {
		return nil
	}
	if ex, err := s.svc.GetExecution(s.ctx, s.project, s.ex.ID); err != nil {
		return nil
	} else if store.ExecutionFinished(ex.Status) {
		// It finished after the backlog was read: send what came in between.
		if err := backlog(); err != nil {
			return nil
		}
		_, _ = status()
		return nil
	} else if err := write("status", "", ex.Status); err != nil {
		return nil
	}
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	shuttingDown := obs.ShuttingDown(s.ctx)
	for {
		select {
		case <-s.ctx.Done():
			return nil
		case <-shuttingDown:
			return nil
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return nil
			}
			if err := rc.Flush(); err != nil {
				return nil
			}
		case ev, ok := <-s.events:
			if !ok {
				// We fell behind and were dropped: resubscribe, then catch up from storage.
				s.unsub()
				ex, events, unsub, err := s.svc.WatchExecution(s.ctx, s.project, s.ex.ID)
				if err != nil {
					return nil
				}
				s.ex, s.events, s.unsub = ex, events, unsub
				if err := backlog(); err != nil {
					return nil
				}
				if cur, err := s.svc.GetExecution(s.ctx, s.project, s.ex.ID); err != nil {
					return nil
				} else if store.ExecutionFinished(cur.Status) {
					if err := backlog(); err != nil {
						return nil
					}
					_, _ = status()
					return nil
				}
				continue
			}
			if err := sendChunks(ev.Chunks); err != nil {
				return nil
			}
			switch {
			case ev.Status == "progress":
				if err := write("progress", "", "{}"); err != nil {
					return nil
				}
			case ev.Status != "":
				if store.ExecutionFinished(ev.Status) {
					if err := backlog(); err != nil { // anything appended with the final status
						return nil
					}
					_, _ = status()
					return nil
				}
				if err := write("status", "", ev.Status); err != nil {
					return nil
				}
			}
		}
	}
}

func (h *handlers) ListHostKeys(ctx context.Context, req apigen.ListHostKeysRequestObject) (apigen.ListHostKeysResponseObject, error) {
	keys, err := h.svc.ListHostKeys(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.HostKey, len(keys))
	for i, k := range keys {
		items[i] = apigen.HostKey{Id: k.ID, Host: k.Host, Port: k.Port, PublicKey: k.PublicKey, Fingerprint: k.Fingerprint, CreatedAt: k.CreatedAt}
	}
	return apigen.ListHostKeys200JSONResponse{Items: items}, nil
}

func (h *handlers) ForgetHostKey(ctx context.Context, req apigen.ForgetHostKeyRequestObject) (apigen.ForgetHostKeyResponseObject, error) {
	if err := h.svc.ForgetHostKey(ctx, req.Project, req.HostKey); err != nil {
		return nil, err
	}
	return apigen.ForgetHostKey204Response{}, nil
}
