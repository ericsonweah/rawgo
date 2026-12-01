package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/search"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// HybridSearchHit represents a Reciprocal Rank Fusion (RRF) result combining Okapi BM25F lexical search
// (with custom field SearchWeight boosts) and HNSW semantic vector similarity.
type HybridSearchHit struct {
	ContentID   string   `json:"content_id"`
	ContentType string   `json:"content_type"`
	Title       string   `json:"title"`
	Slug        string   `json:"slug"`
	URL         string   `json:"url"`
	BM25Score   float64  `json:"bm25_score,omitempty"`
	VectorScore float32  `json:"vector_score,omitempty"`
	RRFScore    float64  `json:"rrf_score"`
	Sources     []string `json:"sources"`
}

// BuildWeightedContentSearchDocument enriches a CMS ContentItem into a search.Document and semantic embedding corpus
// honoring ACFFieldSpec.Searchable, ACFFieldSpec.SearchWeight boosts, numeric filters, and categorical facets.
func BuildWeightedContentSearchDocument(panel *rawadmin.Panel, item rawadmin.ContentItem) (search.Document, string) {
	var bodyParts []string
	var highBoostParts []string
	var medBoostParts []string
	numbers := make(map[string]float64)
	facets := map[string][]string{
		"type":   {item.Type},
		"status": {string(item.Status)},
	}
	if item.TenantID != "" {
		facets["tenant_id"] = []string{item.TenantID}
	}
	for _, blk := range item.Blocks {
		if strings.TrimSpace(blk.Text) != "" {
			bodyParts = append(bodyParts, blk.Text)
		}
	}

	if panel != nil {
		// Taxonomy facets
		if len(item.TermIDs) > 0 {
			allTerms := panel.ListTerms(item.TenantID, "")
			for _, tm := range allTerms {
				if slices.Contains(item.TermIDs, tm.ID) {
					facets["tax_"+tm.Taxonomy] = append(facets["tax_"+tm.Taxonomy], tm.Slug)
				}
			}
		}

		// Custom fields (Searchable + SearchWeight + Filterable facets + Numbers)
		groups := panel.MatchFieldGroups(rawadmin.FieldGroupMatchContext{
			TenantID:   item.TenantID,
			PostType:   item.Type,
			PostStatus: string(item.Status),
			TermIDs:    item.TermIDs,
		})
		for _, fg := range groups {
			for _, f := range fg.Fields {
				if len(f.ViewRoles) > 0 {
					continue // Never index restricted ViewRoles fields into shared search corpus
				}
				val := item.Fields[f.Name]
				if f.Type == rawadmin.ACFComputed && f.Formula != "" {
					if cv, err := rawadmin.EvaluateComputedFormula(f.Formula, item.Fields); err == nil {
						val = cv
					}
				}
				if val == nil {
					continue
				}
				txt := flattenSearchableFieldValue(val)
				if f.Filterable && txt != "" && len(txt) <= 120 {
					facets["meta_"+f.Name] = append(facets["meta_"+f.Name], txt)
				}
				if n, ok := extractNumericSearchValue(val); ok {
					numbers[f.Name] = n
				}
				if f.Searchable || f.PublicThemeBinding || f.Filterable {
					if txt == "" {
						continue
					}
					w := f.SearchWeight
					if w <= 0 {
						w = 1.0
					}
					switch {
					case w >= 2.5:
						reps := min(int(math.Round(w/2.0)), 3)
						for i := 0; i < max(reps, 1); i++ {
							highBoostParts = append(highBoostParts, txt)
						}
					case w >= 1.4:
						medBoostParts = append(medBoostParts, txt)
					default:
						bodyParts = append(bodyParts, txt)
					}
				}
			}
		}
	}

	title := item.Title
	if len(highBoostParts) > 0 {
		title = strings.TrimSpace(title + " " + strings.Join(highBoostParts, " "))
	}
	summary := item.Excerpt
	if len(medBoostParts) > 0 {
		summary = strings.TrimSpace(summary + " " + strings.Join(medBoostParts, " "))
	}
	prefix := "/admin"
	if panel != nil && panel.Prefix() != "" {
		prefix = panel.Prefix()
	}

	doc := search.Document{
		ID: "cms:" + item.ID,
		Fields: map[string]string{
			"title":   title,
			"summary": summary,
			"body":    strings.Join(bodyParts, "\n"),
		},
		Facets:  facets,
		Numbers: numbers,
		Stored: map[string]any{
			"kind":         "content",
			"content_id":   item.ID,
			"content_type": item.Type,
			"title":        item.Title,
			"slug":         item.Slug,
			"url":          fmt.Sprintf("%s/cms/%s/%s", prefix, item.Type, item.ID),
		},
	}

	corpus := strings.TrimSpace(strings.Join([]string{
		strings.ReplaceAll(title, "-", " "),
		strings.ReplaceAll(summary, "-", " "),
		strings.ReplaceAll(strings.Join(bodyParts, " "), "-", " "),
	}, " "))
	return doc, corpus
}

