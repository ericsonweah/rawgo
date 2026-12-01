package mvc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	"github.com/ericsonweah/rawgo/primitives/access"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

func TestAdminV10ContinuitySnapshotsCoWStagingMyersDiffAndWTinyLFUEdgeCache(t *testing.T) {
	s3Srv := storage.NewTestS3Server("AKIAMVCV10TEST", "mvc-v10-s3-secret-key-0123456789ab", "us-east-1")
	defer s3Srv.Close()

	cfg := config.New()
	cfg.Set("APP_NAME", "MVCAdminV10ContinuitySuite")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "mvc-admin-v10-continuity-suite-secret-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	principals := map[string]*security.Principal{
		"u_admin": {
			ID:    "u_admin",
			Roles: []string{"admin"},
			Attributes: map[string]string{
				"tenant_id": "t_mvc_v10",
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
	defer func() { _ = app.ShutdownGraceful(ctx) }()

	_ = app.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "admin",
		TenantID:    "t_mvc_v10",
		Permissions: []string{"*"},
	})
	_ = app.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra_mvc_v10_admin",
		TenantID:  "t_mvc_v10",
		SubjectID: "u_admin",
		Role:      "admin",
	})

	bridge := app.AdminContinuityBridge()
	if bridge == nil || !app.AdminPanel.ContinuityEdgeBridgeConfigured() {
		t.Fatalf("expected PackContinuityEdgeBridge wired onto app.AdminPanel")
	}

	var continuityEvents atomic.Int32
	app.Events.Subscribe("admin.realtime.continuity_job", func(_ context.Context, _ event.Event) error {
		continuityEvents.Add(1)
		return nil
	})

	adminPr := &rawadmin.Principal{ID: "u_admin", TenantID: "t_mvc_v10", Roles: []string{"administrator"}, IsSuperAdmin: true}
	adminTok, err := app.TokenSigner.Sign("u_admin", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}

	s3Prof, err := app.AdminPanel.SaveStorageProfile(ctx, adminPr, rawadmin.StorageProfile{
		ID:        "sp_mvc_v10_s3",
		TenantID:  "t_mvc_v10",
		Name:      "MVC V10 S3 Backup Vault",
		Driver:    rawadmin.StorageDriverBridge,
		Topology:  rawadmin.StorageTopologyLocal,
		Endpoint:  s3Srv.Server.URL,
		Region:    "us-east-1",
		Bucket:    "mvc-v10-backups",
		AccessKey: "AKIAMVCV10TEST",
		SecretKey: "mvc-v10-s3-secret-key-0123456789ab",
	})
	if err != nil {
		t.Fatalf("SaveStorageProfile: %v", err)
	}

	basePost, err := app.AdminPanel.SaveContent(ctx, adminPr, "post", "", rawadmin.ContentInput{
		Title:   "Sovereign Continuity Baseline",
		Slug:    "sovereign-continuity-baseline",
		Excerpt: "Initial Merkle-verified article.",
		Status:  rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Merkle Incremental Snapshots"},
			{Type: "paragraph", Text: "Baseline paragraph line 1."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(basePost): %v", err)
	}

	// 1. Incremental Merkle Snapshots on TestS3Server + Ed25519 STH & Transparency Log Attestation + Tamper Rejection + <1ms Atomic Restore + Undo
	snap1Any, err := app.ExecuteOperation(ctx, "admin.continuity.create_snapshot", map[string]any{
		"tenant_id":          "t_mvc_v10",
		"label":              "MVC Launch Baseline",
		"storage_profile_id": s3Prof.ID,
		"include_resources":  true,
	})
	if err != nil {
		t.Fatalf("admin.continuity.create_snapshot(1): %v", err)
	}
	snap1 := snap1Any.(rawadmin.BackupSnapshotManifest)
	if snap1.Attestation["sth_signature_hex"] == "" ||
		snap1.Attestation["tlog_sth_json"] == "" ||
		!strings.HasPrefix(snap1.Attestation["asset_sri"], "sha256-") {
		t.Fatalf("expected Ed25519 STH + merkle TransparencyGossipEngine + assets SRI attestation, got %+v", snap1.Attestation)
	}

	incPost, err := app.AdminPanel.SaveContent(ctx, adminPr, "post", "", rawadmin.ContentInput{
		Title:  "Incremental Edge Architecture",
		Slug:   "incremental-edge-architecture",
		Status: rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Only modified leaves ship to S3."}},
	})
	if err != nil {
		t.Fatalf("SaveContent(incPost): %v", err)
	}

	snap2Any, err := app.ExecuteOperation(ctx, "admin.continuity.create_snapshot", map[string]any{
		"tenant_id":          "t_mvc_v10",
		"label":              "MVC Incremental Release",
		"storage_profile_id": s3Prof.ID,
		"parent_snapshot_id": snap1.ID,
		"include_resources":  true,
	})
	if err != nil {
		t.Fatalf("admin.continuity.create_snapshot(2): %v", err)
	}
	snap2 := snap2Any.(rawadmin.BackupSnapshotManifest)
	if snap2.ReusedLeaves == 0 || snap2.NewLeaves >= snap2.TotalLeaves {
		t.Fatalf("expected incremental leaf deduplication on TestS3Server, got total=%d new=%d reused=%d",
			snap2.TotalLeaves, snap2.NewLeaves, snap2.ReusedLeaves)
	}

	verAny, err := app.ExecuteOperation(ctx, "admin.continuity.verify_snapshot", map[string]any{
		"tenant_id":   "t_mvc_v10",
		"snapshot_id": snap2.ID,
	})
	if err != nil {
		t.Fatalf("admin.continuity.verify_snapshot: %v", err)
	}
	verRep := verAny.(rawadmin.BackupVerificationReport)
	if !verRep.OK || !verRep.AttestationOK {
		t.Fatalf("expected verified snapshot + Ed25519 STH attestation OK, got %+v", verRep)
	}

	// Verify Ed25519 STH & Transparency Log tamper rejection
	forged := snap2
	forged.Attestation = make(map[string]string, len(snap2.Attestation))
	for k, v := range snap2.Attestation {
		forged.Attestation[k] = v
	}
	forged.Attestation["sth_root_hash"] = strings.Repeat("f", 64)
	if err := bridge.VerifySnapshotAttestation(ctx, forged); !errors.Is(err, adminpack.ErrSnapshotAttestationFailed) {
		t.Fatalf("expected ErrSnapshotAttestationFailed when STH root is tampered, got %v", err)
	}

	// Verify off-lock staged <1ms atomic swap restore + UndoLastRestore
	restoreAny, err := app.ExecuteOperation(ctx, "admin.continuity.restore_snapshot", map[string]any{
		"tenant_id":   "t_mvc_v10",
		"snapshot_id": snap1.ID,
	})
	if err != nil {
		t.Fatalf("admin.continuity.restore_snapshot: %v", err)
	}
	restoreRep := restoreAny.(rawadmin.BackupRestoreReport)
	if restoreRep.SwapDurationMicros >= 1000 {
		t.Fatalf("expected <1ms (<1000us) atomic pointer swap duration, got %dus", restoreRep.SwapDurationMicros)
	}
	if _, _, gErr := app.AdminPanel.GetContent("t_mvc_v10", "post", incPost.ID); gErr == nil {
		t.Fatalf("expected incPost absent after restoring snap1")
	}
	if _, err := app.AdminPanel.UndoLastRestore(ctx, adminPr); err != nil {
		t.Fatalf("UndoLastRestore: %v", err)
	}
	if _, _, gErr := app.AdminPanel.GetContent("t_mvc_v10", "post", incPost.ID); gErr != nil {
		t.Fatalf("expected incPost restored after UndoLastRestore: %v", gErr)
	}

	// 2. 3-Way CoW Staging Diff (primitives/myersdiff) + Conflict Detection + Selective Promote Preserving Live Comments/Users
	stgEnv, err := app.AdminPanel.CreateStagingEnvironment(ctx, adminPr, "Q4 MVC Sandbox", "q4-mvc-sandbox", "3-way CoW staging")
	if err != nil {
		t.Fatalf("CreateStagingEnvironment: %v", err)
	}
	stgPanel, ok := app.AdminPanel.StagingPanel("t_mvc_v10", stgEnv.Slug)
	if !ok {
		t.Fatalf("StagingPanel not found")
	}

	// Conflicting edit on basePost (changed in both Staging and Live) + non-conflicting new page in Staging
	if _, err := stgPanel.SaveContent(ctx, adminPr, "post", basePost.ID, rawadmin.ContentInput{
		Title:  "Sovereign Continuity (Staging Revision)",
		Slug:   basePost.Slug,
		Status: rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Staging line edit via Myers diff."}},
	}); err != nil {
		t.Fatalf("stgPanel.SaveContent(basePost): %v", err)
	}
	stagedPage, err := stgPanel.SaveContent(ctx, adminPr, "page", "", rawadmin.ContentInput{
		Title:  "Enterprise Continuity SLA",
		Slug:   "enterprise-continuity-sla",
		Status: rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Sub-millisecond atomic restore SLA."}},
	})
	if err != nil {
		t.Fatalf("stgPanel.SaveContent(stagedPage): %v", err)
	}

	if _, err := app.AdminPanel.SaveContent(ctx, adminPr, "post", basePost.ID, rawadmin.ContentInput{
		Title:  "Sovereign Continuity (Production Hotfix)",
		Slug:   basePost.Slug,
		Status: rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Urgent live production hotfix."}},
	}); err != nil {
		t.Fatalf("live SaveContent(basePost): %v", err)
	}
	liveUser, err := app.AdminPanel.CreateUser(ctx, adminPr, rawadmin.UserInput{
		Username:    "live_member",
		Email:       "live.member@example.org",
		DisplayName: "Live Production Member",
		Password:    "live-member-password-2026",
		Roles:       []string{"subscriber"},
	})
	if err != nil {
		t.Fatalf("CreateUser(live_member): %v", err)
	}
	liveCmt, err := app.AdminPanel.SubmitComment(ctx, "t_mvc_v10", rawadmin.CommentInput{
		ContentID:   basePost.ID,
		AuthorName:  "Live Reader",
		AuthorEmail: "reader@example.org",
		Body:        "Live comment created while staging was open.",
	})
	if err != nil {
		t.Fatalf("SubmitComment: %v", err)
	}

	diffRep, err := app.AdminPanel.DiffStagingEnvironment(ctx, adminPr, stgEnv.Slug)
	if err != nil {
		t.Fatalf("DiffStagingEnvironment: %v", err)
	}
	if diffRep.ConflictCount != 1 || diffRep.AddedCount < 1 {
		t.Fatalf("expected 1 true 3-way conflict and >=1 added item, got %+v", diffRep)
	}

	promAny, err := app.ExecuteOperation(ctx, "admin.staging.promote", map[string]any{
		"tenant_id":                      "t_mvc_v10",
		"env_id":                         stgEnv.Slug,
		"allow_overwrite_conflicts":      false,
		"preserve_live_operational_data": true,
	})
	if err != nil {
		t.Fatalf("admin.staging.promote: %v", err)
	}
	promRep := promAny.(rawadmin.StagingPromoteReport)
	if promRep.AppliedCount < 1 || len(promRep.SkippedConflicts) != 1 || promRep.PreservedLiveComments < 1 || promRep.PreservedLiveUsers < 1 {
		t.Fatalf("unexpected StagingPromoteReport: %+v", promRep)
	}
	if _, _, err := app.AdminPanel.GetContent("t_mvc_v10", "page", stagedPage.ID); err != nil {
		t.Fatalf("expected stagedPage promoted into live CMS: %v", err)
	}
	if _, err := app.AdminPanel.GetUser(ctx, adminPr, liveUser.ID); err != nil {
		t.Fatalf("expected live user %s preserved after staging promotion: %v", liveUser.ID, err)
	}
	foundCmt := false
	for _, c := range app.AdminPanel.QueryComments(adminPr, rawadmin.CommentQuery{}).Items {
		if c.ID == liveCmt.ID {
			foundCmt = true
		}
	}
	if !foundCmt {
		t.Fatalf("expected live comment %s preserved after staging promotion", liveCmt.ID)
	}

	// 3. WTinyLFU Surrogate-Key Edge Cache: MISS -> HIT + 304 ETag + Surgical Tag Purge + app.Cache Sync + Cookie BYPASS + CWV LCP Hints
	pubHandler := app.AdminPanel.WrapPublicEdgeCache(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			rawadmin.RecordEdgeSurrogateKeys(w, "archive:home", "post:"+basePost.ID, "theme:active")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><body><img src="/assets/hero.png" alt="LCP Hero"><img src="/assets/card.png" alt="Card"><p>Home Storefront</p></body></html>`))
		default:
			rawadmin.RecordEdgeSurrogateKeys(w, "page:"+stagedPage.ID, "theme:active")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><body><h1>SLA Page</h1></body></html>`))
		}
	}))

	r1 := httptest.NewRecorder()
	pubHandler.ServeHTTP(r1, httptest.NewRequest(http.MethodGet, "http://mvc.test/", nil))
	if r1.Header().Get("X-RawGo-Edge-Cache") != "MISS" {
		t.Fatalf("expected MISS on cold /, got %q", r1.Header().Get("X-RawGo-Edge-Cache"))
	}
	etag := r1.Header().Get("ETag")
	if etag == "" || !strings.Contains(r1.Header().Get("Link"), "</assets/hero.png>; rel=preload; as=image") {
		t.Fatalf("expected strong ETag + CWV Link preload header, etag=%q link=%q", etag, r1.Header().Get("Link"))
	}
	if !strings.Contains(r1.Body.String(), `fetchpriority="high"`) || !strings.Contains(r1.Body.String(), `loading="lazy"`) {
		t.Fatalf("expected CWV fetchpriority=high on hero img and loading=lazy on second img, got:\n%s", r1.Body.String())
	}

	// Cache SLA page separately
	rSLA1 := httptest.NewRecorder()
	pubHandler.ServeHTTP(rSLA1, httptest.NewRequest(http.MethodGet, "http://mvc.test/sla", nil))
	if rSLA1.Header().Get("X-RawGo-Edge-Cache") != "MISS" {
		t.Fatalf("expected MISS on cold /sla, got %q", rSLA1.Header().Get("X-RawGo-Edge-Cache"))
	}

	// Second anonymous request to / -> HIT + 304 Not Modified on If-None-Match
	r2 := httptest.NewRecorder()
	pubHandler.ServeHTTP(r2, httptest.NewRequest(http.MethodGet, "http://mvc.test/", nil))
	if r2.Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("expected HIT on warm /, got %q", r2.Header().Get("X-RawGo-Edge-Cache"))
	}
	r304Req := httptest.NewRequest(http.MethodGet, "http://mvc.test/", nil)
	r304Req.Header.Set("If-None-Match", etag)
	r304 := httptest.NewRecorder()
	pubHandler.ServeHTTP(r304, r304Req)
	if r304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified for matching ETag, got %d", r304.Code)
	}

	// Cookie BYPASS guard prevents Web Cache Deception
	cookieReq := httptest.NewRequest(http.MethodGet, "http://mvc.test/", nil)
	cookieReq.AddCookie(&http.Cookie{Name: "rawgo_session", Value: "sess_123"})
	cookieRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(cookieRec, cookieReq)
	if cookieRec.Header().Get("X-RawGo-Edge-Cache") != "BYPASS" {
		t.Fatalf("expected BYPASS when session cookie is present, got %q", cookieRec.Header().Get("X-RawGo-Edge-Cache"))
	}

	// Verify app.Cache received tagged edge entry and surgical purge of post:<id> purges / while keeping /sla HIT!
	if _, okApp, _ := app.Cache.Get(ctx, "admin_edge:mvc.test/"); !okApp {
		t.Fatalf("expected admin_edge:mvc.test/ mirrored in app.Cache")
	}
	if _, err := app.ExecuteOperation(ctx, "admin.edge.purge_tags", map[string]any{
		"tenant_id": "t_mvc_v10",
		"tags":      []string{"post:" + basePost.ID},
	}); err != nil {
		t.Fatalf("admin.edge.purge_tags: %v", err)
	}
	if _, okApp, _ := app.Cache.Get(ctx, "admin_edge:mvc.test/"); okApp {
		t.Fatalf("expected admin_edge:mvc.test/ evicted from app.Cache by surgical tag purge")
	}
	rSLAAfter := httptest.NewRecorder()
	pubHandler.ServeHTTP(rSLAAfter, httptest.NewRequest(http.MethodGet, "http://mvc.test/sla", nil))
	if rSLAAfter.Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("expected unrelated /sla route to remain HIT after surgical post:<id> purge, got %q", rSLAAfter.Header().Get("X-RawGo-Edge-Cache"))
	}
	rHomeAfter := httptest.NewRecorder()
	pubHandler.ServeHTTP(rHomeAfter, httptest.NewRequest(http.MethodGet, "http://mvc.test/", nil))
	if rHomeAfter.Header().Get("X-RawGo-Edge-Cache") != "MISS" {
		t.Fatalf("expected / to be MISS after surgical post:<id> purge, got %q", rHomeAfter.Header().Get("X-RawGo-Edge-Cache"))
	}

	// Verify V10 wp-admin HTML screens render 200 OK via MVC Router with strict CSP (0 inline style=)
	for _, adminPath := range []string{"/admin/tools-backups", "/admin/tools-staging", "/admin/settings-performance"} {
		req := httptest.NewRequest(http.MethodGet, adminPath, nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		rec := httptest.NewRecorder()
		app.Router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200 OK, got %d", adminPath, rec.Code)
		}
		if strings.Contains(rec.Body.String(), `style="`) {
			t.Fatalf("CSP violation: inline style= found on %s", adminPath)
		}
	}

	if continuityEvents.Load() == 0 {
		t.Fatalf("expected admin.realtime.continuity_job events published onto mvc.App.Events")
	}
}
