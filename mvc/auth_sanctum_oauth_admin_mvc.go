package mvc

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// AdminResourceAction defines a permission-gated, audited action on an AdminResourceSpec.
type AdminResourceAction struct {
	Name               string
	Label              string
	ConfirmDestructive bool
	RequiredPermission string
	Handler            func(ctx context.Context, app *App, record store.Record, input map[string]any) (any, error)
}

// AdminResourceSpec declares a Nova-like permission-scoped administrative resource over app.DB
// with explicit field allowlisting, tenant scoping, confirmation for destructive mutations, and
// fail-closed mandatory auditing.
type AdminResourceSpec struct {
	Slug               string
	Title              string
	Collection         string
	AllowedFields      []string
	ReadOnlyFields     []string
	SearchableFields   []string
	SortableFields     []string
	RequiredPermission string
	TenantScoped       bool
	ConfirmDelete      bool
	Actions            map[string]AdminResourceAction
}

// AdminResourceRegistry manages registered AdminResourceSpecs on mvc.App.
type AdminResourceRegistry struct {
	app       *App
	mu        sync.RWMutex
	resources map[string]AdminResourceSpec
}

// NewAdminResourceRegistry constructs an AdminResourceRegistry bound to app.
func NewAdminResourceRegistry(app *App) *AdminResourceRegistry {
	return &AdminResourceRegistry{
		app:       app,
		resources: make(map[string]AdminResourceSpec),
	}
}

// Register adds or updates an AdminResourceSpec keyed by Slug.
func (r *AdminResourceRegistry) Register(spec AdminResourceSpec) error {
	if r == nil {
		return errors.New("mvc/admin: nil AdminResourceRegistry")
	}
	slug := strings.ToLower(strings.TrimSpace(spec.Slug))
	if slug == "" {
		return errors.New("mvc/admin: resource slug is required")
	}
	spec.Slug = slug
	if strings.TrimSpace(spec.Collection) == "" {
		spec.Collection = slug
	}
	if strings.TrimSpace(spec.Title) == "" {
		spec.Title = slug
	}
	if spec.Actions == nil {
		spec.Actions = make(map[string]AdminResourceAction)
	}
	r.mu.Lock()
	r.resources[slug] = spec
	r.mu.Unlock()
	if r.app != nil {
		r.app.syncAdminResourceToPanel(spec)
	}
	return nil
}

