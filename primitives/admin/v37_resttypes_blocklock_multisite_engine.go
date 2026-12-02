package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// ============================================================================
// V37 Suite 1: WordPress REST Post Types, Statuses, Comments & Application
// Passwords Full CRUD + `wp user` & `wp post-type` CLI
// ============================================================================

// PostStatusSpec models a custom or built-in WordPress post status exposed on `/wp/v2/statuses`.
type PostStatusSpec struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Public       bool   `json:"public"`
	Queryable    bool   `json:"queryable"`
	Private      bool   `json:"private"`
	Protected    bool   `json:"protected"`
	DateFloating bool   `json:"date_floating"`
}

// ContentTypesForTenant returns all global and tenant-scoped ContentTypeSpecs applicable to `tenantID`.
func (p *Panel) ContentTypesForTenant(tenantID string) []ContentTypeSpec {
	if p == nil {
		return nil
	}
	tid := strings.TrimSpace(tenantID)
	all := p.ContentTypes()
	out := make([]ContentTypeSpec, 0, len(all))
	for _, ct := range all {
		if ct.TenantID == "" || ct.TenantID == tid {
			out = append(out, ct)
		}
	}
	return out
}

// RegisterPostStatus registers a custom post status (e.g. `in-review`, `copy-ready`) discoverable via `/wp/v2/statuses`.
func (p *Panel) RegisterPostStatus(spec PostStatusSpec) error {
	slug := Slugify(spec.Slug)
	if slug == "" || strings.TrimSpace(spec.Name) == "" {
		return errors.New("admin: post status slug and name are required")
	}
	spec.Slug = slug
	p.mu.Lock()
	if p.v37PostStatuses == nil {
		p.v37PostStatuses = make(map[string]PostStatusSpec)
	}
	p.v37PostStatuses[slug] = spec
	p.mu.Unlock()
	return nil
}

// ListPostStatuses returns all built-in (`publish`, `future`, `draft`, `pending`, `private`, `trash`),
// CPT-declared `CustomStatuses`, and `RegisterPostStatus` definitions.
func (p *Panel) ListPostStatuses(tenantID string) []PostStatusSpec {
	defs := []PostStatusSpec{
		{Name: "Published", Slug: "publish", Public: true, Queryable: true},
		{Name: "Scheduled", Slug: "future", Protected: true},
		{Name: "Draft", Slug: "draft", Protected: true, DateFloating: true},
		{Name: "Pending", Slug: "pending", Protected: true, DateFloating: true},
		{Name: "Private", Slug: "private", Private: true},
		{Name: "Trash", Slug: "trash", Protected: true},
	}
	seen := make(map[string]bool, len(defs))
	for _, d := range defs {
		seen[d.Slug] = true
	}
	if p != nil {
		for _, ct := range p.ContentTypesForTenant(tenantID) {
			for _, cs := range ct.CustomStatuses {
				sl := Slugify(cs.Slug)
				if sl == "" || seen[sl] {
					continue
				}
				seen[sl] = true
				defs = append(defs, PostStatusSpec{
					Slug:      sl,
					Name:      firstNonEmpty(cs.Label, sl),
					Public:    cs.Public,
					Queryable: cs.Public,
					Protected: !cs.Public,
				})
			}
		}
		p.mu.RLock()
		var custom []PostStatusSpec
		for _, sp := range p.v37PostStatuses {
			if !seen[sp.Slug] {
				custom = append(custom, sp)
			}
		}
		p.mu.RUnlock()
		sort.Slice(custom, func(i, j int) bool { return custom[i].Slug < custom[j].Slug })
		defs = append(defs, custom...)
	}
	return defs
}

func (p *Panel) buildWPRESTPostTypeEntry(tenantID, restBaseURL, reqContext string, ct ContentTypeSpec) map[string]any {
	restBase := ct.Slug
	switch ct.Slug {
	case "post":
		restBase = "posts"
	case "page":
		restBase = "pages"
	default:
		if ct.RewriteSlug != "" {
			restBase = ct.RewriteSlug
		}
	}
	isPublic := boolPtrOrTrue(ct.Public)
	singular := firstNonEmpty(ct.SingularTitle, ct.Title, ct.Slug)
	tplLock, _ := p.ResolveEffectiveTemplateLock(tenantID, ct.Slug, nil, nil)
	taxes := ct.Taxonomies
	if taxes == nil {
		taxes = []string{}
	}

	entry := map[string]any{
		"name":           ct.Title,
		"slug":           ct.Slug,
		"description":    ct.Description,
		"hierarchical":   ct.Hierarchical,
		"has_archive":    ct.HasArchive,
		"rest_base":      restBase,
		"rest_namespace": "wp/v2",
		"taxonomies":     taxes,
		"icon":           firstNonEmpty(ct.MenuIcon, "dashicons-admin-post"),
		"_links": map[string]any{
			"collection": []map[string]any{{"href": restBaseURL + "/wp/v2/types"}},
			"wp:items":   []map[string]any{{"href": restBaseURL + "/wp/v2/" + url.PathEscape(restBase)}},
		},
	}
	if tplLock != "" {
		entry["template_lock"] = tplLock
	} else {
		entry["template_lock"] = false
	}

	if reqContext == "edit" {
		capBase := firstNonEmpty(Slugify(ct.CapabilityType), ct.Slug)
		switch capBase {
		case "page":
			entry["capabilities"] = map[string]string{
				"edit_post":          "edit_pages",
				"read_post":          "read",
				"delete_post":        "delete_pages",
				"edit_posts":         "edit_pages",
				"edit_others_posts":  "edit_others_pages",
				"publish_posts":      "publish_pages",
				"read_private_posts": "read_private_pages",
				"create_posts":       "edit_pages",
			}
		default:
			entry["capabilities"] = map[string]string{
				"edit_post":          "edit_posts",
				"read_post":          "read",
				"delete_post":        "delete_posts",
				"edit_posts":         "edit_posts",
				"edit_others_posts":  "edit_others_posts",
				"publish_posts":      "publish_posts",
				"read_private_posts": "read_private_posts",
				"create_posts":       "edit_posts",
			}
		}
		entry["supports"] = map[string]bool{
			"title":           true,
			"editor":          ct.SupportsBlocks,
			"excerpt":         ct.SupportsExcerpt,
			"thumbnail":       ct.SupportsMedia,
			"comments":        ct.SupportsComments || ct.Slug == "post",
			"author":          boolPtrOrTrue(ct.SupportsAuthor),
			"revisions":       boolPtrOrTrue(ct.SupportsRevisions),
			"custom-fields":   true,
			"page-attributes": ct.Hierarchical,
		}
		entry["labels"] = map[string]string{
			"name":          ct.Title,
			"singular_name": singular,
			"add_new_item":  "Add New " + singular,
			"edit_item":     "Edit " + singular,
			"view_item":     "View " + singular,
			"search_items":  "Search " + ct.Title,
		}
		entry["viewable"] = isPublic
		entry["visibility"] = map[string]bool{
			"show_in_nav_menus": isPublic,
			"show_ui":           boolPtrOrTrue(ct.ShowInMenu),
		}
	}
	return entry
}

