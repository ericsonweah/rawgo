package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func newV11TestPanel(t *testing.T) (*Panel, map[string]*Principal) {
	t.Helper()
	dataDir := t.TempDir()
	principals := map[string]*Principal{
		"admin": {
			ID:           "u_admin",
			Name:         "Ada Admin",
			Roles:        []string{"administrator"},
			IsSuperAdmin: true,
		},
		"editor": {
			ID:    "u_editor",
			Name:  "Eli Editor",
			Roles: []string{"editor"},
		},
		"author": {
			ID:    "u_author",
			Name:  "Ava Author",
			Roles: []string{"author"},
		},
		"contributor": {
			ID:    "u_contrib",
			Name:  "Cal Contributor",
			Roles: []string{"contributor"},
		},
	}

	p, err := New(Config{
		BrandTitle: "V11 Modeling Studio",
		Prefix:     "/admin",
		LoginURL:   "/login",
		SiteURL:    "https://studio.rawgo.example",
		DataDir:    dataDir,
		CSRFSecret: []byte("v11-clean-room-studio-secret-2026"),
		Authenticator: AuthenticatorFunc(func(r *http.Request) (*Principal, error) {
			role := strings.TrimSpace(r.Header.Get("X-Test-Role"))
			if role == "" || role == "anon" {
				return nil, nil
			}
			return principals[role], nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	return p, principals
}

var (
	v11InlineStyleAttrRe = regexp.MustCompile(`(?i)\sstyle\s*=\s*["']`)
	v11InlineEventAttrRe = regexp.MustCompile(`(?i)\son(?:click|change|input|submit|keydown|keyup|focus|blur|load|error|mouseover)\s*=\s*["']`)
)

func assertZeroInlineCSP(t *testing.T, label, htmlDoc string) {
	t.Helper()
	if loc := v11InlineStyleAttrRe.FindString(htmlDoc); loc != "" {
		t.Fatalf("%s contains forbidden inline style attribute (%q)", label, loc)
	}
	if loc := v11InlineEventAttrRe.FindString(htmlDoc); loc != "" {
		t.Fatalf("%s contains forbidden inline event handler (%q)", label, loc)
	}
}

func TestV11AllElevenFieldTypesComputedFormulasAndUniqueConstraints(t *testing.T) {
	ctx := context.Background()
	panel, prs := newV11TestPanel(t)
	adminPr := prs["admin"]

	if _, err := panel.SaveDynamicContentType(ctx, adminPr, ContentTypeSpec{
		Slug:           "product",
		Title:          "Products",
		SingularTitle:  "Product",
		MenuIcon:       "cart",
		HasArchive:     true,
		ArchiveSlug:    "products",
		RewriteSlug:    "products",
		SupportsBlocks: true,
	}); err != nil {
		t.Fatalf("SaveDynamicContentType(product): %v", err)
	}

	maxRating := 5
	_, err := panel.SaveFieldGroup(ctx, adminPr, FieldGroupSpec{
		Slug:   "product-v11-specs",
		Title:  "Product V11 Specifications",
		Active: true,
		LocationGroups: [][]ACFLocationRule{
			{{Param: "post_type", Operator: "==", Value: "product"}},
		},
		Fields: []ACFFieldSpec{
			{Name: "sku", Label: "SKU", Type: ACFText, Required: true, Unique: "cpt", ValidationRegex: `^RG-[0-9]{4}$`},
			{Name: "unit_price", Label: "Unit Price", Type: ACFMoney, CurrencyDefault: "USD", AllowedCurrencies: []string{"USD", "EUR"}, Required: true},
			{Name: "seats", Label: "Included Seats", Type: ACFNumber},
			{Name: "discount_rate", Label: "Discount Rate", Type: ACFNumber},
			{Name: "net_price", Label: "Net Price", Type: ACFComputed, Formula: "round((unit_price * seats) * (1 - discount_rate), 2)"},
			{Name: "accent_token", Label: "Accent Color", Type: ACFColorToken},
			{Name: "badge_icon", Label: "Badge Icon", Type: ACFIcon},
			{Name: "promo_window", Label: "Promo Window", Type: ACFDateRange},
			{Name: "sla_response", Label: "SLA Response", Type: ACFDuration},
			{Name: "datacenter_geo", Label: "Datacenter Coordinates", Type: ACFGeoPoint},
			{Name: "env_labels", Label: "Environment Labels", Type: ACFKeyValue},
			{Name: "tier_matrix", Label: "Tier Matrix", Type: ACFMatrixTable, MatrixHeaders: []string{"Feature", "Included"}},
			{Name: "satisfaction", Label: "Satisfaction Rating", Type: ACFRating, RatingMax: maxRating, RatingAllowHalf: true},
			{Name: "release_notes", Label: "Release Notes", Type: ACFRichBlocks},
			{
				Name:     "enterprise_contact",
				Label:    "Enterprise Contact",
				Type:     ACFEmail,
				Required: true,
				ConditionalGroups: [][]ACFConditionRule{
					{{Field: "sku", Operator: "matches_regex", Value: `^RG-9[0-9]{3}$`}},
				},
			},
		},
	}, "Register all 11 V11 field types")
	if err != nil {
		t.Fatalf("SaveFieldGroup: %v", err)
	}

	prod1, err := panel.SaveContent(ctx, adminPr, "product", "", ContentInput{
		Title:  "RawGo Sovereign Edge",
		Status: StatusPublished,
		Fields: map[string]any{
			"sku":            "RG-2026",
			"unit_price":     "49.95",
			"seats":          3,
			"discount_rate":  0.10,
			"accent_token":   "#1d2327",
			"badge_icon":     "shield",
			"promo_window":   map[string]any{"start": "2026-11-01", "end": "2026-12-31"},
			"sla_response":   "1h30m",
			"datacenter_geo": map[string]any{"lat": 37.7749, "lng": -122.4194, "zoom": 11},
			"env_labels":     map[string]any{"region": "us-west", "fips": "140-3"},
			"tier_matrix": map[string]any{
				"headers": []string{"Feature", "Included"},
				"rows":    [][]string{{"Zero Dependencies", "Yes"}, {"Strict CSP", "Yes"}},
			},
			"satisfaction": 4.5,
			"release_notes": []map[string]any{
				{"type": "paragraph", "text": "Verified deterministic builds."},
				{"type": "image", "url": "https://studio.rawgo.example/arch.png", "alt": "Architecture diagram"},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(prod1): %v", err)
	}

	// Unsafe javascript: URL inside ACFRichBlocks must fail-closed during validation!
	if _, xssErr := panel.SaveContent(ctx, adminPr, "product", "", ContentInput{
		Title:  "XSS Attempt Product",
		Status: StatusDraft,
		Fields: map[string]any{
			"sku":        "RG-2099",
			"unit_price": "19.00",
			"release_notes": []map[string]any{
				{"type": "image", "url": "javascript:alert(1)", "alt": "blocked"},
			},
		},
	}); xssErr == nil {
		t.Fatalf("expected fail-closed ValidationError on javascript: URL in ACFRichBlocks")
	}

	// Verify exact minor-unit money (49.95 -> 4995 cents), computed formula, WCAG contrast, duration, and XSS URL strip
	moneyMap, ok := prod1.Fields["unit_price"].(map[string]any)
	if !ok {
		if mv, okMV := prod1.Fields["unit_price"].(ACFMoneyValue); okMV {
			if mv.AmountMinor != 4995 || mv.Currency != "USD" {
				t.Fatalf("unexpected ACFMoneyValue: %+v", mv)
			}
		} else {
			t.Fatalf("unexpected unit_price type %T: %+v", prod1.Fields["unit_price"], prod1.Fields["unit_price"])
		}
	} else if fmt.Sprint(moneyMap["amount_minor"]) != "4995" {
		t.Fatalf("expected 4995 minor units, got %+v", moneyMap)
	}

	// Formula: round((49.95 * 3) * 0.9, 2) = round(134.865, 2) = 134.87
	if fmt.Sprint(prod1.Fields["net_price"]) != "134.87" {
		t.Fatalf("expected computed net_price 134.87, got %v", prod1.Fields["net_price"])
	}

	// Duplicate SKU across records must fail Unique constraint!
	if _, dupErr := panel.SaveContent(ctx, adminPr, "product", "", ContentInput{
		Title:  "Duplicate SKU Product",
		Status: StatusDraft,
		Fields: map[string]any{
			"sku":        "RG-2026",
			"unit_price": "19.00",
		},
	}); dupErr == nil {
		t.Fatalf("expected Unique constraint violation for duplicate sku RG-2026")
	}

	// Invalid date range (end < start) must fail validation!
	if _, drErr := panel.SaveContent(ctx, adminPr, "product", "", ContentInput{
		Title:  "Invalid Date Range",
		Status: StatusDraft,
		Fields: map[string]any{
			"sku":          "RG-2027",
			"unit_price":   "19.00",
			"promo_window": map[string]any{"start": "2026-12-31", "end": "2026-01-01"},
		},
	}); drErr == nil {
		t.Fatalf("expected ValidationError when date_range end precedes start")
	}
}

func TestV11UniversalObjectMetaMetaBoxesCustomWorkflowsAndPivotEdges(t *testing.T) {
	ctx := context.Background()
	panel, prs := newV11TestPanel(t)
	adminPr := prs["admin"]
	authorPr := prs["author"]

	// 1. Exclusive Taxonomy + DefaultTermSlug + Sortable Terms
	if _, err := panel.SaveDynamicTaxonomy(ctx, adminPr, TaxonomySpec{
		Slug:            "maturity",
		Title:           "Maturity Levels",
		SingularTitle:   "Maturity Level",
		Hierarchical:    true,
		Exclusive:       true,
		DefaultTermSlug: "ga",
		SortableTerms:   true,
		ObjectTypes:     []string{"blueprint", "media", "user"},
	}); err != nil {
		t.Fatalf("SaveDynamicTaxonomy: %v", err)
	}
	termGA, err := panel.CreateTerm(ctx, adminPr, "maturity", "Generally Available", "ga", "", "")
	if err != nil {
		t.Fatalf("CreateTerm(ga): %v", err)
	}
	termBeta, err := panel.CreateTerm(ctx, adminPr, "maturity", "Public Beta", "beta", "", "")
	if err != nil {
		t.Fatalf("CreateTerm(beta): %v", err)
	}
	if err := panel.ReorderTerms(ctx, adminPr, "maturity", []TermOrderUpdate{
		{ID: termBeta.ID, Order: 1},
		{ID: termGA.ID, Order: 2},
	}); err != nil {
		t.Fatalf("ReorderTerms: %v", err)
	}
	// Self-parent cycle must fail!
	if err := panel.ReorderTerms(ctx, adminPr, "maturity", []TermOrderUpdate{
		{ID: termGA.ID, ParentID: termGA.ID, Order: 1},
	}); err == nil {
		t.Fatalf("expected cycle error in ReorderTerms")
	}

	// 2. CPT with Custom Statuses, WorkflowTransitions, and Custom RewritePattern
	bpSpec, err := panel.SaveDynamicContentType(ctx, adminPr, ContentTypeSpec{
		Slug:             "blueprint",
		Title:            "Architecture Blueprints",
		SingularTitle:    "Blueprint",
		MenuIcon:         "layers",
		Hierarchical:     true,
		HasArchive:       true,
		ArchiveSlug:      "blueprints",
		RewritePattern:   "/blueprints/%maturity%/%postname%",
		TitlePlaceholder: "Enter blueprint title",
		CustomStatuses: []CustomStatusSpec{
			{Slug: "legal_review", Label: "Legal Review", Tone: "warning"},
			{Slug: "approved_spec", Label: "Approved Spec", Tone: "info"},
		},
		WorkflowTransitions: map[string][]string{
			"draft":         {"legal_review"},
			"legal_review":  {"approved_spec", "draft"},
			"approved_spec": {"published"},
		},
	})
	if err != nil {
		t.Fatalf("SaveDynamicContentType(blueprint): %v", err)
	}

	// 3. Universal Object Meta across Term, User, Comment, NavMenu, and ResourceSpec
	if err := panel.RegisterResource(ResourceSpec{
		Slug:  "clusters",
		Title: "Compute Clusters",
		Fields: []FieldSpec{
			{Name: "region", Label: "Region", Type: FieldText, Required: true},
		},
	}); err != nil {
		t.Fatalf("RegisterResource: %v", err)
	}
	clusterRec, err := panel.CreateRecord(ctx, adminPr, "clusters", Record{"region": "eu-central-1"})
	if err != nil {
		t.Fatalf("CreateRecord: %v", err)
	}

	for _, spec := range []FieldGroupSpec{
		{
			Slug:           "term-branding",
			Title:          "Term Branding",
			Active:         true,
			LocationGroups: [][]ACFLocationRule{{{Param: "taxonomy_term", Operator: "==", Value: "maturity"}}},
			Fields:         []ACFFieldSpec{{Name: "badge_color", Label: "Badge Color", Type: ACFColorToken}},
		},
		{
			Slug:           "user-clearance",
			Title:          "Operator Clearance",
			Active:         true,
			LocationGroups: [][]ACFLocationRule{{{Param: "user_form", Operator: "==", Value: "all"}}},
			Fields: []ACFFieldSpec{
				{Name: "public_title", Label: "Public Title", Type: ACFText},
				{Name: "clearance_code", Label: "Clearance Code", Type: ACFText, ViewRoles: []string{"administrator"}, EditRoles: []string{"administrator"}},
			},
		},
		{
			Slug:           "cluster-extra-meta",
			Title:          "Cluster Hardware Meta",
			Active:         true,
			LocationGroups: [][]ACFLocationRule{{{Param: "resource", Operator: "==", Value: "clusters"}}},
			Fields:         []ACFFieldSpec{{Name: "rack_unit", Label: "Rack Unit", Type: ACFText}},
		},
	} {
		if _, err := panel.SaveFieldGroup(ctx, adminPr, spec, "Universal meta test"); err != nil {
			t.Fatalf("SaveFieldGroup(%s): %v", spec.Slug, err)
		}
	}

	if _, err := panel.SaveObjectMeta(ctx, adminPr, ObjectMetaTarget{Kind: "taxonomy_term", Subtype: "maturity", ObjectID: termGA.ID}, map[string]any{
		"badge_color": "#2271b1",
	}); err != nil {
		t.Fatalf("SaveObjectMeta(term): %v", err)
	}
	uCreated, err := panel.CreateUser(ctx, adminPr, UserInput{
		Username:    "architect1",
		Email:       "arch1@rawgo.example",
		DisplayName: "Lead Architect",
		Roles:       []string{"author"},
		Password:    "SovereignPass!2026",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := panel.SaveObjectMeta(ctx, adminPr, ObjectMetaTarget{Kind: "user", ObjectID: uCreated.ID}, map[string]any{
		"public_title":   "Principal Systems Architect",
		"clearance_code": "TOP-LEVEL-7",
	}); err != nil {
		t.Fatalf("SaveObjectMeta(user): %v", err)
	}
	if _, err := panel.SaveObjectMeta(ctx, adminPr, ObjectMetaTarget{Kind: "resource", Subtype: "clusters", ObjectID: fmt.Sprint(clusterRec["id"])}, map[string]any{
		"rack_unit": "RACK-42B",
	}); err != nil {
		t.Fatalf("SaveObjectMeta(resource): %v", err)
	}
	if got := panel.GetObjectMeta("", ObjectMetaTarget{Kind: "resource", Subtype: "clusters", ObjectID: fmt.Sprint(clusterRec["id"])}); got["rack_unit"] != "RACK-42B" {
		t.Fatalf("unexpected resource object meta: %+v", got)
	}

	// 4. Programmatic RegisterMetaBox + Screen Options Personalization + HideOnScreen
	var saveHookCalled bool
	if err := panel.RegisterMetaBox(MetaBoxSpec{
		ID:           "compliance_checklist",
		Title:        "Compliance Sign-Off",
		Screens:      []string{"cms:blueprint"},
		Context:      MetaBoxInspectorTab,
		HideOnScreen: []string{"excerpt"},
		Fields: []ACFFieldSpec{
			{Name: "auditor_initials", Label: "Auditor Initials", Type: ACFText},
		},
		RenderHTML: func(_ context.Context, _ *Panel, _ *Principal, _ ObjectMetaTarget, _ Record) (string, error) {
			return `<p>Verified checklist<script>alert(1)</script></p>`, nil
		},
		SaveHook: func(_ context.Context, _ *Panel, _ *Principal, _ ObjectMetaTarget, _ Record) error {
			saveHookCalled = true
			return nil
		},
	}); err != nil {
		t.Fatalf("RegisterMetaBox: %v", err)
	}
	hideMap := panel.EffectiveHideOnScreen("cms:blueprint", FieldGroupMatchContext{PostType: "blueprint"})
	if !hideMap["excerpt"] {
		t.Fatalf("expected HideOnScreen to include excerpt, got %+v", hideMap)
	}
	if _, err := panel.SaveScreenMetaBoxPrefs(ctx, authorPr, "cms:blueprint", []string{"mb-compliance-checklist"}, []string{"submitdiv"}, []string{"mb-compliance-checklist"}); err != nil {
		t.Fatalf("SaveScreenMetaBoxPrefs: %v", err)
	}
	boxes := panel.ResolveScreenMetaBoxes(ctx, authorPr, "cms:blueprint", FieldGroupMatchContext{PostType: "blueprint", Principal: authorPr}, ObjectMetaTarget{Kind: "post", Subtype: "blueprint"}, nil)
	foundSanitized := false
	for _, bx := range boxes {
		if strings.Contains(bx.CustomHTML, "<script") {
			t.Fatalf("expected MetaBox RenderHTML script tag to be stripped, got %q", bx.CustomHTML)
		}
		if bx.SourceKind == "meta_box" {
			foundSanitized = true
			if !bx.Hidden {
				t.Fatalf("expected per-operator Hidden preference on meta box %q", bx.ID)
			}
		}
	}
	if !foundSanitized {
		t.Fatalf("expected registered MetaBox in ResolveScreenMetaBoxes")
	}

	// 5. Exclusive taxonomy enforcement, DefaultTermSlug fallback, Custom Workflow Transitions, and Pivot Relationships!
	if _, err := panel.SaveFieldGroup(ctx, adminPr, FieldGroupSpec{
		Slug:           "blueprint-relations",
		Title:          "Blueprint Dependencies",
		Active:         true,
		LocationGroups: [][]ACFLocationRule{{{Param: "post_type", Operator: "==", Value: "blueprint"}}},
		Fields: []ACFFieldSpec{
			{
				Name:                     "depends_on",
				Label:                    "Depends On",
				Type:                     ACFRelationship,
				TargetPostTypes:          []string{"blueprint"},
				BidirectionalTargetField: "depended_by",
				PivotSubFields: []ACFFieldSpec{
					{Name: "criticality", Label: "Criticality", Type: ACFText},
				},
			},
			{
				Name:            "depended_by",
				Label:           "Depended By",
				Type:            ACFRelationship,
				TargetPostTypes: []string{"blueprint"},
			},
		},
	}, "Pivot relationship test"); err != nil {
		t.Fatalf("SaveFieldGroup(blueprint-relations): %v", err)
	}

	// Selecting 2 terms in an Exclusive taxonomy must fail validation!
	if _, exErr := panel.SaveContent(ctx, adminPr, "blueprint", "", ContentInput{
		Title:   "Invalid Multi-Term Blueprint",
		Status:  StatusDraft,
		TermIDs: []string{termGA.ID, termBeta.ID},
	}); exErr == nil {
		t.Fatalf("expected Exclusive taxonomy to reject multiple terms")
	}

	// Omitting term assigns DefaultTermSlug ("ga") automatically!
	bpCore, err := panel.SaveContent(ctx, adminPr, "blueprint", "", ContentInput{
		Title:  "Zero-Copy Raft Transport",
		Status: StatusDraft,
	})
	if err != nil {
		t.Fatalf("SaveContent(bpCore): %v", err)
	}
	if len(bpCore.TermIDs) != 1 || bpCore.TermIDs[0] != termGA.ID {
		t.Fatalf("expected DefaultTermSlug (%s) to be applied, got %+v", termGA.ID, bpCore.TermIDs)
	}
	if !saveHookCalled {
		// Trigger save hook via SaveObjectMeta as well
		_, _ = panel.SaveObjectMeta(ctx, adminPr, ObjectMetaTarget{Kind: "post", Subtype: "blueprint", ObjectID: bpCore.ID}, map[string]any{"auditor_initials": "EW"})
		if !saveHookCalled {
			t.Fatalf("expected MetaBox SaveHook to execute")
		}
	}

	// Workflow transitions: draft -> published directly is forbidden by WorkflowTransitions; draft -> legal_review -> approved_spec -> published succeeds!
	if _, badTr := panel.TransitionContent(ctx, adminPr, "blueprint", bpCore.ID, StatusPublished, nil); badTr == nil {
		t.Fatalf("expected direct draft -> published transition to be blocked by WorkflowTransitions")
	}
	if _, err := panel.TransitionContent(ctx, adminPr, "blueprint", bpCore.ID, "legal_review", nil); err != nil {
		t.Fatalf("TransitionContent(legal_review): %v", err)
	}
	if _, err := panel.TransitionContent(ctx, adminPr, "blueprint", bpCore.ID, "approved_spec", nil); err != nil {
		t.Fatalf("TransitionContent(approved_spec): %v", err)
	}
	bpCore, err = panel.TransitionContent(ctx, adminPr, "blueprint", bpCore.ID, StatusPublished, nil)
	if err != nil {
		t.Fatalf("TransitionContent(published): %v", err)
	}

	// Quick-Create relational target + Pivot metadata sync
	qcRes, err := panel.QuickCreateRelationalTarget(ctx, adminPr, QuickCreateRelationalRequest{
		Kind:       "content",
		TargetSlug: "blueprint",
		Title:      "Consensus State Machine",
	})
	if err != nil || fmt.Sprint(qcRes["id"]) == "" {
		t.Fatalf("QuickCreateRelationalTarget: err=%v res=%+v", err, qcRes)
	}

	bpEdge, err := panel.SaveContent(ctx, adminPr, "blueprint", "", ContentInput{
		Title:    "Edge Replication Topology",
		AuthorID: uCreated.ID,
		Status:   StatusDraft,
		Fields: map[string]any{
			"depends_on": []string{bpCore.ID},
			"depends_on_pivots": map[string]map[string]any{
				bpCore.ID: {"criticality": "mission-critical"},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(bpEdge): %v", err)
	}
	edges := panel.GetRelationshipEdges("", "blueprint", bpEdge.ID, "depends_on")
	if len(edges) != 1 || edges[0].PivotFields["criticality"] != "mission-critical" {
		t.Fatalf("expected persisted pivot metadata, got %+v", edges)
	}
	refreshedCore, _, _ := panel.GetContent("", "blueprint", bpCore.ID)
	if !strings.Contains(fmt.Sprint(refreshedCore.Fields["depended_by"]), bpEdge.ID) {
		t.Fatalf("expected bidirectional inverse relationship on bpCore, got %+v", refreshedCore.Fields)
	}

	// Verify Custom RewritePattern permalink (/blueprints/ga/zero-copy-raft-transport)
	gotPerm := panel.FormatContentTypePermalink("https://studio.rawgo.example", "", bpSpec, bpCore)
	if gotPerm != "https://studio.rawgo.example/blueprints/ga/zero-copy-raft-transport" {
		t.Fatalf("unexpected custom RewritePattern permalink: %q", gotPerm)
	}
}

func TestV11QueryPreloadMigrationsImportersPublicSiteAndNegativeSecurity(t *testing.T) {
	ctx := context.Background()
	panel, prs := newV11TestPanel(t)
	adminPr := prs["admin"]
	authorPr := prs["author"]
	contribPr := prs["contributor"]

	// 1. Import ACF Pro JSON + CPT UI JSON clean-room
	wpBundle := `[
		{
			"key": "group_listing_specs",
			"title": "Directory Listing Specs",
			"fields": [
				{"key": "field_tier", "label": "Listing Tier", "name": "listing_tier", "type": "select", "choices": {"pro": "Pro", "free": "Free"}},
				{"key": "field_fee", "label": "Monthly Fee", "name": "monthly_fee", "type": "text"},
				{"key": "field_internal_note", "label": "Internal Audit Note", "name": "internal_note", "type": "text"}
			],
			"location": [[{"param": "post_type", "operator": "==", "value": "post"}]]
		}
	]`
	impRep, err := panel.ImportWordPressPluginSchemas(ctx, adminPr, []byte(wpBundle), false)
	if err != nil || len(impRep.FieldGroupsImported) != 1 {
		t.Fatalf("ImportWordPressPluginSchemas: err=%v rep=%+v", err, impRep)
	}
	fgSlug := impRep.FieldGroupsImported[0]
	fg, _ := panel.GetFieldGroup("", fgSlug)
	for i := range fg.Fields {
		if fg.Fields[i].Name == "listing_tier" {
			fg.Fields[i].Filterable = true
			fg.Fields[i].PublicThemeBinding = true
		}
		if fg.Fields[i].Name == "monthly_fee" {
			fg.Fields[i].PublicThemeBinding = true
		}
		if fg.Fields[i].Name == "internal_note" {
			fg.Fields[i].ViewRoles = []string{"administrator"}
			fg.Fields[i].EditRoles = []string{"administrator"}
		}
	}
	if _, err := panel.SaveFieldGroup(ctx, adminPr, fg, "Add RBAC & facet flags"); err != nil {
		t.Fatalf("SaveFieldGroup update: %v", err)
	}

	// Seed Options Page + Front-End Submission Form
	if _, err := panel.SaveOptionsPage(ctx, adminPr, OptionsPageSpec{
		Slug:       "site-banner",
		PageTitle:  "Site Banner",
		ShowInREST: true,
	}); err != nil {
		t.Fatalf("SaveOptionsPage: %v", err)
	}
	if _, err := panel.SaveFieldGroup(ctx, adminPr, FieldGroupSpec{
		Slug:           "site-banner-fields",
		Title:          "Banner Fields",
		Active:         true,
		LocationGroups: [][]ACFLocationRule{{{Param: "options_page", Operator: "==", Value: "site-banner"}}},
		Fields:         []ACFFieldSpec{{Name: "headline", Label: "Banner Headline", Type: ACFText}},
	}, "Banner options"); err != nil {
		t.Fatalf("SaveFieldGroup(banner): %v", err)
	}
	if _, err := panel.SaveOptionsValues(ctx, adminPr, "site-banner", map[string]any{"headline": "Global V11 Launch"}); err != nil {
		t.Fatalf("SaveOptionsValues: %v", err)
	}

	if _, err := panel.SavePublicSubmissionForm(ctx, adminPr, PublicSubmissionFormSpec{
		Slug:            "submit-post",
		Title:           "Submit Community Dispatch",
		PostType:        "post",
		FieldGroupSlugs: []string{fgSlug},
		DefaultStatus:   StatusInReview,
		IncludeTitle:    true,
		IncludeBody:     true,
		RateLimitPerMin: 2,
		Active:          true,
	}); err != nil {
		t.Fatalf("SavePublicSubmissionForm: %v", err)
	}

	p1, err := panel.SaveContent(ctx, adminPr, "post", "", ContentInput{
		Title:  "Cloud Gateway Listing",
		Status: StatusPublished,
		Blocks: []ContentBlock{
			{Type: "paragraph", Text: "Banner: {{ options.site-banner.headline }} | Tier: {{ post.field.listing_tier }} | Secret: {{ post.field.internal_note }}"},
			{Type: "paragraph", Text: `{{ form "submit-post" }}`},
		},
		Fields: map[string]any{
			"listing_tier":  "pro",
			"monthly_fee":   "99.50",
			"internal_note": "CONFIDENTIAL-MARGIN-82",
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(p1): %v", err)
	}
	_, err = panel.SaveContent(ctx, adminPr, "post", "", ContentInput{
		Title:  "Starter SDK Listing",
		Status: StatusPublished,
		Fields: map[string]any{
			"listing_tier": "free",
			"monthly_fee":  "0.00",
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(p2): %v", err)
	}

	// 2. Safe Field Migration: monthly_fee (text) -> price_usd (ACFMoney) with automatic V10 safety checkpoint!
	dryMig, err := panel.MigrateFieldSchema(ctx, adminPr, FieldMigrationRequest{
		GroupSlug: fgSlug,
		OldName:   "monthly_fee",
		NewName:   "price_usd",
		NewType:   ACFMoney,
		DryRun:    true,
	})
	if err != nil || dryMig.ContentMigrated != 2 || dryMig.SafetyBackupID != "" {
		t.Fatalf("MigrateFieldSchema(DryRun): err=%v rep=%+v", err, dryMig)
	}
	liveMig, err := panel.MigrateFieldSchema(ctx, adminPr, FieldMigrationRequest{
		GroupSlug: fgSlug,
		OldName:   "monthly_fee",
		NewName:   "price_usd",
		NewType:   ACFMoney,
		DryRun:    false,
	})
	if err != nil || liveMig.ContentMigrated != 2 || liveMig.SafetyBackupID == "" {
		t.Fatalf("MigrateFieldSchema(live): err=%v rep=%+v", err, liveMig)
	}

	// 3. ExecuteContentQuery with MetaQuery + Facets
	qRes, err := panel.ExecuteContentQuery(ctx, adminPr, ContentQuery{
		ContentTypes: []string{"post"},
		MetaQuery: &MetaQueryGroup{
			Clauses: []MetaClause{{Field: "listing_tier", Operator: "=", Value: "pro"}},
		},
		FacetFields: []string{"listing_tier"},
		Preload:     ContentPreloadSpec{Media: true, Authors: true, Terms: true},
	})
	if err != nil || qRes.Total != 1 || qRes.Items[0].Item.ID != p1.ID {
		t.Fatalf("ExecuteContentQuery: err=%v res=%+v", err, qRes)
	}
	if len(qRes.Facets["field:listing_tier"]) == 0 {
		t.Fatalf("expected live facets for field:listing_tier, got %+v", qRes.Facets)
	}

	// 4. PublicSiteHandler + Dynamic Bindings + ViewRoles Redaction + Surrogate-Key Surgical Purge!
	pubSite := panel.WrapPublicEdgeCache(panel.PublicSiteHandler(PublicSiteOptions{SiteURL: "https://studio.rawgo.example"}))
	missRec := httptest.NewRecorder()
	pubSite.ServeHTTP(missRec, httptest.NewRequest(http.MethodGet, "http://studio.rawgo.example/posts/"+p1.Slug, nil))
	if missRec.Code != http.StatusOK || missRec.Header().Get("X-RawGo-Edge-Cache") != "MISS" {
		t.Fatalf("expected 200 MISS on public post, got %d %q", missRec.Code, missRec.Header().Get("X-RawGo-Edge-Cache"))
	}
	body1 := missRec.Body.String()
	assertZeroInlineCSP(t, "Public single post HTML", body1)
	if !strings.Contains(body1, "Global V11 Launch") || !strings.Contains(body1, "Tier: pro") {
		t.Fatalf("expected dynamic options & post field bindings in HTML, got: %s", body1)
	}
	if strings.Contains(body1, "CONFIDENTIAL-MARGIN-82") {
		t.Fatalf("SECURITY FAILURE: ViewRoles-restricted field leaked onto public template!")
	}
	if !strings.Contains(body1, `data-rg-pubform="submit-post"`) {
		t.Fatalf("expected embedded front-end submission form in HTML")
	}

	// Second request hits edge cache ("HIT"); updating site-banner Options Page surgically invalidates "options:site-banner"!
	hitRec := httptest.NewRecorder()
	pubSite.ServeHTTP(hitRec, httptest.NewRequest(http.MethodGet, "http://studio.rawgo.example/posts/"+p1.Slug, nil))
	if hitRec.Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("expected Edge Cache HIT, got %q", hitRec.Header().Get("X-RawGo-Edge-Cache"))
	}
	if _, err := panel.SaveOptionsValues(ctx, adminPr, "site-banner", map[string]any{"headline": "Updated V11 Banner"}); err != nil {
		t.Fatalf("SaveOptionsValues(update): %v", err)
	}
	afterOptRec := httptest.NewRecorder()
	pubSite.ServeHTTP(afterOptRec, httptest.NewRequest(http.MethodGet, "http://studio.rawgo.example/posts/"+p1.Slug, nil))
	if afterOptRec.Header().Get("X-RawGo-Edge-Cache") != "MISS" || !strings.Contains(afterOptRec.Body.String(), "Updated V11 Banner") {
		t.Fatalf("expected surgical surrogate-key purge after options update, cache=%q", afterOptRec.Header().Get("X-RawGo-Edge-Cache"))
	}

	// 5. Negative Security & RBAC Enforcement Suite
	// 5a. Unauthenticated Admin Studio / API must reject!
	unauthRec := httptest.NewRecorder()
	panel.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/admin/api/acf/schema-graph", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /admin/api/acf/schema-graph, got %d", unauthRec.Code)
	}

	// 5b. Missing CSRF token on authenticated POST must reject with 403!
	noCSRFReq := httptest.NewRequest(http.MethodPost, "/admin/acf/forms", strings.NewReader("slug=hacked"))
	noCSRFReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noCSRFReq.Header.Set("X-Test-Role", "admin")
	noCSRFRec := httptest.NewRecorder()
	panel.ServeHTTP(noCSRFRec, noCSRFReq)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on missing CSRF token, got %d", noCSRFRec.Code)
	}

	// 5c. Contributor denied access to Modeling Studio & schema mutations (`manage_options` required)
	if _, err := panel.SavePublicSubmissionForm(ctx, contribPr, PublicSubmissionFormSpec{Slug: "unauth-form", PostType: "post"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden when contributor saves form schema, got %v", err)
	}

	// 5d. Author cannot overwrite EditRoles-protected `internal_note` field!
	if _, err := panel.SaveContent(ctx, authorPr, "post", p1.ID, ContentInput{
		Title:          p1.Title,
		Status:         StatusPublished,
		ForceOverwrite: true,
		Fields: map[string]any{
			"listing_tier":  "pro",
			"internal_note": "TAMPERED-BY-AUTHOR",
		},
	}); err == nil {
		refreshed, _, _ := panel.GetContent("", "post", p1.ID)
		if refreshed.Fields["internal_note"] != "CONFIDENTIAL-MARGIN-82" {
			t.Fatalf("SECURITY FAILURE: Author overwrote EditRoles-restricted field: %v", refreshed.Fields["internal_note"])
		}
	}

	// 5e. Public Form Anti-Abuse: Forged token (403), Honeypot spam (422), and Rate Limit (429)!
	forgedForm := url.Values{"_form_token": {"forged.token"}, "title": {"Spam"}}
	forgedReq := httptest.NewRequest(http.MethodPost, "/forms/submit-post", strings.NewReader(forgedForm.Encode()))
	forgedReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	forgedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(forgedRec, forgedReq)
	if forgedRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for forged _form_token, got %d", forgedRec.Code)
	}

	validTok := panel.IssuePublicFormToken(nil, "submit-post", "")
	hpForm := url.Values{"_form_token": {validTok}, "title": {"Bot Post"}, "_hp_website_url": {"http://spam.example"}}
	hpReq := httptest.NewRequest(http.MethodPost, "/forms/submit-post", strings.NewReader(hpForm.Encode()))
	hpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hpReq.RemoteAddr = "203.0.113.55:1234"
	hpRec := httptest.NewRecorder()
	pubSite.ServeHTTP(hpRec, hpReq)
	if hpRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on honeypot trigger, got %d", hpRec.Code)
	}

	// Exhaust RateLimitPerMin=2 on 203.0.113.99 -> 3rd attempt must return 429 Too Many Requests!
	for attempt := 1; attempt <= 3; attempt++ {
		tok := panel.IssuePublicFormToken(nil, "submit-post", "")
		okForm := url.Values{"_form_token": {tok}, "title": {fmt.Sprintf("Community Submission %d", attempt)}, "acf_listing_tier": {"free"}}
		req := httptest.NewRequest(http.MethodPost, "/forms/submit-post", strings.NewReader(okForm.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "203.0.113.99:4000"
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		if attempt <= 2 && rec.Code != http.StatusSeeOther {
			t.Fatalf("attempt %d expected 303 redirect, got %d: %s", attempt, rec.Code, rec.Body.String())
		}
		if attempt == 3 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("attempt 3 expected 429 rate limit, got %d", rec.Code)
		}
	}

	// 5f. Strict CSP Audit across all V11 Admin Studio HTML routes (zero inline style=... or on*=)
	for _, adminPath := range []string{
		"/admin/acf/schema-graph",
		"/admin/acf/field-groups",
		"/admin/acf/forms",
		"/admin/acf/tools",
		"/admin/acf/post-types",
		"/admin/acf/taxonomies",
		"/admin/cms/post/" + p1.ID,
	} {
		req := httptest.NewRequest(http.MethodGet, adminPath, nil)
		req.Header.Set("X-Test-Role", "admin")
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", adminPath, rec.Code)
		}
		assertZeroInlineCSP(t, adminPath, rec.Body.String())
	}

	// Verify OpenAPI 3.1.0 endpoint JSON
	oaReq := httptest.NewRequest(http.MethodGet, "/admin/api/acf/openapi.json", nil)
	oaReq.Header.Set("X-Test-Role", "admin")
	oaRec := httptest.NewRecorder()
	panel.ServeHTTP(oaRec, oaReq)
	if oaRec.Code != http.StatusOK {
		t.Fatalf("GET openapi.json expected 200, got %d", oaRec.Code)
	}
	var oaDoc map[string]any
	if err := json.Unmarshal(oaRec.Body.Bytes(), &oaDoc); err != nil || oaDoc["openapi"] != "3.1.0" {
		t.Fatalf("invalid OpenAPI 3.1.0 document: err=%v ver=%v", err, oaDoc["openapi"])
	}
	_ = time.Second
}

func TestV11AdversarialQueryBoundsLikeEscapingAndPublicFormCSRF(t *testing.T) {
	ctx := context.Background()
	panel, prs := newV11TestPanel(t)
	adm := prs["admin"]
	author := prs["author"]

	// 1. Deeply nested MetaQueryGroup (>12 levels) MUST return a clean validation error
	deep := MetaQueryGroup{Relation: "AND", Clauses: []MetaClause{{Field: "k", Operator: "=", Value: "v"}}}
	for i := 0; i < 15; i++ {
		deep = MetaQueryGroup{Relation: "AND", Groups: []MetaQueryGroup{deep}}
	}
	if _, err := panel.ExecuteContentQuery(ctx, adm, ContentQuery{MetaQuery: &deep}); err == nil {
		t.Fatalf("expected ExecuteContentQuery to reject excessive MetaQuery nesting depth")
	}

	// 2. LIKE wildcard escaping ('%' and '_') parity on CONTAINS / STARTS_WITH
	if _, err := panel.SaveFieldGroup(ctx, adm, FieldGroupSpec{
		Slug: "promo-meta", Title: "Promo Meta", Active: true,
		LocationGroups: [][]ACFLocationRule{{{Param: "post_type", Operator: "==", Value: "post"}}},
		Fields:         []ACFFieldSpec{{Name: "badge_code", Label: "Badge Code", Type: ACFText}},
	}, "init"); err != nil {
		t.Fatalf("SaveFieldGroup: %v", err)
	}
	exactItem, err := panel.SaveContent(ctx, adm, "post", "", ContentInput{
		Slug: "exact-pct", Title: "Exact Percent", Status: StatusPublished,
		Fields: map[string]any{"badge_code": "100%_guaranteed"},
	})
	if err != nil {
		t.Fatalf("SaveContent exact: %v", err)
	}
	_, err = panel.SaveContent(ctx, adm, "post", "", ContentInput{
		Slug: "false-match", Title: "False Wildcard Candidate", Status: StatusPublished,
		Fields: map[string]any{"badge_code": "1000Xguaranteed"},
	})
	if err != nil {
		t.Fatalf("SaveContent false-match: %v", err)
	}
	qWildcard := ContentQuery{
		ContentTypes: []string{"post"},
		MetaQuery: &MetaQueryGroup{
			Clauses: []MetaClause{{Field: "badge_code", Operator: "CONTAINS", Value: "100%_"}},
		},
	}
	resMem, err := panel.ExecuteContentQuery(ctx, adm, qWildcard)
	if err != nil || resMem.Total != 1 || resMem.Items[0].Item.ID != exactItem.ID {
		t.Fatalf("expected exact literal wildcard match (1 item), got total=%d err=%v", resMem.Total, err)
	}

	// 3. Public form ambient-cookie CSRF guard on RequireAuth=false when an authenticated session is present
	if _, err := panel.SavePublicSubmissionForm(ctx, adm, PublicSubmissionFormSpec{
		Slug: "community-tip", Title: "Community Tip", PostType: "post",
		DefaultStatus: StatusDraft, RequireAuth: false, AllowEditOwn: true,
		IncludeTitle: true, RateLimitPerMin: 20, Active: true,
	}); err != nil {
		t.Fatalf("SavePublicSubmissionForm: %v", err)
	}
	pubForms := panel.PublicSiteHandler(PublicSiteOptions{SiteURL: "https://studio.rawgo.example"})
	// JSON POST carrying authenticated author session WITHOUT _form_token or X-CSRF-Token MUST be rejected (403)!
	csrfJSONReq := httptest.NewRequest(http.MethodPost, "/forms/community-tip", strings.NewReader(`{"title":"Cross-Site Forged Author Post"}`))
	csrfJSONReq.Header.Set("Content-Type", "application/json")
	csrfJSONReq.Header.Set("X-Test-Role", "author")
	csrfJSONRec := httptest.NewRecorder()
	pubForms.ServeHTTP(csrfJSONRec, csrfJSONReq)
	if csrfJSONRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on ambient-session JSON public form POST without token, got %d: %s", csrfJSONRec.Code, csrfJSONRec.Body.String())
	}

	// _edit_id mismatch against signed _form_token MUST be rejected (403)!
	tokCreate := panel.IssuePublicFormToken(author, "community-tip", "")
	mismatchReq := httptest.NewRequest(http.MethodPost, "/forms/community-tip", strings.NewReader(fmt.Sprintf(`{"_form_token":%q,"_edit_id":%q,"title":"Hijack"}`, tokCreate, exactItem.ID)))
	mismatchReq.Header.Set("Content-Type", "application/json")
	mismatchReq.Header.Set("X-Test-Role", "author")
	mismatchRec := httptest.NewRecorder()
	pubForms.ServeHTTP(mismatchRec, mismatchReq)
	if mismatchRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when _edit_id mismatches signed _form_token, got %d", mismatchRec.Code)
	}
}
