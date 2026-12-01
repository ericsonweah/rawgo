package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Revisions Side-by-Side Diff Viewer UI (revision.php)
// ============================================================================

type revisionSliderStop struct {
	Index    int    `json:"index"`
	Revision int    `json:"revision"`
	Author   string `json:"author"`
	Date     string `json:"date"`
	Href     string `json:"href"`
}

func formatRelativeTimeAgo(ts time.Time) string {
	if ts.IsZero() {
		return "just now"
	}
	d := time.Since(ts)
	switch {
	case d < time.Minute:
		return "less than a minute ago"
	case d < time.Hour:
		mins := int(d.Minutes())
		if mins == 1 {
			return "1 min ago"
		}
		return fmt.Sprintf("%d mins ago", mins)
	case d < 24*time.Hour:
		hrs := int(d.Hours())
		if hrs == 1 {
			return "1 hour ago"
		}
		return fmt.Sprintf("%d hours ago", hrs)
	default:
		days := int(d.Hours() / 24)
		if days == 1 {
			return "1 day ago"
		}
		return fmt.Sprintf("%d days ago", days)
	}
}

func (p *Panel) renderWPRevisionsScreenHTML(tid string, ct ContentTypeSpec, comp RevisionComparison, csrfToken string) string {
	cmsBase := p.prefix + "/cms/" + ct.Slug
	editorHref := fmt.Sprintf("%s/%s", cmsBase, url.PathEscape(comp.Item.ID))
	revBase := editorHref + "/revisions"

	toSliderIdx := len(comp.Revisions) - 1
	var stops []revisionSliderStop
	for idx, rv := range comp.Revisions {
		if rv.Revision == comp.ToRev.Revision {
			toSliderIdx = idx
		}
		auth := p.resolveAuthorDisplayName(tid, rv.AuthorID)
		href := fmt.Sprintf("%s?to=%d", revBase, rv.Revision)
		stops = append(stops, revisionSliderStop{
			Index:    idx,
			Revision: rv.Revision,
			Author:   auth,
			Date:     rv.CreatedAt.UTC().Format("Jan 2, 2006 @ 15:04"),
			Href:     href,
		})
	}
	stopsJSON, _ := json.Marshal(stops)

	var b strings.Builder
	fmt.Fprintf(&b, `<div id="rg-revisions-app" class="revisions" data-rg-revisions-stops="%s">`, html.EscapeString(string(stopsJSON)))
	fmt.Fprintf(&b, `<h1 class="long-header">Compare Revisions of &#8220;<a href="%s">%s</a>&#8221;</h1>`,
		html.EscapeString(editorHref), html.EscapeString(comp.Item.Title))
	fmt.Fprintf(&b, `<p class="rg-return-to-post"><a href="%s">&larr; Go to editor</a></p>`, html.EscapeString(editorHref))

	// Revisions Control Frame (.revisions-control-frame)
	b.WriteString(`<div class="revisions-control-frame"><div class="revisions-controls">`)

	// Top bar: Compare any two revisions toggle + Previous / Slider / Next
	b.WriteString(`<div class="revisions-TopBar">`)
	if len(comp.Revisions) > 2 {
		toggleHref := fmt.Sprintf("%s?to=%d&compare_two=1", revBase, comp.ToRev.Revision)
		chk := ""
		if comp.CompareTwo {
			chk = " checked"
			toggleHref = fmt.Sprintf("%s?to=%d", revBase, comp.ToRev.Revision)
		}
		fmt.Fprintf(&b, `<div class="revisions-checkbox"><label><input type="checkbox" class="compare-two-revisions" data-rg-rev-compare-two="%s"%s> Compare any two revisions</label></div>`,
			html.EscapeString(toggleHref), chk)
	}

	b.WriteString(`<div class="revisions-previous">`)
	if comp.PrevToRev > 0 {
		prevHref := fmt.Sprintf("%s?to=%d", revBase, comp.PrevToRev)
		if comp.CompareTwo && comp.FromRev != nil {
			prevHref += fmt.Sprintf("&from=%d&compare_two=1", comp.FromRev.Revision)
		}
		fmt.Fprintf(&b, `<a class="button" href="%s">Previous</a>`, html.EscapeString(prevHref))
	} else {
		b.WriteString(`<button type="button" class="button" disabled>Previous</button>`)
	}
	b.WriteString(`</div>`)

	maxStop := max(0, len(comp.Revisions)-1)
	valText := fmt.Sprintf("Revision v%d by %s (%s)", comp.ToRev.Revision, comp.ToAuthorName, comp.ToRev.CreatedAt.UTC().Format("Jan 2, 2006 15:04 UTC"))
	b.WriteString(`<div class="wp-slider-wrap">`)
	b.WriteString(`<label for="rg-revision-slider" class="screen-reader-text">Select revision to inspect</label>`)
	fmt.Fprintf(&b, `<input type="range" id="rg-revision-slider" class="rg-revision-range" min="0" max="%d" step="1" value="%d" aria-valuetext="%s" data-rg-revision-slider="true">`,
		maxStop, toSliderIdx, html.EscapeString(valText))
	fmt.Fprintf(&b, `<div id="rg-revision-slider-readout" class="rg-revision-readout">Showing revision <strong>v%d</strong> of <strong>%d</strong></div>`,
		comp.ToRev.Revision, len(comp.Revisions))
	b.WriteString(`</div>`)

	b.WriteString(`<div class="revisions-next">`)
	if comp.NextToRev > 0 {
		nextHref := fmt.Sprintf("%s?to=%d", revBase, comp.NextToRev)
		if comp.CompareTwo && comp.FromRev != nil {
			nextHref += fmt.Sprintf("&from=%d&compare_two=1", comp.FromRev.Revision)
		}
		fmt.Fprintf(&b, `<a class="button" href="%s">Next</a>`, html.EscapeString(nextHref))
	} else {
		b.WriteString(`<button type="button" class="button" disabled>Next</button>`)
	}
	b.WriteString(`</div></div>`) // .revisions-TopBar

	if comp.CompareTwo && len(comp.Revisions) > 1 {
		fmt.Fprintf(&b, `<form method="get" action="%s" class="rg-compare-two-form"><input type="hidden" name="compare_two" value="1">`, html.EscapeString(revBase))
		b.WriteString(`<label for="rev-from-sel">From:</label> <select id="rev-from-sel" name="from">`)
		curFromNum := 0
		if comp.FromRev != nil {
			curFromNum = comp.FromRev.Revision
		}
		for _, rv := range comp.Revisions {
			sel := ""
			if rv.Revision == curFromNum {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%d"%s>v%d &mdash; %s (%s)</option>`,
				rv.Revision, sel, rv.Revision, html.EscapeString(p.resolveAuthorDisplayName(tid, rv.AuthorID)), html.EscapeString(rv.CreatedAt.UTC().Format("2006-01-02 15:04")))
		}
		b.WriteString(`</select> <label for="rev-to-sel">To:</label> <select id="rev-to-sel" name="to">`)
		for _, rv := range comp.Revisions {
			sel := ""
			if rv.Revision == comp.ToRev.Revision {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%d"%s>v%d &mdash; %s (%s)</option>`,
				rv.Revision, sel, rv.Revision, html.EscapeString(p.resolveAuthorDisplayName(tid, rv.AuthorID)), html.EscapeString(rv.CreatedAt.UTC().Format("2006-01-02 15:04")))
		}
		b.WriteString(`</select> <button type="submit" class="button">Compare</button></form>`)
	}

	// Author & Timestamp Meta Bar (.revisions-meta)
	b.WriteString(`<div class="revisions-meta"><div class="diff-meta diff-meta-from">`)
	if comp.FromRev != nil {
		fmt.Fprintf(&b, `<div class="author-card">%s<div class="author-info"><span class="byline"><strong>Removed / Previous:</strong> Revision v%d by <span class="author-name">%s</span></span><span class="time-ago">%s (%s)</span></div></div>`,
			wpMenuSVG("avatar"), comp.FromRev.Revision, html.EscapeString(comp.FromAuthorName),
			html.EscapeString(formatRelativeTimeAgo(comp.FromRev.CreatedAt)),
			html.EscapeString(comp.FromRev.CreatedAt.UTC().Format("Jan 2, 2006 @ 15:04 UTC")))
	} else {
		b.WriteString(`<div class="author-card"><div class="author-info"><span class="byline">Initial revision (no prior version)</span></div></div>`)
	}
	b.WriteString(`</div><div class="diff-meta diff-meta-to">`)
	noteBadge := ""
	if comp.ToRev.ChangeNote != "" {
		noteBadge = ` &mdash; <em>` + html.EscapeString(comp.ToRev.ChangeNote) + `</em>`
	}
	isCurrent := comp.ToRev.Revision == comp.Item.CurrentRevision
	curBadge := ""
	if isCurrent {
		curBadge = ` <span class="rg-wp-pill">Current Revision</span>`
	}
	fmt.Fprintf(&b, `<div class="author-card">%s<div class="author-info"><span class="byline"><strong>Revision v%d</strong>%s by <span class="author-name">%s</span>%s</span><span class="time-ago">%s (%s)</span></div>`,
		wpMenuSVG("avatar"), comp.ToRev.Revision, curBadge, html.EscapeString(comp.ToAuthorName), noteBadge,
		html.EscapeString(formatRelativeTimeAgo(comp.ToRev.CreatedAt)),
		html.EscapeString(comp.ToRev.CreatedAt.UTC().Format("Jan 2, 2006 @ 15:04 UTC")))
	if isCurrent {
		b.WriteString(`<button type="button" class="restore-revision button button-primary" disabled>Restore This Revision</button>`)
	} else {
		fmt.Fprintf(&b, `<form method="post" action="%s/%s/rollback" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="revision" value="%d"><button type="submit" class="restore-revision button button-primary">Restore This Revision</button></form>`,
			html.EscapeString(cmsBase), url.PathEscape(comp.Item.ID), html.EscapeString(csrfToken), comp.ToRev.Revision)
	}
	b.WriteString(`</div></div></div>`) // .revisions-meta
	b.WriteString(`</div></div>`)       // .revisions-control-frame

	// Side-by-Side Diff Frame (.revisions-diff-frame)
	b.WriteString(`<div class="revisions-diff-frame"><div class="revisions-diff">`)
	if !comp.HasAnyDiff && comp.FromRev != nil {
		b.WriteString(`<div class="notice notice-info inline"><p>These revisions are identical.</p></div>`)
	}
	for idx, fld := range comp.Fields {
		capID := fmt.Sprintf("rg-rev-field-%d-%s", idx, Slugify(fld.Key))
		fmt.Fprintf(&b, `<div class="rg-rev-field-block"><h3 id="%s">%s</h3>`, html.EscapeString(capID), html.EscapeString(fld.Label))
		fmt.Fprintf(&b, `<div tabindex="0" role="region" aria-labelledby="%s" class="rg-responsive-table-wrap">`, html.EscapeString(capID))
		b.WriteString(`<table class="diff"><colgroup><col class="content diffsplit left"><col class="content diffsplit middle"><col class="content diffsplit right"></colgroup><thead><tr><th scope="col">Removed / Previous</th><th scope="col" aria-hidden="true"></th><th scope="col">Added / Selected</th></tr></thead><tbody>`)
		for _, row := range fld.Rows {
			leftCls := "diff-context"
			leftSign := " "
			switch row.LeftOp {
			case "delete":
				leftCls = "diff-deletedline"
				leftSign = "&minus;"
			case "empty":
				leftCls = "diff-empty"
				leftSign = ""
			}
			rightCls := "diff-context"
			rightSign := " "
			switch row.RightOp {
			case "insert":
				rightCls = "diff-addedline"
				rightSign = "+"
			case "empty":
				rightCls = "diff-empty"
				rightSign = ""
			}
			fmt.Fprintf(&b, `<tr><td class="%s" data-colname="Previous"><span class="diff-marker" aria-hidden="true">%s</span><span class="diff-line-body">%s</span></td><td class="diff-divider" aria-hidden="true"></td><td class="%s" data-colname="Selected"><span class="diff-marker" aria-hidden="true">%s</span><span class="diff-line-body">%s</span></td></tr>`,
				leftCls, leftSign, row.LeftHTML, rightCls, rightSign, row.RightHTML)
		}
		b.WriteString(`</tbody></table></div></div>`)
	}
	b.WriteString(`</div></div></div>`)
	return b.String()
}

