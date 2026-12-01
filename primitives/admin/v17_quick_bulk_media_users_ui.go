package admin

import (
	"fmt"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type mediaLibraryV16Extras struct {
	UsageRefsByMedia map[string][]MediaUsageRef
	AttachCandidates []ContentItem
	AuthorNames      map[string]string
	CommentCounts    map[string]int
	V25BannerHTML    string
}

func renderV16BulkEditPanelHTML(
	ct ContentTypeSpec,
	categories []Term,
	authors []UserAccount,
	canPublish bool,
	v7 cmsListV7Extras,
) string {
	var b strings.Builder
	b.WriteString(`<div id="rg-bulk-edit-panel" class="rg-bulk-edit-panel" data-rg-bulk-edit-panel="true" hidden><div class="inline-edit-wrapper">`)

	// Column 1: BULK EDIT selected titles + Author + Status
	b.WriteString(`<div class="inline-edit-col"><fieldset><legend class="inline-edit-legend">BULK EDIT</legend>`)
	b.WriteString(`<div id="bulk-title-div"><div id="bulk-titles-list" class="ntdelcontainer" data-rg-bulk-titles="true" role="list" aria-label="Items selected for bulk edit"></div></div>`)
	b.WriteString(`<label><span>Status</span><select form="rg-cms-bulk-form" name="bulk_status"><option value="">&mdash; No Change &mdash;</option>`)
	if canPublish {
		b.WriteString(`<option value="published">Published</option><option value="private">Private</option>`)
	}
	b.WriteString(`<option value="in_review">Pending Review</option><option value="draft">Draft</option></select></label>`)
	if len(authors) > 0 {
		b.WriteString(`<label><span>Author</span><select form="rg-cms-bulk-form" name="bulk_author_id"><option value="">&mdash; No Change &mdash;</option>`)
		for _, u := range authors {
			lbl := u.DisplayName
			if lbl == "" {
				lbl = u.Username
			}
			fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`, html.EscapeString(u.ID), html.EscapeString(lbl), html.EscapeString(u.Username))
		}
		b.WriteString(`</select></label>`)
	}
	b.WriteString(`</fieldset></div>`)

	// Column 2: Categories + Tags (Posts/CPTs) OR Parent + Template (Pages / Hierarchical CPTs)
	b.WriteString(`<div class="inline-edit-col"><fieldset>`)
	if ct.Hierarchical {
		b.WriteString(`<legend class="inline-edit-legend">Page Attributes</legend>`)
		b.WriteString(`<label><span>Parent</span><select form="rg-cms-bulk-form" name="bulk_parent_id"><option value="__no_change__">&mdash; No Change &mdash;</option><option value="">Main Page (no parent)</option>`)
		for _, po := range v7.ParentOptions {
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(po.Value), html.EscapeString(po.Label))
		}
		b.WriteString(`</select></label>`)
		if len(v7.TemplateOptions) > 0 {
			b.WriteString(`<label><span>Template</span><select form="rg-cms-bulk-form" name="bulk_page_template"><option value="__no_change__">&mdash; No Change &mdash;</option>`)
			for _, tpl := range v7.TemplateOptions {
				val := tpl.Value
				if val == "" {
					val = "__default__"
				}
				fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(val), html.EscapeString(tpl.Label))
			}
			b.WriteString(`</select></label>`)
		}
	} else {
		b.WriteString(`<legend class="inline-edit-legend">Categories &amp; Tags</legend>`)
		if len(categories) > 0 {
			b.WriteString(`<ul class="cat-checklist">`)
			for _, tm := range categories {
				fmt.Fprintf(&b, `<li><label class="inline-check-label"><input form="rg-cms-bulk-form" type="checkbox" name="bulk_term_ids" value="%s"> %s</label></li>`,
					html.EscapeString(tm.ID), html.EscapeString(tm.Name))
			}
			b.WriteString(`</ul>`)
		}
		if ct.Slug == "post" {
			b.WriteString(`<label class="inline-edit-tags"><span>Tags</span><textarea form="rg-cms-bulk-form" name="bulk_tag_names" rows="2" class="tax_input_post_tag" placeholder="Add comma-separated tags"></textarea></label>`)
		}
	}
	b.WriteString(`</fieldset></div>`)

	// Column 3: Comments, Sticky & ACF Bulk Fields
	b.WriteString(`<div class="inline-edit-col"><fieldset><legend class="inline-edit-legend">Discussion &amp; Sticky</legend>`)
	b.WriteString(`<label><span>Comments</span><select form="rg-cms-bulk-form" name="bulk_comment_status"><option value="">&mdash; No Change &mdash;</option><option value="open">Allow</option><option value="closed">Do not allow</option></select></label>`)
	if ct.Slug == "post" {
		b.WriteString(`<label><span>Sticky</span><select form="rg-cms-bulk-form" name="bulk_sticky"><option value="">&mdash; No Change &mdash;</option><option value="true">Sticky</option><option value="false">Not Sticky</option></select></label>`)
	}
	for _, bf := range v7.ACFBulkEdit {
		if bf.Type == ACFTrueFalse {
			fmt.Fprintf(&b, `<label><span>%s</span><select form="rg-cms-bulk-form" name="bulk_acf_%s"><option value="__no_change__">&mdash; No Change &mdash;</option><option value="true">Yes</option><option value="false">No</option></select></label>`,
				html.EscapeString(bf.Label), html.EscapeString(bf.Name))
		} else if len(bf.Choices) > 0 {
			fmt.Fprintf(&b, `<label><span>%s</span><select form="rg-cms-bulk-form" name="bulk_acf_%s"><option value="__no_change__">&mdash; No Change &mdash;</option>`,
				html.EscapeString(bf.Label), html.EscapeString(bf.Name))
			for _, ch := range bf.Choices {
				fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(ch.Value), html.EscapeString(ch.Label))
			}
			b.WriteString(`</select></label>`)
		} else {
			fmt.Fprintf(&b, `<label><span>%s</span><input form="rg-cms-bulk-form" type="text" name="bulk_acf_%s" placeholder="Leave blank for no change"></label>`,
				html.EscapeString(bf.Label), html.EscapeString(bf.Name))
		}
	}
	b.WriteString(`</fieldset></div>`)

	b.WriteString(`<div class="inline-edit-save submit"><button type="button" class="button cancel" data-rg-close-bulk-edit="rg-bulk-edit-panel">Cancel</button><button type="submit" form="rg-cms-bulk-form" class="button button-primary">Update</button></div></div></div>`)
	return b.String()
}

func renderV16QuickEditRowHTML(
	base string,
	ct ContentTypeSpec,
	it ContentItem,
	qeRowID string,
	colCount int,
	categories []Term,
	tags []Term,
	authors []UserAccount,
	canPublish bool,
	csrfToken string,
	v7 cmsListV7Extras,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<tr id="%s" class="inline-edit-row" data-inline-type="%s" data-parent-row="post-%s" hidden><td colspan="%d" class="colspanchange">`,
		html.EscapeString(qeRowID), html.EscapeString(ct.Slug), html.EscapeString(it.ID), colCount)
	fmt.Fprintf(&b, `<form method="post" action="%s/%s/quick-edit" class="inline-edit-wrapper">`, html.EscapeString(base), url.PathEscape(it.ID))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="replace_terms" value="true"><input type="hidden" name="has_comment_box" value="1">`,
		html.EscapeString(csrfToken))

	// Column 1: QUICK EDIT (Title, Slug, Date, Author, Visibility + Password)
	b.WriteString(`<div class="inline-edit-col"><fieldset><legend class="inline-edit-legend">QUICK EDIT</legend>`)
	fmt.Fprintf(&b, `<label><span>Title</span><input type="text" name="title" class="ptitle" value="%s" required></label>`, html.EscapeString(it.Title))
	fmt.Fprintf(&b, `<label><span>Slug</span><input type="text" name="slug" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></label>`, html.EscapeString(it.Slug))

	dateVal := it.CreatedAt.UTC().Format("2006-01-02T15:04")
	if it.Status == StatusScheduled && it.PublishAt != nil {
		dateVal = it.PublishAt.UTC().Format("2006-01-02T15:04")
	} else if it.PublishedAt != nil {
		dateVal = it.PublishedAt.UTC().Format("2006-01-02T15:04")
	}
	fmt.Fprintf(&b, `<label><span>Date</span><input type="datetime-local" name="publish_date" value="%s"></label>`, html.EscapeString(dateVal))

	if len(authors) > 0 {
		b.WriteString(`<label><span>Author</span><select name="author_id">`)
		for _, u := range authors {
			sel := ""
			if u.ID == it.AuthorID {
				sel = " selected"
			}
			lbl := u.DisplayName
			if lbl == "" {
				lbl = u.Username
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(u.ID), sel, html.EscapeString(lbl), html.EscapeString(u.Username))
		}
		b.WriteString(`</select></label>`)
	}

	curVis := it.Visibility
	if curVis == "" {
		curVis = "public"
	}
	b.WriteString(`<label><span>Visibility</span><select name="visibility" data-rg-qe-visibility="true">`)
	for _, pair := range [][2]string{{"public", "Public"}, {"password", "Password Protected"}, {"private", "Private"}} {
		sel := ""
		if curVis == pair[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, pair[0], sel, pair[1])
	}
	b.WriteString(`</select></label>`)
	pwHidden := " hidden"
	if curVis == "password" {
		pwHidden = ""
	}
	fmt.Fprintf(&b, `<label data-rg-qe-password-wrap="true"%s><span>Password</span><input type="text" name="post_password" placeholder="Enter new password (leave blank to keep)" autocomplete="off"></label>`, pwHidden)
	b.WriteString(`</fieldset></div>`)

	// Column 2: Categories & Tags OR Page Parent & Template
	b.WriteString(`<div class="inline-edit-col"><fieldset>`)
	if ct.Hierarchical {
		b.WriteString(`<legend class="inline-edit-legend">Page Attributes</legend>`)
		b.WriteString(`<label><span>Parent</span><select name="parent_id"><option value="">Main Page (no parent)</option>`)
		for _, po := range v7.ParentOptions {
			if po.Value == it.ID {
				continue
			}
			sel := ""
			if po.Value == it.ParentID {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(po.Value), sel, html.EscapeString(po.Label))
		}
		b.WriteString(`</select></label>`)
		if len(v7.TemplateOptions) > 0 {
			curTpl := ""
			if it.Fields != nil {
				curTpl = strOrEmpty(it.Fields["page_template"])
			}
			b.WriteString(`<label><span>Template</span><select name="page_template">`)
			for _, tpl := range v7.TemplateOptions {
				sel := ""
				if tpl.Value == curTpl {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(tpl.Value), sel, html.EscapeString(tpl.Label))
			}
			b.WriteString(`</select></label>`)
		}
	} else {
		b.WriteString(`<legend class="inline-edit-legend">Categories</legend>`)
		b.WriteString(`<ul class="cat-checklist">`)
		for _, tm := range categories {
			chk := ""
			if slices.Contains(it.TermIDs, tm.ID) {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<li><label class="inline-check-label"><input type="checkbox" name="term_ids" value="%s"%s> %s</label></li>`,
				html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name))
		}
		b.WriteString(`</ul>`)
		if ct.Slug == "post" {
			var itemTagNames []string
			tagByID := make(map[string]string, len(tags))
			for _, tg := range tags {
				tagByID[tg.ID] = tg.Name
			}
			for _, tidItem := range it.TermIDs {
				if nm, ok := tagByID[tidItem]; ok {
					itemTagNames = append(itemTagNames, nm)
				}
			}
			fmt.Fprintf(&b, `<input type="hidden" name="has_tag_names" value="1"><label class="inline-edit-tags"><span>Tags</span><textarea name="tag_names" rows="2" class="tax_input_post_tag" placeholder="Separate tags with commas">%s</textarea></label>`,
				html.EscapeString(strings.Join(itemTagNames, ", ")))
		}
	}
	b.WriteString(`</fieldset></div>`)

	// Column 3: Status, Comments, Sticky, Menu Order & ACF Quick Edit
	b.WriteString(`<div class="inline-edit-col"><fieldset><legend class="inline-edit-legend">Status &amp; Discussion</legend>`)
	cmtChk := " checked"
	if it.CommentStatus == "closed" {
		cmtChk = ""
	}
	fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="comment_status" value="open"%s> Allow Comments</label>`, cmtChk)
	b.WriteString(`<label><span>Status</span><select name="status">`)
	stOpts := [][2]string{{"draft", "Draft"}, {"in_review", "Pending Review"}}
	if canPublish {
		stOpts = append([][2]string{{"published", "Published"}, {"scheduled", "Scheduled"}}, stOpts...)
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
	for _, qf := range v7.ACFQuickEdit {
		var curV any
		if it.Fields != nil {
			curV = it.Fields[qf.Name]
		}
		if qf.Type == ACFTrueFalse {
			chk := ""
			if !isACFValueEmpty(curV) {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="qe_acf_%s" value="1"%s> %s</label>`,
				html.EscapeString(qf.Name), chk, html.EscapeString(qf.Label))
		} else if len(qf.Choices) > 0 {
			fmt.Fprintf(&b, `<label><span>%s</span><select name="qe_acf_%s">`, html.EscapeString(qf.Label), html.EscapeString(qf.Name))
			curS := strOrEmpty(curV)
			for _, ch := range qf.Choices {
				sel := ""
				if ch.Value == curS {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(ch.Value), sel, html.EscapeString(ch.Label))
			}
			b.WriteString(`</select></label>`)
		} else {
			inpType := "text"
			if qf.Type == ACFNumber || qf.Type == ACFRange {
				inpType = "number"
			}
			fmt.Fprintf(&b, `<label><span>%s</span><input type="%s" name="qe_acf_%s" value="%s"></label>`,
				html.EscapeString(qf.Label), inpType, html.EscapeString(qf.Name), html.EscapeString(strOrEmpty(curV)))
		}
	}
	b.WriteString(`</fieldset></div>`)

	fmt.Fprintf(&b, `<div class="inline-edit-save submit"><button type="button" class="button cancel" data-rg-quick-edit-cancel="%s">Cancel</button><button type="submit" class="button button-primary save">Update</button></div>`,
		html.EscapeString(qeRowID))
	b.WriteString(`</form></td></tr>`)
	return b.String()
}

