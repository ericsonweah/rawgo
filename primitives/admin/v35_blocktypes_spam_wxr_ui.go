package admin

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ============================================================================
// V35 Strict-CSP Admin UI & HTTP Handlers (`0` inline styles, `0` inline JS)
// 1. `/admin/block-registry` (`Appearance -> Block Registry`)
// 2. `/admin/comment-spam-shield` (`Comments -> Spam Shield & Rules`)
// ============================================================================

func (p *Panel) serveWPBlockRegistryScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "block-registry" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "appearance.block_registry", "appearance", "edit_posts"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	lctx := p.buildV5LayoutContext(r, pr, "appearance:block-registry", "Block Registry & Editor Settings", csrfToken, flash, flashErr)
	body := p.renderWPBlockRegistryScreenHTML(r, pr)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPBlockRegistryScreenHTML(r *http.Request, pr *Principal) string {
	tid := effectiveTenantID(pr, true)
	searchQ := strings.TrimSpace(r.URL.Query().Get("s"))
	nsFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("namespace")))
	modeFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))

	settings := p.BuildBlockEditorSettings(tid)
	allBlocks := p.ListRegisteredWPBlockTypes(tid, nsFilter, "/wp-json")

	needle := strings.ToLower(searchQ)
	var filtered []map[string]any
	for _, bt := range allBlocks {
		isDyn, _ := bt["is_dynamic"].(bool)
		if modeFilter == "dynamic" && !isDyn {
			continue
		}
		if modeFilter == "static" && isDyn {
			continue
		}
		if needle != "" {
			hay := strings.ToLower(fmt.Sprint(bt["name"]) + " " + fmt.Sprint(bt["title"]) + " " + fmt.Sprint(bt["description"]) + " " + fmt.Sprint(bt["category"]))
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		filtered = append(filtered, bt)
	}

	dirTerm := searchQ
	dirHits := p.SearchSovereignBlockDirectory(tid, dirTerm)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v35-block-registry">`)
	b.WriteString(`<h1 class="wp-heading-inline">Block Registry, Editor Settings &amp; Block Directory</h1> `)
	fmt.Fprintf(&b, `<a href="%s/patterns" class="page-title-action">Block Patterns</a> `, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a href="%s/themes" class="page-title-action">Themes</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))
	b.WriteString(`<p class="description">Introspect Gutenberg <code>/wp-json/wp/v2/block-types</code>, <code>/wp-json/wp/v2/themes</code>, and sovereign offline <code>/wp-json/wp/v2/block-directory/search</code> schemas.</p>`)

	// Editor Settings summary cards
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v35-edset-h"><div class="postbox-header"><h2 id="rg-v35-edset-h" class="hndle">Active Block Editor Settings</h2></div><div class="inside">`)
	b.WriteString(`<div class="rg-v35-kpi-grid">`)
	for _, kpi := range [][2]string{
		{"Active Theme", fmt.Sprint(settings["active_theme"])},
		{"Registered Blocks", fmt.Sprint(settings["total_block_types"])},
		{"Dynamic SSR Blocks", fmt.Sprint(settings["dynamic_block_types"])},
		{"Block Variations", fmt.Sprint(settings["variations_count"])},
		{"Content / Wide Width", fmt.Sprintf("%v / %v", settings["content_size"], settings["wide_size"])},
	} {
		fmt.Fprintf(&b, `<div class="rg-v35-kpi-box"><span class="description">%s</span><strong>%s</strong></div>`,
			html.EscapeString(kpi[0]), html.EscapeString(kpi[1]))
	}
	b.WriteString(`</div></div></section>`)

	// Filter form (native implicit form submission; zero custom Enter handler so IME composition is natively safe)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v35-cat-h"><div class="postbox-header"><h2 id="rg-v35-cat-h" class="hndle">Registered Block Types (` + strconv.Itoa(len(filtered)) + `)</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="get" action="%s/block-registry" class="rg-v35-filter-bar" role="search">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<label for="rg-v35-block-search" class="screen-reader-text">Search block types</label><input type="search" id="rg-v35-block-search" name="s" value="%s" class="regular-text" placeholder="Search core/* or custom blocks..."> `,
		html.EscapeString(searchQ))
	b.WriteString(`<label for="rg-v35-block-ns">Namespace:</label> <select id="rg-v35-block-ns" name="namespace">`)
	for _, opt := range [][2]string{{"", "All namespaces"}, {"core", "core/*"}, {"rawgo", "rawgo/*"}} {
		sel := ""
		if nsFilter == opt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(opt[0]), sel, html.EscapeString(opt[1]))
	}
	b.WriteString(`</select> <label for="rg-v35-block-mode">Render:</label> <select id="rg-v35-block-mode" name="mode">`)
	for _, opt := range [][2]string{{"", "All modes"}, {"dynamic", "Dynamic SSR"}, {"static", "Static HTML"}} {
		sel := ""
		if modeFilter == opt[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(opt[0]), sel, html.EscapeString(opt[1]))
	}
	b.WriteString(`</select> <button type="submit" class="button button-secondary">Filter Blocks</button>`)
	if searchQ != "" || nsFilter != "" || modeFilter != "" {
		fmt.Fprintf(&b, ` <a href="%s/block-registry" class="button">Reset</a>`, html.EscapeString(p.prefix))
	}
	b.WriteString(`</form>`)

	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-v35-blocks-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-v35-blocks-cap" class="screen-reader-text">Registered WordPress and RawGo block types</caption><thead><tr><th scope="col">Block Name</th><th scope="col">Title &amp; Description</th><th scope="col">Category</th><th scope="col">Render Mode</th><th scope="col">Variations</th><th scope="col">Schema</th></tr></thead><tbody>`)
	if len(filtered) == 0 {
		b.WriteString(`<tr><td colspan="6">No block types matched your filter criteria.</td></tr>`)
	}
	for _, bt := range filtered {
		name := fmt.Sprint(bt["name"])
		title := fmt.Sprint(bt["title"])
		desc := fmt.Sprint(bt["description"])
		cat := fmt.Sprint(bt["category"])
		isDyn, _ := bt["is_dynamic"].(bool)
		modeLbl := "Static"
		badgeCls := "badge"
		if isDyn {
			modeLbl = "Dynamic SSR"
			badgeCls = "badge blue"
		}
		vars, _ := bt["variations"].([]map[string]any)
		attrsBytes, _ := json.MarshalIndent(bt["attributes"], "", "  ")
		fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><code>%s</code></th><td><strong>%s</strong><br><span class="description">%s</span></td><td><code>%s</code></td><td><span class="%s">%s</span></td><td>%d</td><td><details class="rg-v35-schema-disclosure"><summary class="button button-small">Attributes</summary><pre class="code"><code>%s</code></pre></details></td></tr>`,
			html.EscapeString(name), html.EscapeString(title), html.EscapeString(desc), html.EscapeString(cat), badgeCls, html.EscapeString(modeLbl), len(vars), html.EscapeString(string(attrsBytes)))
	}
	b.WriteString(`</tbody></table></div></div></section>`)

	// Sovereign Block Directory preview
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v35-dir-h"><div class="postbox-header"><h2 id="rg-v35-dir-h" class="hndle">Sovereign Offline Block Directory (` + strconv.Itoa(len(dirHits)) + ` available)</h2></div><div class="inside">`)
	b.WriteString(`<p class="description">Zero-network <code>/wp-json/wp/v2/block-directory/search</code> catalog served locally with zero outbound calls to <code>wordpress.org</code>.</p>`)
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-v35-dir-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table rg-v32-stack-table"><caption id="rg-v35-dir-cap" class="screen-reader-text">Sovereign block directory results</caption><thead><tr><th scope="col">Directory ID</th><th scope="col">Title</th><th scope="col">Author</th><th scope="col">Status</th></tr></thead><tbody>`)
	limit := min(10, len(dirHits))
	for i := 0; i < limit; i++ {
		dh := dirHits[i]
		inst, _ := dh["installed"].(bool)
		st := "Available Pack"
		if inst {
			st = "Installed"
		}
		fmt.Fprintf(&b, `<tr><th scope="row" class="rg-dv-row-header"><code>%s</code></th><td><strong>%s</strong><br><span class="description">%s</span></td><td>%s</td><td><span class="badge">%s</span></td></tr>`,
			html.EscapeString(fmt.Sprint(dh["name"])), html.EscapeString(fmt.Sprint(dh["title"])), html.EscapeString(fmt.Sprint(dh["description"])), html.EscapeString(fmt.Sprint(dh["author"])), html.EscapeString(st))
	}
	b.WriteString(`</tbody></table></div></div></section></div>`)
	return b.String()
}

