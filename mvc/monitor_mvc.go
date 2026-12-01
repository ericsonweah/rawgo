package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

func (app *App) configureMonitorIntegration() error {
	memExp := monitor.NewMemoryExporter(64)
	isProd := app.Config.String("APP_ENV", "") == "production"

	mon := monitor.New(monitor.Config{
		ServiceName:            app.Config.String("APP_NAME", "RawGo Application"),
		Environment:            app.Config.String("APP_ENV", "development"),
		Sampler:                monitor.AlwaysSample(),
		SlowOperationThreshold: 250 * time.Millisecond,
		HealthTimeout:          2 * time.Second,
		EnableProfiling:        !isProd,
		ProfilerAuthorizer: func(r *http.Request) bool {
			p, ok := security.PrincipalFromContext(r.Context())
			return ok && p != nil && p.HasRole("admin")
		},
		CollectionInterval: 5 * time.Second,
		Exporter:           memExp,
	})

	// Register readiness probes backed by the MVC application's stateful subsystems
	mon.Health.RegisterProbe(monitor.ProbeConfig{
		Name:        "drain_gate",
		Kind:        monitor.ProbeKindReadiness,
		Criticality: monitor.CriticalityRequired,
		Check: func(_ context.Context) error {
			if app.Health != nil && app.Health.IsDraining() {
				return errors.New("application is draining for shutdown")
			}
			return nil
		},
	})
	if app.DB != nil {
		mon.Health.RegisterProbe(monitor.ProbeConfig{
			Name:        "store",
			Kind:        monitor.ProbeKindReadiness,
			Criticality: monitor.CriticalityRequired,
			Check:       app.DB.Ping,
		})
	}
	if app.Cache != nil {
		mon.Health.RegisterProbe(monitor.ProbeConfig{
			Name:        "cache",
			Kind:        monitor.ProbeKindReadiness,
			Criticality: monitor.CriticalityRequired,
			Check:       app.Cache.HealthCheck,
		})
	}
	if app.Redis != nil {
		mon.Health.RegisterProbe(monitor.ProbeConfig{
			Name:        "redis_engine",
			Kind:        monitor.ProbeKindReadiness,
			Criticality: monitor.CriticalityDegraded,
			Check: func(ctx context.Context) error {
				if res := app.Redis.Execute(ctx, "PING"); res.Str != "PONG" {
					return errors.New("redis engine ping failed")
				}
				return nil
			},
		})
	}

	// Register default HTTP availability and Telemetry Span SLOs
	mon.SLOs.Register(monitor.SLODefinition{
		Name:               "http_availability",
		TargetRatio:        0.999,
		LatencyThresholdMs: 500.0,
	})
	mon.SLOs.Register(monitor.SLODefinition{
		Name:               "telemetry_span_slo",
		TargetRatio:        0.99,
		LatencyThresholdMs: 500.0,
	})

	// Forward alert transitions onto the MVC Event Bus, /ws/live, app.Notifier, and app.Outbox webhooks
	mon.Alerts.OnAlert(func(evt monitor.AlertEvent) {
		app.dispatchMonitorAlertEvent(context.Background(), evt)
	})

	app.Monitor = mon
	app.MonitorExporter = memExp

	// Register reusable MVC operations for HTTP, CLI, and background jobs
	app.RegisterOperation("monitor.snapshot", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		return a.Monitor.Snapshot(ctx), nil
	})
	app.RegisterOperation("monitor.health", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		kindStr, _ := input["kind"].(string)
		rep, _ := a.Monitor.Health.Evaluate(ctx, monitor.ProbeKind(kindStr), true)
		return rep, nil
	})
	app.RegisterOperation("monitor.evaluate_alerts", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		snap := a.Monitor.Snapshot(ctx)
		return a.Monitor.Alerts.Evaluate(snap), nil
	})
	app.RegisterOperation("monitor.timeseries.record", func(_ context.Context, a *App, input map[string]any) (any, error) {
		return a.handleMonitorTimeSeriesRecordOp(input)
	})
	app.RegisterOperation("monitor.timeseries.query", func(_ context.Context, a *App, input map[string]any) (any, error) {
		return a.handleMonitorTimeSeriesQueryOp(input)
	})
	app.RegisterOperation("monitor.anomaly.detect", func(_ context.Context, a *App, input map[string]any) (any, error) {
		return a.handleMonitorAnomalyDetectOp(input)
	})
	app.RegisterOperation("monitor.alerts.register_rule", func(_ context.Context, a *App, input map[string]any) (any, error) {
		return a.handleMonitorRegisterRuleOp(input)
	})
	app.RegisterOperation("monitor.slo.status", func(_ context.Context, a *App, input map[string]any) (any, error) {
		return a.handleMonitorSLOStatusOp(input)
	})

	return nil
}

