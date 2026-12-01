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
// 1. Users -> Edit User (`user-edit.php`) Application Passwords Section
// ============================================================================

func (p *Panel) renderUserApplicationPasswordsSectionHTML(target UserAccount, appPasswords []ApplicationPasswordRecord, newlyMintedSecret, newlyMintedName, csrfToken string) string {
	actionURL := fmt.Sprintf("%s/users/%s/app-passwords", p.prefix, url.PathEscape(target.ID))
	captionID := "rg-app-pw-caption-" + Slugify(target.ID)
	codeID := "rg-new-app-pw-" + Slugify(target.ID)

	var b strings.Builder
	b.WriteString(`<div class="application-passwords" id="application-passwords-section">`)
	b.WriteString(`<h2>Application Passwords</h2>`)
	fmt.Fprintf(&b, `<p>Application passwords allow headless clients and scripts to authenticate as <strong>%s</strong> via HTTP <code>Authorization: Basic</code> on <code>/wp-json/wp/v2/*</code> and <code>%s/api/*</code> without sharing the primary account password.</p>`,
		html.EscapeString(target.Username), html.EscapeString(p.prefix))

	if newlyMintedSecret != "" {
		b.WriteString(`<div class="notice notice-success new-application-password-notice" role="status">`)
		fmt.Fprintf(&b, `<p>New application password for <strong>%s</strong>: <code id="%s" class="rg-app-pw-code">%s</code></p>`,
			html.EscapeString(newlyMintedName), html.EscapeString(codeID), html.EscapeString(newlyMintedSecret))
		b.WriteString(`<p>Save this secret now; it is stored hashed and will not be shown again. `)
		b.WriteString(`<span class="rg-copy-wrap">`)
		fmt.Fprintf(&b, `<button type="button" class="button button-small rg-copy-btn" command="--copy" commandfor="%s">%s <span>Copy password</span></button>`,
			html.EscapeString(codeID), wpMenuSVG("copy"))
		b.WriteString(`<span class="rg-copy-tip" role="status"></span></span></p></div>`)
	}

	fmt.Fprintf(&b, `<form method="post" action="%s" class="create-application-password form-wrap">`, html.EscapeString(actionURL))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="create">`, html.EscapeString(csrfToken))
	b.WriteString(`<div class="form-field"><label for="new_application_password_name">New Application Password Name</label>`)
	b.WriteString(`<input type="text" size="30" id="new_application_password_name" name="new_application_password_name" class="input regular-text" placeholder="e.g., CI Deploy Bot or Mobile Editor" required></div>`)
	b.WriteString(`<button type="submit" class="button button-secondary">Add New Application Password</button></form>`)

	if len(appPasswords) > 0 {
		fmt.Fprintf(&b, `<div tabindex="0" role="region" aria-labelledby="%s" class="rg-responsive-table-wrap">`, html.EscapeString(captionID))
		b.WriteString(`<table class="wp-list-table widefat fixed striped application-passwords-user">`)
		fmt.Fprintf(&b, `<caption id="%s" class="screen-reader-text">Application passwords for %s</caption>`, html.EscapeString(captionID), html.EscapeString(target.Username))
		b.WriteString(`<thead><tr>`)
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
			fmt.Fprintf(&b, `<tr><th scope="row" class="column-primary">%s</th>`, html.EscapeString(ap.Name))
			fmt.Fprintf(&b, `<td data-colname="Created">%s</td>`, html.EscapeString(ap.CreatedAt.Format("2006-01-02")))
			fmt.Fprintf(&b, `<td data-colname="Last Used">%s</td>`, html.EscapeString(lastUsed))
			fmt.Fprintf(&b, `<td data-colname="Last IP">%s</td>`, html.EscapeString(lastIP))
			b.WriteString(`<td data-colname="Revoke">`)
			fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="revoke"><input type="hidden" name="uuid" value="%s"><button type="submit" class="button delete" aria-label="Revoke %s">Revoke</button></form>`,
				html.EscapeString(actionURL), html.EscapeString(csrfToken), html.EscapeString(ap.UUID), html.EscapeString(ap.Name))
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`</tbody></table></div>`)
		fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-revoke-all-app-pw"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="revoke_all"><button type="submit" class="button delete" data-rg-confirm="Revoke all application passwords for %s?">Revoke all application passwords</button></form>`,
			html.EscapeString(actionURL), html.EscapeString(csrfToken), html.EscapeString(target.Username))
	}
	b.WriteString(`</div>`)
	return b.String()
}

