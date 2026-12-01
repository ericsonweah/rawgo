package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// InspectorConfig configures the standalone Live Hot-Reload Dev Overlay,
// Interactive Query/Outbox/Agent Inspector & Time-Travel Debugger hub.
type InspectorConfig struct {
	ServiceName          string
	ConsolePath          string
	LiveWSPath           string
	MaxQueries           int
	MaxTimeTravelDiffs   int
	MaxOutboxEvents      int
	MaxAgentRuns         int
	MaxTraces            int
	MaxHotReloadEvents   int
	SlowQueryThresholdMs float64
}

func (c InspectorConfig) withDefaults() InspectorConfig {
	if strings.TrimSpace(c.ServiceName) == "" {
		c.ServiceName = "rawgo-app"
	}
	if strings.TrimSpace(c.ConsolePath) == "" {
		c.ConsolePath = "/_rawgo/inspector"
	}
	if strings.TrimSpace(c.LiveWSPath) == "" {
		c.LiveWSPath = "/ws/live"
	}
	if c.MaxQueries <= 0 {
		c.MaxQueries = 256
	}
	if c.MaxTimeTravelDiffs <= 0 {
		c.MaxTimeTravelDiffs = 256
	}
	if c.MaxOutboxEvents <= 0 {
		c.MaxOutboxEvents = 256
	}
	if c.MaxAgentRuns <= 0 {
		c.MaxAgentRuns = 128
	}
	if c.MaxTraces <= 0 {
		c.MaxTraces = 128
	}
	if c.MaxHotReloadEvents <= 0 {
		c.MaxHotReloadEvents = 128
	}
	if c.SlowQueryThresholdMs <= 0 {
		c.SlowQueryThresholdMs = 25.0
	}
	return c
}

// QueryInspectorRecord captures a single Eloquent / store query execution.
type QueryInspectorRecord struct {
	ID             string            `json:"id"`
	Timestamp      time.Time         `json:"timestamp"`
	CorrelationID  string            `json:"correlation_id,omitempty"`
	TraceID        string            `json:"trace_id,omitempty"`
	SpanID         string            `json:"span_id,omitempty"`
	TenantID       string            `json:"tenant_id,omitempty"`
	Table          string            `json:"table"`
	Operation      string            `json:"operation"`
	QuerySummary   string            `json:"query_summary"`
	OrderBy        string            `json:"order_by,omitempty"`
	Limit          int               `json:"limit,omitempty"`
	Offset         int               `json:"offset,omitempty"`
	RowCount       int               `json:"row_count"`
	DurationMs     float64           `json:"duration_ms"`
	AsOfTx         uint64            `json:"as_of_tx,omitempty"`
	AsOfTime       string            `json:"as_of_time,omitempty"`
	BlindIndexUsed bool              `json:"blind_index_used"`
	RLSEnforced    bool              `json:"rls_enforced"`
	SlowQuery      bool              `json:"slow_query"`
	Error          string            `json:"error,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// InspectorColumnDiff represents a field-by-field before/after diff in an MVCC mutation.
type InspectorColumnDiff struct {
	Column  string `json:"column"`
	Before  any    `json:"before"`
	After   any    `json:"after"`
	Changed bool   `json:"changed"`
}

// TimeTravelInspectorRecord captures an MVCC transaction mutation and column-level diff.
type TimeTravelInspectorRecord struct {
	ID             string                `json:"id"`
	TxID           uint64                `json:"tx_id"`
	FromTxID       uint64                `json:"from_tx_id,omitempty"`
	ToTxID         uint64                `json:"to_tx_id,omitempty"`
	Timestamp      time.Time             `json:"timestamp"`
	Table          string                `json:"table"`
	Operation      string                `json:"operation"`
	ModelID        string                `json:"model_id"`
	TenantID       string                `json:"tenant_id,omitempty"`
	Before         map[string]any        `json:"before,omitempty"`
	After          map[string]any        `json:"after,omitempty"`
	ColumnDiffs    []InspectorColumnDiff `json:"column_diffs"`
	ChangedCount   int                   `json:"changed_count"`
	CanRecoverToTx bool                  `json:"can_recover_to_tx"`
	TraceID        string                `json:"trace_id,omitempty"`
}

// OutboxInspectorRecord captures a transactional CDC outbox event or signed webhook delivery.
type OutboxInspectorRecord struct {
	ID              string         `json:"id"`
	OutboxID        string         `json:"outbox_id"`
	DeliveryID      string         `json:"delivery_id,omitempty"`
	Timestamp       time.Time      `json:"timestamp"`
	Topic           string         `json:"topic"`
	EventName       string         `json:"event_name"`
	Table           string         `json:"table,omitempty"`
	Stage           string         `json:"stage"`
	ModelID         string         `json:"model_id,omitempty"`
	TenantID        string         `json:"tenant_id,omitempty"`
	EndpointID      string         `json:"endpoint_id,omitempty"`
	EndpointURL     string         `json:"endpoint_url,omitempty"`
	Status          string         `json:"status"`
	Attempts        int            `json:"attempts"`
	MaxAttempts     int            `json:"max_attempts,omitempty"`
	StatusCode      int            `json:"status_code,omitempty"`
	BreakerState    string         `json:"breaker_state,omitempty"`
	DurationMs      float64        `json:"duration_ms,omitempty"`
	SignatureHeader string         `json:"signature_header,omitempty"`
	TraceID         string         `json:"trace_id,omitempty"`
	Error           string         `json:"error,omitempty"`
	Payload         map[string]any `json:"payload,omitempty"`
}

// InspectorAgentNode describes a node in an AI agent execution graph.
type InspectorAgentNode struct {
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	Next             string `json:"next,omitempty"`
	RequiresApproval bool   `json:"requires_approval,omitempty"`
	Status           string `json:"status,omitempty"`
}

// InspectorAgentStep captures a thought, tool invocation, or approval gate step in an AI agent workflow.
type InspectorAgentStep struct {
	Index          int            `json:"index"`
	Node           string         `json:"node"`
	Kind           string         `json:"kind"`
	Thought        string         `json:"thought,omitempty"`
	ToolName       string         `json:"tool_name,omitempty"`
	ToolInput      map[string]any `json:"tool_input,omitempty"`
	ToolOutput     any            `json:"tool_output,omitempty"`
	ApprovalStatus string         `json:"approval_status,omitempty"`
	DurationMs     float64        `json:"duration_ms"`
	Timestamp      time.Time      `json:"timestamp"`
	Error          string         `json:"error,omitempty"`
}

// AgentInspectorRecord captures a live AI agent execution graph and its step trace.
type AgentInspectorRecord struct {
	RunID        string               `json:"run_id"`
	GraphName    string               `json:"graph_name"`
	TenantID     string               `json:"tenant_id,omitempty"`
	Goal         string               `json:"goal,omitempty"`
	Status       string               `json:"status"`
	CurrentNode  string               `json:"current_node,omitempty"`
	StepIndex    int                  `json:"step_index"`
	CheckpointID string               `json:"checkpoint_id,omitempty"`
	TraceID      string               `json:"trace_id,omitempty"`
	Nodes        []InspectorAgentNode `json:"nodes,omitempty"`
	Steps        []InspectorAgentStep `json:"steps,omitempty"`
	FinalAnswer  string               `json:"final_answer,omitempty"`
	Error        string               `json:"error,omitempty"`
	StartedAt    time.Time            `json:"started_at"`
	UpdatedAt    time.Time            `json:"updated_at"`
	DurationMs   float64              `json:"duration_ms"`
}

// InspectorSpan captures a single W3C distributed trace span within a trace waterfall/flamegraph.
type InspectorSpan struct {
	TraceID       string            `json:"trace_id"`
	SpanID        string            `json:"span_id"`
	ParentSpanID  string            `json:"parent_span_id,omitempty"`
	Name          string            `json:"name"`
	Kind          string            `json:"kind,omitempty"`
	ServiceName   string            `json:"service_name,omitempty"`
	Transport     string            `json:"transport,omitempty"`
	Status        string            `json:"status"`
	StartTime     time.Time         `json:"start_time"`
	EndTime       time.Time         `json:"end_time"`
	DurationMs    float64           `json:"duration_ms"`
	OffsetMs      float64           `json:"offset_ms"`
	Depth         int               `json:"depth"`
	Attributes    map[string]string `json:"attributes,omitempty"`
	RawAttributes map[string]any    `json:"-"`
	ErrorMessage  string            `json:"error_message,omitempty"`
}

func formatRawInspectorAttr(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case int:
		if val >= 0 && val < len(observeSmallIntStrings) {
			return observeSmallIntStrings[val]
		}
		return strconv.Itoa(val)
	case int64:
		if val >= 0 && val < int64(len(observeSmallIntStrings)) {
			return observeSmallIntStrings[val]
		}
		return strconv.FormatInt(val, 10)
	case bool:
		if val {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

func materializeInspectorSpanAttrs(sp *InspectorSpan) {
	if sp.Attributes == nil && len(sp.RawAttributes) > 0 {
		m := make(map[string]string, len(sp.RawAttributes))
		for k, v := range sp.RawAttributes {
			m[k] = formatRawInspectorAttr(v)
		}
		sp.Attributes = m
		sp.RawAttributes = nil
	}
}

// TraceInspectorRecord captures a grouped W3C distributed trace along with its folded stack and SVG flamegraph.
type TraceInspectorRecord struct {
	TraceID       string          `json:"trace_id"`
	RootSpanName  string          `json:"root_span_name"`
	ServiceName   string          `json:"service_name"`
	Transport     string          `json:"transport,omitempty"`
	Status        string          `json:"status"`
	SpanCount     int             `json:"span_count"`
	ErrorSpans    int             `json:"error_spans"`
	DurationMs    float64         `json:"duration_ms"`
	StartedAt     time.Time       `json:"started_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	Spans         []InspectorSpan `json:"spans"`
	FoldedStacks  string          `json:"folded_stacks"`
	FlamegraphSVG string          `json:"flamegraph_svg"`
}

// HotReloadEvent describes a live template, CSS, asset, or full-page hot-reload signal.
type HotReloadEvent struct {
	ID        string    `json:"id"`
	Revision  uint64    `json:"revision"`
	Kind      string    `json:"kind"` // "template", "css", "asset", "view", "full"
	Path      string    `json:"path,omitempty"`
	ViewName  string    `json:"view_name,omitempty"`
	Timestamp time.Time `json:"timestamp"`
	Message   string    `json:"message"`
}

// InspectorSummary provides high-level counters across all 6 diagnostic categories.
type InspectorSummary struct {
	TotalQueries          int64  `json:"total_queries"`
	SlowQueries           int64  `json:"slow_queries"`
	RLSEnforcedQueries    int64  `json:"rls_enforced_queries"`
	TimeTravelQueries     int64  `json:"time_travel_queries"`
	TotalTimeTravelDiffs  int64  `json:"total_time_travel_diffs"`
	TotalOutboxEvents     int64  `json:"total_outbox_events"`
	OutboxDeadLetters     int64  `json:"outbox_dead_letters"`
	TotalAgentRuns        int64  `json:"total_agent_runs"`
	AgentPendingApprovals int64  `json:"agent_pending_approvals"`
	TotalTraces           int64  `json:"total_traces"`
	HotReloadRevision     uint64 `json:"hot_reload_revision"`
}

// InspectorSnapshot returns a point-in-time snapshot of all live inspector ring buffers.
type InspectorSnapshot struct {
	GeneratedAt     time.Time                   `json:"generated_at"`
	ServiceName     string                      `json:"service_name"`
	ConsolePath     string                      `json:"console_path"`
	LiveWSPath      string                      `json:"live_ws_path"`
	Summary         InspectorSummary            `json:"summary"`
	Queries         []QueryInspectorRecord      `json:"queries"`
	TimeTravelDiffs []TimeTravelInspectorRecord `json:"time_travel_diffs"`
	OutboxEvents    []OutboxInspectorRecord     `json:"outbox_events"`
	AgentRuns       []AgentInspectorRecord      `json:"agent_runs"`
	Traces          []TraceInspectorRecord      `json:"traces"`
	HotReloads      []HotReloadEvent            `json:"hot_reloads"`
}

