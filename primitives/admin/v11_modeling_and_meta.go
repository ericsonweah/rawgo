package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// MetaBoxContext enumerates supported administrative screen placement zones for MetaBoxSpec and FieldGroupSpec.
type MetaBoxContext string

const (
	MetaBoxAfterTitle   MetaBoxContext = "after_title"
	MetaBoxNormal       MetaBoxContext = "normal"
	MetaBoxAdvanced     MetaBoxContext = "advanced"
	MetaBoxSide         MetaBoxContext = "side"
	MetaBoxInspectorTab MetaBoxContext = "inspector_tab"
	MetaBoxModalDrawer  MetaBoxContext = "modal_drawer"
	MetaBoxQuickEdit    MetaBoxContext = "quick_edit"
	MetaBoxBulkEdit     MetaBoxContext = "bulk_edit"
)

// ObjectMetaTarget identifies any entity in RawGo Admin capable of carrying Universal Object Meta and Meta Boxes.
type ObjectMetaTarget struct {
	Kind     string `json:"kind"`                // post | taxonomy_term | user | profile | media | comment | nav_menu_item | resource | options
	Subtype  string `json:"subtype,omitempty"`   // e.g. CPT slug, taxonomy slug, resource slug, menu location, or MIME type
	ObjectID string `json:"object_id,omitempty"` // Entity primary ID
	MenuLoc  string `json:"menu_location,omitempty"`
	TenantID string `json:"tenant_id,omitempty"`
}

// MetaBoxSpec registers a programmatic or declarative Meta Box across Posts/CPTs, Taxonomy Terms,
// Users/Profiles, Media Attachments, Comments, Navigation Menu Items, or Back-Office ResourceSpecs.
type MetaBoxSpec struct {
	ID                 string                                                                                                     `json:"id"`
	Title              string                                                                                                     `json:"title"`
	Description        string                                                                                                     `json:"description,omitempty"`
	Icon               string                                                                                                     `json:"icon,omitempty"`
	Context            MetaBoxContext                                                                                             `json:"context,omitempty"`  // normal (default) | after_title | advanced | side | inspector_tab | modal_drawer | quick_edit | bulk_edit
	Priority           int                                                                                                        `json:"priority,omitempty"` // Lower renders earlier
	Screens            []string                                                                                                   `json:"screens,omitempty"`  // e.g. "cms:post", "cms:*", "taxonomy:*", "user", "profile", "media", "comment", "nav_menu_item", "resource:orders"
	LocationGroups     [][]ACFLocationRule                                                                                        `json:"location_groups,omitempty"`
	Fields             []ACFFieldSpec                                                                                             `json:"fields,omitempty"`
	HideOnScreen       []string                                                                                                   `json:"hide_on_screen,omitempty"`
	RequiredPermission string                                                                                                     `json:"required_permission,omitempty"`
	DefaultCollapsed   bool                                                                                                       `json:"default_collapsed,omitempty"`
	RenderHTML         func(ctx context.Context, p *Panel, pr *Principal, target ObjectMetaTarget, values Record) (string, error) `json:"-"`
	SaveHook           func(ctx context.Context, p *Panel, pr *Principal, target ObjectMetaTarget, values Record) error           `json:"-"`
}

// ResolvedMetaBox represents an active FieldGroupSpec or MetaBoxSpec resolved for a concrete screen and Principal,
// honoring per-operator Screen Options ordering, collapse state, and visibility preferences.
type ResolvedMetaBox struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Icon        string         `json:"icon,omitempty"`
	Context     MetaBoxContext `json:"context"`
	Style       string         `json:"style"` // postbox | seamless
	Order       int            `json:"order"`
	Hidden      bool           `json:"hidden"`
	Collapsed   bool           `json:"collapsed"`
	Fields      []ACFFieldSpec `json:"fields,omitempty"`
	CustomHTML  string         `json:"custom_html,omitempty"`
	SourceKind  string         `json:"source_kind"` // field_group | meta_box
}