// ============================================================================
// 2. Canonical `revision.php` (`/admin/revisions`) & Split/Unified/Autosave Diff UI
// ============================================================================

func (p *Panel) serveCanonicalRevisionsScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, csrfToken, flash, flashErr string) bool {
	if r.Method != http.MethodGet {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	revToken := firstNonEmpty(
		strings.TrimSpace(r.URL.Query().Get("revision")),
		strings.TrimSpace(r.URL.Query().Get("content_id")),
		strings.TrimSpace(r.URL.Query().Get("post_id")),
	)
	if revToken == "" {
		http.NotFound(w, r)
		return true
	}
	ct, item, explicitRev, err := p.ResolveRevisionTargetByID(tid, revToken)
	if err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	reqCap := "edit_posts"
	if ct.Slug == "page" {
		reqCap = "edit_pages"
	}
	if err := p.checkCapability(ctx, pr, "cms.revisions", "cms:"+ct.Slug, reqCap); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}

	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode != "unified" {
		mode = "split"
	}
	isAutosave := r.URL.Query().Get("autosave") == "1"
	var comp RevisionComparison
	if isAutosave && pr != nil {
		comp, _, err = p.CompareContentWithAutosave(tid, ct.Slug, item.ID, pr.ID)
	} else {
		fromNum, _ := strconv.Atoi(r.URL.Query().Get("from"))
		toNum, _ := strconv.Atoi(r.URL.Query().Get("to"))
		if toNum == 0 && explicitRev > 0 {
			toNum = explicitRev
		}
		compareTwo := r.URL.Query().Get("compare_two") == "1" || fromNum > 0
		comp, err = p.CompareContentRevisionPair(tid, ct.Slug, item.ID, fromNum, toNum, compareTwo)
	}
	if err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "cms:"+ct.Slug, "Compare Revisions — "+comp.Item.Title, csrfToken, flash, flashErr)
	lctx.Breadcrumbs = []uiBreadcrumb{
		{Label: "Dashboard", URL: p.prefix},
		{Label: ct.Title, URL: p.prefix + "/cms/" + ct.Slug},
		{Label: comp.Item.Title, URL: fmt.Sprintf("%s/cms/%s/%s", p.prefix, ct.Slug, url.PathEscape(comp.Item.ID))},
		{Label: "Revisions"},
	}
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPRevisionsScreenWithModeHTML(tid, ct, comp, mode, isAutosave, csrfToken)))
	return true
}

