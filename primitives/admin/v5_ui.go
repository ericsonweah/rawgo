package admin

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type dashboardV5Data struct {
	PostCounts      ContentStatusCounts
	PageCounts      ContentStatusCounts
	CommentCounts   CommentStatusCounts
	MediaCount      int
	UserCount       int
	ActiveTheme     ThemeSpec
	MyRecentDrafts  []ContentItem
	ScheduledSoon   []ContentItem
	RecentPublished []ContentItem
	RecentComments  []Comment
	SiteHealth      *SiteHealthReport
	HiddenWidgets   []string
	CanEditPosts    bool
	CanModerateCmts bool
}

type cmsEditorV5Extras struct {
	CustomBlockTypes []string
	PreviewLinks     map[string]string
	DirectPreviewURL string
	ActiveDiff       *RevisionDiff
	Locales          []LocaleSpec
	ActiveLocale     string
	DefaultLocale    string
	Autosave         *ContentAutosave
	Conflict         *EditConflictError
	Authors          []UserAccount
	ParentOptions    []ContentItem
	CanPublish       bool
	CanEditOthers    bool
	AutosaveSec      int
	SiteBaseURL      string
	ClassicMode      bool
	FullscreenMode   bool
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "..."
}

func renderPostboxHeader(title string) string {
	return fmt.Sprintf(
		`<div class="postbox-header"><h2 class="hndle">%s</h2><div class="handle-actions"><button type="button" class="handlediv" data-rg-toggle-postbox="true" aria-expanded="true" aria-label="Toggle panel: %s">%s</button></div></div>`,
		html.EscapeString(title), html.EscapeString(title), gbIconSVG("chevron-up"),
	)
}

