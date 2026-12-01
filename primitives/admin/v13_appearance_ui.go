package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V13 Native WordPress Appearance UI & Route Handlers
// (/themes, /themes/install, /customize, /widgets, /menus, /patterns, /theme-editor)
// ============================================================================

func renderThemeCardScreenshotSVG(th ThemeSpec) string {
	bg := "#ffffff"
	surface := "#f6f7f7"
	ink := "#1d2327"
	muted := "#646970"
	accent := "#2271b1"
	switch th.PaletteTone {
	case "dark":
		bg = "#0f172a"
		surface = "#1e293b"
		ink = "#f1f5f9"
		muted = "#94a3b8"
		accent = "#38bdf8"
	case "warm":
		bg = "#fdfbf7"
		surface = "#f5f0e6"
		ink = "#1c1917"
		muted = "#78716c"
		accent = "#9a3412"
	}
	var b strings.Builder
	b.WriteString(`<svg class="rg-theme-preview-svg" viewBox="0 0 400 300" aria-hidden="true" focusable="false">`)
	fmt.Fprintf(&b, `<rect width="400" height="300" fill="%s"/>`, bg)
	fmt.Fprintf(&b, `<rect width="400" height="44" fill="%s"/>`, surface)
	fmt.Fprintf(&b, `<circle cx="26" cy="22" r="8" fill="%s"/>`, accent)
	fmt.Fprintf(&b, `<rect x="44" y="17" width="96" height="10" rx="2" fill="%s"/>`, ink)
	fmt.Fprintf(&b, `<rect x="270" y="18" width="32" height="8" rx="2" fill="%s"/>`, muted)
	fmt.Fprintf(&b, `<rect x="312" y="18" width="32" height="8" rx="2" fill="%s"/>`, muted)
	fmt.Fprintf(&b, `<rect x="354" y="18" width="28" height="8" rx="2" fill="%s"/>`, accent)
	if th.BlockTheme {
		fmt.Fprintf(&b, `<rect x="36" y="68" width="328" height="78" rx="4" fill="%s"/>`, surface)
		fmt.Fprintf(&b, `<rect x="54" y="86" width="210" height="14" rx="2" fill="%s"/>`, ink)
		fmt.Fprintf(&b, `<rect x="54" y="108" width="160" height="8" rx="2" fill="%s"/>`, muted)
		fmt.Fprintf(&b, `<rect x="54" y="124" width="68" height="12" rx="2" fill="%s"/>`, accent)
		fmt.Fprintf(&b, `<rect x="36" y="164" width="156" height="94" rx="4" fill="%s"/>`, surface)
		fmt.Fprintf(&b, `<rect x="208" y="164" width="156" height="94" rx="4" fill="%s"/>`, surface)
		fmt.Fprintf(&b, `<rect x="50" y="182" width="110" height="10" rx="2" fill="%s"/>`, ink)
		fmt.Fprintf(&b, `<rect x="50" y="200" width="128" height="7" rx="2" fill="%s"/>`, muted)
		fmt.Fprintf(&b, `<rect x="222" y="182" width="110" height="10" rx="2" fill="%s"/>`, ink)
		fmt.Fprintf(&b, `<rect x="222" y="200" width="128" height="7" rx="2" fill="%s"/>`, muted)
	} else {
		fmt.Fprintf(&b, `<rect x="32" y="64" width="224" height="196" rx="3" fill="%s"/>`, surface)
		fmt.Fprintf(&b, `<rect x="270" y="64" width="98" height="196" rx="3" fill="%s"/>`, surface)
		fmt.Fprintf(&b, `<rect x="48" y="82" width="176" height="14" rx="2" fill="%s"/>`, ink)
		fmt.Fprintf(&b, `<rect x="48" y="106" width="190" height="8" rx="2" fill="%s"/>`, muted)
		fmt.Fprintf(&b, `<rect x="48" y="122" width="168" height="8" rx="2" fill="%s"/>`, muted)
		fmt.Fprintf(&b, `<rect x="282" y="82" width="68" height="10" rx="2" fill="%s"/>`, accent)
		fmt.Fprintf(&b, `<rect x="282" y="102" width="74" height="7" rx="2" fill="%s"/>`, muted)
		fmt.Fprintf(&b, `<rect x="282" y="116" width="64" height="7" rx="2" fill="%s"/>`, muted)
	}
	fmt.Fprintf(&b, `<rect y="276" width="400" height="24" fill="%s"/>`, surface)
	b.WriteString(`</svg>`)
	return b.String()
}

