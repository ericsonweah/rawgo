package admin

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// ============================================================================
// V39 Strict-CSP Admin Screens (`0` inline styles, `0` inline JS)
//   - Appearance -> Block Hooks (`/admin/block-hooks`)
//   - Network -> Search & Replace (`/admin/network-search-replace`)
// ============================================================================

func (p *Panel) serveWPBlockHooksScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "block-hooks" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "site_editor.template.save", "themes", "edit_theme_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/block-hooks"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		redirect := func(msg string, err error) {
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
		}
		switch r.FormValue("_intent") {
		case "register_block_hook":
			saved, err := p.SavePersistedBlockTypeHook(ctx, pr, BlockHookSpec{
				ID:          r.FormValue("hook_id"),
				BlockType:   r.FormValue("hooked_block"),
				AnchorBlock: r.FormValue("anchor_block"),
				Position:    r.FormValue("position"),
				Contexts:    r.Form["contexts"],
				Block: ContentBlock{
					Text: strings.TrimSpace(r.FormValue("block_text")),
					URL:  strings.TrimSpace(r.FormValue("block_url")),
				},
			})
			redirect(fmt.Sprintf("Hooked %s %s %s.", saved.BlockType, strings.ReplaceAll(saved.Position, "_", " "), saved.AnchorBlock), err)
		case "delete_block_hook":
			redirect("Deleted block hook.", p.DeletePersistedBlockTypeHook(ctx, pr, r.FormValue("hook_id")))
		case "toggle_hook_ignore":
			ignored := r.FormValue("ignored") == "1"
			err := p.SetBlockHookIgnored(ctx, pr, r.FormValue("target_key"), r.FormValue("hook_ref"), ignored)
			msg := "Hooked block restored on " + r.FormValue("target_key") + "."
			if ignored {
				msg = "Hooked block ignored on " + r.FormValue("target_key") + " (ignoredHookedBlocks)."
			}
			redirect(msg, err)
		case "materialize_content":
			_, n, err := p.MaterializeBlockTypeHooksIntoContent(ctx, pr, r.FormValue("content_type"), r.FormValue("content_id"))
			redirect(fmt.Sprintf("Materialized %d hooked block(s) into the post content.", n), err)
		default:
			redirect("", errors.New("unknown block hooks action"))
		}
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "appearance:block-hooks", "Block Hooks", csrfToken, flash, flashErr)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPBlockHooksHTML(tid, csrfToken)))
	return true
}

