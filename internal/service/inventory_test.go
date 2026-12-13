package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
)

func sshKey(t *testing.T, passphrase string) (privatePEM, publicAuthorized string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "test")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "test", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	sshPub, _ := ssh.NewPublicKey(pub)
	return string(pem.EncodeToMemory(block)), string(ssh.MarshalAuthorizedKey(sshPub))
}

// projectWithRoles creates project "web" and users for each role.
func (f *fixture) projectWithRoles() (admin, pa, editor, operator, viewer context.Context) {
	f.t.Helper()
	admin = f.as("root", true)
	if _, err := f.svc.CreateProject(admin, "web", ""); err != nil {
		f.t.Fatal(err)
	}
	for user, role := range map[string]string{"pa": store.RoleProjectAdmin, "ed": store.RoleEditor, "op": store.RoleOperator, "vi": store.RoleViewer} {
		f.as(user, false)
		if _, err := f.svc.SetRoleBinding(admin, "web", user, role); err != nil {
			f.t.Fatal(err)
		}
	}
	return admin, f.as("pa", false), f.as("ed", false), f.as("op", false), f.as("vi", false)
}

func TestCredentials(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, _, viewer := f.projectWithRoles()
	key, _ := sshKey(t, "")

	in := CredentialInput{
		Name: "deploy", Type: store.CredentialSSHKey,
		Fields:  map[string]string{"username": "deploy", "become_method": "sudo"},
		Secrets: map[string]string{"private_key": key, "become_password": "s3cret"},
	}
	_, err := f.svc.CreateCredential(editor, "web", in)
	wantKind(t, err, KindForbidden) // editors can use credentials but not manage them

	c, err := f.svc.CreateCredential(pa, "web", in)
	if err != nil {
		t.Fatal(err)
	}
	if c.Fields["username"] != "deploy" || strings.Join(c.SecretKeys, ",") != "become_password,private_key" {
		t.Fatalf("created = %+v", c)
	}
	if strings.Contains(c.SecretData, "s3cret") || strings.Contains(c.SecretData, "PRIVATE KEY") {
		t.Fatal("secret data stored in plaintext")
	}
	if got, err := f.svc.GetCredential(viewer, "web", "deploy"); err != nil || got.ID != c.ID {
		t.Fatalf("viewer GetCredential = %+v, %v", got, err)
	}
	_, err = f.svc.CreateCredential(pa, "web", in)
	wantKind(t, err, KindConflict)

	// Keys pasted into a browser arrive with CRLF line endings; OpenSSH
	// rejects those, so they are stored with LF and a final newline.
	pasted := in
	pasted.Name = "pasted"
	pasted.Secrets = map[string]string{"private_key": strings.ReplaceAll(strings.TrimSpace(key), "\n", "\r\n")}
	pc, err := f.svc.CreateCredential(pa, "web", pasted)
	if err != nil {
		t.Fatal(err)
	}
	if sec, err := f.svc.open(pc); err != nil || sec["private_key"] != strings.TrimSpace(key)+"\n" {
		t.Fatalf("pasted key stored as %q (%v)", sec["private_key"], err)
	}

	// Validation.
	bad := []CredentialInput{
		{Name: "bad/name", Type: store.CredentialGeneric, Secrets: map[string]string{"A": "b"}},
		{Name: "x", Type: "telepathy"},
		{Name: "x", Type: store.CredentialSSHKey, Secrets: map[string]string{"private_key": "not a key"}},
		{Name: "x", Type: store.CredentialSSHKey},                                                                 // missing private_key
		{Name: "x", Type: store.CredentialSSHPassword, Secrets: map[string]string{"password": "p", "token": "t"}}, // unknown secret
		{Name: "x", Type: store.CredentialSSHPassword, Fields: map[string]string{"become_method": "runas"}, Secrets: map[string]string{"password": "p"}},
		{Name: "x", Type: store.CredentialGit, Secrets: map[string]string{"token": "t", "private_key": key}},
		{Name: "x", Type: store.CredentialGit},
		{Name: "x", Type: store.CredentialRegistry, Fields: map[string]string{"host": "https://ghcr.io"}, Secrets: map[string]string{"password": "p"}},
		{Name: "x", Type: store.CredentialGeneric},
		{Name: "x", Type: store.CredentialGeneric, Secrets: map[string]string{"1BAD": "v"}},
	}
	for i, b := range bad {
		_, err := f.svc.CreateCredential(pa, "web", b)
		if err == nil || AsError(err).Kind != KindValidation {
			t.Errorf("bad credential %d accepted or wrong error: %v", i, err)
		}
	}

	// Encrypted keys need the right passphrase.
	encKey, _ := sshKey(t, "correct horse")
	for pass, ok := range map[string]bool{"": false, "wrong": false, "correct horse": true} {
		_, err := f.svc.CreateCredential(pa, "web", CredentialInput{Name: "enc-" + map[bool]string{true: "ok", false: "bad"}[ok] + strings.ReplaceAll(pass, " ", ""),
			Type: store.CredentialSSHKey, Secrets: map[string]string{"private_key": encKey, "passphrase": pass}})
		if (err == nil) != ok {
			t.Errorf("passphrase %q: err = %v", pass, err)
		}
	}

	// Updates merge; secrets are write-only.
	desc := "Deploy user"
	upd, err := f.svc.UpdateCredential(pa, "web", "deploy", CredentialUpdate{
		Description: &desc,
		Fields:      map[string]string{"become_method": ""},                     // remove
		Secrets:     map[string]string{"become_password": "", "passphrase": ""}, // remove one, no-op the other
	})
	if err != nil {
		t.Fatal(err)
	}
	if upd.Description != "Deploy user" || upd.Fields["become_method"] != "" || upd.Fields["username"] != "deploy" ||
		strings.Join(upd.SecretKeys, ",") != "private_key" {
		t.Fatalf("updated = %+v", upd)
	}
	if secretsOf(t, f, upd)["private_key"] != key {
		t.Fatal("private key not preserved through update")
	}
	_, err = f.svc.UpdateCredential(pa, "web", "deploy", CredentialUpdate{Secrets: map[string]string{"private_key": ""}})
	wantKind(t, err, KindValidation) // required secret can't be removed

	if err := f.svc.DeleteCredential(pa, "web", "deploy"); err != nil {
		t.Fatal(err)
	}
	wantKind(t, f.svc.DeleteCredential(pa, "web", "deploy"), KindNotFound)
}

