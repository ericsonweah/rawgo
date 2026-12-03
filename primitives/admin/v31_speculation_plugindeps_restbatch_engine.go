package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// V31 Suite 1: WordPress 6.8+ Speculative Loading API (`<script type="speculationrules">`,
// `Speculation-Rules` Header & Consistent Cross-Document View Transitions)
// ============================================================================

// SpeculativeLoadingConfig configures WordPress 6.8+ Speculative Loading & MPA View Transitions.
type SpeculativeLoadingConfig struct {
	TenantID                           string    `json:"tenant_id,omitempty"`
	Enabled                            bool      `json:"enabled"`
	Mode                               string    `json:"mode"`      // prefetch (default) | prerender | auto (eager prefetch + moderate prerender)
	Eagerness                          string    `json:"eagerness"` // conservative (default) | moderate | eager
	ExtraExcludePaths                  []string  `json:"extra_exclude_paths,omitempty"`
	EnableCrossDocumentViewTransitions bool      `json:"enable_cross_document_view_transitions"`
	UpdatedAt                          time.Time `json:"updated_at"`
}

func v31SpeculationSettingsKey(tenantID string) string {
	return "__wp_speculative_loading__:" + strings.TrimSpace(tenantID)
}

func normalizeSpeculativeLoadingConfig(in SpeculativeLoadingConfig) SpeculativeLoadingConfig {
	switch strings.ToLower(strings.TrimSpace(in.Mode)) {
	case "prerender":
		in.Mode = "prerender"
	case "auto", "mixed":
		in.Mode = "auto"
	default:
		in.Mode = "prefetch"
	}
	switch strings.ToLower(strings.TrimSpace(in.Eagerness)) {
	case "moderate":
		in.Eagerness = "moderate"
	case "eager":
		in.Eagerness = "eager"
	default:
		in.Eagerness = "conservative"
	}
	var cleaned []string
	for _, p := range in.ExtraExcludePaths {
		s := strings.TrimSpace(p)
		if s != "" {
			if !strings.HasPrefix(s, "/") {
				s = "/" + s
			}
			if !slices.Contains(cleaned, s) {
				cleaned = append(cleaned, s)
			}
		}
	}
	in.ExtraExcludePaths = cleaned
	return in
}

// GetSpeculativeLoadingConfig returns the tenant's WordPress 6.8+ Speculative Loading configuration
// (default: Enabled=true, Mode="prefetch", Eagerness="conservative", EnableCrossDocumentViewTransitions=true).
func (p *Panel) GetSpeculativeLoadingConfig(tenantID string) SpeculativeLoadingConfig {
	cfg := SpeculativeLoadingConfig{
		TenantID:                           strings.TrimSpace(tenantID),
		Enabled:                            true,
		Mode:                               "prefetch",
		Eagerness:                          "conservative",
		EnableCrossDocumentViewTransitions: true,
	}
	if p == nil || p.cms == nil {
		return cfg
	}
	key := v31SpeculationSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["speculation_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	return normalizeSpeculativeLoadingConfig(cfg)
}

// SaveSpeculativeLoadingConfig validates and persists WordPress 6.8+ Speculative Loading settings.
func (p *Panel) SaveSpeculativeLoadingConfig(ctx context.Context, pr *Principal, in SpeculativeLoadingConfig) (SpeculativeLoadingConfig, error) {
	if err := p.checkCapability(ctx, pr, "settings.save", "settings", "manage_options"); err != nil {
		return SpeculativeLoadingConfig{}, err
	}
	tid := effectiveTenantID(pr, true)
	clean := normalizeSpeculativeLoadingConfig(in)
	clean.TenantID = tid
	clean.UpdatedAt = time.Now().UTC()
	if p.cms != nil {
		raw, err := json.Marshal(clean)
		if err != nil {
			return SpeculativeLoadingConfig{}, err
		}
		key := v31SpeculationSettingsKey(tid)
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[key] = Record{"speculation_json": string(raw)}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return SpeculativeLoadingConfig{}, err
		}
		p.cms.mu.Unlock()
	}
	p.invalidateTenantThemeSnapshots(tid, "")
	_ = p.recordAudit(ctx, pr, "settings.speculative_loading.saved", "settings", tid,
		fmt.Sprintf("Saved Speculative Loading policy (enabled=%v, mode=%s, eagerness=%s)", clean.Enabled, clean.Mode, clean.Eagerness), nil)
	return clean, nil
}

