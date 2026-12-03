package admin

import (
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. WordPress 6.5+ Interactivity Directives (`data-wp-interactive`),
//    Interactive Blocks (`wp_accordion`, `wp_tabs`, `query_loop`, Lightbox),
//    and Block Variations (`RegisterBlockVariation`)
// ============================================================================

// BlockVariationSpec models a WordPress `registerBlockVariation` preset (pre-configured block type, attributes, and inner items).
type BlockVariationSpec struct {
	Name        string            `json:"name"`
	BlockType   string            `json:"block_type"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Category    string            `json:"category,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	Keywords    []string          `json:"keywords,omitempty"`
	Attrs       map[string]string `json:"attrs,omitempty"`
	DefaultText string            `json:"default_text,omitempty"`
	IsDefault   bool              `json:"is_default,omitempty"`
}

// RegisterBlockVariation registers a reusable Block Variation preset (e.g. `"hero-callout"`, `"news-grid"`, `"faq-accordion"`).
func (p *Panel) RegisterBlockVariation(spec BlockVariationSpec) error {
	name := Slugify(spec.Name)
	bType := strings.ToLower(strings.TrimSpace(spec.BlockType))
	if name == "" || bType == "" {
		return errors.New("admin: block variation name and block_type are required")
	}
	spec.Name = name
	spec.BlockType = bType
	if spec.Title == "" {
		spec.Title = name
	}
	p.mu.Lock()
	if p.blockVariations == nil {
		p.blockVariations = make(map[string]BlockVariationSpec)
	}
	p.blockVariations[bType+":"+name] = spec
	p.mu.Unlock()
	return nil
}

// BlockVariations returns registered BlockVariations (optionally filtered by blockType) sorted deterministically.
func (p *Panel) BlockVariations(blockType string) []BlockVariationSpec {
	want := strings.ToLower(strings.TrimSpace(blockType))
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]BlockVariationSpec, 0, len(p.blockVariations))
	for _, v := range p.blockVariations {
		if want != "" && v.BlockType != want {
			continue
		}
		cp := v
		cp.Keywords = slices.Clone(v.Keywords)
		if v.Attrs != nil {
			cp.Attrs = make(map[string]string, len(v.Attrs))
			for ak, av := range v.Attrs {
				cp.Attrs[ak] = av
			}
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].BlockType != out[j].BlockType {
			return out[i].BlockType < out[j].BlockType
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// InstantiateBlockVariation creates a pre-configured ContentBlock from a registered variation name.
func (p *Panel) InstantiateBlockVariation(blockType, variationName string) (ContentBlock, bool) {
	key := strings.ToLower(strings.TrimSpace(blockType)) + ":" + Slugify(variationName)
	p.mu.RLock()
	spec, ok := p.blockVariations[key]
	p.mu.RUnlock()
	if !ok {
		return ContentBlock{}, false
	}
	attrs := make(map[string]string, len(spec.Attrs))
	for k, v := range spec.Attrs {
		attrs[k] = v
	}
	return ContentBlock{
		ID:    newRandomID("blk"),
		Type:  spec.BlockType,
		Text:  spec.DefaultText,
		Attrs: attrs,
	}, true
}

type encodedInteractiveBlockPayload struct {
	Kind    string            `json:"kind"`
	ID      string            `json:"id"`
	Text    string            `json:"text,omitempty"`
	Caption string            `json:"caption,omitempty"`
	URL     string            `json:"url,omitempty"`
	Alt     string            `json:"alt,omitempty"`
	Headers []string          `json:"headers,omitempty"`
	Items   []string          `json:"items,omitempty"`
	Rows    [][]string        `json:"rows,omitempty"`
	Attrs   map[string]string `json:"attrs,omitempty"`
}

func encodeInteractiveToken(kind string, blk ContentBlock) string {
	payload := encodedInteractiveBlockPayload{
		Kind:    kind,
		ID:      firstNonEmpty(Slugify(blk.ID), newRandomID("iblk")),
		Text:    blk.Text,
		Caption: blk.Caption,
		URL:     blk.URL,
		Alt:     blk.Alt,
		Headers: blk.Headers,
		Items:   blk.Items,
		Rows:    blk.Rows,
		Attrs:   blk.Attrs,
	}
	raw, _ := json.Marshal(payload)
	return fmt.Sprintf(`[wp_interactive_payload data="%s"]`, base64.RawURLEncoding.EncodeToString(raw))
}

func (p *Panel) registerDefaultV28InteractiveBlocksAndVariations() {
	// 1. `wp_accordion`: Native `<details>` / `<summary>` Accordion (`modern-web-guidance` `accordion`)
	_ = p.RegisterCustomBlock(CustomBlockSpec{
		Type:        "wp_accordion",
		Label:       "Accordion / FAQ (Details)",
		Description: "Accessible <details>/<summary> disclosure group with optional exclusive group name and Expand All toggle.",
		Render: func(_ context.Context, blk ContentBlock) (string, error) {
			return encodeInteractiveToken("accordion", blk), nil
		},
	})

	// 2. `wp_tabs`: Accessible Tabbed Interface (`modern-web-guidance` `tabs`: `focusgroup="tablist nomemory"`, `hidden="until-found"`)
	_ = p.RegisterCustomBlock(CustomBlockSpec{
		Type:        "wp_tabs",
		Label:       "Interactive Tabs (wp_tabs)",
		Description: "Single-row scrollable tablist with selection-follows-focus keyboard navigation and find-in-page panel discovery.",
		Render: func(_ context.Context, blk ContentBlock) (string, error) {
			return encodeInteractiveToken("tabs", blk), nil
		},
	})

	// 3. `query_loop`: WordPress `core/query` Dynamic Post Grid with instant `data-wp-interactive="core/query"` filtering
	_ = p.RegisterCustomBlock(CustomBlockSpec{
		Type:        "query_loop",
		Label:       "Query Loop (core/query)",
		Description: "Dynamic post/CPT archive grid with live category & search filtering via data-wp-interactive.",
		Render: func(_ context.Context, blk ContentBlock) (string, error) {
			return encodeInteractiveToken("query_loop", blk), nil
		},
	})

	// 4. `wp_lightbox_image`: Image with native `<dialog closedby="any">` Lightbox zoom (`core/image` lightbox parity)
	_ = p.RegisterCustomBlock(CustomBlockSpec{
		Type:        "wp_lightbox_image",
		Label:       "Lightbox Image (core/image)",
		Description: "Figure image with button trigger opening a native top-layer <dialog closedby=\"any\"> lightbox.",
		Render: func(_ context.Context, blk ContentBlock) (string, error) {
			return encodeInteractiveToken("lightbox_image", blk), nil
		},
	})

	// Built-in core Block Variations
	for _, v := range []BlockVariationSpec{
		{
			Name:        "post-grid-3col",
			BlockType:   "query_loop",
			Title:       "3-Column Post Grid",
			Description: "Displays the latest 6 posts in a 3-column filterable card grid.",
			Category:    "query",
			Attrs:       map[string]string{"post_type": "post", "per_page": "6", "columns": "3", "show_filters": "true"},
			IsDefault:   true,
		},
		{
			Name:        "pages-directory",
			BlockType:   "query_loop",
			Title:       "Pages Directory Loop",
			Description: "Displays published pages in a 2-column directory layout.",
			Category:    "query",
			Attrs:       map[string]string{"post_type": "page", "per_page": "8", "columns": "2"},
		},
		{
			Name:        "faq-exclusive",
			BlockType:   "wp_accordion",
			Title:       "Exclusive FAQ Accordion",
			Description: "One-open-at-a-time <details name=\"...\"> accordion.",
			Category:    "widgets",
			Attrs:       map[string]string{"exclusive": "true"},
		},
		{
			Name:        "warning-notice",
			BlockType:   "callout",
			Title:       "Warning Callout",
			Description: "High-visibility operational warning callout box.",
			Category:    "text",
			Attrs:       map[string]string{"variation": "warning"},
			DefaultText: "Important operational notice.",
		},
	} {
		_ = p.RegisterBlockVariation(v)
	}
}

var (
	wpInteractivePayloadRe = regexp.MustCompile(`(?is)(?:<p>\s*)?\[wp_interactive_payload\s+data=(?:"|&quot;|&#34;)([A-Za-z0-9_-]+)(?:"|&quot;|&#34;)\s*\](?:\s*</p>)?`)
	wpQueryShortcodeRe     = regexp.MustCompile(`(?is)(?:<p>\s*)?\[query_loop([^\]]*)/?\](?:\s*</p>)?`)
	wpQueryCommentRe       = regexp.MustCompile(`(?is)<!--\s*wp:query\s+(\{.*?\})\s*/-->`)
)

// ExpandInteractiveBlocksHTML expands `wp_accordion`, `wp_tabs`, `query_loop`, `wp_lightbox_image`,
// `[query_loop ...]` shortcodes, and `<!-- wp:query {...} /-->` comments into accessible, strict-CSP
// HTML5 wired with `data-wp-interactive` attributes.
func (p *Panel) ExpandInteractiveBlocksHTML(ctx context.Context, tenantID, siteURL string, rawHTML string) string {
	_ = ctx
	out := rawHTML

	if strings.Contains(out, "wp_interactive_payload") {
		out = wpInteractivePayloadRe.ReplaceAllStringFunc(out, func(full string) string {
			sub := wpInteractivePayloadRe.FindStringSubmatch(full)
			if len(sub) < 2 {
				return ""
			}
			decoded, err := base64.RawURLEncoding.DecodeString(sub[1])
			if err != nil {
				return ""
			}
			var pl encodedInteractiveBlockPayload
			if json.Unmarshal(decoded, &pl) != nil {
				return ""
			}
			switch pl.Kind {
			case "accordion":
				return renderV28AccordionBlockHTML(pl)
			case "tabs":
				return renderV28TabsBlockHTML(pl)
			case "query_loop":
				return p.renderV28QueryLoopHTML(tenantID, siteURL, pl.ID, pl.Attrs)
			case "lightbox_image":
				return renderV28LightboxImageHTML(pl)
			}
			return ""
		})
	}

	if strings.Contains(out, "[query_loop") {
		norm := normalizeEscapedShortcodeBrackets(out)
		out = wpQueryShortcodeRe.ReplaceAllStringFunc(norm, func(full string) string {
			sub := wpQueryShortcodeRe.FindStringSubmatch(full)
			var attrs map[string]string
			if len(sub) >= 2 {
				attrs = parseShortcodeAttrs(sub[1])
			}
			return p.renderV28QueryLoopHTML(tenantID, siteURL, newRandomID("qloop"), attrs)
		})
	}

	if strings.Contains(out, "wp:query") {
		out = wpQueryCommentRe.ReplaceAllStringFunc(out, func(full string) string {
			sub := wpQueryCommentRe.FindStringSubmatch(full)
			if len(sub) < 2 {
				return full
			}
			var qEnv struct {
				Query struct {
					PostType string `json:"postType"`
					PerPage  int    `json:"perPage"`
					Category string `json:"category"`
				} `json:"query"`
			}
			_ = json.Unmarshal([]byte(sub[1]), &qEnv)
			attrs := map[string]string{
				"post_type":    firstNonEmpty(qEnv.Query.PostType, "post"),
				"per_page":     strconv.Itoa(max(1, qEnv.Query.PerPage)),
				"category":     qEnv.Query.Category,
				"show_filters": "true",
			}
			return p.renderV28QueryLoopHTML(tenantID, siteURL, newRandomID("qloop"), attrs)
		})
	}

	return out
}

func extractPairsFromPayload(pl encodedInteractiveBlockPayload) [][2]string {
	var pairs [][2]string
	for _, r := range pl.Rows {
		if len(r) >= 2 && strings.TrimSpace(r[0]) != "" {
			pairs = append(pairs, [2]string{strings.TrimSpace(r[0]), strings.TrimSpace(r[1])})
		}
	}
	if len(pairs) == 0 && len(pl.Headers) > 0 {
		for i, h := range pl.Headers {
			body := ""
			if i < len(pl.Items) {
				body = pl.Items[i]
			}
			if strings.TrimSpace(h) != "" {
				pairs = append(pairs, [2]string{strings.TrimSpace(h), strings.TrimSpace(body)})
			}
		}
	}
	if len(pairs) == 0 && len(pl.Items) > 0 {
		for _, it := range pl.Items {
			parts := strings.SplitN(it, "::", 2)
			if len(parts) == 2 {
				pairs = append(pairs, [2]string{strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])})
			} else if strings.TrimSpace(it) != "" {
				pairs = append(pairs, [2]string{strings.TrimSpace(it), ""})
			}
		}
	}
	return pairs
}

