package admin

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V36 Strict-CSP Admin UI & HTTP Handlers (`0` inline styles, `0` inline JS)
// 1. `/admin/discussion-mentions` (`Comments -> Mentions & XML-RPC`)
// 2. `/admin/starter-content` (`Appearance -> Starter Content & Changesets`)
// ============================================================================

func (p *Panel) serveWPDiscussionMentionsScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "discussion-mentions" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "comments.moderate", "comments", "moderate_comments"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/discussion-mentions"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.FormValue("_intent") {
		case "save_mention_policy":
			pol := MentionAndXMLRPCPolicy{
				DisableXMLRPCAll:        r.FormValue("disable_xmlrpc_all") == "true",
				EnableXMLRPCPublishing:  r.FormValue("enable_xmlrpc_publishing") == "true",
				AllowPingbacks:          r.FormValue("allow_pingbacks") == "true",
				EnableWebmentions:       r.FormValue("enable_webmentions") == "true",
				RequireSourceLinkVerify: r.FormValue("require_source_link_verify") == "true",
			}
			if _, err := p.SaveMentionAndXMLRPCPolicy(ctx, pr, pol); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Saved XML-RPC & W3C Webmention security policy."), http.StatusSeeOther)
			return true

		case "moderate_mention":
			cid := strings.TrimSpace(r.FormValue("comment_id"))
			act := strings.TrimSpace(r.FormValue("action"))
			if act == "delete" {
				if err := p.DeleteComment(ctx, pr, cid, true); err != nil {
					http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, target+"?flash="+url.QueryEscape("Deleted mention."), http.StatusSeeOther)
				return true
			}
			if _, err := p.ModerateComment(ctx, pr, cid, act); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Updated mention status."), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "comments:mentions", "Mentions, Pingbacks & XML-RPC", csrfToken, flash, flashErr)
	body := p.renderWPDiscussionMentionsHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPDiscussionMentionsHTML(tid, csrfToken string) string {
	pol := p.GetMentionAndXMLRPCPolicy(tid)
	mentions := p.ListInboundMentions(tid)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v36-mentions">`)
	b.WriteString(`<h1 class="wp-heading-inline">Mentions, W3C Webmention &amp; XML-RPC Security Gate</h1> `)
	fmt.Fprintf(&b, `<a href="%s/comments" class="page-title-action">All Comments</a> `, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a href="%s/comment-spam-shield" class="page-title-action">Spam Shield</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))
	b.WriteString(`<p class="description">Configure disabled-by-default XML-RPC legacy publishing, permanent <code>system.multicall</code> brute-force protection, and SSRF-guarded W3C Webmentions (<code>/wp-json/webmention/1.0/endpoint</code>).</p>`)

	// Section 1: Security Gates (`child-state-based-styling` with `:has(.rg-v36-gate-toggle:checked)` + `@supports not selector(:has(*))` fallback)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v36-gates-h"><div class="postbox-header"><h2 id="rg-v36-gates-h" class="hndle">Protocol &amp; SSRF Security Gates</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/discussion-mentions"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_mention_policy">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))

	b.WriteString(`<div class="rg-v36-gate-grid">`)
	renderGateCard := func(id, name, title, desc string, checked bool) {
		chk := ""
		activeFallback := ""
		if checked {
			chk = " checked"
			activeFallback = " is-active"
		}
		fmt.Fprintf(&b, `<div class="rg-v36-gate-card%s"><label for="%s" class="rg-v36-gate-label"><input type="checkbox" id="%s" name="%s" value="true" class="rg-v36-gate-toggle"%s> <strong>%s</strong></label><p class="description">%s</p></div>`,
			activeFallback, html.EscapeString(id), html.EscapeString(id), html.EscapeString(name), chk, html.EscapeString(title), html.EscapeString(desc))
	}

	renderGateCard("rg-v36-enable-wm", "enable_webmentions", "Enable W3C Webmention Endpoint",
		"Exposes /wp-json/webmention/1.0/endpoint and Link: rel=\"webmention\" headers with loopback/private/IMDS SSRF blocking.", pol.EnableWebmentions)
	renderGateCard("rg-v36-verify-wm", "require_source_link_verify", "Require Live Source Backlink Verification",
		"Fetches external source HTML (capped to 256 KiB, private-IP dial blocked) and verifies a backlink to the target post.", pol.RequireSourceLinkVerify)
	renderGateCard("rg-v36-allow-pb", "allow_pingbacks", "Allow XML-RPC Pingbacks (pingback.ping)",
		"Accepts SSRF-checked incoming pingback.ping notifications on posts with open ping_status.", pol.AllowPingbacks)
	renderGateCard("rg-v36-enable-xmlrpc-pub", "enable_xmlrpc_publishing", "Enable Legacy XML-RPC Publishing (App Passwords Only)",
		"Disabled by default. When enabled, permits wp.newPost/editPost/getPosts authenticated strictly via scoped Application Passwords; system.multicall remains permanently blocked.", pol.EnableXMLRPCPublishing)
	renderGateCard("rg-v36-disable-xmlrpc-all", "disable_xmlrpc_all", "Hard-Disable Entire /xmlrpc.php Endpoint",
		"Rejects every /xmlrpc.php call (including pingback.ping and system.listMethods) with XML-RPC fault 405.", pol.DisableXMLRPCAll)

	b.WriteString(`</div><p class="submit"><button type="submit" class="button button-primary">Save Security Gate Policy</button></p></form></div></section>`)

	// Section 2: Inbound Webmentions, Pingbacks & Trackbacks Queue
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v36-list-h"><div class="postbox-header"><h2 id="rg-v36-list-h" class="hndle">Inbound Webmentions, Pingbacks &amp; Trackbacks (` + strconv.Itoa(len(mentions)) + `)</h2></div><div class="inside">`)
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-v36-mnt-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-v36-mnt-cap" class="screen-reader-text">Inbound webmentions, pingbacks, and trackbacks</caption><thead><tr><th scope="col">Source</th><th scope="col">Target Post</th><th scope="col">Excerpt</th><th scope="col">Status</th><th scope="col">Actions</th></tr></thead><tbody>`)
	if len(mentions) == 0 {
		b.WriteString(`<tr><td colspan="5">No inbound Webmentions, Pingbacks, or Trackbacks recorded yet.</td></tr>`)
	}
	for _, cm := range mentions {
		fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><strong>%s</strong><br><code>%s</code></th><td>%s</td><td>%s</td><td><span class="badge">%s</span></td><td>`,
			html.EscapeString(cm.AuthorName), html.EscapeString(cm.AuthorURL), html.EscapeString(firstNonEmpty(cm.ContentTitle, cm.ContentID)), html.EscapeString(cm.Body), html.EscapeString(cm.Status))
		fmt.Fprintf(&b, `<form method="post" action="%s/discussion-mentions" class="rg-inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="moderate_mention"><input type="hidden" name="comment_id" value="%s">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(cm.ID))
		if cm.Status != "approved" {
			b.WriteString(`<button type="submit" name="action" value="approve" class="button button-small">Approve</button> `)
		}
		b.WriteString(`<button type="submit" name="action" value="delete" class="button button-small button-link-delete">Delete</button></form></td></tr>`)
	}
	b.WriteString(`</tbody></table></div></div></section></div>`)
	return b.String()
}