// InspectorEvent represents a real-time delta emitted to subscribers (and bridged to /ws/live).
type InspectorEvent struct {
	ID         string                     `json:"id"`
	Category   string                     `json:"category"`
	Channel    string                     `json:"channel"`
	Action     string                     `json:"action"`
	Timestamp  time.Time                  `json:"timestamp"`
	Revision   uint64                     `json:"revision"`
	Summary    InspectorSummary           `json:"summary"`
	Query      *QueryInspectorRecord      `json:"query,omitempty"`
	TimeTravel *TimeTravelInspectorRecord `json:"time_travel,omitempty"`
	Outbox     *OutboxInspectorRecord     `json:"outbox,omitempty"`
	Agent      *AgentInspectorRecord      `json:"agent,omitempty"`
	Trace      *TraceInspectorRecord      `json:"trace,omitempty"`
	HotReload  *HotReloadEvent            `json:"hot_reload,omitempty"`
}

// Pluggable interactive debugger callbacks.
type (
	TimeTravelDiffProvider    func(ctx context.Context, table, modelID string, fromTx, toTx uint64) (TimeTravelInspectorRecord, error)
	TimeTravelRecoverProvider func(ctx context.Context, table, modelID string, targetTx uint64) (map[string]any, error)
	OutboxReplayProvider      func(ctx context.Context, deliveryID string) (OutboxInspectorRecord, error)
	AgentApprovalProvider     func(ctx context.Context, runID string, approved bool, reviewer, reason string) (AgentInspectorRecord, error)
)

// InspectorHub coordinates live Eloquent query capture, MVCC time-travel diffs,
// CDC outbox/webhook delivery inspection, AI agent execution graphs, W3C trace
// flamegraphs, and live hot-reload signals.
type InspectorHub struct {
	cfg InspectorConfig

	mu              sync.RWMutex
	seq             uint64
	reloadRevision  uint64
	summary         InspectorSummary
	queries         []QueryInspectorRecord
	timeTravelDiffs []TimeTravelInspectorRecord
	outboxEvents    []OutboxInspectorRecord
	agentRuns       []AgentInspectorRecord
	agentIndex      map[string]int
	traces          []TraceInspectorRecord
	traceIndex      map[string]int
	traceBaseOffset int
	traceCount      int
	freeSpanSlices  [][]InspectorSpan
	hotReloads      []HotReloadEvent
	probeEvents     []InspectorProbeRecord
	profileDiffs    []InspectorProfileDiffRecord
	otlpLogs        []InspectorOTLPLogRecord

	subMu       sync.RWMutex
	nextSubID   uint64
	subscribers map[uint64]chan InspectorEvent

	diffProvider     TimeTravelDiffProvider
	recoverProvider  TimeTravelRecoverProvider
	outboxProvider   OutboxReplayProvider
	approvalProvider AgentApprovalProvider
}

// NewInspectorHub creates a bounded, thread-safe InspectorHub.
func NewInspectorHub(cfg InspectorConfig) *InspectorHub {
	cfg = cfg.withDefaults()
	return &InspectorHub{
		cfg:         cfg,
		queries:     make([]QueryInspectorRecord, 0, cfg.MaxQueries),
		agentIndex:  make(map[string]int),
		traces:      make([]TraceInspectorRecord, cfg.MaxTraces),
		traceIndex:  make(map[string]int, cfg.MaxTraces),
		subscribers: make(map[uint64]chan InspectorEvent),
	}
}

// Config returns the hub's effective configuration.
func (h *InspectorHub) Config() InspectorConfig {
	return h.cfg
}

// HotReloadRevision returns the current hot-reload counter.
func (h *InspectorHub) HotReloadRevision() uint64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.reloadRevision
}

// SetTimeTravelDiffProvider registers an interactive MVCC two-transaction diff provider.
func (h *InspectorHub) SetTimeTravelDiffProvider(fn TimeTravelDiffProvider) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.diffProvider = fn
}

// SetTimeTravelRecoverProvider registers an interactive MVCC point-in-time recovery provider.
func (h *InspectorHub) SetTimeTravelRecoverProvider(fn TimeTravelRecoverProvider) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.recoverProvider = fn
}

// SetOutboxReplayProvider registers an interactive CDC outbox dead-letter replay provider.
func (h *InspectorHub) SetOutboxReplayProvider(fn OutboxReplayProvider) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.outboxProvider = fn
}

// SetAgentApprovalProvider registers an interactive human-in-the-loop agent approval gate provider.
func (h *InspectorHub) SetAgentApprovalProvider(fn AgentApprovalProvider) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.approvalProvider = fn
}

// Subscribe registers a real-time listener channel for InspectorEvents.
func (h *InspectorHub) Subscribe(bufSize int) (cancel func(), ch <-chan InspectorEvent) {
	if bufSize <= 0 {
		bufSize = 64
	}
	c := make(chan InspectorEvent, bufSize)
	h.subMu.Lock()
	id := atomic.AddUint64(&h.nextSubID, 1)
	h.subscribers[id] = c
	h.subMu.Unlock()

	var once sync.Once
	cancel = func() {
		once.Do(func() {
			h.subMu.Lock()
			if existing, ok := h.subscribers[id]; ok {
				delete(h.subscribers, id)
				close(existing)
			}
			h.subMu.Unlock()
		})
	}
	return cancel, c
}

// SubscriberCount returns the number of active real-time InspectorEvent subscribers.
func (h *InspectorHub) SubscriberCount() int {
	h.subMu.RLock()
	n := len(h.subscribers)
	h.subMu.RUnlock()
	return n
}