// renderV28AccordionBlockHTML follows `modern-web-guidance` `accordion`:
// - Adjacent `<details>` elements (with zero headings inside `<summary>`).
// - Optional `name="..."` for exclusive accordions, or an `aria-expanded` Expand/Collapse All button when non-exclusive.
func renderV28AccordionBlockHTML(pl encodedInteractiveBlockPayload) string {
	pairs := extractPairsFromPayload(pl)
	if len(pairs) == 0 {
		return ""
	}
	exclusive := pl.Attrs != nil && (pl.Attrs["exclusive"] == "true" || pl.Attrs["exclusive"] == "1")
	accID := "wp-acc-" + Slugify(pl.ID)
	heading := strings.TrimSpace(pl.Text)

	var b strings.Builder
	if heading != "" {
		headID := accID + "-heading"
		fmt.Fprintf(&b, `<section id="%s" class="wp-block-accordion accordion" data-wp-interactive="core/accordion" aria-labelledby="%s">`,
			html.EscapeString(accID), html.EscapeString(headID))
		fmt.Fprintf(&b, `<h2 id="%s">%s</h2>`, html.EscapeString(headID), html.EscapeString(heading))
	} else {
		label := "Accordion"
		if pl.Caption != "" {
			label = pl.Caption
		}
		fmt.Fprintf(&b, `<div id="%s" class="wp-block-accordion accordion" data-wp-interactive="core/accordion" aria-label="%s">`,
			html.EscapeString(accID), html.EscapeString(label))
	}

	if !exclusive && len(pairs) > 1 {
		fmt.Fprintf(&b, `<button type="button" class="wp-accordion-toggle-all" commandfor="%s" command="--toggle-all" data-wp-on--click="actions.toggleAll" aria-expanded="false"><span class="expand">Expand all</span><span class="collapse">Collapse all</span></button>`,
			html.EscapeString(accID))
	}

	nameAttr := ""
	if exclusive {
		nameAttr = fmt.Sprintf(` name="%s-group"`, html.EscapeString(accID))
	}
	for idx, pr := range pairs {
		openAttr := ""
		if idx == 0 && pl.Attrs != nil && pl.Attrs["open_first"] == "true" {
			openAttr = " open"
		}
		fmt.Fprintf(&b, `<details%s%s><summary>%s</summary><div class="wp-accordion-body"><p>%s</p></div></details>`,
			nameAttr, openAttr, html.EscapeString(pr[0]), renderSafeInlineMarkdown(pr[1]))
	}

	if heading != "" {
		b.WriteString(`</section>`)
	} else {
		b.WriteString(`</div>`)
	}
	return b.String()
}

