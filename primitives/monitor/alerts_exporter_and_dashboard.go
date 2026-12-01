package monitor

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SLODefinition defines a Service-Level Objective and its error budget target.
type SLODefinition struct {
	Name               string  `json:"name"`
	TargetRatio        float64 `json:"target_ratio"`         // e.g. 0.999 for 99.9%
	LatencyThresholdMs float64 `json:"latency_threshold_ms"` // optional max latency for a "good" event
}

// SLOStatus reports the current Service-Level Indicator (SLI), remaining error budget, and burn rate.
type SLOStatus struct {
	Name                      string  `json:"name"`
	TargetRatio               float64 `json:"target_ratio"`
	LatencyThresholdMs        float64 `json:"latency_threshold_ms,omitempty"`
	TotalEvents               int64   `json:"total_events"`
	GoodEvents                int64   `json:"good_events"`
	BadEvents                 int64   `json:"bad_events"`
	CurrentSLI                float64 `json:"current_sli"`
	AllowedBadEvents          float64 `json:"allowed_bad_events"`
	ErrorBudgetRemainingRatio float64 `json:"error_budget_remaining_ratio"`
	BurnRate                  float64 `json:"burn_rate"`
	Breached                  bool    `json:"breached"`
}

type sloRecord struct {
	def   SLODefinition
	total atomic.Int64
	good  atomic.Int64
	bad   atomic.Int64

	winMu   sync.Mutex
	samples []sloEventSample
}

const maxSLORecordSamples = 4096

// SLOTracker tracks Service-Level Indicators and error budgets across named objectives.
type SLOTracker struct {
	mu   sync.RWMutex
	slos map[string]*sloRecord
}

// NewSLOTracker creates an empty SLOTracker.
func NewSLOTracker() *SLOTracker {
	return &SLOTracker{
		slos: make(map[string]*sloRecord),
	}
}

// Register defines or replaces an SLODefinition.
func (st *SLOTracker) Register(def SLODefinition) {
	name := strings.TrimSpace(def.Name)
	if name == "" {
		return
	}
	if def.TargetRatio <= 0 || def.TargetRatio >= 1.0 {
		def.TargetRatio = 0.99
	}
	def.Name = name
	st.mu.Lock()
	st.slos[name] = &sloRecord{
		def:     def,
		samples: make([]sloEventSample, 0, 256),
	}
	st.mu.Unlock()
}

// RecordEvent records an operation outcome (success and durationMs) against a registered SLO.
func (st *SLOTracker) RecordEvent(name string, success bool, durationMs float64) {
	st.RecordEventAt(name, time.Now().UTC(), success, durationMs)
}

// RecordEventAt records an operation outcome at a specific timestamp against a registered SLO.
func (st *SLOTracker) RecordEventAt(name string, ts time.Time, success bool, durationMs float64) {
	st.mu.RLock()
	rec, ok := st.slos[name]
	st.mu.RUnlock()
	if !ok {
		return
	}
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	rec.total.Add(1)
	isGood := success
	if isGood && rec.def.LatencyThresholdMs > 0 && durationMs > rec.def.LatencyThresholdMs {
		isGood = false
	}
	if isGood {
		rec.good.Add(1)
	} else {
		rec.bad.Add(1)
	}

	rec.winMu.Lock()
	if len(rec.samples) >= maxSLORecordSamples {
		copy(rec.samples, rec.samples[maxSLORecordSamples/4:])
		rec.samples = rec.samples[:len(rec.samples)-maxSLORecordSamples/4]
	}
	rec.samples = append(rec.samples, sloEventSample{
		timestampMs: ts.UTC().UnixMilli(),
		good:        isGood,
	})
	rec.winMu.Unlock()
}

// BurnRateWindow computes the windowed burn rate for a named SLO over window ending at now.
func (st *SLOTracker) BurnRateWindow(name string, window time.Duration, now time.Time) (SLOBurnRateStatus, bool) {
	return st.MultiWindowBurnRate(name, window, 0, now)
}

