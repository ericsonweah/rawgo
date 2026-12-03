package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Application Passwords Admin Delegation & Native WP REST API v2 (`/wp-json/wp/v2/*`)
// ============================================================================

func (p *Panel) resolveAppPasswordTargetAccount(ctx context.Context, actor *Principal, targetUserID string) (UserAccount, string, error) {
	if actor == nil || strings.TrimSpace(actor.ID) == "" {
		return UserAccount{}, "", ErrUnauthenticated
	}
	cleanTarget := strings.TrimSpace(targetUserID)
	if cleanTarget == "" || cleanTarget == "me" || cleanTarget == actor.ID {
		acct := p.EnsurePrincipalUserAccount(actor)
		tid := effectiveTenantID(actor, true)
		return acct, userPrefStorageKey(tid, actor.ID), nil
	}
	if err := p.checkCapability(ctx, actor, "users.edit", "users", "edit_users"); err != nil {
		return UserAccount{}, "", err
	}
	u, err := p.GetUser(ctx, actor, cleanTarget)
	if err != nil {
		return UserAccount{}, "", err
	}
	return u, userPrefStorageKey(u.TenantID, u.ID), nil
}

// MintApplicationPasswordForUser mints an Application Password for targetUserID ("me" or user ID),
// allowing Administrators with `edit_users` to manage Application Passwords on `user-edit.php` and `/wp-json/wp/v2/users/{id}/application-passwords`.
func (p *Panel) MintApplicationPasswordForUser(ctx context.Context, actor *Principal, targetUserID, appName string) (string, ApplicationPasswordRecord, error) {
	if targetUserID == "" || targetUserID == "me" || (actor != nil && targetUserID == actor.ID) {
		return p.MintApplicationPassword(ctx, actor, appName)
	}
	u, storageKey, err := p.resolveAppPasswordTargetAccount(ctx, actor, targetUserID)
	if err != nil {
		return "", ApplicationPasswordRecord{}, err
	}
	name := strings.TrimSpace(appName)
	if name == "" {
		return "", ApplicationPasswordRecord{}, errors.New("admin: application password name is required")
	}
	if len(name) > 100 {
		name = truncateRunes(name, 100)
	}
	formatted, compact, err := generateWPApplicationPassword()
	if err != nil {
		return "", ApplicationPasswordRecord{}, err
	}
	hash, err := HashAdminPassword(compact)
	if err != nil {
		return "", ApplicationPasswordRecord{}, err
	}
	rec := ApplicationPasswordRecord{
		UUID:         newRandomID("appw"),
		UserID:       u.ID,
		TenantID:     u.TenantID,
		Name:         name,
		PasswordHash: hash,
		CreatedAt:    time.Now().UTC(),
	}
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV14MapsLocked()
		p.cms.AppPasswords[storageKey] = append(p.cms.AppPasswords[storageKey], rec)
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return "", ApplicationPasswordRecord{}, err
		}
		p.cms.mu.Unlock()
	}
	_ = p.recordAudit(ctx, actor, "users.app_password_created", "users", u.ID, fmt.Sprintf("Created application password %q for %s", name, u.Username), map[string]any{"uuid": rec.UUID})
	return formatted, rec.PublicView(), nil
}

// ListApplicationPasswordsForUser lists Application Password metadata (without hashes) for targetUserID.
func (p *Panel) ListApplicationPasswordsForUser(ctx context.Context, actor *Principal, targetUserID string) ([]ApplicationPasswordRecord, error) {
	if targetUserID == "" || targetUserID == "me" || (actor != nil && targetUserID == actor.ID) {
		if actor == nil || actor.ID == "" {
			return nil, ErrUnauthenticated
		}
		return p.ListApplicationPasswords(actor), nil
	}
	_, storageKey, err := p.resolveAppPasswordTargetAccount(ctx, actor, targetUserID)
	if err != nil {
		return nil, err
	}
	if p.cms == nil {
		return nil, nil
	}
	p.cms.mu.RLock()
	list := slices.Clone(p.cms.AppPasswords[storageKey])
	p.cms.mu.RUnlock()
	out := make([]ApplicationPasswordRecord, 0, len(list))
	for _, r := range list {
		out = append(out, r.PublicView())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// RevokeApplicationPasswordForUser revokes one Application Password by UUID on targetUserID.
func (p *Panel) RevokeApplicationPasswordForUser(ctx context.Context, actor *Principal, targetUserID, uuid string) error {
	if targetUserID == "" || targetUserID == "me" || (actor != nil && targetUserID == actor.ID) {
		return p.RevokeApplicationPassword(ctx, actor, uuid)
	}
	u, storageKey, err := p.resolveAppPasswordTargetAccount(ctx, actor, targetUserID)
	if err != nil {
		return err
	}
	if p.cms == nil {
		return ErrNotFound
	}
	p.cms.mu.Lock()
	p.cms.ensureV14MapsLocked()
	cur := p.cms.AppPasswords[storageKey]
	kept := make([]ApplicationPasswordRecord, 0, len(cur))
	found := false
	for _, r := range cur {
		if r.UUID == uuid {
			found = true
			continue
		}
		kept = append(kept, r)
	}
	if !found {
		p.cms.mu.Unlock()
		return ErrNotFound
	}
	p.cms.AppPasswords[storageKey] = kept
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()
	return p.recordAudit(ctx, actor, "users.app_password_revoked", "users", u.ID, "Revoked application password "+uuid, nil)
}

// RevokeAllApplicationPasswordsForUser revokes all Application Passwords on targetUserID.
func (p *Panel) RevokeAllApplicationPasswordsForUser(ctx context.Context, actor *Principal, targetUserID string) (int, error) {
	if targetUserID == "" || targetUserID == "me" || (actor != nil && targetUserID == actor.ID) {
		return p.RevokeAllApplicationPasswords(ctx, actor)
	}
	u, storageKey, err := p.resolveAppPasswordTargetAccount(ctx, actor, targetUserID)
	if err != nil {
		return 0, err
	}
	if p.cms == nil {
		return 0, nil
	}
	p.cms.mu.Lock()
	p.cms.ensureV14MapsLocked()
	n := len(p.cms.AppPasswords[storageKey])
	delete(p.cms.AppPasswords, storageKey)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return 0, err
	}
	p.cms.mu.Unlock()
	_ = p.recordAudit(ctx, actor, "users.app_passwords_revoked_all", "users", u.ID, fmt.Sprintf("Revoked %d application password(s)", n), nil)
	return n, nil
}

// WPRESTOptions configures Panel.WPRESTHandler (`/wp-json` & `/wp-json/wp/v2/*`).
type WPRESTOptions struct {
	BasePath string // Default "/wp-json"
	SiteURL  string // Canonical site origin (falls back to Panel Config.SiteURL)
	TenantID string // Optional fixed tenant scope
}

func writeWPRESTJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Robots-Tag", "noindex")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
}

func writeWPRESTError(w http.ResponseWriter, status int, code, message string) {
	writeWPRESTJSON(w, status, map[string]any{
		"code":    code,
		"message": message,
		"data":    map[string]any{"status": status},
	})
}

func (p *Panel) resolveWPRESTCaller(r *http.Request) (pr *Principal, viaAppPassword bool, mutatingAllowed bool) {
	if appPr, ok := p.AuthenticateApplicationPasswordRequest(r); ok {
		if p.enforceAccountActive(appPr) == nil {
			return appPr, true, true
		}
	}
	sessPr, err := p.resolvePrincipal(r)
	if err != nil || sessPr == nil || p.enforceAccountActive(sessPr) != nil {
		return nil, false, false
	}
	if p.cfg.DisableCSRF {
		return sessPr, false, true
	}
	nonce := strings.TrimSpace(firstNonEmpty(r.Header.Get("X-WP-Nonce"), r.Header.Get("X-CSRF-Token"), r.URL.Query().Get("_wpnonce")))
	if nonce != "" && p.csrf.Verify(sessPr, nonce) {
		return sessPr, false, true
	}
	return sessPr, false, false
}

// WPRESTHandler returns a standalone `http.Handler` serving `/wp-json`, `/wp-json/wp/v2/*`, and `/wp-json/oembed/1.0/embed`.
func (p *Panel) WPRESTHandler(opts WPRESTOptions) http.Handler {
	base := "/" + strings.Trim(strings.TrimSpace(opts.BasePath), "/")
	if base == "/" {
		base = "/wp-json"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := r.URL.Path
		if rel != base && !strings.HasPrefix(rel, base+"/") {
			http.NotFound(w, r)
			return
		}
		sub := strings.TrimPrefix(rel, base)
		if sub == "" {
			sub = "/"
		}
		siteURL := firstNonEmpty(strings.TrimSpace(opts.SiteURL), strings.TrimSpace(p.cfg.SiteURL), "http://127.0.0.1")
		p.serveWPRESTSubpathHTTP(w, r, strings.TrimRight(siteURL, "/"), strings.TrimSpace(opts.TenantID), strings.TrimRight(siteURL, "/")+base, sub)
	})
}

func (p *Panel) serveWPRESTAndOEmbedFromPublicSite(w http.ResponseWriter, r *http.Request, siteURL, basePath, tid, rel string) bool {
	restBaseURL := strings.TrimRight(siteURL, "/") + "/wp-json"
	if qRoute := strings.TrimSpace(r.URL.Query().Get("rest_route")); qRoute != "" && rel == "/" {
		if !strings.HasPrefix(qRoute, "/") {
			qRoute = "/" + qRoute
		}
		p.serveWPRESTSubpathHTTP(w, r, strings.TrimRight(siteURL, "/"), tid, restBaseURL, qRoute)
		return true
	}
	if rel == "/wp-json" || strings.HasPrefix(rel, "/wp-json/") {
		sub := strings.TrimPrefix(rel, "/wp-json")
		if sub == "" {
			sub = "/"
		}
		p.serveWPRESTSubpathHTTP(w, r, strings.TrimRight(siteURL, "/"), tid, restBaseURL, sub)
		return true
	}
	return false
}

// serveWPRESTSubpathCoreHTTP is the route dispatcher wrapped by the V39 transport layer
// (`serveWPRESTSubpathHTTP`: `_method` override, `_envelope`, `ETag` / `If-None-Match`).
func (p *Panel) serveWPRESTSubpathCoreHTTP(w http.ResponseWriter, r *http.Request, siteURL, fixedTenantID, restBaseURL, subPath string) {
	w.Header().Set("Link", fmt.Sprintf(`<%s/>; rel="https://api.w.org/"`, restBaseURL))
	if r.Method == http.MethodOptions {
		w.Header().Set("Allow", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// V40: per-route rate limits — IP-keyed rules before authentication, principal-keyed rules after.
	if p.enforceRESTRateLimits(w, r, nil, subPath, "ip", 1) {
		return
	}
	pr, viaAppPW, mutAllowed := p.resolveWPRESTCaller(r)
	if p.enforceRESTRateLimits(w, r, pr, subPath, "principal", 1) {
		return
	}
	tid := fixedTenantID
	if tid == "" && pr != nil && strings.TrimSpace(pr.TenantID) != "" {
		tid = strings.TrimSpace(pr.TenantID)
	}
	isMutating := r.Method != http.MethodGet && r.Method != http.MethodHead

	clean := strings.Trim(subPath, "/")
	if clean == "" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed on REST root.")
			return
		}
		p.serveWPRESTRootIndex(w, siteURL, restBaseURL, tid)
		return
	}

	segs := splitCleanSegments(clean)

	// Namespace 1: `/wp-json/oembed/1.0/embed`
	if len(segs) == 3 && segs[0] == "oembed" && segs[1] == "1.0" && segs[2] == "embed" {
		p.serveOEmbedEndpointHTTP(w, r, tid, siteURL)
		return
	}

	// Namespace 1b (V31): `/wp-json/batch/v1`
	if len(segs) == 2 && segs[0] == "batch" && segs[1] == "v1" {
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "You are not currently logged in.")
			return
		}
		if !mutAllowed && !viaAppPW {
			writeWPRESTError(w, http.StatusForbidden, "rest_cookie_invalid_nonce", "Cookie check failed (missing or invalid X-WP-Nonce).")
			return
		}
		p.serveWPRESTBatchV1HTTP(w, r, siteURL, tid, restBaseURL)
		return
	}

	// Namespace 1c (V34): `/wp-json/wp-site-health/v1/...`
	if len(segs) >= 2 && segs[0] == "wp-site-health" && segs[1] == "v1" {
		if isMutating && pr != nil && !mutAllowed && !viaAppPW {
			writeWPRESTError(w, http.StatusForbidden, "rest_cookie_invalid_nonce", "Cookie check failed (missing or invalid X-WP-Nonce).")
			return
		}
		p.serveWPSiteHealthV1RESTHTTP(w, r, pr, segs[2:])
		return
	}

	// Namespace 1d (V36): `/wp-json/webmention/1.0/endpoint` (W3C Webmention Receiver)
	if len(segs) == 3 && segs[0] == "webmention" && segs[1] == "1.0" && segs[2] == "endpoint" {
		p.ServeWebmentionEndpointHTTP(w, r, siteURL, tid)
		return
	}

	// Namespace 1e (V40): `/wp-json/wp-abilities/v1/...` (WordPress 6.9 Abilities API)
	if len(segs) >= 2 && segs[0] == "wp-abilities" && segs[1] == "v1" {
		if isMutating && pr != nil && !mutAllowed && !viaAppPW {
			writeWPRESTError(w, http.StatusForbidden, "rest_cookie_invalid_nonce", "Cookie check failed (missing or invalid X-WP-Nonce).")
			return
		}
		p.serveWPAbilitiesRESTHTTP(w, r, pr, restBaseURL, segs[2:])
		return
	}

	// Namespace 2: `/wp-json/wp/v2/...`
	if len(segs) >= 2 && segs[0] == "wp" && segs[1] == "v2" {
		restSegs := segs[2:]
		if len(restSegs) == 0 {
			writeWPRESTJSON(w, http.StatusOK, map[string]any{
				"namespace": "wp/v2",
				"routes": []string{
					"/wp/v2/posts", "/wp/v2/pages", "/wp/v2/blocks", "/wp/v2/navigation", "/wp/v2/font-families",
					"/wp/v2/global-styles", "/wp/v2/templates", "/wp/v2/template-parts", "/wp/v2/media",
					"/wp/v2/categories", "/wp/v2/tags", "/wp/v2/users",
					"/wp/v2/comments", "/wp/v2/types", "/wp/v2/statuses", "/wp/v2/taxonomies", "/wp/v2/settings",
					"/wp/v2/plugins", "/wp/v2/block-renderer", "/wp/v2/search",
					"/wp/v2/redirects", "/wp/v2/menus", "/wp/v2/menu-items", "/wp/v2/menu-locations",
					"/wp/v2/sidebars", "/wp/v2/widgets", "/wp/v2/widget-types",
					"/wp/v2/block-patterns/patterns", "/wp/v2/block-patterns/categories",
					"/wp/v2/block-types", "/wp/v2/themes", "/wp/v2/block-directory/search",
					"/wp/v2/sites", "/wp/v2/cron",
				},
			})
			return
		}
		if viaAppPW {
			if allowed, scopeMsg := CheckAppPasswordRESTScope(pr, r.Method, restSegs[0]); !allowed {
				writeWPRESTError(w, http.StatusForbidden, "rest_app_password_scope_insufficient", scopeMsg)
				return
			}
		}
		// Require valid auth (App Password OR session + X-WP-Nonce) on mutating WP v2 calls,
		// except public comment creation when Discussion settings allow anonymous comments.
		isPublicCommentCreate := len(restSegs) == 1 && restSegs[0] == "comments" && r.Method == http.MethodPost
		if isMutating && !isPublicCommentCreate {
			if pr == nil {
				writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "You are not currently logged in.")
				return
			}
			if !mutAllowed && !viaAppPW {
				writeWPRESTError(w, http.StatusForbidden, "rest_cookie_invalid_nonce", "Cookie check failed (missing or invalid X-WP-Nonce).")
				return
			}
		} else if isPublicCommentCreate && pr != nil && !mutAllowed && !viaAppPW {
			writeWPRESTError(w, http.StatusForbidden, "rest_cookie_invalid_nonce", "Cookie check failed (missing or invalid X-WP-Nonce).")
			return
		}

		p.serveWPRESTV2Route(w, r, pr, tid, siteURL, restBaseURL, restSegs)
		return
	}

	writeWPRESTError(w, http.StatusNotFound, "rest_no_route", "No route was found matching the URL and request method.")
}