// 1. Appearance -> Themes (themes.php)
func (p *Panel) renderWPThemesScreenHTML(tid, searchQ, openThemeID, csrfToken string, pr *Principal) string {
	allThemes := p.ListInstalledThemes(tid)
	activeTheme := p.ActiveThemeForTenant(tid)
	q := strings.ToLower(strings.TrimSpace(searchQ))

	var themes []ThemeSpec
	for _, th := range allThemes {
		if q != "" {
			hay := strings.ToLower(th.Title + " " + th.Description + " " + th.Author + " " + strings.Join(th.Tags, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		themes = append(themes, th)
	}

	samples := p.ListContent(tid, "", "", "")
	previewURLFor := func(thID string) string {
		if len(samples) > 0 {
			tok, _ := p.IssuePreviewToken(pr, samples[0].Type, samples[0].ID, thID, 0, 2*time.Hour)
			return p.prefix + "/preview?token=" + url.QueryEscape(tok)
		}
		return p.prefix + "/customize?theme=" + url.QueryEscape(thID)
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">Themes <span class="title-count theme-count">%d</span></h1> `, len(themes))
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/themes/install">Add New Theme</a>`, html.EscapeString(p.prefix))
	b.WriteString(`<hr class="wp-header-end">`)

	b.WriteString(`<div class="wp-filter rg-themes-filter-bar">`)
	fmt.Fprintf(&b, `<search><form class="search-form" method="get" action="%s/themes">`, html.EscapeString(p.prefix))
	b.WriteString(`<label class="screen-reader-text" for="wp-filter-search-input">Search installed themes</label>`)
	fmt.Fprintf(&b, `<input type="search" id="wp-filter-search-input" class="wp-filter-search" name="s" value="%s" placeholder="Search installed themes..." data-rg-theme-search="true">`, html.EscapeString(searchQ))
	b.WriteString(`</form></search></div>`)

	b.WriteString(`<div class="theme-browser rendered"><div class="themes wp-clearfix" data-rg-theme-grid="true">`)
	for idx, th := range themes {
		isActive := th.ID == activeTheme.ID
		cardCls := "theme"
		if isActive {
			cardCls = "theme active"
		}
		modalID := "rg-theme-modal-" + th.ID
		searchBlob := strings.ToLower(th.Title + " " + th.Description + " " + th.Author + " " + strings.Join(th.Tags, " "))
		fmt.Fprintf(&b, `<div class="%s" data-slug="%s" data-rg-theme-card="%s">`, cardCls, html.EscapeString(th.ID), html.EscapeString(searchBlob))
		b.WriteString(`<div class="theme-screenshot">`)
		b.WriteString(renderThemeCardScreenshotSVG(th))
		b.WriteString(`</div>`)

		if th.HasUpdate {
			b.WriteString(`<div class="update-message notice inline notice-warning notice-alt"><p>New version available. `)
			fmt.Fprintf(&b, `<form method="post" action="%s/themes" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="update_theme"><input type="hidden" name="theme_id" value="%s"><button type="submit" class="button-link">Update now</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID))
			b.WriteString(`</p></div>`)
		}

		fmt.Fprintf(&b, `<button type="button" class="more-details" command="show-modal" commandfor="%s" data-rg-open-dialog="%s">Theme Details</button>`,
			html.EscapeString(modalID), html.EscapeString(modalID))

		b.WriteString(`<div class="theme-id-container">`)
		if isActive {
			fmt.Fprintf(&b, `<h2 class="theme-name" id="%s-name"><span>Active:</span> %s</h2>`, html.EscapeString(th.ID), html.EscapeString(th.Title))
			b.WriteString(`<div class="theme-actions">`)
			if th.BlockTheme {
				fmt.Fprintf(&b, `<a class="button button-primary customize" href="%s/site-editor?theme=%s">Customize</a> `,
					html.EscapeString(p.prefix), url.QueryEscape(th.ID))
			} else {
				fmt.Fprintf(&b, `<a class="button button-primary customize" href="%s/customize?theme=%s">Customize</a> `,
					html.EscapeString(p.prefix), url.QueryEscape(th.ID))
			}
			b.WriteString(`</div>`)
		} else {
			fmt.Fprintf(&b, `<h2 class="theme-name" id="%s-name">%s</h2>`, html.EscapeString(th.ID), html.EscapeString(th.Title))
			b.WriteString(`<div class="theme-actions">`)
			fmt.Fprintf(&b, `<form method="post" action="%s/themes" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><button type="submit" class="button activate" aria-label="Activate %s">Activate</button></form> `,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID), html.EscapeString(th.Title))
			fmt.Fprintf(&b, `<a class="button button-primary load-customize" href="%s/customize?theme=%s">Live Preview</a>`,
				html.EscapeString(p.prefix), url.QueryEscape(th.ID))
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div></div>`)

		// Theme Details Modal (.theme-overlay) with Prev/Next navigation, Auto-Updates, Live Preview, Activate & Delete
		prevID := themes[(idx-1+len(themes))%len(themes)].ID
		nextID := themes[(idx+1)%len(themes)].ID
		openAttr := ""
		if openThemeID != "" && openThemeID == th.ID {
			openAttr = ` data-rg-auto-open="true"`
		}
		fmt.Fprintf(&b, `<dialog id="%s" class="rg-wp-theme-modal" closedby="any" aria-labelledby="rg-th-title-%s"%s>`,
			html.EscapeString(modalID), html.EscapeString(th.ID), openAttr)
		b.WriteString(`<div class="theme-wrap wp-clearfix">`)
		b.WriteString(`<div class="theme-header">`)
		if len(themes) > 1 {
			fmt.Fprintf(&b, `<button type="button" class="left" data-rg-switch-dialog="rg-theme-modal-%s" aria-label="Show previous theme">&#8249;</button>`, html.EscapeString(prevID))
			fmt.Fprintf(&b, `<button type="button" class="right" data-rg-switch-dialog="rg-theme-modal-%s" aria-label="Show next theme">&#8250;</button>`, html.EscapeString(nextID))
		}
		fmt.Fprintf(&b, `<button type="button" class="close" command="close" commandfor="%s" data-rg-close-dialog="%s" aria-label="Close details dialog">&times;</button>`,
			html.EscapeString(modalID), html.EscapeString(modalID))
		b.WriteString(`</div>`)

		b.WriteString(`<div class="theme-about wp-clearfix">`)
		b.WriteString(`<div class="theme-screenshots"><div class="screenshot">`)
		b.WriteString(renderThemeCardScreenshotSVG(th))
		b.WriteString(`</div></div>`)

		b.WriteString(`<div class="theme-info">`)
		if isActive {
			b.WriteString(`<span class="current-label">Current Theme</span>`)
		}
		if th.BlockTheme {
			b.WriteString(` <span class="rg-wp-pill">Block Theme</span>`)
		}
		fmt.Fprintf(&b, `<h1 class="theme-name" id="rg-th-title-%s">%s <span class="theme-version">Version: %s</span></h1>`,
			html.EscapeString(th.ID), html.EscapeString(th.Title), html.EscapeString(th.Version))
		if th.AuthorURI != "" && IsSafeHrefOrSrc(th.AuthorURI) {
			fmt.Fprintf(&b, `<p class="theme-author">By <a href="%s" target="_blank" rel="noopener">%s</a></p>`,
				html.EscapeString(th.AuthorURI), html.EscapeString(th.Author))
		} else {
			fmt.Fprintf(&b, `<p class="theme-author">By %s</p>`, html.EscapeString(th.Author))
		}

		// Auto-update toggle matching WordPress 5.5+ Theme Details
		b.WriteString(`<div class="theme-autoupdate">`)
		nextAuto := "true"
		autoLabel := "Enable auto-updates"
		if th.AutoUpdate {
			nextAuto = "false"
			autoLabel = "Disable auto-updates"
		}
		fmt.Fprintf(&b, `<form method="post" action="%s/themes" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="toggle_autoupdate"><input type="hidden" name="theme_id" value="%s"><input type="hidden" name="enable" value="%s"><button type="submit" class="button-link">%s</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID), nextAuto, autoLabel)
		b.WriteString(`</div>`)

		fmt.Fprintf(&b, `<p class="theme-description">%s</p>`, html.EscapeString(th.Description))
		if th.ChildOf != "" {
			fmt.Fprintf(&b, `<p class="parent-theme">This is a child theme of <strong>%s</strong>.</p>`, html.EscapeString(th.ChildOf))
		}
		if len(th.Tags) > 0 {
			fmt.Fprintf(&b, `<p class="theme-tags"><span>Tags:</span> %s</p>`, html.EscapeString(strings.Join(th.Tags, ", ")))
		}
		b.WriteString(`</div></div>`)

		b.WriteString(`<div class="theme-actions"><div class="active-theme">`)
		if isActive {
			fmt.Fprintf(&b, `<a class="button button-primary" href="%s/customize?theme=%s">Customize</a> `, html.EscapeString(p.prefix), url.QueryEscape(th.ID))
			if th.BlockTheme {
				fmt.Fprintf(&b, `<a class="button" href="%s/site-editor?theme=%s">Site Editor</a> `, html.EscapeString(p.prefix), url.QueryEscape(th.ID))
			}
			fmt.Fprintf(&b, `<a class="button" href="%s/menus">Menus</a> `, html.EscapeString(p.prefix))
			fmt.Fprintf(&b, `<a class="button" href="%s/widgets">Widgets</a> `, html.EscapeString(p.prefix))
			fmt.Fprintf(&b, `<a class="button" href="%s/api/themes/export.zip?theme=%s">Export .zip</a>`, html.EscapeString(p.prefix), url.QueryEscape(th.ID))
		} else {
			fmt.Fprintf(&b, `<form method="post" action="%s/themes" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><button type="submit" class="button activate">Activate</button></form> `,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID))
			fmt.Fprintf(&b, `<a class="button button-primary" href="%s/customize?theme=%s">Live Preview</a> `,
				html.EscapeString(p.prefix), url.QueryEscape(th.ID))
			fmt.Fprintf(&b, `<a class="button" href="%s" target="_blank" rel="noopener">Preview Sample</a> `,
				html.EscapeString(previewURLFor(th.ID)))
			fmt.Fprintf(&b, `<a class="button" href="%s/api/themes/export.zip?theme=%s">Export .zip</a>`,
				html.EscapeString(p.prefix), url.QueryEscape(th.ID))
		}
		b.WriteString(`</div>`)
		if !isActive && len(allThemes) > 1 {
			fmt.Fprintf(&b, `<form method="post" action="%s/themes" class="inline-form delete-theme-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_theme"><input type="hidden" name="theme_id" value="%s"><button type="submit" class="button button-link-delete delete-theme" data-rg-confirm="Delete inactive theme %s?">Delete</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID), html.EscapeString(th.Title))
		}
		b.WriteString(`</div></div></dialog>`)
	}

	// Final "Add New Theme" tile inside .themes grid matching Native WordPress
	fmt.Fprintf(&b, `<div class="theme add-new-theme"><a href="%s/themes/install"><div class="theme-screenshot"><span class="rg-add-theme-plus" aria-hidden="true">+</span></div><h2 class="theme-name">Add New Theme</h2></a></div>`,
		html.EscapeString(p.prefix))
	b.WriteString(`</div></div>`)
	return b.String()
}

// 2. Appearance -> Add Themes (theme-install.php)
func (p *Panel) renderWPThemeInstallScreenHTML(tid, activeTab, searchQ string, showUpload bool, csrfToken string) string {
	installed := p.ListInstalledThemes(tid)
	activeTheme := p.ActiveThemeForTenant(tid)
	installedSet := make(map[string]bool, len(installed))
	for _, th := range installed {
		installedSet[th.ID] = true
	}

	if activeTab == "" {
		activeTab = "featured"
	}
	q := strings.ToLower(strings.TrimSpace(searchQ))
	var catalog []ThemeSpec
	for _, th := range append(CatalogThemes(), DefaultThemes()...) {
		if q != "" {
			hay := strings.ToLower(th.Title + " " + th.Description + " " + th.Author + " " + strings.Join(th.Tags, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		} else if activeTab == "block-themes" && !th.BlockTheme {
			continue
		} else if activeTab != "all" && activeTab != "featured" && !slices.Contains(th.Tags, activeTab) {
			continue
		}
		catalog = append(catalog, enrichThemeDefaults(th))
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Add Themes</h1> `)
	expStr := "false"
	uploadHidden := " hidden"
	if showUpload {
		expStr = "true"
		uploadHidden = ""
	}
	fmt.Fprintf(&b, `<button type="button" class="upload-view-toggle page-title-action" data-rg-toggle-upload="rg-upload-theme-wrap" aria-expanded="%s">Upload Theme</button>`, expStr)
	b.WriteString(`<hr class="wp-header-end">`)

	fmt.Fprintf(&b, `<div id="rg-upload-theme-wrap" class="upload-plugin-wrap"%s><div class="upload-plugin">`, uploadHidden)
	b.WriteString(`<p class="install-help">If you have a theme in a <code>.zip</code> or <code>.json</code> format, you may install or update it by uploading it here.</p>`)
	fmt.Fprintf(&b, `<form method="post" enctype="multipart/form-data" class="wp-upload-form" action="%s/themes/install">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="upload_theme">`, html.EscapeString(csrfToken))
	b.WriteString(`<label class="screen-reader-text" for="themezip">Theme zip file</label>`)
	b.WriteString(`<input type="file" id="themezip" name="themezip" accept=".zip,.json" required> `)
	b.WriteString(`<button type="submit" id="install-theme-submit" class="button">Install Now</button>`)
	b.WriteString(`</form></div></div>`)

	b.WriteString(`<div class="wp-filter">`)
	b.WriteString(`<div class="filter-count"><span class="count theme-count">` + strconv.Itoa(len(catalog)) + `</span></div>`)
	b.WriteString(`<ul class="filter-links">`)
	for _, tb := range [][2]string{
		{"featured", "Featured"},
		{"popular", "Popular"},
		{"latest", "Latest"},
		{"block-themes", "Block Themes"},
		{"all", "All Catalog"},
	} {
		cls := ""
		aria := ""
		if activeTab == tb[0] {
			cls = ` class="current"`
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<li><a href="%s/themes/install?tab=%s"%s%s>%s</a></li>`,
			html.EscapeString(p.prefix), url.QueryEscape(tb[0]), cls, aria, html.EscapeString(tb[1]))
	}
	b.WriteString(`</ul>`)
	fmt.Fprintf(&b, `<search><form class="search-form" method="get" action="%s/themes/install"><input type="hidden" name="tab" value="all">`, html.EscapeString(p.prefix))
	b.WriteString(`<label class="screen-reader-text" for="wp-filter-search-catalog">Search themes</label>`)
	fmt.Fprintf(&b, `<input type="search" id="wp-filter-search-catalog" class="wp-filter-search" name="s" value="%s" placeholder="Search themes...">`, html.EscapeString(searchQ))
	b.WriteString(`</form></search></div>`)

	b.WriteString(`<div class="theme-browser content-filterable rendered"><div class="themes wp-clearfix">`)
	for _, th := range catalog {
		isInstalled := installedSet[th.ID]
		isActive := th.ID == activeTheme.ID
		cls := "theme"
		if isActive {
			cls = "theme active"
		}
		fmt.Fprintf(&b, `<div class="%s" data-slug="%s">`, cls, html.EscapeString(th.ID))
		b.WriteString(`<div class="theme-screenshot">`)
		b.WriteString(renderThemeCardScreenshotSVG(th))
		b.WriteString(`</div>`)
		b.WriteString(`<div class="theme-id-container">`)
		fmt.Fprintf(&b, `<h3 class="theme-name">%s</h3>`, html.EscapeString(th.Title))
		b.WriteString(`<div class="theme-actions">`)
		if isActive {
			fmt.Fprintf(&b, `<a class="button button-primary" href="%s/customize?theme=%s">Customize</a>`, html.EscapeString(p.prefix), url.QueryEscape(th.ID))
		} else if isInstalled {
			fmt.Fprintf(&b, `<form method="post" action="%s/themes" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s"><button type="submit" class="button button-primary">Activate</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID))
		} else {
			fmt.Fprintf(&b, `<form method="post" action="%s/themes/install" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="install_catalog"><input type="hidden" name="theme_id" value="%s"><button type="submit" class="button button-primary">Install</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(th.ID))
		}
		b.WriteString(`</div></div></div>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// 3. Appearance -> Customize (customize.php — Native WordPress Live Customizer)
func (p *Panel) renderWPCustomizerScreenHTML(tid, themeID, autofocus, csrfToken string) string {
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	installed := p.ListInstalledThemes(tid)
	activeTh := p.ActiveThemeForTenant(tid)
	curTh := activeTh
	for _, th := range installed {
		if th.ID == thID {
			curTh = th
			break
		}
	}
	cust := p.GetCustomizerState(tid, curTh.ID, true)
	pages := p.ListContent(tid, "page", string(StatusPublished), "")
	menus := p.listMenus(tid)
	widgetsState := p.GetWidgetsState(tid)

	var b strings.Builder
	b.WriteString(`<div class="rg-wp-customizer" data-rg-customizer="true" data-device="desktop">`)

	// Left 300px #customize-controls Sidebar
	b.WriteString(`<aside id="customize-controls" class="wp-full-overlay-sidebar" aria-label="Customizer Controls">`)
	fmt.Fprintf(&b, `<form id="customize-controls-form" method="post" action="%s/customize?theme=%s">`,
		html.EscapeString(p.prefix), url.QueryEscape(curTh.ID))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme_id" value="%s">`,
		html.EscapeString(csrfToken), html.EscapeString(curTh.ID))

	b.WriteString(`<div id="customize-header-actions" class="wp-full-overlay-header">`)
	fmt.Fprintf(&b, `<a class="customize-controls-close" href="%s/themes" aria-label="Close Customizer">&times;</a>`, html.EscapeString(p.prefix))
	b.WriteString(`<div class="rg-cust-publish-group">`)
	b.WriteString(`<button type="submit" name="_intent" value="save_draft" class="button">Save Draft</button> `)
	if curTh.ID != activeTh.ID {
		b.WriteString(`<button type="submit" name="_intent" value="activate_and_publish" class="button button-primary">Activate &amp; Publish</button>`)
	} else {
		b.WriteString(`<button type="submit" name="_intent" value="publish" class="button button-primary">Publish</button>`)
	}
	b.WriteString(`</div></div>`)

	b.WriteString(`<div id="customize-theme-controls" role="group" aria-label="Customizer sections">`)
	b.WriteString(`<div class="customize-section-theme-header">`)
	if curTh.ID == activeTh.ID {
		b.WriteString(`<span class="customize-action">Customizing</span>`)
	} else {
		b.WriteString(`<span class="customize-action">Live Previewing</span>`)
	}
	fmt.Fprintf(&b, `<strong class="panel-title">%s</strong>`, html.EscapeString(curTh.Title))
	if cust.Status == "draft" {
		b.WriteString(` <span class="rg-wp-pill">Draft Saved</span>`)
	}
	fmt.Fprintf(&b, ` <a class="button button-small" href="%s/themes">Change</a>`, html.EscapeString(p.prefix))
	b.WriteString(`</div>`)

	openAttr := func(sec string) string {
		if autofocus == sec || (autofocus == "" && sec == "identity") {
			return " open"
		}
		return ""
	}

	// Section 1: Site Identity
	fmt.Fprintf(&b, `<details class="rg-cust-accordion" name="rg-customizer-panel"%s><summary><span class="accordion-section-title">Site Identity</span></summary><div class="rg-cust-section-body">`, openAttr("identity"))
	fmt.Fprintf(&b, `<label class="rg-se-field"><span>Site Title</span><input type="text" name="site_title" value="%s" data-rg-cust-bind="site-title"></label>`, html.EscapeString(cust.SiteTitle))
	fmt.Fprintf(&b, `<label class="rg-se-field"><span>Tagline</span><input type="text" name="tagline" value="%s" data-rg-cust-bind="tagline"></label>`, html.EscapeString(cust.Tagline))
	chkHeader := ""
	if cust.DisplayHeaderText {
		chkHeader = " checked"
	}
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="display_header_text" value="true"%s data-rg-cust-bind="show-tagline"> Display Site Title and Tagline</label>`, chkHeader)
	fmt.Fprintf(&b, `<label class="rg-se-field"><span>Site Icon Monogram</span><input type="text" name="site_icon_text" maxlength="4" placeholder="RG" value="%s"></label>`, html.EscapeString(cust.SiteIconText))
	fmt.Fprintf(&b, `<label class="rg-se-field"><span>Footer Credit</span><input type="text" name="footer_credit_text" value="%s" data-rg-cust-bind="footer-credit"></label>`, html.EscapeString(cust.FooterCreditText))
	b.WriteString(`</div></details>`)

	// Section 2: Colors & Dark Mode
	b.WriteString(p.renderCustomizerColorsAndDarkPaletteSectionHTML(cust, openAttr("colors")))

	// Section 2b: Typography & Layout CSS Variables
	b.WriteString(p.renderCustomizerTypographyAndLayoutSectionHTML(cust, openAttr("typography")))

	// Section 2c: Header & Background Media
	b.WriteString(p.renderCustomizerHeaderAndBackgroundMediaSectionHTML(context.Background(), tid, cust, openAttr("media")))

	// Section 3: Menus
	fmt.Fprintf(&b, `<details class="rg-cust-accordion" name="rg-customizer-panel"%s><summary><span class="accordion-section-title">Menus</span></summary><div class="rg-cust-section-body">`, openAttr("menus"))
	b.WriteString(`<p class="description">Assign saved menus to your theme's display locations.</p>`)
	for _, loc := range DefaultMenuLocations() {
		fmt.Fprintf(&b, `<label class="rg-se-field"><span>%s</span><select name="menu_loc_%s"><option value="">&mdash; Select &mdash;</option>`,
			html.EscapeString(loc.Title), html.EscapeString(loc.Slug))
		assigned := cust.MenuLocations[loc.Slug]
		for _, m := range menus {
			mslug := m.Slug
			if mslug == "" {
				mslug = m.Location
			}
			sel := ""
			if assigned == mslug {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(mslug), sel, html.EscapeString(m.Title))
		}
		b.WriteString(`</select></label>`)
	}
	fmt.Fprintf(&b, `<p><a class="button button-small" href="%s/menus">Open Full Menu Builder</a></p>`, html.EscapeString(p.prefix))
	b.WriteString(`</div></details>`)

	// Section 4: Widgets
	fmt.Fprintf(&b, `<details class="rg-cust-accordion" name="rg-customizer-panel"%s><summary><span class="accordion-section-title">Widgets</span></summary><div class="rg-cust-section-body">`, openAttr("widgets"))
	for _, area := range DefaultWidgetAreas() {
		cnt := 0
		for _, w := range widgetsState.Widgets {
			if w.AreaID == area.ID {
				cnt++
			}
		}
		fmt.Fprintf(&b, `<div class="rg-cust-widget-summary"><strong>%s</strong> <span>(%d active)</span></div>`, html.EscapeString(area.Name), cnt)
	}
	fmt.Fprintf(&b, `<p><a class="button button-small" href="%s/widgets">Edit Widget Areas</a></p>`, html.EscapeString(p.prefix))
	b.WriteString(`</div></details>`)

	// Section 5: Homepage Settings
	fmt.Fprintf(&b, `<details class="rg-cust-accordion" name="rg-customizer-panel"%s><summary><span class="accordion-section-title">Homepage Settings</span></summary><div class="rg-cust-section-body">`, openAttr("homepage"))
	chkPosts := ""
	chkPage := ""
	if cust.ShowOnFront == "page" {
		chkPage = " checked"
	} else {
		chkPosts = " checked"
	}
	b.WriteString(`<fieldset><legend class="screen-reader-text">Your homepage displays</legend>`)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="radio" name="show_on_front" value="posts"%s> Your latest posts</label>`, chkPosts)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="radio" name="show_on_front" value="page"%s> A static page</label>`, chkPage)
	b.WriteString(`</fieldset>`)
	b.WriteString(`<label class="rg-se-field"><span>Homepage</span><select name="page_on_front"><option value="">&mdash; Select &mdash;</option>`)
	for _, pg := range pages {
		sel := ""
		if cust.PageOnFront == pg.ID || cust.PageOnFront == pg.Slug {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(pg.ID), sel, html.EscapeString(pg.Title))
	}
	b.WriteString(`</select></label>`)
	b.WriteString(`<label class="rg-se-field"><span>Posts page</span><select name="page_for_posts"><option value="">&mdash; Select &mdash;</option>`)
	for _, pg := range pages {
		sel := ""
		if cust.PageForPosts == pg.ID || cust.PageForPosts == pg.Slug {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(pg.ID), sel, html.EscapeString(pg.Title))
	}
	b.WriteString(`</select></label></div></details>`)

	// Section 6: Additional CSS + Dedicated Additional CSS Revisions Rollback
	b.WriteString(p.renderCustomizerAdditionalCSSWithRevisionsHTML(tid, curTh.ID, cust, openAttr("css")))

	// Section 7: Accessibility (WCAG), Revision Rollback, Reset & Export
	b.WriteString(p.renderCustomizerGovernanceSectionHTML(tid, curTh.ID, openAttr("governance")))

	b.WriteString(`</div>`) // #customize-theme-controls

	b.WriteString(`<div class="wp-full-overlay-footer"><div class="devices" role="group" aria-label="Responsive preview size">`)
	b.WriteString(`<button type="button" class="preview-desktop active" data-rg-cust-device="desktop" aria-pressed="true">Desktop</button>`)
	b.WriteString(`<button type="button" class="preview-tablet" data-rg-cust-device="tablet" aria-pressed="false">Tablet</button>`)
	b.WriteString(`<button type="button" class="preview-mobile" data-rg-cust-device="mobile" aria-pressed="false">Mobile</button>`)
	b.WriteString(`</div>`)
	b.WriteString(`<div class="rg-cust-scheme-group" role="group" aria-label="Preview color scheme">`)
	b.WriteString(`<button type="button" class="button button-small" data-rg-cust-scheme="system" aria-pressed="true">System</button>`)
	b.WriteString(`<button type="button" class="button button-small" data-rg-cust-scheme="light" aria-pressed="false">Light</button>`)
	b.WriteString(`<button type="button" class="button button-small" data-rg-cust-scheme="dark" aria-pressed="false">Dark</button>`)
	b.WriteString(`</div></div>`)
	b.WriteString(`</form></aside>`)

	// Right Live Preview Stage: Same-origin isolated <iframe> (zero CSS bleed into Admin chrome!)
	pvSig := p.SignCustomizerPreviewToken(tid, curTh.ID)
	previewFrameSrc := fmt.Sprintf("%s/customize/preview-frame?theme=%s&draft=1&customize_preview=1&pv_sig=%s", p.prefix, url.QueryEscape(curTh.ID), url.QueryEscape(pvSig))
	if realBase := strings.TrimSpace(p.cfg.CustomizerPreviewURL); realBase != "" {
		sep := "?"
		if strings.Contains(realBase, "?") {
			sep = "&"
		}
		previewFrameSrc = fmt.Sprintf("%s%stheme_preview=%s&draft=1&customize_preview=1&pv_sig=%s", realBase, sep, url.QueryEscape(curTh.ID), url.QueryEscape(pvSig))
	}
	b.WriteString(`<div id="customize-preview" class="wp-full-overlay-main"><div class="rg-cust-preview-viewport" data-rg-cust-viewport="true">`)
	fmt.Fprintf(&b, `<iframe id="rg-customize-preview-iframe" class="rg-cust-preview-iframe" title="Live Site Preview" src="%s" data-rg-preview-base="%s"></iframe>`,
		html.EscapeString(previewFrameSrc), html.EscapeString(previewFrameSrc))
	b.WriteString(`</div></div>`)

	b.WriteString(`</div>`)
	return b.String()
}

// 4. Appearance -> Widgets (widgets.php)
func (p *Panel) renderWPWidgetsScreenHTML(tid, csrfToken string) string {
	return p.renderWPWidgetsV20ScreenHTML(tid, csrfToken)
}

// 5. Appearance -> Menus (nav-menus.php — 1:1 Edit Menus & Manage Locations)
func (p *Panel) renderWPMenusScreenHTML(tid, actionTab, selectedMenuSlug, csrfToken, metaBoxesHTML string, hiddenCols []string) string {
	menus := p.listMenus(tid)
	locMap := p.GetMenuLocations(tid)
	isCreateNew := selectedMenuSlug == "new" || (len(menus) == 0 && actionTab != "locations")

	var activeMenu NavigationMenu
	if !isCreateNew && len(menus) > 0 {
		found := false
		for _, m := range menus {
			ms := m.Slug
			if ms == "" {
				ms = m.Location
			}
			if selectedMenuSlug != "" && (ms == selectedMenuSlug || m.Location == selectedMenuSlug) {
				activeMenu = m
				found = true
				break
			}
		}
		if !found {
			activeMenu = menus[0]
		}
	}
	activeSlug := activeMenu.Slug
	if activeSlug == "" {
		activeSlug = activeMenu.Location
	}
	if isCreateNew {
		activeSlug = ""
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Menus</h1>`)
	if actionTab != "locations" && !isCreateNew {
		fmt.Fprintf(&b, ` <a class="page-title-action" href="%s/menus?menu=new">Create New Menu</a>`, html.EscapeString(p.prefix))
	}
	b.WriteString(`<hr class="wp-header-end">`)

	// Top Secondary Tabs: Edit Menus | Manage Locations
	b.WriteString(`<nav class="nav-tab-wrapper wp-clearfix" aria-label="Secondary menu">`)
	editCls, locCls := "nav-tab nav-tab-active", "nav-tab"
	editAria, locAria := ` aria-current="page"`, ""
	if actionTab == "locations" {
		editCls, locCls = "nav-tab", "nav-tab nav-tab-active"
		editAria, locAria = "", ` aria-current="page"`
	}
	fmt.Fprintf(&b, `<a href="%s/menus" class="%s"%s>Edit Menus</a>`, html.EscapeString(p.prefix), editCls, editAria)
	fmt.Fprintf(&b, `<a href="%s/menus?action=locations" class="%s"%s>Manage Locations</a>`, html.EscapeString(p.prefix), locCls, locAria)
	b.WriteString(`</nav>`)

	if actionTab == "locations" {
		b.WriteString(`<div id="menu-locations-wrap">`)
		b.WriteString(`<p>Your theme supports 3 menus. Select which menu appears in each location.</p>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/menus?action=locations">`, html.EscapeString(p.prefix))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_locations">`, html.EscapeString(csrfToken))
		b.WriteString(`<table class="widefat fixed" id="menu-locations-table"><thead><tr><th scope="col" class="manage-column column-locations">Theme Location</th><th scope="col" class="manage-column column-menus">Assigned Menu</th></tr></thead><tbody class="menu-locations">`)
		for _, dl := range DefaultMenuLocations() {
			assigned := locMap[dl.Slug]
			b.WriteString(`<tr class="menu-locations-row"><td class="menu-location-title"><strong>` + html.EscapeString(dl.Title) + `</strong><p class="description">` + html.EscapeString(dl.Description) + `</p></td>`)
			b.WriteString(`<td class="menu-location-menus"><select name="loc_` + html.EscapeString(dl.Slug) + `"><option value="">&mdash; Select a Menu &mdash;</option>`)
			for _, m := range menus {
				ms := m.Slug
				if ms == "" {
					ms = m.Location
				}
				sel := ""
				if assigned == ms {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(ms), sel, html.EscapeString(m.Title))
			}
			b.WriteString(`</select> <span class="locations-row-links">`)
			if assigned != "" {
				fmt.Fprintf(&b, `<a href="%s/menus?menu=%s">Edit</a> | `, html.EscapeString(p.prefix), url.QueryEscape(assigned))
			}
			fmt.Fprintf(&b, `<a href="%s/menus?menu=new">Use new menu</a></span></td></tr>`, html.EscapeString(p.prefix))
		}
		b.WriteString(`</tbody></table>`)
		b.WriteString(`<p class="button-controls"><button type="submit" class="button button-primary">Save Changes</button></p></form></div>`)
		return b.String()
	}

	// Menu Selector Bar (.manage-menus)
	b.WriteString(`<div class="manage-menus">`)
	if len(menus) > 0 {
		fmt.Fprintf(&b, `<form method="get" action="%s/menus" class="rg-menu-select-form">`, html.EscapeString(p.prefix))
		b.WriteString(`<label for="select-menu-to-edit" class="selected-menu">Select a menu to edit:</label> `)
		b.WriteString(`<select name="menu" id="select-menu-to-edit">`)
		for _, m := range menus {
			ms := m.Slug
			if ms == "" {
				ms = m.Location
			}
			sel := ""
			if !isCreateNew && ms == activeSlug {
				sel = " selected"
			}
			var locLabels []string
			for _, dl := range DefaultMenuLocations() {
				if locMap[dl.Slug] == ms {
					locLabels = append(locLabels, dl.Title)
				}
			}
			lbl := m.Title
			if len(locLabels) > 0 {
				lbl += " (" + strings.Join(locLabels, ", ") + ")"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(ms), sel, html.EscapeString(lbl))
		}
		b.WriteString(`</select> <span class="submit-btn"><button type="submit" class="button">Select</button></span> `)
		fmt.Fprintf(&b, `<span class="add-new-menu-action">or <a href="%s/menus?menu=new">create a new menu</a>. Don&#8217;t forget to save your changes!</span></form>`,
			html.EscapeString(p.prefix))
	} else {
		b.WriteString(`<span>Edit your menu below, or create a new menu. Don&#8217;t forget to save your changes!</span>`)
	}
	b.WriteString(`</div>`)

	pages := p.ListContent(tid, "page", string(StatusPublished), "")
	posts := p.ListContent(tid, "post", string(StatusPublished), "")
	cats := p.ListTerms(tid, "category")
	flatItems := FlattenMenuItems(activeMenu.Items)
	itemsJSONBytes, _ := json.Marshal(activeMenu.Items)
	if len(activeMenu.Items) == 0 {
		itemsJSONBytes = []byte(`[]`)
	}

	// Two-Column #nav-menus-frame
	b.WriteString(`<div id="nav-menus-frame" class="wp-clearfix" data-rg-nav-menus="true">`)

	// Left #menu-settings-column (280px Add Menu Items Accordion)
	b.WriteString(`<div id="menu-settings-column" class="metabox-holder">`)
	b.WriteString(`<h2>Add menu items</h2>`)
	b.WriteString(`<div id="side-sortables" class="accordion-container">`)

	targetMenuVal := activeSlug
	if targetMenuVal == "" {
		targetMenuVal = "primary"
	}
	targetTitleVal := activeMenu.Title
	if targetTitleVal == "" {
		targetTitleVal = "Primary Navigation"
	}

	// 1) Pages Accordion
	b.WriteString(`<details class="accordion-section" open><summary class="accordion-section-title"><span>Pages</span></summary><div class="accordion-section-content">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/menus?menu=%s" data-rg-menu-adder="page">`, html.EscapeString(p.prefix), url.QueryEscape(targetMenuVal))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="add_menu_items"><input type="hidden" name="menu_slug" value="%s"><input type="hidden" name="menu_title" value="%s"><input type="hidden" name="item_kind" value="page">`,
		html.EscapeString(csrfToken), html.EscapeString(targetMenuVal), html.EscapeString(targetTitleVal))
	b.WriteString(`<div class="tabs-panel-active rg-menu-checklist">`)
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="add_home" value="1" data-label="Home" data-url="/"> Home</label>`)
	for _, pg := range pages {
		fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="object_ids" value="%s" data-label="%s" data-url="/pages/%s"> %s</label>`,
			html.EscapeString(pg.ID), html.EscapeString(pg.Title), html.EscapeString(pg.Slug), html.EscapeString(pg.Title))
	}
	b.WriteString(`</div><p class="button-controls wp-clearfix"><span class="list-controls"><button type="button" class="button-link select-all" data-rg-select-all-menu="true">Select All</button></span> <span class="add-to-menu"><button type="submit" class="button submit-add-to-menu right">Add to Menu</button></span></p></form></div></details>`)

	// 2) Posts Accordion
	b.WriteString(`<details class="accordion-section"><summary class="accordion-section-title"><span>Posts</span></summary><div class="accordion-section-content">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/menus?menu=%s" data-rg-menu-adder="post">`, html.EscapeString(p.prefix), url.QueryEscape(targetMenuVal))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="add_menu_items"><input type="hidden" name="menu_slug" value="%s"><input type="hidden" name="menu_title" value="%s"><input type="hidden" name="item_kind" value="post">`,
		html.EscapeString(csrfToken), html.EscapeString(targetMenuVal), html.EscapeString(targetTitleVal))
	b.WriteString(`<div class="tabs-panel-active rg-menu-checklist">`)
	if len(posts) == 0 {
		b.WriteString(`<p class="description">No published posts yet.</p>`)
	}
	for _, pt := range posts {
		fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="object_ids" value="%s" data-label="%s" data-url="/posts/%s"> %s</label>`,
			html.EscapeString(pt.ID), html.EscapeString(pt.Title), html.EscapeString(pt.Slug), html.EscapeString(pt.Title))
	}
	b.WriteString(`</div><p class="button-controls wp-clearfix"><span class="list-controls"><button type="button" class="button-link select-all" data-rg-select-all-menu="true">Select All</button></span> <span class="add-to-menu"><button type="submit" class="button submit-add-to-menu right">Add to Menu</button></span></p></form></div></details>`)

	// 3) Custom Links Accordion
	b.WriteString(`<details class="accordion-section" open><summary class="accordion-section-title"><span>Custom Links</span></summary><div class="accordion-section-content">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/menus?menu=%s" data-rg-menu-adder="custom">`, html.EscapeString(p.prefix), url.QueryEscape(targetMenuVal))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="add_menu_items"><input type="hidden" name="menu_slug" value="%s"><input type="hidden" name="menu_title" value="%s"><input type="hidden" name="item_kind" value="custom">`,
		html.EscapeString(csrfToken), html.EscapeString(targetMenuVal), html.EscapeString(targetTitleVal))
	b.WriteString(`<p><label class="howto" for="custom-menu-item-url"><span>URL</span> <input id="custom-menu-item-url" name="custom_url" type="text" class="code menu-item-textbox" placeholder="https://"></label></p>`)
	b.WriteString(`<p><label class="howto" for="custom-menu-item-name"><span>Link Text</span> <input id="custom-menu-item-name" name="custom_label" type="text" class="regular-text menu-item-textbox" placeholder="Menu item"></label></p>`)
	b.WriteString(`<p class="button-controls wp-clearfix"><span class="add-to-menu"><button type="submit" class="button submit-add-to-menu right">Add to Menu</button></span></p></form></div></details>`)

	// 4) Categories Accordion
	b.WriteString(`<details class="accordion-section"><summary class="accordion-section-title"><span>Categories</span></summary><div class="accordion-section-content">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/menus?menu=%s" data-rg-menu-adder="category">`, html.EscapeString(p.prefix), url.QueryEscape(targetMenuVal))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="add_menu_items"><input type="hidden" name="menu_slug" value="%s"><input type="hidden" name="menu_title" value="%s"><input type="hidden" name="item_kind" value="category">`,
		html.EscapeString(csrfToken), html.EscapeString(targetMenuVal), html.EscapeString(targetTitleVal))
	b.WriteString(`<div class="tabs-panel-active rg-menu-checklist">`)
	if len(cats) == 0 {
		b.WriteString(`<p class="description">No categories created yet.</p>`)
	}
	for _, ct := range cats {
		fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="object_ids" value="%s" data-label="%s" data-url="/category/%s"> %s</label>`,
			html.EscapeString(ct.ID), html.EscapeString(ct.Name), html.EscapeString(ct.Slug), html.EscapeString(ct.Name))
	}
	b.WriteString(`</div><p class="button-controls wp-clearfix"><span class="list-controls"><button type="button" class="button-link select-all" data-rg-select-all-menu="true">Select All</button></span> <span class="add-to-menu"><button type="submit" class="button submit-add-to-menu right">Add to Menu</button></span></p></form></div></details>`)

	b.WriteString(`</div></div>`) // #menu-settings-column

	// Right #menu-management-liquid (Menu Structure & Settings)
	b.WriteString(`<div id="menu-management-liquid"><div id="menu-management"><div class="menu-edit">`)
	fmt.Fprintf(&b, `<form id="update-nav-menu" method="post" action="%s/menus" data-rg-menu-builder="true" data-rg-acf-form-scope="true">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_menu_full">`, html.EscapeString(csrfToken))
	locFieldVal := activeSlug
	if locFieldVal == "" {
		locFieldVal = "primary"
	}
	fmt.Fprintf(&b, `<input type="hidden" id="menu-loc" name="location" value="%s">`, html.EscapeString(locFieldVal))

	b.WriteString(`<div id="nav-menu-header"><div class="major-publishing-actions wp-clearfix">`)
	menuNameVal := activeMenu.Title
	if isCreateNew {
		menuNameVal = ""
	} else if menuNameVal == "" {
		menuNameVal = "Primary Navigation"
	}
	fmt.Fprintf(&b, `<label class="menu-name-label" for="menu-title">Menu Name</label> <input name="title" id="menu-title" type="text" class="regular-text menu-item-textbox" value="%s" placeholder="Enter menu name" required>`,
		html.EscapeString(menuNameVal))
	b.WriteString(`<div class="publishing-action">`)
	if isCreateNew {
		b.WriteString(`<button type="submit" class="button button-primary button-large menu-save">Create Menu</button>`)
	} else {
		b.WriteString(`<button type="submit" class="button button-primary button-large menu-save">Save Menu</button>`)
	}
	b.WriteString(`</div></div></div>`)

	b.WriteString(`<div id="post-body"><div id="post-body-content" class="wp-clearfix">`)
	b.WriteString(`<h3>Menu Structure</h3>`)
	b.WriteString(`<p class="drag-instructions">Add menu items from the column on the left. Reorder or indent items below to create nested sub-menus.</p>`)

	showTarget := !slices.Contains(hiddenCols, "link-target")
	showTitleAttr := !slices.Contains(hiddenCols, "title-attribute")
	showClasses := !slices.Contains(hiddenCols, "css-classes")
	showXFN := !slices.Contains(hiddenCols, "xfn")
	showDesc := !slices.Contains(hiddenCols, "description")

	b.WriteString(`<ul class="menu ui-sortable" id="menu-to-edit">`)
	for idx, it := range flatItems {
		depth := min(max(it.Depth, 0), 5)
		kindLbl := "Custom Link"
		switch it.Type {
		case "page":
			kindLbl = "Page"
		case "post":
			kindLbl = "Post"
		case "category", "taxonomy":
			kindLbl = "Category"
		}
		fmt.Fprintf(&b, `<li class="menu-item menu-item-depth-%d" data-menu-item-id="%s" data-depth="%d">`, depth, html.EscapeString(it.ID), depth)
		b.WriteString(`<details class="menu-item-details-card">`)
		b.WriteString(`<summary class="menu-item-bar"><span class="menu-item-handle"><span class="item-title"><span class="menu-item-title">`)
		b.WriteString(html.EscapeString(it.Label))
		b.WriteString(`</span>`)
		if depth > 0 {
			b.WriteString(` <span class="is-submenu">sub item</span>`)
		}
		fmt.Fprintf(&b, `</span><span class="item-controls"><span class="item-type">%s</span></span></span></summary>`, html.EscapeString(kindLbl))

		b.WriteString(`<div class="menu-item-settings wp-clearfix">`)
		fmt.Fprintf(&b, `<input type="hidden" name="item_id_%d" value="%s">`, idx, html.EscapeString(it.ID))
		fmt.Fprintf(&b, `<input type="hidden" name="item_type_%d" value="%s">`, idx, html.EscapeString(it.Type))
		fmt.Fprintf(&b, `<input type="hidden" name="item_cid_%d" value="%s">`, idx, html.EscapeString(it.ContentID))
		fmt.Fprintf(&b, `<input type="hidden" name="item_depth_%d" value="%d" data-rg-item-depth="true">`, idx, depth)

		if it.Type == "" || it.Type == "custom" {
			fmt.Fprintf(&b, `<p class="description description-wide"><label>URL<br><input type="text" class="widefat code edit-menu-item-url" name="item_url_%d" value="%s"></label></p>`,
				idx, html.EscapeString(it.URL))
		} else {
			fmt.Fprintf(&b, `<input type="hidden" name="item_url_%d" value="%s">`, idx, html.EscapeString(it.URL))
		}
		fmt.Fprintf(&b, `<p class="description description-wide"><label>Navigation Label<br><input type="text" class="widefat edit-menu-item-title" name="item_label_%d" value="%s" data-rg-item-label-input="true"></label></p>`,
			idx, html.EscapeString(it.Label))
		if showTitleAttr {
			fmt.Fprintf(&b, `<p class="description description-wide"><label>Title Attribute<br><input type="text" class="widefat" name="item_title_attr_%d" value="%s"></label></p>`,
				idx, html.EscapeString(it.TitleAttr))
		}
		if showTarget {
			chkBlank := ""
			if it.Target == "_blank" {
				chkBlank = " checked"
			}
			fmt.Fprintf(&b, `<p class="field-link-target description"><label><input type="checkbox" name="item_target_%d" value="_blank"%s> Open link in a new tab</label></p>`, idx, chkBlank)
		}
		if showClasses {
			fmt.Fprintf(&b, `<p class="description description-thin"><label>CSS Classes (optional)<br><input type="text" class="widefat" name="item_classes_%d" value="%s"></label></p>`,
				idx, html.EscapeString(it.CSSClasses))
		}
		if showXFN {
			fmt.Fprintf(&b, `<p class="description description-thin"><label>Link Relationship (XFN)<br><input type="text" class="widefat" name="item_xfn_%d" value="%s"></label></p>`,
				idx, html.EscapeString(it.XFN))
		}
		if showDesc {
			fmt.Fprintf(&b, `<p class="description description-wide"><label>Description<br><textarea class="widefat" rows="2" name="item_desc_%d">%s</textarea></label></p>`,
				idx, html.EscapeString(it.Description))
		}

		b.WriteString(`<p class="field-move description-wide"><span>Move:</span> `)
		b.WriteString(`<button type="button" class="button-link" data-rg-menu-move="up">Up one</button> | `)
		b.WriteString(`<button type="button" class="button-link" data-rg-menu-move="down">Down one</button> | `)
		b.WriteString(`<button type="button" class="button-link" data-rg-menu-move="indent">Sub-item (indent)</button> | `)
		b.WriteString(`<button type="button" class="button-link" data-rg-menu-move="outdent">Out from under parent</button>`)
		b.WriteString(`</p>`)
		b.WriteString(`<div class="menu-item-actions description-wide submitbox"><button type="button" class="item-delete submitdelete deletion button-link button-link-delete" data-rg-menu-remove="true">Remove</button></div>`)
		b.WriteString(`</div></details></li>`)
	}
	b.WriteString(`</ul>`)
	fmt.Fprintf(&b, `<input type="hidden" name="item_count" id="rg-menu-item-count" value="%d">`, len(flatItems))
	// Preserves backward compatibility with JSON callers & progressive enhancement sync
	fmt.Fprintf(&b, `<textarea id="rg-menu-json" name="items_json" hidden>%s</textarea>`, html.EscapeString(string(itemsJSONBytes)))

	if metaBoxesHTML != "" {
		b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
		b.WriteString(metaBoxesHTML)
		b.WriteString(`</div>`)
	}

	// Menu Settings (Auto add pages + Display locations)
	b.WriteString(`<div class="menu-settings"><h3>Menu Settings</h3>`)
	chkAuto := ""
	if activeMenu.AutoAddPages {
		chkAuto = " checked"
	}
	b.WriteString(`<fieldset class="menu-settings-group auto-add-pages"><legend class="menu-settings-group-name howto">Auto add pages</legend><div class="menu-settings-input checkbox-input">`)
	fmt.Fprintf(&b, `<label><input type="checkbox" name="auto_add_pages" value="true"%s> Automatically add new top-level pages to this menu</label>`, chkAuto)
	b.WriteString(`</div></fieldset>`)

	b.WriteString(`<fieldset class="menu-settings-group menu-theme-locations"><legend class="menu-settings-group-name howto">Display location</legend><div class="menu-settings-input checkbox-input">`)
	for _, dl := range DefaultMenuLocations() {
		chkLoc := ""
		if !isCreateNew && activeSlug != "" && (locMap[dl.Slug] == activeSlug || slices.Contains(activeMenu.Locations, dl.Slug)) {
			chkLoc = " checked"
		}
		fmt.Fprintf(&b, `<div class="rg-menu-loc-check"><label><input type="checkbox" name="menu_locations" value="%s"%s> %s</label></div>`,
			html.EscapeString(dl.Slug), chkLoc, html.EscapeString(dl.Title))
	}
	b.WriteString(`</div></fieldset></div>`)
	b.WriteString(`</div></div>`) // #post-body

	b.WriteString(`<div id="nav-menu-footer"><div class="major-publishing-actions wp-clearfix">`)
	b.WriteString(`<div class="publishing-action">`)
	if isCreateNew {
		b.WriteString(`<button type="submit" class="button button-primary button-large menu-save">Create Menu</button>`)
	} else {
		b.WriteString(`<button type="submit" class="button button-primary button-large menu-save">Save Menu</button>`)
	}
	b.WriteString(`</div></div></div></form>`)

	if !isCreateNew && activeSlug != "" {
		fmt.Fprintf(&b, `<form method="post" action="%s/menus" class="rg-delete-menu-bar"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_menu"><input type="hidden" name="menu_slug" value="%s"><button type="submit" class="button-link button-link-delete submitdelete deletion" data-rg-confirm="You are about to permanently delete menu %s. Continue?">Delete Menu</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(activeSlug), html.EscapeString(activeMenu.Title))
	}
	b.WriteString(`</div></div></div></div>`)
	return b.String()
}

// 6. Appearance -> Patterns (/patterns)
func (p *Panel) renderWPPatternsScreenHTML(tid, activeCategory, csrfToken string) string {
	patterns := p.ListAllPatterns(tid, activeCategory)

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Patterns</h1> `)
	b.WriteString(`<button type="button" class="page-title-action" command="show-modal" commandfor="rg-new-pattern-modal" data-rg-open-dialog="rg-new-pattern-modal">Add New Pattern</button>`)
	b.WriteString(`<hr class="wp-header-end">`)

	b.WriteString(`<div class="wp-filter"><ul class="filter-links">`)
	for _, cat := range [][2]string{
		{"", "All Patterns"},
		{"my-patterns", "My Patterns"},
		{"synced", "Synced"},
		{"featured", "Featured"},
		{"banners", "Banners"},
		{"columns", "Columns"},
		{"text", "Text"},
		{"quotes", "Quotes"},
	} {
		cls := ""
		aria := ""
		if activeCategory == cat[0] {
			cls = ` class="current"`
			aria = ` aria-current="page"`
		}
		href := p.prefix + "/patterns"
		if cat[0] != "" {
			href += "?category=" + url.QueryEscape(cat[0])
		}
		fmt.Fprintf(&b, `<li><a href="%s"%s%s>%s</a></li>`, html.EscapeString(href), cls, aria, html.EscapeString(cat[1]))
	}
	b.WriteString(`</ul></div>`)

	b.WriteString(`<div class="rg-patterns-grid">`)
	for _, pat := range patterns {
		b.WriteString(`<article class="postbox rg-pattern-card"><div class="postbox-header"><h2 class="hndle">`)
		b.WriteString(html.EscapeString(pat.Title))
		b.WriteString(`</h2><div>`)
		if pat.Synced {
			b.WriteString(`<span class="rg-wp-pill rg-wp-pill-synced">Synced</span>`)
		} else {
			b.WriteString(`<span class="rg-wp-pill">Standard</span>`)
		}
		b.WriteString(`</div></div><div class="inside">`)
		if pat.Description != "" {
			fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(pat.Description))
		}
		fmt.Fprintf(&b, `<p class="rg-pattern-meta"><code>%s</code> &middot; %d block(s)</p>`, html.EscapeString(pat.Slug), len(pat.Blocks))
		b.WriteString(`<div class="rg-pattern-actions">`)
		fmt.Fprintf(&b, `<form method="post" action="%s/patterns" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="duplicate"><input type="hidden" name="slug" value="%s"><button type="submit" class="button button-small">Duplicate</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(pat.Slug))
		if !pat.IsBuiltIn && pat.PluginSlug == "" {
			fmt.Fprintf(&b, ` <form method="post" action="%s/patterns" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete"><input type="hidden" name="slug" value="%s"><button type="submit" class="button button-small button-link-delete" data-rg-confirm="Delete pattern %s?">Delete</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(pat.Slug), html.EscapeString(pat.Title))
		}
		b.WriteString(`</div></div></article>`)
	}
	b.WriteString(`</div>`)

	// Add New Pattern Modal (<dialog closedby="any">)
	b.WriteString(`<dialog id="rg-new-pattern-modal" class="rg-modal-dialog" closedby="any" aria-labelledby="rg-new-pat-title">`)
	b.WriteString(`<h1 id="rg-new-pat-title">Create Pattern</h1>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/patterns">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="create">`, html.EscapeString(csrfToken))
	b.WriteString(`<p><label>Name<br><input type="text" name="title" class="widefat" placeholder="e.g., Newsletter Signup Callout" required autofocus></label></p>`)
	b.WriteString(`<p><label>Description<br><input type="text" name="description" class="widefat" placeholder="Describe how this pattern is used"></label></p>`)
	b.WriteString(`<p><label>Category<br><input type="text" name="category" class="widefat" value="my-patterns"></label></p>`)
	b.WriteString(`<p><label>Headline<br><input type="text" name="heading" class="widefat" value="Stay Connected"></label></p>`)
	b.WriteString(`<p><label>Body Copy<br><textarea name="body" class="widefat" rows="3">Subscribe for weekly engineering dispatches.</textarea></label></p>`)
	b.WriteString(`<p><label class="inline-check-label"><input type="checkbox" name="synced" value="true" checked> Synced (updates everywhere this pattern is used)</label></p>`)
	b.WriteString(`<div class="rg-dialog-footer"><button type="button" class="button" command="close" commandfor="rg-new-pattern-modal" data-rg-close-dialog="rg-new-pattern-modal">Cancel</button> <button type="submit" class="button button-primary">Create</button></div>`)
	b.WriteString(`</form></dialog>`)
	return b.String()
}