func (p *Panel) serveV37WPRESTTypesRoute(w http.ResponseWriter, r *http.Request, pr *Principal, tid, restBaseURL, reqContext string, segs []string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed.")
		return
	}
	canEditPosts := pr != nil && p.PrincipalHasCapability(pr, "edit_posts")
	canEditTheme := pr != nil && p.PrincipalHasCapability(pr, "edit_theme_options")
	if reqContext == "edit" && !canEditPosts && !canEditTheme {
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to edit posts in this post type.")
		} else {
			writeWPRESTError(w, http.StatusForbidden, "rest_forbidden_context", "Sorry, you are not allowed to edit posts in this post type.")
		}
		return
	}

	out := make(map[string]any)
	for _, ct := range p.ContentTypesForTenant(tid) {
		if ct.ShowInREST != nil && !*ct.ShowInREST {
			continue
		}
		if !boolPtrOrTrue(ct.Public) && !canEditPosts {
			continue
		}
		out[ct.Slug] = p.buildWPRESTPostTypeEntry(tid, restBaseURL, reqContext, ct)
	}

	// Built-in WordPress attachment + FSE post types (`attachment`, `wp_block`, `wp_template`, `wp_template_part`, `wp_navigation`)
	type builtinTypeDef struct {
		Slug         string
		Name         string
		Singular     string
		RestBase     string
		Viewable     bool
		Hierarchical bool
		ReqThemeCap  bool
	}
	builtins := []builtinTypeDef{
		{Slug: "attachment", Name: "Media", Singular: "Media", RestBase: "media", Viewable: true},
		{Slug: "wp_block", Name: "Patterns", Singular: "Pattern", RestBase: "blocks", Viewable: false},
		{Slug: "wp_template", Name: "Templates", Singular: "Template", RestBase: "templates", Viewable: false, ReqThemeCap: true},
		{Slug: "wp_template_part", Name: "Template Parts", Singular: "Template Part", RestBase: "template-parts", Viewable: false, ReqThemeCap: true},
		{Slug: "wp_navigation", Name: "Navigation Menus", Singular: "Navigation Menu", RestBase: "navigation", Viewable: false, ReqThemeCap: true},
	}
	for _, b := range builtins {
		if _, already := out[b.Slug]; already {
			continue
		}
		if !b.Viewable {
			if b.ReqThemeCap && !canEditTheme && !canEditPosts {
				continue
			}
			if !b.ReqThemeCap && !canEditPosts {
				continue
			}
		}
		entry := map[string]any{
			"name":           b.Name,
			"slug":           b.Slug,
			"description":    "",
			"hierarchical":   b.Hierarchical,
			"has_archive":    false,
			"rest_base":      b.RestBase,
			"rest_namespace": "wp/v2",
			"taxonomies":     []string{},
			"template_lock":  false,
			"_links": map[string]any{
				"collection": []map[string]any{{"href": restBaseURL + "/wp/v2/types"}},
				"wp:items":   []map[string]any{{"href": restBaseURL + "/wp/v2/" + b.RestBase}},
			},
		}
		if reqContext == "edit" {
			reqCap := "edit_posts"
			if b.ReqThemeCap {
				reqCap = "edit_theme_options"
			} else if b.Slug == "attachment" {
				reqCap = "upload_files"
			}
			entry["viewable"] = b.Viewable
			entry["capabilities"] = map[string]string{
				"edit_post":   reqCap,
				"read_post":   "read",
				"delete_post": reqCap,
				"edit_posts":  reqCap,
			}
			entry["supports"] = map[string]bool{
				"title":  true,
				"editor": b.Slug != "attachment",
				"author": b.Slug == "attachment",
			}
			entry["labels"] = map[string]string{
				"name":          b.Name,
				"singular_name": b.Singular,
			}
			entry["visibility"] = map[string]bool{
				"show_in_nav_menus": false,
				"show_ui":           true,
			}
		}
		out[b.Slug] = entry
	}

	if len(segs) == 2 {
		want := strings.TrimSpace(segs[1])
		if entry, ok := out[want]; ok {
			writeWPRESTJSON(w, http.StatusOK, entry)
			return
		}
		// Distinguish hidden internal type (`403`) vs nonexistent (`404`)
		for _, b := range builtins {
			if b.Slug == want {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_read_type", "Cannot view post type.")
				return
			}
		}
		writeWPRESTError(w, http.StatusNotFound, "rest_type_invalid", "Invalid post type.")
		return
	}
	writeWPRESTJSON(w, http.StatusOK, out)
}

