package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V33 Strict-CSP UI & HTTP Ceremony Handlers (`0` inline styles, `0` inline JS)
// 1. WebAuthn Passkey Login & Profile Management Endpoints + UI
// 2. `/admin/pattern-directory` (`Appearance -> Pattern Directory`)
// 3. `/admin/object-cache` (`Tools -> Object Cache & Transients`)
// ============================================================================

func (p *Panel) serveWPPasskeyLoginEndpointsHTTP(w http.ResponseWriter, r *http.Request, rel string) bool {
	if rel != "/login/passkey/options" && rel != "/login/passkey/verify" {
		return false
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required", nil)
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	defer r.Body.Close()
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error(), nil)
		return true
	}

	// Verify public login CSRF token (`X-CSRF-Token`) when CSRF protection is enabled
	if !p.cfg.DisableCSRF {
		tok := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
		if !p.VerifyPublicAuthCSRFToken(tok) {
			writeJSONError(w, http.StatusForbidden, "CSRF_INVALID", "Invalid or expired login CSRF token", nil)
			return true
		}
	}

	if rel == "/login/passkey/options" {
		var req struct {
			Username string `json:"username"`
			TenantID string `json:"tenant_id"`
		}
		if len(rawBody) > 0 {
			_ = json.Unmarshal(rawBody, &req)
		}
		opts, ticket, err := p.BeginPasskeyLogin(r, req.TenantID, req.Username)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "WEBAUTHN_ERROR", err.Error(), nil)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"publicKey":       opts,
			"ceremony_ticket": ticket,
		})
		return true
	}

	// POST /admin/login/passkey/verify
	var env struct {
		PasskeyAssertionSubmission
		RememberMe bool   `json:"rememberme"`
		RedirectTo string `json:"redirect_to"`
	}
	if err := json.Unmarshal(rawBody, &env); err != nil {
		writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
		return true
	}
	acct, _, err := p.FinishPasskeyLogin(r.Context(), env.PasskeyAssertionSubmission)
	if err != nil {
		// Explicit 404 when credential is unknown so client triggers `PublicKeyCredential.signalUnknownCredential`
		if errors.Is(err, ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "PASSKEY_NOT_FOUND", "Passkey credential not recognized on this server.", nil)
			return true
		}
		if errors.Is(err, ErrPasskeyCloneDetected) {
			writeJSONError(w, http.StatusForbidden, "PASSKEY_CLONE_DETECTED", err.Error(), nil)
			return true
		}
		writeJSONError(w, http.StatusUnauthorized, "WEBAUTHN_FAILED", err.Error(), nil)
		return true
	}
	if _, err := p.IssueLoginSessionCookie(w, r, acct, env.RememberMe); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "SESSION_ERROR", err.Error(), nil)
		return true
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"redirect_to":   SanitizeLoginRedirectTo(p.prefix, env.RedirectTo),
	})
	return true
}

