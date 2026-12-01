package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// ============================================================================
// V28 Native WordPress UI & Route Handlers:
// 1. Appearance -> Navigation (`/admin/navigation` — FSE `wp_navigation` & Classic Menu Sync)
// 2. Tools -> Search & Replace / WP-CLI (`/admin/tools/search-replace`)
// ============================================================================

func parseLineMenuItems(raw string) []MenuItem {
	var out []MenuItem
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		isChild := strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(trimmed, "- ")
		trimmed = strings.TrimPrefix(trimmed, "- ")
		parts := strings.SplitN(trimmed, "|", 2)
		lbl := strings.TrimSpace(parts[0])
		href := "/"
		if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
			href = strings.TrimSpace(parts[1])
		}
		if lbl == "" || (!IsSafeHrefOrSrc(href) && href != "#") {
			continue
		}
		item := MenuItem{
			ID:    newRandomID("navitem"),
			Label: lbl,
			URL:   href,
		}
		if isChild && len(out) > 0 {
			out[len(out)-1].Children = append(out[len(out)-1].Children, item)
		} else {
			out = append(out, item)
		}
	}
	return out
}

func formatMenuItemsAsLines(items []MenuItem) string {
	var lines []string
	for _, it := range items {
		lines = append(lines, fmt.Sprintf("%s | %s", it.Label, it.URL))
		for _, ch := range it.Children {
			lines = append(lines, fmt.Sprintf("  - %s | %s", ch.Label, ch.URL))
		}
	}
	return strings.Join(lines, "\n")
}

