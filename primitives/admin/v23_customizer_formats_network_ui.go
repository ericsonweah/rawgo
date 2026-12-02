package admin

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// 1. Customizer Live Controls & Additional CSS Revisions UI (`customize.php`)
// ============================================================================

func sanitizeHexForColorInput(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 7 && s[0] == '#' {
		valid := true
		for i := 1; i < 7; i++ {
			c := s[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				valid = false
				break
			}
		}
		if valid {
			return strings.ToLower(s)
		}
	}
	return fallback
}

func (p *Panel) renderCustomizerColorsAndDarkPaletteSectionHTML(cust CustomizerChangeset, openAttr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<details class="rg-cust-accordion" name="rg-customizer-panel"%s><summary><span class="accordion-section-title">Colors &amp; Dark Mode</span></summary><div class="rg-cust-section-body">`, openAttr)

	b.WriteString(`<label class="rg-se-field" for="cust-color-scheme"><span>Color Scheme Support</span><select id="cust-color-scheme" name="color_scheme_mode">`)
	for _, opt := range [][2]string{
		{"light dark", "Auto (Light & Dark)"},
		{"light", "Light Only"},
		{"dark", "Dark Only"},
	} {
		sel := ""
		if firstNonEmpty(cust.ColorSchemeMode, "light dark") == opt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], sel, html.EscapeString(opt[1]))
	}
	b.WriteString(`</select></label>`)

	colorFields := [][4]string{
		{"background_color", "Background Color", cust.BackgroundColor, "#ffffff"},
		{"surface_color", "Header & Surface Color", cust.SurfaceColor, "#f8f9fa"},
		{"text_color", "Text Color", cust.TextColor, "#1d2327"},
		{"primary_color", "Link / Accent Color", cust.PrimaryColor, "#2271b1"},
		{"dark_background_color", "Dark Background Color", cust.DarkBackgroundColor, "#0b0f19"},
		{"dark_surface_color", "Dark Surface Color", cust.DarkSurfaceColor, "#111827"},
		{"dark_text_color", "Dark Text Color", cust.DarkTextColor, "#f8fafc"},
		{"dark_primary_color", "Dark Accent Color", cust.DarkPrimaryColor, "#60a5fa"},
	}
	for _, cf := range colorFields {
		hexVal := sanitizeHexForColorInput(cf[2], cf[3])
		textID := "cust-clr-" + cf[0]
		pickerID := "cust-picker-" + cf[0]
		fmt.Fprintf(&b, `<div class="rg-cust-color-row"><label class="rg-se-field" for="%s"><span>%s</span></label><div class="rg-cust-color-pair"><input id="%s" type="color" value="%s" data-rg-color-sync="%s" aria-label="%s picker"><input id="%s" type="text" name="%s" value="%s" class="small-text code"></div></div>`,
			textID, html.EscapeString(cf[1]),
			pickerID, html.EscapeString(hexVal), textID, html.EscapeString(cf[1]),
			textID, cf[0], html.EscapeString(cf[2]))
	}
	b.WriteString(`</div></details>`)
	return b.String()
}

func (p *Panel) renderCustomizerTypographyAndLayoutSectionHTML(cust CustomizerChangeset, openAttr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<details class="rg-cust-accordion" name="rg-customizer-panel"%s><summary><span class="accordion-section-title">Typography &amp; Layout</span></summary><div class="rg-cust-section-body">`, openAttr)
	for _, tf := range [][4]string{
		{"font_family_body", "Body Font Stack", cust.FontFamilyBody, "system-ui, -apple-system, sans-serif"},
		{"font_family_heading", "Heading Font Stack", cust.FontFamilyHeading, "Georgia, serif"},
		{"base_font_size", "Base Font Size", cust.BaseFontSize, "1rem"},
		{"line_height", "Line Height", cust.LineHeight, "1.65"},
		{"content_size", "Content Measure Width", cust.ContentSize, "48rem"},
		{"wide_size", "Wide Alignment Width", cust.WideSize, "72rem"},
		{"radius_md", "Corner Radius", cust.RadiusMd, "6px"},
	} {
		inputID := "cust-typo-" + tf[0]
		fmt.Fprintf(&b, `<label class="rg-se-field" for="%s"><span>%s</span><input id="%s" type="text" name="%s" value="%s" placeholder="%s"></label>`,
			inputID, html.EscapeString(tf[1]), inputID, tf[0], html.EscapeString(tf[2]), html.EscapeString(tf[3]))
	}
	b.WriteString(`</div></details>`)
	return b.String()
}