func (p *Panel) serveV33PasskeysAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	// Matches `/admin/api/profile/passkeys[...]`
	if len(segs) < 2 || segs[0] != "profile" || segs[1] != "passkeys" {
		return false
	}
	ctx := r.Context()
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		writeJSONError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Authentication required", nil)
		return true
	}

	if len(segs) == 2 && r.Method == http.MethodGet {
		rpID, passkeyUserID, creds, err := p.ListUserPasskeys(ctx, pr, r, "me")
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"rpId":        rpID,
			"userId":      passkeyUserID,
			"credentials": creds,
		})
		return true
	}

	if len(segs) == 3 && segs[2] == "register-options" && r.Method == http.MethodPost {
		var req struct {
			Promotion bool `json:"promotion"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		defer r.Body.Close()
		if raw, err := io.ReadAll(r.Body); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &req)
		}
		opts, ticket, err := p.BeginPasskeyRegistration(ctx, pr, r, req.Promotion)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"publicKey":       opts,
			"ceremony_ticket": ticket,
		})
		return true
	}

	if len(segs) == 3 && segs[2] == "register-verify" && r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error(), nil)
			return true
		}
		var sub PasskeyRegistrationSubmission
		if err := json.Unmarshal(raw, &sub); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		stored, err := p.FinishPasskeyRegistration(ctx, pr, sub)
		if err != nil {
			writeDomainError(w, err)
			return true
		}
		writeJSON(w, http.StatusCreated, stored)
		return true
	}

	if len(segs) == 3 {
		credID := segs[2]
		if r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
			defer r.Body.Close()
			var body struct {
				Name string `json:"name"`
			}
			if raw, err := io.ReadAll(r.Body); err == nil {
				_ = json.Unmarshal(raw, &body)
			}
			updated, err := p.RenameUserPasskey(ctx, pr, "me", credID, body.Name)
			if err != nil {
				writeDomainError(w, err)
				return true
			}
			writeJSON(w, http.StatusOK, updated)
			return true
		}
		if r.Method == http.MethodDelete {
			if err := p.DeleteUserPasskey(ctx, pr, "me", credID); err != nil {
				writeDomainError(w, err)
				return true
			}
			rpID, passkeyUserID, creds, _ := p.ListUserPasskeys(ctx, pr, r, "me")
			writeJSON(w, http.StatusOK, map[string]any{
				"deleted":     true,
				"rpId":        rpID,
				"userId":      passkeyUserID,
				"credentials": creds,
			})
			return true
		}
	}

	writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "Unknown passkey endpoint", nil)
	return true
}

// RenderProfilePasskeysSectionHTML renders the WebAuthn Passkeys management section on `/admin/profile`.
func (p *Panel) RenderProfilePasskeysSectionHTML(r *http.Request, pr *Principal, csrfToken string) string {
	rpID, passkeyUserID, creds, err := p.ListUserPasskeys(context.Background(), pr, r, "me")
	if err != nil {
		return ""
	}
	acct := p.EnsurePrincipalUserAccount(pr)
	acceptedIDs := make([]string, 0, len(creds))
	for _, c := range creds {
		if IsValidUnpaddedBase64URL(c.ID) {
			acceptedIDs = append(acceptedIDs, c.ID)
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<section id="passkeys-section" class="rg-v33-passkeys" aria-labelledby="rg-passkeys-h" data-rg-passkeys-root="1" data-rg-passkey-rpid="%s" data-rg-passkey-userid="%s" data-rg-passkey-username="%s" data-rg-passkey-displayname="%s" data-rg-accepted-creds="%s">`,
		html.EscapeString(rpID),
		html.EscapeString(passkeyUserID),
		html.EscapeString(firstNonEmpty(acct.Username, acct.Email)),
		html.EscapeString(firstNonEmpty(acct.DisplayName, acct.Username)),
		html.EscapeString(strings.Join(acceptedIDs, ",")),
	)
	b.WriteString(`<h2 id="rg-passkeys-h">Passkeys (WebAuthn Passwordless Sign-In)</h2>`)
	b.WriteString(`<p class="description">Sign in securely with Face ID, Touch ID, Windows Hello, or a FIDO2 hardware security key without typing a password.</p>`)

	b.WriteString(`<div class="rg-v33-passkey-create-bar" data-rg-passkey-create-wrap="1">`)
	b.WriteString(`<label for="rg-passkey-nickname">Passkey Label (optional)</label> `)
	b.WriteString(`<input type="text" id="rg-passkey-nickname" class="regular-text" placeholder="e.g., MacBook Pro Touch ID"> `)
	b.WriteString(`<button type="button" id="rg-create-passkey-btn" class="button button-secondary" data-rg-create-passkey="1">Create a Passkey</button>`)
	b.WriteString(`<p id="rg-passkey-status" class="description" role="status" aria-live="polite"></p>`)
	b.WriteString(`</div>`)

	if len(creds) == 0 {
		b.WriteString(`<p class="description" data-rg-passkeys-empty="1">No passkeys registered for your account yet.</p>`)
	} else {
		b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-pk-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-pk-cap" class="screen-reader-text">Registered WebAuthn passkeys</caption><thead><tr><th scope="col">Passkey</th><th scope="col">Sync Type</th><th scope="col">Registered</th><th scope="col">Last Used</th><th scope="col">Rename</th><th scope="col">Delete</th></tr></thead><tbody>`)
		for i, c := range creds {
			regDate := time.Unix(c.RegisteredAt, 0).UTC().Format("2006-01-02")
			lastUsed := "—"
			if c.LastUsedAt > 0 {
				lastUsed = time.Unix(c.LastUsedAt, 0).UTC().Format("2006-01-02 15:04")
			}
			syncBadge := "Device-Bound"
			if c.CredentialDeviceType == "multiDevice" {
				syncBadge = "Synced Passkey"
			}
			if c.CloneWarning {
				syncBadge += " (Clone Warning)"
			}
			renameInputID := fmt.Sprintf("rg-pk-rn-%d", i)
			fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><span class="rg-pk-icon" aria-hidden="true">&#128273;</span> <strong>%s</strong><br><span class="description">%s</span></th>`,
				html.EscapeString(c.Name), html.EscapeString(firstNonEmpty(c.ProviderName, "Passkey")))
			fmt.Fprintf(&b, `<td><span class="rg-status-pill">%s</span></td><td>%s</td><td>%s</td><td>`,
				html.EscapeString(syncBadge), html.EscapeString(regDate), html.EscapeString(lastUsed))
			fmt.Fprintf(&b, `<form method="post" action="%s/profile" class="inline-form" aria-label="Rename passkey %s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="rename_passkey"><input type="hidden" name="cred_id" value="%s"><label for="%s" class="screen-reader-text">New name for %s</label><input type="text" id="%s" name="passkey_name" value="%s" class="regular-text" required> <button type="submit" class="button button-small">Rename</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(c.Name), html.EscapeString(csrfToken), html.EscapeString(c.ID), renameInputID, html.EscapeString(c.Name), renameInputID, html.EscapeString(c.Name))
			b.WriteString(`</td><td>`)
			fmt.Fprintf(&b, `<form method="post" action="%s/profile" class="inline-form" aria-label="Delete passkey %s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_passkey"><input type="hidden" name="cred_id" value="%s"><button type="submit" class="button button-small delete" data-rg-delete-passkey="%s">Delete</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(c.Name), html.EscapeString(csrfToken), html.EscapeString(c.ID), html.EscapeString(c.ID))
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`</tbody></table></div>`)
	}
	b.WriteString(`</section>`)
	return b.String()
}