// renderV28TabsBlockHTML follows `modern-web-guidance` `tabs`:
// - `focusgroup="tablist nomemory"` + `role="tablist"` with `<button type="button" role="tab" aria-selected="...">` (no `aria-controls`).
// - Initial selected state rendered in SSR HTML (`aria-selected="true"` + `focusgroupstart` on tab 0; `hidden="until-found"` on inactive panels).
// - Padding/border placed on `.wp-tab-panel-inner` child rather than `[role="tabpanel"]` itself so `hidden="until-found"` leaves zero empty strip.
func renderV28TabsBlockHTML(pl encodedInteractiveBlockPayload) string {
	pairs := extractPairsFromPayload(pl)
	if len(pairs) == 0 {
		return ""
	}
	baseID := "wp-tabs-" + Slugify(pl.ID)
	label := firstNonEmpty(strings.TrimSpace(pl.Text), strings.TrimSpace(pl.Caption), "Content tabs")

	var b strings.Builder
	fmt.Fprintf(&b, `<div id="%s" class="wp-block-tabs tabs" data-wp-interactive="core/tabs">`, html.EscapeString(baseID))
	fmt.Fprintf(&b, `<div class="wp-block-tabs-list" role="tablist" focusgroup="tablist nomemory" aria-label="%s">`, html.EscapeString(label))
	for i, pr := range pairs {
		tabID := fmt.Sprintf("%s-tab-%d", baseID, i+1)
		sel := "false"
		extra := ` tabindex="-1"`
		if i == 0 {
			sel = "true"
			extra = ` focusgroupstart`
		}
		fmt.Fprintf(&b, `<button type="button" role="tab" id="%s" aria-selected="%s"%s data-wp-on--click="actions.selectTab"><span>%s</span></button>`,
			html.EscapeString(tabID), sel, extra, html.EscapeString(pr[0]))
	}
	b.WriteString(`</div><div class="wp-block-tabs-panels">`)
	for i, pr := range pairs {
		tabID := fmt.Sprintf("%s-tab-%d", baseID, i+1)
		panelID := fmt.Sprintf("%s-panel-%d", baseID, i+1)
		stateAttr := ` tabindex="0"`
		if i > 0 {
			stateAttr = ` hidden="until-found"`
		}
		fmt.Fprintf(&b, `<div id="%s" role="tabpanel" aria-labelledby="%s"%s><div class="wp-tab-panel-inner"><p>%s</p></div></div>`,
			html.EscapeString(panelID), html.EscapeString(tabID), stateAttr, renderSafeInlineMarkdown(pr[1]))
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// renderV28LightboxImageHTML renders a figure with a declarative button that opens the shared `<dialog id="wp-lightbox-dialog" closedby="any">`.
func renderV28LightboxImageHTML(pl encodedInteractiveBlockPayload) string {
	if !IsSafeHrefOrSrc(pl.URL) || strings.TrimSpace(pl.URL) == "" {
		return ""
	}
	caption := firstNonEmpty(strings.TrimSpace(pl.Caption), strings.TrimSpace(pl.Alt))
	ctxJSON, _ := json.Marshal(map[string]string{
		"src":     pl.URL,
		"alt":     pl.Alt,
		"caption": caption,
	})
	var b strings.Builder
	fmt.Fprintf(&b, `<figure class="wp-block-image wp-lightbox-container" data-wp-interactive="core/image" data-wp-context='%s'>`,
		html.EscapeString(string(ctxJSON)))
	fmt.Fprintf(&b, `<button type="button" class="wp-lightbox-trigger" command="show-modal" commandfor="wp-lightbox-dialog" data-wp-on--click="actions.openLightbox" aria-label="Enlarge image: %s">`,
		html.EscapeString(firstNonEmpty(pl.Alt, caption, "Image")))
	fmt.Fprintf(&b, `<img src=%q alt=%q loading="lazy">`, html.EscapeString(pl.URL), html.EscapeString(pl.Alt))
	b.WriteString(`</button>`)
	if pl.Caption != "" {
		fmt.Fprintf(&b, `<figcaption>%s</figcaption>`, html.EscapeString(pl.Caption))
	}
	b.WriteString(`</figure>`)
	return b.String()
}

func (p *Panel) renderV28QueryLoopHTML(tenantID, siteURL, loopID string, attrs map[string]string) string {
	cType := "post"
	perPage := 6
	cols := 3
	catFilter := ""
	showFilters := false
	if attrs != nil {
		if pt := Slugify(attrs["post_type"]); pt != "" {
			cType = pt
		}
		if pp, err := strconv.Atoi(attrs["per_page"]); err == nil && pp >= 1 && pp <= 48 {
			perPage = pp
		}
		if c, err := strconv.Atoi(attrs["columns"]); err == nil && c >= 1 && c <= 4 {
			cols = c
		}
		catFilter = Slugify(attrs["category"])
		showFilters = attrs["show_filters"] == "true" || attrs["show_filters"] == "1"
	}

	items := p.listPublicDeliverableContent(tenantID, cType, "")
	allTerms := p.ListTerms(tenantID, "category")
	termByID := make(map[string]Term, len(allTerms))
	for _, tm := range allTerms {
		termByID[tm.ID] = tm
	}

	var matched []ContentItem
	usedCatSlugs := make(map[string]string)
	for _, it := range items {
		var itemCats []string
		for _, tid := range it.TermIDs {
			if tm, ok := termByID[tid]; ok {
				itemCats = append(itemCats, tm.Slug)
				usedCatSlugs[tm.Slug] = tm.Name
			}
		}
		if catFilter != "" && !slices.Contains(itemCats, catFilter) {
			continue
		}
		matched = append(matched, it)
		if len(matched) >= perPage {
			break
		}
	}

	ctxJSON, _ := json.Marshal(map[string]any{"activeTerm": "all", "search": ""})
	var b strings.Builder
	fmt.Fprintf(&b, `<section id="%s" class="wp-block-query wp-query-cols-%d" data-wp-interactive="core/query" data-wp-context='%s' aria-label="Content query loop">`,
		html.EscapeString(loopID), cols, html.EscapeString(string(ctxJSON)))

	if showFilters && len(usedCatSlugs) > 0 {
		b.WriteString(`<div class="wp-query-filter-bar" role="toolbar" aria-label="Filter entries">`)
		b.WriteString(`<button type="button" class="wp-taxonomy-chip is-active" data-wp-filter-term="all" data-wp-on--click="actions.filterTerm" aria-pressed="true">All</button>`)
		catKeys := make([]string, 0, len(usedCatSlugs))
		for k := range usedCatSlugs {
			catKeys = append(catKeys, k)
		}
		sort.Strings(catKeys)
		for _, ck := range catKeys {
			fmt.Fprintf(&b, `<button type="button" class="wp-taxonomy-chip" data-wp-filter-term="%s" data-wp-on--click="actions.filterTerm" aria-pressed="false">%s</button>`,
				html.EscapeString(ck), html.EscapeString(usedCatSlugs[ck]))
		}
		b.WriteString(`</div>`)
	}

	b.WriteString(`<div class="wp-query-grid">`)
	for _, it := range matched {
		var catTokens []string
		for _, tid := range it.TermIDs {
			if tm, ok := termByID[tid]; ok {
				catTokens = append(catTokens, tm.Slug)
			}
		}
		link := p.ContentPermalinkURL(siteURL, tenantID, it)
		b.WriteString(fmt.Sprintf(`<article class="wp-block-post-card" data-wp-terms="%s" data-wp-title="%s">`,
			html.EscapeString(strings.Join(catTokens, " ")),
			html.EscapeString(strings.ToLower(it.Title))))
		fmt.Fprintf(&b, `<h3><a href="%s">%s</a></h3>`, html.EscapeString(link), html.EscapeString(it.Title))
		if it.Excerpt != "" {
			fmt.Fprintf(&b, `<p>%s</p>`, html.EscapeString(it.Excerpt))
		}
		b.WriteString(`</article>`)
	}
	b.WriteString(`</div></section>`)
	return b.String()
}

// RenderPublicLightboxDialogHTML returns the shared native `<dialog id="wp-lightbox-dialog" closedby="any">`
// (with zero redundant `role="dialog"` or `aria-modal` per `modern-web-guidance` `dialog` Rule 1).
func RenderPublicLightboxDialogHTML() string {
	return `<dialog id="wp-lightbox-dialog" class="wp-lightbox-dialog" closedby="any" aria-labelledby="wp-lightbox-caption">
  <div class="wp-lightbox-frame">
    <form method="dialog" class="wp-lightbox-close-form">
      <button value="close" class="wp-site-btn wp-lightbox-close" autofocus>Close</button>
    </form>
    <img id="wp-lightbox-img" src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7" alt="">
    <h1 id="wp-lightbox-caption" class="wp-lightbox-caption">Image preview</h1>
  </div>
</dialog>`
}

// ============================================================================
// 2. WordPress FSE `wp_navigation` Entity & Classic-to-Block Menu Sync Engine
// ============================================================================

// WPNavigation models a versioned WordPress FSE `wp_navigation` block menu entity.
type WPNavigation struct {
	ID             string     `json:"id"`
	TenantID       string     `json:"tenant_id,omitempty"`
	Slug           string     `json:"slug"`
	Title          string     `json:"title"`
	Status         string     `json:"status"`       // publish | draft
	OverlayMenu    string     `json:"overlay_menu"` // mobile (default) | always | never
	Location       string     `json:"location"`     // primary | footer | ""
	SourceMenuSlug string     `json:"source_menu_slug,omitempty"`
	Items          []MenuItem `json:"items"`
	Version        int        `json:"version"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// WPNavigationInput carries create/update parameters for `SaveWPNavigation`.
type WPNavigationInput struct {
	ID          string     `json:"id,omitempty"`
	Slug        string     `json:"slug,omitempty"`
	Title       string     `json:"title"`
	Status      string     `json:"status,omitempty"`
	OverlayMenu string     `json:"overlay_menu,omitempty"`
	Location    string     `json:"location,omitempty"`
	Items       []MenuItem `json:"items,omitempty"`
}

func v28NavigationSettingsKey(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "__wp_navigation__"
	}
	return "__wp_navigation__:" + tid
}

func (p *Panel) loadWPNavigationsMap(tenantID string) map[string]WPNavigation {
	out := make(map[string]WPNavigation)
	if p == nil || p.cms == nil {
		return out
	}
	key := v28NavigationSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["nav_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (p *Panel) saveWPNavigationsMap(tenantID string, m map[string]WPNavigation) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	key := v28NavigationSettingsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"nav_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// ListWPNavigations returns all `wp_navigation` menus for tenantID sorted newest-updated first.
func (p *Panel) ListWPNavigations(tenantID string) []WPNavigation {
	m := p.loadWPNavigationsMap(tenantID)
	out := make([]WPNavigation, 0, len(m))
	for _, nv := range m {
		out = append(out, nv)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].Title < out[j].Title
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// GetWPNavigation looks up a `wp_navigation` menu by ID or slug.
func (p *Panel) GetWPNavigation(tenantID, idOrSlug string) (WPNavigation, bool) {
	tok := strings.TrimSpace(idOrSlug)
	if tok == "" {
		return WPNavigation{}, false
	}
	m := p.loadWPNavigationsMap(tenantID)
	if nv, ok := m[tok]; ok {
		return nv, true
	}
	wantSlug := Slugify(tok)
	for _, nv := range m {
		if nv.Slug == wantSlug {
			return nv, true
		}
	}
	return WPNavigation{}, false
}

// SaveWPNavigation creates or updates a versioned `wp_navigation` FSE menu.
func (p *Panel) SaveWPNavigation(ctx context.Context, pr *Principal, in WPNavigationInput) (WPNavigation, error) {
	if err := p.checkCapability(ctx, pr, "navigation.save", "navigation", "edit_theme_options"); err != nil {
		return WPNavigation{}, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		ve := &ValidationError{}
		ve.Add("title", "Navigation menu title is required")
		return WPNavigation{}, ve
	}
	slug := Slugify(in.Slug)
	if slug == "" {
		slug = Slugify(title)
	}
	if slug == "" {
		slug = "navigation"
	}
	status := "publish"
	if strings.EqualFold(strings.TrimSpace(in.Status), "draft") {
		status = "draft"
	}
	overlay := strings.ToLower(strings.TrimSpace(in.OverlayMenu))
	if overlay != "always" && overlay != "never" {
		overlay = "mobile"
	}
	loc := Slugify(in.Location)

	var cleanItems []MenuItem
	for _, it := range in.Items {
		lbl := strings.TrimSpace(it.Label)
		u := strings.TrimSpace(it.URL)
		if lbl == "" || (!IsSafeHrefOrSrc(u) && u != "#") {
			continue
		}
		if it.ID == "" {
			it.ID = newRandomID("navitem")
		}
		it.Label = lbl
		it.URL = u
		cleanItems = append(cleanItems, it)
	}

	tid := effectiveTenantID(pr, true)
	m := p.loadWPNavigationsMap(tid)
	now := time.Now().UTC()

	var existing *WPNavigation
	if cleanID := strings.TrimSpace(in.ID); cleanID != "" {
		if ex, ok := m[cleanID]; ok {
			existing = &ex
		}
	}
	if existing == nil {
		for _, cand := range m {
			if cand.Slug == slug {
				cp := cand
				existing = &cp
				break
			}
		}
	}

	// If assigning a location (e.g. "primary"), clear that location from any other wp_navigation
	if loc != "" {
		for k, other := range m {
			if other.Location == loc && (existing == nil || other.ID != existing.ID) {
				other.Location = ""
				m[k] = other
			}
		}
	}

	var out WPNavigation
	if existing != nil {
		out = *existing
		out.Title = title
		out.Slug = slug
		out.Status = status
		out.OverlayMenu = overlay
		out.Location = loc
		if in.Items != nil {
			out.Items = cleanItems
		}
		out.Version = existing.Version + 1
		out.UpdatedAt = now
	} else {
		out = WPNavigation{
			ID:          newRandomID("wpnav"),
			TenantID:    tid,
			Slug:        slug,
			Title:       title,
			Status:      status,
			OverlayMenu: overlay,
			Location:    loc,
			Items:       cleanItems,
			Version:     1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
	}
	m[out.ID] = out
	if err := p.saveWPNavigationsMap(tid, m); err != nil {
		return WPNavigation{}, err
	}
	p.v10InvalidateTags(ctx, []string{"site", "menu:primary", "menu:footer"})
	_ = p.recordAudit(ctx, pr, "wp_navigation.saved", "navigation", out.ID, fmt.Sprintf("Saved wp_navigation %q (v%d)", out.Title, out.Version), nil)
	return out, nil
}

// DeleteWPNavigation removes a `wp_navigation` menu by ID or slug.
func (p *Panel) DeleteWPNavigation(ctx context.Context, pr *Principal, idOrSlug string) error {
	if err := p.checkCapability(ctx, pr, "navigation.delete", "navigation", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	nv, ok := p.GetWPNavigation(tid, idOrSlug)
	if !ok {
		return ErrNotFound
	}
	m := p.loadWPNavigationsMap(tid)
	delete(m, nv.ID)
	if err := p.saveWPNavigationsMap(tid, m); err != nil {
		return err
	}
	p.v10InvalidateTags(ctx, []string{"site", "menu:primary", "menu:footer"})
	return p.recordAudit(ctx, pr, "wp_navigation.deleted", "navigation", nv.ID, fmt.Sprintf("Deleted wp_navigation %q", nv.Title), nil)
}

// ImportClassicMenuToWPNavigation converts a Classic `Appearance -> Menus` `NavigationMenu`
// into a versioned FSE `wp_navigation` entity preserving nested submenus and locations.
func (p *Panel) ImportClassicMenuToWPNavigation(ctx context.Context, pr *Principal, classicMenuSlug, targetLocation string) (WPNavigation, error) {
	if err := p.checkCapability(ctx, pr, "navigation.import", "navigation", "edit_theme_options"); err != nil {
		return WPNavigation{}, err
	}
	tid := effectiveTenantID(pr, true)
	mn, ok := p.GetMenu(tid, classicMenuSlug)
	if !ok {
		mn, ok = p.ResolveMenuForLocation(tid, classicMenuSlug)
	}
	if !ok {
		return WPNavigation{}, ErrNotFound
	}
	loc := Slugify(targetLocation)
	if loc == "" && len(mn.Locations) > 0 {
		loc = Slugify(mn.Locations[0])
	}
	saved, err := p.SaveWPNavigation(ctx, pr, WPNavigationInput{
		Slug:        firstNonEmpty(mn.Slug, mn.Location, "imported-menu"),
		Title:       firstNonEmpty(mn.Title, "Imported Classic Menu"),
		Status:      "publish",
		OverlayMenu: "mobile",
		Location:    loc,
		Items:       slices.Clone(mn.Items),
	})
	if err != nil {
		return WPNavigation{}, err
	}
	m := p.loadWPNavigationsMap(tid)
	cur := m[saved.ID]
	cur.SourceMenuSlug = firstNonEmpty(mn.Slug, mn.Location)
	m[saved.ID] = cur
	_ = p.saveWPNavigationsMap(tid, m)
	return cur, nil
}

// ResolveWPNavigationForLocation returns the published `wp_navigation` assigned to `location` (e.g. `"primary"` or `"footer"`).
func (p *Panel) ResolveWPNavigationForLocation(tenantID, location string) (WPNavigation, bool) {
	loc := Slugify(location)
	if loc == "" {
		return WPNavigation{}, false
	}
	for _, nv := range p.ListWPNavigations(tenantID) {
		if nv.Status == "publish" && nv.Location == loc && len(nv.Items) > 0 {
			return nv, true
		}
	}
	return WPNavigation{}, false
}

// RenderWPNavigationInnerHTML renders the responsive `<nav>` inner contents following `modern-web-guidance` `navbar`:
//   - A `<button class="wp-nav-mobile-toggle" type="button" popovertarget="..." popovertargetaction="toggle" aria-controls="..."><span>Menu</span></button>`
//     when `overlayMode` != `"never"`.
//   - Nested submenus triggered by `<button type="button" class="wp-nav-submenu-toggle" aria-expanded="false" aria-controls="...">`
//     followed immediately by `<ul id="..." class="wp-nav-submenu">` (never `<details>`/`<summary>`).
func RenderWPNavigationInnerHTML(navID string, items []MenuItem, currentPath, overlayMode string) string {
	if len(items) == 0 {
		return ""
	}
	listID := Slugify(navID)
	if listID == "" {
		listID = "wp-primary-nav-list"
	}
	var b strings.Builder
	if overlayMode != "never" {
		fmt.Fprintf(&b, `<button class="wp-nav-mobile-toggle" type="button" popovertarget="%s" popovertargetaction="toggle" aria-controls="%s"><span>Menu</span></button>`,
			html.EscapeString(listID), html.EscapeString(listID))
	}
	popAttr := ` popover="auto"`
	if overlayMode == "never" {
		popAttr = ""
	}
	fmt.Fprintf(&b, `<ul id="%s" class="wp-nav-menu wp-block-navigation__container"%s>`, html.EscapeString(listID), popAttr)
	renderWPNavItemsInto(&b, listID, items, currentPath, 0)
	b.WriteString(`</ul>`)
	return b.String()
}

func renderWPNavItemsInto(b *strings.Builder, prefixID string, items []MenuItem, currentPath string, depth int) {
	for idx, mi := range items {
		if !IsSafeHrefOrSrc(mi.URL) && mi.URL != "#" {
			continue
		}
		hasKids := len(mi.Children) > 0 && depth < 4
		cls := "menu-item"
		if hasKids {
			cls += " menu-item-has-children wp-nav-dropdown"
		}
		if extra := sanitizeMenuItemCSSClasses(mi.CSSClasses); extra != "" {
			cls += " " + extra
		}
		fmt.Fprintf(b, `<li class="%s">`, html.EscapeString(cls))
		curAttr := ""
		if currentPath != "" && (mi.URL == currentPath || (mi.URL == "/" && currentPath == "/")) {
			curAttr = ` aria-current="page"`
		}
		targetAttr := ""
		if mi.Target == "_blank" {
			targetAttr = ` target="_blank" rel="noopener"`
		}
		fmt.Fprintf(b, `<a href="%s"%s%s>%s</a>`,
			html.EscapeString(mi.URL), curAttr, targetAttr, html.EscapeString(mi.Label))
		if hasKids {
			subID := fmt.Sprintf("%s-sub-%d-%d", prefixID, depth, idx+1)
			fmt.Fprintf(b, `<button type="button" class="wp-nav-submenu-toggle" aria-expanded="false" aria-controls="%s" data-wp-on--click="actions.toggleSubmenu"><span class="screen-reader-text">%s submenu</span><span aria-hidden="true">&#9662;</span></button>`,
				html.EscapeString(subID), html.EscapeString(mi.Label))
			fmt.Fprintf(b, `<ul id="%s" class="wp-nav-submenu">`, html.EscapeString(subID))
			renderWPNavItemsInto(b, subID, mi.Children, currentPath, depth+1)
			b.WriteString(`</ul>`)
		}
		b.WriteString(`</li>`)
	}
}

