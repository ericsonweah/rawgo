package mvc_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

func TestWave10ObservabilityWasmDriftAndPQCRuntimeComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave10MVC",
		"APP_SECRET": "wave10-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	traceReg := telemetry.NewHostTraceRegistry()
	traceReg.SetPolicy(telemetry.HostTracePolicy{
		Host:               "mvc10.rawgo.test",
		Enabled:            true,
		SampleRatePct:      100,
		AlwaysSampleErrors: true,
		SlowThresholdMS:    50,
	})
	wasmReg := wasm.NewHostEdgeWasmRegistry()
	if _, err := wasmReg.DeployHostPlugin(wasm.HostWasmPluginPolicy{
		Host:            "mvc10.rawgo.test",
		Enabled:         true,
		PluginName:      "mvc-stamp",
		Preset:          "header_stamp",
		MaxFuel:         20_000,
		ResponseHeaders: map[string]string{"X-MVC-Wasm": "ok"},
	}); err != nil {
		t.Fatalf("DeployHostPlugin: %v", err)
	}

	app.RegisterWave10ObservabilityWasmDriftAndPQCRuntime(traceReg, wasmReg)

	stack := traceReg.Middleware(wasmReg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	req := httptest.NewRequest(http.MethodGet, "http://mvc10.rawgo.test/ping", nil)
	rec := httptest.NewRecorder()
	stack.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-MVC-Wasm") != "ok" || rec.Header().Get("X-RawGo-Trace-Id") == "" {
		t.Fatalf("unexpected Wasm/Trace response: status=%d hdr=%v", rec.Code, rec.Header())
	}

	ctx := context.Background()
	trOut, err := app.ExecuteOperation(ctx, "w3c_traces.metrics", map[string]any{"host": "mvc10.rawgo.test"})
	if err != nil || trOut.(telemetry.HostTraceMetrics).SampledTraces != 1 {
		t.Fatalf("unexpected trace metrics via MVC: %+v err=%v", trOut, err)
	}

	wmOut, err := app.ExecuteOperation(ctx, "edge_wasm.metrics", map[string]any{"host": "mvc10.rawgo.test"})
	if err != nil || wmOut.(wasm.HostWasmPluginMetrics).AllowedCount != 1 {
		t.Fatalf("unexpected wasm metrics via MVC: %+v err=%v", wmOut, err)
	}

	now := time.Date(2026, 11, 19, 18, 45, 0, 0, time.UTC)
	drOut, err := app.ExecuteOperation(ctx, "reconcile.evaluate_drift", map[string]any{
		"specs": []reconcile.ResourceSpec{
			{Kind: "release", ResourceID: "env-1", DesiredHash: "rel-2", ObservedHash: "rel-1", Healthy: true},
		},
		"now": now,
	})
	if err != nil || drOut.(reconcile.DriftEvaluationReport).DriftedCount != 1 {
		t.Fatalf("unexpected drift report via MVC: %+v err=%v", drOut, err)
	}

	key, err := pqc.GenerateHybridPQCSigningKey("mvc-pqc-1", pqc.MLDSA65, now)
	if err != nil {
		t.Fatalf("GenerateHybridPQCSigningKey: %v", err)
	}
	sum := sha256.Sum256([]byte("mvc-wave10-artifact"))
	pqcOut, err := app.ExecuteOperation(ctx, "pqc.sign_and_verify", map[string]any{
		"key":             key,
		"subject":         "release:mvc-10",
		"artifact_sha256": hex.EncodeToString(sum[:]),
		"now":             now,
	})
	if err != nil || pqcOut.(pqc.HybridPQCAttestation).MLDSASigBase64 == "" {
		t.Fatalf("unexpected PQC attestation via MVC: %+v err=%v", pqcOut, err)
	}
}
