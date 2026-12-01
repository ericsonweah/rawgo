package event

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrInvalidWindowSpec is returned when a streaming window configuration is invalid.
	ErrInvalidWindowSpec = errors.New("event: invalid streaming window specification")
	// ErrInvalidPatternSpec is returned when a CEP temporal pattern specification is invalid.
	ErrInvalidPatternSpec = errors.New("event: invalid CEP pattern specification")
	// ErrInvalidJoinSpec is returned when a stateful stream join specification is invalid.
	ErrInvalidJoinSpec = errors.New("event: invalid stream join specification")
	// ErrPipelineNotFound is returned when referencing an unknown CEP pipeline, pattern, or join.
	ErrPipelineNotFound = errors.New("event: CEP pipeline not found")
)

// WindowType identifies the temporal windowing strategy for streaming event aggregation.
type WindowType string

const (
	// WindowTumbling assigns events to fixed-size, non-overlapping, contiguous time intervals.
	WindowTumbling WindowType = "tumbling"
	// WindowSliding assigns events to fixed-size overlapping intervals that advance by Slide.
	WindowSliding WindowType = "sliding"
	// WindowSession assigns per-key events to dynamic activity windows separated by an inactivity Gap,
	// automatically merging adjacent sessions when out-of-order events bridge the gap.
	WindowSession WindowType = "session"
)

// ContiguityMode controls how strictly events must follow each other in a CEP sequence pattern.
type ContiguityMode string

const (
	// ContiguityRelaxed (default FOLLOWED BY / ->) allows non-matching events between pattern stages.
	ContiguityRelaxed ContiguityMode = "relaxed"
	// ContiguityStrict (STRICT FOLLOWED BY / =>) requires matching events for the same key to be contiguous.
	ContiguityStrict ContiguityMode = "strict"
)

// JoinType identifies the semantics of a stateful two-stream temporal join.
type JoinType string

const (
	// JoinInner emits a JoinedStreamEvent whenever matching left and right events arrive within the join window.
	JoinInner JoinType = "inner"
	// JoinLeftOuter emits a JoinedStreamEvent on match, or emits an unmatched left event (UnmatchedLeft=true)
	// once the watermark advances past left.EventTime + Within without any matching right event.
	JoinLeftOuter JoinType = "left"
)