// RelationshipEdgeRecord persists a directed, ordered, optionally pivot-enriched relationship edge.
type RelationshipEdgeRecord struct {
	Key         string    `json:"key"`
	TenantID    string    `json:"tenant_id,omitempty"`
	SourceType  string    `json:"source_type"` // e.g. "post", "case-study", "user", "term:category", "resource:orders"
	SourceID    string    `json:"source_id"`
	FieldName   string    `json:"field_name"`
	TargetType  string    `json:"target_type"`
	TargetID    string    `json:"target_id"`
	Order       int       `json:"order"`
	PivotFields Record    `json:"pivot_fields,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (s *CMSState) ensureV11MapsLocked() {
	if s == nil {
		return
	}
	if s.RelationshipEdges == nil {
		s.RelationshipEdges = make(map[string]RelationshipEdgeRecord)
	}
	if s.PublicForms == nil {
		s.PublicForms = make(map[string]PublicSubmissionFormSpec)
	}
	if s.ObjectMeta == nil {
		s.ObjectMeta = make(map[string]Record)
	}
}

// BuildContentTypeLabels auto-populates the complete WordPress/CPT-Pro UI label set from singular and plural names,
// merging any explicit per-label overrides on top.
func BuildContentTypeLabels(singular, plural string, overrides map[string]string) map[string]string {
	sing := strings.TrimSpace(singular)
	plur := strings.TrimSpace(plural)
	if plur == "" {
		plur = "Items"
	}
	if sing == "" {
		sing = singularName("", plur)
	}
	singLow := strings.ToLower(sing)
	plurLow := strings.ToLower(plur)
	out := map[string]string{
		"name":                  plur,
		"singular_name":         sing,
		"menu_name":             plur,
		"add_new":               "Add New " + sing,
		"add_new_item":          "Add New " + sing,
		"edit_item":             "Edit " + sing,
		"new_item":              "New " + sing,
		"view_item":             "View " + sing,
		"view_items":            "View " + plur,
		"search_items":          "Search " + plur,
		"not_found":             "No " + plurLow + " found.",
		"not_found_in_trash":    "No " + plurLow + " found in Trash.",
		"parent_item_colon":     "Parent " + sing + ":",
		"all_items":             "All " + plur,
		"archives":              sing + " Archives",
		"attributes":            sing + " Attributes",
		"insert_into_item":      "Insert into " + singLow,
		"uploaded_to_this_item": "Uploaded to this " + singLow,
		"featured_image":        "Featured Image",
		"set_featured_image":    "Set featured image",
		"remove_featured_image": "Remove featured image",
		"filter_items_list":     "Filter " + plurLow + " list",
		"items_list":            plur + " list",
		"item_published":        sing + " published.",
		"item_updated":          sing + " updated.",
	}
	for k, v := range overrides {
		cleanK := normalizeFieldName(k)
		if cleanK != "" && strings.TrimSpace(v) != "" {
			out[cleanK] = strings.TrimSpace(v)
		}
	}
	return out
}

// BuildTaxonomyLabels auto-populates UI labels for a TaxonomySpec with optional overrides.
func BuildTaxonomyLabels(singular, plural string, overrides map[string]string) map[string]string {
	sing := strings.TrimSpace(singular)
	plur := strings.TrimSpace(plural)
	if plur == "" {
		plur = "Terms"
	}
	if sing == "" {
		sing = singularName("", plur)
	}
	plurLow := strings.ToLower(plur)
	out := map[string]string{
		"name":          plur,
		"singular_name": sing,
		"menu_name":     plur,
		"all_items":     "All " + plur,
		"edit_item":     "Edit " + sing,
		"view_item":     "View " + sing,
		"update_item":   "Update " + sing,
		"add_new_item":  "Add New " + sing,
		"new_item_name": "New " + sing + " Name",
		"parent_item":   "Parent " + sing,
		"search_items":  "Search " + plur,
		"popular_items": "Popular " + plur,
		"not_found":     "No " + plurLow + " found.",
		"back_to_items": "Back to " + plur,
	}
	for k, v := range overrides {
		cleanK := normalizeFieldName(k)
		if cleanK != "" && strings.TrimSpace(v) != "" {
			out[cleanK] = strings.TrimSpace(v)
		}
	}
	return out
}

// ValidContentStatusForType checks standard editorial statuses plus any per-CPT CustomStatuses.
func ValidContentStatusForType(ct ContentTypeSpec, st ContentStatus) bool {
	if ValidContentStatus(st) {
		return true
	}
	want := Slugify(string(st))
	for _, cs := range ct.CustomStatuses {
		if Slugify(cs.Slug) == want || normalizeFieldName(cs.Slug) == normalizeFieldName(string(st)) {
			return true
		}
	}
	return false
}

// CanTransitionContentStatusForType evaluates per-CPT WorkflowTransitions when configured, falling back to CanTransitionContentStatus.
func CanTransitionContentStatusForType(ct ContentTypeSpec, from, to ContentStatus) bool {
	if !ValidContentStatusForType(ct, from) || !ValidContentStatusForType(ct, to) {
		return false
	}
	if from == to || to == StatusTrash {
		return true
	}
	if len(ct.WorkflowTransitions) > 0 {
		if allowed, hasRule := ct.WorkflowTransitions[string(from)]; hasRule {
			return slices.Contains(allowed, string(to))
		}
	}
	if ValidContentStatus(from) && ValidContentStatus(to) {
		return CanTransitionContentStatus(from, to)
	}
	// Custom statuses default to allowing transitions to/from standard editorial states unless restricted by WorkflowTransitions.
	return true
}

// FormatContentTypePermalink expands custom CPT RewritePattern placeholders (`%postname%`, `%post_id%`, `%year%`, `%monthnum%`, `%day%`, `%author%`, `%taxonomy%`, or `%<tax_slug>%`).
func (p *Panel) FormatContentTypePermalink(siteURL, tenantID string, ct ContentTypeSpec, item ContentItem) string {
	base := normalizeSiteBaseURL(siteURL)
	if item.Fields != nil && item.Fields["canonical_url"] != nil {
		if cu := strings.TrimSpace(fmt.Sprint(item.Fields["canonical_url"])); cu != "" && cu != "<nil>" && IsSafeHrefOrSrc(cu) {
			return cu
		}
	}
	// Build hierarchical slug path when Hierarchical is enabled and ParentID is set.
	slugPath := url.PathEscape(item.Slug)
	if ct.Hierarchical && item.ParentID != "" && p != nil && p.cms != nil {
		var chain []string
		seen := map[string]bool{item.ID: true}
		cur := item.ParentID
		p.cms.mu.RLock()
		for cur != "" && !seen[cur] && len(chain) < 8 {
			seen[cur] = true
			par, ok := p.cms.Content[cur]
			if !ok {
				break
			}
			chain = append([]string{url.PathEscape(par.Slug)}, chain...)
			cur = par.ParentID
		}
		p.cms.mu.RUnlock()
		if len(chain) > 0 {
			slugPath = strings.Join(append(chain, slugPath), "/")
		}
	}

	pat := strings.TrimSpace(ct.RewritePattern)
	if pat == "" {
		if ct.Slug == "page" {
			return base + "/" + slugPath
		}
		if ct.Slug == "post" {
			return p.ContentPermalinkURL(siteURL, tenantID, item)
		}
		rw := ct.RewriteSlug
		if rw == "" {
			rw = ct.Slug
		}
		return base + "/" + url.PathEscape(rw) + "/" + slugPath
	}

	ref := item.CreatedAt.UTC()
	if item.PublishedAt != nil {
		ref = item.PublishedAt.UTC()
	}
	if ref.IsZero() {
		ref = time.Now().UTC()
	}
	primaryTermSlug := "uncategorized"
	termByTax := map[string]string{}
	if len(item.TermIDs) > 0 && p != nil && p.cms != nil {
		p.cms.mu.RLock()
		for _, tidRef := range item.TermIDs {
			if tm, ok := p.cms.Terms[tidRef]; ok && tm.Slug != "" {
				if primaryTermSlug == "uncategorized" {
					primaryTermSlug = tm.Slug
				}
				if _, exists := termByTax[tm.Taxonomy]; !exists {
					termByTax[tm.Taxonomy] = tm.Slug
				}
			}
		}
		p.cms.mu.RUnlock()
	}
	authorSlug := Slugify(item.AuthorID)
	if authorSlug == "" {
		authorSlug = "author"
	}
	rw := ct.RewriteSlug
	if rw == "" {
		rw = ct.Slug
	}
	repl := strings.NewReplacer(
		"%postname%", slugPath,
		"%pagename%", slugPath,
		"%post_id%", url.PathEscape(item.ID),
		"%year%", fmt.Sprintf("%04d", ref.Year()),
		"%monthnum%", fmt.Sprintf("%02d", ref.Month()),
		"%day%", fmt.Sprintf("%02d", ref.Day()),
		"%author%", url.PathEscape(authorSlug),
		"%taxonomy%", url.PathEscape(primaryTermSlug),
		"%cpt%", url.PathEscape(rw),
	).Replace(pat)
	for taxSlug, tSlug := range termByTax {
		repl = strings.ReplaceAll(repl, "%"+taxSlug+"%", url.PathEscape(tSlug))
	}
	if !strings.HasPrefix(repl, "/") {
		repl = "/" + repl
	}
	repl = strings.TrimRight(repl, "/")
	return base + repl
}

// normalizeContentTermIDs enforces TaxonomySpec.Exclusive (at most 1 term) and applies DefaultTermSlug when omitted.
func (p *Panel) normalizeContentTermIDs(tenantID, contentType string, rawTermIDs []string, verr *ValidationError) []string {
	if p == nil || p.cms == nil {
		return slices.Clone(rawTermIDs)
	}
	attached := p.TaxonomiesForContentType(contentType)
	if len(attached) == 0 {
		return slices.Clone(rawTermIDs)
	}
	var out []string
	seen := make(map[string]bool)
	byTax := make(map[string][]string)

	p.cms.mu.RLock()
	for _, raw := range rawTermIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		if tm, ok := p.cms.Terms[id]; ok {
			seen[id] = true
			out = append(out, id)
			byTax[tm.Taxonomy] = append(byTax[tm.Taxonomy], id)
		} else {
			// Allow slug matching fallback (e.g. "industry:fintech" or term slug)
			matchedID := ""
			for _, cand := range p.cms.Terms {
				if tenantID != "" && cand.TenantID != "" && cand.TenantID != tenantID {
					continue
				}
				if cand.Slug == Slugify(id) || cand.Taxonomy+":"+cand.Slug == strings.ToLower(id) {
					matchedID = cand.ID
					byTax[cand.Taxonomy] = append(byTax[cand.Taxonomy], cand.ID)
					break
				}
			}
			if matchedID != "" && !seen[matchedID] {
				seen[matchedID] = true
				out = append(out, matchedID)
			} else if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	for _, tx := range attached {
		chosen := byTax[tx.Slug]
		if tx.Exclusive && len(chosen) > 1 && verr != nil {
			verr.Add("term_ids", fmt.Sprintf("%s allows only one %s selection (exclusive taxonomy)", tx.Title, tx.SingularTitle))
		}
		if len(chosen) == 0 && tx.DefaultTermSlug != "" {
			for _, cand := range p.cms.Terms {
				if cand.Taxonomy == tx.Slug && cand.Slug == tx.DefaultTermSlug && (tenantID == "" || cand.TenantID == "" || cand.TenantID == tenantID) {
					if !seen[cand.ID] {
						seen[cand.ID] = true
						out = append(out, cand.ID)
					}
					break
				}
			}
		}
	}
	p.cms.mu.RUnlock()
	return out
}

// --- First-Class Meta Box Engine & Per-Operator Screen Personalization ---

func normalizeMetaBoxContext(raw string) MetaBoxContext {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "acf_after_title", "after_title":
		return MetaBoxAfterTitle
	case "advanced":
		return MetaBoxAdvanced
	case "side":
		return MetaBoxSide
	case "inspector_tab":
		return MetaBoxInspectorTab
	case "modal_drawer":
		return MetaBoxModalDrawer
	case "quick_edit":
		return MetaBoxQuickEdit
	case "bulk_edit":
		return MetaBoxBulkEdit
	default:
		return MetaBoxNormal
	}
}

// RegisterMetaBox registers a programmatic MetaBoxSpec on p.
func (p *Panel) RegisterMetaBox(spec MetaBoxSpec) error {
	id := Slugify(spec.ID)
	if id == "" {
		id = Slugify(spec.Title)
	}
	if id == "" {
		return errors.New("admin: meta box id or title is required")
	}
	spec.ID = id
	if strings.TrimSpace(spec.Title) == "" {
		spec.Title = id
	}
	spec.Context = normalizeMetaBoxContext(string(spec.Context))
	for i := range spec.Fields {
		spec.Fields[i] = normalizeACFFieldSpec(spec.Fields[i], "mb_"+id, i)
	}
	p.mu.Lock()
	if p.metaBoxes == nil {
		p.metaBoxes = make(map[string]MetaBoxSpec)
	}
	p.metaBoxes[id] = spec
	p.mu.Unlock()
	return nil
}

// UnregisterMetaBox removes a registered MetaBoxSpec by ID.
func (p *Panel) UnregisterMetaBox(id string) {
	p.mu.Lock()
	delete(p.metaBoxes, Slugify(id))
	p.mu.Unlock()
}

// MetaBoxes returns all registered MetaBoxSpecs sorted by Priority then ID.
func (p *Panel) MetaBoxes() []MetaBoxSpec {
	p.mu.RLock()
	out := make([]MetaBoxSpec, 0, len(p.metaBoxes))
	for _, mb := range p.metaBoxes {
		cp := mb
		cp.Screens = slices.Clone(mb.Screens)
		cp.Fields = slices.Clone(mb.Fields)
		cp.HideOnScreen = slices.Clone(mb.HideOnScreen)
		out = append(out, cp)
	}
	p.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func metaBoxMatchesScreen(mb MetaBoxSpec, screenKey string, mctx FieldGroupMatchContext, termTokens []string) bool {
	sk := strings.ToLower(strings.TrimSpace(screenKey))
	matchedScreen := len(mb.Screens) == 0
	for _, pat := range mb.Screens {
		pClean := strings.ToLower(strings.TrimSpace(pat))
		if pClean == "*" || pClean == sk {
			matchedScreen = true
			break
		}
		if strings.HasSuffix(pClean, ":*") && strings.HasPrefix(sk, strings.TrimSuffix(pClean, "*")) {
			matchedScreen = true
			break
		}
	}
	if !matchedScreen {
		return false
	}
	if len(mb.LocationGroups) > 0 {
		return evaluateLocationGroups(mb.LocationGroups, mctx, termTokens)
	}
	return len(mb.Screens) > 0
}

func (p *Panel) metaBoxFieldGroupsForPost(tid, postType, postStatus, pageTpl string, termIDs []string, pr *Principal) []FieldGroupSpec {
	mctx := FieldGroupMatchContext{
		TenantID:     tid,
		PostType:     postType,
		PostStatus:   postStatus,
		PageTemplate: pageTpl,
		TermIDs:      termIDs,
		Principal:    pr,
	}
	return p.metaBoxFieldGroupsForContext("cms:"+postType, mctx)
}

func (p *Panel) metaBoxFieldGroupsForContext(screenKey string, mctx FieldGroupMatchContext) []FieldGroupSpec {
	var termTokens []string
	if len(mctx.TermIDs) > 0 && p.cms != nil {
		p.cms.mu.RLock()
		for _, tidRef := range mctx.TermIDs {
			termTokens = append(termTokens, strings.ToLower(tidRef))
			if tm, ok := p.cms.Terms[tidRef]; ok {
				termTokens = append(termTokens, strings.ToLower(tm.Slug), strings.ToLower(tm.Taxonomy+":"+tm.Slug))
			}
		}
		p.cms.mu.RUnlock()
	}
	var out []FieldGroupSpec
	for _, mb := range p.MetaBoxes() {
		if len(mb.Fields) == 0 {
			continue
		}
		if mb.RequiredPermission != "" && mctx.Principal != nil && !p.PrincipalHasCapability(mctx.Principal, mb.RequiredPermission) {
			continue
		}
		if !metaBoxMatchesScreen(mb, screenKey, mctx, termTokens) {
			continue
		}
		fields := mb.Fields
		if mctx.Principal != nil {
			fields = filterFieldsByViewRoles(fields, mctx.Principal)
		}
		out = append(out, FieldGroupSpec{
			Slug:     "mb-" + mb.ID,
			Key:      "mb_" + mb.ID,
			Title:    mb.Title,
			Active:   true,
			Position: string(mb.Context),
			Order:    mb.Priority,
			Fields:   fields,
		})
	}
	return out
}

func (p *Panel) runMetaBoxSaveHooks(ctx context.Context, pr *Principal, target ObjectMetaTarget, values Record) {
	screenKey := screenKeyForObjectTarget(target)
	mctx := matchContextForObjectTarget(target, pr)
	for _, mb := range p.MetaBoxes() {
		if mb.SaveHook == nil {
			continue
		}
		if mb.RequiredPermission != "" && pr != nil && !p.PrincipalHasCapability(pr, mb.RequiredPermission) {
			continue
		}
		if metaBoxMatchesScreen(mb, screenKey, mctx, nil) {
			_ = mb.SaveHook(ctx, p, pr, target, cloneRecord(values))
		}
	}
}

// ResolveScreenMetaBoxes evaluates all active FieldGroupSpecs and registered MetaBoxSpecs for screenKey + mctx,
// applying per-user collapse, ordering, and Screen Options visibility preferences.
func (p *Panel) ResolveScreenMetaBoxes(ctx context.Context, pr *Principal, screenKey string, mctx FieldGroupMatchContext, target ObjectMetaTarget, values Record) []ResolvedMetaBox {
	mctx.Principal = pr
	viewPref := p.GetScreenViewPref(pr, screenKey)
	hiddenSet := make(map[string]bool, len(viewPref.HiddenMetaBoxes))
	for _, h := range viewPref.HiddenMetaBoxes {
		hiddenSet[Slugify(h)] = true
	}
	collapsedSet := make(map[string]bool, len(viewPref.CollapsedMetaBoxes))
	for _, c := range viewPref.CollapsedMetaBoxes {
		collapsedSet[Slugify(c)] = true
	}
	orderRank := make(map[string]int, len(viewPref.MetaBoxOrder))
	for idx, id := range viewPref.MetaBoxOrder {
		orderRank[Slugify(id)] = idx + 1
	}

	var boxes []ResolvedMetaBox
	for _, fg := range p.MatchFieldGroups(mctx) {
		boxID := "fg-" + fg.Slug
		boxes = append(boxes, ResolvedMetaBox{
			ID:          boxID,
			Title:       fg.Title,
			Description: fg.Description,
			Icon:        "acf",
			Context:     normalizeMetaBoxContext(fg.Position),
			Style:       fg.Style,
			Order:       fg.Order,
			Hidden:      hiddenSet[boxID] || hiddenSet[fg.Slug],
			Collapsed:   collapsedSet[boxID] || collapsedSet[fg.Slug],
			Fields:      fg.Fields,
			SourceKind:  "field_group",
		})
	}

	var termTokens []string
	if len(mctx.TermIDs) > 0 && p.cms != nil {
		p.cms.mu.RLock()
		for _, tidRef := range mctx.TermIDs {
			termTokens = append(termTokens, strings.ToLower(tidRef))
			if tm, ok := p.cms.Terms[tidRef]; ok {
				termTokens = append(termTokens, strings.ToLower(tm.Slug), strings.ToLower(tm.Taxonomy+":"+tm.Slug))
			}
		}
		p.cms.mu.RUnlock()
	}

	for _, mb := range p.MetaBoxes() {
		if mb.RequiredPermission != "" && pr != nil && !p.PrincipalHasCapability(pr, mb.RequiredPermission) {
			continue
		}
		if !metaBoxMatchesScreen(mb, screenKey, mctx, termTokens) {
			continue
		}
		boxID := "mb-" + mb.ID
		var customHTML string
		if mb.RenderHTML != nil {
			if rawHTML, err := mb.RenderHTML(ctx, p, pr, target, cloneRecord(values)); err == nil && rawHTML != "" {
				customHTML = SanitizeCustomBlockHTML(rawHTML)
			}
		}
		fields := mb.Fields
		if pr != nil && len(fields) > 0 {
			fields = filterFieldsByViewRoles(fields, pr)
		}
		boxes = append(boxes, ResolvedMetaBox{
			ID:          boxID,
			Title:       mb.Title,
			Description: mb.Description,
			Icon:        mb.Icon,
			Context:     mb.Context,
			Style:       "postbox",
			Order:       mb.Priority,
			Hidden:      hiddenSet[boxID] || hiddenSet[mb.ID],
			Collapsed:   mb.DefaultCollapsed || collapsedSet[boxID] || collapsedSet[mb.ID],
			Fields:      fields,
			CustomHTML:  customHTML,
			SourceKind:  "meta_box",
		})
	}

	sort.SliceStable(boxes, func(i, j int) bool {
		ri, rj := orderRank[boxes[i].ID], orderRank[boxes[j].ID]
		if ri > 0 && rj > 0 && ri != rj {
			return ri < rj
		}
		if (ri > 0) != (rj > 0) {
			return ri > 0
		}
		if boxes[i].Order != boxes[j].Order {
			return boxes[i].Order < boxes[j].Order
		}
		return boxes[i].ID < boxes[j].ID
	})
	return boxes
}

// EffectiveHideOnScreen aggregates HideOnScreen tokens across all active FieldGroups and MetaBoxes matching mctx.
func (p *Panel) EffectiveHideOnScreen(screenKey string, mctx FieldGroupMatchContext) map[string]bool {
	hide := make(map[string]bool)
	for _, fg := range p.MatchFieldGroups(mctx) {
		for _, tok := range fg.HideOnScreen {
			if c := normalizeFieldName(tok); c != "" {
				hide[c] = true
			}
		}
	}
	for _, mb := range p.MetaBoxes() {
		if metaBoxMatchesScreen(mb, screenKey, mctx, nil) {
			for _, tok := range mb.HideOnScreen {
				if c := normalizeFieldName(tok); c != "" {
					hide[c] = true
				}
			}
		}
	}
	return hide
}

// SaveScreenMetaBoxPrefs updates per-operator meta box visibility, collapsed state, and ordering for screenKey.
func (p *Panel) SaveScreenMetaBoxPrefs(ctx context.Context, pr *Principal, screenKey string, hiddenBoxes, collapsedBoxes, boxOrder []string) (ScreenViewPref, error) {
	if err := p.checkCapability(ctx, pr, "preferences.save", "preferences", "read"); err != nil {
		return ScreenViewPref{}, err
	}
	if pr == nil || strings.TrimSpace(pr.ID) == "" {
		return ScreenViewPref{}, ErrUnauthenticated
	}
	sk := strings.TrimSpace(screenKey)
	if sk == "" {
		return ScreenViewPref{}, errors.New("admin: screen_key is required")
	}
	cleanList := func(in []string) []string {
		var out []string
		for _, s := range in {
			c := Slugify(s)
			if c != "" && !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
		return out
	}
	tid := effectiveTenantID(pr, true)
	key := userPrefStorageKey(tid, pr.ID)

	p.cms.mu.Lock()
	if p.cms.UserPrefs == nil {
		p.cms.UserPrefs = make(map[string]ScreenPreference)
	}
	pref := p.cms.UserPrefs[key]
	pref.UserID = pr.ID
	pref.TenantID = tid
	if pref.ListDensity == "" {
		pref.ListDensity = "comfortable"
	}
	if pref.Screens == nil {
		pref.Screens = make(map[string]ScreenViewPref)
	}
	sv := pref.Screens[sk]
	if hiddenBoxes != nil {
		sv.HiddenMetaBoxes = cleanList(hiddenBoxes)
	}
	if collapsedBoxes != nil {
		sv.CollapsedMetaBoxes = cleanList(collapsedBoxes)
	}
	if boxOrder != nil {
		sv.MetaBoxOrder = cleanList(boxOrder)
	}
	pref.Screens[sk] = sv
	pref.UpdatedAt = time.Now().UTC()
	p.cms.UserPrefs[key] = pref
	err := p.cms.persistLocked()
	p.cms.mu.Unlock()
	return sv, err
}

// --- Universal Object Meta Engine (Terms, Users, Media, Comments, Menu Items, Resources) ---

func screenKeyForObjectTarget(target ObjectMetaTarget) string {
	switch strings.ToLower(strings.TrimSpace(target.Kind)) {
	case "post":
		return "cms:" + Slugify(target.Subtype)
	case "taxonomy_term", "term":
		return "taxonomy:" + Slugify(target.Subtype)
	case "user":
		return "user"
	case "profile":
		return "profile"
	case "media", "attachment":
		return "media"
	case "comment":
		return "comment"
	case "nav_menu_item":
		return "nav_menu_item"
	case "resource":
		return "resource:" + Slugify(target.Subtype)
	default:
		return Slugify(target.Kind)
	}
}

func matchContextForObjectTarget(target ObjectMetaTarget, pr *Principal) FieldGroupMatchContext {
	mctx := FieldGroupMatchContext{
		TenantID:  target.TenantID,
		Principal: pr,
	}
	switch strings.ToLower(strings.TrimSpace(target.Kind)) {
	case "post":
		mctx.PostType = Slugify(target.Subtype)
	case "taxonomy_term", "term":
		mctx.Taxonomy = Slugify(target.Subtype)
	case "user":
		mctx.UserForm = "edit"
		if target.Subtype != "" {
			mctx.UserRole = target.Subtype
		}
	case "profile":
		mctx.UserForm = "profile"
	case "media", "attachment":
		mctx.IsAttachment = true
		mctx.AttachmentMIME = target.Subtype
	case "comment":
		mctx.IsComment = true
		mctx.CommentPostType = target.Subtype
	case "nav_menu_item":
		mctx.IsNavMenuItem = true
		mctx.MenuLocation = target.MenuLoc
		if mctx.MenuLocation == "" {
			mctx.MenuLocation = target.Subtype
		}
	case "resource":
		mctx.ResourceSlug = Slugify(target.Subtype)
	}
	return mctx
}

func objectMetaStorageKey(tenantID string, target ObjectMetaTarget) string {
	kind := Slugify(target.Kind)
	sub := Slugify(target.Subtype)
	id := strings.TrimSpace(target.ObjectID)
	base := kind + ":" + id
	if sub != "" {
		base = kind + ":" + sub + ":" + id
	}
	if strings.TrimSpace(tenantID) != "" {
		return strings.TrimSpace(tenantID) + "|" + base
	}
	return base
}

// MatchObjectMetaFieldGroups returns all active FieldGroups (plus declarative MetaBox field groups) targeting target.
func (p *Panel) MatchObjectMetaFieldGroups(target ObjectMetaTarget, pr *Principal) []FieldGroupSpec {
	mctx := matchContextForObjectTarget(target, pr)
	groups := p.MatchFieldGroups(mctx)
	extra := p.metaBoxFieldGroupsForContext(screenKeyForObjectTarget(target), mctx)
	return append(groups, extra...)
}

// GetObjectMeta retrieves structured custom field values for any Universal Object Meta target,
// merging persisted values over FieldGroup defaults.
func (p *Panel) GetObjectMeta(tenantID string, target ObjectMetaTarget) Record {
	target.TenantID = tenantID
	out := make(Record)
	for _, fg := range p.MatchObjectMetaFieldGroups(target, nil) {
		for _, f := range fg.Fields {
			if f.DefaultValue != nil && f.Type != ACFTab && f.Type != ACFAccordion {
				out[f.Name] = cloneAnyValue(f.DefaultValue)
			}
		}
	}
	if p == nil || p.cms == nil || strings.TrimSpace(target.ObjectID) == "" {
		return out
	}

	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	var saved Record
	switch strings.ToLower(strings.TrimSpace(target.Kind)) {
	case "post":
		if it, ok := p.cms.Content[target.ObjectID]; ok {
			saved = it.Fields
		}
	case "taxonomy_term", "term":
		if tm, ok := p.cms.Terms[target.ObjectID]; ok {
			saved = tm.Meta
		}
	case "user", "profile":
		if u, ok := p.cms.Users[target.ObjectID]; ok {
			saved = u.Meta
		}
	case "media", "attachment":
		if mm, ok := p.cms.MediaMeta[target.ObjectID]; ok {
			saved = mm.CustomFields
		}
	case "comment":
		if c, ok := p.cms.Comments[target.ObjectID]; ok {
			saved = c.Meta
		}
	case "nav_menu_item":
		for _, mn := range p.cms.Menus {
			if found := findMenuItemMetaRecursive(mn.Items, target.ObjectID); found != nil {
				saved = found
				break
			}
		}
	}
	if len(saved) == 0 && p.cms.ObjectMeta != nil {
		saved = p.cms.ObjectMeta[objectMetaStorageKey(tenantID, target)]
	}
	for k, v := range saved {
		out[k] = cloneAnyValue(v)
	}
	return out
}

func findMenuItemMetaRecursive(items []MenuItem, itemID string) Record {
	for _, it := range items {
		if it.ID == itemID {
			return it.Meta
		}
		if sub := findMenuItemMetaRecursive(it.Children, itemID); sub != nil {
			return sub
		}
	}
	return nil
}

func updateMenuItemMetaRecursive(items []MenuItem, itemID string, meta Record) ([]MenuItem, bool) {
	out := slices.Clone(items)
	for i := range out {
		if out[i].ID == itemID {
			out[i].Meta = cloneRecord(meta)
			return out, true
		}
		if len(out[i].Children) > 0 {
			if nextChildren, ok := updateMenuItemMetaRecursive(out[i].Children, itemID, meta); ok {
				out[i].Children = nextChildren
				return out, true
			}
		}
	}
	return out, false
}

// SaveObjectMeta validates, authorizes (entity capability + Field-Level EditRoles + Unique constraints),
// persists, and audits Universal Object Meta across Terms, Users/Profiles, Media, Comments, Menu Items, and Resources.
func (p *Panel) SaveObjectMeta(ctx context.Context, pr *Principal, target ObjectMetaTarget, rawInput map[string]any) (Record, error) {
	tid := target.TenantID
	if tid == "" {
		tid = effectiveTenantID(pr, true)
	}
	target.TenantID = tid
	kind := strings.ToLower(strings.TrimSpace(target.Kind))
	objID := strings.TrimSpace(target.ObjectID)
	if objID == "" {
		return nil, errors.New("admin: target object_id is required")
	}

	// Enforce entity-appropriate administrative capability
	var reqCap, auditRes string
	switch kind {
	case "taxonomy_term", "term":
		reqCap = "manage_categories"
		auditRes = "taxonomy:" + Slugify(target.Subtype)
	case "user":
		if pr != nil && pr.ID == objID {
			reqCap = "read"
			auditRes = "profile"
		} else {
			reqCap = "edit_users"
			auditRes = "users"
		}
	case "profile":
		if pr == nil || pr.ID != objID {
			return nil, ErrForbidden
		}
		reqCap = "read"
		auditRes = "profile"
	case "media", "attachment":
		reqCap = "upload_files"
		auditRes = "media"
	case "comment":
		reqCap = "moderate_comments"
		auditRes = "comments"
	case "nav_menu_item":
		reqCap = "edit_theme_options"
		auditRes = "menu"
	case "resource":
		spec, ok := p.LookupResource(target.Subtype)
		if !ok {
			return nil, ErrNotFound
		}
		if err := p.checkAuthz(ctx, pr, "update", spec.Slug, spec.RequiredPermission, nil); err != nil {
			return nil, err
		}
		auditRes = "object_meta:resource:" + spec.Slug
	default:
		return nil, fmt.Errorf("admin: unsupported object meta kind %q", target.Kind)
	}
	if reqCap != "" {
		if err := p.checkCapability(ctx, pr, "object_meta.save", auditRes, reqCap); err != nil {
			return nil, err
		}
	}

	existing := p.GetObjectMeta(tid, target)
	groups := p.MatchObjectMetaFieldGroups(target, pr)
	normalized, verr := p.ValidateAndNormalizeFieldGroups(ctx, pr, tid, groups, rawInput, existing)
	if verr != nil {
		return nil, verr
	}
	uVerr := &ValidationError{}
	p.validateUniqueObjectMetaFields(tid, target, groups, normalized, uVerr)
	if uVerr.HasAny() {
		return nil, uVerr
	}

	modeled := make(map[string]bool)
	for _, g := range groups {
		for _, f := range g.Fields {
			modeled[f.Name] = true
		}
	}
	merged := cloneRecord(existing)
	if merged == nil {
		merged = make(Record)
	}
	for k, v := range normalized {
		merged[k] = v
	}
	for k, v := range rawInput {
		if k != "" && !modeled[k] {
			merged[k] = cloneAnyValue(v)
		}
	}

	now := time.Now().UTC()
	omKey := objectMetaStorageKey(tid, target)

	p.cms.mu.Lock()
	p.cms.ensureV9MapsLocked()
	p.cms.ensureV11MapsLocked()
	switch kind {
	case "taxonomy_term", "term":
		tm, ok := p.cms.Terms[objID]
		if !ok || (tid != "" && tm.TenantID != "" && tm.TenantID != tid) {
			p.cms.mu.Unlock()
			return nil, ErrNotFound
		}
		tm.Meta = cloneRecord(merged)
		tm.UpdatedAt = now
		p.cms.Terms[objID] = tm
	case "user", "profile":
		u, ok := p.cms.Users[objID]
		if !ok {
			if pr != nil && pr.ID == objID {
				u = p.EnsurePrincipalUserAccount(pr)
				u.CreatedAt = now
				u.SessionEpoch = 1
			} else {
				p.cms.mu.Unlock()
				return nil, ErrNotFound
			}
		}
		u.Meta = cloneRecord(merged)
		u.UpdatedAt = now
		p.cms.Users[objID] = u
	case "media", "attachment":
		mm := p.cms.MediaMeta[objID]
		mm.MediaID = objID
		if mm.TenantID == "" {
			mm.TenantID = tid
		}
		mm.CustomFields = cloneRecord(merged)
		mm.UpdatedAt = now
		p.cms.MediaMeta[objID] = mm
	case "comment":
		cm, ok := p.cms.Comments[objID]
		if !ok || (tid != "" && cm.TenantID != "" && cm.TenantID != tid) {
			p.cms.mu.Unlock()
			return nil, ErrNotFound
		}
		cm.Meta = cloneRecord(merged)
		cm.UpdatedAt = now
		p.cms.Comments[objID] = cm
	case "nav_menu_item":
		updatedAny := false
		for mk, mn := range p.cms.Menus {
			if tid != "" && mn.TenantID != "" && mn.TenantID != tid {
				continue
			}
			if nextItems, ok := updateMenuItemMetaRecursive(mn.Items, objID, merged); ok {
				mn.Items = nextItems
				mn.UpdatedAt = now
				p.cms.Menus[mk] = mn
				updatedAny = true
				break
			}
		}
		if !updatedAny {
			p.cms.ObjectMeta[omKey] = cloneRecord(merged)
		}
	case "resource":
		p.cms.ObjectMeta[omKey] = cloneRecord(merged)
	}
	p.cms.ObjectMeta[omKey] = cloneRecord(merged)
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return nil, err
	}
	p.cms.mu.Unlock()

	p.runMetaBoxSaveHooks(ctx, pr, target, merged)
	if err := p.recordAudit(ctx, pr, "object_meta.saved", auditRes, objID, fmt.Sprintf("Saved structured metadata on %s %s", kind, objID), nil); err != nil {
		return nil, err
	}
	return cloneRecord(merged), nil
}

// ReorderTerms updates hierarchical parent_id and explicit sort order across taxonomy terms atomically with cycle checks.
type TermOrderUpdate struct {
	ID       string `json:"id"`
	ParentID string `json:"parent_id,omitempty"`
	Order    int    `json:"order"`
}

func (p *Panel) ReorderTerms(ctx context.Context, pr *Principal, taxonomy string, updates []TermOrderUpdate) error {
	txSlug := Slugify(taxonomy)
	p.mu.RLock()
	txSpec, ok := p.taxonomies[txSlug]
	p.mu.RUnlock()
	if !ok {
		return ErrNotFound
	}
	if err := p.checkCapability(ctx, pr, "taxonomy.reorder", "taxonomy:"+txSlug, "manage_categories"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	now := time.Now().UTC()

	p.cms.mu.Lock()
	staged := make(map[string]Term, len(p.cms.Terms))
	for k, v := range p.cms.Terms {
		staged[k] = v
	}
	for _, u := range updates {
		tm, exists := staged[u.ID]
		if !exists || tm.Taxonomy != txSlug || (tid != "" && tm.TenantID != "" && tm.TenantID != tid) {
			continue
		}
		parentID := strings.TrimSpace(u.ParentID)
		if !txSpec.Hierarchical {
			parentID = ""
		}
		tm.ParentID = parentID
		tm.Order = u.Order
		tm.UpdatedAt = now
		staged[u.ID] = tm
	}
	for _, u := range updates {
		if tm, exists := staged[u.ID]; exists && tm.ParentID != "" {
			if err := validateTaxonomyParentNoCycle(staged, tm.ID, tm.ParentID, txSlug, tid); err != nil {
				p.cms.mu.Unlock()
				return err
			}
		}
	}
	prev := p.cms.Terms
	p.cms.Terms = staged
	if err := p.cms.persistLocked(); err != nil {
		p.cms.Terms = prev
		p.cms.mu.Unlock()
		return err
	}
	p.cms.mu.Unlock()
	return p.recordAudit(ctx, pr, "taxonomy.reordered", "taxonomy:"+txSlug, txSlug, fmt.Sprintf("Reordered %d %s terms", len(updates), txSpec.Title), nil)
}

// QuickCreateRelationalRequest specifies parameters for inline "+ Quick Create" inside post_object, relationship, or taxonomy pickers.
type QuickCreateRelationalRequest struct {
	Kind       string         `json:"kind"`        // "content" | "term"
	TargetSlug string         `json:"target_slug"` // CPT slug or Taxonomy slug
	Title      string         `json:"title"`
	Slug       string         `json:"slug,omitempty"`
	Status     ContentStatus  `json:"status,omitempty"` // defaults to StatusDraft (or StatusPublished if requested & authorized)
	ParentID   string         `json:"parent_id,omitempty"`
	Fields     map[string]any `json:"fields,omitempty"`
}

// QuickCreateRelationalTarget creates a related CPT entry or Taxonomy Term inline without leaving the active editor.
func (p *Panel) QuickCreateRelationalTarget(ctx context.Context, pr *Principal, req QuickCreateRelationalRequest) (map[string]any, error) {
	switch strings.ToLower(strings.TrimSpace(req.Kind)) {
	case "term", "taxonomy":
		tm, err := p.CreateTerm(ctx, pr, req.TargetSlug, req.Title, req.Slug, req.ParentID, "")
		if err != nil {
			return nil, err
		}
		if len(req.Fields) > 0 {
			meta, mErr := p.SaveObjectMeta(ctx, pr, ObjectMetaTarget{Kind: "taxonomy_term", Subtype: tm.Taxonomy, ObjectID: tm.ID}, req.Fields)
			if mErr != nil {
				return nil, mErr
			}
			tm.Meta = meta
		}
		return map[string]any{"kind": "term", "id": tm.ID, "label": tm.Name, "slug": tm.Slug, "term": tm}, nil

	default:
		st := req.Status
		if st == "" {
			st = StatusDraft
		}
		item, err := p.SaveContent(ctx, pr, req.TargetSlug, "", ContentInput{
			Title:    req.Title,
			Slug:     req.Slug,
			Status:   st,
			ParentID: req.ParentID,
			Fields:   req.Fields,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "content", "id": item.ID, "label": item.Title, "slug": item.Slug, "type": item.Type, "item": item}, nil
	}
}

// --- Polymorphic Bidirectional Relationships, Pivot Sub-Fields & Unique Constraints ---

func decodeRelationshipTargetIDs(rawVal any) []string {
	if rawVal == nil {
		return nil
	}
	if maps := decodeSliceOfMaps(rawVal); len(maps) > 0 {
		var ids []string
		for _, m := range maps {
			id := strings.TrimSpace(strOrEmpty(m["id"]))
			if id == "" {
				id = strings.TrimSpace(strOrEmpty(m["target_id"]))
			}
			if tType := strings.TrimSpace(strOrEmpty(m["target_type"])); tType != "" && !strings.Contains(id, ":") && tType != "post" && tType != "content" {
				id = tType + ":" + id
			}
			if id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			return ids
		}
	}
	return decodeStringSlice(rawVal)
}

func parsePolymorphicTargetRef(rawRef string) (targetKind string, subtype string, id string) {
	s := strings.TrimSpace(rawRef)
	parts := strings.Split(s, ":")
	switch {
	case len(parts) == 2 && (parts[0] == "user" || parts[0] == "media" || parts[0] == "term"):
		return parts[0], "", parts[1]
	case len(parts) == 3 && (parts[0] == "term" || parts[0] == "resource"):
		return parts[0], Slugify(parts[1]), parts[2]
	default:
		return "content", "", s
	}
}

func (p *Panel) validatePolymorphicRelationshipTargets(
	ctx context.Context,
	tenantID string,
	errKey, lbl string,
	f ACFFieldSpec,
	ids []string,
	ve *ValidationError,
) {
	if p == nil || p.cms == nil {
		return
	}
	allowedObjTypes := make([]string, 0, len(f.TargetObjectTypes)+len(f.TargetPostTypes))
	for _, t := range f.TargetObjectTypes {
		if c := strings.ToLower(strings.TrimSpace(t)); c != "" {
			allowedObjTypes = append(allowedObjTypes, c)
		}
	}
	for _, pt := range f.TargetPostTypes {
		if c := Slugify(pt); c != "" && !slices.Contains(allowedObjTypes, c) {
			allowedObjTypes = append(allowedObjTypes, c)
		}
	}

	for _, ref := range ids {
		kind, sub, objID := parsePolymorphicTargetRef(ref)
		switch kind {
		case "user":
			p.cms.mu.RLock()
			u, ok := p.cms.Users[objID]
			p.cms.mu.RUnlock()
			if !ok || (tenantID != "" && u.TenantID != "" && u.TenantID != tenantID) {
				ve.Add(errKey, fmt.Sprintf("%s references non-existent user %q", lbl, objID))
				continue
			}
			if len(allowedObjTypes) > 0 && !slices.Contains(allowedObjTypes, "user") {
				ve.Add(errKey, fmt.Sprintf("%s does not allow user targets", lbl))
			}
		case "term":
			p.cms.mu.RLock()
			tm, ok := p.cms.Terms[objID]
			p.cms.mu.RUnlock()
			if !ok || (tenantID != "" && tm.TenantID != "" && tm.TenantID != tenantID) {
				ve.Add(errKey, fmt.Sprintf("%s references non-existent term %q", lbl, objID))
				continue
			}
			if sub != "" && tm.Taxonomy != sub {
				ve.Add(errKey, fmt.Sprintf("%s term %q belongs to taxonomy %q, expected %q", lbl, objID, tm.Taxonomy, sub))
			}
			if len(allowedObjTypes) > 0 && !slices.Contains(allowedObjTypes, "term") && !slices.Contains(allowedObjTypes, "term:"+tm.Taxonomy) {
				ve.Add(errKey, fmt.Sprintf("%s does not allow term:%s targets", lbl, tm.Taxonomy))
			}
		case "resource":
			spec, ok := p.LookupResource(sub)
			if !ok {
				ve.Add(errKey, fmt.Sprintf("%s references unknown resource %q", lbl, sub))
				continue
			}
			rtid := ""
			if spec.TenantScoped {
				rtid = tenantID
			}
			if _, err := p.store.Get(ctx, spec.Table, rtid, objID); err != nil {
				ve.Add(errKey, fmt.Sprintf("%s references non-existent %s record %q", lbl, spec.Title, objID))
				continue
			}
			if len(allowedObjTypes) > 0 && !slices.Contains(allowedObjTypes, "resource:"+spec.Slug) && !slices.Contains(allowedObjTypes, "resource:*") {
				ve.Add(errKey, fmt.Sprintf("%s does not allow resource:%s targets", lbl, spec.Slug))
			}
		default:
			p.cms.mu.RLock()
			it, ok := p.cms.Content[objID]
			p.cms.mu.RUnlock()
			if !ok || (tenantID != "" && it.TenantID != "" && it.TenantID != tenantID) {
				ve.Add(errKey, fmt.Sprintf("%s references non-existent content ID %q", lbl, objID))
				continue
			}
			if len(allowedObjTypes) > 0 && !slices.Contains(allowedObjTypes, it.Type) && !slices.Contains(allowedObjTypes, "content") && !slices.Contains(allowedObjTypes, "*") {
				ve.Add(errKey, fmt.Sprintf("%s item %q has post type %q (allowed: %s)", lbl, objID, it.Type, strings.Join(allowedObjTypes, ", ")))
			}
		}
	}
}

func (p *Panel) extractAndValidateRelationshipPivots(
	ctx context.Context,
	pr *Principal,
	tenantID string,
	errKey string,
	f ACFFieldSpec,
	rawVal any,
	rawInput map[string]any,
	existing map[string]any,
	dst map[string]any,
	verr *ValidationError,
) {
	pivotKey := f.Name + "_pivots"
	ids := decodeStringSlice(dst[f.Name])
	if len(ids) == 0 {
		dst[pivotKey] = map[string]map[string]any{}
		return
	}

	rawPivotsByTarget := make(map[string]map[string]any)
	if existing != nil {
		for tidRef, m := range decodeNestedPivotMap(existing[pivotKey]) {
			rawPivotsByTarget[tidRef] = m
		}
	}
	if rawInput != nil && rawInput[pivotKey] != nil {
		for tidRef, m := range decodeNestedPivotMap(rawInput[pivotKey]) {
			rawPivotsByTarget[tidRef] = m
		}
	}
	for _, edgeObj := range decodeSliceOfMaps(rawVal) {
		id := strings.TrimSpace(strOrEmpty(edgeObj["id"]))
		if id == "" {
			id = strings.TrimSpace(strOrEmpty(edgeObj["target_id"]))
		}
		if id != "" && edgeObj["pivot"] != nil {
			rawPivotsByTarget[id] = decodeMapAny(edgeObj["pivot"])
		}
	}

	validatedPivots := make(map[string]map[string]any, len(ids))
	for _, targetID := range ids {
		inMap := rawPivotsByTarget[targetID]
		if inMap == nil {
			inMap = map[string]any{}
		}
		outPivot := make(Record)
		evalScope := make(map[string]any, len(inMap))
		for k, v := range inMap {
			evalScope[k] = v
		}
		p.validateACFFieldSlice(ctx, pr, tenantID, fmt.Sprintf("%s.pivot[%s]", errKey, targetID), f.PivotSubFields, inMap, nil, evalScope, outPivot, verr)
		validatedPivots[targetID] = map[string]any(outPivot)
	}
	dst[pivotKey] = validatedPivots
}

func decodeNestedPivotMap(v any) map[string]map[string]any {
	out := make(map[string]map[string]any)
	if v == nil {
		return out
	}
	switch tv := v.(type) {
	case map[string]map[string]any:
		for k, m := range tv {
			out[k] = cloneRecord(m)
		}
	case map[string]Record:
		for k, m := range tv {
			out[k] = cloneRecord(m)
		}
	case map[string]any:
		for k, elem := range tv {
			out[k] = decodeMapAny(elem)
		}
	case string:
		s := strings.TrimSpace(tv)
		if strings.HasPrefix(s, "{") {
			var parsed map[string]map[string]any
			if json.Unmarshal([]byte(s), &parsed) == nil {
				return parsed
			}
		}
	}
	return out
}

func relationshipEdgeKey(tenantID, sourceType, sourceID, fieldName, targetType, targetID string) string {
	base := fmt.Sprintf("%s|%s|%s|%s|%s", sourceType, sourceID, fieldName, targetType, targetID)
	if strings.TrimSpace(tenantID) != "" {
		return strings.TrimSpace(tenantID) + "|" + base
	}
	return base
}

// GetRelationshipEdges returns ordered RelationshipEdgeRecords for (sourceType, sourceID, fieldName).
func (p *Panel) GetRelationshipEdges(tenantID, sourceType, sourceID, fieldName string) []RelationshipEdgeRecord {
	if p == nil || p.cms == nil {
		return nil
	}
	sType := Slugify(sourceType)
	fName := normalizeFieldName(fieldName)
	p.cms.mu.RLock()
	var out []RelationshipEdgeRecord
	for _, edge := range p.cms.RelationshipEdges {
		if tenantID != "" && edge.TenantID != "" && edge.TenantID != tenantID {
			continue
		}
		if sType != "" && edge.SourceType != sType {
			continue
		}
		if sourceID != "" && edge.SourceID != sourceID {
			continue
		}
		if fName != "" && edge.FieldName != fName {
			continue
		}
		cp := edge
		cp.PivotFields = cloneRecord(edge.PivotFields)
		out = append(out, cp)
	}
	p.cms.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].TargetID < out[j].TargetID
	})
	return out
}

func collectRelationshipFieldsRecursive(fields []ACFFieldSpec) []ACFFieldSpec {
	var out []ACFFieldSpec
	for _, f := range fields {
		if f.Type == ACFRelationship {
			out = append(out, f)
		}
	}
	return out
}

func (p *Panel) syncPolymorphicBidirectionalRelationships(
	ctx context.Context,
	tenantID string,
	groups []FieldGroupSpec,
	saved ContentItem,
	prev ContentItem,
) {
	if p == nil || p.cms == nil || saved.ID == "" {
		return
	}
	var relFields []ACFFieldSpec
	seenField := make(map[string]bool)
	for _, fg := range groups {
		for _, rf := range collectRelationshipFieldsRecursive(fg.Fields) {
			if !seenField[rf.Name] {
				seenField[rf.Name] = true
				relFields = append(relFields, rf)
			}
		}
	}
	if len(relFields) == 0 {
		return
	}

	now := time.Now().UTC()
	var invalidateTags []string

	p.cms.mu.Lock()
	p.cms.ensureV11MapsLocked()
	mutated := false

	for _, f := range relFields {
		var curIDs, prevIDs []string
		var curPivots map[string]map[string]any
		if saved.Fields != nil {
			curIDs = decodeStringSlice(saved.Fields[f.Name])
			curPivots = decodeNestedPivotMap(saved.Fields[f.Name+"_pivots"])
		}
		if prev.Fields != nil {
			prevIDs = decodeStringSlice(prev.Fields[f.Name])
		}

		// Clear old forward edges for (saved.Type, saved.ID, f.Name)
		for k, edge := range p.cms.RelationshipEdges {
			if edge.SourceType == saved.Type && edge.SourceID == saved.ID && edge.FieldName == f.Name &&
				(tenantID == "" || edge.TenantID == "" || edge.TenantID == tenantID) {
				delete(p.cms.RelationshipEdges, k)
				mutated = true
			}
		}
		// Write current forward edges
		for idx, rawTarget := range curIDs {
			kind, sub, tID := parsePolymorphicTargetRef(rawTarget)
			tType := kind
			if kind == "content" {
				if tItem, ok := p.cms.Content[tID]; ok {
					tType = tItem.Type
				}
			} else if sub != "" {
				tType = kind + ":" + sub
			}
			var piv Record
			if m, ok := curPivots[rawTarget]; ok {
				piv = cloneRecord(Record(m))
			} else if m, ok := curPivots[tID]; ok {
				piv = cloneRecord(Record(m))
			}
			ek := relationshipEdgeKey(tenantID, saved.Type, saved.ID, f.Name, tType, tID)
			p.cms.RelationshipEdges[ek] = RelationshipEdgeRecord{
				Key:         ek,
				TenantID:    tenantID,
				SourceType:  saved.Type,
				SourceID:    saved.ID,
				FieldName:   f.Name,
				TargetType:  tType,
				TargetID:    tID,
				Order:       idx,
				PivotFields: piv,
				UpdatedAt:   now,
			}
			mutated = true
		}

		invField := normalizeFieldName(f.BidirectionalTargetField)
		if invField == "" {
			continue
		}

		// Sync inverse target items & inverse pivot metadata atomically
		for idx, rawTarget := range curIDs {
			if rawTarget == saved.ID {
				continue
			}
			kind, _, targetID := parsePolymorphicTargetRef(rawTarget)
			if kind != "content" {
				continue
			}
			target, ok := p.cms.Content[targetID]
			if !ok || (tenantID != "" && target.TenantID != "" && target.TenantID != tenantID) {
				continue
			}
			if target.Fields == nil {
				target.Fields = make(Record)
			}
			invSlice := decodeStringSlice(target.Fields[invField])
			changedTarget := false
			if !slices.Contains(invSlice, saved.ID) {
				invSlice = append(invSlice, saved.ID)
				target.Fields[invField] = invSlice
				changedTarget = true
			}
			var piv map[string]any
			if curPivots != nil {
				piv = curPivots[rawTarget]
				if piv == nil {
					piv = curPivots[targetID]
				}
			}
			if len(piv) > 0 {
				invPivots := decodeNestedPivotMap(target.Fields[invField+"_pivots"])
				invPivots[saved.ID] = cloneRecord(piv)
				target.Fields[invField+"_pivots"] = invPivots
				changedTarget = true
			}
			if changedTarget {
				target.UpdatedAt = now
				p.cms.Content[targetID] = target
				mutated = true
				invalidateTags = append(invalidateTags, "post:"+targetID, "archive:"+target.Type)
			}
			invEK := relationshipEdgeKey(tenantID, target.Type, targetID, invField, saved.Type, saved.ID)
			p.cms.RelationshipEdges[invEK] = RelationshipEdgeRecord{
				Key:         invEK,
				TenantID:    tenantID,
				SourceType:  target.Type,
				SourceID:    targetID,
				FieldName:   invField,
				TargetType:  saved.Type,
				TargetID:    saved.ID,
				Order:       idx,
				PivotFields: cloneRecord(Record(piv)),
				UpdatedAt:   now,
			}
			mutated = true
		}

		for _, rawTarget := range prevIDs {
			if rawTarget == saved.ID || slices.Contains(curIDs, rawTarget) {
				continue
			}
			kind, _, targetID := parsePolymorphicTargetRef(rawTarget)
			if kind != "content" {
				continue
			}
			target, ok := p.cms.Content[targetID]
			if !ok || (tenantID != "" && target.TenantID != "" && target.TenantID != tenantID) {
				continue
			}
			if target.Fields != nil {
				invSlice := decodeStringSlice(target.Fields[invField])
				if slices.Contains(invSlice, saved.ID) {
					invSlice = slices.DeleteFunc(invSlice, func(s string) bool { return s == saved.ID })
					target.Fields[invField] = invSlice
					invPivots := decodeNestedPivotMap(target.Fields[invField+"_pivots"])
					delete(invPivots, saved.ID)
					if len(invPivots) > 0 {
						target.Fields[invField+"_pivots"] = invPivots
					} else {
						delete(target.Fields, invField+"_pivots")
					}
					target.UpdatedAt = now
					p.cms.Content[targetID] = target
					mutated = true
					invalidateTags = append(invalidateTags, "post:"+targetID, "archive:"+target.Type)
				}
			}
			invEK := relationshipEdgeKey(tenantID, target.Type, targetID, invField, saved.Type, saved.ID)
			delete(p.cms.RelationshipEdges, invEK)
			mutated = true
		}
	}

	if mutated {
		_ = p.cms.persistLocked()
	}
	p.cms.mu.Unlock()

	if len(invalidateTags) > 0 && p.v10 != nil {
		_, _ = p.v10InvalidateTags(ctx, v10UniqueTags(invalidateTags))
	}
}

func (p *Panel) validateUniqueContentFields(
	tenantID, contentType, currentID string,
	groups []FieldGroupSpec,
	values Record,
	verr *ValidationError,
) {
	if p == nil || p.cms == nil || len(values) == 0 || verr == nil {
		return
	}
	var uniqueSpecs []ACFFieldSpec
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if f.Unique != "" && !isACFValueEmpty(values[f.Name]) {
				uniqueSpecs = append(uniqueSpecs, f)
			}
		}
	}
	if len(uniqueSpecs) == 0 {
		return
	}

	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	for _, f := range uniqueSpecs {
		want := strings.TrimSpace(fmt.Sprint(values[f.Name]))
		if want == "" {
			continue
		}
		for _, other := range p.cms.Content {
			if other.ID == currentID || other.Status == StatusTrash {
				continue
			}
			switch f.Unique {
			case "cpt":
				if other.Type != contentType || (tenantID != "" && other.TenantID != "" && other.TenantID != tenantID) {
					continue
				}
			case "tenant":
				if other.TenantID != tenantID {
					continue
				}
			case "global":
				// Check across all types and tenants
			}
			if other.Fields != nil && strings.EqualFold(strings.TrimSpace(fmt.Sprint(other.Fields[f.Name])), want) {
				verr.Add(f.Name, fmt.Sprintf("%s value %q must be unique (%s scope; already used by %s)", f.Label, want, f.Unique, other.ID))
				break
			}
		}
	}
}

func (p *Panel) validateUniqueObjectMetaFields(
	tenantID string,
	target ObjectMetaTarget,
	groups []FieldGroupSpec,
	values Record,
	verr *ValidationError,
) {
	if p == nil || p.cms == nil || len(values) == 0 || verr == nil {
		return
	}
	var uniqueSpecs []ACFFieldSpec
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if f.Unique != "" && !isACFValueEmpty(values[f.Name]) {
				uniqueSpecs = append(uniqueSpecs, f)
			}
		}
	}
	if len(uniqueSpecs) == 0 {
		return
	}
	curKey := objectMetaStorageKey(tenantID, target)
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	for _, f := range uniqueSpecs {
		want := strings.TrimSpace(fmt.Sprint(values[f.Name]))
		if want == "" {
			continue
		}
		for k, rec := range p.cms.ObjectMeta {
			if k == curKey || rec == nil {
				continue
			}
			if f.Unique == "tenant" && tenantID != "" && !strings.HasPrefix(k, tenantID+"|") {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(fmt.Sprint(rec[f.Name])), want) {
				verr.Add(f.Name, fmt.Sprintf("%s value %q must be unique", f.Label, want))
				break
			}
		}
	}
}