func normalizeHyphenatedBM25Query(q string) string {
	var b strings.Builder
	b.Grow(len(q))
	inQuotes := false
	for i := 0; i < len(q); i++ {
		ch := q[i]
		if ch == '"' {
			inQuotes = !inQuotes
			b.WriteByte(ch)
			continue
		}
		if !inQuotes && ch == '-' && i > 0 && i+1 < len(q) && q[i-1] != ' ' && q[i+1] != ' ' {
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func flattenSearchableFieldValue(v any) string {
	switch tv := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(tv)
	case []string:
		return strings.Join(tv, " ")
	case []any:
		var parts []string
		for _, elem := range tv {
			if s := flattenSearchableFieldValue(elem); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	case map[string]any:
		if fmtStr, ok := tv["formatted"].(string); ok && fmtStr != "" {
			return fmtStr
		}
		var parts []string
		for k, mv := range tv {
			if k == "acf_fc_layout" {
				continue
			}
			if s := flattenSearchableFieldValue(mv); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	default:
		return fmt.Sprint(tv)
	}
}

func extractNumericSearchValue(v any) (float64, bool) {
	switch tv := v.(type) {
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case float64:
		return tv, !math.IsNaN(tv) && !math.IsInf(tv, 0)
	case rawadmin.ACFMoneyValue:
		return float64(tv.AmountMinor), true
	case map[string]any:
		if m, ok := tv["amount_minor"]; ok {
			return extractNumericSearchValue(m)
		}
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(tv), 64)
		if err == nil {
			return f, true
		}
	}
	return 0, false
}

// HybridSearchContent executes hybrid BM25F + HNSW semantic vector search fused via Reciprocal Rank Fusion (RRF).
func (p *Pack) HybridSearchContent(
	ctx context.Context,
	tenantID, query string,
	termFilters []search.TermFilter,
	numericFilters []search.NumericRangeFilter,
	limit int,
) ([]HybridSearchHit, error) {
	if p == nil || strings.TrimSpace(query) == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if tenantID != "" {
		termFilters = append(slices.Clone(termFilters), search.TermFilter{Field: "tenant_id", Values: []string{tenantID}})
	}

	bm25ByKey := make(map[string]search.SearchHit)
	var lexicalIDs []string
	if p.Search != nil {
		sr, err := p.Search.Search(ctx, search.SearchRequest{
			Query:          normalizeHyphenatedBM25Query(query),
			TermFilters:    termFilters,
			NumericFilters: numericFilters,
			Limit:          limit * 2,
		})
		if err == nil && sr != nil {
			for _, h := range sr.Hits {
				if cid, _ := h.Document.Stored["content_id"].(string); cid != "" {
					cType, _ := h.Document.Stored["content_type"].(string)
					key := cType + ":" + cid
					bm25ByKey[key] = h
					lexicalIDs = append(lexicalIDs, key)
				}
			}
		}
	}

	var vecHits []vector.Hit
	vecScoreByKey := make(map[string]float32)
	if p.Vectors != nil && p.Vectors.Stats().Count > 0 {
		var vFilter map[string]string
		if tenantID != "" {
			vFilter = map[string]string{"tenant_id": tenantID}
		}
		vh, vErr := p.Vectors.Search(vector.SearchRequest{
			Vector:   DeterministicTextEmbed32(strings.ReplaceAll(query, "-", " ")),
			TopK:     limit * 2,
			Filter:   vFilter,
			MinScore: 0.05,
		})
		if vErr == nil {
			// If structured term/numeric filters were supplied and BM25 ran, restrict vector hits when filter requires match
			vecHits = vh
			for _, h := range vh {
				vecScoreByKey[h.ID] = h.Score
			}
		}
	}

	fused := vector.HybridFuseHits(60.0, lexicalIDs, vecHits)
	out := make([]HybridSearchHit, 0, min(limit, len(fused)))
	for _, fh := range fused {
		if len(out) >= limit {
			break
		}
		cType, cid, ok := strings.Cut(fh.ID, ":")
		if !ok || cid == "" {
			continue
		}
		var sources []string
		bh, hasBM25 := bm25ByKey[fh.ID]
		if hasBM25 {
			sources = append(sources, "bm25f")
		}
		vScore, hasVec := vecScoreByKey[fh.ID]
		if hasVec {
			sources = append(sources, "hnsw")
		}
		// Enforce structured filters when present and item didn't pass BM25 filter
		if (len(termFilters) > 0 || len(numericFilters) > 0) && !hasBM25 {
			continue
		}
		title := fh.Metadata["title"]
		slug := fh.Metadata["slug"]
		urlStr := ""
		if hasBM25 {
			if t, _ := bh.Document.Stored["title"].(string); t != "" {
				title = t
			}
			if s, _ := bh.Document.Stored["slug"].(string); s != "" {
				slug = s
			}
			urlStr, _ = bh.Document.Stored["url"].(string)
		}
		if urlStr == "" && p.Panel != nil {
			urlStr = fmt.Sprintf("%s/cms/%s/%s", p.Panel.Prefix(), cType, cid)
		}
		out = append(out, HybridSearchHit{
			ContentID:   cid,
			ContentType: cType,
			Title:       title,
			Slug:        slug,
			URL:         urlStr,
			BM25Score:   bh.Score,
			VectorScore: vScore,
			RRFScore:    float64(fh.Score) + 1e-3*bh.Score,
			Sources:     sources,
		})
	}
	slices.SortFunc(out, func(a, b HybridSearchHit) int {
		if a.RRFScore > b.RRFScore {
			return -1
		}
		if a.RRFScore < b.RRFScore {
			return 1
		}
		return strings.Compare(a.ContentID, b.ContentID)
	})
	return out, nil
}

// RegisterV11SchemaMCPTools registers schema-aware V11 Model Context Protocol tools onto srv:
//   - admin.schema.inspect: returns the Entity-Relationship SchemaGraph, CPTs, Taxonomies, and FieldGroups
//   - admin.cms.query: executes typed ContentQuery (MetaQuery, TaxQuery, RelQuery, Facets)
//   - admin.cms.suggest_fields: proposes & schema-validates structured custom field values for a CPT
func RegisterV11SchemaMCPTools(srv *mcp.Server, panel *rawadmin.Panel) {
	if srv == nil || panel == nil {
		return
	}

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "admin.schema.inspect",
		Description: "Inspect registered Custom Post Types, Taxonomies, Field Groups, Options Pages, and the Entity-Relationship Schema Graph.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"tenant_id":    {Type: "string", Description: "Optional tenant ID"},
				"content_type": {Type: "string", Description: "Optional CPT slug filter"},
			},
		},
	}, func(_ context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		tid, _ := args["tenant_id"].(string)
		ctFilter, _ := args["content_type"].(string)
		graph := panel.BuildSchemaGraph(tid)
		var fieldGroups []rawadmin.FieldGroupSpec
		if ctFilter != "" {
			fieldGroups = panel.MatchFieldGroups(rawadmin.FieldGroupMatchContext{TenantID: tid, PostType: ctFilter})
		} else {
			fieldGroups = panel.FieldGroups(tid)
		}
		raw, _ := json.Marshal(map[string]any{
			"schema_graph":  graph,
			"content_types": panel.ContentTypes(),
			"taxonomies":    panel.Taxonomies(),
			"field_groups":  fieldGroups,
			"options_pages": panel.OptionsPages(tid),
		})
		return mcp.NewTextResult(string(raw)), nil
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "admin.cms.query",
		Description: "Execute an indexed ContentQuery across Custom Post Types, custom field MetaQuery, TaxQuery, RelQuery, and facets.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"tenant_id":    {Type: "string"},
				"content_type": {Type: "string", Description: "CPT slug (e.g. post, case-study)"},
				"search":       {Type: "string", Description: "Optional search phrase"},
				"status":       {Type: "string", Description: "Optional status filter (published, draft)"},
				"per_page":     {Type: "integer", Description: "Items per page (1..100)"},
				"meta_field":   {Type: "string", Description: "Optional custom field name filter"},
				"meta_value":   {Type: "string", Description: "Optional custom field value filter"},
			},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		tid, _ := args["tenant_id"].(string)
		cType, _ := args["content_type"].(string)
		searchStr, _ := args["search"].(string)
		statusStr, _ := args["status"].(string)
		perPage := 20
		if f, ok := args["per_page"].(float64); ok && f > 0 {
			perPage = int(f)
		} else if n, ok := args["per_page"].(int); ok && n > 0 {
			perPage = n
		}
		cq := rawadmin.ContentQuery{
			TenantID: tid,
			Search:   searchStr,
			PerPage:  perPage,
		}
		if cType != "" {
			cq.ContentTypes = []string{cType}
		}
		if statusStr != "" {
			cq.Statuses = []rawadmin.ContentStatus{rawadmin.ContentStatus(statusStr)}
		}
		if mf, _ := args["meta_field"].(string); mf != "" {
			cq.MetaQuery = &rawadmin.MetaQueryGroup{
				Relation: "AND",
				Clauses: []rawadmin.MetaClause{{
					Field:    mf,
					Operator: "=",
					Value:    args["meta_value"],
				}},
			}
		}
		sysPr := &rawadmin.Principal{ID: "mcp-query", TenantID: tid, IsSuperAdmin: true}
		res, err := panel.ExecuteContentQuery(ctx, sysPr, cq)
		if err != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{mcp.TextContent{Text: err.Error()}},
			}, nil
		}
		raw, _ := json.Marshal(res)
		return mcp.NewTextResult(string(raw)), nil
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "admin.cms.suggest_fields",
		Description: "Suggest and strictly schema-validate structured custom field values against all FieldGroups attached to a CPT.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"tenant_id":        {Type: "string"},
				"content_type":     {Type: "string", Description: "Target CPT slug"},
				"title":            {Type: "string", Description: "Draft title"},
				"candidate_fields": {Type: "object", Description: "Optional candidate field values to validate & normalize"},
			},
			Required: []string{"content_type", "title"},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		tid, _ := args["tenant_id"].(string)
		cType, _ := args["content_type"].(string)
		title, _ := args["title"].(string)
		candidates, _ := args["candidate_fields"].(map[string]any)
		if candidates == nil {
			candidates = make(map[string]any)
		}

		groups := panel.MatchFieldGroups(rawadmin.FieldGroupMatchContext{
			TenantID: tid,
			PostType: cType,
		})
		proposed := make(map[string]any, len(candidates))
		for k, v := range candidates {
			proposed[k] = v
		}
		for _, fg := range groups {
			for _, f := range fg.Fields {
				if rawadmin.IsLayoutOnlyFieldType(f.Type) || f.Type == rawadmin.ACFComputed {
					continue
				}
				if _, exists := proposed[f.Name]; exists {
					continue
				}
				if f.DefaultValue != nil {
					proposed[f.Name] = f.DefaultValue
					continue
				}
				switch f.Type {
				case rawadmin.ACFText, rawadmin.ACFTextarea:
					if f.Required {
						proposed[f.Name] = title + " — " + f.Label
					}
				case rawadmin.ACFSelect, rawadmin.ACFRadio, rawadmin.ACFButtonGroup:
					if len(f.Choices) > 0 {
						proposed[f.Name] = f.Choices[0].Value
					}
				case rawadmin.ACFTrueFalse:
					proposed[f.Name] = false
				case rawadmin.ACFNumber, rawadmin.ACFRange:
					if f.Min != nil {
						proposed[f.Name] = *f.Min
					} else if f.Required {
						proposed[f.Name] = 1
					}
				case rawadmin.ACFMoney:
					if f.Required {
						cur := f.CurrencyDefault
						if cur == "" {
							cur = "USD"
						}
						proposed[f.Name] = map[string]any{"amount_minor": 0, "currency": cur}
					}
				}
			}
		}

		sysPr := &rawadmin.Principal{ID: "mcp-field-suggester", TenantID: tid, IsSuperAdmin: true}
		normalized, verr := panel.ValidateAndNormalizeFieldGroups(ctx, sysPr, tid, groups, proposed, nil)
		out := map[string]any{
			"content_type": cType,
			"valid":        verr == nil || !verr.HasAny(),
			"normalized":   normalized,
		}
		if verr != nil && verr.HasAny() {
			out["validation_errors"] = verr.Errors
		}
		raw, _ := json.Marshal(out)
		return mcp.NewTextResult(string(raw)), nil
	})
}