// Lookup retrieves an AdminResourceSpec by slug.
func (r *AdminResourceRegistry) Lookup(slug string) (AdminResourceSpec, bool) {
	if r == nil {
		return AdminResourceSpec{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	sp, ok := r.resources[strings.ToLower(strings.TrimSpace(slug))]
	return sp, ok
}

// List returns all registered AdminResourceSpecs sorted deterministically by Slug.
func (r *AdminResourceRegistry) List() []AdminResourceSpec {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]AdminResourceSpec, 0, len(r.resources))
	for _, sp := range r.resources {
		out = append(out, sp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// requireSystemAdminIfConfigured protects legacy diagnostic/IAM/ReBAC routes:
//   - If an authenticated principal IS present and lacks admin role / `perm` in app.Access, ALWAYS reject 403 Forbidden.
//   - If unauthenticated and APP_ENV == "production" or REQUIRE_SYSTEM_ADMIN_AUTH == true, reject 401 Unauthorized.
//   - Otherwise in development/test when unauthenticated, allow legacy test harnesses through unchanged.
func (app *App) requireSystemAdminIfConfigured(w http.ResponseWriter, r *http.Request, perm string) bool {
	if app == nil {
		return true
	}
	uid, tenantID, roles, isAdmin := app.extractRealtimeIdentity(r.Context())
	if uid != "" {
		if isAdmin {
			return true
		}
		if app.Access != nil && strings.TrimSpace(perm) != "" {
			dec := app.evaluateAccess(r.Context(),
				access.Subject{ID: uid, TenantID: tenantID, Roles: roles},
				perm,
				access.Resource{Type: "system_admin", ID: r.URL.Path, TenantID: tenantID},
			)
			if dec.Allowed {
				return true
			}
		}
		_ = writeMVCProblem(w, r, mvcProblem{
			Status: http.StatusForbidden,
			Code:   "FORBIDDEN",
			Title:  "Forbidden",
			Detail: "system administrator permission required",
		})
		return false
	}

	requireAuth := false
	if app.Config != nil {
		env := strings.ToLower(strings.TrimSpace(app.Config.String("APP_ENV", "development")))
		if env == "production" || app.configBool("REQUIRE_SYSTEM_ADMIN_AUTH", false) {
			requireAuth = true
		}
	}
	if requireAuth {
		_ = writeMVCProblem(w, r, mvcProblem{
			Status: http.StatusUnauthorized,
			Code:   "UNAUTHENTICATED",
			Title:  "Unauthorized",
			Detail: "authentication required for administrative endpoint",
		})
		return false
	}
	return true
}

// TokenCan returns a Sanctum/OAuth2 scope-enforcement middleware:
//   - Rejects unauthenticated callers with 401 Unauthorized.
//   - For API key (`MethodAPIKey`) and OAuth2 Bearer (`MethodBearer`) principals, strictly requires
//     every scope in requiredScopes (`p.HasScope(s)`), rejecting missing/empty scopes with 403 INSUFFICIENT_SCOPE.
//   - For first-party stateful cookie sessions, permits admins or checks app.Access when configured.
func (app *App) TokenCan(requiredScopes ...string) router.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, tenantID, roles, isAdmin := app.extractRealtimeIdentity(r.Context())
			if uid == "" {
				writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "")
				return
			}
			if ap, ok := auth.PrincipalFromContext(r.Context()); ok && ap != nil {
				if ap.Method == auth.MethodAPIKey || ap.Method == auth.MethodBearer || ap.Method == auth.MethodDPoP || ap.Method == auth.MethodMTLS {
					for _, reqScope := range requiredScopes {
						s := strings.TrimSpace(reqScope)
						if s == "" {
							continue
						}
						if !ap.HasScope(s) && !ap.HasScope("*") {
							_ = writeMVCProblem(w, r, mvcProblem{
								Status: http.StatusForbidden,
								Code:   "INSUFFICIENT_SCOPE",
								Title:  "Forbidden",
								Detail: fmt.Sprintf("token lacks required scope %q", s),
							})
							return
						}
					}
					next.ServeHTTP(w, r)
					return
				}
			}
			// Stateful cookie session or legacy JWT principal:
			if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil && sp.Attributes != nil {
				if tokenScopes, hasScopeAttr := sp.Attributes["token_scopes"]; hasScopeAttr {
					granted := strings.Fields(tokenScopes)
					for _, reqScope := range requiredScopes {
						s := strings.TrimSpace(reqScope)
						if s != "" && !slices.Contains(granted, s) && !slices.Contains(granted, "*") {
							_ = writeMVCProblem(w, r, mvcProblem{
								Status: http.StatusForbidden,
								Code:   "INSUFFICIENT_SCOPE",
								Title:  "Forbidden",
								Detail: fmt.Sprintf("token lacks required scope %q", s),
							})
							return
						}
					}
					next.ServeHTTP(w, r)
					return
				}
			}
			if isAdmin {
				next.ServeHTTP(w, r)
				return
			}
			if app != nil && app.Access != nil {
				for _, reqScope := range requiredScopes {
					s := strings.TrimSpace(reqScope)
					if s == "" {
						continue
					}
					dec := app.evaluateAccess(r.Context(),
						access.Subject{ID: uid, TenantID: tenantID, Roles: roles},
						s,
						access.Resource{Type: "api_scope", ID: s, TenantID: tenantID},
					)
					if !dec.Allowed {
						// First-party stateful session owned by an authenticated user without explicit deny:
						// allow when no deny rule matched and user is authenticated via first-party session,
						// UNLESS an explicit deny policy matched.
						if dec.Effect == access.EffectDeny {
							_ = writeMVCProblem(w, r, mvcProblem{
								Status: http.StatusForbidden,
								Code:   "FORBIDDEN",
								Title:  "Forbidden",
								Detail: fmt.Sprintf("policy denied scope %q", s),
							})
							return
						}
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (app *App) configureAuthOAuthAdminIntegration(secretBytes []byte) error {
	if app == nil || app.Auth == nil {
		return nil
	}

	oauthKey, err := security.DeriveKey(secretBytes, "rawgo-mvc-oauth2-rfc9700-signing", 32)
	if err != nil {
		return err
	}
	issuer := "https://auth.rawgo.local"
	if app.Config != nil {
		if cfgIss := strings.TrimSpace(app.Config.String("OAUTH_ISSUER", "")); cfgIss != "" {
			issuer = cfgIss
		} else if appURL := strings.TrimSpace(app.Config.String("APP_URL", "")); appURL != "" {
			issuer = strings.TrimRight(appURL, "/")
		}
	}

	var (
		requireDPoPNonce              bool
		enableDynamicReg              bool
		initialRegToken               string
		tlsBoundTokens                bool
		trustCertHeader               bool
		clientCertHeader              string
		allowLoopbackRedirect         bool
		requireSignedRequestObject    bool
		requireEncryptedRequestObject bool
		disableRequestObject          bool
		requireCredentialRAR          bool
		credentialSigningKID          string
		allowedRARTypes               []string
		cibaPollInterval              time.Duration
		vpSessionTTL                  time.Duration
		trustedClientCAs              *x509.CertPool
	)
	if app.Config != nil {
		requireDPoPNonce = app.configBool("OAUTH_REQUIRE_DPOP_NONCE", false)
		enableDynamicReg = app.configBool("OAUTH_ENABLE_DYNAMIC_REGISTRATION", false)
		initialRegToken = strings.TrimSpace(app.Config.String("OAUTH_INITIAL_REGISTRATION_TOKEN", ""))
		tlsBoundTokens = app.configBool("OAUTH_TLS_BOUND_ACCESS_TOKENS", false)
		trustCertHeader = app.configBool("OAUTH_TRUST_CLIENT_CERT_HEADER", false)
		clientCertHeader = strings.TrimSpace(app.Config.String("OAUTH_CLIENT_CERT_HEADER", ""))
		allowLoopbackRedirect = app.configBool("OAUTH_ALLOW_LOOPBACK_REDIRECT", false)
		requireSignedRequestObject = app.configBool("OAUTH_REQUIRE_SIGNED_REQUEST_OBJECT", false)
		requireEncryptedRequestObject = app.configBool("OAUTH_REQUIRE_ENCRYPTED_REQUEST_OBJECT", false) ||
			app.configBool("OAUTH_REQUIRE_ENCRYPTED_JAR", false)
		disableRequestObject = app.configBool("OAUTH_DISABLE_REQUEST_OBJECT", false)
		requireCredentialRAR = app.configBool("OAUTH_REQUIRE_CREDENTIAL_RAR", false)
		credentialSigningKID = strings.TrimSpace(app.Config.String("OAUTH_CREDENTIAL_SIGNING_KID", "mvc-vci-sig-es256"))
		rawRARTypes := strings.TrimSpace(app.Config.String("OAUTH_ALLOWED_RAR_TYPES", ""))
		if rawRARTypes == "" {
			rawRARTypes = strings.TrimSpace(app.Config.String("OAUTH_AUTHORIZATION_DETAILS_TYPES", ""))
		}
		if rawRARTypes != "" {
			for _, part := range strings.Split(rawRARTypes, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" && !slices.Contains(allowedRARTypes, trimmed) {
					allowedRARTypes = append(allowedRARTypes, trimmed)
				}
			}
		}
		if rawInterval := strings.TrimSpace(app.Config.String("OAUTH_CIBA_POLL_INTERVAL", "")); rawInterval != "" {
			if dur, dErr := time.ParseDuration(rawInterval); dErr == nil && dur > 0 {
				cibaPollInterval = dur
			}
		}
		if rawVPTTL := strings.TrimSpace(app.Config.String("OAUTH_VP_SESSION_TTL", "")); rawVPTTL != "" {
			if dur, dErr := time.ParseDuration(rawVPTTL); dErr == nil && dur > 0 {
				vpSessionTTL = dur
			}
		}
		if caPath := strings.TrimSpace(app.Config.String("OAUTH_TRUSTED_CLIENT_CA_FILE", "")); caPath != "" {
			pemBytes, readErr := os.ReadFile(caPath)
			if readErr != nil {
				return fmt.Errorf("mvc/auth: read OAUTH_TRUSTED_CLIENT_CA_FILE: %w", readErr)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pemBytes) {
				return errors.New("mvc/auth: OAUTH_TRUSTED_CLIENT_CA_FILE contains no valid PEM certificates")
			}
			trustedClientCAs = pool
		}
	}
	if credentialSigningKID == "" {
		credentialSigningKID = "mvc-vci-sig-es256"
	}

	jarEncKeys, credSigKey, err := deriveDefaultOAuthJWEAndCredentialKeys(secretBytes)
	if err != nil {
		return err
	}

	oauthSrv, err := auth.NewOAuth2Server(auth.OAuth2ServerConfig{
		Issuer:                                issuer,
		DefaultAudience:                       issuer,
		SigningKey:                            oauthKey,
		Store:                                 app.Auth.Store(),
		Hasher:                                app.Auth.Hasher(),
		AuthCodeTTL:                           90 * time.Second,
		AccessTokenTTL:                        15 * time.Minute,
		RefreshTokenTTL:                       14 * 24 * time.Hour,
		RequireDPoPNonce:                      requireDPoPNonce,
		TrustedClientCAs:                      trustedClientCAs,
		TLSClientCertificateBoundAccessTokens: tlsBoundTokens,
		MTLSExtractOptions: auth.MTLSExtractOptions{
			TrustClientCertHeader: trustCertHeader,
			ClientCertHeader:      clientCertHeader,
		},
		AllowLoopbackRedirect:              allowLoopbackRedirect,
		CIBAPollInterval:                   cibaPollInterval,
		EnableDynamicClientRegistration:    enableDynamicReg,
		InitialRegistrationToken:           initialRegToken,
		RequireSignedRequestObject:         requireSignedRequestObject,
		RequireEncryptedRequestObject:      requireEncryptedRequestObject,
		RequestObjectEncryptionKeys:        jarEncKeys,
		DisableRequestObject:               disableRequestObject,
		AuthorizationDetailsTypesSupported: allowedRARTypes,
		CredentialSigningKey:               credSigKey,
		CredentialSigningKID:               credentialSigningKID,
		CredentialSigningAlg:               "ES256",
		RequireCredentialRAR:               requireCredentialRAR,
		VPSessionTTL:                       vpSessionTTL,
		VPResponseEncryptionKeys:           jarEncKeys,
		ACRValuesSupported: []string{
			auth.ACRPhishingResistantHardware,
			auth.ACRMultiFactor,
			auth.ACRPassword,
		},
	})
	if err != nil {
		return err
	}
	app.OAuth2Server = oauthSrv
	app.oauthCredSigKey = credSigKey
	app.httpSigNonceCache = auth.NewHTTPSignatureNonceCache(8192, 10*time.Minute)

	app.AdminResources = NewAdminResourceRegistry(app)
	// Register a default permission-scoped "users" admin resource backed by app.DB "users" collection.
	_ = app.AdminResources.Register(AdminResourceSpec{
		Slug:               "users",
		Title:              "Users",
		Collection:         "users",
		AllowedFields:      []string{"name", "email", "display_name", "status", "department"},
		ReadOnlyFields:     []string{"id", "created_at", "updated_at"},
		SearchableFields:   []string{"name", "email", "display_name"},
		SortableFields:     []string{"name", "email", "created_at"},
		RequiredPermission: "admin.users",
		TenantScoped:       true,
		ConfirmDelete:      true,
		Actions: map[string]AdminResourceAction{
			"suspend": {
				Name:               "suspend",
				Label:              "Suspend Account",
				ConfirmDestructive: true,
				RequiredPermission: "admin.users.suspend",
				Handler: func(ctx context.Context, a *App, rec store.Record, _ map[string]any) (any, error) {
					id, _ := rec["id"].(string)
					updated, uErr := a.storeUpdate(ctx, "users", id, store.Record{"status": "disabled"})
					if uErr != nil {
						return nil, uErr
					}
					if a.Auth != nil && a.Auth.Store() != nil {
						if acct, gErr := a.Auth.Store().GetAccountByID(ctx, id); gErr == nil && acct != nil {
							acct.Status = auth.StatusDisabled
							acct.SecurityEpoch++
							_ = a.Auth.Store().UpdateAccount(ctx, acct)
						}
					}
					return updated, nil
				},
			},
		},
	})

	app.mountOAuth2Routes(issuer)
	app.mountSanctumTokenRoutes()
	app.mountAuthStarterWorkflowRoutes()
	app.mountAdminResourceRoutes()
	return nil
}

func (app *App) wrapWithAuthPrincipalFromRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.PrincipalFromContext(r.Context()); !ok {
			if app != nil && app.AuthBridge != nil {
				if p, err := app.AuthBridge.LoadPrincipal(r); err == nil && p != nil {
					r = r.WithContext(auth.WithPrincipal(r.Context(), p))
					next.ServeHTTP(w, r)
					return
				}
			}
			uid, tenantID, roles, _ := app.extractRealtimeIdentity(r.Context())
			if uid != "" {
				ap := &auth.Principal{
					AccountID:       uid,
					TenantID:        tenantID,
					Roles:           roles,
					Method:          auth.MethodPassword,
					Assurance:       auth.AssuranceAAL1,
					AuthenticatedAt: time.Now().UTC(),
				}
				if app.Auth != nil && app.Auth.Store() != nil {
					if acct, err := app.Auth.Store().GetAccountByID(r.Context(), uid); err == nil && acct != nil {
						ap.Email = acct.Email
						ap.Username = acct.Username
						ap.DisplayName = acct.DisplayName
						ap.TenantID = acct.TenantID
						ap.Permissions = append([]string(nil), acct.Permissions...)
						ap.SecurityEpoch = acct.SecurityEpoch
					}
				}
				r = r.WithContext(auth.WithPrincipal(r.Context(), ap))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// RequireDPoP returns an RFC 9449 sender-constrained resource middleware backed by app.OAuth2Server,
// rejecting Bearer-scheme downgrades and enforcing proof-of-possession (cnf.jkt + ath + jti replay + optional DPoP-Nonce).
func (app *App) RequireDPoP(opts auth.DPoPResourceOptions) router.Middleware {
	return func(next http.Handler) http.Handler {
		if app == nil || app.OAuth2Server == nil {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = rawhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth2_unavailable"})
			})
		}
		return app.OAuth2Server.DPoPResourceMiddleware(opts)(next)
	}
}

// RequireMTLS returns an RFC 8705 Mutual-TLS certificate-bound resource middleware backed by app.OAuth2Server,
// enforcing X.509 leaf certificate SHA-256 thumbprint (`cnf["x5t#S256"]`) proof-of-possession and rejecting
// unbound Bearer token downgrades or mismatched certificates.
func (app *App) RequireMTLS(opts auth.MTLSResourceOptions) router.Middleware {
	return func(next http.Handler) http.Handler {
		if app == nil || app.OAuth2Server == nil {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = rawhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth2_unavailable"})
			})
		}
		opts.OAuth2Server = app.OAuth2Server
		return app.OAuth2Server.MTLSResourceMiddleware(opts)(next)
	}
}

// RequireRAR returns an RFC 9396 Rich Authorization Requests resource middleware backed by app.OAuth2Server,
// enforcing that the caller's verified OAuth 2.0 access token holds an AuthorizationDetail matching detailType
// and requiredAction (returning HTTP 403 insufficient_scope when missing).
func (app *App) RequireRAR(detailType string, requiredAction string) router.Middleware {
	return func(next http.Handler) http.Handler {
		if app == nil || app.OAuth2Server == nil {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = rawhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth2_unavailable"})
			})
		}
		return app.OAuth2Server.RequireAuthorizationDetailMiddleware(detailType, requiredAction)(next)
	}
}

