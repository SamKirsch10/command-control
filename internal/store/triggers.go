package store

import (
	"context"
	"time"
)

// Misfire policies (D-050).
const (
	MisfireSkip    = "skip"
	MisfireRunOnce = "run-once"
)

// Schedule runs a job on a cron schedule (sdd/triggers.md#cron-schedules).
type Schedule struct {
	ID           string
	ProjectID    string
	JobID        string
	Name         string
	Description  string
	Cron         string
	Timezone     string
	Options      map[string]string
	Enabled      bool
	Misfire      string
	MisfireGrace time.Duration
	// NextFireAt is when it runs next (nil when disabled).
	NextFireAt *time.Time
	LastFireAt *time.Time
	Origin     Origin
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// NewSchedule holds the fields for creating a schedule.
type NewSchedule struct {
	ProjectID    string
	JobID        string
	Name         string
	Description  string
	Cron         string
	Timezone     string
	Options      map[string]string
	Enabled      bool
	Misfire      string
	MisfireGrace time.Duration
	NextFireAt   *time.Time
	Origin       Origin
}

// Schedule event statuses.
const (
	ScheduleStarted = "started"
	ScheduleSkipped = "skipped" // the job's concurrency policy
	ScheduleMissed  = "missed"  // the scheduler wasn't running
	ScheduleFailed  = "failed"  // the run couldn't be queued
)

// ScheduleEvent records one fire time.
type ScheduleEvent struct {
	ID          string
	ScheduleID  string
	FireAt      time.Time
	Status      string
	ExecutionID string
	Message     string
	CreatedAt   time.Time
}

// Webhook authentication types.
const (
	WebhookHMAC  = "hmac-sha256"
	WebhookToken = "token"
)

// Webhook runs a job when a request arrives (sdd/triggers.md#webhooks).
type Webhook struct {
	ID          string
	ProjectID   string
	JobID       string
	Name        string
	Description string
	// Token is the unguessable part of the webhook's URL.
	Token      string
	AuthType   string
	AuthHeader string
	// Secret is sealed with the master key; webhooks from Git name a
	// generic credential and its key instead.
	Secret             string
	SecretCredentialID *string
	SecretKey          string
	Filters            []WebhookFilter
	Options            map[string]string
	Enabled            bool
	Origin             Origin
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// WebhookFilter is a condition a request must meet (TRG-W4). Exactly one
// of Equals, NotEquals, Matches and Exists is set.
type WebhookFilter struct {
	Value     string  `json:"value" yaml:"value"`
	Equals    *string `json:"equals,omitempty" yaml:"equals,omitempty"`
	NotEquals *string `json:"not_equals,omitempty" yaml:"not_equals,omitempty"`
	Matches   *string `json:"matches,omitempty" yaml:"matches,omitempty"`
	Exists    *bool   `json:"exists,omitempty" yaml:"exists,omitempty"`
}

// NewWebhook holds the fields for creating a webhook.
type NewWebhook struct {
	ID                 string // the sealed secret is bound to it
	ProjectID          string
	JobID              string
	Name               string
	Description        string
	Token              string
	AuthType           string
	AuthHeader         string
	Secret             string
	SecretCredentialID *string
	SecretKey          string
	Filters            []WebhookFilter
	Options            map[string]string
	Enabled            bool
	Origin             Origin
}

// Webhook delivery statuses.
const (
	DeliveryAccepted = "accepted"
	DeliveryFiltered = "filtered"
	DeliverySkipped  = "skipped"  // the job's concurrency policy
	DeliveryRejected = "rejected" // authentication or a disabled webhook
	DeliveryFailed   = "failed"   // the run couldn't be queued
)

// WebhookDelivery records one request.
type WebhookDelivery struct {
	ID          string
	WebhookID   string
	ReceivedAt  time.Time
	Status      string
	HTTPStatus  int
	ExecutionID string
	Message     string
}

// Chain rule statuses.
const (
	ChainOnSucceeded = "succeeded"
	ChainOnFailed    = "failed"
	ChainOnAny       = "any"
)

// ChainRule runs a job when another finishes (sdd/triggers.md#job-chaining).
type ChainRule struct {
	ID        string
	ProjectID string
	Name      string
	FromJobID string
	ToJobID   string
	On        string
	Options   map[string]string
	Enabled   bool
	Origin    Origin
	CreatedAt time.Time
	UpdatedAt time.Time
}

// NewChainRule holds the fields for creating a chain rule.
type NewChainRule struct {
	ProjectID string
	Name      string
	FromJobID string
	ToJobID   string
	On        string
	Options   map[string]string
	Enabled   bool
	Origin    Origin
}

// TriggerQueries manages schedules, webhooks and chain rules.
type TriggerQueries interface {
	CreateSchedule(ctx context.Context, s NewSchedule) (Schedule, error)
	GetSchedule(ctx context.Context, id string) (Schedule, error)
	GetScheduleByName(ctx context.Context, projectID, name string) (Schedule, error)
	ListSchedules(ctx context.Context, projectID string) ([]Schedule, error)
	ListSchedulesByJob(ctx context.Context, jobID string) ([]Schedule, error)
	ListSchedulesByOrigin(ctx context.Context, repositoryID string) ([]Schedule, error)
	// UpdateSchedule saves everything but ID, ProjectID, Name and LastFireAt.
	UpdateSchedule(ctx context.Context, s Schedule) (Schedule, error)
	DeleteSchedule(ctx context.Context, id string) error
	// ListDueSchedules lists enabled schedules due at now.
	ListDueSchedules(ctx context.Context, now time.Time) ([]Schedule, error)
	// AdvanceSchedule moves a schedule from fire time prev to next and
	// records fired as its last fire; false if another server already did.
	AdvanceSchedule(ctx context.Context, id string, prev time.Time, next *time.Time, fired time.Time) (bool, error)
	CreateScheduleEvent(ctx context.Context, e ScheduleEvent) error
	ListScheduleEvents(ctx context.Context, scheduleID string, limit int) ([]ScheduleEvent, error)

	CreateWebhook(ctx context.Context, w NewWebhook) (Webhook, error)
	GetWebhook(ctx context.Context, id string) (Webhook, error)
	GetWebhookByToken(ctx context.Context, token string) (Webhook, error)
	GetWebhookByName(ctx context.Context, projectID, name string) (Webhook, error)
	ListWebhooks(ctx context.Context, projectID string) ([]Webhook, error)
	ListWebhooksByJob(ctx context.Context, jobID string) ([]Webhook, error)
	// ListAllWebhooks lists every project's webhooks.
	ListAllWebhooks(ctx context.Context) ([]Webhook, error)
	ListWebhooksByOrigin(ctx context.Context, repositoryID string) ([]Webhook, error)
	// UpdateWebhook saves everything but ID, ProjectID, Name and Token.
	UpdateWebhook(ctx context.Context, w Webhook) (Webhook, error)
	DeleteWebhook(ctx context.Context, id string) error
	// RecordWebhookDelivery stores a delivery and keeps the newest keep.
	RecordWebhookDelivery(ctx context.Context, d WebhookDelivery, keep int) error
	ListWebhookDeliveries(ctx context.Context, webhookID string, limit int) ([]WebhookDelivery, error)

	CreateChainRule(ctx context.Context, r NewChainRule) (ChainRule, error)
	GetChainRule(ctx context.Context, id string) (ChainRule, error)
	GetChainRuleByName(ctx context.Context, projectID, name string) (ChainRule, error)
	ListChainRules(ctx context.Context, projectID string) ([]ChainRule, error)
	ListChainRulesFrom(ctx context.Context, jobID string) ([]ChainRule, error)
	ListChainRulesTo(ctx context.Context, jobID string) ([]ChainRule, error)
	ListChainRulesByOrigin(ctx context.Context, repositoryID string) ([]ChainRule, error)
	// UpdateChainRule saves everything but ID, ProjectID and Name.
	UpdateChainRule(ctx context.Context, r ChainRule) (ChainRule, error)
	DeleteChainRule(ctx context.Context, id string) error
}
