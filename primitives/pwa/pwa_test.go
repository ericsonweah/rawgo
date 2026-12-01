package pwa

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

func TestManifestValidationAndSubpaths(t *testing.T) {
	// 1. Valid subpath manifest normalization and audit
	m, err := NormalizeAndDefaultManifest(Manifest{
		Name:        "RawGo Field Inspector",
		ShortName:   "Inspector",
		Description: "Offline-capable field inspection application",
		Scope:       "/ops/inspector/",
		StartURL:    "/ops/inspector/dashboard?source=pwa",
		Display:     DisplayStandalone,
		ThemeColor:  "#0f172a",
		Shortcuts: []ShortcutItem{
			{
				Name: "New Inspection",
				URL:  "/ops/inspector/new",
			},
		},
		ProtocolHandlers: []ProtocolHandler{
			{
				Protocol: "web+rawgoinspect",
				URL:      "/ops/inspector/open?uri=%s",
			},
		},
	}, "/ops/inspector/", "/_pwa")
	if err != nil {
		t.Fatalf("expected valid subpath manifest, got error: %v", err)
	}
	if m.Scope != "/ops/inspector/" {
		t.Fatalf("unexpected normalized scope: %q", m.Scope)
	}
	if len(m.Icons) < 3 {
		t.Fatalf("expected default icons to be populated, got %d", len(m.Icons))
	}
	if !strings.HasPrefix(m.Icons[0].Src, "/ops/inspector/_pwa/icons/") {
		t.Fatalf("expected subpath-prefixed icon src, got %q", m.Icons[0].Src)
	}

	audit := AuditInstallability(m)
	if !audit.Valid || !audit.HasRequiredDisplay || !audit.Has192Icon || !audit.Has512Icon || !audit.HasMaskableIcon {
		t.Fatalf("expected manifest to pass installability audit: %+v", audit)
	}

	// 2. Reject start_url outside scope
	_, err = NormalizeAndDefaultManifest(Manifest{
		Name:     "Bad Scope App",
		Scope:    "/ops/inspector/",
		StartURL: "/other-app/home",
	}, "/ops/inspector/", "/_pwa")
	if err == nil {
		t.Fatal("expected error when start_url is outside scope")
	}

	// 3. Reject cross-origin URLs, protocol-relative URLs, and path traversal
	badURLs := []string{
		"https://evil.example.com/start",
		"//evil.example.com/start",
		"/ops/../admin",
		"javascript:alert(1)",
	}
	for _, bad := range badURLs {
		_, err := NormalizeAndDefaultManifest(Manifest{
			Name:     "Unsafe URL App",
			Scope:    "/",
			StartURL: bad,
		}, "/", "/_pwa")
		if err == nil {
			t.Fatalf("expected unsafe start_url %q to be rejected", bad)
		}
	}

	// 4. Reject unsafe protocol handler schemes
	_, err = NormalizeAndDefaultManifest(Manifest{
		Name:     "Unsafe Protocol App",
		Scope:    "/",
		StartURL: "/",
		ProtocolHandlers: []ProtocolHandler{
			{Protocol: "javascript", URL: "/handle?u=%s"},
		},
	}, "/", "/_pwa")
	if err == nil {
		t.Fatal("expected non-web+ unsafe protocol scheme to be rejected")
	}
}

func TestDeterministicIconGeneration(t *testing.T) {
	for _, size := range []int{192, 512} {
		for _, maskable := range []bool{false, true} {
			rawPNG, err := GenerateDefaultIconPNG(size, "#0f172a", "#2563eb", maskable)
			if err != nil {
				t.Fatalf("GenerateDefaultIconPNG(%d, maskable=%v) error: %v", size, maskable, err)
			}
			img, err := png.Decode(bytes.NewReader(rawPNG))
			if err != nil {
				t.Fatalf("png.Decode(%d) failed: %v", size, err)
			}
			bounds := img.Bounds()
			if bounds.Dx() != size || bounds.Dy() != size {
				t.Fatalf("expected %dx%d PNG, got %dx%d", size, size, bounds.Dx(), bounds.Dy())
			}
		}
	}

	svg := GenerateDefaultIconSVG("RG", "#0f172a", "#2563eb")
	if !bytes.Contains(svg, []byte("<svg")) || !bytes.Contains(svg, []byte("RG")) {
		t.Fatalf("unexpected SVG output: %s", string(svg))
	}
}

