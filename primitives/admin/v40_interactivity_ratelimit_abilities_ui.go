package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ============================================================================
// V40 Strict-CSP Admin Screens (`0` inline styles, `0` inline JS)
//   - Tools -> REST Rate Limits (`/admin/rest-rate-limits`)
//   - Tools -> Abilities (`/admin/abilities`)
// ============================================================================

func (p *Panel) serveWPRESTRateLimitsScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "rest-rate-limits" {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "rest.rate_limits", "settings", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	target := p.prefix + "/rest-rate-limits"
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		pol := p.GetWPRESTRateLimitPolicy()
		msg := "REST rate limits saved."
		switch r.FormValue("_intent") {
		case "save_policy":
			pol.Enabled = r.FormValue("enabled") == "1"
			pol.TrustedProxyCIDRs = strings.Fields(strings.ReplaceAll(r.FormValue("trusted_proxies"), ",", " "))
		case "add_rule":
			limit, _ := strconv.Atoi(r.FormValue("limit"))
			window, _ := strconv.Atoi(r.FormValue("window_seconds"))
			burst, _ := strconv.Atoi(r.FormValue("burst"))
			name := Slugify(r.FormValue("name"))
			rules := pol.Rules[:0:0]
			for _, existing := range pol.Rules {
				if existing.Name != name {
					rules = append(rules, existing)
				}
			}
			pol.Rules = append(rules, RESTRateLimitRule{
				Name: name, Route: r.FormValue("route"), Methods: r.Form["methods"], Limit: limit, WindowSeconds: window,
				Burst: burst, KeyBy: r.FormValue("key_by"), ExemptCapability: r.FormValue("exempt_capability"),
			})
			msg = "Rule " + name + " saved."
		case "delete_rule":
			name := Slugify(r.FormValue("name"))
			rules := pol.Rules[:0:0]
			for _, existing := range pol.Rules {
				if existing.Name != name {
					rules = append(rules, existing)
				}
			}
			pol.Rules = rules
			msg = "Rule " + name + " deleted."
		case "reset_buckets":
			p.v40Limiter.reset()
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("All live rate-limit buckets were reset."), http.StatusSeeOther)
			return true
		}
		if _, err := p.SaveWPRESTRateLimitPolicy(ctx, pr, pol); err != nil {
			http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, target+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
		return true
	}
	lctx := p.buildV5LayoutContext(r, pr, "tools:rest-rate-limits", "REST Rate Limits", csrfToken, flash, flashErr)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPRESTRateLimitsHTML(csrfToken)))
	return true
}