// RequireRARMatch extends RequireRAR with a custom domain predicate over every AuthorizationDetail on the
// verified AccessTokenClaims matching detailType and requiredAction (e.g., enforcing maxSellAmountMinor,
// currencyPair, or counterpartyBIC caps before executing a protected operation).
func (app *App) RequireRARMatch(
	detailType string,
	requiredAction string,
	predicate func(r *http.Request, detail auth.AuthorizationDetail) error,
) router.Middleware {
	return func(next http.Handler) http.Handler {
		base := app.RequireRAR(detailType, requiredAction)
		return base(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if predicate == nil {
				next.ServeHTTP(w, r)
				return
			}
			claims, hasClaims := auth.AccessTokenClaimsFromContext(r.Context())
			var candidates []auth.AuthorizationDetail
			if hasClaims && claims != nil {
				wantType := strings.TrimSpace(detailType)
				wantAction := strings.TrimSpace(requiredAction)
				for _, d := range claims.AuthorizationDetails {
					if d.Type != wantType {
						continue
					}
					if wantAction != "" && !slices.Contains(d.Actions, wantAction) {
						continue
					}
					candidates = append(candidates, d.Clone())
				}
			} else if d, ok := auth.AuthorizationDetailFromContext(r.Context()); ok {
				candidates = append(candidates, d)
			}

			var lastErr error
			for _, cand := range candidates {
				if err := predicate(r, cand); err == nil {
					ctx := auth.WithAuthorizationDetail(r.Context(), cand)
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				} else {
					lastErr = err
				}
			}
			desc := "auth: authorization_details domain constraint rejected request"
			if lastErr != nil {
				desc = lastErr.Error()
			}
			scheme := "Bearer"
			if authz := strings.TrimSpace(r.Header.Get("Authorization")); len(authz) >= 5 && strings.EqualFold(authz[:5], "DPoP ") {
				scheme = "DPoP"
			}
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`%s error="insufficient_scope"`, scheme))
			_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{
				"error":             "insufficient_scope",
				"error_description": desc,
			})
		}))
	}
}

type mvcSDJWTContextKey struct{}

// WithSDJWTResult attaches a verified RFC 9901 SD-JWT presentation result to ctx.
func WithSDJWTResult(ctx context.Context, res *auth.VerifiedSDJWTResult) context.Context {
	if ctx == nil || res == nil {
		return ctx
	}
	return context.WithValue(ctx, mvcSDJWTContextKey{}, res)
}

// SDJWTResultFromContext retrieves the verified RFC 9901 SD-JWT presentation result attached by RequireSDJWTClaims.
func SDJWTResultFromContext(ctx context.Context) (*auth.VerifiedSDJWTResult, bool) {
	if ctx == nil {
		return nil, false
	}
	res, ok := ctx.Value(mvcSDJWTContextKey{}).(*auth.VerifiedSDJWTResult)
	return res, ok && res != nil
}

// RequireHTTPSignature returns router middleware enforcing RFC 9421 HTTP Message Signatures and
// RFC 9530 Content-Digest integrity. When opts.NonceCache is nil, app.httpSigNonceCache is wired automatically
// to reject replayed signature nonces across institutional B2B and webhook calls.
func (app *App) RequireHTTPSignature(opts auth.HTTPSignatureVerifyOptions) router.Middleware {
	return func(next http.Handler) http.Handler {
		cfg := opts
		if cfg.NonceCache == nil && app != nil && app.httpSigNonceCache != nil {
			cfg.NonceCache = app.httpSigNonceCache
		}
		return auth.HTTPSignatureMiddleware(cfg)(next)
	}
}

// HTTPSignatureFromContext retrieves the verified RFC 9421 HTTP Message Signature attached by RequireHTTPSignature.
func HTTPSignatureFromContext(ctx context.Context) (*auth.VerifiedHTTPSignature, bool) {
	return auth.HTTPSignatureFromContext(ctx)
}

func deriveDefaultOAuthJWEAndCredentialKeys(secretBytes []byte) ([]auth.JWEKeyMaterial, *ecdsa.PrivateKey, error) {
	var p256ECDH *ecdh.PrivateKey
	for attempt := 0; attempt < 8; attempt++ {
		seed, err := security.DeriveKey(secretBytes, fmt.Sprintf("rawgo-mvc-oauth2-jar-jwe-p256:%d", attempt), 32)
		if err != nil {
			return nil, nil, err
		}
		if k, kErr := ecdh.P256().NewPrivateKey(seed); kErr == nil {
			p256ECDH = k
			break
		}
	}
	if p256ECDH == nil {
		var err error
		p256ECDH, err = ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, err
		}
	}

	xSeed, err := security.DeriveKey(secretBytes, "rawgo-mvc-oauth2-jar-jwe-x25519", 32)
	if err != nil {
		return nil, nil, err
	}
	x25519ECDH, err := ecdh.X25519().NewPrivateKey(xSeed)
	if err != nil {
		x25519ECDH, err = ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, err
		}
	}

	var credSigKey *ecdsa.PrivateKey
	for attempt := 0; attempt < 8; attempt++ {
		seed, sErr := security.DeriveKey(secretBytes, fmt.Sprintf("rawgo-mvc-openid4vci-sdjwt-es256:%d", attempt), 32)
		if sErr != nil {
			return nil, nil, sErr
		}
		if k, kErr := ecdsa.ParseRawPrivateKey(elliptic.P256(), seed); kErr == nil {
			credSigKey = k
			break
		}
	}
	if credSigKey == nil {
		credSigKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, nil, err
		}
	}

	encKeys := []auth.JWEKeyMaterial{
		{
			KID:            "mvc-jar-enc-p256",
			Use:            "enc",
			ECDHPrivateKey: p256ECDH,
		},
		{
			KID:            "mvc-jar-enc-x25519",
			Use:            "enc",
			ECDHPrivateKey: x25519ECDH,
		},
	}
	return encKeys, credSigKey, nil
}

// VerifySDJWTPresentation validates an RFC 9901 SD-JWT + Key-Binding (`kb+jwt`) presentation against
// app.OAuth2Server's published JWKS (and expected issuer when opts.ExpectedIssuer is empty).
func (app *App) VerifySDJWTPresentation(presentation string, opts auth.SDJWTVerifyOptions) (*auth.VerifiedSDJWTResult, error) {
	if app == nil || app.OAuth2Server == nil {
		return nil, errors.New("mvc/auth: OAuth2Server unavailable")
	}
	if strings.TrimSpace(opts.ExpectedIssuer) == "" {
		opts.ExpectedIssuer = app.OAuth2Server.CredentialIssuerMetadata().CredentialIssuer
	}
	if opts.StatusListResolver == nil {
		opts.StatusListResolver = app.OAuth2Server.StatusListResolver()
	}
	return auth.VerifySDJWTPresentation(presentation, app.OAuth2Server.JWKS(), opts)
}

// RequireSDJWTClaims returns router middleware verifying an RFC 9901 Selective-Disclosure JWT presentation
// carried in headerName (default "X-SD-JWT-Presentation", also accepting "Authorization: SD-JWT <presentation>"
// when headerName is empty), enforcing that every claim in requiredClaims was selectively disclosed, and
// attaching *auth.VerifiedSDJWTResult to r.Context() (retrievable via SDJWTResultFromContext).
func (app *App) RequireSDJWTClaims(headerName string, opts auth.SDJWTVerifyOptions, requiredClaims ...string) router.Middleware {
	hdr := strings.TrimSpace(headerName)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if app == nil || app.OAuth2Server == nil {
				_ = rawhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth2_unavailable"})
				return
			}
			var rawPresentation string
			if hdr != "" {
				rawPresentation = strings.TrimSpace(r.Header.Get(hdr))
			} else {
				rawPresentation = strings.TrimSpace(r.Header.Get("X-SD-JWT-Presentation"))
				if rawPresentation == "" {
					authz := strings.TrimSpace(r.Header.Get("Authorization"))
					if len(authz) > 7 && strings.EqualFold(authz[:7], "SD-JWT ") {
						rawPresentation = strings.TrimSpace(authz[7:])
					}
				}
			}
			if rawPresentation == "" {
				_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{
					"error":             "invalid_token",
					"error_description": "missing SD-JWT verifiable credential presentation",
				})
				return
			}

			verified, err := app.VerifySDJWTPresentation(rawPresentation, opts)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{
					"error":             "invalid_token",
					"error_description": err.Error(),
				})
				return
			}
			for _, reqClaim := range requiredClaims {
				c := strings.TrimSpace(reqClaim)
				if c == "" {
					continue
				}
				if _, ok := verified.Claims[c]; !ok {
					_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{
						"error":             "insufficient_scope",
						"error_description": fmt.Sprintf("SD-JWT presentation missing required disclosed claim %q", c),
					})
					return
				}
			}
			next.ServeHTTP(w, r.WithContext(WithSDJWTResult(r.Context(), verified)))
		})
	}
}

type jwksCaptureWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (cw *jwksCaptureWriter) Header() http.Header {
	if cw.header == nil {
		cw.header = make(http.Header)
	}
	return cw.header
}

func (cw *jwksCaptureWriter) WriteHeader(code int) {
	if cw.status == 0 {
		cw.status = code
	}
}

func (cw *jwksCaptureWriter) Write(p []byte) (int, error) {
	if cw.status == 0 {
		cw.status = http.StatusOK
	}
	return cw.body.Write(p)
}