func TestCachePolicyAndSensitiveExclusions(t *testing.T) {
	exclusions := DefaultSensitiveExclusions()
	_, err := ValidatePrecacheEntries([]PrecacheEntry{
		{URL: "/"},
		{URL: "/login"},
	}, exclusions...)
	if err == nil {
		t.Fatal("expected precaching sensitive route /login to be rejected")
	}

	_, err = ValidateAndNormalizeCacheRules([]CacheRule{
		{
			Name:          "outside-scope-rule",
			PathPrefix:    "/other-tenant/",
			ResourceClass: ResourceDocument,
			Strategy:      StrategyNetworkFirst,
		},
	}, "/app/")
	if err == nil {
		t.Fatal("expected cache rule outside scope /app/ to be rejected")
	}
}

func TestEngineLifecycleManifestSWAndRecovery(t *testing.T) {
	eng, err := NewEngine(Config{
		Namespace:  "field-ops",
		AppVersion: "v1.2.0",
		Endpoint:   "/_pwa",
		Manifest: Manifest{
			Name:        "Field Operations",
			ShortName:   "FieldOps",
			Description: "Resilient field inspection suite",
			Scope:       "/",
			StartURL:    "/",
		},
		ServiceWorker: ServiceWorkerConfig{
			Enabled:          true,
			ActivationPolicy: ActivationPrompt,
			Precache: []PrecacheEntry{
				{URL: "/", Revision: "v1.2.0", ExpectedType: "text/html"},
			},
		},
		Outbox: OutboxConfig{
			Enabled: true,
			Operations: []OutboxOperationSpec{
				{
					Name:        "inspection.submit",
					Method:      "POST",
					PathPrefix:  "/api/inspections",
					RequireAuth: true,
				},
			},
		},
		Push: PushConfig{
			Enabled:      true,
			VAPIDSubject: "mailto:ops@rawgo.local",
		},
		ExtractPrincipal: func(r *http.Request) string {
			return r.Header.Get("X-Test-User")
		},
		ExtractCSRFToken: func(r *http.Request) string {
			return "csrf_tok_123"
		},
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	defer func() { _ = eng.Shutdown(context.Background()) }()

	// 1. Verify Manifest endpoint + ETag caching
	req := httptest.NewRequest(http.MethodGet, "/_pwa/manifest.webmanifest", nil)
	rec := httptest.NewRecorder()
	eng.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Fatalf("unexpected manifest Content-Type: %q", ct)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag on manifest response")
	}

	req304 := httptest.NewRequest(http.MethodGet, "/_pwa/manifest.webmanifest", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	eng.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec304.Code)
	}

	// 2. Verify Service Worker script headers and content
	swReq := httptest.NewRequest(http.MethodGet, "/_pwa/sw.js", nil)
	swRec := httptest.NewRecorder()
	eng.ServeHTTP(swRec, swReq)
	if swRec.Code != http.StatusOK {
		t.Fatalf("sw.js status = %d", swRec.Code)
	}
	if cc := swRec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") || !strings.Contains(cc, "no-cache") {
		t.Fatalf("sw.js must forbid HTTP caching, got Cache-Control: %q", cc)
	}
	if swa := swRec.Header().Get("Service-Worker-Allowed"); swa != "/" {
		t.Fatalf("expected Service-Worker-Allowed: /, got %q", swa)
	}
	swBody := swRec.Body.String()
	for _, expectedSnippet := range []string{
		"rawgo-pwa-worker:true",
		"X-RawGo-SPA-Layout",
		"X-RawGo-SPA-Outlets",
		"offline_partial",
		"/outbox/status?ids=",
	} {
		if !strings.Contains(swBody, expectedSnippet) {
			t.Fatalf("expected sw.js to contain %q", expectedSnippet)
		}
	}

	// 3. Verify Client JS & CSS contain Modern Web Guidance patterns & SW conflict protection
	cjsReq := httptest.NewRequest(http.MethodGet, "/_pwa/client.js", nil)
	cjsRec := httptest.NewRecorder()
	eng.ServeHTTP(cjsRec, cjsReq)
	cjsBody := cjsRec.Body.String()
	for _, snippet := range []string{
		"sw_conflict_detected",
		"hasDirtyForms",
		"popover",
		"showModal",
		"returnValue = ''",
	} {
		if !strings.Contains(cjsBody, snippet) {
			t.Fatalf("expected client.js to contain %q", snippet)
		}
	}

	cssReq := httptest.NewRequest(http.MethodGet, "/_pwa/client.css", nil)
	cssRec := httptest.NewRecorder()
	eng.ServeHTTP(cssRec, cssReq)
	cssBody := cssRec.Body.String()
	for _, snippet := range []string{
		`:is(:popover-open, .\:popover-open)`,
		`overscroll-behavior: contain`,
		`:focus-visible`,
		`min-block-size: 24px`,
	} {
		if !strings.Contains(cssBody, snippet) {
			t.Fatalf("expected client.css to contain %q", snippet)
		}
	}

	// 4. Verify KillSwitch recovery worker mode & /recover Clear-Site-Data endpoint
	eng.SetKillSwitch(true)
	if !eng.IsKillSwitchActive() {
		t.Fatal("expected KillSwitch to be active")
	}
	swKillRec := httptest.NewRecorder()
	eng.ServeHTTP(swKillRec, httptest.NewRequest(http.MethodGet, "/_pwa/sw.js", nil))
	if !strings.Contains(swKillRec.Body.String(), "mode:recovery") || !strings.Contains(swKillRec.Body.String(), "self.registration.unregister()") {
		t.Fatalf("expected recovery worker when KillSwitch is active, got: %s", swKillRec.Body.String())
	}
	eng.SetKillSwitch(false)

	recoverReq := httptest.NewRequest(http.MethodPost, "/_pwa/recover?clear_site_data=1", nil)
	recoverReq.Header.Set("Sec-Fetch-Site", "same-origin")
	recoverRec := httptest.NewRecorder()
	eng.ServeHTTP(recoverRec, recoverReq)
	if recoverRec.Code != http.StatusOK {
		t.Fatalf("recover status = %d", recoverRec.Code)
	}
	if csd := recoverRec.Header().Get("Clear-Site-Data"); !strings.Contains(csd, `"cache"`) {
		t.Fatalf("expected Clear-Site-Data header, got %q", csd)
	}

	// 5. Verify io/fs.FS export passes standard library fstest.TestFS
	exportedFS, err := eng.FS()
	if err != nil {
		t.Fatalf("eng.FS() error: %v", err)
	}
	if err := fstest.TestFS(exportedFS,
		"manifest.webmanifest",
		"sw.js",
		"recovery-sw.js",
		"client.js",
		"client.css",
		"offline.html",
		"icons/icon-192.png",
		"icons/icon-512.png",
		"icons/icon-maskable-512.png",
		"icons/icon.svg",
	); err != nil {
		t.Fatalf("fstest.TestFS failed: %v", err)
	}
	if _, err := fs.ReadFile(exportedFS, "manifest.webmanifest"); err != nil {
		t.Fatalf("fs.ReadFile failed: %v", err)
	}
}

