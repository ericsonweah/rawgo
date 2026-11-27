package mvc

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/router"
)

// CreateCredentialOffer creates and registers an OpenID4VCI 1.0 Credential Offer (and `openid-credential-offer://` URI)
// on app.OAuth2Server, supporting pre-authorized_code + optional tx_code PIN verification, dc+sd-jwt & mso_mdoc formats,
// status list references, and optional deferred issuance.
func (app *App) CreateCredentialOffer(opts auth.CredentialOfferOptions) (*auth.CredentialOffer, string, error) {
	if app == nil || app.OAuth2Server == nil {
		return nil, "", errors.New("mvc/auth: OAuth2Server unavailable")
	}
	return app.OAuth2Server.CreateCredentialOffer(opts)
}

// CompleteDeferredCredential marks a deferred OpenID4VCI credential transaction ready for redemption
// at POST /oauth/vci/deferred_credential.
func (app *App) CompleteDeferredCredential(transactionID string, override *auth.ResolvedCredentialClaims) error {
	if app == nil || app.OAuth2Server == nil {
		return errors.New("mvc/auth: OAuth2Server unavailable")
	}
	return app.OAuth2Server.CompleteDeferredCredential(transactionID, override)
}

// MintSubjectTokenWithMayAct mints an OAuth 2.0 subject access token carrying an optional RFC 8693 §4.4
// `may_act` delegation authorization constraint (`{"sub": ..., "client_id": ...}`).
func (app *App) MintSubjectTokenWithMayAct(subject, clientID, scope string, mayAct map[string]any, ttl time.Duration) (string, error) {
	if app == nil || app.OAuth2Server == nil {
		return "", errors.New("mvc/auth: OAuth2Server unavailable")
	}
	return app.OAuth2Server.MintSubjectTokenWithMayAct(subject, clientID, scope, mayAct, ttl)
}

// ExchangeTokenRFC8693 executes standalone or programmatic RFC 8693 OAuth 2.0 Token Exchange
// enforcing `may_act`, nested `act` delegation provenance, live CAEP revocation status, and scope/audience downscoping.
func (app *App) ExchangeTokenRFC8693(req auth.TokenExchangeRequest, policy auth.TokenExchangePolicy) (*auth.TokenExchangeResult, error) {
	if app != nil && app.OAuth2Server != nil && policy.CAEPStateCache == nil {
		policy.CAEPStateCache = app.OAuth2Server.CAEPStateCache()
	}
	return auth.ExchangeToken(req, policy)
}

// PublishCAEPEvent publishes a signed RFC 8417 `secevent+jwt` OpenID CAEP 1.0 event onto app.OAuth2Server's
// Shared Signals Framework (SSF) stream hub and updates its attached real-time CAEPStateCache immediately.
func (app *App) PublishCAEPEvent(ctx context.Context, req auth.PublishCAEPEventRequest) (*auth.PublishedCAEPEvent, error) {
	if app == nil || app.OAuth2Server == nil || app.OAuth2Server.CAEPStreamHub() == nil {
		return nil, errors.New("mvc/auth: CAEPStreamHub unavailable")
	}
	return app.OAuth2Server.CAEPStreamHub().PublishCAEPEvent(ctx, req)
}

// RequireCAEPAuth returns router middleware enforcing real-time OpenID CAEP 1.0 Continuous Access Evaluation
// (`session-revoked`, `credential-change`, `device-compliance-change` -> HTTP 401 `caep_session_revoked`, and
// `assurance-level-change` downgrades -> HTTP 401 RFC 9470 `insufficient_user_authentication` step-up challenge)
// on top of app.OAuth2Server's Bearer/DPoP token verification.
func (app *App) RequireCAEPAuth(minPolicy auth.StepUpPolicy) router.Middleware {
	return func(next http.Handler) http.Handler {
		if app == nil || app.OAuth2Server == nil {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = rawhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth2_unavailable"})
			})
		}
		return auth.CAEPMiddleware(app.OAuth2Server.CAEPStateCache(), app.OAuth2Server, minPolicy, next)
	}
}