// ============================================================================
// 2. `/admin/comment-spam-shield` (`Comments -> Spam Shield & Rules`)
// ============================================================================

func (p *Panel) serveWPCommentSpamShieldScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "comment-spam-shield" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "comments.moderate", "comments", "moderate_comments"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	target := p.prefix + "/comment-spam-shield"

	var probeReport *CommentSpamRiskReport
	var probeInput CommentInput

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.FormValue("_intent") {
		case "save_shield_rules":
			if err := p.checkCapability(ctx, pr, "settings.discussion", "settings", "manage_options"); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			cur := p.GetDiscussionSettings(tid)
			cur.EnableHeuristicSpamScorer = r.FormValue("enable_heuristic_spam_scorer") == "true"
			if sc, err := strconv.Atoi(strings.TrimSpace(r.FormValue("spam_auto_quarantine_score"))); err == nil {
				cur.SpamAutoQuarantineScore = sc
			}
			if ml, err := strconv.Atoi(strings.TrimSpace(r.FormValue("comment_max_links"))); err == nil {
				cur.CommentMaxLinks = ml
			}
			if td, err := strconv.Atoi(strings.TrimSpace(r.FormValue("thread_comments_depth"))); err == nil {
				cur.ThreadCommentsDepth = td
			}
			cur.ThreadComments = r.FormValue("thread_comments") == "true"
			cur.DisallowedAction = strings.TrimSpace(r.FormValue("disallowed_action"))
			cur.ModerationKeys = r.FormValue("moderation_keys")
			cur.DisallowedKeys = r.FormValue("disallowed_keys")
			if _, err := p.SaveDiscussionSettings(ctx, pr, cur); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Saved Comment Spam Shield & Discussion rules."), http.StatusSeeOther)
			return true

		case "train_sample":
			sampleBody := strings.TrimSpace(r.FormValue("train_body"))
			if sampleBody == "" {
				http.Redirect(w, r, target+"?err="+url.QueryEscape("Training comment text is required."), http.StatusSeeOther)
				return true
			}
			isSpam := r.FormValue("train_label") == "spam"
			stats := p.TrainLocalSpamClassifier(ctx, tid, sampleBody, r.FormValue("train_author"), r.FormValue("train_email"), r.FormValue("train_url"), isSpam)
			lbl := "Ham (legitimate)"
			if isSpam {
				lbl = "Spam"
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape(fmt.Sprintf("Trained local Naive Bayes classifier with %s sample (vocab: %d tokens).", lbl, stats.VocabularySize)), http.StatusSeeOther)
			return true

		case "reset_classifier":
			if err := p.ResetSpamClassifier(ctx, pr); err != nil {
				http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, target+"?flash="+url.QueryEscape("Reset local Naive Bayes spam classifier corpus."), http.StatusSeeOther)
			return true

		case "probe_comment":
			probeInput = CommentInput{
				AuthorName:  strings.TrimSpace(r.FormValue("probe_author")),
				AuthorEmail: strings.TrimSpace(r.FormValue("probe_email")),
				AuthorURL:   strings.TrimSpace(r.FormValue("probe_url")),
				AuthorIP:    strings.TrimSpace(r.FormValue("probe_ip")),
				Body:        strings.TrimSpace(r.FormValue("probe_body")),
			}
			rep := p.ScoreCommentSpamRisk(tid, probeInput)
			probeReport = &rep
			flash = fmt.Sprintf("Evaluated comment sample: %s (risk score %d/100).", strings.ToUpper(rep.Action), rep.Score)
		}
	}

	lctx := p.buildV5LayoutContext(r, pr, "comments:spam-shield", "Comment Spam Shield & Rules", csrfToken, flash, flashErr)
	body := p.renderWPCommentSpamShieldHTML(tid, csrfToken, probeInput, probeReport)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func v35RiskToneClass(score int) string {
	switch {
	case score >= 70:
		return "is-high"
	case score >= 45:
		return "is-medium"
	default:
		return "is-low"
	}
}

