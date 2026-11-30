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

// --- workers

func toWorker(r gen.Worker) (store.Worker, error) {
	var c conv
	w := store.Worker{
		ID: r.ID, Name: r.Name,
		Labels:        decodeCol[map[string]string](&c, r.Labels, "labels"),
		PinnedLabels:  decodeCol[map[string]string](&c, r.PinnedLabels, "pinned_labels"),
		Capabilities:  decodeCol[[]string](&c, r.Capabilities, "capabilities"),
		Capacity:      int(r.Capacity),
		Version:       r.Version,
		CertSerial:    r.CertSerial,
		CertExpiresAt: c.nullTime(r.CertExpiresAt),
		JoinTokenID:   fromNullString(r.JoinTokenID),
		CreatedAt:     c.time(r.CreatedAt),
		LastSeenAt:    c.nullTime(r.LastSeenAt),
		RevokedAt:     c.nullTime(r.RevokedAt),
	}
	return w, c.err
}

func (q queries) CreateWorker(ctx context.Context, w store.NewWorker) (store.Worker, error) {
	r, err := q.q.CreateWorker(ctx, gen.CreateWorkerParams{
		ID: w.ID, Name: w.Name, PinnedLabels: jsonCol(w.PinnedLabels, "{}"), CertSerial: w.CertSerial,
		CertExpiresAt: nullTimeCol(w.CertExpiresAt), JoinTokenID: nullString(w.JoinTokenID), CreatedAt: timeCol(store.Now()),
	})
	if err != nil {
		return store.Worker{}, mapErr(err, "create worker "+w.Name)
	}
	return toWorker(r)
}

func (q queries) GetWorker(ctx context.Context, id string) (store.Worker, error) {
	r, err := q.q.GetWorker(ctx, id)
	if err != nil {
		return store.Worker{}, mapErr(err, "worker "+id)
	}
	return toWorker(r)
}

func (q queries) GetWorkerByName(ctx context.Context, name string) (store.Worker, error) {
	r, err := q.q.GetWorkerByName(ctx, name)
	if err != nil {
		return store.Worker{}, mapErr(err, "worker "+name)
	}
	return toWorker(r)
}

func (q queries) ListWorkers(ctx context.Context) ([]store.Worker, error) {
	rows, err := q.q.ListWorkers(ctx)
	if err != nil {
		return nil, mapErr(err, "list workers")
	}
	out := make([]store.Worker, 0, len(rows))
	for _, r := range rows {
		w, err := toWorker(r)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

func (q queries) RegisterWorker(ctx context.Context, id string, reg store.WorkerRegistration, at time.Time) error {
	n, err := q.q.RegisterWorker(ctx, gen.RegisterWorkerParams{
		ID: id, Labels: jsonCol(reg.Labels, "{}"), Capabilities: jsonCol(reg.Capabilities, "[]"),
		Capacity: intCol(reg.Capacity), Version: reg.Version, LastSeenAt: nullTimeCol(&at),
	})
	return rowsOrNotFound(n, err, "worker "+id)
}

func (q queries) TouchWorker(ctx context.Context, id string, at time.Time) error {
	n, err := q.q.TouchWorker(ctx, gen.TouchWorkerParams{ID: id, LastSeenAt: nullTimeCol(&at)})
	return rowsOrNotFound(n, err, "worker "+id)
}

func (q queries) UpdateWorkerCertificate(ctx context.Context, id, serial string, expires time.Time) error {
	n, err := q.q.UpdateWorkerCertificate(ctx, gen.UpdateWorkerCertificateParams{ID: id, CertSerial: serial, CertExpiresAt: nullTimeCol(&expires)})
	return rowsOrNotFound(n, err, "worker "+id)
}

func (q queries) RevokeWorker(ctx context.Context, id string, at time.Time) (bool, error) {
	n, err := q.q.RevokeWorker(ctx, gen.RevokeWorkerParams{ID: id, RevokedAt: nullTimeCol(&at)})
	return transitioned(n, err, "revoke worker "+id)
}

func (q queries) DeleteWorker(ctx context.Context, id string) error {
	n, err := q.q.DeleteWorker(ctx, id)
	return rowsOrNotFound(n, err, "worker "+id)
}

// --- join tokens

func toJoinToken(r gen.WorkerJoinToken) (store.JoinToken, error) {
	var c conv
	t := store.JoinToken{
		ID: r.ID, Description: r.Description, SecretHash: r.SecretHash,
		Labels:  decodeCol[map[string]string](&c, r.Labels, "labels"),
		MaxUses: int(r.MaxUses), Uses: int(r.Uses), ExpiresAt: c.time(r.ExpiresAt),
		CreatedBy: fromNullString(r.CreatedBy), CreatedByName: r.CreatedByName,
		CreatedAt: c.time(r.CreatedAt), RevokedAt: c.nullTime(r.RevokedAt),
	}
	return t, c.err
}

func (q queries) CreateJoinToken(ctx context.Context, t store.NewJoinToken) (store.JoinToken, error) {
	r, err := q.q.CreateJoinToken(ctx, gen.CreateJoinTokenParams{
		ID: t.ID, Description: t.Description, SecretHash: t.SecretHash, Labels: jsonCol(t.Labels, "{}"),
		MaxUses: intCol(t.MaxUses), ExpiresAt: timeCol(t.ExpiresAt), CreatedBy: nullString(t.CreatedBy),
		CreatedByName: t.CreatedByName, CreatedAt: timeCol(store.Now()),
	})
	if err != nil {
		return store.JoinToken{}, mapErr(err, "create join token")
	}
	return toJoinToken(r)
}

func (q queries) GetJoinToken(ctx context.Context, id string) (store.JoinToken, error) {
	r, err := q.q.GetJoinToken(ctx, id)
	if err != nil {
		return store.JoinToken{}, mapErr(err, "join token "+id)
	}
	return toJoinToken(r)
}

func (q queries) ListJoinTokens(ctx context.Context) ([]store.JoinToken, error) {
	rows, err := q.q.ListJoinTokens(ctx)
	if err != nil {
		return nil, mapErr(err, "list join tokens")
	}
	out := make([]store.JoinToken, 0, len(rows))
	for _, r := range rows {
		t, err := toJoinToken(r)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func (q queries) UseJoinToken(ctx context.Context, id string, now time.Time) (bool, error) {
	n, err := q.q.UseJoinToken(ctx, gen.UseJoinTokenParams{ID: id, Now: timeCol(now)})
	return transitioned(n, err, "use join token "+id)
}

func (q queries) RevokeJoinToken(ctx context.Context, id string, at time.Time) (bool, error) {
	n, err := q.q.RevokeJoinToken(ctx, gen.RevokeJoinTokenParams{ID: id, RevokedAt: nullTimeCol(&at)})
	return transitioned(n, err, "revoke join token "+id)
}
