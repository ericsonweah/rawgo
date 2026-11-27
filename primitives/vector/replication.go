package vector

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrReplicationChecksumMismatch indicates a replicated vector delta or snapshot failed SHA-256 verification.
var ErrReplicationChecksumMismatch = errors.New("vector: replication payload checksum mismatch")

// ShardConfig configures consistent-hash shard assignment and replica filtering for an Index.
type ShardConfig struct {
	TotalShards int   `json:"total_shards"`
	OwnedShards []int `json:"owned_shards,omitempty"`
	ReplicaAll  bool  `json:"replica_all"`
}

// ShardForID deterministically maps a Record ID to a shard index in [0, max(1, totalShards)-1].
// Uses the same canonical hash domain as primitives/search so co-indexed BM25F documents and HNSW
// vector embeddings always map to the same shard index.
func ShardForID(id string, totalShards int) int {
	if totalShards <= 1 {
		return 0
	}
	sum := sha256.Sum256([]byte("rawgo-search-shard:" + strings.TrimSpace(id)))
	v := binary.BigEndian.Uint64(sum[:8])
	return int(v % uint64(totalShards))
}

// RecordVersion tracks the causal LWW version and shard provenance of an indexed or deleted vector Record.
type RecordVersion struct {
	Clock             uint64 `json:"clock"`
	UpdatedAtUnixNano int64  `json:"updated_at_unix_nano"`
	OriginNodeID      string `json:"origin_node_id"`
	Shard             int    `json:"shard"`
	Removed           bool   `json:"removed,omitempty"`
}

func isNewerRecordVersion(incoming, existing RecordVersion) bool {
	if incoming.Clock != existing.Clock {
		return incoming.Clock > existing.Clock
	}
	if incoming.UpdatedAtUnixNano != existing.UpdatedAtUnixNano {
		return incoming.UpdatedAtUnixNano > existing.UpdatedAtUnixNano
	}
	if incoming.OriginNodeID != existing.OriginNodeID {
		return incoming.OriginNodeID > existing.OriginNodeID
	}
	return incoming.Removed && !existing.Removed
}

// VectorReplicationDelta represents an incremental HNSW index mutation streamed between cluster nodes.
type VectorReplicationDelta struct {
	OriginNodeID      string   `json:"origin_node_id"`
	Seq               uint64   `json:"seq"`
	Op                string   `json:"op"` // "upsert" or "delete"
	ID                string   `json:"id,omitempty"`
	Record            *Record  `json:"record,omitempty"`
	Batch             []Record `json:"batch,omitempty"`
	Shard             int      `json:"shard"`
	UpdatedAtUnixNano int64    `json:"updated_at_unix_nano"`
	Checksum          string   `json:"checksum"`
	Replicated        bool     `json:"replicated,omitempty"`
}

// VectorReplicationSnapshot represents a point-in-time full or shard-filtered HNSW vector index snapshot.
type VectorReplicationSnapshot struct {
	OriginNodeID string                   `json:"origin_node_id"`
	Seq          uint64                   `json:"seq"`
	TakenAt      time.Time                `json:"taken_at"`
	Dimension    int                      `json:"dimension"`
	Metric       Metric                   `json:"metric"`
	TotalShards  int                      `json:"total_shards"`
	Shards       []int                    `json:"shards,omitempty"`
	Records      []Record                 `json:"records"`
	Versions     map[string]RecordVersion `json:"versions,omitempty"`
	Tombstones   map[string]RecordVersion `json:"tombstones,omitempty"`
	Watermarks   map[string]uint64        `json:"watermarks,omitempty"`
	Checksum     string                   `json:"checksum"`
}