// ============================================================================
// 3. WP-CLI-Style Subcommand Engine (`Panel.RunCLI`) & Dry-Run `search-replace`
// ============================================================================

// SearchReplaceOptions configures `Panel.SearchReplaceContent` (`wp search-replace` parity).
type SearchReplaceOptions struct {
	Old         string
	New         string
	DryRun      bool
	PostType    string // optional filter, e.g. "post" or "page"
	IncludeMeta bool
}

// SearchReplaceTableCount summarizes replacements within one logical table/scope.
type SearchReplaceTableCount struct {
	Table        string `json:"table"`
	Replacements int    `json:"replacements"`
	RowsAffected int    `json:"rows_affected"`
}

// SearchReplaceReport captures the dry-run or committed result of `SearchReplaceContent`.
type SearchReplaceReport struct {
	Old               string                    `json:"old"`
	New               string                    `json:"new"`
	DryRun            bool                      `json:"dry_run"`
	TotalReplacements int                       `json:"total_replacements"`
	TotalRowsAffected int                       `json:"total_rows_affected"`
	Tables            []SearchReplaceTableCount `json:"tables"`
}

// SearchReplaceContent performs deterministic WP-CLI-style `search-replace` across content titles, excerpts,
// structured blocks (`Text`, `Caption`, `Alt`, `URL`, `Items`), custom fields, and `wp_block` synced blocks.
// When `opts.DryRun == true`, zero state is mutated while exact replacement counts are returned.
func (p *Panel) SearchReplaceContent(ctx context.Context, pr *Principal, opts SearchReplaceOptions) (SearchReplaceReport, error) {
	if err := p.checkCapability(ctx, pr, "cli.search_replace", "tools", "manage_options"); err != nil {
		return SearchReplaceReport{}, err
	}
	needle := opts.Old
	if needle == "" {
		return SearchReplaceReport{}, errors.New("admin: search string must not be empty")
	}
	repl := opts.New
	if needle == repl {
		return SearchReplaceReport{Old: needle, New: repl, DryRun: opts.DryRun}, nil
	}
	tid := effectiveTenantID(pr, true)
	wantType := Slugify(opts.PostType)

	replaceStr := func(s string) (string, int) {
		n := strings.Count(s, needle)
		if n == 0 {
			return s, 0
		}
		return strings.ReplaceAll(s, needle, repl), n
	}

	var postsReps, postsRows, metaReps, metaRows int
	items := p.ListContent(tid, wantType, "", "")
	for _, it := range items {
		rowChanges := 0
		rowMetaChanges := 0

		newTitle, c := replaceStr(it.Title)
		rowChanges += c
		newExc, c := replaceStr(it.Excerpt)
		rowChanges += c

		newBlocks := slices.Clone(it.Blocks)
		for bi := range newBlocks {
			blk := newBlocks[bi]
			if v, n := replaceStr(blk.Text); n > 0 {
				blk.Text = v
				rowChanges += n
			}
			if v, n := replaceStr(blk.Caption); n > 0 {
				blk.Caption = v
				rowChanges += n
			}
			if v, n := replaceStr(blk.Alt); n > 0 {
				blk.Alt = v
				rowChanges += n
			}
			if v, n := replaceStr(blk.URL); n > 0 && IsSafeHrefOrSrc(v) {
				blk.URL = v
				rowChanges += n
			}
			if len(blk.Items) > 0 {
				itemsCopy := slices.Clone(blk.Items)
				for ii := range itemsCopy {
					if v, n := replaceStr(itemsCopy[ii]); n > 0 {
						itemsCopy[ii] = v
						rowChanges += n
					}
				}
				blk.Items = itemsCopy
			}
			newBlocks[bi] = blk
		}

		newFields := cloneRecord(it.Fields)
		if opts.IncludeMeta && len(newFields) > 0 {
			for fk, fv := range newFields {
				if sVal, ok := fv.(string); ok {
					if nv, n := replaceStr(sVal); n > 0 {
						newFields[fk] = nv
						rowMetaChanges += n
					}
				}
			}
		}

		if rowChanges > 0 {
			postsReps += rowChanges
			postsRows++
		}
		if rowMetaChanges > 0 {
			metaReps += rowMetaChanges
			metaRows++
		}

		if !opts.DryRun && (rowChanges > 0 || rowMetaChanges > 0) {
			sticky := it.Sticky
			ord := it.MenuOrder
			_, err := p.SaveContent(ctx, pr, it.Type, it.ID, ContentInput{
				Title:           newTitle,
				Slug:            it.Slug,
				Excerpt:         newExc,
				Status:          it.Status,
				Visibility:      it.Visibility,
				CommentStatus:   it.CommentStatus,
				AuthorID:        it.AuthorID,
				ParentID:        it.ParentID,
				FeaturedMediaID: it.FeaturedMediaID,
				TermIDs:         it.TermIDs,
				Sticky:          &sticky,
				MenuOrder:       &ord,
				Blocks:          newBlocks,
				Fields:          newFields,
				ChangeNote:      fmt.Sprintf("search-replace %q -> %q", needle, repl),
			})
			if err != nil {
				return SearchReplaceReport{}, err
			}
		}
	}

	// Also scan `wp_block` Synced Blocks when PostType filter is empty or "wp_block"
	var syncedReps, syncedRows int
	if wantType == "" || wantType == "wp-block" || wantType == "wp_block" {
		for _, sb := range p.ListSyncedBlocks(tid, "") {
			sbChanges := 0
			newTitle, c := replaceStr(sb.Title)
			sbChanges += c
			newBlocks := slices.Clone(sb.Blocks)
			for bi := range newBlocks {
				if v, n := replaceStr(newBlocks[bi].Text); n > 0 {
					newBlocks[bi].Text = v
					sbChanges += n
				}
			}
			if sbChanges > 0 {
				syncedReps += sbChanges
				syncedRows++
				if !opts.DryRun {
					_, _ = p.SaveSyncedBlock(ctx, pr, SyncedBlockInput{
						ID:          sb.ID,
						Slug:        sb.Slug,
						Title:       newTitle,
						Description: sb.Description,
						Category:    sb.Category,
						SyncStatus:  sb.SyncStatus,
						Blocks:      newBlocks,
					})
				}
			}
		}
	}

	tables := []SearchReplaceTableCount{
		{Table: "wp_posts", Replacements: postsReps, RowsAffected: postsRows},
		{Table: "wp_postmeta", Replacements: metaReps, RowsAffected: metaRows},
		{Table: "wp_blocks", Replacements: syncedReps, RowsAffected: syncedRows},
	}
	totalReps := postsReps + metaReps + syncedReps
	totalRows := postsRows + metaRows + syncedRows
	if !opts.DryRun && totalReps > 0 {
		_ = p.recordAudit(ctx, pr, "cli.search_replace", "tools", tid,
			fmt.Sprintf("Replaced %q -> %q (%d replacements across %d rows)", needle, repl, totalReps, totalRows), nil)
	}
	return SearchReplaceReport{
		Old:               needle,
		New:               repl,
		DryRun:            opts.DryRun,
		TotalReplacements: totalReps,
		TotalRowsAffected: totalRows,
		Tables:            tables,
	}, nil
}

