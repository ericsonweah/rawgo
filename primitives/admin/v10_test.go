package admin

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type v10Harness struct {
	t     *testing.T
	panel *Panel
	admin *Principal
	s3    *TestS3ObjectServer
}

func newV10Harness(t *testing.T, siteURL string, persist bool) *v10Harness {
	t.Helper()
	admin := &Principal{ID: "usr_admin", Name: "Ada Operator", TenantID: "t_v10", Roles: []string{"administrator"}, IsSuperAdmin: true}
	dir := ""
	if persist {
		dir = t.TempDir()
	}
	panel, err := New(Config{
		BrandTitle: "RawGo V10 Continuity",
		Prefix:     "/admin",
		DataDir:    dir,
		SiteURL:    siteURL,
		CSRFSecret: []byte("rawgo-v10-continuity-suite-csrf-secret-2026"),
		Authenticator: AuthenticatorFunc(func(r *http.Request) (*Principal, error) {
			switch r.Header.Get("X-Test-Role") {
			case "anon":
				return nil, nil
			case "subscriber":
				return &Principal{ID: "usr_sub", Name: "Sam Subscriber", TenantID: "t_v10", Roles: []string{"subscriber"}}, nil
			}
			if r.Header.Get("X-Test-Auth") == "admin" || strings.HasPrefix(r.URL.Path, "/admin") {
				return admin, nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s3 := NewTestS3ObjectServer()
	t.Cleanup(func() {
		panel.v10.edge.revalWG.Wait()
		s3.Close()
		_ = panel.Shutdown(context.Background())
	})
	return &v10Harness{t: t, panel: panel, admin: admin, s3: s3}
}

func (h *v10Harness) do(method, target string, body io.Reader, hdr map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, target, body)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.panel.ServeHTTP(rec, req)
	return rec
}

func (h *v10Harness) jsonPOST(target string, payload any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(payload)
	return h.do(http.MethodPost, target, bytes.NewReader(raw), map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": h.panel.IssueCSRFToken(h.admin),
	}, cookies...)
}

func (h *v10Harness) post(p *Panel, title, slug, text string) ContentItem {
	h.t.Helper()
	it, err := p.SaveContent(context.Background(), h.admin, "post", "", ContentInput{Title: title, Slug: slug, Status: StatusPublished,
		Blocks: []ContentBlock{{Type: "paragraph", Text: text}}})
	if err != nil {
		h.t.Fatalf("SaveContent(%s): %v", title, err)
	}
	return it
}

func (h *v10Harness) edit(p *Panel, it ContentItem, title, text string) ContentItem {
	h.t.Helper()
	out, err := p.SaveContent(context.Background(), h.admin, it.Type, it.ID, ContentInput{ID: it.ID, Title: title, Slug: it.Slug, Status: StatusPublished,
		ForceOverwrite: true, Blocks: []ContentBlock{{Type: "paragraph", Text: text}}})
	if err != nil {
		h.t.Fatalf("SaveContent(edit %s): %v", it.ID, err)
	}
	return out
}

func (h *v10Harness) s3Profile(name string) StorageProfile {
	h.t.Helper()
	prof, err := h.panel.SaveStorageProfile(context.Background(), h.admin, h.s3.Profile("", name))
	if err != nil {
		h.t.Fatalf("SaveStorageProfile: %v", err)
	}
	return prof
}

func v10ContentTitle(p *Panel, id string) (string, bool) {
	p.cms.mu.RLock()
	defer p.cms.mu.RUnlock()
	it, ok := p.cms.Content[id]
	return it.Title, ok
}

func v10ChunkCount(s3 *TestS3ObjectServer) int {
	n := 0
	for _, k := range s3.Handler.Keys() {
		if strings.Contains(k, "backups/") && strings.Contains(k, "/chunks/") {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------------------
// Pillar 1
// ---------------------------------------------------------------------------

func TestV10MerkleRootRFC9162DomainSeparation(t *testing.T) {
	leaf := func(k, s string) [32]byte { return v10LeafHash(BackupLeafDigest{Key: k, SHA256: s}) }
	node := func(l, r [32]byte) [32]byte {
		return sha256.Sum256(append(append([]byte{0x01}, l[:]...), r[:]...))
	}
	empty := sha256.Sum256(nil)
	if got := ComputeBackupMerkleRoot(nil); got != hex.EncodeToString(empty[:]) {
		t.Fatalf("empty tree must hash to SHA-256(\"\"), got %s", got)
	}
	a, b, c := leaf("a", "01"), leaf("b", "02"), leaf("c", "03")
	want := node(node(a, b), c) // RFC 9162: k = largest power of two < n
	got := ComputeBackupMerkleRoot([]BackupLeafDigest{{Key: "c", SHA256: "03"}, {Key: "a", SHA256: "01"}, {Key: "b", SHA256: "02"}})
	if got != hex.EncodeToString(want[:]) {
		t.Fatalf("3-leaf RFC 9162 root mismatch: got %s want %x", got, want)
	}
	manual := sha256.Sum256(append(append([]byte{0x00}, "a\x00"...), "01"...))
	if manual != a {
		t.Fatalf("leaf hash must be SHA-256(0x00||key||0x00||sha)")
	}
	// Second-preimage resistance: an interior node value presented as a leaf must not collide.
	if ComputeBackupMerkleRoot([]BackupLeafDigest{{Key: "a", SHA256: "01"}, {Key: "b", SHA256: "02"}}) == hex.EncodeToString(a[:]) {
		t.Fatalf("domain separation violated")
	}
}

func TestV10IncrementalS3BackupsVerifyTamperRestoreUndoRetention(t *testing.T) {
	h := newV10Harness(t, "https://site.rawgo.test", true)
	ctx := context.Background()
	p := h.panel
	prof := h.s3Profile("Backups S3")

	if err := p.RegisterResource(ResourceSpec{Slug: "orders", Title: "Orders", TenantScoped: true,
		Fields: []FieldSpec{{Name: "code", Label: "Code", Type: FieldText, Required: true}}}); err != nil {
		t.Fatalf("RegisterResource: %v", err)
	}
	order, err := p.CreateRecord(ctx, h.admin, "orders", map[string]any{"code": "ORD-1"})
	if err != nil {
		t.Fatalf("CreateRecord: %v", err)
	}
	if _, err := p.media.Put(ctx, "t_v10", "hero.png", "Hero", "", h.admin.ID, v9PNG(t, 8, 8, color.RGBA{R: 200, A: 255})); err != nil {
		t.Fatalf("media.Put: %v", err)
	}
	a := h.post(p, "Alpha", "alpha", "Alpha body")
	bPost := h.post(p, "Bravo", "bravo", "Bravo body")
	_ = h.post(p, "Charlie", "charlie", "Charlie body")

	// 1. Baseline snapshot: every leaf is new and shipped to S3.
	snap1, err := p.CreateBackupSnapshot(ctx, h.admin, BackupCreateRequest{Label: "Initial Launch Baseline", StorageProfileID: prof.ID, IncludeMediaBlobs: true, IncludeResources: true})
	if err != nil {
		t.Fatalf("CreateBackupSnapshot(1): %v", err)
	}
	if snap1.TotalLeaves == 0 || snap1.NewLeaves != snap1.TotalLeaves || snap1.ReusedLeaves != 0 || snap1.TransferredBytes == 0 || snap1.Kind != BackupKindManual {
		t.Fatalf("unexpected baseline manifest: %+v", v10SummaryOnly(snap1))
	}
	if ComputeBackupMerkleRoot(snap1.Leaves) != snap1.MerkleRoot || len(snap1.MerkleRoot) != 64 {
		t.Fatalf("manifest Merkle root must equal recomputed RFC 9162 root")
	}
	hasLeaf := func(s BackupSnapshotManifest, prefix string) bool {
		for _, l := range s.Leaves {
			if strings.HasPrefix(l.Key, prefix) {
				return true
			}
		}
		return false
	}
	if !hasLeaf(snap1, "content/"+a.ID) || !hasLeaf(snap1, v10ResourcePrefix+"orders/") || !hasLeaf(snap1, v10MediaBlobPref) || hasLeaf(snap1, "storage_profiles/") {
		t.Fatalf("expected content/resource/media leaves and no credential leaves")
	}
	chunks1 := v10ChunkCount(h.s3)
	if chunks1 == 0 || h.s3.Handler.AuthFailures() != 0 {
		t.Fatalf("expected SigV4-signed chunks in S3 (chunks=%d, authFailures=%d)", chunks1, h.s3.Handler.AuthFailures())
	}
	if _, ok := h.s3.Handler.Object(h.s3.Bucket, "backups/tenants/t_v10/manifests/"+snap1.ID+".json"); !ok {
		keys := h.s3.Handler.Keys()
		found := false
		for _, k := range keys {
			if strings.HasSuffix(k, "manifests/"+snap1.ID+".json") {
				found = true
			}
		}
		if !found {
			t.Fatalf("manifest object missing in S3; keys=%v", keys)
		}
	}

	// 2. Incremental snapshot: only the edited post's leaves transfer.
	a = h.edit(p, a, "Alpha v2", "Alpha body, revised for launch")
	snap2, err := p.CreateBackupSnapshot(ctx, h.admin, BackupCreateRequest{Label: "V9 Storage & Docs Incremental", StorageProfileID: prof.ID, IncludeMediaBlobs: true, IncludeResources: true})
	if err != nil {
		t.Fatalf("CreateBackupSnapshot(2): %v", err)
	}
	if snap2.ParentSnapshotID != snap1.ID || snap2.ReusedLeaves == 0 || snap2.NewLeaves == 0 || snap2.NewLeaves > 6 ||
		snap2.TransferredBytes >= snap1.TransferredBytes || snap2.ReusedLeaves+snap2.NewLeaves != snap2.TotalLeaves {
		t.Fatalf("expected incremental dedup, got %+v", v10SummaryOnly(snap2))
	}
	if got := v10ChunkCount(h.s3); got != chunks1+snap2.NewLeaves && got > chunks1+snap2.NewLeaves {
		t.Fatalf("expected only new chunks uploaded: before=%d after=%d new=%d", chunks1, got, snap2.NewLeaves)
	}
	if list := p.ListBackupSnapshots("t_v10"); len(list) != 2 || list[0].ID != snap2.ID || list[0].Leaves != nil {
		t.Fatalf("ListBackupSnapshots must return newest first without leaves: %+v", list)
	}

	// 3. Integrity probe passes, then detects tampering of one chunk in S3.
	rep, err := p.VerifyBackupSnapshot(ctx, h.admin, snap2.ID)
	if err != nil || !rep.OK || rep.VerifiedLeaves != snap2.TotalLeaves || rep.ComputedMerkleRoot != snap2.MerkleRoot || !rep.AttestationOK {
		t.Fatalf("expected clean verification, got %+v err=%v", rep, err)
	}
	var target BackupLeafDigest
	for _, l := range snap2.Leaves {
		if l.Key == "content/"+bPost.ID {
			target = l
		}
	}
	chunkKey := v10ChunkKey(snap2.StoragePrefix, target.SHA256)
	original, _, err := p.v9Read(ctx, prof, chunkKey)
	if err != nil {
		t.Fatalf("read chunk: %v", err)
	}
	if _, err := p.v9Put(ctx, prof, chunkKey, []byte(`{"tampered":true}`), "application/octet-stream", nil, false); err != nil {
		t.Fatalf("tamper put: %v", err)
	}
	bad, err := p.VerifyBackupSnapshot(ctx, h.admin, snap2.ID)
	if err != nil || bad.OK || len(bad.MissingOrCorruptKeys) == 0 || bad.MissingOrCorruptKeys[0] != target.Key || bad.ComputedMerkleRoot == snap2.MerkleRoot {
		t.Fatalf("expected tamper detection, got %+v err=%v", bad, err)
	}
	if got, _ := p.GetBackupSnapshot("t_v10", snap2.ID); got.LastVerifyOK || got.LastVerifiedAt.IsZero() {
		t.Fatalf("expected failed verification to be recorded")
	}
	if _, err := p.RestoreBackupSnapshot(ctx, h.admin, BackupRestoreOptions{SnapshotID: snap2.ID}); !errors.Is(err, ErrBackupIntegrity) {
		t.Fatalf("restore of a tampered snapshot must be refused, got %v", err)
	}
	if _, err := p.v9Put(ctx, prof, chunkKey, original, "application/octet-stream", nil, false); err != nil {
		t.Fatalf("repair put: %v", err)
	}
	if ok, _ := p.VerifyBackupSnapshot(ctx, h.admin, snap2.ID); !ok.OK {
		t.Fatalf("expected verification to pass after repair: %+v", ok)
	}

	// 4. Edge cache entry that must be purged by restore.
	edge := p.WrapPublicEdgeCache(p.PublicSiteHandler(PublicSiteOptions{}))
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		edge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://site.rawgo.test"+path, nil))
		return rec
	}
	if r1, r2 := get("/"), get("/"); r1.Header().Get("X-RawGo-Edge-Cache") != "MISS" || r2.Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("expected MISS then HIT, got %q %q", r1.Header().Get("X-RawGo-Edge-Cache"), r2.Header().Get("X-RawGo-Edge-Cache"))
	}

	// 5. Dry run changes nothing; real restore swaps atomically in < 1ms and takes a safety checkpoint.
	delta := h.post(p, "Delta (after snapshots)", "delta", "Delta body")
	if err := p.DeleteRecord(ctx, h.admin, "orders", fmt.Sprint(order["id"]), true); err != nil {
		t.Fatalf("DeleteRecord: %v", err)
	}
	dry, err := p.RestoreBackupSnapshot(ctx, h.admin, BackupRestoreOptions{SnapshotID: snap1.ID, DryRun: true})
	if err != nil || !dry.DryRun || dry.RestoredContent != 3 || dry.RestoredResources != 1 || dry.RestoredMedia != 1 || dry.SafetyCheckpointID != "" {
		t.Fatalf("unexpected dry run: %+v err=%v", dry, err)
	}
	if _, ok := v10ContentTitle(p, delta.ID); !ok {
		t.Fatalf("dry run must not change live state")
	}
	res, err := p.RestoreBackupSnapshot(ctx, h.admin, BackupRestoreOptions{SnapshotID: snap1.ID})
	if err != nil {
		t.Fatalf("RestoreBackupSnapshot: %v", err)
	}
	if res.SwapDurationMicros >= 1000 || res.SafetyCheckpointID == "" || res.RestoredContent != 3 {
		t.Fatalf("expected <1ms atomic swap with safety checkpoint, got %+v", res)
	}
	if title, _ := v10ContentTitle(p, a.ID); title != "Alpha" {
		t.Fatalf("expected Alpha restored to baseline title, got %q", title)
	}
	if _, ok := v10ContentTitle(p, delta.ID); ok {
		t.Fatalf("post created after the snapshot must be gone after full restore")
	}
	if _, err := p.store.Get(ctx, "orders", "t_v10", fmt.Sprint(order["id"])); err != nil {
		t.Fatalf("deleted resource record must be restored with its original ID: %v", err)
	}
	safety, ok := p.GetBackupSnapshot("t_v10", res.SafetyCheckpointID)
	if !ok || safety.Kind != BackupKindPreRestoreSafety {
		t.Fatalf("expected pre_restore_safety checkpoint, got %+v", v10SummaryOnly(safety))
	}
	if p.v10.edge.len() != 0 {
		t.Fatalf("restore must purge the edge cache")
	}
	if id, ok := p.LastRestoreUndoAvailable("t_v10"); !ok || id != res.SafetyCheckpointID {
		t.Fatalf("undo must point at the safety checkpoint")
	}

	// 6. Undo brings back the pre-restore state.
	undo, err := p.UndoLastRestore(ctx, h.admin)
	if err != nil || undo.SnapshotID != res.SafetyCheckpointID {
		t.Fatalf("UndoLastRestore: %+v err=%v", undo, err)
	}
	if title, _ := v10ContentTitle(p, a.ID); title != "Alpha v2" {
		t.Fatalf("undo must restore the edited title, got %q", title)
	}
	if _, ok := v10ContentTitle(p, delta.ID); !ok {
		t.Fatalf("undo must bring back the post created after the snapshot")
	}
	if _, err := p.UndoLastRestore(ctx, h.admin); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second undo must report nothing to undo, got %v", err)
	}

	// 7. Selective restore (content only) leaves settings untouched.
	if _, err := p.UpdateSettings(ctx, h.admin, "general", map[string]any{"site_title": "Renamed Site"}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if _, err := p.RestoreBackupSnapshot(ctx, h.admin, BackupRestoreOptions{SnapshotID: snap1.ID, RestoreContent: true, SkipSafetyCheckpoint: true}); err != nil {
		t.Fatalf("selective restore: %v", err)
	}
	if fmt.Sprint(p.GetSettingsValues("t_v10")["general"]["site_title"]) != "Renamed Site" {
		t.Fatalf("content-only restore must not touch settings")
	}

	// 8. HTTP verify endpoint + retention + delete GC.
	vr := h.jsonPOST("/admin/api/backups/"+snap1.ID+"/verify", map[string]any{})
	if vr.Code != http.StatusOK || !strings.Contains(vr.Body.String(), `"ok":true`) {
		t.Fatalf("verify API: %d %s", vr.Code, vr.Body.String())
	}
	if _, err := p.SaveBackupRetentionPolicy(ctx, h.admin, BackupRetentionPolicy{MaxTotalSnapshots: 2, TargetProfileID: prof.ID}); err != nil {
		t.Fatalf("SaveBackupRetentionPolicy: %v", err)
	}
	if _, err := p.SaveBackupRetentionPolicy(ctx, h.admin, BackupRetentionPolicy{KeepDaily: -1}); err == nil {
		t.Fatalf("negative retention must be rejected")
	}
	before := len(p.ListBackupSnapshots("t_v10"))
	removed, err := p.EnforceBackupRetention(ctx, h.admin)
	if err != nil || removed != before-2 || len(p.ListBackupSnapshots("t_v10")) != 2 {
		t.Fatalf("retention: removed=%d before=%d err=%v", removed, before, err)
	}
	remaining := p.ListBackupSnapshots("t_v10")
	for _, s := range remaining {
		if err := p.DeleteBackupSnapshot(ctx, h.admin, s.ID); err != nil {
			t.Fatalf("DeleteBackupSnapshot: %v", err)
		}
	}
	if got := v10ChunkCount(h.s3); got != 0 {
		t.Fatalf("deleting every snapshot must garbage-collect all chunks, %d left", got)
	}
	if _, err := p.CreateBackupSnapshot(ctx, &Principal{ID: "usr_sub", TenantID: "t_v10", Roles: []string{"subscriber"}}, BackupCreateRequest{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("subscribers must not create snapshots, got %v", err)
	}

	// 9. Registry persists across a restart (DataDir).
	p2, err := New(Config{DataDir: p.cfg.DataDir, CSRFSecret: p.cfg.CSRFSecret})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if pol := p2.GetBackupRetentionPolicy("t_v10"); pol.MaxTotalSnapshots != 2 {
		t.Fatalf("retention policy must persist, got %+v", pol)
	}
}

// ---------------------------------------------------------------------------
// Pillar 2
// ---------------------------------------------------------------------------

func TestV10StagingThreeWayDiffConflictsSelectivePromoteSwitchAndPreview(t *testing.T) {
	h := newV10Harness(t, "https://site.rawgo.test", true)
	ctx := context.Background()
	p := h.panel
	a := h.post(p, "Launch Announcement", "launch", "We launch in Q4.")
	b := h.post(p, "Pricing", "pricing", "Pricing starts at $10.")
	c := h.post(p, "Legacy Notes", "legacy", "Old content.")
	p.cms.mu.Lock()
	p.cms.Comments["cmt_live_1"] = Comment{ID: "cmt_live_1", ContentID: a.ID, ContentType: "post", Status: "approved", CreatedAt: time.Now()}
	p.cms.Users["usr_live_1"] = UserAccount{ID: "usr_live_1", Username: "reader", Email: "reader@example.com"}
	p.cms.mu.Unlock()

	env, err := p.CreateStagingEnvironment(ctx, h.admin, "Q4 Launch Sandbox", "q4-launch-sandbox", "Pricing + launch rework")
	if err != nil {
		t.Fatalf("CreateStagingEnvironment: %v", err)
	}
	if env.Status != "active" || env.Slug != "q4-launch-sandbox" || !strings.HasPrefix(env.BaseSnapshotID, "base-") {
		t.Fatalf("unexpected env: %+v", env)
	}
	if _, err := p.CreateStagingEnvironment(ctx, h.admin, "Dup", "q4-launch-sandbox", ""); err == nil {
		t.Fatalf("duplicate slug must be rejected")
	}
	stg, ok := p.StagingPanel("t_v10", "q4-launch-sandbox")
	if !ok || stg == p || stg.media != p.media || stg.cms == p.cms {
		t.Fatalf("StagingPanel must return a child view sharing media but not CMS state")
	}
	if slug, isStg := stg.IsStagingPanel(); !isStg || slug != env.Slug {
		t.Fatalf("IsStagingPanel: %q %v", slug, isStg)
	}

	// Staging edits.
	h.edit(stg, a, "Launch Announcement — Q4 Edition", "We launch on October 1st with a new pricing model.")
	h.edit(stg, b, "Pricing (staging)", "Pricing starts at $12.")
	d := h.post(stg, "Q4 Landing Page", "q4-landing", "Brand-new landing page.")
	stg.cms.mu.Lock()
	delete(stg.cms.Content, c.ID)
	stg.cms.mu.Unlock()
	if _, err := stg.SaveMenu(ctx, h.admin, "primary", "Primary", []MenuItem{{ID: "m1", Label: "Launch", URL: "/posts/launch"}}); err != nil {
		t.Fatalf("staging SaveMenu: %v", err)
	}
	if _, ok := v10ContentTitle(p, d.ID); ok {
		t.Fatalf("staging content must not leak into live")
	}
	// Live edits after the sandbox was created: B conflicts, E is live-only, operational data grows.
	h.edit(p, b, "Pricing (live hotfix)", "Pricing starts at $11.")
	e := h.post(p, "Live-only Hotfix Post", "hotfix", "Shipped directly to production.")
	p.cms.mu.Lock()
	p.cms.Comments["cmt_live_2"] = Comment{ID: "cmt_live_2", ContentID: a.ID, ContentType: "post", Status: "approved", CreatedAt: time.Now()}
	p.cms.Users["usr_live_2"] = UserAccount{ID: "usr_live_2", Username: "buyer", Email: "buyer@example.com"}
	p.cms.FormSubmissions["sub_1"] = FormSubmission{ID: "sub_1"}
	p.cms.mu.Unlock()

	diff, err := p.DiffStagingEnvironment(ctx, h.admin, "q4-launch-sandbox")
	if err != nil {
		t.Fatalf("DiffStagingEnvironment: %v", err)
	}
	byKey := map[string]StagingEntityChange{}
	for _, ch := range diff.Changes {
		byKey[ch.EntityKey] = ch
	}
	if ch := byKey["content/"+a.ID]; ch.ChangeType != "modified" || ch.Conflict || ch.Domain != "content" {
		t.Fatalf("A must be a non-conflicting modification: %+v", ch)
	}
	if ch := byKey["content/"+b.ID]; ch.ChangeType != "modified" || !ch.Conflict || ch.ConflictReason == "" {
		t.Fatalf("B must be a 3-way conflict: %+v", ch)
	}
	if ch := byKey["content/"+d.ID]; ch.ChangeType != "added" {
		t.Fatalf("D must be added: %+v", ch)
	}
	if ch := byKey["content/"+c.ID]; ch.ChangeType != "deleted" {
		t.Fatalf("C must be deleted: %+v", ch)
	}
	menuKey := "menus/t_v10:primary"
	if ch := byKey[menuKey]; ch.Domain != "menu" || ch.ChangeType != "added" {
		t.Fatalf("staged primary menu must be an added menu change: %+v", ch)
	}
	if _, ok := byKey["content/"+e.ID]; ok {
		t.Fatalf("live-only changes must not appear as staged changes")
	}
	for k := range byKey {
		if strings.HasPrefix(k, "comments/") || strings.HasPrefix(k, "users/") {
			t.Fatalf("operational data must never be part of the diff: %s", k)
		}
	}
	if diff.ConflictCount != 1 || diff.AddedCount < 2 || diff.DeletedCount != 1 || diff.PreservedLiveCounts["comments"] != 2 || diff.PreservedLiveCounts["users"] != 2 {
		t.Fatalf("unexpected counts: %+v", diff)
	}
	sawInsert := false
	for _, hk := range byKey["content/"+a.ID].Hunks {
		if hk.Op == "insert" && strings.Contains(hk.Line, "Q4 Edition") {
			sawInsert = true
		}
	}
	if !sawInsert || diff.Changes[0].EntityKey != "content/"+b.ID {
		t.Fatalf("expected title hunk and conflicts sorted first: %+v", diff.Changes[0])
	}

	// Edge entries for the purge assertion.
	edge := p.WrapPublicEdgeCache(p.PublicSiteHandler(PublicSiteOptions{}))
	edgeGet := func(path string) string {
		rec := httptest.NewRecorder()
		edge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://site.rawgo.test"+path, nil))
		return rec.Header().Get("X-RawGo-Edge-Cache")
	}
	edgeGet("/posts/launch")
	edgeGet("/posts/hotfix")

	// Selective promote of one entity: only that post (plus listings) is purged from the edge cache.
	one, err := p.PromoteStagingEnvironment(ctx, h.admin, StagingPromoteRequest{EnvID: "q4-launch-sandbox", EntityKeys: []string{"content/" + a.ID, "content/" + b.ID}, PreserveLiveOperationalData: true})
	if err != nil || one.AppliedCount != 1 || len(one.SkippedConflicts) != 1 || one.AppliedKeys[0] != "content/"+a.ID {
		t.Fatalf("selective promote: %+v err=%v", one, err)
	}
	if got := edgeGet("/posts/launch"); got != "MISS" {
		t.Fatalf("promoted post must be surgically purged (expected MISS), got %s", got)
	}
	if got := edgeGet("/posts/hotfix"); got != "HIT" {
		t.Fatalf("unrelated live post must stay cached (expected HIT), got %s", got)
	}

	// Promote everything else that does not conflict, live operational data preserved.
	rep, err := p.PromoteStagingEnvironment(ctx, h.admin, StagingPromoteRequest{EnvID: "q4-launch-sandbox", PreserveLiveOperationalData: true})
	if err != nil {
		t.Fatalf("PromoteStagingEnvironment: %v", err)
	}
	if len(rep.SkippedConflicts) != 1 || rep.SkippedConflicts[0] != "content/"+b.ID || rep.AppliedCount != len(diff.Changes)-2 ||
		rep.PreservedLiveComments != 2 || rep.PreservedLiveUsers != 2 || rep.PreservedLiveSubmissions != 1 {
		t.Fatalf("unexpected promote report: %+v", rep)
	}
	if safety, ok := p.GetBackupSnapshot("t_v10", rep.SafetyCheckpointID); !ok || safety.Kind != BackupKindPreMergeSafety {
		t.Fatalf("expected pre_merge_safety snapshot")
	}
	if title, _ := v10ContentTitle(p, a.ID); title != "Launch Announcement — Q4 Edition" {
		t.Fatalf("A must be promoted, got %q", title)
	}
	if title, _ := v10ContentTitle(p, b.ID); title != "Pricing (live hotfix)" {
		t.Fatalf("conflicting B must keep the live value, got %q", title)
	}
	if _, ok := v10ContentTitle(p, d.ID); !ok {
		t.Fatalf("D must be added to live")
	}
	if _, ok := v10ContentTitle(p, c.ID); ok {
		t.Fatalf("C must be deleted from live")
	}
	if _, ok := v10ContentTitle(p, e.ID); !ok {
		t.Fatalf("live-only E must be untouched")
	}
	if mn, ok := p.GetMenu("t_v10", "primary"); !ok || len(mn.Items) != 1 {
		t.Fatalf("staged menu must be promoted: %+v", mn)
	}
	p.cms.mu.RLock()
	nComments, nUsers := len(p.cms.Comments), len(p.cms.Users)
	p.cms.mu.RUnlock()
	if nComments != 2 || nUsers != 2 {
		t.Fatalf("live comments/users must be preserved: %d/%d", nComments, nUsers)
	}
	if got := edgeGet("/posts/hotfix"); got != "MISS" {
		t.Fatalf("promoting the primary menu must purge every page tagged menu:primary, got %s", got)
	}

	// Explicit overwrite of the conflict.
	rep2, err := p.PromoteStagingEnvironment(ctx, h.admin, StagingPromoteRequest{EnvID: env.ID, EntityKeys: []string{"content/" + b.ID}, AllowOverwriteConflicts: true, PreserveLiveOperationalData: true})
	if err != nil || rep2.AppliedCount != 1 {
		t.Fatalf("conflict overwrite: %+v err=%v", rep2, err)
	}
	if title, _ := v10ContentTitle(p, b.ID); title != "Pricing (staging)" {
		t.Fatalf("overwrite must apply staging B, got %q", title)
	}
	after, _ := p.DiffStagingEnvironment(ctx, h.admin, env.ID)
	if len(after.Changes) != 0 {
		t.Fatalf("diff must be empty after promotion: %+v", after.Changes)
	}
	if got, _ := p.GetStagingEnvironment("t_v10", env.ID); got.Status != "promoted" || got.PromotedAt.IsZero() {
		t.Fatalf("env must be marked promoted: %+v", got)
	}

	// Sync live into staging: live-only E flows in, staged-only edits are kept.
	stagedOnly := h.post(stg, "Staged-only Draft", "staged-only", "Only in staging.")
	if _, err := p.SyncLiveIntoStaging(ctx, h.admin, env.Slug); err != nil {
		t.Fatalf("SyncLiveIntoStaging: %v", err)
	}
	if _, ok := v10ContentTitle(stg, e.ID); !ok {
		t.Fatalf("sync must bring live-only content into staging")
	}
	if _, ok := v10ContentTitle(stg, stagedOnly.ID); !ok {
		t.Fatalf("sync must keep staged-only content")
	}
	synced, _ := p.DiffStagingEnvironment(ctx, h.admin, env.Slug)
	if len(synced.Changes) != 1 || synced.Changes[0].EntityKey != "content/"+stagedOnly.ID {
		t.Fatalf("after sync only the staged-only post should be pending: %+v", synced.Changes)
	}

	// Operator environment switcher (HttpOnly cookie) + staging admin + preview.
	sw := h.jsonPOST("/admin/api/staging/switch", map[string]any{"env": env.Slug})
	if sw.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", sw.Code, sw.Body.String())
	}
	var envCookie *http.Cookie
	for _, ck := range sw.Result().Cookies() {
		if ck.Name == v10EnvCookieName {
			envCookie = ck
		}
	}
	if envCookie == nil || envCookie.Value != env.Slug || !envCookie.HttpOnly || envCookie.Path != "/admin" {
		t.Fatalf("expected HttpOnly rawgo_admin_env cookie, got %+v", envCookie)
	}
	staged := h.do(http.MethodGet, "/admin/cms/post", nil, nil, envCookie)
	body := staged.Body.String()
	if staged.Code != http.StatusOK || !strings.Contains(body, "Staged-only Draft") || !strings.Contains(body, `id="wp-admin-bar-rg-env" class="rg-adminbar-env is-staging"`) || !strings.Contains(body, "Staging: Q4 Launch Sandbox") {
		t.Fatalf("staging-mode admin must render staging content and the staging badge (code=%d)", staged.Code)
	}
	live := h.do(http.MethodGet, "/admin/cms/post", nil, nil)
	if strings.Contains(live.Body.String(), "Staged-only Draft") || !strings.Contains(live.Body.String(), "is-production") {
		t.Fatalf("production admin must not show staging content")
	}
	tools := h.do(http.MethodGet, "/admin/tools-staging", nil, nil, envCookie)
	if !strings.Contains(tools.Body.String(), "rg-staging-active-banner") || !strings.Contains(tools.Body.String(), "is-staging") {
		t.Fatalf("staging tools page must show the active banner while switched")
	}
	pv := h.do(http.MethodGet, "/admin/staging/"+env.Slug+"/preview/posts/staged-only", nil, nil)
	if pv.Code != http.StatusOK || !strings.Contains(pv.Body.String(), "Staged-only Draft") || pv.Header().Get("X-RawGo-Environment") != "staging:"+env.Slug {
		t.Fatalf("staging preview: %d", pv.Code)
	}
	back := h.jsonPOST("/admin/api/staging/switch", map[string]any{"env": ""}, envCookie)
	cleared := false
	for _, ck := range back.Result().Cookies() {
		if ck.Name == v10EnvCookieName && ck.MaxAge < 0 {
			cleared = true
		}
	}
	if back.Code != http.StatusOK || !cleared {
		t.Fatalf("switching back to production must clear the cookie")
	}
	if err := p.DeleteStagingEnvironment(ctx, h.admin, env.Slug); err != nil {
		t.Fatalf("DeleteStagingEnvironment: %v", err)
	}
	if _, ok := p.StagingPanel("t_v10", env.Slug); ok {
		t.Fatalf("deleted env must be gone")
	}
}

func TestV10PortableCloneBundleVerifyRewriteDryRunAndTamper(t *testing.T) {
	src := newV10Harness(t, "https://old.rawgo.test", false)
	ctx := context.Background()
	_ = src.post(src.panel, "Hello Migration", "hello", "Visit https://old.rawgo.test/pricing for details.")
	if _, err := src.panel.media.Put(ctx, "t_v10", "logo.png", "Logo", "", "usr_admin", v9PNG(t, 4, 4, color.RGBA{B: 255, A: 255})); err != nil {
		t.Fatalf("media.Put: %v", err)
	}
	var buf bytes.Buffer
	root, err := src.panel.ExportPortableCloneBundle(ctx, src.admin, &buf, true)
	if err != nil || len(root) != 64 {
		t.Fatalf("ExportPortableCloneBundle: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("bundle is not a zip: %v", err)
	}
	hasManifest := false
	for _, f := range zr.File {
		if f.Name == "rawgo-clone.json" {
			hasManifest = true
		}
	}
	if !hasManifest {
		t.Fatalf("bundle must contain rawgo-clone.json")
	}
	// HTTP export path (binary download, not SDSPA).
	ex := src.do(http.MethodGet, "/admin/api/staging/clone-export?include_media=1", nil, nil)
	if ex.Code != http.StatusOK || ex.Header().Get("Content-Type") != "application/zip" || ex.Header().Get("X-RawGo-Clone-Merkle-Root") == "" {
		t.Fatalf("clone-export HTTP: %d %v", ex.Code, ex.Header())
	}

	dst := newV10Harness(t, "https://new.rawgo.test", false)
	dry, err := dst.panel.ImportPortableCloneBundle(ctx, dst.admin, bytes.NewReader(buf.Bytes()), int64(buf.Len()), "https://new.rawgo.test", true)
	if err != nil || !dry.DryRun || dry.RestoredContent != 1 || dry.RestoredMedia != 1 {
		t.Fatalf("dry-run import: %+v err=%v", dry, err)
	}
	if len(dst.panel.ListContent("t_v10", "post", "", "")) != 0 {
		t.Fatalf("dry run must not change the target")
	}
	// HTTP import with raw zip body.
	imp := dst.do(http.MethodPost, "/admin/api/staging/clone-import?target_site_url="+url.QueryEscape("https://new.rawgo.test"), bytes.NewReader(buf.Bytes()), map[string]string{
		"Content-Type": "application/zip", "Accept": "application/json", "X-CSRF-Token": dst.panel.IssueCSRFToken(dst.admin)})
	if imp.Code != http.StatusOK {
		t.Fatalf("clone-import HTTP: %d %s", imp.Code, imp.Body.String())
	}
	items := dst.panel.ListContent("t_v10", "post", "", "")
	if len(items) != 1 || items[0].Title != "Hello Migration" {
		t.Fatalf("expected imported post, got %+v", items)
	}
	if txt := items[0].Blocks[0].Text; !strings.Contains(txt, "https://new.rawgo.test/pricing") || strings.Contains(txt, "old.rawgo.test") {
		t.Fatalf("site URL must be rewritten, got %q", txt)
	}
	media, _ := dst.panel.media.List(ctx, "t_v10", "")
	if len(media) != 1 {
		t.Fatalf("media blobs must be re-materialised, got %d", len(media))
	}
	if _, blob, err := dst.panel.media.Get(ctx, "t_v10", media[0].ID); err != nil || len(blob) == 0 {
		t.Fatalf("media blob must be readable: %v", err)
	}
	if _, ok := dst.panel.LastRestoreUndoAvailable("t_v10"); !ok {
		t.Fatalf("import must be undoable via its safety checkpoint")
	}

	// Tampered bundle: flip one leaf → rejected.
	var tampered bytes.Buffer
	zw := zip.NewWriter(&tampered)
	flipped := false
	for _, f := range zr.File {
		rc, _ := f.Open()
		data, _ := io.ReadAll(rc)
		rc.Close()
		if !flipped && strings.HasPrefix(f.Name, "leaves/") && len(data) > 2 {
			data = append([]byte("X"), data[1:]...)
			flipped = true
		}
		w, _ := zw.Create(f.Name)
		_, _ = w.Write(data)
	}
	_ = zw.Close()
	if _, err := dst.panel.ImportPortableCloneBundle(ctx, dst.admin, bytes.NewReader(tampered.Bytes()), int64(tampered.Len()), "", true); !errors.Is(err, ErrBackupIntegrity) {
		t.Fatalf("tampered bundle must be rejected, got %v", err)
	}
	if _, err := dst.panel.ImportPortableCloneBundle(ctx, dst.admin, strings.NewReader("not a zip"), 9, "", true); !errors.Is(err, ErrBackupIntegrity) {
		t.Fatalf("garbage must be rejected, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// Pillar 3
// ---------------------------------------------------------------------------

type v10Upstream struct {
	calls   atomic.Int64
	version atomic.Int64
	gate    chan struct{}
}

func (u *v10Upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.calls.Add(1)
	if u.gate != nil {
		<-u.gate
	}
	switch {
	case r.URL.Path == "/set-cookie":
		http.SetCookie(w, &http.Cookie{Name: "visitor", Value: "abc"})
		_, _ = io.WriteString(w, "<html><body>personal</body></html>")
		return
	case r.URL.Path == "/missing":
		http.NotFound(w, r)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/posts/")
	RecordEdgeSurrogateKeys(w, "post:"+id, "type:post", "archive:home")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `<!DOCTYPE html><html><head><title>%s</title></head><body><header><img src="/logo.svg" alt="Logo" loading="eager"></header>`+
		`<main><h1>Post %s v%d</h1><img src="/media/hero.jpg?w=1200&amp;h=600" alt="Hero"><p>%s</p><img src="/media/second.jpg" alt="Second">`+
		`<pre><img src="/in-pre.png"></pre><script>var s = '<img src="/in-script.png">';</script><img src="/third.png" decoding="sync" alt=""></main></body></html>`,
		id, id, u.version.Load(), strings.Repeat("Lorem ipsum dolor sit amet. ", 40))
}

func TestV10EdgeCacheSurrogateKeysSingleflightSWRBypassCWVAndETag(t *testing.T) {
	h := newV10Harness(t, "https://site.rawgo.test", false)
	p := h.panel
	ctx := context.Background()
	up := &v10Upstream{}
	edge := p.WrapPublicEdgeCache(up)
	get := func(path string, hdr map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://site.rawgo.test"+path, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		edge.ServeHTTP(rec, req)
		return rec
	}
	state := func(rec *httptest.ResponseRecorder) string { return rec.Header().Get("X-RawGo-Edge-Cache") }

	// MISS → HIT with surrogate keys, strong ETag, and CWV hints.
	r1 := get("/posts/1", nil)
	r2 := get("/posts/1", nil)
	if state(r1) != "MISS" || state(r2) != "HIT" || up.calls.Load() != 1 {
		t.Fatalf("expected MISS then HIT with 1 upstream call, got %s %s calls=%d", state(r1), state(r2), up.calls.Load())
	}
	if r2.Header().Get("Cache-Tag") != "archive:home,post:1,type:post" || r2.Header().Get("Surrogate-Key") != "archive:home post:1 type:post" {
		t.Fatalf("surrogate headers: %q / %q", r2.Header().Get("Cache-Tag"), r2.Header().Get("Surrogate-Key"))
	}
	etag := r2.Header().Get("ETag")
	if !strings.HasPrefix(etag, `"`) || strings.HasPrefix(etag, "W/") || etag != r1.Header().Get("ETag") {
		t.Fatalf("expected identical strong ETags, got %q / %q", etag, r1.Header().Get("ETag"))
	}
	body := r2.Body.String()
	if !strings.Contains(body, `<img src="/media/hero.jpg?w=1200&amp;h=600" alt="Hero" fetchpriority="high" decoding="async">`) {
		t.Fatalf("first content image without loading= must become the LCP candidate:\n%s", body)
	}
	if !strings.Contains(body, `<img src="/media/second.jpg" alt="Second" loading="lazy" decoding="async">`) ||
		!strings.Contains(body, `<img src="/third.png" decoding="sync" alt="" loading="lazy">`) {
		t.Fatalf("subsequent images must be lazy (keeping explicit decoding):\n%s", body)
	}
	if !strings.Contains(body, `<img src="/logo.svg" alt="Logo" loading="eager">`) || !strings.Contains(body, `<pre><img src="/in-pre.png"></pre>`) ||
		!strings.Contains(body, `var s = '<img src="/in-script.png">';`) {
		t.Fatalf("images with loading=, inside <pre>, or inside <script> must be untouched:\n%s", body)
	}
	if link := r2.Header().Get("Link"); link != `</media/hero.jpg?w=1200&h=600>; rel=preload; as=image; fetchpriority=high` {
		t.Fatalf("expected LCP preload Link header, got %q", link)
	}
	if !strings.Contains(body, `<script type="speculationrules">`) || !strings.Contains(body, `"eagerness":"conservative"`) || !strings.Contains(body, `"/admin/*"`) ||
		strings.Index(body, `type="speculationrules"`) > strings.Index(body, "</body>") {
		t.Fatalf("expected conservative speculation rules before </body>")
	}
	if csp := r2.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self' 'inline-speculation-rules'") || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("CSP must allow only inline speculation rules, got %q", csp)
	}
	if cc := r2.Header().Get("Cache-Control"); !strings.Contains(cc, "must-revalidate") || strings.Contains(cc, "no-store") {
		t.Fatalf("edge must publish a revalidating Cache-Control, got %q", cc)
	}

	// 304 + gzip negotiation.
	if r := get("/posts/1", map[string]string{"If-None-Match": etag}); r.Code != http.StatusNotModified || r.Body.Len() != 0 || r.Header().Get("ETag") != etag {
		t.Fatalf("expected 304 for matching If-None-Match, got %d", r.Code)
	}
	gz := get("/posts/1", map[string]string{"Accept-Encoding": "gzip, br"})
	if gz.Header().Get("Content-Encoding") != "gzip" || gz.Header().Get("Vary") != "Accept-Encoding" || gz.Header().Get("ETag") == etag {
		t.Fatalf("expected gzip variant with Vary and distinct ETag, got %v", gz.Header())
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	plain, _ := io.ReadAll(zr)
	if string(plain) != body {
		t.Fatalf("gzip body must decode to the identity body")
	}
	if r := get("/posts/1", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": gz.Header().Get("ETag")}); r.Code != http.StatusNotModified {
		t.Fatalf("gzip ETag must revalidate to 304, got %d", r.Code)
	}

	// Web cache deception guard.
	calls := up.calls.Load()
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"session cookie": get("/posts/1", nil, &http.Cookie{Name: "rawgo_showcase_session", Value: "s"}),
		"auth cookie":    get("/posts/1", nil, &http.Cookie{Name: "auth_token", Value: "s"}),
		"authorization":  get("/posts/1", map[string]string{"Authorization": "Bearer x"}),
		"preview":        get("/posts/1?preview=1", nil),
		"rg_env":         get("/posts/1?rg_env=staging", nil),
		"token":          get("/posts/1?token=abc", nil),
		"admin":          get("/admin/cms/post", nil),
		"download":       get("/dl/file/med_1", nil),
		"personalized":   get("/account/orders", nil),
	} {
		if state(rec) != "BYPASS" {
			t.Fatalf("%s: expected BYPASS, got %q", name, state(rec))
		}
	}
	if up.calls.Load() != calls+9 {
		t.Fatalf("every BYPASS must reach the origin")
	}
	postReq := httptest.NewRequest(http.MethodPost, "http://site.rawgo.test/posts/1", strings.NewReader("x"))
	postRec := httptest.NewRecorder()
	edge.ServeHTTP(postRec, postReq)
	if state(postRec) != "BYPASS" {
		t.Fatalf("POST must BYPASS")
	}
	if state(get("/posts/1", nil, &http.Cookie{Name: "_ga", Value: "GA1.1"})) != "HIT" {
		t.Fatalf("analytics cookies must not defeat the cache")
	}
	if a, b := get("/set-cookie", nil), get("/set-cookie", nil); state(a) != "BYPASS" || state(b) != "BYPASS" || len(b.Result().Cookies()) == 0 {
		t.Fatalf("responses setting cookies must never be cached")
	}
	if state(get("/missing", nil)) != "BYPASS" || state(get("/missing", nil)) != "BYPASS" {
		t.Fatalf("non-200 responses must BYPASS")
	}
	if state(get("/posts/1?utm_source=newsletter", nil)) != "HIT" {
		t.Fatalf("tracking params must normalise to the same cache key")
	}

	// Surgical tag invalidation.
	get("/posts/2", nil)
	if state(get("/posts/2", nil)) != "HIT" {
		t.Fatalf("post 2 should be cached")
	}
	n, err := p.InvalidateEdgeCacheByTags(ctx, h.admin, "post:1")
	if err != nil || n != 1 {
		t.Fatalf("expected exactly 1 entry purged for post:1, got %d err=%v", n, err)
	}
	if state(get("/posts/1", nil)) != "MISS" || state(get("/posts/2", nil)) != "HIT" {
		t.Fatalf("tag purge must be surgical")
	}
	if ok, _ := p.InvalidateEdgeCacheURL(ctx, h.admin, "/posts/2"); !ok || state(get("/posts/2", nil)) != "MISS" {
		t.Fatalf("URL purge must drop /posts/2")
	}
	st := p.GetEdgeCacheStats("t_v10")
	if st.Entries != 2 || st.TagCounts["type:post"] != 2 || st.Hits == 0 || st.Misses == 0 || st.HitRatio <= 0 || st.Invalidations < 2 || st.BypassedUnsafe < 10 ||
		st.P99LatencyMicros < st.P50LatencyMicros || len(st.TopEntries) != 2 || st.BytesUsed == 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	// Singleflight: 20 concurrent misses → 1 upstream render.
	gated := &v10Upstream{gate: make(chan struct{})}
	sf := p.WrapPublicEdgeCache(gated)
	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, 20)
	before := p.GetEdgeCacheStats("").CoalescedWaiters
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			sf.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://site.rawgo.test/posts/hot", nil))
			results[i] = rec
		}(i)
	}
	deadline := time.Now().Add(5 * time.Second)
	for p.GetEdgeCacheStats("").CoalescedWaiters-before < 19 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	close(gated.gate)
	wg.Wait()
	if gated.calls.Load() != 1 || p.GetEdgeCacheStats("").CoalescedWaiters-before != 19 {
		t.Fatalf("expected 1 upstream call and 19 coalesced waiters, got calls=%d waiters=%d", gated.calls.Load(), p.GetEdgeCacheStats("").CoalescedWaiters-before)
	}
	misses := 0
	for _, rec := range results {
		if rec.Code != http.StatusOK || rec.Body.String() != results[0].Body.String() {
			t.Fatalf("all coalesced requests must receive the same 200 body")
		}
		if state(rec) == "MISS" {
			misses++
		}
	}
	if misses != 1 {
		t.Fatalf("exactly one request should report MISS, got %d", misses)
	}

	// Stale-while-revalidate: expired-but-within-SWR serves STALE immediately and refreshes in background.
	key, _, _ := edgeCacheKey(httptest.NewRequest(http.MethodGet, "http://site.rawgo.test/posts/1", nil))
	sh := p.v10.edge.shard(key)
	sh.mu.Lock()
	sh.entries[key].expiresAt = time.Now().Add(-time.Second)
	sh.mu.Unlock()
	up.version.Store(2)
	callsBefore := up.calls.Load()
	stale := get("/posts/1", nil)
	if state(stale) != "STALE" || !strings.Contains(stale.Body.String(), "Post 1 v0") {
		t.Fatalf("expected STALE serve of the old body, got %s", state(stale))
	}
	p.v10.edge.revalWG.Wait()
	fresh := get("/posts/1", nil)
	if up.calls.Load() != callsBefore+1 || state(fresh) != "HIT" || !strings.Contains(fresh.Body.String(), "Post 1 v2") {
		t.Fatalf("expected async revalidation to refresh the entry, got %s calls=%d", state(fresh), up.calls.Load()-callsBefore)
	}
	if p.GetEdgeCacheStats("").StaleHits == 0 {
		t.Fatalf("stale hits must be counted")
	}
	sh.mu.Lock()
	sh.entries[key].expiresAt = time.Now().Add(-2 * time.Hour)
	sh.entries[key].staleUntil = time.Now().Add(-time.Hour)
	sh.mu.Unlock()
	if state(get("/posts/1", nil)) != "MISS" {
		t.Fatalf("entries beyond the SWR window must be re-rendered synchronously")
	}

	// Config: disabling bypasses + purges; config round-trips with defaults.
	cfg := p.GetEdgePerformanceConfig("t_v10")
	if !cfg.Enabled || cfg.DefaultTTLSeconds != 300 || cfg.MaxBytes != 64<<20 || cfg.MaxEntries != 2048 || cfg.StaleWhileRevalidateSeconds != 60 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	cfg.Enabled = false
	if _, err := p.SaveEdgePerformanceConfig(ctx, h.admin, cfg); err != nil {
		t.Fatalf("SaveEdgePerformanceConfig: %v", err)
	}
	if p.v10.edge.len() != 0 || state(get("/posts/1", nil)) != "BYPASS" {
		t.Fatalf("disabled cache must purge and bypass")
	}
	cfg.Enabled, cfg.BypassQueryParams = true, []string{"add-to-cart", " ", "add-to-cart"}
	saved, _ := p.SaveEdgePerformanceConfig(ctx, h.admin, cfg)
	if len(saved.BypassQueryParams) != 1 || state(get("/posts/1?add-to-cart=9", nil)) != "BYPASS" {
		t.Fatalf("custom bypass params must apply: %+v", saved)
	}
	if n, _ := p.PurgeAllEdgeCache(ctx, h.admin); n < 0 || p.v10.edge.len() != 0 {
		t.Fatalf("purge all must empty the cache")
	}
}

func TestV10EdgeAutoSurgicalPurgeOnContentSaveAndWarmer(t *testing.T) {
	h := newV10Harness(t, "https://site.rawgo.test", false)
	p := h.panel
	ctx := context.Background()
	one := h.post(p, "First Story", "first-story", "Body one")
	two := h.post(p, "Second Story", "second-story", "Body two")
	edge := p.WrapPublicEdgeCache(p.PublicSiteHandler(PublicSiteOptions{}))
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		edge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://site.rawgo.test"+path, nil))
		return rec
	}
	rep, err := p.WarmEdgeCache(ctx, h.admin, nil, "/posts/does-not-exist")
	if err != nil || rep.URLsCrawled < 3 || rep.Warmed < 3 || rep.Skipped < 1 {
		t.Fatalf("WarmEdgeCache: %+v err=%v", rep, err)
	}
	if got := get("/posts/first-story"); got.Header().Get("X-RawGo-Edge-Cache") != "HIT" || !strings.Contains(got.Header().Get("Cache-Tag"), "post:"+one.ID) {
		t.Fatalf("warmed route must HIT with post surrogate key, got %v", got.Header())
	}
	if get("/").Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("home must be warmed")
	}
	h.edit(p, one, "First Story (updated)", "Body one, updated")
	if got := get("/posts/first-story"); got.Header().Get("X-RawGo-Edge-Cache") != "MISS" || !strings.Contains(got.Body.String(), "First Story (updated)") {
		t.Fatalf("saving a post must purge its page")
	}
	if get("/").Header().Get("X-RawGo-Edge-Cache") != "MISS" {
		t.Fatalf("saving a post must purge archive:home")
	}
	if get("/posts/second-story").Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("unrelated post %s must stay cached", two.ID)
	}
	if _, err := p.SaveMenu(ctx, h.admin, "primary", "Primary", []MenuItem{{ID: "m1", Label: "Home", URL: "/"}}); err != nil {
		t.Fatalf("SaveMenu: %v", err)
	}
	if get("/posts/second-story").Header().Get("X-RawGo-Edge-Cache") != "MISS" {
		t.Fatalf("saving the primary menu must purge pages tagged menu:primary")
	}
	// A staging child never purges live cache.
	if _, err := p.CreateStagingEnvironment(ctx, h.admin, "Sandbox", "sandbox", ""); err != nil {
		t.Fatalf("CreateStagingEnvironment: %v", err)
	}
	child, _ := p.StagingPanel("t_v10", "sandbox")
	get("/posts/second-story")
	childTwo, _, _ := child.GetContent("t_v10", "post", two.ID)
	h.edit(child, childTwo, "Second Story (staging)", "staged")
	if get("/posts/second-story").Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("staging edits must not purge the production edge cache")
	}
	// Authenticated principals (non-cookie auth) are never cached.
	req := httptest.NewRequest(http.MethodGet, "http://site.rawgo.test/posts/second-story?fresh=1", nil)
	req.Header.Set("X-Test-Auth", "admin")
	rec := httptest.NewRecorder()
	edge.ServeHTTP(rec, req)
	req2 := httptest.NewRequest(http.MethodGet, "http://site.rawgo.test/posts/second-story?fresh=1", nil)
	rec2 := httptest.NewRecorder()
	edge.ServeHTTP(rec2, req2)
	if rec.Header().Get("X-RawGo-Edge-Cache") != "BYPASS" || rec2.Header().Get("X-RawGo-Edge-Cache") != "MISS" {
		t.Fatalf("personalised render must not be stored (got %q then %q)", rec.Header().Get("X-RawGo-Edge-Cache"), rec2.Header().Get("X-RawGo-Edge-Cache"))
	}
}