func (p *Panel) serveWPRESTRootIndex(w http.ResponseWriter, siteURL, restBaseURL, tid string) {
	siteTitle, tagline := p.resolveSiteIdentity(tid)
	gen := p.GetGeneralSettings(tid)
	writeWPRESTJSON(w, http.StatusOK, map[string]any{
		"name":            siteTitle,
		"description":     tagline,
		"url":             siteURL,
		"home":            firstNonEmpty(gen.HomeURL, siteURL),
		"gmt_offset":      0,
		"timezone_string": firstNonEmpty(gen.Timezone, "UTC"),
		"namespaces":      []string{"wp/v2", "oembed/1.0", "batch/v1", "wp-site-health/v1", "webmention/1.0", "wp-abilities/v1"},
		"authentication": map[string]any{
			"application-passwords": map[string]any{
				"endpoints": map[string]any{
					"authorization": strings.TrimRight(siteURL, "/") + p.prefix + "/profile#application-passwords-section",
				},
			},
		},
		"routes": map[string]any{
			"/":                                  map[string]any{"namespace": "", "methods": []string{"GET"}},
			"/batch/v1":                          map[string]any{"namespace": "batch/v1", "methods": []string{"POST"}},
			"/wp-site-health/v1/directory-sizes": map[string]any{"namespace": "wp-site-health/v1", "methods": []string{"GET"}},
			"/wp-site-health/v1/tests/background-updates": map[string]any{"namespace": "wp-site-health/v1", "methods": []string{"GET"}},
			"/wp-site-health/v1/tests/loopback-requests":  map[string]any{"namespace": "wp-site-health/v1", "methods": []string{"GET"}},
			"/wp-site-health/v1/tests/https-status":       map[string]any{"namespace": "wp-site-health/v1", "methods": []string{"GET"}},
			"/wp-site-health/v1/tests/page-cache":         map[string]any{"namespace": "wp-site-health/v1", "methods": []string{"GET"}},
			"/wp/v2/statuses":                             map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/posts":                                map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/pages":                                map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/blocks":                               map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/navigation":                           map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/font-families":                        map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/global-styles":                        map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST", "PUT"}},
			"/wp/v2/templates":                            map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/template-parts":                       map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/media":                                map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/categories":                           map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/tags":                                 map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/users":                                map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/users/me":                             map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST", "PUT", "PATCH"}},
			"/webmention/1.0/endpoint":                    map[string]any{"namespace": "webmention/1.0", "methods": []string{"GET", "POST"}},
			"/wp/v2/comments":                             map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/types":                                map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/taxonomies":                           map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/settings":                             map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST", "PUT", "PATCH"}},
			"/wp/v2/plugins":                              map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/block-renderer":                       map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/search":                               map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/redirects":                            map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/menus":                                map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/menu-items":                           map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/menu-locations":                       map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/sidebars":                             map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/widgets":                              map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/widget-types":                         map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/block-patterns/patterns":              map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/block-patterns/categories":            map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/block-types":                          map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/themes":                               map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/block-directory/search":               map[string]any{"namespace": "wp/v2", "methods": []string{"GET"}},
			"/wp/v2/sites":                                map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/wp/v2/cron":                                 map[string]any{"namespace": "wp/v2", "methods": []string{"GET", "POST"}},
			"/oembed/1.0/embed":                           map[string]any{"namespace": "oembed/1.0", "methods": []string{"GET"}},
		},
		"_links": map[string]any{
			"self": []map[string]any{{"href": restBaseURL + "/"}},
		},
	})
}

func parseRESTPagination(r *http.Request) (page, perPage int) {
	page = 1
	if v, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("page"))); err == nil && v >= 1 {
		page = v
	}
	perPage = 10
	if v, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("per_page"))); err == nil && v >= 1 {
		if v > 100 {
			v = 100
		}
		perPage = v
	}
	return page, perPage
}

func paginateSliceREST[T any](w http.ResponseWriter, items []T, page, perPage int) []T {
	total := len(items)
	totalPages := 0
	if total > 0 {
		totalPages = (total + perPage - 1) / perPage
	}
	w.Header().Set("X-WP-Total", strconv.Itoa(total))
	w.Header().Set("X-WP-TotalPages", strconv.Itoa(totalPages))
	w.Header().Set("Access-Control-Expose-Headers", "X-WP-Total, X-WP-TotalPages")
	start := (page - 1) * perPage
	if start >= total {
		return []T{}
	}
	end := min(total, start+perPage)
	return items[start:end]
}

func decodeRESTJSONBody(w http.ResponseWriter, r *http.Request) (map[string]any, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func extractRESTStringOrRendered(v any) (string, bool) {
	switch val := v.(type) {
	case string:
		return val, true
	case map[string]any:
		if raw, ok := val["raw"].(string); ok {
			return raw, true
		}
		if rend, ok := val["rendered"].(string); ok {
			return rend, true
		}
	}
	return "", false
}

func toRESTStatus(st ContentStatus) string {
	switch st {
	case StatusPublished:
		return "publish"
	case StatusInReview:
		return "pending"
	case StatusScheduled:
		return "future"
	default:
		return string(st)
	}
}

func fromRESTStatus(raw string) ContentStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "publish", "published":
		return StatusPublished
	case "pending", "in_review":
		return StatusInReview
	case "future", "scheduled":
		return StatusScheduled
	case "trash":
		return StatusTrash
	case "draft", "":
		return StatusDraft
	default:
		return ContentStatus(Slugify(raw))
	}
}

func (p *Panel) resolveRESTContentType(restBase string) (ContentTypeSpec, bool) {
	switch restBase {
	case "posts":
		for _, ct := range p.ContentTypes() {
			if ct.Slug == "post" {
				return ct, true
			}
		}
	case "pages":
		for _, ct := range p.ContentTypes() {
			if ct.Slug == "page" {
				return ct, true
			}
		}
	default:
		for _, ct := range p.ContentTypes() {
			if !boolPtrOrTrue(ct.Public) {
				continue
			}
			if ct.Slug == restBase || ct.RewriteSlug == restBase || ct.ArchiveSlug == restBase {
				return ct, true
			}
		}
	}
	return ContentTypeSpec{}, false
}

func (p *Panel) resolveRESTTaxonomy(restBase string) (TaxonomySpec, bool) {
	switch restBase {
	case "categories":
		for _, tx := range p.Taxonomies() {
			if tx.Slug == "category" {
				return tx, true
			}
		}
	case "tags":
		for _, tx := range p.Taxonomies() {
			if tx.Slug == "tag" {
				return tx, true
			}
		}
	default:
		for _, tx := range p.Taxonomies() {
			if !boolPtrOrTrue(tx.Public) || !boolPtrOrTrue(tx.ShowInREST) {
				continue
			}
			if tx.Slug == restBase || tx.RewriteSlug == restBase {
				return tx, true
			}
		}
	}
	return TaxonomySpec{}, false
}

func (p *Panel) formatWPRESTContentItem(ctx context.Context, tid, siteURL, restBaseURL, restBase string, ct ContentTypeSpec, it ContentItem, editCtx bool, embed bool) map[string]any {
	permalink := p.publicPermalinkForContent(siteURL, it)
	pubDate := it.CreatedAt.UTC()
	if it.PublishedAt != nil && !it.PublishedAt.IsZero() {
		pubDate = it.PublishedAt.UTC()
	}
	renderedBody := p.RenderItemBodyWithBlockBindings(ctx, tid, siteURL, it)
	renderedBody = p.ExpandCoreShortcodesHTML(ctx, tid, renderedBody)
	renderedBody = p.ExpandEmbedShortcodesHTML(ctx, tid, siteURL, renderedBody)
	renderedBody = p.ExpandSyncedBlocksHTML(ctx, tid, siteURL, renderedBody)
	renderedBody = p.ExpandInteractiveBlocksHTML(ctx, tid, siteURL, renderedBody)
	renderedBody = p.ExpandFootnotesHTML(it, renderedBody)

	protected := it.Visibility == "password"
	if protected && !editCtx {
		renderedBody = `<p>This content is password protected.</p>`
	}

	titleObj := map[string]any{"rendered": it.Title}
	contentObj := map[string]any{"rendered": renderedBody, "protected": protected}
	excerptObj := map[string]any{"rendered": it.Excerpt, "protected": protected}
	if editCtx {
		titleObj["raw"] = it.Title
		var rawBuf strings.Builder
		for i, blk := range it.Blocks {
			if i > 0 {
				rawBuf.WriteString("\n\n")
			}
			rawBuf.WriteString(firstNonEmpty(blk.Text, blk.URL))
		}
		contentObj["raw"] = rawBuf.String()
		contentObj["blocks"] = it.Blocks
		excerptObj["raw"] = it.Excerpt
	}

	var catIDs, tagIDs []string
	allTerms := p.ListTerms(tid, "")
	termMap := make(map[string]Term, len(allTerms))
	for _, tm := range allTerms {
		termMap[tm.ID] = tm
	}
	for _, tmID := range it.TermIDs {
		if tm, ok := termMap[tmID]; ok {
			switch tm.Taxonomy {
			case "category":
				catIDs = append(catIDs, tm.ID)
			case "tag":
				tagIDs = append(tagIDs, tm.ID)
			}
		}
	}
	if catIDs == nil {
		catIDs = []string{}
	}
	if tagIDs == nil {
		tagIDs = []string{}
	}

	disc := p.GetDiscussionSettings(tid)
	pingStatus := ItemPingStatus(it, disc.DefaultPingStatus)
	cmtStatus := it.CommentStatus
	if cmtStatus == "" {
		cmtStatus = "open"
	}

	selfHref := fmt.Sprintf("%s/wp/v2/%s/%s", restBaseURL, restBase, url.PathEscape(it.ID))
	links := map[string]any{
		"self":       []map[string]any{{"href": selfHref}},
		"collection": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/%s", restBaseURL, restBase)}},
		"about":      []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/types/%s", restBaseURL, url.PathEscape(ct.Slug))}},
		"replies":    []map[string]any{{"embeddable": true, "href": fmt.Sprintf("%s/wp/v2/comments?post=%s", restBaseURL, url.QueryEscape(it.ID))}},
	}
	if it.AuthorID != "" {
		links["author"] = []map[string]any{{"embeddable": true, "href": fmt.Sprintf("%s/wp/v2/users/%s", restBaseURL, url.PathEscape(it.AuthorID))}}
	}
	if it.FeaturedMediaID != "" {
		links["wp:featuredmedia"] = []map[string]any{{"embeddable": true, "href": fmt.Sprintf("%s/wp/v2/media/%s", restBaseURL, url.PathEscape(it.FeaturedMediaID))}}
	}

	out := map[string]any{
		"id":             it.ID,
		"date":           pubDate.Format("2006-01-02T15:04:05"),
		"date_gmt":       pubDate.Format("2006-01-02T15:04:05"),
		"modified":       it.UpdatedAt.UTC().Format("2006-01-02T15:04:05"),
		"modified_gmt":   it.UpdatedAt.UTC().Format("2006-01-02T15:04:05"),
		"slug":           it.Slug,
		"status":         toRESTStatus(it.Status),
		"type":           it.Type,
		"link":           permalink,
		"title":          titleObj,
		"content":        contentObj,
		"excerpt":        excerptObj,
		"author":         it.AuthorID,
		"featured_media": it.FeaturedMediaID,
		"comment_status": cmtStatus,
		"ping_status":    pingStatus,
		"sticky":         it.Sticky,
		"format":         PostFormatOf(it),
		"categories":     catIDs,
		"tags":           tagIDs,
		"meta":           p.BuildRESTMetaProjection(tid, "post", ct.Slug, it.ID, it.Fields),
		"_links":         links,
	}
	if ct.Hierarchical || ct.Slug == "page" {
		out["parent"] = it.ParentID
		out["menu_order"] = it.MenuOrder
	}
	if embed {
		embedded := map[string]any{}
		if it.AuthorID != "" {
			authorName := firstNonEmpty(it.AuthorName, p.resolveAuthorDisplayName(tid, it.AuthorID))
			embedded["author"] = []map[string]any{{
				"id":   it.AuthorID,
				"name": authorName,
				"slug": Slugify(it.AuthorID),
				"link": strings.TrimRight(siteURL, "/") + "/author/" + url.PathEscape(it.AuthorID),
			}}
		}
		if it.FeaturedMediaID != "" && p.media != nil {
			if mItem, _, err := p.media.Get(ctx, tid, it.FeaturedMediaID); err == nil {
				embedded["wp:featuredmedia"] = []map[string]any{p.formatWPRESTMediaItem(siteURL, restBaseURL, mItem)}
			}
		}
		var termGroups [][]map[string]any
		var embCats, embTags []map[string]any
		for _, tmID := range it.TermIDs {
			if tm, ok := termMap[tmID]; ok {
				if tm.Taxonomy == "category" {
					embCats = append(embCats, p.formatWPRESTTerm(siteURL, restBaseURL, "categories", tm))
				} else if tm.Taxonomy == "tag" {
					embTags = append(embTags, p.formatWPRESTTerm(siteURL, restBaseURL, "tags", tm))
				}
			}
		}
		termGroups = append(termGroups, embCats, embTags)
		embedded["wp:term"] = termGroups
		out["_embedded"] = embedded
	}
	return out
}

func (p *Panel) formatWPRESTMediaItem(siteURL, restBaseURL string, m MediaItem) map[string]any {
	srcURL := m.URL
	if strings.HasPrefix(srcURL, "/") {
		srcURL = strings.TrimRight(siteURL, "/") + srcURL
	}
	return map[string]any{
		"id":            m.ID,
		"date":          m.CreatedAt.UTC().Format("2006-01-02T15:04:05"),
		"date_gmt":      m.CreatedAt.UTC().Format("2006-01-02T15:04:05"),
		"slug":          Slugify(m.Filename),
		"status":        "inherit",
		"type":          "attachment",
		"link":          srcURL,
		"title":         map[string]any{"rendered": firstNonEmpty(m.Title, m.Filename)},
		"caption":       map[string]any{"rendered": m.Caption},
		"alt_text":      m.AltText,
		"media_type":    strings.Split(m.MIMEType, "/")[0],
		"mime_type":     m.MIMEType,
		"source_url":    srcURL,
		"media_details": p.BuildWPRESTMediaDetails(m.TenantID, siteURL, m),
		"_links": map[string]any{
			"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/media/%s", restBaseURL, url.PathEscape(m.ID))}},
			"collection": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/media", restBaseURL)}},
		},
	}
}

func (p *Panel) formatWPRESTTerm(siteURL, restBaseURL, restBase string, tm Term) map[string]any {
	taxPrefix := tm.Taxonomy
	if tm.Taxonomy == "category" {
		taxPrefix = "category"
	} else if tm.Taxonomy == "tag" {
		taxPrefix = "tag"
	}
	count := 0
	if p != nil && p.cms != nil {
		p.cms.mu.RLock()
		for _, it := range p.cms.Content {
			if it.Status == StatusPublished && slices.Contains(it.TermIDs, tm.ID) {
				count++
			}
		}
		p.cms.mu.RUnlock()
	}
	return map[string]any{
		"id":          tm.ID,
		"count":       count,
		"description": tm.Description,
		"link":        fmt.Sprintf("%s/%s/%s", strings.TrimRight(siteURL, "/"), taxPrefix, url.PathEscape(tm.Slug)),
		"name":        tm.Name,
		"slug":        tm.Slug,
		"taxonomy":    tm.Taxonomy,
		"parent":      tm.ParentID,
		"meta":        p.BuildRESTMetaProjection(tm.TenantID, "term", tm.Taxonomy, tm.ID, nil),
		"_links": map[string]any{
			"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/%s/%s", restBaseURL, restBase, url.PathEscape(tm.ID))}},
			"collection": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/%s", restBaseURL, restBase)}},
		},
	}
}