// ComputeVectorDeltaChecksum computes a canonical SHA-256 hex digest over a VectorReplicationDelta.
func ComputeVectorDeltaChecksum(d VectorReplicationDelta) string {
	canon := struct {
		OriginNodeID      string   `json:"origin_node_id"`
		Seq               uint64   `json:"seq"`
		Op                string   `json:"op"`
		ID                string   `json:"id,omitempty"`
		Record            *Record  `json:"record,omitempty"`
		Batch             []Record `json:"batch,omitempty"`
		Shard             int      `json:"shard"`
		UpdatedAtUnixNano int64    `json:"updated_at_unix_nano"`
	}{
		OriginNodeID:      d.OriginNodeID,
		Seq:               d.Seq,
		Op:                d.Op,
		ID:                d.ID,
		Record:            d.Record,
		Batch:             d.Batch,
		Shard:             d.Shard,
		UpdatedAtUnixNano: d.UpdatedAtUnixNano,
	}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// VerifyVectorReplicationDelta verifies the SHA-256 checksum of a VectorReplicationDelta.
func VerifyVectorReplicationDelta(d VectorReplicationDelta) error {
	if strings.TrimSpace(d.Checksum) == "" {
		return fmt.Errorf("%w: missing delta checksum", ErrReplicationChecksumMismatch)
	}
	if ComputeVectorDeltaChecksum(d) != d.Checksum {
		return ErrReplicationChecksumMismatch
	}
	return nil
}

// ComputeVectorSnapshotChecksum computes a canonical SHA-256 hex digest over a VectorReplicationSnapshot.
func ComputeVectorSnapshotChecksum(s VectorReplicationSnapshot) string {
	canon := struct {
		OriginNodeID string                   `json:"origin_node_id"`
		Seq          uint64                   `json:"seq"`
		Dimension    int                      `json:"dimension"`
		Metric       Metric                   `json:"metric"`
		TotalShards  int                      `json:"total_shards"`
		Shards       []int                    `json:"shards,omitempty"`
		Records      []Record                 `json:"records"`
		Versions     map[string]RecordVersion `json:"versions,omitempty"`
		Tombstones   map[string]RecordVersion `json:"tombstones,omitempty"`
	}{
		OriginNodeID: s.OriginNodeID,
		Seq:          s.Seq,
		Dimension:    s.Dimension,
		Metric:       s.Metric,
		TotalShards:  s.TotalShards,
		Shards:       s.Shards,
		Records:      s.Records,
		Versions:     s.Versions,
		Tombstones:   s.Tombstones,
	}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// VerifyVectorReplicationSnapshot verifies the SHA-256 checksum of a VectorReplicationSnapshot.
func VerifyVectorReplicationSnapshot(s VectorReplicationSnapshot) error {
	if strings.TrimSpace(s.Checksum) == "" {
		return fmt.Errorf("%w: missing snapshot checksum", ErrReplicationChecksumMismatch)
	}
	if ComputeVectorSnapshotChecksum(s) != s.Checksum {
		return ErrReplicationChecksumMismatch
	}
	return nil
}

// VectorReplicationHub manages delta ring-buffer retention and real-time subscriber notifications for an Index.
type VectorReplicationHub struct {
	mu       sync.RWMutex
	maxItems int
	ring     []VectorReplicationDelta
	nextSub  uint64
	subs     map[uint64]func(context.Context, VectorReplicationDelta)
}

func newVectorReplicationHub(maxItems int) *VectorReplicationHub {
	if maxItems <= 0 {
		maxItems = 512
	}
	return &VectorReplicationHub{
		maxItems: maxItems,
		ring:     make([]VectorReplicationDelta, 0, maxItems),
		subs:     make(map[uint64]func(context.Context, VectorReplicationDelta)),
	}
}

func (h *VectorReplicationHub) publish(ctx context.Context, d VectorReplicationDelta) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if len(h.ring) >= h.maxItems {
		copy(h.ring, h.ring[1:])
		h.ring[len(h.ring)-1] = d
	} else {
		h.ring = append(h.ring, d)
	}
	listeners := make([]func(context.Context, VectorReplicationDelta), 0, len(h.subs))
	for _, fn := range h.subs {
		if fn != nil {
			listeners = append(listeners, fn)
		}
	}
	h.mu.Unlock()

	for _, fn := range listeners {
		fn(ctx, d)
	}
}

// Subscribe registers a listener invoked whenever a local or replicated VectorReplicationDelta is applied.
func (h *VectorReplicationHub) Subscribe(fn func(context.Context, VectorReplicationDelta)) func() {
	if h == nil || fn == nil {
		return func() {}
	}
	h.mu.Lock()
	h.nextSub++
	id := h.nextSub
	h.subs[id] = fn
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		delete(h.subs, id)
		h.mu.Unlock()
	}
}