// StreamEvent represents a timestamped, partitioned event in a CEP or windowed streaming pipeline.
type StreamEvent struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Key           string            `json:"key,omitempty"`
	TenantID      string            `json:"tenant_id,omitempty"`
	EventTime     time.Time         `json:"event_time"`
	IngestionTime time.Time         `json:"ingestion_time"`
	Payload       map[string]any    `json:"payload,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	Raw           any               `json:"-"`
}

// FromBusEvent converts a standard Bus Event into a StreamEvent, extracting event_time, key, and tenant_id
// from Metadata or Payload when present.
func FromBusEvent(ev Event) StreamEvent {
	now := time.Now().UTC()
	evTime := ev.CreatedAt
	if evTime.IsZero() {
		evTime = now
	} else {
		evTime = evTime.UTC()
	}

	payloadMap := coercePayloadToMap(ev.Payload)
	var metaCopy map[string]string
	if len(ev.Metadata) > 0 {
		metaCopy = make(map[string]string, len(ev.Metadata))
		for k, v := range ev.Metadata {
			metaCopy[k] = coerceAnyToString(v)
		}
	}

	if tsVal, ok := payloadMap["event_time"]; ok {
		if parsed, ok := parseFlexibleEventTime(tsVal); ok {
			evTime = parsed
		}
	} else if metaCopy != nil {
		if rawTS := strings.TrimSpace(metaCopy["event_time"]); rawTS != "" {
			if parsed, ok := parseFlexibleEventTime(rawTS); ok {
				evTime = parsed
			}
		}
	}

	key := ""
	if metaCopy != nil {
		for _, kField := range []string{"partition_key", "key", "entity_id", "user_id", "account_id", "subject_id", "id"} {
			if v := strings.TrimSpace(metaCopy[kField]); v != "" {
				key = v
				break
			}
		}
	}
	if key == "" && payloadMap != nil {
		for _, kField := range []string{"partition_key", "key", "entity_id", "user_id", "account_id", "subject_id", "order_id", "id"} {
			if v := strings.TrimSpace(coerceAnyToString(payloadMap[kField])); v != "" {
				key = v
				break
			}
		}
	}

	tenantID := ""
	if metaCopy != nil {
		tenantID = strings.TrimSpace(metaCopy["tenant_id"])
	}
	if tenantID == "" && payloadMap != nil {
		tenantID = strings.TrimSpace(coerceAnyToString(payloadMap["tenant_id"]))
	}

	id := strings.TrimSpace(ev.ID)
	if id == "" {
		id = randomEventID()
	}

	return StreamEvent{
		ID:            id,
		Name:          strings.TrimSpace(ev.Name),
		Key:           key,
		TenantID:      tenantID,
		EventTime:     evTime,
		IngestionTime: now,
		Payload:       payloadMap,
		Metadata:      metaCopy,
		Raw:           ev.Payload,
	}
}

// Field returns a field from Payload, Metadata, or top-level StreamEvent properties.
func (se StreamEvent) Field(name string) (any, bool) {
	clean := strings.TrimSpace(name)
	switch clean {
	case "id", "_id":
		return se.ID, se.ID != ""
	case "name", "_name", "event", "topic":
		return se.Name, se.Name != ""
	case "key", "_key":
		return se.Key, se.Key != ""
	case "tenant_id", "_tenant_id":
		return se.TenantID, se.TenantID != ""
	case "event_time", "_event_time":
		return se.EventTime, !se.EventTime.IsZero()
	}
	if se.Payload != nil {
		if v, ok := se.Payload[clean]; ok {
			return v, true
		}
	}
	if se.Metadata != nil {
		if v, ok := se.Metadata[clean]; ok {
			return v, true
		}
	}
	return nil, false
}

// Float64 extracts a numeric field value from the event.
func (se StreamEvent) Float64(name string) (float64, bool) {
	v, ok := se.Field(name)
	if !ok {
		return 0, false
	}
	return coerceAnyToFloat64(v)
}

// String extracts a string field value from the event.
func (se StreamEvent) String(name string) string {
	v, ok := se.Field(name)
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(coerceAnyToString(v))
}

// WatermarkPolicy configures bounded out-of-order watermark generation and allowed lateness for windows.
type WatermarkPolicy struct {
	// MaxOutOfOrderness is subtracted from the maximum observed EventTime to compute the current watermark:
	// Watermark = MaxObservedEventTime - MaxOutOfOrderness.
	MaxOutOfOrderness time.Duration `json:"max_out_of_orderness"`
	// AllowedLateness is the duration after a window's end time during which late out-of-order events
	// still update the window and trigger a late refinement emission (IsLateRefinement=true, Revision > 1)
	// before the window state is purged at Watermark >= WindowEnd + AllowedLateness.
	AllowedLateness time.Duration `json:"allowed_lateness"`
}

// WindowAggOp identifies a streaming window aggregation function.
type WindowAggOp string

const (
	WindowAggCount         WindowAggOp = "count"
	WindowAggCountDistinct WindowAggOp = "count_distinct"
	WindowAggSum           WindowAggOp = "sum"
	WindowAggAvg           WindowAggOp = "avg"
	WindowAggMin           WindowAggOp = "min"
	WindowAggMax           WindowAggOp = "max"
	WindowAggFirst         WindowAggOp = "first"
	WindowAggLast          WindowAggOp = "last"
	WindowAggP50           WindowAggOp = "p50"
	WindowAggP95           WindowAggOp = "p95"
	WindowAggP99           WindowAggOp = "p99"
)

// WindowAggregation defines a single metric computed over each streaming window.
type WindowAggregation struct {
	Name  string      `json:"name"`
	Func  WindowAggOp `json:"func"`
	Field string      `json:"field,omitempty"`
}

// WindowSpec defines a Tumbling, Sliding, or Session windowed streaming pipeline.
type WindowSpec struct {
	Name              string                             `json:"name"`
	TopicPattern      string                             `json:"topic_pattern"`
	Type              WindowType                         `json:"type"`
	Size              time.Duration                      `json:"size,omitempty"`
	Slide             time.Duration                      `json:"slide,omitempty"`
	Gap               time.Duration                      `json:"gap,omitempty"`
	KeyField          string                             `json:"key_field,omitempty"`
	KeyExtractor      func(StreamEvent) string           `json:"-"`
	Watermark         WatermarkPolicy                    `json:"watermark"`
	Aggregations      []WindowAggregation                `json:"aggregations,omitempty"`
	RetainEvents      bool                               `json:"retain_events,omitempty"`
	EmitOnEachArrival bool                               `json:"emit_on_each_arrival,omitempty"`
	ReduceFunc        func([]StreamEvent) map[string]any `json:"-"`
}

// WindowEmission represents a materialized window result emitted when the watermark passes WindowEnd
// or when an allowed-lateness out-of-order arrival refines an already emitted window.
type WindowEmission struct {
	ID               string         `json:"id"`
	PipelineName     string         `json:"pipeline_name"`
	WindowType       WindowType     `json:"window_type"`
	Key              string         `json:"key"`
	TenantID         string         `json:"tenant_id,omitempty"`
	WindowStart      time.Time      `json:"window_start"`
	WindowEnd        time.Time      `json:"window_end"`
	Watermark        time.Time      `json:"watermark"`
	EventCount       int            `json:"event_count"`
	Revision         int            `json:"revision"`
	IsLateRefinement bool           `json:"is_late_refinement"`
	Aggregates       map[string]any `json:"aggregates"`
	Events           []StreamEvent  `json:"events,omitempty"`
	EmittedAt        time.Time      `json:"emitted_at"`
}

// LateEventRecord records an out-of-order event that arrived after WindowEnd + AllowedLateness.
type LateEventRecord struct {
	PipelineName string      `json:"pipeline_name"`
	Event        StreamEvent `json:"event"`
	WindowEnd    time.Time   `json:"window_end"`
	Watermark    time.Time   `json:"watermark"`
	DroppedAt    time.Time   `json:"dropped_at"`
	Reason       string      `json:"reason"`
}

// PatternStagePredicate evaluates whether a StreamEvent satisfies a stage constraint in a CEP pattern.
type PatternStagePredicate func(ev StreamEvent, priorStages map[string]StreamEvent) bool

// PatternStage defines a single step in a temporal sequence pattern (e.g. "login_failed" -> "wire_transfer").
type PatternStage struct {
	Name        string                `json:"name"`
	Topic       string                `json:"topic"`
	Count       int                   `json:"count,omitempty"`   // Default 1; if > 1, requires Count occurrences
	Negated     bool                  `json:"negated,omitempty"` // If true (NOT topic), occurrence aborts partial match
	WhereEquals map[string]string     `json:"where_equals,omitempty"`
	MinNumeric  map[string]float64    `json:"min_numeric,omitempty"`
	MaxNumeric  map[string]float64    `json:"max_numeric,omitempty"`
	Predicate   PatternStagePredicate `json:"-"`
}

// PatternSpec defines a temporal sequence pattern ("Stage1 FOLLOWED BY Stage2 ... WITHIN duration").
type PatternSpec struct {
	Name         string                   `json:"name"`
	Stages       []PatternStage           `json:"stages"`
	Within       time.Duration            `json:"within"`
	Contiguity   ContiguityMode           `json:"contiguity,omitempty"`
	KeyField     string                   `json:"key_field,omitempty"`
	KeyExtractor func(StreamEvent) string `json:"-"`
}

// PatternMatch represents a completed temporal sequence pattern detection.
type PatternMatch struct {
	ID             string                 `json:"id"`
	PatternName    string                 `json:"pattern_name"`
	Key            string                 `json:"key"`
	TenantID       string                 `json:"tenant_id,omitempty"`
	MatchedEvents  []StreamEvent          `json:"matched_events"`
	Stages         map[string]StreamEvent `json:"stages"`
	FirstEventTime time.Time              `json:"first_event_time"`
	LastEventTime  time.Time              `json:"last_event_time"`
	SpanDuration   time.Duration          `json:"span_duration"`
	Watermark      time.Time              `json:"watermark"`
	MatchedAt      time.Time              `json:"matched_at"`
}

// StreamJoinSpec defines a stateful temporal join between two event streams within a bounded time window.
type StreamJoinSpec struct {
	Name          string                                                    `json:"name"`
	JoinType      JoinType                                                  `json:"join_type"`
	LeftTopic     string                                                    `json:"left_topic"`
	RightTopic    string                                                    `json:"right_topic"`
	LeftKeyField  string                                                    `json:"left_key_field,omitempty"`
	RightKeyField string                                                    `json:"right_key_field,omitempty"`
	Within        time.Duration                                             `json:"within"`
	Watermark     WatermarkPolicy                                           `json:"watermark"`
	Predicate     func(left, right StreamEvent) bool                        `json:"-"`
	Project       func(left StreamEvent, right *StreamEvent) map[string]any `json:"-"`
}

// JoinedStreamEvent represents the output of a stateful two-stream join.
type JoinedStreamEvent struct {
	ID            string         `json:"id"`
	JoinName      string         `json:"join_name"`
	JoinType      JoinType       `json:"join_type"`
	Key           string         `json:"key"`
	TenantID      string         `json:"tenant_id,omitempty"`
	Left          StreamEvent    `json:"left"`
	Right         *StreamEvent   `json:"right,omitempty"`
	UnmatchedLeft bool           `json:"unmatched_left,omitempty"`
	EventTime     time.Time      `json:"event_time"`
	TimeDelta     time.Duration  `json:"time_delta,omitempty"`
	Projected     map[string]any `json:"projected"`
	EmittedAt     time.Time      `json:"emitted_at"`
}

// CEPStats summarizes the runtime telemetry of a CEPEngine.
type CEPStats struct {
	EventsIngested        uint64    `json:"events_ingested"`
	WindowsEmitted        uint64    `json:"windows_emitted"`
	LateRefinements       uint64    `json:"late_refinements"`
	DroppedLateEvents     uint64    `json:"dropped_late_events"`
	PatternMatches        uint64    `json:"pattern_matches"`
	JoinedEventsEmitted   uint64    `json:"joined_events_emitted"`
	MaxObservedTime       time.Time `json:"max_observed_time"`
	CurrentWatermark      time.Time `json:"current_watermark"`
	ActiveWindowPipelines int       `json:"active_window_pipelines"`
	ActivePatterns        int       `json:"active_patterns"`
	ActiveJoins           int       `json:"active_joins"`
	OpenWindowStates      int       `json:"open_window_states"`
	OpenPatternStates     int       `json:"open_pattern_states"`
	BufferedJoinEvents    int       `json:"buffered_join_events"`
}

// ============================================================================
// Fluent Pattern Builder & Temporal Sequence DSL Parser (FOLLOWED BY / WITHIN)
// ============================================================================

// PatternBuilder provides a fluent API for constructing CEP temporal sequence patterns.
type PatternBuilder struct {
	spec PatternSpec
}

// NewPattern begins building a named CEP temporal sequence pattern.
func NewPattern(name string) *PatternBuilder {
	return &PatternBuilder{
		spec: PatternSpec{
			Name:       strings.TrimSpace(name),
			Contiguity: ContiguityRelaxed,
		},
	}
}

// KeyBy sets the partition key field name for correlating events across pattern stages.
func (pb *PatternBuilder) KeyBy(field string) *PatternBuilder {
	pb.spec.KeyField = strings.TrimSpace(field)
	return pb
}

// Strict enables strict contiguity (no intervening non-matching events for the same key).
func (pb *PatternBuilder) Strict() *PatternBuilder {
	pb.spec.Contiguity = ContiguityStrict
	return pb
}

// Begin adds the initial stage of the temporal sequence pattern.
func (pb *PatternBuilder) Begin(stageName, topic string, preds ...PatternStagePredicate) *PatternBuilder {
	return pb.FollowedBy(stageName, topic, preds...)
}

// FollowedBy appends a positive stage to the temporal sequence pattern.
func (pb *PatternBuilder) FollowedBy(stageName, topic string, preds ...PatternStagePredicate) *PatternBuilder {
	st := PatternStage{
		Name:  strings.TrimSpace(stageName),
		Topic: strings.TrimSpace(topic),
		Count: 1,
	}
	if st.Name == "" {
		st.Name = fmt.Sprintf("stage_%d", len(pb.spec.Stages)+1)
	}
	if len(preds) > 0 {
		st.Predicate = preds[0]
	}
	pb.spec.Stages = append(pb.spec.Stages, st)
	return pb
}

// FollowedByCount appends a stage requiring count occurrences of topic.
func (pb *PatternBuilder) FollowedByCount(stageName, topic string, count int, preds ...PatternStagePredicate) *PatternBuilder {
	if count < 1 {
		count = 1
	}
	pb.FollowedBy(stageName, topic, preds...)
	pb.spec.Stages[len(pb.spec.Stages)-1].Count = count
	return pb
}

// NotFollowedBy appends a negative veto stage that aborts partial matches if observed before completion.
func (pb *PatternBuilder) NotFollowedBy(stageName, topic string, preds ...PatternStagePredicate) *PatternBuilder {
	pb.FollowedBy(stageName, topic, preds...)
	pb.spec.Stages[len(pb.spec.Stages)-1].Negated = true
	return pb
}

// Within sets the maximum temporal span from the first stage's EventTime to the final stage's EventTime.
func (pb *PatternBuilder) Within(d time.Duration) *PatternBuilder {
	pb.spec.Within = d
	return pb
}

// Build returns the constructed PatternSpec.
func (pb *PatternBuilder) Build() PatternSpec {
	return pb.spec
}

// ParsePatternDSL parses a declarative CEP pattern expression into a PatternSpec.
//
// Supported syntax examples:
//   - "auth.login_failed -> auth.login_failed -> auth.login_succeeded -> payment.wire_transfer WITHIN 5m"
//   - "login_failed{count=2} FOLLOWED BY privilege_escalation{role=admin,amount>=1000} WITHIN 2m"
//   - "order.created => NOT order.canceled => order.shipped WITHIN 30s"
func ParsePatternDSL(name, expr string) (PatternSpec, error) {
	clean := strings.TrimSpace(expr)
	if clean == "" {
		return PatternSpec{}, ErrInvalidPatternSpec
	}

	spec := PatternSpec{
		Name:       strings.TrimSpace(name),
		Contiguity: ContiguityRelaxed,
	}
	if spec.Name == "" {
		spec.Name = "pattern"
	}

	// Extract trailing WITHIN <duration>
	upper := strings.ToUpper(clean)
	withinIdx := strings.LastIndex(upper, " WITHIN ")
	seqPart := clean
	if withinIdx > 0 {
		durStr := strings.TrimSpace(clean[withinIdx+len(" WITHIN "):])
		// Check if there is a KEY BY <field> after WITHIN or before WITHIN
		if kbIdx := strings.Index(strings.ToUpper(durStr), " KEY BY "); kbIdx > 0 {
			spec.KeyField = strings.TrimSpace(durStr[kbIdx+len(" KEY BY "):])
			durStr = strings.TrimSpace(durStr[:kbIdx])
		}
		d, err := time.ParseDuration(durStr)
		if err != nil || d <= 0 {
			return PatternSpec{}, fmt.Errorf("%w: invalid WITHIN duration %q", ErrInvalidPatternSpec, durStr)
		}
		spec.Within = d
		seqPart = strings.TrimSpace(clean[:withinIdx])
	}

	if strings.Contains(seqPart, "=>") || strings.Contains(strings.ToUpper(seqPart), "STRICT FOLLOWED BY") {
		spec.Contiguity = ContiguityStrict
	}

	// Normalize separators ("STRICT FOLLOWED BY", "FOLLOWED BY", "=>", "->") into "->"
	normalized := seqPart
	for _, token := range []string{"STRICT FOLLOWED BY", "strict followed by", "FOLLOWED BY", "followed by", "=>"} {
		normalized = strings.ReplaceAll(normalized, token, "->")
	}

	rawParts := strings.Split(normalized, "->")
	for idx, rawPart := range rawParts {
		tok := strings.TrimSpace(rawPart)
		if tok == "" {
			continue
		}
		stage, err := parsePatternStageToken(idx+1, tok)
		if err != nil {
			return PatternSpec{}, err
		}
		spec.Stages = append(spec.Stages, stage)
	}

	if len(spec.Stages) == 0 {
		return PatternSpec{}, ErrInvalidPatternSpec
	}
	if spec.Within <= 0 {
		spec.Within = 5 * time.Minute
	}
	return spec, nil
}

func parsePatternStageToken(index int, tok string) (PatternStage, error) {
	st := PatternStage{
		Count: 1,
	}
	upper := strings.ToUpper(tok)
	if strings.HasPrefix(upper, "NOT ") {
		st.Negated = true
		tok = strings.TrimSpace(tok[4:])
	}

	// Optional alias prefix "alias:topic"
	if colonIdx := strings.Index(tok, ":"); colonIdx > 0 {
		braceIdx := strings.IndexAny(tok, "{(")
		if braceIdx == -1 || colonIdx < braceIdx {
			st.Name = strings.TrimSpace(tok[:colonIdx])
			tok = strings.TrimSpace(tok[colonIdx+1:])
		}
	}

	// Optional filter block "{k=v,amount>=100,count=3}" or "(k=v)"
	var filterStr string
	if openIdx := strings.IndexAny(tok, "{("); openIdx > 0 {
		closeChar := byte('}')
		if tok[openIdx] == '(' {
			closeChar = ')'
		}
		if closeIdx := strings.LastIndexByte(tok, closeChar); closeIdx > openIdx {
			filterStr = strings.TrimSpace(tok[openIdx+1 : closeIdx])
			tok = strings.TrimSpace(tok[:openIdx])
		}
	}

	// Optional "[3]" count suffix on topic
	if brkOpen := strings.IndexByte(tok, '['); brkOpen > 0 {
		if brkClose := strings.IndexByte(tok, ']'); brkClose > brkOpen {
			if c, err := strconv.Atoi(strings.TrimSpace(tok[brkOpen+1 : brkClose])); err == nil && c > 0 {
				st.Count = c
			}
			tok = strings.TrimSpace(tok[:brkOpen])
		}
	}

	st.Topic = strings.TrimSpace(tok)
	if st.Topic == "" {
		return PatternStage{}, ErrInvalidPatternSpec
	}
	if st.Name == "" {
		st.Name = fmt.Sprintf("stage_%d", index)
	}

	if filterStr != "" {
		parts := strings.Split(filterStr, ",")
		for _, p := range parts {
			clause := strings.TrimSpace(p)
			if clause == "" {
				continue
			}
			if strings.HasPrefix(clause, "count=") {
				if c, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(clause, "count="))); err == nil && c > 0 {
					st.Count = c
				}
				continue
			}
			if idx := strings.Index(clause, ">="); idx > 0 {
				k := strings.TrimSpace(clause[:idx])
				if fv, err := strconv.ParseFloat(strings.TrimSpace(clause[idx+2:]), 64); err == nil {
					if st.MinNumeric == nil {
						st.MinNumeric = make(map[string]float64)
					}
					st.MinNumeric[k] = fv
				}
				continue
			}
			if idx := strings.Index(clause, "<="); idx > 0 {
				k := strings.TrimSpace(clause[:idx])
				if fv, err := strconv.ParseFloat(strings.TrimSpace(clause[idx+2:]), 64); err == nil {
					if st.MaxNumeric == nil {
						st.MaxNumeric = make(map[string]float64)
					}
					st.MaxNumeric[k] = fv
				}
				continue
			}
			if idx := strings.Index(clause, "="); idx > 0 {
				k := strings.TrimSpace(clause[:idx])
				v := strings.Trim(strings.TrimSpace(clause[idx+1:]), `"'`)
				if st.WhereEquals == nil {
					st.WhereEquals = make(map[string]string)
				}
				st.WhereEquals[k] = v
			}
		}
	}
	return st, nil
}

