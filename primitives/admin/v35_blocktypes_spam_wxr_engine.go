package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ============================================================================
// V35 Suite 1: WordPress REST Block Types Registry (`/wp/v2/block-types`),
// Theme Discovery (`/wp/v2/themes`), Sovereign Block Directory
// (`/wp/v2/block-directory/search`), & Block Editor Settings
// ============================================================================

type coreWPBlockCatalogSpec struct {
	Name            string
	RawGoType       string
	Title           string
	Description     string
	Category        string
	Icon            string
	Keywords        []string
	IsDynamic       bool
	Attributes      map[string]any
	Supports        map[string]any
	UsesContext     []string
	ProvidesContext map[string]string
}

func builtInCoreWPBlockCatalog() []coreWPBlockCatalogSpec {
	strAttr := func(def string) map[string]any {
		m := map[string]any{"type": "string"}
		if def != "" {
			m["default"] = def
		}
		return m
	}
	boolAttr := func(def bool) map[string]any {
		return map[string]any{"type": "boolean", "default": def}
	}
	intAttr := func(def int) map[string]any {
		return map[string]any{"type": "integer", "default": def}
	}
	baseSupports := func(interactivity bool) map[string]any {
		m := map[string]any{
			"anchor":     true,
			"className":  true,
			"color":      map[string]any{"background": true, "text": true, "link": true},
			"typography": map[string]any{"fontSize": true, "lineHeight": true},
			"spacing":    map[string]any{"margin": true, "padding": true},
		}
		if interactivity {
			m["interactivity"] = true
		}
		return m
	}

	return []coreWPBlockCatalogSpec{
		{
			Name:        "core/paragraph",
			RawGoType:   "paragraph",
			Title:       "Paragraph",
			Description: "Start with the basic building block of all narrative.",
			Category:    "text",
			Icon:        "editor-paragraph",
			Keywords:    []string{"text", "prose", "body"},
			Attributes: map[string]any{
				"content":  strAttr(""),
				"dropCap":  boolAttr(false),
				"metadata": map[string]any{"type": "object"},
			},
			Supports: baseSupports(false),
		},
		{
			Name:        "core/heading",
			RawGoType:   "heading",
			Title:       "Heading",
			Description: "Introduce new sections and organize content to help visitors and search engines understand your structure.",
			Category:    "text",
			Icon:        "heading",
			Keywords:    []string{"title", "subtitle", "h1", "h2", "h3"},
			Attributes: map[string]any{
				"content":  strAttr(""),
				"level":    intAttr(2),
				"metadata": map[string]any{"type": "object"},
			},
			Supports: baseSupports(false),
		},
		{
			Name:        "core/quote",
			RawGoType:   "quote",
			Title:       "Quote",
			Description: "Give quoted text visual emphasis.",
			Category:    "text",
			Icon:        "format-quote",
			Keywords:    []string{"blockquote", "cite", "citation"},
			Attributes: map[string]any{
				"value":    strAttr(""),
				"citation": strAttr(""),
			},
			Supports: baseSupports(false),
		},
		{
			Name:        "core/code",
			RawGoType:   "code",
			Title:       "Code",
			Description: "Display code snippets that respect your spacing and tabs.",
			Category:    "text",
			Icon:        "editor-code",
			Keywords:    []string{"snippet", "pre", "source"},
			Attributes: map[string]any{
				"content":  strAttr(""),
				"language": strAttr(""),
			},
			Supports: baseSupports(false),
		},
		{
			Name:        "core/list",
			RawGoType:   "list",
			Title:       "List",
			Description: "Create a bulleted or numbered list.",
			Category:    "text",
			Icon:        "editor-ul",
			Keywords:    []string{"bullet", "numbered", "ol", "ul"},
			Attributes: map[string]any{
				"ordered": boolAttr(false),
				"values":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
			Supports: baseSupports(false),
		},
		{
			Name:        "core/image",
			RawGoType:   "image",
			Title:       "Image",
			Description: "Insert an image to make a visual statement.",
			Category:    "media",
			Icon:        "format-image",
			Keywords:    []string{"img", "photo", "picture", "figure", "lightbox"},
			Attributes: map[string]any{
				"url":      strAttr(""),
				"alt":      strAttr(""),
				"caption":  strAttr(""),
				"id":       intAttr(0),
				"lightbox": map[string]any{"type": "object"},
				"metadata": map[string]any{"type": "object"},
			},
			Supports: baseSupports(true),
		},
		{
			Name:        "core/separator",
			RawGoType:   "divider",
			Title:       "Separator",
			Description: "Create a break between ideas or sections with a horizontal separator.",
			Category:    "design",
			Icon:        "minus",
			Keywords:    []string{"hr", "horizontal-line", "divider"},
			Attributes:  map[string]any{"opacity": strAttr("alpha-channel")},
			Supports:    baseSupports(false),
		},
		{
			Name:        "core/table",
			RawGoType:   "table",
			Title:       "Table",
			Description: "Create structured tabular content with accessible headers and rows.",
			Category:    "text",
			Icon:        "editor-table",
			Keywords:    []string{"grid", "matrix", "data"},
			Attributes: map[string]any{
				"hasFixedLayout": boolAttr(false),
				"head":           map[string]any{"type": "array"},
				"body":           map[string]any{"type": "array"},
			},
			Supports: baseSupports(false),
		},
		{
			Name:        "core/button",
			RawGoType:   "button",
			Title:       "Button",
			Description: "Prompt visitors to take action with a button-style link.",
			Category:    "design",
			Icon:        "button",
			Keywords:    []string{"cta", "link", "action"},
			Attributes: map[string]any{
				"text":     strAttr(""),
				"url":      strAttr(""),
				"metadata": map[string]any{"type": "object"},
			},
			Supports: baseSupports(false),
		},
		{
			Name:        "core/columns",
			RawGoType:   "columns",
			Title:       "Columns",
			Description: "Display content in multiple columns, with blocks added to each column.",
			Category:    "design",
			Icon:        "columns",
			Keywords:    []string{"layout", "grid", "split"},
			Attributes: map[string]any{
				"isStackedOnMobile": boolAttr(true),
			},
			Supports: baseSupports(false),
		},
		{
			Name:        "core/freeform",
			RawGoType:   "markdown",
			Title:       "Classic / Markdown",
			Description: "Compose rich inline Markdown and structured prose.",
			Category:    "text",
			Icon:        "editor-kitchensink",
			Keywords:    []string{"markdown", "classic"},
			Attributes:  map[string]any{"content": strAttr("")},
			Supports:    baseSupports(false),
		},
		{
			Name:        "core/callout",
			RawGoType:   "callout",
			Title:       "Callout Notice",
			Description: "Highlight editorial notes, warnings, tips, or alerts.",
			Category:    "text",
			Icon:        "info-outline",
			Keywords:    []string{"notice", "alert", "warning", "callout"},
			Attributes: map[string]any{
				"content": strAttr(""),
				"tone":    strAttr("info"),
			},
			Supports: baseSupports(false),
		},
		{
			Name:        "core/block",
			RawGoType:   "synced_block",
			Title:       "Pattern (Synced Block)",
			Description: "Reuse a synced design layout across your site with optional per-instance overrides.",
			Category:    "reusable",
			Icon:        "symbol",
			Keywords:    []string{"reusable", "synced", "pattern", "overrides"},
			IsDynamic:   true,
			Attributes: map[string]any{
				"ref":     strAttr(""),
				"content": map[string]any{"type": "object"},
			},
			Supports: map[string]any{"customClassName": false, "html": false, "inserter": true},
		},
		{
			Name:        "core/navigation",
			RawGoType:   "core/navigation",
			Title:       "Navigation",
			Description: "A collection of blocks that allow visitors to get around your site.",
			Category:    "theme",
			Icon:        "menu",
			Keywords:    []string{"menu", "nav", "links", "header"},
			IsDynamic:   true,
			Attributes: map[string]any{
				"ref":         strAttr("primary"),
				"overlayMenu": strAttr("mobile"),
			},
			Supports: baseSupports(true),
		},
		{
			Name:        "core/latest-posts",
			RawGoType:   "query_loop",
			Title:       "Latest Posts",
			Description: "Display a list of your most recent published posts.",
			Category:    "widgets",
			Icon:        "list-view",
			Keywords:    []string{"recent posts", "blog", "feed"},
			IsDynamic:   true,
			Attributes: map[string]any{
				"postsToShow": intAttr(5),
				"postLayout":  strAttr("list"),
				"categories":  strAttr(""),
			},
			Supports: baseSupports(true),
		},
		{
			Name:        "core/query",
			RawGoType:   "query_loop",
			Title:       "Query Loop",
			Description: "An advanced block that allows displaying post types based on different query parameters and visual configurations.",
			Category:    "theme",
			Icon:        "loop",
			Keywords:    []string{"query", "posts", "loop", "archive", "grid"},
			IsDynamic:   true,
			Attributes: map[string]any{
				"queryId":      intAttr(0),
				"post_type":    strAttr("post"),
				"per_page":     strAttr("6"),
				"columns":      strAttr("3"),
				"show_filters": strAttr("true"),
			},
			ProvidesContext: map[string]string{"queryId": "queryId", "query": "query"},
			Supports:        baseSupports(true),
		},
		{
			Name:        "core/footnotes",
			RawGoType:   "footnotes",
			Title:       "Footnotes",
			Description: "Displays footnotes added to the page or post.",
			Category:    "text",
			Icon:        "editor-ol",
			Keywords:    []string{"citations", "references", "endnotes"},
			IsDynamic:   true,
			UsesContext: []string{"postId", "postType"},
			Attributes:  map[string]any{},
			Supports:    baseSupports(false),
		},
		{
			Name:        "core/accordion",
			RawGoType:   "wp_accordion",
			Title:       "Accordion",
			Description: "Accessible native <details>/<summary> disclosure group with optional exclusive mode.",
			Category:    "design",
			Icon:        "excerpt-view",
			Keywords:    []string{"faq", "details", "disclosure", "collapse"},
			IsDynamic:   true,
			Attributes: map[string]any{
				"exclusive":  strAttr("false"),
				"open_first": strAttr("false"),
			},
			Supports: baseSupports(true),
		},
		{
			Name:        "core/tabs",
			RawGoType:   "wp_tabs",
			Title:       "Tabs",
			Description: "Accessible horizontal tablist with keyboard navigation and find-in-page panel discovery.",
			Category:    "design",
			Icon:        "index-card",
			Keywords:    []string{"tabs", "tablist", "panels"},
			IsDynamic:   true,
			Attributes: map[string]any{
				"label": strAttr("Content tabs"),
			},
			Supports: baseSupports(true),
		},
	}
}

func formatBlockVariationsForWPREST(vars []BlockVariationSpec) []map[string]any {
	if len(vars) == 0 {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(vars))
	for _, v := range vars {
		attrs := make(map[string]any, len(v.Attrs))
		for k, val := range v.Attrs {
			attrs[k] = val
		}
		out = append(out, map[string]any{
			"name":        v.Name,
			"title":       v.Title,
			"description": v.Description,
			"category":    v.Category,
			"icon":        firstNonEmpty(v.Icon, "block-default"),
			"isDefault":   v.IsDefault,
			"attributes":  attrs,
			"keywords":    nonNilStrings(v.Keywords),
			"scope":       []string{"inserter", "block", "transform"},
		})
	}
	return out
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return slices.Clone(in)
}

// ListRegisteredWPBlockTypes returns the complete WordPress `/wp/v2/block-types` catalog
// combining core Gutenberg blocks, custom Studio blocks (`RegisterCustomBlock`), and active variations.
func (p *Panel) ListRegisteredWPBlockTypes(tenantID, namespaceFilter, restBaseURL string) []map[string]any {
	_ = tenantID
	nsWant := strings.ToLower(strings.TrimSpace(namespaceFilter))
	base := strings.TrimRight(restBaseURL, "/")

	// V39: `block_hooks` ({"<anchor>": "before|after|firstChild|lastChild"}) keyed by hooked block type.
	var hooksByType map[string]map[string]string
	if p != nil {
		hooksByType = p.blockHooksByHookedType(tenantID)
	}
	allVars := p.BlockVariations("")
	varsByBlock := make(map[string][]BlockVariationSpec)
	for _, v := range allVars {
		varsByBlock[v.BlockType] = append(varsByBlock[v.BlockType], v)
	}

	seenNames := make(map[string]bool)
	coveredRawTypes := make(map[string]bool)
	var out []map[string]any

	appendEntry := func(fullName, rawGoType, title, desc, category, icon string, keywords []string, isDynamic bool, attrs, supports map[string]any, usesCtx []string, providesCtx map[string]string) {
		parts := strings.SplitN(fullName, "/", 2)
		ns := parts[0]
		if nsWant != "" && ns != nsWant {
			return
		}
		if seenNames[fullName] {
			return
		}
		seenNames[fullName] = true
		if rawGoType != "" {
			coveredRawTypes[rawGoType] = true
		}

		var matchedVars []BlockVariationSpec
		matchedVars = append(matchedVars, varsByBlock[fullName]...)
		if rawGoType != "" && rawGoType != fullName {
			matchedVars = append(matchedVars, varsByBlock[rawGoType]...)
		}
		if attrs == nil {
			attrs = map[string]any{
				"content": map[string]any{"type": "string", "default": ""},
			}
		}
		if supports == nil {
			supports = map[string]any{"anchor": true, "className": true, "html": false}
		}
		if usesCtx == nil {
			usesCtx = []string{}
		}
		if providesCtx == nil {
			providesCtx = map[string]string{}
		}

		entry := map[string]any{
			"api_version":           3,
			"name":                  fullName,
			"title":                 title,
			"description":           desc,
			"category":              firstNonEmpty(category, "widgets"),
			"icon":                  firstNonEmpty(icon, "block-default"),
			"keywords":              nonNilStrings(keywords),
			"attributes":            attrs,
			"provides_context":      providesCtx,
			"uses_context":          usesCtx,
			"supports":              supports,
			"styles":                []map[string]any{},
			"variations":            formatBlockVariationsForWPREST(matchedVars),
			"is_dynamic":            isDynamic,
			"parent":                nil,
			"ancestor":              nil,
			"allowed_blocks":        nil,
			"editor_script_handles": []string{"wp-blocks"},
			"view_script_handles":   []string{},
			"style_handles":         []string{"wp-block-library"},
			"rawgo_block_type":      firstNonEmpty(rawGoType, fullName),
		}
		blockHooks := map[string]string{}
		for anchor, pos := range hooksByType[fullName] {
			blockHooks[anchor] = pos
		}
		entry["block_hooks"] = blockHooks
		if base != "" {
			entry["_links"] = map[string]any{
				"collection": []map[string]any{{"href": base + "/wp/v2/block-types"}},
				"self":       []map[string]any{{"href": base + "/wp/v2/block-types/" + fullName}},
				"up":         []map[string]any{{"href": base + "/wp/v2/block-types/" + ns}},
			}
		}
		out = append(out, entry)
	}

	for _, c := range builtInCoreWPBlockCatalog() {
		coveredRawTypes[c.RawGoType] = true
		appendEntry(c.Name, c.RawGoType, c.Title, c.Description, c.Category, c.Icon, c.Keywords, c.IsDynamic, c.Attributes, c.Supports, c.UsesContext, c.ProvidesContext)
	}

	if p != nil {
		p.mu.RLock()
		customKeys := make([]string, 0, len(p.customBlocks))
		customCopy := make(map[string]CustomBlockSpec, len(p.customBlocks))
		for k, v := range p.customBlocks {
			customKeys = append(customKeys, k)
			customCopy[k] = v
		}
		p.mu.RUnlock()
		sort.Strings(customKeys)

		for _, k := range customKeys {
			spec := customCopy[k]
			fullName := strings.ToLower(strings.TrimSpace(spec.WPName))
			if fullName == "" {
				fullName = strings.ToLower(strings.TrimSpace(spec.Type))
			}
			if !strings.Contains(fullName, "/") {
				if coveredRawTypes[fullName] {
					if fullName != "wp_accordion" && fullName != "wp_tabs" && fullName != "query_loop" && fullName != "footnotes" && fullName != "synced_block" {
						fullName = "rawgo/" + strings.ReplaceAll(fullName, "_", "-")
					} else {
						continue
					}
				} else {
					fullName = "rawgo/" + strings.ReplaceAll(fullName, "_", "-")
				}
			}
			appendEntry(
				fullName,
				spec.Type,
				firstNonEmpty(spec.Label, spec.Type),
				spec.Description,
				"widgets",
				"admin-generic",
				[]string{"custom", spec.Type},
				spec.Render != nil,
				map[string]any{
					"text":    map[string]any{"type": "string", "default": ""},
					"caption": map[string]any{"type": "string", "default": ""},
					"url":     map[string]any{"type": "string", "default": ""},
					"attrs":   map[string]any{"type": "object"},
				},
				map[string]any{"anchor": true, "className": true, "html": false, "interactivity": true},
				nil,
				nil,
			)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return fmt.Sprint(out[i]["name"]) < fmt.Sprint(out[j]["name"])
	})
	return out
}

// GetRegisteredWPBlockType looks up a single block type by `namespace/name` (or RawGo Studio alias).
func (p *Panel) GetRegisteredWPBlockType(tenantID, fullBlockName, restBaseURL string) (map[string]any, bool) {
	want := strings.ToLower(strings.Trim(strings.TrimSpace(fullBlockName), "/"))
	if want == "" {
		return nil, false
	}
	all := p.ListRegisteredWPBlockTypes(tenantID, "", restBaseURL)
	for _, b := range all {
		if strings.ToLower(fmt.Sprint(b["name"])) == want || strings.ToLower(fmt.Sprint(b["rawgo_block_type"])) == want {
			return b, true
		}
	}
	return nil, false
}

// FormatThemeForWPREST formats an installed ThemeSpec into WordPress `/wp/v2/themes` schema.
func (p *Panel) FormatThemeForWPREST(tenantID string, th ThemeSpec, activeID, restBaseURL string) map[string]any {
	stylesheet := Slugify(th.ID)
	template := stylesheet
	if strings.TrimSpace(th.ChildOf) != "" {
		template = Slugify(th.ChildOf)
	}
	status := "inactive"
	if stylesheet == Slugify(activeID) {
		status = "active"
	}
	tags := nonNilStrings(th.Tags)
	gs := p.GetThemeGlobalStyles(tenantID, stylesheet)
	base := strings.TrimRight(restBaseURL, "/")

	out := map[string]any{
		"stylesheet":     stylesheet,
		"template":       template,
		"status":         status,
		"version":        firstNonEmpty(th.Version, "1.0.0"),
		"requires_wp":    firstNonEmpty(th.RequiresWP, "6.7"),
		"requires_php":   "0.0-rawgo",
		"requires_go":    firstNonEmpty(th.RequiresGo, "1.23"),
		"is_block_theme": th.BlockTheme,
		"screenshot":     "",
		"name": map[string]any{
			"raw":      th.Title,
			"rendered": html.EscapeString(th.Title),
		},
		"description": map[string]any{
			"raw":      th.Description,
			"rendered": html.EscapeString(th.Description),
		},
		"author": map[string]any{
			"raw":      th.Author,
			"rendered": html.EscapeString(th.Author),
		},
		"author_uri": map[string]any{
			"raw":      th.AuthorURI,
			"rendered": html.EscapeString(th.AuthorURI),
		},
		"theme_uri": map[string]any{
			"raw":      th.ThemeURI,
			"rendered": html.EscapeString(th.ThemeURI),
		},
		"tags": map[string]any{
			"raw":      tags,
			"rendered": strings.Join(tags, ", "),
		},
		"theme_supports": map[string]any{
			"align-wide":           true,
			"automatic-feed-links": true,
			"block-templates":      th.BlockTheme,
			"custom-background":    true,
			"custom-header":        true,
			"custom-logo":          true,
			"editor-styles":        true,
			"html5":                []string{"search-form", "comment-form", "comment-list", "gallery", "caption", "style", "script"},
			"post-thumbnails":      true,
			"responsive-embeds":    true,
			"title-tag":            true,
			"wp-block-styles":      true,
		},
		"global_styles": map[string]any{
			"background_color": gs.BackgroundColor,
			"text_color":       gs.TextColor,
			"primary_color":    gs.PrimaryColor,
			"content_size":     gs.ContentSize,
			"wide_size":        gs.WideSize,
		},
	}
	if base != "" {
		out["_links"] = map[string]any{
			"self":                  []map[string]any{{"href": base + "/wp/v2/themes/" + url.PathEscape(stylesheet)}},
			"collection":            []map[string]any{{"href": base + "/wp/v2/themes"}},
			"wp:user-global-styles": []map[string]any{{"href": base + "/wp/v2/global-styles/themes/" + url.PathEscape(stylesheet)}},
		}
	}
	return out
}

// SearchSovereignBlockDirectory implements `/wp/v2/block-directory/search?term=...` with zero external network calls,
// searching registered blocks, local plugins, and curated sovereign offline block packs.
func (p *Panel) SearchSovereignBlockDirectory(tenantID, term string) []map[string]any {
	needle := strings.ToLower(strings.TrimSpace(term))
	type dirCandidate struct {
		Name             string
		Title            string
		Description      string
		ID               string
		Rating           float64
		RatingCount      int
		ActiveInstalls   int
		Author           string
		Icon             string
		HumanizedUpdated string
		Installed        bool
		Keywords         string
	}

	var candidates []dirCandidate
	seen := make(map[string]bool)

	// 1. Registered block types (core + custom Studio blocks)
	for _, bt := range p.ListRegisteredWPBlockTypes(tenantID, "", "") {
		name := fmt.Sprint(bt["name"])
		if seen[name] {
			continue
		}
		seen[name] = true
		title := fmt.Sprint(bt["title"])
		desc := fmt.Sprint(bt["description"])
		kws, _ := bt["keywords"].([]string)
		candidates = append(candidates, dirCandidate{
			Name:             name,
			Title:            title,
			Description:      desc,
			ID:               strings.ReplaceAll(name, "/", "-"),
			Rating:           5.0,
			RatingCount:      128,
			ActiveInstalls:   100000,
			Author:           "RawGo Core",
			Icon:             fmt.Sprint(bt["icon"]),
			HumanizedUpdated: "bundled in binary",
			Installed:        true,
			Keywords:         strings.ToLower(name + " " + title + " " + desc + " " + strings.Join(kws, " ")),
		})
	}

	// 2. Installed & built-in plugins providing shortcodes, widgets, or patterns
	if p != nil {
		plgs, _ := p.ListPlugins(tenantID, "all", "")
		for _, pl := range plgs {
			bName := "rawgo-plugin/" + pl.Slug
			if seen[bName] {
				continue
			}
			seen[bName] = true
			rating := pl.Rating
			if rating <= 0 {
				rating = 4.8
			}
			candidates = append(candidates, dirCandidate{
				Name:             bName,
				Title:            pl.Name,
				Description:      pl.Description,
				ID:               pl.Slug,
				Rating:           rating,
				RatingCount:      max(12, pl.NumRatings),
				ActiveInstalls:   50000,
				Author:           firstNonEmpty(pl.Author, "RawGo Ecosystem"),
				Icon:             firstNonEmpty(pl.IconSlug, "admin-plugins"),
				HumanizedUpdated: firstNonEmpty(pl.LastUpdated, "1 week ago"),
				Installed:        pl.Active,
				Keywords:         strings.ToLower(pl.Slug + " " + pl.Name + " " + pl.Description + " " + strings.Join(pl.Tags, " ")),
			})
		}
	}

	// 3. Sovereign offline block directory packs (zero-dependency installable presets)
	for _, pack := range []dirCandidate{
		{
			Name:             "rawgo-directory/pricing-comparison",
			Title:            "Sovereign Pricing & Feature Matrix Block",
			Description:      "Accessible responsive pricing tier cards and comparison matrix rendered with zero client dependencies.",
			ID:               "rawgo-pricing-comparison",
			Rating:           4.9,
			RatingCount:      214,
			ActiveInstalls:   45000,
			Author:           "RawGo Studio",
			Icon:             "money-alt",
			HumanizedUpdated: "3 days ago",
			Installed:        false,
			Keywords:         "pricing table tiers plans comparison matrix commerce",
		},
		{
			Name:             "rawgo-directory/changelog-timeline",
			Title:            "Release Changelog & Milestone Timeline",
			Description:      "Semantic ordered release timeline block with version badges and anchor deep-links.",
			ID:               "rawgo-changelog-timeline",
			Rating:           4.8,
			RatingCount:      96,
			ActiveInstalls:   22000,
			Author:           "RawGo Studio",
			Icon:             "backup",
			HumanizedUpdated: "1 week ago",
			Installed:        false,
			Keywords:         "timeline changelog roadmap milestones steps",
		},
		{
			Name:             "rawgo-directory/testimonial-grid",
			Title:            "Editorial Testimonials & Pullquote Wall",
			Description:      "Multi-column verified reader testimonials using semantic figure and blockquote markup.",
			ID:               "rawgo-testimonial-grid",
			Rating:           4.9,
			RatingCount:      163,
			ActiveInstalls:   38000,
			Author:           "RawGo Studio",
			Icon:             "testimonial",
			HumanizedUpdated: "2 weeks ago",
			Installed:        false,
			Keywords:         "testimonial reviews quotes social proof grid",
		},
	} {
		if !seen[pack.Name] {
			seen[pack.Name] = true
			candidates = append(candidates, pack)
		}
	}

	out := make([]map[string]any, 0, len(candidates))
	for _, c := range candidates {
		if needle != "" && !strings.Contains(c.Keywords, needle) {
			continue
		}
		out = append(out, map[string]any{
			"name":                c.Name,
			"title":               c.Title,
			"description":         c.Description,
			"id":                  c.ID,
			"rating":              c.Rating,
			"rating_count":        c.RatingCount,
			"active_installs":     c.ActiveInstalls,
			"author_block_rating": c.Rating,
			"author_block_count":  1,
			"author":              c.Author,
			"icon":                c.Icon,
			"last_updated":        "2026-11-15T00:00:00Z",
			"humanized_updated":   c.HumanizedUpdated,
			"installed":           c.Installed,
		})
	}
	return out
}

// BuildBlockEditorSettings compiles WordPress `block_editor_settings_all` parity metadata
// (active theme tokens, layout widths, registered block types, variations, and binding sources).
func (p *Panel) BuildBlockEditorSettings(tenantID string) map[string]any {
	active := p.ActiveThemeForTenant(tenantID)
	gs := p.GetThemeGlobalStyles(tenantID, active.ID)
	btypes := p.ListRegisteredWPBlockTypes(tenantID, "", "")
	allowed := make([]string, 0, len(btypes))
	dynamicCount := 0
	for _, bt := range btypes {
		allowed = append(allowed, fmt.Sprint(bt["name"]))
		if b, _ := bt["is_dynamic"].(bool); b {
			dynamicCount++
		}
	}
	sources := p.BlockBindingSources()
	srcNames := make([]string, 0, len(sources))
	for _, s := range sources {
		srcNames = append(srcNames, s.Name)
	}
	return map[string]any{
		"active_theme":          active.ID,
		"is_block_theme":        active.BlockTheme,
		"align_wide":            true,
		"content_size":          gs.ContentSize,
		"wide_size":             gs.WideSize,
		"allowed_block_types":   allowed,
		"total_block_types":     len(btypes),
		"dynamic_block_types":   dynamicCount,
		"variations_count":      len(p.BlockVariations("")),
		"block_binding_sources": srcNames,
		"colors": []map[string]string{
			{"slug": "background", "name": "Background", "color": gs.BackgroundColor},
			{"slug": "surface", "name": "Surface", "color": gs.SurfaceColor},
			{"slug": "text", "name": "Text", "color": gs.TextColor},
			{"slug": "primary", "name": "Primary", "color": gs.PrimaryColor},
		},
	}
}

func (p *Panel) serveV35WPRESTRoutes(w http.ResponseWriter, r *http.Request, pr *Principal, tid, siteURL, restBaseURL string, segs []string, page, perPage int) bool {
	_ = siteURL
	if len(segs) == 0 {
		return false
	}

	switch segs[0] {
	case "block-types":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed.")
			return true
		}
		if pr == nil || !p.PrincipalHasCapability(pr, "edit_posts") {
			if pr == nil {
				writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to view block types.")
			} else {
				writeWPRESTError(w, http.StatusForbidden, "rest_block_type_cannot_view", "Sorry, you are not allowed to view block types.")
			}
			return true
		}
		if len(segs) == 1 {
			ns := strings.TrimSpace(r.URL.Query().Get("namespace"))
			writeWPRESTJSON(w, http.StatusOK, p.ListRegisteredWPBlockTypes(tid, ns, restBaseURL))
			return true
		}
		if len(segs) == 2 {
			// Either `/wp/v2/block-types/{namespace}` OR a single short-name alias lookup
			nsItems := p.ListRegisteredWPBlockTypes(tid, segs[1], restBaseURL)
			if len(nsItems) > 0 {
				writeWPRESTJSON(w, http.StatusOK, nsItems)
				return true
			}
			if single, ok := p.GetRegisteredWPBlockType(tid, segs[1], restBaseURL); ok {
				writeWPRESTJSON(w, http.StatusOK, single)
				return true
			}
			writeWPRESTError(w, http.StatusNotFound, "rest_block_type_invalid", "Invalid block type.")
			return true
		}
		if len(segs) == 3 {
			fullName := segs[1] + "/" + segs[2]
			single, ok := p.GetRegisteredWPBlockType(tid, fullName, restBaseURL)
			if !ok {
				writeWPRESTError(w, http.StatusNotFound, "rest_block_type_invalid", "Invalid block type.")
				return true
			}
			writeWPRESTJSON(w, http.StatusOK, single)
			return true
		}
		return false

	case "themes":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed.")
			return true
		}
		if pr == nil {
			writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to view themes.")
			return true
		}
		canSwitch := p.PrincipalHasCapability(pr, "switch_themes") || p.PrincipalHasCapability(pr, "edit_theme_options")
		canEditPosts := p.PrincipalHasCapability(pr, "edit_posts")
		if !canSwitch && !canEditPosts {
			writeWPRESTError(w, http.StatusForbidden, "rest_cannot_view_themes", "Sorry, you are not allowed to view themes.")
			return true
		}
		active := p.ActiveThemeForTenant(tid)
		installed := p.ListInstalledThemes(tid)

		if len(segs) == 1 {
			statusParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
			var out []map[string]any
			for _, th := range installed {
				isAct := Slugify(th.ID) == Slugify(active.ID)
				if !canSwitch && !isAct {
					continue
				}
				if statusParam == "active" && !isAct {
					continue
				}
				if statusParam == "inactive" && isAct {
					continue
				}
				out = append(out, p.FormatThemeForWPREST(tid, th, active.ID, restBaseURL))
			}
			if out == nil {
				out = []map[string]any{}
			}
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, out, page, perPage))
			return true
		}
		if len(segs) == 2 {
			want := Slugify(segs[1])
			for _, th := range installed {
				if Slugify(th.ID) == want {
					isAct := Slugify(th.ID) == Slugify(active.ID)
					if !canSwitch && !isAct {
						writeWPRESTError(w, http.StatusForbidden, "rest_cannot_view_active_theme", "Sorry, you are not allowed to view inactive themes.")
						return true
					}
					writeWPRESTJSON(w, http.StatusOK, p.FormatThemeForWPREST(tid, th, active.ID, restBaseURL))
					return true
				}
			}
			writeWPRESTError(w, http.StatusNotFound, "rest_theme_not_found", "Theme not found.")
			return true
		}
		return false

	case "block-directory":
		if len(segs) == 2 && segs[1] == "search" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Method not allowed.")
				return true
			}
			if pr == nil || (!p.PrincipalHasCapability(pr, "install_plugins") && !p.PrincipalHasCapability(pr, "edit_posts")) {
				if pr == nil {
					writeWPRESTError(w, http.StatusUnauthorized, "rest_not_logged_in", "Sorry, you are not allowed to search the block directory.")
				} else {
					writeWPRESTError(w, http.StatusForbidden, "rest_block_directory_cannot_view", "Sorry, you are not allowed to search the block directory.")
				}
				return true
			}
			term := r.URL.Query().Get("term")
			hits := p.SearchSovereignBlockDirectory(tid, term)
			writeWPRESTJSON(w, http.StatusOK, paginateSliceREST(w, hits, page, perPage))
			return true
		}
	}
	return false
}

