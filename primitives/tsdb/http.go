package tsdb

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
)

const defaultMaxHTTPBodyBytes = 4 << 20 // 4 MiB

// HTTPHandler returns a standalone standard-library http.Handler exposing:
//   - POST /write            (JSON single sample or {"samples":[...]} batch)
//   - GET  /api/v1/query     (?query=...&time_ms=...)
//   - GET  /api/v1/query_range (?query=...&start_ms=...&end_ms=...&step_ms=...)
//   - GET  /metrics          (Prometheus text exposition format)
//   - GET  /stats            (typed EngineStats JSON)
func (e *Engine) HTTPHandler() http.Handler {
	mux := http.NewServeMux()

	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}

	mapEngineErr := func(err error) int {
		switch {
		case errors.Is(err, ErrInvalidMetricName), errors.Is(err, ErrPromQLSyntax), errors.Is(err, ErrInvalidRollupRule):
			return http.StatusBadRequest
		case errors.Is(err, ErrMaxSeriesExceeded):
			return http.StatusTooManyRequests
		case errors.Is(err, ErrQueryBudgetExceeded):
			return http.StatusUnprocessableEntity
		case errors.Is(err, ErrEngineClosed):
			return http.StatusServiceUnavailable
		default:
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				return http.StatusRequestEntityTooLarge
			}
			return http.StatusInternalServerError
		}
	}

	mux.HandleFunc("/write", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, defaultMaxHTTPBodyBytes)
		var payload struct {
			Metric      string            `json:"metric"`
			Labels      map[string]string `json:"labels"`
			TimestampMs int64             `json:"timestamp_ms"`
			Value       float64           `json:"value"`
			Samples     []BatchSample     `json:"samples"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeJSON(w, mapEngineErr(err), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if len(payload.Samples) > 0 {
			if err := e.IngestBatch(payload.Samples); err != nil {
				writeJSON(w, mapEngineErr(err), map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ingested": len(payload.Samples)})
			return
		}
		if err := e.Ingest(payload.Metric, payload.Labels, payload.TimestampMs, payload.Value); err != nil {
			writeJSON(w, mapEngineErr(err), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ingested": 1})
	})

	mux.HandleFunc("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		expr := r.URL.Query().Get("query")
		tsMs, _ := strconv.ParseInt(r.URL.Query().Get("time_ms"), 10, 64)
		vec, err := e.QueryInstant(expr, tsMs)
		if err != nil {
			writeJSON(w, mapEngineErr(err), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "vector": vec})
	})

	mux.HandleFunc("/api/v1/query_range", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		expr := q.Get("query")
		startMs, _ := strconv.ParseInt(q.Get("start_ms"), 10, 64)
		endMs, _ := strconv.ParseInt(q.Get("end_ms"), 10, 64)
		stepMs, _ := strconv.ParseInt(q.Get("step_ms"), 10, 64)
		mat, err := e.QueryRange(expr, startMs, endMs, stepMs)
		if err != nil {
			writeJSON(w, mapEngineErr(err), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "matrix": mat})
	})

	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		if e.closed.Load() {
			http.Error(w, ErrEngineClosed.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(e.FormatPrometheusExposition()))
	})

	mux.HandleFunc("/stats", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"stats":        e.DetailedStats(),
			"rollup_rules": e.ListRollupRules(),
		})
	})

	mux.HandleFunc("/api/v1/rollups", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rules": e.ListRollupRules()})
			return
		}
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "GET or POST required"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, defaultMaxHTTPBodyBytes)
		var payload struct {
			Rule   *RollupRule `json:"rule,omitempty"`
			UpToMs int64       `json:"up_to_ms,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeJSON(w, mapEngineErr(err), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if payload.Rule != nil {
			if err := e.RegisterRollupRule(*payload.Rule); err != nil {
				writeJSON(w, mapEngineErr(err), map[string]any{"ok": false, "error": err.Error()})
				return
			}
		}
		var matRes RollupCompactionResult
		if payload.UpToMs > 0 {
			var err error
			matRes, err = e.MaterializeRollups(payload.UpToMs)
			if err != nil {
				writeJSON(w, mapEngineErr(err), map[string]any{"ok": false, "error": err.Error()})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"rules":  e.ListRollupRules(),
			"result": matRes,
		})
	})

	mux.HandleFunc("/api/v1/compact", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
			return
		}
		rep := e.CompactChunks()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "compaction": rep})
	})

	return mux
}
