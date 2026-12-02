package crdt

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalidMeshConfig indicates a missing mesh or replica identifier.
	ErrInvalidMeshConfig = errors.New("crdt: invalid edge mesh or replica identifier")
	// ErrMeshNotFound indicates the requested edge state mesh does not exist.
	ErrMeshNotFound = errors.New("crdt: edge state mesh not found")
	// ErrReplicaNotFound indicates the requested replica node is not registered in the mesh.
	ErrReplicaNotFound = errors.New("crdt: edge replica not found in mesh")
)

// EdgeMeshMutation describes a conflict-free write applied locally at any edge replica,
// even while disconnected or partitioned from peer replicas.
type EdgeMeshMutation struct {
	MeshID    string `json:"mesh_id"`
	ReplicaID string `json:"replica_id"`
	Region    string `json:"region,omitempty"`
	Kind      string `json:"kind"` // "set_register", "add_set", "remove_set", "inc_counter"
	Key       string `json:"key"`
	Value     string `json:"value,omitempty"`
	Delta     int64  `json:"delta,omitempty"`
}

// EdgeReplicaStatus summarizes a single edge replica's materialized CRDT state, causal clock, and Merkle digest.
type EdgeReplicaStatus struct {
	ReplicaID      string              `json:"replica_id"`
	Region         string              `json:"region"`
	Partitioned    bool                `json:"partitioned"`
	MerkleDigest   string              `json:"merkle_digest"`
	VectorClock    map[string]uint64   `json:"vector_clock"`
	OpCount        int                 `json:"op_count"`
	RegisterCount  int                 `json:"register_count"`
	ActiveSetItems int                 `json:"active_set_items"`
	Registers      map[string]string   `json:"registers"`
	Sets           map[string][]string `json:"sets"`
	Counters       map[string]int64    `json:"counters"`
	LastMutatedAt  time.Time           `json:"last_mutated_at,omitempty"`
	LastSyncedAt   time.Time           `json:"last_synced_at,omitempty"`
}

// EdgeMeshConvergenceReport reports global convergence across all replicas of an edge state mesh.
type EdgeMeshConvergenceReport struct {
	MeshID           string              `json:"mesh_id"`
	Converged        bool                `json:"converged"`
	ConnectedSynced  bool                `json:"connected_synced"`
	ReplicaCount     int                 `json:"replica_count"`
	PartitionedCount int                 `json:"partitioned_count"`
	UniqueDigests    int                 `json:"unique_digests"`
	ConsensusDigest  string              `json:"consensus_digest"`
	DeltasExchanged  int                 `json:"deltas_exchanged"`
	OpsApplied       int                 `json:"ops_applied"`
	Replicas         []EdgeReplicaStatus `json:"replicas"`
	EvaluatedAt      time.Time           `json:"evaluated_at"`
}

type edgeReplicaNode struct {
	replicaID     string
	region        string
	partitioned   bool
	doc           *Document
	lastMutatedAt time.Time
	lastSyncedAt  time.Time
}

type edgeMeshSlot struct {
	meshID   string
	replicas map[string]*edgeReplicaNode
}

// EdgeStateMeshCoordinator orchestrates multi-master LWWRegister, ORSet, and PNCounter convergence
// across edge replicas using causal VectorClocks, Hybrid Logical Clocks (HLC), and SHA-256 Merkle digests.
type EdgeStateMeshCoordinator struct {
	mu     sync.RWMutex
	meshes map[string]*edgeMeshSlot
}

// NewEdgeStateMeshCoordinator creates an empty multi-master edge CRDT state coordinator.
func NewEdgeStateMeshCoordinator() *EdgeStateMeshCoordinator {
	return &EdgeStateMeshCoordinator{
		meshes: make(map[string]*edgeMeshSlot),
	}
}

