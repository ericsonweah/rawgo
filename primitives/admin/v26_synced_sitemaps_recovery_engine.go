package admin

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Synced Reusable Blocks (`wp_block`) Engine (`Appearance -> Synced Blocks`)
// ============================================================================

// SyncedBlock models a WordPress `wp_block` reusable/synced pattern.
// Updating a `"synced"` block immediately updates every post/page referencing it.
type SyncedBlock struct {
	ID          string         `json:"id"`
	TenantID    string         `json:"tenant_id,omitempty"`
	Slug        string         `json:"slug"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Category    string         `json:"category,omitempty"`
	SyncStatus  string         `json:"sync_status"` // synced (default) | unsynced
	Blocks      []ContentBlock `json:"blocks"`
	Version     int            `json:"version"`
	AuthorID    string         `json:"author_id,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// SyncedBlockInput carries create/update fields for `SaveSyncedBlock`.
type SyncedBlockInput struct {
	ID          string         `json:"id,omitempty"`
	Slug        string         `json:"slug,omitempty"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Category    string         `json:"category,omitempty"`
	SyncStatus  string         `json:"sync_status,omitempty"`
	Blocks      []ContentBlock `json:"blocks,omitempty"`
	ContentText string         `json:"content,omitempty"`
}

func v26SyncedBlocksSettingsKey(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "__wp_blocks__"
	}
	return "__wp_blocks__:" + tid
}

func (p *Panel) registerV26SyncedBlockSpec() {
	_ = p.RegisterCustomBlock(CustomBlockSpec{
		Type:        "synced_block",
		Label:       "Synced Reusable Block (wp_block)",
		Description: "Embeds a live-updating reusable wp_block by ID or slug, with optional core/pattern-overrides.",
		Render: func(_ context.Context, blk ContentBlock) (string, error) {
			ref := ""
			var ovTok string
			if blk.Attrs != nil {
				ref = firstNonEmpty(strings.TrimSpace(blk.Attrs["ref"]), strings.TrimSpace(blk.Attrs["slug"]), strings.TrimSpace(blk.Attrs["id"]))
				if rawOv := strings.TrimSpace(firstNonEmpty(blk.Attrs["overrides_json"], blk.Attrs["overrides"], blk.Attrs["content"])); rawOv != "" {
					if parsed := DecodePatternOverridesToken(rawOv); len(parsed) > 0 {
						ovTok = EncodePatternOverridesToken(parsed)
					}
				} else {
					collected := make(map[string]map[string]string)
					for k, v := range blk.Attrs {
						if strings.HasPrefix(k, "override:") || strings.HasPrefix(k, "override_") {
							rest := strings.TrimPrefix(strings.TrimPrefix(k, "override:"), "override_")
							slot, attr := rest, "text"
							if dot := strings.IndexByte(rest, '.'); dot > 0 {
								slot, attr = rest[:dot], rest[dot+1:]
							}
							slot = Slugify(slot)
							if slot != "" {
								if collected[slot] == nil {
									collected[slot] = make(map[string]string)
								}
								collected[slot][strings.ToLower(strings.TrimSpace(attr))] = v
							}
						}
					}
					if len(collected) > 0 {
						ovTok = EncodePatternOverridesToken(collected)
					}
				}
			}
			if ref == "" {
				ref = strings.TrimSpace(blk.Text)
			}
			if ref == "" {
				return "", nil
			}
			if ovTok != "" {
				return fmt.Sprintf(`[wp_block id="%s" overrides="%s"]`, html.EscapeString(ref), html.EscapeString(ovTok)), nil
			}
			return fmt.Sprintf(`[wp_block id="%s"]`, html.EscapeString(ref)), nil
		},
	})
}

func (p *Panel) loadSyncedBlocksMap(tenantID string) map[string]SyncedBlock {
	out := make(map[string]SyncedBlock)
	if p == nil || p.cms == nil {
		return out
	}
	key := v26SyncedBlocksSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["blocks_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (p *Panel) saveSyncedBlocksMap(tenantID string, m map[string]SyncedBlock) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	key := v26SyncedBlocksSettingsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"blocks_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// ListSyncedBlocks returns all `wp_block` Synced Reusable Blocks for tenantID sorted newest-updated first.
func (p *Panel) ListSyncedBlocks(tenantID, search string) []SyncedBlock {
	m := p.loadSyncedBlocksMap(tenantID)
	needle := strings.ToLower(strings.TrimSpace(search))
	out := make([]SyncedBlock, 0, len(m))
	for _, sb := range m {
		if needle != "" &&
			!strings.Contains(strings.ToLower(sb.Title), needle) &&
			!strings.Contains(strings.ToLower(sb.Slug), needle) &&
			!strings.Contains(strings.ToLower(sb.Description), needle) {
			continue
		}
		out = append(out, sb)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].Title < out[j].Title
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

// GetSyncedBlock retrieves a `wp_block` by ID or slug.
func (p *Panel) GetSyncedBlock(tenantID, idOrSlug string) (SyncedBlock, bool) {
	tok := strings.TrimSpace(idOrSlug)
	if tok == "" {
		return SyncedBlock{}, false
	}
	m := p.loadSyncedBlocksMap(tenantID)
	if sb, ok := m[tok]; ok {
		return sb, true
	}
	wantSlug := Slugify(tok)
	for _, sb := range m {
		if sb.Slug == wantSlug {
			return sb, true
		}
	}
	return SyncedBlock{}, false
}

// SaveSyncedBlock creates or updates a `wp_block` Synced Reusable Block, incrementing its version
// and automatically updating every post/page referencing it on next render.
func (p *Panel) SaveSyncedBlock(ctx context.Context, pr *Principal, in SyncedBlockInput) (SyncedBlock, error) {
	if err := p.checkCapability(ctx, pr, "wp_block.save", "synced-blocks", "edit_posts"); err != nil {
		return SyncedBlock{}, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		ve := &ValidationError{}
		ve.Add("title", "Synced block title is required")
		return SyncedBlock{}, ve
	}
	slug := Slugify(in.Slug)
	if slug == "" {
		slug = Slugify(title)
	}
	if slug == "" {
		slug = "synced-block"
	}
	syncStatus := "synced"
	if strings.EqualFold(strings.TrimSpace(in.SyncStatus), "unsynced") {
		syncStatus = "unsynced"
	}

	blks := slices.Clone(in.Blocks)
	if len(blks) == 0 && strings.TrimSpace(in.ContentText) != "" {
		for _, para := range strings.Split(strings.ReplaceAll(strings.TrimSpace(in.ContentText), "\r\n", "\n"), "\n\n") {
			if pt := strings.TrimSpace(para); pt != "" {
				blks = append(blks, ContentBlock{Type: "paragraph", Text: pt})
			}
		}
	}
	if len(blks) == 0 {
		blks = []ContentBlock{{Type: "paragraph", Text: title}}
	}
	p.mu.RLock()
	customSpecs := make(map[string]CustomBlockSpec, len(p.customBlocks))
	for k, v := range p.customBlocks {
		customSpecs[k] = v
	}
	p.mu.RUnlock()
	normBlocks, err := NormalizeAndValidateBlocksWithCustom(blks, customSpecs)
	if err != nil {
		ve := &ValidationError{}
		ve.Add("blocks", err.Error())
		return SyncedBlock{}, ve
	}

	tid := effectiveTenantID(pr, true)
	m := p.loadSyncedBlocksMap(tid)
	now := time.Now().UTC()

	var existing *SyncedBlock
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

	var out SyncedBlock
	if existing != nil {
		out = *existing
		out.Title = title
		out.Slug = slug
		out.Description = strings.TrimSpace(in.Description)
		out.Category = firstNonEmpty(Slugify(in.Category), existing.Category, "reusable")
		out.SyncStatus = syncStatus
		out.Blocks = normBlocks
		out.Version = existing.Version + 1
		out.UpdatedAt = now
	} else {
		actor := ""
		if pr != nil {
			actor = pr.ID
		}
		out = SyncedBlock{
			ID:          newRandomID("wpblk"),
			TenantID:    tid,
			Slug:        slug,
			Title:       title,
			Description: strings.TrimSpace(in.Description),
			Category:    firstNonEmpty(Slugify(in.Category), "reusable"),
			SyncStatus:  syncStatus,
			Blocks:      normBlocks,
			Version:     1,
			AuthorID:    actor,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
	}
	m[out.ID] = out
	if err := p.saveSyncedBlocksMap(tid, m); err != nil {
		return SyncedBlock{}, err
	}
	p.v10InvalidateTags(ctx, []string{"site", "wp_block:" + out.ID, "wp_block:" + out.Slug})
	_ = p.recordAudit(ctx, pr, "wp_block.saved", "wp_block", out.ID, fmt.Sprintf("Saved synced block %q (v%d)", out.Title, out.Version), nil)
	return out, nil
}

// DeleteSyncedBlock removes a `wp_block` by ID or slug.
func (p *Panel) DeleteSyncedBlock(ctx context.Context, pr *Principal, idOrSlug string) error {
	if err := p.checkCapability(ctx, pr, "wp_block.delete", "synced-blocks", "edit_posts"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	sb, ok := p.GetSyncedBlock(tid, idOrSlug)
	if !ok {
		return ErrNotFound
	}
	m := p.loadSyncedBlocksMap(tid)
	delete(m, sb.ID)
	if err := p.saveSyncedBlocksMap(tid, m); err != nil {
		return err
	}
	p.v10InvalidateTags(ctx, []string{"site", "wp_block:" + sb.ID, "wp_block:" + sb.Slug})
	return p.recordAudit(ctx, pr, "wp_block.deleted", "wp_block", sb.ID, fmt.Sprintf("Deleted synced block %q", sb.Title), nil)
}

// ExportSyncedBlockPortableJSON exports a `wp_block` in WordPress Reusable Block `.json` portable format (`__file: "wp_block"`).
func (p *Panel) ExportSyncedBlockPortableJSON(tenantID, idOrSlug string) ([]byte, error) {
	sb, ok := p.GetSyncedBlock(tenantID, idOrSlug)
	if !ok {
		return nil, ErrNotFound
	}
	var plainParts []string
	for _, blk := range sb.Blocks {
		if blk.Text != "" {
			plainParts = append(plainParts, blk.Text)
		}
	}
	payload := map[string]any{
		"__file":      "wp_block",
		"title":       sb.Title,
		"slug":        sb.Slug,
		"description": sb.Description,
		"syncStatus":  sb.SyncStatus,
		"content":     strings.Join(plainParts, "\n\n"),
		"blocks":      sb.Blocks,
	}
	return json.MarshalIndent(payload, "", "  ")
}

// ImportSyncedBlockPortableJSON imports a WordPress Reusable Block `.json` (`__file: "wp_block"`) payload.
func (p *Panel) ImportSyncedBlockPortableJSON(ctx context.Context, pr *Principal, rawJSON []byte) (SyncedBlock, error) {
	var env struct {
		File        string         `json:"__file"`
		Title       string         `json:"title"`
		Slug        string         `json:"slug"`
		Description string         `json:"description"`
		SyncStatus  string         `json:"syncStatus"`
		Content     string         `json:"content"`
		Blocks      []ContentBlock `json:"blocks"`
	}
	if err := json.Unmarshal(rawJSON, &env); err != nil {
		return SyncedBlock{}, fmt.Errorf("invalid wp_block JSON: %w", err)
	}
	if env.File != "" && env.File != "wp_block" {
		return SyncedBlock{}, fmt.Errorf("expected __file=\"wp_block\", got %q", env.File)
	}
	return p.SaveSyncedBlock(ctx, pr, SyncedBlockInput{
		Title:       env.Title,
		Slug:        env.Slug,
		Description: env.Description,
		SyncStatus:  firstNonEmpty(env.SyncStatus, "synced"),
		Blocks:      env.Blocks,
		ContentText: env.Content,
	})
}

var (
	wpBlockShortcodeRe = regexp.MustCompile(`(?is)\[(?:wp_block|reusable_block)([^\]]*)/?\]`)
	wpBlockCommentRe   = regexp.MustCompile(`(?is)(?:<!--|&lt;!--)\s*wp:block\s+(.+?)\s*/(?:-->|--&gt;)`)
)

// CountSyncedBlockUsages counts how many non-trashed ContentItems reference each SyncedBlock (keyed by SyncedBlock.ID).
func (p *Panel) CountSyncedBlockUsages(tenantID string) map[string]int {
	counts := make(map[string]int)
	blocks := p.ListSyncedBlocks(tenantID, "")
	if len(blocks) == 0 {
		return counts
	}
	for _, it := range p.ListContent(tenantID, "", "", "") {
		hay := it.RenderedHTML
		for _, blk := range it.Blocks {
			if blk.Type == "synced_block" && blk.Attrs != nil {
				hay += " " + blk.Attrs["ref"] + " " + blk.Attrs["slug"] + " " + blk.Attrs["id"]
			}
			hay += " " + blk.Text
		}
		for _, sb := range blocks {
			if strings.Contains(hay, sb.ID) || (sb.Slug != "" && strings.Contains(hay, sb.Slug)) {
				counts[sb.ID]++
			}
		}
	}
	return counts
}

// ExpandSyncedBlocksHTML expands `[wp_block id="..."]`, `[reusable_block slug="..."]`, `synced_block` blocks,
// and `<!-- wp:block {"ref":"..."} /-->` comments into the latest live HTML of the referenced `wp_block`
// (with bounded depth = 4 and cycle prevention).
func (p *Panel) ExpandSyncedBlocksHTML(ctx context.Context, tenantID, siteURL, rawHTML string) string {
	return p.expandSyncedBlocksBounded(ctx, tenantID, siteURL, rawHTML, 0, make(map[string]bool))
}

func (p *Panel) expandSyncedBlocksBounded(ctx context.Context, tenantID, siteURL, rawHTML string, depth int, visited map[string]bool) string {
	if depth >= 4 || (!strings.Contains(rawHTML, "wp_block") && !strings.Contains(rawHTML, "reusable_block") && !strings.Contains(rawHTML, "wp:block")) {
		return rawHTML
	}
	normalized := normalizeEscapedShortcodeBrackets(rawHTML)

	renderRef := func(ref string, overrides map[string]map[string]string) string {
		cleanRef := strings.TrimSpace(ref)
		if cleanRef == "" {
			return ""
		}
		sb, ok := p.GetSyncedBlock(tenantID, cleanRef)
		if !ok || visited[sb.ID] {
			return ""
		}
		nextVisited := make(map[string]bool, len(visited)+1)
		for k, v := range visited {
			nextVisited[k] = v
		}
		nextVisited[sb.ID] = true

		effectiveBlocks := ApplyPatternOverridesToBlocks(sb, overrides)
		// V39: block-type hooks (`blockHooks`) apply inside synced patterns (`core/block` container).
		if hooked, ok := p.ApplyBlockTypeHooks(BlockHookContext{TenantID: tenantID, Kind: "pattern", TargetKey: "pattern:" + sb.Slug, Container: "core/block"}, effectiveBlocks); ok {
			effectiveBlocks = hooked
		}
		inner := RenderBlocksHTML(effectiveBlocks)
		inner = p.ExpandCoreShortcodesHTML(ctx, tenantID, inner)
		inner = p.ExpandEmbedShortcodesHTML(ctx, tenantID, siteURL, inner)
		inner = p.expandSyncedBlocksBounded(ctx, tenantID, siteURL, inner, depth+1, nextVisited)
		return fmt.Sprintf(`<div class="wp-block-synced wp-block-%s" data-wp-block="%s">%s</div>`,
			html.EscapeString(sb.Slug), html.EscapeString(sb.ID), inner)
	}

	out := wpBlockCommentRe.ReplaceAllStringFunc(normalized, func(full string) string {
		sub := wpBlockCommentRe.FindStringSubmatch(full)
		if len(sub) < 2 {
			return ""
		}
		var payload map[string]any
		if json.Unmarshal([]byte(html.UnescapeString(sub[1])), &payload) != nil {
			return ""
		}
		ref := strings.TrimSpace(fmt.Sprint(payload["ref"]))
		var overrides map[string]map[string]string
		if rawContent, hasC := payload["content"]; hasC && rawContent != nil {
			if bJSON, err := json.Marshal(rawContent); err == nil {
				overrides = DecodePatternOverridesToken(string(bJSON))
			}
		} else if rawOv, hasO := payload["overrides"]; hasO && rawOv != nil {
			if bJSON, err := json.Marshal(rawOv); err == nil {
				overrides = DecodePatternOverridesToken(string(bJSON))
			}
		}
		return renderRef(ref, overrides)
	})
	out = wpBlockShortcodeRe.ReplaceAllStringFunc(out, func(full string) string {
		sub := wpBlockShortcodeRe.FindStringSubmatch(full)
		if len(sub) < 2 {
			return ""
		}
		attrs := parseShortcodeAttrs(sub[1])
		ref := firstNonEmpty(attrs["id"], attrs["ref"], attrs["slug"])
		overrides := DecodePatternOverridesToken(attrs["overrides"])
		return renderRef(ref, overrides)
	})
	return shortcodeUnautopRe.ReplaceAllString(out, "$1")
}

// ============================================================================
// 2. WordPress 5.5+ Hierarchical XML Sitemaps Index (`wp-sitemap.xml` & `.xsl`)
// ============================================================================

// DefaultWPSitemapMaxURLs is WordPress 5.5+ core's per-sitemap pagination limit (`wp_sitemaps_get_max_urls`).
const DefaultWPSitemapMaxURLs = 2000

// IsWPSitemapsEnabled reports whether XML sitemaps are publicly served (`!DiscourageSearchEngines`).
func (p *Panel) IsWPSitemapsEnabled(tenantID string) bool {
	return !p.GetReadingSettings(tenantID).DiscourageSearchEngines
}

type wpSitemapEntry struct {
	Loc     string
	LastMod string
}

func paginateSitemapEntries(entries []wpSitemapEntry, page, maxPerPage int) ([]wpSitemapEntry, int) {
	if maxPerPage <= 0 {
		maxPerPage = DefaultWPSitemapMaxURLs
	}
	total := len(entries)
	if total == 0 {
		return nil, 0
	}
	totalPages := (total + maxPerPage - 1) / maxPerPage
	if page < 1 || page > totalPages {
		return nil, totalPages
	}
	start := (page - 1) * maxPerPage
	end := min(total, start+maxPerPage)
	return entries[start:end], totalPages
}

func (p *Panel) collectPostTypeSitemapEntries(siteURL, tenantID, cType string) []wpSitemapEntry {
	items := p.listPublicDeliverableContent(tenantID, cType, "")
	if len(items) == 0 {
		return nil
	}
	base := normalizeSiteBaseURL(siteURL)
	out := make([]wpSitemapEntry, 0, len(items))
	for _, it := range items {
		out = append(out, wpSitemapEntry{
			Loc:     p.ContentPermalinkURL(base, tenantID, it),
			LastMod: it.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	return out
}

func (p *Panel) collectTaxonomySitemapEntries(siteURL, tenantID, taxSlug string) []wpSitemapEntry {
	terms := p.ListTerms(tenantID, taxSlug)
	if len(terms) == 0 {
		return nil
	}
	usage := p.CountTermUsage(tenantID)
	base := normalizeSiteBaseURL(siteURL)
	var out []wpSitemapEntry
	for _, tm := range terms {
		if usage[tm.ID] <= 0 {
			continue
		}
		out = append(out, wpSitemapEntry{
			Loc: base + p.FormatConfiguredTermArchivePath(tenantID, taxSlug, tm.Slug),
		})
	}
	return out
}

func (p *Panel) collectUsersSitemapEntries(siteURL, tenantID string) []wpSitemapEntry {
	posts := p.listPublicDeliverableContent(tenantID, "post", "")
	if len(posts) == 0 {
		return nil
	}
	latestByAuthor := make(map[string]time.Time)
	for _, pt := range posts {
		if pt.AuthorID == "" {
			continue
		}
		if cur, ok := latestByAuthor[pt.AuthorID]; !ok || pt.UpdatedAt.After(cur) {
			latestByAuthor[pt.AuthorID] = pt.UpdatedAt
		}
	}
	base := normalizeSiteBaseURL(siteURL)
	authors := make([]string, 0, len(latestByAuthor))
	for aid := range latestByAuthor {
		authors = append(authors, aid)
	}
	sort.Strings(authors)
	out := make([]wpSitemapEntry, 0, len(authors))
	for _, aid := range authors {
		slug := aid
		if p.cms != nil {
			p.cms.mu.RLock()
			if u, ok := p.cms.Users[aid]; ok && u.Username != "" {
				slug = u.Username
			}
			p.cms.mu.RUnlock()
		}
		out = append(out, wpSitemapEntry{
			Loc:     base + "/author/" + url.PathEscape(slug),
			LastMod: latestByAuthor[aid].UTC().Format(time.RFC3339),
		})
	}
	return out
}

// RenderWPSitemapIndexXML generates WordPress 5.5+ `/wp-sitemap.xml` (`<sitemapindex>`).
func (p *Panel) RenderWPSitemapIndexXML(siteURL, tenantID string, maxPerPage int) (string, bool) {
	if !p.IsWPSitemapsEnabled(tenantID) {
		return "", false
	}
	if maxPerPage <= 0 {
		maxPerPage = DefaultWPSitemapMaxURLs
	}
	base := normalizeSiteBaseURL(siteURL)
	var childSitemaps []wpSitemapEntry

	// 1. Posts, Pages & Public CPTs (`wp-sitemap-posts-{subtype}-{page}.xml`)
	for _, ct := range p.ContentTypes() {
		if !boolPtrOrTrue(ct.Public) {
			continue
		}
		entries := p.collectPostTypeSitemapEntries(base, tenantID, ct.Slug)
		if len(entries) == 0 {
			continue
		}
		_, pages := paginateSitemapEntries(entries, 1, maxPerPage)
		lastMod := entries[0].LastMod
		for pg := 1; pg <= pages; pg++ {
			childSitemaps = append(childSitemaps, wpSitemapEntry{
				Loc:     fmt.Sprintf("%s/wp-sitemap-posts-%s-%d.xml", base, url.PathEscape(ct.Slug), pg),
				LastMod: lastMod,
			})
		}
	}

	// 2. Public Taxonomies (`wp-sitemap-taxonomies-{tax}-{page}.xml`)
	for _, tx := range p.Taxonomies() {
		if !boolPtrOrTrue(tx.Public) {
			continue
		}
		entries := p.collectTaxonomySitemapEntries(base, tenantID, tx.Slug)
		if len(entries) == 0 {
			continue
		}
		_, pages := paginateSitemapEntries(entries, 1, maxPerPage)
		for pg := 1; pg <= pages; pg++ {
			childSitemaps = append(childSitemaps, wpSitemapEntry{
				Loc: fmt.Sprintf("%s/wp-sitemap-taxonomies-%s-%d.xml", base, url.PathEscape(tx.Slug), pg),
			})
		}
	}

	// 3. Authors with published posts (`wp-sitemap-users-{page}.xml`)
	userEntries := p.collectUsersSitemapEntries(base, tenantID)
	if len(userEntries) > 0 {
		_, pages := paginateSitemapEntries(userEntries, 1, maxPerPage)
		for pg := 1; pg <= pages; pg++ {
			childSitemaps = append(childSitemaps, wpSitemapEntry{
				Loc:     fmt.Sprintf("%s/wp-sitemap-users-%d.xml", base, pg),
				LastMod: userEntries[0].LastMod,
			})
		}
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<?xml-stylesheet type="text/xsl" href="%s/wp-sitemap-index.xsl"?>`+"\n", xmlEscape(base))
	b.WriteString(`<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, sm := range childSitemaps {
		b.WriteString("  <sitemap>\n")
		fmt.Fprintf(&b, "    <loc>%s</loc>\n", xmlEscape(sm.Loc))
		if sm.LastMod != "" {
			fmt.Fprintf(&b, "    <lastmod>%s</lastmod>\n", xmlEscape(sm.LastMod))
		}
		b.WriteString("  </sitemap>\n")
	}
	b.WriteString("</sitemapindex>\n")
	return b.String(), true
}

// RenderWPSitemapProviderSheetXML renders one paginated child `<urlset>` (`posts`, `taxonomies`, or `users`).
func (p *Panel) RenderWPSitemapProviderSheetXML(siteURL, tenantID, provider, subtype string, page, maxPerPage int) (string, bool) {
	if !p.IsWPSitemapsEnabled(tenantID) {
		return "", false
	}
	base := normalizeSiteBaseURL(siteURL)
	var all []wpSitemapEntry
	switch provider {
	case "posts":
		all = p.collectPostTypeSitemapEntries(base, tenantID, subtype)
	case "taxonomies":
		all = p.collectTaxonomySitemapEntries(base, tenantID, subtype)
	case "users":
		all = p.collectUsersSitemapEntries(base, tenantID)
	default:
		return "", false
	}
	slice, _ := paginateSitemapEntries(all, page, maxPerPage)
	if len(slice) == 0 {
		return "", false
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<?xml-stylesheet type="text/xsl" href="%s/wp-sitemap.xsl"?>`+"\n", xmlEscape(base))
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, u := range slice {
		b.WriteString("  <url>\n")
		fmt.Fprintf(&b, "    <loc>%s</loc>\n", xmlEscape(u.Loc))
		if u.LastMod != "" {
			fmt.Fprintf(&b, "    <lastmod>%s</lastmod>\n", xmlEscape(u.LastMod))
		}
		b.WriteString("  </url>\n")
	}
	b.WriteString("</urlset>\n")
	return b.String(), true
}