func (p *Panel) serveV37WPRESTCommentsRoute(
	w http.ResponseWriter,
	r *http.Request,
	pr *Principal,
	tid, siteURL, restBaseURL, reqContext string,
	segs []string,
	page, perPage int,
) {
	ctx := r.Context()
	canMod := pr != nil && p.PrincipalHasCapability(pr, "moderate_comments")
	if reqContext == "edit" && !canMod {
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to edit comments.")
		} else {
			writeWPRESTError(w, http.StatusForbidden, "rest_forbidden_context", "Sorry, you are not allowed to edit comments.")
		}
		return
	}

	// Collection: `/wp/v2/comments`
	if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		stFlt := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
		switch stFlt {
		case "", "approve":
			stFlt = "approved"
		case "hold":
			stFlt = "pending"
		}
		if stFlt != "approved" && !canMod {
			writeWPRESTError(w, http.StatusForbidden, "rest_forbidden_param", "Status parameter requires moderation capability.")
			return
		}
		emailFlt := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("author_email")))
		if emailFlt != "" && !canMod {
			writeWPRESTError(w, http.StatusForbidden, "rest_forbidden_param", "author_email parameter requires moderation capability.")
			return
		}
		parentFlt := strings.TrimSpace(r.URL.Query().Get("parent"))
		typeFlt := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))

		qStatus := stFlt
		if qStatus == "all" {
			qStatus = ""
		}
		res := p.QueryComments(pr, CommentQuery{
			TenantID:  tid,
			Status:    qStatus,
			ContentID: strings.TrimSpace(r.URL.Query().Get("post")),
			Search:    strings.TrimSpace(r.URL.Query().Get("search")),
			Page:      1,
			PerPage:   1000,
		})
		items := res.Items
		if strings.EqualFold(r.URL.Query().Get("order"), "asc") {
			slices.Reverse(items)
		}
		out := make([]map[string]any, 0, len(items))
		for _, cm := range items {
			if parentFlt != "" {
				if (parentFlt == "0" && cm.ParentID != "") || (parentFlt != "0" && cm.ParentID != parentFlt) {
					continue
				}
			}
			if typeFlt != "" {
				cmType := "comment"
				if cm.Meta != nil && strOrEmpty(cm.Meta["comment_type"]) != "" {
					cmType = strings.ToLower(strOrEmpty(cm.Meta["comment_type"]))
				}
				if cmType != typeFlt {
					continue
				}
			}
			if emailFlt != "" && !strings.EqualFold(cm.AuthorEmail, emailFlt) {
				continue
			}
			out = append(out, p.formatWPRESTComment(siteURL, restBaseURL, cm, canMod && reqContext == "edit"))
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
		contentStr, _ := extractRESTStringOrRendered(body["content"])
		clientIP := r.RemoteAddr
		if host, _, ipErr := net.SplitHostPort(r.RemoteAddr); ipErr == nil && host != "" {
			clientIP = host
		}
		cIn := CommentInput{
			ContentID:     strings.TrimSpace(fmt.Sprint(body["post"])),
			ParentID:      strOrEmpty(body["parent"]),
			AuthorName:    strOrEmpty(body["author_name"]),
			AuthorEmail:   strOrEmpty(body["author_email"]),
			AuthorURL:     strOrEmpty(body["author_url"]),
			Body:          contentStr,
			HoneypotValue: strOrEmpty(body["_hp_comment_url"]),
			AuthorIP:      clientIP,
			UserAgent:     r.Header.Get("User-Agent"),
		}
		if cIn.ParentID == "0" {
			cIn.ParentID = ""
		}
		if pr != nil && pr.ID != "" {
			cIn.AuthorID = pr.ID
			if cIn.AuthorName == "" {
				cIn.AuthorName = firstNonEmpty(pr.Name, pr.ID)
			}
			if cIn.AuthorEmail == "" {
				cIn.AuthorEmail = pr.Email
			}
		}
		created, err := p.SubmitComment(ctx, tid, cIn)
		if err != nil {
			if errors.Is(err, ErrUnauthenticated) {
				writeWPRESTError(w, http.StatusUnauthorized, "rest_comment_login_required", err.Error())
			} else if errors.Is(err, ErrForbidden) {
				writeWPRESTError(w, http.StatusForbidden, "rest_comment_closed", err.Error())
			} else {
				writeWPRESTError(w, http.StatusBadRequest, "rest_comment_invalid_data", err.Error())
			}
			return
		}
		// Moderators may explicitly override the initial status (`approve`/`approved`, `hold`/`pending`, `spam`, `trash`) and set meta
		if canMod {
			if stRaw := strings.ToLower(strOrEmpty(body["status"])); stRaw != "" {
				switch stRaw {
				case "approve", "approved":
					created, _ = p.ModerateComment(ctx, pr, created.ID, "approved")
				case "hold", "pending":
					created, _ = p.ModerateComment(ctx, pr, created.ID, "pending")
				case "spam", "trash":
					created, _ = p.ModerateComment(ctx, pr, created.ID, stRaw)
				}
			}
			if metaMap, ok := body["meta"].(map[string]any); ok && len(metaMap) > 0 {
				sanMeta, stCode, restCode, mErr := p.ValidateRESTMetaInput(ctx, pr, tid, "comment", "", created.ID, metaMap)
				if mErr != nil {
					writeWPRESTError(w, stCode, restCode, mErr.Error())
					return
				}
				_, _ = p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "comment", ObjectID: created.ID, TenantID: tid}, Record(sanMeta))
			}
		}
		writeWPRESTJSON(w, http.StatusCreated, p.formatWPRESTComment(siteURL, restBaseURL, created, canMod))
		return
	}

	// Single item: `/wp/v2/comments/{id}`
	if len(segs) == 2 {
		cid := segs[1]
		p.cms.mu.RLock()
		cm, exists := p.cms.Comments[cid]
		p.cms.mu.RUnlock()
		if !exists || (tid != "" && cm.TenantID != "" && cm.TenantID != tid) {
			writeWPRESTError(w, http.StatusNotFound, "rest_comment_invalid_id", "Invalid comment ID.")
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if cm.Status != "approved" && !canMod {
				if pr == nil {
					writeWPRESTError(w, http.StatusUnauthorized, "rest_cannot_read", "Sorry, you are not allowed to read this comment.")
				} else {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_read", "Sorry, you are not allowed to read this comment.")
				}
				return
			}
			writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTComment(siteURL, restBaseURL, cm, canMod && reqContext == "edit"))
			return
		}
		if !canMod {
			if pr == nil {
				writeWPRESTError(w, http.StatusUnauthorized, "rest_cannot_edit", "Sorry, you are not allowed to edit this comment.")
			} else {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_edit", "Sorry, you are not allowed to moderate comments.")
			}
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			var sanCmtMeta map[string]any
			if metaMap, ok := body["meta"].(map[string]any); ok && len(metaMap) > 0 {
				var stCode int
				var restCode string
				sanCmtMeta, stCode, restCode, err = p.ValidateRESTMetaInput(ctx, pr, tid, "comment", "", cid, metaMap)
				if err != nil {
					writeWPRESTError(w, stCode, restCode, err.Error())
					return
				}
			}
			if stRaw := strings.ToLower(strOrEmpty(body["status"])); stRaw != "" {
				switch stRaw {
				case "approve":
					stRaw = "approved"
				case "hold":
					stRaw = "pending"
				}
				if _, mErr := p.ModerateComment(ctx, pr, cid, stRaw); mErr != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_comment_invalid_status", mErr.Error())
					return
				}
			}
			nextName := cm.AuthorName
			nextEmail := cm.AuthorEmail
			nextURL := cm.AuthorURL
			nextBody := cm.Body
			hasContentEdit := false
			if v, ok := body["author_name"].(string); ok {
				nextName = v
				hasContentEdit = true
			}
			if v, ok := body["author_email"].(string); ok {
				nextEmail = v
				hasContentEdit = true
			}
			if v, ok := body["author_url"].(string); ok {
				nextURL = v
				hasContentEdit = true
			}
			if cBody, ok := extractRESTStringOrRendered(body["content"]); ok && cBody != "" {
				nextBody = cBody
				hasContentEdit = true
			}
			if hasContentEdit {
				if _, qErr := p.QuickUpdateComment(ctx, pr, cid, nextName, nextEmail, nextURL, nextBody); qErr != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_edit", qErr.Error())
					return
				}
			}
			if len(sanCmtMeta) > 0 {
				_, _ = p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "comment", ObjectID: cid, TenantID: tid}, Record(sanCmtMeta))
			}
			p.cms.mu.RLock()
			updated := p.cms.Comments[cid]
			p.cms.mu.RUnlock()
			writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTComment(siteURL, restBaseURL, updated, true))
			return
		}
		if r.Method == http.MethodDelete {
			force := r.URL.Query().Get("force") == "true" || r.URL.Query().Get("force") == "1"
			if !force {
				if cm.Status == "trash" {
					writeWPRESTError(w, http.StatusGone, "rest_already_trashed", "The comment has already been trashed.")
					return
				}
				trashed, mErr := p.ModerateComment(ctx, pr, cid, "trash")
				if mErr != nil {
					writeWPRESTError(w, http.StatusForbidden, "rest_cannot_trash", mErr.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTComment(siteURL, restBaseURL, trashed, true))
				return
			}
			prev := p.formatWPRESTComment(siteURL, restBaseURL, cm, true)
			if err := p.DeleteComment(ctx, pr, cid, true); err != nil {
				writeWPRESTError(w, http.StatusForbidden, "rest_cannot_delete", err.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
			return
		}
	}
	writeWPRESTError(w, http.StatusNotFound, "rest_no_route", "No route was found matching the URL and request method.")
}

func formatWPRESTApplicationPassword(restBaseURL, userID string, rec ApplicationPasswordRecord) map[string]any {
	var lastUsed any
	if rec.LastUsedAt != nil {
		lastUsed = rec.LastUsedAt.UTC().Format("2006-01-02T15:04:05")
	}
	var lastIP any
	if rec.LastIP != "" {
		lastIP = rec.LastIP
	}
	return map[string]any{
		"uuid":          rec.UUID,
		"app_id":        rec.AppID,
		"name":          rec.Name,
		"created":       rec.CreatedAt.UTC().Format("2006-01-02T15:04:05"),
		"created_at":    rec.CreatedAt,
		"last_used":     lastUsed,
		"last_used_at":  rec.LastUsedAt,
		"last_ip":       lastIP,
		"scopes":        rec.Scopes,
		"allowed_cidrs": rec.AllowedCIDRs,
		"expires_at":    rec.ExpiresAt,
		"_links": map[string]any{
			"self": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/users/%s/application-passwords/%s", restBaseURL, url.PathEscape(userID), url.PathEscape(rec.UUID))}},
		},
	}
}

// ============================================================================
// V37 Suite 2: WordPress Block Locking (`lock`), `contentOnly` / `insert` / `all`
// `templateLock` Enforcement & Synced Pattern Overrides (`core/pattern-overrides`)
// ============================================================================

// ErrBlockLockViolation is returned when an edit violates a block's `lock` or container `templateLock` policy.
var ErrBlockLockViolation = errors.New("admin: block lock policy violation")

// BlockLockSpec models Gutenberg block-level locking (`{"lock":{"move":true,"remove":true,"edit":false}}`).
type BlockLockSpec struct {
	Move   bool `json:"move,omitempty"`
	Remove bool `json:"remove,omitempty"`
	Edit   bool `json:"edit,omitempty"`
}

// ParseBlockLock extracts a BlockLockSpec from `blk.Attrs["lock"]` JSON or `lock_move`/`lock_remove`/`lock_edit` flags.
func ParseBlockLock(blk ContentBlock) BlockLockSpec {
	var spec BlockLockSpec
	if len(blk.Attrs) == 0 {
		return spec
	}
	if raw := strings.TrimSpace(blk.Attrs["lock"]); raw != "" {
		_ = json.Unmarshal([]byte(raw), &spec)
	}
	if blk.Attrs["lock_move"] == "true" || blk.Attrs["lock_move"] == "1" {
		spec.Move = true
	}
	if blk.Attrs["lock_remove"] == "true" || blk.Attrs["lock_remove"] == "1" {
		spec.Remove = true
	}
	if blk.Attrs["lock_edit"] == "true" || blk.Attrs["lock_edit"] == "1" {
		spec.Edit = true
	}
	return spec
}

// WithBlockLock returns a shallow copy of `blk` with `Attrs["lock"]` canonically encoded.
func WithBlockLock(blk ContentBlock, spec BlockLockSpec) ContentBlock {
	cp := blk
	attrs := make(map[string]string, len(blk.Attrs)+1)
	for k, v := range blk.Attrs {
		attrs[k] = v
	}
	if !spec.Move && !spec.Remove && !spec.Edit {
		delete(attrs, "lock")
		delete(attrs, "lock_move")
		delete(attrs, "lock_remove")
		delete(attrs, "lock_edit")
	} else {
		raw, _ := json.Marshal(spec)
		attrs["lock"] = string(raw)
	}
	cp.Attrs = attrs
	return cp
}

// PostTypeTemplateLockPolicy configures WordPress `templateLock` (`""`, `"contentOnly"`, `"insert"`, `"all"`)
// for a content type (`post`, `page`, or custom post type).
type PostTypeTemplateLockPolicy struct {
	TenantID         string    `json:"tenant_id,omitempty"`
	PostType         string    `json:"post_type"`
	TemplateLock     string    `json:"template_lock"`      // "" | "contentOnly" | "insert" | "all"
	EnforceForAdmins bool      `json:"enforce_for_admins"` // When true, even Administrators must clear policy before structural edits
	UpdatedAt        time.Time `json:"updated_at"`
}

func v37TemplateLockSettingsKey(tenantID string) string {
	return "__wp_v37_template_locks__:" + strings.TrimSpace(tenantID)
}

func normalizeTemplateLockMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "none", "false", "unlocked":
		return ""
	case "contentonly", "content_only", "content-only":
		return "contentOnly"
	case "insert":
		return "insert"
	case "all", "true":
		return "all"
	default:
		return ""
	}
}