// ============================================================================
// V35 Suite 2: WordPress Comment Threading Depth, Trainable Local Naive Bayes
// + Heuristic Spam Classifier & Disallowed Keys (`check_comment` + CIDR/IP)
// ============================================================================

const maxSpamBayesVocabulary = 8192

// LocalSpamBayesModel stores bounded per-tenant Naive Bayes token frequencies trained from spam/ham moderation.
type LocalSpamBayesModel struct {
	TenantID        string         `json:"tenant_id,omitempty"`
	SpamDocCount    int            `json:"spam_doc_count"`
	HamDocCount     int            `json:"ham_doc_count"`
	TotalSpamTokens int            `json:"total_spam_tokens"`
	TotalHamTokens  int            `json:"total_ham_tokens"`
	SpamTokens      map[string]int `json:"spam_tokens,omitempty"`
	HamTokens       map[string]int `json:"ham_tokens,omitempty"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

// SpamClassifierStats summarizes the trained state of the tenant's local spam classifier.
type SpamClassifierStats struct {
	Trained         bool      `json:"trained"`
	SpamDocCount    int       `json:"spam_doc_count"`
	HamDocCount     int       `json:"ham_doc_count"`
	VocabularySize  int       `json:"vocabulary_size"`
	TotalSpamTokens int       `json:"total_spam_tokens"`
	TotalHamTokens  int       `json:"total_ham_tokens"`
	TopSpamTokens   []string  `json:"top_spam_tokens,omitempty"`
	UpdatedAt       time.Time `json:"updated_at,omitempty"`
}

// CommentSpamRiskReport captures the combined heuristic + Naive Bayes + Discussion keyword/CIDR evaluation.
type CommentSpamRiskReport struct {
	Score          int      `json:"score"`           // 0..100 combined risk score
	HeuristicScore int      `json:"heuristic_score"` // 0..100 deterministic heuristic score
	BayesProb      float64  `json:"bayes_prob"`      // 0.0..1.0 Naive Bayes posterior (when trained)
	BayesTrained   bool     `json:"bayes_trained"`
	Action         string   `json:"action"` // approved | pending | spam | trash
	MatchedRule    string   `json:"matched_rule"`
	LinkCount      int      `json:"link_count"`
	Reasons        []string `json:"reasons,omitempty"`
	TopSpamTokens  []string `json:"top_spam_tokens,omitempty"`
}

func v35SpamBayesMetaKey(tenantID string) string {
	return "v35_spam_bayes:" + strings.TrimSpace(tenantID)
}

func tokenizeCommentForBayes(body, authorName, authorEmail, authorURL string) []string {
	var tokens []string
	addTok := func(t string) {
		if t != "" && len(t) >= 3 && len(t) <= 64 && len(tokens) < 512 {
			tokens = append(tokens, t)
		}
	}

	if at := strings.LastIndexByte(strings.ToLower(strings.TrimSpace(authorEmail)), '@'); at > 0 {
		dom := strings.TrimSpace(strings.ToLower(authorEmail[at+1:]))
		if dom != "" {
			addTok("email_domain:" + dom)
		}
	}
	if rawU := strings.TrimSpace(authorURL); rawU != "" {
		if parsed, err := url.Parse(rawU); err == nil && parsed.Hostname() != "" {
			addTok("url_host:" + strings.ToLower(parsed.Hostname()))
		}
	}
	for _, u := range commentURLCountRe.FindAllString(body, -1) {
		if parsed, err := url.Parse(u); err == nil && parsed.Hostname() != "" {
			addTok("body_host:" + strings.ToLower(parsed.Hostname()))
		}
	}

	extractWords := func(src string) []string {
		var words []string
		var cur strings.Builder
		for _, r := range strings.ToLower(src) {
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '$' || r == '%' {
				cur.WriteRune(r)
			} else if cur.Len() > 0 {
				w := cur.String()
				cur.Reset()
				if len(w) >= 3 && len(w) <= 36 {
					words = append(words, w)
				}
			}
		}
		if cur.Len() > 0 {
			w := cur.String()
			if len(w) >= 3 && len(w) <= 36 {
				words = append(words, w)
			}
		}
		return words
	}

	for _, nw := range extractWords(authorName) {
		addTok("author:" + nw)
	}
	bodyWords := extractWords(body)
	for i, w := range bodyWords {
		addTok(w)
		if i+1 < len(bodyWords) {
			addTok(w + "_" + bodyWords[i+1])
		}
	}
	return tokens
}

func (p *Panel) loadSpamBayesModel(tenantID string) LocalSpamBayesModel {
	out := LocalSpamBayesModel{
		TenantID:   strings.TrimSpace(tenantID),
		SpamTokens: make(map[string]int),
		HamTokens:  make(map[string]int),
	}
	if p == nil || p.cms == nil {
		return out
	}
	key := v35SpamBayesMetaKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.ObjectMeta[key]
	var rawJSON string
	if rec != nil {
		rawJSON, _ = rec["model_json"].(string)
	}
	p.cms.mu.RUnlock()

	if strings.TrimSpace(rawJSON) != "" {
		_ = json.Unmarshal([]byte(rawJSON), &out)
		if out.SpamTokens == nil {
			out.SpamTokens = make(map[string]int)
		}
		if out.HamTokens == nil {
			out.HamTokens = make(map[string]int)
		}
	}
	return out
}

func (p *Panel) saveSpamBayesModel(model LocalSpamBayesModel) error {
	if p == nil || p.cms == nil {
		return nil
	}
	rawBytes, err := json.Marshal(model)
	if err != nil {
		return err
	}
	key := v35SpamBayesMetaKey(model.TenantID)
	p.cms.mu.Lock()
	if p.cms.ObjectMeta == nil {
		p.cms.ObjectMeta = make(map[string]Record)
	}
	p.cms.ObjectMeta[key] = Record{"model_json": string(rawBytes)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// TrainLocalSpamClassifier updates the tenant's bounded Naive Bayes spam/ham token model.
func (p *Panel) TrainLocalSpamClassifier(_ context.Context, tenantID, body, authorName, authorEmail, authorURL string, isSpam bool) SpamClassifierStats {
	tokens := tokenizeCommentForBayes(body, authorName, authorEmail, authorURL)
	model := p.loadSpamBayesModel(tenantID)
	if isSpam {
		model.SpamDocCount++
		for _, tok := range tokens {
			if _, exists := model.SpamTokens[tok]; !exists && len(model.SpamTokens) >= maxSpamBayesVocabulary {
				continue
			}
			model.SpamTokens[tok]++
			model.TotalSpamTokens++
		}
	} else {
		model.HamDocCount++
		for _, tok := range tokens {
			if _, exists := model.HamTokens[tok]; !exists && len(model.HamTokens) >= maxSpamBayesVocabulary {
				continue
			}
			model.HamTokens[tok]++
			model.TotalHamTokens++
		}
	}
	model.UpdatedAt = time.Now().UTC()
	_ = p.saveSpamBayesModel(model)
	return spamStatsFromModel(model)
}

// ResetSpamClassifier clears the tenant's trained Naive Bayes spam/ham corpus.
func (p *Panel) ResetSpamClassifier(ctx context.Context, pr *Principal) error {
	if err := p.checkCapability(ctx, pr, "comments.moderate", "comments", "moderate_comments"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	empty := LocalSpamBayesModel{
		TenantID:   tid,
		SpamTokens: make(map[string]int),
		HamTokens:  make(map[string]int),
		UpdatedAt:  time.Now().UTC(),
	}
	return p.saveSpamBayesModel(empty)
}

func spamStatsFromModel(m LocalSpamBayesModel) SpamClassifierStats {
	vocab := make(map[string]struct{}, len(m.SpamTokens)+len(m.HamTokens))
	type tokScore struct {
		tok   string
		count int
	}
	var top []tokScore
	for k, c := range m.SpamTokens {
		vocab[k] = struct{}{}
		if c > m.HamTokens[k] {
			top = append(top, tokScore{tok: k, count: c - m.HamTokens[k]})
		}
	}
	for k := range m.HamTokens {
		vocab[k] = struct{}{}
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].count != top[j].count {
			return top[i].count > top[j].count
		}
		return top[i].tok < top[j].tok
	})
	var topNames []string
	for i := 0; i < len(top) && i < 12; i++ {
		topNames = append(topNames, top[i].tok)
	}
	return SpamClassifierStats{
		Trained:         m.SpamDocCount >= 1 && m.HamDocCount >= 1,
		SpamDocCount:    m.SpamDocCount,
		HamDocCount:     m.HamDocCount,
		VocabularySize:  len(vocab),
		TotalSpamTokens: m.TotalSpamTokens,
		TotalHamTokens:  m.TotalHamTokens,
		TopSpamTokens:   topNames,
		UpdatedAt:       m.UpdatedAt,
	}
}

// GetSpamClassifierStats returns corpus counts, vocabulary size, and top spam tokens for tenantID.
func (p *Panel) GetSpamClassifierStats(tenantID string) SpamClassifierStats {
	return spamStatsFromModel(p.loadSpamBayesModel(tenantID))
}

// ComputeCommentBayesSpamProb evaluates Laplace-smoothed log-odds Naive Bayes spam probability in [0.0, 1.0].
func (p *Panel) ComputeCommentBayesSpamProb(tenantID string, in CommentInput) (float64, []string, bool) {
	model := p.loadSpamBayesModel(tenantID)
	if model.SpamDocCount < 1 || model.HamDocCount < 1 {
		return 0.0, nil, false
	}
	tokens := tokenizeCommentForBayes(in.Body, in.AuthorName, in.AuthorEmail, in.AuthorURL)
	if len(tokens) == 0 {
		return 0.5, nil, true
	}

	// Deduplicate tokens per comment (Bernoulli / Graham-Robinson unique-feature log-odds)
	seen := make(map[string]bool, len(tokens))
	var unique []string
	for _, t := range tokens {
		if !seen[t] {
			seen[t] = true
			unique = append(unique, t)
		}
	}

	vocabSize := float64(max(1, len(model.SpamTokens)+len(model.HamTokens)))
	totalSpam := float64(max(1, model.TotalSpamTokens))
	totalHam := float64(max(1, model.TotalHamTokens))

	type tokSignal struct {
		tok      string
		logRatio float64
	}
	var signals []tokSignal
	for _, tok := range unique {
		sc := model.SpamTokens[tok]
		hc := model.HamTokens[tok]
		if sc == 0 && hc == 0 {
			continue
		}
		pTokGivenSpam := (float64(sc) + 1.0) / (totalSpam + vocabSize)
		pTokGivenHam := (float64(hc) + 1.0) / (totalHam + vocabSize)
		lr := math.Log(pTokGivenSpam / pTokGivenHam)
		signals = append(signals, tokSignal{tok: tok, logRatio: lr})
	}
	if len(signals) == 0 {
		return 0.5, nil, true
	}

	// Keep the 15 strongest absolute tokens (Paul Graham's "most interesting tokens" filter)
	sort.Slice(signals, func(i, j int) bool {
		ai, aj := math.Abs(signals[i].logRatio), math.Abs(signals[j].logRatio)
		if ai != aj {
			return ai > aj
		}
		return signals[i].tok < signals[j].tok
	})
	if len(signals) > 15 {
		signals = signals[:15]
	}

	priorLogOdds := math.Log((float64(model.SpamDocCount) + 1.0) / (float64(model.HamDocCount) + 1.0))
	// Clamp prior influence so imbalanced small training sets stay well-calibrated
	priorLogOdds = max(-1.0, min(1.0, priorLogOdds))

	logOdds := priorLogOdds
	var topSpam []string
	for _, s := range signals {
		logOdds += s.logRatio
		if s.logRatio > 0.25 && len(topSpam) < 5 {
			topSpam = append(topSpam, s.tok)
		}
	}
	prob := 1.0 / (1.0 + math.Exp(-max(-20.0, min(20.0, logOdds))))
	return prob, topSpam, true
}

// matchesKeywordOrCIDR extends WordPress `wp_check_comment_disallowed_list` with CIDR subnet matching (`198.51.100.0/24`).
func matchesKeywordOrCIDR(haystackLower, authorIP string, keywords []string) (string, bool) {
	parsedIP := net.ParseIP(strings.TrimSpace(authorIP))
	for _, kw := range keywords {
		if kw == "" {
			continue
		}
		if parsedIP != nil && strings.Contains(kw, "/") {
			if _, ipNet, err := net.ParseCIDR(kw); err == nil && ipNet.Contains(parsedIP) {
				return kw, true
			}
		}
		if strings.Contains(haystackLower, kw) {
			return kw, true
		}
	}
	return "", false
}

// ScoreCommentSpamRisk evaluates the full V35 comment spam & moderation pipeline (Disallowed Keys + CIDR,
// Moderation Keys + CIDR, Link Threshold, Heuristic Scorer, and Trained Local Naive Bayes Classifier).
func (p *Panel) ScoreCommentSpamRisk(tenantID string, in CommentInput) CommentSpamRiskReport {
	dec := p.EvaluateCommentModeration(tenantID, in)
	prob, topToks, trained := p.ComputeCommentBayesSpamProb(tenantID, in)
	return CommentSpamRiskReport{
		Score:          dec.Score,
		HeuristicScore: dec.Score,
		BayesProb:      prob,
		BayesTrained:   trained,
		Action:         dec.Status,
		MatchedRule:    dec.MatchedRule,
		LinkCount:      dec.LinkCount,
		Reasons:        dec.Reasons,
		TopSpamTokens:  topToks,
	}
}

// BuildThreadedCommentTree constructs a bounded-depth nested reply tree (`1 <= Depth <= maxDepth`)
// from a slice of Comments, clamping replies deeper than `maxDepth` onto their `maxDepth-1` ancestor
// just like WordPress `Walker_Comment`, with cycle protection and deterministic chronological ordering.
func BuildThreadedCommentTree(comments []Comment, maxDepth int) []*CommentThreadNode {
	if len(comments) == 0 {
		return nil
	}
	ordered := slices.Clone(comments)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].CreatedAt.Equal(ordered[j].CreatedAt) {
			return ordered[i].ID < ordered[j].ID
		}
		return ordered[i].CreatedAt.Before(ordered[j].CreatedAt)
	})

	if maxDepth <= 1 {
		roots := make([]*CommentThreadNode, 0, len(ordered))
		for _, cm := range ordered {
			cp := cm
			roots = append(roots, &CommentThreadNode{Comment: cp, Depth: 1})
		}
		return roots
	}
	clampedMax := min(10, maxDepth)

	nodes := make(map[string]*CommentThreadNode, len(ordered))
	for _, cm := range ordered {
		cp := cm
		nodes[cm.ID] = &CommentThreadNode{Comment: cp, Depth: 1}
	}

	resolveParent := func(cm Comment) (*CommentThreadNode, int) {
		pid := strings.TrimSpace(cm.ParentID)
		if pid == "" {
			return nil, 1
		}
		var chain []*CommentThreadNode
		visited := map[string]bool{cm.ID: true}
		cur := pid
		for cur != "" && !visited[cur] && len(chain) < 64 {
			visited[cur] = true
			n, ok := nodes[cur]
			if !ok {
				break
			}
			chain = append(chain, n)
			cur = strings.TrimSpace(n.Comment.ParentID)
		}
		if len(chain) == 0 {
			return nil, 1
		}
		slices.Reverse(chain)
		maxParentIdx := clampedMax - 2
		if len(chain)-1 > maxParentIdx {
			return chain[maxParentIdx], clampedMax
		}
		return chain[len(chain)-1], len(chain) + 1
	}

	var roots []*CommentThreadNode
	for _, cm := range ordered {
		nd := nodes[cm.ID]
		parentNode, depth := resolveParent(cm)
		nd.Depth = depth
		if parentNode == nil {
			roots = append(roots, nd)
		} else {
			parentNode.Children = append(parentNode.Children, nd)
		}
	}
	return roots
}

// ============================================================================
// V35 Suite 3: WordPress WXR 1.2 Full-Fidelity Media, Blocks & Menus Helpers
// + `wp comment`, `wp export`, and `wp import` CLI Subcommands
// ============================================================================

const maxEmbeddedWXRMediaBlobBytes = 4 * 1024 * 1024

// PortableMediaEntry carries a MediaItem and optional inline Base64 bytes across Portable JSON & WXR 1.2 archives.
type PortableMediaEntry struct {
	Item    MediaItem `json:"item"`
	BlobB64 string    `json:"blob_b64,omitempty"`
}

type wxrAttachmentMetaJSON struct {
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	File     string `json:"file,omitempty"`
	Filesize int64  `json:"filesize,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

func writeWXRAttachmentItemXML(b *strings.Builder, siteBaseURL string, postID int, creator string, entry PortableMediaEntry) {
	m := entry.Item
	attDate := m.CreatedAt.UTC()
	if attDate.IsZero() {
		attDate = time.Now().UTC()
	}
	attURL := m.URL
	if strings.HasPrefix(attURL, "/") && siteBaseURL != "" {
		attURL = strings.TrimRight(siteBaseURL, "/") + attURL
	}
	title := firstNonEmpty(m.Title, m.Filename, m.ID)
	slug := firstNonEmpty(Slugify(strings.TrimSuffix(m.Filename, filepath.Ext(m.Filename))), Slugify(title), m.ID)
	metaJSONBytes, _ := json.Marshal(wxrAttachmentMetaJSON{
		Width:    m.Width,
		Height:   m.Height,
		File:     m.Filename,
		Filesize: m.SizeBytes,
		MIMEType: m.MIMEType,
		SHA256:   m.SHA256,
	})
	postMeta := Record{
		"_wp_attached_file":       m.Filename,
		"_wp_attachment_metadata": string(metaJSONBytes),
	}
	if m.AltText != "" {
		postMeta["_wp_attachment_image_alt"] = m.AltText
	}
	if entry.BlobB64 != "" {
		postMeta["_rawgo_media_blob_b64"] = entry.BlobB64
	}

	b.WriteString("  <item>\n")
	fmt.Fprintf(b, "    <title>%s</title>\n", xmlEscape(title))
	fmt.Fprintf(b, "    <link>%s</link>\n", xmlEscape(attURL))
	fmt.Fprintf(b, "    <pubDate>%s</pubDate>\n", attDate.Format(time.RFC1123Z))
	fmt.Fprintf(b, "    <dc:creator>%s</dc:creator>\n", wrapXMLCDATA(firstNonEmpty(creator, m.UploadedBy, "admin")))
	fmt.Fprintf(b, "    <content:encoded>%s</content:encoded>\n", wrapXMLCDATA(m.Description))
	fmt.Fprintf(b, "    <excerpt:encoded>%s</excerpt:encoded>\n", wrapXMLCDATA(m.Caption))
	fmt.Fprintf(b, "    <wp:post_id>%d</wp:post_id>\n", postID)
	fmt.Fprintf(b, "    <wp:post_date_gmt>%s</wp:post_date_gmt>\n", attDate.Format("2006-01-02 15:04:05"))
	b.WriteString("    <wp:comment_status>closed</wp:comment_status>\n")
	fmt.Fprintf(b, "    <wp:post_name>%s</wp:post_name>\n", xmlEscape(slug))
	b.WriteString("    <wp:status>inherit</wp:status>\n")
	b.WriteString("    <wp:post_parent>0</wp:post_parent>\n")
	b.WriteString("    <wp:menu_order>0</wp:menu_order>\n")
	b.WriteString("    <wp:post_type>attachment</wp:post_type>\n")
	fmt.Fprintf(b, "    <wp:attachment_url>%s</wp:attachment_url>\n", xmlEscape(attURL))
	writeWXRPostMetaXML(b, "    ", postMeta)
	b.WriteString("  </item>\n")
}

func parseWXRAttachmentItem(tempID, title, desc, caption, postName, postDateGMT, attachmentURL, uploadedBy string, meta Record) PortableMediaEntry {
	createdAt := time.Now().UTC()
	if dt, err := time.Parse("2006-01-02 15:04:05", strings.TrimSpace(postDateGMT)); err == nil {
		createdAt = dt.UTC()
	}
	filename := ""
	altText := ""
	blobB64 := ""
	var parsedMeta wxrAttachmentMetaJSON
	if meta != nil {
		if af := strings.TrimSpace(fmt.Sprint(meta["_wp_attached_file"])); af != "" && meta["_wp_attached_file"] != nil {
			filename = filepath.Base(af)
		}
		if alt := strings.TrimSpace(fmt.Sprint(meta["_wp_attachment_image_alt"])); alt != "" && meta["_wp_attachment_image_alt"] != nil {
			altText = alt
		}
		if b64, ok := meta["_rawgo_media_blob_b64"].(string); ok {
			blobB64 = strings.TrimSpace(b64)
		}
		if rawMetaStr := strings.TrimSpace(fmt.Sprint(meta["_wp_attachment_metadata"])); rawMetaStr != "" && meta["_wp_attachment_metadata"] != nil {
			_ = json.Unmarshal([]byte(rawMetaStr), &parsedMeta)
		}
	}
	if filename == "" && parsedMeta.File != "" {
		filename = filepath.Base(parsedMeta.File)
	}
	if filename == "" && attachmentURL != "" {
		if u, err := url.Parse(attachmentURL); err == nil && u.Path != "" {
			base := filepath.Base(u.Path)
			if base != "." && base != "/" && base != "blob" {
				filename = base
			}
		}
	}
	if filename == "" {
		filename = firstNonEmpty(Slugify(postName), Slugify(title), "attachment") + ".bin"
	}
	mimeType := parsedMeta.MIMEType
	if mimeType == "" {
		ext := strings.ToLower(filepath.Ext(filename))
		switch ext {
		case ".png":
			mimeType = "image/png"
		case ".jpg", ".jpeg":
			mimeType = "image/jpeg"
		case ".gif":
			mimeType = "image/gif"
		case ".webp":
			mimeType = "image/webp"
		case ".pdf":
			mimeType = "application/pdf"
		default:
			mimeType = "application/octet-stream"
		}
	}
	return PortableMediaEntry{
		Item: MediaItem{
			ID:          tempID,
			Filename:    filename,
			Title:       strings.TrimSpace(title),
			MIMEType:    mimeType,
			SizeBytes:   parsedMeta.Filesize,
			SHA256:      parsedMeta.SHA256,
			Width:       parsedMeta.Width,
			Height:      parsedMeta.Height,
			AltText:     altText,
			Caption:     strings.TrimSpace(caption),
			Description: strings.TrimSpace(desc),
			UploadedBy:  uploadedBy,
			URL:         strings.TrimSpace(attachmentURL),
			CreatedAt:   createdAt,
		},
		BlobB64: blobB64,
	}
}

func (p *Panel) exportTenantMediaForPortable(ctx context.Context, tenantID string) []PortableMediaEntry {
	if p == nil || p.media == nil {
		return nil
	}
	list, err := p.media.List(ctx, tenantID, "")
	if err != nil || len(list) == 0 {
		return nil
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	out := make([]PortableMediaEntry, 0, len(list))
	for _, m := range list {
		entry := PortableMediaEntry{Item: m}
		if _, blob, gErr := p.media.Get(ctx, tenantID, m.ID); gErr == nil && len(blob) > 0 && len(blob) <= maxEmbeddedWXRMediaBlobBytes {
			entry.BlobB64 = base64.StdEncoding.EncodeToString(blob)
		}
		out = append(out, entry)
	}
	return out
}

func (m *MemoryMediaStore) registerImportedAttachmentMetadata(tenantID string, in MediaItem) MediaItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := in.ID
	if id == "" || strings.HasPrefix(id, "wxr_med_") {
		id = newRandomID("med")
	}
	in.ID = id
	in.TenantID = tenantID
	if in.Filename == "" {
		in.Filename = id
	}
	if in.MIMEType == "" {
		in.MIMEType = "image/jpeg"
	}
	if in.URL == "" || !IsSafeHrefOrSrc(in.URL) {
		in.URL = fmt.Sprintf("%s/%s/blob", m.urlPrefix, id)
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = time.Now().UTC()
	}
	m.items[id] = in
	if m.dir != "" {
		_ = m.persistIndexLocked()
	}
	return in
}

func (p *Panel) importPortableMediaEntries(ctx context.Context, tenantID, actorID string, entries []PortableMediaEntry, dryRun bool) (int, map[string]string, map[string]string) {
	idMap := make(map[string]string, len(entries))
	urlMap := make(map[string]string, len(entries))
	if len(entries) == 0 || p == nil || p.media == nil {
		return 0, idMap, urlMap
	}
	imported := 0
	for idx, entry := range entries {
		origID := entry.Item.ID
		origURL := strings.TrimSpace(entry.Item.URL)
		if dryRun {
			fakeID := fmt.Sprintf("dry_med_%d", idx+1)
			if origID != "" {
				idMap[origID] = fakeID
			}
			imported++
			continue
		}

		var saved MediaItem
		var putOK bool
		if strings.TrimSpace(entry.BlobB64) != "" {
			if rawBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(entry.BlobB64)); err == nil && len(rawBytes) > 0 {
				if putItem, pErr := p.media.Put(ctx, tenantID, firstNonEmpty(entry.Item.Filename, "attachment.bin"), entry.Item.AltText, entry.Item.Caption, actorID, rawBytes); pErr == nil {
					saved = putItem
					putOK = true
					// Preserve Title and Description on MemoryMediaStore when set
					if memStore, ok := p.media.(*MemoryMediaStore); ok && (entry.Item.Title != "" || entry.Item.Description != "") {
						memStore.mu.Lock()
						if cur, has := memStore.items[saved.ID]; has {
							cur.Title = entry.Item.Title
							cur.Description = entry.Item.Description
							memStore.items[saved.ID] = cur
							saved = cur
							if memStore.dir != "" {
								_ = memStore.persistIndexLocked()
							}
						}
						memStore.mu.Unlock()
					}
				}
			}
		}
		if !putOK {
			if memStore, ok := p.media.(*MemoryMediaStore); ok {
				saved = memStore.registerImportedAttachmentMetadata(tenantID, entry.Item)
				putOK = true
			}
		}
		if putOK {
			imported++
			if origID != "" {
				idMap[origID] = saved.ID
			}
			idMap[saved.ID] = saved.ID
			if origURL != "" && saved.URL != "" {
				urlMap[origURL] = saved.URL
				if parsedU, err := url.Parse(origURL); err == nil && parsedU.Path != "" && parsedU.Path != "/" {
					urlMap[parsedU.Path] = saved.URL
				}
			}
		}
	}
	return imported, idMap, urlMap
}