// ============================================================================
// Stateful Window, Pattern & Stream Join Engine (CEPEngine)
// ============================================================================

type windowBucketState struct {
	key         string
	tenantID    string
	start       time.Time
	end         time.Time
	events      []StreamEvent
	revision    int
	emittedOnce bool
	dirty       bool
}

type windowPipelineRunner struct {
	spec          WindowSpec
	maxEventTime  time.Time
	watermark     time.Time
	buckets       map[string]*windowBucketState   // bucketID -> state (for tumbling/sliding)
	sessionsByKey map[string][]*windowBucketState // partitionKey -> sorted session buckets
}

type partialPatternRun struct {
	key            string
	tenantID       string
	stageIdx       int
	currentCount   int
	matchedEvents  []StreamEvent
	stages         map[string]StreamEvent
	firstEventTime time.Time
}

type patternRunner struct {
	spec      PatternSpec
	runsByKey map[string][]*partialPatternRun
}

type bufferedJoinItem struct {
	event   StreamEvent
	matched bool
}

type streamJoinRunner struct {
	spec         StreamJoinSpec
	maxEventTime time.Time
	watermark    time.Time
	leftByKey    map[string][]*bufferedJoinItem
	rightByKey   map[string][]*bufferedJoinItem
}

// CEPEngine coordinates windowed streaming aggregations (tumbling, sliding, session),
// watermark & out-of-order late-arrival handling, temporal sequence pattern matching (FOLLOWED BY / WITHIN),
// and stateful two-stream temporal joins.
type CEPEngine struct {
	mu       sync.RWMutex
	windows  map[string]*windowPipelineRunner
	patterns map[string]*patternRunner
	joins    map[string]*streamJoinRunner

	maxObserved time.Time
	watermark   time.Time

	windowHooks  []func(context.Context, WindowEmission)
	patternHooks []func(context.Context, PatternMatch)
	joinHooks    []func(context.Context, JoinedStreamEvent)
	lateHooks    []func(context.Context, LateEventRecord)

	recentWindows  []WindowEmission
	recentPatterns []PatternMatch
	recentJoins    []JoinedStreamEvent
	recentLate     []LateEventRecord
	historyLimit   int

	eventsIngested      atomic.Uint64
	windowsEmitted      atomic.Uint64
	lateRefinements     atomic.Uint64
	droppedLateEvents   atomic.Uint64
	patternMatches      atomic.Uint64
	joinedEventsEmitted atomic.Uint64
	publishingDerived   atomic.Bool
	activeRuleCount     atomic.Int64
	maxObservedNano     atomic.Int64
}

// NewCEPEngine creates a new standalone Complex Event Processing & Streaming Windowed Pipeline Engine.
func NewCEPEngine() *CEPEngine {
	return &CEPEngine{
		windows:      make(map[string]*windowPipelineRunner),
		patterns:     make(map[string]*patternRunner),
		joins:        make(map[string]*streamJoinRunner),
		historyLimit: 256,
	}
}

// ActiveRuleCount returns the total number of registered window pipelines, temporal patterns, and stream joins.
func (e *CEPEngine) ActiveRuleCount() int {
	if e == nil {
		return 0
	}
	return int(e.activeRuleCount.Load())
}

