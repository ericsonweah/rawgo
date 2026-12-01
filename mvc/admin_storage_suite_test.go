package mvc_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/access"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

func buildTestPNG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{
				R: uint8((int(c.R) + x) % 255),
				G: uint8((int(c.G) + y) % 255),
				B: c.B,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestAdminV9StorageOffloadTieredEncryptedFoldersVersioningDocLibAndWebDAV(t *testing.T) {
	s3Srv := storage.NewTestS3Server("AKIAMVCV9TEST", "mvc-v9-s3-secret-key-0123456789ab", "us-east-1")
	defer s3Srv.Close()

	cfg := config.New()
	cfg.Set("APP_NAME", "MVCAdminV9Suite")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "mvc-admin-v9-storage-suite-secret-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	principals := map[string]*security.Principal{
		"u_admin": {
			ID:    "u_admin",
			Roles: []string{"admin"},
			Attributes: map[string]string{
				"tenant_id": "t_mvc_v9",
			},
		},
		"u_subscriber": {
			ID:    "u_subscriber",
			Roles: []string{"subscriber"},
			Attributes: map[string]string{
				"tenant_id": "t_mvc_v9",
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

	_ = app.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "admin",
		TenantID:    "t_mvc_v9",
		Permissions: []string{"*"},
	})
	_ = app.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra_mvc_v9_admin",
		TenantID:  "t_mvc_v9",
		SubjectID: "u_admin",
		Role:      "admin",
	})

	var jobEvents atomic.Int32
	app.Events.Subscribe("admin.realtime.storage_job", func(_ context.Context, _ event.Event) error {
		jobEvents.Add(1)
		return nil
	})

	adminTok, err := app.TokenSigner.Sign("u_admin", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign(admin): %v", err)
	}
	subTok, err := app.TokenSigner.Sign("u_subscriber", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign(subscriber): %v", err)
	}
	adminPr := &rawadmin.Principal{ID: "u_admin", TenantID: "t_mvc_v9", Roles: []string{"administrator"}, IsSuperAdmin: true}

	// 1. Mount a rawgo-fs TieredDisk (hot MemoryDisk L1 + AES-256-GCM EncryptedDisk over S3Disk L2) on app.Storage.Mounts()!
	s3Cold, err := storage.NewS3Disk(storage.S3Config{
		Endpoint:        s3Srv.Server.URL,
		Region:          "us-east-1",
		Bucket:          "mvc-tiered-vault",
		AccessKeyID:     "AKIAMVCV9TEST",
		SecretAccessKey: "mvc-v9-s3-secret-key-0123456789ab",
	})
	if err != nil {
		t.Fatalf("NewS3Disk: %v", err)
	}
	encCold, err := storage.NewEncryptedDisk(s3Cold, []byte("mvc-v9-rawgo-fs-master-key-32byt"))
	if err != nil {
		t.Fatalf("NewEncryptedDisk: %v", err)
	}
	hotL1 := storage.NewMemoryDisk()
	tieredEncDisk, err := storage.NewTieredDisk(hotL1, encCold, storage.TieredOptions{
		ReadThroughPopulate: true,
		WriteThrough:        true,
	})
	if err != nil {
		t.Fatalf("NewTieredDisk: %v", err)
	}
	app.Storage.Mounts().Mount("tiered_enc_s3", tieredEncDisk)

	tieredProf, err := app.AdminPanel.SaveStorageProfile(ctx, adminPr, rawadmin.StorageProfile{
		ID:       "sp_mvc_tiered_enc",
		Name:     "MVC Tiered + Encrypted S3 Vault",
		Driver:   rawadmin.StorageDriverBridge,
		Topology: rawadmin.StorageTopologyLocal,
		Endpoint: "disk://tiered_enc_s3",
	})
	if err != nil {
		t.Fatalf("SaveStorageProfile(tiered_enc_s3): %v", err)
	}

	s3DirectProf, err := app.AdminPanel.SaveStorageProfile(ctx, adminPr, rawadmin.StorageProfile{
		ID:         "sp_mvc_s3_offload",
		Name:       "MVC S3 Direct Offload",
		Driver:     rawadmin.StorageDriverBridge,
		Topology:   rawadmin.StorageTopologyLocal,
		Endpoint:   s3Srv.Server.URL,
		Region:     "us-east-1",
		Bucket:     "mvc-offload",
		AccessKey:  "AKIAMVCV9TEST",
		SecretKey:  "mvc-v9-s3-secret-key-0123456789ab",
		CDNBaseURL: "https://cdn.mvc.rawgo.test",
	})
	if err != nil {
		t.Fatalf("SaveStorageProfile(s3 offload): %v", err)
	}

	// Verify reusable MVC operation "admin.storage.probe_profile" on both S3 and Tiered+Encrypted profiles!
	for _, pid := range []string{s3DirectProf.ID, tieredProf.ID} {
		probeAny, pErr := app.ExecuteOperation(ctx, "admin.storage.probe_profile", map[string]any{
			"profile_id": pid,
			"tenant_id":  "t_mvc_v9",
		})
		if pErr != nil {
			t.Fatalf("ExecuteOperation(admin.storage.probe_profile %s): %v", pid, pErr)
		}
		pr, ok := probeAny.(rawadmin.StorageProbeResult)
		if !ok || !pr.OK || pr.VerifiedSHA256 == "" {
			t.Fatalf("expected OK probe with VerifiedSHA256 for %s, got %+v", pid, probeAny)
		}
	}

	// Verify TieredDisk + EncryptedDisk round-trip through AdminPanel (evicting L1 hot cache proves cold S3 EncryptedDisk decrypts cleanly!)
	if _, err := app.AdminPanel.PutStorageObject(ctx, adminPr, tieredProf.ID, "contracts/msa-2026.txt", strings.NewReader("Confidential MSA Terms v1"), -1, "text/plain", nil); err != nil {
		t.Fatalf("PutStorageObject(tiered_enc): %v", err)
	}
	_ = tieredEncDisk.EvictFromHot(ctx, "contracts/msa-2026.txt")
	rc, _, err := app.AdminPanel.OpenStorageObject(ctx, adminPr, tieredProf.ID, "contracts/msa-2026.txt")
	if err != nil {
		t.Fatalf("OpenStorageObject(tiered_enc after L1 evict): %v", err)
	}
	decBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(decBytes) != "Confidential MSA Terms v1" || tieredEncDisk.Stats().ColdFallbacks == 0 {
		t.Fatalf("expected decrypted cold-fallback read from EncryptedDisk+S3Disk, got %q stats=%+v", string(decBytes), tieredEncDisk.Stats())
	}

	// 2. Upload large PNG via /admin/api/media -> verify WaveletPHash + thumb (320px) & medium (768px) Variants!
	rawPNG := buildTestPNG(960, 540, color.RGBA{R: 30, G: 90, B: 190, A: 255})
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("title", "Sovereign Cloud Diagram")
	_ = mw.WriteField("alt_text", "Sovereign cloud diagram")
	fw, _ := mw.CreateFormFile("file", "sovereign-cloud.png")
	_, _ = fw.Write(rawPNG)
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/admin/api/media", &mpBuf)
	upReq.Header.Set("Authorization", "Bearer "+adminTok)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	app.Router.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/api/media failed (%d): %s", upRec.Code, upRec.Body.String())
	}
	var upRes struct {
		Item rawadmin.MediaItem `json:"item"`
	}
	_ = json.Unmarshal(upRec.Body.Bytes(), &upRes)
	if !strings.HasPrefix(upRes.Item.PerceptualHash, "wph:") {
		t.Fatalf("expected WaveletPHash 'wph:...', got %q", upRes.Item.PerceptualHash)
	}
	if upRes.Item.Variants["thumb"] == "" || upRes.Item.Variants["medium"] == "" {
		t.Fatalf("expected thumb & medium Variants, got %+v", upRes.Item.Variants)
	}
	medThumbRec := httptest.NewRecorder()
	app.Router.ServeHTTP(medThumbRec, httptest.NewRequest(http.MethodGet, upRes.Item.Variants["medium"], nil))
	if medThumbRec.Code != http.StatusOK {
		t.Fatalf("GET medium variant %s expected 200, got %d", upRes.Item.Variants["medium"], medThumbRec.Code)
	}
	medCfg, err := png.DecodeConfig(bytes.NewReader(medThumbRec.Body.Bytes()))
	if err != nil || medCfg.Width != 768 {
		t.Fatalf("expected 768px wide medium PNG derivative, got %dx%d err=%v", medCfg.Width, medCfg.Height, err)
	}

	// 3. Virtual Folders (including cycle guard) + File Versioning (v1 -> v2 replacement + rollback to v1 as v3)!
	rootFolder, err := app.AdminPanel.SaveMediaFolder(ctx, adminPr, rawadmin.MediaFolder{
		Name: "Research Briefings",
		Slug: "research-briefings",
	})
	if err != nil {
		t.Fatalf("SaveMediaFolder(root): %v", err)
	}
	childFolder, err := app.AdminPanel.SaveMediaFolder(ctx, adminPr, rawadmin.MediaFolder{
		Name:     "2026 Architecture Specs",
		ParentID: rootFolder.ID,
	})
	if err != nil {
		t.Fatalf("SaveMediaFolder(child): %v", err)
	}
	// Verify cycle rejection
	rootFolder.ParentID = childFolder.ID
	if _, err := app.AdminPanel.SaveMediaFolder(ctx, adminPr, rootFolder); err == nil {
		t.Fatalf("expected folder cycle (moving root inside child) to be rejected")
	}

	// Upload v1 specification PDF via presigned grant into childFolder
	v1PDF := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n% RawGo Architecture Spec v1.0\n%%EOF\n")
	v2PDF := []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\n% RawGo Architecture Spec v2.0 — Updated Storage Topology\n%%EOF\n")
	grant, err := app.AdminPanel.InitPresignedUpload(ctx, adminPr, rawadmin.PresignedUploadRequest{
		Filename:    "architecture-spec.pdf",
		ContentType: "application/pdf",
		SizeBytes:   int64(len(v1PDF)),
		FolderID:    childFolder.ID,
		Visibility:  "authenticated",
	})
	if err != nil {
		t.Fatalf("InitPresignedUpload: %v", err)
	}
	if _, _, err := app.AdminPanel.AcceptPresignedUpload(grant.Token, bytes.NewReader(v1PDF)); err != nil {
		t.Fatalf("AcceptPresignedUpload: %v", err)
	}
	specMedia, err := app.AdminPanel.CompletePresignedUpload(ctx, adminPr, grant.Token, rawadmin.MediaUploadDetails{
		Title:       "RawGo Architecture Specification",
		Description: "Canonical zero-dependency storage specification",
	})
	if err != nil {
		t.Fatalf("CompletePresignedUpload: %v", err)
	}

	replacedV2, err := app.AdminPanel.ReplaceMediaFile(ctx, adminPr, specMedia.ID, "architecture-spec-v2.pdf", v2PDF, "Published v2 S3 topology")
	if err != nil || replacedV2.ID != specMedia.ID || replacedV2.Version != 2 {
		t.Fatalf("ReplaceMediaFile v2 failed: err=%v item=%+v", err, replacedV2)
	}
	restoredV3, err := app.AdminPanel.RestoreMediaVersion(ctx, adminPr, specMedia.ID, 1, "Rollback to v1 baseline")
	if err != nil || restoredV3.Version != 3 {
		t.Fatalf("RestoreMediaVersion failed: err=%v item=%+v", err, restoredV3)
	}
	_, curBytes, err := app.AdminPanel.ReadMediaBytes(ctx, "t_mvc_v9", specMedia.ID)
	if err != nil || !bytes.Equal(curBytes, v1PDF) {
		t.Fatalf("expected restored v3 bytes to match original v1PDF, err=%v", err)
	}

	// Offload media to S3 via reusable MVC operation "admin.storage.run_maintenance"
	maintAny, err := app.ExecuteOperation(ctx, "admin.storage.run_maintenance", map[string]any{
		"action":            "offload",
		"target_profile_id": s3DirectProf.ID,
		"tenant_id":         "t_mvc_v9",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(admin.storage.run_maintenance offload): %v", err)
	}
	if rep, ok := maintAny.(rawadmin.StorageMaintenanceReport); !ok || rep.Succeeded < 2 {
		t.Fatalf("expected >=2 offloaded media items, got %+v", maintAny)
	}
	if jobEvents.Load() == 0 {
		t.Fatalf("expected admin.realtime.storage_job event bridged onto mvc.App.Events")
	}

	// 4. Gated Document Library + "admin.storage.create_signed_link" + Range 206 + Bulk .zip Bundle!
	docLib, err := app.AdminPanel.SaveDocumentLibrary(ctx, adminPr, rawadmin.DocumentLibrary{
		Slug:              "subscriber-vault",
		Title:             "Subscriber Research Vault",
		FolderID:          rootFolder.ID,
		IncludeSubfolders: true,
		Visibility:        "roles",
		AllowedRoles:      []string{"subscriber", "administrator"},
		AllowBulkZip:      true,
		ShowVersionBadge:  true,
		ShowDownloadCount: true,
	})
	if err != nil {
		t.Fatalf("SaveDocumentLibrary: %v", err)
	}

	// Anonymous request to gated file -> 401
	anonFileRec := httptest.NewRecorder()
	app.Router.ServeHTTP(anonFileRec, httptest.NewRequest(http.MethodGet, "/admin/dl/file/"+specMedia.ID+"?lib=subscriber-vault", nil))
	if anonFileRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous request to role-gated document, got %d", anonFileRec.Code)
	}

	// Mint signed download link via MVC operation "admin.storage.create_signed_link" -> anonymous Range download succeeds with 206!
	linkAny, err := app.ExecuteOperation(ctx, "admin.storage.create_signed_link", map[string]any{
		"media_id":      specMedia.ID,
		"library_id":    docLib.ID,
		"tenant_id":     "t_mvc_v9",
		"ttl_minutes":   15,
		"max_downloads": 2,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(admin.storage.create_signed_link): %v", err)
	}
	signedLink, ok := linkAny.(rawadmin.SignedDownloadLink)
	if !ok || signedLink.URL == "" {
		t.Fatalf("unexpected signed link result: %+v", linkAny)
	}

	rangeReq := httptest.NewRequest(http.MethodGet, signedLink.URL+"&stream=1", nil)
	rangeReq.Header.Set("Range", "bytes=0-7")
	rangeRec := httptest.NewRecorder()
	app.Router.ServeHTTP(rangeRec, rangeReq)
	if rangeRec.Code != http.StatusPartialContent || rangeRec.Body.String() != "%PDF-1.4" {
		t.Fatalf("expected 206 Partial Content '%%PDF-1.4' via signed link, got %d %q", rangeRec.Code, rangeRec.Body.String())
	}

	// Subscriber role can download bulk .zip bundle from /admin/dl/subscriber-vault/zip!
	subPr := &rawadmin.Principal{ID: "u_subscriber", TenantID: "t_mvc_v9", Roles: []string{"subscriber"}}
	zipForm := url.Values{
		"_csrf":     {app.AdminPanel.IssueCSRFToken(subPr)},
		"media_ids": {specMedia.ID},
	}
	zipReq := httptest.NewRequest(http.MethodPost, "/admin/dl/subscriber-vault/zip", strings.NewReader(zipForm.Encode()))
	zipReq.Header.Set("Authorization", "Bearer "+subTok)
	zipReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	zipRec := httptest.NewRecorder()
	app.Router.ServeHTTP(zipRec, zipReq)
	if zipRec.Code != http.StatusOK || !strings.Contains(zipRec.Header().Get("Content-Type"), "application/zip") {
		t.Fatalf("POST /admin/dl/subscriber-vault/zip expected 200 application/zip, got %d: %s", zipRec.Code, zipRec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(zipRec.Body.Bytes()), int64(zipRec.Body.Len()))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("expected valid 1-entry ZIP archive, got err=%v files=%d", err, len(zr.File))
	}

	// 5. Authenticated WebDAV Drive endpoint at /_rawgo/admin/webdav/*
	unauthGetDav := httptest.NewRecorder()
	app.Router.ServeHTTP(unauthGetDav, httptest.NewRequest(http.MethodGet, "/_rawgo/admin/webdav/", nil))
	if unauthGetDav.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated GET /_rawgo/admin/webdav/, got %d", unauthGetDav.Code)
	}
	unauthDav := httptest.NewRecorder()
	app.Router.ServeHTTP(unauthDav, httptest.NewRequest("PROPFIND", "/_rawgo/admin/webdav/", nil))
	if unauthDav.Code != http.StatusUnauthorized && unauthDav.Code != http.StatusForbidden {
		t.Fatalf("expected 401/403 on unauthenticated PROPFIND /_rawgo/admin/webdav/, got %d", unauthDav.Code)
	}

	subDavReq := httptest.NewRequest("PROPFIND", "/_rawgo/admin/webdav/", nil)
	subDavReq.Header.Set("Authorization", "Bearer "+subTok)
	subDavRec := httptest.NewRecorder()
	app.Router.ServeHTTP(subDavRec, subDavReq)
	if subDavRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on subscriber /_rawgo/admin/webdav/ (no upload_files), got %d", subDavRec.Code)
	}

	putDav := httptest.NewRequest(http.MethodPut, "/_rawgo/admin/webdav/runbook-v9.txt", strings.NewReader("MVC WebDAV Verified"))
	putDav.Header.Set("Authorization", "Bearer "+adminTok)
	putDavRec := httptest.NewRecorder()
	app.Router.ServeHTTP(putDavRec, putDav)
	if putDavRec.Code != http.StatusCreated {
		t.Fatalf("MVC WebDAV PUT expected 201, got %d: %s", putDavRec.Code, putDavRec.Body.String())
	}

	propDav := httptest.NewRequest("PROPFIND", "/_rawgo/admin/webdav/", nil)
	propDav.Header.Set("Authorization", "Bearer "+adminTok)
	propDav.Header.Set("Depth", "1")
	propDavRec := httptest.NewRecorder()
	app.Router.ServeHTTP(propDavRec, propDav)
	if propDavRec.Code != http.StatusMultiStatus || !strings.Contains(propDavRec.Body.String(), "runbook-v9.txt") {
		t.Fatalf("MVC WebDAV PROPFIND expected 207 with runbook-v9.txt, got %d: %s", propDavRec.Code, propDavRec.Body.String())
	}

	getDav := httptest.NewRequest(http.MethodGet, "/_rawgo/admin/webdav/runbook-v9.txt", nil)
	getDav.Header.Set("Authorization", "Bearer "+adminTok)
	getDavRec := httptest.NewRecorder()
	app.Router.ServeHTTP(getDavRec, getDav)
	if getDavRec.Code != http.StatusOK || getDavRec.Body.String() != "MVC WebDAV Verified" {
		t.Fatalf("MVC WebDAV GET expected 200 'MVC WebDAV Verified', got %d %q", getDavRec.Code, getDavRec.Body.String())
	}
}