func sha256HexTrimmed(s string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(s)))
	return hex.EncodeToString(sum[:])
}

func encodeBlocksWXRPostMeta(blocks []ContentBlock, renderedHTML string) (string, string) {
	if len(blocks) == 0 {
		return "", ""
	}
	raw, err := json.Marshal(blocks)
	if err != nil {
		return "", ""
	}
	return base64.StdEncoding.EncodeToString(raw), sha256HexTrimmed(renderedHTML)
}

var (
	wxrImgTagRe   = regexp.MustCompile(`(?is)<img\b[^>]*>`)
	wxrImgSrcRe   = regexp.MustCompile(`(?is)\bsrc\s*=\s*"([^"]+)"`)
	wxrImgAltRe   = regexp.MustCompile(`(?is)\balt\s*=\s*"([^"]*)"`)
	wxrRichElemRe = regexp.MustCompile(`(?is)<(h[1-6]|p|blockquote|pre|ul|ol|table|figure|hr)\b[^>]*>(.*?)</(?:h[1-6]|p|blockquote|pre|ul|ol|table|figure)>|<hr\b[^>]*/?>|<img\b[^>]*/?>`)
	wxrLiItemRe   = regexp.MustCompile(`(?is)<li\b[^>]*>(.*?)</li>`)
	wxrTrRowRe    = regexp.MustCompile(`(?is)<tr\b[^>]*>(.*?)</tr>`)
	wxrThCellRe   = regexp.MustCompile(`(?is)<th\b[^>]*>(.*?)</th>`)
	wxrTdCellRe   = regexp.MustCompile(`(?is)<td\b[^>]*>(.*?)</td>`)
)

