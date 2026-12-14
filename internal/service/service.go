package service

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/gitsync"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/names"
	"github.com/samkirsch10/command-control/internal/obs"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
)

// Service is the application's business logic.
type Service struct {
	store   store.Store
	keyring *secrets.Keyring
	logger  *slog.Logger

	// Set by UseExecution.
	dispatcher Dispatcher
	logs       logstore.Store
	hub        *logstore.Hub

	// Set by UseWorkers.
	workerAdmin WorkerAdmin
	liveWorkers LiveWorkers

	// Set by UseGit.
	mirrors  *gitsync.Mirrors
	gitOpts  GitOptions
	webhooks debouncer

	// Set by UseSSO.
	authn     *auth.Authenticator
	publicURL string
	oidcHTTP  *http.Client // nil: the default client (tests swap it)

	// hookLimit limits each job webhook's authenticated requests (TRG-W6);
	// hookNoise limits how many refused ones are recorded.
	hookLimit *rateLimiter
	hookNoise *rateLimiter
	// pwLimit throttles failed ChangePassword attempts per user ID.
	pwLimit *auth.LoginLimiter

	gitSyncFailures prometheus.Counter
}

// UseMetrics registers service Prometheus metrics on reg.
func (s *Service) UseMetrics(reg prometheus.Registerer) {
	if reg == nil {
		return
	}
	c := prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: obs.MetricsNamespace, Name: "git_sync_failures_total",
		Help: "Failed repository syncs.",
	})
	reg.MustRegister(c)
	s.gitSyncFailures = c
}

// New creates a Service. keyring encrypts credential secrets.
func New(st store.Store, keyring *secrets.Keyring, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{store: st, keyring: keyring, logger: logger,
		webhooks:  debouncer{ctx: ctx, cancel: cancel},
		hookLimit: newRateLimiter(60, 20), hookNoise: newRateLimiter(noisePerMinute, noisePerMinute),
		pwLimit: auth.NewLoginLimiter(10, 10*time.Minute)}
}

// Close cancels background debounced webhook syncs and waits for in-flight ones.
func (s *Service) Close() {
	s.webhooks.close()
}

// SetWebhookRateLimit sets how many requests a minute each job webhook
// accepts, and how many at once (webhooks.rate_limit, webhooks.burst).
// perMinute 0 turns the limit off.
func (s *Service) SetWebhookRateLimit(perMinute, burst int) {
	s.hookLimit = newRateLimiter(perMinute, burst)
}

var (
	usernameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	projectNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// reservedNames can't name resources, because UI routes such as
// /inventories/new and /schedules/preview would shadow them. They're
// compared ignoring case, like names.
var reservedNames = []string{"new", "preview", "options"}

func reservedName(name string) bool {
	return slices.ContainsFunc(reservedNames, func(r string) bool { return names.Equal(r, name) })
}

// validResourceName checks the name of a job, trigger, inventory,
// credential or repository (D-104).
func validResourceName(v *validator, field, name string) {
	if !names.Valid(name) {
		v.add(field, "%s", names.Rule)
		return
	}
	v.check(!reservedName(name), field, "%q is reserved", name)
}

const (
	maxDisplayName = 128
	maxDescription = 1000
	maxTokenName   = 64
)

// principal returns the authenticated caller or an unauthenticated error.
func principal(ctx context.Context) (*auth.Principal, error) {
	p, err := auth.FromContext(ctx)
	if p != nil {
		return p, nil
	}
	msg := "authentication required"
	if err != nil {
		msg = err.Error()
	}
	return nil, &Error{Kind: KindUnauthenticated, Code: "unauthenticated", Message: msg}
}

func requireAdmin(ctx context.Context) (*auth.Principal, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !p.Admin {
		return nil, errForbidden
	}
	return p, nil
}

// Access is the caller's effective access to a project.
type Access struct {
	Admin bool
	Role  string // project role, "" for admins without a binding
}

// Can reports whether the access grants perm.
func (a Access) Can(perm auth.Permission) bool { return a.Admin || auth.RoleAllows(a.Role, perm) }

// ProjectAccess returns a project the caller can view and what they may do in it.
func (s *Service) ProjectAccess(ctx context.Context, name string) (store.Project, Access, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.Project{}, Access{}, err
	}
	proj, err := s.store.GetProjectByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Project{}, Access{}, notFound("project " + name)
	}
	if err != nil {
		return store.Project{}, Access{}, err
	}
	role, err := s.store.GetUserProjectRole(ctx, p.User.ID, proj.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Project{}, Access{}, err
	}
	a := Access{Admin: p.Admin, Role: role}
	if !a.Can(auth.PermProjectView) {
		return store.Project{}, Access{}, notFound("project " + name)
	}
	return proj, a, nil
}

// authorizeProject loads a project by name and checks perm. Callers who
// can't view the project get "not found", so project names don't leak.
func (s *Service) authorizeProject(ctx context.Context, name string, perm auth.Permission) (store.Project, Access, error) {
	proj, a, err := s.ProjectAccess(ctx, name)
	if err != nil {
		return store.Project{}, Access{}, err
	}
	if !a.Can(perm) {
		return store.Project{}, Access{}, errForbidden
	}
	return proj, a, nil
}

func validDisplayName(v *validator, field, name string) {
	v.check(utf8.RuneCountInString(name) <= maxDisplayName, field, "must be at most %d characters", maxDisplayName)
}

// nextCursor returns the cursor for the next page, or "" if this was the last.
func nextCursor(lastID string, n, limit int) string {
	if n < store.NormalizeLimit(limit) {
		return ""
	}
	return lastID
}