func (p *Panel) renderWPRESTRateLimitsHTML(csrfToken string) string {
	esc := html.EscapeString
	pol := p.GetWPRESTRateLimitPolicy()
	action := esc(p.prefix + "/rest-rate-limits")
	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v40-rate-limits"><h1 class="wp-heading-inline">REST Rate Limits</h1><hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Per-route token buckets for <code>/wp-json</code>. Responses carry IETF <code>RateLimit-Policy</code> / <code>RateLimit</code> headers; exhausted buckets return <code>429</code> with <code>Retry-After</code>. IP rules run before authentication, principal rules after.</p>`)

	enabled := ""
	if pol.Enabled {
		enabled = " checked"
	}
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v40-rl-pol-h"><div class="postbox-header"><h2 id="rg-v40-rl-pol-h" class="hndle">Policy</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_policy">`, action, esc(csrfToken))
	fmt.Fprintf(&b, `<p><label><input type="checkbox" name="enabled" value="1"%s> Enforce REST rate limits</label></p>`, enabled)
	fmt.Fprintf(&b, `<div class="rg-v37-field"><label for="rg-v40-proxies">Trusted proxy CIDRs</label><span id="rg-v40-proxies-hint" class="rg-v37-field-hint">X-Forwarded-For is honored only when the peer is in one of these ranges.</span><textarea id="rg-v40-proxies" name="trusted_proxies" rows="2" aria-describedby="rg-v40-proxies-hint">%s</textarea></div>`, esc(strings.Join(pol.TrustedProxyCIDRs, "\n")))
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save Policy</button></p></form></div></section>`)

	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v40-rl-rules-h"><div class="postbox-header"><h2 id="rg-v40-rl-rules-h" class="hndle">Rules</h2></div><div class="inside">`)
	if len(pol.Rules) == 0 {
		b.WriteString(`<p class="description">No rules yet.</p>`)
	} else {
		b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-v40-rl-cap" class="rg-v37-table-wrapper"><table class="widefat striped"><caption id="rg-v40-rl-cap">Active rate-limit rules</caption><thead><tr><th scope="col">Rule</th><th scope="col">Route</th><th scope="col">Methods</th><th scope="col">Limit</th><th scope="col">Key</th><th scope="col">Exempt</th><th scope="col">Actions</th></tr></thead><tbody>`)
		for _, rule := range pol.Rules {
			methods := strings.Join(rule.Methods, ", ")
			if methods == "" {
				methods = "all"
			}
			burst := ""
			if rule.Burst > 0 {
				burst = fmt.Sprintf(" (burst %d)", rule.Burst)
			}
			fmt.Fprintf(&b, `<tr><th scope="row"><code>%s</code></th><td><code>%s</code></td><td>%s</td><td>%d / %ds%s</td><td>%s</td><td>%s</td><td>`,
				esc(rule.Name), esc(rule.Route), esc(methods), rule.Limit, rule.WindowSeconds, esc(burst), esc(rule.KeyBy), esc(firstNonEmpty(rule.ExemptCapability, "—")))
			fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-v39-inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_rule"><input type="hidden" name="name" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></td></tr>`,
				action, esc(csrfToken), esc(rule.Name))
		}
		b.WriteString(`</tbody></table></div>`)
	}
	fmt.Fprintf(&b, `<h3>Add or replace a rule</h3><form method="post" action="%s" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="add_rule"><div class="rg-v37-form-grid">`, action, esc(csrfToken))
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v40-rl-name">Rule name</label><input type="text" id="rg-v40-rl-name" name="name" required pattern="[a-z0-9_-]+" aria-invalid="false" data-error="rg-v40-rl-name-err"><div id="rg-v40-rl-name-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Use lowercase letters, digits, hyphens or underscores.</div></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v40-rl-route">Route</label><span id="rg-v40-rl-route-hint" class="rg-v37-field-hint">Relative to /wp-json, e.g. /wp/v2/comments or /wp/v2/*.</span><input type="text" id="rg-v40-rl-route" name="route" required pattern="/[A-Za-z0-9_./*-]*" aria-invalid="false" aria-describedby="rg-v40-rl-route-hint" data-error="rg-v40-rl-route-err"><div id="rg-v40-rl-route-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Routes start with a slash.</div></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v40-rl-limit">Requests per window</label><input type="number" id="rg-v40-rl-limit" name="limit" min="1" max="1000000" required value="60"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v40-rl-window">Window (seconds)</label><input type="number" id="rg-v40-rl-window" name="window_seconds" min="1" max="86400" required value="60"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v40-rl-burst">Burst capacity (optional)</label><input type="number" id="rg-v40-rl-burst" name="burst" min="0" value="0"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v40-rl-key">Key by</label><select id="rg-v40-rl-key" name="key_by"><option value="principal">Principal (anonymous falls back to IP)</option><option value="ip">Client IP (before authentication)</option></select></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v40-rl-exempt">Exempt capability (optional)</label><input type="text" id="rg-v40-rl-exempt" name="exempt_capability" placeholder="manage_options"></div>`)
	b.WriteString(`</div><fieldset class="rg-v39-contexts"><legend>Methods (none = all)</legend>`)
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		fmt.Fprintf(&b, `<label><input type="checkbox" name="methods" value="%s"> %s</label> `, m, m)
	}
	b.WriteString(`</fieldset><p class="submit"><button type="submit" class="button">Save Rule</button></p></form></div></section>`)

	usage := p.RESTRateLimitUsage(25)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v40-rl-use-h"><div class="postbox-header"><h2 id="rg-v40-rl-use-h" class="hndle">Live Buckets</h2></div><div class="inside">`)
	if len(usage) == 0 {
		b.WriteString(`<p class="description">No active buckets.</p>`)
	} else {
		b.WriteString(`<ul class="rg-v40-usage-list">`)
		for i, u := range usage {
			id := fmt.Sprintf("rg-v40-meter-%d", i)
			low, high := math.Floor(u.Capacity*0.25), math.Floor(u.Capacity*0.5)
			fmt.Fprintf(&b, `<li><label for="%s"><code>%s</code> &middot; %s</label> <meter id="%s" min="0" max="%g" low="%g" high="%g" optimum="%g" value="%g"></meter> <span>%g of %g left, full in %ds</span></li>`,
				id, esc(u.Rule), esc(u.Subject), id, u.Capacity, low, high, u.Capacity, u.Remaining, u.Remaining, u.Capacity, u.ResetSeconds)
		}
		b.WriteString(`</ul>`)
	}
	fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="reset_buckets"><button type="submit" class="button">Reset all buckets</button></form></div></section></div>`, action, esc(csrfToken))
	return b.String()
}

func (p *Panel) serveWPAbilitiesScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "abilities" {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "abilities.view", "abilities", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	var result *abilityRunResult
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		name := r.FormValue("ability")
		res := abilityRunResult{Name: name, Input: strings.TrimSpace(r.FormValue("input"))}
		var input any
		a, ok := p.GetAbility(name)
		switch {
		case !ok:
			res.Err = "Ability not found."
		case a.Annotations.Destructive && r.FormValue("confirm_destructive") != "1":
			res.Err = "Confirm that you want to run a destructive ability."
		case res.Input != "" && json.Unmarshal([]byte(res.Input), &input) != nil:
			res.Err = "Input must be valid JSON."
		default:
			out, err := p.ExecuteAbility(ctx, pr, name, input)
			if err != nil {
				var ae *AbilityError
				if errors.As(err, &ae) {
					res.Err = ae.Code + ": " + ae.Message
				} else {
					res.Err = err.Error()
				}
			} else {
				raw, _ := json.MarshalIndent(out, "", "  ")
				res.Output = string(raw)
			}
		}
		result = &res
	}
	lctx := p.buildV5LayoutContext(r, pr, "tools:abilities", "Abilities", csrfToken, flash, flashErr)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPAbilitiesHTML(csrfToken, result)))
	return true
}

type abilityRunResult struct {
	Name, Input, Output, Err string
}

func (p *Panel) renderWPAbilitiesHTML(csrfToken string, result *abilityRunResult) string {
	esc := html.EscapeString
	action := esc(p.prefix + "/abilities")
	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v40-abilities"><h1 class="wp-heading-inline">Abilities</h1><hr class="wp-header-end">`)
	b.WriteString(`<p class="description">WordPress 6.9 Abilities API: schema-described site capabilities discoverable at <code>/wp-json/wp-abilities/v1</code> and runnable by people, REST clients, the CLI (<code>wp ability run</code>) and AI agents.</p>`)
	if result != nil {
		b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v40-ab-res-h"><div class="postbox-header"><h2 id="rg-v40-ab-res-h" class="hndle">Result</h2></div><div class="inside">`)
		if result.Err != "" {
			fmt.Fprintf(&b, `<p role="alert" class="rg-v40-ability-error"><strong>%s</strong> failed: %s</p>`, esc(result.Name), esc(result.Err))
		} else {
			fmt.Fprintf(&b, `<p role="status"><strong>%s</strong> completed.</p>`, esc(result.Name))
			fmt.Fprintf(&b, `<figure class="rg-v38-code-figure"><figcaption id="rg-v40-ab-out-cap">Output</figcaption><pre role="region" aria-labelledby="rg-v40-ab-out-cap" tabindex="0" class="rg-v38-code-pre"><code class="language-json">%s</code></pre></figure>`, esc(result.Output))
		}
		b.WriteString(`</div></section>`)
	}
	for _, cat := range p.ListAbilityCategories() {
		list := p.ListAbilities(cat.Slug)
		if len(list) == 0 {
			continue
		}
		accID := "rg-v40-ab-" + cat.Slug
		fmt.Fprintf(&b, `<section class="accordion rg-v39-accordion" id="%s" aria-labelledby="%s-h"><h2 id="%s-h">%s</h2>`, esc(accID), esc(accID), esc(accID), esc(cat.Label))
		if cat.Description != "" {
			fmt.Fprintf(&b, `<p class="description">%s</p>`, esc(cat.Description))
		}
		for _, a := range list {
			slug := Slugify(a.Name)
			open := ""
			if result != nil && result.Name == a.Name {
				open = " open"
			}
			var flags []string
			if a.Annotations.ReadOnly {
				flags = append(flags, "readonly")
			}
			if a.Annotations.Destructive {
				flags = append(flags, "destructive")
			}
			if a.Annotations.Idempotent {
				flags = append(flags, "idempotent")
			}
			fmt.Fprintf(&b, `<details%s><summary><code>%s</code> &mdash; %s</summary><div class="rg-v39-detail-body">`, open, esc(a.Name), esc(a.Label))
			fmt.Fprintf(&b, `<p>%s</p><p class="description">Run with <code>%s</code> &middot; %s</p>`, esc(a.Description), AbilityRunMethod(a), esc(strings.Join(flags, ", ")))
			for _, sc := range []struct {
				label  string
				schema map[string]any
			}{{"Input schema", a.InputSchema}, {"Output schema", a.OutputSchema}} {
				if len(sc.schema) == 0 {
					continue
				}
				raw, _ := json.MarshalIndent(sc.schema, "", "  ")
				capID := fmt.Sprintf("rg-v40-%s-%s", slug, Slugify(sc.label))
				fmt.Fprintf(&b, `<figure class="rg-v38-code-figure"><figcaption id="%s">%s</figcaption><pre role="region" aria-labelledby="%s" tabindex="0" class="rg-v38-code-pre"><code class="language-json">%s</code></pre></figure>`, capID, sc.label, capID, esc(string(raw)))
			}
			fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="ability" value="%s">`, action, esc(csrfToken), esc(a.Name))
			if len(a.InputSchema) > 0 {
				prefill := ""
				if result != nil && result.Name == a.Name {
					prefill = result.Input
				}
				fmt.Fprintf(&b, `<div class="rg-v37-field"><label for="rg-v40-in-%s">Input (JSON)</label><span id="rg-v40-in-%s-hint" class="rg-v37-field-hint">Validated against the input schema before execution.</span><textarea id="rg-v40-in-%s" name="input" rows="4" spellcheck="false" aria-describedby="rg-v40-in-%s-hint">%s</textarea></div>`, slug, slug, slug, slug, esc(prefill))
			}
			if a.Annotations.Destructive {
				fmt.Fprintf(&b, `<p><label><input type="checkbox" name="confirm_destructive" value="1" required> I understand <code>%s</code> is destructive</label></p>`, esc(a.Name))
			}
			b.WriteString(`<p class="submit"><button type="submit" class="button">Run ability</button></p></form></div></details>`)
		}
		b.WriteString(`</section>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}
