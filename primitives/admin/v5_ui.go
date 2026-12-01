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
	SiteTitle               string
	Timezone                string
	PostCounts              ContentStatusCounts
	PageCounts              ContentStatusCounts
	CommentCounts           CommentStatusCounts
	MediaCount              int
	UserCount               int
	ActiveTheme             ThemeSpec
	MyRecentDrafts          []ContentItem
	ScheduledSoon           []ContentItem
	RecentPublished         []ContentItem
	RecentComments          []Comment
	SiteHealth              *SiteHealthReport
	HiddenWidgets           []string
	WelcomeDismissed        bool
	CanEditPosts            bool
	CanModerateCmts         bool
	CanManageOptions        bool
	DiscourageSearchEngines bool
}

type cmsEditorV5Extras struct {
	CustomBlockTypes          []string
	Patterns                  []BlockPatternSpec
	PreviewLinks              map[string]string
	DirectPreviewURL          string
	ActiveDiff                *RevisionDiff
	Locales                   []LocaleSpec
	ActiveLocale              string
	DefaultLocale             string
	Autosave                  *ContentAutosave
	Conflict                  *EditConflictError
	Authors                   []UserAccount
	ParentOptions             []ContentItem
	CanPublish                bool
	CanEditOthers             bool
	AutosaveSec               int
	SiteBaseURL               string
	ClassicMode               bool
	FullscreenMode            bool
	Taxonomies                []TaxonomySpec
	FieldGroups               []FieldGroupSpec
	AllContent                []ContentItem
	Principal                 *Principal
	ActiveLock                *ContentEditLock
	LockHeldByOther           bool
	HideOnScreen              map[string]bool
	HiddenMetaBoxes           map[string]bool
	ReservedFieldKeys         map[string]bool
	TemplateOptions           []FieldOption
	PermalinkBase             string
	PermalinkSlug             string
	AfterTitleMetaBoxesHTML   string
	NormalMetaBoxesHTML       string
	AdvancedMetaBoxesHTML     string
	SideMetaBoxesHTML         string
	InspectorTabMetaBoxesHTML string
	ModalDrawerMetaBoxesHTML  string
}

