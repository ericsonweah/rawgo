package admin

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrMentionSSRFBlocked is returned when a Pingback, Trackback, or Webmention source URL targets a loopback, private, link-local, or cloud-metadata address.
	ErrMentionSSRFBlocked = errors.New("admin: mention source URL blocked by SSRF private/loopback network guard")
)

// ============================================================================
// V36 Suite 1: WordPress REST Users & Taxonomies Full CRUD + Capabilities
// (`/wp/v2/users`, `/wp/v2/users/{id}`, `/wp/v2/taxonomies/{taxonomy}`)
// ============================================================================

// BuildUserCapabilitiesMaps computes WordPress `capabilities` (`allcaps`) and `extra_capabilities` maps for a UserAccount.
func (p *Panel) BuildUserCapabilitiesMaps(tenantID string, u UserAccount) (map[string]bool, map[string]bool) {
	caps := make(map[string]bool)
	extra := make(map[string]bool)
	rm := p.effectiveRoleMap(tenantID)

	for _, rawRole := range u.Roles {
		rk := Slugify(rawRole)
		if rk == "" {
			continue
		}
		extra[rk] = true
		caps[rk] = true
		if rk == "administrator" || rk == "super-admin" || rk == "super_admin" {
			for _, known := range AllKnownCapabilities() {
				caps[known.Value] = true
			}
			continue
		}
		if spec, ok := rm[rk]; ok {
			for _, granted := range spec.Capabilities {
				if granted == "*" {
					for _, known := range AllKnownCapabilities() {
						caps[known.Value] = true
					}
				} else if granted != "" {
					caps[granted] = true
				}
			}
		}
	}
	if len(caps) == 0 {
		caps["read"] = true
	}
	return caps, extra
}

func (p *Panel) formatWPRESTUserObject(tid, siteURL, restBaseURL string, u UserAccount, editCtx bool) map[string]any {
	slug := firstNonEmpty(Slugify(u.Username), Slugify(u.ID))
	baseSite := strings.TrimRight(siteURL, "/")
	baseREST := strings.TrimRight(restBaseURL, "/")

	out := map[string]any{
		"id":          u.ID,
		"name":        firstNonEmpty(u.DisplayName, u.Username),
		"url":         u.Website,
		"description": u.Bio,
		"slug":        slug,
		"link":        baseSite + "/author/" + url.PathEscape(slug),
		"meta":        nonNilMap(u.Meta),
	}
	if editCtx {
		caps, extraCaps := p.BuildUserCapabilitiesMaps(tid, u)
		regDate := u.CreatedAt.UTC()
		if regDate.IsZero() {
			regDate = time.Now().UTC()
		}
		roles := slices.Clone(u.Roles)
		if roles == nil {
			roles = []string{}
		}
		out["username"] = u.Username
		out["first_name"] = u.FirstName
		out["last_name"] = u.LastName
		out["email"] = u.Email
		out["locale"] = u.Locale
		out["nickname"] = firstNonEmpty(u.Nickname, u.Username)
		out["registered_date"] = regDate.Format(time.RFC3339)
		out["roles"] = roles
		out["capabilities"] = caps
		out["extra_capabilities"] = extraCaps
	}
	if baseREST != "" {
		out["_links"] = map[string]any{
			"self":       []map[string]any{{"href": baseREST + "/wp/v2/users/" + url.PathEscape(u.ID)}},
			"collection": []map[string]any{{"href": baseREST + "/wp/v2/users"}},
		}
	}
	return out
}

func nonNilMap(rec Record) map[string]any {
	if len(rec) == 0 {
		return map[string]any{}
	}
	return cloneRecord(rec)
}

func parseRESTRolesParam(raw any) []string {
	var out []string
	switch v := raw.(type) {
	case string:
		for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
			if s := Slugify(p); s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	case []any:
		for _, elem := range v {
			if s := Slugify(fmt.Sprint(elem)); s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	case []string:
		for _, elem := range v {
			if s := Slugify(elem); s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

func parseRESTUserInputFromBody(existing *UserAccount, body map[string]any) UserInput {
	var in UserInput
	if existing != nil {
		in = UserInput{
			ID:          existing.ID,
			Username:    existing.Username,
			Email:       existing.Email,
			FirstName:   existing.FirstName,
			LastName:    existing.LastName,
			Nickname:    existing.Nickname,
			DisplayName: existing.DisplayName,
			Bio:         existing.Bio,
			Website:     existing.Website,
			Locale:      existing.Locale,
			Roles:       slices.Clone(existing.Roles),
			Status:      existing.Status,
		}
	}
	if v, ok := body["username"].(string); ok && strings.TrimSpace(v) != "" {
		in.Username = v
	}
	if v, ok := body["email"].(string); ok && strings.TrimSpace(v) != "" {
		in.Email = v
	}
	if v, ok := body["name"].(string); ok && strings.TrimSpace(v) != "" {
		in.DisplayName = v
	}
	if v, ok := body["first_name"].(string); ok {
		in.FirstName = v
	}
	if v, ok := body["last_name"].(string); ok {
		in.LastName = v
	}
	if v, ok := body["nickname"].(string); ok {
		in.Nickname = v
	}
	if v, ok := body["url"].(string); ok {
		in.Website = v
	}
	if v, ok := body["description"].(string); ok {
		in.Bio = v
	}
	if v, ok := body["locale"].(string); ok {
		in.Locale = v
	}
	if v, ok := body["password"].(string); ok && strings.TrimSpace(v) != "" {
		in.Password = v
	}
	if rawRoles, hasRoles := body["roles"]; hasRoles {
		in.Roles = parseRESTRolesParam(rawRoles)
	}
	if metaMap, ok := body["meta"].(map[string]any); ok {
		in.Meta = metaMap
	}
	return in
}

func (p *Panel) serveV36WPRESTUsersRoute(w http.ResponseWriter, r *http.Request, pr *Principal, tid, siteURL, restBaseURL, reqContext string, segs []string, page, perPage int) {
	ctx := r.Context()
	canListUsers := pr != nil && p.PrincipalHasCapability(pr, "list_users")
	canEditUsers := pr != nil && p.PrincipalHasCapability(pr, "edit_users")
	canCreateUsers := pr != nil && p.PrincipalHasCapability(pr, "create_users")
	canDeleteUsers := pr != nil && p.PrincipalHasCapability(pr, "delete_users")

	// 1. `/wp/v2/users/me`
	if len(segs) == 2 && segs[1] == "me" {
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "You are not currently logged in.")
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			acct := p.EnsurePrincipalUserAccount(pr)
			writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTUserObject(tid, siteURL, restBaseURL, acct, true))
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			cur := p.EnsurePrincipalUserAccount(pr)
			pIn := ProfileInput{
				FirstName:   firstNonEmpty(strOrEmpty(body["first_name"]), cur.FirstName),
				LastName:    firstNonEmpty(strOrEmpty(body["last_name"]), cur.LastName),
				Nickname:    firstNonEmpty(strOrEmpty(body["nickname"]), cur.Nickname),
				DisplayName: firstNonEmpty(strOrEmpty(body["name"]), cur.DisplayName),
				Email:       firstNonEmpty(strOrEmpty(body["email"]), cur.Email),
				Bio:         cur.Bio,
				Website:     cur.Website,
				Locale:      firstNonEmpty(strOrEmpty(body["locale"]), cur.Locale),
				NewPassword: strOrEmpty(body["password"]),
			}
			if d, ok := body["description"].(string); ok {
				pIn.Bio = d
			}
			if u, ok := body["url"].(string); ok {
				pIn.Website = u
			}
			updated, uErr := p.UpdateOwnProfile(ctx, pr, pIn)
			if uErr != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_edit", uErr.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTUserObject(tid, siteURL, restBaseURL, updated, true))
			return
		}
		if r.Method == http.MethodDelete {
			writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", "Sorry, you are not allowed to delete yourself via /users/me.")
			return
		}
	}

	// 2. `GET /wp/v2/users` & `POST /wp/v2/users`
	if len(segs) == 1 {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if reqContext == "edit" && !canListUsers && !canEditUsers {
				if pr == nil {
					writeWPRESTError(w, http.StatusUnauthorized, "rest_forbidden_context", "Sorry, you are not allowed to list users in edit context.")
				} else {
					writeWPRESTError(w, http.StatusForbidden, "rest_forbidden_context", "Sorry, you are not allowed to list users in edit context.")
				}
				return
			}
			roleFilterSet := parseRESTRolesParam(r.URL.Query().Get("roles"))
			if len(roleFilterSet) > 0 && !canListUsers && !canEditUsers {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_list_users", "Sorry, you are not allowed to filter users by role.")
				return
			}
			whoParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("who")))
			searchLow := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
			slugFlt := Slugify(r.URL.Query().Get("slug"))

			pubPostAuthors := make(map[string]bool)
			for _, pt := range p.listVisiblePublishedContent(tid, "post", nil) {
				if pt.AuthorID != "" {
					pubPostAuthors[pt.AuthorID] = true
				}
			}

			p.cms.mu.RLock()
			rawUsers := make([]UserAccount, 0, len(p.cms.Users))
			for _, u := range p.cms.Users {
				if tid != "" && u.TenantID != "" && u.TenantID != tid {
					continue
				}
				rawUsers = append(rawUsers, u.PublicView())
			}
			p.cms.mu.RUnlock()

			var usersOut []map[string]any
			for _, u := range rawUsers {
				if !canListUsers && !canEditUsers && !pubPostAuthors[u.ID] {
					continue
				}
				if slugFlt != "" && Slugify(u.Username) != slugFlt {
					continue
				}
				if searchLow != "" &&
					!strings.Contains(strings.ToLower(u.Username), searchLow) &&
					!strings.Contains(strings.ToLower(u.DisplayName), searchLow) &&
					!strings.Contains(strings.ToLower(u.Email), searchLow) {
					continue
				}
				if len(roleFilterSet) > 0 {
					matchedRole := false
					for _, wr := range roleFilterSet {
						if slices.ContainsFunc(u.Roles, func(ur string) bool { return Slugify(ur) == wr }) {
							matchedRole = true
							break
						}
					}
					if !matchedRole {
						continue
					}
				}
				if whoParam == "authors" {
					caps, _ := p.BuildUserCapabilitiesMaps(tid, u)
					if !caps["edit_posts"] {
						continue
					}
				}
				usersOut = append(usersOut, p.formatWPRESTUserObject(tid, siteURL, restBaseURL, u, reqContext == "edit" && (canListUsers || canEditUsers)))
			}
			sort.Slice(usersOut, func(i, j int) bool { return fmt.Sprint(usersOut[i]["slug"]) < fmt.Sprint(usersOut[j]["slug"]) })
			if usersOut == nil {
				usersOut = []map[string]any{}
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, usersOut, page, perPage))
			return
		}

		if r.Method == http.MethodPost {
			if !canCreateUsers {
				if pr == nil {
					writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to create new users.")
				} else {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create_user", "Sorry, you are not allowed to create new users.")
				}
				return
			}
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			in := parseRESTUserInputFromBody(nil, body)
			created, cErr := p.CreateUser(ctx, pr, in)
			if cErr != nil {
				if errors.Is(cErr, ErrForbidden) {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_create_user", cErr.Error())
				} else {
					writeWPRESTError(w, http.StatusBadRequest, "rest_user_invalid_argument", cErr.Error())
				}
				return
			}
			w.Header().Set("Location", strings.TrimRight(restBaseURL, "/")+"/wp/v2/users/"+url.PathEscape(created.ID))
			writeWPRESTJSON(w, http.StatusCreated, p.formatWPRESTUserObject(tid, siteURL, restBaseURL, created, true))
			return
		}
	}

	// 3. `/wp/v2/users/{id}` (`GET`, `POST`/`PUT`/`PATCH`, `DELETE`)
	if len(segs) == 2 {
		targetKey := segs[1]
		var targetUser *UserAccount
		p.cms.mu.RLock()
		if u, ok := p.cms.Users[targetKey]; ok && (tid == "" || u.TenantID == "" || u.TenantID == tid) {
			cp := u.PublicView()
			targetUser = &cp
		} else {
			for _, u := range p.cms.Users {
				if (tid == "" || u.TenantID == "" || u.TenantID == tid) && Slugify(u.Username) == Slugify(targetKey) {
					cp := u.PublicView()
					targetUser = &cp
					break
				}
			}
		}
		p.cms.mu.RUnlock()

		if targetUser == nil {
			writeWPRESTError(w, http.StatusNotFound, "rest_user_invalid_id", "Invalid user ID.")
			return
		}

		isSelf := pr != nil && pr.ID == targetUser.ID
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if reqContext == "edit" && !canListUsers && !canEditUsers && !isSelf {
				writeWPRESTError(w, http.StatusForbidden, "rest_forbidden_context", "Sorry, you are not allowed to view this user in edit context.")
				return
			}
			if !canListUsers && !canEditUsers && !isSelf {
				hasPubPost := false
				for _, pt := range p.listVisiblePublishedContent(tid, "post", nil) {
					if pt.AuthorID == targetUser.ID {
						hasPubPost = true
						break
					}
				}
				if !hasPubPost {
					writeWPRESTError(w, http.StatusNotFound, "rest_user_invalid_id", "Invalid user ID.")
					return
				}
			}
			writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTUserObject(tid, siteURL, restBaseURL, *targetUser, reqContext == "edit"))
			return
		}

		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			if !canEditUsers && !isSelf {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit", "Sorry, you are not allowed to edit this user.")
				return
			}
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			in := parseRESTUserInputFromBody(targetUser, body)
			updated, uErr := p.UpdateUser(ctx, pr, targetUser.ID, in)
			if uErr != nil {
				if errors.Is(uErr, ErrForbidden) {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit_roles", uErr.Error())
				} else {
					writeWPRESTError(w, http.StatusBadRequest, "rest_user_invalid_argument", uErr.Error())
				}
				return
			}
			writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTUserObject(tid, siteURL, restBaseURL, updated, true))
			return
		}

		if r.Method == http.MethodDelete {
			if !canDeleteUsers {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", "Sorry, you are not allowed to delete users.")
				return
			}
			q := r.URL.Query()
			forceVal := strings.ToLower(strings.TrimSpace(q.Get("force")))
			var bodyMap map[string]any
			if r.ContentLength != 0 {
				bodyMap, _ = decodeRESTJSONBody(w, r)
			}
			if forceVal == "" && bodyMap != nil && bodyMap["force"] != nil {
				forceVal = strings.ToLower(strings.TrimSpace(fmt.Sprint(bodyMap["force"])))
			}
			if forceVal != "true" && forceVal != "1" {
				writeWPRESTError(w, http.StatusBadRequest, "rest_trash_not_supported", "Users do not support trashing. Set 'force=true' to delete.")
				return
			}

			_, hasReassignQuery := q["reassign"]
			reassignRaw := strings.TrimSpace(q.Get("reassign"))
			if !hasReassignQuery && bodyMap != nil {
				if rv, ok := bodyMap["reassign"]; ok {
					hasReassignQuery = true
					reassignRaw = strings.TrimSpace(fmt.Sprint(rv))
				}
			}
			if !hasReassignQuery {
				writeWPRESTError(w, http.StatusBadRequest, "rest_missing_callback_param", "Missing parameter(s): reassign")
				return
			}

			reassignTargetID := ""
			if reassignRaw != "" && reassignRaw != "0" && !strings.EqualFold(reassignRaw, "false") && !strings.EqualFold(reassignRaw, "null") {
				p.cms.mu.RLock()
				if u, ok := p.cms.Users[reassignRaw]; ok && (tid == "" || u.TenantID == "" || u.TenantID == tid) {
					reassignTargetID = u.ID
				} else {
					for _, u := range p.cms.Users {
						if (tid == "" || u.TenantID == "" || u.TenantID == tid) && Slugify(u.Username) == Slugify(reassignRaw) {
							reassignTargetID = u.ID
							break
						}
					}
				}
				p.cms.mu.RUnlock()
				if reassignTargetID == "" || reassignTargetID == targetUser.ID {
					writeWPRESTError(w, http.StatusBadRequest, "rest_user_invalid_reassign", "Invalid user ID for reassignment.")
					return
				}
			}

			prev := p.formatWPRESTUserObject(tid, siteURL, restBaseURL, *targetUser, true)
			if _, dErr := p.DeleteUser(ctx, pr, targetUser.ID, reassignTargetID, true); dErr != nil {
				if errors.Is(dErr, ErrConflict) {
					writeWPRESTError(w, http.StatusBadRequest, "rest_user_invalid_id", dErr.Error())
				} else {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", dErr.Error())
				}
				return
			}
			writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
			return
		}
	}

	writeWPRESTError(w, http.StatusNotFound, "rest_no_route", "No route was found matching the URL and request method.")
}