// AttachBus subscribes the CEPEngine to matching events on bus and optionally publishes derived
// `cep.window.<name>`, `cep.pattern.<name>`, and `cep.join.<name>` events back onto bus.
func (e *CEPEngine) AttachBus(bus *Bus, topicPattern string, publishDerived bool) (Subscription, error) {
	if bus == nil {
		return Subscription{}, ErrNilBus
	}
	pattern := strings.TrimSpace(topicPattern)
	if pattern == "" {
		pattern = "**"
	}
	if publishDerived {
		e.OnWindowEmission(func(ctx context.Context, em WindowEmission) {
			e.publishingDerived.Store(true)
			defer e.publishingDerived.Store(false)
			_ = bus.Publish(ctx, Event{
				Name:      "cep.window." + em.PipelineName,
				Source:    "cep",
				CreatedAt: em.EmittedAt,
				Payload:   em,
				Metadata: map[string]any{
					"cep_derived": "true",
					"pipeline":    em.PipelineName,
					"tenant_id":   em.TenantID,
					"key":         em.Key,
				},
			})
		})
		e.OnPatternMatch(func(ctx context.Context, pm PatternMatch) {
			e.publishingDerived.Store(true)
			defer e.publishingDerived.Store(false)
			_ = bus.Publish(ctx, Event{
				Name:      "cep.pattern." + pm.PatternName,
				Source:    "cep",
				CreatedAt: pm.MatchedAt,
				Payload:   pm,
				Metadata: map[string]any{
					"cep_derived": "true",
					"pattern":     pm.PatternName,
					"tenant_id":   pm.TenantID,
					"key":         pm.Key,
				},
			})
		})
		e.OnStreamJoin(func(ctx context.Context, je JoinedStreamEvent) {
			e.publishingDerived.Store(true)
			defer e.publishingDerived.Store(false)
			_ = bus.Publish(ctx, Event{
				Name:      "cep.join." + je.JoinName,
				Source:    "cep",
				CreatedAt: je.EmittedAt,
				Payload:   je,
				Metadata: map[string]any{
					"cep_derived": "true",
					"join":        je.JoinName,
					"tenant_id":   je.TenantID,
					"key":         je.Key,
				},
			})
		})
	}
	return bus.SubscribeWithError(pattern, func(ctx context.Context, ev Event) error {
		if ev.Metadata != nil && coerceAnyToString(ev.Metadata["cep_derived"]) == "true" {
			return nil
		}
		if strings.HasPrefix(ev.Name, "cep.window.") || strings.HasPrefix(ev.Name, "cep.pattern.") || strings.HasPrefix(ev.Name, "cep.join.") {
			return nil
		}
		if !e.mayMatchTopic(ev.Name) {
			e.eventsIngested.Add(1)
			e.recordFastObservedTime(ev.CreatedAt)
			return nil
		}
		e.Ingest(ctx, FromBusEvent(ev))
		return nil
	})
}

func (e *CEPEngine) recordFastObservedTime(t time.Time) {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	ns := t.UnixNano()
	for {
		cur := e.maxObservedNano.Load()
		if ns <= cur {
			return
		}
		if e.maxObservedNano.CompareAndSwap(cur, ns) {
			return
		}
	}
}

func (e *CEPEngine) mayMatchTopic(topic string) bool {
	if e.activeRuleCount.Load() == 0 {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if len(e.windows) == 0 && len(e.patterns) == 0 && len(e.joins) == 0 {
		return false
	}
	clean := strings.TrimSpace(topic)
	for _, wp := range e.windows {
		if MatchesTopic(wp.spec.TopicPattern, clean) {
			return true
		}
	}
	for _, jr := range e.joins {
		if MatchesTopic(jr.spec.LeftTopic, clean) || MatchesTopic(jr.spec.RightTopic, clean) {
			return true
		}
	}
	for _, pr := range e.patterns {
		if len(pr.runsByKey) > 0 {
			return true
		}
		if len(pr.spec.Stages) > 0 && !pr.spec.Stages[0].Negated && MatchesTopic(pr.spec.Stages[0].Topic, clean) {
			return true
		}
	}
	return false
}

// OnWindowEmission registers a callback invoked whenever a tumbling, sliding, or session window emits.
func (e *CEPEngine) OnWindowEmission(fn func(context.Context, WindowEmission)) {
	if fn == nil {
		return
	}
	e.mu.Lock()
	e.windowHooks = append(e.windowHooks, fn)
	e.mu.Unlock()
}

// OnPatternMatch registers a callback invoked whenever a temporal sequence pattern matches.
func (e *CEPEngine) OnPatternMatch(fn func(context.Context, PatternMatch)) {
	if fn == nil {
		return
	}
	e.mu.Lock()
	e.patternHooks = append(e.patternHooks, fn)
	e.mu.Unlock()
}

// OnStreamJoin registers a callback invoked whenever a stateful two-stream join emits.
func (e *CEPEngine) OnStreamJoin(fn func(context.Context, JoinedStreamEvent)) {
	if fn == nil {
		return
	}
	e.mu.Lock()
	e.joinHooks = append(e.joinHooks, fn)
	e.mu.Unlock()
}

// OnLateEvent registers a callback invoked when an out-of-order event arrives past WindowEnd + AllowedLateness.
func (e *CEPEngine) OnLateEvent(fn func(context.Context, LateEventRecord)) {
	if fn == nil {
		return
	}
	e.mu.Lock()
	e.lateHooks = append(e.lateHooks, fn)
	e.mu.Unlock()
}

// RegisterWindowPipeline registers or updates a Tumbling, Sliding, or Session window pipeline.
func (e *CEPEngine) RegisterWindowPipeline(spec WindowSpec) error {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.TopicPattern = strings.TrimSpace(spec.TopicPattern)
	if spec.Name == "" || spec.TopicPattern == "" {
		return ErrInvalidWindowSpec
	}
	switch spec.Type {
	case WindowTumbling:
		if spec.Size <= 0 {
			return ErrInvalidWindowSpec
		}
	case WindowSliding:
		if spec.Size <= 0 || spec.Slide <= 0 || spec.Slide > spec.Size {
			return ErrInvalidWindowSpec
		}
	case WindowSession:
		if spec.Gap <= 0 {
			return ErrInvalidWindowSpec
		}
	default:
		return ErrInvalidWindowSpec
	}
	if len(spec.Aggregations) == 0 {
		spec.Aggregations = []WindowAggregation{
			{Name: "event_count", Func: WindowAggCount},
		}
	}

	e.mu.Lock()
	e.windows[spec.Name] = &windowPipelineRunner{
		spec:          spec,
		buckets:       make(map[string]*windowBucketState),
		sessionsByKey: make(map[string][]*windowBucketState),
	}
	e.activeRuleCount.Store(int64(len(e.windows) + len(e.patterns) + len(e.joins)))
	e.mu.Unlock()
	return nil
}

// RegisterPattern registers or updates a temporal sequence pattern (FOLLOWED BY / WITHIN).
func (e *CEPEngine) RegisterPattern(spec PatternSpec) error {
	spec.Name = strings.TrimSpace(spec.Name)
	if spec.Name == "" || len(spec.Stages) == 0 {
		return ErrInvalidPatternSpec
	}
	if spec.Within <= 0 {
		spec.Within = 5 * time.Minute
	}
	if spec.Contiguity == "" {
		spec.Contiguity = ContiguityRelaxed
	}
	for i := range spec.Stages {
		spec.Stages[i].Topic = strings.TrimSpace(spec.Stages[i].Topic)
		if spec.Stages[i].Topic == "" {
			return ErrInvalidPatternSpec
		}
		if spec.Stages[i].Name == "" {
			spec.Stages[i].Name = fmt.Sprintf("stage_%d", i+1)
		}
		if spec.Stages[i].Count <= 0 {
			spec.Stages[i].Count = 1
		}
	}

	e.mu.Lock()
	e.patterns[spec.Name] = &patternRunner{
		spec:      spec,
		runsByKey: make(map[string][]*partialPatternRun),
	}
	e.activeRuleCount.Store(int64(len(e.windows) + len(e.patterns) + len(e.joins)))
	e.mu.Unlock()
	return nil
}

// RegisterPatternDSL parses a declarative FOLLOWED BY / WITHIN expression and registers the resulting PatternSpec.
func (e *CEPEngine) RegisterPatternDSL(name, expr, keyField string) (PatternSpec, error) {
	spec, err := ParsePatternDSL(name, expr)
	if err != nil {
		return PatternSpec{}, err
	}
	if strings.TrimSpace(keyField) != "" {
		spec.KeyField = strings.TrimSpace(keyField)
	}
	if err := e.RegisterPattern(spec); err != nil {
		return PatternSpec{}, err
	}
	return spec, nil
}

// RegisterStreamJoin registers or updates a stateful two-stream temporal join.
func (e *CEPEngine) RegisterStreamJoin(spec StreamJoinSpec) error {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.LeftTopic = strings.TrimSpace(spec.LeftTopic)
	spec.RightTopic = strings.TrimSpace(spec.RightTopic)
	if spec.Name == "" || spec.LeftTopic == "" || spec.RightTopic == "" || spec.Within <= 0 {
		return ErrInvalidJoinSpec
	}
	if spec.JoinType == "" {
		spec.JoinType = JoinInner
	}
	if spec.JoinType != JoinInner && spec.JoinType != JoinLeftOuter {
		return ErrInvalidJoinSpec
	}

	e.mu.Lock()
	e.joins[spec.Name] = &streamJoinRunner{
		spec:       spec,
		leftByKey:  make(map[string][]*bufferedJoinItem),
		rightByKey: make(map[string][]*bufferedJoinItem),
	}
	e.activeRuleCount.Store(int64(len(e.windows) + len(e.patterns) + len(e.joins)))
	e.mu.Unlock()
	return nil
}

// Ingest processes a StreamEvent across all matching window pipelines, CEP sequence patterns, and stream joins,
// advancing watermarks and firing any matured emissions.
func (e *CEPEngine) Ingest(ctx context.Context, ev StreamEvent) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().UTC()
	if ev.IngestionTime.IsZero() {
		ev.IngestionTime = now
	}
	if ev.EventTime.IsZero() {
		ev.EventTime = ev.IngestionTime
	} else {
		ev.EventTime = ev.EventTime.UTC()
	}
	if ev.ID == "" {
		ev.ID = randomEventID()
	}

	e.eventsIngested.Add(1)

	var (
		emittedWindows  []WindowEmission
		matchedPatterns []PatternMatch
		emittedJoins    []JoinedStreamEvent
		droppedLate     []LateEventRecord
		winHooks        []func(context.Context, WindowEmission)
		patHooks        []func(context.Context, PatternMatch)
		joinHooks       []func(context.Context, JoinedStreamEvent)
		lateHooks       []func(context.Context, LateEventRecord)
	)

	e.mu.Lock()
	if ev.EventTime.After(e.maxObserved) {
		e.maxObserved = ev.EventTime
	}

	// 1. Process Window Pipelines
	for _, wp := range e.windows {
		if !MatchesTopic(wp.spec.TopicPattern, ev.Name) {
			continue
		}
		wins, lates := e.ingestIntoWindowPipelineLocked(wp, ev)
		emittedWindows = append(emittedWindows, wins...)
		droppedLate = append(droppedLate, lates...)
	}

	// 2. Process Temporal Sequence Patterns (FOLLOWED BY / WITHIN)
	for _, pr := range e.patterns {
		matches := e.ingestIntoPatternLocked(pr, ev)
		matchedPatterns = append(matchedPatterns, matches...)
	}

	// 3. Process Stateful Stream Joins
	for _, jr := range e.joins {
		joins := e.ingestIntoJoinLocked(jr, ev)
		emittedJoins = append(emittedJoins, joins...)
	}

	e.recordOutputsLocked(emittedWindows, matchedPatterns, emittedJoins, droppedLate)
	if len(emittedWindows) > 0 && len(e.windowHooks) > 0 {
		winHooks = slices.Clone(e.windowHooks)
	}
	if len(matchedPatterns) > 0 && len(e.patternHooks) > 0 {
		patHooks = slices.Clone(e.patternHooks)
	}
	if len(emittedJoins) > 0 && len(e.joinHooks) > 0 {
		joinHooks = slices.Clone(e.joinHooks)
	}
	if len(droppedLate) > 0 && len(e.lateHooks) > 0 {
		lateHooks = slices.Clone(e.lateHooks)
	}
	e.mu.Unlock()

	if len(winHooks) > 0 || len(patHooks) > 0 || len(joinHooks) > 0 || len(lateHooks) > 0 {
		e.dispatchHooks(ctx, emittedWindows, matchedPatterns, emittedJoins, droppedLate, winHooks, patHooks, joinHooks, lateHooks)
	}
}