// serveWPNavigationScreenHTTP handles `GET/POST /admin/navigation`.
func (p *Panel) serveWPNavigationScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "navigation" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch strings.TrimSpace(r.FormValue("form_action")) {
		case "save":
			var items []MenuItem
			if rawJSON := strings.TrimSpace(r.FormValue("items_json")); rawJSON != "" {
				_ = json.Unmarshal([]byte(rawJSON), &items)
			}
			if len(items) == 0 {
				items = parseLineMenuItems(r.FormValue("items_lines"))
			}
			saved, err := p.SaveWPNavigation(ctx, pr, WPNavigationInput{
				ID:          strings.TrimSpace(r.FormValue("id")),
				Title:       r.FormValue("title"),
				Slug:        r.FormValue("slug"),
				Status:      firstNonEmpty(r.FormValue("status"), "publish"),
				OverlayMenu: r.FormValue("overlay_menu"),
				Location:    r.FormValue("location"),
				Items:       items,
			})
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/navigation?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/navigation?flash=%s", p.prefix,
				url.QueryEscape(fmt.Sprintf("Saved wp_navigation %q (v%d).", saved.Title, saved.Version))), http.StatusSeeOther)
			return true

		case "import_classic":
			menuSlug := strings.TrimSpace(r.FormValue("classic_menu_slug"))
			loc := strings.TrimSpace(r.FormValue("target_location"))
			imported, err := p.ImportClassicMenuToWPNavigation(ctx, pr, menuSlug, loc)
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/navigation?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/navigation?flash=%s", p.prefix,
				url.QueryEscape(fmt.Sprintf("Imported classic menu into wp_navigation %q (v%d).", imported.Title, imported.Version))), http.StatusSeeOther)
			return true

		case "delete":
			if err := p.DeleteWPNavigation(ctx, pr, r.FormValue("id")); err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/navigation?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/navigation?flash="+url.QueryEscape("Deleted wp_navigation menu."), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, p.prefix+"/navigation", http.StatusSeeOther)
		return true
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if err := p.checkCapability(ctx, pr, "navigation.view", "navigation", "edit_theme_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "navigation", "Navigation Menus (wp_navigation)", csrfToken, flash, flashErr)
	body := p.renderWPNavigationScreenHTML(tid, r.URL.Query().Get("edit"), csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPNavigationScreenHTML(tid, editID, csrfToken string) string {
	navs := p.ListWPNavigations(tid)
	classicMenus := p.ListMenus(tid)
	variations := p.BlockVariations("")

	var editing *WPNavigation
	if strings.TrimSpace(editID) != "" {
		if nv, ok := p.GetWPNavigation(tid, editID); ok {
			editing = &nv
		}
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Block Navigation (<code>wp_navigation</code>)</h1>`)
	fmt.Fprintf(&b, ` <a href="%s/menus" class="page-title-action">Classic Menus</a>`, html.EscapeString(p.prefix))
	b.WriteString(`<hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Manage versioned Full-Site Editing <code>wp_navigation</code> block menus with accessible submenu disclosures, responsive popover mobile menus, and 1-click sync from Classic Menus.</p>`)

	b.WriteString(`<div id="col-container" class="wp-clearfix">`)

	// Left Column: Create/Edit wp_navigation + Classic Menu Importer
	b.WriteString(`<div id="col-left"><div class="col-wrap">`)
	formTitle := "Create Block Navigation"
	btnLbl := "Save Navigation"
	var fID, fTitle, fSlug, fLines string
	fOverlay := "mobile"
	fLoc := "primary"
	if editing != nil {
		formTitle = "Edit Navigation: " + editing.Title
		btnLbl = "Update Navigation"
		fID = editing.ID
		fTitle = editing.Title
		fSlug = editing.Slug
		fOverlay = firstNonEmpty(editing.OverlayMenu, "mobile")
		fLoc = editing.Location
		fLines = formatMenuItemsAsLines(editing.Items)
	}

	b.WriteString(`<div class="postbox">`)
	b.WriteString(`<div class="postbox-header"><h2 id="rg-wpnav-form-title" class="hndle">` + html.EscapeString(formTitle) + `</h2></div>`)
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/navigation" aria-labelledby="rg-wpnav-form-title"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="save"><input type="hidden" name="id" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(fID))
	b.WriteString(`<div class="form-field form-required"><label for="wpnav-title">Menu Title <span aria-hidden="true">*</span></label>`)
	fmt.Fprintf(&b, `<input id="wpnav-title" name="title" type="text" value="%s" required></div>`, html.EscapeString(fTitle))
	b.WriteString(`<div class="form-field"><label for="wpnav-slug">Slug</label>`)
	fmt.Fprintf(&b, `<input id="wpnav-slug" name="slug" type="text" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`, html.EscapeString(fSlug))

	b.WriteString(`<fieldset class="rg-radio-fieldset"><legend>Theme Location</legend>`)
	for _, opt := range [][2]string{{"primary", "Primary Header"}, {"footer", "Footer Navigation"}, {"", "Unassigned (Block Reference Only)"}} {
		chk := ""
		if fLoc == opt[0] {
			chk = " checked"
		}
		id := "wpnav-loc-" + firstNonEmpty(opt[0], "none")
		fmt.Fprintf(&b, `<div class="rg-radio-option"><input type="radio" id="%s" name="location" value="%s"%s> <label for="%s">%s</label></div>`,
			html.EscapeString(id), html.EscapeString(opt[0]), chk, html.EscapeString(id), html.EscapeString(opt[1]))
	}
	b.WriteString(`</fieldset>`)

	b.WriteString(`<fieldset class="rg-radio-fieldset"><legend>Responsive Overlay Mode</legend>`)
	for _, opt := range [][2]string{{"mobile", "Mobile (Popover on narrow viewports, inline when wide)"}, {"always", "Always Overlay Button"}, {"never", "Never (Always Inline)"}} {
		chk := ""
		if fOverlay == opt[0] {
			chk = " checked"
		}
		id := "wpnav-ov-" + opt[0]
		fmt.Fprintf(&b, `<div class="rg-radio-option"><input type="radio" id="%s" name="overlay_menu" value="%s"%s> <label for="%s">%s</label></div>`,
			html.EscapeString(id), html.EscapeString(opt[0]), chk, html.EscapeString(id), html.EscapeString(opt[1]))
	}
	b.WriteString(`</fieldset>`)

	b.WriteString(`<div class="form-field"><label for="wpnav-lines">Navigation Links (one <code>Label | /path</code> per line; indent with <code>  - Label | /sub</code> for nested submenu items)</label>`)
	fmt.Fprintf(&b, `<textarea id="wpnav-lines" name="items_lines" rows="6" class="large-text code" placeholder="Home | /&#10;Articles | /blog&#10;  - Guides | /category/guides">%s</textarea></div>`,
		html.EscapeString(fLines))
	fmt.Fprintf(&b, `<p class="submit"><button type="submit" class="button button-primary">%s</button></p></form></div></div>`, html.EscapeString(btnLbl))

	if len(classicMenus) > 0 {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(`<div class="postbox-header"><h2 id="rg-wpnav-sync-title" class="hndle">Sync from Classic Menu (<code>Appearance &rarr; Menus</code>)</h2></div>`)
		b.WriteString(`<div class="inside">`)
		fmt.Fprintf(&b, `<form method="post" action="%s/navigation" aria-labelledby="rg-wpnav-sync-title"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="import_classic">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken))
		b.WriteString(`<div class="form-field"><label for="wpnav-classic-src">Source Classic Menu</label><select id="wpnav-classic-src" name="classic_menu_slug">`)
		for _, cm := range classicMenus {
			key := firstNonEmpty(cm.Slug, cm.Location)
			fmt.Fprintf(&b, `<option value="%s">%s (%d top-level items)</option>`, html.EscapeString(key), html.EscapeString(firstNonEmpty(cm.Title, key)), len(cm.Items))
		}
		b.WriteString(`</select></div>`)
		b.WriteString(`<div class="form-field"><label for="wpnav-classic-loc">Assign Location</label><select id="wpnav-classic-loc" name="target_location"><option value="primary">Primary Header</option><option value="footer">Footer</option><option value="">Keep Unassigned</option></select></div>`)
		b.WriteString(`<p class="submit"><button type="submit" class="button">Import into wp_navigation</button></p></form></div></div>`)
	}
	b.WriteString(`</div></div>`)

	// Right Column: wp_navigation Directory + Interactive Block Variations Catalog
	b.WriteString(`<div id="col-right"><div class="col-wrap">`)
	b.WriteString(`<div class="rg-responsive-table-wrap"><table class="wp-list-table widefat fixed striped"><thead><tr>`)
	b.WriteString(`<th scope="col" class="manage-column column-primary">Title</th><th scope="col">Location</th><th scope="col">Overlay</th><th scope="col">Items</th><th scope="col">Version</th>`)
	b.WriteString(`</tr></thead><tbody>`)
	if len(navs) == 0 {
		b.WriteString(`<tr><td colspan="5">No <code>wp_navigation</code> block menus created yet.</td></tr>`)
	}
	for _, nv := range navs {
		delHeadID := "rg-del-nav-" + nv.ID
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td class="column-primary" data-colname="Title"><strong id="%s"><a href="%s/navigation?edit=%s">%s</a></strong>`,
			html.EscapeString(delHeadID), html.EscapeString(p.prefix), url.QueryEscape(nv.ID), html.EscapeString(nv.Title))
		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span class="edit"><a href="%s/navigation?edit=%s">Edit</a> | </span>`, html.EscapeString(p.prefix), url.QueryEscape(nv.ID))
		fmt.Fprintf(&b, `<span class="trash"><form method="post" action="%s/navigation" class="inline-form" aria-labelledby="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="delete"><input type="hidden" name="id" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></span>`,
			html.EscapeString(p.prefix), html.EscapeString(delHeadID), html.EscapeString(csrfToken), html.EscapeString(nv.ID))
		b.WriteString(`</div></td>`)
		locBadge := "—"
		if nv.Location != "" {
			locBadge = fmt.Sprintf(`<span class="rg-status-pill rg-status-published">%s</span>`, html.EscapeString(nv.Location))
		}
		fmt.Fprintf(&b, `<td data-colname="Location">%s</td>`, locBadge)
		fmt.Fprintf(&b, `<td data-colname="Overlay"><code>%s</code></td>`, html.EscapeString(nv.OverlayMenu))
		fmt.Fprintf(&b, `<td data-colname="Items">%d</td>`, len(nv.Items))
		fmt.Fprintf(&b, `<td data-colname="Version">v%d</td>`, nv.Version)
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody></table></div>`)

	if len(variations) > 0 {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Registered Interactive Block Variations (data-wp-interactive)"))
		b.WriteString(`<div class="inside"><ul class="ul-disc">`)
		for _, v := range variations {
			fmt.Fprintf(&b, `<li><strong>%s</strong> (<code>%s:%s</code>) — %s</li>`,
				html.EscapeString(v.Title), html.EscapeString(v.BlockType), html.EscapeString(v.Name), html.EscapeString(v.Description))
		}
		b.WriteString(`</ul></div></div>`)
	}
	b.WriteString(`</div></div></div>`)
	return b.String()
}

// ============================================================================
// 2. Tools -> Search & Replace / WP-CLI Console (`/admin/tools/search-replace`)
// ============================================================================

func splitCommandLineTokens(line string) []string {
	var args []string
	var cur strings.Builder
	inQuote := rune(0)
	for _, r := range strings.TrimSpace(line) {
		switch {
		case inQuote != 0:
			if r == inQuote {
				inQuote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			inQuote = r
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				args = append(args, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		args = append(args, cur.String())
	}
	return args
}

// serveWPSearchReplaceAndCLIScreenHTTP serves `GET/POST /admin/tools/search-replace`.
func (p *Panel) serveWPSearchReplaceAndCLIScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, csrfToken, flash, flashErr string) bool {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "tools.search_replace", "tools", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}

	var srRep *SearchReplaceReport
	var cliOut, cliErr, cliCmd string
	var cliExit int

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch strings.TrimSpace(r.FormValue("form_action")) {
		case "search_replace":
			rep, err := p.SearchReplaceContent(ctx, pr, SearchReplaceOptions{
				Old:         r.FormValue("search_old"),
				New:         r.FormValue("replace_new"),
				DryRun:      r.FormValue("dry_run") == "1",
				PostType:    r.FormValue("post_type"),
				IncludeMeta: r.FormValue("include_meta") == "1",
			})
			if err != nil {
				flashErr = err.Error()
			} else {
				srRep = &rep
				if rep.DryRun {
					flash = fmt.Sprintf("Dry run complete: %d replacement(s) matched across %d row(s).", rep.TotalReplacements, rep.TotalRowsAffected)
				} else {
					flash = fmt.Sprintf("Applied %d replacement(s) across %d row(s).", rep.TotalReplacements, rep.TotalRowsAffected)
				}
			}

		case "run_cli":
			cliCmd = strings.TrimSpace(r.FormValue("cli_command"))
			tokens := splitCommandLineTokens(cliCmd)
			var outBuf, errBuf bytes.Buffer
			cliExit = p.RunCLI(ctx, pr, tokens, &outBuf, &errBuf)
			cliOut = outBuf.String()
			cliErr = errBuf.String()
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "tools:search-replace", "Search & Replace / WP-CLI", csrfToken, flash, flashErr)
	body := p.renderWPSearchReplaceAndCLIScreenHTML(csrfToken, srRep, cliCmd, cliOut, cliErr, cliExit)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPSearchReplaceAndCLIScreenHTML(csrfToken string, rep *SearchReplaceReport, cliCmd, cliOut, cliErr string, cliExit int) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Search &amp; Replace &amp; WP-CLI Runner</h1><hr class="wp-header-end">`)

	// 1. Search & Replace Postbox
	b.WriteString(`<div class="postbox">`)
	b.WriteString(`<div class="postbox-header"><h2 id="rg-sr-form-title" class="hndle">Database Search &amp; Replace (<code>wp search-replace</code>)</h2></div>`)
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/tools/search-replace" aria-labelledby="rg-sr-form-title"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="search_replace">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	b.WriteString(`<tr><th scope="row"><label for="sr-old">Search for <span aria-hidden="true">*</span></label></th><td><input id="sr-old" name="search_old" type="text" class="regular-text code" required autocorrect="off" autocapitalize="none" spellcheck="false"></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="sr-new">Replace with</label></th><td><input id="sr-new" name="replace_new" type="text" class="regular-text code" autocorrect="off" autocapitalize="none" spellcheck="false"></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="sr-ptype">Limit to Post Type</label></th><td><select id="sr-ptype" name="post_type"><option value="">All Content Types &amp; Synced Blocks</option>`)
	for _, ct := range p.ContentTypes() {
		fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`, html.EscapeString(ct.Slug), html.EscapeString(ct.Title), html.EscapeString(ct.Slug))
	}
	b.WriteString(`</select></td></tr>`)
	b.WriteString(`<tr><th scope="row">Safety &amp; Scope</th><td>`)
	b.WriteString(`<p><label for="sr-dry-run" class="rg-switch-label"><input id="sr-dry-run" name="dry_run" type="checkbox" value="1" switch checked> <span>Dry Run Only (preview replacement counts without modifying data)</span></label></p>`)
	b.WriteString(`<p><input id="sr-meta" name="include_meta" type="checkbox" value="1" checked> <label for="sr-meta">Include Custom Fields (<code>wp_postmeta</code>)</label></p>`)
	b.WriteString(`</td></tr></tbody></table>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Run Search &amp; Replace</button></p></form>`)

	if rep != nil {
		b.WriteString(`<div class="rg-responsive-table-wrap"><table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col">Table</th><th scope="col">Replacements</th><th scope="col">Rows Affected</th></tr></thead><tbody>`)
		for _, tb := range rep.Tables {
			fmt.Fprintf(&b, `<tr><td data-colname="Table"><code>%s</code></td><td data-colname="Replacements"><strong>%d</strong></td><td data-colname="Rows Affected">%d</td></tr>`,
				html.EscapeString(tb.Table), tb.Replacements, tb.RowsAffected)
		}
		b.WriteString(`</tbody></table></div>`)
	}
	b.WriteString(`</div></div>`)

	// 2. Transport-Agnostic WP-CLI Subcommand Runner
	if cliCmd == "" {
		cliCmd = "post list --format=table"
	}
	b.WriteString(`<div class="postbox">`)
	b.WriteString(`<div class="postbox-header"><h2 id="rg-cli-form-title" class="hndle">In-Process WP-CLI Runner (<code>Panel.RunCLI</code>)</h2></div>`)
	b.WriteString(`<div class="inside">`)
	b.WriteString(`<p class="description">Execute transport-agnostic RawGo WP-CLI subcommands (<code>post</code>, <code>user</code>, <code>option</code>, <code>plugin</code>, <code>theme</code>, <code>cron</code>, <code>search-replace</code>) sharing the exact same Go methods as HTTP and static CLI binaries.</p>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/tools/search-replace" aria-labelledby="rg-cli-form-title"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="run_cli">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	fmt.Fprintf(&b, `<p><label for="cli-cmd">Command</label><br><input id="cli-cmd" name="cli_command" type="text" class="large-text code" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></p>`,
		html.EscapeString(cliCmd))
	b.WriteString(`<p class="submit"><button type="submit" class="button">Execute Command</button></p></form>`)

	if cliOut != "" || cliErr != "" {
		fmt.Fprintf(&b, `<p><strong>Exit Code:</strong> <code>%d</code></p>`, cliExit)
		if cliOut != "" {
			fmt.Fprintf(&b, `<pre class="code">%s</pre>`, html.EscapeString(cliOut))
		}
		if cliErr != "" {
			fmt.Fprintf(&b, `<div class="notice notice-error"><pre class="code">%s</pre></div>`, html.EscapeString(cliErr))
		}
	}
	b.WriteString(`</div></div>`)
	return b.String()
}