func renderDashboardV5Body(prefix string, widgets []WidgetData, searchHits []SearchHit, audits []AuditEntry, query, csrfToken string, d dashboardV5Data) string {
	isHidden := func(key string) bool {
		return slices.Contains(d.HiddenWidgets, key)
	}
	var b strings.Builder
	b.WriteString(`<h1>Dashboard</h1><hr class="wp-header-end">`)

	if query != "" {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader(fmt.Sprintf("Search Results for %q (%d)", query, len(searchHits))))
		b.WriteString(`<div class="inside"><ul>`)
		for _, h := range searchHits {
			fmt.Fprintf(&b, `<li><a href="%s"><strong>%s</strong></a> <span class="description">(%s) %s</span></li>`,
				html.EscapeString(h.URL), html.EscapeString(h.Title), html.EscapeString(h.Kind), html.EscapeString(h.Subtitle))
		}
		if len(searchHits) == 0 {
			b.WriteString(`<li>No matching records found.</li>`)
		}
		b.WriteString(`</ul></div></div>`)
	}

	b.WriteString(`<div id="dashboard-widgets-wrap"><div id="dashboard-widgets" class="metabox-holder">`)

	// Column 1: Site Health Status, At a Glance, Activity
	b.WriteString(`<div id="postbox-container-1" class="postbox-container">`)

	if !isHidden("site_health") && d.SiteHealth != nil {
		ringStatus := "good"
		statusLabel := "Good"
		summaryText := "Your site's security, storage, and configuration checks passed."
		if d.SiteHealth.CriticalCount > 0 {
			ringStatus = "critical"
			statusLabel = "Should be improved"
			summaryText = "Your site has critical items that should be addressed soon to improve performance and security."
		} else if d.SiteHealth.RecommendedCount > 0 {
			ringStatus = "warning"
			statusLabel = "Should be improved"
			summaryText = "Your site has recommended improvements available."
		}
		b.WriteString(`<div id="dashboard_site_health" class="postbox">`)
		b.WriteString(renderPostboxHeader("Site Health Status"))
		b.WriteString(`<div class="inside"><div class="health-check-widget">`)
		fmt.Fprintf(&b, `<div class="health-check-widget-title-section"><div class="rg-health-ring" data-status="%s" aria-hidden="true"></div><strong>%s</strong></div>`,
			ringStatus, statusLabel)
		fmt.Fprintf(&b, `<div><p>%s</p><p>Take a look at the <strong>%d items</strong> on the <a href="%s/tools/site-health">Site Health screen</a>.</p></div>`,
			html.EscapeString(summaryText), len(d.SiteHealth.Checks), html.EscapeString(prefix))
		b.WriteString(`</div></div></div>`)
	}

	if !isHidden("at_a_glance") {
		postsTotal := d.PostCounts.Published
		if postsTotal == 0 {
			postsTotal = d.PostCounts.All
		}
		pagesTotal := d.PageCounts.Published
		if pagesTotal == 0 {
			pagesTotal = d.PageCounts.All
		}
		cmtsTotal := d.CommentCounts.All
		cmtsPending := d.CommentCounts.Pending
		postWord := "Posts"
		if postsTotal == 1 {
			postWord = "Post"
		}
		pageWord := "Pages"
		if pagesTotal == 1 {
			pageWord = "Page"
		}
		cmtWord := "Comments"
		if cmtsTotal == 1 {
			cmtWord = "Comment"
		}
		modWord := "Comments in moderation"
		if cmtsPending == 1 {
			modWord = "Comment in moderation"
		}

		b.WriteString(`<div id="dashboard_right_now" class="postbox">`)
		b.WriteString(renderPostboxHeader("At a Glance"))
		b.WriteString(`<div class="inside"><ul class="rg-glance-grid">`)
		fmt.Fprintf(&b, `<li>%s <a href="%s/cms/post">%d %s</a></li>`, wpMenuSVG("post"), html.EscapeString(prefix), postsTotal, postWord)
		fmt.Fprintf(&b, `<li>%s <a href="%s/cms/page">%d %s</a></li>`, wpMenuSVG("page"), html.EscapeString(prefix), pagesTotal, pageWord)
		fmt.Fprintf(&b, `<li>%s <a href="%s/comments">%d %s</a></li>`, wpMenuSVG("comments"), html.EscapeString(prefix), cmtsTotal, cmtWord)
		fmt.Fprintf(&b, `<li>%s <a href="%s/comments?status=pending">%d %s</a></li>`, wpMenuSVG("comments"), html.EscapeString(prefix), cmtsPending, modWord)
		b.WriteString(`</ul>`)
		themeTitle := d.ActiveTheme.Title
		if themeTitle == "" {
			themeTitle = "Default Editorial"
		}
		fmt.Fprintf(&b, `<p class="rg-glance-footer">RawGo Admin running <a href="%s/themes">%s</a> theme.</p>`,
			html.EscapeString(prefix), html.EscapeString(themeTitle))
		b.WriteString(`</div></div>`)
	}

	if !isHidden("activity") {
		b.WriteString(`<div id="dashboard_activity" class="postbox">`)
		b.WriteString(renderPostboxHeader("Activity"))
		b.WriteString(`<div class="inside">`)
		if len(d.ScheduledSoon) > 0 {
			b.WriteString(`<div id="future-posts" class="activity-block"><h3>Publishing Soon</h3><ul>`)
			for _, it := range d.ScheduledSoon {
				ts := ""
				if it.PublishAt != nil {
					ts = it.PublishAt.Format("Jan 2, 2006, 15:04")
				}
				fmt.Fprintf(&b, `<li><span>%s</span><a href="%s/cms/%s/%s">%s</a></li>`,
					html.EscapeString(ts), html.EscapeString(prefix), url.PathEscape(it.Type), url.PathEscape(it.ID), html.EscapeString(it.Title))
			}
			b.WriteString(`</ul></div>`)
		}
		if len(d.RecentPublished) > 0 {
			b.WriteString(`<div id="published-posts" class="activity-block"><h3>Recently Published</h3><ul>`)
			for _, it := range d.RecentPublished {
				ts := it.UpdatedAt.Format("Nov 2, 15:04")
				if it.PublishedAt != nil {
					ts = it.PublishedAt.Format("Nov 2, 15:04")
				}
				fmt.Fprintf(&b, `<li><span>%s</span><a href="%s/cms/%s/%s">%s</a></li>`,
					html.EscapeString(ts), html.EscapeString(prefix), url.PathEscape(it.Type), url.PathEscape(it.ID), html.EscapeString(it.Title))
			}
			b.WriteString(`</ul></div>`)
		}
		if len(d.RecentComments) > 0 {
			b.WriteString(`<div id="latest-comments" class="activity-block"><h3>Recent Comments</h3><div id="the-comment-list">`)
			for _, c := range d.RecentComments {
				cls := "comment-item"
				pendingTag := ""
				if c.Status == "pending" {
					cls += " unapproved"
					pendingTag = ` <span class="post-state">[Pending]</span>`
				}
				fmt.Fprintf(&b, `<div class="%s"><div class="comment-avatar">%s</div><div>`, cls, wpMenuSVG("avatar"))
				fmt.Fprintf(&b, `<p class="comment-meta">From <strong>%s</strong> on <a href="%s/cms/%s/%s">%s</a>%s</p>`,
					html.EscapeString(c.AuthorName), html.EscapeString(prefix), url.PathEscape(c.ContentType), url.PathEscape(c.ContentID), html.EscapeString(c.ContentTitle), pendingTag)
				fmt.Fprintf(&b, `<blockquote class="comment-excerpt">%s</blockquote>`, html.EscapeString(truncateRunes(c.Body, 140)))
				if d.CanModerateCmts {
					b.WriteString(`<div class="row-actions">`)
					if c.Status != "approved" {
						fmt.Fprintf(&b, `<form method="post" action="%s/comments/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="approved"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button-link">Approve</button></form> | `,
							html.EscapeString(prefix), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(prefix))
					} else {
						fmt.Fprintf(&b, `<form method="post" action="%s/comments/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="pending"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button-link">Unapprove</button></form> | `,
							html.EscapeString(prefix), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(prefix))
					}
					fmt.Fprintf(&b, `<a href="%s/comments?edit=%s">Edit</a> | `, html.EscapeString(prefix), url.QueryEscape(c.ID))
					fmt.Fprintf(&b, `<span class="spam"><form method="post" action="%s/comments/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="spam"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button-link">Spam</button></form></span> | `,
						html.EscapeString(prefix), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(prefix))
					fmt.Fprintf(&b, `<span class="trash"><form method="post" action="%s/comments/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="trash"><input type="hidden" name="return_to" value="%s"><button type="submit" class="button-link">Trash</button></form></span>`,
						html.EscapeString(prefix), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(prefix))
					b.WriteString(`</div>`)
				}
				b.WriteString(`</div></div>`)
			}
			b.WriteString(`</div>`)
			fmt.Fprintf(&b, `<ul class="subsubsub"><li><a href="%s/comments" class="current">All <span class="count">(%d)</span></a> | </li><li><a href="%s/comments?status=pending">Pending <span class="count">(%d)</span></a> | </li><li><a href="%s/comments?status=approved">Approved <span class="count">(%d)</span></a> | </li><li><a href="%s/comments?status=spam">Spam <span class="count">(%d)</span></a> | </li><li><a href="%s/comments?status=trash">Trash <span class="count">(%d)</span></a></li></ul><div class="clear"></div>`,
				html.EscapeString(prefix), d.CommentCounts.All,
				html.EscapeString(prefix), d.CommentCounts.Pending,
				html.EscapeString(prefix), d.CommentCounts.Approved,
				html.EscapeString(prefix), d.CommentCounts.Spam,
				html.EscapeString(prefix), d.CommentCounts.Trash)
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div>`)

	// Column 2: Quick Draft + Custom Registered Widgets (MVC / caller extensions)
	b.WriteString(`<div id="postbox-container-2" class="postbox-container">`)
	if !isHidden("quick_draft") && d.CanEditPosts {
		b.WriteString(`<div id="dashboard_quick_press" class="postbox">`)
		b.WriteString(renderPostboxHeader("Quick Draft"))
		b.WriteString(`<div class="inside">`)
		fmt.Fprintf(&b, `<form class="rg-quick-draft-form" method="post" action="%s/dashboard/quick-draft">`, html.EscapeString(prefix))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))
		b.WriteString(`<div class="input-text-wrap"><label for="title">Title</label><input id="title" type="text" name="title" autocomplete="off" required></div>`)
		b.WriteString(`<div class="textarea-wrap"><label for="content">Content</label><textarea id="content" name="content" rows="4" placeholder="What&#39;s on your mind?"></textarea></div>`)
		b.WriteString(`<p class="submit"><button type="submit" id="save-post" class="button button-primary">Save Draft</button></p></form>`)
		if len(d.MyRecentDrafts) > 0 {
			b.WriteString(`<div class="drafts"><h2>Your Recent Drafts</h2><ul>`)
			for _, dr := range d.MyRecentDrafts {
				fmt.Fprintf(&b, `<li><a href="%s/cms/%s/%s">%s</a><time>%s</time>`,
					html.EscapeString(prefix), url.PathEscape(dr.Type), url.PathEscape(dr.ID), html.EscapeString(dr.Title), html.EscapeString(dr.UpdatedAt.Format("January 2, 2006")))
				if dr.Excerpt != "" {
					fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(truncateRunes(dr.Excerpt, 90)))
				}
				b.WriteString(`</li>`)
			}
			b.WriteString(`</ul></div>`)
		}
		b.WriteString(`</div></div>`)
	}

	if !isHidden("kpi_cards") {
		for _, w := range widgets {
			// Default built-in counts are already shown in At a Glance; render custom caller-registered widgets as native postboxes
			if w.ID == "cms_published_total" || w.ID == "backoffice_resources" || w.ID == "media_assets" {
				continue
			}
			b.WriteString(`<div class="postbox">`)
			b.WriteString(renderPostboxHeader(w.Title))
			b.WriteString(`<div class="inside">`)
			fmt.Fprintf(&b, `<p><strong>%s</strong>`, html.EscapeString(w.Value))
			if w.Delta != "" {
				fmt.Fprintf(&b, ` &mdash; %s`, html.EscapeString(w.Delta))
			}
			b.WriteString(`</p>`)
			if w.Subtitle != "" {
				fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(w.Subtitle))
			}
			if len(w.Series) > 0 {
				b.WriteString(renderSparklineSVG(w.Title, w.Series))
			}
			b.WriteString(`</div></div>`)
		}
	}

	if !isHidden("recent_audit") && len(audits) > 0 && slices.Contains(d.HiddenWidgets, "force_show_audit") {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Recent Audited Activity"))
		b.WriteString(`<div class="inside">`)
		b.WriteString(renderAuditTableHTML(audits))
		b.WriteString(`</div></div>`)
	}

	b.WriteString(`</div></div></div>`)
	return b.String()
}

func buildCMSListURL(base string, q ContentListQuery, overrides map[string]string) string {
	vals := url.Values{}
	if q.Status != "" {
		vals.Set("status", q.Status)
	}
	if q.AuthorID != "" {
		vals.Set("author", q.AuthorID)
	}
	if q.TermID != "" {
		vals.Set("term", q.TermID)
	}
	if q.Month != "" {
		vals.Set("month", q.Month)
	}
	if q.Search != "" {
		vals.Set("q", q.Search)
	}
	if q.SortField != "" {
		vals.Set("sort", q.SortField)
		if q.SortDesc {
			vals.Set("dir", "desc")
		} else {
			vals.Set("dir", "asc")
		}
	}
	if q.PerPage > 0 && q.PerPage != 20 {
		vals.Set("per_page", strconv.Itoa(q.PerPage))
	}
	for k, v := range overrides {
		if v == "" {
			vals.Del(k)
		} else {
			vals.Set(k, v)
		}
	}
	enc := vals.Encode()
	if enc == "" {
		return base
	}
	return base + "?" + enc
}

func renderCMSListV5Body(
	prefix string,
	ct ContentTypeSpec,
	res ContentListResult,
	q ContentListQuery,
	terms []Term,
	authors []UserAccount,
	hiddenCols []string,
	canCreate bool,
	canPublish bool,
	canDelete bool,
	csrfToken string,
) string {
	base := prefix + "/cms/" + ct.Slug
	sing := singularName(ct.SingularTitle, ct.Title)
	colHidden := func(c string) bool { return slices.Contains(hiddenCols, c) }

	var categories, tags []Term
	termMap := make(map[string]Term, len(terms))
	for _, tm := range terms {
		termMap[tm.ID] = tm
		if tm.Taxonomy == "tag" {
			tags = append(tags, tm)
		} else {
			categories = append(categories, tm)
		}
	}
	authorNames := make(map[string]string, len(authors))
	for _, u := range authors {
		if u.DisplayName != "" {
			authorNames[u.ID] = u.DisplayName
		} else {
			authorNames[u.ID] = u.Username
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1>`, html.EscapeString(ct.Title))
	if canCreate {
		fmt.Fprintf(&b, `<a class="page-title-action" href="%s/new">Add New %s</a>`, html.EscapeString(base), html.EscapeString(sing))
	}
	b.WriteString(`<hr class="wp-header-end">`)

	// .subsubsub status views
	statusTabs := []struct {
		Key   string
		Label string
		Count int
		Show  bool
	}{
		{"", "All", res.Counts.All, true},
		{"mine", "Mine", res.Counts.Mine, res.Counts.Mine > 0 && q.Status == "mine"},
		{"published", "Published", res.Counts.Published, res.Counts.Published > 0 || q.Status == "published"},
		{"scheduled", "Scheduled", res.Counts.Scheduled, res.Counts.Scheduled > 0 || q.Status == "scheduled"},
		{"draft", "Draft", res.Counts.Draft, res.Counts.Draft > 0 || q.Status == "draft"},
		{"in_review", "Pending", res.Counts.InReview, res.Counts.InReview > 0 || q.Status == "in_review"},
		{"trash", "Trash", res.Counts.Trash, res.Counts.Trash > 0 || q.Status == "trash"},
	}
	b.WriteString(`<ul class="subsubsub">`)
	firstTab := true
	for _, tb := range statusTabs {
		if !tb.Show {
			continue
		}
		if !firstTab {
			b.WriteString(` | </li>`)
		}
		firstTab = false
		active := (tb.Key == "" && (q.Status == "" || q.Status == "all")) || strings.EqualFold(q.Status, tb.Key)
		cls := ""
		if active {
			cls = ` class="current" aria-current="page"`
		}
		href := buildCMSListURL(base, q, map[string]string{"status": tb.Key, "page": ""})
		fmt.Fprintf(&b, `<li><a href="%s"%s>%s <span class="count">(%d)</span></a>`, html.EscapeString(href), cls, tb.Label, tb.Count)
	}
	if !firstTab {
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul>`)

	// Right-floated .search-box
	fmt.Fprintf(&b, `<form method="get" action="%s"><p class="search-box">`, html.EscapeString(base))
	if q.Status != "" {
		fmt.Fprintf(&b, `<input type="hidden" name="status" value="%s">`, html.EscapeString(q.Status))
	}
	fmt.Fprintf(&b, `<label class="screen-reader-text" for="post-search-input">Search %s:</label>`, html.EscapeString(ct.Title))
	fmt.Fprintf(&b, `<input type="search" id="post-search-input" name="q" value="%s">`, html.EscapeString(q.Search))
	fmt.Fprintf(&b, `<button type="submit" id="search-submit" class="button">Search %s</button>`, html.EscapeString(ct.Title))
	b.WriteString(`</p></form>`)

	isTrashView := strings.EqualFold(q.Status, "trash")

	// .tablenav.top
	b.WriteString(`<div class="tablenav top"><div class="tablenav-left">`)
	fmt.Fprintf(&b, `<form id="rg-cms-bulk-form" method="post" action="%s/bulk" class="actions bulkactions">`, html.EscapeString(base))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true">`, html.EscapeString(csrfToken))
	b.WriteString(`<label for="bulk-action-selector-top" class="screen-reader-text">Select bulk action</label>`)
	b.WriteString(`<select id="bulk-action-selector-top" name="action" data-rg-bulk-action-select="rg-bulk-edit-panel"><option value="">Bulk actions</option>`)
	if isTrashView {
		b.WriteString(`<option value="restore">Restore</option>`)
		if canDelete {
			b.WriteString(`<option value="delete">Delete permanently</option>`)
		}
	} else {
		b.WriteString(`<option value="edit">Edit</option><option value="trash">Move to Trash</option>`)
	}
	b.WriteString(`</select><button type="submit" id="doaction" class="button action">Apply</button></form>`)

	if isTrashView && canDelete && res.Counts.Trash > 0 {
		fmt.Fprintf(&b, `<form method="post" action="%s/empty-trash" class="actions"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button action" data-rg-confirm="Permanently delete all items in Trash?">Empty Trash</button></form>`,
			html.EscapeString(base), html.EscapeString(csrfToken))
	}

	if !isTrashView {
		fmt.Fprintf(&b, `<form method="get" action="%s" class="actions">`, html.EscapeString(base))
		if q.Status != "" {
			fmt.Fprintf(&b, `<input type="hidden" name="status" value="%s">`, html.EscapeString(q.Status))
		}
		if q.Search != "" {
			fmt.Fprintf(&b, `<input type="hidden" name="q" value="%s">`, html.EscapeString(q.Search))
		}
		b.WriteString(`<label for="filter-by-date" class="screen-reader-text">Filter by date</label><select id="filter-by-date" name="month"><option value="">All dates</option>`)
		for _, m := range res.AvailableMonths {
			sel := ""
			if q.Month == m {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(m), sel, html.EscapeString(m))
		}
		b.WriteString(`</select>`)
		if ct.Slug != "page" && len(categories) > 0 {
			b.WriteString(`<label for="cat" class="screen-reader-text">Filter by category</label><select id="cat" name="term"><option value="">All Categories</option>`)
			for _, tm := range categories {
				sel := ""
				if q.TermID == tm.ID {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(tm.ID), sel, html.EscapeString(tm.Name))
			}
			b.WriteString(`</select>`)
		}
		b.WriteString(`<button type="submit" id="post-query-submit" class="button">Filter</button></form>`)
	}
	b.WriteString(`</div>`)
	renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
		return buildCMSListURL(base, q, map[string]string{"page": strconv.Itoa(pg)})
	})
	b.WriteString(`</div>`)

	// Bulk Edit panel (revealed when Bulk actions == "edit")
	if !isTrashView {
		b.WriteString(`<div id="rg-bulk-edit-panel" class="rg-bulk-edit-panel" hidden><div class="inline-edit-wrapper">`)
		b.WriteString(`<div class="inline-edit-col"><div class="inline-edit-legend">BULK EDIT</div>`)
		b.WriteString(`<label><span>Status</span><select form="rg-cms-bulk-form" name="bulk_status"><option value="">— No Change —</option><option value="draft">Draft</option><option value="in_review">Pending Review</option>`)
		if canPublish {
			b.WriteString(`<option value="published">Published</option>`)
		}
		b.WriteString(`</select></label>`)
		if len(authors) > 0 {
			b.WriteString(`<label><span>Author</span><select form="rg-cms-bulk-form" name="bulk_author_id"><option value="">— No Change —</option>`)
			for _, u := range authors {
				fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(u.ID), html.EscapeString(u.Username))
			}
			b.WriteString(`</select></label>`)
		}
		b.WriteString(`</div><div class="inline-edit-col"><div class="inline-edit-legend">Categories</div><ul class="cat-checklist">`)
		for _, tm := range categories {
			fmt.Fprintf(&b, `<li><label class="inline-check-label"><input form="rg-cms-bulk-form" type="checkbox" name="bulk_term_ids" value="%s"> %s</label></li>`,
				html.EscapeString(tm.ID), html.EscapeString(tm.Name))
		}
		b.WriteString(`</ul></div><div class="inline-edit-col"><div class="inline-edit-legend">Discussion &amp; Sticky</div>`)
		b.WriteString(`<label><span>Comments</span><select form="rg-cms-bulk-form" name="bulk_comment_status"><option value="">— No Change —</option><option value="open">Allow</option><option value="closed">Do not allow</option></select></label>`)
		b.WriteString(`<label><span>Sticky</span><select form="rg-cms-bulk-form" name="bulk_sticky"><option value="">— No Change —</option><option value="true">Sticky</option><option value="false">Not Sticky</option></select></label>`)
		b.WriteString(`</div><div class="inline-edit-save submit"><button type="button" class="button" data-rg-close-bulk-edit="rg-bulk-edit-panel">Cancel</button><button type="submit" form="rg-cms-bulk-form" class="button button-primary">Update</button></div></div></div>`)
	}

	activeSort := strings.ToLower(strings.TrimSpace(q.SortField))
	if activeSort == "" || activeSort == "updated_at" {
		activeSort = "date"
	}

	showAuthor := !colHidden("author")
	showCats := !colHidden("terms") && ct.Slug != "page"
	showTags := !colHidden("terms") && ct.Slug == "post"
	showComments := !colHidden("comments")
	showDate := !colHidden("date")

	writeTableHeaders := func(isTfoot bool) {
		b.WriteString(`<tr>`)
		cbID := "cb-select-all-1"
		if isTfoot {
			cbID = "cb-select-all-2"
		}
		fmt.Fprintf(&b, `<td class="manage-column column-cb check-column"><input id="%s" type="checkbox" data-rg-select-all=".rg-cms-row-check" aria-label="Select all"></td>`, cbID)

		writeSortable := func(colKey, label, extraCls string) {
			nextDir := "asc"
			ariaSort := ""
			stateCls := "sortable desc"
			isSorted := (colKey == "title" && activeSort == "title") ||
				(colKey == "comments" && activeSort == "comments") ||
				(colKey == "date" && activeSort == "date")
			if isSorted {
				if q.SortDesc {
					stateCls = "sorted desc"
					if !isTfoot {
						ariaSort = ` aria-sort="descending"`
					}
				} else {
					nextDir = "desc"
					stateCls = "sorted asc"
					if !isTfoot {
						ariaSort = ` aria-sort="ascending"`
					}
				}
			}
			sortParam := colKey
			if colKey == "date" {
				sortParam = "updated_at"
			}
			href := buildCMSListURL(base, q, map[string]string{"sort": sortParam, "dir": nextDir})
			fmt.Fprintf(&b, `<th scope="col" class="manage-column %s %s"%s><a href="%s"><span>%s</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`,
				extraCls, stateCls, ariaSort, html.EscapeString(href), label)
		}

		writeSortable("title", "Title", "column-title column-primary")
		if showAuthor {
			b.WriteString(`<th scope="col" class="manage-column column-author">Author</th>`)
		}
		if showCats {
			b.WriteString(`<th scope="col" class="manage-column column-categories">Categories</th>`)
		}
		if showTags {
			b.WriteString(`<th scope="col" class="manage-column column-tags">Tags</th>`)
		}
		if showComments {
			writeSortable("comments", wpMenuSVG("comments")+`<span class="screen-reader-text">Comments</span>`, "column-comments num")
		}
		if showDate {
			writeSortable("date", "Date", "column-date")
		}
		b.WriteString(`</tr>`)
	}

	b.WriteString(`<table class="wp-list-table widefat fixed striped table-view-list posts"><thead>`)
	writeTableHeaders(false)
	b.WriteString(`</thead><tbody id="the-list">`)

	colCount := 2
	if showAuthor {
		colCount++
	}
	if showCats {
		colCount++
	}
	if showTags {
		colCount++
	}
	if showComments {
		colCount++
	}
	if showDate {
		colCount++
	}

	if len(res.Items) == 0 {
		fmt.Fprintf(&b, `<tr class="no-items"><td class="colspanchange" colspan="%d">No %s found.</td></tr>`, colCount, strings.ToLower(html.EscapeString(ct.Title)))
	}

	for _, it := range res.Items {
		editHref := base + "/" + url.PathEscape(it.ID)
		qeRowID := "qe-" + it.ID
		fmt.Fprintf(&b, `<tr id="post-%s">`, html.EscapeString(it.ID))
		fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-cms-row-check" form="rg-cms-bulk-form" name="ids" value="%s" aria-label="Select %s"></th>`,
			html.EscapeString(it.ID), html.EscapeString(it.Title))

		b.WriteString(`<td class="title column-title has-row-actions column-primary"><strong>`)
		if isTrashView {
			b.WriteString(html.EscapeString(it.Title))
		} else {
			fmt.Fprintf(&b, `<a class="row-title" href="%s">%s</a>`, html.EscapeString(editHref), html.EscapeString(it.Title))
		}
		var states []string
		if !isTrashView {
			switch it.Status {
			case StatusDraft:
				states = append(states, "Draft")
			case StatusScheduled:
				states = append(states, "Scheduled")
			case StatusInReview:
				states = append(states, "Pending")
			}
			if it.Visibility == "private" {
				states = append(states, "Private")
			} else if it.Visibility == "password" {
				states = append(states, "Password protected")
			}
			if it.Sticky {
				states = append(states, "Sticky")
			}
		}
		if len(states) > 0 {
			fmt.Fprintf(&b, `<span class="post-state"> &mdash; %s</span>`, html.EscapeString(strings.Join(states, ", ")))
		}
		b.WriteString(`</strong><div class="row-actions">`)
		if isTrashView {
			fmt.Fprintf(&b, `<span class="untrash"><form method="post" action="%s/%s/restore" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link">Restore</button></form></span>`,
				html.EscapeString(base), url.PathEscape(it.ID), html.EscapeString(csrfToken))
			if canDelete {
				fmt.Fprintf(&b, ` | <span class="delete"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete %s permanently?">Delete Permanently</button></form></span>`,
					html.EscapeString(base), url.PathEscape(it.ID), html.EscapeString(csrfToken), html.EscapeString(it.Title))
			}
		} else {
			fmt.Fprintf(&b, `<span class="edit"><a href="%s">Edit</a> | </span>`, html.EscapeString(editHref))
			fmt.Fprintf(&b, `<span class="inline hide-if-no-js"><button type="button" class="button-link editinline" data-rg-quick-edit-toggle="%s" aria-expanded="false">Quick&nbsp;Edit</button> | </span>`,
				html.EscapeString(qeRowID))
			fmt.Fprintf(&b, `<span class="trash"><form method="post" action="%s/%s/trash" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link">Trash</button></form> | </span>`,
				html.EscapeString(base), url.PathEscape(it.ID), html.EscapeString(csrfToken))
			viewLabel := "Preview"
			if it.Status == StatusPublished {
				viewLabel = "View"
			}
			fmt.Fprintf(&b, `<span class="view"><a href="%s/preview?type=%s&amp;id=%s" rel="bookmark">%s</a></span>`,
				html.EscapeString(prefix), url.QueryEscape(ct.Slug), url.QueryEscape(it.ID), viewLabel)
		}
		b.WriteString(`</div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`)

		if showAuthor {
			aID := it.AuthorID
			aLabel := it.AuthorName
			if aLabel == "" {
				aLabel = authorNames[aID]
			}
			if aLabel == "" {
				if aID == "admin" || aID == "" {
					aLabel = "Ada Operator"
				} else {
					aLabel = aID
				}
			}
			fmt.Fprintf(&b, `<td class="author column-author" data-colname="Author"><a href="%s">%s</a></td>`,
				html.EscapeString(buildCMSListURL(base, q, map[string]string{"author": aID})), html.EscapeString(aLabel))
		}
		if showCats {
			var catLinks []string
			for _, tid := range it.TermIDs {
				if tm, ok := termMap[tid]; ok && tm.Taxonomy != "tag" {
					catLinks = append(catLinks, fmt.Sprintf(`<a href="%s">%s</a>`,
						html.EscapeString(buildCMSListURL(base, q, map[string]string{"term": tid})), html.EscapeString(tm.Name)))
				}
			}
			if len(catLinks) == 0 {
				b.WriteString(`<td class="categories column-categories" data-colname="Categories">&mdash;</td>`)
			} else {
				fmt.Fprintf(&b, `<td class="categories column-categories" data-colname="Categories">%s</td>`, strings.Join(catLinks, ", "))
			}
		}
		if showTags {
			var tagLinks []string
			for _, tid := range it.TermIDs {
				if tm, ok := termMap[tid]; ok && tm.Taxonomy == "tag" {
					tagLinks = append(tagLinks, fmt.Sprintf(`<a href="%s">%s</a>`,
						html.EscapeString(buildCMSListURL(base, q, map[string]string{"term": tid})), html.EscapeString(tm.Name)))
				}
			}
			if len(tagLinks) == 0 {
				b.WriteString(`<td class="tags column-tags" data-colname="Tags">&mdash;</td>`)
			} else {
				fmt.Fprintf(&b, `<td class="tags column-tags" data-colname="Tags">%s</td>`, strings.Join(tagLinks, ", "))
			}
		}
		if showComments {
			cmtCnt := 0
			if res.CommentCounts != nil {
				cmtCnt = res.CommentCounts[it.ID]
			}
			if cmtCnt > 0 {
				fmt.Fprintf(&b, `<td class="comments column-comments" data-colname="Comments"><div class="post-com-count-wrapper"><a href="%s/comments?content_id=%s" class="post-com-count">%d</a></div></td>`,
					html.EscapeString(prefix), url.QueryEscape(it.ID), cmtCnt)
			} else {
				b.WriteString(`<td class="comments column-comments" data-colname="Comments">&mdash;</td>`)
			}
		}
		if showDate {
			dateState := "Last Modified"
			dateTS := it.UpdatedAt.Format("2006/01/02 at 3:04 pm")
			if it.Status == StatusPublished {
				dateState = "Published"
				if it.PublishedAt != nil {
					dateTS = it.PublishedAt.Format("2006/01/02 at 3:04 pm")
				}
			} else if it.Status == StatusScheduled {
				dateState = "Scheduled"
				if it.PublishAt != nil {
					dateTS = it.PublishAt.Format("2006/01/02 at 3:04 pm")
				}
			}
			fmt.Fprintf(&b, `<td class="date column-date" data-colname="Date">%s<br>%s</td>`, dateState, html.EscapeString(dateTS))
		}
		b.WriteString(`</tr>`)

		// Inline Quick Edit row (tr.inline-edit-row)
		if !isTrashView {
			fmt.Fprintf(&b, `<tr id="%s" class="inline-edit-row" data-parent-row="post-%s" hidden><td colspan="%d">`, html.EscapeString(qeRowID), html.EscapeString(it.ID), colCount)
			fmt.Fprintf(&b, `<form method="post" action="%s/%s/quick-edit" class="inline-edit-wrapper">`, html.EscapeString(base), url.PathEscape(it.ID))
			fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="replace_terms" value="true">`, html.EscapeString(csrfToken))

			// Left column
			b.WriteString(`<div class="inline-edit-col"><fieldset><legend class="inline-edit-legend">QUICK EDIT</legend>`)
			fmt.Fprintf(&b, `<label><span>Title</span><input type="text" name="title" value="%s" required></label>`, html.EscapeString(it.Title))
			fmt.Fprintf(&b, `<label><span>Slug</span><input type="text" name="slug" value="%s"></label>`, html.EscapeString(it.Slug))
			if len(authors) > 0 {
				b.WriteString(`<label><span>Author</span><select name="author_id">`)
				for _, u := range authors {
					sel := ""
					if u.ID == it.AuthorID {
						sel = " selected"
					}
					fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(u.ID), sel, html.EscapeString(u.Username))
				}
				b.WriteString(`</select></label>`)
			}
			b.WriteString(`<label><span>Visibility</span><select name="visibility">`)
			for _, vis := range []string{"public", "private", "password"} {
				sel := ""
				if it.Visibility == vis || (it.Visibility == "" && vis == "public") {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, vis, sel, vis)
			}
			b.WriteString(`</select></label></fieldset></div>`)

			// Center column: Categories checklist
			b.WriteString(`<div class="inline-edit-col"><fieldset><legend class="inline-edit-legend">Categories</legend><ul class="cat-checklist">`)
			for _, tm := range terms {
				chk := ""
				if slices.Contains(it.TermIDs, tm.ID) {
					chk = " checked"
				}
				fmt.Fprintf(&b, `<li><label class="inline-check-label"><input type="checkbox" name="term_ids" value="%s"%s> %s</label></li>`,
					html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name))
			}
			b.WriteString(`</ul></fieldset></div>`)

			// Right column: Comments, Status, Sticky
			b.WriteString(`<div class="inline-edit-col"><fieldset><legend class="inline-edit-legend">Status &amp; Discussion</legend>`)
			cmtChk := " checked"
			if it.CommentStatus == "closed" {
				cmtChk = ""
			}
			fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="comment_status" value="open"%s> Allow Comments</label><br>`, cmtChk)
			b.WriteString(`<label><span>Status</span><select name="status">`)
			stOpts := [][2]string{{"draft", "Draft"}, {"in_review", "Pending Review"}}
			if canPublish {
				stOpts = append(stOpts, [2]string{"published", "Published"}, [2]string{"scheduled", "Scheduled"})
			}
			for _, pair := range stOpts {
				sel := ""
				if string(it.Status) == pair[0] {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, pair[0], sel, pair[1])
			}
			b.WriteString(`</select></label>`)
			if ct.Slug == "post" {
				stChk := ""
				if it.Sticky {
					stChk = " checked"
				}
				fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="sticky" value="true"%s> Make this post sticky</label>`, stChk)
			}
			if ct.Hierarchical {
				fmt.Fprintf(&b, `<label><span>Order</span><input type="number" class="small-text" name="menu_order" value="%d"></label>`, it.MenuOrder)
			}
			b.WriteString(`</fieldset></div>`)

			fmt.Fprintf(&b, `<div class="inline-edit-save submit"><button type="button" class="button" data-rg-quick-edit-cancel="%s">Cancel</button><button type="submit" class="button button-primary">Update</button></div>`,
				html.EscapeString(qeRowID))
			b.WriteString(`</form></td></tr>`)
		}
	}

	b.WriteString(`</tbody><tfoot>`)
	writeTableHeaders(true)
	b.WriteString(`</tfoot></table>`)

	b.WriteString(`<div class="tablenav bottom"><div class="tablenav-left"></div>`)
	renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
		return buildCMSListURL(base, q, map[string]string{"page": strconv.Itoa(pg)})
	})
	b.WriteString(`</div>`)
	return b.String()
}

func renderCMSEditorV5Body(
	prefix string,
	ct ContentTypeSpec,
	item ContentItem,
	isCreate bool,
	revs []ContentRevision,
	terms []Term,
	media []MediaItem,
	verr *ValidationError,
	csrfToken string,
	ext cmsEditorV5Extras,
) string {
	cmsBase := prefix + "/cms/" + ct.Slug
	sing := singularName(ct.SingularTitle, ct.Title)
	actionURL := cmsBase
	if !isCreate && item.ID != "" {
		actionURL = cmsBase + "/" + url.PathEscape(item.ID)
	}
	autosaveEndpoint := prefix + "/api/cms/" + ct.Slug + "/autosave"
	if !isCreate && item.ID != "" {
		autosaveEndpoint = fmt.Sprintf("%s/api/cms/%s/%s/autosave", prefix, ct.Slug, url.PathEscape(item.ID))
	}

	blocks := item.Blocks
	if len(blocks) == 0 {
		blocks = []ContentBlock{{Type: "paragraph", Text: ""}}
	}
	blocksBytes, _ := json.MarshalIndent(blocks, "", "  ")
	customCSV := strings.Join(ext.CustomBlockTypes, ",")
	isTranslation := ext.ActiveLocale != "" && ext.DefaultLocale != "" && ext.ActiveLocale != ext.DefaultLocale

	if ext.ClassicMode {
		return renderClassicEditorBody(prefix, ct, item, isCreate, revs, terms, media, verr, csrfToken, ext, actionURL, string(blocksBytes))
	}

	collabAttr := ""
	if !isCreate && item.ID != "" {
		collabAttr = fmt.Sprintf(` data-rg-collab-endpoint="%s/%s/collab"`, html.EscapeString(cmsBase), url.PathEscape(item.ID))
	}
	ivSec := ext.AutosaveSec
	if ivSec <= 0 {
		ivSec = 30
	}
	return renderCMSEditorV5BodyClean(prefix, ct, item, isCreate, revs, terms, media, verr, csrfToken, ext, cmsBase, sing, actionURL, autosaveEndpoint, string(blocksBytes), customCSV, isTranslation, collabAttr, ivSec)
}

func renderCMSEditorV5BodyClean(
	prefix string,
	ct ContentTypeSpec,
	item ContentItem,
	isCreate bool,
	revs []ContentRevision,
	terms []Term,
	media []MediaItem,
	verr *ValidationError,
	csrfToken string,
	ext cmsEditorV5Extras,
	cmsBase, sing, actionURL, autosaveEndpoint, blocksJSON, customCSV string,
	isTranslation bool,
	collabAttr string,
	ivSec int,
) string {
	var b strings.Builder
	b.WriteString(`<div class="rg-gutenberg-shell" data-rg-gutenberg="true">`)

	// 1. Top 60px Gutenberg Header Bar
	b.WriteString(`<header class="rg-gb-header"><div class="rg-gb-header-left">`)
	fmt.Fprintf(&b, `<a class="rg-gb-back-tile" href="%s" aria-label="View %s">%s</a>`,
		html.EscapeString(cmsBase), html.EscapeString(ct.Title), rawgoBrandEmblemSVG(32))
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-inserter-btn" data-rg-gb-toggle="inserter" aria-expanded="false" aria-label="Toggle block inserter">%s</button>`,
		gbIconSVG("plus"))
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn" aria-label="Tools">%s</button>`, gbIconSVG("pencil"))
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn" data-rg-gb-undo="true" aria-label="Undo">%s</button>`, gbIconSVG("undo"))
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn" data-rg-gb-redo="true" aria-label="Redo">%s</button>`, gbIconSVG("redo"))
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn" data-rg-gb-toggle="overview" aria-expanded="false" aria-label="Document Overview">%s</button>`,
		gbIconSVG("list-view"))
	b.WriteString(`</div>`)

	docBarTitle := item.Title
	if strings.TrimSpace(docBarTitle) == "" {
		docBarTitle = "No title"
	}
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-doc-bar" data-rg-open-palette="rg-cmd-palette"><span class="rg-gb-doc-bar-title">%s <span class="rg-gb-doc-bar-type">&middot; %s</span></span><span class="rg-gb-doc-bar-kbd">&#8984;K</span></button>`,
		html.EscapeString(docBarTitle), html.EscapeString(sing))

	b.WriteString(`<div class="rg-gb-header-right">`)
	b.WriteString(`<span class="description" data-rg-autosave-status="true" aria-live="polite"></span>`)
	b.WriteString(`<button type="submit" form="rg-cms-editor-form" name="_intent" value="draft" class="rg-gb-text-btn">Save draft</button>`)

	b.WriteString(`<div class="rg-gb-dropdown">`)
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn" data-rg-gb-menu="gb-preview-menu" aria-expanded="false" aria-label="View">%s</button>`, gbIconSVG("laptop"))
	b.WriteString(`<div id="gb-preview-menu" class="rg-gb-dropdown-menu" hidden>`)
	b.WriteString(`<button type="button" data-rg-gb-viewport="desktop">Desktop</button>`)
	b.WriteString(`<button type="button" data-rg-gb-viewport="tablet">Tablet</button>`)
	b.WriteString(`<button type="button" data-rg-gb-viewport="mobile">Mobile</button>`)
	if ext.DirectPreviewURL != "" {
		fmt.Fprintf(&b, `<a href="%s" target="_blank" rel="noopener">Preview in new tab</a>`, html.EscapeString(ext.DirectPreviewURL))
	}
	b.WriteString(`</div></div>`)

	if ext.DirectPreviewURL != "" {
		fmt.Fprintf(&b, `<a class="rg-gb-icon-btn" href="%s" target="_blank" rel="noopener" aria-label="View %s">%s</a>`,
			html.EscapeString(ext.DirectPreviewURL), html.EscapeString(sing), gbIconSVG("external"))
	}

	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn" data-rg-gb-toggle="inspector" aria-pressed="true" aria-label="Settings">%s</button>`,
		gbIconSVG("sidebar"))

	if !ext.CanPublish {
		b.WriteString(`<button type="submit" form="rg-cms-editor-form" name="_intent" value="submit_review" class="rg-gb-publish-btn">Submit for Review</button>`)
	} else if !isCreate && item.Status == StatusPublished {
		b.WriteString(`<button type="submit" form="rg-cms-editor-form" name="_intent" value="publish" class="rg-gb-publish-btn">Save</button>`)
	} else {
		b.WriteString(`<button type="button" class="rg-gb-publish-btn" data-rg-gb-open-prepublish="true">Publish</button>`)
	}

	classicHref := actionURL + "?classic=1"
	if isCreate {
		classicHref = cmsBase + "/new?classic=1"
	}
	b.WriteString(`<div class="rg-gb-dropdown">`)
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn" data-rg-gb-menu="gb-options-menu" aria-expanded="false" aria-label="Options">%s</button>`, gbIconSVG("more-vertical"))
	b.WriteString(`<div id="gb-options-menu" class="rg-gb-dropdown-menu" hidden>`)
	b.WriteString(`<button type="button" data-rg-gb-fullscreen-toggle="true">Fullscreen mode</button>`)
	fmt.Fprintf(&b, `<a href="%s">Switch to Classic Editor</a>`, html.EscapeString(classicHref))
	b.WriteString(`<button type="button" data-rg-gb-copy-blocks="true">Copy all blocks</button>`)
	b.WriteString(`</div></div></div></header>`)

	// 2. Main 3-Pane Body
	b.WriteString(`<div class="rg-gb-body">`)

	// Left 350px Secondary Sidebar
	b.WriteString(`<aside id="rg-gb-secondary-sidebar" class="rg-gb-secondary-sidebar" aria-label="Block library and document overview" hidden>`)
	b.WriteString(`<div id="rg-gb-pane-inserter" data-rg-gb-pane="inserter">`)
	b.WriteString(`<div class="rg-gb-panel-tabs" role="tablist" aria-label="Block inserter tabs">`)
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" aria-selected="true">Blocks</button>`)
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" aria-selected="false">Patterns</button>`)
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" aria-selected="false">Media</button>`)
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn rg-gb-panel-close" data-rg-gb-close-secondary="true" aria-label="Close block inserter">%s</button>`, gbIconSVG("close"))
	b.WriteString(`</div>`)
	b.WriteString(`<div class="rg-gb-inserter-search"><input type="search" id="rg-gb-inserter-filter" placeholder="Search" aria-label="Search blocks"></div>`)
	b.WriteString(`<div class="rg-gb-inserter-section-title">Text</div><div class="rg-gb-block-grid">`)
	for _, blk := range [][3]string{
		{"paragraph", "Paragraph", "paragraph"},
		{"heading", "Heading", "heading"},
		{"list", "List", "list"},
		{"quote", "Quote", "quote"},
		{"code", "Code", "code"},
		{"table", "Table", "table"},
	} {
		fmt.Fprintf(&b, `<button type="button" class="rg-gb-block-tile" data-rg-insert-block="%s">%s<span>%s</span></button>`, blk[0], gbIconSVG(blk[2]), blk[1])
	}
	b.WriteString(`</div><div class="rg-gb-inserter-section-title">Media &amp; Design</div><div class="rg-gb-block-grid">`)
	for _, blk := range [][3]string{
		{"image", "Image", "image"},
		{"callout", "Callout", "callout"},
		{"button", "Buttons", "button"},
		{"divider", "Separator", "divider"},
		{"html", "Custom HTML", "html"},
	} {
		fmt.Fprintf(&b, `<button type="button" class="rg-gb-block-tile" data-rg-insert-block="%s">%s<span>%s</span></button>`, blk[0], gbIconSVG(blk[2]), blk[1])
	}
	for _, cbt := range ext.CustomBlockTypes {
		fmt.Fprintf(&b, `<button type="button" class="rg-gb-block-tile" data-rg-insert-block="%s">%s<span>%s</span></button>`,
			html.EscapeString(cbt), gbIconSVG("custom"), html.EscapeString(cbt))
	}
	b.WriteString(`</div></div>`)

	b.WriteString(`<div id="rg-gb-pane-overview" data-rg-gb-pane="overview" hidden>`)
	b.WriteString(`<div class="rg-gb-panel-tabs" role="tablist" aria-label="Document Overview">`)
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-overview-tab="listview" aria-selected="true">List View</button>`)
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-overview-tab="outline" aria-selected="false">Outline</button>`)
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn rg-gb-panel-close" data-rg-gb-close-secondary="true" aria-label="Close document overview">%s</button>`, gbIconSVG("close"))
	b.WriteString(`</div>`)
	b.WriteString(`<div data-rg-gb-overview-body="listview"><ul class="rg-gb-listview" data-rg-gb-listview="true"></ul></div>`)
	b.WriteString(`<div data-rg-gb-overview-body="outline" hidden><div class="rg-gb-outline-stats" data-rg-word-stats="true"></div><ul class="rg-gb-listview" data-rg-block-outline="true"></ul></div>`)
	b.WriteString(`</div></aside>`)

	// Center Document Canvas
	b.WriteString(`<div class="rg-gb-canvas-wrap" data-rg-gb-canvas-wrap="true"><div class="rg-gb-notices">`)
	if ext.Autosave != nil && ext.Conflict == nil {
		restoreAction := cmsBase + "/autosave/restore"
		discardAction := cmsBase + "/autosave/discard"
		if !isCreate && item.ID != "" {
			restoreAction = fmt.Sprintf("%s/%s/autosave/restore", cmsBase, url.PathEscape(item.ID))
			discardAction = fmt.Sprintf("%s/%s/autosave/discard", cmsBase, url.PathEscape(item.ID))
		}
		b.WriteString(`<div class="notice notice-warning" role="alert"><p>`)
		fmt.Fprintf(&b, `There is a <strong>newer autosave</strong> of this entry (%s). `, html.EscapeString(ext.Autosave.UpdatedAt.Format(time.RFC3339)))
		fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button button-small button-primary">Restore Autosave</button></form> `,
			html.EscapeString(restoreAction), html.EscapeString(csrfToken))
		fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button button-small">Dismiss</button></form>`,
			html.EscapeString(discardAction), html.EscapeString(csrfToken))
		b.WriteString(`</p></div>`)
	}
	if ext.Conflict != nil {
		b.WriteString(`<div class="notice notice-error" role="alert"><p>`)
		fmt.Fprintf(&b, `<strong>Edit Conflict Detected:</strong> Revision v%d was saved by %q while you were editing v%d. Your changes were preserved in your personal autosave.`,
			ext.Conflict.CurrentRevision, html.EscapeString(ext.Conflict.CurrentAuthorID), ext.Conflict.BaseRevision)
		b.WriteString(`</p></div>`)
	}
	if verr != nil && len(verr.Errors) > 0 {
		b.WriteString(`<div class="notice notice-error" role="alert"><p>Please fix the validation errors highlighted below.</p></div>`)
	}
	if ext.ActiveDiff != nil {
		d := ext.ActiveDiff
		b.WriteString(`<div class="postbox"><div class="postbox-header">`)
		fmt.Fprintf(&b, `<h2 class="hndle">Revision Diff (v%d &rarr; v%d)</h2></div><div class="inside">`, d.FromRevision, d.ToRevision)
		fmt.Fprintf(&b, `<p>+%d added, -%d removed, ~%d modified blocks.</p>`, d.BlocksAdded, d.BlocksRemoved, d.BlocksEdited)
		for _, ln := range d.SummaryLines {
			fmt.Fprintf(&b, `<div class="rg-diff-edited">%s</div>`, html.EscapeString(ln))
		}
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div>`)

	fmt.Fprintf(&b, `<form id="rg-cms-editor-form" method="post" action="%s" data-rg-autosave-form="true" data-rg-autosave-endpoint="%s" data-rg-autosave-interval="%d"%s novalidate>`,
		html.EscapeString(actionURL), html.EscapeString(autosaveEndpoint), ivSec, collabAttr)
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))
	fmt.Fprintf(&b, `<input type="hidden" name="base_revision" value="%d">`, item.CurrentRevision)
	if isTranslation {
		fmt.Fprintf(&b, `<input type="hidden" name="_locale" value="%s">`, html.EscapeString(ext.ActiveLocale))
	}
	if ext.Conflict != nil {
		b.WriteString(`<input type="hidden" name="force_overwrite" value="true">`)
	}

	b.WriteString(`<div class="rg-gb-writing-flow">`)
	titleInvalid := ` aria-invalid="false"`
	if verr != nil && len(verr.Errors["title"]) > 0 {
		titleInvalid = ` aria-invalid="true"`
	}
	fmt.Fprintf(&b, `<label class="screen-reader-text" for="cms-title">Title</label><input id="cms-title" class="rg-gb-title-input" type="text" name="title" value="%s" placeholder="Add title" required%s>`,
		html.EscapeString(item.Title), titleInvalid)

	// Floating 48px Contextual Block Toolbar
	b.WriteString(`<div id="rg-gb-contextual-toolbar" class="rg-gb-block-toolbar" role="toolbar" aria-label="Block tools" hidden>`)
	b.WriteString(`<div class="rg-gb-toolbar-group"><span id="rg-gb-active-block-icon" class="rg-gb-toolbar-btn" aria-hidden="true"></span>`)
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-toolbar-btn" data-rg-toolbar-act="up" aria-label="Move up">%s</button>`, gbIconSVG("chevron-up"))
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-toolbar-btn" data-rg-toolbar-act="down" aria-label="Move down">%s</button>`, gbIconSVG("chevron-down"))
	b.WriteString(`</div><div class="rg-gb-toolbar-group">`)
	b.WriteString(`<button type="button" class="rg-gb-toolbar-btn" data-rg-toolbar-act="bold" aria-label="Bold"><strong>B</strong></button>`)
	b.WriteString(`<button type="button" class="rg-gb-toolbar-btn" data-rg-toolbar-act="italic" aria-label="Italic"><em>I</em></button>`)
	b.WriteString(`<button type="button" class="rg-gb-toolbar-btn" data-rg-toolbar-act="link" aria-label="Link">Link</button>`)
	b.WriteString(`</div><div class="rg-gb-toolbar-group">`)
	b.WriteString(`<button type="button" class="rg-gb-toolbar-btn" data-rg-toolbar-act="duplicate" aria-label="Duplicate block">Duplicate</button>`)
	b.WriteString(`<button type="button" class="rg-gb-toolbar-btn" data-rg-toolbar-act="insert-after" aria-label="Insert after">+ Below</button>`)
	b.WriteString(`<button type="button" class="rg-gb-toolbar-btn button-link-delete" data-rg-toolbar-act="remove" aria-label="Remove block">Remove</button>`)
	b.WriteString(`</div></div>`)

	if ct.SupportsBlocks {
		fmt.Fprintf(&b, `<div data-rg-block-composer="true" data-target="rg-blocks-json" data-rg-custom-blocks="%s"></div>`, html.EscapeString(customCSV))
		fmt.Fprintf(&b, `<label class="screen-reader-text" for="rg-blocks-json">Blocks JSON</label><textarea id="rg-blocks-json" name="blocks_json" rows="8" hidden>%s</textarea>`,
			html.EscapeString(blocksJSON))
	}
	b.WriteString(`</div></form></div>`)

	// Right 280px Settings Inspector & Pre-Publish Panel
	b.WriteString(`<aside id="rg-gb-inspector" class="rg-gb-inspector" aria-label="Editor settings">`)

	// Pre-Publish Drawer (slides over inspector when Publish clicked)
	b.WriteString(`<div id="rg-gb-prepublish-panel" hidden>`)
	b.WriteString(`<div class="rg-gb-summary"><div class="rg-gb-summary-head"><strong>Are you ready to publish?</strong></div>`)
	b.WriteString(`<p class="description">Double-check your settings before publishing.</p>`)
	b.WriteString(`<p><strong>Visibility:</strong> Public</p><p><strong>Publish:</strong> Immediately</p>`)
	b.WriteString(`<div class="actions"><button type="submit" form="rg-cms-editor-form" name="_intent" value="publish" class="rg-gb-publish-btn">Publish</button> <button type="button" class="button" data-rg-gb-close-prepublish="true">Cancel</button></div>`)
	b.WriteString(`</div></div>`)

	// Main Inspector Tabs (Post / Block)
	b.WriteString(`<div id="rg-gb-inspector-main">`)
	b.WriteString(`<div class="rg-gb-panel-tabs" role="tablist" aria-label="Settings tabs">`)
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-inspector-tab="document" aria-selected="true">%s</button>`, html.EscapeString(sing))
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-inspector-tab="block" aria-selected="false">Block</button>`)
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn rg-gb-panel-close" data-rg-gb-toggle="inspector" aria-label="Close settings">%s</button>`, gbIconSVG("close"))
	b.WriteString(`</div>`)

	// Document (Post / Page) Tab Panel
	b.WriteString(`<div data-rg-gb-inspector-body="document">`)
	b.WriteString(`<div class="rg-gb-summary">`)
	fmt.Fprintf(&b, `<div class="rg-gb-summary-head">%s <span>%s</span></div>`, wpMenuSVG("post"), html.EscapeString(docBarTitle))

	// Featured Image button
	fmt.Fprintf(&b, `<input type="hidden" form="rg-cms-editor-form" id="rg-featured-media-input" name="featured_media_id" value="%s">`, html.EscapeString(item.FeaturedMediaID))
	b.WriteString(`<div id="rg-featured-preview" class="description">`)
	if item.FeaturedMediaID != "" {
		fmt.Fprintf(&b, `Featured Media: <code>%s</code>`, html.EscapeString(item.FeaturedMediaID))
	}
	b.WriteString(`</div>`)
	b.WriteString(`<button type="button" class="rg-gb-featured-btn" data-rg-open-media-picker="rg-featured-picker-dialog">Set featured image</button>`)

	if item.Excerpt != "" {
		fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(truncateRunes(item.Excerpt, 120)))
	}
	b.WriteString(`<dl class="rg-gb-meta-grid">`)

	curStatus := string(item.Status)
	if curStatus == "" {
		curStatus = string(StatusDraft)
	}
	b.WriteString(`<dt><label for="gb-status">Status</label></dt><dd><select form="rg-cms-editor-form" id="gb-status" name="status">`)
	stChoices := [][2]string{{"draft", "Draft"}, {"in_review", "Pending Review"}}
	if ext.CanPublish {
		stChoices = append(stChoices, [2]string{"published", "Published"}, [2]string{"scheduled", "Scheduled"})
	}
	for _, st := range stChoices {
		sel := ""
		if curStatus == st[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, st[0], sel, st[1])
	}
	b.WriteString(`</select></dd>`)

	pubAtVal := ""
	if item.PublishAt != nil {
		pubAtVal = item.PublishAt.UTC().Format("2006-01-02T15:04")
	}
	fmt.Fprintf(&b, `<dt><label for="gb-pub-at">Publish</label></dt><dd><input form="rg-cms-editor-form" id="gb-pub-at" type="datetime-local" name="publish_at" value="%s"></dd>`,
		html.EscapeString(pubAtVal))

	vis := item.Visibility
	if vis == "" {
		vis = "public"
	}
	b.WriteString(`<dt><label for="rg-vis-select">Visibility</label></dt><dd><select form="rg-cms-editor-form" id="rg-vis-select" name="visibility" data-rg-visibility-select="rg-vis-pass-wrap">`)
	for _, vp := range [][2]string{{"public", "Public"}, {"private", "Private"}, {"password", "Password protected"}} {
		sel := ""
		if vis == vp[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, vp[0], sel, vp[1])
	}
	b.WriteString(`</select></dd>`)

	fmt.Fprintf(&b, `<dt><label for="cms-slug">Slug</label></dt><dd><input form="rg-cms-editor-form" id="cms-slug" type="text" name="slug" value="%s" placeholder="auto-generated"></dd>`,
		html.EscapeString(item.Slug))

	if ext.CanEditOthers && len(ext.Authors) > 0 {
		b.WriteString(`<dt><label for="gb-author">Author</label></dt><dd><select form="rg-cms-editor-form" id="gb-author" name="author_id">`)
		for _, u := range ext.Authors {
			sel := ""
			if u.ID == item.AuthorID {
				sel = " selected"
			}
			lbl := u.DisplayName
			if lbl == "" {
				lbl = u.Username
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(u.ID), sel, html.EscapeString(lbl))
		}
		b.WriteString(`</select></dd>`)
	}

	cmtOpen := item.CommentStatus != "closed"
	b.WriteString(`<dt><label for="gb-comments">Discussion</label></dt><dd><select form="rg-cms-editor-form" id="gb-comments" name="comment_status">`)
	if cmtOpen {
		b.WriteString(`<option value="open" selected>Open</option><option value="closed">Closed</option>`)
	} else {
		b.WriteString(`<option value="open">Open</option><option value="closed" selected>Closed</option>`)
	}
	b.WriteString(`</select></dd></dl>`)

	pwHidden := " hidden"
	if vis == "password" {
		pwHidden = ""
	}
	fmt.Fprintf(&b, `<div id="rg-vis-pass-wrap" data-rg-password-field="true"%s><label for="gb-vis-pw">Post Password</label><input form="rg-cms-editor-form" id="gb-vis-pw" type="text" name="visibility_password" value=""></div>`,
		pwHidden)

	if ct.Slug == "post" {
		stChk := ""
		if item.Sticky {
			stChk = " checked"
		}
		fmt.Fprintf(&b, `<p><label><input form="rg-cms-editor-form" type="checkbox" name="sticky" value="true"%s> Stick to the top of the blog</label></p>`, stChk)
	}
	if ct.Hierarchical {
		b.WriteString(`<p><label for="gb-parent">Parent Page</label><select form="rg-cms-editor-form" id="gb-parent" name="parent_id"><option value="">(no parent)</option>`)
		for _, cand := range ext.ParentOptions {
			if cand.ID == item.ID {
				continue
			}
			sel := ""
			if cand.ID == item.ParentID {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(cand.ID), sel, html.EscapeString(cand.Title))
		}
		fmt.Fprintf(&b, `</select></p><p><label for="gb-order">Order</label> <input form="rg-cms-editor-form" id="gb-order" class="small-text" type="number" name="menu_order" value="%d"></p>`, item.MenuOrder)
	}

	if !isCreate && item.ID != "" && !isTranslation {
		fmt.Fprintf(&b, `<form method="post" action="%s/%s/trash"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="rg-gb-trash-btn">Move to trash</button></form>`,
			html.EscapeString(cmsBase), url.PathEscape(item.ID), html.EscapeString(csrfToken))
	}
	b.WriteString(`</div>`)

	// Collapsible Inspector Accordions
	if ct.Slug != "page" && len(terms) > 0 {
		b.WriteString(`<details class="rg-gb-accordion" open><summary>Categories</summary><div class="rg-gb-accordion-body"><ul class="cat-checklist">`)
		for _, tm := range terms {
			if tm.Taxonomy == "tag" {
				continue
			}
			chk := ""
			if slices.Contains(item.TermIDs, tm.ID) {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<li><label><input form="rg-cms-editor-form" type="checkbox" name="term_ids" value="%s"%s> %s</label></li>`,
				html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name))
		}
		b.WriteString(`</ul></div></details>`)

		b.WriteString(`<details class="rg-gb-accordion"><summary>Tags</summary><div class="rg-gb-accordion-body">`)
		for _, tm := range terms {
			if tm.Taxonomy != "tag" {
				continue
			}
			chk := ""
			if slices.Contains(item.TermIDs, tm.ID) {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<label class="inline-check-label"><input form="rg-cms-editor-form" type="checkbox" name="term_ids" value="%s"%s> %s</label> `,
				html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name))
		}
		b.WriteString(`</div></details>`)
	}

	if ct.SupportsExcerpt {
		b.WriteString(`<details class="rg-gb-accordion"><summary>Excerpt</summary><div class="rg-gb-accordion-body">`)
		fmt.Fprintf(&b, `<label class="screen-reader-text" for="cms-excerpt">Write an excerpt</label><textarea form="rg-cms-editor-form" id="cms-excerpt" name="excerpt" rows="3">%s</textarea>`,
			html.EscapeString(item.Excerpt))
		b.WriteString(`</div></details>`)
	}

	if len(ct.Fields) > 0 {
		b.WriteString(`<details class="rg-gb-accordion" open><summary>Structured Fields</summary><div class="rg-gb-accordion-body">`)
		for _, f := range ct.Fields {
			var val any
			if item.Fields != nil {
				val = item.Fields[f.Name]
			}
			var errs []string
			if verr != nil {
				errs = verr.Errors[f.Name]
			}
			id := "ct-field-" + f.Name
			fmt.Fprintf(&b, `<p><label for="%s">%s</label><br><input form="rg-cms-editor-form" id="%s" type="text" name="%s" value="%s"></p>`,
				html.EscapeString(id), html.EscapeString(f.Label), html.EscapeString(id), html.EscapeString(f.Name), html.EscapeString(strOrEmpty(val)))
			if len(errs) > 0 {
				fmt.Fprintf(&b, `<span class="rg-field-error">%s</span>`, html.EscapeString(strings.Join(errs, "; ")))
			}
		}
		b.WriteString(`</div></details>`)
	}

	if !isCreate && len(revs) > 0 {
		fmt.Fprintf(&b, `<details class="rg-gb-accordion"><summary>Revisions (%d)</summary><div class="rg-gb-accordion-body">`, len(revs))
		fmt.Fprintf(&b, `<p><label for="cms-change-note">Revision note</label><input form="rg-cms-editor-form" id="cms-change-note" type="text" name="change_note" placeholder="Describe edits..."></p>`)
		for i := len(revs) - 1; i >= 0; i-- {
			rv := revs[i]
			fmt.Fprintf(&b, `<div class="description"><strong>v%d</strong> (%s) `, rv.Revision, html.EscapeString(string(rv.Status)))
			if rv.Revision != item.CurrentRevision {
				fmt.Fprintf(&b, `<a href="%s?diff_from=%d&amp;diff_to=%d">Diff</a> `, html.EscapeString(actionURL), rv.Revision, item.CurrentRevision)
				fmt.Fprintf(&b, `<form method="post" action="%s/%s/rollback" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="revision" value="%d"><button type="submit" class="button-link">Restore</button></form>`,
					html.EscapeString(cmsBase), url.PathEscape(item.ID), html.EscapeString(csrfToken), rv.Revision)
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div></details>`)
	}

	if !isCreate && len(ext.Locales) > 1 {
		b.WriteString(`<details class="rg-gb-accordion"><summary>Languages</summary><div class="rg-gb-accordion-body">`)
		for _, loc := range ext.Locales {
			href := actionURL + "?locale=" + url.QueryEscape(loc.Code)
			if loc.Code == ext.DefaultLocale {
				href = actionURL
			}
			fmt.Fprintf(&b, `<a class="button button-small" href="%s">%s</a> `, html.EscapeString(href), html.EscapeString(strings.ToUpper(loc.Code)))
		}
		b.WriteString(`</div></details>`)
	}

	if len(ext.PreviewLinks) > 0 {
		b.WriteString(`<details class="rg-gb-accordion"><summary>Theme Previews</summary><div class="rg-gb-accordion-body">`)
		for thTitle, href := range ext.PreviewLinks {
			fmt.Fprintf(&b, `<p><a href="%s" target="_blank" rel="noopener">Preview in %s</a></p>`, html.EscapeString(href), html.EscapeString(thTitle))
		}
		b.WriteString(`</div></details>`)
	}

	b.WriteString(`<details class="rg-gb-accordion"><summary>Editorial Assist</summary><div class="rg-gb-accordion-body" data-rg-ai-copilot="true">`)
	fmt.Fprintf(&b, `<input type="hidden" data-rg-copilot-type="true" value="%s"><input type="hidden" data-rg-copilot-locale="true" value="%s">`,
		html.EscapeString(ct.Slug), html.EscapeString(ext.ActiveLocale))
	b.WriteString(`<button type="button" class="button button-small" data-rg-copilot-run="summarize">Generate Summary &amp; Links</button><div data-rg-copilot-output="true"></div>`)
	b.WriteString(`</div></details>`)
	b.WriteString(`</div>`)

	// Block Inspector Tab Panel
	b.WriteString(`<div data-rg-gb-inspector-body="block" hidden><div class="rg-gb-summary" data-rg-gb-block-inspector="true"><p class="description">No block selected.</p></div></div>`)
	b.WriteString(`</div></aside></div>`)

	// 3. Bottom 25px Block Breadcrumb Footer
	fmt.Fprintf(&b, `<footer class="rg-gb-breadcrumbs" aria-label="Block breadcrumb"><span>%s</span><span data-rg-gb-active-crumb="true"></span></footer>`,
		html.EscapeString(sing))
	b.WriteString(`</div>`)

	// Featured Image Picker Modal (<dialog>)
	b.WriteString(`<dialog id="rg-featured-picker-dialog" class="rg-media-modal" aria-label="Featured image" closedby="any">`)
	b.WriteString(`<div class="media-modal-frame"><div class="media-frame-title"><h1>Featured image</h1><button type="button" class="media-modal-close" data-rg-close-dialog="rg-featured-picker-dialog" aria-label="Close">&times;</button></div>`)
	b.WriteString(`<div class="inside"><ul class="attachments">`)
	for _, m := range media {
		if strings.HasPrefix(m.MIMEType, "image/") {
			fmt.Fprintf(&b, `<li class="attachment" data-rg-pick-media-id="%s" data-rg-pick-media-url="%s" data-rg-pick-media-name="%s"><div class="attachment-preview"><img src="%s" alt="%s"></div><div class="filename">%s</div></li>`,
				html.EscapeString(m.ID), html.EscapeString(m.URL), html.EscapeString(m.Filename), html.EscapeString(m.URL), html.EscapeString(m.AltText), html.EscapeString(m.Filename))
		}
	}
	b.WriteString(`</ul></div></div></dialog>`)
	return b.String()
}

func renderClassicEditorBody(
	prefix string,
	ct ContentTypeSpec,
	item ContentItem,
	isCreate bool,
	revs []ContentRevision,
	terms []Term,
	media []MediaItem,
	verr *ValidationError,
	csrfToken string,
	ext cmsEditorV5Extras,
	actionURL, blocksJSON string,
) string {
	cmsBase := prefix + "/cms/" + ct.Slug
	sing := singularName(ct.SingularTitle, ct.Title)
	blockHref := actionURL
	if isCreate {
		blockHref = cmsBase + "/new"
	}

	var b strings.Builder
	if isCreate {
		fmt.Fprintf(&b, `<h1 class="wp-heading-inline">Add New %s</h1>`, html.EscapeString(sing))
	} else {
		fmt.Fprintf(&b, `<h1 class="wp-heading-inline">Edit %s</h1>`, html.EscapeString(sing))
	}
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s">Switch to Block Editor</a>`, html.EscapeString(blockHref))
	b.WriteString(`<hr class="wp-header-end">`)

	fmt.Fprintf(&b, `<form id="post" method="post" action="%s">`, html.EscapeString(actionURL))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="base_revision" value="%d">`,
		html.EscapeString(csrfToken), item.CurrentRevision)

	b.WriteString(`<div id="poststuff"><div id="post-body" class="metabox-holder columns-2"><div id="post-body-content">`)
	b.WriteString(`<div id="titlediv"><label class="screen-reader-text" for="title">Add title</label>`)
	fmt.Fprintf(&b, `<input type="text" name="title" size="30" value="%s" id="title" autocomplete="off" placeholder="Add title" required>`, html.EscapeString(item.Title))
	fmt.Fprintf(&b, `<div class="inside"><strong>Permalink:</strong> <code>/%s/</code> <input type="text" name="slug" value="%s" placeholder="post-slug"></div></div>`,
		html.EscapeString(ct.Slug), html.EscapeString(item.Slug))

	b.WriteString(`<div class="wp-editor-tools"><button type="button" class="button" data-rg-open-media-picker="rg-featured-picker-dialog">Add Media</button></div>`)
	b.WriteString(`<div class="quicktags-toolbar"><button type="button" class="button button-small">b</button><button type="button" class="button button-small">i</button><button type="button" class="button button-small">link</button><button type="button" class="button button-small">b-quote</button><button type="button" class="button button-small">code</button><button type="button" class="button button-small">ul</button><button type="button" class="button button-small">ol</button></div>`)
	fmt.Fprintf(&b, `<label class="screen-reader-text" for="content">Content blocks JSON</label><textarea class="wp-editor-area" rows="16" name="blocks_json" id="content">%s</textarea>`,
		html.EscapeString(blocksJSON))

	if ct.SupportsExcerpt {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Excerpt"))
		fmt.Fprintf(&b, `<div class="inside"><textarea name="excerpt" rows="3">%s</textarea></div></div>`, html.EscapeString(item.Excerpt))
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div id="postbox-container-1" class="postbox-container">`)
	b.WriteString(`<div id="submitdiv" class="postbox">`)
	b.WriteString(renderPostboxHeader("Publish"))
	b.WriteString(`<div class="inside"><p><button type="submit" name="_intent" value="draft" class="button">Save Draft</button></p>`)
	fmt.Fprintf(&b, `<p>Status: <strong>%s</strong></p><p>Visibility: <strong>Public</strong></p>`, html.EscapeString(string(item.Status)))
	b.WriteString(`<div id="major-publishing-actions"><div>`)
	if !isCreate && item.ID != "" {
		fmt.Fprintf(&b, `<a class="button-link button-link-delete" href="%s">Cancel</a>`, html.EscapeString(cmsBase))
	}
	b.WriteString(`</div><div><button type="submit" name="_intent" value="publish" class="button button-primary">Publish</button></div></div></div></div>`)

	if len(terms) > 0 {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Categories"))
		b.WriteString(`<div class="inside"><ul class="cat-checklist">`)
		for _, tm := range terms {
			chk := ""
			if slices.Contains(item.TermIDs, tm.ID) {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<li><label><input type="checkbox" name="term_ids" value="%s"%s> %s</label></li>`,
				html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name))
		}
		b.WriteString(`</ul></div></div>`)
	}
	b.WriteString(`</div></div></div></form>`)
	return b.String()
}

func renderTaxonomiesV5Body(prefix string, specs []TaxonomySpec, activeTaxonomy, search string, terms []Term, usageCounts map[string]int, editTerm *Term, csrfToken string) string {
	var activeSpec TaxonomySpec
	for _, sp := range specs {
		if sp.Slug == activeTaxonomy {
			activeSpec = sp
			break
		}
	}
	if activeSpec.Slug == "" && len(specs) > 0 {
		activeSpec = specs[0]
		activeTaxonomy = activeSpec.Slug
	}
	sing := singularName("", activeSpec.Title)
	if activeSpec.Slug == "category" {
		sing = "Category"
	} else if activeSpec.Slug == "tag" {
		sing = "Tag"
	}

	needle := strings.ToLower(strings.TrimSpace(search))
	var filtered, allInTax []Term
	termByID := make(map[string]Term)
	for _, tm := range terms {
		termByID[tm.ID] = tm
		if tm.Taxonomy == activeTaxonomy {
			allInTax = append(allInTax, tm)
			if needle == "" || strings.Contains(strings.ToLower(tm.Name), needle) || strings.Contains(strings.ToLower(tm.Slug), needle) {
				filtered = append(filtered, tm)
			}
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1><hr class="wp-header-end">`, html.EscapeString(activeSpec.Title))

	// Right-floated Search Categories
	fmt.Fprintf(&b, `<form method="get" action="%s/taxonomies"><input type="hidden" name="taxonomy" value="%s"><p class="search-box">`,
		html.EscapeString(prefix), html.EscapeString(activeTaxonomy))
	fmt.Fprintf(&b, `<label class="screen-reader-text" for="tag-search-input">Search %s:</label>`, html.EscapeString(activeSpec.Title))
	fmt.Fprintf(&b, `<input type="search" id="tag-search-input" name="q" value="%s">`, html.EscapeString(search))
	fmt.Fprintf(&b, `<button type="submit" class="button">Search %s</button></p></form>`, html.EscapeString(activeSpec.Title))

	// #col-container (35% #col-left Add/Edit form | 65% #col-right .wp-list-table)
	b.WriteString(`<div id="col-container" class="wp-clearfix"><div id="col-left"><div class="col-wrap"><div class="form-wrap">`)
	if editTerm != nil {
		fmt.Fprintf(&b, `<h2>Edit %s</h2><form method="post" action="%s/taxonomies/%s/edit">`, html.EscapeString(sing), html.EscapeString(prefix), url.PathEscape(editTerm.ID))
	} else {
		fmt.Fprintf(&b, `<h2>Add New %s</h2><form method="post" action="%s/taxonomies">`, html.EscapeString(sing), html.EscapeString(prefix))
	}
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="taxonomy" value="%s">`,
		html.EscapeString(csrfToken), html.EscapeString(activeTaxonomy))
	nameVal, slugVal, descVal, parentVal := "", "", "", ""
	if editTerm != nil {
		nameVal = editTerm.Name
		slugVal = editTerm.Slug
		descVal = editTerm.Description
		parentVal = editTerm.ParentID
	}
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="tag-name">Name</label><input id="tag-name" type="text" name="name" value="%s" required><p>The name is how it appears on your site.</p></div>`, html.EscapeString(nameVal))
	fmt.Fprintf(&b, `<div class="form-field"><label for="tag-slug">Slug</label><input id="tag-slug" type="text" name="slug" value="%s"><p>The &ldquo;slug&rdquo; is the URL-friendly version of the name. It is usually all lowercase and contains only letters, numbers, and hyphens.</p></div>`, html.EscapeString(slugVal))
	if activeSpec.Hierarchical {
		b.WriteString(`<div class="form-field"><label for="parent">Parent Category</label><select id="parent" name="parent_id"><option value="">None</option>`)
		for _, cand := range allInTax {
			if editTerm != nil && cand.ID == editTerm.ID {
				continue
			}
			sel := ""
			if cand.ID == parentVal {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(cand.ID), sel, html.EscapeString(cand.Name))
		}
		b.WriteString(`</select><p>Categories, unlike tags, can have a hierarchy.</p></div>`)
	}
	fmt.Fprintf(&b, `<div class="form-field"><label for="tag-description">Description</label><textarea id="tag-description" name="description" rows="5">%s</textarea><p>The description is not prominent by default; however, some themes may show it.</p></div>`, html.EscapeString(descVal))
	btnLbl := "Add New " + sing
	if editTerm != nil {
		btnLbl = "Update"
	}
	fmt.Fprintf(&b, `<p class="submit"><button type="submit" class="button button-primary">%s</button></p></form></div></div></div>`, html.EscapeString(btnLbl))

	// Right 65% column
	b.WriteString(`<div id="col-right"><div class="col-wrap">`)
	fmt.Fprintf(&b, `<form id="rg-tax-bulk-form" method="post" action="%s/taxonomies/bulk-delete"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="taxonomy" value="%s">`,
		html.EscapeString(prefix), html.EscapeString(csrfToken), html.EscapeString(activeTaxonomy))
	b.WriteString(`<div class="tablenav top"><div class="actions bulkactions"><select name="action"><option value="">Bulk actions</option><option value="delete">Delete</option></select><button type="submit" class="button action">Apply</button></div>`)
	fmt.Fprintf(&b, `<div class="tablenav-pages"><span class="displaying-num">%d items</span></div></div>`, len(filtered))

	taxBaseHref := fmt.Sprintf("%s/taxonomies?taxonomy=%s", html.EscapeString(prefix), url.QueryEscape(activeTaxonomy))
	b.WriteString(`<table class="wp-list-table widefat fixed striped tags"><thead><tr>`)
	b.WriteString(`<td class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-tax-check" aria-label="Select all"></td>`)
	fmt.Fprintf(&b, `<th scope="col" class="manage-column column-name column-primary sortable asc"><a href="%s"><span>Name</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`, taxBaseHref)
	fmt.Fprintf(&b, `<th scope="col" class="manage-column column-description sortable desc"><a href="%s"><span>Description</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`, taxBaseHref)
	fmt.Fprintf(&b, `<th scope="col" class="manage-column column-slug sortable desc"><a href="%s"><span>Slug</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`, taxBaseHref)
	fmt.Fprintf(&b, `<th scope="col" class="manage-column column-posts num sortable desc"><a href="%s"><span>Count</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">▲</span><span class="sorting-indicator desc">▼</span></span></a></th>`, taxBaseHref)
	b.WriteString(`</tr></thead><tbody>`)
	if len(filtered) == 0 {
		b.WriteString(`<tr><td colspan="5">No terms found.</td></tr>`)
	}
	for _, tm := range filtered {
		pfx := ""
		if tm.ParentID != "" {
			if _, ok := termByID[tm.ParentID]; ok {
				pfx = "&mdash; "
			}
		}
		editHref := fmt.Sprintf("%s/taxonomies?taxonomy=%s&edit=%s", prefix, url.QueryEscape(activeTaxonomy), url.QueryEscape(tm.ID))
		desc := html.EscapeString(tm.Description)
		if desc == "" {
			desc = "&mdash;"
		}
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-tax-check" name="ids" value="%s" aria-label="Select %s"></th>`,
			html.EscapeString(tm.ID), html.EscapeString(tm.Name))
		fmt.Fprintf(&b, `<td class="name column-name has-row-actions column-primary"><strong><a class="row-title" href="%s">%s%s</a></strong>`,
			html.EscapeString(editHref), pfx, html.EscapeString(tm.Name))
		fmt.Fprintf(&b, `<div class="row-actions"><span class="edit"><a href="%s">Edit</a> | </span><span class="delete"><button type="submit" formaction="%s/taxonomies/%s/delete" class="button-link button-link-delete">Delete</button></span></div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`,
			html.EscapeString(editHref), html.EscapeString(prefix), url.PathEscape(tm.ID))
		fmt.Fprintf(&b, `<td class="description column-description" data-colname="Description">%s</td>`, desc)
		fmt.Fprintf(&b, `<td class="slug column-slug" data-colname="Slug">%s</td>`, html.EscapeString(tm.Slug))
		fmt.Fprintf(&b, `<td class="posts column-posts" data-colname="Count"><a href="%s/cms/post?term=%s">%d</a></td>`,
			html.EscapeString(prefix), url.QueryEscape(tm.ID), usageCounts[tm.ID])
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody><tfoot><tr><td class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-tax-check" aria-label="Select all"></td><th scope="col" class="column-primary">Name</th><th scope="col">Description</th><th scope="col">Slug</th><th scope="col">Count</th></tr></tfoot></table></form>`)
	b.WriteString(`</div></div></div>`)
	return b.String()
}

func renderMediaLibraryV5Body(prefix string, res MediaListResult, q MediaQuery, selected *MediaItem, selectedRefs []MediaUsageRef, canDelete bool, csrfToken string) string {
	base := prefix + "/media"
	mode := q.Mode
	if mode != "list" {
		mode = "grid"
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Media Library</h1>`)
	b.WriteString(`<button type="button" class="page-title-action" data-rg-toggle-uploader="rg-media-uploader">Add New Media File</button>`)
	b.WriteString(`<hr class="wp-header-end">`)

	// Uploader dropzone
	b.WriteString(`<div id="rg-media-uploader" class="upload-ui" data-rg-resumable-uploader="true" data-rg-upload-init="` + html.EscapeString(prefix+"/api/media/uploads") + `" hidden>`)
	fmt.Fprintf(&b, `<form method="post" action="%s" enctype="multipart/form-data">`, html.EscapeString(base))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s">`, html.EscapeString(csrfToken))
	b.WriteString(`<p><strong>Drop files to upload</strong> or select files</p>`)
	b.WriteString(`<p><input id="media-file" type="file" name="file" required> <input type="text" name="alt_text" placeholder="Alt text"> <button type="submit" class="button button-primary">Upload</button></p>`)
	b.WriteString(`<div data-rg-upload-progress="true" aria-live="polite"></div></form></div>`)

	// .wp-filter toolbar
	b.WriteString(`<div class="wp-filter"><div class="filter-items">`)
	gridCls, listCls := "", ""
	if mode == "grid" {
		gridCls = "current"
	} else {
		listCls = "current"
	}
	fmt.Fprintf(&b, `<div class="view-switch"><a href="%s?mode=list" class="%s" aria-label="List view">%s</a><a href="%s?mode=grid" class="%s" aria-label="Grid view">%s</a></div>`,
		html.EscapeString(base), listCls, wpMenuSVG("list"), html.EscapeString(base), gridCls, wpMenuSVG("grid"))

	fmt.Fprintf(&b, `<form method="get" action="%s" class="filter-items"><input type="hidden" name="mode" value="%s">`, html.EscapeString(base), mode)
	b.WriteString(`<label for="attachment-filter" class="screen-reader-text">Filter by type</label><select id="attachment-filter" name="mime"><option value="">All media items</option>`)
	for _, mf := range [][2]string{{"image", "Images"}, {"audio", "Audio"}, {"video", "Video"}, {"document", "Documents"}} {
		sel := ""
		if q.MIMEFilter == mf[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, mf[0], sel, mf[1])
	}
	b.WriteString(`</select><label for="media-attachment-date-filters" class="screen-reader-text">Filter by date</label><select id="media-attachment-date-filters" name="month"><option value="">All dates</option>`)
	for _, m := range res.AvailableMonths {
		sel := ""
		if q.Month == m {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(m), sel, html.EscapeString(m))
	}
	b.WriteString(`</select><button type="submit" class="button">Filter</button></form>`)
	if mode == "grid" {
		fmt.Fprintf(&b, `<a class="button" href="%s?mode=list">Bulk select</a>`, html.EscapeString(base))
	}
	b.WriteString(`</div>`)
	fmt.Fprintf(&b, `<form method="get" action="%s" class="search-form"><input type="hidden" name="mode" value="%s"><label for="media-search-input">Search media</label> <input type="search" id="media-search-input" name="q" value="%s"></form>`,
		html.EscapeString(base), mode, html.EscapeString(q.Search))
	b.WriteString(`</div>`)

	if mode == "grid" {
		b.WriteString(`<div class="attachments-wrapper"><ul class="attachments">`)
		for _, m := range res.Items {
			selCls := "attachment"
			if selected != nil && selected.ID == m.ID {
				selCls += " selected"
			}
			href := fmt.Sprintf("%s?mode=grid&item=%s", base, url.QueryEscape(m.ID))
			fmt.Fprintf(&b, `<li class="%s"><a class="attachment-preview" href="%s">`, selCls, html.EscapeString(href))
			if strings.HasPrefix(m.MIMEType, "image/") {
				src := m.URL
				if m.ThumbURL != "" {
					src = m.ThumbURL
				}
				fmt.Fprintf(&b, `<img src="%s" alt="%s">`, html.EscapeString(src), html.EscapeString(m.AltText))
			} else {
				fmt.Fprintf(&b, `<span>%s</span>`, wpMenuSVG("media"))
			}
			title := m.Title
			if title == "" {
				title = m.Filename
			}
			fmt.Fprintf(&b, `</a><div class="filename">%s</div></li>`, html.EscapeString(title))
		}
		b.WriteString(`</ul></div>`)
		if len(res.Items) == 0 {
			b.WriteString(`<p>No media items found.</p>`)
		}
	} else {
		fmt.Fprintf(&b, `<form id="rg-media-bulk-form" method="post" action="%s/bulk-delete"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><input type="hidden" name="force" value="true">`,
			html.EscapeString(base), html.EscapeString(csrfToken))
		b.WriteString(`<div class="tablenav top"><div class="actions bulkactions"><select name="action"><option value="delete">Delete permanently</option></select><button type="submit" class="button action">Apply</button></div></div>`)
		b.WriteString(`<table class="wp-list-table widefat fixed striped media"><thead><tr><td class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-media-check" aria-label="Select all"></td><th scope="col" class="column-primary">File</th><th scope="col">Author</th><th scope="col">MIME</th><th scope="col">Date</th></tr></thead><tbody>`)
		if len(res.Items) == 0 {
			b.WriteString(`<tr><td colspan="5">No media files found.</td></tr>`)
		}
		for _, m := range res.Items {
			href := fmt.Sprintf("%s?mode=list&item=%s", base, url.QueryEscape(m.ID))
			fmt.Fprintf(&b, `<tr><th scope="row" class="check-column"><input type="checkbox" class="rg-media-check" name="ids" value="%s"></th><td class="column-primary"><strong><a class="row-title" href="%s">%s</a></strong><div class="row-actions"><span class="edit"><a href="%s">Edit</a> | </span><span class="view"><a href="%s" target="_blank" rel="noopener">View</a></span></div></td><td>%s</td><td><code>%s</code></td><td>%s</td></tr>`,
				html.EscapeString(m.ID), html.EscapeString(href), html.EscapeString(m.Filename), html.EscapeString(href), html.EscapeString(m.URL), html.EscapeString(m.UploadedBy), html.EscapeString(m.MIMEType), html.EscapeString(m.CreatedAt.Format("2006/01/02")))
		}
		b.WriteString(`</tbody></table></form>`)
	}

	// Attachment Details Split Modal (<dialog class="rg-media-modal">)
	if selected != nil {
		b.WriteString(`<dialog id="rg-attachment-modal" class="rg-media-modal" aria-label="Attachment details" closedby="any" data-rg-auto-open="true">`)
		b.WriteString(`<div class="media-modal-frame"><div class="media-frame-title"><h1>Attachment details</h1>`)
		fmt.Fprintf(&b, `<a class="media-modal-close" href="%s?mode=%s" aria-label="Close dialog">&times;</a></div>`, html.EscapeString(base), mode)
		b.WriteString(`<div class="attachment-media-view"><div class="thumbnail">`)
		if strings.HasPrefix(selected.MIMEType, "image/") {
			fmt.Fprintf(&b, `<img src="%s" alt="%s">`, html.EscapeString(selected.URL), html.EscapeString(selected.AltText))
		} else {
			fmt.Fprintf(&b, `<p><code>%s</code></p>`, html.EscapeString(selected.Filename))
		}
		b.WriteString(`</div><div class="attachment-info"><div class="details">`)
		fmt.Fprintf(&b, `<div><strong>Uploaded on:</strong> %s</div><div><strong>Uploaded by:</strong> %s</div><div><strong>File name:</strong> %s</div><div><strong>File type:</strong> %s</div><div><strong>File size:</strong> %d bytes</div>`,
			html.EscapeString(selected.CreatedAt.Format("January 2, 2006")), html.EscapeString(selected.UploadedBy), html.EscapeString(selected.Filename), html.EscapeString(selected.MIMEType), selected.SizeBytes)
		if selected.Width > 0 && selected.Height > 0 {
			fmt.Fprintf(&b, `<div><strong>Dimensions:</strong> %d by %d pixels</div>`, selected.Width, selected.Height)
		}
		b.WriteString(`</div>`)

		fmt.Fprintf(&b, `<form method="post" action="%s/%s/edit"><input type="hidden" name="_csrf" value="%s">`,
			html.EscapeString(base), url.PathEscape(selected.ID), html.EscapeString(csrfToken))
		titleVal := selected.Title
		if titleVal == "" {
			titleVal = selected.Filename
		}
		fmt.Fprintf(&b, `<div class="setting"><label for="att-alt">Alternative Text</label><textarea id="att-alt" name="alt_text" rows="2">%s</textarea></div>`, html.EscapeString(selected.AltText))
		fmt.Fprintf(&b, `<div class="setting"><label for="att-title">Title</label><input id="att-title" type="text" name="title" value="%s"></div>`, html.EscapeString(titleVal))
		fmt.Fprintf(&b, `<div class="setting"><label for="att-cap">Caption</label><textarea id="att-cap" name="caption" rows="2">%s</textarea></div>`, html.EscapeString(selected.Caption))
		fmt.Fprintf(&b, `<div class="setting"><label for="att-desc">Description</label><textarea id="att-desc" name="description" rows="2">%s</textarea></div>`, html.EscapeString(selected.Description))
		fmt.Fprintf(&b, `<div class="setting"><label for="rg-media-url">File URL:</label><div><input id="rg-media-url" type="text" readonly value="%s"><p><button type="button" class="button button-small" data-rg-copy-target="rg-media-url">Copy URL to clipboard</button> <button type="submit" class="button button-small button-primary">Save</button></p></div></div></form>`,
			html.EscapeString(selected.URL))

		b.WriteString(`<div class="actions">`)
		fmt.Fprintf(&b, `<a href="%s" target="_blank" rel="noopener">View media file</a>`, html.EscapeString(selected.URL))
		if len(selectedRefs) > 0 {
			fmt.Fprintf(&b, ` | Used in %d item(s)`, len(selectedRefs))
		}
		if canDelete {
			fmt.Fprintf(&b, ` | <form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><input type="hidden" name="force" value="true"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete %s permanently?">Delete permanently</button></form>`,
				html.EscapeString(base), url.PathEscape(selected.ID), html.EscapeString(csrfToken), html.EscapeString(selected.Filename))
		}
		b.WriteString(`</div></div></div></div></dialog>`)
	}
	return b.String()
}

func renderCommentsV5Body(prefix string, res CommentListResult, q CommentQuery, editComment *Comment, csrfToken string) string {
	base := prefix + "/comments"
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Comments</h1><hr class="wp-header-end">`)

	if editComment != nil {
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Edit Comment"))
		b.WriteString(`<div class="inside">`)
		fmt.Fprintf(&b, `<form method="post" action="%s/%s/edit"><input type="hidden" name="_csrf" value="%s">`,
			html.EscapeString(base), url.PathEscape(editComment.ID), html.EscapeString(csrfToken))
		b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="ec-name">Name</label></th><td><input id="ec-name" class="regular-text" type="text" name="author_name" value="%s" required></td></tr>`, html.EscapeString(editComment.AuthorName))
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="ec-email">Email</label></th><td><input id="ec-email" class="regular-text" type="email" name="author_email" value="%s"></td></tr>`, html.EscapeString(editComment.AuthorEmail))
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="ec-url">URL</label></th><td><input id="ec-url" class="regular-text" type="url" name="author_url" value="%s"></td></tr>`, html.EscapeString(editComment.AuthorURL))
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="ec-body">Comment</label></th><td><textarea id="ec-body" name="body" rows="4" required>%s</textarea></td></tr>`, html.EscapeString(editComment.Body))
		b.WriteString(`<tr><th scope="row"><label for="ec-st">Status</label></th><td><select id="ec-st" name="status">`)
		for _, st := range []string{"approved", "pending", "spam", "trash"} {
			sel := ""
			if editComment.Status == st {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, st, sel, st)
		}
		fmt.Fprintf(&b, `</select></td></tr></tbody></table><p class="submit"><button type="submit" class="button button-primary">Update Comment</button> <a class="button" href="%s">Cancel</a></p></form></div></div>`, html.EscapeString(base))
	}

	b.WriteString(`<ul class="subsubsub">`)
	tabs := []struct {
		Key   string
		Label string
		Count int
	}{
		{"", "All", res.Counts.All},
		{"pending", "Pending", res.Counts.Pending},
		{"approved", "Approved", res.Counts.Approved},
		{"spam", "Spam", res.Counts.Spam},
		{"trash", "Trash", res.Counts.Trash},
	}
	for idx, tb := range tabs {
		if idx > 0 {
			b.WriteString(` | </li>`)
		}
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

	fmt.Fprintf(&b, `<form method="get" action="%s"><p class="search-box"><label class="screen-reader-text" for="comment-search-input">Search Comments:</label><input type="search" id="comment-search-input" name="q" value="%s"><button type="submit" class="button">Search Comments</button></p></form>`,
		html.EscapeString(base), html.EscapeString(q.Search))

	b.WriteString(`<div class="tablenav top"><div class="tablenav-left">`)
	fmt.Fprintf(&b, `<form id="rg-cmt-bulk-form" method="post" action="%s/bulk" class="actions bulkactions"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true">`,
		html.EscapeString(base), html.EscapeString(csrfToken))
	b.WriteString(`<select name="action"><option value="">Bulk actions</option><option value="approved">Approve</option><option value="pending">Unapprove</option><option value="spam">Mark as spam</option><option value="trash">Move to Trash</option><option value="delete">Delete permanently</option></select><button type="submit" class="button action">Apply</button></form>`)
	emptyCnt := 0
	if q.Status == "spam" {
		emptyCnt = res.Counts.Spam
	} else if q.Status == "trash" {
		emptyCnt = res.Counts.Trash
	}
	if (q.Status == "spam" || q.Status == "trash") && emptyCnt > 0 {
		fmt.Fprintf(&b, `<form method="post" action="%s/empty" class="actions"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="bucket" value="%s"><button type="submit" class="button action">Empty %s</button></form>`,
			html.EscapeString(base), html.EscapeString(csrfToken), html.EscapeString(q.Status), html.EscapeString(q.Status))
	}
	b.WriteString(`</div>`)
	renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
		return fmt.Sprintf("%s?status=%s&page=%d", base, url.QueryEscape(q.Status), pg)
	})
	b.WriteString(`</div>`)

	b.WriteString(`<table class="wp-list-table widefat fixed striped comments"><thead><tr>`)
	b.WriteString(`<td class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-cmt-check" aria-label="Select all"></td>`)
	b.WriteString(`<th scope="col" class="manage-column column-author">Author</th><th scope="col" class="manage-column column-comment column-primary">Comment</th><th scope="col" class="manage-column column-response">In response to</th><th scope="col" class="manage-column column-date">Submitted on</th>`)
	b.WriteString(`</tr></thead><tbody id="the-comment-list">`)
	if len(res.Items) == 0 {
		b.WriteString(`<tr><td colspan="5">No comments found.</td></tr>`)
	}
	for _, c := range res.Items {
		trCls := ""
		if c.Status == "pending" {
			trCls = ` class="unapproved"`
		}
		replyID := "reply-" + c.ID
		fmt.Fprintf(&b, `<tr%s>`, trCls)
		fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-cmt-check" form="rg-cmt-bulk-form" name="ids" value="%s"></th>`, html.EscapeString(c.ID))
		fmt.Fprintf(&b, `<td class="author column-author" data-colname="Author"><strong>%s</strong><br><a href="mailto:%s">%s</a></td>`,
			html.EscapeString(c.AuthorName), html.EscapeString(c.AuthorEmail), html.EscapeString(c.AuthorEmail))
		fmt.Fprintf(&b, `<td class="comment column-comment has-row-actions column-primary"><p>%s</p><div class="row-actions">`, html.EscapeString(c.Body))
		if c.Status != "approved" {
			fmt.Fprintf(&b, `<form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="approved"><button type="submit" class="button-link">Approve</button></form> | `,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
		} else {
			fmt.Fprintf(&b, `<form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="pending"><button type="submit" class="button-link">Unapprove</button></form> | `,
				html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
		}
		fmt.Fprintf(&b, `<button type="button" class="button-link" data-rg-quick-edit-toggle="%s" aria-expanded="false">Reply</button> | `, html.EscapeString(replyID))
		fmt.Fprintf(&b, `<a href="%s?edit=%s">Edit</a> | `, html.EscapeString(base), url.QueryEscape(c.ID))
		fmt.Fprintf(&b, `<span class="spam"><form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="spam"><button type="submit" class="button-link">Spam</button></form></span> | `,
			html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
		fmt.Fprintf(&b, `<span class="trash"><form method="post" action="%s/%s/moderate" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="action" value="trash"><button type="submit" class="button-link">Trash</button></form></span>`,
			html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken))
		b.WriteString(`</div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`)

		fmt.Fprintf(&b, `<td class="response column-response" data-colname="In response to"><a href="%s/cms/%s/%s"><strong>%s</strong></a><br><a href="%s/preview?type=%s&amp;id=%s">View Post</a></td>`,
			html.EscapeString(prefix), url.PathEscape(c.ContentType), url.PathEscape(c.ContentID), html.EscapeString(c.ContentTitle),
			html.EscapeString(prefix), url.QueryEscape(c.ContentType), url.QueryEscape(c.ContentID))
		fmt.Fprintf(&b, `<td class="date column-date" data-colname="Submitted on">%s</td></tr>`, html.EscapeString(c.CreatedAt.Format("2006/01/02 at 3:04 pm")))

		fmt.Fprintf(&b, `<tr id="%s" class="inline-edit-row" hidden><td colspan="5"><form method="post" action="%s/%s/reply"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="content_id" value="%s"><p><strong>Reply to Comment</strong></p><textarea name="body" rows="3" required></textarea><p class="submit"><button type="submit" class="button button-primary">Approve and Reply</button> <button type="button" class="button" data-rg-quick-edit-cancel="%s">Cancel</button></p></form></td></tr>`,
			html.EscapeString(replyID), html.EscapeString(base), url.PathEscape(c.ID), html.EscapeString(csrfToken), html.EscapeString(c.ContentID), html.EscapeString(replyID))
	}
	b.WriteString(`</tbody><tfoot><tr><td class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-cmt-check"></td><th scope="col">Author</th><th scope="col" class="column-primary">Comment</th><th scope="col">In response to</th><th scope="col">Submitted on</th></tr></tfoot></table>`)
	return b.String()
}

func renderUsersListV5Body(prefix string, users []UserAccount, roleCounts map[string]int, roles []RoleSpec, postCounts map[string]int, roleFilter, search string, currentUserID string, canCreate, canDelete bool, csrfToken string) string {
	base := prefix + "/users"
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Users</h1>`)
	if canCreate {
		fmt.Fprintf(&b, `<a class="page-title-action" href="%s/new">Add New User</a>`, html.EscapeString(base))
	}
	b.WriteString(`<hr class="wp-header-end">`)

	b.WriteString(`<ul class="subsubsub">`)
	allCls := ""
	if roleFilter == "" {
		allCls = ` class="current" aria-current="page"`
	}
	fmt.Fprintf(&b, `<li><a href="%s"%s>All <span class="count">(%d)</span></a>`, html.EscapeString(base), allCls, roleCounts["all"])
	for _, r := range roles {
		cnt := roleCounts[r.Slug]
		if cnt == 0 && roleFilter != r.Slug {
			continue
		}
		b.WriteString(` | </li><li>`)
		cls := ""
		if roleFilter == r.Slug {
			cls = ` class="current" aria-current="page"`
		}
		fmt.Fprintf(&b, `<a href="%s?role=%s"%s>%s <span class="count">(%d)</span></a>`, html.EscapeString(base), url.QueryEscape(r.Slug), cls, html.EscapeString(r.Title), cnt)
	}
	b.WriteString(`</li></ul>`)

	fmt.Fprintf(&b, `<form method="get" action="%s"><p class="search-box"><label class="screen-reader-text" for="user-search-input">Search Users:</label><input type="search" id="user-search-input" name="q" value="%s"><button type="submit" class="button">Search Users</button></p></form>`,
		html.EscapeString(base), html.EscapeString(search))

	fmt.Fprintf(&b, `<div class="tablenav top"><div class="tablenav-left"><div class="actions"><select aria-label="Bulk actions"><option>Bulk actions</option></select><button type="button" class="button">Apply</button></div></div><div class="tablenav-pages"><span class="displaying-num">%d items</span></div></div>`,
		len(users))

	b.WriteString(`<table class="wp-list-table widefat fixed striped users"><thead><tr><td class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-user-check" aria-label="Select all"></td><th scope="col" class="column-username column-primary">Username</th><th scope="col">Name</th><th scope="col">Email</th><th scope="col">Role</th><th scope="col" class="num">Posts</th></tr></thead><tbody>`)
	if len(users) == 0 {
		b.WriteString(`<tr><td colspan="6">No users found.</td></tr>`)
	}
	for _, u := range users {
		editHref := base + "/" + url.PathEscape(u.ID)
		disp := u.DisplayName
		if disp == "" {
			disp = "&mdash;"
		} else {
			disp = html.EscapeString(disp)
		}
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-user-check" value="%s"></th>`, html.EscapeString(u.ID))
		fmt.Fprintf(&b, `<td class="username column-username has-row-actions column-primary">%s <strong><a class="row-title" href="%s">%s</a></strong>`,
			wpMenuSVG("avatar"), html.EscapeString(editHref), html.EscapeString(u.Username))
		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span class="edit"><a href="%s">Edit</a></span>`, html.EscapeString(editHref))
		if canDelete && u.ID != currentUserID {
			fmt.Fprintf(&b, ` | <span class="delete"><a class="button-link-delete" href="%s/%s/delete">Delete</a></span>`, html.EscapeString(base), url.PathEscape(u.ID))
		}
		b.WriteString(`</div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`)
		fmt.Fprintf(&b, `<td data-colname="Name">%s</td>`, disp)
		fmt.Fprintf(&b, `<td data-colname="Email"><a href="mailto:%s">%s</a></td>`, html.EscapeString(u.Email), html.EscapeString(u.Email))
		fmt.Fprintf(&b, `<td data-colname="Role">%s</td>`, html.EscapeString(strings.Join(u.Roles, ", ")))
		fmt.Fprintf(&b, `<td data-colname="Posts" class="num"><a href="%s/cms/post?author=%s">%d</a></td></tr>`,
			html.EscapeString(prefix), url.QueryEscape(u.ID), postCounts[u.ID])
	}
	b.WriteString(`</tbody><tfoot><tr><td class="manage-column column-cb check-column"><input type="checkbox" data-rg-select-all=".rg-user-check"></td><th scope="col" class="column-primary">Username</th><th scope="col">Name</th><th scope="col">Email</th><th scope="col">Role</th><th scope="col" class="num">Posts</th></tr></tfoot></table>`)
	return b.String()
}

func renderUserFormV5Body(prefix string, user UserAccount, isCreate bool, roles []RoleSpec, locales []LocaleSpec, verr *ValidationError, csrfToken string) string {
	base := prefix + "/users"
	actionURL := base
	heading := "Add New User"
	if !isCreate {
		actionURL = base + "/" + url.PathEscape(user.ID)
		heading = "Edit User " + user.Username
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1><hr class="wp-header-end">`, html.EscapeString(heading))
	fmt.Fprintf(&b, `<form method="post" action="%s" novalidate><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(actionURL), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
	if isCreate {
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="u-username">Username <span class="description">(required)</span></label></th><td><input id="u-username" class="regular-text" type="text" name="username" value="%s" required></td></tr>`, html.EscapeString(user.Username))
	} else {
		fmt.Fprintf(&b, `<tr><th scope="row"><label for="u-username">Username</label></th><td><input id="u-username" class="regular-text" type="text" value="%s" disabled> <span class="description">Usernames cannot be changed.</span></td></tr>`, html.EscapeString(user.Username))
	}
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="u-email">Email <span class="description">(required)</span></label></th><td><input id="u-email" class="regular-text" type="email" name="email" value="%s" required></td></tr>`, html.EscapeString(user.Email))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="u-disp">Display Name</label></th><td><input id="u-disp" class="regular-text" type="text" name="display_name" value="%s"></td></tr>`, html.EscapeString(user.DisplayName))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="u-web">Website</label></th><td><input id="u-web" class="regular-text" type="url" name="website" value="%s"></td></tr>`, html.EscapeString(user.Website))
	b.WriteString(`<tr><th scope="row"><label for="u-role">Role</label></th><td><select id="u-role" name="role">`)
	curRole := "author"
	if len(user.Roles) > 0 {
		curRole = user.Roles[0]
	}
	for _, r := range roles {
		sel := ""
		if r.Slug == curRole {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(r.Slug), sel, html.EscapeString(r.Title))
	}
	b.WriteString(`</select></td></tr>`)
	if !isCreate {
		b.WriteString(`<tr><th scope="row"><label for="u-status">Account Status</label></th><td><select id="u-status" name="status">`)
		for _, st := range []string{"active", "disabled"} {
			sel := ""
			if user.Status == st || (user.Status == "" && st == "active") {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, st, sel, st)
		}
		b.WriteString(`</select></td></tr>`)
	}
	pwReq := ""
	if isCreate {
		pwReq = " required"
	}
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="u-pass">Password</label></th><td><input id="u-pass" class="regular-text" type="password" name="password" minlength="10" autocomplete="new-password"%s><p class="description">Minimum 10 characters.</p></td></tr>`, pwReq)
	b.WriteString(`</tbody></table>`)
	if verr != nil && len(verr.Errors) > 0 {
		for k, errs := range verr.Errors {
			fmt.Fprintf(&b, `<p class="rg-field-error">%s: %s</p>`, html.EscapeString(k), html.EscapeString(strings.Join(errs, "; ")))
		}
	}
	btnLbl := "Add New User"
	if !isCreate {
		btnLbl = "Update User"
	}
	fmt.Fprintf(&b, `<p class="submit"><button type="submit" class="button button-primary">%s</button></p></form>`, btnLbl)
	if !isCreate {
		fmt.Fprintf(&b, `<div class="postbox"><div class="postbox-header"><h2 class="hndle">Sessions</h2></div><div class="inside"><form method="post" action="%s/%s/revoke-sessions"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button">Log Out Everywhere Else</button> <span class="description">Session epoch: %d</span></form></div></div>`,
			html.EscapeString(base), url.PathEscape(user.ID), html.EscapeString(csrfToken), user.SessionEpoch)
	}
	return b.String()
}

