package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V26 Native WordPress UI & Route Handlers:
// 1. Appearance -> Synced Blocks (`/admin/synced-blocks` & `/admin/synced-blocks/export`)
// 2. Tools -> Maintenance & Recovery (`/admin/tools/maintenance` & `/admin/recovery-mode`)
// 3. Public `503 Service Unavailable` Maintenance Page & `#wp-admin-bar-maintenance` Badge
// ============================================================================

// serveWPSyncedBlocksScreenHTTP handles `GET/POST /admin/synced-blocks` and `GET /admin/synced-blocks/export`.
func (p *Panel) serveWPSyncedBlocksScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 || segs[0] != "synced-blocks" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// GET /admin/synced-blocks/export?id=<id>
	if len(segs) == 2 && segs[1] == "export" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "wp_block.export", "synced-blocks", "edit_posts"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		target := strings.TrimSpace(r.URL.Query().Get("id"))
		sb, ok := p.GetSyncedBlock(tid, target)
		if !ok {
			http.NotFound(w, r)
			return true
		}
		rawJSON, err := p.ExportSyncedBlockPortableJSON(tid, sb.ID)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="wp-block-%s.json"`, sb.Slug))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawJSON)
		return true
	}

	if len(segs) != 1 {
		return false
	}

	if r.Method == http.MethodPost {
		ctHdr := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.HasPrefix(ctHdr, "multipart/form-data") {
			_ = r.ParseMultipartForm(4 << 20)
		} else {
			_ = r.ParseForm()
		}
		action := strings.TrimSpace(r.FormValue("form_action"))
		switch action {
		case "save":
			var parsedBlocks []ContentBlock
			if rawB := strings.TrimSpace(r.FormValue("blocks_json")); rawB != "" {
				_ = json.Unmarshal([]byte(rawB), &parsedBlocks)
			}
			saved, err := p.SaveSyncedBlock(ctx, pr, SyncedBlockInput{
				ID:          strings.TrimSpace(r.FormValue("id")),
				Title:       r.FormValue("title"),
				Slug:        r.FormValue("slug"),
				Description: r.FormValue("description"),
				Category:    r.FormValue("category"),
				SyncStatus:  r.FormValue("sync_status"),
				Blocks:      parsedBlocks,
				ContentText: r.FormValue("content"),
			})
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/synced-blocks?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/synced-blocks?flash=%s", p.prefix,
				url.QueryEscape(fmt.Sprintf("Saved synced block %q (v%d).", saved.Title, saved.Version))), http.StatusSeeOther)
			return true

		case "delete":
			delID := strings.TrimSpace(r.FormValue("id"))
			if err := p.DeleteSyncedBlock(ctx, pr, delID); err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/synced-blocks?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/synced-blocks?flash="+url.QueryEscape("Synced block deleted."), http.StatusSeeOther)
			return true

		case "import_json":
			var payload []byte
			if f, _, fErr := r.FormFile("file"); fErr == nil {
				payload, _ = io.ReadAll(io.LimitReader(f, 2<<20))
				_ = f.Close()
			}
			if len(payload) == 0 {
				payload = []byte(strings.TrimSpace(r.FormValue("raw_json")))
			}
			if len(payload) == 0 {
				http.Redirect(w, r, p.prefix+"/synced-blocks?err="+url.QueryEscape("Provide a wp_block JSON file or paste JSON."), http.StatusSeeOther)
				return true
			}
			imported, err := p.ImportSyncedBlockPortableJSON(ctx, pr, payload)
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/synced-blocks?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/synced-blocks?flash=%s", p.prefix,
				url.QueryEscape(fmt.Sprintf("Imported wp_block %q (v%d).", imported.Title, imported.Version))), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, p.prefix+"/synced-blocks", http.StatusSeeOther)
		return true
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if err := p.checkCapability(ctx, pr, "wp_block.view", "synced-blocks", "edit_posts"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "synced-blocks", "Synced Blocks", csrfToken, flash, flashErr)
	body := p.renderWPSyncedBlocksScreenHTML(tid, r.URL.Query().Get("q"), r.URL.Query().Get("edit"), csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPSyncedBlocksScreenHTML(tid, searchQ, editID, csrfToken string) string {
	blocks := p.ListSyncedBlocks(tid, searchQ)
	usages := p.CountSyncedBlockUsages(tid)

	var editing *SyncedBlock
	if strings.TrimSpace(editID) != "" {
		if sb, ok := p.GetSyncedBlock(tid, editID); ok {
			editing = &sb
		}
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Synced Reusable Blocks (<code>wp_block</code>)</h1>`)
	fmt.Fprintf(&b, ` <a href="%s/patterns" class="page-title-action">Browse Patterns</a>`, html.EscapeString(p.prefix))
	b.WriteString(`<hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Create reusable <code>wp_block</code> compositions once and embed them across posts and pages via <code>[wp_block id=&quot;...&quot;]</code>, <code>&lt;!-- wp:block {&quot;ref&quot;:&quot;...&quot;} /--&gt;</code>, or the <code>synced_block</code> Studio block. Editing a <strong>Synced</strong> block updates every referencing post and REST response immediately.</p>`)

	b.WriteString(`<div id="col-container" class="wp-clearfix">`)

	// Left Column: Create / Edit + Portable JSON Import
	b.WriteString(`<div id="col-left"><div class="col-wrap">`)
	formHeading := "Add New Synced Block"
	btnLabel := "Create Synced Block"
	var fID, fTitle, fSlug, fDesc, fCat, fContent string
	fCat = "reusable"
	fSynced := true
	if editing != nil {
		formHeading = "Edit Synced Block: " + editing.Title
		btnLabel = "Update Synced Block (Live Everywhere)"
		fID = editing.ID
		fTitle = editing.Title
		fSlug = editing.Slug
		fDesc = editing.Description
		fCat = firstNonEmpty(editing.Category, "reusable")
		fSynced = editing.SyncStatus != "unsynced"
		var parts []string
		for _, blk := range editing.Blocks {
			if strings.TrimSpace(blk.Text) != "" {
				parts = append(parts, blk.Text)
			}
		}
		fContent = strings.Join(parts, "\n\n")
	}

	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader(formHeading))
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/synced-blocks"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="save"><input type="hidden" name="id" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(fID))
	b.WriteString(`<div class="form-field form-required"><label for="sb-title">Title</label>`)
	fmt.Fprintf(&b, `<input id="sb-title" name="title" type="text" value="%s" required></div>`, html.EscapeString(fTitle))
	b.WriteString(`<div class="form-field"><label for="sb-slug">Slug</label>`)
	fmt.Fprintf(&b, `<input id="sb-slug" name="slug" type="text" value="%s" placeholder="auto-generated-from-title"></div>`, html.EscapeString(fSlug))
	b.WriteString(`<div class="form-field"><label for="sb-desc">Description</label>`)
	fmt.Fprintf(&b, `<input id="sb-desc" name="description" type="text" value="%s"></div>`, html.EscapeString(fDesc))
	b.WriteString(`<div class="form-field"><label for="sb-cat">Category</label>`)
	fmt.Fprintf(&b, `<input id="sb-cat" name="category" type="text" value="%s"></div>`, html.EscapeString(fCat))
	b.WriteString(`<div class="form-field"><label for="sb-sync">Sync Behavior</label><select id="sb-sync" name="sync_status">`)
	selSync, selUnsync := " selected", ""
	if !fSynced {
		selSync, selUnsync = "", " selected"
	}
	fmt.Fprintf(&b, `<option value="synced"%s>Synced — updates every post referencing this block</option>`, selSync)
	fmt.Fprintf(&b, `<option value="unsynced"%s>Unsynced (Standard Pattern copy)</option>`, selUnsync)
	b.WriteString(`</select></div>`)
	b.WriteString(`<div class="form-field form-required"><label for="sb-content">Block Content (paragraphs separated by blank lines; supports shortcodes)</label>`)
	fmt.Fprintf(&b, `<textarea id="sb-content" name="content" rows="6" class="large-text code" required>%s</textarea></div>`, html.EscapeString(fContent))
	fmt.Fprintf(&b, `<p class="submit"><button type="submit" class="button button-primary">%s</button>`, html.EscapeString(btnLabel))
	if editing != nil {
		fmt.Fprintf(&b, ` <a href="%s/synced-blocks" class="button">Cancel</a>`, html.EscapeString(p.prefix))
	}
	b.WriteString(`</p></form></div></div>`)

	// Import Portable WordPress `wp_block` JSON
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Import from JSON (wp_block)"))
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/synced-blocks" enctype="multipart/form-data"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="import_json">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<p><label for="sb-import-file">Upload WordPress Reusable Block <code>.json</code> file (<code>__file: &quot;wp_block&quot;</code>):</label><br><input id="sb-import-file" type="file" name="file" accept=".json,application/json"></p>`)
	b.WriteString(`<p><label for="sb-import-raw">Or paste <code>wp_block</code> JSON directly:</label><textarea id="sb-import-raw" name="raw_json" rows="3" class="large-text code" placeholder="{&quot;__file&quot;:&quot;wp_block&quot;,&quot;title&quot;:&quot;CTA Banner&quot;,&quot;content&quot;:&quot;...&quot;}"></textarea></p>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button">Import JSON</button></p></form></div></div>`)
	b.WriteString(`</div></div>`)

	// Right Column: Synced Blocks Directory Table
	b.WriteString(`<div id="col-right"><div class="col-wrap">`)
	fmt.Fprintf(&b, `<form method="get" action="%s/synced-blocks" class="rg-inline-search-row"><label for="sb-search" class="screen-reader-text">Search Synced Blocks</label><input id="sb-search" type="search" name="q" value="%s" placeholder="Search synced blocks..."><button type="submit" class="button">Search</button></form>`,
		html.EscapeString(p.prefix), html.EscapeString(searchQ))

	b.WriteString(`<div class="rg-responsive-table-wrap"><table class="wp-list-table widefat fixed striped"><thead><tr>`)
	b.WriteString(`<th scope="col" class="manage-column column-primary">Title</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Sync Status</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Embed Shortcode</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Used In</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Version</th>`)
	b.WriteString(`</tr></thead><tbody>`)
	if len(blocks) == 0 {
		b.WriteString(`<tr><td colspan="5">No synced blocks saved yet. Create one on the left or import a WordPress <code>wp_block</code> JSON file.</td></tr>`)
	}
	for _, sb := range blocks {
		shortcode := fmt.Sprintf(`[wp_block id="%s"]`, sb.Slug)
		codeID := "rg-sb-code-" + sb.ID
		syncBadge := `<span class="rg-status-pill rg-status-published">Synced</span>`
		if sb.SyncStatus == "unsynced" {
			syncBadge = `<span class="rg-status-pill">Unsynced</span>`
		}
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td class="column-primary" data-colname="Title"><strong><a href="%s/synced-blocks?edit=%s">%s</a></strong>`,
			html.EscapeString(p.prefix), url.QueryEscape(sb.ID), html.EscapeString(sb.Title))
		if sb.Description != "" {
			fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(sb.Description))
		}
		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span class="edit"><a href="%s/synced-blocks?edit=%s">Edit</a> | </span>`, html.EscapeString(p.prefix), url.QueryEscape(sb.ID))
		fmt.Fprintf(&b, `<span class="view"><a href="%s/synced-blocks/export?id=%s">Export JSON</a> | </span>`, html.EscapeString(p.prefix), url.QueryEscape(sb.ID))
		fmt.Fprintf(&b, `<span class="trash"><form method="post" action="%s/synced-blocks" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="delete"><input type="hidden" name="id" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></span>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(sb.ID))
		b.WriteString(`</div></td>`)
		fmt.Fprintf(&b, `<td data-colname="Sync Status">%s</td>`, syncBadge)
		fmt.Fprintf(&b, `<td data-colname="Embed Shortcode"><code id="%s">%s</code> <button type="button" class="button button-small" data-rg-copy-target="%s">Copy</button></td>`,
			html.EscapeString(codeID), html.EscapeString(shortcode), html.EscapeString(codeID))
		fmt.Fprintf(&b, `<td data-colname="Used In"><strong>%d</strong> item(s)</td>`, usages[sb.ID])
		fmt.Fprintf(&b, `<td data-colname="Version">v%d</td>`, sb.Version)
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody></table></div>`)
	b.WriteString(`</div></div></div>`)
	return b.String()
}