func (app *App) combinedJWKSHandler(base http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if base != nil {
				base.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		if app == nil || app.OAuth2Server == nil {
			if base != nil {
				base.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"keys":[]}`))
			}
			return
		}

		merged := make([]map[string]any, 0, 4)
		seenKID := make(map[string]struct{}, 4)

		if base != nil {
			cw := &jwksCaptureWriter{}
			getReq := r.Clone(r.Context())
			getReq.Method = http.MethodGet
			base.ServeHTTP(cw, getReq)
			if cw.body.Len() > 0 {
				var baseDoc struct {
					Keys []map[string]any `json:"keys"`
				}
				if json.Unmarshal(cw.body.Bytes(), &baseDoc) == nil {
					for _, k := range baseDoc.Keys {
						if k == nil {
							continue
						}
						if kid, _ := k["kid"].(string); kid != "" {
							seenKID[kid] = struct{}{}
						}
						merged = append(merged, k)
					}
				}
			}
		}

		for _, k := range app.OAuth2Server.JWKS().Keys {
			if k == nil {
				continue
			}
			if kid, _ := k["kid"].(string); kid != "" {
				if _, dup := seenKID[kid]; dup {
					continue
				}
				seenKID[kid] = struct{}{}
			}
			merged = append(merged, k)
		}

		payload, err := json.Marshal(auth.JWKSet{Keys: merged})
		if err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(payload)
		}
	})
}

func (app *App) mountOAuth2Routes(_ string) {
	if app.Router == nil || app.OAuth2Server == nil {
		return
	}
	discovery := app.OAuth2Server.DiscoveryHandler()
	app.Router.Get("/.well-known/openid-configuration", discovery.ServeHTTP).Name("oauth.discovery")
	app.Router.Get("/.well-known/oauth-authorization-server", discovery.ServeHTTP).Name("oauth.as_metadata")
	app.Router.Get("/.well-known/openid-credential-issuer", app.OAuth2Server.CredentialIssuerMetadataHandler().ServeHTTP).Name("oauth.openid4vci.metadata")

	authzHandler := app.wrapWithAuthPrincipalFromRequest(app.OAuth2Server.AuthorizeHandler())
	app.Router.Get("/oauth/authorize", authzHandler.ServeHTTP).Name("oauth.authorize.get")
	app.Router.Post("/oauth/authorize", authzHandler.ServeHTTP).Name("oauth.authorize.post")
	app.Router.Post("/oauth/par", app.OAuth2Server.PARHandler().ServeHTTP).Name("oauth.par")
	app.Router.Post("/oauth/device_authorization", app.OAuth2Server.DeviceAuthorizationHandler().ServeHTTP).Name("oauth.device_authorization")
	deviceVerifyHandler := app.wrapWithAuthPrincipalFromRequest(app.OAuth2Server.DeviceVerificationHandler())
	app.Router.Post("/oauth/device/verify", deviceVerifyHandler.ServeHTTP).Name("oauth.device.verify")
	app.Router.Post("/oauth/bc-authorize", app.OAuth2Server.BackchannelAuthorizeHandler().ServeHTTP).Name("oauth.bc_authorize")
	cibaVerifyHandler := app.wrapWithAuthPrincipalFromRequest(app.OAuth2Server.BackchannelVerificationHandler())
	app.Router.Post("/oauth/ciba/verify", cibaVerifyHandler.ServeHTTP).Name("oauth.ciba.verify")
	app.Router.Post("/oauth/register", app.OAuth2Server.DynamicClientRegistrationHandler().ServeHTTP).Name("oauth.register")
	app.Router.Post("/oauth/token", app.OAuth2Server.TokenHandler().ServeHTTP).Name("oauth.token")
	app.Router.Post("/oauth/revoke", app.OAuth2Server.RevokeHandler().ServeHTTP).Name("oauth.revoke")
	app.Router.Post("/oauth/introspect", app.OAuth2Server.IntrospectHandler().ServeHTTP).Name("oauth.introspect")
	app.Router.Post("/oauth/nonce", app.OAuth2Server.CredentialNonceHandler().ServeHTTP).Name("oauth.openid4vci.nonce")
	app.Router.Post("/oauth/vci/nonce", app.OAuth2Server.CredentialNonceHandler().ServeHTTP).Name("oauth.openid4vci.vci_nonce")
	app.Router.Post("/oauth/credential", app.OAuth2Server.CredentialHandler().ServeHTTP).Name("oauth.openid4vci.credential")
	app.Router.Post("/oauth/vci/credential", app.OAuth2Server.VCICredentialHandler().ServeHTTP).Name("oauth.openid4vci.vci_credential")
	app.Router.Post("/oauth/batch_credential", app.OAuth2Server.BatchCredentialHandler().ServeHTTP).Name("oauth.openid4vci.batch_credential")
	app.Router.Post("/oauth/vci/batch_credential", app.OAuth2Server.BatchCredentialHandler().ServeHTTP).Name("oauth.openid4vci.vci_batch_credential")
	app.Router.Post("/oauth/deferred_credential", app.OAuth2Server.DeferredCredentialHandler().ServeHTTP).Name("oauth.openid4vci.deferred_credential")
	app.Router.Post("/oauth/vci/deferred_credential", app.OAuth2Server.DeferredCredentialHandler().ServeHTTP).Name("oauth.openid4vci.vci_deferred_credential")
	app.Router.Get("/oauth/ssf/streams", app.OAuth2Server.SSFStreamsHandler().ServeHTTP).Name("oauth.ssf.streams.list")
	app.Router.Post("/oauth/ssf/streams", app.OAuth2Server.SSFStreamsHandler().ServeHTTP).Name("oauth.ssf.streams.create")
	app.Router.Post("/oauth/ssf/poll", app.OAuth2Server.SSFPollHandler().ServeHTTP).Name("oauth.ssf.poll")
	app.Router.Post("/oauth/ssf/push", app.OAuth2Server.SSFPushHandler().ServeHTTP).Name("oauth.ssf.push")
	app.Router.Post("/oauth/vp/request", app.OAuth2Server.VPRequestCreateHandler().ServeHTTP).Name("oauth.openid4vp.request.create")
	app.Router.Get("/oauth/vp/request", app.OAuth2Server.VPRequestObjectHandler().ServeHTTP).Name("oauth.openid4vp.request.object")
	app.Router.Post("/oauth/vp/response", app.OAuth2Server.VPResponseHandler().ServeHTTP).Name("oauth.openid4vp.response")
	app.Router.Get("/oauth/vp/result", app.OAuth2Server.VPResultHandler().ServeHTTP).Name("oauth.openid4vp.result")
	app.Router.Get("/oauth/statuslist/:id", app.OAuth2Server.StatusListHandler().ServeHTTP).Name("oauth.statuslist.get")

	userInfoHandler := app.OAuth2Server.UserInfoHandler()
	app.Router.Get("/oauth/userinfo", userInfoHandler.ServeHTTP).Name("oauth.userinfo")
	app.Router.Post("/oauth/userinfo", userInfoHandler.ServeHTTP).Name("oauth.userinfo.post")
}

func (app *App) mountSanctumTokenRoutes() {
	if app.Router == nil || app.Auth == nil {
		return
	}

	app.Router.Get("/api/auth/tokens", func(w http.ResponseWriter, r *http.Request) {
		uid, _, _, _ := app.extractRealtimeIdentity(r.Context())
		if uid == "" {
			writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "")
			return
		}
		keys, err := app.Auth.Store().ListAccountAPIKeys(r.Context(), uid)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "TOKEN_STORE_ERROR", Title: "Internal Server Error", Detail: err.Error()})
			return
		}
		safe := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			if k == nil {
				continue
			}
			item := map[string]any{
				"id":         k.ID,
				"name":       k.Name,
				"scopes":     k.Scopes,
				"created_at": k.CreatedAt,
				"revoked":    !k.RevokedAt.IsZero(),
			}
			if !k.ExpiresAt.IsZero() {
				item["expires_at"] = k.ExpiresAt
			}
			if !k.LastUsedAt.IsZero() {
				item["last_used_at"] = k.LastUsedAt
			}
			safe = append(safe, item)
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"tokens": safe})
	}).Name("sanctum.tokens.index")

	app.Router.Post("/api/auth/tokens", func(w http.ResponseWriter, r *http.Request) {
		uid, tenantID, _, _ := app.extractRealtimeIdentity(r.Context())
		if uid == "" {
			writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "")
			return
		}
		var req struct {
			Name       string   `json:"name"`
			Scopes     []string `json:"scopes"`
			TTLSeconds int64    `json:"ttl_seconds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_JSON", Title: "Bad Request", Detail: err.Error()})
			return
		}
		if strings.TrimSpace(req.Name) == "" {
			req.Name = "personal-access-token"
		}
		var ttl time.Duration
		if req.TTLSeconds > 0 {
			ttl = time.Duration(req.TTLSeconds) * time.Second
		}
		issued, err := app.Auth.IssueAPIKey(r.Context(), uid, req.Name, req.Scopes, ttl)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "TOKEN_ISSUE_FAILED", Title: "Unprocessable Entity", Detail: err.Error()})
			return
		}
		if auditErr := app.PublishMandatoryAudit(r.Context(), "auth.token.issued", map[string]any{
			"token_id": issued.Record.ID,
			"name":     issued.Record.Name,
			"scopes":   issued.Record.Scopes,
		}, map[string]any{
			"tenant_id":     tenantID,
			"resource_type": "api_token",
			"resource_id":   issued.Record.ID,
		}); auditErr != nil {
			_ = app.Auth.RevokeAPIKey(r.Context(), issued.Record.ID)
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "AUDIT_FAILURE", Title: "Audit Failure", Detail: auditErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"token":      issued.RawKey,
			"token_id":   issued.Record.ID,
			"name":       issued.Record.Name,
			"scopes":     issued.Record.Scopes,
			"expires_at": issued.Record.ExpiresAt,
		})
	}).Name("sanctum.tokens.store")

	app.Router.Post("/api/auth/tokens/:id/rotate", func(w http.ResponseWriter, r *http.Request) {
		uid, tenantID, _, isAdmin := app.extractRealtimeIdentity(r.Context())
		if uid == "" {
			writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "")
			return
		}
		keyID := strings.TrimSpace(router.Param(r, "id"))
		rec, err := app.Auth.Store().GetAPIKeyByID(r.Context(), keyID)
		if err != nil || rec == nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "TOKEN_NOT_FOUND", Title: "Not Found", Detail: "token not found"})
			return
		}
		if rec.AccountID != uid && !isAdmin {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusForbidden, Code: "FORBIDDEN", Title: "Forbidden", Detail: "cannot rotate another user's token"})
			return
		}
		rotated, err := app.Auth.RotateAPIKey(r.Context(), keyID, 0)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "TOKEN_ROTATE_FAILED", Title: "Unprocessable Entity", Detail: err.Error()})
			return
		}
		if auditErr := app.PublishMandatoryAudit(r.Context(), "auth.token.rotated", map[string]any{
			"previous_token_id": keyID,
			"new_token_id":      rotated.Record.ID,
		}, map[string]any{
			"tenant_id":     tenantID,
			"resource_type": "api_token",
			"resource_id":   rotated.Record.ID,
		}); auditErr != nil {
			_ = app.Auth.RevokeAPIKey(r.Context(), rotated.Record.ID)
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "AUDIT_FAILURE", Title: "Audit Failure", Detail: auditErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"token":    rotated.RawKey,
			"token_id": rotated.Record.ID,
			"scopes":   rotated.Record.Scopes,
		})
	}).Name("sanctum.tokens.rotate")

	app.Router.Delete("/api/auth/tokens/:id", func(w http.ResponseWriter, r *http.Request) {
		uid, tenantID, _, isAdmin := app.extractRealtimeIdentity(r.Context())
		if uid == "" {
			writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "")
			return
		}
		keyID := strings.TrimSpace(router.Param(r, "id"))
		rec, err := app.Auth.Store().GetAPIKeyByID(r.Context(), keyID)
		if err != nil || rec == nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "TOKEN_NOT_FOUND", Title: "Not Found", Detail: "token not found"})
			return
		}
		if rec.AccountID != uid && !isAdmin {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusForbidden, Code: "FORBIDDEN", Title: "Forbidden", Detail: "cannot revoke another user's token"})
			return
		}
		if err := app.Auth.RevokeAPIKey(r.Context(), keyID); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "TOKEN_REVOKE_FAILED", Title: "Internal Server Error", Detail: err.Error()})
			return
		}
		if auditErr := app.PublishMandatoryAudit(r.Context(), "auth.token.revoked", map[string]any{
			"token_id": keyID,
		}, map[string]any{
			"tenant_id":     tenantID,
			"resource_type": "api_token",
			"resource_id":   keyID,
		}); auditErr != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "AUDIT_FAILURE", Title: "Audit Failure", Detail: auditErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"revoked": true, "token_id": keyID})
	}).Name("sanctum.tokens.destroy")
}

func clientIPFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func isFormEncodedRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	return strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data")
}

func (app *App) establishStarterAuthSession(ctx context.Context, w http.ResponseWriter, r *http.Request, acct *auth.Account, p *auth.Principal) error {
	if acct == nil {
		return errors.New("mvc/auth: nil account")
	}
	regeneratedByBridge := false
	if app.AuthBridge != nil && p != nil && w != nil && r != nil {
		if err := app.AuthBridge.EstablishSession(w, r, p); err == nil {
			regeneratedByBridge = true
		}
	}
	if sess := session.FromContext(ctx); sess != nil {
		if !regeneratedByBridge {
			if err := sess.Regenerate(ctx); err != nil {
				return err
			}
			sess.SetUserID(acct.ID)
			sess.MarkAuthenticatedNow()
		}
		if acct.TenantID != "" {
			sess.Set("tenant_id", acct.TenantID)
		}
		sess.Set("security_epoch", strconv.FormatInt(acct.SecurityEpoch, 10))
		if len(acct.Roles) > 0 {
			sess.Set("roles", strings.Join(acct.Roles, ","))
		}
	}
	// Mirror basic user record into app.DB "users" collection so sessionAndBearerAuthMiddleware
	// and admin resource queries resolve consistent profile metadata.
	if app.DB != nil {
		tCtx := ctx
		if acct.TenantID != "" {
			tCtx = store.WithTenant(ctx, acct.TenantID)
		}
		role := "user"
		if len(acct.Roles) > 0 {
			role = acct.Roles[0]
		}
		existing, _ := app.storeFindByID(tCtx, "users", acct.ID)
		rec := store.Record{
			"id":             acct.ID,
			"email":          acct.Email,
			"username":       acct.Username,
			"name":           acct.DisplayName,
			"display_name":   acct.DisplayName,
			"role":           role,
			"status":         string(acct.Status),
			"email_verified": acct.EmailVerified || !acct.EmailVerifiedAt.IsZero(),
			"security_epoch": acct.SecurityEpoch,
		}
		if acct.TenantID != "" {
			rec["tenant_id"] = acct.TenantID
		}
		if existing == nil {
			_, _ = app.storeInsert(tCtx, "users", rec)
		} else {
			_, _ = app.storeUpdate(tCtx, "users", acct.ID, rec)
		}
	}
	return nil
}