// MultiWindowBurnRate computes short-window, long-window, and cumulative burn rates for a named SLO.
func (st *SLOTracker) MultiWindowBurnRate(name string, shortWindow, longWindow time.Duration, now time.Time) (SLOBurnRateStatus, bool) {
	st.mu.RLock()
	rec, ok := st.slos[name]
	st.mu.RUnlock()
	if !ok {
		return SLOBurnRateStatus{}, false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowMs := now.UTC().UnixMilli()
	cum := computeSLOStatus(rec)
	errBudgetFraction := 1.0 - rec.def.TargetRatio
	if errBudgetFraction <= 0 {
		errBudgetFraction = 0.001
	}

	out := SLOBurnRateStatus{
		Name:                rec.def.Name,
		TargetRatio:         rec.def.TargetRatio,
		ShortWindow:         shortWindow,
		LongWindow:          longWindow,
		CumulativeBurnRate:  cum.BurnRate,
		ErrorBudgetRemRatio: cum.ErrorBudgetRemainingRatio,
	}

	rec.winMu.Lock()
	samples := make([]sloEventSample, len(rec.samples))
	copy(samples, rec.samples)
	rec.winMu.Unlock()

	if shortWindow > 0 {
		cutoff := nowMs - shortWindow.Milliseconds()
		for _, s := range samples {
			if s.timestampMs >= cutoff && s.timestampMs <= nowMs {
				out.ShortWindowEvents++
				if !s.good {
					out.ShortWindowBad++
				}
			}
		}
		if out.ShortWindowEvents > 0 {
			badRatio := float64(out.ShortWindowBad) / float64(out.ShortWindowEvents)
			out.ShortWindowBurnRate = badRatio / errBudgetFraction
		}
	}
	if longWindow > 0 {
		cutoff := nowMs - longWindow.Milliseconds()
		for _, s := range samples {
			if s.timestampMs >= cutoff && s.timestampMs <= nowMs {
				out.LongWindowEvents++
				if !s.good {
					out.LongWindowBad++
				}
			}
		}
		if out.LongWindowEvents > 0 {
			badRatio := float64(out.LongWindowBad) / float64(out.LongWindowEvents)
			out.LongWindowBurnRate = badRatio / errBudgetFraction
		}
	}
	return out, true
}

// Status returns the current SLOStatus for a named objective.
func (st *SLOTracker) Status(name string) (SLOStatus, bool) {
	st.mu.RLock()
	rec, ok := st.slos[name]
	st.mu.RUnlock()
	if !ok {
		return SLOStatus{}, false
	}
	return computeSLOStatus(rec), true
}

// AllStatuses returns all registered SLO statuses sorted by name.
func (st *SLOTracker) AllStatuses() []SLOStatus {
	st.mu.RLock()
	names := sortedMapKeys(st.slos)
	out := make([]SLOStatus, 0, len(names))
	for _, n := range names {
		out = append(out, computeSLOStatus(st.slos[n]))
	}
	st.mu.RUnlock()
	return out
}

func computeSLOStatus(rec *sloRecord) SLOStatus {
	total := rec.total.Load()
	good := rec.good.Load()
	bad := rec.bad.Load()
	target := rec.def.TargetRatio
	errorBudgetFraction := 1.0 - target
	if errorBudgetFraction <= 0 {
		errorBudgetFraction = 0.001
	}

	if total == 0 {
		return SLOStatus{
			Name:                      rec.def.Name,
			TargetRatio:               target,
			LatencyThresholdMs:        rec.def.LatencyThresholdMs,
			CurrentSLI:                1.0,
			ErrorBudgetRemainingRatio: 1.0,
		}
	}

	sli := float64(good) / float64(total)
	allowedBad := float64(total) * errorBudgetFraction
	remainingRatio := 1.0
	if allowedBad > 0 {
		remainingRatio = (allowedBad - float64(bad)) / allowedBad
		if remainingRatio < 0 {
			remainingRatio = 0
		}
	}
	badRatio := float64(bad) / float64(total)
	burnRate := badRatio / errorBudgetFraction

	return SLOStatus{
		Name:                      rec.def.Name,
		TargetRatio:               target,
		LatencyThresholdMs:        rec.def.LatencyThresholdMs,
		TotalEvents:               total,
		GoodEvents:                good,
		BadEvents:                 bad,
		CurrentSLI:                sli,
		AllowedBadEvents:          allowedBad,
		ErrorBudgetRemainingRatio: remainingRatio,
		BurnRate:                  burnRate,
		Breached:                  sli < target,
	}
}

// AlertSeverity classifies the operational urgency of an alert.
type AlertSeverity string

const (
	SeverityInfo     AlertSeverity = "info"
	SeverityWarning  AlertSeverity = "warning"
	SeverityCritical AlertSeverity = "critical"
)

// AlertState tracks the lifecycle state of an AlertRule.
type AlertState string

const (
	StateInactive AlertState = "inactive"
	StatePending  AlertState = "pending"
	StateFiring   AlertState = "firing"
	StateResolved AlertState = "resolved"
)

// AlertRule defines a condition evaluated against a MonitorSnapshot.
type AlertRule struct {
	Name             string
	Description      string
	Kind             string
	Severity         AlertSeverity
	Metric           string
	Labels           map[string]string
	SLOName          string
	ForDuration      time.Duration
	Cooldown         time.Duration
	RouteToNotifier  bool
	NotifyChannels   []string
	NotifyRecipients []string
	RouteToOutbox    bool
	OutboxTopic      string
	Annotations      map[string]string
	Spec             *AlertRuleSpec
	Condition        func(snap MonitorSnapshot) (triggered bool, value float64, summary string)
}

// AlertEvent represents a state transition or notification emitted by the AlertEngine.
type AlertEvent struct {
	RuleName         string            `json:"rule_name"`
	Kind             string            `json:"kind,omitempty"`
	Severity         AlertSeverity     `json:"severity"`
	State            AlertState        `json:"state"`
	Metric           string            `json:"metric,omitempty"`
	Labels           map[string]string `json:"labels,omitempty"`
	SLOName          string            `json:"slo_name,omitempty"`
	Value            float64           `json:"value"`
	Summary          string            `json:"summary"`
	TriggeredAt      time.Time         `json:"triggered_at"`
	ResolvedAt       *time.Time        `json:"resolved_at,omitempty"`
	RouteToNotifier  bool              `json:"route_to_notifier,omitempty"`
	NotifyChannels   []string          `json:"notify_channels,omitempty"`
	NotifyRecipients []string          `json:"notify_recipients,omitempty"`
	RouteToOutbox    bool              `json:"route_to_outbox,omitempty"`
	OutboxTopic      string            `json:"outbox_topic,omitempty"`
	Annotations      map[string]string `json:"annotations,omitempty"`
}

func buildAlertEvent(rule AlertRule, state AlertState, val float64, summary string, triggeredAt time.Time, resolvedAt *time.Time) AlertEvent {
	return AlertEvent{
		RuleName:         rule.Name,
		Kind:             rule.Kind,
		Severity:         rule.Severity,
		State:            state,
		Metric:           rule.Metric,
		Labels:           cloneStringMap(rule.Labels),
		SLOName:          rule.SLOName,
		Value:            val,
		Summary:          summary,
		TriggeredAt:      triggeredAt,
		ResolvedAt:       resolvedAt,
		RouteToNotifier:  rule.RouteToNotifier,
		NotifyChannels:   append([]string(nil), rule.NotifyChannels...),
		NotifyRecipients: append([]string(nil), rule.NotifyRecipients...),
		RouteToOutbox:    rule.RouteToOutbox,
		OutboxTopic:      rule.OutboxTopic,
		Annotations:      cloneStringMap(rule.Annotations),
	}
}

// AlertHandler is invoked when an alert fires or resolves.
type AlertHandler func(evt AlertEvent)

type ruleEvalState struct {
	rule         AlertRule
	state        AlertState
	pendingSince time.Time
	lastNotified time.Time
	lastValue    float64
	lastSummary  string
	firingSince  time.Time
}

// AlertEngine evaluates alert rules with hold-duration timers, deduplication, cooldown suppression,
// and recovery notifications.
type AlertEngine struct {
	mu         sync.RWMutex
	rules      map[string]*ruleEvalState
	handlers   []AlertHandler
	history    []AlertEvent
	maxHistory int
	nowFn      func() time.Time
}

// NewAlertEngine creates an AlertEngine with a bounded event history.
func NewAlertEngine(maxHistory int) *AlertEngine {
	if maxHistory <= 0 {
		maxHistory = 256
	}
	return &AlertEngine{
		rules:      make(map[string]*ruleEvalState),
		history:    make([]AlertEvent, 0, maxHistory),
		maxHistory: maxHistory,
		nowFn:      func() time.Time { return time.Now().UTC() },
	}
}

// RegisterRule adds or replaces an AlertRule.
func (ae *AlertEngine) RegisterRule(rule AlertRule) {
	name := strings.TrimSpace(rule.Name)
	if name == "" || rule.Condition == nil {
		return
	}
	if rule.Severity == "" {
		rule.Severity = SeverityWarning
	}
	rule.Name = name
	ae.mu.Lock()
	ae.rules[name] = &ruleEvalState{
		rule:  rule,
		state: StateInactive,
	}
	ae.mu.Unlock()
}

// RemoveRule removes a registered alert rule by name.
func (ae *AlertEngine) RemoveRule(name string) bool {
	name = strings.TrimSpace(name)
	ae.mu.Lock()
	defer ae.mu.Unlock()
	if _, ok := ae.rules[name]; !ok {
		return false
	}
	delete(ae.rules, name)
	return true
}

// ListDeclarativeRules returns all registered declarative AlertRuleSpecs sorted by rule name.
func (ae *AlertEngine) ListDeclarativeRules() []AlertRuleSpec {
	ae.mu.RLock()
	defer ae.mu.RUnlock()
	names := sortedMapKeys(ae.rules)
	var out []AlertRuleSpec
	for _, n := range names {
		rs := ae.rules[n]
		if rs.rule.Spec != nil {
			out = append(out, *rs.rule.Spec)
		} else {
			out = append(out, AlertRuleSpec{
				Name:        rs.rule.Name,
				Description: rs.rule.Description,
				Kind:        rs.rule.Kind,
				Severity:    rs.rule.Severity,
				ForDuration: rs.rule.ForDuration,
				Cooldown:    rs.rule.Cooldown,
			})
		}
	}
	return out
}

// OnAlert registers a callback invoked whenever an alert fires or resolves.
func (ae *AlertEngine) OnAlert(fn AlertHandler) {
	if fn == nil {
		return
	}
	ae.mu.Lock()
	ae.handlers = append(ae.handlers, fn)
	ae.mu.Unlock()
}

// Evaluate checks all registered AlertRules against snap and dispatches notifications
// subject to ForDuration and Cooldown policies.
func (ae *AlertEngine) Evaluate(snap MonitorSnapshot) []AlertEvent {
	ae.mu.Lock()
	now := ae.nowFn()
	names := sortedMapKeys(ae.rules)
	var emitted []AlertEvent

	for _, name := range names {
		rs := ae.rules[name]
		triggered, val, summary := rs.rule.Condition(snap)
		rs.lastValue = val
		rs.lastSummary = summary

		if triggered {
			switch rs.state {
			case StateInactive, StateResolved:
				if rs.rule.ForDuration <= 0 {
					rs.state = StateFiring
					rs.firingSince = now
					if rs.lastNotified.IsZero() || now.Sub(rs.lastNotified) >= rs.rule.Cooldown {
						rs.lastNotified = now
						evt := buildAlertEvent(rs.rule, StateFiring, val, summary, now, nil)
						ae.appendHistoryLocked(evt)
						emitted = append(emitted, evt)
					}
				} else {
					rs.state = StatePending
					rs.pendingSince = now
				}
			case StatePending:
				if now.Sub(rs.pendingSince) >= rs.rule.ForDuration {
					rs.state = StateFiring
					rs.firingSince = now
					if rs.lastNotified.IsZero() || now.Sub(rs.lastNotified) >= rs.rule.Cooldown {
						rs.lastNotified = now
						evt := buildAlertEvent(rs.rule, StateFiring, val, summary, now, nil)
						ae.appendHistoryLocked(evt)
						emitted = append(emitted, evt)
					}
				}
			case StateFiring:
				if rs.rule.Cooldown > 0 && now.Sub(rs.lastNotified) >= rs.rule.Cooldown {
					rs.lastNotified = now
					evt := buildAlertEvent(rs.rule, StateFiring, val, summary, rs.firingSince, nil)
					ae.appendHistoryLocked(evt)
					emitted = append(emitted, evt)
				}
			}
		} else {
			if rs.state == StateFiring {
				rs.state = StateResolved
				resolvedAt := now
				evt := buildAlertEvent(rs.rule, StateResolved, val, "resolved: "+summary, rs.firingSince, &resolvedAt)
				ae.appendHistoryLocked(evt)
				emitted = append(emitted, evt)
			} else if rs.state == StatePending {
				rs.state = StateInactive
			}
		}
	}

	handlers := make([]AlertHandler, len(ae.handlers))
	copy(handlers, ae.handlers)
	ae.mu.Unlock()

	for _, evt := range emitted {
		for _, h := range handlers {
			h(evt)
		}
	}
	return emitted
}

func (ae *AlertEngine) appendHistoryLocked(evt AlertEvent) {
	if len(ae.history) >= ae.maxHistory {
		copy(ae.history, ae.history[1:])
		ae.history[len(ae.history)-1] = evt
	} else {
		ae.history = append(ae.history, evt)
	}
}

// ActiveAlerts returns all rules currently in StateFiring or StatePending.
func (ae *AlertEngine) ActiveAlerts() []AlertEvent {
	ae.mu.RLock()
	defer ae.mu.RUnlock()
	names := sortedMapKeys(ae.rules)
	var out []AlertEvent
	for _, name := range names {
		rs := ae.rules[name]
		if rs.state == StateFiring || rs.state == StatePending {
			ts := rs.firingSince
			if rs.state == StatePending {
				ts = rs.pendingSince
			}
			out = append(out, buildAlertEvent(rs.rule, rs.state, rs.lastValue, rs.lastSummary, ts, nil))
		}
	}
	return out
}

// History returns up to limit recent alert state transition events.
func (ae *AlertEngine) History(limit int) []AlertEvent {
	ae.mu.RLock()
	defer ae.mu.RUnlock()
	n := len(ae.history)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]AlertEvent, limit)
	copy(out, ae.history[n-limit:])
	return out
}