func (p *Panel) parseRESTContentInput(tid string, ct ContentTypeSpec, existing *ContentItem, body map[string]any) ContentInput {
	var in ContentInput
	if existing != nil {
		in.Title = existing.Title
		in.Slug = existing.Slug
		in.Excerpt = existing.Excerpt
		in.Status = existing.Status
		in.Visibility = existing.Visibility
		in.CommentStatus = existing.CommentStatus
		in.ParentID = existing.ParentID
		in.AuthorID = existing.AuthorID
		in.FeaturedMediaID = existing.FeaturedMediaID
		in.TermIDs = slices.Clone(existing.TermIDs)
		in.Blocks = slices.Clone(existing.Blocks)
		in.Fields = cloneRecord(existing.Fields)
		sticky := existing.Sticky
		in.Sticky = &sticky
		ord := existing.MenuOrder
		in.MenuOrder = &ord
	}
	if in.Fields == nil {
		in.Fields = make(map[string]any)
	}
	if title, ok := extractRESTStringOrRendered(body["title"]); ok {
		in.Title = title
	}
	if slug, ok := body["slug"].(string); ok {
		in.Slug = slug
	}
	if exc, ok := extractRESTStringOrRendered(body["excerpt"]); ok {
		in.Excerpt = exc
	}
	if stRaw, ok := body["status"].(string); ok && strings.TrimSpace(stRaw) != "" {
		in.Status = fromRESTStatus(stRaw)
	} else if existing == nil {
		in.Status = StatusDraft
	}
	if pw, ok := body["password"].(string); ok {
		if pw != "" {
			in.Visibility = "password"
			in.Password = pw
		}
	}
	if cs, ok := body["comment_status"].(string); ok && cs != "" {
		in.CommentStatus = cs
	}
	if ps, ok := body["ping_status"].(string); ok && (ps == "open" || ps == "closed") {
		in.Fields["ping_status"] = ps
	}
	if fmtRaw, ok := body["format"].(string); ok && ct.Slug == "post" {
		in.Fields["post_format"] = NormalizePostFormat(fmtRaw)
	}
	if stickyVal, ok := body["sticky"].(bool); ok {
		in.Sticky = &stickyVal
	}
	if fm, ok := body["featured_media"].(string); ok {
		in.FeaturedMediaID = fm
	}
	if par, ok := body["parent"].(string); ok {
		in.ParentID = par
	}
	if ordF, ok := toFloat64Any(body["menu_order"]); ok {
		ord := int(ordF)
		in.MenuOrder = &ord
	}
	if authStr, ok := body["author"].(string); ok && authStr != "" {
		in.AuthorID = authStr
	}

	// Blocks or Content paragraphs
	if rawBlocks, hasBlocks := body["blocks"]; hasBlocks && rawBlocks != nil {
		bJSON, _ := json.Marshal(rawBlocks)
		var blks []ContentBlock
		if json.Unmarshal(bJSON, &blks) == nil && len(blks) > 0 {
			in.Blocks = blks
		}
	} else if contentStr, ok := extractRESTStringOrRendered(body["content"]); ok {
		trimmed := strings.TrimSpace(contentStr)
		if trimmed == "" {
			in.Blocks = nil
		} else {
			parts := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n\n")
			blks := make([]ContentBlock, 0, len(parts))
			for _, pt := range parts {
				pClean := strings.TrimSpace(pt)
				if pClean == "" {
					continue
				}
				if strings.HasPrefix(pClean, "<") && strings.HasSuffix(pClean, ">") {
					blks = append(blks, ContentBlock{Type: "html", Text: pClean})
				} else {
					blks = append(blks, ContentBlock{Type: "paragraph", Text: pClean})
				}
			}
			in.Blocks = blks
		}
	}

	// Categories / Tags arrays (accepting term IDs or slugs)
	_, hasCats := body["categories"]
	_, hasTags := body["tags"]
	if hasCats || hasTags {
		allTerms := p.ListTerms(tid, "")
		resolveIDs := func(tax string, raw any) []string {
			arr, ok := raw.([]any)
			if !ok {
				return nil
			}
			var ids []string
			for _, elem := range arr {
				tok := strings.TrimSpace(fmt.Sprint(elem))
				if tok == "" {
					continue
				}
				for _, tm := range allTerms {
					if tm.Taxonomy == tax && (tm.ID == tok || tm.Slug == Slugify(tok)) {
						ids = append(ids, tm.ID)
						break
					}
				}
			}
			return ids
		}
		kept := make([]string, 0, len(in.TermIDs))
		for _, oldID := range in.TermIDs {
			var oldTax string
			for _, tm := range allTerms {
				if tm.ID == oldID {
					oldTax = tm.Taxonomy
					break
				}
			}
			if (hasCats && oldTax == "category") || (hasTags && oldTax == "tag") {
				continue
			}
			kept = append(kept, oldID)
		}
		if hasCats {
			kept = append(kept, resolveIDs("category", body["categories"])...)
		}
		if hasTags {
			kept = append(kept, resolveIDs("tag", body["tags"])...)
		}
		in.TermIDs = kept
	}

	if metaMap, ok := body["meta"].(map[string]any); ok {
		for k, v := range metaMap {
			if k != "" && !strings.HasPrefix(k, "_") {
				in.Fields[k] = v
			}
		}
	}
	in.ForceOverwrite = true
	return in
}