// BuildDedicatedCPTTableMigrationSpec generates an additive zero-downtime SQL migration spec for a dedicated CPT table
// and evaluates it through primitives/sql's EvaluatePreCutoverMigrationGate.
func EvaluateDedicatedCPTTableMigrationGate(
	version string,
	ct rawadmin.ContentTypeSpec,
	fields []rawadmin.ACFFieldSpec,
	applied []rawsql.AppliedMigrationRecord,
) (rawsql.SchemaMigrationSpec, rawsql.MigrationGateReport) {
	tableSlug := strings.ReplaceAll(rawadmin.Slugify(ct.Slug), "-", "_")
	if tableSlug == "" {
		tableSlug = "post"
	}
	tableName := "admin_cpt_" + tableSlug

	var cols []string
	cols = append(cols,
		"id TEXT PRIMARY KEY",
		"tenant_id TEXT NOT NULL DEFAULT ''",
		"slug TEXT NOT NULL",
		"title TEXT NOT NULL",
		"status TEXT NOT NULL",
		"author_id TEXT NOT NULL DEFAULT ''",
		"published_at TEXT",
		"updated_at TEXT NOT NULL",
	)
	seen := map[string]bool{
		"id": true, "tenant_id": true, "slug": true, "title": true,
		"status": true, "author_id": true, "published_at": true, "updated_at": true,
	}
	for _, f := range fields {
		if rawadmin.IsLayoutOnlyFieldType(f.Type) {
			continue
		}
		col := "cf_" + strings.ReplaceAll(rawadmin.Slugify(f.Name), "-", "_")
		if col == "cf_" || seen[col] {
			continue
		}
		seen[col] = true
		sqlType := "TEXT"
		switch f.Type {
		case rawadmin.ACFNumber, rawadmin.ACFRange, rawadmin.ACFRating:
			sqlType = "REAL"
		case rawadmin.ACFTrueFalse, rawadmin.ACFMoney:
			sqlType = "INTEGER"
		}
		cols = append(cols, fmt.Sprintf("%s %s", col, sqlType))
	}

	upSQL := fmt.Sprintf(
		"CREATE TABLE IF NOT EXISTS %s (%s); CREATE INDEX IF NOT EXISTS idx_%s_tenant_status ON %s (tenant_id, status, updated_at);",
		tableName, strings.Join(cols, ", "), tableName, tableName,
	)
	if strings.TrimSpace(version) == "" {
		version = "2026112901_" + tableSlug
	}
	spec := rawsql.SchemaMigrationSpec{
		Version: version,
		Name:    "ensure_dedicated_cpt_" + tableSlug,
		UpSQL:   upSQL,
	}
	rep := rawsql.EvaluatePreCutoverMigrationGate([]rawsql.SchemaMigrationSpec{spec}, applied)
	return spec, rep
}