func renderUserDeleteConfirmV5Body(prefix string, victim UserAccount, otherUsers []UserAccount, postCount int, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Delete Users</h1><hr class="wp-header-end">`)
	fmt.Fprintf(&b, `<p>You have specified this user for deletion: <strong>%s</strong> (%s, %d content item(s)).</p>`,
		html.EscapeString(victim.Username), html.EscapeString(victim.Email), postCount)
	fmt.Fprintf(&b, `<form method="post" action="%s/users/%s/delete"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true">`,
		html.EscapeString(prefix), url.PathEscape(victim.ID), html.EscapeString(csrfToken))
	if postCount > 0 {
		b.WriteString(`<p><label for="reassign-sel">Attribute all content to:</label> <select id="reassign-sel" name="reassign_to">`)
		for _, u := range otherUsers {
			if u.ID == victim.ID {
				continue
			}
			fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`, html.EscapeString(u.ID), html.EscapeString(u.Username), html.EscapeString(u.Email))
		}
		b.WriteString(`</select></p>`)
	}
	fmt.Fprintf(&b, `<p class="submit"><button type="submit" class="button button-primary">Confirm Deletion</button> <a class="button" href="%s/users">Cancel</a></p></form>`, html.EscapeString(prefix))
	return b.String()
}

func renderProfileV5Body(prefix string, acct UserAccount, locales []LocaleSpec, verr *ValidationError, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Profile</h1><hr class="wp-header-end">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/profile" novalidate><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(prefix), html.EscapeString(csrfToken))
	b.WriteString(`<h2>Name</h2><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="pf-user">Username</label></th><td><input id="pf-user" class="regular-text" type="text" value="%s" disabled> <span class="description">Usernames cannot be changed.</span></td></tr>`, html.EscapeString(acct.Username))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="pf-disp">Display name publicly as</label></th><td><input id="pf-disp" class="regular-text" type="text" name="display_name" value="%s"></td></tr>`, html.EscapeString(acct.DisplayName))
	b.WriteString(`<tr><th scope="row"><label for="pf-loc">Language</label></th><td><select id="pf-loc" name="locale">`)
	for _, loc := range locales {
		sel := ""
		if acct.Locale == loc.Code {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(loc.Code), sel, html.EscapeString(loc.Label), html.EscapeString(loc.Code))
	}
	b.WriteString(`</select></td></tr></tbody></table>`)

	b.WriteString(`<h2>Contact Info</h2><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="pf-email">Email <span class="description">(required)</span></label></th><td><input id="pf-email" class="regular-text" type="email" name="email" value="%s" required></td></tr>`, html.EscapeString(acct.Email))
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="pf-web">Website</label></th><td><input id="pf-web" class="regular-text" type="url" name="website" value="%s"></td></tr>`, html.EscapeString(acct.Website))
	b.WriteString(`</tbody></table>`)

	b.WriteString(`<h2>About Yourself</h2><table class="form-table" role="presentation"><tbody>`)
	fmt.Fprintf(&b, `<tr><th scope="row"><label for="pf-bio">Biographical Info</label></th><td><textarea id="pf-bio" name="bio" rows="4">%s</textarea></td></tr>`, html.EscapeString(acct.Bio))
	b.WriteString(`<tr><th scope="row"><label for="pf-curpw">Current Password</label></th><td><input id="pf-curpw" class="regular-text" type="password" name="current_password" autocomplete="current-password"></td></tr>`)
	b.WriteString(`<tr><th scope="row"><label for="pf-newpw">New Password</label></th><td><input id="pf-newpw" class="regular-text" type="password" name="new_password" autocomplete="new-password"></td></tr>`)
	b.WriteString(`</tbody></table>`)
	if verr != nil && len(verr.Errors) > 0 {
		for k, errs := range verr.Errors {
			fmt.Fprintf(&b, `<p class="rg-field-error">%s: %s</p>`, html.EscapeString(k), html.EscapeString(strings.Join(errs, "; ")))
		}
	}
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Update Profile</button></p></form>`)
	return b.String()
}