func (p *Panel) serveWPRESTV2Route(w http.ResponseWriter, r *http.Request, pr *Principal, tid, siteURL, restBaseURL string, segs []string) {
	ctx := r.Context()
	page, perPage := parseRESTPagination(r)
	embed := r.URL.Query().Get("_embed") == "1" || r.URL.Query().Get("_embed") == "true" || r.URL.Query().Has("_embed")
	reqContext := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("context")))

	// 1. `/wp/v2/types` & `/wp/v2/types/{slug}`
	if segs[0] == "types" {
		p.serveV37WPRESTTypesRoute(w, r, pr, tid, restBaseURL, reqContext, segs)
		return
	}
	if segs[0] == "sites" {
		p.serveV37WPRESTSitesRoute(w, r, pr, restBaseURL, segs, page, perPage)
		return
	}
	if segs[0] == "cron" && len(segs) == 1 {
		p.serveV38WPRESTCronRoute(w, r, pr, tid, restBaseURL)
		return
	}

	// 1b. `/wp/v2/blocks` & `/wp/v2/blocks/{id}` (WordPress Synced Reusable Blocks `wp_block`)
	if segs[0] == "blocks" {
		formatBlockREST := func(sb SyncedBlock) map[string]any {
			var rawParts []string
			for _, blk := range sb.Blocks {
				if blk.Text != "" {
					rawParts = append(rawParts, blk.Text)
				}
			}
			rawContent := strings.Join(rawParts, "\n\n")
			rendered := p.ExpandSyncedBlocksHTML(ctx, tid, siteURL, p.ExpandEmbedShortcodesHTML(ctx, tid, siteURL, p.ExpandCoreShortcodesHTML(ctx, tid, RenderBlocksHTML(sb.Blocks))))
			return map[string]any{
				"id":                     sb.ID,
				"slug":                   sb.Slug,
				"status":                 "publish",
				"type":                   "wp_block",
				"wp_pattern_sync_status": sb.SyncStatus,
				"version":                sb.Version,
				"date":                   sb.CreatedAt.UTC().Format("2006-01-02T15:04:05"),
				"modified":               sb.UpdatedAt.UTC().Format("2006-01-02T15:04:05"),
				"title":                  map[string]any{"raw": sb.Title, "rendered": sb.Title},
				"content":                map[string]any{"raw": rawContent, "rendered": rendered, "protected": false, "block_version": 1},
				"blocks":                 sb.Blocks,
				"overridable_slots":      ListSyncedBlockOverridableSlots(sb),
				"_links": map[string]any{
					"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/blocks/%s", restBaseURL, url.PathEscape(sb.ID))}},
					"collection": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/blocks", restBaseURL)}},
				},
			}
		}
		parseBlockInput := func(existing *SyncedBlock, body map[string]any) SyncedBlockInput {
			var in SyncedBlockInput
			if existing != nil {
				in.ID = existing.ID
				in.Title = existing.Title
				in.Slug = existing.Slug
				in.Description = existing.Description
				in.Category = existing.Category
				in.SyncStatus = existing.SyncStatus
				in.Blocks = slices.Clone(existing.Blocks)
			}
			if t, ok := extractRESTStringOrRendered(body["title"]); ok {
				in.Title = t
			}
			if s, ok := body["slug"].(string); ok {
				in.Slug = s
			}
			if d, ok := body["description"].(string); ok {
				in.Description = d
			}
			if st, ok := body["wp_pattern_sync_status"].(string); ok {
				in.SyncStatus = st
			} else if st2, ok := body["sync_status"].(string); ok {
				in.SyncStatus = st2
			}
			if rawBlocks, hasB := body["blocks"]; hasB && rawBlocks != nil {
				rawJSON, _ := json.Marshal(rawBlocks)
				var blks []ContentBlock
				if json.Unmarshal(rawJSON, &blks) == nil && len(blks) > 0 {
					in.Blocks = blks
				}
			} else if cStr, ok := extractRESTStringOrRendered(body["content"]); ok {
				in.Blocks = nil
				in.ContentText = cStr
			}
			return in
		}

		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			list := p.ListSyncedBlocks(tid, strings.TrimSpace(r.URL.Query().Get("search")))
			out := make([]map[string]any, 0, len(list))
			for _, sb := range list {
				out = append(out, formatBlockREST(sb))
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			saved, err := p.SaveSyncedBlock(ctx, pr, parseBlockInput(nil, body))
			if err != nil {
				if errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthenticated) {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create", "Sorry, you are not allowed to create synced blocks.")
					return
				}
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusCreated, formatBlockREST(saved))
			return
		}
		if len(segs) == 2 {
			bid := segs[1]
			existing, exists := p.GetSyncedBlock(tid, bid)
			if !exists {
				writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid synced block ID.")
				return
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				writeWPRESTJSON(w, http.StatusOK, formatBlockREST(existing))
				return
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return
				}
				saved, err := p.SaveSyncedBlock(ctx, pr, parseBlockInput(&existing, body))
				if err != nil {
					if errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthenticated) {
						writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit", err.Error())
						return
					}
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, formatBlockREST(saved))
				return
			}
			if r.Method == http.MethodDelete {
				prev := formatBlockREST(existing)
				if err := p.DeleteSyncedBlock(ctx, pr, existing.ID); err != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
				return
			}
		}
	}

	// 1c. `/wp/v2/font-families` & `/wp/v2/font-families/{id}/font-faces` (WordPress 6.5+ Font Library)
	if segs[0] == "font-families" {
		formatFontFaceREST := func(fc FontFace) map[string]any {
			src := fc.SrcURL
			if strings.HasPrefix(src, "/") {
				src = strings.TrimRight(siteURL, "/") + src
			}
			return map[string]any{
				"id":     fc.ID,
				"parent": fc.FontFamilyID,
				"font_face_settings": map[string]any{
					"fontFamily":  fc.FontFamily,
					"fontStyle":   fc.FontStyle,
					"fontWeight":  fc.FontWeight,
					"fontDisplay": fc.FontDisplay,
					"src":         src,
				},
			}
		}
		formatFontFamilyREST := func(fam FontFamily) map[string]any {
			faces := make([]map[string]any, 0, len(fam.FontFaces))
			for _, fc := range fam.FontFaces {
				faces = append(faces, formatFontFaceREST(fc))
			}
			return map[string]any{
				"id":   fam.ID,
				"slug": fam.Slug,
				"font_family_settings": map[string]any{
					"name":       fam.Name,
					"slug":       fam.Slug,
					"fontFamily": fam.FontFamily,
					"preview":    fam.Preview,
				},
				"font_faces": faces,
				"_links": map[string]any{
					"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/font-families/%s", restBaseURL, url.PathEscape(fam.ID))}},
					"collection": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/font-families", restBaseURL)}},
				},
			}
		}

		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			fams := p.ListFontFamilies(tid)
			out := make([]map[string]any, 0, len(fams))
			for _, f := range fams {
				out = append(out, formatFontFamilyREST(f))
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			srcMap := body
			if subRaw, ok := body["font_family_settings"]; ok {
				if sm, okM := subRaw.(map[string]any); okM {
					srcMap = sm
				} else if sStr, okS := subRaw.(string); okS {
					var parsed map[string]any
					if json.Unmarshal([]byte(sStr), &parsed) == nil {
						srcMap = parsed
					}
				}
			}
			saved, err := p.SaveFontFamily(ctx, pr, FontFamilyInput{
				Name:       strOrEmpty(srcMap["name"]),
				Slug:       strOrEmpty(srcMap["slug"]),
				FontFamily: strOrEmpty(srcMap["fontFamily"]),
				Category:   strOrEmpty(srcMap["category"]),
				Preview:    strOrEmpty(srcMap["preview"]),
			})
			if err != nil {
				if errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthenticated) {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create", err.Error())
					return
				}
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusCreated, formatFontFamilyREST(saved))
			return
		}
		if len(segs) >= 2 {
			fam, exists := p.GetFontFamily(tid, segs[1])
			if !exists {
				writeWPRESTError(w, http.StatusNotFound, "rest_font_family_invalid_id", "Invalid font family ID.")
				return
			}
			if len(segs) == 2 {
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					writeWPRESTJSON(w, http.StatusOK, formatFontFamilyREST(fam))
					return
				}
				if r.Method == http.MethodDelete {
					prev := formatFontFamilyREST(fam)
					if err := p.DeleteFontFamily(ctx, pr, fam.ID); err != nil {
						writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", err.Error())
						return
					}
					writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
					return
				}
			}
			if len(segs) >= 3 && segs[2] == "font-faces" {
				if len(segs) == 3 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
					faces := make([]map[string]any, 0, len(fam.FontFaces))
					for _, fc := range fam.FontFaces {
						faces = append(faces, formatFontFaceREST(fc))
					}
					writeWPRESTJSON(w, http.StatusOK, faces)
					return
				}
				if len(segs) == 3 && r.Method == http.MethodPost {
					r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
					if err := r.ParseMultipartForm(16 << 20); err != nil {
						writeWPRESTError(w, http.StatusBadRequest, "rest_upload_bad_form", err.Error())
						return
					}
					var settingsMap map[string]any
					if rawS := strings.TrimSpace(r.FormValue("font_face_settings")); rawS != "" {
						_ = json.Unmarshal([]byte(rawS), &settingsMap)
					}
					var rawData []byte
					var fileName string
					for _, fhs := range r.MultipartForm.File {
						if len(fhs) > 0 {
							f, fErr := fhs[0].Open()
							if fErr == nil {
								rawData, _ = io.ReadAll(io.LimitReader(f, 12<<20+1024))
								fileName = fhs[0].Filename
								_ = f.Close()
								break
							}
						}
					}
					style := firstNonEmpty(r.FormValue("font_style"), strOrEmpty(settingsMap["fontStyle"]))
					weight := firstNonEmpty(r.FormValue("font_weight"), strOrEmpty(settingsMap["fontWeight"]))
					display := firstNonEmpty(r.FormValue("font_display"), strOrEmpty(settingsMap["fontDisplay"]))
					face, err := p.UploadFontFace(ctx, pr, FontFaceUploadInput{
						FontFamilyID: fam.ID,
						Filename:     fileName,
						FontStyle:    style,
						FontWeight:   weight,
						FontDisplay:  display,
						Data:         rawData,
					})
					if err != nil {
						if errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthenticated) {
							writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create", err.Error())
							return
						}
						writeWPRESTError(w, http.StatusBadRequest, "rest_font_upload_invalid", err.Error())
						return
					}
					writeWPRESTJSON(w, http.StatusCreated, formatFontFaceREST(face))
					return
				}
				if len(segs) == 4 && r.Method == http.MethodDelete {
					if err := p.DeleteFontFace(ctx, pr, fam.ID, segs[3]); err != nil {
						writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", err.Error())
						return
					}
					writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": segs[3]})
					return
				}
			}
		}
	}

	// 1d. `/wp/v2/navigation` & `/wp/v2/navigation/{id}` (WordPress FSE `wp_navigation`)
	if segs[0] == "navigation" {
		formatNavREST := func(nv WPNavigation) map[string]any {
			rendered := RenderWPNavigationInnerHTML("wp-nav-"+nv.Slug, nv.Items, "", nv.OverlayMenu)
			return map[string]any{
				"id":           nv.ID,
				"slug":         nv.Slug,
				"status":       nv.Status,
				"type":         "wp_navigation",
				"overlay_menu": nv.OverlayMenu,
				"location":     nv.Location,
				"version":      nv.Version,
				"title":        map[string]any{"raw": nv.Title, "rendered": nv.Title},
				"content":      map[string]any{"raw": formatMenuItemsAsLines(nv.Items), "rendered": rendered, "protected": false},
				"items":        nv.Items,
				"_links": map[string]any{
					"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/navigation/%s", restBaseURL, url.PathEscape(nv.ID))}},
					"collection": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/navigation", restBaseURL)}},
				},
			}
		}
		parseNavRESTInput := func(existing *WPNavigation, body map[string]any) WPNavigationInput {
			var in WPNavigationInput
			if existing != nil {
				in.ID = existing.ID
				in.Title = existing.Title
				in.Slug = existing.Slug
				in.Status = existing.Status
				in.OverlayMenu = existing.OverlayMenu
				in.Location = existing.Location
				in.Items = slices.Clone(existing.Items)
			}
			if t, ok := extractRESTStringOrRendered(body["title"]); ok {
				in.Title = t
			}
			if s, ok := body["slug"].(string); ok {
				in.Slug = s
			}
			if st, ok := body["status"].(string); ok {
				in.Status = st
			}
			if ov, ok := body["overlay_menu"].(string); ok {
				in.OverlayMenu = ov
			}
			if loc, ok := body["location"].(string); ok {
				in.Location = loc
			}
			if rawItems, hasI := body["items"]; hasI && rawItems != nil {
				bJSON, _ := json.Marshal(rawItems)
				var parsed []MenuItem
				if json.Unmarshal(bJSON, &parsed) == nil {
					in.Items = parsed
				}
			} else if cStr, ok := extractRESTStringOrRendered(body["content"]); ok && strings.TrimSpace(cStr) != "" {
				in.Items = parseLineMenuItems(cStr)
			}
			return in
		}

		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			list := p.ListWPNavigations(tid)
			out := make([]map[string]any, 0, len(list))
			for _, nv := range list {
				out = append(out, formatNavREST(nv))
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			saved, err := p.SaveWPNavigation(ctx, pr, parseNavRESTInput(nil, body))
			if err != nil {
				if errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthenticated) {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create", err.Error())
					return
				}
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusCreated, formatNavREST(saved))
			return
		}
		if len(segs) == 2 {
			existing, exists := p.GetWPNavigation(tid, segs[1])
			if !exists {
				writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid navigation ID.")
				return
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				writeWPRESTJSON(w, http.StatusOK, formatNavREST(existing))
				return
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return
				}
				saved, err := p.SaveWPNavigation(ctx, pr, parseNavRESTInput(&existing, body))
				if err != nil {
					if errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthenticated) {
						writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit", err.Error())
						return
					}
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, formatNavREST(saved))
				return
			}
			if r.Method == http.MethodDelete {
				prev := formatNavREST(existing)
				if err := p.DeleteWPNavigation(ctx, pr, existing.ID); err != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
				return
			}
		}
	}

	// 1e. `/wp/v2/global-styles/...` (WordPress 6.6+ Global Styles, Variations & Revisions)
	if segs[0] == "global-styles" {
		resolveGSTheme := func(idOrTheme string) string {
			s := strings.TrimPrefix(Slugify(idOrTheme), "global-styles-")
			if s == "" {
				return p.ActiveThemeForTenant(tid).ID
			}
			return s
		}
		// GET /wp/v2/global-styles/themes/{stylesheet} and /variations
		if len(segs) >= 3 && segs[1] == "themes" {
			thID := resolveGSTheme(segs[2])
			if len(segs) == 4 && segs[3] == "variations" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				writeWPRESTJSON(w, http.StatusOK, p.ListThemeStyleVariations(tid, thID))
				return
			}
			if len(segs) == 3 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				writeWPRESTJSON(w, http.StatusOK, p.ExportWPGlobalStylesRESTObject(tid, thID, restBaseURL))
				return
			}
		}
		// GET/PUT/POST /wp/v2/global-styles/{id} and /revisions
		if len(segs) >= 2 {
			thID := resolveGSTheme(segs[1])
			if len(segs) >= 3 && segs[2] == "revisions" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				revs := p.ListThemeRevisions(tid, thID)
				out := make([]map[string]any, 0, len(revs))
				for _, rv := range revs {
					entry := map[string]any{
						"id":       rv.RevisionID,
						"parent":   "global-styles-" + thID,
						"summary":  rv.Summary,
						"modified": rv.CreatedAt.UTC().Format("2006-01-02T15:04:05"),
						"author":   rv.AuthorID,
						"styles": map[string]any{
							"color":      map[string]any{"background": rv.GlobalStyles.BackgroundColor, "text": rv.GlobalStyles.TextColor},
							"typography": map[string]any{"fontFamily": rv.GlobalStyles.FontFamilyBody, "fontSize": rv.GlobalStyles.BaseFontSize, "lineHeight": rv.GlobalStyles.LineHeight},
						},
					}
					if len(segs) == 4 && segs[3] == rv.RevisionID {
						writeWPRESTJSON(w, http.StatusOK, entry)
						return
					}
					out = append(out, entry)
				}
				if len(segs) == 4 {
					writeWPRESTError(w, http.StatusNotFound, "rest_revision_invalid_id", "Invalid revision ID.")
					return
				}
				writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
				return
			}
			if len(segs) == 2 {
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					writeWPRESTJSON(w, http.StatusOK, p.ExportWPGlobalStylesRESTObject(tid, thID, restBaseURL))
					return
				}
				if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
					body, err := decodeRESTJSONBody(w, r)
					if err != nil {
						writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
						return
					}
					cur := p.GetThemeGlobalStyles(tid, thID)
					cur.ThemeID = thID
					if stMap, ok := body["styles"].(map[string]any); ok {
						if colMap, ok := stMap["color"].(map[string]any); ok {
							if bg, ok := colMap["background"].(string); ok && bg != "" {
								cur.BackgroundColor = bg
							}
							if tx, ok := colMap["text"].(string); ok && tx != "" {
								cur.TextColor = tx
							}
						}
						if typMap, ok := stMap["typography"].(map[string]any); ok {
							if ff, ok := typMap["fontFamily"].(string); ok && ff != "" {
								cur.FontFamilyBody = ff
							}
							if fs, ok := typMap["fontSize"].(string); ok && fs != "" {
								cur.BaseFontSize = fs
							}
							if lh, ok := typMap["lineHeight"].(string); ok && lh != "" {
								cur.LineHeight = lh
							}
						}
					}
					if palSlug, ok := body["palette_variation"].(string); ok && palSlug != "" {
						if _, pErr := p.ApplyColorPaletteVariation(ctx, pr, thID, palSlug); pErr != nil {
							writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", pErr.Error())
							return
						}
						writeWPRESTJSON(w, http.StatusOK, p.ExportWPGlobalStylesRESTObject(tid, thID, restBaseURL))
						return
					}
					if _, sErr := p.SaveThemeGlobalStyles(ctx, pr, cur); sErr != nil {
						if errors.Is(sErr, ErrForbidden) || errors.Is(sErr, ErrUnauthenticated) {
							writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit", sErr.Error())
							return
						}
						writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", sErr.Error())
						return
					}
					writeWPRESTJSON(w, http.StatusOK, p.ExportWPGlobalStylesRESTObject(tid, thID, restBaseURL))
					return
				}
			}
		}
	}

	// 1f. `/wp/v2/templates` & `/wp/v2/template-parts` (WordPress 6.7+ FSE & Plugin Templates)
	if segs[0] == "templates" || segs[0] == "template-parts" {
		wantKind := "template"
		wpType := "wp_template"
		if segs[0] == "template-parts" {
			wantKind = "template_part"
			wpType = "wp_template_part"
		}
		activeTheme := p.ActiveThemeForTenant(tid)
		formatTplREST := func(tpl ThemeTemplateRecord) map[string]any {
			thSlug := firstNonEmpty(tpl.ThemeID, activeTheme.ID)
			fullID := thSlug + "//" + tpl.Slug
			if tpl.PluginSlug != "" && !tpl.Customized {
				fullID = tpl.PluginSlug + "//" + tpl.Slug
			}
			rawContent := tpl.HTML
			if rawContent == "" && len(tpl.Blocks) > 0 {
				// V39: WordPress injects hooked blocks into template `content.raw` so editors see them.
				hc := BlockHookContext{TenantID: tid, Kind: wantKind, TargetKey: wantKind + ":" + tpl.Slug}
				if wantKind == "template_part" {
					hc.Container = "core/template-part"
				}
				blocks, _ := p.ApplyBlockTypeHooks(hc, tpl.Blocks)
				rawContent = RenderBlocksHTML(blocks)
			}
			targetHookKey := wantKind + ":" + tpl.Slug
			return map[string]any{
				"id":                    fullID,
				"slug":                  tpl.Slug,
				"theme":                 thSlug,
				"plugin":                tpl.PluginSlug,
				"type":                  wpType,
				"source":                firstNonEmpty(tpl.Source, "theme"),
				"origin":                map[bool]string{true: "plugin", false: "theme"}[tpl.PluginSlug != ""],
				"is_custom":             tpl.IsCustom || tpl.Customized,
				"area":                  tpl.Area,
				"title":                 map[string]any{"raw": tpl.Title, "rendered": tpl.Title},
				"description":           tpl.Description,
				"content":               map[string]any{"raw": rawContent, "rendered": rawContent},
				"ignored_hooked_blocks": p.IgnoredBlockHooksForTarget(tid, targetHookKey),
			}
		}
		matchTplSlug := func(subSegs []string) string {
			last := subSegs[len(subSegs)-1]
			if idx := strings.LastIndex(last, "/"); idx >= 0 {
				last = last[idx+1:]
			}
			return Slugify(last)
		}
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			all := p.ListThemeTemplates(tid, activeTheme.ID)
			out := make([]map[string]any, 0, len(all))
			for _, tpl := range all {
				if tpl.Kind == wantKind {
					out = append(out, formatTplREST(tpl))
				}
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			title, _ := extractRESTStringOrRendered(body["title"])
			content, _ := extractRESTStringOrRendered(body["content"])
			saved, sErr := p.SaveThemeTemplate(ctx, pr, ThemeTemplateRecord{
				Slug:        strOrEmpty(body["slug"]),
				ThemeID:     activeTheme.ID,
				Title:       title,
				Description: strOrEmpty(body["description"]),
				Kind:        wantKind,
				Area:        strOrEmpty(body["area"]),
				IsCustom:    true,
				HTML:        content,
			})
			if sErr != nil {
				if errors.Is(sErr, ErrForbidden) || errors.Is(sErr, ErrUnauthenticated) {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create", sErr.Error())
					return
				}
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", sErr.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusCreated, formatTplREST(saved))
			return
		}
		if len(segs) >= 2 {
			slug := matchTplSlug(segs[1:])
			var found *ThemeTemplateRecord
			for _, tpl := range p.ListThemeTemplates(tid, activeTheme.ID) {
				if tpl.Kind == wantKind && tpl.Slug == slug {
					cp := tpl
					found = &cp
					break
				}
			}
			if found == nil {
				writeWPRESTError(w, http.StatusNotFound, "rest_template_not_found", "No templates exist with that id.")
				return
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				writeWPRESTJSON(w, http.StatusOK, formatTplREST(*found))
				return
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return
				}
				up := *found
				if title, ok := extractRESTStringOrRendered(body["title"]); ok && title != "" {
					up.Title = title
				}
				if content, ok := extractRESTStringOrRendered(body["content"]); ok {
					up.HTML = content
				}
				if desc, ok := body["description"].(string); ok {
					up.Description = desc
				}
				saved, sErr := p.SaveThemeTemplate(ctx, pr, up)
				if sErr != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit", sErr.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, formatTplREST(saved))
				return
			}
			if r.Method == http.MethodDelete {
				resetTpl, dErr := p.ResetThemeTemplateToDefault(ctx, pr, activeTheme.ID, slug)
				if dErr != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", dErr.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": formatTplREST(resetTpl)})
				return
			}
		}
	}

	// 2. `/wp/v2/taxonomies` & `/wp/v2/taxonomies/{slug}`
	if segs[0] == "statuses" {
		p.serveWPRESTStatusesRoute(w, r, pr, tid, restBaseURL, segs)
		return
	}
	if segs[0] == "taxonomies" {
		canManageTax := pr != nil && p.PrincipalHasCapability(pr, "manage_categories")
		if reqContext == "edit" && !canManageTax {
			writeWPRESTError(w, http.StatusForbidden, "rest_forbidden_context", "Sorry, you are not allowed to manage terms in this taxonomy.")
			return
		}
		typeFlt := Slugify(r.URL.Query().Get("type"))
		out := make(map[string]any)
		for _, tx := range p.Taxonomies() {
			if (!boolPtrOrTrue(tx.Public) || !boolPtrOrTrue(tx.ShowInREST)) && !canManageTax {
				continue
			}
			if typeFlt != "" && !slices.Contains(tx.ObjectTypes, typeFlt) {
				continue
			}
			entry := p.formatWPRESTTaxonomySpec(restBaseURL, tx, reqContext == "edit" && canManageTax)
			if len(segs) == 2 && segs[1] == tx.Slug {
				writeWPRESTJSON(w, http.StatusOK, entry)
				return
			}
			out[tx.Slug] = entry
		}
		if len(segs) == 2 {
			writeWPRESTError(w, http.StatusNotFound, "rest_taxonomy_invalid", "Invalid taxonomy.")
			return
		}
		writeWPRESTJSON(w, http.StatusOK, out)
		return
	}

	// 3. `/wp/v2/settings`
	if len(segs) == 1 && segs[0] == "settings" {
		if pr == nil || !p.PrincipalHasCapability(pr, "manage_options") {
			if pr == nil {
				writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Authentication required to manage site settings.")
			} else {
				writeWPRESTError(w, http.StatusForbidden, "rest_forbidden", "Sorry, you are not allowed to manage site options.")
			}
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			gen := p.GetGeneralSettings(tid)
			rd := p.GetReadingSettings(tid)
			wr := p.GetWritingSettings(tid)
			dc := p.GetDiscussionSettings(tid)
			if v, ok := body["title"].(string); ok {
				gen.SiteTitle = v
			}
			if v, ok := body["description"].(string); ok {
				gen.Tagline = v
			}
			if v, ok := body["email"].(string); ok && v != "" {
				gen.AdminEmail = v
			}
			if v, ok := body["timezone"].(string); ok && v != "" {
				gen.Timezone = v
			}
			if v, ok := body["date_format"].(string); ok && v != "" {
				gen.DateFormat = v
			}
			if v, ok := body["time_format"].(string); ok && v != "" {
				gen.TimeFormat = v
			}
			if _, err := p.SaveGeneralSettings(ctx, pr, gen); err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
				return
			}
			if pp, ok := toFloat64Any(body["posts_per_page"]); ok && int(pp) >= 1 {
				rd.PostsPerPage = int(pp)
				_, _ = p.SaveReadingSettings(ctx, pr, rd)
			}
			if defFmt, ok := body["default_post_format"].(string); ok {
				wr.DefaultPostFormat = NormalizePostFormat(defFmt)
				_, _ = p.SaveWritingSettings(ctx, pr, wr)
			}
			discDirty := false
			if cs, ok := body["default_comment_status"].(string); ok && (cs == "open" || cs == "closed") {
				dc.DefaultCommentStatus = cs
				discDirty = true
			}
			if ps, ok := body["default_ping_status"].(string); ok && (ps == "open" || ps == "closed") {
				dc.DefaultPingStatus = ps
				discDirty = true
			}
			if discDirty {
				_, _ = p.SaveDiscussionSettings(ctx, pr, dc)
			}
		}
		gen := p.GetGeneralSettings(tid)
		rd := p.GetReadingSettings(tid)
		wr := p.GetWritingSettings(tid)
		dc := p.GetDiscussionSettings(tid)
		writeWPRESTJSON(w, http.StatusOK, map[string]any{
			"title":                  gen.SiteTitle,
			"description":            gen.Tagline,
			"url":                    firstNonEmpty(gen.HomeURL, gen.SiteURL, siteURL),
			"email":                  gen.AdminEmail,
			"timezone":               gen.Timezone,
			"date_format":            gen.DateFormat,
			"time_format":            gen.TimeFormat,
			"language":               gen.SiteLanguage,
			"posts_per_page":         rd.PostsPerPage,
			"default_post_format":    NormalizePostFormat(wr.DefaultPostFormat),
			"default_comment_status": dc.DefaultCommentStatus,
			"default_ping_status":    dc.DefaultPingStatus,
		})
		return
	}

	// 4. `/wp/v2/users`, `/wp/v2/users/me`, `/wp/v2/users/{id}`, and `/wp/v2/users/{id|me}/application-passwords`
	if segs[0] == "users" {
		if len(segs) >= 3 && segs[2] == "application-passwords" {
			targetUID := segs[1]
			parseAppPWOpts := func(body map[string]any) ApplicationPasswordMintOptions {
				opts := ApplicationPasswordMintOptions{
					Name:  strOrEmpty(body["name"]),
					AppID: strOrEmpty(body["app_id"]),
				}
				if rawScopes, hasS := body["scopes"]; hasS {
					switch sv := rawScopes.(type) {
					case []any:
						opts.Scopes = make([]string, 0, len(sv))
						for _, elem := range sv {
							opts.Scopes = append(opts.Scopes, fmt.Sprint(elem))
						}
					case string:
						opts.Scopes = strings.FieldsFunc(sv, func(c rune) bool { return c == ',' || c == ' ' })
					}
				}
				if rawCIDRs, hasC := body["allowed_cidrs"]; hasC {
					switch cv := rawCIDRs.(type) {
					case []any:
						opts.AllowedCIDRs = make([]string, 0, len(cv))
						for _, elem := range cv {
							opts.AllowedCIDRs = append(opts.AllowedCIDRs, fmt.Sprint(elem))
						}
					case string:
						opts.AllowedCIDRs = strings.FieldsFunc(cv, func(c rune) bool { return c == ',' || c == ' ' })
					}
				}
				if expStr := strings.TrimSpace(strOrEmpty(body["expires_at"])); expStr != "" {
					if parsed, tErr := time.Parse(time.RFC3339, expStr); tErr == nil {
						u := parsed.UTC()
						opts.ExpiresAt = &u
					}
				} else if days, dErr := strconv.Atoi(strings.TrimSpace(fmt.Sprint(body["expires_in_days"]))); dErr == nil && days > 0 {
					u := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
					opts.ExpiresAt = &u
				}
				return opts
			}

			if len(segs) == 3 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				list, err := p.ListApplicationPasswordsForUser(ctx, pr, targetUID)
				if err != nil {
					if errors.Is(err, ErrUnauthenticated) {
						writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", err.Error())
					} else {
						writeWPRESTError(w, http.StatusForbidden, "rest_cannot_list_application_passwords", err.Error())
					}
					return
				}
				formatted := make([]map[string]any, 0, len(list))
				for _, item := range list {
					formatted = append(formatted, formatWPRESTApplicationPassword(restBaseURL, targetUID, item))
				}
				writeWPRESTJSON(w, http.StatusOK, formatted)
				return
			}
			if len(segs) == 3 && r.Method == http.MethodPost {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return
				}
				secret, rec, err := p.MintScopedApplicationPasswordForUser(ctx, pr, targetUID, parseAppPWOpts(body))
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_create_application_passwords", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusCreated, map[string]any{
					"uuid":          rec.UUID,
					"app_id":        rec.AppID,
					"name":          rec.Name,
					"password":      secret,
					"scopes":        rec.Scopes,
					"allowed_cidrs": rec.AllowedCIDRs,
					"expires_at":    rec.ExpiresAt,
					"created":       rec.CreatedAt.UTC().Format(time.RFC3339),
				})
				return
			}
			if len(segs) == 3 && r.Method == http.MethodDelete {
				count, err := p.RevokeAllApplicationPasswordsForUser(ctx, pr, targetUID)
				if err != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete_application_passwords", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "count": count})
				return
			}
			if len(segs) == 4 && segs[3] == "introspect" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				curUUID := ""
				if pr != nil && pr.Attributes != nil {
					curUUID = pr.Attributes["app_password_uuid"]
				}
				if curUUID == "" {
					writeWPRESTError(w, http.StatusNotFound, "rest_no_authenticated_app_password", "Not authenticated via an Application Password.")
					return
				}
				rec, err := p.GetApplicationPasswordForUser(ctx, pr, targetUID, curUUID)
				if err != nil {
					writeWPRESTError(w, http.StatusNotFound, "rest_application_password_not_found", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, formatWPRESTApplicationPassword(restBaseURL, targetUID, rec))
				return
			}
			if len(segs) == 4 {
				pwUUID := segs[3]
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					rec, err := p.GetApplicationPasswordForUser(ctx, pr, targetUID, pwUUID)
					if err != nil {
						writeWPRESTError(w, http.StatusNotFound, "rest_application_password_not_found", err.Error())
						return
					}
					writeWPRESTJSON(w, http.StatusOK, formatWPRESTApplicationPassword(restBaseURL, targetUID, rec))
					return
				}
				if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
					body, err := decodeRESTJSONBody(w, r)
					if err != nil {
						writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
						return
					}
					updated, uErr := p.UpdateApplicationPasswordForUser(ctx, pr, targetUID, pwUUID, parseAppPWOpts(body))
					if uErr != nil {
						if errors.Is(uErr, ErrNotFound) {
							writeWPRESTError(w, http.StatusNotFound, "rest_application_password_not_found", uErr.Error())
						} else {
							writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_edit_application_password", uErr.Error())
						}
						return
					}
					writeWPRESTJSON(w, http.StatusOK, formatWPRESTApplicationPassword(restBaseURL, targetUID, updated))
					return
				}
				if r.Method == http.MethodDelete {
					prev, _ := p.GetApplicationPasswordForUser(ctx, pr, targetUID, pwUUID)
					if err := p.RevokeApplicationPasswordForUser(ctx, pr, targetUID, pwUUID); err != nil {
						if errors.Is(err, ErrNotFound) {
							writeWPRESTError(w, http.StatusNotFound, "rest_application_password_not_found", err.Error())
						} else {
							writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete_application_password", err.Error())
						}
						return
					}
					writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": formatWPRESTApplicationPassword(restBaseURL, targetUID, prev)})
					return
				}
			}
		}

		p.serveV36WPRESTUsersRoute(w, r, pr, tid, siteURL, restBaseURL, reqContext, segs, page, perPage)
		return
	}

	// 5. `/wp/v2/media` & `/wp/v2/media/{id}`
	if segs[0] == "media" {
		if p.media == nil {
			writeWPRESTError(w, http.StatusNotFound, "rest_no_media_store", "Media store is disabled.")
			return
		}
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			items, _ := p.media.List(ctx, tid, strings.TrimSpace(r.URL.Query().Get("search")))
			out := make([]map[string]any, 0, len(items))
			for _, m := range items {
				out = append(out, p.formatWPRESTMediaItem(siteURL, restBaseURL, m))
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			if err := p.checkCapability(ctx, pr, "media.upload", "media", "upload_files"); err != nil {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create", "Sorry, you are not allowed to upload media on this site.")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
			var filename, mimeType, altText, caption string
			var rawBytes []byte
			ctHdr := r.Header.Get("Content-Type")
			if strings.HasPrefix(strings.ToLower(ctHdr), "multipart/form-data") {
				if err := r.ParseMultipartForm(32 << 20); err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_upload_bad_form", err.Error())
					return
				}
				f, fh, err := r.FormFile("file")
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_upload_no_data", "Missing 'file' field in multipart upload.")
					return
				}
				defer f.Close()
				filename = fh.Filename
				mimeType = fh.Header.Get("Content-Type")
				rawBytes, _ = io.ReadAll(f)
				altText = r.FormValue("alt_text")
				caption = r.FormValue("caption")
			} else {
				rawBytes, _ = io.ReadAll(r.Body)
				mimeType = strings.TrimSpace(strings.Split(ctHdr, ";")[0])
				if cd := r.Header.Get("Content-Disposition"); cd != "" {
					if _, params, pErr := mime.ParseMediaType(cd); pErr == nil && params["filename"] != "" {
						filename = params["filename"]
					}
				}
				if filename == "" {
					filename = "upload.bin"
				}
			}
			if len(rawBytes) == 0 {
				writeWPRESTError(w, http.StatusBadRequest, "rest_upload_no_data", "No data supplied.")
				return
			}
			if qErr := p.CheckSiteUploadQuota(ctx, tid, int64(len(rawBytes))); qErr != nil {
				writeWPRESTError(w, http.StatusRequestEntityTooLarge, "rest_upload_quota_exceeded", qErr.Error())
				return
			}
			actor := "system"
			if pr != nil && pr.ID != "" {
				actor = pr.ID
			}
			_ = mimeType
			cleanBytes, exifMeta, scrubbed := p.MaybeScrubUploadedMediaBytes(tid, rawBytes)
			saved, err := p.media.Put(ctx, tid, filename, altText, caption, actor, cleanBytes)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_upload_error", err.Error())
				return
			}
			p.RecordMediaEXIFSummary(ctx, pr, saved, exifMeta, scrubbed)
			_, _ = p.RegenerateMediaThumbnails(ctx, pr, saved.ID)
			writeWPRESTJSON(w, http.StatusCreated, p.formatWPRESTMediaItem(siteURL, restBaseURL, saved))
			return
		}
		if len(segs) == 3 && segs[2] == "post-process" && r.Method == http.MethodPost {
			if err := p.checkCapability(ctx, pr, "media.regenerate", "media", "upload_files"); err != nil {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit", err.Error())
				return
			}
			mid := segs[1]
			if _, err := p.RegenerateMediaThumbnails(ctx, pr, mid); err != nil {
				if errors.Is(err, ErrNotFound) {
					writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid media ID.")
				} else {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_edit", err.Error())
				}
				return
			}
			mItem, _, err := p.media.Get(ctx, tid, mid)
			if err != nil {
				writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid media ID.")
				return
			}
			writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTMediaItem(siteURL, restBaseURL, mItem))
			return
		}
		if len(segs) == 3 && segs[2] == "edit" && r.Method == http.MethodPost {
			if err := p.checkCapability(ctx, pr, "media.edit_image", "media", "upload_files"); err != nil {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit_image", err.Error())
				return
			}
			mid := segs[1]
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			var editIn ImageEditInput
			editIn.Action = strOrEmpty(body["action"])
			if mods, ok := body["modifiers"].([]any); ok && len(mods) > 0 {
				if modMap, ok := mods[0].(map[string]any); ok {
					mType := strings.ToLower(strOrEmpty(modMap["type"]))
					argsMap, _ := modMap["args"].(map[string]any)
					switch mType {
					case "rotate":
						ang, _ := strconv.Atoi(fmt.Sprint(argsMap["angle"]))
						if ang == -90 || ang == 270 {
							editIn.Action = "rotate_ccw"
						} else {
							editIn.Action = "rotate_cw"
						}
					case "crop":
						editIn.Action = "crop"
						editIn.CropX, _ = strconv.Atoi(fmt.Sprint(argsMap["left"]))
						editIn.CropY, _ = strconv.Atoi(fmt.Sprint(argsMap["top"]))
						editIn.CropW, _ = strconv.Atoi(fmt.Sprint(argsMap["width"]))
						editIn.CropH, _ = strconv.Atoi(fmt.Sprint(argsMap["height"]))
						editIn.AspectPreset = strOrEmpty(argsMap["aspect"])
					case "scale":
						editIn.Action = "scale"
						editIn.TargetWidth, _ = strconv.Atoi(fmt.Sprint(argsMap["width"]))
						editIn.TargetHeight, _ = strconv.Atoi(fmt.Sprint(argsMap["height"]))
					}
				}
			}
			if editIn.Action == "" {
				editIn.Action = "rotate_cw"
			}
			updated, eErr := p.EditMediaImage(ctx, pr, mid, editIn)
			if eErr != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_image_crop_failed", eErr.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusCreated, p.formatWPRESTMediaItem(siteURL, restBaseURL, updated))
			return
		}
		if len(segs) == 2 {
			mid := segs[1]
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				m, _, err := p.media.Get(ctx, tid, mid)
				if err != nil {
					writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid media ID.")
					return
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTMediaItem(siteURL, restBaseURL, m))
				return
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				if err := p.checkCapability(ctx, pr, "media.edit", "media", "upload_files"); err != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit", err.Error())
					return
				}
				cur, _, err := p.media.Get(ctx, tid, mid)
				if err != nil {
					writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid media ID.")
					return
				}
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return
				}
				title, altText, captionStr, desc := cur.Title, cur.AltText, cur.Caption, cur.Description
				if t, ok := extractRESTStringOrRendered(body["title"]); ok {
					title = t
				}
				if alt, ok := body["alt_text"].(string); ok {
					altText = alt
				}
				if capStr, ok := extractRESTStringOrRendered(body["caption"]); ok {
					captionStr = capStr
				}
				updated, err := p.UpdateMediaDetails(ctx, pr, mid, title, altText, captionStr, desc)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_edit", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTMediaItem(siteURL, restBaseURL, updated))
				return
			}
			if r.Method == http.MethodDelete {
				if _, err := p.SafeDeleteMedia(ctx, pr, mid, true, true); err != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": mid})
				return
			}
		}
	}

	// 6. `/wp/v2/comments` & `/wp/v2/comments/{id}`
	if segs[0] == "comments" {
		p.serveV37WPRESTCommentsRoute(w, r, pr, tid, siteURL, restBaseURL, reqContext, segs, page, perPage)
		return
	}

	// 7. `/wp/v2/categories`, `/wp/v2/tags`, or custom public Taxonomy `rest_base`
	if tx, ok := p.resolveRESTTaxonomy(segs[0]); ok {
		restBase := segs[0]
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			searchLow := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
			slugFlt := Slugify(r.URL.Query().Get("slug"))
			terms := p.ListTerms(tid, tx.Slug)
			out := make([]map[string]any, 0, len(terms))
			for _, tm := range terms {
				if slugFlt != "" && Slugify(tm.Slug) != slugFlt {
					continue
				}
				if searchLow != "" && !strings.Contains(strings.ToLower(tm.Name), searchLow) && !strings.Contains(strings.ToLower(tm.Description), searchLow) {
					continue
				}
				out = append(out, p.formatWPRESTTerm(siteURL, restBaseURL, restBase, tm))
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			var sanTermMeta map[string]any
			if rawMeta, ok := body["meta"].(map[string]any); ok && len(rawMeta) > 0 {
				var stCode int
				var restCode string
				sanTermMeta, stCode, restCode, err = p.ValidateRESTMetaInput(ctx, pr, tid, "term", tx.Slug, "", rawMeta)
				if err != nil {
					writeWPRESTError(w, stCode, restCode, err.Error())
					return
				}
			}
			created, err := p.CreateTerm(ctx, pr, tx.Slug, strOrEmpty(body["name"]), strOrEmpty(body["slug"]), strOrEmpty(body["parent"]), strOrEmpty(body["description"]))
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create", err.Error())
				} else {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
				}
				return
			}
			if len(sanTermMeta) > 0 {
				_, _ = p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "taxonomy_term", Subtype: tx.Slug, ObjectID: created.ID, TenantID: tid}, Record(sanTermMeta))
			}
			writeWPRESTJSON(w, http.StatusCreated, p.formatWPRESTTerm(siteURL, restBaseURL, restBase, created))
			return
		}
		if len(segs) == 2 {
			termID := segs[1]
			var found *Term
			for _, tm := range p.ListTerms(tid, tx.Slug) {
				if tm.ID == termID || tm.Slug == Slugify(termID) {
					cp := tm
					found = &cp
					break
				}
			}
			if found == nil {
				writeWPRESTError(w, http.StatusNotFound, "rest_term_invalid", "Term does not exist.")
				return
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTTerm(siteURL, restBaseURL, restBase, *found))
				return
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, _ := decodeRESTJSONBody(w, r)
				var sanTermMeta map[string]any
				if rawMeta, ok := body["meta"].(map[string]any); ok && len(rawMeta) > 0 {
					var stCode int
					var restCode string
					var mErr error
					sanTermMeta, stCode, restCode, mErr = p.ValidateRESTMetaInput(ctx, pr, tid, "term", tx.Slug, found.ID, rawMeta)
					if mErr != nil {
						writeWPRESTError(w, stCode, restCode, mErr.Error())
						return
					}
				}
				name := firstNonEmpty(strOrEmpty(body["name"]), found.Name)
				slug := firstNonEmpty(strOrEmpty(body["slug"]), found.Slug)
				desc := found.Description
				if d, has := body["description"].(string); has {
					desc = d
				}
				par := found.ParentID
				if pv, has := body["parent"].(string); has {
					par = pv
				}
				updated, err := p.UpdateTerm(ctx, pr, found.ID, name, slug, par, desc)
				if err != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_update", err.Error())
					return
				}
				if len(sanTermMeta) > 0 {
					_, _ = p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "taxonomy_term", Subtype: tx.Slug, ObjectID: found.ID, TenantID: tid}, Record(sanTermMeta))
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTTerm(siteURL, restBaseURL, restBase, updated))
				return
			}
			if r.Method == http.MethodDelete {
				if err := p.DeleteTerm(ctx, pr, found.ID); err != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": p.formatWPRESTTerm(siteURL, restBaseURL, restBase, *found)})
				return
			}
		}
	}

	// 8. `/wp/v2/posts`, `/wp/v2/pages`, or registered public CPT `rest_base`
	if ct, ok := p.resolveRESTContentType(segs[0]); ok {
		restBase := segs[0]
		editCap := "edit_posts"
		if ct.Slug == "page" {
			editCap = "edit_pages"
		}
		canEdit := pr != nil && p.PrincipalHasCapability(pr, editCap)
		if reqContext == "edit" && !canEdit {
			writeWPRESTError(w, http.StatusForbidden, "rest_forbidden_context", "Sorry, you are not allowed to edit posts in this post type.")
			return
		}

		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			p.MaybeSpawnRequestCron(ctx, tid)
			statusQ := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
			if statusQ == "" {
				statusQ = "publish"
			}
			if statusQ != "publish" && !canEdit {
				writeWPRESTError(w, http.StatusForbidden, "rest_invalid_param", "Querying non-published status requires edit capability.")
				return
			}
			statusFilter := string(fromRESTStatus(statusQ))
			if statusQ == "any" && canEdit {
				statusFilter = ""
			}
			rawItems := p.ListContent(tid, ct.Slug, statusFilter, strings.TrimSpace(r.URL.Query().Get("search")))
			slugFlt := Slugify(r.URL.Query().Get("slug"))
			authorFlt := strings.TrimSpace(r.URL.Query().Get("author"))
			catFlt := strings.TrimSpace(r.URL.Query().Get("categories"))
			tagFlt := strings.TrimSpace(r.URL.Query().Get("tags"))

			out := make([]map[string]any, 0, len(rawItems))
			for _, it := range rawItems {
				if it.Visibility == "private" && !canEdit {
					continue
				}
				if slugFlt != "" && Slugify(it.Slug) != slugFlt {
					continue
				}
				if authorFlt != "" && it.AuthorID != authorFlt {
					continue
				}
				if catFlt != "" && !slices.Contains(it.TermIDs, catFlt) {
					continue
				}
				if tagFlt != "" && !slices.Contains(it.TermIDs, tagFlt) {
					continue
				}
				out = append(out, p.formatWPRESTContentItem(ctx, tid, siteURL, restBaseURL, restBase, ct, it, reqContext == "edit" && canEdit, embed))
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return
		}

		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			var sanPostMeta map[string]any
			if rawMeta, ok := body["meta"].(map[string]any); ok && len(rawMeta) > 0 {
				var stCode int
				var restCode string
				sanPostMeta, stCode, restCode, err = p.ValidateRESTMetaInput(ctx, pr, tid, "post", ct.Slug, "", rawMeta)
				if err != nil {
					writeWPRESTError(w, stCode, restCode, err.Error())
					return
				}
			}
			in := p.parseRESTContentInput(tid, ct, nil, body)
			for k, v := range sanPostMeta {
				in.Fields[k] = v
			}
			saved, err := p.SaveContent(ctx, pr, ct.Slug, "", in)
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create", err.Error())
				} else {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
				}
				return
			}
			w.Header().Set("Location", fmt.Sprintf("%s/wp/v2/%s/%s", restBaseURL, restBase, url.PathEscape(saved.ID)))
			writeWPRESTJSON(w, http.StatusCreated, p.formatWPRESTContentItem(ctx, tid, siteURL, restBaseURL, restBase, ct, saved, true, embed))
			return
		}

		if len(segs) >= 3 && p.serveWPRESTContentSubresourceRoute(w, r, pr, tid, siteURL, restBaseURL, restBase, ct, canEdit, segs, page, perPage) {
			return
		}

		if len(segs) == 2 {
			id := segs[1]
			it, _, err := p.GetContent(tid, ct.Slug, id)
			if err != nil {
				writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid post ID.")
				return
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				if (it.Status != StatusPublished || it.Visibility == "private") && !canEdit {
					writeWPRESTError(w, http.StatusForbidden, "rest_forbidden", "Sorry, you are not allowed to read this post.")
					return
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTContentItem(ctx, tid, siteURL, restBaseURL, restBase, ct, it, reqContext == "edit" && canEdit, embed))
				return
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return
				}
				var sanPostMeta map[string]any
				if rawMeta, ok := body["meta"].(map[string]any); ok && len(rawMeta) > 0 {
					var stCode int
					var restCode string
					sanPostMeta, stCode, restCode, err = p.ValidateRESTMetaInput(ctx, pr, tid, "post", ct.Slug, id, rawMeta)
					if err != nil {
						writeWPRESTError(w, stCode, restCode, err.Error())
						return
					}
				}
				in := p.parseRESTContentInput(tid, ct, &it, body)
				for k, v := range sanPostMeta {
					in.Fields[k] = v
				}
				saved, err := p.SaveContent(ctx, pr, ct.Slug, id, in)
				if err != nil {
					if errors.Is(err, ErrBlockLockViolation) {
						writeWPRESTError(w, http.StatusForbidden, "rest_block_locked", err.Error())
					} else if errors.Is(err, ErrForbidden) {
						writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit", err.Error())
					} else {
						writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
					}
					return
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTContentItem(ctx, tid, siteURL, restBaseURL, restBase, ct, saved, true, embed))
				return
			}
			if r.Method == http.MethodDelete {
				force := r.URL.Query().Get("force") == "true" || r.URL.Query().Get("force") == "1"
				prevJSON := p.formatWPRESTContentItem(ctx, tid, siteURL, restBaseURL, restBase, ct, it, true, false)
				if force {
					if err := p.DeleteContent(ctx, pr, ct.Slug, id, true); err != nil {
						writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", err.Error())
						return
					}
					writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prevJSON})
					return
				}
				trashed, err := p.TrashContent(ctx, pr, ct.Slug, id)
				if err != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_trash", err.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTContentItem(ctx, tid, siteURL, restBaseURL, restBase, ct, trashed, true, false))
				return
			}
		}
	}

	// 9. V31 `/wp/v2/plugins` & `/wp/v2/plugins/{plugin}` (WordPress 6.5+ Plugin REST CRUD)
	if segs[0] == "plugins" {
		canPlugins := pr != nil && (p.PrincipalHasCapability(pr, "activate_plugins") || p.PrincipalHasCapability(pr, "manage_options"))
		if !canPlugins {
			if pr == nil {
				writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to manage plugins for this site.")
			} else {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_view_plugins", "Sorry, you are not allowed to manage plugins for this site.")
			}
			return
		}
		if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			stFlt := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
			searchQ := strings.TrimSpace(r.URL.Query().Get("search"))
			var combined []PluginView
			allPlgs, _ := p.ListPlugins(tid, firstNonEmpty(stFlt, "all"), searchQ)
			combined = append(combined, allPlgs...)
			if stFlt == "" || stFlt == "must-use" || stFlt == "mustuse" {
				muPlgs, _ := p.ListPlugins(tid, "mustuse", searchQ)
				combined = append(combined, muPlgs...)
			}
			if stFlt == "" || stFlt == "drop-in" || stFlt == "dropins" {
				diPlgs, _ := p.ListPlugins(tid, "dropins", searchQ)
				combined = append(combined, diPlgs...)
			}
			out := make([]map[string]any, 0, len(combined))
			for _, pv := range combined {
				out = append(out, formatPluginForWPREST(pv, restBaseURL))
			}
			writeWPRESTJSON(w, http.StatusOK, out)
			return
		}
		if len(segs) == 1 && r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			slug := Slugify(strOrEmpty(body["slug"]))
			if slug == "" {
				writeWPRESTError(w, http.StatusBadRequest, "rest_missing_callback_param", "Missing parameter(s): slug")
				return
			}
			pv, iErr := p.InstallCatalogPlugin(ctx, pr, slug)
			if iErr != nil {
				if errors.Is(iErr, ErrNotFound) {
					writeWPRESTError(w, http.StatusNotFound, "rest_plugin_not_found", iErr.Error())
				} else {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_install_plugin", iErr.Error())
				}
				return
			}
			if strings.EqualFold(strOrEmpty(body["status"]), "active") {
				activated, aErr := p.ActivatePlugin(ctx, pr, slug)
				if aErr != nil {
					writeWPRESTError(w, http.StatusConflict, "rest_cannot_activate_plugin", aErr.Error())
					return
				}
				pv = activated
			}
			writeWPRESTJSON(w, http.StatusCreated, formatPluginForWPREST(pv, restBaseURL))
			return
		}
		if len(segs) >= 2 {
			targetSlug := Slugify(segs[len(segs)-1])
			pv := p.getPluginView(tid, targetSlug)
			if pv.Slug == "" {
				writeWPRESTError(w, http.StatusNotFound, "rest_plugin_not_found", "Unable to find plugin.")
				return
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				writeWPRESTJSON(w, http.StatusOK, formatPluginForWPREST(pv, restBaseURL))
				return
			}
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
				body, err := decodeRESTJSONBody(w, r)
				if err != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
					return
				}
				desired := strings.ToLower(strings.TrimSpace(strOrEmpty(body["status"])))
				switch desired {
				case "active":
					updated, aErr := p.ActivatePlugin(ctx, pr, targetSlug)
					if aErr != nil {
						writeWPRESTError(w, http.StatusConflict, "rest_cannot_activate_plugin", aErr.Error())
						return
					}
					pv = updated
				case "inactive":
					updated, dErr := p.DeactivatePlugin(ctx, pr, targetSlug)
					if dErr != nil {
						writeWPRESTError(w, http.StatusConflict, "rest_cannot_deactivate_plugin", dErr.Error())
						return
					}
					pv = updated
				}
				writeWPRESTJSON(w, http.StatusOK, formatPluginForWPREST(pv, restBaseURL))
				return
			}
			if r.Method == http.MethodDelete {
				prev := formatPluginForWPREST(pv, restBaseURL)
				if dErr := p.DeletePlugin(ctx, pr, targetSlug); dErr != nil {
					writeWPRESTError(w, http.StatusConflict, "rest_cannot_delete_plugin", dErr.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
				return
			}
		}
	}

	// 10. V31 `/wp/v2/block-renderer/{namespace}/{name}` (WordPress 6.7+ Server-Side Dynamic Block Preview)
	if segs[0] == "block-renderer" && len(segs) >= 2 && (r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodPost) {
		if pr == nil || !p.PrincipalHasCapability(pr, "edit_posts") {
			if pr == nil {
				writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to render blocks.")
			} else {
				writeWPRESTError(w, http.StatusForbidden, "rest_block_cannot_read", "Sorry, you are not allowed to render blocks.")
			}
			return
		}
		blockName := strings.Join(segs[1:], "/")
		attrs := make(map[string]string)
		for k, vs := range r.URL.Query() {
			if len(vs) == 0 {
				continue
			}
			if strings.HasPrefix(k, "attributes[") && strings.HasSuffix(k, "]") {
				attrKey := k[len("attributes[") : len(k)-1]
				if attrKey != "" {
					attrs[attrKey] = vs[0]
				}
			}
		}
		postID := strings.TrimSpace(r.URL.Query().Get("post_id"))
		if r.Method == http.MethodPost {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			if postID == "" && body["post_id"] != nil {
				postID = strings.TrimSpace(fmt.Sprint(body["post_id"]))
			}
			if rawAttrs, ok := body["attributes"].(map[string]any); ok {
				for k, v := range rawAttrs {
					if v != nil {
						attrs[k] = fmt.Sprint(v)
					}
				}
			}
		}
		rendered, err := p.RenderDynamicBlockPreviewHTML(ctx, tid, siteURL, blockName, postID, attrs)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				writeWPRESTError(w, http.StatusNotFound, "rest_block_type_invalid", "Invalid block type.")
				return
			}
			writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", err.Error())
			return
		}
		writeWPRESTJSON(w, http.StatusOK, map[string]any{"rendered": rendered})
		return
	}

	// 11. V31 `/wp/v2/search` (WordPress Unified Cross-Type Search: `type=post|term|post-format`)
	if segs[0] == "search" && len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		hits := p.ExecuteWPRESTSearch(
			tid,
			siteURL,
			restBaseURL,
			r.URL.Query().Get("search"),
			r.URL.Query().Get("type"),
			r.URL.Query().Get("subtype"),
		)
		writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, hits, page, perPage))
		return
	}

	// 12. V32 `/wp/v2/redirects`, `/wp/v2/menus`, `/wp/v2/menu-items`, `/wp/v2/menu-locations`, `/wp/v2/sidebars`, `/wp/v2/widgets`, `/wp/v2/widget-types`
	if p.serveV32WPRESTRoutes(w, r, pr, tid, siteURL, restBaseURL, segs, page, perPage) {
		return
	}

	// 13. V33 `/wp/v2/block-patterns/patterns` & `/wp/v2/block-patterns/categories`
	if segs[0] == "block-patterns" && len(segs) == 2 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		if pr == nil || !p.PrincipalHasCapability(pr, "edit_posts") {
			if pr == nil {
				writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to browse block patterns.")
			} else {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_view", "Sorry, you are not allowed to browse block patterns.")
			}
			return
		}
		switch segs[1] {
		case "patterns":
			catFlt := strings.TrimSpace(r.URL.Query().Get("category"))
			list := p.ListAllPatterns(tid, catFlt)
			out := make([]map[string]any, 0, len(list))
			for _, pat := range list {
				out = append(out, FormatPatternForWPREST(pat))
			}
			writeWPRESTJSON(w, http.StatusOK, out)
			return
		case "categories":
			writeWPRESTJSON(w, http.StatusOK, p.ListBlockPatternCategories(tid))
			return
		}
	}

	// 14. V35 `/wp/v2/block-types`, `/wp/v2/themes`, & `/wp/v2/block-directory/search`
	if p.serveV35WPRESTRoutes(w, r, pr, tid, siteURL, restBaseURL, segs, page, perPage) {
		return
	}

	writeWPRESTError(w, http.StatusNotFound, "rest_no_route", "No route was found matching the URL and request method.")
}

