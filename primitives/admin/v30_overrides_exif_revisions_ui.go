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
// V30 Admin UI & HTTP Route Handlers (Strict CSP: 0 inline styles, 0 inline JS)
// 1. `/admin/tools/regenerate-thumbnails` (Bulk Regenerate Thumbnails + EXIF Privacy Scrubber)
// 2. `/admin/revisions-studio` (Word-Level Visual Diff Studio + Scheduled Updates + Pre-Publish Checklists)
// ============================================================================

func (p *Panel) serveWPRegenerateThumbnailsScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 2 || segs[0] != "tools" || segs[1] != "regenerate-thumbnails" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "media.regenerate", "media", "upload_files"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		var err error
		msg := "Media thumbnails updated."
		switch r.FormValue("_intent") {
		case "regenerate":
			rep, rErr := p.RegenerateMediaThumbnails(ctx, pr, r.FormValue("media_id"))
			err = rErr
			if err == nil {
				msg = fmt.Sprintf("Regenerated %d derivative size(s) across %d image(s) (%d non-image skipped).", rep.SizesGenerated, rep.Updated, rep.SkippedNonImage)
			}
		case "save_privacy":
			_, err = p.SaveMediaPrivacyConfig(ctx, pr, MediaPrivacyConfig{
				AutoScrubGPSAndPIIOnUpload: r.FormValue("auto_scrub_gps") == "1",
				StripAllEXIFOnUpload:       r.FormValue("strip_all_exif") == "1",
				PreserveColorProfiles:      r.FormValue("preserve_color_profiles") == "1",
			})
			msg = "Saved Media EXIF/IPTC privacy scrubber policy."
		}
		target := p.prefix + "/tools/regenerate-thumbnails"
		if err != nil {
			http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, target+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "tools:regenerate-thumbnails", "Regenerate Thumbnails & EXIF Privacy", csrfToken, flash, flashErr)
	body := p.renderWPRegenerateThumbnailsScreenHTML(r, tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPRegenerateThumbnailsScreenHTML(r *http.Request, tid, csrfToken string) string {
	ctx := r.Context()
	mdSet := p.GetMediaLibrarySettings(tid)
	privCfg := p.GetMediaPrivacyConfig(tid)
	var items []MediaItem
	if p.media != nil {
		items, _ = p.media.List(ctx, tid, "")
	}
	trashMap := p.loadMediaTrashMap(tid)
	var activeImages []MediaItem
	verifiedCount := 0
	for _, it := range items {
		if _, trashed := trashMap[it.ID]; trashed {
			continue
		}
		if strings.HasPrefix(strings.ToLower(it.MIMEType), "image/") {
			activeImages = append(activeImages, it)
			mTarget := ObjectMetaTarget{Kind: "media", Subtype: it.MIMEType, ObjectID: it.ID, TenantID: tid}
			if meta := p.GetObjectMeta(tid, mTarget); meta != nil && meta["_wp_intermediate_sizes"] != nil {
				verifiedCount++
			}
		}
	}
	maxVal := max(1, len(activeImages))
	curVal := verifiedCount
	if len(activeImages) == 0 {
		curVal = 1
	}

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v30-regen">`)
	b.WriteString(`<h1 class="wp-heading-inline">Regenerate Thumbnails &amp; EXIF Privacy Scrubber</h1><hr class="wp-header-end">`)

	// 1. Batch Progress & Regenerate Controls (`modern-web-guidance` `progress`: native `<progress>` with separate label & polite status, zero inner fallback text)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-regen-h"><div class="postbox-header"><h2 id="rg-regen-h" class="hndle">Batch Thumbnail &amp; Responsive Size Regeneration</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<p>Configured <strong>Settings &rarr; Media</strong> dimensions: Thumbnail <code>%d&times;%d</code> (crop=%v), Medium <code>%d&times;%d</code>, Large <code>%d&times;%d</code>.</p>`,
		mdSet.ThumbnailWidth, mdSet.ThumbnailHeight, mdSet.ThumbnailCrop,
		mdSet.MediumMaxWidth, mdSet.MediumMaxHeight, mdSet.LargeMaxWidth, mdSet.LargeMaxHeight)

	b.WriteString(`<div class="rg-v30-progress-block">`)
	fmt.Fprintf(&b, `<label for="rg-regen-progress" id="rg-regen-progress-lbl">Derivative Coverage: <strong>%d / %d</strong> image attachment(s) synchronized</label>`,
		verifiedCount, len(activeImages))
	fmt.Fprintf(&b, `<progress id="rg-regen-progress" class="rg-v30-progress" value="%d" max="%d"></progress>`, curVal, maxVal)
	fmt.Fprintf(&b, `<p id="rg-regen-status" role="status" class="description">%d active image(s) ready in Media Library.</p>`, len(activeImages))
	b.WriteString(`</div>`)

	fmt.Fprintf(&b, `<form method="post" action="%s/tools/regenerate-thumbnails" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="regenerate">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<label for="rg-regen-target">Scope: </label><select id="rg-regen-target" name="media_id"><option value="">All Active Images</option>`)
	for _, im := range activeImages {
		fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`, html.EscapeString(im.ID), html.EscapeString(firstNonEmpty(im.Title, im.Filename)), html.EscapeString(im.ID))
	}
	b.WriteString(`</select> <button type="submit" class="button button-primary">Regenerate Thumbnails</button></form>`)
	b.WriteString(`</div></section>`)

	// 2. EXIF / IPTC / GPS Privacy Scrubber Policy (`modern-web-guidance` `switch`: `<input type="checkbox" switch>`)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-exif-h"><div class="postbox-header"><h2 id="rg-exif-h" class="hndle">EXIF / IPTC / GPS Upload Privacy Scrubber</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/tools/regenerate-thumbnails"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_privacy">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-v30-switch-stack">`)
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="auto_scrub_gps" value="1"%s> <span>Automatically strip GPS coordinates, IPTC, XMP, and comment PII on upload</span></label>`,
		chkAttr(privCfg.AutoScrubGPSAndPIIOnUpload))
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="strip_all_exif" value="1"%s> <span>Strip all camera EXIF headers (Make, Model, Software, DateTime) on upload</span></label>`,
		chkAttr(privCfg.StripAllEXIFOnUpload))
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="preserve_color_profiles" value="1"%s> <span>Preserve embedded ICC / sRGB color profiles during lossless scrubbing</span></label>`,
		chkAttr(privCfg.PreserveColorProfiles))
	b.WriteString(`</div><p><button type="submit" class="button button-primary">Save Privacy Policy</button></p></form></div></section>`)

	// 3. Image Inventory & EXIF Status Table (`optimize-image-priority`: `loading="lazy"` alone on below-the-fold thumbnails)
	if len(activeImages) > 0 {
		b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-regen-inv-cap" class="rg-dv-table-wrapper"><table class="wp-list-table widefat striped rg-dv-table"><caption id="rg-regen-inv-cap" class="screen-reader-text">Media derivatives and EXIF privacy status</caption><thead><tr><th scope="col">Preview</th><th scope="col">Attachment</th><th scope="col">EXIF / Privacy</th><th scope="col">Intermediate Sizes</th></tr></thead><tbody>`)
		for _, im := range activeImages {
			mTarget := ObjectMetaTarget{Kind: "media", Subtype: im.MIMEType, ObjectID: im.ID, TenantID: tid}
			meta := p.GetObjectMeta(tid, mTarget)
			privStatus := "Clean"
			if meta != nil && meta["_wp_exif_scrubbed"] == true {
				privStatus = "Scrubbed PII/GPS"
			}
			sizes := p.GetMediaIntermediateSizes(tid, im)
			var sizeLabels []string
			for _, sz := range sizes {
				sizeLabels = append(sizeLabels, fmt.Sprintf("%s (%dx%d)", sz.Name, sz.Width, sz.Height))
			}
			fmt.Fprintf(&b, `<tr><td><img src="%s" alt="%s" width="64" height="48" loading="lazy" decoding="async"></td>`,
				html.EscapeString(im.URL), html.EscapeString(firstNonEmpty(im.AltText, im.Filename)))
			fmt.Fprintf(&b, `<th scope="row" class="rg-dv-row-header"><strong>%s</strong><br><code>%s</code></th>`,
				html.EscapeString(firstNonEmpty(im.Title, im.Filename)), html.EscapeString(im.MIMEType))
			fmt.Fprintf(&b, `<td><span class="rg-status-pill">%s</span></td>`, html.EscapeString(privStatus))
			fmt.Fprintf(&b, `<td>%s</td></tr>`, html.EscapeString(firstNonEmpty(strings.Join(sizeLabels, ", "), "Pending")))
		}
		b.WriteString(`</tbody></table></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// ============================================================================
// 2. Unified Revisions Visual Diff Studio, Scheduled Live Updates &
// Pre-Publish Editorial / Accessibility Checklists (`/admin/revisions-studio`)
// ============================================================================

func (p *Panel) serveWPRevisionsStudioScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) != 1 || segs[0] != "revisions-studio" || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "cms.list", "cms", "edit_posts"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		var err error
		msg := "Updated Revisions Studio."
		switch r.FormValue("_intent") {
		case "schedule_live_update":
			cType := firstNonEmpty(r.FormValue("content_type"), "post")
			cID := strings.TrimSpace(r.FormValue("content_id"))
			schedRaw := strings.TrimSpace(r.FormValue("scheduled_at"))
			schedAt, tErr := time.Parse(time.RFC3339, schedRaw)
			if tErr != nil {
				schedAt, tErr = time.Parse("2006-01-02T15:04", schedRaw)
			}
			if tErr != nil {
				err = fmt.Errorf("invalid scheduled_at timestamp %q (use YYYY-MM-DDTHH:MM or RFC3339)", schedRaw)
			} else {
				var blks []ContentBlock
				if bodyTxt := strings.TrimSpace(r.FormValue("new_body")); bodyTxt != "" {
					blks = []ContentBlock{{Type: "paragraph", Text: bodyTxt}}
				}
				upd, sErr := p.SchedulePublishedContentUpdate(ctx, pr, cType, cID, schedAt, ContentInput{
					Title:   r.FormValue("new_title"),
					Excerpt: r.FormValue("new_excerpt"),
					Blocks:  blks,
				}, r.FormValue("change_note"))
				err = sErr
				if err == nil {
					msg = fmt.Sprintf("Scheduled live update %s for %s.", upd.ID, upd.ScheduledAt.Format("2006-01-02 15:04 UTC"))
				}
			}
		case "apply_due_updates":
			applied, aErr := p.ApplyDueScheduledContentUpdates(ctx, pr, time.Now().UTC())
			err = aErr
			msg = fmt.Sprintf("Applied %d due scheduled live update(s).", len(applied))
		case "save_checklist":
			minWords, _ := strconv.Atoi(r.FormValue("min_word_count"))
			_, err = p.SavePrePublishChecklistConfig(ctx, pr, PrePublishChecklistConfig{
				EnforceOnPublish:                r.FormValue("enforce_on_publish") == "1",
				MinWordCount:                    minWords,
				RequireExcerpt:                  r.FormValue("require_excerpt") == "1",
				RequireAltTextOnImages:          r.FormValue("require_alt_text") == "1",
				DisallowSkippedHeadingHierarchy: r.FormValue("disallow_skipped_headings") == "1",
				RequireTaxonomyTermForPosts:     r.FormValue("require_term") == "1",
			})
			msg = "Saved pre-publish editorial & accessibility checklist."
		}
		target := p.prefix + "/revisions-studio"
		if err != nil {
			http.Redirect(w, r, target+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, target+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
		return true
	}

	lctx := p.buildV5LayoutContext(r, pr, "revisions-studio", "Revisions Visual Diff Studio", csrfToken, flash, flashErr)
	body := p.renderWPRevisionsStudioScreenHTML(r, tid, csrfToken)
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, body))
	return true
}

func (p *Panel) renderWPRevisionsStudioScreenHTML(r *http.Request, tid, csrfToken string) string {
	kind := firstNonEmpty(r.URL.Query().Get("kind"), "post")
	entityID := strings.TrimSpace(r.URL.Query().Get("id"))
	fromRev := strings.TrimSpace(r.URL.Query().Get("from"))
	toRev := strings.TrimSpace(r.URL.Query().Get("to"))

	posts := p.ListContent(tid, "post", "", "")
	pages := p.ListContent(tid, "page", "", "")
	templates := p.ListThemeTemplates(tid, "")
	navs := p.ListWPNavigations(tid)
	if entityID == "" {
		switch kind {
		case "post":
			if len(posts) > 0 {
				entityID = posts[0].ID
			}
		case "page":
			if len(pages) > 0 {
				entityID = pages[0].ID
			}
		case "wp_template":
			if len(templates) > 0 {
				entityID = templates[0].Slug
			}
		case "wp_navigation":
			if len(navs) > 0 {
				entityID = navs[0].ID
			}
		}
	}

	var b strings.Builder
	b.WriteString(`<div class="wrap rg-v30-revisions-studio">`)
	b.WriteString(`<h1 class="wp-heading-inline">Revisions Diff Studio, Scheduled Updates &amp; Checklists</h1><hr class="wp-header-end">`)

	// 1. Unified Word-Level Diff Viewer (`color`: semantic `<ins>`/`<del>` + `+`/`−` markers + borders for Forced Colors Mode)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-diff-h"><div class="postbox-header"><h2 id="rg-diff-h" class="hndle">Unified Word-Level Visual Diff Studio</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="get" action="%s/revisions-studio" class="rg-v29-inline-grid">`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<label>Entity Kind <select name="kind"><option value="post"%s>Post</option><option value="page"%s>Page</option><option value="wp_template"%s>FSE Template</option><option value="wp_navigation"%s>Navigation</option></select></label>`,
		selAttr(kind == "post"), selAttr(kind == "page"), selAttr(kind == "wp_template"), selAttr(kind == "wp_navigation"))
	fmt.Fprintf(&b, `<label>Entity ID / Slug <input type="text" name="id" value="%s" placeholder="Post ID or Template Slug"></label>`, html.EscapeString(entityID))
	fmt.Fprintf(&b, `<label>From Rev <input type="text" name="from" value="%s" placeholder="auto"></label>`, html.EscapeString(fromRev))
	fmt.Fprintf(&b, `<label>To Rev <input type="text" name="to" value="%s" placeholder="latest"></label>`, html.EscapeString(toRev))
	b.WriteString(`<div><button type="submit" class="button button-primary">Compare Revisions</button></div></form>`)

	if entityID != "" {
		if diff, err := p.DiffUnifiedEntityRevisions(tid, kind, entityID, fromRev, toRev); err == nil {
			fmt.Fprintf(&b, `<div class="rg-diff-summary-bar"><strong>%s</strong> &mdash; <code>%s</code> &rarr; <code>%s</code> &middot; <span class="rg-diff-stat-add">+%d added</span> &middot; <span class="rg-diff-stat-del">&minus;%d removed</span></div>`,
				html.EscapeString(diff.Title), html.EscapeString(diff.FromLabel), html.EscapeString(diff.ToLabel), diff.AddedWords, diff.RemovedWords)
			b.WriteString(diff.DiffHTML)
		} else {
			fmt.Fprintf(&b, `<p class="description">Select an existing %s entry to view word-level changes (%s).</p>`, html.EscapeString(kind), html.EscapeString(err.Error()))
		}
	}
	b.WriteString(`</div></section>`)

	// 2. Scheduled Updates to Already-Published Content (`accessible-error-announcement`: `aria-invalid="false"` + `data-error`, no SSR `aria-describedby`)
	schedList := p.ListScheduledContentUpdates(tid, true)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-sched-upd-h"><div class="postbox-header"><h2 id="rg-sched-upd-h" class="hndle">Scheduled Updates on Live Published Entries</h2></div><div class="inside">`)
	b.WriteString(`<p class="description">Queue a future revision replacement on a published post or page while keeping the current version live until the scheduled timestamp arrives.</p>`)
	fmt.Fprintf(&b, `<form method="post" action="%s/revisions-studio" class="rg-v29-inline-grid"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="schedule_live_update">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<label>Content Type <select name="content_type"><option value="post">post</option><option value="page">page</option></select></label>`)
	b.WriteString(`<div><label for="rg-sched-cid">Published Entry ID</label><input type="text" id="rg-sched-cid" name="content_id" required aria-invalid="false" data-error="rg-sched-cid-err" placeholder="cnt_..."><span id="rg-sched-cid-err" class="rg-field-error-msg">Enter the ID of the live published entry.</span></div>`)
	b.WriteString(`<div><label for="rg-sched-at">Publish Update At (UTC)</label><input type="text" id="rg-sched-at" name="scheduled_at" required aria-invalid="false" data-error="rg-sched-at-err" placeholder="2026-12-15T09:00:00Z"><span id="rg-sched-at-err" class="rg-field-error-msg">Provide an ISO-8601 UTC timestamp.</span></div>`)
	b.WriteString(`<label>Updated Title <input type="text" name="new_title" placeholder="Updated headline"></label>`)
	b.WriteString(`<label>Updated Body <input type="text" name="new_body" placeholder="Replacement paragraph"></label>`)
	b.WriteString(`<label>Change Note <input type="text" name="change_note" placeholder="Embargo lift"></label>`)
	b.WriteString(`<div><button type="submit" class="button button-primary">Schedule Live Update</button></div></form>`)
	fmt.Fprintf(&b, `<p><form method="post" action="%s/revisions-studio" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="apply_due_updates"><button type="submit" class="button">Apply Due Scheduled Updates Now</button></form></p>`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))

	if len(schedList) > 0 {
		b.WriteString(`<table class="wp-list-table widefat striped"><caption class="screen-reader-text">Scheduled content updates</caption><thead><tr><th scope="col">ID</th><th scope="col">Target</th><th scope="col">Scheduled UTC</th><th scope="col">Note</th><th scope="col">Status</th></tr></thead><tbody>`)
		for _, su := range schedList {
			st := "Pending"
			if su.Applied {
				st = "Applied"
			}
			fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td><code>%s/%s</code></td><td>%s</td><td>%s</td><td><span class="rg-status-pill">%s</span></td></tr>`,
				html.EscapeString(su.ID), html.EscapeString(su.ContentType), html.EscapeString(su.ContentID),
				html.EscapeString(su.ScheduledAt.Format(time.RFC3339)), html.EscapeString(su.ChangeNote), st)
		}
		b.WriteString(`</tbody></table>`)
	}
	b.WriteString(`</div></section>`)

	// 3. Configurable Pre-Publish Editorial & Accessibility Checklist (`switch` + `accessible-error-announcement`)
	chkCfg := p.GetPrePublishChecklistConfig(tid)
	b.WriteString(`<section class="postbox rg-v29-card" aria-labelledby="rg-chk-h"><div class="postbox-header"><h2 id="rg-chk-h" class="hndle">Pre-Publish Editorial &amp; Accessibility Checklist Gates</h2></div><div class="inside">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/revisions-studio"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="save_checklist">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-v30-switch-stack">`)
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="enforce_on_publish" value="1"%s> <span><strong>Enforce checklist gates when publishing</strong> (drafts always save freely)</span></label>`,
		chkAttr(chkCfg.EnforceOnPublish))
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="require_excerpt" value="1"%s> <span>Require non-empty summary excerpt</span></label>`,
		chkAttr(chkCfg.RequireExcerpt))
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="require_alt_text" value="1"%s> <span>Require descriptive <code>alt</code> text on all image blocks (WCAG 1.1.1)</span></label>`,
		chkAttr(chkCfg.RequireAltTextOnImages))
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="disallow_skipped_headings" value="1"%s> <span>Disallow skipped heading levels such as H1 &rarr; H4 (WCAG 1.3.1)</span></label>`,
		chkAttr(chkCfg.DisallowSkippedHeadingHierarchy))
	fmt.Fprintf(&b, `<label class="rg-v30-switch-row"><input type="checkbox" switch name="require_term" value="1"%s> <span>Require at least one assigned Category or Tag on Posts</span></label>`,
		chkAttr(chkCfg.RequireTaxonomyTermForPosts))
	b.WriteString(`</div>`)
	fmt.Fprintf(&b, `<p><label for="rg-chk-min-words">Minimum Word Count: </label><input type="number" id="rg-chk-min-words" name="min_word_count" min="0" max="50000" value="%d" class="small-text" aria-invalid="false" data-error="rg-min-words-err"><span id="rg-min-words-err" class="rg-field-error-msg">Minimum word count must be between 0 and 50,000.</span></p>`,
		chkCfg.MinWordCount)
	b.WriteString(`<p><button type="submit" class="button button-primary">Save Pre-Publish Checklist</button></p></form></div></section>`)
	b.WriteString(`<div id="rg-v30-error-announcer" class="screen-reader-text" aria-live="polite"></div>`)
	b.WriteString(`</div>`)
	return b.String()
}

func chkAttr(cond bool) string {
	if cond {
		return " checked"
	}
	return ""
}
