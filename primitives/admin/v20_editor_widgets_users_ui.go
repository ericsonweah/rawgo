package admin

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ============================================================================
// 1. Post Editor Permalink Slug Bar, Custom Fields & Classic Publish Box (post.php)
// ============================================================================

func renderPermalinkSlugBarV20HTML(basePrefix, slugSample, publicViewHref, sing string, isPublished bool) string {
	var b strings.Builder
	b.WriteString(`<div id="edit-slug-box" class="rg-permalink-bar" data-rg-permalink-bar="true">`)
	b.WriteString(`<strong>Permalink:</strong> `)
	fmt.Fprintf(&b, `<span id="sample-permalink"><code>%s</code><span id="editable-post-name" data-rg-slug-display="true">%s</span><code>/</code></span> `,
		html.EscapeString(basePrefix), html.EscapeString(slugSample))
	b.WriteString(`<span id="edit-slug-buttons"><button type="button" class="edit-slug button button-small" data-rg-slug-edit-btn="true" aria-expanded="false" aria-controls="rg-inline-slug-editor">Edit</button></span>`)
	fmt.Fprintf(&b, `<span id="rg-inline-slug-editor" class="rg-inline-slug-editor" hidden><label class="screen-reader-text" for="rg-inline-slug-input">URL Slug</label><input type="text" id="rg-inline-slug-input" class="regular-text code" value="%s" spellcheck="false" autocapitalize="none" autocorrect="off"> <button type="button" class="save button button-small" data-rg-slug-ok-btn="true">OK</button> <button type="button" class="cancel button-link" data-rg-slug-cancel-btn="true">Cancel</button></span>`,
		html.EscapeString(slugSample))
	if isPublished && publicViewHref != "" {
		fmt.Fprintf(&b, ` <span id="view-post-btn"><a class="button button-small" href="%s" target="_blank" rel="noopener">View %s</a></span>`,
			html.EscapeString(publicViewHref), html.EscapeString(sing))
	}
	b.WriteString(`</div>`)
	return b.String()
}

func renderPostCustomFieldsMetaBoxV20HTML(ct ContentTypeSpec, groups []FieldGroupSpec, reservedKeys map[string]bool, fields Record, formAttr string) string {
	pairs := ExtractAdHocCustomFields(ct, groups, reservedKeys, fields)
	fAttr := ""
	if formAttr != "" {
		fAttr = fmt.Sprintf(` form="%s"`, html.EscapeString(formAttr))
	}

	var b strings.Builder
	b.WriteString(`<div id="postcustom" class="postbox">`)
	b.WriteString(renderPostboxHeader("Custom Fields"))
	b.WriteString(`<div class="inside" id="postcustomstuff">`)

	if len(pairs) > 0 {
		b.WriteString(`<table id="list-table" class="widefat striped rg-postcustom-table"><caption class="screen-reader-text">Existing custom fields</caption><thead><tr><th class="left" scope="col">Name</th><th scope="col">Value</th><th scope="col">Remove</th></tr></thead><tbody id="the-list-meta">`)
		for idx, kv := range pairs {
			kID := fmt.Sprintf("meta-key-%d", idx)
			vID := fmt.Sprintf("meta-val-%d", idx)
			dID := fmt.Sprintf("meta-del-%d", idx)
			b.WriteString(`<tr><td class="left">`)
			fmt.Fprintf(&b, `<label class="screen-reader-text" for="%s">Key</label><input id="%s" type="text" name="custom_meta_key" value="%s" class="widefat code" spellcheck="false"%s>`,
				kID, kID, html.EscapeString(kv[0]), fAttr)
			b.WriteString(`</td><td>`)
			fmt.Fprintf(&b, `<label class="screen-reader-text" for="%s">Value</label><textarea id="%s" name="custom_meta_value" rows="2" class="widefat"%s>%s</textarea>`,
				vID, vID, fAttr, html.EscapeString(kv[1]))
			b.WriteString(`</td><td class="rg-postcustom-del-cell">`)
			fmt.Fprintf(&b, `<label for="%s"><input id="%s" type="checkbox" name="custom_meta_delete" value="%s"%s> Delete</label>`,
				dID, dID, html.EscapeString(kv[0]), fAttr)
			b.WriteString(`</td></tr>`)
		}
		b.WriteString(`</tbody></table>`)
	}

	b.WriteString(`<p><strong>Add New Custom Field:</strong></p>`)
	b.WriteString(`<table id="newmeta" class="widefat rg-postcustom-new-table" role="presentation"><thead><tr><th class="left"><label for="metakeyinput">Name</label></th><th><label for="metavalue">Value</label></th></tr></thead><tbody><tr><td id="newmetaleft" class="left">`)
	fmt.Fprintf(&b, `<input type="text" id="metakeyinput" name="new_meta_key" value="" class="widefat code" placeholder="e.g. subtitle or canonical_note" spellcheck="false" autocapitalize="none" autocorrect="off"%s>`, fAttr)
	b.WriteString(`</td><td>`)
	fmt.Fprintf(&b, `<textarea id="metavalue" name="new_meta_value" rows="2" cols="25" class="widefat" placeholder="Custom metadata value&#8230;"%s></textarea>`, fAttr)
	b.WriteString(`</td></tr></tbody></table>`)
	b.WriteString(`<p class="description">Custom fields can be used to add extra metadata to a post that you can use in your theme templates and headless APIs.</p>`)
	b.WriteString(`</div></div>`)
	return b.String()
}

func editorVisibilitySummaryLabel(item ContentItem, isPost bool) string {
	switch item.Visibility {
	case "private":
		return "Private"
	case "password":
		return "Password protected"
	default:
		if isPost && item.Sticky {
			return "Public, Sticky"
		}
		return "Public"
	}
}