// BuildSpeculationRulesJSON compiles the W3C / WordPress 6.8+ Speculation Rules JSON document.
// Per `improve-next-page-load-performance`, trailing wildcards do not match bare paths, so every
// state-changing or admin path is excluded in both bare (`"/admin"`) and wildcard (`"/admin/*"`) forms.
func (p *Panel) BuildSpeculationRulesJSON(tenantID string) ([]byte, bool) {
	cfg := p.GetSpeculativeLoadingConfig(tenantID)
	if !cfg.Enabled {
		return nil, false
	}
	adminPrefix := "/admin"
	if p != nil && strings.TrimSpace(p.prefix) != "" {
		adminPrefix = "/" + strings.Trim(p.prefix, "/")
	}

	baseExcludes := []string{
		adminPrefix,
		"/wp-admin",
		"/wp-login.php",
		"/login",
		"/logout",
		"/wp-json",
		"/xmlrpc.php",
		"/wp-comments-post.php",
		"/comments-post",
	}
	for _, extra := range cfg.ExtraExcludePaths {
		baseExcludes = append(baseExcludes, strings.TrimRight(extra, "/"))
	}

	andClauses := []map[string]any{
		{"href_matches": "/*"},
	}
	seenHref := make(map[string]bool)
	addExcludeHref := func(pat string) {
		if pat == "" || seenHref[pat] {
			return
		}
		seenHref[pat] = true
		andClauses = append(andClauses, map[string]any{
			"not": map[string]any{"href_matches": pat},
		})
	}
	for _, ex := range baseExcludes {
		clean := strings.TrimRight(ex, "/")
		if clean == "" {
			continue
		}
		addExcludeHref(clean)
		if !strings.HasSuffix(clean, ".php") {
			addExcludeHref(clean + "/*")
		}
	}
	addExcludeHref("/*\\?*(_csrf|wpnonce|preview|customize_preview|action|add-to-cart|logout)=*")
	andClauses = append(andClauses,
		map[string]any{"not": map[string]any{"selector_matches": "[rel~=nofollow]"}},
		map[string]any{"not": map[string]any{"selector_matches": ".no-prerender, .do-not-prerender, [data-no-speculate]"}},
	)

	whereObj := map[string]any{"and": andClauses}
	doc := map[string]any{
		"tag": "wp-speculation-rules",
	}
	switch cfg.Mode {
	case "prerender":
		doc["prerender"] = []map[string]any{
			{"source": "document", "where": whereObj, "eagerness": cfg.Eagerness},
		}
	case "auto":
		doc["prefetch"] = []map[string]any{
			{"tag": "wp-prefetch", "source": "document", "where": whereObj, "eagerness": "eager"},
		}
		doc["prerender"] = []map[string]any{
			{"tag": "wp-prerender", "source": "document", "where": whereObj, "eagerness": "moderate"},
		}
	default:
		doc["prefetch"] = []map[string]any{
			{"source": "document", "where": whereObj, "eagerness": cfg.Eagerness},
		}
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, false
	}
	return raw, true
}

// RenderPublicSpeculationHeadHTML returns `<link rel="expect" href="#wp--skip-link--target" blocking="render">`
// (when cross-document view transitions are active) and `<script type="speculationrules">...</script>`
// for anonymous public MPA views (never emitted for logged-in personalized sessions or customizer previews).
func (p *Panel) RenderPublicSpeculationHeadHTML(tenantID string, pr *Principal, isCustomizePreview bool) (headHTML string, injectedInlineSpeculation bool) {
	if pr != nil || isCustomizePreview {
		return "", false
	}
	cfg := p.GetSpeculativeLoadingConfig(tenantID)
	var b strings.Builder
	if cfg.EnableCrossDocumentViewTransitions {
		b.WriteString(`<link rel="expect" href="#wp--skip-link--target" blocking="render">`)
	}
	if rawJSON, ok := p.BuildSpeculationRulesJSON(tenantID); ok {
		b.WriteString(`<script type="speculationrules">`)
		b.Write(rawJSON)
		b.WriteString(`</script>`)
		return b.String(), true
	}
	return b.String(), false
}

// CompileV31CrossDocumentViewTransitionsCSS emits `@view-transition { navigation: auto; }` paired with
// `@media (prefers-reduced-motion: reduce) { @view-transition { navigation: none; } }` when enabled.
func (p *Panel) CompileV31CrossDocumentViewTransitionsCSS(tenantID string) string {
	cfg := p.GetSpeculativeLoadingConfig(tenantID)
	if !cfg.EnableCrossDocumentViewTransitions {
		return ""
	}
	return `@view-transition {
  navigation: auto;
}
@media (prefers-reduced-motion: reduce) {
  @view-transition {
    navigation: none;
  }
}
`
}