func (p *Panel) formatWPRESTTaxonomySpec(restBaseURL string, tx TaxonomySpec, editCtx bool) map[string]any {
	restBase := firstNonEmpty(tx.RewriteSlug, tx.Slug)
	if tx.Slug == "category" {
		restBase = "categories"
	} else if tx.Slug == "tag" {
		restBase = "tags"
	}
	types := nonNilStrings(tx.ObjectTypes)
	entry := map[string]any{
		"name":           tx.Title,
		"slug":           tx.Slug,
		"description":    tx.Description,
		"hierarchical":   tx.Hierarchical,
		"rest_base":      restBase,
		"rest_namespace": "wp/v2",
		"types":          types,
	}
	if editCtx {
		entry["capabilities"] = map[string]string{
			"manage_terms": "manage_categories",
			"edit_terms":   "manage_categories",
			"delete_terms": "manage_categories",
			"assign_terms": "edit_posts",
		}
		entry["visibility"] = map[string]bool{
			"public":             boolPtrOrTrue(tx.Public),
			"publicly_queryable": boolPtrOrTrue(tx.Public),
			"show_admin_column":  tx.ShowAdminColumn,
			"show_in_nav_menus":  boolPtrOrTrue(tx.Public),
			"show_in_quick_edit": boolPtrOrTrue(tx.ShowInQuickEdit),
			"show_ui":            true,
		}
		entry["show_cloud"] = !tx.Hierarchical
	}
	if base := strings.TrimRight(restBaseURL, "/"); base != "" {
		entry["_links"] = map[string]any{
			"collection": []map[string]any{{"href": base + "/wp/v2/taxonomies"}},
			"wp:items":   []map[string]any{{"href": base + "/wp/v2/" + restBase}},
		}
	}
	return entry
}

// ============================================================================
// V36 Suite 2: WordPress XML-RPC Disabled-by-Default Publishing Gate,
// `system.multicall` Amplification Shield & SSRF-Safe W3C Webmention Endpoint
// ============================================================================

// MentionAndXMLRPCPolicy controls `/xmlrpc.php` legacy access, `system.multicall` blocking,
// Pingbacks, and W3C Webmention (`/wp-json/webmention/1.0/endpoint`) discovery & verification.
type MentionAndXMLRPCPolicy struct {
	TenantID                string    `json:"tenant_id,omitempty"`
	DisableXMLRPCAll        bool      `json:"disable_xmlrpc_all"`         // Blocks ALL `/xmlrpc.php` requests when true
	EnableXMLRPCPublishing  bool      `json:"enable_xmlrpc_publishing"`   // Default FALSE: authenticated `wp.*` methods disabled by default!
	AllowPingbacks          bool      `json:"allow_pingbacks"`            // Default TRUE (subject to Discussion `default_ping_status`)
	EnableWebmentions       bool      `json:"enable_webmentions"`         // Default TRUE: `/wp-json/webmention/1.0/endpoint` + `Link: rel="webmention"`
	RequireSourceLinkVerify bool      `json:"require_source_link_verify"` // Verify source HTML contains backlink to target URL
	UpdatedAt               time.Time `json:"updated_at"`
}

// WebmentionSourceVerifier verifies that `sourceURL` links to `targetURL`, returning optional page title & excerpt.
type WebmentionSourceVerifier func(ctx context.Context, sourceURL, targetURL string) (title string, excerpt string, verified bool, err error)

func v36MentionPolicyMetaKey(tenantID string) string {
	return "v36_mention_xmlrpc_policy:" + strings.TrimSpace(tenantID)
}

