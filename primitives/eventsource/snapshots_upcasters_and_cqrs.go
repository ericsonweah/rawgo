package eventsource

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Additional sentinel errors for v0.2.0 SnapshotEventStore, UpcasterChain, and ProjectionRunner.
var (
	ErrInvalidVersion         = errors.New("eventsource: target version out of stream bounds")
	ErrUpcasterConflict       = errors.New("eventsource: conflicting or cyclic event upcaster step")
	ErrDuplicateProjection    = errors.New("eventsource: CQRS projection already registered")
)

// Optimistic concurrency sentinel constants for ExpectedVersion.
const (
	ExpectedVersionAny   = -1 // Bypass CAS check and append unconditionally
	ExpectedVersionEmpty = 0  // Stream must not have any prior events
)

func deepCloneValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return deepCloneMap(val)
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = deepCloneValue(elem)
		}
		return out
	case []string:
		return append([]string(nil), val...)
	case []byte:
		return append([]byte(nil), val...)
	default:
		return val
	}
}

func deepCloneMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = deepCloneValue(v)
	}
	return out
}

func deepCloneEvent(ev DomainEvent) DomainEvent {
	ev.Payload = deepCloneMap(ev.Payload)
	return ev
}

// =============================================================================
// 1. Composable Multi-Hop Event Upcaster Chain (UpcasterChain)
// =============================================================================

// EventUpcastStep transforms an event payload from one schema version to a newer version.
type EventUpcastStep func(payload map[string]any) (map[string]any, error)

type upcastHop struct {
	fromVersion int
	toVersion   int
	fn          EventUpcastStep
}

// UpcasterChain manages composable, multi-hop, non-mutating schema upgrades (e.g. v1 -> v2 -> v3)
// applied transparently during stream reads, snapshot delta replays, and CQRS projections.
type UpcasterChain struct {
	mu    sync.RWMutex
	hops  map[string]map[int]upcastHop // eventType -> fromVersion -> upcastHop
}

// NewUpcasterChain constructs an empty UpcasterChain.
func NewUpcasterChain() *UpcasterChain {
	return &UpcasterChain{
		hops: make(map[string]map[int]upcastHop),
	}
}