// RenderWPSitemapXSL returns the human-readable XSL stylesheet for `/wp-sitemap.xsl` and `/wp-sitemap-index.xsl`.
func RenderWPSitemapXSL(siteTitle string, isIndex bool) string {
	heading := xmlEscape(firstNonEmpty(siteTitle, "XML Sitemap"))
	rowXPath := "sitemap:urlset/sitemap:url"
	colTitle := "URL"
	if isIndex {
		rowXPath = "sitemap:sitemapindex/sitemap:sitemap"
		colTitle = "Sitemap"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<xsl:stylesheet version="1.0"
  xmlns:html="http://www.w3.org/TR/REC-html40"
  xmlns:sitemap="http://www.sitemaps.org/schemas/sitemap/0.9"
  xmlns:xsl="http://www.w3.org/1999/XSL/Transform">
  <xsl:output method="html" version="1.0" encoding="UTF-8" indent="yes"/>
  <xsl:template match="/">
    <html lang="en">
      <head>
        <title>` + heading + ` — XML Sitemap</title>
        <meta name="viewport" content="width=device-width, initial-scale=1"/>
        <link rel="stylesheet" href="/assets/theme.css"/>
      </head>
      <body class="wp-block-theme-body">
        <main class="wp-block-main"><div class="wp-block-constrained">
          <h1>` + heading + ` — XML Sitemap</h1>
          <table class="cms-table">
            <thead><tr><th>` + colTitle + `</th><th>Last Modified</th></tr></thead>
            <tbody>
              <xsl:for-each select="` + rowXPath + `">
                <tr>
                  <td><a href="{sitemap:loc}"><xsl:value-of select="sitemap:loc"/></a></td>
                  <td><xsl:value-of select="sitemap:lastmod"/></td>
                </tr>
              </xsl:for-each>
            </tbody>
          </table>
        </div></main>
      </body>
    </html>
  </xsl:template>
</xsl:stylesheet>
`
}

var (
	wpSitemapPostsRe = regexp.MustCompile(`^/wp-sitemap-posts-([a-z0-9_-]+)-([0-9]+)\.xml$`)
	wpSitemapTaxRe   = regexp.MustCompile(`^/wp-sitemap-taxonomies-([a-z0-9_-]+)-([0-9]+)\.xml$`)
	wpSitemapUsersRe = regexp.MustCompile(`^/wp-sitemap-users-([0-9]+)\.xml$`)
)

// ServeWPSitemapsHTTP dispatches `/wp-sitemap.xml`, `/wp-sitemap.xsl`, `/wp-sitemap-index.xsl`,
// and paginated `/wp-sitemap-{posts|taxonomies|users}-*.xml` sheets.
func (p *Panel) ServeWPSitemapsHTTP(w http.ResponseWriter, r *http.Request, siteURL, tenantID, relPath string) bool {
	if !strings.HasPrefix(relPath, "/wp-sitemap") {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	perPage := DefaultWPSitemapMaxURLs
	if customPP, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("per_page"))); err == nil && customPP >= 1 && customPP <= DefaultWPSitemapMaxURLs {
		perPage = customPP
	}
	siteTitle, _ := p.resolveSiteIdentity(tenantID)

	if relPath == "/wp-sitemap.xsl" || relPath == "/wp-sitemap-index.xsl" {
		body := []byte(RenderWPSitemapXSL(siteTitle, relPath == "/wp-sitemap-index.xsl"))
		w.Header().Set("Content-Type", "text/xsl; charset=UTF-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
		return true
	}

	var xmlDoc string
	var ok bool
	switch {
	case relPath == "/wp-sitemap.xml":
		xmlDoc, ok = p.RenderWPSitemapIndexXML(siteURL, tenantID, perPage)
	case wpSitemapPostsRe.MatchString(relPath):
		m := wpSitemapPostsRe.FindStringSubmatch(relPath)
		pg, _ := strconv.Atoi(m[2])
		xmlDoc, ok = p.RenderWPSitemapProviderSheetXML(siteURL, tenantID, "posts", m[1], pg, perPage)
	case wpSitemapTaxRe.MatchString(relPath):
		m := wpSitemapTaxRe.FindStringSubmatch(relPath)
		pg, _ := strconv.Atoi(m[2])
		xmlDoc, ok = p.RenderWPSitemapProviderSheetXML(siteURL, tenantID, "taxonomies", m[1], pg, perPage)
	case wpSitemapUsersRe.MatchString(relPath):
		m := wpSitemapUsersRe.FindStringSubmatch(relPath)
		pg, _ := strconv.Atoi(m[1])
		xmlDoc, ok = p.RenderWPSitemapProviderSheetXML(siteURL, tenantID, "users", "", pg, perPage)
	default:
		return false
	}

	if !ok {
		http.NotFound(w, r)
		return true
	}
	rawXML := []byte(xmlDoc)
	sum := sha256.Sum256(rawXML)
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(rawXML)
	}
	return true
}

// ============================================================================
// 3. Maintenance Mode (`503`) & WordPress 5.2+ Recovery Mode Crash Guard Engine
// ============================================================================

// MaintenanceModeConfig models WordPress `.maintenance` (`wp_maintenance()`) settings.
type MaintenanceModeConfig struct {
	Enabled           bool      `json:"enabled"`
	Headline          string    `json:"headline"`
	Message           string    `json:"message"`
	RetryAfterSeconds int       `json:"retry_after_seconds"`
	UpdatedBy         string    `json:"updated_by,omitempty"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// ExtensionFaultRecord records a plugin or theme runtime fault isolated by WordPress 5.2+ Recovery Mode.
type ExtensionFaultRecord struct {
	Kind         string    `json:"kind"` // plugin | theme
	Slug         string    `json:"slug"`
	ErrorMessage string    `json:"error_message"`
	Paused       bool      `json:"paused"`
	OccurredAt   time.Time `json:"occurred_at"`
}

func v26MaintenanceSettingsKey(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "__maintenance_mode__"
	}
	return "__maintenance_mode__:" + tid
}

func v26FaultsSettingsKey(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "__recovery_faults__"
	}
	return "__recovery_faults__:" + tid
}

