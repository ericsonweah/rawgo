package admin

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// ============================================================================
// V13 Native WordPress Plugins UI & Unified V13 Route/API Dispatchers
// (/plugins, /plugins/install, /plugin-editor, /plugins/settings/{slug})
// ============================================================================

func renderPluginDetailsModalHTML(idPrefix string, vw PluginView) string {
	modalID := idPrefix + vw.Slug
	titleID := modalID + "-title"
	var b strings.Builder
	fmt.Fprintf(&b, `<dialog id="%s" class="rg-wp-plugin-modal" closedby="any" aria-labelledby="%s">`,
		html.EscapeString(modalID), html.EscapeString(titleID))
	b.WriteString(`<div class="rg-plugin-modal-banner"><div class="rg-plugin-modal-banner-inner">`)
	fmt.Fprintf(&b, `<span class="rg-plugin-modal-icon">%s</span>`, RenderIconSVG(vw.IconSlug, 48))
	fmt.Fprintf(&b, `<div><h1 id="%s">%s</h1><p class="rg-plugin-modal-byline">By %s &middot; Version %s</p></div>`,
		html.EscapeString(titleID), html.EscapeString(vw.Name), html.EscapeString(vw.Author), html.EscapeString(vw.Version))
	fmt.Fprintf(&b, `<button type="button" class="rg-plugin-modal-close" command="close" commandfor="%s" data-rg-close-dialog="%s" aria-label="Close plugin details">&times;</button>`,
		html.EscapeString(modalID), html.EscapeString(modalID))
	b.WriteString(`</div></div>`)

	// In-dialog Accessible Tablist (modern-web-guidance `tabs`: selection follows focus/click, hidden="until-found", child wrapper)
	tabDescID := modalID + "-tab-desc"
	tabInstID := modalID + "-tab-inst"
	tabChanID := modalID + "-tab-chan"
	b.WriteString(`<div class="rg-plugin-modal-body" data-rg-tabs="true">`)
	fmt.Fprintf(&b, `<div class="rg-plugin-modal-tabs" role="tablist" aria-label="%s sections">`, html.EscapeString(vw.Name))
	fmt.Fprintf(&b, `<button type="button" role="tab" id="%s" data-rg-tab-target="%s-p1" aria-selected="true">Description</button>`, html.EscapeString(tabDescID), html.EscapeString(modalID))
	fmt.Fprintf(&b, `<button type="button" role="tab" id="%s" data-rg-tab-target="%s-p2" aria-selected="false">Installation</button>`, html.EscapeString(tabInstID), html.EscapeString(modalID))
	fmt.Fprintf(&b, `<button type="button" role="tab" id="%s" data-rg-tab-target="%s-p3" aria-selected="false">Changelog</button>`, html.EscapeString(tabChanID), html.EscapeString(modalID))
	b.WriteString(`</div>`)

	b.WriteString(`<div class="rg-plugin-modal-cols"><div class="rg-plugin-modal-main">`)
	fmt.Fprintf(&b, `<div role="tabpanel" id="%s-p1" aria-labelledby="%s" tabindex="0"><div class="rg-tab-inner"><p>%s</p>`,
		html.EscapeString(modalID), html.EscapeString(tabDescID), html.EscapeString(vw.Description))
	if vw.FAQ != "" {
		fmt.Fprintf(&b, `<h3>FAQ</h3><p>%s</p>`, html.EscapeString(vw.FAQ))
	}
	b.WriteString(`</div></div>`)

	inst := vw.Installation
	if inst == "" {
		inst = "Install and activate from Plugins -> Installed Plugins."
	}
	fmt.Fprintf(&b, `<div role="tabpanel" id="%s-p2" aria-labelledby="%s" hidden="until-found"><div class="rg-tab-inner"><p>%s</p></div></div>`,
		html.EscapeString(modalID), html.EscapeString(tabInstID), html.EscapeString(inst))

	chg := vw.Changelog
	if chg == "" {
		chg = vw.Version + " — Stable zero-dependency release."
	}
	fmt.Fprintf(&b, `<div role="tabpanel" id="%s-p3" aria-labelledby="%s" hidden="until-found"><div class="rg-tab-inner"><p>%s</p></div></div>`,
		html.EscapeString(modalID), html.EscapeString(tabChanID), html.EscapeString(chg))
	b.WriteString(`</div>`)

	b.WriteString(`<aside class="rg-plugin-modal-meta" aria-label="Plugin metadata"><ul>`)
	fmt.Fprintf(&b, `<li><strong>Version:</strong> %s</li>`, html.EscapeString(vw.Version))
	fmt.Fprintf(&b, `<li><strong>Author:</strong> %s</li>`, html.EscapeString(vw.Author))
	if vw.LastUpdated != "" {
		fmt.Fprintf(&b, `<li><strong>Last Updated:</strong> %s</li>`, html.EscapeString(vw.LastUpdated))
	}
	if vw.RequiresGo != "" {
		fmt.Fprintf(&b, `<li><strong>Requires Go:</strong> %s or higher</li>`, html.EscapeString(vw.RequiresGo))
	}
	if vw.ActiveInstalls != "" {
		fmt.Fprintf(&b, `<li><strong>Active Installations:</strong> %s</li>`, html.EscapeString(vw.ActiveInstalls))
	}
	if len(vw.RequiresPlugins) > 0 {
		fmt.Fprintf(&b, `<li><strong>Requires Plugins:</strong> %s</li>`, html.EscapeString(strings.Join(vw.RequiresPlugins, ", ")))
	}
	b.WriteString(`</ul></aside></div></div></dialog>`)
	return b.String()
}

