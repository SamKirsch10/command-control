// Code shared verbatim by the sqlite and postgres packages (only the package
// clause and gen import differ); dialect specifics live in cols.go.
// TestSharedAdaptersInSync (store/opener) fails if the copies drift apart.

package postgres

import (
	"context"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
	gen "github.com/samkirsch10/command-control/internal/store/postgres/gen"
)

// --- schedules

func toSchedule(r gen.Schedule) (store.Schedule, error) {
	var c conv
	s := store.Schedule{
		ID: r.ID, ProjectID: r.ProjectID, JobID: r.JobID, Name: r.Name, Description: r.Description, Cron: r.Cron,
		Timezone: r.Timezone, Options: decodeCol[map[string]string](&c, r.Options, "options"), Enabled: r.Enabled,
		Misfire: r.Misfire, MisfireGrace: time.Duration(r.MisfireGraceSeconds) * time.Second,
		NextFireAt: c.nullTime(r.NextFireAt), LastFireAt: c.nullTime(r.LastFireAt),
		Origin:    store.Origin{RepositoryID: fromNullString(r.OriginRepositoryID), Path: r.OriginPath, Commit: r.OriginCommit},
		CreatedAt: c.time(r.CreatedAt), UpdatedAt: c.time(r.UpdatedAt),
	}
	return s, c.err
}