func renderV16BottomTablenavBulkActions(isTrashView, canDelete bool) string {
	var b strings.Builder
	b.WriteString(`<div class="actions bulkactions">`)
	b.WriteString(`<label for="bulk-action-selector-bottom" class="screen-reader-text">Select bulk action</label>`)
	b.WriteString(`<select id="bulk-action-selector-bottom" form="rg-cms-bulk-form" name="action2" data-rg-bulk-action-select="rg-bulk-edit-panel"><option value="">Bulk actions</option>`)
	if isTrashView {
		b.WriteString(`<option value="restore">Restore</option>`)
		if canDelete {
			b.WriteString(`<option value="delete">Delete permanently</option>`)
		}
	} else {
		b.WriteString(`<option value="edit">Edit</option><option value="trash">Move to Trash</option>`)
	}
	b.WriteString(`</select><button type="submit" id="doaction2" form="rg-cms-bulk-form" class="button action">Apply</button></div>`)
	return b.String()
}

func buildMediaLibraryURL(base string, q MediaQuery, overrides map[string]string) string {
	vals := url.Values{}
	mode := q.Mode
	if mode != "list" {
		mode = "grid"
	}
	vals.Set("mode", mode)
	if q.MIMEFilter != "" {
		vals.Set("mime", q.MIMEFilter)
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
	if q.Page > 1 {
		vals.Set("page", strconv.Itoa(q.Page))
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

func formatHumanMediaBytes(n int64) string {
	if n >= 1024*1024 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
	if n >= 1024 {
		return fmt.Sprintf("%d KB", (n+512)/1024)
	}
	return fmt.Sprintf("%d B", n)
}

func renderMediaLibraryV16Body(
	prefix string,
	res MediaListResult,
	q MediaQuery,
	selected *MediaItem,
	selectedRefs []MediaUsageRef,
	canDelete bool,
	csrfToken string,
	metaBoxesHTML string,
	ext mediaLibraryV16Extras,
) string {
	base := prefix + "/media"
	mode := q.Mode
	if mode != "list" {
		mode = "grid"
	}
	q.Mode = mode

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Media Library</h1> `)
	b.WriteString(`<button type="button" class="page-title-action" data-rg-toggle-uploader="rg-media-uploader">Add New Media File</button>`)
	b.WriteString(`<hr class="wp-header-end">`)
	if ext.V25BannerHTML != "" {
		b.WriteString(ext.V25BannerHTML)
	}

	// Uploader dropzone
	b.WriteString(`<div id="rg-media-uploader" class="upload-ui" data-rg-resumable-uploader="true" data-rg-upload-init="` + html.EscapeString(prefix+"/api/media/uploads") + `" hidden>`)
	fmt.Fprintf(&b, `<form method="post" action="%s" enctype="multipart/form-data">`, html.EscapeString(base))
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_mode" value="%s">`, html.EscapeString(csrfToken), mode)
	b.WriteString(`<p><strong>Drop files to upload</strong> or select files</p>`)
	b.WriteString(`<p><label class="screen-reader-text" for="media-file">Choose media file</label><input id="media-file" type="file" name="file" required> <label class="screen-reader-text" for="media-upload-alt">Alternative text</label><input id="media-upload-alt" type="text" name="alt_text" placeholder="Alt text"> <button type="submit" class="button button-primary">Upload</button></p>`)
	b.WriteString(`<div data-rg-upload-progress="true" aria-live="polite"></div></form></div>`)

	// Native WordPress .wp-filter toolbar (Grid/List View Switcher + Filters + Grid Bulk Select + Search)
	b.WriteString(`<div class="wp-filter" data-rg-media-toolbar="true"><div class="filter-items">`)
	gridCls, listCls := "view-grid", "view-list"
	gridAria, listAria := "", ""
	if mode == "grid" {
		gridCls += " current"
		gridAria = ` aria-current="page"`
	} else {
		listCls += " current"
		listAria = ` aria-current="page"`
	}
	listSwitchHref := buildMediaLibraryURL(base, q, map[string]string{"mode": "list", "page": "", "item": ""})
	gridSwitchHref := buildMediaLibraryURL(base, q, map[string]string{"mode": "grid", "page": "", "item": ""})
	fmt.Fprintf(&b, `<div class="view-switch"><a href="%s" class="%s" aria-label="List view"%s>%s</a><a href="%s" class="%s" aria-label="Grid view"%s>%s</a></div>`,
		html.EscapeString(listSwitchHref), listCls, listAria, wpMenuSVG("list"),
		html.EscapeString(gridSwitchHref), gridCls, gridAria, wpMenuSVG("grid"))

	fmt.Fprintf(&b, `<form method="get" action="%s" class="filter-items" data-rg-media-standard-filters="true"><input type="hidden" name="mode" value="%s">`, html.EscapeString(base), mode)
	b.WriteString(`<label for="attachment-filter" class="screen-reader-text">Filter by type</label><select id="attachment-filter" name="mime"><option value="">All media items</option>`)
	for _, mf := range [][2]string{
		{"image", "Images"},
		{"audio", "Audio"},
		{"video", "Video"},
		{"document", "Documents"},
		{"unattached", "Unattached"},
		{"mine", "Mine"},
	} {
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
	b.WriteString(`</select><button type="submit" id="post-query-submit" class="button">Filter</button></form>`)

	if mode == "grid" && canDelete {
		b.WriteString(`<button type="button" class="button media-button select-mode-toggle-button" data-rg-media-bulk-toggle="true" aria-pressed="false">Bulk select</button>`)
		fmt.Fprintf(&b, `<form id="rg-media-grid-bulk-form" method="post" action="%s/bulk-delete" class="rg-media-grid-bulk-bar" data-rg-media-bulk-bar="true" hidden>`, html.EscapeString(base))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><input type="hidden" name="force" value="true"><input type="hidden" name="return_mode" value="grid">`, html.EscapeString(csrfToken))
		b.WriteString(`<button type="button" class="button media-button select-mode-toggle-button" data-rg-media-bulk-cancel="true">Cancel</button> `)
		b.WriteString(`<button type="submit" class="button button-primary media-button delete-selected-button" data-rg-media-bulk-submit="true" data-rg-confirm="You are about to permanently delete the selected media items. Continue?" disabled>Delete permanently</button> `)
		b.WriteString(`<span class="rg-media-bulk-count" data-rg-media-bulk-count="true">0 selected</span>`)
		b.WriteString(`</form>`)
	}
	b.WriteString(`</div>`)

	fmt.Fprintf(&b, `<search><form method="get" action="%s" class="search-form"><input type="hidden" name="mode" value="%s">`, html.EscapeString(base), mode)
	if q.MIMEFilter != "" {
		fmt.Fprintf(&b, `<input type="hidden" name="mime" value="%s">`, html.EscapeString(q.MIMEFilter))
	}
	if q.Month != "" {
		fmt.Fprintf(&b, `<input type="hidden" name="month" value="%s">`, html.EscapeString(q.Month))
	}
	fmt.Fprintf(&b, `<label for="media-search-input" class="media-search-input-label">Search media</label> <input type="search" id="media-search-input" class="search" name="q" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"></form></search>`,
		html.EscapeString(q.Search))
	b.WriteString(`</div>`)
	b.WriteString(`<p id="rg-media-live-status" class="screen-reader-text" role="status"></p>`)

	if mode == "grid" {
		b.WriteString(`<div class="attachments-wrapper" data-rg-media-grid="true"><ul class="attachments">`)
		for _, m := range res.Items {
			selCls := "attachment"
			if selected != nil && selected.ID == m.ID {
				selCls += " selected details"
			}
			title := m.Title
			if title == "" {
				title = m.Filename
			}
			href := buildMediaLibraryURL(base, q, map[string]string{"mode": "grid", "item": m.ID})
			fmt.Fprintf(&b, `<li class="%s" data-media-id="%s">`, selCls, html.EscapeString(m.ID))
			if canDelete {
				fmt.Fprintf(&b, `<label class="rg-media-grid-check-wrap" data-rg-media-grid-check-wrap="true" hidden><input type="checkbox" class="rg-media-grid-check" form="rg-media-grid-bulk-form" name="ids" value="%s" aria-label="Select %s"><span class="rg-media-check-badge" aria-hidden="true">&#10003;</span></label>`,
					html.EscapeString(m.ID), html.EscapeString(title))
			}
			fmt.Fprintf(&b, `<a class="attachment-preview" href="%s" data-rg-media-tile-link="true">`, html.EscapeString(href))
			if strings.HasPrefix(m.MIMEType, "image/") {
				src := m.URL
				if m.ThumbURL != "" {
					src = m.ThumbURL
				}
				fmt.Fprintf(&b, `<img src="%s" alt="%s" loading="lazy">`, html.EscapeString(src), html.EscapeString(m.AltText))
			} else {
				fmt.Fprintf(&b, `<span class="rg-media-type-icon" aria-hidden="true">%s</span>`, wpMenuSVG("media"))
			}
			fmt.Fprintf(&b, `</a><div class="filename"><div>%s</div></div></li>`, html.EscapeString(title))
		}
		b.WriteString(`</ul></div>`)
		if len(res.Items) == 0 {
			b.WriteString(`<p class="no-media">No media items found.</p>`)
		} else {
			fmt.Fprintf(&b, `<p class="load-more-count">Showing %d of %d media items</p>`, len(res.Items), res.Total)
			if res.TotalPages > 1 {
				b.WriteString(`<div class="tablenav bottom"><div class="tablenav-left"></div>`)
				renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
					return buildMediaLibraryURL(base, q, map[string]string{"page": strconv.Itoa(pg)})
				})
				b.WriteString(`</div>`)
			}
		}
	} else {
		// Classic WordPress Media List Table (upload.php?mode=list) — zero nested <form> elements!
		b.WriteString(`<div class="tablenav top"><div class="tablenav-left">`)
		if canDelete {
			fmt.Fprintf(&b, `<form id="rg-media-bulk-form" method="post" action="%s/bulk-delete" class="actions bulkactions"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><input type="hidden" name="force" value="true"><input type="hidden" name="return_mode" value="list">`,
				html.EscapeString(base), html.EscapeString(csrfToken))
			b.WriteString(`<label for="bulk-action-selector-top" class="screen-reader-text">Select bulk action</label><select id="bulk-action-selector-top" name="action"><option value="">Bulk actions</option><option value="delete">Delete permanently</option></select><button type="submit" id="doaction" class="button action">Apply</button></form>`)
		}
		b.WriteString(`</div>`)
		renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
			return buildMediaLibraryURL(base, q, map[string]string{"page": strconv.Itoa(pg)})
		})
		b.WriteString(`</div>`)

		activeSort := strings.ToLower(strings.TrimSpace(q.SortField))
		if activeSort == "" {
			activeSort = "date"
		}
		writeMediaHeaders := func(isTfoot bool) {
			cbID := "cb-select-all-1"
			if isTfoot {
				cbID = "cb-select-all-2"
			}
			b.WriteString(`<tr>`)
			fmt.Fprintf(&b, `<td class="manage-column column-cb check-column"><input id="%s" type="checkbox" data-rg-select-all=".rg-media-check" aria-label="Select all media files"></td>`, cbID)

			writeSortable := func(colKey, label, extraCls string) {
				nextDir := "asc"
				ariaSort := ""
				stateCls := "sortable desc"
				isSorted := activeSort == colKey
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
				href := buildMediaLibraryURL(base, q, map[string]string{"sort": colKey, "dir": nextDir, "page": ""})
				fmt.Fprintf(&b, `<th scope="col" class="manage-column %s %s"%s><a href="%s"><span>%s</span><span class="sorting-indicators" aria-hidden="true"><span class="sorting-indicator asc">&#9650;</span><span class="sorting-indicator desc">&#9660;</span></span></a></th>`,
					extraCls, stateCls, ariaSort, html.EscapeString(href), label)
			}

			writeSortable("title", "File", "column-title column-primary")
			writeSortable("author", "Author", "column-author")
			b.WriteString(`<th scope="col" class="manage-column column-parent">Uploaded to</th>`)
			fmt.Fprintf(&b, `<th scope="col" class="manage-column column-comments num">%s<span class="screen-reader-text">Comments</span></th>`, wpMenuSVG("comments"))
			writeSortable("date", "Date", "column-date")
			b.WriteString(`</tr>`)
		}

		b.WriteString(`<table class="wp-list-table widefat fixed striped table-view-list media"><thead>`)
		writeMediaHeaders(false)
		b.WriteString(`</thead><tbody id="the-list">`)
		if len(res.Items) == 0 {
			b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="6">No media files found.</td></tr>`)
		}
		for _, m := range res.Items {
			title := m.Title
			if title == "" {
				title = m.Filename
			}
			detailsHref := buildMediaLibraryURL(base, q, map[string]string{"mode": "list", "item": m.ID})
			rowURLID := "rg-media-row-url-" + m.ID
			authorLabel := m.UploadedBy
			if ext.AuthorNames != nil && ext.AuthorNames[m.UploadedBy] != "" {
				authorLabel = ext.AuthorNames[m.UploadedBy]
			}
			if authorLabel == "" {
				authorLabel = "Ada Operator"
			}

			fmt.Fprintf(&b, `<tr id="post-%s">`, html.EscapeString(m.ID))
			fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-media-check" form="rg-media-bulk-form" name="ids" value="%s" aria-label="Select %s"></th>`,
				html.EscapeString(m.ID), html.EscapeString(title))

			// Column: File (Thumbnail + Title + Filename + Row Actions)
			b.WriteString(`<td class="title column-title has-row-actions column-primary" data-colname="File"><strong class="has-media-icon">`)
			fmt.Fprintf(&b, `<a class="row-title" href="%s"><span class="media-icon image-icon">`, html.EscapeString(detailsHref))
			if strings.HasPrefix(m.MIMEType, "image/") {
				src := m.URL
				if m.ThumbURL != "" {
					src = m.ThumbURL
				}
				fmt.Fprintf(&b, `<img src="%s" alt="" width="60" height="60" loading="lazy">`, html.EscapeString(src))
			} else {
				fmt.Fprintf(&b, `<span class="rg-media-list-svg" aria-hidden="true">%s</span>`, wpMenuSVG("media"))
			}
			fmt.Fprintf(&b, `</span>%s</a></strong>`, html.EscapeString(title))
			fmt.Fprintf(&b, `<p class="filename"><span class="screen-reader-text">File name: </span>%s <span class="description">(%s, %s)</span></p>`,
				html.EscapeString(m.Filename), html.EscapeString(m.MIMEType), html.EscapeString(formatHumanMediaBytes(m.SizeBytes)))

			fmt.Fprintf(&b, `<input type="hidden" id="%s" value="%s">`, html.EscapeString(rowURLID), html.EscapeString(m.URL))
			b.WriteString(`<div class="row-actions">`)
			fmt.Fprintf(&b, `<span class="edit"><a href="%s">Edit</a> | </span>`, html.EscapeString(detailsHref))
			if strings.HasPrefix(m.MIMEType, "image/png") || strings.HasPrefix(m.MIMEType, "image/jpeg") || strings.HasPrefix(m.MIMEType, "image/gif") {
				fmt.Fprintf(&b, `<span class="edit-image"><a href="%s/%s/image-editor">Edit Image</a> | </span>`, html.EscapeString(base), url.PathEscape(m.ID))
			}
			if canDelete {
				fmt.Fprintf(&b, `<span class="delete"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><input type="hidden" name="force" value="true"><input type="hidden" name="return_mode" value="list"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete %s permanently?">Delete Permanently</button></form> | </span>`,
					html.EscapeString(base), url.PathEscape(m.ID), html.EscapeString(csrfToken), html.EscapeString(m.Filename))
			}
			fmt.Fprintf(&b, `<span class="view"><a href="%s" target="_blank" rel="noopener">View</a> | </span>`, html.EscapeString(m.URL))
			fmt.Fprintf(&b, `<span class="copy"><button type="button" class="button-link copy-attachment-url" command="--copy" commandfor="%s" data-rg-copy-target="%s">Copy URL</button><span class="rg-copy-tip" role="status"></span> | </span>`,
				html.EscapeString(rowURLID), html.EscapeString(rowURLID))
			fmt.Fprintf(&b, `<span class="download"><a href="%s" download="%s">Download file</a></span>`,
				html.EscapeString(m.URL), html.EscapeString(m.Filename))
			b.WriteString(`</div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`)

			// Column: Author
			fmt.Fprintf(&b, `<td class="author column-author" data-colname="Author"><a href="%s">%s</a></td>`,
				html.EscapeString(buildMediaLibraryURL(base, q, map[string]string{"author": m.UploadedBy, "page": ""})), html.EscapeString(authorLabel))

			// Column: Uploaded to (Attach / Detach)
			b.WriteString(`<td class="parent column-parent" data-colname="Uploaded to">`)
			var refs []MediaUsageRef
			if ext.UsageRefsByMedia != nil {
				refs = ext.UsageRefsByMedia[m.ID]
			}
			if len(refs) > 0 {
				primary := refs[0]
				fmt.Fprintf(&b, `<strong><a href="%s/cms/%s/%s">%s</a></strong>`,
					html.EscapeString(prefix), url.PathEscape(primary.ContentType), url.PathEscape(primary.ContentID), html.EscapeString(primary.Title))
				if primary.UsageKind == "attached" {
					fmt.Fprintf(&b, `<div class="row-actions"><form method="post" action="%s/%s/detach" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_mode" value="list"><button type="submit" class="button-link">Detach</button></form></div>`,
						html.EscapeString(base), url.PathEscape(m.ID), html.EscapeString(csrfToken))
				}
			} else {
				b.WriteString(`(Unattached)`)
				if len(ext.AttachCandidates) > 0 {
					fmt.Fprintf(&b, `<br><button type="button" class="button-link hide-if-no-js" command="show-modal" commandfor="rg-media-attach-modal" data-rg-open-dialog="rg-media-attach-modal" data-rg-attach-media-id="%s" data-rg-attach-media-title="%s">Attach</button>`,
						html.EscapeString(m.ID), html.EscapeString(title))
				}
			}
			b.WriteString(`</td>`)

			// Column: Comments
			cmtCnt := 0
			if ext.CommentCounts != nil {
				cmtCnt = ext.CommentCounts[m.ID]
			}
			if cmtCnt > 0 {
				fmt.Fprintf(&b, `<td class="comments column-comments num" data-colname="Comments">%d</td>`, cmtCnt)
			} else {
				b.WriteString(`<td class="comments column-comments num" data-colname="Comments">&mdash;</td>`)
			}

			// Column: Date
			fmt.Fprintf(&b, `<td class="date column-date" data-colname="Date">%s</td></tr>`,
				html.EscapeString(m.CreatedAt.Format("2006/01/02")))
		}
		b.WriteString(`</tbody><tfoot>`)
		writeMediaHeaders(true)
		b.WriteString(`</tfoot></table>`)

		b.WriteString(`<div class="tablenav bottom"><div class="tablenav-left">`)
		if canDelete {
			b.WriteString(`<div class="actions bulkactions"><label for="bulk-action-selector-bottom" class="screen-reader-text">Select bulk action</label><select id="bulk-action-selector-bottom" form="rg-media-bulk-form" name="action2"><option value="">Bulk actions</option><option value="delete">Delete permanently</option></select><button type="submit" id="doaction2" form="rg-media-bulk-form" class="button action">Apply</button></div>`)
		}
		b.WriteString(`</div>`)
		renderTablenavPagination(&b, res.Total, res.Page, res.TotalPages, func(pg int) string {
			return buildMediaLibraryURL(base, q, map[string]string{"page": strconv.Itoa(pg)})
		})
		b.WriteString(`</div>`)

		// Attach-to-existing-content modal (<dialog closedby="any">)
		if len(ext.AttachCandidates) > 0 {
			b.WriteString(`<dialog id="rg-media-attach-modal" class="rg-wp-modal" closedby="any" aria-labelledby="rg-media-attach-title">`)
			b.WriteString(`<div class="rg-wp-modal-header"><h1 id="rg-media-attach-title">Attach to existing content</h1>`)
			b.WriteString(`<form method="dialog"><button type="submit" class="button-link rg-modal-close-btn" aria-label="Close attach dialog">&times;</button></form></div>`)
			fmt.Fprintf(&b, `<form method="post" action="%s/attach" class="rg-wp-modal-body"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_mode" value="list">`,
				html.EscapeString(base), html.EscapeString(csrfToken))
			b.WriteString(`<input type="hidden" id="rg-attach-media-id-input" name="media_id" value="">`)
			b.WriteString(`<p id="rg-attach-media-label" class="description">Choose a post or page to attach this media item to:</p>`)
			b.WriteString(`<fieldset class="rg-attach-candidates"><legend class="screen-reader-text">Select destination content item</legend>`)
			for idx, cand := range ext.AttachCandidates {
				chk := ""
				if idx == 0 {
					chk = " checked"
				}
				rid := "rg-attach-cand-" + strconv.Itoa(idx)
				fmt.Fprintf(&b, `<div class="rg-attach-row"><input type="radio" id="%s" name="content_id" value="%s"%s> <label for="%s"><strong>%s</strong> <span class="description">(%s &mdash; %s)</span></label></div>`,
					rid, html.EscapeString(cand.ID), chk, rid, html.EscapeString(cand.Title), html.EscapeString(cand.Type), html.EscapeString(cand.UpdatedAt.Format("2006/01/02")))
			}
			b.WriteString(`</fieldset>`)
			b.WriteString(`<div class="rg-wp-modal-footer"><button type="button" class="button" command="close" commandfor="rg-media-attach-modal" data-rg-close-dialog="rg-media-attach-modal">Cancel</button> <button type="submit" class="button button-primary">Select</button></div>`)
			b.WriteString(`</form></dialog>`)
		}
	}

	// Native WordPress Attachment Details Split Modal (<dialog id="rg-attachment-modal" closedby="any">) with Prev / Next Navigation
	if selected != nil {
		prevID, nextID := AdjacentMediaIDs(res.Items, selected.ID)
		closeHref := buildMediaLibraryURL(base, q, map[string]string{"item": ""})

		b.WriteString(`<dialog id="rg-attachment-modal" class="rg-media-modal" aria-labelledby="rg-attachment-modal-title" closedby="any" data-rg-auto-open="true" data-rg-close-href="` + html.EscapeString(closeHref) + `">`)
		b.WriteString(`<div class="media-modal-frame"><div class="media-frame-title"><h1 id="rg-attachment-modal-title">Attachment details</h1>`)
		b.WriteString(`<div class="edit-media-header">`)
		if prevID != "" {
			prevHref := buildMediaLibraryURL(base, q, map[string]string{"item": prevID})
			fmt.Fprintf(&b, `<a class="left dashicons" href="%s" data-rg-att-prev="true" aria-label="Edit previous media item">&#8249;</a>`, html.EscapeString(prevHref))
		} else {
			b.WriteString(`<span class="left dashicons disabled" aria-disabled="true" aria-label="No previous media item">&#8249;</span>`)
		}
		if nextID != "" {
			nextHref := buildMediaLibraryURL(base, q, map[string]string{"item": nextID})
			fmt.Fprintf(&b, `<a class="right dashicons" href="%s" data-rg-att-next="true" aria-label="Edit next media item">&#8250;</a>`, html.EscapeString(nextHref))
		} else {
			b.WriteString(`<span class="right dashicons disabled" aria-disabled="true" aria-label="No next media item">&#8250;</span>`)
		}
		fmt.Fprintf(&b, `<a class="media-modal-close" href="%s" aria-label="Close dialog">&times;</a></div></div>`, html.EscapeString(closeHref))

		b.WriteString(`<div class="attachment-media-view"><div class="thumbnail">`)
		if strings.HasPrefix(selected.MIMEType, "image/") {
			fmt.Fprintf(&b, `<img class="details-image" src="%s?v=%d" alt="%s">`, html.EscapeString(selected.URL), max(1, selected.Version), html.EscapeString(selected.AltText))
			if strings.HasPrefix(selected.MIMEType, "image/png") || strings.HasPrefix(selected.MIMEType, "image/jpeg") || strings.HasPrefix(selected.MIMEType, "image/gif") {
				fmt.Fprintf(&b, `<p class="rg-edit-image-btn-row"><a class="button edit-attachment" href="%s/%s/image-editor">Edit Image</a></p>`,
					html.EscapeString(base), url.PathEscape(selected.ID))
			}
		} else {
			fmt.Fprintf(&b, `<div class="rg-non-image-preview"><span aria-hidden="true">%s</span><p><code>%s</code></p></div>`, wpMenuSVG("media"), html.EscapeString(selected.Filename))
		}
		b.WriteString(`</div><div class="attachment-info"><div class="details">`)
		fmt.Fprintf(&b, `<div><strong>Uploaded on:</strong> %s</div><div><strong>Uploaded by:</strong> %s</div><div><strong>File name:</strong> %s</div><div><strong>File type:</strong> %s</div><div><strong>File size:</strong> %s (%d bytes)</div>`,
			html.EscapeString(selected.CreatedAt.Format("January 2, 2006")),
			html.EscapeString(selected.UploadedBy),
			html.EscapeString(selected.Filename),
			html.EscapeString(selected.MIMEType),
			html.EscapeString(formatHumanMediaBytes(selected.SizeBytes)),
			selected.SizeBytes)
		if selected.Width > 0 && selected.Height > 0 {
			fmt.Fprintf(&b, `<div><strong>Dimensions:</strong> %d by %d pixels</div>`, selected.Width, selected.Height)
		}
		fmt.Fprintf(&b, `<div class="rg-storage-badges"><strong>Storage:</strong> %s</div>`, v9MediaBadges(*selected))
		fmt.Fprintf(&b, `<div><a href="%s/media-folders?item=%s">Storage, versions, focal point &amp; signed links &rarr;</a></div>`, html.EscapeString(prefix), url.QueryEscape(selected.ID))
		b.WriteString(`</div>`)

		fmt.Fprintf(&b, `<form method="post" action="%s/%s/edit" data-rg-acf-form-scope="true"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="return_mode" value="%s">`,
			html.EscapeString(base), url.PathEscape(selected.ID), html.EscapeString(csrfToken), mode)
		titleVal := selected.Title
		if titleVal == "" {
			titleVal = selected.Filename
		}
		fmt.Fprintf(&b, `<div class="setting"><label for="att-alt">Alternative Text</label><textarea id="att-alt" name="alt_text" rows="2">%s</textarea></div>`, html.EscapeString(selected.AltText))
		fmt.Fprintf(&b, `<p class="description"><a href="https://www.w3.org/WAI/tutorials/images/decision-tree/" target="_blank" rel="noopener">Learn how to describe the purpose of the image</a>. Leave empty if the image is purely decorative.</p>`)
		fmt.Fprintf(&b, `<div class="setting"><label for="att-title">Title</label><input id="att-title" type="text" name="title" value="%s"></div>`, html.EscapeString(titleVal))
		fmt.Fprintf(&b, `<div class="setting"><label for="att-cap">Caption</label><textarea id="att-cap" name="caption" rows="2">%s</textarea></div>`, html.EscapeString(selected.Caption))
		fmt.Fprintf(&b, `<div class="setting"><label for="att-desc">Description</label><textarea id="att-desc" name="description" rows="2">%s</textarea></div>`, html.EscapeString(selected.Description))
		if metaBoxesHTML != "" {
			b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
			b.WriteString(metaBoxesHTML)
			b.WriteString(`</div>`)
		}
		fmt.Fprintf(&b, `<div class="setting"><label for="rg-media-url">File URL:</label><div><input id="rg-media-url" type="text" readonly value="%s"><p class="copy-to-clipboard-container"><button type="button" class="button button-small copy-attachment-url" command="--copy" commandfor="rg-media-url" data-rg-copy-target="rg-media-url">Copy URL to clipboard</button><span class="rg-copy-tip" role="status"></span> <button type="submit" class="button button-small button-primary">Save</button></p></div></div></form>`,
			html.EscapeString(selected.URL))

		b.WriteString(`<div class="actions">`)
		fmt.Fprintf(&b, `<a href="%s" target="_blank" rel="noopener">View media file</a>`, html.EscapeString(selected.URL))
		fmt.Fprintf(&b, ` | <a href="%s" download="%s">Download file</a>`, html.EscapeString(selected.URL), html.EscapeString(selected.Filename))
		if len(selectedRefs) > 0 {
			fmt.Fprintf(&b, ` | Used in %d item(s)`, len(selectedRefs))
		}
		if canDelete {
			fmt.Fprintf(&b, ` | <form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true"><input type="hidden" name="force" value="true"><input type="hidden" name="return_mode" value="%s"><button type="submit" class="button-link button-link-delete" data-rg-confirm="Delete %s permanently?">Delete permanently</button></form>`,
				html.EscapeString(base), url.PathEscape(selected.ID), html.EscapeString(csrfToken), mode, html.EscapeString(selected.Filename))
		}
		b.WriteString(`</div></div></div></div></dialog>`)
	}
	return b.String()
}