func renderRolesV5Body(prefix string, roles []RoleSpec, canPromote bool, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Roles &amp; Capabilities</h1><hr class="wp-header-end">`)
	b.WriteString(`<div id="col-container"><div id="col-left"><div class="col-wrap">`)
	if canPromote {
		b.WriteString(`<div class="form-wrap"><h2>Add or Update Role</h2>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/roles"><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(prefix), html.EscapeString(csrfToken))
		b.WriteString(`<div class="form-field"><label for="rl-slug">Role Slug</label><input id="rl-slug" type="text" name="slug" placeholder="managing-editor" required></div>`)
		b.WriteString(`<div class="form-field"><label for="rl-title">Title</label><input id="rl-title" type="text" name="title" placeholder="Managing Editor" required></div>`)
		b.WriteString(`<div class="form-field"><label for="rl-desc">Description</label><input id="rl-desc" type="text" name="description"></div>`)
		b.WriteString(`<div class="form-field"><label>Capabilities</label><ul class="cat-checklist">`)
		for _, capOpt := range AllKnownCapabilities() {
			fmt.Fprintf(&b, `<li><label><input type="checkbox" name="capabilities" value="%s"> <code>%s</code> &mdash; %s</label></li>`, html.EscapeString(capOpt.Value), html.EscapeString(capOpt.Value), html.EscapeString(capOpt.Label))
		}
		b.WriteString(`</ul></div><p class="submit"><button type="submit" class="button button-primary">Save Role</button></p></form></div>`)
	}
	b.WriteString(`</div></div><div id="col-right"><div class="col-wrap">`)
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col">Role</th><th scope="col">Slug</th><th scope="col">Capabilities</th><th scope="col">Actions</th></tr></thead><tbody>`)
	for _, r := range roles {
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td><strong>%s</strong><br><span class="description">%s</span></td><td><code>%s</code></td><td>%d capabilities</td><td>`,
			html.EscapeString(r.Title), html.EscapeString(r.Description), html.EscapeString(r.Slug), len(r.Capabilities))
		if !r.IsBuiltIn && canPromote {
			fmt.Fprintf(&b, `<form method="post" action="%s/roles/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form>`,
				html.EscapeString(prefix), url.PathEscape(r.Slug), html.EscapeString(csrfToken))
		} else {
			b.WriteString(`Built-in`)
		}
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table></div></div></div>`)
	return b.String()
}

func renderSettingsTabbedV5Body(prefix string, groups []SettingsGroup, activeSlug string, values map[string]Record, verr *ValidationError, csrfToken string) string {
	var active SettingsGroup
	for _, g := range groups {
		if g.Slug == activeSlug {
			active = g
			break
		}
	}
	if active.Slug == "" && len(groups) > 0 {
		active = groups[0]
		activeSlug = active.Slug
	}
	heading := active.Title
	if !strings.HasSuffix(strings.ToLower(heading), "settings") {
		heading += " Settings"
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1><hr class="wp-header-end">`, html.EscapeString(heading))
	if len(groups) > 1 {
		b.WriteString(`<nav class="nav-tab-wrapper" aria-label="Settings sections">`)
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
		b.WriteString(`</nav>`)
	}

	if active.Slug != "" {
		if active.Description != "" {
			fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(active.Description))
		}
		fmt.Fprintf(&b, `<form method="post" action="%s/settings/%s" novalidate><input type="hidden" name="_csrf" value="%s">`,
			html.EscapeString(prefix), url.PathEscape(active.Slug), html.EscapeString(csrfToken))
		b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
		grpVals := values[active.Slug]
		for _, f := range active.Fields {
			var v any
			if grpVals != nil {
				v = grpVals[f.Name]
			}
			if v == nil {
				v = f.Default
			}
			var errs []string
			if verr != nil {
				errs = verr.Errors[f.Name]
			}
			renderFormTableRowHTML(&b, f, v, errs)
		}
		b.WriteString(`</tbody></table><p class="submit"><button type="submit" id="submit" class="button button-primary">Save Changes</button></p></form>`)
	}
	return b.String()
}