func secretsOf(t *testing.T, f *fixture, c store.Credential) map[string]string {
	t.Helper()
	m, err := f.svc.open(c)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestInventoriesAndNodes(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, operator, viewer := f.projectWithRoles()
	key, pub := sshKey(t, "")
	if _, err := f.svc.CreateCredential(pa, "web", CredentialInput{Name: "deploy", Type: store.CredentialSSHKey,
		Fields: map[string]string{"username": "deploy"}, Secrets: map[string]string{"private_key": key}}); err != nil {
		t.Fatal(err)
	}

	_, err := f.svc.CreateInventory(operator, "web", InventoryInput{Name: "prod"})
	wantKind(t, err, KindForbidden)
	inv, err := f.svc.CreateInventory(editor, "web", InventoryInput{Name: "prod", DefaultCredential: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	if inv.HostKeyPolicy != store.HostKeyTOFU || inv.DefaultPort != 22 || inv.DefaultCredential != "deploy" {
		t.Fatalf("inventory = %+v", inv)
	}
	_, err = f.svc.CreateInventory(editor, "web", InventoryInput{Name: "x", DefaultCredential: "nope", HostKeyPolicy: "yolo", DefaultPort: 70000})
	wantKind(t, err, KindValidation)
	if d := AsError(err).Details; len(d) != 3 {
		t.Fatalf("details = %+v", d)
	}

	port := 2222
	web1, err := f.svc.CreateNode(editor, "web", "prod", NodeInput{
		Name: "web-01", Hostname: "10.0.1.11", Port: &port, Tags: []string{"web", " nginx ", "web"},
		Attributes: map[string]string{"env": "prod"}, HostKey: strings.TrimSpace(pub) + " comment@host",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(web1.Tags, ",") != "web,nginx" || strings.Contains(web1.HostKey, "comment") {
		t.Fatalf("node normalization: %+v", web1)
	}
	// Effective settings come from the inventory and then the credential.
	if web1.EffectivePort != 2222 || web1.EffectiveUsername != "deploy" || web1.EffectiveCredential != "deploy" || web1.Credential != "" {
		t.Fatalf("effective = %+v", web1)
	}
	if _, err := f.svc.CreateNode(editor, "web", "prod", NodeInput{Name: "web-02", Hostname: "10.0.1.12", Tags: []string{"web"}, Attributes: map[string]string{"env": "staging"}, Username: "ubuntu"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateNode(editor, "web", "prod", NodeInput{Name: "db-01", Hostname: "10.0.2.21", Tags: []string{"db"}, Attributes: map[string]string{"env": "prod"}}); err != nil {
		t.Fatal(err)
	}

	bad := []NodeInput{
		{Name: "-x", Hostname: "h"},
		{Name: "x", Hostname: "has space"},
		{Name: "x", Hostname: "h", Port: new(int)},
		{Name: "x", Hostname: "h", Tags: []string{"bad tag"}},
		{Name: "x", Hostname: "h", Attributes: map[string]string{"1bad": "v"}},
		{Name: "x", Hostname: "h", HostKey: "not a key"},
		{Name: "x", Hostname: "h", Credential: "missing"},
	}
	for i, b := range bad {
		if _, err := f.svc.CreateNode(editor, "web", "prod", b); err == nil || AsError(err).Kind != KindValidation {
			t.Errorf("bad node %d: %v", i, err)
		}
	}
	_, err = f.svc.CreateNode(editor, "web", "prod", NodeInput{Name: "web-01", Hostname: "x"})
	wantKind(t, err, KindConflict)

	names := func(nodes []NodeView) string {
		var out []string
		for _, n := range nodes {
			out = append(out, n.Name)
		}
		return strings.Join(out, ",")
	}
	all, err := f.svc.ListNodes(viewer, "web", "prod", "")
	if err != nil || names(all) != "db-01,web-01,web-02" {
		t.Fatalf("all nodes = %s, %v", names(all), err)
	}
	prodWeb, err := f.svc.ListNodes(viewer, "web", "prod", "tags:web && env=prod")
	if err != nil || names(prodWeb) != "web-01" {
		t.Fatalf("filtered = %s, %v", names(prodWeb), err)
	}
	_, err = f.svc.ListNodes(viewer, "web", "prod", "tags:web &")
	wantKind(t, err, KindValidation)

	// Updates: port 0 resets to the inventory default.
	zero, host := 0, "web-01.internal"
	upd, err := f.svc.UpdateNode(editor, "web", "prod", "web-01", NodeUpdate{Port: &zero, Hostname: &host})
	if err != nil || upd.Port != nil || upd.EffectivePort != 22 || upd.Hostname != host {
		t.Fatalf("UpdateNode = %+v, %v", upd, err)
	}
	_, err = f.svc.UpdateNode(viewer, "web", "prod", "web-01", NodeUpdate{Hostname: &host})
	wantKind(t, err, KindForbidden)

	// Credentials in use can't be deleted.
	err = f.svc.DeleteCredential(pa, "web", "deploy")
	wantKind(t, err, KindConflict)
	if AsError(err).Code != "credential_in_use" {
		t.Fatalf("code = %s", AsError(err).Code)
	}
	none := ""
	if _, err := f.svc.UpdateInventory(editor, "web", "prod", InventoryUpdate{DefaultCredential: &none}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteCredential(pa, "web", "deploy"); err != nil {
		t.Fatalf("delete unreferenced credential: %v", err)
	}

	list, err := f.svc.ListInventories(viewer, "web")
	if err != nil || len(list) != 1 || list[0].NodeCount != 3 || list[0].DefaultCredential != "" {
		t.Fatalf("ListInventories = %+v, %v", list, err)
	}
	if err := f.svc.DeleteNode(editor, "web", "prod", "db-01"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteInventory(editor, "web", "prod"); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.GetInventory(viewer, "web", "prod")
	wantKind(t, err, KindNotFound)
}

func TestProjectAccess(t *testing.T) {
	f := newFixture(t)
	admin, pa, editor, operator, viewer := f.projectWithRoles()
	outsider := f.as("out", false)

	cases := []struct {
		ctx             context.Context
		manage, editInv bool
	}{
		{admin, true, true}, {pa, true, true}, {editor, false, true}, {operator, false, false}, {viewer, false, false},
	}
	for i, c := range cases {
		_, a, err := f.svc.ProjectAccess(c.ctx, "web")
		if err != nil {
			t.Fatal(err)
		}
		if a.Can("credential:manage") != c.manage || a.Can("inventory:edit") != c.editInv {
			t.Errorf("case %d: access %+v", i, a)
		}
	}
	_, _, err := f.svc.ProjectAccess(outsider, "web")
	wantKind(t, err, KindNotFound)
}

func TestAnsiblePluginInventoryRBAC(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, _, _ := f.projectWithRoles()
	ctx := context.Background()

	src := inventory.Source{Plugin: "amazon.aws.aws_ec2", Config: map[string]any{"plugin": "amazon.aws.aws_ec2"}, Runtime: jobs.RuntimeHost}
	_, err := f.svc.CreateInventory(editor, "web", InventoryInput{
		Name: "aws", Kind: store.InventoryAnsiblePlugin, Source: src,
	})
	wantKind(t, err, KindForbidden)

	inv, err := f.svc.CreateInventory(pa, "web", InventoryInput{
		Name: "aws", Kind: store.InventoryAnsiblePlugin, Source: src,
	})
	if err != nil {
		t.Fatal(err)
	}

	insecure := store.HostKeyInsecure
	_, err = f.svc.UpdateInventory(editor, "web", "aws", InventoryUpdate{HostKeyPolicy: &insecure})
	wantKind(t, err, KindForbidden)
	wantKind(t, f.svc.DeleteInventory(editor, "web", "aws"), KindForbidden)

	// Simulate a git-sourced plugin inventory to test DetachInventory.
	p, _ := f.store.GetProjectByName(ctx, "web")
	repo, _ := f.store.CreateRepository(ctx, store.NewRepository{
		ID: store.NewID(), ProjectID: p.ID, Name: "infra", URL: "https://example.com/infra.git", Ref: "main", ResourceDir: ".command-control",
	})
	inv.Origin = store.Origin{RepositoryID: &repo.ID, Path: ".command-control/inv.yaml", Commit: "abc"}
	if _, err := f.store.UpdateInventory(ctx, inv.Inventory); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.DetachInventory(editor, "web", "aws")
	wantKind(t, err, KindForbidden)

	if _, err := f.svc.DetachInventory(pa, "web", "aws"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateInventory(pa, "web", "aws", InventoryUpdate{HostKeyPolicy: &insecure}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteInventory(pa, "web", "aws"); err != nil {
		t.Fatal(err)
	}
}
