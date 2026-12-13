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

func toRepository(r gen.Repository) (store.Repository, error) {
	var c conv
	out := store.Repository{
		ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, Description: r.Description, URL: r.Url, Ref: r.Ref,
		CredentialID: fromNullString(r.CredentialID), ResourceDir: r.ResourceDir,
		SyncInterval: time.Duration(r.SyncIntervalSeconds) * time.Second, WebhookSecret: r.WebhookSecret,
		LastCommit: r.LastCommit, LastSyncAt: c.nullTime(r.LastSyncAt), LastSyncStatus: r.LastSyncStatus,
		LastSyncError: r.LastSyncError, CreatedAt: c.time(r.CreatedAt), UpdatedAt: c.time(r.UpdatedAt),
	}
	return out, c.err
}

func toRepositories(rows []gen.Repository) ([]store.Repository, error) {
	out := make([]store.Repository, 0, len(rows))
	for _, r := range rows {
		repo, err := toRepository(r)
		if err != nil {
			return nil, err
		}
		out = append(out, repo)
	}
	return out, nil
}

func (q queries) CreateRepository(ctx context.Context, r store.NewRepository) (store.Repository, error) {
	now := store.Now()
	row, err := q.q.CreateRepository(ctx, gen.CreateRepositoryParams{
		ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, Description: r.Description, Url: r.URL, Ref: r.Ref,
		CredentialID: nullString(r.CredentialID), ResourceDir: r.ResourceDir,
		SyncIntervalSeconds: intCol(int(r.SyncInterval / time.Second)), WebhookSecret: r.WebhookSecret,
		CreatedAt: timeCol(now), UpdatedAt: timeCol(now),
	})
	if err != nil {
		return store.Repository{}, mapErr(err, "create repository "+r.Name)
	}
	return toRepository(row)
}

func (q queries) GetRepository(ctx context.Context, id string) (store.Repository, error) {
	row, err := q.q.GetRepository(ctx, id)
	if err != nil {
		return store.Repository{}, mapErr(err, "repository "+id)
	}
	return toRepository(row)
}

func (q queries) GetRepositoryByName(ctx context.Context, projectID, name string) (store.Repository, error) {
	row, err := q.q.GetRepositoryByName(ctx, gen.GetRepositoryByNameParams{ProjectID: projectID, Name: name})
	if err != nil {
		return store.Repository{}, mapErr(err, "repository "+name)
	}
	return toRepository(row)
}

func (q queries) ListRepositories(ctx context.Context, projectID string) ([]store.Repository, error) {
	rows, err := q.q.ListRepositories(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list repositories")
	}
	return toRepositories(rows)
}

func (q queries) ListAllRepositories(ctx context.Context) ([]store.Repository, error) {
	rows, err := q.q.ListAllRepositories(ctx)
	if err != nil {
		return nil, mapErr(err, "list repositories")
	}
	return toRepositories(rows)
}

func (q queries) UpdateRepository(ctx context.Context, r store.Repository) (store.Repository, error) {
	row, err := q.q.UpdateRepository(ctx, gen.UpdateRepositoryParams{
		ID: r.ID, Description: r.Description, Url: r.URL, Ref: r.Ref, CredentialID: nullString(r.CredentialID),
		ResourceDir: r.ResourceDir, SyncIntervalSeconds: intCol(int(r.SyncInterval / time.Second)),
		WebhookSecret: r.WebhookSecret, UpdatedAt: timeCol(store.Now()),
	})
	if err != nil {
		return store.Repository{}, mapErr(err, "update repository "+r.Name)
	}
	return toRepository(row)
}

func (q queries) DeleteRepository(ctx context.Context, id string) error {
	n, err := q.q.DeleteRepository(ctx, id)
	return rowsOrNotFound(n, err, "delete repository "+id)
}

func (q queries) RecordRepositorySync(ctx context.Context, s store.RepositorySync) error {
	if s.ID == "" {
		s.ID = store.NewID()
	}
	if err := q.q.CreateRepositorySync(ctx, gen.CreateRepositorySyncParams{
		ID: s.ID, RepositoryID: s.RepositoryID, Trigger: s.Trigger, Status: s.Status, CommitSha: s.Commit,
		PreviousCommit: s.PreviousCommit, Author: s.Author, Message: s.Message, Summary: jsonCol(s.Summary, "{}"),
		Error: s.Error, StartedAt: timeCol(s.StartedAt), FinishedAt: timeCol(s.FinishedAt),
	}); err != nil {
		return mapErr(err, "record repository sync")
	}
	if err := q.q.PruneRepositorySyncs(ctx, gen.PruneRepositorySyncsParams{RepositoryID: s.RepositoryID, KeepRows: intCol(repositorySyncKeep)}); err != nil {
		return mapErr(err, "prune repository syncs")
	}
	n, err := q.q.SetRepositorySyncState(ctx, gen.SetRepositorySyncStateParams{
		ID: s.RepositoryID, LastSyncAt: nullTimeCol(&s.FinishedAt), LastSyncStatus: s.Status, LastSyncError: s.Error, LastCommit: s.Commit,
	})
	return rowsOrNotFound(n, err, "repository "+s.RepositoryID)
}

func (q queries) ListRepositorySyncs(ctx context.Context, repositoryID string, limit int) ([]store.RepositorySync, error) {
	rows, err := q.q.ListRepositorySyncs(ctx, gen.ListRepositorySyncsParams{RepositoryID: repositoryID, MaxRows: intCol(limit)})
	if err != nil {
		return nil, mapErr(err, "list repository syncs")
	}
	out := make([]store.RepositorySync, 0, len(rows))
	for _, r := range rows {
		var c conv
		s := store.RepositorySync{
			ID: r.ID, RepositoryID: r.RepositoryID, Trigger: r.Trigger, Status: r.Status, Commit: r.CommitSha,
			PreviousCommit: r.PreviousCommit, Author: r.Author, Message: r.Message,
			Summary: decodeCol[store.SyncSummary](&c, r.Summary, "summary"), Error: r.Error,
			StartedAt: c.time(r.StartedAt), FinishedAt: c.time(r.FinishedAt),
		}
		if c.err != nil {
			return nil, c.err
		}
		out = append(out, s)
	}
	return out, nil
}
