package search

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// ErrReplicationChecksumMismatch indicates a replicated search delta or snapshot failed SHA-256 verification.
var ErrReplicationChecksumMismatch = errors.New("search: replication payload checksum mismatch")

// ShardConfig configures consistent-hash shard assignment and replica filtering for an Engine.
type ShardConfig struct {
	TotalShards int   `json:"total_shards"`
	OwnedShards []int `json:"owned_shards,omitempty"`
	ReplicaAll  bool  `json:"replica_all"`
}

// ShardForID deterministically maps a Document ID to a shard index in [0, max(1, totalShards)-1].
func ShardForID(id string, totalShards int) int {
	if totalShards <= 1 {
		return 0
	}
	sum := sha256.Sum256([]byte("rawgo-search-shard:" + strings.TrimSpace(id)))
	v := binary.BigEndian.Uint64(sum[:8])
	return int(v % uint64(totalShards))
}

// DocVersion tracks the causal LWW version and shard provenance of an indexed or deleted Document.
type DocVersion struct {
	Clock             uint64 `json:"clock"`
	UpdatedAtUnixNano int64  `json:"updated_at_unix_nano"`
	OriginNodeID      string `json:"origin_node_id"`
	Shard             int    `json:"shard"`
	Removed           bool   `json:"removed,omitempty"`
}

func isNewerDocVersion(incoming, existing DocVersion) bool {
	if incoming.Clock != existing.Clock {
		return incoming.Clock > existing.Clock
	}
	if incoming.UpdatedAtUnixNano != existing.UpdatedAtUnixNano {
		return incoming.UpdatedAtUnixNano > existing.UpdatedAtUnixNano
	}
	if incoming.OriginNodeID != existing.OriginNodeID {
		return incoming.OriginNodeID > existing.OriginNodeID
	}
	// If timestamps/clocks are identical on the same node, delete wins over upsert for safety.
	return incoming.Removed && !existing.Removed
}

// SearchReplicationDelta represents an incremental BM25F index mutation streamed between cluster nodes.
type SearchReplicationDelta struct {
	OriginNodeID      string     `json:"origin_node_id"`
	Seq               uint64     `json:"seq"`
	Op                string     `json:"op"` // "upsert" or "delete"
	ID                string     `json:"id,omitempty"`
	Doc               *Document  `json:"doc,omitempty"`
	Batch             []Document `json:"batch,omitempty"`
	Shard             int        `json:"shard"`
	UpdatedAtUnixNano int64      `json:"updated_at_unix_nano"`
	Checksum          string     `json:"checksum"`
	Replicated        bool       `json:"replicated,omitempty"`
}

// SearchReplicationSnapshot represents a point-in-time full or shard-filtered BM25F index snapshot.
type SearchReplicationSnapshot struct {
	OriginNodeID string                `json:"origin_node_id"`
	Seq          uint64                `json:"seq"`
	TakenAt      time.Time             `json:"taken_at"`
	TotalShards  int                   `json:"total_shards"`
	Shards       []int                 `json:"shards,omitempty"`
	Documents    []Document            `json:"documents"`
	Versions     map[string]DocVersion `json:"versions,omitempty"`
	Tombstones   map[string]DocVersion `json:"tombstones,omitempty"`
	Watermarks   map[string]uint64     `json:"watermarks,omitempty"`
	Checksum     string                `json:"checksum"`
}