func (p *Panel) renderCustomizerHeaderAndBackgroundMediaSectionHTML(ctx context.Context, tid string, cust CustomizerChangeset, openAttr string) string {
	var images []MediaItem
	if p.media != nil {
		if list, err := p.media.List(ctx, tid, ""); err == nil {
			for _, m := range list {
				if strings.HasPrefix(strings.ToLower(m.MIMEType), "image/") {
					images = append(images, m)
				}
			}
		}
	}

	renderMediaSelect := func(id, name, label, selectedID string) string {
		var sb strings.Builder
		fmt.Fprintf(&sb, `<label class="rg-se-field" for="%s"><span>%s</span><select id="%s" name="%s"><option value="">&mdash; None &mdash;</option>`,
			id, html.EscapeString(label), id, name)
		for _, img := range images {
			sel := ""
			if img.ID == selectedID {
				sel = " selected"
			}
			fmt.Fprintf(&sb, `<option value="%s"%s>%s (%dx%d)</option>`,
				html.EscapeString(img.ID), sel, html.EscapeString(img.Filename), img.Width, img.Height)
		}
		sb.WriteString(`</select></label>`)
		return sb.String()
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<details class="rg-cust-accordion" name="rg-customizer-panel"%s><summary><span class="accordion-section-title">Header &amp; Background Media</span></summary><div class="rg-cust-section-body">`, openAttr)
	b.WriteString(renderMediaSelect("cust-logo-media", "logo_media_id", "Site Logo Image", cust.LogoMediaID))
	b.WriteString(renderMediaSelect("cust-hdr-media", "header_image_media_id", "Header Banner Image", cust.HeaderImageMediaID))

	b.WriteString(`<label class="rg-se-field" for="cust-hdr-height"><span>Header Banner Height</span><select id="cust-hdr-height" name="header_banner_height">`)
	for _, opt := range [][2]string{
		{"compact", "Compact (180px)"},
		{"standard", "Standard (280px)"},
		{"hero", "Full Hero (420px)"},
	} {
		sel := ""
		if firstNonEmpty(cust.HeaderBannerHeight, "standard") == opt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], sel, html.EscapeString(opt[1]))
	}
	b.WriteString(`</select></label>`)
	fmt.Fprintf(&b, `<label class="rg-se-field" for="cust-hdr-overlay"><span>Header Banner Caption</span><input id="cust-hdr-overlay" type="text" name="header_overlay_text" value="%s" placeholder="Optional masthead callout"></label>`,
		html.EscapeString(cust.HeaderOverlayText))

	b.WriteString(renderMediaSelect("cust-bg-media", "background_image_media_id", "Background Image", cust.BackgroundImageMediaID))
	b.WriteString(`<label class="rg-se-field" for="cust-bg-size"><span>Background Image Preset</span><select id="cust-bg-size" name="background_size">`)
	for _, opt := range [][2]string{
		{"cover", "Fill Screen (Cover)"},
		{"contain", "Fit to Screen (Contain)"},
	} {
		sel := ""
		if firstNonEmpty(cust.BackgroundSize, "cover") == opt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], sel, html.EscapeString(opt[1]))
	}
	b.WriteString(`</select></label>`)
	fmt.Fprintf(&b, `<p><a class="button button-small" href="%s/media/new">Upload New Media</a></p>`, html.EscapeString(p.prefix))
	b.WriteString(`</div></details>`)
	return b.String()
}

func (p *Panel) renderCustomizerAdditionalCSSWithRevisionsHTML(tid, themeID string, cust CustomizerChangeset, openAttr string) string {
	cssRevs := p.ListAdditionalCSSRevisions(tid, themeID)
	var b strings.Builder
	fmt.Fprintf(&b, `<details class="rg-cust-accordion" name="rg-customizer-panel"%s><summary><span class="accordion-section-title">Additional CSS</span></summary><div class="rg-cust-section-body">`, openAttr)
	b.WriteString(`<p class="description">Add your own CSS code here to customize the appearance and layout of your site. Compiled cleanly into <code>/assets/theme.css</code> under strict CSP.</p>`)
	fmt.Fprintf(&b, `<label class="rg-se-field" for="cust-additional-css"><span class="screen-reader-text">Additional CSS</span><textarea id="cust-additional-css" name="additional_css" rows="10" spellcheck="false" placeholder=".wp-block-site-title { letter-spacing: -0.02em; }">%s</textarea></label>`,
		html.EscapeString(cust.AdditionalCSS))

	if len(cssRevs) > 0 {
		b.WriteString(`<div class="rg-cust-revisions-box"><label class="rg-se-field" for="rg-cust-css-rev-select"><span>Additional CSS Revisions</span><select id="rg-cust-css-rev-select" name="css_revision_id">`)
		limit := min(12, len(cssRevs))
		for i := 0; i < limit; i++ {
			rv := cssRevs[i]
			lbl := fmt.Sprintf("%s — %d B (%s)", rv.CreatedAt.UTC().Format("2006-01-02 15:04:05"), rv.ByteLength, firstNonEmpty(rv.AuthorName, rv.Summary))
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(rv.RevisionID), html.EscapeString(lbl))
		}
		b.WriteString(`</select></label><button type="submit" name="_intent" value="rollback_css_revision" class="button button-small">Restore Selected CSS Revision</button></div>`)
	}
	b.WriteString(`</div></details>`)
	return b.String()
}

// ============================================================================
// 2. Post Editor Format Meta Box (`#formatdiv`)
// ============================================================================

func renderPostFormatMetaBoxHTML(item ContentItem) string {
	curFmt := PostFormatOf(item)
	var b strings.Builder
	b.WriteString(`<div id="formatdiv" class="postbox">`)
	b.WriteString(renderPostboxHeader("Format"))
	b.WriteString(`<div class="inside"><div id="post-formats-select"><fieldset><legend class="screen-reader-text">Post Formats</legend>`)
	for _, pf := range StandardPostFormats() {
		inputID := "post-format-" + pf.Slug
		if pf.Slug == "standard" {
			inputID = "post-format-0"
		}
		chk := ""
		if curFmt == pf.Slug {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<div><input type="radio" name="post_format" class="post-format" id="%s" value="%s"%s> <label for="%s" class="post-format-icon post-format-%s">%s</label></div>`,
			html.EscapeString(inputID), html.EscapeString(pf.Slug), chk,
			html.EscapeString(inputID), html.EscapeString(pf.Slug), html.EscapeString(pf.Label))
	}
	b.WriteString(`</fieldset></div></div></div>`)
	return b.String()
}

// ============================================================================
// 3. Multisite Network Admin UI (`wp-admin/network/`) & Toolbar `My Sites`
// ============================================================================

func (p *Panel) renderMySitesToolbarMenuHTML(prefix string, pr *Principal) string {
	if p == nil || !p.IsMultisiteEnabled() || !p.IsNetworkSuperAdmin(pr) {
		return ""
	}
	sites := p.ListNetworkSites()
	var b strings.Builder
	fmt.Fprintf(&b, `<li id="wp-admin-bar-my-sites"><a class="ab-item" href="%s/network">%s<span class="ab-label">My Sites</span></a><ul class="ab-sub-wrapper">`,
		html.EscapeString(prefix), wpMenuSVG("admin-multisite"))
	fmt.Fprintf(&b, `<li><a href="%s/network"><strong>Network Admin: Dashboard</strong></a></li>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<li><a href="%s/network/sites">Network Admin: Sites</a></li>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<li><a href="%s/network/users">Network Admin: Users</a></li>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<li><a href="%s/network/themes">Network Admin: Themes</a></li>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<li><a href="%s/network/plugins">Network Admin: Plugins</a></li>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<li><a href="%s/network/settings">Network Admin: Settings</a></li>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<li><a href="%s?switch_site=root">Primary Site Dashboard</a></li>`, html.EscapeString(prefix))
	for _, s := range sites {
		if s.Deleted {
			continue
		}
		fmt.Fprintf(&b, `<li><a href="%s?switch_site=%s">%s Dashboard</a></li>`,
			html.EscapeString(prefix), url.QueryEscape(s.Slug), html.EscapeString(s.Title))
	}
	b.WriteString(`</ul></li>`)
	return b.String()
}

func (p *Panel) renderNetworkAdminHeaderNavHTML(activeTab string) string {
	netCfg := p.GetNetworkSettings()
	tabs := [][3]string{
		{"dashboard", "Dashboard", p.prefix + "/network"},
		{"sites", "Sites", p.prefix + "/network/sites"},
		{"users", "Users", p.prefix + "/network/users"},
		{"themes", "Themes", p.prefix + "/network/themes"},
		{"plugins", "Plugins", p.prefix + "/network/plugins"},
		{"settings", "Settings", p.prefix + "/network/settings"},
	}
	var b strings.Builder
	b.WriteString(`<div class="rg-network-banner">`)
	fmt.Fprintf(&b, `<div><strong>Multisite Network Admin:</strong> %s</div>`, html.EscapeString(netCfg.NetworkName))
	fmt.Fprintf(&b, `<nav class="nav-tab-wrapper" aria-label="Network Admin">`)
	for _, tb := range tabs {
		cls := "nav-tab"
		cur := ""
		if tb[0] == activeTab {
			cls += " nav-tab-active"
			cur = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<a class="%s" href="%s"%s>%s</a>`, cls, html.EscapeString(tb[2]), cur, html.EscapeString(tb[1]))
	}
	b.WriteString(`</nav></div>`)
	return b.String()
}

func (p *Panel) renderNetworkDashboardScreenHTML() string {
	sites := p.ListNetworkSites()
	netCfg := p.GetNetworkSettings()
	userCount := 0
	if p.cms != nil {
		p.cms.mu.RLock()
		userCount = len(p.cms.Users)
		p.cms.mu.RUnlock()
	}

	var b strings.Builder
	b.WriteString(p.renderNetworkAdminHeaderNavHTML("dashboard"))
	b.WriteString(`<h1 class="wp-heading-inline">Network Dashboard</h1><hr class="wp-header-end">`)

	b.WriteString(`<div class="rg-wp-dashboard-grid"><div class="postbox"><div class="postbox-header"><h2 class="hndle">Right Now</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<p>You have <strong>%d site(s)</strong> and <strong>%d user(s)</strong> across <strong>%s</strong> (%d network-active plugin(s)).</p>`,
		len(sites)+1, userCount, html.EscapeString(netCfg.NetworkName), len(netCfg.NetworkActivePlugins))
	fmt.Fprintf(&b, `<p><a class="button button-primary" href="%s/network/site-new">Create a New Site</a> <a class="button" href="%s/users/new">Create a New User</a></p>`,
		html.EscapeString(p.prefix), html.EscapeString(p.prefix))

	fmt.Fprintf(&b, `<search><form method="get" action="%s/network/sites" class="rg-inline-search-row"><label for="net-search-sites" class="screen-reader-text">Search Sites</label><input id="net-search-sites" type="search" name="s" placeholder="Search sites..." autocorrect="off" autocapitalize="none" spellcheck="false"> <button type="submit" class="button">Search Sites</button></form></search>`,
		html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<search><form method="get" action="%s/network/users" class="rg-inline-search-row"><label for="net-search-users" class="screen-reader-text">Search Users</label><input id="net-search-users" type="search" name="s" placeholder="Search network users..." autocorrect="off" autocapitalize="none" spellcheck="false"> <button type="submit" class="button">Search Users</button></form></search>`,
		html.EscapeString(p.prefix))
	b.WriteString(`</div></div></div>`)
	return b.String()
}

func (p *Panel) renderNetworkSitesScreenHTML(ctx context.Context, statusFilter, searchQ, csrfToken string) string {
	allSites := p.ListNetworkSites()
	netCfg := p.GetNetworkSettings()
	sf := strings.ToLower(strings.TrimSpace(statusFilter))
	if sf == "" {
		sf = "all"
	}
	q := strings.ToLower(strings.TrimSpace(searchQ))

	var filtered []NetworkSite
	var cntAll, cntPub, cntArch, cntSpam int
	for _, s := range allSites {
		if s.Deleted {
			continue
		}
		cntAll++
		if s.Public {
			cntPub++
		}
		if s.Archived {
			cntArch++
		}
		if s.Spam {
			cntSpam++
		}
		if sf == "public" && !s.Public {
			continue
		}
		if sf == "archived" && !s.Archived {
			continue
		}
		if sf == "spam" && !s.Spam {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.Slug+" "+s.Title+" "+s.Domain+" "+s.AdminEmail), q) {
			continue
		}
		filtered = append(filtered, s)
	}

	var b strings.Builder
	b.WriteString(p.renderNetworkAdminHeaderNavHTML("sites"))
	b.WriteString(`<h1 class="wp-heading-inline">Sites</h1>`)
	fmt.Fprintf(&b, ` <a href="%s/network/site-new" class="page-title-action">Add New Site</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))

	b.WriteString(`<ul class="subsubsub">`)
	for idx, tab := range []struct {
		key   string
		label string
		cnt   int
	}{
		{"all", "All", cntAll},
		{"public", "Public", cntPub},
		{"archived", "Archived", cntArch},
		{"spam", "Spam", cntSpam},
	} {
		if idx > 0 {
			b.WriteString(` | `)
		}
		cls := ""
		if sf == tab.key {
			cls = ` class="current" aria-current="page"`
		}
		fmt.Fprintf(&b, `<li class="%s"><a href="%s/network/sites?status=%s"%s>%s <span class="count">(%d)</span></a></li>`,
			tab.key, html.EscapeString(p.prefix), tab.key, cls, tab.label, tab.cnt)
	}
	b.WriteString(`</ul>`)

	fmt.Fprintf(&b, `<search><form method="get" action="%s/network/sites" class="search-box"><label class="screen-reader-text" for="site-search-input">Search Sites:</label><input type="search" id="site-search-input" name="s" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"> <button type="submit" class="button">Search Sites</button></form></search>`,
		html.EscapeString(p.prefix), html.EscapeString(searchQ))

	fmt.Fprintf(&b, `<form method="post" action="%s/network/sites"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="tablenav top"><div class="alignleft actions bulkactions"><label for="bulk-action-selector-top" class="screen-reader-text">Select bulk action</label><select name="bulk_action" id="bulk-action-selector-top"><option value="">Bulk actions</option><option value="archive">Archive</option><option value="unarchive">Unarchive</option><option value="spam">Mark as Spam</option><option value="unspam">Not Spam</option><option value="delete">Delete</option></select> <button type="submit" class="button action">Apply</button></div></div>`)

	b.WriteString(`<table class="wp-list-table widefat fixed striped sites"><thead><tr>`)
	b.WriteString(`<td class="manage-column check-column"><input type="checkbox" id="cb-select-all-sites" data-rg-select-all="site_slugs" aria-label="Select all sites"></td>`)
	b.WriteString(`<th scope="col" class="manage-column column-primary">URL / Site</th><th scope="col" class="manage-column">Title</th><th scope="col" class="manage-column">Posts</th><th scope="col" class="manage-column">Storage Quota</th><th scope="col" class="manage-column">Status</th>`)
	b.WriteString(`</tr></thead><tbody>`)

	if len(filtered) == 0 {
		b.WriteString(`<tr><td colspan="6">No sub-sites found. Click <strong>Add New Site</strong> above to provision a tenant sub-site.</td></tr>`)
	}
	for _, s := range filtered {
		postCount := len(p.ListContent(s.ID, "post", "", ""))
		usedBytes := p.SiteStorageUsageBytes(ctx, s.ID)
		quotaMB := s.StorageQuotaMB
		if quotaMB <= 0 {
			quotaMB = netCfg.BlogUploadSpaceMB
		}
		quotaBytes := max(int64(1), int64(quotaMB)*1024*1024)
		pct := min(100, int((usedBytes*100)/quotaBytes))

		var badges []string
		if s.Public {
			badges = append(badges, "Public")
		} else {
			badges = append(badges, "Private")
		}
		if s.Archived {
			badges = append(badges, "Archived")
		}
		if s.Spam {
			badges = append(badges, "Spam")
		}

		fmt.Fprintf(&b, `<tr><th scope="row" class="check-column"><input type="checkbox" name="site_slugs" value="%s" aria-label="Select %s"></th>`,
			html.EscapeString(s.Slug), html.EscapeString(s.Title))
		fmt.Fprintf(&b, `<td class="column-primary"><strong><a href="%s/network/site-info?id=%s">%s%s</a></strong><div class="row-actions">`,
			html.EscapeString(p.prefix), url.QueryEscape(s.Slug), html.EscapeString(s.Domain), html.EscapeString(s.Path))
		fmt.Fprintf(&b, `<span class="edit"><a href="%s/network/site-info?id=%s">Edit<span class="screen-reader-text"> %s</span></a> | </span>`,
			html.EscapeString(p.prefix), url.QueryEscape(s.Slug), html.EscapeString(s.Title))
		fmt.Fprintf(&b, `<span class="backend"><a href="%s?switch_site=%s">Dashboard<span class="screen-reader-text"> for %s</span></a></span>`,
			html.EscapeString(p.prefix), url.QueryEscape(s.Slug), html.EscapeString(s.Title))
		b.WriteString(`</div></td>`)
		fmt.Fprintf(&b, `<td>%s<br><span class="description">%s</span></td>`, html.EscapeString(s.Title), html.EscapeString(s.AdminEmail))
		fmt.Fprintf(&b, `<td>%d</td>`, postCount)
		fmt.Fprintf(&b, `<td><progress class="rg-upload-progress" value="%d" max="100" aria-label="Storage used for %s"></progress><br><span class="description">%.2f / %d MiB (%d%%)</span></td>`,
			pct, html.EscapeString(s.Title), float64(usedBytes)/(1024.0*1024.0), quotaMB, pct)
		fmt.Fprintf(&b, `<td>%s</td></tr>`, html.EscapeString(strings.Join(badges, ", ")))
	}
	b.WriteString(`</tbody></table></form>`)
	return b.String()
}

func (p *Panel) renderNetworkSiteNewHTML(csrfToken string, verr *ValidationError) string {
	netCfg := p.GetNetworkSettings()
	var b strings.Builder
	b.WriteString(p.renderNetworkAdminHeaderNavHTML("sites"))
	b.WriteString(`<h1 class="wp-heading-inline">Add New Site</h1><hr class="wp-header-end">`)
	if verr != nil && verr.HasAny() {
		b.WriteString(`<div class="notice notice-error" role="alert"><p><strong>Error:</strong> Please review the highlighted site fields below.</p></div>`)
	}
	fmt.Fprintf(&b, `<form method="post" action="%s/network/site-new"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	b.WriteString(`<tr><th scope="row"><label for="site-address">Site Address (URL) <span aria-hidden="true">*</span></label></th><td><input name="slug" type="text" class="regular-text code" id="site-address" placeholder="docs" autocorrect="off" autocapitalize="none" spellcheck="false" required><p class="description">Only lowercase letters (a-z), numbers, and hyphens are allowed.</p></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="site-title">Site Title <span aria-hidden="true">*</span></label></th><td><input name="title" type="text" class="regular-text" id="site-title" required></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="site-language">Site Language</label></th><td><select name="language" id="site-language"><option value="en_US">English (United States)</option><option value="es_ES">Espa&#241;ol</option><option value="fr_FR">Fran&#231;ais</option><option value="de_DE">Deutsch</option><option value="ja">日本語</option></select></td></tr>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="admin-email">Admin Email <span aria-hidden="true">*</span></label></th><td><input name="admin_email" type="email" class="regular-text" id="admin-email" value="%s" autocomplete="email" autocorrect="off" autocapitalize="none" spellcheck="false" required></td></tr>`,
		html.EscapeString(netCfg.NetworkAdminEmail))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="site-quota">Site Upload Space Quota (MB)</label></th><td><input name="storage_quota_mb" type="number" min="0" class="small-text" id="site-quota" value="%d"> <span class="description">0 inherits the Network default (%d MB).</span></td></tr>`,
		netCfg.BlogUploadSpaceMB, netCfg.BlogUploadSpaceMB)
	b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Add Site</button></p></form>`)
	return b.String()
}