// Register adds a single schema migration step (fromVersion -> toVersion) for eventType,
// rejecting invalid version numbers, duplicate source versions, or cycles.
func (c *UpcasterChain) Register(eventType string, fromVersion, toVersion int, fn EventUpcastStep) error {
	et := strings.TrimSpace(eventType)
	if et == "" || fn == nil || fromVersion < 1 || toVersion <= fromVersion {
		return fmt.Errorf("%w: invalid step %q v%d->v%d", ErrUpcasterConflict, et, fromVersion, toVersion)
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.hops[et] == nil {
		c.hops[et] = make(map[int]upcastHop)
	}
	if _, exists := c.hops[et][fromVersion]; exists {
		return fmt.Errorf("%w: duplicate upcaster for %q from v%d", ErrUpcasterConflict, et, fromVersion)
	}
	c.hops[et][fromVersion] = upcastHop{
		fromVersion: fromVersion,
		toVersion:   toVersion,
		fn:          fn,
	}
	return nil
}

// RegisterFunc is a convenience wrapper around Register for infallible UpcasterFunc functions.
func (c *UpcasterChain) RegisterFunc(eventType string, fromVersion, toVersion int, fn UpcasterFunc) error {
	if fn == nil {
		return ErrUpcasterConflict
	}
	return c.Register(eventType, fromVersion, toVersion, func(payload map[string]any) (map[string]any, error) {
		return fn(payload), nil
	})
}

// Compose merges one or more UpcasterChains into a new combined UpcasterChain.
func (c *UpcasterChain) Compose(others ...*UpcasterChain) (*UpcasterChain, error) {
	merged := NewUpcasterChain()
	all := append([]*UpcasterChain{c}, others...)
	for _, src := range all {
		if src == nil {
			continue
		}
		src.mu.RLock()
		for et, byVer := range src.hops {
			for _, h := range byVer {
				if err := merged.Register(et, h.fromVersion, h.toVersion, h.fn); err != nil {
					src.mu.RUnlock()
					return nil, err
				}
			}
		}
		src.mu.RUnlock()
	}
	return merged, nil
}

// Upcast upgrades a copy of ev across all registered multi-hop steps (e.g. v1 -> v2 -> v3)
// without mutating ev's original Payload map.
func (c *UpcasterChain) Upcast(ev DomainEvent) (DomainEvent, error) {
	cloned := deepCloneEvent(ev)
	if cloned.SchemaVersion <= 0 {
		cloned.SchemaVersion = 1
	}
	if c == nil {
		return cloned, nil
	}

	c.mu.RLock()
	byVer := c.hops[strings.TrimSpace(cloned.EventType)]
	if len(byVer) == 0 {
		c.mu.RUnlock()
		return cloned, nil
	}
	// Copy hop references so functions execute outside RLock if needed.
	localHops := make(map[int]upcastHop, len(byVer))
	for k, v := range byVer {
		localHops[k] = v
	}
	c.mu.RUnlock()

	curVer := cloned.SchemaVersion
	payload := cloned.Payload
	for steps := 0; steps < 64; steps++ {
		hop, exists := localHops[curVer]
		if !exists {
			break
		}
		nextPayload, err := hop.fn(deepCloneMap(payload))
		if err != nil {
			return DomainEvent{}, err
		}
		payload = nextPayload
		curVer = hop.toVersion
	}
	cloned.SchemaVersion = curVer
	cloned.Payload = deepCloneMap(payload)
	return cloned, nil
}

// =============================================================================
// 2. Snapshotting Optimistic-Concurrency Aggregate Store (SnapshotEventStore)
// =============================================================================

// SnapshotEventStoreConfig configures automatic periodic snapshotting, state reduction,
// and read-time multi-hop event upcasting for SnapshotEventStore.
type SnapshotEventStoreConfig struct {
	// SnapshotInterval triggers an automatic aggregate snapshot every N events per stream
	// when > 0 (e.g., SnapshotInterval: 10 snapshots at v10, v20, v30, ...).
	SnapshotInterval int
	// Reducer folds each upcasted DomainEvent onto the aggregate state map.
	// Defaults to DefaultMapMergeReducer when nil.
	Reducer ReducerFunc
	// Upcasters upgrades historical event payloads on read/replay without mutating raw logs.
	Upcasters *UpcasterChain
	// CryptoVault optionally decrypts per-subject AES-256-GCM envelopes on read/replay (returning [CRYPTO_SHREDDED] after erasure).
	CryptoVault *CryptoShreddingVault
}

// AggregateStateResult describes a reconstructed aggregate state together with snapshot
// and delta-event telemetry.
type AggregateStateResult struct {
	StreamID            string         `json:"stream_id"`
	Version             int            `json:"version"`
	SnapshotVersion     int            `json:"snapshot_version"`
	DeltaEventsReplayed int            `json:"delta_events_replayed"`
	State               map[string]any `json:"state"`
}

// SnapshotEventStore is a concurrency-safe, append-only event store enforcing
// ExpectedVersion CAS optimistic concurrency, automatic & explicit aggregate snapshots,
// non-mutating multi-hop upcasting, point-in-time temporal replay, and live tailing notifications.
type SnapshotEventStore struct {
	mu               sync.RWMutex
	globalSeq        int64
	lastEventHash    string
	snapshotInterval int
	reducer          ReducerFunc
	upcasters        *UpcasterChain
	cryptoVault      *CryptoShreddingVault
	wal              *durableWALHandle
	rawStreams       map[string][]DomainEvent
	globalLog        []DomainEvent          // immutable append-only global log ordered by GlobalSeq
	snapshots        map[string][]Snapshot  // sorted ascending by Version
	subjectStreams   map[string]map[string]bool // subjectID -> set of streamIDs for snapshot invalidation on shred

	subMu       sync.Mutex
	nextSubID   uint64
	subscribers map[uint64]chan struct{}
}

// NewSnapshotEventStore creates a configured SnapshotEventStore. Starts zero background goroutines.
func NewSnapshotEventStore(cfg SnapshotEventStoreConfig) *SnapshotEventStore {
	red := cfg.Reducer
	if red == nil {
		red = DefaultMapMergeReducer
	}
	return &SnapshotEventStore{
		snapshotInterval: cfg.SnapshotInterval,
		reducer:          red,
		upcasters:        cfg.Upcasters,
		cryptoVault:      cfg.CryptoVault,
		rawStreams:       make(map[string][]DomainEvent),
		snapshots:        make(map[string][]Snapshot),
		subjectStreams:   make(map[string]map[string]bool),
		subscribers:      make(map[uint64]chan struct{}),
	}
}

func (s *SnapshotEventStore) notifySubscribers() {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for _, ch := range s.subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *SnapshotEventStore) subscribeWakeup() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.subMu.Lock()
	s.nextSubID++
	id := s.nextSubID
	s.subscribers[id] = ch
	s.subMu.Unlock()

	unsubscribe := func() {
		s.subMu.Lock()
		delete(s.subscribers, id)
		s.subMu.Unlock()
	}
	return ch, unsubscribe
}