// ============================================================================
// V31 Suite 2: WordPress 6.5+ Plugin Dependencies (`Requires Plugins`),
// Cycle Detection, Topological Bulk Ordering & Deletion Locks
// ============================================================================

// ErrPluginDependencyCycle indicates a circular `RequiresPlugins` chain (e.g. A -> B -> A).
var ErrPluginDependencyCycle = errors.New("admin: circular plugin dependency detected")

// PluginDependencyNode summarizes resolved upstream requirements and downstream dependents for a plugin.
type PluginDependencyNode struct {
	Slug                string   `json:"slug"`
	Name                string   `json:"name"`
	Active              bool     `json:"active"`
	Requires            []string `json:"requires,omitempty"`
	MissingOrInactive   []string `json:"missing_or_inactive,omitempty"`
	RequiredByActive    []string `json:"required_by_active,omitempty"`
	RequiredByInstalled []string `json:"required_by_installed,omitempty"`
	HasCycle            bool     `json:"has_cycle,omitempty"`
	CyclePath           []string `json:"cycle_path,omitempty"`
}

// ResolvePluginDependencyGraph inspects all installed plugins for tenantID, computing transitive cycle paths,
// missing/inactive prerequisites, and downstream installed/active dependents.
func (p *Panel) ResolvePluginDependencyGraph(tenantID string) map[string]PluginDependencyNode {
	out := make(map[string]PluginDependencyNode)
	if p == nil {
		return out
	}
	tid := strings.TrimSpace(tenantID)
	specs := p.allInstalledPluginSpecs(tid)
	bySlug := make(map[string]PluginSpec, len(specs))
	for _, sp := range specs {
		bySlug[sp.Slug] = sp
	}

	// Detect cycles via 3-color DFS
	findCycleFrom := func(start string) ([]string, bool) {
		state := make(map[string]int) // 0=unvisited, 1=visiting, 2=done
		var stack []string
		var dfs func(cur string) ([]string, bool)
		dfs = func(cur string) ([]string, bool) {
			state[cur] = 1
			stack = append(stack, cur)
			sp, exists := bySlug[cur]
			if exists {
				for _, rawDep := range sp.RequiresPlugins {
					dep := Slugify(rawDep)
					if dep == "" {
						continue
					}
					if state[dep] == 1 {
						idx := slices.Index(stack, dep)
						if idx >= 0 {
							cyc := append(slices.Clone(stack[idx:]), dep)
							return cyc, true
						}
						return []string{cur, dep}, true
					}
					if state[dep] == 0 {
						if cyc, ok := dfs(dep); ok {
							return cyc, true
						}
					}
				}
			}
			stack = stack[:len(stack)-1]
			state[cur] = 2
			return nil, false
		}
		return dfs(start)
	}

	for _, sp := range specs {
		var reqs, missing, reqByAct, reqByInst []string
		for _, r := range sp.RequiresPlugins {
			ds := Slugify(r)
			if ds == "" {
				continue
			}
			reqs = append(reqs, ds)
			if !p.IsPluginActive(tid, ds) {
				missing = append(missing, ds)
			}
		}
		for _, other := range specs {
			if other.Slug == sp.Slug {
				continue
			}
			for _, r := range other.RequiresPlugins {
				if Slugify(r) == sp.Slug {
					reqByInst = append(reqByInst, other.Slug)
					if p.IsPluginActive(tid, other.Slug) {
						reqByAct = append(reqByAct, other.Slug)
					}
				}
			}
		}
		cyc, hasCyc := findCycleFrom(sp.Slug)
		out[sp.Slug] = PluginDependencyNode{
			Slug:                sp.Slug,
			Name:                sp.Name,
			Active:              p.IsPluginActive(tid, sp.Slug),
			Requires:            reqs,
			MissingOrInactive:   missing,
			RequiredByActive:    reqByAct,
			RequiredByInstalled: reqByInst,
			HasCycle:            hasCyc,
			CyclePath:           cyc,
		}
	}
	return out
}