// AdvanceWatermark explicitly advances the event-time watermark across all window pipelines and stream joins,
// flushing any windows or left-outer joins whose end timestamps are now <= watermark.
func (e *CEPEngine) AdvanceWatermark(ctx context.Context, watermark time.Time) ([]WindowEmission, []JoinedStreamEvent) {
	if ctx == nil {
		ctx = context.Background()
	}
	wm := watermark.UTC()

	var (
		emittedWindows []WindowEmission
		emittedJoins   []JoinedStreamEvent
		winHooks       []func(context.Context, WindowEmission)
		joinHooks      []func(context.Context, JoinedStreamEvent)
	)

	e.mu.Lock()
	if wm.After(e.watermark) {
		e.watermark = wm
	}
	if wm.After(e.maxObserved) {
		e.maxObserved = wm
	}
	for _, wp := range e.windows {
		if wm.After(wp.watermark) {
			wp.watermark = wm
		}
		wins := e.flushMaturedWindowsLocked(wp)
		emittedWindows = append(emittedWindows, wins...)
	}
	for _, jr := range e.joins {
		if wm.After(jr.watermark) {
			jr.watermark = wm
		}
		joins := e.flushJoinWatermarkLocked(jr)
		emittedJoins = append(emittedJoins, joins...)
	}
	e.recordOutputsLocked(emittedWindows, nil, emittedJoins, nil)
	if len(emittedWindows) > 0 && len(e.windowHooks) > 0 {
		winHooks = slices.Clone(e.windowHooks)
	}
	if len(emittedJoins) > 0 && len(e.joinHooks) > 0 {
		joinHooks = slices.Clone(e.joinHooks)
	}
	e.mu.Unlock()

	if len(winHooks) > 0 || len(joinHooks) > 0 {
		e.dispatchHooks(ctx, emittedWindows, nil, emittedJoins, nil, winHooks, nil, joinHooks, nil)
	}
	return emittedWindows, emittedJoins
}

// FlushAll advances the watermark to infinity (far future) to force-emit all open windows and unmatched left joins.
func (e *CEPEngine) FlushAll(ctx context.Context) ([]WindowEmission, []JoinedStreamEvent) {
	return e.AdvanceWatermark(ctx, time.Now().UTC().Add(365*24*time.Hour))
}

func (e *CEPEngine) extractPartitionKey(ev StreamEvent, keyField string, extractor func(StreamEvent) string) string {
	if extractor != nil {
		if k := strings.TrimSpace(extractor(ev)); k != "" {
			return k
		}
	}
	if kf := strings.TrimSpace(keyField); kf != "" {
		if v := ev.String(kf); v != "" {
			return v
		}
	}
	if ev.Key != "" {
		return ev.Key
	}
	return "default"
}

func (e *CEPEngine) ingestIntoWindowPipelineLocked(wp *windowPipelineRunner, ev StreamEvent) ([]WindowEmission, []LateEventRecord) {
	var emitted []WindowEmission
	var dropped []LateEventRecord

	partKey := e.extractPartitionKey(ev, wp.spec.KeyField, wp.spec.KeyExtractor)
	ev.Key = partKey

	if ev.EventTime.After(wp.maxEventTime) {
		wp.maxEventTime = ev.EventTime
		candidateWM := wp.maxEventTime.Add(-wp.spec.Watermark.MaxOutOfOrderness)
		if candidateWM.After(wp.watermark) {
			wp.watermark = candidateWM
			if wp.watermark.After(e.watermark) {
				e.watermark = wp.watermark
			}
		}
	}

	switch wp.spec.Type {
	case WindowTumbling:
		sizeNs := int64(wp.spec.Size)
		evNs := ev.EventTime.UnixNano()
		startNs := (evNs / sizeNs) * sizeNs
		if evNs < 0 && evNs%sizeNs != 0 {
			startNs -= sizeNs
		}
		wStart := time.Unix(0, startNs).UTC()
		wEnd := wStart.Add(wp.spec.Size)

		// Check if event is past WindowEnd + AllowedLateness
		purgeHorizon := wEnd.Add(wp.spec.Watermark.AllowedLateness)
		if !wp.watermark.IsZero() && wp.watermark.After(purgeHorizon) {
			dropped = append(dropped, LateEventRecord{
				PipelineName: wp.spec.Name,
				Event:        ev,
				WindowEnd:    wEnd,
				Watermark:    wp.watermark,
				DroppedAt:    time.Now().UTC(),
				Reason:       "event_time older than watermark minus allowed_lateness",
			})
			return emitted, dropped
		}

		bucketID := fmt.Sprintf("%s|%s|%d", ev.TenantID, partKey, startNs)
		b, ok := wp.buckets[bucketID]
		if !ok {
			b = &windowBucketState{
				key:      partKey,
				tenantID: ev.TenantID,
				start:    wStart,
				end:      wEnd,
			}
			wp.buckets[bucketID] = b
		}
		b.events = append(b.events, ev)
		b.dirty = true
		if wp.spec.EmitOnEachArrival && (wp.watermark.IsZero() || wp.watermark.Before(b.end)) {
			isLate := b.emittedOnce
			b.revision++
			b.emittedOnce = true
			b.dirty = false
			emitted = append(emitted, e.buildWindowEmission(wp, b, isLate))
		}

	case WindowSliding:
		sizeNs := int64(wp.spec.Size)
		slideNs := int64(wp.spec.Slide)
		evNs := ev.EventTime.UnixNano()
		lastStartNs := (evNs / slideNs) * slideNs
		if evNs < 0 && evNs%slideNs != 0 {
			lastStartNs -= slideNs
		}
		firstStartNs := lastStartNs - sizeNs + slideNs

		acceptedAny := false
		var latestEnd time.Time
		for startNs := firstStartNs; startNs <= lastStartNs; startNs += slideNs {
			wStart := time.Unix(0, startNs).UTC()
			wEnd := wStart.Add(wp.spec.Size)
			if ev.EventTime.Before(wStart) || !ev.EventTime.Before(wEnd) {
				continue
			}
			latestEnd = wEnd
			purgeHorizon := wEnd.Add(wp.spec.Watermark.AllowedLateness)
			if !wp.watermark.IsZero() && wp.watermark.After(purgeHorizon) {
				continue
			}
			acceptedAny = true
			bucketID := fmt.Sprintf("%s|%s|%d", ev.TenantID, partKey, startNs)
			b, ok := wp.buckets[bucketID]
			if !ok {
				b = &windowBucketState{
					key:      partKey,
					tenantID: ev.TenantID,
					start:    wStart,
					end:      wEnd,
				}
				wp.buckets[bucketID] = b
			}
			b.events = append(b.events, ev)
			b.dirty = true
			if wp.spec.EmitOnEachArrival && (wp.watermark.IsZero() || wp.watermark.Before(b.end)) {
				isLate := b.emittedOnce
				b.revision++
				b.emittedOnce = true
				b.dirty = false
				emitted = append(emitted, e.buildWindowEmission(wp, b, isLate))
			}
		}
		if !acceptedAny {
			dropped = append(dropped, LateEventRecord{
				PipelineName: wp.spec.Name,
				Event:        ev,
				WindowEnd:    latestEnd,
				Watermark:    wp.watermark,
				DroppedAt:    time.Now().UTC(),
				Reason:       "event_time older than all sliding windows plus allowed_lateness",
			})
			return emitted, dropped
		}

	case WindowSession:
		sessionKey := ev.TenantID + "|" + partKey
		evStart := ev.EventTime
		evEnd := ev.EventTime.Add(wp.spec.Gap)
		purgeHorizon := evEnd.Add(wp.spec.Watermark.AllowedLateness)
		if !wp.watermark.IsZero() && wp.watermark.After(purgeHorizon) {
			dropped = append(dropped, LateEventRecord{
				PipelineName: wp.spec.Name,
				Event:        ev,
				WindowEnd:    evEnd,
				Watermark:    wp.watermark,
				DroppedAt:    time.Now().UTC(),
				Reason:       "session event_time older than watermark minus allowed_lateness",
			})
			return emitted, dropped
		}

		sessions := wp.sessionsByKey[sessionKey]
		newSess := &windowBucketState{
			key:      partKey,
			tenantID: ev.TenantID,
			start:    evStart,
			end:      evEnd,
			events:   []StreamEvent{ev},
			dirty:    true,
		}
		sessions = append(sessions, newSess)
		// Sort sessions by start time and merge any overlapping or touching intervals [start, end]
		sort.Slice(sessions, func(i, j int) bool {
			return sessions[i].start.Before(sessions[j].start)
		})
		merged := make([]*windowBucketState, 0, len(sessions))
		for _, s := range sessions {
			if len(merged) == 0 {
				merged = append(merged, s)
				continue
			}
			prev := merged[len(merged)-1]
			if !s.start.After(prev.end) {
				// Merge s into prev!
				if s.end.After(prev.end) {
					prev.end = s.end
				}
				if s.start.Before(prev.start) {
					prev.start = s.start
				}
				prev.events = append(prev.events, s.events...)
				if s.revision > prev.revision {
					prev.revision = s.revision
				}
				if s.emittedOnce {
					prev.emittedOnce = true
				}
				prev.dirty = true
			} else {
				merged = append(merged, s)
			}
		}
		wp.sessionsByKey[sessionKey] = merged
		if wp.spec.EmitOnEachArrival {
			for _, s := range merged {
				if s.dirty {
					isLate := s.emittedOnce
					s.revision++
					s.emittedOnce = true
					s.dirty = false
					emitted = append(emitted, e.buildWindowEmission(wp, s, isLate))
				}
			}
		}
	}

	// Flush any other windows that matured due to the new watermark
	flushed := e.flushMaturedWindowsLocked(wp)
	emitted = append(emitted, flushed...)
	return emitted, dropped
}