// TelemetryBatch is a self-contained monitoring export payload.
type TelemetryBatch struct {
	Service   string          `json:"service"`
	Timestamp time.Time       `json:"timestamp"`
	Snapshot  MonitorSnapshot `json:"snapshot"`
}

// Exporter is the contract for exporting monitoring snapshots to external or durable sinks.
type Exporter interface {
	Export(ctx context.Context, batch TelemetryBatch) error
}

// MemoryExporter retains exported TelemetryBatches in a bounded in-memory slice for tests and inspection.
type MemoryExporter struct {
	mu         sync.RWMutex
	maxBatches int
	batches    []TelemetryBatch
	failErr    error
}

// NewMemoryExporter creates a bounded MemoryExporter.
func NewMemoryExporter(maxBatches int) *MemoryExporter {
	if maxBatches <= 0 {
		maxBatches = 64
	}
	return &MemoryExporter{
		maxBatches: maxBatches,
		batches:    make([]TelemetryBatch, 0, maxBatches),
	}
}

// SetFailError configures the exporter to simulate export failures in tests.
func (me *MemoryExporter) SetFailError(err error) {
	me.mu.Lock()
	me.failErr = err
	me.mu.Unlock()
}

// Export appends batch to the bounded in-memory log.
func (me *MemoryExporter) Export(ctx context.Context, batch TelemetryBatch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	me.mu.Lock()
	defer me.mu.Unlock()
	if me.failErr != nil {
		return me.failErr
	}
	if len(me.batches) >= me.maxBatches {
		copy(me.batches, me.batches[1:])
		me.batches[len(me.batches)-1] = batch
	} else {
		me.batches = append(me.batches, batch)
	}
	return nil
}

