package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/security"
)

type InvoicePaidPayload struct {
	InvoiceID string `json:"invoice_id"`
	Total     int    `json:"total"`
}

func TestMVCEventsIntegrationReusableHandlersAndRedaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Reusable business event handler shared between standalone Bus and MVC App.Events
	invoiceTopic := event.NewTopic[InvoicePaidPayload]("billing.invoice.paid")
	var mu sync.Mutex
	var processedInvoices []string

	reusableInvoiceHandler := func(_ context.Context, payload InvoicePaidPayload, ev event.Event) error {
		mu.Lock()
		processedInvoices = append(processedInvoices, payload.InvoiceID)
		mu.Unlock()
		return nil
	}

	// 1. Direct standalone verification with the exact same handler
	standaloneBus := event.NewBus(false)
	subStandalone := invoiceTopic.Subscribe(standaloneBus, reusableInvoiceHandler, event.SubscribeOptions{
		Name:   "invoice-ledger",
		Serial: true,
	})
	if err := invoiceTopic.Publish(ctx, standaloneBus, InvoicePaidPayload{InvoiceID: "inv_standalone", Total: 1500}); err != nil {
		t.Fatalf("standalone publish: %v", err)
	}
	subStandalone.Unsubscribe()

	// 2. MVC composition using the exact same primitive and reusable handler
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "EventsIntegrationApp",
		"APP_SECRET": "mvc-events-integration-secret-2026",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Username: "ops-admin", Roles: []string{"admin"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(context.Background())

	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}

	if err := app.ConfigureEventAsync(event.AsyncConfig{
		Workers:         2,
		QueueCapacity:   32,
		MaxQueuedBytes:  1024 * 1024,
		AdmissionPolicy: event.AdmissionReject,
	}); err != nil {
		t.Fatalf("ConfigureEventAsync: %v", err)
	}
	app.RegisterEventOperations()
	app.MountEventEndpoints("/_events")

	subMVC := invoiceTopic.Subscribe(app.Events, reusableInvoiceHandler, event.SubscribeOptions{
		Name:   "invoice-ledger",
		Serial: true,
	})
	defer subMVC.Unsubscribe()

	// Publish via typed topic on app.Events
	if err := invoiceTopic.Publish(ctx, app.Events, InvoicePaidPayload{InvoiceID: "inv_mvc_sync", Total: 3200}); err != nil {
		t.Fatalf("mvc sync publish: %v", err)
	}

	// Publish via reusable MVC operation "events.publish" with sensitive metadata
	_, err = app.ExecuteOperation(ctx, "events.publish", map[string]any{
		"name":    "billing.invoice.paid",
		"source":  "billing-op",
		"payload": InvoicePaidPayload{InvoiceID: "inv_mvc_op", Total: 4800},
		"metadata": map[string]any{
			"tenant":     "acme",
			"api_secret": "super-secret-billing-key-999",
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(events.publish): %v", err)
	}

	// Verify both standalone and MVC dispatches invoked the shared business handler
	mu.Lock()
	gotInvoices := strings.Join(processedInvoices, ",")
	mu.Unlock()
	if gotInvoices != "inv_standalone,inv_mvc_sync,inv_mvc_op" {
		t.Fatalf("processedInvoices = %q, want %q", gotInvoices, "inv_standalone,inv_mvc_sync,inv_mvc_op")
	}

	// 3. Verify authenticated HTTP diagnostics endpoint and secret redaction
	unauthRec := httptest.NewRecorder()
	app.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/_events/recent", nil))
	if unauthRec.Code == http.StatusOK {
		t.Fatalf("expected unauthenticated request to /_events/recent to be denied")
	}

	tok, err := app.TokenSigner.Sign("admin-1", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/_events/recent?pattern=billing.*", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_events/recent status=%d body=%s", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	if strings.Contains(bodyStr, "super-secret-billing-key-999") || !strings.Contains(bodyStr, "[REDACTED]") {
		t.Fatalf("expected sensitive metadata api_secret to be redacted in /_events/recent, got: %s", bodyStr)
	}

	statsReq := httptest.NewRequest(http.MethodGet, "/_events/stats", nil)
	statsReq.Header.Set("Authorization", "Bearer "+tok)
	statsRec := httptest.NewRecorder()
	app.ServeHTTP(statsRec, statsReq)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("GET /_events/stats status=%d", statsRec.Code)
	}
	var st event.BusStats
	if err := json.Unmarshal(statsRec.Body.Bytes(), &st); err != nil {
		t.Fatalf("Unmarshal stats: %v", err)
	}
	if st.DeliveriesCompletedTotal < 2 {
		t.Fatalf("expected DeliveriesCompletedTotal >= 2, got %+v", st)
	}
}
