package admin

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

var v9InlineHandlerRe = regexp.MustCompile(`(?i)\son[a-z]+\s*=\s*"`)

func v9PNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

type v9Harness struct {
	t      *testing.T
	panel  *Panel
	admin  *Principal
	s3     *TestS3ObjectServer
	events *[]AdminRealtimeEvent
	evMu   *sync.Mutex
}

func newV9Harness(t *testing.T) *v9Harness {
	t.Helper()
	admin := &Principal{ID: "usr_admin", Name: "Ada Operator", TenantID: "t_v9", Roles: []string{"administrator"}, IsSuperAdmin: true}
	panel, err := New(Config{
		BrandTitle: "RawGo V9 Storage",
		Prefix:     "/admin",
		LoginURL:   "/login",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("rawgo-v9-storage-suite-csrf-secret-2026"),
		Authenticator: AuthenticatorFunc(func(r *http.Request) (*Principal, error) {
			switch r.Header.Get("X-Test-Role") {
			case "anon":
				return nil, nil
			case "subscriber":
				return &Principal{ID: "usr_sub", Name: "Sam Subscriber", TenantID: "t_v9", Roles: []string{"subscriber"}}, nil
			case "contributor":
				return &Principal{ID: "usr_contrib", Name: "Cody Contributor", TenantID: "t_v9", Roles: []string{"contributor"}}, nil
			}
			return admin, nil
		}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s3 := NewTestS3ObjectServer()
	t.Cleanup(func() {
		s3.Close()
		_ = panel.Shutdown(context.Background())
	})
	var mu sync.Mutex
	var events []AdminRealtimeEvent
	panel.OnRealtimeEvent(func(ev AdminRealtimeEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	return &v9Harness{t: t, panel: panel, admin: admin, s3: s3, events: &events, evMu: &mu}
}

func (h *v9Harness) do(method, target, role string, body io.Reader, hdr map[string]string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, target, body)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.panel.ServeHTTP(rec, req)
	return rec
}

func (h *v9Harness) jsonPOST(target string, payload any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(payload)
	return h.do(http.MethodPost, target, "", bytes.NewReader(raw), map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": h.panel.IssueCSRFToken(h.admin),
	})
}

func (h *v9Harness) upload(filename string, data []byte, fields map[string]string) MediaItem {
	h.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write(data)
	_ = mw.Close()
	rec := h.do(http.MethodPost, "/admin/api/media", "", &buf, map[string]string{
		"Content-Type": mw.FormDataContentType(), "Accept": "application/json", "X-CSRF-Token": h.panel.IssueCSRFToken(h.admin),
	})
	if rec.Code != http.StatusCreated {
		h.t.Fatalf("upload %s: expected 201, got %d: %s", filename, rec.Code, rec.Body.String())
	}
	var out struct {
		Item MediaItem `json:"item"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		h.t.Fatalf("decode upload: %v", err)
	}
	return out.Item
}

func (h *v9Harness) sawEvent(typ string) bool {
	h.evMu.Lock()
	defer h.evMu.Unlock()
	for _, ev := range *h.events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

func assertCSPClean(t *testing.T, label, body string) {
	t.Helper()
	if strings.Contains(body, `style="`) || strings.Contains(strings.ToLower(body), "<style") || v9InlineHandlerRe.MatchString(body) {
		t.Fatalf("%s: strict CSP violation (inline style, <style>, or on* handler) in markup", label)
	}
}

func TestV9StorageEngineS3SigV4EncryptionTieredCASQuotaAndTopologies(t *testing.T) {
	h := newV9Harness(t)
	ctx := context.Background()
	p := h.panel

	// 1. Native SigV4 S3 profile + live probe against the offline TestS3ObjectServer.
	s3Prof := h.s3.Profile("", "Cloud S3 Offload + CDN")
	s3Prof.CDNBaseURL = "https://cdn.rawgo.test/"
	s3Prof.PathPrefix = "uploads"
	saved, err := p.SaveStorageProfile(ctx, h.admin, s3Prof)
	if err != nil {
		t.Fatalf("SaveStorageProfile(s3): %v", err)
	}
	if saved.EncryptionKeyHex == "" || saved.CDNBaseURL != "https://cdn.rawgo.test" {
		t.Fatalf("expected generated key material and trimmed CDN URL, got %+v", saved.Redacted())
	}
	probe, err := p.VerifyStorageProfile(ctx, h.admin, saved.ID)
	if err != nil || !probe.OK || len(probe.VerifiedSHA256) != 64 || !strings.Contains(probe.Message, "SigV4") {
		t.Fatalf("expected successful SigV4 probe, got %+v err=%v", probe, err)
	}
	if h.s3.Handler.AuthFailures() != 0 || h.s3.Handler.RequestCount() < 3 {
		t.Fatalf("expected signed PUT/GET/DELETE probe requests without auth failures (requests=%d failures=%d)", h.s3.Handler.RequestCount(), h.s3.Handler.AuthFailures())
	}
	if got, _ := p.GetStorageProfile("t_v9", saved.ID); got.LastVerifyStatus != "ok" {
		t.Fatalf("expected persisted LastVerifyStatus ok, got %q", got.LastVerifyStatus)
	}

	// Wrong secret → SignatureDoesNotMatch, reported as OK=false.
	bad := h.s3.Profile("", "Broken credentials")
	bad.SecretKey = "definitely-wrong-secret"
	badSaved, err := p.SaveStorageProfile(ctx, h.admin, bad)
	if err != nil {
		t.Fatalf("SaveStorageProfile(bad): %v", err)
	}
	badProbe, err := p.VerifyStorageProfile(ctx, h.admin, badSaved.ID)
	if err != nil || badProbe.OK || h.s3.Handler.AuthFailures() == 0 {
		t.Fatalf("expected failed probe with SigV4 auth failure, got %+v err=%v", badProbe, err)
	}

	// Virtual-hosted style addressing (bucket.s3.rawgo.test) through a loopback dialer.
	addr := h.s3.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	p.SetStorageHTTPClient(&http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
	}})
	vh := h.s3.Profile("", "Virtual-hosted S3")
	vh.Endpoint = "http://" + TestS3VirtualHostDomain + ":" + port
	vh.UseVirtualHost = true
	vhSaved, err := p.SaveStorageProfile(ctx, h.admin, vh)
	if err != nil {
		t.Fatalf("SaveStorageProfile(vhost): %v", err)
	}
	if vhProbe, err := p.VerifyStorageProfile(ctx, h.admin, vhSaved.ID); err != nil || !vhProbe.OK {
		t.Fatalf("expected virtual-hosted SigV4 probe OK, got %+v err=%v", vhProbe, err)
	}
	p.SetStorageHTTPClient(&http.Client{Timeout: 30 * time.Second})

	// 2. Presigned GET/PUT URLs validated by the mock; tampering is rejected.
	payload := []byte("Quarterly architecture brief — presigned delivery")
	if _, err := p.PutStorageObject(ctx, h.admin, saved.ID, "docs/brief.txt", bytes.NewReader(payload), int64(len(payload)), "text/plain", nil); err != nil {
		t.Fatalf("PutStorageObject(s3): %v", err)
	}
	if raw, ok := h.s3.Handler.Object(TestS3Bucket, "uploads/docs/brief.txt"); !ok || !bytes.Equal(raw, payload) {
		t.Fatalf("expected path-prefixed object in bucket, got ok=%v", ok)
	}
	signed, err := p.PresignStorageGet(ctx, "t_v9", saved.ID, "docs/brief.txt", time.Minute)
	if err != nil || !strings.Contains(signed, "X-Amz-Signature=") || !strings.Contains(signed, "X-Amz-Algorithm=AWS4-HMAC-SHA256") {
		t.Fatalf("PresignStorageGet: %q err=%v", signed, err)
	}
	resp, err := http.Get(signed)
	if err != nil {
		t.Fatalf("GET presigned: %v", err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, payload) {
		t.Fatalf("expected presigned GET 200 with payload, got %d %q", resp.StatusCode, got)
	}
	tampered := strings.Replace(signed, "docs/brief.txt", "docs/other.txt", 1)
	if resp, err := http.Get(tampered); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for tampered presigned URL, got %v %v", resp.StatusCode, err)
	} else {
		resp.Body.Close()
	}
	drv, _ := p.v9DriverFor(saved)
	putURL, putHdr, err := drv.PresignPut(ctx, saved, "docs/direct.txt", "text/plain", time.Minute)
	if err != nil || putHdr["Content-Type"] != "text/plain" {
		t.Fatalf("PresignPut: %v %v", putHdr, err)
	}
	putReq, _ := http.NewRequest(http.MethodPut, putURL, strings.NewReader("direct upload"))
	putReq.Header.Set("Content-Type", "text/plain")
	if resp, err := http.DefaultClient.Do(putReq); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected presigned PUT 200, got %v %v", resp, err)
	} else {
		resp.Body.Close()
	}

	// 3. AES-256-GCM envelope encryption with storage-key AAD binding.
	encProf := h.s3.Profile("", "AES-256-GCM Encrypted Legal Vault")
	encProf.Encrypted = true
	encProf.KeyID = "legal-2026"
	encSaved, err := p.SaveStorageProfile(ctx, h.admin, encProf)
	if err != nil {
		t.Fatalf("SaveStorageProfile(enc): %v", err)
	}
	secret := []byte("CONFIDENTIAL: merger term sheet v1")
	info, err := p.PutStorageObject(ctx, h.admin, encSaved.ID, "legal/term-sheet.txt", bytes.NewReader(secret), int64(len(secret)), "text/plain", nil)
	if err != nil || !info.Encrypted || info.SHA256 != v9SHA256Hex(secret) {
		t.Fatalf("encrypted put: %+v err=%v", info, err)
	}
	rawCipher, _ := h.s3.Handler.Object(TestS3Bucket, "legal/term-sheet.txt")
	if !bytes.HasPrefix(rawCipher, []byte(v9EnvelopeMagic)) || bytes.Contains(rawCipher, []byte("CONFIDENTIAL")) {
		t.Fatalf("expected opaque RGE1 envelope at rest")
	}
	rc, _, err := p.OpenStorageObject(ctx, h.admin, encSaved.ID, "legal/term-sheet.txt")
	if err != nil {
		t.Fatalf("OpenStorageObject(enc): %v", err)
	}
	plain, _ := io.ReadAll(rc)
	if !bytes.Equal(plain, secret) {
		t.Fatalf("decrypted payload mismatch: %q", plain)
	}
	encDrv, _ := p.v9DriverFor(encSaved)
	if _, err := encDrv.PutObject(ctx, encSaved, "legal/swapped.txt", bytes.NewReader(rawCipher), int64(len(rawCipher)), "text/plain", nil); err != nil {
		t.Fatalf("raw swap put: %v", err)
	}
	if _, _, err := p.v9Read(ctx, encSaved, "legal/swapped.txt"); !errors.Is(err, ErrStorageIntegrity) {
		t.Fatalf("expected AAD-bound ciphertext swap to fail integrity, got %v", err)
	}

	// 4. Tiered offload: bounded hot cache serves repeat reads without touching S3.
	tier := h.s3.Profile("", "Tiered S3 + hot cache")
	tier.Topology = StorageTopologyTieredOffload
	tier.HotCacheMaxBytes = 1 << 20
	tierSaved, err := p.SaveStorageProfile(ctx, h.admin, tier)
	if err != nil {
		t.Fatalf("SaveStorageProfile(tier): %v", err)
	}
	hot := []byte("hot asset bytes")
	if _, err := p.PutStorageObject(ctx, h.admin, tierSaved.ID, "hot/asset.bin", bytes.NewReader(hot), int64(len(hot)), "application/octet-stream", nil); err != nil {
		t.Fatalf("tier put: %v", err)
	}
	before := h.s3.Handler.RequestCount()
	for range 3 {
		if data, _, err := p.v9Read(ctx, tierSaved, "hot/asset.bin"); err != nil || !bytes.Equal(data, hot) {
			t.Fatalf("tier read: %v", err)
		}
	}
	if h.s3.Handler.RequestCount() != before {
		t.Fatalf("expected hot-cache hits to avoid S3 requests (before=%d after=%d)", before, h.s3.Handler.RequestCount())
	}
	rep, err := p.RunStorageMaintenance(ctx, h.admin, StorageMaintenanceRequest{Action: "evict_hot_cache", SourceProfileID: tierSaved.ID})
	if err != nil || rep.Processed != 1 || rep.BytesTransferred != int64(len(hot)) {
		t.Fatalf("evict_hot_cache report: %+v err=%v", rep, err)
	}
	if _, _, err := p.v9Read(ctx, tierSaved, "hot/asset.bin"); err != nil || h.s3.Handler.RequestCount() == before {
		t.Fatalf("expected cold read to hit S3 after eviction, err=%v", err)
	}

	// 5. CAS deduplication with reference counting.
	cas, err := p.SaveStorageProfile(ctx, h.admin, StorageProfile{Name: "CAS Dedup", Driver: StorageDriverCAS})
	if err != nil {
		t.Fatalf("SaveStorageProfile(cas): %v", err)
	}
	same := []byte("identical brand guideline PDF bytes")
	i1, err := p.PutStorageObject(ctx, h.admin, cas.ID, "a/guide.pdf", bytes.NewReader(same), int64(len(same)), "application/pdf", nil)
	if err != nil || i1.Metadata["deduplicated"] == "true" {
		t.Fatalf("first CAS put: %+v err=%v", i1, err)
	}
	i2, err := p.PutStorageObject(ctx, h.admin, cas.ID, "b/guide-copy.pdf", bytes.NewReader(same), int64(len(same)), "application/pdf", nil)
	if err != nil || i2.Metadata["deduplicated"] != "true" {
		t.Fatalf("expected second CAS put to deduplicate: %+v err=%v", i2, err)
	}
	casFS := p.v9.fsFor(cas, "cas")
	if objs, _ := casFS.List("cas/objects/"); len(objs) != 1 {
		t.Fatalf("expected exactly one CAS blob, got %v", objs)
	}
	_ = p.DeleteStorageObject(ctx, h.admin, cas.ID, "a/guide.pdf")
	if objs, _ := casFS.List("cas/objects/"); len(objs) != 1 {
		t.Fatalf("expected blob retained while referenced, got %v", objs)
	}
	_ = p.DeleteStorageObject(ctx, h.admin, cas.ID, "b/guide-copy.pdf")
	if objs, _ := casFS.List("cas/objects/"); len(objs) != 0 {
		t.Fatalf("expected blob garbage-collected after last reference, got %v", objs)
	}

	// 6. Quotas (files and bytes).
	quota, err := p.SaveStorageProfile(ctx, h.admin, StorageProfile{Name: "Quota Disk", Driver: StorageDriverMemory, MaxFilesQuota: 1, MaxBytesQuota: 64})
	if err != nil {
		t.Fatalf("SaveStorageProfile(quota): %v", err)
	}
	if _, err := p.PutStorageObject(ctx, h.admin, quota.ID, "q/1.txt", strings.NewReader("small"), 5, "text/plain", nil); err != nil {
		t.Fatalf("quota put 1: %v", err)
	}
	if _, err := p.PutStorageObject(ctx, h.admin, quota.ID, "q/2.txt", strings.NewReader("small"), 5, "text/plain", nil); !errors.Is(err, ErrStorageQuotaExceeded) {
		t.Fatalf("expected file quota exceeded, got %v", err)
	}
	if _, err := p.PutStorageObject(ctx, h.admin, quota.ID, "q/1.txt", strings.NewReader(strings.Repeat("x", 80)), 80, "text/plain", nil); !errors.Is(err, ErrStorageQuotaExceeded) {
		t.Fatalf("expected byte quota exceeded on overwrite, got %v", err)
	}
	usage := p.GetStorageUsageSummary(ctx, "t_v9")
	foundQuota := false
	for _, u := range usage.Profiles {
		if u.ProfileID == quota.ID && u.Objects == 1 && u.PercentFiles == 100 {
			foundQuota = true
		}
	}
	if !foundQuota {
		t.Fatalf("expected usage summary to report quota profile at 100%% files: %+v", usage.Profiles)
	}

	// 7. Dual-write and replicated failover topologies.
	replica, _ := p.SaveStorageProfile(ctx, h.admin, StorageProfile{Name: "Replica Memory", Driver: StorageDriverMemory})
	primary, err := p.SaveStorageProfile(ctx, h.admin, StorageProfile{Name: "Failover Primary", Driver: StorageDriverMemory, Topology: StorageTopologyReplicatedFailover, ReplicaProfileID: replica.ID})
	if err != nil {
		t.Fatalf("SaveStorageProfile(failover): %v", err)
	}
	if _, err := p.PutStorageObject(ctx, h.admin, primary.ID, "f/doc.txt", strings.NewReader("replicated"), 10, "text/plain", nil); err != nil {
		t.Fatalf("failover put: %v", err)
	}
	pd, _ := p.v9DriverFor(primary)
	_ = pd.DeleteObject(ctx, primary, "f/doc.txt")
	if data, _, err := p.v9Read(ctx, primary, "f/doc.txt"); err != nil || string(data) != "replicated" {
		t.Fatalf("expected replica fallback read, got %q err=%v", data, err)
	}
	if _, err := p.SaveStorageProfile(ctx, h.admin, StorageProfile{Name: "Self replica", Driver: StorageDriverMemory, Topology: StorageTopologyDualWrite}); err == nil {
		t.Fatalf("expected dual_write without replica to be rejected")
	}
	if err := p.DeleteStorageProfile(ctx, h.admin, replica.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected referenced replica deletion conflict, got %v", err)
	}
	if _, err := NormalizeStorageKey("../../etc/passwd"); !errors.Is(err, ErrInvalidStorageKey) {
		t.Fatalf("expected traversal key rejection, got %v", err)
	}
}

