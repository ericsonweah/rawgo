package observability_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestObservabilityPackStandaloneWithCore(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "ObsPackTest")
	cfg.Set("APP_SECRET", "obs-pack-secret-key-2026-testing")
	cfg.Set("DATA_DIR", t.TempDir())

	pack := obspack.New(obspack.Options{NodeID: "obs-node-1"})
	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	handler := pack.Middleware(app.Handler())

	// 1. BPF rule blocks /.git/config
	blockRec := httptest.NewRecorder()
	reqBlock := httptest.NewRequest(http.MethodGet, "/.git/config", nil)
	reqBlock.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(blockRec, reqBlock)
	if blockRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /.git/config, got %d (%s)", blockRec.Code, blockRec.Body.String())
	}

	// 2. Clean request emits traceparent and records span
	okRec := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodGet, "/_packs/observability/status", nil)
	reqOK.RemoteAddr = "127.0.0.1:54322"
	handler.ServeHTTP(okRec, reqOK)
	if okRec.Code != http.StatusOK || !strings.HasPrefix(okRec.Header().Get("traceparent"), "00-") {
		t.Fatalf("expected 200 + traceparent, got code=%d tp=%q body=%s", okRec.Code, okRec.Header().Get("traceparent"), okRec.Body.String())
	}

	// 3. OTLP JSON endpoint exports recorded spans
	otlpRec := httptest.NewRecorder()
	app.ServeHTTP(otlpRec, httptest.NewRequest(http.MethodGet, "/_packs/observability/traces/otlp", nil))
	if otlpRec.Code != http.StatusOK || !strings.Contains(otlpRec.Body.String(), "resourceSpans") {
		t.Fatalf("unexpected OTLP export: code=%d body=%s", otlpRec.Code, otlpRec.Body.String())
	}

	// 4. WAF v0.2.0 lexical SQLi/XSS + path traversal + AnomalyMiddleware bridge
	if got := pack.Primitives()[2].Version; got != "v0.2.1" {
		t.Fatalf("expected waf v0.2.1 in observability.Primitives(), got %q", got)
	}
	wafRepRaw, err := app.ExecuteOperation(ctx, "observability.wave9.waf_lexical_anomaly", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(observability.wave9.waf_lexical_anomaly): %v", err)
	}
	wafRep, ok := wafRepRaw.(*obspack.WAFLexicalAnomalyReport)
	if !ok || !wafRep.AllCertified || wafRep.WAFVersion != "v0.2.0" {
		t.Fatalf("unexpected WAF v0.2.0 report: %#v", wafRepRaw)
	}
	anomWrapped := pack.AnomalyMiddleware(app.Handler())
	sqliRec := httptest.NewRecorder()
	sqliReq := httptest.NewRequest(http.MethodGet, "/_packs/observability/status?q=1%27%20UNION%20SELECT%201,2--", nil)
	sqliReq.RemoteAddr = "127.0.0.1:54399"
	anomWrapped.ServeHTTP(sqliRec, sqliReq)
	if sqliRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden from AnomalyMiddleware on lexical SQLi, got %d", sqliRec.Code)
	}
}