func (h *InspectorHub) broadcast(ev InspectorEvent) {
	h.subMu.RLock()
	defer h.subMu.RUnlock()
	for _, ch := range h.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (h *InspectorHub) nextID(prefix string) string {
	n := atomic.AddUint64(&h.seq, 1)
	var buf [32]byte
	b := append(buf[:0], prefix...)
	b = append(b, '-')
	b = strconv.AppendUint(b, n, 10)
	return string(b)
}

// RecordQuery records an Eloquent or store query in the bounded ring buffer and broadcasts it.
func (h *InspectorHub) RecordQuery(rec QueryInspectorRecord) QueryInspectorRecord {
	h.mu.Lock()
	if rec.ID == "" {
		rec.ID = h.nextID("qry")
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	if rec.DurationMs >= h.cfg.SlowQueryThresholdMs {
		rec.SlowQuery = true
	}
	if rec.QuerySummary == "" {
		rec.QuerySummary = buildQuerySummary(rec)
	}
	if len(rec.Metadata) > 0 {
		cloned := make(map[string]string, len(rec.Metadata))
		for k, v := range rec.Metadata {
			cloned[k] = v
		}
		rec.Metadata = cloned
	}

	h.summary.TotalQueries++
	if rec.SlowQuery {
		h.summary.SlowQueries++
	}
	if rec.RLSEnforced || rec.TenantID != "" {
		rec.RLSEnforced = true
		h.summary.RLSEnforcedQueries++
	}
	if rec.AsOfTx > 0 || rec.AsOfTime != "" {
		h.summary.TimeTravelQueries++
	}

	h.queries = appendBounded(h.queries, rec, h.cfg.MaxQueries)
	summary := h.summary
	rev := h.reloadRevision
	h.mu.Unlock()

	cp := rec
	h.broadcast(InspectorEvent{
		ID:        h.nextID("iev"),
		Category:  "query",
		Channel:   "inspector:queries",
		Action:    "query.recorded",
		Timestamp: rec.Timestamp,
		Revision:  rev,
		Summary:   summary,
		Query:     &cp,
	})
	return rec
}

func buildQuerySummary(rec QueryInspectorRecord) string {
	var b strings.Builder
	op := strings.ToUpper(strings.TrimSpace(rec.Operation))
	if op == "" {
		op = "SELECT"
	}
	b.WriteString(op)
	b.WriteString(" ")
	if rec.Table != "" {
		b.WriteString(rec.Table)
	} else {
		b.WriteString("*")
	}
	if rec.TenantID != "" {
		b.WriteString(" [tenant=")
		b.WriteString(rec.TenantID)
		b.WriteString("]")
	}
	if rec.AsOfTx > 0 {
		b.WriteString(fmt.Sprintf(" AS OF TX %d", rec.AsOfTx))
	} else if rec.AsOfTime != "" {
		b.WriteString(" AS OF TIME ")
		b.WriteString(rec.AsOfTime)
	}
	if rec.OrderBy != "" {
		b.WriteString(" ORDER BY ")
		b.WriteString(rec.OrderBy)
	}
	if rec.Limit > 0 {
		b.WriteString(fmt.Sprintf(" LIMIT %d", rec.Limit))
	}
	if rec.Offset > 0 {
		b.WriteString(fmt.Sprintf(" OFFSET %d", rec.Offset))
	}
	return b.String()
}

// ComputeTimeTravelDiff computes a deterministic column-by-column diff between two row snapshots.
func ComputeTimeTravelDiff(table, modelID string, txID uint64, operation string, before, after map[string]any) TimeTravelInspectorRecord {
	keysMap := make(map[string]struct{}, len(before)+len(after))
	for k := range before {
		keysMap[k] = struct{}{}
	}
	for k := range after {
		keysMap[k] = struct{}{}
	}
	keys := make([]string, 0, len(keysMap))
	for k := range keysMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	diffs := make([]InspectorColumnDiff, 0, len(keys))
	changedCount := 0
	var tenantID string
	for _, k := range keys {
		bv := before[k]
		av := after[k]
		changed := !reflect.DeepEqual(bv, av)
		if changed {
			changedCount++
		}
		if strings.EqualFold(k, "tenant_id") || strings.EqualFold(k, "TenantID") {
			if s, ok := av.(string); ok && s != "" {
				tenantID = s
			} else if s, ok := bv.(string); ok && s != "" {
				tenantID = s
			}
		}
		diffs = append(diffs, InspectorColumnDiff{
			Column:  k,
			Before:  bv,
			After:   av,
			Changed: changed,
		})
	}

	return TimeTravelInspectorRecord{
		TxID:           txID,
		ToTxID:         txID,
		Timestamp:      time.Now().UTC(),
		Table:          table,
		Operation:      operation,
		ModelID:        modelID,
		TenantID:       tenantID,
		Before:         cloneMapAny(before),
		After:          cloneMapAny(after),
		ColumnDiffs:    diffs,
		ChangedCount:   changedCount,
		CanRecoverToTx: txID > 0 && modelID != "",
	}
}

// RecordTimeTravelDiff records an MVCC transaction diff in the ring buffer and broadcasts it.
func (h *InspectorHub) RecordTimeTravelDiff(rec TimeTravelInspectorRecord) TimeTravelInspectorRecord {
	h.mu.Lock()
	if rec.ID == "" {
		rec.ID = h.nextID("tt")
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	if len(rec.ColumnDiffs) == 0 && (len(rec.Before) > 0 || len(rec.After) > 0) {
		computed := ComputeTimeTravelDiff(rec.Table, rec.ModelID, rec.TxID, rec.Operation, rec.Before, rec.After)
		rec.ColumnDiffs = computed.ColumnDiffs
		rec.ChangedCount = computed.ChangedCount
		if rec.TenantID == "" {
			rec.TenantID = computed.TenantID
		}
	} else {
		changed := 0
		for _, d := range rec.ColumnDiffs {
			if d.Changed {
				changed++
			}
		}
		rec.ChangedCount = changed
	}
	if rec.TxID > 0 && rec.ModelID != "" {
		rec.CanRecoverToTx = true
	}

	h.summary.TotalTimeTravelDiffs++
	h.timeTravelDiffs = appendBounded(h.timeTravelDiffs, rec, h.cfg.MaxTimeTravelDiffs)
	summary := h.summary
	rev := h.reloadRevision
	h.mu.Unlock()

	cp := rec
	h.broadcast(InspectorEvent{
		ID:         h.nextID("iev"),
		Category:   "timetravel",
		Channel:    "inspector:timetravel",
		Action:     "timetravel.diff_recorded",
		Timestamp:  rec.Timestamp,
		Revision:   rev,
		Summary:    summary,
		TimeTravel: &cp,
	})
	return rec
}

// RecordOutboxEvent records a transactional CDC outbox event or webhook delivery.
func (h *InspectorHub) RecordOutboxEvent(rec OutboxInspectorRecord) OutboxInspectorRecord {
	h.mu.Lock()
	if rec.ID == "" {
		rec.ID = h.nextID("obx")
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	if rec.Payload != nil {
		rec.Payload = cloneMapAny(rec.Payload)
	}
	h.summary.TotalOutboxEvents++
	if strings.EqualFold(rec.Status, "dead_letter") || strings.EqualFold(rec.Stage, "dead_letter") {
		h.summary.OutboxDeadLetters++
	}
	h.outboxEvents = appendBounded(h.outboxEvents, rec, h.cfg.MaxOutboxEvents)
	summary := h.summary
	rev := h.reloadRevision
	h.mu.Unlock()

	cp := rec
	h.broadcast(InspectorEvent{
		ID:        h.nextID("iev"),
		Category:  "outbox",
		Channel:   "inspector:outbox",
		Action:    "outbox." + strings.ToLower(nonEmpty(rec.Stage, "recorded")),
		Timestamp: rec.Timestamp,
		Revision:  rev,
		Summary:   summary,
		Outbox:    &cp,
	})
	return rec
}

// RecordAgentRun inserts or updates an AI agent workflow execution record and broadcasts it.
func (h *InspectorHub) RecordAgentRun(rec AgentInspectorRecord) AgentInspectorRecord {
	h.mu.Lock()
	if rec.RunID == "" {
		rec.RunID = h.nextID("run")
	}
	now := time.Now().UTC()
	if rec.StartedAt.IsZero() {
		rec.StartedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	if rec.StepIndex == 0 && len(rec.Steps) > 0 {
		rec.StepIndex = len(rec.Steps)
	}

	if idx, ok := h.agentIndex[rec.RunID]; ok && idx >= 0 && idx < len(h.agentRuns) {
		prev := h.agentRuns[idx]
		if len(rec.Nodes) == 0 {
			rec.Nodes = prev.Nodes
		}
		if len(rec.Steps) == 0 {
			rec.Steps = prev.Steps
		}
		if rec.Goal == "" {
			rec.Goal = prev.Goal
		}
		if rec.TenantID == "" {
			rec.TenantID = prev.TenantID
		}
		h.agentRuns[idx] = rec
	} else {
		h.summary.TotalAgentRuns++
		if len(h.agentRuns) >= h.cfg.MaxAgentRuns {
			evicted := h.agentRuns[0].RunID
			delete(h.agentIndex, evicted)
			copy(h.agentRuns, h.agentRuns[1:])
			h.agentRuns[len(h.agentRuns)-1] = AgentInspectorRecord{}
			h.agentRuns = h.agentRuns[:len(h.agentRuns)-1]
			for i := range h.agentRuns {
				h.agentIndex[h.agentRuns[i].RunID] = i
			}
		}
		h.agentIndex[rec.RunID] = len(h.agentRuns)
		h.agentRuns = append(h.agentRuns, rec)
	}

	pending := int64(0)
	for _, r := range h.agentRuns {
		if strings.EqualFold(r.Status, "waiting_approval") || strings.EqualFold(r.Status, "pending_approval") {
			pending++
		}
	}
	h.summary.AgentPendingApprovals = pending
	summary := h.summary
	rev := h.reloadRevision
	h.mu.Unlock()

	cp := rec
	h.broadcast(InspectorEvent{
		ID:        h.nextID("iev"),
		Category:  "agent",
		Channel:   "inspector:agents",
		Action:    "agent.updated",
		Timestamp: rec.UpdatedAt,
		Revision:  rev,
		Summary:   summary,
		Agent:     &cp,
	})
	return rec
}

// RecordAgentStep appends a single step to an AI agent run (creating the run if needed) and broadcasts it.
func (h *InspectorHub) RecordAgentStep(runID, graphName, tenantID, status string, step InspectorAgentStep) AgentInspectorRecord {
	h.mu.Lock()
	if runID == "" {
		runID = h.nextID("run")
	}
	if step.Timestamp.IsZero() {
		step.Timestamp = time.Now().UTC()
	}
	var rec AgentInspectorRecord
	if idx, ok := h.agentIndex[runID]; ok && idx >= 0 && idx < len(h.agentRuns) {
		rec = h.agentRuns[idx]
	} else {
		rec = AgentInspectorRecord{
			RunID:     runID,
			GraphName: nonEmpty(graphName, "default-agent"),
			TenantID:  tenantID,
			StartedAt: step.Timestamp,
		}
	}
	if graphName != "" {
		rec.GraphName = graphName
	}
	if tenantID != "" {
		rec.TenantID = tenantID
	}
	if status != "" {
		rec.Status = status
	}
	if step.Index <= 0 {
		step.Index = len(rec.Steps) + 1
	}
	rec.Steps = append(rec.Steps, step)
	rec.CurrentNode = step.Node
	rec.StepIndex = len(rec.Steps)
	rec.UpdatedAt = step.Timestamp
	rec.DurationMs += step.DurationMs
	h.mu.Unlock()

	return h.RecordAgentRun(rec)
}

func (h *InspectorHub) normalizeSpan(span InspectorSpan) InspectorSpan {
	if span.TraceID == "" {
		span.TraceID = h.nextID("trace")
	}
	if span.SpanID == "" {
		span.SpanID = h.nextID("span")
	}
	if span.StartTime.IsZero() {
		span.StartTime = time.Now().UTC()
	}
	if span.EndTime.IsZero() {
		if span.DurationMs > 0 {
			span.EndTime = span.StartTime.Add(time.Duration(span.DurationMs * float64(time.Millisecond)))
		} else {
			span.EndTime = span.StartTime.Add(time.Millisecond)
			span.DurationMs = 1.0
		}
	}
	if span.DurationMs <= 0 {
		d := span.EndTime.Sub(span.StartTime).Seconds() * 1000.0
		if d <= 0 {
			d = 0.25
		}
		span.DurationMs = d
	}
	if span.Status == "" {
		span.Status = "OK"
	}
	if span.ServiceName == "" {
		span.ServiceName = h.cfg.ServiceName
	}
	return span
}

func (h *InspectorHub) traceSlotLocked(logIdx int) (int, bool) {
	if logIdx < h.traceBaseOffset || logIdx >= h.traceBaseOffset+h.traceCount || h.cfg.MaxTraces <= 0 {
		return -1, false
	}
	return logIdx % h.cfg.MaxTraces, true
}

func (h *InspectorHub) appendNewTraceLocked(rec TraceInspectorRecord, recycleEvictedSpans bool) {
	h.summary.TotalTraces++
	if h.traceCount < h.cfg.MaxTraces {
		logIdx := h.traceBaseOffset + h.traceCount
		phys := logIdx % h.cfg.MaxTraces
		h.traces[phys] = rec
		h.traceIndex[rec.TraceID] = logIdx
		h.traceCount++
		return
	}
	oldestPhys := h.traceBaseOffset % h.cfg.MaxTraces
	evicted := h.traces[oldestPhys]
	delete(h.traceIndex, evicted.TraceID)
	if recycleEvictedSpans && cap(evicted.Spans) >= 1 && cap(evicted.Spans) <= 8 && len(h.freeSpanSlices) < 512 {
		clear(evicted.Spans)
		h.freeSpanSlices = append(h.freeSpanSlices, evicted.Spans[:0])
	}
	h.traceBaseOffset++
	logIdx := h.traceBaseOffset + h.traceCount - 1
	h.traces[oldestPhys] = rec
	h.traceIndex[rec.TraceID] = logIdx
}

// RecordSpan adds a completed W3C span to its trace in the hub, recomputes the folded stack
// and SVG flamegraph, and broadcasts the updated TraceInspectorRecord.
func (h *InspectorHub) RecordSpan(span InspectorSpan) TraceInspectorRecord {
	materializeInspectorSpanAttrs(&span)
	span = h.normalizeSpan(span)

	h.mu.Lock()
	var rec TraceInspectorRecord
	if logIdx, ok := h.traceIndex[span.TraceID]; ok {
		if phys, okSlot := h.traceSlotLocked(logIdx); okSlot {
			rec = h.traces[phys]
			rec.Spans = append([]InspectorSpan(nil), rec.Spans...)
		}
	}
	if rec.TraceID == "" {
		rec = TraceInspectorRecord{
			TraceID:     span.TraceID,
			ServiceName: span.ServiceName,
			Transport:   span.Transport,
			Status:      "OK",
			StartedAt:   span.StartTime,
		}
	}

	replaced := false
	for i := range rec.Spans {
		if rec.Spans[i].SpanID == span.SpanID {
			rec.Spans[i] = span
			replaced = true
			break
		}
	}
	if !replaced {
		rec.Spans = append(rec.Spans, span)
	}
	h.mu.Unlock()

	return h.RecordTrace(rec)
}

// RecordSpanLazy records a completed W3C span into the bounded trace ring buffer,
// deferring SVG flamegraph and folded-stack generation until Snapshot(), TraceByID(),
// or an active subscriber requires it.
func (h *InspectorHub) RecordSpanLazy(span InspectorSpan) TraceInspectorRecord {
	return h.recordSpanInternal(span, h.SubscriberCount() > 0)
}

// RecordSpanStoreOnly records a completed W3C span into the bounded trace ring buffer
// without eager SVG rendering or event broadcasting (Snapshot and TraceByID render lazily on demand).
func (h *InspectorHub) RecordSpanStoreOnly(span InspectorSpan) TraceInspectorRecord {
	return h.recordSpanInternal(span, false)
}

// RecordSpanStoreOnlyDiscard records a completed W3C span into the bounded trace ring buffer
// without returning a snapshot slice, allowing O(1) circular ring eviction, slice reuse, and lazy attribute materialization.
func (h *InspectorHub) RecordSpanStoreOnlyDiscard(span InspectorSpan) {
	span = h.normalizeSpan(span)

	h.mu.Lock()
	var rec TraceInspectorRecord
	existingPhys := -1
	if logIdx, ok := h.traceIndex[span.TraceID]; ok {
		if phys, okSlot := h.traceSlotLocked(logIdx); okSlot {
			existingPhys = phys
			rec = h.traces[phys]
		}
	}
	if existingPhys < 0 {
		var spans []InspectorSpan
		if nFree := len(h.freeSpanSlices); nFree > 0 {
			spans = h.freeSpanSlices[nFree-1]
			h.freeSpanSlices[nFree-1] = nil
			h.freeSpanSlices = h.freeSpanSlices[:nFree-1]
			spans = append(spans[:0], span)
		} else {
			spans = make([]InspectorSpan, 1, 4)
			spans[0] = span
		}
		rec = TraceInspectorRecord{
			TraceID:     span.TraceID,
			ServiceName: span.ServiceName,
			Transport:   span.Transport,
			Status:      "OK",
			StartedAt:   span.StartTime,
			Spans:       spans,
		}
	} else {
		replaced := false
		for i := range rec.Spans {
			if rec.Spans[i].SpanID == span.SpanID {
				rec.Spans[i] = span
				replaced = true
				break
			}
		}
		if !replaced {
			rec.Spans = append(rec.Spans, span)
		}
	}

	rec = normalizeTraceMetadataOwned(rec, true)
	if existingPhys >= 0 {
		h.traces[existingPhys] = rec
	} else {
		h.appendNewTraceLocked(rec, true)
	}
	h.mu.Unlock()
}

func (h *InspectorHub) recordSpanInternal(span InspectorSpan, notifySubs bool) TraceInspectorRecord {
	materializeInspectorSpanAttrs(&span)
	span = h.normalizeSpan(span)

	h.mu.Lock()
	var rec TraceInspectorRecord
	var prevSpans []InspectorSpan
	existingPhys := -1
	if logIdx, ok := h.traceIndex[span.TraceID]; ok {
		if phys, okSlot := h.traceSlotLocked(logIdx); okSlot {
			existingPhys = phys
			rec = h.traces[phys]
			prevSpans = rec.Spans
		}
	}
	if existingPhys < 0 {
		rec = TraceInspectorRecord{
			TraceID:     span.TraceID,
			ServiceName: span.ServiceName,
			Transport:   span.Transport,
			Status:      "OK",
			StartedAt:   span.StartTime,
		}
	}

	replaceIdx := -1
	for i := range prevSpans {
		if prevSpans[i].SpanID == span.SpanID {
			replaceIdx = i
			break
		}
	}
	var nextSpans []InspectorSpan
	if replaceIdx >= 0 {
		nextSpans = make([]InspectorSpan, len(prevSpans))
		copy(nextSpans, prevSpans)
		nextSpans[replaceIdx] = span
	} else {
		nextSpans = make([]InspectorSpan, len(prevSpans)+1)
		copy(nextSpans, prevSpans)
		nextSpans[len(prevSpans)] = span
	}
	rec.Spans = nextSpans

	rec = normalizeTraceMetadataOwned(rec, true)
	if notifySubs {
		ensureTraceRendered(&rec)
	}

	if existingPhys >= 0 {
		h.traces[existingPhys] = rec
	} else {
		h.appendNewTraceLocked(rec, false)
	}
	summary := h.summary
	rev := h.reloadRevision
	h.mu.Unlock()

	if notifySubs {
		cp := rec
		cp.Spans = append([]InspectorSpan(nil), rec.Spans...)
		h.broadcast(InspectorEvent{
			ID:        h.nextID("iev"),
			Category:  "trace",
			Channel:   "inspector:traces",
			Action:    "trace.updated",
			Timestamp: rec.UpdatedAt,
			Revision:  rev,
			Summary:   summary,
			Trace:     &cp,
		})
	}
	return rec
}

// RecordTrace normalizes a TraceInspectorRecord, renders its interactive SVG flamegraph,
// stores it in the bounded ring buffer, and broadcasts it.
func (h *InspectorHub) RecordTrace(rec TraceInspectorRecord) TraceInspectorRecord {
	if rec.TraceID == "" {
		rec.TraceID = h.nextID("trace")
	}
	if rec.ServiceName == "" {
		rec.ServiceName = h.cfg.ServiceName
	}
	rec = normalizeAndRenderTrace(rec)

	h.mu.Lock()
	stored := false
	if logIdx, ok := h.traceIndex[rec.TraceID]; ok {
		if phys, okSlot := h.traceSlotLocked(logIdx); okSlot {
			h.traces[phys] = rec
			stored = true
		}
	}
	if !stored {
		h.appendNewTraceLocked(rec, false)
	}
	summary := h.summary
	rev := h.reloadRevision
	h.mu.Unlock()

	if h.SubscriberCount() > 0 {
		cp := rec
		cp.Spans = append([]InspectorSpan(nil), rec.Spans...)
		h.broadcast(InspectorEvent{
			ID:        h.nextID("iev"),
			Category:  "trace",
			Channel:   "inspector:traces",
			Action:    "trace.updated",
			Timestamp: rec.UpdatedAt,
			Revision:  rev,
			Summary:   summary,
			Trace:     &cp,
		})
	}
	return rec
}

// TriggerHotReload increments the hot-reload revision, stores the event, and broadcasts it to all live clients.
func (h *InspectorHub) TriggerHotReload(kind, path, viewName, message string) HotReloadEvent {
	h.mu.Lock()
	h.reloadRevision++
	rev := h.reloadRevision
	h.summary.HotReloadRevision = rev
	if strings.TrimSpace(kind) == "" {
		kind = "template"
	}
	if strings.TrimSpace(message) == "" {
		if viewName != "" {
			message = fmt.Sprintf("hot-reloaded %s (%s)", viewName, kind)
		} else if path != "" {
			message = fmt.Sprintf("hot-reloaded %s (%s)", filepath.Base(path), kind)
		} else {
			message = fmt.Sprintf("hot-reload revision #%d (%s)", rev, kind)
		}
	}
	ev := HotReloadEvent{
		ID:        h.nextID("hr"),
		Revision:  rev,
		Kind:      kind,
		Path:      path,
		ViewName:  viewName,
		Timestamp: time.Now().UTC(),
		Message:   message,
	}
	h.hotReloads = appendBounded(h.hotReloads, ev, h.cfg.MaxHotReloadEvents)
	summary := h.summary
	h.mu.Unlock()

	cp := ev
	h.broadcast(InspectorEvent{
		ID:        h.nextID("iev"),
		Category:  "hot_reload",
		Channel:   "inspector:hot_reload",
		Action:    "hot_reload.triggered",
		Timestamp: ev.Timestamp,
		Revision:  rev,
		Summary:   summary,
		HotReload: &cp,
	})
	return ev
}

// WatchDirectories polls the given directories for file modifications (.html, .blade.html, .css, .js)
// until ctx is cancelled, emitting HotReloadEvents whenever a file changes.
func (h *InspectorHub) WatchDirectories(ctx context.Context, interval time.Duration, dirs ...string) error {
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	modTimes := make(map[string]time.Time)
	scan := func(initial bool) {
		for _, dir := range dirs {
			if strings.TrimSpace(dir) == "" {
				continue
			}
			_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err != nil || d == nil || d.IsDir() {
					return nil
				}
				info, err := d.Info()
				if err != nil {
					return nil
				}
				mtime := info.ModTime().UTC()
				prev, seen := modTimes[path]
				modTimes[path] = mtime
				if !initial && (!seen || mtime.After(prev)) {
					ext := strings.ToLower(filepath.Ext(path))
					kind := "asset"
					switch ext {
					case ".css":
						kind = "css"
					case ".html", ".tmpl", ".gohtml":
						kind = "template"
					case ".js":
						kind = "asset"
					}
					h.TriggerHotReload(kind, path, filepath.Base(path), "")
				}
				return nil
			})
		}
	}
	scan(true)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			scan(false)
		}
	}
}

// InspectTimeTravelDiff computes or queries a two-transaction MVCC diff using the configured provider
// (or falls back to matching records in the ring buffer).
func (h *InspectorHub) InspectTimeTravelDiff(ctx context.Context, table, modelID string, fromTx, toTx uint64) (TimeTravelInspectorRecord, error) {
	h.mu.RLock()
	provider := h.diffProvider
	diffs := append([]TimeTravelInspectorRecord(nil), h.timeTravelDiffs...)
	h.mu.RUnlock()

	if provider != nil {
		rec, err := provider(ctx, table, modelID, fromTx, toTx)
		if err != nil {
			return TimeTravelInspectorRecord{}, err
		}
		return h.RecordTimeTravelDiff(rec), nil
	}

	var beforeSnap, afterSnap map[string]any
	for _, d := range diffs {
		if (table == "" || strings.EqualFold(d.Table, table)) && (modelID == "" || d.ModelID == modelID) {
			if d.TxID == fromTx {
				beforeSnap = d.After
			}
			if d.TxID == toTx {
				afterSnap = d.After
			}
		}
	}
	if beforeSnap == nil && afterSnap == nil {
		return TimeTravelInspectorRecord{}, fmt.Errorf("no time-travel snapshots found for table=%q model=%q fromTx=%d toTx=%d", table, modelID, fromTx, toTx)
	}
	rec := ComputeTimeTravelDiff(table, modelID, toTx, "DIFF", beforeSnap, afterSnap)
	rec.FromTxID = fromTx
	rec.ToTxID = toTx
	return h.RecordTimeTravelDiff(rec), nil
}

// RecoverToTx executes an interactive point-in-time MVCC recovery to targetTx.
func (h *InspectorHub) RecoverToTx(ctx context.Context, table, modelID string, targetTx uint64) (map[string]any, error) {
	h.mu.RLock()
	provider := h.recoverProvider
	h.mu.RUnlock()
	if provider == nil {
		return nil, errors.New("time-travel recovery provider is not configured")
	}
	restored, err := provider(ctx, table, modelID, targetTx)
	if err != nil {
		return nil, err
	}
	rec := ComputeTimeTravelDiff(table, modelID, targetTx, "RECOVER", nil, restored)
	h.RecordTimeTravelDiff(rec)
	return restored, nil
}

// ReplayOutboxDeadLetter triggers an interactive replay of a failed/dead-letter webhook delivery.
func (h *InspectorHub) ReplayOutboxDeadLetter(ctx context.Context, deliveryID string) (OutboxInspectorRecord, error) {
	h.mu.RLock()
	provider := h.outboxProvider
	h.mu.RUnlock()
	if provider == nil {
		return OutboxInspectorRecord{}, errors.New("outbox replay provider is not configured")
	}
	rec, err := provider(ctx, deliveryID)
	if err != nil {
		return OutboxInspectorRecord{}, err
	}
	if rec.Stage == "" {
		rec.Stage = "replayed"
	}
	return h.RecordOutboxEvent(rec), nil
}

// ApproveAgentGate submits an interactive human-in-the-loop approval or rejection decision for a paused AI agent run.
func (h *InspectorHub) ApproveAgentGate(ctx context.Context, runID string, approved bool, reviewer, reason string) (AgentInspectorRecord, error) {
	h.mu.RLock()
	provider := h.approvalProvider
	h.mu.RUnlock()
	if provider == nil {
		return AgentInspectorRecord{}, errors.New("agent approval provider is not configured")
	}
	rec, err := provider(ctx, runID, approved, reviewer, reason)
	if err != nil {
		return AgentInspectorRecord{}, err
	}
	return h.RecordAgentRun(rec), nil
}

func (h *InspectorHub) reverseTracesRingLocked() []TraceInspectorRecord {
	if h.traceCount == 0 {
		return []TraceInspectorRecord{}
	}
	out := make([]TraceInspectorRecord, h.traceCount)
	for i := 0; i < h.traceCount; i++ {
		logIdx := h.traceBaseOffset + h.traceCount - 1 - i
		phys := logIdx % h.cfg.MaxTraces
		rec := h.traces[phys]
		if len(rec.Spans) > 0 {
			cp := make([]InspectorSpan, len(rec.Spans))
			copy(cp, rec.Spans)
			for j := range cp {
				materializeInspectorSpanAttrs(&cp[j])
			}
			rec.Spans = cp
		}
		out[i] = rec
	}
	return out
}

// Snapshot returns a thread-safe copy of all inspector records and counters (newest first).
func (h *InspectorHub) Snapshot() InspectorSnapshot {
	h.mu.RLock()
	needRender := false
	for i := 0; i < h.traceCount; i++ {
		phys := (h.traceBaseOffset + i) % h.cfg.MaxTraces
		if h.traces[phys].FlamegraphSVG == "" {
			needRender = true
			break
		}
	}
	if !needRender {
		snap := InspectorSnapshot{
			GeneratedAt:     time.Now().UTC(),
			ServiceName:     h.cfg.ServiceName,
			ConsolePath:     h.cfg.ConsolePath,
			LiveWSPath:      h.cfg.LiveWSPath,
			Summary:         h.summary,
			Queries:         reverseSlice(h.queries),
			TimeTravelDiffs: reverseSlice(h.timeTravelDiffs),
			OutboxEvents:    reverseSlice(h.outboxEvents),
			AgentRuns:       reverseSlice(h.agentRuns),
			Traces:          h.reverseTracesRingLocked(),
			HotReloads:      reverseSlice(h.hotReloads),
		}
		h.mu.RUnlock()
		return snap
	}
	h.mu.RUnlock()

	h.mu.Lock()
	defer h.mu.Unlock()
	for i := 0; i < h.traceCount; i++ {
		phys := (h.traceBaseOffset + i) % h.cfg.MaxTraces
		if h.traces[phys].FlamegraphSVG == "" {
			ensureTraceRendered(&h.traces[phys])
		}
	}

	return InspectorSnapshot{
		GeneratedAt:     time.Now().UTC(),
		ServiceName:     h.cfg.ServiceName,
		ConsolePath:     h.cfg.ConsolePath,
		LiveWSPath:      h.cfg.LiveWSPath,
		Summary:         h.summary,
		Queries:         reverseSlice(h.queries),
		TimeTravelDiffs: reverseSlice(h.timeTravelDiffs),
		OutboxEvents:    reverseSlice(h.outboxEvents),
		AgentRuns:       reverseSlice(h.agentRuns),
		Traces:          h.reverseTracesRingLocked(),
		HotReloads:      reverseSlice(h.hotReloads),
	}
}

// TraceByID looks up a specific W3C distributed trace record by TraceID.
func (h *InspectorHub) TraceByID(traceID string) (TraceInspectorRecord, bool) {
	h.mu.RLock()
	if logIdx, ok := h.traceIndex[traceID]; ok {
		if phys, okSlot := h.traceSlotLocked(logIdx); okSlot {
			rec := h.traces[phys]
			if rec.FlamegraphSVG != "" {
				cp := rec
				cp.Spans = append([]InspectorSpan(nil), rec.Spans...)
				for j := range cp.Spans {
					materializeInspectorSpanAttrs(&cp.Spans[j])
				}
				h.mu.RUnlock()
				return cp, true
			}
			h.mu.RUnlock()

			h.mu.Lock()
			defer h.mu.Unlock()
			if logIdx2, ok2 := h.traceIndex[traceID]; ok2 {
				if phys2, okSlot2 := h.traceSlotLocked(logIdx2); okSlot2 {
					for j := range h.traces[phys2].Spans {
						materializeInspectorSpanAttrs(&h.traces[phys2].Spans[j])
					}
					if h.traces[phys2].FlamegraphSVG == "" {
						ensureTraceRendered(&h.traces[phys2])
					}
					cp := h.traces[phys2]
					cp.Spans = append([]InspectorSpan(nil), cp.Spans...)
					return cp, true
				}
			}
			return TraceInspectorRecord{}, false
		}
	}
	h.mu.RUnlock()
	return TraceInspectorRecord{}, false
}

func spanStartsBefore(a, b InspectorSpan) bool {
	if a.StartTime.Equal(b.StartTime) {
		return a.DurationMs > b.DurationMs
	}
	return a.StartTime.Before(b.StartTime)
}

func normalizeTraceMetadata(rec TraceInspectorRecord) TraceInspectorRecord {
	return normalizeTraceMetadataOwned(rec, false)
}

func normalizeTraceMetadataOwned(rec TraceInspectorRecord, spansOwned bool) TraceInspectorRecord {
	if len(rec.Spans) == 0 {
		now := time.Now().UTC()
		if rec.StartedAt.IsZero() {
			rec.StartedAt = now
		}
		rec.UpdatedAt = now
		rec.FlamegraphSVG = ""
		rec.FoldedStacks = ""
		return rec
	}

	spans := rec.Spans
	if !spansOwned {
		spans = make([]InspectorSpan, len(rec.Spans))
		copy(spans, rec.Spans)
	}
	switch len(spans) {
	case 1:
	case 2:
		if spanStartsBefore(spans[1], spans[0]) {
			spans[0], spans[1] = spans[1], spans[0]
		}
	default:
		sort.SliceStable(spans, func(i, j int) bool {
			return spanStartsBefore(spans[i], spans[j])
		})
	}

	minStart := spans[0].StartTime
	maxEnd := spans[0].EndTime
	var byID map[string]InspectorSpan
	if len(spans) > 8 {
		byID = make(map[string]InspectorSpan, len(spans))
	}
	for _, s := range spans {
		if s.StartTime.Before(minStart) {
			minStart = s.StartTime
		}
		if s.EndTime.After(maxEnd) {
			maxEnd = s.EndTime
		}
		if byID != nil {
			byID[s.SpanID] = s
		}
	}

	errorCount := 0
	rootName := rec.RootSpanName
	transport := rec.Transport
	for i := range spans {
		offset := spans[i].StartTime.Sub(minStart).Seconds() * 1000.0
		if offset < 0 {
			offset = 0
		}
		spans[i].OffsetMs = offset

		depth := 0
		currParent := spans[i].ParentSpanID
		if currParent != "" {
			var seenSmall [8]string
			seenLen := 0
			var seenLarge map[string]bool
			for currParent != "" {
				alreadySeen := false
				if seenLarge != nil {
					alreadySeen = seenLarge[currParent]
				} else {
					for k := 0; k < seenLen; k++ {
						if seenSmall[k] == currParent {
							alreadySeen = true
							break
						}
					}
				}
				if alreadySeen {
					break
				}
				if seenLarge != nil {
					seenLarge[currParent] = true
				} else if seenLen < len(seenSmall) {
					seenSmall[seenLen] = currParent
					seenLen++
				} else {
					seenLarge = make(map[string]bool, 16)
					for k := 0; k < seenLen; k++ {
						seenLarge[seenSmall[k]] = true
					}
					seenLarge[currParent] = true
				}

				if byID != nil {
					if p, ok := byID[currParent]; ok {
						depth++
						currParent = p.ParentSpanID
					} else {
						depth++
						break
					}
				} else {
					found := false
					var nextParent string
					for j := range spans {
						if spans[j].SpanID == currParent {
							found = true
							nextParent = spans[j].ParentSpanID
							break
						}
					}
					depth++
					if !found {
						break
					}
					currParent = nextParent
				}
			}
		}
		spans[i].Depth = depth
		if depth == 0 && rootName == "" {
			rootName = spans[i].Name
		}
		if transport == "" && spans[i].Transport != "" {
			transport = spans[i].Transport
		}
		if len(spans[i].Status) == 5 && strings.EqualFold(spans[i].Status, "ERROR") || spans[i].ErrorMessage != "" {
			errorCount++
		}
	}
	if rootName == "" {
		rootName = spans[0].Name
	}
	totalDur := maxEnd.Sub(minStart).Seconds() * 1000.0
	for _, s := range spans {
		if s.OffsetMs+s.DurationMs > totalDur {
			totalDur = s.OffsetMs + s.DurationMs
		}
	}
	if totalDur <= 0 {
		totalDur = 1.0
	}

	status := "OK"
	if errorCount > 0 {
		status = "ERROR"
	}

	rec.RootSpanName = rootName
	rec.Transport = transport
	rec.Status = status
	rec.SpanCount = len(spans)
	rec.ErrorSpans = errorCount
	rec.DurationMs = totalDur
	rec.StartedAt = minStart
	rec.UpdatedAt = time.Now().UTC()
	rec.Spans = spans
	rec.FoldedStacks = ""
	rec.FlamegraphSVG = ""
	return rec
}

func ensureTraceRendered(rec *TraceInspectorRecord) {
	if rec.FlamegraphSVG != "" {
		return
	}
	svg, folded := RenderInspectorFlamegraphSVG(rec.TraceID, rec.Spans)
	rec.FlamegraphSVG = svg
	rec.FoldedStacks = folded
}

func normalizeAndRenderTrace(rec TraceInspectorRecord) TraceInspectorRecord {
	rec = normalizeTraceMetadata(rec)
	ensureTraceRendered(&rec)
	return rec
}

// RenderInspectorFlamegraphSVG renders a self-contained interactive W3C distributed trace
// flamegraph/waterfall SVG and folded stack string using only the Go standard library.
func RenderInspectorFlamegraphSVG(traceID string, spans []InspectorSpan) (svg string, folded string) {
	const width = 960.0
	const headerHeight = 42.0
	const rowHeight = 28.0
	const padX = 16.0

	if len(spans) == 0 {
		emptySVG := fmt.Sprintf(
			`<svg xmlns="http://www.w3.org/2000/svg" class="rawgo-flamegraph" viewBox="0 0 960 84" width="100%%" role="img" aria-label="Empty W3C Trace Flamegraph %s"><rect width="960" height="84" rx="8" fill="#0f172a"/><text x="20" y="46" fill="#94a3b8" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="13">Trace %s — waiting for spans...</text></svg>`,
			html.EscapeString(traceID),
			html.EscapeString(traceID),
		)
		return emptySVG, ""
	}

	byID := make(map[string]InspectorSpan, len(spans))
	totalDur := 0.0
	for _, s := range spans {
		byID[s.SpanID] = s
		if end := s.OffsetMs + s.DurationMs; end > totalDur {
			totalDur = end
		}
	}
	if totalDur <= 0 {
		totalDur = 1.0
	}

	var foldedLines []string
	for _, s := range spans {
		chain := []string{sanitizeFoldedToken(s.Name)}
		curr := s.ParentSpanID
		seen := map[string]bool{s.SpanID: true}
		for curr != "" && !seen[curr] {
			seen[curr] = true
			if p, ok := byID[curr]; ok {
				chain = append([]string{sanitizeFoldedToken(p.Name)}, chain...)
				curr = p.ParentSpanID
			} else {
				break
			}
		}
		us := int64(s.DurationMs * 1000.0)
		if us <= 0 {
			us = 1
		}
		foldedLines = append(foldedLines, fmt.Sprintf("%s %d", strings.Join(chain, ";"), us))
	}
	folded = strings.Join(foldedLines, "\n")

	totalHeight := headerHeight + float64(len(spans))*rowHeight + 18.0
	usableWidth := width - (2 * padX)

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" class="rawgo-flamegraph" viewBox="0 0 %.0f %.0f" width="100%%" role="img" aria-label="W3C Distributed Trace Flamegraph %s">`, width, totalHeight, html.EscapeString(traceID))
	b.WriteString(`<rect width="100%" height="100%" rx="10" fill="#0b1120"/>`)
	fmt.Fprintf(&b, `<text x="16" y="26" fill="#e2e8f0" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="13" font-weight="600">W3C Trace %s (%d spans · %.2f ms)</text>`, html.EscapeString(traceID), len(spans), totalDur)

	palette := []string{"#2563eb", "#0891b2", "#7c3aed", "#059669", "#d97706"}
	for i, s := range spans {
		y := headerHeight + float64(i)*rowHeight
		x := padX + (s.OffsetMs/totalDur)*usableWidth
		w := (s.DurationMs / totalDur) * usableWidth
		if w < 18 {
			w = 18
		}
		if x+w > width-padX {
			x = (width - padX) - w
			if x < padX {
				x = padX
			}
		}
		fill := palette[(s.Depth+i)%len(palette)]
		if strings.EqualFold(s.Status, "ERROR") || s.ErrorMessage != "" {
			fill = "#dc2626"
		}
		label := fmt.Sprintf("%s (%.2fms)", s.Name, s.DurationMs)
		if s.Transport != "" {
			label = fmt.Sprintf("[%s] %s", strings.ToUpper(s.Transport), label)
		}
		tooltip := fmt.Sprintf("span=%s parent=%s name=%s duration=%.2fms offset=+%.2fms status=%s", s.SpanID, nonEmpty(s.ParentSpanID, "root"), s.Name, s.DurationMs, s.OffsetMs, nonEmpty(s.Status, "OK"))

		fmt.Fprintf(&b, `<g class="flame-span" data-span-id="%s" data-depth="%d">`, html.EscapeString(s.SpanID), s.Depth)
		fmt.Fprintf(&b, `<title>%s</title>`, html.EscapeString(tooltip))
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="22" rx="4" fill="%s" fill-opacity="0.92" stroke="#1e293b" stroke-width="1"/>`, x, y, w, fill)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" fill="#f8fafc" font-family="ui-monospace, SFMono-Regular, Menlo, monospace" font-size="11">%s</text>`, x+6, y+15, html.EscapeString(label))
		b.WriteString(`</g>`)
	}
	b.WriteString(`</svg>`)
	return b.String(), folded
}

func sanitizeFoldedToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "span"
	}
	return strings.ReplaceAll(s, ";", ":")
}

// ToolbarInjectionMiddleware automatically injects the live dev overlay toolbar before </body>
// on text/html responses when enabled.
func (h *InspectorHub) ToolbarInjectionMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, h.cfg.ConsolePath) {
			next.ServeHTTP(w, r)
			return
		}
		rec := &bufferedHTMLResponseWriter{
			ResponseWriter: w,
			header:         make(http.Header),
			status:         http.StatusOK,
		}
		next.ServeHTTP(rec, r)
		rec.flushWithToolbar(h)
	})
}

type bufferedHTMLResponseWriter struct {
	http.ResponseWriter
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func (b *bufferedHTMLResponseWriter) Header() http.Header {
	return b.header
}

func (b *bufferedHTMLResponseWriter) WriteHeader(code int) {
	if !b.wroteHeader {
		b.status = code
		b.wroteHeader = true
	}
}

func (b *bufferedHTMLResponseWriter) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	return b.body.Write(p)
}

func (b *bufferedHTMLResponseWriter) flushWithToolbar(h *InspectorHub) {
	for k, vv := range b.header {
		if strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range vv {
			b.ResponseWriter.Header().Add(k, v)
		}
	}
	ct := strings.ToLower(b.header.Get("Content-Type"))
	payload := b.body.Bytes()
	if strings.Contains(ct, "text/html") && !bytes.Contains(payload, []byte(`id="rawgo-dev-toolbar"`)) {
		toolbar := []byte(h.RenderToolbarHTML())
		idx := bytes.LastIndex(bytes.ToLower(payload), []byte("</body>"))
		if idx >= 0 {
			var merged bytes.Buffer
			merged.Write(payload[:idx])
			merged.Write(toolbar)
			merged.Write(payload[idx:])
			payload = merged.Bytes()
		} else {
			payload = append(payload, toolbar...)
		}
	}
	b.ResponseWriter.WriteHeader(b.status)
	_, _ = b.ResponseWriter.Write(payload)
}

