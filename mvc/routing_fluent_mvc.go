package mvc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
)

var (
	// ErrInvalidRouteSignature indicates a missing or forged HMAC signature on a signed URL.
	ErrInvalidRouteSignature = errors.New("mvc/routing: invalid or missing URL signature")
	// ErrExpiredRouteSignature indicates a signed URL whose Unix expiration timestamp has passed.
	ErrExpiredRouteSignature = errors.New("mvc/routing: signed URL has expired")
)

type boundRecordContextKey struct {
	param string
}

// TransportRouteCatalog aggregates route definitions, conflict diagnostics, and validation state
// across HTTP, WebSocket (MessageDispatcher), and TCP/UDP (CommandDispatcher).
type TransportRouteCatalog struct {
	HTTPRoutes       []router.RouteInfo         `json:"http_routes"`
	MessageRoutes    []router.DispatchRouteInfo `json:"message_routes"`
	CommandRoutes    []router.DispatchRouteInfo `json:"command_routes"`
	HTTPConflicts    []string                   `json:"http_conflicts,omitempty"`
	MessageConflicts []string                   `json:"message_conflicts,omitempty"`
	CommandConflicts []string                   `json:"command_conflicts,omitempty"`
	ValidationErrors []string                   `json:"validation_errors,omitempty"`
	Valid            bool                       `json:"valid"`
}

func wantsJSONResponse(r *http.Request) bool {
	if r == nil {
		return false
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	return strings.Contains(accept, "application/json") ||
		strings.Contains(ct, "application/json") ||
		strings.HasPrefix(r.URL.Path, "/api/") ||
		strings.HasPrefix(r.URL.Path, "/oauth/") ||
		strings.HasPrefix(r.URL.Path, "/admin/api/")
}

func writeRoutingAuthFailure(w http.ResponseWriter, r *http.Request, status int, code, message, redirectTo string) {
	if !wantsJSONResponse(r) && redirectTo != "" && status == http.StatusUnauthorized && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		http.Redirect(w, r, redirectTo, http.StatusSeeOther)
		return
	}
	_ = writeMVCProblem(w, r, mvcProblem{
		Status: status,
		Code:   code,
		Title:  http.StatusText(status),
		Detail: message,
	})
}

// configureMVCRoutingDefaults registers Laravel-inspired named middleware aliases and groups
// ("web", "api", "admin", "auth", "guest", "verified", "csrf", "throttle", "aal2") directly on app.Router.
func (app *App) configureMVCRoutingDefaults() {
	if app == nil || app.Router == nil {
		return
	}

	authMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, _, _, _ := app.extractRealtimeIdentity(r.Context())
			if uid == "" {
				writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "/login")
				return
			}
			next.ServeHTTP(w, r)
		})
	}

	guestMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, _, _, _ := app.extractRealtimeIdentity(r.Context())
			if uid != "" {
				if !wantsJSONResponse(r) && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
					http.Redirect(w, r, "/", http.StatusSeeOther)
					return
				}
				writeRoutingAuthFailure(w, r, http.StatusForbidden, "ALREADY_AUTHENTICATED", "guest-only route", "")
				return
			}
			next.ServeHTTP(w, r)
		})
	}

	verifiedMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, _, _, isAdmin := app.extractRealtimeIdentity(r.Context())
			if uid == "" {
				writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "/login")
				return
			}
			if isAdmin {
				next.ServeHTTP(w, r)
				return
			}
			verified := false
			if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil && sp.Attributes != nil {
				if sp.Attributes["email_verified"] == "true" {
					verified = true
				}
			}
			if !verified && app.Auth != nil && app.Auth.Store() != nil {
				if acct, err := app.Auth.Store().GetAccountByID(r.Context(), uid); err == nil && acct != nil && (acct.EmailVerified || !acct.EmailVerifiedAt.IsZero()) {
					verified = true
				}
			}
			if !verified {
				writeRoutingAuthFailure(w, r, http.StatusForbidden, "EMAIL_UNVERIFIED", "verified email address required", "")
				return
			}
			next.ServeHTTP(w, r)
		})
	}

	adminMW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, tenantID, roles, isAdmin := app.extractRealtimeIdentity(r.Context())
			if uid == "" {
				writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "/login")
				return
			}
			if !isAdmin {
				allowed := false
				if app.Access != nil {
					dec := app.evaluateAccess(r.Context(),
						access.Subject{ID: uid, TenantID: tenantID, Roles: roles},
						"admin.access",
						access.Resource{Type: "admin_panel", ID: r.URL.Path, TenantID: tenantID},
					)
					allowed = dec.Allowed
				}
				if !allowed {
					writeRoutingAuthFailure(w, r, http.StatusForbidden, "FORBIDDEN", "administrator authorization required", "")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}

	aal2MW := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, _, _, _ := app.extractRealtimeIdentity(r.Context())
			if uid == "" {
				writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "/login")
				return
			}
			hasAAL2 := false
			if ap, ok := auth.PrincipalFromContext(r.Context()); ok && ap.IsMFAVerified() {
				hasAAL2 = true
			}
			if !hasAAL2 {
				if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil && sp.Attributes != nil {
					if sp.Attributes["aal"] == string(auth.AssuranceAAL2) || sp.Attributes["mfa_verified"] == "true" {
						hasAAL2 = true
					}
				}
			}
			if !hasAAL2 {
				writeRoutingAuthFailure(w, r, http.StatusForbidden, "STEP_UP_MFA_REQUIRED", "multi-factor assurance (AAL2) required", "")
				return
			}
			next.ServeHTTP(w, r)
		})
	}

	csrfMW := func(next http.Handler) http.Handler {
		if app.CSRF != nil {
			return app.CSRF.Middleware(next)
		}
		return next
	}

	throttleMW := func(next http.Handler) http.Handler {
		if app.RateLimiter != nil {
			return app.RateLimiter.Middleware(next)
		}
		return next
	}

	signedMW := app.RequireValidSignatureMiddleware()

	app.Router.AliasMiddleware("auth", authMW)
	app.Router.AliasMiddleware("guest", guestMW)
	app.Router.AliasMiddleware("verified", verifiedMW)
	app.Router.AliasMiddleware("admin", adminMW)
	app.Router.AliasMiddleware("aal2", aal2MW)
	app.Router.AliasMiddleware("csrf", csrfMW)
	app.Router.AliasMiddleware("throttle", throttleMW)
	app.Router.AliasMiddleware("signed", signedMW)

	app.Router.MiddlewareGroup("web", csrfMW)
	app.Router.MiddlewareGroup("api", throttleMW)
	app.Router.MiddlewareGroup("admin", authMW, adminMW)
}

