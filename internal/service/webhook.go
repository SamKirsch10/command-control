package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

// webhookDebounce collects pushes in quick succession into one sync.
var webhookDebounce = 3 * time.Second

// WebhookResult is how a push webhook was handled.
type WebhookResult struct {
	Status  int // HTTP status
	Message string
}

type debouncer struct {
	mu     sync.Mutex
	timers map[string]*time.Timer
}

// RepositoryWebhook handles a push webhook for a repository (GIT-2). It
// authenticates with the repository's secret as GitHub, Gitea or GitLab
// send it, ignores pushes to other refs, and syncs once the pushes settle.
// It needs no user: the secret is the authentication.
func (s *Service) RepositoryWebhook(ctx context.Context, repositoryID string, h http.Header, body []byte) WebhookResult {
	r, err := s.store.GetRepository(ctx, repositoryID)
	if errors.Is(err, store.ErrNotFound) {
		return WebhookResult{http.StatusNotFound, "no such repository"}
	}
	if err != nil || s.mirrors == nil {
		return WebhookResult{http.StatusServiceUnavailable, "repository sync is unavailable"}
	}
	secret, err := s.keyring.Open(r.WebhookSecret, RepositoryWebhookAAD(r.ID))
	if err != nil || len(secret) == 0 {
		return WebhookResult{http.StatusServiceUnavailable, "the repository has no webhook secret"}
	}
	if !webhookAuthentic(h, body, secret) {
		return WebhookResult{http.StatusUnauthorized, "invalid or missing signature"}
	}
	if h.Get("X-GitHub-Event") == "ping" || h.Get("X-Gitea-Event") == "ping" {
		return WebhookResult{http.StatusOK, "pong"}
	}
	var push struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(body, &push); err != nil || push.Ref == "" {
		return WebhookResult{http.StatusAccepted, "ignored: not a push event"}
	}
	if push.Ref != "refs/heads/"+r.Ref && push.Ref != "refs/tags/"+r.Ref {
		return WebhookResult{http.StatusAccepted, "ignored: a push to " + push.Ref + ", not " + r.Ref}
	}
	s.scheduleWebhookSync(r.ID)
	return WebhookResult{http.StatusAccepted, "sync scheduled"}
}

// webhookAuthentic checks GitHub's and Gitea's HMAC-SHA256 signatures of the
// body, or GitLab's token header, in constant time.
func webhookAuthentic(h http.Header, body, secret []byte) bool {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	want := mac.Sum(nil)
	if sig := h.Get("X-Hub-Signature-256"); sig != "" {
		got, err := hex.DecodeString(strings.TrimPrefix(sig, "sha256="))
		return err == nil && hmac.Equal(got, want)
	}
	if sig := h.Get("X-Gitea-Signature"); sig != "" {
		got, err := hex.DecodeString(sig)
		return err == nil && hmac.Equal(got, want)
	}
	if tok := h.Get("X-Gitlab-Token"); tok != "" {
		return subtle.ConstantTimeCompare([]byte(tok), secret) == 1
	}
	return false
}

func (s *Service) scheduleWebhookSync(repositoryID string) {
	d := &s.webhooks
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timers == nil {
		d.timers = map[string]*time.Timer{}
	}
	if t := d.timers[repositoryID]; t != nil {
		t.Reset(webhookDebounce)
		return
	}
	d.timers[repositoryID] = time.AfterFunc(webhookDebounce, func() {
		d.mu.Lock()
		delete(d.timers, repositoryID)
		d.mu.Unlock()
		ctx := context.Background()
		r, err := s.store.GetRepository(ctx, repositoryID)
		if err != nil {
			return
		}
		p, err := s.store.GetProject(ctx, r.ProjectID)
		if err != nil {
			return
		}
		if _, err := s.syncRepository(ctx, p, r, SyncWebhook, false); err != nil {
			s.logger.Warn("webhook sync", "repository", r.Name, "error", err)
		}
	})
}