func TestV9RoutingFoldersVersioningOffloadAndMaintenance(t *testing.T) {
	h := newV9Harness(t)
	ctx := context.Background()
	p := h.panel

	p.AddMediaUploadHook(func(_ context.Context, item *MediaItem, _ []byte) error {
		if strings.HasPrefix(item.MIMEType, "image/") {
			item.PerceptualHash = "wph:00ff00ff00ff00ff"
			item.Variants = map[string]string{"thumb": "/admin/api/media/" + item.ID + "/blob"}
		}
		return nil
	})

	s3Prof := h.s3.Profile("", "Cloud S3 Offload + CDN")
	s3Prof.CDNBaseURL = "https://cdn.rawgo.test"
	s3Saved, err := p.SaveStorageProfile(ctx, h.admin, s3Prof)
	if err != nil {
		t.Fatalf("SaveStorageProfile: %v", err)
	}
	vault := h.s3.Profile("", "Encrypted Vault")
	vault.Encrypted = true
	vaultSaved, _ := p.SaveStorageProfile(ctx, h.admin, vault)

	// Routing rules: PDFs → S3 (+CDN); private documents → encrypted vault (higher priority).
	if _, err := p.SaveStorageRoutingRule(ctx, h.admin, StorageRoutingRule{Name: "Private docs to vault", Priority: 1, MIMEGroup: "document", Visibility: "private", TargetProfileID: vaultSaved.ID, ForceEncrypted: true}); err != nil {
		t.Fatalf("SaveStorageRoutingRule(vault): %v", err)
	}
	if _, err := p.SaveStorageRoutingRule(ctx, h.admin, StorageRoutingRule{Name: "PDFs to S3", Priority: 5, ContentType: "application/pdf", TargetProfileID: s3Saved.ID}); err != nil {
		t.Fatalf("SaveStorageRoutingRule(s3): %v", err)
	}
	if _, err := p.SaveStorageRoutingRule(ctx, h.admin, StorageRoutingRule{Name: "bad", MIMEGroup: "hologram", TargetProfileID: s3Saved.ID}); err == nil {
		t.Fatalf("expected invalid MIME group rejection")
	}
	if d := p.EvaluateStorageRoute("t_v9", StorageRouteInput{MIMEType: "application/pdf", SizeBytes: 10, Visibility: "private"}); d.Profile.ID != vaultSaved.ID || !d.ForceEncrypted {
		t.Fatalf("expected private PDF routed to vault, got %+v", d)
	}
	if d := p.EvaluateStorageRoute("t_v9", StorageRouteInput{MIMEType: "application/pdf", SizeBytes: 10}); d.Profile.ID != s3Saved.ID || !d.Matched {
		t.Fatalf("expected public PDF routed to S3, got %+v", d)
	}
	if d := p.EvaluateStorageRoute("t_v9", StorageRouteInput{MIMEType: "image/png", SizeBytes: 10}); d.Matched || d.Profile.ID != BuiltinStorageProfileID {
		t.Fatalf("expected images to fall through to built-in storage, got %+v", d)
	}

	// Virtual folders + cycle rejection.
	brand, err := p.SaveMediaFolder(ctx, h.admin, MediaFolder{Name: "Brand Assets", Color: "#2271b1"})
	if err != nil {
		t.Fatalf("SaveMediaFolder: %v", err)
	}
	logos, _ := p.SaveMediaFolder(ctx, h.admin, MediaFolder{Name: "Logos", ParentID: brand.ID})
	dark, _ := p.SaveMediaFolder(ctx, h.admin, MediaFolder{Name: "Dark Variants", ParentID: logos.ID})
	brand.ParentID = dark.ID
	if _, err := p.SaveMediaFolder(ctx, h.admin, brand); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected folder cycle rejection, got %v", err)
	}
	brand.ParentID = brand.ID
	if _, err := p.SaveMediaFolder(ctx, h.admin, brand); err == nil {
		t.Fatalf("expected self-parent rejection")
	}
	if _, err := p.SaveMediaFolder(ctx, h.admin, MediaFolder{Name: "Bad color", Color: "red"}); err == nil {
		t.Fatalf("expected invalid color rejection")
	}
	press, _ := p.SaveMediaFolder(ctx, h.admin, MediaFolder{Name: "Press Kits"})
	if got := p.ListMediaFolders("t_v9"); len(got) != 4 || got[0].ID != brand.ID || got[1].ID != logos.ID || got[2].ID != dark.ID {
		t.Fatalf("expected depth-first folder order, got %+v", got)
	}

	logoV1 := v9PNG(t, 8, 8, color.RGBA{R: 34, G: 113, B: 177, A: 255})
	logo := h.upload("rawgo-logo.png", logoV1, map[string]string{"folder_id": logos.ID})
	if logo.FolderID != logos.ID || logo.Offloaded || logo.PerceptualHash != "wph:00ff00ff00ff00ff" || logo.Variants["thumb"] == "" || logo.Version != 1 {
		t.Fatalf("expected foldered local image with hook-computed hash/variants, got %+v", logo)
	}
	pdf := h.upload("press-release.pdf", []byte("%PDF-1.4\n% RawGo press release\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n"), map[string]string{"folder_id": press.ID})
	if !pdf.Offloaded || pdf.StorageProfileID != s3Saved.ID || pdf.Encrypted {
		t.Fatalf("expected PDF offloaded to S3 by routing rule, got %+v", pdf)
	}
	if !strings.HasPrefix(p.ResolveMediaPublicURL("t_v9", pdf.ID), "https://cdn.rawgo.test/media/") {
		t.Fatalf("expected CDN URL for public offloaded PDF, got %q", p.ResolveMediaPublicURL("t_v9", pdf.ID))
	}
	secretDoc := h.upload("board-minutes.pdf", []byte("%PDF-1.4\n% board minutes\n%%EOF\n"), map[string]string{"visibility": "private"})
	if !secretDoc.Encrypted || secretDoc.StorageProfileID != vaultSaved.ID || secretDoc.Visibility != "private" {
		t.Fatalf("expected private PDF encrypted in vault, got %+v", secretDoc)
	}
	if got := p.ResolveMediaPublicURL("t_v9", secretDoc.ID); got != "/admin/dl/file/"+secretDoc.ID {
		t.Fatalf("expected gated /dl/file URL for encrypted media, got %q", got)
	}

	// Folder queries, subfolders, unfiled & smart views.
	if res, _ := p.QueryMedia(ctx, h.admin, MediaQuery{FolderID: logos.ID}); res.Total != 1 {
		t.Fatalf("expected 1 item in Logos, got %d", res.Total)
	}
	if res, _ := p.QueryMedia(ctx, h.admin, MediaQuery{FolderID: brand.ID}); res.Total != 0 {
		t.Fatalf("expected 0 direct items in Brand Assets, got %d", res.Total)
	}
	if res, _ := p.QueryMedia(ctx, h.admin, MediaQuery{FolderID: brand.ID, IncludeSubfolders: true}); res.Total != 1 {
		t.Fatalf("expected 1 item in Brand Assets including subfolders, got %d", res.Total)
	}
	if res, _ := p.QueryMedia(ctx, h.admin, MediaQuery{FolderID: "_unfiled"}); res.Total != 1 || res.Items[0].ID != secretDoc.ID {
		t.Fatalf("expected only board minutes unfiled, got %+v", res.Items)
	}
	if res, _ := p.QueryMedia(ctx, h.admin, MediaQuery{SmartFilter: "encrypted"}); res.Total != 1 {
		t.Fatalf("expected 1 encrypted item, got %d", res.Total)
	}
	if res, _ := p.QueryMedia(ctx, h.admin, MediaQuery{SmartFilter: "offloaded"}); res.Total != 2 {
		t.Fatalf("expected 2 offloaded items, got %d", res.Total)
	}
	if _, err := p.MoveMediaToFolder(ctx, h.admin, []string{secretDoc.ID}, press.ID); err != nil {
		t.Fatalf("MoveMediaToFolder: %v", err)
	}
	smartFolder, _ := p.SaveMediaFolder(ctx, h.admin, MediaFolder{Name: "Offloaded view", SmartFilter: "offloaded"})
	if _, err := p.MoveMediaToFolder(ctx, h.admin, []string{logo.ID}, smartFolder.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected moving into smart view to conflict, got %v", err)
	}

	// Focal point / extended details.
	fx, fy, vis := 31.25, 140.0, "public"
	tags := []string{"brand, logo", "Logo"}
	upd, err := p.UpdateMediaExtendedDetails(ctx, h.admin, logo.ID, MediaExtendedPatch{FocalX: &fx, FocalY: &fy, Visibility: &vis, Tags: &tags})
	if err != nil || upd.FocalX != 31.3 || upd.FocalY != 100 || len(upd.Tags) != 2 {
		t.Fatalf("expected clamped focal point and deduped tags, got %+v err=%v", upd, err)
	}

	// v1 -> v2 replacement keeps MediaID & references; rollback restores v1 bytes as v3.
	post, err := p.SaveContent(ctx, h.admin, "post", "", ContentInput{
		Title: "Brand refresh", Status: StatusPublished, FeaturedMediaID: logo.ID,
		Blocks: []ContentBlock{{Type: "image", URL: logo.URL, Alt: "RawGo logo"}},
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}
	logoV2 := v9PNG(t, 16, 16, color.RGBA{R: 214, G: 54, B: 56, A: 255})
	v2, err := p.ReplaceMediaFile(ctx, h.admin, logo.ID, "rawgo-logo-2026.png", logoV2, "2026 refresh")
	if err != nil || v2.ID != logo.ID || v2.Version != 2 || v2.SHA256 != v9SHA256Hex(logoV2) || v2.Width != 16 || v2.Filename != "rawgo-logo-2026.png" {
		t.Fatalf("ReplaceMediaFile: %+v err=%v", v2, err)
	}
	blob := h.do(http.MethodGet, "/admin/api/media/"+logo.ID+"/blob", "", nil, nil)
	if blob.Code != http.StatusOK || !bytes.Equal(blob.Body.Bytes(), logoV2) {
		t.Fatalf("expected blob endpoint to serve v2 bytes, got %d", blob.Code)
	}
	if _, err := p.ReplaceMediaFile(ctx, h.admin, logo.ID, "evil.html", []byte("<html><script>alert(1)</script></html>"), ""); !errors.Is(err, ErrUnsupportedMediaType) {
		t.Fatalf("expected MIME-sniffed replacement rejection, got %v", err)
	}
	versions, _ := p.ListMediaVersions(ctx, "t_v9", logo.ID)
	if len(versions) != 2 || versions[0].Version != 1 || versions[0].SHA256 != v9SHA256Hex(logoV1) || versions[1].Note != "2026 refresh" {
		t.Fatalf("unexpected version history: %+v", versions)
	}
	v3, err := p.RestoreMediaVersion(ctx, h.admin, logo.ID, 1, "")
	if err != nil || v3.Version != 3 || v3.SHA256 != v9SHA256Hex(logoV1) || v3.ID != logo.ID {
		t.Fatalf("RestoreMediaVersion: %+v err=%v", v3, err)
	}
	_, restored, err := p.ReadMediaBytes(ctx, "t_v9", logo.ID)
	if err != nil || !bytes.Equal(restored, logoV1) {
		t.Fatalf("expected restored v1 bytes, err=%v", err)
	}
	if cur, _, _ := p.GetContent("t_v9", "post", post.ID); cur.FeaturedMediaID != logo.ID {
		t.Fatalf("expected post references to stay intact after rollback")
	}

	// Offload job → S3, scrub integrity, detect corruption, recall to local.
	rep, err := p.RunStorageMaintenance(ctx, h.admin, StorageMaintenanceRequest{Action: "offload", TargetProfileID: s3Saved.ID, MediaIDs: []string{logo.ID}})
	if err != nil || rep.Succeeded != 1 || rep.BytesTransferred == 0 {
		t.Fatalf("offload report: %+v err=%v", rep, err)
	}
	offloaded, _ := p.GetMediaItem(ctx, "t_v9", logo.ID)
	if !offloaded.Offloaded || offloaded.StorageProfileID != s3Saved.ID {
		t.Fatalf("expected logo offloaded, got %+v", offloaded)
	}
	if !h.sawEvent("storage_job") {
		t.Fatalf("expected storage_job realtime events")
	}
	scrub, err := p.RunStorageMaintenance(ctx, h.admin, StorageMaintenanceRequest{Action: "scrub_sha256"})
	if err != nil || len(scrub.CorruptedIDs) != 0 || scrub.Processed != 3 {
		t.Fatalf("clean scrub report: %+v err=%v", scrub, err)
	}
	drv, _ := p.v9DriverFor(s3Saved)
	if _, err := drv.PutObject(ctx, s3Saved, offloaded.StorageKey, strings.NewReader("bit rot"), 7, "image/png", map[string]string{"rg-sha256": offloaded.SHA256}); err != nil {
		t.Fatalf("corrupt object: %v", err)
	}
	scrub, _ = p.RunStorageMaintenance(ctx, h.admin, StorageMaintenanceRequest{Action: "scrub_sha256"})
	if len(scrub.CorruptedIDs) != 1 || scrub.CorruptedIDs[0] != logo.ID {
		t.Fatalf("expected corrupted logo to be detected, got %+v", scrub)
	}
	_, _ = drv.PutObject(ctx, s3Saved, offloaded.StorageKey, bytes.NewReader(logoV1), int64(len(logoV1)), "image/png", nil)
	recall, err := p.RunStorageMaintenance(ctx, h.admin, StorageMaintenanceRequest{Action: "recall_to_local", MediaIDs: []string{logo.ID, pdf.ID}})
	if err != nil || recall.Succeeded != 2 {
		t.Fatalf("recall report: %+v err=%v", recall, err)
	}
	if back, _ := p.GetMediaItem(ctx, "t_v9", pdf.ID); back.Offloaded || back.StorageProfileID != BuiltinStorageProfileID {
		t.Fatalf("expected PDF recalled to built-in storage, got %+v", back)
	}

	// Deleting a folder re-parents children and media.
	if err := p.DeleteMediaFolder(ctx, h.admin, logos.ID); err != nil {
		t.Fatalf("DeleteMediaFolder: %v", err)
	}
	if moved, _ := p.GetMediaItem(ctx, "t_v9", logo.ID); moved.FolderID != brand.ID {
		t.Fatalf("expected logo re-parented to Brand Assets, got %q", moved.FolderID)
	}
	if f, ok := p.v9Folder("t_v9", dark.ID); !ok || f.ParentID != brand.ID {
		t.Fatalf("expected child folder re-parented")
	}

	// Presigned upload grant → token PUT → complete.
	grantRec := h.jsonPOST("/admin/api/storage/presigned-upload", PresignedUploadRequest{Filename: "kit.png", ContentType: "image/png", SizeBytes: int64(len(logoV2)), FolderID: press.ID})
	if grantRec.Code != http.StatusCreated {
		t.Fatalf("init presigned upload: %d %s", grantRec.Code, grantRec.Body.String())
	}
	var grant struct {
		Grant PresignedUploadGrant `json:"grant"`
	}
	_ = json.Unmarshal(grantRec.Body.Bytes(), &grant)
	putRec := h.do(http.MethodPut, grant.Grant.UploadURL, "anon", bytes.NewReader(logoV2), map[string]string{"Content-Type": "image/png"})
	if putRec.Code != http.StatusOK {
		t.Fatalf("presigned PUT: %d %s", putRec.Code, putRec.Body.String())
	}
	if over := h.do(http.MethodPut, grant.Grant.UploadURL, "anon", bytes.NewReader(append(logoV2, 0, 0, 0)), nil); over.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected oversized presigned PUT 413, got %d", over.Code)
	}
	doneRec := h.jsonPOST(grant.Grant.UploadURL+"/complete", MediaUploadDetails{Title: "Press kit hero"})
	if doneRec.Code != http.StatusCreated || !strings.Contains(doneRec.Body.String(), press.ID) {
		t.Fatalf("complete presigned upload: %d %s", doneRec.Code, doneRec.Body.String())
	}
	if again := h.jsonPOST(grant.Grant.UploadURL+"/complete", MediaUploadDetails{}); again.Code != http.StatusNotFound {
		t.Fatalf("expected single-use grant, got %d", again.Code)
	}

	// SafeDeleteMedia purges overlay, versions and orphaned objects.
	if _, err := p.SafeDeleteMedia(ctx, h.admin, logo.ID, true, true); err != nil {
		t.Fatalf("SafeDeleteMedia: %v", err)
	}
	if _, ok := p.v9Meta(logo.ID); ok {
		t.Fatalf("expected V9 overlay purged on delete")
	}
}