func (p *Panel) renderWPCommentSpamShieldHTML(tid, csrfToken string, probeIn CommentInput, probeRep *CommentSpamRiskReport) string {
	dc := p.GetDiscussionSettings(tid)
	stats := p.GetSpamClassifierStats(tid)

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v35-spam-shield">`)
	b.WriteString(`<h1 class="wp-heading-inline">Comment Spam Shield, Bayes Classifier &amp; Disallowed Keys</h1> `)
	fmt.Fprintf(&b, `<a href="%s/comments" class="page-title-action">Moderation Queue</a> `, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a href="%s/settings/discussion" class="page-title-action">Discussion Settings</a><hr class="wp-header-end">`, html.EscapeString(p.prefix))
	b.WriteString(`<p class="description">Akismet-free, zero-network local Naive Bayes + deterministic heuristic comment spam defense, CIDR/keyword disallow lists, and nested reply depth rules.</p>`)

	// Section 1: Live Comment Spam Probe (`progress` + `ime-safe-enter-submit`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v35-probe-h"><div class="postbox-header"><h2 id="rg-v35-probe-h" class="hndle">Live Comment Spam Probe (check_comment Diagnostics)</h2></div><div class="inside">`)
	if probeRep != nil {
		toneCls := v35RiskToneClass(probeRep.Score)
		b.WriteString(`<div class="rg-v35-probe-result" role="status">`)
		fmt.Fprintf(&b, `<div class="rg-v35-risk-meter-row"><span id="rg-v35-probe-score-lbl"><strong>Verdict: %s</strong> &mdash; Risk Score: <strong>%d / 100</strong> (rule: <code>%s</code>, links: %d)</span>`,
			html.EscapeString(strings.ToUpper(probeRep.Action)), probeRep.Score, html.EscapeString(probeRep.MatchedRule), probeRep.LinkCount)
		// modern-web-guidance `progress`: native <progress> with max="100", value="...", aria-labelledby, zero inner fallback text, and zero tabindex!
		fmt.Fprintf(&b, `<progress class="wp-v35-risk-progress %s" max="100" value="%d" aria-labelledby="rg-v35-probe-score-lbl"></progress></div>`,
			toneCls, probeRep.Score)
		if probeRep.BayesTrained {
			fmt.Fprintf(&b, `<p class="description">Naive Bayes spam posterior: <strong>%.1f%%</strong>`, probeRep.BayesProb*100.0)
			if len(probeRep.TopSpamTokens) > 0 {
				fmt.Fprintf(&b, ` (strongest tokens: <code>%s</code>)`, html.EscapeString(strings.Join(probeRep.TopSpamTokens, ", ")))
			}
			b.WriteString(`</p>`)
		}
		if len(probeRep.Reasons) > 0 {
			fmt.Fprintf(&b, `<p class="description">Matched signals: <code>%s</code></p>`, html.EscapeString(strings.Join(probeRep.Reasons, ", ")))
		}
		b.WriteString(`</div>`)
	}

	fmt.Fprintf(&b, `<form method="post" action="%s/comment-spam-shield" id="rg-v35-probe-form">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="probe_comment">`, html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-v35-probe-grid">`)
	fmt.Fprintf(&b, `<div><label for="rg-v35-probe-author">Author Name</label><input type="text" id="rg-v35-probe-author" name="probe_author" value="%s" class="regular-text"></div>`, html.EscapeString(probeIn.AuthorName))
	fmt.Fprintf(&b, `<div><label for="rg-v35-probe-email">Author Email</label><input type="email" id="rg-v35-probe-email" name="probe_email" value="%s" class="regular-text"></div>`, html.EscapeString(probeIn.AuthorEmail))
	fmt.Fprintf(&b, `<div><label for="rg-v35-probe-url">Author URL</label><input type="url" id="rg-v35-probe-url" name="probe_url" value="%s" class="regular-text"></div>`, html.EscapeString(probeIn.AuthorURL))
	fmt.Fprintf(&b, `<div><label for="rg-v35-probe-ip">Client IP</label><input type="text" id="rg-v35-probe-ip" name="probe_ip" value="%s" class="regular-text" placeholder="e.g. 198.51.100.42"></div>`, html.EscapeString(probeIn.AuthorIP))
	b.WriteString(`</div>`)
	b.WriteString(`<p><label for="rg-v35-probe-body"><strong>Sample Comment Body</strong> <span class="description">(Press Enter to evaluate, Shift+Enter for a newline — IME composition safe)</span></label><br>`)
	fmt.Fprintf(&b, `<textarea id="rg-v35-probe-body" name="probe_body" rows="3" class="large-text" data-v35-enter-submit placeholder="Type or paste a comment to inspect its spam score...">%s</textarea></p>`, html.EscapeString(probeIn.Body))
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Evaluate Spam Risk</button></p></form></div></section>`)

	// Section 2: Classifier Corpus & Manual Training
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v35-bayes-h"><div class="postbox-header"><h2 id="rg-v35-bayes-h" class="hndle">Local Naive Bayes Corpus &amp; Online Learning</h2></div><div class="inside">`)
	trainedStr := "Warming up (requires >= 1 Spam & >= 1 Ham moderated comment)"
	if stats.Trained {
		trainedStr = "Active (online Bayes + heuristic fusion)"
	}
	b.WriteString(`<div class="rg-v35-kpi-grid">`)
	for _, kpi := range [][2]string{
		{"Classifier State", trainedStr},
		{"Spam Documents", strconv.Itoa(stats.SpamDocCount)},
		{"Ham Documents", strconv.Itoa(stats.HamDocCount)},
		{"Bounded Vocabulary", fmt.Sprintf("%d / %d", stats.VocabularySize, maxSpamBayesVocabulary)},
	} {
		fmt.Fprintf(&b, `<div class="rg-v35-kpi-box"><span class="description">%s</span><strong>%s</strong></div>`,
			html.EscapeString(kpi[0]), html.EscapeString(kpi[1]))
	}
	b.WriteString(`</div>`)
	if len(stats.TopSpamTokens) > 0 {
		fmt.Fprintf(&b, `<p class="description">Top learned spam indicators: <code>%s</code></p>`, html.EscapeString(strings.Join(stats.TopSpamTokens, ", ")))
	}
	fmt.Fprintf(&b, `<form method="post" action="%s/comment-spam-shield" class="rg-v35-train-form">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="train_sample">`, html.EscapeString(csrfToken))
	b.WriteString(`<p><label for="rg-v35-train-body">Train Classifier Sample</label><br><textarea id="rg-v35-train-body" name="train_body" rows="2" class="large-text" placeholder="Example spam or legitimate comment body..."></textarea></p>`)
	b.WriteString(`<p><label for="rg-v35-train-label">Classification:</label> <select id="rg-v35-train-label" name="train_label"><option value="spam">Spam</option><option value="ham">Ham (Legitimate)</option></select> `)
	b.WriteString(`<button type="submit" class="button button-secondary">Train Sample</button></p></form>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/comment-spam-shield"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="reset_classifier"><button type="submit" class="button">Reset Learned Corpus</button></form>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`</div></section>`)

	// Section 3: Threshold Slider, Threading Depth & Disallowed/Moderation Keys (`slider`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-v35-rules-h"><div class="postbox-header"><h2 id="rg-v35-rules-h" class="hndle">Spam Threshold, Threading Depth &amp; Disallowed Comment Keys</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/comment-spam-shield"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_shield_rules">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)

	chkScorer := ""
	if dc.EnableHeuristicSpamScorer {
		chkScorer = " checked"
	}
	b.WriteString(`<tr><th scope="row">Local Spam Scorer</th><td><label><input type="checkbox" name="enable_heuristic_spam_scorer" value="true"` + chkScorer + `> Enable Akismet-free Heuristic + Naive Bayes Spam Scorer</label></td></tr>`)

	// modern-web-guidance `slider`: labeled native `<input type="range">` with `min`, `max`, `step`, `value`, `aria-valuetext`, and ordinary DOM `<output>` readout!
	qScore := max(50, min(100, dc.SpamAutoQuarantineScore))
	b.WriteString(`<tr><th scope="row"><label for="rg-v35-spam-threshold">Auto-Quarantine Threshold</label></th><td><div class="rg-v35-slider-row">`)
	fmt.Fprintf(&b, `<input type="range" id="rg-v35-spam-threshold" name="spam_auto_quarantine_score" min="50" max="100" step="1" value="%d" aria-valuetext="%d out of 100" data-v35-slider>`, qScore, qScore)
	fmt.Fprintf(&b, `<output for="rg-v35-spam-threshold" class="rg-v35-slider-output" data-v35-slider-output>%d / 100</output></div><p class="description">Comments scoring at or above this threshold are quarantined automatically as Spam.</p></td></tr>`, qScore)

	chkThread := ""
	if dc.ThreadComments {
		chkThread = " checked"
	}
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-v35-thread-depth">Comment Threading</label></th><td><label><input type="checkbox" name="thread_comments" value="true"%s> Enable nested replies</label> &mdash; max depth <input type="number" id="rg-v35-thread-depth" name="thread_comments_depth" min="2" max="10" value="%d" class="small-text"> levels</td></tr>`,
		chkThread, dc.ThreadCommentsDepth)

	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-v35-max-links">Hold Link Threshold</label></th><td><input type="number" id="rg-v35-max-links" name="comment_max_links" min="0" max="100" value="%d" class="small-text"> links or more hold a comment in Pending moderation</td></tr>`,
		dc.CommentMaxLinks)

	selSpam, selTrash := " selected", ""
	if dc.DisallowedAction == "trash" {
		selSpam, selTrash = "", " selected"
	}
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-v35-disallowed-action">Disallowed Keys Action</label></th><td><select id="rg-v35-disallowed-action" name="disallowed_action"><option value="spam"%s>Mark as Spam</option><option value="trash"%s>Move to Trash</option></select></td></tr>`,
		selSpam, selTrash)

	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-v35-mod-keys">Comment Moderation Keys</label></th><td><textarea id="rg-v35-mod-keys" name="moderation_keys" rows="4" class="large-text code" placeholder="One word, email, URL, IP, or CIDR (e.g. 198.51.100.0/24) per line">%s</textarea></td></tr>`,
		html.EscapeString(dc.ModerationKeys))

	fmt.Fprintf(&b, `<tr><th scope="row"><label for="rg-v35-dis-keys">Disallowed Comment Keys</label></th><td><textarea id="rg-v35-dis-keys" name="disallowed_keys" rows="4" class="large-text code" placeholder="One word, email, URL, IP, or CIDR (e.g. 203.0.113.0/24) per line">%s</textarea></td></tr>`,
		html.EscapeString(dc.DisallowedKeys))

	b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Save Shield &amp; Discussion Rules</button></p></form></div></section></div>`)
	return b.String()
}