// GetMaintenanceMode returns the current MaintenanceModeConfig for tenantID.
func (p *Panel) GetMaintenanceMode(tenantID string) MaintenanceModeConfig {
	out := MaintenanceModeConfig{
		Enabled:           false,
		Headline:          "Briefly unavailable for scheduled maintenance.",
		Message:           "Check back in a minute.",
		RetryAfterSeconds: 600,
	}
	if p == nil || p.cms == nil {
		return out
	}
	key := v26MaintenanceSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["config_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		var decoded MaintenanceModeConfig
		if json.Unmarshal([]byte(raw), &decoded) == nil {
			if decoded.Headline == "" {
				decoded.Headline = out.Headline
			}
			if decoded.Message == "" {
				decoded.Message = out.Message
			}
			if decoded.RetryAfterSeconds <= 0 {
				decoded.RetryAfterSeconds = 600
			}
			out = decoded
		}
	}
	return out
}

// SetMaintenanceMode enables or disables Maintenance Mode (`503 Service Unavailable` + `Retry-After` for public visitors).
func (p *Panel) SetMaintenanceMode(ctx context.Context, pr *Principal, in MaintenanceModeConfig) (MaintenanceModeConfig, error) {
	if err := p.checkCapability(ctx, pr, "tools.maintenance", "tools", "manage_options"); err != nil {
		return MaintenanceModeConfig{}, err
	}
	tid := effectiveTenantID(pr, true)
	cfg := MaintenanceModeConfig{
		Enabled:           in.Enabled,
		Headline:          firstNonEmpty(strings.TrimSpace(in.Headline), "Briefly unavailable for scheduled maintenance."),
		Message:           firstNonEmpty(strings.TrimSpace(in.Message), "Check back in a minute."),
		RetryAfterSeconds: max(30, min(86400, in.RetryAfterSeconds)),
		UpdatedAt:         time.Now().UTC(),
	}
	if in.RetryAfterSeconds <= 0 {
		cfg.RetryAfterSeconds = 600
	}
	if pr != nil {
		cfg.UpdatedBy = pr.ID
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return MaintenanceModeConfig{}, err
	}
	if p.cms != nil {
		key := v26MaintenanceSettingsKey(tid)
		p.cms.mu.Lock()
		if p.cms.Settings == nil {
			p.cms.Settings = make(map[string]Record)
		}
		p.cms.Settings[key] = Record{"config_json": string(raw)}
		err = p.cms.persistLocked()
		p.cms.mu.Unlock()
		if err != nil {
			return MaintenanceModeConfig{}, err
		}
	}
	p.v10InvalidateTags(ctx, []string{"site"})
	stateWord := "disabled"
	if cfg.Enabled {
		stateWord = "enabled"
	}
	_ = p.recordAudit(ctx, pr, "maintenance."+stateWord, "maintenance", tid, fmt.Sprintf("Maintenance mode %s", stateWord), nil)
	return cfg, nil
}

