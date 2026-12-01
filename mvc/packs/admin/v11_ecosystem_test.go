package admin_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func TestV11DynamicGraphQLDataLoaderHybridSearchMCPAndDDLGate(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_NAME", "V11EcosystemPackTest")
	cfg.Set("APP_SECRET", "v11-pack-ecosystem-secret-key-2026-ok")
	cfg.Set("DATA_DIR", t.TempDir())

	pack := adminpack.New(adminpack.Options{
		BrandTitle:           "V11 Ecosystem Studio",
		Prefix:               "/admin",
		AllowUnauthenticated: false,
	})
	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	adminPr := &rawadmin.Principal{ID: "u_admin", Name: "Ada Admin", Roles: []string{"administrator"}, IsSuperAdmin: true}
	contribPr := &rawadmin.Principal{ID: "u_contrib", Name: "Cal Contrib", Roles: []string{"contributor"}}

	// 1. Register CPTs (Vendor & Solution) with Dedicated SQLite Flat Table + Flexible Content Union + Pivot Relationships
	vendorCPT, err := pack.Panel.SaveDynamicContentType(ctx, adminPr, rawadmin.ContentTypeSpec{
		Slug:           "vendor",
		Title:          "Vendors",
		SingularTitle:  "Vendor",
		HasArchive:     true,
		ArchiveSlug:    "vendors",
		SupportsBlocks: true,
	})
	if err != nil {
		t.Fatalf("SaveDynamicContentType(vendor): %v", err)
	}
	solCPT, err := pack.Panel.SaveDynamicContentType(ctx, adminPr, rawadmin.ContentTypeSpec{
		Slug:           "solution",
		Title:          "Solutions",
		SingularTitle:  "Solution",
		HasArchive:     true,
		ArchiveSlug:    "solutions",
		DedicatedTable: true,
		SupportsBlocks: true,
	})
	if err != nil {
		t.Fatalf("SaveDynamicContentType(solution): %v", err)
	}

	fgSpec, err := pack.Panel.SaveFieldGroup(ctx, adminPr, rawadmin.FieldGroupSpec{
		Slug:   "solution-architecture-fields",
		Title:  "Solution Architecture Fields",
		Active: true,
		LocationGroups: [][]rawadmin.ACFLocationRule{
			{{Param: "post_type", Operator: "==", Value: "solution"}},
		},
		Fields: []rawadmin.ACFFieldSpec{
			{Name: "codename", Label: "Codename", Type: rawadmin.ACFText, Searchable: true, SearchWeight: 3.0, Filterable: true},
			{Name: "annual_price", Label: "Annual Price", Type: rawadmin.ACFMoney, CurrencyDefault: "USD"},
			{Name: "internal_margin", Label: "Internal Margin", Type: rawadmin.ACFNumber, ViewRoles: []string{"administrator"}, EditRoles: []string{"administrator"}},
			{
				Name:  "sections",
				Label: "Landing Sections",
				Type:  rawadmin.ACFFlexibleContent,
				Layouts: []rawadmin.ACFFlexibleLayout{
					{
						Name:  "hero_banner",
						Label: "Hero Banner",
						SubFields: []rawadmin.ACFFieldSpec{
							{Name: "headline", Label: "Headline", Type: rawadmin.ACFText},
						},
					},
					{
						Name:  "stat_callout",
						Label: "Stat Callout",
						SubFields: []rawadmin.ACFFieldSpec{
							{Name: "metric_value", Label: "Metric Value", Type: rawadmin.ACFText},
						},
					},
				},
			},
			{
				Name:            "partner_vendors",
				Label:           "Partner Vendors",
				Type:            rawadmin.ACFRelationship,
				TargetPostTypes: []string{"vendor"},
				PivotSubFields: []rawadmin.ACFFieldSpec{
					{Name: "tier_role", Label: "Tier Role", Type: rawadmin.ACFText},
				},
			},
		},
	}, "V11 GraphQL + Search + SQL DDL test")
	if err != nil {
		t.Fatalf("SaveFieldGroup: %v", err)
	}
	_ = vendorCPT

	// 2. Verify Zero-Downtime SQL DDL Safety Gate (primitives/sql) + Dedicated CPT Flat Table Creation
	migSpec, gateRep := adminpack.EvaluateDedicatedCPTTableMigrationGate("2026112901_solution", solCPT, fgSpec.Fields, nil)
	if !gateRep.Ready || gateRep.BlockingHazards != 0 || !strings.Contains(migSpec.UpSQL, "CREATE TABLE IF NOT EXISTS admin_cpt_solution") {
		t.Fatalf("expected clean zero-downtime DDL gate, got ready=%v hazards=%+v sql=%s", gateRep.Ready, gateRep.Hazards, migSpec.UpSQL)
	}
	if ddlStmts, err := pack.SQLCMSBackend.EnsureDedicatedContentTypeTable(ctx, solCPT, []rawadmin.FieldGroupSpec{fgSpec}); err != nil || len(ddlStmts) == 0 {
		t.Fatalf("EnsureDedicatedContentTypeTable: err=%v stmts=%v", err, ddlStmts)
	}

	// 3. Seed 5 Vendors and 12 Solutions referencing them; verify DataLoader coalesces all Vendor loads into 1 batch!
	vendorIDs := make([]string, 0, 5)
	for i := 1; i <= 5; i++ {
		v, err := pack.Panel.SaveContent(ctx, adminPr, "vendor", "", rawadmin.ContentInput{
			Title:  fmt.Sprintf("Partner Vendor %d", i),
			Status: rawadmin.StatusPublished,
		})
		if err != nil {
			t.Fatalf("SaveContent(vendor %d): %v", i, err)
		}
		vendorIDs = append(vendorIDs, v.ID)
	}

	codenames := []string{
		"AURORA-01", "BOREALIS-02", "CHRONOS-03", "HYPERION-04",
		"ECLIPSE-05", "FALCON-06", "ZEPHYR-QUANTUM-07", "ICARUS-08",
		"JUPITER-09", "KRONOS-10", "LYRA-11", "MERCURY-12",
	}
	for i := 1; i <= 12; i++ {
		vA := vendorIDs[(i-1)%len(vendorIDs)]
		vB := vendorIDs[i%len(vendorIDs)]
		sol, err := pack.Panel.SaveContent(ctx, adminPr, "solution", "", rawadmin.ContentInput{
			Title:   fmt.Sprintf("Mesh Fabric Solution %02d", i),
			Excerpt: "Deterministic zero-dependency service mesh control plane.",
			Status:  rawadmin.StatusPublished,
			Fields: map[string]any{
				"codename":        codenames[i-1],
				"annual_price":    fmt.Sprintf("%d00.00", i),
				"internal_margin": 0.78,
				"sections": []map[string]any{
					{"acf_fc_layout": "hero_banner", "headline": fmt.Sprintf("Hero %02d", i)},
					{"acf_fc_layout": "stat_callout", "metric_value": "99.999%"},
				},
				"partner_vendors": []string{vA, vB},
				"partner_vendors_pivots": map[string]map[string]any{
					vA: {"tier_role": "primary-integrator"},
					vB: {"tier_role": "hardware-oem"},
				},
			},
		})
		if err != nil {
			t.Fatalf("SaveContent(solution %d): %v", i, err)
		}
		if err := pack.IndexContentForSearch(ctx, sol); err != nil {
			t.Fatalf("IndexContentForSearch: %v", err)
		}
	}

	// Verify dedicated flat table `admin_cpt_solution` was populated synchronously in SQLite!
	var flatRowCount int
	if err := pack.SQLiteDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_cpt_solution`).Scan(&flatRowCount); err != nil || flatRowCount != 12 {
		t.Fatalf("expected 12 rows in admin_cpt_solution, err=%v count=%d", err, flatRowCount)
	}

	// 4. Execute Dynamic GraphQL Query (Relay Connection + Flexible Content Union + Pivot Edges + DataLoader N+1 Check + ViewRoles Redaction)
	pack.GraphQLBridge.ResetLoaderStats()
	gqlQuery := `
		query ListSolutions {
			solutions(first: 12, facetFields: ["codename"]) {
				pageInfo {
					total
					hasNextPage
					queryStrategy
				}
				facets {
					field
					buckets { value count }
				}
				edges {
					cursor
					node {
						id
						title
						codename
						internal_margin
						annual_price { amountMinor currency formatted }
						sections {
							... on SolutionSectionsHeroBannerLayout {
								acf_fc_layout
								headline
							}
							... on SolutionSectionsStatCalloutLayout {
								acf_fc_layout
								metric_value
							}
						}
						partner_vendors {
							id
							title
						}
						partner_vendorsEdges {
							order
							pivot { tier_role }
						}
					}
				}
			}
		}
	`
	// Anonymous execution: `internal_margin` (ViewRoles=["administrator"]) must be redacted to nil,
	// while all 12 solutions' `partner_vendors` resolve in a SINGLE DataLoader batch (`ContentBatchCalls == 1`)!
	anonResp := pack.GraphQLBridge.Execute(ctx, nil, graphql.Request{Query: gqlQuery})
	if anonResp.HasErrors() {
		t.Fatalf("unexpected GraphQL errors: %+v", anonResp.Errors)
	}
	stats := pack.GraphQLBridge.LoaderStats()
	if stats.ContentBatchCalls != 1 {
		t.Fatalf("expected DataLoader ContentBatchCalls == 1 across 12 nodes (zero N+1), got %+v", stats)
	}
	if stats.ContentKeysLoaded != 5 {
		t.Fatalf("expected exactly 5 deduplicated vendor IDs loaded in single batch, got %+v", stats)
	}

	rawJSON, _ := json.Marshal(anonResp.Data)
	strJSON := string(rawJSON)
	if !strings.Contains(strJSON, `"queryStrategy":"sql_indexed"`) {
		t.Fatalf("expected sql_indexed strategy in GraphQL response: %s", strJSON)
	}
	if !strings.Contains(strJSON, `"Hero 01"`) || !strings.Contains(strJSON, `"99.999%"`) || !strings.Contains(strJSON, `"primary-integrator"`) {
		t.Fatalf("expected Flexible Content Union & Pivot Edge fields in GraphQL response: %s", strJSON)
	}
	if strings.Contains(strJSON, `0.78`) {
		t.Fatalf("SECURITY FAILURE: ViewRoles-restricted internal_margin leaked to anonymous GraphQL caller: %s", strJSON)
	}

	// Admin execution sees `internal_margin: 0.78`!
	adminResp := pack.GraphQLBridge.Execute(ctx, adminPr, graphql.Request{Query: gqlQuery})
	if adminResp.HasErrors() {
		t.Fatalf("admin GraphQL errors: %+v", adminResp.Errors)
	}
	adminBytes, _ := json.Marshal(adminResp.Data)
	if !strings.Contains(string(adminBytes), `0.78`) {
		t.Fatalf("expected administrator to see internal_margin 0.78, got: %s", string(adminBytes))
	}

	// 5. Negative GraphQL Security: Query Depth Violation & Unauthenticated/Unauthorized Mutations!
	deepQuery := `{ solutions(first: 1) { nodes { partner_vendors { id } } } }`
	tightBridge := adminpack.NewAdminGraphQLBridge(adminpack.AdminGraphQLBridgeOptions{
		Panel: pack.Panel,
		SecurityPolicy: graphql.QuerySecurityPolicy{
			MaxDepth:      2,
			MaxComplexity: 100,
		},
	})
	deepResp := tightBridge.Execute(ctx, adminPr, graphql.Request{Query: deepQuery})
	if !deepResp.HasErrors() || !strings.Contains(deepResp.Errors[0].Message, "exceeds MaxDepth") {
		t.Fatalf("expected MaxDepth security rejection, got %+v", deepResp.Errors)
	}

	unauthMut := pack.GraphQLBridge.Execute(ctx, nil, graphql.Request{
		Query: `mutation { deleteContent(type: "solution", id: "fake") }`,
	})
	if !unauthMut.HasErrors() {
		t.Fatalf("expected unauthenticated GraphQL mutation to fail")
	}
	forbidMut := pack.GraphQLBridge.Execute(ctx, contribPr, graphql.Request{
		Query: `mutation { saveOptions(page: "general", values: {}) }`,
	})
	if !forbidMut.HasErrors() {
		t.Fatalf("expected contributor saveOptions GraphQL mutation to be forbidden")
	}

	// 6. Hybrid BM25F (SearchWeight=3.0 on `codename`) + HNSW Vector RRF Search
	hybridHits, err := pack.HybridSearchContent(ctx, "", "ZEPHYR-QUANTUM-07 mesh control", []search.TermFilter{
		{Field: "type", Values: []string{"solution"}},
	}, nil, 5)
	if err != nil || len(hybridHits) == 0 {
		t.Fatalf("HybridSearchContent: err=%v hits=%+v", err, hybridHits)
	}
	if !strings.Contains(hybridHits[0].Title, "07") {
		t.Fatalf("expected weighted custom field codename HYPERION-07 to rank #1 in hybrid RRF search, got %+v", hybridHits[0])
	}

	// 7. V11 Schema-Aware MCP Tools over Streamable HTTP (`admin.schema.inspect`, `admin.cms.query`, `admin.cms.suggest_fields`)
	ts := httptest.NewServer(app)
	defer ts.Close()

	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_packs/admin/mcp", mcp.HTTPClientConfig{
		HTTPClient: ts.Client(),
	})
	if err != nil {
		t.Fatalf("mcp.DialHTTP: %v", err)
	}
	defer func() { _ = mcpCli.Close() }()

	mcpInspect, err := mcp.CallTypedTool[map[string]any](ctx, mcpCli, "admin.schema.inspect", map[string]any{"content_type": "solution"})
	if err != nil || mcpInspect["schema_graph"] == nil {
		t.Fatalf("MCP admin.schema.inspect failed: err=%v res=%+v", err, mcpInspect)
	}
	mcpQuery, err := mcp.CallTypedTool[map[string]any](ctx, mcpCli, "admin.cms.query", map[string]any{
		"content_type": "solution",
		"meta_field":   "codename",
		"meta_value":   "HYPERION-04",
	})
	rawMCPQuery, _ := json.Marshal(mcpQuery)
	if err != nil || !strings.Contains(string(rawMCPQuery), "Mesh Fabric Solution 04") {
		t.Fatalf("MCP admin.cms.query failed: err=%v res=%s", err, string(rawMCPQuery))
	}
	mcpSuggest, err := mcp.CallTypedTool[map[string]any](ctx, mcpCli, "admin.cms.suggest_fields", map[string]any{
		"content_type":     "solution",
		"title":            "Quantum Relay Gateway",
		"candidate_fields": map[string]any{"codename": "QRELAY-01", "annual_price": "250.00"},
	})
	if err != nil || mcpSuggest["valid"] != true {
		t.Fatalf("MCP admin.cms.suggest_fields failed: err=%v res=%+v", err, mcpSuggest)
	}
}

// BenchmarkContentQueryIndexedVsScan measures SQLite B-tree indexed pushdown (MetaQuery + TaxQuery + RelQuery)
// vs. naive JSON full-table scan (`ForceNaiveScan: true`) across 5,000 realistic Custom Post Type records.
func BenchmarkContentQueryIndexedVsScan(b *testing.B) {
	ctx := context.Background()
	tmpDir := b.TempDir()
	sqDB, err := sqlite.Open(filepath.Join(tmpDir, "bench_v11.sqlite"))
	if err != nil {
		b.Fatalf("sqlite.Open: %v", err)
	}
	defer sqDB.Close()

	sqlCMS, err := rawadmin.NewSQLCMSBackend(ctx, sqDB, rawadmin.SQLDialectQuestion)
	if err != nil {
		b.Fatalf("NewSQLCMSBackend: %v", err)
	}

	// Build 5,001 realistic records + schemas + terms + relationship edges in a single CMSState and flush in 1 SQLite transaction.
	seedState, err := rawadmin.NewCMSState("")
	if err != nil {
		b.Fatalf("NewCMSState: %v", err)
	}
	seedState.DynamicTaxonomies["region"] = rawadmin.TaxonomySpec{
		Slug:          "region",
		Title:         "Regions",
		SingularTitle: "Region",
		ObjectTypes:   []string{"deployment"},
		Dynamic:       true,
	}
	seedState.DynamicContentTypes["deployment"] = rawadmin.ContentTypeSpec{
		Slug:          "deployment",
		Title:         "Deployments",
		SingularTitle: "Deployment",
		Dynamic:       true,
	}
	seedState.FieldGroups["deployment-telemetry"] = rawadmin.FieldGroupSpec{
		Slug:           "deployment-telemetry",
		Title:          "Deployment Telemetry",
		Active:         true,
		LocationGroups: [][]rawadmin.ACFLocationRule{{{Param: "post_type", Operator: "==", Value: "deployment"}}},
		Fields: []rawadmin.ACFFieldSpec{
			{Name: "tier", Label: "Tier", Type: rawadmin.ACFSelect, Indexed: true, Choices: []rawadmin.FieldOption{{Value: "sovereign", Label: "Sovereign"}, {Value: "standard", Label: "Standard"}}},
			{Name: "throughput_rps", Label: "Throughput RPS", Type: rawadmin.ACFNumber, Indexed: true},
			{Name: "upstream_dep", Label: "Upstream Deployment", Type: rawadmin.ACFRelationship, TargetPostTypes: []string{"deployment"}},
		},
	}

	regions := make([]rawadmin.Term, 0, 5)
	for idx, rSlug := range []string{"us-east", "us-west", "eu-central", "ap-south", "sa-east"} {
		tm := rawadmin.Term{
			ID:       fmt.Sprintf("trm_reg_%d", idx+1),
			Taxonomy: "region",
			Name:     strings.ToUpper(rSlug),
			Slug:     rSlug,
		}
		seedState.Terms[tm.ID] = tm
		regions = append(regions, tm)
	}

	anchor := rawadmin.ContentItem{
		ID:     "cnt_anchor",
		Type:   "deployment",
		Slug:   "anchor-core-cluster",
		Title:  "Anchor Core Cluster",
		Status: rawadmin.StatusPublished,
		Fields: map[string]any{"tier": "sovereign", "throughput_rps": float64(100000)},
	}
	seedState.Content[anchor.ID] = anchor

	const totalRecords = 5000
	for i := 0; i < totalRecords; i++ {
		id := fmt.Sprintf("cnt_dep_%04d", i)
		tier := "standard"
		var rels []string
		if i%25 == 0 {
			tier = "sovereign"
			rels = []string{anchor.ID}
			edgeKey := fmt.Sprintf("deployment|%s|upstream_dep|deployment|%s", id, anchor.ID)
			seedState.RelationshipEdges[edgeKey] = rawadmin.RelationshipEdgeRecord{
				SourceType: "deployment",
				SourceID:   id,
				FieldName:  "upstream_dep",
				TargetType: "deployment",
				TargetID:   anchor.ID,
				Order:      0,
			}
		}
		reg := regions[i%len(regions)]
		seedState.Content[id] = rawadmin.ContentItem{
			ID:      id,
			Type:    "deployment",
			Slug:    fmt.Sprintf("edge-deployment-node-%04d", i),
			Title:   fmt.Sprintf("Edge Deployment Node %04d", i),
			Excerpt: "Production edge node telemetry and topology metadata record for benchmark verification.",
			Status:  rawadmin.StatusPublished,
			TermIDs: []string{reg.ID},
			Fields: map[string]any{
				"tier":           tier,
				"throughput_rps": float64((i % 500) * 100),
				"upstream_dep":   rels,
			},
		}
	}

	if err := sqlCMS.PersistCMSState(ctx, seedState); err != nil {
		b.Fatalf("PersistCMSState(5000): %v", err)
	}

	panel, err := rawadmin.New(rawadmin.Config{
		BrandTitle:           "SQLite Bench",
		Prefix:               "/admin",
		CMSBackend:           sqlCMS,
		AllowUnauthenticated: true,
	})
	if err != nil {
		b.Fatalf("rawadmin.New: %v", err)
	}
	op := &rawadmin.Principal{ID: "bench", IsSuperAdmin: true}

	targetRegion := regions[0].ID // matches 1/5th; combined with tier=="sovereign" (1/25th) & rps >= 25000 -> ~20 records out of 5,001!
	baseQuery := rawadmin.ContentQuery{
		ContentTypes: []string{"deployment"},
		Statuses:     []rawadmin.ContentStatus{rawadmin.StatusPublished},
		MetaQuery: &rawadmin.MetaQueryGroup{
			Relation: "AND",
			Clauses: []rawadmin.MetaClause{
				{Field: "tier", Operator: "=", Value: "sovereign"},
				{Field: "throughput_rps", Operator: ">=", Value: 25000, Type: "number"},
			},
		},
		TaxQuery: &rawadmin.TaxQueryGroup{
			Clauses: []rawadmin.TaxClause{{Taxonomy: "region", Field: "id", Terms: []string{targetRegion}, Operator: "IN"}},
		},
		RelQuery: []rawadmin.RelClause{
			{Field: "upstream_dep", TargetIDs: []string{anchor.ID}},
		},
		Sort:    []rawadmin.ContentSortSpec{{Field: "throughput_rps", Desc: true, Numeric: true}},
		PerPage: 25,
	}

	// Sanity check exact result parity between Indexed SQLite Pushdown and Naive Scan before timing!
	idxCheck, err := panel.ExecuteContentQuery(ctx, op, baseQuery)
	if err != nil || idxCheck.QueryStrategy != "sql_indexed" || idxCheck.Total == 0 {
		b.Fatalf("expected sql_indexed strategy with >0 matches, err=%v strategy=%q total=%d", err, idxCheck.QueryStrategy, idxCheck.Total)
	}
	scanQuery := baseQuery
	scanQuery.ForceNaiveScan = true
	scanCheck, err := panel.ExecuteContentQuery(ctx, op, scanQuery)
	if err != nil || scanCheck.Total != idxCheck.Total {
		b.Fatalf("parity mismatch: indexed total=%d vs scan total=%d (err=%v)", idxCheck.Total, scanCheck.Total, err)
	}

	b.Run("SQLiteIndexedPushdown_5000", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			res, qErr := panel.ExecuteContentQuery(ctx, op, baseQuery)
			if qErr != nil || res.Total != idxCheck.Total {
				b.Fatalf("indexed query failed: %v", qErr)
			}
		}
	})

	b.Run("SQLiteNaiveFullScan_5000", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			res, qErr := panel.ExecuteContentQuery(ctx, op, scanQuery)
			if qErr != nil || res.Total != scanCheck.Total {
				b.Fatalf("scan query failed: %v", qErr)
			}
		}
	})
}
