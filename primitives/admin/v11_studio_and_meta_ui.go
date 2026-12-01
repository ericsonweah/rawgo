package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// --- V11 Studio Context Catalog (Populates Dynamic Location Rules, Clone Pickers, Icons & Theme Tokens) ---

type acfStudioCatalog struct {
	FieldTypes    []FieldOption        `json:"field_types"`
	Icons         []FieldOption        `json:"icons"`
	PostTypes     []FieldOption        `json:"post_types"`
	Taxonomies    []FieldOption        `json:"taxonomies"`
	Terms         []FieldOption        `json:"terms"`
	PageTemplates []FieldOption        `json:"page_templates"`
	PostStatuses  []FieldOption        `json:"post_statuses"`
	Roles         []FieldOption        `json:"roles"`
	OptionsPages  []FieldOption        `json:"options_pages"`
	CustomBlocks  []FieldOption        `json:"custom_blocks"`
	Resources     []FieldOption        `json:"resources"`
	FieldGroups   []acfCloneGroupEntry `json:"field_groups"`
	ThemeTokens   []ACFColorTokenValue `json:"theme_tokens"`
}

type acfCloneGroupEntry struct {
	Slug   string        `json:"slug"`
	Key    string        `json:"key"`
	Title  string        `json:"title"`
	Fields []FieldOption `json:"fields"`
}

func (p *Panel) buildACFStudioCatalog(tenantID, excludeGroupSlug string) acfStudioCatalog {
	cat := acfStudioCatalog{
		FieldTypes: AllACFFieldTypes(),
		Icons:      AllIconOptions(),
		PageTemplates: []FieldOption{
			{Value: "default", Label: "Default Page"},
			{Value: "landing", Label: "Full-Width Landing"},
			{Value: "docs", Label: "Documentation Article"},
			{Value: "essay", Label: "Long-Form Essay"},
		},
		PostStatuses: []FieldOption{
			{Value: string(StatusDraft), Label: "Draft"},
			{Value: string(StatusInReview), Label: "In Review"},
			{Value: string(StatusScheduled), Label: "Scheduled"},
			{Value: string(StatusPublished), Label: "Published"},
			{Value: string(StatusArchived), Label: "Archived"},
		},
		ThemeTokens: p.ResolveThemeColorTokens(tenantID, ""),
	}

	seenStatuses := map[string]bool{
		"draft": true, "in_review": true, "scheduled": true, "published": true, "archived": true,
	}
	for _, ct := range p.ContentTypes() {
		cat.PostTypes = append(cat.PostTypes, FieldOption{Value: ct.Slug, Label: ct.Title + " (" + ct.Slug + ")"})
		for _, cs := range ct.CustomStatuses {
			if cs.Slug != "" && !seenStatuses[cs.Slug] {
				seenStatuses[cs.Slug] = true
				cat.PostStatuses = append(cat.PostStatuses, FieldOption{Value: cs.Slug, Label: cs.Label + " (" + ct.Slug + ")"})
			}
		}
	}
	for _, tx := range p.Taxonomies() {
		cat.Taxonomies = append(cat.Taxonomies, FieldOption{Value: tx.Slug, Label: tx.Title + " (" + tx.Slug + ")"})
	}
	for _, tm := range p.listTerms(tenantID, "") {
		cat.Terms = append(cat.Terms, FieldOption{Value: tm.Taxonomy + ":" + tm.Slug, Label: tm.Taxonomy + ": " + tm.Name})
	}
	for _, rl := range p.ListRoles(tenantID) {
		cat.Roles = append(cat.Roles, FieldOption{Value: rl.Slug, Label: rl.Title})
	}
	for _, op := range p.OptionsPages(tenantID) {
		cat.OptionsPages = append(cat.OptionsPages, FieldOption{Value: op.Slug, Label: op.PageTitle})
	}
	for _, blk := range p.CustomBlockTypes() {
		cat.CustomBlocks = append(cat.CustomBlocks, FieldOption{Value: blk, Label: blk})
	}
	for _, rs := range p.Resources() {
		cat.Resources = append(cat.Resources, FieldOption{Value: rs.Slug, Label: rs.Title + " (" + rs.Slug + ")"})
	}
	for _, fg := range p.FieldGroups(tenantID) {
		if excludeGroupSlug != "" && fg.Slug == Slugify(excludeGroupSlug) {
			continue
		}
		entry := acfCloneGroupEntry{
			Slug:  fg.Slug,
			Key:   fg.Key,
			Title: fg.Title,
		}
		for _, f := range fg.Fields {
			if !IsLayoutOnlyFieldType(f.Type) && f.Name != "" {
				entry.Fields = append(entry.Fields, FieldOption{Value: fg.Slug + ":" + f.Name, Label: fg.Title + " → " + f.Label + " (" + f.Name + ")"})
			}
		}
		cat.FieldGroups = append(cat.FieldGroups, entry)
	}
	return cat
}

// --- Interactive Zero-Dependency SVG Entity-Relationship & Schema Graph (/admin/acf/schema-graph) ---