// EnsureReplica registers (or updates region metadata for) a replica inside meshID and returns its status.
func (c *EdgeStateMeshCoordinator) EnsureReplica(meshID, replicaID, region string) (EdgeReplicaStatus, error) {
	mID := strings.TrimSpace(meshID)
	rID := strings.TrimSpace(replicaID)
	if c == nil || mID == "" || rID == "" {
		return EdgeReplicaStatus{}, ErrInvalidMeshConfig
	}
	reg := strings.TrimSpace(region)
	if reg == "" {
		reg = "us-east"
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	mesh := c.ensureMeshLocked(mID)
	rep := c.ensureReplicaLocked(mesh, rID, reg)
	return snapshotReplicaStatusLocked(rep), nil
}

// SetPartitioned toggles simulated or operational network partition isolation on a replica.
// While partitioned, local writes still succeed on the replica, while anti-entropy gossip skips it until healed.
func (c *EdgeStateMeshCoordinator) SetPartitioned(meshID, replicaID string, partitioned bool) (EdgeReplicaStatus, error) {
	mID := strings.TrimSpace(meshID)
	rID := strings.TrimSpace(replicaID)
	if c == nil || mID == "" || rID == "" {
		return EdgeReplicaStatus{}, ErrInvalidMeshConfig
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	mesh, ok := c.meshes[mID]
	if !ok {
		return EdgeReplicaStatus{}, ErrMeshNotFound
	}
	rep, ok := mesh.replicas[rID]
	if !ok {
		return EdgeReplicaStatus{}, ErrReplicaNotFound
	}
	rep.partitioned = partitioned
	return snapshotReplicaStatusLocked(rep), nil
}

// ApplyMutation applies a conflict-free LWWRegister, ORSet, or PNCounter mutation to mut.ReplicaID.
func (c *EdgeStateMeshCoordinator) ApplyMutation(mut EdgeMeshMutation) (EdgeReplicaStatus, error) {
	mID := strings.TrimSpace(mut.MeshID)
	rID := strings.TrimSpace(mut.ReplicaID)
	key := strings.TrimSpace(mut.Key)
	if c == nil || mID == "" || rID == "" || key == "" {
		return EdgeReplicaStatus{}, ErrInvalidMeshConfig
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	mesh := c.ensureMeshLocked(mID)
	rep := c.ensureReplicaLocked(mesh, rID, mut.Region)

	kind := strings.ToLower(strings.TrimSpace(mut.Kind))
	switch kind {
	case "", "set_register":
		if _, err := rep.doc.SetRegisterChecked(key, mut.Value); err != nil {
			return EdgeReplicaStatus{}, err
		}
	case "add_set":
		elem := strings.TrimSpace(mut.Value)
		if elem == "" {
			return EdgeReplicaStatus{}, fmt.Errorf("%w: empty ORSet element", ErrInvalidMeshConfig)
		}
		if _, err := rep.doc.AddSetElementChecked(key, elem); err != nil {
			return EdgeReplicaStatus{}, err
		}
	case "remove_set":
		elem := strings.TrimSpace(mut.Value)
		if elem == "" {
			return EdgeReplicaStatus{}, fmt.Errorf("%w: empty ORSet element", ErrInvalidMeshConfig)
		}
		rep.doc.RemoveSetElement(key, elem)
	case "inc_counter":
		delta := mut.Delta
		if delta == 0 {
			delta = 1
		}
		rep.doc.AddCounter(key, delta)
	default:
		return EdgeReplicaStatus{}, fmt.Errorf("%w: unsupported mutation kind %q", ErrInvalidMeshConfig, mut.Kind)
	}
	rep.lastMutatedAt = time.Now().UTC()
	return snapshotReplicaStatusLocked(rep), nil
}

// ExportDelta exports causal operations from replicaID unseen by peerClock.
func (c *EdgeStateMeshCoordinator) ExportDelta(meshID, replicaID string, peerClock VectorClock) (DeltaBatch, error) {
	mID := strings.TrimSpace(meshID)
	rID := strings.TrimSpace(replicaID)
	if c == nil || mID == "" || rID == "" {
		return DeltaBatch{}, ErrInvalidMeshConfig
	}
	c.mu.RLock()
	mesh, ok := c.meshes[mID]
	if !ok {
		c.mu.RUnlock()
		return DeltaBatch{}, ErrMeshNotFound
	}
	rep, ok := mesh.replicas[rID]
	if !ok {
		c.mu.RUnlock()
		return DeltaBatch{}, ErrReplicaNotFound
	}
	doc := rep.doc
	c.mu.RUnlock()
	return doc.ExportDeltaSince(peerClock), nil
}

// ImportDelta applies an incoming DeltaBatch onto targetReplicaID idempotently and returns its updated status.
func (c *EdgeStateMeshCoordinator) ImportDelta(meshID, targetReplicaID, region string, batch DeltaBatch) (int, EdgeReplicaStatus, error) {
	mID := strings.TrimSpace(meshID)
	rID := strings.TrimSpace(targetReplicaID)
	if c == nil || mID == "" || rID == "" {
		return 0, EdgeReplicaStatus{}, ErrInvalidMeshConfig
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	mesh := c.ensureMeshLocked(mID)
	rep := c.ensureReplicaLocked(mesh, rID, region)
	applied, err := rep.doc.ApplyDeltaChecked(batch)
	if err != nil {
		return 0, EdgeReplicaStatus{}, err
	}
	rep.lastSyncedAt = time.Now().UTC()
	return applied, snapshotReplicaStatusLocked(rep), nil
}

// SyncAntiEntropy runs pairwise delta-state gossip across all non-partitioned replicas in meshID
// and verifies SHA-256 Merkle digest convergence.
func (c *EdgeStateMeshCoordinator) SyncAntiEntropy(meshID string) (EdgeMeshConvergenceReport, error) {
	mID := strings.TrimSpace(meshID)
	if c == nil || mID == "" {
		return EdgeMeshConvergenceReport{}, ErrInvalidMeshConfig
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	mesh, ok := c.meshes[mID]
	if !ok {
		return EdgeMeshConvergenceReport{}, ErrMeshNotFound
	}

	ids := sortedReplicaIDsLocked(mesh)
	var connected []*edgeReplicaNode
	for _, id := range ids {
		rep := mesh.replicas[id]
		if !rep.partitioned {
			connected = append(connected, rep)
		}
	}

	deltasExchanged := 0
	opsApplied := 0
	now := time.Now().UTC()

	for pass := 0; pass < 2; pass++ {
		for i := 0; i < len(connected); i++ {
			for j := 0; j < len(connected); j++ {
				if i == j {
					continue
				}
				src := connected[i]
				dst := connected[j]
				_, dstClock, _, dstDigest := dst.doc.SnapshotSyncMeta()
				_, _, _, srcDigest := src.doc.SnapshotSyncMeta()
				if srcDigest == dstDigest {
					continue
				}
				batch := src.doc.ExportDeltaSince(dstClock)
				if len(batch.Ops) == 0 && batch.StateSnapshot == nil {
					continue
				}
				deltasExchanged++
				applied := dst.doc.ApplyDelta(batch)
				opsApplied += applied
				dst.lastSyncedAt = now
				src.lastSyncedAt = now
			}
		}
	}

	rep := buildConvergenceReportLocked(mesh, now)
	rep.DeltasExchanged = deltasExchanged
	rep.OpsApplied = opsApplied
	return rep, nil
}

// Status returns the current convergence report and per-replica Merkle digests without mutating state.
func (c *EdgeStateMeshCoordinator) Status(meshID string) (EdgeMeshConvergenceReport, error) {
	mID := strings.TrimSpace(meshID)
	if c == nil || mID == "" {
		return EdgeMeshConvergenceReport{}, ErrInvalidMeshConfig
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	mesh, ok := c.meshes[mID]
	if !ok {
		return EdgeMeshConvergenceReport{}, ErrMeshNotFound
	}
	return buildConvergenceReportLocked(mesh, time.Now().UTC()), nil
}

func (c *EdgeStateMeshCoordinator) ensureMeshLocked(meshID string) *edgeMeshSlot {
	mesh, ok := c.meshes[meshID]
	if !ok {
		mesh = &edgeMeshSlot{
			meshID:   meshID,
			replicas: make(map[string]*edgeReplicaNode),
		}
		c.meshes[meshID] = mesh
	}
	return mesh
}

func (c *EdgeStateMeshCoordinator) ensureReplicaLocked(mesh *edgeMeshSlot, replicaID, region string) *edgeReplicaNode {
	rep, ok := mesh.replicas[replicaID]
	if !ok {
		reg := strings.TrimSpace(region)
		if reg == "" {
			reg = "us-east"
		}
		rep = &edgeReplicaNode{
			replicaID: replicaID,
			region:    reg,
			doc:       NewDocumentWithOptions(mesh.meshID, replicaID, DocumentOptions{MaxOpLogEntries: 4096, MaxPayloadBytes: 65536}),
		}
		mesh.replicas[replicaID] = rep
	} else if strings.TrimSpace(region) != "" {
		rep.region = strings.TrimSpace(region)
	}
	return rep
}

func sortedReplicaIDsLocked(mesh *edgeMeshSlot) []string {
	ids := make([]string, 0, len(mesh.replicas))
	for id := range mesh.replicas {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func snapshotReplicaStatusLocked(rep *edgeReplicaNode) EdgeReplicaStatus {
	_, vclock, _, digest := rep.doc.SnapshotSyncMeta()
	snap := rep.doc.SnapshotMap()

	regsOut := make(map[string]string)
	if rawRegs, ok := snap["registers"].(map[string]any); ok {
		for k, v := range rawRegs {
			regsOut[k] = fmt.Sprint(v)
		}
	}
	setsOut := make(map[string][]string)
	activeItems := 0
	if rawSets, ok := snap["sets"].(map[string][]string); ok {
		for k, elems := range rawSets {
			cp := append([]string(nil), elems...)
			setsOut[k] = cp
			activeItems += len(cp)
		}
	}
	countersOut := make(map[string]int64)
	if rawCounters, ok := snap["counters"].(map[string]int64); ok {
		for k, v := range rawCounters {
			countersOut[k] = v
		}
	}
	opCount := 0
	for _, seq := range vclock {
		opCount += int(seq)
	}

	return EdgeReplicaStatus{
		ReplicaID:      rep.replicaID,
		Region:         rep.region,
		Partitioned:    rep.partitioned,
		MerkleDigest:   digest,
		VectorClock:    vclock,
		OpCount:        opCount,
		RegisterCount:  len(regsOut),
		ActiveSetItems: activeItems,
		Registers:      regsOut,
		Sets:           setsOut,
		Counters:       countersOut,
		LastMutatedAt:  rep.lastMutatedAt,
		LastSyncedAt:   rep.lastSyncedAt,
	}
}

func buildConvergenceReportLocked(mesh *edgeMeshSlot, now time.Time) EdgeMeshConvergenceReport {
	ids := sortedReplicaIDsLocked(mesh)
	replicas := make([]EdgeReplicaStatus, 0, len(ids))
	allDigests := make(map[string]int)
	connectedDigests := make(map[string]int)
	partitionedCount := 0

	for _, id := range ids {
		st := snapshotReplicaStatusLocked(mesh.replicas[id])
		replicas = append(replicas, st)
		allDigests[st.MerkleDigest]++
		if st.Partitioned {
			partitionedCount++
		} else {
			connectedDigests[st.MerkleDigest]++
		}
	}

	consensusDigest := ""
	bestCount := 0
	for d, cnt := range allDigests {
		if cnt > bestCount || (cnt == bestCount && (consensusDigest == "" || d < consensusDigest)) {
			bestCount = cnt
			consensusDigest = d
		}
	}

	return EdgeMeshConvergenceReport{
		MeshID:           mesh.meshID,
		Converged:        len(replicas) > 0 && len(allDigests) == 1,
		ConnectedSynced:  len(connectedDigests) <= 1,
		ReplicaCount:     len(replicas),
		PartitionedCount: partitionedCount,
		UniqueDigests:    len(allDigests),
		ConsensusDigest:  consensusDigest,
		Replicas:         replicas,
		EvaluatedAt:      now,
	}
}
