package admin

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V32 Strict-CSP Admin UI & Route Handlers (`0` inline styles, `0` inline JS)
// 1. `/admin/redirects` (`Tools -> Redirects & 404 Monitor`)
// 2. `/admin/password-security` (`Settings -> Password & Token Security`)
// 3. `/admin/profile` `WP_Session_Tokens` & Scoped Application Passwords UI
// ============================================================================

func (p *Panel) serveWPRedirectsAnd404MonitorScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "redirects" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "redirects.view", "tools", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/redirects"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.FormValue("_intent") {
		case "delete_redirect":
			if err := p.DeleteRedirectRule(ctx, pr, r.FormValue("id")); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Deleted redirect rule."), http.StatusSeeOther)
			return true
		case "clear_404":
			if err := p.Clear404MonitorHits(ctx, pr); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Cleared 404 Monitor telemetry."), http.StatusSeeOther)
			return true
		case "promote_404":
			code, _ := strconv.Atoi(r.FormValue("status_code"))
			saved, err := p.Promote404HitToRedirect(ctx, pr, r.FormValue("source_path"), r.FormValue("target_url"), code)
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Promoted %s -> %s (%d).", saved.SourcePath, saved.TargetURL, saved.StatusCode)), http.StatusSeeOther)
			return true
		default:
			code, _ := strconv.Atoi(r.FormValue("status_code"))
			saved, err := p.SaveRedirectRule(ctx, pr, RedirectRule{
				ID:            r.FormValue("id"),
				SourcePath:    r.FormValue("source_path"),
				MatchType:     r.FormValue("match_type"),
				TargetURL:     r.FormValue("target_url"),
				StatusCode:    code,
				PreserveQuery: r.FormValue("preserve_query") == "1",
				Enabled:       r.FormValue("enabled") == "1",
				Notes:         r.FormValue("notes"),
			})
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Saved %d redirect %s.", saved.StatusCode, saved.SourcePath)), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "tools:redirects", "Redirects & 404 Monitor", csrfToken, flash, flashErr)
	body := p.renderWPRedirectsAnd404MonitorHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPRedirectsAnd404MonitorHTML(tid, csrfToken string) string {
	rules := p.ListRedirectRules(tid)
	hits := p.List404MonitorHits(tid)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v32-redirects">`)
	b.WriteString(`<h1 class="wp-heading-inline">Full-Site Redirects &amp; Canonical 404 Monitor</h1><hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Manage loop-free <code>301</code>/<code>302</code>/<code>307</code>/<code>308</code> redirects and <code>410 Gone</code> tombstones alongside automatic <code>_wp_old_slug</code> redirects for renamed posts, pages, and custom post types.</p>`)

	// Form 1: Add / Update Redirect Rule (`aria-labelledby` required when multiple forms exist on one page)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-redir-form-h"><div class="postbox-header"><h2 id="rg-redir-form-h" class="hndle">Add Redirect Rule</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/redirects" aria-labelledby="rg-redir-form-h"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))

	b.WriteString(`<div class="form-field rg-v32-field"><label for="rg-redir-src">Source Path <span aria-hidden="true">*</span></label>`)
	b.WriteString(`<span id="rg-redir-src-hint" class="rg-v32-hint">Format: relative path starting with <code>/</code> (for example <code>/old-pricing</code>).</span>`)
	b.WriteString(`<input type="text" id="rg-redir-src" name="source_path" class="regular-text code" required pattern="/[^ ]*" autocorrect="off" autocapitalize="none" spellcheck="false" aria-invalid="false" aria-describedby="rg-redir-src-hint" data-error="rg-redir-src-err">`)
	b.WriteString(`<div id="rg-redir-src-err" class="rg-field-error-msg"><span role="img" aria-label="Error">❌</span> Enter a relative path beginning with <code>/</code> without spaces.</div></div>`)

	b.WriteString(`<fieldset class="rg-v32-radio-fieldset"><legend>Match Strategy</legend><div class="rg-v32-radio-row">`)
	b.WriteString(`<span class="rg-v32-radio-choice"><input type="radio" id="rg-mt-exact" name="match_type" value="exact" checked><label for="rg-mt-exact">Exact Path Match</label></span>`)
	b.WriteString(`<span class="rg-v32-radio-choice"><input type="radio" id="rg-mt-prefix" name="match_type" value="prefix"><label for="rg-mt-prefix">Prefix Subtree Match</label></span>`)
	b.WriteString(`</div></fieldset>`)

	b.WriteString(`<fieldset class="rg-v32-radio-fieldset"><legend>HTTP Status Code</legend><div class="rg-v32-radio-row">`)
	for i, opt := range [][2]string{
		{"301", "301 Moved Permanently"},
		{"302", "302 Found"},
		{"307", "307 Temporary Redirect"},
		{"308", "308 Permanent Redirect"},
		{"410", "410 Gone (No Target URL)"},
	} {
		chk := ""
		if i == 0 {
			chk = " checked"
		}
		id := "rg-sc-" + opt[0]
		fmt.Fprintf(&b, `<span class="rg-v32-radio-choice"><input type="radio" id="%s" name="status_code" value="%s"%s><label for="%s">%s</label></span>`,
			id, opt[0], chk, id, html.EscapeString(opt[1]))
	}
	b.WriteString(`</div></fieldset>`)

	b.WriteString(`<div class="form-field rg-v32-field"><label for="rg-redir-tgt">Target URL (optional for 410 Gone)</label>`)
	b.WriteString(`<span id="rg-redir-tgt-hint" class="rg-v32-hint">Relative path (<code>/pricing</code>) or full HTTPS URL. Self-redirects and circular chains are rejected automatically.</span>`)
	b.WriteString(`<input type="text" id="rg-redir-tgt" name="target_url" class="regular-text code" autocorrect="off" autocapitalize="none" spellcheck="false" aria-invalid="false" aria-describedby="rg-redir-tgt-hint"></div>`)

	b.WriteString(`<div class="rg-v30-switch-stack">`)
	b.WriteString(`<label class="rg-v30-switch-row"><input type="checkbox" switch name="enabled" value="1" checked> <span><strong>Rule Enabled</strong></span></label>`)
	b.WriteString(`<label class="rg-v30-switch-row"><input type="checkbox" switch name="preserve_query" value="1" checked> <span><strong>Preserve Query Parameters</strong> across redirect</span></label>`)
	b.WriteString(`</div>`)
	b.WriteString(`<p><button type="submit" class="button button-primary">Save Redirect Rule</button></p></form></div></section>`)

	// Table 1: Active & Saved Redirect Rules
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-redir-list-h"><div class="postbox-header"><h2 id="rg-redir-list-h" class="hndle">Configured Redirect Rules (` + strconv.Itoa(len(rules)) + `)</h2></div><div class="inside">`)
	if len(rules) == 0 {
		b.WriteString(`<p class="description">No manual redirect rules configured yet.</p>`)
	} else {
		b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-redir-tbl-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-redir-tbl-cap" class="screen-reader-text">Configured HTTP redirect rules</caption><thead><tr><th scope="col">Source Path</th><th scope="col">Match</th><th scope="col">Status</th><th scope="col">Destination</th><th scope="col">Hits</th><th scope="col">Actions</th></tr></thead><tbody>`)
		for _, rl := range rules {
			dest := rl.TargetURL
			if rl.StatusCode == http.StatusGone {
				dest = "(410 Gone)"
			}
			fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><code>%s</code></th>`, html.EscapeString(rl.SourcePath))
			fmt.Fprintf(&b, `<td>%s</td><td><span class="rg-status-pill">%d</span></td><td><code>%s</code></td><td>%d</td><td>`,
				html.EscapeString(rl.MatchType), rl.StatusCode, html.EscapeString(dest), rl.Hits)
			fmt.Fprintf(&b, `<form method="post" action="%s/redirects" class="inline-form" aria-label="Delete redirect %s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_redirect"><input type="hidden" name="id" value="%s"><button type="submit" class="button button-small delete">Delete</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(rl.SourcePath), html.EscapeString(csrfToken), html.EscapeString(rl.ID))
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`</tbody></table></div>`)
	}
	b.WriteString(`</div></section>`)

	// Table 2: 404 Monitor Telemetry + One-Click Promote to 301
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-404-list-h"><div class="postbox-header"><h2 id="rg-404-list-h" class="hndle">404 Monitor Telemetry (` + strconv.Itoa(len(hits)) + `)</h2></div><div class="inside">`)
	if len(hits) == 0 {
		b.WriteString(`<p class="description">Zero 404 misses recorded.</p>`)
	} else {
		b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-404-tbl-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-404-tbl-cap" class="screen-reader-text">Captured 404 not-found requests</caption><thead><tr><th scope="col">Missed Path</th><th scope="col">Hits</th><th scope="col">Last Seen</th><th scope="col">Promote to 301 Redirect</th></tr></thead><tbody>`)
		for i, h := range hits {
			tgtInputID := fmt.Sprintf("rg-prom-tgt-%d", i)
			fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><code>%s</code></th><td>%d</td><td>%s</td><td>`,
				html.EscapeString(h.Path), h.Hits, html.EscapeString(h.LastSeenAt.Format("2006-01-02 15:04")))
			fmt.Fprintf(&b, `<form method="post" action="%s/redirects" class="inline-form" aria-label="Promote %s to 301 redirect"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="promote_404"><input type="hidden" name="source_path" value="%s"><input type="hidden" name="status_code" value="301"><label for="%s" class="screen-reader-text">Target URL for %s</label><input type="text" id="%s" name="target_url" class="regular-text code" placeholder="/new-slug" required autocorrect="off" autocapitalize="none" spellcheck="false"> <button type="submit" class="button button-small button-secondary">Promote to 301</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(h.Path), html.EscapeString(csrfToken), html.EscapeString(h.Path), tgtInputID, html.EscapeString(h.Path), tgtInputID)
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`</tbody></table></div>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/redirects" aria-labelledby="rg-404-list-h"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="clear_404"><p><button type="submit" class="button">Clear 404 Log</button></p></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	}
	b.WriteString(`</div></section></div>`)
	return b.String()
}

// ============================================================================
// 2. `/admin/password-security` (`Settings -> Password & Token Security`)
// ============================================================================

func (p *Panel) serveWPPasswordSecurityScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "password-security" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "settings.view", "settings", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/password-security"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		iters, _ := strconv.Atoi(r.FormValue("iterations"))
		minLen, _ := strconv.Atoi(r.FormValue("min_length"))
		_, err := p.SavePasswordSecurityPolicy(ctx, pr, PasswordSecurityPolicy{
			Algorithm:         r.FormValue("algorithm"),
			Iterations:        iters,
			MinLength:         minLen,
			AutoRehashOnLogin: r.FormValue("auto_rehash_on_login") == "1",
		})
		if err != nil {
			http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, target+"?flash="+url.QueryEscape("Saved WordPress 6.8+ password hashing & rehash policy."), http.StatusSeeOther)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "settings:password-security", "Password & Token Security", csrfToken, flash, flashErr)
	body := p.renderWPPasswordSecurityScreenHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPPasswordSecurityScreenHTML(tid, csrfToken string) string {
	pol := p.GetPasswordSecurityPolicy(tid)
	upgradedCount, needsRehashCount := 0, 0
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, u := range p.cms.Users {
			if tid != "" && u.TenantID != "" && u.TenantID != tid {
				continue
			}
			if u.PasswordHash == "" {
				continue
			}
			if PasswordHashNeedsRehash(u.PasswordHash, pol) {
				needsRehashCount++
			} else {
				upgradedCount++
			}
		}
		p.cms.mu.RUnlock()
	}

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v32-pwsec">`)
	b.WriteString(`<h1 class="wp-heading-inline">WordPress 6.8+ Password Hashing &amp; Application Token Policy</h1><hr class="wp-header-end">`)
	fmt.Fprintf(&b, `<p class="description">Accounts compliant with current policy: <strong>%d</strong> &middot; Accounts queued for transparent rehash-on-login: <strong>%d</strong>.</p>`, upgradedCount, needsRehashCount)

	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-pwpol-h"><div class="postbox-header"><h2 id="rg-pwpol-h" class="hndle">Password Hash Upgrade Policy (<code>wp_hash_password</code>)</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/password-security" aria-labelledby="rg-pwpol-h"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))

	b.WriteString(`<fieldset class="rg-v32-radio-fieldset"><legend>Primary KDF Algorithm</legend><div class="rg-v32-radio-row">`)
	fmt.Fprintf(&b, `<span class="rg-v32-radio-choice"><input type="radio" id="rg-alg-512" name="algorithm" value="wp_pbkdf2_sha512"%s><label for="rg-alg-512"><code>$wp$pbkdf2-sha512$</code> (Recommended — 512-bit stdlib KDF)</label></span>`,
		chkAttr(pol.Algorithm == "wp_pbkdf2_sha512"))
	fmt.Fprintf(&b, `<span class="rg-v32-radio-choice"><input type="radio" id="rg-alg-256" name="algorithm" value="pbkdf2_sha256"%s><label for="rg-alg-256"><code>pbkdf2_sha256$</code> (Legacy Compatibility)</label></span>`,
		chkAttr(pol.Algorithm == "pbkdf2_sha256"))
	b.WriteString(`</div></fieldset>`)

	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-pw-iters">PBKDF2 Iterations</label></th><td><input type="number" id="rg-pw-iters" name="iterations" min="10000" max="1000000" step="5000" value="%d" class="small-text"></td></tr>`, pol.Iterations)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-pw-minlen">Minimum Password Length</label></th><td><input type="number" id="rg-pw-minlen" name="min_length" min="8" max="128" value="%d" class="small-text"></td></tr>`, pol.MinLength)
	b.WriteString(`</tbody></table>`)

	b.WriteString(`<div class="rg-v30-switch-stack">`)
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="auto_rehash_on_login" value="1"%s> <span><strong>Transparently Rehash Legacy Passwords on Login</strong> (<code>wp_password_needs_rehash</code>)</span></label>`,
		chkAttr(pol.AutoRehashOnLogin))
	b.WriteString(`</div>`)
	b.WriteString(`<p><button type="submit" class="button button-primary">Save Password Security Policy</button></p></form></div></section></div>`)
	return b.String()
}