func (p *Panel) renderACFSchemaGraphBody(tenantID string) string {
	snap := p.BuildSchemaGraph(tenantID)
	snapJSON, _ := json.Marshal(snap)

	var b strings.Builder
	b.WriteString(renderACFStudioNavTabs(p.prefix, "schema-graph"))
	b.WriteString(`<div class="rg-studio-head-row"><h1 class="wp-heading-inline">Interactive Schema &amp; Relationship Graph</h1>`)
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/acf/field-groups/new">+ New Field Group</a>`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/acf/post-types">+ New Post Type</a>`, html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<a class="page-title-action" href="%s/acf/taxonomies">+ New Taxonomy</a>`, html.EscapeString(p.prefix))
	b.WriteString(`</div><hr class="wp-header-end">`)

	b.WriteString(`<p class="description">Click any entity, taxonomy, field group, or front-end form node to inspect fields, cardinality, live entry counts, and 1-click actions. Filter by domain or search below.</p>`)

	// Filter Toolbar
	b.WriteString(`<div class="rg-schema-graph-toolbar" data-rg-schema-graph-toolbar="true">`)
	b.WriteString(`<label class="screen-reader-text" for="rg-sg-search">Filter schema nodes</label>`)
	b.WriteString(`<input id="rg-sg-search" type="search" class="regular-text" placeholder="Filter nodes, fields, or relationships..." data-rg-sg-filter="true">`)
	b.WriteString(`<div class="rg-sg-legend" aria-label="Graph legend">`)
	b.WriteString(`<span class="rg-sg-pill rg-sg-kind-post_type">Post Types</span>`)
	b.WriteString(`<span class="rg-sg-pill rg-sg-kind-field_group">Field Groups</span>`)
	b.WriteString(`<span class="rg-sg-pill rg-sg-kind-taxonomy">Taxonomies</span>`)
	b.WriteString(`<span class="rg-sg-pill rg-sg-kind-options_page">Options &amp; Forms</span>`)
	b.WriteString(`<span class="rg-sg-pill rg-sg-kind-meta_target">Object Meta &amp; Resources</span>`)
	b.WriteString(`</div></div>`)

	// Compute deterministic multi-column SVG layout (4 columns: Taxonomies & Forms | Post Types | Field Groups | Meta Targets & Resources)
	type positionedNode struct {
		Node SchemaGraphNode
		X    int
		Y    int
	}
	cols := [4][]SchemaGraphNode{}
	for _, n := range snap.Nodes {
		switch n.Kind {
		case "taxonomy", "public_form":
			cols[0] = append(cols[0], n)
		case "post_type", "options_page":
			cols[1] = append(cols[1], n)
		case "field_group":
			cols[2] = append(cols[2], n)
		default:
			cols[3] = append(cols[3], n)
		}
	}

	const (
		nodeW  = 220
		nodeH  = 66
		colGap = 280
		rowGap = 88
		padX   = 28
		padY   = 36
	)
	posMap := make(map[string]positionedNode, len(snap.Nodes))
	var orderedPos []positionedNode
	maxRows := 1
	for cIdx := range cols {
		if len(cols[cIdx]) > maxRows {
			maxRows = len(cols[cIdx])
		}
		for rIdx, n := range cols[cIdx] {
			pn := positionedNode{
				Node: n,
				X:    padX + cIdx*colGap,
				Y:    padY + rIdx*rowGap,
			}
			posMap[n.ID] = pn
			orderedPos = append(orderedPos, pn)
		}
	}
	svgW := padX*2 + 3*colGap + nodeW
	svgH := max(360, padY*2+maxRows*rowGap)

	fmt.Fprintf(&b, `<div class="rg-schema-graph-layout" data-rg-schema-graph="true" data-rg-schema-json="%s">`, html.EscapeString(string(snapJSON)))
	b.WriteString(`<div class="rg-schema-svg-stage">`)
	fmt.Fprintf(&b, `<svg class="rg-schema-svg" viewBox="0 0 %d %d" width="%d" height="%d" role="img" aria-label="Content architecture entity-relationship diagram">`, svgW, svgH, svgW, svgH)
	b.WriteString(`<defs>`)
	b.WriteString(`<marker id="rg-arrow-rel" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse"><path d="M 0 1 L 10 5 L 0 9 z" class="rg-sg-marker"/></marker>`)
	b.WriteString(`</defs>`)

	// Column headers inside SVG
	colTitles := [4]string{"Taxonomies & Forms", "Post Types & Options", "Field Groups & Meta Boxes", "Universal Meta & Resources"}
	for ci, ct := range colTitles {
		hx := padX + ci*colGap
		fmt.Fprintf(&b, `<text x="%d" y="20" class="rg-sg-col-title">%s</text>`, hx, html.EscapeString(ct))
	}

	// Render Bezier Edges first (underneath nodes)
	for _, edge := range snap.Edges {
		src, okS := posMap[edge.From]
		dst, okD := posMap[edge.To]
		if !okS || !okD {
			continue
		}
		x1 := src.X + nodeW
		y1 := src.Y + nodeH/2
		x2 := dst.X
		y2 := dst.Y + nodeH/2
		if src.X > dst.X {
			x1 = src.X
			x2 = dst.X + nodeW
		} else if src.X == dst.X {
			x1 = src.X + nodeW
			x2 = dst.X + nodeW
		}
		dx := int(math.Max(48, math.Abs(float64(x2-x1))*0.45))
		cx1 := x1 + dx
		cx2 := x2 - dx
		if src.X > dst.X {
			cx1 = x1 - dx
			cx2 = x2 + dx
		} else if src.X == dst.X {
			cx1 = x1 + 64
			cx2 = x2 + 64
		}
		edgeClass := "rg-sg-edge rg-sg-edge-" + Slugify(edge.Kind)
		markerStart := ""
		if edge.Bidirectional {
			markerStart = ` marker-start="url(#rg-arrow-rel)"`
		}
		fmt.Fprintf(&b, `<g class="rg-sg-edge-group" data-sg-from="%s" data-sg-to="%s">`,
			html.EscapeString(edge.From), html.EscapeString(edge.To))
		fmt.Fprintf(&b, `<path d="M %d %d C %d %d, %d %d, %d %d" class="%s" marker-end="url(#rg-arrow-rel)"%s/>`,
			x1, y1, cx1, y1, cx2, y2, x2, y2, edgeClass, markerStart)
		midX := (x1 + x2) / 2
		midY := (y1+y2)/2 - 5
		badgeTxt := edge.Cardinality
		if edge.HasPivot {
			badgeTxt += " · pivot"
		}
		if badgeTxt != "" {
			fmt.Fprintf(&b, `<text x="%d" y="%d" text-anchor="middle" class="rg-sg-edge-label">%s</text>`,
				midX, midY, html.EscapeString(badgeTxt))
		}
		b.WriteString(`</g>`)
	}

	// Render Focusable Interactive Nodes
	for _, pn := range orderedPos {
		n := pn.Node
		nodeCls := "rg-sg-node rg-sg-node-" + Slugify(n.Kind)
		searchHaystack := strings.ToLower(n.Title + " " + n.Slug + " " + strings.Join(n.Fields, " "))
		fmt.Fprintf(&b, `<g class="%s" tabindex="0" role="button" aria-label="%s (%s, %d entries)" data-rg-sg-node="%s" data-rg-sg-haystack="%s">`,
			nodeCls, html.EscapeString(n.Title), html.EscapeString(n.Kind), n.EntryCount, html.EscapeString(n.ID), html.EscapeString(searchHaystack))
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" rx="8" class="rg-sg-node-box"/>`, pn.X, pn.Y, nodeW, nodeH)
		fmt.Fprintf(&b, `<text x="%d" y="%d" class="rg-sg-node-title">%s</text>`,
			pn.X+12, pn.Y+24, html.EscapeString(truncateRunes(n.Title, 24)))
		metaLine := n.Subtitle
		if n.EntryCount > 0 {
			metaLine = fmt.Sprintf("%s · %d entries", metaLine, n.EntryCount)
		}
		fmt.Fprintf(&b, `<text x="%d" y="%d" class="rg-sg-node-sub">%s</text>`,
			pn.X+12, pn.Y+44, html.EscapeString(truncateRunes(metaLine, 30)))
		if len(n.Badges) > 0 {
			fmt.Fprintf(&b, `<text x="%d" y="%d" class="rg-sg-node-badge">%s</text>`,
				pn.X+12, pn.Y+58, html.EscapeString(truncateRunes(strings.Join(n.Badges, " · "), 32)))
		}
		b.WriteString(`</g>`)
	}
	b.WriteString(`</svg></div>`)

	// Right Click-to-Inspect Drawer
	b.WriteString(`<aside class="postbox rg-schema-inspector" aria-label="Selected Schema Node Inspector" data-rg-sg-inspector="true">`)
	b.WriteString(renderPostboxHeader("Node Details & Quick Actions"))
	b.WriteString(`<div class="inside" data-rg-sg-inspector-body="true">`)
	if len(snap.Nodes) > 0 {
		first := snap.Nodes[0]
		fmt.Fprintf(&b, `<h3 class="rg-sg-insp-title">%s</h3><p class="description"><code>%s</code> &middot; %d entries</p>`,
			html.EscapeString(first.Title), html.EscapeString(first.Slug), first.EntryCount)
		b.WriteString(`<div class="rg-sg-actions">`)
		if first.EditURL != "" {
			fmt.Fprintf(&b, `<a class="button button-primary button-small" href="%s">Configure</a> `, html.EscapeString(first.EditURL))
		}
		for _, qa := range first.QuickActions {
			fmt.Fprintf(&b, `<a class="button button-small" href="%s">%s</a> `, html.EscapeString(qa.Href), html.EscapeString(qa.Label))
		}
		b.WriteString(`</div>`)
	} else {
		b.WriteString(`<p class="description">Select any node in the graph to inspect its fields, relationships, and 1-click actions.</p>`)
	}
	b.WriteString(`</div></aside></div>`)
	return b.String()
}

// --- Front-End Content Submission Forms Studio (/admin/acf/forms) ---

