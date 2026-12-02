package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// ============================================================================
// V39 Suite 1: WordPress Block Hooks API — block-type anchors (`blockHooks`),
// `hooked_block_types` / `hooked_block_{type}` filters, `ignoredHookedBlocks`
// metadata, save-time materialization & `/wp/v2/block-types` `block_hooks`.
// ============================================================================

// BlockHookContext describes the block tree that block-type hooks are being applied to.
type BlockHookContext struct {
	TenantID  string `json:"tenant_id,omitempty"`
	Kind      string `json:"kind"`                // template | template_part | pattern | navigation | post_content
	TargetKey string `json:"target_key"`          // e.g. "template:single", "template_part:header", "pattern:hero", "post:<id>"
	Container string `json:"container,omitempty"` // container block acting as the first_child/last_child anchor (e.g. "core/post-content")
}

// HookedBlockTypesFilter mirrors the WordPress `hooked_block_types` filter: it receives the hooked block
// types for one (anchor, position) pair and returns the list to insert (it may add or remove types).
type HookedBlockTypesFilter func(hookedTypes []string, position, anchorBlock string, hc BlockHookContext) []string

// defaultBlockHookContexts matches WordPress core: hooks apply to templates, template parts, patterns and
// navigation menus, but not to post content unless a hook explicitly opts in with "post_content".
var defaultBlockHookContexts = []string{"template", "template_part", "pattern", "navigation"}

type wpBlockNameIndex struct {
	rawToName map[string]string
	nameToRaw map[string]string
}

// wpBlockNameIdx lazily derives an immutable RawGo-type <-> WordPress block-name index from the core catalog.
var wpBlockNameIdx = sync.OnceValue(func() wpBlockNameIndex {
	idx := wpBlockNameIndex{rawToName: make(map[string]string), nameToRaw: make(map[string]string)}
	for _, c := range builtInCoreWPBlockCatalog() {
		if _, ok := idx.rawToName[c.RawGoType]; !ok {
			idx.rawToName[c.RawGoType] = c.Name
		}
		idx.nameToRaw[c.Name] = c.RawGoType
	}
	return idx
})

// CanonicalWPBlockName maps a RawGo block type ("heading") or WordPress name ("core/heading") to its
// namespaced WordPress block name.
func CanonicalWPBlockName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "/") {
		return s
	}
	if n, ok := wpBlockNameIdx().rawToName[s]; ok {
		return n
	}
	return "core/" + s
}

func rawBlockTypeForWPName(name string) string {
	if raw, ok := wpBlockNameIdx().nameToRaw[name]; ok {
		return raw
	}
	return name
}

func normalizeBlockHookPosition(pos string) string {
	switch strings.ToLower(strings.TrimSpace(pos)) {
	case "before":
		return "before"
	case "first_child", "firstchild", "first-child":
		return "first_child"
	case "last_child", "lastchild", "last-child":
		return "last_child"
	default:
		return "after"
	}
}

func wpBlockHookPositionJSON(pos string) string {
	switch pos {
	case "first_child":
		return "firstChild"
	case "last_child":
		return "lastChild"
	default:
		return pos
	}
}