// Batches returns a copy of all retained TelemetryBatches.
func (me *MemoryExporter) Batches() []TelemetryBatch {
	me.mu.RLock()
	out := make([]TelemetryBatch, len(me.batches))
	copy(out, me.batches)
	me.mu.RUnlock()
	return out
}

// JSONLinesExporter writes each TelemetryBatch as a single JSON line to an io.Writer.
type JSONLinesExporter struct {
	mu sync.Mutex
	w  io.Writer
}

// NewJSONLinesExporter wraps w in a concurrency-safe JSONLinesExporter.
func NewJSONLinesExporter(w io.Writer) *JSONLinesExporter {
	return &JSONLinesExporter{w: w}
}

// Export serializes batch as a single newline-delimited JSON record.
func (je *JSONLinesExporter) Export(ctx context.Context, batch TelemetryBatch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if je.w == nil {
		return nil
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	je.mu.Lock()
	_, err = je.w.Write(raw)
	je.mu.Unlock()
	return err
}

// HTTPWebhookExporter posts TelemetryBatch payloads to an HTTP/HTTPS endpoint with optional
// Bearer authentication and HMAC-SHA256 request signing.
type HTTPWebhookExporter struct {
	EndpointURL   string
	BearerToken   string
	SigningSecret []byte
	Client        *http.Client
}

// Export sends batch to EndpointURL and returns an error if the status code is not 2xx.
func (he *HTTPWebhookExporter) Export(ctx context.Context, batch TelemetryBatch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(he.EndpointURL) == "" {
		return errors.New("monitor: webhook exporter endpoint URL is empty")
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, he.EndpointURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if he.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+he.BearerToken)
	}
	if len(he.SigningSecret) > 0 {
		mac := hmac.New(sha256.New, he.SigningSecret)
		mac.Write(raw)
		req.Header.Set("X-RawGo-Monitor-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	client := he.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("monitor: webhook exporter returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// Config configures a unified Monitor instance.
type Config struct {
	ServiceName            string
	Environment            string
	Metrics                MetricsConfig
	Sampler                Sampler
	SlowOperationThreshold time.Duration
	HealthTimeout          time.Duration
	RuntimeHistoryLimit    int
	RuntimeThresholds      RuntimeThresholds
	EnableProfiling        bool
	ProfilerAuthorizer     func(*http.Request) bool
	CollectionInterval     time.Duration
	Exporter               Exporter
	ExportQueueSize        int
}

// MonitorSnapshot is a comprehensive, JSON-serializable operational intelligence snapshot.
type MonitorSnapshot struct {
	Service         string          `json:"service"`
	Environment     string          `json:"environment"`
	Timestamp       time.Time       `json:"timestamp"`
	Health          HealthReport    `json:"health"`
	Runtime         RuntimeSample   `json:"runtime"`
	Metrics         MetricsSnapshot `json:"metrics"`
	TimeSeriesStats []GorillaStats  `json:"timeseries_stats,omitempty"`
	SLOs            []SLOStatus     `json:"slos,omitempty"`
	ActiveAlerts    []AlertEvent    `json:"active_alerts,omitempty"`
	RecentSpans     []SpanSnapshot  `json:"recent_spans,omitempty"`
	SlowSpans       []SpanSnapshot  `json:"slow_spans,omitempty"`
	ExportedCount   int64           `json:"exported_batches_total"`
	ExportErrors    int64           `json:"export_errors_total"`
	ExportDropped   int64           `json:"export_dropped_batches_total"`
}

// Monitor is the unified RawGo monitoring, APM, metrics, tracing, health, SLO, alerting,
// profiling, and dashboard engine.
type Monitor struct {
	ServiceName string
	Environment string
	Metrics     *MetricsRegistry
	TimeSeries  *TimeSeriesDB
	Tracer      *Tracer
	Runtime     *RuntimeMonitor
	Health      *HealthManager
	Alerts      *AlertEngine
	SLOs        *SLOTracker
	Profiler    *DiagnosticProfiler

	cfg                  Config
	exportCh             chan TelemetryBatch
	exportedTotal        atomic.Int64
	exportErrors         atomic.Int64
	exportDropped        atomic.Int64
	exportDroppedCounter atomic.Pointer[Counter]
	exportErrorsCounter  atomic.Pointer[Counter]
	exportBatchesCounter atomic.Pointer[Counter]

	lifecycleMu sync.Mutex
	started     bool
	stopped     bool
	cancelFn    context.CancelFunc
	wg          sync.WaitGroup
}

// New constructs a Monitor instance without starting any background goroutines or network listeners.
func New(cfg ...Config) *Monitor {
	var c Config
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if strings.TrimSpace(c.ServiceName) == "" {
		c.ServiceName = "rawgo-service"
	}
	if strings.TrimSpace(c.Environment) == "" {
		c.Environment = "development"
	}
	if c.CollectionInterval <= 0 {
		c.CollectionInterval = 5 * time.Second
	}
	if c.ExportQueueSize <= 0 {
		c.ExportQueueSize = 32
	}

	reg := NewMetricsRegistry(c.Metrics)
	tsDB := NewTimeSeriesDB(16, 128)
	tracer := NewTracer(TracerConfig{
		Sampler:                c.Sampler,
		SlowOperationThreshold: c.SlowOperationThreshold,
	})
	rtMon := NewRuntimeMonitor(reg, c.RuntimeHistoryLimit, c.RuntimeThresholds)
	healthMgr := NewHealthManager(c.HealthTimeout)
	alertEng := NewAlertEngine(256)
	sloTracker := NewSLOTracker()
	profiler := NewDiagnosticProfiler(ProfilerConfig{
		Enabled:    c.EnableProfiling,
		Authorizer: c.ProfilerAuthorizer,
	})

	m := &Monitor{
		ServiceName: c.ServiceName,
		Environment: c.Environment,
		Metrics:     reg,
		TimeSeries:  tsDB,
		Tracer:      tracer,
		Runtime:     rtMon,
		Health:      healthMgr,
		Alerts:      alertEng,
		SLOs:        sloTracker,
		Profiler:    profiler,
		cfg:         c,
		exportCh:    make(chan TelemetryBatch, c.ExportQueueSize),
	}

	// Register default self-liveness probe
	healthMgr.RegisterProbe(ProbeConfig{
		Name:        "self",
		Kind:        ProbeKindLiveness,
		Criticality: CriticalityRequired,
		Check: func(_ context.Context) error {
			return nil
		},
	})

	return m
}

// Start launches the periodic runtime sampler, alert evaluator, and asynchronous telemetry export worker.
func (m *Monitor) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	if m.stopped {
		return errors.New("monitor: cannot restart a stopped Monitor")
	}
	if m.started {
		return nil
	}
	m.started = true

	runCtx, cancel := context.WithCancel(ctx)
	m.cancelFn = cancel

	// Take initial runtime sample immediately
	m.Runtime.Collect()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(m.cfg.CollectionInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				snap := m.Snapshot(runCtx)
				m.Alerts.Evaluate(snap)
				if m.cfg.Exporter != nil {
					m.EnqueueExport(TelemetryBatch{
						Service:   m.ServiceName,
						Timestamp: snap.Timestamp,
						Snapshot:  snap,
					})
				}
			case batch := <-m.exportCh:
				m.flushBatch(runCtx, batch)
			}
		}
	}()

	return nil
}