// Append atomically appends events to streamID if the stream's current version equals expectedVersion
// (or unconditionally when expectedVersion == ExpectedVersionAny).
// If SnapshotInterval > 0 and the stream crosses a multiple of SnapshotInterval, an aggregate
// snapshot is automatically materialized and stored.
func (s *SnapshotEventStore) Append(streamID string, expectedVersion int, events ...DomainEvent) ([]DomainEvent, error) {
	streamID = strings.TrimSpace(streamID)
	if streamID == "" {
		return nil, ErrStreamNotFound
	}
	if len(events) == 0 {
		return nil, nil
	}

	s.mu.Lock()
	curStream := s.rawStreams[streamID]
	curVer := len(curStream)
	if expectedVersion >= 0 && curVer != expectedVersion {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: stream %q at v%d, expected v%d",
			ErrConcurrencyConflict, streamID, curVer, expectedVersion)
	}

	var autoSnapVersions []int
	rawBatch := make([]DomainEvent, 0, len(events))
	outUpcasted := make([]DomainEvent, 0, len(events))
	now := time.Now().UTC()
	prevSeq := s.globalSeq
	prevHash := s.lastEventHash
	runningHash := prevHash

	for _, ev := range events {
		s.globalSeq++
		curVer++
		if ev.SchemaVersion <= 0 {
			ev.SchemaVersion = 1
		}
		if ev.Timestamp.IsZero() {
			ev.Timestamp = now
		} else {
			ev.Timestamp = ev.Timestamp.UTC()
		}
		rawEv := DomainEvent{
			GlobalSeq:     s.globalSeq,
			StreamID:      streamID,
			Version:       curVer,
			EventType:     ev.EventType,
			SchemaVersion: ev.SchemaVersion,
			SubjectID:     strings.TrimSpace(ev.SubjectID),
			Payload:       deepCloneMap(ev.Payload),
			Timestamp:     ev.Timestamp,
			PrevHash:      runningHash,
		}
		rawEv.EventHash = computeDomainEventHash(rawEv)
		runningHash = rawEv.EventHash

		upcasted, err := s.upcastLocked(rawEv)
		if err != nil {
			s.globalSeq = prevSeq
			s.mu.Unlock()
			return nil, err
		}
		rawBatch = append(rawBatch, rawEv)
		outUpcasted = append(outUpcasted, upcasted)

		if s.snapshotInterval > 0 && curVer%s.snapshotInterval == 0 {
			autoSnapVersions = append(autoSnapVersions, curVer)
		}
	}

	if s.wal != nil {
		if err := s.wal.appendBatch(rawBatch); err != nil {
			s.globalSeq = prevSeq
			s.mu.Unlock()
			return nil, err
		}
	}

	for _, rawEv := range rawBatch {
		curStream = append(curStream, rawEv)
		s.globalLog = append(s.globalLog, rawEv)
		if rawEv.SubjectID != "" {
			if s.subjectStreams[rawEv.SubjectID] == nil {
				s.subjectStreams[rawEv.SubjectID] = make(map[string]bool)
			}
			s.subjectStreams[rawEv.SubjectID][streamID] = true
		}
	}
	s.lastEventHash = runningHash
	s.rawStreams[streamID] = curStream

	for _, sv := range autoSnapVersions {
		if res, err := s.replayAtVersionLocked(streamID, sv, true); err == nil {
			s.insertSnapshotLocked(Snapshot{
				StreamID:  streamID,
				Version:   sv,
				State:     deepCloneMap(res.State),
				CreatedAt: now,
			})
		}
	}
	if s.wal != nil && len(autoSnapVersions) > 0 {
		_ = s.persistSnapshotsLocked()
	}
	s.mu.Unlock()

	s.notifySubscribers()
	return outUpcasted, nil
}

