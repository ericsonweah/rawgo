package mvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func TestMVCJournalIntegrationOperationsOutboxAndEndpoints(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	newApp := func() *mvc.App {
		cfg := config.New()
		cfg.Set("APP_NAME", "MVCJournalApp")
		cfg.Set("APP_SECRET", "mvc-journal-integration-secret-key-2026")
		cfg.Set("DATA_DIR", dataDir)
		cfg.Set("QUEUE_WORKERS", "0")

		app, err := mvc.New(mvc.Options{
			Config: cfg,
			JournalOptions: &journal.Options{
				MaxSegmentRecords: 3,
			},
			PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
				return &security.Principal{ID: userID, Username: "admin", Roles: []string{"admin"}}, nil
			},
		})
		if err != nil {
			t.Fatalf("mvc.New: %v", err)
		}
		app.MountJournalEndpoints("/_journal")
		return app
	}

	app := newApp()

	// 1. Verify rawgo-journal is listed in IntegratedPrimitives() and /healthz includes "journal".
	foundManifest := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "journal" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/journal" && p.Version == "v0.1.0" {
			foundManifest = true
			break
		}
	}
	if !foundManifest {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/journal v0.1.0 in IntegratedPrimitives()")
	}

	hRec := httptest.NewRecorder()
	app.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), `"journal"`) {
		t.Fatalf("expected /healthz 200 with journal check, got %d: %s", hRec.Code, hRec.Body.String())
	}

	// 2. Execute reusable MVC operations (journal.append, journal.checkpoint.save, journal.read_range).
	opRes, err := app.ExecuteOperation(ctx, "journal.append", map[string]any{
		"kind":    "audit.user_login",
		"key":     "user-101",
		"headers": map[string]string{"ip": "127.0.0.1"},
		"payload": map[string]any{"user_id": "user-101", "role": "admin"},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(journal.append) failed: %v", err)
	}
	appRes, ok := opRes.(journal.AppendResult)
	if !ok || appRes.Seq != 1 || !appRes.Durable {
		t.Fatalf("unexpected journal.append result: %#v", opRes)
	}

	// 3. EnableEventJournalPersistence bridges app.Events -> app.Journal for matching topics.
	app.EnableEventJournalPersistence("billing.*")
	if err := app.Events.Publish(ctx, event.Event{
		ID:      "evt-inv-1",
		Name:    "billing.invoice_paid",
		Source:  "billing-service",
		Payload: map[string]any{"invoice_id": "inv-1", "cents": 9900},
	}); err != nil {
		t.Fatalf("Events.Publish failed: %v", err)
	}

	// 4. JournalAfterCommit appends only when store.Tx commits, never when it rolls back.
	_ = app.Schema().Create(ctx, "orders", func(bp *store.Blueprint) {
		bp.ID("id")
		bp.String("status").NotNull()
	})

	_ = app.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, _ = tx.Insert("orders", store.Record{"id": "ord-abort", "status": "aborted"})
		app.JournalAfterCommit(ctx, tx, journal.Entry{
			Kind:    "order.aborted",
			Key:     []byte("ord-abort"),
			Payload: []byte(`{"id":"ord-abort"}`),
		})
		return errors.New("rollback order")
	})

	if err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, ierr := tx.Insert("orders", store.Record{"id": "ord-ok", "status": "confirmed"})
		app.JournalAfterCommit(ctx, tx, journal.Entry{
			Kind:    "order.confirmed",
			Key:     []byte("ord-ok"),
			Payload: []byte(`{"id":"ord-ok","status":"confirmed"}`),
		})
		return ierr
	}); err != nil {
		t.Fatalf("committed tx failed: %v", err)
	}

	// Verify watermarks == 3 (seq 1: audit.user_login, seq 2: billing.invoice_paid, seq 3: order.confirmed).
	wm := app.Journal.Watermarks()
	if wm.DurableSeq != 3 {
		t.Fatalf("expected DurableSeq=3 (aborted tx excluded), got %+v", wm)
	}

	// Save checkpoint via reusable operation.
	if _, err := app.ExecuteOperation(ctx, "journal.checkpoint.save", map[string]any{
		"consumer_id": "mvc-projector",
		"seq":         3,
	}); err != nil {
		t.Fatalf("ExecuteOperation(journal.checkpoint.save) failed: %v", err)
	}

	// 5. Verify authenticated HTTP endpoints mounted at /_journal.
	tok, err := app.TokenSigner.Sign("u-admin", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	doAuthed := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}

	recWM := doAuthed(http.MethodGet, "/_journal/watermarks")
	if recWM.Code != http.StatusOK || !strings.Contains(recWM.Body.String(), `"durable_seq":3`) {
		t.Fatalf("GET /_journal/watermarks = %d %s", recWM.Code, recWM.Body.String())
	}

	recRecords := doAuthed(http.MethodGet, "/_journal/records?from_seq=1&limit=10")
	if recRecords.Code != http.StatusOK {
		t.Fatalf("GET /_journal/records = %d %s", recRecords.Code, recRecords.Body.String())
	}
	var win journal.ReadWindow
	if err := json.Unmarshal(recRecords.Body.Bytes(), &win); err != nil {
		t.Fatalf("decode ReadWindow: %v", err)
	}
	if len(win.Records) != 3 || win.Records[1].Kind != "billing.invoice_paid" || win.Records[2].Kind != "order.confirmed" {
		t.Fatalf("unexpected records from /_journal/records: %+v", win.Records)
	}

	// 6. Shut down MVC app and reopen on the same DataDir to verify durable recovery across restarts.
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown failed: %v", err)
	}

	app2 := newApp()
	defer func() { _ = app2.Shutdown(ctx) }()

	if app2.Journal.DurableSeq() != 3 {
		t.Fatalf("expected DurableSeq=3 after MVC restart, got %d", app2.Journal.DurableSeq())
	}
	cp, ok, err := app2.Journal.LoadCheckpoint(ctx, "mvc-projector")
	if err != nil || !ok || cp.Seq != 3 {
		t.Fatalf("expected mvc-projector checkpoint at seq 3 after restart, got %+v ok=%v err=%v", cp, ok, err)
	}
}
