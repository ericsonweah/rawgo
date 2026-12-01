package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestV7EnterpriseCPTAndACFProSuiteEndToEnd(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	acfJSONDir := filepath.Join(dataDir, "acf-local-json")

	newTestPanel := func() *Panel {
		t.Helper()
		p, err := New(Config{
			BrandTitle: "Enterprise Studio",
			Prefix:     "/admin",
			DataDir:    dataDir,
			ACFJSONDir: acfJSONDir,
			CSRFSecret: []byte("v7-cpt-acf-test-secret-key-2026-ok"),
			Authenticator: AuthenticatorFunc(func(r *http.Request) (*Principal, error) {
				switch r.Header.Get("X-Test-Role") {
				case "editor":
					return &Principal{ID: "u_editor", Name: "Eli Editor", Roles: []string{"editor"}}, nil
				case "author":
					return &Principal{ID: "u_author", Name: "Ava Author", Roles: []string{"author"}}, nil
				default:
					return &Principal{ID: "u_admin", Name: "Ada Admin", Roles: []string{"administrator"}, IsSuperAdmin: true}, nil
				}
			}),
		})
		if err != nil {
			t.Fatalf("admin.New: %v", err)
		}
		return p
	}

	panel := newTestPanel()
	adminPr := &Principal{ID: "u_admin", Name: "Ada Admin", Roles: []string{"administrator"}, IsSuperAdmin: true}
	editorPr := &Principal{ID: "u_editor", Name: "Eli Editor", Roles: []string{"editor"}}

	// 1. Dynamic Taxonomy + Two Dynamic CPTs ("customer" and "case-study")
	tx, err := panel.SaveDynamicTaxonomy(ctx, adminPr, TaxonomySpec{
		Slug:            "industry",
		Title:           "Industries",
		SingularTitle:   "Industry",
		Hierarchical:    true,
		ObjectTypes:     []string{"customer", "case-study"},
		RewriteSlug:     "industry",
		ShowAdminColumn: true,
	})
	if err != nil || tx.Slug != "industry" {
		t.Fatalf("SaveDynamicTaxonomy: err=%v tx=%+v", err, tx)
	}

	if _, err := panel.SaveDynamicContentType(ctx, adminPr, ContentTypeSpec{
		Slug:           "customer",
		Title:          "Customers",
		SingularTitle:  "Customer",
		MenuIcon:       "database",
		HasArchive:     true,
		ArchiveSlug:    "customers",
		RewriteSlug:    "customers",
		SupportsBlocks: true,
	}); err != nil {
		t.Fatalf("SaveDynamicContentType(customer): %v", err)
	}
	if _, err := panel.SaveDynamicContentType(ctx, adminPr, ContentTypeSpec{
		Slug:           "case-study",
		Title:          "Case Studies",
		SingularTitle:  "Case Study",
		MenuIcon:       "portfolio",
		HasArchive:     true,
		ArchiveSlug:    "case-studies",
		RewriteSlug:    "case-studies",
		SupportsBlocks: true,
	}); err != nil {
		t.Fatalf("SaveDynamicContentType(case-study): %v", err)
	}

	// 2. Reusable Base Field Group (for ACFClone) + Customer Field Group (with Field-Level RBAC) + Case Study Field Group
	if _, err := panel.SaveFieldGroup(ctx, adminPr, FieldGroupSpec{
		Slug:   "shared-seo-snippet",
		Title:  "Shared SEO Snippet",
		Active: false, // Inactive standalone, composed via ACFClone
		Fields: []ACFFieldSpec{
			{Name: "og_badge", Label: "OpenGraph Badge", Type: ACFText, DefaultValue: "Verified"},
		},
	}, "v1"); err != nil {
		t.Fatalf("SaveFieldGroup(shared-seo-snippet): %v", err)
	}

	if _, err := panel.SaveFieldGroup(ctx, adminPr, FieldGroupSpec{
		Slug:   "customer-fields",
		Title:  "Customer Account Fields",
		Active: true,
		LocationGroups: [][]ACFLocationRule{
			{{Param: "post_type", Operator: "==", Value: "customer"}},
		},
		Fields: []ACFFieldSpec{
			{
				Name:            "tier",
				Label:           "Tier",
				Type:            ACFSelect,
				Required:        true,
				ShowInListTable: true,
				Sortable:        true,
				Filterable:      true,
				QuickEditable:   true,
				BulkEditable:    true,
				Choices: []FieldOption{
					{Value: "sovereign", Label: "Sovereign"},
					{Value: "growth", Label: "Growth"},
				},
			},
			{
				Name:      "arr_usd",
				Label:     "Confidential ARR",
				Type:      ACFNumber,
				ViewRoles: []string{"administrator"},
				EditRoles: []string{"administrator"},
			},
			{
				Name:                     "featured_case_studies",
				Label:                    "Featured Case Studies",
				Type:                     ACFRelationship,
				TargetPostTypes:          []string{"case-study"},
				BidirectionalTargetField: "related_customers",
			},
		},
	}, "v1"); err != nil {
		t.Fatalf("SaveFieldGroup(customer-fields): %v", err)
	}

	csFG, err := panel.SaveFieldGroup(ctx, adminPr, FieldGroupSpec{
		Slug:   "case-study-fields",
		Title:  "Case Study Dossier",
		Active: true,
		LocationGroups: [][]ACFLocationRule{
			{{Param: "post_type", Operator: "==", Value: "case-study"}},
		},
		Fields: []ACFFieldSpec{
			{Name: "seo_clone", Label: "SEO", Type: ACFClone, CloneTargets: []string{"shared-seo-snippet"}},
			{Name: "has_sla", Label: "Has SLA", Type: ACFTrueFalse},
			{
				Name:     "sla_target",
				Label:    "SLA Target",
				Type:     ACFText,
				Required: true,
				ConditionalGroups: [][]ACFConditionRule{
					{{Field: "has_sla", Operator: "==", Value: "1"}},
				},
			},
			{
				Name:               "metrics",
				Label:              "Impact Metrics",
				Type:               ACFRepeater,
				MinRows:            1,
				MaxRows:            3,
				PublicThemeBinding: true,
				SubFields: []ACFFieldSpec{
					{Name: "metric", Label: "Metric", Type: ACFText, Required: true},
					{Name: "delta", Label: "Delta", Type: ACFText, Required: true},
				},
			},
			{
				Name:               "sections",
				Label:              "Flexible Sections",
				Type:               ACFFlexibleContent,
				PublicThemeBinding: true,
				Layouts: []ACFFlexibleLayout{
					{
						Name:  "quote_box",
						Label: "Quote Box",
						Max:   2,
						SubFields: []ACFFieldSpec{
							{Name: "quote", Label: "Quote", Type: ACFTextarea, Required: true},
						},
					},
				},
			},
			{
				Name:               "cta",
				Label:              "CTA Link",
				Type:               ACFLink,
				PublicThemeBinding: true,
			},
			{
				Name:                     "related_customers",
				Label:                    "Related Customers",
				Type:                     ACFRelationship,
				TargetPostTypes:          []string{"customer"},
				BidirectionalTargetField: "featured_case_studies",
				PublicThemeBinding:       true,
			},
		},
	}, "v1")
	if err != nil || csFG.Version != 1 {
		t.Fatalf("SaveFieldGroup(case-study-fields): err=%v fg=%+v", err, csFG)
	}

	// Register an ACF Block Field Group -> automatically registers custom block "acf_callout_stat"
	if _, err := panel.SaveFieldGroup(ctx, adminPr, FieldGroupSpec{
		Slug:   "block-callout-stat",
		Title:  "Stat Spotlight Block",
		Active: true,
		LocationGroups: [][]ACFLocationRule{
			{{Param: "block", Operator: "==", Value: "acf/callout-stat"}},
		},
		Fields: []ACFFieldSpec{
			{Name: "kpi", Label: "KPI Value", Type: ACFText},
		},
	}, "v1"); err != nil {
		t.Fatalf("SaveFieldGroup(block): %v", err)
	}
	if !slices.Contains(panel.CustomBlockTypes(), "acf_callout_stat") {
		t.Fatalf("expected ACF block FieldGroup to auto-register custom block acf_callout_stat, got %v", panel.CustomBlockTypes())
	}

	// 3. Field-Level RBAC: Admin saves confidential arr_usd=350000; Editor cannot view it in MatchFieldGroups OR overwrite it!
	custA, err := panel.SaveContent(ctx, adminPr, "customer", "", ContentInput{
		Title:  "Apex Financial",
		Status: StatusPublished,
		Fields: map[string]any{
			"tier":    "sovereign",
			"arr_usd": 350000,
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(customer A): %v", err)
	}
	editorMatched := panel.MatchFieldGroups(FieldGroupMatchContext{PostType: "customer", Principal: editorPr})
	for _, fg := range editorMatched {
		for _, f := range fg.Fields {
			if f.Name == "arr_usd" {
				t.Fatalf("expected ViewRoles=[administrator] to hide arr_usd from editor")
			}
		}
	}
	// Editor attempts to forge arr_usd=1 while updating tier -> arr_usd must remain 350000!
	custAfterEditor, err := panel.SaveContent(ctx, editorPr, "customer", custA.ID, ContentInput{
		Title:  "Apex Financial Holdings",
		Status: StatusPublished,
		Fields: map[string]any{
			"tier":    "growth",
			"arr_usd": 1,
		},
	})
	if err != nil {
		t.Fatalf("Editor SaveContent(customer A): %v", err)
	}
	if custAfterEditor.Fields["arr_usd"] != float64(350000) || custAfterEditor.Fields["tier"] != "growth" {
		t.Fatalf("expected EditRoles guard to preserve arr_usd=350000 while updating tier=growth, got %+v", custAfterEditor.Fields)
	}

	// 4. Conditional Logic + Repeater + Flexible Content + Unsafe Link Rejection + Bidirectional Relationship Sync
	// 4a. When has_sla == true and sla_target is missing -> ValidationError on sla_target!
	_, err = panel.SaveContent(ctx, adminPr, "case-study", "", ContentInput{
		Title: "Missing Conditional Field",
		Fields: map[string]any{
			"has_sla": true,
			"metrics": []map[string]any{{"metric": "Latency", "delta": "-50%"}},
		},
	})
	var verr *ValidationError
	if !errors.As(err, &verr) || len(verr.Errors["sla_target"]) == 0 {
		t.Fatalf("expected ValidationError on sla_target when has_sla=true, got %v", err)
	}

	// 4b. Unsafe javascript: link rejected
	_, err = panel.SaveContent(ctx, adminPr, "case-study", "", ContentInput{
		Title: "Unsafe CTA Link",
		Fields: map[string]any{
			"has_sla": false,
			"metrics": []map[string]any{{"metric": "Latency", "delta": "-50%"}},
			"cta":     map[string]any{"url": "javascript:alert(1)", "title": "Bad"},
		},
	})
	if !errors.As(err, &verr) || len(verr.Errors["cta"]) == 0 {
		t.Fatalf("expected ValidationError on unsafe javascript: ACFLink, got %v", err)
	}

	// 4c. Valid Case Study with has_sla=false (skips Required on sla_target!), cloned default og_badge, Repeater, Flexible Content & Bidirectional link to custA!
	cs1, err := panel.SaveContent(ctx, adminPr, "case-study", "", ContentInput{
		Title:  "Apex Sub-Millisecond Clearing",
		Slug:   "apex-clearing",
		Status: StatusPublished,
		Blocks: []ContentBlock{
			{Type: "acf_callout_stat", Text: "Production Telemetry", Attrs: map[string]string{"kpi": "0.65ms P99"}},
		},
		Fields: map[string]any{
			"has_sla": false,
			"metrics": []map[string]any{
				{"metric": "P99 Latency", "delta": "-64%"},
				{"metric": "Binary Size", "delta": "14MB"},
			},
			"sections": []map[string]any{
				{"acf_fc_layout": "quote_box", "quote": "Zero supply-chain churn."},
			},
			"cta":               map[string]any{"url": "/contact", "title": "Contact Engineering", "target": "_self"},
			"related_customers": []string{custA.ID},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(case-study): %v", err)
	}
	if cs1.Fields["og_badge"] != "Verified" {
		t.Fatalf("expected cloned field default og_badge='Verified', got %+v", cs1.Fields)
	}
	// Check inverse relationship on custA!
	reloadedCust, _, err := panel.GetContent("", "customer", custA.ID)
	if err != nil || !slices.Contains(decodeStringSlice(reloadedCust.Fields["featured_case_studies"]), cs1.ID) {
		t.Fatalf("expected bidirectional sync to populate featured_case_studies=[%s] on customer, got %+v", cs1.ID, reloadedCust.Fields)
	}

	// Unlink custA from cs1 -> inverse relationship automatically removed!
	if _, err := panel.SaveContent(ctx, adminPr, "case-study", cs1.ID, ContentInput{
		Title:  cs1.Title,
		Slug:   cs1.Slug,
		Status: StatusPublished,
		Fields: map[string]any{
			"has_sla":           false,
			"metrics":           cs1.Fields["metrics"],
			"related_customers": []string{},
		},
		ForceOverwrite: true,
	}); err != nil {
		t.Fatalf("SaveContent unlink: %v", err)
	}
	reloadedCust2, _, _ := panel.GetContent("", "customer", custA.ID)
	if len(decodeStringSlice(reloadedCust2.Fields["featured_case_studies"])) != 0 {
		t.Fatalf("expected bidirectional unlink to clear featured_case_studies on customer, got %+v", reloadedCust2.Fields)
	}
	// Re-link for public theme test
	_, _ = panel.SaveContent(ctx, adminPr, "case-study", cs1.ID, ContentInput{
		Title:          cs1.Title,
		Slug:           cs1.Slug,
		Status:         StatusPublished,
		Fields:         map[string]any{"has_sla": false, "metrics": cs1.Fields["metrics"], "sections": cs1.Fields["sections"], "cta": cs1.Fields["cta"], "related_customers": []string{custA.ID}},
		ForceOverwrite: true,
	})

	// 5. Options Page Registration, Save & Persistence Reload
	if _, err := panel.SaveOptionsPage(ctx, adminPr, OptionsPageSpec{
		Slug:      "site-banner",
		PageTitle: "Global Site Banner",
	}); err != nil {
		t.Fatalf("SaveOptionsPage: %v", err)
	}
	if _, err := panel.SaveFieldGroup(ctx, adminPr, FieldGroupSpec{
		Slug:   "banner-fields",
		Title:  "Banner Fields",
		Active: true,
		LocationGroups: [][]ACFLocationRule{
			{{Param: "options_page", Operator: "==", Value: "site-banner"}},
		},
		Fields: []ACFFieldSpec{
			{Name: "headline", Label: "Banner Headline", Type: ACFText, Required: true},
		},
	}, "v1"); err != nil {
		t.Fatalf("SaveFieldGroup(banner-fields): %v", err)
	}
	if _, err := panel.SaveOptionsValues(ctx, adminPr, "site-banner", map[string]any{"headline": "RawGo V7 Live"}); err != nil {
		t.Fatalf("SaveOptionsValues: %v", err)
	}

	// 6. Schema Revision Rollback, Local JSON Export/Inspect & Go Struct Codegen
	updatedFG, err := panel.SaveFieldGroup(ctx, adminPr, FieldGroupSpec{
		Slug:   "banner-fields",
		Title:  "Banner Fields v2",
		Active: true,
		LocationGroups: [][]ACFLocationRule{
			{{Param: "options_page", Operator: "==", Value: "site-banner"}},
		},
		Fields: []ACFFieldSpec{
			{Name: "headline", Label: "Banner Headline", Type: ACFText, Required: true},
			{Name: "cta_url", Label: "CTA URL", Type: ACFURL},
		},
	}, "Added cta_url")
	if err != nil || updatedFG.Version != 2 {
		t.Fatalf("expected v2 field group, got err=%v ver=%d", err, updatedFG.Version)
	}
	rolledBack, err := panel.RollbackFieldGroupRevision(ctx, adminPr, "banner-fields", 1)
	if err != nil || rolledBack.Version != 3 || len(rolledBack.Fields) != 1 {
		t.Fatalf("expected rollback to v1 as v3 with 1 field, got err=%v fg=%+v", err, rolledBack)
	}

	written, err := panel.SyncACFLocalJSON(ctx, adminPr, "", "export")
	if err != nil || written < 4 {
		t.Fatalf("SyncACFLocalJSON export: err=%v written=%d", err, written)
	}
	statuses, err := panel.InspectACFLocalJSON("", "")
	if err != nil || len(statuses) == 0 || statuses[0].Status != "synced" {
		t.Fatalf("InspectACFLocalJSON expected synced, got err=%v statuses=%+v", err, statuses)
	}

	goStructs := panel.GenerateACFGoStructs("domain", "", "case-study-fields")
	if !strings.Contains(goStructs, "type CaseStudyFields struct") ||
		!strings.Contains(goStructs, "Metrics []CaseStudyFieldsMetricsRow") {
		t.Fatalf("unexpected GenerateACFGoStructs output:\n%s", goStructs)
	}

	// 7. Reopen Panel from disk DataDir and verify Dynamic CPTs, Field Groups, Options Pages & Values hydrated!
	reopened := newTestPanel()
	if got := reopened.GetOptionsValues("", "site-banner")["headline"]; got != "RawGo V7 Live" {
		t.Fatalf("expected persisted OptionsValues after restart, got %v", got)
	}

	// 8. HTTP UI, Quick Edit ACF Field, REST API & Public Block Theme CPT Archive/Single Verification (Zero inline styles!)
	csrf := reopened.IssueCSRFToken(adminPr)
	qeForm := url.Values{
		"_csrf":       {csrf},
		"title":       {"Apex Financial Holdings"},
		"slug":        {"apex-financial-holdings"},
		"status":      {"published"},
		"qe_acf_tier": {"sovereign"},
	}
	qeReq := httptest.NewRequest(http.MethodPost, "/admin/cms/customer/"+custA.ID+"/quick-edit", strings.NewReader(qeForm.Encode()))
	qeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	qeRec := httptest.NewRecorder()
	reopened.ServeHTTP(qeRec, qeReq)
	if qeRec.Code != http.StatusSeeOther {
		t.Fatalf("Quick Edit ACF POST expected 303, got %d: %s", qeRec.Code, qeRec.Body.String())
	}
	afterQE, _, _ := reopened.GetContent("", "customer", custA.ID)
	if afterQE.Fields["tier"] != "sovereign" {
		t.Fatalf("expected Quick Edit to update ACF field tier='sovereign', got %+v", afterQE.Fields)
	}

	for _, adminURL := range []string{
		"/admin/acf/field-groups",
		"/admin/acf/field-groups/new",
		"/admin/acf/field-groups/case-study-fields",
		"/admin/acf/post-types",
		"/admin/acf/taxonomies",
		"/admin/acf/options-pages",
		"/admin/acf/tools",
		"/admin/options/site-banner",
		"/admin/cms/customer",
		"/admin/cms/case-study/" + cs1.ID,
	} {
		req := httptest.NewRequest(http.MethodGet, adminURL, nil)
		rec := httptest.NewRecorder()
		reopened.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", adminURL, rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, `style="`) || strings.Contains(body, `onclick="`) {
			t.Fatalf("strict CSP violation on %s: inline style or onclick attribute emitted", adminURL)
		}
	}

	apiFG := httptest.NewRecorder()
	reopened.ServeHTTP(apiFG, httptest.NewRequest(http.MethodGet, "/admin/api/acf/field-groups", nil))
	if apiFG.Code != http.StatusOK {
		t.Fatalf("GET /admin/api/acf/field-groups status=%d", apiFG.Code)
	}
	var fgResp map[string]any
	if err := json.Unmarshal(apiFG.Body.Bytes(), &fgResp); err != nil || fgResp["field_groups"] == nil {
		t.Fatalf("unexpected /admin/api/acf/field-groups JSON: %s", apiFG.Body.String())
	}

	pubSite := reopened.PublicSiteHandler(PublicSiteOptions{SiteURL: "https://studio.example"})
	archRec := httptest.NewRecorder()
	pubSite.ServeHTTP(archRec, httptest.NewRequest(http.MethodGet, "/case-studies", nil))
	if archRec.Code != http.StatusOK || !strings.Contains(archRec.Body.String(), "Apex Sub-Millisecond Clearing") {
		t.Fatalf("expected CPT public archive /case-studies 200, got %d: %s", archRec.Code, archRec.Body.String())
	}
	singleRec := httptest.NewRecorder()
	pubSite.ServeHTTP(singleRec, httptest.NewRequest(http.MethodGet, "/case-studies/apex-clearing", nil))
	if singleRec.Code != http.StatusOK ||
		!strings.Contains(singleRec.Body.String(), "P99 Latency") ||
		!strings.Contains(singleRec.Body.String(), "Zero supply-chain churn.") ||
		!strings.Contains(singleRec.Body.String(), "Apex Financial Holdings") {
		t.Fatalf("expected CPT public single /case-studies/apex-clearing to render Repeater, Flexible Content & Bidirectional Relationship bindings, got %d:\n%s", singleRec.Code, singleRec.Body.String())
	}
}