// 7. Appearance -> Theme File Editor (theme-editor.php)
func (p *Panel) renderWPThemeEditorScreenHTML(tid, themeID, selectedFile, csrfToken string) string {
	installed := p.ListInstalledThemes(tid)
	activeTh := p.ActiveThemeForTenant(tid)
	curTh := activeTh
	for _, th := range installed {
		if th.ID == Slugify(themeID) {
			curTh = th
			break
		}
	}
	files := p.GetThemeFiles(tid, curTh.ID)
	if !isAllowedThemeEditorFile(selectedFile) {
		selectedFile = "style.css"
	}
	content := files[selectedFile]
	fileLabel := selectedFile
	for _, pair := range ThemeEditorFileLabels() {
		if pair[0] == selectedFile {
			fileLabel = pair[1]
			break
		}
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Edit Themes</h1><hr class="wp-header-end">`)
	b.WriteString(`<div class="notice notice-info inline"><p><strong>Heads up!</strong> Direct edits to <code>style.css</code> and <code>theme.json</code> are validated for strict Content-Security-Policy safety before taking effect. <button type="button" class="button-link" command="show-modal" commandfor="rg-theme-editor-heads-up" data-rg-open-dialog="rg-theme-editor-heads-up">Read safety guidance</button></p></div>`)

	b.WriteString(`<div class="fileedit-sub"><div class="alignleft">`)
	fmt.Fprintf(&b, `<h2>%s: %s (<code>%s</code>)</h2>`, html.EscapeString(curTh.Title), html.EscapeString(fileLabel), html.EscapeString(selectedFile))
	b.WriteString(`</div><div class="alignright">`)
	fmt.Fprintf(&b, `<form action="%s/theme-editor" method="get">`, html.EscapeString(p.prefix))
	b.WriteString(`<label for="theme-select" class="selected-menu">Select theme to edit: </label>`)
	b.WriteString(`<select name="theme" id="theme-select">`)
	for _, th := range installed {
		sel := ""
		if th.ID == curTh.ID {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(th.ID), sel, html.EscapeString(th.Title))
	}
	b.WriteString(`</select> <button type="submit" class="button">Select</button></form></div></div>`)

	b.WriteString(`<div class="rg-file-editor-grid">`)
	fmt.Fprintf(&b, `<form id="template" method="post" action="%s/theme-editor?theme=%s&file=%s">`,
		html.EscapeString(p.prefix), url.QueryEscape(curTh.ID), url.QueryEscape(selectedFile))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="theme" value="%s"><input type="hidden" name="file" value="%s">`,
		html.EscapeString(csrfToken), html.EscapeString(curTh.ID), html.EscapeString(selectedFile))
	b.WriteString(`<div><label for="newcontent" class="screen-reader-text">Selected file content</label>`)
	fmt.Fprintf(&b, `<textarea cols="70" rows="24" name="newcontent" id="newcontent" class="rg-code-editor-textarea" spellcheck="false">%s</textarea></div>`, html.EscapeString(content))
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Update File</button></p></form>`)

	b.WriteString(`<div id="templateside"><h2>Theme Files</h2><ul role="tree" aria-label="Theme Files" class="rg-editor-file-list">`)
	for _, pair := range ThemeEditorFileLabels() {
		cls := ""
		aria := ""
		if pair[0] == selectedFile {
			cls = ` class="current-file"`
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<li%s><a href="%s/theme-editor?theme=%s&file=%s"%s>%s<br><span class="nonessential">(<code>%s</code>)</span></a></li>`,
			cls, html.EscapeString(p.prefix), url.QueryEscape(curTh.ID), url.QueryEscape(pair[0]), aria, html.EscapeString(pair[1]), html.EscapeString(pair[0]))
	}
	b.WriteString(`</ul></div></div>`)

	b.WriteString(`<dialog id="rg-theme-editor-heads-up" class="rg-modal-dialog" closedby="any" aria-labelledby="rg-te-warn-title">`)
	b.WriteString(`<h1 id="rg-te-warn-title">Heads up!</h1>`)
	b.WriteString(`<p>You appear to be making direct edits to your theme in the RawGo dashboard. For visual token changes, consider using the <strong>Site Editor</strong> or <strong>Live Customizer</strong> so changes can be previewed before publishing.</p>`)
	b.WriteString(`<div class="rg-dialog-footer"><button type="button" class="button button-primary" command="close" commandfor="rg-theme-editor-heads-up" data-rg-close-dialog="rg-theme-editor-heads-up" autofocus>I understand</button></div>`)
	b.WriteString(`</dialog>`)
	return b.String()
}