// 1. Plugins -> Installed Plugins (plugins.php)
func (p *Panel) renderWPPluginsListScreenHTML(tid, statusFilter, searchQ, csrfToken string) string {
	if statusFilter == "" {
		statusFilter = "all"
	}
	plugins, counts := p.ListPlugins(tid, statusFilter, searchQ)
	isSpecialTab := statusFilter == "mustuse" || statusFilter == "dropins"

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Plugins</h1> `)
	fmt.Fprintf(&b, `<a href="%s/plugins/install" class="page-title-action">Add New Plugin</a>`, html.EscapeString(p.prefix))
	if searchQ != "" {
		fmt.Fprintf(&b, `<span class="subtitle">Search results for: <strong>%s</strong></span>`, html.EscapeString(searchQ))
	}
	b.WriteString(`<hr class="wp-header-end">`)

	// Status Filter Views (.subsubsub) matching WordPress plugins.php
	type statusLink struct {
		key   string
		label string
		count int
		show  bool
	}
	links := []statusLink{
		{"all", "All", counts.All, true},
		{"active", "Active", counts.Active, counts.Active > 0 || statusFilter == "active"},
		{"inactive", "Inactive", counts.Inactive, counts.Inactive > 0 || statusFilter == "inactive"},
		{"recently_activated", "Recently Active", counts.RecentlyActive, counts.RecentlyActive > 0 || statusFilter == "recently_activated"},
		{"mustuse", "Must-Use", counts.MustUse, counts.MustUse > 0 || statusFilter == "mustuse"},
		{"dropins", "Drop-ins", counts.DropIns, counts.DropIns > 0 || statusFilter == "dropins"},
		{"upgrade", "Update Available", counts.UpdatesAvailable, counts.UpdatesAvailable > 0 || statusFilter == "upgrade"},
		{"auto-update-enabled", "Auto-updates Enabled", counts.AutoUpdatesEnabled, counts.AutoUpdatesEnabled > 0 || statusFilter == "auto-update-enabled"},
		{"auto-update-disabled", "Auto-updates Disabled", counts.AutoUpdatesDisabled, counts.AutoUpdatesDisabled > 0 || statusFilter == "auto-update-disabled"},
	}
	b.WriteString(`<ul class="subsubsub">`)
	visibleIdx := 0
	for _, sl := range links {
		if !sl.show {
			continue
		}
		if visibleIdx > 0 {
			b.WriteString(` | `)
		}
		visibleIdx++
		cls := ""
		aria := ""
		if statusFilter == sl.key {
			cls = ` class="current"`
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<li class="%s"><a href="%s/plugins?plugin_status=%s"%s%s>%s <span class="count">(%d)</span></a></li>`,
			html.EscapeString(sl.key), html.EscapeString(p.prefix), url.QueryEscape(sl.key), cls, aria, html.EscapeString(sl.label), sl.count)
	}
	b.WriteString(`</ul>`)

	// Search Installed Plugins Form
	fmt.Fprintf(&b, `<search><form class="search-box" method="get" action="%s/plugins">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="plugin_status" value="%s">`, html.EscapeString(statusFilter))
	b.WriteString(`<label class="screen-reader-text" for="plugin-search-input">Search Installed Plugins:</label>`)
	fmt.Fprintf(&b, `<input type="search" id="plugin-search-input" class="wp-filter-search" name="s" value="%s" placeholder="Search installed plugins..." data-rg-plugin-search="true"> `, html.EscapeString(searchQ))
	b.WriteString(`<input type="submit" id="search-submit" class="button" value="Search Installed Plugins">`)
	b.WriteString(`</form></search>`)

	// Bulk Actions Form + .wp-list-table.widefat.plugins
	fmt.Fprintf(&b, `<form method="post" action="%s/plugins?plugin_status=%s" id="bulk-action-form">`,
		html.EscapeString(p.prefix), url.QueryEscape(statusFilter))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="bulk">`, html.EscapeString(csrfToken))

	b.WriteString(`<div class="tablenav top">`)
	if !isSpecialTab {
		b.WriteString(`<div class="alignleft actions bulkactions">`)
		b.WriteString(`<label for="bulk-action-selector-top" class="screen-reader-text">Select bulk action</label>`)
		b.WriteString(`<select name="action" id="bulk-action-selector-top">`)
		b.WriteString(`<option value="-1">Bulk actions</option>`)
		b.WriteString(`<option value="activate-selected">Activate</option>`)
		b.WriteString(`<option value="deactivate-selected">Deactivate</option>`)
		b.WriteString(`<option value="update-selected">Update</option>`)
		b.WriteString(`<option value="enable-auto-update-selected">Enable Auto-updates</option>`)
		b.WriteString(`<option value="disable-auto-update-selected">Disable Auto-updates</option>`)
		b.WriteString(`<option value="delete-selected">Delete</option>`)
		b.WriteString(`</select> <button type="submit" id="doaction" class="button action">Apply</button></div>`)
	}
	if statusFilter == "recently_activated" && counts.RecentlyActive > 0 {
		b.WriteString(`<div class="alignleft actions"><button type="submit" name="clear-recent-list" value="1" class="button">Clear List</button></div>`)
	}
	fmt.Fprintf(&b, `<div class="tablenav-pages one-page"><span class="displaying-num">%d item(s)</span></div>`, len(plugins))
	b.WriteString(`<br class="clear"></div>`)

	b.WriteString(`<table class="wp-list-table widefat plugins"><thead><tr>`)
	if !isSpecialTab {
		b.WriteString(`<td id="cb" class="manage-column column-cb check-column"><input id="cb-select-all-1" type="checkbox" data-rg-select-all="checked_plugins" aria-label="Select all plugins"></td>`)
	}
	b.WriteString(`<th scope="col" id="name" class="manage-column column-name column-primary">Plugin</th>`)
	b.WriteString(`<th scope="col" id="description" class="manage-column column-description">Description</th>`)
	if !isSpecialTab {
		b.WriteString(`<th scope="col" id="auto-updates" class="manage-column column-auto-updates">Automatic Updates</th>`)
	}
	b.WriteString(`</tr></thead><tbody id="the-list">`)

	if len(plugins) == 0 {
		colspan := 4
		if isSpecialTab {
			colspan = 2
		}
		fmt.Fprintf(&b, `<tr class="no-items"><td class="colspanchange" colspan="%d">No plugins found.</td></tr>`, colspan)
	}

	var auxForms strings.Builder
	var modals strings.Builder

	for _, vw := range plugins {
		rowCls := "inactive"
		if vw.Active {
			rowCls = "active"
		}
		if vw.HasUpdate {
			rowCls += " update"
		}
		searchHay := strings.ToLower(vw.Name + " " + vw.Description + " " + vw.Author)
		fmt.Fprintf(&b, `<tr class="%s" data-slug="%s" data-rg-plugin-row="%s">`, rowCls, html.EscapeString(vw.Slug), html.EscapeString(searchHay))

		if !isSpecialTab {
			fmt.Fprintf(&b, `<th scope="row" class="check-column"><label class="screen-reader-text" for="checkbox_%s">Select %s</label><input type="checkbox" name="checked_plugins" value="%s" id="checkbox_%s"></th>`,
				html.EscapeString(vw.Slug), html.EscapeString(vw.Name), html.EscapeString(vw.Slug), html.EscapeString(vw.Slug))
		}

		// Column 1: Plugin Title + Row Actions
		b.WriteString(`<td class="plugin-title column-primary"><strong>` + html.EscapeString(vw.Name) + `</strong>`)
		b.WriteString(`<div class="row-actions visible">`)
		var actions []string
		if vw.SettingsURL != "" {
			actions = append(actions, fmt.Sprintf(`<span class="0"><a href="%s">Settings</a></span>`, html.EscapeString(vw.SettingsURL)))
		}
		if vw.MustUse {
			actions = append(actions, `<span class="rg-muted-note">Must-Use System Plugin</span>`)
		} else if vw.DropIn {
			actions = append(actions, `<span class="rg-muted-note">Active Drop-In</span>`)
		} else if vw.Active {
			if vw.CanDeactivate {
				actFormID := "rg-plg-deact-" + vw.Slug
				actions = append(actions, fmt.Sprintf(`<span class="deactivate"><button type="submit" form="%s" class="button-link" aria-label="Deactivate %s">Deactivate</button></span>`,
					html.EscapeString(actFormID), html.EscapeString(vw.Name)))
				fmt.Fprintf(&auxForms, `<form id="%s" method="post" action="%s/plugins?plugin_status=%s" hidden><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="deactivate"><input type="hidden" name="slug" value="%s"></form>`,
					html.EscapeString(actFormID), html.EscapeString(p.prefix), url.QueryEscape(statusFilter), html.EscapeString(csrfToken), html.EscapeString(vw.Slug))
			} else {
				actions = append(actions, `<span class="deactivate rg-disabled-action">Cannot Deactivate (Required)</span>`)
			}
		} else {
			if vw.CanActivate {
				actFormID := "rg-plg-act-" + vw.Slug
				actions = append(actions, fmt.Sprintf(`<span class="activate"><button type="submit" form="%s" class="button-link" aria-label="Activate %s">Activate</button></span>`,
					html.EscapeString(actFormID), html.EscapeString(vw.Name)))
				fmt.Fprintf(&auxForms, `<form id="%s" method="post" action="%s/plugins?plugin_status=%s" hidden><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="activate"><input type="hidden" name="slug" value="%s"></form>`,
					html.EscapeString(actFormID), html.EscapeString(p.prefix), url.QueryEscape(statusFilter), html.EscapeString(csrfToken), html.EscapeString(vw.Slug))
			} else {
				actions = append(actions, `<span class="activate rg-disabled-action">Cannot Activate (Missing Dependencies)</span>`)
			}
			if vw.CanDelete {
				delFormID := "rg-plg-del-" + vw.Slug
				actions = append(actions, fmt.Sprintf(`<span class="delete"><button type="submit" form="%s" class="button-link button-link-delete delete" data-rg-confirm="Are you sure you want to delete %s and its data?" aria-label="Delete %s">Delete</button></span>`,
					html.EscapeString(delFormID), html.EscapeString(vw.Name), html.EscapeString(vw.Name)))
				fmt.Fprintf(&auxForms, `<form id="%s" method="post" action="%s/plugins?plugin_status=%s" hidden><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete"><input type="hidden" name="slug" value="%s"></form>`,
					html.EscapeString(delFormID), html.EscapeString(p.prefix), url.QueryEscape(statusFilter), html.EscapeString(csrfToken), html.EscapeString(vw.Slug))
			}
		}
		b.WriteString(strings.Join(actions, " | "))
		b.WriteString(`</div>`)
		b.WriteString(`<button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`)

		// Column 2: Description + Version | Author | View details + Requires Plugins (WP 6.5+)
		b.WriteString(`<td class="column-description desc" data-colname="Description">`)
		fmt.Fprintf(&b, `<div class="plugin-description"><p>%s</p></div>`, html.EscapeString(vw.Description))
		modalID := "rg-plugin-modal-" + vw.Slug
		b.WriteString(`<div class="active second plugin-version-author-uri">`)
		fmt.Fprintf(&b, `Version %s | By `, html.EscapeString(vw.Version))
		if vw.AuthorURI != "" && IsSafeHrefOrSrc(vw.AuthorURI) {
			fmt.Fprintf(&b, `<a href="%s" target="_blank" rel="noopener">%s</a>`, html.EscapeString(vw.AuthorURI), html.EscapeString(vw.Author))
		} else {
			b.WriteString(html.EscapeString(vw.Author))
		}
		fmt.Fprintf(&b, ` | <button type="button" class="button-link" command="show-modal" commandfor="%s" data-rg-open-dialog="%s">View details</button>`,
			html.EscapeString(modalID), html.EscapeString(modalID))
		b.WriteString(`</div>`)

		if len(vw.RequiresPlugins) > 0 {
			b.WriteString(`<div class="requires"><p><strong>Requires Plugins:</strong> `)
			var depBadges []string
			for _, dep := range vw.RequiresPlugins {
				if slices.Contains(vw.MissingDeps, Slugify(dep)) {
					depBadges = append(depBadges, fmt.Sprintf(`<span class="rg-dep-missing">%s (inactive)</span>`, html.EscapeString(dep)))
				} else {
					depBadges = append(depBadges, fmt.Sprintf(`<span class="rg-dep-ok">%s &#10003;</span>`, html.EscapeString(dep)))
				}
			}
			b.WriteString(strings.Join(depBadges, ", "))
			b.WriteString(`</p></div>`)
		}
		if len(vw.RequiredByActive) > 0 {
			fmt.Fprintf(&b, `<div class="requires-by"><p><strong>Required by:</strong> %s</p></div>`,
				html.EscapeString(strings.Join(vw.RequiredByActive, ", ")))
		}
		b.WriteString(`</td>`)

		// Column 3: Automatic Updates
		if !isSpecialTab {
			b.WriteString(`<td class="column-auto-updates" data-colname="Automatic Updates">`)
			autoFormID := "rg-plg-auto-" + vw.Slug
			nextAuto := "true"
			autoLbl := "Enable auto-updates"
			if vw.AutoUpdate {
				nextAuto = "false"
				autoLbl = "Disable auto-updates"
			}
			fmt.Fprintf(&b, `<button type="submit" form="%s" class="button-link toggle-auto-update">%s</button>`,
				html.EscapeString(autoFormID), autoLbl)
			fmt.Fprintf(&auxForms, `<form id="%s" method="post" action="%s/plugins?plugin_status=%s" hidden><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="toggle_autoupdate"><input type="hidden" name="slug" value="%s"><input type="hidden" name="enable" value="%s"></form>`,
				html.EscapeString(autoFormID), html.EscapeString(p.prefix), url.QueryEscape(statusFilter), html.EscapeString(csrfToken), html.EscapeString(vw.Slug), nextAuto)
			b.WriteString(`</td>`)
		}
		b.WriteString(`</tr>`)

		// Native WordPress Plugin Update Row (tr.plugin-update-tr)
		if vw.HasUpdate && !isSpecialTab {
			updFormID := "rg-plg-upd-" + vw.Slug
			updCls := "inactive"
			if vw.Active {
				updCls = "active"
			}
			fmt.Fprintf(&b, `<tr class="plugin-update-tr %s" data-slug="%s-update"><td colspan="4" class="plugin-update colspanchange"><div class="update-message notice inline notice-warning notice-alt"><p>There is a new version of %s available. <button type="button" class="button-link" command="show-modal" commandfor="%s" data-rg-open-dialog="%s">View version %s details</button> or <button type="submit" form="%s" class="button-link">update now</button>.</p></div></td></tr>`,
				updCls, html.EscapeString(vw.Slug), html.EscapeString(vw.Name), html.EscapeString(modalID), html.EscapeString(modalID), html.EscapeString(vw.AvailableVersion), html.EscapeString(updFormID))
			fmt.Fprintf(&auxForms, `<form id="%s" method="post" action="%s/plugins?plugin_status=%s" hidden><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="update_plugin"><input type="hidden" name="slug" value="%s"></form>`,
				html.EscapeString(updFormID), html.EscapeString(p.prefix), url.QueryEscape(statusFilter), html.EscapeString(csrfToken), html.EscapeString(vw.Slug))
		}

		modals.WriteString(renderPluginDetailsModalHTML("rg-plugin-modal-", vw))
	}

	b.WriteString(`</tbody><tfoot><tr>`)
	if !isSpecialTab {
		b.WriteString(`<td class="manage-column column-cb check-column"><input id="cb-select-all-2" type="checkbox" data-rg-select-all="checked_plugins" aria-label="Select all plugins"></td>`)
	}
	b.WriteString(`<th scope="col" class="manage-column column-name column-primary">Plugin</th>`)
	b.WriteString(`<th scope="col" class="manage-column column-description">Description</th>`)
	if !isSpecialTab {
		b.WriteString(`<th scope="col" class="manage-column column-auto-updates">Automatic Updates</th>`)
	}
	b.WriteString(`</tr></tfoot></table></form>`)
	b.WriteString(auxForms.String())
	b.WriteString(modals.String())
	return b.String()
}