// CanMiddleware returns a route/group middleware enforcing app.Access authorization on action and resourceType.
// If paramName is non-empty, the matched route parameter value is attached as Resource.ID.
func (app *App) CanMiddleware(action, resourceType, paramName string) router.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, tenantID, roles, isAdmin := app.extractRealtimeIdentity(r.Context())
			if uid == "" {
				writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "/login")
				return
			}
			if isAdmin {
				next.ServeHTTP(w, r)
				return
			}
			resID := ""
			if strings.TrimSpace(paramName) != "" {
				resID = router.Param(r, paramName)
			}
			if app.Access == nil {
				writeRoutingAuthFailure(w, r, http.StatusForbidden, "FORBIDDEN", "authorization engine unavailable", "")
				return
			}
			dec := app.evaluateAccess(r.Context(),
				access.Subject{ID: uid, TenantID: tenantID, Roles: roles},
				action,
				access.Resource{Type: resourceType, ID: resID, TenantID: tenantID},
			)
			if !dec.Allowed {
				writeRoutingAuthFailure(w, r, http.StatusForbidden, "FORBIDDEN", "insufficient permissions", "")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// BindStoreRecord resolves route parameter paramName against collection in app.DB (scoped to the
// request's active tenant), returning 404 Not Found if missing and optionally enforcing app.Access
// on action ("view", "update", "delete") before attaching the store.Record into r.Context().
func (app *App) BindStoreRecord(collection, paramName, action string) router.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawID := strings.TrimSpace(router.Param(r, paramName))
			if rawID == "" {
				_ = writeMVCProblem(w, r, mvcProblem{
					Status: http.StatusNotFound,
					Code:   "RECORD_NOT_FOUND",
					Title:  "Not Found",
					Detail: fmt.Sprintf("missing route parameter %q", paramName),
				})
				return
			}
			rec, err := app.storeFindByID(r.Context(), collection, rawID)
			if err != nil || rec == nil {
				_ = writeMVCProblem(w, r, mvcProblem{
					Status: http.StatusNotFound,
					Code:   "RECORD_NOT_FOUND",
					Title:  "Not Found",
					Detail: fmt.Sprintf("%s %q not found", collection, rawID),
				})
				return
			}
			if strings.TrimSpace(action) != "" {
				uid, tenantID, roles, isAdmin := app.extractRealtimeIdentity(r.Context())
				if uid == "" {
					writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "/login")
					return
				}
				if !isAdmin && app.Access != nil {
					ownerID, _ := rec["owner_id"].(string)
					if ownerID == "" {
						ownerID, _ = rec["user_id"].(string)
					}
					recTenant, _ := rec["tenant_id"].(string)
					if recTenant == "" {
						recTenant = tenantID
					}
					dec := app.evaluateAccess(r.Context(),
						access.Subject{ID: uid, TenantID: tenantID, Roles: roles},
						action,
						access.Resource{Type: collection, ID: rawID, OwnerID: ownerID, TenantID: recTenant},
					)
					if !dec.Allowed {
						writeRoutingAuthFailure(w, r, http.StatusForbidden, "FORBIDDEN", "not authorized to access bound record", "")
						return
					}
				}
			}
			ctx := context.WithValue(r.Context(), boundRecordContextKey{param: paramName}, rec)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// BoundStoreRecordFromContext retrieves a store.Record bound by BindStoreRecord(collection, paramName, ...).