func TestV9DocumentLibrariesGatedDeliveryRangeZipAndBlock(t *testing.T) {
	h := newV9Harness(t)
	ctx := context.Background()
	p := h.panel

	s3Saved, _ := p.SaveStorageProfile(ctx, h.admin, h.s3.Profile("", "Cloud S3"))
	pressFolder, _ := p.SaveMediaFolder(ctx, h.admin, MediaFolder{Name: "Press Kits"})
	researchFolder, _ := p.SaveMediaFolder(ctx, h.admin, MediaFolder{Name: "Research"})

	specV1 := []byte("Architecture specification v1\n" + strings.Repeat("RawGo zero-dependency primitives. ", 40))
	spec := h.upload("architecture-spec.txt", specV1, map[string]string{"folder_id": pressFolder.ID})
	specV2 := []byte("Architecture specification v2\n" + strings.Repeat("Independent primitives, MVC composition. ", 40))
	if _, err := p.ReplaceMediaFile(ctx, h.admin, spec.ID, "architecture-spec.txt", specV2, "v2"); err != nil {
		t.Fatalf("ReplaceMediaFile: %v", err)
	}
	logo := h.upload("press-logo.png", v9PNG(t, 4, 4, color.RGBA{G: 200, A: 255}), map[string]string{"folder_id": pressFolder.ID})
	offPDF := h.upload("offloaded.pdf", []byte("%PDF-1.4\n% offloaded whitepaper\n%%EOF\n"), map[string]string{"folder_id": pressFolder.ID, "storage_profile_id": s3Saved.ID})
	whitepaper := h.upload("member-whitepaper.txt", []byte("Members-only research whitepaper"), map[string]string{"folder_id": researchFolder.ID})
	secretMemo := h.upload("signed-memo.txt", []byte("Signed-link-only memo"), nil)
	pwDoc := h.upload("password-brief.txt", []byte("Password protected briefing"), nil)

	public, err := p.SaveDocumentLibrary(ctx, h.admin, DocumentLibrary{Title: "Public Press Kit", FolderID: pressFolder.ID, AllowBulkZip: true, ShowVersionBadge: true, ShowDownloadCount: true})
	if err != nil {
		t.Fatalf("SaveDocumentLibrary(public): %v", err)
	}
	roles, _ := p.SaveDocumentLibrary(ctx, h.admin, DocumentLibrary{Title: "Subscriber Research Vault", FolderID: researchFolder.ID, Visibility: "roles", AllowedRoles: []string{"subscriber"}, Layout: "cards"})
	pwLib, err := p.SaveDocumentLibrary(ctx, h.admin, DocumentLibrary{Title: "Board Briefings", Visibility: "password", Password: "correct horse battery", MediaIDs: []string{pwDoc.ID}})
	if err != nil {
		t.Fatalf("SaveDocumentLibrary(password): %v", err)
	}
	signedLib, _ := p.SaveDocumentLibrary(ctx, h.admin, DocumentLibrary{Title: "Signed Memos", Visibility: "signed_only", MediaIDs: []string{secretMemo.ID}})
	if _, err := p.SaveDocumentLibrary(ctx, h.admin, DocumentLibrary{Title: "Dup", Slug: public.Slug}); err == nil {
		t.Fatalf("expected duplicate slug rejection")
	}
	if _, err := p.SaveDocumentLibrary(ctx, h.admin, DocumentLibrary{Title: "No password", Visibility: "password"}); err == nil {
		t.Fatalf("expected password library without password to be rejected")
	}
	if strings.Contains(fmt.Sprint(pwLib.Redacted()), "pbkdf2") {
		t.Fatalf("expected Redacted() to strip password hash")
	}

	// Public library page: searchable, sortable, CSP-clean, with bulk ZIP controls.
	page := h.do(http.MethodGet, "/admin/dl/"+public.Slug+"?q=architecture", "anon", nil, nil)
	body := page.Body.String()
	if page.Code != http.StatusOK || !strings.Contains(body, "rg-doclib-table") || !strings.Contains(body, "architecture-spec.txt") || strings.Contains(body, "press-logo.png") {
		t.Fatalf("expected filtered public library page, got %d", page.Code)
	}
	for _, hook := range []string{"data-doclib-select-all", "data-doclib-item-check", "data-doclib-zip-btn", "data-doclib-selected-count", "data-doclib-search", `data-doclib-zip-form`, `<span class="rg-version-badge">v2</span>`} {
		if !strings.Contains(body, hook) {
			t.Fatalf("public library page missing %s", hook)
		}
	}
	assertCSPClean(t, "public library", body)
	sorted := h.do(http.MethodGet, "/admin/dl/"+public.Slug+"?sort=size_bytes&dir=desc", "anon", nil, nil).Body.String()
	if strings.Index(sorted, "architecture-spec.txt") > strings.Index(sorted, "press-logo.png") {
		t.Fatalf("expected size-desc sort to list the large spec first")
	}

	// Public file delivery with RFC 9110 Range support and counted downloads.
	full := h.do(http.MethodGet, "/admin/dl/file/"+spec.ID+"?lib="+public.Slug, "anon", nil, nil)
	if full.Code != http.StatusOK || !bytes.Equal(full.Body.Bytes(), specV2) || full.Header().Get("ETag") != `"`+v9SHA256Hex(specV2)+`"` ||
		!strings.Contains(full.Header().Get("Content-Security-Policy"), "sandbox") || full.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("expected full v2 download with ETag/CSP/Accept-Ranges, got %d %v", full.Code, full.Header())
	}
	partial := h.do(http.MethodGet, "/admin/dl/file/"+spec.ID, "anon", nil, map[string]string{"Range": "bytes=14-26"})
	if partial.Code != http.StatusPartialContent || partial.Body.String() != string(specV2[14:27]) ||
		partial.Header().Get("Content-Range") != fmt.Sprintf("bytes 14-26/%d", len(specV2)) {
		t.Fatalf("expected 206 partial content, got %d %q %v", partial.Code, partial.Body.String(), partial.Header())
	}
	if item, _ := p.GetMediaItem(ctx, "t_v9", spec.ID); item.DownloadCount != 1 {
		t.Fatalf("expected exactly 1 counted download (mid-file ranges not counted), got %d", item.DownloadCount)
	}
	logs, _ := p.ListMediaDownloadLogs(ctx, h.admin, spec.ID, 10)
	if len(logs) != 1 || logs[0].Version != 2 || logs[0].LibraryID != public.ID || logs[0].DeliveryMode != "stream" {
		t.Fatalf("unexpected download logs: %+v", logs)
	}
	audits, _ := p.AuditSink().List(ctx, "t_v9", 200, "")
	sawAudit := false
	for _, a := range audits {
		if a.Event == "media.downloaded" && a.RecordID == spec.ID {
			sawAudit = true
		}
	}
	if !sawAudit {
		t.Fatalf("expected media.downloaded audit frame")
	}

	// Offloaded + unencrypted → 302 to a short-lived SigV4 presigned S3 URL.
	redir := h.do(http.MethodGet, "/admin/dl/file/"+offPDF.ID, "anon", nil, nil)
	if redir.Code != http.StatusFound || !strings.HasPrefix(redir.Header().Get("Location"), h.s3.URL) || !strings.Contains(redir.Header().Get("Location"), "X-Amz-Signature=") {
		t.Fatalf("expected 302 to presigned S3 URL, got %d %q", redir.Code, redir.Header().Get("Location"))
	}
	if resp, err := http.Get(redir.Header().Get("Location")); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected presigned S3 redirect target to serve the PDF: %v", err)
	} else {
		resp.Body.Close()
	}

	// RBAC role-gated library.
	if rec := h.do(http.MethodGet, "/admin/dl/"+roles.Slug, "anon", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous role-gated library, got %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/admin/dl/"+roles.Slug, "contributor", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for contributor on subscriber library, got %d", rec.Code)
	}
	subPage := h.do(http.MethodGet, "/admin/dl/"+roles.Slug, "subscriber", nil, nil)
	if subPage.Code != http.StatusOK || !strings.Contains(subPage.Body.String(), "rg-doclib-cards") {
		t.Fatalf("expected subscriber to see cards layout, got %d", subPage.Code)
	}
	if rec := h.do(http.MethodGet, "/admin/dl/file/"+whitepaper.ID, "anon", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected anonymous file download from role library to be denied, got %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/admin/dl/file/"+whitepaper.ID, "subscriber", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("expected subscriber file download, got %d", rec.Code)
	}

	// Password library with HttpOnly HMAC unlock cookie.
	locked := h.do(http.MethodGet, "/admin/dl/"+pwLib.Slug, "anon", nil, nil)
	if locked.Code != http.StatusUnauthorized || !strings.Contains(locked.Body.String(), `name="password"`) {
		t.Fatalf("expected password form, got %d", locked.Code)
	}
	if rec := h.do(http.MethodGet, "/admin/dl/file/"+pwDoc.ID, "anon", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected locked file 401, got %d", rec.Code)
	}
	formHdr := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Sec-Fetch-Site": "same-origin"}
	wrong := h.do(http.MethodPost, "/admin/dl/"+pwLib.Slug+"/unlock", "anon", strings.NewReader("password=nope"), formHdr)
	if wrong.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on wrong password, got %d", wrong.Code)
	}
	crossSite := h.do(http.MethodPost, "/admin/dl/"+pwLib.Slug+"/unlock", "anon", strings.NewReader("password=correct+horse+battery"), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Sec-Fetch-Site": "cross-site"})
	if crossSite.Code != http.StatusForbidden {
		t.Fatalf("expected cross-site unlock to be rejected, got %d", crossSite.Code)
	}
	unlock := h.do(http.MethodPost, "/admin/dl/"+pwLib.Slug+"/unlock", "anon", strings.NewReader("password=correct+horse+battery"), formHdr)
	cookie := unlock.Header().Get("Set-Cookie")
	if unlock.Code != http.StatusSeeOther || !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") || !strings.Contains(cookie, "Path=/admin/dl") {
		t.Fatalf("expected 303 with HttpOnly SameSite=Strict unlock cookie, got %d %q", unlock.Code, cookie)
	}
	cookieHdr := map[string]string{"Cookie": strings.SplitN(cookie, ";", 2)[0]}
	if rec := h.do(http.MethodGet, "/admin/dl/"+pwLib.Slug, "anon", nil, cookieHdr); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "password-brief.txt") {
		t.Fatalf("expected unlocked library page, got %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/admin/dl/file/"+pwDoc.ID, "anon", nil, cookieHdr); rec.Code != http.StatusOK {
		t.Fatalf("expected unlocked file download, got %d", rec.Code)
	}
	forged := map[string]string{"Cookie": p.v9UnlockCookieName(pwLib) + "=9999999999.deadbeef"}
	if rec := h.do(http.MethodGet, "/admin/dl/file/"+pwDoc.ID, "anon", nil, forged); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected forged unlock cookie rejection, got %d", rec.Code)
	}

	// Signed-only library: expiring, count-limited HMAC links.
	if rec := h.do(http.MethodGet, "/admin/dl/"+signedLib.Slug, "anon", nil, nil); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "Signed links only") {
		t.Fatalf("expected signed-only notice, got %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/admin/dl/file/"+secretMemo.ID, "anon", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected signed-only file without token denied, got %d", rec.Code)
	}
	linkRec := h.jsonPOST("/admin/api/media/"+secretMemo.ID+"/signed-links", map[string]any{"ttl_minutes": 60, "max_downloads": 2, "library_id": signedLib.ID})
	if linkRec.Code != http.StatusCreated {
		t.Fatalf("create signed link: %d %s", linkRec.Code, linkRec.Body.String())
	}
	var linkOut struct {
		Link SignedDownloadLink `json:"link"`
		URL  string             `json:"url"`
	}
	_ = json.Unmarshal(linkRec.Body.Bytes(), &linkOut)
	for i := range 2 {
		if rec := h.do(http.MethodGet, linkOut.URL, "anon", nil, nil); rec.Code != http.StatusOK || rec.Body.String() != "Signed-link-only memo" {
			t.Fatalf("signed download %d: %d", i+1, rec.Code)
		}
	}
	if rec := h.do(http.MethodGet, linkOut.URL, "anon", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected exhausted signed link to be denied, got %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/admin/dl/file/"+secretMemo.ID+"?token="+url.QueryEscape(linkOut.Link.Token+"00"), "anon", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected tampered token denied, got %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/admin/dl/file/"+spec.ID+"?token="+url.QueryEscape(linkOut.Link.Token), "anon", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected token bound to a different media to be denied, got %d", rec.Code)
	}
	expiring, err := p.CreateSignedDownloadLink(ctx, h.admin, secretMemo.ID, "", time.Hour, 0)
	if err != nil {
		t.Fatalf("CreateSignedDownloadLink: %v", err)
	}
	p.cms.mu.Lock()
	l := p.cms.SignedDownloadLinks[expiring.ID]
	l.ExpiresAt = time.Now().Add(-time.Minute).Truncate(time.Second)
	p.cms.SignedDownloadLinks[expiring.ID] = l
	p.cms.mu.Unlock()
	if _, err := p.VerifySignedDownloadToken(p.v9SignLink(l), secretMemo.ID); !errors.Is(err, ErrSignedLinkInvalid) || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected expired link rejection, got %v", err)
	}

	// Streaming, Zip-Slip-safe bulk ZIP bundle.
	csrf := p.IssueCSRFToken(nil)
	zipForm := url.Values{"_csrf": {csrf}, "media_ids": {spec.ID, logo.ID}}
	zipRec := h.do(http.MethodPost, "/admin/dl/"+public.Slug+"/zip", "anon", strings.NewReader(zipForm.Encode()), formHdr)
	if zipRec.Code != http.StatusOK || zipRec.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("expected ZIP bundle, got %d %s", zipRec.Code, zipRec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(zipRec.Body.Bytes()), int64(zipRec.Body.Len()))
	if err != nil || len(zr.File) != 2 {
		t.Fatalf("expected 2-entry ZIP, err=%v", err)
	}
	for _, f := range zr.File {
		if strings.Contains(f.Name, "/") || strings.Contains(f.Name, "..") {
			t.Fatalf("unsafe ZIP entry name %q", f.Name)
		}
		if f.Name == "architecture-spec.txt" {
			rc, _ := f.Open()
			data, _ := io.ReadAll(rc)
			rc.Close()
			if !bytes.Equal(data, specV2) {
				t.Fatalf("ZIP entry content mismatch")
			}
		}
	}
	if rec := h.do(http.MethodPost, "/admin/dl/"+public.Slug+"/zip", "anon", strings.NewReader(url.Values{"media_ids": {spec.ID}}.Encode()), formHdr); rec.Code != http.StatusForbidden {
		t.Fatalf("expected ZIP without CSRF token to be rejected, got %d", rec.Code)
	}
	if rec := h.do(http.MethodPost, "/admin/dl/"+roles.Slug+"/zip", "subscriber", strings.NewReader(url.Values{"_csrf": {csrf}}.Encode()), formHdr); rec.Code == http.StatusOK {
		t.Fatalf("expected ZIP to be refused for libraries without AllowBulkZip")
	}
	if got := v9ZipEntryName("../../etc/passwd", map[string]int{}); got != "passwd" {
		t.Fatalf("expected Zip-Slip-safe entry name, got %q", got)
	}
	used := map[string]int{}
	if a, b := v9ZipEntryName("report.pdf", used), v9ZipEntryName("REPORT.pdf", used); a == b || b != "REPORT (2).pdf" {
		t.Fatalf("expected deduplicated ZIP names, got %q %q", a, b)
	}

	// Built-in "document_library" content block.
	post, err := p.SaveContent(ctx, h.admin, "post", "", ContentInput{
		Title: "Press resources", Status: StatusPublished,
		Blocks: []ContentBlock{{Type: "document_library", Attrs: map[string]string{"library_slug": public.Slug}}},
	})
	if err != nil {
		t.Fatalf("SaveContent(document_library block): %v", err)
	}
	if !strings.Contains(post.RenderedHTML, "rg-doclib-block") || !strings.Contains(post.RenderedHTML, "/admin/dl/"+public.Slug) || !strings.Contains(post.RenderedHTML, "/admin/dl/file/"+spec.ID) {
		t.Fatalf("expected rendered document library block, got %s", post.RenderedHTML)
	}
	assertCSPClean(t, "document_library block", post.RenderedHTML)
}

