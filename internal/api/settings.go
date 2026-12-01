package api

import (
	"context"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/service"
)

func toSSOSettings(v service.SSOView) apigen.SSOSettings {
	scopes := v.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return apigen.SSOSettings{Enabled: v.Enabled, Issuer: v.Issuer, ClientId: v.ClientID, ClientSecretSet: v.ClientSecretSet,
		DisplayName: v.DisplayName, Scopes: scopes, UsernameClaim: v.UsernameClaim, GroupsClaim: v.GroupsClaim,
		LocalLogin: v.LocalLogin, RedirectUrl: optional(v.RedirectURL)}
}

func fromSSORequest(b apigen.UpdateSSOSettingsRequest) service.SSOInput {
	d := service.DefaultSSOSettings()
	in := service.SSOInput{SSOSettings: service.SSOSettings{
		Enabled: b.Enabled, Issuer: deref(b.Issuer), ClientID: deref(b.ClientId), DisplayName: deref(b.DisplayName),
		Scopes: d.Scopes, UsernameClaim: d.UsernameClaim, GroupsClaim: d.GroupsClaim, LocalLogin: true,
	}, ClientSecret: b.ClientSecret}
	if b.Scopes != nil {
		in.Scopes = *b.Scopes
	}
	if b.UsernameClaim != nil {
		in.UsernameClaim = *b.UsernameClaim
	}
	if b.GroupsClaim != nil {
		in.GroupsClaim = *b.GroupsClaim
	}
	if b.LocalLogin != nil {
		in.LocalLogin = *b.LocalLogin
	}
	return in
}

func (h *handlers) GetSSOSettings(ctx context.Context, _ apigen.GetSSOSettingsRequestObject) (apigen.GetSSOSettingsResponseObject, error) {
	v, err := h.svc.GetSSO(ctx)
	if err != nil {
		return nil, err
	}
	return apigen.GetSSOSettings200JSONResponse(toSSOSettings(v)), nil
}

func (h *handlers) UpdateSSOSettings(ctx context.Context, req apigen.UpdateSSOSettingsRequestObject) (apigen.UpdateSSOSettingsResponseObject, error) {
	v, err := h.svc.UpdateSSO(ctx, fromSSORequest(*req.Body))
	if err != nil {
		return nil, err
	}
	return apigen.UpdateSSOSettings200JSONResponse(toSSOSettings(v)), nil
}

func (h *handlers) TestSSOSettings(ctx context.Context, req apigen.TestSSOSettingsRequestObject) (apigen.TestSSOSettingsResponseObject, error) {
	if err := h.svc.TestSSO(ctx, fromSSORequest(*req.Body)); err != nil {
		return nil, err
	}
	return apigen.TestSSOSettings204Response{}, nil
}

func (h *handlers) GetRetentionSettings(ctx context.Context, _ apigen.GetRetentionSettingsRequestObject) (apigen.GetRetentionSettingsResponseObject, error) {
	r, err := h.svc.GetRetention(ctx)
	if err != nil {
		return nil, err
	}
	return apigen.GetRetentionSettings200JSONResponse{ExecutionDays: r.ExecutionDays, ExecutionsPerJob: r.ExecutionsPerJob}, nil
}

func (h *handlers) UpdateRetentionSettings(ctx context.Context, req apigen.UpdateRetentionSettingsRequestObject) (apigen.UpdateRetentionSettingsResponseObject, error) {
	r := service.RetentionSettings{ExecutionDays: req.Body.ExecutionDays, ExecutionsPerJob: req.Body.ExecutionsPerJob}
	if err := h.svc.SetRetention(ctx, r); err != nil {
		return nil, err
	}
	return apigen.UpdateRetentionSettings200JSONResponse(*req.Body), nil
}