// TopologicalPluginActivationOrder orders a candidate slice of plugin slugs so prerequisites activate
// before dependents (Kahn/DFS post-order), returning ErrPluginDependencyCycle if a cycle exists among them.
func (p *Panel) TopologicalPluginActivationOrder(tenantID string, slugs []string) ([]string, error) {
	graph := p.ResolvePluginDependencyGraph(tenantID)
	selected := make(map[string]bool, len(slugs))
	cleanList := make([]string, 0, len(slugs))
	for _, raw := range slugs {
		s := Slugify(raw)
		if s != "" && !selected[s] {
			selected[s] = true
			cleanList = append(cleanList, s)
		}
	}
	for _, s := range cleanList {
		if node, ok := graph[s]; ok && node.HasCycle {
			return nil, fmt.Errorf("%w: %s", ErrPluginDependencyCycle, strings.Join(node.CyclePath, " -> "))
		}
	}

	visited := make(map[string]int)
	var ordered []string
	var visit func(s string) error
	visit = func(s string) error {
		if visited[s] == 2 {
			return nil
		}
		if visited[s] == 1 {
			return fmt.Errorf("%w: involving %q", ErrPluginDependencyCycle, s)
		}
		visited[s] = 1
		if node, ok := graph[s]; ok {
			for _, dep := range node.Requires {
				if selected[dep] {
					if err := visit(dep); err != nil {
						return err
					}
				}
			}
		}
		visited[s] = 2
		ordered = append(ordered, s)
		return nil
	}
	for _, s := range cleanList {
		if err := visit(s); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

// CheckPluginCanActivate validates that `slug` has zero circular dependencies and all transitive `RequiresPlugins` are active.
func (p *Panel) CheckPluginCanActivate(tenantID, slug string) error {
	graph := p.ResolvePluginDependencyGraph(tenantID)
	s := Slugify(slug)
	node, ok := graph[s]
	if !ok {
		return nil
	}
	if node.HasCycle {
		return fmt.Errorf("%w: %s", ErrPluginDependencyCycle, strings.Join(node.CyclePath, " -> "))
	}
	if len(node.MissingOrInactive) > 0 {
		return fmt.Errorf("%w: cannot activate %q because required plugin(s) [%s] are missing or inactive",
			ErrConflict, node.Name, strings.Join(node.MissingOrInactive, ", "))
	}
	return nil
}

// CheckPluginCanDelete enforces WordPress 6.5+ deletion lock when another installed plugin declares `slug` in `RequiresPlugins`.
func (p *Panel) CheckPluginCanDelete(tenantID, slug string) error {
	graph := p.ResolvePluginDependencyGraph(tenantID)
	s := Slugify(slug)
	node, ok := graph[s]
	if !ok {
		return nil
	}
	if len(node.RequiredByInstalled) > 0 {
		return fmt.Errorf("%w: cannot delete %q because installed plugin(s) [%s] require it",
			ErrConflict, node.Name, strings.Join(node.RequiredByInstalled, ", "))
	}
	return nil
}

// ============================================================================
// V31 Suite 3: WordPress 6.7+ REST Block Renderer (`/wp/v2/block-renderer/{name}`),
// Unified Search (`/wp/v2/search`) & Headless Batch API (`/wp-json/batch/v1`)
// ============================================================================

// RenderDynamicBlockPreviewHTML renders a single Gutenberg or RawGo Studio block server-side
// for `/wp-json/wp/v2/block-renderer/{name}` (supporting `core/latest-posts`, `query_loop`,
// `synced_block`, `core/block`, `core/navigation`, `wp_accordion`, `wp_tabs`, and custom blocks).
func (p *Panel) RenderDynamicBlockPreviewHTML(ctx context.Context, tenantID, siteURL, blockName, postID string, attrs map[string]string) (string, error) {
	tid := strings.TrimSpace(tenantID)
	normName := strings.ToLower(strings.TrimSpace(blockName))
	if attrs == nil {
		attrs = make(map[string]string)
	}

	// Normalize core/* aliases to RawGo Studio block types
	mappedType := normName
	switch normName {
	case "core/latest-posts", "core/query", "rawgo/query-loop":
		mappedType = "query_loop"
	case "core/block", "rawgo/synced-block":
		mappedType = "synced_block"
	case "core/navigation", "rawgo/navigation":
		navSlug := firstNonEmpty(attrs["ref"], attrs["slug"], "primary")
		if wpNav, ok := p.GetWPNavigation(tid, navSlug); ok {
			return `<nav class="wp-block-navigation" data-wp-interactive="core/navigation" aria-label="` + html.EscapeString(wpNav.Title) + `">` +
				RenderWPNavigationInnerHTML("wp-preview-nav-"+wpNav.Slug, wpNav.Items, "/", wpNav.OverlayMenu) + `</nav>`, nil
		}
		if menu, ok := p.ResolveMenuForLocation(tid, navSlug); ok && len(menu.Items) > 0 {
			return `<nav class="wp-block-navigation" aria-label="` + html.EscapeString(menu.Title) + `">` +
				RenderWPNavigationInnerHTML("wp-preview-nav-classic", menu.Items, "/", "mobile") + `</nav>`, nil
		}
		return `<nav class="wp-block-navigation"></nav>`, nil
	case "core/accordion", "rawgo/accordion":
		mappedType = "wp_accordion"
	case "core/tabs", "rawgo/tabs":
		mappedType = "wp_tabs"
	default:
		if idx := strings.LastIndexByte(mappedType, '/'); idx >= 0 {
			mappedType = strings.ReplaceAll(mappedType[idx+1:], "-", "_")
		} else {
			mappedType = strings.ReplaceAll(mappedType, "-", "_")
		}
	}

	p.mu.RLock()
	customSpecs := make(map[string]CustomBlockSpec, len(p.customBlocks))
	for k, v := range p.customBlocks {
		customSpecs[k] = v
	}
	_, isCustom := customSpecs[mappedType]
	p.mu.RUnlock()

	knownCore := slices.Contains([]string{
		"paragraph", "heading", "quote", "code", "list", "callout", "image", "divider", "table", "button", "columns", "markdown",
	}, mappedType)
	if !isCustom && !knownCore {
		return "", ErrNotFound
	}

	blk := ContentBlock{
		ID:      "preview_blk",
		Type:    mappedType,
		Text:    firstNonEmpty(attrs["content"], attrs["text"]),
		URL:     attrs["url"],
		Alt:     attrs["alt"],
		Caption: attrs["caption"],
		Tone:    attrs["tone"],
		Attrs:   attrs,
	}
	if lvl, err := strconv.Atoi(attrs["level"]); err == nil && lvl >= 1 && lvl <= 6 {
		blk.Level = lvl
	}

	rawHTML, err := RenderBlocksHTMLWithCustom(ctx, []ContentBlock{blk}, customSpecs)
	if err != nil {
		return "", err
	}
	expanded := p.ExpandSyncedBlocksHTML(ctx, tid, siteURL, rawHTML)
	expanded = p.ExpandCoreShortcodesHTML(ctx, tid, expanded)
	expanded = p.ExpandEmbedShortcodesHTML(ctx, tid, siteURL, expanded)
	expanded = p.ExpandInteractiveBlocksHTML(ctx, tid, siteURL, expanded)
	if strings.TrimSpace(postID) != "" {
		if ci, _, gErr := p.GetContent(tid, "post", postID); gErr == nil {
			ci.Blocks = []ContentBlock{blk}
			ci.RenderedHTML = expanded
			expanded = p.ExpandFootnotesHTML(ci, p.RenderItemBodyWithBlockBindings(ctx, tid, siteURL, ci))
		}
	}
	return strings.TrimSpace(expanded), nil
}

// WPRESTSearchHit models a single unified `/wp-json/wp/v2/search` result item.
type WPRESTSearchHit struct {
	ID      any            `json:"id"`
	Title   string         `json:"title"`
	URL     string         `json:"url"`
	Type    string         `json:"type"`    // post | term | post-format
	Subtype string         `json:"subtype"` // post, page, category, tag, standard, aside, ...
	Links   map[string]any `json:"_links"`
}

// ExecuteWPRESTSearch implements WordPress `WP_REST_Search_Controller` across `post`, `term`, and `post-format`.
func (p *Panel) ExecuteWPRESTSearch(tenantID, siteURL, restBaseURL, searchQ, searchType, subtypeCSV string) []WPRESTSearchHit {
	tid := strings.TrimSpace(tenantID)
	qLow := strings.ToLower(strings.TrimSpace(searchQ))
	sType := strings.ToLower(strings.TrimSpace(searchType))
	if sType == "" {
		sType = "post"
	}

	var allowedSubtypes []string
	for _, tok := range strings.FieldsFunc(subtypeCSV, func(r rune) bool { return r == ',' || r == ' ' }) {
		clean := Slugify(tok)
		if clean != "" && clean != "any" {
			allowedSubtypes = append(allowedSubtypes, clean)
		}
	}
	allowSub := func(sub string) bool {
		return len(allowedSubtypes) == 0 || slices.Contains(allowedSubtypes, Slugify(sub))
	}

	var hits []WPRESTSearchHit
	trimmedSite := strings.TrimRight(siteURL, "/")

	switch sType {
	case "term":
		for _, tx := range p.Taxonomies() {
			if !boolPtrOrTrue(tx.Public) || !allowSub(tx.Slug) {
				continue
			}
			restBase := tx.Slug
			if tx.Slug == "category" {
				restBase = "categories"
			} else if tx.Slug == "tag" {
				restBase = "tags"
			}
			for _, tm := range p.ListTerms(tid, tx.Slug) {
				if qLow != "" && !strings.Contains(strings.ToLower(tm.Name+" "+tm.Description+" "+tm.Slug), qLow) {
					continue
				}
				termURL := fmt.Sprintf("%s/%s/%s", trimmedSite, tx.Slug, url.PathEscape(tm.Slug))
				hits = append(hits, WPRESTSearchHit{
					ID:      tm.ID,
					Title:   tm.Name,
					URL:     termURL,
					Type:    "term",
					Subtype: tx.Slug,
					Links: map[string]any{
						"self":  []map[string]any{{"embeddable": true, "href": fmt.Sprintf("%s/wp/v2/%s/%s", restBaseURL, restBase, url.PathEscape(tm.ID))}},
						"about": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/taxonomies/%s", restBaseURL, url.PathEscape(tx.Slug))}},
					},
				})
			}
		}

	case "post-format":
		formats := []string{"standard", "aside", "chat", "gallery", "link", "image", "quote", "status", "video", "audio"}
		for _, pf := range formats {
			if !allowSub(pf) {
				continue
			}
			if qLow != "" && !strings.Contains(pf, qLow) {
				continue
			}
			hits = append(hits, WPRESTSearchHit{
				ID:      pf,
				Title:   strings.ToUpper(pf[:1]) + pf[1:],
				URL:     fmt.Sprintf("%s/type/%s", trimmedSite, pf),
				Type:    "post-format",
				Subtype: pf,
				Links: map[string]any{
					"collection": []map[string]any{{"href": restBaseURL + "/wp/v2/search"}},
				},
			})
		}

	default: // "post" across all public post types (`post`, `page`, CPTs)
		var items []ContentItem
		for _, ct := range p.ContentTypes() {
			if !boolPtrOrTrue(ct.Public) || !allowSub(ct.Slug) {
				continue
			}
			items = append(items, p.listPublicDeliverableContent(tid, ct.Slug, qLow)...)
		}
		sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
		for _, it := range items {
			restBase := it.Type
			if it.Type == "post" {
				restBase = "posts"
			} else if it.Type == "page" {
				restBase = "pages"
			}
			hits = append(hits, WPRESTSearchHit{
				ID:      it.ID,
				Title:   it.Title,
				URL:     p.ContentPermalinkURL(trimmedSite, tid, it),
				Type:    "post",
				Subtype: it.Type,
				Links: map[string]any{
					"self":  []map[string]any{{"embeddable": true, "href": fmt.Sprintf("%s/wp/v2/%s/%s", restBaseURL, restBase, url.PathEscape(it.ID))}},
					"about": []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/types/%s", restBaseURL, url.PathEscape(it.Type))}},
				},
			})
		}
	}
	return hits
}

// MaxWPRESTBatchRequests matches WordPress 5.6+ `WP_REST_Server` default `maxItems = 25` cap.
const MaxWPRESTBatchRequests = 25

type wpBatchRequestItem struct {
	Method  string         `json:"method"`
	Path    string         `json:"path"`
	Headers map[string]any `json:"headers,omitempty"`
	Body    any            `json:"body,omitempty"`
}

// serveWPRESTBatchV1HTTP executes `POST /wp-json/batch/v1` sub-requests in-process with bounded `maxItems = 25`,
// propagating caller credentials (`Authorization`, `Cookie`, `X-WP-Nonce`) and returning `207 Multi-Status`.
func (p *Panel) serveWPRESTBatchV1HTTP(w http.ResponseWriter, r *http.Request, siteURL, fixedTenantID, restBaseURL string) {
	if r.Method != http.MethodPost {
		writeWPRESTError(w, http.StatusMethodNotAllowed, "rest_no_route", "Batch endpoint requires POST.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	defer r.Body.Close()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", err.Error())
		return
	}
	var payload struct {
		Validation string               `json:"validation"`
		Requests   []wpBatchRequestItem `json:"requests"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_json", "Invalid batch JSON payload.")
		return
	}
	if len(payload.Requests) == 0 {
		writeWPRESTError(w, http.StatusBadRequest, "rest_missing_callback_param", "Missing parameter(s): requests")
		return
	}
	if len(payload.Requests) > MaxWPRESTBatchRequests {
		writeWPRESTError(w, http.StatusBadRequest, "rest_batch_max_items_exceeded",
			fmt.Sprintf("Batch requests cannot exceed %d items.", MaxWPRESTBatchRequests))
		return
	}

	// V39: `validation` enum, Strict method enum, `allow_batch` route policy & `require-all-valid` pre-validation.
	validation := strings.TrimSpace(payload.Validation)
	if validation != "" && validation != "normal" && validation != "require-all-valid" {
		writeWPRESTError(w, http.StatusBadRequest, "rest_invalid_param", "validation is not one of require-all-valid and normal.")
		return
	}
	batchPolicy := p.GetWPRESTBatchPolicy()
	batchAllowed := p.wpBatchAllowedRouteSet(batchPolicy)
	// V40: a batch costs one rate-limit token per sub-request (the envelope request already paid one).
	if extra := float64(len(payload.Requests) - 1); extra > 0 {
		chargePr, _, _ := p.resolveWPRESTCaller(r)
		if p.enforceRESTRateLimits(w, r, nil, "/batch/v1", "ip", extra) || p.enforceRESTRateLimits(w, r, chargePr, "/batch/v1", "principal", extra) {
			return
		}
	}
	if batchPolicy.Strict {
		for i, sub := range payload.Requests {
			m := strings.ToUpper(firstNonEmpty(strings.TrimSpace(sub.Method), http.MethodPost))
			if status, code, msg := checkWPBatchRoute(batchPolicy, map[string]bool{}, i, m, ""); status != 0 && code == "rest_invalid_param" {
				writeWPRESTError(w, status, code, msg)
				return
			}
		}
	}
	if validation == "require-all-valid" {
		callerPr, viaAppPW, _ := p.resolveWPRESTCaller(r)
		ctMap := make(map[string]bool)
		for _, ct := range p.ContentTypes() {
			ctMap[Slugify(ct.Slug)] = true
		}
		validations := make([]any, len(payload.Requests))
		invalid := false
		for i, sub := range payload.Requests {
			m := strings.ToUpper(firstNonEmpty(strings.TrimSpace(sub.Method), http.MethodPost))
			sp := "/" + strings.TrimLeft(strings.TrimSpace(sub.Path), "/")
			if strings.HasPrefix(sp, "/batch/") || sp == "/batch" {
				validations[i] = wpBatchErrorEnvelope(http.StatusBadRequest, "rest_batch_not_allowed", "Nested batch requests are not allowed.")
				invalid = true
				continue
			}
			if status, code, msg := p.preflightWPBatchSubRequest(r.Context(), callerPr, viaAppPW, fixedTenantID, batchPolicy, batchAllowed, ctMap, i, m, sp, sub.Body); status != 0 {
				validations[i] = wpBatchErrorEnvelope(status, code, msg)
				invalid = true
			}
		}
		if invalid {
			writeWPRESTJSON(w, http.StatusMultiStatus, map[string]any{"failed": "validation", "responses": validations})
			return
		}
	}

	responses := make([]any, len(payload.Requests))
	failed := false
	for i, sub := range payload.Requests {
		method := strings.ToUpper(strings.TrimSpace(sub.Method))
		if method == "" {
			method = http.MethodPost
		}
		subPath := strings.TrimSpace(sub.Path)
		if !strings.HasPrefix(subPath, "/") {
			subPath = "/" + subPath
		}
		// Prevent recursive `/batch/v1` nesting!
		if strings.HasPrefix(subPath, "/batch/") || subPath == "/batch" {
			responses[i] = map[string]any{
				"status": http.StatusBadRequest,
				"body": map[string]any{
					"code":    "rest_batch_not_allowed",
					"message": "Nested batch requests are not allowed.",
				},
			}
			failed = true
			continue
		}
		if status, code, msg := checkWPBatchRoute(batchPolicy, batchAllowed, i, method, subPath); status != 0 {
			responses[i] = wpBatchErrorEnvelope(status, code, msg)
			failed = true
			continue
		}

		var bodyBytes []byte
		if sub.Body != nil {
			switch bVal := sub.Body.(type) {
			case string:
				bodyBytes = []byte(bVal)
			default:
				bodyBytes, _ = json.Marshal(bVal)
			}
		}

		subReq, reqErr := http.NewRequestWithContext(context.WithValue(r.Context(), restBatchSubRequestKey{}, true), method, "http://127.0.0.1/wp-json"+subPath, bytes.NewReader(bodyBytes))
		if reqErr != nil {
			failed = true
			responses[i] = map[string]any{
				"status": http.StatusBadRequest,
				"body":   map[string]any{"code": "rest_invalid_param", "message": reqErr.Error()},
			}
			continue
		}
		// Inherit auth/session headers from parent batch request unless overridden
		for _, hdrName := range []string{"Authorization", "Cookie", "X-WP-Nonce", "User-Agent"} {
			if v := r.Header.Get(hdrName); v != "" {
				subReq.Header.Set(hdrName, v)
			}
		}
		if len(bodyBytes) > 0 {
			subReq.Header.Set("Content-Type", "application/json")
		}
		for hk, hv := range sub.Headers {
			switch tv := hv.(type) {
			case string:
				subReq.Header.Set(hk, tv)
			case []any:
				if len(tv) > 0 {
					subReq.Header.Set(hk, fmt.Sprint(tv[0]))
				}
			}
		}

		// Strip optional query string into subReq.URL.RawQuery before passing clean path to serveWPRESTSubpathHTTP
		cleanSubPath := subPath
		if qIdx := strings.IndexByte(subPath, '?'); qIdx >= 0 {
			cleanSubPath = subPath[:qIdx]
			subReq.URL.RawQuery = subPath[qIdx+1:]
		}

		rec := newV31BatchSubResponseRecorder()
		p.serveWPRESTSubpathHTTP(rec, subReq, siteURL, fixedTenantID, restBaseURL, cleanSubPath)

		var parsedBody any
		if len(bytes.TrimSpace(rec.body.Bytes())) > 0 {
			if json.Unmarshal(rec.body.Bytes(), &parsedBody) != nil {
				parsedBody = rec.body.String()
			}
		}
		hdrMap := make(map[string]string)
		for k, vs := range rec.header {
			if len(vs) > 0 && (k == "Location" || k == "ETag" || strings.HasPrefix(k, "X-WP-")) {
				hdrMap[k] = vs[0]
			}
		}
		if rec.code >= 400 {
			failed = true
		}
		responses[i] = map[string]any{
			"status":  rec.code,
			"headers": hdrMap,
			"body":    parsedBody,
		}
	}

	writeWPRESTJSON(w, http.StatusMultiStatus, map[string]any{
		"failed":    failed,
		"responses": responses,
	})
}

type v31BatchSubResponseRecorder struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func newV31BatchSubResponseRecorder() *v31BatchSubResponseRecorder {
	return &v31BatchSubResponseRecorder{
		header: make(http.Header),
		code:   http.StatusOK,
	}
}

func (r *v31BatchSubResponseRecorder) Header() http.Header {
	return r.header
}

func (r *v31BatchSubResponseRecorder) WriteHeader(statusCode int) {
	r.code = statusCode
}

func (r *v31BatchSubResponseRecorder) Write(p []byte) (int, error) {
	return r.body.Write(p)
}

func formatPluginForWPREST(pv PluginView, restBaseURL string) map[string]any {
	status := "inactive"
	if pv.MustUse {
		status = "must-use"
	} else if pv.DropIn {
		status = "drop-in"
	} else if pv.Active {
		status = "active"
	}
	pluginID := pv.Slug + "/" + pv.Slug
	return map[string]any{
		"plugin":           pluginID,
		"slug":             pv.Slug,
		"status":           status,
		"name":             pv.Name,
		"plugin_uri":       pv.PluginURI,
		"author":           pv.Author,
		"author_uri":       pv.AuthorURI,
		"description":      map[string]any{"raw": pv.Description, "rendered": pv.Description},
		"version":          pv.Version,
		"requires_wp":      pv.RequiresWP,
		"requires_plugins": pv.RequiresPlugins,
		"auto_update":      pv.AutoUpdate,
		"_links": map[string]any{
			"self":       []map[string]any{{"href": fmt.Sprintf("%s/wp/v2/plugins/%s", restBaseURL, url.PathEscape(pv.Slug))}},
			"collection": []map[string]any{{"href": restBaseURL + "/wp/v2/plugins"}},
		},
	}
}