type cmsListV7Extras struct {
	Taxonomies      []TaxonomySpec
	ACFColumns      []ACFFieldSpec
	ACFQuickEdit    []ACFFieldSpec
	ACFBulkEdit     []ACFFieldSpec
	ParentOptions   []FieldOption
	TemplateOptions []FieldOption
	ContentTitles   map[string]string
	ActiveLocks     map[string]ContentEditLock
	CurrentUserID   string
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
	b.WriteString(renderWPWelcomePanelHTML(prefix, csrfToken, d.SiteTitle, d.WelcomeDismissed))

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
		b.WriteString(renderDashboardAtAGlanceV19HTML(prefix, d))
	}

	if !isHidden("activity") {
		b.WriteString(renderDashboardActivityV19HTML(prefix, csrfToken, d))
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

	if !isHidden("events_news") {
		b.WriteString(renderWPEventsAndNewsPostboxHTML(prefix))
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
	for fk, fv := range q.FieldFilters {
		if fv != "" {
			vals.Set("acf_"+fk, fv)
		}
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
	v7Extras ...cmsListV7Extras,
) string {
	var v7 cmsListV7Extras
	if len(v7Extras) > 0 {
		v7 = v7Extras[0]
	}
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
	fmt.Fprintf(&b, `<search><form method="get" action="%s" data-rg-reactive-search="true"><p class="search-box">`, html.EscapeString(base))
	if q.Status != "" {
		fmt.Fprintf(&b, `<input type="hidden" name="status" value="%s">`, html.EscapeString(q.Status))
	}
	fmt.Fprintf(&b, `<label class="screen-reader-text" for="post-search-input">Search %s:</label>`, html.EscapeString(ct.Title))
	fmt.Fprintf(&b, `<input type="search" id="post-search-input" name="q" value="%s">`, html.EscapeString(q.Search))
	fmt.Fprintf(&b, `<button type="submit" id="search-submit" class="button">Search %s</button>`, html.EscapeString(ct.Title))
	b.WriteString(`</p></form></search>`)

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
		fmt.Fprintf(&b, `<form method="get" action="%s" class="actions" data-rg-reactive-filter="true">`, html.EscapeString(base))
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
		for _, af := range v7.ACFColumns {
			if !af.Filterable {
				continue
			}
			curFlt := ""
			if q.FieldFilters != nil {
				curFlt = q.FieldFilters[af.Name]
			}
			fltID := "acf-filter-" + af.Name
			fmt.Fprintf(&b, `<label for="%s" class="screen-reader-text">Filter by %s</label><select id="%s" name="acf_%s"><option value="">All %s</option>`,
				html.EscapeString(fltID), html.EscapeString(af.Label), html.EscapeString(fltID), html.EscapeString(af.Name), html.EscapeString(af.Label))
			if af.Type == ACFTrueFalse {
				for _, pair := range [][2]string{{"1", "Yes"}, {"0", "No"}} {
					sel := ""
					if curFlt == pair[0] {
						sel = " selected"
					}
					fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, pair[0], sel, pair[1])
				}
			} else {
				for _, ch := range af.Choices {
					sel := ""
					if curFlt == ch.Value {
						sel = " selected"
					}
					fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(ch.Value), sel, html.EscapeString(ch.Label))
				}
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
		b.WriteString(renderV16BulkEditPanelHTML(ct, categories, authors, canPublish, v7))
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
	var visibleACFCols []ACFFieldSpec
	for _, af := range v7.ACFColumns {
		if !colHidden("acf:" + af.Name) {
			visibleACFCols = append(visibleACFCols, af)
		}
	}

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
				(colKey == "date" && activeSort == "date") ||
				(strings.HasPrefix(colKey, "acf:") && activeSort == colKey)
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
			catHdr := "Categories"
			if ct.Slug != "post" {
				catHdr = "Taxonomies"
			}
			fmt.Fprintf(&b, `<th scope="col" class="manage-column column-categories">%s</th>`, catHdr)
		}
		if showTags {
			b.WriteString(`<th scope="col" class="manage-column column-tags">Tags</th>`)
		}
		for _, af := range visibleACFCols {
			if af.Sortable {
				writeSortable("acf:"+af.Name, html.EscapeString(af.Label), "column-acf column-acf-"+html.EscapeString(af.Name))
			} else {
				fmt.Fprintf(&b, `<th scope="col" class="manage-column column-acf column-acf-%s">%s</th>`,
					html.EscapeString(af.Name), html.EscapeString(af.Label))
			}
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

	colCount := 2 + len(visibleACFCols)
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
		fmt.Fprintf(&b, `<tr id="post-%s" data-live-key="post-%s" data-rg-content-row="%s:%s">`,
			html.EscapeString(it.ID), html.EscapeString(it.ID), html.EscapeString(ct.Slug), html.EscapeString(it.ID))
		fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-cms-row-check" form="rg-cms-bulk-form" name="ids" value="%s" aria-label="Select %s"></th>`,
			html.EscapeString(it.ID), html.EscapeString(it.Title))

		b.WriteString(`<td class="title column-title has-row-actions column-primary">`)
		if lk, hasLk := v7.ActiveLocks[it.ID]; hasLk && lk.UserID != v7.CurrentUserID {
			fmt.Fprintf(&b, `<div class="locked-info" data-rg-lock-indicator="true"><span class="locked-text">%s is currently editing</span></div>`, html.EscapeString(lk.UserName))
		} else {
			b.WriteString(`<div class="locked-info" data-rg-lock-indicator="true" hidden><span class="locked-text"></span></div>`)
		}
		b.WriteString(`<strong>`)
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
		for _, af := range visibleACFCols {
			var fVal any
			if it.Fields != nil {
				fVal = it.Fields[af.Name]
			}
			fmt.Fprintf(&b, `<td class="column-acf column-acf-%s" data-colname="%s">%s</td>`,
				html.EscapeString(af.Name), html.EscapeString(af.Label), formatACFListTableCellHTML(prefix, af, fVal, v7.ContentTitles))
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
			b.WriteString(renderV16QuickEditRowHTML(base, ct, it, qeRowID, colCount, categories, tags, authors, canPublish, csrfToken, v7))
		}
	}

	b.WriteString(`</tbody><tfoot>`)
	writeTableHeaders(true)
	b.WriteString(`</tfoot></table>`)

	b.WriteString(`<div class="tablenav bottom"><div class="tablenav-left">`)
	b.WriteString(renderV16BottomTablenavBulkActions(isTrashView, canDelete))
	b.WriteString(`</div>`)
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
	lockAttrs := ""
	if !isCreate && item.ID != "" {
		lockAttrs = fmt.Sprintf(` data-rg-lock-type="%s" data-rg-lock-id="%s"`, html.EscapeString(ct.Slug), html.EscapeString(item.ID))
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="rg-gutenberg-shell" data-rg-gutenberg="true"%s>`, lockAttrs)
	if ext.LockHeldByOther && ext.ActiveLock != nil {
		fmt.Fprintf(&b, `<div class="notice notice-warning rg-post-locked-banner" role="status" data-rg-lock-banner="true"><p><strong>%s</strong> is currently editing this %s. Saving may trigger an edit conflict unless you take over.</p><form method="post" action="%s/%s/take-over" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button button-primary button-small">Take Over</button></form></div>`,
			html.EscapeString(ext.ActiveLock.UserName), html.EscapeString(strings.ToLower(sing)), html.EscapeString(cmsBase), url.PathEscape(item.ID), html.EscapeString(csrfToken))
	}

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
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-inserter-tab="blocks" aria-selected="true">Blocks</button>`)
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-inserter-tab="patterns" aria-selected="false">Patterns</button>`)
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-inserter-tab="media" aria-selected="false">Media</button>`)
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn rg-gb-panel-close" data-rg-gb-close-secondary="true" aria-label="Close block inserter">%s</button>`, gbIconSVG("close"))
	b.WriteString(`</div>`)

	b.WriteString(`<div role="tabpanel" data-rg-gb-inserter-body="blocks">`)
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

	patterns := ext.Patterns
	if len(patterns) == 0 {
		patterns = DefaultBlockPatterns()
	}
	b.WriteString(`<div role="tabpanel" data-rg-gb-inserter-body="patterns" hidden><div class="rg-gb-pattern-list">`)
	for _, pat := range patterns {
		patJSON, _ := json.Marshal(pat.Blocks)
		fmt.Fprintf(&b, `<button type="button" class="rg-gb-pattern-card" data-rg-insert-pattern="%s" data-rg-pattern-blocks="%s"><strong>%s</strong><span>%s</span></button>`,
			html.EscapeString(pat.Slug), html.EscapeString(string(patJSON)), html.EscapeString(pat.Title), html.EscapeString(pat.Description))
	}
	b.WriteString(`</div></div>`)

	b.WriteString(`<div role="tabpanel" data-rg-gb-inserter-body="media" hidden><div class="rg-gb-pattern-list">`)
	if len(media) == 0 {
		b.WriteString(`<p class="description">No media uploaded yet.</p>`)
	}
	for _, m := range media {
		lbl := m.Title
		if lbl == "" {
			lbl = m.Filename
		}
		imgBlockJSON, _ := json.Marshal([]ContentBlock{{Type: "image", URL: m.URL, Alt: m.AltText, Caption: m.Caption}})
		fmt.Fprintf(&b, `<button type="button" class="rg-gb-pattern-card" data-rg-insert-pattern="media-%s" data-rg-pattern-blocks="%s"><strong>%s</strong><span>%s</span></button>`,
			html.EscapeString(m.ID), html.EscapeString(string(imgBlockJSON)), html.EscapeString(lbl), html.EscapeString(m.MIMEType))
	}
	b.WriteString(`</div></div></div>`)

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
		viewDiffLink := ""
		if !isCreate && item.ID != "" {
			restoreAction = fmt.Sprintf("%s/%s/autosave/restore", cmsBase, url.PathEscape(item.ID))
			discardAction = fmt.Sprintf("%s/%s/autosave/discard", cmsBase, url.PathEscape(item.ID))
			viewDiffLink = fmt.Sprintf(`<a class="button button-small" href="%s/%s/revisions?autosave=1">View the autosave</a> `, html.EscapeString(cmsBase), url.PathEscape(item.ID))
		}
		b.WriteString(`<div class="notice notice-warning" role="alert"><p>`)
		fmt.Fprintf(&b, `There is a <strong>newer autosave</strong> of this entry (%s). %s`, html.EscapeString(ext.Autosave.UpdatedAt.Format(time.RFC3339)), viewDiffLink)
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

	titlePlaceholder := firstNonEmpty(ct.TitlePlaceholder, "Add title")
	hideScreen := ext.HideOnScreen
	if hideScreen == nil {
		hideScreen = map[string]bool{}
	}

	b.WriteString(`<div class="rg-gb-writing-flow">`)
	titleInvalid := ` aria-invalid="false"`
	if verr != nil && len(verr.Errors["title"]) > 0 {
		titleInvalid = ` aria-invalid="true"`
	}
	fmt.Fprintf(&b, `<label class="screen-reader-text" for="cms-title">Title</label><input id="cms-title" class="rg-gb-title-input" type="text" name="title" value="%s" placeholder="%s" required%s>`,
		html.EscapeString(item.Title), html.EscapeString(titlePlaceholder), titleInvalid)
	if ext.PermalinkBase != "" {
		b.WriteString(renderPermalinkSlugBarV20HTML(ext.PermalinkBase, ext.PermalinkSlug, ext.DirectPreviewURL, sing, !isCreate && item.Status == StatusPublished))
	}

	afterTitleHTML := ext.AfterTitleMetaBoxesHTML
	if afterTitleHTML == "" && len(ext.FieldGroups) > 0 {
		afterTitleHTML = renderACFFieldGroupsForPositionHTML(ext.FieldGroups, "acf_after_title", item.Fields, verr, ext.Principal, media, terms, ext.AllContent, ext.Authors, "rg-cms-editor-form")
	}
	if afterTitleHTML != "" {
		b.WriteString(afterTitleHTML)
	}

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

	if ct.SupportsBlocks && !hideScreen["the_content"] {
		lockAttr := ""
		if ct.TemplateLock != "" {
			lockAttr = fmt.Sprintf(` data-rg-template-lock="%s"`, html.EscapeString(ct.TemplateLock))
		}
		fmt.Fprintf(&b, `<div data-rg-block-composer="true" data-target="rg-blocks-json" data-rg-custom-blocks="%s"%s></div>`, html.EscapeString(customCSV), lockAttr)
		fmt.Fprintf(&b, `<label class="screen-reader-text" for="rg-blocks-json">Blocks JSON</label><textarea id="rg-blocks-json" name="blocks_json" rows="8" hidden>%s</textarea>`,
			html.EscapeString(blocksJSON))
	} else if ct.SupportsBlocks {
		fmt.Fprintf(&b, `<textarea id="rg-blocks-json" name="blocks_json" rows="2" hidden>%s</textarea>`, html.EscapeString(blocksJSON))
	}
	normalBoxes := ext.NormalMetaBoxesHTML
	if normalBoxes == "" && len(ext.FieldGroups) > 0 {
		normalBoxes = renderACFFieldGroupsForPositionHTML(ext.FieldGroups, "normal", item.Fields, verr, ext.Principal, media, terms, ext.AllContent, ext.Authors, "rg-cms-editor-form")
	}
	if normalBoxes != "" || ext.AdvancedMetaBoxesHTML != "" {
		b.WriteString(`<div class="rg-gb-metaboxes metabox-holder" data-rg-acf-metabox-area="normal">`)
		b.WriteString(normalBoxes)
		b.WriteString(ext.AdvancedMetaBoxesHTML)
		b.WriteString(`</div>`)
	}
	if !hideScreen["custom_fields"] && !(ext.HiddenMetaBoxes != nil && ext.HiddenMetaBoxes["postcustom"]) {
		b.WriteString(`<div class="rg-gb-metaboxes metabox-holder">`)
		b.WriteString(renderPostCustomFieldsMetaBoxV20HTML(ct, ext.FieldGroups, ext.ReservedFieldKeys, item.Fields, "rg-cms-editor-form"))
		b.WriteString(`</div>`)
	}
	if ext.ModalDrawerMetaBoxesHTML != "" {
		b.WriteString(`<p><button type="button" class="button" data-rg-open-media-picker="rg-acf-modal-drawer">Open Extended Fields Drawer</button></p>`)
	}
	b.WriteString(`</div></form></div>`)

	// Right 280px Settings Inspector & Pre-Publish Panel
	b.WriteString(`<aside id="rg-gb-inspector" class="rg-gb-inspector" aria-label="Editor settings">`)

	// Pre-Publish Drawer (slides over inspector when Publish clicked)
	preVis := editorVisibilitySummaryLabel(item, ct.Slug == "post")
	prePub := "Immediately"
	if item.PublishAt != nil {
		prePub = item.PublishAt.UTC().Format("Jan 2, 2006 @ 15:04")
	}
	b.WriteString(`<div id="rg-gb-prepublish-panel" hidden>`)
	b.WriteString(`<div class="rg-gb-summary"><div class="rg-gb-summary-head"><strong>Are you ready to publish?</strong></div>`)
	b.WriteString(`<p class="description">Double-check your settings before publishing.</p>`)
	fmt.Fprintf(&b, `<p><strong>Visibility:</strong> %s</p><p><strong>Publish:</strong> %s</p>`, html.EscapeString(preVis), html.EscapeString(prePub))
	b.WriteString(`<div class="actions"><button type="submit" form="rg-cms-editor-form" name="_intent" value="publish" class="rg-gb-publish-btn">Publish</button> <button type="button" class="button" data-rg-gb-close-prepublish="true">Cancel</button></div>`)
	b.WriteString(`</div></div>`)

	// Main Inspector Tabs (Post / Block / Optional Dedicated Fields Tab)
	b.WriteString(`<div id="rg-gb-inspector-main">`)
	b.WriteString(`<div class="rg-gb-panel-tabs" role="tablist" aria-label="Settings tabs">`)
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-inspector-tab="document" aria-selected="true">%s</button>`, html.EscapeString(sing))
	b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-inspector-tab="block" aria-selected="false">Block</button>`)
	if ext.InspectorTabMetaBoxesHTML != "" {
		b.WriteString(`<button type="button" class="rg-gb-tab" role="tab" data-rg-gb-inspector-tab="fields" aria-selected="false">Fields</button>`)
	}
	fmt.Fprintf(&b, `<button type="button" class="rg-gb-icon-btn rg-gb-panel-close" data-rg-gb-toggle="inspector" aria-label="Close settings">%s</button>`, gbIconSVG("close"))
	b.WriteString(`</div>`)

	// Document (Post / Page) Tab Panel
	b.WriteString(`<div data-rg-gb-inspector-body="document">`)
	b.WriteString(`<div class="rg-gb-summary">`)
	fmt.Fprintf(&b, `<div class="rg-gb-summary-head">%s <span>%s</span></div>`, wpMenuSVG("post"), html.EscapeString(docBarTitle))

	// Featured Image button
	fmt.Fprintf(&b, `<input type="hidden" form="rg-cms-editor-form" id="rg-featured-media-input" name="featured_media_id" value="%s">`, html.EscapeString(item.FeaturedMediaID))
	if !hideScreen["featured_image"] {
		b.WriteString(`<div id="rg-featured-preview" class="description">`)
		if item.FeaturedMediaID != "" {
			fmt.Fprintf(&b, `Featured Media: <code>%s</code>`, html.EscapeString(item.FeaturedMediaID))
		}
		b.WriteString(`</div>`)
		b.WriteString(`<button type="button" class="rg-gb-featured-btn" data-rg-open-media-picker="rg-featured-picker-dialog">Set featured image</button>`)
	}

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
	for _, cs := range ct.CustomStatuses {
		if cs.Slug != "" {
			stChoices = append(stChoices, [2]string{cs.Slug, firstNonEmpty(cs.Label, cs.Slug)})
		}
	}
	if ext.CanPublish {
		stChoices = append(stChoices, [2]string{"published", "Published"}, [2]string{"scheduled", "Scheduled"})
	}
	for _, st := range stChoices {
		sel := ""
		if curStatus == st[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(st[0]), sel, html.EscapeString(st[1]))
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

	if !hideScreen["slug"] {
		fmt.Fprintf(&b, `<dt><label for="cms-slug">Slug</label></dt><dd><input form="rg-cms-editor-form" id="cms-slug" type="text" name="slug" value="%s" placeholder="auto-generated"></dd>`,
			html.EscapeString(item.Slug))
	}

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

	if !hideScreen["discussion"] {
		cmtOpen := item.CommentStatus != "closed"
		b.WriteString(`<dt><label for="gb-comments">Discussion</label></dt><dd><select form="rg-cms-editor-form" id="gb-comments" name="comment_status">`)
		if cmtOpen {
			b.WriteString(`<option value="open" selected>Open</option><option value="closed">Closed</option>`)
		} else {
			b.WriteString(`<option value="open">Open</option><option value="closed" selected>Closed</option>`)
		}
		b.WriteString(`</select></dd>`)
		if ct.Slug == "post" {
			pingOpen := ItemPingStatus(item, "open") != "closed"
			b.WriteString(`<dt><label for="gb-pings">Pingbacks</label></dt><dd><select form="rg-cms-editor-form" id="gb-pings" name="ping_status">`)
			if pingOpen {
				b.WriteString(`<option value="open" selected>Allow</option><option value="closed">Closed</option>`)
			} else {
				b.WriteString(`<option value="open">Allow</option><option value="closed" selected>Closed</option>`)
			}
			b.WriteString(`</select></dd>`)
		}
	}
	if ct.Slug == "post" && !hideScreen["formatdiv"] {
		curFmt := PostFormatOf(item)
		b.WriteString(`<dt><label for="gb-post-format">Format</label></dt><dd><select form="rg-cms-editor-form" id="gb-post-format" name="post_format">`)
		for _, pf := range StandardPostFormats() {
			sel := ""
			if pf.Slug == curFmt {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(pf.Slug), sel, html.EscapeString(pf.Label))
		}
		b.WriteString(`</select></dd>`)
	}
	b.WriteString(`</dl>`)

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
	if !hideScreen["categories"] {
		if ct.Slug != "page" && len(terms) > 0 {
			b.WriteString(`<details class="rg-gb-accordion" open><summary>Categories</summary><div class="rg-gb-accordion-body"><ul class="cat-checklist">`)
			for _, tm := range terms {
				if tm.Taxonomy == "tag" {
					continue
				}
				// Skip custom taxonomies rendered below
				isCustomTx := false
				for _, tx := range ext.Taxonomies {
					if tx.Slug != "category" && tx.Slug != "tag" && tx.Slug == tm.Taxonomy {
						isCustomTx = true
						break
					}
				}
				if isCustomTx {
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
		for _, tx := range ext.Taxonomies {
			if tx.Slug == "category" || tx.Slug == "tag" {
				continue
			}
			fmt.Fprintf(&b, `<details class="rg-gb-accordion" open><summary>%s</summary><div class="rg-gb-accordion-body"><ul class="cat-checklist">`, html.EscapeString(tx.Title))
			hasTxTerms := false
			for _, tm := range terms {
				if tm.Taxonomy != tx.Slug {
					continue
				}
				hasTxTerms = true
				chk := ""
				if slices.Contains(item.TermIDs, tm.ID) {
					chk = " checked"
				}
				if tx.Exclusive {
					fmt.Fprintf(&b, `<li><label><input form="rg-cms-editor-form" type="radio" name="term_tax_%s" value="%s"%s> %s</label></li>`,
						html.EscapeString(tx.Slug), html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name))
				} else {
					fmt.Fprintf(&b, `<li><label><input form="rg-cms-editor-form" type="checkbox" name="term_ids" value="%s"%s> %s</label></li>`,
						html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name))
				}
			}
			if !hasTxTerms {
				fmt.Fprintf(&b, `<li class="description">No %s terms yet. <a href="%s/taxonomies?taxonomy=%s">Manage %s</a></li>`,
					html.EscapeString(strings.ToLower(tx.Title)), html.EscapeString(prefix), url.QueryEscape(tx.Slug), html.EscapeString(tx.Title))
			}
			b.WriteString(`</ul></div></details>`)
		}
	}
	sideBoxes := ext.SideMetaBoxesHTML
	if sideBoxes == "" && len(ext.FieldGroups) > 0 {
		sideBoxes = renderACFFieldGroupsForPositionHTML(ext.FieldGroups, "side", item.Fields, verr, ext.Principal, media, terms, ext.AllContent, ext.Authors, "rg-cms-editor-form")
	}
	if sideBoxes != "" {
		b.WriteString(`<div class="rg-gb-side-acf" data-rg-acf-metabox-area="side">`)
		b.WriteString(sideBoxes)
		b.WriteString(`</div>`)
	}

	if ct.SupportsExcerpt && !hideScreen["excerpt"] {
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

	if !isCreate && len(revs) > 0 && !hideScreen["revisions"] {
		fmt.Fprintf(&b, `<details class="rg-gb-accordion"><summary>Revisions (%d)</summary><div class="rg-gb-accordion-body">`, len(revs))
		fmt.Fprintf(&b, `<p><a class="button button-small" href="%s/revisions">Browse Revisions</a></p>`, html.EscapeString(actionURL))
		fmt.Fprintf(&b, `<p><label for="cms-change-note">Revision note</label><input form="rg-cms-editor-form" id="cms-change-note" type="text" name="change_note" placeholder="Describe edits..."></p>`)
		for i := len(revs) - 1; i >= 0; i-- {
			rv := revs[i]
			fmt.Fprintf(&b, `<div class="description"><strong>v%d</strong> (%s) `, rv.Revision, html.EscapeString(string(rv.Status)))
			if rv.Revision != item.CurrentRevision {
				fmt.Fprintf(&b, `<a href="%s/revisions?from=%d&amp;to=%d&amp;compare_two=1">Diff</a> `, html.EscapeString(actionURL), rv.Revision, item.CurrentRevision)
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
	if ext.InspectorTabMetaBoxesHTML != "" {
		b.WriteString(`<div data-rg-gb-inspector-body="fields" hidden><div class="rg-gb-side-acf">`)
		b.WriteString(ext.InspectorTabMetaBoxesHTML)
		b.WriteString(`</div></div>`)
	}
	b.WriteString(`</div></aside></div>`)

	// 3. Bottom 25px Block Breadcrumb Footer
	fmt.Fprintf(&b, `<footer class="rg-gb-breadcrumbs" aria-label="Block breadcrumb"><span>%s</span><span data-rg-gb-active-crumb="true"></span></footer>`,
		html.EscapeString(sing))
	b.WriteString(`</div>`)

	if ext.ModalDrawerMetaBoxesHTML != "" {
		b.WriteString(`<dialog id="rg-acf-modal-drawer" class="rg-media-modal" aria-label="Extended custom fields" closedby="any">`)
		b.WriteString(`<div class="media-modal-frame"><div class="media-frame-title"><h1>Extended Custom Fields</h1><button type="button" class="media-modal-close" data-rg-close-dialog="rg-acf-modal-drawer" aria-label="Close">&times;</button></div>`)
		b.WriteString(`<div class="inside">`)
		b.WriteString(ext.ModalDrawerMetaBoxesHTML)
		b.WriteString(`</div></div></dialog>`)
	}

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
	return renderClassicEditorV20Body(prefix, ct, item, isCreate, revs, terms, media, verr, csrfToken, ext, actionURL, blocksJSON)
}

func renderTaxonomiesV5Body(prefix string, specs []TaxonomySpec, activeTaxonomy, search string, terms []Term, usageCounts map[string]int, editTerm *Term, csrfToken string, metaBoxesHTML ...string) string {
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
	sing := singularName(activeSpec.SingularTitle, activeSpec.Title)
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
		fmt.Fprintf(&b, `<h2>Edit %s</h2><form method="post" action="%s/taxonomies/%s/edit" data-rg-acf-form-scope="true">`, html.EscapeString(sing), html.EscapeString(prefix), url.PathEscape(editTerm.ID))
	} else {
		fmt.Fprintf(&b, `<h2>Add New %s</h2><form method="post" action="%s/taxonomies" data-rg-acf-form-scope="true">`, html.EscapeString(sing), html.EscapeString(prefix))
	}
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="taxonomy" value="%s">`,
		html.EscapeString(csrfToken), html.EscapeString(activeTaxonomy))
	nameVal, slugVal, descVal, parentVal := "", "", "", ""
	orderVal := 0
	if editTerm != nil {
		nameVal = editTerm.Name
		slugVal = editTerm.Slug
		descVal = editTerm.Description
		parentVal = editTerm.ParentID
		orderVal = editTerm.Order
	}
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="tag-name">Name</label><input id="tag-name" type="text" name="name" value="%s" required><p>The name is how it appears on your site.</p></div>`, html.EscapeString(nameVal))
	fmt.Fprintf(&b, `<div class="form-field"><label for="tag-slug">Slug</label><input id="tag-slug" type="text" name="slug" value="%s"><p>The &ldquo;slug&rdquo; is the URL-friendly version of the name. It is usually all lowercase and contains only letters, numbers, and hyphens.</p></div>`, html.EscapeString(slugVal))
	if activeSpec.Hierarchical {
		b.WriteString(`<div class="form-field"><label for="parent">Parent ` + html.EscapeString(sing) + `</label><select id="parent" name="parent_id"><option value="">None</option>`)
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
	if activeSpec.SortableTerms {
		fmt.Fprintf(&b, `<div class="form-field"><label for="tag-order">Term Order</label><input id="tag-order" type="number" class="small-text" name="order" value="%d"></div>`, orderVal)
	}
	fmt.Fprintf(&b, `<div class="form-field"><label for="tag-description">Description</label><textarea id="tag-description" name="description" rows="5">%s</textarea><p>The description is not prominent by default; however, some themes may show it.</p></div>`, html.EscapeString(descVal))
	if len(metaBoxesHTML) > 0 && metaBoxesHTML[0] != "" {
		b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
		b.WriteString(metaBoxesHTML[0])
		b.WriteString(`</div>`)
	}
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
		curParent := tm.ParentID
		for depth := 0; depth < 6 && curParent != ""; depth++ {
			parentTm, ok := termByID[curParent]
			if !ok {
				break
			}
			pfx += "&mdash; "
			curParent = parentTm.ParentID
		}
		editHref := fmt.Sprintf("%s/taxonomies?taxonomy=%s&edit=%s", prefix, url.QueryEscape(activeTaxonomy), url.QueryEscape(tm.ID))
		childHref := fmt.Sprintf("%s/taxonomies?taxonomy=%s&parent=%s", prefix, url.QueryEscape(activeTaxonomy), url.QueryEscape(tm.ID))
		desc := html.EscapeString(tm.Description)
		if desc == "" {
			desc = "&mdash;"
		}
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-tax-check" name="ids" value="%s" aria-label="Select %s"></th>`,
			html.EscapeString(tm.ID), html.EscapeString(tm.Name))
		fmt.Fprintf(&b, `<td class="name column-name has-row-actions column-primary"><strong><a class="row-title" href="%s">%s%s</a></strong>`,
			html.EscapeString(editHref), pfx, html.EscapeString(tm.Name))
		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span class="edit"><a href="%s">Edit</a> | </span>`, html.EscapeString(editHref))
		if activeSpec.Hierarchical {
			fmt.Fprintf(&b, `<span class="inline"><a href="%s">+ Add Child</a> | </span>`, html.EscapeString(childHref))
		}
		fmt.Fprintf(&b, `<span class="delete"><button type="submit" formaction="%s/taxonomies/%s/delete" class="button-link button-link-delete">Delete</button></span></div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`,
			html.EscapeString(prefix), url.PathEscape(tm.ID))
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

func renderMediaLibraryV5Body(prefix string, res MediaListResult, q MediaQuery, selected *MediaItem, selectedRefs []MediaUsageRef, canDelete bool, csrfToken string, metaBoxesHTML ...string) string {
	mb := ""
	if len(metaBoxesHTML) > 0 {
		mb = metaBoxesHTML[0]
	}
	return renderMediaLibraryV16Body(prefix, res, q, selected, selectedRefs, canDelete, csrfToken, mb, mediaLibraryV16Extras{})
}

func renderCommentsV5Body(prefix string, res CommentListResult, q CommentQuery, editComment *Comment, csrfToken string, metaBoxesHTML ...string) string {
	return renderCommentsV18Body(prefix, res, q, editComment, nil, nil, csrfToken, metaBoxesHTML...)
}

func renderUsersListV5Body(prefix string, users []UserAccount, roleCounts map[string]int, roles []RoleSpec, postCounts map[string]int, roleFilter, search string, currentUserID string, canCreate, canDelete bool, csrfToken string) string {
	return renderUsersListV16Body(prefix, users, roleCounts, roles, postCounts, roleFilter, search, currentUserID, canCreate, canDelete, canCreate || canDelete, csrfToken)
}

func renderUserFormV5Body(prefix string, user UserAccount, isCreate bool, roles []RoleSpec, locales []LocaleSpec, verr *ValidationError, csrfToken string, metaBoxesHTML ...string) string {
	base := prefix + "/users"
	actionURL := base
	heading := "Add New User"
	if !isCreate {
		actionURL = base + "/" + url.PathEscape(user.ID)
		heading = "Edit User " + user.Username
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<h1 class="wp-heading-inline">%s</h1><hr class="wp-header-end">`, html.EscapeString(heading))
	fmt.Fprintf(&b, `<form method="post" action="%s" data-rg-acf-form-scope="true" novalidate><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(actionURL), html.EscapeString(csrfToken))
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
	if len(metaBoxesHTML) > 0 && metaBoxesHTML[0] != "" {
		b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
		b.WriteString(metaBoxesHTML[0])
		b.WriteString(`</div>`)
	}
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
	return renderUsersDeleteConfirmV16Body(prefix, []UserAccount{victim}, otherUsers, map[string]int{victim.ID: postCount}, false, csrfToken)
}

func renderProfileV5Body(prefix string, acct UserAccount, locales []LocaleSpec, verr *ValidationError, csrfToken string, metaBoxesHTML ...string) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Profile</h1><hr class="wp-header-end">`)
	fmt.Fprintf(&b, `<form method="post" action="%s/profile" data-rg-acf-form-scope="true" novalidate><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(prefix), html.EscapeString(csrfToken))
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
	if len(metaBoxesHTML) > 0 && metaBoxesHTML[0] != "" {
		b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
		b.WriteString(metaBoxesHTML[0])
		b.WriteString(`</div>`)
	}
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
