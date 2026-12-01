package admin

import (
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ============================================================================
// V27 Native WordPress UI & Route Handlers:
// 1. Appearance -> Fonts (`/admin/fonts` — WordPress 6.5+ Font Library)
// 2. Settings -> Discussion Local Heuristic Spam Scorer & Disallowed Action UI
// 3. Comments Moderation Queue Spam Score / Matched Rule Badges
// ============================================================================

// serveWPFontLibraryScreenHTTP handles `GET/POST /admin/fonts`.
func (p *Panel) serveWPFontLibraryScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "fonts" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	if r.Method == http.MethodPost {
		ctHdr := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.HasPrefix(ctHdr, "multipart/form-data") {
			r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
			_ = r.ParseMultipartForm(16 << 20)
		} else {
			_ = r.ParseForm()
		}
		action := strings.TrimSpace(r.FormValue("form_action"))
		switch action {
		case "save_family":
			en := r.FormValue("enabled") != "0"
			saved, err := p.SaveFontFamily(ctx, pr, FontFamilyInput{
				ID:         strings.TrimSpace(r.FormValue("id")),
				Name:       r.FormValue("name"),
				Slug:       r.FormValue("slug"),
				FontFamily: r.FormValue("font_family"),
				Category:   r.FormValue("category"),
				Enabled:    &en,
			})
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/fonts?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/fonts?family=%s&flash=%s", p.prefix, url.QueryEscape(saved.ID),
				url.QueryEscape(fmt.Sprintf("Saved font family %q.", saved.Name))), http.StatusSeeOther)
			return true

		case "upload_face":
			famID := strings.TrimSpace(r.FormValue("font_family_id"))
			f, fh, fErr := r.FormFile("font_file")
			if fErr != nil {
				http.Redirect(w, r, p.prefix+"/fonts?family="+url.QueryEscape(famID)+"&err="+url.QueryEscape("Select a .woff2, .woff, .ttf, or .otf font file."), http.StatusSeeOther)
				return true
			}
			rawBytes, _ := io.ReadAll(io.LimitReader(f, 12<<20+1024))
			_ = f.Close()
			face, err := p.UploadFontFace(ctx, pr, FontFaceUploadInput{
				FontFamilyID: famID,
				Filename:     fh.Filename,
				FontStyle:    r.FormValue("font_style"),
				FontWeight:   r.FormValue("font_weight"),
				FontDisplay:  r.FormValue("font_display"),
				SizeAdjust:   r.FormValue("size_adjust"),
				UnicodeRange: r.FormValue("unicode_range"),
				Data:         rawBytes,
			})
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/fonts?family="+url.QueryEscape(famID)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/fonts?family=%s&flash=%s", p.prefix, url.QueryEscape(famID),
				url.QueryEscape(fmt.Sprintf("Uploaded font face %s (%s %s).", face.Filename, face.FontWeight, face.FontStyle))), http.StatusSeeOther)
			return true

		case "delete_face":
			famID := strings.TrimSpace(r.FormValue("font_family_id"))
			faceID := strings.TrimSpace(r.FormValue("face_id"))
			if err := p.DeleteFontFace(ctx, pr, famID, faceID); err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/fonts?family="+url.QueryEscape(famID)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/fonts?family="+url.QueryEscape(famID)+"&flash="+url.QueryEscape("Removed font face variant."), http.StatusSeeOther)
			return true

		case "delete_family":
			famID := strings.TrimSpace(r.FormValue("font_family_id"))
			if err := p.DeleteFontFamily(ctx, pr, famID); err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, p.prefix+"/fonts?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/fonts?flash="+url.QueryEscape("Deleted font family."), http.StatusSeeOther)
			return true

		case "toggle_theme":
			famID := strings.TrimSpace(r.FormValue("font_family_id"))
			themeID := strings.TrimSpace(r.FormValue("theme_id"))
			active := r.FormValue("active") == "1"
			if _, err := p.SetFontFamilyThemeActivation(ctx, pr, famID, themeID, active); err != nil {
				http.Redirect(w, r, p.prefix+"/fonts?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, p.prefix+"/fonts?family="+url.QueryEscape(famID)+"&flash="+url.QueryEscape("Updated font activation state."), http.StatusSeeOther)
			return true

		case "apply_slot":
			famID := strings.TrimSpace(r.FormValue("font_family_id"))
			slot := strings.TrimSpace(r.FormValue("slot"))
			activeTheme := p.ActiveThemeForTenant(tid)
			if _, err := p.ApplyFontFamilyToThemeSlot(ctx, pr, famID, activeTheme.ID, slot); err != nil {
				http.Redirect(w, r, p.prefix+"/fonts?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/fonts?family=%s&flash=%s", p.prefix, url.QueryEscape(famID),
				url.QueryEscape(fmt.Sprintf("Applied font family to %s typography in theme %q.", slot, activeTheme.Title))), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, p.prefix+"/fonts", http.StatusSeeOther)
		return true
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if err := p.checkCapability(ctx, pr, "fonts.view", "fonts", "edit_theme_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "fonts", "Font Library", csrfToken, flash, flashErr)
	body := p.renderWPFontLibraryScreenHTML(tid, r.URL.Query().Get("family"), csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPFontLibraryScreenHTML(tid, selectedFamilyID, csrfToken string) string {
	families := p.ListFontFamilies(tid)
	activeTheme := p.ActiveThemeForTenant(tid)
	themeStyles := p.GetThemeGlobalStyles(tid, activeTheme.ID)

	var selected *FontFamily
	if strings.TrimSpace(selectedFamilyID) != "" {
		if fam, ok := p.GetFontFamily(tid, selectedFamilyID); ok {
			selected = &fam
		}
	}
	if selected == nil && len(families) > 0 {
		cp := families[0]
		selected = &cp
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Font Library (Local <code>@font-face</code> Hosting)</h1>`)
	fmt.Fprintf(&b, ` <a href="%s/site-editor" class="page-title-action">Open Site Editor</a>`, html.EscapeString(p.prefix))
	b.WriteString(`<hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Upload and host <code>.woff2</code>, <code>.woff</code>, <code>.ttf</code>, and <code>.otf</code> typefaces directly inside RawGo with <strong>zero third-party CDN requests</strong> (strict <code>font-src &#39;self&#39;</code> privacy compliance) and automatic <code>font-size-adjust: from-font</code> fallback stability.</p>`)

	b.WriteString(`<div id="col-container" class="wp-clearfix">`)

	// Left Column: Register Font Family + Upload Font Face (.woff2)
	b.WriteString(`<div id="col-left"><div class="col-wrap">`)

	b.WriteString(`<div class="postbox">`)
	b.WriteString(`<div class="postbox-header"><h2 id="rg-font-family-form-title" class="hndle">Register Font Family (<code>wp_font_family</code>)</h2></div>`)
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/fonts" aria-labelledby="rg-font-family-form-title"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="save_family">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="form-field form-required"><label for="ff-name">Font Family Name <span aria-hidden="true">*</span></label>`)
	b.WriteString(`<input id="ff-name" name="name" type="text" placeholder="e.g. Inter Local" required></div>`)
	b.WriteString(`<div class="form-field"><label for="ff-slug">Slug</label>`)
	b.WriteString(`<input id="ff-slug" name="slug" type="text" placeholder="inter-local" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`)

	// 4 mutually exclusive choices -> visible radio buttons inside <fieldset><legend> per `forms` guide
	b.WriteString(`<fieldset class="rg-radio-fieldset"><legend>Fallback Generic Family</legend>`)
	for idx, opt := range [][2]string{
		{"sans-serif", "Sans-Serif (UI & Body)"},
		{"serif", "Serif (Editorial)"},
		{"monospace", "Monospace (Code)"},
		{"display", "Display (Headlines)"},
	} {
		chk := ""
		if idx == 0 {
			chk = " checked"
		}
		id := "ff-cat-" + opt[0]
		fmt.Fprintf(&b, `<div class="rg-radio-option"><input type="radio" id="%s" name="category" value="%s"%s> <label for="%s">%s</label></div>`,
			html.EscapeString(id), html.EscapeString(opt[0]), chk, html.EscapeString(id), html.EscapeString(opt[1]))
	}
	b.WriteString(`</fieldset>`)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Create Font Family</button></p></form></div></div>`)

	// Upload Font Face Variant (.woff2)
	if len(families) > 0 {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(`<div class="postbox-header"><h2 id="rg-font-face-upload-title" class="hndle">Upload Font Face Variant (<code>wp_font_face</code>)</h2></div>`)
		b.WriteString(`<div class="inside">`)
		fmt.Fprintf(&b, `<form method="post" action="%s/fonts" enctype="multipart/form-data" aria-labelledby="rg-font-face-upload-title"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="upload_face">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken))
		b.WriteString(`<div class="form-field"><label for="fface-family">Target Font Family</label><select id="fface-family" name="font_family_id">`)
		for _, fam := range families {
			sel := ""
			if selected != nil && fam.ID == selected.ID {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(fam.ID), sel, html.EscapeString(fam.Name), html.EscapeString(fam.Slug))
		}
		b.WriteString(`</select></div>`)
		b.WriteString(`<div class="form-field form-required"><label for="fface-file">Font File (<code>.woff2</code>, <code>.woff</code>, <code>.ttf</code>, <code>.otf</code>) <span aria-hidden="true">*</span></label>`)
		b.WriteString(`<input id="fface-file" name="font_file" type="file" accept=".woff2,.woff,.ttf,.otf,font/woff2,font/woff,font/ttf,font/otf" required></div>`)
		b.WriteString(`<div class="form-field"><label for="fface-weight">Font Weight (e.g. <code>400</code>, <code>700</code>, or variable <code>100 900</code>)</label>`)
		b.WriteString(`<input id="fface-weight" name="font_weight" type="text" value="400" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`)

		b.WriteString(`<fieldset class="rg-radio-fieldset"><legend>Font Style</legend>`)
		b.WriteString(`<div class="rg-radio-option"><input type="radio" id="fface-style-normal" name="font_style" value="normal" checked> <label for="fface-style-normal">Normal</label></div>`)
		b.WriteString(`<div class="rg-radio-option"><input type="radio" id="fface-style-italic" name="font_style" value="italic"> <label for="fface-style-italic">Italic</label></div>`)
		b.WriteString(`</fieldset>`)

		b.WriteString(`<div class="form-field"><label for="fface-size-adjust">Optional <code>size-adjust</code> Override (e.g. <code>100%</code>)</label>`)
		b.WriteString(`<input id="fface-size-adjust" name="size_adjust" type="text" placeholder="100%" autocorrect="off" autocapitalize="none" spellcheck="false"></div>`)
		b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Upload Font Face</button></p></form></div></div>`)
	}
	b.WriteString(`</div></div>`)

	// Right Column: Installed Font Families, Active Theme Assignments & Font Face Variants
	b.WriteString(`<div id="col-right"><div class="col-wrap">`)
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader(fmt.Sprintf("Active Theme Typography (%s)", activeTheme.Title)))
	b.WriteString(`<div class="inside"><p class="description">`)
	fmt.Fprintf(&b, `<strong>Body:</strong> <code>%s</code> &middot; <strong>Headings:</strong> <code>%s</code> &middot; <strong>Monospace:</strong> <code>%s</code>`,
		html.EscapeString(themeStyles.FontFamilyBody),
		html.EscapeString(themeStyles.FontFamilyHeading),
		html.EscapeString(themeStyles.FontFamilyMono))
	b.WriteString(`</p></div></div>`)

	if len(families) == 0 {
		b.WriteString(`<div class="postbox"><div class="inside"><p>No custom font families installed yet. Register a font family on the left and upload a local <code>.woff2</code> file to compile self-hosted <code>@font-face</code> rules into <code>theme.css</code>.</p></div></div>`)
	} else {
		for _, fam := range families {
			cardHeadingID := "rg-fam-head-" + fam.ID
			b.WriteString(`<article class="postbox rg-font-family-card">`)
			fmt.Fprintf(&b, `<div class="postbox-header"><h2 id="%s" class="hndle">%s (<code>--wp--preset--font-family--%s</code>)</h2></div>`,
				html.EscapeString(cardHeadingID), html.EscapeString(fam.Name), html.EscapeString(fam.Slug))
			b.WriteString(`<div class="inside">`)
			fmt.Fprintf(&b, `<p class="rg-font-specimen-preview">The quick brown fox jumps over the lazy dog — 0123456789 (%s)</p>`,
				html.EscapeString(fam.FontFamily))
			fmt.Fprintf(&b, `<p class="description">CSS Stack: <code>%s</code> &middot;Variants: <strong>%d</strong></p>`,
				html.EscapeString(fam.FontFamily), len(fam.FontFaces))

			// Theme slot & activation actions
			b.WriteString(`<div class="rg-inline-search-row">`)
			for _, slot := range [][2]string{{"body", "Use for Body"}, {"heading", "Use for Headings"}, {"mono", "Use for Code"}} {
				fmt.Fprintf(&b, `<form method="post" action="%s/fonts" class="inline-form" aria-labelledby="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="apply_slot"><input type="hidden" name="font_family_id" value="%s"><input type="hidden" name="slot" value="%s"><button type="submit" class="button button-small">%s</button></form>`,
					html.EscapeString(p.prefix), html.EscapeString(cardHeadingID), html.EscapeString(csrfToken), html.EscapeString(fam.ID), slot[0], slot[1])
			}
			nextActive := "0"
			toggleLbl := "Disable Family"
			if !fam.Enabled {
				nextActive = "1"
				toggleLbl = "Enable Family"
			}
			fmt.Fprintf(&b, `<form method="post" action="%s/fonts" class="inline-form" aria-labelledby="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="toggle_theme"><input type="hidden" name="font_family_id" value="%s"><input type="hidden" name="active" value="%s"><button type="submit" class="button button-small">%s</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(cardHeadingID), html.EscapeString(csrfToken), html.EscapeString(fam.ID), nextActive, toggleLbl)
			fmt.Fprintf(&b, `<form method="post" action="%s/fonts" class="inline-form" aria-labelledby="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="delete_family"><input type="hidden" name="font_family_id" value="%s"><button type="submit" class="button-link button-link-delete">Delete Family</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(cardHeadingID), html.EscapeString(csrfToken), html.EscapeString(fam.ID))
			b.WriteString(`</div>`)

			if len(fam.FontFaces) > 0 {
				b.WriteString(`<div class="rg-responsive-table-wrap"><table class="wp-list-table widefat fixed striped"><thead><tr>`)
				b.WriteString(`<th scope="col">File</th><th scope="col">Weight / Style</th><th scope="col">Format</th><th scope="col">Hosted Asset</th><th scope="col">Action</th>`)
				b.WriteString(`</tr></thead><tbody>`)
				for _, fc := range fam.FontFaces {
					b.WriteString(`<tr>`)
					fmt.Fprintf(&b, `<td data-colname="File"><strong>%s</strong> (%d B)</td>`, html.EscapeString(fc.Filename), fc.SizeBytes)
					fmt.Fprintf(&b, `<td data-colname="Weight / Style"><code>%s %s</code> (<code>%s</code>)</td>`, html.EscapeString(fc.FontWeight), html.EscapeString(fc.FontStyle), html.EscapeString(fc.FontDisplay))
					fmt.Fprintf(&b, `<td data-colname="Format"><code>%s</code></td>`, html.EscapeString(fc.Format))
					fmt.Fprintf(&b, `<td data-colname="Hosted Asset"><a href="%s" target="_blank" rel="noopener"><code>%s</code></a></td>`, html.EscapeString(fc.SrcURL), html.EscapeString(fc.SrcURL))
					fmt.Fprintf(&b, `<td data-colname="Action"><form method="post" action="%s/fonts" class="inline-form" aria-labelledby="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="form_action" value="delete_face"><input type="hidden" name="font_family_id" value="%s"><input type="hidden" name="face_id" value="%s"><button type="submit" class="button-link button-link-delete">Remove</button></form></td>`,
						html.EscapeString(p.prefix), html.EscapeString(cardHeadingID), html.EscapeString(csrfToken), html.EscapeString(fam.ID), html.EscapeString(fc.ID))
					b.WriteString(`</tr>`)
				}
				b.WriteString(`</tbody></table></div>`)
			}
			b.WriteString(`</div></article>`)
		}
	}
	b.WriteString(`</div></div></div>`)
	return b.String()
}

// renderV27DiscussionHeuristicRowsHTML renders the Local Heuristic Spam Scorer & Disallowed Action controls
// inside `Settings -> Discussion` (`options-discussion.php`).
func renderV27DiscussionHeuristicRowsHTML(dc DiscussionSettings) string {
	var b strings.Builder
	chk := ""
	if dc.EnableHeuristicSpamScorer {
		chk = " checked"
	}
	threshold := dc.SpamAutoQuarantineScore
	if threshold <= 0 {
		threshold = 70
	}
	actTrash := dc.DisallowedAction == "trash"
	selSpam, selTrash := " checked", ""
	if actTrash {
		selSpam, selTrash = "", " checked"
	}

	b.WriteString(`<tr><th scope="row">Disallowed Action &amp; Local Spam Scorer</th><td><fieldset><legend class="screen-reader-text"><span>Disallowed Action and Local Heuristic Spam Scorer</span></legend>`)
	b.WriteString(`<p><strong>When a comment matches Disallowed Comment Keys:</strong></p>`)
	fmt.Fprintf(&b, `<p><input type="radio" id="disallowed_action_spam" name="disallowed_action" value="spam"%s> <label for="disallowed_action_spam">Mark as Spam (quarantine in Spam tab)</label><br>`, selSpam)
	fmt.Fprintf(&b, `<input type="radio" id="disallowed_action_trash" name="disallowed_action" value="trash"%s> <label for="disallowed_action_trash">Move immediately to Trash (WordPress 5.5+ <code>wp_check_comment_disallowed_list</code> behavior)</label></p>`, selTrash)
	fmt.Fprintf(&b, `<p><label for="enable_heuristic_spam_scorer" class="rg-switch-label"><input type="checkbox" id="enable_heuristic_spam_scorer" name="enable_heuristic_spam_scorer" value="1" switch%s> <span>Enable Zero-Dependency Local Heuristic Spam Scorer (BBCode/HTML link injection, URL flood, repeated-token stuffing)</span></label></p>`, chk)
	fmt.Fprintf(&b, `<p><label for="spam_auto_quarantine_score">Auto-quarantine as Spam at heuristic score &ge;</label> <input type="number" id="spam_auto_quarantine_score" name="spam_auto_quarantine_score" min="50" max="100" value="%d" class="small-text"> <span class="description">(0–100; scores 45..threshold are held in Pending moderation).</span></p>`,
		threshold)
	b.WriteString(`</fieldset></td></tr>`)
	return b.String()
}
