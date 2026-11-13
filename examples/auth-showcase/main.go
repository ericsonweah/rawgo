package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
)

// ShowcaseServer bundles rawgo-auth components into a standalone standard-library net/http application.
type ShowcaseServer struct {
	Authn  *auth.Authenticator
	Bridge *auth.SignedCookieSessionBridge
	Gate   *auth.Gate
	Inbox  *auth.MemoryChallengeInbox
	Mux    *http.ServeMux
}

// NewShowcaseServer constructs a standalone authentication showcase using only net/http and rawgo-auth.
func NewShowcaseServer(hasher *auth.PasswordHasher) (*ShowcaseServer, error) {
	if hasher == nil {
		hasher = auth.DefaultPasswordHasher()
	}
	inbox := auth.NewMemoryChallengeInbox()
	authn, err := auth.NewAuthenticator(auth.Config{
		Store:                    auth.NewMemoryStore(),
		Hasher:                   hasher,
		Deliverer:                inbox,
		EncryptionKey:            []byte("standalone-showcase-mfa-master-key-32b"),
		RequireEmailVerification: true,
		StepUpWindow:             10 * time.Minute,
		WebAuthn: auth.WebAuthnConfig{
			RPID:          "localhost",
			RPDisplayName: "RawGo Auth Showcase",
		},
		OAuth2Providers: []auth.OAuth2ProviderConfig{
			auth.GitHubOAuth2Preset("showcase-github-id", "showcase-github-secret", "http://localhost:8094/auth/oauth/github/callback"),
			auth.GoogleOAuth2Preset("showcase-google-id", "showcase-google-secret", "http://localhost:8094/auth/oauth/google/callback"),
		},
	})
	if err != nil {
		return nil, err
	}

	bridge := auth.NewSignedCookieSessionBridge([]byte("standalone-showcase-cookie-key-32b!"), 8*time.Hour, false)
	gate := auth.NewGate()
	gate.GrantRolePermissions("member", "projects.read")
	gate.GrantRolePermissions("admin", "projects.read", "projects.write", "audit.read")

	s := &ShowcaseServer{
		Authn:  authn,
		Bridge: bridge,
		Gate:   gate,
		Inbox:  inbox,
		Mux:    http.NewServeMux(),
	}
	s.registerRoutes()
	return s, nil
}

func (s *ShowcaseServer) Handler() http.Handler {
	return auth.AuthenticateMiddleware(auth.MiddlewareOptions{
		Authenticator:      s.Authn,
		SessionBridge:      s.Bridge,
		VerifyAccountEpoch: true,
		LoginRedirectURL:   "/login",
	})(s.Mux)
}

