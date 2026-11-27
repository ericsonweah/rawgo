package mvc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// OTLPProfilerCoordinator integrates OpenTelemetry binary Protobuf/JSON OTLP ingestion & export,
// continuous CPU/heap/goroutine differential flamegraph profiling, eBPF-style runtime probes,
// and automated root-cause correlation in /_rawgo/inspector.
type OTLPProfilerCoordinator struct {
	mu       sync.RWMutex
	app      *App
	Profiler *telemetry.ContinuousProfiler
	Probes   *telemetry.RuntimeProbeTracer
	metrics  []telemetry.OTLPMetricPoint
	logs     []telemetry.OTLPLogRecord
}

func (app *App) configureOTLPAndProfilerIntegration() error {
	prof := telemetry.NewContinuousProfiler(64)
	probes := telemetry.NewRuntimeProbeTracer(512)
	coord := &OTLPProfilerCoordinator{
		app:      app,
		Profiler: prof,
		Probes:   probes,
	}

	// Automatically forward runtime probe events into app.Inspector and /ws/live
	probes.OnProbeEvent(func(ev telemetry.ProbeEvent) {
		if app.Inspector != nil {
			app.Inspector.RecordProbeEvent(observe.InspectorProbeRecord{
				ID:         ev.ID,
				Timestamp:  ev.Timestamp,
				Probe:      ev.Probe,
				Point:      string(ev.Point),
				Symbol:     ev.Symbol,
				TraceID:    ev.TraceID,
				SpanID:     ev.SpanID,
				LatencyMs:  ev.LatencyMs,
				Error:      ev.Error,
				Attributes: ev.Attributes,
			})
		}
		coord.broadcastLive("otlp.probe", map[string]any{
			"id":         ev.ID,
			"point":      ev.Point,
			"symbol":     ev.Symbol,
			"trace_id":   ev.TraceID,
			"latency_ms": ev.LatencyMs,
		})
	})

	app.OTLP = coord
	app.registerOTLPAndProfilerRoutes()
	return nil
}

// ExportTracesProtobuf exports traces in binary OTLP Protobuf wire format.
func (oc *OTLPProfilerCoordinator) ExportTracesProtobuf(traceID string) ([]byte, error) {
	return oc.app.Telemetry.ExportOTLPProtobuf(traceID)
}

// IngestTraces decodes OTLP binary Protobuf or JSON traces, ingests them into app.Telemetry,
// and synchronizes them into app.Inspector.
func (oc *OTLPProfilerCoordinator) IngestTraces(raw []byte, contentType string) (int, error) {
	n, err := oc.app.Telemetry.IngestOTLPTraces(raw, contentType)
	if err != nil {
		return 0, err
	}
	if oc.app.Inspector != nil {
		for _, sp := range oc.app.Telemetry.AllSpans() {
			oc.app.Inspector.RecordSpan(observe.InspectorSpan{
				TraceID:      sp.TraceID,
				SpanID:       sp.SpanID,
				ParentSpanID: sp.ParentSpanID,
				Name:         sp.Name,
				Kind:         string(sp.Kind),
				ServiceName:  sp.ServiceName,
				Transport:    sp.Transport,
				Status:       string(sp.Status),
				StartTime:    sp.StartTime,
				EndTime:      sp.EndTime,
				DurationMs:   sp.DurationMs,
				ErrorMessage: sp.StatusMessage,
			})
		}
	}
	return n, nil
}

// IngestMetricsProtobuf decodes and stores OTLP binary Protobuf metric points.
func (oc *OTLPProfilerCoordinator) IngestMetricsProtobuf(raw []byte) (int, error) {
	pts, err := telemetry.UnmarshalOTLPMetricsProtobuf(raw)
	if err != nil {
		return 0, err
	}
	oc.mu.Lock()
	oc.metrics = append(oc.metrics, pts...)
	oc.mu.Unlock()
	if oc.app != nil && oc.app.Monitor != nil && oc.app.Monitor.TimeSeries != nil {
		for _, pt := range pts {
			tsNano := pt.TimeUnixNano
			if tsNano <= 0 {
				tsNano = time.Now().UnixNano()
			}
			oc.app.Monitor.TimeSeries.Record(pt.Name, tsNano/1e6, pt.Value, nil)
		}
	}
	return len(pts), nil
}