// ============================================================================
// 2. `/admin/starter-content` (`Appearance -> Starter Content & Changesets`)
// ============================================================================

func (p *Panel) serveWPStarterContentScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "starter-content" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "appearance.starter_content", "appearance", "edit_theme_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/starter-content"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.FormValue("_intent") {
		case "apply_starter_pack":
			packSlug := r.FormValue("pack_slug")
			dry := r.FormValue("dry_run") == "true"
			rep, err := p.ApplyStarterContentPack(ctx, pr, packSlug, dry)
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			msg := fmt.Sprintf("Applied Starter Content pack '%s' (+%d pages, +%d posts, %d skipped).", rep.PackSlug, rep.PagesCreated, rep.PostsCreated, rep.SkippedExists)
			if dry {
				msg = fmt.Sprintf("Dry-run preview for '%s': would create %d pages and %d posts (%d existing skipped).", rep.PackSlug, rep.PagesCreated, rep.PostsCreated, rep.SkippedExists)
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
			return true

		case "create_changeset":
			status := strings.TrimSpace(r.FormValue("status"))
			var pubAt *time.Time
			if rawAt := strings.TrimSpace(r.FormValue("publish_at")); rawAt != "" {
				if parsed, err := parseFlexibleTime(rawAt); err == nil {
					pubAt = &parsed
				}
			}
			saved, err := p.SaveCustomizerChangesetUUID(ctx, pr, CustomizerChangesetUUIDRecord{
				Title:                     r.FormValue("title"),
				Status:                    status,
				PublishAt:                 pubAt,
				AllowUnauthenticatedShare: r.FormValue("allow_share") == "true",
				SiteTitle:                 strings.TrimSpace(r.FormValue("site_title")),
				Tagline:                   strings.TrimSpace(r.FormValue("tagline")),
				BackgroundColor:           strings.TrimSpace(r.FormValue("background_color")),
				TextColor:                 strings.TrimSpace(r.FormValue("text_color")),
				PrimaryColor:              strings.TrimSpace(r.FormValue("primary_color")),
			})
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Saved Customizer changeset UUID "+saved.UUID+"."), http.StatusSeeOther)
			return true

		case "publish_changeset":
			uuid := strings.TrimSpace(r.FormValue("uuid"))
			if _, err := p.PublishCustomizerChangesetUUID(ctx, pr, uuid); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Published Customizer changeset "+uuid+"."), http.StatusSeeOther)
			return true
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "appearance:starter-content", "Starter Content & Changesets", csrfToken, flash, flashErr)
	body := p.renderWPStarterContentHTML(tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPStarterContentHTML(tid, csrfToken string) string {
	packs := DefaultStarterContentPacks()
	changesets := p.ListCustomizerChangesetUUIDs(tid)
	active := p.ActiveThemeForTenant(tid)
	variations := p.ListThemeStyleVariations(tid, active.ID)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v36-starter">`)
	b.WriteString(`<h1 class="wp-heading-inline">Starter Content Packs, Style Variations &amp; Customizer Changesets</h1> `)
	fmt.Fprintf(&b, `<a href="%s/customize" class="page-title-action">Live Customizer</a> `, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a href="%s/global-styles" class="page-title-action">Global Styles (%d variations)</a><hr class="wp-header-end">`, html.EscapeString(p.prefix), len(variations))

	// Section 1: Starter Content Choice Cards (`card`: `<label class="rg-v36-choice-card">` with direct `<input type="radio">`, `:has(> :checked)` border-color only)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v36-packs-h"><div class="postbox-header"><h2 id="rg-v36-packs-h" class="hndle">Seed Turnkey Starter Content</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/starter-content"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="apply_starter_pack">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<fieldset class="rg-v36-choice-fieldset"><legend class="screen-reader-text">Choose a Starter Content pack</legend><div class="rg-v36-choice-grid">`)
	for i, pk := range packs {
		chk := ""
		if i == 0 {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<label class="rg-v36-choice-card"><input type="radio" name="pack_slug" value="%s"%s><div class="rg-v36-choice-content"><strong>%s</strong><p class="description">%s</p><span class="badge">Palette: %s</span></div></label>`,
			html.EscapeString(pk.Slug), chk, html.EscapeString(pk.Title), html.EscapeString(pk.Description), html.EscapeString(pk.PaletteSlug))
	}
	b.WriteString(`</div></fieldset>`)
	b.WriteString(`<p><label><input type="checkbox" name="dry_run" value="true"> Dry-run preview only (do not write pages, posts, or menus)</label></p>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Apply Selected Starter Content Pack</button></p></form></div></section>`)

	// Section 2: Create Customizer Changeset UUID Snapshot
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v36-csnew-h"><div class="postbox-header"><h2 id="rg-v36-csnew-h" class="hndle">Create Shareable / Scheduled Customizer Changeset UUID</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/starter-content"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="create_changeset">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-v35-probe-grid">`)
	b.WriteString(`<div><label for="rg-v36-cs-title">Snapshot Title</label><input type="text" id="rg-v36-cs-title" name="title" class="regular-text" placeholder="e.g. Autumn Redesign Preview"></div>`)
	b.WriteString(`<div><label for="rg-v36-cs-stitle">Preview Site Title</label><input type="text" id="rg-v36-cs-stitle" name="site_title" class="regular-text" placeholder="Optional override"></div>`)
	b.WriteString(`<div><label for="rg-v36-cs-tag">Preview Tagline</label><input type="text" id="rg-v36-cs-tag" name="tagline" class="regular-text" placeholder="Optional override"></div>`)
	b.WriteString(`<div><label for="rg-v36-cs-primary">Primary Accent Color</label><input type="text" id="rg-v36-cs-primary" name="primary_color" class="regular-text code" placeholder="#9a3412"></div>`)
	b.WriteString(`<div><label for="rg-v36-cs-status">Lifecycle Status</label><select id="rg-v36-cs-status" name="status"><option value="draft">Draft Preview</option><option value="future">Scheduled (future)</option><option value="publish">Publish Immediately</option></select></div>`)
	b.WriteString(`<div><label for="rg-v36-cs-pubat">Schedule Publish (UTC)</label><input type="datetime-local" id="rg-v36-cs-pubat" name="publish_at" class="regular-text"></div>`)
	b.WriteString(`</div>`)
	b.WriteString(`<p><label><input type="checkbox" name="allow_share" value="true" checked> Generate signed shareable preview URL (<code>?customize_changeset_uuid=...&amp;cs_sig=...</code>)</label></p>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-secondary">Save Changeset UUID</button></p></form></div></section>`)

	// Section 3: Saved Changeset Content Cards (`card`: `<article class="rg-v36-changeset-card">` with direct `<header>`, `<div>`, `<footer>` children)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v36-cslist-h"><div class="postbox-header"><h2 id="rg-v36-cslist-h" class="hndle">Saved Changeset UUID Snapshots (` + strconv.Itoa(len(changesets)) + `)</h2></div><div class="inside">`)
	if len(changesets) == 0 {
		b.WriteString(`<p class="description">No Customizer changeset UUID snapshots saved yet.</p>`)
	} else {
		b.WriteString(`<div class="rg-v36-changeset-grid">`)
		for _, cs := range changesets {
			sig := p.IssueChangesetShareToken(tid, cs.UUID)
			previewHref := fmt.Sprintf("/?customize_changeset_uuid=%s&cs_sig=%s", url.QueryEscape(cs.UUID), url.QueryEscape(sig))
			b.WriteString(`<article class="rg-v36-changeset-card">`)
			fmt.Fprintf(&b, `<header><h3>%s</h3> <span class="badge">%s</span></header>`, html.EscapeString(cs.Title), html.EscapeString(cs.Status))
			fmt.Fprintf(&b, `<div><p><code>%s</code></p><p class="description">Site Title: %s &middot; Accent: %s</p></div>`,
				html.EscapeString(cs.UUID), html.EscapeString(firstNonEmpty(cs.SiteTitle, "(unchanged)")), html.EscapeString(firstNonEmpty(cs.PrimaryColor, "(unchanged)")))
			b.WriteString(`<footer>`)
			fmt.Fprintf(&b, `<a href="%s" class="button button-small">Open Live Preview</a> `, html.EscapeString(previewHref))
			if cs.Status != "publish" {
				fmt.Fprintf(&b, `<form method="post" action="%s/starter-content" class="rg-inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="publish_changeset"><input type="hidden" name="uuid" value="%s"><button type="submit" class="button button-small button-primary">Publish Now</button></form>`,
					html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(cs.UUID))
			}
			b.WriteString(`</footer></article>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div></section></div>`)
	return b.String()
}