// parseCLIFlags extracts `--key=val` and `--flag` switches while preserving positional arguments.
func parseCLIFlags(args []string) (positional []string, flags map[string]string) {
	flags = make(map[string]string)
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !strings.HasPrefix(tok, "--") {
			positional = append(positional, tok)
			continue
		}
		trimmed := strings.TrimPrefix(tok, "--")
		if eq := strings.IndexByte(trimmed, '='); eq >= 0 {
			flags[trimmed[:eq]] = trimmed[eq+1:]
		} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") &&
			trimmed != "dry-run" && trimmed != "json" && trimmed != "skip-columns" && trimmed != "all-tables" {
			// Peek boolean-known flags vs key-value flags
			if trimmed == "format" || trimmed == "post_type" || trimmed == "post-type" || trimmed == "status" ||
				trimmed == "title" || trimmed == "content" || trimmed == "role" || trimmed == "email" || trimmed == "user_pass" {
				flags[trimmed] = args[i+1]
				i++
				continue
			}
			flags[trimmed] = "true"
		} else {
			flags[trimmed] = "true"
		}
	}
	if flags["json"] == "true" && flags["format"] == "" {
		flags["format"] = "json"
	}
	return positional, flags
}

func writeCLIRows(w io.Writer, format string, headers []string, rows [][]string, jsonItems any) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(jsonItems)
	case "count":
		fmt.Fprintf(w, "%d\n", len(rows))
	case "ids":
		var ids []string
		for _, r := range rows {
			if len(r) > 0 {
				ids = append(ids, r[0])
			}
		}
		fmt.Fprintln(w, strings.Join(ids, " "))
	case "csv":
		cw := csv.NewWriter(w)
		_ = cw.Write(headers)
		for _, r := range rows {
			_ = cw.Write(r)
		}
		cw.Flush()
	default: // "table"
		widths := make([]int, len(headers))
		for i, h := range headers {
			widths[i] = len(h)
		}
		for _, r := range rows {
			for i := 0; i < len(headers) && i < len(r); i++ {
				if len(r[i]) > widths[i] {
					widths[i] = len(r[i])
				}
			}
		}
		printRow := func(cols []string) {
			for i := range headers {
				val := ""
				if i < len(cols) {
					val = cols[i]
				}
				if i > 0 {
					_, _ = io.WriteString(w, "  ")
				}
				fmt.Fprintf(w, "%-*s", widths[i], val)
			}
			_, _ = io.WriteString(w, "\n")
		}
		printRow(headers)
		for _, r := range rows {
			printRow(r)
		}
	}
}