// wireTelemetryAndMonitorIntegration connects app.Telemetry completed spans into app.Monitor.TimeSeries
// and app.Monitor.SLOs, and mounts the HTTP monitoring/timeseries/anomaly/alert endpoints.
func (app *App) wireTelemetryAndMonitorIntegration() {
	if app == nil || app.Monitor == nil {
		return
	}
	if app.Telemetry != nil {
		app.Telemetry.OnSpanMetricLight(func(sample telemetry.SpanMetricSample) {
			if app.Monitor == nil || app.Monitor.TimeSeries == nil {
				return
			}
			app.Monitor.TimeSeries.Record3("telemetry.span.duration_ms", sample.TimestampMs, sample.DurationMs,
				"operation", sample.Operation,
				"service", sample.ServiceName,
				"transport", sample.Transport,
			)
			app.Monitor.TimeSeries.Record0("telemetry.span.duration_ms", sample.TimestampMs, sample.DurationMs)
			errVal := 0.0
			if sample.IsError {
				errVal = 1.0
			}
			app.Monitor.TimeSeries.Record3("telemetry.span.error_rate", sample.TimestampMs, errVal,
				"operation", sample.Operation,
				"service", sample.ServiceName,
				"transport", sample.Transport,
			)
			app.Monitor.SLOs.RecordEventAt("telemetry_span_slo", time.UnixMilli(sample.TimestampMs).UTC(), !sample.IsError, sample.DurationMs)
		})
	}
	app.registerMonitorHTTPRoutes()
}

func (app *App) dispatchMonitorAlertEvent(ctx context.Context, evt monitor.AlertEvent) {
	if app == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var span *telemetry.Span
	if app.Telemetry != nil {
		ctx, span = app.Telemetry.Start(ctx, "monitor.alert.dispatch:"+evt.RuleName,
			telemetry.WithSpanKind(telemetry.SpanKindProducer),
			telemetry.WithTransport("internal"),
			telemetry.WithOperation("monitor.alert."+string(evt.State)),
		)
		span.SetAttribute("alert.rule_name", evt.RuleName)
		span.SetAttribute("alert.severity", string(evt.Severity))
		span.SetAttribute("alert.state", string(evt.State))
		span.SetAttribute("alert.value", evt.Value)
		defer span.End()
	}

	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_monitor_alerts_total").Inc()
	}

	eventName := "monitor.alert." + string(evt.State)
	meta := map[string]any{
		"rule_name": evt.RuleName,
		"kind":      evt.Kind,
		"severity":  string(evt.Severity),
		"state":     string(evt.State),
		"metric":    evt.Metric,
		"slo_name":  evt.SLOName,
		"value":     evt.Value,
		"summary":   evt.Summary,
	}

	if app.Events != nil {
		_ = app.Events.Publish(ctx, event.Event{
			Name:     eventName,
			Source:   "monitor",
			Payload:  evt,
			Metadata: meta,
		})
	}

	// Broadcast over /ws/live and SSE
	if app.Live != nil {
		app.Live.BroadcastEvent(eventName, evt)
		_, _ = app.PublishLiveEnvelope(ctx, "monitor:alerts", eventName, evt.RuleName, evt)
	}

	// Route into app.Notifier (app.Notifications) when RouteToNotifier is enabled or recipients/channels are specified
	notifier := app.Notifier
	if notifier == nil {
		notifier = app.Notifications
	}
	shouldNotify := evt.RouteToNotifier || len(evt.NotifyRecipients) > 0 || len(evt.NotifyChannels) > 0
	if notifier != nil && shouldNotify {
		recipients := evt.NotifyRecipients
		if len(recipients) == 0 {
			recipients = []string{"ops-oncall"}
		}
		channels := evt.NotifyChannels
		if len(channels) == 0 {
			channels = []string{"in_app", "realtime"}
		}
		title := fmt.Sprintf("[%s] Alert %s: %s", strings.ToUpper(string(evt.Severity)), strings.ToUpper(string(evt.State)), evt.RuleName)
		for _, recID := range recipients {
			recID = strings.TrimSpace(recID)
			if recID == "" {
				continue
			}
			_, _ = notifier.Dispatch(ctx, notify.Notification{
				RecipientID: recID,
				Title:       title,
				Body:        evt.Summary,
				Category:    "monitor.alert",
				Channels:    channels,
				Metadata: map[string]string{
					"rule_name": evt.RuleName,
					"severity":  string(evt.Severity),
					"state":     string(evt.State),
					"kind":      evt.Kind,
					"metric":    evt.Metric,
					"slo_name":  evt.SLOName,
					"value":     strconv.FormatFloat(evt.Value, 'f', -1, 64),
				},
			})
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_monitor_alert_notifications_total").Inc()
			}
		}
	}

	// Route into app.Outbox transactional webhook mesh when RouteToOutbox is enabled or OutboxTopic is set
	shouldOutbox := evt.RouteToOutbox || strings.TrimSpace(evt.OutboxTopic) != ""
	if app.Outbox != nil && shouldOutbox {
		topic := strings.TrimSpace(evt.OutboxTopic)
		if topic == "" {
			topic = eventName
		}
		now := evt.TriggeredAt
		if now.IsZero() {
			now = time.Now().UTC()
		}
		payloadMap := map[string]any{
			"rule_name":    evt.RuleName,
			"kind":         evt.Kind,
			"severity":     string(evt.Severity),
			"state":        string(evt.State),
			"metric":       evt.Metric,
			"labels":       evt.Labels,
			"slo_name":     evt.SLOName,
			"value":        evt.Value,
			"summary":      evt.Summary,
			"triggered_at": now,
			"resolved_at":  evt.ResolvedAt,
			"annotations":  evt.Annotations,
		}
		_, _ = app.Outbox.PublishEvent(ctx, store.CDCOutboxEvent{
			Topic:     topic,
			EventName: eventName,
			Table:     "_rawgo_monitor_alerts",
			Stage:     string(evt.State),
			ModelID:   evt.RuleName,
			Model:     payloadMap,
			Payload:   payloadMap,
			CreatedAt: now,
		})
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_monitor_alert_outbox_events_total").Inc()
		}
	}
}

