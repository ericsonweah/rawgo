package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV28InteractivityBlocksWPNavigationAndRunCLI(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v28_super",
		Name:         "Grace Hopper",
		Email:        "hopper@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "Compiler Systems Journal",
		SiteURL:    "https://hopper.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v28-interactivity-navigation-cli-secret"),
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

	csrf := panel.IssueCSRFToken(superPr)
	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://hopper.rawgo.dev",
	})

	cliAdmin, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "ghopper",
		Email:       "hopper@rawgo.dev",
		DisplayName: "Grace Hopper",
		Password:    "FlowMaticCompiler1955!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	rawAppPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, cliAdmin.ID, "Navigation REST Client")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("ghopper:"+rawAppPW))

	// =========================================================================
	// 1. Interactivity Directives (`data-wp-interactive`), Block Variations, Accordion, Tabs, Query Loop & Lightbox
	// =========================================================================
	jsReq := httptest.NewRequest(http.MethodGet, "/assets/interactivity.js", nil)
	jsReq.Header.Set("X-Anon", "1")
	jsRR := httptest.NewRecorder()
	pubSite.ServeHTTP(jsRR, jsReq)
	if jsRR.Code != http.StatusOK || !strings.Contains(jsRR.Header().Get("Content-Type"), "javascript") || !strings.Contains(jsRR.Body.String(), "RawGoWPInteractivity") {
		t.Fatalf("GET /assets/interactivity.js failed: code=%d ct=%q", jsRR.Code, jsRR.Header().Get("Content-Type"))
	}

	compilersCat, err := panel.CreateTerm(ctx, superPr, "category", "Compilers", "compilers", "", "")
	if err != nil {
		t.Fatalf("CreateTerm: %v", err)
	}
	if _, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:   "A-0 Linker Architecture",
		Slug:    "a0-linker-architecture",
		Excerpt: "Subroutine catalog on https://staging.hopper.example/docs",
		Status:  admin.StatusPublished,
		TermIDs: []string{compilersCat.ID},
		Fields: map[string]any{
			"mirror_url": "https://staging.hopper.example/mirror",
		},
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Reference manual hosted at https://staging.hopper.example/manual."},
		},
	}); err != nil {
		t.Fatalf("SaveContent sample post: %v", err)
	}

	queryBlk, ok := panel.InstantiateBlockVariation("query_loop", "post-grid-3col")
	if !ok {
		t.Fatalf("expected built-in query_loop:post-grid-3col variation")
	}

	hubPage, err := panel.SaveContent(ctx, superPr, "page", "", admin.ContentInput{
		Title:  "Interactive Documentation Hub",
		Slug:   "interactive-hub",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{
				Type:  "wp_accordion",
				Text:  "Compiler FAQ",
				Items: []string{"What is A-0? :: The first symbolic linker-loader.", "What is FLOW-MATIC? :: English-like data processing compiler."},
			},
			{
				Type:    "wp_tabs",
				Text:    "Target Instruction Sets",
				Headers: []string{"UNIVAC I", "COBOL-60"},
				Items:   []string{"Decimal 12-character word architecture.", "Portable business data division specification."},
			},
			{
				Type:    "wp_lightbox_image",
				URL:     "/media/univac-console.png",
				Alt:     "UNIVAC I operator console",
				Caption: "Figure 1: UNIVAC I console",
			},
			queryBlk,
		},
	})
	if err != nil {
		t.Fatalf("SaveContent hubPage: %v", err)
	}
	_ = hubPage

	hubReq := httptest.NewRequest(http.MethodGet, "/interactive-hub", nil)
	hubReq.Header.Set("X-Anon", "1")
	hubRR := httptest.NewRecorder()
	pubSite.ServeHTTP(hubRR, hubReq)
	hubHTML := hubRR.Body.String()
	for _, snippet := range []string{
		`data-wp-interactive="core/accordion"`,
		`command="--toggle-all"`,
		`data-wp-interactive="core/tabs"`,
		`focusgroup="tablist nomemory"`,
		`hidden="until-found"`,
		`data-wp-interactive="core/image"`,
		`command="show-modal"`,
		`<dialog id="wp-lightbox-dialog" class="wp-lightbox-dialog" closedby="any"`,
		`data-wp-interactive="core/query"`,
		`data-wp-filter-term="compilers"`,
		`A-0 Linker Architecture`,
		`/assets/interactivity.js`,
	} {
		if !strings.Contains(hubHTML, snippet) {
			t.Fatalf("GET /interactive-hub missing expected interactive markup %q\nBody:\n%s", snippet, hubHTML)
		}
	}
	if strings.Contains(hubHTML, `role="dialog"`) || strings.Contains(hubHTML, `aria-modal=`) {
		t.Fatalf("native modal <dialog> must not emit redundant role=dialog or aria-modal")
	}

	// =========================================================================
	// 2. `wp_navigation` Block Menus, Classic-to-Block Sync & `/wp-json/wp/v2/navigation`
	// =========================================================================
	if _, err := panel.SaveMenu(ctx, superPr, "primary_header", "Classic Header Menu", []admin.MenuItem{
		{ID: "m1", Label: "Home", URL: "/"},
		{
			ID:    "m2",
			Label: "Documentation",
			URL:   "/interactive-hub",
			Children: []admin.MenuItem{
				{ID: "m2_1", Label: "Compilers Archive", URL: "/category/compilers"},
			},
		},
	}); err != nil {
		t.Fatalf("SaveMenu: %v", err)
	}

	syncedNav, err := panel.ImportClassicMenuToWPNavigation(ctx, superPr, "primary_header", "primary")
	if err != nil {
		t.Fatalf("ImportClassicMenuToWPNavigation: %v", err)
	}
	if syncedNav.Location != "primary" || len(syncedNav.Items) != 2 {
		t.Fatalf("unexpected imported wp_navigation: %+v", syncedNav)
	}

	// Public header renders responsive `popovertarget` toggle + `<button class="wp-nav-submenu-toggle">`
	navCheckRR := httptest.NewRecorder()
	navCheckReq := httptest.NewRequest(http.MethodGet, "/interactive-hub", nil)
	navCheckReq.Header.Set("X-Anon", "1")
	pubSite.ServeHTTP(navCheckRR, navCheckReq)
	navPageHTML := navCheckRR.Body.String()
	if !strings.Contains(navPageHTML, `popovertarget="wp-primary-nav-list"`) ||
		!strings.Contains(navPageHTML, `class="wp-nav-submenu-toggle"`) ||
		!strings.Contains(navPageHTML, "Compilers Archive") {
		t.Fatalf("expected responsive wp_navigation with submenu button in public header, got:\n%s", navPageHTML)
	}

	// Update `wp_navigation` via REST `/wp-json/wp/v2/navigation/{id}`
	navUpdatePayload, _ := json.Marshal(map[string]any{
		"title":   "Updated Block Header",
		"content": "Home | /\nSpecs | /interactive-hub\n  - Release Notes | /a0-linker-architecture",
	})
	navRestReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/navigation/"+syncedNav.ID, bytes.NewReader(navUpdatePayload))
	navRestReq.Header.Set("Authorization", basicHeader)
	navRestReq.Header.Set("Content-Type", "application/json")
	navRestRR := httptest.NewRecorder()
	pubSite.ServeHTTP(navRestRR, navRestReq)
	if navRestRR.Code != http.StatusOK || !strings.Contains(navRestRR.Body.String(), `"version":2`) {
		t.Fatalf("REST update /wp/v2/navigation failed: code=%d body=%s", navRestRR.Code, navRestRR.Body.String())
	}

	navUIRR := httptest.NewRecorder()
	panel.ServeHTTP(navUIRR, httptest.NewRequest(http.MethodGet, "/admin/navigation", nil))
	if navUIRR.Code != http.StatusOK || !strings.Contains(navUIRR.Body.String(), "Updated Block Header") {
		t.Fatalf("GET /admin/navigation failed: code=%d", navUIRR.Code)
	}

	// =========================================================================
	// 3. Transport-Agnostic WP-CLI Runner (`Panel.RunCLI`) & Dry-Run `search-replace`
	// =========================================================================
	runCLI := func(args ...string) (int, string, string) {
		t.Helper()
		var outB, errB bytes.Buffer
		code := panel.RunCLI(ctx, superPr, args, &outB, &errB)
		return code, strings.TrimSpace(outB.String()), strings.TrimSpace(errB.String())
	}

	// 3a. `wp post create --porcelain` & `wp post list --format=json`
	code, newPostID, errStr := runCLI("wp", "post", "create", "--post_title=COBOL Specification", "--post_content=Hosted on https://staging.hopper.example/cobol", "--post_status=publish", "--porcelain")
	if code != 0 || newPostID == "" {
		t.Fatalf("wp post create failed: code=%d id=%q err=%q", code, newPostID, errStr)
	}
	code, listJSON, _ := runCLI("post", "list", "--format=json")
	if code != 0 || !strings.Contains(listJSON, "COBOL Specification") {
		t.Fatalf("wp post list --format=json failed: code=%d out=%s", code, listJSON)
	}

	// 3b. `wp option update` & `wp option get`
	if c, _, e := runCLI("option", "update", "general.tagline", "Zero-Dependency Go Publishing"); c != 0 {
		t.Fatalf("wp option update failed: %s", e)
	}
	if c, gotOpt, _ := runCLI("option", "get", "general.tagline"); c != 0 || gotOpt != "Zero-Dependency Go Publishing" {
		t.Fatalf("wp option get mismatch: code=%d val=%q", c, gotOpt)
	}

	// 3c. `wp search-replace --dry-run` (verifies zero mutation) followed by live `wp search-replace`
	_, _ = panel.SaveSyncedBlock(ctx, superPr, admin.SyncedBlockInput{
		Title:       "Staging Footer CTA",
		Slug:        "staging-footer-cta",
		ContentText: "Mirror: https://staging.hopper.example/cta",
	})

	code, dryJSON, errStr := runCLI("search-replace", "https://staging.hopper.example", "https://hopper.rawgo.dev", "--dry-run", "--format=json")
	if code != 0 {
		t.Fatalf("wp search-replace --dry-run failed: code=%d err=%s", code, errStr)
	}
	var dryRep admin.SearchReplaceReport
	if err := json.Unmarshal([]byte(dryJSON), &dryRep); err != nil || !dryRep.DryRun || dryRep.TotalReplacements < 4 {
		t.Fatalf("unexpected dry-run report: err=%v rep=%+v raw=%s", err, dryRep, dryJSON)
	}
	// Verify dry-run did NOT mutate COBOL post yet
	cobolBefore, _, _ := panel.GetContent("", "post", newPostID)
	if !strings.Contains(cobolBefore.RenderedHTML, "https://staging.hopper.example/cobol") {
		t.Fatalf("dry-run must not mutate content! html=%s", cobolBefore.RenderedHTML)
	}

	// Execute live `search-replace`
	code, liveOut, errStr := runCLI("search-replace", "https://staging.hopper.example", "https://hopper.rawgo.dev")
	if code != 0 || !strings.Contains(liveOut, "Success:") {
		t.Fatalf("live search-replace failed: code=%d out=%q err=%q", code, liveOut, errStr)
	}
	cobolAfter, _, _ := panel.GetContent("", "post", newPostID)
	if !strings.Contains(cobolAfter.RenderedHTML, "https://hopper.rawgo.dev/cobol") {
		t.Fatalf("expected live search-replace to update post blocks, got: %s", cobolAfter.RenderedHTML)
	}
	sbAfter, _ := panel.GetSyncedBlock("", "staging-footer-cta")
	if len(sbAfter.Blocks) == 0 || !strings.Contains(sbAfter.Blocks[0].Text, "https://hopper.rawgo.dev/cta") {
		t.Fatalf("expected live search-replace to update synced block, got: %+v", sbAfter)
	}

	// 3d. `/admin/tools/search-replace` web console executes `run_cli`
	cliForm := url.Values{
		"_csrf":        {csrf},
		"form_action":  {"run_cli"},
		"cli_command":  {"plugin list --format=csv"},
	}
	cliReq := httptest.NewRequest(http.MethodPost, "/admin/tools/search-replace", strings.NewReader(cliForm.Encode()))
	cliReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cliRR := httptest.NewRecorder()
	panel.ServeHTTP(cliRR, cliReq)
	if cliRR.Code != http.StatusOK || !strings.Contains(cliRR.Body.String(), "name,status,version") {
		t.Fatalf("POST /admin/tools/search-replace run_cli failed: code=%d", cliRR.Code)
	}
}