func (app *App) mountAuthStarterWorkflowRoutes() {
	if app.Router == nil || app.Auth == nil {
		return
	}

	// Signed email verification route (named "auth.email.verify" so TemporarySignedRouteURL resolves it!)
	app.Router.Get("/auth/email/verify", func(w http.ResponseWriter, r *http.Request) {
		if err := app.VerifySignedRequest(r); err != nil {
			code := "INVALID_SIGNATURE"
			if errors.Is(err, ErrExpiredRouteSignature) {
				code = "EXPIRED_SIGNATURE"
			}
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusForbidden, Code: code, Title: "Forbidden", Detail: err.Error()})
			return
		}
		rawToken := strings.TrimSpace(r.URL.Query().Get("token"))
		if rawToken == "" {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "MISSING_TOKEN", Title: "Bad Request", Detail: "verification token is required"})
			return
		}
		acct, err := app.Auth.VerifyEmail(r.Context(), rawToken)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "VERIFICATION_FAILED", Title: "Unprocessable Entity", Detail: err.Error()})
			return
		}
		if app.DB != nil {
			tCtx := r.Context()
			if acct.TenantID != "" {
				tCtx = store.WithTenant(tCtx, acct.TenantID)
			}
			_, _ = app.storeUpdate(tCtx, "users", acct.ID, store.Record{
				"email_verified": true,
				"status":         string(acct.Status),
			})
		}
		_ = app.PublishMandatoryAudit(r.Context(), "auth.email.verified", map[string]any{
			"account_id": acct.ID,
			"email":      acct.Email,
		}, map[string]any{
			"tenant_id":     acct.TenantID,
			"actor_id":      acct.ID,
			"resource_type": "account",
			"resource_id":   acct.ID,
		})
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"verified":   true,
			"account_id": acct.ID,
			"email":      acct.Email,
		})
	}).Name("auth.email.verify").Default()

	app.Router.Post("/auth/register", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Email       string `json:"email"`
			Username    string `json:"username"`
			DisplayName string `json:"display_name"`
			Password    string `json:"password"`
			TenantID    string `json:"tenant_id"`
		}
		if isFormEncodedRequest(r) {
			_ = r.ParseForm()
			req.Email = r.FormValue("email")
			req.Username = r.FormValue("username")
			req.DisplayName = r.FormValue("display_name")
			req.Password = r.FormValue("password")
			req.TenantID = r.FormValue("tenant_id")
		} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_JSON", Title: "Bad Request", Detail: err.Error()})
			return
		}
		if strings.TrimSpace(req.Username) == "" && strings.Contains(req.Email, "@") {
			req.Username = strings.SplitN(strings.TrimSpace(req.Email), "@", 2)[0]
		}
		if strings.TrimSpace(req.DisplayName) == "" {
			req.DisplayName = req.Username
		}
		res, err := app.Auth.Register(r.Context(), auth.RegisterInput{
			TenantID:    strings.TrimSpace(req.TenantID),
			Email:       strings.TrimSpace(req.Email),
			Username:    strings.TrimSpace(req.Username),
			DisplayName: strings.TrimSpace(req.DisplayName),
			Password:    req.Password,
			Roles:       []string{"user"},
		})
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "REGISTRATION_FAILED", Title: "Unprocessable Entity", Detail: err.Error()})
			return
		}
		principal := &auth.Principal{
			AccountID:       res.Account.ID,
			TenantID:        res.Account.TenantID,
			Email:           res.Account.Email,
			Username:        res.Account.Username,
			DisplayName:     res.Account.DisplayName,
			Roles:           res.Account.Roles,
			Method:          auth.MethodPassword,
			Assurance:       auth.AssuranceAAL1,
			AuthenticatedAt: time.Now().UTC(),
			SecurityEpoch:   res.Account.SecurityEpoch,
		}
		if err := app.establishStarterAuthSession(r.Context(), w, r, res.Account, principal); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "SESSION_ERROR", Title: "Session Error", Detail: err.Error()})
			return
		}
		var verifyURL string
		if res.VerificationToken != "" {
			q := url.Values{}
			q.Set("token", res.VerificationToken)
			q.Set("uid", res.Account.ID)
			verifyURL, _ = app.TemporarySignedRouteURL("auth.email.verify", 24*time.Hour, nil, q)
			_, _ = app.SendVerificationEmail(r.Context(), mail.VerificationEmailParams{
				To:              res.Account.Email,
				RecipientName:   res.Account.DisplayName,
				VerificationURL: verifyURL,
				ExpiresIn:       24 * time.Hour,
			})
			if !app.IsStarted() && app.MailQueue != nil {
				_ = app.MailQueue.ProcessOne(r.Context())
			}
		}
		_ = app.PublishMandatoryAudit(r.Context(), "auth.account.registered", map[string]any{
			"account_id": res.Account.ID,
			"email":      res.Account.Email,
		}, map[string]any{
			"tenant_id":     res.Account.TenantID,
			"actor_id":      res.Account.ID,
			"resource_type": "account",
			"resource_id":   res.Account.ID,
		})
		if app.Events != nil {
			ev := app.EnrichEventEnvelopeFromContext(r.Context(), event.Event{
				Name:    "auth.user.registered",
				Source:  "mvc.auth",
				Payload: map[string]any{"account_id": res.Account.ID, "email": res.Account.Email},
			}, event.KindDomain, event.GuaranteeBestEffort)
			_ = app.Events.Publish(r.Context(), ev)
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"account_id":            res.Account.ID,
			"email":                 res.Account.Email,
			"username":              res.Account.Username,
			"email_verified":        res.Account.EmailVerified,
			"verification_enqueued": res.VerificationToken != "",
		})
	}).Name("auth.register").Default()

	app.Router.Post("/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Identifier string `json:"identifier"`
			Email      string `json:"email"`
			Password   string `json:"password"`
			TenantID   string `json:"tenant_id"`
			RememberMe bool   `json:"remember_me"`
		}
		if isFormEncodedRequest(r) {
			_ = r.ParseForm()
			req.Identifier = r.FormValue("identifier")
			req.Email = r.FormValue("email")
			req.Password = r.FormValue("password")
			req.TenantID = r.FormValue("tenant_id")
			rm := strings.ToLower(strings.TrimSpace(r.FormValue("remember_me")))
			req.RememberMe = rm == "1" || rm == "true" || rm == "on"
		} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_JSON", Title: "Bad Request", Detail: err.Error()})
			return
		}
		ident := strings.TrimSpace(req.Identifier)
		if ident == "" {
			ident = strings.TrimSpace(req.Email)
		}
		res, err := app.Auth.AuthenticatePassword(r.Context(), auth.LoginInput{
			TenantID:   strings.TrimSpace(req.TenantID),
			Identifier: ident,
			Password:   req.Password,
			ClientIP:   clientIPFromRequest(r),
			UserAgent:  r.UserAgent(),
			RememberMe: req.RememberMe,
		})
		if err != nil {
			_ = app.PublishMandatoryAudit(r.Context(), "auth.login.failed", map[string]any{
				"identifier": ident,
			}, map[string]any{"tenant_id": req.TenantID})
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnauthorized, Code: "INVALID_CREDENTIALS", Title: "Unauthorized", Detail: "invalid credentials or locked account"})
			return
		}
		if res.Stage == auth.StageMFARequired {
			_ = rawhttp.JSON(w, http.StatusAccepted, map[string]any{
				"stage":              string(res.Stage),
				"ticket":             res.MFAPendingTicket,
				"mfa_pending_ticket": res.MFAPendingTicket,
			})
			return
		}
		if err := app.establishStarterAuthSession(r.Context(), w, r, res.Account, res.Principal); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "SESSION_ERROR", Title: "Session Error", Detail: err.Error()})
			return
		}
		_ = app.PublishMandatoryAudit(r.Context(), "auth.login.succeeded", map[string]any{
			"account_id": res.Account.ID,
		}, map[string]any{
			"tenant_id":     res.Account.TenantID,
			"actor_id":      res.Account.ID,
			"resource_type": "account",
			"resource_id":   res.Account.ID,
		})
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"authenticated":  true,
			"stage":          string(res.Stage),
			"account_id":     res.Account.ID,
			"tenant_id":      res.Account.TenantID,
			"security_epoch": res.Account.SecurityEpoch,
		})
	}).Name("auth.login").Default()

	app.Router.Post("/auth/mfa", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Ticket     string `json:"ticket"`
			MFATicket  string `json:"mfa_pending_ticket"`
			Code       string `json:"code"`
			RememberMe bool   `json:"remember_me"`
		}
		if isFormEncodedRequest(r) {
			_ = r.ParseForm()
			req.Ticket = r.FormValue("ticket")
			req.MFATicket = r.FormValue("mfa_pending_ticket")
			req.Code = r.FormValue("code")
			rm := strings.ToLower(strings.TrimSpace(r.FormValue("remember_me")))
			req.RememberMe = rm == "1" || rm == "true" || rm == "on"
		} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_JSON", Title: "Bad Request", Detail: err.Error()})
			return
		}
		ticket := strings.TrimSpace(req.Ticket)
		if ticket == "" {
			ticket = strings.TrimSpace(req.MFATicket)
		}
		res, err := app.CompleteMFALogin(w, r, ticket, strings.TrimSpace(req.Code), req.RememberMe)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnauthorized, Code: "INVALID_MFA", Title: "Unauthorized", Detail: err.Error()})
			return
		}
		if res.Account != nil {
			if sess := session.FromContext(r.Context()); sess != nil {
				if res.Account.TenantID != "" {
					sess.Set("tenant_id", res.Account.TenantID)
				}
				sess.Set("security_epoch", strconv.FormatInt(res.Account.SecurityEpoch, 10))
			}
		}
		assurance := ""
		accountID := ""
		if res.Principal != nil {
			assurance = string(res.Principal.Assurance)
			accountID = res.Principal.AccountID
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"stage":         string(res.Stage),
			"account_id":    accountID,
			"assurance":     assurance,
		})
	}).Name("auth.mfa").Default()

	app.Router.Post("/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		uid, tenantID, _, _ := app.extractRealtimeIdentity(r.Context())
		var req struct {
			AllDevices bool `json:"all_devices"`
		}
		if isFormEncodedRequest(r) {
			_ = r.ParseForm()
			ad := strings.ToLower(strings.TrimSpace(r.FormValue("all_devices")))
			req.AllDevices = ad == "1" || ad == "true" || ad == "on"
		} else if r.ContentLength > 0 {
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			if req.AllDevices && uid != "" {
				_, _ = sess.DestroyOtherSessions(r.Context())
			}
			_ = sess.Destroy(r.Context())
		}
		if app.Auth != nil {
			_ = app.Auth.Logout(r.Context(), w, r, app.AuthBridge, "", req.AllDevices)
			if req.AllDevices && uid != "" {
				_, _ = app.bumpAccountSecurityEpoch(r.Context(), uid)
			}
		}
		if uid != "" {
			_ = app.PublishMandatoryAudit(r.Context(), "auth.logout", map[string]any{
				"account_id":  uid,
				"all_devices": req.AllDevices,
			}, map[string]any{
				"tenant_id":     tenantID,
				"actor_id":      uid,
				"resource_type": "account",
				"resource_id":   uid,
			})
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"logged_out": true})
	}).Name("auth.logout").Default()

	app.Router.Post("/auth/forgot-password", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Email    string `json:"email"`
			TenantID string `json:"tenant_id"`
		}
		if isFormEncodedRequest(r) {
			_ = r.ParseForm()
			req.Email = r.FormValue("email")
			req.TenantID = r.FormValue("tenant_id")
		} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_JSON", Title: "Bad Request", Detail: err.Error()})
			return
		}
		rawTok, err := app.Auth.RequestPasswordReset(r.Context(), strings.TrimSpace(req.TenantID), strings.TrimSpace(req.Email))
		if err == nil && rawTok != "" {
			resetURL := "/auth/reset-password?token=" + url.QueryEscape(rawTok)
			_, _ = app.SendPasswordResetEmail(r.Context(), mail.PasswordResetEmailParams{
				To:        strings.TrimSpace(req.Email),
				ResetURL:  resetURL,
				ExpiresIn: 30 * time.Minute,
			})
			if !app.IsStarted() && app.MailQueue != nil {
				_ = app.MailQueue.ProcessOne(r.Context())
			}
		}
		// Enumeration-safe uniform 200 OK response regardless of whether email exists.
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"accepted": true,
			"message":  "If an eligible account matches that address, password reset instructions have been sent.",
		})
	}).Name("auth.password.forgot").Default()

	app.Router.Post("/auth/reset-password", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Token       string `json:"token"`
			NewPassword string `json:"new_password"`
		}
		if isFormEncodedRequest(r) {
			_ = r.ParseForm()
			req.Token = r.FormValue("token")
			req.NewPassword = r.FormValue("new_password")
		} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_JSON", Title: "Bad Request", Detail: err.Error()})
			return
		}
		acct, err := app.Auth.CompletePasswordReset(r.Context(), strings.TrimSpace(req.Token), req.NewPassword)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "RESET_FAILED", Title: "Unprocessable Entity", Detail: err.Error()})
			return
		}
		if app.DB != nil {
			tCtx := r.Context()
			if acct.TenantID != "" {
				tCtx = store.WithTenant(tCtx, acct.TenantID)
			}
			_, _ = app.storeUpdate(tCtx, "users", acct.ID, store.Record{"security_epoch": acct.SecurityEpoch})
		}
		_ = app.PublishMandatoryAudit(r.Context(), "auth.password.reset_completed", map[string]any{
			"account_id":     acct.ID,
			"security_epoch": acct.SecurityEpoch,
		}, map[string]any{
			"tenant_id":     acct.TenantID,
			"actor_id":      acct.ID,
			"resource_type": "account",
			"resource_id":   acct.ID,
		})
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"reset":          true,
			"account_id":     acct.ID,
			"security_epoch": acct.SecurityEpoch,
		})
	}).Name("auth.password.reset").Default()

	app.Router.Post("/auth/email/verification-notification", func(w http.ResponseWriter, r *http.Request) {
		uid, _, _, _ := app.extractRealtimeIdentity(r.Context())
		if uid == "" {
			writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "")
			return
		}
		acct, err := app.Auth.Store().GetAccountByID(r.Context(), uid)
		if err != nil || acct == nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "ACCOUNT_NOT_FOUND", Title: "Not Found", Detail: "account not found"})
			return
		}
		if acct.EmailVerified || !acct.EmailVerifiedAt.IsZero() {
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"already_verified": true})
			return
		}
		rawTok, err := app.Auth.RequestEmailVerification(r.Context(), uid)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "VERIFICATION_REQUEST_FAILED", Title: "Unprocessable Entity", Detail: err.Error()})
			return
		}
		q := url.Values{}
		q.Set("token", rawTok)
		q.Set("uid", uid)
		verifyURL, _ := app.TemporarySignedRouteURL("auth.email.verify", 24*time.Hour, nil, q)
		_, _ = app.SendVerificationEmail(r.Context(), mail.VerificationEmailParams{
			To:              acct.Email,
			RecipientName:   acct.DisplayName,
			VerificationURL: verifyURL,
			ExpiresIn:       24 * time.Hour,
		})
		if !app.IsStarted() && app.MailQueue != nil {
			_ = app.MailQueue.ProcessOne(r.Context())
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"sent": true})
	}).Name("auth.verification.send").Default()
}

func (app *App) authorizeAdminResource(
	r *http.Request,
	spec AdminResourceSpec,
	operation string,
	recordID string,
	recordOwnerID string,
	recordTenantID string,
) (uid string, effectiveTenant string, isAdmin bool, allowed bool, status int, reason string) {
	uid, principalTenant, roles, isAdmin := app.extractRealtimeIdentity(r.Context())
	if uid == "" {
		return "", "", false, false, http.StatusUnauthorized, "authentication required"
	}
	effectiveTenant = principalTenant
	if effectiveTenant == "" {
		effectiveTenant = store.CurrentTenantID(r.Context())
	}
	if spec.TenantScoped && !isAdmin && recordTenantID != "" && effectiveTenant != "" && recordTenantID != effectiveTenant {
		return uid, effectiveTenant, false, false, http.StatusForbidden, "cross-tenant admin access denied"
	}
	if isAdmin {
		return uid, effectiveTenant, true, true, http.StatusOK, ""
	}
	if app.Access == nil {
		return uid, effectiveTenant, false, false, http.StatusForbidden, "authorization engine unavailable"
	}
	perm := spec.RequiredPermission
	if perm == "" {
		perm = "admin." + spec.Slug
	}
	actionName := perm + "." + operation
	resTenant := recordTenantID
	if resTenant == "" {
		resTenant = effectiveTenant
	}
	dec := app.evaluateAccess(r.Context(),
		access.Subject{ID: uid, TenantID: principalTenant, Roles: roles},
		actionName,
		access.Resource{Type: spec.Collection, ID: recordID, OwnerID: recordOwnerID, TenantID: resTenant},
	)
	if !dec.Allowed {
		// Also check coarse resource permission (e.g. "admin.users") so granting either fine or coarse works cleanly.
		decCoarse := app.evaluateAccess(r.Context(),
			access.Subject{ID: uid, TenantID: principalTenant, Roles: roles},
			perm,
			access.Resource{Type: spec.Collection, ID: recordID, OwnerID: recordOwnerID, TenantID: resTenant},
		)
		if !decCoarse.Allowed {
			return uid, effectiveTenant, false, false, http.StatusForbidden, fmt.Sprintf("missing permission %q", actionName)
		}
	}
	return uid, effectiveTenant, false, true, http.StatusOK, ""
}