// TrackMonitoredOperation executes fn inside a monitored span and records operation metrics on both
// app.Monitor and app.Metrics.
func (app *App) TrackMonitoredOperation(ctx context.Context, category, name string, fn func(context.Context) error) error {
	if app.Monitor == nil {
		return fn(ctx)
	}
	return app.Monitor.TrackOperation(ctx, category, name, fn)
}

func parseLabelsFromAny(raw any) monitor.Labels {
	switch m := raw.(type) {
	case monitor.Labels:
		return m
	case map[string]string:
		return monitor.Labels(m)
	case map[string]any:
		out := make(monitor.Labels, len(m))
		for k, v := range m {
			out[k] = fmt.Sprint(v)
		}
		return out
	default:
		return nil
	}
}

func (app *App) handleMonitorTimeSeriesRecordOp(input map[string]any) (map[string]any, error) {
	if app == nil || app.Monitor == nil || app.Monitor.TimeSeries == nil {
		return nil, errors.New("monitor: timeseries engine is not initialized")
	}
	metric, _ := input["metric"].(string)
	if metric == "" {
		metric, _ = input["series"].(string)
	}
	metric = strings.TrimSpace(metric)
	if metric == "" {
		return nil, errors.New("monitor: metric name is required")
	}
	labels := parseLabelsFromAny(input["labels"])

	if rawPts, ok := input["points"].([]any); ok && len(rawPts) > 0 {
		pts := make([]monitor.TSPoint, 0, len(rawPts))
		for _, item := range rawPts {
			if pm, ok := item.(map[string]any); ok {
				ts, _ := toInt64Monitor(pm["timestamp"])
				val, _ := toFloat64Monitor(pm["value"])
				pts = append(pts, monitor.TSPoint{Timestamp: ts, Value: val})
			}
		}
		app.Monitor.TimeSeries.RecordBatch(metric, pts, labels)
	} else {
		ts, _ := toInt64Monitor(input["timestamp"])
		val, _ := toFloat64Monitor(input["value"])
		app.Monitor.TimeSeries.Record(metric, ts, val, labels)
	}
	stats, _ := app.Monitor.TimeSeries.Stats(metric, labels)
	return map[string]any{
		"ok":     true,
		"metric": metric,
		"stats":  stats,
	}, nil
}