func (p *Panel) formatWPRESTComment(siteURL, restBaseURL string, cm Comment, includePrivate bool) map[string]any {
	st := cm.Status
	if st == "pending" {
		st = "hold"
	}
	typ := "comment"
	if strings.HasPrefix(cm.Body, "[Pingback]") {
		typ = "pingback"
	} else if strings.HasPrefix(cm.Body, "[Trackback]") {
		typ = "trackback"
	}
	out := map[string]any{
		"id":          cm.ID,
		"post":        cm.ContentID,
		"parent":      cm.ParentID,
		"author_name": cm.AuthorName,
		"author_url":  cm.AuthorURL,
		"date":        cm.CreatedAt.UTC().Format("2006-01-02T15:04:05"),
		"date_gmt":    cm.CreatedAt.UTC().Format("2006-01-02T15:04:05"),
		"content":     map[string]any{"rendered": `<p>` + html.EscapeString(cm.Body) + `</p>`},
		"status":      st,
		"type":        typ,
		"meta":        p.BuildRESTMetaProjection(cm.TenantID, "comment", "", cm.ID, cm.Meta),
		"_links": map[string]any{
			"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/comments/%s", restBaseURL, url.PathEscape(cm.ID))}},
			"collection": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/comments", restBaseURL)}},
		},
	}
	if includePrivate {
		out["author_email"] = cm.AuthorEmail
		out["content"] = map[string]any{
			"raw":      cm.Body,
			"rendered": `<p>` + html.EscapeString(cm.Body) + `</p>`,
		}
	}
	return out
}

