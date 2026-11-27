package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/concurrency"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
)

func TestMVCConcurrencyIntegrationLifecycleOperationsAndHTTP(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "ConcurrencyMVCTest")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "concurrency-mvc-test-secret-key-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := New(Options{
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. Verify IntegratedPrimitives includes github.com/ericsonweah/rawgo/primitives/concurrency
	found := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "concurrency" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/concurrency" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/concurrency in IntegratedPrimitives()")
	}

	// 2. Verify lazy construction: zero workers spawned before submission
	st0 := app.Concurrency.Stats()
	if st0.AliveWorkers != 0 || st0.ActiveTasks != 0 {
		t.Fatalf("expected zero workers spawned before submission, got %+v", st0)
	}

	// Subscribe to concurrency events on app.Events
	var completedEvents atomic.Int32
	var panickedEvents atomic.Int32
	app.Events.Subscribe("concurrency.task.completed", func(_ context.Context, _ event.Event) error {
		completedEvents.Add(1)
		return nil
	})
	app.Events.Subscribe("concurrency.task.panicked", func(_ context.Context, _ event.Event) error {
		panickedEvents.Add(1)
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}

	// 3. Test app.RunBoundedTask and app.NewTaskGroup and app.AcquireConcurrencyBudget
	timing, err := app.RunBoundedTask(ctx, "mvc-direct-task", 2, func(_ context.Context) error {
		return nil
	})
	if err != nil || timing.CompletedAt.IsZero() {
		t.Fatalf("RunBoundedTask: timing=%+v err=%v", timing, err)
	}

	tg, err := app.NewTaskGroup(ctx, concurrency.CollectAll, 4)
	if err != nil {
		t.Fatalf("NewTaskGroup: %v", err)
	}
	var sum atomic.Int32
	for i := 1; i <= 4; i++ {
		val := int32(i)
		if err := tg.Submit(ctx, func(_ context.Context) error {
			sum.Add(val)
			return nil
		}); err != nil {
			t.Fatalf("tg.Submit: %v", err)
		}
	}
	if _, err := tg.Wait(ctx); err != nil || sum.Load() != 10 {
		t.Fatalf("tg.Wait: sum=%d err=%v", sum.Load(), err)
	}

	lease, err := app.AcquireConcurrencyBudget(ctx, 3)
	if err != nil {
		t.Fatalf("AcquireConcurrencyBudget: %v", err)
	}
	if !lease.Release() {
		t.Fatalf("lease.Release returned false")
	}

	// 4. Test reusable MVC operations and HTTP endpoints
	app.MountConcurrencyEndpoints("/api/concurrency")

	// GET /api/concurrency/stats
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/concurrency/stats", nil)
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mvc-concurrency"`) {
		t.Fatalf("GET /api/concurrency/stats: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/concurrency/exec (normal)
	execBody, _ := json.Marshal(map[string]any{
		"name":    "http-exec",
		"weight":  2,
		"payload": "hello rawgo",
	})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/concurrency/exec", bytes.NewReader(execBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, req)
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"HELLO RAWGO"`) {
		t.Fatalf("POST /api/concurrency/exec: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/concurrency/exec (impossible reservation weight -> 422 Unprocessable Entity)
	badBody, _ := json.Marshal(map[string]any{
		"name":   "impossible-exec",
		"weight": 9999,
	})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/concurrency/exec", bytes.NewReader(badBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, req)
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for impossible reservation weight, got code=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/concurrency/exec (simulated panic -> recovered as structured error)
	panicBody, _ := json.Marshal(map[string]any{
		"name":  "panic-exec",
		"panic": true,
	})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/concurrency/exec", bytes.NewReader(panicBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, req)
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "simulated panic") {
		t.Fatalf("expected 400 with panic message, got code=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/concurrency/fanout
	fanoutBody, _ := json.Marshal(map[string]any{
		"items": []string{"alpha", "beta", "gamma"},
		"mode":  "cancel_on_error",
	})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/concurrency/fanout", bytes.NewReader(fanoutBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, req)
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"processed:alpha"`) {
		t.Fatalf("POST /api/concurrency/fanout: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/concurrency/pipeline
	pipeBody, _ := json.Marshal(map[string]any{
		"items":   []string{"one", "two", "three"},
		"order":   "preserve_input",
		"workers": 3,
	})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/concurrency/pipeline", bytes.NewReader(pipeBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, req)
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"[ONE]","[TWO]","[THREE]"`) {
		t.Fatalf("POST /api/concurrency/pipeline: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/concurrency/budget-check
	budgetBody, _ := json.Marshal(map[string]any{"weight": 4})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/concurrency/budget-check", bytes.NewReader(budgetBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, req)
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reserved_after_rel":0`) {
		t.Fatalf("POST /api/concurrency/budget-check: code=%d body=%s", rec.Code, rec.Body.String())
	}

	if completedEvents.Load() == 0 || panickedEvents.Load() == 0 {
		t.Fatalf("expected completed and panicked telemetry events, got completed=%d panicked=%d",
			completedEvents.Load(), panickedEvents.Load())
	}

	// 5. Verify Shutdown cleanly closes Executor and Budget
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}
	if _, err := app.Concurrency.TrySubmit(ctx, func(_ context.Context) error { return nil }); !errors.Is(err, concurrency.ErrExecutorClosed) {
		t.Fatalf("expected ErrExecutorClosed after app.Shutdown, got %v", err)
	}
}
