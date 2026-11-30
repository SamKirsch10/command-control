package triggers

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/subst"
)

// Request is an incoming webhook request.
type Request struct {
	Header http.Header
	Query  url.Values
	Body   []byte

	parsed  bool
	payload any
	jsonErr error
}

// Authentic checks the request's signature or token against secret in
// constant time (TRG-W2). An HMAC signature is the hex SHA-256 HMAC of the
// body, optionally prefixed "sha256=" (GitHub, Gitea); a token is the
// header's value, optionally prefixed "Bearer " (GitLab's X-Gitlab-Token,
// Authorization).
func Authentic(authType, header string, r *Request, secret []byte) bool {
	got := strings.TrimSpace(r.Header.Get(header))
	if got == "" || len(secret) == 0 {
		return false
	}
	switch authType {
	case store.WebhookHMAC:
		sig, err := hex.DecodeString(strings.TrimPrefix(got, "sha256="))
		if err != nil {
			return false
		}
		mac := hmac.New(sha256.New, secret)
		mac.Write(r.Body)
		return hmac.Equal(sig, mac.Sum(nil))
	case store.WebhookToken:
		got = strings.TrimPrefix(got, "Bearer ")
		return subtle.ConstantTimeCompare([]byte(got), secret) == 1
	}
	return false
}

// Payload returns the request's JSON body. A form-encoded body with a
// payload field (GitHub's other format) is read from that field.
func (r *Request) Payload() (any, error) {
	if r.parsed {
		return r.payload, r.jsonErr
	}
	r.parsed = true
	body := r.Body
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "application/x-www-form-urlencoded" {
		if form, err := url.ParseQuery(string(body)); err == nil && form.Has("payload") {
			body = []byte(form.Get("payload"))
		}
	}
	if len(bytes.TrimSpace(body)) == 0 {
		r.jsonErr = fmt.Errorf("the request has no body")
		return nil, r.jsonErr
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&r.payload); err != nil {
		r.jsonErr = fmt.Errorf("the body isn't JSON")
	}
	return r.payload, r.jsonErr
}

// Resolve resolves ${payload.…}, ${header.…} and ${query.…} (TRG-W3).
func (r *Request) Resolve(ref subst.Ref) (string, error) {
	fail := func(reason string) (string, error) { return "", &subst.ErrUnresolved{Ref: ref, Reason: reason} }
	switch ref.Namespace {
	case "header":
		if vals := r.Header.Values(ref.Path); len(vals) > 0 {
			return strings.Join(vals, ","), nil
		}
		return fail("the request has no " + ref.Path + " header")
	case "query":
		if r.Query.Has(ref.Path) {
			return strings.Join(r.Query[ref.Path], ","), nil
		}
		return fail("the request has no query parameter " + ref.Path)
	case "payload":
		p, err := r.Payload()
		if err != nil {
			return fail(err.Error())
		}
		v, ok := lookup(p, ref.Path)
		if !ok {
			return fail("the payload has no " + ref.Path)
		}
		return render(v), nil
	}
	return fail("not available in webhooks")
}

// lookup follows a dotted path (keys and array indexes) into a JSON value.
func lookup(v any, path string) (any, bool) {
	if path == "" {
		return v, true
	}
	for _, part := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			e, ok := x[part]
			if !ok {
				return nil, false
			}
			v = e
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}

// render writes scalars as text and anything else as compact JSON; null
// is empty.
func render(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Match reports whether a request passes every filter (TRG-W4), and if not,
// which failed.
func Match(filters []store.WebhookFilter, r *Request) (bool, string) {
	for i, f := range filters {
		v, err := subst.Expand(f.Value, false, r.Resolve)
		found := err == nil
		var ok bool
		var want string
		switch {
		case f.Equals != nil:
			ok, want = found && v == *f.Equals, "equals "+strconv.Quote(*f.Equals)
		case f.NotEquals != nil:
			ok, want = !found || v != *f.NotEquals, "not_equals "+strconv.Quote(*f.NotEquals)
		case f.Matches != nil:
			re, rerr := regexp.Compile(*f.Matches)
			ok, want = found && rerr == nil && re.MatchString(v), "matches "+strconv.Quote(*f.Matches)
		case f.Exists != nil:
			ok, want = found == *f.Exists, "exists: "+strconv.FormatBool(*f.Exists)
		}
		if !ok {
			got := strconv.Quote(v)
			if !found {
				got = "absent"
			}
			return false, fmt.Sprintf("filter %d (%s %s) didn't pass: the value is %s", i+1, f.Value, want, got)
		}
	}
	return true, ""
}

// MapOptions expands option templates with resolve. An unresolved
// reference is an error naming the option.
func MapOptions(options map[string]string, resolve subst.Resolver) (map[string][]string, error) {
	out := make(map[string][]string, len(options))
	for _, k := range slices.Sorted(maps.Keys(options)) {
		v, err := subst.Expand(options[k], false, resolve)
		if err != nil {
			return nil, fmt.Errorf("option %s: %w", k, err)
		}
		out[k] = []string{v}
	}
	return out, nil
}
