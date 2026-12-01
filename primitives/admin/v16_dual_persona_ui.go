package admin

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// ============================================================================
// V16 Dual-Persona UI & API Routes:
// - Appearance -> Admin Branding & White-Labeling (/admin/white-label)
// - Live Customizer Isolated Same-Origin Preview Frame (/admin/customize/preview-frame)
// - WCAG 2.1 Contrast Summary, Multi-Revision Rollback & Theme .zip Export Controls
// - JSON/Binary APIs (/admin/api/themes/export.zip, /revisions, /rollback, /reset, /contrast, /white-label)
// ============================================================================

func (p *Panel) renderContrastSummaryHTML(checks []ThemeContrastCheck, allPass bool) string {
	if len(checks) == 0 {
		return ""
	}
	var b strings.Builder
	statusCls := "rg-wcag-summary is-pass"
	headline := "WCAG 2.1 AA Verified"
	if !allPass {
		statusCls = "rg-wcag-summary is-warn"
		headline = "WCAG Contrast Attention Needed"
	}
	fmt.Fprintf(&b, `<div class="%s" role="status" aria-live="polite"><div class="rg-wcag-summary-head"><strong>%s</strong></div><ul class="rg-wcag-list">`,
		statusCls, html.EscapeString(headline))
	for _, chk := range checks {
		badgeCls := "rg-wcag-pill is-pass"
		if !chk.Passes {
			badgeCls = "rg-wcag-pill is-fail"
		}
		fmt.Fprintf(&b, `<li><span>%s / %s (%s)</span> <span class="%s">%.2f:1 (%s)</span></li>`,
			html.EscapeString(chk.ForegroundName),
			html.EscapeString(chk.BackgroundName),
			html.EscapeString(chk.Mode),
			badgeCls,
			chk.Ratio,
			html.EscapeString(chk.Level))
	}
	b.WriteString(`</ul></div>`)
	return b.String()
}

func (p *Panel) renderCustomizerGovernanceSectionHTML(tid, themeID, openAttr string) string {
	snap := p.ResolveTenantThemeSnapshot(tid, themeID, true)
	revs := p.ListThemeRevisions(tid, themeID)

	var b strings.Builder
	fmt.Fprintf(&b, `<details class="rg-cust-accordion" name="rg-customizer-panel"%s><summary><span class="accordion-section-title">Accessibility, Revisions &amp; Export</span></summary><div class="rg-cust-section-body">`, openAttr)
	if snap.ParentThemeID != "" {
		fmt.Fprintf(&b, `<p class="description">Child theme inheriting from <code>%s</code> (%s).</p>`,
			html.EscapeString(snap.ParentThemeID), html.EscapeString(strings.Join(snap.InheritanceChain, " -> ")))
	}
	b.WriteString(p.renderContrastSummaryHTML(snap.ContrastChecks, snap.ContrastPasses))

	b.WriteString(`<div class="rg-cust-export-actions">`)
	fmt.Fprintf(&b, `<a class="button button-small" href="%s/api/themes/export.zip?theme=%s">Export Theme (.zip)</a> `,
		html.EscapeString(p.prefix), url.QueryEscape(themeID))
	fmt.Fprintf(&b, `<a class="button button-small" href="%s/api/site-editor/theme.json?theme=%s">Export theme.json</a> `,
		html.EscapeString(p.prefix), url.QueryEscape(themeID))
	b.WriteString(`<button type="submit" name="_intent" value="reset_customizations" class="button button-small button-link-delete">Reset to Theme Defaults</button>`)
	b.WriteString(`</div>`)

	if len(revs) > 0 {
		b.WriteString(`<div class="rg-cust-revisions-box"><label class="rg-se-field" for="rg-cust-rev-select"><span>Revision History</span><select id="rg-cust-rev-select" name="rollback_revision_id">`)
		limit := len(revs)
		if limit > 12 {
			limit = 12
		}
		for i := 0; i < limit; i++ {
			rv := revs[i]
			label := fmt.Sprintf("%s — %s", rv.CreatedAt.UTC().Format("2006-01-02 15:04:05"), rv.Summary)
			if rv.AuthorName != "" {
				label += " (" + rv.AuthorName + ")"
			}
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(rv.RevisionID), html.EscapeString(label))
		}
		b.WriteString(`</select></label><button type="submit" name="_intent" value="rollback_revision" class="button button-small">Rollback Selected Revision</button></div>`)
	} else {
		b.WriteString(`<p class="description">Publish a customization to start tracking 1-click rollback revisions.</p>`)
	}

	b.WriteString(`</div></details>`)
	return b.String()
}