// decodeOrParseWXRItemBlocks restores exact structured ContentBlocks when `_rawgo_blocks_b64` matches `_rawgo_encoded_sha256`,
// or falls back to sanitized HTML/Gutenberg block parsing when `<content:encoded>` came from external WordPress or was edited.
func decodeOrParseWXRItemBlocks(encodedHTML string, postMeta Record) []ContentBlock {
	if postMeta != nil {
		b64, _ := postMeta["_rawgo_blocks_b64"].(string)
		expectedSHA, _ := postMeta["_rawgo_encoded_sha256"].(string)
		if b64 != "" && expectedSHA != "" && sha256HexTrimmed(encodedHTML) == expectedSHA {
			if raw, err := base64.StdEncoding.DecodeString(b64); err == nil {
				var blocks []ContentBlock
				if json.Unmarshal(raw, &blocks) == nil && len(blocks) > 0 {
					return blocks
				}
			}
		}
	}
	return parseRichWXRHTMLIntoSafeBlocks(encodedHTML)
}

func stripWXRInternalMetaKeys(fields Record) (clean Record, thumbRef string) {
	if len(fields) == 0 {
		return nil, ""
	}
	clean = make(Record, len(fields))
	for k, v := range fields {
		switch k {
		case "_rawgo_blocks_b64", "_rawgo_encoded_sha256":
			continue
		case "_thumbnail_id":
			thumbRef = strings.TrimSpace(fmt.Sprint(v))
		default:
			clean[k] = v
		}
	}
	if len(clean) == 0 {
		clean = nil
	}
	return clean, thumbRef
}

