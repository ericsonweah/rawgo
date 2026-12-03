package eventsource

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrConcurrencyConflict = errors.New("eventsource: optimistic concurrency version conflict")
	ErrStreamNotFound      = errors.New("eventsource: aggregate stream not found")
	ErrProjectionNotFound  = errors.New("eventsource: CQRS projection not found")
)

// DomainEvent represents an immutable domain event in an aggregate stream.
type DomainEvent struct {
	GlobalSeq     int64          `json:"global_seq"`
	StreamID      string         `json:"stream_id"`
	Version       int            `json:"version"`
	EventType     string         `json:"event_type"`
	SchemaVersion int            `json:"schema_version"`
	SubjectID     string         `json:"subject_id,omitempty"`
	Payload       map[string]any `json:"payload"`
	Timestamp     time.Time      `json:"timestamp"`
	PrevHash      string         `json:"prev_hash,omitempty"`
	EventHash     string         `json:"event_hash,omitempty"`
}

// Snapshot stores a materialized aggregate state at a specific stream Version.
type Snapshot struct {
	StreamID  string         `json:"stream_id"`
	Version   int            `json:"version"`
	State     map[string]any `json:"state"`
	CreatedAt time.Time      `json:"created_at"`
}

// UpcasterFunc transforms an event payload from one schema version to the next.
type UpcasterFunc func(payload map[string]any) map[string]any

type upcasterRule struct {
	fromVer int
	toVer   int
	fn      UpcasterFunc
}

// ReducerFunc folds a single DomainEvent onto the current aggregate state map.
type ReducerFunc func(state map[string]any, ev DomainEvent) map[string]any

// ProjectionFunc processes an upcasted DomainEvent into a CQRS read model.
type ProjectionFunc func(ev DomainEvent) error

type projectionRunner struct {
	name          string
	lastGlobalSeq int64
	fn            ProjectionFunc
	resetFn       func()
}

// StateDiffEntry describes a field change between two versions of an aggregate during time-travel debugging.
type StateDiffEntry struct {
	Field    string `json:"field"`
	Before   any    `json:"before"`
	After    any    `json:"after"`
}

// TimeTravelInspection summarizes the reconstructed aggregate state and applied events at a point in time.
type TimeTravelInspection struct {
	StreamID        string         `json:"stream_id"`
	TargetVersion   int            `json:"target_version"`
	SnapshotUsedVer int            `json:"snapshot_used_version"`
	EventsApplied   int            `json:"events_applied"`
	State           map[string]any `json:"state"`
}

// Engine manages aggregate event streams, rolling snapshots, schema upcasters,
// CQRS read-model projections, and temporal time-travel debugging.
type Engine struct {
	mu          sync.RWMutex
	globalSeq   int64
	streams     map[string][]DomainEvent
	snapshots   map[string][]Snapshot // sorted ascending by Version
	upcasters   map[string][]upcasterRule
	projections map[string]*projectionRunner
	reducer     ReducerFunc
}

// NewEngine creates an Event-Sourcing Engine with an optional default state ReducerFunc.
func NewEngine(defaultReducer ReducerFunc) *Engine {
	if defaultReducer == nil {
		defaultReducer = DefaultMapMergeReducer
	}
	return &Engine{
		streams:     make(map[string][]DomainEvent),
		snapshots:   make(map[string][]Snapshot),
		upcasters:   make(map[string][]upcasterRule),
		projections: make(map[string]*projectionRunner),
		reducer:     defaultReducer,
	}
}

