// Package triggers defines schedules, webhooks and chain rules as they are
// written in YAML, the API and the UI (sdd/triggers.md), and evaluates
// webhook requests against them.
package triggers

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/cron"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/subst"
)

// Resource kinds (D-045).
const (
	KindSchedule  = "Schedule"
	KindWebhook   = "Webhook"
	KindChainRule = "ChainRule"
)

// Problem is a validation problem at a field path.
type Problem struct{ Path, Message string }

type problems []Problem

func (p *problems) add(path, format string, args ...any) {
	*p = append(*p, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
}

// Defaults.
const (
	DefaultTimezone     = "UTC"
	DefaultMisfireGrace = time.Hour
	// MaxChainDepth bounds a chain at run time (TRG-C3).
	MaxChainDepth = 10
)

// ScheduleSpec runs a job on a cron schedule (TRG-S1).
type ScheduleSpec struct {
	Job      string            `json:"job" yaml:"job"`
	Cron     string            `json:"cron" yaml:"cron"`
	Timezone string            `json:"timezone,omitempty" yaml:"timezone,omitempty"`
	Options  map[string]string `json:"options,omitempty" yaml:"options,omitempty"`
	// Enabled defaults to true.
	Enabled      *bool         `json:"enabled,omitempty" yaml:"enabled,omitempty"`
	Misfire      string        `json:"misfire,omitempty" yaml:"misfire,omitempty"`
	MisfireGrace jobs.Duration `json:"misfire_grace,omitempty" yaml:"misfire_grace,omitempty"`
}

// Normalize fills defaults.
func (s *ScheduleSpec) Normalize() {
	s.Cron = strings.Join(strings.Fields(s.Cron), " ")
	if s.Timezone == "" {
		s.Timezone = DefaultTimezone
	}
	if s.Misfire == "" {
		s.Misfire = store.MisfireSkip
	}
	if s.MisfireGrace == 0 {
		s.MisfireGrace = jobs.Duration(DefaultMisfireGrace)
	}
	if s.Enabled == nil {
		s.Enabled = ptr(true)
	}
}

// Validate checks the schedule on its own; the service checks the job and
// its options.
func (s ScheduleSpec) Validate(path string) []Problem {
	var p problems
	if s.Job == "" {
		p.add(path+".job", "required")
	}
	if _, err := cron.Parse(s.Cron); err != nil {
		p.add(path+".cron", "%v", err)
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil || s.Timezone == "Local" {
		p.add(path+".timezone", "must be an IANA time zone, such as UTC or Europe/Berlin")
	}
	if s.Misfire != store.MisfireSkip && s.Misfire != store.MisfireRunOnce {
		p.add(path+".misfire", "must be skip or run-once")
	}
	if g := time.Duration(s.MisfireGrace); g < time.Minute || g > 7*24*time.Hour {
		p.add(path+".misfire_grace", "must be between 1m and 168h")
	}
	for _, k := range slices.Sorted(maps.Keys(s.Options)) {
		if len(subst.Refs(s.Options[k])) > 0 {
			p.add(path+".options."+k, "schedules set fixed values; ${...} isn't available")
		}
	}
	return p
}

// Next returns the schedule's next fire times after t.
func (s ScheduleSpec) Next(after time.Time, n int) []time.Time {
	c, err := cron.Parse(s.Cron)
	if err != nil {
		return nil
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return nil
	}
	return c.NextN(after, loc, n)
}

// WebhookAuth says how a webhook request authenticates (TRG-W2).
type WebhookAuth struct {
	// Type is hmac-sha256 or token.
	Type string `json:"type" yaml:"type"`
	// Header carries the signature or token; see DefaultHeader.
	Header string `json:"header,omitempty" yaml:"header,omitempty"`
	// Credential names a generic credential holding the secret, and Key
	// its field (optional when it has one). Webhooks without one get a
	// generated secret.
	Credential string `json:"credential,omitempty" yaml:"credential,omitempty"`
	Key        string `json:"key,omitempty" yaml:"key,omitempty"`
}

// DefaultHeader is the header a webhook's auth type reads by default.
func DefaultHeader(authType string) string {
	if authType == store.WebhookToken {
		return "Authorization"
	}
	return "X-Hub-Signature-256"
}

// WebhookSpec runs a job when a request arrives (TRG-W1..W4).
type WebhookSpec struct {
	Job     string                `json:"job" yaml:"job"`
	Auth    WebhookAuth           `json:"auth" yaml:"auth"`
	Filters []store.WebhookFilter `json:"filters,omitempty" yaml:"filters,omitempty"`
	Options map[string]string     `json:"options,omitempty" yaml:"options,omitempty"`
	Enabled *bool                 `json:"enabled,omitempty" yaml:"enabled,omitempty"`
}

// Normalize fills defaults.
func (w *WebhookSpec) Normalize() {
	if w.Auth.Type == "" {
		w.Auth.Type = store.WebhookHMAC
	}
	if w.Auth.Header == "" {
		w.Auth.Header = DefaultHeader(w.Auth.Type)
	}
	w.Auth.Header = http.CanonicalHeaderKey(w.Auth.Header)
	if w.Enabled == nil {
		w.Enabled = ptr(true)
	}
}

var headerRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// webhookNamespaces are what webhook templates may use.
var webhookNamespaces = map[string]bool{"payload": true, "header": true, "query": true}

// Validate checks the webhook on its own; the service checks the job, its
// options and the credential.
func (w WebhookSpec) Validate(path string) []Problem {
	var p problems
	if w.Job == "" {
		p.add(path+".job", "required")
	}
	if w.Auth.Type != store.WebhookHMAC && w.Auth.Type != store.WebhookToken {
		p.add(path+".auth.type", "must be hmac-sha256 or token")
	}
	if !headerRe.MatchString(w.Auth.Header) {
		p.add(path+".auth.header", "must be a header name, such as X-Hub-Signature-256")
	}
	if w.Auth.Key != "" && w.Auth.Credential == "" {
		p.add(path+".auth.key", "only used with credential")
	}
	if len(w.Filters) > 20 {
		p.add(path+".filters", "at most 20 filters")
	}
	for i, f := range w.Filters {
		fp := fmt.Sprintf("%s.filters[%d]", path, i)
		n := 0
		for _, set := range []bool{f.Equals != nil, f.NotEquals != nil, f.Matches != nil, f.Exists != nil} {
			if set {
				n++
			}
		}
		if n != 1 {
			p.add(fp, "set exactly one of equals, not_equals, matches and exists")
		}
		if f.Matches != nil {
			if _, err := regexp.Compile(*f.Matches); err != nil {
				p.add(fp+".matches", "invalid regular expression: %v", err)
			}
		}
		if len(subst.Refs(f.Value)) == 0 {
			p.add(fp+".value", "must reference the request, such as ${payload.ref} or ${header.X-GitHub-Event}")
		}
		checkNamespaces(&p, fp+".value", f.Value, webhookNamespaces, "webhooks can use ${payload.…}, ${header.…} and ${query.…}")
	}
	for _, k := range slices.Sorted(maps.Keys(w.Options)) {
		checkNamespaces(&p, path+".options."+k, w.Options[k], webhookNamespaces, "webhooks can use ${payload.…}, ${header.…} and ${query.…}")
	}
	return p
}

// ChainRuleSpec runs job To when job From finishes (TRG-C1).
type ChainRuleSpec struct {
	From    string            `json:"from" yaml:"from"`
	To      string            `json:"to" yaml:"to"`
	On      string            `json:"on,omitempty" yaml:"on,omitempty"`
	Options map[string]string `json:"options,omitempty" yaml:"options,omitempty"`
	Enabled *bool             `json:"enabled,omitempty" yaml:"enabled,omitempty"`
}

// Normalize fills defaults.
func (c *ChainRuleSpec) Normalize() {
	if c.On == "" {
		c.On = store.ChainOnSucceeded
	}
	if c.Enabled == nil {
		c.Enabled = ptr(true)
	}
}

// ParentExecutionFields are the ${parent.execution.*} fields.
var ParentExecutionFields = map[string]bool{"id": true, "job": true, "status": true, "trigger": true, "user": true}

// Validate checks the rule on its own and returns the parent options and
// outputs its templates use, for the service to check against the jobs.
func (c ChainRuleSpec) Validate(path string) (probs []Problem, options, outputs map[string]bool) {
	var p problems
	options, outputs = map[string]bool{}, map[string]bool{}
	if c.From == "" {
		p.add(path+".from", "required")
	}
	if c.To == "" {
		p.add(path+".to", "required")
	}
	if c.On != store.ChainOnSucceeded && c.On != store.ChainOnFailed && c.On != store.ChainOnAny {
		p.add(path+".on", "must be succeeded, failed or any")
	}
	for _, k := range slices.Sorted(maps.Keys(c.Options)) {
		fp := path + ".options." + k
		v := c.Options[k]
		checkNamespaces(&p, fp, v, map[string]bool{"parent": true}, "chain rules can use ${parent.option.…}, ${parent.outputs.…} and ${parent.execution.…}")
		for _, r := range subst.Refs(v) {
			if r.Namespace != "parent" {
				continue
			}
			kind, rest, _ := strings.Cut(r.Path, ".")
			switch {
			case kind == "option" && rest != "":
				options[rest] = true
			case kind == "outputs" && rest != "":
				outputs[rest] = true
			case kind == "execution" && ParentExecutionFields[rest]:
			default:
				p.add(fp, "%s: use parent.option.<name>, parent.outputs.<key> or parent.execution.(id|job|status|trigger|user)", r.Text)
			}
		}
	}
	return p, options, outputs
}

// Fires reports whether a rule for on fires for a parent status. Canceled
// executions start nothing; lost ones count as failed.
func Fires(on, status string) bool {
	failed := status == store.ExecFailed || status == store.ExecLost || status == store.ExecTimedOut
	switch on {
	case store.ChainOnSucceeded:
		return status == store.ExecSucceeded
	case store.ChainOnFailed:
		return failed
	case store.ChainOnAny:
		return status == store.ExecSucceeded || failed
	}
	return false
}

func checkNamespaces(p *problems, path, text string, allowed map[string]bool, hint string) {
	for _, r := range subst.Refs(text) {
		if !allowed[r.Namespace] {
			p.add(path, "%s: %s", r.Text, hint)
		} else if r.Path == "" {
			p.add(path, "%s: name a field", r.Text)
		}
	}
}

func ptr[T any](v T) *T { return &v }