func (e *CEPEngine) flushMaturedWindowsLocked(wp *windowPipelineRunner) []WindowEmission {
	if wp.watermark.IsZero() {
		return nil
	}
	var emitted []WindowEmission

	if wp.spec.Type == WindowSession {
		for sk, sessions := range wp.sessionsByKey {
			var kept []*windowBucketState
			for _, b := range sessions {
				if !wp.watermark.Before(b.end) && b.dirty {
					isLate := b.emittedOnce
					b.revision++
					b.emittedOnce = true
					b.dirty = false
					emitted = append(emitted, e.buildWindowEmission(wp, b, isLate))
				}
				purgeAt := b.end.Add(wp.spec.Watermark.AllowedLateness)
				if !wp.watermark.After(purgeAt) {
					kept = append(kept, b)
				}
			}
			if len(kept) == 0 {
				delete(wp.sessionsByKey, sk)
			} else {
				wp.sessionsByKey[sk] = kept
			}
		}
		return emitted
	}

	// Deterministic order by windowStart, then key
	keys := make([]string, 0, len(wp.buckets))
	for k := range wp.buckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		b := wp.buckets[k]
		if !wp.watermark.Before(b.end) && b.dirty {
			isLate := b.emittedOnce
			b.revision++
			b.emittedOnce = true
			b.dirty = false
			emitted = append(emitted, e.buildWindowEmission(wp, b, isLate))
		}
		purgeAt := b.end.Add(wp.spec.Watermark.AllowedLateness)
		if wp.watermark.After(purgeAt) {
			delete(wp.buckets, k)
		}
	}
	return emitted
}

func (e *CEPEngine) buildWindowEmission(wp *windowPipelineRunner, b *windowBucketState, isLate bool) WindowEmission {
	sortedEvents := make([]StreamEvent, len(b.events))
	copy(sortedEvents, b.events)
	sort.SliceStable(sortedEvents, func(i, j int) bool {
		return sortedEvents[i].EventTime.Before(sortedEvents[j].EventTime)
	})

	aggs := make(map[string]any, len(wp.spec.Aggregations)+1)
	if wp.spec.ReduceFunc != nil {
		for k, v := range wp.spec.ReduceFunc(sortedEvents) {
			aggs[k] = v
		}
	}
	for _, spec := range wp.spec.Aggregations {
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			name = string(spec.Func) + "_" + spec.Field
		}
		aggs[name] = computeWindowAgg(spec, sortedEvents)
	}

	var retained []StreamEvent
	if wp.spec.RetainEvents {
		retained = sortedEvents
	}

	id := fmt.Sprintf("%s|%s|%s|%d", wp.spec.Name, b.tenantID, b.key, b.start.UnixNano())
	return WindowEmission{
		ID:               id,
		PipelineName:     wp.spec.Name,
		WindowType:       wp.spec.Type,
		Key:              b.key,
		TenantID:         b.tenantID,
		WindowStart:      b.start,
		WindowEnd:        b.end,
		Watermark:        wp.watermark,
		EventCount:       len(sortedEvents),
		Revision:         b.revision,
		IsLateRefinement: isLate,
		Aggregates:       aggs,
		Events:           retained,
		EmittedAt:        time.Now().UTC(),
	}
}

func computeWindowAgg(spec WindowAggregation, events []StreamEvent) any {
	switch spec.Func {
	case WindowAggCount:
		if strings.TrimSpace(spec.Field) == "" {
			return len(events)
		}
		cnt := 0
		for _, ev := range events {
			if v, ok := ev.Field(spec.Field); ok && v != nil {
				cnt++
			}
		}
		return cnt
	case WindowAggCountDistinct:
		seen := make(map[string]struct{}, len(events))
		for _, ev := range events {
			if s := ev.String(spec.Field); s != "" {
				seen[s] = struct{}{}
			}
		}
		return len(seen)
	case WindowAggSum:
		sum := 0.0
		for _, ev := range events {
			if fv, ok := ev.Float64(spec.Field); ok {
				sum += fv
			}
		}
		return roundCEPMetric(sum)
	case WindowAggAvg:
		sum := 0.0
		cnt := 0
		for _, ev := range events {
			if fv, ok := ev.Float64(spec.Field); ok {
				sum += fv
				cnt++
			}
		}
		if cnt == 0 {
			return 0.0
		}
		return roundCEPMetric(sum / float64(cnt))
	case WindowAggMin:
		minVal := 0.0
		found := false
		for _, ev := range events {
			if fv, ok := ev.Float64(spec.Field); ok {
				if !found || fv < minVal {
					minVal = fv
					found = true
				}
			}
		}
		return roundCEPMetric(minVal)
	case WindowAggMax:
		maxVal := 0.0
		found := false
		for _, ev := range events {
			if fv, ok := ev.Float64(spec.Field); ok {
				if !found || fv > maxVal {
					maxVal = fv
					found = true
				}
			}
		}
		return roundCEPMetric(maxVal)
	case WindowAggFirst:
		for _, ev := range events {
			if v, ok := ev.Field(spec.Field); ok && v != nil {
				return v
			}
		}
		return nil
	case WindowAggLast:
		for i := len(events) - 1; i >= 0; i-- {
			if v, ok := events[i].Field(spec.Field); ok && v != nil {
				return v
			}
		}
		return nil
	case WindowAggP50, WindowAggP95, WindowAggP99:
		vals := make([]float64, 0, len(events))
		for _, ev := range events {
			if fv, ok := ev.Float64(spec.Field); ok {
				vals = append(vals, fv)
			}
		}
		if len(vals) == 0 {
			return 0.0
		}
		sort.Float64s(vals)
		q := 0.50
		if spec.Func == WindowAggP95 {
			q = 0.95
		} else if spec.Func == WindowAggP99 {
			q = 0.99
		}
		pos := q * float64(len(vals)-1)
		lo := int(math.Floor(pos))
		hi := int(math.Ceil(pos))
		if lo == hi || hi >= len(vals) {
			return roundCEPMetric(vals[lo])
		}
		frac := pos - float64(lo)
		return roundCEPMetric(vals[lo]*(1-frac) + vals[hi]*frac)
	default:
		return len(events)
	}
}