func (p *Panel) renderACFPublicFormsStudioBody(tenantID string, edit *PublicSubmissionFormSpec, csrfToken string) string {
	base := p.prefix + "/acf/forms"
	forms := p.PublicSubmissionForms(tenantID)
	cpts := p.ContentTypes()
	fgs := p.FieldGroups(tenantID)
	txs := p.Taxonomies()

	var b strings.Builder
	b.WriteString(renderACFStudioNavTabs(p.prefix, "forms"))
	b.WriteString(`<h1 class="wp-heading-inline">Front-End Content Submission Forms</h1><hr class="wp-header-end">`)
	b.WriteString(`<p class="description">Build secure, CSRF- &amp; honeypot-protected front-end forms (surpassing <code>acf_form()</code>) that validate structured Field Groups and create or update CPT entries in moderation queues.</p>`)

	b.WriteString(`<div id="col-container" class="wp-clearfix"><div id="col-left"><div class="col-wrap"><div class="form-wrap">`)
	if edit != nil {
		fmt.Fprintf(&b, `<h2>Edit Front-End Form: %s</h2>`, html.EscapeString(edit.Title))
	} else {
		b.WriteString(`<h2>Add New Front-End Form</h2>`)
	}
	fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s">`, html.EscapeString(base), html.EscapeString(csrfToken))

	pf := PublicSubmissionFormSpec{
		PostType:        "post",
		DefaultStatus:   StatusInReview,
		IncludeTitle:    true,
		TitleLabel:      "Entry Title",
		SubmitLabel:     "Submit Entry",
		SuccessMessage:  "Thank you — your submission has been received for review.",
		RateLimitPerMin: 15,
		Active:          true,
	}
	if edit != nil {
		pf = *edit
	}

	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="pf-title">Form Title *</label><input id="pf-title" type="text" name="title" value="%s" placeholder="e.g. Community Event Submission" required></div>`, html.EscapeString(pf.Title))
	fmt.Fprintf(&b, `<div class="form-field form-required"><label for="pf-slug">Form Slug *</label><input id="pf-slug" type="text" name="slug" value="%s" placeholder="e.g. submit-event" autocorrect="off" autocapitalize="none" spellcheck="false" required></div>`, html.EscapeString(pf.Slug))
	fmt.Fprintf(&b, `<div class="form-field"><label for="pf-desc">Description</label><textarea id="pf-desc" name="description" rows="2">%s</textarea></div>`, html.EscapeString(pf.Description))

	b.WriteString(`<div class="form-field"><label for="pf-cpt">Target Post Type</label><select id="pf-cpt" name="post_type">`)
	for _, ct := range cpts {
		sel := ""
		if ct.Slug == pf.PostType {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(ct.Slug), sel, html.EscapeString(ct.Title), html.EscapeString(ct.Slug))
	}
	b.WriteString(`</select></div>`)

	b.WriteString(`<div class="form-field"><label for="pf-status">Submitted Entry Moderation Status</label><select id="pf-status" name="default_status">`)
	for _, st := range [][2]string{{"in_review", "Pending Review (Moderation Queue)"}, {"draft", "Draft"}, {"published", "Published Immediately"}} {
		sel := ""
		if string(pf.DefaultStatus) == st[0] {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, st[0], sel, st[1])
	}
	b.WriteString(`</select></div>`)

	if len(fgs) > 0 {
		b.WriteString(`<fieldset class="rg-acf-fieldset"><legend>Attached Field Groups</legend>`)
		for _, fg := range fgs {
			chk := ""
			if slices.Contains(pf.FieldGroupSlugs, fg.Slug) {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="field_group_slugs" value="%s"%s> %s (<code>%s</code>)</label><br>`,
				html.EscapeString(fg.Slug), chk, html.EscapeString(fg.Title), html.EscapeString(fg.Slug))
		}
		b.WriteString(`</fieldset>`)
	}

	if len(txs) > 0 {
		b.WriteString(`<fieldset class="rg-acf-fieldset"><legend>Include Taxonomy Pickers</legend>`)
		for _, tx := range txs {
			chk := ""
			if slices.Contains(pf.IncludeTaxonomies, tx.Slug) {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="include_taxonomies" value="%s"%s> %s</label> `,
				html.EscapeString(tx.Slug), chk, html.EscapeString(tx.Title))
		}
		b.WriteString(`</fieldset>`)
	}

	b.WriteString(`<fieldset class="rg-acf-fieldset"><legend>Core Fields &amp; Access Rules</legend>`)
	for _, flag := range []struct {
		name    string
		label   string
		checked bool
	}{
		{"active", "Active (accept submissions)", pf.Active},
		{"include_title", "Include Title Input", pf.IncludeTitle},
		{"include_excerpt", "Include Summary / Excerpt", pf.IncludeExcerpt},
		{"include_body", "Include Body Content", pf.IncludeBody},
		{"require_auth", "Require Authenticated User", pf.RequireAuth},
		{"allow_edit_own", "Allow Authenticated Authors to Edit Own Entries", pf.AllowEditOwn},
	} {
		chk := ""
		if flag.checked {
			chk = " checked"
		}
		fmt.Fprintf(&b, `<label class="inline-check-label"><input type="checkbox" name="%s" value="true"%s> %s</label><br>`, flag.name, chk, flag.label)
	}
	b.WriteString(`</fieldset>`)

	fmt.Fprintf(&b, `<div class="form-field"><label for="pf-btn">Submit Button Label</label><input id="pf-btn" type="text" name="submit_label" value="%s"></div>`, html.EscapeString(pf.SubmitLabel))
	fmt.Fprintf(&b, `<div class="form-field"><label for="pf-msg">Success Notice</label><input id="pf-msg" type="text" name="success_message" value="%s"></div>`, html.EscapeString(pf.SuccessMessage))
	fmt.Fprintf(&b, `<div class="form-field"><label for="pf-rate">Rate Limit (submissions / minute / IP)</label><input id="pf-rate" type="number" class="small-text" name="rate_limit_per_min" min="1" max="600" value="%d"></div>`, pf.RateLimitPerMin)
	b.WriteString(`<p class="submit"><button type="submit" class="button button-primary">Save Front-End Form</button></p></form></div></div></div>`)

	b.WriteString(`<div id="col-right"><div class="col-wrap">`)
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th scope="col" class="column-primary">Form</th><th scope="col">Target CPT</th><th scope="col">Public URL &amp; Embed</th><th scope="col">Security</th></tr></thead><tbody>`)
	if len(forms) == 0 {
		b.WriteString(`<tr class="no-items"><td colspan="4">No front-end submission forms configured yet.</td></tr>`)
	}
	for _, fm := range forms {
		pubHref := p.prefix + "/public-content-forms/" + url.PathEscape(fm.Slug)
		secSummary := fmt.Sprintf("CSRF + Honeypot + %d/min", fm.RateLimitPerMin)
		if fm.RequireAuth {
			secSummary = "Auth Required · " + secSummary
		}
		b.WriteString(`<tr>`)
		fmt.Fprintf(&b, `<td class="column-primary"><strong><a class="row-title" href="%s?edit=%s">%s</a></strong>`,
			html.EscapeString(base), url.QueryEscape(fm.Slug), html.EscapeString(fm.Title))
		b.WriteString(`<div class="row-actions">`)
		fmt.Fprintf(&b, `<span class="edit"><a href="%s?edit=%s">Configure</a> | </span>`, html.EscapeString(base), url.QueryEscape(fm.Slug))
		fmt.Fprintf(&b, `<span class="view"><a href="%s" target="_blank" rel="noopener">Open Live Form</a> | </span>`, html.EscapeString(pubHref))
		fmt.Fprintf(&b, `<span class="trash"><form method="post" action="%s/%s/delete" class="inline-form"><input type="hidden" name="_csrf" value="%s"><button type="submit" class="button-link button-link-delete">Delete</button></form></span>`,
			html.EscapeString(base), url.PathEscape(fm.Slug), html.EscapeString(csrfToken))
		b.WriteString(`</div></td>`)
		fmt.Fprintf(&b, `<td><code>%s</code> &rarr; <span class="rg-badge">%s</span></td>`, html.EscapeString(fm.PostType), html.EscapeString(string(fm.DefaultStatus)))
		fmt.Fprintf(&b, `<td><code>%s</code><br><span class="description">Template token: <code>{{ form %q }}</code></span></td>`, html.EscapeString(pubHref), fm.Slug)
		fmt.Fprintf(&b, `<td>%s</td></tr>`, html.EscapeString(secSummary))
	}
	b.WriteString(`</tbody></table></div></div></div>`)
	return b.String()
}

// --- Upgraded Sync, Schema Impact Analyzer, Safe Field Migrations, WP Importer & Codegen (/admin/acf/tools) ---

func (p *Panel) renderACFToolsV11Body(
	tenantID, jsonDir string,
	statuses []ACFLocalJSONItemStatus,
	bundleJSON, goStructs, openAPIJSON string,
	impact *SchemaImpactReport,
	migRep *FieldMigrationReport,
	wpImpRep *PluginSchemaImportReport,
	csrfToken string,
) string {
	base := p.prefix + "/acf/tools"
	groups := p.FieldGroups(tenantID)

	var b strings.Builder
	b.WriteString(renderACFStudioNavTabs(p.prefix, "tools"))
	b.WriteString(`<h1 class="wp-heading-inline">Sync, Safe Migrations, Importers &amp; Codegen</h1><hr class="wp-header-end">`)

	if migRep != nil {
		modeLbl := "Applied"
		if migRep.DryRun {
			modeLbl = "Dry-Run Preview"
		}
		fmt.Fprintf(&b, `<div class="notice notice-info" role="status"><p><strong>Field Migration (%s):</strong> <code>%s.%s</code> &rarr; <code>%s</code> (<code>%s</code> &rarr; <code>%s</code>) &middot; Content migrated: %d &middot; Revisions: %d &middot; Object Meta: %d`,
			modeLbl, html.EscapeString(migRep.GroupSlug), html.EscapeString(migRep.OldName), html.EscapeString(migRep.NewName),
			html.EscapeString(migRep.OldType), html.EscapeString(migRep.NewType),
			migRep.ContentMigrated, migRep.RevisionsMigrated, migRep.ObjectMetaUpdated)
		if migRep.SafetyBackupID != "" {
			fmt.Fprintf(&b, ` &middot; Safety Backup: <code>%s</code>`, html.EscapeString(migRep.SafetyBackupID))
		}
		b.WriteString(`</p></div>`)
	}
	if wpImpRep != nil {
		modeLbl := "Imported"
		if wpImpRep.DryRun {
			modeLbl = "Dry-Run Validated"
		}
		fmt.Fprintf(&b, `<div class="notice notice-success" role="status"><p><strong>Plugin Schema %s (%s):</strong> %d CPT(s), %d Taxonomy(s), %d Field Group(s).</p></div>`,
			modeLbl, html.EscapeString(wpImpRep.DetectedFormat),
			len(wpImpRep.ContentTypesImported), len(wpImpRep.TaxonomiesImported), len(wpImpRep.FieldGroupsImported))
	}

	b.WriteString(`<div class="metabox-holder rg-grid-2">`)

	// 1. Live Schema Impact Analyzer & Safe Field Migration Engine
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Schema Impact Analyzer & Safe Field Migration"))
	b.WriteString(`<div class="inside">`)
	b.WriteString(`<p class="description">Inspect stored records, template bindings, formulas, conditions, and clones referencing any field before renaming or converting its type (automatically snapshots a V10 safety backup).</p>`)

	fmt.Fprintf(&b, `<form method="get" action="%s" class="rg-inline-tool-form">`, html.EscapeString(base))
	b.WriteString(`<label for="imp-group">Field Group</label> <select id="imp-group" name="impact_group">`)
	for _, fg := range groups {
		sel := ""
		if impact != nil && impact.GroupSlug == fg.Slug {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(fg.Slug), sel, html.EscapeString(fg.Title), html.EscapeString(fg.Slug))
	}
	b.WriteString(`</select> `)
	impField := ""
	if impact != nil {
		impField = impact.FieldName
	}
	fmt.Fprintf(&b, `<label for="imp-field">Field Name</label> <input id="imp-field" type="text" class="regular-text" name="impact_field" value="%s" placeholder="e.g. sla_target"> `, html.EscapeString(impField))
	b.WriteString(`<button type="submit" class="button">Analyze Impact</button></form>`)

	if impact != nil && impact.FieldName != "" {
		safeBadge := "In Use (Review Dependencies)"
		if impact.SafeToDelete {
			safeBadge = "Safe to Rename / Delete (0 active references)"
		}
		b.WriteString(`<div class="rg-impact-summary">`)
		fmt.Fprintf(&b, `<p><strong>Status for <code>%s.%s</code>:</strong> %s</p>`,
			html.EscapeString(impact.GroupSlug), html.EscapeString(impact.FieldName), html.EscapeString(safeBadge))
		fmt.Fprintf(&b, `<ul><li>Content items: <strong>%d</strong> &middot; Term meta: <strong>%d</strong> &middot; User meta: <strong>%d</strong> &middot; Comment meta: <strong>%d</strong></li>`,
			impact.ContentRecordsCount, impact.TermMetaCount, impact.UserMetaCount, impact.CommentMetaCount)
		if len(impact.TemplateReferences) > 0 {
			fmt.Fprintf(&b, `<li>Templates / Blocks: <code>%s</code></li>`, html.EscapeString(strings.Join(impact.TemplateReferences, ", ")))
		}
		if len(impact.FormulaReferences) > 0 {
			fmt.Fprintf(&b, `<li>Formulas: <code>%s</code></li>`, html.EscapeString(strings.Join(impact.FormulaReferences, ", ")))
		}
		if len(impact.ConditionReferences) > 0 {
			fmt.Fprintf(&b, `<li>Conditional rules: <code>%s</code></li>`, html.EscapeString(strings.Join(impact.ConditionReferences, ", ")))
		}
		b.WriteString(`</ul></div>`)
	}

	b.WriteString(`<hr>`)
	fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="tool_action" value="migrate_field">`,
		html.EscapeString(base), html.EscapeString(csrfToken))
	b.WriteString(`<div class="rg-acf-fields-grid">`)
	b.WriteString(`<div class="rg-acf-field rg-acf-w-50"><label for="mig-grp">Group Slug</label><select id="mig-grp" name="group_slug">`)
	for _, fg := range groups {
		fmt.Fprintf(&b, `<option value="%s">%s (%s)</option>`, html.EscapeString(fg.Slug), html.EscapeString(fg.Title), html.EscapeString(fg.Slug))
	}
	b.WriteString(`</select></div>`)
	b.WriteString(`<div class="rg-acf-field rg-acf-w-50"><label for="mig-old">Current Field Name</label><input id="mig-old" type="text" name="old_name" placeholder="old_field_name" required></div>`)
	b.WriteString(`<div class="rg-acf-field rg-acf-w-50"><label for="mig-new">New Field Name (optional)</label><input id="mig-new" type="text" name="new_name" placeholder="new_field_name"></div>`)
	b.WriteString(`<div class="rg-acf-field rg-acf-w-50"><label for="mig-type">Convert Field Type</label><select id="mig-type" name="new_type"><option value="">— Keep Current Type —</option>`)
	for _, ft := range AllACFFieldTypes() {
		if !IsLayoutOnlyFieldType(ACFFieldType(ft.Value)) {
			fmt.Fprintf(&b, `<option value="%s">%s</option>`, html.EscapeString(ft.Value), html.EscapeString(ft.Label))
		}
	}
	b.WriteString(`</select></div></div>`)
	b.WriteString(`<p class="submit"><button type="submit" name="dry_run" value="true" class="button">Dry-Run Preview</button> <button type="submit" name="dry_run" value="false" class="button button-primary">Backup &amp; Migrate Field</button></p></form>`)
	b.WriteString(`</div></div>`)

	// 2. Clean-Room WordPress ACF Pro JSON & CPT UI JSON Importer
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Import WordPress ACF Pro / CPT UI JSON"))
	b.WriteString(`<div class="inside">`)
	b.WriteString(`<p class="description">Zero-dependency clean-room converter for ACF Pro Field Group / CPT / Taxonomy JSON exports and CPT UI JSON exports.</p>`)
	fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="tool_action" value="import_wp_json">`,
		html.EscapeString(base), html.EscapeString(csrfToken))
	b.WriteString(`<label for="wp-plugin-json"><strong>Paste ACF Pro or CPT UI JSON</strong></label>`)
	b.WriteString(`<textarea id="wp-plugin-json" name="wp_schema_json" rows="7" class="large-text code" spellcheck="false" placeholder="{&quot;key&quot;:&quot;group_...&quot;,&quot;title&quot;:&quot;...&quot;,&quot;fields&quot;:[...]}"></textarea>`)
	b.WriteString(`<p class="submit"><button type="submit" name="dry_run" value="true" class="button">Dry-Run Inspect</button> <button type="submit" name="dry_run" value="false" class="button button-primary">Import Schemas</button></p></form>`)
	b.WriteString(`</div></div>`)

	// 3. Local JSON Git Synchronization
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Local JSON Git Synchronization"))
	b.WriteString(`<div class="inside">`)
	if jsonDir != "" {
		fmt.Fprintf(&b, `<p class="description">Active Local JSON directory: <code>%s</code></p>`, html.EscapeString(jsonDir))
	} else {
		b.WriteString(`<p class="description">Configure <code>Config.ACFJSONDir</code> or <code>Config.DataDir</code> to persist individual <code>group_*.json</code> files for Git review.</p>`)
	}
	b.WriteString(`<table class="wp-list-table widefat fixed striped"><thead><tr><th>File</th><th>Title</th><th>Sync Status</th></tr></thead><tbody>`)
	if len(statuses) == 0 {
		b.WriteString(`<tr><td colspan="3">No field groups registered yet.</td></tr>`)
	}
	for _, st := range statuses {
		fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td>%s</td><td><strong>%s</strong></td></tr>`,
			html.EscapeString(st.Filename), html.EscapeString(st.Title), html.EscapeString(st.Status))
	}
	b.WriteString(`</tbody></table>`)
	fmt.Fprintf(&b, `<p class="submit"><form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="tool_action" value="sync_export"><button type="submit" class="button button-primary">Write All to Local JSON</button></form> `,
		html.EscapeString(base), html.EscapeString(csrfToken))
	fmt.Fprintf(&b, `<form method="post" action="%s" class="inline-form"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="tool_action" value="sync_import"><button type="submit" class="button">Import from Local JSON</button></form></p>`,
		html.EscapeString(base), html.EscapeString(csrfToken))
	b.WriteString(`</div></div>`)

	// 4. Portable RawGo Schema Bundle
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Portable Schema Bundle & OpenAPI 3.1"))
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<p><a class="button button-primary" href="%s/api/acf/schema-export">Download Schema Bundle</a> <a class="button" href="%s/api/acf/go-types?download=1">Download Go Structs (<code>.go</code>)</a> <a class="button" href="%s/api/acf/openapi.json" target="_blank" rel="noopener">OpenAPI 3.1 JSON</a></p>`,
		html.EscapeString(p.prefix), html.EscapeString(p.prefix), html.EscapeString(p.prefix))
	fmt.Fprintf(&b, `<form method="post" action="%s"><input type="hidden" name="_csrf" value="%s"><input type="hidden" name="tool_action" value="import_bundle">`,
		html.EscapeString(base), html.EscapeString(csrfToken))
	fmt.Fprintf(&b, `<label for="acf-bundle-input"><strong>RawGo Schema Bundle JSON</strong></label><textarea id="acf-bundle-input" name="bundle_json" rows="6" class="large-text code" spellcheck="false">%s</textarea>`, html.EscapeString(bundleJSON))
	b.WriteString(`<p class="submit"><button type="submit" class="button">Import Schema Bundle</button></p></form></div></div>`)
	b.WriteString(`</div>`)

	// Generated Go Domain Structs + OpenAPI 3.1 Preview
	b.WriteString(`<div class="metabox-holder rg-grid-2">`)
	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Generated Go Domain Structs (Discriminated Unions + Pivots)"))
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<textarea id="acf-tools-go-code" rows="12" class="large-text code" readonly>%s</textarea>`, html.EscapeString(goStructs))
	b.WriteString(`<p><button type="button" class="button" data-rg-copy-target="acf-tools-go-code">Copy Go Types to Clipboard</button></p></div></div>`)

	b.WriteString(`<div class="postbox">`)
	b.WriteString(renderPostboxHeader("Generated OpenAPI 3.1.0 + JSON Schema 2020-12"))
	b.WriteString(`<div class="inside">`)
	fmt.Fprintf(&b, `<textarea id="acf-tools-openapi-code" rows="12" class="large-text code" readonly>%s</textarea>`, html.EscapeString(openAPIJSON))
	b.WriteString(`<p><button type="button" class="button" data-rg-copy-target="acf-tools-openapi-code">Copy OpenAPI 3.1 Spec</button></p></div></div>`)
	b.WriteString(`</div>`)
	return b.String()
}

// --- Universal Object Meta Box Renderer (Posts, Terms, Users, Profile, Media, Comments, Menus, Resources) ---

func (p *Panel) renderUniversalObjectMetaBoxesHTML(
	ctx context.Context,
	pr *Principal,
	screenKey string,
	target ObjectMetaTarget,
	values Record,
	verr *ValidationError,
	formID string,
	contextFilter string, // "" = all non-side, or specific MetaBoxContext
) string {
	tid := target.TenantID
	if tid == "" {
		tid = effectiveTenantID(pr, true)
		target.TenantID = tid
	}
	mctx := matchContextForObjectTarget(target, pr)
	boxes := p.ResolveScreenMetaBoxes(ctx, pr, screenKey, mctx, target, values)
	if len(boxes) == 0 {
		return ""
	}
	media, _ := p.media.List(ctx, tid, "")
	terms := p.listTerms(tid, "")
	allContent := p.ListContent(tid, "", "", "")
	var authors []UserAccount
	if p.cms != nil {
		p.cms.mu.RLock()
		for _, u := range p.cms.Users {
			if tid == "" || u.TenantID == "" || u.TenantID == tid {
				authors = append(authors, u.PublicView())
			}
		}
		p.cms.mu.RUnlock()
	}

	formAttr := ""
	if formID != "" {
		formAttr = fmt.Sprintf(` form="%s"`, html.EscapeString(formID))
	}

	var b strings.Builder
	for _, box := range boxes {
		if box.Hidden {
			continue
		}
		if contextFilter == "" {
			if box.Context == MetaBoxSide || box.Context == MetaBoxQuickEdit || box.Context == MetaBoxBulkEdit {
				continue
			}
		} else if string(box.Context) != contextFilter {
			continue
		}

		openAttr := " open"
		if box.Collapsed {
			openAttr = ""
		}
		if box.Style == "seamless" {
			fmt.Fprintf(&b, `<div id="metabox-%s" class="rg-acf-seamless" data-rg-metabox-id="%s" data-rg-screen-key="%s">`,
				html.EscapeString(box.ID), html.EscapeString(box.ID), html.EscapeString(screenKey))
			if len(box.Fields) > 0 {
				b.WriteString(renderACFFieldSliceWithOrganizersHTML(box.ID, box.Fields, values, verr, pr, media, terms, allContent, authors, formAttr))
			}
			if box.CustomHTML != "" {
				b.WriteString(box.CustomHTML)
			}
			b.WriteString(`</div>`)
			continue
		}

		fmt.Fprintf(&b, `<details id="metabox-%s" class="postbox rg-acf-postbox rg-collapsible-metabox" data-rg-metabox-id="%s" data-rg-screen-key="%s"%s>`,
			html.EscapeString(box.ID), html.EscapeString(box.ID), html.EscapeString(screenKey), openAttr)
		fmt.Fprintf(&b, `<summary class="postbox-header"><span class="hndle">%s</span></summary>`, html.EscapeString(box.Title))
		b.WriteString(`<div class="inside">`)
		if box.Description != "" {
			fmt.Fprintf(&b, `<p class="description rg-acf-group-desc">%s</p>`, html.EscapeString(box.Description))
		}
		if len(box.Fields) > 0 {
			b.WriteString(renderACFFieldSliceWithOrganizersHTML(box.ID, box.Fields, values, verr, pr, media, terms, allContent, authors, formAttr))
		}
		if box.CustomHTML != "" {
			b.WriteString(box.CustomHTML)
		}
		b.WriteString(`</div></details>`)
	}
	return b.String()
}

func (p *Panel) extractUniversalObjectMetaFromRequest(r *http.Request, pr *Principal, target ObjectMetaTarget) map[string]any {
	tid := target.TenantID
	if tid == "" {
		tid = effectiveTenantID(pr, true)
		target.TenantID = tid
	}
	mctx := matchContextForObjectTarget(target, pr)
	screenKey := target.Kind
	if target.Subtype != "" {
		screenKey += ":" + target.Subtype
	}
	groups := append(p.MatchFieldGroups(mctx), p.metaBoxFieldGroupsForContext(screenKey, mctx)...)
	if len(groups) == 0 {
		return nil
	}
	return extractACFFormValues(r, groups)
}

// --- V11 Advanced Field Type SSR Controls, Form Extractors & List Table Formatters ---

func renderV11SpecialACFFieldControl(
	b *strings.Builder,
	domID, inputName, errID, formAttr, reqAttr, disabledAttr, ariaInvalid string,
	f ACFFieldSpec,
	val any,
	values Record,
	canEdit bool,
) bool {
	switch f.Type {
	case ACFComputed:
		compStr := strOrEmpty(val)
		if compStr == "" && f.Formula != "" {
			if res, err := EvaluateComputedFormula(f.Formula, values); err == nil && res != nil {
				compStr = fmt.Sprint(res)
			}
		}
		fmt.Fprintf(b, `<div class="rg-acf-computed-box" data-rg-acf-computed="%s" data-acf-formula="%s">`,
			html.EscapeString(f.Name), html.EscapeString(f.Formula))
		fmt.Fprintf(b, `<output id="%s" class="rg-acf-computed-val" data-rg-acf-computed-out="true">%s</output>`,
			html.EscapeString(domID), html.EscapeString(firstNonEmpty(compStr, "—")))
		fmt.Fprintf(b, `<span class="description">Formula: <code>%s</code></span></div>`, html.EscapeString(f.Formula))
		return true

	case ACFColorToken:
		m := decodeMapAny(val)
		tok := firstNonEmpty(strOrEmpty(m["token"]), strOrEmpty(val))
		hexVal := firstNonEmpty(strOrEmpty(m["hex"]), "#2271b1")
		if strings.HasPrefix(tok, "#") {
			hexVal = tok
			tok = "custom"
		}
		ratio, _ := ComputeWCAGContrastRatio(hexVal, "#ffffff")
		wcag := WCAGContrastLevel(ratio)
		rawJ, _ := json.Marshal(map[string]any{"token": firstNonEmpty(tok, "primary"), "hex": hexVal})

		fmt.Fprintf(b, `<div class="rg-acf-color-token" data-rg-acf-color-token="%s">`, html.EscapeString(f.Name))
		fmt.Fprintf(b, `<input type="hidden" name="acf_json[%s]" value="%s" data-rg-color-token-json="true"%s>`,
			html.EscapeString(f.Name), html.EscapeString(string(rawJ)), formAttr)
		// Zero-inline-style SVG swatch using SVG presentation attribute `fill`!
		fmt.Fprintf(b, `<svg class="rg-color-swatch-svg" width="22" height="22" viewBox="0 0 22 22" aria-hidden="true"><rect width="22" height="22" rx="4" fill="%s" data-rg-color-rect="true"/></svg>`,
			html.EscapeString(sanitizeHexAttr(hexVal)))
		fmt.Fprintf(b, `<select id="%s" data-rg-color-token-select="true"%s>`, html.EscapeString(domID), disabledAttr)
		for _, preset := range [][2]string{
			{"primary", "Theme Primary"},
			{"contrast", "Theme Contrast"},
			{"surface", "Theme Surface"},
			{"muted", "Theme Muted"},
			{"base", "Theme Base"},
			{"custom", "Custom Hex Color"},
		} {
			sel := ""
			if strings.EqualFold(tok, preset[0]) {
				sel = " selected"
			}
			fmt.Fprintf(b, `<option value="%s"%s>%s</option>`, preset[0], sel, preset[1])
		}
		b.WriteString(`</select> `)
		fmt.Fprintf(b, `<input type="color" value="%s" aria-label="%s hex color" data-rg-color-hex="true"%s> `,
			html.EscapeString(sanitizeHexAttr(hexVal)), html.EscapeString(f.Label), disabledAttr)
		fmt.Fprintf(b, `<span class="rg-badge" data-rg-color-wcag="true">WCAG %s (%.2f:1)</span></div>`,
			html.EscapeString(wcag), ratio)
		return true

	case ACFIcon:
		curSlug := Slugify(strOrEmpty(val))
		fmt.Fprintf(b, `<div class="rg-acf-icon-picker" data-rg-acf-icon-picker="%s">`, html.EscapeString(f.Name))
		fmt.Fprintf(b, `<span class="rg-acf-icon-preview" data-rg-icon-preview="true">%s</span>`, RenderIconSVG(firstNonEmpty(curSlug, "layers"), 20))
		fmt.Fprintf(b, `<select id="%s" name="%s" data-acf-control="%s" data-rg-icon-select="true"%s%s%s>`,
			html.EscapeString(domID), html.EscapeString(inputName), html.EscapeString(f.Name), formAttr, reqAttr, disabledAttr)
		if !f.Required {
			b.WriteString(`<option value="">— No icon —</option>`)
		}
		for _, opt := range AllIconOptions() {
			sel := ""
			if opt.Value == curSlug {
				sel = " selected"
			}
			fmt.Fprintf(b, `<option value="%s"%s>%s (%s)</option>`, html.EscapeString(opt.Value), sel, html.EscapeString(opt.Label), html.EscapeString(opt.Value))
		}
		b.WriteString(`</select></div>`)
		return true

	case ACFMoney:
		defCur := firstNonEmpty(f.CurrencyDefault, "USD")
		mv, _ := ParseMoneyMinorUnits(val, defCur, f.AllowedCurrencies)
		cur := firstNonEmpty(mv.Currency, defCur)
		exp, _ := currencyMinorExponent(cur)
		decStr := ""
		if val != nil && strOrEmpty(val) != "" {
			if exp == 0 {
				decStr = strconv.FormatInt(mv.AmountMinor, 10)
			} else {
				pow := int64(math.Pow10(exp))
				decStr = fmt.Sprintf("%d.%0*d", mv.AmountMinor/pow, exp, int64(math.Abs(float64(mv.AmountMinor%pow))))
			}
		}
		currencies := f.AllowedCurrencies
		if len(currencies) == 0 {
			currencies = []string{"USD", "EUR", "GBP", "CAD", "AUD", "JPY"}
		}
		b.WriteString(`<div class="rg-acf-money-group" data-rg-acf-money="true">`)
		fmt.Fprintf(b, `<select name="acf_money[%s][currency]" aria-label="%s currency"%s%s>`,
			html.EscapeString(f.Name), html.EscapeString(f.Label), formAttr, disabledAttr)
		for _, c := range currencies {
			cu := strings.ToUpper(strings.TrimSpace(c))
			sel := ""
			if cu == cur {
				sel = " selected"
			}
			fmt.Fprintf(b, `<option value="%s"%s>%s</option>`, html.EscapeString(cu), sel, html.EscapeString(cu))
		}
		b.WriteString(`</select>`)
		fmt.Fprintf(b, `<input id="%s" type="text" inputmode="decimal" name="acf_money[%s][amount]" class="regular-text" value="%s" placeholder="0.00" data-error="%s"%s%s%s%s>`,
			html.EscapeString(domID), html.EscapeString(f.Name), html.EscapeString(decStr), html.EscapeString(errID), formAttr, reqAttr, disabledAttr, ariaInvalid)
		b.WriteString(`</div>`)
		return true

	case ACFDateRange:
		m := decodeMapAny(val)
		startVal := strOrEmpty(m["start"])
		endVal := strOrEmpty(m["end"])
		tzVal := firstNonEmpty(strOrEmpty(m["timezone"]), "UTC")
		b.WriteString(`<div class="rg-acf-daterange-grid">`)
		fmt.Fprintf(b, `<label><span>Start</span><input id="%s" type="date" name="acf_daterange[%s][start]" value="%s"%s%s%s></label>`,
			html.EscapeString(domID), html.EscapeString(f.Name), html.EscapeString(startVal), formAttr, reqAttr, disabledAttr)
		fmt.Fprintf(b, `<label><span>End</span><input type="date" name="acf_daterange[%s][end]" value="%s"%s%s%s></label>`,
			html.EscapeString(f.Name), html.EscapeString(endVal), formAttr, reqAttr, disabledAttr)
		fmt.Fprintf(b, `<label><span>Timezone</span><input type="text" name="acf_daterange[%s][timezone]" value="%s" placeholder="UTC"%s%s></label>`,
			html.EscapeString(f.Name), html.EscapeString(tzVal), formAttr, disabledAttr)
		b.WriteString(`</div>`)
		return true

	case ACFDuration:
		dv, _ := ParseDurationValue(val)
		valStr := dv.ISO8601
		if val == nil || strOrEmpty(val) == "" {
			valStr = ""
		}
		b.WriteString(`<div class="rg-acf-duration-row">`)
		fmt.Fprintf(b, `<input id="%s" type="text" name="%s" class="regular-text" value="%s" placeholder="e.g. PT1H30M or 01:30:00" data-acf-control="%s"%s%s%s%s>`,
			html.EscapeString(domID), html.EscapeString(inputName), html.EscapeString(valStr), html.EscapeString(f.Name), formAttr, reqAttr, disabledAttr, ariaInvalid)
		if dv.Human != "" && valStr != "" {
			fmt.Fprintf(b, ` <span class="rg-badge">%s (%ds)</span>`, html.EscapeString(dv.Human), dv.Seconds)
		}
		b.WriteString(`</div>`)
		return true

	case ACFGeoPoint:
		m := decodeMapAny(val)
		latVal := strOrEmpty(m["lat"])
		lngVal := strOrEmpty(m["lng"])
		zoomVal := firstNonEmpty(strOrEmpty(m["zoom"]), "12")
		b.WriteString(`<div class="rg-acf-geopoint" data-rg-acf-geopoint="true">`)
		fmt.Fprintf(b, `<label><span>Latitude</span><input id="%s" type="number" step="any" min="-90" max="90" name="acf_geo[%s][lat]" value="%s" placeholder="37.7749"%s%s%s></label>`,
			html.EscapeString(domID), html.EscapeString(f.Name), html.EscapeString(latVal), formAttr, reqAttr, disabledAttr)
		fmt.Fprintf(b, `<label><span>Longitude</span><input type="number" step="any" min="-180" max="180" name="acf_geo[%s][lng]" value="%s" placeholder="-122.4194"%s%s%s></label>`,
			html.EscapeString(f.Name), html.EscapeString(lngVal), formAttr, reqAttr, disabledAttr)
		fmt.Fprintf(b, `<label><span>Zoom</span><input type="number" min="1" max="22" class="small-text" name="acf_geo[%s][zoom]" value="%s"%s%s></label>`,
			html.EscapeString(f.Name), html.EscapeString(zoomVal), formAttr, disabledAttr)
		b.WriteString(`</div>`)
		return true

	case ACFRating:
		maxScore := f.RatingMax
		if maxScore <= 0 {
			maxScore = 5
		}
		stepStr := "1"
		if f.RatingAllowHalf {
			stepStr = "0.5"
		}
		curStr := strOrEmpty(val)
		b.WriteString(`<div class="rg-acf-rating" data-rg-acf-rating="true">`)
		fmt.Fprintf(b, `<input id="%s" type="number" min="0" max="%d" step="%s" name="%s" class="small-text" value="%s" data-acf-control="%s"%s%s%s%s> `,
			html.EscapeString(domID), maxScore, stepStr, html.EscapeString(inputName), html.EscapeString(curStr), html.EscapeString(f.Name), formAttr, reqAttr, disabledAttr, ariaInvalid)
		fmt.Fprintf(b, `<span class="description">/ %d stars</span></div>`, maxScore)
		return true

	case ACFKeyValue:
		kvMap := decodeMapAny(val)
		rawJ, _ := json.Marshal(kvMap)
		keys := make([]string, 0, len(kvMap))
		for k := range kvMap {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		fmt.Fprintf(b, `<div class="rg-acf-kv" data-rg-acf-kv="%s">`, html.EscapeString(f.Name))
		fmt.Fprintf(b, `<textarea hidden name="acf_json[%s]" data-rg-acf-kv-json="true"%s>%s</textarea>`,
			html.EscapeString(f.Name), formAttr, html.EscapeString(string(rawJ)))
		b.WriteString(`<div class="rg-acf-kv-rows" data-rg-acf-kv-rows="true">`)
		for _, k := range keys {
			fmt.Fprintf(b, `<div class="rg-acf-kv-row" data-rg-kv-row="true"><input type="text" value="%s" placeholder="Key" data-rg-kv-key="true"%s><input type="text" value="%s" placeholder="Value" data-rg-kv-val="true"%s>`,
				html.EscapeString(k), disabledAttr, html.EscapeString(strOrEmpty(kvMap[k])), disabledAttr)
			if canEdit {
				b.WriteString(`<button type="button" class="button-link button-link-delete" data-rg-kv-remove="true" aria-label="Remove pair">&times;</button>`)
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div>`)
		if canEdit {
			b.WriteString(`<button type="button" class="button button-small" data-rg-kv-add="true">+ Add Key/Value</button>`)
		}
		b.WriteString(`</div>`)
		return true

	case ACFMatrixTable:
		rawJ := "[]"
		if val != nil {
			if jb, err := json.Marshal(val); err == nil {
				rawJ = string(jb)
			}
		}
		hdrsJSON, _ := json.Marshal(f.MatrixHeaders)
		fmt.Fprintf(b, `<div class="rg-acf-matrix" data-rg-acf-matrix="%s" data-acf-matrix-headers="%s">`,
			html.EscapeString(f.Name), html.EscapeString(string(hdrsJSON)))
		fmt.Fprintf(b, `<textarea id="%s" rows="3" class="large-text code" name="acf_json[%s]" data-rg-acf-matrix-json="true"%s%s>%s</textarea>`,
			html.EscapeString(domID), html.EscapeString(f.Name), formAttr, disabledAttr, html.EscapeString(rawJ))
		if len(f.MatrixHeaders) > 0 {
			fmt.Fprintf(b, `<p class="description">Columns: <code>%s</code></p>`, html.EscapeString(strings.Join(f.MatrixHeaders, " | ")))
		}
		b.WriteString(`</div>`)
		return true

	case ACFRichBlocks:
		rawJ := "[]"
		if val != nil {
			if jb, err := json.Marshal(val); err == nil {
				rawJ = string(jb)
			}
		}
		fmt.Fprintf(b, `<div class="rg-acf-rich-blocks" data-rg-acf-rich-blocks="%s">`, html.EscapeString(f.Name))
		fmt.Fprintf(b, `<textarea id="%s" rows="4" class="large-text code" name="acf_json[%s]"%s%s>%s</textarea>`,
			html.EscapeString(domID), html.EscapeString(f.Name), formAttr, disabledAttr, html.EscapeString(rawJ))
		b.WriteString(`</div>`)
		return true
	}
	return false
}