// ListPostTypeTemplateLockPolicies returns persisted `PostTypeTemplateLockPolicy` records for `tenantID`.
func (p *Panel) ListPostTypeTemplateLockPolicies(tenantID string) map[string]PostTypeTemplateLockPolicy {
	out := make(map[string]PostTypeTemplateLockPolicy)
	if p == nil || p.cms == nil {
		return out
	}
	key := v37TemplateLockSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["policies_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

// GetPostTypeTemplateLockPolicy returns the persisted or `ContentTypeSpec`-declared `templateLock` policy for `(tenantID, postType)`.
func (p *Panel) GetPostTypeTemplateLockPolicy(tenantID, postType string) PostTypeTemplateLockPolicy {
	pt := Slugify(postType)
	policies := p.ListPostTypeTemplateLockPolicies(tenantID)
	if pol, ok := policies[pt]; ok {
		pol.TemplateLock = normalizeTemplateLockMode(pol.TemplateLock)
		return pol
	}
	if p != nil {
		for _, ct := range p.ContentTypesForTenant(tenantID) {
			if ct.Slug == pt && ct.TemplateLock != "" {
				return PostTypeTemplateLockPolicy{
					TenantID:     strings.TrimSpace(tenantID),
					PostType:     pt,
					TemplateLock: normalizeTemplateLockMode(ct.TemplateLock),
				}
			}
		}
	}
	return PostTypeTemplateLockPolicy{TenantID: strings.TrimSpace(tenantID), PostType: pt}
}

// SavePostTypeTemplateLockPolicy persists a `PostTypeTemplateLockPolicy` (requires `edit_theme_options` or `manage_options`).
func (p *Panel) SavePostTypeTemplateLockPolicy(ctx context.Context, pr *Principal, in PostTypeTemplateLockPolicy) (PostTypeTemplateLockPolicy, error) {
	if err := p.checkCapability(ctx, pr, "appearance.template_lock", "appearance", "edit_theme_options"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "appearance.template_lock", "appearance", "manage_options"); err2 != nil {
			return PostTypeTemplateLockPolicy{}, err2
		}
	}
	tid := effectiveTenantID(pr, true)
	pt := Slugify(in.PostType)
	if pt == "" {
		return PostTypeTemplateLockPolicy{}, errors.New("admin: post_type is required")
	}
	pol := PostTypeTemplateLockPolicy{
		TenantID:         tid,
		PostType:         pt,
		TemplateLock:     normalizeTemplateLockMode(in.TemplateLock),
		EnforceForAdmins: in.EnforceForAdmins,
		UpdatedAt:        time.Now().UTC(),
	}
	all := p.ListPostTypeTemplateLockPolicies(tid)
	if pol.TemplateLock == "" && !pol.EnforceForAdmins {
		delete(all, pt)
	} else {
		all[pt] = pol
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return PostTypeTemplateLockPolicy{}, err
	}
	if p.cms != nil {
		key := v37TemplateLockSettingsKey(tid)
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[key] = Record{"policies_json": string(raw)}
		pErr := p.cms.persistLocked()
		p.cms.mu.Unlock()
		if pErr != nil {
			return PostTypeTemplateLockPolicy{}, pErr
		}
	}
	_ = p.recordAudit(ctx, pr, "appearance.template_lock.saved", "appearance", pt, fmt.Sprintf("Set templateLock=%q (enforce_admins=%v) on %s", pol.TemplateLock, pol.EnforceForAdmins, pt), nil)
	return pol, nil
}

// ResolveEffectiveTemplateLock resolves the active `templateLock` mode and admin-enforcement flag
// across item-level `_wp_template_lock` fields and post-type policy.
func (p *Panel) ResolveEffectiveTemplateLock(tenantID, postType string, existingFields, incomingFields Record) (mode string, enforceForAdmins bool) {
	pol := p.GetPostTypeTemplateLockPolicy(tenantID, postType)
	mode = pol.TemplateLock
	enforceForAdmins = pol.EnforceForAdmins
	if existingFields != nil {
		if v := normalizeTemplateLockMode(strOrEmpty(existingFields["_wp_template_lock"])); v != "" {
			mode = v
		}
		if b, ok := existingFields["_wp_template_lock_strict"].(bool); ok && b {
			enforceForAdmins = true
		}
	}
	if incomingFields != nil && mode == "" {
		if v := normalizeTemplateLockMode(strOrEmpty(incomingFields["_wp_template_lock"])); v != "" {
			mode = v
		}
	}
	return mode, enforceForAdmins
}

// CanPrincipalBypassBlockLocks matches WordPress `canLockBlocks`: Administrators (`manage_options`)
// can add/remove block locks unless `enforceForAdmins` is enabled on the active policy.
func (p *Panel) CanPrincipalBypassBlockLocks(pr *Principal, enforceForAdmins bool) bool {
	if enforceForAdmins || pr == nil {
		return false
	}
	return pr.IsSuperAdmin || p.PrincipalHasCapability(pr, "manage_options")
}

// ValidateBlockLockTransition verifies that mutating `prevBlocks` -> `nextBlocks` honors:
//   - Per-block `lock.Remove` (locked blocks cannot be deleted or have their `lock` stripped)
//   - Per-block `lock.Move` (relative order of move-locked blocks cannot change)
//   - Per-block `lock.Edit` (content fields on edit-locked blocks cannot change)
//   - Container `templateLock`: `"all"` (no insert/remove/move), `"insert"` (no insert/remove),
//     `"contentOnly"` (no insert/remove/move/type/level changes; only content attributes editable).
func ValidateBlockLockTransition(prevBlocks, nextBlocks []ContentBlock, templateLock string, bypassLocks bool) error {
	if bypassLocks || len(prevBlocks) == 0 {
		return nil
	}
	mode := normalizeTemplateLockMode(templateLock)

	// 1. Container `templateLock` checks
	switch mode {
	case "all":
		if len(nextBlocks) != len(prevBlocks) {
			return fmt.Errorf("%w: templateLock=\"all\" forbids inserting or removing blocks (had %d, got %d)", ErrBlockLockViolation, len(prevBlocks), len(nextBlocks))
		}
		for i := range prevBlocks {
			if nextBlocks[i].Type != prevBlocks[i].Type || (prevBlocks[i].ID != "" && nextBlocks[i].ID != prevBlocks[i].ID) {
				return fmt.Errorf("%w: templateLock=\"all\" forbids moving or replacing block %q at index %d", ErrBlockLockViolation, prevBlocks[i].ID, i)
			}
		}
	case "insert":
		if len(nextBlocks) != len(prevBlocks) {
			return fmt.Errorf("%w: templateLock=\"insert\" forbids inserting or removing blocks (had %d, got %d)", ErrBlockLockViolation, len(prevBlocks), len(nextBlocks))
		}
		prevCounts := make(map[string]int, len(prevBlocks))
		for _, b := range prevBlocks {
			prevCounts[b.ID+"|"+b.Type]++
		}
		for _, b := range nextBlocks {
			k := b.ID + "|" + b.Type
			if prevCounts[k] <= 0 {
				return fmt.Errorf("%w: templateLock=\"insert\" forbids replacing or inserting block %q (%s)", ErrBlockLockViolation, b.ID, b.Type)
			}
			prevCounts[k]--
		}
	case "contentOnly":
		if len(nextBlocks) != len(prevBlocks) {
			return fmt.Errorf("%w: templateLock=\"contentOnly\" forbids inserting or removing blocks (had %d, got %d)", ErrBlockLockViolation, len(prevBlocks), len(nextBlocks))
		}
		for i := range prevBlocks {
			pb, nb := prevBlocks[i], nextBlocks[i]
			if nb.Type != pb.Type || (pb.ID != "" && nb.ID != pb.ID) {
				return fmt.Errorf("%w: templateLock=\"contentOnly\" forbids reordering or changing block type at index %d (%q -> %q)", ErrBlockLockViolation, i, pb.Type, nb.Type)
			}
			if pb.Type == "heading" && pb.Level > 0 && nb.Level != pb.Level {
				return fmt.Errorf("%w: templateLock=\"contentOnly\" forbids changing heading level on block %q (%d -> %d)", ErrBlockLockViolation, pb.ID, pb.Level, nb.Level)
			}
			if pb.Type == "list" && nb.Ordered != pb.Ordered {
				return fmt.Errorf("%w: templateLock=\"contentOnly\" forbids changing list ordering on block %q", ErrBlockLockViolation, pb.ID)
			}
			if pb.Attrs["section_style"] != nb.Attrs["section_style"] {
				return fmt.Errorf("%w: templateLock=\"contentOnly\" forbids changing section style on block %q", ErrBlockLockViolation, pb.ID)
			}
		}
	}

	// 2. Per-block `lock` (`remove`, `move`, `edit`) checks
	nextByID := make(map[string]int, len(nextBlocks))
	for idx, b := range nextBlocks {
		if b.ID != "" {
			nextByID[b.ID] = idx
		}
	}

	var prevMoveLockedIDs []string
	for _, pb := range prevBlocks {
		lk := ParseBlockLock(pb)
		if !lk.Remove && !lk.Move && !lk.Edit {
			continue
		}
		if pb.ID == "" {
			continue
		}
		nextIdx, stillPresent := nextByID[pb.ID]
		if lk.Remove && !stillPresent {
			return fmt.Errorf("%w: block %q (%s) is locked against removal (lock.remove=true)", ErrBlockLockViolation, pb.ID, pb.Type)
		}
		if stillPresent {
			nb := nextBlocks[nextIdx]
			nextLk := ParseBlockLock(nb)
			if (lk.Remove && !nextLk.Remove) || (lk.Move && !nextLk.Move) || (lk.Edit && !nextLk.Edit) {
				return fmt.Errorf("%w: cannot strip block lock attributes on %q without unlock capability", ErrBlockLockViolation, pb.ID)
			}
			if lk.Edit {
				if nb.Text != pb.Text || nb.URL != pb.URL || nb.Alt != pb.Alt || nb.Caption != pb.Caption || !slices.Equal(nb.Items, pb.Items) {
					return fmt.Errorf("%w: block %q is locked against content edits (lock.edit=true)", ErrBlockLockViolation, pb.ID)
				}
			}
			if lk.Move {
				prevMoveLockedIDs = append(prevMoveLockedIDs, pb.ID)
			}
		}
	}

	if len(prevMoveLockedIDs) > 0 {
		var nextMoveOrder []string
		moveSet := make(map[string]bool, len(prevMoveLockedIDs))
		for _, id := range prevMoveLockedIDs {
			moveSet[id] = true
		}
		for _, nb := range nextBlocks {
			if moveSet[nb.ID] {
				nextMoveOrder = append(nextMoveOrder, nb.ID)
			}
		}
		if !slices.Equal(prevMoveLockedIDs, nextMoveOrder) {
			return fmt.Errorf("%w: move-locked blocks cannot be reordered (lock.move=true)", ErrBlockLockViolation)
		}
		// Also reject shifting a move-locked block across unlocked siblings when block count is unchanged
		if len(prevBlocks) == len(nextBlocks) {
			for i, pb := range prevBlocks {
				if moveSet[pb.ID] && nextBlocks[i].ID != pb.ID {
					return fmt.Errorf("%w: block %q is locked at position %d (lock.move=true)", ErrBlockLockViolation, pb.ID, i)
				}
			}
		}
	}
	return nil
}

// DetachSyncedBlockInstance expands a `synced_block` ContentBlock (with its per-instance `core/pattern-overrides`
// applied) into standalone editable `ContentBlock`s with fresh block IDs and override bindings stripped.
func (p *Panel) DetachSyncedBlockInstance(tenantID string, blk ContentBlock) ([]ContentBlock, bool) {
	if blk.Type != "synced_block" || blk.Attrs == nil {
		return nil, false
	}
	ref := firstNonEmpty(blk.Attrs["ref"], blk.Attrs["slug"], blk.Attrs["id"])
	if ref == "" {
		return nil, false
	}
	sb, ok := p.GetSyncedBlock(tenantID, ref)
	if !ok {
		return nil, false
	}
	rawOv := firstNonEmpty(blk.Attrs["overrides_json"], blk.Attrs["overrides"], blk.Attrs["content"])
	overrides := DecodePatternOverridesToken(rawOv)
	expanded := ApplyPatternOverridesToBlocks(sb, overrides)
	fresh := cloneBlocksWithFreshIDs(expanded, true)
	for i := range fresh {
		if fresh[i].Attrs != nil {
			delete(fresh[i].Attrs, "override_key")
			delete(fresh[i].Attrs, "pattern_override")
			delete(fresh[i].Attrs, "content_only_override")
			delete(fresh[i].Attrs, "metadata_name")
			delete(fresh[i].Attrs, "metadata")
			if strings.Contains(fresh[i].Attrs["bindings"], "core/pattern-overrides") {
				delete(fresh[i].Attrs, "bindings")
			}
		}
	}
	return fresh, true
}

// ============================================================================
// V37 Suite 3: WordPress Multisite Domain Mapping, Per-Site Quotas/Allowlists,
// `/wp-json/wp/v2/sites` REST CRUD & `wp site` CLI
// ============================================================================

func normalizeDomainHostOnly(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	if slash := strings.IndexByte(s, '/'); slash >= 0 {
		s = s[:slash]
	}
	if h, _, err := net.SplitHostPort(s); err == nil && h != "" {
		s = h
	}
	return strings.Trim(s, ".")
}

func normalizeDomainAliasSlice(aliases []string, primaryDomain string) []string {
	prim := normalizeDomainHostOnly(primaryDomain)
	seen := make(map[string]bool)
	var out []string
	for _, raw := range aliases {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
			d := normalizeDomainHostOnly(part)
			if d != "" && d != prim && !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	sort.Strings(out)
	return out
}

// MultisiteRouteResolution describes how an incoming HTTP request maps to a Multisite sub-site.
type MultisiteRouteResolution struct {
	Matched           bool
	Site              NetworkSite
	EffectiveTenantID string
	SiteOrigin        string
	RelPath           string
	RedirectURL       string
	RedirectStatus    int
}

// ResolveMultisiteHTTPRequest resolves `r.Host` (custom domain & alias mapping) and subdirectory `Path`
// against registered Multisite `NetworkSite`s when `PublicSiteOptions.TenantID` is unset.
func (p *Panel) ResolveMultisiteHTTPRequest(r *http.Request, defaultSiteURL, rel string) MultisiteRouteResolution {
	res := MultisiteRouteResolution{
		SiteOrigin: defaultSiteURL,
		RelPath:    rel,
	}
	if p == nil || r == nil || !p.IsMultisiteEnabled() {
		return res
	}
	sites := p.ListNetworkSites()
	if len(sites) == 0 {
		return res
	}

	reqHost := normalizeDomainHostOnly(r.Host)
	defaultHost := normalizeDomainHostOnly(defaultSiteURL)
	scheme := "http"
	if strings.HasPrefix(strings.ToLower(defaultSiteURL), "https://") || r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}

	statusForMethod := func(m string) int {
		if m == http.MethodGet || m == http.MethodHead {
			return http.StatusMovedPermanently
		}
		return http.StatusPermanentRedirect
	}

	// 1. Exact custom domain or alias domain match (where site.Domain differs from defaultHost OR site.Path == "/")
	if reqHost != "" {
		for _, s := range sites {
			primDom := normalizeDomainHostOnly(s.Domain)
			isAlias := slices.Contains(s.DomainAliases, reqHost)
			isPrimaryCustom := primDom != "" && reqHost == primDom && (primDom != defaultHost || strings.Trim(s.Path, "/") == "")
			if !isPrimaryCustom && !isAlias {
				continue
			}
			sitePath := "/" + strings.Trim(s.Path, "/")
			if sitePath != "/" && rel != sitePath && !strings.HasPrefix(rel, sitePath+"/") {
				continue
			}
			trimmedRel := rel
			if sitePath != "/" {
				trimmedRel = strings.TrimPrefix(rel, sitePath)
				if trimmedRel == "" {
					trimmedRel = "/"
				}
			}
			canonicalOrigin := scheme + "://" + firstNonEmpty(primDom, reqHost)
			if sitePath != "/" {
				canonicalOrigin += sitePath
			}
			res.Matched = true
			res.Site = s
			res.EffectiveTenantID = s.Slug
			res.SiteOrigin = canonicalOrigin
			res.RelPath = trimmedRel
			if isAlias && s.CanonicalRedirect && primDom != "" && primDom != reqHost {
				target := canonicalOrigin
				if trimmedRel != "/" || strings.HasSuffix(r.URL.Path, "/") {
					if trimmedRel == "/" {
						target += "/"
					} else {
						target += trimmedRel
					}
				}
				if r.URL.RawQuery != "" {
					target += "?" + r.URL.RawQuery
				}
				res.RedirectURL = target
				res.RedirectStatus = statusForMethod(r.Method)
			}
			return res
		}
	}

	// 2. Subdirectory Multisite match (e.g. `/docs` or `/docs/...` on the primary network host)
	// Sort longest path prefix first so `/eng/mobile/` wins over `/eng/`.
	sort.Slice(sites, func(i, j int) bool { return len(sites[i].Path) > len(sites[j].Path) })
	for _, s := range sites {
		cleanPrefix := "/" + strings.Trim(s.Path, "/")
		if cleanPrefix == "/" {
			continue
		}
		primDom := normalizeDomainHostOnly(s.Domain)
		if reqHost != "" && primDom != "" && defaultHost != "" && primDom != defaultHost && reqHost != primDom {
			continue
		}
		if rel == cleanPrefix || strings.HasPrefix(rel, cleanPrefix+"/") {
			trimmedRel := strings.TrimPrefix(rel, cleanPrefix)
			if trimmedRel == "" {
				trimmedRel = "/"
			}
			base := strings.TrimRight(defaultSiteURL, "/")
			res.Matched = true
			res.Site = s
			res.EffectiveTenantID = s.Slug
			res.SiteOrigin = base + cleanPrefix
			res.RelPath = trimmedRel
			return res
		}
	}
	return res
}

// IsThemeAllowedForSite reports whether `themeID` is permitted on `tenantID` under Multisite:
//   - Root site (`tenantID == ""`) always allows all installed themes.
//   - Sub-sites allow themes present in `NetworkSettings.NetworkEnabledThemes` OR per-site `NetworkSite.AllowedThemes`
//     (and when both lists are empty, all installed themes are available by default).
func (p *Panel) IsThemeAllowedForSite(tenantID, themeID string) bool {
	tid := Slugify(tenantID)
	th := Slugify(themeID)
	if tid == "" || th == "" || p == nil {
		return true
	}
	st := p.loadPersistedNetworkState()
	site, isSub := st.Sites[tid]
	if !isSub {
		return len(st.Settings.NetworkEnabledThemes) == 0 || slices.Contains(st.Settings.NetworkEnabledThemes, th)
	}
	if len(st.Settings.NetworkEnabledThemes) == 0 && len(site.AllowedThemes) == 0 {
		return true
	}
	return slices.Contains(st.Settings.NetworkEnabledThemes, th) || slices.Contains(site.AllowedThemes, th)
}

// CheckSitePluginAllowed enforces per-site `NetworkSite.AllowedPlugins` when non-empty on a Multisite sub-site
// (Super Admins may always activate plugins across any site).
func (p *Panel) CheckSitePluginAllowed(pr *Principal, tenantID, pluginSlug string) error {
	tid := Slugify(tenantID)
	pl := Slugify(pluginSlug)
	if tid == "" || pl == "" || p == nil {
		return nil
	}
	if p.IsNetworkSuperAdmin(pr) {
		return nil
	}
	site, ok := p.GetNetworkSite(tid)
	if !ok || len(site.AllowedPlugins) == 0 {
		return nil
	}
	if slices.Contains(site.AllowedPlugins, pl) || p.IsPluginNetworkActive(pl) {
		return nil
	}
	return fmt.Errorf("%w: plugin %q is not enabled in site %q plugin allowlist", ErrForbidden, pl, tid)
}

func (p *Panel) formatWPRESTNetworkSite(ctx context.Context, restBaseURL string, s NetworkSite) map[string]any {
	netCfg := p.GetNetworkSettings()
	quotaMB := s.StorageQuotaMB
	if quotaMB <= 0 {
		quotaMB = netCfg.BlogUploadSpaceMB
	}
	maxKB := s.MaxUploadFileSizeKB
	if maxKB <= 0 {
		maxKB = netCfg.MaxUploadFileSizeKB
	}
	usedB := p.SiteStorageUsageBytes(ctx, s.Slug)
	aliases := s.DomainAliases
	if aliases == nil {
		aliases = []string{}
	}
	themes := s.AllowedThemes
	if themes == nil {
		themes = []string{}
	}
	plugins := s.AllowedPlugins
	if plugins == nil {
		plugins = []string{}
	}
	return map[string]any{
		"id":                      s.ID,
		"slug":                    s.Slug,
		"title":                   s.Title,
		"domain":                  s.Domain,
		"domain_aliases":          aliases,
		"canonical_redirect":      s.CanonicalRedirect,
		"path":                    s.Path,
		"url":                     "https://" + s.Domain + s.Path,
		"admin_email":             s.AdminEmail,
		"language":                s.Language,
		"public":                  s.Public,
		"archived":                s.Archived,
		"mature":                  s.Mature,
		"spam":                    s.Spam,
		"deleted":                 s.Deleted,
		"storage_quota_mb":        quotaMB,
		"max_upload_file_size_kb": maxKB,
		"storage_used_bytes":      usedB,
		"allowed_themes":          themes,
		"allowed_plugins":         plugins,
		"registered":              s.CreatedAt.UTC().Format(time.RFC3339),
		"last_updated":            s.UpdatedAt.UTC().Format(time.RFC3339),
		"_links": map[string]any{
			"self":       []map[string]any{{"href": restBaseURL + "/wp/v2/sites/" + url.PathEscape(s.Slug)}},
			"collection": []map[string]any{{"href": restBaseURL + "/wp/v2/sites"}},
		},
	}
}

func parseRESTStringSliceField(raw any) ([]string, bool) {
	if raw == nil {
		return nil, false
	}
	switch tv := raw.(type) {
	case []any:
		out := make([]string, 0, len(tv))
		for _, v := range tv {
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
				out = append(out, s)
			}
		}
		return out, true
	case []string:
		return slices.Clone(tv), true
	case string:
		if strings.TrimSpace(tv) == "" {
			return []string{}, true
		}
		return strings.Split(tv, ","), true
	}
	return nil, false
}