func (e *CEPEngine) ingestIntoPatternLocked(pr *patternRunner, ev StreamEvent) []PatternMatch {
	partKey := e.extractPartitionKey(ev, pr.spec.KeyField, pr.spec.KeyExtractor)
	ev.Key = partKey
	runKey := ev.TenantID + "|" + partKey

	activeRuns := pr.runsByKey[runKey]
	var nextRuns []*partialPatternRun
	var matches []PatternMatch

	// 1. Advance or prune existing partial runs
	for _, run := range activeRuns {
		if ev.EventTime.Sub(run.firstEventTime) > pr.spec.Within {
			// Expired partial match
			continue
		}
		if ev.EventTime.Before(run.firstEventTime) {
			// Out-of-order before start of this run; keep run intact
			nextRuns = append(nextRuns, run)
			continue
		}

		// Consume any negated stages at run.stageIdx:
		// If the incoming event matches a Negated stage, this partial run is VETOED (aborted)!
		vetoed := false
		targetIdx := run.stageIdx
		for targetIdx < len(pr.spec.Stages) && pr.spec.Stages[targetIdx].Negated {
			negStage := pr.spec.Stages[targetIdx]
			if stageMatchesEvent(negStage, ev, run.stages) {
				vetoed = true
				break
			}
			targetIdx++
		}
		if vetoed {
			continue
		}
		if targetIdx >= len(pr.spec.Stages) {
			continue
		}

		targetStage := pr.spec.Stages[targetIdx]
		if stageMatchesEvent(targetStage, ev, run.stages) {
			run.matchedEvents = append(run.matchedEvents, ev)
			run.currentCount++
			stageKey := targetStage.Name
			if targetStage.Count > 1 {
				run.stages[fmt.Sprintf("%s#%d", stageKey, run.currentCount)] = ev
			}
			run.stages[stageKey] = ev

			if run.currentCount >= targetStage.Count {
				run.stageIdx = targetIdx + 1
				run.currentCount = 0
			} else {
				run.stageIdx = targetIdx
			}

			if run.stageIdx >= len(pr.spec.Stages) {
				// Pattern completed!
				matches = append(matches, PatternMatch{
					ID:             fmt.Sprintf("pat_%s_%s_%d", pr.spec.Name, partKey, ev.EventTime.UnixNano()),
					PatternName:    pr.spec.Name,
					Key:            partKey,
					TenantID:       ev.TenantID,
					MatchedEvents:  slices.Clone(run.matchedEvents),
					Stages:         run.stages,
					FirstEventTime: run.firstEventTime,
					LastEventTime:  ev.EventTime,
					SpanDuration:   ev.EventTime.Sub(run.firstEventTime),
					Watermark:      e.watermark,
					MatchedAt:      time.Now().UTC(),
				})
			} else {
				nextRuns = append(nextRuns, run)
			}
		} else if pr.spec.Contiguity == ContiguityRelaxed {
			// Relaxed contiguity preserves partial run across non-matching events
			nextRuns = append(nextRuns, run)
		}
		// Under ContiguityStrict, a non-matching event for the same key drops the partial run.
	}

	// 2. Check if ev can start a new partial run at stage 0 (only if no active run at stage 0 just consumed this exact event)
	firstStage := pr.spec.Stages[0]
	if !firstStage.Negated && len(activeRuns) == 0 && stageMatchesEvent(firstStage, ev, nil) {
		stagesMap := map[string]StreamEvent{
			firstStage.Name: ev,
		}
		if firstStage.Count > 1 {
			stagesMap[firstStage.Name+"#1"] = ev
		}
		stageIdx := 0
		currCount := 1
		if currCount >= firstStage.Count {
			stageIdx = 1
			currCount = 0
		}
		if stageIdx >= len(pr.spec.Stages) {
			matches = append(matches, PatternMatch{
				ID:             fmt.Sprintf("pat_%s_%s_%d", pr.spec.Name, partKey, ev.EventTime.UnixNano()),
				PatternName:    pr.spec.Name,
				Key:            partKey,
				TenantID:       ev.TenantID,
				MatchedEvents:  []StreamEvent{ev},
				Stages:         stagesMap,
				FirstEventTime: ev.EventTime,
				LastEventTime:  ev.EventTime,
				SpanDuration:   0,
				Watermark:      e.watermark,
				MatchedAt:      time.Now().UTC(),
			})
		} else {
			nextRuns = append(nextRuns, &partialPatternRun{
				key:            partKey,
				tenantID:       ev.TenantID,
				stageIdx:       stageIdx,
				currentCount:   currCount,
				matchedEvents:  []StreamEvent{ev},
				stages:         stagesMap,
				firstEventTime: ev.EventTime,
			})
		}
	}

	if len(nextRuns) == 0 {
		delete(pr.runsByKey, runKey)
	} else {
		pr.runsByKey[runKey] = nextRuns
	}
	return matches
}

func stageMatchesEvent(st PatternStage, ev StreamEvent, prior map[string]StreamEvent) bool {
	if !MatchesTopic(st.Topic, ev.Name) {
		return false
	}
	for k, expected := range st.WhereEquals {
		if ev.String(k) != expected {
			return false
		}
	}
	for k, minV := range st.MinNumeric {
		fv, ok := ev.Float64(k)
		if !ok || fv < minV {
			return false
		}
	}
	for k, maxV := range st.MaxNumeric {
		fv, ok := ev.Float64(k)
		if !ok || fv > maxV {
			return false
		}
	}
	if st.Predicate != nil && !st.Predicate(ev, prior) {
		return false
	}
	return true
}

func (e *CEPEngine) ingestIntoJoinLocked(jr *streamJoinRunner, ev StreamEvent) []JoinedStreamEvent {
	matchesLeft := MatchesTopic(jr.spec.LeftTopic, ev.Name)
	matchesRight := MatchesTopic(jr.spec.RightTopic, ev.Name)
	if !matchesLeft && !matchesRight {
		return nil
	}

	if ev.EventTime.After(jr.maxEventTime) {
		jr.maxEventTime = ev.EventTime
		candidateWM := jr.maxEventTime.Add(-jr.spec.Watermark.MaxOutOfOrderness)
		if candidateWM.After(jr.watermark) {
			jr.watermark = candidateWM
		}
	}

	var out []JoinedStreamEvent

	if matchesLeft {
		lKey := e.extractPartitionKey(ev, jr.spec.LeftKeyField, nil)
		ev.Key = lKey
		compositeKey := ev.TenantID + "|" + lKey
		lItem := &bufferedJoinItem{event: ev}
		jr.leftByKey[compositeKey] = append(jr.leftByKey[compositeKey], lItem)

		for _, rItem := range jr.rightByKey[compositeKey] {
			delta := rItem.event.EventTime.Sub(ev.EventTime)
			if delta < -jr.spec.Within || delta > jr.spec.Within {
				continue
			}
			if jr.spec.Predicate != nil && !jr.spec.Predicate(ev, rItem.event) {
				continue
			}
			lItem.matched = true
			rItem.matched = true
			rCopy := rItem.event
			out = append(out, e.buildJoinedEvent(jr, lKey, ev, &rCopy, false))
		}
	}

	if matchesRight {
		rKey := e.extractPartitionKey(ev, jr.spec.RightKeyField, nil)
		ev.Key = rKey
		compositeKey := ev.TenantID + "|" + rKey
		rItem := &bufferedJoinItem{event: ev}
		jr.rightByKey[compositeKey] = append(jr.rightByKey[compositeKey], rItem)

		for _, lItem := range jr.leftByKey[compositeKey] {
			delta := ev.EventTime.Sub(lItem.event.EventTime)
			if delta < -jr.spec.Within || delta > jr.spec.Within {
				continue
			}
			if jr.spec.Predicate != nil && !jr.spec.Predicate(lItem.event, ev) {
				continue
			}
			lItem.matched = true
			rItem.matched = true
			rCopy := ev
			out = append(out, e.buildJoinedEvent(jr, rKey, lItem.event, &rCopy, false))
		}
	}

	flushed := e.flushJoinWatermarkLocked(jr)
	out = append(out, flushed...)
	return out
}

func (e *CEPEngine) flushJoinWatermarkLocked(jr *streamJoinRunner) []JoinedStreamEvent {
	if jr.watermark.IsZero() {
		return nil
	}
	var out []JoinedStreamEvent
	expireHorizon := jr.watermark.Add(-jr.spec.Within).Add(-jr.spec.Watermark.AllowedLateness)

	for ck, items := range jr.leftByKey {
		var kept []*bufferedJoinItem
		for _, item := range items {
			if item.event.EventTime.Before(expireHorizon) {
				if jr.spec.JoinType == JoinLeftOuter && !item.matched {
					item.matched = true
					out = append(out, e.buildJoinedEvent(jr, item.event.Key, item.event, nil, true))
				}
				continue
			}
			kept = append(kept, item)
		}
		if len(kept) == 0 {
			delete(jr.leftByKey, ck)
		} else {
			jr.leftByKey[ck] = kept
		}
	}

	for ck, items := range jr.rightByKey {
		var kept []*bufferedJoinItem
		for _, item := range items {
			if !item.event.EventTime.Before(expireHorizon) {
				kept = append(kept, item)
			}
		}
		if len(kept) == 0 {
			delete(jr.rightByKey, ck)
		} else {
			jr.rightByKey[ck] = kept
		}
	}
	return out
}