// DefaultMapMergeReducer merges each event's payload keys into state (and accumulates numeric "delta_*" keys into their base field).
func DefaultMapMergeReducer(state map[string]any, ev DomainEvent) map[string]any {
	out := cloneMap(state)
	for k, v := range ev.Payload {
		if strings.HasPrefix(k, "delta_") {
			baseKey := strings.TrimPrefix(k, "delta_")
			cur, _ := toFloat64(out[baseKey])
			d, _ := toFloat64(v)
			out[baseKey] = cur + d
			continue
		}
		out[k] = v
	}
	out["_version"] = ev.Version
	out["_last_event_type"] = ev.EventType
	return out
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// RegisterUpcaster registers a schema migration rule for eventType from fromVersion to toVersion.
func (e *Engine) RegisterUpcaster(eventType string, fromVersion, toVersion int, fn UpcasterFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	et := strings.TrimSpace(eventType)
	e.upcasters[et] = append(e.upcasters[et], upcasterRule{
		fromVer: fromVersion,
		toVer:   toVersion,
		fn:      fn,
	})
	sort.Slice(e.upcasters[et], func(i, j int) bool {
		return e.upcasters[et][i].fromVer < e.upcasters[et][j].fromVer
	})
}

func (e *Engine) applyUpcastersLocked(ev DomainEvent) DomainEvent {
	rules := e.upcasters[ev.EventType]
	if len(rules) == 0 {
		ev.Payload = cloneMap(ev.Payload)
		return ev
	}
	curVer := ev.SchemaVersion
	if curVer <= 0 {
		curVer = 1
	}
	payload := cloneMap(ev.Payload)
	for _, r := range rules {
		if r.fromVer == curVer {
			payload = r.fn(cloneMap(payload))
			curVer = r.toVer
		}
	}
	ev.SchemaVersion = curVer
	ev.Payload = payload
	return ev
}

// AppendEvents appends one or more new DomainEvents to streamID if the current stream version matches expectedVersion.
// Pass expectedVersion = -1 to bypass optimistic concurrency checks (append unconditionally).
func (e *Engine) AppendEvents(streamID string, expectedVersion int, events ...DomainEvent) ([]DomainEvent, error) {
	streamID = strings.TrimSpace(streamID)
	if streamID == "" {
		return nil, ErrStreamNotFound
	}

	e.mu.Lock()
	current := e.streams[streamID]
	currentVer := len(current)
	if expectedVersion >= 0 && currentVer != expectedVersion {
		e.mu.Unlock()
		return nil, fmt.Errorf("%w: stream %q at v%d, expected v%d",
			ErrConcurrencyConflict, streamID, currentVer, expectedVersion)
	}

	appended := make([]DomainEvent, 0, len(events))
	for _, ev := range events {
		e.globalSeq++
		currentVer++
		if ev.SchemaVersion <= 0 {
			ev.SchemaVersion = 1
		}
		if ev.Timestamp.IsZero() {
			ev.Timestamp = time.Now().UTC()
		}
		ev.GlobalSeq = e.globalSeq
		ev.StreamID = streamID
		ev.Version = currentVer
		ev.Payload = cloneMap(ev.Payload)
		current = append(current, ev)
		appended = append(appended, e.applyUpcastersLocked(ev))
	}
	e.streams[streamID] = current
	e.mu.Unlock()

	return appended, nil
}

// ReadStream returns all upcasted events for streamID in version order.
func (e *Engine) ReadStream(streamID string) ([]DomainEvent, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	evs, ok := e.streams[strings.TrimSpace(streamID)]
	if !ok {
		return nil, ErrStreamNotFound
	}
	out := make([]DomainEvent, len(evs))
	for i, ev := range evs {
		out[i] = e.applyUpcastersLocked(ev)
	}
	return out, nil
}

// SaveSnapshot captures and stores a materialized snapshot of streamID at version.
func (e *Engine) SaveSnapshot(streamID string, version int) (Snapshot, error) {
	insp, err := e.ReplayAtVersion(streamID, version)
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{
		StreamID:  strings.TrimSpace(streamID),
		Version:   insp.TargetVersion,
		State:     cloneMap(insp.State),
		CreatedAt: time.Now().UTC(),
	}
	e.mu.Lock()
	snaps := append(e.snapshots[snap.StreamID], snap)
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].Version < snaps[j].Version })
	e.snapshots[snap.StreamID] = snaps
	e.mu.Unlock()
	return snap, nil
}

// ReplayAtVersion reconstructs the aggregate state at targetVersion (or latest if targetVersion <= 0),
// starting from the highest snapshot with Version <= targetVersion.
func (e *Engine) ReplayAtVersion(streamID string, targetVersion int) (TimeTravelInspection, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.replayAtVersionLocked(strings.TrimSpace(streamID), targetVersion)
}

func (e *Engine) replayAtVersionLocked(streamID string, targetVersion int) (TimeTravelInspection, error) {
	evs, ok := e.streams[streamID]
	if !ok || len(evs) == 0 {
		return TimeTravelInspection{}, ErrStreamNotFound
	}
	if targetVersion <= 0 || targetVersion > len(evs) {
		targetVersion = len(evs)
	}

	state := make(map[string]any)
	startVer := 0
	for _, sn := range e.snapshots[streamID] {
		if sn.Version <= targetVersion && sn.Version > startVer {
			startVer = sn.Version
			state = cloneMap(sn.State)
		}
	}

	applied := 0
	for i := startVer; i < targetVersion; i++ {
		upcasted := e.applyUpcastersLocked(evs[i])
		state = e.reducer(state, upcasted)
		applied++
	}

	return TimeTravelInspection{
		StreamID:        streamID,
		TargetVersion:   targetVersion,
		SnapshotUsedVer: startVer,
		EventsApplied:   applied,
		State:           state,
	}, nil
}