// ============================================================================
// 2. Canonical `revision.php` Autosave Diff & WordPress Heartbeat Recovery API
// ============================================================================

// ResolveRevisionTargetByID locates the ContentTypeSpec, ContentItem, and revision number
// when WordPress `revision.php?revision={id}` or `/admin/revisions?content_id={id}&to={rev}` is requested.
func (p *Panel) ResolveRevisionTargetByID(tenantID, contentIDOrRevToken string) (ContentTypeSpec, ContentItem, int, error) {
	tok := strings.TrimSpace(contentIDOrRevToken)
	if tok == "" {
		return ContentTypeSpec{}, ContentItem{}, 0, ErrNotFound
	}
	// Accept `{contentID}:{revNum}` or `{contentID}` directly
	var explicitRev int
	if colon := strings.LastIndexByte(tok, ':'); colon > 0 {
		if n, err := strconv.Atoi(tok[colon+1:]); err == nil && n > 0 {
			explicitRev = n
			tok = tok[:colon]
		}
	}
	matchSite := p.contentSiteMatcher(tenantID)
	p.cms.mu.RLock()
	it, exists := p.cms.Content[tok]
	p.cms.mu.RUnlock()
	if !exists || !matchSite(it.TenantID) {
		return ContentTypeSpec{}, ContentItem{}, 0, ErrNotFound
	}
	p.mu.RLock()
	ct, ok := p.contentTypes[it.Type]
	p.mu.RUnlock()
	if !ok {
		ct = ContentTypeSpec{Slug: it.Type, Title: it.Type}
	}
	return ct, it, explicitRev, nil
}