// ============================================================================
// 2. `/admin/pattern-directory` (`Appearance -> Pattern Directory`)
// ============================================================================

func (p *Panel) serveWPPatternDirectoryScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "pattern-directory" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "pattern.view", "patterns", "edit_theme_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/pattern-directory"

	if r.Method == http.MethodGet && r.URL.Query().Get("export") == "1" {
		raw, err := p.ExportPatternsBundleJSON(tid)
		if err != nil {
			http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="rawgo-patterns-bundle.json"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return true
	}

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.FormValue("_intent") {
		case "install_pack":
			n, err := p.InstallCuratedPatternPack(ctx, pr, r.FormValue("pack_slug"))
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Installed %d pattern(s) from curated pack.", n)), http.StatusSeeOther)
			return true
		case "import_bundle":
			n, err := p.ImportPatternsBundleJSON(ctx, pr, []byte(r.FormValue("bundle_json")))
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Imported %d pattern(s) from JSON bundle.", n)), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "patterns:directory", "Pattern Directory", csrfToken, flash, flashErr)
	body := p.renderWPPatternDirectoryHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPPatternDirectoryHTML(tid, csrfToken string) string {
	packs := BuiltInCuratedPatternPacks()
	cats := p.ListBlockPatternCategories(tid)
	allPatterns := p.ListAllPatterns(tid, "")

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v33-patdir">`)
	b.WriteString(`<h1 class="wp-heading-inline">Block Pattern Directory &amp; Curated Packs</h1> `)
	fmt.Fprintf(&b, `<a href="%s/pattern-directory?export=1" class="page-title-action">Export Custom Patterns JSON</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))
	b.WriteString(`<p class="description">Zero-network curated Gutenberg/Studio pattern packs and portable JSON bundle import/export. Exposed headlessly via <code>/wp-json/wp/v2/block-patterns/patterns</code> and <code>/categories</code>.</p>`)

	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-pat-packs-h"><div class="postbox-header"><h2 id="rg-pat-packs-h" class="hndle">Curated Pattern Packs (` + strconv.Itoa(len(packs)) + `)</h2></div><div class="inside">`)
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-packs-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-packs-cap" class="screen-reader-text">Curated pattern packs</caption><thead><tr><th scope="col">Pack</th><th scope="col">Category</th><th scope="col">Patterns</th><th scope="col">Install</th></tr></thead><tbody>`)
	for _, pk := range packs {
		fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><strong>%s</strong><br><span class="description">%s</span></th><td><code>%s</code></td><td>%d</td><td>`,
			html.EscapeString(pk.Title), html.EscapeString(pk.Description), html.EscapeString(pk.Category), len(pk.Patterns))
		fmt.Fprintf(&b, `<form method="post" action="%s/pattern-directory" class="inline-form" aria-label="Install %s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="install_pack"><input type="hidden" name="pack_slug" value="%s"><button type="submit" class="button button-primary button-small">Install Pack</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(pk.Title), html.EscapeString(csrfToken), html.EscapeString(pk.Slug))
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table></div></div></section>`)

	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-pat-imp-h"><div class="postbox-header"><h2 id="rg-pat-imp-h" class="hndle">Import Pattern Bundle JSON</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/pattern-directory" aria-labelledby="rg-pat-imp-h"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="import_bundle">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<p><label for="rg-pat-bundle-json">Paste <code>rawgo.patterns.v1</code> JSON payload</label></p>`)
	b.WriteString(`<textarea id="rg-pat-bundle-json" name="bundle_json" rows="4" class="large-text code" required spellcheck="false"></textarea>`)
	b.WriteString(`<p><button type="submit" class="button">Import Patterns Bundle</button></p></form></div></section>`)

	fmt.Fprintf(&b, `<p class="description">Registered Categories: <strong>%d</strong> &middot; Active Patterns in Directory: <strong>%d</strong>.</p></div>`, len(cats), len(allPatterns))
	return b.String()
}

// ============================================================================
// 3. `/admin/object-cache` (`Tools -> Object Cache & Transients`)
// ============================================================================

func (p *Panel) serveWPObjectCacheScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "object-cache" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "cache.manage", "tools", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/object-cache"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.FormValue("_intent") {
		case "flush_all":
			p.CacheFlushAll(tid)
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Flushed all Object Cache shards for this site."), http.StatusSeeOther)
			return true
		case "flush_group":
			grp := firstNonEmpty(strings.TrimSpace(r.FormValue("group")), "default")
			ep := p.CacheFlushGroup(tid, grp)
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Invalidated cache group %q (epoch %d).", grp, ep)), http.StatusSeeOther)
			return true
		case "purge_expired_transients":
			n := p.PurgeExpiredTransients(ctx, tid)
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Purged %d expired transient(s).", n)), http.StatusSeeOther)
			return true
		case "set_transient":
			ttlSec, _ := strconv.Atoi(r.FormValue("ttl_seconds"))
			if err := p.SetTransient(ctx, tid, r.FormValue("name"), r.FormValue("value"), time.Duration(max(0, ttlSec))*time.Second); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Saved transient."), http.StatusSeeOther)
			return true
		case "delete_transient":
			p.DeleteTransient(ctx, tid, r.FormValue("name"))
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Deleted transient."), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "tools:object-cache", "Object Cache & Transients", csrfToken, flash, flashErr)
	body := p.renderWPObjectCacheScreenHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPObjectCacheScreenHTML(tid, csrfToken string) string {
	stats := p.ObjectCacheStats(tid)
	transients := p.ListTransients(tid)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v33-objcache">`)
	b.WriteString(`<h1 class="wp-heading-inline">Object Cache &amp; Transients Studio</h1><hr class="wp-header-end">`)
	fmt.Fprintf(&b, `<p class="description">16-shard FNV-1a Object Cache (<code>object-cache.php</code> drop-in) &mdash; Active Keys: <strong>%d</strong> &middot; Hits: <strong>%d</strong> &middot; Misses: <strong>%d</strong> &middot; Hit Ratio: <strong>%.1f%%</strong> &middot; Group Flushes: <strong>%d</strong>.</p>`,
		stats.ActiveEntries, stats.Hits, stats.Misses, stats.HitRatioPct, stats.GroupFlushes)

	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-oc-ops-h"><div class="postbox-header"><h2 id="rg-oc-ops-h" class="hndle">Cache Invalidation Controls</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/object-cache" aria-label="Flush entire object cache"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="flush_all"><p><button type="submit" class="button button-primary">Flush Entire Object Cache</button></p></form>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))

	fmt.Fprintf(&b, `<form method="post" action="%s/object-cache" aria-label="Flush cache group"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="flush_group"><label for="rg-oc-grp">Cache Group</label> <input type="text" id="rg-oc-grp" name="group" class="regular-text code" value="posts" autocorrect="off" autocapitalize="none" spellcheck="false"> <button type="submit" class="button">Flush Group (O(1))</button></form>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`</div></section>`)

	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-tr-list-h"><div class="postbox-header"><h2 id="rg-tr-list-h" class="hndle">Persisted Transients (` + strconv.Itoa(len(transients)) + `)</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/object-cache" aria-labelledby="rg-tr-list-h"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="set_transient">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<label for="rg-tr-name">Transient Key</label> <input type="text" id="rg-tr-name" name="name" class="regular-text code" required autocorrect="off" autocapitalize="none" spellcheck="false"> `)
	b.WriteString(`<label for="rg-tr-val">Value</label> <input type="text" id="rg-tr-val" name="value" class="regular-text" required> `)
	b.WriteString(`<label for="rg-tr-ttl">TTL (s)</label> <input type="number" id="rg-tr-ttl" name="ttl_seconds" class="small-text" value="3600" min="0"> `)
	b.WriteString(`<button type="submit" class="button button-secondary">Save Transient</button></form>`)

	if len(transients) > 0 {
		b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-tr-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-tr-cap" class="screen-reader-text">Stored WordPress transients</caption><thead><tr><th scope="col">Transient</th><th scope="col">Preview</th><th scope="col">Expires</th><th scope="col">Action</th></tr></thead><tbody>`)
		for _, tr := range transients {
			expStr := "Never"
			if tr.ExpiresAt != nil {
				expStr = tr.ExpiresAt.Format("2006-01-02 15:04:05")
				if tr.Expired {
					expStr += " (Expired)"
				}
			}
			fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><code>%s</code></th><td><code>%s</code></td><td>%s</td><td>`,
				html.EscapeString(tr.Name), html.EscapeString(tr.ValuePreview), html.EscapeString(expStr))
			fmt.Fprintf(&b, `<form method="post" action="%s/object-cache" class="inline-form" aria-label="Delete transient %s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_transient"><input type="hidden" name="name" value="%s"><button type="submit" class="button button-small delete">Delete</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(tr.Name), html.EscapeString(csrfToken), html.EscapeString(tr.Name))
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`</tbody></table></div>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/object-cache" aria-label="Purge expired transients"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="purge_expired_transients"><p><button type="submit" class="button">Purge Expired Transients</button></p></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	}
	b.WriteString(`</div></section></div>`)
	return b.String()
}