func (p *Panel) renderWPBlockHooksHTML(tid, csrfToken string) string {
	hooks := p.ListBlockTypeHooks(tid)
	byAnchor := make(map[string][]BlockHookSpec)
	var anchors []string
	for _, h := range hooks {
		if _, ok := byAnchor[h.AnchorBlock]; !ok {
			anchors = append(anchors, h.AnchorBlock)
		}
		byAnchor[h.AnchorBlock] = append(byAnchor[h.AnchorBlock], h)
	}
	var blockNames []string
	for _, bt := range p.ListRegisteredWPBlockTypes(tid, "", "") {
		if n, _ := bt["name"].(string); n != "" {
			blockNames = append(blockNames, n)
		}
	}
	slices.Sort(blockNames)
	esc := html.EscapeString
	action := esc(p.prefix + "/block-hooks")

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v39-block-hooks">`)
	b.WriteString(`<h1 class="wp-heading-inline">Block Hooks</h1> `)
	fmt.Fprintf(&b, `<a href="%s/block-registry" class="page-title-action">Block Registry</a> <a href="%s/global-styles" class="page-title-action">Region Hooks</a><hr class="wp-header-end">`, esc(p.prefix), esc(p.prefix))
	b.WriteString(`<p class="description">Automatically insert blocks before or after an <strong>anchor block type</strong>, or as the first/last child of a template part, synced pattern or post content &mdash; parity with WordPress <code>blockHooks</code>, <code>hooked_block_types</code> and <code>ignoredHookedBlocks</code>.</p>`)

	b.WriteString(`<datalist id="rg-v39-block-names">`)
	for _, n := range blockNames {
		fmt.Fprintf(&b, `<option value="%s"></option>`, esc(n))
	}
	b.WriteString(`</datalist>`)

	// Section 1: Anchor accordion (`accordion` guide: adjacent <details>, no headings in <summary>, Expand/Collapse all).
	b.WriteString(`<section class="accordion rg-v39-accordion" id="rg-v39-hooks-accordion" aria-labelledby="rg-v39-anchors-h">`)
	fmt.Fprintf(&b, `<h2 id="rg-v39-anchors-h">Anchor Blocks (%d hooks)</h2>`, len(hooks))
	if len(anchors) == 0 {
		b.WriteString(`<p class="description">No block-type hooks yet. Register one below or call <code>Panel.RegisterBlockHook</code> with <code>AnchorBlock</code>.</p>`)
	} else {
		b.WriteString(`<button type="button" class="button" commandfor="rg-v39-hooks-accordion" command="--toggle-all" aria-expanded="false"><span class="rg-acc-expand">Expand all</span><span class="rg-acc-collapse">Collapse all</span></button>`)
	}
	for _, anchor := range anchors {
		list := byAnchor[anchor]
		fmt.Fprintf(&b, `<details><summary><code>%s</code> &mdash; %d hooked block(s)</summary><div class="rg-v39-detail-body">`, esc(anchor), len(list))
		b.WriteString(`<table class="widefat striped rg-v39-hooks-table"><thead><tr><th scope="col">Hooked block</th><th scope="col">Position</th><th scope="col">Contexts</th><th scope="col">Source</th><th scope="col">Actions</th></tr></thead><tbody>`)
		for _, h := range list {
			ctxs := h.Contexts
			if len(ctxs) == 0 {
				ctxs = defaultBlockHookContexts
			}
			fmt.Fprintf(&b, `<tr><th scope="row"><code>%s</code><br><span class="description">%s</span></th><td><code>%s</code></td><td>%s</td><td>%s</td><td>`,
				esc(CanonicalWPBlockName(h.BlockType)), esc(h.ID), esc(wpBlockHookPositionJSON(h.Position)), esc(strings.Join(ctxs, ", ")), esc(firstNonEmpty(h.Source, "code")))
			if h.Source == "operator" {
				fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-v39-inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_block_hook"><input type="hidden" name="hook_id" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form>`,
					action, esc(csrfToken), esc(h.ID))
			} else {
				b.WriteString(`<span class="description">Registered in code</span>`)
			}
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`</tbody></table></div></details>`)
	}
	b.WriteString(`</section>`)

	// Section 2: Register an operator hook.
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v39-reg-h"><div class="postbox-header"><h2 id="rg-v39-reg-h" class="hndle">Hook a Block</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="register_block_hook"><div class="rg-v37-form-grid">`, action, esc(csrfToken))
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-hooked">Hooked block</label><span id="rg-v39-hooked-hint" class="rg-v37-field-hint">Block type to insert, e.g. core/paragraph or core/callout.</span><input type="text" id="rg-v39-hooked" name="hooked_block" list="rg-v39-block-names" required pattern="[a-z0-9_-]+(/[a-z0-9_-]+)?" aria-invalid="false" aria-describedby="rg-v39-hooked-hint" data-error="rg-v39-hooked-err"><div id="rg-v39-hooked-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Enter a block name such as core/paragraph.</div></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-anchor">Anchor block</label><span id="rg-v39-anchor-hint" class="rg-v37-field-hint">Existing block type to attach to, e.g. core/heading or core/post-content.</span><input type="text" id="rg-v39-anchor" name="anchor_block" list="rg-v39-block-names" required pattern="[a-z0-9_-]+(/[a-z0-9_-]+)?" aria-invalid="false" aria-describedby="rg-v39-anchor-hint" data-error="rg-v39-anchor-err"><div id="rg-v39-anchor-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Enter an anchor block name such as core/heading.</div></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-pos">Position</label><span id="rg-v39-pos-hint" class="rg-v37-field-hint">First/last child apply to containers (template part, pattern, post content).</span><select id="rg-v39-pos" name="position" aria-describedby="rg-v39-pos-hint"><option value="after">after</option><option value="before">before</option><option value="first_child">firstChild</option><option value="last_child">lastChild</option></select></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-hook-id">Hook ID (optional)</label><span id="rg-v39-hook-id-hint" class="rg-v37-field-hint">Defaults to hooked-position-anchor.</span><input type="text" id="rg-v39-hook-id" name="hook_id" pattern="[a-z0-9_-]*" aria-describedby="rg-v39-hook-id-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-text">Default content</label><span id="rg-v39-text-hint" class="rg-v37-field-hint">Text/label rendered by the hooked block.</span><input type="text" id="rg-v39-text" name="block_text" aria-describedby="rg-v39-text-hint"></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-url">Default URL (optional)</label><span id="rg-v39-url-hint" class="rg-v37-field-hint">For button or image hooked blocks.</span><input type="url" id="rg-v39-url" name="block_url" aria-describedby="rg-v39-url-hint"></div>`)
	b.WriteString(`</div><fieldset class="rg-v39-contexts"><legend>Apply in</legend>`)
	for _, c := range []struct{ v, l string }{{"template", "Templates"}, {"template_part", "Template parts"}, {"pattern", "Synced patterns"}, {"navigation", "Navigation"}, {"post_content", "Post content (opt-in)"}} {
		checked := ""
		if slices.Contains(defaultBlockHookContexts, c.v) {
			checked = " checked"
		}
		fmt.Fprintf(&b, `<label><input type="checkbox" name="contexts" value="%s"%s> %s</label> `, c.v, checked, c.l)
	}
	b.WriteString(`</fieldset><p class="submit"><button type="submit" class="button button-primary">Save Block Hook</button></p></form></div></section>`)

	// Section 3: ignoredHookedBlocks per target + materialize.
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v39-ign-h"><div class="postbox-header"><h2 id="rg-v39-ign-h" class="hndle">Ignore or Materialize per Target</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="toggle_hook_ignore"><div class="rg-v37-form-grid">`, action, esc(csrfToken))
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-target">Target</label><span id="rg-v39-target-hint" class="rg-v37-field-hint">template:single, template_part:header, pattern:&lt;slug&gt; or post:&lt;id&gt;.</span><input type="text" id="rg-v39-target" name="target_key" required pattern="(template|template_part|pattern|post|navigation):[A-Za-z0-9_-]+" aria-invalid="false" aria-describedby="rg-v39-target-hint" data-error="rg-v39-target-err"><div id="rg-v39-target-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Use kind:slug, for example pattern:newsletter.</div></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-ref">Hook</label><select id="rg-v39-ref" name="hook_ref">`)
	for _, h := range hooks {
		fmt.Fprintf(&b, `<option value="%s">%s (%s %s)</option>`, esc(h.ID), esc(h.ID), esc(wpBlockHookPositionJSON(h.Position)), esc(h.AnchorBlock))
	}
	b.WriteString(`</select></div></div><fieldset class="rg-v39-contexts"><legend>State</legend><label><input type="radio" name="ignored" value="1" checked> Ignore here</label> <label><input type="radio" name="ignored" value="0"> Restore</label></fieldset><p class="submit"><button type="submit" class="button">Update Target</button></p></form>`)
	fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="materialize_content"><div class="rg-v37-form-grid">`, action, esc(csrfToken))
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-mat-type">Content type</label><select id="rg-v39-mat-type" name="content_type">`)
	for _, ct := range p.ContentTypes() {
		fmt.Fprintf(&b, `<option value="%s">%s</option>`, esc(ct.Slug), esc(ct.Title))
	}
	b.WriteString(`</select></div><div class="rg-v37-field"><label for="rg-v39-mat-id">Content ID</label><span id="rg-v39-mat-id-hint" class="rg-v37-field-hint">Writes post-content hooks into the stored blocks and marks anchors with ignoredHookedBlocks (editor-save parity).</span><input type="text" id="rg-v39-mat-id" name="content_id" required aria-describedby="rg-v39-mat-id-hint"></div></div><p class="submit"><button type="submit" class="button">Materialize Hooks</button></p></form></div></section>`)
	b.WriteString(`</div>`)
	return b.String()
}