func BoundStoreRecordFromContext(ctx context.Context, paramName string) (store.Record, bool) {
	if ctx == nil {
		return nil, false
	}
	rec, ok := ctx.Value(boundRecordContextKey{param: paramName}).(store.Record)
	return rec, ok && rec != nil
}

// BindAuthorizedModel resolves a typed domain model *T from route parameter paramName via loader,
// returning 404 when loader returns (nil, nil) or store.ErrNotFound, and enforcing app.Access when action != "".
func BindAuthorizedModel[T any](
	app *App,
	paramName string,
	resourceType string,
	action string,
	loader func(ctx context.Context, tenantID, rawID string) (*T, error),
) router.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawID := strings.TrimSpace(router.Param(r, paramName))
			if rawID == "" || loader == nil {
				_ = writeMVCProblem(w, r, mvcProblem{
					Status: http.StatusNotFound,
					Code:   "MODEL_NOT_FOUND",
					Title:  "Not Found",
					Detail: "bound model identifier missing",
				})
				return
			}
			uid, tenantID, roles, isAdmin := app.extractRealtimeIdentity(r.Context())
			if strings.TrimSpace(action) != "" && uid == "" {
				writeRoutingAuthFailure(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "/login")
				return
			}
			model, err := loader(r.Context(), tenantID, rawID)
			if err != nil || model == nil {
				_ = writeMVCProblem(w, r, mvcProblem{
					Status: http.StatusNotFound,
					Code:   "MODEL_NOT_FOUND",
					Title:  "Not Found",
					Detail: fmt.Sprintf("%s %q not found", resourceType, rawID),
				})
				return
			}
			if strings.TrimSpace(action) != "" && !isAdmin && app != nil && app.Access != nil {
				dec := app.evaluateAccess(r.Context(),
					access.Subject{ID: uid, TenantID: tenantID, Roles: roles},
					action,
					access.Resource{Type: resourceType, ID: rawID, TenantID: tenantID},
				)
				if !dec.Allowed {
					writeRoutingAuthFailure(w, r, http.StatusForbidden, "FORBIDDEN", "model access denied", "")
					return
				}
			}
			ctx := context.WithValue(r.Context(), boundRecordContextKey{param: paramName}, model)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// BoundModelFromContext retrieves a typed *T bound by BindAuthorizedModel[T].
func BoundModelFromContext[T any](ctx context.Context, paramName string) (*T, bool) {
	if ctx == nil {
		return nil, false
	}
	m, ok := ctx.Value(boundRecordContextKey{param: paramName}).(*T)
	return m, ok && m != nil
}

func (app *App) signedURLKey() []byte {
	base := app.EventFabricSecret
	if len(base) == 0 && app.Config != nil {
		base = []byte(app.Config.String("APP_SECRET", "rawgo-dev-signed-url-fallback-secret"))
	}
	mac := hmac.New(sha256.New, base)
	_, _ = mac.Write([]byte("rawgo-mvc-signed-url-v1"))
	return mac.Sum(nil)
}

func canonicalSignedURLPayload(method, cleanPath string, q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		if k == "signature" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(strings.ToUpper(strings.TrimSpace(method)))
	b.WriteByte('\n')
	b.WriteString(cleanPath)
	b.WriteByte('\n')
	for i, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for j, v := range vals {
			if i > 0 || j > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k))
			b.WriteByte('=')
			b.WriteString(url.QueryEscape(v))
		}
	}
	return b.String()
}