// Handler returns the built-in HTTP handler for /_rawgo/inspector and its JSON/action subroutes.
func (h *InspectorHub) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, h.cfg.ConsolePath)
		path = "/" + strings.TrimPrefix(path, "/")

		switch {
		case path == "/" || path == "":
			if strings.Contains(r.Header.Get("Accept"), "application/json") || r.URL.Query().Get("format") == "json" {
				writeInspectorJSON(w, http.StatusOK, h.Snapshot())
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(h.RenderConsoleHTML()))

		case path == "/snapshot":
			writeInspectorJSON(w, http.StatusOK, h.Snapshot())

		case path == "/toolbar":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(h.RenderToolbarHTML()))

		case path == "/queries":
			snap := h.Snapshot()
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"queries": snap.Queries,
				"summary": snap.Summary,
			})

		case path == "/timetravel":
			snap := h.Snapshot()
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"time_travel_diffs": snap.TimeTravelDiffs,
				"summary":           snap.Summary,
			})

		case path == "/timetravel/diff":
			var req struct {
				Table   string `json:"table"`
				ModelID string `json:"model_id"`
				FromTx  uint64 `json:"from_tx"`
				ToTx    uint64 `json:"to_tx"`
			}
			if r.Method == http.MethodPost {
				_ = json.NewDecoder(r.Body).Decode(&req)
			} else {
				req.Table = r.URL.Query().Get("table")
				req.ModelID = r.URL.Query().Get("model_id")
				req.FromTx, _ = strconv.ParseUint(r.URL.Query().Get("from_tx"), 10, 64)
				req.ToTx, _ = strconv.ParseUint(r.URL.Query().Get("to_tx"), 10, 64)
			}
			diff, err := h.InspectTimeTravelDiff(r.Context(), req.Table, req.ModelID, req.FromTx, req.ToTx)
			if err != nil {
				writeInspectorJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeInspectorJSON(w, http.StatusOK, map[string]any{"ok": true, "diff": diff})

		case path == "/timetravel/recover":
			if r.Method != http.MethodPost {
				writeInspectorJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
				return
			}
			var req struct {
				Table    string `json:"table"`
				ModelID  string `json:"model_id"`
				TargetTx uint64 `json:"target_tx"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeInspectorJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			restored, err := h.RecoverToTx(r.Context(), req.Table, req.ModelID, req.TargetTx)
			if err != nil {
				writeInspectorJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"ok":        true,
				"table":     req.Table,
				"model_id":  req.ModelID,
				"target_tx": req.TargetTx,
				"restored":  restored,
			})

		case path == "/outbox":
			snap := h.Snapshot()
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"outbox_events": snap.OutboxEvents,
				"summary":       snap.Summary,
			})

		case path == "/outbox/replay":
			if r.Method != http.MethodPost {
				writeInspectorJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
				return
			}
			var req struct {
				DeliveryID string `json:"delivery_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeInspectorJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			rec, err := h.ReplayOutboxDeadLetter(r.Context(), req.DeliveryID)
			if err != nil {
				writeInspectorJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeInspectorJSON(w, http.StatusOK, map[string]any{"ok": true, "outbox_event": rec})

		case path == "/agents":
			snap := h.Snapshot()
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"agent_runs": snap.AgentRuns,
				"summary":    snap.Summary,
			})

		case path == "/agents/approve":
			if r.Method != http.MethodPost {
				writeInspectorJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
				return
			}
			var req struct {
				RunID    string `json:"run_id"`
				Approved bool   `json:"approved"`
				Reviewer string `json:"reviewer"`
				Reason   string `json:"reason"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeInspectorJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			rec, err := h.ApproveAgentGate(r.Context(), req.RunID, req.Approved, req.Reviewer, req.Reason)
			if err != nil {
				writeInspectorJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeInspectorJSON(w, http.StatusOK, map[string]any{"ok": true, "agent_run": rec})

		case path == "/traces":
			snap := h.Snapshot()
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"traces":  snap.Traces,
				"summary": snap.Summary,
			})

		case path == "/flamegraph":
			traceID := strings.TrimSpace(r.URL.Query().Get("trace_id"))
			snap := h.Snapshot()
			var chosen TraceInspectorRecord
			var found bool
			if traceID != "" {
				chosen, found = h.TraceByID(traceID)
			} else if len(snap.Traces) > 0 {
				chosen = snap.Traces[0]
				found = true
			}
			if !found {
				svg, _ := RenderInspectorFlamegraphSVG(nonEmpty(traceID, "empty"), nil)
				w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(svg))
				return
			}
			if r.URL.Query().Get("format") == "folded" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(chosen.FoldedStacks))
				return
			}
			w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(chosen.FlamegraphSVG))

		case path == "/hot-reload":
			if r.Method == http.MethodPost {
				var req struct {
					Kind     string `json:"kind"`
					Path     string `json:"path"`
					ViewName string `json:"view_name"`
					Message  string `json:"message"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				ev := h.TriggerHotReload(req.Kind, req.Path, req.ViewName, req.Message)
				writeInspectorJSON(w, http.StatusOK, map[string]any{"ok": true, "hot_reload": ev})
				return
			}
			snap := h.Snapshot()
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"revision":    snap.Summary.HotReloadRevision,
				"hot_reloads": snap.HotReloads,
			})

		case path == "/rca":
			traceID := strings.TrimSpace(r.URL.Query().Get("trace_id"))
			rep := h.CorrelateRootCause(traceID)
			writeInspectorJSON(w, http.StatusOK, rep)

		case path == "/probes":
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"probes": h.ProbeEvents(),
			})

		case path == "/profiler":
			diffs := h.ProfileDiffs()
			if r.URL.Query().Get("format") == "svg" && len(diffs) > 0 {
				w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(diffs[0].DiffFlamegraphSVG))
				return
			}
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"profile_diffs": diffs,
			})

		case path == "/otlp/logs":
			writeInspectorJSON(w, http.StatusOK, map[string]any{
				"logs": h.OTLPLogs(),
			})

		default:
			writeInspectorJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "inspector route not found"})
		}
	})
}

func writeInspectorJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// RenderToolbarHTML renders the injectable Blade dev overlay toolbar snippet.
// It uses declarative Invoker Commands (`commandfor` + `command`), `[popover]`, `<dialog>`,
// responsive `@container` tables, and a live `/ws/live` WebSocket client for real-time updates
// and automatic hot-reload.
func (h *InspectorHub) RenderToolbarHTML() string {
	snap := h.Snapshot()
	latestFlamegraph := ""
	if len(snap.Traces) > 0 {
		latestFlamegraph = snap.Traces[0].FlamegraphSVG
	} else {
		latestFlamegraph, _ = RenderInspectorFlamegraphSVG("bootstrap", nil)
	}

	var queryRows strings.Builder
	for i, q := range snap.Queries {
		if i >= 8 {
			break
		}
		rlsBadge := "no"
		if q.RLSEnforced {
			rlsBadge = "RLS:" + nonEmpty(q.TenantID, "enforced")
		}
		ttBadge := "-"
		if q.AsOfTx > 0 {
			ttBadge = fmt.Sprintf("tx#%d", q.AsOfTx)
		} else if q.AsOfTime != "" {
			ttBadge = q.AsOfTime
		}
		fmt.Fprintf(&queryRows,
			`<tr><th>%s</th><td>%s</td><td>%s</td><td>%d</td><td>%.2f ms</td><td>%s</td></tr>`,
			html.EscapeString(q.Table),
			html.EscapeString(q.Operation),
			html.EscapeString(q.QuerySummary),
			q.RowCount,
			q.DurationMs,
			html.EscapeString(rlsBadge+" / "+ttBadge),
		)
	}
	if queryRows.Len() == 0 {
		queryRows.WriteString(`<tr><th>—</th><td>IDLE</td><td>No Eloquent queries recorded yet</td><td>0</td><td>0.00 ms</td><td>-</td></tr>`)
	}

	var diffRows strings.Builder
	for i, d := range snap.TimeTravelDiffs {
		if i >= 8 {
			break
		}
		var summaryParts []string
		for _, c := range d.ColumnDiffs {
			if c.Changed {
				summaryParts = append(summaryParts, fmt.Sprintf("%s: %v → %v", c.Column, c.Before, c.After))
			}
		}
		fmt.Fprintf(&diffRows,
			`<tr><th>tx#%d · %s</th><td>%s</td><td>%s</td><td>%d cols</td><td>%s</td></tr>`,
			d.TxID,
			html.EscapeString(d.Table),
			html.EscapeString(d.Operation),
			html.EscapeString(d.ModelID),
			d.ChangedCount,
			html.EscapeString(strings.Join(summaryParts, "; ")),
		)
	}
	if diffRows.Len() == 0 {
		diffRows.WriteString(`<tr><th>tx#0</th><td>NONE</td><td>-</td><td>0 cols</td><td>No MVCC diffs yet</td></tr>`)
	}

	var outboxRows strings.Builder
	for i, o := range snap.OutboxEvents {
		if i >= 8 {
			break
		}
		fmt.Fprintf(&outboxRows,
			`<tr><th>%s</th><td>%s</td><td>%s</td><td>%s</td><td>%d</td></tr>`,
			html.EscapeString(nonEmpty(o.OutboxID, o.ID)),
			html.EscapeString(o.Topic),
			html.EscapeString(o.Stage),
			html.EscapeString(o.Status),
			o.Attempts,
		)
	}
	if outboxRows.Len() == 0 {
		outboxRows.WriteString(`<tr><th>—</th><td>-</td><td>idle</td><td>ok</td><td>0</td></tr>`)
	}

	var agentRows strings.Builder
	for i, a := range snap.AgentRuns {
		if i >= 8 {
			break
		}
		fmt.Fprintf(&agentRows,
			`<tr><th>%s</th><td>%s</td><td>%s</td><td>%s</td><td>%d steps</td></tr>`,
			html.EscapeString(a.RunID),
			html.EscapeString(a.GraphName),
			html.EscapeString(a.Status),
			html.EscapeString(nonEmpty(a.CurrentNode, "-")),
			len(a.Steps),
		)
	}
	if agentRows.Len() == 0 {
		agentRows.WriteString(`<tr><th>—</th><td>-</td><td>idle</td><td>-</td><td>0 steps</td></tr>`)
	}

	return fmt.Sprintf(`<!-- RawGo Live Hot-Reload Dev Overlay & Interactive Inspector Toolbar -->
<style id="rawgo-dev-toolbar-styles">
:root {
  --rawgo-bg-light: #ffffff;
  --rawgo-bg-dark: #0f172a;
  --rawgo-surface-light: #f8fafc;
  --rawgo-surface-dark: #1e293b;
  --rawgo-text-light: #0f172a;
  --rawgo-text-dark: #f8fafc;
  --rawgo-border-light: #cbd5e1;
  --rawgo-border-dark: #334155;
  --rawgo-accent-light: #2563eb;
  --rawgo-accent-dark: #38bdf8;
  --rawgo-scroll-thumb-light: #94a3b8;
  --rawgo-scroll-thumb-dark: #475569;
  --rawgo-scroll-track-light: #e2e8f0;
  --rawgo-scroll-track-dark: #0f172a;

  --rawgo-bg: var(--rawgo-bg-light);
  --rawgo-surface: var(--rawgo-surface-light);
  --rawgo-text: var(--rawgo-text-light);
  --rawgo-border: var(--rawgo-border-light);
  --rawgo-accent: var(--rawgo-accent-light);
  --rawgo-scroll-thumb: var(--rawgo-scroll-thumb-light);
  --rawgo-scroll-track: var(--rawgo-scroll-track-light);

  @media (prefers-color-scheme: dark) {
    --rawgo-bg: var(--rawgo-bg-dark);
    --rawgo-surface: var(--rawgo-surface-dark);
    --rawgo-text: var(--rawgo-text-dark);
    --rawgo-border: var(--rawgo-border-dark);
    --rawgo-accent: var(--rawgo-accent-dark);
    --rawgo-scroll-thumb: var(--rawgo-scroll-thumb-dark);
    --rawgo-scroll-track: var(--rawgo-scroll-track-dark);
  }

  @supports (color: light-dark(white, black)) {
    --rawgo-bg: light-dark(var(--rawgo-bg-light), var(--rawgo-bg-dark));
    --rawgo-surface: light-dark(var(--rawgo-surface-light), var(--rawgo-surface-dark));
    --rawgo-text: light-dark(var(--rawgo-text-light), var(--rawgo-text-dark));
    --rawgo-border: light-dark(var(--rawgo-border-light), var(--rawgo-border-dark));
    --rawgo-accent: light-dark(var(--rawgo-accent-light), var(--rawgo-accent-dark));
    --rawgo-scroll-thumb: light-dark(var(--rawgo-scroll-thumb-light), var(--rawgo-scroll-thumb-dark));
    --rawgo-scroll-track: light-dark(var(--rawgo-scroll-track-light), var(--rawgo-scroll-track-dark));
  }

  color-scheme: light dark;
  accent-color: var(--rawgo-accent);
  scrollbar-width: thin;
  scrollbar-color: var(--rawgo-scroll-thumb) var(--rawgo-scroll-track);
}
@supports not (scrollbar-color: auto) {
  .rawgo-table-wrapper::-webkit-scrollbar {
    width: 10px;
    height: 10px;
  }
  .rawgo-table-wrapper::-webkit-scrollbar-thumb {
    background: var(--rawgo-scroll-thumb);
  }
  .rawgo-table-wrapper::-webkit-scrollbar-track {
    background: var(--rawgo-scroll-track);
  }
}
#rawgo-dev-toolbar {
  position: fixed;
  inset-block-end: 12px;
  inset-inline-end: 12px;
  z-index: 2147483000;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-radius: 999px;
  background: var(--rawgo-surface);
  color: var(--rawgo-text);
  border: 1px solid var(--rawgo-border);
  box-shadow: 0 10px 25px rgba(0, 0, 0, 0.25);
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
}
#rawgo-dev-toolbar button, #rawgo-dev-toolbar a {
  background: var(--rawgo-bg);
  color: var(--rawgo-text);
  border: 1px solid var(--rawgo-border);
  border-radius: 999px;
  padding: 4px 10px;
  font-size: 11px;
  cursor: pointer;
  text-decoration: none;
}
#rawgo-dev-drawer[popover] {
  position: fixed;
  inset: auto 12px 60px 12px;
  inline-size: min(1160px, calc(100vw - 24px));
  max-block-size: min(680px, 80vh);
  margin: 0 auto;
  padding: 16px;
  border-radius: 12px;
  background: var(--rawgo-bg);
  color: var(--rawgo-text);
  border: 1px solid var(--rawgo-border);
  box-shadow: 0 20px 45px rgba(0, 0, 0, 0.35);
  overflow: auto;
  font-family: system-ui, -apple-system, sans-serif;
}
[popover]:is(:popover-open, .\:popover-open) {
  display: block;
}
.rawgo-table-wrapper {
  overflow: auto;
  max-inline-size: 100%%;
  max-block-size: min(260px, 50vh);
  container-type: inline-size;
  scrollbar-width: thin;
  scrollbar-gutter: stable;
  border: 1px solid var(--rawgo-border);
  border-radius: 8px;
  margin-block-end: 12px;
}
.rawgo-table-wrapper table {
  inline-size: 100%%;
  border-collapse: separate;
  border-spacing: 0;
  font-size: 12px;
}
.rawgo-table-wrapper th, .rawgo-table-wrapper td {
  padding: 6px 10px;
  border-block-end: 1px solid var(--rawgo-border);
  text-align: start;
}
.rawgo-table-wrapper thead {
  position: sticky;
  inset-block-start: 0;
  z-index: 1;
  background: var(--rawgo-surface);
}
.rawgo-table-wrapper tbody th {
  position: sticky;
  inset-inline-start: 0;
  background: var(--rawgo-surface);
}
@container (width < 600px) {
  .rawgo-table-wrapper table,
  .rawgo-table-wrapper thead,
  .rawgo-table-wrapper tbody,
  .rawgo-table-wrapper tr,
  .rawgo-table-wrapper th,
  .rawgo-table-wrapper td {
    display: block;
  }
  .rawgo-table-wrapper thead {
    display: none;
  }
  .rawgo-table-wrapper tr {
    margin-block-end: 1rem;
    border: 1px solid var(--rawgo-border);
  }
  .rawgo-table-wrapper tbody th {
    position: sticky;
    inset-block-start: 0;
    z-index: 2;
    background: var(--rawgo-surface);
  }
  .rawgo-table-wrapper td:nth-child(2)::before {
    content: var(--label-2) ": ";
    font-weight: 600;
  }
  .rawgo-table-wrapper td:nth-child(3)::before {
    content: var(--label-3) ": ";
    font-weight: 600;
  }
  .rawgo-table-wrapper td:nth-child(4)::before {
    content: var(--label-4) ": ";
    font-weight: 600;
  }
  .rawgo-table-wrapper td:nth-child(5)::before {
    content: var(--label-5) ": ";
    font-weight: 600;
  }
  .rawgo-table-wrapper td:nth-child(6)::before {
    content: var(--label-6) ": ";
    font-weight: 600;
  }
}
</style>
<aside id="rawgo-dev-toolbar" data-console-path="%s" data-ws-path="%s" data-hot-reload-rev="%d" aria-label="RawGo Developer Overlay Toolbar">
  <strong>RawGo Inspector</strong>
  <span id="rawgo-badge-queries">Queries: %d</span>
  <span id="rawgo-badge-timetravel">MVCC Diffs: %d</span>
  <span id="rawgo-badge-outbox">Outbox: %d</span>
  <span id="rawgo-badge-agents">Agents: %d</span>
  <span id="rawgo-badge-traces">Traces: %d</span>
  <span id="rawgo-badge-hotreload">Reload #%d</span>
  <button type="button" commandfor="rawgo-dev-drawer" command="toggle-popover">Toggle Inspector</button>
  <button type="button" commandfor="rawgo-timetravel-dialog" command="show-modal">Time-Travel Debugger</button>
  <a href="%s">Open Console</a>
</aside>
<div id="rawgo-dev-drawer" popover="manual">
  <div style="display:flex;justify-content:space-between;align-items:center;margin-block-end:10px;">
    <strong>RawGo Live Inspector (%s)</strong>
    <button type="button" commandfor="rawgo-dev-drawer" command="hide-popover">Close Overlay</button>
  </div>
  <div tabindex="0" role="region" aria-labelledby="rawgo-toolbar-queries-caption" class="rawgo-table-wrapper">
    <table style="--label-1:'Table';--label-2:'Op';--label-3:'Query';--label-4:'Rows';--label-5:'Duration';--label-6:'RLS / Time-Travel';">
      <caption id="rawgo-toolbar-queries-caption">Live Eloquent Queries</caption>
      <thead><tr><th>Table</th><th>Op</th><th>Query</th><th>Rows</th><th>Duration</th><th>RLS / Time-Travel</th></tr></thead>
      <tbody id="rawgo-toolbar-queries-body">%s</tbody>
    </table>
  </div>
  <div tabindex="0" role="region" aria-labelledby="rawgo-toolbar-diffs-caption" class="rawgo-table-wrapper">
    <table style="--label-1:'Tx / Table';--label-2:'Op';--label-3:'Model ID';--label-4:'Changed';--label-5:'Column Diffs';">
      <caption id="rawgo-toolbar-diffs-caption">MVCC Time-Travel Diffs</caption>
      <thead><tr><th>Tx / Table</th><th>Op</th><th>Model ID</th><th>Changed</th><th>Column Diffs</th></tr></thead>
      <tbody id="rawgo-toolbar-diffs-body">%s</tbody>
    </table>
  </div>
  <div tabindex="0" role="region" aria-labelledby="rawgo-toolbar-outbox-caption" class="rawgo-table-wrapper">
    <table style="--label-1:'Outbox ID';--label-2:'Topic';--label-3:'Stage';--label-4:'Status';--label-5:'Attempts';">
      <caption id="rawgo-toolbar-outbox-caption">CDC Outbox &amp; Webhook Deliveries</caption>
      <thead><tr><th>Outbox ID</th><th>Topic</th><th>Stage</th><th>Status</th><th>Attempts</th></tr></thead>
      <tbody id="rawgo-toolbar-outbox-body">%s</tbody>
    </table>
  </div>
  <div tabindex="0" role="region" aria-labelledby="rawgo-toolbar-agents-caption" class="rawgo-table-wrapper">
    <table style="--label-1:'Run ID';--label-2:'Graph';--label-3:'Status';--label-4:'Current Node';--label-5:'Steps';">
      <caption id="rawgo-toolbar-agents-caption">AI Agent Execution Graphs</caption>
      <thead><tr><th>Run ID</th><th>Graph</th><th>Status</th><th>Current Node</th><th>Steps</th></tr></thead>
      <tbody id="rawgo-toolbar-agents-body">%s</tbody>
    </table>
  </div>
  <div id="rawgo-toolbar-flamegraph">%s</div>
</div>
<dialog id="rawgo-timetravel-dialog">
  <h3>Interactive MVCC Time-Travel Debugger</h3>
  <p>Inspect historical transaction snapshots or recover a model to a prior MVCC transaction ID.</p>
  <button type="button" commandfor="rawgo-timetravel-dialog" command="close">Close Debugger</button>
</dialog>
<script>
(function() {
  if (!('commandForElement' in HTMLButtonElement.prototype)) {
    if (!globalThis.CommandEvent) {
      globalThis.CommandEvent = class CommandEvent extends Event {
        constructor(type, opts) {
          super(type, opts);
          this.source = opts && opts.source;
          this.command = opts && opts.command;
        }
      };
    }
    document.addEventListener('click', function(event) {
      var btn = event.target && event.target.closest ? event.target.closest('button[commandfor]') : null;
      if (!btn) return;
      var target = document.getElementById(btn.getAttribute('commandfor'));
      var cmd = btn.getAttribute('command');
      if (!target || !cmd) return;
      target.dispatchEvent(new CommandEvent('command', { command: cmd, source: btn }));
      if (cmd === 'toggle-popover') {
        var open = target.classList.toggle(':popover-open');
        btn.setAttribute('aria-expanded', String(open));
      } else if (cmd === 'show-popover') {
        target.classList.add(':popover-open');
        btn.setAttribute('aria-expanded', 'true');
      } else if (cmd === 'hide-popover') {
        target.classList.remove(':popover-open');
        btn.setAttribute('aria-expanded', 'false');
      } else if (cmd === 'show-modal' && typeof target.showModal === 'function') {
        target.showModal();
      } else if (cmd === 'close' && typeof target.close === 'function') {
        target.close();
      }
    });
  }
  var toolbar = document.getElementById('rawgo-dev-toolbar');
  if (!toolbar || typeof WebSocket === 'undefined') return;
  var wsPath = toolbar.getAttribute('data-ws-path') || '/ws/live';
  var proto = location.protocol === 'https:' ? 'wss://' : 'ws://';
  try {
    var ws = new WebSocket(proto + location.host + wsPath);
    ws.addEventListener('open', function() {
      ['inspector:events','inspector:queries','inspector:timetravel','inspector:outbox','inspector:agents','inspector:traces','inspector:hot_reload'].forEach(function(ch) {
        ws.send(JSON.stringify({ type: 'join', payload: { room: ch } }));
      });
    });
    ws.addEventListener('message', function(msg) {
      try {
        var frame = JSON.parse(msg.data);
        var ev = (frame.payload && frame.payload.payload) || frame.payload || frame.data || frame;
        if (ev && ev.summary) {
          var s = ev.summary;
          var qEl = document.getElementById('rawgo-badge-queries');
          if (qEl) qEl.textContent = 'Queries: ' + s.total_queries;
          var ttEl = document.getElementById('rawgo-badge-timetravel');
          if (ttEl) ttEl.textContent = 'MVCC Diffs: ' + s.total_time_travel_diffs;
          var obEl = document.getElementById('rawgo-badge-outbox');
          if (obEl) obEl.textContent = 'Outbox: ' + s.total_outbox_events;
          var agEl = document.getElementById('rawgo-badge-agents');
          if (agEl) agEl.textContent = 'Agents: ' + s.total_agent_runs;
          var trEl = document.getElementById('rawgo-badge-traces');
          if (trEl) trEl.textContent = 'Traces: ' + s.total_traces;
          var hrEl = document.getElementById('rawgo-badge-hotreload');
          if (hrEl) hrEl.textContent = 'Reload #' + s.hot_reload_revision;
        }
        if (ev && ev.category === 'hot_reload' && ev.hot_reload) {
          if (ev.hot_reload.kind === 'css') {
            document.querySelectorAll('link[rel="stylesheet"]').forEach(function(link) {
              var u = new URL(link.href, location.origin);
              u.searchParams.set('_rawgo_hr', String(ev.hot_reload.revision));
              link.href = u.toString();
            });
          } else {
            location.reload();
          }
        }
      } catch (_) {}
    });
  } catch (_) {}
})();
</script>`,
		html.EscapeString(h.cfg.ConsolePath),
		html.EscapeString(h.cfg.LiveWSPath),
		snap.Summary.HotReloadRevision,
		snap.Summary.TotalQueries,
		snap.Summary.TotalTimeTravelDiffs,
		snap.Summary.TotalOutboxEvents,
		snap.Summary.TotalAgentRuns,
		snap.Summary.TotalTraces,
		snap.Summary.HotReloadRevision,
		html.EscapeString(h.cfg.ConsolePath),
		html.EscapeString(h.cfg.ServiceName),
		queryRows.String(),
		diffRows.String(),
		outboxRows.String(),
		agentRows.String(),
		latestFlamegraph,
	)
}

