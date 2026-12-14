package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/samkirsch10/command-control/internal/store"
	gen "github.com/samkirsch10/command-control/internal/store/sqlite/gen"
)

func nullString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *s, Valid: true}
}

func fromNullString(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

func nullInt(n *int) sql.NullInt64 {
	if n == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*n), Valid: true}
}

func fromNullInt(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// decoder collects JSON decoding errors from several columns.
type decoder struct{ err error }

func decode[T any](d *decoder, s, column string) T {
	v, err := store.DecodeJSON[T](s)
	if err != nil && d.err == nil {
		d.err = fmt.Errorf("decode %s: %w", column, err)
	}
	return v
}

// --- credentials

func toCredential(r gen.Credential) (store.Credential, error) {
	var p times
	var d decoder
	c := store.Credential{
		ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, Type: r.Type, Description: r.Description,
		Fields:     decode[map[string]string](&d, r.Fields, "fields"),
		SecretKeys: decode[[]string](&d, r.SecretKeys, "secret_keys"),
		SecretData: r.SecretData, CreatedAt: p.parse(r.CreatedAt), UpdatedAt: p.parse(r.UpdatedAt),
	}
	if p.err != nil {
		return c, p.err
	}
	return c, d.err
}

func (q queries) CreateCredential(ctx context.Context, c store.NewCredential) (store.Credential, error) {
	now := ts(store.Now())
	r, err := q.q.CreateCredential(ctx, gen.CreateCredentialParams{
		ID: c.ID, ProjectID: c.ProjectID, Name: c.Name, Type: c.Type, Description: c.Description,
		Fields: store.EncodeJSON(c.Fields, "{}"), SecretKeys: store.EncodeJSON(c.SecretKeys, "[]"),
		SecretData: c.SecretData, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return store.Credential{}, mapErr(err, "create credential "+c.Name)
	}
	return toCredential(r)
}

func (q queries) GetCredential(ctx context.Context, id string) (store.Credential, error) {
	r, err := q.q.GetCredential(ctx, id)
	if err != nil {
		return store.Credential{}, mapErr(err, "credential "+id)
	}
	return toCredential(r)
}

func (q queries) GetCredentialByName(ctx context.Context, projectID, name string) (store.Credential, error) {
	r, err := q.q.GetCredentialByName(ctx, gen.GetCredentialByNameParams{ProjectID: projectID, Name: name})
	if err != nil {
		return store.Credential{}, mapErr(err, "credential "+name)
	}
	return toCredential(r)
}

func (q queries) ListCredentials(ctx context.Context, projectID string) ([]store.Credential, error) {
	rows, err := q.q.ListCredentials(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list credentials")
	}
	out := make([]store.Credential, 0, len(rows))
	for _, r := range rows {
		c, err := toCredential(r)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (q queries) UpdateCredential(ctx context.Context, c store.Credential) (store.Credential, error) {
	r, err := q.q.UpdateCredential(ctx, gen.UpdateCredentialParams{
		ID: c.ID, Description: c.Description, Fields: store.EncodeJSON(c.Fields, "{}"),
		SecretKeys: store.EncodeJSON(c.SecretKeys, "[]"), SecretData: c.SecretData, UpdatedAt: ts(store.Now()),
	})
	if err != nil {
		return store.Credential{}, mapErr(err, "update credential "+c.ID)
	}
	return toCredential(r)
}

func (q queries) DeleteCredential(ctx context.Context, id string) error {
	n, err := q.q.DeleteCredential(ctx, id)
	return rowsOrNotFound(n, err, "delete credential "+id)
}

func (q queries) CountCredentialReferences(ctx context.Context, id string) (int64, error) {
	n, err := q.q.CountCredentialReferences(ctx, sql.NullString{String: id, Valid: true})
	return n, mapErr(err, "count credential references")
}

func (q queries) ListAllCredentialSecrets(ctx context.Context) ([]store.CredentialSecret, error) {
	rows, err := q.q.ListAllCredentialSecrets(ctx)
	if err != nil {
		return nil, mapErr(err, "list credential secrets")
	}
	out := make([]store.CredentialSecret, len(rows))
	for i, r := range rows {
		out[i] = store.CredentialSecret{ID: r.ID, SecretData: r.SecretData}
	}
	return out, nil
}

func (q queries) SetCredentialSecretData(ctx context.Context, id, secretData string) error {
	n, err := q.q.SetCredentialSecretData(ctx, gen.SetCredentialSecretDataParams{ID: id, SecretData: secretData})
	return rowsOrNotFound(n, err, "set credential secret data "+id)
}

// --- inventories

func toInventory(r gen.Inventory) (store.Inventory, error) {
	var c conv
	i := store.Inventory{
		ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, Kind: r.Kind, Description: r.Description,
		HostKeyPolicy: r.HostKeyPolicy, DefaultUsername: r.DefaultUsername, DefaultPort: int(r.DefaultPort),
		DefaultCredentialID: fromNullString(r.DefaultCredentialID),
		Origin:              store.Origin{RepositoryID: fromNullString(r.OriginRepositoryID), Path: r.OriginPath, Commit: r.OriginCommit},
		Source:              c.raw(r.Source), SyncStatus: r.SyncStatus, SyncError: r.SyncError, SyncedAt: c.nullTime(r.SyncedAt),
		SyncedCommit: r.SyncedCommit, SyncExecutionID: r.SyncExecutionID,
		CreatedAt: c.time(r.CreatedAt), UpdatedAt: c.time(r.UpdatedAt),
	}
	return i, c.err
}

func (q queries) CreateInventory(ctx context.Context, i store.NewInventory) (store.Inventory, error) {
	now := store.Now()
	r, err := q.q.CreateInventory(ctx, gen.CreateInventoryParams{
		ID: store.NewID(), ProjectID: i.ProjectID, Name: i.Name, Kind: i.Kind, Description: i.Description,
		HostKeyPolicy: i.HostKeyPolicy, DefaultUsername: i.DefaultUsername, DefaultPort: intCol(i.DefaultPort),
		DefaultCredentialID: nullString(i.DefaultCredentialID), OriginRepositoryID: nullString(i.Origin.RepositoryID),
		OriginPath: i.Origin.Path, OriginCommit: i.Origin.Commit, Source: rawCol(i.Source),
		CreatedAt: timeCol(now), UpdatedAt: timeCol(now),
	})
	if err != nil {
		return store.Inventory{}, mapErr(err, "create inventory "+i.Name)
	}
	return toInventory(r)
}

func (q queries) GetInventory(ctx context.Context, id string) (store.Inventory, error) {
	r, err := q.q.GetInventory(ctx, id)
	if err != nil {
		return store.Inventory{}, mapErr(err, "inventory "+id)
	}
	return toInventory(r)
}

func (q queries) GetInventoryByName(ctx context.Context, projectID, name string) (store.Inventory, error) {
	r, err := q.q.GetInventoryByName(ctx, gen.GetInventoryByNameParams{ProjectID: projectID, Name: name})
	if err != nil {
		return store.Inventory{}, mapErr(err, "inventory "+name)
	}
	return toInventory(r)
}

func (q queries) ListInventories(ctx context.Context, projectID string) ([]store.Inventory, error) {
	rows, err := q.q.ListInventories(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list inventories")
	}
	out := make([]store.Inventory, 0, len(rows))
	for _, r := range rows {
		i, err := toInventory(r)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, nil
}

func (q queries) UpdateInventory(ctx context.Context, i store.Inventory) (store.Inventory, error) {
	r, err := q.q.UpdateInventory(ctx, gen.UpdateInventoryParams{
		ID: i.ID, Name: i.Name, Description: i.Description, HostKeyPolicy: i.HostKeyPolicy, DefaultUsername: i.DefaultUsername,
		DefaultPort: intCol(i.DefaultPort), DefaultCredentialID: nullString(i.DefaultCredentialID),
		OriginRepositoryID: nullString(i.Origin.RepositoryID), OriginPath: i.Origin.Path, OriginCommit: i.Origin.Commit,
		Source: rawCol(i.Source), UpdatedAt: timeCol(store.Now()),
	})
	if err != nil {
		return store.Inventory{}, mapErr(err, "update inventory "+i.ID)
	}
	return toInventory(r)
}

func toInventories(rows []gen.Inventory) ([]store.Inventory, error) {
	out := make([]store.Inventory, 0, len(rows))
	for _, r := range rows {
		i, err := toInventory(r)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, nil
}

func (q queries) ListAllInventories(ctx context.Context, kind string) ([]store.Inventory, error) {
	rows, err := q.q.ListAllInventories(ctx, kind)
	if err != nil {
		return nil, mapErr(err, "list inventories")
	}
	return toInventories(rows)
}

func (q queries) ListInventoriesByOrigin(ctx context.Context, repositoryID string) ([]store.Inventory, error) {
	rows, err := q.q.ListInventoriesByOrigin(ctx, nullString(&repositoryID))
	if err != nil {
		return nil, mapErr(err, "list inventories")
	}
	return toInventories(rows)
}

func (q queries) UpdateInventorySync(ctx context.Context, id string, s store.InventorySync) error {
	n, err := q.q.UpdateInventorySync(ctx, gen.UpdateInventorySyncParams{
		ID: id, SyncStatus: s.Status, SyncError: s.Error, SyncedAt: nullTimeCol(&s.At), SyncedCommit: s.Commit,
		SyncExecutionID: s.ExecutionID,
	})
	return rowsOrNotFound(n, err, "inventory "+id)
}

func (q queries) DeleteInventoryNodes(ctx context.Context, inventoryID string) error {
	return mapErr(q.q.DeleteInventoryNodes(ctx, inventoryID), "delete nodes")
}

func (q queries) DeleteInventory(ctx context.Context, id string) error {
	n, err := q.q.DeleteInventory(ctx, id)
	return rowsOrNotFound(n, err, "delete inventory "+id)
}

// --- nodes

func toNode(r gen.Node) (store.Node, error) {
	var p times
	var d decoder
	n := store.Node{
		ID: r.ID, InventoryID: r.InventoryID, Name: r.Name, Hostname: r.Hostname, Port: fromNullInt(r.Port),
		Username: r.Username, Tags: decode[[]string](&d, r.Tags, "tags"),
		Attributes:   decode[map[string]string](&d, r.Attributes, "attributes"),
		CredentialID: fromNullString(r.CredentialID), HostKey: r.HostKey,
		CreatedAt: p.parse(r.CreatedAt), UpdatedAt: p.parse(r.UpdatedAt),
	}
	if p.err != nil {
		return n, p.err
	}
	return n, d.err
}

func (q queries) CreateNode(ctx context.Context, n store.NewNode) (store.Node, error) {
	now := ts(store.Now())
	r, err := q.q.CreateNode(ctx, gen.CreateNodeParams{
		ID: store.NewID(), InventoryID: n.InventoryID, Name: n.Name, Hostname: n.Hostname, Port: nullInt(n.Port),
		Username: n.Username, Tags: store.EncodeJSON(n.Tags, "[]"), Attributes: store.EncodeJSON(n.Attributes, "{}"),
		CredentialID: nullString(n.CredentialID), HostKey: n.HostKey, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return store.Node{}, mapErr(err, "create node "+n.Name)
	}
	return toNode(r)
}

func (q queries) GetNodeByName(ctx context.Context, inventoryID, name string) (store.Node, error) {
	r, err := q.q.GetNodeByName(ctx, gen.GetNodeByNameParams{InventoryID: inventoryID, Name: name})
	if err != nil {
		return store.Node{}, mapErr(err, "node "+name)
	}
	return toNode(r)
}

func (q queries) ListNodes(ctx context.Context, inventoryID string) ([]store.Node, error) {
	rows, err := q.q.ListNodes(ctx, inventoryID)
	if err != nil {
		return nil, mapErr(err, "list nodes")
	}
	out := make([]store.Node, 0, len(rows))
	for _, r := range rows {
		n, err := toNode(r)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (q queries) UpdateNode(ctx context.Context, n store.Node) (store.Node, error) {
	r, err := q.q.UpdateNode(ctx, gen.UpdateNodeParams{
		ID: n.ID, Hostname: n.Hostname, Port: nullInt(n.Port), Username: n.Username,
		Tags: store.EncodeJSON(n.Tags, "[]"), Attributes: store.EncodeJSON(n.Attributes, "{}"),
		CredentialID: nullString(n.CredentialID), HostKey: n.HostKey, UpdatedAt: ts(store.Now()),
	})
	if err != nil {
		return store.Node{}, mapErr(err, "update node "+n.ID)
	}
	return toNode(r)
}

func (q queries) DeleteNode(ctx context.Context, id string) error {
	n, err := q.q.DeleteNode(ctx, id)
	return rowsOrNotFound(n, err, "delete node "+id)
}

func (q queries) CountNodes(ctx context.Context, inventoryID string) (int64, error) {
	n, err := q.q.CountNodes(ctx, inventoryID)
	return n, mapErr(err, "count nodes")
}

func (q queries) CountNodesByProject(ctx context.Context, projectID string) (map[string]int, error) {
	rows, err := q.q.CountNodesByProject(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "count project nodes")
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.ID] = int(r.Cnt)
	}
	return out, nil
}
