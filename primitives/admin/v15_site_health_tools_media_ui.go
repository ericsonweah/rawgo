package admin

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ============================================================================
// V15 Native WordPress UI & Route Handlers:
// - /admin/about (about.php: What's New | Credits | Freedoms | Privacy)
// - Dashboard #welcome-panel + Events & News widget
// - /admin/tools/site-health (site-health.php: Status + Info accordions + Progress Ring)
// - /admin/tools, /admin/tools/import, /admin/tools/export, /admin/tools/tax-converter
// - /admin/settings?group=permalinks (options-permalink.php interactive builder)
// - /admin/media/{id}/image-editor (Pure-Go WordPress Media Image Editor)
// ============================================================================

// 1. Dashboard Welcome Panel (#welcome-panel) & Events/News Widget (#dashboard_primary)
func renderWPWelcomePanelHTML(prefix, csrfToken, siteTitle string, hidden bool) string {
	if hidden {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<div id="welcome-panel" class="welcome-panel" role="region" aria-labelledby="rg-welcome-heading">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/welcome-panel" class="welcome-panel-close-form" data-rg-welcome-dismiss-form="true"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="dismiss" value="1"><button type="submit" class="welcome-panel-close" aria-label="Dismiss the Welcome to RawGo banner"><span aria-hidden="true">&times;</span> Dismiss</button></form>`,
		html.EscapeString(prefix), html.EscapeString(csrfToken))

	b.WriteString(`<div class="welcome-panel-content">`)
	b.WriteString(`<div class="welcome-panel-header">`)
	b.WriteString(`<div class="welcome-panel-header-brand">`)
	fmt.Fprintf(&b, `<span class="welcome-panel-emblem" aria-hidden="true">%s</span>`, rawgoBrandEmblemSVG(48))
	b.WriteString(`<div class="welcome-panel-header-copy">`)
	b.WriteString(`<div class="welcome-panel-pills">`)
	fmt.Fprintf(&b, `<span class="welcome-panel-pill">RawGo v%s</span>`, html.EscapeString(RawGoAdminCoreVersion))
	b.WriteString(`<span class="welcome-panel-pill">100% Go Standard Library</span>`)
	b.WriteString(`<span class="welcome-panel-pill">Zero Third-Party Dependencies</span>`)
	b.WriteString(`</div>`)
	b.WriteString(`<h2 id="rg-welcome-heading">Welcome to RawGo!</h2>`)
	b.WriteString(`<p class="welcome-panel-tagline">Go extended into a batteries-included, WordPress-parity publishing studio and full-stack control plane — compiled into a single self-contained binary.</p>`)
	b.WriteString(`<p class="welcome-panel-about-row">`)
	if trimmedSite := strings.TrimSpace(siteTitle); trimmedSite != "" && !strings.EqualFold(trimmedSite, "RawGo") {
		fmt.Fprintf(&b, `<span class="welcome-panel-site-chip">Workspace: <strong>%s</strong></span> &middot; `, html.EscapeString(trimmedSite))
	}
	fmt.Fprintf(&b, `<a href="%s/about">Learn more about RawGo %s &rarr;</a> &middot; <a href="%s/tools/site-health?tab=debug">Inspect Go Runtime &amp; Site Info &rarr;</a>`,
		html.EscapeString(prefix), html.EscapeString(RawGoAdminCoreVersion), html.EscapeString(prefix))
	b.WriteString(`</p></div></div></div>`)

	// 3 semantic <article> cards (modern-web-guidance `card`: <article> root + container-type: inline-size + direct regions)
	b.WriteString(`<div class="welcome-panel-column-container">`)

	// Card 1: Author & Model Content
	b.WriteString(`<article class="welcome-panel-column">`)
	fmt.Fprintf(&b, `<span class="media welcome-panel-icon" aria-hidden="true">%s</span>`, wpMenuSVG("post"))
	b.WriteString(`<h3>Author &amp; Model Content</h3>`)
	b.WriteString(`<p>Compose posts and pages in the Block Studio or Classic Editor, register Custom Post Types &amp; Taxonomies, and attach 38+ structured custom fields.</p>`)
	b.WriteString(`<footer class="welcome-panel-actions">`)
	fmt.Fprintf(&b, `<a href="%s/cms/post/new">Write a new post</a>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<a href="%s/cms/page/new">Add a new page</a>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<a href="%s/acf/field-groups">Custom Fields &amp; CPTs</a>`, html.EscapeString(prefix))
	b.WriteString(`</footer></article>`)

	// Card 2: Appearance, Block Themes & Plugins
	b.WriteString(`<article class="welcome-panel-column">`)
	fmt.Fprintf(&b, `<span class="media welcome-panel-icon" aria-hidden="true">%s</span>`, wpMenuSVG("appearance"))
	b.WriteString(`<h3>Customize Themes &amp; Plugins</h3>`)
	b.WriteString(`<p>Design Full-Site Block Themes (<code>theme.json</code> v3), preview live in the Customizer, build menus &amp; widgets, and manage plugins.</p>`)
	b.WriteString(`<footer class="welcome-panel-actions">`)
	fmt.Fprintf(&b, `<a href="%s/site-editor">Open Site Editor</a>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<a href="%s/themes">Browse Themes</a>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<a href="%s/plugins">Manage Plugins</a>`, html.EscapeString(prefix))
	b.WriteString(`</footer></article>`)

	// Card 3: Developer & Operations Architecture
	b.WriteString(`<article class="welcome-panel-column">`)
	fmt.Fprintf(&b, `<span class="media welcome-panel-icon" aria-hidden="true">%s</span>`, wpMenuSVG("terminal"))
	b.WriteString(`<h3>Developer &amp; Ops Architecture</h3>`)
	b.WriteString(`<p>Verify isolated Go primitives, Merkle-verified incremental backups, 3-way copy-on-write staging sandboxes, and surrogate-key edge caching.</p>`)
	b.WriteString(`<footer class="welcome-panel-actions">`)
	fmt.Fprintf(&b, `<a href="%s/tools/site-health">Site Health Check</a>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<a href="%s/tools-backups">Backups &amp; Staging</a>`, html.EscapeString(prefix))
	fmt.Fprintf(&b, `<a href="%s/profile#application-passwords-section">REST App Passwords</a>`, html.EscapeString(prefix))
	b.WriteString(`</footer></article>`)

	b.WriteString(`</div>`)

	// Developer quick-orientation footer strip
	b.WriteString(`<div class="welcome-panel-dev-bar">`)
	b.WriteString(`<div class="welcome-panel-dev-facts">`)
	b.WriteString(`<span><strong>Engine:</strong> Go <code>net/http</code> + Vanilla HTML/CSS/JS</span>`)
	b.WriteString(`<span><strong>CSP:</strong> Strict <code>script-src &#39;self&#39;; style-src &#39;self&#39;</code></span>`)
	b.WriteString(`<span><strong>Router:</strong> Server-Driven SPA (SDSPA)</span>`)
	b.WriteString(`</div>`)
	b.WriteString(`<div class="welcome-panel-dev-cta">`)
	b.WriteString(`<button type="button" class="button button-small" data-rg-open-palette="rg-cmd-palette">Command Palette (&#8984;K)</button>`)
	b.WriteString(` <span class="description">Re-open anytime via <strong>Screen Options &rarr; Welcome</strong>.</span>`)
	b.WriteString(`</div></div>`)

	b.WriteString(`</div></div>`)
	return b.String()
}

