package observe

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// InspectorProbeRecord captures an eBPF-style runtime probe event in the /_rawgo/inspector hub.
type InspectorProbeRecord struct {
	ID         string            `json:"id"`
	Timestamp  time.Time         `json:"timestamp"`
	Probe      string            `json:"probe"`
	Point      string            `json:"point"`
	Symbol     string            `json:"symbol"`
	TraceID    string            `json:"trace_id,omitempty"`
	SpanID     string            `json:"span_id,omitempty"`
	LatencyMs  float64           `json:"latency_ms"`
	Error      string            `json:"error,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// InspectorProfileDiffRecord captures a continuous profiler differential flamegraph in /_rawgo/inspector.
type InspectorProfileDiffRecord struct {
	ID                string    `json:"id"`
	Timestamp         time.Time `json:"timestamp"`
	ProfileType       string    `json:"profile_type"`
	BaselineID        string    `json:"baseline_id"`
	CurrentID         string    `json:"current_id"`
	TotalDelta        int64     `json:"total_delta"`
	TopRegressedStack string    `json:"top_regressed_stack,omitempty"`
	TopRegressedDelta int64     `json:"top_regressed_delta,omitempty"`
	DiffFlamegraphSVG string    `json:"diff_flamegraph_svg,omitempty"`
}

// InspectorOTLPLogRecord captures a W3C trace-correlated OpenTelemetry log entry in /_rawgo/inspector.
type InspectorOTLPLogRecord struct {
	ID           string         `json:"id"`
	Timestamp    time.Time      `json:"timestamp"`
	SeverityText string         `json:"severity_text"`
	Body         string         `json:"body"`
	TraceID      string         `json:"trace_id,omitempty"`
	SpanID       string         `json:"span_id,omitempty"`
	ServiceName  string         `json:"service_name,omitempty"`
	Attributes   map[string]any `json:"attributes,omitempty"`
}

// RootCauseSuspect represents a ranked root-cause candidate identified by automated trace/query/probe/profiler correlation.
type RootCauseSuspect struct {
	Rank        int            `json:"rank"`
	Category    string         `json:"category"` // "error_span", "slow_query", "runtime_probe", "outbox_failure", "profile_regression", "error_log"
	SourceID    string         `json:"source_id"`
	Component   string         `json:"component"`
	Confidence  float64        `json:"confidence"`
	Summary     string         `json:"summary"`
	Remediation string         `json:"remediation"`
	Evidence    map[string]any `json:"evidence,omitempty"`
}

// RootCauseReport summarizes the automated root-cause analysis for a distributed trace or recent incident window.
type RootCauseReport struct {
	TraceID           string                      `json:"trace_id"`
	AnalyzedAt        time.Time                   `json:"analyzed_at"`
	RootSpanName      string                      `json:"root_span_name,omitempty"`
	TotalDurationMs   float64                     `json:"total_duration_ms"`
	HasErrors         bool                        `json:"has_errors"`
	TopSuspect        *RootCauseSuspect           `json:"top_suspect,omitempty"`
	Suspects          []RootCauseSuspect          `json:"suspects"`
	CorrelatedQueries []QueryInspectorRecord      `json:"correlated_queries,omitempty"`
	CorrelatedProbes  []InspectorProbeRecord      `json:"correlated_probes,omitempty"`
	CorrelatedLogs    []InspectorOTLPLogRecord    `json:"correlated_logs,omitempty"`
	CorrelatedOutbox  []OutboxInspectorRecord     `json:"correlated_outbox,omitempty"`
	LatestProfileDiff *InspectorProfileDiffRecord `json:"latest_profile_diff,omitempty"`
}

// RecordProbeEvent records an eBPF-style runtime probe event in the InspectorHub.
func (h *InspectorHub) RecordProbeEvent(rec InspectorProbeRecord) InspectorProbeRecord {
	h.mu.Lock()
	if rec.ID == "" {
		rec.ID = h.nextID("probe")
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	h.probeEvents = append(h.probeEvents, rec)
	if len(h.probeEvents) > h.cfg.MaxQueries {
		h.probeEvents = h.probeEvents[len(h.probeEvents)-h.cfg.MaxQueries:]
	}
	h.mu.Unlock()
	return rec
}

// ProbeEvents returns all recorded InspectorProbeRecords (newest first).
func (h *InspectorHub) ProbeEvents() []InspectorProbeRecord {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return reverseSlice(h.probeEvents)
}

// RecordProfileDiff records a differential flamegraph snapshot in the InspectorHub.
func (h *InspectorHub) RecordProfileDiff(rec InspectorProfileDiffRecord) InspectorProfileDiffRecord {
	h.mu.Lock()
	if rec.ID == "" {
		rec.ID = h.nextID("pdiff")
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	h.profileDiffs = append(h.profileDiffs, rec)
	if len(h.profileDiffs) > 64 {
		h.profileDiffs = h.profileDiffs[len(h.profileDiffs)-64:]
	}
	h.mu.Unlock()
	return rec
}

// ProfileDiffs returns all recorded InspectorProfileDiffRecords (newest first).
func (h *InspectorHub) ProfileDiffs() []InspectorProfileDiffRecord {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return reverseSlice(h.profileDiffs)
}

// RecordOTLPLog records a W3C trace-correlated OpenTelemetry log entry in the InspectorHub.
func (h *InspectorHub) RecordOTLPLog(rec InspectorOTLPLogRecord) InspectorOTLPLogRecord {
	h.mu.Lock()
	if rec.ID == "" {
		rec.ID = h.nextID("otlp-log")
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	h.otlpLogs = append(h.otlpLogs, rec)
	if len(h.otlpLogs) > h.cfg.MaxQueries {
		h.otlpLogs = h.otlpLogs[len(h.otlpLogs)-h.cfg.MaxQueries:]
	}
	h.mu.Unlock()
	return rec
}

// OTLPLogs returns all recorded InspectorOTLPLogRecords (newest first).
func (h *InspectorHub) OTLPLogs() []InspectorOTLPLogRecord {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return reverseSlice(h.otlpLogs)
}

// CorrelateRootCause performs automated root-cause correlation across distributed trace spans,
// slow/failed Eloquent queries, eBPF-style runtime probes, OTLP error logs, CDC outbox failures,
// and continuous profiler differential flamegraphs.
func (h *InspectorHub) CorrelateRootCause(traceID string) RootCauseReport {
	cleanTraceID := strings.TrimSpace(traceID)
	snap := h.Snapshot()
	probes := h.ProbeEvents()
	diffs := h.ProfileDiffs()
	logs := h.OTLPLogs()

	var targetTrace TraceInspectorRecord
	var hasTrace bool
	if cleanTraceID != "" {
		targetTrace, hasTrace = h.TraceByID(cleanTraceID)
	} else if len(snap.Traces) > 0 {
		targetTrace = snap.Traces[0]
		cleanTraceID = targetTrace.TraceID
		hasTrace = true
	}

	rep := RootCauseReport{
		TraceID:    cleanTraceID,
		AnalyzedAt: time.Now().UTC(),
	}
	if hasTrace {
		rep.RootSpanName = targetTrace.RootSpanName
		rep.TotalDurationMs = targetTrace.DurationMs
		rep.HasErrors = targetTrace.ErrorSpans > 0
	}

	var suspects []RootCauseSuspect

	// 1. Inspect trace spans for errors and critical-path latency bottlenecks
	if hasTrace {
		totalDur := max(1.0, targetTrace.DurationMs)
		for _, sp := range targetTrace.Spans {
			isErr := strings.EqualFold(sp.Status, "ERROR") || sp.Status == "2"
			share := sp.DurationMs / totalDur
			if isErr || share >= 0.50 {
				conf := 0.65 + min(0.30, share*0.30)
				if isErr {
					conf = min(0.98, conf+0.20)
					rep.HasErrors = true
				}
				suspects = append(suspects, RootCauseSuspect{
					Category:    "error_span",
					SourceID:    sp.SpanID,
					Component:   nonEmpty(sp.ServiceName, "app") + ":" + sp.Name,
					Confidence:  math.Round(conf*100) / 100,
					Summary:     fmt.Sprintf("Span %q took %.2f ms (%.0f%% of trace) with status=%s", sp.Name, sp.DurationMs, share*100, nonEmpty(sp.Status, "OK")),
					Remediation: fmt.Sprintf("Inspect downstream operation %q and add circuit-breaking or query indexing.", sp.Name),
					Evidence: map[string]any{
						"span_id":     sp.SpanID,
						"duration_ms": sp.DurationMs,
						"status":      sp.Status,
					},
				})
			}
		}
	}

	// 2. Correlate Eloquent / store queries matching TraceID (or slow/error queries)
	for _, q := range snap.Queries {
		if (cleanTraceID != "" && q.TraceID == cleanTraceID) || (cleanTraceID == "" && (q.SlowQuery || q.Error != "")) {
			rep.CorrelatedQueries = append(rep.CorrelatedQueries, q)
			if q.SlowQuery || q.Error != "" {
				conf := 0.82
				if q.Error != "" {
					conf = 0.94
					rep.HasErrors = true
				}
				suspects = append(suspects, RootCauseSuspect{
					Category:    "slow_query",
					SourceID:    q.ID,
					Component:   "store:" + q.Table,
					Confidence:  conf,
					Summary:     fmt.Sprintf("Database %s on table %q took %.2f ms (rows=%d err=%q)", q.Operation, q.Table, q.DurationMs, q.RowCount, q.Error),
					Remediation: fmt.Sprintf("Add secondary index or compiled select plan on table %q (%s).", q.Table, q.QuerySummary),
					Evidence: map[string]any{
						"table":       q.Table,
						"duration_ms": q.DurationMs,
						"error":       q.Error,
					},
				})
			}
		}
	}

	// 3. Correlate eBPF-style runtime probes matching TraceID
	for _, p := range probes {
		if cleanTraceID == "" || p.TraceID == cleanTraceID {
			rep.CorrelatedProbes = append(rep.CorrelatedProbes, p)
			if p.Error != "" || p.LatencyMs >= h.cfg.SlowQueryThresholdMs {
				conf := 0.85
				if p.Error != "" {
					conf = 0.92
					rep.HasErrors = true
				}
				suspects = append(suspects, RootCauseSuspect{
					Category:    "runtime_probe",
					SourceID:    p.ID,
					Component:   string(p.Point) + ":" + p.Symbol,
					Confidence:  conf,
					Summary:     fmt.Sprintf("Runtime probe %s on %s recorded %.2f ms (err=%q)", p.Point, p.Symbol, p.LatencyMs, p.Error),
					Remediation: fmt.Sprintf("Reduce lock contention or I/O blocking inside %s.", p.Symbol),
					Evidence: map[string]any{
						"point":      p.Point,
						"symbol":     p.Symbol,
						"latency_ms": p.LatencyMs,
						"error":      p.Error,
					},
				})
			}
		}
	}

	// 4. Correlate OTLP error logs matching TraceID
	for _, lg := range logs {
		if cleanTraceID == "" || lg.TraceID == cleanTraceID {
			rep.CorrelatedLogs = append(rep.CorrelatedLogs, lg)
			if strings.EqualFold(lg.SeverityText, "ERROR") || strings.EqualFold(lg.SeverityText, "FATAL") {
				rep.HasErrors = true
				suspects = append(suspects, RootCauseSuspect{
					Category:    "error_log",
					SourceID:    lg.ID,
					Component:   nonEmpty(lg.ServiceName, "app"),
					Confidence:  0.88,
					Summary:     fmt.Sprintf("OTLP %s log: %s", lg.SeverityText, lg.Body),
					Remediation: "Inspect correlated span stack and error log attributes.",
					Evidence: map[string]any{
						"severity": lg.SeverityText,
						"body":     lg.Body,
						"span_id":  lg.SpanID,
					},
				})
			}
		}
	}

	// 5. Correlate CDC outbox webhook failures matching TraceID
	for _, ob := range snap.OutboxEvents {
		if (cleanTraceID != "" && ob.TraceID == cleanTraceID) || (cleanTraceID == "" && ob.Error != "") {
			rep.CorrelatedOutbox = append(rep.CorrelatedOutbox, ob)
			if ob.Error != "" || ob.Status == "dead_letter" || ob.Status == "failed" {
				rep.HasErrors = true
				suspects = append(suspects, RootCauseSuspect{
					Category:    "outbox_failure",
					SourceID:    ob.ID,
					Component:   "outbox:" + ob.Topic,
					Confidence:  0.86,
					Summary:     fmt.Sprintf("CDC Outbox delivery to %q failed (%s): %s", ob.EndpointURL, ob.Status, ob.Error),
					Remediation: "Verify downstream webhook endpoint health and replay dead-lettered outbox event.",
					Evidence: map[string]any{
						"topic":  ob.Topic,
						"status": ob.Status,
						"error":  ob.Error,
					},
				})
			}
		}
	}

	// 6. Correlate latest Continuous Profiler differential flamegraph regression
	if len(diffs) > 0 {
		latest := diffs[0]
		rep.LatestProfileDiff = &latest
		if latest.TopRegressedDelta > 0 {
			suspects = append(suspects, RootCauseSuspect{
				Category:    "profile_regression",
				SourceID:    latest.ID,
				Component:   "profiler:" + latest.ProfileType,
				Confidence:  0.79,
				Summary:     fmt.Sprintf("Continuous %s profile regression (%+d) in stack %q", latest.ProfileType, latest.TopRegressedDelta, latest.TopRegressedStack),
				Remediation: fmt.Sprintf("Optimize hot call path %q identified in differential flamegraph.", latest.TopRegressedStack),
				Evidence: map[string]any{
					"profile_type":        latest.ProfileType,
					"top_regressed_stack": latest.TopRegressedStack,
					"top_regressed_delta": latest.TopRegressedDelta,
				},
			})
		}
	}

	sort.SliceStable(suspects, func(i, j int) bool {
		if suspects[i].Confidence != suspects[j].Confidence {
			return suspects[i].Confidence > suspects[j].Confidence
		}
		return suspects[i].Category < suspects[j].Category
	})
	for i := range suspects {
		suspects[i].Rank = i + 1
	}
	rep.Suspects = suspects
	if len(suspects) > 0 {
		top := suspects[0]
		rep.TopSuspect = &top
	}
	return rep
}