func TestV9AdminScreensSDSPAAndStrictCSP(t *testing.T) {
	h := newV9Harness(t)
	ctx := context.Background()
	p := h.panel

	s3Prof := h.s3.Profile("", "Cloud S3 Offload + CDN")
	s3Prof.CDNBaseURL = "https://cdn.rawgo.test"
	s3Prof.MaxBytesQuota = 10 << 20
	s3Saved, _ := p.SaveStorageProfile(ctx, h.admin, s3Prof)
	enc := h.s3.Profile("", "Encrypted Legal Vault")
	enc.Encrypted = true
	_, _ = p.SaveStorageProfile(ctx, h.admin, enc)
	_, _ = p.SaveStorageProfile(ctx, h.admin, StorageProfile{Name: "Tiered CAS", Driver: StorageDriverCAS, Topology: StorageTopologyTieredOffload, MaxFilesQuota: 100})
	_, _ = p.SaveStorageRoutingRule(ctx, h.admin, StorageRoutingRule{Name: "Documents to S3", MIMEGroup: "document", TargetProfileID: s3Saved.ID})
	folder, _ := p.SaveMediaFolder(ctx, h.admin, MediaFolder{Name: "Brand Assets"})
	img := h.upload("hero.png", v9PNG(t, 6, 6, color.RGBA{B: 255, A: 255}), map[string]string{"folder_id": folder.ID})
	doc := h.upload("guide.txt", []byte("Brand guide"), nil)
	lib, _ := p.SaveDocumentLibrary(ctx, h.admin, DocumentLibrary{Title: "Public Press Kit", FolderID: folder.ID, AllowBulkZip: true})

	screens := []struct {
		path  string
		hooks []string
	}{
		{"/admin/settings-storage", []string{"rg-storage-layout", "rg-storage-grid", `rg-storage-badge is-s3`, `rg-storage-badge is-encrypted`, `rg-storage-badge is-cas`, `rg-storage-badge is-tiered`, `rg-storage-badge is-local`, `<progress class="rg-quota-progress"`, "data-storage-probe-btn", `data-probe-endpoint="/admin/api/storage/profiles/` + s3Saved.ID + `/probe"`, `data-storage-probe-result="` + s3Saved.ID + `"`, "Test Connection (SigV4 Probe)", "nav-tab-wrapper", "Documents to S3", "wp-list-table widefat fixed striped"}},
		{"/admin/settings-storage?tab=routing", []string{"Add Routing Rule", "rg-storage-rules"}},
		{"/admin/settings-storage?tab=maintenance", []string{"data-storage-job-form", `action="/admin/api/storage/jobs"`, "data-storage-job-status", "rg-storage-usage"}},
		{"/admin/settings-storage?tab=profiles&edit=new", []string{"rg-storage-profile-form", `name="secret_key"`}},
		{"/admin/media-folders", []string{"rg-media-workspace", "rg-folder-tree-pane", "rg-media-main-pane", "rg-folder-node", `data-folder-id="` + folder.ID + `"`, `data-folder-dropzone="` + folder.ID + `"`, `data-folder-dropzone=""`, `data-draggable-media-id="` + img.ID + `"`, `draggable="true"`, "/admin/api/media-folders/move", "subsubsub", "tablenav"}},
		{"/admin/media-folders?item=" + img.ID, []string{"rg-focal-picker", "data-focal-picker", `name="focal_x"`, `name="focal_y"`, "data-focal-svg", `<circle cx="50.0" cy="50.0" r="4"/>`, "rg-version-list", "data-signed-link-form", "data-signed-link-output", "data-copy-signed-link", "Upload New Version"}},
		{"/admin/document-libraries", []string{"Document Libraries", "wp-list-table widefat fixed striped", "/admin/dl/" + lib.Slug, "rg-doclib-form"}},
		{"/admin/document-libraries?view=" + lib.ID, []string{"rg-doclib-table", "data-doclib-select-all", "data-doclib-item-check", "data-doclib-search", "data-signed-link-form"}},
		{"/admin/media?item=" + img.ID, []string{"rg-storage-badge", "/admin/media-folders?item=" + img.ID}},
	}
	for _, sc := range screens {
		rec := h.do(http.MethodGet, sc.path, "", nil, nil)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d", sc.path, rec.Code)
		}
		for _, hook := range sc.hooks {
			if !strings.Contains(body, hook) {
				t.Fatalf("GET %s: missing %q", sc.path, hook)
			}
		}
		if !strings.Contains(body, `class="wrap"`) || !strings.Contains(body, "postbox") {
			t.Fatalf("GET %s: expected wp-admin .wrap/.postbox structure", sc.path)
		}
		assertCSPClean(t, sc.path, body)
		for _, nav := range []string{"Folders &amp; Smart Views", "Document Libraries", "Storage &amp; CDN"} {
			if !strings.Contains(body, nav) {
				t.Fatalf("GET %s: sidebar missing %q", sc.path, nav)
			}
		}

		spaReq := httptest.NewRequest(http.MethodGet, sc.path, nil)
		spaReq.Header.Set(AdminSPAHeader, "1")
		spaReq.Header.Set(AdminSPALayoutHeader, "wp-admin")
		spaReq.Header.Set(AdminSPAOutletsHeader, "adminmenu,wpbody-content")
		spaRec := httptest.NewRecorder()
		p.ServeHTTP(spaRec, spaReq)
		spaBody := spaRec.Body.String()
		if spaRec.Code != http.StatusOK || spaRec.Header().Get(AdminSPAPartialHeader) != "1" || !strings.Contains(spaBody, `data-sdspa-outlet="wpbody-content"`) ||
			!strings.Contains(spaBody, `data-sdspa-outlet="adminmenu"`) || len(spaBody) >= len(body) {
			t.Fatalf("SDSPA %s: expected partial outlet extraction (full=%d partial=%d headers=%v)", sc.path, len(body), len(spaBody), spaRec.Header())
		}
		assertCSPClean(t, "SDSPA "+sc.path, spaBody)
	}

	// Progressive JSON + form APIs used by admin.js.
	probe := h.jsonPOST("/admin/api/storage/profiles/"+s3Saved.ID+"/probe", map[string]any{})
	if probe.Code != http.StatusOK || !strings.Contains(probe.Body.String(), `"ok":true`) {
		t.Fatalf("probe API: %d %s", probe.Code, probe.Body.String())
	}
	if strings.Contains(h.do(http.MethodGet, "/admin/api/storage/profiles", "", nil, map[string]string{"Accept": "application/json"}).Body.String(), TestS3SecretKey) {
		t.Fatalf("profiles API leaked secret key material")
	}
	move := h.jsonPOST("/admin/api/media-folders/move", map[string]any{"media_ids": []string{doc.ID}, "folder_id": folder.ID})
	if move.Code != http.StatusOK || !strings.Contains(move.Body.String(), `"moved":1`) {
		t.Fatalf("move API: %d %s", move.Code, move.Body.String())
	}
	jobForm := url.Values{"_csrf": {p.IssueCSRFToken(h.admin)}, "action": {"scrub_sha256"}, "return_to": {"/admin/settings-storage?tab=maintenance"}}
	job := h.do(http.MethodPost, "/admin/api/storage/jobs", "", strings.NewReader(jobForm.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if job.Code != http.StatusSeeOther || !strings.HasPrefix(job.Header().Get("Location"), "/admin/settings-storage?") {
		t.Fatalf("expected no-JS job form to redirect, got %d %q", job.Code, job.Header().Get("Location"))
	}
	jobJSON := h.jsonPOST("/admin/api/storage/jobs", map[string]any{"action": "scrub_sha256"})
	if jobJSON.Code != http.StatusOK || !strings.Contains(jobJSON.Body.String(), `"action":"scrub_sha256"`) {
		t.Fatalf("job API: %d %s", jobJSON.Code, jobJSON.Body.String())
	}
	details := url.Values{"_csrf": {p.IssueCSRFToken(h.admin)}, "focal_x": {"20"}, "focal_y": {"75.5"}, "visibility": {"public"}, "tags": {"hero, brand"}, "folder_id": {folder.ID}, "return_to": {"/admin/media-folders?item=" + img.ID}}
	detRec := h.do(http.MethodPost, "/admin/media-folders/item/"+img.ID+"/details", "", strings.NewReader(details.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if detRec.Code != http.StatusSeeOther {
		t.Fatalf("details form: %d %s", detRec.Code, detRec.Body.String())
	}
	if m, _ := p.GetMediaItem(ctx, "t_v9", img.ID); m.FocalX != 20 || m.FocalY != 75.5 {
		t.Fatalf("expected focal point saved via urlencoded form, got %v,%v", m.FocalX, m.FocalY)
	}
	if after := h.do(http.MethodGet, "/admin/media-folders?item="+img.ID, "", nil, nil).Body.String(); !strings.Contains(after, `<circle cx="20.0" cy="75.5" r="4"/>`) {
		t.Fatalf("expected SVG reticle to reflect saved focal point")
	}
	folderForm := url.Values{"_csrf": {p.IssueCSRFToken(h.admin)}, "name": {"Legal & Architecture"}, "parent_id": {folder.ID}, "color": {"#d63638"}}
	if rec := h.do(http.MethodPost, "/admin/media-folders", "", strings.NewReader(folderForm.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); rec.Code != http.StatusSeeOther {
		t.Fatalf("folder form: %d %s", rec.Code, rec.Body.String())
	}
	profileForm := url.Values{"_csrf": {p.IssueCSRFToken(h.admin)}, "name": {"Local Primary"}, "driver": {"local"}, "topology": {"local"}, "max_bytes_quota_mib": {"5"}}
	if rec := h.do(http.MethodPost, "/admin/settings-storage/profiles", "", strings.NewReader(profileForm.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Fatalf("profile form: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Authorization: subscribers cannot reach storage settings or folder APIs.
	if rec := h.do(http.MethodGet, "/admin/settings-storage", "subscriber", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for subscriber on storage settings, got %d", rec.Code)
	}
	subMove, _ := json.Marshal(map[string]any{"media_ids": []string{img.ID}, "folder_id": ""})
	subReq := h.do(http.MethodPost, "/admin/api/media-folders/move", "subscriber", bytes.NewReader(subMove), map[string]string{
		"Content-Type": "application/json", "X-CSRF-Token": p.IssueCSRFToken(&Principal{ID: "usr_sub", TenantID: "t_v9", Roles: []string{"subscriber"}}),
	})
	if subReq.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for subscriber folder move, got %d", subReq.Code)
	}
}
