package admin

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MetaQueryGroup expresses recursive AND/OR filter groups over custom fields.
type MetaQueryGroup struct {
	Relation string           `json:"relation,omitempty"` // AND (default) | OR
	Clauses  []MetaClause     `json:"clauses,omitempty"`
	Groups   []MetaQueryGroup `json:"groups,omitempty"`
}

// MetaClause compares a single custom field against typed target values.
type MetaClause struct {
	Field    string `json:"field"`
	Operator string `json:"operator,omitempty"` // =, !=, >, >=, <, <=, IN, NOT IN, BETWEEN, EXISTS, NOT EXISTS, CONTAINS, STARTS_WITH
	Value    any    `json:"value,omitempty"`
	Values   []any  `json:"values,omitempty"`
	Type     string `json:"type,omitempty"` // auto (default) | string | number | date | boolean
}

// TaxQueryGroup expresses recursive AND/OR filter groups over taxonomy terms.
type TaxQueryGroup struct {
	Relation string          `json:"relation,omitempty"` // AND (default) | OR
	Clauses  []TaxClause     `json:"clauses,omitempty"`
	Groups   []TaxQueryGroup `json:"groups,omitempty"`
}

// TaxClause filters entries by taxonomy term membership (optionally expanding hierarchical descendants).
type TaxClause struct {
	Taxonomy        string   `json:"taxonomy"`
	Field           string   `json:"field,omitempty"`    // id (default) | slug
	Terms           []string `json:"terms,omitempty"`    // Term IDs or slugs
	Operator        string   `json:"operator,omitempty"` // IN (default) | NOT IN | AND | EXISTS
	IncludeChildren bool     `json:"include_children,omitempty"`
}

// RelClause filters entries by directed or undirected relationship edges.
type RelClause struct {
	Field       string   `json:"field,omitempty"`     // Relationship field name (optional if Direction="inbound")
	Direction   string   `json:"direction,omitempty"` // outbound (default) | inbound | any
	TargetTypes []string `json:"target_types,omitempty"`
	TargetIDs   []string `json:"target_ids,omitempty"`
}

// ContentSortSpec defines a single sort criterion across core columns or typed custom fields.
type ContentSortSpec struct {
	Field   string `json:"field"` // published_at | updated_at | created_at | title | slug | menu_order | meta:<field> | <field>
	Desc    bool   `json:"desc,omitempty"`
	Numeric bool   `json:"numeric,omitempty"`
}

// ContentPreloadSpec configures zero-N+1 batched eager loading of media, authors, terms, and N-hop relationships.
type ContentPreloadSpec struct {
	Media         bool     `json:"media,omitempty"`
	Authors       bool     `json:"authors,omitempty"`
	Terms         bool     `json:"terms,omitempty"`
	Relationships []string `json:"relationships,omitempty"` // Relationship field names or "*" for all
	MaxDepth      int      `json:"max_depth,omitempty"`     // Default 1 when Relationships non-empty; capped at 4 with cycle guard
}

// ContentQuery specifies a rich, capability-aware query across CPTs, custom fields, taxonomies, and relationships.
type ContentQuery struct {
	TenantID        string             `json:"tenant_id,omitempty"`
	ContentTypes    []string           `json:"content_types,omitempty"`
	Statuses        []ContentStatus    `json:"statuses,omitempty"`
	Visibility      string             `json:"visibility,omitempty"`
	AuthorIDs       []string           `json:"author_ids,omitempty"`
	IDs             []string           `json:"ids,omitempty"`
	ExcludeIDs      []string           `json:"exclude_ids,omitempty"`
	ParentID        *string            `json:"parent_id,omitempty"`
	Search          string             `json:"search,omitempty"`
	MetaQuery       *MetaQueryGroup    `json:"meta_query,omitempty"`
	TaxQuery        *TaxQueryGroup     `json:"tax_query,omitempty"`
	RelQuery        []RelClause        `json:"rel_query,omitempty"`
	Sort            []ContentSortSpec  `json:"sort,omitempty"`
	FacetFields     []string           `json:"facet_fields,omitempty"`
	FacetTaxonomies []string           `json:"facet_taxonomies,omitempty"`
	Page            int                `json:"page,omitempty"`
	PerPage         int                `json:"per_page,omitempty"`
	Cursor          string             `json:"cursor,omitempty"`
	Preload         ContentPreloadSpec `json:"preload,omitempty"`
	PublicOnly      bool               `json:"public_only,omitempty"`
	ForceNaiveScan  bool               `json:"force_naive_scan,omitempty"`
}

// HydratedRelatedItem represents a batch-resolved polymorphic relationship target with optional pivot metadata.
type HydratedRelatedItem struct {
	FieldName   string               `json:"field_name,omitempty"`
	TargetType  string               `json:"target_type"`
	TargetID    string               `json:"target_id"`
	Order       int                  `json:"order"`
	PivotFields Record               `json:"pivot_fields,omitempty"`
	Post        *HydratedContentItem `json:"post,omitempty"`
	Term        *Term                `json:"term,omitempty"`
	User        *UserAccount         `json:"user,omitempty"`
	Media       *MediaItem           `json:"media,omitempty"`
	Resource    Record               `json:"resource,omitempty"`
}

// HydratedContentItem wraps a ContentItem with batch-preloaded Author, Terms, Media, Permalink, and Related graphs.
type HydratedContentItem struct {
	Item      ContentItem                      `json:"item"`
	Permalink string                           `json:"permalink,omitempty"`
	Author    *UserAccount                     `json:"author,omitempty"`
	Terms     []Term                           `json:"terms,omitempty"`
	Media     map[string]MediaItem             `json:"media,omitempty"`
	Related   map[string][]HydratedRelatedItem `json:"related,omitempty"`
}

// FacetBucket summarizes live value distribution for faceted archive filtering.
type FacetBucket struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

// ContentQueryResult carries paginated HydratedContentItems, cursor tokens, live facets, and execution diagnostics.
type ContentQueryResult struct {
	Items          []HydratedContentItem    `json:"items"`
	Total          int                      `json:"total"`
	Page           int                      `json:"page"`
	PerPage        int                      `json:"per_page"`
	TotalPages     int                      `json:"total_pages"`
	NextCursor     string                   `json:"next_cursor,omitempty"`
	HasMore        bool                     `json:"has_more"`
	Facets         map[string][]FacetBucket `json:"facets,omitempty"`
	QueryStrategy  string                   `json:"query_strategy"` // sql_indexed | sql_naive_scan | memory_scan
	CandidateCount int                      `json:"candidate_count"`
}

// --- SQL Projection Tables & Dedicated CPT Flat-Table DDL ---