func TestOutboxDeduplicationReconciliationAndConflict(t *testing.T) {
	tmpDir := t.TempDir()
	var executions atomic.Int32
	var currentVersion atomic.Int32
	currentVersion.Store(1)

	eng, err := NewEngine(Config{
		Namespace:  "outbox-test",
		AppVersion: "v1.0.0",
		Endpoint:   "/_pwa",
		Manifest: Manifest{
			Name: "Outbox Test App",
		},
		Outbox: OutboxConfig{
			Enabled:     true,
			StoragePath: filepath.Join(tmpDir, "receipts.json"),
			Operations: []OutboxOperationSpec{
				{
					Name:           "note.save",
					Method:         http.MethodPost,
					PathPrefix:     "/api/notes",
					RequireAuth:    true,
					ConflictPolicy: ConflictManual,
				},
			},
		},
		ExtractPrincipal: func(r *http.Request) string {
			return r.Header.Get("X-User")
		},
	})
	if err != nil {
		t.Fatalf("NewEngine error: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/notes", func(w http.ResponseWriter, r *http.Request) {
		baseVer := r.Header.Get(HeaderBaseVersion)
		force := r.Header.Get(HeaderOutboxForce) == "true"
		serverVer := "v2"
		if baseVer != "" && baseVer != serverVer && !force {
			WriteConflict(w, ConflictDetail{
				OperationID:       ExtractOperationID(r),
				EntityID:          "note-42",
				ClientBaseVersion: baseVer,
				ServerVersion:     serverVer,
				ServerRecord:      map[string]any{"title": "Server Edited Title", "version": serverVer},
				Message:           "Note was modified by another inspector",
			})
			return
		}
		count := executions.Add(1)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("ETag", `"v3"`)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":         "note-42",
			"executions": count,
			"version":    "v3",
		})
	})

	handler := eng.Wrap(mux)

	// 1. First execution of op_abc123 by inspector-1
	payload := `{"title":"Transformer Bay 7 Check","notes":"All nominal"}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/notes", strings.NewReader(payload))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-User", "inspector-1")
	req1.Header.Set(HeaderOutboxID, "op_abc123")
	req1.Header.Set(HeaderOutboxOperation, "note.save")
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec1.Code, rec1.Body.String())
	}
	if executions.Load() != 1 {
		t.Fatalf("expected 1 execution, got %d", executions.Load())
	}

	// 2. Duplicate replay of op_abc123 with identical payload -> must replay receipt without re-running handler
	req2 := httptest.NewRequest(http.MethodPost, "/api/notes", strings.NewReader(payload))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-User", "inspector-1")
	req2.Header.Set(HeaderOutboxID, "op_abc123")
	req2.Header.Set(HeaderOutboxOperation, "note.save")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("expected replayed 201 Created, got %d", rec2.Code)
	}
	if rec2.Header().Get(HeaderOutboxReplayed) != "1" {
		t.Fatal("expected X-RawGo-Outbox-Replayed: 1 header on deduplicated replay")
	}
	if executions.Load() != 1 {
		t.Fatalf("handler must NOT execute a second time on duplicate outbox replay; executions=%d", executions.Load())
	}

	// 3. Reusing op_abc123 with a DIFFERENT payload must fail with 422 Unprocessable Entity
	reqMismatch := httptest.NewRequest(http.MethodPost, "/api/notes", strings.NewReader(`{"title":"Tampered"}`))
	reqMismatch.Header.Set("Content-Type", "application/json")
	reqMismatch.Header.Set("X-User", "inspector-1")
	reqMismatch.Header.Set(HeaderOutboxID, "op_abc123")
	reqMismatch.Header.Set(HeaderOutboxOperation, "note.save")
	recMismatch := httptest.NewRecorder()
	handler.ServeHTTP(recMismatch, reqMismatch)
	if recMismatch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on payload mismatch, got %d", recMismatch.Code)
	}

	// 4. Uncertain-outcome status reconciliation endpoint (`GET /_pwa/outbox/status`)
	statusReq := httptest.NewRequest(http.MethodGet, "/_pwa/outbox/status?ids=op_abc123,op_unknown", nil)
	statusReq.Header.Set("X-User", "inspector-1")
	statusRec := httptest.NewRecorder()
	handler.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status check code = %d", statusRec.Code)
	}
	var statusBody struct {
		PrincipalScoped bool `json:"principal_scoped"`
		Operations      map[string]struct {
			Known      bool   `json:"known"`
			Status     string `json:"status"`
			StatusCode int    `json:"status_code"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("unmarshal status check: %v", err)
	}
	if !statusBody.Operations["op_abc123"].Known || statusBody.Operations["op_abc123"].Status != "confirmed" {
		t.Fatalf("expected op_abc123 to be known and confirmed: %+v", statusBody.Operations["op_abc123"])
	}
	if statusBody.Operations["op_unknown"].Known {
		t.Fatalf("expected op_unknown to be unknown")
	}

	// Verify another user cannot see inspector-1's receipt
	otherUserReq := httptest.NewRequest(http.MethodGet, "/_pwa/outbox/status?ids=op_abc123", nil)
	otherUserReq.Header.Set("X-User", "inspector-2")
	otherUserRec := httptest.NewRecorder()
	handler.ServeHTTP(otherUserRec, otherUserReq)
	var otherBody struct {
		Operations map[string]struct {
			Known bool `json:"known"`
		} `json:"operations"`
	}
	_ = json.Unmarshal(otherUserRec.Body.Bytes(), &otherBody)
	if otherBody.Operations["op_abc123"].Known {
		t.Fatal("principal isolation violated: inspector-2 saw inspector-1's outbox receipt")
	}

	// 5. Reject payload containing forbidden credential fields
	credReq := httptest.NewRequest(http.MethodPost, "/api/notes", strings.NewReader(`{"title":"Note","password":"secret"}`))
	credReq.Header.Set("Content-Type", "application/json")
	credReq.Header.Set("X-User", "inspector-1")
	credReq.Header.Set(HeaderOutboxID, "op_cred_attempt")
	credReq.Header.Set(HeaderOutboxOperation, "note.save")
	credRec := httptest.NewRecorder()
	handler.ServeHTTP(credRec, credReq)
	if credRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request when offline payload contains password field, got %d", credRec.Code)
	}

	// 6. Optimistic concurrency conflict (409) & force resolution
	conflictReq := httptest.NewRequest(http.MethodPost, "/api/notes", strings.NewReader(`{"title":"Stale Edit"}`))
	conflictReq.Header.Set("Content-Type", "application/json")
	conflictReq.Header.Set("X-User", "inspector-1")
	conflictReq.Header.Set(HeaderOutboxID, "op_conflict_1")
	conflictReq.Header.Set(HeaderOutboxOperation, "note.save")
	conflictReq.Header.Set(HeaderBaseVersion, "v1")
	conflictRec := httptest.NewRecorder()
	handler.ServeHTTP(conflictRec, conflictReq)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict, got %d", conflictRec.Code)
	}

	// Resolve conflict with X-RawGo-Outbox-Force: true
	forceReq := httptest.NewRequest(http.MethodPost, "/api/notes", strings.NewReader(`{"title":"Resolved Edit"}`))
	forceReq.Header.Set("Content-Type", "application/json")
	forceReq.Header.Set("X-User", "inspector-1")
	forceReq.Header.Set(HeaderOutboxID, "op_conflict_1")
	forceReq.Header.Set(HeaderOutboxOperation, "note.save")
	forceReq.Header.Set(HeaderBaseVersion, "v1")
	forceReq.Header.Set(HeaderOutboxForce, "true")
	forceRec := httptest.NewRecorder()
	handler.ServeHTTP(forceRec, forceReq)
	if forceRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created on forced conflict resolution, got %d", forceRec.Code)
	}

	stats := eng.Stats()
	if stats.OutboxDeduplicatedHits != 1 || stats.OutboxConfirmedTotal != 2 || stats.OutboxConflictsTotal != 1 {
		t.Fatalf("unexpected outbox stats: %+v", stats)
	}
}

