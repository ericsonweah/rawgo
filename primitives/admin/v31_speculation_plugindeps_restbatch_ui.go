package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// ============================================================================
// V31 Admin UI & HTTP Route Handlers (Strict CSP: 0 inline styles, 0 inline JS)
// 1. `/admin/speculative-loading` (WordPress 6.8+ Speculative Loading & View Transitions)
// 2. `/admin/plugin-dependencies` (WordPress 6.5+ `Requires Plugins` Graph & Topological Bulk Activation)
// ============================================================================

func (p *Panel) serveWPSpeculativeLoadingScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "speculative-loading" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "settings.view", "settings", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		var extras []string
		for _, line := range strings.Split(strings.ReplaceAll(r.FormValue("extra_excludes"), "\r\n", "\n"), "\n") {
			if s := strings.TrimSpace(line); s != "" {
				extras = append(extras, s)
			}
		}
		_, err := p.SaveSpeculativeLoadingConfig(ctx, pr, SpeculativeLoadingConfig{
			Enabled:                            r.FormValue("enabled") == "1",
			Mode:                               r.FormValue("mode"),
			Eagerness:                          r.FormValue("eagerness"),
			ExtraExcludePaths:                  extras,
			EnableCrossDocumentViewTransitions: r.FormValue("enable_view_transitions") == "1",
		})
		target := p.prefix + "/speculative-loading"
		if err != nil {
			http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, target+"?flash="+url.QueryEscape("Saved Speculative Loading & View Transitions configuration."), http.StatusSeeOther)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "settings:speculative-loading", "Speculative Loading", csrfToken, flash, flashErr)
	body := p.renderWPSpeculativeLoadingScreenHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPSpeculativeLoadingScreenHTML(tid, csrfToken string) string {
	cfg := p.GetSpeculativeLoadingConfig(tid)
	rawJSON, ok := p.BuildSpeculationRulesJSON(tid)
	var prettyJSON bytes.Buffer
	if ok && json.Indent(&prettyJSON, rawJSON, "", "  ") != nil {
		prettyJSON.Write(rawJSON)
	}

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v31-speculation">`)
	b.WriteString(`<h1 class="wp-heading-inline">Speculative Loading &amp; Instant MPA Transitions</h1><hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Configure WordPress 6.8+ W3C Speculation Rules (<code>&lt;script type=&quot;speculationrules&quot;&gt;</code> + <code>Speculation-Rules</code> header) for anonymous public MPA navigations. Personalized logged-in sessions and state-mutating URLs are automatically excluded.</p>`)

	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-spec-cfg-h"><div class="postbox-header"><h2 id="rg-spec-cfg-h" class="hndle">Speculation Rules Policy</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/speculative-loading"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-v30-switch-stack">`)
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="enabled" value="1"%s> <span><strong>Enable Speculative Loading</strong> on public MPA pages</span></label>`,
		chkAttr(cfg.Enabled))
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="enable_view_transitions" value="1"%s> <span><strong>Enable Cross-Document View Transitions</strong> (<code>@view-transition { navigation: auto; }</code> + <code>&lt;link rel=&quot;expect&quot; blocking=&quot;render&quot;&gt;</code>)</span></label>`,
		chkAttr(cfg.EnableCrossDocumentViewTransitions))
	b.WriteString(`</div>`)

	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	b.WriteString(`<tr><th scope="row"><label for="rg-spec-mode">Speculation Mode</label></th><td><select id="rg-spec-mode" name="mode">`)
	for _, opt := range [][2]string{
		{"prefetch", "Prefetch (Recommended — fetches HTML without executing subresources)"},
		{"prerender", "Prerender (Full background render into hidden browsing context)"},
		{"auto", "Auto Mixed (Eager Prefetch + Moderate Prerender)"},
	} {
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], selAttr(cfg.Mode == opt[0]), html.EscapeString(opt[1]))
	}
	b.WriteString(`</select></td></tr>`)

	b.WriteString(`<tr><th scope="row"><label for="rg-spec-eagerness">Eagerness Signal</label></th><td><select id="rg-spec-eagerness" name="eagerness">`)
	for _, opt := range [][2]string{
		{"conservative", "Conservative (Pointer/touch down — lowest server cost)"},
		{"moderate", "Moderate (200ms pointer hover or focus)"},
		{"eager", "Eager (Speculate visible links as soon as idle)"},
	} {
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, opt[0], selAttr(cfg.Eagerness == opt[0]), html.EscapeString(opt[1]))
	}
	b.WriteString(`</select></td></tr>`)

	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-spec-excludes">Additional Excluded URL Prefixes</label></th><td><textarea id="rg-spec-excludes" name="extra_excludes" rows="4" class="large-text code" placeholder="/checkout&#10;/cart">%s</textarea><p class="description">One path per line. Both bare (<code>/checkout</code>) and wildcard (<code>/checkout/*</code>) rules are generated automatically.</p></td></tr>`,
		html.EscapeString(strings.Join(cfg.ExtraExcludePaths, "\n")))
	b.WriteString(`</tbody></table>`)
	b.WriteString(`<p><button type="submit" class="button button-primary">Save Speculative Loading Settings</button></p></form></div></section>`)

	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-spec-json-h"><div class="postbox-header"><h2 id="rg-spec-json-h" class="hndle">Compiled Speculation Rules Document (<code>/wp-speculation-rules.json</code>)</h2></div><div class="inside">`)
	if !ok {
		b.WriteString(`<p class="description">Speculative Loading is currently disabled.</p>`)
	} else {
		fmt.Fprintf(&b, `<pre class="code"><code>%s</code></pre>`, html.EscapeString(prettyJSON.String()))
	}
	b.WriteString(`</div></section></div>`)
	return b.String()
}