// RenderProfileActiveSessionsSectionHTML renders the `WP_Session_Tokens` active sessions table on `/admin/profile`.
func (p *Panel) RenderProfileActiveSessionsSectionHTML(pr *Principal, csrfToken string) string {
	sessions, err := p.ListUserActiveSessions(context.Background(), pr, "me")
	if err != nil || len(sessions) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<section class="rg-v32-sessions" aria-labelledby="rg-sess-tbl-h"><h2 id="rg-sess-tbl-h">Active Device Sessions (<code>WP_Session_Tokens</code>)</h2>`)
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-sess-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-sess-cap" class="screen-reader-text">Active login sessions</caption><thead><tr><th scope="col">Session ID</th><th scope="col">IP Address</th><th scope="col">User Agent</th><th scope="col">Expires</th><th scope="col">Action</th></tr></thead><tbody>`)
	for _, s := range sessions {
		shortID := s.TokenID
		if len(shortID) > 14 {
			shortID = shortID[:14] + "…"
		}
		fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><code>%s</code></th><td><code>%s</code></td><td>%s</td><td>%s</td><td>`,
			html.EscapeString(shortID), html.EscapeString(firstNonEmpty(s.IP, "local")), html.EscapeString(firstNonEmpty(s.UserAgent, "—")), html.EscapeString(s.ExpiresAt.Format("2006-01-02 15:04")))
		fmt.Fprintf(&b, `<form method="post" action="%s/profile" class="inline-form" aria-label="Revoke session %s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="revoke_session_token"><input type="hidden" name="token_id" value="%s"><button type="submit" class="button button-small delete">Revoke Session</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(shortID), html.EscapeString(csrfToken), html.EscapeString(s.TokenID))
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table></div></section>`)
	return b.String()
}

func parseAppPasswordFormPolicyFields(r *http.Request) ApplicationPasswordMintOptions {
	var scopes []string
	for _, tok := range strings.FieldsFunc(r.FormValue("app_password_scopes"), func(c rune) bool { return c == ',' || c == ' ' }) {
		if s := strings.TrimSpace(tok); s != "" {
			scopes = append(scopes, s)
		}
	}
	var cidrs []string
	for _, tok := range strings.FieldsFunc(r.FormValue("app_password_cidrs"), func(c rune) bool { return c == ',' || c == ' ' || c == '\n' || c == '\r' }) {
		if s := strings.TrimSpace(tok); s != "" {
			cidrs = append(cidrs, s)
		}
	}
	var exp *time.Time
	if days, err := strconv.Atoi(strings.TrimSpace(r.FormValue("app_password_expires_days"))); err == nil && days > 0 && days <= 3650 {
		t := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
		exp = &t
	}
	return ApplicationPasswordMintOptions{
		Name:         r.FormValue("new_application_password_name"),
		Scopes:       scopes,
		AllowedCIDRs: cidrs,
		ExpiresAt:    exp,
	}
}