func normalizeBlockHookContexts(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	allowed := []string{"template", "template_part", "pattern", "navigation", "post_content"}
	var out []string
	for _, raw := range in {
		c := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "-", "_")
		if slices.Contains(allowed, c) && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

func blockHookAppliesToKind(h BlockHookSpec, kind string) bool {
	ctxs := h.Contexts
	if len(ctxs) == 0 {
		ctxs = defaultBlockHookContexts
	}
	return slices.Contains(ctxs, kind)
}

func cloneContentBlock(b ContentBlock) ContentBlock {
	out := b
	out.Items = slices.Clone(b.Items)
	out.Headers = slices.Clone(b.Headers)
	if len(b.Rows) > 0 {
		out.Rows = make([][]string, len(b.Rows))
		for i, row := range b.Rows {
			out.Rows[i] = slices.Clone(row)
		}
	}
	if b.Attrs != nil {
		out.Attrs = maps.Clone(b.Attrs)
	}
	return out
}

func parseHookedBlockNameList(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	var list []string
	if strings.HasPrefix(s, "[") {
		_ = json.Unmarshal([]byte(s), &list)
	} else {
		list = strings.Split(s, ",")
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		if n := CanonicalWPBlockName(v); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// parseIgnoredHookedBlocks reads WordPress `metadata.ignoredHookedBlocks` from an anchor block's attributes.
func parseIgnoredHookedBlocks(blk ContentBlock) map[string]bool {
	if len(blk.Attrs) == 0 {
		return nil
	}
	out := make(map[string]bool)
	for _, key := range []string{"metadata_ignoredHookedBlocks", "ignoredHookedBlocks"} {
		for _, n := range parseHookedBlockNameList(blk.Attrs[key]) {
			out[n] = true
		}
	}
	if rawMeta := strings.TrimSpace(blk.Attrs["metadata"]); strings.HasPrefix(rawMeta, "{") {
		var meta struct {
			Ignored []string `json:"ignoredHookedBlocks"`
		}
		if json.Unmarshal([]byte(rawMeta), &meta) == nil {
			for _, v := range meta.Ignored {
				if n := CanonicalWPBlockName(v); n != "" {
					out[n] = true
				}
			}
		}
	}
	return out
}

func withIgnoredHookedBlocks(blk ContentBlock, types []string) ContentBlock {
	out := cloneContentBlock(blk)
	if out.Attrs == nil {
		out.Attrs = make(map[string]string)
	}
	merged := parseHookedBlockNameList(out.Attrs["metadata_ignoredHookedBlocks"])
	for _, t := range types {
		if t != "" && !slices.Contains(merged, t) {
			merged = append(merged, t)
		}
	}
	sort.Strings(merged)
	raw, _ := json.Marshal(merged)
	out.Attrs["metadata_ignoredHookedBlocks"] = string(raw)
	return out
}

func hookedTypesOf(blocks []ContentBlock) []string {
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		t := ""
		if b.Attrs != nil {
			t = b.Attrs["hooked_block_type"]
		}
		if t == "" {
			t = CanonicalWPBlockName(b.Type)
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func v39BlockHooksSettingsKey(tenantID string) string {
	return "__wp_v39_block_type_hooks__:" + strings.TrimSpace(tenantID)
}

// v39HooksCacheEntry memoizes the parsed operator hooks for one tenant, keyed by the raw persisted JSON
// so restores/imports that rewrite settings are picked up without explicit invalidation.
type v39HooksCacheEntry struct {
	raw   string
	hooks []BlockHookSpec
}

func (p *Panel) loadPersistedBlockTypeHooks(tenantID string) []BlockHookSpec {
	if p == nil || p.cms == nil {
		return nil
	}
	key := v39BlockHooksSettingsKey(tenantID)
	p.cms.mu.RLock()
	var raw string
	if rec := p.cms.Settings[key]; rec != nil {
		raw, _ = rec["hooks_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	p.v39HooksCacheMu.Lock()
	defer p.v39HooksCacheMu.Unlock()
	if e, ok := p.v39HooksCache[key]; ok && e.raw == raw {
		return slices.Clone(e.hooks)
	}
	var list []BlockHookSpec
	if json.Unmarshal([]byte(raw), &list) != nil {
		return nil
	}
	for i := range list {
		list[i].Source = "operator"
	}
	if p.v39HooksCache == nil {
		p.v39HooksCache = make(map[string]v39HooksCacheEntry)
	}
	p.v39HooksCache[key] = v39HooksCacheEntry{raw: raw, hooks: list}
	return slices.Clone(list)
}

func (p *Panel) persistBlockTypeHooks(tenantID string, list []BlockHookSpec) error {
	if p.cms == nil {
		return nil
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	key := v39BlockHooksSettingsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"hooks_json": string(raw)}
	pErr := p.cms.persistLocked()
	p.cms.mu.Unlock()
	if pErr != nil {
		return pErr
	}
	p.invalidateTenantThemeSnapshots(tenantID, "")
	return nil
}

// SetHookedBlockTypesFilter installs the panel-wide `hooked_block_types` filter (pass nil to remove it).
func (p *Panel) SetHookedBlockTypesFilter(fn HookedBlockTypesFilter) {
	p.mu.Lock()
	p.v39HookedTypesFilter = fn
	p.mu.Unlock()
	p.invalidateTenantThemeSnapshots("", "")
}

// SavePersistedBlockTypeHook stores an operator-authored block-type hook (requires `edit_theme_options`).
func (p *Panel) SavePersistedBlockTypeHook(ctx context.Context, pr *Principal, spec BlockHookSpec) (BlockHookSpec, error) {
	if err := p.checkCapability(ctx, pr, "site_editor.template.save", "themes", "edit_theme_options"); err != nil {
		return BlockHookSpec{}, err
	}
	tid := effectiveTenantID(pr, true)
	verr := &ValidationError{}
	anchor := CanonicalWPBlockName(spec.AnchorBlock)
	hooked := CanonicalWPBlockName(firstNonEmpty(spec.BlockType, spec.Block.Type))
	if anchor == "" {
		verr.Add("anchor_block", "Anchor block type is required (e.g. core/heading).")
	}
	if hooked == "" {
		verr.Add("hooked_block", "Hooked block type is required (e.g. core/paragraph).")
	}
	if anchor != "" && anchor == hooked {
		verr.Add("hooked_block", "A block type cannot hook itself.")
	}
	if spec.Block.URL != "" && !IsSafeHrefOrSrc(spec.Block.URL) {
		verr.Add("block_url", "Hooked block URL must use a safe scheme.")
	}
	if verr.HasAny() {
		return BlockHookSpec{}, verr
	}
	pos := normalizeBlockHookPosition(spec.Position)
	id := Slugify(spec.ID)
	if id == "" {
		id = Slugify(hooked + "-" + pos + "-" + anchor)
	}
	blk := cloneContentBlock(spec.Block)
	if blk.Type == "" {
		blk.Type = rawBlockTypeForWPName(hooked)
	}
	norm := BlockHookSpec{
		ID:          id,
		Title:       firstNonEmpty(strings.TrimSpace(spec.Title), hooked+" "+strings.ReplaceAll(pos, "_", " ")+" "+anchor),
		BlockType:   hooked,
		AnchorBlock: anchor,
		Position:    pos,
		Contexts:    normalizeBlockHookContexts(spec.Contexts),
		Block:       blk,
		Source:      "operator",
	}
	list := slices.DeleteFunc(p.loadPersistedBlockTypeHooks(tid), func(h BlockHookSpec) bool { return h.ID == id })
	list = append(list, norm)
	if err := p.persistBlockTypeHooks(tid, list); err != nil {
		return BlockHookSpec{}, err
	}
	_ = p.recordAudit(ctx, pr, "block_hook.saved", "themes", id, fmt.Sprintf("Hooked %s %s %s", hooked, pos, anchor), nil)
	return norm, nil
}

// DeletePersistedBlockTypeHook removes an operator-authored block-type hook by ID.
func (p *Panel) DeletePersistedBlockTypeHook(ctx context.Context, pr *Principal, id string) error {
	if err := p.checkCapability(ctx, pr, "site_editor.template.save", "themes", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	clean := Slugify(id)
	list := p.loadPersistedBlockTypeHooks(tid)
	next := slices.DeleteFunc(slices.Clone(list), func(h BlockHookSpec) bool { return h.ID == clean })
	if len(next) == len(list) {
		return ErrNotFound
	}
	if err := p.persistBlockTypeHooks(tid, next); err != nil {
		return err
	}
	_ = p.recordAudit(ctx, pr, "block_hook.deleted", "themes", clean, "Deleted block hook "+clean, nil)
	return nil
}

var blockHookPositionOrder = map[string]int{"before": 0, "first_child": 1, "last_child": 2, "after": 3}

// ListBlockTypeHooks returns programmatic (`RegisterBlockHook` with AnchorBlock) and operator hooks for a tenant.
func (p *Panel) ListBlockTypeHooks(tenantID string) []BlockHookSpec {
	if p == nil {
		return nil
	}
	var out []BlockHookSpec
	seen := make(map[string]bool)
	for _, h := range p.ListBlockHooks(tenantID) {
		if h.AnchorBlock == "" {
			continue
		}
		if h.Source == "" {
			h.Source = "code"
		}
		seen[h.ID] = true
		out = append(out, h)
	}
	for _, h := range p.loadPersistedBlockTypeHooks(tenantID) {
		if !seen[h.ID] {
			out = append(out, h)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].AnchorBlock != out[j].AnchorBlock {
			return out[i].AnchorBlock < out[j].AnchorBlock
		}
		if out[i].Position != out[j].Position {
			return blockHookPositionOrder[out[i].Position] < blockHookPositionOrder[out[j].Position]
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// blockTypeHookState is an immutable snapshot of hooks, ignore lists and filters. It is prepared outside
// CMS locks so it can be applied inside lock-held code paths (theme snapshot compilation) without re-locking.
type blockTypeHookState struct {
	hooks   []BlockHookSpec
	ignored map[string][]string
	filter  HookedBlockTypesFilter
}

func (p *Panel) prepareBlockTypeHookState(tenantID string) blockTypeHookState {
	if p == nil {
		return blockTypeHookState{}
	}
	hooks := p.ListBlockTypeHooks(tenantID)
	p.mu.RLock()
	filter := p.v39HookedTypesFilter
	p.mu.RUnlock()
	if len(hooks) == 0 && filter == nil {
		return blockTypeHookState{}
	}
	return blockTypeHookState{hooks: hooks, ignored: p.loadIgnoredHooksMap(tenantID), filter: filter}
}

func (st blockTypeHookState) applyOrSame(hc BlockHookContext, blocks []ContentBlock) []ContentBlock {
	out, _, _ := st.apply(hc, blocks, false)
	return out
}

func (st blockTypeHookState) apply(hc BlockHookContext, blocks []ContentBlock, materialize bool) ([]ContentBlock, []string, bool) {
	if len(blocks) == 0 || (len(st.hooks) == 0 && st.filter == nil) {
		return blocks, nil, false
	}
	targetIgnored := make(map[string]bool)
	for _, v := range st.ignored[strings.ToLower(strings.TrimSpace(hc.TargetKey))] {
		targetIgnored[v] = true
	}
	isTargetIgnored := func(id, hookedType string) bool {
		return targetIgnored[id] || targetIgnored[hookedType] || targetIgnored[Slugify(hookedType)]
	}
	idx := make(map[string]map[string][]BlockHookSpec)
	for _, h := range st.hooks {
		if h.AnchorBlock == "" || !blockHookAppliesToKind(h, hc.Kind) {
			continue
		}
		if isTargetIgnored(h.ID, CanonicalWPBlockName(h.BlockType)) {
			continue
		}
		if idx[h.AnchorBlock] == nil {
			idx[h.AnchorBlock] = make(map[string][]BlockHookSpec)
		}
		idx[h.AnchorBlock][h.Position] = append(idx[h.AnchorBlock][h.Position], h)
	}
	if len(idx) == 0 && st.filter == nil {
		return blocks, nil, false
	}

	build := func(anchor, position string, anchorIgnored map[string]bool) []ContentBlock {
		specs := idx[anchor][position]
		types := make([]string, 0, len(specs))
		firstSpec := make(map[string]BlockHookSpec, len(specs))
		for _, s := range specs {
			t := CanonicalWPBlockName(s.BlockType)
			if _, ok := firstSpec[t]; !ok {
				firstSpec[t] = s
				types = append(types, t)
			}
		}
		if st.filter != nil {
			types = st.filter(slices.Clone(types), position, anchor, hc)
		}
		var out []ContentBlock
		seen := make(map[string]bool, len(types))
		for _, rawType := range types {
			t := CanonicalWPBlockName(rawType)
			if t == "" || t == anchor || seen[t] || anchorIgnored[t] {
				continue
			}
			seen[t] = true
			s, ok := firstSpec[t]
			if !ok {
				// Added purely by the `hooked_block_types` filter: insert the block type with default attributes.
				s = BlockHookSpec{ID: Slugify("filter-" + t + "-" + position + "-" + anchor), BlockType: t}
			}
			if isTargetIgnored(s.ID, t) {
				continue
			}
			blk := cloneContentBlock(s.Block)
			if blk.Type == "" {
				blk.Type = rawBlockTypeForWPName(t)
			}
			if blk.Attrs == nil {
				blk.Attrs = make(map[string]string)
			}
			blk.Attrs["hooked_block_id"] = s.ID
			blk.Attrs["hooked_block_type"] = t
			if blk.ID == "" {
				blk.ID = "hooked-" + s.ID
			}
			if s.Mutate != nil {
				var keep bool
				if blk, keep = s.Mutate(blk, hc); !keep {
					continue
				}
			}
			out = append(out, blk)
		}
		return out
	}

	container := ""
	if strings.TrimSpace(hc.Container) != "" {
		container = CanonicalWPBlockName(hc.Container)
	}
	out := make([]ContentBlock, 0, len(blocks)+2)
	var containerTypes []string
	changed := false
	if container != "" {
		if fc := build(container, "first_child", nil); len(fc) > 0 {
			out = append(out, fc...)
			containerTypes = append(containerTypes, hookedTypesOf(fc)...)
			changed = true
		}
	}
	for _, orig := range blocks {
		anchor := CanonicalWPBlockName(orig.Type)
		var before, after []ContentBlock
		if _, hasAnchor := idx[anchor]; hasAnchor || st.filter != nil {
			ignoredOnAnchor := parseIgnoredHookedBlocks(orig)
			before = build(anchor, "before", ignoredOnAnchor)
			after = build(anchor, "after", ignoredOnAnchor)
		}
		cur := orig
		if len(before)+len(after) > 0 {
			changed = true
			if materialize {
				cur = withIgnoredHookedBlocks(orig, append(hookedTypesOf(before), hookedTypesOf(after)...))
			}
		}
		out = append(out, before...)
		out = append(out, cur)
		out = append(out, after...)
	}
	if container != "" {
		if lc := build(container, "last_child", nil); len(lc) > 0 {
			out = append(out, lc...)
			containerTypes = append(containerTypes, hookedTypesOf(lc)...)
			changed = true
		}
	}
	if !changed {
		return blocks, nil, false
	}
	return out, containerTypes, true
}

// ApplyBlockTypeHooks inserts matching hooked blocks around (`before` / `after`) anchor blocks and inside the
// context container (`first_child` / `last_child`), honoring `ignoredHookedBlocks` on anchors and targets.
func (p *Panel) ApplyBlockTypeHooks(hc BlockHookContext, blocks []ContentBlock) ([]ContentBlock, bool) {
	out, _, changed := p.prepareBlockTypeHookState(hc.TenantID).apply(hc, blocks, false)
	return out, changed
}

// MaterializeBlockTypeHooks performs WordPress's save-time behavior: hooked blocks are written into the tree and
// each anchor records them in `metadata.ignoredHookedBlocks`, so re-rendering never duplicates them and later
// removals by editors stick. Container-level (`first_child`/`last_child`) hooked types are returned so callers can
// persist them on the target (`SetBlockHookIgnored`).
func (p *Panel) MaterializeBlockTypeHooks(hc BlockHookContext, blocks []ContentBlock) ([]ContentBlock, []string) {
	out, containerTypes, _ := p.prepareBlockTypeHookState(hc.TenantID).apply(hc, blocks, true)
	return out, containerTypes
}

// MaterializeBlockTypeHooksIntoContent materializes post-content hooks into a stored ContentItem (new revision).
func (p *Panel) MaterializeBlockTypeHooksIntoContent(ctx context.Context, pr *Principal, contentType, id string) (ContentItem, int, error) {
	tid := effectiveTenantID(pr, true)
	it, _, err := p.GetContent(tid, contentType, id)
	if err != nil {
		return ContentItem{}, 0, err
	}
	hc := BlockHookContext{TenantID: tid, Kind: "post_content", TargetKey: "post:" + it.ID, Container: "core/post-content"}
	blocks, containerTypes := p.MaterializeBlockTypeHooks(hc, it.Blocks)
	inserted := len(blocks) - len(it.Blocks)
	if inserted <= 0 {
		return it, 0, nil
	}
	saved, err := p.SaveContent(ctx, pr, it.Type, it.ID, contentInputFromItem(it, it.Title, it.Excerpt, blocks, it.Fields, "Materialized block hooks"))
	if err != nil {
		return ContentItem{}, 0, err
	}
	for _, t := range containerTypes {
		if err := p.SetBlockHookIgnored(ctx, pr, hc.TargetKey, t, true); err != nil {
			return saved, inserted, err
		}
	}
	return saved, inserted, nil
}

func contentInputFromItem(it ContentItem, title, excerpt string, blocks []ContentBlock, fields Record, note string) ContentInput {
	sticky := it.Sticky
	ord := it.MenuOrder
	return ContentInput{
		Title:           title,
		Slug:            it.Slug,
		Excerpt:         excerpt,
		Status:          it.Status,
		PublishAt:       it.PublishAt,
		Visibility:      it.Visibility,
		CommentStatus:   it.CommentStatus,
		AuthorID:        it.AuthorID,
		ParentID:        it.ParentID,
		FeaturedMediaID: it.FeaturedMediaID,
		TermIDs:         it.TermIDs,
		Sticky:          &sticky,
		MenuOrder:       &ord,
		Blocks:          blocks,
		Fields:          map[string]any(fields),
		ChangeNote:      note,
	}
}

// blockHooksByHookedType builds WordPress `/wp/v2/block-types` `block_hooks` maps (`{"core/heading":"after"}`).
func (p *Panel) blockHooksByHookedType(tenantID string) map[string]map[string]string {
	out := make(map[string]map[string]string)
	add := func(hooked, anchor, pos string) {
		if hooked == "" || anchor == "" {
			return
		}
		if out[hooked] == nil {
			out[hooked] = make(map[string]string)
		}
		out[hooked][anchor] = wpBlockHookPositionJSON(pos)
	}
	for _, h := range p.ListBlockTypeHooks(tenantID) {
		add(CanonicalWPBlockName(h.BlockType), h.AnchorBlock, h.Position)
	}
	for _, h := range p.ListBlockHooks(tenantID) {
		if h.AnchorBlock == "" && strings.Contains(h.AnchorTarget, "/") && !strings.Contains(h.AnchorTarget, ":") {
			add(CanonicalWPBlockName(h.BlockType), h.AnchorTarget, h.Position)
		}
	}
	return out
}

// ============================================================================
// V39 Suite 2: WordPress REST Transport — `/batch/v1` `allow_batch` policy &
// `require-all-valid` pre-validation, `_method` / `X-HTTP-Method-Override`,
// `_envelope`, and `ETag` / `If-None-Match` (`304 Not Modified`).
// ============================================================================

// WPRESTBatchPolicy configures `/wp-json/batch/v1`. Writes are only batchable on routes that opt in
// (`allow_batch`); reads are a RawGo extension unless Strict enforces the WordPress method enum.
type WPRESTBatchPolicy struct {
	Strict        bool     `json:"strict"`
	AllowedRoutes []string `json:"allowed_routes,omitempty"` // extra `/wp/v2/{route}` bases that opt in
	DeniedRoutes  []string `json:"denied_routes,omitempty"`  // bases removed from the allowlist
}

// Default `allow_batch` routes: post-type collections (except media), users, terms, menus and widgets.
var wpBatchDefaultAllowedRoutes = []string{
	"posts", "pages", "blocks", "navigation", "menu-items", "menus", "users",
	"categories", "tags", "widgets", "sidebars", "templates", "template-parts",
}

// SetWPRESTBatchPolicy replaces the `/batch/v1` routing policy.
func (p *Panel) SetWPRESTBatchPolicy(pol WPRESTBatchPolicy) {
	norm := func(in []string) []string {
		var out []string
		for _, r := range in {
			if s := strings.Trim(strings.ToLower(strings.TrimSpace(r)), "/"); s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		sort.Strings(out)
		return out
	}
	pol.AllowedRoutes = norm(pol.AllowedRoutes)
	pol.DeniedRoutes = norm(pol.DeniedRoutes)
	p.mu.Lock()
	p.v39BatchPolicy = pol
	p.mu.Unlock()
}

// GetWPRESTBatchPolicy returns the active `/batch/v1` routing policy.
func (p *Panel) GetWPRESTBatchPolicy() WPRESTBatchPolicy {
	p.mu.RLock()
	defer p.mu.RUnlock()
	pol := p.v39BatchPolicy
	pol.AllowedRoutes = slices.Clone(pol.AllowedRoutes)
	pol.DeniedRoutes = slices.Clone(pol.DeniedRoutes)
	return pol
}

func (p *Panel) wpBatchAllowedRouteSet(pol WPRESTBatchPolicy) map[string]bool {
	set := make(map[string]bool, len(wpBatchDefaultAllowedRoutes)+8)
	for _, r := range wpBatchDefaultAllowedRoutes {
		set[r] = true
	}
	for _, ct := range p.ContentTypes() {
		if s := Slugify(ct.Slug); s != "" && s != "media" && s != "attachment" {
			set[s] = true
		}
	}
	for _, tx := range p.Taxonomies() {
		if s := Slugify(tx.Slug); s != "" {
			set[s] = true
		}
	}
	for _, r := range pol.AllowedRoutes {
		set[r] = true
	}
	for _, r := range pol.DeniedRoutes {
		delete(set, r)
	}
	return set
}

func wpBatchSubRoute(subPath string) (segs []string, query string) {
	clean := subPath
	if i := strings.IndexByte(clean, '?'); i >= 0 {
		query = clean[i+1:]
		clean = clean[:i]
	}
	return splitCleanSegments(strings.Trim(clean, "/")), query
}

// checkWPBatchRoute enforces the WordPress method enum (Strict) and `allow_batch` route opt-in for writes.
func checkWPBatchRoute(pol WPRESTBatchPolicy, allowed map[string]bool, idx int, method, subPath string) (int, string, string) {
	isWrite := method != http.MethodGet && method != http.MethodHead
	if pol.Strict && !slices.Contains([]string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}, method) {
		return http.StatusBadRequest, "rest_invalid_param", fmt.Sprintf("requests[%d][method] is not one of POST, PUT, PATCH, and DELETE.", idx)
	}
	if !isWrite {
		return 0, "", ""
	}
	segs, _ := wpBatchSubRoute(subPath)
	if len(segs) >= 3 && segs[0] == "wp" && segs[1] == "v2" && allowed[segs[2]] {
		return 0, "", ""
	}
	return http.StatusBadRequest, "rest_batch_not_allowed", "The requested route does not support batch requests."
}

var wpRESTValidPostStatuses = []string{"publish", "future", "draft", "pending", "private"}

func wpBatchMetaObjectFor(base string, contentTypes map[string]bool) (objType, subtype string) {
	switch base {
	case "posts":
		return "post", "post"
	case "pages":
		return "post", "page"
	case "categories":
		return "term", "category"
	case "tags":
		return "term", "tag"
	case "users":
		return "user", ""
	case "comments":
		return "comment", ""
	}
	if contentTypes[base] {
		return "post", base
	}
	return "", ""
}

// preflightWPBatchSubRequest validates one sub-request without executing it (`validation: require-all-valid`).
func (p *Panel) preflightWPBatchSubRequest(ctx context.Context, pr *Principal, viaAppPW bool, tid string, pol WPRESTBatchPolicy, allowed, contentTypes map[string]bool, idx int, method, subPath string, body any) (int, string, string) {
	if status, code, msg := checkWPBatchRoute(pol, allowed, idx, method, subPath); status != 0 {
		return status, code, msg
	}
	segs, _ := wpBatchSubRoute(subPath)
	if len(segs) < 3 || segs[0] != "wp" || segs[1] != "v2" {
		return 0, "", ""
	}
	base := segs[2]
	objectID := ""
	if len(segs) >= 4 {
		objectID = segs[3]
	}
	if viaAppPW {
		if ok, scopeMsg := CheckAppPasswordRESTScope(pr, method, base); !ok {
			return http.StatusForbidden, "rest_app_password_scope_insufficient", scopeMsg
		}
	}
	if method == http.MethodGet || method == http.MethodHead {
		return 0, "", ""
	}
	var fields map[string]any
	switch bv := body.(type) {
	case nil:
	case map[string]any:
		fields = bv
	case string:
		if strings.TrimSpace(bv) != "" && json.Unmarshal([]byte(bv), &fields) != nil {
			return http.StatusBadRequest, "rest_invalid_json", "Invalid JSON body passed."
		}
	default:
		return http.StatusBadRequest, "rest_invalid_json", "Invalid JSON body passed."
	}
	objType, subtype := wpBatchMetaObjectFor(base, contentTypes)
	if objType == "post" {
		if rawStatus, has := fields["status"]; has {
			s, _ := rawStatus.(string)
			if !slices.Contains(wpRESTValidPostStatuses, s) && !slices.Contains(p.customPostStatusSlugs(), s) {
				return http.StatusBadRequest, "rest_invalid_param", "status is not one of publish, future, draft, pending, and private."
			}
		}
	}
	if meta, ok := fields["meta"].(map[string]any); ok && objType != "" {
		if _, status, code, err := p.ValidateRESTMetaInput(ctx, pr, tid, objType, subtype, objectID, meta); status != 0 {
			msg := code
			if err != nil {
				msg = err.Error()
			}
			return status, code, msg
		}
	}
	return 0, "", ""
}

func (p *Panel) customPostStatusSlugs() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]string, 0, len(p.v37PostStatuses))
	for k := range p.v37PostStatuses {
		out = append(out, k)
	}
	return out
}

func wpBatchErrorEnvelope(status int, code, msg string) map[string]any {
	return map[string]any{
		"status":  status,
		"headers": map[string]string{},
		"body": map[string]any{
			"code":    code,
			"message": msg,
			"data":    map[string]any{"status": status},
		},
	}
}

// applyWPRESTMethodOverride honors WordPress `?_method=` and `X-HTTP-Method-Override` on POST requests
// (for clients/firewalls that only permit GET and POST).
func applyWPRESTMethodOverride(r *http.Request) *http.Request {
	if r.Method != http.MethodPost {
		return r
	}
	m := strings.ToUpper(strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("_method"), r.Header.Get("X-HTTP-Method-Override"))))
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodDelete:
		r2 := r.Clone(r.Context())
		r2.Method = m
		return r2
	}
	return r
}

func wpRESTEnvelopeRequested(r *http.Request) bool {
	_, ok := r.URL.Query()["_envelope"]
	return ok
}

// etagMatchesIfNoneMatch implements RFC 9110 weak comparison for If-None-Match.
func etagMatchesIfNoneMatch(header, etag string) bool {
	h := strings.TrimSpace(header)
	if h == "" || etag == "" {
		return false
	}
	if h == "*" {
		return true
	}
	want := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(h, ",") {
		if strings.TrimPrefix(strings.TrimSpace(part), "W/") == want {
			return true
		}
	}
	return false
}

// v39ConditionalRESTWriter buffers GET/HEAD REST responses up to `limit` bytes so a strong ETag can be derived;
// larger or flushed responses fall back to pass-through streaming without an ETag.
type v39ConditionalRESTWriter struct {
	dst         http.ResponseWriter
	code        int
	wroteHeader bool
	buf         bytes.Buffer
	limit       int
	streaming   bool
}

func (bw *v39ConditionalRESTWriter) Header() http.Header { return bw.dst.Header() }

func (bw *v39ConditionalRESTWriter) WriteHeader(code int) {
	if bw.wroteHeader {
		return
	}
	bw.code = code
	bw.wroteHeader = true
}

func (bw *v39ConditionalRESTWriter) startStreaming() {
	if bw.streaming {
		return
	}
	bw.streaming = true
	if bw.code == 0 {
		bw.code = http.StatusOK
	}
	bw.dst.WriteHeader(bw.code)
	if bw.buf.Len() > 0 {
		_, _ = bw.dst.Write(bw.buf.Bytes())
		bw.buf.Reset()
	}
}

func (bw *v39ConditionalRESTWriter) Write(b []byte) (int, error) {
	if !bw.wroteHeader {
		bw.WriteHeader(http.StatusOK)
	}
	if bw.streaming {
		return bw.dst.Write(b)
	}
	if bw.buf.Len()+len(b) > bw.limit {
		bw.startStreaming()
		return bw.dst.Write(b)
	}
	return bw.buf.Write(b)
}

// Flush switches to streaming so incremental responses keep working through the conditional layer.
func (bw *v39ConditionalRESTWriter) Flush() {
	bw.startStreaming()
	if f, ok := bw.dst.(http.Flusher); ok {
		f.Flush()
	}
}

func (bw *v39ConditionalRESTWriter) finish(r *http.Request) {
	if bw.streaming {
		return
	}
	code := bw.code
	if code == 0 {
		code = http.StatusOK
	}
	body := bw.buf.Bytes()
	if code == http.StatusOK && len(body) > 0 {
		etag := bw.dst.Header().Get("ETag")
		if etag == "" {
			sum := sha256.Sum256(body)
			etag = `"` + hex.EncodeToString(sum[:16]) + `"`
			bw.dst.Header().Set("ETag", etag)
		}
		if etagMatchesIfNoneMatch(r.Header.Get("If-None-Match"), etag) {
			bw.dst.Header().Del("Content-Length")
			bw.dst.WriteHeader(http.StatusNotModified)
			return
		}
	}
	bw.dst.WriteHeader(code)
	if len(body) > 0 {
		_, _ = bw.dst.Write(body)
	}
}

// serveWPRESTSubpathHTTP is the WordPress REST transport layer in front of the route dispatcher.
func (p *Panel) serveWPRESTSubpathHTTP(w http.ResponseWriter, r *http.Request, siteURL, fixedTenantID, restBaseURL, subPath string) {
	r = applyWPRESTMethodOverride(r)
	if wpRESTEnvelopeRequested(r) {
		rec := newV31BatchSubResponseRecorder()
		p.serveWPRESTSubpathCoreHTTP(rec, r, siteURL, fixedTenantID, restBaseURL, subPath)
		var body any
		if trimmed := bytes.TrimSpace(rec.body.Bytes()); len(trimmed) > 0 {
			if json.Unmarshal(trimmed, &body) != nil {
				body = rec.body.String()
			}
		}
		hdrs := make(map[string]any, len(rec.header))
		for k, vs := range rec.header {
			if len(vs) == 0 || k == "Content-Type" || k == "Content-Length" {
				continue
			}
			if len(vs) == 1 {
				hdrs[k] = vs[0]
			} else {
				hdrs[k] = slices.Clone(vs)
			}
		}
		writeWPRESTJSON(w, http.StatusOK, map[string]any{"body": body, "status": rec.code, "headers": hdrs})
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		p.serveWPRESTSubpathCoreHTTP(w, r, siteURL, fixedTenantID, restBaseURL, subPath)
		return
	}
	bw := &v39ConditionalRESTWriter{dst: w, limit: 1 << 20}
	p.serveWPRESTSubpathCoreHTTP(bw, r, siteURL, fixedTenantID, restBaseURL, subPath)
	bw.finish(r)
}

// ============================================================================
// V39 Suite 3: Multisite `WithSwitchedSite` (`switch_to_blog` scope), Cross-Site
// Syndication & Network-Wide, Structure-Safe `wp search-replace`
// ============================================================================

type switchedSiteCtxKey struct{}

// SwitchedSiteFrame records one `switch_to_blog` scope on a context (`ms_is_switched()` parity).
type SwitchedSiteFrame struct {
	Site         NetworkSite `json:"site"`
	FromTenantID string      `json:"from_tenant_id"`
}

// SwitchedSiteStack returns the active `WithSwitchedSite` frames, outermost first.
func SwitchedSiteStack(ctx context.Context) []SwitchedSiteFrame {
	v, _ := ctx.Value(switchedSiteCtxKey{}).([]SwitchedSiteFrame)
	return slices.Clone(v)
}

// IsSwitchedSite reports whether ctx is inside a `WithSwitchedSite` scope.
func IsSwitchedSite(ctx context.Context) bool {
	v, _ := ctx.Value(switchedSiteCtxKey{}).([]SwitchedSiteFrame)
	return len(v) > 0
}

const maxSwitchedSiteDepth = 8

func (p *Panel) mainNetworkSite() NetworkSite {
	return NetworkSite{
		Slug:   "root",
		Title:  firstNonEmpty(p.GetGeneralSettings("").SiteTitle, p.cfg.BrandTitle, "Primary Site"),
		Path:   "/",
		Public: true,
	}
}

func networkSiteTenantID(s NetworkSite) string {
	if s.Slug == "root" || s.Slug == "" {
		return ""
	}
	return s.Slug
}

// ResolveNetworkSiteRef resolves a site by slug, ID, domain/alias, URL (`--url=`), or path; "root"/"main" is the primary site.
func (p *Panel) ResolveNetworkSiteRef(ref string) (NetworkSite, bool) {
	clean := strings.TrimSpace(ref)
	lower := strings.ToLower(clean)
	if lower == "" || lower == "root" || lower == "main" || lower == "1" {
		return p.mainNetworkSite(), true
	}
	if s, ok := p.GetNetworkSite(clean); ok {
		return s, true
	}
	host, pth := lower, ""
	if strings.Contains(lower, "://") {
		if u, err := url.Parse(lower); err == nil {
			host, pth = u.Hostname(), u.Path
		}
	} else if i := strings.IndexByte(lower, '/'); i >= 0 {
		host, pth = lower[:i], lower[i:]
	}
	trimP := strings.Trim(pth, "/")
	sites := p.ListNetworkSites()
	for _, s := range sites {
		if strings.EqualFold(s.ID, clean) {
			return s, true
		}
	}
	for _, s := range sites {
		hostMatch := host != "" && (strings.EqualFold(s.Domain, host) || slices.ContainsFunc(s.DomainAliases, func(a string) bool { return strings.EqualFold(a, host) }))
		siteP := strings.Trim(s.Path, "/")
		if hostMatch && (trimP == "" || siteP == "" || siteP == trimP) {
			return s, true
		}
	}
	if trimP != "" {
		for _, s := range sites {
			if siteP := strings.Trim(s.Path, "/"); siteP != "" && siteP == trimP {
				return s, true
			}
		}
	}
	if base, err := url.Parse(strings.TrimSpace(p.cfg.SiteURL)); err == nil && host != "" && strings.EqualFold(base.Hostname(), host) && trimP == "" {
		return p.mainNetworkSite(), true
	}
	return NetworkSite{}, false
}

// WithSwitchedSite runs fn with a principal scoped to siteRef (`switch_to_blog` … `restore_current_blog`).
// The switch is lexical: nothing global is mutated, so restoration cannot be forgotten and concurrent requests
// never observe each other's switched state. Switching to the caller's own site is a no-op scope.
func (p *Panel) WithSwitchedSite(ctx context.Context, pr *Principal, siteRef string, fn func(ctx context.Context, sitePr *Principal, site NetworkSite) error) error {
	if fn == nil {
		return errors.New("admin: WithSwitchedSite requires a callback")
	}
	if pr == nil {
		return ErrUnauthenticated
	}
	site, ok := p.ResolveNetworkSiteRef(siteRef)
	if !ok {
		return fmt.Errorf("%w: unknown site %q", ErrNotFound, siteRef)
	}
	if site.Deleted {
		return fmt.Errorf("%w: site %q is deleted", ErrNotFound, site.Slug)
	}
	frames, _ := ctx.Value(switchedSiteCtxKey{}).([]SwitchedSiteFrame)
	if len(frames) >= maxSwitchedSiteDepth {
		return fmt.Errorf("admin: switch_to_blog nesting exceeds %d levels", maxSwitchedSiteDepth)
	}
	var sitePr *Principal
	if networkSiteTenantID(site) == strings.TrimSpace(pr.TenantID) {
		cp := *pr
		sitePr = &cp
	} else {
		switched, resolved, err := p.SwitchToBlog(pr, firstNonEmpty(site.Slug, "root"))
		if err != nil {
			return err
		}
		sitePr, site = switched, resolved
	}
	sitePr.Attributes = maps.Clone(sitePr.Attributes)
	if sitePr.Attributes == nil {
		sitePr.Attributes = make(map[string]string)
	}
	sitePr.Attributes["switched_from_tenant"] = strings.TrimSpace(pr.TenantID)
	next := append(slices.Clone(frames), SwitchedSiteFrame{Site: site, FromTenantID: strings.TrimSpace(pr.TenantID)})
	return fn(context.WithValue(ctx, switchedSiteCtxKey{}, next), sitePr, site)
}

// NetworkSiteBaseURL returns the public base URL for a site (domain-mapped or subdirectory).
func (p *Panel) NetworkSiteBaseURL(site NetworkSite) string {
	base := strings.TrimRight(firstNonEmpty(strings.TrimSpace(p.cfg.SiteURL), "http://127.0.0.1"), "/")
	if networkSiteTenantID(site) == "" {
		return base
	}
	sitePath := strings.Trim(site.Path, "/")
	if site.Domain != "" {
		scheme := "https"
		if u, err := url.Parse(base); err == nil && u.Scheme != "" {
			scheme = u.Scheme
		}
		out := scheme + "://" + site.Domain
		if sitePath != "" {
			out += "/" + sitePath
		}
		return out
	}
	return base + "/" + firstNonEmpty(sitePath, site.Slug)
}

// SyndicationResult reports one target of `SyndicateContentToSites`.
type SyndicationResult struct {
	Site         string `json:"site"`
	ContentID    string `json:"content_id"`
	Created      bool   `json:"created"`
	CanonicalURL string `json:"canonical_url"`
}

const syndicatedFromField = "_rg_syndicated_from"

// SyndicateContentToSites copies a source item into target sites with a `canonical_url` pointing at the source
// permalink. Re-syndicating updates the existing copy (matched by `_rg_syndicated_from`) instead of duplicating.
func (p *Panel) SyndicateContentToSites(ctx context.Context, pr *Principal, sourceSiteRef, contentType, contentID string, targetSiteRefs []string, status ContentStatus) ([]SyndicationResult, error) {
	if err := p.requireNetworkSuperAdmin(pr); err != nil {
		return nil, err
	}
	if len(targetSiteRefs) == 0 {
		return nil, errors.New("admin: at least one target site is required")
	}
	var src ContentItem
	var srcSite NetworkSite
	if err := p.WithSwitchedSite(ctx, pr, sourceSiteRef, func(_ context.Context, spr *Principal, site NetworkSite) error {
		it, _, err := p.GetContent(networkSiteTenantID(site), contentType, contentID)
		if err != nil {
			return err
		}
		if strings.TrimSpace(it.TenantID) != networkSiteTenantID(site) {
			return ErrNotFound
		}
		src, srcSite = it, site
		return nil
	}); err != nil {
		return nil, err
	}
	canonical := contentCanonicalURL(p.NetworkSiteBaseURL(srcSite), src)
	sourceKey := firstNonEmpty(networkSiteTenantID(srcSite), "root") + ":" + src.ID
	var results []SyndicationResult
	for _, ref := range targetSiteRefs {
		err := p.WithSwitchedSite(ctx, pr, ref, func(sctx context.Context, spr *Principal, site NetworkSite) error {
			tid := networkSiteTenantID(site)
			if tid == networkSiteTenantID(srcSite) {
				return fmt.Errorf("admin: cannot syndicate %s into its own site", src.ID)
			}
			existingID := ""
			for _, it := range p.ListContent(tid, src.Type, "", "") {
				if strings.TrimSpace(it.TenantID) == tid && it.Fields != nil && fmt.Sprint(it.Fields[syndicatedFromField]) == sourceKey {
					existingID = it.ID
					break
				}
			}
			fields := cloneRecord(src.Fields)
			if fields == nil {
				fields = make(Record)
			}
			fields[syndicatedFromField] = sourceKey
			fields["syndicated_source_site"] = firstNonEmpty(srcSite.Title, srcSite.Slug)
			fields["canonical_url"] = canonical
			in := contentInputFromItem(src, src.Title, src.Excerpt, slices.Clone(src.Blocks), fields, "Syndicated from "+sourceKey)
			in.AuthorID = spr.ID
			in.ParentID = ""
			in.FeaturedMediaID = ""
			in.TermIDs = nil
			if status != "" {
				in.Status = status
			}
			saved, err := p.SaveContent(sctx, spr, src.Type, existingID, in)
			if err != nil {
				return err
			}
			results = append(results, SyndicationResult{Site: site.Slug, ContentID: saved.ID, Created: existingID == "", CanonicalURL: canonical})
			return nil
		})
		if err != nil {
			return results, err
		}
	}
	_ = p.recordAudit(ctx, pr, "network.syndicate", "network", src.ID, fmt.Sprintf("Syndicated %s %q to %d site(s)", src.Type, src.Title, len(results)), nil)
	return results, nil
}

// NetworkSearchReplaceOptions configures `SearchReplaceNetwork` (`wp search-replace` with `--network` / `--url`).
type NetworkSearchReplaceOptions struct {
	Old               string   `json:"old"`
	New               string   `json:"new"`
	Regex             bool     `json:"regex,omitempty"`
	RegexFlags        string   `json:"regex_flags,omitempty"` // any of i, m, s, U
	DryRun            bool     `json:"dry_run"`
	Network           bool     `json:"network,omitempty"`
	Sites             []string `json:"sites,omitempty"`        // site refs; empty (without Network) = caller's current site
	Tables            []string `json:"tables,omitempty"`       // empty = all supported tables
	SkipTables        []string `json:"skip_tables,omitempty"`  // supports `*` wildcards
	SkipColumns       []string `json:"skip_columns,omitempty"` // e.g. guid, post_excerpt, meta_value
	PostType          string   `json:"post_type,omitempty"`
	ReportChangedOnly bool     `json:"report_changed_only,omitempty"`
	PreviewLimit      int      `json:"preview_limit,omitempty"` // default 50, max 500
}

// NetworkSearchReplaceRow summarizes one site/table/column.
type NetworkSearchReplaceRow struct {
	Site         string `json:"site"`
	Table        string `json:"table"`
	Column       string `json:"column"`
	Replacements int    `json:"replacements"`
	Rows         int    `json:"rows"`
}

// SearchReplacePreview is a before/after excerpt with UTF-16 match ranges (for DOM `Range` highlighting).
type SearchReplacePreview struct {
	Site         string   `json:"site"`
	Table        string   `json:"table"`
	Column       string   `json:"column"`
	RowID        string   `json:"row_id"`
	Before       string   `json:"before"`
	After        string   `json:"after"`
	BeforeRanges [][2]int `json:"before_ranges"`
	AfterRanges  [][2]int `json:"after_ranges"`
	ClippedStart bool     `json:"clipped_start,omitempty"`
	ClippedEnd   bool     `json:"clipped_end,omitempty"`
}

// NetworkSearchReplaceReport is the dry-run or committed result of `SearchReplaceNetwork`.
type NetworkSearchReplaceReport struct {
	Old               string                    `json:"old"`
	New               string                    `json:"new"`
	Regex             bool                      `json:"regex"`
	DryRun            bool                      `json:"dry_run"`
	Network           bool                      `json:"network"`
	Sites             []string                  `json:"sites"`
	TotalReplacements int                       `json:"total_replacements"`
	TotalRowsAffected int                       `json:"total_rows_affected"`
	Rows              []NetworkSearchReplaceRow `json:"rows"`
	Preview           []SearchReplacePreview    `json:"preview"`
	PreviewTruncated  bool                      `json:"preview_truncated,omitempty"`
}

// SearchReplaceTables lists the logical WordPress tables covered by `SearchReplaceNetwork`.
var SearchReplaceTables = []string{"wp_posts", "wp_postmeta", "wp_terms", "wp_term_taxonomy", "wp_comments", "wp_options"}

type srMatcher struct {
	lit  string
	re   *regexp.Regexp
	repl string
}

var srBackrefRe = regexp.MustCompile(`\\(\d+)`)

var srNewlineNormalizer = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func newSRMatcher(old, repl string, regex bool, flags string) (*srMatcher, error) {
	if old == "" {
		return nil, errors.New("admin: search string must not be empty")
	}
	if !regex {
		return &srMatcher{lit: old, repl: repl}, nil
	}
	var f strings.Builder
	for _, c := range flags {
		switch c {
		case 'i', 'm', 's', 'U':
			if !strings.ContainsRune(f.String(), c) {
				f.WriteRune(c)
			}
		default:
			return nil, fmt.Errorf("admin: unsupported regex flag %q (supported: i, m, s, U)", c)
		}
	}
	pat := old
	if f.Len() > 0 {
		pat = "(?" + f.String() + ")" + old
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, fmt.Errorf("admin: invalid regex: %w", err)
	}
	if re.MatchString("") {
		return nil, errors.New("admin: regex must not match the empty string")
	}
	// Accept PCRE-style `\1` backreferences as well as Go `$1` / `${1}`.
	return &srMatcher{re: re, repl: srBackrefRe.ReplaceAllString(repl, "$${${1}}")}, nil
}

func (m *srMatcher) indexes(s string) [][]int {
	if m.re != nil {
		return m.re.FindAllStringSubmatchIndex(s, -1)
	}
	var out [][]int
	for start := 0; start <= len(s); {
		i := strings.Index(s[start:], m.lit)
		if i < 0 {
			break
		}
		a := start + i
		out = append(out, []int{a, a + len(m.lit)})
		start = a + len(m.lit)
	}
	return out
}

func (m *srMatcher) replace(s string) (string, int) {
	if m.re == nil {
		n := strings.Count(s, m.lit)
		if n == 0 {
			return s, 0
		}
		return strings.ReplaceAll(s, m.lit, m.repl), n
	}
	n := len(m.re.FindAllStringIndex(s, -1))
	if n == 0 {
		return s, 0
	}
	return m.re.ReplaceAllString(s, m.repl), n
}

// replaceWithRanges replaces within s and returns byte ranges of matches (before) and replacements (after).
func (m *srMatcher) replaceWithRanges(s string) (string, [][2]int, [][2]int) {
	var b strings.Builder
	var before, after [][2]int
	last := 0
	for _, ix := range m.indexes(s) {
		b.WriteString(s[last:ix[0]])
		rep := m.repl
		if m.re != nil {
			rep = string(m.re.ExpandString(nil, m.repl, s, ix))
		}
		st := b.Len()
		b.WriteString(rep)
		before = append(before, [2]int{ix[0], ix[1]})
		after = append(after, [2]int{st, b.Len()})
		last = ix[1]
	}
	b.WriteString(s[last:])
	return b.String(), before, after
}

// replaceJSONAware rewrites strings holding JSON objects/arrays structurally (decode -> walk -> encode) so a
// replacement containing quotes or backslashes can never corrupt the stored document; numbers/keys are untouched.
func (m *srMatcher) replaceJSONAware(s string) (string, int) {
	t := strings.TrimSpace(s)
	if len(t) >= 2 && ((t[0] == '{' && t[len(t)-1] == '}') || (t[0] == '[' && t[len(t)-1] == ']')) {
		dec := json.NewDecoder(strings.NewReader(t))
		dec.UseNumber()
		var decoded any
		if dec.Decode(&decoded) == nil && !dec.More() {
			nv, n := m.walkAny(decoded)
			if n == 0 {
				return s, 0
			}
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			if enc.Encode(nv) == nil {
				return strings.TrimSuffix(buf.String(), "\n"), n
			}
		}
	}
	return m.replace(s)
}

func (m *srMatcher) walkAny(v any) (any, int) {
	switch tv := v.(type) {
	case string:
		return m.replaceJSONAware(tv)
	case map[string]any:
		out := make(map[string]any, len(tv))
		total := 0
		for k, x := range tv {
			nx, n := m.walkAny(x)
			out[k] = nx
			total += n
		}
		if total == 0 {
			return v, 0
		}
		return out, total
	case Record:
		nv, n := m.walkAny(map[string]any(tv))
		if n == 0 {
			return v, 0
		}
		return Record(nv.(map[string]any)), n
	case []any:
		out := make([]any, len(tv))
		total := 0
		for i, x := range tv {
			nx, n := m.walkAny(x)
			out[i] = nx
			total += n
		}
		if total == 0 {
			return v, 0
		}
		return out, total
	case []string:
		out := make([]string, len(tv))
		total := 0
		for i, x := range tv {
			nx, n := m.replaceJSONAware(x)
			out[i] = nx
			total += n
		}
		if total == 0 {
			return v, 0
		}
		return out, total
	default:
		return v, 0
	}
}

func srURLAttrKey(k string) bool {
	switch strings.ToLower(k) {
	case "url", "href", "src", "link", "poster":
		return true
	}
	return false
}

// replaceBlock rewrites every textual field of a block (including table cells and attribute values), keeping
// URL fields only when the result is still a safe href/src.
func (m *srMatcher) replaceBlock(blk ContentBlock) (ContentBlock, int, string) {
	out := cloneContentBlock(blk)
	total := 0
	sample := ""
	note := func(orig string, n int) {
		if n > 0 && sample == "" {
			sample = orig
		}
		total += n
	}
	if v, n := m.replace(out.Text); n > 0 {
		note(out.Text, n)
		out.Text = v
	}
	if v, n := m.replace(out.Caption); n > 0 {
		note(out.Caption, n)
		out.Caption = v
	}
	if v, n := m.replace(out.Alt); n > 0 {
		note(out.Alt, n)
		out.Alt = v
	}
	if v, n := m.replace(out.URL); n > 0 && IsSafeHrefOrSrc(v) {
		note(out.URL, n)
		out.URL = v
	}
	for i, it := range out.Items {
		if v, n := m.replace(it); n > 0 {
			note(it, n)
			out.Items[i] = v
		}
	}
	for i, h := range out.Headers {
		if v, n := m.replace(h); n > 0 {
			note(h, n)
			out.Headers[i] = v
		}
	}
	for ri, row := range out.Rows {
		for ci, cell := range row {
			if v, n := m.replace(cell); n > 0 {
				note(cell, n)
				out.Rows[ri][ci] = v
			}
		}
	}
	for k, av := range out.Attrs {
		v, n := m.replaceJSONAware(av)
		if n == 0 || (srURLAttrKey(k) && !IsSafeHrefOrSrc(v)) {
			continue
		}
		note(av, n)
		out.Attrs[k] = v
	}
	return out, total, sample
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

type srAccum struct {
	rows      map[string]*NetworkSearchReplaceRow
	order     []string
	preview   []SearchReplacePreview
	limit     int
	truncated bool
}

func (a *srAccum) row(site, table, column string) *NetworkSearchReplaceRow {
	key := site + "\x00" + table + "\x00" + column
	r, ok := a.rows[key]
	if !ok {
		r = &NetworkSearchReplaceRow{Site: site, Table: table, Column: column}
		a.rows[key] = r
		a.order = append(a.order, key)
	}
	return r
}

func (a *srAccum) add(m *srMatcher, site, table, column, rowID, original string, reps int) {
	if reps <= 0 {
		return
	}
	r := a.row(site, table, column)
	r.Replacements += reps
	r.Rows++
	if original == "" {
		return
	}
	if len(a.preview) >= a.limit {
		a.truncated = true
		return
	}
	// HTML parsing normalizes CR/CRLF to LF in text nodes; normalize first so UTF-16 ranges line up in the DOM.
	original = srNewlineNormalizer.Replace(original)
	idx := m.indexes(original)
	if len(idx) == 0 {
		return
	}
	ws := max(0, idx[0][0]-48)
	for ws > 0 && !utf8.RuneStart(original[ws]) {
		ws--
	}
	we := min(len(original), idx[0][1]+96)
	for we < len(original) && !utf8.RuneStart(original[we]) {
		we++
	}
	snippet := original[ws:we]
	after, bR, aR := m.replaceWithRanges(snippet)
	conv := func(s string, rs [][2]int) [][2]int {
		out := make([][2]int, 0, len(rs))
		for _, rg := range rs {
			out = append(out, [2]int{utf16Len(s[:rg[0]]), utf16Len(s[:rg[1]])})
		}
		return out
	}
	a.preview = append(a.preview, SearchReplacePreview{
		Site: site, Table: table, Column: column, RowID: rowID,
		Before: snippet, After: after,
		BeforeRanges: conv(snippet, bR), AfterRanges: conv(after, aR),
		ClippedStart: ws > 0, ClippedEnd: we < len(original),
	})
}

func srTableSelected(name string, tables []string, skip []string) bool {
	if len(tables) > 0 && !slices.Contains(tables, name) {
		return false
	}
	for _, pat := range skip {
		if ok, _ := path.Match(pat, name); ok || pat == name {
			return false
		}
	}
	return true
}

// SearchReplaceNetwork performs WP-CLI `search-replace` across one site, selected sites (`--url`) or the whole
// network (`--network`), covering posts (incl. synced patterns), post meta, terms, comments and options. Values are
// rewritten structurally (block fields, nested meta maps/slices, JSON-in-string), never as raw serialized bytes.
func (p *Panel) SearchReplaceNetwork(ctx context.Context, pr *Principal, opts NetworkSearchReplaceOptions) (NetworkSearchReplaceReport, error) {
	if pr == nil {
		return NetworkSearchReplaceReport{}, ErrUnauthenticated
	}
	m, err := newSRMatcher(opts.Old, opts.New, opts.Regex, opts.RegexFlags)
	if err != nil {
		return NetworkSearchReplaceReport{}, err
	}
	rep := NetworkSearchReplaceReport{Old: opts.Old, New: opts.New, Regex: opts.Regex, DryRun: opts.DryRun, Network: opts.Network}

	var refs []string
	switch {
	case opts.Network:
		if err := p.requireNetworkSuperAdmin(pr); err != nil {
			return rep, err
		}
		refs = append(refs, "root")
		for _, s := range p.ListNetworkSites() {
			if !s.Deleted {
				refs = append(refs, s.Slug)
			}
		}
	case len(opts.Sites) > 0:
		for _, ref := range opts.Sites {
			s, ok := p.ResolveNetworkSiteRef(ref)
			if !ok {
				return rep, fmt.Errorf("%w: unknown site %q", ErrNotFound, ref)
			}
			refs = append(refs, firstNonEmpty(s.Slug, "root"))
		}
	default:
		refs = append(refs, firstNonEmpty(strings.TrimSpace(pr.TenantID), "root"))
	}
	slices.Sort(refs)
	refs = slices.Compact(refs)

	var tables []string
	for _, t := range opts.Tables {
		if s := strings.ToLower(strings.TrimSpace(t)); s != "" {
			if !slices.Contains(SearchReplaceTables, s) {
				return rep, fmt.Errorf("admin: unsupported table %q (supported: %s)", t, strings.Join(SearchReplaceTables, ", "))
			}
			tables = append(tables, s)
		}
	}
	skipCols := make(map[string]bool, len(opts.SkipColumns))
	for _, c := range opts.SkipColumns {
		if s := strings.ToLower(strings.TrimSpace(c)); s != "" {
			skipCols[s] = true
		}
	}
	limit := opts.PreviewLimit
	if limit <= 0 {
		limit = 50
	}
	acc := &srAccum{rows: make(map[string]*NetworkSearchReplaceRow), limit: min(limit, 500)}
	sel := func(name string) bool { return srTableSelected(name, tables, opts.SkipTables) }

	for _, ref := range refs {
		err := p.WithSwitchedSite(ctx, pr, ref, func(sctx context.Context, spr *Principal, site NetworkSite) error {
			if err := p.checkCapability(sctx, spr, "cli.search_replace", "tools", "manage_options"); err != nil {
				return err
			}
			rep.Sites = append(rep.Sites, firstNonEmpty(site.Slug, "root"))
			return p.searchReplaceSite(sctx, spr, firstNonEmpty(site.Slug, "root"), networkSiteTenantID(site), m, opts, sel, skipCols, acc)
		})
		if err != nil {
			return rep, err
		}
	}

	for _, key := range acc.order {
		r := acc.rows[key]
		rep.TotalReplacements += r.Replacements
		rep.TotalRowsAffected += r.Rows
		if opts.ReportChangedOnly && r.Replacements == 0 {
			continue
		}
		rep.Rows = append(rep.Rows, *r)
	}
	rep.Preview = acc.preview
	rep.PreviewTruncated = acc.truncated
	if !opts.DryRun && rep.TotalReplacements > 0 {
		_ = p.recordAudit(ctx, pr, "cli.search_replace", "tools", strings.Join(rep.Sites, ","),
			fmt.Sprintf("Replaced %q -> %q (%d replacements across %d rows on %d site(s))", opts.Old, opts.New, rep.TotalReplacements, rep.TotalRowsAffected, len(rep.Sites)), nil)
	}
	return rep, nil
}

func (p *Panel) searchReplaceSite(ctx context.Context, spr *Principal, siteLabel, tid string, m *srMatcher, opts NetworkSearchReplaceOptions, sel func(string) bool, skipCols map[string]bool, acc *srAccum) error {
	note := fmt.Sprintf("search-replace %q -> %q", opts.Old, opts.New)
	touch := func(table string, cols ...string) {
		for _, c := range cols {
			if !skipCols[c] {
				acc.row(siteLabel, table, c)
			}
		}
	}

	// wp_posts (posts, pages, CPTs, synced patterns) + wp_postmeta
	if sel("wp_posts") {
		touch("wp_posts", "post_title", "post_excerpt", "post_content")
	}
	if sel("wp_postmeta") {
		touch("wp_postmeta", "meta_value")
	}
	if sel("wp_posts") || sel("wp_postmeta") {
		for _, it := range p.ListContent(tid, Slugify(opts.PostType), "", "") {
			if err := ctx.Err(); err != nil {
				return err
			}
			if strings.TrimSpace(it.TenantID) != tid {
				continue
			}
			dirty := false
			title, excerpt, blocks, fields := it.Title, it.Excerpt, it.Blocks, it.Fields
			if sel("wp_posts") {
				if !skipCols["post_title"] {
					if v, n := m.replace(it.Title); n > 0 {
						acc.add(m, siteLabel, "wp_posts", "post_title", it.ID, it.Title, n)
						title, dirty = v, true
					}
				}
				if !skipCols["post_excerpt"] {
					if v, n := m.replace(it.Excerpt); n > 0 {
						acc.add(m, siteLabel, "wp_posts", "post_excerpt", it.ID, it.Excerpt, n)
						excerpt, dirty = v, true
					}
				}
				if !skipCols["post_content"] && len(it.Blocks) > 0 {
					next := make([]ContentBlock, len(it.Blocks))
					total, sample := 0, ""
					for i, b := range it.Blocks {
						nb, n, s := m.replaceBlock(b)
						next[i] = nb
						total += n
						if sample == "" {
							sample = s
						}
					}
					if total > 0 {
						acc.add(m, siteLabel, "wp_posts", "post_content", it.ID, sample, total)
						blocks, dirty = next, true
					}
				}
			}
			if sel("wp_postmeta") && !skipCols["meta_value"] && len(it.Fields) > 0 {
				if nv, n := m.walkAny(map[string]any(it.Fields)); n > 0 {
					sample := ""
					keys := slices.Sorted(maps.Keys(it.Fields))
					for _, k := range keys {
						if s, ok := it.Fields[k].(string); ok && len(m.indexes(s)) > 0 {
							sample = s
							break
						}
					}
					acc.add(m, siteLabel, "wp_postmeta", "meta_value", it.ID, sample, n)
					fields, dirty = Record(nv.(map[string]any)), true
				}
			}
			if dirty && !opts.DryRun {
				if _, err := p.SaveContent(ctx, spr, it.Type, it.ID, contentInputFromItem(it, title, excerpt, blocks, fields, note)); err != nil {
					return fmt.Errorf("site %s: %s %s: %w", siteLabel, it.Type, it.ID, err)
				}
			}
		}
		if sel("wp_posts") && (opts.PostType == "" || Slugify(opts.PostType) == "wp-block") {
			for _, sb := range p.ListSyncedBlocks(tid, "") {
				if err := ctx.Err(); err != nil {
					return err
				}
				dirty := false
				title := sb.Title
				if !skipCols["post_title"] {
					if v, n := m.replace(sb.Title); n > 0 {
						acc.add(m, siteLabel, "wp_posts", "post_title", sb.ID, sb.Title, n)
						title, dirty = v, true
					}
				}
				blocks := sb.Blocks
				if !skipCols["post_content"] {
					next := make([]ContentBlock, len(sb.Blocks))
					total, sample := 0, ""
					for i, b := range sb.Blocks {
						nb, n, s := m.replaceBlock(b)
						next[i] = nb
						total += n
						if sample == "" {
							sample = s
						}
					}
					if total > 0 {
						acc.add(m, siteLabel, "wp_posts", "post_content", sb.ID, sample, total)
						blocks, dirty = next, true
					}
				}
				if dirty && !opts.DryRun {
					if _, err := p.SaveSyncedBlock(ctx, spr, SyncedBlockInput{
						ID: sb.ID, Slug: sb.Slug, Title: title, Description: sb.Description,
						Category: sb.Category, SyncStatus: sb.SyncStatus, Blocks: blocks,
					}); err != nil {
						return fmt.Errorf("site %s: wp_block %s: %w", siteLabel, sb.ID, err)
					}
				}
			}
		}
	}

	// wp_terms (name) + wp_term_taxonomy (description)
	if sel("wp_terms") {
		touch("wp_terms", "name")
	}
	if sel("wp_term_taxonomy") {
		touch("wp_term_taxonomy", "description")
	}
	if sel("wp_terms") || sel("wp_term_taxonomy") {
		for _, tm := range p.ListTerms(tid, "") {
			if err := ctx.Err(); err != nil {
				return err
			}
			if strings.TrimSpace(tm.TenantID) != tid {
				continue
			}
			name, desc, dirty := tm.Name, tm.Description, false
			if sel("wp_terms") && !skipCols["name"] {
				if v, n := m.replace(tm.Name); n > 0 {
					acc.add(m, siteLabel, "wp_terms", "name", tm.ID, tm.Name, n)
					name, dirty = v, true
				}
			}
			if sel("wp_term_taxonomy") && !skipCols["description"] {
				if v, n := m.replace(tm.Description); n > 0 {
					acc.add(m, siteLabel, "wp_term_taxonomy", "description", tm.ID, tm.Description, n)
					desc, dirty = v, true
				}
			}
			if dirty && !opts.DryRun {
				if _, err := p.UpdateTerm(ctx, spr, tm.ID, name, tm.Slug, tm.ParentID, desc); err != nil {
					return fmt.Errorf("site %s: term %s: %w", siteLabel, tm.ID, err)
				}
			}
		}
	}

	// wp_comments (comment_content, comment_author_url)
	if sel("wp_comments") && p.cms != nil {
		touch("wp_comments", "comment_content", "comment_author_url")
		p.cms.mu.RLock()
		comments := make([]Comment, 0, len(p.cms.Comments))
		for _, c := range p.cms.Comments {
			if strings.TrimSpace(c.TenantID) == tid {
				comments = append(comments, c)
			}
		}
		p.cms.mu.RUnlock()
		sort.Slice(comments, func(i, j int) bool { return comments[i].ID < comments[j].ID })
		for _, c := range comments {
			if err := ctx.Err(); err != nil {
				return err
			}
			body, authorURL, dirty := c.Body, c.AuthorURL, false
			if !skipCols["comment_content"] {
				if v, n := m.replace(c.Body); n > 0 {
					acc.add(m, siteLabel, "wp_comments", "comment_content", c.ID, c.Body, n)
					body, dirty = v, true
				}
			}
			if !skipCols["comment_author_url"] {
				if v, n := m.replace(c.AuthorURL); n > 0 && (v == "" || IsSafeHrefOrSrc(v)) {
					acc.add(m, siteLabel, "wp_comments", "comment_author_url", c.ID, c.AuthorURL, n)
					authorURL, dirty = v, true
				}
			}
			if dirty && !opts.DryRun {
				if _, err := p.UpdateComment(ctx, spr, c.ID, c.AuthorName, c.AuthorEmail, authorURL, body, c.Status); err != nil {
					return fmt.Errorf("site %s: comment %s: %w", siteLabel, c.ID, err)
				}
			}
		}
	}

	// wp_options (blogname, blogdescription, siteurl, home)
	if sel("wp_options") && !skipCols["option_value"] {
		touch("wp_options", "option_value")
		gs := p.GetGeneralSettings(tid)
		dirty := false
		for _, opt := range []struct {
			name string
			ptr  *string
			url  bool
		}{
			{"blogname", &gs.SiteTitle, false},
			{"blogdescription", &gs.Tagline, false},
			{"siteurl", &gs.SiteURL, true},
			{"home", &gs.HomeURL, true},
		} {
			if skipCols[opt.name] {
				continue
			}
			if v, n := m.replace(*opt.ptr); n > 0 && (!opt.url || v == "" || IsSafeHrefOrSrc(v)) {
				acc.add(m, siteLabel, "wp_options", "option_value", opt.name, *opt.ptr, n)
				*opt.ptr, dirty = v, true
			}
		}
		if dirty && !opts.DryRun {
			if _, err := p.SaveGeneralSettings(ctx, spr, gs); err != nil {
				return fmt.Errorf("site %s: options: %w", siteLabel, err)
			}
		}
	}
	return nil
}

// ============================================================================
// V39 WP-CLI: `wp search-replace --network|--url|--regex|--skip-columns|...`,
// `wp site syndicate` (RawGo extension)
// ============================================================================

func splitCLIList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (p *Panel) runV39CLICommand(ctx context.Context, pr *Principal, tid, format string, pos []string, flags map[string]string, stdout, stderr io.Writer) (int, bool) {
	_ = tid
	if len(pos) == 0 {
		return 0, false
	}
	switch pos[0] {
	case "search-replace":
		advanced := flags["network"] == "true" || flags["url"] != "" || flags["regex"] == "true" || flags["regex-flags"] != "" ||
			flags["skip-columns"] != "" || flags["skip-tables"] != "" || flags["report-changed-only"] == "true" || len(pos) > 3
		if !advanced {
			return 0, false // classic single-site V28 path
		}
		if len(pos) < 3 {
			fmt.Fprintln(stderr, "Error: search-replace requires <old> <new> [<table>...] [--network] [--url=<site>] [--regex] [--dry-run]")
			return 2, true
		}
		opts := NetworkSearchReplaceOptions{
			Old:               pos[1],
			New:               pos[2],
			Regex:             flags["regex"] == "true",
			RegexFlags:        flags["regex-flags"],
			DryRun:            flags["dry-run"] == "true",
			Network:           flags["network"] == "true",
			Tables:            pos[3:],
			SkipTables:        splitCLIList(flags["skip-tables"]),
			SkipColumns:       splitCLIList(flags["skip-columns"]),
			PostType:          firstNonEmpty(flags["post_type"], flags["post-type"]),
			ReportChangedOnly: flags["report-changed-only"] == "true",
		}
		if u := strings.TrimSpace(flags["url"]); u != "" && !opts.Network {
			opts.Sites = []string{u}
		}
		rep, err := p.SearchReplaceNetwork(ctx, pr, opts)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1, true
		}
		switch format {
		case "count":
			fmt.Fprintln(stdout, rep.TotalReplacements)
			return 0, true
		case "json":
			writeCLIRows(stdout, "json", nil, nil, rep)
			return 0, true
		}
		rows := make([][]string, 0, len(rep.Rows))
		for _, r := range rep.Rows {
			rows = append(rows, []string{r.Site, r.Table, r.Column, strconv.Itoa(r.Replacements), strconv.Itoa(r.Rows)})
		}
		writeCLIRows(stdout, format, []string{"Site", "Table", "Column", "Replacements", "Rows"}, rows, rep)
		if format == "table" {
			if rep.DryRun {
				fmt.Fprintf(stdout, "Success: %d replacements to be made.\n", rep.TotalReplacements)
			} else {
				fmt.Fprintf(stdout, "Success: Made %d replacements.\n", rep.TotalReplacements)
			}
		}
		return 0, true

	case "site":
		if len(pos) < 2 || pos[1] != "syndicate" {
			return 0, false
		}
		if len(pos) < 5 || strings.TrimSpace(flags["to"]) == "" {
			fmt.Fprintln(stderr, "Error: site syndicate requires <source-site> <post-type> <id> --to=<site>[,<site>] [--status=draft]")
			return 2, true
		}
		results, err := p.SyndicateContentToSites(ctx, pr, pos[2], pos[3], pos[4], splitCLIList(flags["to"]), ContentStatus(strings.TrimSpace(flags["status"])))
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1, true
		}
		rows := make([][]string, 0, len(results))
		for _, r := range results {
			rows = append(rows, []string{r.Site, r.ContentID, strconv.FormatBool(r.Created), r.CanonicalURL})
		}
		writeCLIRows(stdout, format, []string{"site", "id", "created", "canonical_url"}, rows, results)
		if format == "table" {
			fmt.Fprintf(stdout, "Success: Syndicated to %d site(s).\n", len(results))
		}
		return 0, true
	}
	return 0, false
}