func (s *SnapshotEventStore) upcastLocked(rawEv DomainEvent) (DomainEvent, error) {
	ev := deepCloneEvent(rawEv)
	if s.cryptoVault != nil {
		ev.Payload = s.cryptoVault.UnsealPayload(ev.Payload)
	}
	if s.upcasters == nil {
		return ev, nil
	}
	return s.upcasters.Upcast(ev)
}

func (s *SnapshotEventStore) insertSnapshotLocked(snap Snapshot) {
	list := s.snapshots[snap.StreamID]
	for i := range list {
		if list[i].Version == snap.Version {
			list[i] = snap
			return
		}
	}
	list = append(list, snap)
	sort.Slice(list, func(i, j int) bool {
		return list[i].Version < list[j].Version
	})
	s.snapshots[snap.StreamID] = list
}

// SaveSnapshot materializes and stores an aggregate snapshot of streamID at version
// (or at the latest stream version when version <= 0).
func (s *SnapshotEventStore) SaveSnapshot(streamID string, version int) (Snapshot, error) {
	streamID = strings.TrimSpace(streamID)
	s.mu.Lock()
	defer s.mu.Unlock()

	evs := s.rawStreams[streamID]
	if len(evs) == 0 {
		return Snapshot{}, ErrStreamNotFound
	}
	if version <= 0 {
		version = len(evs)
	}
	if version > len(evs) {
		return Snapshot{}, ErrInvalidVersion
	}

	res, err := s.replayAtVersionLocked(streamID, version, true)
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{
		StreamID:  streamID,
		Version:   version,
		State:     deepCloneMap(res.State),
		CreatedAt: time.Now().UTC(),
	}
	s.insertSnapshotLocked(snap)
	return Snapshot{
		StreamID:  snap.StreamID,
		Version:   snap.Version,
		State:     deepCloneMap(snap.State),
		CreatedAt: snap.CreatedAt,
	}, nil
}

// LatestSnapshot returns the highest-version stored Snapshot for streamID, if any.
func (s *SnapshotEventStore) LatestSnapshot(streamID string) (Snapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snaps := s.snapshots[strings.TrimSpace(streamID)]
	if len(snaps) == 0 {
		return Snapshot{}, false
	}
	last := snaps[len(snaps)-1]
	return Snapshot{
		StreamID:  last.StreamID,
		Version:   last.Version,
		State:     deepCloneMap(last.State),
		CreatedAt: last.CreatedAt,
	}, true
}

// LoadAggregateFromSnapshot loads the latest aggregate state of streamID by starting
// at its most recent Snapshot (if any) and replaying ONLY the delta events after SnapshotVersion.
func (s *SnapshotEventStore) LoadAggregateFromSnapshot(streamID string) (AggregateStateResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	streamID = strings.TrimSpace(streamID)
	evs := s.rawStreams[streamID]
	if len(evs) == 0 {
		return AggregateStateResult{}, ErrStreamNotFound
	}
	return s.replayAtVersionLocked(streamID, len(evs), true)
}

// ReplayAggregateFromGenesis reconstructs the latest aggregate state of streamID by replaying
// every event from version 1 (ignoring snapshots), useful for verifying snapshot state equivalence.
func (s *SnapshotEventStore) ReplayAggregateFromGenesis(streamID string) (AggregateStateResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	streamID = strings.TrimSpace(streamID)
	evs := s.rawStreams[streamID]
	if len(evs) == 0 {
		return AggregateStateResult{}, ErrStreamNotFound
	}
	return s.replayAtVersionLocked(streamID, len(evs), false)
}