// RenderConsoleHTML renders the full standalone `/_rawgo/inspector` developer console HTML page.
func (h *InspectorHub) RenderConsoleHTML() string {
	snap := h.Snapshot()
	snapJSON, _ := json.Marshal(snap)

	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <!-- MANDATORY: Declare support for both light and dark themes -->
  <meta name="color-scheme" content="light dark">
  <title>RawGo Inspector — Live Dev Overlay, Query/Outbox/Agent Inspector &amp; Time-Travel Debugger</title>
  <style>
    :root {
      --color-bg-light: #f8fafc;
      --color-bg-dark: #0b1120;
      --color-surface-light: #ffffff;
      --color-surface-dark: #111827;
      --color-text-light: #0f172a;
      --color-text-dark: #f8fafc;
      --color-muted-light: #475569;
      --color-muted-dark: #94a3b8;
      --color-border-light: #cbd5e1;
      --color-border-dark: #1f2937;
      --color-brand-light: #2563eb;
      --color-brand-dark: #38bdf8;
      --color-scrollbar-thumb-light: #94a3b8;
      --color-scrollbar-thumb-dark: #475569;
      --color-scrollbar-track-light: #e2e8f0;
      --color-scrollbar-track-dark: #0f172a;

      --color-bg: var(--color-bg-light);
      --color-surface: var(--color-surface-light);
      --color-text: var(--color-text-light);
      --color-muted: var(--color-muted-light);
      --color-border: var(--color-border-light);
      --color-brand: var(--color-brand-light);
      --color-scrollbar-thumb: var(--color-scrollbar-thumb-light);
      --color-scrollbar-track: var(--color-scrollbar-track-light);

      /* MANDATORY: Fallback for browsers without light-dark support */
      @media (prefers-color-scheme: dark) {
        --color-bg: var(--color-bg-dark);
        --color-surface: var(--color-surface-dark);
        --color-text: var(--color-text-dark);
        --color-muted: var(--color-muted-dark);
        --color-border: var(--color-border-dark);
        --color-brand: var(--color-brand-dark);
        --color-scrollbar-thumb: var(--color-scrollbar-thumb-dark);
        --color-scrollbar-track: var(--color-scrollbar-track-dark);
      }

      @supports (color: light-dark(white, black)) {
        --color-bg: light-dark(var(--color-bg-light), var(--color-bg-dark));
        --color-surface: light-dark(var(--color-surface-light), var(--color-surface-dark));
        --color-text: light-dark(var(--color-text-light), var(--color-text-dark));
        --color-muted: light-dark(var(--color-muted-light), var(--color-muted-dark));
        --color-border: light-dark(var(--color-border-light), var(--color-border-dark));
        --color-brand: light-dark(var(--color-brand-light), var(--color-brand-dark));
        --color-scrollbar-thumb: light-dark(var(--color-scrollbar-thumb-light), var(--color-scrollbar-thumb-dark));
        --color-scrollbar-track: light-dark(var(--color-scrollbar-track-light), var(--color-scrollbar-track-dark));
      }

      /* MANDATORY: Automatically adapt native UI to user system preferences */
      color-scheme: light dark;
      accent-color: var(--color-brand);
      scrollbar-width: thin;
      scrollbar-color: var(--color-scrollbar-thumb) var(--color-scrollbar-track);
    }

    @supports not (scrollbar-color: auto) {
      .table-wrapper::-webkit-scrollbar {
        width: 12px;
        height: 12px;
      }
      .table-wrapper::-webkit-scrollbar-thumb {
        background: var(--color-scrollbar-thumb);
      }
      .table-wrapper::-webkit-scrollbar-track {
        background: var(--color-scrollbar-track);
      }
    }

    body {
      margin: 0;
      padding: 20px;
      background: var(--color-bg);
      color: var(--color-text);
      font-family: system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
    }

    header {
      display: flex;
      flex-wrap: wrap;
      justify-content: space-between;
      align-items: center;
      gap: 12px;
      margin-block-end: 20px;
      padding: 16px;
      background: var(--color-surface);
      border: 1px solid var(--color-border);
      border-radius: 12px;
    }

    .metrics-strip {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(170px, 1fr));
      gap: 12px;
      margin-block-end: 20px;
    }

    .metric-card {
      padding: 12px 16px;
      background: var(--color-surface);
      border: 1px solid var(--color-border);
      border-radius: 10px;
    }

    .table-wrapper {
      overflow: auto;
      max-inline-size: 100%%;
      max-block-size: min(500px, 80vh);
      container-type: inline-size;
      scrollbar-width: thin;
      scrollbar-gutter: stable;
      background: var(--color-surface);
      border: 1px solid var(--color-border);
      border-radius: 10px;
      margin-block-end: 20px;
    }

    table {
      inline-size: 100%%;
      border-collapse: separate;
      border-spacing: 0;
    }

    th, td {
      padding: 10px 12px;
      border-block-end: 1px solid var(--color-border);
      text-align: start;
      font-size: 13px;
    }

    thead {
      position: sticky;
      inset-block-start: 0;
      z-index: 1;
      background: var(--color-surface);
    }

    tbody th {
      position: sticky;
      inset-inline-start: 0;
      background: var(--color-surface);
    }

    @container (width < 600px) {
      table, thead, tbody, tr, th, td {
        display: block;
      }
      thead {
        display: none;
      }
      tr {
        margin-block-end: 1.5rem;
        border: 1px solid var(--color-border);
      }
      tbody th {
        position: sticky;
        inset-block-start: 0;
        z-index: 2;
        background: var(--color-surface);
      }
      td:nth-child(2)::before {
        content: var(--label-2) ": ";
        font-weight: 600;
      }
      td:nth-child(3)::before {
        content: var(--label-3) ": ";
        font-weight: 600;
      }
    }

    [popover]:is(:popover-open, .\:popover-open) {
      display: block;
    }
  </style>
