package schemareg

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// WireMagicByte is the Confluent-compatible 0x00 framing magic byte prefixing a 4-byte big-endian SchemaID.
const WireMagicByte byte = 0x00

// EncodeWirePayload encodes payload with a 5-byte Schema Registry header (0x00 + 4-byte big-endian schemaID).
func EncodeWirePayload(schemaID uint32, payload map[string]any) ([]byte, error) {
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	frame := make([]byte, 5+len(rawJSON))
	frame[0] = WireMagicByte
	binary.BigEndian.PutUint32(frame[1:5], schemaID)
	copy(frame[5:], rawJSON)
	return frame, nil
}

// DecodeWirePayload extracts the 32-bit schemaID and JSON payload from a 5-byte prefixed wire frame.
func DecodeWirePayload(frame []byte) (uint32, map[string]any, error) {
	if len(frame) < 6 || frame[0] != WireMagicByte {
		return 0, nil, ErrInvalidWireFrame
	}
	schemaID := binary.BigEndian.Uint32(frame[1:5])
	var payload map[string]any
	if err := json.Unmarshal(frame[5:], &payload); err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrInvalidWireFrame, err)
	}
	return schemaID, payload, nil
}

// TransformStepFunc transforms a payload across adjacent schema versions.
type TransformStepFunc func(payload map[string]any) (map[string]any, error)

// SchemaMigrator executes automatic upcasting and downcasting pipelines across schema versions.
type SchemaMigrator struct {
	mu       sync.RWMutex
	registry *SchemaRegistry
	steps    map[string]TransformStepFunc // "subject:fromVer->toVer"
}

// NewSchemaMigrator creates an upcasting/downcasting migrator backed by registry.
func NewSchemaMigrator(registry *SchemaRegistry) *SchemaMigrator {
	return &SchemaMigrator{
		registry: registry,
		steps:    make(map[string]TransformStepFunc),
	}
}

func stepKey(subject string, fromVer, toVer int) string {
	return fmt.Sprintf("%s:%d->%d", strings.TrimSpace(subject), fromVer, toVer)
}

// RegisterStep registers a custom transformation step between fromVer and toVer (e.g., 1->2 or 2->1).
func (m *SchemaMigrator) RegisterStep(subject string, fromVer, toVer int, fn TransformStepFunc) {
	m.mu.Lock()
	m.steps[stepKey(subject, fromVer, toVer)] = fn
	m.mu.Unlock()
}

// Transform migrates payload from fromVer to toVer (supporting multi-hop upcasting v1->v2->v3 and downcasting v3->v2->v1).
func (m *SchemaMigrator) Transform(subject string, fromVer, toVer int, payload map[string]any) (map[string]any, error) {
	cur := clonePayload(payload)
	if fromVer == toVer {
		targetSchema, err := m.registry.GetByVersion(subject, toVer)
		if err != nil {
			return nil, err
		}
		return applySchemaDefaultsAndAliases(targetSchema.Definition, cur), nil
	}

	stepDir := 1
	if toVer < fromVer {
		stepDir = -1
	}

	for v := fromVer; v != toVer; v += stepDir {
		nextV := v + stepDir
		m.mu.RLock()
		customFn := m.steps[stepKey(subject, v, nextV)]
		m.mu.RUnlock()

		if customFn != nil {
			var err error
			cur, err = customFn(cur)
			if err != nil {
				return nil, err
			}
		}

		nextSchema, err := m.registry.GetByVersion(subject, nextV)
		if err != nil {
			return nil, err
		}
		cur = applySchemaDefaultsAndAliases(nextSchema.Definition, cur)
	}
	return cur, nil
}