func renderWPEventsAndNewsPostboxHTML(prefix string) string {
	var b strings.Builder
	b.WriteString(`<div id="dashboard_primary" class="postbox">`)
	b.WriteString(renderPostboxHeader("RawGo Events and News"))
	b.WriteString(`<div class="inside"><div class="wordpress-news">`)
	b.WriteString(`<p class="rg-events-subhead"><strong>System Highlights &amp; Architecture Notes</strong></p>`)
	b.WriteString(`<ul class="rg-news-list">`)
	fmt.Fprintf(&b, `<li><a href="%s/about"><strong>RawGo %s Released:</strong></a> Complete 1:1 Native WordPress Appearance, Plugins, Updates, Privacy, Site Health &amp; Pure-Go Media Image Editor.</li>`,
		html.EscapeString(prefix), html.EscapeString(RawGoAdminCoreVersion))
	fmt.Fprintf(&b, `<li><a href="%s/tools/site-health"><strong>Zero-Third-Party Audit Verified:</strong></a> Every primitive compiles standalone under <code>GOWORK=off</code> using only the Go standard library.</li>`,
		html.EscapeString(prefix))
	fmt.Fprintf(&b, `<li><a href="%s/settings-performance"><strong>Surrogate-Key Edge Cache &amp; SDSPA:</strong></a> Sub-millisecond partial outlet morphing with strict <code>style-src 'self'</code> CSP.</li>`,
		html.EscapeString(prefix))
	b.WriteString(`</ul>`)
	fmt.Fprintf(&b, `<p class="community-events-footer"><a href="%s/about">About RawGo</a> | <a href="%s/about?tab=credits">Credits</a> | <a href="%s/about?tab=freedoms">Freedoms</a> | <a href="%s/privacy">Privacy</a></p>`,
		html.EscapeString(prefix), html.EscapeString(prefix), html.EscapeString(prefix), html.EscapeString(prefix))
	b.WriteString(`</div></div></div>`)
	return b.String()
}

// 2. /admin/about (1:1 Native WordPress about.php: What's New | Credits | Freedoms | Privacy)
func (p *Panel) renderWPAboutScreenHTML(activeTab string) string {
	if activeTab == "" {
		activeTab = "whats-new"
	}
	var b strings.Builder
	b.WriteString(`<div class="about-wrap rg-about-wrap">`)
	b.WriteString(`<div class="about__header">`)
	b.WriteString(`<div class="about__header-title">`)
	fmt.Fprintf(&b, `<span class="rg-about-emblem" aria-hidden="true">%s</span>`, rawgoBrandEmblemSVG(56))
	fmt.Fprintf(&b, `<div><h1>RawGo %s</h1><p class="about__header-text">100%% Go standard library. Zero third-party dependencies. Complete WordPress-parity publishing &amp; full-stack administration.</p></div>`,
		html.EscapeString(RawGoAdminCoreVersion))
	b.WriteString(`</div>`)

	b.WriteString(`<nav class="about__header-navigation nav-tab-wrapper" aria-label="Secondary menu">`)
	for _, tab := range [][2]string{
		{"whats-new", "What’s New"},
		{"credits", "Credits"},
		{"freedoms", "Freedoms"},
		{"privacy", "Privacy"},
	} {
		cls := "nav-tab"
		aria := ""
		if activeTab == tab[0] {
			cls += " nav-tab-active"
			aria = ` aria-current="page"`
		}
		href := p.prefix + "/about"
		if tab[0] != "whats-new" {
			href += "?tab=" + url.QueryEscape(tab[0])
		}
		fmt.Fprintf(&b, `<a href="%s" class="%s"%s>%s</a>`, html.EscapeString(href), cls, aria, html.EscapeString(tab[1]))
	}
	b.WriteString(`</nav></div>`)

	switch activeTab {
	case "credits":
		b.WriteString(`<div class="about__section"><h2>Core Engineering &amp; Architecture</h2>`)
		b.WriteString(`<p>RawGo is engineered from first principles on top of the Go standard library and native browser platform APIs — with zero external runtime, build, or test dependencies.</p>`)
		b.WriteString(`<div class="rg-about-grid">`)
		b.WriteString(`<div class="rg-about-card"><h3>Independent Primitives</h3><p>Every subsystem (<code>admin</code>, <code>http</code>, <code>sqlite</code>, <code>store</code>, <code>session</code>, <code>security</code>, <code>queue</code>, <code>scheduler</code>, <code>view</code>) builds and tests standalone without sibling imports.</p></div>`)
		b.WriteString(`<div class="rg-about-card"><h3>Opinionated MVC Composition</h3><p>First-party primitives compose seamlessly in-process through public Go interfaces with explicit lifecycles and zero hidden goroutines on import.</p></div>`)
		b.WriteString(`<div class="rg-about-card"><h3>Modern Web Standards</h3><p>Native <code>&lt;dialog closedby=&quot;any&quot;&gt;</code>, Popover API toasts, Invoker Commands, View Transitions, and strict <code>style-src 'self'; script-src 'self'</code> CSP.</p></div>`)
		b.WriteString(`</div></div>`)

	case "freedoms":
		b.WriteString(`<div class="about__section"><h2>Architectural Freedoms &amp; Zero Lock-In</h2>`)
		b.WriteString(`<div class="rg-about-grid">`)
		b.WriteString(`<div class="rg-about-card"><h3>1. Zero Supply-Chain Drift</h3><p>No transitive npm trees, CGo bindings, or external module graphs. One <code>go build</code> produces a self-contained static binary.</p></div>`)
		b.WriteString(`<div class="rg-about-card"><h3>2. Standalone or Full-Stack</h3><p>Mount <code>primitives/admin</code> directly onto <code>net/http</code> in any Go program, or compose the full RawGo MVC ecosystem.</p></div>`)
		b.WriteString(`<div class="rg-about-card"><h3>3. Open Data Portability</h3><p>Export and import full site state at any time via WordPress WXR 1.2 XML, Portable JSON, RSS/Atom feeds, CSV, or Merkle-verified backup bundles.</p></div>`)
		b.WriteString(`<div class="rg-about-card"><h3>4. Auditable Security</h3><p>PBKDF2-HMAC-SHA256 credentials, HMAC-SHA256 CSRF tokens, Application Passwords, and fail-closed immutable audit trails.</p></div>`)
		b.WriteString(`</div></div>`)

	case "privacy":
		b.WriteString(`<div class="about__section"><h2>Privacy by Design</h2>`)
		b.WriteString(`<p>RawGo never phones home, loads zero third-party fonts or CDN scripts, and processes analytics, image editing, search, and backups 100% locally on your own infrastructure.</p>`)
		fmt.Fprintf(&b, `<p><a class="button button-primary" href="%s/privacy">Manage Privacy Policy Settings</a> <a class="button" href="%s/tools/export-personal-data">Export Personal Data</a> <a class="button" href="%s/tools/erase-personal-data">Erase Personal Data</a></p>`,
			html.EscapeString(p.prefix), html.EscapeString(p.prefix), html.EscapeString(p.prefix))
		b.WriteString(`</div>`)

	default:
		b.WriteString(`<div class="about__section"><h2>What’s New in RawGo ` + html.EscapeString(RawGoAdminCoreVersion) + `</h2>`)
		b.WriteString(`<div class="rg-about-grid">`)
		fmt.Fprintf(&b, `<div class="rg-about-card"><h3>1:1 Appearance &amp; Block Theme Studio</h3><p>Theme Browser, Full-Site Editor, Live Customizer with Draft/Publish changesets, Widgets, hierarchical Menus, Block Patterns, and Theme File Editor.</p><p><a href="%s/themes">Explore Themes &rarr;</a></p></div>`, html.EscapeString(p.prefix))
		fmt.Fprintf(&b, `<div class="rg-about-card"><h3>First-Class Plugins Ecosystem</h3><p>Installed Plugins lifecycle, WordPress 6.5+ <code>Requires Plugins</code> dependency guards, directory installer, <code>.zip</code> uploader, and Plugin File Editor.</p><p><a href="%s/plugins">Manage Plugins &rarr;</a></p></div>`, html.EscapeString(p.prefix))
		fmt.Fprintf(&b, `<div class="rg-about-card"><h3>Site Health, Updates &amp; GDPR Suite</h3><p>Interactive Site Health Status &amp; Info diagnostics, Core/Plugin/Theme Updates center, Privacy Policy generator, and GDPR Personal Data Export/Erasure.</p><p><a href="%s/tools/site-health">Open Site Health &rarr;</a></p></div>`, html.EscapeString(p.prefix))
		fmt.Fprintf(&b, `<div class="rg-about-card"><h3>Pure-Go Media Image Editor &amp; 9 Color Schemes</h3><p>Versioned Rotate, Flip, Aspect/Box Crop, Proportional Scale, and 1-click Restore Original Image, plus all 9 Native WordPress Admin Color Schemes &amp; Application Passwords.</p><p><a href="%s/profile">Customize Your Profile &rarr;</a></p></div>`, html.EscapeString(p.prefix))
		b.WriteString(`</div></div>`)
	}

	b.WriteString(`</div>`)
	return b.String()
}

