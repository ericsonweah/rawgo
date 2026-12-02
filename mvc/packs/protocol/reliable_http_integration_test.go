package protocol_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

func TestProtocolPackReliableHTTPWebhooksIdempotencyAndTusEndToEnd(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	whSecret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("protocol-webhook-secret-key-0123"))

	var uploadedFile atomic.Pointer[rawhttp.CompletedUpload]
	pack := protocol.New(protocol.Options{
		WebhookSecrets:       []string{whSecret},
		WebhookAllowLoopback: true,
		OnUploadComplete: func(_ context.Context, u rawhttp.CompletedUpload) error {
			cp := u
			uploadedFile.Store(&cp)
			return nil
		},
	})

	cfg := config.New()
	cfg.Set("APP_NAME", "reliable-http-test")
	cfg.Set("APP_SECRET", "reliable-http-secret-0123456789abcdef")

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    dataDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Mount an idempotent mutation endpoint & inbound webhook receiver on app.Router
	app.DelegateCSRFForPrefix("/api/v1/")
	var orderExecs atomic.Int32
	app.Router.Handle(http.MethodPost, "/api/v1/orders", pack.IdempotencyMiddleware(true)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seq := orderExecs.Add(1)
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"order_seq": seq})
	})))

	verifier, err := rawhttp.NewWebhookVerifier(rawhttp.WebhookVerifierConfig{
		Secrets: []string{whSecret},
	})
	if err != nil {
		t.Fatal(err)
	}
	var verifiedEvents atomic.Int32
	app.Router.Handle(http.MethodPost, "/api/v1/webhooks/inbound", verifier.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if vw, ok := rawhttp.VerifiedWebhookFromContext(r.Context()); ok && vw.ID != "" {
			verifiedEvents.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	})))

	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	// 2. Verify Idempotency-Key deduplication + replay header over core.App
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/orders", strings.NewReader(`{"sku":"TITAN-1"}`))
		req.Header.Set(rawhttp.HeaderIdempotencyKey, "idem-mvc-order-1")
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("attempt %d: expected 201, got %d: %s", i, rec.Code, rec.Body.String())
		}
		if i == 1 && rec.Header().Get(rawhttp.HeaderIdempotentReplayed) != "true" {
			t.Fatalf("expected Idempotent-Replayed: true on duplicate request")
		}
	}
	if orderExecs.Load() != 1 {
		t.Fatalf("expected handler to execute once, got %d", orderExecs.Load())
	}

	// 3. Verify Outbound -> Inbound Standard Webhooks delivery via protocol.webhooks.deliver operation
	delivOut, err := app.ExecuteOperation(ctx, "protocol.webhooks.deliver", map[string]any{
		"id":         "msg_mvc_live_1",
		"target_url": srv.URL + "/api/v1/webhooks/inbound",
		"event_type": "order.created",
		"payload":    `{"order_seq":1}`,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(protocol.webhooks.deliver): %v", err)
	}
	delivRes := delivOut.(rawhttp.WebhookDeliveryResult)
	if !delivRes.Delivered || delivRes.StatusCode != http.StatusOK || verifiedEvents.Load() != 1 {
		t.Fatalf("unexpected webhook delivery outcome: %+v (verified=%d)", delivRes, verifiedEvents.Load())
	}

	// 4. Verify TUS 1.0.0 Resumable Upload mounted at /_packs/protocol/uploads
	blob := []byte("Streaming chunked TUS 1.0.0 payload through mvc/packs/protocol!")
	reqCreate := httptest.NewRequest(http.MethodPost, "/_packs/protocol/uploads", nil)
	reqCreate.Header.Set(rawhttp.HeaderTusResumable, rawhttp.TusProtocolVersion)
	reqCreate.Header.Set(rawhttp.HeaderUploadLength, strconv.Itoa(len(blob)))
	recCreate := httptest.NewRecorder()
	app.Handler().ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created from TUS mount, got %d: %s", recCreate.Code, recCreate.Body.String())
	}
	uploadLoc := recCreate.Header().Get("Location")

	digest := sha256.Sum256(blob)
	reqPatch := httptest.NewRequest(http.MethodPatch, uploadLoc, bytes.NewReader(blob))
	reqPatch.Header.Set(rawhttp.HeaderTusResumable, rawhttp.TusProtocolVersion)
	reqPatch.Header.Set("Content-Type", rawhttp.MediaTypeTusOffsetStream)
	reqPatch.Header.Set(rawhttp.HeaderUploadOffset, "0")
	reqPatch.Header.Set(rawhttp.HeaderUploadChecksum, "sha256 "+base64.StdEncoding.EncodeToString(digest[:]))
	recPatch := httptest.NewRecorder()
	app.Handler().ServeHTTP(recPatch, reqPatch)
	if recPatch.Code != http.StatusNoContent {
		t.Fatalf("expected 204 No Content on TUS PATCH, got %d: %s", recPatch.Code, recPatch.Body.String())
	}

	completed := uploadedFile.Load()
	if completed == nil {
		t.Fatalf("expected OnUploadComplete callback to fire")
	}
	diskBytes, err := os.ReadFile(completed.FilePath)
	if err != nil || !bytes.Equal(diskBytes, blob) {
		t.Fatalf("uploaded file mismatch: err=%v", err)
	}
}