func renderToolsV5Body(prefix, activeTool string, contentTypes []ContentTypeSpec, authors []UserAccount, importRep *ImportReport, healthRep *SiteHealthReport, csrfToken string) string {
	var b strings.Builder
	pageTitle := "Tools"
	switch activeTool {
	case "import":
		pageTitle = "Import"
	case "export":
		pageTitle = "Export"
	case "site-health":
		pageTitle = "Site Health"
	}
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1><hr class="wp-header-end">`, html.EscapeString(pageTitle))

	b.WriteString(`<nav class="nav-tab-wrapper" aria-label="Tools">`)
	for _, pair := range [][3]string{
		{"overview", "Available Tools", prefix + "/tools"},
		{"import", "Import", prefix + "/tools/import"},
		{"export", "Export", prefix + "/tools/export"},
		{"site-health", "Site Health", prefix + "/tools/site-health"},
	} {
		cls := "nav-tab"
		if activeTool == pair[0] {
			cls += " nav-tab-active"
		}
		fmt.Fprintf(&b, `<a class="%s" href="%s">%s</a>`, cls, html.EscapeString(pair[2]), pair[1])
	}
	b.WriteString(`</nav>`)

	switch activeTool {
	case "export":
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Choose what to export"))
		b.WriteString(`<div class="inside"><p>When you click the button below, RawGo will create a portable JSON or WordPress WXR 1.2 XML file for you to save to your computer.</p>`)
		fmt.Fprintf(&b, `<form method="get" action="%s/api/tools/export"><table class="form-table" role="presentation"><tbody>`, html.EscapeString(prefix))
		b.WriteString(`<tr><th scope="row"><label for="exp-fmt">Format</label></th><td><select id="exp-fmt" name="format"><option value="json">RawGo Portable JSON</option><option value="wxr">WordPress WXR 1.2 XML</option></select></td></tr>`)
		b.WriteString(`<tr><th scope="row"><label for="exp-type">Content</label></th><td><select id="exp-type" name="content_type"><option value="">All content</option>`)
		for _, ct := range contentTypes {
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(ct.Slug), html.EscapeString(ct.Title))
		}
		b.WriteString(`</select></td></tr>`)
		b.WriteString(`<tr><th scope="row"><label for="exp-st">Status</label></th><td><select id="exp-st" name="status"><option value="">All statuses</option><option value="published">Published</option><option value="draft">Draft</option></select></td></tr>`)
		b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Download Export File</button></p></form></div></div>`)

	case "import":
		if importRep != nil {
			b.WriteString(`<div class="notice notice-success"><p>`)
			fmt.Fprintf(&b, `<strong>Import Complete (%s, dry_run=%v):</strong> +%d content imported, %d skipped (%d terms, %d comments, %d menus).`,
				html.EscapeString(importRep.Format), importRep.DryRun, importRep.ContentImported, importRep.ContentSkipped, importRep.TermsImported, importRep.CommentsImported, importRep.MenusImported)
			b.WriteString(`</p></div>`)
		}
		b.WriteString(`<div class="postbox">`)
		b.WriteString(renderPostboxHeader("Import WordPress WXR 1.2 or Portable JSON"))
		b.WriteString(`<div class="inside">`)
		fmt.Fprintf(&b, `<form method="post" action="%s/tools/import" enctype="multipart/form-data"><input type="hidden" name="_csrf" value="%s">`,
			html.EscapeString(prefix), html.EscapeString(csrfToken))
		b.WriteString(`<table class="form-table" role="presentation"><tbody>`)
		b.WriteString(`<tr><th scope="row"><label for="imp-file">Choose a file from your computer</label></th><td><input id="imp-file" type="file" name="file" accept=".json,.xml" required></td></tr>`)
		b.WriteString(`<tr><th scope="row"><label for="imp-fmt">Format</label></th><td><select id="imp-fmt" name="format"><option value="auto">Auto-detect</option><option value="json">RawGo Portable JSON</option><option value="wxr">WordPress WXR 1.2 XML</option></select></td></tr>`)
		b.WriteString(`<tr><th scope="row">Options</th><td><label><input type="checkbox" name="dry_run" value="true"> Dry-run preview</label><br><label><input type="checkbox" name="overwrite" value="true"> Overwrite matching slugs</label></td></tr>`)
		b.WriteString(`</tbody></table><p class="submit"><button type="submit" class="button button-primary">Upload file and import</button></p></form></div></div>`)

	case "site-health":
		if healthRep != nil {
			b.WriteString(`<div class="postbox">`)
			b.WriteString(renderPostboxHeader(fmt.Sprintf("Site Health Status (%s — %d passed, %d recommended, %d critical)", healthRep.OverallStatus, healthRep.PassedCount, healthRep.RecommendedCount, healthRep.CriticalCount)))
			b.WriteString(`<div class="inside"><table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col">Check</th><th scope="col">Category</th><th scope="col">Status</th><th scope="col">Details</th></tr></thead><tbody>`)
			for _, c := range healthRep.Checks {
				fmt.Fprintf(&b, `<tr><td><strong>%s</strong></td><td>%s</td><td>%s</td><td>%s</td></tr>`,
					html.EscapeString(c.Label), html.EscapeString(c.Category), html.EscapeString(c.Status), html.EscapeString(c.Detail))
			}
			b.WriteString(`</tbody></table></div></div>`)
			if healthRep.InfoText != "" {
				b.WriteString(`<div class="postbox">`)
				b.WriteString(renderPostboxHeader("System Info"))
				fmt.Fprintf(&b, `<div class="inside"><pre>%s</pre></div></div>`, html.EscapeString(healthRep.InfoText))
			}
		}

	default:
		b.WriteString(`<div class="rg-grid-2">`)
		fmt.Fprintf(&b, `<div class="postbox">%s<div class="inside"><p>Import posts, pages, comments, and categories from a WordPress WXR 1.2 XML or RawGo Portable JSON export.</p><p><a class="button" href="%s/tools/import">Run Importer</a></p></div></div>`,
			renderPostboxHeader("Import"), html.EscapeString(prefix))
		fmt.Fprintf(&b, `<div class="postbox">%s<div class="inside"><p>Export structured content, revisions, taxonomies, menus, and comments to portable JSON or WordPress WXR 1.2 XML.</p><p><a class="button" href="%s/tools/export">Open Export</a></p></div></div>`,
			renderPostboxHeader("Export"), html.EscapeString(prefix))
		fmt.Fprintf(&b, `<div class="postbox">%s<div class="inside"><p>Inspect security headers, CSRF, mandatory audit status, storage durability, and runtime health.</p><p><a class="button" href="%s/tools/site-health">Open Site Health</a></p></div></div>`,
			renderPostboxHeader("Site Health"), html.EscapeString(prefix))
		fmt.Fprintf(&b, `<div class="postbox">%s<div class="inside"><p>Inspect immutable mandatory audit records and export CSV compliance logs.</p><p><a class="button" href="%s/audit">Open Audit Trail</a></p></div></div>`,
			renderPostboxHeader("Audit Trail"), html.EscapeString(prefix))
		b.WriteString(`</div>`)
	}
	return b.String()
}