// ComputeSearchDeltaChecksum computes a canonical SHA-256 hex digest over a SearchReplicationDelta.
func ComputeSearchDeltaChecksum(d SearchReplicationDelta) string {
	canon := struct {
		OriginNodeID      string     `json:"origin_node_id"`
		Seq               uint64     `json:"seq"`
		Op                string     `json:"op"`
		ID                string     `json:"id,omitempty"`
		Doc               *Document  `json:"doc,omitempty"`
		Batch             []Document `json:"batch,omitempty"`
		Shard             int        `json:"shard"`
		UpdatedAtUnixNano int64      `json:"updated_at_unix_nano"`
	}{
		OriginNodeID:      d.OriginNodeID,
		Seq:               d.Seq,
		Op:                d.Op,
		ID:                d.ID,
		Doc:               d.Doc,
		Batch:             d.Batch,
		Shard:             d.Shard,
		UpdatedAtUnixNano: d.UpdatedAtUnixNano,
	}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// VerifySearchReplicationDelta verifies the SHA-256 checksum of a SearchReplicationDelta.
func VerifySearchReplicationDelta(d SearchReplicationDelta) error {
	if strings.TrimSpace(d.Checksum) == "" {
		return fmt.Errorf("%w: missing delta checksum", ErrReplicationChecksumMismatch)
	}
	if ComputeSearchDeltaChecksum(d) != d.Checksum {
		return ErrReplicationChecksumMismatch
	}
	return nil
}

// ComputeSearchSnapshotChecksum computes a canonical SHA-256 hex digest over a SearchReplicationSnapshot.
func ComputeSearchSnapshotChecksum(s SearchReplicationSnapshot) string {
	canon := struct {
		OriginNodeID string                `json:"origin_node_id"`
		Seq          uint64                `json:"seq"`
		TotalShards  int                   `json:"total_shards"`
		Shards       []int                 `json:"shards,omitempty"`
		Documents    []Document            `json:"documents"`
		Versions     map[string]DocVersion `json:"versions,omitempty"`
		Tombstones   map[string]DocVersion `json:"tombstones,omitempty"`
	}{
		OriginNodeID: s.OriginNodeID,
		Seq:          s.Seq,
		TotalShards:  s.TotalShards,
		Shards:       s.Shards,
		Documents:    s.Documents,
		Versions:     s.Versions,
		Tombstones:   s.Tombstones,
	}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// VerifySearchReplicationSnapshot verifies the SHA-256 checksum of a SearchReplicationSnapshot.
func VerifySearchReplicationSnapshot(s SearchReplicationSnapshot) error {
	if strings.TrimSpace(s.Checksum) == "" {
		return fmt.Errorf("%w: missing snapshot checksum", ErrReplicationChecksumMismatch)
	}
	if ComputeSearchSnapshotChecksum(s) != s.Checksum {
		return ErrReplicationChecksumMismatch
	}
	return nil
}

// SearchReplicationHub manages delta ring-buffer retention and real-time subscriber notifications for an Engine.
type SearchReplicationHub struct {
	mu       sync.RWMutex
	maxItems int
	ring     []SearchReplicationDelta
	nextSub  uint64
	subs     map[uint64]func(context.Context, SearchReplicationDelta)
}

func newSearchReplicationHub(maxItems int) *SearchReplicationHub {
	if maxItems <= 0 {
		maxItems = 512
	}
	return &SearchReplicationHub{
		maxItems: maxItems,
		ring:     make([]SearchReplicationDelta, 0, maxItems),
		subs:     make(map[uint64]func(context.Context, SearchReplicationDelta)),
	}
}

func (h *SearchReplicationHub) publish(ctx context.Context, d SearchReplicationDelta) {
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
	listeners := make([]func(context.Context, SearchReplicationDelta), 0, len(h.subs))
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

// Subscribe registers a listener invoked whenever a local or replicated SearchReplicationDelta is applied.
func (h *SearchReplicationHub) Subscribe(fn func(context.Context, SearchReplicationDelta)) func() {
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
// The boolean return value indicates whether the ring buffer covers sinceSeq without gap.
func (h *SearchReplicationHub) DeltasSince(originNodeID string, sinceSeq uint64) ([]SearchReplicationDelta, bool) {
	if h == nil {
		return nil, true
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(h.ring) == 0 {
		return nil, sinceSeq == 0
	}
	var out []SearchReplicationDelta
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

// SetNodeID sets the local node identifier stamped onto outgoing SearchReplicationDeltas and snapshots.
func (e *Engine) SetNodeID(nodeID string) {
	clean := strings.TrimSpace(nodeID)
	if clean == "" {
		clean = "node-local"
	}
	e.mu.Lock()
	e.nodeID = clean
	e.mu.Unlock()
}

// NodeID returns the Engine's configured node identifier.
func (e *Engine) NodeID() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.nodeID
}

// SetShardConfig configures shard count and shard ownership filtering on the Engine.
func (e *Engine) SetShardConfig(cfg ShardConfig) {
	if cfg.TotalShards <= 0 {
		cfg.TotalShards = 1
	}
	if len(cfg.OwnedShards) == 0 && !cfg.ReplicaAll {
		cfg.ReplicaAll = true
	}
	e.mu.Lock()
	e.shardCfg = cfg
	for id, ver := range e.versions {
		ver.Shard = ShardForID(id, cfg.TotalShards)
		e.versions[id] = ver
	}
	for id, ver := range e.tombstones {
		ver.Shard = ShardForID(id, cfg.TotalShards)
		e.tombstones[id] = ver
	}
	e.mu.Unlock()
}

// ShardConfig returns a copy of the Engine's shard configuration.
func (e *Engine) ShardConfig() ShardConfig {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := e.shardCfg
	out.OwnedShards = slices.Clone(e.shardCfg.OwnedShards)
	return out
}

// OwnsShard reports whether this Engine accepts replicated documents for shard.
func (e *Engine) OwnsShard(shard int) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.ownsShardLocked(shard)
}

func (e *Engine) ownsShardLocked(shard int) bool {
	if e.shardCfg.ReplicaAll || len(e.shardCfg.OwnedShards) == 0 {
		return true
	}
	return slices.Contains(e.shardCfg.OwnedShards, shard)
}

// Clock returns the Engine's current monotonic mutation sequence number.
func (e *Engine) Clock() uint64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.seq
}

// PeerWatermarks returns the highest applied replication sequence per origin node ID.
func (e *Engine) PeerWatermarks() map[string]uint64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return maps.Clone(e.watermarks)
}

// Replication returns the Engine's SearchReplicationHub.
func (e *Engine) Replication() *SearchReplicationHub {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.replHub
}

// ApplyDelta verifies and applies a replicated SearchReplicationDelta using causal LWW ordering.
func (e *Engine) ApplyDelta(ctx context.Context, delta SearchReplicationDelta) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := VerifySearchReplicationDelta(delta); err != nil {
		return false, err
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return false, ErrIndexClosed
	}

	totalShards := max(1, e.shardCfg.TotalShards)
	appliedAny := false

	applySingleUpsert := func(doc Document) error {
		cleanID := strings.TrimSpace(doc.ID)
		if cleanID == "" {
			return nil
		}
		shard := ShardForID(cleanID, totalShards)
		if !e.ownsShardLocked(shard) {
			return nil
		}
		incVer := DocVersion{
			Clock:             delta.Seq,
			UpdatedAtUnixNano: delta.UpdatedAtUnixNano,
			OriginNodeID:      delta.OriginNodeID,
			Shard:             shard,
		}
		if curVer, ok := e.versions[cleanID]; ok && !isNewerDocVersion(incVer, curVer) {
			return nil
		}
		if tombVer, ok := e.tombstones[cleanID]; ok && !isNewerDocVersion(incVer, tombVer) {
			return nil
		}
		cloned := cloneDocument(doc)
		if e.store != nil {
			if err := e.store.appendEntries([]walEntry{{Op: walOpUpsert, Doc: &cloned}}); err != nil {
				return err
			}
		}
		e.applyUpsertLocked(cloned)
		e.versions[cleanID] = incVer
		delete(e.tombstones, cleanID)
		appliedAny = true
		return nil
	}

	switch delta.Op {
	case "upsert":
		if delta.Doc != nil {
			if err := applySingleUpsert(*delta.Doc); err != nil {
				e.mu.Unlock()
				return false, err
			}
		}
		for _, d := range delta.Batch {
			if err := applySingleUpsert(d); err != nil {
				e.mu.Unlock()
				return false, err
			}
		}
	case "delete":
		cleanID := strings.TrimSpace(delta.ID)
		if cleanID != "" {
			shard := ShardForID(cleanID, totalShards)
			if e.ownsShardLocked(shard) {
				incTomb := DocVersion{
					Clock:             delta.Seq,
					UpdatedAtUnixNano: delta.UpdatedAtUnixNano,
					OriginNodeID:      delta.OriginNodeID,
					Shard:             shard,
					Removed:           true,
				}
				stale := false
				if curVer, ok := e.versions[cleanID]; ok && !isNewerDocVersion(incTomb, curVer) {
					stale = true
				}
				if tombVer, ok := e.tombstones[cleanID]; ok && !isNewerDocVersion(incTomb, tombVer) {
					stale = true
				}
				if !stale {
					if e.store != nil {
						if _, exists := e.docs[cleanID]; exists {
							if err := e.store.appendEntries([]walEntry{{Op: walOpDelete, ID: cleanID}}); err != nil {
								e.mu.Unlock()
								return false, err
							}
						}
					}
					e.applyDeleteLocked(cleanID)
					delete(e.versions, cleanID)
					e.tombstones[cleanID] = incTomb
					appliedAny = true
				}
			}
		}
	}

	if delta.Seq > e.seq {
		e.seq = delta.Seq
	}
	if delta.OriginNodeID != "" && delta.Seq > e.watermarks[delta.OriginNodeID] {
		e.watermarks[delta.OriginNodeID] = delta.Seq
	}
	hub := e.replHub
	e.mu.Unlock()

	if appliedAny && hub != nil {
		repDelta := delta
		repDelta.Replicated = true
		hub.publish(ctx, repDelta)
	}
	return appliedAny, nil
}

// ExportSnapshot exports a SHA-256 checksummed snapshot of all indexed documents (or only the specified shards).
func (e *Engine) ExportSnapshot(shards ...int) (SearchReplicationSnapshot, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return SearchReplicationSnapshot{}, ErrIndexClosed
	}

	totalShards := max(1, e.shardCfg.TotalShards)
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

	ids := make([]string, 0, len(e.docs))
	for id := range e.docs {
		if matchShard(id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)

	docs := make([]Document, 0, len(ids))
	versions := make(map[string]DocVersion, len(ids))
	for _, id := range ids {
		docs = append(docs, cloneDocument(e.docs[id].doc))
		if ver, ok := e.versions[id]; ok {
			ver.Shard = ShardForID(id, totalShards)
			versions[id] = ver
		} else {
			versions[id] = DocVersion{
				Clock:        e.seq,
				OriginNodeID: e.nodeID,
				Shard:        ShardForID(id, totalShards),
			}
		}
	}

	tombstones := make(map[string]DocVersion)
	for id, tv := range e.tombstones {
		if matchShard(id) {
			tv.Shard = ShardForID(id, totalShards)
			tombstones[id] = tv
		}
	}

	snap := SearchReplicationSnapshot{
		OriginNodeID: e.nodeID,
		Seq:          e.seq,
		TakenAt:      time.Now().UTC(),
		TotalShards:  totalShards,
		Shards:       slices.Clone(shards),
		Documents:    docs,
		Versions:     versions,
		Tombstones:   tombstones,
		Watermarks:   maps.Clone(e.watermarks),
	}
	snap.Checksum = ComputeSearchSnapshotChecksum(snap)
	return snap, nil
}

// MergeSnapshot verifies and causally merges a SearchReplicationSnapshot into the Engine, returning the number of applied changes.
func (e *Engine) MergeSnapshot(ctx context.Context, snap SearchReplicationSnapshot) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := VerifySearchReplicationSnapshot(snap); err != nil {
		return 0, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return 0, ErrIndexClosed
	}

	totalShards := max(1, e.shardCfg.TotalShards)
	applied := 0
	var walEntries []walEntry

	// 1. Apply tombstones first via causal LWW
	for id, incTomb := range snap.Tombstones {
		shard := ShardForID(id, totalShards)
		if !e.ownsShardLocked(shard) {
			continue
		}
		incTomb.Shard = shard
		incTomb.Removed = true
		if curVer, ok := e.versions[id]; ok && !isNewerDocVersion(incTomb, curVer) {
			continue
		}
		if curTomb, ok := e.tombstones[id]; ok && !isNewerDocVersion(incTomb, curTomb) {
			continue
		}
		if _, exists := e.docs[id]; exists {
			e.applyDeleteLocked(id)
			walEntries = append(walEntries, walEntry{Op: walOpDelete, ID: id})
		}
		delete(e.versions, id)
		e.tombstones[id] = incTomb
		applied++
	}

	// 2. Apply documents via causal LWW
	for _, doc := range snap.Documents {
		cleanID := strings.TrimSpace(doc.ID)
		if cleanID == "" {
			continue
		}
		shard := ShardForID(cleanID, totalShards)
		if !e.ownsShardLocked(shard) {
			continue
		}
		incVer, ok := snap.Versions[cleanID]
		if !ok {
			incVer = DocVersion{
				Clock:             snap.Seq,
				UpdatedAtUnixNano: snap.TakenAt.UnixNano(),
				OriginNodeID:      snap.OriginNodeID,
				Shard:             shard,
			}
		} else {
			incVer.Shard = shard
		}
		if curVer, hasCur := e.versions[cleanID]; hasCur && !isNewerDocVersion(incVer, curVer) {
			continue
		}
		if curTomb, hasTomb := e.tombstones[cleanID]; hasTomb && !isNewerDocVersion(incVer, curTomb) {
			continue
		}
		cloned := cloneDocument(doc)
		e.applyUpsertLocked(cloned)
		e.versions[cleanID] = incVer
		delete(e.tombstones, cleanID)
		walEntries = append(walEntries, walEntry{Op: walOpUpsert, Doc: &cloned})
		applied++
	}

	if e.store != nil && len(walEntries) > 0 {
		if err := e.store.appendEntries(walEntries); err != nil {
			return applied, err
		}
	}

	if snap.Seq > e.seq {
		e.seq = snap.Seq
	}
	if snap.OriginNodeID != "" && snap.Seq > e.watermarks[snap.OriginNodeID] {
		e.watermarks[snap.OriginNodeID] = snap.Seq
	}
	for k, v := range snap.Watermarks {
		if v > e.watermarks[k] {
			e.watermarks[k] = v
		}
	}
	return applied, nil
}