// DeltasSince returns buffered deltas from originNodeID (or all nodes if empty) with Seq > sinceSeq.
func (h *VectorReplicationHub) DeltasSince(originNodeID string, sinceSeq uint64) ([]VectorReplicationDelta, bool) {
	if h == nil {
		return nil, true
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(h.ring) == 0 {
		return nil, sinceSeq == 0
	}
	var out []VectorReplicationDelta
	var minSeen uint64
	for _, d := range h.ring {
		if originNodeID != "" && d.OriginNodeID != originNodeID {
			continue
		}
		if minSeen == 0 || d.Seq < minSeen {
			minSeen = d.Seq
		}
		if d.Seq > sinceSeq {
			out = append(out, d)
		}
	}
	if sinceSeq > 0 && minSeen > sinceSeq+1 {
		return nil, false
	}
	return out, true
}

func cloneRecord(r Record) Record {
	out := Record{
		ID:     r.ID,
		Vector: slices.Clone(r.Vector),
	}
	if len(r.Metadata) > 0 {
		out.Metadata = maps.Clone(r.Metadata)
	}
	return out
}

// SetNodeID sets the local node identifier stamped onto outgoing VectorReplicationDeltas and snapshots.
func (idx *Index) SetNodeID(nodeID string) {
	clean := strings.TrimSpace(nodeID)
	if clean == "" {
		clean = "node-local"
	}
	idx.mu.Lock()
	idx.nodeID = clean
	idx.mu.Unlock()
}

// NodeID returns the Index's configured node identifier.
func (idx *Index) NodeID() string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.nodeID
}

// SetShardConfig configures shard count and shard ownership filtering on the Index.
func (idx *Index) SetShardConfig(cfg ShardConfig) {
	if cfg.TotalShards <= 0 {
		cfg.TotalShards = 1
	}
	if len(cfg.OwnedShards) == 0 && !cfg.ReplicaAll {
		cfg.ReplicaAll = true
	}
	idx.mu.Lock()
	idx.shardCfg = cfg
	for id, ver := range idx.versions {
		ver.Shard = ShardForID(id, cfg.TotalShards)
		idx.versions[id] = ver
	}
	for id, ver := range idx.tombstones {
		ver.Shard = ShardForID(id, cfg.TotalShards)
		idx.tombstones[id] = ver
	}
	idx.mu.Unlock()
}

// ShardConfig returns a copy of the Index's shard configuration.
func (idx *Index) ShardConfig() ShardConfig {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := idx.shardCfg
	out.OwnedShards = slices.Clone(idx.shardCfg.OwnedShards)
	return out
}

// OwnsShard reports whether this Index accepts replicated records for shard.
func (idx *Index) OwnsShard(shard int) bool {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.ownsShardLocked(shard)
}

func (idx *Index) ownsShardLocked(shard int) bool {
	if idx.shardCfg.ReplicaAll || len(idx.shardCfg.OwnedShards) == 0 {
		return true
	}
	return slices.Contains(idx.shardCfg.OwnedShards, shard)
}

// Clock returns the Index's current monotonic mutation sequence number.
func (idx *Index) Clock() uint64 {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.seq
}

// PeerWatermarks returns the highest applied replication sequence per origin node ID.
func (idx *Index) PeerWatermarks() map[string]uint64 {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return maps.Clone(idx.watermarks)
}

// Replication returns the Index's VectorReplicationHub.
func (idx *Index) Replication() *VectorReplicationHub {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.replHub
}

// BatchUpsert inserts or updates a batch of vector Records atomically.
func (idx *Index) BatchUpsert(recs []Record) error {
	for _, r := range recs {
		if err := idx.Upsert(r); err != nil {
			return err
		}
	}
	return nil
}