// ReplayAggregateAtVersion reconstructs the point-in-time aggregate state at targetVersion
// (leveraging the highest snapshot at or before targetVersion).
func (s *SnapshotEventStore) ReplayAggregateAtVersion(streamID string, targetVersion int) (AggregateStateResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	streamID = strings.TrimSpace(streamID)
	evs := s.rawStreams[streamID]
	if len(evs) == 0 {
		return AggregateStateResult{}, ErrStreamNotFound
	}
	if targetVersion <= 0 || targetVersion > len(evs) {
		return AggregateStateResult{}, fmt.Errorf("%w: got v%d, stream length is %d", ErrInvalidVersion, targetVersion, len(evs))
	}
	return s.replayAtVersionLocked(streamID, targetVersion, true)
}

// ReplayAggregateAtTimestamp reconstructs the point-in-time aggregate state of streamID
// including only events with Timestamp <= asOf.
func (s *SnapshotEventStore) ReplayAggregateAtTimestamp(streamID string, asOf time.Time) (AggregateStateResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	streamID = strings.TrimSpace(streamID)
	evs := s.rawStreams[streamID]
	if len(evs) == 0 {
		return AggregateStateResult{}, ErrStreamNotFound
	}
	cutoff := asOf.UTC()
	targetVer := 0
	for _, ev := range evs {
		if !ev.Timestamp.After(cutoff) {
			targetVer = ev.Version
		}
	}
	if targetVer == 0 {
		return AggregateStateResult{
			StreamID: streamID,
			Version:  0,
			State:    map[string]any{},
		}, nil
	}
	return s.replayAtVersionLocked(streamID, targetVer, true)
}

func (s *SnapshotEventStore) replayAtVersionLocked(streamID string, targetVersion int, useSnapshots bool) (AggregateStateResult, error) {
	evs := s.rawStreams[streamID]
	state := make(map[string]any)
	snapVer := 0

	if useSnapshots {
		for _, sn := range s.snapshots[streamID] {
			if sn.Version <= targetVersion && sn.Version > snapVer {
				snapVer = sn.Version
				state = deepCloneMap(sn.State)
			}
		}
	}

	delta := 0
	for idx := snapVer; idx < targetVersion; idx++ {
		upEv, err := s.upcastLocked(evs[idx])
		if err != nil {
			return AggregateStateResult{}, err
		}
		state = s.reducer(state, upEv)
		delta++
	}

	return AggregateStateResult{
		StreamID:            streamID,
		Version:             targetVersion,
		SnapshotVersion:     snapVer,
		DeltaEventsReplayed: delta,
		State:               deepCloneMap(state),
	}, nil
}

// ReadStream returns all events for streamID upgraded through UpcasterChain.
func (s *SnapshotEventStore) ReadStream(streamID string) ([]DomainEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	evs, ok := s.rawStreams[strings.TrimSpace(streamID)]
	if !ok {
		return nil, ErrStreamNotFound
	}
	out := make([]DomainEvent, len(evs))
	for i, rawEv := range evs {
		up, err := s.upcastLocked(rawEv)
		if err != nil {
			return nil, err
		}
		out[i] = up
	}
	return out, nil
}

// ReadRawStream returns deep-cloned un-upcasted raw stored events from the immutable log,
// verifying that read-time upcasting never mutates persisted historical records.
func (s *SnapshotEventStore) ReadRawStream(streamID string) ([]DomainEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	evs, ok := s.rawStreams[strings.TrimSpace(streamID)]
	if !ok {
		return nil, ErrStreamNotFound
	}
	out := make([]DomainEvent, len(evs))
	for i, rawEv := range evs {
		out[i] = deepCloneEvent(rawEv)
	}
	return out, nil
}

// ReadGlobalFrom returns up to limit upcasted events with GlobalSeq > afterSeq in GlobalSeq order.
func (s *SnapshotEventStore) ReadGlobalFrom(afterSeq int64, limit int) ([]DomainEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if afterSeq < 0 {
		afterSeq = 0
	}
	if int(afterSeq) >= len(s.globalLog) {
		return nil, nil
	}
	startIdx := int(afterSeq)
	endIdx := len(s.globalLog)
	if limit > 0 && startIdx+limit < endIdx {
		endIdx = startIdx + limit
	}
	out := make([]DomainEvent, 0, endIdx-startIdx)
	for i := startIdx; i < endIdx; i++ {
		up, err := s.upcastLocked(s.globalLog[i])
		if err != nil {
			return nil, err
		}
		out = append(out, up)
	}
	return out, nil
}