func (app *App) handleMonitorTimeSeriesQueryOp(input map[string]any) (map[string]any, error) {
	if app == nil || app.Monitor == nil || app.Monitor.TimeSeries == nil {
		return nil, errors.New("monitor: timeseries engine is not initialized")
	}
	metric, _ := input["metric"].(string)
	if metric == "" {
		metric, _ = input["series"].(string)
	}
	metric = strings.TrimSpace(metric)
	if metric == "" {
		return map[string]any{
			"series_stats": app.Monitor.TimeSeries.AllSeriesStats(),
		}, nil
	}
	labels := parseLabelsFromAny(input["labels"])
	startTS, _ := toInt64Monitor(input["start_ts"])
	endTS, _ := toInt64Monitor(input["end_ts"])
	pts := app.Monitor.TimeSeries.Points(metric, startTS, endTS, labels)
	summary, _ := app.Monitor.TimeSeries.QueryWindow(metric, startTS, endTS, labels)
	return map[string]any{
		"metric":  metric,
		"points":  pts,
		"summary": summary,
	}, nil
}

func (app *App) handleMonitorAnomalyDetectOp(input map[string]any) (map[string]any, error) {
	if app == nil || app.Monitor == nil || app.Monitor.TimeSeries == nil {
		return nil, errors.New("monitor: timeseries engine is not initialized")
	}
	metric, _ := input["metric"].(string)
	if metric == "" {
		metric, _ = input["series"].(string)
	}
	labels := parseLabelsFromAny(input["labels"])

	rawBytes, _ := json.Marshal(input)
	var spec monitor.AnomalyDetectorSpec
	_ = json.Unmarshal(rawBytes, &spec)
	if nested, ok := input["spec"].(map[string]any); ok {
		nb, _ := json.Marshal(nested)
		_ = json.Unmarshal(nb, &spec)
	}

	var results []monitor.AnomalyResult
	if rawPts, ok := input["points"].([]any); ok && len(rawPts) > 0 {
		pts := make([]monitor.TSPoint, 0, len(rawPts))
		for _, item := range rawPts {
			if pm, ok := item.(map[string]any); ok {
				ts, _ := toInt64Monitor(pm["timestamp"])
				val, _ := toFloat64Monitor(pm["value"])
				pts = append(pts, monitor.TSPoint{Timestamp: ts, Value: val})
			}
		}
		results = monitor.DetectAnomalies(pts, spec)
	} else {
		results = app.Monitor.TimeSeries.DetectSeriesAnomalies(metric, spec, labels)
	}

	var anomalies []monitor.AnomalyResult
	for _, r := range results {
		if r.IsAnomaly {
			anomalies = append(anomalies, r)
		}
	}
	return map[string]any{
		"metric":        metric,
		"algorithm":     spec.Algorithm,
		"total_points":  len(results),
		"anomaly_count": len(anomalies),
		"anomalies":     anomalies,
		"results":       results,
	}, nil
}

func (app *App) handleMonitorRegisterRuleOp(input map[string]any) (map[string]any, error) {
	if app == nil || app.Monitor == nil {
		return nil, errors.New("monitor: engine is not initialized")
	}
	raw, _ := json.Marshal(input)
	var spec monitor.AlertRuleSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, err
	}
	if swMs, ok := toInt64Monitor(input["short_window_ms"]); ok && swMs > 0 {
		spec.ShortWindow = time.Duration(swMs) * time.Millisecond
	}
	if lwMs, ok := toInt64Monitor(input["long_window_ms"]); ok && lwMs > 0 {
		spec.LongWindow = time.Duration(lwMs) * time.Millisecond
	}
	if fdMs, ok := toInt64Monitor(input["for_duration_ms"]); ok && fdMs > 0 {
		spec.ForDuration = time.Duration(fdMs) * time.Millisecond
	}
	if cdMs, ok := toInt64Monitor(input["cooldown_ms"]); ok && cdMs > 0 {
		spec.Cooldown = time.Duration(cdMs) * time.Millisecond
	}
	if err := app.Monitor.RegisterDeclarativeRule(spec); err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":   true,
		"rule": spec.Name,
		"kind": spec.Kind,
	}, nil
}