func renderUsersListV16Body(
	prefix string,
	users []UserAccount,
	roleCounts map[string]int,
	roles []RoleSpec,
	postCounts map[string]int,
	roleFilter, search string,
	currentUserID string,
	canCreate, canDelete, canPromote bool,
	csrfToken string,
) string {
	base := prefix + "/users"
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Users</h1> `)
	if canCreate {
		fmt.Fprintf(&b, `<a class="page-title-action" href="%s/new">Add New User</a>`, html.EscapeString(base))
	}
	b.WriteString(`<hr class="wp-header-end">`)

	// Role filter tabs (.subsubsub)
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
		fmt.Fprintf(&b, `<a href="%s?role=%s"%s>%s <span class="count">(%d)</span></a>`,
			html.EscapeString(base), url.QueryEscape(r.Slug), cls, html.EscapeString(r.Title), cnt)
	}
	b.WriteString(`</li></ul>`)

	// Search Users
	fmt.Fprintf(&b, `<search><form method="get" action="%s"><p class="search-box"><label class="screen-reader-text" for="user-search-input">Search Users:</label><input type="search" id="user-search-input" name="q" value="%s" autocorrect="off" autocapitalize="none" spellcheck="false"><button type="submit" id="search-submit" class="button">Search Users</button></p></form></search>`,
		html.EscapeString(base), html.EscapeString(search))

	// Top .tablenav (Bulk Actions: Delete + Change role to...)
	b.WriteString(`<div class="tablenav top"><div class="tablenav-left">`)
	fmt.Fprintf(&b, `<form id="rg-users-bulk-form" method="post" action="%s/bulk" class="rg-users-bulk-bar"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(base), html.EscapeString(csrfToken))
	b.WriteString(`<div class="actions bulkactions"><label for="bulk-action-selector-top" class="screen-reader-text">Select bulk action</label><select name="action" id="bulk-action-selector-top"><option value="">Bulk actions</option>`)
	if canDelete {
		b.WriteString(`<option value="delete">Delete</option>`)
	}
	b.WriteString(`</select><button type="submit" id="doaction" name="doaction" value="1" class="button action">Apply</button></div>`)
	if canPromote {
		b.WriteString(`<div class="actions"><label class="screen-reader-text" for="new_role">Change role to&hellip;</label><select name="new_role" id="new_role"><option value="">Change role to&hellip;</option>`)
		for _, r := range roles {
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(r.Slug), html.EscapeString(r.Title))
		}
		b.WriteString(`</select><button type="submit" name="changeit" id="changeit" value="1" class="button">Change</button></div>`)
	}
	b.WriteString(`</form></div>`)
	fmt.Fprintf(&b, `<div class="tablenav-pages one-page"><span class="displaying-num">%d items</span></div></div>`, len(users))

	roleTitleBySlug := make(map[string]string, len(roles))
	for _, r := range roles {
		roleTitleBySlug[r.Slug] = r.Title
	}

	b.WriteString(`<table class="wp-list-table widefat fixed striped table-view-list users"><thead><tr><td class="manage-column column-cb check-column"><input id="cb-select-all-1" type="checkbox" data-rg-select-all=".rg-user-check" aria-label="Select all users"></td><th scope="col" class="manage-column column-username column-primary">Username</th><th scope="col" class="manage-column column-name">Name</th><th scope="col" class="manage-column column-email">Email</th><th scope="col" class="manage-column column-role">Role</th><th scope="col" class="manage-column column-posts num">Posts</th></tr></thead><tbody id="the-list">`)
	if len(users) == 0 {
		b.WriteString(`<tr class="no-items"><td class="colspanchange" colspan="6">No users found.</td></tr>`)
	}
	for _, u := range users {
		editHref := base + "/" + url.PathEscape(u.ID)
		if u.ID == currentUserID {
			editHref = prefix + "/profile"
		}
		disp := u.DisplayName
		if disp == "" {
			disp = "&mdash;"
		} else {
			disp = html.EscapeString(disp)
		}
		var roleLabels []string
		for _, rs := range u.Roles {
			if rt, ok := roleTitleBySlug[rs]; ok && rt != "" {
				roleLabels = append(roleLabels, rt)
			} else {
				roleLabels = append(roleLabels, rs)
			}
		}

		fmt.Fprintf(&b, `<tr id="user-%s">`, html.EscapeString(u.ID))
		fmt.Fprintf(&b, `<th scope="row" class="check-column"><input type="checkbox" class="rg-user-check" form="rg-users-bulk-form" name="users" value="%s" aria-label="Select %s"></th>`,
			html.EscapeString(u.ID), html.EscapeString(u.Username))
		fmt.Fprintf(&b, `<td class="username column-username has-row-actions column-primary" data-colname="Username">%s <strong><a class="row-title" href="%s">%s</a></strong>`,
			wpMenuSVG("avatar"), html.EscapeString(editHref), html.EscapeString(u.Username))
		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span class="edit"><a href="%s">Edit</a></span>`, html.EscapeString(editHref))
		if canDelete && u.ID != currentUserID {
			fmt.Fprintf(&b, ` | <span class="delete"><a class="submitdelete button-link-delete" href="%s/%s/delete">Delete</a></span>`,
				html.EscapeString(base), url.PathEscape(u.ID))
		}
		fmt.Fprintf(&b, ` | <span class="view"><a href="%s/cms/post?author=%s">View posts</a></span>`,
			html.EscapeString(prefix), url.QueryEscape(u.ID))
		b.WriteString(`</div><button type="button" class="toggle-row"><span class="screen-reader-text">Show more details</span></button></td>`)
		fmt.Fprintf(&b, `<td class="name column-name" data-colname="Name">%s</td>`, disp)
		fmt.Fprintf(&b, `<td class="email column-email" data-colname="Email"><a href="mailto:%s">%s</a></td>`, html.EscapeString(u.Email), html.EscapeString(u.Email))
		fmt.Fprintf(&b, `<td class="role column-role" data-colname="Role">%s</td>`, html.EscapeString(strings.Join(roleLabels, ", ")))
		fmt.Fprintf(&b, `<td class="posts column-posts num" data-colname="Posts"><a href="%s/cms/post?author=%s">%d</a></td></tr>`,
			html.EscapeString(prefix), url.QueryEscape(u.ID), postCounts[u.ID])
	}
	b.WriteString(`</tbody><tfoot><tr><td class="manage-column column-cb check-column"><input id="cb-select-all-2" type="checkbox" data-rg-select-all=".rg-user-check" aria-label="Select all users"></td><th scope="col" class="manage-column column-username column-primary">Username</th><th scope="col" class="manage-column column-name">Name</th><th scope="col" class="manage-column column-email">Email</th><th scope="col" class="manage-column column-role">Role</th><th scope="col" class="manage-column column-posts num">Posts</th></tr></tfoot></table>`)

	// Bottom .tablenav
	b.WriteString(`<div class="tablenav bottom"><div class="tablenav-left"><div class="rg-users-bulk-bar">`)
	b.WriteString(`<div class="actions bulkactions"><label for="bulk-action-selector-bottom" class="screen-reader-text">Select bulk action</label><select name="action2" id="bulk-action-selector-bottom" form="rg-users-bulk-form"><option value="">Bulk actions</option>`)
	if canDelete {
		b.WriteString(`<option value="delete">Delete</option>`)
	}
	b.WriteString(`</select><button type="submit" id="doaction2" name="doaction2" value="1" form="rg-users-bulk-form" class="button action">Apply</button></div>`)
	if canPromote {
		b.WriteString(`<div class="actions"><label class="screen-reader-text" for="new_role2">Change role to&hellip;</label><select name="new_role2" id="new_role2" form="rg-users-bulk-form"><option value="">Change role to&hellip;</option>`)
		for _, r := range roles {
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(r.Slug), html.EscapeString(r.Title))
		}
		b.WriteString(`</select><button type="submit" name="changeit2" id="changeit2" value="1" form="rg-users-bulk-form" class="button">Change</button></div>`)
	}
	fmt.Fprintf(&b, `</div></div><div class="tablenav-pages one-page"><span class="displaying-num">%d items</span></div></div>`, len(users))

	return b.String()
}

func renderUsersDeleteConfirmV16Body(
	prefix string,
	victims []UserAccount,
	allUsers []UserAccount,
	ownedCounts map[string]int,
	skippedSelf bool,
	csrfToken string,
) string {
	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Delete Users</h1><hr class="wp-header-end">`)

	if skippedSelf {
		b.WriteString(`<div class="notice notice-warning"><p>The currently logged-in user was excluded from deletion because you cannot delete your own active account.</p></div>`)
	}

	victimSet := make(map[string]bool, len(victims))
	totalOwned := 0
	for _, v := range victims {
		victimSet[v.ID] = true
		totalOwned += ownedCounts[v.ID]
	}

	var eligibleTargets []UserAccount
	for _, u := range allUsers {
		if !victimSet[u.ID] {
			eligibleTargets = append(eligibleTargets, u)
		}
	}

	actionURL := prefix + "/users/delete"
	if len(victims) == 1 {
		actionURL = fmt.Sprintf("%s/users/%s/delete", prefix, url.PathEscape(victims[0].ID))
		b.WriteString(`<p>You have specified this user for deletion:</p>`)
	} else {
		b.WriteString(`<p>You have specified these users for deletion:</p>`)
	}

	fmt.Fprintf(&b, `<form method="post" action="%s" id="updateusers" data-rg-user-delete-form="true"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="confirm" value="true">`,
		html.EscapeString(actionURL), html.EscapeString(csrfToken))

	b.WriteString(`<ul class="rg-delete-users-list">`)
	for _, v := range victims {
		cnt := ownedCounts[v.ID]
		disp := v.DisplayName
		if disp == "" {
			disp = v.Username
		}
		fmt.Fprintf(&b, `<li><input type="hidden" name="users" value="%s">ID #%s: <strong>%s</strong> (%s &mdash; %s) &mdash; %d content item(s)</li>`,
			html.EscapeString(v.ID), html.EscapeString(v.ID), html.EscapeString(v.Username), html.EscapeString(disp), html.EscapeString(v.Email), cnt)
	}
	b.WriteString(`</ul>`)

	if totalOwned > 0 {
		legendText := "What should be done with content owned by this user?"
		if len(victims) > 1 {
			legendText = "What should be done with content owned by these users?"
		}
		fmt.Fprintf(&b, `<fieldset class="rg-user-delete-options"><legend>%s</legend><ul class="rg-user-delete-radios">`, legendText)
		if len(eligibleTargets) > 0 {
			b.WriteString(`<li><input type="radio" id="delete_option0" name="delete_option" value="delete"> <label for="delete_option0">Delete all content.</label></li>`)
			b.WriteString(`<li><input type="radio" id="delete_option1" name="delete_option" value="reassign" checked> <label for="delete_option1">Attribute all content to:</label> `)
			b.WriteString(`<label class="screen-reader-text" for="reassign_user">User to attribute all content to</label><select id="reassign_user" name="reassign_to" data-rg-reassign-select="true">`)
			for _, u := range eligibleTargets {
				disp := u.DisplayName
				if disp == "" {
					disp = u.Username
				}
				fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`, html.EscapeString(u.ID), html.EscapeString(disp), html.EscapeString(u.Username))
			}
			b.WriteString(`</select></li>`)
		} else {
			b.WriteString(`<li><input type="radio" id="delete_option0" name="delete_option" value="delete" checked> <label for="delete_option0">Delete all content.</label></li>`)
		}
		b.WriteString(`</ul></fieldset>`)
	} else {
		b.WriteString(`<input type="hidden" name="delete_option" value="delete">`)
	}

	disabledAttr := ""
	if len(victims) == 0 {
		disabledAttr = " disabled"
	}
	fmt.Fprintf(&b, `<p class="submit"><button type="submit" id="submit" class="button button-primary"%s>Confirm Deletion</button> <a class="button" href="%s/users">Cancel</a></p></form>`,
		disabledAttr, html.EscapeString(prefix))
	return b.String()
}