// =============================================================================
// 3. Idempotent CQRS Read-Model Projection Engine (ProjectionRunner)
// =============================================================================

// ProjectionCheckpointStore persists per-projection sequence watermarks and applied
// global sequence offsets so exact-once read-model semantics hold across crash/restart.
type ProjectionCheckpointStore interface {
	LoadCheckpoint(projection string) int64
	SaveCheckpoint(projection string, globalSeq int64)
	HasAppliedOffset(projection string, globalSeq int64) bool
	MarkOffsetApplied(projection string, globalSeq int64)
	ResetProjection(projection string)
}

// MemoryCheckpointStore is a concurrency-safe ProjectionCheckpointStore that can be
// shared across restarted ProjectionRunner instances to model durable checkpoint storage.
type MemoryCheckpointStore struct {
	mu          sync.RWMutex
	checkpoints map[string]int64
	applied     map[string]map[int64]bool
}

// NewMemoryCheckpointStore constructs a new MemoryCheckpointStore.
func NewMemoryCheckpointStore() *MemoryCheckpointStore {
	return &MemoryCheckpointStore{
		checkpoints: make(map[string]int64),
		applied:     make(map[string]map[int64]bool),
	}
}

func (m *MemoryCheckpointStore) LoadCheckpoint(projection string) int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.checkpoints[projection]
}

func (m *MemoryCheckpointStore) SaveCheckpoint(projection string, globalSeq int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if globalSeq > m.checkpoints[projection] {
		m.checkpoints[projection] = globalSeq
	}
}

func (m *MemoryCheckpointStore) HasAppliedOffset(projection string, globalSeq int64) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if globalSeq <= m.checkpoints[projection] {
		return true
	}
	return m.applied[projection][globalSeq]
}

func (m *MemoryCheckpointStore) MarkOffsetApplied(projection string, globalSeq int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.applied[projection] == nil {
		m.applied[projection] = make(map[int64]bool)
	}
	m.applied[projection][globalSeq] = true
}

func (m *MemoryCheckpointStore) ResetProjection(projection string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.checkpoints, projection)
	delete(m.applied, projection)
}

// ProjectionHandler processes a single upcasted DomainEvent into a CQRS read model.
type ProjectionHandler func(ctx context.Context, ev DomainEvent) error

type registeredProjection struct {
	name    string
	handler ProjectionHandler
	resetFn func()
}

// ProjectionRunner executes idempotent CQRS read-model projections against a
// SnapshotEventStore, tracking per-projection global sequence checkpoints,
// deduplicating already-applied global offsets across crashes/replays, and supporting
// both synchronous CatchUp and event-driven live tailing subscriptions.
type ProjectionRunner struct {
	mu          sync.Mutex
	store       *SnapshotEventStore
	checkpoints ProjectionCheckpointStore
	batchSize   int
	projections map[string]*registeredProjection
	order       []string
}

// NewProjectionRunner constructs a ProjectionRunner backed by store and checkpoints
// (creating an internal MemoryCheckpointStore if checkpoints == nil).
func NewProjectionRunner(store *SnapshotEventStore, checkpoints ProjectionCheckpointStore) *ProjectionRunner {
	if checkpoints == nil {
		checkpoints = NewMemoryCheckpointStore()
	}
	return &ProjectionRunner{
		store:       store,
		checkpoints: checkpoints,
		batchSize:   128,
		projections: make(map[string]*registeredProjection),
	}
}

// Register registers a named CQRS projection handler and optional reset callback.
func (r *ProjectionRunner) Register(name string, handler ProjectionHandler, resetFn ...func()) error {
	clean := strings.TrimSpace(name)
	if clean == "" || handler == nil {
		return ErrProjectionNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.projections[clean]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateProjection, clean)
	}
	var rst func()
	if len(resetFn) > 0 {
		rst = resetFn[0]
	}
	r.projections[clean] = &registeredProjection{
		name:    clean,
		handler: handler,
		resetFn: rst,
	}
	r.order = append(r.order, clean)
	return nil
}