func applySchemaDefaultsAndAliases(def SchemaDef, in map[string]any) map[string]any {
	out := make(map[string]any, len(def.Fields))
	for _, f := range def.Fields {
		if val, ok := in[f.Name]; ok && val != nil {
			out[f.Name] = val
			continue
		}
		// Check aliases
		aliasMatched := false
		for _, alias := range f.Aliases {
			if val, ok := in[alias]; ok && val != nil {
				out[f.Name] = val
				aliasMatched = true
				break
			}
		}
		if aliasMatched {
			continue
		}
		if f.HasDefault {
			out[f.Name] = f.DefaultValue
		}
	}
	return out
}

func clonePayload(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// WALChangeEvent represents a transactional change record mined from a storage WAL or outbox table.
type WALChangeEvent struct {
	LSN           uint64         `json:"lsn"`
	TxID          string         `json:"tx_id"`
	Committed     bool           `json:"committed"`
	Table         string         `json:"table"`
	Operation     string         `json:"operation"` // INSERT, UPDATE, DELETE
	Subject       string         `json:"subject"`
	SchemaVersion int            `json:"schema_version"`
	Key           string         `json:"key"`
	Before        map[string]any `json:"before,omitempty"`
	After         map[string]any `json:"after,omitempty"`
	TimestampNs   int64          `json:"timestamp_ns"`
}

// OutboxRoute configures how a subject's CDC events are transformed and routed to a downstream topic.
type OutboxRoute struct {
	Subject             string `json:"subject"`
	Topic               string `json:"topic"`
	TargetSchemaVersion int    `json:"target_schema_version"`
}

// RoutedStreamEnvelope is a validated, schema-migrated, wire-framed CDC message ready for stream publication.
type RoutedStreamEnvelope struct {
	LSN           uint64         `json:"lsn"`
	TxID          string         `json:"tx_id"`
	Subject       string         `json:"subject"`
	Topic         string         `json:"topic"`
	Key           string         `json:"key"`
	Operation     string         `json:"operation"`
	SchemaID      uint32         `json:"schema_id"`
	SchemaVersion int            `json:"schema_version"`
	WireFrame     []byte         `json:"wire_frame"`
	DecodedAfter  map[string]any `json:"decoded_after"`
}

// DeadLetterEvent captures a WAL event that failed schema validation or migration.
type DeadLetterEvent struct {
	LSN     uint64         `json:"lsn"`
	TxID    string         `json:"tx_id"`
	Subject string         `json:"subject"`
	Reason  string         `json:"reason"`
	Event   WALChangeEvent `json:"event"`
}

// CDCLogMiner tails transactional WAL change events, enforces schema validation & version migration,
// tracks LSN watermarks for zero-loss exactly-once progression, and emits wire-framed outbox envelopes.
type CDCLogMiner struct {
	mu            sync.Mutex
	registry      *SchemaRegistry
	migrator      *SchemaMigrator
	routes        map[string]OutboxRoute
	checkpointLSN uint64
	seenKeys      map[string]bool
	deadLetters   []DeadLetterEvent
}

// NewCDCLogMiner creates a transactional CDC log miner and outbox router.
func NewCDCLogMiner(registry *SchemaRegistry, migrator *SchemaMigrator) *CDCLogMiner {
	if migrator == nil {
		migrator = NewSchemaMigrator(registry)
	}
	return &CDCLogMiner{
		registry: registry,
		migrator: migrator,
		routes:   make(map[string]OutboxRoute),
		seenKeys: make(map[string]bool),
	}
}

// RegisterRoute binds a CDC subject to a downstream stream topic and target schema version.
func (m *CDCLogMiner) RegisterRoute(route OutboxRoute) {
	m.mu.Lock()
	m.routes[strings.TrimSpace(route.Subject)] = route
	m.mu.Unlock()
}

// MineBatch processes a batch of WALChangeEvents in LSN order, skipping uncommitted or already-checkpointed events.
func (m *CDCLogMiner) MineBatch(events []WALChangeEvent) ([]RoutedStreamEnvelope, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []RoutedStreamEnvelope
	for _, ev := range events {
		// 1. Skip uncommitted transactions or LSNs <= checkpointLSN
		if !ev.Committed {
			continue
		}
		dedupKey := fmt.Sprintf("%s:%d", ev.TxID, ev.LSN)
		if ev.LSN <= m.checkpointLSN || m.seenKeys[dedupKey] {
			continue
		}

		// 2. Validate source schema version
		srcSchema, err := m.registry.GetByVersion(ev.Subject, ev.SchemaVersion)
		if err != nil {
			m.deadLetters = append(m.deadLetters, DeadLetterEvent{
				LSN: ev.LSN, TxID: ev.TxID, Subject: ev.Subject, Reason: err.Error(), Event: ev,
			})
			m.checkpointLSN = ev.LSN
			m.seenKeys[dedupKey] = true
			continue
		}
		if err := ValidatePayload(srcSchema.Definition, ev.After); err != nil {
			m.deadLetters = append(m.deadLetters, DeadLetterEvent{
				LSN: ev.LSN, TxID: ev.TxID, Subject: ev.Subject, Reason: err.Error(), Event: ev,
			})
			m.checkpointLSN = ev.LSN
			m.seenKeys[dedupKey] = true
			continue
		}

		// 3. Determine target route and target schema version
		route, hasRoute := m.routes[strings.TrimSpace(ev.Subject)]
		targetVer := ev.SchemaVersion
		topic := ev.Subject
		if hasRoute {
			if route.Topic != "" {
				topic = route.Topic
			}
			if route.TargetSchemaVersion > 0 {
				targetVer = route.TargetSchemaVersion
			}
		}

		targetReg, err := m.registry.GetByVersion(ev.Subject, targetVer)
		if err != nil {
			m.deadLetters = append(m.deadLetters, DeadLetterEvent{
				LSN: ev.LSN, TxID: ev.TxID, Subject: ev.Subject, Reason: err.Error(), Event: ev,
			})
			m.checkpointLSN = ev.LSN
			m.seenKeys[dedupKey] = true
			continue
		}

		// 4. Upcast / downcast payload from ev.SchemaVersion -> targetVer
		migrated, err := m.migrator.Transform(ev.Subject, ev.SchemaVersion, targetVer, ev.After)
		if err != nil {
			m.deadLetters = append(m.deadLetters, DeadLetterEvent{
				LSN: ev.LSN, TxID: ev.TxID, Subject: ev.Subject, Reason: err.Error(), Event: ev,
			})
			m.checkpointLSN = ev.LSN
			m.seenKeys[dedupKey] = true
			continue
		}
		if err := ValidatePayload(targetReg.Definition, migrated); err != nil {
			m.deadLetters = append(m.deadLetters, DeadLetterEvent{
				LSN: ev.LSN, TxID: ev.TxID, Subject: ev.Subject, Reason: err.Error(), Event: ev,
			})
			m.checkpointLSN = ev.LSN
			m.seenKeys[dedupKey] = true
			continue
		}

		wireFrame, err := EncodeWirePayload(targetReg.ID, migrated)
		if err != nil {
			return out, err
		}

		m.checkpointLSN = ev.LSN
		m.seenKeys[dedupKey] = true
		out = append(out, RoutedStreamEnvelope{
			LSN:           ev.LSN,
			TxID:          ev.TxID,
			Subject:       ev.Subject,
			Topic:         topic,
			Key:           ev.Key,
			Operation:     ev.Operation,
			SchemaID:      targetReg.ID,
			SchemaVersion: targetReg.Version,
			WireFrame:     wireFrame,
			DecodedAfter:  migrated,
		})
	}
	return out, nil
}

// CheckpointLSN returns the highest committed LSN processed by the miner.
func (m *CDCLogMiner) CheckpointLSN() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.checkpointLSN
}

// DeadLetters returns a copy of all dead-lettered WAL events.
func (m *CDCLogMiner) DeadLetters() []DeadLetterEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]DeadLetterEvent, len(m.deadLetters))
	copy(out, m.deadLetters)
	return out
}
