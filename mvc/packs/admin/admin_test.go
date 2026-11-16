package admin_test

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

	"github.com/ericsonweah/rawgo/mvc/core"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	"github.com/ericsonweah/rawgo/primitives/access"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/editor"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func makeLargePNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestAdminPackWithCoreSQLiteRBACThumbnailsBM25AndQueueOps(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "CoreAdminStudio")
	cfg.Set("APP_SECRET", "core-admin-pack-secret-key-2026-verified")
	cfg.Set("DATA_DIR", t.TempDir())

	pack := adminpack.New(adminpack.Options{
		BrandTitle:      "CoreAdminStudio",
		Prefix:          "/admin",
		ThumbnailMaxDim: 120,
	})

	principals := map[string]*security.Principal{
		"usr_root": {
			ID:    "usr_root",
			Roles: []string{"super_admin"},
			Attributes: map[string]string{
				"name":      "Root Operator",
				"tenant_id": "tenant_alpha",
			},
		},
		"usr_support": {
			ID:    "usr_support",
			Roles: []string{"support_agent"},
			Attributes: map[string]string{
				"name":        "Support Agent",
				"tenant_id":   "tenant_alpha",
				"permissions": "tickets.manage",
			},
		},
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pack},
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return principals[userID], nil
		},
	})
	if err != nil {
		t.Fatalf("core.New with admin pack: %v", err)
	}

	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Define RBAC role in app.Access
	_ = app.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "support_agent",
		TenantID:    "tenant_alpha",
		Permissions: []string{"viewAny", "view", "create", "update"},
	})
	_ = app.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra_sup_1",
		TenantID:  "tenant_alpha",
		SubjectID: "usr_support",
		Role:      "support_agent",
	})

	// 1. Register SQLite-backed Back-Office Resource via RegisterSQLResource
	err = pack.RegisterSQLResource(ctx, rawadmin.ResourceSpec{
		Slug:               "tickets",
		Title:              "Support Tickets",
		RequiredPermission: "tickets.manage",
		TenantScoped:       true,
		ConfirmDelete:      true,
		Fields: []rawadmin.FieldSpec{
			{Name: "subject", Label: "Subject", Type: rawadmin.FieldText, Required: true, Searchable: true, Sortable: true},
			{Name: "priority", Label: "Priority", Type: rawadmin.FieldNumber, Required: true, Sortable: true},
			{Name: "resolved", Label: "Resolved", Type: rawadmin.FieldBoolean, Filterable: true},
		},
	})
	if err != nil {
		t.Fatalf("RegisterSQLResource: %v", err)
	}

	supportToken, err := app.TokenSigner.Sign("usr_support", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	rootToken, err := app.TokenSigner.Sign("usr_root", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign root: %v", err)
	}

	// 2. Create SQLite record via REST API with Bearer token
	createReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/tickets", strings.NewReader(`{"id":"tkt_1","subject":"HTTP/3 Migration Question","priority":2,"resolved":false}`))
	createReq.Header.Set("Authorization", "Bearer "+supportToken)
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	app.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/api/resources/tickets failed (%d): %s", createRec.Code, createRec.Body.String())
	}

	// Verify SQLite search & filter query
	listReq := httptest.NewRequest(http.MethodGet, "/admin/api/resources/tickets?q=HTTP/3&filter_resolved=false", nil)
	listReq.Header.Set("Authorization", "Bearer "+supportToken)
	listRec := httptest.NewRecorder()
	app.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"total":1`) {
		t.Fatalf("GET /admin/api/resources/tickets unexpected (%d): %s", listRec.Code, listRec.Body.String())
	}

	// 3. StudioBlock <-> Admin ContentBlock lossless bridge + BM25 search hook
	studioBlocks := []editor.StudioBlock{
		{ID: "sb_1", Type: "heading", Level: 2, Spans: []editor.RichSpan{{Text: "Consensus Guarantees"}}},
		{ID: "sb_2", Type: "paragraph", Spans: []editor.RichSpan{{Text: "Linearizable quorum reads via ReadIndex."}}},
	}
	adminBlocks := adminpack.StudioBlocksToAdminBlocks(studioBlocks)
	roundTripStudio := adminpack.AdminBlocksToStudioBlocks(adminBlocks)
	if len(roundTripStudio) != 2 || roundTripStudio[1].Spans[0].Text != "Linearizable quorum reads via ReadIndex." {
		t.Fatalf("StudioBlock round-trip mismatch: %+v", roundTripStudio)
	}

	rootAdminPr := &rawadmin.Principal{ID: "usr_root", TenantID: "tenant_alpha", IsSuperAdmin: true}
	post, err := pack.Panel.SaveContent(ctx, rootAdminPr, "post", "", rawadmin.ContentInput{
		ID:      "post_raft",
		Title:   "Raft Joint Consensus Deep Dive",
		Excerpt: "Zero-downtime cluster membership transitions.",
		Blocks:  adminBlocks,
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}
	if err := pack.IndexContentForSearch(ctx, post); err != nil {
		t.Fatalf("IndexContentForSearch: %v", err)
	}

	// Search body term "Linearizable" (only indexed via BM25 SearchHook, not in Title!)
	searchReq := httptest.NewRequest(http.MethodGet, "/admin/api/search?q=Linearizable", nil)
	searchReq.Header.Set("Authorization", "Bearer "+rootToken)
	searchRec := httptest.NewRecorder()
	app.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusOK || !strings.Contains(searchRec.Body.String(), "Raft Joint Consensus Deep Dive") {
		t.Fatalf("BM25 Command Palette search failed (%d): %s", searchRec.Code, searchRec.Body.String())
	}

	// 4. Upload large 400x300 PNG and verify automatic <=120px thumbnail generation & serving!
	bigPNG := makeLargePNG(400, 300)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("alt_text", "Cluster topology")
	fw, _ := mw.CreateFormFile("file", "topology.png")
	_, _ = fw.Write(bigPNG)
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/admin/api/media", &mpBuf)
	upReq.Header.Set("Authorization", "Bearer "+rootToken)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	app.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("media upload failed (%d): %s", upRec.Code, upRec.Body.String())
	}
	var upRes struct {
		Item rawadmin.MediaItem `json:"item"`
	}
	_ = json.Unmarshal(upRec.Body.Bytes(), &upRes)
	if !strings.HasPrefix(upRes.Item.ThumbURL, "/_packs/admin/thumbs/") {
		t.Fatalf("expected generated thumbnail URL, got %+v", upRes.Item)
	}

	thumbRec := httptest.NewRecorder()
	app.ServeHTTP(thumbRec, httptest.NewRequest(http.MethodGet, upRes.Item.ThumbURL, nil))
	if thumbRec.Code != http.StatusOK {
		t.Fatalf("GET %s failed: %d", upRes.Item.ThumbURL, thumbRec.Code)
	}
	thumbCfg, err := png.DecodeConfig(bytes.NewReader(thumbRec.Body.Bytes()))
	if err != nil || thumbCfg.Width != 120 || thumbCfg.Height != 90 {
		t.Fatalf("expected 120x90 proportional thumbnail PNG, got %dx%d (err=%v)", thumbCfg.Width, thumbCfg.Height, err)
	}

	// 5. Execute scheduled-publishing reusable Operation on core.App
	past := time.Now().UTC().Add(-1 * time.Minute)
	_, err = pack.Panel.TransitionContent(ctx, rootAdminPr, "post", post.ID, rawadmin.StatusScheduled, &past)
	if err != nil {
		t.Fatalf("TransitionContent scheduled: %v", err)
	}
	opOut, err := app.ExecuteOperation(ctx, "admin.cms.publish_scheduled", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation admin.cms.publish_scheduled: %v", err)
	}
	outMap, _ := opOut.(map[string]any)
	if outMap["published_count"] != 1 {
		t.Fatalf("expected published_count=1, got %+v", opOut)
	}

	// 6. Verify HTML dashboard renders cleanly
	dashReq := httptest.NewRequest(http.MethodGet, "/admin", nil)
	dashReq.Header.Set("Authorization", "Bearer "+rootToken)
	dashRec := httptest.NewRecorder()
	app.ServeHTTP(dashRec, dashReq)
	if dashRec.Code != http.StatusOK || !strings.Contains(dashRec.Body.String(), "SQLite &amp; Core Kernel") {
		t.Fatalf("GET /admin HTML failed (%d)", dashRec.Code)
	}
}