// Checkpoint returns the durable global sequence checkpoint for projection name.
func (r *ProjectionRunner) Checkpoint(name string) int64 {
	return r.checkpoints.LoadCheckpoint(strings.TrimSpace(name))
}

// ApplyBatch submits an arbitrary slice of DomainEvents (including duplicate or replayed
// crash-recovery batches) to projection name, deduplicating any already-applied GlobalSeq offsets.
func (r *ProjectionRunner) ApplyBatch(ctx context.Context, projectionName string, events []DomainEvent) (int, error) {
	r.mu.Lock()
	proj, ok := r.projections[strings.TrimSpace(projectionName)]
	r.mu.Unlock()
	if !ok {
		return 0, ErrProjectionNotFound
	}
	return r.applyEventsToProjection(ctx, proj, events)
}

func (r *ProjectionRunner) applyEventsToProjection(ctx context.Context, proj *registeredProjection, events []DomainEvent) (int, error) {
	appliedCount := 0
	for _, ev := range events {
		if err := ctx.Err(); err != nil {
			return appliedCount, err
		}
		if r.checkpoints.HasAppliedOffset(proj.name, ev.GlobalSeq) {
			continue
		}
		if err := proj.handler(ctx, deepCloneEvent(ev)); err != nil {
			return appliedCount, err
		}
		r.checkpoints.MarkOffsetApplied(proj.name, ev.GlobalSeq)
		// Advance contiguous checkpoint watermark when this event immediately follows current checkpoint.
		curCP := r.checkpoints.LoadCheckpoint(proj.name)
		if ev.GlobalSeq == curCP+1 {
			nextCP := ev.GlobalSeq
			for r.checkpoints.HasAppliedOffset(proj.name, nextCP+1) {
				nextCP++
			}
			r.checkpoints.SaveCheckpoint(proj.name, nextCP)
		}
		appliedCount++
	}
	return appliedCount, nil
}

// CatchUp replays all new events from each registered projection's checkpoint up to
// the current head of the SnapshotEventStore, returning the total number of newly applied events.
func (r *ProjectionRunner) CatchUp(ctx context.Context) (int, error) {
	if r.store == nil {
		return 0, nil
	}
	r.mu.Lock()
	projs := make([]*registeredProjection, 0, len(r.order))
	for _, name := range r.order {
		projs = append(projs, r.projections[name])
	}
	batchSize := r.batchSize
	r.mu.Unlock()

	totalApplied := 0
	for _, proj := range projs {
		for {
			if err := ctx.Err(); err != nil {
				return totalApplied, err
			}
			cp := r.checkpoints.LoadCheckpoint(proj.name)
			batch, err := r.store.ReadGlobalFrom(cp, batchSize)
			if err != nil {
				return totalApplied, err
			}
			if len(batch) == 0 {
				break
			}
			n, err := r.applyEventsToProjection(ctx, proj, batch)
			totalApplied += n
			if err != nil {
				return totalApplied, err
			}
			// Ensure checkpoint advances across the full batch even if some offsets were pre-marked before a crash.
			r.checkpoints.SaveCheckpoint(proj.name, batch[len(batch)-1].GlobalSeq)
		}
	}
	return totalApplied, nil
}

// Rebuild resets a single projection's checkpoint and read model (via resetFn) and replays from GlobalSeq 1.
func (r *ProjectionRunner) Rebuild(ctx context.Context, name string) (int, error) {
	clean := strings.TrimSpace(name)
	r.mu.Lock()
	proj, ok := r.projections[clean]
	r.mu.Unlock()
	if !ok {
		return 0, ErrProjectionNotFound
	}
	r.checkpoints.ResetProjection(clean)
	if proj.resetFn != nil {
		proj.resetFn()
	}
	return r.CatchUp(ctx)
}

// RunTailing performs an initial CatchUp and then reactively tails new events appended
// to r.store in real time without polling loops until ctx is cancelled.
func (r *ProjectionRunner) RunTailing(ctx context.Context) error {
	if r.store == nil {
		return nil
	}
	wakeup, unsubscribe := r.store.subscribeWakeup()
	defer unsubscribe()

	if _, err := r.CatchUp(ctx); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wakeup:
			if _, err := r.CatchUp(ctx); err != nil {
				return err
			}
		}
	}
}
