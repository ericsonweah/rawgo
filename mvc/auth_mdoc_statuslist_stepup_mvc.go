package mvc

import (
	"context"
	"crypto"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/router"
)

type mvcMDOCContextKey struct{}

// WithMDOCResult attaches a verified ISO/IEC 18013-5 mso_mdoc presentation result to ctx.
func WithMDOCResult(ctx context.Context, res *auth.VerifiedMDOC) context.Context {
	if ctx == nil || res == nil {
		return ctx
	}
	return context.WithValue(ctx, mvcMDOCContextKey{}, res)
}

// MDOCResultFromContext retrieves the verified ISO/IEC 18013-5 mso_mdoc presentation result attached by RequireMDOCClaims.
func MDOCResultFromContext(ctx context.Context) (*auth.VerifiedMDOC, bool) {
	if ctx == nil {
		return nil, false
	}
	res, ok := ctx.Value(mvcMDOCContextKey{}).(*auth.VerifiedMDOC)
	return res, ok && res != nil
}

// StepUpTokenFromContext retrieves the verified RFC 9470 StepUpTokenInfo attached by RequireStepUpAuth.
func StepUpTokenFromContext(ctx context.Context) (*auth.StepUpTokenInfo, bool) {
	return auth.StepUpTokenFromContext(ctx)
}

// RequireStepUpAuth returns router middleware enforcing RFC 9470 OAuth 2.0 Step-Up Authentication
// (`acr_values` + `max_age`) against app.OAuth2Server (supporting both Bearer and DPoP sender-constrained tokens).
// When the presented token's ACR or AuthTime is insufficient, responds HTTP 401 with
// `WWW-Authenticate: Bearer error="insufficient_user_authentication", acr_values="...", max_age=...`.
func (app *App) RequireStepUpAuth(policy auth.StepUpPolicy) router.Middleware {
	return func(next http.Handler) http.Handler {
		if app == nil || app.OAuth2Server == nil {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = rawhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth2_unavailable"})
			})
		}
		return auth.StepUpAuthMiddleware(app.OAuth2Server, policy, next)
	}
}

// RegisterCredentialStatusList creates and registers an IETF `statuslist+jwt` compressed bitstring
// (`bits` = 1 for valid/invalid or 2 for valid/invalid/suspended) served at `GET /oauth/statuslist/:id`.
func (app *App) RegisterCredentialStatusList(id string, size int, bits int) (*auth.StatusList, string, error) {
	if app == nil || app.OAuth2Server == nil {
		return nil, "", errors.New("mvc/auth: OAuth2Server unavailable")
	}
	return app.OAuth2Server.RegisterStatusList(id, size, bits)
}

// UpdateCredentialStatus updates the credential status at idx (`auth.StatusValid`, `auth.StatusInvalid`,
// or `auth.StatusSuspended`) inside registered status list id.
func (app *App) UpdateCredentialStatus(id string, idx int, status uint8) error {
	if app == nil || app.OAuth2Server == nil {
		return errors.New("mvc/auth: OAuth2Server unavailable")
	}
	return app.OAuth2Server.UpdateCredentialStatus(id, idx, status)
}

// IssueMDOC issues an ISO/IEC 18013-5 mso_mdoc credential signed by opts.IssuerSigner (defaulting to
// app's deterministic ES256 credential signing key when nil so app.OAuth2Server trusts it automatically).
func (app *App) IssueMDOC(opts auth.MDOCIssueOptions) (*auth.MDOCDocument, string, error) {
	if opts.IssuerSigner == nil && app != nil && app.oauthCredSigKey != nil {
		opts.IssuerSigner = app.oauthCredSigKey
		if strings.TrimSpace(opts.KeyID) == "" {
			opts.KeyID = "mvc-vci-sig-es256"
		}
	}
	return auth.IssueMDOC(opts)
}

// VerifyMDOCPresentation verifies an ISO/IEC 18013-5 DeviceResponse presentation (`vp_token`) against
// opts.TrustedIssuerKeys / TrustedIssuerJWKs (defaulting to app.OAuth2Server's JWKS and StatusListResolver).
func (app *App) VerifyMDOCPresentation(vpTokenB64 string, opts auth.MDOCVerifyOptions) (*auth.VerifiedMDOC, error) {
	if app == nil || app.OAuth2Server == nil {
		return nil, errors.New("mvc/auth: OAuth2Server unavailable")
	}
	if len(opts.TrustedIssuerKeys) == 0 && len(opts.TrustedIssuerJWKs) == 0 {
		opts.TrustedIssuerJWKs = app.OAuth2Server.JWKS().Keys
		if app.oauthCredSigKey != nil {
			opts.TrustedIssuerKeys = []crypto.PublicKey{&app.oauthCredSigKey.PublicKey}
		}
	}
	if opts.StatusListResolver == nil {
		opts.StatusListResolver = app.OAuth2Server.StatusListResolver()
	}
	return auth.VerifyMDOCPresentation(vpTokenB64, opts)
}

// RequireMDOCClaims returns router middleware verifying an ISO/IEC 18013-5 `mso_mdoc` DeviceResponse
// carried in headerName (default `"X-MDOC-Presentation"`), enforcing that every element in requiredElements
// is selectively disclosed under namespace (default `auth.MDOCDefaultNamespaceMDL`), and attaching
// *auth.VerifiedMDOC to r.Context() (retrievable via MDOCResultFromContext).
func (app *App) RequireMDOCClaims(headerName string, opts auth.MDOCVerifyOptions, namespace string, requiredElements ...string) router.Middleware {
	hdr := strings.TrimSpace(headerName)
	if hdr == "" {
		hdr = "X-MDOC-Presentation"
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = auth.MDOCDefaultNamespaceMDL
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if app == nil || app.OAuth2Server == nil {
				_ = rawhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth2_unavailable"})
				return
			}
			raw := strings.TrimSpace(r.Header.Get(hdr))
			if raw == "" {
				_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{
					"error":             "invalid_token",
					"error_description": "missing mso_mdoc credential presentation",
				})
				return
			}
			verified, err := app.VerifyMDOCPresentation(raw, opts)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{
					"error":             "invalid_token",
					"error_description": err.Error(),
				})
				return
			}
			nsClaims := verified.NameSpaces[ns]
			for _, elem := range requiredElements {
				cleanElem := strings.TrimSpace(elem)
				if cleanElem == "" {
					continue
				}
				if nsClaims == nil {
					_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{
						"error":             "insufficient_scope",
						"error_description": fmt.Sprintf("mso_mdoc missing required namespace %q", ns),
					})
					return
				}
				if _, ok := nsClaims[cleanElem]; !ok {
					_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{
						"error":             "insufficient_scope",
						"error_description": fmt.Sprintf("mso_mdoc missing required disclosed element %s.%s", ns, cleanElem),
					})
					return
				}
			}
			next.ServeHTTP(w, r.WithContext(WithMDOCResult(r.Context(), verified)))
		})
	}
}