// Route Dispatcher for V13 Appearance HTML Routes
func (p *Panel) serveV13AppearanceHTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if p.cfg.DisableCMS || len(segs) == 0 {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	makeLayout := func(activeNav, title string) uiLayoutContext {
		return p.buildV5LayoutContext(r, pr, activeNav, title, csrfToken, flash, flashErr)
	}

	switch segs[0] {
	case "themes":
		if err := p.checkCapability(ctx, pr, "theme.view", "themes", "edit_theme_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		// /admin/themes/install
		if len(segs) == 2 && segs[1] == "install" {
			if r.Method == http.MethodPost {
				intent := r.FormValue("_intent")
				if intent == "upload_theme" || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
					if err := r.ParseMultipartForm(8 << 20); err != nil {
						http.Redirect(w, r, p.prefix+"/themes/install?upload=1&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					f, hdr, err := r.FormFile("themezip")
					if err != nil {
						http.Redirect(w, r, p.prefix+"/themes/install?upload=1&err="+url.QueryEscape("Please choose a .zip or .json theme file."), http.StatusSeeOther)
						return true
					}
					raw, readErr := io.ReadAll(io.LimitReader(f, 8<<20+1))
					_ = f.Close()
					if readErr != nil {
						http.Redirect(w, r, p.prefix+"/themes/install?upload=1&err="+url.QueryEscape(readErr.Error()), http.StatusSeeOther)
						return true
					}
					th, upErr := p.InstallUploadedThemeBundle(ctx, pr, hdr.Filename, raw)
					if upErr != nil {
						http.Redirect(w, r, p.prefix+"/themes/install?upload=1&err="+url.QueryEscape(upErr.Error()), http.StatusSeeOther)
						return true
					}
					http.Redirect(w, r, p.prefix+"/themes?theme="+url.QueryEscape(th.ID)+"&flash="+url.QueryEscape("Theme installed successfully: "+th.Title), http.StatusSeeOther)
					return true
				}
				th, err := p.InstallCatalogTheme(ctx, pr, r.FormValue("theme_id"))
				if err != nil {
					http.Redirect(w, r, p.prefix+"/themes/install?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/themes?theme="+url.QueryEscape(th.ID)+"&flash="+url.QueryEscape("Installed theme "+th.Title), http.StatusSeeOther)
				return true
			}
			body := p.renderWPThemeInstallScreenHTML(tid, r.URL.Query().Get("tab"), r.URL.Query().Get("s"), r.URL.Query().Get("upload") == "1", csrfToken)
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("themes", "Add Themes"), body))
			return true
		}

		// /admin/themes
		if len(segs) == 1 {
			if r.Method == http.MethodPost {
				intent := r.FormValue("_intent")
				thID := r.FormValue("theme_id")
				switch intent {
				case "delete_theme":
					if err := p.DeleteInstalledTheme(ctx, pr, thID); err != nil {
						http.Redirect(w, r, p.prefix+"/themes?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					http.Redirect(w, r, p.prefix+"/themes?flash="+url.QueryEscape("Deleted theme."), http.StatusSeeOther)
					return true
				case "toggle_autoupdate":
					en := r.FormValue("enable") == "true"
					th, err := p.ToggleThemeAutoUpdate(ctx, pr, thID, en)
					if err != nil {
						http.Redirect(w, r, p.prefix+"/themes?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					http.Redirect(w, r, p.prefix+"/themes?theme="+url.QueryEscape(th.ID)+"&flash="+url.QueryEscape("Updated automatic updates for "+th.Title), http.StatusSeeOther)
					return true
				case "update_theme":
					th, err := p.UpdateTheme(ctx, pr, thID)
					if err != nil {
						http.Redirect(w, r, p.prefix+"/themes?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					http.Redirect(w, r, p.prefix+"/themes?flash="+url.QueryEscape("Updated "+th.Title+" to v"+th.Version), http.StatusSeeOther)
					return true
				default:
					th, err := p.ActivateThemeForTenant(ctx, pr, thID)
					if err != nil {
						http.Redirect(w, r, p.prefix+"/themes?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					http.Redirect(w, r, p.prefix+"/themes?flash="+url.QueryEscape("New theme activated: "+th.Title), http.StatusSeeOther)
					return true
				}
			}
			q := r.URL.Query().Get("s")
			if q == "" {
				q = r.URL.Query().Get("q")
			}
			body := p.renderWPThemesScreenHTML(tid, q, r.URL.Query().Get("theme"), csrfToken, pr)
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("themes", "Themes"), body))
			return true
		}

	case "customize":
		if err := p.checkCapability(ctx, pr, "customizer.view", "themes", "edit_theme_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		if len(segs) == 2 && segs[1] == "preview-frame" && r.Method == http.MethodGet {
			p.serveV16CustomizerPreviewFrame(w, r, pr)
			return true
		}
		thID := r.URL.Query().Get("theme")
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if r.FormValue("theme_id") != "" {
				thID = r.FormValue("theme_id")
			}
			intent := r.FormValue("_intent")
			if intent == "rollback_css_revision" {
				cssRevID := strings.TrimSpace(r.FormValue("css_revision_id"))
				if _, err := p.RollbackAdditionalCSSRevision(ctx, pr, thID, cssRevID); err != nil {
					http.Redirect(w, r, p.prefix+"/customize?theme="+url.QueryEscape(thID)+"&autofocus=css&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/customize?theme="+url.QueryEscape(thID)+"&autofocus=css&flash="+url.QueryEscape("Restored Additional CSS revision "+cssRevID), http.StatusSeeOther)
				return true
			}
			if intent == "rollback_revision" {
				revID := strings.TrimSpace(r.FormValue("rollback_revision_id"))
				if _, err := p.RollbackThemeRevision(ctx, pr, thID, revID); err != nil {
					http.Redirect(w, r, p.prefix+"/customize?theme="+url.QueryEscape(thID)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/customize?theme="+url.QueryEscape(thID)+"&flash="+url.QueryEscape("Rolled back theme to revision "+revID), http.StatusSeeOther)
				return true
			}
			if intent == "reset_customizations" {
				if err := p.ResetThemeCustomizations(ctx, pr, thID); err != nil {
					http.Redirect(w, r, p.prefix+"/customize?theme="+url.QueryEscape(thID)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/customize?theme="+url.QueryEscape(thID)+"&flash="+url.QueryEscape("Reset theme customizations to defaults."), http.StatusSeeOther)
				return true
			}
			locs := make(map[string]string)
			for _, dl := range DefaultMenuLocations() {
				locs[dl.Slug] = r.FormValue("menu_loc_" + dl.Slug)
			}
			in := CustomizerChangeset{
				ThemeID:                thID,
				SiteTitle:              r.FormValue("site_title"),
				Tagline:                r.FormValue("tagline"),
				DisplayHeaderText:      r.FormValue("display_header_text") == "true",
				SiteIconText:           r.FormValue("site_icon_text"),
				LogoMediaID:            r.FormValue("logo_media_id"),
				HeaderImageMediaID:     r.FormValue("header_image_media_id"),
				HeaderBannerHeight:     r.FormValue("header_banner_height"),
				HeaderOverlayText:      r.FormValue("header_overlay_text"),
				BackgroundImageMediaID: r.FormValue("background_image_media_id"),
				BackgroundSize:         r.FormValue("background_size"),
				BackgroundColor:        r.FormValue("background_color"),
				SurfaceColor:           r.FormValue("surface_color"),
				TextColor:              r.FormValue("text_color"),
				PrimaryColor:           r.FormValue("primary_color"),
				DarkBackgroundColor:    r.FormValue("dark_background_color"),
				DarkSurfaceColor:       r.FormValue("dark_surface_color"),
				DarkTextColor:          r.FormValue("dark_text_color"),
				DarkPrimaryColor:       r.FormValue("dark_primary_color"),
				ColorSchemeMode:        r.FormValue("color_scheme_mode"),
				FontFamilyBody:         r.FormValue("font_family_body"),
				FontFamilyHeading:      r.FormValue("font_family_heading"),
				BaseFontSize:           r.FormValue("base_font_size"),
				LineHeight:             r.FormValue("line_height"),
				ContentSize:            r.FormValue("content_size"),
				WideSize:               r.FormValue("wide_size"),
				RadiusMd:               r.FormValue("radius_md"),
				FooterCreditText:       r.FormValue("footer_credit_text"),
				ShowOnFront:            r.FormValue("show_on_front"),
				PageOnFront:            r.FormValue("page_on_front"),
				PageForPosts:           r.FormValue("page_for_posts"),
				MenuLocations:          locs,
				AdditionalCSS:          r.FormValue("additional_css"),
			}
			publish := intent != "save_draft"
			if intent == "activate_and_publish" && thID != "" {
				_, _ = p.ActivateThemeForTenant(ctx, pr, thID)
			}
			if _, err := p.SaveCustomizerChangeset(ctx, pr, in, publish); err != nil {
				http.Redirect(w, r, p.prefix+"/customize?theme="+url.QueryEscape(thID)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			msg := "Customizer changes published."
			if !publish {
				msg = "Customizer draft changeset saved."
			}
			http.Redirect(w, r, p.prefix+"/customize?theme="+url.QueryEscape(thID)+"&flash="+url.QueryEscape(msg), http.StatusSeeOther)
			return true
		}
		lctx := makeLayout("customize", "Customize")
		body := p.renderWPCustomizerScreenHTML(tid, thID, r.URL.Query().Get("autofocus"), csrfToken)
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
		return true

	case "widgets":
		if err := p.checkCapability(ctx, pr, "widgets.view", "widgets", "edit_theme_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			intent := r.FormValue("_intent")
			var err error
			msg := "Widgets updated."
			switch intent {
			case "add_widget":
				cnt, _ := strconv.Atoi(r.FormValue("count"))
				_, err = p.AddWidgetInstanceWithPosition(ctx, pr, r.FormValue("area_id"), r.FormValue("kind"), r.FormValue("title"), r.FormValue("content"), cnt, r.FormValue("menu_slug"), r.FormValue("position"))
				msg = "Widget added."
			case "update_widget":
				cnt, _ := strconv.Atoi(r.FormValue("count"))
				_, err = p.UpdateWidgetInstance(ctx, pr, r.FormValue("widget_id"), r.FormValue("area_id"), r.FormValue("title"), r.FormValue("content"), cnt, r.FormValue("menu_slug"))
				msg = "Widget saved."
			case "move_widget":
				delta, _ := strconv.Atoi(r.FormValue("delta"))
				err = p.MoveWidgetInstance(ctx, pr, r.FormValue("widget_id"), r.FormValue("area_id"), delta)
			case "delete_widget":
				err = p.DeleteWidgetInstance(ctx, pr, r.FormValue("widget_id"))
				msg = "Widget deleted."
			case "clear_inactive":
				var cleared int
				cleared, err = p.ClearInactiveWidgets(ctx, pr)
				msg = fmt.Sprintf("Cleared %d inactive widget(s).", cleared)
			}
			if err != nil {
				http.Redirect(w, r, p.prefix+"/widgets?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/widgets?flash="+url.QueryEscape(msg), http.StatusSeeOther)
			return true
		}
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("widgets", "Widgets"), p.renderWPWidgetsScreenHTML(tid, csrfToken)))
		return true

	case "menus":
		if err := p.checkCapability(ctx, pr, "menu.view", "menu", "edit_theme_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			intent := r.FormValue("_intent")
			switch intent {
			case "save_locations":
				assign := make(map[string]string)
				for _, dl := range DefaultMenuLocations() {
					assign[dl.Slug] = r.FormValue("loc_" + dl.Slug)
				}
				if err := p.SaveMenuLocations(ctx, pr, assign); err != nil {
					http.Redirect(w, r, p.prefix+"/menus?action=locations&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/menus?action=locations&flash="+url.QueryEscape("Menu locations updated."), http.StatusSeeOther)
				return true

			case "add_menu_items":
				menuSlug := r.FormValue("menu_slug")
				menuTitle := r.FormValue("menu_title")
				kind := r.FormValue("item_kind")
				var toAdd []MenuItem
				if r.FormValue("add_home") == "1" {
					toAdd = append(toAdd, MenuItem{ID: newRandomID("mi"), Label: "Home", URL: "/", Type: "custom"})
				}
				switch kind {
				case "custom":
					u := strings.TrimSpace(r.FormValue("custom_url"))
					lbl := strings.TrimSpace(r.FormValue("custom_label"))
					if lbl == "" {
						lbl = u
					}
					if u != "" && lbl != "" {
						toAdd = append(toAdd, MenuItem{ID: newRandomID("mi"), Label: lbl, URL: u, Type: "custom"})
					}
				case "page", "post":
					for _, oid := range r.Form["object_ids"] {
						if it, _, gErr := p.GetContent(tid, kind, oid); gErr == nil {
							prefixURL := "/posts/"
							if kind == "page" {
								prefixURL = "/pages/"
							}
							toAdd = append(toAdd, MenuItem{
								ID:            newRandomID("mi"),
								Label:         it.Title,
								OriginalTitle: it.Title,
								URL:           prefixURL + it.Slug,
								ContentID:     it.ID,
								Type:          kind,
								ObjectSlug:    kind,
							})
						}
					}
				case "category":
					cats := p.ListTerms(tid, "category")
					for _, oid := range r.Form["object_ids"] {
						for _, ct := range cats {
							if ct.ID == oid {
								toAdd = append(toAdd, MenuItem{
									ID:            newRandomID("mi"),
									Label:         ct.Name,
									OriginalTitle: ct.Name,
									URL:           "/category/" + ct.Slug,
									ContentID:     ct.ID,
									Type:          "category",
									ObjectSlug:    "category",
								})
							}
						}
					}
				}
				saved, err := p.AppendItemsToMenu(ctx, pr, menuSlug, menuTitle, toAdd)
				if err != nil {
					http.Redirect(w, r, p.prefix+"/menus?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/menus?menu="+url.QueryEscape(saved.Location)+"&flash="+url.QueryEscape(fmt.Sprintf("Added %d menu item(s).", len(toAdd))), http.StatusSeeOther)
				return true

			case "delete_menu":
				if err := p.DeleteNavigationMenu(ctx, pr, r.FormValue("menu_slug")); err != nil {
					http.Redirect(w, r, p.prefix+"/menus?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/menus?flash="+url.QueryEscape("The menu has been permanently deleted."), http.StatusSeeOther)
				return true

			default:
				// Supports both legacy `items_json` POSTs and structured `save_menu_full` item fields!
				loc := r.FormValue("location")
				title := r.FormValue("title")
				var items []MenuItem
				count, hasCount := strconv.Atoi(r.FormValue("item_count"))
				if intent == "save_menu_full" && hasCount == nil && count >= 0 {
					flat := make([]MenuItem, 0, count)
					for i := range count {
						lbl := strings.TrimSpace(r.FormValue(fmt.Sprintf("item_label_%d", i)))
						if lbl == "" {
							continue
						}
						d, _ := strconv.Atoi(r.FormValue(fmt.Sprintf("item_depth_%d", i)))
						tgt := ""
						if r.FormValue(fmt.Sprintf("item_target_%d", i)) == "_blank" {
							tgt = "_blank"
						}
						flat = append(flat, MenuItem{
							ID:          r.FormValue(fmt.Sprintf("item_id_%d", i)),
							Label:       lbl,
							URL:         r.FormValue(fmt.Sprintf("item_url_%d", i)),
							ContentID:   r.FormValue(fmt.Sprintf("item_cid_%d", i)),
							Type:        r.FormValue(fmt.Sprintf("item_type_%d", i)),
							Target:      tgt,
							TitleAttr:   r.FormValue(fmt.Sprintf("item_title_attr_%d", i)),
							CSSClasses:  r.FormValue(fmt.Sprintf("item_classes_%d", i)),
							XFN:         r.FormValue(fmt.Sprintf("item_xfn_%d", i)),
							Description: r.FormValue(fmt.Sprintf("item_desc_%d", i)),
							Depth:       d,
						})
					}
					items = NestFlatMenuItems(flat)
				} else if rawJSON := strings.TrimSpace(r.FormValue("items_json")); rawJSON != "" {
					if err := json.Unmarshal([]byte(rawJSON), &items); err != nil {
						http.Redirect(w, r, p.prefix+"/menus?err="+url.QueryEscape("Invalid menu JSON: "+err.Error()), http.StatusSeeOther)
						return true
					}
				}

				mnTarget := ObjectMetaTarget{Kind: "nav_menu_item", Subtype: loc, TenantID: tid}
				if metaVals := p.extractUniversalObjectMetaFromRequest(r, pr, mnTarget); len(metaVals) > 0 && len(items) > 0 {
					if items[0].Meta == nil {
						items[0].Meta = make(Record)
					}
					for k, v := range metaVals {
						items[0].Meta[k] = v
					}
				}

				if intent == "save_menu_full" {
					saved, err := p.SaveNavigationMenuFull(ctx, pr, NavigationMenu{
						Location:     loc,
						Slug:         Slugify(loc),
						Title:        title,
						AutoAddPages: r.FormValue("auto_add_pages") == "true",
						Locations:    r.Form["menu_locations"],
						Items:        items,
					})
					if err != nil {
						http.Redirect(w, r, p.prefix+"/menus?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					http.Redirect(w, r, p.prefix+"/menus?menu="+url.QueryEscape(saved.Location)+"&flash="+url.QueryEscape(saved.Title+" has been updated."), http.StatusSeeOther)
					return true
				}

				if _, err := p.SaveMenu(ctx, pr, loc, title, items); err != nil {
					http.Redirect(w, r, p.prefix+"/menus?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/menus?flash="+url.QueryEscape("Menu saved."), http.StatusSeeOther)
				return true
			}
		}

		menus := p.listMenus(tid)
		var firstItemMeta Record
		if len(menus) > 0 && len(menus[0].Items) > 0 {
			firstItemMeta = menus[0].Items[0].Meta
		}
		mnTarget := ObjectMetaTarget{Kind: "nav_menu_item", Subtype: "primary", TenantID: tid}
		mnMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "menus", mnTarget, firstItemMeta, nil, "", "")

		lctx := makeLayout("menus", "Menus")
		lctx.ScreenKey = "menus"
		lctx.ScreenColumns = []FieldOption{
			{Value: "link-target", Label: "Link Target"},
			{Value: "title-attribute", Label: "Title Attribute"},
			{Value: "css-classes", Label: "CSS Classes"},
			{Value: "xfn", Label: "Link Relationship (XFN)"},
			{Value: "description", Label: "Description"},
		}
		sv := p.GetScreenViewPref(pr, "menus")
		body := p.renderWPMenusScreenHTML(tid, r.URL.Query().Get("action"), r.URL.Query().Get("menu"), csrfToken, mnMetaHTML, sv.HiddenColumns)
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
		return true

	case "patterns":
		if err := p.checkCapability(ctx, pr, "patterns.view", "patterns", "edit_theme_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			switch r.FormValue("_intent") {
			case "create":
				blocks := []ContentBlock{}
				if h := strings.TrimSpace(r.FormValue("heading")); h != "" {
					blocks = append(blocks, ContentBlock{Type: "heading", Level: 2, Text: h})
				}
				if bd := strings.TrimSpace(r.FormValue("body")); bd != "" {
					blocks = append(blocks, ContentBlock{Type: "paragraph", Text: bd})
				}
				_, err := p.SaveCustomPattern(ctx, pr, CustomPatternRecord{
					Title:       r.FormValue("title"),
					Description: r.FormValue("description"),
					Categories:  []string{Slugify(r.FormValue("category"))},
					Synced:      r.FormValue("synced") == "true",
					Blocks:      blocks,
				})
				if err != nil {
					http.Redirect(w, r, p.prefix+"/patterns?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/patterns?flash="+url.QueryEscape("Pattern created."), http.StatusSeeOther)
				return true
			case "duplicate":
				srcSlug := Slugify(r.FormValue("slug"))
				for _, pat := range p.ListAllPatterns(tid, "") {
					if pat.Slug == srcSlug {
						_, err := p.SaveCustomPattern(ctx, pr, CustomPatternRecord{
							Slug:        srcSlug + "-copy-" + strconv.FormatInt(time.Now().Unix()%10000, 10),
							Title:       pat.Title + " (Copy)",
							Description: pat.Description,
							Categories:  append(slices.Clone(pat.Categories), "my-patterns"),
							Synced:      pat.Synced,
							Blocks:      pat.Blocks,
						})
						if err != nil {
							http.Redirect(w, r, p.prefix+"/patterns?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
							return true
						}
						break
					}
				}
				http.Redirect(w, r, p.prefix+"/patterns?category=my-patterns&flash="+url.QueryEscape("Pattern duplicated."), http.StatusSeeOther)
				return true
			case "delete":
				if err := p.DeleteCustomPattern(ctx, pr, r.FormValue("slug")); err != nil {
					http.Redirect(w, r, p.prefix+"/patterns?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/patterns?flash="+url.QueryEscape("Pattern deleted."), http.StatusSeeOther)
				return true
			}
		}
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("patterns", "Patterns"), p.renderWPPatternsScreenHTML(tid, r.URL.Query().Get("category"), csrfToken)))
		return true

	case "theme-editor":
		if err := p.checkCapability(ctx, pr, "theme.file.view", "themes", "edit_themes"); err != nil {
			if err2 := p.checkCapability(ctx, pr, "theme.file.view", "themes", "manage_options"); err2 != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err2)
				return true
			}
		}
		thID := r.URL.Query().Get("theme")
		selFile := r.URL.Query().Get("file")
		if selFile == "" {
			selFile = "style.css"
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if r.FormValue("theme") != "" {
				thID = r.FormValue("theme")
			}
			if r.FormValue("file") != "" {
				selFile = r.FormValue("file")
			}
			if err := p.SaveThemeFile(ctx, pr, thID, selFile, r.FormValue("newcontent")); err != nil {
				http.Redirect(w, r, fmt.Sprintf("%s/theme-editor?theme=%s&file=%s&err=%s",
					p.prefix, url.QueryEscape(thID), url.QueryEscape(selFile), url.QueryEscape(err.Error())), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/theme-editor?theme=%s&file=%s&flash=%s",
				p.prefix, url.QueryEscape(thID), url.QueryEscape(selFile), url.QueryEscape("File edited successfully.")), http.StatusSeeOther)
			return true
		}
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("theme-editor", "Edit Themes"), p.renderWPThemeEditorScreenHTML(tid, thID, selFile, csrfToken)))
		return true
	}
	return false
}