// EnqueueExport submits a TelemetryBatch to the bounded export queue without blocking the caller.
// If the queue is full (backpressure), ExportDropped is incremented and the batch is dropped safely.
func (m *Monitor) EnqueueExport(batch TelemetryBatch) bool {
	if m.cfg.Exporter == nil {
		return false
	}
	select {
	case m.exportCh <- batch:
		return true
	default:
		m.exportDropped.Add(1)
		c := m.exportDroppedCounter.Load()
		if c == nil {
			c = m.Metrics.Counter("monitor_export_dropped_total")
			m.exportDroppedCounter.Store(c)
		}
		c.Inc()
		return false
	}
}

// FlushExports synchronously drains all queued telemetry batches to the configured Exporter.
func (m *Monitor) FlushExports(ctx context.Context) error {
	if m.cfg.Exporter == nil {
		return nil
	}
	var lastErr error
	for {
		select {
		case batch := <-m.exportCh:
			if err := m.flushBatch(ctx, batch); err != nil {
				lastErr = err
			}
		default:
			return lastErr
		}
	}
}

func (m *Monitor) flushBatch(ctx context.Context, batch TelemetryBatch) error {
	if m.cfg.Exporter == nil {
		return nil
	}
	expCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err := m.cfg.Exporter.Export(expCtx, batch)
	cancel()
	if err != nil {
		m.exportErrors.Add(1)
		c := m.exportErrorsCounter.Load()
		if c == nil {
			c = m.Metrics.Counter("monitor_export_errors_total")
			m.exportErrorsCounter.Store(c)
		}
		c.Inc()
		return err
	}
	m.exportedTotal.Add(1)
	c := m.exportBatchesCounter.Load()
	if c == nil {
		c = m.Metrics.Counter("monitor_exported_batches_total")
		m.exportBatchesCounter.Store(c)
	}
	c.Inc()
	return nil
}