// GetMentionAndXMLRPCPolicy returns the tenant's resolved XML-RPC & Webmention security policy.
func (p *Panel) GetMentionAndXMLRPCPolicy(tenantID string) MentionAndXMLRPCPolicy {
	out := MentionAndXMLRPCPolicy{
		TenantID:                strings.TrimSpace(tenantID),
		DisableXMLRPCAll:        false,
		EnableXMLRPCPublishing:  false, // Disabled-by-default security posture!
		AllowPingbacks:          true,
		EnableWebmentions:       true,
		RequireSourceLinkVerify: false,
	}
	if p == nil || p.cms == nil {
		return out
	}
	key := v36MentionPolicyMetaKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.ObjectMeta[key]
	var raw string
	if rec != nil {
		raw, _ = rec["policy_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

// SaveMentionAndXMLRPCPolicy persists the tenant's XML-RPC & Webmention security policy.
func (p *Panel) SaveMentionAndXMLRPCPolicy(ctx context.Context, pr *Principal, in MentionAndXMLRPCPolicy) (MentionAndXMLRPCPolicy, error) {
	if err := p.checkCapability(ctx, pr, "settings.discussion", "settings", "manage_options"); err != nil {
		return MentionAndXMLRPCPolicy{}, err
	}
	tid := effectiveTenantID(pr, true)
	in.TenantID = tid
	in.UpdatedAt = time.Now().UTC()
	raw, err := json.Marshal(in)
	if err != nil {
		return MentionAndXMLRPCPolicy{}, err
	}
	key := v36MentionPolicyMetaKey(tid)
	p.cms.mu.Lock()
	if p.cms.ObjectMeta == nil {
		p.cms.ObjectMeta = make(map[string]Record)
	}
	p.cms.ObjectMeta[key] = Record{"policy_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return MentionAndXMLRPCPolicy{}, err
	}
	_ = p.recordAudit(ctx, pr, "discussion.mention_policy.saved", "settings", tid,
		fmt.Sprintf("Updated XML-RPC & Webmention security policy (xmlrpc_pub=%v, disable_all=%v, webmentions=%v)", in.EnableXMLRPCPublishing, in.DisableXMLRPCAll, in.EnableWebmentions), nil)
	return in, nil
}

// SetWebmentionSourceVerifier registers an optional custom source-link verifier (used for deterministic offline verification or custom HTTP policies).
func (p *Panel) SetWebmentionSourceVerifier(fn WebmentionSourceVerifier) {
	p.mu.Lock()
	p.v36WebmentionVerifier = fn
	p.mu.Unlock()
}

func isPrivateOrReservedMentionIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		// Block 0.0.0.0/8, 100.64.0.0/10 (Carrier-Grade NAT), 169.254.0.0/16 (IMDS cloud metadata), 192.0.0.0/24, 198.18.0.0/15
		if v4[0] == 0 || v4[0] == 127 || (v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127) || (v4[0] == 169 && v4[1] == 254) || (v4[0] == 198 && (v4[1] == 18 || v4[1] == 19)) {
			return true
		}
	}
	return false
}

// ValidateOutboundMentionSourceURL enforces SSRF safety on Pingback, Trackback, and Webmention source URLs.
func ValidateOutboundMentionSourceURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || len(trimmed) > 2048 {
		return nil, errors.New("admin: invalid source URL")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("admin: source URL must be a valid http:// or https:// URL")
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: userinfo credentials are not permitted in source URL", ErrMentionSSRFBlocked)
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || host == "metadata.google.internal" {
		return nil, fmt.Errorf("%w: loopback or internal hostname %q", ErrMentionSSRFBlocked, host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if isPrivateOrReservedMentionIP(ip) {
			return nil, fmt.Errorf("%w: private or reserved IP %s", ErrMentionSSRFBlocked, ip.String())
		}
	}
	return parsed, nil
}

// ReceiveWebmention validates, optionally source-verifies, deduplicates, and stores a W3C Webmention.
func (p *Panel) ReceiveWebmention(ctx context.Context, tenantID, siteURL, sourceRaw, targetRaw, remoteAddr string) (Comment, bool, error) {
	pol := p.GetMentionAndXMLRPCPolicy(tenantID)
	if !pol.EnableWebmentions {
		return Comment{}, false, fmt.Errorf("%w: Webmentions are disabled on this site", ErrForbidden)
	}
	parsedSrc, err := ValidateOutboundMentionSourceURL(sourceRaw)
	if err != nil {
		return Comment{}, false, err
	}
	cleanTarget := strings.TrimSpace(targetRaw)
	if cleanTarget == "" || strings.EqualFold(parsedSrc.String(), cleanTarget) {
		return Comment{}, false, errors.New("admin: source and target URLs must be distinct non-empty URLs")
	}

	targetItem, ok := p.resolvePublishedPublicItemFromURL(tenantID, siteURL, cleanTarget)
	if !ok {
		return Comment{}, false, fmt.Errorf("%w: target URL does not resolve to a published post", ErrNotFound)
	}
	dc := p.GetDiscussionSettings(tenantID)
	if ItemPingStatus(targetItem, dc.DefaultPingStatus) != "open" {
		return Comment{}, false, errPingClosed
	}

	ipKey := remoteAddr
	if h, _, sErr := net.SplitHostPort(remoteAddr); sErr == nil && h != "" {
		ipKey = h
	}
	if ipKey == "" {
		ipKey = "anon"
	}
	if !p.formLimiter.allow("webmention:"+tenantID+":"+ipKey, max(5, dc.CommentRateLimitPerMin), time.Now().UTC()) {
		return Comment{}, false, ErrOverloaded
	}

	p.mu.RLock()
	verifier := p.v36WebmentionVerifier
	p.mu.RUnlock()

	var verifiedTitle, verifiedExcerpt string
	if verifier != nil {
		tStr, exStr, okLink, vErr := verifier(ctx, parsedSrc.String(), cleanTarget)
		if vErr != nil {
			return Comment{}, false, vErr
		}
		if !okLink {
			return Comment{}, false, errors.New("admin: source URL does not contain a link to target URL")
		}
		verifiedTitle = tStr
		verifiedExcerpt = exStr
	} else if pol.RequireSourceLinkVerify {
		tStr, exStr, okLink, vErr := fetchAndVerifyWebmentionSourceSSRFSafe(ctx, parsedSrc.String(), cleanTarget)
		if vErr != nil {
			return Comment{}, false, vErr
		}
		if !okLink {
			return Comment{}, false, errors.New("admin: source URL does not contain a link to target URL")
		}
		verifiedTitle = tStr
		verifiedExcerpt = exStr
	}

	cleanSrc := parsedSrc.String()
	authorLabel := truncateRunes(firstNonEmpty(strings.TrimSpace(verifiedTitle), parsedSrc.Host), 100)
	summary := strings.TrimSpace(verifiedExcerpt)
	if summary == "" {
		summary = fmt.Sprintf("Mentioned on %s", cleanSrc)
	}
	bodyText := fmt.Sprintf("[Webmention] %s", truncateRunes(summary, 500))

	// W3C Webmention Section 3.2.2: re-sending an existing (source, target) updates the mention in-place!
	now := time.Now().UTC()
	p.cms.mu.Lock()
	if p.cms.Comments == nil {
		p.cms.Comments = make(map[string]Comment)
	}
	for id, existing := range p.cms.Comments {
		if existing.ContentID == targetItem.ID && strings.EqualFold(strings.TrimSpace(existing.AuthorURL), cleanSrc) {
			existing.AuthorName = authorLabel
			existing.Body = bodyText
			existing.RenderedHTML = renderSafeCommentBodyHTML(bodyText)
			existing.UpdatedAt = now
			if existing.Meta == nil {
				existing.Meta = make(Record)
			}
			existing.Meta["_comment_type"] = "webmention"
			existing.Meta["_mention_target"] = cleanTarget
			p.cms.Comments[id] = existing
			_ = p.cms.persistLocked()
			p.cms.mu.Unlock()
			return existing, false, nil
		}
	}
	p.cms.mu.Unlock()

	modDec := p.EvaluateCommentModeration(tenantID, CommentInput{
		ContentID:  targetItem.ID,
		AuthorName: authorLabel,
		AuthorURL:  cleanSrc,
		AuthorIP:   ipKey,
		Body:       bodyText,
	})
	status := modDec.Status
	if status == "" {
		status = "pending"
	}

	cm := Comment{
		ID:           newRandomID("cmt"),
		ContentID:    targetItem.ID,
		ContentType:  targetItem.Type,
		ContentTitle: targetItem.Title,
		ContentSlug:  targetItem.Slug,
		TenantID:     tenantID,
		AuthorName:   authorLabel,
		AuthorURL:    cleanSrc,
		AuthorIP:     ipKey,
		Body:         bodyText,
		RenderedHTML: renderSafeCommentBodyHTML(bodyText),
		Status:       status,
		Meta: Record{
			"_comment_type":   "webmention",
			"_mention_target": cleanTarget,
			"_spam_score":     modDec.Score,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	p.cms.mu.Lock()
	p.cms.Comments[cm.ID] = cm
	if err := p.cms.persistLocked(); err != nil {
		delete(p.cms.Comments, cm.ID)
		p.cms.mu.Unlock()
		return Comment{}, false, err
	}
	p.cms.mu.Unlock()
	return cm, true, nil
}

func fetchAndVerifyWebmentionSourceSSRFSafe(ctx context.Context, sourceURL, targetURL string) (string, string, bool, error) {
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	tr := &http.Transport{
		DialContext: func(dCtx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIP(dCtx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("dns lookup failed for %q", host)
			}
			for _, ip := range ips {
				if isPrivateOrReservedMentionIP(ip) {
					return nil, fmt.Errorf("%w: resolved to private IP %s", ErrMentionSSRFBlocked, ip.String())
				}
			}
			return dialer.DialContext(dCtx, network, net.JoinHostPort(ips[0].String(), port))
		},
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			_, err := ValidateOutboundMentionSourceURL(req.URL.String())
			return err
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return "", "", false, err
	}
	req.Header.Set("User-Agent", "RawGo-Webmention-Verifier/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", false, fmt.Errorf("source returned HTTP %d", resp.StatusCode)
	}
	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", "", false, err
	}
	docStr := string(rawBytes)
	if !strings.Contains(docStr, targetURL) && !strings.Contains(html.UnescapeString(docStr), targetURL) {
		return "", "", false, nil
	}
	title := ""
	if tStart := strings.Index(strings.ToLower(docStr), "<title>"); tStart >= 0 {
		rest := docStr[tStart+7:]
		if tEnd := strings.Index(strings.ToLower(rest), "</title>"); tEnd >= 0 {
			title = strings.TrimSpace(html.UnescapeString(rest[:tEnd]))
		}
	}
	return title, "", true, nil
}

// ServeWebmentionEndpointHTTP serves `POST /wp-json/webmention/1.0/endpoint` per the W3C Webmention Recommendation.
func (p *Panel) ServeWebmentionEndpointHTTP(w http.ResponseWriter, r *http.Request, siteURL, tenantID string) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		writeWPRESTJSON(w, http.StatusOK, map[string]any{
			"endpoint": "webmention/1.0",
			"enabled":  p.GetMentionAndXMLRPCPolicy(tenantID).EnableWebmentions,
		})
		return
	}
	if r.Method != http.MethodPost {
		writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Webmention endpoint requires POST.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32768)
	var sourceRaw, targetRaw string
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		body, err := decodeRESTJSONBody(w, r)
		if err != nil {
			writeWPRESTError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		sourceRaw = strOrEmpty(body["source"])
		targetRaw = strOrEmpty(body["target"])
	} else {
		_ = r.ParseForm()
		sourceRaw = r.FormValue("source")
		targetRaw = r.FormValue("target")
	}

	cm, created, err := p.ReceiveWebmention(r.Context(), tenantID, siteURL, sourceRaw, targetRaw, r.RemoteAddr)
	if err != nil {
		switch {
		case errors.Is(err, ErrMentionSSRFBlocked):
			writeWPRESTError(w, http.StatusBadRequest, "invalid_source", err.Error())
		case errors.Is(err, ErrNotFound), errors.Is(err, errPingClosed):
			writeWPRESTError(w, http.StatusBadRequest, "target_not_supported", err.Error())
		case errors.Is(err, ErrForbidden):
			writeWPRESTError(w, http.StatusForbidden, "webmentions_disabled", err.Error())
		default:
			writeWPRESTError(w, http.StatusBadRequest, "invalid_webmention", err.Error())
		}
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusAccepted
	}
	writeWPRESTJSON(w, code, map[string]any{
		"status":     cm.Status,
		"comment_id": cm.ID,
		"source":     cm.AuthorURL,
		"created":    created,
	})
}

// ListInboundMentions lists stored Pingbacks, Trackbacks, and Webmentions for tenantID.
func (p *Panel) ListInboundMentions(tenantID string) []Comment {
	if p == nil || p.cms == nil {
		return nil
	}
	var out []Comment
	p.cms.mu.RLock()
	for _, cm := range p.cms.Comments {
		if tenantID != "" && cm.TenantID != "" && cm.TenantID != tenantID {
			continue
		}
		mType := ""
		if cm.Meta != nil {
			mType = fmt.Sprint(cm.Meta["_comment_type"])
		}
		if mType == "webmention" || mType == "pingback" || mType == "trackback" ||
			strings.HasPrefix(cm.Body, "[Pingback]") || strings.HasPrefix(cm.Body, "[Trackback]") || strings.HasPrefix(cm.Body, "[Webmention]") {
			out = append(out, cm)
		}
	}
	p.cms.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// --- Pure-Stdlib XML-RPC Value Decoder & Encoder for Legacy Publishing Bridge ---

type v36XMLRPCValue struct {
	Str    string
	IntVal int
	Bool   bool
	Struct map[string]v36XMLRPCValue
	Array  []v36XMLRPCValue
}

func (v v36XMLRPCValue) asString() string {
	if v.Str != "" {
		return v.Str
	}
	if v.IntVal != 0 {
		return strconv.Itoa(v.IntVal)
	}
	return ""
}

func decodeV36XMLRPCElement(dec *xml.Decoder, start xml.StartElement) (v36XMLRPCValue, error) {
	var out v36XMLRPCValue
	var charBuf strings.Builder
	hasInner := false

	for {
		tok, err := dec.Token()
		if err != nil {
			return out, err
		}
		switch t := tok.(type) {
		case xml.CharData:
			charBuf.Write(t)
		case xml.StartElement:
			hasInner = true
			switch t.Name.Local {
			case "string", "dateTime.iso8601":
				var s string
				if err := dec.DecodeElement(&s, &t); err != nil {
					return out, err
				}
				out.Str = strings.TrimSpace(s)
			case "int", "i4":
				var s string
				if err := dec.DecodeElement(&s, &t); err != nil {
					return out, err
				}
				n, _ := strconv.Atoi(strings.TrimSpace(s))
				out.IntVal = n
				out.Str = strings.TrimSpace(s)
			case "boolean":
				var s string
				if err := dec.DecodeElement(&s, &t); err != nil {
					return out, err
				}
				s = strings.TrimSpace(s)
				out.Bool = s == "1" || strings.EqualFold(s, "true")
				out.Str = s
			case "struct":
				out.Struct = make(map[string]v36XMLRPCValue)
				for {
					mtok, mErr := dec.Token()
					if mErr != nil {
						return out, mErr
					}
					if end, ok := mtok.(xml.EndElement); ok && end.Name.Local == "struct" {
						break
					}
					if se, ok := mtok.(xml.StartElement); ok && se.Name.Local == "member" {
						var mName string
						var mVal v36XMLRPCValue
						for {
							subTok, sErr := dec.Token()
							if sErr != nil {
								return out, sErr
							}
							if endM, ok := subTok.(xml.EndElement); ok && endM.Name.Local == "member" {
								break
							}
							if subStart, ok := subTok.(xml.StartElement); ok {
								if subStart.Name.Local == "name" {
									_ = dec.DecodeElement(&mName, &subStart)
								} else if subStart.Name.Local == "value" {
									mVal, sErr = decodeV36XMLRPCElement(dec, subStart)
									if sErr != nil {
										return out, sErr
									}
								} else {
									_ = dec.Skip()
								}
							}
						}
						if strings.TrimSpace(mName) != "" {
							out.Struct[strings.TrimSpace(mName)] = mVal
						}
					}
				}
			case "array":
				for {
					atok, aErr := dec.Token()
					if aErr != nil {
						return out, aErr
					}
					if end, ok := atok.(xml.EndElement); ok && end.Name.Local == "array" {
						break
					}
					if se, ok := atok.(xml.StartElement); ok && se.Name.Local == "data" {
						for {
							dtok, dErr := dec.Token()
							if dErr != nil {
								return out, dErr
							}
							if endD, ok := dtok.(xml.EndElement); ok && endD.Name.Local == "data" {
								break
							}
							if vse, ok := dtok.(xml.StartElement); ok && vse.Name.Local == "value" {
								elem, eErr := decodeV36XMLRPCElement(dec, vse)
								if eErr != nil {
									return out, eErr
								}
								out.Array = append(out.Array, elem)
							}
						}
					}
				}
			default:
				_ = dec.Skip()
			}
		case xml.EndElement:
			if t.Name.Local == start.Name.Local {
				if !hasInner {
					out.Str = strings.TrimSpace(charBuf.String())
				}
				return out, nil
			}
		}
	}
}

func decodeV36XMLRPCMethodCall(raw []byte) (string, []v36XMLRPCValue, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = true
	var methodName string
	var params []v36XMLRPCValue
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, err
		}
		if se, ok := tok.(xml.StartElement); ok {
			switch se.Name.Local {
			case "methodName":
				if err := dec.DecodeElement(&methodName, &se); err != nil {
					return "", nil, err
				}
			case "param":
				for {
					ptok, pErr := dec.Token()
					if pErr != nil {
						return "", nil, pErr
					}
					if endP, ok := ptok.(xml.EndElement); ok && endP.Name.Local == "param" {
						break
					}
					if vse, ok := ptok.(xml.StartElement); ok && vse.Name.Local == "value" {
						val, vErr := decodeV36XMLRPCElement(dec, vse)
						if vErr != nil {
							return "", nil, vErr
						}
						params = append(params, val)
					}
				}
			}
		}
	}
	if strings.TrimSpace(methodName) == "" {
		return "", nil, errors.New("missing methodName")
	}
	return strings.TrimSpace(methodName), params, nil
}

