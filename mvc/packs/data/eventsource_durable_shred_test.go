package data_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
)

func TestDataPackDurableEventSourceCryptoShredAndSSEEndToEnd(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_NAME", "data-es-test")
	cfg.Set("APP_SECRET", "data-es-secret-key-0123456789abcdef")

	pack1 := datapack.New()
	app1, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    dataDir,
		Extensions: []core.Extension{pack1},
	})
	if err != nil {
		t.Fatalf("core.New(app1): %v", err)
	}
	app1.DelegateCSRFForPrefix("/_packs/data/events/")

	// 1. Append event with per-subject AES-256-GCM encrypted email
	appendBody := `{
		"stream_id": "profile-77",
		"expected_version": 0,
		"sensitive_fields": ["email"],
		"event": {
			"event_type": "ProfileCreated",
			"subject_id": "subj_77",
			"payload": {"email": "secret77@example.com", "role": "member"}
		}
	}`
	recApp := httptest.NewRecorder()
	reqApp := httptest.NewRequest(http.MethodPost, "/_packs/data/events/append", strings.NewReader(appendBody))
	reqApp.Header.Set("Content-Type", "application/json")
	app1.Handler().ServeHTTP(recApp, reqApp)
	if recApp.Code != http.StatusOK {
		t.Fatalf("POST /_packs/data/events/append = %d: %s", recApp.Code, recApp.Body.String())
	}

	// Shut down app1 cleanly and boot app2 against the SAME DataDir to verify durable WAL replay!
	if err := app1.Shutdown(ctx); err != nil {
		t.Fatalf("app1.Shutdown: %v", err)
	}

	pack2 := datapack.New()
	app2, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    dataDir,
		Extensions: []core.Extension{pack2},
	})
	if err != nil {
		t.Fatalf("core.New(app2): %v", err)
	}
	defer func() { _ = app2.Shutdown(ctx) }()
	app2.DelegateCSRFForPrefix("/_packs/data/events/")

	// 2. Verify decrypted email survives restart before shredding
	loadOut, err := app2.ExecuteOperation(ctx, "data.events.load", map[string]any{"stream_id": "profile-77"})
	if err != nil {
		t.Fatalf("ExecuteOperation(data.events.load): %v", err)
	}
	aggPre := loadOut.(eventsource.AggregateStateResult)
	if aggPre.State["email"] != "secret77@example.com" {
		t.Fatalf("expected decrypted email after durable WAL reopen, got %+v", aggPre.State)
	}

	// 3. Shred subj_77 via HTTP endpoint -> email becomes [CRYPTO_SHREDDED], SHA-256 hash chain stays intact!
	recShred := httptest.NewRecorder()
	reqShred := httptest.NewRequest(http.MethodPost, "/_packs/data/events/shred-subject", bytes.NewReader([]byte(`{"subject_id":"subj_77"}`)))
	reqShred.Header.Set("Content-Type", "application/json")
	app2.Handler().ServeHTTP(recShred, reqShred)
	if recShred.Code != http.StatusOK {
		t.Fatalf("POST /_packs/data/events/shred-subject = %d: %s", recShred.Code, recShred.Body.String())
	}

	loadPostOut, err := app2.ExecuteOperation(ctx, "data.events.load", map[string]any{"stream_id": "profile-77"})
	if err != nil {
		t.Fatal(err)
	}
	aggPost := loadPostOut.(eventsource.AggregateStateResult)
	if aggPost.State["email"] != eventsource.CryptoShreddedMask || aggPost.State["role"] != "member" {
		t.Fatalf("expected shredded email & intact role, got %+v", aggPost.State)
	}

	recChain := httptest.NewRecorder()
	app2.Handler().ServeHTTP(recChain, httptest.NewRequest(http.MethodGet, "/_packs/data/events/verify-chain", nil))
	if recChain.Code != http.StatusOK || !strings.Contains(recChain.Body.String(), `"intact":true`) {
		t.Fatalf("verify-chain failed after shred: %d %s", recChain.Code, recChain.Body.String())
	}

	// 4. Verify one-shot SSE catch-up on GET /_packs/data/events/sse?catchup_only=1
	recSSE := httptest.NewRecorder()
	app2.Handler().ServeHTTP(recSSE, httptest.NewRequest(http.MethodGet, "/_packs/data/events/sse?catchup_only=1", nil))
	if recSSE.Code != http.StatusOK || !strings.Contains(recSSE.Body.String(), "event: ProfileCreated") {
		t.Fatalf("unexpected SSE catch-up response: %d %s", recSSE.Code, recSSE.Body.String())
	}
}