func (p *Panel) serveWPNetworkSearchReplaceScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "network-search-replace" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	target := p.prefix + "/network-search-replace"
	var report *NetworkSearchReplaceReport
	var opts NetworkSearchReplaceOptions
	runErr := ""

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		intent := r.FormValue("_intent")
		if intent == "syndicate" {
			res, err := p.SyndicateContentToSites(ctx, pr, r.FormValue("source_site"), r.FormValue("content_type"), r.FormValue("content_id"), r.Form["target_sites"], ContentStatus(r.FormValue("status")))
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			} else {
				http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Syndicated to %d site(s) with canonical URLs.", len(res))), http.StatusSeeOther)
			}
			return true
		}
		opts = NetworkSearchReplaceOptions{
			Old:               r.FormValue("search"),
			New:               r.FormValue("replace"),
			Regex:             r.FormValue("regex") == "1",
			RegexFlags:        strings.TrimSpace(r.FormValue("regex_flags")),
			Network:           r.FormValue("scope") == "network",
			Tables:            r.Form["tables"],
			SkipColumns:       splitCLIList(r.FormValue("skip_columns")),
			ReportChangedOnly: r.FormValue("report_changed_only") == "1",
		}
		if !opts.Network {
			opts.Sites = r.Form["sites"]
			if len(opts.Sites) == 0 {
				opts.Sites = []string{"root"}
			}
		}
		switch intent {
		case "live_run":
			rep, err := p.SearchReplaceNetwork(ctx, pr, opts)
			if err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			} else {
				http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Made %d replacements across %d rows on %d site(s).", rep.TotalReplacements, rep.TotalRowsAffected, len(rep.Sites))), http.StatusSeeOther)
			}
			return true
		default:
			opts.DryRun = true
			rep, err := p.SearchReplaceNetwork(ctx, pr, opts)
			if err != nil {
				runErr = err.Error()
			} else {
				report = &rep
			}
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "network:search-replace", "Network Search & Replace", csrfToken, flash, firstNonEmpty(runErr, flashErr))
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPNetworkSearchReplaceHTML(csrfToken, opts, report)))
	return true
}