func (app *App) computeURLSignature(method, cleanPath string, q url.Values) string {
	mac := hmac.New(sha256.New, app.signedURLKey())
	_, _ = mac.Write([]byte(canonicalSignedURLPayload(method, cleanPath, q)))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignedRouteURL generates a named route URL protected by an HMAC-SHA256 `signature` query parameter
// bound to HTTP GET, the exact resolved path, and all query parameters.
func (app *App) SignedRouteURL(name string, params map[string]string, query url.Values) (string, error) {
	return app.buildSignedRouteURL(http.MethodGet, name, 0, params, query)
}

// TemporarySignedRouteURL generates a named route URL protected by an HMAC-SHA256 `signature`
// and an `expires` Unix timestamp valid for ttl from time.Now().UTC().
func (app *App) TemporarySignedRouteURL(name string, ttl time.Duration, params map[string]string, query url.Values) (string, error) {
	if ttl <= 0 {
		return "", errors.New("mvc/routing: temporary signed URL ttl must be positive")
	}
	return app.buildSignedRouteURL(http.MethodGet, name, time.Now().UTC().Add(ttl).Unix(), params, query)
}

func (app *App) buildSignedRouteURL(method, name string, expiresUnix int64, params map[string]string, query url.Values) (string, error) {
	if app == nil || app.Router == nil {
		return "", errors.New("mvc/routing: router not initialized")
	}
	clonedQuery := make(url.Values, len(query)+2)
	for k, vals := range query {
		if k == "signature" {
			continue
		}
		clonedQuery[k] = append([]string(nil), vals...)
	}
	if expiresUnix > 0 {
		clonedQuery.Set("expires", strconv.FormatInt(expiresUnix, 10))
	}
	rawURL, err := app.Router.URLQuery(name, params, clonedQuery)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	q := parsed.Query()
	sig := app.computeURLSignature(method, parsed.Path, q)
	q.Set("signature", sig)
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

// VerifySignedRequest validates the `signature` (and optional `expires`) query parameter on r
// using constant-time HMAC-SHA256 comparison.
func (app *App) VerifySignedRequest(r *http.Request) error {
	if app == nil || r == nil || r.URL == nil {
		return ErrInvalidRouteSignature
	}
	q := r.URL.Query()
	providedHex := strings.TrimSpace(q.Get("signature"))
	if providedHex == "" {
		return ErrInvalidRouteSignature
	}
	providedBytes, err := hex.DecodeString(providedHex)
	if err != nil {
		return ErrInvalidRouteSignature
	}
	expectedHex := app.computeURLSignature(r.Method, r.URL.Path, q)
	expectedBytes, _ := hex.DecodeString(expectedHex)
	if !hmac.Equal(providedBytes, expectedBytes) {
		return ErrInvalidRouteSignature
	}
	if expStr := strings.TrimSpace(q.Get("expires")); expStr != "" {
		expUnix, err := strconv.ParseInt(expStr, 10, 64)
		if err != nil {
			return ErrInvalidRouteSignature
		}
		if time.Now().UTC().Unix() > expUnix {
			return ErrExpiredRouteSignature
		}
	}
	return nil
}

// RequireValidSignatureMiddleware rejects requests lacking a valid (and non-expired) HMAC URL signature with 403 Forbidden.
func (app *App) RequireValidSignatureMiddleware() router.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := app.VerifySignedRequest(r); err != nil {
				code := "INVALID_SIGNATURE"
				if errors.Is(err, ErrExpiredRouteSignature) {
					code = "EXPIRED_SIGNATURE"
				}
				_ = writeMVCProblem(w, r, mvcProblem{
					Status: http.StatusForbidden,
					Code:   code,
					Title:  "Forbidden",
					Detail: err.Error(),
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RegisterLiveComponentRoute registers a server-authoritative Live component factory on app.LiveEngine
// and mounts an SSR + WebSocket-hydratable HTTP GET route with structured route metadata.
func (app *App) RegisterLiveComponentRoute(
	pattern string,
	routeName string,
	componentName string,
	factory live.Factory,
	mw ...router.Middleware,
) *router.RouteBuilder {
	if app.LiveEngine != nil && factory != nil {
		app.LiveEngine.Register(componentName, factory)
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if app.LiveEngine == nil {
			http.Error(w, "LiveEngine unavailable", http.StatusServiceUnavailable)
			return
		}
		lp := app.ExtractLivePrincipal(r)
		params := make(map[string]any)
		for k, v := range router.ParamsFromContext(r.Context()) {
			params[k] = v
		}
		for k, vals := range r.URL.Query() {
			if len(vals) > 0 {
				params[k] = vals[0]
			}
		}
		res, err := app.LiveEngine.Mount(live.ContextWithPrincipal(r.Context(), lp), w, r, componentName, "", params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		bootHead := app.LiveEngine.BootHeadHTML(w, r)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<title>%s</title>\n%s\n</head>\n<body>\n<main data-sdspa-outlet=\"main\">%s</main>\n</body>\n</html>",
			html.EscapeString(componentName), string(bootHead), string(res.HTML))
	})
	rb := app.Router.Get(pattern, h, mw...).
		Meta("rawgo.kind", "live_component").
		Meta("live.component", componentName)
	if strings.TrimSpace(routeName) != "" {
		rb.Name(routeName)
	}
	return rb
}

// RegisterSDSPAPageRoute registers a cohesive SDSPA route serving full SSR HTML on initial browser loads
// and minimal outlet fragments on SDSPA client navigations via app.SDSPA.RenderPage.
func (app *App) RegisterSDSPAPageRoute(
	pattern string,
	routeName string,
	layoutName string,
	outletName string,
	loader func(r *http.Request) (title string, bodyHTML string, err error),
	mw ...router.Middleware,
) *router.RouteBuilder {
	if strings.TrimSpace(layoutName) == "" {
		layoutName = "app"
	}
	if strings.TrimSpace(outletName) == "" {
		outletName = "main"
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		title, bodyHTML, err := loader(r)
		if err != nil {
			_ = writeMVCProblem(w, r, mvcProblem{
				Status: http.StatusInternalServerError,
				Code:   "SDSPA_RENDER_ERROR",
				Title:  "Internal Server Error",
				Detail: err.Error(),
			})
			return
		}
		if app.SDSPA == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html><head><title>%s</title></head><body><main id=%q>%s</main></body></html>",
				html.EscapeString(title), outletName, bodyHTML)
			return
		}
		_ = app.SDSPA.RenderPage(w, r, sdspa.Page{
			Title:  title,
			Layout: layoutName,
			Outlets: map[string]string{
				outletName: bodyHTML,
			},
			ShellFunc: func(outlets map[string]template.HTML, headExtra template.HTML) (string, error) {
				sdspaHead := app.SDSPA.HeadHTMLForRequest(r, security.CSPNonceFromContext(r.Context()))
				return fmt.Sprintf(
					"<!DOCTYPE html>\n<html lang=\"en\" data-sdspa-layout=%q>\n<head>\n<meta charset=\"utf-8\">\n<title>%s</title>\n%s\n%s\n</head>\n<body>\n<main id=%q data-sdspa-outlet=%q>%s</main>\n</body>\n</html>",
					layoutName,
					html.EscapeString(title),
					string(sdspaHead),
					string(headExtra),
					outletName,
					outletName,
					string(outlets[outletName]),
				), nil
			},
		})
	})
	rb := app.Router.Get(pattern, h, mw...).
		Meta("rawgo.kind", "sdspa_page").
		Meta("sdspa.layout", layoutName).
		Meta("sdspa.outlet", outletName)
	if strings.TrimSpace(routeName) != "" {
		rb.Name(routeName)
	}
	return rb
}

// InspectAllTransports collects HTTP routes, WebSocket message routes, TCP/UDP command routes,
// conflict diagnostics, and validation errors across all MVC dispatchers.
func (app *App) InspectAllTransports() TransportRouteCatalog {
	cat := TransportRouteCatalog{Valid: true}
	if app == nil {
		cat.Valid = false
		cat.ValidationErrors = []string{"mvc: app is nil"}
		return cat
	}
	if app.Router != nil {
		cat.HTTPRoutes = app.Router.Routes()
		cat.HTTPConflicts = app.Router.Conflicts()
		if err := app.Router.Validate(); err != nil {
			cat.Valid = false
			cat.ValidationErrors = append(cat.ValidationErrors, "http: "+err.Error())
		}
	}
	if app.MessageDispatcher != nil {
		cat.MessageRoutes = app.MessageDispatcher.Routes()
		cat.MessageConflicts = app.MessageDispatcher.Conflicts()
		if err := app.MessageDispatcher.Validate(); err != nil {
			cat.Valid = false
			cat.ValidationErrors = append(cat.ValidationErrors, "ws/message: "+err.Error())
		}
	}
	if app.CommandDispatcher != nil {
		cat.CommandRoutes = app.CommandDispatcher.Routes()
		cat.CommandConflicts = app.CommandDispatcher.Conflicts()
		if err := app.CommandDispatcher.Validate(); err != nil {
			cat.Valid = false
			cat.ValidationErrors = append(cat.ValidationErrors, "tcp/udp/command: "+err.Error())
		}
	}
	if len(cat.HTTPConflicts) > 0 || len(cat.MessageConflicts) > 0 || len(cat.CommandConflicts) > 0 {
		cat.Valid = false
	}
	return cat
}