</head>
<body>
  <header>
    <div>
      <h1 style="margin:0;font-size:20px;">RawGo Developer Inspector Console (%s)</h1>
      <small style="color:var(--color-muted);">Live Eloquent Queries · MVCC Time-Travel Diffs · CDC Outbox/Webhooks · AI Agent Execution Graphs · W3C Distributed Trace Flamegraphs</small>
    </div>
    <div style="display:flex;gap:8px;">
      <button type="button" commandfor="inspector-help-popover" command="toggle-popover">Live Channels Info</button>
      <button type="button" commandfor="inspector-recover-modal" command="show-modal">Time-Travel Recovery</button>
    </div>
  </header>

  <div id="inspector-help-popover" popover>
    <p>Streaming real-time diagnostics over <code>%s</code> on channels <code>inspector:events</code>, <code>inspector:queries</code>, <code>inspector:timetravel</code>, <code>inspector:outbox</code>, <code>inspector:agents</code>, <code>inspector:traces</code>, and <code>inspector:hot_reload</code>.</p>
  </div>

  <dialog id="inspector-recover-modal">
    <h2>Point-in-Time MVCC Recovery</h2>
    <p>POST to <code>%s/timetravel/recover</code> with <code>{"table","model_id","target_tx"}</code> to restore a record to any historical MVCC transaction.</p>
    <button type="button" commandfor="inspector-recover-modal" command="close">Close</button>
  </dialog>

  <section class="metrics-strip">
    <div class="metric-card"><strong>Eloquent Queries</strong><div id="console-total-queries">%d</div></div>
    <div class="metric-card"><strong>MVCC Time-Travel Diffs</strong><div id="console-total-diffs">%d</div></div>
    <div class="metric-card"><strong>CDC Outbox / Webhooks</strong><div id="console-total-outbox">%d</div></div>
    <div class="metric-card"><strong>AI Agent Runs</strong><div id="console-total-agents">%d</div></div>
    <div class="metric-card"><strong>W3C Traces</strong><div id="console-total-traces">%d</div></div>
    <div class="metric-card"><strong>Hot-Reload Revision</strong><div id="console-hotreload-rev">#%d</div></div>
  </section>

  <script id="rawgo-inspector-initial-snapshot" type="application/json">%s</script>
  %s
</body>
</html>`,
		html.EscapeString(h.cfg.ServiceName),
		html.EscapeString(h.cfg.LiveWSPath),
		html.EscapeString(h.cfg.ConsolePath),
		snap.Summary.TotalQueries,
		snap.Summary.TotalTimeTravelDiffs,
		snap.Summary.TotalOutboxEvents,
		snap.Summary.TotalAgentRuns,
		snap.Summary.TotalTraces,
		snap.Summary.HotReloadRevision,
		string(snapJSON),
		h.RenderToolbarHTML(),
	)
}

func appendBounded[T any](slice []T, item T, maxCap int) []T {
	if maxCap <= 0 {
		maxCap = 256
	}
	if len(slice) >= maxCap {
		copy(slice, slice[1:])
		slice[len(slice)-1] = item
		return slice
	}
	return append(slice, item)
}

func reverseSlice[T any](in []T) []T {
	out := make([]T, len(in))
	for i := range in {
		out[len(in)-1-i] = in[i]
	}
	return out
}

func cloneMapAny(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func nonEmpty(val, fallback string) string {
	if strings.TrimSpace(val) != "" {
		return val
	}
	return fallback
}