// ApplyDelta verifies and applies a replicated VectorReplicationDelta using causal LWW ordering.
func (idx *Index) ApplyDelta(ctx context.Context, delta VectorReplicationDelta) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := VerifyVectorReplicationDelta(delta); err != nil {
		return false, err
	}

	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return false, ErrIndexClosed
	}

	totalShards := maxInt(1, idx.shardCfg.TotalShards)
	appliedAny := false

	applySingleUpsert := func(rec Record) error {
		cleanID := strings.TrimSpace(rec.ID)
		if cleanID == "" || len(rec.Vector) == 0 {
			return nil
		}
		shard := ShardForID(cleanID, totalShards)
		if !idx.ownsShardLocked(shard) {
			return nil
		}
		incVer := RecordVersion{
			Clock:             delta.Seq,
			UpdatedAtUnixNano: delta.UpdatedAtUnixNano,
			OriginNodeID:      delta.OriginNodeID,
			Shard:             shard,
		}
		if curVer, ok := idx.versions[cleanID]; ok && !isNewerRecordVersion(incVer, curVer) {
			return nil
		}
		if tombVer, ok := idx.tombstones[cleanID]; ok && !isNewerRecordVersion(incVer, tombVer) {
			return nil
		}
		rec.ID = cleanID
		if err := idx.appendWAL(walEntry{Op: "upsert", ID: cleanID, Record: &rec}); err != nil {
			return err
		}
		if err := idx.insertInMemory(rec); err != nil {
			return err
		}
		idx.versions[cleanID] = incVer
		delete(idx.tombstones, cleanID)
		appliedAny = true
		return nil
	}

	switch delta.Op {
	case "upsert":
		if delta.Record != nil {
			if err := applySingleUpsert(*delta.Record); err != nil {
				idx.mu.Unlock()
				return false, err
			}
		}
		for _, r := range delta.Batch {
			if err := applySingleUpsert(r); err != nil {
				idx.mu.Unlock()
				return false, err
			}
		}
	case "delete":
		cleanID := strings.TrimSpace(delta.ID)
		if cleanID != "" {
			shard := ShardForID(cleanID, totalShards)
			if idx.ownsShardLocked(shard) {
				incTomb := RecordVersion{
					Clock:             delta.Seq,
					UpdatedAtUnixNano: delta.UpdatedAtUnixNano,
					OriginNodeID:      delta.OriginNodeID,
					Shard:             shard,
					Removed:           true,
				}
				stale := false
				if curVer, ok := idx.versions[cleanID]; ok && !isNewerRecordVersion(incTomb, curVer) {
					stale = true
				}
				if tombVer, ok := idx.tombstones[cleanID]; ok && !isNewerRecordVersion(incTomb, tombVer) {
					stale = true
				}
				if !stale {
					if _, exists := idx.nodes[cleanID]; exists {
						if err := idx.appendWAL(walEntry{Op: "delete", ID: cleanID}); err != nil {
							idx.mu.Unlock()
							return false, err
						}
						idx.deleteInMemory(cleanID)
					}
					delete(idx.versions, cleanID)
					idx.tombstones[cleanID] = incTomb
					appliedAny = true
				}
			}
		}
	}

	if delta.Seq > idx.seq {
		idx.seq = delta.Seq
	}
	if delta.OriginNodeID != "" && delta.Seq > idx.watermarks[delta.OriginNodeID] {
		idx.watermarks[delta.OriginNodeID] = delta.Seq
	}
	hub := idx.replHub
	idx.mu.Unlock()

	if appliedAny && hub != nil {
		repDelta := delta
		repDelta.Replicated = true
		hub.publish(ctx, repDelta)
	}
	return appliedAny, nil
}