// CompareContentWithAutosave synthesizes a WordPress `revision.php` side-by-side comparison
// between the currently saved ContentItem (`FromRev`) and the user's pending `ContentAutosave` (`ToRev`).
func (p *Panel) CompareContentWithAutosave(tenantID, contentType, contentID, authorID string) (RevisionComparison, ContentAutosave, error) {
	cType := Slugify(contentType)
	item, revs, err := p.GetContent(tenantID, cType, contentID)
	if err != nil {
		return RevisionComparison{}, ContentAutosave{}, err
	}
	as, ok := p.GetAutosave(tenantID, cType, contentID, authorID)
	if !ok {
		return RevisionComparison{}, ContentAutosave{}, ErrNotFound
	}
	baseRev := ContentRevision{
		Revision:   item.CurrentRevision,
		Status:     item.Status,
		Title:      item.Title,
		Slug:       item.Slug,
		Excerpt:    item.Excerpt,
		Blocks:     slices.Clone(item.Blocks),
		Fields:     cloneRecord(item.Fields),
		AuthorID:   item.AuthorID,
		CreatedAt:  item.UpdatedAt,
		ChangeNote: "Saved version",
	}
	asRev := ContentRevision{
		Revision:   item.CurrentRevision + 1,
		Status:     item.Status,
		Title:      as.Title,
		Slug:       as.Slug,
		Excerpt:    as.Excerpt,
		Blocks:     slices.Clone(as.Blocks),
		Fields:     cloneRecord(as.Fields),
		AuthorID:   as.AuthorID,
		CreatedAt:  as.UpdatedAt,
		ChangeNote: "Pending Autosave Backup",
	}

	titleRows, titleChg := buildSideBySideDiffRows(baseRev.Title, asRev.Title)
	bodyRows, bodyChg := buildSideBySideDiffRows(formatRevisionBlocksForDiff(baseRev.Blocks), formatRevisionBlocksForDiff(asRev.Blocks))
	excRows, excChg := buildSideBySideDiffRows(baseRev.Excerpt, asRev.Excerpt)
	fields := []RevisionDiffField{
		{Key: "title", Label: "Title", HasChanges: titleChg, Rows: titleRows},
		{Key: "content", Label: "Content", HasChanges: bodyChg, Rows: bodyRows},
	}
	if excChg || baseRev.Excerpt != "" || asRev.Excerpt != "" {
		fields = append(fields, RevisionDiffField{Key: "excerpt", Label: "Excerpt", HasChanges: excChg, Rows: excRows})
	}
	return RevisionComparison{
		Item:           item,
		Revisions:      append(slices.Clone(revs), asRev),
		FromRev:        &baseRev,
		ToRev:          asRev,
		CompareTwo:     false,
		FromAuthorName: p.resolveAuthorDisplayName(tenantID, baseRev.AuthorID),
		ToAuthorName:   p.resolveAuthorDisplayName(tenantID, asRev.AuthorID),
		HasAnyDiff:     titleChg || bodyChg || excChg,
		Fields:         fields,
	}, as, nil
}

// HeartbeatAutosavePayload carries the `wp_autosave` draft snapshot inside a WordPress Heartbeat tick.
type HeartbeatAutosavePayload struct {
	PostID          string         `json:"post_id"`
	PostType        string         `json:"post_type"`
	BaseRevision    int            `json:"base_revision,omitempty"`
	Title           string         `json:"post_title"`
	Slug            string         `json:"post_name,omitempty"`
	Excerpt         string         `json:"excerpt,omitempty"`
	Content         string         `json:"content,omitempty"`
	Blocks          []ContentBlock `json:"blocks,omitempty"`
	FeaturedMediaID string         `json:"featured_media_id,omitempty"`
	PostFormat      string         `json:"post_format,omitempty"`
	CommentStatus   string         `json:"comment_status,omitempty"`
	PingStatus      string         `json:"ping_status,omitempty"`
}

// HeartbeatLockRefreshPayload carries `wp-refresh-post-lock` inside a WordPress Heartbeat tick.
type HeartbeatLockRefreshPayload struct {
	PostID   string `json:"post_id"`
	PostType string `json:"post_type,omitempty"`
	Lock     string `json:"lock,omitempty"`
}

// HeartbeatRequest models a batched WordPress Heartbeat API (`admin-ajax.php?action=heartbeat` / `/admin/api/heartbeat`) payload.
type HeartbeatRequest struct {
	ScreenID         string                       `json:"screen_id,omitempty"`
	Interval         int                          `json:"interval,omitempty"`
	Autosave         *HeartbeatAutosavePayload    `json:"wp_autosave,omitempty"`
	RefreshPostLock  *HeartbeatLockRefreshPayload `json:"wp-refresh-post-lock,omitempty"`
	CheckLockedPosts []string                     `json:"wp-check-locked-posts,omitempty"`
	CheckLockedType  string                       `json:"wp_check_locked_type,omitempty"`
}

// HeartbeatResponse returns batched autosave, post-lock, auth-check, and server-clock status.
type HeartbeatResponse struct {
	WPAuthCheck     bool              `json:"wp-auth-check"`
	ServerTime      int64             `json:"server_time"`
	RecommendedTick int               `json:"heartbeat_interval"`
	Autosave        map[string]any    `json:"wp_autosave,omitempty"`
	RefreshPostLock map[string]any    `json:"wp-refresh-post-lock,omitempty"`
	LockedPosts     map[string]string `json:"wp-check-locked-posts,omitempty"`
}

// ProcessHeartbeat executes a batched WordPress Heartbeat tick (`wp_autosave`, `wp-refresh-post-lock`, `wp-check-locked-posts`).
func (p *Panel) ProcessHeartbeat(ctx context.Context, pr *Principal, req HeartbeatRequest) HeartbeatResponse {
	now := time.Now().UTC()
	resp := HeartbeatResponse{
		WPAuthCheck:     pr != nil && p.enforceAccountActive(pr) == nil,
		ServerTime:      now.Unix(),
		RecommendedTick: 30,
	}
	if !resp.WPAuthCheck {
		return resp
	}
	tid := effectiveTenantID(pr, true)

	// 1. `wp_autosave`: Persist non-destructive per-user autosave snapshot
	if req.Autosave != nil {
		cType := firstNonEmpty(Slugify(req.Autosave.PostType), "post")
		postID := strings.TrimSpace(req.Autosave.PostID)
		var existing ContentItem
		var hasExisting bool
		if postID != "" {
			if ex, _, gErr := p.GetContent(tid, cType, postID); gErr == nil {
				existing = ex
				hasExisting = true
			}
		}
		blks := slices.Clone(req.Autosave.Blocks)
		if len(blks) == 0 && strings.TrimSpace(req.Autosave.Content) != "" {
			for _, para := range strings.Split(strings.ReplaceAll(strings.TrimSpace(req.Autosave.Content), "\r\n", "\n"), "\n\n") {
				if pTrim := strings.TrimSpace(para); pTrim != "" {
					blks = append(blks, ContentBlock{Type: "paragraph", Text: pTrim})
				}
			}
		} else if len(blks) == 0 && hasExisting {
			blks = slices.Clone(existing.Blocks)
		}
		fields := make(map[string]any)
		if hasExisting && existing.Fields != nil {
			for k, v := range existing.Fields {
				fields[k] = cloneAnyValue(v)
			}
		}
		if req.Autosave.PostFormat != "" {
			fields["post_format"] = NormalizePostFormat(req.Autosave.PostFormat)
		}
		if req.Autosave.PingStatus == "open" || req.Autosave.PingStatus == "closed" {
			fields["ping_status"] = req.Autosave.PingStatus
		}
		var termIDs []string
		if hasExisting {
			termIDs = slices.Clone(existing.TermIDs)
		}
		as, err := p.SaveAutosave(ctx, pr, cType, postID, ContentInput{
			BaseRevision:    req.Autosave.BaseRevision,
			Title:           firstNonEmpty(req.Autosave.Title, existing.Title),
			Slug:            firstNonEmpty(req.Autosave.Slug, existing.Slug),
			Excerpt:         firstNonEmpty(req.Autosave.Excerpt, existing.Excerpt),
			CommentStatus:   firstNonEmpty(req.Autosave.CommentStatus, existing.CommentStatus),
			FeaturedMediaID: firstNonEmpty(req.Autosave.FeaturedMediaID, existing.FeaturedMediaID),
			TermIDs:         termIDs,
			Blocks:          blks,
			Fields:          fields,
		})
		if err != nil {
			resp.Autosave = map[string]any{"success": false, "message": err.Error()}
		} else {
			resp.Autosave = map[string]any{
				"success":     true,
				"autosave_id": as.ID,
				"updated_at":  as.UpdatedAt.UTC().Format(time.RFC3339),
				"conflict":    as.IsConflictCopy,
			}
		}
	}

	// 2. `wp-refresh-post-lock`: Renew active edit lock or report lock takeover by another user
	if req.RefreshPostLock != nil && strings.TrimSpace(req.RefreshPostLock.PostID) != "" {
		cType := firstNonEmpty(Slugify(req.RefreshPostLock.PostType), "post")
		postID := strings.TrimSpace(req.RefreshPostLock.PostID)
		lock, acquired := p.AcquireContentLock(tid, cType, postID, pr, false)
		if !acquired {
			resp.RefreshPostLock = map[string]any{
				"lock_error": map[string]any{
					"text":        fmt.Sprintf("%s has taken over and is currently editing.", firstNonEmpty(lock.UserName, lock.UserID)),
					"holder_id":   lock.UserID,
					"holder_name": lock.UserName,
				},
			}
		} else {
			resp.RefreshPostLock = map[string]any{
				"new_lock":   fmt.Sprintf("%d:%s", lock.ExpiresAt.Unix(), lock.UserID),
				"expires_at": lock.ExpiresAt.UTC().Format(time.RFC3339),
			}
		}
	}

	// 3. `wp-check-locked-posts`: Report active post locks for WP_Posts_List_Table badges
	if len(req.CheckLockedPosts) > 0 {
		cType := firstNonEmpty(Slugify(req.CheckLockedType), "post")
		active := p.ActiveContentLocks(tid, cType)
		locked := make(map[string]string)
		for _, pid := range req.CheckLockedPosts {
			cleanID := strings.TrimPrefix(strings.TrimSpace(pid), "post-")
			if lk, ok := active[cleanID]; ok && lk.UserID != pr.ID {
				locked[pid] = firstNonEmpty(lk.UserName, lk.UserID)
			}
		}
		if len(locked) > 0 {
			resp.LockedPosts = locked
		}
	}

	return resp
}

// ============================================================================
// 3. Self-Hosted oEmbed 1.0 Provider, `[embed]` Shortcodes, & Trackbacks/Pingbacks
// ============================================================================

// OEmbedResponse models a canonical WordPress oEmbed 1.0 Rich Provider payload (`/wp-json/oembed/1.0/embed`).
type OEmbedResponse struct {
	Version         string `json:"version" xml:"version"`
	Type            string `json:"type" xml:"type"`
	ProviderName    string `json:"provider_name" xml:"provider_name"`
	ProviderURL     string `json:"provider_url" xml:"provider_url"`
	AuthorName      string `json:"author_name,omitempty" xml:"author_name,omitempty"`
	AuthorURL       string `json:"author_url,omitempty" xml:"author_url,omitempty"`
	Title           string `json:"title" xml:"title"`
	Width           int    `json:"width" xml:"width"`
	Height          int    `json:"height" xml:"height"`
	ThumbnailURL    string `json:"thumbnail_url,omitempty" xml:"thumbnail_url,omitempty"`
	ThumbnailWidth  int    `json:"thumbnail_width,omitempty" xml:"thumbnail_width,omitempty"`
	ThumbnailHeight int    `json:"thumbnail_height,omitempty" xml:"thumbnail_height,omitempty"`
	HTML            string `json:"html" xml:"html"`
}

type oembedXMLEnvelope struct {
	XMLName xml.Name `xml:"oembed"`
	OEmbedResponse
}

func (p *Panel) publicPermalinkForContent(siteURL string, it ContentItem) string {
	base := strings.TrimRight(firstNonEmpty(strings.TrimSpace(siteURL), strings.TrimSpace(p.cfg.SiteURL), "http://127.0.0.1"), "/")
	switch it.Type {
	case "page":
		return base + "/pages/" + url.PathEscape(it.Slug)
	case "post":
		return base + "/posts/" + url.PathEscape(it.Slug)
	default:
		seg := it.Type
		p.mu.RLock()
		if ct, ok := p.contentTypes[it.Type]; ok && ct.RewriteSlug != "" {
			seg = ct.RewriteSlug
		}
		p.mu.RUnlock()
		return base + "/" + url.PathEscape(seg) + "/" + url.PathEscape(it.Slug)
	}
}

func (p *Panel) resolvePublishedPublicItemFromURL(tenantID, siteURL, targetURL string) (ContentItem, bool) {
	u, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil {
		return ContentItem{}, false
	}
	if siteBase, sErr := url.Parse(strings.TrimSpace(siteURL)); sErr == nil && siteBase.Host != "" && u.Host != "" {
		if !strings.EqualFold(u.Host, siteBase.Host) {
			return ContentItem{}, false
		}
	}
	if pid := strings.TrimSpace(u.Query().Get("p")); pid != "" {
		if it, ok := p.lookupVisiblePublishedByID(tenantID, pid, nil); ok && it.Visibility != "password" {
			return it, true
		}
	}
	segs := splitCleanSegments(u.Path)
	if len(segs) >= 2 && segs[len(segs)-1] == "embed" {
		segs = segs[:len(segs)-1]
	}
	if len(segs) == 2 && segs[0] == "embed" {
		if it, ok := p.lookupVisiblePublishedBySlug(tenantID, "post", segs[1], nil); ok && it.Visibility != "password" {
			return it, true
		}
		if it, ok := p.lookupVisiblePublishedBySlug(tenantID, "page", segs[1], nil); ok && it.Visibility != "password" {
			return it, true
		}
	}
	if len(segs) == 2 && segs[0] == "posts" {
		if it, ok := p.lookupVisiblePublishedBySlug(tenantID, "post", segs[1], nil); ok && it.Visibility != "password" {
			return it, true
		}
	}
	if len(segs) == 2 && segs[0] == "pages" {
		if it, ok := p.lookupVisiblePublishedBySlug(tenantID, "page", segs[1], nil); ok && it.Visibility != "password" {
			return it, true
		}
	}
	if len(segs) == 2 {
		for _, ct := range p.ContentTypes() {
			if boolPtrOrTrue(ct.Public) && (segs[0] == ct.Slug || segs[0] == ct.RewriteSlug) {
				if it, ok := p.lookupVisiblePublishedBySlug(tenantID, ct.Slug, segs[1], nil); ok && it.Visibility != "password" {
					return it, true
				}
			}
		}
	}
	return ContentItem{}, false
}

// BuildSelfHostedOEmbed constructs a WordPress oEmbed 1.0 Rich response for any public post/page URL on this site.
func (p *Panel) BuildSelfHostedOEmbed(ctx context.Context, tenantID, siteURL, targetURL string, maxWidth, maxHeight int) (OEmbedResponse, ContentItem, error) {
	item, ok := p.resolvePublishedPublicItemFromURL(tenantID, siteURL, targetURL)
	if !ok {
		return OEmbedResponse{}, ContentItem{}, ErrNotFound
	}
	width := 600
	if maxWidth >= 200 && maxWidth <= 1200 {
		width = maxWidth
	}
	height := 338
	if maxHeight >= 160 && maxHeight <= 1000 {
		height = min(height, maxHeight)
	}
	siteTitle, _ := p.resolveSiteIdentity(tenantID)
	base := strings.TrimRight(firstNonEmpty(strings.TrimSpace(siteURL), strings.TrimSpace(p.cfg.SiteURL), "http://127.0.0.1"), "/")
	permalink := p.publicPermalinkForContent(base, item)
	embedSrc := base + "/embed/" + url.PathEscape(item.Slug)
	authorName := firstNonEmpty(item.AuthorName, p.resolveAuthorDisplayName(tenantID, item.AuthorID))
	authorURL := ""
	if item.AuthorID != "" {
		authorURL = base + "/author/" + url.PathEscape(item.AuthorID)
	}

	embedSnippet := fmt.Sprintf(
		`<blockquote class="wp-embedded-content"><a href="%s">%s</a></blockquote>`+
			`<iframe sandbox="allow-scripts" title="&#8220;%s&#8221; &#8212; %s" src="%s" width="%d" height="%d" frameborder="0" loading="lazy" class="wp-embedded-content"></iframe>`,
		html.EscapeString(permalink),
		html.EscapeString(item.Title),
		html.EscapeString(item.Title),
		html.EscapeString(siteTitle),
		html.EscapeString(embedSrc),
		width,
		height,
	)

	out := OEmbedResponse{
		Version:      "1.0",
		Type:         "rich",
		ProviderName: siteTitle,
		ProviderURL:  base,
		AuthorName:   authorName,
		AuthorURL:    authorURL,
		Title:        item.Title,
		Width:        width,
		Height:       height,
		HTML:         embedSnippet,
	}
	if item.FeaturedMediaID != "" && p.media != nil {
		if m, _, err := p.media.Get(ctx, tenantID, item.FeaturedMediaID); err == nil && m.URL != "" {
			tURL := m.URL
			if strings.HasPrefix(tURL, "/") {
				tURL = base + tURL
			}
			out.ThumbnailURL = tURL
			out.ThumbnailWidth = max(1, m.Width)
			out.ThumbnailHeight = max(1, m.Height)
		}
	}
	return out, item, nil
}