func (p *Panel) renderNetworkSiteEditHTML(site NetworkSite, tab, csrfToken string) string {
	if tab == "" {
		tab = "info"
	}
	var b strings.Builder
	b.WriteString(p.renderNetworkAdminHeaderNavHTML("sites"))
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">Edit Site: %s</h1> <a class="page-title-action" href="%s?switch_site=%s">Visit Dashboard</a><hr class="wp-header-end">`,
		html.EscapeString(site.Title), html.EscapeString(p.prefix), url.QueryEscape(site.Slug))

	b.WriteString(`<nav class="nav-tab-wrapper" aria-label="Edit Site Sections">`)
	for _, st := range [][2]string{{"info", "Info"}, {"users", "Users"}, {"settings", "Settings & Quota"}} {
		cls := "nav-tab"
		if tab == st[0] {
			cls += " nav-tab-active"
		}
		fmt.Fprintf(&b, `<a class="%s" href="%s/network/site-info?id=%s&amp;tab=%s">%s</a>`,
			cls, html.EscapeString(p.prefix), url.QueryEscape(site.Slug), st[0], st[1])
	}
	b.WriteString(`</nav>`)

	if tab == "users" {
		var allUsers []UserAccount
		if p.cms != nil {
			p.cms.mu.RLock()
			for _, u := range p.cms.Users {
				allUsers = append(allUsers, u.PublicView())
			}
			p.cms.mu.RUnlock()
		}
		sort.Slice(allUsers, func(i, j int) bool { return allUsers[i].Username < allUsers[j].Username })
		fmt.Fprintf(&b, `<form method="post" action="%s/network/site-info?id=%s&amp;tab=users"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="assign_user">`,
			html.EscapeString(p.prefix), url.QueryEscape(site.Slug), html.EscapeString(csrfToken))
		b.WriteString(`<h2>Add Existing User to Site</h2><table class="form-table" role="presentation"><tbody>`)
		b.WriteString(`<tr><th scope="row"><label for="site-add-uid">User</label></th><td><select id="site-add-uid" name="user_id">`)
		for _, u := range allUsers {
			if u.TenantID == "" {
				fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`, html.EscapeString(u.ID), html.EscapeString(u.Username), html.EscapeString(u.Email))
			}
		}
		b.WriteString(`</select></td></tr>`)
		b.WriteString(`<tr><th scope="row"><label for="site-add-role">Role</label></th><td><select id="site-add-role" name="role"><option value="administrator">Administrator</option><option value="editor">Editor</option><option value="author">Author</option><option value="contributor">Contributor</option><option value="subscriber">Subscriber</option></select></td></tr>`)
		b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Add User</button></p></form>`)
		return b.String()
	}

	fmt.Fprintf(&b, `<form method="post" action="%s/network/site-info?id=%s&amp;tab=%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="update_site">`,
		html.EscapeString(p.prefix), url.QueryEscape(site.Slug), html.EscapeString(tab), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="es-title">Site Title</label></th><td><input id="es-title" type="text" name="title" class="regular-text" value="%s" required></td></tr>`, html.EscapeString(site.Title))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="es-domain">Domain</label></th><td><input id="es-domain" type="text" name="domain" class="regular-text code" value="%s"></td></tr>`, html.EscapeString(site.Domain))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="es-path">Path</label></th><td><input id="es-path" type="text" name="path" class="regular-text code" value="%s"></td></tr>`, html.EscapeString(site.Path))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="es-quota">Site Upload Space Quota (MB)</label></th><td><input id="es-quota" type="number" min="0" name="storage_quota_mb" class="small-text" value="%d"></td></tr>`, site.StorageQuotaMB)

	pubChk, archChk, spamChk := "", "", ""
	if site.Public {
		pubChk = " checked"
	}
	if site.Archived {
		archChk = " checked"
	}
	if site.Spam {
		spamChk = " checked"
	}
	b.WriteString(`<tr><th scope="row">Attributes</th><td><fieldset><legend class="screen-reader-text">Site Attributes</legend>`)
	fmt.Fprintf(&b, `<label><input type="checkbox" name="public" value="true"%s> Public</label><br>`, pubChk)
	fmt.Fprintf(&b, `<label><input type="checkbox" name="archived" value="true"%s> Archived</label><br>`, archChk)
	fmt.Fprintf(&b, `<label><input type="checkbox" name="spam" value="true"%s> Spam</label>`, spamChk)
	b.WriteString(`</fieldset></td></tr></tbody></table><p class="submit"><button type="submit" class="button button-primary">Save Changes</button></p></form>`)
	return b.String()
}