// ExportSnapshot exports a SHA-256 checksummed snapshot of all vector Records (or only the specified shards).
func (idx *Index) ExportSnapshot(shards ...int) (VectorReplicationSnapshot, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if idx.closed {
		return VectorReplicationSnapshot{}, ErrIndexClosed
	}

	totalShards := maxInt(1, idx.shardCfg.TotalShards)
	shardFilter := make(map[int]struct{}, len(shards))
	for _, s := range shards {
		shardFilter[s] = struct{}{}
	}
	matchShard := func(id string) bool {
		if len(shardFilter) == 0 {
			return true
		}
		_, ok := shardFilter[ShardForID(id, totalShards)]
		return ok
	}

	ids := make([]string, 0, len(idx.nodes))
	for id := range idx.nodes {
		if matchShard(id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)

	records := make([]Record, 0, len(ids))
	versions := make(map[string]RecordVersion, len(ids))
	for _, id := range ids {
		n := idx.nodes[id]
		records = append(records, Record{
			ID:       n.ID,
			Vector:   slices.Clone(n.effectiveVector()),
			Metadata: maps.Clone(n.Metadata),
		})
		if ver, ok := idx.versions[id]; ok {
			ver.Shard = ShardForID(id, totalShards)
			versions[id] = ver
		} else {
			versions[id] = RecordVersion{
				Clock:        idx.seq,
				OriginNodeID: idx.nodeID,
				Shard:        ShardForID(id, totalShards),
			}
		}
	}

	tombstones := make(map[string]RecordVersion)
	for id, tv := range idx.tombstones {
		if matchShard(id) {
			tv.Shard = ShardForID(id, totalShards)
			tombstones[id] = tv
		}
	}

	snap := VectorReplicationSnapshot{
		OriginNodeID: idx.nodeID,
		Seq:          idx.seq,
		TakenAt:      time.Now().UTC(),
		Dimension:    idx.opts.Dimension,
		Metric:       idx.opts.Metric,
		TotalShards:  totalShards,
		Shards:       slices.Clone(shards),
		Records:      records,
		Versions:     versions,
		Tombstones:   tombstones,
		Watermarks:   maps.Clone(idx.watermarks),
	}
	snap.Checksum = ComputeVectorSnapshotChecksum(snap)
	return snap, nil
}

// MergeSnapshot verifies and causally merges a VectorReplicationSnapshot into the Index, returning the number of applied changes.
func (idx *Index) MergeSnapshot(ctx context.Context, snap VectorReplicationSnapshot) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := VerifyVectorReplicationSnapshot(snap); err != nil {
		return 0, err
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.closed {
		return 0, ErrIndexClosed
	}

	totalShards := maxInt(1, idx.shardCfg.TotalShards)
	applied := 0

	// 1. Apply tombstones first via causal LWW
	for id, incTomb := range snap.Tombstones {
		shard := ShardForID(id, totalShards)
		if !idx.ownsShardLocked(shard) {
			continue
		}
		incTomb.Shard = shard
		incTomb.Removed = true
		if curVer, ok := idx.versions[id]; ok && !isNewerRecordVersion(incTomb, curVer) {
			continue
		}
		if curTomb, ok := idx.tombstones[id]; ok && !isNewerRecordVersion(incTomb, curTomb) {
			continue
		}
		if _, exists := idx.nodes[id]; exists {
			if err := idx.appendWAL(walEntry{Op: "delete", ID: id}); err != nil {
				return applied, err
			}
			idx.deleteInMemory(id)
		}
		delete(idx.versions, id)
		idx.tombstones[id] = incTomb
		applied++
	}

	// 2. Apply vector records via causal LWW
	for _, rec := range snap.Records {
		cleanID := strings.TrimSpace(rec.ID)
		if cleanID == "" || len(rec.Vector) == 0 {
			continue
		}
		shard := ShardForID(cleanID, totalShards)
		if !idx.ownsShardLocked(shard) {
			continue
		}
		incVer, ok := snap.Versions[cleanID]
		if !ok {
			incVer = RecordVersion{
				Clock:             snap.Seq,
				UpdatedAtUnixNano: snap.TakenAt.UnixNano(),
				OriginNodeID:      snap.OriginNodeID,
				Shard:             shard,
			}
		} else {
			incVer.Shard = shard
		}
		if curVer, hasCur := idx.versions[cleanID]; hasCur && !isNewerRecordVersion(incVer, curVer) {
			continue
		}
		if curTomb, hasTomb := idx.tombstones[cleanID]; hasTomb && !isNewerRecordVersion(incVer, curTomb) {
			continue
		}
		rec.ID = cleanID
		if err := idx.appendWAL(walEntry{Op: "upsert", ID: cleanID, Record: &rec}); err != nil {
			return applied, err
		}
		if err := idx.insertInMemory(rec); err != nil {
			return applied, err
		}
		idx.versions[cleanID] = incVer
		delete(idx.tombstones, cleanID)
		applied++
	}

	if snap.Seq > idx.seq {
		idx.seq = snap.Seq
	}
	if snap.OriginNodeID != "" && snap.Seq > idx.watermarks[snap.OriginNodeID] {
		idx.watermarks[snap.OriginNodeID] = snap.Seq
	}
	for k, v := range snap.Watermarks {
		if v > idx.watermarks[k] {
			idx.watermarks[k] = v
		}
	}
	return applied, nil
}

// ApplySnapshot verifies and merges a VectorReplicationSnapshot into the Index.
func (idx *Index) ApplySnapshot(ctx context.Context, snap VectorReplicationSnapshot) error {
	_, err := idx.MergeSnapshot(ctx, snap)
	return err
}

// MergeVectorHits merges scatter-gather HNSW search hits from multiple shards or cluster nodes,
// deduplicating by ID (retaining the highest similarity score) and returning the topK results.
func MergeVectorHits(shardHits [][]Hit, topK int) []Hit {
	if topK <= 0 {
		topK = 10
	}
	byID := make(map[string]Hit)
	for _, list := range shardHits {
		for _, h := range list {
			if strings.TrimSpace(h.ID) == "" {
				continue
			}
			existing, ok := byID[h.ID]
			if !ok || h.Score > existing.Score {
				cloned := Hit{
					ID:           h.ID,
					Score:        h.Score,
					Shard:        h.Shard,
					OriginNodeID: h.OriginNodeID,
				}
				if len(h.Metadata) > 0 {
					cloned.Metadata = maps.Clone(h.Metadata)
				} else if ok && len(existing.Metadata) > 0 {
					cloned.Metadata = maps.Clone(existing.Metadata)
				}
				byID[h.ID] = cloned
			}
		}
	}

	merged := make([]Hit, 0, len(byID))
	for _, h := range byID {
		merged = append(merged, h)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Score != merged[j].Score {
			return merged[i].Score > merged[j].Score
		}
		return merged[i].ID < merged[j].ID
	})
	if len(merged) > topK {
		merged = merged[:topK]
	}
	return merged
}
