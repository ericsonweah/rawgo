package observability_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
)

func TestObservabilityPackBaggageFlightRecorderAndExemplarsEndToEnd(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	pack := obspack.New(obspack.Options{
		NodeID: "obs-node-1",
		TailSampling: &telemetry.TailSamplingConfig{
			Enabled:            true,
			BaseSampleRate:     0.0, // Drop 100% of normal OK traces in Tracer
			AlwaysSampleErrors: true,
		},
		FlightRecorder: &telemetry.FlightRecorderConfig{
			WindowDuration:     time.Minute,
			MaxSpans:           512,
			TriggerOnError:     true,
			MinTriggerInterval: time.Millisecond,
		},
	})

	cfg := config.New()
	cfg.Set("APP_NAME", "obs-flight-test")
	cfg.Set("APP_SECRET", "obs-flight-secret-key-0123456789abcdef")

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    dataDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()
	app.DelegateCSRFForPrefix("/_packs/observability/")

	// 1. Propagate W3C Baggage into 3 healthy precursor spans (dropped by 0% tail sampling!)
	bag, err := telemetry.ParseBaggage("tenant.id=globex,release.version=2026.12")
	if err != nil {
		t.Fatal(err)
	}
	reqCtx := telemetry.ContextWithBaggage(ctx, bag)
	for i := 0; i < 3; i++ {
		_, sp := pack.Tracer.Start(reqCtx, "cache.lookup")
		sp.SetTransport("cache")
		sp.SetStatus(telemetry.StatusOK, "")
		sp.End()
	}

	if pack.Tracer.Stats().StoredSpans != 0 {
		t.Fatalf("expected 0 stored spans before error, got %d", pack.Tracer.Stats().StoredSpans)
	}

	// 2. Emit 1 error span -> auto-triggers retroactive FlightSnapshot containing all 4 spans + baggage!
	_, failSpan := pack.Tracer.Start(reqCtx, "POST /v1/pay")
	failSpan.SetTransport("http")
	failSpan.SetStatus(telemetry.StatusError, "upstream timeout")
	failSpan.End()

	recSnaps := httptest.NewRecorder()
	app.Handler().ServeHTTP(recSnaps, httptest.NewRequest(http.MethodGet, "/_packs/observability/flight-snapshots", nil))
	if recSnaps.Code != http.StatusOK {
		t.Fatalf("GET /_packs/observability/flight-snapshots = %d", recSnaps.Code)
	}
	var snapPayload struct {
		RecordedSpans uint64                     `json:"recorded_spans"`
		Snapshots     []telemetry.FlightSnapshot `json:"snapshots"`
	}
	if err := json.Unmarshal(recSnaps.Body.Bytes(), &snapPayload); err != nil {
		t.Fatal(err)
	}
	if snapPayload.RecordedSpans != 4 || len(snapPayload.Snapshots) != 1 || len(snapPayload.Snapshots[0].Spans) != 4 {
		t.Fatalf("expected 4 retroactive spans in FlightSnapshot, got %+v", snapPayload)
	}
	if snapPayload.Snapshots[0].Spans[0].Attributes["baggage.tenant.id"] != "globex" {
		t.Fatalf("expected W3C baggage enrichment on retroactive span, got %+v", snapPayload.Snapshots[0].Spans[0].Attributes)
	}

	// 3. Verify GET /_packs/observability/openmetrics returns OpenMetrics 1.0 with TraceID exemplars
	recOM := httptest.NewRecorder()
	app.Handler().ServeHTTP(recOM, httptest.NewRequest(http.MethodGet, "/_packs/observability/openmetrics", nil))
	if recOM.Code != http.StatusOK || !strings.Contains(recOM.Header().Get("Content-Type"), "application/openmetrics-text") {
		t.Fatalf("unexpected openmetrics status/ct: %d %q", recOM.Code, recOM.Header().Get("Content-Type"))
	}
	omBody := recOM.Body.String()
	if !strings.Contains(omBody, `# {trace_id="`) || !strings.HasSuffix(omBody, "# EOF\n") {
		t.Fatalf("invalid OpenMetrics exemplar output:\n%s", omBody)
	}
}