// --- ContinuityEdgeBridge ------------------------------------------------------

type v10FakeBridge struct {
	mu          sync.Mutex
	stores      int
	invalidated [][]string
	purges      int
	rejectAtt   bool
}

func (b *v10FakeBridge) OnSnapshotCreated(_ context.Context, snap BackupSnapshotManifest) (map[string]string, error) {
	return map[string]string{"sth": "sig:" + snap.MerkleRoot[:8], "alg": "test"}, nil
}
func (b *v10FakeBridge) VerifySnapshotAttestation(_ context.Context, snap BackupSnapshotManifest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rejectAtt || snap.Attestation["sth"] != "sig:"+snap.MerkleRoot[:8] {
		return errors.New("bad signature")
	}
	return nil
}
func (b *v10FakeBridge) OnEdgeCacheStore(context.Context, string, EdgeCacheEntry) error {
	b.mu.Lock()
	b.stores++
	b.mu.Unlock()
	return nil
}
func (b *v10FakeBridge) OnEdgeCacheInvalidateTags(_ context.Context, tags []string) (int, error) {
	b.mu.Lock()
	b.invalidated = append(b.invalidated, tags)
	b.mu.Unlock()
	return 0, nil
}
func (b *v10FakeBridge) OnEdgeCachePurgeAll(context.Context) error {
	b.mu.Lock()
	b.purges++
	b.mu.Unlock()
	return nil
}
func (b *v10FakeBridge) DiffTextLines(before, after string) []TextDiffHunk {
	return []TextDiffHunk{{Op: "delete", Line: "bridge-before"}, {Op: "insert", Line: "bridge-after"}}
}