func (b *SQLCMSBackend) ensureV11SQLTables(ctx context.Context) error {
	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_admin_cms_content_type_status ON admin_cms_content (content_type, status, tenant_id, id)`,
		`CREATE TABLE IF NOT EXISTS admin_cms_meta_index (
			entity_kind TEXT NOT NULL,
			entity_subtype TEXT NOT NULL,
			entity_id TEXT NOT NULL,
			tenant_id TEXT NOT NULL,
			field_name TEXT NOT NULL,
			ord INTEGER NOT NULL,
			val_text TEXT NOT NULL,
			val_num REAL,
			has_num INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (entity_kind, entity_id, field_name, ord)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_meta_lookup ON admin_cms_meta_index (entity_kind, field_name, val_text, entity_subtype, tenant_id, entity_id)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_meta_num ON admin_cms_meta_index (entity_kind, field_name, has_num, val_num, entity_subtype, tenant_id, entity_id)`,
		`CREATE TABLE IF NOT EXISTS admin_cms_term_rels (
			entity_kind TEXT NOT NULL,
			entity_id TEXT NOT NULL,
			tenant_id TEXT NOT NULL,
			taxonomy TEXT NOT NULL,
			term_id TEXT NOT NULL,
			term_slug TEXT NOT NULL,
			ord INTEGER NOT NULL,
			PRIMARY KEY (entity_kind, entity_id, term_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_term_rels_tax ON admin_cms_term_rels (entity_kind, taxonomy, term_id, tenant_id, entity_id)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_term_rels_term ON admin_cms_term_rels (entity_kind, term_id, tenant_id, entity_id)`,
		`CREATE TABLE IF NOT EXISTS admin_cms_rel_edges (
			edge_key TEXT PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			source_type TEXT NOT NULL,
			source_id TEXT NOT NULL,
			field_name TEXT NOT NULL,
			target_type TEXT NOT NULL,
			target_id TEXT NOT NULL,
			ord INTEGER NOT NULL,
			pivot_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_rel_ft ON admin_cms_rel_edges (field_name, target_id, target_type, tenant_id, source_type, source_id)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_rel_t ON admin_cms_rel_edges (target_id, target_type, tenant_id, source_type, source_id)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_rel_fs ON admin_cms_rel_edges (field_name, source_id, source_type, tenant_id, target_type, target_id)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_rel_s ON admin_cms_rel_edges (source_id, source_type, tenant_id, target_type, target_id)`,
	}
	for _, stmt := range stmts {
		if _, err := b.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("admin: ensure v11 sql table failed: %w", err)
		}
	}
	return nil
}

type indexedMetaValue struct {
	text   string
	num    float64
	hasNum bool
}

func extractIndexableMetaValues(raw any) []indexedMetaValue {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case string:
		trim := strings.TrimSpace(v)
		if trim == "" {
			return nil
		}
		if f, ok := parseIndexFloat(trim); ok {
			return []indexedMetaValue{{text: trim, num: f, hasNum: true}}
		}
		if ts, ok := parseIndexTimestamp(trim); ok {
			return []indexedMetaValue{{text: trim, num: float64(ts), hasNum: true}}
		}
		return []indexedMetaValue{{text: trim}}
	case bool:
		if v {
			return []indexedMetaValue{{text: "true", num: 1, hasNum: true}}
		}
		return []indexedMetaValue{{text: "false", num: 0, hasNum: true}}
	case int:
		return []indexedMetaValue{{text: strconv.Itoa(v), num: float64(v), hasNum: true}}
	case int64:
		return []indexedMetaValue{{text: strconv.FormatInt(v, 10), num: float64(v), hasNum: true}}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil
		}
		txt := strconv.FormatFloat(v, 'f', -1, 64)
		return []indexedMetaValue{{text: txt, num: v, hasNum: true}}
	case json.Number:
		txt := v.String()
		if f, err := v.Float64(); err == nil {
			return []indexedMetaValue{{text: txt, num: f, hasNum: true}}
		}
		return []indexedMetaValue{{text: txt}}
	case ACFMoneyValue:
		return []indexedMetaValue{
			{text: v.Currency, num: float64(v.AmountMinor), hasNum: true},
		}
	case ACFColorTokenValue:
		if v.Token != "" {
			return []indexedMetaValue{{text: v.Token}, {text: v.Hex}}
		}
		if v.Hex != "" {
			return []indexedMetaValue{{text: v.Hex}}
		}
		return nil
	case ACFDateRangeValue:
		var out []indexedMetaValue
		if v.Start != "" {
			mv := indexedMetaValue{text: v.Start}
			if ts, ok := parseIndexTimestamp(v.Start); ok {
				mv.num = float64(ts)
				mv.hasNum = true
			}
			out = append(out, mv)
		}
		if v.End != "" && v.End != v.Start {
			out = append(out, indexedMetaValue{text: v.End})
		}
		return out
	case ACFDurationValue:
		return []indexedMetaValue{{text: v.ISO8601, num: float64(v.Seconds), hasNum: true}}
	case ACFGeoPointValue:
		return []indexedMetaValue{{text: fmt.Sprintf("%.6f,%.6f", v.Lat, v.Lng)}}
	case []string:
		out := make([]indexedMetaValue, 0, len(v))
		for _, s := range v {
			out = append(out, extractIndexableMetaValues(s)...)
		}
		return out
	case []any:
		out := make([]indexedMetaValue, 0, len(v))
		for _, elem := range v {
			out = append(out, extractIndexableMetaValues(elem)...)
		}
		return out
	case Record:
		return extractIndexableMapMetaValues(map[string]any(v))
	case map[string]any:
		return extractIndexableMapMetaValues(v)
	default:
		s := strings.TrimSpace(fmt.Sprint(raw))
		if s == "" {
			return nil
		}
		if f, ok := parseIndexFloat(s); ok {
			return []indexedMetaValue{{text: s, num: f, hasNum: true}}
		}
		return []indexedMetaValue{{text: s}}
	}
}

func extractIndexableMapMetaValues(m map[string]any) []indexedMetaValue {
	// Money, ColorToken, Duration, DateRange JSON maps after unmarshal
	if cur, hasCur := m["currency"]; hasCur {
		if minor, hasMinor := toFloat64Any(m["amount_minor"]); hasMinor {
			return []indexedMetaValue{{text: fmt.Sprint(cur), num: minor, hasNum: true}}
		}
		if minor, hasMinor := toFloat64Any(m["minor_units"]); hasMinor {
			return []indexedMetaValue{{text: fmt.Sprint(cur), num: minor, hasNum: true}}
		}
	}
	if secs, hasSecs := toFloat64Any(m["seconds"]); hasSecs {
		if iso, ok := m["iso8601"].(string); ok && iso != "" {
			return []indexedMetaValue{{text: iso, num: secs, hasNum: true}}
		}
	}
	if hex, ok := m["hex"].(string); ok && hex != "" {
		var out []indexedMetaValue
		if tok, okT := m["token"].(string); okT && tok != "" {
			out = append(out, indexedMetaValue{text: tok})
		}
		out = append(out, indexedMetaValue{text: hex})
		return out
	}
	if st, ok := m["start"].(string); ok && st != "" {
		mv := indexedMetaValue{text: st}
		if ts, okTS := parseIndexTimestamp(st); okTS {
			mv.num = float64(ts)
			mv.hasNum = true
		}
		return []indexedMetaValue{mv}
	}
	if tid, ok := m["target_id"].(string); ok && tid != "" {
		tt := strOrEmpty(m["target_type"])
		if tt != "" {
			return []indexedMetaValue{{text: tid}, {text: tt + ":" + tid}}
		}
		return []indexedMetaValue{{text: tid}}
	}
	return nil
}

func toFloat64Any(v any) (float64, bool) {
	return acfValueAsFloat(v)
}

// IsLayoutOnlyFieldType reports whether ft is a non-data UI organizer (tab, accordion, message, clone placeholder).
func IsLayoutOnlyFieldType(ft ACFFieldType) bool {
	switch ft {
	case ACFTab, ACFAccordion, ACFClone, ACFFieldType("message"):
		return true
	default:
		return false
	}
}

func cloneContentItem(it ContentItem) ContentItem {
	cp := it
	cp.Blocks = slices.Clone(it.Blocks)
	cp.Fields = cloneRecord(it.Fields)
	cp.TermIDs = slices.Clone(it.TermIDs)
	return cp
}

func (p *Panel) principalMatchesAnyRole(pr *Principal, roles []string) bool {
	if len(roles) == 0 {
		return true
	}
	if pr == nil {
		return false
	}
	if pr.IsSuperAdmin || pr.HasRole("administrator") || pr.HasRole("admin") || pr.HasRole("super_admin") {
		return true
	}
	for _, r := range roles {
		if pr.HasRole(r) {
			return true
		}
	}
	return false
}

func (p *Panel) resolveClonesInFieldSlice(tenantID string, fields []ACFFieldSpec, visited map[string]bool) []ACFFieldSpec {
	registry := make(map[string]FieldGroupSpec)
	for _, fg := range p.FieldGroups(tenantID) {
		registry[fg.Slug] = fg
		if fg.Key != "" {
			registry[fg.Key] = fg
		}
	}
	return expandCloneFields(fields, registry, visited)
}

func parseIndexFloat(s string) (float64, bool) {
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func parseIndexTimestamp(s string) (int64, bool) {
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC().Unix(), true
		}
	}
	return 0, false
}

func (b *SQLCMSBackend) syncV11SQLProjectionsTx(ctx context.Context, tx *sql.Tx, src *CMSState) error {
	if src == nil {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM admin_cms_meta_index"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM admin_cms_term_rels"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM admin_cms_rel_edges"); err != nil {
		return err
	}

	insMeta := fmt.Sprintf(
		"INSERT INTO admin_cms_meta_index (entity_kind, entity_subtype, entity_id, tenant_id, field_name, ord, val_text, val_num, has_num) VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s)",
		b.bind(1), b.bind(2), b.bind(3), b.bind(4), b.bind(5), b.bind(6), b.bind(7), b.bind(8), b.bind(9),
	)
	insertRecordMeta := func(kind, subtype, entityID, tenantID string, rec Record) error {
		for fieldName, rawVal := range rec {
			vals := extractIndexableMetaValues(rawVal)
			for idx, mv := range vals {
				hasNum := 0
				var numArg any
				if mv.hasNum {
					hasNum = 1
					numArg = mv.num
				}
				if _, err := tx.ExecContext(ctx, insMeta, kind, subtype, entityID, tenantID, fieldName, idx, mv.text, numArg, hasNum); err != nil {
					return err
				}
			}
		}
		return nil
	}

	insTermRel := fmt.Sprintf(
		"INSERT INTO admin_cms_term_rels (entity_kind, entity_id, tenant_id, taxonomy, term_id, term_slug, ord) VALUES (%s, %s, %s, %s, %s, %s, %s)",
		b.bind(1), b.bind(2), b.bind(3), b.bind(4), b.bind(5), b.bind(6), b.bind(7),
	)

	for id, it := range src.Content {
		if err := insertRecordMeta("post", it.Type, id, it.TenantID, it.Fields); err != nil {
			return err
		}
		seenTerm := make(map[string]bool, len(it.TermIDs))
		for ord, tid := range it.TermIDs {
			if tid == "" || seenTerm[tid] {
				continue
			}
			seenTerm[tid] = true
			tm, ok := src.Terms[tid]
			tax := tm.Taxonomy
			slug := tm.Slug
			if !ok {
				if p1, p2, cut := strings.Cut(tid, ":"); cut {
					tax, slug = p1, p2
				}
			}
			if _, err := tx.ExecContext(ctx, insTermRel, "post", id, it.TenantID, tax, tid, slug, ord); err != nil {
				return err
			}
		}
	}

	for id, tm := range src.Terms {
		if len(tm.Meta) > 0 {
			if err := insertRecordMeta("taxonomy_term", tm.Taxonomy, id, tm.TenantID, tm.Meta); err != nil {
				return err
			}
		}
	}
	for id, u := range src.Users {
		if len(u.Meta) > 0 {
			if err := insertRecordMeta("user", "user", id, u.TenantID, u.Meta); err != nil {
				return err
			}
		}
		seenTerm := make(map[string]bool, len(u.TermIDs))
		for ord, tid := range u.TermIDs {
			if tid == "" || seenTerm[tid] {
				continue
			}
			seenTerm[tid] = true
			tm := src.Terms[tid]
			if _, err := tx.ExecContext(ctx, insTermRel, "user", id, u.TenantID, tm.Taxonomy, tid, tm.Slug, ord); err != nil {
				return err
			}
		}
	}
	for id, cm := range src.Comments {
		if len(cm.Meta) > 0 {
			if err := insertRecordMeta("comment", cm.ContentType, id, cm.TenantID, cm.Meta); err != nil {
				return err
			}
		}
	}

	insEdge := fmt.Sprintf(
		"INSERT INTO admin_cms_rel_edges (edge_key, tenant_id, source_type, source_id, field_name, target_type, target_id, ord, pivot_json, updated_at) VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s)",
		b.bind(1), b.bind(2), b.bind(3), b.bind(4), b.bind(5), b.bind(6), b.bind(7), b.bind(8), b.bind(9), b.bind(10),
	)
	for key, edge := range src.RelationshipEdges {
		pivJSON := "{}"
		if len(edge.PivotFields) > 0 {
			if raw, err := json.Marshal(edge.PivotFields); err == nil {
				pivJSON = string(raw)
			}
		}
		if _, err := tx.ExecContext(ctx, insEdge,
			key, edge.TenantID, edge.SourceType, edge.SourceID, edge.FieldName,
			edge.TargetType, edge.TargetID, edge.Order, pivJSON,
			edge.UpdatedAt.UTC().Format(time.RFC3339),
		); err != nil {
			return err
		}
	}
	return nil
}

func sanitizeDedicatedTableName(cptSlug string) string {
	clean := normalizeFieldName(cptSlug)
	if clean == "" {
		clean = "custom"
	}
	return "admin_cpt_" + clean
}

func dedicatedColumnSQLType(ft ACFFieldType) string {
	switch ft {
	case ACFTrueFalse, ACFMoney, ACFDuration:
		return "INTEGER"
	case ACFNumber, ACFRange, ACFRating:
		return "REAL"
	default:
		return "TEXT"
	}
}

func collectDedicatedFields(ct ContentTypeSpec, groups []FieldGroupSpec) []ACFFieldSpec {
	var out []ACFFieldSpec
	seen := make(map[string]bool)
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if IsLayoutOnlyFieldType(f.Type) || f.Name == "" || seen[f.Name] {
				continue
			}
			if ct.DedicatedTable || f.DedicatedColumn {
				seen[f.Name] = true
				out = append(out, f)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// EnsureDedicatedContentTypeTable provisions or evolves a typed relational SQL table (`admin_cpt_<slug>`)
// for high-volume Custom Post Types opting into DedicatedTable or DedicatedColumn storage.
func (b *SQLCMSBackend) EnsureDedicatedContentTypeTable(ctx context.Context, ct ContentTypeSpec, groups []FieldGroupSpec) ([]string, error) {
	if b == nil || b.db == nil {
		return nil, nil
	}
	tbl := sanitizeDedicatedTableName(ct.Slug)
	fields := collectDedicatedFields(ct, groups)

	var colDefs []string
	colDefs = append(colDefs,
		"id TEXT PRIMARY KEY",
		"tenant_id TEXT NOT NULL",
		"slug TEXT NOT NULL",
		"title TEXT NOT NULL",
		"status TEXT NOT NULL",
		"author_id TEXT NOT NULL",
		"current_revision INTEGER NOT NULL",
		"published_at TEXT",
		"updated_at TEXT NOT NULL",
		"payload_json TEXT NOT NULL",
	)
	for _, f := range fields {
		colName := "cf_" + normalizeFieldName(f.Name)
		colDefs = append(colDefs, fmt.Sprintf("%s %s", colName, dedicatedColumnSQLType(f.Type)))
	}

	var executed []string
	createStmt := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (%s)", tbl, strings.Join(colDefs, ", "))
	if _, err := b.db.ExecContext(ctx, createStmt); err != nil {
		return nil, err
	}
	executed = append(executed, createStmt)

	// Ensure newly added custom fields are migrated safely with online ALTER TABLE ADD COLUMN.
	existingCols, err := b.inspectTableColumns(ctx, tbl)
	if err == nil && len(existingCols) > 0 {
		for _, f := range fields {
			colName := "cf_" + normalizeFieldName(f.Name)
			if !existingCols[colName] {
				alterStmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", tbl, colName, dedicatedColumnSQLType(f.Type))
				if _, err := b.db.ExecContext(ctx, alterStmt); err != nil {
					return executed, err
				}
				executed = append(executed, alterStmt)
			}
		}
	}

	for _, f := range fields {
		if f.Indexed || f.Unique != "" {
			colName := "cf_" + normalizeFieldName(f.Name)
			idxName := fmt.Sprintf("idx_%s_%s", tbl, normalizeFieldName(f.Name))
			idxStmt := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (tenant_id, %s)", idxName, tbl, colName)
			if _, err := b.db.ExecContext(ctx, idxStmt); err != nil {
				return executed, err
			}
			executed = append(executed, idxStmt)
		}
	}
	return executed, nil
}

func (b *SQLCMSBackend) inspectTableColumns(ctx context.Context, tbl string) (map[string]bool, error) {
	cols := make(map[string]bool)
	if b.dialect == "postgres" {
		q := fmt.Sprintf("SELECT column_name FROM information_schema.columns WHERE table_name = %s", b.bind(1))
		rows, err := b.db.QueryContext(ctx, q, tbl)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err == nil {
				cols[strings.ToLower(name)] = true
			}
		}
		return cols, rows.Err()
	}
	rows, err := b.db.QueryContext(ctx, "PRAGMA table_info("+tbl+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			cols[strings.ToLower(name)] = true
		}
	}
	return cols, rows.Err()
}

func coerceDedicatedColumnSQLArg(f ACFFieldSpec, raw any) any {
	if raw == nil {
		return nil
	}
	switch f.Type {
	case ACFTrueFalse:
		if boolFromAny(raw, false) {
			return int64(1)
		}
		return int64(0)
	case ACFMoney:
		if mv, err := ParseMoneyMinorUnits(raw, f.CurrencyDefault, f.AllowedCurrencies); err == nil {
			return mv.AmountMinor
		}
		return nil
	case ACFDuration:
		if dv, err := ParseDurationValue(raw); err == nil {
			return dv.Seconds
		}
		return nil
	case ACFNumber, ACFRange, ACFRating:
		if num, ok := toFloat64Any(raw); ok {
			return num
		}
		return nil
	default:
		switch raw.(type) {
		case string:
			return raw
		default:
			b, err := json.Marshal(raw)
			if err != nil {
				return fmt.Sprint(raw)
			}
			return string(b)
		}
	}
}

func (p *Panel) syncDedicatedContentTypeRow(ctx context.Context, ct ContentTypeSpec, groups []FieldGroupSpec, item ContentItem) error {
	if p.cms == nil {
		return nil
	}
	sqlBackend, ok := p.cms.backend.(*SQLCMSBackend)
	if !ok || sqlBackend == nil {
		return nil
	}
	hasDedicated := ct.DedicatedTable
	if !hasDedicated {
		for _, fg := range groups {
			for _, f := range fg.Fields {
				if f.DedicatedColumn {
					hasDedicated = true
					break
				}
			}
		}
	}
	if !hasDedicated {
		return nil
	}
	if _, err := sqlBackend.EnsureDedicatedContentTypeTable(ctx, ct, groups); err != nil {
		return err
	}
	tbl := sanitizeDedicatedTableName(ct.Slug)
	fields := collectDedicatedFields(ct, groups)

	delStmt := fmt.Sprintf("DELETE FROM %s WHERE id = %s", tbl, sqlBackend.bind(1))
	if _, err := sqlBackend.db.ExecContext(ctx, delStmt, item.ID); err != nil {
		return err
	}
	if item.Status == StatusTrash {
		return nil
	}

	colNames := []string{"id", "tenant_id", "slug", "title", "status", "author_id", "current_revision", "published_at", "updated_at", "payload_json"}
	rawPayload, _ := json.Marshal(item)
	var pubAt any
	if item.PublishedAt != nil {
		pubAt = item.PublishedAt.UTC().Format(time.RFC3339)
	}
	args := []any{
		item.ID, item.TenantID, item.Slug, item.Title, string(item.Status),
		item.AuthorID, item.CurrentRevision, pubAt, item.UpdatedAt.UTC().Format(time.RFC3339), string(rawPayload),
	}
	for _, f := range fields {
		colNames = append(colNames, "cf_"+normalizeFieldName(f.Name))
		var fv any
		if item.Fields != nil {
			fv = item.Fields[f.Name]
		}
		args = append(args, coerceDedicatedColumnSQLArg(f, fv))
	}
	placeholders := make([]string, len(args))
	for i := range args {
		placeholders[i] = sqlBackend.bind(i + 1)
	}
	insStmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", tbl, strings.Join(colNames, ", "), strings.Join(placeholders, ", "))
	_, err := sqlBackend.db.ExecContext(ctx, insStmt, args...)
	return err
}

// --- Rich ContentQuery Engine (SQL Index Pushdown + Isomorphic Memory Eval + Batched Preloader) ---

const (
	maxContentQueryGroupDepth   = 12
	maxContentQueryGroupClauses = 128
)

func validateMetaQueryGroupBounds(grp MetaQueryGroup, depth int, totalClauses *int) error {
	if depth > maxContentQueryGroupDepth {
		return fmt.Errorf("admin: MetaQuery nesting depth exceeds maximum (%d)", maxContentQueryGroupDepth)
	}
	*totalClauses += len(grp.Clauses)
	if *totalClauses > maxContentQueryGroupClauses {
		return fmt.Errorf("admin: MetaQuery clause count exceeds maximum (%d)", maxContentQueryGroupClauses)
	}
	for _, sub := range grp.Groups {
		if err := validateMetaQueryGroupBounds(sub, depth+1, totalClauses); err != nil {
			return err
		}
	}
	return nil
}

func validateTaxQueryGroupBounds(grp TaxQueryGroup, depth int, totalClauses *int) error {
	if depth > maxContentQueryGroupDepth {
		return fmt.Errorf("admin: TaxQuery nesting depth exceeds maximum (%d)", maxContentQueryGroupDepth)
	}
	*totalClauses += len(grp.Clauses)
	if *totalClauses > maxContentQueryGroupClauses {
		return fmt.Errorf("admin: TaxQuery clause count exceeds maximum (%d)", maxContentQueryGroupClauses)
	}
	for _, sub := range grp.Groups {
		if err := validateTaxQueryGroupBounds(sub, depth+1, totalClauses); err != nil {
			return err
		}
	}
	return nil
}

func validateContentQueryBounds(q ContentQuery) error {
	if q.MetaQuery != nil {
		total := 0
		if err := validateMetaQueryGroupBounds(*q.MetaQuery, 1, &total); err != nil {
			return err
		}
	}
	if q.TaxQuery != nil {
		total := 0
		if err := validateTaxQueryGroupBounds(*q.TaxQuery, 1, &total); err != nil {
			return err
		}
	}
	if len(q.RelQuery) > maxContentQueryGroupClauses {
		return fmt.Errorf("admin: RelQuery clause count exceeds maximum (%d)", maxContentQueryGroupClauses)
	}
	return nil
}

func escapeSQLLikeLiteral(s string) string {
	r := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	return r.Replace(s)
}

// ExecuteContentQuery runs a rich multi-clause query with capability enforcement, SQL index pushdown
// (when backed by SQLCMSBackend), cursor/offset pagination, live facet counts, and zero-N+1 batched preloading.
func (p *Panel) ExecuteContentQuery(ctx context.Context, pr *Principal, q ContentQuery) (ContentQueryResult, error) {
	if err := validateContentQueryBounds(q); err != nil {
		return ContentQueryResult{}, err
	}
	if p.cms == nil {
		return ContentQueryResult{Items: []HydratedContentItem{}, QueryStrategy: "memory_scan"}, nil
	}
	tid := strings.TrimSpace(q.TenantID)
	if tid == "" && pr != nil {
		tid = effectiveTenantID(pr, true)
	}

	// Snapshot terms and relationship edges once for zero-N+1 evaluation & hydration.
	p.cms.mu.RLock()
	termsByID := make(map[string]Term, len(p.cms.Terms))
	termsByTaxSlug := make(map[string]Term, len(p.cms.Terms))
	childrenByParent := make(map[string][]string)
	for id, tm := range p.cms.Terms {
		if tid == "" || tm.TenantID == "" || tm.TenantID == tid {
			termsByID[id] = tm
			termsByTaxSlug[tm.Taxonomy+":"+tm.Slug] = tm
			if tm.ParentID != "" {
				childrenByParent[tm.ParentID] = append(childrenByParent[tm.ParentID], id)
			}
		}
	}
	p.cms.mu.RUnlock()

	sqlBackend, hasSQL := p.cms.backend.(*SQLCMSBackend)
	var candidates []ContentItem
	strategy := "memory_scan"

	if hasSQL && sqlBackend != nil && sqlBackend.db != nil {
		if q.ForceNaiveScan {
			var err error
			candidates, err = p.loadNaiveSQLCandidates(ctx, sqlBackend, tid, q)
			if err != nil {
				return ContentQueryResult{}, err
			}
			strategy = "sql_naive_scan"
		} else {
			sqlItems, usedPushdown, err := p.queryIndexedSQLCandidates(ctx, sqlBackend, tid, q, termsByID, termsByTaxSlug, childrenByParent)
			if err == nil && usedPushdown {
				candidates = sqlItems
				strategy = "sql_indexed"
			}
		}
	}

	if strategy == "memory_scan" {
		p.cms.mu.RLock()
		candidates = make([]ContentItem, 0, len(p.cms.Content))
		for _, it := range p.cms.Content {
			if tid != "" && it.TenantID != "" && it.TenantID != tid {
				continue
			}
			candidates = append(candidates, cloneContentItem(it))
		}
		p.cms.mu.RUnlock()
	}

	candidateCount := len(candidates)

	// Build relationship edge lookup only if needed for in-memory filtering (naive scan / memory backend / complex clauses).
	var edgesBySource map[string][]RelationshipEdgeRecord
	var edgesByTarget map[string][]RelationshipEdgeRecord
	if len(q.RelQuery) > 0 && strategy != "sql_indexed" {
		edgesBySource, edgesByTarget = p.snapshotRelEdgeLookups(tid)
	}

	p.mu.RLock()
	ctSpecs := make(map[string]ContentTypeSpec, len(p.contentTypes))
	for k, v := range p.contentTypes {
		ctSpecs[k] = v
	}
	p.mu.RUnlock()

	typeFilter := make(map[string]bool, len(q.ContentTypes))
	for _, ct := range q.ContentTypes {
		if s := Slugify(ct); s != "" {
			typeFilter[s] = true
		}
	}
	statusFilter := make(map[ContentStatus]bool, len(q.Statuses))
	for _, st := range q.Statuses {
		if s := strings.TrimSpace(string(st)); s != "" {
			statusFilter[ContentStatus(s)] = true
		}
	}
	authorFilter := make(map[string]bool, len(q.AuthorIDs))
	for _, a := range q.AuthorIDs {
		if s := strings.TrimSpace(a); s != "" {
			authorFilter[s] = true
		}
	}
	idFilter := make(map[string]bool, len(q.IDs))
	for _, id := range q.IDs {
		if s := strings.TrimSpace(id); s != "" {
			idFilter[s] = true
		}
	}
	excludeFilter := make(map[string]bool, len(q.ExcludeIDs))
	for _, id := range q.ExcludeIDs {
		if s := strings.TrimSpace(id); s != "" {
			excludeFilter[s] = true
		}
	}
	searchLow := strings.ToLower(strings.TrimSpace(q.Search))

	matchSite := p.contentSiteMatcher(tid)
	matched := make([]ContentItem, 0, len(candidates))
	for _, it := range candidates {
		if !matchSite(it.TenantID) {
			continue
		}
		if len(typeFilter) > 0 && !typeFilter[it.Type] {
			continue
		}
		if len(statusFilter) > 0 {
			if !statusFilter[it.Status] {
				continue
			}
		} else if it.Status == StatusTrash {
			continue
		}
		if q.PublicOnly {
			ct := ctSpecs[it.Type]
			if !boolPtrOrTrue(ct.Public) || it.Status != StatusPublished || (it.Visibility != "" && it.Visibility != "public") {
				continue
			}
		} else if pr != nil {
			if it.Visibility == "private" && !p.canReadPrivateContent(pr, it) {
				continue
			}
		}
		if q.Visibility != "" && !strings.EqualFold(it.Visibility, q.Visibility) {
			continue
		}
		if len(authorFilter) > 0 && !authorFilter[it.AuthorID] {
			continue
		}
		if len(idFilter) > 0 && !idFilter[it.ID] {
			continue
		}
		if excludeFilter[it.ID] {
			continue
		}
		if q.ParentID != nil && it.ParentID != *q.ParentID {
			continue
		}
		if searchLow != "" && !contentItemMatchesSearch(it, searchLow) {
			continue
		}
		if q.MetaQuery != nil && !evalMetaQueryGroup(*q.MetaQuery, it.Fields) {
			continue
		}
		if q.TaxQuery != nil && !evalTaxQueryGroup(*q.TaxQuery, it.TermIDs, termsByID, termsByTaxSlug, childrenByParent) {
			continue
		}
		if len(q.RelQuery) > 0 && strategy != "sql_indexed" {
			if !evalRelClausesMemory(q.RelQuery, it.Type, it.ID, edgesBySource, edgesByTarget) {
				continue
			}
		}
		matched = append(matched, it)
	}

	// Compute live facet distributions across the matched set before pagination.
	var facets map[string][]FacetBucket
	if len(q.FacetFields) > 0 || len(q.FacetTaxonomies) > 0 {
		facets = p.computeQueryFacets(matched, q.FacetFields, q.FacetTaxonomies, termsByID)
	}

	// Sort deterministically across core columns + typed custom fields.
	sortSpecs := q.Sort
	if len(sortSpecs) == 0 {
		sortSpecs = []ContentSortSpec{{Field: "updated_at", Desc: true}}
	}
	sortContentItemsBySpecs(matched, sortSpecs)

	total := len(matched)
	perPage := q.PerPage
	if perPage <= 0 {
		perPage = 20
	}
	if perPage > 500 {
		perPage = 500
	}

	page := q.Page
	if page <= 0 {
		page = 1
	}
	startIdx := (page - 1) * perPage

	if cur := strings.TrimSpace(q.Cursor); cur != "" {
		if afterID := decodeQueryCursor(cur); afterID != "" {
			startIdx = total
			for i, it := range matched {
				if it.ID == afterID {
					startIdx = i + 1
					break
				}
			}
		}
	}
	if startIdx > total {
		startIdx = total
	}
	endIdx := startIdx + perPage
	hasMore := false
	if endIdx < total {
		hasMore = true
	} else {
		endIdx = total
	}
	pageItems := matched[startIdx:endIdx]

	var nextCursor string
	if hasMore && len(pageItems) > 0 {
		nextCursor = encodeQueryCursor(pageItems[len(pageItems)-1].ID)
	}
	totalPages := (total + perPage - 1) / perPage
	if totalPages <= 0 {
		totalPages = 1
	}

	// Scrub field-level ViewRoles for non-superadmin callers and batch-hydrate zero-N+1 graphs.
	hydrated := p.batchHydrateContentItems(ctx, pr, tid, pageItems, q.Preload, termsByID, ctSpecs, 0, make(map[string]bool))

	return ContentQueryResult{
		Items:          hydrated,
		Total:          total,
		Page:           page,
		PerPage:        perPage,
		TotalPages:     totalPages,
		NextCursor:     nextCursor,
		HasMore:        hasMore,
		Facets:         facets,
		QueryStrategy:  strategy,
		CandidateCount: candidateCount,
	}, nil
}

func (p *Panel) canReadPrivateContent(pr *Principal, it ContentItem) bool {
	if pr == nil {
		return false
	}
	if pr.IsSuperAdmin || (pr.ID != "" && pr.ID == it.AuthorID) {
		return true
	}
	if it.Type == "page" {
		return p.PrincipalHasCapability(pr, "read_private_pages")
	}
	return p.PrincipalHasCapability(pr, "read_private_posts")
}

func encodeQueryCursor(lastID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte("cid:" + lastID))
}

func decodeQueryCursor(cursor string) string {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return ""
	}
	s := string(raw)
	return strings.TrimPrefix(s, "cid:")
}

func contentItemMatchesSearch(it ContentItem, searchLow string) bool {
	if strings.Contains(strings.ToLower(it.Title), searchLow) ||
		strings.Contains(strings.ToLower(it.Slug), searchLow) ||
		strings.Contains(strings.ToLower(it.Excerpt), searchLow) ||
		strings.Contains(strings.ToLower(it.RenderedHTML), searchLow) {
		return true
	}
	for _, raw := range it.Fields {
		for _, mv := range extractIndexableMetaValues(raw) {
			if strings.Contains(strings.ToLower(mv.text), searchLow) {
				return true
			}
		}
	}
	return false
}

// --- SQL Pushdown Compiler for MetaQuery + TaxQuery + RelQuery ---

type sqlQueryBuilder struct {
	backend *SQLCMSBackend
	args    []any
}

func (qb *sqlQueryBuilder) arg(v any) string {
	qb.args = append(qb.args, v)
	return qb.backend.bind(len(qb.args))
}

func (p *Panel) loadNaiveSQLCandidates(ctx context.Context, b *SQLCMSBackend, tid string, q ContentQuery) ([]ContentItem, error) {
	qb := &sqlQueryBuilder{backend: b}
	var where []string
	if tid != "" {
		where = append(where, fmt.Sprintf("(c.tenant_id = '' OR c.tenant_id = %s)", qb.arg(tid)))
	}
	if len(q.ContentTypes) == 1 {
		where = append(where, fmt.Sprintf("c.content_type = %s", qb.arg(Slugify(q.ContentTypes[0]))))
	}
	sqlStr := "SELECT c.payload_json FROM admin_cms_content c"
	if len(where) > 0 {
		sqlStr += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := b.db.QueryContext(ctx, sqlStr, qb.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ContentItem
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var it ContentItem
		if json.Unmarshal([]byte(raw), &it) == nil {
			out = append(out, it)
		}
	}
	return out, rows.Err()
}

type sqlIDSet struct {
	unconstrained bool
	negated       bool
	ids           map[string]struct{}
}

func sqlIDSetUnconstrained() sqlIDSet {
	return sqlIDSet{unconstrained: true}
}

func sqlIDSetPositive(ids map[string]struct{}) sqlIDSet {
	if ids == nil {
		ids = make(map[string]struct{})
	}
	return sqlIDSet{ids: ids}
}

func (s sqlIDSet) isEmptyPositive() bool {
	return !s.unconstrained && !s.negated && len(s.ids) == 0
}

func (s sqlIDSet) invert() sqlIDSet {
	if s.unconstrained {
		return sqlIDSetPositive(nil)
	}
	return sqlIDSet{negated: !s.negated, ids: s.ids}
}

func intersectSQLIDSets(a, b sqlIDSet) sqlIDSet {
	if a.unconstrained {
		return b
	}
	if b.unconstrained {
		return a
	}
	if !a.negated && !b.negated {
		small, large := a.ids, b.ids
		if len(small) > len(large) {
			small, large = large, small
		}
		out := make(map[string]struct{}, len(small))
		for k := range small {
			if _, ok := large[k]; ok {
				out[k] = struct{}{}
			}
		}
		return sqlIDSetPositive(out)
	}
	if !a.negated && b.negated {
		out := make(map[string]struct{}, len(a.ids))
		for k := range a.ids {
			if _, excluded := b.ids[k]; !excluded {
				out[k] = struct{}{}
			}
		}
		return sqlIDSetPositive(out)
	}
	if a.negated && !b.negated {
		out := make(map[string]struct{}, len(b.ids))
		for k := range b.ids {
			if _, excluded := a.ids[k]; !excluded {
				out[k] = struct{}{}
			}
		}
		return sqlIDSetPositive(out)
	}
	out := make(map[string]struct{}, len(a.ids)+len(b.ids))
	for k := range a.ids {
		out[k] = struct{}{}
	}
	for k := range b.ids {
		out[k] = struct{}{}
	}
	return sqlIDSet{negated: true, ids: out}
}

func unionSQLIDSets(a, b sqlIDSet) sqlIDSet {
	if a.unconstrained || b.unconstrained {
		return sqlIDSetUnconstrained()
	}
	if !a.negated && !b.negated {
		out := make(map[string]struct{}, len(a.ids)+len(b.ids))
		for k := range a.ids {
			out[k] = struct{}{}
		}
		for k := range b.ids {
			out[k] = struct{}{}
		}
		return sqlIDSetPositive(out)
	}
	if a.negated && !b.negated {
		out := make(map[string]struct{}, len(a.ids))
		for k := range a.ids {
			if _, ok := b.ids[k]; !ok {
				out[k] = struct{}{}
			}
		}
		return sqlIDSet{negated: true, ids: out}
	}
	if !a.negated && b.negated {
		out := make(map[string]struct{}, len(b.ids))
		for k := range b.ids {
			if _, ok := a.ids[k]; !ok {
				out[k] = struct{}{}
			}
		}
		return sqlIDSet{negated: true, ids: out}
	}
	small, large := a.ids, b.ids
	if len(small) > len(large) {
		small, large = large, small
	}
	out := make(map[string]struct{}, len(small))
	for k := range small {
		if _, ok := large[k]; ok {
			out[k] = struct{}{}
		}
	}
	return sqlIDSet{negated: true, ids: out}
}

func probeSQLIDSet(ctx context.Context, b *SQLCMSBackend, sqlStr string, args []any, positiveFilter map[string]struct{}) (map[string]struct{}, error) {
	rows, err := b.db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	capHint := 32
	if positiveFilter != nil && len(positiveFilter) < capHint {
		capHint = len(positiveFilter)
	}
	out := make(map[string]struct{}, capHint)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if positiveFilter != nil {
			if _, ok := positiveFilter[id]; !ok {
				continue
			}
		}
		out[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func buildBaseContentWhere(qb *sqlQueryBuilder, tid string, q ContentQuery) []string {
	var where []string
	if len(q.ContentTypes) > 0 {
		var types []string
		for _, ct := range q.ContentTypes {
			if s := Slugify(ct); s != "" {
				types = append(types, s)
			}
		}
		if len(types) == 1 {
			where = append(where, fmt.Sprintf("c.content_type = %s", qb.arg(types[0])))
		} else if len(types) > 1 {
			phs := make([]string, 0, len(types))
			for _, s := range types {
				phs = append(phs, qb.arg(s))
			}
			where = append(where, fmt.Sprintf("c.content_type IN (%s)", strings.Join(phs, ", ")))
		}
	}
	if q.PublicOnly {
		where = append(where, fmt.Sprintf("c.status = %s", qb.arg(string(StatusPublished))))
	} else if len(q.Statuses) > 0 {
		var sts []string
		for _, st := range q.Statuses {
			if s := strings.TrimSpace(string(st)); s != "" {
				sts = append(sts, s)
			}
		}
		if len(sts) == 1 {
			where = append(where, fmt.Sprintf("c.status = %s", qb.arg(sts[0])))
		} else if len(sts) > 1 {
			phs := make([]string, 0, len(sts))
			for _, s := range sts {
				phs = append(phs, qb.arg(s))
			}
			where = append(where, fmt.Sprintf("c.status IN (%s)", strings.Join(phs, ", ")))
		}
	} else {
		where = append(where, fmt.Sprintf("c.status <> %s", qb.arg(string(StatusTrash))))
	}
	if tid != "" {
		where = append(where, fmt.Sprintf("(c.tenant_id = '' OR c.tenant_id = %s)", qb.arg(tid)))
	}
	return where
}

func (p *Panel) queryIndexedSQLCandidates(
	ctx context.Context,
	b *SQLCMSBackend,
	tid string,
	q ContentQuery,
	termsByID map[string]Term,
	termsByTaxSlug map[string]Term,
	childrenByParent map[string][]string,
) ([]ContentItem, bool, error) {
	var singleType string
	if len(q.ContentTypes) == 1 {
		singleType = Slugify(q.ContentTypes[0])
	}

	running := sqlIDSetUnconstrained()
	if len(q.IDs) > 0 {
		seed := make(map[string]struct{}, len(q.IDs))
		for _, id := range q.IDs {
			if s := strings.TrimSpace(id); s != "" {
				seed[s] = struct{}{}
			}
		}
		running = sqlIDSetPositive(seed)
		if running.isEmptyPositive() {
			return []ContentItem{}, true, nil
		}
	}

	activeFilter := func() map[string]struct{} {
		if !running.unconstrained && !running.negated {
			return running.ids
		}
		return nil
	}

	if q.MetaQuery != nil {
		metaSet, ok, err := evalMetaGroupSQLIDSet(ctx, b, tid, singleType, *q.MetaQuery, activeFilter())
		if err != nil || !ok {
			return nil, false, err
		}
		running = intersectSQLIDSets(running, metaSet)
		if running.isEmptyPositive() {
			return []ContentItem{}, true, nil
		}
	}

	if q.TaxQuery != nil {
		taxSet, ok, err := evalTaxGroupSQLIDSet(ctx, b, tid, *q.TaxQuery, termsByID, termsByTaxSlug, childrenByParent, activeFilter())
		if err != nil || !ok {
			return nil, false, err
		}
		running = intersectSQLIDSets(running, taxSet)
		if running.isEmptyPositive() {
			return []ContentItem{}, true, nil
		}
	}

	for _, rc := range q.RelQuery {
		relSet, ok, err := evalRelClauseSQLIDSet(ctx, b, tid, singleType, rc, activeFilter())
		if err != nil || !ok {
			return nil, false, err
		}
		running = intersectSQLIDSets(running, relSet)
		if running.isEmptyPositive() {
			return []ContentItem{}, true, nil
		}
	}

	if len(q.ExcludeIDs) > 0 {
		excl := make(map[string]struct{}, len(q.ExcludeIDs))
		for _, id := range q.ExcludeIDs {
			if s := strings.TrimSpace(id); s != "" {
				excl[s] = struct{}{}
			}
		}
		if len(excl) > 0 {
			running = intersectSQLIDSets(running, sqlIDSet{negated: true, ids: excl})
			if running.isEmptyPositive() {
				return []ContentItem{}, true, nil
			}
		}
	}

	// Positive candidate ID set: fetch ONLY the matched rows by primary-key lookup (`WHERE c.id IN (...)`).
	if !running.unconstrained && !running.negated {
		if len(running.ids) == 0 {
			return []ContentItem{}, true, nil
		}
		idList := make([]string, 0, len(running.ids))
		for id := range running.ids {
			idList = append(idList, id)
		}
		sort.Strings(idList)

		items := make([]ContentItem, 0, len(idList))
		const chunkSize = 400
		for start := 0; start < len(idList); start += chunkSize {
			end := start + chunkSize
			if end > len(idList) {
				end = len(idList)
			}
			chunk := idList[start:end]
			qb := &sqlQueryBuilder{backend: b}
			var idPred string
			if len(chunk) == 1 {
				idPred = fmt.Sprintf("c.id = %s", qb.arg(chunk[0]))
			} else {
				phs := make([]string, 0, len(chunk))
				for _, id := range chunk {
					phs = append(phs, qb.arg(id))
				}
				idPred = fmt.Sprintf("c.id IN (%s)", strings.Join(phs, ", "))
			}

			// Keep WHERE purely on primary-key c.id (= or IN) so SQLite/SQL planners always choose
			// direct primary-key multi-seek rather than a low-selectivity (content_type, status) scan.
			sqlStr := "SELECT c.payload_json FROM admin_cms_content c WHERE " + idPred
			rows, err := b.db.QueryContext(ctx, sqlStr, qb.args...)
			if err != nil {
				return nil, false, err
			}
			for rows.Next() {
				var raw string
				if err := rows.Scan(&raw); err != nil {
					_ = rows.Close()
					return nil, false, err
				}
				var it ContentItem
				if json.Unmarshal([]byte(raw), &it) == nil {
					if tid != "" && it.TenantID != "" && it.TenantID != tid {
						continue
					}
					items = append(items, it)
				}
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return nil, false, err
			}
			_ = rows.Close()
		}
		return items, true, nil
	}

	// Unconstrained or pure-negation query: scan base content table and skip excluded IDs prior to JSON decode.
	qb := &sqlQueryBuilder{backend: b}
	where := buildBaseContentWhere(qb, tid, q)
	sqlStr := "SELECT c.id, c.payload_json FROM admin_cms_content c"
	if len(where) > 0 {
		sqlStr += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := b.db.QueryContext(ctx, sqlStr, qb.args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	items := make([]ContentItem, 0)
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, false, err
		}
		if running.negated {
			if _, excluded := running.ids[id]; excluded {
				continue
			}
		}
		var it ContentItem
		if json.Unmarshal([]byte(raw), &it) == nil {
			items = append(items, it)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return items, true, nil
}

func evalMetaGroupSQLIDSet(
	ctx context.Context,
	b *SQLCMSBackend,
	tid string,
	singleType string,
	grp MetaQueryGroup,
	andFilter map[string]struct{},
) (sqlIDSet, bool, error) {
	if len(grp.Clauses) == 0 && len(grp.Groups) == 0 {
		return sqlIDSetUnconstrained(), true, nil
	}
	isOr := strings.EqualFold(strings.TrimSpace(grp.Relation), "OR")
	if isOr {
		acc := sqlIDSetPositive(nil)
		for _, cl := range grp.Clauses {
			s, ok, err := evalMetaClauseSQLIDSet(ctx, b, tid, singleType, cl, nil)
			if err != nil || !ok {
				return sqlIDSet{}, false, err
			}
			acc = unionSQLIDSets(acc, s)
			if acc.unconstrained {
				return acc, true, nil
			}
		}
		for _, sub := range grp.Groups {
			s, ok, err := evalMetaGroupSQLIDSet(ctx, b, tid, singleType, sub, nil)
			if err != nil || !ok {
				return sqlIDSet{}, false, err
			}
			acc = unionSQLIDSets(acc, s)
			if acc.unconstrained {
				return acc, true, nil
			}
		}
		return acc, true, nil
	}

	acc := sqlIDSetUnconstrained()
	curFilter := func() map[string]struct{} {
		if !acc.unconstrained && !acc.negated {
			return acc.ids
		}
		return andFilter
	}
	for _, cl := range grp.Clauses {
		s, ok, err := evalMetaClauseSQLIDSet(ctx, b, tid, singleType, cl, curFilter())
		if err != nil || !ok {
			return sqlIDSet{}, false, err
		}
		acc = intersectSQLIDSets(acc, s)
		if acc.isEmptyPositive() {
			return acc, true, nil
		}
	}
	for _, sub := range grp.Groups {
		s, ok, err := evalMetaGroupSQLIDSet(ctx, b, tid, singleType, sub, curFilter())
		if err != nil || !ok {
			return sqlIDSet{}, false, err
		}
		acc = intersectSQLIDSets(acc, s)
		if acc.isEmptyPositive() {
			return acc, true, nil
		}
	}
	return acc, true, nil
}

func appendMetaScopePreds(qb *sqlQueryBuilder, conds []string, singleType, tid string) []string {
	if singleType != "" {
		conds = append(conds, fmt.Sprintf("entity_subtype = %s", qb.arg(singleType)))
	}
	if tid != "" {
		conds = append(conds, fmt.Sprintf("(tenant_id = '' OR tenant_id = %s)", qb.arg(tid)))
	}
	return conds
}

func evalMetaClauseSQLIDSet(
	ctx context.Context,
	b *SQLCMSBackend,
	tid string,
	singleType string,
	cl MetaClause,
	positiveFilter map[string]struct{},
) (sqlIDSet, bool, error) {
	field := strings.TrimSpace(cl.Field)
	if field == "" {
		return sqlIDSetUnconstrained(), true, nil
	}
	op := strings.ToUpper(strings.TrimSpace(cl.Operator))
	if op == "" || op == "==" {
		op = "="
	}
	isNegated := op == "NOT EXISTS" || op == "!=" || op == "NOT IN"
	probeFilter := positiveFilter
	if isNegated {
		probeFilter = nil
	}

	qb := &sqlQueryBuilder{backend: b}
	conds := []string{"entity_kind = 'post'", fmt.Sprintf("field_name = %s", qb.arg(field))}

	switch op {
	case "EXISTS", "NOT EXISTS":
		conds = appendMetaScopePreds(qb, conds, singleType, tid)
		ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_meta_index WHERE "+strings.Join(conds, " AND "), qb.args, probeFilter)
		if err != nil {
			return sqlIDSet{}, false, err
		}
		res := sqlIDSetPositive(ids)
		if op == "NOT EXISTS" {
			return res.invert(), true, nil
		}
		return res, true, nil

	case "=", "!=":
		if num, isNum := clauseNumericTarget(cl.Value, cl.Type); isNum {
			conds = append(conds, "has_num = 1", fmt.Sprintf("val_num = %s", qb.arg(num)))
		} else {
			conds = append(conds, fmt.Sprintf("val_text = %s", qb.arg(fmt.Sprint(cl.Value))))
		}
		conds = appendMetaScopePreds(qb, conds, singleType, tid)
		ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_meta_index WHERE "+strings.Join(conds, " AND "), qb.args, probeFilter)
		if err != nil {
			return sqlIDSet{}, false, err
		}
		res := sqlIDSetPositive(ids)
		if op == "!=" {
			return res.invert(), true, nil
		}
		return res, true, nil

	case ">", ">=", "<", "<=":
		if num, isNum := clauseNumericTarget(cl.Value, cl.Type); isNum {
			conds = append(conds, "has_num = 1", fmt.Sprintf("val_num %s %s", op, qb.arg(num)))
		} else {
			conds = append(conds, fmt.Sprintf("val_text %s %s", op, qb.arg(fmt.Sprint(cl.Value))))
		}
		conds = appendMetaScopePreds(qb, conds, singleType, tid)
		ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_meta_index WHERE "+strings.Join(conds, " AND "), qb.args, probeFilter)
		if err != nil {
			return sqlIDSet{}, false, err
		}
		return sqlIDSetPositive(ids), true, nil

	case "BETWEEN":
		vals := cl.Values
		if len(vals) < 2 {
			return sqlIDSet{}, false, nil
		}
		n1, ok1 := clauseNumericTarget(vals[0], cl.Type)
		n2, ok2 := clauseNumericTarget(vals[1], cl.Type)
		if ok1 && ok2 {
			conds = append(conds, "has_num = 1", fmt.Sprintf("val_num >= %s", qb.arg(n1)), fmt.Sprintf("val_num <= %s", qb.arg(n2)))
		} else {
			conds = append(conds, fmt.Sprintf("val_text >= %s", qb.arg(fmt.Sprint(vals[0]))), fmt.Sprintf("val_text <= %s", qb.arg(fmt.Sprint(vals[1]))))
		}
		conds = appendMetaScopePreds(qb, conds, singleType, tid)
		ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_meta_index WHERE "+strings.Join(conds, " AND "), qb.args, probeFilter)
		if err != nil {
			return sqlIDSet{}, false, err
		}
		return sqlIDSetPositive(ids), true, nil

	case "IN", "NOT IN":
		vals := cl.Values
		if len(vals) == 0 && cl.Value != nil {
			vals = []any{cl.Value}
		}
		if len(vals) == 0 {
			if op == "NOT IN" {
				return sqlIDSetUnconstrained(), true, nil
			}
			return sqlIDSetPositive(nil), true, nil
		}
		var numTargets []float64
		var textTargets []string
		for _, v := range vals {
			if num, isNum := clauseNumericTarget(v, cl.Type); isNum {
				numTargets = append(numTargets, num)
			} else {
				textTargets = append(textTargets, fmt.Sprint(v))
			}
		}
		merged := make(map[string]struct{})
		if len(textTargets) > 0 {
			tqb := &sqlQueryBuilder{backend: b}
			tConds := []string{"entity_kind = 'post'", fmt.Sprintf("field_name = %s", tqb.arg(field))}
			if len(textTargets) == 1 {
				tConds = append(tConds, fmt.Sprintf("val_text = %s", tqb.arg(textTargets[0])))
			} else {
				phs := make([]string, 0, len(textTargets))
				for _, tv := range textTargets {
					phs = append(phs, tqb.arg(tv))
				}
				tConds = append(tConds, fmt.Sprintf("val_text IN (%s)", strings.Join(phs, ", ")))
			}
			tConds = appendMetaScopePreds(tqb, tConds, singleType, tid)
			ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_meta_index WHERE "+strings.Join(tConds, " AND "), tqb.args, probeFilter)
			if err != nil {
				return sqlIDSet{}, false, err
			}
			for id := range ids {
				merged[id] = struct{}{}
			}
		}
		if len(numTargets) > 0 {
			nqb := &sqlQueryBuilder{backend: b}
			nConds := []string{"entity_kind = 'post'", fmt.Sprintf("field_name = %s", nqb.arg(field)), "has_num = 1"}
			if len(numTargets) == 1 {
				nConds = append(nConds, fmt.Sprintf("val_num = %s", nqb.arg(numTargets[0])))
			} else {
				phs := make([]string, 0, len(numTargets))
				for _, nv := range numTargets {
					phs = append(phs, nqb.arg(nv))
				}
				nConds = append(nConds, fmt.Sprintf("val_num IN (%s)", strings.Join(phs, ", ")))
			}
			nConds = appendMetaScopePreds(nqb, nConds, singleType, tid)
			ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_meta_index WHERE "+strings.Join(nConds, " AND "), nqb.args, probeFilter)
			if err != nil {
				return sqlIDSet{}, false, err
			}
			for id := range ids {
				merged[id] = struct{}{}
			}
		}
		res := sqlIDSetPositive(merged)
		if op == "NOT IN" {
			return res.invert(), true, nil
		}
		return res, true, nil

	case "STARTS_WITH":
		s := escapeSQLLikeLiteral(strings.ToLower(fmt.Sprint(cl.Value)))
		conds = appendMetaScopePreds(qb, conds, singleType, tid)
		conds = append(conds, fmt.Sprintf("LOWER(val_text) LIKE %s ESCAPE '!'", qb.arg(s+"%")))
		ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_meta_index WHERE "+strings.Join(conds, " AND "), qb.args, probeFilter)
		if err != nil {
			return sqlIDSet{}, false, err
		}
		return sqlIDSetPositive(ids), true, nil

	case "CONTAINS":
		s := escapeSQLLikeLiteral(strings.ToLower(fmt.Sprint(cl.Value)))
		conds = appendMetaScopePreds(qb, conds, singleType, tid)
		conds = append(conds, fmt.Sprintf("LOWER(val_text) LIKE %s ESCAPE '!'", qb.arg("%"+s+"%")))
		ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_meta_index WHERE "+strings.Join(conds, " AND "), qb.args, probeFilter)
		if err != nil {
			return sqlIDSet{}, false, err
		}
		return sqlIDSetPositive(ids), true, nil

	default:
		return sqlIDSet{}, false, nil
	}
}

func clauseNumericTarget(v any, hint string) (float64, bool) {
	if v == nil {
		return 0, false
	}
	if hint == "string" {
		return 0, false
	}
	if hint == "date" {
		if ts, ok := parseIndexTimestamp(fmt.Sprint(v)); ok {
			return float64(ts), true
		}
	}
	if f, ok := toFloat64Any(v); ok {
		return f, true
	}
	if ts, ok := parseIndexTimestamp(fmt.Sprint(v)); ok {
		return float64(ts), true
	}
	return 0, false
}

func expandClauseTermIDs(
	cl TaxClause,
	termsByID map[string]Term,
	termsByTaxSlug map[string]Term,
	childrenByParent map[string][]string,
) []string {
	tax := Slugify(cl.Taxonomy)
	seen := make(map[string]bool)
	var out []string
	var addWithChildren func(id string)
	addWithChildren = func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
		if cl.IncludeChildren {
			for _, childID := range childrenByParent[id] {
				addWithChildren(childID)
			}
		}
	}
	useSlug := strings.EqualFold(strings.TrimSpace(cl.Field), "slug")
	for _, raw := range cl.Terms {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if useSlug {
			if tm, ok := termsByTaxSlug[tax+":"+Slugify(t)]; ok {
				addWithChildren(tm.ID)
			} else {
				addWithChildren("__missing_term__:" + Slugify(t))
			}
		} else {
			if _, ok := termsByID[t]; ok {
				addWithChildren(t)
			} else if tm, okS := termsByTaxSlug[tax+":"+Slugify(t)]; okS {
				addWithChildren(tm.ID)
			} else {
				addWithChildren(t)
			}
		}
	}
	return out
}

func evalTaxGroupSQLIDSet(
	ctx context.Context,
	b *SQLCMSBackend,
	tid string,
	grp TaxQueryGroup,
	termsByID map[string]Term,
	termsByTaxSlug map[string]Term,
	childrenByParent map[string][]string,
	andFilter map[string]struct{},
) (sqlIDSet, bool, error) {
	if len(grp.Clauses) == 0 && len(grp.Groups) == 0 {
		return sqlIDSetUnconstrained(), true, nil
	}
	isOr := strings.EqualFold(strings.TrimSpace(grp.Relation), "OR")
	if isOr {
		acc := sqlIDSetPositive(nil)
		for _, cl := range grp.Clauses {
			s, ok, err := evalTaxClauseSQLIDSet(ctx, b, tid, cl, termsByID, termsByTaxSlug, childrenByParent, nil)
			if err != nil || !ok {
				return sqlIDSet{}, false, err
			}
			acc = unionSQLIDSets(acc, s)
			if acc.unconstrained {
				return acc, true, nil
			}
		}
		for _, sub := range grp.Groups {
			s, ok, err := evalTaxGroupSQLIDSet(ctx, b, tid, sub, termsByID, termsByTaxSlug, childrenByParent, nil)
			if err != nil || !ok {
				return sqlIDSet{}, false, err
			}
			acc = unionSQLIDSets(acc, s)
			if acc.unconstrained {
				return acc, true, nil
			}
		}
		return acc, true, nil
	}

	acc := sqlIDSetUnconstrained()
	curFilter := func() map[string]struct{} {
		if !acc.unconstrained && !acc.negated {
			return acc.ids
		}
		return andFilter
	}
	for _, cl := range grp.Clauses {
		s, ok, err := evalTaxClauseSQLIDSet(ctx, b, tid, cl, termsByID, termsByTaxSlug, childrenByParent, curFilter())
		if err != nil || !ok {
			return sqlIDSet{}, false, err
		}
		acc = intersectSQLIDSets(acc, s)
		if acc.isEmptyPositive() {
			return acc, true, nil
		}
	}
	for _, sub := range grp.Groups {
		s, ok, err := evalTaxGroupSQLIDSet(ctx, b, tid, sub, termsByID, termsByTaxSlug, childrenByParent, curFilter())
		if err != nil || !ok {
			return sqlIDSet{}, false, err
		}
		acc = intersectSQLIDSets(acc, s)
		if acc.isEmptyPositive() {
			return acc, true, nil
		}
	}
	return acc, true, nil
}

func evalTaxClauseSQLIDSet(
	ctx context.Context,
	b *SQLCMSBackend,
	tid string,
	cl TaxClause,
	termsByID map[string]Term,
	termsByTaxSlug map[string]Term,
	childrenByParent map[string][]string,
	positiveFilter map[string]struct{},
) (sqlIDSet, bool, error) {
	tax := Slugify(cl.Taxonomy)
	op := strings.ToUpper(strings.TrimSpace(cl.Operator))
	if op == "" {
		op = "IN"
	}

	if op == "EXISTS" {
		qb := &sqlQueryBuilder{backend: b}
		conds := []string{"entity_kind = 'post'"}
		if tax != "" {
			conds = append(conds, fmt.Sprintf("taxonomy = %s", qb.arg(tax)))
		}
		if tid != "" {
			conds = append(conds, fmt.Sprintf("(tenant_id = '' OR tenant_id = %s)", qb.arg(tid)))
		}
		ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_term_rels WHERE "+strings.Join(conds, " AND "), qb.args, positiveFilter)
		if err != nil {
			return sqlIDSet{}, false, err
		}
		return sqlIDSetPositive(ids), true, nil
	}

	termIDs := expandClauseTermIDs(cl, termsByID, termsByTaxSlug, childrenByParent)
	if len(termIDs) == 0 {
		return sqlIDSetUnconstrained(), true, nil
	}

	if op == "AND" {
		acc := sqlIDSetUnconstrained()
		curFilter := positiveFilter
		for _, reqID := range termIDs {
			qb := &sqlQueryBuilder{backend: b}
			conds := []string{"entity_kind = 'post'"}
			if tax != "" {
				conds = append(conds, fmt.Sprintf("taxonomy = %s", qb.arg(tax)))
			}
			conds = append(conds, fmt.Sprintf("term_id = %s", qb.arg(reqID)))
			if tid != "" {
				conds = append(conds, fmt.Sprintf("(tenant_id = '' OR tenant_id = %s)", qb.arg(tid)))
			}
			ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_term_rels WHERE "+strings.Join(conds, " AND "), qb.args, curFilter)
			if err != nil {
				return sqlIDSet{}, false, err
			}
			acc = intersectSQLIDSets(acc, sqlIDSetPositive(ids))
			if acc.isEmptyPositive() {
				return acc, true, nil
			}
			curFilter = acc.ids
		}
		return acc, true, nil
	}

	probeFilter := positiveFilter
	if op == "NOT IN" {
		probeFilter = nil
	}
	qb := &sqlQueryBuilder{backend: b}
	conds := []string{"entity_kind = 'post'"}
	if tax != "" {
		conds = append(conds, fmt.Sprintf("taxonomy = %s", qb.arg(tax)))
	}
	if len(termIDs) == 1 {
		conds = append(conds, fmt.Sprintf("term_id = %s", qb.arg(termIDs[0])))
	} else {
		phs := make([]string, 0, len(termIDs))
		for _, id := range termIDs {
			phs = append(phs, qb.arg(id))
		}
		conds = append(conds, fmt.Sprintf("term_id IN (%s)", strings.Join(phs, ", ")))
	}
	if tid != "" {
		conds = append(conds, fmt.Sprintf("(tenant_id = '' OR tenant_id = %s)", qb.arg(tid)))
	}
	ids, err := probeSQLIDSet(ctx, b, "SELECT entity_id FROM admin_cms_term_rels WHERE "+strings.Join(conds, " AND "), qb.args, probeFilter)
	if err != nil {
		return sqlIDSet{}, false, err
	}
	res := sqlIDSetPositive(ids)
	if op == "NOT IN" {
		return res.invert(), true, nil
	}
	return res, true, nil
}

func evalRelClauseSQLIDSet(
	ctx context.Context,
	b *SQLCMSBackend,
	tid string,
	singleType string,
	rc RelClause,
	positiveFilter map[string]struct{},
) (sqlIDSet, bool, error) {
	dir := strings.ToLower(strings.TrimSpace(rc.Direction))
	if dir == "" {
		dir = "outbound"
	}
	evalDir := func(inbound bool, filter map[string]struct{}) (sqlIDSet, error) {
		qb := &sqlQueryBuilder{backend: b}
		var conds []string
		if f := strings.TrimSpace(rc.Field); f != "" {
			conds = append(conds, fmt.Sprintf("field_name = %s", qb.arg(f)))
		}
		selectCol := "source_id"
		if inbound {
			selectCol = "target_id"
			if len(rc.TargetIDs) == 1 {
				conds = append(conds, fmt.Sprintf("source_id = %s", qb.arg(strings.TrimSpace(rc.TargetIDs[0]))))
			} else if len(rc.TargetIDs) > 1 {
				phs := make([]string, 0, len(rc.TargetIDs))
				for _, id := range rc.TargetIDs {
					phs = append(phs, qb.arg(strings.TrimSpace(id)))
				}
				conds = append(conds, fmt.Sprintf("source_id IN (%s)", strings.Join(phs, ", ")))
			}
			if len(rc.TargetTypes) == 1 {
				conds = append(conds, fmt.Sprintf("source_type = %s", qb.arg(Slugify(rc.TargetTypes[0]))))
			} else if len(rc.TargetTypes) > 1 {
				phs := make([]string, 0, len(rc.TargetTypes))
				for _, t := range rc.TargetTypes {
					phs = append(phs, qb.arg(Slugify(t)))
				}
				conds = append(conds, fmt.Sprintf("source_type IN (%s)", strings.Join(phs, ", ")))
			}
			if singleType != "" {
				conds = append(conds, fmt.Sprintf("target_type = %s", qb.arg(singleType)))
			}
		} else {
			if len(rc.TargetIDs) == 1 {
				conds = append(conds, fmt.Sprintf("target_id = %s", qb.arg(strings.TrimSpace(rc.TargetIDs[0]))))
			} else if len(rc.TargetIDs) > 1 {
				phs := make([]string, 0, len(rc.TargetIDs))
				for _, id := range rc.TargetIDs {
					phs = append(phs, qb.arg(strings.TrimSpace(id)))
				}
				conds = append(conds, fmt.Sprintf("target_id IN (%s)", strings.Join(phs, ", ")))
			}
			if len(rc.TargetTypes) == 1 {
				conds = append(conds, fmt.Sprintf("target_type = %s", qb.arg(Slugify(rc.TargetTypes[0]))))
			} else if len(rc.TargetTypes) > 1 {
				phs := make([]string, 0, len(rc.TargetTypes))
				for _, t := range rc.TargetTypes {
					phs = append(phs, qb.arg(Slugify(t)))
				}
				conds = append(conds, fmt.Sprintf("target_type IN (%s)", strings.Join(phs, ", ")))
			}
			if singleType != "" {
				conds = append(conds, fmt.Sprintf("source_type = %s", qb.arg(singleType)))
			}
		}
		if tid != "" {
			conds = append(conds, fmt.Sprintf("(tenant_id = '' OR tenant_id = %s)", qb.arg(tid)))
		}
		sqlStr := "SELECT " + selectCol + " FROM admin_cms_rel_edges"
		if len(conds) > 0 {
			sqlStr += " WHERE " + strings.Join(conds, " AND ")
		}
		ids, err := probeSQLIDSet(ctx, b, sqlStr, qb.args, filter)
		if err != nil {
			return sqlIDSet{}, err
		}
		return sqlIDSetPositive(ids), nil
	}

	switch dir {
	case "outbound":
		s, err := evalDir(false, positiveFilter)
		return s, err == nil, err
	case "inbound":
		s, err := evalDir(true, positiveFilter)
		return s, err == nil, err
	case "any":
		outSet, err := evalDir(false, positiveFilter)
		if err != nil {
			return sqlIDSet{}, false, err
		}
		inSet, err := evalDir(true, positiveFilter)
		if err != nil {
			return sqlIDSet{}, false, err
		}
		return unionSQLIDSets(outSet, inSet), true, nil
	default:
		return sqlIDSet{}, false, nil
	}
}

// --- In-Memory Isomorphic Evaluators ---

func evalMetaQueryGroup(grp MetaQueryGroup, fields Record) bool {
	isOr := strings.EqualFold(strings.TrimSpace(grp.Relation), "OR")
	hasConditions := len(grp.Clauses) > 0 || len(grp.Groups) > 0
	if !hasConditions {
		return true
	}
	for _, cl := range grp.Clauses {
		ok := evalMetaClause(cl, fields)
		if isOr && ok {
			return true
		}
		if !isOr && !ok {
			return false
		}
	}
	for _, sub := range grp.Groups {
		ok := evalMetaQueryGroup(sub, fields)
		if isOr && ok {
			return true
		}
		if !isOr && !ok {
			return false
		}
	}
	return !isOr
}

func evalMetaClause(cl MetaClause, fields Record) bool {
	field := strings.TrimSpace(cl.Field)
	if field == "" {
		return true
	}
	op := strings.ToUpper(strings.TrimSpace(cl.Operator))
	if op == "" || op == "==" {
		op = "="
	}
	var rawVal any
	if fields != nil {
		rawVal = fields[field]
	}
	vals := extractIndexableMetaValues(rawVal)

	switch op {
	case "EXISTS":
		return len(vals) > 0
	case "NOT EXISTS":
		return len(vals) == 0
	case "=":
		return anyMetaValueMatches(vals, cl.Value, cl.Type, "=")
	case "!=":
		return !anyMetaValueMatches(vals, cl.Value, cl.Type, "=")
	case ">", ">=", "<", "<=":
		return anyMetaValueMatches(vals, cl.Value, cl.Type, op)
	case "BETWEEN":
		if len(cl.Values) < 2 {
			return false
		}
		n1, ok1 := clauseNumericTarget(cl.Values[0], cl.Type)
		n2, ok2 := clauseNumericTarget(cl.Values[1], cl.Type)
		for _, mv := range vals {
			if ok1 && ok2 && mv.hasNum {
				if mv.num >= n1 && mv.num <= n2 {
					return true
				}
			} else {
				lo, hi := fmt.Sprint(cl.Values[0]), fmt.Sprint(cl.Values[1])
				if mv.text >= lo && mv.text <= hi {
					return true
				}
			}
		}
		return false
	case "IN", "NOT IN":
		targets := cl.Values
		if len(targets) == 0 && cl.Value != nil {
			targets = []any{cl.Value}
		}
		matched := false
		for _, t := range targets {
			if anyMetaValueMatches(vals, t, cl.Type, "=") {
				matched = true
				break
			}
		}
		if op == "NOT IN" {
			return !matched
		}
		return matched
	case "STARTS_WITH":
		prefix := strings.ToLower(fmt.Sprint(cl.Value))
		for _, mv := range vals {
			if strings.HasPrefix(strings.ToLower(mv.text), prefix) {
				return true
			}
		}
		return false
	case "CONTAINS":
		needle := strings.ToLower(fmt.Sprint(cl.Value))
		for _, mv := range vals {
			if strings.Contains(strings.ToLower(mv.text), needle) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func anyMetaValueMatches(vals []indexedMetaValue, target any, hint, op string) bool {
	tNum, tIsNum := clauseNumericTarget(target, hint)
	tStr := fmt.Sprint(target)
	for _, mv := range vals {
		if tIsNum {
			if !mv.hasNum {
				if op == "=" && mv.text == tStr {
					return true
				}
				continue
			}
			switch op {
			case "=":
				if mv.num == tNum || mv.text == tStr {
					return true
				}
			case ">":
				if mv.num > tNum {
					return true
				}
			case ">=":
				if mv.num >= tNum {
					return true
				}
			case "<":
				if mv.num < tNum {
					return true
				}
			case "<=":
				if mv.num <= tNum {
					return true
				}
			}
			continue
		}
		switch op {
		case "=":
			if mv.text == tStr {
				return true
			}
		case ">":
			if mv.text > tStr {
				return true
			}
		case ">=":
			if mv.text >= tStr {
				return true
			}
		case "<":
			if mv.text < tStr {
				return true
			}
		case "<=":
			if mv.text <= tStr {
				return true
			}
		}
	}
	return false
}

func evalTaxQueryGroup(
	grp TaxQueryGroup,
	itemTermIDs []string,
	termsByID map[string]Term,
	termsByTaxSlug map[string]Term,
	childrenByParent map[string][]string,
) bool {
	isOr := strings.EqualFold(strings.TrimSpace(grp.Relation), "OR")
	if len(grp.Clauses) == 0 && len(grp.Groups) == 0 {
		return true
	}
	for _, cl := range grp.Clauses {
		ok := evalTaxClause(cl, itemTermIDs, termsByID, termsByTaxSlug, childrenByParent)
		if isOr && ok {
			return true
		}
		if !isOr && !ok {
			return false
		}
	}
	for _, sub := range grp.Groups {
		ok := evalTaxQueryGroup(sub, itemTermIDs, termsByID, termsByTaxSlug, childrenByParent)
		if isOr && ok {
			return true
		}
		if !isOr && !ok {
			return false
		}
	}
	return !isOr
}

func evalTaxClause(
	cl TaxClause,
	itemTermIDs []string,
	termsByID map[string]Term,
	termsByTaxSlug map[string]Term,
	childrenByParent map[string][]string,
) bool {
	tax := Slugify(cl.Taxonomy)
	op := strings.ToUpper(strings.TrimSpace(cl.Operator))
	if op == "" {
		op = "IN"
	}
	if op == "EXISTS" {
		for _, id := range itemTermIDs {
			if tm, ok := termsByID[id]; ok && (tax == "" || tm.Taxonomy == tax) {
				return true
			}
		}
		return false
	}
	expanded := expandClauseTermIDs(cl, termsByID, termsByTaxSlug, childrenByParent)
	if len(expanded) == 0 {
		return true
	}
	if op == "AND" {
		for _, reqID := range expanded {
			if !slices.Contains(itemTermIDs, reqID) {
				return false
			}
		}
		return true
	}
	anyHit := false
	for _, reqID := range expanded {
		if slices.Contains(itemTermIDs, reqID) {
			anyHit = true
			break
		}
	}
	if op == "NOT IN" {
		return !anyHit
	}
	return anyHit
}

func (p *Panel) snapshotRelEdgeLookups(tid string) (map[string][]RelationshipEdgeRecord, map[string][]RelationshipEdgeRecord) {
	bySrc := make(map[string][]RelationshipEdgeRecord)
	byDst := make(map[string][]RelationshipEdgeRecord)
	if p.cms == nil {
		return bySrc, byDst
	}
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	for _, edge := range p.cms.RelationshipEdges {
		if tid != "" && edge.TenantID != "" && edge.TenantID != tid {
			continue
		}
		sk := edge.SourceType + ":" + edge.SourceID
		tk := edge.TargetType + ":" + edge.TargetID
		bySrc[sk] = append(bySrc[sk], edge)
		byDst[tk] = append(byDst[tk], edge)
	}
	return bySrc, byDst
}

func evalRelClausesMemory(
	clauses []RelClause,
	cType, cID string,
	bySrc, byDst map[string][]RelationshipEdgeRecord,
) bool {
	entityKey := cType + ":" + cID
	for _, rc := range clauses {
		dir := strings.ToLower(strings.TrimSpace(rc.Direction))
		if dir == "" {
			dir = "outbound"
		}
		matched := false
		if dir == "outbound" || dir == "any" {
			for _, e := range bySrc[entityKey] {
				if relEdgeMatchesFilter(e.FieldName, e.TargetType, e.TargetID, rc) {
					matched = true
					break
				}
			}
		}
		if !matched && (dir == "inbound" || dir == "any") {
			for _, e := range byDst[entityKey] {
				if relEdgeMatchesFilter(e.FieldName, e.SourceType, e.SourceID, rc) {
					matched = true
					break
				}
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func relEdgeMatchesFilter(fieldName, peerType, peerID string, rc RelClause) bool {
	if rc.Field != "" && fieldName != rc.Field {
		return false
	}
	if len(rc.TargetTypes) > 0 && !slices.Contains(rc.TargetTypes, peerType) {
		return false
	}
	if len(rc.TargetIDs) > 0 && !slices.Contains(rc.TargetIDs, peerID) {
		return false
	}
	return true
}

func sortContentItemsBySpecs(items []ContentItem, specs []ContentSortSpec) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		for _, sp := range specs {
			cmp := compareContentItemBySpec(a, b, sp)
			if cmp != 0 {
				if sp.Desc {
					return cmp > 0
				}
				return cmp < 0
			}
		}
		return a.ID < b.ID
	})
}

func compareContentItemBySpec(a, b ContentItem, sp ContentSortSpec) int {
	field := strings.TrimSpace(sp.Field)
	switch field {
	case "", "updated_at":
		return a.UpdatedAt.Compare(b.UpdatedAt)
	case "created_at":
		return a.CreatedAt.Compare(b.CreatedAt)
	case "published_at":
		var ta, tb time.Time
		if a.PublishedAt != nil {
			ta = *a.PublishedAt
		} else {
			ta = a.CreatedAt
		}
		if b.PublishedAt != nil {
			tb = *b.PublishedAt
		} else {
			tb = b.CreatedAt
		}
		return ta.Compare(tb)
	case "title":
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	case "slug":
		return strings.Compare(a.Slug, b.Slug)
	case "menu_order":
		return cmpInt(a.MenuOrder, b.MenuOrder)
	default:
		metaKey := strings.TrimPrefix(field, "meta:")
		var va, vb any
		if a.Fields != nil {
			va = a.Fields[metaKey]
		}
		if b.Fields != nil {
			vb = b.Fields[metaKey]
		}
		mva := extractIndexableMetaValues(va)
		mvb := extractIndexableMetaValues(vb)
		if len(mva) == 0 && len(mvb) == 0 {
			return 0
		}
		if len(mva) == 0 {
			return -1
		}
		if len(mvb) == 0 {
			return 1
		}
		if (sp.Numeric || (mva[0].hasNum && mvb[0].hasNum)) && mva[0].hasNum && mvb[0].hasNum {
			if mva[0].num < mvb[0].num {
				return -1
			}
			if mva[0].num > mvb[0].num {
				return 1
			}
			return 0
		}
		return strings.Compare(strings.ToLower(mva[0].text), strings.ToLower(mvb[0].text))
	}
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func (p *Panel) computeQueryFacets(
	items []ContentItem,
	facetFields []string,
	facetTaxonomies []string,
	termsByID map[string]Term,
) map[string][]FacetBucket {
	out := make(map[string][]FacetBucket)
	for _, field := range facetFields {
		fName := strings.TrimSpace(field)
		if fName == "" {
			continue
		}
		counts := make(map[string]int)
		for _, it := range items {
			if it.Fields == nil {
				continue
			}
			seen := make(map[string]bool)
			for _, mv := range extractIndexableMetaValues(it.Fields[fName]) {
				if mv.text != "" && !seen[mv.text] {
					seen[mv.text] = true
					counts[mv.text]++
				}
			}
		}
		buckets := make([]FacetBucket, 0, len(counts))
		for val, cnt := range counts {
			buckets = append(buckets, FacetBucket{Value: val, Label: val, Count: cnt})
		}
		sort.Slice(buckets, func(i, j int) bool {
			if buckets[i].Count != buckets[j].Count {
				return buckets[i].Count > buckets[j].Count
			}
			return buckets[i].Value < buckets[j].Value
		})
		out["field:"+fName] = buckets
	}

	for _, tax := range facetTaxonomies {
		txSlug := Slugify(tax)
		if txSlug == "" {
			continue
		}
		counts := make(map[string]int)
		for _, it := range items {
			for _, tid := range it.TermIDs {
				if tm, ok := termsByID[tid]; ok && tm.Taxonomy == txSlug {
					counts[tid]++
				}
			}
		}
		buckets := make([]FacetBucket, 0, len(counts))
		for tid, cnt := range counts {
			tm := termsByID[tid]
			buckets = append(buckets, FacetBucket{Value: tm.Slug, Label: tm.Name, Count: cnt})
		}
		sort.Slice(buckets, func(i, j int) bool {
			if buckets[i].Count != buckets[j].Count {
				return buckets[i].Count > buckets[j].Count
			}
			return buckets[i].Label < buckets[j].Label
		})
		out["taxonomy:"+txSlug] = buckets
	}
	return out
}

// --- Zero-N+1 Batched Preloader (Media, Authors, Terms, Cycle-Guarded N-Hop Polymorphic Relationships) ---

func (p *Panel) batchHydrateContentItems(
	ctx context.Context,
	pr *Principal,
	tid string,
	items []ContentItem,
	preload ContentPreloadSpec,
	termsByID map[string]Term,
	ctSpecs map[string]ContentTypeSpec,
	depth int,
	visited map[string]bool,
) []HydratedContentItem {
	if len(items) == 0 {
		return []HydratedContentItem{}
	}

	// 1. Collect all unique author IDs, media IDs, and outbound source keys in one pass.
	authorIDs := make(map[string]bool)
	mediaIDs := make(map[string]bool)
	sourceKeys := make([]string, 0, len(items))
	for _, it := range items {
		if preload.Authors && it.AuthorID != "" {
			authorIDs[it.AuthorID] = true
		}
		if preload.Media {
			if it.FeaturedMediaID != "" {
				mediaIDs[it.FeaturedMediaID] = true
			}
			collectRecordMediaIDs(it.Fields, mediaIDs)
		}
		sourceKeys = append(sourceKeys, it.Type+":"+it.ID)
	}

	// 2. Batch-fetch authors once.
	var usersByID map[string]UserAccount
	if len(authorIDs) > 0 && p.cms != nil {
		usersByID = make(map[string]UserAccount, len(authorIDs))
		p.cms.mu.RLock()
		for uid := range authorIDs {
			if u, ok := p.cms.Users[uid]; ok {
				usersByID[uid] = u.PublicView()
			}
		}
		p.cms.mu.RUnlock()
	}

	// 3. Batch-fetch media once (with V9 extended overlays).
	var mediaByID map[string]MediaItem
	if len(mediaIDs) > 0 && p.media != nil {
		mediaByID = make(map[string]MediaItem, len(mediaIDs))
		if list, err := p.media.List(ctx, tid, ""); err == nil {
			for _, m := range list {
				if mediaIDs[m.ID] {
					mediaByID[m.ID] = p.ApplyMediaOverlay(m)
				}
			}
		}
	}

	// 4. Batch-fetch relationship edges once (via single SQL IN query when SQLCMSBackend is active, else memory map).
	maxDepth := preload.MaxDepth
	if maxDepth <= 0 && len(preload.Relationships) > 0 {
		maxDepth = 1
	}
	if maxDepth > 4 {
		maxDepth = 4
	}
	wantRel := len(preload.Relationships) > 0 && depth < maxDepth
	var edgesBySource map[string][]RelationshipEdgeRecord
	var relPosts map[string]HydratedContentItem
	var relUsers map[string]UserAccount
	var relMedia map[string]MediaItem
	var relResources map[string]Record

	if wantRel {
		edgesBySource = p.batchLoadOutboundEdges(ctx, tid, items, preload.Relationships)
		postTargetIDs := make(map[string]bool)
		userTargetIDs := make(map[string]bool)
		mediaTargetIDs := make(map[string]bool)
		resTargetsBySlug := make(map[string][]string)

		nextVisited := make(map[string]bool, len(visited)+len(sourceKeys))
		for k, v := range visited {
			nextVisited[k] = v
		}
		for _, sk := range sourceKeys {
			nextVisited[sk] = true
		}

		for _, edges := range edgesBySource {
			for _, edge := range edges {
				tKey := edge.TargetType + ":" + edge.TargetID
				if nextVisited[tKey] {
					continue
				}
				switch {
				case edge.TargetType == "user":
					userTargetIDs[edge.TargetID] = true
				case edge.TargetType == "media":
					mediaTargetIDs[edge.TargetID] = true
				case strings.HasPrefix(edge.TargetType, "term:"):
					// Already in termsByID!
				case strings.HasPrefix(edge.TargetType, "resource:"):
					rSlug := strings.TrimPrefix(edge.TargetType, "resource:")
					resTargetsBySlug[rSlug] = append(resTargetsBySlug[rSlug], edge.TargetID)
				default:
					postTargetIDs[edge.TargetID] = true
				}
			}
		}

		if len(postTargetIDs) > 0 && p.cms != nil {
			var childPosts []ContentItem
			p.cms.mu.RLock()
			for pid := range postTargetIDs {
				if cp, ok := p.cms.Content[pid]; ok && cp.Status != StatusTrash {
					childPosts = append(childPosts, cloneContentItem(cp))
				}
			}
			p.cms.mu.RUnlock()
			hydratedChildren := p.batchHydrateContentItems(ctx, pr, tid, childPosts, preload, termsByID, ctSpecs, depth+1, nextVisited)
			relPosts = make(map[string]HydratedContentItem, len(hydratedChildren))
			for _, hc := range hydratedChildren {
				relPosts[hc.Item.ID] = hc
			}
		}
		if len(userTargetIDs) > 0 && p.cms != nil {
			relUsers = make(map[string]UserAccount, len(userTargetIDs))
			p.cms.mu.RLock()
			for uid := range userTargetIDs {
				if u, ok := p.cms.Users[uid]; ok {
					relUsers[uid] = u.PublicView()
				}
			}
			p.cms.mu.RUnlock()
		}
		if len(mediaTargetIDs) > 0 && p.media != nil {
			relMedia = make(map[string]MediaItem, len(mediaTargetIDs))
			if list, err := p.media.List(ctx, tid, ""); err == nil {
				for _, m := range list {
					if mediaTargetIDs[m.ID] {
						relMedia[m.ID] = p.ApplyMediaOverlay(m)
					}
				}
			}
		}
		if len(resTargetsBySlug) > 0 && p.store != nil {
			relResources = make(map[string]Record)
			for rSlug, rIDs := range resTargetsBySlug {
				if sp, ok := p.LookupResource(rSlug); ok {
					rtid := ""
					if sp.TenantScoped {
						rtid = tid
					}
					for _, rid := range rIDs {
						if rec, err := p.store.Get(ctx, sp.Table, rtid, rid); err == nil {
							relResources[rSlug+":"+rid] = rec
						}
					}
				}
			}
		}
	}

	// 5. Assemble hydrated slice with field-level RBAC scrubbing and custom permalink formatting.
	out := make([]HydratedContentItem, 0, len(items))
	for _, it := range items {
		scrubbed := p.scrubContentItemFieldsForPrincipal(pr, tid, it)
		ct := ctSpecs[scrubbed.Type]
		var itemTerms []Term
		for _, termID := range scrubbed.TermIDs {
			if tm, ok := termsByID[termID]; ok {
				itemTerms = append(itemTerms, tm)
			}
		}
		hc := HydratedContentItem{
			Item:      scrubbed,
			Permalink: p.FormatContentTypePermalink(p.cfg.SiteURL, tid, ct, scrubbed),
		}
		if preload.Terms {
			hc.Terms = itemTerms
		}
		if preload.Authors && usersByID != nil {
			if u, ok := usersByID[scrubbed.AuthorID]; ok {
				cp := u
				hc.Author = &cp
			}
		}
		if preload.Media && mediaByID != nil {
			itemMedia := make(map[string]MediaItem)
			if scrubbed.FeaturedMediaID != "" {
				if m, ok := mediaByID[scrubbed.FeaturedMediaID]; ok {
					itemMedia[scrubbed.FeaturedMediaID] = m
				}
			}
			localIDs := make(map[string]bool)
			collectRecordMediaIDs(scrubbed.Fields, localIDs)
			for mid := range localIDs {
				if m, ok := mediaByID[mid]; ok {
					itemMedia[mid] = m
				}
			}
			if len(itemMedia) > 0 {
				hc.Media = itemMedia
			}
		}
		if wantRel {
			sk := scrubbed.Type + ":" + scrubbed.ID
			edges := edgesBySource[sk]
			if len(edges) > 0 {
				relMap := make(map[string][]HydratedRelatedItem)
				for _, edge := range edges {
					hr := HydratedRelatedItem{
						FieldName:   edge.FieldName,
						TargetType:  edge.TargetType,
						TargetID:    edge.TargetID,
						Order:       edge.Order,
						PivotFields: cloneRecord(edge.PivotFields),
					}
					switch {
					case edge.TargetType == "user":
						if u, ok := relUsers[edge.TargetID]; ok {
							cp := u
							hr.User = &cp
						}
					case edge.TargetType == "media":
						if m, ok := relMedia[edge.TargetID]; ok {
							cp := m
							hr.Media = &cp
						}
					case strings.HasPrefix(edge.TargetType, "term:"):
						if tm, ok := termsByID[edge.TargetID]; ok {
							cp := tm
							hr.Term = &cp
						}
					case strings.HasPrefix(edge.TargetType, "resource:"):
						rSlug := strings.TrimPrefix(edge.TargetType, "resource:")
						if rec, ok := relResources[rSlug+":"+edge.TargetID]; ok {
							hr.Resource = cloneRecord(rec)
						}
					default:
						if cp, ok := relPosts[edge.TargetID]; ok {
							cpCopy := cp
							hr.Post = &cpCopy
						}
					}
					relMap[edge.FieldName] = append(relMap[edge.FieldName], hr)
				}
				hc.Related = relMap
			}
		}
		out = append(out, hc)
	}
	return out
}

func (p *Panel) batchLoadOutboundEdges(
	ctx context.Context,
	tid string,
	items []ContentItem,
	relFields []string,
) map[string][]RelationshipEdgeRecord {
	out := make(map[string][]RelationshipEdgeRecord)
	if len(items) == 0 || p.cms == nil {
		return out
	}
	allowAll := slices.Contains(relFields, "*")
	fieldSet := make(map[string]bool, len(relFields))
	for _, f := range relFields {
		fieldSet[f] = true
	}

	if sqlBackend, ok := p.cms.backend.(*SQLCMSBackend); ok && sqlBackend != nil && sqlBackend.db != nil {
		qb := &sqlQueryBuilder{backend: sqlBackend}
		idPHs := make([]string, 0, len(items))
		wantSourceKeys := make(map[string]bool, len(items))
		for _, it := range items {
			idPHs = append(idPHs, qb.arg(it.ID))
			wantSourceKeys[it.Type+":"+it.ID] = true
		}
		var conds []string
		if tid != "" {
			conds = append(conds, fmt.Sprintf("(tenant_id = '' OR tenant_id = %s)", qb.arg(tid)))
		}
		conds = append(conds, fmt.Sprintf("source_id IN (%s)", strings.Join(idPHs, ", ")))
		if !allowAll && len(relFields) > 0 {
			fPHs := make([]string, 0, len(relFields))
			for _, f := range relFields {
				fPHs = append(fPHs, qb.arg(f))
			}
			conds = append(conds, fmt.Sprintf("field_name IN (%s)", strings.Join(fPHs, ", ")))
		}
		qStr := "SELECT edge_key, tenant_id, source_type, source_id, field_name, target_type, target_id, ord, pivot_json FROM admin_cms_rel_edges WHERE " +
			strings.Join(conds, " AND ") + " ORDER BY ord ASC"
		if rows, err := sqlBackend.db.QueryContext(ctx, qStr, qb.args...); err == nil {
			defer rows.Close()
			for rows.Next() {
				var e RelationshipEdgeRecord
				var pivRaw string
				if rows.Scan(&e.Key, &e.TenantID, &e.SourceType, &e.SourceID, &e.FieldName, &e.TargetType, &e.TargetID, &e.Order, &pivRaw) == nil {
					sk := e.SourceType + ":" + e.SourceID
					if !wantSourceKeys[sk] {
						continue
					}
					if pivRaw != "" && pivRaw != "{}" {
						_ = json.Unmarshal([]byte(pivRaw), &e.PivotFields)
					}
					out[sk] = append(out[sk], e)
				}
			}
			return out
		}
	}

	wantSourceKeys := make(map[string]bool, len(items))
	for _, it := range items {
		wantSourceKeys[it.Type+":"+it.ID] = true
	}
	p.cms.mu.RLock()
	for _, e := range p.cms.RelationshipEdges {
		if tid != "" && e.TenantID != "" && e.TenantID != tid {
			continue
		}
		sk := e.SourceType + ":" + e.SourceID
		if !wantSourceKeys[sk] {
			continue
		}
		if !allowAll && !fieldSet[e.FieldName] {
			continue
		}
		out[sk] = append(out[sk], e)
	}
	p.cms.mu.RUnlock()
	for sk := range out {
		sort.Slice(out[sk], func(i, j int) bool { return out[sk][i].Order < out[sk][j].Order })
	}
	return out
}

func collectRecordMediaIDs(rec Record, dst map[string]bool) {
	for _, raw := range rec {
		switch v := raw.(type) {
		case string:
			if strings.HasPrefix(v, "med_") {
				dst[v] = true
			}
		case []string:
			for _, s := range v {
				if strings.HasPrefix(s, "med_") {
					dst[s] = true
				}
			}
		case []any:
			for _, elem := range v {
				if s, ok := elem.(string); ok && strings.HasPrefix(s, "med_") {
					dst[s] = true
				} else if sub, okM := elem.(map[string]any); okM {
					collectRecordMediaIDs(Record(sub), dst)
				}
			}
		case Record:
			collectRecordMediaIDs(v, dst)
		case map[string]any:
			collectRecordMediaIDs(Record(v), dst)
		}
	}
}

func (p *Panel) scrubContentItemFieldsForPrincipal(pr *Principal, tid string, it ContentItem) ContentItem {
	cp := cloneContentItem(it)
	if len(cp.Fields) == 0 {
		return cp
	}
	groups := p.MatchFieldGroups(FieldGroupMatchContext{
		TenantID:  tid,
		PostType:  cp.Type,
		TermIDs:   cp.TermIDs,
		Principal: pr,
	})
	for _, fg := range groups {
		for _, f := range fg.Fields {
			if pr == nil {
				// Public/unauthenticated read: enforce ShowInREST when explicitly disabled on group or field?
				// Note: REST delivery API enforces ShowInREST separately; ViewRoles always applies!
				if len(f.ViewRoles) > 0 {
					delete(cp.Fields, f.Name)
				}
				continue
			}
			if len(f.ViewRoles) > 0 && !p.principalMatchesAnyRole(pr, f.ViewRoles) {
				delete(cp.Fields, f.Name)
			}
		}
	}
	return cp
}
