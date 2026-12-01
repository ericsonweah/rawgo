package admin_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

func TestPackContinuityEdgeBridgeSnapshotsStagingMyersDiffAndWTinyLFUFileCache(t *testing.T) {
	s3Srv := storage.NewTestS3Server("AKIAV10PACK", "pack-v10-secret-key-0123456789ab", "us-east-1")
	defer s3Srv.Close()

	dataDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "AdminPackV10Continuity")
	cfg.Set("APP_SECRET", "admin-pack-v10-continuity-secret-2026")
	cfg.Set("DATA_DIR", dataDir)

	pack := adminpack.New(adminpack.Options{
		BrandTitle: "AdminPackV10Continuity",
		Prefix:     "/admin",
	})

	principals := map[string]*security.Principal{
		"usr_admin": {
			ID:    "usr_admin",
			Roles: []string{"administrator"},
			Attributes: map[string]string{
				"name":      "Ada Operator",
				"tenant_id": "t_v10",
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
		t.Fatalf("core.New: %v", err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if !pack.Panel.ContinuityEdgeBridgeConfigured() || pack.ContinuityBridge == nil {
		t.Fatalf("expected PackContinuityEdgeBridge attached onto pack.Panel")
	}

	var continuityEvents atomic.Int32
	app.Events.Subscribe("admin.realtime.continuity_job", func(_ context.Context, _ event.Event) error {
		continuityEvents.Add(1)
		return nil
	})

	adminPr := &rawadmin.Principal{ID: "usr_admin", TenantID: "t_v10", Roles: []string{"administrator"}, IsSuperAdmin: true}

	if err := pack.RegisterSQLResource(ctx, rawadmin.ResourceSpec{
		Slug:         "clusters",
		Title:        "Clusters",
		TenantScoped: true,
		Fields: []rawadmin.FieldSpec{
			{Name: "region", Type: rawadmin.FieldText, Required: true},
		},
	}); err != nil {
		t.Fatalf("RegisterSQLResource: %v", err)
	}
	if _, err := pack.Panel.CreateRecord(ctx, adminPr, "clusters", map[string]any{"region": "us-east-1"}); err != nil {
		t.Fatalf("CreateRecord: %v", err)
	}

	s3Prof, err := pack.Panel.SaveStorageProfile(ctx, adminPr, rawadmin.StorageProfile{
		ID:        "sp_v10_s3",
		TenantID:  "t_v10",
		Name:      "V10 S3 Continuity Vault",
		Driver:    rawadmin.StorageDriverBridge,
		Topology:  rawadmin.StorageTopologyLocal,
		Endpoint:  s3Srv.Server.URL,
		Region:    "us-east-1",
		Bucket:    "pack-v10-backups",
		AccessKey: "AKIAV10PACK",
		SecretKey: "pack-v10-secret-key-0123456789ab",
	})
	if err != nil {
		t.Fatalf("SaveStorageProfile: %v", err)
	}

	post1, err := pack.Panel.SaveContent(ctx, adminPr, "post", "", rawadmin.ContentInput{
		Title:   "V10 Baseline Architecture",
		Slug:    "v10-baseline-architecture",
		Excerpt: "Merkle continuity and surrogate-key edge cache.",
		Status:  rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Zero-Downtime Continuity"},
			{Type: "paragraph", Text: "Line one of baseline dispatch."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent(post1): %v", err)
	}

	// 1. Incremental Merkle S3 Snapshots + Ed25519 STH + Assets SRI + Consistent SQLite Backup
	snap1Any, err := app.ExecuteOperation(ctx, "admin.continuity.create_snapshot", map[string]any{
		"tenant_id":          "t_v10",
		"label":              "Baseline Snapshot",
		"storage_profile_id": s3Prof.ID,
		"include_resources":  true,
	})
	if err != nil {
		t.Fatalf("create_snapshot(1): %v", err)
	}
	snap1 := snap1Any.(rawadmin.BackupSnapshotManifest)
	if snap1.Attestation["sth_signature_hex"] == "" ||
		!strings.HasPrefix(snap1.Attestation["asset_sri"], "sha256-") ||
		snap1.Attestation["asset_release_id"] == "" ||
		snap1.Attestation["sqlite_snapshot_file"] == "" {
		t.Fatalf("expected Ed25519 STH + assets SRI + sqlite snapshot in Attestation, got %+v", snap1.Attestation)
	}

	// Open the hot SQLite snapshot file directly via primitives/sqlite and verify table rows exist!
	sqlSnapPath := filepath.Join(dataDir, "admin", "sqlite_backups", snap1.Attestation["sqlite_snapshot_file"])
	snapDB, err := sqlite.Open(sqlSnapPath)
	if err != nil {
		t.Fatalf("sqlite.Open(snapshot): %v", err)
	}
	var cnt int
	if err := snapDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM clusters").Scan(&cnt); err != nil || cnt != 1 {
		_ = snapDB.Close()
		t.Fatalf("expected 1 row in backed-up SQLite clusters table, got cnt=%d err=%v", cnt, err)
	}
	_ = snapDB.Close()

	// Add a second post and take an incremental snapshot -> unchanged leaves are reused (0 bytes re-shipped)!
	post2, err := pack.Panel.SaveContent(ctx, adminPr, "post", "", rawadmin.ContentInput{
		Title:  "V10 Incremental Dispatch",
		Slug:   "v10-incremental-dispatch",
		Status: rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Incremental leaf payload."}},
	})
	if err != nil {
		t.Fatalf("SaveContent(post2): %v", err)
	}

	snap2, err := pack.Panel.CreateBackupSnapshot(ctx, adminPr, rawadmin.BackupCreateRequest{
		Label:            "Incremental Snapshot",
		StorageProfileID: s3Prof.ID,
		ParentSnapshotID: snap1.ID,
		IncludeResources: true,
	})
	if err != nil {
		t.Fatalf("CreateBackupSnapshot(2): %v", err)
	}
	if snap2.ReusedLeaves == 0 || snap2.NewLeaves >= snap2.TotalLeaves {
		t.Fatalf("expected incremental leaf deduplication, got total=%d new=%d reused=%d", snap2.TotalLeaves, snap2.NewLeaves, snap2.ReusedLeaves)
	}

	verAny, err := app.ExecuteOperation(ctx, "admin.continuity.verify_snapshot", map[string]any{
		"tenant_id":   "t_v10",
		"snapshot_id": snap2.ID,
	})
	if err != nil {
		t.Fatalf("verify_snapshot: %v", err)
	}
	verRep := verAny.(rawadmin.BackupVerificationReport)
	if !verRep.OK || !verRep.AttestationOK {
		t.Fatalf("expected verified snapshot + attestation OK, got %+v", verRep)
	}

	// Verify tamper rejection on Ed25519 STH root/signature and SQLite snapshot file
	tampered := snap2
	tampered.MerkleRoot = strings.Repeat("a", 64)
	if err := pack.ContinuityBridge.VerifySnapshotAttestation(ctx, tampered); !errors.Is(err, adminpack.ErrSnapshotAttestationFailed) {
		t.Fatalf("expected ErrSnapshotAttestationFailed on tampered MerkleRoot, got %v", err)
	}
	tamperedSig := snap2
	tamperedSig.Attestation = map[string]string{}
	for k, v := range snap2.Attestation {
		tamperedSig.Attestation[k] = v
	}
	tamperedSig.Attestation["sth_signature_hex"] = strings.Repeat("00", 64)
	if err := pack.ContinuityBridge.VerifySnapshotAttestation(ctx, tamperedSig); !errors.Is(err, adminpack.ErrSnapshotAttestationFailed) {
		t.Fatalf("expected ErrSnapshotAttestationFailed on forged Ed25519 signature, got %v", err)
	}

	// Verify atomic restore back to snap1 + one-step UndoLastRestore
	resAny, err := app.ExecuteOperation(ctx, "admin.continuity.restore_snapshot", map[string]any{
		"tenant_id":   "t_v10",
		"snapshot_id": snap1.ID,
	})
	if err != nil {
		t.Fatalf("restore_snapshot: %v", err)
	}
	restoreRep := resAny.(rawadmin.BackupRestoreReport)
	if restoreRep.SafetyCheckpointID == "" {
		t.Fatalf("expected automatic pre_restore_safety checkpoint ID, got %+v", restoreRep)
	}
	if _, _, gErr := pack.Panel.GetContent("t_v10", "post", post2.ID); gErr == nil {
		t.Fatalf("expected post2 absent after restoring snap1")
	}
	if _, err := pack.Panel.UndoLastRestore(ctx, adminPr); err != nil {
		t.Fatalf("UndoLastRestore: %v", err)
	}
	if _, _, gErr := pack.Panel.GetContent("t_v10", "post", post2.ID); gErr != nil {
		t.Fatalf("expected post2 restored after UndoLastRestore: %v", gErr)
	}

	// 2. Myers O(ND) Line Diff + 3-Way CoW Staging Diff, Conflict Detection & Selective Promote
	hunks := pack.ContinuityBridge.DiffTextLines("alpha\nbeta\ngamma\n", "alpha\nbeta-updated\ngamma\ndelta\n")
	var hasDel, hasIns bool
	for _, h := range hunks {
		if h.Op == "delete" && h.Line == "beta" {
			hasDel = true
		}
		if h.Op == "insert" && (h.Line == "beta-updated" || h.Line == "delta") {
			hasIns = true
		}
	}
	if !hasDel || !hasIns {
		t.Fatalf("unexpected Myers diff hunks: %+v", hunks)
	}

	stgEnv, err := pack.Panel.CreateStagingEnvironment(ctx, adminPr, "Q4 Redesign Sandbox", "q4-redesign", "CoW sandbox")
	if err != nil {
		t.Fatalf("CreateStagingEnvironment: %v", err)
	}
	stgPanel, ok := pack.Panel.StagingPanel("t_v10", stgEnv.Slug)
	if !ok {
		t.Fatalf("StagingPanel(%s) not found", stgEnv.Slug)
	}
	// Modify post1 in staging AND modify post1 in live -> true 3-way conflict; add a new staged page -> non-conflicting addition!
	if _, err := stgPanel.SaveContent(ctx, adminPr, "post", post1.ID, rawadmin.ContentInput{
		Title:  "V10 Baseline Architecture (Staged Headline)",
		Slug:   post1.Slug,
		Status: rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Staged body edit."}},
	}); err != nil {
		t.Fatalf("stgPanel.SaveContent(post1): %v", err)
	}
	stagedPage, err := stgPanel.SaveContent(ctx, adminPr, "page", "", rawadmin.ContentInput{
		Title:  "Staged Launch Landing Page",
		Slug:   "staged-launch",
		Status: rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Ready for selective promotion."}},
	})
	if err != nil {
		t.Fatalf("stgPanel.SaveContent(page): %v", err)
	}
	if _, err := pack.Panel.SaveContent(ctx, adminPr, "post", post1.ID, rawadmin.ContentInput{
		Title:  "V10 Baseline Architecture (Live Hotfix)",
		Slug:   post1.Slug,
		Status: rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "Live production hotfix."}},
	}); err != nil {
		t.Fatalf("live SaveContent(post1): %v", err)
	}
	liveComment, err := pack.Panel.SubmitComment(ctx, "t_v10", rawadmin.CommentInput{
		ContentID:   post1.ID,
		AuthorName:  "Live Reader",
		AuthorEmail: "reader@example.org",
		Body:        "Live production comment that must survive staging promotion!",
	})
	if err != nil {
		t.Fatalf("SubmitComment: %v", err)
	}

	diffRep, err := pack.Panel.DiffStagingEnvironment(ctx, adminPr, stgEnv.Slug)
	if err != nil {
		t.Fatalf("DiffStagingEnvironment: %v", err)
	}
	if diffRep.ConflictCount != 1 || diffRep.AddedCount < 1 {
		t.Fatalf("expected 1 conflict + >=1 added entity in 3-way diff, got %+v", diffRep)
	}

	// Selective promote via core.App operation (without AllowOverwriteConflicts -> skips conflicted post1, promotes stagedPage, keeps liveComment!)
	promAny, err := app.ExecuteOperation(ctx, "admin.staging.promote", map[string]any{
		"tenant_id":                      "t_v10",
		"env_id":                         stgEnv.Slug,
		"allow_overwrite_conflicts":      false,
		"preserve_live_operational_data": true,
	})
	if err != nil {
		t.Fatalf("admin.staging.promote: %v", err)
	}
	promRep := promAny.(rawadmin.StagingPromoteReport)
	if promRep.AppliedCount < 1 || len(promRep.SkippedConflicts) != 1 || promRep.PreservedLiveComments < 1 {
		t.Fatalf("unexpected StagingPromoteReport: %+v", promRep)
	}
	if _, _, gErr := pack.Panel.GetContent("t_v10", "page", stagedPage.ID); gErr != nil {
		t.Fatalf("expected stagedPage promoted to live: %v", gErr)
	}
	livePostAfter, _, _ := pack.Panel.GetContent("t_v10", "post", post1.ID)
	if livePostAfter.Title != "V10 Baseline Architecture (Live Hotfix)" {
		t.Fatalf("conflicted live post should not have been overwritten, got %q", livePostAfter.Title)
	}
	commentsAfter := pack.Panel.QueryComments(adminPr, rawadmin.CommentQuery{}).Items
	foundLiveComment := false
	for _, c := range commentsAfter {
		if c.ID == liveComment.ID {
			foundLiveComment = true
		}
	}
	if !foundLiveComment {
		t.Fatalf("expected live comment %s preserved across staging promotion", liveComment.ID)
	}

	// 3. W-TinyLFU + FileBackend L2 Surrogate-Key Edge Cache (MISS -> HIT, L2 persistence, Tag Purge, Cookie BYPASS, CWV hints)
	edgeSite := pack.Panel.WrapPublicEdgeCache(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawadmin.RecordEdgeSurrogateKeys(w, "archive:home", "post:"+post1.ID, "theme:active")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body><img src="/hero.png" alt="Hero"><img src="/second.png" alt="Second"><p>Hello Edge</p></body></html>`))
	}))

	missRec := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "http://pack.test/", nil)
	req1.Header.Set("Accept-Encoding", "gzip")
	edgeSite.ServeHTTP(missRec, req1)
	if missRec.Header().Get("X-RawGo-Edge-Cache") != "MISS" {
		t.Fatalf("expected MISS on first request, got %q", missRec.Header().Get("X-RawGo-Edge-Cache"))
	}
	if !strings.Contains(missRec.Header().Get("Link"), "</hero.png>; rel=preload; as=image") {
		t.Fatalf("expected CWV LCP Link preload header, got %q", missRec.Header().Get("Link"))
	}

	hitRec := httptest.NewRecorder()
	edgeSite.ServeHTTP(hitRec, httptest.NewRequest(http.MethodGet, "http://pack.test/", nil))
	if hitRec.Header().Get("X-RawGo-Edge-Cache") != "HIT" || !strings.Contains(hitRec.Body.String(), `fetchpriority="high"`) || !strings.Contains(hitRec.Body.String(), `loading="lazy"`) {
		t.Fatalf("expected HIT with CWV fetchpriority=high + loading=lazy, got hdr=%q body=%s", hitRec.Header().Get("X-RawGo-Edge-Cache"), hitRec.Body.String())
	}

	// Verify durable FileBackend L2 file exists on disk and bridge LookupEdgeCacheEntry succeeds
	l2Path := filepath.Join(dataDir, "admin", "edge_cache", "edge_l2.rgcache")
	if st, statErr := os.Stat(l2Path); statErr != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty durable FileBackend L2 cache file at %s, err=%v", l2Path, statErr)
	}
	if cachedEnt, found, lErr := pack.ContinuityBridge.LookupEdgeCacheEntry(ctx, "pack.test/"); lErr != nil || !found || cachedEnt.ETag == "" {
		t.Fatalf("expected LookupEdgeCacheEntry hit in W-TinyLFU + FileBackend cache, found=%v err=%v", found, lErr)
	}
	// Verify app.Cache also indexed the surrogate tag!
	if _, okApp, _ := app.Cache.Get(ctx, "admin_edge:pack.test/"); !okApp {
		t.Fatalf("expected admin_edge key mirrored into core app.Cache")
	}

	// Cookie BYPASS guard
	bypassReq := httptest.NewRequest(http.MethodGet, "http://pack.test/", nil)
	bypassReq.AddCookie(&http.Cookie{Name: "rawgo_session", Value: "authenticated-user"})
	bypassRec := httptest.NewRecorder()
	edgeSite.ServeHTTP(bypassRec, bypassReq)
	if bypassRec.Header().Get("X-RawGo-Edge-Cache") != "BYPASS" {
		t.Fatalf("expected BYPASS for session cookie request, got %q", bypassRec.Header().Get("X-RawGo-Edge-Cache"))
	}

	// Surgical tag purge via core.App operation clears both Panel edge cache, Bridge W-TinyLFU/FileBackend, and app.Cache!
	if _, err := app.ExecuteOperation(ctx, "admin.edge.purge_tags", map[string]any{
		"tenant_id": "t_v10",
		"tags":      []string{"post:" + post1.ID},
	}); err != nil {
		t.Fatalf("admin.edge.purge_tags: %v", err)
	}
	if _, found, _ := pack.ContinuityBridge.LookupEdgeCacheEntry(ctx, "pack.test/"); found {
		t.Fatalf("expected Bridge W-TinyLFU/FileBackend entry purged after surgical tag invalidation")
	}
	if _, okApp, _ := app.Cache.Get(ctx, "admin_edge:pack.test/"); okApp {
		t.Fatalf("expected core app.Cache entry purged after surgical tag invalidation")
	}

	// Warm edge cache via reusable operation
	warmAny, err := app.ExecuteOperation(ctx, "admin.edge.warm", map[string]any{
		"tenant_id": "t_v10",
		"handler":   edgeSite,
	})
	if err != nil {
		t.Fatalf("admin.edge.warm: %v", err)
	}
	warmRep := warmAny.(rawadmin.CacheWarmReport)
	if warmRep.Warmed < 1 {
		t.Fatalf("expected >=1 warmed route, got %+v", warmRep)
	}

	// Wait briefly if needed and assert continuity_job realtime events bridged onto app.Events
	deadline := time.Now().Add(time.Second)
	for continuityEvents.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if continuityEvents.Load() == 0 {
		t.Fatalf("expected admin.realtime.continuity_job events published onto core.App.Events")
	}
}