// IndexBookingEntitiesIntoBM25 indexes published V12 Booking Services & Event Series into Okapi BM25F search.
func IndexBookingEntitiesIntoBM25(eng *search.Engine, panel *rawadmin.Panel, tenantID string) {
	if eng == nil || panel == nil {
		return
	}
	ctx := context.Background()
	for _, svc := range panel.ListBookingServices(tenantID) {
		if !svc.Active {
			continue
		}
		_ = eng.Index(ctx, search.Document{
			ID: "booking_svc:" + svc.ID,
			Fields: map[string]string{
				"title":   svc.Title,
				"summary": svc.Category,
				"body":    svc.Description,
			},
			Stored: map[string]any{
				"kind":  "booking_service",
				"title": svc.Title,
				"url":   fmt.Sprintf("%s/booking/services", panel.Prefix()),
			},
		})
	}
	for _, ev := range panel.ListBookingEvents(tenantID) {
		if ev.Status != "published" {
			continue
		}
		_ = eng.Index(ctx, search.Document{
			ID: "booking_evt:" + ev.ID,
			Fields: map[string]string{
				"title":   ev.Title,
				"summary": ev.Summary,
				"body":    rawadmin.DescribeBookingRRULE(ev.Recurrence.RRULE, ev.Recurrence.ExDates) + " " + ev.Description,
			},
			Stored: map[string]any{
				"kind":  "booking_event",
				"title": ev.Title,
				"url":   "/events/" + ev.Slug,
			},
		})
	}
}
