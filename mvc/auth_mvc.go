package mvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
)

const sessionAuthPrincipalKey = "_auth_principal"

// MVCSessionBridge adapts rawgo-session (*session.Manager) to rawgo-auth's auth.SessionBridge
// interface without coupling the two standalone primitives directly.
type MVCSessionBridge struct {
	Sessions *session.Manager
}

// NewMVCSessionBridge creates an MVCSessionBridge backed by mgr.
func NewMVCSessionBridge(mgr *session.Manager) *MVCSessionBridge {
	return &MVCSessionBridge{Sessions: mgr}
}

// LoadPrincipal loads the serialized *auth.Principal from the active rawgo-session.
func (b *MVCSessionBridge) LoadPrincipal(r *http.Request) (*auth.Principal, error) {
	if r == nil {
		return nil, auth.ErrUnauthenticated
	}
	sess := session.FromContext(r.Context())
	if sess == nil && b.Sessions != nil {
		var err error
		sess, err = b.Sessions.LoadRequest(r)
		if err != nil || sess == nil {
			return nil, auth.ErrUnauthenticated
		}
	}
	if sess == nil {
		return nil, auth.ErrUnauthenticated
	}
	raw := sess.Get(sessionAuthPrincipalKey)
	if raw == "" {
		return nil, auth.ErrUnauthenticated
	}
	var p auth.Principal
	if err := json.Unmarshal([]byte(raw), &p); err != nil || p.AccountID == "" {
		return nil, auth.ErrUnauthenticated
	}
	p.SessionID = sess.ID()
	if !sess.AuthTime().IsZero() && p.StepUpAt.IsZero() {
		p.StepUpAt = sess.AuthTime()
	}
	return &p, nil
}

// EstablishSession rotates the active rawgo-session ID (preventing session fixation while
// preserving pre-login flash/cart state and original AbsoluteLifetime), binds the AccountID,
// stamps LastAuthAt, and persists the *auth.Principal inside the session.
func (b *MVCSessionBridge) EstablishSession(_ http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if r == nil || p == nil || p.AccountID == "" {
		return auth.ErrUnauthenticated
	}
	sess := session.FromContext(r.Context())
	if sess == nil && b.Sessions != nil {
		var err error
		sess, err = b.Sessions.LoadRequest(r)
		if err != nil {
			return err
		}
	}
	if sess == nil {
		return auth.ErrStoreUnavailable
	}
	if err := sess.Regenerate(r.Context()); err != nil {
		return err
	}
	sess.SetUserID(p.AccountID)
	sess.MarkAuthenticatedNow()

	cp := p.Clone()
	cp.SessionID = sess.ID()
	encoded, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	sess.Set(sessionAuthPrincipalKey, string(encoded))
	return nil
}

// DestroySession destroys the active rawgo-session in the backing store and clears the cookie.
func (b *MVCSessionBridge) DestroySession(_ http.ResponseWriter, r *http.Request) error {
	if r == nil {
		return nil
	}
	sess := session.FromContext(r.Context())
	if sess == nil {
		return nil
	}
	return sess.Destroy(r.Context())
}

// AuthPrincipal retrieves the active *auth.Principal from r.Context().
func (app *App) AuthPrincipal(r *http.Request) (*auth.Principal, bool) {
	if r == nil {
		return nil, false
	}
	return auth.PrincipalFromContext(r.Context())
}

// RegisterAccount registers a new Account via app.Auth.
func (app *App) RegisterAccount(ctx context.Context, in auth.RegisterInput) (*auth.RegisterResult, error) {
	return app.Auth.Register(ctx, in)
}

