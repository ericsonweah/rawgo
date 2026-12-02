package admin

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ============================================================================
// V14 Native WordPress UI & Route Handlers
// (/update-core, /privacy, /tools/export-personal-data, /tools/erase-personal-data, /profile)
// ============================================================================

func renderColorSchemeSwatchSVG(swatches [4]string) string {
	var b strings.Builder
	b.WriteString(`<svg class="rg-color-palette-svg" width="136" height="20" viewBox="0 0 136 20" aria-hidden="true" focusable="false">`)
	for i, hex := range swatches {
		fmt.Fprintf(&b, `<rect x="%d" y="0" width="34" height="20" fill="%s"/>`, i*34, html.EscapeString(hex))
	}
	b.WriteString(`</svg>`)
	return b.String()
}

func renderThemeUpdateThumbSVG(th ThemeSpec) string {
	bg, surface, accent := "#ffffff", "#f6f7f7", "#2271b1"
	switch th.PaletteTone {
	case "dark":
		bg, surface, accent = "#0f172a", "#1e293b", "#38bdf8"
	case "warm":
		bg, surface, accent = "#fdfbf7", "#f5f0e6", "#9a3412"
	}
	return fmt.Sprintf(
		`<svg class="rg-upd-theme-svg" width="88" height="66" viewBox="0 0 88 66" aria-hidden="true" focusable="false"><rect width="88" height="66" fill="%s"/><rect width="88" height="14" fill="%s"/><circle cx="9" cy="7" r="3" fill="%s"/><rect x="10" y="22" width="46" height="6" rx="2" fill="%s"/><rect x="10" y="33" width="68" height="4" rx="1.5" fill="#9ca3af"/><rect x="10" y="41" width="58" height="4" rx="1.5" fill="#cbd5e1"/><rect x="10" y="49" width="40" height="4" rx="1.5" fill="#cbd5e1"/></svg>`,
		html.EscapeString(bg), html.EscapeString(surface), html.EscapeString(accent), html.EscapeString(accent),
	)
}