func (s *ShowcaseServer) registerRoutes() {
	s.Mux.HandleFunc("POST /register", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TenantID string   `json:"tenant_id"`
			Email    string   `json:"email"`
			Password string   `json:"password"`
			Roles    []string `json:"roles"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
			return
		}
		if len(body.Roles) == 0 {
			body.Roles = []string{"member"}
		}
		res, err := s.Authn.Register(r.Context(), auth.RegisterInput{
			TenantID: body.TenantID,
			Email:    body.Email,
			Password: body.Password,
			Roles:    body.Roles,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"account_id": res.Account.ID,
			"status":     res.Account.Status,
		})
	})

	s.Mux.HandleFunc("POST /verify-email", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		acct, err := s.Authn.VerifyEmail(r.Context(), body.Token)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"account_id":     acct.ID,
			"email_verified": acct.EmailVerified,
			"status":         acct.Status,
		})
	})

	s.Mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TenantID   string `json:"tenant_id"`
			Identifier string `json:"identifier"`
			Password   string `json:"password"`
			RememberMe bool   `json:"remember_me"`
			ReturnTo   string `json:"return_to"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
			return
		}
		returnURL, err := auth.ValidateReturnURL(body.ReturnTo)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := s.Authn.AuthenticatePassword(r.Context(), auth.LoginInput{
			TenantID:   body.TenantID,
			Identifier: body.Identifier,
			Password:   body.Password,
			ClientIP:   auth.ExtractClientIP(r, false),
			UserAgent:  r.UserAgent(),
			RememberMe: body.RememberMe,
		})
		if err != nil {
			status := http.StatusUnauthorized
			if errors.Is(err, auth.ErrRateLimited) {
				status = http.StatusTooManyRequests
			}
			writeJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		if res.Stage == auth.StageMFARequired {
			writeJSON(w, http.StatusAccepted, map[string]any{
				"stage":              res.Stage,
				"mfa_pending_ticket": res.MFAPendingTicket,
			})
			return
		}
		if err := s.Bridge.EstablishSession(w, r, res.Principal); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"stage":     res.Stage,
			"principal": res.Principal,
			"return_to": returnURL,
		})
	})

	s.Mux.HandleFunc("POST /login/mfa", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Ticket string `json:"mfa_pending_ticket"`
			Code   string `json:"code"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		res, err := s.Authn.VerifyMFALogin(r.Context(), body.Ticket, body.Code, auth.ExtractClientIP(r, false), r.UserAgent(), false)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
			return
		}
		_ = s.Bridge.EstablishSession(w, r, res.Principal)
		writeJSON(w, http.StatusOK, map[string]any{
			"stage":     res.Stage,
			"principal": res.Principal,
		})
	})

	s.Mux.Handle("POST /mfa/enroll", auth.RequireAuthMiddleware("")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := auth.MustPrincipalFromContext(r.Context())
		ticket, err := s.Authn.BeginMFAEnrollment(r.Context(), p.AccountID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, ticket)
	})))

	s.Mux.Handle("POST /mfa/confirm", auth.RequireAuthMiddleware("")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := auth.MustPrincipalFromContext(r.Context())
		var body struct {
			Code string `json:"code"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		codes, err := s.Authn.ConfirmMFAEnrollment(r.Context(), p.AccountID, body.Code)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		// Refresh session with bumped SecurityEpoch and AAL2 assurance
		acct, _ := s.Authn.Store().GetAccountByID(r.Context(), p.AccountID)
		elevated := auth.PrincipalFromAccount(acct, auth.MethodMFA, auth.AssuranceAAL2, time.Now().UTC())
		_ = s.Bridge.EstablishSession(w, r, elevated)
		writeJSON(w, http.StatusOK, map[string]any{
			"recovery_codes": codes,
		})
	})))

	s.Mux.Handle("POST /api/keys", auth.RequireAuthMiddleware("")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := auth.MustPrincipalFromContext(r.Context())
		var body struct {
			Name   string   `json:"name"`
			Scopes []string `json:"scopes"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		issued, err := s.Authn.IssueAPIKey(r.Context(), p.AccountID, body.Name, body.Scopes, 24*time.Hour)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, issued)
	})))

	s.Mux.Handle("GET /api/projects", s.Gate.RequirePermissionMiddleware("projects.read", func(r *http.Request) string {
		return r.URL.Query().Get("tenant_id")
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := auth.MustPrincipalFromContext(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{
			"account_id": p.AccountID,
			"tenant_id":  p.TenantID,
			"method":     p.Method,
			"projects":   []string{"rawgo-core", "rawgo-auth"},
		})
	})))

	s.Mux.Handle("GET /admin/audit", auth.RequireAAL2Middleware()(
		s.Gate.RequirePermissionMiddleware("audit.read", nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := auth.MustPrincipalFromContext(r.Context())
			writeJSON(w, http.StatusOK, map[string]any{
				"assurance": p.Assurance,
				"audit_ok":  true,
			})
		})),
	))

	s.Mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		_ = s.Authn.Logout(r.Context(), w, r, s.Bridge, "", false)
		writeJSON(w, http.StatusOK, map[string]any{"logged_out": true})
	})

	s.Authn.MountPasskeyAndOAuthRoutes(s.Mux, "/auth", auth.HTTPAuthHandlerOptions{
		SessionBridge: s.Bridge,
	})

	if _, thisFile, _, ok := runtime.Caller(0); ok {
		frontendAuthDir := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", "frontend", "auth"))
		s.Mux.Handle("GET /_frontend/auth/", http.StripPrefix("/_frontend/auth/", http.FileServer(http.Dir(frontendAuthDir))))
	}

	s.Mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>RawGo Auth Showcase — Passkeys & OAuth2 SSO</title></head>
<body>
  <main>
    <h1>Sign In</h1>
    <form id="login-form">
      <label for="identifier">Email</label>
      <input id="identifier" name="identifier" type="email" autocomplete="username webauthn" required>
      <label for="password">Password</label>
      <input id="password" name="password" type="password" autocomplete="current-password">
      <button type="submit">Sign In with Password</button>
    </form>
    <button type="button" id="passkey-signin-btn">Sign in with a passkey</button>
    <a href="/auth/oauth/github/start">Continue with GitHub</a>
  </main>
  <script type="module">
    import { PasskeyClient, detectPasskeyCapabilities } from '/_frontend/auth/index.js';
    window.__rawgoPasskeyClient = new PasskeyClient({ basePath: '/auth' });
    window.__rawgoPasskeyCapsPromise = detectPasskeyCapabilities();
  </script>
</body>
</html>`))
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func main() {
	srv, err := NewShowcaseServer(nil)
	if err != nil {
		log.Fatal(err)
	}
	addr := ":8094"
	if env := os.Getenv("PORT"); env != "" {
		addr = ":" + env
	}
	fmt.Printf("rawgo-auth standalone showcase listening on %s\n", addr)
	log.Fatal(http.ListenAndServe(addr, srv.Handler()))
}
