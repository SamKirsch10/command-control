// Package api implements the REST API (sdd/interfaces.md) on top of the
// interfaces oapi-codegen generates from api/openapi.yaml (D-031). Handlers
// are thin: they convert types and delegate to internal/service, which does
// all validation and authorization.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"gopkg.in/yaml.v3"

	"github.com/samkirsch10/command-control/api"
	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/service"
)

// BasePath prefixes every API route.
const BasePath = "/api/v1"

// maxBodyBytes caps request bodies.
const maxBodyBytes = 1 << 20

// Handler serves the API under BasePath. It expects auth.Authenticator's
// middleware to have run, so the principal is in the request context.
func Handler(svc *service.Service, authn *auth.Authenticator, logger *slog.Logger) (http.Handler, error) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	spec, err := specJSON()
	if err != nil {
		return nil, err
	}
	h := &handlers{svc: svc, authn: authn}
	strict := apigen.NewStrictHandlerWithOptions(h, nil, apigen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			writeRequestError(w, logger, err)
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			writeError(w, logger, err)
		},
	})

	mux := http.NewServeMux()
	apigen.HandlerWithOptions(strict, apigen.StdHTTPServerOptions{
		BaseURL:    BasePath,
		BaseRouter: mux,
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			writeRequestError(w, logger, err)
		},
	})
	mux.HandleFunc("GET "+BasePath+"/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(api.OpenAPIYAML)
	})
	mux.HandleFunc("GET "+BasePath+"/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(spec)
	})
	mux.HandleFunc(BasePath+"/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, logger, &service.Error{Kind: service.KindNotFound, Code: "not_found", Message: "no such endpoint"})
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, r)))
	}), nil
}

// requestKey stores the *http.Request in the context, for the few handlers
// that need cookies (strict handlers only receive the context).
type requestKey struct{}

func requestFrom(ctx context.Context) *http.Request {
	r, _ := ctx.Value(requestKey{}).(*http.Request)
	return r
}

var statusByKind = map[service.Kind]int{
	service.KindInternal:        http.StatusInternalServerError,
	service.KindValidation:      http.StatusBadRequest,
	service.KindUnauthenticated: http.StatusUnauthorized,
	service.KindForbidden:       http.StatusForbidden,
	service.KindNotFound:        http.StatusNotFound,
	service.KindConflict:        http.StatusConflict,
	service.KindRateLimited:     http.StatusTooManyRequests,
}

// writeRequestError preserves http.MaxBytesError and otherwise reports a
// validation bad_request error.
func writeRequestError(w http.ResponseWriter, logger *slog.Logger, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, logger, err)
		return
	}
	writeError(w, logger, &service.Error{Kind: service.KindValidation, Code: "bad_request", Message: err.Error()})
}

// writeError writes the D-053 error envelope.
func writeError(w http.ResponseWriter, logger *slog.Logger, err error) {
	e := service.AsError(err)
	status := statusByKind[e.Kind]
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		e = &service.Error{Kind: service.KindValidation, Code: "body_too_large", Message: "request body too large"}
		status = http.StatusRequestEntityTooLarge
	}
	if e.Kind == service.KindInternal {
		logger.Error("API request failed", "error", err)
	}
	if e.Kind == service.KindUnauthenticated {
		w.Header().Set("WWW-Authenticate", `Bearer realm="command-control"`)
	}
	var body apigen.Error
	body.Error.Code, body.Error.Message = e.Code, e.Message
	if len(e.Details) > 0 {
		details := make([]struct {
			Field   string `json:"field"`
			Message string `json:"message"`
		}, len(e.Details))
		for i, d := range e.Details {
			details[i].Field, details[i].Message = d.Field, d.Message
		}
		body.Error.Details = &details
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func specJSON() ([]byte, error) {
	var doc any
	if err := yaml.Unmarshal(api.OpenAPIYAML, &doc); err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}
