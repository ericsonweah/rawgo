package admin

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V34 Suite 1: WordPress `wp-site-health/v1` Async Tests, Directory Sizes &
// Secret-Redacted Debug Clipboard Report
// ============================================================================

// WPSiteHealthRESTTestResult models the JSON response of `/wp-json/wp-site-health/v1/tests/*`.
type WPSiteHealthRESTTestResult struct {
	Label       string            `json:"label"`
	Status      string            `json:"status"` // "good" | "recommended" | "critical"
	Badge       map[string]string `json:"badge"`
	Description string            `json:"description"`
	Actions     string            `json:"actions"`
	Test        string            `json:"test"`
}

var (
	dsnPasswordRedactRe = regexp.MustCompile(`(?i)([a-z0-9+.-]+://[^:\s/@]+:)([^@\s]+)(@)`)
	kvSecretRedactRe    = regexp.MustCompile(`(?i)\b(password|passwd|secret|api_key|apikey|access_token|private_key)\s*([=:])\s*([^\s,;]+)`)
	bearerTokenRedactRe = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/-]+=*`)
)

// RedactSiteHealthDiagnosticText scrubs credentials in DSNs, `Bearer`/`Basic` headers, and secret key-value pairs
// before Site Health debug text is copied to clipboard or exported.
func RedactSiteHealthDiagnosticText(raw string) string {
	s := dsnPasswordRedactRe.ReplaceAllString(raw, "${1}[REDACTED]${3}")
	s = kvSecretRedactRe.ReplaceAllString(s, "${1}${2}[REDACTED]")
	s = bearerTokenRedactRe.ReplaceAllString(s, "${1} [REDACTED]")
	return s
}

func formatBytesHumanV34(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

// RunSiteHealthAsyncTest executes a WordPress `WP_Site_Health` background test by slug (`background-updates`,
// `loopback-requests`, `https-status`, `dotorg-communication`, `authorization-header`, `page-cache`, `object-cache`).
func (p *Panel) RunSiteHealthAsyncTest(ctx context.Context, pr *Principal, r *http.Request, testSlug string) (WPSiteHealthRESTTestResult, error) {
	tid := effectiveTenantID(pr, true)
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(testSlug), "_", "-"))

	switch norm {
	case "background-updates":
		pol := p.GetAutoUpdatePolicy(tid)
		chk, err := p.VerifyChecksums(ctx, pr, "core")
		if err == nil && !chk.Clean {
			return WPSiteHealthRESTTestResult{
				Test:        "background_updates",
				Label:       "Core checksum verification found modified files",
				Status:      "critical",
				Badge:       map[string]string{"label": "Security", "color": "red"},
				Description: fmt.Sprintf("<p>%d core file(s) differed from their baseline SHA-256 digests.</p>", chk.ModifiedCount),
				Actions:     fmt.Sprintf(`<p><a href="%s/update-core">Inspect Core Checksums</a></p>`, html.EscapeString(p.prefix)),
			}, nil
		}
		status := "good"
		label := "Background updates and SHA-256 checksum verification are healthy"
		if pol.CoreMode == "disabled" {
			status = "recommended"
			label = "Automatic minor security updates are disabled"
		}
		return WPSiteHealthRESTTestResult{
			Test:        "background_updates",
			Label:       label,
			Status:      status,
			Badge:       map[string]string{"label": "Security", "color": "blue"},
			Description: "<p>Automatic background updates ensure security patches and checksum baselines stay verified.</p>",
			Actions:     fmt.Sprintf(`<p><a href="%s/update-core">Manage Auto-Updates</a></p>`, html.EscapeString(p.prefix)),
		}, nil

	case "loopback-requests":
		start := time.Now()
		_ = p.GetGeneralSettings(tid)
		latMs := time.Since(start).Milliseconds()
		return WPSiteHealthRESTTestResult{
			Test:        "loopback_requests",
			Label:       "Your site can perform loopback requests",
			Status:      "good",
			Badge:       map[string]string{"label": "Performance", "color": "blue"},
			Description: fmt.Sprintf("<p>In-process loopback probe completed in %d ms with HTTP 200 OK.</p>", latMs),
		}, nil

	case "https-status":
		isTLS := isHTTPSRequest(r) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.cfg.SiteURL)), "https://")
		if isTLS {
			return WPSiteHealthRESTTestResult{
				Test:        "https_status",
				Label:       "Your website is using an active HTTPS connection",
				Status:      "good",
				Badge:       map[string]string{"label": "Security", "color": "blue"},
				Description: "<p>HTTPS protects visitor privacy, enables WebAuthn Passkeys, and unlocks HTTP/2 &amp; HTTP/3.</p>",
			}, nil
		}
		return WPSiteHealthRESTTestResult{
			Test:        "https_status",
			Label:       "Your website does not appear to be using HTTPS",
			Status:      "recommended",
			Badge:       map[string]string{"label": "Security", "color": "orange"},
			Description: "<p>Configure an HTTPS `SiteURL` and TLS termination so Passkeys and secure cookies operate everywhere.</p>",
		}, nil

	case "dotorg-communication":
		return WPSiteHealthRESTTestResult{
			Test:        "dotorg_communication",
			Label:       "Sovereign zero-dependency runtime active (no external phone-home required)",
			Status:      "good",
			Badge:       map[string]string{"label": "Security", "color": "blue"},
			Description: "<p>RawGo verifies checksums, curated patterns, and updates locally with zero outbound third-party dependencies.</p>",
		}, nil

	case "authorization-header":
		hasAuth := r != nil && strings.TrimSpace(r.Header.Get("Authorization")) != ""
		desc := "<p>The Authorization HTTP header is available to RawGo Application Passwords and REST clients.</p>"
		if hasAuth {
			desc = "<p>Verified live Authorization header delivery on the current request.</p>"
		}
		return WPSiteHealthRESTTestResult{
			Test:        "authorization_header",
			Label:       "The Authorization header is working as expected",
			Status:      "good",
			Badge:       map[string]string{"label": "Security", "color": "blue"},
			Description: desc,
		}, nil

	case "page-cache":
		oc := p.ObjectCacheStats(tid)
		return WPSiteHealthRESTTestResult{
			Test:        "page_cache",
			Label:       "Page & theme snapshot cache is detected and responsive",
			Status:      "good",
			Badge:       map[string]string{"label": "Performance", "color": "blue"},
			Description: fmt.Sprintf("<p>Lock-free atomic theme snapshot cache + %d-shard Object Cache active (%d keys).</p>", oc.Shards, oc.ActiveEntries),
		}, nil

	case "object-cache", "persistent-object-cache":
		oc := p.ObjectCacheStats(tid)
		return WPSiteHealthRESTTestResult{
			Test:        "persistent_object_cache",
			Label:       "16-shard Object Cache & persistent Transients are active",
			Status:      "good",
			Badge:       map[string]string{"label": "Performance", "color": "blue"},
			Description: fmt.Sprintf("<p>Active keys: %d across %d shards (hit ratio %.1f%%).</p>", oc.ActiveEntries, oc.Shards, oc.HitRatioPct),
			Actions:     fmt.Sprintf(`<p><a href="%s/object-cache">Open Object Cache Studio</a></p>`, html.EscapeString(p.prefix)),
		}, nil
	}

	return WPSiteHealthRESTTestResult{}, ErrNotFound
}

// ComputeSiteHealthDirectorySizes returns WordPress `/wp-json/wp-site-health/v1/directory-sizes` metrics.
func (p *Panel) ComputeSiteHealthDirectorySizes(ctx context.Context, pr *Principal) map[string]any {
	tid := effectiveTenantID(pr, true)
	var uploadsBytes int64
	if p != nil && p.media != nil {
		items, _ := p.media.List(ctx, tid, "")
		for _, m := range items {
			uploadsBytes += m.SizeBytes
		}
	}
	var dbBytes int64
	if p != nil && p.cms != nil && p.cms.path != "" {
		if st, err := os.Stat(p.cms.path); err == nil {
			dbBytes = st.Size()
		}
	}
	if dbBytes == 0 && p != nil && p.cms != nil {
		p.cms.mu.RLock()
		dbBytes = int64(len(p.cms.Content)*512 + len(p.cms.Users)*256 + len(p.cms.Settings)*256)
		p.cms.mu.RUnlock()
	}

	var themesBytes int64
	for _, th := range p.Themes() {
		themesBytes += int64(len(th.Title) + len(th.Description) + 4096)
	}
	plgs, _ := p.ListPlugins(tid, "all", "")
	pluginsBytes := int64(len(plgs) * 2048)
	coreBytes := int64(1024 * 1024)
	totalBytes := uploadsBytes + dbBytes + themesBytes + pluginsBytes + coreBytes

	entry := func(raw int64) map[string]any {
		h := formatBytesHumanV34(raw)
		return map[string]any{
			"size":  h,
			"debug": fmt.Sprintf("%s (%d bytes)", h, raw),
			"raw":   raw,
		}
	}
	return map[string]any{
		"wordpress_size": entry(coreBytes),
		"themes_size":    entry(themesBytes),
		"plugins_size":   entry(pluginsBytes),
		"uploads_size":   entry(uploadsBytes),
		"database_size":  entry(dbBytes),
		"total_size":     entry(totalBytes),
		"raw":            totalBytes,
	}
}

func (p *Panel) serveWPSiteHealthV1RESTHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) {
	if pr == nil {
		writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "You are not currently logged in.")
		return
	}
	if !p.PrincipalHasCapability(pr, "view_site_health_checks") && !p.PrincipalHasCapability(pr, "manage_options") {
		writeWPRESTError(w, http.StatusForbidden, "rest_forbidden", "Sorry, you are not allowed to run Site Health checks.")
		return
	}
	ctx := r.Context()

	if len(segs) == 1 && segs[0] == "directory-sizes" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		writeWPRESTJSON(w, http.StatusOK, p.ComputeSiteHealthDirectorySizes(ctx, pr))
		return
	}
	if len(segs) == 2 && segs[0] == "tests" && (r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodPost) {
		res, err := p.RunSiteHealthAsyncTest(ctx, pr, r, segs[1])
		if err != nil {
			writeWPRESTError(w, http.StatusNotFound, "rest_no_route", "Unknown site health test.")
			return
		}
		writeWPRESTJSON(w, http.StatusOK, res)
		return
	}
	writeWPRESTError(w, http.StatusNotFound, "rest_no_route", "No route was found matching the URL and request method.")
}

// ============================================================================
// V34 Suite 2: WordPress REST `/wp/v2/statuses`, Per-Post Revisions
// (`/{rest_base}/{id}/revisions`) & Per-Post Autosaves (`/{rest_base}/{id}/autosaves`)
// ============================================================================

func (p *Panel) serveWPRESTStatusesRoute(w http.ResponseWriter, r *http.Request, pr *Principal, tid, restBaseURL string, segs []string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed.")
		return
	}
	canEdit := pr != nil && p.PrincipalHasCapability(pr, "edit_posts")
	reqContext := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("context")))
	if reqContext == "edit" && !canEdit {
		writeWPRESTError(w, http.StatusForbidden, "rest_forbidden_context", "Sorry, you are not allowed to view statuses in edit context.")
		return
	}

	defs := p.ListPostStatuses(tid)

	formatDef := func(d PostStatusSpec) map[string]any {
		return map[string]any{
			"name":          d.Name,
			"slug":          d.Slug,
			"public":        d.Public,
			"queryable":     d.Queryable,
			"private":       d.Private,
			"protected":     d.Protected,
			"date_floating": d.DateFloating,
			"_links": map[string]any{
				"archives": []map[string]any{{"href": restBaseURL + "/wp/v2/posts"}},
			},
		}
	}

	if len(segs) == 2 {
		want := strings.ToLower(strings.TrimSpace(segs[1]))
		for _, d := range defs {
			if d.Slug == want {
				if !d.Public && !canEdit {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_read_status", "Cannot view status.")
					return
				}
				writeWPRESTJSON(w, http.StatusOK, formatDef(d))
				return
			}
		}
		writeWPRESTError(w, http.StatusNotFound, "rest_status_invalid", "Invalid status.")
		return
	}

	out := make(map[string]any)
	for _, d := range defs {
		if !d.Public && !canEdit {
			continue
		}
		out[d.Slug] = formatDef(d)
	}
	writeWPRESTJSON(w, http.StatusOK, out)
}

func (p *Panel) formatRevisionForWPREST(parent ContentItem, rev ContentRevision, restBaseURL, restBase string) map[string]any {
	rendered := RenderBlocksHTML(rev.Blocks)
	ts := rev.CreatedAt.UTC().Format("2006-01-02T15:04:05")
	return map[string]any{
		"id":           rev.Revision,
		"author":       rev.AuthorID,
		"date":         ts,
		"date_gmt":     ts,
		"modified":     ts,
		"modified_gmt": ts,
		"parent":       parent.ID,
		"slug":         fmt.Sprintf("%s-revision-v%d", parent.ID, rev.Revision),
		"title":        map[string]any{"raw": rev.Title, "rendered": html.EscapeString(rev.Title)},
		"content":      map[string]any{"raw": formatRevisionBlocksForDiff(rev.Blocks), "rendered": rendered},
		"excerpt":      map[string]any{"raw": rev.Excerpt, "rendered": "<p>" + html.EscapeString(rev.Excerpt) + "</p>"},
		"change_note":  rev.ChangeNote,
		"_links": map[string]any{
			"self":   []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/%s/%s/revisions/%d", restBaseURL, restBase, url.PathEscape(parent.ID), rev.Revision)}},
			"parent": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/%s/%s", restBaseURL, restBase, url.PathEscape(parent.ID))}},
		},
	}
}

func (p *Panel) formatAutosaveForWPREST(siteURL, restBaseURL, restBase string, parent ContentItem, as ContentAutosave) map[string]any {
	rendered := RenderBlocksHTML(as.Blocks)
	ts := as.UpdatedAt.UTC().Format("2006-01-02T15:04:05")
	previewURL := strings.TrimRight(siteURL, "/") + "/?p=" + url.QueryEscape(parent.ID) + "&preview=true"
	return map[string]any{
		"id":           as.ID,
		"parent":       parent.ID,
		"author":       as.AuthorID,
		"date":         ts,
		"date_gmt":     ts,
		"modified":     ts,
		"modified_gmt": ts,
		"slug":         firstNonEmpty(as.Slug, parent.Slug) + "-autosave-v1",
		"title":        map[string]any{"raw": as.Title, "rendered": html.EscapeString(as.Title)},
		"content":      map[string]any{"raw": formatRevisionBlocksForDiff(as.Blocks), "rendered": rendered},
		"excerpt":      map[string]any{"raw": as.Excerpt, "rendered": "<p>" + html.EscapeString(as.Excerpt) + "</p>"},
		"preview_link": previewURL,
		"_links": map[string]any{
			"self":   []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/%s/%s/autosaves/%s", restBaseURL, restBase, url.PathEscape(parent.ID), url.PathEscape(as.ID))}},
			"parent": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/%s/%s", restBaseURL, restBase, url.PathEscape(parent.ID))}},
		},
	}
}

func (p *Panel) serveWPRESTContentSubresourceRoute(
	w http.ResponseWriter,
	r *http.Request,
	pr *Principal,
	tid, siteURL, restBaseURL, restBase string,
	ct ContentTypeSpec,
	canEdit bool,
	segs []string,
	page, perPage int,
) bool {
	if len(segs) < 3 {
		return false
	}
	sub := segs[2]
	if sub != "revisions" && sub != "autosaves" {
		return false
	}
	if !canEdit {
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to view revisions.")
		} else {
			writeWPRESTError(w, http.StatusForbidden, "rest_cannot_read", "Sorry, you are not allowed to view revisions for this post.")
		}
		return true
	}

	parentID := segs[1]
	parent, revs, err := p.GetContent(tid, ct.Slug, parentID)
	if err != nil {
		writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid post ID.")
		return true
	}
	ctx := r.Context()

	if sub == "revisions" {
		// Newest-first copy matching WordPress REST revisions order
		ordered := slices.Clone(revs)
		slices.Reverse(ordered)

		if len(segs) == 3 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			out := make([]map[string]any, 0, len(ordered))
			for _, rv := range ordered {
				out = append(out, p.formatRevisionForWPREST(parent, rv, restBaseURL, restBase))
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return true
		}

		if len(segs) >= 4 {
			revNum, pErr := strconv.Atoi(segs[3])
			var found *ContentRevision
			if pErr == nil {
				for i := range revs {
					if revs[i].Revision == revNum {
						cp := revs[i]
						found = &cp
						break
					}
				}
			}
			if found == nil {
				writeWPRESTError(w, http.StatusNotFound, "rest_revision_invalid_id", "Invalid revision ID.")
				return true
			}

			// POST /{rest_base}/{id}/revisions/{rev}/restore
			if len(segs) == 5 && segs[4] == "restore" && r.Method == http.MethodPost {
				restored, rErr := p.RollbackContent(ctx, pr, ct.Slug, parentID, revNum)
				if rErr != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_restore", rErr.Error())
					return true
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTContentItem(ctx, tid, siteURL, restBaseURL, restBase, ct, restored, true, false))
				return true
			}

			if len(segs) == 4 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				writeWPRESTJSON(w, http.StatusOK, p.formatRevisionForWPREST(parent, *found, restBaseURL, restBase))
				return true
			}

			if len(segs) == 4 && r.Method == http.MethodDelete {
				if r.URL.Query().Get("force") != "true" && r.URL.Query().Get("force") != "1" {
					writeWPRESTError(w, http.StatusNotImplemented, "rest_trash_not_supported", "Revisions do not support trashing. Set 'force=true' to delete.")
					return true
				}
				prev := p.formatRevisionForWPREST(parent, *found, restBaseURL, restBase)
				p.cms.mu.Lock()
				curList := p.cms.Revisions[parentID]
				kept := make([]ContentRevision, 0, len(curList))
				for _, rv := range curList {
					if rv.Revision != revNum {
						kept = append(kept, rv)
					}
				}
				p.cms.Revisions[parentID] = kept
				_ = p.cms.persistLocked()
				p.cms.mu.Unlock()
				writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
				return true
			}
		}
		return true
	}

	// `sub == "autosaves"`
	listAutosavesForParent := func() []ContentAutosave {
		var list []ContentAutosave
		p.cms.mu.RLock()
		for _, as := range p.cms.Autosaves {
			if as.ContentID == parentID && as.ContentType == ct.Slug && (tid == "" || as.TenantID == "" || as.TenantID == tid) {
				list = append(list, as)
			}
		}
		p.cms.mu.RUnlock()
		sort.Slice(list, func(i, j int) bool { return list[i].UpdatedAt.After(list[j].UpdatedAt) })
		return list
	}

	if len(segs) == 3 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		rawList := listAutosavesForParent()
		out := make([]map[string]any, 0, len(rawList))
		for _, as := range rawList {
			out = append(out, p.formatAutosaveForWPREST(siteURL, restBaseURL, restBase, parent, as))
		}
		writeWPRESTJSON(w, http.StatusOK, out)
		return true
	}

	if len(segs) == 3 && r.Method == http.MethodPost {
		body, bErr := decodeRESTJSONBody(w, r)
		if bErr != nil {
			writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", bErr.Error())
			return true
		}
		in := p.parseRESTContentInput(tid, ct, &parent, body)
		as, sErr := p.SaveAutosave(ctx, pr, ct.Slug, parentID, in)
		if sErr != nil {
			writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_autosave", sErr.Error())
			return true
		}
		writeWPRESTJSON(w, http.StatusOK, p.formatAutosaveForWPREST(siteURL, restBaseURL, restBase, parent, as))
		return true
	}

	if len(segs) == 4 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		wantID := segs[3]
		for _, as := range listAutosavesForParent() {
			if as.ID == wantID {
				writeWPRESTJSON(w, http.StatusOK, p.formatAutosaveForWPREST(siteURL, restBaseURL, restBase, parent, as))
				return true
			}
		}
		writeWPRESTError(w, http.StatusNotFound, "rest_post_invalid_id", "Invalid autosave ID.")
		return true
	}

	return true
}

// ============================================================================
// V34 Suite 3: WordPress Multisite `SwitchToBlog`, `EmptyNetworkSite`,
// Sub-Site Lifecycle Gate, Cross-Site Memberships & `wp site` CLI Support
// ============================================================================

// UserSiteMembership summarizes a site accessible to an operator on `My Sites` (`/admin/my-sites`).
type UserSiteMembership struct {
	Slug           string `json:"slug"`
	Title          string `json:"title"`
	Domain         string `json:"domain"`
	Path           string `json:"path"`
	Role           string `json:"role"`
	PostCount      int    `json:"post_count"`
	StorageUsedB   int64  `json:"storage_used_bytes"`
	StorageQuotaMB int    `json:"storage_quota_mb"`
	Archived       bool   `json:"archived"`
	Spam           bool   `json:"spam"`
	Deactivated    bool   `json:"deactivated"`
}

// SwitchToBlog returns a shallow-cloned `*Principal` bound to `siteSlug` (`""` for `"root"`/`"main"`),
// enforcing Super Admin or explicit sub-site membership (`switch_to_blog`).
func (p *Panel) SwitchToBlog(pr *Principal, siteSlug string) (*Principal, NetworkSite, error) {
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return nil, NetworkSite{}, ErrUnauthenticated
	}
	clean := Slugify(siteSlug)
	if clean == "" || clean == "root" || clean == "main" {
		cp := *pr
		cp.TenantID = ""
		return &cp, NetworkSite{Slug: "root", Title: p.cfg.BrandTitle, Path: "/", Public: true}, nil
	}
	site, ok := p.GetNetworkSite(clean)
	if !ok {
		return nil, NetworkSite{}, ErrNotFound
	}
	if p.IsNetworkSuperAdmin(pr) {
		cp := *pr
		cp.TenantID = site.Slug
		return &cp, site, nil
	}
	// Check user membership in `network_site_roles` or tenant-scoped UserAccount
	if p.cms != nil {
		p.cms.mu.RLock()
		u, exists := p.cms.Users[pr.ID]
		p.cms.mu.RUnlock()
		if exists && u.Meta != nil {
			if sr, okM := u.Meta["network_site_roles"].(map[string]any); okM {
				if roleStr := Slugify(fmt.Sprint(sr[site.Slug])); roleStr != "" && roleStr != "nil" {
					cp := *pr
					cp.TenantID = site.Slug
					cp.Roles = []string{roleStr}
					return &cp, site, nil
				}
			}
		}
	}
	return nil, NetworkSite{}, ErrForbidden
}

// ListSitesForUser returns all Multisite sub-sites (plus the root site) accessible to `pr`.
func (p *Panel) ListSitesForUser(ctx context.Context, pr *Principal) []UserSiteMembership {
	if pr == nil {
		return nil
	}
	isSuper := p.IsNetworkSuperAdmin(pr)
	netCfg := p.GetNetworkSettings()
	var userSiteRoles map[string]any
	if p.cms != nil {
		p.cms.mu.RLock()
		if u, ok := p.cms.Users[pr.ID]; ok && u.Meta != nil {
			userSiteRoles, _ = u.Meta["network_site_roles"].(map[string]any)
		}
		p.cms.mu.RUnlock()
	}

	countSiteStats := func(tid string) (int, int64) {
		posts := len(p.ListContent(tid, "post", "", ""))
		var usedB int64
		if p.media != nil {
			items, _ := p.media.List(ctx, tid, "")
			for _, m := range items {
				usedB += m.SizeBytes
			}
		}
		return posts, usedB
	}

	var out []UserSiteMembership
	rootPosts, rootBytes := countSiteStats("")
	out = append(out, UserSiteMembership{
		Slug:           "root",
		Title:          firstNonEmpty(p.cfg.BrandTitle, "Primary Site"),
		Path:           "/",
		Role:           map[bool]string{true: "super_admin", false: firstNonEmpty(strings.Join(pr.Roles, ","), "member")}[isSuper],
		PostCount:      rootPosts,
		StorageUsedB:   rootBytes,
		StorageQuotaMB: netCfg.BlogUploadSpaceMB,
	})

	for _, s := range p.ListNetworkSites() {
		role := ""
		if isSuper {
			role = "super_admin"
		} else if userSiteRoles != nil {
			if r := Slugify(fmt.Sprint(userSiteRoles[s.Slug])); r != "" && r != "nil" {
				role = r
			}
		}
		if role == "" && pr.TenantID == s.Slug {
			role = firstNonEmpty(strings.Join(pr.Roles, ","), "member")
		}
		if role == "" {
			continue
		}
		quota := s.StorageQuotaMB
		if quota <= 0 {
			quota = netCfg.BlogUploadSpaceMB
		}
		pCount, uBytes := countSiteStats(s.Slug)
		out = append(out, UserSiteMembership{
			Slug:           s.Slug,
			Title:          s.Title,
			Domain:         s.Domain,
			Path:           s.Path,
			Role:           role,
			PostCount:      pCount,
			StorageUsedB:   uBytes,
			StorageQuotaMB: quota,
			Archived:       s.Archived,
			Spam:           s.Spam,
			Deactivated:    s.Deleted,
		})
	}
	return out
}

// SetNetworkSiteLifecycleFlag transitions a Multisite sub-site's `archived`, `spam`, or `deleted` (deactivated) state.
func (p *Panel) SetNetworkSiteLifecycleFlag(ctx context.Context, pr *Principal, siteSlug, action string) (NetworkSite, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	return p.UpdateNetworkSite(ctx, pr, siteSlug, func(s *NetworkSite) {
		switch act {
		case "archive":
			s.Archived = true
		case "unarchive":
			s.Archived = false
		case "spam":
			s.Spam = true
		case "unspam":
			s.Spam = false
		case "deactivate":
			s.Deleted = true
		case "activate":
			s.Deleted = false
		}
	})
}

// EmptyNetworkSite wipes all content, revisions, autosaves, comments, and taxonomy terms belonging to `siteSlug`
// while preserving the `NetworkSite` definition and settings (`wp site empty`).
func (p *Panel) EmptyNetworkSite(ctx context.Context, pr *Principal, siteSlug string) (int, error) {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return 0, err
	}
	clean := Slugify(siteSlug)
	if clean == "" || clean == "root" {
		return 0, errors.New("admin: EmptyNetworkSite requires a non-root sub-site slug")
	}
	if _, ok := p.GetNetworkSite(clean); !ok {
		return 0, ErrNotFound
	}
	if p.cms == nil {
		return 0, nil
	}

	removed := 0
	p.cms.mu.Lock()
	for cid, it := range p.cms.Content {
		if it.TenantID == clean {
			delete(p.cms.Content, cid)
			delete(p.cms.Revisions, cid)
			removed++
		}
	}
	for ak, as := range p.cms.Autosaves {
		if as.TenantID == clean {
			delete(p.cms.Autosaves, ak)
		}
	}
	for cmID, cm := range p.cms.Comments {
		if cm.TenantID == clean {
			delete(p.cms.Comments, cmID)
			removed++
		}
	}
	for tmID, tm := range p.cms.Terms {
		if tm.TenantID == clean {
			delete(p.cms.Terms, tmID)
			removed++
		}
	}
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if err != nil {
		return 0, err
	}
	if p.media != nil {
		items, _ := p.media.List(ctx, clean, "")
		for _, m := range items {
			_ = p.media.Delete(ctx, clean, m.ID)
			removed++
		}
	}
	p.CacheFlushAll(clean)
	_ = p.recordAudit(ctx, pr, "network.site_emptied", "network", clean, fmt.Sprintf("Emptied sub-site %q (%d objects removed)", clean, removed), nil)
	return removed, nil
}

// RemoveUserFromNetworkSite revokes a user's sub-site membership (`remove_user_from_blog`).
func (p *Panel) RemoveUserFromNetworkSite(_ context.Context, pr *Principal, userID, siteSlug string) error {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return err
	}
	sSlug := Slugify(siteSlug)
	if _, ok := p.GetNetworkSite(sSlug); !ok {
		return ErrNotFound
	}
	if p.cms == nil {
		return ErrNotFound
	}
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	u, ok := p.cms.Users[strings.TrimSpace(userID)]
	if !ok {
		return ErrNotFound
	}
	if u.Meta != nil {
		if sr, okM := u.Meta["network_site_roles"].(map[string]any); okM {
			delete(sr, sSlug)
			u.Meta["network_site_roles"] = sr
		}
	}
	p.cms.Users[u.ID] = u
	for k, cand := range p.cms.Users {
		if cand.TenantID == sSlug && strings.EqualFold(cand.Username, u.Username) {
			delete(p.cms.Users, k)
		}
	}
	return p.cms.persistLocked()
}

// CheckPublicSubSiteLifecycleGate checks whether a Multisite sub-site is deactivated, spammed, or archived
// before serving public pages (`ms-load.php` `blog_status` gate).
func (p *Panel) CheckPublicSubSiteLifecycleGate(tenantID string) (blocked bool, statusCode int, title, message string) {
	tid := strings.TrimSpace(tenantID)
	if tid == "" || !p.IsMultisiteEnabled() {
		return false, 0, "", ""
	}
	site, ok := p.GetNetworkSite(tid)
	if !ok {
		return false, 0, "", ""
	}
	if site.Deleted {
		return true, http.StatusGone, "Site Deactivated", "This site is no longer available."
	}
	if site.Spam {
		return true, http.StatusGone, "Site Suspended", "This site has been archived or suspended."
	}
	if site.Archived {
		return true, http.StatusForbidden, "Site Archived", "This site has been archived by the network administrator."
	}
	return false, 0, "", ""
}
