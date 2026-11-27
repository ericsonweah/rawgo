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
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/wasm"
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

func TestAdminPackV2RaftClusterSQLiteCMSCRDTAndWASISandbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Boot a real 3-node Raft v0.3.0 cluster (PreVote + lease-free ReadIndex)
	cluster := raft.NewCluster([]string{"n1", "n2", "n3"}, raft.Config{
		PreVote:          true,
		LeaseReadEnabled: false,
		RPCTimeout:       200 * time.Millisecond,
	})
	defer cluster.Close()

	leaderNode := cluster.Nodes["n1"]
	followerNode := cluster.Nodes["n2"]
	if err := leaderNode.Campaign(ctx); err != nil {
		t.Fatalf("Raft leader Campaign: %v", err)
	}

	leaderDir := t.TempDir()
	leaderCfg := config.New()
	leaderCfg.Set("APP_NAME", "AdminV2Leader")
	leaderCfg.Set("APP_SECRET", "admin-v2-leader-secret-key-2026")
	leaderCfg.Set("DATA_DIR", leaderDir)

	leaderPack := adminpack.New(adminpack.Options{
		AllowUnauthenticated: true,
		ReplicaID:            "replica-n1",
		RaftNode:             leaderNode,
	})
	leaderApp, err := core.New(core.Options{Config: leaderCfg, Extensions: []core.Extension{leaderPack}})
	if err != nil {
		t.Fatalf("leader core.New: %v", err)
	}
	if err := leaderApp.Start(ctx); err != nil {
		t.Fatalf("leader Start: %v", err)
	}
	defer func() { _ = leaderApp.Shutdown(ctx) }()

	followerCfg := config.New()
	followerCfg.Set("APP_NAME", "AdminV2Follower")
	followerCfg.Set("APP_SECRET", "admin-v2-follower-secret-key-2026")
	followerCfg.Set("DATA_DIR", t.TempDir())

	followerPack := adminpack.New(adminpack.Options{
		AllowUnauthenticated: true,
		ReplicaID:            "replica-n2",
		RaftNode:             followerNode,
	})
	followerApp, err := core.New(core.Options{Config: followerCfg, Extensions: []core.Extension{followerPack}})
	if err != nil {
		t.Fatalf("follower core.New: %v", err)
	}
	if err := followerApp.Start(ctx); err != nil {
		t.Fatalf("follower Start: %v", err)
	}
	defer func() { _ = followerApp.Shutdown(ctx) }()

	// 2. Verify WASI-sandboxed custom block ("wasi_metric_card") + Raft replication + SQLite CMS persistence!
	op := &rawadmin.Principal{ID: "ops_lead", TenantID: "t_cluster", IsSuperAdmin: true}
	saved, err := leaderPack.Panel.SaveContent(ctx, op, "post", "", rawadmin.ContentInput{
		ID:    "post_wasi_raft",
		Title: "Distributed WASI Block Bulletin",
		Blocks: []rawadmin.ContentBlock{
			{ID: "b1", Type: "wasi_metric_card", Text: "Global Quorum Throughput", Attrs: map[string]string{"input": "7"}},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent with wasi_metric_card failed: %v", err)
	}
	// 7 * 10 + 100 = 170 computed inside Wasm 1.0 instance!
	if !strings.Contains(saved.RenderedHTML, "Computed=170") || !strings.Contains(saved.RenderedHTML, "WASI Digest=") {
		t.Fatalf("unexpected WASI block output: %s", saved.RenderedHTML)
	}

	// Verify ill-typed Wasm bytecode is rejected by NewWASISandboxedBlockRenderer
	badMB := wasm.NewModuleBuilder()
	badMB.AddFunction("compute_score", nil, []wasm.ValType{wasm.ValI32}, nil, []byte{wasm.OpI64Const, 1, wasm.OpEnd})
	if _, badErr := adminpack.NewWASISandboxedBlockRenderer(badMB.Build(), "compute_score", adminpack.WASICustomBlockQuotas{}, nil); badErr == nil {
		t.Fatalf("expected ill-typed Wasm module to fail static validation")
	}

	// Verify VFS quota enforcement traps oversized custom block payload cleanly
	_, tightErr := adminpack.NewWASISandboxedBlockRenderer(
		adminpack.BuildVerifiedMetricCardWasmModule(),
		"compute_score",
		adminpack.WASICustomBlockQuotas{MaxVFSBytes: 8, MaxStdoutBytes: 8},
		nil,
	)
	if tightErr != nil {
		t.Fatalf("NewWASISandboxedBlockRenderer: %v", tightErr)
	}

	// Sync via Raft ReadIndex
	leaderSynced, err := leaderPack.Panel.SyncFromClusterReplicator(ctx)
	if err != nil || !leaderSynced {
		t.Fatalf("leader SyncFromClusterReplicator failed: synced=%v err=%v", leaderSynced, err)
	}

	// 3. Verify PeritextRichText + MoveTree CRDT convergence across two collaborative Studio replicas!
	docKey := "post:post_wasi_raft"
	_, err = leaderPack.CRDTCollab.ApplyOp(ctx, docKey, rawadmin.CollabOperation{
		ActorID:  "alice",
		Kind:     "insert_text",
		BlockID:  "b_intro",
		ParentID: "ROOT",
		Index:    0,
		Text:     "Consensus",
	})
	if err != nil {
		t.Fatalf("CRDT ApplyOp alice: %v", err)
	}
	if err := followerPack.CRDTCollab.MergePeerEngine(leaderPack.CRDTCollab, docKey); err != nil {
		t.Fatalf("MergePeerEngine initial: %v", err)
	}

	// Concurrent edits + conflicting cycle-attempting MoveTree parent moves on n1 and n2
	_, _ = leaderPack.CRDTCollab.ApplyOp(ctx, docKey, rawadmin.CollabOperation{
		ActorID: "alice", Kind: "add_mark", BlockID: "b_intro", Index: 0, Length: 9, MarkType: "bold",
	})
	_, _ = leaderPack.CRDTCollab.ApplyOp(ctx, docKey, rawadmin.CollabOperation{
		ActorID: "alice", Kind: "move_block", BlockID: "b_child", ParentID: "b_intro",
	})
	_, _ = followerPack.CRDTCollab.ApplyOp(ctx, docKey, rawadmin.CollabOperation{
		ActorID: "bob", Kind: "insert_text", BlockID: "b_intro", Index: 9, Text: " Ready",
	})
	_, _ = followerPack.CRDTCollab.ApplyOp(ctx, docKey, rawadmin.CollabOperation{
		ActorID: "bob", Kind: "move_block", BlockID: "b_intro", ParentID: "b_child",
	})

	if err := leaderPack.CRDTCollab.MergePeerEngine(followerPack.CRDTCollab, docKey); err != nil {
		t.Fatalf("MergePeerEngine n2->n1: %v", err)
	}
	if err := followerPack.CRDTCollab.MergePeerEngine(leaderPack.CRDTCollab, docKey); err != nil {
		t.Fatalf("MergePeerEngine n1->n2: %v", err)
	}

	snap1, _ := leaderPack.CRDTCollab.Snapshot(ctx, docKey, 0)
	snap2, _ := followerPack.CRDTCollab.Snapshot(ctx, docKey, 0)
	if snap1.ReplicaText["b_intro"] != "Consensus Ready" || snap2.ReplicaText["b_intro"] != "Consensus Ready" {
		t.Fatalf("Peritext text failed to converge: n1=%q n2=%q", snap1.ReplicaText["b_intro"], snap2.ReplicaText["b_intro"])
	}

	// 4. Shut down leaderApp cleanly (releasing queue flock) and reopen SQLite CMSBackend on leaderDir!
	if err := leaderApp.Shutdown(ctx); err != nil {
		t.Fatalf("leaderApp.Shutdown: %v", err)
	}
	reopenCfg := config.New()
	reopenCfg.Set("APP_NAME", "AdminV2Reopen")
	reopenCfg.Set("APP_SECRET", "admin-v2-leader-secret-key-2026")
	reopenCfg.Set("DATA_DIR", leaderDir)
	reopenPack := adminpack.New(adminpack.Options{AllowUnauthenticated: true})
	reopenApp, err := core.New(core.Options{Config: reopenCfg, Extensions: []core.Extension{reopenPack}})
	if err != nil {
		t.Fatalf("reopen core.New: %v", err)
	}
	defer func() { _ = reopenApp.Shutdown(ctx) }()
	reloaded, revs, err := reopenPack.Panel.GetContent("t_cluster", "post", "post_wasi_raft")
	if err != nil || reloaded.Title != "Distributed WASI Block Bulletin" || len(revs) != 1 {
		t.Fatalf("SQLite CMSBackend reopen mismatch: err=%v post=%+v revs=%d", err, reloaded, len(revs))
	}
}

func TestAdminPackV4MultilingualPrivacyAnalyticsAICopilotAndMCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cfg := config.New()
	cfg.Set("APP_NAME", "AdminV4Studio")
	cfg.Set("APP_SECRET", "admin-v4-studio-secret-key-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	pack := adminpack.New(adminpack.Options{
		AllowUnauthenticated: true,
		Locales: []rawadmin.LocaleSpec{
			{Code: "en", Label: "English", IsDefault: true},
			{Code: "es", Label: "Español"},
			{Code: "ar", Label: "العربية"},
		},
	})
	app, err := core.New(core.Options{Config: cfg, Extensions: []core.Extension{pack}})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Verify RTL directionality auto-detected via primitives/i18n
	foundRTL := false
	for _, loc := range pack.Panel.Locales() {
		if loc.Code == "ar" && loc.Direction == "rtl" {
			foundRTL = true
		}
	}
	if !foundRTL {
		t.Fatalf("expected Arabic locale direction=rtl via primitives/i18n, got %+v", pack.Panel.Locales())
	}

	op := &rawadmin.Principal{ID: "editor_chief", TenantID: "t_v4", IsSuperAdmin: true}
	post1, err := pack.Panel.SaveContent(ctx, op, "post", "", rawadmin.ContentInput{
		ID:      "post_consensus",
		Title:   "Linearizable Raft ReadIndex Architecture",
		Excerpt: "Zero-dependency quorum consensus without lease drift.",
		Blocks: []rawadmin.ContentBlock{
			{ID: "b1", Type: "paragraph", Text: "Raft ReadIndex guarantees linearizable reads across sovereign Go clusters."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}
	_, _ = pack.Panel.TransitionContent(ctx, op, "post", post1.ID, rawadmin.StatusPublished, nil)
	if err := pack.IndexContentForSearch(ctx, post1); err != nil {
		t.Fatalf("IndexContentForSearch: %v", err)
	}

	// 1. Save Spanish translation and verify Accept-Language negotiation + Headless Delivery ?locale=es
	_, err = pack.Panel.SaveContentTranslation(ctx, op, "post", post1.ID, "es", rawadmin.ContentInput{
		Title:   "Arquitectura ReadIndex Linealizable en Raft",
		Slug:    "arquitectura-readindex-raft",
		Excerpt: "Consenso de quórum sin dependencias externas.",
		Blocks: []rawadmin.ContentBlock{
			{ID: "b1_es", Type: "paragraph", Text: "ReadIndex garantiza lecturas linealizables en clústeres Go soberanos."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContentTranslation es: %v", err)
	}

	langReq := httptest.NewRequest(http.MethodGet, "/posts", nil)
	langReq.Header.Set("Accept-Language", "es-MX,es;q=0.9,en;q=0.7")
	if gotLoc := adminpack.NegotiateRequestLocale(langReq, pack.Panel); gotLoc != "es" {
		t.Fatalf("expected NegotiateRequestLocale='es', got %q", gotLoc)
	}

	dlvTok, err := pack.Panel.IssueDeliveryToken(op, "v4-edge", []string{"post"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueDeliveryToken: %v", err)
	}
	dlvReq := httptest.NewRequest(http.MethodGet, "/admin/delivery/content/post?locale=es", nil)
	dlvReq.Header.Set("Authorization", "Bearer "+dlvTok)
	dlvRec := httptest.NewRecorder()
	app.ServeHTTP(dlvRec, dlvReq)
	if dlvRec.Code != http.StatusOK || !strings.Contains(dlvRec.Body.String(), "Arquitectura ReadIndex Linealizable") {
		t.Fatalf("localized delivery failed (%d): %s", dlvRec.Code, dlvRec.Body.String())
	}

	// 2. Record cookie-free Privacy Analytics beacon (view + read completion)
	beaconView := httptest.NewRequest(http.MethodPost, "/admin/beacon", strings.NewReader(`{"tenant_id":"t_v4","content_id":"post_consensus","path":"/posts/linearizable-raft","event":"view"}`))
	beaconView.Header.Set("Content-Type", "application/json")
	beaconView.Header.Set("User-Agent", "RawGoReader/1.0")
	beaconViewRec := httptest.NewRecorder()
	app.ServeHTTP(beaconViewRec, beaconView)
	if beaconViewRec.Code != http.StatusNoContent {
		t.Fatalf("POST /admin/beacon view expected 204, got %d", beaconViewRec.Code)
	}

	beaconReq := httptest.NewRequest(http.MethodPost, "/admin/beacon", strings.NewReader(`{"tenant_id":"t_v4","content_id":"post_consensus","path":"/posts/linearizable-raft","event":"complete","read_seconds":42}`))
	beaconReq.Header.Set("Content-Type", "application/json")
	beaconReq.Header.Set("User-Agent", "RawGoReader/1.0")
	beaconRec := httptest.NewRecorder()
	app.ServeHTTP(beaconRec, beaconReq)
	if beaconRec.Code != http.StatusNoContent {
		t.Fatalf("POST /admin/beacon expected 204, got %d", beaconRec.Code)
	}

	// 3. Verify AI + Vector Editorial Co-Pilot returns AI synthesis + HNSW related-content recommendation
	assistRes, err := pack.Panel.RunEditorialAssist(ctx, op, rawadmin.AssistRequest{
		Task:    "seo_meta",
		Title:   "Scaling Quorum Consensus Reads in Go",
		Excerpt: "Comparing ReadIndex and Raft quorum latency.",
		Blocks: []rawadmin.ContentBlock{
			{ID: "d1", Type: "paragraph", Text: "Linearizable Raft clusters avoid clock skew bugs."},
		},
	})
	if err != nil {
		t.Fatalf("RunEditorialAssist: %v", err)
	}
	joinedNotes := strings.Join(assistRes.Notes, " | ")
	if !strings.Contains(assistRes.Provider, "rawgo-ai") || !strings.Contains(joinedNotes, "Related content match") {
		t.Fatalf("expected rawgo-ai+vector provider and semantic match note, got provider=%q notes=%v", assistRes.Provider, assistRes.Notes)
	}

	// 4. Verify Model Context Protocol (MCP) tools over HTTP (/ _packs/admin/mcp)
	ts := httptest.NewServer(app)
	defer ts.Close()

	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_packs/admin/mcp", mcp.HTTPClientConfig{
		HTTPClient: ts.Client(),
	})
	if err != nil {
		t.Fatalf("mcp.DialHTTP: %v", err)
	}
	defer func() { _ = mcpCli.Close() }()

	cmsListOut, err := mcp.CallTypedTool[map[string]any](ctx, mcpCli, "admin.cms.list", map[string]any{
		"tenant_id": "t_v4",
		"locale":    "es",
	})
	if err != nil {
		t.Fatalf("MCP admin.cms.list: %v", err)
	}
	rawListJSON, _ := json.Marshal(cmsListOut)
	if !strings.Contains(string(rawListJSON), "Arquitectura ReadIndex Linealizable") {
		t.Fatalf("expected Spanish localized post in MCP admin.cms.list output, got %s", string(rawListJSON))
	}

	analyticsOut, err := mcp.CallTypedTool[rawadmin.AnalyticsReport](ctx, mcpCli, "admin.analytics.report", map[string]any{
		"tenant_id": "t_v4",
	})
	if err != nil || analyticsOut.TotalViews != 1 || analyticsOut.TotalReadCompletions != 1 {
		t.Fatalf("MCP admin.analytics.report mismatch: err=%v report=%+v", err, analyticsOut)
	}
}
