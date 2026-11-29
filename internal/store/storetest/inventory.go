package storetest

import (
	"context"
	"reflect"
	"testing"

	"github.com/samkirsch10/command-control/internal/store"
)

func mustCredential(t *testing.T, s store.Store, projectID, name string) store.Credential {
	t.Helper()
	c, err := s.CreateCredential(context.Background(), store.NewCredential{
		ID: store.NewID(), ProjectID: projectID, Name: name, Type: store.CredentialSSHKey,
		Fields: map[string]string{"username": "deploy"}, SecretKeys: []string{"private_key"}, SecretData: "sealed-" + name,
	})
	if err != nil {
		t.Fatalf("CreateCredential(%s): %v", name, err)
	}
	return c
}

func mustInventory(t *testing.T, s store.Store, projectID, name string, credID *string) store.Inventory {
	t.Helper()
	i, err := s.CreateInventory(context.Background(), store.NewInventory{
		ProjectID: projectID, Name: name, Kind: store.InventoryStatic, HostKeyPolicy: store.HostKeyTOFU,
		DefaultPort: 22, DefaultCredentialID: credID,
	})
	if err != nil {
		t.Fatalf("CreateInventory(%s): %v", name, err)
	}
	return i
}

func testCredentials(t *testing.T, s store.Store) {
	ctx := context.Background()
	web := mustProject(t, s, "web")
	other := mustProject(t, s, "other")

	c := mustCredential(t, s, web.ID, "deploy-key")
	if c.Fields["username"] != "deploy" || !reflect.DeepEqual(c.SecretKeys, []string{"private_key"}) || c.SecretData != "sealed-deploy-key" {
		t.Fatalf("CreateCredential = %+v", c)
	}
	_, err := s.CreateCredential(ctx, store.NewCredential{ID: store.NewID(), ProjectID: web.ID, Name: "deploy-key", Type: store.CredentialGeneric, SecretData: "x"})
	wantErr(t, err, store.ErrConflict, "duplicate credential name")
	mustCredential(t, s, other.ID, "deploy-key") // same name in another project is fine
	_, err = s.CreateCredential(ctx, store.NewCredential{ID: store.NewID(), ProjectID: web.ID, Name: "bad", Type: "telepathy", SecretData: "x"})
	wantErr(t, err, store.ErrConflict, "invalid credential type")

	got, err := s.GetCredentialByName(ctx, web.ID, "deploy-key")
	if err != nil || got.ID != c.ID {
		t.Fatalf("GetCredentialByName = %+v, %v", got, err)
	}
	empty, err := s.CreateCredential(ctx, store.NewCredential{ID: store.NewID(), ProjectID: web.ID, Name: "empty", Type: store.CredentialGeneric, SecretData: "x"})
	if err != nil || empty.Fields == nil && len(empty.Fields) != 0 || empty.SecretKeys == nil && len(empty.SecretKeys) != 0 {
		t.Fatalf("credential with nil maps = %+v, %v", empty, err)
	}

	c.Description, c.Fields, c.SecretKeys, c.SecretData = "Deploy", map[string]string{"username": "root"}, []string{"private_key", "passphrase"}, "sealed-2"
	upd, err := s.UpdateCredential(ctx, c)
	if err != nil || upd.Description != "Deploy" || upd.Fields["username"] != "root" || len(upd.SecretKeys) != 2 || upd.SecretData != "sealed-2" {
		t.Fatalf("UpdateCredential = %+v, %v", upd, err)
	}
	list, err := s.ListCredentials(ctx, web.ID)
	if err != nil || len(list) != 2 || list[0].Name != "deploy-key" || list[1].Name != "empty" {
		t.Fatalf("ListCredentials = %+v, %v", list, err)
	}

	all, err := s.ListAllCredentialSecrets(ctx)
	if err != nil || len(all) != 3 {
		t.Fatalf("ListAllCredentialSecrets = %+v, %v", all, err)
	}
	if err := s.SetCredentialSecretData(ctx, c.ID, "rewrapped"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetCredential(ctx, c.ID); got.SecretData != "rewrapped" {
		t.Fatalf("SetCredentialSecretData did not persist: %q", got.SecretData)
	}

	if err := s.DeleteCredential(ctx, empty.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.DeleteCredential(ctx, empty.ID), store.ErrNotFound, "DeleteCredential twice")
}

func testInventoriesAndNodes(t *testing.T, s store.Store) {
	ctx := context.Background()
	web := mustProject(t, s, "web")
	key := mustCredential(t, s, web.ID, "key")
	inv := mustInventory(t, s, web.ID, "production", &key.ID)
	if inv.DefaultCredentialID == nil || *inv.DefaultCredentialID != key.ID || inv.DefaultPort != 22 || inv.HostKeyPolicy != store.HostKeyTOFU {
		t.Fatalf("CreateInventory = %+v", inv)
	}
	_, err := s.CreateInventory(ctx, store.NewInventory{ProjectID: web.ID, Name: "production", Kind: store.InventoryStatic, HostKeyPolicy: store.HostKeyTOFU, DefaultPort: 22})
	wantErr(t, err, store.ErrConflict, "duplicate inventory name")
	_, err = s.CreateInventory(ctx, store.NewInventory{ProjectID: web.ID, Name: "x", Kind: store.InventoryStatic, HostKeyPolicy: "yolo", DefaultPort: 22})
	wantErr(t, err, store.ErrConflict, "invalid host key policy")

	port := 2222
	n, err := s.CreateNode(ctx, store.NewNode{
		InventoryID: inv.ID, Name: "web-01", Hostname: "10.0.1.11", Port: &port, Username: "ubuntu",
		Tags: []string{"web", "nginx"}, Attributes: map[string]string{"env": "prod"}, CredentialID: &key.ID, HostKey: "ssh-ed25519 AAAA",
	})
	if err != nil {
		t.Fatal(err)
	}
	if n.Port == nil || *n.Port != 2222 || !reflect.DeepEqual(n.Tags, []string{"web", "nginx"}) || n.Attributes["env"] != "prod" || n.CredentialID == nil {
		t.Fatalf("CreateNode = %+v", n)
	}
	bare, err := s.CreateNode(ctx, store.NewNode{InventoryID: inv.ID, Name: "db-01", Hostname: "10.0.2.21"})
	if err != nil || bare.Port != nil || bare.CredentialID != nil || len(bare.Tags) != 0 || len(bare.Attributes) != 0 {
		t.Fatalf("bare node = %+v, %v", bare, err)
	}
	_, err = s.CreateNode(ctx, store.NewNode{InventoryID: inv.ID, Name: "web-01", Hostname: "x"})
	wantErr(t, err, store.ErrConflict, "duplicate node name")

	nodes, err := s.ListNodes(ctx, inv.ID)
	if err != nil || len(nodes) != 2 || nodes[0].Name != "db-01" {
		t.Fatalf("ListNodes = %+v, %v", nodes, err)
	}
	if c, err := s.CountNodes(ctx, inv.ID); err != nil || c != 2 {
		t.Fatalf("CountNodes = %d, %v", c, err)
	}

	n.Port, n.Tags, n.Attributes, n.CredentialID = nil, []string{"web"}, nil, nil
	upd, err := s.UpdateNode(ctx, n)
	if err != nil || upd.Port != nil || len(upd.Tags) != 1 || len(upd.Attributes) != 0 || upd.CredentialID != nil || upd.Hostname != "10.0.1.11" {
		t.Fatalf("UpdateNode = %+v, %v", upd, err)
	}

	// A referenced credential can't be deleted.
	if refs, err := s.CountCredentialReferences(ctx, key.ID); err != nil || refs != 1 {
		t.Fatalf("CountCredentialReferences = %d, %v", refs, err)
	}
	wantErr(t, s.DeleteCredential(ctx, key.ID), store.ErrConflict, "delete credential used by inventory")

	inv.Description, inv.DefaultUsername, inv.DefaultPort, inv.HostKeyPolicy, inv.DefaultCredentialID = "Prod", "deploy", 2200, store.HostKeyStrict, nil
	updInv, err := s.UpdateInventory(ctx, inv)
	if err != nil || updInv.Description != "Prod" || updInv.DefaultPort != 2200 || updInv.HostKeyPolicy != store.HostKeyStrict || updInv.DefaultCredentialID != nil {
		t.Fatalf("UpdateInventory = %+v, %v", updInv, err)
	}
	if err := s.DeleteCredential(ctx, key.ID); err != nil {
		t.Fatalf("delete credential after unreferencing: %v", err)
	}

	if err := s.DeleteNode(ctx, bare.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteInventory(ctx, inv.ID); err != nil {
		t.Fatal(err)
	}
	if nodes, _ := s.ListNodes(ctx, inv.ID); len(nodes) != 0 {
		t.Fatalf("nodes survived inventory deletion: %+v", nodes)
	}
}

// testProjectDeleteCascadesThroughReferences checks that deleting a project
// removes credentials still referenced by its nodes and inventories.
func testProjectDeleteCascadesThroughReferences(t *testing.T, s store.Store) {
	ctx := context.Background()
	p := mustProject(t, s, "doomed")
	key := mustCredential(t, s, p.ID, "key")
	inv := mustInventory(t, s, p.ID, "inv", &key.ID)
	if _, err := s.CreateNode(ctx, store.NewNode{InventoryID: inv.ID, Name: "n1", Hostname: "h", CredentialID: &key.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(ctx, p.ID); err != nil {
		t.Fatalf("DeleteProject with referenced credential: %v", err)
	}
	_, err := s.GetCredential(ctx, key.ID)
	wantErr(t, err, store.ErrNotFound, "credential after project deletion")
}
