package admin

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// ============================================================================
// V29 Admin UI & HTTP Route Handlers (Strict CSP: 0 inline styles, 0 inline JS)
// 1. `/admin/global-styles` (WordPress 6.6+ Section Styles, Presets, Revisions & Block Hooks)
// 2. `/admin/update-core` Extensions (Auto-Update Policy, Checksums, Snapshots, Drop-Ins)
// 3. `/admin/dataviews` (WordPress 6.5+ DataViews Table/Grid/List + Density + Saved Views)
// ============================================================================

func (p *Panel) serveWPGlobalStylesScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 || segs[0] != "global-styles" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "theme.styles.view", "themes", "edit_theme_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(r.URL.Query().Get("theme"))
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}

	// GET /admin/global-styles/export?theme=<id>
	if len(segs) == 2 && segs[1] == "export" && r.Method == http.MethodGet {
		raw, err := p.ExportThemeJSON(tid, thID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return true
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-theme.json"`, thID))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return true
	}

	if len(segs) == 1 && r.Method == http.MethodPost {
		_ = r.ParseForm()
		formTheme := Slugify(r.FormValue("theme_id"))
		if formTheme != "" {
			thID = formTheme
		}
		var err error
		msg := "Global Styles updated."
		switch r.FormValue("_intent") {
		case "apply_palette":
			slug := r.FormValue("palette_slug")
			_, err = p.ApplyColorPaletteVariation(ctx, pr, thID, slug)
			msg = "Applied colorway preset '" + slug + "'."
		case "apply_typography":
			slug := r.FormValue("typography_slug")
			_, err = p.ApplyTypographyPreset(ctx, pr, thID, slug)
			msg = "Applied typography preset '" + slug + "'."
		case "save_section_style":
			_, err = p.SaveTenantSectionStyleVariation(ctx, pr, thID, SectionStyleVariation{
				Slug:            r.FormValue("slug"),
				Title:           r.FormValue("title"),
				Description:     r.FormValue("description"),
				ColorScheme:     r.FormValue("color_scheme"),
				BackgroundColor: r.FormValue("background_color"),
				SurfaceColor:    r.FormValue("surface_color"),
				TextColor:       r.FormValue("text_color"),
				MutedColor:      r.FormValue("muted_color"),
				PrimaryColor:    r.FormValue("primary_color"),
				BorderColor:     r.FormValue("border_color"),
			})
			msg = "Saved section style variation."
		case "delete_section_style":
			err = p.DeleteTenantSectionStyleVariation(ctx, pr, thID, r.FormValue("slug"))
			msg = "Deleted custom section style variation."
		case "rollback_revision":
			revID := r.FormValue("revision_id")
			_, err = p.RollbackThemeRevision(ctx, pr, thID, revID)
			msg = "Restored Global Styles revision " + revID + "."
		case "reset_global_styles":
			_, err = p.ResetThemeGlobalStyles(ctx, pr, thID)
			msg = "Reset Global Styles to theme defaults."
		case "import_theme_json":
			_, err = p.ImportThemeJSON(ctx, pr, thID, []byte(r.FormValue("theme_json")))
			msg = "Imported theme.json v3 configuration."
		case "toggle_block_hook":
			targetKey := r.FormValue("target_key")
			hookID := r.FormValue("hook_id")
			ignored := r.FormValue("ignored") == "1"
			err = p.SetBlockHookIgnored(ctx, pr, targetKey, hookID, ignored)
			msg = "Updated Block Hook visibility."
		}
		targetURL := p.prefix + "/global-styles?theme=" + url.QueryEscape(thID)
		if err != nil {
			http.Redirect(w, r, targetURL+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, targetURL+"&flash="+url.QueryEscape(msg), http.StatusSeeOther)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "global-styles", "Global Styles & Section Presets", csrfToken, flash, flashErr)
	body := p.renderWPGlobalStylesScreenHTML(tid, thID, r.URL.Query().Get("diff_rev"), csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPGlobalStylesScreenHTML(tid, thID, diffRevID, csrfToken string) string {
	curStyles := p.GetThemeGlobalStyles(tid, thID)
	themes := p.ListInstalledThemes(tid)
	palettes := DefaultColorPaletteVariations()
	typos := DefaultTypographyPresets()
	secVars := p.SectionStyleVariations(tid, thID)
	revs := p.ListThemeRevisions(tid, thID)
	hooks := p.ListBlockHooks(tid)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v29-global-styles">`)
	b.WriteString(`<h1 class="wp-heading-inline">Global Styles &amp; Section Presets</h1>`)
	fmt.Fprintf(&b, ` <a href="%s/global-styles/export?theme=%s" class="page-title-action">Export theme.json v3</a>`,
		html.EscapeString(p.prefix), url.QueryEscape(thID))
	fmt.Fprintf(&b, ` <a href="%s/site-editor" class="page-title-action">Open Site Editor</a>`, html.EscapeString(p.prefix))
	b.WriteString(`<hr class="wp-header-end">`)

	// Theme Switcher Bar
	b.WriteString(`<form method="get" action="` + html.EscapeString(p.prefix) + `/global-styles" class="rg-v29-filter-bar">`)
	b.WriteString(`<label for="rg-gs-theme-select"><strong>Target Theme:</strong></label> `)
	b.WriteString(`<select id="rg-gs-theme-select" name="theme">`)
	for _, th := range themes {
		sel := ""
		if th.ID == thID {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(th.ID), sel, html.EscapeString(th.Title), html.EscapeString(th.ID))
	}
	b.WriteString(`</select> <button type="submit" class="button">Load Theme Styles</button>`)
	fmt.Fprintf(&b, ` <span class="description">Active Background: <code>%s</code> &middot; Primary: <code>%s</code> &middot; Base Size: <code>%s</code></span>`,
		html.EscapeString(curStyles.BackgroundColor), html.EscapeString(curStyles.PrimaryColor), html.EscapeString(curStyles.BaseFontSize))
	b.WriteString(`</form>`)

	// 1. Colorway Presets
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-gs-palettes-h"><div class="postbox-header"><h2 id="rg-gs-palettes-h" class="hndle">Colorway Presets (Independent Palette Switching)</h2></div><div class="inside">`)
	b.WriteString(`<div class="rg-v29-preset-grid">`)
	for _, pal := range palettes {
		b.WriteString(`<article class="rg-v29-preset-card">`)
		b.WriteString(renderColorSchemeSwatchSVG([4]string{pal.BackgroundColor, pal.SurfaceColor, pal.PrimaryColor, pal.TextColor}))
		fmt.Fprintf(&b, `<h3>%s</h3><p class="description">%s</p>`, html.EscapeString(pal.Title), html.EscapeString(pal.Description))
		fmt.Fprintf(&b, `<form method="post" action="%s/global-styles"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><input type="hidden" name="_intent" value="apply_palette"><input type="hidden" name="palette_slug" value="%s"><button type="submit" class="button button-small">Apply Colorway</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(thID), html.EscapeString(pal.Slug))
		b.WriteString(`</article>`)
	}
	b.WriteString(`</div></div></section>`)

	// 2. Typography Presets
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-gs-typo-h"><div class="postbox-header"><h2 id="rg-gs-typo-h" class="hndle">Typography Presets (Fluid Scale &amp; Unitless Leading)</h2></div><div class="inside">`)
	b.WriteString(`<div class="rg-v29-preset-grid">`)
	for _, tp := range typos {
		b.WriteString(`<article class="rg-v29-preset-card">`)
		fmt.Fprintf(&b, `<h3>%s</h3><p class="description">%s</p><p><code>%s</code> / line-height <code>%s</code></p>`,
			html.EscapeString(tp.Title), html.EscapeString(tp.Description), html.EscapeString(tp.BaseFontSize), html.EscapeString(tp.LineHeight))
		fmt.Fprintf(&b, `<form method="post" action="%s/global-styles"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><input type="hidden" name="_intent" value="apply_typography"><input type="hidden" name="typography_slug" value="%s"><button type="submit" class="button button-small">Apply Typography</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(thID), html.EscapeString(tp.Slug))
		b.WriteString(`</article>`)
	}
	b.WriteString(`</div></div></section>`)

	// 3. WordPress 6.6+ Section Styles
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-gs-sections-h"><div class="postbox-header"><h2 id="rg-gs-sections-h" class="hndle">Section Style Variations (<code>.is-style-section-*</code>)</h2></div><div class="inside">`)
	b.WriteString(`<p class="description">Apply per-section color schemes (<code>color-scheme: only dark</code> / <code>only light</code>) with paired surfaces and re-resolved inherited tokens.</p>`)
	b.WriteString(`<div class="rg-v29-preset-grid">`)
	for _, sv := range secVars {
		b.WriteString(`<article class="rg-v29-preset-card">`)
		b.WriteString(renderColorSchemeSwatchSVG([4]string{sv.BackgroundColor, sv.SurfaceColor, sv.PrimaryColor, sv.TextColor}))
		fmt.Fprintf(&b, `<h3>%s <code>.is-style-section-%s</code></h3><p class="description">%s (scheme: <code>%s</code>)</p>`,
			html.EscapeString(sv.Title), html.EscapeString(sv.Slug), html.EscapeString(sv.Description), html.EscapeString(sv.ColorScheme))
		if !sv.IsBuiltIn {
			fmt.Fprintf(&b, `<form method="post" action="%s/global-styles"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><input type="hidden" name="_intent" value="delete_section_style"><input type="hidden" name="slug" value="%s"><button type="submit" class="button button-link-delete button-small">Delete</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(thID), html.EscapeString(sv.Slug))
		}
		b.WriteString(`</article>`)
	}
	b.WriteString(`</div>`)
	b.WriteString(`<details class="rg-v29-details"><summary>Add Custom Section Style Variation</summary>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/global-styles" class="rg-v29-inline-grid"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><input type="hidden" name="_intent" value="save_section_style">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(thID))
	b.WriteString(`<label>Slug <input type="text" name="slug" placeholder="editorial-callout" required></label>`)
	b.WriteString(`<label>Title <input type="text" name="title" placeholder="Editorial Callout" required></label>`)
	b.WriteString(`<label>Color Scheme <select name="color_scheme"><option value="dark">dark</option><option value="light">light</option></select></label>`)
	b.WriteString(`<label>Background <input type="text" name="background_color" value="#111827"></label>`)
	b.WriteString(`<label>Surface <input type="text" name="surface_color" value="#1f2937"></label>`)
	b.WriteString(`<label>Text <input type="text" name="text_color" value="#f9fafb"></label>`)
	b.WriteString(`<label>Primary <input type="text" name="primary_color" value="#38bdf8"></label>`)
	b.WriteString(`<label>Border <input type="text" name="border_color" value="#374151"></label>`)
	b.WriteString(`<div><button type="submit" class="button button-primary">Save Section Style</button></div></form></details>`)
	b.WriteString(`</div></section>`)

	// 4. WordPress 6.7+ Block Hooks Opt-Out Matrix
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-gs-hooks-h"><div class="postbox-header"><h2 id="rg-gs-hooks-h" class="hndle">Registered Block Hooks (<code>ignoredHookedBlocks</code> Controls)</h2></div><div class="inside">`)
	if len(hooks) == 0 {
		b.WriteString(`<p class="description">No programmatic Block Hooks are currently registered via <code>RegisterBlockHook</code>.</p>`)
	} else {
		b.WriteString(`<table class="wp-list-table widefat striped"><caption class="screen-reader-text">Registered Block Hooks</caption><thead><tr><th scope="col">Hook ID</th><th scope="col">Anchor Target</th><th scope="col">Position</th><th scope="col">Status</th><th scope="col">Action</th></tr></thead><tbody>`)
		for _, hk := range hooks {
			ignored := p.IsBlockHookIgnored(tid, hk.AnchorTarget, hk.ID)
			statusLbl := "Active"
			nextIgnored := "1"
			btnLbl := "Opt Out (Ignore)"
			if ignored {
				statusLbl = "Ignored (Opted Out)"
				nextIgnored = "0"
				btnLbl = "Re-enable Hook"
			}
			fmt.Fprintf(&b, `<tr><td><strong>%s</strong><br><code>%s</code></td><td><code>%s</code></td><td><code>%s</code></td><td>%s</td><td>`,
				html.EscapeString(hk.Title), html.EscapeString(hk.ID), html.EscapeString(hk.AnchorTarget), html.EscapeString(hk.Position), html.EscapeString(statusLbl))
			fmt.Fprintf(&b, `<form method="post" action="%s/global-styles" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><input type="hidden" name="_intent" value="toggle_block_hook"><input type="hidden" name="target_key" value="%s"><input type="hidden" name="hook_id" value="%s"><input type="hidden" name="ignored" value="%s"><button type="submit" class="button button-small">%s</button></form></td></tr>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(thID), html.EscapeString(hk.AnchorTarget), html.EscapeString(hk.ID), nextIgnored, btnLbl)
		}
		b.WriteString(`</tbody></table>`)
	}
	b.WriteString(`</div></section>`)

	// 5. Revisions & Side-by-Side Token Diff
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-gs-revs-h"><div class="postbox-header"><h2 id="rg-gs-revs-h" class="hndle">Global Styles Revisions &amp; Diff Restore</h2></div><div class="inside">`)
	if diffRevID != "" {
		if diffs, err := p.DiffThemeRevisions(tid, thID, diffRevID, ""); err == nil {
			fmt.Fprintf(&b, `<h3>Token Diff: Revision <code>%s</code> &rarr; Live Styles (%d change(s))</h3>`, html.EscapeString(diffRevID), len(diffs))
			if len(diffs) == 0 {
				b.WriteString(`<p class="description">Revision matches current live Global Styles.</p>`)
			} else {
				b.WriteString(`<table class="wp-list-table widefat striped"><caption class="screen-reader-text">Global Styles revision diff</caption><thead><tr><th scope="col">Token</th><th scope="col">Revision Value</th><th scope="col">Current Live Value</th></tr></thead><tbody>`)
				for _, d := range diffs {
					fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td><code>%s</code></td><td><code>%s</code></td></tr>`,
						html.EscapeString(d.Token), html.EscapeString(d.Before), html.EscapeString(d.After))
				}
				b.WriteString(`</tbody></table>`)
			}
		}
	}
	if len(revs) == 0 {
		b.WriteString(`<p class="description">No saved Global Styles revisions yet for this theme.</p>`)
	} else {
		b.WriteString(`<table class="wp-list-table widefat striped"><caption class="screen-reader-text">Global Styles revision history</caption><thead><tr><th scope="col">Revision ID</th><th scope="col">Summary</th><th scope="col">Saved At</th><th scope="col">Actions</th></tr></thead><tbody>`)
		for _, rv := range revs {
			fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>%s</td><td>%s</td><td><a class="button button-small" href="%s/global-styles?theme=%s&amp;diff_rev=%s">Compare Diff</a> `,
				html.EscapeString(rv.RevisionID), html.EscapeString(rv.Summary), html.EscapeString(rv.CreatedAt.Format("2006-01-02 15:04:05 UTC")),
				html.EscapeString(p.prefix), url.QueryEscape(thID), url.QueryEscape(rv.RevisionID))
			fmt.Fprintf(&b, `<form method="post" action="%s/global-styles" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><input type="hidden" name="_intent" value="rollback_revision"><input type="hidden" name="revision_id" value="%s"><button type="submit" class="button button-small">Restore</button></form></td></tr>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(thID), html.EscapeString(rv.RevisionID))
		}
		b.WriteString(`</tbody></table>`)
	}
	fmt.Fprintf(&b, `<p><form method="post" action="%s/global-styles" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><input type="hidden" name="_intent" value="reset_global_styles"><button type="submit" class="button">Reset Global Styles to Theme Defaults</button></form></p>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(thID))
	b.WriteString(`</div></section></div>`)
	return b.String()
}

// ============================================================================
// Suite 2 UI: `/admin/update-core` Extensions (Auto-Updates, Checksums,
// Pre-Upgrade Rollback Snapshots & Must-Use / Drop-Ins Inspector)
// ============================================================================

func (p *Panel) handleV29UpdateCorePostIntent(r *http.Request, pr *Principal) (handled bool, flashMsg string, err error) {
	ctx := r.Context()
	switch r.FormValue("_intent") {
	case "save_autoupdate_policy":
		_, err = p.SaveAutoUpdatePolicy(ctx, pr, AutoUpdatePolicy{
			CoreMode:                    r.FormValue("core_mode"),
			AutoRollbackOnHealthFailure: r.FormValue("auto_rollback") == "1",
			EmailNotifications:          r.FormValue("email_notifications") == "1",
		})
		return true, "Saved auto-update policy.", err
	case "toggle_plugin_autoupdate":
		slug := r.FormValue("plugin_slug")
		enable := r.FormValue("enable") == "1"
		_, err = p.TogglePluginAutoUpdate(ctx, pr, slug, enable)
		return true, fmt.Sprintf("Updated auto-update setting for plugin %q.", slug), err
	case "toggle_theme_autoupdate":
		thID := r.FormValue("theme_id")
		enable := r.FormValue("enable") == "1"
		_, err = p.ToggleThemeAutoUpdate(ctx, pr, thID, enable)
		return true, fmt.Sprintf("Updated auto-update setting for theme %q.", thID), err
	case "run_due_autoupdates":
		np, nt, snapID, uErr := p.RunDueAutoUpdates(ctx, pr)
		err = uErr
		if snapID != "" {
			return true, fmt.Sprintf("Auto-updated %d plugin(s) and %d theme(s) (snapshot %s).", np, nt, snapID), err
		}
		return true, fmt.Sprintf("Auto-updated %d plugin(s) and %d theme(s).", np, nt), err
	case "verify_checksums":
		scope := r.FormValue("checksum_scope")
		rep, cErr := p.VerifyChecksums(ctx, pr, scope)
		if cErr != nil {
			return true, "", cErr
		}
		if rep.Clean {
			return true, fmt.Sprintf("Checksums verified (%d file(s) clean).", rep.VerifiedCount), nil
		}
		return true, fmt.Sprintf("Checksum warning: %d modified, %d unexpected (%d verified).", rep.ModifiedCount, rep.UnexpectedCount, rep.VerifiedCount), nil
	case "create_upgrade_snapshot":
		snap, sErr := p.CreateUpgradeSnapshot(ctx, pr, r.FormValue("snapshot_label"))
		if sErr != nil {
			return true, "", sErr
		}
		return true, fmt.Sprintf("Created rollback snapshot %q (%s).", snap.Label, snap.ID), nil
	case "rollback_upgrade_snapshot":
		snap, rErr := p.RollbackUpgradeSnapshot(ctx, pr, r.FormValue("snapshot_id"))
		if rErr != nil {
			return true, "", rErr
		}
		return true, fmt.Sprintf("Rolled back to snapshot %q (%s).", snap.Label, snap.ID), nil
	}
	return false, "", nil
}

func (p *Panel) renderV29UpdateCoreExtensionsHTML(tid, csrfToken string) string {
	pol := p.GetAutoUpdatePolicy(tid)
	checksums, _ := p.VerifyChecksums(context.Background(), nil, "all")
	if tid != "" {
		checksums, _ = p.VerifyChecksums(context.Background(), &Principal{ID: "sys", TenantID: tid, IsSuperAdmin: true}, "all")
	}
	snapshots := p.ListUpgradeSnapshots(tid)
	dropIns := p.InspectDropInsAndMUPlugins(tid)
	plugins, _ := p.ListPlugins(tid, "all", "")
	themes := p.ListInstalledThemes(tid)

	var b strings.Builder

	// 1. Auto-Update Policy & Per-Plugin/Theme Auto-Update Controls
	b.WriteString(`<div class="rg-update-core-section" id="rg-v29-autoupdates"><h2>Automatic Updates &amp; Rollback Guard</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/update-core" class="rg-v29-policy-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_autoupdate_policy">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<label for="rg-au-core-mode"><strong>Core Auto-Updates:</strong> </label><select id="rg-au-core-mode" name="core_mode">`)
	for _, opt := range [][2]string{
		{"minor", "Maintenance and security releases only (Recommended)"},
		{"all", "All new versions of RawGo Core"},
		{"disabled", "Disabled (Manual updates only)"},
	} {
		sel := ""
		if pol.CoreMode == opt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], sel, html.EscapeString(opt[1]))
	}
	b.WriteString(`</select> `)
	rbChecked := ""
	if pol.AutoRollbackOnHealthFailure {
		rbChecked = " checked"
	}
	emChecked := ""
	if pol.EmailNotifications {
		emChecked = " checked"
	}
	fmt.Fprintf(&b, `<label><input type="checkbox" name="auto_rollback" value="1"%s> Automatic rollback on post-upgrade fault</label> `, rbChecked)
	fmt.Fprintf(&b, `<label><input type="checkbox" name="email_notifications" value="1"%s> Admin update notifications</label> `, emChecked)
	b.WriteString(`<button type="submit" class="button button-primary">Save Auto-Update Policy</button></form>`)
	fmt.Fprintf(&b, `<p><form method="post" action="%s/update-core" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="run_due_autoupdates"><button type="submit" class="button">Run Due Auto-Updates Now</button></form></p>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))

	if len(plugins) > 0 || len(themes) > 0 {
		b.WriteString(`<details class="rg-v29-details"><summary>Manage Per-Plugin &amp; Per-Theme Auto-Update Toggles</summary><table class="wp-list-table widefat striped"><caption class="screen-reader-text">Extension auto-update status</caption><thead><tr><th scope="col">Extension</th><th scope="col">Type</th><th scope="col">Version</th><th scope="col">Auto-Updates</th></tr></thead><tbody>`)
		for _, pl := range plugins {
			if pl.MustUse || pl.DropIn {
				continue
			}
			next := "1"
			lbl := "Enable auto-updates"
			if pl.AutoUpdate {
				next = "0"
				lbl = "Disable auto-updates"
			}
			fmt.Fprintf(&b, `<tr><td><strong>%s</strong></td><td>Plugin</td><td><code>%s</code></td><td><form method="post" action="%s/update-core" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="toggle_plugin_autoupdate"><input type="hidden" name="plugin_slug" value="%s"><input type="hidden" name="enable" value="%s"><button type="submit" class="button button-small">%s</button></form></td></tr>`,
				html.EscapeString(pl.Name), html.EscapeString(pl.Version), html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(pl.Slug), next, lbl)
		}
		for _, th := range themes {
			next := "1"
			lbl := "Enable auto-updates"
			if th.AutoUpdate {
				next = "0"
				lbl = "Disable auto-updates"
			}
			fmt.Fprintf(&b, `<tr><td><strong>%s</strong></td><td>Theme</td><td><code>%s</code></td><td><form method="post" action="%s/update-core" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="toggle_theme_autoupdate"><input type="hidden" name="theme_id" value="%s"><input type="hidden" name="enable" value="%s"><button type="submit" class="button button-small">%s</button></form></td></tr>`,
				html.EscapeString(th.Title), html.EscapeString(firstNonEmpty(th.Version, "1.0.0")), html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID), next, lbl)
		}
		b.WriteString(`</tbody></table></details>`)
	}
	b.WriteString(`</div>`)

	// 2. SHA-256 Checksum Integrity Verifier
	b.WriteString(`<div class="rg-update-core-section" id="rg-v29-checksums"><h2>SHA-256 Checksum Integrity Verifier</h2>`)
	statusSummary := fmt.Sprintf("Verified %d file(s), %d modified, %d unexpected.", checksums.VerifiedCount, checksums.ModifiedCount, checksums.UnexpectedCount)
	fmt.Fprintf(&b, `<p>%s <form method="post" action="%s/update-core" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="verify_checksums"><input type="hidden" name="checksum_scope" value="all"><button type="submit" class="button">Verify All Checksums</button></form></p>`,
		html.EscapeString(statusSummary), html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-checksum-caption" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table" id="rg-checksum-table"><caption id="rg-checksum-caption" class="screen-reader-text">SHA-256 checksum verification manifest</caption><thead><tr><th scope="col">Path</th><th scope="col">Scope</th><th scope="col">Status</th><th scope="col">Actual SHA-256</th></tr></thead><tbody>`)
	for _, ce := range checksums.Entries {
		shortDigest := ce.ActualSHA256
		if len(shortDigest) > 16 {
			shortDigest = shortDigest[:16] + "…"
		}
		fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><code>%s</code></th><td>%s</td><td><strong>%s</strong></td><td><code title="%s">%s</code></td></tr>`,
			html.EscapeString(ce.Path), html.EscapeString(ce.Scope), html.EscapeString(ce.Status), html.EscapeString(ce.ActualSHA256), html.EscapeString(shortDigest))
	}
	b.WriteString(`</tbody></table></div></div>`)

	// 3. Pre-Upgrade Rollback Snapshots (`WP_Rollback` Parity)
	b.WriteString(`<div class="rg-update-core-section" id="rg-v29-snapshots"><h2>Pre-Upgrade Rollback Snapshots</h2>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/update-core" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="create_upgrade_snapshot"><label for="rg-snap-lbl" class="screen-reader-text">Snapshot label</label><input type="text" id="rg-snap-lbl" name="snapshot_label" placeholder="Before major plugin update"> <button type="submit" class="button">Create Rollback Snapshot</button></form>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	if len(snapshots) == 0 {
		b.WriteString(`<p class="description">No upgrade snapshots recorded yet. Snapshots are created automatically during safe upgrades and scheduled auto-update batches.</p>`)
	} else {
		b.WriteString(`<table class="wp-list-table widefat striped"><caption class="screen-reader-text">Saved upgrade rollback snapshots</caption><thead><tr><th scope="col">Snapshot ID</th><th scope="col">Label</th><th scope="col">Active Theme</th><th scope="col">Created</th><th scope="col">Action</th></tr></thead><tbody>`)
		for _, sn := range snapshots {
			fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>%s</td><td><code>%s</code></td><td>%s</td><td><form method="post" action="%s/update-core" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="rollback_upgrade_snapshot"><input type="hidden" name="snapshot_id" value="%s"><button type="submit" class="button button-small">Rollback</button></form></td></tr>`,
				html.EscapeString(sn.ID), html.EscapeString(sn.Label), html.EscapeString(sn.ActiveThemeID), html.EscapeString(sn.CreatedAt.Format("2006-01-02 15:04:05 UTC")),
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(sn.ID))
		}
		b.WriteString(`</tbody></table>`)
	}
	b.WriteString(`</div>`)

	// 4. Must-Use (`mu-plugins`) & Drop-Ins Inspector
	b.WriteString(`<div class="rg-update-core-section" id="rg-v29-dropins"><h2>Must-Use Plugins &amp; Drop-Ins</h2>`)
	b.WriteString(`<table class="wp-list-table widefat striped"><caption class="screen-reader-text">Drop-ins and Must-Use extensions</caption><thead><tr><th scope="col">Drop-In / MU-Plugin</th><th scope="col">Kind</th><th scope="col">Status</th><th scope="col">Description</th></tr></thead><tbody>`)
	for _, di := range dropIns {
		fmt.Fprintf(&b, `<tr><td><code>%s</code><br><strong>%s</strong></td><td><code>%s</code></td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(di.Filename), html.EscapeString(di.Title), html.EscapeString(di.Kind), html.EscapeString(di.StatusLabel), html.EscapeString(di.Description))
	}
	b.WriteString(`</tbody></table></div>`)
	return b.String()
}

// ============================================================================
// Suite 3 UI: WordPress 6.5+ DataViews Workspace (`/admin/dataviews`)
// Responsive Sortable Table + Card Grid + List + Density + Saved Views
// ============================================================================

type dataViewRow struct {
	ID         string
	Title      string
	Subtitle   string
	Status     string
	Author     string
	Category   string
	UpdatedISO string
	UpdatedNum int64
	EditURL    string
	ResetSlug  string
}

func (p *Panel) serveWPDataViewsScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "dataviews" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "cms.list", "cms", "edit_posts"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		dataset := firstNonEmpty(r.FormValue("dataset"), "cms:post")
		var err error
		msg := "DataViews updated."
		switch r.FormValue("_intent") {
		case "save_view":
			perPage, _ := strconv.Atoi(r.FormValue("per_page"))
			_, err = p.SaveDataView(ctx, pr, SavedDataView{
				Name:          r.FormValue("view_name"),
				Dataset:       dataset,
				Layout:        r.FormValue("layout"),
				Density:       r.FormValue("density"),
				SortField:     r.FormValue("sort"),
				SortDir:       r.FormValue("dir"),
				StatusFilter:  r.FormValue("status"),
				Search:        r.FormValue("q"),
				PerPage:       perPage,
				HiddenColumns: r.Form["hidden_columns"],
			})
			msg = "Saved custom DataView preset."
		case "delete_view":
			err = p.DeleteSavedDataView(ctx, pr, dataset, r.FormValue("view_id"))
			msg = "Deleted saved DataView preset."
		case "bulk_quick_edit":
			cType := strings.TrimPrefix(dataset, "cms:")
			if cType == "" || cType == dataset {
				cType = "post"
			}
			var addTerms []string
			if tm := strings.TrimSpace(r.FormValue("bulk_term_id")); tm != "" {
				addTerms = []string{tm}
			}
			n, bErr := p.BulkQuickEditContent(ctx, pr, cType, r.Form["row_ids"], r.FormValue("bulk_status"), r.FormValue("bulk_author"), addTerms)
			err = bErr
			msg = fmt.Sprintf("Bulk updated %d item(s).", n)
		case "reset_template":
			_, err = p.ResetThemeTemplateToDefault(ctx, pr, "", r.FormValue("template_slug"))
			msg = "Reset template customization to default."
		}
		target := p.prefix + "/dataviews?dataset=" + url.QueryEscape(dataset)
		if err != nil {
			http.Redirect(w, r, target+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, target+"&flash="+url.QueryEscape(msg), http.StatusSeeOther)
		return true
	}

	dataset := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dataset")))
	if dataset == "" {
		dataset = "cms:post"
	}
	views := p.ListSavedDataViews(pr, dataset)
	activeView := views[0]
	if vid := strings.TrimSpace(r.URL.Query().Get("view")); vid != "" {
		for _, v := range views {
			if v.ID == vid {
				activeView = v
				break
			}
		}
	}
	if l := strings.TrimSpace(r.URL.Query().Get("layout")); l == "table" || l == "grid" || l == "list" {
		activeView.Layout = l
	}
	if d := strings.TrimSpace(r.URL.Query().Get("density")); d == "compact" || d == "comfortable" || d == "spacious" {
		activeView.Density = d
	}
	if s := strings.TrimSpace(r.URL.Query().Get("sort")); s != "" {
		activeView.SortField = s
	}
	if dir := strings.TrimSpace(r.URL.Query().Get("dir")); dir == "asc" || dir == "desc" {
		activeView.SortDir = dir
	}
	if st := strings.TrimSpace(r.URL.Query().Get("status")); st != "" {
		activeView.StatusFilter = st
	}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		activeView.Search = q
	}
	if r.URL.Query().Has("hide_col") {
		activeView.HiddenColumns = r.URL.Query()["hide_col"]
	}

	lctx := p.buildV5LayoutContext(r, pr, "dataviews", "DataViews Explorer", csrfToken, flash, flashErr)
	body := p.renderWPDataViewsScreenHTML(pr, tid, dataset, activeView, views, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) collectDataViewRows(pr *Principal, tid, dataset string, view SavedDataView) []dataViewRow {
	var rows []dataViewRow
	switch dataset {
	case "templates":
		activeTheme := p.ActiveThemeForTenant(tid)
		for _, tpl := range p.ListThemeTemplates(tid, activeTheme.ID) {
			if view.Search != "" && !strings.Contains(strings.ToLower(tpl.Title+" "+tpl.Slug+" "+tpl.Description), strings.ToLower(view.Search)) {
				continue
			}
			source := "theme"
			if tpl.PluginSlug != "" {
				source = "plugin:" + tpl.PluginSlug
			}
			if tpl.Customized {
				source += " (customized)"
			}
			resetSlug := ""
			if tpl.Customized {
				resetSlug = tpl.Slug
			}
			rows = append(rows, dataViewRow{
				ID:         tpl.Slug,
				Title:      tpl.Title,
				Subtitle:   tpl.Description,
				Status:     tpl.Kind,
				Author:     source,
				Category:   firstNonEmpty(tpl.Area, "general"),
				UpdatedISO: tpl.UpdatedAt.UTC().Format("2006-01-02"),
				UpdatedNum: tpl.UpdatedAt.Unix(),
				EditURL:    p.prefix + "/site-editor?template=" + url.QueryEscape(tpl.Slug),
				ResetSlug:  resetSlug,
			})
		}
	case "patterns":
		for _, pat := range p.ListAllPatterns(tid, "") {
			if view.Search != "" && !strings.Contains(strings.ToLower(pat.Title+" "+pat.Slug), strings.ToLower(view.Search)) {
				continue
			}
			syncLbl := "unsynced"
			if pat.Synced {
				syncLbl = "synced"
			}
			rows = append(rows, dataViewRow{
				ID:         pat.Slug,
				Title:      pat.Title,
				Subtitle:   pat.Description,
				Status:     syncLbl,
				Author:     firstNonEmpty(pat.PluginSlug, "theme"),
				Category:   strings.Join(pat.Categories, ", "),
				UpdatedISO: pat.UpdatedAt.UTC().Format("2006-01-02"),
				UpdatedNum: pat.UpdatedAt.Unix(),
				EditURL:    p.prefix + "/patterns",
			})
		}
	default:
		cType := strings.TrimPrefix(dataset, "cms:")
		if cType == "" || cType == dataset {
			cType = "post"
		}
		res := p.QueryContent(pr, ContentListQuery{
			TenantID:    tid,
			ContentType: cType,
			Status:      view.StatusFilter,
			Search:      view.Search,
			SortField:   view.SortField,
			SortDesc:    view.SortDir != "asc",
			Page:        1,
			PerPage:     max(20, view.PerPage),
		})
		termNames := make(map[string]string)
		for _, tm := range p.listTerms(tid, "") {
			termNames[tm.ID] = tm.Name
		}
		for _, it := range res.Items {
			var tLabels []string
			for _, tidRef := range it.TermIDs {
				if nm := termNames[tidRef]; nm != "" {
					tLabels = append(tLabels, nm)
				}
			}
			rows = append(rows, dataViewRow{
				ID:         it.ID,
				Title:      it.Title,
				Subtitle:   firstNonEmpty(it.Excerpt, "/"+it.Slug),
				Status:     string(it.Status),
				Author:     firstNonEmpty(it.AuthorID, "admin"),
				Category:   strings.Join(tLabels, ", "),
				UpdatedISO: it.UpdatedAt.UTC().Format("2006-01-02 15:04"),
				UpdatedNum: it.UpdatedAt.Unix(),
				EditURL:    fmt.Sprintf("%s/cms/%s/%s", p.prefix, url.PathEscape(cType), url.PathEscape(it.ID)),
			})
		}
	}
	return rows
}

func (p *Panel) renderWPDataViewsScreenHTML(pr *Principal, tid, dataset string, view SavedDataView, savedViews []SavedDataView, csrfToken string) string {
	rows := p.collectDataViewRows(pr, tid, dataset, view)
	hiddenCol := func(col string) bool {
		return slices.Contains(view.HiddenColumns, col)
	}

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v29-dataviews">`)
	b.WriteString(`<h1 class="wp-heading-inline">DataViews</h1><hr class="wp-header-end">`)

	// Dataset & Saved Views Switcher
	b.WriteString(`<nav class="nav-tab-wrapper wp-clearfix" aria-label="DataViews datasets">`)
	for _, ds := range [][2]string{
		{"cms:post", "Posts"},
		{"cms:page", "Pages"},
		{"templates", "Templates (FSE + Plugin)"},
		{"patterns", "Block Patterns"},
	} {
		cls := "nav-tab"
		aria := ""
		if dataset == ds[0] {
			cls = "nav-tab nav-tab-active"
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<a href="%s/dataviews?dataset=%s" class="%s"%s>%s</a>`,
			html.EscapeString(p.prefix), url.QueryEscape(ds[0]), cls, aria, html.EscapeString(ds[1]))
	}
	b.WriteString(`</nav>`)

	// Saved View Presets Pills
	b.WriteString(`<div class="subsubsub rg-dv-saved-views" role="region" aria-label="Saved DataViews">`)
	for i, sv := range savedViews {
		if i > 0 {
			b.WriteString(` | `)
		}
		fmt.Fprintf(&b, `<a href="%s/dataviews?dataset=%s&amp;view=%s">%s <span class="count">(%s &middot; %s)</span></a>`,
			html.EscapeString(p.prefix), url.QueryEscape(dataset), url.QueryEscape(sv.ID),
			html.EscapeString(sv.Name), html.EscapeString(sv.Layout), html.EscapeString(sv.Density))
		if !sv.IsDefault {
			fmt.Fprintf(&b, ` <form method="post" action="%s/dataviews" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="dataset" value="%s"><input type="hidden" name="_intent" value="delete_view"><input type="hidden" name="view_id" value="%s"><button type="submit" class="button-link-delete" aria-label="Delete view %s">&times;</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(dataset), html.EscapeString(sv.ID), html.EscapeString(sv.Name))
		}
	}
	b.WriteString(`</div><div class="clear"></div>`)

	// Composite Accessible Toolbar (`modern-web-guidance`: `toolbar` with `focusgroup="toolbar wrap"`, `role="group"`, `role="separator"`, `aria-pressed`)
	b.WriteString(`<div class="rg-dv-controls-bar">`)
	b.WriteString(`<div role="toolbar" focusgroup="toolbar wrap" aria-label="DataViews layout and density controls" aria-controls="rg-dataviews-stage" class="rg-dv-toolbar">`)
	b.WriteString(`<div role="group" aria-label="Layout" class="rg-dv-btn-group">`)
	for _, lay := range [][2]string{{"table", "Table"}, {"grid", "Grid"}, {"list", "List"}} {
		pressed := "false"
		if view.Layout == lay[0] {
			pressed = "true"
		}
		fmt.Fprintf(&b, `<button type="button" class="button rg-dv-toggle-btn" data-rg-dv-layout="%s" aria-pressed="%s">%s</button>`,
			lay[0], pressed, lay[1])
	}
	b.WriteString(`</div>`)
	b.WriteString(`<span role="separator" aria-orientation="vertical" class="rg-dv-sep"></span>`)
	b.WriteString(`<div role="group" aria-label="Density" class="rg-dv-btn-group">`)
	for _, den := range [][2]string{{"compact", "Compact"}, {"comfortable", "Comfortable"}, {"spacious", "Spacious"}} {
		pressed := "false"
		if view.Density == den[0] {
			pressed = "true"
		}
		fmt.Fprintf(&b, `<button type="button" class="button rg-dv-toggle-btn" data-rg-dv-density="%s" aria-pressed="%s">%s</button>`,
			den[0], pressed, den[1])
	}
	b.WriteString(`</div></div>`)

	// Filter + Search Form
	fmt.Fprintf(&b, `<form method="get" action="%s/dataviews" class="rg-dv-filter-form"><input type="hidden" name="dataset" value="%s"><input type="hidden" name="layout" value="%s"><input type="hidden" name="density" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(dataset), html.EscapeString(view.Layout), html.EscapeString(view.Density))
	fmt.Fprintf(&b, `<label for="rg-dv-q" class="screen-reader-text">Search items</label><input type="search" id="rg-dv-q" name="q" value="%s" placeholder="Filter %s…"> `,
		html.EscapeString(view.Search), html.EscapeString(dataset))
	b.WriteString(`<button type="submit" class="button">Filter</button></form>`)
	b.WriteString(`</div>`)

	// Single polite status region OUTSIDE both toolbar and table (`sortable-table` & `toolbar` rule)
	b.WriteString(`<p id="rg-dv-live-status" class="screen-reader-text" role="status"></p>`)

	// Save Custom View & Column Visibility Drawer
	b.WriteString(`<details class="rg-v29-details"><summary>Column Visibility &amp; Save Custom View</summary>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/dataviews" class="rg-v29-inline-grid"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_view"><input type="hidden" name="dataset" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(dataset))
	b.WriteString(`<label>View Name <input type="text" name="view_name" placeholder="Editorial Triage" required></label>`)
	fmt.Fprintf(&b, `<label>Layout <select name="layout"><option value="table"%s>Table</option><option value="grid"%s>Grid</option><option value="list"%s>List</option></select></label>`,
		selAttr(view.Layout == "table"), selAttr(view.Layout == "grid"), selAttr(view.Layout == "list"))
	fmt.Fprintf(&b, `<label>Density <select name="density"><option value="compact"%s>Compact</option><option value="comfortable"%s>Comfortable</option><option value="spacious"%s>Spacious</option></select></label>`,
		selAttr(view.Density == "compact"), selAttr(view.Density == "comfortable"), selAttr(view.Density == "spacious"))
	b.WriteString(`<fieldset><legend>Hide Columns</legend>`)
	for _, col := range [][2]string{{"status", "Status"}, {"author", "Author/Source"}, {"category", "Category/Area"}, {"updated", "Updated"}} {
		chk := ""
		if hiddenCol(col[0]) {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<label><input type="checkbox" name="hidden_columns" value="%s"%s> %s</label> `, col[0], chk, col[1])
	}
	b.WriteString(`</fieldset>`)
	b.WriteString(`<div><button type="submit" class="button button-primary">Save Custom View</button></div></form></details>`)

	// Reactive Stage (`design-token-reactivity`: `data-density` selector baseline + `--dv-density` style-query token)
	fmt.Fprintf(&b, `<div id="rg-dataviews-stage" class="rg-dv-stage rg-dv-density-%s" data-density="%s" data-layout="%s">`,
		html.EscapeString(view.Density), html.EscapeString(view.Density), html.EscapeString(view.Layout))

	isCMS := strings.HasPrefix(dataset, "cms:")
	if isCMS {
		fmt.Fprintf(&b, `<form method="post" action="%s/dataviews" id="rg-dv-bulk-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="bulk_quick_edit"><input type="hidden" name="dataset" value="%s">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(dataset))
		b.WriteString(`<div class="tablenav top rg-dv-bulk-bar"><label for="rg-dv-bulk-status"><strong>Bulk Quick-Edit Selected:</strong></label> `)
		b.WriteString(`<select id="rg-dv-bulk-status" name="bulk_status"><option value="">&mdash; No Status Change &mdash;</option><option value="published">Published</option><option value="draft">Draft</option><option value="in_review">Pending Review</option><option value="trash">Trash</option></select> `)
		b.WriteString(`<input type="text" name="bulk_author" placeholder="Set author ID (optional)"> `)
		b.WriteString(`<button type="submit" class="button">Apply Bulk Quick-Edit</button></div>`)
	}

	// 1. Table Layout (`responsive-table` + `sortable-table`)
	b.WriteString(`<div class="rg-dv-pane rg-dv-pane-table">`)
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-dv-table-caption" class="rg-dv-table-wrapper">`)
	b.WriteString(`<table id="rg-dv-table" class="wp-list-table widefat striped rg-dv-table">`)
	fmt.Fprintf(&b, `<caption id="rg-dv-table-caption" class="screen-reader-text">DataViews items for %s</caption>`, html.EscapeString(dataset))
	b.WriteString(`<thead><tr>`)
	if isCMS {
		b.WriteString(`<th scope="col" class="check-column"><input type="checkbox" data-rg-select-all="row_ids" aria-label="Select all items"></th>`)
	}
	writeSortableTH := func(field, label, colType string) {
		ariaSort := ""
		if view.SortField == field || (view.SortField == "" && field == "updated_at") {
			if view.SortDir == "asc" {
				ariaSort = ` aria-sort="ascending"`
			} else {
				ariaSort = ` aria-sort="descending"`
			}
		}
		fmt.Fprintf(&b, `<th scope="col" data-type="%s"%s><button type="button" class="rg-dv-sort-btn" commandfor="rg-dv-table" command="--sort" aria-description="Sortable">%s <span class="rg-sort-glyph" aria-hidden="true"></span></button></th>`,
			html.EscapeString(colType), ariaSort, html.EscapeString(label))
	}
	writeSortableTH("title", "Title", "text")
	if !hiddenCol("status") {
		writeSortableTH("status", "Status", "text")
	}
	if !hiddenCol("author") {
		writeSortableTH("author", "Author / Source", "text")
	}
	if !hiddenCol("category") {
		b.WriteString(`<th scope="col">Category / Area</th>`)
	}
	if !hiddenCol("updated") {
		writeSortableTH("updated_at", "Updated", "number")
	}
	b.WriteString(`<th scope="col">Actions</th></tr></thead><tbody>`)
	for _, r := range rows {
		b.WriteString(`<tr>`)
		if isCMS {
			fmt.Fprintf(&b, `<td class="check-column"><input type="checkbox" name="row_ids" value="%s" aria-label="Select %s"></td>`,
				html.EscapeString(r.ID), html.EscapeString(r.Title))
		}
		fmt.Fprintf(&b, `<th scope="row" class="rg-dv-row-header"><a href="%s"><strong>%s</strong></a><div class="description">%s</div></th>`,
			html.EscapeString(r.EditURL), html.EscapeString(r.Title), html.EscapeString(r.Subtitle))
		if !hiddenCol("status") {
			fmt.Fprintf(&b, `<td><span class="rg-status-pill">%s</span></td>`, html.EscapeString(r.Status))
		}
		if !hiddenCol("author") {
			fmt.Fprintf(&b, `<td>%s</td>`, html.EscapeString(r.Author))
		}
		if !hiddenCol("category") {
			fmt.Fprintf(&b, `<td>%s</td>`, html.EscapeString(firstNonEmpty(r.Category, "—")))
		}
		if !hiddenCol("updated") {
			fmt.Fprintf(&b, `<td data-value="%d">%s</td>`, r.UpdatedNum, html.EscapeString(r.UpdatedISO))
		}
		fmt.Fprintf(&b, `<td><a class="button button-small" href="%s">Open</a>`, html.EscapeString(r.EditURL))
		if r.ResetSlug != "" && !isCMS {
			fmt.Fprintf(&b, ` <form method="post" action="%s/dataviews" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="reset_template"><input type="hidden" name="dataset" value="templates"><input type="hidden" name="template_slug" value="%s"><button type="submit" class="button button-small">Reset</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(r.ResetSlug))
		}
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table></div></div>`)

	// 2. Grid Layout
	b.WriteString(`<div class="rg-dv-pane rg-dv-pane-grid"><div class="rg-dv-card-grid">`)
	for _, r := range rows {
		b.WriteString(`<article class="postbox rg-dv-card"><div class="inside">`)
		fmt.Fprintf(&b, `<h3><a href="%s">%s</a></h3><p class="description">%s</p>`,
			html.EscapeString(r.EditURL), html.EscapeString(r.Title), html.EscapeString(r.Subtitle))
		fmt.Fprintf(&b, `<p><span class="rg-status-pill">%s</span> &middot; %s &middot; %s</p></div></article>`,
			html.EscapeString(r.Status), html.EscapeString(r.Author), html.EscapeString(r.UpdatedISO))
	}
	b.WriteString(`</div></div>`)

	// 3. List Layout
	b.WriteString(`<div class="rg-dv-pane rg-dv-pane-list"><ul class="rg-dv-compact-list">`)
	for _, r := range rows {
		fmt.Fprintf(&b, `<li class="rg-dv-list-item"><a href="%s"><strong>%s</strong></a> <span class="rg-status-pill">%s</span> <span class="description">%s (%s)</span></li>`,
			html.EscapeString(r.EditURL), html.EscapeString(r.Title), html.EscapeString(r.Status), html.EscapeString(r.Author), html.EscapeString(r.UpdatedISO))
	}
	b.WriteString(`</ul></div>`)

	if isCMS {
		b.WriteString(`</form>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func selAttr(cond bool) string {
	if cond {
		return " selected"
	}
	return ""
}