func (p *Panel) renderNetworkUsersScreenHTML(searchQ, csrfToken string) string {
	netCfg := p.GetNetworkSettings()
	var users []UserAccount
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, u := range p.cms.Users {
			if u.TenantID == "" {
				users = append(users, u.PublicView())
			}
		}
		p.cms.mu.RUnlock()
	}
	sort.Slice(users, func(i, j int) bool { return users[i].Username < users[j].Username })
	q := strings.ToLower(strings.TrimSpace(searchQ))

	var b strings.Builder
	b.WriteString(p.renderNetworkAdminHeaderNavHTML("users"))
	b.WriteString(`<h1 class="wp-heading-inline">Network Users</h1>`)
	fmt.Fprintf(&b, ` <a href="%s/users/new" class="page-title-action">Add New User</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))

	b.WriteString(`<table class="wp-list-table widefat fixed striped users"><thead><tr><th scope="col" class="manage-column column-primary">Username</th><th scope="col" class="manage-column">Name</th><th scope="col" class="manage-column">Email</th><th scope="col" class="manage-column">Network Role</th><th scope="col" class="manage-column">Actions</th></tr></thead><tbody>`)
	for _, u := range users {
		if q != "" && !strings.Contains(strings.ToLower(u.Username+" "+u.DisplayName+" "+u.Email), q) {
			continue
		}
		isSA := slices.Contains(netCfg.SuperAdmins, u.ID) || slices.Contains(netCfg.SuperAdmins, u.Email)
		roleBadge := strings.Join(u.Roles, ", ")
		if isSA {
			roleBadge = "Super Admin (" + roleBadge + ")"
		}
		fmt.Fprintf(&b, `<tr><td class="column-primary"><strong>%s</strong></td><td>%s</td><td>%s</td><td>%s</td><td>`,
			html.EscapeString(u.Username), html.EscapeString(u.DisplayName), html.EscapeString(u.Email), html.EscapeString(roleBadge))
		fmt.Fprintf(&b, `<form method="post" action="%s/network/users" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="user_id" value="%s">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(u.ID))
		if isSA {
			fmt.Fprintf(&b, `<input type="hidden" name="grant" value="false"><button type="submit" class="button button-small">Revoke Super Admin<span class="screen-reader-text"> for %s</span></button>`, html.EscapeString(u.Username))
		} else {
			fmt.Fprintf(&b, `<input type="hidden" name="grant" value="true"><button type="submit" class="button button-small">Grant Super Admin<span class="screen-reader-text"> for %s</span></button>`, html.EscapeString(u.Username))
		}
		b.WriteString(`</form></td></tr>`)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func (p *Panel) renderNetworkThemesScreenHTML(statusFilter, csrfToken string) string {
	themes := p.listAllInstalledThemesUnfiltered("")
	sf := strings.ToLower(strings.TrimSpace(statusFilter))
	if sf == "" {
		sf = "all"
	}

	var b strings.Builder
	b.WriteString(p.renderNetworkAdminHeaderNavHTML("themes"))
	b.WriteString(`<h1 class="wp-heading-inline">Network Themes</h1><hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Themes enabled here become selectable by individual site administrators in <strong>Appearance &rarr; Themes</strong> across the network.</p>`)

	b.WriteString(`<table class="wp-list-table widefat fixed striped themes"><thead><tr><th scope="col" class="manage-column column-primary">Theme</th><th scope="col" class="manage-column">Version</th><th scope="col" class="manage-column">Description</th><th scope="col" class="manage-column">Network Status</th></tr></thead><tbody>`)
	for _, th := range themes {
		enabled := p.IsThemeNetworkEnabled(th.ID)
		if sf == "enabled" && !enabled {
			continue
		}
		if sf == "disabled" && enabled {
			continue
		}
		fmt.Fprintf(&b, `<tr><td class="column-primary"><strong>%s</strong></td><td>%s</td><td>%s</td><td>`,
			html.EscapeString(th.Title), html.EscapeString(th.Version), html.EscapeString(th.Description))
		fmt.Fprintf(&b, `<form method="post" action="%s/network/themes" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID))
		if enabled {
			fmt.Fprintf(&b, `<input type="hidden" name="enable" value="false"><button type="submit" class="button button-small">Network Disable<span class="screen-reader-text"> %s</span></button>`, html.EscapeString(th.Title))
		} else {
			fmt.Fprintf(&b, `<input type="hidden" name="enable" value="true"><button type="submit" class="button button-small button-primary">Network Enable<span class="screen-reader-text"> %s</span></button>`, html.EscapeString(th.Title))
		}
		b.WriteString(`</form></td></tr>`)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func (p *Panel) renderNetworkPluginsScreenHTML(csrfToken string) string {
	plugins, _ := p.ListPlugins("", "all", "")

	var b strings.Builder
	b.WriteString(p.renderNetworkAdminHeaderNavHTML("plugins"))
	b.WriteString(`<h1 class="wp-heading-inline">Network Plugins</h1><hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Network-Activated plugins run automatically across every site in the Multisite Network.</p>`)

	b.WriteString(`<table class="wp-list-table widefat fixed striped plugins"><thead><tr><th scope="col" class="manage-column column-primary">Plugin</th><th scope="col" class="manage-column">Version</th><th scope="col" class="manage-column">Description</th><th scope="col" class="manage-column">Network Action</th></tr></thead><tbody>`)
	for _, pl := range plugins {
		if pl.MustUse || pl.DropIn {
			continue
		}
		netActive := p.IsPluginNetworkActive(pl.Slug)
		fmt.Fprintf(&b, `<tr><td class="column-primary"><strong>%s</strong></td><td>%s</td><td>%s</td><td>`,
			html.EscapeString(pl.Name), html.EscapeString(pl.Version), html.EscapeString(pl.Description))
		fmt.Fprintf(&b, `<form method="post" action="%s/network/plugins" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="plugin_slug" value="%s">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(pl.Slug))
		if netActive {
			fmt.Fprintf(&b, `<input type="hidden" name="activate" value="false"><button type="submit" class="button button-small">Network Deactivate<span class="screen-reader-text"> %s</span></button>`, html.EscapeString(pl.Name))
		} else {
			fmt.Fprintf(&b, `<input type="hidden" name="activate" value="true"><button type="submit" class="button button-small button-primary">Network Activate<span class="screen-reader-text"> %s</span></button>`, html.EscapeString(pl.Name))
		}
		b.WriteString(`</form></td></tr>`)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func (p *Panel) renderNetworkSettingsScreenHTML(csrfToken string, verr *ValidationError) string {
	cfg := p.GetNetworkSettings()
	var b strings.Builder
	b.WriteString(p.renderNetworkAdminHeaderNavHTML("settings"))
	b.WriteString(`<h1 class="wp-heading-inline">Network Settings</h1><hr class="wp-header-end">`)
	if verr != nil && verr.HasAny() {
		b.WriteString(`<div class="notice notice-error" role="alert"><p><strong>Error:</strong> Please fix the highlighted Network Settings fields.</p></div>`)
	}

	fmt.Fprintf(&b, `<form method="post" action="%s/network/settings"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))

	b.WriteString(`<h2>Operational Settings</h2><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="net-title">Network Title</label></th><td><input id="net-title" type="text" name="network_name" class="regular-text" value="%s" required></td></tr>`, html.EscapeString(cfg.NetworkName))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="net-email">Network Admin Email</label></th><td><input id="net-email" type="email" name="network_admin_email" class="regular-text" value="%s" autocomplete="email" autocorrect="off" autocapitalize="none" spellcheck="false" required></td></tr>`, html.EscapeString(cfg.NetworkAdminEmail))
	b.WriteString(`</tbody></table>`)

	b.WriteString(`<h2>Registration Settings</h2><table class="form-table" role="presentation"><tbody><tr><th scope="row">Allow new registrations</th><td><fieldset><legend class="screen-reader-text">Allow new registrations</legend>`)
	for _, opt := range [][2]string{
		{"none", "Registration is disabled"},
		{"user", "User accounts may be registered"},
		{"blog", "Logged in users may register new sites"},
		{"all", "Both sites and user accounts can be registered"},
	} {
		chk := ""
		if cfg.RegistrationMode == opt[0] {
			chk = " checked"
		}
		id := "net-reg-" + opt[0]
		fmt.Fprintf(&b, `<p><input id="%s" type="radio" name="registration_mode" value="%s"%s> <label for="%s">%s</label></p>`,
			id, opt[0], chk, id, html.EscapeString(opt[1]))
	}
	b.WriteString(`</fieldset></td></tr></tbody></table>`)

	b.WriteString(`<h2>New Site Settings</h2><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="net-welcome">Welcome Email</label></th><td><textarea id="net-welcome" name="welcome_email" rows="4" class="large-text">%s</textarea></td></tr>`, html.EscapeString(cfg.WelcomeEmail))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="net-first-post">First Post</label></th><td><textarea id="net-first-post" name="first_post_content" rows="3" class="large-text">%s</textarea></td></tr>`, html.EscapeString(cfg.FirstPostContent))
	b.WriteString(`</tbody></table>`)

	b.WriteString(`<h2>Upload Settings</h2><table class="form-table" role="presentation"><tbody>`)
	unchk := ""
	if !cfg.UploadSpaceCheckDisabled {
		unchk = " checked"
	}
	fmt.Fprintf(&b, `<tr><th scope="row">Site upload space</th><td><label for="net-quota-en"><input id="net-quota-en" type="checkbox" name="enable_upload_space_check" value="true"%s> Limit total size of files uploaded to</label> <label for="net-quota-mb" class="screen-reader-text">Default site upload space MB</label><input id="net-quota-mb" type="number" min="1" name="blog_upload_space_mb" class="small-text" value="%d"> MB</td></tr>`,
		unchk, cfg.BlogUploadSpaceMB)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="net-filetypes">Upload file types</label></th><td><input id="net-filetypes" type="text" name="upload_file_types" class="large-text" value="%s"></td></tr>`, html.EscapeString(cfg.UploadFileTypes))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="net-maxkb">Max upload file size</label></th><td><input id="net-maxkb" type="number" min="1" name="max_upload_file_size_kb" class="small-text" value="%d"> KB</td></tr>`, cfg.MaxUploadFileSizeKB)
	b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Save Changes</button></p></form>`)
	return b.String()
}