// 1. Dashboard -> Updates (/admin/update-core — 1:1 Native WordPress update-core.php)
func (p *Panel) renderWPUpdateCoreScreenHTML(tid, csrfToken string) string {
	sum := p.GetUpdateCoreSummary(tid)

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">RawGo Updates</h1><hr class="wp-header-end">`)
	b.WriteString(`<div class="update-php rg-update-core-wrap">`)
	b.WriteString(`<p class="rg-update-core-intro">Updates may take a moment to complete. Stay on this page while applying updates.</p>`)

	// Current Version + Last checked + Check again bar
	b.WriteString(`<div class="rg-update-core-meta">`)
	fmt.Fprintf(&b, `<span class="rg-update-core-version-pill">Current version: <strong>%s</strong></span>`, html.EscapeString(sum.CoreVersion))
	fmt.Fprintf(&b, `<span class="rg-update-core-checked-at">Last checked on %s.</span>`, html.EscapeString(sum.LastCheckedAt.Format("January 2, 2006 at 3:04 pm UTC")))
	fmt.Fprintf(&b, `<form method="post" action="%s/update-core" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="check_again"><button type="submit" class="button">Check again</button></form>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`</div>`)

	// Core Status Card
	b.WriteString(`<div class="rg-update-core-card">`)
	b.WriteString(`<div class="rg-core-status-head">`)
	fmt.Fprintf(&b, `<span class="rg-core-badge-ok" aria-hidden="true">%s</span>`, wpMenuSVG("check"))
	fmt.Fprintf(&b, `<h2 class="response">You have the latest version of RawGo Core (v%s).</h2>`, html.EscapeString(sum.CoreVersion))
	b.WriteString(`</div>`)
	b.WriteString(`<p>Future security updates will be applied with zero external package dependencies. If you need to re-verify core integrity, you can do so here:</p>`)
	b.WriteString(`<div class="rg-core-status-actions">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/update-core" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="reinstall_core"><button type="submit" class="button">Re-install version %s</button></form>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(sum.CoreVersion))
	if sum.ReinstalledCount > 0 {
		fmt.Fprintf(&b, `<span class="description">Integrity verified %d time(s).</span>`, sum.ReinstalledCount)
	}
	b.WriteString(`</div></div>`)

	// Plugins Updates Section
	fmt.Fprintf(&b, `<div class="rg-update-core-section"><h2>Plugins <span class="count">(%d)</span></h2>`, len(sum.PluginUpdates))
	if len(sum.PluginUpdates) == 0 {
		b.WriteString(`<p class="rg-upd-uptodate">Your plugins are all up to date.</p>`)
	} else {
		b.WriteString(`<p class="rg-upd-lead">The following plugins have new versions available. Check the ones you want to update and then click &#8220;Update Plugins&#8221;.</p>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/update-core" id="upgrade-plugins" class="upgrade">`, html.EscapeString(p.prefix))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="update_plugins">`, html.EscapeString(csrfToken))
		b.WriteString(`<p class="rg-upd-submit-row"><button type="submit" class="button">Update Plugins</button></p>`)
		b.WriteString(`<table class="wp-list-table widefat updates-table" id="update-plugins-table">`)
		b.WriteString(`<caption class="screen-reader-text">Plugins with available updates</caption>`)
		b.WriteString(`<thead><tr>`)
		b.WriteString(`<td class="manage-column check-column"><input type="checkbox" id="plugins-select-all" data-rg-select-all="checked_plugins" aria-label="Select all plugins"></td>`)
		b.WriteString(`<th scope="col" class="manage-column column-primary"><label for="plugins-select-all">Select All</label></th>`)
		b.WriteString(`</tr></thead><tbody class="plugins">`)
		for _, pl := range sum.PluginUpdates {
			fmt.Fprintf(&b, `<tr><th scope="row" class="check-column"><input type="checkbox" name="checked_plugins" id="upd_plg_%s" value="%s" aria-label="Select %s"></th>`,
				html.EscapeString(pl.Slug), html.EscapeString(pl.Slug), html.EscapeString(pl.Name))
			b.WriteString(`<td class="plugin-title column-primary"><div class="rg-upd-item-row">`)
			fmt.Fprintf(&b, `<span class="rg-upd-icon" aria-hidden="true">%s</span><div class="rg-upd-item-copy"><strong>%s</strong><p>You have version <strong>%s</strong> installed. Update to <strong>%s</strong>. <a href="%s/plugins">View version %s details</a>.</p><p class="description">Compatibility with RawGo %s: 100%% (according to its author)</p></div>`,
				RenderIconSVG(pl.IconSlug, 28), html.EscapeString(pl.Name), html.EscapeString(pl.Version), html.EscapeString(pl.AvailableVersion),
				html.EscapeString(p.prefix), html.EscapeString(pl.AvailableVersion), html.EscapeString(sum.CoreVersion))
			b.WriteString(`</div></td></tr>`)
		}
		b.WriteString(`</tbody><tfoot><tr>`)
		b.WriteString(`<td class="manage-column check-column"><input type="checkbox" id="plugins-select-all-2" data-rg-select-all="checked_plugins" aria-label="Select all plugins"></td>`)
		b.WriteString(`<th scope="col" class="manage-column column-primary"><label for="plugins-select-all-2">Select All</label></th>`)
		b.WriteString(`</tr></tfoot></table>`)
		b.WriteString(`<p class="rg-upd-submit-row"><button type="submit" class="button">Update Plugins</button></p></form>`)
	}
	b.WriteString(`</div>`)

	// Themes Updates Section
	fmt.Fprintf(&b, `<div class="rg-update-core-section"><h2>Themes <span class="count">(%d)</span></h2>`, len(sum.ThemeUpdates))
	if len(sum.ThemeUpdates) == 0 {
		b.WriteString(`<p class="rg-upd-uptodate">Your themes are all up to date.</p>`)
	} else {
		b.WriteString(`<p class="rg-upd-lead">The following themes have new versions available. Check the ones you want to update and then click &#8220;Update Themes&#8221;.</p>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/update-core" id="upgrade-themes" class="upgrade">`, html.EscapeString(p.prefix))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="update_themes">`, html.EscapeString(csrfToken))
		b.WriteString(`<p class="rg-upd-submit-row"><button type="submit" class="button">Update Themes</button></p>`)
		b.WriteString(`<table class="wp-list-table widefat updates-table" id="update-themes-table">`)
		b.WriteString(`<caption class="screen-reader-text">Themes with available updates</caption>`)
		b.WriteString(`<thead><tr>`)
		b.WriteString(`<td class="manage-column check-column"><input type="checkbox" id="themes-select-all" data-rg-select-all="checked_themes" aria-label="Select all themes"></td>`)
		b.WriteString(`<th scope="col" class="manage-column column-primary"><label for="themes-select-all">Select All</label></th>`)
		b.WriteString(`</tr></thead><tbody class="plugins">`)
		for _, th := range sum.ThemeUpdates {
			fmt.Fprintf(&b, `<tr><th scope="row" class="check-column"><input type="checkbox" name="checked_themes" id="upd_th_%s" value="%s" aria-label="Select %s"></th>`,
				html.EscapeString(th.ID), html.EscapeString(th.ID), html.EscapeString(th.Title))
			b.WriteString(`<td class="plugin-title column-primary"><div class="rg-upd-item-row">`)
			fmt.Fprintf(&b, `<span class="rg-upd-theme-thumb" aria-hidden="true">%s</span><div class="rg-upd-item-copy"><strong>%s</strong><p>You have version <strong>%s</strong> installed. Update to <strong>%s</strong>.</p></div>`,
				renderThemeUpdateThumbSVG(th), html.EscapeString(th.Title), html.EscapeString(th.Version), html.EscapeString(th.AvailableVersion))
			b.WriteString(`</div></td></tr>`)
		}
		b.WriteString(`</tbody><tfoot><tr>`)
		b.WriteString(`<td class="manage-column check-column"><input type="checkbox" id="themes-select-all-2" data-rg-select-all="checked_themes" aria-label="Select all themes"></td>`)
		b.WriteString(`<th scope="col" class="manage-column column-primary"><label for="themes-select-all-2">Select All</label></th>`)
		b.WriteString(`</tr></tfoot></table>`)
		b.WriteString(`<p class="rg-upd-submit-row"><button type="submit" class="button">Update Themes</button></p></form>`)
	}
	b.WriteString(`</div>`)

	// Translations Section
	b.WriteString(`<div class="rg-update-core-section"><h2>Translations</h2>`)
	if sum.TranslationsUpdatedAt != nil {
		fmt.Fprintf(&b, `<p class="rg-upd-uptodate">Your %d locale translation pack(s) are all up to date (last synced %s).</p>`,
			sum.LocalesCount, html.EscapeString(sum.TranslationsUpdatedAt.Format("2006-01-02 15:04 UTC")))
	} else {
		fmt.Fprintf(&b, `<p class="rg-upd-lead">%d locale pack(s) registered.</p>`, sum.LocalesCount)
		fmt.Fprintf(&b, `<form method="post" action="%s/update-core" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="update_translations"><button type="submit" class="button">Update Translations</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	}
	b.WriteString(`</div>`)
	b.WriteString(p.renderV29UpdateCoreExtensionsHTML(tid, csrfToken))
	b.WriteString(`</div>`)

	return b.String()
}

// 2. Settings -> Privacy (/admin/privacy — options-privacy.php)
func (p *Panel) renderWPPrivacySettingsScreenHTML(tid, activeTab, csrfToken string) string {
	priv := p.GetPrivacySettings(tid)
	pages := p.ListContent(tid, "page", "", "")
	siteTitle, _ := p.resolveSiteIdentity(tid)
	siteURL := p.cfg.SiteURL
	if siteURL == "" {
		siteURL = "/"
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Privacy</h1><hr class="wp-header-end">`)

	b.WriteString(`<nav class="nav-tab-wrapper wp-clearfix" aria-label="Privacy tabs">`)
	setCls, guideCls := "nav-tab nav-tab-active", "nav-tab"
	setAria, guideAria := ` aria-current="page"`, ""
	if activeTab == "policyguide" {
		setCls, guideCls = "nav-tab", "nav-tab nav-tab-active"
		setAria, guideAria = "", ` aria-current="page"`
	}
	fmt.Fprintf(&b, `<a href="%s/privacy" class="%s"%s>Settings</a>`, html.EscapeString(p.prefix), setCls, setAria)
	fmt.Fprintf(&b, `<a href="%s/privacy?tab=policyguide" class="%s"%s>Policy Guide</a>`, html.EscapeString(p.prefix), guideCls, guideAria)
	b.WriteString(`</nav>`)

	if activeTab == "policyguide" {
		b.WriteString(`<div class="privacy-settings-body">`)
		b.WriteString(`<h2>Privacy Policy Guide</h2>`)
		b.WriteString(`<p>Use the suggested sections below to help compose or update your site&#8217;s Privacy Policy page.</p>`)
		for i, sec := range PrivacyPolicyGuideSections(siteTitle, siteURL) {
			snippetID := fmt.Sprintf("rg-pol-snippet-%d", i)
			b.WriteString(`<details class="postbox rg-cust-accordion" open>`)
			fmt.Fprintf(&b, `<summary class="postbox-header"><span class="accordion-section-title">%s</span></summary>`, html.EscapeString(sec[0]))
			b.WriteString(`<div class="inside">`)
			fmt.Fprintf(&b, `<p id="%s"><strong>Suggested text:</strong> %s</p>`, html.EscapeString(snippetID), html.EscapeString(sec[1]))
			// modern-web-guidance `copy-button`: command="--copy" commandfor="<id>" + sibling role="status" bubble outside <button>
			b.WriteString(`<span class="rg-copy-wrap">`)
			fmt.Fprintf(&b, `<button type="button" class="button rg-copy-btn" command="--copy" commandfor="%s" aria-label="Copy suggested text for %s">%s <span>Copy suggested policy text</span></button>`,
				html.EscapeString(snippetID), html.EscapeString(sec[0]), wpMenuSVG("copy"))
			b.WriteString(`<span class="rg-copy-tip" role="status"></span></span>`)
			b.WriteString(`</div></details>`)
		}
		b.WriteString(`</div>`)
		return b.String()
	}

	b.WriteString(`<div class="privacy-settings-body">`)
	b.WriteString(`<p>As a website owner, you may need to follow national or international privacy laws. For example, you may need to create and display a Privacy Policy. If you already have a Privacy Policy page, please select it below. If not, please create one.</p>`)
	b.WriteString(`<p>The new page will include help and suggestions for your Privacy Policy. Once set, it is automatically linked from your login screen and site footer.</p>`)

	if priv.PrivacyPage != nil {
		pg := priv.PrivacyPage
		fmt.Fprintf(&b, `<div class="notice notice-info inline"><p>Currently selected Privacy Policy page: <strong>%s</strong> (%s) &mdash; <a href="%s/cms/page/%s">Edit</a> | <a href="%s?page_id=%s" target="_blank" rel="noopener">Preview</a></p></div>`,
			html.EscapeString(pg.Title), html.EscapeString(string(pg.Status)), html.EscapeString(p.prefix), url.PathEscape(pg.ID), html.EscapeString(siteURL), url.QueryEscape(pg.ID))
	}

	b.WriteString(`<hr><table class="form-table tools-privacy-policy-page" role="presentation"><tbody>`)
	b.WriteString(`<tr><th scope="row">Create a new Privacy Policy page</th><td>`)
	fmt.Fprintf(&b, `<form class="wp-create-privacy-page" method="post" action="%s/privacy"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="create_page"><button type="submit" class="button">Create</button></form>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`</td></tr>`)

	b.WriteString(`<tr><th scope="row"><label for="page_for_privacy_policy">Change your Privacy Policy page</label></th><td>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/privacy"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="set_page">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<select name="page_for_privacy_policy" id="page_for_privacy_policy"><option value="">&mdash; Select &mdash;</option>`)
	for _, pg := range pages {
		sel := ""
		if priv.PrivacyPageID == pg.ID {
			sel = " selected"
		}
		lbl := pg.Title
		if pg.Status != StatusPublished {
			lbl += " — " + string(pg.Status)
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(pg.ID), sel, html.EscapeString(lbl))
	}
	b.WriteString(`</select> <button type="submit" class="button button-primary">Use This Page</button></form></td></tr>`)
	b.WriteString(`</tbody></table></div>`)
	return b.String()
}

// 3. Tools -> Export Personal Data & Erase Personal Data (GDPR / CCPA Screens)
func (p *Panel) renderWPPersonalDataScreenHTML(tid, kind, statusFilter, searchQ, csrfToken string) string {
	isErase := kind == "erase"
	heading := "Export Personal Data"
	formHeading := "Add Data Export Request"
	routePath := p.prefix + "/tools/export-personal-data"
	intro := "This tool helps site owners comply with local laws and regulations by exporting known data for a given user in a .zip archive."
	if isErase {
		heading = "Erase Personal Data"
		formHeading = "Add Data Erasure Request"
		routePath = p.prefix + "/tools/erase-personal-data"
		intro = "This tool helps site owners comply with local laws and regulations by deleting or anonymizing known personal data for a given user."
	}

	allReqs := p.ListPersonalDataRequests(tid, kind, "all", "")
	reqs := p.ListPersonalDataRequests(tid, kind, statusFilter, searchQ)
	if statusFilter == "" {
		statusFilter = "all"
	}

	counts := map[string]int{"all": len(allReqs)}
	for _, r := range allReqs {
		counts[r.Status]++
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1><hr class="wp-header-end">`, html.EscapeString(heading))
	fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(intro))

	// Add Request Form
	fmt.Fprintf(&b, `<form method="post" action="%s" class="wp-privacy-request-form">`, html.EscapeString(routePath))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="create_request">`, html.EscapeString(csrfToken))
	fmt.Fprintf(&b, `<h2>%s</h2>`, html.EscapeString(formHeading))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	b.WriteString(`<tr><th scope="row"><label for="username_or_email_for_privacy_request">Username or email address</label></th>`)
	b.WriteString(`<td><input type="text" required class="regular-text" id="username_or_email_for_privacy_request" name="username_or_email"></td></tr>`)
	b.WriteString(`<tr><th scope="row">Confirmation status</th><td><label><input type="checkbox" name="auto_confirm" value="true" checked> Mark request as confirmed immediately</label></td></tr>`)
	b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Add Request</button></p></form><hr>`)

	// Status Tabs (.subsubsub)
	b.WriteString(`<ul class="subsubsub">`)
	for i, st := range [][2]string{
		{"all", "All"},
		{"request-pending", "Pending"},
		{"request-confirmed", "Confirmed"},
		{"request-completed", "Completed"},
	} {
		if i > 0 {
			b.WriteString(` | `)
		}
		cls := ""
		aria := ""
		if statusFilter == st[0] {
			cls = ` class="current"`
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<li><a href="%s?status=%s"%s%s>%s <span class="count">(%d)</span></a></li>`,
			html.EscapeString(routePath), url.QueryEscape(st[0]), cls, aria, html.EscapeString(st[1]), counts[st[0]])
	}
	b.WriteString(`</ul>`)

	fmt.Fprintf(&b, `<search><form class="search-box" method="get" action="%s"><label class="screen-reader-text" for="pdr-search">Search Requests:</label><input type="search" id="pdr-search" name="s" value="%s" placeholder="Search email..."> <button type="submit" class="button">Search Requests</button></form></search>`,
		html.EscapeString(routePath), html.EscapeString(searchQ))

	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr>`)
	b.WriteString(`<th scope="col" class="manage-column column-primary">Requester</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Status</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Requested</th>`)
	b.WriteString(`<th scope="col" class="manage-column">Next steps</th>`)
	b.WriteString(`</tr></thead><tbody>`)
	if len(reqs) == 0 {
		b.WriteString(`<tr><td colspan="4">No personal data requests found.</td></tr>`)
	}
	for _, rq := range reqs {
		statusLbl := "Pending"
		switch rq.Status {
		case "request-confirmed":
			statusLbl = "Confirmed"
		case "request-completed":
			statusLbl = "Completed"
		}
		fmt.Fprintf(&b, `<tr><td class="column-primary"><strong>%s</strong><div class="row-actions">`, html.EscapeString(rq.Email))
		fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_request"><input type="hidden" name="request_id" value="%s"><button type="submit" class="button-link button-link-delete">Remove request</button></form>`,
			html.EscapeString(routePath), html.EscapeString(csrfToken), html.EscapeString(rq.ID))
		b.WriteString(`</div></td>`)
		fmt.Fprintf(&b, `<td data-colname="Status"><span class="rg-wp-pill">%s</span></td>`, html.EscapeString(statusLbl))
		fmt.Fprintf(&b, `<td data-colname="Requested">%s</td>`, html.EscapeString(rq.CreatedAt.Format("2006-01-02 15:04")))
		b.WriteString(`<td data-colname="Next steps">`)
		if rq.Status == "request-pending" {
			fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="confirm_request"><input type="hidden" name="request_id" value="%s"><button type="submit" class="button button-small">Confirm Request</button></form> `,
				html.EscapeString(routePath), html.EscapeString(csrfToken), html.EscapeString(rq.ID))
		}
		if isErase {
			if rq.Status == "request-completed" {
				fmt.Fprintf(&b, `<span class="description">Anonymized %d item(s) (%d retained)</span>`, rq.RemovedCount, rq.RetainedCount)
			} else {
				fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="erase_now"><input type="hidden" name="request_id" value="%s"><button type="submit" class="button button-small button-primary" data-rg-confirm="Anonymize personal data for %s?">Erase Personal Data</button></form>`,
					html.EscapeString(routePath), html.EscapeString(csrfToken), html.EscapeString(rq.ID), html.EscapeString(rq.Email))
			}
		} else {
			fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="download_zip"><input type="hidden" name="request_id" value="%s"><button type="submit" class="button button-small button-primary">Download Personal Data (.zip)</button></form>`,
				html.EscapeString(routePath), html.EscapeString(csrfToken), html.EscapeString(rq.ID))
		}
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

// 4. Users -> Profile (/admin/profile — Complete 1:1 Native WordPress profile.php)
func (p *Panel) renderWPProfileV14HTML(pr *Principal, acct UserAccount, prefs ScreenPreference, locales []LocaleSpec, appPasswords []ApplicationPasswordRecord, newlyMintedSecret, newlyMintedName string, verr *ValidationError, csrfToken, metaBoxesHTML string) string {
	activeScheme := normalizeWPColorScheme(prefs.AdminColorScheme)
	showToolbar := prefs.ShowToolbarOnSite == nil || *prefs.ShowToolbarOnSite

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Profile</h1><hr class="wp-header-end">`)

	if newlyMintedSecret != "" {
		b.WriteString(`<div class="notice notice-success new-application-password-notice" role="status">`)
		fmt.Fprintf(&b, `<p>Your new password for <strong>%s</strong> is: <code id="rg-new-app-pw" class="rg-app-pw-code">%s</code></p>`,
			html.EscapeString(newlyMintedName), html.EscapeString(newlyMintedSecret))
		b.WriteString(`<p>Be sure to save this in a safe location. You will not be able to retrieve it. `)
		b.WriteString(`<span class="rg-copy-wrap">`)
		fmt.Fprintf(&b, `<button type="button" class="button button-small rg-copy-btn" command="--copy" commandfor="rg-new-app-pw">%s <span>Copy password</span></button>`, wpMenuSVG("copy"))
		b.WriteString(`<span class="rg-copy-tip" role="status"></span></span></p></div>`)
	}

	// Main Profile + Personal Options Form
	fmt.Fprintf(&b, `<form id="your-profile" method="post" action="%s/profile" data-rg-acf-form-scope="true" novalidate>`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))

	// Section 1: Personal Options (including all 9 Native WordPress Admin Color Schemes)
	b.WriteString(`<h2>Personal Options</h2><table class="form-table" role="presentation"><tbody>`)
	chkVis := ""
	if prefs.DisableVisualEditor {
		chkVis = " checked"
	}
	fmt.Fprintf(&b, `<tr class="user-rich-editing-wrap"><th scope="row">Visual Editor</th><td><label for="rich_editing"><input name="disable_visual_editor" type="checkbox" id="rich_editing" value="true"%s> Disable the visual editor when writing</label></td></tr>`, chkVis)

	chkSyn := ""
	if prefs.DisableSyntaxHighlighting {
		chkSyn = " checked"
	}
	fmt.Fprintf(&b, `<tr class="user-syntax-highlighting-wrap"><th scope="row">Syntax Highlighting</th><td><label for="syntax_highlighting"><input name="disable_syntax_highlighting" type="checkbox" id="syntax_highlighting" value="true"%s> Disable syntax highlighting when editing code</label></td></tr>`, chkSyn)

	b.WriteString(`<tr class="user-admin-color-wrap"><th scope="row">Admin Color Scheme</th><td><fieldset id="color-picker" class="scheme-list"><legend class="screen-reader-text"><span>Admin Color Scheme</span></legend><div class="rg-color-schemes-grid">`)
	for _, sc := range DefaultWPAdminColorSchemes() {
		chk := ""
		optCls := "color-option"
		if sc.Slug == activeScheme {
			chk = " checked"
			optCls = "color-option selected"
		}
		id := "admin_color_" + sc.Slug
		fmt.Fprintf(&b, `<label class="%s" for="%s"><input name="admin_color" id="%s" type="radio" value="%s"%s data-rg-color-scheme="%s"> <span class="rg-scheme-label">%s</span> %s</label>`,
			optCls, html.EscapeString(id), html.EscapeString(id), html.EscapeString(sc.Slug), chk, html.EscapeString(sc.Slug), html.EscapeString(sc.Label), renderColorSchemeSwatchSVG(sc.Swatches))
	}
	b.WriteString(`</div></fieldset></td></tr>`)

	activeMode := normalizeAdminThemeMode(prefs.AdminThemeMode)
	b.WriteString(`<tr class="user-admin-mode-wrap"><th scope="row"><label for="pf-admin-mode">Appearance &amp; Contrast Mode</label></th><td><select id="pf-admin-mode" name="admin_theme_mode" data-rg-admin-mode-select="true">`)
	for _, mOpt := range [][2]string{
		{"light", "Light"},
		{"dark", "Dark Mode"},
		{"system", "Follow System Preference"},
		{"high-contrast", "High Contrast (WCAG AAA+)"},
	} {
		sel := ""
		if activeMode == mOpt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, mOpt[0], sel, html.EscapeString(mOpt[1]))
	}
	b.WriteString(`</select></td></tr>`)

	activeDensity := prefs.ListDensity
	if activeDensity != "compact" {
		activeDensity = "comfortable"
	}
	b.WriteString(`<tr class="user-density-wrap"><th scope="row"><label for="pf-density">Table &amp; List Density</label></th><td><select id="pf-density" name="list_density">`)
	for _, dOpt := range [][2]string{
		{"comfortable", "Comfortable"},
		{"compact", "Compact"},
	} {
		sel := ""
		if activeDensity == dOpt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, dOpt[0], sel, html.EscapeString(dOpt[1]))
	}
	b.WriteString(`</select></td></tr>`)

	chkShort := ""
	if prefs.CommentKeyboardShortcuts {
		chkShort = " checked"
	}
	fmt.Fprintf(&b, `<tr class="user-comment-shortcuts-wrap"><th scope="row">Keyboard Shortcuts</th><td><label for="comment_shortcuts"><input type="checkbox" name="comment_shortcuts" id="comment_shortcuts" value="true"%s> Enable keyboard shortcuts for comment moderation</label></td></tr>`, chkShort)

	chkBar := ""
	if showToolbar {
		chkBar = " checked"
	}
	fmt.Fprintf(&b, `<tr class="show-admin-bar user-admin-bar-front-wrap"><th scope="row">Toolbar</th><td><input type="hidden" name="has_toolbar_pref" value="1"><label for="admin_bar_front"><input name="admin_bar_front" type="checkbox" id="admin_bar_front" value="true"%s> Show Toolbar when viewing site</label></td></tr>`, chkBar)

	b.WriteString(`<tr><th scope="row"><label for="pf-loc">Language</label></th><td><select id="pf-loc" name="locale">`)
	for _, loc := range locales {
		sel := ""
		if acct.Locale == loc.Code {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(loc.Code), sel, html.EscapeString(loc.Label), html.EscapeString(loc.Code))
	}
	b.WriteString(`</select></td></tr></tbody></table>`)

	// Section 2: Name
	b.WriteString(`<h2>Name</h2><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr class="user-user-login-wrap"><th scope="row"><label for="pf-user">Username</label></th><td><input id="pf-user" class="regular-text" type="text" value="%s" disabled> <span class="description">Usernames cannot be changed.</span></td></tr>`, html.EscapeString(acct.Username))
	fmt.Fprintf(&b, `<tr class="user-first-name-wrap"><th scope="row"><label for="pf-first">First Name</label></th><td><input id="pf-first" class="regular-text" type="text" name="first_name" value="%s" autocomplete="given-name"></td></tr>`, html.EscapeString(acct.FirstName))
	fmt.Fprintf(&b, `<tr class="user-last-name-wrap"><th scope="row"><label for="pf-last">Last Name</label></th><td><input id="pf-last" class="regular-text" type="text" name="last_name" value="%s" autocomplete="family-name"></td></tr>`, html.EscapeString(acct.LastName))
	fmt.Fprintf(&b, `<tr class="user-nickname-wrap"><th scope="row"><label for="pf-nick">Nickname</label></th><td><input id="pf-nick" class="regular-text" type="text" name="nickname" value="%s"></td></tr>`, html.EscapeString(firstNonEmpty(acct.Nickname, acct.Username)))
	fmt.Fprintf(&b, `<tr class="user-display-name-wrap"><th scope="row"><label for="pf-disp">Display name publicly as</label></th><td><input id="pf-disp" class="regular-text" type="text" name="display_name" value="%s"></td></tr>`, html.EscapeString(acct.DisplayName))
	b.WriteString(`</tbody></table>`)

	// Section 3: Contact Info
	b.WriteString(`<h2>Contact Info</h2><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr class="user-email-wrap"><th scope="row"><label for="pf-email">Email <span class="description">(required)</span></label></th><td><input id="pf-email" class="regular-text" type="email" name="email" value="%s" required></td></tr>`, html.EscapeString(acct.Email))
	fmt.Fprintf(&b, `<tr class="user-url-wrap"><th scope="row"><label for="pf-web">Website</label></th><td><input id="pf-web" class="regular-text code" type="url" name="website" value="%s"></td></tr>`, html.EscapeString(acct.Website))
	b.WriteString(`</tbody></table>`)

	// Section 4: About Yourself
	b.WriteString(`<h2>About Yourself</h2><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr class="user-description-wrap"><th scope="row"><label for="pf-bio">Biographical Info</label></th><td><textarea id="pf-bio" name="bio" rows="4" cols="30">%s</textarea><p class="description">Share a little biographical information to fill out your profile.</p></td></tr>`, html.EscapeString(acct.Bio))
	b.WriteString(`</tbody></table>`)

	// Section 5: Account Management
	b.WriteString(`<h2>Account Management</h2><table class="form-table" role="presentation"><tbody>`)
	b.WriteString(`<tr><th scope="row"><label for="pf-curpw">Current Password</label></th><td><input id="pf-curpw" class="regular-text" type="password" name="current_password" autocomplete="current-password"></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="pf-newpw">New Password</label></th><td><input id="pf-newpw" class="regular-text" type="password" name="new_password" autocomplete="new-password"></td></tr>`)
	fmt.Fprintf(&b, `<tr class="user-sessions-wrap"><th scope="row">Sessions</th><td><button type="submit" form="rg-revoke-sessions-form" class="button">Log Out Everywhere Else</button><p class="description">Did you lose your phone or leave your account logged in at a public computer? You can log out everywhere else (current session epoch: %d).</p></td></tr>`, acct.SessionEpoch)
	b.WriteString(`</tbody></table>`)

	if metaBoxesHTML != "" {
		b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
		b.WriteString(metaBoxesHTML)
		b.WriteString(`</div>`)
	}
	if verr != nil && len(verr.Errors) > 0 {
		for k, errs := range verr.Errors {
			fmt.Fprintf(&b, `<p class="rg-field-error">%s: %s</p>`, html.EscapeString(k), html.EscapeString(strings.Join(errs, "; ")))
		}
	}
	b.WriteString(`<p class="submit"><button type="submit" id="submit" class="button button-primary">Update Profile</button></p></form>`)

	// Auxiliary Sessions Form
	fmt.Fprintf(&b, `<form id="rg-revoke-sessions-form" method="post" action="%s/profile" hidden><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="revoke_sessions"></form>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	if activeSessHTML := p.RenderProfileActiveSessionsSectionHTML(pr, csrfToken); activeSessHTML != "" {
		b.WriteString(activeSessHTML)
	}
	if passkeysHTML := p.RenderProfilePasskeysSectionHTML(nil, pr, csrfToken); passkeysHTML != "" {
		b.WriteString(passkeysHTML)
	}

	// Section 6: Application Passwords (WordPress 5.6+ REST API Basic Auth)
	b.WriteString(`<div class="application-passwords hide-if-no-js" id="application-passwords-section">`)
	b.WriteString(`<h2>Application Passwords</h2>`)
	b.WriteString(`<p>Application passwords allow authentication via non-interactive systems, such as REST API clients or CLI automation, using <code>Authorization: Basic</code> without exposing your actual account password. They can be easily revoked at any time.</p>`)

	fmt.Fprintf(&b, `<form method="post" action="%s/profile" class="create-application-password form-wrap">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="create_app_password">`, html.EscapeString(csrfToken))
	b.WriteString(`<div class="form-field"><label for="new_application_password_name">New Application Password Name</label>`)
	b.WriteString(`<input type="text" size="30" id="new_application_password_name" name="new_application_password_name" class="input regular-text" placeholder="e.g., RawGo CLI or Headless Sync" required>`)
	b.WriteString(`<p class="description">Required to create an Application Password, but not to update the user.</p></div>`)
	b.WriteString(`<div class="form-field"><label for="app_password_scopes">Optional Scopes (comma-separated)</label><input type="text" id="app_password_scopes" name="app_password_scopes" class="input regular-text code" placeholder="read, posts, media (blank = full access)" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`)
	b.WriteString(`<div class="form-field"><label for="app_password_cidrs">Optional Allowed IP/CIDRs</label><input type="text" id="app_password_cidrs" name="app_password_cidrs" class="input regular-text code" placeholder="127.0.0.1/32, 10.0.0.0/8" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`)
	b.WriteString(`<div class="form-field"><label for="app_password_expires_days">Optional Expiry (days)</label><input type="number" id="app_password_expires_days" name="app_password_expires_days" class="small-text" min="1" max="3650" placeholder="90"></div>`)
	b.WriteString(`<button type="submit" class="button button-secondary">Add New Application Password</button></form>`)

	if len(appPasswords) > 0 {
		b.WriteString(`<table class="wp-list-table widefat fixed striped application-passwords-user"><thead><tr>`)
		b.WriteString(`<th scope="col" class="manage-column column-primary">Name</th>`)
		b.WriteString(`<th scope="col" class="manage-column">Created</th>`)
		b.WriteString(`<th scope="col" class="manage-column">Last Used</th>`)
		b.WriteString(`<th scope="col" class="manage-column">Last IP</th>`)
		b.WriteString(`<th scope="col" class="manage-column">Revoke</th>`)
		b.WriteString(`</tr></thead><tbody>`)
		for _, ap := range appPasswords {
			lastUsed := "—"
			if ap.LastUsedAt != nil {
				lastUsed = ap.LastUsedAt.Format("2006-01-02 15:04")
			}
			lastIP := "—"
			if ap.LastIP != "" {
				lastIP = ap.LastIP
			}
			fmt.Fprintf(&b, `<tr><td class="column-primary"><strong>%s</strong></td>`, html.EscapeString(ap.Name))
			fmt.Fprintf(&b, `<td data-colname="Created">%s</td>`, html.EscapeString(ap.CreatedAt.Format("2006-01-02")))
			fmt.Fprintf(&b, `<td data-colname="Last Used">%s</td>`, html.EscapeString(lastUsed))
			fmt.Fprintf(&b, `<td data-colname="Last IP">%s</td>`, html.EscapeString(lastIP))
			b.WriteString(`<td data-colname="Revoke">`)
			fmt.Fprintf(&b, `<form method="post" action="%s/profile" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="revoke_app_password"><input type="hidden" name="uuid" value="%s"><button type="submit" class="button delete" aria-label="Revoke %s">Revoke</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(ap.UUID), html.EscapeString(ap.Name))
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`</tbody></table>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/profile" class="rg-revoke-all-app-pw"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="revoke_all_app_passwords"><button type="submit" class="button delete" data-rg-confirm="Revoke all application passwords for your account?">Revoke all application passwords</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	}
	b.WriteString(`</div>`)

	return b.String()
}

// Route Dispatcher for V14 HTML Routes (/update-core, /privacy, /tools/export-personal-data, /tools/erase-personal-data, /profile)
func (p *Panel) serveV14HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	makeLayout := func(activeNav, title string) uiLayoutContext {
		return p.buildV5LayoutContext(r, pr, activeNav, title, csrfToken, flash, flashErr)
	}

	// 1. /admin/update-core (Dashboard -> Updates)
	if len(segs) == 1 && segs[0] == "update-core" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "updates.view", "updates", "update_core"); err != nil {
			if err2 := p.checkCapability(ctx, pr, "updates.view", "updates", "manage_options"); err2 != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err2)
				return true
			}
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if handledV29, v29Msg, v29Err := p.handleV29UpdateCorePostIntent(r, pr); handledV29 {
				if v29Err != nil {
					http.Redirect(w, r, p.prefix+"/update-core?err="+url.QueryEscape(v29Err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/update-core?flash="+url.QueryEscape(v29Msg), http.StatusSeeOther)
				return true
			}
			var err error
			msg := "Updates checked."
			switch r.FormValue("_intent") {
			case "check_again":
				_, err = p.CheckUpdatesNow(ctx, pr)
				msg = "Checked for Core, Plugin, and Theme updates."
			case "reinstall_core":
				_, err = p.ReinstallCoreVerify(ctx, pr)
				msg = "RawGo Core v" + RawGoAdminCoreVersion + " integrity verified."
			case "update_plugins":
				n, uErr := p.BulkPluginAction(ctx, pr, "update-selected", r.Form["checked_plugins"])
				err = uErr
				msg = fmt.Sprintf("Updated %d plugin(s).", n)
			case "update_themes":
				updated := 0
				for _, thID := range r.Form["checked_themes"] {
					if _, tErr := p.UpdateTheme(ctx, pr, thID); tErr == nil {
						updated++
					} else if err == nil {
						err = tErr
					}
				}
				msg = fmt.Sprintf("Updated %d theme(s).", updated)
			case "update_translations":
				err = p.UpdateTranslations(ctx, pr)
				msg = "Translations updated."
			}
			if err != nil {
				http.Redirect(w, r, p.prefix+"/update-core?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/update-core?flash="+url.QueryEscape(msg), http.StatusSeeOther)
			return true
		}
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("update-core", "RawGo Updates"), p.renderWPUpdateCoreScreenHTML(tid, csrfToken)))
		return true
	}

	// 2. /admin/privacy (Settings -> Privacy)
	if len(segs) == 1 && segs[0] == "privacy" && !p.cfg.DisableCMS {
		if err := p.checkCapability(ctx, pr, "privacy.view", "privacy", "manage_privacy_options"); err != nil {
			if err2 := p.checkCapability(ctx, pr, "privacy.view", "privacy", "manage_options"); err2 != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err2)
				return true
			}
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			switch r.FormValue("_intent") {
			case "create_page":
				pg, err := p.CreateDefaultPrivacyPolicyPage(ctx, pr)
				if err != nil {
					http.Redirect(w, r, p.prefix+"/privacy?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/privacy?flash="+url.QueryEscape("Privacy Policy page created ("+pg.Title+")."), http.StatusSeeOther)
				return true
			case "set_page":
				pg, err := p.SetPrivacyPolicyPage(ctx, pr, r.FormValue("page_for_privacy_policy"))
				if err != nil {
					http.Redirect(w, r, p.prefix+"/privacy?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/privacy?flash="+url.QueryEscape("Privacy Policy page updated to "+pg.Title+"."), http.StatusSeeOther)
				return true
			}
		}
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("settings:privacy", "Privacy Settings"), p.renderWPPrivacySettingsScreenHTML(tid, r.URL.Query().Get("tab"), csrfToken)))
		return true
	}

	// 3. /admin/tools/export-personal-data & /admin/tools/erase-personal-data
	if len(segs) == 2 && segs[0] == "tools" && (segs[1] == "export-personal-data" || segs[1] == "erase-personal-data") && !p.cfg.DisableCMS {
		isErase := segs[1] == "erase-personal-data"
		kind := "export"
		navKey := "tools:export-personal-data"
		pageTitle := "Export Personal Data"
		baseURL := p.prefix + "/tools/export-personal-data"
		if isErase {
			kind = "erase"
			navKey = "tools:erase-personal-data"
			pageTitle = "Erase Personal Data"
			baseURL = p.prefix + "/tools/erase-personal-data"
		}
		if err := p.checkCapability(ctx, pr, "privacy.tools", "privacy", "manage_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}

		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			intent := r.FormValue("_intent")
			reqID := r.FormValue("request_id")
			switch intent {
			case "download_zip":
				zipRaw, fname, err := p.BuildPersonalDataExportZip(ctx, pr, reqID)
				if err != nil {
					http.Redirect(w, r, baseURL+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				applyAdminSecurityHeaders(w, p.prefix, true)
				w.Header().Set("Content-Type", "application/zip")
				w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, fname))
				w.Header().Set("Content-Length", strconv.Itoa(len(zipRaw)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(zipRaw)
				return true
			case "create_request":
				_, err := p.CreatePersonalDataRequest(ctx, pr, kind, r.FormValue("username_or_email"), r.FormValue("auto_confirm") == "true")
				if err != nil {
					http.Redirect(w, r, baseURL+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, baseURL+"?flash="+url.QueryEscape("Personal data request added."), http.StatusSeeOther)
				return true
			case "confirm_request":
				if _, err := p.ConfirmPersonalDataRequest(ctx, pr, reqID); err != nil {
					http.Redirect(w, r, baseURL+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, baseURL+"?flash="+url.QueryEscape("Request confirmed."), http.StatusSeeOther)
				return true
			case "erase_now":
				erased, err := p.ExecutePersonalDataErasure(ctx, pr, reqID)
				if err != nil {
					http.Redirect(w, r, baseURL+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, baseURL+"?flash="+url.QueryEscape(fmt.Sprintf("Anonymized %d personal data item(s) for %s.", erased.RemovedCount, erased.Email)), http.StatusSeeOther)
				return true
			case "delete_request":
				_ = p.DeletePersonalDataRequest(ctx, pr, reqID)
				http.Redirect(w, r, baseURL+"?flash="+url.QueryEscape("Request removed."), http.StatusSeeOther)
				return true
			}
		}

		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout(navKey, pageTitle), p.renderWPPersonalDataScreenHTML(tid, kind, r.URL.Query().Get("status"), r.URL.Query().Get("s"), csrfToken)))
		return true
	}

	// 4. /admin/profile (Complete 1:1 Native WordPress Profile + Color Schemes + Application Passwords)
	if len(segs) == 1 && segs[0] == "profile" {
		if err := p.checkCapability(ctx, pr, "profile.view", "profile", "read"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		if r.Method == http.MethodGet {
			acct := p.EnsurePrincipalUserAccount(pr)
			prefs := p.GetScreenPreferences(pr)
			profTarget := ObjectMetaTarget{Kind: "profile", ObjectID: acct.ID, TenantID: tid}
			profMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "profile", profTarget, p.GetObjectMeta(tid, profTarget), nil, "", "")
			lctx := makeLayout("profile", "Your Profile")
			lctx.ScreenKey = "profile"
			body := p.renderWPProfileV14HTML(pr, acct, prefs, p.Locales(), p.ListApplicationPasswords(pr), "", "", nil, csrfToken, profMetaHTML)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
			return true
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			intent := r.FormValue("_intent")
			switch intent {
			case "create_app_password":
				secret, rec, err := p.MintScopedApplicationPasswordForUser(ctx, pr, "me", parseAppPasswordFormPolicyFields(r))
				if err != nil {
					http.Redirect(w, r, p.prefix+"/profile?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				acct := p.EnsurePrincipalUserAccount(pr)
				prefs := p.GetScreenPreferences(pr)
				profTarget := ObjectMetaTarget{Kind: "profile", ObjectID: acct.ID, TenantID: tid}
				profMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "profile", profTarget, p.GetObjectMeta(tid, profTarget), nil, "", "")
				lctx := makeLayout("profile", "Your Profile")
				lctx.ScreenKey = "profile"
				body := p.renderWPProfileV14HTML(pr, acct, prefs, p.Locales(), p.ListApplicationPasswords(pr), secret, rec.Name, nil, csrfToken, profMetaHTML)
				writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
				return true
			case "revoke_app_password":
				if err := p.RevokeApplicationPassword(ctx, pr, r.FormValue("uuid")); err != nil {
					http.Redirect(w, r, p.prefix+"/profile?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/profile?flash="+url.QueryEscape("Application password revoked."), http.StatusSeeOther)
				return true
			case "revoke_all_app_passwords":
				n, err := p.RevokeAllApplicationPasswords(ctx, pr)
				if err != nil {
					http.Redirect(w, r, p.prefix+"/profile?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/profile?flash="+url.QueryEscape(fmt.Sprintf("Revoked %d application password(s).", n)), http.StatusSeeOther)
				return true
			case "revoke_sessions":
				epoch, err := p.RevokeOtherSessions(ctx, pr)
				if err != nil {
					http.Redirect(w, r, p.prefix+"/profile?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/profile?flash="+url.QueryEscape(fmt.Sprintf("You are now logged out everywhere else (epoch %d).", epoch)), http.StatusSeeOther)
				return true
			case "revoke_session_token":
				if err := p.RevokeUserSessionToken(ctx, pr, "me", r.FormValue("token_id")); err != nil {
					http.Redirect(w, r, p.prefix+"/profile?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/profile?flash="+url.QueryEscape("Revoked selected session."), http.StatusSeeOther)
				return true
			case "rename_passkey":
				if _, err := p.RenameUserPasskey(ctx, pr, "me", r.FormValue("cred_id"), r.FormValue("passkey_name")); err != nil {
					http.Redirect(w, r, p.prefix+"/profile?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/profile?flash="+url.QueryEscape("Renamed passkey."), http.StatusSeeOther)
				return true
			case "delete_passkey":
				if err := p.DeleteUserPasskey(ctx, pr, "me", r.FormValue("cred_id")); err != nil {
					http.Redirect(w, r, p.prefix+"/profile?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/profile?flash="+url.QueryEscape("Deleted passkey."), http.StatusSeeOther)
				return true
			}

			// Standard Profile + Personal Options update
			profID := ""
			if pr != nil {
				profID = pr.ID
			}
			profTarget := ObjectMetaTarget{Kind: "profile", ObjectID: profID, TenantID: tid}
			in := ProfileInput{
				FirstName:       r.FormValue("first_name"),
				LastName:        r.FormValue("last_name"),
				Nickname:        r.FormValue("nickname"),
				DisplayName:     r.FormValue("display_name"),
				Email:           r.FormValue("email"),
				Website:         r.FormValue("website"),
				Bio:             r.FormValue("bio"),
				Locale:          r.FormValue("locale"),
				CurrentPassword: r.FormValue("current_password"),
				NewPassword:     r.FormValue("new_password"),
				Meta:            p.extractUniversalObjectMetaFromRequest(r, pr, profTarget),
			}
			if _, err := p.UpdateOwnProfile(ctx, pr, in); err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					cur := p.EnsurePrincipalUserAccount(pr)
					cur.DisplayName = in.DisplayName
					cur.Email = in.Email
					prefs := p.GetScreenPreferences(pr)
					profMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "profile", profTarget, in.Meta, verr, "", "")
					lctx := makeLayout("profile", "Your Profile")
					lctx.FlashError = "Please correct the highlighted errors."
					body := p.renderWPProfileV14HTML(pr, cur, prefs, p.Locales(), p.ListApplicationPasswords(pr), "", "", verr, csrfToken, profMetaHTML)
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, body))
					return true
				}
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}

			// Persist Personal Options when submitted from the profile form
			showToolbar := true
			if r.FormValue("has_toolbar_pref") == "1" {
				showToolbar = r.FormValue("admin_bar_front") == "true"
			} else if curP := p.GetScreenPreferences(pr); curP.ShowToolbarOnSite != nil {
				showToolbar = *curP.ShowToolbarOnSite
			}
			scheme := r.FormValue("admin_color")
			if scheme == "" {
				scheme = p.GetScreenPreferences(pr).AdminColorScheme
			}
			_, _ = p.SavePersonalOptions(ctx, pr,
				scheme,
				r.FormValue("disable_visual_editor") == "true",
				r.FormValue("disable_syntax_highlighting") == "true",
				r.FormValue("comment_shortcuts") == "true",
				showToolbar,
			)
			if modeVal := strings.TrimSpace(r.FormValue("admin_theme_mode")); modeVal != "" || r.FormValue("list_density") != "" {
				_ = p.SaveUserDisplayModeAndDensity(ctx, pr, modeVal, r.FormValue("list_density"))
			}
			http.Redirect(w, r, p.prefix+"/profile?flash="+url.QueryEscape("Profile updated."), http.StatusSeeOther)
			return true
		}
	}

	return false
}
