package observability

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
)

func (p *Pack) attachFlightRecorderAndExemplars(app *core.App) {
	frCfg := telemetry.FlightRecorderConfig{
		WindowDuration:        60 * time.Second,
		MaxSpans:              16384,
		TriggerOnError:        true,
		LatencySpikeThreshold: 2 * time.Second,
		MinTriggerInterval:    5 * time.Second,
	}
	if p.opts.FlightRecorder != nil {
		frCfg = *p.opts.FlightRecorder
	}
	if frCfg.AutoDumpDir == "" && strings.TrimSpace(app.DataDir) != "" {
		frCfg.AutoDumpDir = filepath.Join(app.DataDir, "flight_snapshots")
	}

	p.FlightRecorder = telemetry.NewFlightRecorder(frCfg)
	p.Exemplars = telemetry.NewExemplarHistogram("rawgo_span_duration_seconds", 512)
	p.Tracer.SetFlightRecorder(p.FlightRecorder)
	p.Tracer.SetExemplarHistogram(p.Exemplars)

	// OpenMetrics 1.0 exposition endpoint with W3C TraceID/SpanID exemplars
	app.Router.Handle(http.MethodGet, "/_packs/observability/openmetrics", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body := p.Exemplars.RenderOpenMetrics()
		w.Header().Set("Content-Type", telemetry.OpenMetricsContentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))

	// Retroactive FlightRecorder snapshot inspection & manual trigger endpoints
	app.Router.Handle(http.MethodGet, "/_packs/observability/flight-snapshots", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"recorded_spans": p.FlightRecorder.TotalRecordedSpans(),
			"snapshots":      p.FlightRecorder.Snapshots(),
		})
	}))

	app.Router.Handle(http.MethodPost, "/_packs/observability/flight-trigger", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Reason string `json:"reason"`
		}
		if r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0 {
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		snap := p.FlightRecorder.Snapshot(req.Reason)
		_ = rawhttp.JSON(w, http.StatusCreated, snap)
	}))

	// Transport-agnostic core.App operations
	app.RegisterOperation("observability.flight.snapshots", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.FlightRecorder.Snapshots(), nil
	})

	app.RegisterOperation("observability.flight.trigger", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		reason, _ := input["reason"].(string)
		return p.FlightRecorder.Snapshot(reason), nil
	})

	app.RegisterOperation("observability.openmetrics.exemplars", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.Exemplars.RenderOpenMetrics(), nil
	})
}
