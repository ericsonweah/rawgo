package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// TSDBManager integrates primitives/tsdb v0.2.0 (word-batched Gorilla compression, smallest-first
// inverted postings intersection, optional durable RWTSWAL1 WAL + RWTSSNP1 checkpoints, and PromQL evaluator)
// with primitives/monitor and /_rawgo/inspector.
type TSDBManager struct {
	app    *App
	Engine *tsdb.Engine
	WALDir string
}

func (app *App) configureTSDBIntegration(opts Options) error {
	baseOpts := tsdb.Options{
		ChunkSize:          64,
		MaxSeries:          100_000,
		MaxSamplesPerQuery: 1_000_000,
		SyncPolicy:         tsdb.SyncAlways,
	}

	persistent := opts.EnablePersistentTSDB || strings.EqualFold(app.Config.String("TSDB_PERSISTENT", ""), "true")
	var engine *tsdb.Engine
	var walDir string
	if persistent && strings.TrimSpace(app.DataDir) != "" {
		walDir = filepath.Join(app.DataDir, "tsdb")
		baseOpts.WALDir = walDir
		opened, err := tsdb.OpenEngine(baseOpts)
		if err != nil {
			return err
		}
		engine = opened
	} else {
		engine = tsdb.NewEngineWithOptions(baseOpts)
	}

	tm := &TSDBManager{
		app:    app,
		Engine: engine,
		WALDir: walDir,
	}

	// Register process-wide monitor sample sink so monitor.EmitTSDBSample flows directly into app.TSDB
	monitor.RegisterTSDBSampleSink(func(metric string, labels map[string]string, timestampMs int64, value float64) {
		_ = engine.Ingest(metric, labels, timestampMs, value)
	})

	app.TSDB = tm
	app.registerTSDBRoutes()
	return nil
}

// Checkpoint compacts active buffers into an atomic RWTSSNP1 Gorilla block checkpoint when persistent WAL is enabled.
func (tm *TSDBManager) Checkpoint() error {
	if tm == nil || tm.Engine == nil {
		return nil
	}
	return tm.Engine.Checkpoint()
}

// Close flushes and closes any open TSDB WAL and advisory directory lock.
func (tm *TSDBManager) Close() error {
	if tm == nil || tm.Engine == nil {
		return nil
	}
	return tm.Engine.Close()
}

// Ingest appends a time-series sample into the TSDB Engine and broadcasts a live update over /ws/live.
func (tm *TSDBManager) Ingest(metric string, labels map[string]string, timestampMs int64, value float64) error {
	if timestampMs <= 0 {
		timestampMs = time.Now().UTC().UnixMilli()
	}
	if err := tm.Engine.Ingest(metric, labels, timestampMs, value); err != nil {
		return err
	}
	if tm.app != nil {
		ctx := context.Background()
		payload := map[string]any{
			"metric":       metric,
			"labels":       labels,
			"timestamp_ms": timestampMs,
			"value":        value,
		}
		if tm.app.Events != nil {
			_ = tm.app.Events.Publish(ctx, event.Event{
				Name:    "tsdb.sample_ingested",
				Payload: payload,
			})
		}
		tm.app.PublishLiveEnvelope(ctx, "tsdb", "tsdb.sample_ingested", "tsdb", payload)
	}
	return nil
}

// QueryInstant evaluates a PromQL-style instant vector query against the TSDB engine.
func (tm *TSDBManager) QueryInstant(expr string, evalTimestampMs int64) ([]tsdb.PromQLVectorSample, error) {
	return tm.Engine.QueryInstant(expr, evalTimestampMs)
}

// QueryRange evaluates a PromQL-style range matrix query over [startMs, endMs] at stepMs intervals.
func (tm *TSDBManager) QueryRange(expr string, startMs, endMs, stepMs int64) ([]tsdb.PromQLMatrixSeries, error) {
	return tm.Engine.QueryRange(expr, startMs, endMs, stepMs)
}

func (app *App) registerTSDBRoutes() {
	if app == nil || app.Router == nil || app.TSDB == nil {
		return
	}

	ingestHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Metric      string            `json:"metric"`
			Labels      map[string]string `json:"labels"`
			TimestampMs int64             `json:"timestamp_ms"`
			Value       float64           `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if err := app.TSDB.Ingest(req.Metric, req.Labels, req.TimestampMs, req.Value); err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, tsdb.ErrMaxSeriesExceeded) {
				code = http.StatusTooManyRequests
			}
			_ = rawhttp.JSON(w, code, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "stats": app.TSDB.Engine.Stats()})
	}

	queryHandler := func(w http.ResponseWriter, r *http.Request) {
		expr := r.URL.Query().Get("query")
		tsMs, _ := strconv.ParseInt(r.URL.Query().Get("time_ms"), 10, 64)
		res, err := app.TSDB.QueryInstant(expr, tsMs)
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, tsdb.ErrQueryBudgetExceeded) {
				code = http.StatusUnprocessableEntity
			}
			_ = rawhttp.JSON(w, code, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"vector": res,
			"stats":  app.TSDB.Engine.Stats(),
		})
	}

	statsHandler := func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"wal_dir": app.TSDB.WALDir,
			"stats":   app.TSDB.Engine.Stats(),
		})
	}

	metricsHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(app.TSDB.Engine.FormatPrometheusExposition()))
	}

	checkpointHandler := func(w http.ResponseWriter, _ *http.Request) {
		if err := app.TSDB.Checkpoint(); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "stats": app.TSDB.Engine.Stats()})
	}

	for _, prefix := range []string{"/_rawgo/tsdb", "/api/tsdb"} {
		app.Router.Post(prefix+"/ingest", ingestHandler)
		app.Router.Get(prefix+"/query", queryHandler)
		app.Router.Get(prefix+"/stats", statsHandler)
		app.Router.Get(prefix+"/metrics", metricsHandler)
		app.Router.Post(prefix+"/checkpoint", checkpointHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("tsdb.query", func(c *rawunified.WSContext) error {
			var req struct {
				Query  string `json:"query"`
				TimeMs int64  `json:"time_ms"`
			}
			_ = c.Bind(&req)
			vec, err := app.TSDB.QueryInstant(req.Query, req.TimeMs)
			if err != nil {
				return c.Reply(400, map[string]any{"ok": false, "error": err.Error()})
			}
			return c.Reply(200, map[string]any{"ok": true, "vector": vec})
		})
	}
}