func filterAllowedAdminFields(spec AdminResourceSpec, raw map[string]any) store.Record {
	clean := make(store.Record)
	allowedSet := make(map[string]bool, len(spec.AllowedFields))
	for _, f := range spec.AllowedFields {
		allowedSet[strings.TrimSpace(f)] = true
	}
	readOnlySet := map[string]bool{
		"id":         true,
		"tenant_id":  true,
		"created_at": true,
		"updated_at": true,
	}
	for _, f := range spec.ReadOnlyFields {
		readOnlySet[strings.TrimSpace(f)] = true
	}
	for k, v := range raw {
		key := strings.TrimSpace(k)
		if key == "" || readOnlySet[key] {
			continue
		}
		if len(allowedSet) > 0 && !allowedSet[key] {
			continue
		}
		clean[key] = v
	}
	return clean
}

func filterProjectedAdminRecord(spec AdminResourceSpec, rec store.Record) map[string]any {
	if rec == nil {
		return nil
	}
	visible := make(map[string]bool)
	visible["id"] = true
	visible["created_at"] = true
	visible["updated_at"] = true
	for _, f := range spec.AllowedFields {
		visible[strings.TrimSpace(f)] = true
	}
	for _, f := range spec.ReadOnlyFields {
		visible[strings.TrimSpace(f)] = true
	}
	out := make(map[string]any, len(visible))
	for k, v := range rec {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "password") || strings.Contains(lk, "secret") || strings.Contains(lk, "hash") {
			continue
		}
		if len(spec.AllowedFields) == 0 || visible[k] {
			out[k] = v
		}
	}
	return out
}

