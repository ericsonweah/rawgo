package rawhttp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIdempotencyMiddlewareAndCrashSafeWALStore(t *testing.T) {
	walPath := filepath.Join(t.TempDir(), "idem.wal")
	walStore, err := OpenWALIdempotencyStore(walPath, WALIdempotencyConfig{
		MaxEntries:     1024,
		SyncEveryWrite: true,
	})
	if err != nil {
		t.Fatalf("OpenWALIdempotencyStore: %v", err)
	}

	var executions atomic.Int32
	failNext := atomic.Bool{}
	blockCh := make(chan struct{})
	close(blockCh) // initially unblocked

	mw := IdempotencyMiddleware(IdempotencyConfig{
		Store:      walStore,
		TTL:        time.Hour,
		RequireKey: true,
	})

	var currentBlock atomic.Pointer[chan struct{}]
	currentBlock.Store(&blockCh)

	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if chPtr := currentBlock.Load(); chPtr != nil {
			<-*chPtr
		}
		if failNext.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"upstream_down"}`))
			return
		}
		n := executions.Add(1)
		w.Header().Set("X-Charge-Seq", strconv.Itoa(int(n)))
		_ = JSON(w, http.StatusCreated, map[string]any{"seq": n, "status": "charged"})
	}))

	// 1. Missing Idempotency-Key -> 400 Bad Request
	recMissing := httptest.NewRecorder()
	handler.ServeHTTP(recMissing, httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(`{"amt":100}`)))
	if recMissing.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when Idempotency-Key is missing, got %d", recMissing.Code)
	}

	// 2. Transient 503 must NOT be cached; subsequent retry with same key must execute and succeed
	failNext.Store(true)
	req503 := httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(`{"amt":100}`))
	req503.Header.Set(HeaderIdempotencyKey, "idem-charge-1")
	rec503 := httptest.NewRecorder()
	handler.ServeHTTP(rec503, req503)
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on transient failure, got %d", rec503.Code)
	}

	failNext.Store(false)
	reqOK := httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(`{"amt":100}`))
	reqOK.Header.Set(HeaderIdempotencyKey, "idem-charge-1")
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusCreated || executions.Load() != 1 {
		t.Fatalf("expected 201 Created with executions=1, got code=%d execs=%d", recOK.Code, executions.Load())
	}
	if recOK.Header().Get(HeaderIdempotentReplayed) != "" {
		t.Fatalf("first execution must not set Idempotent-Replayed")
	}

	// 3. Exact replay -> returns cached 201 + X-Charge-Seq + Idempotent-Replayed: true without calling handler
	reqReplay := httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(`{"amt":100}`))
	reqReplay.Header.Set(HeaderIdempotencyKey, "idem-charge-1")
	recReplay := httptest.NewRecorder()
	handler.ServeHTTP(recReplay, reqReplay)
	if recReplay.Code != http.StatusCreated || executions.Load() != 1 {
		t.Fatalf("expected cached 201 replay with executions=1, got code=%d execs=%d", recReplay.Code, executions.Load())
	}
	if recReplay.Header().Get(HeaderIdempotentReplayed) != "true" || recReplay.Header().Get("X-Charge-Seq") != "1" {
		t.Fatalf("missing replay headers: %+v", recReplay.Header())
	}

	// 4. Payload mismatch on same Idempotency-Key -> 422 Unprocessable Entity
	reqMismatch := httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(`{"amt":99999}`))
	reqMismatch.Header.Set(HeaderIdempotencyKey, "idem-charge-1")
	recMismatch := httptest.NewRecorder()
	handler.ServeHTTP(recMismatch, reqMismatch)
	if recMismatch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on payload mismatch, got %d", recMismatch.Code)
	}

	// 5. Concurrent in-flight duplicate -> 409 Conflict
	gate := make(chan struct{})
	startedFirst := make(chan struct{})
	currentBlock.Store(&gate)
	inFlightHandler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(startedFirst)
		<-gate
		_ = JSON(w, http.StatusOK, map[string]bool{"done": true})
	}))

	doneFirst := make(chan struct{})
	go func() {
		defer close(doneFirst)
		r1 := httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(`{"amt":50}`))
		r1.Header.Set(HeaderIdempotencyKey, "idem-inflight-9")
		rr1 := httptest.NewRecorder()
		inFlightHandler.ServeHTTP(rr1, r1)
	}()
	<-startedFirst

	r2 := httptest.NewRequest(http.MethodPost, "/v1/charges", strings.NewReader(`{"amt":50}`))
	r2.Header.Set(HeaderIdempotencyKey, "idem-inflight-9")
	rr2 := httptest.NewRecorder()
	inFlightHandler.ServeHTTP(rr2, r2)
	if rr2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict while first request is in flight, got %d", rr2.Code)
	}
	close(gate)
	<-doneFirst

	// 6. Close WAL, append simulated power-loss torn frame bytes, reopen, and verify recovery!
	if err := walStore.Close(); err != nil {
		t.Fatalf("walStore.Close: %v", err)
	}
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("RID1\x01\x02corrupted_partial_tail"))
	_ = f.Close()

	reopened, err := OpenWALIdempotencyStore(walPath, WALIdempotencyConfig{MaxEntries: 1024})
	if err != nil {
		t.Fatalf("reopen WAL store after torn tail: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	replayedCount, truncatedBytes := reopened.RecoveryStats()
	if replayedCount < 2 || truncatedBytes == 0 {
		t.Fatalf("expected >=2 replayed records and >0 truncated torn bytes, got replayed=%d truncated=%d", replayedCount, truncatedBytes)
	}
}

func TestStandardWebhooksMultiKeyEd25519SSRFAndDLQ(t *testing.T) {
	oldSecret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	newSecret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	signer, err := NewWebhookSigner(oldSecret, newSecret)
	if err != nil {
		t.Fatalf("NewWebhookSigner: %v", err)
	}
	signer.WithEd25519PrivateKey(edPriv)

	// Verifier knowing only newSecret validates dual-signed rotation header
	hmacVerifier, err := NewWebhookVerifier(WebhookVerifierConfig{
		Secrets: []string{newSecret},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verifier knowing only Ed25519 public key validates v1a signature
	edVerifier, err := NewWebhookVerifier(WebhookVerifierConfig{
		Ed25519PublicKeys: []ed25519.PublicKey{edPub},
	})
	if err != nil {
		t.Fatal(err)
	}

	payload := []byte(`{"id":"evt_1","type":"invoice.paid"}`)
	hdr := make(http.Header)
	if err := signer.SignHeaders(hdr, "msg_rot_100", time.Now().UTC(), payload); err != nil {
		t.Fatalf("SignHeaders: %v", err)
	}

	v1Res, err := hmacVerifier.Verify(hdr, payload)
	if err != nil || v1Res.Scheme != "v1" {
		t.Fatalf("expected v1 HMAC rotation verify success, got %+v, err=%v", v1Res, err)
	}
	// Replay of identical webhook-id must fail with ErrWebhookReplay
	if _, err := hmacVerifier.Verify(hdr, payload); !errors.Is(err, ErrWebhookReplay) {
		t.Fatalf("expected ErrWebhookReplay on duplicate webhook-id, got %v", err)
	}

	v1aRes, err := edVerifier.Verify(hdr, payload)
	if err != nil || v1aRes.Scheme != "v1a" {
		t.Fatalf("expected v1a Ed25519 verify success, got %+v, err=%v", v1aRes, err)
	}

	// Verify SSRF IP classifier blocks cloud metadata, RFC 1918, CGNAT, and loopback (when AllowLoopback=false)
	for _, blocked := range []string{"169.254.169.254", "10.0.0.8", "172.16.5.4", "192.168.1.1", "100.64.1.2", "127.0.0.1", "::1"} {
		ip := netip.MustParseAddr(blocked)
		if !IsBlockedSSRFAddr(ip, false) {
			t.Fatalf("expected %s to be blocked by SSRF policy", blocked)
		}
	}
	if IsBlockedSSRFAddr(netip.MustParseAddr("127.0.0.1"), true) {
		t.Fatalf("expected 127.0.0.1 to be permitted when AllowLoopback=true")
	}
	if !IsBlockedSSRFAddr(netip.MustParseAddr("169.254.169.254"), true) {
		t.Fatalf("cloud metadata 169.254.169.254 must STILL be blocked even when AllowLoopback=true")
	}

	// Outbound dispatcher: test SSRF rejection when AllowLoopback=false, then DLQ + Replay when upstream recovers
	strictDisp, err := NewWebhookDispatcher(WebhookDispatcherConfig{
		Signer:        signer,
		AllowLoopback: false,
		MaxAttempts:   2,
	})
	if err != nil {
		t.Fatal(err)
	}
	ssrfRes := strictDisp.Deliver(context.Background(), OutboundWebhook{
		ID:        "msg_ssrf_block",
		TargetURL: "http://169.254.169.254/latest/meta-data/",
		Payload:   payload,
	})
	if ssrfRes.Delivered || ssrfRes.Attempts != 1 || !strings.Contains(ssrfRes.LastError, "blocked by SSRF") {
		t.Fatalf("expected immediate SSRF block without retry, got %+v", ssrfRes)
	}

	// Local receiver server protected by WebhookVerifier.Middleware()
	var healthy atomic.Bool
	var receivedCount atomic.Int32
	receiverVerifier, _ := NewWebhookVerifier(WebhookVerifierConfig{Secrets: []string{newSecret}})
	receiverMux := receiverVerifier.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vw, ok := VerifiedWebhookFromContext(r.Context())
		if !ok || vw.ID == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !healthy.Load() {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		receivedCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	srv := httptest.NewServer(receiverMux)
	defer srv.Close()

	disp, err := NewWebhookDispatcher(WebhookDispatcherConfig{
		Signer:         signer,
		AllowLoopback:  true,
		MaxAttempts:    2,
		InitialBackoff: 5 * time.Millisecond,
		MaxBackoff:     15 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Receiver is unhealthy (503) -> exhausts 2 attempts -> lands in Dead-Letter Queue
	// Note: disable replay lock on receiver for retry test so second attempt with same msg_id isn't 409'd before 503 check
	nonReplayVerifier, _ := NewWebhookVerifier(WebhookVerifierConfig{
		Secrets:           []string{newSecret},
		DisableReplayLock: true,
	})
	srv.Config.Handler = nonReplayVerifier.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		receivedCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))

	failRes := disp.Deliver(context.Background(), OutboundWebhook{
		ID:        "msg_dlq_1",
		TargetURL: srv.URL + "/webhooks",
		EventType: "order.created",
		Payload:   payload,
	})
	if failRes.Delivered || failRes.Attempts != 2 || len(disp.DeadLetters()) != 1 {
		t.Fatalf("expected failed delivery in DLQ after 2 attempts, got res=%+v dlq=%d", failRes, len(disp.DeadLetters()))
	}

	// Receiver recovers -> ReplayDeadLetter succeeds and drains DLQ!
	healthy.Store(true)
	replayRes, err := disp.ReplayDeadLetter(context.Background(), "msg_dlq_1")
	if err != nil || !replayRes.Delivered || len(disp.DeadLetters()) != 0 || receivedCount.Load() != 1 {
		t.Fatalf("expected ReplayDeadLetter success & empty DLQ, got res=%+v err=%v dlq=%d", replayRes, err, len(disp.DeadLetters()))
	}

	// Background worker pool Start / Enqueue / Shutdown lifecycle
	ctx := context.Background()
	if err := disp.Start(ctx); err != nil {
		t.Fatalf("disp.Start: %v", err)
	}
	if err := disp.Enqueue(OutboundWebhook{TargetURL: srv.URL + "/webhooks", Payload: payload}); err != nil {
		t.Fatalf("disp.Enqueue: %v", err)
	}
	if err := disp.Shutdown(ctx); err != nil {
		t.Fatalf("disp.Shutdown: %v", err)
	}
	if receivedCount.Load() != 2 {
		t.Fatalf("expected queued webhook to drain before Shutdown returned, count=%d", receivedCount.Load())
	}
}

func TestTusResumableUploadStreamingChecksumAndRollback(t *testing.T) {
	storageDir := t.TempDir()
	var completed atomic.Pointer[CompletedUpload]

	tusSrv, err := NewResumableUploadServer(ResumableUploadConfig{
		StorageDir:     storageDir,
		BasePath:       "/files",
		MaxUploadBytes: 1 << 20,
		SyncChunks:     true,
		OnComplete: func(_ context.Context, u CompletedUpload) error {
			cp := u
			completed.Store(&cp)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewResumableUploadServer: %v", err)
	}

	router := NewRouter()
	router.Mount("/files", tusSrv)

	// 1. OPTIONS capabilities discovery
	recOpt := httptest.NewRecorder()
	router.ServeHTTP(recOpt, httptest.NewRequest(http.MethodOptions, "/files", nil))
	if recOpt.Code != http.StatusNoContent || !strings.Contains(recOpt.Header().Get(HeaderTusExtension), "checksum") {
		t.Fatalf("unexpected OPTIONS response: code=%d ext=%q", recOpt.Code, recOpt.Header().Get(HeaderTusExtension))
	}

	fullData := []byte("RawGo zero-dependency streaming TUS 1.0.0 resumable upload payload!")
	chunk1 := fullData[:28]
	chunk2 := fullData[28:]

	// 2. POST create upload session
	reqCreate := httptest.NewRequest(http.MethodPost, "/files", nil)
	reqCreate.Header.Set(HeaderTusResumable, TusProtocolVersion)
	reqCreate.Header.Set(HeaderUploadLength, strconv.Itoa(len(fullData)))
	reqCreate.Header.Set(HeaderUploadMetadata, "filename "+base64.StdEncoding.EncodeToString([]byte("report.bin")))
	recCreate := httptest.NewRecorder()
	router.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", recCreate.Code, recCreate.Body.String())
	}
	loc := recCreate.Header().Get("Location")
	if !strings.HasPrefix(loc, "/files/upl_") {
		t.Fatalf("unexpected upload Location %q", loc)
	}

	// 3. PATCH chunk 1 with valid SHA-256 Upload-Checksum
	sum1 := sha256.Sum256(chunk1)
	reqPatch1 := httptest.NewRequest(http.MethodPatch, loc, bytes.NewReader(chunk1))
	reqPatch1.Header.Set(HeaderTusResumable, TusProtocolVersion)
	reqPatch1.Header.Set("Content-Type", MediaTypeTusOffsetStream)
	reqPatch1.Header.Set(HeaderUploadOffset, "0")
	reqPatch1.Header.Set(HeaderUploadChecksum, "sha256 "+base64.StdEncoding.EncodeToString(sum1[:]))
	recPatch1 := httptest.NewRecorder()
	router.ServeHTTP(recPatch1, reqPatch1)
	if recPatch1.Code != http.StatusNoContent || recPatch1.Header().Get(HeaderUploadOffset) != strconv.Itoa(len(chunk1)) {
		t.Fatalf("chunk 1 PATCH failed: code=%d offset=%q", recPatch1.Code, recPatch1.Header().Get(HeaderUploadOffset))
	}

	// 4. PATCH chunk 2 with CORRUPTED Upload-Checksum -> 460 Checksum Mismatch & atomic rollback to len(chunk1)!
	badSum := sha256.Sum256([]byte("corrupted"))
	reqBadChecksum := httptest.NewRequest(http.MethodPatch, loc, bytes.NewReader(chunk2))
	reqBadChecksum.Header.Set(HeaderTusResumable, TusProtocolVersion)
	reqBadChecksum.Header.Set("Content-Type", MediaTypeTusOffsetStream)
	reqBadChecksum.Header.Set(HeaderUploadOffset, strconv.Itoa(len(chunk1)))
	reqBadChecksum.Header.Set(HeaderUploadChecksum, "sha256 "+base64.StdEncoding.EncodeToString(badSum[:]))
	recBadChecksum := httptest.NewRecorder()
	router.ServeHTTP(recBadChecksum, reqBadChecksum)
	if recBadChecksum.Code != StatusTusChecksumMismatch {
		t.Fatalf("expected 460 Checksum Mismatch, got %d", recBadChecksum.Code)
	}

	// 5. HEAD probe confirms offset rolled back cleanly to len(chunk1)
	reqHead := httptest.NewRequest(http.MethodHead, loc, nil)
	reqHead.Header.Set(HeaderTusResumable, TusProtocolVersion)
	recHead := httptest.NewRecorder()
	router.ServeHTTP(recHead, reqHead)
	if recHead.Code != http.StatusOK || recHead.Header().Get(HeaderUploadOffset) != strconv.Itoa(len(chunk1)) {
		t.Fatalf("expected HEAD Upload-Offset=%d after rollback, got code=%d off=%q",
			len(chunk1), recHead.Code, recHead.Header().Get(HeaderUploadOffset))
	}

	// 6. Resume PATCH chunk 2 with valid checksum -> completes upload & triggers OnComplete!
	sum2 := sha256.Sum256(chunk2)
	reqPatch2 := httptest.NewRequest(http.MethodPatch, loc, bytes.NewReader(chunk2))
	reqPatch2.Header.Set(HeaderTusResumable, TusProtocolVersion)
	reqPatch2.Header.Set("Content-Type", MediaTypeTusOffsetStream)
	reqPatch2.Header.Set(HeaderUploadOffset, strconv.Itoa(len(chunk1)))
	reqPatch2.Header.Set(HeaderUploadChecksum, "sha256 "+base64.StdEncoding.EncodeToString(sum2[:]))
	recPatch2 := httptest.NewRecorder()
	router.ServeHTTP(recPatch2, reqPatch2)
	if recPatch2.Code != http.StatusNoContent || recPatch2.Header().Get(HeaderUploadOffset) != strconv.Itoa(len(fullData)) {
		t.Fatalf("chunk 2 resume PATCH failed: code=%d off=%q", recPatch2.Code, recPatch2.Header().Get(HeaderUploadOffset))
	}

	done := completed.Load()
	if done == nil || done.Metadata["filename"] != "report.bin" {
		t.Fatalf("expected OnComplete callback with filename=report.bin, got %+v", done)
	}
	persisted, err := os.ReadFile(done.FilePath)
	if err != nil || !bytes.Equal(persisted, fullData) {
		t.Fatalf("assembled file mismatch: err=%v got=%q", err, string(persisted))
	}

	// 7. DELETE termination cleans up disk files
	reqDel := httptest.NewRequest(http.MethodDelete, loc, nil)
	reqDel.Header.Set(HeaderTusResumable, TusProtocolVersion)
	recDel := httptest.NewRecorder()
	router.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("expected 204 No Content on DELETE termination, got %d", recDel.Code)
	}
}

func TestWebhookCLISignAndVerify(t *testing.T) {
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	var outBuf, errBuf bytes.Buffer
	if code := RunCLI([]string{"webhook-sign", "--secret", sec, "--id", "msg_cli_1", "--payload", `{"ok":true}`, "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("webhook-sign failed (%d): %s", code, errBuf.String())
	}
	var hdrs map[string]string
	if err := json.Unmarshal(outBuf.Bytes(), &hdrs); err != nil {
		t.Fatal(err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := RunCLI([]string{
		"webhook-verify",
		"--secret", sec,
		"--id", hdrs[HeaderWebhookID],
		"--timestamp", hdrs[HeaderWebhookTimestamp],
		"--signature", hdrs[HeaderWebhookSignature],
		"--payload", `{"ok":true}`,
	}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("webhook-verify failed (%d): %s", code, errBuf.String())
	}
}

func FuzzStandardWebhooksAndIdempotency(f *testing.F) {
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	verifier, _ := NewWebhookVerifier(WebhookVerifierConfig{Secrets: []string{sec}})
	idemMW := IdempotencyMiddleware(IdempotencyConfig{RequireKey: false})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))

	f.Add("msg_1", "1700000000", "v1,dGVzdA==", []byte(`{"a":1}`), "idem-key-1")
	f.Add("", "not-a-num", "v1a,bad", []byte{}, " bad key ")

	f.Fuzz(func(t *testing.T, id, ts, sig string, body []byte, idemKey string) {
		hdr := make(http.Header)
		hdr.Set(HeaderWebhookID, id)
		hdr.Set(HeaderWebhookTimestamp, ts)
		hdr.Set(HeaderWebhookSignature, sig)
		_, _ = verifier.Verify(hdr, body)

		req := httptest.NewRequest(http.MethodPost, "/fuzz", bytes.NewReader(body))
		if !strings.ContainsAny(idemKey, "\r\n") {
			req.Header.Set(HeaderIdempotencyKey, idemKey)
		}
		rec := httptest.NewRecorder()
		idemMW.ServeHTTP(rec, req)
		if rec.Code < 200 || rec.Code >= 600 {
			t.Fatalf("unexpected HTTP status %d", rec.Code)
		}
	})
}

func BenchmarkIdempotencyAndWebhooksHotPath(b *testing.B) {
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	signer, _ := NewWebhookSigner(sec)
	verifier, _ := NewWebhookVerifier(WebhookVerifierConfig{
		Secrets:           []string{sec},
		DisableReplayLock: true,
	})
	payload := []byte(`{"id":"evt_bench_99","type":"payment_intent.succeeded","amount":4900}`)
	hdr := make(http.Header)
	_ = signer.SignHeaders(hdr, "msg_bench_99", time.Now().UTC(), payload)

	b.Run("StandardWebhooksSignAndVerifyV1", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := verifier.Verify(hdr, payload); err != nil {
				b.Fatal(err)
			}
		}
	})

	idemHandler := IdempotencyMiddleware(IdempotencyConfig{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = JSON(w, http.StatusCreated, map[string]string{"id": "ch_1"})
	}))
	// Seed cached key once
	seedReq := httptest.NewRequest(http.MethodPost, "/v1/charges", bytes.NewReader(payload))
	seedReq.Header.Set(HeaderIdempotencyKey, "bench-cached-key")
	idemHandler.ServeHTTP(httptest.NewRecorder(), seedReq)

	b.Run("IdempotencyCachedReplay", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodPost, "/v1/charges", bytes.NewReader(payload))
			req.Header.Set(HeaderIdempotencyKey, "bench-cached-key")
			rec := httptest.NewRecorder()
			idemHandler.ServeHTTP(rec, req)
			if rec.Code != http.StatusCreated {
				b.Fatalf("status=%d", rec.Code)
			}
		}
	})
}