// ============================================================================
// 2. Comments Inline Quick Edit & In-Place Reply UI (edit-comments.php)
// ============================================================================

func renderCommentsV18Body(
	prefix string,
	res CommentListResult,
	q CommentQuery,
	editComment *Comment,
	parentAuthorNames map[string]string,
	postCommentCounts map[string]int,
	csrfToken string,
	metaBoxesHTML ...string,
) string {
	base := prefix + "/comments"
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Comments</h1><hr class="wp-header-end">`)

	if editComment != nil {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Edit Comment"))
		b.WriteString(`<div class="inside">`)
		fmt.Fprintf(&b, `<form method="post" action="%s/%s/edit" data-rg-acf-form-scope="true"><input type="hidden" name="_csrf" value="%s">`,
			html.EscapeString(base), url.PathEscape(editComment.ID), html.EscapeString(csrfToken))
		b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="ec-name">Name</label></th><td><input id="ec-name" class="regular-text" type="text" name="author_name" value="%s" required></td></tr>`, html.EscapeString(editComment.AuthorName))
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="ec-email">Email</label></th><td><input id="ec-email" class="regular-text" type="email" name="author_email" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></td></tr>`, html.EscapeString(editComment.AuthorEmail))
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="ec-url">URL</label></th><td><input id="ec-url" class="regular-text" type="url" name="author_url" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></td></tr>`, html.EscapeString(editComment.AuthorURL))
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="ec-body">Comment</label></th><td><textarea id="ec-body" name="body" rows="5" class="large-text" required>%s</textarea></td></tr>`, html.EscapeString(editComment.Body))
		b.WriteString(`<tr><th scope="row"><label for="ec-st">Status</label></th><td><select id="ec-st" name="status">`)
		for _, pair := range [][2]string{{"approved", "Approved"}, {"pending", "Pending"}, {"spam", "Spam"}, {"trash", "Trash"}} {
			sel := ""
			if editComment.Status == pair[0] {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, pair[0], sel, pair[1])
		}
		b.WriteString(`</select></td></tr></tbody></table>`)
		if len(metaBoxesHTML) > 0 && metaBoxesHTML[0] != "" {
			b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
			b.WriteString(metaBoxesHTML[0])
			b.WriteString(`</div>`)
		}
		fmt.Fprintf(&b, `<p class="submit"><button type="submit" class="button button-primary">Update Comment</button> <a class="button" href="%s">Cancel</a></p></form></div></div>`, html.EscapeString(base))
	}

	// Status tabs (.subsubsub)
	b.WriteString(`<ul class="subsubsub">`)
	tabs := []struct {
		Key   string
		Label string
		Count int
		Show  bool
	}{
		{"", "All", res.Counts.All, true},
		{"mine", "Mine", res.Counts.Mine, res.Counts.Mine > 0 || q.Status == "mine"},
		{"pending", "Pending", res.Counts.Pending, true},
		{"approved", "Approved", res.Counts.Approved, true},
		{"spam", "Spam", res.Counts.Spam, true},
		{"trash", "Trash", res.Counts.Trash, true},
	}
	first := true
	for _, tb := range tabs {
		if !tb.Show {
			continue
		}
		if !first {
			b.WriteString(` | </li>`)
		}
		first = false
		cls := ""
		if (tb.Key == "" && (q.Status == "" || q.Status == "all")) || q.Status == tb.Key {
			cls = ` class="current" aria-current="page"`
		}
		href := base
		if tb.Key != "" {
			href = base + "?status=" + tb.Key
		}
		fmt.Fprintf(&b, `<li><a href="%s"%s>%s <span class="count">(%d)</span></a>`, html.EscapeString(href), cls, tb.Label, tb.Count)
	}
	b.WriteString(`</li></ul>`)

	// Search Comments
	fmt.Fprintf(&b, `<search><form method="get" action="%s"><p class="search-box">`, html.EscapeString(base))
	if q.Status != "" {
		fmt.Fprintf(&b, `<input type="hidden" name="status" value="%s">`, html.EscapeString(q.Status))
	}
	fmt.Fprintf(&b, `<label class="screen-reader-text" for="comment-search-input">Search Comments:</label><input type="search" id="comment-search-input" name="q" value="%s"><button type="submit" id="search-submit" class="button">Search Comments</button></p></form></search>`,
		html.EscapeString(q.Search))

	writeBulkOptions := func() {
		b.WriteString(`<option value="">Bulk actions</option>`)
		switch q.Status {
		case "spam":
			b.WriteString(`<option value="unspam">Not spam</option><option value="delete_permanently">Delete permanently</option>`)
		case "trash":
			b.WriteString(`<option value="spam">Mark as spam</option><option value="restore">Restore</option><option value="delete_permanently">Delete permanently</option>`)
		default:
			b.WriteString(`<option value="pending">Unapprove</option><option value="approved">Approve</option><option value="spam">Mark as spam</option><option value="trash">Move to Trash</option>`)
		}
	}

	// Top .tablenav
	b.WriteString(`<div class="tablenav top"><div class="tablenav-left">`)
	fmt.Fprintf(&b, `<form id="rg-cmt-bulk-form" method="post" action="%s/bulk" class="actions bulkactions"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true">`,
		html.EscapeString(base), html.EscapeString(csrfToken))
	b.WriteString(`<label for="bulk-action-selector-top" class="screen-reader-text">Select bulk action</label><select id="bulk-action-selector-top" name="action">`)
	writeBulkOptions()
	b.WriteString(`</select><button type="submit" id="doaction" class="button action">Apply</button></form>`)

	emptyCnt := 0
	if q.Status == "spam" {
		emptyCnt = res.Counts.Spam
	} else if q.Status == "trash" {
		emptyCnt = res.Counts.Trash
	}
	if (q.Status == "spam" || q.Status == "trash") && emptyCnt > 0 {
		btnTxt := "Empty Trash"
		if q.Status == "spam" {
			btnTxt = "Empty Spam"
		}
		fmt.Fprintf(&b, `<form method="post" action="%s/empty" class="actions"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="bucket" value="%s"><button type="submit" id="delete_all" class="button apply" data-rg-confirm="Permanently delete all %s comments?">%s</button></form>`,
			html.EscapeString(base), html.EscapeString(csrfToken), html.EscapeString(q.Status), html.EscapeString(q.Status), btnTxt)
	}
	b.WriteString(`</div>`)
	renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
		return fmt.Sprintf("%s?status=%s&page=%d", base, url.QueryEscape(q.Status), pg)
	})
	b.WriteString(`</div>`)

	b.WriteString(`<table class="wp-list-table widefat fixed striped table-view-list comments"><thead><tr>`)
	b.WriteString(`<td class="manage-column column-cb check-column"><input id="cb-select-all-1" type="checkbox" data-rg-select-all=".rg-cmt-check" aria-label="Select all comments"></td>`)
	b.WriteString(`<th scope="col" class="manage-column column-author">Author</th><th scope="col" class="manage-column column-comment column-primary">Comment</th><th scope="col" class="manage-column column-response">In response to</th><th scope="col" class="manage-column column-date">Submitted on</th>`)
	b.WriteString(`</tr></thead><tbody id="the-comment-list">`)
	if len(res.Items) == 0 {
		b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="5">No comments found.</td></tr>`)
	}
	for _, c := range res.Items {
		trCls := "comment"
		if c.Status == "pending" {
			trCls += " unapproved"
		} else if c.Status == "approved" {
			trCls += " approved"
		}
		qeID := "qe-cmt-" + c.ID
		replyID := "reply-" + c.ID
		rowDOMID := "comment-" + c.ID

		fmt.Fprintf(&b, `<tr id="%s" class="%s">`, html.EscapeString(rowDOMID), trCls)
		fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-cmt-check" form="rg-cmt-bulk-form" name="ids" value="%s" aria-label="Select comment by %s"></th>`,
			html.EscapeString(c.ID), html.EscapeString(c.AuthorName))

		// Author column
		b.WriteString(`<td class="author column-author" data-colname="Author"><div class="rg-comment-author-cell">`)
		b.WriteString(wpMenuSVG("avatar"))
		b.WriteString(`<div><strong>`)
		b.WriteString(html.EscapeString(c.AuthorName))
		b.WriteString(`</strong>`)
		if c.AuthorURL != "" {
			fmt.Fprintf(&b, `<br><a href="%s" rel="external nofollow ugc" target="_blank">%s</a>`, html.EscapeString(c.AuthorURL), html.EscapeString(c.AuthorURL))
		}
		if c.AuthorEmail != "" {
			fmt.Fprintf(&b, `<br><a href="mailto:%s">%s</a>`, html.EscapeString(c.AuthorEmail), html.EscapeString(c.AuthorEmail))
		}
		if c.AuthorIP != "" {
			fmt.Fprintf(&b, `<br><a class="rg-comment-ip" href="%s?q=%s">%s</a>`, html.EscapeString(base), url.QueryEscape(c.AuthorIP), html.EscapeString(c.AuthorIP))
		}
		b.WriteString(`</div></div></td>`)

		// Comment column + Threaded Parent Reference + Row Actions
		b.WriteString(`<td class="comment column-comment has-row-actions column-primary" data-colname="Comment">`)
		if c.ParentID != "" {
			pAuthor := parentAuthorNames[c.ParentID]
			if pAuthor == "" {
				pAuthor = "earlier comment"
			}
			fmt.Fprintf(&b, `<p class="rg-in-reply-to">In reply to <strong>%s</strong></p>`, html.EscapeString(pAuthor))
		}
		fmt.Fprintf(&b, `<div class="comment-body-text"><p>%s</p></div>`, html.EscapeString(c.Body))
		if c.Meta != nil {
			rule := strings.TrimSpace(fmt.Sprint(c.Meta["_moderation_rule"]))
			score := intFromSetting(c.Meta["_spam_score"], 0)
			if (rule != "" && rule != "<nil>" && rule != "approved") || score >= 25 {
				fmt.Fprintf(&b, `<p class="description"><span class="rg-status-pill">Rule: %s (Spam Score: %d/100)</span></p>`,
					html.EscapeString(firstNonEmpty(rule, "heuristic")), score)
			}
		}
		b.WriteString(`<div class="row-actions">`)
		switch c.Status {
		case "spam":
			fmt.Fprintf(&b, `<span class="unspam"><form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="approve"><button type="submit" class="button-link">Not Spam</button></form></span> | `,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
			fmt.Fprintf(&b, `<span class="delete"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete this comment permanently?">Delete Permanently</button></form></span>`,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
		case "trash":
			fmt.Fprintf(&b, `<span class="spam"><form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="spam"><button type="submit" class="button-link">Spam</button></form></span> | `,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
			fmt.Fprintf(&b, `<span class="untrash"><form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="restore"><button type="submit" class="button-link">Restore</button></form></span> | `,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
			fmt.Fprintf(&b, `<span class="delete"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete this comment permanently?">Delete Permanently</button></form></span>`,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
		default:
			if c.Status != "approved" {
				fmt.Fprintf(&b, `<span class="approve"><form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="approved"><button type="submit" class="button-link">Approve</button></form></span> | `,
					html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
			} else {
				fmt.Fprintf(&b, `<span class="unapprove"><form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="pending"><button type="submit" class="button-link">Unapprove</button></form></span> | `,
					html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
			}
			fmt.Fprintf(&b, `<span class="reply hide-if-no-js"><button type="button" class="button-link" data-rg-quick-edit-toggle="%s" aria-expanded="false">Reply</button> | </span>`,
				html.EscapeString(replyID))
			fmt.Fprintf(&b, `<span class="quickedit hide-if-no-js"><button type="button" class="button-link editinline" data-rg-quick-edit-toggle="%s" aria-expanded="false">Quick&nbsp;Edit</button> | </span>`,
				html.EscapeString(qeID))
			fmt.Fprintf(&b, `<span class="edit"><a href="%s?edit=%s">Edit</a></span> | `,
				html.EscapeString(base), url.QueryEscape(c.ID))
			fmt.Fprintf(&b, `<span class="spam"><form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="spam"><button type="submit" class="button-link">Spam</button></form></span> | `,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
			fmt.Fprintf(&b, `<span class="trash"><form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="trash"><button type="submit" class="button-link">Trash</button></form></span>`,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
		}
		b.WriteString(`</div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`)

		// In response to column
		cType := c.ContentType
		if cType == "" {
			cType = "post"
		}
		cTitle := c.ContentTitle
		if cTitle == "" {
			cTitle = c.ContentID
		}
		totalPostCmts := 0
		if postCommentCounts != nil {
			totalPostCmts = postCommentCounts[c.ContentID]
		}
		fmt.Fprintf(&b, `<td class="response column-response" data-colname="In response to"><div class="response-links"><a href="%s/cms/%s/%s" class="comments-edit-item-link"><strong>%s</strong></a><br><a href="%s/preview?type=%s&amp;id=%s" class="comments-view-item-link">View Post</a>`,
			html.EscapeString(prefix), url.PathEscape(cType), url.PathEscape(c.ContentID), html.EscapeString(cTitle),
			html.EscapeString(prefix), url.QueryEscape(cType), url.QueryEscape(c.ContentID))
		if totalPostCmts > 0 {
			fmt.Fprintf(&b, ` <span class="post-com-count-wrapper"><a href="%s?content_id=%s" class="post-com-count">%d</a></span>`,
				html.EscapeString(base), url.QueryEscape(c.ContentID), totalPostCmts)
		}
		b.WriteString(`</div></td>`)

		fmt.Fprintf(&b, `<td class="date column-date" data-colname="Submitted on">%s</td></tr>`,
			html.EscapeString(c.CreatedAt.Format("2006/01/02 at 3:04 pm")))

		// 1) Inline Quick Edit Row (tr#qe-cmt-{id}.inline-edit-row, replaces parent row while open)
		if c.Status != "spam" && c.Status != "trash" {
			fmt.Fprintf(&b, `<tr id="%s" class="inline-edit-row rg-comment-inline-row" data-parent-row="%s" hidden><td colspan="5" class="colspanchange">`,
				html.EscapeString(qeID), html.EscapeString(rowDOMID))
			fmt.Fprintf(&b, `<form method="post" action="%s/%s/quick-edit" class="rg-comment-qe-form"><input type="hidden" name="_csrf" value="%s">`,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
			b.WriteString(`<fieldset><legend class="inline-edit-legend">Edit Comment</legend>`)
			b.WriteString(`<div class="rg-comment-qe-author-grid">`)
			fmt.Fprintf(&b, `<label><span>Name</span><input type="text" name="author_name" value="%s" required></label>`, html.EscapeString(c.AuthorName))
			fmt.Fprintf(&b, `<label><span>Email</span><input type="email" name="author_email" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></label>`, html.EscapeString(c.AuthorEmail))
			fmt.Fprintf(&b, `<label><span>URL</span><input type="url" name="author_url" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></label>`, html.EscapeString(c.AuthorURL))
			b.WriteString(`</div>`)
			fmt.Fprintf(&b, `<label class="rg-comment-qe-body-label"><span class="screen-reader-text">Comment text</span><textarea name="body" rows="4" class="large-text" required>%s</textarea></label>`,
				html.EscapeString(c.Body))
			fmt.Fprintf(&b, `<div class="inline-edit-save submit"><button type="button" class="button cancel" data-rg-quick-edit-cancel="%s">Cancel</button><button type="submit" class="button button-primary save">Update Comment</button></div>`,
				html.EscapeString(qeID))
			b.WriteString(`</fieldset></form></td></tr>`)

			// 2) In-Place Threaded Reply Row (tr#reply-{id}.inline-edit-row — stays visible beneath the comment row!)
			replySubmitLbl := "Reply"
			if c.Status != "approved" {
				replySubmitLbl = "Approve and Reply"
			}
			fmt.Fprintf(&b, `<tr id="%s" class="inline-edit-row rg-comment-reply-row" hidden><td colspan="5" class="colspanchange">`,
				html.EscapeString(replyID))
			fmt.Fprintf(&b, `<form method="post" action="%s/%s/reply" class="rg-comment-qe-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="content_id" value="%s">`,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(c.ContentID))
			fmt.Fprintf(&b, `<fieldset><legend class="inline-edit-legend">Reply to Comment by %s</legend>`, html.EscapeString(c.AuthorName))
			b.WriteString(`<label class="rg-comment-qe-body-label"><span class="screen-reader-text">Reply text</span><textarea name="body" rows="4" class="large-text" placeholder="Write your reply..." required></textarea></label>`)
			fmt.Fprintf(&b, `<div class="inline-edit-save submit"><button type="button" class="button cancel" data-rg-quick-edit-cancel="%s">Cancel</button><button type="submit" class="button button-primary save">%s</button></div>`,
				html.EscapeString(replyID), replySubmitLbl)
			b.WriteString(`</fieldset></form></td></tr>`)
		}
	}
	b.WriteString(`</tbody><tfoot><tr><td class="manage-column column-cb check-column"><input id="cb-select-all-2" type="checkbox" data-rg-select-all=".rg-cmt-check" aria-label="Select all comments"></td><th scope="col">Author</th><th scope="col" class="column-primary">Comment</th><th scope="col">In response to</th><th scope="col">Submitted on</th></tr></tfoot></table>`)

	// Bottom .tablenav
	b.WriteString(`<div class="tablenav bottom"><div class="tablenav-left"><div class="actions bulkactions">`)
	b.WriteString(`<label for="bulk-action-selector-bottom" class="screen-reader-text">Select bulk action</label><select id="bulk-action-selector-bottom" form="rg-cmt-bulk-form" name="action2">`)
	writeBulkOptions()
	b.WriteString(`</select><button type="submit" id="doaction2" form="rg-cmt-bulk-form" class="button action">Apply</button></div></div>`)
	renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
		return fmt.Sprintf("%s?status=%s&page=%d", base, url.QueryEscape(q.Status), pg)
	})
	b.WriteString(`</div>`)
	return b.String()
}

// ============================================================================
// 3. Settings -> Reading, Writing & Discussion 1:1 Native WordPress Screens
// ============================================================================

func renderV18SettingsNavTabs(prefix, activeSlug string, groups []SettingsGroup) string {
	var b strings.Builder
	b.WriteString(`<nav class="nav-tab-wrapper wp-clearfix" aria-label="Settings sections">`)
	for _, g := range groups {
		cls := "nav-tab"
		aria := ""
		if g.Slug == activeSlug {
			cls += " nav-tab-active"
			aria = ` aria-current="page"`
		}
		fmt.Fprintf(&b, `<a class="%s" href="%s/settings?group=%s"%s>%s</a>`,
			cls, html.EscapeString(prefix), url.QueryEscape(g.Slug), aria, html.EscapeString(g.Title))
	}
	fmt.Fprintf(&b, `<a class="nav-tab" href="%s/privacy">Privacy</a>`, html.EscapeString(prefix))
	b.WriteString(`</nav>`)
	return b.String()
}

func (p *Panel) renderWPReadingSettingsScreenHTML(tid string, groups []SettingsGroup, verr *ValidationError, csrfToken string) string {
	rd := p.GetReadingSettings(tid)
	pages := p.ListContent(tid, "page", string(StatusPublished), "")

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Reading Settings</h1><hr class="wp-header-end">`)
	b.WriteString(renderV18SettingsNavTabs(p.prefix, "reading", groups))

	if verr != nil && len(verr.Errors) > 0 {
		for k, msgs := range verr.Errors {
			fmt.Fprintf(&b, `<div class="notice notice-error"><p><strong>%s:</strong> %s</p></div>`,
				html.EscapeString(k), html.EscapeString(strings.Join(msgs, "; ")))
		}
	}

	fmt.Fprintf(&b, `<form method="post" action="%s/settings/reading" data-rg-reading-settings-form="true"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)

	// Row 1: Your homepage displays
	b.WriteString(`<tr><th scope="row">Your homepage displays</th><td id="front-static-pages"><fieldset><legend class="screen-reader-text"><span>Your homepage displays</span></legend>`)
	chkPosts, chkPage := " checked", ""
	if rd.ShowOnFront == "page" {
		chkPosts, chkPage = "", " checked"
	}
	fmt.Fprintf(&b, `<p><input id="show_on_front_posts" name="show_on_front" type="radio" value="posts" class="tog" data-rg-front-radio="posts"%s> <label for="show_on_front_posts">Your latest posts</label></p>`, chkPosts)
	fmt.Fprintf(&b, `<p><input id="show_on_front_page" name="show_on_front" type="radio" value="page" class="tog" data-rg-front-radio="page"%s> <label for="show_on_front_page">A static page (select below)</label></p>`, chkPage)

	b.WriteString(`<ul class="rg-front-page-sublist"><li><label for="page_on_front">Homepage:</label> <select name="page_on_front" id="page_on_front" data-rg-static-page-select="true"><option value="">&mdash; Select &mdash;</option>`)
	for _, pg := range pages {
		sel := ""
		if rd.PageOnFront == pg.Slug || rd.PageOnFront == pg.ID {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(pg.Slug), sel, html.EscapeString(pg.Title))
	}
	b.WriteString(`</select></li>`)
	b.WriteString(`<li><label for="page_for_posts">Posts page:</label> <select name="page_for_posts" id="page_for_posts" data-rg-static-page-select="true"><option value="">&mdash; Select &mdash;</option>`)
	for _, pg := range pages {
		sel := ""
		if rd.PageForPosts == pg.Slug || rd.PageForPosts == pg.ID {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(pg.Slug), sel, html.EscapeString(pg.Title))
	}
	b.WriteString(`</select></li></ul>`)
	if len(pages) == 0 {
		fmt.Fprintf(&b, `<p class="description">Publish at least one <a href="%s/cms/page/new">Page</a> to assign a static homepage or posts page.</p>`, html.EscapeString(p.prefix))
	}
	b.WriteString(`</fieldset></td></tr>`)

	// Row 2: Blog pages show at most
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="posts_per_page">Blog pages show at most</label></th><td><input name="posts_per_page" type="number" step="1" min="1" max="200" id="posts_per_page" value="%d" class="small-text"> posts</td></tr>`, rd.PostsPerPage)

	// Row 3: Syndication feeds show the most recent
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="posts_per_rss">Syndication feeds show the most recent</label></th><td><input name="posts_per_rss" type="number" step="1" min="1" max="200" id="posts_per_rss" value="%d" class="small-text"> items</td></tr>`, rd.PostsPerRSS)

	// Row 4: For each post in a feed, include
	rssFullChk, rssExcChk := " checked", ""
	if rd.RSSUseExcerpt {
		rssFullChk, rssExcChk = "", " checked"
	}
	b.WriteString(`<tr><th scope="row">For each post in a feed, include</th><td><fieldset><legend class="screen-reader-text"><span>For each post in a feed, include</span></legend>`)
	fmt.Fprintf(&b, `<p><input id="rss_use_excerpt_0" name="rss_use_excerpt" type="radio" value="0"%s> <label for="rss_use_excerpt_0">Full text</label><br>`, rssFullChk)
	fmt.Fprintf(&b, `<input id="rss_use_excerpt_1" name="rss_use_excerpt" type="radio" value="1"%s> <label for="rss_use_excerpt_1">Excerpt</label></p>`, rssExcChk)
	b.WriteString(`<p class="description">Your theme determines how content is displayed in browsers.</p></fieldset></td></tr>`)

	// Row 5: Search engine visibility
	noIndexChk := ""
	if rd.DiscourageSearchEngines {
		noIndexChk = " checked"
	}
	b.WriteString(`<tr class="option-site-visibility"><th scope="row">Search engine visibility</th><td><fieldset><legend class="screen-reader-text"><span>Search engine visibility</span></legend>`)
	fmt.Fprintf(&b, `<input name="discourage_search_engines" type="checkbox" id="blog_public" value="1"%s> <label for="blog_public">Discourage search engines from indexing this site</label>`, noIndexChk)
	b.WriteString(`<p class="description">It is up to search engines to honor this request (emits <code>noindex, nofollow</code> and <code>Disallow: /</code> in <code>/robots.txt</code>).</p></fieldset></td></tr>`)

	b.WriteString(`</tbody></table><p class="submit"><button type="submit" id="submit" class="button button-primary">Save Changes</button></p></form>`)
	return b.String()
}

func (p *Panel) renderWPWritingSettingsScreenHTML(tid string, groups []SettingsGroup, verr *ValidationError, csrfToken string) string {
	wr := p.GetWritingSettings(tid)
	cats := p.ListTerms(tid, "category")

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Writing Settings</h1><hr class="wp-header-end">`)
	b.WriteString(renderV18SettingsNavTabs(p.prefix, "writing", groups))

	if verr != nil && len(verr.Errors) > 0 {
		for k, msgs := range verr.Errors {
			fmt.Fprintf(&b, `<div class="notice notice-error"><p><strong>%s:</strong> %s</p></div>`,
				html.EscapeString(k), html.EscapeString(strings.Join(msgs, "; ")))
		}
	}

	fmt.Fprintf(&b, `<form method="post" action="%s/settings/writing"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)

	// Default Post Category
	b.WriteString(`<tr><th scope="row"><label for="default_category">Default Post Category</label></th><td><select name="default_post_category" id="default_category">`)
	hasUncat := false
	for _, ct := range cats {
		if ct.Slug == "uncategorized" {
			hasUncat = true
			break
		}
	}
	if !hasUncat {
		sel := ""
		if wr.DefaultPostCategory == "" || wr.DefaultPostCategory == "uncategorized" {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="uncategorized"%s>Uncategorized</option>`, sel)
	}
	for _, ct := range cats {
		sel := ""
		if wr.DefaultPostCategory == ct.Slug || wr.DefaultPostCategory == ct.ID {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(ct.Slug), sel, html.EscapeString(ct.Name))
	}
	b.WriteString(`</select></td></tr>`)

	// Default Post Format
	b.WriteString(`<tr><th scope="row"><label for="default_post_format">Default Post Format</label></th><td><select name="default_post_format" id="default_post_format">`)
	for _, pf := range [][2]string{
		{"standard", "Standard"},
		{"aside", "Aside"},
		{"chat", "Chat"},
		{"gallery", "Gallery"},
		{"link", "Link"},
		{"image", "Image"},
		{"quote", "Quote"},
		{"status", "Status"},
		{"video", "Video"},
		{"audio", "Audio"},
	} {
		sel := ""
		if wr.DefaultPostFormat == pf[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, pf[0], sel, pf[1])
	}
	b.WriteString(`</select></td></tr>`)

	// Default Editor for all users
	blkChk, clsChk := " checked", ""
	if wr.DefaultEditor == "classic" {
		blkChk, clsChk = "", " checked"
	}
	b.WriteString(`<tr><th scope="row">Default editor for all users</th><td><fieldset><legend class="screen-reader-text"><span>Default editor for all users</span></legend>`)
	fmt.Fprintf(&b, `<p><input type="radio" id="editor-block" name="default_editor" value="block"%s> <label for="editor-block">Block editor</label><br>`, blkChk)
	fmt.Fprintf(&b, `<input type="radio" id="editor-classic" name="default_editor" value="classic"%s> <label for="editor-classic">Classic editor</label></p></fieldset></td></tr>`, clsChk)

	swYes, swNo := " checked", ""
	if !wr.AllowEditorSwitch {
		swYes, swNo = "", " checked"
	}
	b.WriteString(`<tr><th scope="row">Allow users to switch editors</th><td><fieldset><legend class="screen-reader-text"><span>Allow users to switch editors</span></legend>`)
	fmt.Fprintf(&b, `<p><input type="radio" id="allow-switch-yes" name="allow_editor_switch" value="1"%s> <label for="allow-switch-yes">Yes</label><br>`, swYes)
	fmt.Fprintf(&b, `<input type="radio" id="allow-switch-no" name="allow_editor_switch" value="0"%s> <label for="allow-switch-no">No</label></p></fieldset></td></tr>`, swNo)

	// Default Compose Status & Autosave Interval
	b.WriteString(`<tr><th scope="row"><label for="default_post_status">Default Compose Status</label></th><td><select name="default_post_status" id="default_post_status">`)
	for _, st := range [][2]string{{"draft", "Draft"}, {"in_review", "Pending Review"}} {
		sel := ""
		if wr.DefaultPostStatus == st[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, st[0], sel, st[1])
	}
	b.WriteString(`</select></td></tr>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="autosave_interval_seconds">Autosave Interval</label></th><td><input type="number" class="small-text" id="autosave_interval_seconds" name="autosave_interval_seconds" min="5" max="600" value="%d"> seconds</td></tr>`, wr.AutosaveIntervalSeconds)
	b.WriteString(`</tbody></table>`)

	// Post via email
	b.WriteString(`<h2 class="title">Post via email</h2><p>To post to RawGo by email, set up a dedicated mail account with POP3/IMAP access. Any mail received at this address will be posted.</p>`)
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="mailserver_url">Mail Server</label></th><td><input name="mailserver_url" type="text" id="mailserver_url" value="%s" class="regular-text code" autocorrect="off" autocapitalize="none" spellcheck="false"> <label for="mailserver_port">Port</label> <input name="mailserver_port" type="number" id="mailserver_port" value="%d" class="small-text"></td></tr>`,
		html.EscapeString(wr.MailServerURL), wr.MailServerPort)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="mailserver_login">Login Name</label></th><td><input name="mailserver_login" type="text" id="mailserver_login" value="%s" class="regular-text" autocorrect="off" autocapitalize="none" spellcheck="false"></td></tr>`,
		html.EscapeString(wr.MailServerLogin))
	b.WriteString(`<tr><th scope="row"><label for="default_email_category">Default Mail Category</label></th><td><select name="default_email_category" id="default_email_category">`)
	if !hasUncat {
		fmt.Fprintf(&b, `<option value="uncategorized">Uncategorized</option>`)
	}
	for _, ct := range cats {
		sel := ""
		if wr.DefaultEmailCategory == ct.Slug || wr.DefaultEmailCategory == ct.ID {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(ct.Slug), sel, html.EscapeString(ct.Name))
	}
	b.WriteString(`</select></td></tr></tbody></table>`)

	// Update Services
	b.WriteString(`<h2 class="title"><label for="ping_sites">Update Services</label></h2><p>When you publish a new post, RawGo can notify the following site update services. Separate multiple service URLs with line breaks.</p>`)
	fmt.Fprintf(&b, `<textarea name="ping_sites" id="ping_sites" class="large-text code" rows="3">%s</textarea>`, html.EscapeString(wr.PingSites))

	b.WriteString(`<p class="submit"><button type="submit" id="submit" class="button button-primary">Save Changes</button></p></form>`)
	return b.String()
}

func (p *Panel) renderWPDiscussionSettingsScreenHTML(tid string, groups []SettingsGroup, verr *ValidationError, csrfToken string) string {
	dc := p.GetDiscussionSettings(tid)
	chk := func(on bool) string {
		if on {
			return " checked"
		}
		return ""
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Discussion Settings</h1><hr class="wp-header-end">`)
	b.WriteString(renderV18SettingsNavTabs(p.prefix, "discussion", groups))

	if verr != nil && len(verr.Errors) > 0 {
		for k, msgs := range verr.Errors {
			fmt.Fprintf(&b, `<div class="notice notice-error"><p><strong>%s:</strong> %s</p></div>`,
				html.EscapeString(k), html.EscapeString(strings.Join(msgs, "; ")))
		}
	}

	fmt.Fprintf(&b, `<form method="post" action="%s/settings/discussion"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)

	// 1. Default post settings
	b.WriteString(`<tr><th scope="row">Default post settings</th><td><fieldset><legend class="screen-reader-text"><span>Default post settings</span></legend>`)
	fmt.Fprintf(&b, `<input name="default_pingback_flag" type="checkbox" id="default_pingback_flag" value="1"%s> <label for="default_pingback_flag">Attempt to notify any blogs linked to from the post</label><br>`, chk(dc.DefaultPingbackFlag))
	fmt.Fprintf(&b, `<input name="default_ping_status" type="checkbox" id="default_ping_status" value="open"%s> <label for="default_ping_status">Allow link notifications from other blogs (pingbacks and trackbacks) on new posts</label><br>`, chk(dc.DefaultPingStatus == "open"))
	fmt.Fprintf(&b, `<input name="default_comment_status" type="checkbox" id="default_comment_status" value="open"%s> <label for="default_comment_status">Allow people to submit comments on new posts</label>`, chk(dc.DefaultCommentStatus == "open"))
	b.WriteString(`<p class="description">Individual posts may override these settings.</p></fieldset></td></tr>`)

	// 2. Other comment settings
	b.WriteString(`<tr><th scope="row">Other comment settings</th><td><fieldset><legend class="screen-reader-text"><span>Other comment settings</span></legend>`)
	fmt.Fprintf(&b, `<input name="require_name_email" type="checkbox" id="require_name_email" value="1"%s> <label for="require_name_email">Comment author must fill out name and email</label><br>`, chk(dc.RequireNameEmail))
	fmt.Fprintf(&b, `<input name="comment_registration" type="checkbox" id="comment_registration" value="1"%s> <label for="comment_registration">Users must be registered and logged in to comment</label><br>`, chk(dc.CommentRegistration))
	fmt.Fprintf(&b, `<input name="close_comments_for_old_posts" type="checkbox" id="close_comments_for_old_posts" value="1"%s> <label for="close_comments_for_old_posts">Automatically close comments on posts older than</label> <label class="screen-reader-text" for="close_comments_days_old">Number of days before closing comments</label><input name="close_comments_days_old" type="number" min="1" max="3650" step="1" id="close_comments_days_old" value="%d" class="small-text"> days<br>`,
		chk(dc.CloseCommentsForOldPosts), dc.CloseCommentsDaysOld)
	fmt.Fprintf(&b, `<input name="show_comments_cookies_opt_in" type="checkbox" id="show_comments_cookies_opt_in" value="1"%s> <label for="show_comments_cookies_opt_in">Show comments cookies opt-in checkbox, allowing comment author cookies to be set</label><br>`, chk(dc.ShowCommentsCookiesOptIn))
	fmt.Fprintf(&b, `<input name="thread_comments" type="checkbox" id="thread_comments" value="1"%s> <label for="thread_comments">Enable threaded (nested) comments</label> <label class="screen-reader-text" for="thread_comments_depth">Threaded comment nesting depth</label><select name="thread_comments_depth" id="thread_comments_depth">`, chk(dc.ThreadComments))
	for d := 2; d <= 10; d++ {
		sel := ""
		if dc.ThreadCommentsDepth == d {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%d"%s>%d</option>`, d, sel, d)
	}
	b.WriteString(`</select> levels deep<br>`)
	fmt.Fprintf(&b, `<input name="page_comments" type="checkbox" id="page_comments" value="1"%s> <label for="page_comments">Break comments into pages with</label> <label class="screen-reader-text" for="comments_per_page">Top level comments per page</label><input name="comments_per_page" type="number" step="1" min="1" max="500" id="comments_per_page" value="%d" class="small-text"> top level comments per page and the `,
		chk(dc.PageComments), dc.CommentsPerPage)
	b.WriteString(`<label class="screen-reader-text" for="default_comments_page">Default comments page</label><select name="default_comments_page" id="default_comments_page">`)
	for _, pair := range [][2]string{{"newest", "last"}, {"oldest", "first"}} {
		sel := ""
		if dc.DefaultCommentsPage == pair[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, pair[0], sel, pair[1])
	}
	b.WriteString(`</select> page displayed by default<br>Comments should be displayed with the <label class="screen-reader-text" for="comment_order">Comment chronological order</label><select name="comment_order" id="comment_order">`)
	for _, pair := range [][2]string{{"asc", "older"}, {"desc", "newer"}} {
		sel := ""
		if dc.CommentOrder == pair[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, pair[0], sel, pair[1])
	}
	b.WriteString(`</select> comments at the top of each page</fieldset></td></tr>`)

	// 3. Email me whenever
	b.WriteString(`<tr><th scope="row">Email me whenever</th><td><fieldset><legend class="screen-reader-text"><span>Email me whenever</span></legend>`)
	fmt.Fprintf(&b, `<input name="comments_notify" type="checkbox" id="comments_notify" value="1"%s> <label for="comments_notify">Anyone posts a comment</label><br>`, chk(dc.CommentsNotify))
	fmt.Fprintf(&b, `<input name="moderation_notify" type="checkbox" id="moderation_notify" value="1"%s> <label for="moderation_notify">A comment is held for moderation</label></fieldset></td></tr>`, chk(dc.ModerationNotify))

	// 4. Before a comment appears
	b.WriteString(`<tr><th scope="row">Before a comment appears</th><td><fieldset><legend class="screen-reader-text"><span>Before a comment appears</span></legend>`)
	fmt.Fprintf(&b, `<input name="comment_moderation" type="checkbox" id="comment_moderation" value="1"%s> <label for="comment_moderation">Comment must be manually approved</label><br>`, chk(dc.CommentModeration))
	fmt.Fprintf(&b, `<input name="comment_previously_approved" type="checkbox" id="comment_previously_approved" value="1"%s> <label for="comment_previously_approved">Comment author must have a previously approved comment</label></fieldset></td></tr>`, chk(dc.CommentPreviouslyApproved))

	// 5. Comment Moderation
	b.WriteString(`<tr><th scope="row">Comment Moderation</th><td><fieldset><legend class="screen-reader-text"><span>Comment Moderation</span></legend>`)
	fmt.Fprintf(&b, `<p><label for="comment_max_links">Hold a comment in the queue if it contains</label> <input name="comment_max_links" type="number" step="1" min="0" max="100" id="comment_max_links" value="%d" class="small-text"> or more links. (A common characteristic of comment spam is a large number of hyperlinks.)</p>`, dc.CommentMaxLinks)
	b.WriteString(`<p><label for="moderation_keys">When a comment contains any of these words in its content, author name, URL, email, or IP address, it will be held in the moderation queue. One word or IP address per line.</label></p>`)
	fmt.Fprintf(&b, `<p><textarea name="moderation_keys" rows="5" cols="50" id="moderation_keys" class="large-text code">%s</textarea></p></fieldset></td></tr>`, html.EscapeString(dc.ModerationKeys))

	// 6. Disallowed Comment Keys
	b.WriteString(`<tr><th scope="row">Disallowed Comment Keys</th><td><fieldset><legend class="screen-reader-text"><span>Disallowed Comment Keys</span></legend>`)
	b.WriteString(`<p><label for="disallowed_keys">When a comment contains any of these words in its content, author name, URL, email, or IP address, it will be marked as Spam. One word or IP address per line.</label></p>`)
	fmt.Fprintf(&b, `<p><textarea name="disallowed_keys" rows="5" cols="50" id="disallowed_keys" class="large-text code">%s</textarea></p></fieldset></td></tr>`, html.EscapeString(dc.DisallowedKeys))
	b.WriteString(renderV27DiscussionHeuristicRowsHTML(dc))

	b.WriteString(`</tbody></table>`)

	// 7. Avatars section
	b.WriteString(`<h2 class="title">Avatars</h2><p>An avatar is an image that can be associated with a user across multiple websites. Here you can enable the display of avatars for people who comment on your site.</p>`)
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	b.WriteString(`<tr><th scope="row">Avatar Display</th><td><fieldset><legend class="screen-reader-text"><span>Avatar Display</span></legend>`)
	fmt.Fprintf(&b, `<input name="show_avatars" type="checkbox" id="show_avatars" value="1"%s> <label for="show_avatars">Show Avatars</label></fieldset></td></tr>`, chk(dc.ShowAvatars))

	b.WriteString(`<tr><th scope="row">Maximum Rating</th><td><fieldset><legend class="screen-reader-text"><span>Maximum Rating</span></legend>`)
	for _, rt := range [][2]string{
		{"G", "G &#8212; Suitable for all audiences"},
		{"PG", "PG &#8212; Possibly offensive, usually for audiences 13 and above"},
		{"R", "R &#8212; Intended for adult audiences above 17"},
		{"X", "X &#8212; Even more mature than above"},
	} {
		fmt.Fprintf(&b, `<p><input type="radio" id="avatar_rating_%s" name="avatar_rating" value="%s"%s> <label for="avatar_rating_%s">%s</label></p>`,
			rt[0], rt[0], chk(dc.AvatarRating == rt[0]), rt[0], rt[1])
	}
	b.WriteString(`</fieldset></td></tr>`)

	b.WriteString(`<tr><th scope="row">Default Avatar</th><td class="defaultavatarpicker"><fieldset><legend class="screen-reader-text"><span>Default Avatar</span></legend><p>For users without a custom avatar of their own, you can display a generic logo or a generated one based on their email address.</p>`)
	for _, av := range [][2]string{
		{"mystery", "Mystery Person"},
		{"blank", "Blank"},
		{"identicon", "Identicon (Generated)"},
		{"wavatar", "Wavatar (Generated)"},
		{"monsterid", "MonsterID (Generated)"},
		{"retro", "Retro (Generated)"},
	} {
		fmt.Fprintf(&b, `<p class="rg-avatar-choice"><input type="radio" id="avatar_%s" name="avatar_default" value="%s"%s> <label for="avatar_%s">%s %s</label></p>`,
			av[0], av[0], chk(dc.AvatarDefault == av[0]), av[0], wpMenuSVG("avatar"), av[1])
	}
	b.WriteString(`</fieldset></td></tr></tbody></table>`)

	b.WriteString(`<p class="submit"><button type="submit" id="submit" class="button button-primary">Save Changes</button></p></form>`)
	return b.String()
}

// ============================================================================
// 4. V18 Route Dispatcher (Revisions, Comments Quick Edit/Bulk, & Settings)
// ============================================================================

func (p *Panel) serveV18HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)

	// 1. Revisions Side-by-Side Diff Viewer: GET /admin/cms/{type}/{id}/revisions
	if len(segs) == 4 && segs[0] == "cms" && segs[3] == "revisions" && r.Method == http.MethodGet {
		cType := Slugify(segs[1])
		p.mu.RLock()
		ct, ok := p.contentTypes[cType]
		p.mu.RUnlock()
		if !ok {
			http.NotFound(w, r)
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
		var err error
		if isAutosave && pr != nil {
			comp, _, err = p.CompareContentWithAutosave(tid, ct.Slug, segs[2], pr.ID)
		} else {
			fromNum, _ := strconv.Atoi(r.URL.Query().Get("from"))
			toNum, _ := strconv.Atoi(r.URL.Query().Get("to"))
			compareTwo := r.URL.Query().Get("compare_two") == "1" || fromNum > 0
			comp, err = p.CompareContentRevisionPair(tid, ct.Slug, segs[2], fromNum, toNum, compareTwo)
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

	// 2. Comments Inline Quick Edit & Bottom Bulk Actions: /admin/comments/{id}/quick-edit, /admin/comments/bulk, GET /admin/comments
	if segs[0] == "comments" {
		base := p.prefix + "/comments"
		if len(segs) == 1 && r.Method == http.MethodGet {
			if err := p.checkCapability(ctx, pr, "comments.view", "comments", "moderate_comments"); err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			sv := p.GetScreenViewPref(pr, "comments")
			defPP := 20
			if sv.PerPage > 0 {
				defPP = sv.PerPage
			}
			cq := CommentQuery{
				TenantID:  tid,
				Status:    r.URL.Query().Get("status"),
				ContentID: r.URL.Query().Get("content_id"),
				Search:    r.URL.Query().Get("q"),
				Page:      parsePageInt(r.URL.Query().Get("page"), 1),
				PerPage:   parsePageInt(r.URL.Query().Get("per_page"), defPP),
			}
			res := p.QueryComments(pr, cq)
			parentNames := make(map[string]string)
			postCmtCnts := make(map[string]int)
			var editCmt *Comment
			editID := strings.TrimSpace(r.URL.Query().Get("edit"))
			p.cms.mu.RLock()
			for _, c := range p.cms.Comments {
				if tid != "" && c.TenantID != "" && c.TenantID != tid {
					continue
				}
				parentNames[c.ID] = c.AuthorName
				if c.Status != "spam" && c.Status != "trash" {
					postCmtCnts[c.ContentID]++
				}
				if editID != "" && c.ID == editID {
					cp := c
					editCmt = &cp
				}
			}
			p.cms.mu.RUnlock()

			var cmtMetaHTML string
			if editCmt != nil {
				cmtTarget := ObjectMetaTarget{Kind: "comment", Subtype: editCmt.ContentType, ObjectID: editCmt.ID, TenantID: tid}
				cmtMetaHTML = p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "comment", cmtTarget, p.GetObjectMeta(tid, cmtTarget), nil, "", "")
			}
			lctx := p.buildV5LayoutContext(r, pr, "comments", "Comments", csrfToken, flash, flashErr)
			lctx.ScreenKey = "comments"
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderCommentsV18Body(p.prefix, res, cq, editCmt, parentNames, postCmtCnts, csrfToken, cmtMetaHTML)))
			return true
		}
		if len(segs) == 2 && segs[1] == "bulk" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			act := strings.TrimSpace(r.FormValue("action"))
			if act == "" {
				act = strings.TrimSpace(r.FormValue("action2"))
			}
			n, err := p.BulkModerateComments(ctx, pr, r.Form["ids"], act, r.FormValue("confirm") == "true")
			if err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, base+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s?flash=%s", base, url.QueryEscape(fmt.Sprintf("Moderated %d comment(s).", n))), http.StatusSeeOther)
			return true
		}
		if len(segs) == 3 && segs[2] == "quick-edit" && r.Method == http.MethodPost {
			_ = r.ParseForm()
			if _, err := p.QuickUpdateComment(ctx, pr, segs[1], r.FormValue("author_name"), r.FormValue("author_email"), r.FormValue("author_url"), r.FormValue("body")); err != nil {
				if errors.Is(err, ErrForbidden) {
					writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
					return true
				}
				http.Redirect(w, r, base+"?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
				return true
			}
			http.Redirect(w, r, base+"?flash="+url.QueryEscape("Comment updated via Quick Edit."), http.StatusSeeOther)
			return true
		}
	}

	// 3. Settings -> Reading, Writing & Discussion (GET /admin/settings?group=reading|writing|discussion, POST /admin/settings/reading|writing|discussion, plus /admin/options-* aliases)
	targetGroup := ""
	if segs[0] == "options-reading" {
		targetGroup = "reading"
	} else if segs[0] == "options-writing" {
		targetGroup = "writing"
	} else if segs[0] == "options-discussion" {
		targetGroup = "discussion"
	} else if segs[0] == "settings" {
		if len(segs) == 1 && r.Method == http.MethodGet {
			g := Slugify(r.URL.Query().Get("group"))
			if g == "reading" || g == "writing" || g == "discussion" {
				targetGroup = g
			}
		} else if len(segs) == 2 && r.Method == http.MethodPost {
			g := Slugify(segs[1])
			if g == "reading" || g == "writing" || g == "discussion" {
				targetGroup = g
			}
		}
	}

	if targetGroup != "" {
		if err := p.checkCapability(ctx, pr, "settings.view", "settings", "manage_options"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		groups := p.SettingsGroupsOrdered()
		switch targetGroup {
		case "reading":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				pp, _ := strconv.Atoi(r.FormValue("posts_per_page"))
				prss, _ := strconv.Atoi(r.FormValue("posts_per_rss"))
				_, err := p.SaveReadingSettings(ctx, pr, ReadingSettings{
					ShowOnFront:             r.FormValue("show_on_front"),
					PageOnFront:             r.FormValue("page_on_front"),
					PageForPosts:            r.FormValue("page_for_posts"),
					PostsPerPage:            pp,
					PostsPerRSS:             prss,
					RSSUseExcerpt:           r.FormValue("rss_use_excerpt") == "1" || r.FormValue("rss_use_excerpt") == "true",
					DiscourageSearchEngines: r.FormValue("discourage_search_engines") == "1" || r.FormValue("discourage_search_engines") == "true" || r.FormValue("discourage_search_engines") == "on",
				})
				if err != nil {
					var verr *ValidationError
					if errors.As(err, &verr) {
						lctx := p.buildV5LayoutContext(r, pr, "settings:reading", "Reading Settings", csrfToken, "", "Please fix the highlighted validation errors.")
						writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, p.renderWPReadingSettingsScreenHTML(tid, groups, verr, csrfToken)))
						return true
					}
					http.Redirect(w, r, p.prefix+"/settings?group=reading&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/settings?group=reading&flash="+url.QueryEscape("Settings saved."), http.StatusSeeOther)
				return true
			}
			lctx := p.buildV5LayoutContext(r, pr, "settings:reading", "Reading Settings", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPReadingSettingsScreenHTML(tid, groups, nil, csrfToken)))
			return true

		case "writing":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				asSec, _ := strconv.Atoi(r.FormValue("autosave_interval_seconds"))
				port, _ := strconv.Atoi(r.FormValue("mailserver_port"))
				_, err := p.SaveWritingSettings(ctx, pr, WritingSettings{
					DefaultPostCategory:     r.FormValue("default_post_category"),
					DefaultPostFormat:       r.FormValue("default_post_format"),
					DefaultEditor:           r.FormValue("default_editor"),
					AllowEditorSwitch:       r.FormValue("allow_editor_switch") != "0" && r.FormValue("allow_editor_switch") != "false",
					DefaultPostStatus:       r.FormValue("default_post_status"),
					AutosaveIntervalSeconds: asSec,
					MailServerURL:           r.FormValue("mailserver_url"),
					MailServerPort:          port,
					MailServerLogin:         r.FormValue("mailserver_login"),
					DefaultEmailCategory:    r.FormValue("default_email_category"),
					PingSites:               r.FormValue("ping_sites"),
				})
				if err != nil {
					http.Redirect(w, r, p.prefix+"/settings?group=writing&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/settings?group=writing&flash="+url.QueryEscape("Settings saved."), http.StatusSeeOther)
				return true
			}
			lctx := p.buildV5LayoutContext(r, pr, "settings:writing", "Writing Settings", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPWritingSettingsScreenHTML(tid, groups, nil, csrfToken)))
			return true

		case "discussion":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				daysOld, _ := strconv.Atoi(r.FormValue("close_comments_days_old"))
				depth, _ := strconv.Atoi(r.FormValue("thread_comments_depth"))
				perPage, _ := strconv.Atoi(r.FormValue("comments_per_page"))
				maxLinks, _ := strconv.Atoi(r.FormValue("comment_max_links"))
				qScore, _ := strconv.Atoi(r.FormValue("spam_auto_quarantine_score"))
				pingSt := "closed"
				if r.FormValue("default_ping_status") != "" {
					pingSt = "open"
				}
				cmtSt := "closed"
				if r.FormValue("default_comment_status") != "" {
					cmtSt = "open"
				}
				_, err := p.SaveDiscussionSettings(ctx, pr, DiscussionSettings{
					DefaultPingbackFlag:       r.FormValue("default_pingback_flag") != "",
					DefaultPingStatus:         pingSt,
					DefaultCommentStatus:      cmtSt,
					RequireNameEmail:          r.FormValue("require_name_email") != "",
					CommentRegistration:       r.FormValue("comment_registration") != "",
					CloseCommentsForOldPosts:  r.FormValue("close_comments_for_old_posts") != "",
					CloseCommentsDaysOld:      daysOld,
					ShowCommentsCookiesOptIn:  r.FormValue("show_comments_cookies_opt_in") != "",
					ThreadComments:            r.FormValue("thread_comments") != "",
					ThreadCommentsDepth:       depth,
					PageComments:              r.FormValue("page_comments") != "",
					CommentsPerPage:           perPage,
					DefaultCommentsPage:       r.FormValue("default_comments_page"),
					CommentOrder:              r.FormValue("comment_order"),
					CommentsNotify:            r.FormValue("comments_notify") != "",
					ModerationNotify:          r.FormValue("moderation_notify") != "",
					CommentModeration:         r.FormValue("comment_moderation") != "",
					CommentPreviouslyApproved: r.FormValue("comment_previously_approved") != "",
					CommentMaxLinks:           maxLinks,
					CommentRateLimitPerMin:    p.GetDiscussionSettings(tid).CommentRateLimitPerMin,
					ModerationKeys:            r.FormValue("moderation_keys"),
					DisallowedKeys:            r.FormValue("disallowed_keys"),
					DisallowedAction:          r.FormValue("disallowed_action"),
					EnableHeuristicSpamScorer: r.FormValue("enable_heuristic_spam_scorer") != "",
					SpamAutoQuarantineScore:   qScore,
					ShowAvatars:               r.FormValue("show_avatars") != "",
					AvatarRating:              r.FormValue("avatar_rating"),
					AvatarDefault:             r.FormValue("avatar_default"),
				})
				if err != nil {
					http.Redirect(w, r, p.prefix+"/settings?group=discussion&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
					return true
				}
				http.Redirect(w, r, p.prefix+"/settings?group=discussion&flash="+url.QueryEscape("Settings saved."), http.StatusSeeOther)
				return true
			}
			lctx := p.buildV5LayoutContext(r, pr, "settings:discussion", "Discussion Settings", csrfToken, flash, flashErr)
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, p.renderWPDiscussionSettingsScreenHTML(tid, groups, nil, csrfToken)))
			return true
		}
	}

	return false
}