func (app *App) mountAdminResourceRoutes() {
	if app.Router == nil || app.AdminResources == nil {
		return
	}

	app.Router.Get("/admin/api/resources", func(w http.ResponseWriter, r *http.Request) {
		uid, _, _, _ := app.extractRealtimeIdentity(r.Context())
		if uid == "" {
			writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "")
			return
		}
		all := app.AdminResources.List()
		visible := make([]map[string]any, 0, len(all))
		for _, sp := range all {
			_, _, _, ok, _, _ := app.authorizeAdminResource(r, sp, "viewAny", "", "", "")
			if !ok {
				continue
			}
			actions := make([]map[string]any, 0, len(sp.Actions))
			for _, act := range sp.Actions {
				actions = append(actions, map[string]any{
					"name":                act.Name,
					"label":               act.Label,
					"confirm_destructive": act.ConfirmDestructive,
				})
			}
			visible = append(visible, map[string]any{
				"slug":              sp.Slug,
				"title":             sp.Title,
				"collection":        sp.Collection,
				"allowed_fields":    sp.AllowedFields,
				"searchable_fields": sp.SearchableFields,
				"sortable_fields":   sp.SortableFields,
				"confirm_delete":    sp.ConfirmDelete,
				"actions":           actions,
			})
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"resources": visible})
	}).Name("admin.resources.catalog")

	app.Router.Get("/admin/api/resources/:resource", func(w http.ResponseWriter, r *http.Request) {
		slug := router.Param(r, "resource")
		spec, exists := app.AdminResources.Lookup(slug)
		if !exists {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RESOURCE_NOT_FOUND", Title: "Not Found", Detail: "admin resource not registered"})
			return
		}
		_, effectiveTenant, _, allowed, status, reason := app.authorizeAdminResource(r, spec, "viewAny", "", "", "")
		if !allowed {
			writeRoutingAuthFailure(w, r, status, "FORBIDDEN", reason, "")
			return
		}

		qCtx := r.Context()
		if spec.TenantScoped && effectiveTenant != "" {
			qCtx = store.WithTenant(qCtx, effectiveTenant)
		}
		sortField := strings.TrimSpace(r.URL.Query().Get("sort"))
		desc := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dir"))) == "desc"
		if sortField != "" && !slices.Contains(spec.SortableFields, sortField) {
			sortField = ""
		}
		records, err := app.storeList(qCtx, spec.Collection, sortField, desc)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "QUERY_FAILED", Title: "Query Error", Detail: err.Error()})
			return
		}
		search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
		items := make([]map[string]any, 0, len(records))
		for _, rec := range records {
			if search != "" && len(spec.SearchableFields) > 0 {
				matched := false
				for _, sf := range spec.SearchableFields {
					if strings.Contains(strings.ToLower(fmt.Sprint(rec[sf])), search) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			items = append(items, filterProjectedAdminRecord(spec, rec))
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"resource": spec.Slug,
			"total":    len(items),
			"items":    items,
		})
	}).Name("admin.resources.index")

	app.Router.Post("/admin/api/resources/:resource", func(w http.ResponseWriter, r *http.Request) {
		slug := router.Param(r, "resource")
		spec, exists := app.AdminResources.Lookup(slug)
		if !exists {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RESOURCE_NOT_FOUND", Title: "Not Found", Detail: "admin resource not registered"})
			return
		}
		uid, effectiveTenant, _, allowed, status, reason := app.authorizeAdminResource(r, spec, "create", "", "", "")
		if !allowed {
			writeRoutingAuthFailure(w, r, status, "FORBIDDEN", reason, "")
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_JSON", Title: "Bad Request", Detail: err.Error()})
			return
		}
		sanitized := filterAllowedAdminFields(spec, body)
		if len(sanitized) == 0 {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "NO_ALLOWED_FIELDS", Title: "Unprocessable Entity", Detail: "no permitted fields supplied"})
			return
		}
		qCtx := r.Context()
		if spec.TenantScoped && effectiveTenant != "" {
			qCtx = store.WithTenant(qCtx, effectiveTenant)
			sanitized["tenant_id"] = effectiveTenant
		}
		created, err := app.storeInsert(qCtx, spec.Collection, sanitized)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "CREATE_FAILED", Title: "Create Error", Detail: err.Error()})
			return
		}
		createdID, _ := created["id"].(string)
		if auditErr := app.PublishMandatoryAudit(r.Context(), "admin.resource.created", map[string]any{
			"resource": spec.Slug,
			"id":       createdID,
			"fields":   sanitized,
		}, map[string]any{
			"actor_id":      uid,
			"tenant_id":     effectiveTenant,
			"resource_type": spec.Collection,
			"resource_id":   createdID,
		}); auditErr != nil {
			_ = app.storeDelete(qCtx, spec.Collection, createdID)
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "AUDIT_FAILURE", Title: "Mandatory Audit Failed", Detail: auditErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"item": filterProjectedAdminRecord(spec, created)})
	}).Name("admin.resources.store")

	app.Router.Get("/admin/api/resources/:resource/:id", func(w http.ResponseWriter, r *http.Request) {
		slug := router.Param(r, "resource")
		id := router.Param(r, "id")
		spec, exists := app.AdminResources.Lookup(slug)
		if !exists {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RESOURCE_NOT_FOUND", Title: "Not Found", Detail: "admin resource not registered"})
			return
		}
		_, effectiveTenant, _, preAllowed, preStatus, preReason := app.authorizeAdminResource(r, spec, "view", id, "", "")
		if !preAllowed && preStatus == http.StatusUnauthorized {
			writeRoutingAuthFailure(w, r, preStatus, "UNAUTHENTICATED", preReason, "")
			return
		}
		qCtx := r.Context()
		if spec.TenantScoped && effectiveTenant != "" {
			qCtx = store.WithTenant(qCtx, effectiveTenant)
		}
		rec, err := app.storeFindByID(qCtx, spec.Collection, id)
		if err != nil || rec == nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RECORD_NOT_FOUND", Title: "Not Found", Detail: "record not found"})
			return
		}
		ownerID, _ := rec["owner_id"].(string)
		recTenant, _ := rec["tenant_id"].(string)
		_, _, _, allowed, status, reason := app.authorizeAdminResource(r, spec, "view", id, ownerID, recTenant)
		if !allowed {
			writeRoutingAuthFailure(w, r, status, "FORBIDDEN", reason, "")
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"item": filterProjectedAdminRecord(spec, rec)})
	}).Name("admin.resources.show")

	app.Router.Patch("/admin/api/resources/:resource/:id", func(w http.ResponseWriter, r *http.Request) {
		slug := router.Param(r, "resource")
		id := router.Param(r, "id")
		spec, exists := app.AdminResources.Lookup(slug)
		if !exists {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RESOURCE_NOT_FOUND", Title: "Not Found", Detail: "admin resource not registered"})
			return
		}
		uid, effectiveTenant, _, preAllowed, preStatus, preReason := app.authorizeAdminResource(r, spec, "update", id, "", "")
		if !preAllowed && preStatus == http.StatusUnauthorized {
			writeRoutingAuthFailure(w, r, preStatus, "UNAUTHENTICATED", preReason, "")
			return
		}
		qCtx := r.Context()
		if spec.TenantScoped && effectiveTenant != "" {
			qCtx = store.WithTenant(qCtx, effectiveTenant)
		}
		existing, err := app.storeFindByID(qCtx, spec.Collection, id)
		if err != nil || existing == nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RECORD_NOT_FOUND", Title: "Not Found", Detail: "record not found"})
			return
		}
		ownerID, _ := existing["owner_id"].(string)
		recTenant, _ := existing["tenant_id"].(string)
		_, _, _, allowed, status, reason := app.authorizeAdminResource(r, spec, "update", id, ownerID, recTenant)
		if !allowed {
			writeRoutingAuthFailure(w, r, status, "FORBIDDEN", reason, "")
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_JSON", Title: "Bad Request", Detail: err.Error()})
			return
		}
		sanitized := filterAllowedAdminFields(spec, body)
		if len(sanitized) == 0 {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "NO_ALLOWED_FIELDS", Title: "Unprocessable Entity", Detail: "no permitted fields supplied"})
			return
		}
		if auditErr := app.PublishMandatoryAudit(r.Context(), "admin.resource.updated", map[string]any{
			"resource": spec.Slug,
			"id":       id,
			"changes":  sanitized,
		}, map[string]any{
			"actor_id":      uid,
			"tenant_id":     effectiveTenant,
			"resource_type": spec.Collection,
			"resource_id":   id,
		}); auditErr != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "AUDIT_FAILURE", Title: "Mandatory Audit Failed", Detail: auditErr.Error()})
			return
		}
		updated, err := app.storeUpdate(qCtx, spec.Collection, id, sanitized)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "UPDATE_FAILED", Title: "Update Error", Detail: err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"item": filterProjectedAdminRecord(spec, updated)})
	}).Name("admin.resources.update")

	app.Router.Delete("/admin/api/resources/:resource/:id", func(w http.ResponseWriter, r *http.Request) {
		slug := router.Param(r, "resource")
		id := router.Param(r, "id")
		spec, exists := app.AdminResources.Lookup(slug)
		if !exists {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RESOURCE_NOT_FOUND", Title: "Not Found", Detail: "admin resource not registered"})
			return
		}
		uid, effectiveTenant, _, preAllowed, preStatus, preReason := app.authorizeAdminResource(r, spec, "delete", id, "", "")
		if !preAllowed && preStatus == http.StatusUnauthorized {
			writeRoutingAuthFailure(w, r, preStatus, "UNAUTHENTICATED", preReason, "")
			return
		}
		qCtx := r.Context()
		if spec.TenantScoped && effectiveTenant != "" {
			qCtx = store.WithTenant(qCtx, effectiveTenant)
		}
		existing, err := app.storeFindByID(qCtx, spec.Collection, id)
		if err != nil || existing == nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RECORD_NOT_FOUND", Title: "Not Found", Detail: "record not found"})
			return
		}
		ownerID, _ := existing["owner_id"].(string)
		recTenant, _ := existing["tenant_id"].(string)
		_, _, _, allowed, status, reason := app.authorizeAdminResource(r, spec, "delete", id, ownerID, recTenant)
		if !allowed {
			writeRoutingAuthFailure(w, r, status, "FORBIDDEN", reason, "")
			return
		}
		if spec.ConfirmDelete {
			confirmed := r.URL.Query().Get("confirm") == "true"
			if !confirmed && r.ContentLength > 0 {
				var body struct {
					Confirm bool `json:"confirm"`
				}
				if json.NewDecoder(r.Body).Decode(&body) == nil && body.Confirm {
					confirmed = true
				}
			}
			if !confirmed {
				_ = writeMVCProblem(w, r, mvcProblem{
					Status: http.StatusUnprocessableEntity,
					Code:   "CONFIRMATION_REQUIRED",
					Title:  "Confirmation Required",
					Detail: "destructive delete requires explicit confirm=true",
				})
				return
			}
		}
		if auditErr := app.PublishMandatoryAudit(r.Context(), "admin.resource.deleted", map[string]any{
			"resource": spec.Slug,
			"id":       id,
		}, map[string]any{
			"actor_id":      uid,
			"tenant_id":     effectiveTenant,
			"resource_type": spec.Collection,
			"resource_id":   id,
		}); auditErr != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "AUDIT_FAILURE", Title: "Mandatory Audit Failed", Detail: auditErr.Error()})
			return
		}
		if err := app.storeDelete(qCtx, spec.Collection, id); err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "DELETE_FAILED", Title: "Delete Error", Detail: err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
	}).Name("admin.resources.destroy")

	app.Router.Post("/admin/api/resources/:resource/:id/actions/:action", func(w http.ResponseWriter, r *http.Request) {
		slug := router.Param(r, "resource")
		id := router.Param(r, "id")
		actionName := router.Param(r, "action")
		spec, exists := app.AdminResources.Lookup(slug)
		if !exists {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RESOURCE_NOT_FOUND", Title: "Not Found", Detail: "admin resource not registered"})
			return
		}
		act, actExists := spec.Actions[actionName]
		if !actExists || act.Handler == nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "ACTION_NOT_FOUND", Title: "Not Found", Detail: "admin action not registered"})
			return
		}
		uid, effectiveTenant, isAdmin, preAllowed, preStatus, preReason := app.authorizeAdminResource(r, spec, actionName, id, "", "")
		if !preAllowed && preStatus == http.StatusUnauthorized {
			writeRoutingAuthFailure(w, r, preStatus, "UNAUTHENTICATED", preReason, "")
			return
		}
		qCtx := r.Context()
		if spec.TenantScoped && effectiveTenant != "" {
			qCtx = store.WithTenant(qCtx, effectiveTenant)
		}
		existing, err := app.storeFindByID(qCtx, spec.Collection, id)
		if err != nil || existing == nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusNotFound, Code: "RECORD_NOT_FOUND", Title: "Not Found", Detail: "record not found"})
			return
		}
		ownerID, _ := existing["owner_id"].(string)
		recTenant, _ := existing["tenant_id"].(string)
		if !isAdmin {
			if act.RequiredPermission != "" && app.Access != nil {
				_, principalTenant, roles, _ := app.extractRealtimeIdentity(r.Context())
				dec := app.evaluateAccess(r.Context(),
					access.Subject{ID: uid, TenantID: principalTenant, Roles: roles},
					act.RequiredPermission,
					access.Resource{Type: spec.Collection, ID: id, OwnerID: ownerID, TenantID: recTenant},
				)
				if !dec.Allowed {
					writeRoutingAuthFailure(w, r, http.StatusForbidden, "FORBIDDEN", fmt.Sprintf("missing action permission %q", act.RequiredPermission), "")
					return
				}
			} else {
				_, _, _, allowed, status, reason := app.authorizeAdminResource(r, spec, actionName, id, ownerID, recTenant)
				if !allowed {
					writeRoutingAuthFailure(w, r, status, "FORBIDDEN", reason, "")
					return
				}
			}
		}

		var input map[string]any
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusBadRequest, Code: "INVALID_JSON", Title: "Bad Request", Detail: err.Error()})
				return
			}
		}
		if act.ConfirmDestructive {
			confirmed, _ := input["confirm"].(bool)
			if !confirmed && r.URL.Query().Get("confirm") == "true" {
				confirmed = true
			}
			if !confirmed {
				_ = writeMVCProblem(w, r, mvcProblem{
					Status: http.StatusUnprocessableEntity,
					Code:   "CONFIRMATION_REQUIRED",
					Title:  "Confirmation Required",
					Detail: fmt.Sprintf("destructive action %q requires confirm=true", act.Name),
				})
				return
			}
		}

		if auditErr := app.PublishMandatoryAudit(r.Context(), "admin.resource.action."+act.Name, map[string]any{
			"resource": spec.Slug,
			"id":       id,
			"action":   act.Name,
			"input":    input,
		}, map[string]any{
			"actor_id":      uid,
			"tenant_id":     effectiveTenant,
			"resource_type": spec.Collection,
			"resource_id":   id,
		}); auditErr != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusInternalServerError, Code: "AUDIT_FAILURE", Title: "Mandatory Audit Failed", Detail: auditErr.Error()})
			return
		}

		result, err := act.Handler(qCtx, app, existing, input)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{Status: http.StatusUnprocessableEntity, Code: "ACTION_FAILED", Title: "Action Error", Detail: err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"action": act.Name,
			"id":     id,
			"result": result,
		})
	}).Name("admin.resources.action")

	// Server-rendered accessible HTML administration table view enhanced with SDSPA outlet support.
	app.Router.Get("/admin/resources/:resource", func(w http.ResponseWriter, r *http.Request) {
		if app.AdminPanel != nil {
			app.AdminPanel.ServeHTTP(w, r)
			return
		}
		slug := router.Param(r, "resource")
		spec, exists := app.AdminResources.Lookup(slug)
		if !exists {
			http.NotFound(w, r)
			return
		}
		_, effectiveTenant, _, allowed, status, reason := app.authorizeAdminResource(r, spec, "viewAny", "", "", "")
		if !allowed {
			writeRoutingAuthFailure(w, r, status, "FORBIDDEN", reason, "/login")
			return
		}
		qCtx := r.Context()
		if spec.TenantScoped && effectiveTenant != "" {
			qCtx = store.WithTenant(qCtx, effectiveTenant)
		}
		records, _ := app.storeList(qCtx, spec.Collection, "", false)

		cols := append([]string{"id"}, spec.AllowedFields...)
		var b strings.Builder
		b.WriteString("<!DOCTYPE html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><title>Admin — ")
		b.WriteString(html.EscapeString(spec.Title))
		b.WriteString("</title></head><body>\n<main data-sdspa-outlet=\"main\" aria-labelledby=\"admin-heading\">\n")
		b.WriteString("<h1 id=\"admin-heading\">")
		b.WriteString(html.EscapeString(spec.Title))
		b.WriteString("</h1>\n<table><thead><tr>")
		for _, c := range cols {
			b.WriteString("<th scope=\"col\">")
			b.WriteString(html.EscapeString(c))
			b.WriteString("</th>")
		}
		b.WriteString("</tr></thead><tbody>")
		for _, rec := range records {
			proj := filterProjectedAdminRecord(spec, rec)
			b.WriteString("<tr>")
			for _, c := range cols {
				val := ""
				if proj[c] != nil {
					val = fmt.Sprint(proj[c])
				}
				b.WriteString("<td>")
				b.WriteString(html.EscapeString(val))
				b.WriteString("</td>")
			}
			b.WriteString("</tr>")
		}
		b.WriteString("</tbody></table>\n</main></body></html>")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(b.String()))
	}).Name("admin.resources.page")
}
