package core

import (
	"context"
	"errors"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/session"
)

// CoreBatchAccessInput is the typed operation input for "core.access.batch_evaluate".
type CoreBatchAccessInput struct {
	Requests   []access.Request `json:"requests"`
	MaxWorkers int              `json:"max_workers,omitempty"`
}

// CoreFilterIDsInput is the typed operation input for "core.access.filter_ids".
type CoreFilterIDsInput struct {
	Subject      access.Subject `json:"subject"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resource_type"`
	ResourceIDs  []string       `json:"resource_ids"`
}

func (app *App) registerZeroTrustIdentityAndAccess() {
	if app == nil {
		return
	}

	// 1. RFC 8693 OAuth 2.0 Token Exchange endpoint (sender-constrained / token-authenticated, CSRF-delegated)
	if app.JWTService != nil && app.Router != nil {
		app.DelegateCSRFForPrefix("/_core/oauth/token")
		app.Router.Handle(http.MethodPost, "/_core/oauth/token", app.JWTService.TokenExchangeHandler()).Name("core.oauth.token_exchange")
	}

	// 2. Zero-boxing Typed Operations for RFC 8693 Token Exchange & Deduplicated Batch Authorization
	RegisterTypedOperation(app, "core.auth.token_exchange", func(ctx context.Context, a *App, req jwt.TokenExchangeRequest) (jwt.TokenExchangeResponse, error) {
		if a == nil || a.JWTService == nil {
			return jwt.TokenExchangeResponse{}, errors.New("core: JWTService unavailable")
		}
		return a.JWTService.ExchangeToken(ctx, req)
	})

	RegisterTypedOperation(app, "core.access.batch_evaluate", func(ctx context.Context, a *App, in CoreBatchAccessInput) ([]access.Decision, error) {
		if a == nil || a.Access == nil {
			return nil, errors.New("core: Access engine unavailable")
		}
		return a.Access.EvaluateBatchDeduplicated(ctx, in.Requests, in.MaxWorkers)
	})

	RegisterTypedOperation(app, "core.access.filter_ids", func(ctx context.Context, a *App, in CoreFilterIDsInput) ([]string, error) {
		if a == nil || a.Access == nil {
			return nil, errors.New("core: Access engine unavailable")
		}
		return a.Access.FilterAuthorizedIDs(ctx, in.Subject, in.Action, in.ResourceType, in.ResourceIDs)
	})
}

// RequireScopedStepUp returns an HTTP middleware enforcing an action-scoped MFA / WebAuthn
// StepUpRequirement (such as AssuranceAAL3, hardware-key AMR, /24 IP prefix binding, and
// optional single-use consumption) on sensitive MVC routes via app.Sessions.
func (app *App) RequireScopedStepUp(req session.StepUpRequirement, onChallenge ...func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler {
	if app == nil || app.Sessions == nil {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "Service Unavailable: session manager not initialized", http.StatusServiceUnavailable)
			})
		}
	}
	var ch func(http.ResponseWriter, *http.Request, error)
	if len(onChallenge) > 0 {
		ch = onChallenge[0]
	}
	return app.Sessions.RequireScopedStepUpMiddleware(req, ch)
}
