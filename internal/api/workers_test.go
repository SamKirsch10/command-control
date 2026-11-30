package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/pki"
	"github.com/samkirsch10/command-control/pkg/client"
)

func TestWorkersAndJoinTokens(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.user("root", true)
	plain := e.user("bob", false)

	ws, err := admin.ListWorkersWithResponse(ctx)
	if err != nil || ws.StatusCode() != http.StatusOK || len(ws.JSON200.Items) != 1 {
		t.Fatalf("list workers: %v %d %s", err, ws.StatusCode(), ws.Body)
	}
	if w := ws.JSON200.Items[0]; w.Name != "test" || !w.Embedded || !w.Connected || len(w.Capabilities) != 3 {
		t.Fatalf("embedded worker = %+v", w)
	}
	if r, _ := plain.ListWorkersWithResponse(ctx); r.StatusCode() != http.StatusForbidden {
		t.Fatalf("non-admin list: %d", r.StatusCode())
	}

	uses, ttl, desc := 0, "2h", "autoscaling"
	labels := map[string]string{"zone": "dmz"}
	created, err := admin.CreateJoinTokenWithResponse(ctx, client.CreateJoinTokenRequest{Uses: &uses, Ttl: &ttl, Description: &desc, Labels: (*client.StringMap)(&labels)})
	if err != nil || created.StatusCode() != http.StatusCreated {
		t.Fatalf("create token: %v %d %s", err, created.StatusCode(), created.Body)
	}
	tok := created.JSON201
	if id, _, _, ok := pki.ParseJoinToken(tok.Token); !ok || id != tok.JoinToken.Id || tok.JoinToken.MaxUses != 0 || tok.JoinToken.Labels["zone"] != "dmz" {
		t.Fatalf("created = %+v", tok)
	}
	bad := "-5m"
	if r, _ := admin.CreateJoinTokenWithResponse(ctx, client.CreateJoinTokenRequest{Ttl: &bad}); r.StatusCode() != http.StatusBadRequest {
		t.Fatalf("bad ttl: %d %s", r.StatusCode(), r.Body)
	}
	badLabels := map[string]string{"bad key": "x"}
	if r, _ := admin.CreateJoinTokenWithResponse(ctx, client.CreateJoinTokenRequest{Labels: (*client.StringMap)(&badLabels)}); r.StatusCode() != http.StatusBadRequest {
		t.Fatalf("bad labels: %d", r.StatusCode())
	}

	list, _ := admin.ListJoinTokensWithResponse(ctx)
	if list.StatusCode() != http.StatusOK || len(list.JSON200.Items) != 1 || strings.Contains(string(list.Body), tok.Token) {
		t.Fatalf("list tokens: %d %s", list.StatusCode(), list.Body)
	}
	if r, _ := admin.RevokeJoinTokenWithResponse(ctx, tok.JoinToken.Id); r.StatusCode() != http.StatusNoContent {
		t.Fatalf("revoke token: %d", r.StatusCode())
	}
	if r, _ := admin.RevokeJoinTokenWithResponse(ctx, tok.JoinToken.Id); r.StatusCode() != http.StatusNotFound {
		t.Fatalf("revoke twice: %d", r.StatusCode())
	}
	if r, _ := admin.RevokeWorkerWithResponse(ctx, "nope"); r.StatusCode() != http.StatusNotFound {
		t.Fatalf("revoke unknown worker: %d", r.StatusCode())
	}
}