func toSchedules(rows []gen.Schedule) ([]store.Schedule, error) {
	out := make([]store.Schedule, 0, len(rows))
	for _, r := range rows {
		s, err := toSchedule(r)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func (q queries) CreateSchedule(ctx context.Context, s store.NewSchedule) (store.Schedule, error) {
	now := store.Now()
	r, err := q.q.CreateSchedule(ctx, gen.CreateScheduleParams{
		ID: store.NewID(), ProjectID: s.ProjectID, JobID: s.JobID, Name: s.Name, Description: s.Description, Cron: s.Cron,
		Timezone: s.Timezone, Options: jsonCol(s.Options, "{}"), Enabled: s.Enabled, Misfire: s.Misfire,
		MisfireGraceSeconds: intCol(int(s.MisfireGrace / time.Second)), NextFireAt: nullTimeCol(s.NextFireAt),
		OriginRepositoryID: nullString(s.Origin.RepositoryID), OriginPath: s.Origin.Path, OriginCommit: s.Origin.Commit,
		CreatedAt: timeCol(now), UpdatedAt: timeCol(now),
	})
	if err != nil {
		return store.Schedule{}, mapErr(err, "create schedule "+s.Name)
	}
	return toSchedule(r)
}

func (q queries) GetSchedule(ctx context.Context, id string) (store.Schedule, error) {
	r, err := q.q.GetSchedule(ctx, id)
	if err != nil {
		return store.Schedule{}, mapErr(err, "schedule "+id)
	}
	return toSchedule(r)
}

func (q queries) GetScheduleByName(ctx context.Context, projectID, name string) (store.Schedule, error) {
	r, err := q.q.GetScheduleByName(ctx, gen.GetScheduleByNameParams{ProjectID: projectID, Name: name})
	if err != nil {
		return store.Schedule{}, mapErr(err, "schedule "+name)
	}
	return toSchedule(r)
}

func (q queries) ListSchedules(ctx context.Context, projectID string) ([]store.Schedule, error) {
	rows, err := q.q.ListSchedules(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list schedules")
	}
	return toSchedules(rows)
}

func (q queries) ListSchedulesByJob(ctx context.Context, jobID string) ([]store.Schedule, error) {
	rows, err := q.q.ListSchedulesByJob(ctx, jobID)
	if err != nil {
		return nil, mapErr(err, "list schedules")
	}
	return toSchedules(rows)
}

func (q queries) ListSchedulesByOrigin(ctx context.Context, repositoryID string) ([]store.Schedule, error) {
	rows, err := q.q.ListSchedulesByOrigin(ctx, nullString(&repositoryID))
	if err != nil {
		return nil, mapErr(err, "list schedules")
	}
	return toSchedules(rows)
}

func (q queries) UpdateSchedule(ctx context.Context, s store.Schedule) (store.Schedule, error) {
	r, err := q.q.UpdateSchedule(ctx, gen.UpdateScheduleParams{
		ID: s.ID, Name: s.Name, JobID: s.JobID, Description: s.Description, Cron: s.Cron, Timezone: s.Timezone, Options: jsonCol(s.Options, "{}"),
		Enabled: s.Enabled, Misfire: s.Misfire, MisfireGraceSeconds: intCol(int(s.MisfireGrace / time.Second)),
		NextFireAt: nullTimeCol(s.NextFireAt), OriginRepositoryID: nullString(s.Origin.RepositoryID), OriginPath: s.Origin.Path,
		OriginCommit: s.Origin.Commit, UpdatedAt: timeCol(store.Now()),
	})
	if err != nil {
		return store.Schedule{}, mapErr(err, "update schedule "+s.Name)
	}
	return toSchedule(r)
}

func (q queries) DeleteSchedule(ctx context.Context, id string) error {
	n, err := q.q.DeleteSchedule(ctx, id)
	return rowsOrNotFound(n, err, "schedule "+id)
}

func (q queries) ListDueSchedules(ctx context.Context, now time.Time) ([]store.Schedule, error) {
	rows, err := q.q.ListDueSchedules(ctx, nullTimeCol(&now))
	if err != nil {
		return nil, mapErr(err, "list due schedules")
	}
	return toSchedules(rows)
}

func (q queries) AdvanceSchedule(ctx context.Context, id string, prev time.Time, next *time.Time, fired time.Time) (bool, error) {
	n, err := q.q.AdvanceSchedule(ctx, gen.AdvanceScheduleParams{ID: id, Prev: nullTimeCol(&prev), NextFireAt: nullTimeCol(next), LastFireAt: nullTimeCol(&fired)})
	return transitioned(n, err, "advance schedule "+id)
}

const (
	scheduleEventKeep  = 1000
	repositorySyncKeep = 200
)

func (q queries) CreateScheduleEvent(ctx context.Context, e store.ScheduleEvent) error {
	if e.ID == "" {
		e.ID = store.NewID()
	}
	if err := q.q.CreateScheduleEvent(ctx, gen.CreateScheduleEventParams{
		ID: e.ID, ScheduleID: e.ScheduleID, FireAt: timeCol(e.FireAt), Status: e.Status, ExecutionID: e.ExecutionID,
		Message: e.Message, CreatedAt: timeCol(store.Now()),
	}); err != nil {
		return mapErr(err, "record schedule event")
	}
	return mapErr(q.q.PruneScheduleEvents(ctx, gen.PruneScheduleEventsParams{ScheduleID: e.ScheduleID, KeepRows: intCol(scheduleEventKeep)}), "prune schedule events")
}

func (q queries) ListScheduleEvents(ctx context.Context, scheduleID string, limit int) ([]store.ScheduleEvent, error) {
	rows, err := q.q.ListScheduleEvents(ctx, gen.ListScheduleEventsParams{ScheduleID: scheduleID, MaxRows: intCol(store.NormalizeLimit(limit))})
	if err != nil {
		return nil, mapErr(err, "list schedule events")
	}
	out := make([]store.ScheduleEvent, 0, len(rows))
	for _, r := range rows {
		var c conv
		e := store.ScheduleEvent{ID: r.ID, ScheduleID: r.ScheduleID, FireAt: c.time(r.FireAt), Status: r.Status,
			ExecutionID: r.ExecutionID, Message: r.Message, CreatedAt: c.time(r.CreatedAt)}
		if c.err != nil {
			return nil, c.err
		}
		out = append(out, e)
	}
	return out, nil
}

// --- webhooks

func toWebhook(r gen.Webhook) (store.Webhook, error) {
	var c conv
	w := store.Webhook{
		ID: r.ID, ProjectID: r.ProjectID, JobID: r.JobID, Name: r.Name, Description: r.Description, Token: r.Token,
		AuthType: r.AuthType, AuthHeader: r.AuthHeader, Secret: r.Secret, SecretCredentialID: fromNullString(r.SecretCredentialID),
		SecretKey: r.SecretKey, Filters: decodeCol[[]store.WebhookFilter](&c, r.Filters, "filters"),
		Options: decodeCol[map[string]string](&c, r.Options, "options"), Enabled: r.Enabled,
		Origin:    store.Origin{RepositoryID: fromNullString(r.OriginRepositoryID), Path: r.OriginPath, Commit: r.OriginCommit},
		CreatedAt: c.time(r.CreatedAt), UpdatedAt: c.time(r.UpdatedAt),
	}
	return w, c.err
}

func toWebhooks(rows []gen.Webhook) ([]store.Webhook, error) {
	out := make([]store.Webhook, 0, len(rows))
	for _, r := range rows {
		w, err := toWebhook(r)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

func (q queries) CreateWebhook(ctx context.Context, w store.NewWebhook) (store.Webhook, error) {
	now := store.Now()
	if w.ID == "" {
		w.ID = store.NewID()
	}
	r, err := q.q.CreateWebhook(ctx, gen.CreateWebhookParams{
		ID: w.ID, ProjectID: w.ProjectID, JobID: w.JobID, Name: w.Name, Description: w.Description, Token: w.Token,
		AuthType: w.AuthType, AuthHeader: w.AuthHeader, Secret: w.Secret, SecretCredentialID: nullString(w.SecretCredentialID),
		SecretKey: w.SecretKey, Filters: jsonCol(w.Filters, "[]"), Options: jsonCol(w.Options, "{}"), Enabled: w.Enabled,
		OriginRepositoryID: nullString(w.Origin.RepositoryID), OriginPath: w.Origin.Path, OriginCommit: w.Origin.Commit,
		CreatedAt: timeCol(now), UpdatedAt: timeCol(now),
	})
	if err != nil {
		return store.Webhook{}, mapErr(err, "create webhook "+w.Name)
	}
	return toWebhook(r)
}

func (q queries) GetWebhook(ctx context.Context, id string) (store.Webhook, error) {
	r, err := q.q.GetWebhook(ctx, id)
	if err != nil {
		return store.Webhook{}, mapErr(err, "webhook "+id)
	}
	return toWebhook(r)
}

func (q queries) GetWebhookByToken(ctx context.Context, token string) (store.Webhook, error) {
	r, err := q.q.GetWebhookByToken(ctx, token)
	if err != nil {
		return store.Webhook{}, mapErr(err, "webhook")
	}
	return toWebhook(r)
}

func (q queries) GetWebhookByName(ctx context.Context, projectID, name string) (store.Webhook, error) {
	r, err := q.q.GetWebhookByName(ctx, gen.GetWebhookByNameParams{ProjectID: projectID, Name: name})
	if err != nil {
		return store.Webhook{}, mapErr(err, "webhook "+name)
	}
	return toWebhook(r)
}

func (q queries) ListWebhooks(ctx context.Context, projectID string) ([]store.Webhook, error) {
	rows, err := q.q.ListWebhooks(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list webhooks")
	}
	return toWebhooks(rows)
}

func (q queries) ListAllWebhooks(ctx context.Context) ([]store.Webhook, error) {
	rows, err := q.q.ListAllWebhooks(ctx)
	if err != nil {
		return nil, mapErr(err, "list webhooks")
	}
	return toWebhooks(rows)
}

func (q queries) ListWebhooksByJob(ctx context.Context, jobID string) ([]store.Webhook, error) {
	rows, err := q.q.ListWebhooksByJob(ctx, jobID)
	if err != nil {
		return nil, mapErr(err, "list webhooks")
	}
	return toWebhooks(rows)
}

func (q queries) ListWebhooksByOrigin(ctx context.Context, repositoryID string) ([]store.Webhook, error) {
	rows, err := q.q.ListWebhooksByOrigin(ctx, nullString(&repositoryID))
	if err != nil {
		return nil, mapErr(err, "list webhooks")
	}
	return toWebhooks(rows)
}

func (q queries) UpdateWebhook(ctx context.Context, w store.Webhook) (store.Webhook, error) {
	r, err := q.q.UpdateWebhook(ctx, gen.UpdateWebhookParams{
		ID: w.ID, Name: w.Name, JobID: w.JobID, Description: w.Description, AuthType: w.AuthType, AuthHeader: w.AuthHeader, Secret: w.Secret,
		SecretCredentialID: nullString(w.SecretCredentialID), SecretKey: w.SecretKey, Filters: jsonCol(w.Filters, "[]"),
		Options: jsonCol(w.Options, "{}"), Enabled: w.Enabled, OriginRepositoryID: nullString(w.Origin.RepositoryID),
		OriginPath: w.Origin.Path, OriginCommit: w.Origin.Commit, UpdatedAt: timeCol(store.Now()),
	})
	if err != nil {
		return store.Webhook{}, mapErr(err, "update webhook "+w.Name)
	}
	return toWebhook(r)
}

func (q queries) DeleteWebhook(ctx context.Context, id string) error {
	n, err := q.q.DeleteWebhook(ctx, id)
	return rowsOrNotFound(n, err, "webhook "+id)
}

func (q queries) RecordWebhookDelivery(ctx context.Context, d store.WebhookDelivery, keep int) error {
	if d.ID == "" {
		d.ID = store.NewID()
	}
	if err := q.q.CreateWebhookDelivery(ctx, gen.CreateWebhookDeliveryParams{
		ID: d.ID, WebhookID: d.WebhookID, ReceivedAt: timeCol(d.ReceivedAt), Status: d.Status, HttpStatus: intCol(d.HTTPStatus),
		ExecutionID: d.ExecutionID, Message: d.Message,
	}); err != nil {
		return mapErr(err, "record webhook delivery")
	}
	return mapErr(q.q.PruneWebhookDeliveries(ctx, gen.PruneWebhookDeliveriesParams{WebhookID: d.WebhookID, KeepRows: intCol(keep)}), "prune webhook deliveries")
}

func (q queries) ListWebhookDeliveries(ctx context.Context, webhookID string, limit int) ([]store.WebhookDelivery, error) {
	rows, err := q.q.ListWebhookDeliveries(ctx, gen.ListWebhookDeliveriesParams{WebhookID: webhookID, MaxRows: intCol(store.NormalizeLimit(limit))})
	if err != nil {
		return nil, mapErr(err, "list webhook deliveries")
	}
	out := make([]store.WebhookDelivery, 0, len(rows))
	for _, r := range rows {
		var c conv
		d := store.WebhookDelivery{ID: r.ID, WebhookID: r.WebhookID, ReceivedAt: c.time(r.ReceivedAt), Status: r.Status,
			HTTPStatus: int(r.HttpStatus), ExecutionID: r.ExecutionID, Message: r.Message}
		if c.err != nil {
			return nil, c.err
		}
		out = append(out, d)
	}
	return out, nil
}

// --- chain rules

func toChainRule(r gen.ChainRule) (store.ChainRule, error) {
	var c conv
	cr := store.ChainRule{
		ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, FromJobID: r.FromJobID, ToJobID: r.ToJobID, On: r.OnStatus,
		Options: decodeCol[map[string]string](&c, r.Options, "options"), Enabled: r.Enabled,
		Origin:    store.Origin{RepositoryID: fromNullString(r.OriginRepositoryID), Path: r.OriginPath, Commit: r.OriginCommit},
		CreatedAt: c.time(r.CreatedAt), UpdatedAt: c.time(r.UpdatedAt),
	}
	return cr, c.err
}

func toChainRules(rows []gen.ChainRule) ([]store.ChainRule, error) {
	out := make([]store.ChainRule, 0, len(rows))
	for _, r := range rows {
		cr, err := toChainRule(r)
		if err != nil {
			return nil, err
		}
		out = append(out, cr)
	}
	return out, nil
}

func (q queries) CreateChainRule(ctx context.Context, r store.NewChainRule) (store.ChainRule, error) {
	now := store.Now()
	row, err := q.q.CreateChainRule(ctx, gen.CreateChainRuleParams{
		ID: store.NewID(), ProjectID: r.ProjectID, Name: r.Name, FromJobID: r.FromJobID, ToJobID: r.ToJobID, OnStatus: r.On,
		Options: jsonCol(r.Options, "{}"), Enabled: r.Enabled, OriginRepositoryID: nullString(r.Origin.RepositoryID),
		OriginPath: r.Origin.Path, OriginCommit: r.Origin.Commit, CreatedAt: timeCol(now), UpdatedAt: timeCol(now),
	})
	if err != nil {
		return store.ChainRule{}, mapErr(err, "create chain rule "+r.Name)
	}
	return toChainRule(row)
}

func (q queries) GetChainRule(ctx context.Context, id string) (store.ChainRule, error) {
	r, err := q.q.GetChainRule(ctx, id)
	if err != nil {
		return store.ChainRule{}, mapErr(err, "chain rule "+id)
	}
	return toChainRule(r)
}

func (q queries) GetChainRuleByName(ctx context.Context, projectID, name string) (store.ChainRule, error) {
	r, err := q.q.GetChainRuleByName(ctx, gen.GetChainRuleByNameParams{ProjectID: projectID, Name: name})
	if err != nil {
		return store.ChainRule{}, mapErr(err, "chain rule "+name)
	}
	return toChainRule(r)
}

func (q queries) ListChainRules(ctx context.Context, projectID string) ([]store.ChainRule, error) {
	rows, err := q.q.ListChainRules(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list chain rules")
	}
	return toChainRules(rows)
}

func (q queries) ListChainRulesFrom(ctx context.Context, jobID string) ([]store.ChainRule, error) {
	rows, err := q.q.ListChainRulesFrom(ctx, jobID)
	if err != nil {
		return nil, mapErr(err, "list chain rules")
	}
	return toChainRules(rows)
}

func (q queries) ListChainRulesTo(ctx context.Context, jobID string) ([]store.ChainRule, error) {
	rows, err := q.q.ListChainRulesTo(ctx, jobID)
	if err != nil {
		return nil, mapErr(err, "list chain rules")
	}
	return toChainRules(rows)
}

func (q queries) ListChainRulesByOrigin(ctx context.Context, repositoryID string) ([]store.ChainRule, error) {
	rows, err := q.q.ListChainRulesByOrigin(ctx, nullString(&repositoryID))
	if err != nil {
		return nil, mapErr(err, "list chain rules")
	}
	return toChainRules(rows)
}

func (q queries) UpdateChainRule(ctx context.Context, r store.ChainRule) (store.ChainRule, error) {
	row, err := q.q.UpdateChainRule(ctx, gen.UpdateChainRuleParams{
		ID: r.ID, Name: r.Name, FromJobID: r.FromJobID, ToJobID: r.ToJobID, OnStatus: r.On, Options: jsonCol(r.Options, "{}"), Enabled: r.Enabled,
		OriginRepositoryID: nullString(r.Origin.RepositoryID), OriginPath: r.Origin.Path, OriginCommit: r.Origin.Commit,
		UpdatedAt: timeCol(store.Now()),
	})
	if err != nil {
		return store.ChainRule{}, mapErr(err, "update chain rule "+r.Name)
	}
	return toChainRule(row)
}

func (q queries) DeleteChainRule(ctx context.Context, id string) error {
	n, err := q.q.DeleteChainRule(ctx, id)
	return rowsOrNotFound(n, err, "chain rule "+id)
}