// 3. /admin/tools/site-health (1:1 Native WordPress site-health.php: Status + Info tabs)
func (p *Panel) renderWPSiteHealthScreenHTML(ctx http.Request, pr *Principal, activeTab string, rep SiteHealthReport) string {
	score := ComputeSiteHealthScorePercent(rep)
	statusTitle := "Good"
	tone := "good"
	if rep.CriticalCount > 0 {
		statusTitle = "Should be improved"
		tone = "critical"
	} else if rep.RecommendedCount > 0 {
		statusTitle = "Should be improved"
		tone = "recommended"
	}

	var b strings.Builder
	// Full-width WordPress Site Health Header (.health-check-header)
	b.WriteString(`<div class="health-check-header">`)
	b.WriteString(`<div class="health-check-title-section">`)
	// modern-web-guidance `progress-ring`: semantic <progress> with aria-valuetext + aria-hidden center label (empty <progress> body!)
	b.WriteString(`<div class="rg-health-ring-wrapper">`)
	fmt.Fprintf(&b, `<progress value="%d" max="100" data-tone="%s" aria-label="Site health score" aria-valuetext="%d%% — %s" class="rg-health-progress-ring"></progress>`,
		score, tone, score, html.EscapeString(statusTitle))
	fmt.Fprintf(&b, `<div class="rg-health-ring-content" aria-hidden="true">%d%%</div>`, score)
	b.WriteString(`</div>`)
	fmt.Fprintf(&b, `<div><h1>Site Health</h1><p class="rg-health-status-subtitle">%s</p></div>`, html.EscapeString(statusTitle))
	b.WriteString(`</div>`)

	b.WriteString(`<nav class="health-check-tabs-wrapper" aria-label="Secondary menu">`)
	stCls, infCls := "health-check-tab active", "health-check-tab"
	stAria, infAria := ` aria-current="page"`, ""
	if activeTab == "debug" {
		stCls, infCls = "health-check-tab", "health-check-tab active"
		stAria, infAria = "", ` aria-current="page"`
	}
	fmt.Fprintf(&b, `<a href="%s/tools/site-health" class="%s"%s>Status</a>`, html.EscapeString(p.prefix), stCls, stAria)
	fmt.Fprintf(&b, `<a href="%s/tools/site-health?tab=debug" class="%s"%s>Info</a>`, html.EscapeString(p.prefix), infCls, infAria)
	b.WriteString(`</nav></div>`)

	if activeTab == "debug" {
		sections, copyText := p.BuildSiteHealthInfoSections(ctx.Context(), pr)
		b.WriteString(`<div class="health-check-body health-check-debug-tab">`)
		b.WriteString(`<h2>Site Health Info</h2>`)
		b.WriteString(`<p>This page can show you every detail about the configuration of your RawGo website. To export a plain-text summary for diagnostics, click the button below to copy it to your clipboard.</p>`)

		b.WriteString(`<div class="site-health-copy-buttons">`)
		fmt.Fprintf(&b, `<pre id="rg-site-health-debug-text" class="screen-reader-text">%s</pre>`, html.EscapeString(copyText))
		b.WriteString(`<span class="rg-copy-wrap">`)
		fmt.Fprintf(&b, `<button type="button" class="button site-health-copy-btn rg-copy-btn" command="--copy" commandfor="rg-site-health-debug-text">%s <span>Copy site info to clipboard</span></button>`, wpMenuSVG("copy"))
		b.WriteString(`<span class="rg-copy-tip" role="status"></span></span> `)
		b.WriteString(`<button type="button" class="button" commandfor="rg-health-info-accordion" command="--toggle-all" aria-expanded="false"><span class="rg-acc-expand">Expand all</span><span class="rg-acc-collapse">Collapse all</span></button>`)
		b.WriteString(`</div>`)

		// modern-web-guidance `accordion`: adjacent <details> with NO headings inside <summary>!
		b.WriteString(`<div id="rg-health-info-accordion" class="rg-wp-accordion health-check-accordion">`)
		for i, sec := range sections {
			openAttr := ""
			if i == 0 {
				openAttr = " open"
			}
			cnt := ""
			if sec.CountLabel != "" {
				cnt = fmt.Sprintf(` <span class="rg-acc-badge">(%s)</span>`, html.EscapeString(sec.CountLabel))
			}
			fmt.Fprintf(&b, `<details%s><summary class="rg-wp-accordion-trigger"><span class="rg-acc-title">%s%s</span></summary>`,
				openAttr, html.EscapeString(sec.Title), cnt)
			b.WriteString(`<div class="rg-wp-accordion-panel"><table class="widefat striped health-check-table"><tbody>`)
			for _, f := range sec.Fields {
				fmt.Fprintf(&b, `<tr><th scope="row">%s</th><td>%s</td></tr>`, html.EscapeString(f.Label), html.EscapeString(f.Value))
			}
			b.WriteString(`</tbody></table></div></details>`)
		}
		b.WriteString(`</div></div>`)
		return b.String()
	}

	// Status Tab
	var criticals, recommendeds, passed []SiteHealthCheck
	for _, c := range rep.Checks {
		switch c.Status {
		case "critical":
			criticals = append(criticals, c)
		case "recommended":
			recommendeds = append(recommendeds, c)
		default:
			passed = append(passed, c)
		}
	}

	renderCheckGroup := func(id, heading, desc string, list []SiteHealthCheck, defaultOpen bool) {
		b.WriteString(`<div class="site-health-issues-wrapper">`)
		b.WriteString(`<div class="rg-site-health-group-head"><div>`)
		fmt.Fprintf(&b, `<h3 class="site-health-issue-count-title">%s</h3>`, html.EscapeString(heading))
		if desc != "" {
			fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(desc))
		}
		b.WriteString(`</div>`)
		if len(list) > 1 {
			expStr := "false"
			if defaultOpen {
				expStr = "true"
			}
			fmt.Fprintf(&b, `<button type="button" class="button button-small" commandfor="%s" command="--toggle-all" aria-expanded="%s"><span class="rg-acc-expand">Expand all</span><span class="rg-acc-collapse">Collapse all</span></button>`,
				html.EscapeString(id), expStr)
		}
		b.WriteString(`</div>`)

		if len(list) == 0 {
			b.WriteString(`<p class="rg-upd-uptodate">No items in this group.</p></div>`)
			return
		}
		fmt.Fprintf(&b, `<div id="%s" class="rg-wp-accordion site-health-issues">`, html.EscapeString(id))
		openAttr := ""
		if defaultOpen {
			openAttr = " open"
		}
		for _, chk := range list {
			badgeCls := "badge green"
			switch chk.Status {
			case "critical":
				badgeCls = "badge red"
			case "recommended":
				badgeCls = "badge blue"
			}
			fmt.Fprintf(&b, `<details%s><summary class="rg-wp-accordion-trigger"><span class="rg-acc-title">%s</span><span class="%s">%s</span></summary>`,
				openAttr, html.EscapeString(chk.Label), badgeCls, html.EscapeString(chk.Category))
			b.WriteString(`<div class="rg-wp-accordion-panel">`)
			fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(chk.Detail))
			if chk.ActionURL != "" {
				fmt.Fprintf(&b, `<p class="actions"><a href="%s">Open %s settings &rarr;</a></p>`,
					html.EscapeString(chk.ActionURL), html.EscapeString(chk.Category))
			}
			b.WriteString(`</div></details>`)
		}
		b.WriteString(`</div></div>`)
	}

	b.WriteString(`<div class="health-check-body">`)
	b.WriteString(`<h2>Site Health Status</h2>`)
	b.WriteString(`<p>The site health check shows critical information about your RawGo configuration and items that require your attention.</p>`)

	if len(criticals) > 0 {
		renderCheckGroup("rg-sh-critical", fmt.Sprintf("%d critical issue(s)", len(criticals)),
			"Critical issues are items that may have a high impact on your site's security or performance, and resolving them should be prioritized.", criticals, true)
	}
	renderCheckGroup("rg-sh-recommended", fmt.Sprintf("%d recommended improvement(s)", len(recommendeds)),
		"Recommended items are considered beneficial to your site, although not as urgent as a critical issue.", recommendeds, len(criticals) == 0 && len(recommendeds) > 0)

	// Passed tests collapsible disclosure (just like WordPress Core!)
	fmt.Fprintf(&b, `<details class="rg-passed-tests-disclosure"><summary class="rg-passed-tests-summary"><span>Passed tests (%d)</span></summary>`, len(passed))
	renderCheckGroup("rg-sh-passed", fmt.Sprintf("%d item(s) with no issues detected", len(passed)), "", passed, false)
	b.WriteString(`</details></div>`)
	return b.String()
}