// 2. Plugins -> Add New Plugin (plugin-install.php)
func (p *Panel) renderWPPluginInstallScreenHTML(tid, activeTab, searchType, searchQ string, showUpload bool, csrfToken string) string {
	installedList, _ := p.ListPlugins(tid, "all", "")
	installedBySlug := make(map[string]PluginView, len(installedList))
	for _, iv := range installedList {
		installedBySlug[iv.Slug] = iv
	}

	if activeTab == "" {
		activeTab = "featured"
	}
	if searchType == "" {
		searchType = "term"
	}

	var allCatalog []PluginManifest
	allCatalog = append(allCatalog, CatalogPlugins()...)
	for _, bi := range DefaultBuiltInPlugins() {
		if !bi.MustUse && !bi.DropIn {
			allCatalog = append(allCatalog, bi.PluginManifest)
		}
	}

	q := strings.ToLower(strings.TrimSpace(searchQ))
	var cards []PluginManifest
	for _, mf := range allCatalog {
		if q != "" {
			switch searchType {
			case "author":
				if !strings.Contains(strings.ToLower(mf.Author), q) {
					continue
				}
			case "tag":
				if !slices.ContainsFunc(mf.Tags, func(t string) bool { return strings.Contains(strings.ToLower(t), q) }) {
					continue
				}
			default:
				hay := strings.ToLower(mf.Name + " " + mf.Description + " " + mf.Author + " " + strings.Join(mf.Tags, " "))
				if !strings.Contains(hay, q) {
					continue
				}
			}
		} else if activeTab != "all" && !slices.Contains(mf.Tags, activeTab) {
			continue
		}
		cards = append(cards, mf)
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Add Plugins</h1> `)
	expStr := "false"
	upHidden := " hidden"
	if showUpload {
		expStr = "true"
		upHidden = ""
	}
	fmt.Fprintf(&b, `<button type="button" class="upload-view-toggle page-title-action" data-rg-toggle-upload="rg-upload-plugin-wrap" aria-expanded="%s">Upload Plugin</button>`, expStr)
	b.WriteString(`<hr class="wp-header-end">`)

	// Centered Upload Plugin Drawer (.upload-plugin-wrap)
	fmt.Fprintf(&b, `<div id="rg-upload-plugin-wrap" class="upload-plugin-wrap"%s><div class="upload-plugin">`, upHidden)
	b.WriteString(`<p class="install-help">If you have a plugin in a <code>.zip</code> or <code>.json</code> format, you may install or update it by uploading it here.</p>`)
	fmt.Fprintf(&b, `<form method="post" enctype="multipart/form-data" class="wp-upload-form" action="%s/plugins/install">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="upload_plugin">`, html.EscapeString(csrfToken))
	b.WriteString(`<label class="screen-reader-text" for="pluginzip">Plugin zip file</label>`)
	b.WriteString(`<input type="file" id="pluginzip" name="pluginzip" accept=".zip,.json" required> `)
	b.WriteString(`<button type="submit" id="install-plugin-submit" class="button">Install Now</button>`)
	b.WriteString(`</form></div></div>`)

	// .wp-filter Bar: Featured | Popular | Recommended | Favorites + Search Plugins
	b.WriteString(`<div class="wp-filter"><ul class="filter-links">`)
	for _, tb := range [][2]string{
		{"featured", "Featured"},
		{"popular", "Popular"},
		{"recommended", "Recommended"},
		{"favorites", "Favorites"},
		{"all", "All Directory"},
	} {
		cls := ""
		aria := ""
		if activeTab == tb[0] && q == "" {
			cls = ` class="current"`
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<li><a href="%s/plugins/install?tab=%s"%s%s>%s</a></li>`,
			html.EscapeString(p.prefix), url.QueryEscape(tb[0]), cls, aria, html.EscapeString(tb[1]))
	}
	b.WriteString(`</ul>`)

	fmt.Fprintf(&b, `<search><form class="search-form search-plugins" method="get" action="%s/plugins/install">`, html.EscapeString(p.prefix))
	b.WriteString(`<input type="hidden" name="tab" value="all">`)
	b.WriteString(`<label class="screen-reader-text" for="typeselector">Search plugins by:</label>`)
	b.WriteString(`<select name="type" id="typeselector">`)
	for _, opt := range [][2]string{{"term", "Keyword"}, {"author", "Author"}, {"tag", "Tag"}} {
		sel := ""
		if searchType == opt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], sel, opt[1])
	}
	b.WriteString(`</select> `)
	b.WriteString(`<label class="screen-reader-text" for="search-plugins-input">Search Plugins</label>`)
	fmt.Fprintf(&b, `<input type="search" id="search-plugins-input" name="s" class="wp-filter-search" value="%s" placeholder="Search plugins...">`, html.EscapeString(searchQ))
	b.WriteString(`</form></search></div>`)

	// 2-Column .plugin-card Directory Grid
	b.WriteString(`<div id="the-list" class="rg-plugin-cards-grid">`)
	var modals strings.Builder
	for _, mf := range cards {
		iv, isInst := installedBySlug[mf.Slug]
		modalID := "rg-cat-plugin-modal-" + mf.Slug
		b.WriteString(`<div class="plugin-card plugin-card-` + html.EscapeString(mf.Slug) + `">`)
		b.WriteString(`<div class="plugin-card-top">`)
		b.WriteString(`<div class="name column-name"><h3>`)
		fmt.Fprintf(&b, `<button type="button" class="button-link rg-plugin-card-title-btn" command="show-modal" commandfor="%s" data-rg-open-dialog="%s">%s <span class="plugin-icon">%s</span></button>`,
			html.EscapeString(modalID), html.EscapeString(modalID), html.EscapeString(mf.Name), RenderIconSVG(mf.IconSlug, 44))
		b.WriteString(`</h3></div>`)

		b.WriteString(`<div class="action-links"><ul class="plugin-action-buttons"><li>`)
		if isInst && iv.Active {
			b.WriteString(`<button type="button" class="button button-disabled" disabled>Active</button>`)
		} else if isInst {
			if iv.CanActivate {
				fmt.Fprintf(&b, `<form method="post" action="%s/plugins" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="activate"><input type="hidden" name="slug" value="%s"><button type="submit" class="button button-primary">Activate</button></form>`,
					html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(mf.Slug))
			} else {
				b.WriteString(`<button type="button" class="button button-disabled" disabled title="Missing required plugins">Activate</button>`)
			}
		} else {
			fmt.Fprintf(&b, `<form method="post" action="%s/plugins/install" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="install_catalog"><input type="hidden" name="slug" value="%s"><button type="submit" class="install-now button" aria-label="Install %s now">Install Now</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(mf.Slug), html.EscapeString(mf.Name))
		}
		b.WriteString(`</li><li>`)
		fmt.Fprintf(&b, `<button type="button" class="button-link open-plugin-details-modal" command="show-modal" commandfor="%s" data-rg-open-dialog="%s">More Details</button>`,
			html.EscapeString(modalID), html.EscapeString(modalID))
		b.WriteString(`</li></ul></div>`)

		b.WriteString(`<div class="desc column-description">`)
		fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(mf.Description))
		fmt.Fprintf(&b, `<p class="authors"><cite>By %s</cite></p>`, html.EscapeString(mf.Author))
		if len(mf.RequiresPlugins) > 0 {
			fmt.Fprintf(&b, `<p class="rg-card-requires"><strong>Requires Plugins:</strong> %s</p>`, html.EscapeString(strings.Join(mf.RequiresPlugins, ", ")))
		}
		b.WriteString(`</div></div>`)

		b.WriteString(`<div class="plugin-card-bottom">`)
		stars := "★★★★★"
		if mf.Rating > 0 && mf.Rating < 4.8 {
			stars = "★★★★☆"
		}
		fmt.Fprintf(&b, `<div class="vers column-rating"><span class="rg-star-rating" aria-label="%.1f out of 5 stars">%s</span> <span class="num-ratings">(%d)</span></div>`,
			mf.Rating, stars, mf.NumRatings)
		upd := mf.LastUpdated
		if upd == "" {
			upd = "Recently"
		}
		fmt.Fprintf(&b, `<div class="column-updated"><strong>Last Updated:</strong> %s</div>`, html.EscapeString(upd))
		instCount := mf.ActiveInstalls
		if instCount == "" {
			instCount = "10,000+"
		}
		fmt.Fprintf(&b, `<div class="column-downloaded">%s Active Installations</div>`, html.EscapeString(instCount))
		b.WriteString(`<div class="column-compatibility"><span class="compatibility-compatible"><strong>Compatible</strong> with your version of RawGo</span></div>`)
		b.WriteString(`</div></div>`)

		modals.WriteString(renderPluginDetailsModalHTML("rg-cat-plugin-modal-", PluginView{PluginManifest: mf}))
	}
	b.WriteString(`</div>`)
	b.WriteString(modals.String())
	return b.String()
}

// 3. Plugins -> Plugin File Editor (plugin-editor.php)
func (p *Panel) renderWPPluginEditorScreenHTML(tid, selectedSlug, selectedFile, csrfToken string) string {
	all, _ := p.ListPlugins(tid, "all", "")
	if len(all) == 0 {
		return `<h1 class="wp-heading-inline">Edit Plugins</h1><hr class="wp-header-end"><p>No editable plugins installed.</p>`
	}
	cur := all[0]
	for _, pl := range all {
		if pl.Slug == Slugify(selectedSlug) {
			cur = pl
			break
		}
	}
	files := p.GetPluginFiles(tid, cur.Slug)
	if !isAllowedPluginEditorFile(selectedFile) {
		selectedFile = "plugin.json"
	}
	content := files[selectedFile]

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Edit Plugins</h1><hr class="wp-header-end">`)
	b.WriteString(`<div class="notice notice-info inline"><p><strong>Heads up!</strong> Making direct edits to active plugins can alter site behavior. All manifest JSON and CSS edits are validated before saving. <button type="button" class="button-link" command="show-modal" commandfor="rg-plugin-editor-heads-up" data-rg-open-dialog="rg-plugin-editor-heads-up">Read safety guidance</button></p></div>`)

	statusBadge := "Inactive"
	if cur.Active {
		statusBadge = "Active"
	}
	b.WriteString(`<div class="fileedit-sub"><div class="alignleft">`)
	fmt.Fprintf(&b, `<h2>Editing <strong>%s/%s</strong> (%s)</h2>`, html.EscapeString(cur.Slug), html.EscapeString(selectedFile), statusBadge)
	b.WriteString(`</div><div class="alignright">`)
	fmt.Fprintf(&b, `<form action="%s/plugin-editor" method="get">`, html.EscapeString(p.prefix))
	b.WriteString(`<label for="plugin-select" class="selected-menu">Select plugin to edit: </label>`)
	b.WriteString(`<select name="plugin" id="plugin-select">`)
	for _, pl := range all {
		sel := ""
		if pl.Slug == cur.Slug {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(pl.Slug), sel, html.EscapeString(pl.Name))
	}
	b.WriteString(`</select> <button type="submit" class="button">Select</button></form></div></div>`)

	b.WriteString(`<div class="rg-file-editor-grid">`)
	fmt.Fprintf(&b, `<form id="template" method="post" action="%s/plugin-editor?plugin=%s&file=%s">`,
		html.EscapeString(p.prefix), url.QueryEscape(cur.Slug), url.QueryEscape(selectedFile))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="plugin" value="%s"><input type="hidden" name="file" value="%s">`,
		html.EscapeString(csrfToken), html.EscapeString(cur.Slug), html.EscapeString(selectedFile))
	b.WriteString(`<div><label for="newcontent" class="screen-reader-text">Selected plugin file content</label>`)
	fmt.Fprintf(&b, `<textarea cols="70" rows="22" name="newcontent" id="newcontent" class="rg-code-editor-textarea" spellcheck="false">%s</textarea></div>`, html.EscapeString(content))
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Update File</button></p></form>`)

	b.WriteString(`<div id="templateside"><h2>Plugin Files</h2><ul role="tree" aria-label="Plugin Files" class="rg-editor-file-list">`)
	for _, fn := range []string{"plugin.json", "README.md", "public.css"} {
		cls := ""
		aria := ""
		if fn == selectedFile {
			cls = ` class="current-file"`
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<li%s><a href="%s/plugin-editor?plugin=%s&file=%s"%s><code>%s/%s</code></a></li>`,
			cls, html.EscapeString(p.prefix), url.QueryEscape(cur.Slug), url.QueryEscape(fn), aria, html.EscapeString(cur.Slug), html.EscapeString(fn))
	}
	b.WriteString(`</ul></div></div>`)

	b.WriteString(`<dialog id="rg-plugin-editor-heads-up" class="rg-modal-dialog" closedby="any" aria-labelledby="rg-pe-warn-title">`)
	b.WriteString(`<h1 id="rg-pe-warn-title">Heads up!</h1>`)
	b.WriteString(`<p>You appear to be making direct edits to a plugin in the RawGo dashboard. Syntax errors in <code>plugin.json</code> or disallowed tokens in <code>public.css</code> are automatically rejected so your site stays online.</p>`)
	b.WriteString(`<div class="rg-dialog-footer"><button type="button" class="button button-primary" command="close" commandfor="rg-plugin-editor-heads-up" data-rg-close-dialog="rg-plugin-editor-heads-up" autofocus>I understand</button></div>`)
	b.WriteString(`</dialog>`)
	return b.String()
}

// 4. Active Plugin Settings Page (/plugins/settings/{slug})
func (p *Panel) renderWPPluginSettingsScreenHTML(tid string, vw PluginView, values Record, verr *ValidationError, csrfToken string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1> `, html.EscapeString(vw.Name))
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/plugins">Back to Plugins</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(vw.Description))
	if verr != nil && verr.HasAny() {
		fmt.Fprintf(&b, `<div class="notice notice-error" role="alert"><p>%s</p></div>`, html.EscapeString(verr.Error()))
	}
	fmt.Fprintf(&b, `<form method="post" action="%s/plugins/settings/%s">`, html.EscapeString(p.prefix), url.PathEscape(vw.Slug))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	for _, f := range vw.SettingsFields {
		id := "plg-fld-" + Slugify(f.Name)
		val := values[f.Name]
		strVal := ""
		if val != nil {
			strVal = fmt.Sprint(val)
		}
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="%s">%s</label></th><td>`, html.EscapeString(id), html.EscapeString(fieldLabel(f)))
		switch f.Type {
		case FieldBoolean:
			chk := ""
			if strVal == "true" || strVal == "1" {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<input type="checkbox" id="%s" name="%s" value="true"%s>`, html.EscapeString(id), html.EscapeString(f.Name), chk)
		case FieldSelect:
			fmt.Fprintf(&b, `<select id="%s" name="%s">`, html.EscapeString(id), html.EscapeString(f.Name))
			for _, opt := range f.Options {
				sel := ""
				if opt.Value == strVal {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(opt.Value), sel, html.EscapeString(opt.Label))
			}
			b.WriteString(`</select>`)
		case FieldNumber:
			fmt.Fprintf(&b, `<input type="number" id="%s" name="%s" class="small-text" value="%s">`, html.EscapeString(id), html.EscapeString(f.Name), html.EscapeString(strVal))
		case FieldTextarea:
			fmt.Fprintf(&b, `<textarea id="%s" name="%s" class="large-text" rows="4">%s</textarea>`, html.EscapeString(id), html.EscapeString(f.Name), html.EscapeString(strVal))
		default:
			fmt.Fprintf(&b, `<input type="text" id="%s" name="%s" class="regular-text" value="%s">`, html.EscapeString(id), html.EscapeString(f.Name), html.EscapeString(strVal))
		}
		if f.HelpText != "" {
			fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(f.HelpText))
		}
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Save Changes</button></p></form>`)
	return b.String()
}

// Unified V13 HTML Route Dispatcher (Appearance + Plugins)
func (p *Panel) serveV13HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 {
		return false
	}
	if p.serveV13AppearanceHTMLRoutes(w, r, pr, segs, csrfToken, flash, flashErr) {
		return true
	}

	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	makeLayout := func(activeNav, title string) uiLayoutContext {
		return p.buildV5LayoutContext(r, pr, activeNav, title, csrfToken, flash, flashErr)
	}

	switch segs[0] {
	case "plugins":
		if err := p.checkCapability(ctx, pr, "plugins.view", "plugins", "activate_plugins"); err != nil {
			if err2 := p.checkCapability(ctx, pr, "plugins.view", "plugins", "manage_options"); err2 != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err2)
				return true
			}
		}

		// /admin/plugins/settings/{slug}
		if len(segs) == 3 && segs[1] == "settings" {
			slug := Slugify(segs[2])
			vw := p.getPluginView(tid, slug)
			if vw.Slug == "" || !vw.Active {
				http.Redirect(w, r, p.prefix+"/plugins?err="+url.QueryEscape("Plugin is not active."), http.StatusSeeOther)
				return true
			}
			activeNav := "plugin:" + vw.Slug
			if vw.MenuParent != "" {
				activeNav = vw.MenuParent + ":plugin:" + vw.Slug
			}
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				raw := make(map[string]any, len(vw.SettingsFields))
				for _, f := range vw.SettingsFields {
					if f.Type == FieldBoolean {
						raw[f.Name] = r.FormValue(f.Name) == "true"
					} else {
						raw[f.Name] = r.FormValue(f.Name)
					}
				}
				if _, err := p.SavePluginSettings(ctx, pr, slug, raw); err != nil {
					if ve, ok := err.(*ValidationError); ok {
						writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(makeLayout(activeNav, vw.Name), p.renderWPPluginSettingsScreenHTML(tid, vw, p.GetPluginSettings(tid, slug), ve, csrfToken)))
						return true
					}
					http.Redirect(w, r, p.prefix+"/plugins/settings/"+url.PathEscape(slug)+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/plugins/settings/"+url.PathEscape(slug)+"?flash="+url.QueryEscape("Settings saved."), http.StatusSeeOther)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout(activeNav, vw.Name), p.renderWPPluginSettingsScreenHTML(tid, vw, p.GetPluginSettings(tid, slug), nil, csrfToken)))
			return true
		}

		// /admin/plugins/install
		if len(segs) == 2 && segs[1] == "install" {
			if r.Method == http.MethodPost {
				intent := r.FormValue("_intent")
				if intent == "upload_plugin" || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
					if err := r.ParseMultipartForm(4 << 20); err != nil {
						http.Redirect(w, r, p.prefix+"/plugins/install?upload=1&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					f, hdr, err := r.FormFile("pluginzip")
					if err != nil {
						http.Redirect(w, r, p.prefix+"/plugins/install?upload=1&err="+url.QueryEscape("Please select a .zip or .json plugin package."), http.StatusSeeOther)
						return true
					}
					raw, rErr := io.ReadAll(io.LimitReader(f, 4<<20+1))
					_ = f.Close()
					if rErr != nil {
						http.Redirect(w, r, p.prefix+"/plugins/install?upload=1&err="+url.QueryEscape(rErr.Error()), http.StatusSeeOther)
						return true
					}
					vw, upErr := p.InstallUploadedPluginBundle(ctx, pr, hdr.Filename, raw)
					if upErr != nil {
						http.Redirect(w, r, p.prefix+"/plugins/install?upload=1&err="+url.QueryEscape(upErr.Error()), http.StatusSeeOther)
						return true
					}
					http.Redirect(w, r, p.prefix+"/plugins?flash="+url.QueryEscape("Plugin installed successfully: "+vw.Name), http.StatusSeeOther)
					return true
				}
				vw, err := p.InstallCatalogPlugin(ctx, pr, r.FormValue("slug"))
				if err != nil {
					http.Redirect(w, r, p.prefix+"/plugins/install?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/plugins/install?flash="+url.QueryEscape("Installed "+vw.Name+". Click Activate to enable it."), http.StatusSeeOther)
				return true
			}
			body := p.renderWPPluginInstallScreenHTML(tid, r.URL.Query().Get("tab"), r.URL.Query().Get("type"), r.URL.Query().Get("s"), r.URL.Query().Get("upload") == "1", csrfToken)
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("plugins:install", "Add Plugins"), body))
			return true
		}

		// /admin/plugins
		if len(segs) == 1 {
			statusFilter := r.URL.Query().Get("plugin_status")
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				intent := r.FormValue("_intent")
				slug := r.FormValue("slug")
				var err error
				var msg string
				switch intent {
				case "activate":
					var vw PluginView
					vw, err = p.ActivatePlugin(ctx, pr, slug)
					msg = "Plugin activated: " + vw.Name
				case "deactivate":
					var vw PluginView
					vw, err = p.DeactivatePlugin(ctx, pr, slug)
					msg = "Plugin deactivated: " + vw.Name
				case "delete":
					err = p.DeletePlugin(ctx, pr, slug)
					msg = "Selected plugin deleted."
				case "toggle_autoupdate":
					_, err = p.TogglePluginAutoUpdate(ctx, pr, slug, r.FormValue("enable") == "true")
					msg = "Automatic updates preference saved."
				case "update_plugin":
					var vw PluginView
					vw, err = p.UpdatePlugin(ctx, pr, slug)
					msg = fmt.Sprintf("Updated %s to v%s.", vw.Name, vw.Version)
				case "bulk":
					if r.FormValue("clear-recent-list") != "" {
						err = p.ClearRecentlyActivePlugins(ctx, pr)
						msg = "Recently active plugins list cleared."
					} else {
						act := r.FormValue("action")
						if act == "" || act == "-1" {
							http.Redirect(w, r, p.prefix+"/plugins?plugin_status="+url.QueryEscape(statusFilter), http.StatusSeeOther)
							return true
						}
						var n int
						n, err = p.BulkPluginAction(ctx, pr, act, r.Form["checked_plugins"])
						msg = fmt.Sprintf("Applied bulk action to %d plugin(s).", n)
					}
				}
				dest := p.prefix + "/plugins"
				if statusFilter != "" {
					dest += "?plugin_status=" + url.QueryEscape(statusFilter)
				}
				sep := "?"
				if strings.Contains(dest, "?") {
					sep = "&"
				}
				if err != nil {
					http.Redirect(w, r, dest+sep+"err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, dest+sep+"flash="+url.QueryEscape(msg), http.StatusSeeOther)
				return true
			}
			body := p.renderWPPluginsListScreenHTML(tid, statusFilter, r.URL.Query().Get("s"), csrfToken)
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("plugins", "Plugins"), body))
			return true
		}

	case "plugin-editor":
		if err := p.checkCapability(ctx, pr, "plugin.file.view", "plugins", "edit_plugins"); err != nil {
			if err2 := p.checkCapability(ctx, pr, "plugin.file.view", "plugins", "manage_options"); err2 != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err2)
				return true
			}
		}
		selSlug := r.URL.Query().Get("plugin")
		selFile := r.URL.Query().Get("file")
		if selFile == "" {
			selFile = "plugin.json"
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if r.FormValue("plugin") != "" {
				selSlug = r.FormValue("plugin")
			}
			if r.FormValue("file") != "" {
				selFile = r.FormValue("file")
			}
			if err := p.SavePluginFile(ctx, pr, selSlug, selFile, r.FormValue("newcontent")); err != nil {
				http.Redirect(w, r, fmt.Sprintf("%s/plugin-editor?plugin=%s&file=%s&err=%s",
					p.prefix, url.QueryEscape(selSlug), url.QueryEscape(selFile), url.QueryEscape(err.Error())), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/plugin-editor?plugin=%s&file=%s&flash=%s",
				p.prefix, url.QueryEscape(selSlug), url.QueryEscape(selFile), url.QueryEscape("File edited successfully.")), http.StatusSeeOther)
			return true
		}
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("plugin-editor", "Edit Plugins"), p.renderWPPluginEditorScreenHTML(tid, selSlug, selFile, csrfToken)))
		return true
	}
	return false
}

// V13 JSON API Dispatcher (/admin/api/plugins..., /admin/api/appearance...)
func (p *Panel) serveV13API(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if len(segs) == 0 {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	switch segs[0] {
	case "plugins":
		if err := p.checkCapability(ctx, pr, "plugins.api", "plugins", "activate_plugins"); err != nil {
			if err2 := p.checkCapability(ctx, pr, "plugins.api", "plugins", "manage_options"); err2 != nil {
				writeDomainError(w, err2)
				return true
			}
		}
		if len(segs) == 1 && r.Method == http.MethodGet {
			items, counts := p.ListPlugins(tid, r.URL.Query().Get("status"), r.URL.Query().Get("s"))
			writeJSON(w, http.StatusOK, map[string]any{"items": items, "counts": counts})
			return true
		}
		if len(segs) == 2 && r.Method == http.MethodDelete {
			if err := p.DeletePlugin(ctx, pr, segs[1]); err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": Slugify(segs[1])})
			return true
		}
		if len(segs) == 3 && r.Method == http.MethodPost {
			slug := segs[1]
			switch segs[2] {
			case "activate":
				vw, err := p.ActivatePlugin(ctx, pr, slug)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"plugin": vw})
				return true
			case "deactivate":
				vw, err := p.DeactivatePlugin(ctx, pr, slug)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"plugin": vw})
				return true
			case "install":
				vw, err := p.InstallCatalogPlugin(ctx, pr, slug)
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusCreated, map[string]any{"plugin": vw})
				return true
			}
		}

	case "appearance":
		if err := p.checkCapability(ctx, pr, "appearance.api", "themes", "edit_theme_options"); err != nil {
			writeDomainError(w, err)
			return true
		}
		if len(segs) == 2 && segs[1] == "themes" && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{
				"active_theme": p.ActiveThemeForTenant(tid),
				"items":        p.ListInstalledThemes(tid),
				"catalog":      CatalogThemes(),
			})
			return true
		}
		if len(segs) == 2 && segs[1] == "widgets" && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{
				"areas":     DefaultWidgetAreas(),
				"available": p.AvailableWidgetTypes(tid),
				"state":     p.GetWidgetsState(tid),
			})
			return true
		}
		if len(segs) == 2 && segs[1] == "customizer" {
			thID := r.URL.Query().Get("theme")
			if r.Method == http.MethodGet {
				writeJSON(w, http.StatusOK, map[string]any{"customizer": p.GetCustomizerState(tid, thID, r.URL.Query().Get("draft") == "1")})
				return true
			}
			if r.Method == http.MethodPut || r.Method == http.MethodPost {
				var in CustomizerChangeset
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
					return true
				}
				saved, err := p.SaveCustomizerChangeset(ctx, pr, in, r.URL.Query().Get("draft") != "1")
				if err != nil {
					writeDomainError(w, err)
					return true
				}
				writeJSON(w, http.StatusOK, map[string]any{"customizer": saved})
				return true
			}
		}
	}
	return false
}
