package wasm

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHostEdgeWasmRegistryGateHeadersRedirectsAndFuelExhaustion(t *testing.T) {
	reg := NewHostEdgeWasmRegistry()
	base := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("origin"))
	})
	h := reg.Middleware(base)

	// 1. Sandboxed require_gate_header Wasm module reads linear memory and blocks missing header with 403.
	if _, err := reg.DeployHostPlugin(HostWasmPluginPolicy{
		Host:            "wasm.example.test",
		Enabled:         true,
		PluginName:      "edge-token-gate",
		Preset:          "require_gate_header",
		MaxFuel:         10_000,
		GateHeaderName:  "X-Edge-Key",
		GateHeaderValue: "secret-ok",
		ResponseHeaders: map[string]string{"X-Edge-Enriched": "rawgo-wasm"},
	}); err != nil {
		t.Fatalf("DeployHostPlugin: %v", err)
	}

	denyReq := httptest.NewRequest(http.MethodGet, "http://wasm.example.test/api", nil)
	denyRec := httptest.NewRecorder()
	h.ServeHTTP(denyRec, denyReq)
	if denyRec.Code != http.StatusForbidden || denyRec.Header().Get("X-RawGo-Wasm-Verdict") != "deny" {
		t.Fatalf("expected 403 deny without gate header, got %d (%s)", denyRec.Code, denyRec.Header().Get("X-RawGo-Wasm-Verdict"))
	}

	allowReq := httptest.NewRequest(http.MethodGet, "http://wasm.example.test/api", nil)
	allowReq.Header.Set("X-Edge-Key", "secret-ok")
	allowRec := httptest.NewRecorder()
	h.ServeHTTP(allowRec, allowReq)
	if allowRec.Code != http.StatusOK || allowRec.Header().Get("X-Edge-Enriched") != "rawgo-wasm" {
		t.Fatalf("expected 200 with X-Edge-Enriched header, got %d (%v)", allowRec.Code, allowRec.Header())
	}

	// 2. Infinite-loop Wasm module deterministically traps at MaxFuel without hanging!
	if _, err := reg.DeployHostPlugin(HostWasmPluginPolicy{
		Host:       "wasm.example.test",
		Enabled:    true,
		PluginName: "runaway-plugin",
		Preset:     "infinite_loop",
		MaxFuel:    250,
		FailOpen:   false,
	}); err != nil {
		t.Fatalf("DeployHostPlugin infinite_loop: %v", err)
	}
	trapReq := httptest.NewRequest(http.MethodGet, "http://wasm.example.test/api", nil)
	trapRec := httptest.NewRecorder()
	h.ServeHTTP(trapRec, trapReq)
	if trapRec.Code != http.StatusServiceUnavailable || trapRec.Header().Get("X-RawGo-Wasm-Verdict") != "trap_503" {
		t.Fatalf("expected 503 trap_503 on fuel exhaustion, got %d (%s)", trapRec.Code, trapRec.Header().Get("X-RawGo-Wasm-Verdict"))
	}

	m := reg.HostMetrics("wasm.example.test")
	if m.FuelExhaustions != 1 || m.ModuleSHA256 == "" {
		t.Fatalf("unexpected Wasm plugin metrics: %+v", m)
	}
}