// serveV16CustomizerPreviewFrame serves GET /admin/customize/preview-frame inside a same-origin
// <iframe> (setting frame-ancestors 'self' and X-Frame-Options: SAMEORIGIN while preserving
// strict script-src 'self'; style-src 'self'). This eliminates public theme CSS bleed into Admin chrome!
func (p *Panel) serveV16CustomizerPreviewFrame(w http.ResponseWriter, r *http.Request, pr *Principal) {
	tid := effectiveTenantID(pr, true)
	thID := Slugify(r.URL.Query().Get("theme"))
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	includeDraft := r.URL.Query().Get("draft") != "0"
	snap := p.ResolveTenantThemeSnapshot(tid, thID, includeDraft)
	cust := p.GetCustomizerState(tid, thID, includeDraft)
	posts := p.ListContent(tid, "post", string(StatusPublished), "")

	// Override frame-ancestors specifically for this authenticated same-origin preview frame
	h := w.Header()
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Content-Security-Policy",
		"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'self'; form-action 'self'")
	h.Set("Cache-Control", "private, no-store")

	schemeMode := "light dark"
	tone := p.lookupThemeForTenant(tid, thID).PaletteTone
	if qScheme := strings.TrimSpace(r.URL.Query().Get("color_scheme")); qScheme == "dark" || qScheme == "light" {
		schemeMode = qScheme
		tone = qScheme
	} else if tone == "dark" {
		schemeMode = "dark"
	} else if snap.ResolvedStyles.ColorSchemeMode != "" {
		schemeMode = snap.ResolvedStyles.ColorSchemeMode
	}
	if tone == "" {
		tone = "light"
	}

	draftQuery := ""
	if includeDraft {
		draftQuery = "&draft=1"
	}
	cssHref := fmt.Sprintf("%s/site-editor/theme.css?theme=%s%s&ver=%s",
		p.prefix, url.QueryEscape(thID), draftQuery, url.QueryEscape(snap.VersionHash))
	_, jsVer := embeddedAssetVerOnce()
	jsHref := fmt.Sprintf("%s/assets/admin.js?ver=%s", p.prefix, jsVer)

	var b strings.Builder
	fmt.Fprintf(&b, `<!DOCTYPE html><html lang="en" data-rg-theme="%s" data-raw-theme="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">`,
		html.EscapeString(tone), html.EscapeString(tone))
	fmt.Fprintf(&b, `<meta name="color-scheme" content="%s">`, html.EscapeString(schemeMode))
	fmt.Fprintf(&b, `<title>%s — Live Preview</title>`, html.EscapeString(cust.SiteTitle))
	fmt.Fprintf(&b, `<link id="rg-theme-preview-stylesheet" rel="stylesheet" href="%s">`, html.EscapeString(cssHref))
	fmt.Fprintf(&b, `<script src="%s" defer></script>`, html.EscapeString(jsHref))
	hdrMediaHTML, bgMediaHTML := p.RenderPublicCustomizerMediaBannerHTML(r.Context(), tid, thID, includeDraft, func(s string) string { return "#preview" })
	b.WriteString(`</head><body class="wp-block-theme-body" data-rg-preview-frame="true">`)
	b.WriteString(bgMediaHTML)
	b.WriteString(`<div class="wp-site-blocks">`)

	// Header (executes custom template part if provided, else semantic header with live bind hooks)
	var navHTML strings.Builder
	if prim, ok := p.ResolveMenuForLocation(tid, "primary"); ok && len(prim.Items) > 0 {
		navHTML.WriteString(renderPublicMenuListHTML(prim.Items, "/"))
	} else {
		navHTML.WriteString(`<ul class="wp-nav-menu"><li><a href="#preview" aria-current="page">Home</a></li></ul>`)
	}
	hdrBanner := p.RenderPublicWidgetAreaHTML(tid, "header-banner", func(s string) string { return "#preview" })
	sidebarHTML := p.RenderPublicWidgetAreaHTML(tid, "primary-sidebar", func(s string) string { return "#preview" })
	mainPostsHTML := p.renderPublicPostArchiveHTML(func(s string) string { return "#preview" }, cust.SiteTitle, cust.Tagline, "", posts, 1, 4)

	tagHidden := ""
	if !cust.DisplayHeaderText {
		tagHidden = " hidden"
	}
	defaultHeader := fmt.Sprintf(`<header class="wp-block-template-header"><div class="wp-block-header-inner"><div><p class="wp-block-site-title"><a href="#preview" data-rg-cust-target="site-title">%s</a></p><p class="wp-block-site-tagline" data-rg-cust-target="tagline"%s>%s</p></div><nav class="wp-block-navigation" aria-label="Primary">%s</nav></div></header>`,
		html.EscapeString(cust.SiteTitle), tagHidden, html.EscapeString(cust.Tagline), navHTML.String())

	if customHdr := ExecuteThemeTemplateSlots(snap.ResolvedParts["header.html"], map[string]string{
		"site_title":   `<span data-rg-cust-target="site-title">` + html.EscapeString(cust.SiteTitle) + `</span>`,
		"site_tagline": `<span data-rg-cust-target="tagline">` + html.EscapeString(cust.Tagline) + `</span>`,
		"home_url":     "#preview",
		"nav_primary":  navHTML.String(),
	}); customHdr != "" {
		b.WriteString(customHdr)
	} else {
		b.WriteString(defaultHeader)
	}

	if hdrMediaHTML != "" {
		b.WriteString(hdrMediaHTML)
	}
	if hdrBanner != "" {
		b.WriteString(hdrBanner)
	}

	if sidebarHTML != "" {
		b.WriteString(`<div class="rg-public-content-grid"><main class="wp-block-main">`)
		b.WriteString(mainPostsHTML)
		b.WriteString(`</main><aside class="rg-public-primary-sidebar" aria-label="Primary Sidebar">`)
		b.WriteString(sidebarHTML)
		b.WriteString(`</aside></div>`)
	} else {
		b.WriteString(`<main class="wp-block-main">`)
		b.WriteString(mainPostsHTML)
		b.WriteString(`</main>`)
	}

	f1 := p.RenderPublicWidgetAreaHTML(tid, "footer-1", func(s string) string { return "#preview" })
	f2 := p.RenderPublicWidgetAreaHTML(tid, "footer-2", func(s string) string { return "#preview" })
	f3 := p.RenderPublicWidgetAreaHTML(tid, "footer-3", func(s string) string { return "#preview" })
	var footerWidgets string
	if f1 != "" || f2 != "" || f3 != "" {
		footerWidgets = `<div class="wp-block-footer-widgets">` + f1 + f2 + f3 + `</div>`
	}
	defaultFooter := fmt.Sprintf(`<footer class="wp-block-template-footer">%s<div class="wp-block-footer-inner"><span data-rg-cust-target="footer-credit">%s</span><span>Live Customizer Preview</span></div></footer>`,
		footerWidgets, html.EscapeString(cust.FooterCreditText))
	if customFtr := ExecuteThemeTemplateSlots(snap.ResolvedParts["footer.html"], map[string]string{
		"footer_widgets": footerWidgets,
		"footer_credit":  `<span data-rg-cust-target="footer-credit">` + html.EscapeString(cust.FooterCreditText) + `</span>`,
	}); customFtr != "" {
		b.WriteString(customFtr)
	} else {
		b.WriteString(defaultFooter)
	}

	b.WriteString(`</div></body></html>`)
	writeHTML(w, http.StatusOK, b.String())
}

