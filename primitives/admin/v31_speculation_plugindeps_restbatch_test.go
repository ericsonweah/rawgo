package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV31SpeculativeLoadingPluginDependenciesAndRESTBatch(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v31_super",
		Name:         "Barbara Liskov",
		Email:        "liskov@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "Viewstamped Replication Journal",
		SiteURL:    "https://liskov.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v31-speculation-plugindeps-restbatch-secret"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Anon") == "1" {
				return nil, nil
			}
			return superPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://liskov.rawgo.dev",
	})

	restAdmin, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "bliskov",
		Email:       "liskov@rawgo.dev",
		DisplayName: "Barbara Liskov",
		Password:    "CLUAbstractions1974!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	rawAppPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, restAdmin.ID, "V31 Headless & Batch Client")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("bliskov:"+rawAppPW))

	// Seed published post + category term so block-renderer & unified search have live content
	cat, err := panel.CreateTerm(ctx, superPr, "category", "Distributed Consensus", "distributed-consensus", "", "Quorum & replication papers")
	if err != nil {
		t.Fatalf("CreateTerm: %v", err)
	}
	pubPost, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:   "Viewstamped Replication Revisited",
		Slug:    "viewstamped-replication-revisited",
		Status:  admin.StatusPublished,
		Excerpt: "Primary-backup replication without synchronous disk writes.",
		TermIDs: []string{cat.ID},
		Fields:  admin.Record{"doi": "10.1145/vrr-2012", "_wp_post_format": "aside"},
		Blocks: []admin.ContentBlock{
			{ID: "b_intro", Type: "paragraph", Text: "State machine replication across fault-independent replicas."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}

	// =========================================================================
	// Suite 1: WordPress 6.8+ Speculative Loading API (`<script type="speculationrules">`,
	// `Speculation-Rules` Header, `'inline-speculation-rules'` CSP & View Transitions)
	// =========================================================================

	// 1a. Anonymous public MPA render injects `<script type="speculationrules">`, `<link rel="expect" href="#wp--skip-link--target" blocking="render">`,
	// `Speculation-Rules: "/wp-speculation-rules.json"`, and `'inline-speculation-rules'` in CSP (never `'unsafe-inline'`).
	anonHomeReq := httptest.NewRequest(http.MethodGet, "https://liskov.rawgo.dev/", nil)
	anonHomeReq.Header.Set("X-Anon", "1")
	anonHomeRec := httptest.NewRecorder()
	pubSite.ServeHTTP(anonHomeRec, anonHomeReq)
	if anonHomeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on anonymous home, got %d", anonHomeRec.Code)
	}
	anonHTML := anonHomeRec.Body.String()
	if !strings.Contains(anonHTML, `<script type="speculationrules">`) {
		t.Fatalf("expected <script type=\"speculationrules\"> on anonymous public MPA page")
	}
	if !strings.Contains(anonHTML, `<link rel="expect" href="#wp--skip-link--target" blocking="render">`) {
		t.Fatalf("expected <link rel=\"expect\" href=\"#wp--skip-link--target\" blocking=\"render\"> on public MPA page")
	}
	if gotHdr := anonHomeRec.Header().Get("Speculation-Rules"); gotHdr != `"/wp-speculation-rules.json"` {
		t.Fatalf("expected Speculation-Rules header %q, got %q", `"/wp-speculation-rules.json"`, gotHdr)
	}
	cspHdr := anonHomeRec.Header().Get("Content-Security-Policy")
	if !strings.Contains(cspHdr, "'inline-speculation-rules'") || strings.Contains(cspHdr, "'unsafe-inline'") {
		t.Fatalf("expected CSP with 'inline-speculation-rules' and zero 'unsafe-inline', got: %s", cspHdr)
	}
	// Verify dual bare + wildcard exclusions (`"/admin"` AND `"/admin/*"`, `"/logout"` AND `"/logout/*"`)
	if !strings.Contains(anonHTML, `"/admin"`) || !strings.Contains(anonHTML, `"/admin/*"`) ||
		!strings.Contains(anonHTML, `"/logout"`) || !strings.Contains(anonHTML, `"/logout/*"`) {
		t.Fatalf("expected dual bare + wildcard exclusions in speculationrules JSON:\n%s", anonHTML)
	}

	// 1b. Personalized logged-in session MUST NOT emit `<script type="speculationrules">` or `Speculation-Rules` header
	authHomeReq := httptest.NewRequest(http.MethodGet, "https://liskov.rawgo.dev/", nil)
	authHomeRec := httptest.NewRecorder()
	pubSite.ServeHTTP(authHomeRec, authHomeReq)
	if strings.Contains(authHomeRec.Body.String(), `<script type="speculationrules">`) {
		t.Fatalf("logged-in personalized session must never emit <script type=\"speculationrules\">")
	}
	if authHomeRec.Header().Get("Speculation-Rules") != "" {
		t.Fatalf("logged-in session must not emit Speculation-Rules header, got %q", authHomeRec.Header().Get("Speculation-Rules"))
	}

	// 1c. Switch mode to `auto` + custom `/checkout` exclusion; verify `/wp-speculation-rules.json` & `theme.css` `@view-transition`
	_, err = panel.SaveSpeculativeLoadingConfig(ctx, superPr, admin.SpeculativeLoadingConfig{
		Enabled:                            true,
		Mode:                               "auto",
		Eagerness:                          "moderate",
		ExtraExcludePaths:                  []string{"/checkout"},
		EnableCrossDocumentViewTransitions: true,
	})
	if err != nil {
		t.Fatalf("SaveSpeculativeLoadingConfig: %v", err)
	}
	rulesReq := httptest.NewRequest(http.MethodGet, "https://liskov.rawgo.dev/wp-speculation-rules.json", nil)
	rulesReq.Header.Set("X-Anon", "1")
	rulesRec := httptest.NewRecorder()
	pubSite.ServeHTTP(rulesRec, rulesReq)
	if rulesRec.Code != http.StatusOK || !strings.HasPrefix(rulesRec.Header().Get("Content-Type"), "application/speculationrules+json") {
		t.Fatalf("expected 200 application/speculationrules+json, got %d (%s)", rulesRec.Code, rulesRec.Header().Get("Content-Type"))
	}
	rulesBody := rulesRec.Body.String()
	if !strings.Contains(rulesBody, `"prefetch"`) || !strings.Contains(rulesBody, `"prerender"`) ||
		!strings.Contains(rulesBody, `"/checkout"`) || !strings.Contains(rulesBody, `"/checkout/*"`) {
		t.Fatalf("expected auto prefetch+prerender and /checkout + /checkout/* exclusions, got: %s", rulesBody)
	}

	cssReq := httptest.NewRequest(http.MethodGet, "https://liskov.rawgo.dev/assets/theme.css", nil)
	cssRec := httptest.NewRecorder()
	pubSite.ServeHTTP(cssRec, cssReq)
	cssStr := cssRec.Body.String()
	if !strings.Contains(cssStr, "@view-transition") || !strings.Contains(cssStr, "prefers-reduced-motion: reduce") {
		t.Fatalf("expected @view-transition + prefers-reduced-motion: reduce in theme.css, got:\n%s", cssStr)
	}

	// Verify `/admin/speculative-loading` strict-CSP admin screen renders 200
	specUIReq := httptest.NewRequest(http.MethodGet, "/admin/speculative-loading", nil)
	specUIRec := httptest.NewRecorder()
	panel.ServeHTTP(specUIRec, specUIReq)
	if specUIRec.Code != http.StatusOK || !strings.Contains(specUIRec.Body.String(), "Speculative Loading") {
		t.Fatalf("expected 200 on /admin/speculative-loading, got %d", specUIRec.Code)
	}

	// =========================================================================
	// Suite 2: WordPress 6.5+ Plugin Dependencies (`Requires Plugins`), Cycle Detection,
	// Topological Bulk Activation, Deletion Lock & `/wp-json/wp/v2/plugins`
	// =========================================================================

	// Register parent (`quorum-core`), child (`quorum-analytics` requiring `quorum-core`),
	// and a circular pair (`cycle-alpha` <-> `cycle-beta`)
	for _, sp := range []admin.PluginSpec{
		{
			PluginManifest: admin.PluginManifest{
				Slug:        "quorum-core",
				Name:        "Quorum Core",
				Description: "Foundational consensus primitives.",
				Version:     "1.2.0",
				Author:      "RawGo Labs",
			},
		},
		{
			PluginManifest: admin.PluginManifest{
				Slug:            "quorum-analytics",
				Name:            "Quorum Analytics",
				Description:     "Latency histograms atop Quorum Core.",
				Version:         "1.0.0",
				Author:          "RawGo Labs",
				RequiresPlugins: []string{"quorum-core"},
			},
		},
		{
			PluginManifest: admin.PluginManifest{
				Slug:            "cycle-alpha",
				Name:            "Cycle Alpha",
				Description:     "Circular test plugin A.",
				Version:         "0.1.0",
				RequiresPlugins: []string{"cycle-beta"},
			},
		},
		{
			PluginManifest: admin.PluginManifest{
				Slug:            "cycle-beta",
				Name:            "Cycle Beta",
				Description:     "Circular test plugin B.",
				Version:         "0.1.0",
				RequiresPlugins: []string{"cycle-alpha"},
			},
		},
	} {
		if err := panel.RegisterPlugin(sp); err != nil {
			t.Fatalf("RegisterPlugin(%s): %v", sp.Slug, err)
		}
	}

	// 2a. Cycle detection rejects activating `cycle-alpha` with `ErrPluginDependencyCycle`
	if _, err := panel.ActivatePlugin(ctx, superPr, "cycle-alpha"); !errors.Is(err, admin.ErrPluginDependencyCycle) {
		t.Fatalf("expected ErrPluginDependencyCycle for cycle-alpha, got %v", err)
	}

	// 2b. Activating `quorum-analytics` alone fails while `quorum-core` is inactive
	if _, err := panel.ActivatePlugin(ctx, superPr, "quorum-analytics"); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected ErrConflict activating child before parent, got %v", err)
	}

	// 2c. Deleting inactive `quorum-core` is blocked while installed dependent `quorum-analytics` requires it!
	if err := panel.DeletePlugin(ctx, superPr, "quorum-core"); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected ErrConflict deleting inactive parent required by installed dependent, got %v", err)
	}

	// 2d. Out-of-order `BulkPluginAction("activate-selected", []string{"quorum-analytics", "quorum-core"})`
	// topologically sorts prerequisites first so BOTH plugins activate cleanly in one pass!
	applied, err := panel.BulkPluginAction(ctx, superPr, "activate-selected", []string{"quorum-analytics", "quorum-core"})
	if err != nil || applied != 2 {
		t.Fatalf("expected topological BulkPluginAction to activate 2 plugins cleanly, got applied=%d err=%v", applied, err)
	}
	if !panel.IsPluginActive("", "quorum-core") || !panel.IsPluginActive("", "quorum-analytics") {
		t.Fatalf("expected both quorum-core and quorum-analytics active")
	}

	// 2e. Out-of-order `BulkPluginAction("deactivate-selected", []string{"quorum-core", "quorum-analytics"})`
	// reverses topological order so child deactivates before parent cleanly!
	deactivated, err := panel.BulkPluginAction(ctx, superPr, "deactivate-selected", []string{"quorum-core", "quorum-analytics"})
	if err != nil || deactivated != 2 {
		t.Fatalf("expected reverse-topological BulkPluginAction to deactivate 2 plugins cleanly, got %d err=%v", deactivated, err)
	}

	// 2f. REST `/wp-json/wp/v2/plugins` list + activate `quorum-core` via PUT
	plgListReq := httptest.NewRequest(http.MethodGet, "https://liskov.rawgo.dev/wp-json/wp/v2/plugins", nil)
	plgListReq.Header.Set("Authorization", basicHeader)
	plgListRec := httptest.NewRecorder()
	pubSite.ServeHTTP(plgListRec, plgListReq)
	if plgListRec.Code != http.StatusOK || !strings.Contains(plgListRec.Body.String(), `"quorum-core/quorum-core"`) {
		t.Fatalf("expected 200 on GET /wp/v2/plugins with quorum-core, got %d: %s", plgListRec.Code, plgListRec.Body.String())
	}

	plgActReq := httptest.NewRequest(http.MethodPut, "https://liskov.rawgo.dev/wp-json/wp/v2/plugins/quorum-core", strings.NewReader(`{"status":"active"}`))
	plgActReq.Header.Set("Authorization", basicHeader)
	plgActReq.Header.Set("Content-Type", "application/json")
	plgActRec := httptest.NewRecorder()
	pubSite.ServeHTTP(plgActRec, plgActReq)
	if plgActRec.Code != http.StatusOK || !strings.Contains(plgActRec.Body.String(), `"status":"active"`) {
		t.Fatalf("expected 200 active on PUT /wp/v2/plugins/quorum-core, got %d: %s", plgActRec.Code, plgActRec.Body.String())
	}

	// Verify `/admin/plugin-dependencies` strict-CSP admin screen renders 200
	depUIReq := httptest.NewRequest(http.MethodGet, "/admin/plugin-dependencies", nil)
	depUIRec := httptest.NewRecorder()
	panel.ServeHTTP(depUIRec, depUIReq)
	if depUIRec.Code != http.StatusOK || !strings.Contains(depUIRec.Body.String(), "Plugin Dependencies") {
		t.Fatalf("expected 200 on /admin/plugin-dependencies, got %d", depUIRec.Code)
	}

	// =========================================================================
	// Suite 3: WordPress 6.7+ REST Block Renderer (`/wp/v2/block-renderer/{name}`),
	// Unified Search (`/wp/v2/search`) & Headless Batch API (`/wp-json/batch/v1`)
	// =========================================================================

	// 3a. Dynamic Block Renderer: `POST /wp-json/wp/v2/block-renderer/core/latest-posts` + `core/paragraph` with post_meta binding
	brLatestReq := httptest.NewRequest(http.MethodPost, "https://liskov.rawgo.dev/wp-json/wp/v2/block-renderer/core/latest-posts",
		strings.NewReader(`{"attributes":{"post_type":"post","posts_per_page":"3"}}`))
	brLatestReq.Header.Set("Authorization", basicHeader)
	brLatestReq.Header.Set("Content-Type", "application/json")
	brLatestRec := httptest.NewRecorder()
	pubSite.ServeHTTP(brLatestRec, brLatestReq)
	if brLatestRec.Code != http.StatusOK || !strings.Contains(brLatestRec.Body.String(), "Viewstamped Replication Revisited") {
		t.Fatalf("expected 200 rendered latest-posts containing seeded post title, got %d: %s", brLatestRec.Code, brLatestRec.Body.String())
	}

	brBoundReq := httptest.NewRequest(http.MethodPost, "https://liskov.rawgo.dev/wp-json/wp/v2/block-renderer/core/paragraph",
		strings.NewReader(`{"post_id":"`+pubPost.ID+`","attributes":{"content":"placeholder","bind:text":"post-meta:doi"}}`))
	brBoundReq.Header.Set("Authorization", basicHeader)
	brBoundReq.Header.Set("Content-Type", "application/json")
	brBoundRec := httptest.NewRecorder()
	pubSite.ServeHTTP(brBoundRec, brBoundReq)
	if brBoundRec.Code != http.StatusOK || !strings.Contains(brBoundRec.Body.String(), "10.1145/vrr-2012") {
		t.Fatalf("expected 200 rendered paragraph bound to post-meta doi, got %d: %s", brBoundRec.Code, brBoundRec.Body.String())
	}

	// 3b. Unified `/wp-json/wp/v2/search` across `type=post`, `type=term`, and `type=post-format`
	for _, tc := range []struct {
		query string
		want  string
	}{
		{"?type=post&search=Viewstamped", "Viewstamped Replication Revisited"},
		{"?type=term&subtype=category&search=Consensus", "Distributed Consensus"},
		{"?type=post-format&search=aside", "Aside"},
	} {
		sReq := httptest.NewRequest(http.MethodGet, "https://liskov.rawgo.dev/wp-json/wp/v2/search"+tc.query, nil)
		sReq.Header.Set("X-Anon", "1")
		sRec := httptest.NewRecorder()
		pubSite.ServeHTTP(sRec, sReq)
		if sRec.Code != http.StatusOK || !strings.Contains(sRec.Body.String(), tc.want) {
			t.Fatalf("GET /wp/v2/search%s: expected %q in %d response: %s", tc.query, tc.want, sRec.Code, sRec.Body.String())
		}
	}

	// 3c. `POST /wp-json/batch/v1` executes multi-operation sub-requests (`207 Multi-Status`), blocks nested `/batch/v1`, and enforces `max 25` cap
	batchPayload, _ := json.Marshal(map[string]any{
		"requests": []map[string]any{
			{
				"method": "POST",
				"path":   "/wp/v2/categories",
				"body":   map[string]any{"name": "Byzantine Fault Tolerance", "slug": "bft"},
			},
			{
				"method": "GET",
				"path":   "/wp/v2/search?type=post&search=Viewstamped",
			},
			{
				"method": "POST",
				"path":   "/batch/v1",
				"body":   map[string]any{"requests": []any{}},
			},
		},
	})
	batchReq := httptest.NewRequest(http.MethodPost, "https://liskov.rawgo.dev/wp-json/batch/v1", bytes.NewReader(batchPayload))
	batchReq.Header.Set("Authorization", basicHeader)
	batchReq.Header.Set("Content-Type", "application/json")
	batchRec := httptest.NewRecorder()
	pubSite.ServeHTTP(batchRec, batchReq)
	if batchRec.Code != http.StatusMultiStatus {
		t.Fatalf("expected 207 Multi-Status on /wp-json/batch/v1, got %d: %s", batchRec.Code, batchRec.Body.String())
	}
	var batchResp struct {
		Failed    bool `json:"failed"`
		Responses []struct {
			Status int `json:"status"`
		} `json:"responses"`
	}
	if err := json.Unmarshal(batchRec.Body.Bytes(), &batchResp); err != nil {
		t.Fatalf("unmarshal batch response: %v", err)
	}
	if len(batchResp.Responses) != 3 || batchResp.Responses[0].Status != http.StatusCreated ||
		batchResp.Responses[1].Status != http.StatusOK || batchResp.Responses[2].Status != http.StatusBadRequest || !batchResp.Failed {
		t.Fatalf("unexpected batch sub-statuses (expected [201, 200, 400] with failed=true): %+v", batchResp)
	}

	// Verify >25 sub-requests cap returns 400 `rest_batch_max_items_exceeded`
	oversized := make([]map[string]any, 26)
	for i := range oversized {
		oversized[i] = map[string]any{"method": "GET", "path": "/wp/v2/types"}
	}
	overBytes, _ := json.Marshal(map[string]any{"requests": oversized})
	overReq := httptest.NewRequest(http.MethodPost, "https://liskov.rawgo.dev/wp-json/batch/v1", bytes.NewReader(overBytes))
	overReq.Header.Set("Authorization", basicHeader)
	overReq.Header.Set("Content-Type", "application/json")
	overRec := httptest.NewRecorder()
	pubSite.ServeHTTP(overRec, overReq)
	if overRec.Code != http.StatusBadRequest || !strings.Contains(overRec.Body.String(), "rest_batch_max_items_exceeded") {
		t.Fatalf("expected 400 rest_batch_max_items_exceeded for 26 sub-requests, got %d: %s", overRec.Code, overRec.Body.String())
	}
}