func TestV10ContinuityEdgeBridgeAttestationCacheTierAndDiffer(t *testing.T) {
	h := newV10Harness(t, "", false)
	p := h.panel
	ctx := context.Background()
	if p.ContinuityEdgeBridgeConfigured() {
		t.Fatalf("no bridge expected by default")
	}
	br := &v10FakeBridge{}
	p.SetContinuityEdgeBridge(br)
	if !p.ContinuityEdgeBridgeConfigured() {
		t.Fatalf("bridge must be configured")
	}
	it := h.post(p, "Bridge Post", "bridge-post", "Body")
	snap, err := p.CreateBackupSnapshot(ctx, h.admin, BackupCreateRequest{Label: "attested"})
	if err != nil || snap.Attestation["alg"] != "test" || snap.StorageProfileID != BuiltinStorageProfileID {
		t.Fatalf("expected attested snapshot on the built-in profile: %+v err=%v", v10SummaryOnly(snap), err)
	}
	if rep, _ := p.VerifyBackupSnapshot(ctx, h.admin, snap.ID); !rep.OK || !rep.AttestationOK {
		t.Fatalf("attestation must verify: %+v", rep)
	}
	br.mu.Lock()
	br.rejectAtt = true
	br.mu.Unlock()
	if rep, _ := p.VerifyBackupSnapshot(ctx, h.admin, snap.ID); rep.OK || rep.AttestationOK {
		t.Fatalf("rejected attestation must fail verification: %+v", rep)
	}
	if _, err := p.CreateStagingEnvironment(ctx, h.admin, "Bridge Env", "bridge-env", ""); err != nil {
		t.Fatalf("CreateStagingEnvironment: %v", err)
	}
	child, _ := p.StagingPanel("", "bridge-env")
	h.edit(child, it, "Bridge Post (staged)", "changed")
	diff, _ := p.DiffStagingEnvironment(ctx, h.admin, "bridge-env")
	if len(diff.Changes) != 1 || len(diff.Changes[0].Hunks) != 2 || diff.Changes[0].Hunks[1].Line != "bridge-after" {
		t.Fatalf("bridge differ must be used: %+v", diff.Changes)
	}
	edge := p.WrapPublicEdgeCache(&v10Upstream{})
	rec := httptest.NewRecorder()
	edge.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://x.test/posts/9", nil))
	_, _ = p.InvalidateEdgeCacheByTags(ctx, h.admin, "post:9")
	_, _ = p.PurgeAllEdgeCache(ctx, h.admin)
	br.mu.Lock()
	defer br.mu.Unlock()
	if br.stores != 1 || len(br.invalidated) != 1 || br.invalidated[0][0] != "post:9" || br.purges != 1 {
		t.Fatalf("bridge cache tier hooks: stores=%d invalidated=%v purges=%d", br.stores, br.invalidated, br.purges)
	}
}