// ============================================================================
// 2. WordPress 6.5+ Plugin Dependency Graph (`Requires Plugins`) UI
// (`/admin/plugin-dependencies`)
// ============================================================================

func (p *Panel) serveWPPluginDependencyGraphScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "plugin-dependencies" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "plugin.view", "plugins", "activate_plugins"); err != nil {
		if err2 := p.checkCapability(ctx, pr, "plugin.view", "plugins", "manage_options"); err2 != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err2)
			return true
		}
	}
	tid := effectiveTenantID(pr, true)

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		n, err := p.BulkPluginAction(ctx, pr, "activate-selected", r.Form["plugin_slugs"])
		target := p.prefix + "/plugin-dependencies"
		if err != nil {
			http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Activated %d plugin(s) in topological dependency order.", n)), http.StatusSeeOther)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "plugin-dependencies", "Plugin Dependencies", csrfToken, flash, flashErr)
	body := p.renderWPPluginDependencyGraphHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPPluginDependencyGraphHTML(tid, csrfToken string) string {
	graph := p.ResolvePluginDependencyGraph(tid)
	slugs := make([]string, 0, len(graph))
	for s := range graph {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)
	topoOrder, topoErr := p.TopologicalPluginActivationOrder(tid, slugs)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v31-plugin-deps">`)
	b.WriteString(`<h1 class="wp-heading-inline">Plugin Dependencies (<code>Requires Plugins</code>)</h1> `)
	fmt.Fprintf(&b, `<a href="%s/plugins" class="page-title-action">Installed Plugins</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))

	if topoErr != nil {
		fmt.Fprintf(&b, `<div class="notice notice-error inline"><p><strong>Dependency Cycle Detected:</strong> %s</p></div>`, html.EscapeString(topoErr.Error()))
	} else if len(topoOrder) > 0 {
		fmt.Fprintf(&b, `<p class="description"><strong>Topological Activation Order:</strong> <code>%s</code></p>`, html.EscapeString(strings.Join(topoOrder, " → ")))
	}

	fmt.Fprintf(&b, `<form method="post" action="%s/plugin-dependencies"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-plg-deps-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table"><caption id="rg-plg-deps-cap" class="screen-reader-text">Plugin dependency graph</caption><thead><tr><th scope="col" class="check-column"><input type="checkbox" data-rg-select-all="plugin_slugs" aria-label="Select all plugins"></th><th scope="col">Plugin</th><th scope="col">Status</th><th scope="col">Requires Plugins</th><th scope="col">Required By (Installed)</th><th scope="col">Safety State</th></tr></thead><tbody>`)
	for _, s := range slugs {
		nd := graph[s]
		st := "Inactive"
		if nd.Active {
			st = "Active"
		}
		safety := "Ready"
		if nd.HasCycle {
			safety = "Cycle: " + strings.Join(nd.CyclePath, " → ")
		} else if len(nd.MissingOrInactive) > 0 && !nd.Active {
			safety = "Blocked (missing: " + strings.Join(nd.MissingOrInactive, ", ") + ")"
		} else if len(nd.RequiredByInstalled) > 0 {
			safety = "Deletion-locked by dependent"
		}
		fmt.Fprintf(&b, `<tr><td class="check-column"><input type="checkbox" name="plugin_slugs" value="%s" aria-label="Select %s"></td>`,
			html.EscapeString(nd.Slug), html.EscapeString(nd.Name))
		fmt.Fprintf(&b, `<th scope="row" class="rg-dv-row-header"><strong>%s</strong><br><code>%s</code></th>`,
			html.EscapeString(nd.Name), html.EscapeString(nd.Slug))
		fmt.Fprintf(&b, `<td><span class="rg-status-pill">%s</span></td>`, st)
		fmt.Fprintf(&b, `<td><code>%s</code></td>`, html.EscapeString(firstNonEmpty(strings.Join(nd.Requires, ", "), "—")))
		fmt.Fprintf(&b, `<td><code>%s</code></td>`, html.EscapeString(firstNonEmpty(strings.Join(nd.RequiredByInstalled, ", "), "—")))
		fmt.Fprintf(&b, `<td>%s</td></tr>`, html.EscapeString(safety))
	}
	b.WriteString(`</tbody></table></div>`)
	b.WriteString(`<p><button type="submit" class="button button-primary">Activate Selected in Topological Order</button></p></form></div>`)
	return b.String()
}