func TestVAPIDAndRFC8291WebPushEncryptionAndDelivery(t *testing.T) {
	// 1. Generate VAPID keys & verify RFC 8292 ES256 token signing
	vapidKeys, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatalf("GenerateVAPIDKeys error: %v", err)
	}
	if vapidKeys.Redacted().PrivateKey != "[REDACTED]" {
		t.Fatal("expected Redacted() to mask PrivateKey")
	}

	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	authHeader, _, err := BuildVAPIDAuthorizationHeader(
		"https://fcm.googleapis.com/fcm/send/abc",
		"mailto:security@rawgo.local",
		vapidKeys,
		now,
		6*time.Hour,
	)
	if err != nil {
		t.Fatalf("BuildVAPIDAuthorizationHeader error: %v", err)
	}
	if !strings.HasPrefix(authHeader, "vapid t=") || !strings.Contains(authHeader, ", k="+vapidKeys.PublicKey) {
		t.Fatalf("unexpected VAPID Authorization header format: %q", authHeader)
	}
	claims, err := VerifyVAPIDToken(authHeader, "https://fcm.googleapis.com", now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("VerifyVAPIDToken failed: %v", err)
	}
	if claims["sub"] != "mailto:security@rawgo.local" {
		t.Fatalf("unexpected VAPID sub claim: %v", claims["sub"])
	}

	// 2. RFC 8291 + RFC 8188 aes128gcm Encryption & Decryption round-trip
	subscriberPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate subscriber key: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, authSecret); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	subKeys := PushSubscriptionKeys{
		P256dh: encodeBase64URL(subscriberPriv.PublicKey().Bytes()),
		Auth:   encodeBase64URL(authSecret),
	}

	plaintext := []byte(`{"title":"Grid Alert","body":"Substation 4 switched to battery backup","url":"/alerts/4"}`)
	ciphertext, err := EncryptWebPushPayload(plaintext, subKeys)
	if err != nil {
		t.Fatalf("EncryptWebPushPayload error: %v", err)
	}
	if len(ciphertext) <= aes128gcmHeaderSize {
		t.Fatalf("ciphertext too short: %d", len(ciphertext))
	}

	decrypted, err := DecryptWebPushPayload(ciphertext, subscriberPriv.Bytes(), authSecret)
	if err != nil {
		t.Fatalf("DecryptWebPushPayload error: %v", err)
	}
	if !bytes.Equal(decrypted, plaintext) {
		t.Fatalf("decrypted payload mismatch: got %q, want %q", string(decrypted), string(plaintext))
	}

	// 3. SSRF endpoint validation checks
	if _, err := ValidatePushEndpoint("http://push.example.com/send/1", nil, false); err == nil {
		t.Fatal("expected non-HTTPS push endpoint to be rejected")
	}
	if _, err := ValidatePushEndpoint("https://127.0.0.1/send/1", nil, false); err == nil {
		t.Fatal("expected loopback IP push endpoint to be rejected when AllowLoopbackPushTest=false")
	}
	if _, err := ValidatePushEndpoint("https://169.254.169.254/latest/meta-data", nil, false); err == nil {
		t.Fatal("expected link-local metadata IP push endpoint to be rejected")
	}

	// 4. End-to-end PushManager delivery & 410 Gone auto-pruning using local TLS push server
	var pushServerStatus atomic.Int32
	pushServerStatus.Store(http.StatusCreated)
	var receivedEncoding string
	var receivedAuth string
	var receivedCiphertext []byte

	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedEncoding = r.Header.Get("Content-Encoding")
		receivedAuth = r.Header.Get("Authorization")
		receivedCiphertext, _ = io.ReadAll(r.Body)
		code := int(pushServerStatus.Load())
		if code == http.StatusCreated {
			w.Header().Set("Location", "https://push.local/m/1")
		}
		w.WriteHeader(code)
	}))
	ts.StartTLS()
	defer ts.Close()

	eng, err := NewEngine(Config{
		Namespace:  "push-test",
		AppVersion: "v1.0.0",
		Endpoint:   "/_pwa",
		Manifest:   Manifest{Name: "Push Test App"},
		Push: PushConfig{
			Enabled:               true,
			VAPIDSubject:          "mailto:alerts@rawgo.local",
			VAPIDKeys:             vapidKeys,
			AllowLoopbackPushTest: true,
		},
		ExtractPrincipal: func(r *http.Request) string {
			return r.Header.Get("X-User")
		},
	})
	if err != nil {
		t.Fatalf("NewEngine push error: %v", err)
	}

	// Trust the httptest TLS certificate on the PushManager's transport while preserving SSRF dial control
	eng.Push.client.Transport = &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext:     (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
	}

	// Subscribe via HTTP endpoint
	subPayload, _ := json.Marshal(PushSubscription{
		Endpoint: ts.URL + "/wpush/v1/sub-token-99",
		Keys:     subKeys,
	})
	subReq := httptest.NewRequest(http.MethodPost, "/_pwa/push/subscribe", bytes.NewReader(subPayload))
	subReq.Header.Set("Content-Type", "application/json")
	subReq.Header.Set("Sec-Fetch-Site", "same-origin")
	subReq.Header.Set("X-User", "operator-7")
	subRec := httptest.NewRecorder()
	eng.ServeHTTP(subRec, subReq)
	if subRec.Code != http.StatusCreated {
		t.Fatalf("subscribe status = %d: %s", subRec.Code, subRec.Body.String())
	}
	if eng.Push.TotalSubscriptions() != 1 {
		t.Fatalf("expected 1 active subscription, got %d", eng.Push.TotalSubscriptions())
	}

	// Deliver notification to principal
	results, err := eng.Push.SendToPrincipal(context.Background(), "operator-7", PushMessage{
		Title:      "Inspection Synced",
		Body:       "Report #88 confirmed",
		URL:        "/reports/88",
		TTLSeconds: 1800,
		Urgency:    UrgencyHigh,
		Topic:      "report-88",
	})
	if err != nil {
		t.Fatalf("SendToPrincipal error: %v", err)
	}
	if len(results) != 1 || !results[0].AcceptedByPushService || results[0].StatusCode != http.StatusCreated {
		t.Fatalf("unexpected PushResult: %+v", results)
	}
	if receivedEncoding != "aes128gcm" || !strings.HasPrefix(receivedAuth, "vapid t=") {
		t.Fatalf("unexpected push headers: encoding=%q auth=%q", receivedEncoding, receivedAuth)
	}
	decMsg, err := DecryptWebPushPayload(receivedCiphertext, subscriberPriv.Bytes(), authSecret)
	if err != nil {
		t.Fatalf("decrypt delivered push payload: %v", err)
	}
	if !strings.Contains(string(decMsg), "Inspection Synced") {
		t.Fatalf("unexpected decrypted push message: %s", string(decMsg))
	}

	// Simulate expired subscription (HTTP 410 Gone) and verify automatic cleanup
	pushServerStatus.Store(http.StatusGone)
	subs := eng.Push.SubscriptionsForPrincipal("operator-7")
	resGone, err := eng.Push.SendToSubscription(context.Background(), subs[0], PushMessage{
		Title: "Follow-up",
		Body:  "Should prune expired subscription",
	})
	if !errors.Is(err, ErrPushSubscriptionGone) || !resGone.SubscriptionExpired {
		t.Fatalf("expected ErrPushSubscriptionGone, got err=%v res=%+v", err, resGone)
	}
	if eng.Push.TotalSubscriptions() != 0 {
		t.Fatalf("expected expired subscription to be automatically removed, remaining=%d", eng.Push.TotalSubscriptions())
	}
}

