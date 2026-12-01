package admin

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// ============================================================================
// 1. `Tools -> Cron Events` (`/admin/tools/cron`) UI & Route Handler
// ============================================================================

func (p *Panel) serveWPCronToolsScreenHTTP(w http.ResponseWriter, r *http.Request, pr *Principal, csrfToken, flash, flashErr string) bool {
	ctx := r.Context()
	if err := p.checkCapability(ctx, pr, "tools.cron", "tools", "manage_options"); err != nil {
		writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
		return true
	}
	tid := effectiveTenantID(pr, true)
	cronURL := p.prefix + "/tools/cron"

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		switch r.FormValue("_intent") {
		case "run_now":
			ev, err := p.RunCronEventNow(ctx, pr, r.FormValue("event_id"))
			if err != nil {
				http.Redirect(w, r, cronURL+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, cronURL+"?flash="+url.QueryEscape(fmt.Sprintf("Executed %s: %s", ev.Hook, ev.LastSummary)), http.StatusSeeOther)
			return true
		case "tick_due":
			n := p.TickDueCronEvents(ctx, tid, time.Now().UTC())
			http.Redirect(w, r, cronURL+"?flash="+url.QueryEscape(fmt.Sprintf("Processed %d due cron event(s).", n)), http.StatusSeeOther)
			return true
		case "pause", "resume":
			paused := r.FormValue("_intent") == "pause"
			ev, err := p.SetCronEventPaused(ctx, pr, r.FormValue("event_id"), paused)
			if err != nil {
				http.Redirect(w, r, cronURL+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			verb := "Resumed"
			if paused {
				verb = "Paused"
			}
			http.Redirect(w, r, cronURL+"?flash="+url.QueryEscape(fmt.Sprintf("%s cron hook %s.", verb, ev.Hook)), http.StatusSeeOther)
			return true
		case "delete":
			if err := p.DeleteCronEvent(ctx, pr, r.FormValue("event_id")); err != nil {
				http.Redirect(w, r, cronURL+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, cronURL+"?flash="+url.QueryEscape("Deleted scheduled cron event."), http.StatusSeeOther)
			return true
		case "schedule":
			var nextRun time.Time
			if rawNext := strings.TrimSpace(r.FormValue("next_run_at")); rawNext != "" {
				if tm, err := parseFlexibleTime(rawNext); err == nil {
					nextRun = tm
				}
			}
			var args map[string]any
			if rawArgs := strings.TrimSpace(r.FormValue("args_json")); rawArgs != "" {
				if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
					http.Redirect(w, r, cronURL+"?err="+url.QueryEscape("Invalid JSON arguments: "+err.Error()), http.StatusSeeOther)
					return true
				}
			}
			ev, err := p.ScheduleCronEvent(ctx, pr, r.FormValue("hook"), r.FormValue("schedule"), nextRun, args)
			if err != nil {
				http.Redirect(w, r, cronURL+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, cronURL+"?flash="+url.QueryEscape(fmt.Sprintf("Scheduled %s (%s).", ev.Hook, ev.Schedule)), http.StatusSeeOther)
			return true
		}
	}

	filter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	if filter == "" {
		filter = "all"
	}
	lctx := p.buildV5LayoutContext(r, pr, "tools:cron", "Cron Events", csrfToken, flash, flashErr)
	lctx.Breadcrumbs = []uiBreadcrumb{
		{Label: "Dashboard", URL: p.prefix},
		{Label: "Tools", URL: p.prefix + "/tools"},
		{Label: "Cron Events"},
	}
	writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPCronEventsScreenHTML(tid, filter, csrfToken)))
	return true
}

func (p *Panel) renderWPCronEventsScreenHTML(tid, activeFilter, csrfToken string) string {
	cronURL := p.prefix + "/tools/cron"
	allEvents := p.ListCronEvents(tid, "all")
	filtered := p.ListCronEvents(tid, activeFilter)
	schedules := p.ListCronSchedules()
	missedPosts := p.MissedScheduledPostsCount(tid, time.Now().UTC())

	dueCnt, recCnt, onceCnt, pausedCnt := 0, 0, 0, 0
	now := time.Now().UTC()
	for _, ev := range allEvents {
		if ev.Paused {
			pausedCnt++
		} else if !ev.NextRunAt.After(now) {
			dueCnt++
		}
		if ev.IntervalSec > 0 && !ev.Paused {
			recCnt++
		} else if ev.IntervalSec == 0 {
			onceCnt++
		}
	}

	var b strings.Builder
	b.WriteString(`<div class="rg-wp-header-row"><h1 class="wp-heading-inline">WP-Cron Scheduled Events</h1> `)
	fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="tick_due"><button type="submit" class="page-title-action">Run Due Events Now (%d)</button></form>`,
		html.EscapeString(cronURL), html.EscapeString(csrfToken), dueCnt)
	b.WriteString(`</div><hr class="wp-header-end">`)

	if missedPosts > 0 {
		fmt.Fprintf(&b, `<div class="notice notice-warning" role="status"><p><strong>Missed Schedule Detected:</strong> %d scheduled post(s) are past their publication timestamp. Run <code>wp_scheduled_publish</code> below to publish them immediately.</p></div>`, missedPosts)
	}

	// Filter status views (`subsubsub`)
	b.WriteString(`<ul class="subsubsub">`)
	views := []struct {
		slug  string
		label string
		count int
	}{
		{"all", "All", len(allEvents)},
		{"due", "Due Now", dueCnt},
		{"recurring", "Recurring", recCnt},
		{"once", "Non-repeating", onceCnt},
		{"paused", "Paused", pausedCnt},
	}
	for idx, vw := range views {
		sep := " | "
		if idx == len(views)-1 {
			sep = ""
		}
		cls := ""
		aria := ""
		if activeFilter == vw.slug {
			cls = "current"
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<li><a href="%s?status=%s" class="%s"%s>%s <span class="count">(%d)</span></a>%s</li>`,
			html.EscapeString(cronURL), html.EscapeString(vw.slug), cls, aria, html.EscapeString(vw.label), vw.count, sep)
	}
	b.WriteString(`</ul>`)

	// Scheduled Events Responsive Table
	b.WriteString(`<div tabindex="0" role="region" aria-labelledby="rg-cron-events-caption" class="rg-responsive-table-wrap">`)
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><caption id="rg-cron-events-caption" class="screen-reader-text">Scheduled WP-Cron events</caption>`)
	b.WriteString(`<thead><tr><th scope="col">Hook</th><th scope="col">Schedule</th><th scope="col">Next Run (UTC)</th><th scope="col">Last Result</th><th scope="col">Actions</th></tr></thead><tbody>`)
	if len(filtered) == 0 {
		b.WriteString(`<tr><td colspan="5">No matching cron events.</td></tr>`)
	}
	for _, ev := range filtered {
		badge := `<span class="rg-wp-pill">Custom</span>`
		if ev.BuiltIn {
			badge = `<span class="rg-wp-pill">Core</span>`
		}
		if ev.Paused {
			badge += ` <span class="rg-wp-pill">Paused</span>`
		}
		descHTML := ""
		if ev.Description != "" {
			descHTML = `<p class="description">` + html.EscapeString(ev.Description) + `</p>`
		}
		argsHTML := ""
		if len(ev.Args) > 0 {
			rawArgs, _ := json.Marshal(ev.Args)
			argsHTML = `<div><code>` + html.EscapeString(string(rawArgs)) + `</code></div>`
		}
		lastSummary := "Never executed"
		if ev.LastRunAt != nil {
			lastSummary = fmt.Sprintf("%s (%s, %dms)", ev.LastSummary, ev.LastRunAt.UTC().Format("15:04:05"), ev.LastDurationMs)
		}
		fmt.Fprintf(&b, `<tr><th scope="row"><code>%s</code> %s%s%s</th>`,
			html.EscapeString(ev.Hook), badge, descHTML, argsHTML)
		fmt.Fprintf(&b, `<td data-colname="Schedule">%s (%ds)</td>`, html.EscapeString(ev.Schedule), ev.IntervalSec)
		fmt.Fprintf(&b, `<td data-colname="Next Run">%s</td>`, html.EscapeString(ev.NextRunAt.UTC().Format("2006-01-02 15:04:05")))
		fmt.Fprintf(&b, `<td data-colname="Last Result">%s</td>`, html.EscapeString(lastSummary))
		b.WriteString(`<td data-colname="Actions">`)
		fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="run_now"><input type="hidden" name="event_id" value="%s"><button type="submit" class="button button-small button-primary">Run Now</button></form> `,
			html.EscapeString(cronURL), html.EscapeString(csrfToken), html.EscapeString(ev.ID))
		pauseIntent, pauseLbl := "pause", "Pause"
		if ev.Paused {
			pauseIntent, pauseLbl = "resume", "Resume"
		}
		fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="%s"><input type="hidden" name="event_id" value="%s"><button type="submit" class="button button-small">%s</button></form> `,
			html.EscapeString(cronURL), html.EscapeString(csrfToken), pauseIntent, html.EscapeString(ev.ID), pauseLbl)
		if !ev.BuiltIn {
			fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete"><input type="hidden" name="event_id" value="%s"><button type="submit" class="button button-small delete">Delete</button></form>`,
				html.EscapeString(cronURL), html.EscapeString(csrfToken), html.EscapeString(ev.ID))
		}
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table></div>`)

	// Add Cron Event Form + Registered Schedules (`modern-web-guidance` `forms`: stacked labels, identifier autocorrect off, fieldset/legend)
	b.WriteString(`<div id="col-container" class="wp-clearfix"><div id="col-left"><div class="col-wrap"><div class="form-wrap">`)
	b.WriteString(`<h2 id="rg-add-cron-heading">Add New Cron Event</h2>`)
	fmt.Fprintf(&b, `<form id="rg-add-cron-form" method="post" action="%s" aria-labelledby="rg-add-cron-heading">`, html.EscapeString(cronURL))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="schedule">`, html.EscapeString(csrfToken))
	b.WriteString(`<fieldset><legend class="screen-reader-text">Event definition</legend>`)
	b.WriteString(`<div class="form-field"><label for="cron-hook">Hook Name <span aria-hidden="true">*</span></label>`)
	b.WriteString(`<input id="cron-hook" name="hook" type="text" required autocorrect="off" autocapitalize="none" spellcheck="false" aria-describedby="cron-hook-help" placeholder="app_nightly_index_rebuild">`)
	b.WriteString(`<p id="cron-hook-help" class="description">Lowercase snake_case identifier matching <code>RegisterCronHook</code>.</p></div>`)

	b.WriteString(`<div class="form-field"><label for="cron-schedule">Recurrence Schedule</label><select id="cron-schedule" name="schedule">`)
	for _, sc := range schedules {
		fmt.Fprintf(&b, `<option value="%s">%s (%ds)</option>`, html.EscapeString(sc.Slug), html.EscapeString(sc.Display), sc.IntervalSeconds)
	}
	b.WriteString(`</select></div>`)

	b.WriteString(`<div class="form-field"><label for="cron-next-run">Next Run (UTC, optional)</label>`)
	fmt.Fprintf(&b, `<input id="cron-next-run" name="next_run_at" type="datetime-local" value="%s"></div>`,
		html.EscapeString(now.Format("2006-01-02T15:04")))

	b.WriteString(`<div class="form-field"><label for="cron-args">JSON Arguments (optional)</label>`)
	b.WriteString(`<textarea id="cron-args" name="args_json" rows="3" autocorrect="off" autocapitalize="none" spellcheck="false" placeholder="{&quot;batch&quot;: 100}"></textarea></div>`)
	b.WriteString(`</fieldset><p class="submit"><button type="submit" class="button button-primary">Schedule Event</button></p></form>`)
	b.WriteString(`</div></div></div>`)

	b.WriteString(`<div id="col-right"><div class="col-wrap"><h2>Registered Cron Schedules</h2>`)
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col">Name</th><th scope="col">Display</th><th scope="col">Interval</th></tr></thead><tbody>`)
	for _, sc := range schedules {
		fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>%s</td><td>%d sec</td></tr>`,
			html.EscapeString(sc.Slug), html.EscapeString(sc.Display), sc.IntervalSeconds)
	}
	b.WriteString(`</tbody></table></div></div></div>`)
	return b.String()
}

// ============================================================================
// 2. Media Library Trash (`MEDIA_TRASH`), Regenerate Thumbnails & Attachment Page UI
// ============================================================================

func renderMediaV25ToolbarBannerHTML(prefix, mode, activeMIME string, activeCount, trashCount int, selected *MediaItem, sizes []MediaIntermediateSize, canDelete bool, csrfToken string) string {
	base := prefix + "/media"
	isTrashView := strings.EqualFold(activeMIME, "trash")

	var b strings.Builder
	b.WriteString(`<div class="rg-media-v25-bar">`)
	b.WriteString(`<ul class="subsubsub">`)
	allCls, trashCls := "", ""
	if !isTrashView {
		allCls = "current"
	} else {
		trashCls = "current"
	}
	fmt.Fprintf(&b, `<li><a href="%s?mode=%s" class="%s">All <span class="count">(%d)</span></a> | </li>`,
		html.EscapeString(base), html.EscapeString(mode), allCls, activeCount)
	fmt.Fprintf(&b, `<li><a href="%s?mode=%s&mime=trash" class="%s">Trash <span class="count">(%d)</span></a></li>`,
		html.EscapeString(base), html.EscapeString(mode), trashCls, trashCount)
	b.WriteString(`</ul>`)

	b.WriteString(`<div class="rg-inline-search-row">`)
	if isTrashView && canDelete && trashCount > 0 {
		fmt.Fprintf(&b, `<form method="post" action="%s/empty-trash" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_mode" value="%s"><button type="submit" class="button delete">Empty Trash</button></form>`,
			html.EscapeString(base), html.EscapeString(csrfToken), html.EscapeString(mode))
	} else {
		fmt.Fprintf(&b, `<form method="post" action="%s/regenerate-thumbnails" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_mode" value="%s"><button type="submit" class="button">Regenerate Thumbnails</button></form>`,
			html.EscapeString(base), html.EscapeString(csrfToken), html.EscapeString(mode))
	}
	b.WriteString(`</div></div>`)

	if isTrashView && selected != nil && canDelete {
		b.WriteString(`<div class="notice notice-info inline"><p>`)
		fmt.Fprintf(&b, `<strong>%s</strong> is in Media Trash. `, html.EscapeString(selected.Filename))
		fmt.Fprintf(&b, `<form method="post" action="%s/%s/restore" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_mode" value="%s"><button type="submit" class="button button-small button-primary">Restore from Trash</button></form> `,
			html.EscapeString(base), url.PathEscape(selected.ID), html.EscapeString(csrfToken), html.EscapeString(mode))
		fmt.Fprintf(&b, `<form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><input type="hidden" name="force" value="true"><input type="hidden" name="return_mode" value="%s"><button type="submit" class="button button-small delete">Delete Permanently</button></form>`,
			html.EscapeString(base), url.PathEscape(selected.ID), html.EscapeString(csrfToken), html.EscapeString(mode))
		b.WriteString(`</p></div>`)
	} else if !isTrashView && selected != nil {
		stem := Slugify(strings.TrimSuffix(selected.Filename, path.Ext(selected.Filename)))
		if stem == "" {
			stem = selected.ID
		}
		b.WriteString(`<div class="notice notice-info inline"><p>`)
		fmt.Fprintf(&b, `Attachment Page: <a href="/attachment/%s" target="_blank" rel="noopener"><code>/attachment/%s</code></a> `,
			html.EscapeString(stem), html.EscapeString(stem))
		if len(sizes) > 0 {
			var szLabels []string
			for _, sz := range sizes {
				szLabels = append(szLabels, fmt.Sprintf("%s (%d&times;%d)", html.EscapeString(sz.Name), sz.Width, sz.Height))
			}
			fmt.Fprintf(&b, `&middot; Intermediate sizes: %s `, strings.Join(szLabels, ", "))
		}
		fmt.Fprintf(&b, `<form method="post" action="%s/regenerate-thumbnails" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="media_id" value="%s"><input type="hidden" name="return_mode" value="%s"><button type="submit" class="button button-small">Regenerate Derivatives</button></form> `,
			html.EscapeString(base), html.EscapeString(csrfToken), html.EscapeString(selected.ID), html.EscapeString(mode))
		if canDelete {
			fmt.Fprintf(&b, `<form method="post" action="%s/%s/trash" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_mode" value="%s"><button type="submit" class="button button-small delete">Move to Trash</button></form>`,
				html.EscapeString(base), url.PathEscape(selected.ID), html.EscapeString(csrfToken), html.EscapeString(mode))
		}
		b.WriteString(`</p></div>`)
	}
	return b.String()
}

