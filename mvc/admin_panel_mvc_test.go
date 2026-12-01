package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/access"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestMVCAdminPanelUnifiedBackOfficeAndCMSStudioEndToEnd(t *testing.T) {
	// 1. Verify "admin" v0.5.0 is listed in mvc.IntegratedPrimitives().
	foundAdmin := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "admin" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/admin" && p.Version == "v0.5.0" {
			foundAdmin = true
			break
		}
	}
	if !foundAdmin {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/admin v0.5.0 in mvc.IntegratedPrimitives()")
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "MVCUnifiedAdmin")
	cfg.Set("APP_ENV", "production")
	cfg.Set("APP_SECRET", "mvc-unified-admin-secret-key-2026-test")
	cfg.Set("DATA_DIR", t.TempDir())

	principals := map[string]*security.Principal{
		"u_chief": {
			ID:    "u_chief",
			Roles: []string{"admin"},
			Attributes: map[string]string{
				"tenant_id": "tenant_mvc",
			},
		},
	}

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return principals[userID], nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if app.AdminPanel == nil {
		t.Fatalf("expected app.AdminPanel initialized on mvc.App")
	}

	// 2. Register an AdminResourceSpec on app.AdminResources and verify it automatically mirrors to app.AdminPanel!
	err = app.AdminResources.Register(mvc.AdminResourceSpec{
		Slug:               "customers",
		Title:              "Enterprise Customers",
		Collection:         "customers",
		AllowedFields:      []string{"company", "contact_email", "tier"},
		SearchableFields:   []string{"company", "contact_email"},
		SortableFields:     []string{"company", "tier"},
		RequiredPermission: "admin.customers",
		TenantScoped:       true,
		ConfirmDelete:      true,
	})
	if err != nil {
		t.Fatalf("AdminResources.Register: %v", err)
	}
	if _, ok := app.AdminPanel.LookupResource("customers"); !ok {
		t.Fatalf("expected AdminResources.Register to sync 'customers' resource onto app.AdminPanel")
	}

	_ = app.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "admin",
		TenantID:    "tenant_mvc",
		Permissions: []string{"*"},
	})
	_ = app.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra_chief",
		TenantID:  "tenant_mvc",
		SubjectID: "u_chief",
		Role:      "admin",
	})

	tok, err := app.TokenSigner.Sign("u_chief", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}

	// Create record via legacy /admin/api/resources/customers and verify upgraded HTML shell at /admin/resources/customers renders it!
	createBody := `{"company":"Initech Systems","contact_email":"ops@initech.example","tier":"enterprise"}`
	cReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/customers", strings.NewReader(createBody))
	cReq.Header.Set("Authorization", "Bearer "+tok)
	cReq.Header.Set("Content-Type", "application/json")
	cRec := httptest.NewRecorder()
	app.Router.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/api/resources/customers failed (%d): %s", cRec.Code, cRec.Body.String())
	}

	htmlReq := httptest.NewRequest(http.MethodGet, "/admin/resources/customers", nil)
	htmlReq.Header.Set("Authorization", "Bearer "+tok)
	htmlRec := httptest.NewRecorder()
	app.Router.ServeHTTP(htmlRec, htmlReq)
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), "Initech Systems") || !strings.Contains(htmlRec.Body.String(), "Command Palette") {
		t.Fatalf("GET /admin/resources/customers did not render upgraded AdminPanel shell (%d): %s", htmlRec.Code, htmlRec.Body.String())
	}

	// 3. CMS Block Publishing, Revisions, Rollback & Scheduled Publishing via MVC Operation
	cmsCreate := `{
		"id": "post_mvc_1",
		"title": "Full-Stack Go Without Dependencies",
		"excerpt": "Composed from 301 independent primitives.",
		"blocks": [
			{"id": "b1", "type": "heading", "level": 2, "text": "Architecture"},
			{"id": "b2", "type": "paragraph", "text": "Server-rendered baseline with progressive ESM."},
			{"id": "b3", "type": "wasi_metric_card", "text": "MVC WASI Verified", "attrs": {"input": "7"}}
		]
	}`
	cmsReq := httptest.NewRequest(http.MethodPost, "/admin/api/cms/post", strings.NewReader(cmsCreate))
	cmsReq.Header.Set("Authorization", "Bearer "+tok)
	cmsReq.Header.Set("Content-Type", "application/json")
	cmsRec := httptest.NewRecorder()
	app.Router.ServeHTTP(cmsRec, cmsReq)
	if cmsRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/api/cms/post failed (%d): %s", cmsRec.Code, cmsRec.Body.String())
	}
	if !strings.Contains(cmsRec.Body.String(), "Computed=170") {
		t.Fatalf("expected WASI-sandboxed custom block Computed=170 in rendered HTML, got: %s", cmsRec.Body.String())
	}

	// Verify V2 shareable signed Theme Preview token works without requiring an Authorization header
	chiefPr := &rawadmin.Principal{ID: "u_chief", TenantID: "tenant_mvc", IsSuperAdmin: true}
	prevTok, err := app.AdminPanel.IssuePreviewToken(chiefPr, "post", "post_mvc_1", "midnight-ops", 0, 15*time.Minute)
	if err != nil {
		t.Fatalf("IssuePreviewToken: %v", err)
	}
	prevReq := httptest.NewRequest(http.MethodGet, "/admin/preview?token="+prevTok, nil)
	prevRec := httptest.NewRecorder()
	app.Router.ServeHTTP(prevRec, prevReq)
	if prevRec.Code != http.StatusOK || !strings.Contains(prevRec.Body.String(), "Midnight Sovereign Ops") {
		t.Fatalf("GET /admin/preview failed (%d): %s", prevRec.Code, prevRec.Body.String())
	}

	// Verify V2 Peritext + MoveTree CRDT collaborative editing endpoint on mvc.App
	collabReq := httptest.NewRequest(http.MethodPost, "/admin/api/cms/post/post_mvc_1/collab", strings.NewReader(`{"kind":"insert_text","block_id":"b2","index":0,"text":"Live CRDT: "}`))
	collabReq.Header.Set("Authorization", "Bearer "+tok)
	collabReq.Header.Set("Content-Type", "application/json")
	collabRec := httptest.NewRecorder()
	app.Router.ServeHTTP(collabRec, collabReq)
	if collabRec.Code != http.StatusOK || !strings.Contains(collabRec.Body.String(), "Live CRDT: ") {
		t.Fatalf("POST /admin/api/cms/post/post_mvc_1/collab failed (%d): %s", collabRec.Code, collabRec.Body.String())
	}

	past := time.Now().UTC().Add(-30 * time.Second).Format(time.RFC3339)
	trReq := httptest.NewRequest(http.MethodPost, "/admin/api/cms/post/post_mvc_1/transition", strings.NewReader(`{"status":"scheduled","publish_at":"`+past+`"}`))
	trReq.Header.Set("Authorization", "Bearer "+tok)
	trReq.Header.Set("Content-Type", "application/json")
	trRec := httptest.NewRecorder()
	app.Router.ServeHTTP(trRec, trReq)
	if trRec.Code != http.StatusOK {
		t.Fatalf("transition scheduled failed (%d): %s", trRec.Code, trRec.Body.String())
	}

	pubOut, err := app.ExecuteOperation(ctx, "admin.cms.publish_scheduled", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation admin.cms.publish_scheduled: %v", err)
	}
	if m, _ := pubOut.(map[string]any); m["published_count"] != 1 {
		t.Fatalf("expected published_count=1, got %+v", pubOut)
	}

	// 4. Media Library upload with automatic app.Images + app.Storage thumbnail derivative
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	img.Set(10, 10, color.RGBA{R: 10, G: 120, B: 220, A: 255})
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("alt_text", "Hero banner")
	fw, _ := mw.CreateFormFile("file", "hero.png")
	_, _ = fw.Write(pngBuf.Bytes())
	_ = mw.Close()

	mReq := httptest.NewRequest(http.MethodPost, "/admin/api/media", &mpBuf)
	mReq.Header.Set("Authorization", "Bearer "+tok)
	mReq.Header.Set("Content-Type", mw.FormDataContentType())
	mRec := httptest.NewRecorder()
	app.Router.ServeHTTP(mRec, mReq)
	if mRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/api/media failed (%d): %s", mRec.Code, mRec.Body.String())
	}
	var mRes struct {
		Item rawadmin.MediaItem `json:"item"`
	}
	_ = json.Unmarshal(mRec.Body.Bytes(), &mRes)
	if !strings.HasPrefix(mRes.Item.ThumbURL, "/_rawgo/admin/thumbs/") {
		t.Fatalf("expected MVC thumbnail URL, got %+v", mRes.Item)
	}

	// 5. Verify V3 Headless Delivery ETag/304, RSS 2.0 Feed, and Static Site Export Operation
	dlvTok, err := app.AdminPanel.IssueDeliveryToken(chiefPr, "mvc-edge", []string{"post"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueDeliveryToken: %v", err)
	}
	dlvReq := httptest.NewRequest(http.MethodGet, "/admin/delivery/content/post", nil)
	dlvReq.Header.Set("Authorization", "Bearer "+dlvTok)
	dlvRec := httptest.NewRecorder()
	app.Router.ServeHTTP(dlvRec, dlvReq)
	if dlvRec.Code != http.StatusOK || dlvRec.Header().Get("ETag") == "" {
		t.Fatalf("GET /admin/delivery/content/post failed (%d): %s", dlvRec.Code, dlvRec.Body.String())
	}
	condDlvReq := httptest.NewRequest(http.MethodGet, "/admin/delivery/content/post", nil)
	condDlvReq.Header.Set("Authorization", "Bearer "+dlvTok)
	condDlvReq.Header.Set("If-None-Match", dlvRec.Header().Get("ETag"))
	condDlvRec := httptest.NewRecorder()
	app.Router.ServeHTTP(condDlvRec, condDlvReq)
	if condDlvRec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on conditional MVC delivery request, got %d", condDlvRec.Code)
	}

	rssRec := httptest.NewRecorder()
	app.Router.ServeHTTP(rssRec, httptest.NewRequest(http.MethodGet, "/admin/feeds/rss.xml?tenant_id=tenant_mvc", nil))
	if rssRec.Code != http.StatusOK || !strings.Contains(rssRec.Body.String(), "<rss version=\"2.0\"") {
		t.Fatalf("GET /admin/feeds/rss.xml failed (%d): %s", rssRec.Code, rssRec.Body.String())
	}

	staticOutDir := t.TempDir()
	expRes, err := app.ExecuteOperation(ctx, "admin.cms.export_static", map[string]any{
		"site_url":   "https://mvc.rawgo.example",
		"tenant_id":  "tenant_mvc",
		"output_dir": staticOutDir,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation admin.cms.export_static: %v", err)
	}
	if man, ok := expRes.(rawadmin.StaticExportManifest); !ok || man.PublishedCount != 1 {
		t.Fatalf("expected StaticExportManifest PublishedCount=1, got %+v", expRes)
	}

	// 6. Verify V4 Multilingual Translation, Cookie-Free Privacy Analytics Beacon, and AI Editorial Co-Pilot
	trEsReq := httptest.NewRequest(http.MethodPost, "/admin/api/cms/post/post_mvc_1/translations/es", strings.NewReader(`{
		"title": "Go Full-Stack Sin Dependencias",
		"slug": "go-fullstack-sin-dependencias",
		"excerpt": "Compuesto por primitivas independientes.",
		"blocks": [{"id": "b1_es", "type": "paragraph", "text": "Renderizado en servidor con mejora progresiva."}]
	}`))
	trEsReq.Header.Set("Authorization", "Bearer "+tok)
	trEsReq.Header.Set("Content-Type", "application/json")
	trEsRec := httptest.NewRecorder()
	app.Router.ServeHTTP(trEsRec, trEsReq)
	if trEsRec.Code != http.StatusOK || !strings.Contains(trEsRec.Body.String(), "Go Full-Stack Sin Dependencias") {
		t.Fatalf("POST /admin/api/cms/post/post_mvc_1/translations/es failed (%d): %s", trEsRec.Code, trEsRec.Body.String())
	}

	beaconReq := httptest.NewRequest(http.MethodPost, "/admin/beacon", strings.NewReader(`{"tenant_id":"tenant_mvc","content_id":"post_mvc_1","path":"/posts/post-mvc-1","event":"complete","read_seconds":35}`))
	beaconReq.Header.Set("Content-Type", "application/json")
	beaconRec := httptest.NewRecorder()
	app.Router.ServeHTTP(beaconRec, beaconReq)
	if beaconRec.Code != http.StatusNoContent {
		t.Fatalf("POST /admin/beacon expected 204, got %d", beaconRec.Code)
	}

	aiReq := httptest.NewRequest(http.MethodPost, "/admin/api/ai/assist", strings.NewReader(`{"task":"seo_meta","title":"Full-Stack Go Architecture","blocks":[{"type":"paragraph","text":"Zero third-party dependencies across HTTP, SQLite, and CMS."}]}`))
	aiReq.Header.Set("Authorization", "Bearer "+tok)
	aiReq.Header.Set("Content-Type", "application/json")
	aiRec := httptest.NewRecorder()
	app.Router.ServeHTTP(aiRec, aiReq)
	if aiRec.Code != http.StatusOK || !strings.Contains(aiRec.Body.String(), "rawgo-ai") {
		t.Fatalf("POST /admin/api/ai/assist failed (%d): %s", aiRec.Code, aiRec.Body.String())
	}

	// 7. Verify GET /admin Dashboard renders KPIs, Audit Trail, and V13 Native WordPress Appearance & Plugins
	if err := app.RegisterAdminPlugin(rawadmin.PluginSpec{
		PluginManifest: rawadmin.PluginManifest{
			Slug:          "mvc-audit-badge",
			Name:          "MVC Governance Badge",
			Description:   "MVC-registered WordPress-parity plugin.",
			Version:       "1.0.0",
			Author:        "RawGo MVC",
			DefaultActive: true,
		},
	}); err != nil {
		t.Fatalf("RegisterAdminPlugin: %v", err)
	}
	if !app.IsAdminPluginActive("tenant_mvc", "mvc-audit-badge") {
		t.Fatal("expected mvc-audit-badge plugin to be active")
	}

	dashReq := httptest.NewRequest(http.MethodGet, "/admin", nil)
	dashReq.Header.Set("Authorization", "Bearer "+tok)
	dashRec := httptest.NewRecorder()
	app.Router.ServeHTTP(dashRec, dashReq)
	if dashRec.Code != http.StatusOK || !strings.Contains(dashRec.Body.String(), "Integrated Primitives") || !strings.Contains(dashRec.Body.String(), `id="menu-plugins"`) {
		t.Fatalf("GET /admin failed (%d) or missing #menu-plugins", dashRec.Code)
	}

	for _, wpRoute := range []string{"/admin/themes", "/admin/customize", "/admin/widgets", "/admin/menus", "/admin/plugins", "/admin/plugins/install"} {
		rReq := httptest.NewRequest(http.MethodGet, wpRoute, nil)
		rReq.Header.Set("Authorization", "Bearer "+tok)
		rRec := httptest.NewRecorder()
		app.Router.ServeHTTP(rRec, rReq)
		if rRec.Code != http.StatusOK {
			t.Fatalf("MVC GET %s expected 200, got %d: %s", wpRoute, rRec.Code, rRec.Body.String())
		}
	}
}
