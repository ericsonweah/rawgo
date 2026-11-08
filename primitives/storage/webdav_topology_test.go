package storage

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebDAVServerAndWebDAVDisk_FullRFC4918Lifecycle(t *testing.T) {
	ctx := context.Background()
	backing := NewMemoryDisk()

	davSrv, err := NewWebDAVServer(backing, WebDAVServerOptions{
		Prefix: "/dav",
		Authenticator: func(r *http.Request) (string, bool) {
			u, p, ok := r.BasicAuth()
			return u, ok && u == "dav-admin" && p == "secret-pass"
		},
	})
	if err != nil {
		t.Fatalf("NewWebDAVServer: %v", err)
	}
	ts := httptest.NewServer(davSrv)
	defer ts.Close()

	// 1. Verify unauthenticated request is rejected with 401
	unauthResp, err := http.Get(ts.URL + "/dav/")
	if err != nil {
		t.Fatalf("unauth GET: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized, got %d", unauthResp.StatusCode)
	}

	// 2. Verify OPTIONS reports DAV: 1, 2
	optReq, _ := http.NewRequest(http.MethodOptions, ts.URL+"/dav/", nil)
	optReq.SetBasicAuth("dav-admin", "secret-pass")
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS failed: %v", err)
	}
	_ = optResp.Body.Close()
	if !strings.Contains(optResp.Header.Get("DAV"), "2") {
		t.Fatalf("expected DAV: 1, 2 header, got %q", optResp.Header.Get("DAV"))
	}

	// 3. Construct WebDAVDisk client
	davDisk, err := NewWebDAVDisk(WebDAVConfig{
		Endpoint: ts.URL + "/dav",
		Username: "dav-admin",
		Password: "secret-pass",
	})
	if err != nil {
		t.Fatalf("NewWebDAVDisk: %v", err)
	}

	// 4. MKCOL, Put, Get, Stat, ListContents, Copy, Move
	if err := davDisk.MakeDirectory(ctx, "projects/2026"); err != nil {
		t.Fatalf("MakeDirectory: %v", err)
	}
	payload := []byte("WebDAV RFC 4918 object payload")
	putInfo, err := davDisk.Put(ctx, "projects/2026/spec.txt", payload)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if putInfo.Size != int64(len(payload)) {
		t.Fatalf("unexpected Put size: %+v", putInfo)
	}

	got, err := davDisk.Get(ctx, "projects/2026/spec.txt")
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("Get mismatch: err=%v got=%q", err, string(got))
	}

	st, err := davDisk.Stat(ctx, "projects/2026/spec.txt")
	if err != nil || st.Size != int64(len(payload)) || st.SHA256 == "" {
		t.Fatalf("Stat mismatch: err=%v st=%+v", err, st)
	}

	// Verify io/fs.FS compatibility over WebDAVDisk
	fsBytes, err := fs.ReadFile(davDisk.FS(), "projects/2026/spec.txt")
	if err != nil || !bytes.Equal(fsBytes, payload) {
		t.Fatalf("fs.ReadFile over WebDAVDisk failed: %v", err)
	}

	// Copy & Move via WebDAV COPY and MOVE verbs
	if _, err := davDisk.Copy(ctx, "projects/2026/spec.txt", "projects/2026/spec-copy.txt"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if _, err := davDisk.Move(ctx, "projects/2026/spec-copy.txt", "projects/2026/spec-moved.txt"); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if davDisk.Exists(ctx, "projects/2026/spec-copy.txt") || !davDisk.Exists(ctx, "projects/2026/spec-moved.txt") {
		t.Fatalf("expected spec-copy.txt moved to spec-moved.txt")
	}

	// Overwrite: F precondition check (412 Precondition Failed)
	copyNoOverwrite, _ := http.NewRequest("COPY", ts.URL+"/dav/projects/2026/spec.txt", nil)
	copyNoOverwrite.SetBasicAuth("dav-admin", "secret-pass")
	copyNoOverwrite.Header.Set("Destination", ts.URL+"/dav/projects/2026/spec-moved.txt")
	copyNoOverwrite.Header.Set("Overwrite", "F")
	noOvResp, err := http.DefaultClient.Do(copyNoOverwrite)
	if err != nil {
		t.Fatalf("COPY Overwrite: F request failed: %v", err)
	}
	_ = noOvResp.Body.Close()
	if noOvResp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 Precondition Failed for Overwrite: F, got %d", noOvResp.StatusCode)
	}

	// ListContents recursive & non-recursive via PROPFIND
	list, err := davDisk.ListContents(ctx, "projects/2026", false)
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 files in projects/2026, got len=%d err=%v (%+v)", len(list), err, list)
	}

	// 5. PROPPATCH custom dead properties
	if err := davDisk.PropPatch(ctx, "projects/2026/spec.txt", map[string]string{
		"author":     "Ada Lovelace",
		"department": "R&D",
	}, nil); err != nil {
		t.Fatalf("PropPatch set: %v", err)
	}
	dead := davSrv.DeadProperties("projects/2026/spec.txt")
	if dead["author"] != "Ada Lovelace" || dead["department"] != "R&D" {
		t.Fatalf("unexpected dead properties after set: %+v", dead)
	}
	if err := davDisk.PropPatch(ctx, "projects/2026/spec.txt", nil, []string{"department"}); err != nil {
		t.Fatalf("PropPatch remove: %v", err)
	}
	deadAfter := davSrv.DeadProperties("projects/2026/spec.txt")
	if _, exists := deadAfter["department"]; exists || deadAfter["author"] != "Ada Lovelace" {
		t.Fatalf("unexpected dead properties after remove: %+v", deadAfter)
	}

	// 6. LOCK & UNLOCK Class 2 write locking enforcement
	lockTok, err := davDisk.Lock(ctx, "projects/2026/spec.txt", "editor-session-1", 5*time.Minute)
	if err != nil || !strings.HasPrefix(lockTok, "opaquelocktoken:") {
		t.Fatalf("Lock failed: tok=%q err=%v", lockTok, err)
	}
	if len(davSrv.ActiveLocks()) != 1 {
		t.Fatalf("expected 1 active lock, got %d", len(davSrv.ActiveLocks()))
	}

	// Attempting Put or Delete without the lock token must fail with ErrWebDAVLocked (423)
	if _, err := davDisk.Put(ctx, "projects/2026/spec.txt", []byte("blocked overwrite")); !errors.Is(err, ErrWebDAVLocked) {
		t.Fatalf("expected ErrWebDAVLocked on unlocked Put, got %v", err)
	}
	if err := davDisk.Delete(ctx, "projects/2026/spec.txt"); !errors.Is(err, ErrWebDAVLocked) {
		t.Fatalf("expected ErrWebDAVLocked on unlocked Delete, got %v", err)
	}

	// PutLocked with the valid lock token succeeds
	updatedPayload := []byte("Authorized locked update via If header")
	if _, err := davDisk.PutLocked(ctx, "projects/2026/spec.txt", updatedPayload, lockTok); err != nil {
		t.Fatalf("PutLocked with valid token failed: %v", err)
	}

	// Unlock releases the lock so Delete succeeds
	if err := davDisk.Unlock(ctx, "projects/2026/spec.txt", lockTok); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	if err := davDisk.Delete(ctx, "projects/2026/spec.txt"); err != nil {
		t.Fatalf("Delete after Unlock failed: %v", err)
	}

	// 7. Cross-disk CopyAcross between LocalDisk, S3Disk, and WebDAVDisk
	mounts := NewMountManager("local")
	localMem := NewMemoryDisk()
	mounts.Mount("local", localMem)
	mounts.Mount("webdav", davDisk)

	s3Srv := NewTestS3Server("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1")
	defer s3Srv.Close()
	s3Disk, err := NewS3Disk(S3Config{
		Endpoint:        s3Srv.Server.URL,
		Region:          "us-east-1",
		Bucket:          "cross-cloud-bucket",
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
	})
	if err != nil {
		t.Fatalf("NewS3Disk: %v", err)
	}
	mounts.Mount("s3", s3Disk)

	if _, err := mounts.CopyAcross(ctx, "webdav", "projects/2026/spec-moved.txt", "s3", "archive/spec-moved.txt"); err != nil {
		t.Fatalf("CopyAcross webdav -> s3: %v", err)
	}
	if _, err := mounts.CopyAcross(ctx, "s3", "archive/spec-moved.txt", "local", "restored/spec-moved.txt"); err != nil {
		t.Fatalf("CopyAcross s3 -> local: %v", err)
	}
	restored, err := localMem.Get(ctx, "restored/spec-moved.txt")
	if err != nil || !bytes.Equal(restored, payload) {
		t.Fatalf("cross-disk restored payload mismatch: err=%v got=%q", err, string(restored))
	}
}