func encodeXMLRPCValueXML(b *strings.Builder, v any) {
	b.WriteString("<value>")
	switch val := v.(type) {
	case string:
		b.WriteString("<string>")
		b.WriteString(html.EscapeString(val))
		b.WriteString("</string>")
	case int:
		fmt.Fprintf(b, "<int>%d</int>", val)
	case bool:
		if val {
			b.WriteString("<boolean>1</boolean>")
		} else {
			b.WriteString("<boolean>0</boolean>")
		}
	case []string:
		b.WriteString("<array><data>")
		for _, s := range val {
			encodeXMLRPCValueXML(b, s)
		}
		b.WriteString("</data></array>")
	case []any:
		b.WriteString("<array><data>")
		for _, elem := range val {
			encodeXMLRPCValueXML(b, elem)
		}
		b.WriteString("</data></array>")
	case map[string]any:
		b.WriteString("<struct>")
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString("<member><name>")
			b.WriteString(html.EscapeString(k))
			b.WriteString("</name>")
			encodeXMLRPCValueXML(b, val[k])
			b.WriteString("</member>")
		}
		b.WriteString("</struct>")
	default:
		b.WriteString("<string>")
		b.WriteString(html.EscapeString(fmt.Sprint(val)))
		b.WriteString("</string>")
	}
	b.WriteString("</value>")
}