func (p *Panel) serveV37WPRESTSitesRoute(
	w http.ResponseWriter,
	r *http.Request,
	pr *Principal,
	restBaseURL string,
	segs []string,
	page, perPage int,
) {
	ctx := r.Context()
	if !p.IsNetworkSuperAdmin(pr) {
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you must be logged in as a Network Super Admin to manage sites.")
		} else {
			writeWPRESTError(w, http.StatusForbidden, "rest_cannot_manage_network", "Sorry, you are not allowed to manage sites on this network.")
		}
		return
	}

	if len(segs) == 1 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		searchQ := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
		statusFlt := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
		sites := p.ListNetworkSites()
		out := make([]map[string]any, 0, len(sites))
		for _, s := range sites {
			if statusFlt != "" {
				switch statusFlt {
				case "public":
					if !s.Public {
						continue
					}
				case "archived":
					if !s.Archived {
						continue
					}
				case "spam":
					if !s.Spam {
						continue
					}
				case "deleted", "deactivated":
					if !s.Deleted {
						continue
					}
				case "mature":
					if !s.Mature {
						continue
					}
				}
			}
			if searchQ != "" {
				hay := strings.ToLower(s.Slug + " " + s.Title + " " + s.Domain + " " + strings.Join(s.DomainAliases, " "))
				if !strings.Contains(hay, searchQ) {
					continue
				}
			}
			out = append(out, p.formatWPRESTNetworkSite(ctx, restBaseURL, s))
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
		aliases, _ := parseRESTStringSliceField(body["domain_aliases"])
		themes, _ := parseRESTStringSliceField(body["allowed_themes"])
		plugins, _ := parseRESTStringSliceField(body["allowed_plugins"])
		var pubPtr *bool
		if b, ok := body["public"].(bool); ok {
			pubPtr = &b
		}
		quotaMB, _ := strconv.Atoi(fmt.Sprint(body["storage_quota_mb"]))
		maxKB, _ := strconv.Atoi(fmt.Sprint(body["max_upload_file_size_kb"]))
		canRedir, _ := body["canonical_redirect"].(bool)
		mature, _ := body["mature"].(bool)

		created, cErr := p.CreateNetworkSite(ctx, pr, NetworkSiteInput{
			Slug:                strOrEmpty(body["slug"]),
			Title:               strOrEmpty(body["title"]),
			Domain:              strOrEmpty(body["domain"]),
			DomainAliases:       aliases,
			CanonicalRedirect:   canRedir,
			Path:                strOrEmpty(body["path"]),
			AdminEmail:          strOrEmpty(body["admin_email"]),
			Language:            strOrEmpty(body["language"]),
			Public:              pubPtr,
			Mature:              mature,
			StorageQuotaMB:      quotaMB,
			MaxUploadFileSizeKB: maxKB,
			AllowedThemes:       themes,
			AllowedPlugins:      plugins,
		})
		if cErr != nil {
			writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_create_site", cErr.Error())
			return
		}
		writeWPRESTJSON(w, http.StatusCreated, p.formatWPRESTNetworkSite(ctx, restBaseURL, created))
		return
	}

	if len(segs) == 2 {
		slug := Slugify(segs[1])
		existing, ok := p.GetNetworkSite(slug)
		if !ok {
			writeWPRESTError(w, http.StatusNotFound, "rest_site_invalid_id", "Invalid site ID.")
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTNetworkSite(ctx, restBaseURL, existing))
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			body, err := decodeRESTJSONBody(w, r)
			if err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
				return
			}
			updated, uErr := p.UpdateNetworkSite(ctx, pr, slug, func(s *NetworkSite) {
				if v := strings.TrimSpace(strOrEmpty(body["title"])); v != "" {
					s.Title = v
				}
				if v := normalizeDomainHostOnly(strOrEmpty(body["domain"])); v != "" {
					s.Domain = v
				}
				if aliases, hasA := parseRESTStringSliceField(body["domain_aliases"]); hasA {
					s.DomainAliases = normalizeDomainAliasSlice(aliases, s.Domain)
				}
				if b, ok := body["canonical_redirect"].(bool); ok {
					s.CanonicalRedirect = b
				}
				if v := strings.TrimSpace(strOrEmpty(body["path"])); v != "" {
					if !strings.HasPrefix(v, "/") {
						v = "/" + v
					}
					s.Path = v
				}
				if v := strings.TrimSpace(strOrEmpty(body["admin_email"])); v != "" {
					s.AdminEmail = v
				}
				if b, ok := body["public"].(bool); ok {
					s.Public = b
				}
				if b, ok := body["archived"].(bool); ok {
					s.Archived = b
				}
				if b, ok := body["mature"].(bool); ok {
					s.Mature = b
				}
				if b, ok := body["spam"].(bool); ok {
					s.Spam = b
				}
				if b, ok := body["deleted"].(bool); ok {
					s.Deleted = b
				}
				if _, hasQ := body["storage_quota_mb"]; hasQ {
					q, _ := strconv.Atoi(fmt.Sprint(body["storage_quota_mb"]))
					s.StorageQuotaMB = max(0, q)
				}
				if _, hasM := body["max_upload_file_size_kb"]; hasM {
					m, _ := strconv.Atoi(fmt.Sprint(body["max_upload_file_size_kb"]))
					s.MaxUploadFileSizeKB = max(0, m)
				}
				if themes, hasT := parseRESTStringSliceField(body["allowed_themes"]); hasT {
					s.AllowedThemes = uniqueNormalizedSlugs(themes)
				}
				if plugins, hasP := parseRESTStringSliceField(body["allowed_plugins"]); hasP {
					s.AllowedPlugins = uniqueNormalizedSlugs(plugins)
				}
			})
			if uErr != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_edit_site", uErr.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTNetworkSite(ctx, restBaseURL, updated))
			return
		}
		if r.Method == http.MethodDelete {
			force := r.URL.Query().Get("force") == "true" || r.URL.Query().Get("force") == "1"
			if !force {
				deact, dErr := p.SetNetworkSiteLifecycleFlag(ctx, pr, slug, "deactivate")
				if dErr != nil {
					writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_delete_site", dErr.Error())
					return
				}
				writeWPRESTJSON(w, http.StatusOK, p.formatWPRESTNetworkSite(ctx, restBaseURL, deact))
				return
			}
			prev := p.formatWPRESTNetworkSite(ctx, restBaseURL, existing)
			if err := p.DeleteNetworkSite(ctx, pr, slug); err != nil {
				writeWPRESTError(w, http.StatusBadRequest, "rest_cannot_delete_site", err.Error())
				return
			}
			writeWPRESTJSON(w, http.StatusOK, map[string]any{"deleted": true, "previous": prev})
			return
		}
	}
	writeWPRESTError(w, http.StatusNotFound, "rest_no_route", "No route was found matching the URL and request method.")
}

