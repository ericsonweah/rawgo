package admin

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ============================================================================
// V34 Strict-CSP Admin UI & HTTP Handlers (`0` inline styles, `0` inline JS)
// 1. `/admin/site-health-diagnostics` (`Tools -> Site Health Async & Headers`)
// 2. `/admin/my-sites` (`Dashboard -> My Sites` Multisite Switcher & Lifecycle)
// ============================================================================

func (p *Panel) serveWPSiteHealthDiagnosticsScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "site-health-diagnostics" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "site_health.view", "tools", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	lctx := p.buildV5LayoutContext(r, pr, "tools:site-health-diagnostics", "Site Health Async & Headers", csrfToken, flash, flashErr)
	body := p.renderWPSiteHealthDiagnosticsHTML(r, pr)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPSiteHealthDiagnosticsHTML(r *http.Request, pr *Principal) string {
	ctx := r.Context()
	testSlugs := []string{
		"background-updates",
		"loopback-requests",
		"https-status",
		"dotorg-communication",
		"authorization-header",
		"page-cache",
		"object-cache",
	}
	results := make([]WPSiteHealthRESTTestResult, 0, len(testSlugs))
	for _, sl := range testSlugs {
		if res, err := p.RunSiteHealthAsyncTest(ctx, pr, r, sl); err == nil {
			results = append(results, res)
		}
	}
	sizes := p.ComputeSiteHealthDirectorySizes(ctx, pr)
	_, rawDebugText := p.BuildSiteHealthInfoSections(ctx, pr)
	redactedReport := RedactSiteHealthDiagnosticText(rawDebugText)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v34-site-health">`)
	b.WriteString(`<h1 class="wp-heading-inline">Site Health Async Tests, Directory Sizes &amp; Security Headers</h1> `)
	fmt.Fprintf(&b, `<a href="%s/tools/site-health" class="page-title-action">Site Health Overview</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))
	b.WriteString(`<p class="description">Headless WordPress <code>/wp-json/wp-site-health/v1/*</code> background checks, directory storage audit, and secret-redacted diagnostic export.</p>`)

	// Section 1: Async Background Tests Accordion (`accordion`: NO headings inside `<summary>`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v34-async-h"><div class="postbox-header"><h2 id="rg-v34-async-h" class="hndle">WP Site Health v1 Background Checks (` + strconv.Itoa(len(results)) + `)</h2></div><div class="inside">`)
	b.WriteString(`<p><button type="button" class="button" commandfor="rg-v34-health-accordion" command="--toggle-all" aria-expanded="false"><span class="rg-acc-expand">Expand all</span><span class="rg-acc-collapse">Collapse all</span></button></p>`)
	b.WriteString(`<div id="rg-v34-health-accordion" class="rg-wp-accordion rg-v34-accordion">`)
	for i, res := range results {
		openAttr := ""
		if i == 0 {
			openAttr = " open"
		}
		fmt.Fprintf(&b, `<details%s><summary class="rg-wp-accordion-trigger"><span class="rg-status-pill">%s</span> <span class="rg-acc-title">%s</span></summary>`,
			openAttr, html.EscapeString(strings.ToUpper(res.Status)), html.EscapeString(res.Label))
		fmt.Fprintf(&b, `<div class="rg-wp-accordion-panel"><p><code>/wp-json/wp-site-health/v1/tests/%s</code></p>%s%s</div></details>`,
			html.EscapeString(strings.ReplaceAll(res.Test, "_", "-")), res.Description, res.Actions)
	}
	b.WriteString(`</div></div></section>`)

	// Section 2: Directory Sizes (`wp-site-health/v1/directory-sizes`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v34-sizes-h"><div class="postbox-header"><h2 id="rg-v34-sizes-h" class="hndle">Directory &amp; Storage Sizes</h2></div><div class="inside">`)
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-v34-sz-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-v34-sz-cap" class="screen-reader-text">Directory storage breakdown</caption><thead><tr><th scope="col">Segment</th><th scope="col">Formatted Size</th></tr></thead><tbody>`)
	for _, row := range [][2]string{
		{"wordpress_size", "Core Binary & Assets"},
		{"themes_size", "Themes"},
		{"plugins_size", "Plugins"},
		{"uploads_size", "Media Uploads"},
		{"database_size", "CMS Database / Snapshot"},
		{"total_size", "Total Installation Footprint"},
	} {
		szStr := "0 B"
		if m, ok := sizes[row[0]].(map[string]any); ok {
			szStr = fmt.Sprint(m["size"])
		}
		fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header">%s</th><td><code>%s</code></td></tr>`,
			html.EscapeString(row[1]), html.EscapeString(szStr))
	}
	b.WriteString(`</tbody></table></div></div></section>`)

	// Section 3: Redacted Clipboard Report (`copy-button`: live `role="status"` sibling OUTSIDE `<button>`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v34-copy-h"><div class="postbox-header"><h2 id="rg-v34-copy-h" class="hndle">Secret-Redacted Diagnostic Clipboard Report</h2></div><div class="inside">`)
	b.WriteString(`<p><span class="rg-copy-wrap">`)
	b.WriteString(`<button type="button" class="button button-primary rg-copy-btn" command="--copy" commandfor="rg-v34-redacted-report">Copy redacted site info</button>`)
	b.WriteString(`<span class="rg-copy-tip" role="status"></span></span></p>`)
	fmt.Fprintf(&b, `<pre id="rg-v34-redacted-report" class="code" tabindex="0"><code>%s</code></pre>`, html.EscapeString(redactedReport))
	b.WriteString(`</div></section></div>`)
	return b.String()
}

// ============================================================================
// 2. `/admin/my-sites` (`my-sites.php` Multisite Switcher & Sub-Site Lifecycle)
// ============================================================================

func (p *Panel) serveWPMySitesScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "my-sites" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, ErrUnauthenticated)
		return true
	}
	target := p.prefix + "/my-sites"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		siteSlug := r.FormValue("site_slug")
		switch r.FormValue("_intent") {
		case "empty_site":
			n, err := p.EmptyNetworkSite(ctx, pr, siteSlug)
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Emptied sub-site %s (%d items removed).", siteSlug, n)), http.StatusSeeOther)
			return true
		case "lifecycle":
			act := r.FormValue("lifecycle_action")
			if _, err := p.SetNetworkSiteLifecycleFlag(ctx, pr, siteSlug, act); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Applied %s on %s.", act, siteSlug)), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "dashboard:my-sites", "My Sites", csrfToken, flash, flashErr)
	sites := p.ListSitesForUser(ctx, pr)
	isSuper := p.IsNetworkSuperAdmin(pr)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v34-mysites">`)
	b.WriteString(`<h1 class="wp-heading-inline">My Sites</h1> `)
	if isSuper {
		fmt.Fprintf(&b, `<a href="%s/network/sites" class="page-title-action">Network Admin &rarr; Sites</a>`, html.EscapeString(p.prefix))
	}
	b.WriteString(`<hr class="wp-header-end">`)
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-mysites-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-mysites-cap" class="screen-reader-text">Sites accessible to your account</caption><thead><tr><th scope="col">Site</th><th scope="col">Role</th><th scope="col">Posts</th><th scope="col">Quota</th><th scope="col">Status</th><th scope="col">Switch / Manage</th></tr></thead><tbody>`)
	for _, s := range sites {
		st := "Active"
		if s.Deactivated {
			st = "Deactivated"
		} else if s.Spam {
			st = "Spam"
		} else if s.Archived {
			st = "Archived"
		}
		fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><strong>%s</strong><br><code>%s</code></th>`,
			html.EscapeString(s.Title), html.EscapeString(firstNonEmpty(s.Path, "/"+s.Slug)))
		fmt.Fprintf(&b, `<td><code>%s</code></td><td>%d</td><td>%s / %d MB</td><td><span class="rg-status-pill">%s</span></td><td>`,
			html.EscapeString(s.Role), s.PostCount, html.EscapeString(formatBytesHumanV34(s.StorageUsedB)), s.StorageQuotaMB, st)
		fmt.Fprintf(&b, `<a class="button button-small button-primary" href="%s?switch_site=%s">Switch Dashboard</a> `,
			html.EscapeString(p.prefix), url.QueryEscape(s.Slug))
		if isSuper && s.Slug != "root" {
			fmt.Fprintf(&b, `<form method="post" action="%s/my-sites" class="inline-form" aria-label="Empty site %s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="empty_site"><input type="hidden" name="site_slug" value="%s"><button type="submit" class="button button-small delete">Empty Site</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(s.Title), html.EscapeString(csrfToken), html.EscapeString(s.Slug))
		}
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table></div></div>`)

	writeHTML(w, http.StatusOK, renderShellHTML(lctx, b.String()))
	return true
}