// ApplySnapshot verifies and merges a SearchReplicationSnapshot into the Engine.
func (e *Engine) ApplySnapshot(ctx context.Context, snap SearchReplicationSnapshot) error {
	_, err := e.MergeSnapshot(ctx, snap)
	return err
}

// MergeSearchResults merges scatter-gather SearchResults from multiple shards or cluster nodes,
// deduplicating hits by Document ID (keeping the highest BM25F score and merging highlights),
// recomputing facet aggregations across deduplicated hits, and paginating [offset : offset+limit].
func MergeSearchResults(results []*SearchResult, offset, limit int, facetReqs []FacetRequest) *SearchResult {
	start := time.Now()
	if limit <= 0 {
		limit = 20
	}
	if limit > 500 {
		limit = 500
	}
	offset = max(0, offset)

	byID := make(map[string]SearchHit)
	var maxDuration time.Duration

	for _, res := range results {
		if res == nil {
			continue
		}
		if res.Duration > maxDuration {
			maxDuration = res.Duration
		}
		for _, h := range res.Hits {
			if strings.TrimSpace(h.ID) == "" {
				continue
			}
			existing, ok := byID[h.ID]
			if !ok || h.Score > existing.Score {
				clonedHit := SearchHit{
					ID:           h.ID,
					Score:        h.Score,
					Shard:        h.Shard,
					OriginNodeID: h.OriginNodeID,
					Document:     cloneDocument(h.Document),
				}
				if len(h.Highlights) > 0 {
					clonedHit.Highlights = maps.Clone(h.Highlights)
				} else if ok && len(existing.Highlights) > 0 {
					clonedHit.Highlights = maps.Clone(existing.Highlights)
				}
				byID[h.ID] = clonedHit
			} else if len(existing.Highlights) == 0 && len(h.Highlights) > 0 {
				existing.Highlights = maps.Clone(h.Highlights)
				byID[h.ID] = existing
			}
		}
	}

	mergedHits := make([]SearchHit, 0, len(byID))
	for _, h := range byID {
		mergedHits = append(mergedHits, h)
	}
	slices.SortFunc(mergedHits, func(a, b SearchHit) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})

	var facetOut map[string][]FacetBucket
	if len(facetReqs) > 0 {
		facetOut = make(map[string][]FacetBucket, len(facetReqs))
		for _, freq := range facetReqs {
			counts := make(map[string]int)
			for _, h := range mergedHits {
				if vals, ok := h.Document.Facets[freq.Field]; ok {
					seenVal := make(map[string]struct{}, len(vals))
					for _, v := range vals {
						clean := strings.TrimSpace(v)
						if clean != "" {
							seenVal[clean] = struct{}{}
						}
					}
					for v := range seenVal {
						counts[v]++
					}
				}
			}
			buckets := make([]FacetBucket, 0, len(counts))
			for val, cnt := range counts {
				buckets = append(buckets, FacetBucket{Value: val, Count: cnt})
			}
			slices.SortFunc(buckets, func(a, b FacetBucket) int {
				if a.Count != b.Count {
					return cmp.Compare(b.Count, a.Count)
				}
				return cmp.Compare(a.Value, b.Value)
			})
			if freq.Limit > 0 && len(buckets) > freq.Limit {
				buckets = buckets[:freq.Limit]
			}
			facetOut[freq.Field] = buckets
		}
	}

	totalMatches := len(mergedHits)
	var page []SearchHit
	if offset < totalMatches {
		end := min(totalMatches, offset+limit)
		page = mergedHits[offset:end]
	} else {
		page = []SearchHit{}
	}

	return &SearchResult{
		Total:    totalMatches,
		Offset:   offset,
		Limit:    limit,
		Hits:     page,
		Facets:   facetOut,
		Duration: maxDuration + time.Since(start),
	}
}