// Shutdown stops background collection and flushes any remaining queued telemetry batches before ctx expires.
func (m *Monitor) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.lifecycleMu.Lock()
	if !m.started || m.stopped {
		m.stopped = true
		m.lifecycleMu.Unlock()
		return nil
	}
	m.stopped = true
	cancel := m.cancelFn
	m.lifecycleMu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}

	_ = m.FlushExports(ctx)
	return nil
}

// Snapshot collects a current MonitorSnapshot across runtime, health, metrics, SLOs, alerts, and spans.
func (m *Monitor) Snapshot(ctx context.Context) MonitorSnapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().UTC()
	rtSample := m.Runtime.Collect()
	if m.TimeSeries != nil {
		tsMs := now.UnixMilli()
		m.TimeSeries.Record("runtime.goroutines", tsMs, float64(rtSample.Goroutines))
		m.TimeSeries.Record("runtime.heap_alloc_bytes", tsMs, float64(rtSample.HeapAllocBytes))
	}
	healthRep, _ := m.Health.Evaluate(ctx, "", true)
	var tsStats []GorillaStats
	if m.TimeSeries != nil {
		tsStats = m.TimeSeries.AllSeriesStats()
	}
	return MonitorSnapshot{
		Service:         m.ServiceName,
		Environment:     m.Environment,
		Timestamp:       now,
		Health:          healthRep,
		Runtime:         rtSample,
		Metrics:         m.Metrics.Snapshot(),
		TimeSeriesStats: tsStats,
		SLOs:            m.SLOs.AllStatuses(),
		ActiveAlerts:    m.Alerts.ActiveAlerts(),
		RecentSpans:     m.Tracer.RecentSpans(25),
		SlowSpans:       m.Tracer.SlowSpans(25),
		ExportedCount:   m.exportedTotal.Load(),
		ExportErrors:    m.exportErrors.Load(),
		ExportDropped:   m.exportDropped.Load(),
	}
}

// HTTPMiddlewareOptions customizes APM HTTP request instrumentation.
type HTTPMiddlewareOptions struct {
	RouteNormalizer func(*http.Request) string
	SLOName         string
}

type apmResponseRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *apmResponseRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *apmResponseRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

func (r *apmResponseRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *apmResponseRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

var apmRecorderPool = sync.Pool{
	New: func() any {
		return &apmResponseRecorder{}
	},
}

func httpStatusClassString(code int) string {
	switch code / 100 {
	case 1:
		return "1xx"
	case 2:
		return "2xx"
	case 3:
		return "3xx"
	case 4:
		return "4xx"
	case 5:
		return "5xx"
	default:
		return strconv.Itoa(code/100) + "xx"
	}
}

func httpStatusCodeString(code int) string {
	switch code {
	case 200:
		return "200"
	case 201:
		return "201"
	case 202:
		return "202"
	case 204:
		return "204"
	case 301:
		return "301"
	case 302:
		return "302"
	case 304:
		return "304"
	case 400:
		return "400"
	case 401:
		return "401"
	case 403:
		return "403"
	case 404:
		return "404"
	case 409:
		return "409"
	case 422:
		return "422"
	case 429:
		return "429"
	case 500:
		return "500"
	case 502:
		return "502"
	case 503:
		return "503"
	case 504:
		return "504"
	default:
		return strconv.Itoa(code)
	}
}

func isValidCorrIDMon(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\r', '\n', '\t', ' ':
			return false
		}
	}
	return true
}

