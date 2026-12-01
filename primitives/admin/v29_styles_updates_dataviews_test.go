package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV29SectionStylesUpdatesChecksumsAndDataViews(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v29_super",
		Name:         "Barbara Liskov",
		Email:        "liskov@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "CLU Distributed Press",
		SiteURL:    "https://liskov.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v29-styles-updates-dataviews-secret"),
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
		SiteURL: "https://liskov.rawgo.dev",
	})

	restAdmin, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "bliskov",
		Email:       "liskov@rawgo.dev",
		DisplayName: "Barbara Liskov",
		Password:    "DataAbstraction1974!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	rawAppPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, restAdmin.ID, "V29 FSE REST Client")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("bliskov:"+rawAppPW))

	// =========================================================================
	// Suite 1: WordPress 6.6+ Section Styles, Color/Typography Presets,
	// `theme.json` v3 Preset Compiler, Revisions Diff & `/wp-json/wp/v2/global-styles`
	// =========================================================================

	activeTheme := panel.ActiveTheme()
	origStyles := panel.GetThemeGlobalStyles("", activeTheme.ID)

	// Apply independent Colorway Preset (`warm-parchment`) then Typography Preset (`literary-book`)
	afterPal, err := panel.ApplyColorPaletteVariation(ctx, superPr, activeTheme.ID, "warm-parchment")
	if err != nil {
		t.Fatalf("ApplyColorPaletteVariation: %v", err)
	}
	if afterPal.BackgroundColor != "#fdfbf7" || afterPal.PrimaryColor != "#9a3412" {
		t.Fatalf("unexpected palette colors: %+v", afterPal)
	}
	// Verify typography remained intact after palette switch
	if afterPal.FontFamilyBody != origStyles.FontFamilyBody {
		t.Fatalf("expected typography preserved during palette switch, got %q vs %q", afterPal.FontFamilyBody, origStyles.FontFamilyBody)
	}

	afterTypo, err := panel.ApplyTypographyPreset(ctx, superPr, activeTheme.ID, "literary-book")
	if err != nil {
		t.Fatalf("ApplyTypographyPreset: %v", err)
	}
	if afterTypo.BaseFontSize != "1.125rem" || afterTypo.LineHeight != "1.75" {
		t.Fatalf("unexpected typography preset tokens: %+v", afterTypo)
	}
	if afterTypo.BackgroundColor != "#fdfbf7" {
		t.Fatalf("expected palette preserved during typography switch, got %q", afterTypo.BackgroundColor)
	}

	// Save custom Section Style Variation (`.is-style-section-blueprint`)
	secVar, err := panel.SaveTenantSectionStyleVariation(ctx, superPr, activeTheme.ID, admin.SectionStyleVariation{
		Slug:            "blueprint",
		Title:           "Blueprint Surface",
		Description:     "Technical dark cobalt callout section.",
		ColorScheme:     "dark",
		BackgroundColor: "#0c2340",
		SurfaceColor:    "#13335c",
		TextColor:       "#f0f9ff",
		MutedColor:      "#bae6fd",
		PrimaryColor:    "#38bdf8",
		BorderColor:     "#1e4976",
	})
	if err != nil {
		t.Fatalf("SaveTenantSectionStyleVariation: %v", err)
	}
	if secVar.Slug != "blueprint" {
		t.Fatalf("unexpected section style slug: %q", secVar.Slug)
	}

	// Verify compiled `/assets/theme.css` includes `theme.json` v3 presets (`--wp--preset--spacing--50`, `--wp--preset--font-size--x-large`)
	// AND `.is-style-section-blueprint` with paired `color-scheme: only dark`, `background-color`, `color`, and `accent-color`!
	cssRec := httptest.NewRecorder()
	pubSite.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /assets/theme.css status=%d", cssRec.Code)
	}
	cssBody := cssRec.Body.String()
	for _, needle := range []string{
		"--wp--preset--spacing--50:",
		"--wp--preset--font-size--x-large:",
		".is-style-section-dark",
		".is-style-section-blueprint",
		"color-scheme: only dark;",
		"accent-color: var(--wp--preset--color--primary);",
		"text-wrap: balance;",
		"text-wrap: pretty;",
	} {
		if !strings.Contains(cssBody, needle) {
			t.Fatalf("compiled theme.css missing expected V29 rule %q", needle)
		}
	}

	// Verify Revision Diff & REST `/wp-json/wp/v2/global-styles`
	revs := panel.ListThemeRevisions("", activeTheme.ID)
	if len(revs) < 2 {
		t.Fatalf("expected >= 2 theme revisions, got %d", len(revs))
	}
	oldestRev := revs[len(revs)-1]
	diffs, err := panel.DiffThemeRevisions("", activeTheme.ID, oldestRev.RevisionID, "")
	if err != nil {
		t.Fatalf("DiffThemeRevisions: %v", err)
	}
	if len(diffs) == 0 {
		t.Fatalf("expected non-empty token diff between initial palette revision and literary-book typography revision")
	}

	// GET `/wp-json/wp/v2/global-styles/themes/{stylesheet}` & `/variations` & `/revisions`
	gsRec := httptest.NewRecorder()
	pubSite.ServeHTTP(gsRec, httptest.NewRequest(http.MethodGet, "/wp-json/wp/v2/global-styles/themes/"+activeTheme.ID, nil))
	if gsRec.Code != http.StatusOK || !strings.Contains(gsRec.Body.String(), `"section-blueprint"`) {
		t.Fatalf("GET /wp-json/wp/v2/global-styles/themes/%s failed (%d): %s", activeTheme.ID, gsRec.Code, gsRec.Body.String())
	}

	gsVarsRec := httptest.NewRecorder()
	pubSite.ServeHTTP(gsVarsRec, httptest.NewRequest(http.MethodGet, "/wp-json/wp/v2/global-styles/themes/"+activeTheme.ID+"/variations", nil))
	if gsVarsRec.Code != http.StatusOK || !strings.Contains(gsVarsRec.Body.String(), `"warm-parchment"`) {
		t.Fatalf("GET global-styles variations failed (%d): %s", gsVarsRec.Code, gsVarsRec.Body.String())
	}

	gsPutBody, _ := json.Marshal(map[string]any{
		"styles": map[string]any{
			"color": map[string]any{"background": "#f8fafc", "text": "#0f172a"},
		},
	})
	gsPutReq := httptest.NewRequest(http.MethodPut, "/wp-json/wp/v2/global-styles/global-styles-"+activeTheme.ID, bytes.NewReader(gsPutBody))
	gsPutReq.Header.Set("Authorization", basicHeader)
	gsPutReq.Header.Set("Content-Type", "application/json")
	gsPutRec := httptest.NewRecorder()
	pubSite.ServeHTTP(gsPutRec, gsPutReq)
	if gsPutRec.Code != http.StatusOK || !strings.Contains(gsPutRec.Body.String(), `"#f8fafc"`) {
		t.Fatalf("PUT /wp-json/wp/v2/global-styles failed (%d): %s", gsPutRec.Code, gsPutRec.Body.String())
	}

	gsRevRec := httptest.NewRecorder()
	pubSite.ServeHTTP(gsRevRec, httptest.NewRequest(http.MethodGet, "/wp-json/wp/v2/global-styles/global-styles-"+activeTheme.ID+"/revisions", nil))
	if gsRevRec.Code != http.StatusOK || !strings.Contains(gsRevRec.Body.String(), oldestRev.RevisionID) {
		t.Fatalf("GET /wp-json/wp/v2/global-styles/.../revisions failed (%d): %s", gsRevRec.Code, gsRevRec.Body.String())
	}

	// Verify Admin UI `/admin/global-styles` renders cleanly
	gsUIRec := httptest.NewRecorder()
	panel.ServeHTTP(gsUIRec, httptest.NewRequest(http.MethodGet, "/admin/global-styles?diff_rev="+url.QueryEscape(oldestRev.RevisionID), nil))
	if gsUIRec.Code != http.StatusOK || !strings.Contains(gsUIRec.Body.String(), "Blueprint Surface") {
		t.Fatalf("GET /admin/global-styles failed (%d)", gsUIRec.Code)
	}

	// =========================================================================
	// Suite 2: Auto-Updates Policy, SHA-256 Checksum Verifier (`core verify-checksums`),
	// Pre-Upgrade Rollback Snapshots & Drop-Ins Inspector
	// =========================================================================

	// 1. Clean `core verify-checksums` via `Panel.RunCLI`
	var cliOut, cliErr bytes.Buffer
	code := panel.RunCLI(ctx, superPr, []string{"core", "verify-checksums"}, &cliOut, &cliErr)
	if code != 0 || !strings.Contains(cliOut.String(), "Success:") {
		t.Fatalf("CLI core verify-checksums expected exit 0, got %d (out=%q err=%q)", code, cliOut.String(), cliErr.String())
	}

	// 2. Register an upgradable plugin, tamper with a baseline checksum to verify exit code 1, then restore
	if err := panel.RegisterPlugin(admin.PluginSpec{
		Slug:             "citation-indexer",
		Name:             "Citation Indexer",
		Description:      "Indexes academic DOIs and bibliography metadata.",
		Version:          "1.1.0",
		AvailableVersion: "1.2.0",
		HasUpdate:        true,
		Author:           "MIT CSAIL",
	}); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}

	panel.RegisterChecksumBaseline("plugin", "citation-indexer", "citation-indexer/readme.txt", strings.Repeat("0", 64))
	cliOut.Reset()
	cliErr.Reset()
	code = panel.RunCLI(ctx, superPr, []string{"plugin", "verify-checksums", "citation-indexer"}, &cliOut, &cliErr)
	if code != 1 || !strings.Contains(cliErr.String(), "modified") {
		t.Fatalf("expected tampered plugin checksum exit 1, got %d (err=%q)", code, cliErr.String())
	}
	// Clear custom baseline back to canonical
	panel.RegisterChecksumBaseline("plugin", "citation-indexer", "citation-indexer/readme.txt", "")

	// 3. Enable auto-updates via CLI (`plugin auto-updates enable citation-indexer`)
	cliOut.Reset()
	cliErr.Reset()
	code = panel.RunCLI(ctx, superPr, []string{"plugin", "auto-updates", "enable", "citation-indexer"}, &cliOut, &cliErr)
	if code != 0 {
		t.Fatalf("CLI plugin auto-updates enable failed (%d): %s", code, cliErr.String())
	}

	// 4. Test `ApplySafeUpgradeWithRollback`: simulate post-upgrade health probe failure -> automatic rollback to 1.1.0!
	if _, err := panel.SaveAutoUpdatePolicy(ctx, superPr, admin.AutoUpdatePolicy{
		CoreMode:                    "minor",
		AutoRollbackOnHealthFailure: true,
		EmailNotifications:          true,
	}); err != nil {
		t.Fatalf("SaveAutoUpdatePolicy: %v", err)
	}
	_, rolledBack, probeErr := panel.ApplySafeUpgradeWithRollback(ctx, superPr, "plugin", "citation-indexer", func() error {
		return errors.New("synthetic post-upgrade smoke check failure")
	})
	if probeErr == nil || !rolledBack {
		t.Fatalf("expected automatic rollback on failed health probe (rolledBack=%v, err=%v)", rolledBack, probeErr)
	}
	plgsAfterRollback, _ := panel.ListPlugins("", "upgrade", "")
	foundStillNeedsUpgrade := false
	for _, pl := range plgsAfterRollback {
		if pl.Slug == "citation-indexer" && pl.Version == "1.1.0" && pl.HasUpdate {
			foundStillNeedsUpgrade = true
		}
	}
	if !foundStillNeedsUpgrade {
		t.Fatalf("expected citation-indexer rolled back to v1.1.0 with HasUpdate=true")
	}

	// 5. RunDueAutoUpdates succeeds cleanly when healthy
	upPlgs, _, snapID, err := panel.RunDueAutoUpdates(ctx, superPr)
	if err != nil || upPlgs != 1 || snapID == "" {
		t.Fatalf("RunDueAutoUpdates expected 1 updated plugin & snapshot ID, got plugins=%d snap=%q err=%v", upPlgs, snapID, err)
	}

	// 6. Drop-Ins Inspector & `/admin/update-core` UI
	dropIns := panel.InspectDropInsAndMUPlugins("")
	if len(dropIns) < 4 {
		t.Fatalf("expected >= 4 built-in drop-in descriptors, got %d", len(dropIns))
	}
	updCoreRec := httptest.NewRecorder()
	panel.ServeHTTP(updCoreRec, httptest.NewRequest(http.MethodGet, "/admin/update-core", nil))
	if updCoreRec.Code != http.StatusOK ||
		!strings.Contains(updCoreRec.Body.String(), "SHA-256 Checksum Integrity Verifier") ||
		!strings.Contains(updCoreRec.Body.String(), "object-cache.php") {
		t.Fatalf("GET /admin/update-core missing V29 sections (%d)", updCoreRec.Code)
	}

	// =========================================================================
	// Suite 3: WordPress 6.7+ Block Hooks, Plugin Template Registration
	// (`RegisterBlockTemplate` + `/wp-json/wp/v2/templates`) & DataViews
	// =========================================================================

	// 1. Register Block Hooks on `template_part:header`, `core/post-content`, and `core/navigation`
	if err := panel.RegisterBlockHook(admin.BlockHookSpec{
		ID:           "breaking-alert-banner",
		Title:        "Breaking Research Banner",
		AnchorTarget: "template_part:header",
		Position:     "after",
		Block:        admin.ContentBlock{Type: "callout", Tone: "info", Text: "Symposium CFP closes Friday at 23:59 UTC."},
	}); err != nil {
		t.Fatalf("RegisterBlockHook header: %v", err)
	}
	if err := panel.RegisterBlockHook(admin.BlockHookSpec{
		ID:           "nav-subscribe-cta",
		Title:        "Subscribe Nav CTA",
		AnchorTarget: "core/navigation",
		Position:     "last_child",
		MenuItem:     &admin.MenuItem{ID: "sub-cta", Label: "Subscribe", URL: "/feed.xml"},
	}); err != nil {
		t.Fatalf("RegisterBlockHook navigation: %v", err)
	}

	// 2. Register Plugin Block Template (`RegisterBlockTemplate`)
	if err := panel.RegisterBlockTemplate(admin.PluginBlockTemplateSpec{
		Slug:        "paper-dossier",
		PluginSlug:  "citation-indexer",
		Title:       "Research Paper Dossier",
		Description: "Plugin-supplied academic paper layout with peer-review framing.",
		Kind:        "template",
		PostTypes:   []string{"post", "page"},
		HTML:        `<div class="plugin-paper-dossier"><div class="dossier-badge">Peer-Reviewed Dossier</div>{{content}}</div>`,
	}); err != nil {
		t.Fatalf("RegisterBlockTemplate: %v", err)
	}

	// Create a published post using BOTH a Section Style (`Attrs["section_style"] = "blueprint"`) AND `layout_template = "paper-dossier"`!
	postA, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Byzantine Fault Tolerance in Practical Systems",
		Slug:   "bft-practical-systems",
		Status: admin.StatusPublished,
		Fields: admin.Record{"layout_template": "paper-dossier"},
		Blocks: []admin.ContentBlock{
			{Type: "callout", Tone: "info", Text: "Safety and liveness hold with 3f+1 replicas.", Attrs: map[string]string{"section_style": "blueprint"}},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent postA: %v", err)
	}
	postB, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Viewstamped Replication Revisited",
		Slug:   "viewstamped-replication",
		Status: admin.StatusDraft,
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Primary-backup state machine replication without disk writes."}},
	})
	if err != nil {
		t.Fatalf("SaveContent postB: %v", err)
	}

	// Render public postA and verify:
	// - Plugin template `plugin-paper-dossier` wrapper rendered!
	// - Section style `.is-style-section-blueprint` wrapper rendered!
	// - Header Block Hook `breaking-alert-banner` AND Navigation Block Hook `Subscribe` rendered!
	pubPostRec := httptest.NewRecorder()
	pubSite.ServeHTTP(pubPostRec, httptest.NewRequest(http.MethodGet, "/posts/"+postA.Slug, nil))
	if pubPostRec.Code != http.StatusOK {
		t.Fatalf("GET /posts/%s status=%d", postA.Slug, pubPostRec.Code)
	}
	pubHTML := pubPostRec.Body.String()
	for _, want := range []string{
		"plugin-paper-dossier",
		"is-style-section-blueprint",
		"Symposium CFP closes Friday at 23:59 UTC.",
		"Subscribe",
	} {
		if !strings.Contains(pubHTML, want) {
			t.Fatalf("public post HTML missing %q:\n%s", want, pubHTML)
		}
	}

	// Opt out of `breaking-alert-banner` via `SetBlockHookIgnored` (`ignoredHookedBlocks`) and verify it disappears!
	if err := panel.SetBlockHookIgnored(ctx, superPr, "template_part:header", "breaking-alert-banner", true); err != nil {
		t.Fatalf("SetBlockHookIgnored: %v", err)
	}
	pubPostAfterIgnore := httptest.NewRecorder()
	pubSite.ServeHTTP(pubPostAfterIgnore, httptest.NewRequest(http.MethodGet, "/posts/"+postA.Slug, nil))
	if strings.Contains(pubPostAfterIgnore.Body.String(), "Symposium CFP closes Friday at 23:59 UTC.") {
		t.Fatalf("expected opted-out Block Hook to be omitted from public render")
	}

	// 3. Verify REST `/wp-json/wp/v2/templates` exposes `citation-indexer//paper-dossier`, user override, and DELETE reset to plugin default!
	tplListRec := httptest.NewRecorder()
	pubSite.ServeHTTP(tplListRec, httptest.NewRequest(http.MethodGet, "/wp-json/wp/v2/templates?per_page=50", nil))
	if tplListRec.Code != http.StatusOK || !strings.Contains(tplListRec.Body.String(), `"citation-indexer//paper-dossier"`) {
		t.Fatalf("GET /wp-json/wp/v2/templates missing plugin template (%d): %s", tplListRec.Code, tplListRec.Body.String())
	}

	// Customize `paper-dossier` via PUT, then reset via DELETE back to plugin default
	tplPutBody, _ := json.Marshal(map[string]any{
		"content": `<div class="custom-dossier-override">{{content}}</div>`,
	})
	tplPutReq := httptest.NewRequest(http.MethodPut, "/wp-json/wp/v2/templates/citation-indexer//paper-dossier", bytes.NewReader(tplPutBody))
	tplPutReq.Header.Set("Authorization", basicHeader)
	tplPutReq.Header.Set("Content-Type", "application/json")
	tplPutRec := httptest.NewRecorder()
	pubSite.ServeHTTP(tplPutRec, tplPutReq)
	if tplPutRec.Code != http.StatusOK || !strings.Contains(tplPutRec.Body.String(), `"source":"custom"`) {
		t.Fatalf("PUT /wp-json/wp/v2/templates/... failed (%d): %s", tplPutRec.Code, tplPutRec.Body.String())
	}

	tplDelReq := httptest.NewRequest(http.MethodDelete, "/wp-json/wp/v2/templates/citation-indexer//paper-dossier", nil)
	tplDelReq.Header.Set("Authorization", basicHeader)
	tplDelRec := httptest.NewRecorder()
	pubSite.ServeHTTP(tplDelRec, tplDelReq)
	if tplDelRec.Code != http.StatusOK || !strings.Contains(tplDelRec.Body.String(), `"source":"plugin"`) {
		t.Fatalf("DELETE reset /wp-json/wp/v2/templates/... failed (%d): %s", tplDelRec.Code, tplDelRec.Body.String())
	}

	// 4. DataViews UI, Saved Custom Views & Multi-Row Bulk Quick-Edit (`/admin/dataviews`)
	savedDV, err := panel.SaveDataView(ctx, superPr, admin.SavedDataView{
		Name:          "Compact Grid Review",
		Dataset:       "cms:post",
		Layout:        "grid",
		Density:       "compact",
		SortField:     "title",
		SortDir:       "asc",
		HiddenColumns: []string{"category"},
	})
	if err != nil {
		t.Fatalf("SaveDataView: %v", err)
	}

	dvRec := httptest.NewRecorder()
	panel.ServeHTTP(dvRec, httptest.NewRequest(http.MethodGet, "/admin/dataviews?dataset=cms:post&view="+url.QueryEscape(savedDV.ID), nil))
	if dvRec.Code != http.StatusOK {
		t.Fatalf("GET /admin/dataviews status=%d", dvRec.Code)
	}
	dvHTML := dvRec.Body.String()
	for _, want := range []string{
		`role="toolbar"`,
		`focusgroup="toolbar wrap"`,
		`command="--sort"`,
		`aria-sort="ascending"`,
		`data-density="compact"`,
		`data-layout="grid"`,
		"Byzantine Fault Tolerance in Practical Systems",
	} {
		if !strings.Contains(dvHTML, want) {
			t.Fatalf("DataViews HTML missing %q", want)
		}
	}

	// Bulk Quick-Edit `postB` from `draft` -> `published` via POST `/admin/dataviews`
	bulkForm := url.Values{
		"_csrf":       {csrf},
		"_intent":     {"bulk_quick_edit"},
		"dataset":     {"cms:post"},
		"bulk_status": {"published"},
		"row_ids":     {postB.ID},
	}
	bulkReq := httptest.NewRequest(http.MethodPost, "/admin/dataviews", strings.NewReader(bulkForm.Encode()))
	bulkReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bulkRec := httptest.NewRecorder()
	panel.ServeHTTP(bulkRec, bulkReq)
	if bulkRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/dataviews bulk_quick_edit status=%d", bulkRec.Code)
	}
	updatedB, _, err := panel.GetContent("", "post", postB.ID)
	if err != nil || updatedB.Status != admin.StatusPublished {
		t.Fatalf("expected postB bulk-updated to published, got status=%q err=%v", updatedB.Status, err)
	}
}