func writeV39Snippet(b *strings.Builder, label, kind, text string, ranges [][2]int, clippedStart, clippedEnd bool) {
	esc := html.EscapeString
	parts := make([]string, 0, len(ranges))
	for _, rg := range ranges {
		parts = append(parts, strconv.Itoa(rg[0])+"-"+strconv.Itoa(rg[1]))
	}
	fmt.Fprintf(b, `<p class="rg-v39-sr-line"><span class="rg-v39-sr-label">%s</span> `, esc(label))
	if clippedStart {
		b.WriteString(`<span aria-hidden="true">&hellip;</span>`)
	}
	fmt.Fprintf(b, `<span class="rg-v39-sr-snippet" data-rg-sr-kind="%s" data-rg-sr-ranges="%s">%s</span>`, esc(kind), esc(strings.Join(parts, ",")), esc(text))
	if clippedEnd {
		b.WriteString(`<span aria-hidden="true">&hellip;</span>`)
	}
	b.WriteString(`</p>`)
}

func (p *Panel) renderWPNetworkSearchReplaceHTML(csrfToken string, opts NetworkSearchReplaceOptions, report *NetworkSearchReplaceReport) string {
	esc := html.EscapeString
	action := esc(p.prefix + "/network-search-replace")
	sites := append([]NetworkSite{p.mainNetworkSite()}, p.ListNetworkSites()...)
	selectedTables := opts.Tables
	if len(selectedTables) == 0 {
		selectedTables = SearchReplaceTables
	}

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v39-network-sr">`)
	b.WriteString(`<h1 class="wp-heading-inline">Network Search &amp; Replace</h1> `)
	fmt.Fprintf(&b, `<a href="%s/tools/search-replace" class="page-title-action">Single-Site Tool</a> <a href="%s/network-domains" class="page-title-action">Network Domains</a><hr class="wp-header-end">`, esc(p.prefix), esc(p.prefix))
	b.WriteString(`<p class="description">WP-CLI <code>wp search-replace --network</code> parity across posts, synced patterns, post meta, terms, comments and options. Values are rewritten structurally (block fields, nested meta, JSON-in-string), and every run starts as a dry run.</p>`)

	// Form
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v39-sr-form-h"><div class="postbox-header"><h2 id="rg-v39-sr-form-h" class="hndle">Dry Run</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="dry_run"><div class="rg-v37-form-grid">`, action, esc(csrfToken))
	fmt.Fprintf(&b, `<div class="rg-v37-field"><label for="rg-v39-sr-search">Search for</label><span id="rg-v39-sr-search-hint" class="rg-v37-field-hint">Literal text, or a Go RE2 pattern when regex is enabled.</span><input type="text" id="rg-v39-sr-search" name="search" required value="%s" aria-invalid="false" aria-describedby="rg-v39-sr-search-hint" data-error="rg-v39-sr-search-err"><div id="rg-v39-sr-search-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Enter the text to search for.</div></div>`, esc(opts.Old))
	fmt.Fprintf(&b, `<div class="rg-v37-field"><label for="rg-v39-sr-replace">Replace with</label><span id="rg-v39-sr-replace-hint" class="rg-v37-field-hint">Regex mode supports $1 / \1 backreferences.</span><input type="text" id="rg-v39-sr-replace" name="replace" value="%s" aria-describedby="rg-v39-sr-replace-hint"></div>`, esc(opts.New))
	fmt.Fprintf(&b, `<div class="rg-v37-field"><label for="rg-v39-sr-flags">Regex flags</label><span id="rg-v39-sr-flags-hint" class="rg-v37-field-hint">Any of i, m, s, U.</span><input type="text" id="rg-v39-sr-flags" name="regex_flags" pattern="[imsU]*" value="%s" aria-invalid="false" aria-describedby="rg-v39-sr-flags-hint" data-error="rg-v39-sr-flags-err"><div id="rg-v39-sr-flags-err" class="rg-v37-error-msg"><span role="img" aria-label="Error">!</span> Only i, m, s and U are supported.</div></div>`, esc(opts.RegexFlags))
	fmt.Fprintf(&b, `<div class="rg-v37-field"><label for="rg-v39-sr-skip">Skip columns</label><span id="rg-v39-sr-skip-hint" class="rg-v37-field-hint">Comma-separated, e.g. guid, post_excerpt, meta_value.</span><input type="text" id="rg-v39-sr-skip" name="skip_columns" value="%s" aria-describedby="rg-v39-sr-skip-hint"></div>`, esc(strings.Join(opts.SkipColumns, ", ")))
	b.WriteString(`</div>`)
	regexChecked, changedChecked := "", ""
	if opts.Regex {
		regexChecked = " checked"
	}
	if opts.ReportChangedOnly {
		changedChecked = " checked"
	}
	fmt.Fprintf(&b, `<p><label><input type="checkbox" name="regex" value="1"%s> Treat search as a regular expression (<code>--regex</code>)</label> <label><input type="checkbox" name="report_changed_only" value="1"%s> Report changed rows only</label></p>`, regexChecked, changedChecked)
	netChecked, sitesChecked := " checked", ""
	if !opts.Network && len(opts.Sites) > 0 {
		netChecked, sitesChecked = "", " checked"
	}
	fmt.Fprintf(&b, `<fieldset class="rg-v39-contexts"><legend>Scope</legend><label><input type="radio" name="scope" value="network"%s> Entire network (<code>--network</code>)</label> <label><input type="radio" name="scope" value="sites"%s> Selected sites (<code>--url</code>):</label> `, netChecked, sitesChecked)
	for _, s := range sites {
		if s.Deleted {
			continue
		}
		ref := firstNonEmpty(s.Slug, "root")
		checked := ""
		if slices.Contains(opts.Sites, ref) {
			checked = " checked"
		}
		fmt.Fprintf(&b, `<label><input type="checkbox" name="sites" value="%s"%s> %s</label> `, esc(ref), checked, esc(firstNonEmpty(s.Title, ref)))
	}
	b.WriteString(`</fieldset><fieldset class="rg-v39-contexts"><legend>Tables</legend>`)
	for _, t := range SearchReplaceTables {
		checked := ""
		if slices.Contains(selectedTables, t) {
			checked = " checked"
		}
		fmt.Fprintf(&b, `<label><input type="checkbox" name="tables" value="%s"%s> <code>%s</code></label> `, t, checked, t)
	}
	b.WriteString(`</fieldset><p class="submit"><button type="submit" class="button button-primary">Run Dry Run</button></p></form></div></section>`)

	if report != nil {
		siteCount := len(report.Sites)
		b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v39-sr-res-h"><div class="postbox-header"><h2 id="rg-v39-sr-res-h" class="hndle">Dry Run Results</h2></div><div class="inside">`)
		fmt.Fprintf(&b, `<p role="status"><strong>%d replacements to be made</strong> across %d rows on %d site(s).</p>`, report.TotalReplacements, report.TotalRowsAffected, siteCount)
		b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-v39-sr-cap" class="rg-v37-table-wrapper"><table class="widefat striped rg-v39-sr-table"><caption id="rg-v39-sr-cap">Replacements by site, table and column</caption><thead><tr><th scope="col">Site</th><th scope="col">Table</th><th scope="col">Column</th><th scope="col">Replacements</th><th scope="col">Rows</th></tr></thead><tbody>`)
		for _, row := range report.Rows {
			fmt.Fprintf(&b, `<tr><th scope="row">%s</th><td><code>%s</code></td><td><code>%s</code></td><td>%d</td><td>%d</td></tr>`, esc(row.Site), esc(row.Table), esc(row.Column), row.Replacements, row.Rows)
		}
		b.WriteString(`</tbody></table></div>`)
		if len(report.Preview) > 0 {
			b.WriteString(`<h3 id="rg-v39-sr-prev-h">Preview</h3><ol class="rg-v39-sr-preview" aria-labelledby="rg-v39-sr-prev-h">`)
			for _, pv := range report.Preview {
				fmt.Fprintf(&b, `<li><p class="rg-v39-sr-meta">%s &middot; <code>%s.%s</code> &middot; %s</p>`, esc(pv.Site), esc(pv.Table), esc(pv.Column), esc(pv.RowID))
				writeV39Snippet(&b, "Before", "before", pv.Before, pv.BeforeRanges, pv.ClippedStart, pv.ClippedEnd)
				writeV39Snippet(&b, "After", "after", pv.After, pv.AfterRanges, pv.ClippedStart, pv.ClippedEnd)
				b.WriteString(`</li>`)
			}
			b.WriteString(`</ol>`)
			if report.PreviewTruncated {
				b.WriteString(`<p class="description">Preview truncated; counts above include every match.</p>`)
			}
		}
		if report.TotalReplacements > 0 {
			// `dialog` + `declarative-dialog-popover-control`: modal confirmation opened with command="show-modal",
			// safe action autofocused, explicit type="button" on the in-form close command.
			b.WriteString(`<p><button type="button" class="button button-primary" command="show-modal" commandfor="rg-v39-sr-confirm" data-rg-open-dialog="rg-v39-sr-confirm">Run live replacement&hellip;</button></p>`)
			fmt.Fprintf(&b, `<dialog id="rg-v39-sr-confirm" class="rg-modal-dialog rg-v39-confirm-dialog" closedby="any" aria-labelledby="rg-v39-sr-confirm-title" aria-describedby="rg-v39-sr-confirm-desc"><h1 id="rg-v39-sr-confirm-title">Replace %d occurrences?</h1>`, report.TotalReplacements)
			fmt.Fprintf(&b, `<p id="rg-v39-sr-confirm-desc">This rewrites %d rows on %d site(s). Posts keep revisions, but terms, comments and options cannot be rolled back automatically.</p>`, report.TotalRowsAffected, siteCount)
			fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="live_run">`, action, esc(csrfToken))
			hidden := func(name, val string) {
				fmt.Fprintf(&b, `<input type="hidden" name="%s" value="%s">`, esc(name), esc(val))
			}
			hidden("search", opts.Old)
			hidden("replace", opts.New)
			hidden("regex_flags", opts.RegexFlags)
			hidden("skip_columns", strings.Join(opts.SkipColumns, ","))
			if opts.Regex {
				hidden("regex", "1")
			}
			if opts.ReportChangedOnly {
				hidden("report_changed_only", "1")
			}
			if opts.Network {
				hidden("scope", "network")
			} else {
				hidden("scope", "sites")
				for _, s := range opts.Sites {
					hidden("sites", s)
				}
			}
			for _, t := range opts.Tables {
				hidden("tables", t)
			}
			b.WriteString(`<div class="rg-v39-dialog-actions"><button type="button" class="button" autofocus commandfor="rg-v39-sr-confirm" command="close" data-rg-close-dialog="rg-v39-sr-confirm">Cancel</button>`)
			fmt.Fprintf(&b, `<button type="submit" class="button button-primary rg-v39-danger">Replace %d occurrences</button></div></form></dialog>`, report.TotalReplacements)
		}
		b.WriteString(`</div></section>`)
	}

	// Syndication
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v39-syn-h"><div class="postbox-header"><h2 id="rg-v39-syn-h" class="hndle">Cross-Site Syndication</h2></div><div class="inside">`)
	b.WriteString(`<p class="description">Copy a post into other sites inside a scoped <code>switch_to_blog</code>; copies carry <code>rel="canonical"</code> to the source and re-syndication updates them in place.</p>`)
	fmt.Fprintf(&b, `<form method="post" action="%s" class="rg-v37-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="syndicate"><div class="rg-v37-form-grid">`, action, esc(csrfToken))
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-syn-src">Source site</label><select id="rg-v39-syn-src" name="source_site">`)
	for _, s := range sites {
		if !s.Deleted {
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, esc(firstNonEmpty(s.Slug, "root")), esc(firstNonEmpty(s.Title, s.Slug)))
		}
	}
	b.WriteString(`</select></div><div class="rg-v37-field"><label for="rg-v39-syn-type">Content type</label><select id="rg-v39-syn-type" name="content_type">`)
	for _, ct := range p.ContentTypes() {
		fmt.Fprintf(&b, `<option value="%s">%s</option>`, esc(ct.Slug), esc(ct.Title))
	}
	b.WriteString(`</select></div><div class="rg-v37-field"><label for="rg-v39-syn-id">Content ID</label><input type="text" id="rg-v39-syn-id" name="content_id" required></div>`)
	b.WriteString(`<div class="rg-v37-field"><label for="rg-v39-syn-status">Status on targets</label><select id="rg-v39-syn-status" name="status"><option value="draft">Draft</option><option value="published">Published</option><option value="">Same as source</option></select></div></div>`)
	b.WriteString(`<fieldset class="rg-v39-contexts"><legend>Target sites</legend>`)
	for _, s := range sites {
		if !s.Deleted {
			fmt.Fprintf(&b, `<label><input type="checkbox" name="target_sites" value="%s"> %s</label> `, esc(firstNonEmpty(s.Slug, "root")), esc(firstNonEmpty(s.Title, s.Slug)))
		}
	}
	b.WriteString(`</fieldset><p class="submit"><button type="submit" class="button">Syndicate</button></p></form></div></section>`)
	b.WriteString(`</div>`)
	return b.String()
}