func TestCompositeTopologyDisks_Prefix_ReadOnly_Tiered_AndReplicated(t *testing.T) {
	ctx := context.Background()

	// 1. PrefixDisk multi-tenant chroot isolation
	sharedDisk := NewMemoryDisk()
	tenantAlpha, err := NewPrefixDisk(sharedDisk, "tenants/alpha")
	if err != nil {
		t.Fatalf("NewPrefixDisk alpha: %v", err)
	}
	tenantBeta, err := NewPrefixDisk(sharedDisk, "tenants/beta")
	if err != nil {
		t.Fatalf("NewPrefixDisk beta: %v", err)
	}

	infoA, err := tenantAlpha.Put(ctx, "invoices/inv-001.txt", []byte("Alpha Invoice #1"))
	if err != nil {
		t.Fatalf("tenantAlpha.Put: %v", err)
	}
	if infoA.Path != "invoices/inv-001.txt" {
		t.Fatalf("expected stripped path invoices/inv-001.txt, got %q", infoA.Path)
	}
	if _, err := tenantBeta.Put(ctx, "invoices/inv-001.txt", []byte("Beta Invoice #1")); err != nil {
		t.Fatalf("tenantBeta.Put: %v", err)
	}
	if !sharedDisk.Exists(ctx, "tenants/alpha/invoices/inv-001.txt") || !sharedDisk.Exists(ctx, "tenants/beta/invoices/inv-001.txt") {
		t.Fatalf("expected underlying sharedDisk to isolate paths under tenants/alpha and tenants/beta")
	}
	alphaData, err := tenantAlpha.Get(ctx, "invoices/inv-001.txt")
	if err != nil || string(alphaData) != "Alpha Invoice #1" {
		t.Fatalf("tenantAlpha isolation failed: %q (%v)", string(alphaData), err)
	}

	// 2. ReadOnlyDisk guard
	roDisk, err := NewReadOnlyDisk(tenantAlpha)
	if err != nil {
		t.Fatalf("NewReadOnlyDisk: %v", err)
	}
	if _, err := roDisk.Put(ctx, "invoices/inv-002.txt", []byte("blocked")); !errors.Is(err, ErrReadOnlyDisk) {
		t.Fatalf("expected ErrReadOnlyDisk on Put, got %v", err)
	}
	if err := roDisk.Delete(ctx, "invoices/inv-001.txt"); !errors.Is(err, ErrReadOnlyDisk) {
		t.Fatalf("expected ErrReadOnlyDisk on Delete, got %v", err)
	}
	roRead, err := roDisk.Get(ctx, "invoices/inv-001.txt")
	if err != nil || string(roRead) != "Alpha Invoice #1" {
		t.Fatalf("expected ReadOnlyDisk Get to succeed, got %v", err)
	}

	// 3. TieredDisk (hot L1 cache + cold L2 origin)
	hotL1 := NewMemoryDisk()
	coldL2 := NewMemoryDisk()
	tiered, err := NewTieredDisk(hotL1, coldL2, TieredOptions{
		ReadThroughPopulate: true,
		WriteThrough:        true,
	})
	if err != nil {
		t.Fatalf("NewTieredDisk: %v", err)
	}

	if _, err := tiered.Put(ctx, "assets/logo.svg", []byte("<svg>rawgo</svg>")); err != nil {
		t.Fatalf("tiered.Put: %v", err)
	}
	// First Get hits hotL1
	if _, err := tiered.Get(ctx, "assets/logo.svg"); err != nil {
		t.Fatalf("tiered.Get (hot): %v", err)
	}
	// Evict from hotL1 and verify cold fallback + read-through repopulation
	if err := tiered.EvictFromHot(ctx, "assets/logo.svg"); err != nil {
		t.Fatalf("tiered.EvictFromHot: %v", err)
	}
	if hotL1.Exists(ctx, "assets/logo.svg") {
		t.Fatalf("expected hotL1 to not contain evicted object before read-through")
	}
	if _, err := tiered.Get(ctx, "assets/logo.svg"); err != nil {
		t.Fatalf("tiered.Get (cold fallback): %v", err)
	}
	if !hotL1.Exists(ctx, "assets/logo.svg") {
		t.Fatalf("expected ReadThroughPopulate to repopulate hotL1")
	}
	tStats := tiered.Stats()
	if tStats.HotHits != 1 || tStats.ColdFallbacks != 1 || tStats.PopulatedHot != 1 || tStats.WriteThroughOps != 1 {
		t.Fatalf("unexpected TieredStats: %+v", tStats)
	}

	// 4. ReplicatedDisk (primary + 2 replicas, failover read, and RepairReplica)
	primary := NewMemoryDisk()
	rep1 := NewMemoryDisk()
	rep2 := NewMemoryDisk()
	replicated, err := NewReplicatedDisk(primary, []Disk{rep1, rep2}, ReplicatedOptions{
		RequireAllReplicasOnWrite: true,
		ReadFallbackToReplicas:    true,
	})
	if err != nil {
		t.Fatalf("NewReplicatedDisk: %v", err)
	}
	if _, err := replicated.Put(ctx, "ledger/tx-100.json", []byte(`{"id":100}`)); err != nil {
		t.Fatalf("replicated.Put: %v", err)
	}
	// Simulate primary disk loss of tx-100.json
	_ = primary.Delete(ctx, "ledger/tx-100.json")
	failoverBytes, err := replicated.Get(ctx, "ledger/tx-100.json")
	if err != nil || string(failoverBytes) != `{"id":100}` {
		t.Fatalf("expected ReadFallbackToReplicas to succeed, got %q (%v)", string(failoverBytes), err)
	}
	// Restore primary and simulate rep2 loss, then run RepairReplica
	_, _ = primary.Put(ctx, "ledger/tx-100.json", []byte(`{"id":100}`))
	_ = rep2.Delete(ctx, "ledger/tx-100.json")
	repairRep, err := replicated.RepairReplica(ctx, 1, true)
	if err != nil || repairRep.Copied != 1 || !rep2.Exists(ctx, "ledger/tx-100.json") {
		t.Fatalf("RepairReplica failed: report=%+v err=%v", repairRep, err)
	}
	rStats := replicated.Stats()
	if rStats.PrimaryWrites != 1 || rStats.ReplicaWrites != 2 || rStats.ReplicaReadHits != 1 {
		t.Fatalf("unexpected ReplicatedStats: %+v", rStats)
	}
}

func FuzzWebDAVProppatchAndMultistatusXML(f *testing.F) {
	f.Add([]byte(`<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><author>Ada</author></D:prop></D:set></D:propertyupdate>`))
	f.Add([]byte(`<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>/dav/a.txt</D:href><D:propstat><D:prop><D:getcontentlength>12</D:getcontentlength></D:prop></D:propstat></D:response></D:multistatus>`))
	f.Add([]byte(`<broken><xml`))

	wd, _ := NewWebDAVDisk(WebDAVConfig{Endpoint: "http://127.0.0.1:8080/dav"})
	f.Fuzz(func(t *testing.T, raw []byte) {
		_, _, _ = parseProppatchXML(raw)
		_, _ = wd.parseMultistatusXML(raw)
	})
}
