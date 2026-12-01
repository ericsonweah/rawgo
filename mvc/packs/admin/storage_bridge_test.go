package admin_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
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
	"github.com/ericsonweah/rawgo/primitives/storage"
)

func TestPackStorageBridgeTopologiesWebDAVPHashVariantsAndBM25(t *testing.T) {
	s3Srv := storage.NewTestS3Server("AKIAV9PACKTEST", "pack-v9-secret-key-0123456789", "us-east-1")
	defer s3Srv.Close()

	cfg := config.New()
	cfg.Set("APP_NAME", "AdminPackV9Test")
	cfg.Set("APP_SECRET", "admin-pack-v9-storage-secret-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	pack := adminpack.New(adminpack.Options{
		BrandTitle:      "AdminPackV9Test",
		Prefix:          "/admin",
		ThumbnailMaxDim: 320,
	})

	principals := map[string]*security.Principal{
		"usr_admin": {
			ID:    "usr_admin",
			Roles: []string{"administrator"},
			Attributes: map[string]string{
				"name":      "Ada Operator",
				"tenant_id": "t_v9",
			},
		},
		"usr_contrib": {
			ID:    "usr_contrib",
			Roles: []string{"contributor"},
			Attributes: map[string]string{
				"name":      "Casey Contributor",
				"tenant_id": "t_v9",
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

	var storageJobEvents atomic.Int32
	app.Events.Subscribe("admin.realtime.storage_job", func(_ context.Context, _ event.Event) error {
		storageJobEvents.Add(1)
		return nil
	})

	adminPr := &rawadmin.Principal{ID: "usr_admin", TenantID: "t_v9", Roles: []string{"administrator"}, IsSuperAdmin: true}
	adminTok, err := app.TokenSigner.Sign("usr_admin", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign(admin): %v", err)
	}
	contribTok, err := app.TokenSigner.Sign("usr_contrib", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign(contrib): %v", err)
	}

	// 1. Verify PackStorageBridge directly across S3Disk (PutVerified/GetVerified/Presign/VerifyBucketAccess),
	// CASDisk deduplication, EncryptedDisk, TieredDisk, ReplicatedDisk, VersionedDisk, and QuotaDisk!
	bridge := pack.StorageBridge
	if bridge == nil {
		t.Fatalf("expected pack.StorageBridge initialized")
	}

	s3BridgeProf, err := pack.Panel.SaveStorageProfile(ctx, adminPr, rawadmin.StorageProfile{
		ID:         "sp_bridge_s3",
		Name:       "Bridge S3 Verified Offload",
		Driver:     rawadmin.StorageDriverBridge,
		Topology:   rawadmin.StorageTopologyLocal,
		Endpoint:   s3Srv.Server.URL,
		Region:     "us-east-1",
		Bucket:     "pack-v9-bucket",
		AccessKey:  "AKIAV9PACKTEST",
		SecretKey:  "pack-v9-secret-key-0123456789",
		PathPrefix: "uploads",
	})
	if err != nil {
		t.Fatalf("SaveStorageProfile(s3 bridge): %v", err)
	}
	probeRes, err := pack.Panel.VerifyStorageProfile(ctx, adminPr, s3BridgeProf.ID)
	if err != nil || !probeRes.OK || probeRes.VerifiedSHA256 == "" {
		t.Fatalf("VerifyStorageProfile(s3 bridge) failed: err=%v res=%+v", err, probeRes)
	}
	presignedPut, _, err := bridge.PresignPut(ctx, s3BridgeProf, "docs/presigned.txt", "text/plain", 5*time.Minute)
	if err != nil || !strings.Contains(presignedPut, "X-Amz-Signature=") {
		t.Fatalf("PresignPut failed: err=%v url=%q", err, presignedPut)
	}
	presignedGet, err := bridge.PresignGet(ctx, s3BridgeProf, "docs/presigned.txt", 5*time.Minute)
	if err != nil || !strings.Contains(presignedGet, "X-Amz-Signature=") {
		t.Fatalf("PresignGet failed: err=%v url=%q", err, presignedGet)
	}

	// CASDisk deduplication + VersionedDisk history + EncryptedDisk direct round-trip + QuotaDisk enforcement
	keyBytes := bytes.Repeat([]byte{0x42}, 32)
	casEncProf := rawadmin.StorageProfile{
		ID:               "sp_cas_direct",
		Driver:           rawadmin.StorageDriverCAS,
		Topology:         rawadmin.StorageTopologyTieredOffload,
		HotCacheMaxBytes: 1 << 20,
		MaxBytesQuota:    4096,
		Encrypted:        false,
	}
	info1, err := bridge.PutObject(ctx, casEncProf, "dedup/one.txt", strings.NewReader("identical-cas-payload"), -1, "text/plain", nil)
	if err != nil {
		t.Fatalf("CAS PutObject 1: %v", err)
	}
	info2, err := bridge.PutObject(ctx, casEncProf, "dedup/two.txt", strings.NewReader("identical-cas-payload"), -1, "text/plain", nil)
	if err != nil || info2.Metadata["deduplicated"] != "true" || info1.SHA256 != info2.SHA256 {
		t.Fatalf("expected CAS deduplication metadata on second identical write, got info2=%+v err=%v", info2, err)
	}
	if vd := bridge.VersionedDiskForProfile("sp_cas_direct"); vd == nil {
		t.Fatalf("expected VersionedDiskForProfile initialized")
	} else if vers, vErr := vd.ListVersions(ctx, "dedup/one.txt"); vErr != nil || len(vers) != 1 {
		t.Fatalf("expected 1 retained VersionedDisk revision, got %d err=%v", len(vers), vErr)
	}
	if td := bridge.TieredDiskForProfile("sp_cas_direct"); td == nil {
		t.Fatalf("expected TieredDiskForProfile initialized")
	} else {
		rc, _, oErr := bridge.OpenObject(ctx, casEncProf, "dedup/one.txt")
		if oErr != nil {
			t.Fatalf("TieredDisk OpenObject: %v", oErr)
		}
		_ = rc.Close()
		if td.Stats().HotHits == 0 {
			t.Fatalf("expected TieredDisk L1 hot cache hit, stats=%+v", td.Stats())
		}
	}

	// QuotaDisk rejection when exceeding MaxBytesQuota
	_, qErr := bridge.PutObject(ctx, casEncProf, "dedup/too-big.bin", bytes.NewReader(make([]byte, 8192)), 8192, "application/octet-stream", nil)
	if !errors.Is(qErr, rawadmin.ErrStorageQuotaExceeded) {
		t.Fatalf("expected ErrStorageQuotaExceeded from QuotaDisk, got %v", qErr)
	}

	// Direct EncryptedDisk + ReplicatedDisk round-trip
	repReplica, err := pack.Panel.SaveStorageProfile(ctx, adminPr, rawadmin.StorageProfile{
		ID:       "sp_rep_target",
		Name:     "Replica Memory Target",
		Driver:   rawadmin.StorageDriverBridge,
		Topology: rawadmin.StorageTopologyLocal,
		Endpoint: "memory://",
	})
	if err != nil {
		t.Fatalf("SaveStorageProfile(replica): %v", err)
	}
	encRepProf := rawadmin.StorageProfile{
		ID:               "sp_enc_replicated",
		TenantID:         "t_v9",
		Name:             "Encrypted Replicated Vault",
		Driver:           rawadmin.StorageDriverBridge,
		Topology:         rawadmin.StorageTopologyDualWrite,
		ReplicaProfileID: repReplica.ID,
		Encrypted:        true,
		EncryptionKeyHex: hex.EncodeToString(keyBytes),
	}
	if _, err := bridge.PutObject(ctx, encRepProf, "vault/secret.txt", strings.NewReader("top-secret-briefing"), -1, "text/plain", nil); err != nil {
		t.Fatalf("Encrypted+Replicated PutObject: %v", err)
	}
	secRC, secInfo, err := bridge.OpenObject(ctx, encRepProf, "vault/secret.txt")
	if err != nil {
		t.Fatalf("Encrypted+Replicated OpenObject: %v", err)
	}
	secBytes, _ := io.ReadAll(secRC)
	_ = secRC.Close()
	if string(secBytes) != "top-secret-briefing" || !secInfo.Encrypted {
		t.Fatalf("unexpected decrypted payload %q info=%+v", string(secBytes), secInfo)
	}

	// 2. Upload 1000x600 PNG -> verify WaveletPHash ("wph:...") + responsive Variants ("thumb" 320px, "medium" 768px) + BM25 search!
	bigImg := makeLargePNG(1000, 600)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("title", "Architecture Topology Blueprint")
	_ = mw.WriteField("alt_text", "Multi-region S3 tiered topology diagram")
	_ = mw.WriteField("description", "Zero-dependency wavelet hashed blueprint")
	fw, _ := mw.CreateFormFile("file", "blueprint-v9.png")
	_, _ = fw.Write(bigImg)
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/admin/api/media", &mpBuf)
	upReq.Header.Set("Authorization", "Bearer "+adminTok)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	app.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/api/media failed (%d): %s", upRec.Code, upRec.Body.String())
	}
	var upOut struct {
		Item rawadmin.MediaItem `json:"item"`
	}
	if err := json.Unmarshal(upRec.Body.Bytes(), &upOut); err != nil {
		t.Fatalf("unmarshal media item: %v", err)
	}
	if !strings.HasPrefix(upOut.Item.PerceptualHash, "wph:") || len(upOut.Item.PerceptualHash) != 20 {
		t.Fatalf("expected 64-bit WaveletPHash 'wph:<16hex>', got %q", upOut.Item.PerceptualHash)
	}
	if upOut.Item.Variants["thumb"] == "" || upOut.Item.Variants["medium"] == "" {
		t.Fatalf("expected 'thumb' and 'medium' responsive Variants, got %+v", upOut.Item.Variants)
	}
	medRec := httptest.NewRecorder()
	app.ServeHTTP(medRec, httptest.NewRequest(http.MethodGet, upOut.Item.Variants["medium"], nil))
	if medRec.Code != http.StatusOK {
		t.Fatalf("GET medium variant %s failed: %d", upOut.Item.Variants["medium"], medRec.Code)
	}

	// Verify BM25 Command Palette search immediately finds uploaded media by Description/Filename!
	searchReq := httptest.NewRequest(http.MethodGet, "/admin/api/search?q=wavelet", nil)
	searchReq.Header.Set("Authorization", "Bearer "+adminTok)
	searchRec := httptest.NewRecorder()
	app.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusOK || !strings.Contains(searchRec.Body.String(), "blueprint-v9.png") {
		t.Fatalf("expected BM25 Command Palette search to find uploaded media 'blueprint-v9.png', got %d: %s", searchRec.Code, searchRec.Body.String())
	}

	// 3. Run storage maintenance offload via core.App operation & verify storage_job realtime event bridged to core.App.Events!
	maintOut, err := app.ExecuteOperation(ctx, "admin.storage.run_maintenance", map[string]any{
		"action":            "offload",
		"target_profile_id": s3BridgeProf.ID,
		"tenant_id":         "t_v9",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(admin.storage.run_maintenance): %v", err)
	}
	maintRep, ok := maintOut.(rawadmin.StorageMaintenanceReport)
	if !ok || maintRep.Succeeded < 1 {
		t.Fatalf("expected Succeeded>=1 in StorageMaintenanceReport, got %+v", maintOut)
	}
	if storageJobEvents.Load() < 2 {
		t.Fatalf("expected admin.realtime.storage_job events published onto core.App.Events, got %d", storageJobEvents.Load())
	}

	// 4. Authenticated RFC 4918 WebDAV Drive endpoint (/_packs/admin/webdav/*)
	// 4a. Unauthenticated -> 401
	unauthDav := httptest.NewRecorder()
	app.ServeHTTP(unauthDav, httptest.NewRequest("PROPFIND", "/_packs/admin/webdav/", nil))
	if unauthDav.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated WebDAV PROPFIND, got %d", unauthDav.Code)
	}

	// 4b. Contributor (lacks upload_files capability) -> 403
	contribDavReq := httptest.NewRequest("PROPFIND", "/_packs/admin/webdav/", nil)
	contribDavReq.Header.Set("Authorization", "Bearer "+contribTok)
	contribDavRec := httptest.NewRecorder()
	app.ServeHTTP(contribDavRec, contribDavReq)
	if contribDavRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for contributor WebDAV access without upload_files, got %d", contribDavRec.Code)
	}

	// 4c. Authorized Admin: MKCOL -> PUT -> PROPFIND -> GET (plus WebDAVDisk client through PackStorageBridge!)
	ts := httptest.NewServer(app)
	defer ts.Close()

	webdavProf, err := pack.Panel.SaveStorageProfile(ctx, adminPr, rawadmin.StorageProfile{
		ID:        "sp_webdav_loopback",
		Name:      "Pack WebDAV Drive",
		Driver:    rawadmin.StorageDriverWebDAV,
		Topology:  rawadmin.StorageTopologyLocal,
		Endpoint:  ts.URL + "/_packs/admin/webdav",
		SecretKey: adminTok, // Bearer token authentication
	})
	if err != nil {
		t.Fatalf("SaveStorageProfile(webdav): %v", err)
	}
	davProbe, err := pack.Panel.VerifyStorageProfile(ctx, adminPr, webdavProf.ID)
	if err != nil || !davProbe.OK {
		t.Fatalf("VerifyStorageProfile(webdav) failed: err=%v probe=%+v", err, davProbe)
	}

	putDavReq := httptest.NewRequest(http.MethodPut, "/_packs/admin/webdav/press-briefing.md", strings.NewReader("# RawGo V9 WebDAV Drive\nMounted cleanly."))
	putDavReq.Header.Set("Authorization", "Bearer "+adminTok)
	putDavRec := httptest.NewRecorder()
	app.ServeHTTP(putDavRec, putDavReq)
	if putDavRec.Code != http.StatusCreated {
		t.Fatalf("WebDAV PUT expected 201, got %d: %s", putDavRec.Code, putDavRec.Body.String())
	}

	propReq := httptest.NewRequest("PROPFIND", "/_packs/admin/webdav/", nil)
	propReq.Header.Set("Authorization", "Bearer "+adminTok)
	propReq.Header.Set("Depth", "1")
	propRec := httptest.NewRecorder()
	app.ServeHTTP(propRec, propReq)
	if propRec.Code != http.StatusMultiStatus || !strings.Contains(propRec.Body.String(), "press-briefing.md") {
		t.Fatalf("WebDAV PROPFIND expected 207 Multi-Status containing press-briefing.md, got %d: %s", propRec.Code, propRec.Body.String())
	}

	getDavReq := httptest.NewRequest(http.MethodGet, "/_packs/admin/webdav/press-briefing.md", nil)
	getDavReq.Header.Set("Authorization", "Bearer "+adminTok)
	getDavReq.Header.Set("Range", "bytes=0-14")
	getDavRec := httptest.NewRecorder()
	app.ServeHTTP(getDavRec, getDavReq)
	if getDavRec.Code != http.StatusPartialContent || getDavRec.Body.String() != "# RawGo V9 WebD" {
		t.Fatalf("WebDAV GET Range expected 206 '# RawGo V9 WebD', got %d %q", getDavRec.Code, getDavRec.Body.String())
	}
}