// ReplayAtTimestamp reconstructs the aggregate state using all events with Timestamp <= cutoff.
func (e *Engine) ReplayAtTimestamp(streamID string, cutoff time.Time) (TimeTravelInspection, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	streamID = strings.TrimSpace(streamID)
	evs, ok := e.streams[streamID]
	if !ok || len(evs) == 0 {
		return TimeTravelInspection{}, ErrStreamNotFound
	}
	targetVer := 0
	for _, ev := range evs {
		if !ev.Timestamp.After(cutoff) {
			targetVer = ev.Version
		}
	}
	if targetVer == 0 {
		return TimeTravelInspection{
			StreamID:      streamID,
			TargetVersion: 0,
			State:         map[string]any{},
		}, nil
	}
	return e.replayAtVersionLocked(streamID, targetVer)
}

// DiffVersions computes the structural field-by-field difference between two historical versions of streamID.
func (e *Engine) DiffVersions(streamID string, fromVersion, toVersion int) ([]StateDiffEntry, error) {
	inspA, err := e.ReplayAtVersion(streamID, fromVersion)
	if err != nil {
		return nil, err
	}
	inspB, err := e.ReplayAtVersion(streamID, toVersion)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]struct{})
	for k := range inspA.State {
		if !strings.HasPrefix(k, "_") {
			keys[k] = struct{}{}
		}
	}
	for k := range inspB.State {
		if !strings.HasPrefix(k, "_") {
			keys[k] = struct{}{}
		}
	}
	sortedKeys := make([]string, 0, len(keys))
	for k := range keys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	var diffs []StateDiffEntry
	for _, k := range sortedKeys {
		vA := inspA.State[k]
		vB := inspB.State[k]
		if fmt.Sprintf("%v", vA) != fmt.Sprintf("%v", vB) {
			diffs = append(diffs, StateDiffEntry{
				Field:  k,
				Before: vA,
				After:  vB,
			})
		}
	}
	return diffs, nil
}

// ForkBranchAtVersion clones events 1..atVersion of sourceStreamID into a new counterfactual branchStreamID
// so developers/operators can test alternative domain commands without mutating the source stream.
func (e *Engine) ForkBranchAtVersion(sourceStreamID, branchStreamID string, atVersion int) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	src := e.streams[strings.TrimSpace(sourceStreamID)]
	if len(src) == 0 {
		return 0, ErrStreamNotFound
	}
	if atVersion <= 0 || atVersion > len(src) {
		atVersion = len(src)
	}
	branchID := strings.TrimSpace(branchStreamID)
	cloned := make([]DomainEvent, atVersion)
	for i := 0; i < atVersion; i++ {
		e.globalSeq++
		ev := src[i]
		ev.GlobalSeq = e.globalSeq
		ev.StreamID = branchID
		ev.Payload = cloneMap(ev.Payload)
		cloned[i] = ev
	}
	e.streams[branchID] = cloned
	return len(cloned), nil
}

// ============================================================================
// 2. Idempotent CQRS Read-Model Projection Materializer
// ============================================================================

// RegisterProjection registers a named CQRS projection with an event handler and optional reset callback.
func (e *Engine) RegisterProjection(name string, fn ProjectionFunc, resetFn func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.projections[strings.TrimSpace(name)] = &projectionRunner{
		name:    strings.TrimSpace(name),
		fn:      fn,
		resetFn: resetFn,
	}
}

// CatchUpAll advances all registered CQRS projections across any new events in GlobalSeq order.
func (e *Engine) CatchUpAll() (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	var allEvents []DomainEvent
	for _, stream := range e.streams {
		for _, ev := range stream {
			allEvents = append(allEvents, e.applyUpcastersLocked(ev))
		}
	}
	sort.Slice(allEvents, func(i, j int) bool { return allEvents[i].GlobalSeq < allEvents[j].GlobalSeq })

	processed := 0
	for _, pr := range e.projections {
		for _, ev := range allEvents {
			if ev.GlobalSeq <= pr.lastGlobalSeq {
				continue
			}
			if err := pr.fn(ev); err != nil {
				return processed, err
			}
			pr.lastGlobalSeq = ev.GlobalSeq
			processed++
		}
	}
	return processed, nil
}

// RebuildProjection resets a projection's watermark to 0, invokes its resetFn, and replays the full event log.
func (e *Engine) RebuildProjection(name string) (int, error) {
	e.mu.Lock()
	pr, ok := e.projections[strings.TrimSpace(name)]
	if !ok {
		e.mu.Unlock()
		return 0, ErrProjectionNotFound
	}
	pr.lastGlobalSeq = 0
	if pr.resetFn != nil {
		pr.resetFn()
	}
	e.mu.Unlock()
	return e.CatchUpAll()
}