// renderPublicAttachmentPageHTML renders WordPress `attachment.php` (`/attachment/{slug_or_id}` & `/?attachment_id={id}`).
func (p *Panel) renderPublicAttachmentPageHTML(tid string, m MediaItem, pathHref func(string) string) string {
	title := firstNonEmpty(m.Title, m.Filename)
	alt := firstNonEmpty(m.AltText, title)
	sizes := p.GetMediaIntermediateSizes(tid, m)
	refs := p.FindMediaUsage(tid, m.ID)

	var b strings.Builder
	b.WriteString(`<article class="wp-block-constrained wp-attachment-entry">`)
	b.WriteString(`<header class="wp-entry-header"><span class="wp-post-format-badge">Attachment</span>`)
	fmt.Fprintf(&b, `<h1 class="wp-entry-title">%s</h1>`, html.EscapeString(title))
	b.WriteString(`<div class="wp-block-post-meta">`)
	if !m.CreatedAt.IsZero() {
		fmt.Fprintf(&b, `<time datetime="%s">%s</time> &middot; `, m.CreatedAt.UTC().Format(time.RFC3339), m.CreatedAt.UTC().Format("January 2, 2006"))
	}
	fmt.Fprintf(&b, `<span><code>%s</code> (%d bytes)</span>`, html.EscapeString(m.MIMEType), m.SizeBytes)
	if m.Width > 0 && m.Height > 0 {
		fmt.Fprintf(&b, ` &middot; <span>%d &times; %d px</span>`, m.Width, m.Height)
	}
	b.WriteString(`</div></header>`)

	// Hero attachment presentation: apply `fetchpriority="high"` without `loading="lazy"` on LCP image per `modern-web-guidance` `optimize-image-priority`!
	b.WriteString(`<figure class="wp-caption aligncenter wp-attachment-figure">`)
	lowMIME := strings.ToLower(m.MIMEType)
	switch {
	case strings.HasPrefix(lowMIME, "image/"):
		w, h := max(1, m.Width), max(1, m.Height)
		var srcsetParts []string
		for _, sz := range sizes {
			if IsSafeHrefOrSrc(sz.URL) {
				srcsetParts = append(srcsetParts, fmt.Sprintf("%s %dw", html.EscapeString(sz.URL), sz.Width))
			}
		}
		if len(srcsetParts) > 0 {
			srcsetParts = append(srcsetParts, fmt.Sprintf("%s %dw", html.EscapeString(m.URL), w))
			fmt.Fprintf(&b, `<picture class="wp-responsive-picture"><source srcset="%s" sizes="(max-width: 960px) 100vw, 960px"><img class="wp-attachment-hero-img" src="%s" alt="%s" width="%d" height="%d" fetchpriority="high" decoding="async"></picture>`,
				strings.Join(srcsetParts, ", "), html.EscapeString(m.URL), html.EscapeString(alt), w, h)
		} else {
			fmt.Fprintf(&b, `<img class="wp-attachment-hero-img" src="%s" alt="%s" width="%d" height="%d" fetchpriority="high" decoding="async">`,
				html.EscapeString(m.URL), html.EscapeString(alt), w, h)
		}
	case strings.HasPrefix(lowMIME, "audio/"):
		fmt.Fprintf(&b, `<audio controls preload="metadata"><source src="%s" type="%s"></audio>`, html.EscapeString(m.URL), html.EscapeString(m.MIMEType))
	case strings.HasPrefix(lowMIME, "video/"):
		w, h := max(640, m.Width), max(360, m.Height)
		fmt.Fprintf(&b, `<video controls width="%d" height="%d" preload="metadata"><source src="%s" type="%s"></video>`, w, h, html.EscapeString(m.URL), html.EscapeString(m.MIMEType))
	default:
		fmt.Fprintf(&b, `<p><a class="wp-site-btn" href="%s" download="%s">Download %s</a></p>`,
			html.EscapeString(m.URL), html.EscapeString(m.Filename), html.EscapeString(m.Filename))
	}
	if strings.TrimSpace(m.Caption) != "" {
		fmt.Fprintf(&b, `<figcaption class="wp-caption-text">%s</figcaption>`, html.EscapeString(m.Caption))
	}
	b.WriteString(`</figure>`)

	if strings.TrimSpace(m.Description) != "" {
		fmt.Fprintf(&b, `<div class="wp-entry-content"><p>%s</p></div>`, html.EscapeString(m.Description))
	}

	if len(refs) > 0 {
		b.WriteString(`<section class="wp-attachment-backlinks"><h2>Published In</h2><ul>`)
		for _, ref := range refs {
			if ref.Status != StatusPublished {
				continue
			}
			it, _, err := p.GetContent(tid, ref.ContentType, ref.ContentID)
			if err != nil {
				continue
			}
			fullURL := p.FormatConfiguredPostPermalink("http://placeholder.local", tid, it)
			relHref := pathHref("/posts/" + it.Slug)
			if u, uErr := url.Parse(fullURL); uErr == nil {
				if u.RawQuery != "" {
					relHref = pathHref(u.Path) + "?" + u.RawQuery
				} else {
					relHref = pathHref(u.Path)
				}
			}
			fmt.Fprintf(&b, `<li><a href="%s">%s</a></li>`, html.EscapeString(relHref), html.EscapeString(it.Title))
		}
		b.WriteString(`</ul></section>`)
	}

	b.WriteString(`</article>`)
	return b.String()
}