func TestV10DiffTextLinesLCS(t *testing.T) {
	h := DiffTextLinesLCS("a\nb\nc\nd", "a\nc\nd\ne")
	var ops []string
	for _, x := range h {
		ops = append(ops, x.Op[:1]+x.Line)
	}
	if got := strings.Join(ops, ","); got != "ea,db,ec,ed,ie" {
		t.Fatalf("unexpected LCS diff: %s", got)
	}
	if len(DiffTextLinesLCS("", "")) != 0 || DiffTextLinesLCS("", "x")[0].Op != "insert" || DiffTextLinesLCS("x", "")[0].Op != "delete" {
		t.Fatalf("edge cases failed")
	}
}

// ---------------------------------------------------------------------------
// wp-admin screens, strict CSP, SDSPA, and progressive forms
// ---------------------------------------------------------------------------

func TestV10AdminScreensStrictCSPSDSPAAndProgressiveForms(t *testing.T) {
	h := newV10Harness(t, "https://site.rawgo.test", false)
	ctx := context.Background()
	p := h.panel
	it := h.post(p, "Screen Post", "screen-post", "Body")
	if _, err := p.CreateBackupSnapshot(ctx, h.admin, BackupCreateRequest{Label: "Initial Launch Baseline", IncludeMediaBlobs: true}); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if _, err := p.CreateStagingEnvironment(ctx, h.admin, "Q4 Launch Sandbox", "q4-launch-sandbox", ""); err != nil {
		t.Fatalf("staging: %v", err)
	}
	child, _ := p.StagingPanel("t_v10", "q4-launch-sandbox")
	h.edit(child, it, "Screen Post <b>staged</b>", "Changed <script>alert(1)</script>")
	edge := p.WrapPublicEdgeCache(p.PublicSiteHandler(PublicSiteOptions{}))
	for i := 0; i < 2; i++ {
		edge.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://site.rawgo.test/", nil))
	}

	screens := map[string][]string{
		"/admin/tools-backups": {`class="rg-continuity-layout"`, `class="postbox rg-snapshot-card"`, `class="rg-merkle-pill"`, `data-backup-verify-btn`, `data-verify-endpoint="/admin/api/backups/`,
			`data-backup-verify-result="`, `data-backup-create-form`, `data-backup-restore-form`, `data-restore-dryrun-btn`, `data-backup-undo-btn`, `class="wp-list-table widefat fixed striped rg-snapshot-table"`,
			`class="subsubsub"`, `data-continuity-job-status`, `<progress class="rg-quota-progress"`},
		"/admin/tools-staging": {`class="rg-staging-env-bar"`, `data-staging-switch-form`, `class="nav-tab-wrapper wp-clearfix"`, `q4-launch-sandbox`},
		"/admin/tools-staging?tab=diff&env=q4-launch-sandbox": {`class="rg-diff-viewer"`, `rg-diff-entity-card is-modified`, `class="rg-diff-hunk-table widefat"`, `<tr class="is-insert">`, `<tr class="is-delete">`,
			`name="entity_keys"`, `data-staging-entity-check`, `data-staging-select-all`, `data-staging-selected-count`, `data-staging-promote-form`, `data-staging-promote-btn`, `class="subsubsub"`, `data-preserved="comments"`},
		"/admin/tools-staging?tab=clone": {`/admin/api/staging/clone-export`, `enctype="multipart/form-data"`, `name="bundle"`},
		"/admin/settings-performance": {`class="rg-perf-kpi-grid"`, `data-kpi="hit_ratio"`, `data-kpi="p95"`, `data-kpi="coalesced"`, `data-edge-purge-tag-form`, `data-edge-purge-all-btn`, `data-edge-warm-btn`,
			`class="wp-list-table widefat fixed striped rg-edge-entries-table"`, `data-edge-sort="hits"`, `archive:home`},
	}
	for path, needles := range screens {
		rec := h.do(http.MethodGet, path, nil, nil)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", path, rec.Code)
		}
		assertCSPClean(t, path, body)
		for _, n := range append(needles, `id="wp-admin-bar-rg-env"`, `id="wp-admin-bar-rg-cache"`, `href="/admin/tools-backups"`, `href="/admin/tools-staging"`, `href="/admin/settings-performance"`, `class="wrap"`) {
			if !strings.Contains(body, n) {
				t.Fatalf("%s: missing %q", path, n)
			}
		}
		if strings.Contains(body, "<script>alert(1)</script>") || strings.Contains(body, "<b>staged</b>") {
			t.Fatalf("%s: diff content must be HTML-escaped", path)
		}
	}
	// SDSPA partial swap keeps outlets + OOB admin bar indicators.
	req := httptest.NewRequest(http.MethodGet, "/admin/tools-backups", nil)
	req.Header.Set(AdminSPAHeader, "1")
	req.Header.Set(AdminSPALayoutHeader, "wp-admin")
	req.Header.Set(AdminSPAOutletsHeader, "adminmenu,wpbody-content")
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Header().Get(AdminSPAPartialHeader) != "1" || !strings.Contains(rec.Body.String(), `data-sdspa-oob="#wp-admin-bar-rg-env"`) || !strings.Contains(rec.Body.String(), "data-backup-verify-btn") {
		t.Fatalf("expected SDSPA partial with env OOB template, headers=%v", rec.Header())
	}
	assertCSPClean(t, "sdspa", rec.Body.String())

	// Progressive (no-JS) form posts → 303 + flash.
	form := url.Values{"_csrf": {p.IssueCSRFToken(h.admin)}, "label": {"Form snapshot"}}
	fr := h.do(http.MethodPost, "/admin/api/backups", strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if fr.Code != http.StatusSeeOther || !strings.Contains(fr.Header().Get("Location"), "/admin/tools-backups") || !strings.Contains(fr.Header().Get("Location"), "flash=") {
		t.Fatalf("form create: %d %v", fr.Code, fr.Header())
	}
	snaps := p.ListBackupSnapshots("t_v10")
	dryForm := url.Values{"_csrf": {p.IssueCSRFToken(h.admin)}, "snapshot_id": {snaps[0].ID}, "dry_run": {"1"}}
	dr := h.do(http.MethodPost, "/admin/api/backups/restore", strings.NewReader(dryForm.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if dr.Code != http.StatusSeeOther || !strings.Contains(dr.Header().Get("Location"), "Dry+run") {
		t.Fatalf("form dry run: %d %v", dr.Code, dr.Header())
	}
	tagForm := url.Values{"_csrf": {p.IssueCSRFToken(h.admin)}, "tags": {"archive:home, theme:active"}}
	tr := h.do(http.MethodPost, "/admin/api/edge/purge-tags", strings.NewReader(tagForm.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"})
	if tr.Code != http.StatusOK || !strings.Contains(tr.Body.String(), `"purged":1`) {
		t.Fatalf("purge-tags JSON: %d %s", tr.Code, tr.Body.String())
	}
	if r := h.do(http.MethodPost, "/admin/api/edge/purge-all", strings.NewReader("x=1"), map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); r.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF must be rejected, got %d", r.Code)
	}
	if r := h.do(http.MethodGet, "/admin/tools-backups", nil, map[string]string{"X-Test-Role": "subscriber"}); r.Code != http.StatusForbidden {
		t.Fatalf("subscriber must be denied, got %d", r.Code)
	}
	wr := h.jsonPOST("/admin/api/edge/warm", map[string]any{"paths": "/posts/screen-post"})
	if wr.Code != http.StatusOK || !strings.Contains(wr.Body.String(), `"urls_crawled"`) {
		t.Fatalf("warm API: %d %s", wr.Code, wr.Body.String())
	}
	kind, msg := p.v10LastJob()
	if kind == "" || msg == "" {
		t.Fatalf("continuity jobs must record status for [data-continuity-job-status]")
	}
}

func TestV10ContinuityJobRealtimeEvents(t *testing.T) {
	h := newV10Harness(t, "", false)
	var mu sync.Mutex
	var kinds []string
	h.panel.OnRealtimeEvent(func(ev AdminRealtimeEvent) {
		if ev.Type == "continuity_job" {
			mu.Lock()
			kinds = append(kinds, ev.ContentID+"|"+ev.Target)
			mu.Unlock()
		}
	})
	if _, err := h.panel.CreateBackupSnapshot(context.Background(), h.admin, BackupCreateRequest{Label: "evt"}); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if _, err := h.panel.WarmEdgeCache(context.Background(), h.admin, nil); err != nil {
		t.Fatalf("warm: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(kinds, ",")
	if !strings.Contains(joined, "backup|[data-continuity-job-status]") || !strings.Contains(joined, "cache_warm|[data-continuity-job-status]") {
		t.Fatalf("expected continuity_job SSE events, got %v", kinds)
	}
}