// serveV23HTMLRoutes dispatches `/admin/network/...` Multisite Network Admin screens and Super Admin `?switch_site=` switching.
func (p *Panel) serveV23HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	ctx := r.Context()

	// Super Admin Site Context Switcher (`GET /admin?switch_site={slug|root}`)
	if sw := strings.TrimSpace(r.URL.Query().Get("switch_site")); sw != "" && r.Method == http.MethodGet {
		if err := p.requireNetworkSuperAdmin(pr); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		if sw == "root" {
			http.SetCookie(w, &http.Cookie{Name: "rg_network_site", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
			http.Redirect(w, r, p.prefix+"?flash="+url.QueryEscape("Switched to Primary Site dashboard."), http.StatusSeeOther)
			return true
		}
		site, ok := p.GetNetworkSite(sw)
		if !ok {
			http.Redirect(w, r, p.prefix+"/network/sites?err="+url.QueryEscape("Site not found."), http.StatusSeeOther)
			return true
		}
		http.SetCookie(w, &http.Cookie{Name: "rg_network_site", Value: site.Slug, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
		http.Redirect(w, r, p.prefix+"?flash="+url.QueryEscape("Switched active site to "+site.Title), http.StatusSeeOther)
		return true
	}

	if len(segs) == 0 || segs[0] != "network" {
		return false
	}
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}

	makeLayout := func(title string) uiLayoutContext {
		return p.buildV5LayoutContext(r, pr, "network", title, csrfToken, flash, flashErr)
	}

	// 1. `/admin/network` (Network Dashboard)
	if len(segs) == 1 && r.Method == http.MethodGet {
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("Network Dashboard"), p.renderNetworkDashboardScreenHTML()))
		return true
	}

	if len(segs) == 2 {
		switch segs[1] {
		case "sites":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				act := strings.TrimSpace(r.FormValue("bulk_action"))
				slugs := r.Form["site_slugs"]
				applied := 0
				for _, sl := range slugs {
					switch act {
					case "archive":
						if _, err := p.UpdateNetworkSite(ctx, pr, sl, func(s *NetworkSite) { s.Archived = true }); err == nil {
							applied++
						}
					case "unarchive":
						if _, err := p.UpdateNetworkSite(ctx, pr, sl, func(s *NetworkSite) { s.Archived = false }); err == nil {
							applied++
						}
					case "spam":
						if _, err := p.UpdateNetworkSite(ctx, pr, sl, func(s *NetworkSite) { s.Spam = true }); err == nil {
							applied++
						}
					case "unspam":
						if _, err := p.UpdateNetworkSite(ctx, pr, sl, func(s *NetworkSite) { s.Spam = false }); err == nil {
							applied++
						}
					case "delete":
						if p.DeleteNetworkSite(ctx, pr, sl) == nil {
							applied++
						}
					}
				}
				http.Redirect(w, r, p.prefix+"/network/sites?flash="+url.QueryEscape(fmt.Sprintf("Updated %d site(s).", applied)), http.StatusSeeOther)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("Sites"), p.renderNetworkSitesScreenHTML(ctx, r.URL.Query().Get("status"), r.URL.Query().Get("s"), csrfToken)))
			return true

		case "site-new":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				qMB, _ := strconv.Atoi(r.FormValue("storage_quota_mb"))
				site, err := p.CreateNetworkSite(ctx, pr, NetworkSiteInput{
					Slug:           r.FormValue("slug"),
					Title:          r.FormValue("title"),
					Language:       r.FormValue("language"),
					AdminEmail:     r.FormValue("admin_email"),
					StorageQuotaMB: qMB,
				})
				if err != nil {
					var verr *ValidationError
					if errors.As(err, &verr) {
						writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(makeLayout("Add New Site"), p.renderNetworkSiteNewHTML(csrfToken, verr)))
						return true
					}
					http.Redirect(w, r, p.prefix+"/network/site-new?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/network/sites?flash="+url.QueryEscape("Site "+site.Title+" added."), http.StatusSeeOther)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("Add New Site"), p.renderNetworkSiteNewHTML(csrfToken, nil)))
			return true

		case "site-info":
			siteSlug := r.URL.Query().Get("id")
			tab := r.URL.Query().Get("tab")
			site, ok := p.GetNetworkSite(siteSlug)
			if !ok {
				http.Redirect(w, r, p.prefix+"/network/sites?err="+url.QueryEscape("Site not found."), http.StatusSeeOther)
				return true
			}
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				if r.FormValue("_intent") == "assign_user" {
					if err := p.AssignUserToNetworkSite(ctx, pr, r.FormValue("user_id"), site.Slug, r.FormValue("role")); err != nil {
						http.Redirect(w, r, p.prefix+"/network/site-info?id="+url.QueryEscape(site.Slug)+"&tab=users&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					http.Redirect(w, r, p.prefix+"/network/site-info?id="+url.QueryEscape(site.Slug)+"&tab=users&flash="+url.QueryEscape("User assigned to site."), http.StatusSeeOther)
					return true
				}
				if r.FormValue("_intent") == "remove_user" {
					if err := p.RemoveUserFromNetworkSite(ctx, pr, r.FormValue("user_id"), site.Slug); err != nil {
						http.Redirect(w, r, p.prefix+"/network/site-info?id="+url.QueryEscape(site.Slug)+"&tab=users&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					http.Redirect(w, r, p.prefix+"/network/site-info?id="+url.QueryEscape(site.Slug)+"&tab=users&flash="+url.QueryEscape("User removed from site."), http.StatusSeeOther)
					return true
				}
				qMB, _ := strconv.Atoi(r.FormValue("storage_quota_mb"))
				_, err := p.UpdateNetworkSite(ctx, pr, site.Slug, func(s *NetworkSite) {
					if t := strings.TrimSpace(r.FormValue("title")); t != "" {
						s.Title = t
					}
					if d := strings.TrimSpace(r.FormValue("domain")); d != "" {
						s.Domain = d
					}
					if pt := strings.TrimSpace(r.FormValue("path")); pt != "" {
						s.Path = pt
					}
					s.StorageQuotaMB = max(0, qMB)
					s.Public = r.FormValue("public") == "true"
					s.Archived = r.FormValue("archived") == "true"
					s.Spam = r.FormValue("spam") == "true"
				})
				if err != nil {
					http.Redirect(w, r, p.prefix+"/network/site-info?id="+url.QueryEscape(site.Slug)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/network/site-info?id="+url.QueryEscape(site.Slug)+"&tab="+url.QueryEscape(tab)+"&flash="+url.QueryEscape("Site updated."), http.StatusSeeOther)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("Edit Site"), p.renderNetworkSiteEditHTML(site, tab, csrfToken)))
			return true

		case "users":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				_ = p.SetUserSuperAdmin(ctx, pr, r.FormValue("user_id"), r.FormValue("grant") == "true")
				http.Redirect(w, r, p.prefix+"/network/users?flash="+url.QueryEscape("Updated Super Admin privileges."), http.StatusSeeOther)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("Network Users"), p.renderNetworkUsersScreenHTML(r.URL.Query().Get("s"), csrfToken)))
			return true

		case "themes":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				_ = p.SetThemeNetworkEnabled(ctx, pr, r.FormValue("theme_id"), r.FormValue("enable") == "true")
				http.Redirect(w, r, p.prefix+"/network/themes?flash="+url.QueryEscape("Updated Network Theme availability."), http.StatusSeeOther)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("Network Themes"), p.renderNetworkThemesScreenHTML(r.URL.Query().Get("status"), csrfToken)))
			return true

		case "plugins":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				_ = p.SetPluginNetworkActive(ctx, pr, r.FormValue("plugin_slug"), r.FormValue("activate") == "true")
				http.Redirect(w, r, p.prefix+"/network/plugins?flash="+url.QueryEscape("Updated Network Plugin activation."), http.StatusSeeOther)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("Network Plugins"), p.renderNetworkPluginsScreenHTML(csrfToken)))
			return true

		case "settings":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				qMB, _ := strconv.Atoi(r.FormValue("blog_upload_space_mb"))
				maxKB, _ := strconv.Atoi(r.FormValue("max_upload_file_size_kb"))
				_, err := p.SaveNetworkSettings(ctx, pr, NetworkSettings{
					NetworkName:              r.FormValue("network_name"),
					NetworkAdminEmail:        r.FormValue("network_admin_email"),
					RegistrationMode:         r.FormValue("registration_mode"),
					UploadSpaceCheckDisabled: r.FormValue("enable_upload_space_check") != "true",
					BlogUploadSpaceMB:        qMB,
					MaxUploadFileSizeKB:      maxKB,
					UploadFileTypes:          r.FormValue("upload_file_types"),
					WelcomeEmail:             r.FormValue("welcome_email"),
					FirstPostContent:         r.FormValue("first_post_content"),
				})
				if err != nil {
					var verr *ValidationError
					if errors.As(err, &verr) {
						writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(makeLayout("Network Settings"), p.renderNetworkSettingsScreenHTML(csrfToken, verr)))
						return true
					}
					http.Redirect(w, r, p.prefix+"/network/settings?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/network/settings?flash="+url.QueryEscape("Network settings saved."), http.StatusSeeOther)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("Network Settings"), p.renderNetworkSettingsScreenHTML(csrfToken, nil)))
			return true
		}
	}

	return false
}