func (app *App) handleMonitorSLORegisterOp(input map[string]any) (map[string]any, error) {
	if app == nil || app.Monitor == nil {
		return nil, errors.New("monitor: engine is not initialized")
	}
	name, _ := input["name"].(string)
	target, _ := toFloat64Monitor(input["target_ratio"])
	latMs, _ := toFloat64Monitor(input["latency_threshold_ms"])
	def := monitor.SLODefinition{
		Name:               name,
		TargetRatio:        target,
		LatencyThresholdMs: latMs,
	}
	app.Monitor.SLOs.Register(def)
	status, _ := app.Monitor.SLOs.Status(def.Name)
	return map[string]any{
		"ok":     true,
		"status": status,
	}, nil
}

func (app *App) handleMonitorSLORecordOp(input map[string]any) (map[string]any, error) {
	if app == nil || app.Monitor == nil {
		return nil, errors.New("monitor: engine is not initialized")
	}
	name, _ := input["name"].(string)
	if name == "" {
		name, _ = input["slo_name"].(string)
	}
	success := true
	if s, ok := input["success"].(bool); ok {
		success = s
	}
	durMs, _ := toFloat64Monitor(input["duration_ms"])
	count := 1
	if c, ok := toInt64Monitor(input["count"]); ok && c > 1 {
		count = int(c)
	}
	ts := time.Now().UTC()
	if tsMs, ok := toInt64Monitor(input["timestamp"]); ok && tsMs > 0 {
		ts = time.UnixMilli(tsMs).UTC()
	}
	for i := 0; i < count; i++ {
		app.Monitor.SLOs.RecordEventAt(name, ts, success, durMs)
	}
	status, _ := app.Monitor.SLOs.Status(name)
	return map[string]any{
		"ok":     true,
		"status": status,
	}, nil
}

func (app *App) handleMonitorSLOStatusOp(input map[string]any) (map[string]any, error) {
	if app == nil || app.Monitor == nil {
		return nil, errors.New("monitor: engine is not initialized")
	}
	name, _ := input["name"].(string)
	if name == "" {
		name, _ = input["slo_name"].(string)
	}
	shortWin := 5 * time.Minute
	longWin := 1 * time.Hour
	if swMs, ok := toInt64Monitor(input["short_window_ms"]); ok && swMs > 0 {
		shortWin = time.Duration(swMs) * time.Millisecond
	}
	if lwMs, ok := toInt64Monitor(input["long_window_ms"]); ok && lwMs > 0 {
		longWin = time.Duration(lwMs) * time.Millisecond
	}
	if strings.TrimSpace(name) != "" {
		st, ok := app.Monitor.SLOs.Status(name)
		br, _ := app.Monitor.SLOs.MultiWindowBurnRate(name, shortWin, longWin, time.Now().UTC())
		return map[string]any{
			"found":     ok,
			"status":    st,
			"burn_rate": br,
		}, nil
	}
	return map[string]any{
		"slos": app.Monitor.SLOs.AllStatuses(),
	}, nil
}

func (app *App) registerMonitorHTTPRoutes() {
	if app == nil || app.Router == nil {
		return
	}
	for _, prefix := range []string{"/_rawgo/monitor", "/api/monitor"} {
		app.Router.Get(prefix+"/timeseries", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			startTS, _ := strconv.ParseInt(q.Get("start_ts"), 10, 64)
			endTS, _ := strconv.ParseInt(q.Get("end_ts"), 10, 64)
			res, err := app.handleMonitorTimeSeriesQueryOp(map[string]any{
				"metric":   q.Get("metric"),
				"start_ts": startTS,
				"end_ts":   endTS,
			})
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		})
		app.Router.Post(prefix+"/timeseries/record", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			res, err := app.handleMonitorTimeSeriesRecordOp(body)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		})
		app.Router.Post(prefix+"/anomaly/detect", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			res, err := app.handleMonitorAnomalyDetectOp(body)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		})
		app.Router.Post(prefix+"/alerts/rules", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			res, err := app.handleMonitorRegisterRuleOp(body)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		})
		app.Router.Get(prefix+"/alerts/rules", func(w http.ResponseWriter, r *http.Request) {
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"rules":         app.Monitor.Alerts.ListDeclarativeRules(),
				"active_alerts": app.Monitor.Alerts.ActiveAlerts(),
				"history":       app.Monitor.Alerts.History(50),
			})
		})
		app.Router.Post(prefix+"/alerts/evaluate", func(w http.ResponseWriter, r *http.Request) {
			snap := app.Monitor.Snapshot(r.Context())
			emitted := app.Monitor.Alerts.Evaluate(snap)
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"emitted":       emitted,
				"active_alerts": app.Monitor.Alerts.ActiveAlerts(),
			})
		})
		app.Router.Post(prefix+"/slo/register", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			res, err := app.handleMonitorSLORegisterOp(body)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		})
		app.Router.Post(prefix+"/slo/record", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			res, err := app.handleMonitorSLORecordOp(body)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		})
		app.Router.Get(prefix+"/slo/status", func(w http.ResponseWriter, r *http.Request) {
			res, err := app.handleMonitorSLOStatusOp(map[string]any{
				"name": r.URL.Query().Get("name"),
			})
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		})
	}
}