func firstHeaderMon(h http.Header, k1, k2 string) string {
	if v := h[k1]; len(v) > 0 {
		return v[0]
	}
	if k2 != "" {
		if v := h[k2]; len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// HTTPMiddleware instruments HTTP requests with W3C trace propagation, correlation IDs,
// normalized route labels, latency histograms, status class counters, concurrency gauges, and SLO tracking.
func (m *Monitor) HTTPMiddleware(opts ...HTTPMiddlewareOptions) func(http.Handler) http.Handler {
	var o HTTPMiddlewareOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	type opNameKey struct {
		method string
		route  string
	}
	var inFlightGauge atomic.Pointer[Gauge]
	var respBytesCounter atomic.Pointer[Counter]
	var opNameCache sync.Map // opNameKey -> opName string
	var opNameCount atomic.Int64

	buildOpName := func(method, route string) string {
		key := opNameKey{method: method, route: route}
		if cached, ok := opNameCache.Load(key); ok {
			return cached.(string)
		}
		op := method + " " + route
		if opNameCount.Load() < 4096 {
			if _, loaded := opNameCache.LoadOrStore(key, op); !loaded {
				opNameCount.Add(1)
			}
		}
		return op
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			route := NormalizeRoutePath(r.URL.Path)
			if o.RouteNormalizer != nil {
				if custom := o.RouteNormalizer(r); custom != "" {
					route = custom
				}
			}

			rCtx := r.Context()
			wHdr := w.Header()

			corrID := CorrelationIDFromContext(rCtx)
			if !isValidCorrIDMon(corrID) {
				corrID = strings.TrimSpace(firstHeaderMon(r.Header, "X-Request-Id", "X-Request-ID"))
				if !isValidCorrIDMon(corrID) {
					corrID = strings.TrimSpace(firstHeaderMon(wHdr, "X-Request-Id", "X-Request-ID"))
				}
			}

			var incomingTC TraceContext
			var hasIncomingTC bool
			if rawTP := firstHeaderMon(r.Header, "Traceparent", "traceparent"); rawTP != "" {
				if tid, psid, fl, samp, ok := parseIncomingTraceparentFields(rawTP); ok {
					incomingTC = TraceContext{TraceID: tid, SpanID: psid, Flags: fl, Sampled: samp}
					hasIncomingTC = true
				}
			} else if existingTC, ok := TraceContextFromContext(rCtx); ok {
				incomingTC, hasIncomingTC = existingTC, true
			} else if upstreamTP := firstHeaderMon(wHdr, "Traceparent", "traceparent"); upstreamTP != "" {
				if tid, psid, fl, samp, ok := parseIncomingTraceparentFields(upstreamTP); ok {
					incomingTC = TraceContext{TraceID: tid, SpanID: psid, Flags: fl, Sampled: samp}
					hasIncomingTC = true
				}
			}

			if !isValidCorrIDMon(corrID) {
				if hasIncomingTC {
					corrID = incomingTC.TraceID
				} else {
					corrID = NewTraceID()
				}
			}

			ctx, span := m.Tracer.startSpanFast2(
				rCtx,
				corrID,
				incomingTC,
				hasIncomingTC,
				buildOpName(r.Method, route),
				SpanKindServer,
				"http.method", r.Method,
				"http.route", route,
			)
			tc := span.TraceContext()
			var hdrSlots [2]string
			hdrSlots[0] = corrID
			hdrSlots[1] = tc.Traceparent()
			wHdr["X-Request-Id"] = hdrSlots[0:1:1]
			wHdr["Traceparent"] = hdrSlots[1:2:2]

			ifg := inFlightGauge.Load()
			if ifg == nil {
				ifg = m.Metrics.Gauge("http_in_flight_requests")
				inFlightGauge.Store(ifg)
			}
			ifg.Inc()
			defer ifg.Dec()

			rec := apmRecorderPool.Get().(*apmResponseRecorder)
			rec.ResponseWriter = w
			rec.status = http.StatusOK
			rec.bytes = 0

			next.ServeHTTP(rec, r.WithContext(ctx))

			status := rec.status
			writtenBytes := rec.bytes
			rec.ResponseWriter = nil
			apmRecorderPool.Put(rec)

			durMs := float64(time.Since(start).Microseconds()) / 1000.0
			statusClass := httpStatusClassString(status)

			if span.tc.Sampled {
				span.setTrustedHTTPStatusCode(httpStatusCodeString(status))
			}
			if status >= 500 {
				span.RecordError(errors.New("http "+httpStatusCodeString(status)), "http_5xx")
			}
			span.endDiscard()

			m.Metrics.Counter3("http_requests_total", "method", r.Method, "route", route, "status_class", statusClass).Inc()
			rbc := respBytesCounter.Load()
			if rbc == nil {
				rbc = m.Metrics.Counter("http_response_bytes_total")
				respBytesCounter.Store(rbc)
			}
			rbc.Add(int64(writtenBytes))
			m.Metrics.Histogram2("http_request_duration_ms", "method", r.Method, "route", route).Observe(durMs)
			if m.TimeSeries != nil {
				m.TimeSeries.Record2("http_request_duration_ms", time.Now().UTC().UnixMilli(), durMs, "method", r.Method, "route", route)
			}

			if status >= 500 {
				m.Metrics.Counter2("http_errors_total", "class", "5xx", "route", route).Inc()
			} else if status >= 400 {
				m.Metrics.Counter2("http_errors_total", "class", "4xx", "route", route).Inc()
			}

			if o.SLOName != "" {
				m.SLOs.RecordEvent(o.SLOName, status < 500, durMs)
			}
		})
	}
}

// TrackOperation instruments a domain operation, database call, or external RPC with a Span,
// duration histogram, concurrency gauge, and error counter.
func (m *Monitor) TrackOperation(ctx context.Context, category, name string, fn func(context.Context) error) error {
	start := time.Now()
	parentTC, hasParent := TraceContextFromContext(ctx)
	corrID := CorrelationIDFromContext(ctx)
	ctx, span := m.Tracer.startSpanFast2(
		ctx, corrID, parentTC, hasParent,
		category+"."+name, SpanKindInternal,
		"operation.category", category,
		"operation.name", name,
	)
	g := m.Metrics.Gauge1("operation_in_flight", "category", category)
	g.Inc()
	defer g.Dec()

	err := fn(ctx)
	durMs := float64(time.Since(start).Microseconds()) / 1000.0

	status := "ok"
	if err != nil {
		status = "error"
		errClass := classifyError(err)
		span.RecordError(err, errClass)
		m.Metrics.Counter3("operation_errors_total", "category", category, "name", name, "class", errClass).Inc()
	}
	span.End()

	m.Metrics.Counter3("operations_total", "category", category, "name", name, "status", status).Inc()
	m.Metrics.Histogram2("operation_duration_ms", "category", category, "name", name).Observe(durMs)
	if m.TimeSeries != nil {
		m.TimeSeries.Record2("operation_duration_ms", time.Now().UTC().UnixMilli(), durMs, "category", category, "name", name)
	}
	return err
}

// TrackJob instruments a background queue worker job execution.
func (m *Monitor) TrackJob(ctx context.Context, queueName, jobType string, fn func(context.Context) error) error {
	start := time.Now()
	parentTC, hasParent := TraceContextFromContext(ctx)
	corrID := CorrelationIDFromContext(ctx)
	ctx, span := m.Tracer.startSpanFast2(
		ctx, corrID, parentTC, hasParent,
		"job."+queueName+"."+jobType, SpanKindConsumer,
		"job.queue", queueName,
		"job.type", jobType,
	)
	g := m.Metrics.Gauge1("jobs_in_flight", "queue", queueName)
	g.Inc()
	defer g.Dec()

	err := fn(ctx)
	durMs := float64(time.Since(start).Microseconds()) / 1000.0

	status := "completed"
	if err != nil {
		status = "failed"
		span.RecordError(err, classifyError(err))
	}
	span.End()

	m.Metrics.Counter3("jobs_processed_total", "queue", queueName, "type", jobType, "status", status).Inc()
	m.Metrics.Histogram2("job_duration_ms", "queue", queueName, "type", jobType).Observe(durMs)
	if m.TimeSeries != nil {
		m.TimeSeries.Record2("job_duration_ms", time.Now().UTC().UnixMilli(), durMs, "queue", queueName, "type", jobType)
	}
	return err
}