// LoginWithPassword authenticates credentials via app.Auth and, when Stage == StageAuthenticated,
// rotates the active rawgo-session and binds the Principal.
func (app *App) LoginWithPassword(w http.ResponseWriter, r *http.Request, in auth.LoginInput) (*auth.LoginResult, error) {
	if in.ClientIP == "" && r != nil {
		in.ClientIP = auth.ExtractClientIP(r, false)
	}
	if in.UserAgent == "" && r != nil {
		in.UserAgent = r.UserAgent()
	}
	res, err := app.Auth.AuthenticatePassword(r.Context(), in)
	if err != nil {
		return nil, err
	}
	if res.Stage == auth.StageAuthenticated && res.Principal != nil && app.AuthBridge != nil {
		if err := app.AuthBridge.EstablishSession(w, r, res.Principal); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// CompleteMFALogin verifies a second factor on a pending MFA ticket and establishes the AAL2 session.
func (app *App) CompleteMFALogin(w http.ResponseWriter, r *http.Request, ticket, code string, rememberMe bool) (*auth.LoginResult, error) {
	clientIP := ""
	ua := ""
	if r != nil {
		clientIP = auth.ExtractClientIP(r, false)
		ua = r.UserAgent()
	}
	res, err := app.Auth.VerifyMFALogin(r.Context(), ticket, code, clientIP, ua, rememberMe)
	if err != nil {
		return nil, err
	}
	if res.Stage == auth.StageAuthenticated && res.Principal != nil && app.AuthBridge != nil {
		if err := app.AuthBridge.EstablishSession(w, r, res.Principal); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// LogoutAccount destroys the current session and optionally revokes all sessions across devices.
func (app *App) LogoutAccount(w http.ResponseWriter, r *http.Request, rememberToken string, allDevices bool) error {
	if allDevices {
		if p, ok := app.AuthPrincipal(r); ok && p != nil {
			_, _ = app.RevokeAllUserDevices(r.Context(), p.AccountID)
		}
	}
	return app.Auth.Logout(r.Context(), w, r, app.AuthBridge, rememberToken, allDevices)
}

// AuthMiddleware returns HTTP middleware that resolves an *auth.Principal (from Bearer API key,
// rawgo-session via MVCSessionBridge, or Remember-Me cookie) and synchronizes it with
// security.Principal in r.Context() for full MVC subsystem interoperability.
func (app *App) AuthMiddleware(verifyEpoch bool, loginRedirectURL string) func(http.Handler) http.Handler {
	base := auth.AuthenticateMiddleware(auth.MiddlewareOptions{
		Authenticator:      app.Auth,
		SessionBridge:      app.AuthBridge,
		VerifyAccountEpoch: verifyEpoch,
		LoginRedirectURL:   loginRedirectURL,
	})
	return func(next http.Handler) http.Handler {
		return base(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, ok := auth.PrincipalFromContext(r.Context()); ok && p != nil {
				sp := &security.Principal{
					ID:       p.AccountID,
					Username: p.Username,
					Email:    p.Email,
					Roles:    slices.Clone(p.Roles),
				}
				r = r.WithContext(security.WithPrincipal(r.Context(), sp))
			}
			next.ServeHTTP(w, r)
		}))
	}
}

// RequireAuth returns middleware requiring an authenticated *auth.Principal.
func (app *App) RequireAuth(loginRedirectURL string) func(http.Handler) http.Handler {
	return auth.RequireAuthMiddleware(loginRedirectURL)
}

// RequireMFA returns middleware requiring AssuranceAAL2 (MFA verified).
func (app *App) RequireMFA() func(http.Handler) http.Handler {
	return auth.RequireAAL2Middleware()
}

// RequireStepUp returns middleware requiring recent authentication within maxAge.
func (app *App) RequireStepUp(maxAge time.Duration) func(http.Handler) http.Handler {
	return auth.RequireStepUpMiddleware(maxAge, nil)
}

// BeginConditionalPasskeyLogin generates discoverable-credential WebAuthn request options wrapped with
// `mediation: "conditional"` for autofill-assisted Passkey Conditional UI (`<input autocomplete="username webauthn">`).
func (app *App) BeginConditionalPasskeyLogin(ctx context.Context, opts auth.PasskeyLoginOptions) (*auth.ConditionalPasskeyLoginOptionsJSON, error) {
	if app == nil || app.Auth == nil {
		return nil, auth.ErrStoreUnavailable
	}
	return app.Auth.BeginConditionalPasskeyLogin(ctx, opts)
}

// LoginWithPasskey verifies a WebAuthn assertion via app.Auth and establishes an authenticated
// rawgo-session (rotating the session ID to prevent fixation).
func (app *App) LoginWithPasskey(w http.ResponseWriter, r *http.Request, credentialJSON []byte, rememberMe bool) (*auth.LoginResult, error) {
	clientIP := ""
	ua := ""
	if r != nil {
		clientIP = auth.ExtractClientIP(r, false)
		ua = r.UserAgent()
	}
	res, err := app.Auth.FinishPasskeyLogin(r.Context(), credentialJSON, clientIP, ua, rememberMe)
	if err != nil {
		return nil, err
	}
	if res.Stage == auth.StageAuthenticated && res.Principal != nil && app.AuthBridge != nil {
		if err := app.AuthBridge.EstablishSession(w, r, res.Principal); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// LoginWithPasskeyWithExtensions verifies a WebAuthn assertion via app.Auth, establishes an authenticated
// rawgo-session, and returns both the LoginResult and any validated WebAuthn Level 3 `prf` extension output.
func (app *App) LoginWithPasskeyWithExtensions(w http.ResponseWriter, r *http.Request, credentialJSON []byte, rememberMe bool) (*auth.PasskeyLoginResult, error) {
	res, err := app.LoginWithPasskey(w, r, credentialJSON, rememberMe)
	if err != nil {
		return nil, err
	}
	return &auth.PasskeyLoginResult{
		Login: res,
		PRF:   res.PasskeyPRF.Clone(),
	}, nil
}

// CompleteOAuth2Callback completes a multi-provider OAuth 2.0 + PKCE SSO or account-linking callback
// and establishes a rawgo-session when Mode == "login".
func (app *App) CompleteOAuth2Callback(w http.ResponseWriter, r *http.Request, provider, state, code string) (*auth.OAuth2CallbackResult, error) {
	res, err := app.Auth.CompleteOAuth2Flow(r.Context(), provider, state, code)
	if err != nil {
		return nil, err
	}
	if res.Mode == "login" && res.LoginResult != nil && res.LoginResult.Principal != nil && app.AuthBridge != nil {
		if err := app.AuthBridge.EstablishSession(w, r, res.LoginResult.Principal); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// MountPasskeyAndOAuthRoutes binds turnkey WebAuthn Passkey and Multi-Provider OAuth 2.0 + PKCE SSO
// endpoints onto app.Router under prefix (default "/auth"), backed by app.Auth and app.AuthBridge.
func (app *App) MountPasskeyAndOAuthRoutes(prefix string) {
	if app == nil || app.Router == nil || app.Auth == nil {
		return
	}
	base := "/" + strings.Trim(prefix, "/")
	if base == "/" {
		base = "/auth"
	}
	mux := http.NewServeMux()
	app.Auth.MountPasskeyAndOAuthRoutes(mux, base, auth.HTTPAuthHandlerOptions{
		SessionBridge: app.AuthBridge,
	})
	delegate := func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
	}
	app.Router.Post(base+"/passkeys/register/options", delegate).Name("auth.passkeys.register.options")
	app.Router.Post(base+"/passkeys/register/verify", delegate).Name("auth.passkeys.register.verify")
	app.Router.Post(base+"/passkeys/login/options", delegate).Name("auth.passkeys.login.options")
	app.Router.Post(base+"/passkeys/login/conditional", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID         string `json:"tenant_id"`
			UserVerification string `json:"user_verification"`
			EnablePRF        bool   `json:"enable_prf"`
			PRFEvalFirst     string `json:"prf_eval_first"`
			PRFEvalSecond    string `json:"prf_eval_second"`
		}
		if r.ContentLength > 0 {
			_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req)
		}
		if r.URL.Query().Get("enable_prf") == "true" {
			req.EnablePRF = true
		}
		var prfFirst, prfSecond []byte
		if s := strings.TrimSpace(req.PRFEvalFirst); s != "" {
			var decErr error
			prfFirst, decErr = base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
			if decErr != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": auth.ErrWebAuthnPRFInvalid.Error()})
				return
			}
		}
		if s := strings.TrimSpace(req.PRFEvalSecond); s != "" {
			var decErr error
			prfSecond, decErr = base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
			if decErr != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": auth.ErrWebAuthnPRFInvalid.Error()})
				return
			}
		}
		condOpts, err := app.BeginConditionalPasskeyLogin(r.Context(), auth.PasskeyLoginOptions{
			TenantID:         req.TenantID,
			UserVerification: req.UserVerification,
			EnablePRF:        req.EnablePRF,
			PRFEvalFirst:     prfFirst,
			PRFEvalSecond:    prfSecond,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		_ = rawhttp.JSON(w, http.StatusOK, condOpts)
	}).Name("auth.passkeys.login.conditional")
	app.Router.Post(base+"/passkeys/login/verify", delegate).Name("auth.passkeys.login.verify")
	app.Router.Get(base+"/passkeys", delegate).Name("auth.passkeys.list")
	app.Router.Patch(base+"/passkeys/:credentialID", delegate).Name("auth.passkeys.rename")
	app.Router.Delete(base+"/passkeys/:credentialID", delegate).Name("auth.passkeys.delete")
	app.Router.Get(base+"/oauth/providers", delegate).Name("auth.oauth.providers")
	app.Router.Get(base+"/oauth/:provider/start", delegate).Name("auth.oauth.start")
	app.Router.Get(base+"/oauth/:provider/callback", delegate).Name("auth.oauth.callback")
	app.Router.Get(base+"/oauth/links", delegate).Name("auth.oauth.links")
	app.Router.Delete(base+"/oauth/links/:provider", delegate).Name("auth.oauth.unlink")
}