func (e *CEPEngine) buildJoinedEvent(jr *streamJoinRunner, key string, left StreamEvent, right *StreamEvent, unmatchedLeft bool) JoinedStreamEvent {
	var projected map[string]any
	if jr.spec.Project != nil {
		projected = jr.spec.Project(left, right)
	} else {
		projected = make(map[string]any, len(left.Payload)+8)
		for k, v := range left.Payload {
			projected["left."+k] = v
			projected[k] = v
		}
		if right != nil {
			for k, v := range right.Payload {
				projected["right."+k] = v
				if _, exists := projected[k]; !exists {
					projected[k] = v
				}
			}
		}
	}
	evTime := left.EventTime
	var delta time.Duration
	rightID := "none"
	if right != nil {
		delta = right.EventTime.Sub(left.EventTime)
		if right.EventTime.After(evTime) {
			evTime = right.EventTime
		}
		rightID = right.ID
	}
	return JoinedStreamEvent{
		ID:            fmt.Sprintf("join_%s_%s_%s_%s", jr.spec.Name, key, left.ID, rightID),
		JoinName:      jr.spec.Name,
		JoinType:      jr.spec.JoinType,
		Key:           key,
		TenantID:      left.TenantID,
		Left:          left,
		Right:         right,
		UnmatchedLeft: unmatchedLeft,
		EventTime:     evTime,
		TimeDelta:     delta,
		Projected:     projected,
		EmittedAt:     time.Now().UTC(),
	}
}

func (e *CEPEngine) recordOutputsLocked(wins []WindowEmission, pats []PatternMatch, joins []JoinedStreamEvent, lates []LateEventRecord) {
	for _, w := range wins {
		e.windowsEmitted.Add(1)
		if w.IsLateRefinement {
			e.lateRefinements.Add(1)
		}
		e.recentWindows = appendBounded(e.recentWindows, w, e.historyLimit)
	}
	for _, p := range pats {
		e.patternMatches.Add(1)
		e.recentPatterns = appendBounded(e.recentPatterns, p, e.historyLimit)
	}
	for _, j := range joins {
		e.joinedEventsEmitted.Add(1)
		e.recentJoins = appendBounded(e.recentJoins, j, e.historyLimit)
	}
	for _, l := range lates {
		e.droppedLateEvents.Add(1)
		e.recentLate = appendBounded(e.recentLate, l, e.historyLimit)
	}
}

func (e *CEPEngine) dispatchHooks(
	ctx context.Context,
	wins []WindowEmission,
	pats []PatternMatch,
	joins []JoinedStreamEvent,
	lates []LateEventRecord,
	winHooks []func(context.Context, WindowEmission),
	patHooks []func(context.Context, PatternMatch),
	joinHooks []func(context.Context, JoinedStreamEvent),
	lateHooks []func(context.Context, LateEventRecord),
) {
	for _, w := range wins {
		for _, fn := range winHooks {
			fn(ctx, w)
		}
	}
	for _, p := range pats {
		for _, fn := range patHooks {
			fn(ctx, p)
		}
	}
	for _, j := range joins {
		for _, fn := range joinHooks {
			fn(ctx, j)
		}
	}
	for _, l := range lates {
		for _, fn := range lateHooks {
			fn(ctx, l)
		}
	}
}

// RecentWindowEmissions returns a snapshot of recent window emissions.
func (e *CEPEngine) RecentWindowEmissions() []WindowEmission {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.recentWindows)
}

// RecentPatternMatches returns a snapshot of recent temporal sequence pattern matches.
func (e *CEPEngine) RecentPatternMatches() []PatternMatch {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.recentPatterns)
}

// RecentJoinedEvents returns a snapshot of recent stateful stream join emissions.
func (e *CEPEngine) RecentJoinedEvents() []JoinedStreamEvent {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.recentJoins)
}

// RecentLateEvents returns a snapshot of recent dropped late events.
func (e *CEPEngine) RecentLateEvents() []LateEventRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.recentLate)
}

// WindowSpecs returns all registered WindowSpecs sorted by name.
func (e *CEPEngine) WindowSpecs() []WindowSpec {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]WindowSpec, 0, len(e.windows))
	for _, wp := range e.windows {
		out = append(out, wp.spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// PatternSpecs returns all registered PatternSpecs sorted by name.
func (e *CEPEngine) PatternSpecs() []PatternSpec {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]PatternSpec, 0, len(e.patterns))
	for _, pr := range e.patterns {
		out = append(out, pr.spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// StreamJoinSpecs returns all registered StreamJoinSpecs sorted by name.
func (e *CEPEngine) StreamJoinSpecs() []StreamJoinSpec {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]StreamJoinSpec, 0, len(e.joins))
	for _, jr := range e.joins {
		out = append(out, jr.spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Stats returns a point-in-time telemetry snapshot of the CEPEngine.
func (e *CEPEngine) Stats() CEPStats {
	e.mu.RLock()
	defer e.mu.RUnlock()
	openWins := 0
	for _, wp := range e.windows {
		openWins += len(wp.buckets)
		for _, sessList := range wp.sessionsByKey {
			openWins += len(sessList)
		}
	}
	openPats := 0
	for _, pr := range e.patterns {
		for _, runs := range pr.runsByKey {
			openPats += len(runs)
		}
	}
	bufferedJoins := 0
	for _, jr := range e.joins {
		for _, l := range jr.leftByKey {
			bufferedJoins += len(l)
		}
		for _, r := range jr.rightByKey {
			bufferedJoins += len(r)
		}
	}
	maxObs := e.maxObserved
	if fastNS := e.maxObservedNano.Load(); fastNS > 0 {
		fastTime := time.Unix(0, fastNS).UTC()
		if fastTime.After(maxObs) {
			maxObs = fastTime
		}
	}
	return CEPStats{
		EventsIngested:        e.eventsIngested.Load(),
		WindowsEmitted:        e.windowsEmitted.Load(),
		LateRefinements:       e.lateRefinements.Load(),
		DroppedLateEvents:     e.droppedLateEvents.Load(),
		PatternMatches:        e.patternMatches.Load(),
		JoinedEventsEmitted:   e.joinedEventsEmitted.Load(),
		MaxObservedTime:       maxObs,
		CurrentWatermark:      e.watermark,
		ActiveWindowPipelines: len(e.windows),
		ActivePatterns:        len(e.patterns),
		ActiveJoins:           len(e.joins),
		OpenWindowStates:      openWins,
		OpenPatternStates:     openPats,
		BufferedJoinEvents:    bufferedJoins,
	}
}

func appendBounded[T any](slice []T, item T, limit int) []T {
	if limit <= 0 {
		limit = 256
	}
	if len(slice) >= limit {
		copy(slice, slice[1:])
		slice[len(slice)-1] = item
		return slice
	}
	return append(slice, item)
}

func coercePayloadToMap(p any) map[string]any {
	if p == nil {
		return map[string]any{}
	}
	switch v := p.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, val := range v {
			out[k] = val
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(v))
		for k, val := range v {
			out[k] = val
		}
		return out
	default:
		raw, err := json.Marshal(p)
		if err != nil {
			return map[string]any{"value": p}
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil || m == nil {
			return map[string]any{"value": p}
		}
		return m
	}
}

func coerceAnyToString(v any) string {
	if v == nil {
		return ""
	}
	switch tv := v.(type) {
	case string:
		return tv
	case time.Time:
		return tv.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(v)
	}
}

func coerceAnyToFloat64(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case float32:
		return float64(tv), true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case int32:
		return float64(tv), true
	case uint:
		return float64(tv), true
	case uint64:
		return float64(tv), true
	case json.Number:
		fv, err := tv.Float64()
		return fv, err == nil
	case string:
		fv, err := strconv.ParseFloat(strings.TrimSpace(tv), 64)
		return fv, err == nil
	default:
		return 0, false
	}
}

func parseFlexibleEventTime(v any) (time.Time, bool) {
	switch tv := v.(type) {
	case time.Time:
		if tv.IsZero() {
			return time.Time{}, false
		}
		return tv.UTC(), true
	case *time.Time:
		if tv == nil || tv.IsZero() {
			return time.Time{}, false
		}
		return tv.UTC(), true
	case int64:
		if tv > 1e16 {
			return time.Unix(0, tv).UTC(), true
		}
		if tv > 1e11 {
			return time.UnixMilli(tv).UTC(), true
		}
		return time.Unix(tv, 0).UTC(), true
	case float64:
		return parseFlexibleEventTime(int64(tv))
	case string:
		s := strings.TrimSpace(tv)
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC(), true
			}
		}
		if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
			return parseFlexibleEventTime(iv)
		}
	}
	return time.Time{}, false
}

var cepEventSeq atomic.Uint64

func randomEventID() string {
	seq := cepEventSeq.Add(1)
	var buf [48]byte
	b := append(buf[:0], "cep_ev_"...)
	b = strconv.AppendInt(b, time.Now().UTC().UnixNano(), 10)
	b = append(b, '_')
	b = strconv.AppendUint(b, seq, 10)
	return string(b)
}

func roundCEPMetric(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*1e6) / 1e6
}