// 4. Settings -> Permalinks (options-permalink.php 1:1 Interactive Structure Builder)
func (p *Panel) renderWPPermalinksSettingsScreenHTML(tid string, verr *ValidationError, csrfToken string) string {
	perm := p.GetPermalinkSettings(tid)
	siteURL := strings.TrimRight(firstNonEmpty(p.cfg.SiteURL, "https://example.org"), "/")

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Permalink Settings</h1><hr class="wp-header-end">`)
	b.WriteString(`<p>RawGo offers you the ability to create a custom URL structure for your permalinks and archives. Custom URL structures can improve the aesthetics, usability, and forward-compatibility of your links.</p>`)

	fmt.Fprintf(&b, `<form name="form" action="%s/settings/permalinks" method="post"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<h2 class="title">Permalink structure</h2>`)
	b.WriteString(`<table class="form-table permalink-structure" role="presentation"><tbody>`)

	modes := []struct {
		Slug    string
		Label   string
		Example string
		Pattern string
	}{
		{"plain", "Plain", siteURL + "/?p=123", ""},
		{"day_and_name", "Day and name", siteURL + "/2026/11/30/sample-post/", "/%year%/%monthnum%/%day%/%postname%/"},
		{"month_and_name", "Month and name", siteURL + "/2026/11/sample-post/", "/%year%/%monthnum%/%postname%/"},
		{"numeric", "Numeric", siteURL + "/archives/123", "/archives/%post_id%"},
		{"post_name", "Post name", siteURL + "/sample-post/", "/%postname%/"},
	}

	b.WriteString(`<tr><th scope="row">Common Settings</th><td><fieldset class="structure-selection"><legend class="screen-reader-text"><span>Permalink structure</span></legend>`)
	for _, m := range modes {
		chk := ""
		if perm.Mode == m.Slug {
			chk = " checked"
		}
		id := "permalink-input-" + m.Slug
		fmt.Fprintf(&b, `<div class="row"><input id="%s" name="permalink_structure" type="radio" value="%s" data-rg-permalink-pattern="%s"%s> <div><label for="%s">%s</label><p><code>%s</code></p></div></div>`,
			html.EscapeString(id), html.EscapeString(m.Slug), html.EscapeString(m.Pattern), chk, html.EscapeString(id), html.EscapeString(m.Label), html.EscapeString(m.Example))
	}

	// Custom Structure radio + tag pills
	custChk := ""
	if perm.Mode == "custom" {
		custChk = " checked"
	}
	b.WriteString(`<div class="row"><input id="custom_selection" name="permalink_structure" type="radio" value="custom"` + custChk + `> <div><label for="custom_selection">Custom Structure</label>`)
	fmt.Fprintf(&b, `<div class="rg-custom-permalink-input"><code>%s</code> <input name="custom_structure" id="permalink_structure" type="text" value="%s" class="regular-text code" aria-label="Custom permalink structure"></div>`,
		html.EscapeString(siteURL), html.EscapeString(perm.CustomStructure))
	if verr != nil && len(verr.Errors["custom_structure"]) > 0 {
		fmt.Fprintf(&b, `<p class="rg-field-error" role="alert">%s</p>`, html.EscapeString(strings.Join(verr.Errors["custom_structure"], "; ")))
	}
	b.WriteString(`<div class="available-structure-tags"><p class="description">Available tags:</p><div class="rg-permalink-tags-bar" role="group" aria-label="Available permalink structure tags">`)
	for _, tag := range AllowedPermalinkTags() {
		pressed := "false"
		if strings.Contains(perm.CustomStructure, tag) {
			pressed = "true"
		}
		fmt.Fprintf(&b, `<button type="button" class="button button-secondary button-small" data-rg-permalink-tag="%s" aria-pressed="%s">%s</button>`,
			html.EscapeString(tag), pressed, html.EscapeString(tag))
	}
	b.WriteString(`</div></div></div></div>`)
	b.WriteString(`</fieldset></td></tr></tbody></table>`)

	b.WriteString(`<h2 class="title">Optional</h2>`)
	b.WriteString(`<p>If you like, you may enter custom structures for your category and tag URLs here. For example, using <code>topics</code> as your category base would make your category links like <code>` + html.EscapeString(siteURL) + `/topics/uncategorized/</code>. If you leave these blank the defaults will be used.</p>`)
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="category_base">Category base</label></th><td><input name="category_base" id="category_base" type="text" value="%s" class="regular-text code"></td></tr>`, html.EscapeString(perm.CategoryBase))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="tag_base">Tag base</label></th><td><input name="tag_base" id="tag_base" type="text" value="%s" class="regular-text code"></td></tr>`, html.EscapeString(perm.TagBase))
	b.WriteString(`</tbody></table>`)
	b.WriteString(`<p class="submit"><button type="submit" id="submit" class="button button-primary">Save Changes</button></p></form>`)
	return b.String()
}

// 5. Tools -> Available Tools (tools.php), Import (import.php), Export (export.php) & Categories/Tags Converter
func (p *Panel) renderWPToolsAvailableScreenHTML() string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Tools</h1><hr class="wp-header-end">`)
	b.WriteString(`<div class="rg-wp-tools-cards">`)
	fmt.Fprintf(&b, `<div class="card"><h2 class="title">Categories and Tags Converter</h2><p>If you want to convert your categories to tags (or vice versa), use the <a href="%s/tools/tax-converter">Categories and Tags Converter</a> available from the Import screen.</p></div>`,
		html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<div class="card"><h2 class="title">Site Health</h2><p>Check critical security, storage, accessibility, and runtime diagnostics on the <a href="%s/tools/site-health">Site Health</a> screen, or copy a full system configuration report.</p></div>`,
		html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<div class="card"><h2 class="title">WP-Cron Scheduled Events</h2><p>Inspect, run immediately, pause, or schedule recurring background tasks on the <a href="%s/tools/cron">Cron Events</a> screen.</p></div>`,
		html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<div class="card"><h2 class="title">Maintenance Mode &amp; Recovery Guard</h2><p>Toggle scheduled <code>503 Service Unavailable</code> Maintenance Mode, inspect <a href="/wp-sitemap.xml">XML Sitemaps</a>, and manage paused extension faults on the <a href="%s/tools/maintenance">Maintenance &amp; Recovery</a> screen.</p></div>`,
		html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<div class="card"><h2 class="title">Search &amp; Replace &amp; WP-CLI</h2><p>Preview dry-run replacements across posts, meta, and synced blocks or execute transport-agnostic WP-CLI commands on the <a href="%s/tools/search-replace">Search &amp; Replace</a> screen.</p></div>`,
		html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<div class="card"><h2 class="title">Regenerate Thumbnails &amp; EXIF Privacy</h2><p>Batch-regenerate responsive intermediate image sizes and configure lossless GPS/IPTC/EXIF upload scrubbing on the <a href="%s/tools/regenerate-thumbnails">Regenerate Thumbnails</a> screen.</p></div>`,
		html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<div class="card"><h2 class="title">Revisions Diff Studio &amp; Checklists</h2><p>Inspect word-level diffs across Posts, Pages, Templates, and Navigation, schedule updates on live published pages, and configure pre-publish checklists on the <a href="%s/revisions-studio">Revisions Studio</a> screen.</p></div>`,
		html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<div class="card"><h2 class="title">Import &amp; Export</h2><p>Migrate content via <a href="%s/tools/import">WordPress WXR 1.2, RSS/Atom, CSV, or Portable JSON Importers</a>, or <a href="%s/tools/export">download a filtered export archive</a>.</p></div>`,
		html.EscapeString(p.prefix), html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<div class="card"><h2 class="title">Privacy &amp; Continuity</h2><p>Fulfill GDPR requests via <a href="%s/tools/export-personal-data">Export Personal Data</a> and <a href="%s/tools/erase-personal-data">Erase Personal Data</a>, or manage <a href="%s/tools-backups">Incremental Backups</a> and <a href="%s/tools-staging">3-Way Staging</a>.</p></div>`,
		html.EscapeString(p.prefix), html.EscapeString(p.prefix), html.EscapeString(p.prefix), html.EscapeString(p.prefix))
	b.WriteString(`</div>`)
	return b.String()
}

