package mvc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestTelemetryMVCEdgeCases_UntracedPathWhitespaceAndRawHeaderCase(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"", false},
		{"/", false},
		{"/_telemetry", true},
		{"  /_telemetry  ", true},
		{"\t/healthz\n", true},
		{"\r\v/metrics\f", true},
		{"\u00a0/healthz\u00a0", true},
		{"\x00/healthz", false},
		{"/healthz\x00", false},
		{"\x1f/_telemetry", false},
		{" /metrics ", true},
		{"/api/telemetry", true},
		{"/api/telemetry/traces", true},
		{" /api/telemetry/flamegraph ", true},
		{"/api/telemetry_settings", false},
		{"/api/deploy", false},
	}
	for _, tc := range cases {
		if got := isInternalUntracedHTTPPath(tc.path); got != tc.want {
			t.Fatalf("isInternalUntracedHTTPPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "TelemetryEdgeApp",
		"APP_SECRET": "telemetry-edge-secret-key-2026!!",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(context.Background())

	app.Router.Get("/api/telemetry_settings", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// 1. /healthz without X-Force-Trace (or with whitespace-only raw x-force-trace) must NOT record a span.
	before := app.Telemetry.Stats().StoredSpans
	reqBlank := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqBlank.Header["x-force-trace"] = []string{"   "}
	recBlank := httptest.NewRecorder()
	app.ServeHTTP(recBlank, reqBlank)
	if got := app.Telemetry.Stats().StoredSpans; got != before {
		t.Fatalf("expected /healthz with whitespace x-force-trace not to record span, before=%d got=%d", before, got)
	}

	// 2. /healthz with raw non-canonical map key "x-force-trace" or "X-FORCE-TRACE" MUST record a span.
	reqLowerForce := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqLowerForce.Header["x-force-trace"] = []string{"1"}
	recLowerForce := httptest.NewRecorder()
	app.ServeHTTP(recLowerForce, reqLowerForce)
	if recLowerForce.Header().Get("X-Trace-Id") == "" {
		t.Fatalf("expected X-Trace-Id header when raw lower-case x-force-trace=1 is set")
	}

	reqUpperForce := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqUpperForce.Header["X-FORCE-TRACE"] = []string{"true"}
	recUpperForce := httptest.NewRecorder()
	app.ServeHTTP(recUpperForce, reqUpperForce)
	if recUpperForce.Header().Get("X-Trace-Id") == "" {
		t.Fatalf("expected X-Trace-Id header when raw upper-case X-FORCE-TRACE=true is set")
	}

	// 3. Mixed-case raw map key "TraceParent" / "TraceState" and leading-empty header slices must propagate cleanly.
	const wantTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	const wantParentSpan = "00f067aa0ba902b7"
	reqMixedTP := httptest.NewRequest(http.MethodGet, "/api/telemetry_settings", nil)
	reqMixedTP.Header["TraceParent"] = []string{"", "00-" + wantTraceID + "-" + wantParentSpan + "-01"}
	reqMixedTP.Header["TraceState"] = []string{"vendor=alpha"}
	recMixedTP := httptest.NewRecorder()
	app.ServeHTTP(recMixedTP, reqMixedTP)
	if got := recMixedTP.Header().Get("X-Trace-Id"); got != wantTraceID {
		t.Fatalf("mixed-case TraceParent failed to propagate TraceID: got %q, want %q", got, wantTraceID)
	}
	if ts := recMixedTP.Header().Get("Tracestate"); ts == "" {
		t.Fatalf("expected Tracestate response header when mixed-case TraceState was supplied")
	}
	spans := app.Telemetry.TraceSpans(wantTraceID)
	if len(spans) == 0 || spans[0].ParentSpanID != wantParentSpan {
		t.Fatalf("expected recorded span with ParentSpanID=%q, got %+v", wantParentSpan, spans)
	}

	// 4. Empty canonical X-Force-Trace slice + non-empty raw x-force-trace slice must still force tracing.
	reqMultiForce := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqMultiForce.Header["X-Force-Trace"] = []string{"   "}
	reqMultiForce.Header["x-force-trace"] = []string{"", "1"}
	recMultiForce := httptest.NewRecorder()
	app.ServeHTTP(recMultiForce, reqMultiForce)
	if recMultiForce.Header().Get("X-Trace-Id") == "" {
		t.Fatalf("expected X-Trace-Id when canonical X-Force-Trace is blank but raw x-force-trace has non-empty element")
	}
}