// ============================================================================
// V37 WP-CLI Subcommands (`wp post-type`, `wp user`, `wp site` enhancements)
// ============================================================================

func (p *Panel) resolveUserByIDLoginOrEmail(tid, ident string) (UserAccount, bool) {
	needle := strings.TrimSpace(ident)
	if needle == "" || p == nil || p.cms == nil {
		return UserAccount{}, false
	}
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	if u, ok := p.cms.Users[needle]; ok && (tid == "" || u.TenantID == "" || u.TenantID == tid) {
		return u.PublicView(), true
	}
	slugNeedle := Slugify(needle)
	for _, u := range p.cms.Users {
		if tid != "" && u.TenantID != "" && u.TenantID != tid {
			continue
		}
		if strings.EqualFold(u.Username, needle) || (slugNeedle != "" && strings.EqualFold(u.Username, slugNeedle)) || strings.EqualFold(u.Email, needle) {
			return u.PublicView(), true
		}
	}
	return UserAccount{}, false
}

func (p *Panel) runV37CLICommand(
	ctx context.Context,
	pr *Principal,
	tid, format string,
	pos []string,
	flags map[string]string,
	stdout, stderr io.Writer,
) (int, bool) {
	if len(pos) == 0 {
		return 0, false
	}

	switch pos[0] {
	case "post-type":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected post-type <list|get>")
			return 2, true
		}
		switch pos[1] {
		case "list":
			cts := p.ContentTypesForTenant(tid)
			rows := make([][]string, 0, len(cts))
			for _, ct := range cts {
				rows = append(rows, []string{
					ct.Slug,
					ct.Title,
					ct.Description,
					fmt.Sprint(ct.Hierarchical),
					fmt.Sprint(boolPtrOrTrue(ct.Public)),
				})
			}
			writeCLIRows(stdout, format, []string{"name", "label", "description", "hierarchical", "public"}, rows, cts)
			return 0, true
		case "get":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: post-type get requires <slug>")
				return 2, true
			}
			want := Slugify(pos[2])
			for _, ct := range p.ContentTypesForTenant(tid) {
				if ct.Slug == want {
					entry := p.buildWPRESTPostTypeEntry(tid, strings.TrimRight(firstNonEmpty(p.cfg.SiteURL, "http://127.0.0.1"), "/")+"/wp-json", "edit", ct)
					rows := [][]string{
						{"name", ct.Slug},
						{"label", ct.Title},
						{"hierarchical", fmt.Sprint(ct.Hierarchical)},
						{"public", fmt.Sprint(boolPtrOrTrue(ct.Public))},
						{"template_lock", fmt.Sprint(entry["template_lock"])},
					}
					writeCLIRows(stdout, format, []string{"field", "value"}, rows, entry)
					return 0, true
				}
			}
			fmt.Fprintf(stderr, "Error: Post type '%s' does not exist.\n", pos[2])
			return 1, true
		}
		fmt.Fprintf(stderr, "Error: unknown post-type subcommand %q\n", pos[1])
		return 2, true

	case "user":
		if len(pos) < 2 {
			return 0, false
		}
		switch pos[1] {
		case "get":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: user get requires <id|login|email>")
				return 2, true
			}
			u, ok := p.resolveUserByIDLoginOrEmail(tid, pos[2])
			if !ok {
				fmt.Fprintf(stderr, "Error: Invalid user ID, email or login: '%s'\n", pos[2])
				return 1, true
			}
			rows := [][]string{
				{"ID", u.ID},
				{"user_login", u.Username},
				{"display_name", u.DisplayName},
				{"user_email", u.Email},
				{"roles", strings.Join(u.Roles, ",")},
			}
			writeCLIRows(stdout, format, []string{"Field", "Value"}, rows, u)
			return 0, true

		case "update":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: user update requires <id|login|email>")
				return 2, true
			}
			cur, ok := p.resolveUserByIDLoginOrEmail(tid, pos[2])
			if !ok {
				fmt.Fprintf(stderr, "Error: Invalid user ID, email or login: '%s'\n", pos[2])
				return 1, true
			}
			roles := slices.Clone(cur.Roles)
			if rFlag := strings.TrimSpace(flags["role"]); rFlag != "" {
				roles = []string{Slugify(rFlag)}
			}
			updated, err := p.UpdateUser(ctx, pr, cur.ID, UserInput{
				Email:       firstNonEmpty(flags["user_email"], flags["email"], cur.Email),
				FirstName:   firstNonEmpty(flags["first_name"], cur.FirstName),
				LastName:    firstNonEmpty(flags["last_name"], cur.LastName),
				Nickname:    firstNonEmpty(flags["nickname"], cur.Nickname),
				DisplayName: firstNonEmpty(flags["display_name"], cur.DisplayName),
				Website:     firstNonEmpty(flags["user_url"], cur.Website),
				Bio:         firstNonEmpty(flags["description"], cur.Bio),
				Password:    flags["user_pass"],
				Roles:       roles,
			})
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Updated user %s.\n", updated.ID)
			return 0, true

		case "delete":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: user delete requires <id|login|email> [--reassign=<id|login>]")
				return 2, true
			}
			target, ok := p.resolveUserByIDLoginOrEmail(tid, pos[2])
			if !ok {
				fmt.Fprintf(stderr, "Error: Invalid user ID, email or login: '%s'\n", pos[2])
				return 1, true
			}
			reassignID := strings.TrimSpace(flags["reassign"])
			if reassignID != "" {
				if ru, rOK := p.resolveUserByIDLoginOrEmail(tid, reassignID); rOK {
					reassignID = ru.ID
				}
			}
			if _, err := p.DeleteUser(ctx, pr, target.ID, reassignID, true); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Removed user %s from site.\n", target.ID)
			return 0, true

		case "application-password", "app-password":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: expected user app-password <list|create|delete> <user> ...")
				return 2, true
			}
			subAct := pos[2]
			targetUID := pos[3]
			if targetUID != "me" {
				if resolved, rOK := p.resolveUserByIDLoginOrEmail(tid, targetUID); rOK {
					targetUID = resolved.ID
				}
			}
			switch subAct {
			case "list":
				list, err := p.ListApplicationPasswordsForUser(ctx, pr, targetUID)
				if err != nil {
					fmt.Fprintf(stderr, "Error: %v\n", err)
					return 1, true
				}
				rows := make([][]string, 0, len(list))
				for _, item := range list {
					rows = append(rows, []string{item.UUID, item.AppID, item.Name, item.CreatedAt.UTC().Format(time.RFC3339)})
				}
				writeCLIRows(stdout, format, []string{"uuid", "app_id", "name", "created"}, rows, list)
				return 0, true
			case "create":
				if len(pos) < 5 {
					fmt.Fprintln(stderr, "Error: user app-password create requires <user> <app-name>")
					return 2, true
				}
				secret, rec, err := p.MintScopedApplicationPasswordForUser(ctx, pr, targetUID, ApplicationPasswordMintOptions{
					Name:  pos[4],
					AppID: flags["app_id"],
				})
				if err != nil {
					fmt.Fprintf(stderr, "Error: %v\n", err)
					return 1, true
				}
				if flags["porcelain"] == "true" {
					fmt.Fprintln(stdout, secret)
				} else {
					fmt.Fprintf(stdout, "Success: Created application password (%s): %s\n", rec.UUID, secret)
				}
				return 0, true
			case "delete":
				if flags["all"] == "true" || (len(pos) >= 5 && pos[4] == "--all") {
					n, err := p.RevokeAllApplicationPasswordsForUser(ctx, pr, targetUID)
					if err != nil {
						fmt.Fprintf(stderr, "Error: %v\n", err)
						return 1, true
					}
					fmt.Fprintf(stdout, "Success: Deleted %d application password(s).\n", n)
					return 0, true
				}
				if len(pos) < 5 {
					fmt.Fprintln(stderr, "Error: user app-password delete requires <user> <uuid> (or --all)")
					return 2, true
				}
				if err := p.RevokeApplicationPasswordForUser(ctx, pr, targetUID, pos[4]); err != nil {
					fmt.Fprintf(stderr, "Error: %v\n", err)
					return 1, true
				}
				fmt.Fprintf(stdout, "Success: Deleted application password %s.\n", pos[4])
				return 0, true
			}
			fmt.Fprintf(stderr, "Error: unknown user app-password subcommand %q\n", subAct)
			return 2, true
		}
		return 0, false

	case "site":
		if len(pos) >= 2 && pos[1] == "domain" {
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: site domain requires <slug> [--domain=...] [--aliases=a,b] [--canonical_redirect=true|false]")
				return 2, true
			}
			slug := Slugify(pos[2])
			updated, err := p.UpdateNetworkSite(ctx, pr, slug, func(s *NetworkSite) {
				if d := normalizeDomainHostOnly(flags["domain"]); d != "" {
					s.Domain = d
				}
				if rawA, has := flags["aliases"]; has {
					if rawA == "" {
						s.DomainAliases = nil
					} else {
						s.DomainAliases = normalizeDomainAliasSlice([]string{rawA}, s.Domain)
					}
				}
				if cr, has := flags["canonical_redirect"]; has {
					s.CanonicalRedirect = cr == "true" || cr == "1"
				}
			})
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Updated domain mapping for site '%s' -> %s (aliases: %s, canonical_redirect=%v).\n",
				updated.Slug, updated.Domain, strings.Join(updated.DomainAliases, ","), updated.CanonicalRedirect)
			return 0, true
		}
		return 0, false
	}
	return 0, false
}