func sanitizeHexAttr(raw string) string {
	r, g, b, ok := parseHexRGB(raw)
	if !ok {
		return "#2271b1"
	}
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}

func extractV11SpecialACFFormValue(r *http.Request, f ACFFieldSpec, out map[string]any) bool {
	switch f.Type {
	case ACFComputed:
		return true
	case ACFMoney:
		curKey := fmt.Sprintf("acf_money[%s][currency]", f.Name)
		amtKey := fmt.Sprintf("acf_money[%s][amount]", f.Name)
		if _, hasAmt := r.Form[amtKey]; hasAmt {
			amt := strings.TrimSpace(r.FormValue(amtKey))
			cur := strings.TrimSpace(r.FormValue(curKey))
			if amt == "" {
				out[f.Name] = nil
			} else {
				out[f.Name] = cur + " " + amt
			}
			return true
		}
	case ACFDateRange:
		sKey := fmt.Sprintf("acf_daterange[%s][start]", f.Name)
		eKey := fmt.Sprintf("acf_daterange[%s][end]", f.Name)
		tKey := fmt.Sprintf("acf_daterange[%s][timezone]", f.Name)
		if _, hasS := r.Form[sKey]; hasS {
			st := strings.TrimSpace(r.FormValue(sKey))
			en := strings.TrimSpace(r.FormValue(eKey))
			if st != "" || en != "" {
				out[f.Name] = map[string]any{
					"start":    st,
					"end":      en,
					"timezone": firstNonEmpty(strings.TrimSpace(r.FormValue(tKey)), "UTC"),
				}
			}
			return true
		}
	case ACFGeoPoint:
		latKey := fmt.Sprintf("acf_geo[%s][lat]", f.Name)
		lngKey := fmt.Sprintf("acf_geo[%s][lng]", f.Name)
		zmKey := fmt.Sprintf("acf_geo[%s][zoom]", f.Name)
		if _, hasLat := r.Form[latKey]; hasLat {
			lat := strings.TrimSpace(r.FormValue(latKey))
			lng := strings.TrimSpace(r.FormValue(lngKey))
			if lat != "" && lng != "" {
				out[f.Name] = map[string]any{
					"lat":  lat,
					"lng":  lng,
					"zoom": r.FormValue(zmKey),
				}
			}
			return true
		}
	case ACFColorToken, ACFKeyValue, ACFMatrixTable, ACFRichBlocks:
		if rawJ, has := r.Form["acf_json["+f.Name+"]"]; has && len(rawJ) > 0 && strings.TrimSpace(rawJ[0]) != "" {
			var parsed any
			if json.Unmarshal([]byte(rawJ[0]), &parsed) == nil {
				out[f.Name] = parsed
			}
			return true
		}
	}
	return false
}