func parseRichWXRHTMLIntoSafeBlocks(rawHTML string) []ContentBlock {
	cleaned := dangerousBlockPairRe.ReplaceAllString(rawHTML, "")
	cleaned = dangerousSelfTagRe.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return nil
	}

	matches := wxrRichElemRe.FindAllStringSubmatch(cleaned, -1)
	var blocks []ContentBlock
	seq := 0
	nextID := func() string {
		seq++
		return fmt.Sprintf("wxr_%d", seq)
	}
	stripText := func(fragment string) string {
		return strings.TrimSpace(html.UnescapeString(wxrStripTagsRe.ReplaceAllString(fragment, "")))
	}

	for _, m := range matches {
		full := m[0]
		tag := strings.ToLower(m[1])
		inner := m[2]

		if tag == "" {
			lowFull := strings.ToLower(full)
			if strings.HasPrefix(lowFull, "<hr") {
				blocks = append(blocks, ContentBlock{ID: nextID(), Type: "divider"})
			} else if strings.HasPrefix(lowFull, "<img") {
				if srcSub := wxrImgSrcRe.FindStringSubmatch(full); len(srcSub) >= 2 {
					src := html.UnescapeString(strings.TrimSpace(srcSub[1]))
					if IsSafeHrefOrSrc(src) {
						alt := ""
						if altSub := wxrImgAltRe.FindStringSubmatch(full); len(altSub) >= 2 {
							alt = html.UnescapeString(altSub[1])
						}
						blocks = append(blocks, ContentBlock{ID: nextID(), Type: "image", URL: src, Alt: alt})
					}
				}
			}
			continue
		}

		switch {
		case strings.HasPrefix(tag, "h"):
			if txt := stripText(inner); txt != "" {
				blocks = append(blocks, ContentBlock{ID: nextID(), Type: "heading", Level: int(tag[1] - '0'), Text: txt})
			}
		case tag == "blockquote":
			if txt := stripText(inner); txt != "" {
				blocks = append(blocks, ContentBlock{ID: nextID(), Type: "quote", Text: txt})
			}
		case tag == "pre":
			if txt := stripText(inner); txt != "" {
				blocks = append(blocks, ContentBlock{ID: nextID(), Type: "code", Text: txt})
			}
		case tag == "ul" || tag == "ol":
			var items []string
			for _, li := range wxrLiItemRe.FindAllStringSubmatch(inner, -1) {
				if txt := stripText(li[1]); txt != "" {
					items = append(items, txt)
				}
			}
			if len(items) > 0 {
				blocks = append(blocks, ContentBlock{ID: nextID(), Type: "list", Ordered: tag == "ol", Items: items})
			}
		case tag == "table":
			var headers []string
			var rows [][]string
			for _, tr := range wxrTrRowRe.FindAllStringSubmatch(inner, -1) {
				ths := wxrThCellRe.FindAllStringSubmatch(tr[1], -1)
				if len(ths) > 0 && len(headers) == 0 {
					for _, th := range ths {
						headers = append(headers, stripText(th[1]))
					}
					continue
				}
				tds := wxrTdCellRe.FindAllStringSubmatch(tr[1], -1)
				if len(tds) > 0 {
					var row []string
					for _, td := range tds {
						row = append(row, stripText(td[1]))
					}
					rows = append(rows, row)
				}
			}
			if len(headers) > 0 || len(rows) > 0 {
				blocks = append(blocks, ContentBlock{ID: nextID(), Type: "table", Headers: headers, Rows: rows})
			}
		case tag == "figure":
			if imgTag := wxrImgTagRe.FindString(inner); imgTag != "" {
				if srcSub := wxrImgSrcRe.FindStringSubmatch(imgTag); len(srcSub) >= 2 {
					src := html.UnescapeString(strings.TrimSpace(srcSub[1]))
					if IsSafeHrefOrSrc(src) {
						alt := ""
						if altSub := wxrImgAltRe.FindStringSubmatch(imgTag); len(altSub) >= 2 {
							alt = html.UnescapeString(altSub[1])
						}
						capTxt := stripText(wxrImgTagRe.ReplaceAllString(inner, ""))
						blocks = append(blocks, ContentBlock{ID: nextID(), Type: "image", URL: src, Alt: alt, Caption: capTxt})
						continue
					}
				}
			}
			if txt := stripText(inner); txt != "" {
				blocks = append(blocks, ContentBlock{ID: nextID(), Type: "paragraph", Text: txt})
			}
		default:
			if txt := stripText(inner); txt != "" {
				blocks = append(blocks, ContentBlock{ID: nextID(), Type: "paragraph", Text: txt})
			}
		}
	}

	if len(blocks) == 0 {
		return parseHTMLIntoSafeBlocks(rawHTML)
	}
	return blocks
}