func TestPWAWrapHeaderSliceIsolationAndCRLFSanitization(t *testing.T) {
	eng, err := NewEngine(Config{
		Namespace:  "hdr-iso",
		AppVersion: "v2.0.0\r\nX-Injected: 1",
		Endpoint:   "/_pwa",
		Manifest:   Manifest{Name: "PWA Isolation"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mutating := eng.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if strings.ContainsAny(w.Header().Get("X-Rawgo-Pwa-Version"), "\r\n") {
			t.Errorf("unsanitized CRLF in X-Rawgo-Pwa-Version: %q", w.Header().Get("X-Rawgo-Pwa-Version"))
		}
		w.Header()["X-Rawgo-Pwa-Version"][0] = "poisoned-ver"
		w.Header()["X-Rawgo-Pwa-Epoch"][0] = "poisoned-epoch"
		w.WriteHeader(http.StatusOK)
	}))
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 80; i++ {
				rec := httptest.NewRecorder()
				mutating.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
			}
		}()
	}
	wg.Wait()

	clean := eng.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	clean.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if got := rec.Header().Get("X-Rawgo-Pwa-Epoch"); got != "guest" {
		t.Fatalf("PWA guest epoch slice was poisoned: got %q", got)
	}
	if got := rec.Header().Get("X-Rawgo-Pwa-Version"); got == "poisoned-ver" || strings.ContainsAny(got, "\r\n") {
		t.Fatalf("PWA version slice was poisoned or unsanitized: got %q", got)
	}
}