func (p *Panel) renderWPTaxonomyConverterScreenHTML(tid, mode, csrfToken string) string {
	if mode != "tag_to_cat" {
		mode = "cat_to_tag"
	}
	sourceTax := "category"
	targetTax := "tag"
	heading := "Convert Categories to Tags"
	btnLbl := "Convert Categories to Tags"
	if mode == "tag_to_cat" {
		sourceTax = "tag"
		targetTax = "category"
		heading = "Convert Tags to Categories"
		btnLbl = "Convert Tags to Categories"
	}
	terms := p.listTerms(tid, sourceTax)
	counts := p.CountTermUsage(tid)

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Categories and Tags Converter</h1><hr class="wp-header-end">`)
	b.WriteString(`<nav class="nav-tab-wrapper" aria-label="Converter direction">`)
	cCls, tCls := "nav-tab nav-tab-active", "nav-tab"
	if mode == "tag_to_cat" {
		cCls, tCls = "nav-tab", "nav-tab nav-tab-active"
	}
	fmt.Fprintf(&b, `<a class="%s" href="%s/tools/tax-converter?mode=cat_to_tag">Categories to Tags</a>`, cCls, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a class="%s" href="%s/tools/tax-converter?mode=tag_to_cat">Tags to Categories</a>`, tCls, html.EscapeString(p.prefix))
	b.WriteString(`</nav>`)

	fmt.Fprintf(&b, `<p>Hey there! Select the %s terms below to convert them into <strong>%s</strong> terms in-place without losing any post associations.</p>`,
		html.EscapeString(sourceTax), html.EscapeString(targetTax))

	fmt.Fprintf(&b, `<form method="post" action="%s/tools/tax-converter"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="target_taxonomy" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(targetTax))
	fmt.Fprintf(&b, `<h2>%s</h2>`, html.EscapeString(heading))
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr>`)
	b.WriteString(`<td class="manage-column check-column"><input type="checkbox" id="conv-select-all" data-rg-select-all="term_ids" aria-label="Select all terms"></td>`)
	b.WriteString(`<th scope="col" class="manage-column column-primary">Name</th><th scope="col" class="manage-column">Slug</th><th scope="col" class="manage-column">Entries</th>`)
	b.WriteString(`</tr></thead><tbody>`)
	if len(terms) == 0 {
		fmt.Fprintf(&b, `<tr><td colspan="4">No %s terms available to convert.</td></tr>`, html.EscapeString(sourceTax))
	}
	for _, tm := range terms {
		fmt.Fprintf(&b, `<tr><th scope="row" class="check-column"><input type="checkbox" name="term_ids" value="%s" aria-label="Select %s"></th><td class="column-primary"><strong>%s</strong></td><td><code>%s</code></td><td>%d</td></tr>`,
			html.EscapeString(tm.ID), html.EscapeString(tm.Name), html.EscapeString(tm.Name), html.EscapeString(tm.Slug), counts[tm.ID])
	}
	b.WriteString(`</tbody></table>`)
	fmt.Fprintf(&b, `<p class="submit"><button type="submit" class="button button-primary">%s</button></p></form>`, html.EscapeString(btnLbl))
	return b.String()
}