func renderClassicEditorV20Body(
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
	isBoxHidden := func(boxID, hideKey string) bool {
		if ext.HiddenMetaBoxes != nil && ext.HiddenMetaBoxes[boxID] {
			return true
		}
		if hideKey != "" && ext.HideOnScreen != nil && ext.HideOnScreen[hideKey] {
			return true
		}
		return false
	}

	var b strings.Builder
	if isCreate {
		fmt.Fprintf(&b, `<h1 class="wp-heading-inline">Add New %s</h1>`, html.EscapeString(sing))
	} else {
		fmt.Fprintf(&b, `<h1 class="wp-heading-inline">Edit %s</h1> `, html.EscapeString(sing))
		fmt.Fprintf(&b, `<a class="page-title-action" href="%s/new">Add New %s</a> `, html.EscapeString(cmsBase), html.EscapeString(sing))
	}
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s">Switch to Block Editor</a>`, html.EscapeString(blockHref))
	b.WriteString(`<hr class="wp-header-end">`)

	if ext.LockHeldByOther && ext.ActiveLock != nil && !isCreate && item.ID != "" {
		fmt.Fprintf(&b, `<div class="notice notice-warning rg-post-locked-banner" role="status" data-rg-lock-banner="true"><p><strong>%s</strong> is currently editing this %s.</p><form method="post" action="%s/%s/take-over" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button button-primary button-small">Take Over</button></form></div>`,
			html.EscapeString(ext.ActiveLock.UserName), html.EscapeString(strings.ToLower(sing)), html.EscapeString(cmsBase), url.PathEscape(item.ID), html.EscapeString(csrfToken))
	}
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
		fmt.Fprintf(&b, `There is an <strong>autosave</strong> of this %s that is more recent than the version below (%s). %s`,
			html.EscapeString(strings.ToLower(sing)), html.EscapeString(ext.Autosave.UpdatedAt.Format(time.RFC3339)), viewDiffLink)
		fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button button-small button-primary">Restore Autosave</button></form> `,
			html.EscapeString(restoreAction), html.EscapeString(csrfToken))
		fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button button-small">Dismiss</button></form>`,
			html.EscapeString(discardAction), html.EscapeString(csrfToken))
		b.WriteString(`</p></div>`)
	}

	lockAttrs := ""
	if !isCreate && item.ID != "" {
		lockAttrs = fmt.Sprintf(` data-rg-lock-type="%s" data-rg-lock-id="%s"`, html.EscapeString(ct.Slug), html.EscapeString(item.ID))
	}
	fmt.Fprintf(&b, `<form id="post" method="post" action="%s"%s>`, html.EscapeString(actionURL), lockAttrs)
	fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="base_revision" value="%d">`,
		html.EscapeString(csrfToken), item.CurrentRevision)
	fmt.Fprintf(&b, `<input type="hidden" id="rg-featured-media-input" name="featured_media_id" value="%s">`, html.EscapeString(item.FeaturedMediaID))

	b.WriteString(`<div id="poststuff"><div id="post-body" class="metabox-holder columns-2"><div id="post-body-content">`)
	b.WriteString(`<div id="titlediv"><div id="titlewrap"><label class="screen-reader-text" for="title">Add title</label>`)
	fmt.Fprintf(&b, `<input type="text" name="title" size="30" value="%s" id="title" autocomplete="off" placeholder="Add title" required></div>`, html.EscapeString(item.Title))

	// Instant Permalink Slug Bar (#edit-slug-box) right below Title
	b.WriteString(`<div class="inside">`)
	b.WriteString(renderPermalinkSlugBarV20HTML(ext.PermalinkBase, ext.PermalinkSlug, ext.DirectPreviewURL, sing, !isCreate && item.Status == StatusPublished))
	if isBoxHidden("slugdiv", "slug") {
		fmt.Fprintf(&b, `<input type="hidden" id="post_name" name="slug" value="%s" data-rg-slug-field="true">`, html.EscapeString(item.Slug))
	}
	b.WriteString(`</div></div>`)

	if !isBoxHidden("", "the_content") {
		b.WriteString(`<div id="postdivrich" class="postarea"><div class="wp-editor-tools"><button type="button" class="button" data-rg-open-media-picker="rg-featured-picker-dialog">Add Media</button></div>`)
		b.WriteString(`<div class="quicktags-toolbar"><button type="button" class="button button-small">b</button><button type="button" class="button button-small">i</button><button type="button" class="button button-small">link</button><button type="button" class="button button-small">b-quote</button><button type="button" class="button button-small">code</button><button type="button" class="button button-small">ul</button><button type="button" class="button button-small">ol</button></div>`)
		fmt.Fprintf(&b, `<label class="screen-reader-text" for="content">Content blocks JSON</label><textarea class="wp-editor-area" rows="16" name="blocks_json" id="content">%s</textarea></div>`,
			html.EscapeString(blocksJSON))
	} else {
		fmt.Fprintf(&b, `<textarea name="blocks_json" hidden>%s</textarea>`, html.EscapeString(blocksJSON))
	}

	if len(ext.FieldGroups) > 0 {
		b.WriteString(renderACFFieldGroupsForPositionHTML(ext.FieldGroups, "acf_after_title", item.Fields, verr, ext.Principal, media, terms, ext.AllContent, ext.Authors, ""))
	}

	// Normal column meta boxes toggled via Screen Options
	if ct.SupportsExcerpt && !isBoxHidden("postexcerpt", "excerpt") {
		b.WriteString(`<div id="postexcerpt" class="postbox">`)
		b.WriteString(renderPostboxHeader("Excerpt"))
		fmt.Fprintf(&b, `<div class="inside"><label class="screen-reader-text" for="excerpt">Excerpt</label><textarea id="excerpt" name="excerpt" rows="3" class="widefat">%s</textarea><p class="description">Excerpts are optional hand-crafted summaries of your content.</p></div></div>`,
			html.EscapeString(item.Excerpt))
	}

	if len(ext.FieldGroups) > 0 {
		b.WriteString(renderACFFieldGroupsForPositionHTML(ext.FieldGroups, "normal", item.Fields, verr, ext.Principal, media, terms, ext.AllContent, ext.Authors, ""))
	}
	if ext.NormalMetaBoxesHTML != "" {
		b.WriteString(ext.NormalMetaBoxesHTML)
	}
	if ext.AdvancedMetaBoxesHTML != "" {
		b.WriteString(ext.AdvancedMetaBoxesHTML)
	}

	// Custom Fields (`postcustom`)
	if !isBoxHidden("postcustom", "custom_fields") {
		b.WriteString(renderPostCustomFieldsMetaBoxV20HTML(ct, ext.FieldGroups, ext.ReservedFieldKeys, item.Fields, ""))
	}

	// Discussion (`commentstatusdiv`)
	if !isBoxHidden("commentstatusdiv", "discussion") {
		cmtChk := ""
		if item.CommentStatus != "closed" {
			cmtChk = " checked"
		}
		pingChk := ""
		if ItemPingStatus(item, "open") != "closed" {
			pingChk = " checked"
		}
		b.WriteString(`<div id="commentstatusdiv" class="postbox">`)
		b.WriteString(renderPostboxHeader("Discussion"))
		b.WriteString(`<div class="inside"><fieldset><legend class="screen-reader-text"><span>Discussion settings</span></legend>`)
		b.WriteString(`<input type="hidden" name="comment_status" value="closed">`)
		fmt.Fprintf(&b, `<label for="comment_status"><input name="comment_status" type="checkbox" id="comment_status" value="open"%s> Allow comments</label>`, cmtChk)
		if ct.Slug == "post" {
			b.WriteString(`<br><input type="hidden" name="ping_status" value="closed">`)
			fmt.Fprintf(&b, `<label for="ping_status"><input name="ping_status" type="checkbox" id="ping_status" value="open"%s> Allow trackbacks and pingbacks on this page</label>`, pingChk)
		}
		b.WriteString(`</fieldset></div></div>`)
	}

	// Slug (`slugdiv`)
	if !isBoxHidden("slugdiv", "slug") {
		b.WriteString(`<div id="slugdiv" class="postbox">`)
		b.WriteString(renderPostboxHeader("Slug"))
		fmt.Fprintf(&b, `<div class="inside"><label class="screen-reader-text" for="post_name">Slug</label><input name="slug" type="text" id="post_name" value="%s" class="regular-text code" data-rg-slug-field="true" spellcheck="false" autocapitalize="none" autocorrect="off"></div></div>`,
			html.EscapeString(item.Slug))
	}

	// Author (`authordiv`)
	if ext.CanEditOthers && len(ext.Authors) > 0 && !isBoxHidden("authordiv", "author") {
		b.WriteString(`<div id="authordiv" class="postbox">`)
		b.WriteString(renderPostboxHeader("Author"))
		b.WriteString(`<div class="inside"><label class="screen-reader-text" for="post_author_override">Author</label><select name="author_id" id="post_author_override">`)
		for _, u := range ext.Authors {
			sel := ""
			if u.ID == item.AuthorID {
				sel = " selected"
			}
			lbl := firstNonEmpty(u.DisplayName, u.Username)
			fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(u.ID), sel, html.EscapeString(lbl), html.EscapeString(u.Username))
		}
		b.WriteString(`</select></div></div>`)
	}

	// Revisions (`revisionsdiv`)
	if !isCreate && len(revs) > 0 && !isBoxHidden("revisionsdiv", "revisions") {
		b.WriteString(`<div id="revisionsdiv" class="postbox">`)
		b.WriteString(renderPostboxHeader(fmt.Sprintf("Revisions (%d)", len(revs))))
		b.WriteString(`<div class="inside"><ul class="post-revisions">`)
		for i := len(revs) - 1; i >= 0; i-- {
			rv := revs[i]
			fmt.Fprintf(&b, `<li><a href="%s/revisions?to=%d">Revision v%d &mdash; %s (%s)</a></li>`,
				html.EscapeString(actionURL), rv.Revision, rv.Revision, html.EscapeString(rv.CreatedAt.UTC().Format("Jan 2, 2006 @ 15:04")), html.EscapeString(string(rv.Status)))
		}
		b.WriteString(`</ul></div></div>`)
	}

	b.WriteString(`</div>`) // #post-body-content

	// Right Sidebar Column (#postbox-container-1)
	b.WriteString(`<div id="postbox-container-1" class="postbox-container">`)

	// 1. Sticky Publish Box (`#submitdiv`)
	curStatus := string(item.Status)
	if curStatus == "" {
		curStatus = string(StatusDraft)
	}
	vis := item.Visibility
	if vis == "" {
		vis = "public"
	}
	visSummary := editorVisibilitySummaryLabel(item, ct.Slug == "post")
	pubSummary := "immediately"
	pubAtVal := ""
	if item.PublishAt != nil {
		pubAtVal = item.PublishAt.UTC().Format("2006-01-02T15:04")
		pubSummary = item.PublishAt.UTC().Format("Jan 2, 2006 @ 15:04")
	}

	b.WriteString(`<div id="submitdiv" class="postbox">`)
	b.WriteString(renderPostboxHeader("Publish"))
	b.WriteString(`<div class="inside"><div class="submitbox" id="submitpost">`)
	b.WriteString(`<div id="minor-publishing"><div id="minor-publishing-actions">`)
	b.WriteString(`<div id="save-action"><button type="submit" name="_intent" value="draft" id="save-post" class="button">Save Draft</button></div>`)
	if ext.DirectPreviewURL != "" {
		fmt.Fprintf(&b, `<div id="preview-action"><a class="preview button" href="%s" target="_blank" rel="noopener">Preview</a></div>`, html.EscapeString(ext.DirectPreviewURL))
	}
	b.WriteString(`</div><div id="misc-publishing-actions">`)

	// Status Row
	fmt.Fprintf(&b, `<div class="misc-pub-section misc-pub-post-status">Status: <strong id="post-status-display">%s</strong> `, html.EscapeString(curStatus))
	b.WriteString(`<details class="rg-misc-pub-disclosure"><summary class="button-link">Edit</summary><div class="rg-misc-pub-body"><label for="post_status" class="screen-reader-text">Set status</label><select name="status" id="post_status">`)
	stOpts := [][2]string{{"draft", "Draft"}, {"in_review", "Pending Review"}}
	if ext.CanPublish {
		stOpts = append(stOpts, [2]string{"published", "Published"}, [2]string{"scheduled", "Scheduled"})
	}
	for _, st := range stOpts {
		sel := ""
		if curStatus == st[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, st[0], sel, st[1])
	}
	b.WriteString(`</select></div></details></div>`)

	// Visibility Row (Public + Sticky, Password Protected, Private)
	fmt.Fprintf(&b, `<div class="misc-pub-section misc-pub-visibility" id="visibility">Visibility: <strong id="post-visibility-display">%s</strong> `, html.EscapeString(visSummary))
	b.WriteString(`<details id="post-visibility-select" class="rg-misc-pub-disclosure"><summary class="button-link">Edit</summary><div class="rg-misc-pub-body"><fieldset><legend class="screen-reader-text"><span>Visibility</span></legend>`)
	pubVisChk, passVisChk, privVisChk := "", "", ""
	switch vis {
	case "password":
		passVisChk = " checked"
	case "private":
		privVisChk = " checked"
	default:
		pubVisChk = " checked"
	}
	fmt.Fprintf(&b, `<p><input type="radio" name="visibility" id="visibility-radio-public" value="public" data-rg-classic-vis="public"%s> <label for="visibility-radio-public" class="selectit">Public</label></p>`, pubVisChk)
	if ct.Slug == "post" {
		stickyChk := ""
		if item.Sticky {
			stickyChk = " checked"
		}
		fmt.Fprintf(&b, `<p id="sticky-span" class="rg-sticky-subopt"><input id="sticky" name="sticky" type="checkbox" value="true"%s> <label for="sticky" class="selectit">Stick this post to the front page</label></p>`, stickyChk)
	}
	fmt.Fprintf(&b, `<p><input type="radio" name="visibility" id="visibility-radio-password" value="password" data-rg-classic-vis="password"%s> <label for="visibility-radio-password" class="selectit">Password protected</label></p>`, passVisChk)
	pwWrapHidden := " hidden"
	if vis == "password" {
		pwWrapHidden = ""
	}
	fmt.Fprintf(&b, `<p id="password-span"%s><label for="post_password">Password:</label> <input type="text" name="visibility_password" id="post_password" value="" maxlength="255"></p>`, pwWrapHidden)
	fmt.Fprintf(&b, `<p><input type="radio" name="visibility" id="visibility-radio-private" value="private" data-rg-classic-vis="private"%s> <label for="visibility-radio-private" class="selectit">Private</label></p>`, privVisChk)
	b.WriteString(`</fieldset></div></details></div>`)

	// Revisions summary row inside #submitdiv
	if !isCreate && len(revs) > 0 {
		fmt.Fprintf(&b, `<div class="misc-pub-section misc-pub-revisions">Revisions: <strong>%d</strong> <a class="hide-if-no-js" href="%s/revisions">Browse</a></div>`,
			len(revs), html.EscapeString(actionURL))
	}

	// Publish Schedule Row
	fmt.Fprintf(&b, `<div class="misc-pub-section curtime misc-pub-curtime">Publish <strong>%s</strong> `, html.EscapeString(pubSummary))
	fmt.Fprintf(&b, `<details class="rg-misc-pub-disclosure"><summary class="button-link">Edit</summary><div class="rg-misc-pub-body"><label for="classic-publish-at" class="screen-reader-text">Schedule date and time</label><input id="classic-publish-at" type="datetime-local" name="publish_at" value="%s"></div></details></div>`,
		html.EscapeString(pubAtVal))
	b.WriteString(`</div></div>`) // #misc-publishing-actions, #minor-publishing

	// #major-publishing-actions
	b.WriteString(`<div id="major-publishing-actions"><div id="delete-action">`)
	if !isCreate && item.ID != "" {
		b.WriteString(`<button type="submit" form="rg-classic-trash-form" class="submitdelete deletion button-link button-link-delete">Move to Trash</button>`)
	}
	b.WriteString(`</div><div id="publishing-action">`)
	primaryBtnLbl := "Publish"
	primaryIntent := "publish"
	if !ext.CanPublish {
		primaryBtnLbl = "Submit for Review"
		primaryIntent = "submit_review"
	} else if !isCreate && item.Status == StatusPublished {
		primaryBtnLbl = "Update"
	}
	fmt.Fprintf(&b, `<button type="submit" name="_intent" value="%s" id="publish" class="button button-primary button-large">%s</button>`, primaryIntent, primaryBtnLbl)
	b.WriteString(`</div></div></div></div></div>`)

	// 1b. WordPress Post Format Meta Box (`#formatdiv`) on Posts
	if ct.Slug == "post" && !isBoxHidden("formatdiv", "format") {
		b.WriteString(renderPostFormatMetaBoxHTML(item))
	}

	// 2. Page Attributes (`#pageparentdiv`) when Hierarchical or Page
	if (ct.Hierarchical || ct.Slug == "page") && !isBoxHidden("pageparentdiv", "page_attributes") {
		curTpl := ""
		if item.Fields != nil {
			curTpl = strOrEmpty(item.Fields["layout_template"])
		}
		b.WriteString(`<div id="pageparentdiv" class="postbox">`)
		b.WriteString(renderPostboxHeader("Page Attributes"))
		b.WriteString(`<div class="inside">`)
		if ct.Hierarchical {
			b.WriteString(`<p class="post-attributes-label-wrapper"><label class="post-attributes-label" for="parent_id">Parent</label></p><select name="parent_id" id="parent_id"><option value="">(no parent)</option>`)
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
			b.WriteString(`</select>`)
		}
		if len(ext.TemplateOptions) > 0 {
			b.WriteString(`<p class="post-attributes-label-wrapper"><label class="post-attributes-label" for="page_template">Template</label></p><select name="layout_template" id="page_template">`)
			for _, tpl := range ext.TemplateOptions {
				sel := ""
				if curTpl == tpl.Value {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(tpl.Value), sel, html.EscapeString(tpl.Label))
			}
			b.WriteString(`</select>`)
		}
		fmt.Fprintf(&b, `<p class="post-attributes-label-wrapper"><label class="post-attributes-label" for="menu_order">Order</label></p><input name="menu_order" type="number" size="4" id="menu_order" value="%d" class="small-text">`, item.MenuOrder)
		b.WriteString(`</div></div>`)
	}

	// 3. Categories & Tags Meta Boxes
	if !isBoxHidden("", "categories") && ct.Slug != "page" {
		var catTerms, tagTerms []Term
		for _, tm := range terms {
			if tm.Taxonomy == "category" {
				catTerms = append(catTerms, tm)
			} else if tm.Taxonomy == "tag" {
				tagTerms = append(tagTerms, tm)
			}
		}
		b.WriteString(`<div id="categorydiv" class="postbox">`)
		b.WriteString(renderPostboxHeader("Categories"))
		b.WriteString(`<div class="inside"><ul class="cat-checklist">`)
		for _, row := range HierarchicalTermsOrdered(catTerms, "category", true) {
			chk := ""
			if slices.Contains(item.TermIDs, row.Term.ID) {
				chk = " checked"
			}
			indent := strings.Repeat("&mdash; ", row.Depth)
			fmt.Fprintf(&b, `<li><label><input type="checkbox" name="term_ids" value="%s"%s> %s%s</label></li>`,
				html.EscapeString(row.Term.ID), chk, indent, html.EscapeString(row.Term.Name))
		}
		b.WriteString(`</ul></div></div>`)

		b.WriteString(`<div id="tagsdiv-post_tag" class="postbox">`)
		b.WriteString(renderPostboxHeader("Tags"))
		b.WriteString(`<div class="inside"><div class="tagsdiv">`)
		b.WriteString(`<p><label for="new-tag-post_tag" class="screen-reader-text">Add New Tag</label><input type="text" id="new-tag-post_tag" name="new_tag_names" class="regular-text" placeholder="Separate tags with commas"></p>`)
		if len(tagTerms) > 0 {
			b.WriteString(`<div class="tagchecklist">`)
			for _, tm := range tagTerms {
				chk := ""
				if slices.Contains(item.TermIDs, tm.ID) {
					chk = " checked"
				}
				fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="term_ids" value="%s"%s> %s</label> `,
					html.EscapeString(tm.ID), chk, html.EscapeString(tm.Name))
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div></div></div>`)
	}

	// 4. Featured Image (`#postimagediv`)
	if !isBoxHidden("postimagediv", "featured_image") {
		b.WriteString(`<div id="postimagediv" class="postbox">`)
		b.WriteString(renderPostboxHeader("Featured image"))
		b.WriteString(`<div class="inside">`)
		b.WriteString(`<div id="rg-featured-preview" class="description">`)
		if item.FeaturedMediaID != "" {
			fmt.Fprintf(&b, `Featured Media: <code>%s</code>`, html.EscapeString(item.FeaturedMediaID))
		}
		b.WriteString(`</div>`)
		b.WriteString(`<p class="hide-if-no-js"><button type="button" class="button-link" id="set-post-thumbnail" data-rg-open-media-picker="rg-featured-picker-dialog">Set featured image</button></p>`)
		b.WriteString(`</div></div>`)
	}

	if len(ext.FieldGroups) > 0 {
		b.WriteString(renderACFFieldGroupsForPositionHTML(ext.FieldGroups, "side", item.Fields, verr, ext.Principal, media, terms, ext.AllContent, ext.Authors, ""))
	}
	if ext.SideMetaBoxesHTML != "" {
		b.WriteString(ext.SideMetaBoxesHTML)
	}

	b.WriteString(`</div></div></div></form>`)

	// Non-nested Trash form for Classic Editor Move to Trash button
	if !isCreate && item.ID != "" {
		fmt.Fprintf(&b, `<form id="rg-classic-trash-form" method="post" action="%s/%s/trash" hidden><input type="hidden" name="_csrf" value="%s"></form>`,
			html.EscapeString(cmsBase), url.PathEscape(item.ID), html.EscapeString(csrfToken))
	}

	// Featured Image Picker Modal (<dialog>)
	b.WriteString(`<dialog id="rg-featured-picker-dialog" class="rg-media-modal" aria-labelledby="rg-classic-feat-title" closedby="any">`)
	b.WriteString(`<div class="media-modal-frame"><div class="media-frame-title"><h1 id="rg-classic-feat-title">Featured image</h1><button type="button" class="media-modal-close" data-rg-close-dialog="rg-featured-picker-dialog" aria-label="Close">&times;</button></div>`)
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

// ============================================================================
// 2. Appearance -> Widgets Inactive Shelf, Sidebar Chooser & Live Preview (widgets.php)
// ============================================================================

func (p *Panel) renderWPWidgetsV20ScreenHTML(tid, csrfToken string) string {
	areas := DefaultWidgetAreas()
	avail := p.AvailableWidgetTypes(tid)
	st := p.GetWidgetsState(tid)
	menus := p.listMenus(tid)

	byArea := make(map[string][]WidgetInstance)
	for _, w := range st.Widgets {
		byArea[w.AreaID] = append(byArea[w.AreaID], w)
	}

	renderWidgetEditorFields := func(b *strings.Builder, w WidgetInstance) {
		fmt.Fprintf(b, `<p><label for="wdg-title-%s">Title:</label><input id="wdg-title-%s" class="widefat" type="text" name="title" value="%s"></p>`,
			html.EscapeString(w.ID), html.EscapeString(w.ID), html.EscapeString(w.Title))
		if w.Kind == "recent_posts" || w.Kind == "recent_comments" {
			cnt := w.Count
			if cnt <= 0 {
				cnt = 5
			}
			fmt.Fprintf(b, `<p><label for="wdg-cnt-%s">Number to show:</label> <input id="wdg-cnt-%s" class="tiny-text" type="number" min="1" max="25" name="count" value="%d"></p>`,
				html.EscapeString(w.ID), html.EscapeString(w.ID), cnt)
		}
		if w.Kind == "text" || w.Kind == "custom_html" || strings.HasPrefix(w.Kind, "plugin_") {
			fmt.Fprintf(b, `<p><label for="wdg-body-%s">Content:</label><textarea id="wdg-body-%s" class="widefat" name="content" rows="4">%s</textarea></p>`,
				html.EscapeString(w.ID), html.EscapeString(w.ID), html.EscapeString(w.Content))
		}
		if w.Kind == "nav_menu" {
			fmt.Fprintf(b, `<p><label for="wdg-menu-%s">Select Menu:</label><select id="wdg-menu-%s" class="widefat" name="menu_slug">`,
				html.EscapeString(w.ID), html.EscapeString(w.ID))
			for _, mn := range menus {
				ms := firstNonEmpty(mn.Slug, mn.Location)
				sel := ""
				if w.MenuSlug == ms {
					sel = " selected"
				}
				fmt.Fprintf(b, `<option value="%s"%s>%s</option>`, html.EscapeString(ms), sel, html.EscapeString(mn.Title))
			}
			b.WriteString(`</select></p>`)
		}
	}

	var b strings.Builder
	b.WriteString(`<h1 class="wp-heading-inline">Widgets</h1> `)
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/customize?autofocus=widgets">Manage with Live Preview</a>`, html.EscapeString(p.prefix))
	b.WriteString(`<hr class="wp-header-end">`)

	b.WriteString(`<div class="rg-widgets-toolbar"><span class="description">Expand or collapse registered theme widget areas:</span> `)
	b.WriteString(`<button type="button" class="button button-small" data-rg-widgets-expand-all="true">Expand all areas</button> `)
	b.WriteString(`<button type="button" class="button button-small" data-rg-widgets-collapse-all="true">Collapse all areas</button></div>`)

	b.WriteString(`<div class="widget-liquid-wrap rg-widgets-layout">`)

	// Left Column: Available Widgets (with 1-click Assign to Sidebar Chooser) + Inactive Widgets Shelf
	b.WriteString(`<div id="widgets-left"><div id="available-widgets" class="widgets-holder-wrap">`)
	b.WriteString(`<div class="sidebar-name"><h2>Available Widgets</h2><p class="description">To activate a widget, open <strong>Assign to Sidebar</strong> (or use Quick Add) to place it at the top or bottom of any sidebar. To deactivate a widget and preserve its settings, move it to <strong>Inactive Widgets</strong>.</p></div>`)
	b.WriteString(`<div class="widget-holder"><div id="widget-list" class="rg-available-widget-grid">`)
	for _, wt := range avail {
		b.WriteString(`<div class="widget rg-avail-widget-card">`)
		b.WriteString(`<div class="widget-top"><div class="widget-title"><h3>` + html.EscapeString(wt.Title) + `</h3></div></div>`)
		fmt.Fprintf(&b, `<div class="widget-description">%s</div>`, html.EscapeString(wt.Description))

		// Interactive WordPress .widgets-chooser disclosure (Sidebar radio list + Top/Bottom position + Custom Title)
		b.WriteString(`<details class="widgets-chooser"><summary class="button button-small">Assign to Sidebar&#8230;</summary>`)
		fmt.Fprintf(&b, `<form method="post" action="%s/widgets" class="rg-widgets-chooser-form">`, html.EscapeString(p.prefix))
		fmt.Fprintf(&b, `<input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="add_widget"><input type="hidden" name="kind" value="%s">`,
			html.EscapeString(csrfToken), html.EscapeString(wt.Kind))
		b.WriteString(`<fieldset><legend class="screen-reader-text"><span>Choose target sidebar</span></legend><ul class="widgets-chooser-sidebars">`)
		for aIdx, a := range areas {
			chk := ""
			if aIdx == 0 {
				chk = " checked"
			}
			rID := fmt.Sprintf("chooser-%s-%s", Slugify(wt.Kind), Slugify(a.ID))
			fmt.Fprintf(&b, `<li><label for="%s"><input type="radio" id="%s" name="area_id" value="%s"%s> %s</label></li>`,
				rID, rID, html.EscapeString(a.ID), chk, html.EscapeString(a.Name))
		}
		b.WriteString(`</ul></fieldset>`)
		fmt.Fprintf(&b, `<p class="rg-chooser-row"><label for="chooser-title-%s">Title (optional):</label><input id="chooser-title-%s" type="text" name="title" class="widefat" placeholder="%s"></p>`,
			html.EscapeString(wt.Kind), html.EscapeString(wt.Kind), html.EscapeString(wt.Title))
		fmt.Fprintf(&b, `<p class="rg-chooser-row"><label for="chooser-pos-%s">Placement:</label><select id="chooser-pos-%s" name="position"><option value="bottom">Bottom of sidebar</option><option value="top">Top of sidebar</option></select></p>`,
			html.EscapeString(wt.Kind), html.EscapeString(wt.Kind))
		b.WriteString(`<div class="widgets-chooser-actions"><button type="submit" class="button button-primary button-small">Add Widget</button></div></form></details>`)
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div></div></div>`)

	// Inactive Widgets Shelf (`#wp_inactive_widgets`) — preserves full widget settings for editing OR restoring!
	inactive := byArea["inactive"]
	b.WriteString(`<div class="widgets-holder-wrap inactive-sidebar" id="wp_inactive_widgets">`)
	fmt.Fprintf(&b, `<div class="sidebar-name"><h2>Inactive Widgets <span class="count">(%d)</span></h2><p class="description">Drag or move widgets here to remove them from active sidebars while keeping all of their settings intact.</p></div>`, len(inactive))
	b.WriteString(`<div class="widget-holder inactive">`)
	if len(inactive) == 0 {
		b.WriteString(`<p class="description">No inactive widgets.</p>`)
	}
	for _, w := range inactive {
		lbl := firstNonEmpty(w.Title, w.Kind)
		fmt.Fprintf(&b, `<details class="widget rg-placed-widget rg-inactive-widget" data-widget-id="%s">`, html.EscapeString(w.ID))
		fmt.Fprintf(&b, `<summary class="widget-top"><span class="widget-title-label"><strong>%s</strong> <span class="rg-wp-pill">%s</span></span></summary>`,
			html.EscapeString(lbl), html.EscapeString(w.Kind))
		b.WriteString(`<div class="widget-inside">`)
		// Edit preserved settings while parked in Inactive
		fmt.Fprintf(&b, `<form method="post" action="%s/widgets"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="update_widget"><input type="hidden" name="widget_id" value="%s"><input type="hidden" name="area_id" value="inactive">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(w.ID))
		renderWidgetEditorFields(&b, w)
		b.WriteString(`<p><button type="submit" class="button button-small">Save Inactive Settings</button></p></form>`)

		// Restore to any active sidebar
		fmt.Fprintf(&b, `<form method="post" action="%s/widgets" class="rg-widget-restore-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="move_widget"><input type="hidden" name="widget_id" value="%s">`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(w.ID))
		fmt.Fprintf(&b, `<label for="restore-area-%s">Restore to:</label> <select id="restore-area-%s" name="area_id">`, html.EscapeString(w.ID), html.EscapeString(w.ID))
		for _, a := range areas {
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(a.ID), html.EscapeString(a.Name))
		}
		b.WriteString(`</select> <button type="submit" class="button button-primary button-small">Restore to Sidebar</button></form>`)

		fmt.Fprintf(&b, `<form method="post" action="%s/widgets" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_widget"><input type="hidden" name="widget_id" value="%s"><button type="submit" class="button-link button-link-delete">Delete Permanently</button></form>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(w.ID))
		b.WriteString(`</div></details>`)
	}
	if len(inactive) > 0 {
		fmt.Fprintf(&b, `<div class="remove-inactive-widgets"><form method="post" action="%s/widgets" class="rg-clear-inactive-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="clear_inactive"><button type="submit" class="button" data-rg-confirm="Permanently delete all inactive widgets?">Clear Inactive Widgets</button></form><p class="description">This will clear all items from the inactive widgets list. You will not be able to restore any customizations.</p></div>`,
			html.EscapeString(p.prefix), html.EscapeString(csrfToken))
	}
	b.WriteString(`</div></div></div>`) // #widgets-left

	// Right Column: Registered Theme Widget Areas + Inline Live Output Preview
	b.WriteString(`<div id="widgets-right" class="rg-widget-areas-grid">`)
	for _, area := range areas {
		placed := byArea[area.ID]
		b.WriteString(`<details class="widgets-holder-wrap rg-widget-area-box" data-rg-widget-area-details="true" open>`)
		fmt.Fprintf(&b, `<summary class="sidebar-name"><span class="accordion-section-title">%s <span class="count">(%d)</span></span></summary>`,
			html.EscapeString(area.Name), len(placed))
		b.WriteString(`<div class="widgets-sortables" data-rg-widget-list="true">`)
		fmt.Fprintf(&b, `<p class="description">%s</p>`, html.EscapeString(area.Description))
		if len(placed) == 0 {
			b.WriteString(`<p class="rg-empty-area-hint">No widgets in this area yet.</p>`)
		}
		for _, w := range placed {
			lbl := firstNonEmpty(w.Title, w.Kind)
			fmt.Fprintf(&b, `<details class="widget rg-placed-widget" data-widget-id="%s">`, html.EscapeString(w.ID))
			fmt.Fprintf(&b, `<summary class="widget-top"><span class="widget-title-label">%s <span class="in-widget-title">&mdash; %s</span></span></summary>`,
				html.EscapeString(lbl), html.EscapeString(w.Kind))
			b.WriteString(`<div class="widget-inside">`)
			fmt.Fprintf(&b, `<form method="post" action="%s/widgets"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="update_widget"><input type="hidden" name="widget_id" value="%s">`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(w.ID))
			renderWidgetEditorFields(&b, w)
			fmt.Fprintf(&b, `<p><label for="wdg-area-%s">Sidebar Area:</label><select id="wdg-area-%s" name="area_id" class="widefat">`,
				html.EscapeString(w.ID), html.EscapeString(w.ID))
			for _, targetA := range areas {
				sel := ""
				if targetA.ID == area.ID {
					sel = " selected"
				}
				fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(targetA.ID), sel, html.EscapeString(targetA.Name))
			}
			b.WriteString(`<option value="inactive">&mdash; Park in Inactive Widgets &mdash;</option></select></p>`)
			b.WriteString(`<div class="widget-control-actions"><div class="alignleft"><button type="submit" class="button button-primary button-small">Save</button></div></div></form>`)

			// Move Up / Move Down / Deactivate to Inactive / Delete
			b.WriteString(`<div class="rg-widget-row-ops">`)
			fmt.Fprintf(&b, `<form method="post" action="%s/widgets" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="move_widget"><input type="hidden" name="widget_id" value="%s"><input type="hidden" name="delta" value="-1"><button type="submit" class="button-link" data-rg-widget-move="-1">Move up</button></form> | `,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(w.ID))
			fmt.Fprintf(&b, `<form method="post" action="%s/widgets" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="move_widget"><input type="hidden" name="widget_id" value="%s"><input type="hidden" name="delta" value="1"><button type="submit" class="button-link" data-rg-widget-move="1">Move down</button></form> | `,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(w.ID))
			fmt.Fprintf(&b, `<form method="post" action="%s/widgets" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="move_widget"><input type="hidden" name="widget_id" value="%s"><input type="hidden" name="area_id" value="inactive"><button type="submit" class="button-link">Deactivate (Keep Settings)</button></form> | `,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(w.ID))
			fmt.Fprintf(&b, `<form method="post" action="%s/widgets" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="_intent" value="delete_widget"><input type="hidden" name="widget_id" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form>`,
				html.EscapeString(p.prefix), html.EscapeString(csrfToken), html.EscapeString(w.ID))
			b.WriteString(`</div></div></details>`)
		}

		// Live Rendered Area Preview right inside widgets.php
		if len(placed) > 0 {
			liveHTML := p.RenderPublicWidgetAreaHTML(tid, area.ID, func(rel string) string { return rel })
			if liveHTML != "" {
				b.WriteString(`<details class="rg-widget-area-live-preview"><summary>Preview Rendered Area Output</summary><div class="rg-widget-preview-render">`)
				b.WriteString(liveHTML)
				b.WriteString(`</div></details>`)
			}
		}
		b.WriteString(`</div></details>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// ============================================================================
// 3. Users -> Add New User (user-new.php), Edit User & Public Author Archives
// ============================================================================

func renderUserFormV20Body(
	prefix string,
	user UserAccount,
	isCreate bool,
	defaultRole string,
	generatedPassword string,
	sendNotifyDefault bool,
	roles []RoleSpec,
	locales []LocaleSpec,
	verr *ValidationError,
	csrfToken string,
	metaBoxesHTML ...string,
) string {
	base := prefix + "/users"
	actionURL := base
	heading := "Add New User"
	if !isCreate {
		actionURL = base + "/" + url.PathEscape(user.ID)
		heading = "Edit User " + user.Username
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<h1 id="add-new-user" class="wp-heading-inline">%s</h1>`, html.EscapeString(heading))
	if !isCreate && user.Username != "" {
		fmt.Fprintf(&b, ` <a class="page-title-action" href="/author/%s" target="_blank" rel="noopener">View Author Archive</a>`, url.PathEscape(user.Username))
	}
	b.WriteString(`<hr class="wp-header-end">`)
	if isCreate {
		b.WriteString(`<p>Create a brand new user and add them to this site.</p>`)
	}

	if verr != nil && len(verr.Errors) > 0 {
		for k, msgs := range verr.Errors {
			fmt.Fprintf(&b, `<div class="notice notice-error"><p><strong>%s:</strong> %s</p></div>`,
				html.EscapeString(k), html.EscapeString(strings.Join(msgs, "; ")))
		}
	}

	fmt.Fprintf(&b, `<form method="post" name="createuser" id="createuser" class="validate" action="%s" data-rg-acf-form-scope="true" data-rg-user-form="true"><input type="hidden" name="_csrf" value="%s">`,
		html.EscapeString(actionURL), html.EscapeString(csrfToken))
	b.WriteString(`<table class="form-table" role="presentation"><tbody>`)

	// Username
	userAttr, userErr := renderFieldValidationAttrs(verr, "username")
	if isCreate {
		fmt.Fprintf(&b, `<tr class="form-field form-required"><th scope="row"><label for="user_login">Username <span class="description">(required)</span></label></th><td><input name="username" type="text" id="user_login" value="%s" class="regular-text" autocomplete="username" spellcheck="false" autocapitalize="none" autocorrect="off" maxlength="60" required%s>%s</td></tr>`,
			html.EscapeString(user.Username), userAttr, userErr)
	} else {
		fmt.Fprintf(&b, `<tr class="user-user-login-wrap"><th scope="row"><label for="user_login">Username</label></th><td><input type="text" id="user_login" value="%s" class="regular-text" disabled> <span class="description">Usernames cannot be changed.</span></td></tr>`,
			html.EscapeString(user.Username))
	}

	// Email
	emailAttr, emailErr := renderFieldValidationAttrs(verr, "email")
	fmt.Fprintf(&b, `<tr class="form-field form-required"><th scope="row"><label for="email">Email <span class="description">(required)</span></label></th><td><input name="email" type="email" id="email" value="%s" class="regular-text" autocomplete="email" spellcheck="false" required%s>%s</td></tr>`,
		html.EscapeString(user.Email), emailAttr, emailErr)

	// First Name & Last Name
	fmt.Fprintf(&b, `<tr class="form-field"><th scope="row"><label for="first_name">First Name</label></th><td><input name="first_name" type="text" id="first_name" value="%s" class="regular-text" autocomplete="given-name"></td></tr>`,
		html.EscapeString(user.FirstName))
	fmt.Fprintf(&b, `<tr class="form-field"><th scope="row"><label for="last_name">Last Name</label></th><td><input name="last_name" type="text" id="last_name" value="%s" class="regular-text" autocomplete="family-name"></td></tr>`,
		html.EscapeString(user.LastName))

	if !isCreate {
		nick := firstNonEmpty(user.Nickname, user.Username)
		fmt.Fprintf(&b, `<tr class="user-nickname-wrap"><th scope="row"><label for="nickname">Nickname <span class="description">(required)</span></label></th><td><input name="nickname" type="text" id="nickname" value="%s" class="regular-text" required></td></tr>`,
			html.EscapeString(nick))
		b.WriteString(`<tr class="user-display-name-wrap"><th scope="row"><label for="display_name">Display name publicly as</label></th><td><select name="display_name" id="display_name">`)
		for _, opt := range DisplayNameChoicesForUser(user) {
			sel := ""
			if opt == user.DisplayName {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(opt), sel, html.EscapeString(opt))
		}
		b.WriteString(`</select></td></tr>`)
	} else {
		fmt.Fprintf(&b, `<tr class="form-field"><th scope="row"><label for="display_name">Display Name</label></th><td><input name="display_name" type="text" id="display_name" value="%s" class="regular-text" autocomplete="name" placeholder="Defaults to First + Last Name"></td></tr>`,
			html.EscapeString(user.DisplayName))
	}

	// Website
	webAttr, webErr := renderFieldValidationAttrs(verr, "website")
	fmt.Fprintf(&b, `<tr class="form-field"><th scope="row"><label for="url">Website</label></th><td><input name="website" type="url" id="url" class="regular-text code" value="%s" autocomplete="url" spellcheck="false" autocapitalize="none" autocorrect="off"%s>%s</td></tr>`,
		html.EscapeString(user.Website), webAttr, webErr)

	// Language
	if len(locales) > 0 {
		b.WriteString(`<tr class="form-field user-language-wrap"><th scope="row"><label for="locale">Language</label></th><td><select id="locale" name="locale"><option value="">Site Default</option>`)
		for _, loc := range locales {
			sel := ""
			if user.Locale == loc.Code {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(loc.Code), sel, html.EscapeString(loc.Label), html.EscapeString(loc.Code))
		}
		b.WriteString(`</select></td></tr>`)
	}

	// Biographical Info
	fmt.Fprintf(&b, `<tr class="user-description-wrap"><th scope="row"><label for="description">Biographical Info</label></th><td><textarea name="bio" id="description" rows="4" cols="30" class="regular-text">%s</textarea><p class="description">Displayed on public <code>/author/{username}</code> archive pages when filled in.</p></td></tr>`,
		html.EscapeString(user.Bio))

	// Password Generator + Show/Hide Toggle + Live Strength Meter
	pwAttr, pwErr := renderFieldValidationAttrs(verr, "password")
	pwReq := ""
	pwVal := ""
	strengthSlug := "strong"
	strengthLbl := "Strong"
	if isCreate {
		pwReq = " required"
		pwVal = generatedPassword
		if pwVal != "" {
			st := EvaluatePasswordStrength(pwVal, user.Username, user.Email)
			strengthSlug = st.Slug
			strengthLbl = st.Label
		}
	}
	pwLabel := "Password"
	if isCreate {
		pwLabel = `Password <span class="description">(required)</span>`
	} else {
		pwLabel = "New Password"
	}
	fmt.Fprintf(&b, `<tr class="form-field user-pass1-wrap"><th scope="row"><label for="user_pass">%s</label></th><td>`, pwLabel)
	b.WriteString(`<div class="wp-pwd">`)
	b.WriteString(`<div class="rg-pw-generator-actions"><button type="button" class="button wp-generate-pw" data-rg-generate-pw="user_pass">Generate password</button> `)
	b.WriteString(`<button type="button" class="button wp-hide-pw" data-rg-toggle-pw="user_pass" aria-pressed="false" aria-label="Show password">Show</button></div>`)
	fmt.Fprintf(&b, `<span class="password-input-wrapper"><input type="password" name="password" id="user_pass" class="regular-text code" value="%s" autocomplete="new-password" minlength="8" spellcheck="false" aria-describedby="pass-strength-result"%s%s></span>`,
		html.EscapeString(pwVal), pwReq, pwAttr)
	if isCreate || pwVal != "" {
		fmt.Fprintf(&b, `<div id="pass-strength-result" class="rg-pw-strength" data-strength="%s" aria-live="polite">%s</div>`,
			html.EscapeString(strengthSlug), html.EscapeString(strengthLbl))
	} else {
		b.WriteString(`<div id="pass-strength-result" class="rg-pw-strength" data-strength="empty" aria-live="polite" hidden></div>`)
	}
	b.WriteString(pwErr)
	b.WriteString(`<p class="description">Minimum 8 characters. Click <strong>Generate password</strong> to create a 20-character cryptographic password.</p></div></td></tr>`)

	// Conditional Confirm Weak Password Row
	b.WriteString(`<tr class="pw-weak" id="rg-pw-weak-row" hidden><th scope="row">Confirm Password</th><td><label for="pw_weak"><input type="checkbox" name="pw_weak" id="pw_weak" value="1" class="pw-checkbox"> Confirm use of weak password</label></td></tr>`)

	// Send User Notification (on Add New User)
	if isCreate {
		notifyChk := ""
		if sendNotifyDefault {
			notifyChk = " checked"
		}
		fmt.Fprintf(&b, `<tr class="form-field"><th scope="row">Send User Notification</th><td><input type="checkbox" name="send_user_notification" id="send_user_notification" value="1"%s> <label for="send_user_notification">Send the new user an email about their account</label></td></tr>`, notifyChk)
	}

	// Role
	curRole := defaultRole
	if curRole == "" {
		curRole = "subscriber"
	}
	if len(user.Roles) > 0 && user.Roles[0] != "" {
		curRole = user.Roles[0]
	}
	b.WriteString(`<tr class="form-field user-role-wrap"><th scope="row"><label for="role">Role</label></th><td><select name="role" id="role">`)
	for _, r := range roles {
		sel := ""
		if r.Slug == curRole {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(r.Slug), sel, html.EscapeString(r.Title))
	}
	b.WriteString(`</select></td></tr>`)

	if !isCreate {
		b.WriteString(`<tr class="user-status-wrap"><th scope="row"><label for="u-status">Account Status</label></th><td><select id="u-status" name="status">`)
		for _, st := range [][2]string{{"active", "Active"}, {"suspended", "Suspended"}} {
			sel := ""
			if user.Status == st[0] || (user.Status == "" && st[0] == "active") {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, st[0], sel, st[1])
		}
		b.WriteString(`</select></td></tr>`)
	}

	b.WriteString(`</tbody></table>`)

	if len(metaBoxesHTML) > 0 && metaBoxesHTML[0] != "" {
		b.WriteString(`<div class="metabox-holder rg-universal-metaboxes">`)
		b.WriteString(metaBoxesHTML[0])
		b.WriteString(`</div>`)
	}

	btnLbl := "Add New User"
	if !isCreate {
		btnLbl = "Update User"
	}
	fmt.Fprintf(&b, `<p class="submit"><button type="submit" id="createusersub" class="button button-primary">%s</button> <a class="button" href="%s">Cancel</a></p></form>`,
		btnLbl, html.EscapeString(base))

	if !isCreate {
		fmt.Fprintf(&b, `<div class="postbox"><div class="postbox-header"><h2 class="hndle">Sessions</h2></div><div class="inside"><form method="post" action="%s/%s/revoke-sessions"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button">Log Out Everywhere Else</button> <span class="description">Session epoch: %d</span></form></div></div>`,
			html.EscapeString(base), url.PathEscape(user.ID), html.EscapeString(csrfToken), user.SessionEpoch)
	}
	return b.String()
}

func (p *Panel) renderPublicAuthorArchiveHTML(
	ctx context.Context,
	tid string,
	pathHref func(string) string,
	author *UserAccount,
	fallbackLabel string,
	posts []ContentItem,
	page, perPage int,
) string {
	displayName := fallbackLabel
	username := ""
	bio := ""
	website := ""
	avatarURL := ""
	if author != nil {
		displayName = firstNonEmpty(author.DisplayName, author.Username)
		username = author.Username
		bio = strings.TrimSpace(author.Bio)
		website = strings.TrimSpace(author.Website)
		if author.AvatarMedia != "" && p.media != nil {
			if m, _, err := p.media.Get(ctx, tid, author.AvatarMedia); err == nil && m.URL != "" {
				avatarURL = m.URL
			}
		}
	}

	var b strings.Builder
	b.WriteString(`<section class="wp-author-archive-header"><div class="wp-author-archive-card">`)
	b.WriteString(`<div class="wp-author-avatar">`)
	if avatarURL != "" {
		fmt.Fprintf(&b, `<img src="%s" alt="%s" width="72" height="72">`, html.EscapeString(avatarURL), html.EscapeString(displayName))
	} else {
		b.WriteString(wpMenuSVG("avatar"))
	}
	b.WriteString(`</div><div class="wp-author-bio-wrap">`)
	fmt.Fprintf(&b, `<h1 class="wp-block-query-title">%s</h1>`, html.EscapeString(displayName))
	b.WriteString(`<p class="wp-block-post-meta">`)
	if username != "" {
		fmt.Fprintf(&b, `<span>@%s</span> &middot; `, html.EscapeString(username))
	}
	postWord := "published posts"
	if len(posts) == 1 {
		postWord = "published post"
	}
	fmt.Fprintf(&b, `<span>%d %s</span>`, len(posts), postWord)
	if website != "" && IsSafeHrefOrSrc(website) {
		fmt.Fprintf(&b, ` &middot; <a href="%s" rel="me noopener" target="_blank">%s</a>`, html.EscapeString(website), html.EscapeString(website))
	}
	b.WriteString(`</p>`)
	if bio != "" {
		fmt.Fprintf(&b, `<p class="wp-author-description">%s</p>`, html.EscapeString(bio))
	}
	b.WriteString(`</div></div></section>`)
	b.WriteString(p.renderPublicPostArchiveHTML(pathHref, "", "", "", posts, page, perPage))
	return b.String()
}

// ============================================================================
// 4. V20 Route Dispatcher (`/admin/user-new`, `/admin/users/new`, POST `/admin/users`, `/admin/users/{id}`)
// ============================================================================

func (p *Panel) serveV20HTMLRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string, csrfToken, flash, flashErr string) bool {
	if len(segs) == 0 || p.cfg.DisableCMS {
		return false
	}
	ctx := r.Context()
	tid := effectiveTenantID(pr, true)
	base := p.prefix + "/users"

	// GET /admin/user-new or GET /admin/users/new
	if (len(segs) == 1 && segs[0] == "user-new" && r.Method == http.MethodGet) ||
		(len(segs) == 2 && segs[0] == "users" && segs[1] == "new" && r.Method == http.MethodGet) {
		if err := p.checkCapability(ctx, pr, "users.create", "users", "create_users"); err != nil {
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		defRole := p.GetGeneralSettings(tid).DefaultRole
		genPW, _ := GenerateStrongAdminPassword(20)
		uTarget := ObjectMetaTarget{Kind: "user", Subtype: defRole, TenantID: tid}
		uMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "user", uTarget, p.GetObjectMeta(tid, uTarget), nil, "", "")
		lctx := p.buildV5LayoutContext(r, pr, "users", "Add New User", csrfToken, flash, flashErr)
		lctx.ScreenKey = "user"
		writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderUserFormV20Body(p.prefix, UserAccount{}, true, defRole, genPW, true, p.ListRoles(tid), p.Locales(), nil, csrfToken, uMetaHTML)))
		return true
	}

	// POST /admin/users or POST /admin/user-new (Add New User submission)
	if ((len(segs) == 1 && segs[0] == "users") || (len(segs) == 1 && segs[0] == "user-new")) && r.Method == http.MethodPost {
		_ = r.ParseForm()
		defRole := p.GetGeneralSettings(tid).DefaultRole
		roleVal := strings.TrimSpace(r.FormValue("role"))
		if roleVal == "" {
			roleVal = defRole
		}
		uTarget := ObjectMetaTarget{Kind: "user", Subtype: roleVal, TenantID: tid}
		sendNotify := r.FormValue("send_user_notification") == "1" || r.FormValue("send_user_notification") == "true" || r.FormValue("send_user_notification") == "on"
		in := UserInput{
			Username:             r.FormValue("username"),
			Email:                r.FormValue("email"),
			FirstName:            r.FormValue("first_name"),
			LastName:             r.FormValue("last_name"),
			DisplayName:          r.FormValue("display_name"),
			Website:              r.FormValue("website"),
			Bio:                  r.FormValue("bio"),
			Locale:               r.FormValue("locale"),
			Roles:                []string{roleVal},
			Password:             r.FormValue("password"),
			SendUserNotification: sendNotify,
			Meta:                 p.extractUniversalObjectMetaFromRequest(r, pr, uTarget),
		}
		created, err := p.CreateUser(ctx, pr, in)
		if err != nil {
			var verr *ValidationError
			if errors.As(err, &verr) {
				draftUser := UserAccount{
					Username:    in.Username,
					Email:       in.Email,
					FirstName:   in.FirstName,
					LastName:    in.LastName,
					DisplayName: in.DisplayName,
					Website:     in.Website,
					Bio:         in.Bio,
					Locale:      in.Locale,
					Roles:       in.Roles,
					Meta:        in.Meta,
				}
				uMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "user", uTarget, in.Meta, verr, "", "")
				lctx := p.buildV5LayoutContext(r, pr, "users", "Add New User", csrfToken, "", "Please fix the validation errors.")
				writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderUserFormV20Body(p.prefix, draftUser, true, defRole, in.Password, sendNotify, p.ListRoles(tid), p.Locales(), verr, csrfToken, uMetaHTML)))
				return true
			}
			writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
			return true
		}
		msg := "Created user " + created.Username + "."
		if sendNotify {
			msg = fmt.Sprintf("Created user %s and queued welcome notification to %s.", created.Username, created.Email)
		}
		http.Redirect(w, r, base+"?flash="+url.QueryEscape(msg), http.StatusSeeOther)
		return true
	}

	// GET / POST /admin/users/{id} (Edit User, excluding reserved subroutes new/bulk/delete)
	if len(segs) == 2 && segs[0] == "users" && segs[1] != "new" && segs[1] != "bulk" && segs[1] != "delete" {
		uid := segs[1]
		if r.Method == http.MethodGet {
			u, err := p.GetUser(ctx, pr, uid)
			if err != nil {
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			roleSub := "author"
			if len(u.Roles) > 0 {
				roleSub = u.Roles[0]
			}
			uTarget := ObjectMetaTarget{Kind: "user", Subtype: roleSub, ObjectID: u.ID, TenantID: tid}
			uMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "user", uTarget, p.GetObjectMeta(tid, uTarget), nil, "", "")
			lctx := p.buildV5LayoutContext(r, pr, "users", "Edit User — "+u.Username, csrfToken, flash, flashErr)
			lctx.ScreenKey = "user"
			writeHTML(w, http.StatusOK, renderShellHTML(lctx, renderUserFormV20Body(p.prefix, u, false, roleSub, "", false, p.ListRoles(tid), p.Locales(), nil, csrfToken, uMetaHTML)))
			return true
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			uTarget := ObjectMetaTarget{Kind: "user", Subtype: r.FormValue("role"), ObjectID: uid, TenantID: tid}
			in := UserInput{
				Email:       r.FormValue("email"),
				FirstName:   r.FormValue("first_name"),
				LastName:    r.FormValue("last_name"),
				Nickname:    r.FormValue("nickname"),
				DisplayName: r.FormValue("display_name"),
				Website:     r.FormValue("website"),
				Bio:         r.FormValue("bio"),
				Locale:      r.FormValue("locale"),
				Status:      r.FormValue("status"),
				Roles:       []string{r.FormValue("role")},
				Password:    r.FormValue("password"),
				Meta:        p.extractUniversalObjectMetaFromRequest(r, pr, uTarget),
			}
			updated, err := p.UpdateUser(ctx, pr, uid, in)
			if err != nil {
				var verr *ValidationError
				if errors.As(err, &verr) {
					u, _ := p.GetUser(ctx, pr, uid)
					uMetaHTML := p.renderUniversalObjectMetaBoxesHTML(ctx, pr, "user", uTarget, in.Meta, verr, "", "")
					lctx := p.buildV5LayoutContext(r, pr, "users", "Edit User", csrfToken, "", "Please fix the validation errors.")
					writeHTML(w, http.StatusUnprocessableEntity, renderShellHTML(lctx, renderUserFormV20Body(p.prefix, u, false, "", "", false, p.ListRoles(tid), p.Locales(), verr, csrfToken, uMetaHTML)))
					return true
				}
				writeHTMLOrForbidden(w, r, p, pr, csrfToken, err)
				return true
			}
			http.Redirect(w, r, fmt.Sprintf("%s/%s?flash=%s", base, url.PathEscape(updated.ID), url.QueryEscape("User updated.")), http.StatusSeeOther)
			return true
		}
	}

	return false
}