func (app *App) configureMonitorUnifiedRoutes(srv *rawunified.Server) {
	if app == nil || srv == nil || app.Monitor == nil {
		return
	}

	dispatchOp := func(ctx context.Context, action string, req map[string]any) (any, error) {
		switch action {
		case "timeseries.record":
			return app.handleMonitorTimeSeriesRecordOp(req)
		case "timeseries.query":
			return app.handleMonitorTimeSeriesQueryOp(req)
		case "anomaly.detect":
			return app.handleMonitorAnomalyDetectOp(req)
		case "alerts.register_rule":
			return app.handleMonitorRegisterRuleOp(req)
		case "alerts.list":
			return map[string]any{
				"rules":         app.Monitor.Alerts.ListDeclarativeRules(),
				"active_alerts": app.Monitor.Alerts.ActiveAlerts(),
				"history":       app.Monitor.Alerts.History(50),
			}, nil
		case "alerts.evaluate":
			snap := app.Monitor.Snapshot(ctx)
			emitted := app.Monitor.Alerts.Evaluate(snap)
			return map[string]any{
				"emitted":       emitted,
				"active_alerts": app.Monitor.Alerts.ActiveAlerts(),
			}, nil
		case "slo.register":
			return app.handleMonitorSLORegisterOp(req)
		case "slo.record":
			return app.handleMonitorSLORecordOp(req)
		case "slo.status":
			return app.handleMonitorSLOStatusOp(req)
		default:
			return nil, fmt.Errorf("monitor: unsupported action %q", action)
		}
	}

	wsActions := []string{
		"timeseries.record",
		"timeseries.query",
		"anomaly.detect",
		"alerts.register_rule",
		"alerts.list",
		"alerts.evaluate",
		"slo.register",
		"slo.record",
		"slo.status",
	}

	if srv.WS() != nil {
		for _, act := range wsActions {
			action := act
			wsTopic := "monitor." + action
			srv.WS().On(wsTopic, func(c *rawunified.WSContext) error {
				var body map[string]any
				_ = c.Bind(&body)
				res, err := dispatchOp(context.Background(), action, body)
				if err != nil {
					return c.ReplyError(http.StatusBadRequest, "MONITOR_ERROR", err.Error())
				}
				return c.Reply(http.StatusOK, res)
			})
		}
	}

	for _, act := range wsActions {
		action := act
		upperRoute := "MONITOR." + strings.ToUpper(action)
		if srv.TCP() != nil {
			srv.TCP().Route(upperRoute, func(c *rawunified.TCPContext) error {
				var body map[string]any
				_ = c.Bind(&body)
				res, err := dispatchOp(context.Background(), action, body)
				if err != nil {
					return c.ReplyString(http.StatusBadRequest, err.Error())
				}
				return c.ReplyJSON(http.StatusOK, res)
			})
		}
		if srv.UDP() != nil {
			srv.UDP().Route(upperRoute, func(c *rawunified.UDPContext) error {
				c.MarkPeerVerified()
				var body map[string]any
				if len(c.Payload) > 0 {
					_ = c.BindJSON(&body)
				}
				res, err := dispatchOp(context.Background(), action, body)
				if err != nil {
					return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
				}
				return c.ReplyJSON(rawunified.UDPStatusOK, res)
			})
		}
	}
}

func toFloat64Monitor(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func toInt64Monitor(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i, err == nil
	default:
		return 0, false
	}
}