// IngestLogsProtobuf decodes OTLP binary Protobuf log records and forwards them to app.Inspector.
func (oc *OTLPProfilerCoordinator) IngestLogsProtobuf(raw []byte) (int, error) {
	recs, err := telemetry.UnmarshalOTLPLogsProtobuf(raw)
	if err != nil {
		return 0, err
	}
	oc.mu.Lock()
	oc.logs = append(oc.logs, recs...)
	oc.mu.Unlock()
	if oc.app != nil && oc.app.Inspector != nil {
		for _, lg := range recs {
			ts := time.Now().UTC()
			if lg.TimeUnixNano > 0 {
				ts = time.Unix(0, lg.TimeUnixNano).UTC()
			}
			oc.app.Inspector.RecordOTLPLog(observe.InspectorOTLPLogRecord{
				Timestamp:    ts,
				SeverityText: lg.SeverityText,
				Body:         lg.Body,
				TraceID:      lg.TraceID,
				SpanID:       lg.SpanID,
				ServiceName:  lg.ServiceName,
				Attributes:   lg.Attributes,
			})
		}
	}
	return len(recs), nil
}

// CaptureProfile captures a CPU, Heap, or Goroutine profile snapshot.
func (oc *OTLPProfilerCoordinator) CaptureProfile(ptype telemetry.ProfileType, extraSamples map[string]int64) telemetry.ProfileSnapshot {
	return oc.Profiler.CaptureSnapshot(ptype, extraSamples)
}

// DiffProfiles computes a differential flamegraph between baselineID and currentID and records it in app.Inspector.
func (oc *OTLPProfilerCoordinator) DiffProfiles(baselineID, currentID string) (telemetry.ProfileDiff, string, error) {
	diff, err := oc.Profiler.DiffSnapshots(baselineID, currentID)
	if err != nil {
		return telemetry.ProfileDiff{}, "", err
	}
	svg := telemetry.RenderDiffFlamegraphSVG(diff, 1060)
	if oc.app != nil && oc.app.Inspector != nil {
		var topStack string
		var topDelta int64
		if len(diff.RegressedStacks) > 0 {
			topStack = diff.RegressedStacks[0].Stack
			topDelta = diff.RegressedStacks[0].Delta
		}
		oc.app.Inspector.RecordProfileDiff(observe.InspectorProfileDiffRecord{
			ProfileType:       string(diff.Type),
			BaselineID:        diff.BaselineID,
			CurrentID:         diff.CurrentID,
			TotalDelta:        diff.TotalDelta,
			TopRegressedStack: topStack,
			TopRegressedDelta: topDelta,
			DiffFlamegraphSVG: svg,
		})
	}
	oc.broadcastLive("profiler.diff", map[string]any{
		"baseline_id": diff.BaselineID,
		"current_id":  diff.CurrentID,
		"total_delta": diff.TotalDelta,
	})
	return diff, svg, nil
}

// EmitProbe emits an eBPF-style runtime ProbeEvent.
func (oc *OTLPProfilerCoordinator) EmitProbe(ev telemetry.ProbeEvent) (telemetry.ProbeEvent, bool) {
	return oc.Probes.Emit(ev)
}

// CorrelateRootCause performs automated root-cause analysis in /_rawgo/inspector for traceID.
func (oc *OTLPProfilerCoordinator) CorrelateRootCause(traceID string) observe.RootCauseReport {
	if oc.app == nil || oc.app.Inspector == nil {
		return observe.RootCauseReport{TraceID: traceID}
	}
	return oc.app.Inspector.CorrelateRootCause(traceID)
}

func (oc *OTLPProfilerCoordinator) broadcastLive(eventName string, payload map[string]any) {
	if oc.app == nil {
		return
	}
	if oc.app.Live != nil {
		_, _ = oc.app.PublishLiveEnvelope(context.Background(), "otlp:events", eventName, "", payload)
	}
	if oc.app.Events != nil {
		_ = oc.app.Events.Publish(context.Background(), event.Event{
			Name:    eventName,
			Source:  "otlp",
			Payload: payload,
		})
	}
}