func (p *Panel) serveOEmbedEndpointHTTP(w http.ResponseWriter, r *http.Request, tid, siteURL string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeWPRESTError(w, http.StatusMethodNotAllowed, "oembed_method_not_allowed", "Only GET/HEAD supported.")
		return
	}
	targetURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if targetURL == "" {
		writeWPRESTError(w, http.StatusBadRequest, "rest_missing_callback_param", "Missing parameter(s): url")
		return
	}
	maxW, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("maxwidth")))
	maxH, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("maxheight")))
	resp, _, err := p.BuildSelfHostedOEmbed(r.Context(), tid, siteURL, targetURL, maxW, maxH)
	if err != nil {
		writeWPRESTError(w, http.StatusNotFound, "oembed_invalid_url", "No embeddable post or page matches url.")
		return
	}
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "xml" {
		rawXML, xErr := xml.MarshalIndent(oembedXMLEnvelope{OEmbedResponse: resp}, "", "  ")
		if xErr != nil {
			writeWPRESTError(w, http.StatusInternalServerError, "oembed_xml_error", xErr.Error())
			return
		}
		w.Header().Set("Content-Type", "text/xml; charset=UTF-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(xml.Header))
		_, _ = w.Write(rawXML)
		return
	}
	writeWPRESTJSON(w, http.StatusOK, resp)
}

// BuildSingleOEmbedDiscoveryLinksHTML returns the `<link rel="alternate" type="application/json+oembed">`
// and `text/xml+oembed` head tags for a public post or page.
func BuildSingleOEmbedDiscoveryLinksHTML(siteURL, permalink string) string {
	base := strings.TrimRight(firstNonEmpty(strings.TrimSpace(siteURL), "http://127.0.0.1"), "/")
	encURL := url.QueryEscape(permalink)
	jsonHref := fmt.Sprintf("%s/wp-json/oembed/1.0/embed?url=%s", base, encURL)
	xmlHref := fmt.Sprintf("%s/wp-json/oembed/1.0/embed?url=%s&format=xml", base, encURL)
	return fmt.Sprintf(
		`<link rel="alternate" type="application/json+oembed" href="%s">`+
			`<link rel="alternate" type="text/xml+oembed" href="%s">`,
		html.EscapeString(jsonHref),
		html.EscapeString(xmlHref),
	)
}

var embedShortcodeRe = regexp.MustCompile(`(?is)\[embed([^\]]*)\](.*?)\[/embed\]`)

func detectKnownEmbedProvider(u *url.URL) string {
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	switch {
	case host == "youtube.com" || host == "youtu.be":
		return "YouTube"
	case host == "vimeo.com" || host == "player.vimeo.com":
		return "Vimeo"
	case host == "github.com" || host == "gist.github.com":
		return "GitHub"
	case host == "codepen.io":
		return "CodePen"
	case strings.Contains(host, "mastodon") || host == "hachyderm.io" || host == "fosstodon.org":
		return "Mastodon"
	case host == "soundcloud.com":
		return "SoundCloud"
	default:
		return u.Hostname()
	}
}

// ExpandEmbedShortcodesHTML expands `[embed width="..." height="..."]https://...[/embed]` shortcodes
// into strict-CSP native media elements or rich self-hosted/external `.wp-embed-card` figures.
func (p *Panel) ExpandEmbedShortcodesHTML(ctx context.Context, tenantID, siteURL, rawHTML string) string {
	if !strings.Contains(strings.ToLower(rawHTML), "[embed") {
		return rawHTML
	}
	normalized := normalizeEscapedShortcodeBrackets(rawHTML)
	expanded := embedShortcodeRe.ReplaceAllStringFunc(normalized, func(full string) string {
		sub := embedShortcodeRe.FindStringSubmatch(full)
		if len(sub) < 3 {
			return full
		}
		attrs := parseShortcodeAttrs(sub[1])
		rawURL := strings.TrimSpace(html.UnescapeString(wxrStripTagsRe.ReplaceAllString(sub[2], "")))
		if rawURL == "" || !IsSafeHrefOrSrc(rawURL) {
			return ""
		}
		parsedURL, err := url.Parse(rawURL)
		if err != nil {
			return ""
		}
		ext := strings.ToLower(path.Ext(parsedURL.Path))
		switch ext {
		case ".mp4", ".webm", ".ogv":
			attrs["src"] = rawURL
			return renderVideoShortcodeHTML(attrs)
		case ".mp3", ".ogg", ".wav", ".m4a":
			attrs["src"] = rawURL
			return renderAudioShortcodeHTML(attrs)
		}

		// Local / same-site post or page -> rich in-memory oEmbed card!
		if localItem, ok := p.resolvePublishedPublicItemFromURL(tenantID, siteURL, rawURL); ok {
			siteTitle, _ := p.resolveSiteIdentity(tenantID)
			permalink := p.publicPermalinkForContent(siteURL, localItem)
			excerpt := localItem.Excerpt
			if excerpt == "" && len(localItem.Blocks) > 0 {
				excerpt = truncateRunes(localItem.Blocks[0].Text, 180)
			}
			authorName := firstNonEmpty(localItem.AuthorName, p.resolveAuthorDisplayName(tenantID, localItem.AuthorID))
			var card strings.Builder
			card.WriteString(`<figure class="wp-block-embed is-type-wp-embed wp-embed-card"><div class="wp-block-embed__wrapper"><blockquote class="wp-embedded-content">`)
			fmt.Fprintf(&card, `<p class="wp-embed-heading"><a href="%s">%s</a></p>`, html.EscapeString(permalink), html.EscapeString(localItem.Title))
			if excerpt != "" {
				fmt.Fprintf(&card, `<p class="wp-embed-excerpt">%s</p>`, html.EscapeString(excerpt))
			}
			fmt.Fprintf(&card, `<footer class="wp-embed-meta"><span class="wp-embed-site">%s</span> &middot; <span>%s</span></footer>`,
				html.EscapeString(siteTitle), html.EscapeString(authorName))
			card.WriteString(`</blockquote></div></figure>`)
			return card.String()
		}

		// Privacy-preserving external oEmbed citation card (zero third-party script trackers, strict-CSP safe)
		provider := detectKnownEmbedProvider(parsedURL)
		label := firstNonEmpty(attrs["title"], rawURL)
		return fmt.Sprintf(
			`<figure class="wp-block-embed is-type-rich wp-embed-card"><div class="wp-block-embed__wrapper"><div class="wp-embed-external"><span class="wp-embed-provider-badge">%s</span><p class="wp-embed-heading"><a href="%s" target="_blank" rel="noopener noreferrer">%s</a></p></div></div></figure>`,
			html.EscapeString(provider),
			html.EscapeString(rawURL),
			html.EscapeString(label),
		)
	})
	return shortcodeUnautopRe.ReplaceAllString(expanded, "$1")
}

// ItemPingStatus returns `"open"` or `"closed"` for Pingbacks/Trackbacks on a ContentItem.
func ItemPingStatus(item ContentItem, defaultStatus string) string {
	if item.Fields != nil {
		if raw, ok := item.Fields["ping_status"]; ok && raw != nil {
			s := strings.ToLower(strings.TrimSpace(fmt.Sprint(raw)))
			if s == "open" || s == "closed" {
				return s
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(defaultStatus), "closed") {
		return "closed"
	}
	return "open"
}

var (
	errPingClosed    = errors.New("admin: pingbacks and trackbacks are closed for this entry")
	errPingDuplicate = errors.New("admin: pingback or trackback from this source URL is already registered")
)

// ReceiveTrackbackOrPingback validates and records an incoming WordPress Trackback or XML-RPC Pingback
// as a moderated Comment entry (`[Pingback]` / `[Trackback]`) when `ping_status == "open"`.
func (p *Panel) ReceiveTrackbackOrPingback(ctx context.Context, tenantID, postSlugOrURL, kind, sourceURL, sourceTitle, excerpt, clientIP string) (Comment, error) {
	ipKey := firstNonEmpty(strings.TrimSpace(clientIP), "local")
	if host, _, err := net.SplitHostPort(ipKey); err == nil && host != "" {
		ipKey = host
	}
	if !p.formLimiter.allow("ping:"+ipKey, 15, time.Now().UTC()) {
		return Comment{}, ErrOverloaded
	}
	parsedSrc, err := ValidateOutboundMentionSourceURL(sourceURL)
	if err != nil {
		return Comment{}, err
	}
	cleanSrc := parsedSrc.String()

	var target ContentItem
	var found bool
	if strings.HasPrefix(postSlugOrURL, "http://") || strings.HasPrefix(postSlugOrURL, "https://") || strings.HasPrefix(postSlugOrURL, "/") {
		target, found = p.resolvePublishedPublicItemFromURL(tenantID, p.cfg.SiteURL, postSlugOrURL)
	}
	if !found {
		target, found = p.lookupVisiblePublishedBySlug(tenantID, "post", postSlugOrURL, nil)
	}
	if !found || target.Status != StatusPublished || target.Visibility != "public" {
		return Comment{}, ErrNotFound
	}

	disc := p.GetDiscussionSettings(tenantID)
	if ItemPingStatus(target, disc.DefaultPingStatus) != "open" {
		return Comment{}, errPingClosed
	}

	// Reject duplicate link notifications from the same source URL on the same target post
	p.cms.mu.RLock()
	for _, cm := range p.cms.Comments {
		if cm.ContentID == target.ID && strings.EqualFold(strings.TrimSpace(cm.AuthorURL), cleanSrc) {
			p.cms.mu.RUnlock()
			return Comment{}, errPingDuplicate
		}
	}
	p.cms.mu.RUnlock()

	prefixTag := "[Pingback]"
	if strings.EqualFold(kind, "trackback") {
		prefixTag = "[Trackback]"
	}
	authorLabel := truncateRunes(firstNonEmpty(strings.TrimSpace(sourceTitle), parsedSrc.Host), 100)
	summary := strings.TrimSpace(excerpt)
	if summary == "" {
		summary = fmt.Sprintf("Link notification from %s", cleanSrc)
	}
	bodyText := fmt.Sprintf("%s %s", prefixTag, truncateRunes(summary, 500))

	status := "pending"
	if !disc.CommentModeration && !disc.CommentPreviouslyApproved {
		status = "approved"
	}
	haystackLow := strings.ToLower(authorLabel + "\n" + cleanSrc + "\n" + bodyText + "\n" + ipKey)
	if disc.DisallowedKeys != "" && matchesAnyKeyword(haystackLow, splitModerationKeywords(disc.DisallowedKeys)) {
		status = "spam"
	} else if disc.ModerationKeys != "" && matchesAnyKeyword(haystackLow, splitModerationKeywords(disc.ModerationKeys)) {
		status = "pending"
	}

	now := time.Now().UTC()
	cm := Comment{
		ID:          newRandomID("cmt"),
		ContentID:   target.ID,
		ContentType: target.Type,
		TenantID:    tenantID,
		AuthorName:  authorLabel,
		AuthorURL:   cleanSrc,
		Body:        bodyText,
		Status:      status,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	p.cms.mu.Lock()
	if p.cms.Comments == nil {
		p.cms.Comments = make(map[string]Comment)
	}
	p.cms.Comments[cm.ID] = cm
	if err := p.cms.persistLocked(); err != nil {
		delete(p.cms.Comments, cm.ID)
		p.cms.mu.Unlock()
		return Comment{}, err
	}
	p.cms.mu.Unlock()
	return cm, nil
}

// ServePostTrackbackHTTP handles `POST /posts/{slug}/trackback` returning standard Trackback XML.
func (p *Panel) ServePostTrackbackHTTP(w http.ResponseWriter, r *http.Request, tenantID, postSlug string) {
	writeTB := func(errCode int, msg string) {
		w.Header().Set("Content-Type", "text/xml; charset=UTF-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if errCode == 0 {
			_, _ = w.Write([]byte("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<response>\n  <error>0</error>\n</response>\n"))
			return
		}
		_, _ = fmt.Fprintf(w, "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<response>\n  <error>1</error>\n  <message>%s</message>\n</response>\n", html.EscapeString(msg))
	}
	if r.Method != http.MethodPost {
		writeTB(1, "Trackback requires HTTP POST.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	_ = r.ParseForm()
	srcURL := strings.TrimSpace(r.FormValue("url"))
	blogName := strings.TrimSpace(r.FormValue("blog_name"))
	title := strings.TrimSpace(r.FormValue("title"))
	authorTitle := title
	if blogName != "" && title != "" {
		authorTitle = blogName + " — " + title
	} else if blogName != "" {
		authorTitle = blogName
	}
	_, err := p.ReceiveTrackbackOrPingback(r.Context(), tenantID, postSlug, "trackback", srcURL, authorTitle, r.FormValue("excerpt"), r.RemoteAddr)
	if err != nil {
		writeTB(1, err.Error())
		return
	}
	writeTB(0, "")
}

type xmlrpcMethodCall struct {
	XMLName    xml.Name      `xml:"methodCall"`
	MethodName string        `xml:"methodName"`
	Params     []xmlrpcParam `xml:"params>param"`
}

type xmlrpcParam struct {
	Value xmlrpcValue `xml:"value"`
}

type xmlrpcValue struct {
	StringVal string `xml:"string"`
	CharData  string `xml:",chardata"`
}

func (pr xmlrpcParam) text() string {
	if s := strings.TrimSpace(pr.Value.StringVal); s != "" {
		return s
	}
	return strings.TrimSpace(pr.Value.CharData)
}

// ServeXMLRPCPingbackHTTP handles bounded, hardened `POST /xmlrpc.php` requests:
// - Permanently blocks `system.multicall` brute-force amplification (`faultCode 403`).
// - Enforces `MentionAndXMLRPCPolicy` (`DisableXMLRPCAll`, `AllowPingbacks`, and disabled-by-default `EnableXMLRPCPublishing`).
// - Enforces SSRF loopback/private/IMDS IP blocking on `pingback.ping`.
func (p *Panel) ServeXMLRPCPingbackHTTP(w http.ResponseWriter, r *http.Request, siteURL, tenantID string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "XML-RPC server accepts POST requests only.", http.StatusMethodNotAllowed)
		return
	}
	pol := p.GetMentionAndXMLRPCPolicy(tenantID)
	if pol.DisableXMLRPCAll {
		writeXMLRPCFaultResponse(w, 405, "XML-RPC services are disabled on this site.")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 128*1024)
	defer r.Body.Close()
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeXMLRPCFaultResponse(w, -32700, "parse error. not well formed")
		return
	}
	methodName, params, err := decodeV36XMLRPCMethodCall(rawBody)
	if err != nil {
		writeXMLRPCFaultResponse(w, -32700, "parse error. not well formed")
		return
	}

	switch methodName {
	case "system.multicall":
		writeXMLRPCFaultResponse(w, 403, "system.multicall is disabled on this site to prevent brute-force amplification.")
		return

	case "system.listMethods":
		methods := []string{"system.listMethods"}
		if pol.AllowPingbacks {
			methods = append(methods, "pingback.ping")
		}
		if pol.EnableXMLRPCPublishing {
			methods = append(methods,
				"wp.getUsersBlogs", "wp.getProfile", "wp.getPost", "wp.getPosts",
				"wp.newPost", "wp.editPost", "wp.deletePost", "wp.getTerms",
				"wp.newTerm", "wp.getTaxonomies", "wp.getOptions",
			)
		}
		writeXMLRPCSuccessResponse(w, methods)
		return

	case "pingback.ping":
		if !pol.AllowPingbacks {
			writeXMLRPCFaultResponse(w, 33, "The specified target URI cannot be used as a target (pingbacks are disabled).")
			return
		}
		if len(params) < 2 {
			writeXMLRPCFaultResponse(w, -32602, "server error. invalid method parameters")
			return
		}
		sourceURI := params[0].asString()
		targetURI := params[1].asString()
		if _, sErr := ValidateOutboundMentionSourceURL(sourceURI); sErr != nil {
			writeXMLRPCFaultResponse(w, 16, sErr.Error())
			return
		}
		targetItem, ok := p.resolvePublishedPublicItemFromURL(tenantID, siteURL, targetURI)
		if !ok {
			writeXMLRPCFaultResponse(w, 32, "The specified target URI does not exist.")
			return
		}
		_, err := p.ReceiveTrackbackOrPingback(r.Context(), tenantID, targetItem.Slug, "pingback", sourceURI, "", "", r.RemoteAddr)
		if err != nil {
			switch {
			case errors.Is(err, ErrMentionSSRFBlocked):
				writeXMLRPCFaultResponse(w, 16, err.Error())
			case errors.Is(err, errPingClosed):
				writeXMLRPCFaultResponse(w, 33, "The specified target URI cannot be used as a target (pingbacks are closed).")
			case errors.Is(err, errPingDuplicate):
				writeXMLRPCFaultResponse(w, 48, "The pingback has already been registered.")
			default:
				writeXMLRPCFaultResponse(w, 0, err.Error())
			}
			return
		}
		writeXMLRPCSuccessResponse(w, "Pingback registered.")
		return

	default:
		if strings.HasPrefix(methodName, "wp.") {
			p.serveV36AuthenticatedXMLRPCMethod(w, r, siteURL, tenantID, methodName, params)
			return
		}
		writeXMLRPCFaultResponse(w, -32601, "server error. requested method not found")
	}
}