func writeXMLRPCSuccessResponse(w http.ResponseWriter, result any) {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<methodResponse><params><param>")
	encodeXMLRPCValueXML(&b, result)
	b.WriteString("</param></params></methodResponse>\n")
	w.Header().Set("Content-Type", "text/xml; charset=UTF-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

func writeXMLRPCFaultResponse(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/xml; charset=UTF-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w,
		"<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<methodResponse><fault><value><struct>"+
			"<member><name>faultCode</name><value><int>%d</int></value></member>"+
			"<member><name>faultString</name><value><string>%s</string></value></member>"+
			"</struct></value></fault></methodResponse>\n",
		code, html.EscapeString(msg),
	)
}

func (p *Panel) serveV36AuthenticatedXMLRPCMethod(w http.ResponseWriter, r *http.Request, siteURL, tenantID, methodName string, params []v36XMLRPCValue) {
	pol := p.GetMentionAndXMLRPCPolicy(tenantID)
	if !pol.EnableXMLRPCPublishing {
		writeXMLRPCFaultResponse(w, 405, "XML-RPC authenticated publishing methods are disabled on this site.")
		return
	}

	// Authenticate strictly via scoped Application Passwords (preventing primary password brute-force!)
	var username, appSecret string
	if methodName == "wp.getUsersBlogs" {
		if len(params) < 2 {
			writeXMLRPCFaultResponse(w, -32602, "Invalid method parameters.")
			return
		}
		username = params[0].asString()
		appSecret = params[1].asString()
	} else {
		// WordPress `wp.*` XML-RPC signature: `(blog_id, username, password, ...)`
		if len(params) < 3 {
			writeXMLRPCFaultResponse(w, -32602, "Invalid method parameters.")
			return
		}
		username = params[1].asString()
		appSecret = params[2].asString()
	}

	clientIP := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && h != "" {
		clientIP = h
	}
	if !p.formLimiter.allow("xmlrpc_auth:"+tenantID+":"+clientIP, 30, time.Now().UTC()) {
		writeXMLRPCFaultResponse(w, 429, "Too many XML-RPC authentication requests.")
		return
	}

	authReq := r.Clone(r.Context())
	authReq.Header = r.Header.Clone()
	authReq.SetBasicAuth(username, appSecret)
	pr, okAuth := p.AuthenticateApplicationPasswordRequest(authReq)
	if !okAuth || pr == nil || (tenantID != "" && pr.TenantID != "" && pr.TenantID != tenantID) {
		writeXMLRPCFaultResponse(w, 403, "Incorrect username or Application Password.")
		return
	}

	ctx := r.Context()
	base := strings.TrimRight(siteURL, "/")

	switch methodName {
	case "wp.getUsersBlogs":
		siteTitle, _ := p.resolveSiteIdentity(tenantID)
		writeXMLRPCSuccessResponse(w, []any{
			map[string]any{
				"isAdmin":  p.PrincipalHasCapability(pr, "manage_options"),
				"url":      base + "/",
				"blogid":   firstNonEmpty(tenantID, "1"),
				"blogName": siteTitle,
				"xmlrpc":   base + "/xmlrpc.php",
			},
		})
	case "wp.getProfile":
		acct := p.EnsurePrincipalUserAccount(pr)
		writeXMLRPCSuccessResponse(w, map[string]any{
			"user_id":      acct.ID,
			"username":     acct.Username,
			"first_name":   acct.FirstName,
			"last_name":    acct.LastName,
			"display_name": firstNonEmpty(acct.DisplayName, acct.Username),
			"email":        acct.Email,
			"url":          acct.Website,
			"roles":        acct.Roles,
		})
	case "wp.newPost":
		if len(params) < 4 || params[3].Struct == nil {
			writeXMLRPCFaultResponse(w, -32602, "Missing content struct parameter.")
			return
		}
		stMap := params[3].Struct
		cType := firstNonEmpty(Slugify(stMap["post_type"].asString()), "post")
		status := fromRESTStatus(firstNonEmpty(stMap["post_status"].asString(), "draft"))
		bodyStr := stMap["post_content"].asString()
		saved, sErr := p.SaveContent(ctx, pr, cType, "", ContentInput{
			Title:   stMap["post_title"].asString(),
			Slug:    stMap["post_name"].asString(),
			Excerpt: stMap["post_excerpt"].asString(),
			Status:  status,
			Blocks:  parseRichWXRHTMLIntoSafeBlocks(bodyStr),
		})
		if sErr != nil {
			writeXMLRPCFaultResponse(w, 401, sErr.Error())
			return
		}
		writeXMLRPCSuccessResponse(w, saved.ID)

	case "wp.editPost":
		if len(params) < 5 || params[4].Struct == nil {
			writeXMLRPCFaultResponse(w, -32602, "Missing post_id or content struct.")
			return
		}
		postID := params[3].asString()
		stMap := params[4].Struct
		cType := firstNonEmpty(Slugify(stMap["post_type"].asString()), "post")
		cur, _, gErr := p.GetContent(tenantID, cType, postID)
		if gErr != nil {
			writeXMLRPCFaultResponse(w, 404, "Invalid post ID.")
			return
		}
		title := firstNonEmpty(stMap["post_title"].asString(), cur.Title)
		slug := firstNonEmpty(stMap["post_name"].asString(), cur.Slug)
		excerpt := cur.Excerpt
		if ex, has := stMap["post_excerpt"]; has {
			excerpt = ex.asString()
		}
		status := cur.Status
		if st, has := stMap["post_status"]; has && st.asString() != "" {
			status = fromRESTStatus(st.asString())
		}
		blocks := cur.Blocks
		if pc, has := stMap["post_content"]; has && pc.asString() != "" {
			blocks = parseRichWXRHTMLIntoSafeBlocks(pc.asString())
		}
		if _, uErr := p.SaveContent(ctx, pr, cur.Type, postID, ContentInput{
			Title:   title,
			Slug:    slug,
			Excerpt: excerpt,
			Status:  status,
			Blocks:  blocks,
			Fields:  cur.Fields,
			TermIDs: cur.TermIDs,
		}); uErr != nil {
			writeXMLRPCFaultResponse(w, 401, uErr.Error())
			return
		}
		writeXMLRPCSuccessResponse(w, true)

	case "wp.getPost":
		if len(params) < 4 {
			writeXMLRPCFaultResponse(w, -32602, "Missing post_id.")
			return
		}
		postID := params[3].asString()
		var found *ContentItem
		for _, ct := range p.ContentTypes() {
			if it, _, gErr := p.GetContent(tenantID, ct.Slug, postID); gErr == nil {
				found = &it
				break
			}
		}
		if found == nil {
			writeXMLRPCFaultResponse(w, 404, "Invalid post ID.")
			return
		}
		if !p.PrincipalHasCapability(pr, "edit_posts") && found.Status != StatusPublished {
			writeXMLRPCFaultResponse(w, 401, "Sorry, you are not allowed to view this post.")
			return
		}
		writeXMLRPCSuccessResponse(w, map[string]any{
			"post_id":      found.ID,
			"post_title":   found.Title,
			"post_name":    found.Slug,
			"post_status":  mapRawGoStatusToWP(found.Status, found.Visibility),
			"post_type":    found.Type,
			"post_content": found.RenderedHTML,
			"post_excerpt": found.Excerpt,
			"link":         p.ContentPermalinkURL(base, tenantID, *found),
		})

	case "wp.getPosts":
		cType := "post"
		if len(params) >= 4 && params[3].Struct != nil {
			if pt := Slugify(params[3].Struct["post_type"].asString()); pt != "" {
				cType = pt
			}
		}
		if !p.PrincipalHasCapability(pr, "edit_posts") {
			writeXMLRPCFaultResponse(w, 401, "Sorry, you are not allowed to list posts.")
			return
		}
		items := p.ListContent(tenantID, cType, "", "")
		out := make([]any, 0, len(items))
		for _, it := range items {
			out = append(out, map[string]any{
				"post_id":     it.ID,
				"post_title":  it.Title,
				"post_name":   it.Slug,
				"post_status": mapRawGoStatusToWP(it.Status, it.Visibility),
				"post_type":   it.Type,
			})
		}
		writeXMLRPCSuccessResponse(w, out)

	case "wp.deletePost":
		if len(params) < 4 {
			writeXMLRPCFaultResponse(w, -32602, "Missing post_id.")
			return
		}
		postID := params[3].asString()
		for _, ct := range p.ContentTypes() {
			if _, _, gErr := p.GetContent(tenantID, ct.Slug, postID); gErr == nil {
				if _, tErr := p.TrashContent(ctx, pr, ct.Slug, postID); tErr != nil {
					writeXMLRPCFaultResponse(w, 401, tErr.Error())
					return
				}
				writeXMLRPCSuccessResponse(w, true)
				return
			}
		}
		writeXMLRPCFaultResponse(w, 404, "Invalid post ID.")

	case "wp.getTerms":
		tax := "category"
		if len(params) >= 4 && params[3].asString() != "" {
			tax = Slugify(params[3].asString())
		}
		terms := p.ListTerms(tenantID, tax)
		out := make([]any, 0, len(terms))
		for _, tm := range terms {
			out = append(out, map[string]any{
				"term_id":     tm.ID,
				"name":        tm.Name,
				"slug":        tm.Slug,
				"taxonomy":    tm.Taxonomy,
				"description": tm.Description,
				"parent":      tm.ParentID,
			})
		}
		writeXMLRPCSuccessResponse(w, out)

	case "wp.newTerm":
		if len(params) < 4 || params[3].Struct == nil {
			writeXMLRPCFaultResponse(w, -32602, "Missing term struct.")
			return
		}
		stMap := params[3].Struct
		tax := firstNonEmpty(Slugify(stMap["taxonomy"].asString()), "category")
		created, cErr := p.CreateTerm(ctx, pr, tax, stMap["name"].asString(), stMap["slug"].asString(), stMap["parent"].asString(), stMap["description"].asString())
		if cErr != nil {
			writeXMLRPCFaultResponse(w, 401, cErr.Error())
			return
		}
		writeXMLRPCSuccessResponse(w, created.ID)

	case "wp.getTaxonomies":
		txs := p.Taxonomies()
		out := make([]any, 0, len(txs))
		for _, tx := range txs {
			out = append(out, map[string]any{
				"name":         tx.Slug,
				"label":        tx.Title,
				"hierarchical": tx.Hierarchical,
				"public":       boolPtrOrTrue(tx.Public),
			})
		}
		writeXMLRPCSuccessResponse(w, out)

	case "wp.getOptions":
		if !p.PrincipalHasCapability(pr, "manage_options") {
			writeXMLRPCFaultResponse(w, 403, "Sorry, you are not allowed to read site options.")
			return
		}
		gen := p.GetGeneralSettings(tenantID)
		writeXMLRPCSuccessResponse(w, map[string]any{
			"blog_title":   map[string]any{"desc": "Site Title", "readonly": false, "value": gen.SiteTitle},
			"blog_tagline": map[string]any{"desc": "Tagline", "readonly": false, "value": gen.Tagline},
			"site_url":     map[string]any{"desc": "Site URL", "readonly": true, "value": siteURL},
		})

	default:
		writeXMLRPCFaultResponse(w, -32601, "server error. requested method not found")
	}
}

// ============================================================================
// V36 Suite 3: WordPress Customizer Changeset UUIDs (`?customize_changeset_uuid=`),
// Theme Style Variations REST & Starter Content Packs (`/admin/starter-content`)
// ============================================================================

// CustomizerChangesetUUIDRecord models a WordPress `customize_changeset` post-type snapshot
// addressable by UUID for shareable live previews and scheduled theme/identity rollouts.
type CustomizerChangesetUUIDRecord struct {
	UUID                      string     `json:"uuid"`
	TenantID                  string     `json:"tenant_id,omitempty"`
	ThemeID                   string     `json:"theme_id"`
	Title                     string     `json:"title"`
	Status                    string     `json:"status"` // draft | future | publish | trash
	AllowUnauthenticatedShare bool       `json:"allow_unauthenticated_share"`
	PublishAt                 *time.Time `json:"publish_at,omitempty"`
	SiteTitle                 string     `json:"site_title,omitempty"`
	Tagline                   string     `json:"tagline,omitempty"`
	BackgroundColor           string     `json:"background_color,omitempty"`
	SurfaceColor              string     `json:"surface_color,omitempty"`
	TextColor                 string     `json:"text_color,omitempty"`
	PrimaryColor              string     `json:"primary_color,omitempty"`
	FontFamilyBody            string     `json:"font_family_body,omitempty"`
	FontFamilyHeading         string     `json:"font_family_heading,omitempty"`
	ShowOnFront               string     `json:"show_on_front,omitempty"`
	PageOnFront               string     `json:"page_on_front,omitempty"`
	PageForPosts              string     `json:"page_for_posts,omitempty"`
	FooterCreditText          string     `json:"footer_credit_text,omitempty"`
	AdditionalCSS             string     `json:"additional_css,omitempty"`
	AuthorID                  string     `json:"author_id,omitempty"`
	CreatedAt                 time.Time  `json:"created_at"`
	UpdatedAt                 time.Time  `json:"updated_at"`
}

func v36ChangesetsMetaKey(tenantID string) string {
	return "v36_customizer_changesets:" + strings.TrimSpace(tenantID)
}

func newChangesetUUID() string {
	raw := newRandomID("") + newRandomID("")
	if len(raw) < 32 {
		raw += strings.Repeat("0", 32-len(raw))
	}
	return fmt.Sprintf("%s-%s-4%s-a%s-%s", raw[0:8], raw[8:12], raw[13:16], raw[17:20], raw[20:32])
}

func (p *Panel) loadChangesetUUIDMap(tenantID string) map[string]CustomizerChangesetUUIDRecord {
	out := make(map[string]CustomizerChangesetUUIDRecord)
	if p == nil || p.cms == nil {
		return out
	}
	key := v36ChangesetsMetaKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.ObjectMeta[key]
	var raw string
	if rec != nil {
		raw, _ = rec["items_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (p *Panel) saveChangesetUUIDMap(tenantID string, items map[string]CustomizerChangesetUUIDRecord) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	key := v36ChangesetsMetaKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.ObjectMeta == nil {
		p.cms.ObjectMeta = make(map[string]Record)
	}
	p.cms.ObjectMeta[key] = Record{"items_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// SaveCustomizerChangesetUUID creates or updates a UUID-addressed Customizer changeset (`draft` or `future`).
func (p *Panel) SaveCustomizerChangesetUUID(ctx context.Context, pr *Principal, in CustomizerChangesetUUIDRecord) (CustomizerChangesetUUIDRecord, error) {
	if err := p.checkCapability(ctx, pr, "appearance.customize", "appearance", "edit_theme_options"); err != nil {
		return CustomizerChangesetUUIDRecord{}, err
	}
	tid := effectiveTenantID(pr, true)
	items := p.loadChangesetUUIDMap(tid)

	uuid := strings.ToLower(strings.TrimSpace(in.UUID))
	now := time.Now().UTC()
	var prev CustomizerChangesetUUIDRecord
	existed := false
	if uuid == "" {
		uuid = newChangesetUUID()
	} else if cur, ok := items[uuid]; ok {
		prev = cur
		existed = true
	}

	st := strings.ToLower(strings.TrimSpace(in.Status))
	if st != "future" && st != "publish" && st != "trash" {
		st = "draft"
	}
	if st == "future" && (in.PublishAt == nil || in.PublishAt.IsZero()) {
		t := now.Add(time.Hour)
		in.PublishAt = &t
	}

	active := p.ActiveThemeForTenant(tid)
	in.UUID = uuid
	in.TenantID = tid
	in.ThemeID = firstNonEmpty(Slugify(in.ThemeID), active.ID)
	in.Title = firstNonEmpty(strings.TrimSpace(in.Title), "Customizer Snapshot "+uuid[:8])
	in.Status = st
	if pr != nil && pr.ID != "" {
		in.AuthorID = pr.ID
	}
	if existed {
		in.CreatedAt = prev.CreatedAt
	} else {
		in.CreatedAt = now
	}
	in.UpdatedAt = now

	items[uuid] = in
	if err := p.saveChangesetUUIDMap(tid, items); err != nil {
		return CustomizerChangesetUUIDRecord{}, err
	}
	if st == "publish" {
		return p.PublishCustomizerChangesetUUID(ctx, pr, uuid)
	}
	return in, nil
}

// ListCustomizerChangesetUUIDs returns all saved Customizer changeset UUID records for tenantID.
func (p *Panel) ListCustomizerChangesetUUIDs(tenantID string) []CustomizerChangesetUUIDRecord {
	items := p.loadChangesetUUIDMap(tenantID)
	out := make([]CustomizerChangesetUUIDRecord, 0, len(items))
	for _, v := range items {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

// GetCustomizerChangesetByUUID looks up a single changeset record by UUID.
func (p *Panel) GetCustomizerChangesetByUUID(tenantID, uuid string) (CustomizerChangesetUUIDRecord, bool) {
	items := p.loadChangesetUUIDMap(tenantID)
	rec, ok := items[strings.ToLower(strings.TrimSpace(uuid))]
	return rec, ok
}

// PublishCustomizerChangesetUUID commits a changeset's site identity, Reading front page, and Global Styles to live site state.
func (p *Panel) PublishCustomizerChangesetUUID(ctx context.Context, pr *Principal, uuid string) (CustomizerChangesetUUIDRecord, error) {
	if err := p.checkCapability(ctx, pr, "appearance.customize", "appearance", "edit_theme_options"); err != nil {
		return CustomizerChangesetUUIDRecord{}, err
	}
	tid := effectiveTenantID(pr, true)
	return p.applyAndMarkChangesetPublished(ctx, pr, tid, uuid)
}

func (p *Panel) applyAndMarkChangesetPublished(ctx context.Context, pr *Principal, tid, uuid string) (CustomizerChangesetUUIDRecord, error) {
	items := p.loadChangesetUUIDMap(tid)
	key := strings.ToLower(strings.TrimSpace(uuid))
	rec, ok := items[key]
	if !ok {
		return CustomizerChangesetUUIDRecord{}, ErrNotFound
	}
	sysPr := pr
	if sysPr == nil {
		sysPr = &Principal{ID: "system_changeset_cron", Roles: []string{"administrator"}, TenantID: tid, IsSuperAdmin: true}
	}

	if rec.SiteTitle != "" || rec.Tagline != "" {
		gen := p.GetGeneralSettings(tid)
		if rec.SiteTitle != "" {
			gen.SiteTitle = rec.SiteTitle
		}
		if rec.Tagline != "" {
			gen.Tagline = rec.Tagline
		}
		_, _ = p.SaveGeneralSettings(ctx, sysPr, gen)
	}
	if rec.ShowOnFront != "" || rec.PageOnFront != "" || rec.PageForPosts != "" {
		rd := p.GetReadingSettings(tid)
		if rec.ShowOnFront != "" {
			rd.ShowOnFront = rec.ShowOnFront
		}
		if rec.PageOnFront != "" {
			rd.PageOnFront = rec.PageOnFront
		}
		if rec.PageForPosts != "" {
			rd.PageForPosts = rec.PageForPosts
		}
		_, _ = p.SaveReadingSettings(ctx, sysPr, rd)
	}

	thID := firstNonEmpty(rec.ThemeID, p.ActiveThemeForTenant(tid).ID)
	gs := p.GetThemeGlobalStyles(tid, thID)
	gs.ThemeID = thID
	gsDirty := false
	if rec.BackgroundColor != "" {
		gs.BackgroundColor = rec.BackgroundColor
		gsDirty = true
	}
	if rec.SurfaceColor != "" {
		gs.SurfaceColor = rec.SurfaceColor
		gsDirty = true
	}
	if rec.TextColor != "" {
		gs.TextColor = rec.TextColor
		gsDirty = true
	}
	if rec.PrimaryColor != "" {
		gs.PrimaryColor = rec.PrimaryColor
		gsDirty = true
	}
	if rec.FontFamilyBody != "" {
		gs.FontFamilyBody = rec.FontFamilyBody
		gsDirty = true
	}
	if rec.FontFamilyHeading != "" {
		gs.FontFamilyHeading = rec.FontFamilyHeading
		gsDirty = true
	}
	if rec.FooterCreditText != "" {
		gs.FooterCreditText = rec.FooterCreditText
		gsDirty = true
	}
	if gsDirty {
		_, _ = p.SaveThemeGlobalStyles(ctx, sysPr, gs)
	}

	rec.Status = "publish"
	rec.UpdatedAt = time.Now().UTC()
	items[key] = rec
	if err := p.saveChangesetUUIDMap(tid, items); err != nil {
		return CustomizerChangesetUUIDRecord{}, err
	}
	return rec, nil
}

// EvaluateScheduledCustomizerChangesets promotes any `status == "future"` changesets whose `PublishAt <= now`.
func (p *Panel) EvaluateScheduledCustomizerChangesets(ctx context.Context, tenantID string) int {
	items := p.loadChangesetUUIDMap(tenantID)
	now := time.Now().UTC()
	promoted := 0
	for uuid, rec := range items {
		if rec.Status == "future" && rec.PublishAt != nil && !rec.PublishAt.After(now) {
			if _, err := p.applyAndMarkChangesetPublished(ctx, nil, tenantID, uuid); err == nil {
				promoted++
			}
		}
	}
	return promoted
}

// IssueChangesetShareToken mints an HMAC-SHA256 preview signature (`cs_sig`) for unauthenticated changeset preview links.
func (p *Panel) IssueChangesetShareToken(tenantID, uuid string) string {
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte("v36-changeset-preview|" + strings.TrimSpace(tenantID) + "|" + strings.ToLower(strings.TrimSpace(uuid))))
	return hex.EncodeToString(mac.Sum(nil))[:24]
}

// VerifyChangesetShareToken verifies an HMAC-SHA256 preview signature (`cs_sig`) in constant time.
func (p *Panel) VerifyChangesetShareToken(tenantID, uuid, token string) bool {
	if strings.TrimSpace(token) == "" {
		return false
	}
	want := p.IssueChangesetShareToken(tenantID, uuid)
	return hmac.Equal([]byte(want), []byte(strings.TrimSpace(token)))
}

// ResolveAuthorizedChangesetPreview checks whether `uuid` is an active `draft`/`future` changeset authorized for preview.
func (p *Panel) ResolveAuthorizedChangesetPreview(tenantID, uuid, csSig string, canCustomize bool) (*CustomizerChangesetUUIDRecord, bool) {
	id := strings.ToLower(strings.TrimSpace(uuid))
	if id == "" {
		return nil, false
	}
	rec, ok := p.GetCustomizerChangesetByUUID(tenantID, id)
	if !ok || (rec.Status != "draft" && rec.Status != "future") {
		return nil, false
	}
	if canCustomize || (rec.AllowUnauthenticatedShare && p.VerifyChangesetShareToken(tenantID, id, csSig)) {
		return &rec, true
	}
	return nil, false
}

// OverlayStylesWithChangesetUUID overlays non-empty visual tokens from a CustomizerChangesetUUIDRecord onto ThemeGlobalStyles.
func OverlayStylesWithChangesetUUID(base ThemeGlobalStyles, cs CustomizerChangesetUUIDRecord) ThemeGlobalStyles {
	out := base
	if cs.BackgroundColor != "" {
		out.BackgroundColor = sanitizeCSSColorToken(cs.BackgroundColor, out.BackgroundColor)
	}
	if cs.SurfaceColor != "" {
		out.SurfaceColor = sanitizeCSSColorToken(cs.SurfaceColor, out.SurfaceColor)
	}
	if cs.TextColor != "" {
		out.TextColor = sanitizeCSSColorToken(cs.TextColor, out.TextColor)
	}
	if cs.PrimaryColor != "" {
		out.PrimaryColor = sanitizeCSSColorToken(cs.PrimaryColor, out.PrimaryColor)
	}
	if cs.FontFamilyBody != "" {
		out.FontFamilyBody = sanitizeCSSFontStack(cs.FontFamilyBody, out.FontFamilyBody)
	}
	if cs.FontFamilyHeading != "" {
		out.FontFamilyHeading = sanitizeCSSFontStack(cs.FontFamilyHeading, out.FontFamilyHeading)
	}
	if cs.FooterCreditText != "" {
		out.FooterCreditText = cs.FooterCreditText
	}
	return out
}

// ServeChangesetPreviewStylesheetHTTP compiles `/assets/theme.css` overlaid with `cs` tokens & sanitized AdditionalCSS.
func (p *Panel) ServeChangesetPreviewStylesheetHTTP(w http.ResponseWriter, r *http.Request, tenantID, themeID string, cs CustomizerChangesetUUIDRecord) {
	_ = r
	snap := p.ResolveTenantThemeSnapshot(tenantID, themeID, false)
	overlaid := OverlayStylesWithChangesetUUID(snap.ResolvedStyles, cs)
	css := CompileThemeGlobalStylesCSS(overlaid) + CompileV29ThemePresetAndSectionStylesCSS(overlaid, p.SectionStyleVariations(tenantID, overlaid.ThemeID))
	if strings.TrimSpace(cs.AdditionalCSS) != "" {
		if safeExtra, err := SanitizeCustomStylesheetCSS(cs.AdditionalCSS); err == nil && safeExtra != "" {
			css += "\n/* Changeset Preview Additional CSS */\n" + safeExtra + "\n"
		}
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store, private")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(css))
}

// --- Theme Style Variations (`/wp/v2/global-styles/themes/{stylesheet}/variations`) ---

// ThemeStyleVariationSpec defines a full WordPress `styles/*.json` FSE theme style variation.
type ThemeStyleVariationSpec struct {
	Slug        string         `json:"slug"`
	Title       string         `json:"title"`
	ThemeID     string         `json:"theme_id,omitempty"` // Empty applies to all block themes
	Description string         `json:"description,omitempty"`
	Settings    map[string]any `json:"settings,omitempty"`
	Styles      map[string]any `json:"styles"`
}

// RegisterThemeStyleVariation registers a custom `theme.json` v3 style variation for `/wp/v2/global-styles/themes/{stylesheet}/variations`.
func (p *Panel) RegisterThemeStyleVariation(spec ThemeStyleVariationSpec) error {
	slug := Slugify(spec.Slug)
	if slug == "" || strings.TrimSpace(spec.Title) == "" {
		return errors.New("admin: style variation slug and title are required")
	}
	spec.Slug = slug
	spec.ThemeID = Slugify(spec.ThemeID)
	p.mu.Lock()
	if p.v36ThemeStyleVariations == nil {
		p.v36ThemeStyleVariations = make(map[string]ThemeStyleVariationSpec)
	}
	p.v36ThemeStyleVariations[spec.ThemeID+":"+slug] = spec
	p.mu.Unlock()
	return nil
}

// ListThemeStyleVariations returns built-in Colorway, Typography, and custom registered style variations in WordPress v3 REST schema.
func (p *Panel) ListThemeStyleVariations(tenantID, stylesheet string) []map[string]any {
	thID := firstNonEmpty(Slugify(stylesheet), p.ActiveThemeForTenant(tenantID).ID)
	gs := p.GetThemeGlobalStyles(tenantID, thID)
	var vars []map[string]any

	for _, pal := range DefaultColorPaletteVariations() {
		vars = append(vars, map[string]any{
			"version":     3,
			"title":       pal.Title,
			"slug":        pal.Slug,
			"description": pal.Description,
			"kind":        "color",
			"settings": map[string]any{
				"color": map[string]any{
					"palette": map[string]any{
						"theme": []map[string]string{
							{"slug": "base", "name": "Base", "color": pal.BackgroundColor},
							{"slug": "surface", "name": "Surface", "color": pal.SurfaceColor},
							{"slug": "contrast", "name": "Contrast", "color": pal.TextColor},
							{"slug": "primary", "name": "Primary", "color": pal.PrimaryColor},
						},
					},
				},
				"layout": map[string]string{"contentSize": gs.ContentSize, "wideSize": gs.WideSize},
			},
			"styles": map[string]any{
				"color": map[string]any{"background": pal.BackgroundColor, "text": pal.TextColor},
			},
		})
	}
	for _, tp := range DefaultTypographyPresets() {
		vars = append(vars, map[string]any{
			"version":     3,
			"title":       tp.Title,
			"slug":        tp.Slug,
			"description": tp.Description,
			"kind":        "typography",
			"settings": map[string]any{
				"typography": map[string]any{
					"fontFamilies": map[string]any{
						"theme": []map[string]string{
							{"slug": "body", "name": "Body", "fontFamily": tp.FontFamilyBody},
							{"slug": "heading", "name": "Heading", "fontFamily": tp.FontFamilyHeading},
						},
					},
				},
			},
			"styles": map[string]any{
				"typography": map[string]any{"fontFamily": tp.FontFamilyBody, "fontSize": tp.BaseFontSize, "lineHeight": tp.LineHeight},
			},
		})
	}

	if p != nil {
		p.mu.RLock()
		var custom []ThemeStyleVariationSpec
		for _, v := range p.v36ThemeStyleVariations {
			if v.ThemeID == "" || v.ThemeID == thID {
				custom = append(custom, v)
			}
		}
		p.mu.RUnlock()
		sort.Slice(custom, func(i, j int) bool { return custom[i].Slug < custom[j].Slug })
		for _, cv := range custom {
			vars = append(vars, map[string]any{
				"version":     3,
				"title":       cv.Title,
				"slug":        cv.Slug,
				"description": cv.Description,
				"kind":        "theme",
				"settings":    cv.Settings,
				"styles":      cv.Styles,
			})
		}
	}
	return vars
}

// --- Starter Content Packs (`add_theme_support('starter-content')` Parity) ---

// StarterContentPack defines a WordPress Twenty Twenty-Five-style turnkey site seeding pack.
type StarterContentPack struct {
	Slug         string
	Title        string
	Description  string
	PaletteSlug  string
	ShowOnFront  string // posts | page
	FrontSlug    string
	PostsSlug    string
	Pages        []ContentInput
	Posts        []ContentInput
	PrimaryLinks [][2]string // [Label, SlugOrPath]
}

// StarterContentApplyReport summarizes entities created or skipped by ApplyStarterContentPack.
type StarterContentApplyReport struct {
	PackSlug      string `json:"pack_slug"`
	DryRun        bool   `json:"dry_run"`
	PagesCreated  int    `json:"pages_created"`
	PostsCreated  int    `json:"posts_created"`
	MenusUpdated  int    `json:"menus_updated"`
	SkippedExists int    `json:"skipped_existing"`
}

// DefaultStarterContentPacks returns built-in clean-room Starter Content packs.
func DefaultStarterContentPacks() []StarterContentPack {
	stickyTrue := true
	return []StarterContentPack{
		{
			Slug:        "editorial-magazine",
			Title:       "Editorial Magazine & Dispatches",
			Description: "Latest-posts front page with About, Masthead & Contact pages, primary header navigation, and three long-form dispatches.",
			PaletteSlug: "warm-parchment",
			ShowOnFront: "posts",
			Pages: []ContentInput{
				{Title: "About the Publication", Slug: "about", Status: StatusPublished, Blocks: []ContentBlock{{Type: "heading", Level: 2, Text: "Independent Systems Journalism"}, {Type: "paragraph", Text: "Published from a single zero-dependency static binary."}}},
				{Title: "Contact & Tips", Slug: "contact", Status: StatusPublished, Blocks: []ContentBlock{{Type: "paragraph", Text: "Reach our editorial desk securely."}}},
			},
			Posts: []ContentInput{
				{Title: "Why Zero-Dependency Binaries Endure", Slug: "why-zero-dep-binaries-endure", Status: StatusPublished, Sticky: &stickyTrue, Blocks: []ContentBlock{{Type: "paragraph", Text: "Fewer moving parts yield multi-year operational calm."}}},
				{Title: "Designing Strict-CSP Block Themes", Slug: "designing-strict-csp-block-themes", Status: StatusPublished, Blocks: []ContentBlock{{Type: "paragraph", Text: "External compiled theme.json stylesheets eliminate inline style hazards."}}},
			},
			PrimaryLinks: [][2]string{{"Home", "/"}, {"About", "/pages/about"}, {"Contact", "/pages/contact"}},
		},
		{
			Slug:        "company-handbook",
			Title:       "Company Landing & Engineering Blog",
			Description: "Static Welcome homepage + dedicated Dispatches blog index page, Services overview, and structured navigation.",
			PaletteSlug: "default-daylight",
			ShowOnFront: "page",
			FrontSlug:   "welcome",
			PostsSlug:   "blog",
			Pages: []ContentInput{
				{Title: "Welcome", Slug: "welcome", Status: StatusPublished, Blocks: []ContentBlock{{Type: "heading", Level: 2, Text: "Built for High-Reliability Teams"}, {Type: "callout", Tone: "info", Text: "Sub-millisecond Go concurrency meets native WordPress editorial ergonomics."}}},
				{Title: "Services & Architecture", Slug: "services", Status: StatusPublished, Blocks: []ContentBlock{{Type: "paragraph", Text: "End-to-end systems engineering and edge delivery."}}},
				{Title: "Engineering Blog", Slug: "blog", Status: StatusPublished, Blocks: []ContentBlock{{Type: "paragraph", Text: "Latest engineering notes."}}},
			},
			Posts: []ContentInput{
				{Title: "Announcing Our Sovereign Publishing Stack", Slug: "announcing-sovereign-publishing-stack", Status: StatusPublished, Blocks: []ContentBlock{{Type: "paragraph", Text: "Zero npm packages, zero CGo, 100% standard library Go."}}},
			},
			PrimaryLinks: [][2]string{{"Welcome", "/"}, {"Services", "/pages/services"}, {"Blog", "/pages/blog"}},
		},
		{
			Slug:        "minimal-portfolio",
			Title:       "Minimal Studio & Case Studies",
			Description: "Dark-mode Midnight Ink aesthetic with Work, Bio, and Now pages plus curated studio notes.",
			PaletteSlug: "midnight-ink",
			ShowOnFront: "page",
			FrontSlug:   "work",
			PostsSlug:   "notes",
			Pages: []ContentInput{
				{Title: "Selected Work", Slug: "work", Status: StatusPublished, Blocks: []ContentBlock{{Type: "heading", Level: 2, Text: "Selected Systems & Interfaces"}, {Type: "paragraph", Text: "Crafted for speed, clarity, and accessibility."}}},
				{Title: "Now", Slug: "now", Status: StatusPublished, Blocks: []ContentBlock{{Type: "paragraph", Text: "Currently focused on zero-dependency full-stack Go primitives."}}},
				{Title: "Studio Notes", Slug: "notes", Status: StatusPublished, Blocks: []ContentBlock{{Type: "paragraph", Text: "Field notes and benchmarks."}}},
			},
			Posts: []ContentInput{
				{Title: "Notes on Mechanical Sympathy", Slug: "notes-on-mechanical-sympathy", Status: StatusPublished, Blocks: []ContentBlock{{Type: "paragraph", Text: "Contiguous value layouts keep tail latencies predictable."}}},
			},
			PrimaryLinks: [][2]string{{"Work", "/"}, {"Now", "/pages/now"}, {"Notes", "/pages/notes"}},
		},
	}
}

// ApplyStarterContentPack idempotently seeds pages, posts, navigation menus, colorways, and Reading settings from a StarterContentPack.
func (p *Panel) ApplyStarterContentPack(ctx context.Context, pr *Principal, packSlug string, dryRun bool) (StarterContentApplyReport, error) {
	if err := p.checkCapability(ctx, pr, "appearance.starter_content", "appearance", "edit_theme_options"); err != nil {
		return StarterContentApplyReport{}, err
	}
	want := Slugify(packSlug)
	var chosen *StarterContentPack
	for _, pk := range DefaultStarterContentPacks() {
		if pk.Slug == want {
			cp := pk
			chosen = &cp
			break
		}
	}
	if chosen == nil {
		return StarterContentApplyReport{}, fmt.Errorf("%w: unknown starter content pack %q", ErrNotFound, packSlug)
	}

	tid := effectiveTenantID(pr, true)
	rep := StarterContentApplyReport{PackSlug: chosen.Slug, DryRun: dryRun}

	existingPages := make(map[string]string)
	for _, pg := range p.ListContent(tid, "page", "", "") {
		existingPages[Slugify(pg.Slug)] = pg.ID
	}
	existingPosts := make(map[string]string)
	for _, pt := range p.ListContent(tid, "post", "", "") {
		existingPosts[Slugify(pt.Slug)] = pt.ID
	}

	for _, pgIn := range chosen.Pages {
		if existingPages[Slugify(pgIn.Slug)] != "" {
			rep.SkippedExists++
			continue
		}
		if dryRun {
			rep.PagesCreated++
			continue
		}
		saved, err := p.SaveContent(ctx, pr, "page", "", pgIn)
		if err != nil {
			return rep, err
		}
		existingPages[Slugify(saved.Slug)] = saved.ID
		rep.PagesCreated++
	}

	for _, ptIn := range chosen.Posts {
		if existingPosts[Slugify(ptIn.Slug)] != "" {
			rep.SkippedExists++
			continue
		}
		if dryRun {
			rep.PostsCreated++
			continue
		}
		if _, err := p.SaveContent(ctx, pr, "post", "", ptIn); err != nil {
			return rep, err
		}
		rep.PostsCreated++
	}

	if dryRun {
		rep.MenusUpdated = 1
		return rep, nil
	}

	var menuItems []MenuItem
	for idx, lnk := range chosen.PrimaryLinks {
		menuItems = append(menuItems, MenuItem{
			ID:    fmt.Sprintf("sc_mi_%d", idx+1),
			Label: lnk[0],
			URL:   lnk[1],
			Type:  "custom",
		})
	}
	if len(menuItems) > 0 {
		if _, err := p.SaveMenu(ctx, pr, "primary", chosen.Title+" Menu", menuItems); err == nil {
			rep.MenusUpdated = 1
		}
	}

	if chosen.PaletteSlug != "" {
		active := p.ActiveThemeForTenant(tid)
		_, _ = p.ApplyColorPaletteVariation(ctx, pr, active.ID, chosen.PaletteSlug)
	}

	if p.PrincipalHasCapability(pr, "manage_options") {
		rd := p.GetReadingSettings(tid)
		rd.ShowOnFront = chosen.ShowOnFront
		if chosen.ShowOnFront == "page" {
			rd.PageOnFront = chosen.FrontSlug
			rd.PageForPosts = chosen.PostsSlug
		}
		_, _ = p.SaveReadingSettings(ctx, pr, rd)
	}

	_ = p.recordAudit(ctx, pr, "appearance.starter_content.applied", "appearance", chosen.Slug,
		fmt.Sprintf("Applied Starter Content pack %q (+%d pages, +%d posts)", chosen.Title, rep.PagesCreated, rep.PostsCreated), nil)
	return rep, nil
}

// ============================================================================
// V36 WP-CLI Subcommands: `wp term`, `wp role`, `wp cap`, `wp starter-content`
// ============================================================================

func (p *Panel) runV36CLICommand(ctx context.Context, pr *Principal, tid, format string, pos []string, flags map[string]string, stdout, stderr io.Writer) (int, bool) {
	if len(pos) == 0 {
		return 0, false
	}

	switch pos[0] {
	case "term":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected term <list|get|create|update|delete> <taxonomy> ...")
			return 2, true
		}
		switch pos[1] {
		case "list":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: term list requires <taxonomy>")
				return 2, true
			}
			tax := Slugify(pos[2])
			if tax == "post-tag" {
				tax = "tag"
			}
			terms := p.ListTerms(tid, tax)
			counts := p.CountTermUsage(tid)
			if format == "ids" {
				ids := make([]string, 0, len(terms))
				for _, t := range terms {
					ids = append(ids, t.ID)
				}
				fmt.Fprintln(stdout, strings.Join(ids, " "))
				return 0, true
			}
			if format == "count" {
				fmt.Fprintln(stdout, len(terms))
				return 0, true
			}
			rows := make([][]string, 0, len(terms))
			for _, t := range terms {
				rows = append(rows, []string{t.ID, t.Name, t.Slug, t.Description, t.ParentID, strconv.Itoa(counts[t.ID])})
			}
			writeCLIRows(stdout, format, []string{"term_id", "name", "slug", "description", "parent", "count"}, rows, terms)
			return 0, true

		case "get":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: term get requires <taxonomy> <id-or-slug>")
				return 2, true
			}
			tax := Slugify(pos[2])
			if tax == "post-tag" {
				tax = "tag"
			}
			want := pos[3]
			for _, tm := range p.ListTerms(tid, tax) {
				if tm.ID == want || tm.Slug == Slugify(want) {
					writeCLIRows(stdout, format, []string{"term_id", "name", "slug", "taxonomy", "parent"}, [][]string{
						{tm.ID, tm.Name, tm.Slug, tm.Taxonomy, tm.ParentID},
					}, tm)
					return 0, true
				}
			}
			fmt.Fprintf(stderr, "Error: Term %s doesn't exist.\n", want)
			return 1, true

		case "create":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: term create requires <taxonomy> <name>")
				return 2, true
			}
			tax := Slugify(pos[2])
			if tax == "post-tag" {
				tax = "tag"
			}
			created, err := p.CreateTerm(ctx, pr, tax, pos[3], flags["slug"], flags["parent"], flags["description"])
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			if flags["porcelain"] == "true" {
				fmt.Fprintln(stdout, created.ID)
			} else if format == "json" {
				writeCLIRows(stdout, "json", nil, nil, created)
			} else {
				fmt.Fprintf(stdout, "Success: Created %s %s.\n", tax, created.ID)
			}
			return 0, true

		case "update":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: term update requires <taxonomy> <id>")
				return 2, true
			}
			tax := Slugify(pos[2])
			if tax == "post-tag" {
				tax = "tag"
			}
			var found *Term
			for _, tm := range p.ListTerms(tid, tax) {
				if tm.ID == pos[3] || tm.Slug == Slugify(pos[3]) {
					cp := tm
					found = &cp
					break
				}
			}
			if found == nil {
				fmt.Fprintf(stderr, "Error: Term %s not found.\n", pos[3])
				return 1, true
			}
			name := firstNonEmpty(flags["name"], found.Name)
			slug := firstNonEmpty(flags["slug"], found.Slug)
			par := found.ParentID
			if pv, has := flags["parent"]; has {
				par = pv
			}
			desc := found.Description
			if dv, has := flags["description"]; has {
				desc = dv
			}
			updated, err := p.UpdateTerm(ctx, pr, found.ID, name, slug, par, desc)
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Term %s updated.\n", updated.ID)
			return 0, true

		case "delete":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: term delete requires <taxonomy> <id>")
				return 2, true
			}
			tax := Slugify(pos[2])
			if tax == "post-tag" {
				tax = "tag"
			}
			targetID := pos[3]
			for _, tm := range p.ListTerms(tid, tax) {
				if tm.ID == pos[3] || tm.Slug == Slugify(pos[3]) {
					targetID = tm.ID
					break
				}
			}
			if err := p.DeleteTerm(ctx, pr, targetID); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Deleted %s %s.\n", tax, targetID)
			return 0, true
		}
		fmt.Fprintf(stderr, "Error: unsupported term subcommand %q\n", pos[1])
		return 2, true

	case "role":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected role <list|create|delete|exists>")
			return 2, true
		}
		switch pos[1] {
		case "list":
			roles := p.ListRoles(tid)
			if format == "ids" {
				ids := make([]string, 0, len(roles))
				for _, r := range roles {
					ids = append(ids, r.Slug)
				}
				fmt.Fprintln(stdout, strings.Join(ids, " "))
				return 0, true
			}
			rows := make([][]string, 0, len(roles))
			for _, r := range roles {
				rows = append(rows, []string{r.Title, r.Slug})
			}
			writeCLIRows(stdout, format, []string{"name", "role"}, rows, roles)
			return 0, true

		case "exists":
			if len(pos) < 3 {
				return 2, true
			}
			rm := p.effectiveRoleMap(tid)
			if _, ok := rm[Slugify(pos[2])]; ok {
				fmt.Fprintf(stdout, "Success: Role with ID '%s' exists.\n", Slugify(pos[2]))
				return 0, true
			}
			return 1, true

		case "create":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: role create requires <role-key> <role-name> [--clone=<role>]")
				return 2, true
			}
			var caps []string
			if cloneFrom := Slugify(flags["clone"]); cloneFrom != "" {
				if src, ok := p.effectiveRoleMap(tid)[cloneFrom]; ok {
					caps = slices.Clone(src.Capabilities)
				}
			}
			saved, err := p.SaveRole(ctx, pr, RoleSpec{
				Slug:         pos[2],
				Title:        pos[3],
				Capabilities: caps,
			})
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Role with key '%s' created.\n", saved.Slug)
			return 0, true

		case "delete":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: role delete requires <role-key>")
				return 2, true
			}
			if err := p.DeleteRole(ctx, pr, pos[2]); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Role with key '%s' deleted.\n", Slugify(pos[2]))
			return 0, true
		}
		fmt.Fprintf(stderr, "Error: unsupported role subcommand %q\n", pos[1])
		return 2, true

	case "cap":
		if len(pos) < 3 {
			fmt.Fprintln(stderr, "Error: expected cap <list|add|remove> <role> [<cap>...]")
			return 2, true
		}
		roleKey := Slugify(pos[2])
		rm := p.effectiveRoleMap(tid)
		curRole, exists := rm[roleKey]
		if !exists {
			fmt.Fprintf(stderr, "Error: '%s' role not found.\n", roleKey)
			return 1, true
		}
		switch pos[1] {
		case "list":
			rows := make([][]string, 0, len(curRole.Capabilities))
			for _, c := range curRole.Capabilities {
				rows = append(rows, []string{c})
			}
			writeCLIRows(stdout, format, []string{"name"}, rows, curRole.Capabilities)
			return 0, true

		case "add":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: cap add requires <role> <cap>...")
				return 2, true
			}
			next := slices.Clone(curRole.Capabilities)
			added := 0
			for _, rawC := range pos[3:] {
				c := strings.TrimSpace(rawC)
				if c != "" && !slices.Contains(next, c) {
					next = append(next, c)
					added++
				}
			}
			curRole.Capabilities = next
			if _, err := p.SaveRole(ctx, pr, curRole); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Added %d capability(s) to '%s' role.\n", added, roleKey)
			return 0, true

		case "remove":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: cap remove requires <role> <cap>...")
				return 2, true
			}
			removeSet := make(map[string]bool)
			for _, rawC := range pos[3:] {
				removeSet[strings.TrimSpace(rawC)] = true
			}
			var next []string
			removed := 0
			for _, c := range curRole.Capabilities {
				if removeSet[c] {
					removed++
					continue
				}
				next = append(next, c)
			}
			curRole.Capabilities = next
			if _, err := p.SaveRole(ctx, pr, curRole); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Removed %d capability(s) from '%s' role.\n", removed, roleKey)
			return 0, true
		}
		fmt.Fprintf(stderr, "Error: unsupported cap subcommand %q\n", pos[1])
		return 2, true

	case "starter-content":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected starter-content <list|apply>")
			return 2, true
		}
		switch pos[1] {
		case "list":
			packs := DefaultStarterContentPacks()
			rows := make([][]string, 0, len(packs))
			for _, pk := range packs {
				rows = append(rows, []string{pk.Slug, pk.Title, pk.ShowOnFront, pk.PaletteSlug})
			}
			writeCLIRows(stdout, format, []string{"slug", "title", "show_on_front", "palette"}, rows, packs)
			return 0, true
		case "apply":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: starter-content apply requires <pack-slug> [--dry-run]")
				return 2, true
			}
			rep, err := p.ApplyStarterContentPack(ctx, pr, pos[2], flags["dry-run"] == "true")
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			if format == "json" {
				writeCLIRows(stdout, "json", nil, nil, rep)
			} else {
				fmt.Fprintf(stdout, "Success: Applied starter-content pack '%s' (+%d pages, +%d posts).\n", rep.PackSlug, rep.PagesCreated, rep.PostsCreated)
			}
			return 0, true
		}
	}
	return 0, false
}