func formatV11ACFListTableCellHTML(af ACFFieldSpec, val any) (string, bool) {
	switch af.Type {
	case ACFMoney:
		mv, err := ParseMoneyMinorUnits(val, af.CurrencyDefault, nil)
		if err != nil {
			return "&mdash;", true
		}
		return "<strong>" + html.EscapeString(mv.Formatted) + "</strong>", true
	case ACFColorToken:
		m := decodeMapAny(val)
		hex := sanitizeHexAttr(firstNonEmpty(strOrEmpty(m["hex"]), strOrEmpty(val)))
		tok := firstNonEmpty(strOrEmpty(m["token"]), hex)
		return fmt.Sprintf(`<span class="rg-inline-swatch"><svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true"><rect width="14" height="14" rx="3" fill="%s"/></svg> <code>%s</code></span>`,
			html.EscapeString(hex), html.EscapeString(tok)), true
	case ACFIcon:
		slug := Slugify(strOrEmpty(val))
		if slug == "" {
			return "&mdash;", true
		}
		return RenderIconSVG(slug, 16) + " <code>" + html.EscapeString(slug) + "</code>", true
	case ACFRating:
		maxS := af.RatingMax
		if maxS <= 0 {
			maxS = 5
		}
		return fmt.Sprintf("<strong>%s</strong> / %d", html.EscapeString(strOrEmpty(val)), maxS), true
	case ACFDateRange:
		m := decodeMapAny(val)
		return html.EscapeString(strOrEmpty(m["start"]) + " → " + strOrEmpty(m["end"])), true
	case ACFDuration:
		dv, err := ParseDurationValue(val)
		if err != nil {
			return html.EscapeString(strOrEmpty(val)), true
		}
		return html.EscapeString(dv.Human), true
	case ACFGeoPoint:
		m := decodeMapAny(val)
		return fmt.Sprintf("<code>%s, %s</code>", html.EscapeString(strOrEmpty(m["lat"])), html.EscapeString(strOrEmpty(m["lng"]))), true
	}
	return "", false
}

