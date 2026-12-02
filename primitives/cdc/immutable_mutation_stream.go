package cdc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// MutationStreamEvent is an immutable, hash-chained domain mutation event in an organization's CDC log.
type MutationStreamEvent struct {
	Seq             uint64         `json:"seq"`
	TenantID        string         `json:"tenant_id"`
	EntityType      string         `json:"entity_type"`
	EntityID        string         `json:"entity_id"`
	Operation       CDCOpKind      `json:"operation"` // INSERT, UPDATE, DELETE
	Actor           string         `json:"actor,omitempty"`
	Payload         map[string]any `json:"payload,omitempty"`
	PrevHashSHA256  string         `json:"prev_hash_sha256"`
	EventHashSHA256 string         `json:"event_hash_sha256"`
	OccurredAt      time.Time      `json:"occurred_at"`
}

// StreamConsumerCheckpoint tracks a named subscriber's durable cursor position in an ImmutableMutationStream.
type StreamConsumerCheckpoint struct {
	ConsumerID   string    `json:"consumer_id"`
	TenantID     string    `json:"tenant_id"`
	LastAckedSeq uint64    `json:"last_acked_seq"`
	LagEvents    uint64    `json:"lag_events"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ReplayProjectionResult reports the deterministic reconstructed state at a target sequence or point in time.
type ReplayProjectionResult struct {
	TenantID          string                    `json:"tenant_id"`
	EntityType        string                    `json:"entity_type"`
	TargetSeq         uint64                    `json:"target_seq"`
	AppliedEvents     int                       `json:"applied_events"`
	ActiveEntityCount int                       `json:"active_entity_count"`
	ChainVerified     bool                      `json:"chain_verified"`
	StateDigestSHA256 string                    `json:"state_digest_sha256"`
	Entities          map[string]map[string]any `json:"entities"`
	ReplayedAt        time.Time                 `json:"replayed_at"`
}

// ImmutableMutationStream provides a hash-chained CDC mutation log with consumer checkpoints,
// non-blocking SSE/webhook subscriber fan-out, and deterministic point-in-time state replay.
type ImmutableMutationStream struct {
	mu                sync.RWMutex
	events            []MutationStreamEvent
	compactedLastSeq  uint64
	compactedHeadHash string
	checkpoints       map[string]StreamConsumerCheckpoint
	subs              map[uint64]chan MutationStreamEvent
	nextSubID         uint64
}

// NewImmutableMutationStream creates an empty concurrency-safe ImmutableMutationStream.
func NewImmutableMutationStream(seedEvents ...MutationStreamEvent) *ImmutableMutationStream {
	s := &ImmutableMutationStream{
		checkpoints: make(map[string]StreamConsumerCheckpoint),
		subs:        make(map[uint64]chan MutationStreamEvent),
	}
	if len(seedEvents) > 0 {
		s.events = make([]MutationStreamEvent, len(seedEvents))
		for i, ev := range seedEvents {
			ev.Payload = cloneRowMap(ev.Payload)
			s.events[i] = ev
		}
	}
	return s
}

func computeMutationEventHash(ev MutationStreamEvent) string {
	payloadBytes, _ := json.Marshal(ev.Payload)
	h := sha256.New()
	h.Write([]byte(fmt.Sprintf(
		"rawgo:cdc:v1|seq=%d|tenant=%s|type=%s|id=%s|op=%s|actor=%s|ts=%d|prev=%s|",
		ev.Seq,
		ev.TenantID,
		ev.EntityType,
		ev.EntityID,
		ev.Operation,
		ev.Actor,
		ev.OccurredAt.UTC().UnixNano(),
		ev.PrevHashSHA256,
	)))
	h.Write(payloadBytes)
	return hex.EncodeToString(h.Sum(nil))
}

// AppendMutation appends a signed/hash-chained domain mutation event and fans it out to non-blocking subscribers.
func (s *ImmutableMutationStream) AppendMutation(
	tenantID string,
	entityType string,
	entityID string,
	op CDCOpKind,
	actor string,
	payload map[string]any,
	now time.Time,
) MutationStreamEvent {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if op == "" {
		op = CDCOpUpdate
	}

	s.mu.Lock()
	seq := s.compactedLastSeq + 1
	prevHash := "0000000000000000000000000000000000000000000000000000000000000000"
	if s.compactedHeadHash != "" {
		prevHash = s.compactedHeadHash
	}
	if len(s.events) > 0 {
		last := s.events[len(s.events)-1]
		seq = last.Seq + 1
		prevHash = last.EventHashSHA256
	}
	ev := MutationStreamEvent{
		Seq:            seq,
		TenantID:       strings.TrimSpace(tenantID),
		EntityType:     strings.TrimSpace(entityType),
		EntityID:       strings.TrimSpace(entityID),
		Operation:      op,
		Actor:          strings.TrimSpace(actor),
		Payload:        cloneRowMap(payload),
		PrevHashSHA256: prevHash,
		OccurredAt:     now,
	}
	ev.EventHashSHA256 = computeMutationEventHash(ev)
	s.events = append(s.events, ev)

	subs := make([]chan MutationStreamEvent, 0, len(s.subs))
	for _, ch := range s.subs {
		subs = append(subs, ch)
	}
	s.mu.Unlock()

	for _, ch := range subs {
		cp := ev
		cp.Payload = cloneRowMap(ev.Payload)
		select {
		case ch <- cp:
		default:
		}
	}
	return ev
}

// VerifyIntegrity validates every retained sequence link and SHA-256 event hash across the stream.
func (s *ImmutableMutationStream) VerifyIntegrity() (bool, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	expectedPrev := "0000000000000000000000000000000000000000000000000000000000000000"
	if s.compactedHeadHash != "" {
		expectedPrev = s.compactedHeadHash
	}
	expectedSeq := s.compactedLastSeq + 1
	for i, ev := range s.events {
		if ev.Seq != expectedSeq || ev.PrevHashSHA256 != expectedPrev {
			return false, uint64(i)
		}
		if computeMutationEventHash(ev) != ev.EventHashSHA256 {
			return false, uint64(i)
		}
		expectedPrev = ev.EventHashSHA256
		expectedSeq++
	}
	if len(s.events) == 0 {
		return true, s.compactedLastSeq
	}
	return true, s.events[len(s.events)-1].Seq
}

// CompactBeforeLSN discards retained mutation events with Seq < minLSN while preserving monotonic
// sequence numbers and SHA-256 chain verification from the compacted boundary hash.
func (s *ImmutableMutationStream) CompactBeforeLSN(minLSN uint64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := sort.Search(len(s.events), func(i int) bool {
		return s.events[i].Seq >= minLSN
	})
	if idx <= 0 {
		return 0
	}
	lastCompacted := s.events[idx-1]
	s.compactedLastSeq = lastCompacted.Seq
	s.compactedHeadHash = lastCompacted.EventHashSHA256
	remaining := make([]MutationStreamEvent, len(s.events)-idx)
	copy(remaining, s.events[idx:])
	s.events = remaining
	return idx
}

// Subscribe registers a non-blocking live subscriber channel with bounded buffer capacity.
func (s *ImmutableMutationStream) Subscribe(bufSize int) (<-chan MutationStreamEvent, func()) {
	if bufSize <= 0 {
		bufSize = 32
	}
	ch := make(chan MutationStreamEvent, bufSize)
	s.mu.Lock()
	s.nextSubID++
	id := s.nextSubID
	s.subs[id] = ch
	s.mu.Unlock()

	unsub := func() {
		s.mu.Lock()
		if existing, ok := s.subs[id]; ok {
			delete(s.subs, id)
			close(existing)
		}
		s.mu.Unlock()
	}
	return ch, unsub
}

// AdvanceCheckpoint updates a named consumer's acknowledged sequence cursor for tenantID.
func (s *ImmutableMutationStream) AdvanceCheckpoint(tenantID, consumerID string, ackSeq uint64) StreamConsumerCheckpoint {
	s.mu.Lock()
	defer s.mu.Unlock()
	var headSeq uint64
	for i := len(s.events) - 1; i >= 0; i-- {
		if s.events[i].TenantID == strings.TrimSpace(tenantID) {
			headSeq = s.events[i].Seq
			break
		}
	}
	if ackSeq > headSeq && headSeq > 0 {
		ackSeq = headSeq
	}
	var lag uint64
	for _, ev := range s.events {
		if ev.TenantID == strings.TrimSpace(tenantID) && ev.Seq > ackSeq {
			lag++
		}
	}
	key := strings.TrimSpace(tenantID) + "|" + strings.TrimSpace(consumerID)
	cp := StreamConsumerCheckpoint{
		ConsumerID:   strings.TrimSpace(consumerID),
		TenantID:     strings.TrimSpace(tenantID),
		LastAckedSeq: ackSeq,
		LagEvents:    lag,
		UpdatedAt:    time.Now().UTC(),
	}
	s.checkpoints[key] = cp
	return cp
}

// ReadTenantEvents returns tenant-scoped mutation events strictly after afterSeq (up to limit).
func (s *ImmutableMutationStream) ReadTenantEvents(tenantID string, afterSeq uint64, limit int) []MutationStreamEvent {
	if limit <= 0 {
		limit = 50
	}
	cleanTenant := strings.TrimSpace(tenantID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []MutationStreamEvent
	for _, ev := range s.events {
		if ev.TenantID != cleanTenant || ev.Seq <= afterSeq {
			continue
		}
		cp := ev
		cp.Payload = cloneRowMap(ev.Payload)
		out = append(out, cp)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ListCheckpoints returns all consumer checkpoints for tenantID with live lag recalculated.
func (s *ImmutableMutationStream) ListCheckpoints(tenantID string) []StreamConsumerCheckpoint {
	cleanTenant := strings.TrimSpace(tenantID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []StreamConsumerCheckpoint
	for _, cp := range s.checkpoints {
		if cp.TenantID != cleanTenant {
			continue
		}
		var lag uint64
		for _, ev := range s.events {
			if ev.TenantID == cleanTenant && ev.Seq > cp.LastAckedSeq {
				lag++
			}
		}
		cp.LagEvents = lag
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConsumerID < out[j].ConsumerID })
	return out
}

// ReplayStateAt deterministically reconstructs tenant entity state up to upToSeq (0 = head) and optional upToTime.
func (s *ImmutableMutationStream) ReplayStateAt(
	tenantID string,
	entityType string,
	upToSeq uint64,
	upToTime *time.Time,
) ReplayProjectionResult {
	cleanTenant := strings.TrimSpace(tenantID)
	cleanType := strings.TrimSpace(entityType)
	chainOK, head := s.VerifyIntegrity()
	if upToSeq == 0 || upToSeq > head {
		upToSeq = head
	}

	s.mu.RLock()
	evs := slices.Clone(s.events)
	s.mu.RUnlock()

	entities := make(map[string]map[string]any)
	applied := 0
	var lastSeq uint64
	for _, ev := range evs {
		if ev.Seq > upToSeq {
			break
		}
		if upToTime != nil && ev.OccurredAt.After(*upToTime) {
			continue
		}
		if ev.TenantID != cleanTenant {
			continue
		}
		if cleanType != "" && cleanType != "*" && ev.EntityType != cleanType {
			continue
		}
		key := ev.EntityType + ":" + ev.EntityID
		switch ev.Operation {
		case CDCOpDelete:
			delete(entities, key)
		default:
			cur := cloneRowMap(entities[key])
			if cur == nil {
				cur = make(map[string]any)
			}
			for k, v := range ev.Payload {
				cur[k] = v
			}
			cur["_last_seq"] = ev.Seq
			entities[key] = cur
		}
		applied++
		lastSeq = ev.Seq
	}

	keys := make([]string, 0, len(entities))
	for k := range entities {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		raw, _ := json.Marshal(entities[k])
		h.Write([]byte(k + "="))
		h.Write(raw)
		h.Write([]byte("\n"))
	}

	return ReplayProjectionResult{
		TenantID:          cleanTenant,
		EntityType:        cleanType,
		TargetSeq:         lastSeq,
		AppliedEvents:     applied,
		ActiveEntityCount: len(entities),
		ChainVerified:     chainOK,
		StateDigestSHA256: hex.EncodeToString(h.Sum(nil)),
		Entities:          entities,
		ReplayedAt:        time.Now().UTC(),
	}
}