func (p *Panel) renderWPRevisionsScreenWithModeHTML(tid string, ct ContentTypeSpec, comp RevisionComparison, mode string, isAutosave bool, csrfToken string) string {
	if mode != "unified" {
		mode = "split"
	}
	cmsBase := p.prefix + "/cms/" + ct.Slug
	editorHref := fmt.Sprintf("%s/%s", cmsBase, url.PathEscape(comp.Item.ID))
	revBase := editorHref + "/revisions"

	var b strings.Builder
	b.WriteString(`<div class="rg-rev-toolbar-row">`)
	splitQuery := fmt.Sprintf("?to=%d&mode=split", comp.ToRev.Revision)
	unifiedQuery := fmt.Sprintf("?to=%d&mode=unified", comp.ToRev.Revision)
	if comp.CompareTwo && comp.FromRev != nil {
		splitQuery += fmt.Sprintf("&from=%d&compare_two=1", comp.FromRev.Revision)
		unifiedQuery += fmt.Sprintf("&from=%d&compare_two=1", comp.FromRev.Revision)
	}
	if isAutosave {
		splitQuery = "?autosave=1&mode=split"
		unifiedQuery = "?autosave=1&mode=unified"
	}
	splitCls, unifiedCls := "button button-small", "button button-small"
	if mode == "split" {
		splitCls += " button-primary"
	} else {
		unifiedCls += " button-primary"
	}
	fmt.Fprintf(&b, `<div class="rg-rev-view-mode" role="group" aria-label="Diff layout mode"><a class="%s" href="%s%s">Side-by-side</a> <a class="%s" href="%s%s">Unified</a></div>`,
		splitCls, html.EscapeString(revBase), html.EscapeString(splitQuery),
		unifiedCls, html.EscapeString(revBase), html.EscapeString(unifiedQuery))
	if isAutosave {
		restoreAction := fmt.Sprintf("%s/%s/autosave/restore", cmsBase, url.PathEscape(comp.Item.ID))
		fmt.Fprintf(&b, `<div class="rg-rev-autosave-cta"><span class="rg-wp-pill">Autosave Preview</span> <form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button button-primary">Restore This Autosave</button></form></div>`,
			html.EscapeString(restoreAction), html.EscapeString(csrfToken))
	}
	b.WriteString(`</div>`)

	if mode == "split" && !isAutosave {
		b.WriteString(p.renderWPRevisionsScreenHTML(tid, ct, comp, csrfToken))
		return b.String()
	}

	// Unified mode (or Autosave diff inspection): accessible responsive table per field
	fmt.Fprintf(&b, `<div id="rg-revisions-app" class="revisions revisions-mode-%s">`, html.EscapeString(mode))
	fmt.Fprintf(&b, `<h1 class="long-header">Compare Revisions of &#8220;<a href="%s">%s</a>&#8221;</h1>`,
		html.EscapeString(editorHref), html.EscapeString(comp.Item.Title))
	fmt.Fprintf(&b, `<p class="rg-return-to-post"><a href="%s">&larr; Go to editor</a></p>`, html.EscapeString(editorHref))

	b.WriteString(`<div class="revisions-diff-frame"><div class="revisions-diff">`)
	if !comp.HasAnyDiff && comp.FromRev != nil {
		b.WriteString(`<div class="notice notice-info inline"><p>These revisions are identical.</p></div>`)
	}
	for idx, fld := range comp.Fields {
		capID := fmt.Sprintf("rg-rev-cap-%d-%s", idx, Slugify(fld.Key))
		fmt.Fprintf(&b, `<div class="rg-rev-field-block"><h3 id="%s">%s</h3>`, html.EscapeString(capID), html.EscapeString(fld.Label))
		fmt.Fprintf(&b, `<div tabindex="0" role="region" aria-labelledby="%s" class="rg-responsive-table-wrap">`, html.EscapeString(capID))
		if mode == "unified" {
			b.WriteString(`<table class="diff diff-unified"><thead><tr><th scope="col">Op</th><th scope="col">Line</th></tr></thead><tbody>`)
			for _, row := range fld.Rows {
				switch {
				case row.LeftOp == "equal" && row.RightOp == "equal":
					fmt.Fprintf(&b, `<tr><td class="diff-marker" data-colname="Op"> </td><td class="diff-context" data-colname="Line"><span class="diff-line-body">%s</span></td></tr>`, row.RightHTML)
				default:
					if row.LeftOp == "delete" {
						fmt.Fprintf(&b, `<tr><td class="diff-marker" data-colname="Op">&minus;</td><td class="diff-deletedline" data-colname="Line"><span class="diff-line-body">%s</span></td></tr>`, row.LeftHTML)
					}
					if row.RightOp == "insert" {
						fmt.Fprintf(&b, `<tr><td class="diff-marker" data-colname="Op">+</td><td class="diff-addedline" data-colname="Line"><span class="diff-line-body">%s</span></td></tr>`, row.RightHTML)
					}
				}
			}
			b.WriteString(`</tbody></table>`)
		} else {
			b.WriteString(`<table class="diff"><thead><tr><th scope="col">Saved Version</th><th scope="col" aria-hidden="true"></th><th scope="col">Autosave Backup</th></tr></thead><tbody>`)
			for _, row := range fld.Rows {
				leftCls, leftSign := "diff-context", " "
				if row.LeftOp == "delete" {
					leftCls, leftSign = "diff-deletedline", "&minus;"
				} else if row.LeftOp == "empty" {
					leftCls, leftSign = "diff-empty", ""
				}
				rightCls, rightSign := "diff-context", " "
				if row.RightOp == "insert" {
					rightCls, rightSign = "diff-addedline", "+"
				} else if row.RightOp == "empty" {
					rightCls, rightSign = "diff-empty", ""
				}
				fmt.Fprintf(&b, `<tr><td class="%s" data-colname="Saved Version"><span class="diff-marker" aria-hidden="true">%s</span><span class="diff-line-body">%s</span></td><td class="diff-divider" aria-hidden="true"></td><td class="%s" data-colname="Autosave Backup"><span class="diff-marker" aria-hidden="true">%s</span><span class="diff-line-body">%s</span></td></tr>`,
					leftCls, leftSign, row.LeftHTML, rightCls, rightSign, row.RightHTML)
			}
			b.WriteString(`</tbody></table>`)
		}
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div></div></div>`)
	return b.String()
}

// ============================================================================
// 3. Self-Hosted Public oEmbed Card (`GET /embed/{slug}` & `?embed=true`)
// ============================================================================

func (p *Panel) servePublicEmbedCardHTTP(
	w http.ResponseWriter,
	r *http.Request,
	tid, siteURL, siteTitle, activeThemeID, themeCSSHref string,
	item ContentItem,
) {
	// Per modern-web-guidance `security` §1.4 & §3.5:
	// Publicly embeddable widget routes intentionally omit `frame-ancestors` and `X-Frame-Options`
	// while enforcing strict `script-src 'self'; style-src 'self'; object-src 'none'; base-uri 'none'` + CORP `cross-origin`.
	w.Header().Del("X-Frame-Options")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

	gen := p.GetGeneralSettings(tid)
	htmlLang := SiteHTMLLangTag(gen.SiteLanguage)
	permalink := p.publicPermalinkForContent(siteURL, item)
	excerpt := strings.TrimSpace(item.Excerpt)
	if excerpt == "" && len(item.Blocks) > 0 {
		excerpt = truncateRunes(item.Blocks[0].Text, 200)
	}
	oembedResp, _, _ := p.BuildSelfHostedOEmbed(r.Context(), tid, siteURL, permalink, 600, 338)

	approvedComments := 0
	p.cms.mu.RLock()
	for _, cm := range p.cms.Comments {
		if cm.ContentID == item.ID && cm.Status == "approved" {
			approvedComments++
		}
	}
	p.cms.mu.RUnlock()

	var doc strings.Builder
	fmt.Fprintf(&doc, `<!DOCTYPE html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">`, html.EscapeString(htmlLang))
	fmt.Fprintf(&doc, `<title>%s &#8212; %s</title>`, html.EscapeString(item.Title), html.EscapeString(siteTitle))
	fmt.Fprintf(&doc, `<link rel="canonical" href="%s">`, html.EscapeString(permalink))
	fmt.Fprintf(&doc, `<link rel="stylesheet" href="%s">`, html.EscapeString(themeCSSHref))
	doc.WriteString(`</head><body class="wp-embed-body"><article class="wp-embed">`)

	if item.FeaturedMediaID != "" && p.media != nil {
		if m, _, err := p.media.Get(r.Context(), tid, item.FeaturedMediaID); err == nil && m.URL != "" {
			fmt.Fprintf(&doc, `<div class="wp-embed-featured-image"><a href="%s" target="_top"><img src="%s" alt="%s" width="%d" height="%d" loading="lazy"></a></div>`,
				html.EscapeString(permalink), html.EscapeString(m.URL), html.EscapeString(firstNonEmpty(m.AltText, item.Title)), max(1, m.Width), max(1, m.Height))
		}
	}

	fmt.Fprintf(&doc, `<p class="wp-embed-heading"><a href="%s" target="_top">%s</a></p>`, html.EscapeString(permalink), html.EscapeString(item.Title))
	if excerpt != "" {
		fmt.Fprintf(&doc, `<div class="wp-embed-excerpt"><p>%s <a class="wp-embed-more" href="%s" target="_top">Continue reading</a></p></div>`,
			html.EscapeString(excerpt), html.EscapeString(permalink))
	}

	doc.WriteString(`<footer class="wp-embed-footer"><div class="wp-embed-site-title">`)
	fmt.Fprintf(&doc, `<a href="%s" target="_top"><span>%s</span></a></div>`,
		html.EscapeString(strings.TrimRight(siteURL, "/")+"/"), html.EscapeString(siteTitle))
	doc.WriteString(`<div class="wp-embed-meta">`)
	if item.CommentStatus != "closed" {
		fmt.Fprintf(&doc, `<a class="wp-embed-comments" href="%s#comments" target="_top">%d Comment(s)</a> `, html.EscapeString(permalink), approvedComments)
	}
	doc.WriteString(`<details class="wp-embed-share"><summary>Share</summary><div class="wp-embed-share-panel">`)
	fmt.Fprintf(&doc, `<label for="wp-embed-url-input">WordPress Embed URL</label><input id="wp-embed-url-input" type="text" readonly value="%s">`, html.EscapeString(permalink))
	fmt.Fprintf(&doc, `<label for="wp-embed-html-input">HTML Embed</label><textarea id="wp-embed-html-input" rows="3" readonly>%s</textarea>`, html.EscapeString(oembedResp.HTML))
	doc.WriteString(`</div></details></div></footer></article></body></html>`)

	writeHTML(w, http.StatusOK, doc.String())
}