// ShouldServePublicMaintenance503 reports whether PublicSiteHandler should respond with HTTP 503 Maintenance Mode
// (logged-in Administrators & Editors bypass Maintenance Mode so they can verify the live site before reopening!).
func (p *Panel) ShouldServePublicMaintenance503(tenantID string, pr *Principal) (MaintenanceModeConfig, bool) {
	cfg := p.GetMaintenanceMode(tenantID)
	if !cfg.Enabled {
		return cfg, false
	}
	if pr != nil && (p.PrincipalHasCapability(pr, "manage_options") || p.PrincipalHasCapability(pr, "edit_posts")) {
		return cfg, false
	}
	return cfg, true
}

func (p *Panel) loadFaultsMap(tenantID string) map[string]ExtensionFaultRecord {
	out := make(map[string]ExtensionFaultRecord)
	if p == nil || p.cms == nil {
		return out
	}
	key := v26FaultsSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["faults_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (p *Panel) saveFaultsMap(tenantID string, m map[string]ExtensionFaultRecord) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	key := v26FaultsSettingsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"faults_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// RecordPluginFault records a plugin crash and automatically pauses the offending plugin (`Paused: true`)
// so `IsPluginActive` isolates it without bricking `wp-admin` or public rendering (WordPress 5.2+ Crash Guard).
func (p *Panel) RecordPluginFault(ctx context.Context, tenantID, pluginSlug, errMsg string) (ExtensionFaultRecord, error) {
	cleanSlug := Slugify(pluginSlug)
	if cleanSlug == "" {
		return ExtensionFaultRecord{}, errors.New("admin: plugin slug is required")
	}
	m := p.loadFaultsMap(tenantID)
	rec := ExtensionFaultRecord{
		Kind:         "plugin",
		Slug:         cleanSlug,
		ErrorMessage: firstNonEmpty(strings.TrimSpace(errMsg), "Uncaught runtime exception in plugin"),
		Paused:       true,
		OccurredAt:   time.Now().UTC(),
	}
	m["plugin:"+cleanSlug] = rec
	if err := p.saveFaultsMap(tenantID, m); err != nil {
		return ExtensionFaultRecord{}, err
	}
	_ = p.recordAudit(ctx, &Principal{ID: "recovery-guard", Name: "Recovery Mode Guard", TenantID: tenantID}, "recovery.plugin_paused", "plugins", cleanSlug,
		fmt.Sprintf("Paused faulted plugin %q: %s", cleanSlug, rec.ErrorMessage), nil)
	return rec, nil
}

// IsPluginPausedByFault reports whether pluginSlug is currently paused by WordPress Recovery Mode Crash Guard.
func (p *Panel) IsPluginPausedByFault(tenantID, pluginSlug string) bool {
	s := Slugify(pluginSlug)
	if s == "" {
		return false
	}
	m := p.loadFaultsMap(tenantID)
	rec, ok := m["plugin:"+s]
	return ok && rec.Paused
}

// ListExtensionFaults returns all recorded plugin/theme faults for tenantID sorted newest-first.
func (p *Panel) ListExtensionFaults(tenantID string) []ExtensionFaultRecord {
	m := p.loadFaultsMap(tenantID)
	out := make([]ExtensionFaultRecord, 0, len(m))
	for _, rec := range m {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OccurredAt.After(out[j].OccurredAt) })
	return out
}

// ResumeFaultedPlugin clears a plugin's fault record and unpauses it (`Resume` action in Recovery Mode / Plugins).
func (p *Panel) ResumeFaultedPlugin(ctx context.Context, pr *Principal, pluginSlug string) error {
	if err := p.checkCapability(ctx, pr, "plugins.resume", "plugins", "activate_plugins"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	cleanSlug := Slugify(pluginSlug)
	m := p.loadFaultsMap(tid)
	if _, exists := m["plugin:"+cleanSlug]; !exists {
		return ErrNotFound
	}
	delete(m, "plugin:"+cleanSlug)
	if err := p.saveFaultsMap(tid, m); err != nil {
		return err
	}
	return p.recordAudit(ctx, pr, "recovery.plugin_resumed", "plugins", cleanSlug, fmt.Sprintf("Resumed paused plugin %q", cleanSlug), nil)
}

// IssueRecoveryModeToken generates a time-bounded HMAC-SHA256 WordPress Recovery Mode token (`rm_token`).
func (p *Panel) IssueRecoveryModeToken(tenantID string, ttl time.Duration) string {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	exp := time.Now().UTC().Add(ttl).Unix()
	payload := fmt.Sprintf("recovery|%s|%d", strings.TrimSpace(tenantID), exp)
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return fmt.Sprintf("%d.%s", exp, sig)
}

// VerifyRecoveryModeToken validates an HMAC-SHA256 WordPress Recovery Mode token (`rm_token`).
func (p *Panel) VerifyRecoveryModeToken(tenantID, token string) bool {
	parts := strings.SplitN(strings.TrimSpace(token), ".", 2)
	if len(parts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().UTC().Unix() > exp {
		return false
	}
	payload := fmt.Sprintf("recovery|%s|%d", strings.TrimSpace(tenantID), exp)
	mac := hmac.New(sha256.New, p.csrf.secret)
	mac.Write([]byte(payload))
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(parts[1]), []byte(want))
}

// IsRequestInRecoveryMode reports whether `r` carries a valid `rg_recovery_mode` session cookie.
func (p *Panel) IsRequestInRecoveryMode(r *http.Request, tenantID string) bool {
	if r == nil {
		return false
	}
	ck, err := r.Cookie("rg_recovery_mode")
	if err != nil || ck == nil {
		return false
	}
	return p.VerifyRecoveryModeToken(tenantID, ck.Value)
}