// RenderQuickCreateRelationalDialogHTML emits the shared native `<dialog closedby="any">` modal for inline "+ Quick Create"
// inside Post Object, Relationship, and Taxonomy pickers (zero inline styles, zero inline handlers).
func RenderQuickCreateRelationalDialogHTML(prefix, csrfToken string) string {
	var b strings.Builder
	b.WriteString(`<dialog id="rg-acf-quick-create-dialog" class="rg-confirm-modal" aria-labelledby="rg-qc-dialog-title" closedby="any">`)
	b.WriteString(`<div class="postbox-header"><h2 id="rg-qc-dialog-title" class="hndle">Quick Create Related Item</h2>`)
	b.WriteString(`<button type="button" class="button-link" data-rg-close-dialog="rg-acf-quick-create-dialog" aria-label="Close dialog">&times;</button></div>`)
	fmt.Fprintf(&b, `<div class="inside"><form id="rg-acf-quick-create-form" data-rg-qc-endpoint="%s/api/acf/quick-create" data-rg-csrf="%s">`,
		html.EscapeString(prefix), html.EscapeString(csrfToken))
	b.WriteString(`<input type="hidden" name="kind" value="content"><input type="hidden" name="target_slug" value="post">`)
	b.WriteString(`<p><label for="rg-qc-title"><strong>Title / Name *</strong></label><br><input id="rg-qc-title" type="text" name="title" class="widefat" required></p>`)
	b.WriteString(`<p><label for="rg-qc-slug">Slug (optional)</label><br><input id="rg-qc-slug" type="text" name="slug" class="widefat" placeholder="auto-generated"></p>`)
	b.WriteString(`<p class="rg-field-error" id="rg-qc-error" role="alert" hidden></p>`)
	b.WriteString(`<div class="rg-confirm-actions"><button type="button" class="button" data-rg-close-dialog="rg-acf-quick-create-dialog">Cancel</button> <button type="submit" class="button button-primary">Create &amp; Select</button></div>`)
	b.WriteString(`</form></div></dialog>`)
	return b.String()
}