// RunCLI executes a transport-agnostic WP-CLI-compatible command (`post`, `user`, `option`, `plugin`,
// `theme`, `cron`, `search-replace`, `core`) against `p`, writing structured output (`--format=table|json|csv|ids|count`)
// to `stdout`/`stderr` and returning a deterministic exit code (`0` = ok, `1` = runtime/domain error, `2` = usage error).
func (p *Panel) RunCLI(ctx context.Context, pr *Principal, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	// Strip optional leading "wp" or "rawgo" binary token if caller passed full argv
	if len(args) > 0 && (args[0] == "wp" || args[0] == "rawgo") {
		args = args[1:]
	}
	pos, flags := parseCLIFlags(args)
	if len(pos) == 0 || flags["help"] == "true" {
		fmt.Fprintln(stdout, "Usage: wp <command> <subcommand> [--format=table|json|csv|ids|count]")
		fmt.Fprintln(stdout, "Commands: core, post, post-type, comment, term, user, role, cap, option, plugin, theme, starter-content, cron, search-replace, media, cache, transient, site, export, import")
		return 0
	}

	tid := effectiveTenantID(pr, true)
	format := firstNonEmpty(flags["format"], "table")

	if code, handled := p.runV35CLICommand(ctx, pr, tid, format, pos, flags, stdout, stderr); handled {
		return code
	}
	if code, handled := p.runV36CLICommand(ctx, pr, tid, format, pos, flags, stdout, stderr); handled {
		return code
	}
	if code, handled := p.runV37CLICommand(ctx, pr, tid, format, pos, flags, stdout, stderr); handled {
		return code
	}
	if code, handled := p.runV38CLICommand(ctx, pr, tid, format, pos, flags, stdout, stderr); handled {
		return code
	}
	if code, handled := p.runV39CLICommand(ctx, pr, tid, format, pos, flags, stdout, stderr); handled {
		return code
	}
	if code, handled := p.runV40CLICommand(ctx, pr, format, pos, flags, stdout, stderr); handled {
		return code
	}

	switch pos[0] {
	case "core":
		if len(pos) >= 2 && pos[1] == "version" {
			if format == "json" {
				writeCLIRows(stdout, "json", nil, nil, map[string]string{"version": RawGoAdminCoreVersion})
			} else {
				fmt.Fprintln(stdout, RawGoAdminCoreVersion)
			}
			return 0
		}
		if len(pos) >= 2 && pos[1] == "verify-checksums" {
			rep, err := p.VerifyChecksums(ctx, pr, "core")
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			rows := make([][]string, 0, len(rep.Entries))
			for _, e := range rep.Entries {
				rows = append(rows, []string{e.Path, e.Status, e.ActualSHA256})
			}
			writeCLIRows(stdout, format, []string{"file", "status", "sha256"}, rows, rep)
			if !rep.Clean {
				fmt.Fprintf(stderr, "Error: Core files don't verify against checksums (%d modified, %d unexpected).\n", rep.ModifiedCount, rep.UnexpectedCount)
				return 1
			}
			if format == "table" {
				fmt.Fprintln(stdout, "Success: WordPress/RawGo Core installation verifies against checksums.")
			}
			return 0
		}
		fmt.Fprintln(stderr, "Error: unknown core subcommand (expected: version, verify-checksums)")
		return 2

	case "post":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected post <list|get|create|update|delete>")
			return 2
		}
		cType := firstNonEmpty(flags["post_type"], flags["post-type"], "post")
		switch pos[1] {
		case "list":
			items := p.ListContent(tid, cType, flags["status"], flags["s"])
			rows := make([][]string, 0, len(items))
			for _, it := range items {
				rows = append(rows, []string{it.ID, it.Title, it.Slug, string(it.Status), it.Type})
			}
			writeCLIRows(stdout, format, []string{"ID", "post_title", "post_name", "post_status", "post_type"}, rows, items)
			return 0

		case "get":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: post get requires <id>")
				return 2
			}
			it, _, err := p.GetContent(tid, cType, pos[2])
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			writeCLIRows(stdout, format, []string{"ID", "post_title", "post_name", "post_status"}, [][]string{{it.ID, it.Title, it.Slug, string(it.Status)}}, it)
			return 0

		case "create":
			st := StatusDraft
			if flags["post_status"] != "" || flags["status"] != "" {
				st = fromRESTStatus(firstNonEmpty(flags["post_status"], flags["status"]))
			}
			bodyText := firstNonEmpty(flags["post_content"], flags["content"], "")
			var blks []ContentBlock
			if bodyText != "" {
				blks = []ContentBlock{{Type: "paragraph", Text: bodyText}}
			}
			created, err := p.SaveContent(ctx, pr, cType, "", ContentInput{
				Title:   firstNonEmpty(flags["post_title"], flags["title"]),
				Slug:    flags["post_name"],
				Excerpt: flags["post_excerpt"],
				Status:  st,
				Blocks:  blks,
			})
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			if flags["porcelain"] == "true" {
				fmt.Fprintln(stdout, created.ID)
			} else if format == "json" {
				writeCLIRows(stdout, "json", nil, nil, created)
			} else {
				fmt.Fprintf(stdout, "Success: Created post %s.\n", created.ID)
			}
			return 0

		case "delete":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: post delete requires <id>")
				return 2
			}
			force := flags["force"] == "true"
			if force {
				if err := p.DeleteContent(ctx, pr, cType, pos[2], true); err != nil {
					fmt.Fprintf(stderr, "Error: %v\n", err)
					return 1
				}
			} else {
				if _, err := p.TransitionContent(ctx, pr, cType, pos[2], StatusTrash, nil); err != nil {
					fmt.Fprintf(stderr, "Error: %v\n", err)
					return 1
				}
			}
			fmt.Fprintf(stdout, "Success: Deleted post %s.\n", pos[2])
			return 0
		}
		fmt.Fprintf(stderr, "Error: unsupported post subcommand %q\n", pos[1])
		return 2

	case "user":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected user <list|create>")
			return 2
		}
		switch pos[1] {
		case "list":
			var users []UserAccount
			if p.cms != nil {
				p.cms.mu.RLock()
				for _, u := range p.cms.Users {
					if tid == "" || u.TenantID == "" || u.TenantID == tid {
						users = append(users, u.PublicView())
					}
				}
				p.cms.mu.RUnlock()
			}
			sort.Slice(users, func(i, j int) bool { return users[i].Username < users[j].Username })
			rows := make([][]string, 0, len(users))
			for _, u := range users {
				rows = append(rows, []string{u.ID, u.Username, u.DisplayName, u.Email, strings.Join(u.Roles, ",")})
			}
			writeCLIRows(stdout, format, []string{"ID", "user_login", "display_name", "user_email", "roles"}, rows, users)
			return 0

		case "create":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: user create requires <username> <email> [--role=editor] [--user_pass=...]")
				return 2
			}
			role := firstNonEmpty(flags["role"], "subscriber")
			pw := firstNonEmpty(flags["user_pass"], "ChangeMeImmediately123!")
			u, err := p.CreateUser(ctx, pr, UserInput{
				Username:    pos[2],
				Email:       pos[3],
				DisplayName: firstNonEmpty(flags["display_name"], pos[2]),
				Password:    pw,
				Roles:       []string{role},
			})
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Success: Created user %s.\n", u.ID)
			return 0
		}

	case "option":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected option <list|get|update>")
			return 2
		}
		switch pos[1] {
		case "list":
			all := p.GetSettingsValues(tid)
			var rows [][]string
			flat := make(map[string]any)
			groups := make([]string, 0, len(all))
			for g := range all {
				groups = append(groups, g)
			}
			sort.Strings(groups)
			for _, g := range groups {
				keys := make([]string, 0, len(all[g]))
				for k := range all[g] {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					fullKey := g + "." + k
					valStr := fmt.Sprint(all[g][k])
					rows = append(rows, []string{fullKey, valStr})
					flat[fullKey] = all[g][k]
				}
			}
			writeCLIRows(stdout, format, []string{"option_name", "option_value"}, rows, flat)
			return 0

		case "get":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: option get requires <group.key>")
				return 2
			}
			grp, key := "general", pos[2]
			if dot := strings.IndexByte(pos[2], '.'); dot > 0 {
				grp, key = pos[2][:dot], pos[2][dot+1:]
			}
			vals := p.GetSettingsValues(tid)[grp]
			v, ok := vals[key]
			if !ok {
				fmt.Fprintf(stderr, "Error: option %s.%s not found\n", grp, key)
				return 1
			}
			fmt.Fprintln(stdout, fmt.Sprint(v))
			return 0

		case "update", "set":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: option update requires <group.key> <value>")
				return 2
			}
			grp, key := "general", pos[2]
			if dot := strings.IndexByte(pos[2], '.'); dot > 0 {
				grp, key = pos[2][:dot], pos[2][dot+1:]
			}
			cur := cloneRecord(p.GetSettingsValues(tid)[grp])
			if cur == nil {
				cur = make(Record)
			}
			rawVal := pos[3]
			var typedVal any = rawVal
			if rawVal == "true" {
				typedVal = true
			} else if rawVal == "false" {
				typedVal = false
			} else if f, err := strconv.ParseFloat(rawVal, 64); err == nil {
				typedVal = f
			}
			cur[key] = typedVal
			if _, err := p.UpdateSettings(ctx, pr, grp, cur); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Success: Updated '%s.%s' option.\n", grp, key)
			return 0
		}

	case "plugin":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected plugin <list|activate|deactivate>")
			return 2
		}
		switch pos[1] {
		case "list":
			plgs, _ := p.ListPlugins(tid, "all", "")
			rows := make([][]string, 0, len(plgs))
			for _, pl := range plgs {
				st := "inactive"
				if pl.Active {
					st = "active"
				}
				if p.IsPluginPausedByFault(tid, pl.Slug) {
					st = "paused"
				}
				rows = append(rows, []string{pl.Slug, st, pl.Version})
			}
			writeCLIRows(stdout, format, []string{"name", "status", "version"}, rows, plgs)
			return 0
		case "activate":
			if len(pos) < 3 {
				return 2
			}
			if _, err := p.ActivatePlugin(ctx, pr, pos[2]); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Plugin '%s' activated.\n", pos[2])
			return 0
		case "deactivate":
			if len(pos) < 3 {
				return 2
			}
			if _, err := p.DeactivatePlugin(ctx, pr, pos[2]); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Plugin '%s' deactivated.\n", pos[2])
			return 0
		case "verify-checksums":
			scope := "plugins"
			if len(pos) >= 3 && pos[2] != "" && flags["all"] != "true" {
				scope = "plugin:" + pos[2]
			}
			rep, err := p.VerifyChecksums(ctx, pr, scope)
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			rows := make([][]string, 0, len(rep.Entries))
			for _, e := range rep.Entries {
				rows = append(rows, []string{e.Target, e.Path, e.Status, e.ActualSHA256})
			}
			writeCLIRows(stdout, format, []string{"plugin", "file", "status", "sha256"}, rows, rep)
			if !rep.Clean {
				fmt.Fprintf(stderr, "Error: Verified %d plugin file(s), %d modified.\n", rep.VerifiedCount, rep.ModifiedCount)
				return 1
			}
			return 0
		case "auto-updates":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: expected plugin auto-updates <enable|disable|status> <slug>")
				return 2
			}
			action := pos[2]
			slug := pos[3]
			switch action {
			case "enable", "disable":
				pv, err := p.TogglePluginAutoUpdate(ctx, pr, slug, action == "enable")
				if err != nil {
					fmt.Fprintf(stderr, "Error: %v\n", err)
					return 1
				}
				fmt.Fprintf(stdout, "Success: Auto-updates %vd for '%s'.\n", action, pv.Slug)
				return 0
			case "status":
				pv := p.getPluginView(tid, Slugify(slug))
				st := "disabled"
				if pv.AutoUpdate {
					st = "enabled"
				}
				writeCLIRows(stdout, format, []string{"name", "status"}, [][]string{{pv.Slug, st}}, map[string]string{"name": pv.Slug, "status": st})
				return 0
			}
		}

	case "theme":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected theme <list|activate>")
			return 2
		}
		switch pos[1] {
		case "list":
			active := p.ActiveThemeForTenant(tid)
			themes := p.ListInstalledThemes(tid)
			rows := make([][]string, 0, len(themes))
			for _, th := range themes {
				st := "inactive"
				if th.ID == active.ID {
					st = "active"
				}
				rows = append(rows, []string{th.ID, st, th.Version})
			}
			writeCLIRows(stdout, format, []string{"name", "status", "version"}, rows, themes)
			return 0
		case "activate":
			if len(pos) < 3 {
				return 2
			}
			if _, err := p.ActivateThemeForTenant(ctx, pr, pos[2]); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Success: Switched to '%s' theme.\n", pos[2])
			return 0
		case "auto-updates":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: expected theme auto-updates <enable|disable> <id>")
				return 2
			}
			th, err := p.ToggleThemeAutoUpdate(ctx, pr, pos[3], pos[2] == "enable")
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Success: Auto-updates %sd for theme '%s'.\n", pos[2], th.ID)
			return 0
		}

	case "cron":
		if len(pos) >= 3 && pos[1] == "event" && pos[2] == "list" {
			evs := p.ListCronEvents(tid, "")
			rows := make([][]string, 0, len(evs))
			for _, ev := range evs {
				rows = append(rows, []string{ev.ID, ev.Hook, ev.NextRunAt.UTC().Format(time.RFC3339), ev.Schedule})
			}
			writeCLIRows(stdout, format, []string{"id", "hook", "next_run_gmt", "recurrence"}, rows, evs)
			return 0
		}
		if len(pos) >= 4 && pos[1] == "event" && pos[2] == "run" {
			if _, err := p.RunCronEventNow(ctx, pr, pos[3]); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Executed the cron event '%s'.\n", pos[3])
			return 0
		}
		fmt.Fprintln(stderr, "Error: expected cron event <list|run>")
		return 2

	case "search-replace":
		if len(pos) < 3 {
			fmt.Fprintln(stderr, "Error: search-replace requires <old> <new> [--dry-run]")
			return 2
		}
		rep, err := p.SearchReplaceContent(ctx, pr, SearchReplaceOptions{
			Old:         pos[1],
			New:         pos[2],
			DryRun:      flags["dry-run"] == "true",
			PostType:    firstNonEmpty(flags["post_type"], flags["post-type"]),
			IncludeMeta: flags["skip-meta"] != "true",
		})
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1
		}
		rows := make([][]string, 0, len(rep.Tables))
		for _, tb := range rep.Tables {
			rows = append(rows, []string{tb.Table, strconv.Itoa(tb.Replacements), strconv.Itoa(tb.RowsAffected)})
		}
		writeCLIRows(stdout, format, []string{"Table", "Replacements", "Rows"}, rows, rep)
		if format == "table" {
			modeLbl := "made"
			if rep.DryRun {
				modeLbl = "to be made (dry-run)"
			}
			fmt.Fprintf(stdout, "Success: %d replacement(s) %s.\n", rep.TotalReplacements, modeLbl)
		}
		return 0

	case "media":
		if len(pos) >= 2 && pos[1] == "regenerate" {
			targetID := ""
			if len(pos) >= 3 {
				targetID = pos[2]
			}
			rep, err := p.RegenerateMediaThumbnails(ctx, pr, targetID)
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			writeCLIRows(stdout, format, []string{"scanned", "updated", "sizes_generated"}, [][]string{
				{strconv.Itoa(rep.Scanned), strconv.Itoa(rep.Updated), strconv.Itoa(rep.SizesGenerated)},
			}, rep)
			if format == "table" {
				fmt.Fprintf(stdout, "Success: Regenerated %d of %d images.\n", rep.Updated, rep.Scanned)
			}
			return 0
		}
		fmt.Fprintln(stderr, "Error: expected media regenerate [<id>]")
		return 2

	case "cache":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected cache <get|set|add|incr|delete|flush|flush-group|stats>")
			return 2
		}
		grp := firstNonEmpty(flags["group"], "default")
		if len(pos) >= 4 && (pos[1] == "get" || pos[1] == "delete") {
			grp = pos[3]
		}
		switch pos[1] {
		case "get":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: cache get requires <key> [<group>]")
				return 2
			}
			val, ok := p.CacheGet(tid, grp, pos[2])
			if !ok {
				fmt.Fprintf(stderr, "Error: Object with key '%s' in group '%s' not found.\n", pos[2], grp)
				return 1
			}
			fmt.Fprintln(stdout, fmt.Sprint(val))
			return 0
		case "set", "add":
			if len(pos) < 4 {
				fmt.Fprintf(stderr, "Error: cache %s requires <key> <value> [<group>] [<expiration>]\n", pos[1])
				return 2
			}
			if len(pos) >= 5 {
				grp = pos[4]
			}
			var ttl time.Duration
			if len(pos) >= 6 {
				if sec, err := strconv.Atoi(pos[5]); err == nil && sec > 0 {
					ttl = time.Duration(sec) * time.Second
				}
			}
			if pos[1] == "add" {
				if !p.CacheAdd(tid, grp, pos[2], pos[3], ttl) {
					fmt.Fprintf(stderr, "Error: Could not add key '%s' in group '%s' (already exists).\n", pos[2], grp)
					return 1
				}
			} else {
				p.CacheSet(tid, grp, pos[2], pos[3], ttl)
			}
			fmt.Fprintln(stdout, "Success: Handled object cache write.")
			return 0
		case "incr":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: cache incr requires <key> [<offset>] [<group>]")
				return 2
			}
			off := int64(1)
			if len(pos) >= 4 {
				if n, err := strconv.ParseInt(pos[3], 10, 64); err == nil {
					off = n
				}
			}
			if len(pos) >= 5 {
				grp = pos[4]
			}
			next, ok := p.CacheIncr(tid, grp, pos[2], off)
			if !ok {
				fmt.Fprintf(stderr, "Error: Key '%s' in group '%s' not found or non-numeric.\n", pos[2], grp)
				return 1
			}
			fmt.Fprintln(stdout, next)
			return 0
		case "delete":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: cache delete requires <key> [<group>]")
				return 2
			}
			if !p.CacheDelete(tid, grp, pos[2]) {
				fmt.Fprintln(stderr, "Error: Object was not deleted.")
				return 1
			}
			fmt.Fprintln(stdout, "Success: Object deleted.")
			return 0
		case "flush":
			p.CacheFlushAll(tid)
			fmt.Fprintln(stdout, "Success: The cache was flushed.")
			return 0
		case "flush-group":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: cache flush-group requires <group>")
				return 2
			}
			p.CacheFlushGroup(tid, pos[2])
			fmt.Fprintf(stdout, "Success: Group '%s' was flushed.\n", pos[2])
			return 0
		case "stats":
			st := p.ObjectCacheStats(tid)
			writeCLIRows(stdout, format, []string{"active_entries", "shards", "hits", "misses", "hit_ratio_pct"}, [][]string{
				{strconv.Itoa(st.ActiveEntries), strconv.Itoa(st.Shards), strconv.FormatUint(st.Hits, 10), strconv.FormatUint(st.Misses, 10), fmt.Sprintf("%.1f", st.HitRatioPct)},
			}, st)
			return 0
		}
		fmt.Fprintln(stderr, "Error: unknown cache subcommand")
		return 2

	case "transient":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected transient <get|set|delete|list|purge-expired>")
			return 2
		}
		switch pos[1] {
		case "get":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: transient get requires <key>")
				return 2
			}
			val, ok := p.GetTransient(tid, pos[2])
			if !ok {
				fmt.Fprintf(stderr, "Warning: Transient with key '%s' is not set.\n", pos[2])
				return 1
			}
			fmt.Fprintln(stdout, fmt.Sprint(val))
			return 0
		case "set":
			if len(pos) < 4 {
				fmt.Fprintln(stderr, "Error: transient set requires <key> <value> [<expiration>]")
				return 2
			}
			var ttl time.Duration
			if len(pos) >= 5 {
				if sec, err := strconv.Atoi(pos[4]); err == nil && sec > 0 {
					ttl = time.Duration(sec) * time.Second
				}
			}
			if err := p.SetTransient(ctx, tid, pos[2], pos[3], ttl); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintln(stdout, "Success: Transient added.")
			return 0
		case "delete":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: transient delete requires <key>")
				return 2
			}
			if flags["expired"] == "true" || pos[2] == "--expired" {
				n := p.PurgeExpiredTransients(ctx, tid)
				fmt.Fprintf(stdout, "Success: %d expired transient(s) deleted from database.\n", n)
				return 0
			}
			if !p.DeleteTransient(ctx, tid, pos[2]) {
				fmt.Fprintln(stderr, "Warning: Transient was not deleted; however, the transient does not appear to exist.")
				return 1
			}
			fmt.Fprintln(stdout, "Success: Transient deleted.")
			return 0
		case "purge-expired":
			n := p.PurgeExpiredTransients(ctx, tid)
			fmt.Fprintf(stdout, "Success: %d expired transient(s) deleted.\n", n)
			return 0
		case "list":
			list := p.ListTransients(tid)
			rows := make([][]string, 0, len(list))
			for _, tr := range list {
				exp := "never"
				if tr.ExpiresAt != nil {
					exp = tr.ExpiresAt.Format(time.RFC3339)
				}
				rows = append(rows, []string{tr.Name, tr.ValuePreview, exp})
			}
			writeCLIRows(stdout, format, []string{"name", "value", "expiration"}, rows, list)
			return 0
		}
		fmt.Fprintln(stderr, "Error: unknown transient subcommand")
		return 2

	case "site":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected site <list|create|archive|unarchive|activate|deactivate|spam|unspam|empty|delete>")
			return 2
		}
		switch pos[1] {
		case "list":
			sites := p.ListNetworkSites()
			rows := make([][]string, 0, len(sites))
			for _, s := range sites {
				rows = append(rows, []string{s.Slug, s.Title, s.Domain + s.Path, fmt.Sprint(s.Public), fmt.Sprint(s.Archived), fmt.Sprint(s.Spam), fmt.Sprint(s.Deleted)})
			}
			writeCLIRows(stdout, format, []string{"blog_id", "title", "url", "public", "archived", "spam", "deleted"}, rows, sites)
			return 0
		case "create":
			slug := firstNonEmpty(flags["slug"], "")
			title := firstNonEmpty(flags["title"], slug)
			email := firstNonEmpty(flags["email"], "admin@example.com")
			quotaMB, _ := strconv.Atoi(flags["quota_mb"])
			var aliases, themes, plugins []string
			if flags["aliases"] != "" {
				aliases = strings.Split(flags["aliases"], ",")
			}
			if flags["allowed_themes"] != "" {
				themes = strings.Split(flags["allowed_themes"], ",")
			}
			if flags["allowed_plugins"] != "" {
				plugins = strings.Split(flags["allowed_plugins"], ",")
			}
			site, err := p.CreateNetworkSite(ctx, pr, NetworkSiteInput{
				Slug:              slug,
				Title:             title,
				Domain:            flags["domain"],
				DomainAliases:     aliases,
				CanonicalRedirect: flags["canonical_redirect"] == "true" || flags["canonical_redirect"] == "1",
				Path:              flags["path"],
				AdminEmail:        email,
				StorageQuotaMB:    quotaMB,
				AllowedThemes:     themes,
				AllowedPlugins:    plugins,
			})
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			if format == "ids" {
				fmt.Fprintln(stdout, site.Slug)
			} else {
				fmt.Fprintf(stdout, "Success: Site '%s' created.\n", site.Slug)
			}
			return 0
		case "archive", "unarchive", "activate", "deactivate", "spam", "unspam":
			if len(pos) < 3 {
				fmt.Fprintf(stderr, "Error: site %s requires <slug>\n", pos[1])
				return 2
			}
			if _, err := p.SetNetworkSiteLifecycleFlag(ctx, pr, pos[2], pos[1]); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Success: Site '%s' updated (%s).\n", pos[2], pos[1])
			return 0
		case "empty":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: site empty requires <slug>")
				return 2
			}
			n, err := p.EmptyNetworkSite(ctx, pr, pos[2])
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Success: Site '%s' emptied (%d items removed).\n", pos[2], n)
			return 0
		case "delete":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: site delete requires <slug>")
				return 2
			}
			if err := p.DeleteNetworkSite(ctx, pr, pos[2]); err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "Success: Site '%s' deleted.\n", pos[2])
			return 0
		}
		fmt.Fprintln(stderr, "Error: unknown site subcommand")
		return 2
	}

	fmt.Fprintf(stderr, "Error: '%s' is not a registered wp command.\n", pos[0])
	return 2
}