func (p *Panel) renderWPImportScreenHTML(activeImporter string, contentTypes []ContentTypeSpec, rep *ImportReport, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Import</h1><hr class="wp-header-end">`)

	if rep != nil {
		b.WriteString(`<div class="notice notice-success" role="status"><p>`)
		fmt.Fprintf(&b, `<strong>All done (%s, dry_run=%v):</strong> +%d content imported, %d skipped (%d terms, %d media, %d comments, %d menus, +%d authors). <a href="%s/cms/post">Have fun! &rarr;</a>`,
			html.EscapeString(rep.Format), rep.DryRun, rep.ContentImported, rep.ContentSkipped, rep.TermsImported, rep.MediaImported, rep.CommentsImported, rep.MenusImported, rep.AuthorsImported, html.EscapeString(p.prefix))
		b.WriteString(`</p></div>`)
	}

	if activeImporter != "" {
		labels := map[string][3]string{
			"wxr":  {"Import WordPress (WXR 1.2)", "wxr", ".xml"},
			"json": {"Import RawGo Portable JSON", "json", ".json"},
			"rss":  {"Import RSS 2.0 / Atom Feed", "rss", ".xml,.rss,.atom"},
			"csv":  {"Import CSV Posts & Custom Fields", "csv", ".csv"},
		}
		meta, ok := labels[activeImporter]
		if !ok {
			meta = [3]string{"Import Content File", "auto", ".xml,.json,.csv"}
		}
		fmt.Fprintf(&b, `<p><a href="%s/tools/import">&larr; Back to all importers</a></p>`, html.EscapeString(p.prefix))
		b.WriteString(`<div class="narrow rg-importer-step-box">`)
		fmt.Fprintf(&b, `<h2>%s</h2>`, html.EscapeString(meta[0]))
		b.WriteString(`<p>Choose a file from your computer and click <strong>Upload file and import</strong>.</p>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/tools/import" enctype="multipart/form-data"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="format" value="%s">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(meta[1]))
		b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="imp-file">Choose a file from your computer:</label></th><td><input id="imp-file" type="file" name="file" accept="%s" required> <span class="description">(Maximum size: %d MiB)</span></td></tr>`,
			html.EscapeString(meta[2]), p.maxUpBytes/(1024*1024))
		if activeImporter == "csv" {
			b.WriteString(`<tr><th scope="row"><label for="imp-ctype">Target Post Type</label></th><td><select id="imp-ctype" name="content_type">`)
			for _, ct := range contentTypes {
				fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(ct.Slug), html.EscapeString(ct.Title))
			}
			b.WriteString(`</select></td></tr>`)
		}
		if activeImporter == "wxr" || activeImporter == "json" {
			b.WriteString(`<tr><th scope="row"><label for="imp-default-author">Assign Authors</label></th><td><input id="imp-default-author" type="text" name="default_author_id" class="regular-text" placeholder="Optional fallback username or user ID">`)
			if activeImporter == "wxr" {
				b.WriteString(`<br><label><input type="checkbox" name="create_missing_authors" value="true"> Create missing &lt;wp:author&gt; user accounts automatically</label>`)
			}
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`<tr><th scope="row">Import Options</th><td><label><input type="checkbox" name="dry_run" value="true"> Dry-run validation preview (do not write changes)</label><br><label><input type="checkbox" name="overwrite" value="true"> Overwrite existing entries with matching slugs</label></td></tr>`)
		b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Upload file and import</button></p></form></div>`)
		return b.String()
	}

	b.WriteString(`<p>If you have posts or comments in another system, RawGo can import those into this site. To get started, choose a system to import from below:</p>`)
	b.WriteString(`<table class="widefat importers striped"><tbody>`)
	rows := [][3]string{
		{"Categories and Tags Converter", p.prefix + "/tools/tax-converter", "Convert existing categories to tags or tags to categories, selectively."},
		{"RSS / Atom Syndication", p.prefix + "/tools/import?importer=rss", "Import posts and categories from an RSS 2.0 or Atom 1.0 XML feed."},
		{"CSV Content & Custom Fields", p.prefix + "/tools/import?importer=csv", "Import posts, pages, or custom post types with structured custom fields from a UTF-8 CSV file."},
		{"RawGo Portable Bundle", p.prefix + "/tools/import?importer=json", "Import posts, pages, revisions, taxonomies, menus, and settings from a RawGo JSON bundle."},
		{"WordPress", p.prefix + "/tools/import?importer=wxr", "Import posts, pages, comments, custom fields, categories, and tags from a WordPress WXR 1.2 export file."},
	}
	for _, r := range rows {
		fmt.Fprintf(&b, `<tr class="importer-item"><td class="import-system"><span class="importer-title">%s</span><span class="importer-action"><a href="%s">Run Importer</a></span></td><td class="desc"><span class="importer-desc">%s</span></td></tr>`,
			html.EscapeString(r[0]), html.EscapeString(r[1]), html.EscapeString(r[2]))
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func (p *Panel) renderWPExportScreenHTML(tid string, contentTypes []ContentTypeSpec, authors []UserAccount) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Export</h1><hr class="wp-header-end">`)
	b.WriteString(`<p>When you click the button below RawGo will create an XML (WordPress eXtended RSS / WXR 1.2) or Portable JSON file for you to save to your computer.</p>`)
	b.WriteString(`<p>Once you&#8217;ve saved the download file, you can use the Import function in another RawGo or WordPress installation to import the content from this site.</p>`)

	b.WriteString(`<h2>Choose what to export</h2>`)
	fmt.Fprintf(&b, `<form method="get" action="%s/api/tools/export" id="export-filters">`, html.EscapeString(p.prefix))
	b.WriteString(`<fieldset><legend class="screen-reader-text">Content to export</legend>`)
	b.WriteString(`<p><label><input type="radio" name="content_type" value="" checked> <strong>All content</strong></label></p>`)
	b.WriteString(`<p class="description rg-export-subdesc">This will contain all of your posts, pages, comments, custom fields, terms, navigation menus, and custom posts.</p>`)

	for _, ct := range contentTypes {
		fmt.Fprintf(&b, `<p><label><input type="radio" name="content_type" value="%s"> <strong>%s</strong></label></p>`,
			html.EscapeString(ct.Slug), html.EscapeString(ct.Title))
	}
	b.WriteString(`</fieldset>`)

	b.WriteString(`<table class="form-table rg-export-options-table" role="presentation"><tbody>`)
	b.WriteString(`<tr><th scope="row"><label for="exp-author">Author</label></th><td><select id="exp-author" name="author_id"><option value="">All</option>`)
	for _, u := range authors {
		fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`, html.EscapeString(u.ID), html.EscapeString(firstNonEmpty(u.DisplayName, u.Username)), html.EscapeString(u.Email))
	}
	b.WriteString(`</select></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="exp-cat">Category</label></th><td><select id="exp-cat" name="category_slug"><option value="">All</option>`)
	for _, cat := range p.listTerms(tid, "category") {
		fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(cat.Slug), html.EscapeString(cat.Name))
	}
	b.WriteString(`</select></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="exp-start">Start date</label></th><td><input id="exp-start" type="month" name="start_date"> <label for="exp-end">End date</label> <input id="exp-end" type="month" name="end_date"></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="exp-st">Status</label></th><td><select id="exp-st" name="status"><option value="">All</option><option value="published">Published</option><option value="draft">Draft</option><option value="scheduled">Scheduled</option><option value="pending">Pending</option></select></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="exp-fmt">Export Format</label></th><td><select id="exp-fmt" name="format"><option value="wxr">WordPress eXtended RSS (WXR 1.2 XML)</option><option value="json">RawGo Portable Bundle (JSON)</option></select></td></tr>`)
	b.WriteString(`</tbody></table>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Download Export File</button></p></form>`)
	return b.String()
}

// 6. Native Pure-Go WordPress Media Image Editor (/admin/media/{id}/image-editor)
func (p *Panel) renderWPMediaImageEditorHTML(item MediaItem, versions []MediaVersion, csrfToken string) string {
	actionURL := fmt.Sprintf("%s/media/%s/image-editor", p.prefix, url.PathEscape(item.ID))
	imgSrc := fmt.Sprintf("%s?v=%d", item.URL, max(1, item.Version))

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Edit Media &mdash; Image Editor</h1>`)
	fmt.Fprintf(&b, `<a href="%s/media?item=%s" class="page-title-action">&larr; Back to Attachment Details</a><hr class="wp-header-end">`,
		html.EscapeString(p.prefix), url.QueryEscape(item.ID))

	b.WriteString(`<div class="rg-image-editor-grid">`)

	// Left Pane: Toolbar + Canvas
	b.WriteString(`<div class="postbox rg-image-editor-stage"><div class="postbox-header"><h2 class="hndle">`)
	fmt.Fprintf(&b, `%s (%d &times; %d px &middot; v%d)`, html.EscapeString(item.Filename), item.Width, item.Height, max(1, item.Version))
	b.WriteString(`</h2></div><div class="inside">`)

	b.WriteString(`<div class="imgedit-menu rg-imgedit-toolbar" role="toolbar" aria-label="Image transform tools">`)
	quickOps := []struct {
		Action string
		Preset string
		Icon   string
		Label  string
	}{
		{"rotate_ccw", "", "rotate-left", "Rotate Left"},
		{"rotate_cw", "", "rotate-right", "Rotate Right"},
		{"flip_v", "", "flip-v", "Flip Vertical"},
		{"flip_h", "", "flip-h", "Flip Horizontal"},
		{"crop", "1:1", "crop", "Crop 1:1"},
		{"crop", "16:9", "crop", "Crop 16:9"},
		{"crop", "4:3", "crop", "Crop 4:3"},
	}
	for _, op := range quickOps {
		fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="%s"><input type="hidden" name="aspect_preset" value="%s"><button type="submit" class="button">%s <span>%s</span></button></form>`,
			html.EscapeString(actionURL), html.EscapeString(csrfToken), html.EscapeString(op.Action), html.EscapeString(op.Preset), wpMenuSVG(op.Icon), html.EscapeString(op.Label))
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div class="rg-imgedit-canvas-wrap">`)
	fmt.Fprintf(&b, `<img src="%s" alt="%s" class="rg-imgedit-preview">`, html.EscapeString(imgSrc), html.EscapeString(firstNonEmpty(item.AltText, item.Filename)))
	b.WriteString(`</div></div></div>`)

	// Right Pane: Scale Image + Custom Box Crop + Restore Original Image
	b.WriteString(`<div class="rg-image-editor-sidebar">`)

	// Scale Image Card
	b.WriteString(`<div class="postbox"><div class="postbox-header"><h2 class="hndle">Scale Image</h2></div><div class="inside">`)
	b.WriteString(`<p>Proportional bilinear scaling in pure Go. Leave height blank to preserve the original aspect ratio automatically.</p>`)
	fmt.Fprintf(&b, `<p class="description">Current dimensions: <strong>%d &times; %d</strong></p>`, item.Width, item.Height)
	fmt.Fprintf(&b, `<form method="post" action="%s" data-rg-img-scale-form="true" data-orig-w="%d" data-orig-h="%d"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="scale">`,
		html.EscapeString(actionURL), item.Width, item.Height, html.EscapeString(csrfToken))
	fmt.Fprintf(&b, `<div class="rg-imgedit-dims"><label for="img-scale-w" class="screen-reader-text">New width</label><input id="img-scale-w" type="number" name="target_width" min="1" max="8192" value="%d" class="small-text" data-rg-scale-w> <span>&times;</span> <label for="img-scale-h" class="screen-reader-text">New height</label><input id="img-scale-h" type="number" name="target_height" min="0" max="8192" value="%d" class="small-text" data-rg-scale-h> <button type="submit" class="button button-primary">Scale</button></div></form>`,
		item.Width, item.Height)
	b.WriteString(`</div></div>`)

	// Custom Crop Box Card
	b.WriteString(`<div class="postbox"><div class="postbox-header"><h2 class="hndle">Image Crop</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="crop">`,
		html.EscapeString(actionURL), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-crop-inputs-grid">`)
	b.WriteString(`<div><label for="crop-x">Offset X</label><input id="crop-x" type="number" name="crop_x" min="0" value="0" class="small-text"></div>`)
	b.WriteString(`<div><label for="crop-y">Offset Y</label><input id="crop-y" type="number" name="crop_y" min="0" value="0" class="small-text"></div>`)
	defCropW := max(1, item.Width)
	defCropH := max(1, item.Height)
	fmt.Fprintf(&b, `<div><label for="crop-w">Width</label><input id="crop-w" type="number" name="crop_w" min="1" value="%d" class="small-text"></div>`, defCropW)
	fmt.Fprintf(&b, `<div><label for="crop-h">Height</label><input id="crop-h" type="number" name="crop_h" min="1" value="%d" class="small-text"></div>`, defCropH)
	b.WriteString(`</div><p class="submit"><button type="submit" class="button">Apply Custom Crop</button></p></form></div></div>`)

	// Restore Original Image & Version History Card
	b.WriteString(`<div class="postbox"><div class="postbox-header"><h2 class="hndle">Restore Original Image</h2></div><div class="inside">`)
	if len(versions) > 1 || item.Version > 1 {
		b.WriteString(`<p>Discard edits and restore the original uploaded image cleanly (all version history remains preserved).</p>`)
		fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="restore_original"><button type="submit" class="button">Restore image</button></form>`,
			html.EscapeString(actionURL), html.EscapeString(csrfToken))
	} else {
		b.WriteString(`<p class="description">This image is currently at its original upload version (v1).</p>`)
	}
	if len(versions) > 0 {
		b.WriteString(`<ul class="rg-img-version-list">`)
		for i := len(versions) - 1; i >= 0; i-- {
			v := versions[i]
			fmt.Fprintf(&b, `<li><strong>v%d</strong> &mdash; %d&times;%d &mdash; <span class="description">%s</span></li>`,
				v.Version, v.Width, v.Height, html.EscapeString(firstNonEmpty(v.Note, "Saved version")))
		}
		b.WriteString(`</ul>`)
	}
	b.WriteString(`</div></div></div></div>`)
	return b.String()
}

// Route Dispatcher for V15 HTML Routes
func (p *Panel) serveV15HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	makeLayout := func(activeNav, title string) uiLayoutContext {
		return p.buildV5LayoutContext(r, pr, activeNav, title, csrfToken, flash, flashErr)
	}

	// 1. /admin/about (about.php)
	if len(segs) == 1 && segs[0] == "about" && r.Method == http.MethodGet {
		if err := p.checkCapability(ctx, pr, "about.view", "about", "read"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("dashboard", "About RawGo"), p.renderWPAboutScreenHTML(r.URL.Query().Get("tab"))))
		return true
	}

	// 2. POST /admin/welcome-panel
	if len(segs) == 1 && segs[0] == "welcome-panel" && r.Method == http.MethodPost {
		dismiss := r.FormValue("dismiss") == "1"
		_, _ = p.SetWelcomePanelDismissed(ctx, pr, dismiss)
		msg := "Welcome panel restored."
		if dismiss {
			msg = "Welcome panel dismissed."
		}
		http.Redirect(w, r, p.prefix+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
		return true
	}

	// 3. /admin/settings?group=permalinks & POST /admin/settings/permalinks
	if segs[0] == "settings" && !p.cfg.DisableCMS {
		if len(segs) == 1 && r.Method == http.MethodGet && Slugify(r.URL.Query().Get("group")) == "permalinks" {
			if err := p.checkCapability(ctx, pr, "settings.view", "settings", "manage_options"); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("settings:permalinks", "Permalink Settings"), p.renderWPPermalinksSettingsScreenHTML(tid, nil, csrfToken)))
			return true
		}
		if len(segs) == 2 && segs[1] == "permalinks" && r.Method == http.MethodPost {
			if err := p.checkCapability(ctx, pr, "settings.view", "settings", "manage_options"); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			_ = r.ParseForm()
			if _, err := p.SavePermalinkSettings(ctx, pr, r.FormValue("permalink_structure"), r.FormValue("custom_structure"), r.FormValue("category_base"), r.FormValue("tag_base")); err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					lctx := makeLayout("settings:permalinks", "Permalink Settings")
					lctx.FlashError = "Please fix the highlighted permalink errors."
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, p.renderWPPermalinksSettingsScreenHTML(tid, verr, csrfToken)))
					return true
				}
				http.Redirect(w, r, p.prefix+"/settings?group=permalinks&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/settings?group=permalinks&flash="+url.QueryEscape("Permalink structure updated."), http.StatusSeeOther)
			return true
		}
	}

	// 4. /admin/tools, /admin/tools/site-health, /admin/tools/import, /admin/tools/export, /admin/tools/tax-converter
	if segs[0] == "tools" {
		if len(segs) == 1 && r.Method == http.MethodGet {
			if !p.PrincipalHasCapability(pr, "view_site_health") && !p.PrincipalHasCapability(pr, "export") && !p.PrincipalHasCapability(pr, "import") {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, ErrForbidden)
				return true
			}
			writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("tools", "Tools"), p.renderWPToolsAvailableScreenHTML()))
			return true
		}
		if len(segs) == 2 {
			switch segs[1] {
			case "cron":
				return p.serveWPCronToolsScreenHTTP(w, r, pr, csrfToken, flash, flashErr)

			case "maintenance":
				return p.serveWPMaintenanceAndRecoveryScreenHTTP(w, r, pr, csrfToken, flash, flashErr)

			case "search-replace":
				return p.serveWPSearchReplaceAndCLIScreenHTTP(w, r, pr, csrfToken, flash, flashErr)

			case "regenerate-thumbnails":
				return p.serveWPRegenerateThumbnailsScreenHTTP(w, r, pr, segs, csrfToken, flash, flashErr)

			case "site-health":
				rep, err := p.RunSiteHealthReport(ctx, pr)
				if err != nil {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("tools:site-health", "Site Health"), p.renderWPSiteHealthScreenHTML(*r, pr, r.URL.Query().Get("tab"), rep)))
				return true

			case "tax-converter":
				if err := p.checkCapability(ctx, pr, "taxonomy.convert", "taxonomies", "manage_categories"); err != nil {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				if r.Method == http.MethodPost {
					_ = r.ParseForm()
					target := r.FormValue("target_taxonomy")
					n, err := p.ConvertTaxonomyTerms(ctx, pr, r.Form["term_ids"], target)
					if err != nil {
						http.Redirect(w, r, p.prefix+"/tools/tax-converter?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
						return true
					}
					modeParam := "cat_to_tag"
					if target == "category" {
						modeParam = "tag_to_cat"
					}
					http.Redirect(w, r, fmt.Sprintf("%s/tools/tax-converter?mode=%s&flash=%s", p.prefix, modeParam, url.QueryEscape(fmt.Sprintf("Converted %d term(s) to %s.", n, target))), http.StatusSeeOther)
					return true
				}
				writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("tools:import", "Categories and Tags Converter"), p.renderWPTaxonomyConverterScreenHTML(tid, r.URL.Query().Get("mode"), csrfToken)))
				return true

			case "import":
				if err := p.checkCapability(ctx, pr, "tools.import", "tools", "import"); err != nil {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				if r.Method == http.MethodPost {
					r.Body = http.MaxBytesReader(w, r.Body, p.maxUpBytes+65536)
					_ = r.ParseMultipartForm(4 * 1024 * 1024)
					file, hdr, fErr := r.FormFile("file")
					if fErr != nil {
						http.Redirect(w, r, p.prefix+"/tools/import?err="+url.QueryEscape("Archive file is required."), http.StatusSeeOther)
						return true
					}
					rawBytes, readErr := io.ReadAll(io.LimitReader(file, p.maxUpBytes))
					_ = file.Close()
					if readErr != nil {
						http.Redirect(w, r, p.prefix+"/tools/import?err="+url.QueryEscape(readErr.Error()), http.StatusSeeOther)
						return true
					}
					opts := ImportOptions{
						DryRun:               r.FormValue("dry_run") == "true",
						OverwriteExisting:    r.FormValue("overwrite") == "true",
						DefaultAuthorID:      strings.TrimSpace(r.FormValue("default_author_id")),
						CreateMissingAuthors: r.FormValue("create_missing_authors") == "true",
					}
					format := strings.ToLower(strings.TrimSpace(r.FormValue("format")))
					trimmed := bytes.TrimSpace(rawBytes)
					extLower := strings.ToLower(hdr.Filename)

					var rep ImportReport
					var impErr error
					switch {
					case format == "csv" || (format == "auto" && strings.HasSuffix(extLower, ".csv")):
						rep, impErr = p.ImportCSVContent(ctx, pr, rawBytes, r.FormValue("content_type"), opts)
					case format == "rss" || format == "atom" || strings.HasSuffix(extLower, ".rss") || strings.HasSuffix(extLower, ".atom"):
						rep, impErr = p.ImportRSSOrAtomFeed(ctx, pr, rawBytes, opts)
					case format == "wxr" || (format == "auto" && (strings.HasSuffix(extLower, ".xml") || bytes.HasPrefix(trimmed, []byte("<")))):
						if bytes.Contains(rawBytes, []byte("http://wordpress.org/export/")) || bytes.Contains(rawBytes, []byte("<wp:")) {
							rep, impErr = p.ImportWXR12XML(ctx, pr, rawBytes, opts)
						} else {
							rep, impErr = p.ImportRSSOrAtomFeed(ctx, pr, rawBytes, opts)
						}
					default:
						rep, impErr = p.ImportPortableJSON(ctx, pr, rawBytes, opts)
					}
					if impErr != nil {
						http.Redirect(w, r, p.prefix+"/tools/import?err="+url.QueryEscape(impErr.Error()), http.StatusSeeOther)
						return true
					}
					writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("tools:import", "Import"), p.renderWPImportScreenHTML("", p.ContentTypes(), &rep, csrfToken)))
					return true
				}
				writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("tools:import", "Import"), p.renderWPImportScreenHTML(r.URL.Query().Get("importer"), p.ContentTypes(), nil, csrfToken)))
				return true

			case "export":
				if err := p.checkCapability(ctx, pr, "tools.export", "tools", "export"); err != nil {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				var authors []UserAccount
				if p.cms != nil {
					p.cms.mu.RLock()
					for _, u := range p.cms.Users {
						if tid == "" || u.TenantID == "" || u.TenantID == tid {
							authors = append(authors, u.PublicView())
						}
					}
					p.cms.mu.RUnlock()
				}
				writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("tools:export", "Export"), p.renderWPExportScreenHTML(tid, p.ContentTypes(), authors)))
				return true
			}
		}
	}

	// 5. /admin/media/{id}/image-editor (Native Pure-Go WordPress Media Image Editor)
	if len(segs) == 3 && segs[0] == "media" && segs[2] == "image-editor" && !p.cfg.DisableCMS {
		mediaID := segs[1]
		if err := p.checkCapability(ctx, pr, "media.edit_image", "media", "upload_files"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			act := strings.ToLower(strings.TrimSpace(r.FormValue("action")))
			var err error
			msg := "Image updated."
			if act == "restore_original" {
				_, err = p.RestoreOriginalMediaImage(ctx, pr, mediaID)
				msg = "Original image restored."
			} else {
				cx, _ := strconv.Atoi(r.FormValue("crop_x"))
				cy, _ := strconv.Atoi(r.FormValue("crop_y"))
				cw, _ := strconv.Atoi(r.FormValue("crop_w"))
				ch, _ := strconv.Atoi(r.FormValue("crop_h"))
				tw, _ := strconv.Atoi(r.FormValue("target_width"))
				th, _ := strconv.Atoi(r.FormValue("target_height"))
				_, err = p.EditMediaImage(ctx, pr, mediaID, ImageEditInput{
					Action:       act,
					AspectPreset: r.FormValue("aspect_preset"),
					CropX:        cx,
					CropY:        cy,
					CropW:        cw,
					CropH:        ch,
					TargetWidth:  tw,
					TargetHeight: th,
				})
			}
			targetURL := fmt.Sprintf("%s/media/%s/image-editor", p.prefix, url.PathEscape(mediaID))
			if err != nil {
				http.Redirect(w, r, targetURL+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, targetURL+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
			return true
		}
		item, err := p.GetMediaItem(ctx, tid, mediaID)
		if err != nil {
			http.NotFound(w, r)
			return true
		}
		versions, _ := p.ListMediaVersions(ctx, tid, mediaID)
		writeHTML(w, http.StatusOK, renderShellHTML(makeLayout("media", "Edit Media — "+item.Filename), p.renderWPMediaImageEditorHTML(item, versions, csrfToken)))
		return true
	}

	return false
}