// ============================================================================
// 2. Recovery Mode Entry (`/admin/recovery-mode`) & Maintenance Screen (`/admin/tools/maintenance`)
// ============================================================================

// serveWPRecoveryModeEntryHTTP handles `/admin/recovery-mode?action=enter_recovery_mode&rm_token=...`
// and `/admin/recovery-mode?action=exit_recovery_mode` (WordPress 5.2+ Recovery Mode session cookie).
func (p *Panel) serveWPRecoveryModeEntryHTTP(w http.ResponseWriter, r *http.Request, rel string) bool {
	if rel != "/recovery-mode" {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		return false
	}
	_ = r.ParseForm()
	action := firstNonEmpty(strings.TrimSpace(r.URL.Query().Get("action")), strings.TrimSpace(r.FormValue("action")))
	tid := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if tid == "" {
		if pr, _ := p.resolvePrincipal(r); pr != nil {
			tid = effectiveTenantID(pr, true)
		}
	}

	switch action {
	case "exit_recovery_mode":
		http.SetCookie(w, &http.Cookie{
			Name:     "rg_recovery_mode",
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
		http.Redirect(w, r, p.prefix+"/tools/maintenance?flash="+url.QueryEscape("Exited Recovery Mode."), http.StatusSeeOther)
		return true

	case "enter_recovery_mode", "":
		tok := firstNonEmpty(strings.TrimSpace(r.URL.Query().Get("rm_token")), strings.TrimSpace(r.FormValue("rm_token")))
		if !p.VerifyRecoveryModeToken(tid, tok) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Recovery Mode Link Expired</title></head><body><h1>Recovery Mode Link Invalid or Expired</h1><p>Please generate a fresh Recovery Mode link from Tools &rarr; Maintenance &amp; Recovery.</p></body></html>`))
			return true
		}
		http.SetCookie(w, &http.Cookie{
			Name:     "rg_recovery_mode",
			Value:    tok,
			Path:     "/",
			MaxAge:   86400,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
		http.Redirect(w, r, p.prefix+"/tools/maintenance?flash="+url.QueryEscape("Recovery Mode initialized. Faulted plugins are safely paused."), http.StatusSeeOther)
		return true
	}
	return false
}

// serveWPMaintenanceAndRecoveryScreenHTTP serves `GET/POST /admin/tools/maintenance`.
func (p *Panel) serveWPMaintenanceAndRecoveryScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, csrfToken, flash, flashErr string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	if !p.PrincipalHasCapability(pr, "manage_options") && !p.PrincipalHasCapability(pr, "activate_plugins") {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, ErrForbidden)
		return true
	}

	var generatedLink string
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch strings.TrimSpace(r.FormValue("form_action")) {
		case "save_maintenance":
			retrySec, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("retry_after_seconds")))
			if retrySec <= 0 {
				retrySec = 600
			}
			saved, err := p.SetMaintenanceMode(ctx, pr, MaintenanceModeConfig{
				Enabled:           r.FormValue("enabled") == "1",
				Headline:          r.FormValue("headline"),
				Message:           r.FormValue("message"),
				RetryAfterSeconds: retrySec,
			})
			if err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			msg := "Maintenance Mode disabled — public site is live."
			if saved.Enabled {
				msg = fmt.Sprintf("Maintenance Mode enabled (HTTP 503 + Retry-After: %ds for anonymous visitors).", saved.RetryAfterSeconds)
			}
			http.Redirect(w, r, p.prefix+"/tools/maintenance?flash="+url.QueryEscape(msg), http.StatusSeeOther)
			return true

		case "issue_recovery_link":
			tok := p.IssueRecoveryModeToken(tid, 24*time.Hour)
			base := strings.TrimRight(p.cfg.SiteURL, "/")
			generatedLink = fmt.Sprintf("%s%s/recovery-mode?action=enter_recovery_mode&rm_token=%s", base, p.prefix, url.QueryEscape(tok))
			flash = "Generated 24-hour HMAC-signed Recovery Mode link."

		case "resume_plugin":
			slug := Slugify(r.FormValue("plugin_slug"))
			if err := p.ResumeFaultedPlugin(ctx, pr, slug); err != nil {
				http.Redirect(w, r, p.prefix+"/tools/maintenance?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			p.invalidateTenantThemeSnapshots(tid, "")
			http.Redirect(w, r, p.prefix+"/tools/maintenance?flash="+url.QueryEscape(fmt.Sprintf("Resumed plugin %q.", slug)), http.StatusSeeOther)
			return true

		case "deactivate_plugin":
			slug := Slugify(r.FormValue("plugin_slug"))
			_, _ = p.DeactivatePlugin(ctx, pr, slug)
			_ = p.ResumeFaultedPlugin(ctx, pr, slug)
			http.Redirect(w, r, p.prefix+"/tools/maintenance?flash="+url.QueryEscape(fmt.Sprintf("Deactivated faulted plugin %q.", slug)), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "tools:maintenance", "Maintenance & Recovery", csrfToken, flash, flashErr)
	body := p.renderWPMaintenanceAndRecoveryScreenHTML(r, tid, csrfToken, generatedLink)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPMaintenanceAndRecoveryScreenHTML(r *http.Request, tid, csrfToken, generatedLink string) string {
	maint := p.GetMaintenanceMode(tid)
	faults := p.ListExtensionFaults(tid)
	inRecovery := p.IsRequestInRecoveryMode(r, tid)
	sitemapsOn := p.IsWPSitemapsEnabled(tid)

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Maintenance Mode &amp; Recovery Guard</h1><hr class="wp-header-end">`)

	if inRecovery {
		b.WriteString(`<div class="notice notice-warning" role="status"><p><strong>Recovery Mode Active:</strong> You are browsing with an authenticated Recovery Mode session cookie (<code>rg_recovery_mode</code>). Faulted plugins remain paused until you resume or deactivate them. `)
		fmt.Fprintf(&b, `<a href="%s/recovery-mode?action=exit_recovery_mode" class="button button-small">Exit Recovery Mode</a></p></div>`,
			html.EscapeString(p.prefix))
	}

	// 1. Maintenance Mode (`503 Service Unavailable`) Card — uses `<input type="checkbox" switch>` per modern-web-guidance `switch`
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Scheduled Maintenance Mode (HTTP 503 + Retry-After)"))
	b.WriteString(`<div class="inside">`)
	b.WriteString(`<p class="description">When enabled, anonymous public visitors receive a clean <code>503 Service Unavailable</code> maintenance page with a <code>Retry-After</code> header, while signed-in Administrators and Editors continue viewing the live site normally with a toolbar indicator.</p>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/tools/maintenance"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="save_maintenance">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	chkAttr := ""
	if maint.Enabled {
		chkAttr = " checked"
	}
	b.WriteString(`<tr><th scope="row">Maintenance Status</th><td>`)
	fmt.Fprintf(&b, `<label for="maint-enabled" class="rg-switch-label"><input id="maint-enabled" name="enabled" type="checkbox" value="1" switch%s> <span>Enable Maintenance Mode (<code>503 Service Unavailable</code>)</span></label>`, chkAttr)
	b.WriteString(`</td></tr>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="maint-headline">Headline</label></th><td><input id="maint-headline" name="headline" type="text" class="regular-text" value="%s"></td></tr>`,
		html.EscapeString(maint.Headline))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="maint-message">Visitor Message</label></th><td><textarea id="maint-message" name="message" rows="3" class="large-text">%s</textarea></td></tr>`,
		html.EscapeString(maint.Message))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="maint-retry">Retry-After (seconds)</label></th><td><input id="maint-retry" name="retry_after_seconds" type="number" min="30" max="86400" class="small-text" value="%d"> <span class="description">Sent in HTTP <code>Retry-After</code> header so crawlers do not de-index URLs.</span></td></tr>`,
		maint.RetryAfterSeconds)
	b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Save Maintenance Settings</button></p></form></div></div>`)

	// 2. WordPress 5.2+ Recovery Mode & Paused Extensions Crash Guard
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("WordPress 5.2+ Recovery Mode & Extension Crash Guard"))
	b.WriteString(`<div class="inside">`)
	b.WriteString(`<p class="description">Plugins that trigger runtime panics or recorded faults are automatically isolated (paused) so <code>wp-admin</code> and your public site remain reachable.</p>`)

	if generatedLink != "" {
		b.WriteString(`<div class="notice notice-info"><p><strong>Emergency Recovery Mode Link (valid 24 hours):</strong><br>`)
		fmt.Fprintf(&b, `<code id="rg-recovery-link-val">%s</code> <button type="button" class="button button-small" data-rg-copy-target="rg-recovery-link-val">Copy Link</button></p></div>`,
			html.EscapeString(generatedLink))
	}
	fmt.Fprintf(&b, `<form method="post" action="%s/tools/maintenance" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="issue_recovery_link"><button type="submit" class="button">Generate 24h Recovery Mode Link</button></form>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))

	b.WriteString(`<h3>Paused Extension Faults</h3>`)
	b.WriteString(`<div class="rg-responsive-table-wrap"><table class="wp-list-table widefat fixed striped"><thead><tr>`)
	b.WriteString(`<th scope="col" class="manage-column column-primary">Extension</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Kind</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Isolated Error</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Occurred</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Actions</th>`)
	b.WriteString(`</tr></thead><tbody>`)
	if len(faults) == 0 {
		b.WriteString(`<tr><td colspan="5">No paused plugins or themes — all active extensions are healthy.</td></tr>`)
	}
	for _, ft := range faults {
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td class="column-primary" data-colname="Extension"><strong><code>%s</code></strong> <span class="rg-status-pill rg-status-trash">Paused</span></td>`, html.EscapeString(ft.Slug))
		fmt.Fprintf(&b, `<td data-colname="Kind">%s</td>`, html.EscapeString(ft.Kind))
		fmt.Fprintf(&b, `<td data-colname="Isolated Error"><code>%s</code></td>`, html.EscapeString(ft.ErrorMessage))
		fmt.Fprintf(&b, `<td data-colname="Occurred">%s</td>`, html.EscapeString(ft.OccurredAt.UTC().Format(time.RFC3339)))
		b.WriteString(`<td data-colname="Actions">`)
		fmt.Fprintf(&b, `<form method="post" action="%s/tools/maintenance" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="resume_plugin"><input type="hidden" name="plugin_slug" value="%s"><button type="submit" class="button button-small button-primary">Resume</button></form> `,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(ft.Slug))
		fmt.Fprintf(&b, `<form method="post" action="%s/tools/maintenance" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="deactivate_plugin"><input type="hidden" name="plugin_slug" value="%s"><button type="submit" class="button button-small">Deactivate</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(ft.Slug))
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table></div></div></div>`)

	// 3. WordPress 5.5+ Core XML Sitemaps Index Quick Status
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Core XML Sitemaps Index (wp-sitemap.xml)"))
	b.WriteString(`<div class="inside">`)
	if sitemapsOn {
		b.WriteString(`<p><span class="rg-status-pill rg-status-published">Enabled</span> Search engines can discover paginated post, page, custom post type, taxonomy, and author sitemaps at <a href="/wp-sitemap.xml" target="_blank" rel="noopener"><code>/wp-sitemap.xml</code></a> (referenced in <a href="/robots.txt" target="_blank" rel="noopener"><code>/robots.txt</code></a>).</p>`)
	} else {
		fmt.Fprintf(&b, `<p><span class="rg-status-pill">Disabled (404)</span> Search engine indexing is discouraged in <a href="%s/settings?group=reading">Settings &rarr; Reading</a>.</p>`,
			html.EscapeString(p.prefix))
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// servePublicMaintenance503HTTP renders the strict-CSP WordPress `503 Service Unavailable` maintenance screen.
func (p *Panel) servePublicMaintenance503HTTP(w http.ResponseWriter, r *http.Request, tid, siteTitle, basePath string, cfg MaintenanceModeConfig) {
	retrySec := cfg.RetryAfterSeconds
	if retrySec <= 0 {
		retrySec = 600
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Retry-After", strconv.Itoa(retrySec))
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("X-RawGo-Edge-Cache-Control", "bypass")
	cssHref := "/assets/theme.css"
	if basePath != "" {
		cssHref = strings.TrimRight(basePath, "/") + "/assets/theme.css"
	}
	body := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="robots" content="noindex, nofollow">
  <title>%s — Maintenance</title>
  <link rel="stylesheet" href="%s">
</head>
<body class="wp-block-theme-body wp-maintenance-page">
  <main class="wp-block-main">
    <div class="wp-block-constrained">
      <article class="wp-maintenance-card" role="status">
        <h1>%s</h1>
        <p>%s</p>
      </article>
    </div>
  </main>
</body>
</html>`,
		html.EscapeString(firstNonEmpty(siteTitle, "Site")),
		html.EscapeString(cssHref),
		html.EscapeString(cfg.Headline),
		html.EscapeString(cfg.Message),
	)
	w.WriteHeader(http.StatusServiceUnavailable)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(body))
	}
}

func (p *Panel) renderAdminBarMaintenanceItemHTML(r *http.Request, prefix, tid string) string {
	if p == nil || p.cfg.DisableCMS {
		return ""
	}
	maint := p.GetMaintenanceMode(tid)
	faultCount := len(p.ListExtensionFaults(tid))
	inRec := p.IsRequestInRecoveryMode(r, tid)
	if !maint.Enabled && faultCount == 0 && !inRec {
		return ""
	}
	label := "Maintenance Mode"
	if faultCount > 0 {
		label = fmt.Sprintf("Recovery Mode (%d Paused)", faultCount)
	} else if inRec {
		label = "Recovery Mode"
	}
	return fmt.Sprintf(`<li id="wp-admin-bar-maintenance" class="rg-ab-maintenance"><a class="ab-item" href="%s/tools/maintenance"><span class="ab-label">%s</span></a></li>`,
		html.EscapeString(prefix), html.EscapeString(label))
}