// DashboardConfig configures the optional self-hosted operational dashboard.
type DashboardConfig struct {
	Title      string
	Authorizer func(*http.Request) bool
}

// DashboardHandler returns an http.Handler serving an accessible vanilla HTML/CSS/JS
// operational dashboard (or a JSON MonitorSnapshot when `?format=json` or `Accept: application/json` is requested).
func (m *Monitor) DashboardHandler(cfg ...DashboardConfig) http.Handler {
	var c DashboardConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}
	title := strings.TrimSpace(c.Title)
	if title == "" {
		title = m.ServiceName + " — RawGo Operational Monitor"
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c.Authorizer != nil && !c.Authorizer(r) {
			http.Error(w, "401 unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		snap := m.Snapshot(r.Context())

		if r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(snap)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, renderDashboardHTML(title, snap))
	})
}

func renderDashboardHTML(title string, snap MonitorSnapshot) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">`)
	b.WriteString(`<meta name="viewport" content="width=device-width, initial-scale=1">`)
	b.WriteString(`<title>` + html.EscapeString(title) + `</title>`)
	b.WriteString(`<style>
:root { color-scheme: light dark; --bg: #0f172a; --card: #1e293b; --text: #f8fafc; --muted: #94a3b8; --ok: #22c55e; --warn: #eab308; --err: #ef4444; --border: #334155; }
body { font-family: system-ui, -apple-system, sans-serif; background: var(--bg); color: var(--text); margin: 0; padding: 1.5rem; line-height: 1.5; }
header { display: flex; justify-content: space-between; align-items: center; border-bottom: 1px solid var(--border); padding-bottom: 1rem; margin-bottom: 1.5rem; }
.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); gap: 1rem; margin-bottom: 1.5rem; }
.card { background: var(--card); border: 1px solid var(--border); border-radius: 0.5rem; padding: 1rem; }
.card h2 { font-size: 0.875rem; color: var(--muted); margin: 0 0 0.5rem 0; text-transform: uppercase; letter-spacing: 0.05em; }
.metric-val { font-size: 1.75rem; font-weight: 700; }
.badge { display: inline-block; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.75rem; font-weight: 700; text-transform: uppercase; }
.badge-healthy { background: rgba(34,197,94,0.2); color: var(--ok); }
.badge-degraded { background: rgba(234,179,8,0.2); color: var(--warn); }
.badge-unhealthy { background: rgba(239,68,68,0.2); color: var(--err); }
table { width: 100%; border-collapse: collapse; font-size: 0.875rem; }
th, td { text-align: left; padding: 0.5rem; border-bottom: 1px solid var(--border); }
th { color: var(--muted); }
</style></head><body>`)

	statusClass := "badge-healthy"
	if snap.Health.Status == StatusDegraded {
		statusClass = "badge-degraded"
	} else if snap.Health.Status == StatusUnhealthy {
		statusClass = "badge-unhealthy"
	}

	b.WriteString(`<header><div><h1>` + html.EscapeString(title) + `</h1>`)
	b.WriteString(`<small>Environment: ` + html.EscapeString(snap.Environment) + ` | Go: ` + html.EscapeString(snap.Runtime.GoVersion) + ` (` + html.EscapeString(snap.Runtime.OS+"/"+snap.Runtime.Arch) + `)</small></div>`)
	b.WriteString(`<span class="badge ` + statusClass + `" role="status">Health: ` + html.EscapeString(string(snap.Health.Status)) + `</span></header>`)

	b.WriteString(`<main><section class="grid" aria-label="Key Runtime and Traffic Indicators">`)
	fmt.Fprintf(&b, `<div class="card"><h2>Goroutines</h2><div class="metric-val" id="m-goroutines">%d</div></div>`, snap.Runtime.Goroutines)
	fmt.Fprintf(&b, `<div class="card"><h2>Heap Alloc</h2><div class="metric-val" id="m-heap">%.2f MiB</div></div>`, float64(snap.Runtime.HeapAllocBytes)/(1024*1024))
	fmt.Fprintf(&b, `<div class="card"><h2>HTTP Requests</h2><div class="metric-val" id="m-reqs">%.0f</div></div>`, snap.Metrics.Counters["http_requests_total"])
	fmt.Fprintf(&b, `<div class="card"><h2>Active Alerts</h2><div class="metric-val" id="m-alerts">%d</div></div>`, len(snap.ActiveAlerts))
	b.WriteString(`</section>`)

	// Health Components table
	b.WriteString(`<section class="card" style="margin-bottom:1.5rem" aria-label="Health Probes"><h2>Dependency & Health Probes</h2><table><thead><tr><th>Component</th><th>Kind</th><th>Criticality</th><th>Status</th><th>Duration (ms)</th></tr></thead><tbody>`)
	compNames := make([]string, 0, len(snap.Health.Components))
	for k := range snap.Health.Components {
		compNames = append(compNames, k)
	}
	sort.Strings(compNames)
	for _, name := range compNames {
		c := snap.Health.Components[name]
		fmt.Fprintf(&b, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%.2f</td></tr>`,
			html.EscapeString(c.Name),
			html.EscapeString(string(c.Kind)),
			html.EscapeString(string(c.Criticality)),
			html.EscapeString(string(c.Status)),
			c.DurationMs,
		)
	}
	b.WriteString(`</tbody></table></section></main>`)

	// Vanilla JS auto-refresh poll (progressive enhancement; page works without JS)
	b.WriteString(`<script>(function(){
  "use strict";
  setInterval(function(){
    fetch("?format=json", {headers: {"Accept": "application/json"}})
      .then(function(r){ return r.ok ? r.json() : null; })
      .then(function(d){
        if (!d || !d.runtime) return;
        var g = document.getElementById("m-goroutines");
        if (g) g.textContent = String(d.runtime.goroutines);
      }).catch(function(){});
  }, 5000);
})();</script></body></html>`)
	return b.String()
}