// renderAdminWhiteLabelScreenHTML renders Appearance -> Admin Branding (/admin/white-label)
// for zero-code agency white-labeling, default dark/light/high-contrast mode, and Admin @layer tokens.
func (p *Panel) renderAdminWhiteLabelScreenHTML(tid, csrfToken string) string {
	snap := p.ResolveAdminBackofficeSnapshot(tid)
	wl := snap.WhiteLabel

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Admin Branding &amp; White-Labeling</h1><hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Customize the back-office Admin experience for editors, clients, and agencies—brand title, emblem, login screen, footer credits, default light/dark/high-contrast mode, and <code>@layer overrides</code> design tokens—served via hashed virtual stylesheet <code>/admin/assets/admin-theme.css</code> with strict CSP.</p>`)

	b.WriteString(p.renderContrastSummaryHTML(snap.ContrastChecks, snap.ContrastPasses))

	fmt.Fprintf(&b, `<form method="post" action="%s/white-label" class="rg-whitelabel-form">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))

	b.WriteString(`<h2>Brand Identity &amp; Chrome</h2><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="wl-brand">Admin Brand Title</label></th><td><input id="wl-brand" class="regular-text" type="text" name="brand_title" value="%s"></td></tr>`, html.EscapeString(wl.BrandTitle))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="wl-mono">Emblem Monogram</label></th><td><input id="wl-mono" class="small-text" type="text" maxlength="4" name="logo_monogram" placeholder="AC" value="%s"> <span class="description">1–4 character badge rendered in the top toolbar and sign-in screen when no custom SVG is set.</span></td></tr>`, html.EscapeString(wl.LogoMonogram))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="wl-svg">Custom Emblem SVG</label></th><td><textarea id="wl-svg" class="large-text code" rows="3" name="logo_svg" placeholder="&lt;svg viewBox=&quot;0 0 24 24&quot;&gt;...&lt;/svg&gt;">%s</textarea><p class="description">Optional sanitized inline <code>&lt;svg&gt;</code> (scripts, event attributes, and external URLs are rejected).</p></td></tr>`, html.EscapeString(wl.LogoSVG))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="wl-login">Login Screen Heading</label></th><td><input id="wl-login" class="regular-text" type="text" name="login_heading" value="%s"></td></tr>`, html.EscapeString(wl.LoginHeading))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="wl-foot-l">Footer Left Credit</label></th><td><input id="wl-foot-l" class="regular-text" type="text" name="footer_left_text" placeholder="Thank you for creating with Acme Studio." value="%s"></td></tr>`, html.EscapeString(wl.FooterLeftText))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="wl-foot-r">Footer Right Label</label></th><td><input id="wl-foot-r" class="regular-text" type="text" name="footer_right_text" placeholder="Studio v2.0" value="%s"></td></tr>`, html.EscapeString(wl.FooterRightText))

	chkHide := ""
	if wl.HideRawGoBranding {
		chkHide = " checked"
	}
	fmt.Fprintf(&b, `<tr><th scope="row">White-Label Mode</th><td><label for="wl-hide"><input id="wl-hide" type="checkbox" name="hide_rawgo_branding" value="true"%s> Hide default RawGo title suffix, About menu, and footer badge</label></td></tr>`, chkHide)

	b.WriteString(`<tr><th scope="row"><label for="wl-mode">Default Admin Appearance Mode</label></th><td><select id="wl-mode" name="default_theme_mode">`)
	for _, opt := range [][2]string{
		{"light", "Light (Classic)"},
		{"dark", "Dark Mode"},
		{"system", "Follow System Preference (light-dark)"},
		{"high-contrast", "High Contrast (WCAG AAA+)"},
	} {
		sel := ""
		if wl.DefaultThemeMode == opt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], sel, html.EscapeString(opt[1]))
	}
	b.WriteString(`</select> <span class="description">Individual users can override their personal mode under Profile.</span></td></tr>`)
	b.WriteString(`</tbody></table>`)

	b.WriteString(`<h2>Back-Office Design Tokens (<code>@layer overrides</code>)</h2><table class="form-table" role="presentation"><tbody>`)
	for _, tok := range [][4]string{
		{"wl-prim", "primary_color", "Primary Accent (--wp-primary)", wl.PrimaryColor},
		{"wl-prim-h", "primary_hover_color", "Primary Hover (--wp-primary-hover)", wl.PrimaryHoverColor},
		{"wl-chrome", "chrome_bg", "Sidebar & Topbar Background (--wp-chrome)", wl.ChromeBg},
		{"wl-chrome-s", "chrome_sub_bg", "Submenu Background (--wp-chrome-sub)", wl.ChromeSubBg},
		{"wl-surf", "surface_color", "Card / Surface Background (--wp-surface)", wl.SurfaceColor},
		{"wl-canv", "canvas_color", "Workspace Canvas (--wp-canvas)", wl.CanvasColor},
		{"wl-txt", "text_color", "Body Text (--wp-text)", wl.TextColor},
		{"wl-bdr", "border_color", "Border Color (--wp-border)", wl.BorderColor},
	} {
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="%s">%s</label></th><td><input id="%s" class="regular-text code" type="text" name="%s" value="%s" placeholder="#2271b1"></td></tr>`,
			tok[0], html.EscapeString(tok[2]), tok[0], tok[1], html.EscapeString(tok[3]))
	}
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="wl-css">Custom Admin CSS (<code>@layer overrides</code>)</label></th><td><textarea id="wl-css" class="large-text code" rows="5" name="custom_admin_css" spellcheck="false" placeholder=".wrap h1 { letter-spacing: -0.015em; }">%s</textarea><p class="description">Validated by RawGo's escape-aware lexical sanitizer and served with SHA-256 ETag <code>%s</code>.</p></td></tr>`,
		html.EscapeString(wl.CustomAdminCSS), html.EscapeString(snap.ETag))
	b.WriteString(`</tbody></table>`)

	b.WriteString(`<p class="submit"><button type="submit" name="_intent" value="save" class="button button-primary">Save Admin Branding</button> <button type="submit" name="_intent" value="reset" class="button">Reset to Defaults</button></p></form>`)
	return b.String()
}