func (app *App) registerOTLPAndProfilerRoutes() {
	if app == nil || app.Router == nil || app.OTLP == nil {
		return
	}

	tracesHandler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			traceID := strings.TrimSpace(r.URL.Query().Get("trace_id"))
			format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
			if format == "proto" || format == "protobuf" || strings.Contains(r.Header.Get("Accept"), "application/x-protobuf") {
				pb, err := app.OTLP.ExportTracesProtobuf(traceID)
				if err != nil {
					_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
					return
				}
				w.Header().Set("Content-Type", "application/x-protobuf")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(pb)
				return
			}
			rawJSON, err := app.Telemetry.ExportOTLPJSON(traceID)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(rawJSON)
			return
		}

		body, err := io.ReadAll(r.Body)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		ingested, err := app.OTLP.IngestTraces(body, r.Header.Get("Content-Type"))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "ingested_spans": ingested})
	}

	metricsHandler := func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		n, err := app.OTLP.IngestMetricsProtobuf(body)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "ingested_metrics": n})
	}

	logsHandler := func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		n, err := app.OTLP.IngestLogsProtobuf(body)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "ingested_logs": n})
	}

	captureProfileHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Type         string           `json:"type"`
			ExtraSamples map[string]int64 `json:"extra_samples"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		snap := app.OTLP.CaptureProfile(telemetry.ProfileType(req.Type), req.ExtraSamples)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "snapshot": snap})
	}

	diffProfileHandler := func(w http.ResponseWriter, r *http.Request) {
		baseID := strings.TrimSpace(r.URL.Query().Get("baseline_id"))
		if baseID == "" {
			baseID = strings.TrimSpace(r.URL.Query().Get("baseline"))
		}
		currID := strings.TrimSpace(r.URL.Query().Get("current_id"))
		if currID == "" {
			currID = strings.TrimSpace(r.URL.Query().Get("target"))
		}
		if r.Method == http.MethodPost {
			var req struct {
				BaselineID string `json:"baseline_id"`
				CurrentID  string `json:"current_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.BaselineID != "" {
				baseID = req.BaselineID
			}
			if req.CurrentID != "" {
				currID = req.CurrentID
			}
		}
		diff, svg, err := app.OTLP.DiffProfiles(baseID, currID)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if r.URL.Query().Get("format") == "svg" || strings.HasSuffix(r.URL.Path, ".svg") {
			w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(svg))
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"diff": diff,
			"svg":  svg,
		})
	}

	rcaHandler := func(w http.ResponseWriter, r *http.Request) {
		traceID := strings.TrimSpace(r.URL.Query().Get("trace_id"))
		rep := app.OTLP.CorrelateRootCause(traceID)
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}

	app.Router.Post("/v1/traces", tracesHandler)
	app.Router.Get("/v1/traces", tracesHandler)
	app.Router.Post("/v1/metrics", metricsHandler)
	app.Router.Post("/v1/logs", logsHandler)

	for _, prefix := range []string{"/_rawgo/otlp", "/api/otlp"} {
		app.Router.Post(prefix+"/traces", tracesHandler)
		app.Router.Get(prefix+"/traces", tracesHandler)
		app.Router.Post(prefix+"/metrics", metricsHandler)
		app.Router.Post(prefix+"/logs", logsHandler)
	}
	for _, prefix := range []string{"/_rawgo/profiler", "/api/profiler"} {
		app.Router.Post(prefix+"/capture", captureProfileHandler)
		app.Router.Post(prefix+"/diff", diffProfileHandler)
		app.Router.Get(prefix+"/diff", diffProfileHandler)
		app.Router.Get(prefix+"/diff.svg", diffProfileHandler)
	}
	_ = rcaHandler

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("rca.correlate", func(c *rawunified.WSContext) error {
			var req struct {
				TraceID string `json:"trace_id"`
			}
			_ = c.Bind(&req)
			rep := app.OTLP.CorrelateRootCause(req.TraceID)
			return c.Reply(200, map[string]any{"ok": true, "report": rep})
		})
		app.UnifiedServer.TCP().Route("RCA.CORRELATE", func(c *rawunified.TCPContext) error {
			var req struct {
				TraceID string `json:"trace_id"`
			}
			_ = c.Bind(&req)
			rep := app.OTLP.CorrelateRootCause(req.TraceID)
			return c.ReplyJSON(200, map[string]any{"ok": true, "report": rep})
		})
		app.UnifiedServer.UDP().Route("RCA.CORRELATE", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			var req struct {
				TraceID string `json:"trace_id"`
			}
			_ = c.BindJSON(&req)
			rep := app.OTLP.CorrelateRootCause(req.TraceID)
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "report": rep})
		})
	}
}