// runV35CLICommand handles `wp comment`, `wp export`, and `wp import` in `Panel.RunCLI`.
func (p *Panel) runV35CLICommand(ctx context.Context, pr *Principal, tid, format string, pos []string, flags map[string]string, stdout, stderr io.Writer) (int, bool) {
	if len(pos) == 0 {
		return 0, false
	}

	switch pos[0] {
	case "comment":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: expected comment <list|get|create|approve|unapprove|spam|unspam|trash|untrash|delete|count>")
			return 2, true
		}
		switch pos[1] {
		case "list":
			st := strings.ToLower(strings.TrimSpace(flags["status"]))
			switch st {
			case "approve", "1":
				st = "approved"
			case "hold", "0":
				st = "pending"
			}
			res := p.QueryComments(pr, CommentQuery{
				TenantID:  tid,
				Status:    st,
				ContentID: firstNonEmpty(flags["post_id"], flags["post-id"]),
				Search:    flags["search"],
				Page:      1,
				PerPage:   500,
			})
			if format == "ids" {
				ids := make([]string, 0, len(res.Items))
				for _, cm := range res.Items {
					ids = append(ids, cm.ID)
				}
				fmt.Fprintln(stdout, strings.Join(ids, " "))
				return 0, true
			}
			if format == "count" {
				fmt.Fprintln(stdout, len(res.Items))
				return 0, true
			}
			rows := make([][]string, 0, len(res.Items))
			for _, cm := range res.Items {
				rows = append(rows, []string{cm.ID, cm.ContentID, cm.AuthorName, cm.AuthorEmail, cm.Status, cm.CreatedAt.UTC().Format(time.RFC3339)})
			}
			writeCLIRows(stdout, format, []string{"comment_ID", "comment_post_ID", "comment_author", "comment_author_email", "comment_approved", "comment_date_gmt"}, rows, res.Items)
			return 0, true

		case "get":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: comment get requires <id>")
				return 2, true
			}
			p.cms.mu.RLock()
			cm, ok := p.cms.Comments[pos[2]]
			p.cms.mu.RUnlock()
			if !ok || (tid != "" && cm.TenantID != "" && cm.TenantID != tid) {
				fmt.Fprintf(stderr, "Error: Invalid comment ID %s.\n", pos[2])
				return 1, true
			}
			writeCLIRows(stdout, format, []string{"comment_ID", "comment_post_ID", "comment_author", "comment_approved", "comment_content"}, [][]string{
				{cm.ID, cm.ContentID, cm.AuthorName, cm.Status, cm.Body},
			}, cm)
			return 0, true

		case "create":
			postID := firstNonEmpty(flags["comment_post_id"], flags["comment_post_ID"], flags["post_id"])
			body := firstNonEmpty(flags["comment_content"], flags["content"])
			author := firstNonEmpty(flags["comment_author"], flags["author"], "WordPress CLI")
			email := firstNonEmpty(flags["comment_author_email"], flags["email"], "cli@example.org")
			parentID := firstNonEmpty(flags["comment_parent"], flags["parent"])
			created, err := p.SubmitComment(ctx, tid, CommentInput{
				ContentID:   postID,
				ParentID:    parentID,
				AuthorName:  author,
				AuthorEmail: email,
				AuthorURL:   flags["comment_author_url"],
				Body:        body,
			})
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			if appr := strings.ToLower(strings.TrimSpace(flags["comment_approved"])); appr == "1" || appr == "approve" || appr == "approved" {
				if created.Status != "approved" {
					if mod, mErr := p.ModerateComment(ctx, pr, created.ID, "approve"); mErr == nil {
						created = mod
					}
				}
			}
			if flags["porcelain"] == "true" {
				fmt.Fprintln(stdout, created.ID)
			} else if format == "json" {
				writeCLIRows(stdout, "json", nil, nil, created)
			} else {
				fmt.Fprintf(stdout, "Success: Created comment %s.\n", created.ID)
			}
			return 0, true

		case "approve", "unapprove", "spam", "unspam", "trash", "untrash":
			if len(pos) < 3 {
				fmt.Fprintf(stderr, "Error: comment %s requires <id>\n", pos[1])
				return 2, true
			}
			cm, err := p.ModerateComment(ctx, pr, pos[2], pos[1])
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Updated comment %s (%s).\n", cm.ID, cm.Status)
			return 0, true

		case "delete":
			if len(pos) < 3 {
				fmt.Fprintln(stderr, "Error: comment delete requires <id>")
				return 2, true
			}
			if flags["force"] == "true" {
				if err := p.DeleteComment(ctx, pr, pos[2], true); err != nil {
					fmt.Fprintf(stderr, "Error: %v\n", err)
					return 1, true
				}
				fmt.Fprintf(stdout, "Success: Deleted comment %s.\n", pos[2])
				return 0, true
			}
			cm, err := p.ModerateComment(ctx, pr, pos[2], "trash")
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1, true
			}
			fmt.Fprintf(stdout, "Success: Trashed comment %s.\n", cm.ID)
			return 0, true

		case "count":
			postID := ""
			if len(pos) >= 3 {
				postID = pos[2]
			}
			res := p.QueryComments(pr, CommentQuery{TenantID: tid, ContentID: postID, Page: 1, PerPage: 1})
			summary := map[string]int{
				"approved":       res.Counts.Approved,
				"moderated":      res.Counts.Pending,
				"spam":           res.Counts.Spam,
				"trash":          res.Counts.Trash,
				"total_comments": res.Counts.All,
			}
			writeCLIRows(stdout, format, []string{"status", "count"}, [][]string{
				{"approved", strconv.Itoa(res.Counts.Approved)},
				{"moderated", strconv.Itoa(res.Counts.Pending)},
				{"spam", strconv.Itoa(res.Counts.Spam)},
				{"trash", strconv.Itoa(res.Counts.Trash)},
				{"total_comments", strconv.Itoa(res.Counts.All)},
			}, summary)
			return 0, true
		}
		fmt.Fprintf(stderr, "Error: unsupported comment subcommand %q\n", pos[1])
		return 2, true

	case "export":
		flt := PortableExportFilter{
			ContentType:  firstNonEmpty(flags["post_type"], flags["post-type"]),
			Status:       flags["status"],
			AuthorID:     flags["author"],
			CategorySlug: flags["category"],
			StartDate:    flags["start_date"],
			EndDate:      flags["end_date"],
		}
		expFmt := strings.ToLower(firstNonEmpty(flags["export_format"], flags["bundle"], "wxr"))
		if flags["format"] == "wxr" || flags["format"] == "xml" {
			expFmt = "wxr"
		}
		var payload []byte
		var err error
		ext := ".wxr.xml"
		if expFmt == "json" {
			payload, err = p.ExportPortableJSON(ctx, pr, flt)
			ext = ".bundle.json"
		} else {
			payload, err = p.ExportWXR12XML(ctx, pr, flt)
		}
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1, true
		}
		outFile := strings.TrimSpace(flags["file"])
		if outFile == "" && strings.TrimSpace(flags["dir"]) != "" {
			outFile = filepath.Join(strings.TrimSpace(flags["dir"]), "wordpress-export"+ext)
		}
		if outFile == "" || flags["stdout"] == "true" {
			_, _ = stdout.Write(payload)
			return 0, true
		}
		if err := os.MkdirAll(filepath.Dir(outFile), 0o700); err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1, true
		}
		if err := writeFileAtomic(outFile, payload, 0o600); err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1, true
		}
		fmt.Fprintf(stdout, "Success: AllExtended WXR export written to %s (%d bytes).\n", outFile, len(payload))
		return 0, true

	case "import":
		if len(pos) < 2 {
			fmt.Fprintln(stderr, "Error: import requires <file> [--authors=create|skip] [--dry-run] [--overwrite]")
			return 2, true
		}
		filePath := pos[1]
		raw, err := os.ReadFile(filePath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: file '%s' could not be read: %v\n", filePath, err)
			return 1, true
		}
		opts := ImportOptions{
			DryRun:               flags["dry-run"] == "true",
			OverwriteExisting:    flags["overwrite"] == "true",
			DefaultAuthorID:      firstNonEmpty(flags["default_author"], flags["author"]),
			CreateMissingAuthors: strings.EqualFold(flags["authors"], "create"),
		}
		trimmed := bytes.TrimSpace(raw)
		isWXR := strings.HasSuffix(strings.ToLower(filePath), ".xml") || bytes.HasPrefix(trimmed, []byte("<"))
		var rep ImportReport
		if isWXR {
			rep, err = p.ImportWXR12XML(ctx, pr, raw, opts)
		} else {
			rep, err = p.ImportPortableJSON(ctx, pr, raw, opts)
		}
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1, true
		}
		if format == "json" {
			writeCLIRows(stdout, "json", nil, nil, rep)
		} else {
			fmt.Fprintf(stdout, "Success: Finished importing from '%s' (%d content, %d terms, %d media, %d menus, %d comments, %d authors).\n",
				filepath.Base(filePath), rep.ContentImported, rep.TermsImported, rep.MediaImported, rep.MenusImported, rep.CommentsImported, rep.AuthorsImported)
		}
		return 0, true
	}

	return 0, false
}