func (p *Panel) serveV16WhiteLabelHTMLRoute(w http.ResponseWriter, r *http.Request, pr *Principal, csrfToken string) bool {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "white_label.view", "settings", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		if r.FormValue("_intent") == "reset" {
			if _, err := p.ResetWhiteLabelConfig(ctx, pr); err != nil {
				http.Redirect(w, r, p.prefix+"/white-label?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/white-label?flash="+url.QueryEscape("Reset Admin Branding to defaults."), http.StatusSeeOther)
			return true
		}
		in := AdminWhiteLabelConfig{
			BrandTitle:        r.FormValue("brand_title"),
			LogoMonogram:      r.FormValue("logo_monogram"),
			LogoSVG:           r.FormValue("logo_svg"),
			LoginHeading:      r.FormValue("login_heading"),
			FooterLeftText:    r.FormValue("footer_left_text"),
			FooterRightText:   r.FormValue("footer_right_text"),
			HideRawGoBranding: r.FormValue("hide_rawgo_branding") == "true",
			DefaultThemeMode:  r.FormValue("default_theme_mode"),
			PrimaryColor:      r.FormValue("primary_color"),
			PrimaryHoverColor: r.FormValue("primary_hover_color"),
			ChromeBg:          r.FormValue("chrome_bg"),
			ChromeSubBg:       r.FormValue("chrome_sub_bg"),
			SurfaceColor:      r.FormValue("surface_color"),
			CanvasColor:       r.FormValue("canvas_color"),
			TextColor:         r.FormValue("text_color"),
			BorderColor:       r.FormValue("border_color"),
			CustomAdminCSS:    r.FormValue("custom_admin_css"),
		}
		if _, err := p.SaveWhiteLabelConfig(ctx, pr, in); err != nil {
			http.Redirect(w, r, p.prefix+"/white-label?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, p.prefix+"/white-label?flash="+url.QueryEscape("Admin Branding & White-Labeling saved."), http.StatusSeeOther)
		return true
	}
	lctx := p.buildV5LayoutContext(r, pr, "white-label", "Admin Branding", csrfToken, r.URL.Query().Get("flash"), r.URL.Query().Get("err"))
	body := p.renderAdminWhiteLabelScreenHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) serveV16ThemeAPIRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// GET /admin/api/themes/export.zip?theme=<id>
	if len(segs) == 2 && segs[0] == "themes" && segs[1] == "export.zip" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "theme.export", "themes", "edit_theme_options"); err != nil {
			writeDomainError(w, err)
			return true
		}
		thID := Slugify(r.URL.Query().Get("theme"))
		if thID == "" {
			thID = p.ActiveThemeForTenant(tid).ID
		}
		zipBytes, err := p.ExportThemeBundleZip(tid, thID)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.zip"`, thID))
		w.Header().Set("Cache-Control", "private, no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(zipBytes)
		return true
	}

	// GET /admin/api/themes/revisions?theme=<id>
	if len(segs) == 2 && segs[0] == "themes" && segs[1] == "revisions" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "theme.revisions", "themes", "edit_theme_options"); err != nil {
			writeDomainError(w, err)
			return true
		}
		thID := Slugify(r.URL.Query().Get("theme"))
		writeJSON(w, http.StatusOK, map[string]any{
			"revisions": p.ListThemeRevisions(tid, thID),
		})
		return true
	}

	// POST /admin/api/themes/rollback
	if len(segs) == 2 && segs[0] == "themes" && segs[1] == "rollback" && r.Method == http.MethodPost {
		var body struct {
			ThemeID    string `json:"theme_id"`
			RevisionID string `json:"revision_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		rev, err := p.RollbackThemeRevision(ctx, pr, body.ThemeID, body.RevisionID)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revision": rev})
		return true
	}

	// POST /admin/api/themes/reset
	if len(segs) == 2 && segs[0] == "themes" && segs[1] == "reset" && r.Method == http.MethodPost {
		var body struct {
			ThemeID string `json:"theme_id"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&body)
		if err := p.ResetThemeCustomizations(ctx, pr, body.ThemeID); err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return true
	}

	// GET /admin/api/themes/contrast?theme=<id>&draft=1
	if len(segs) == 2 && segs[0] == "themes" && segs[1] == "contrast" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "theme.contrast", "themes", "edit_theme_options"); err != nil {
			writeDomainError(w, err)
			return true
		}
		thID := Slugify(r.URL.Query().Get("theme"))
		draft := r.URL.Query().Get("draft") == "1"
		checks, passes := p.AuditTenantThemeContrast(tid, thID, draft)
		writeJSON(w, http.StatusOK, map[string]any{
			"passes": checks != nil && passes,
			"checks": checks,
		})
		return true
	}

	// GET|POST /admin/api/appearance/white-label
	if len(segs) == 2 && segs[0] == "appearance" && segs[1] == "white-label" {
		if r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "white_label.view", "settings", "manage_options"); err != nil {
				writeDomainError(w, err)
				return true
			}
			snap := p.ResolveAdminBackofficeSnapshot(tid)
			writeJSON(w, http.StatusOK, map[string]any{
				"white_label":     snap.WhiteLabel,
				"etag":            snap.ETag,
				"version_hash":    snap.VersionHash,
				"contrast_passes": snap.ContrastPasses,
				"contrast_checks": snap.ContrastChecks,
			})
			return true
		}
		if r.Method == http.MethodPost {
			var in AdminWhiteLabelConfig
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&in); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
				return true
			}
			saved, err := p.SaveWhiteLabelConfig(ctx, pr, in)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "white_label": saved})
			return true
		}
	}

	return false
}
