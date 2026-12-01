package data_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

func TestDataPackSQLiteQueueBrokerAndEventStoreIntegration(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_SECRET", "data-queue-events-secret-0123456789")

	pack := datapack.New(datapack.Options{
		DatabaseFile: filepath.Join(tmpDir, "data_jobs.sqlite"),
	})
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Enqueue via HTTP -> Reserve & Ack via operations -> verify idempotency conflict (409)
	jobPayload, _ := json.Marshal(queue.Job{
		Type:           "ledger.reconcile",
		IdempotencyKey: "idem-ledger-1",
		Priority:       queue.PriorityHigh,
		Payload:        map[string]string{"acct": "ACC-77"},
	})
	enqRec := httptest.NewRecorder()
	enqReq := httptest.NewRequest(http.MethodPost, "/_packs/data/queue/enqueue", bytes.NewReader(jobPayload))
	enqReq.Header.Set("Content-Type", "application/json")
	requesttest.AddCSRF(t, app.CSRF, enqReq)
	app.Handler().ServeHTTP(enqRec, enqReq)
	if enqRec.Code != http.StatusOK {
		t.Fatalf("POST /_packs/data/queue/enqueue = %d: %s", enqRec.Code, enqRec.Body.String())
	}

	// Conflicting payload under same IdempotencyKey must return 409 Conflict
	conflictPayload, _ := json.Marshal(queue.Job{
		Type:           "ledger.reconcile",
		IdempotencyKey: "idem-ledger-1",
		Payload:        map[string]string{"acct": "TAMPERED"},
	})
	confRec := httptest.NewRecorder()
	confReq := httptest.NewRequest(http.MethodPost, "/_packs/data/queue/enqueue", bytes.NewReader(conflictPayload))
	confReq.Header.Set("Content-Type", "application/json")
	requesttest.AddCSRF(t, app.CSRF, confReq)
	app.Handler().ServeHTTP(confRec, confReq)
	if confRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on reused IdempotencyKey with altered payload, got %d", confRec.Code)
	}

	resOut, err := app.ExecuteOperation(ctx, "data.queue.reserve", map[string]any{"lease_ms": 5000})
	if err != nil {
		t.Fatalf("data.queue.reserve: %v", err)
	}
	resMap := resOut.(map[string]any)
	reservation := resMap["reservation"].(queue.Reservation)
	if !resMap["claimed"].(bool) || reservation.Job.Type != "ledger.reconcile" {
		t.Fatalf("unexpected reservation: %+v", resOut)
	}

	ackOut, err := app.ExecuteOperation(ctx, "data.queue.ack", map[string]any{
		"job_id":      reservation.Receipt.JobID,
		"attempt":     reservation.Receipt.Attempt,
		"lease_epoch": reservation.Receipt.LeaseEpoch,
		"lease_token": reservation.Receipt.LeaseToken,
	})
	if err != nil {
		t.Fatalf("data.queue.ack: %v", err)
	}
	ackRes := ackOut.(queue.AckResult)
	if ackRes.Job.Status != queue.StatusCompleted {
		t.Fatalf("expected StatusCompleted, got %+v", ackRes)
	}

	// 2. Append optimistic-concurrency DomainEvent & reject stale ExpectedVersion
	if _, err := app.ExecuteOperation(ctx, "data.events.append", map[string]any{
		"stream_id":        "wallet-42",
		"expected_version": 0,
		"event": eventsource.DomainEvent{
			EventType: "WalletCredited",
			Payload:   map[string]any{"delta_balance": 500.0},
		},
	}); err != nil {
		t.Fatalf("data.events.append v0: %v", err)
	}
	if _, err := app.ExecuteOperation(ctx, "data.events.append", map[string]any{
		"stream_id":        "wallet-42",
		"expected_version": 0, // stale! stream is now at version 1
		"event":            eventsource.DomainEvent{EventType: "WalletCredited"},
	}); err == nil {
		t.Fatalf("expected optimistic concurrency conflict on stale expected_version=0")
	}
	streamRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(streamRec, httptest.NewRequest(http.MethodGet, "/_packs/data/events/stream?stream_id=wallet-42", nil))
	if streamRec.Code != http.StatusOK {
		t.Fatalf("GET /_packs/data/events/stream = %d: %s", streamRec.Code, streamRec.Body.String())
	}
}
