package triggers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/subst"
)

func sp(s string) *string { return &s }

func TestScheduleSpec(t *testing.T) {
	s := ScheduleSpec{Job: "backup", Cron: " 0  2 * * * ", Timezone: "Europe/Berlin"}
	s.Normalize()
	if p := s.Validate("spec"); len(p) != 0 || s.Cron != "0 2 * * *" || !*s.Enabled || s.Misfire != store.MisfireSkip {
		t.Fatalf("%+v %v", s, p)
	}
	after := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	next := s.Next(after, 2)
	if len(next) != 2 || next[0].UTC().Format(time.RFC3339) != "2026-12-01T01:00:00Z" {
		t.Fatalf("next = %v", next)
	}
	bad := ScheduleSpec{Cron: "61 * * * *", Timezone: "Mars/Olympus", Misfire: "later", Options: map[string]string{"x": "${payload.a}"}}
	bad.Normalize()
	if p := bad.Validate("spec"); len(p) != 5 {
		t.Fatalf("problems = %v", p)
	}
}

func TestWebhookRequest(t *testing.T) {
	body := []byte(`{"ref":"refs/heads/main","after":"abc123","commits":[{"id":"c1"}],"repository":{"full_name":"acme/web","private":false},"n":42}`)
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	h := http.Header{}
	h.Set("X-Hub-Signature-256", sig)
	h.Set("X-GitHub-Event", "push")
	r := &Request{Header: h, Query: url.Values{"env": {"prod"}}, Body: body}

	if !Authentic(store.WebhookHMAC, "X-Hub-Signature-256", r, []byte("s3cret")) || Authentic(store.WebhookHMAC, "X-Hub-Signature-256", r, []byte("nope")) {
		t.Fatal("hmac check")
	}
	h.Set("Authorization", "Bearer tok")
	if !Authentic(store.WebhookToken, "Authorization", r, []byte("tok")) || Authentic(store.WebhookToken, "X-Missing", r, []byte("tok")) {
		t.Fatal("token check")
	}

	w := WebhookSpec{Job: "deploy", Filters: []store.WebhookFilter{
		{Value: "${header.X-GitHub-Event}", Equals: sp("push")},
		{Value: "${payload.ref}", Matches: sp("^refs/heads/(main|release)$")},
		{Value: "${payload.deleted}", Exists: new(bool)},
	}, Options: map[string]string{
		"commit": "${payload.after}", "first": "${payload.commits.0.id}", "repo": "${payload.repository}", "n": "n=${payload.n}", "env": "${query.env}",
	}}
	w.Normalize()
	if p := w.Validate("spec"); len(p) != 0 {
		t.Fatalf("problems: %v", p)
	}
	if ok, why := Match(w.Filters, r); !ok {
		t.Fatalf("filtered: %s", why)
	}
	opts, err := MapOptions(w.Options, r.Resolve)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"commit": "abc123", "first": "c1", "repo": `{"full_name":"acme/web","private":false}`, "n": "n=42", "env": "prod"}
	for k, v := range want {
		if opts[k][0] != v {
			t.Errorf("%s = %q, want %q", k, opts[k][0], v)
		}
	}
	h.Set("X-GitHub-Event", "ping")
	if ok, why := Match(w.Filters, r); ok || !strings.Contains(why, `filter 1`) || !strings.Contains(why, `"ping"`) {
		t.Fatalf("ping passed: %s", why)
	}
	if _, err := MapOptions(map[string]string{"x": "${payload.nope}"}, r.Resolve); err == nil || !strings.Contains(err.Error(), "option x") {
		t.Fatalf("missing payload field: %v", err)
	}

	// GitHub's form-encoded format.
	fh := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	fr := &Request{Header: fh, Body: []byte("payload=" + url.QueryEscape(`{"a":{"b":"c"}}`))}
	if v, err := fr.Resolve(refOf("payload", "a.b")); err != nil || v != "c" {
		t.Fatalf("form payload = %q %v", v, err)
	}

	bad := WebhookSpec{Auth: WebhookAuth{Type: "basic", Header: "bad header"}, Filters: []store.WebhookFilter{{Value: "static"}},
		Options: map[string]string{"x": "${option.y}"}}
	if p := bad.Validate("spec"); len(p) != 6 {
		t.Fatalf("problems = %v", p)
	}
}

func TestChainRuleSpec(t *testing.T) {
	c := ChainRuleSpec{From: "build", To: "deploy", Options: map[string]string{
		"version": "${parent.outputs.version}", "env": "${parent.option.env}", "why": "after ${parent.execution.id}",
	}}
	c.Normalize()
	p, opts, outs := c.Validate("spec")
	if len(p) != 0 || !opts["env"] || !outs["version"] || c.On != store.ChainOnSucceeded {
		t.Fatalf("%v %v %v", p, opts, outs)
	}
	c.Options["bad"] = "${parent.steps.x.outputs.y} ${payload.x}"
	if p, _, _ := c.Validate("spec"); len(p) != 2 {
		t.Fatalf("problems = %v", p)
	}
	for _, tc := range []struct {
		on, status string
		want       bool
	}{
		{"succeeded", "succeeded", true}, {"succeeded", "failed", false}, {"failed", "lost", true},
		{"failed", "timed_out", true}, {"any", "timed_out", true}, {"any", "canceled", false}, {"any", "failed", true},
	} {
		if Fires(tc.on, tc.status) != tc.want {
			t.Errorf("Fires(%s, %s) != %v", tc.on, tc.status, tc.want)
		}
	}
}

func refOf(ns, path string) subst.Ref {
	return subst.Ref{Text: "${" + ns + "." + path + "}", Namespace: ns, Path: path}
}
