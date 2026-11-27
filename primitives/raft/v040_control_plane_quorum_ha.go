package raft

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// QuorumPeerSummary describes the live consensus role, log replication progress, and connectivity of a Raft voter.
type QuorumPeerSummary struct {
	NodeID        string `json:"node_id"`
	Region        string `json:"region,omitempty"`
	Role          Role   `json:"role"`
	Term          uint64 `json:"term"`
	LeaderID      string `json:"leader_id"`
	VotedFor      string `json:"voted_for,omitempty"`
	CommitIndex   uint64 `json:"commit_index"`
	LastApplied   uint64 `json:"last_applied"`
	LastLogIndex  uint64 `json:"last_log_index"`
	SnapshotIndex uint64 `json:"snapshot_index"`
	HasValidLease bool   `json:"has_valid_lease"`
	Isolated      bool   `json:"isolated"`
	Healthy       bool   `json:"healthy"`
}

// QuorumClusterSummary reports the authoritative consensus, quorum health, and fencing state of a Raft cluster.
type QuorumClusterSummary struct {
	ClusterID          string              `json:"cluster_id"`
	LeaderID           string              `json:"leader_id"`
	Term               uint64              `json:"term"`
	QuorumSize         int                 `json:"quorum_size"`
	HealthyVoters      int                 `json:"healthy_voters"`
	QuorumHealthy      bool                `json:"quorum_healthy"`
	CommitIndex        uint64              `json:"commit_index"`
	LastApplied        uint64              `json:"last_applied"`
	SnapshotIndex      uint64              `json:"snapshot_index"`
	MaxFencingToken    uint64              `json:"max_fencing_token"`
	LinearizableReadOK bool                `json:"linearizable_read_ok"`
	Peers              []QuorumPeerSummary `json:"peers"`
	EvaluatedAt        time.Time           `json:"evaluated_at"`
}

// ControlPlaneQuorumCoordinator manages a multi-node Raft HA consensus group with PreVote,
// leader leases, WAL/snapshot persistence, split-brain partition isolation, and monotonic fencing tokens.
type ControlPlaneQuorumCoordinator struct {
	mu          sync.Mutex
	clusterID   string
	cluster     *Cluster
	peerRegions map[string]string
	isolated    map[string]bool
	opSeq       uint64
}

// OpenControlPlaneQuorumCoordinator opens or bootstraps a multi-node Raft consensus group (3, 5, or N voters).
func OpenControlPlaneQuorumCoordinator(
	clusterID string,
	rootDir string,
	nodeIDs []string,
	peerRegions map[string]string,
) (*ControlPlaneQuorumCoordinator, error) {
	cleanIDs := normalizeNodeList(nodeIDs)
	if len(cleanIDs) == 0 {
		cleanIDs = []string{"cp-raft-1", "cp-raft-2", "cp-raft-3"}
	}
	baseCfg := Config{
		PreVote:           true,
		LeaseReadEnabled:  true,
		LeaseDuration:     3 * time.Second,
		SnapshotThreshold: 128,
	}

	var (
		cl  *Cluster
		err error
	)
	if strings.TrimSpace(rootDir) != "" {
		cl, err = OpenDurableCluster(rootDir, cleanIDs, baseCfg)
		if err != nil {
			return nil, err
		}
	} else {
		cl = NewCluster(cleanIDs, baseCfg)
	}

	regionsCopy := make(map[string]string, len(peerRegions))
	for k, v := range peerRegions {
		regionsCopy[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}

	coord := &ControlPlaneQuorumCoordinator{
		clusterID:   strings.TrimSpace(clusterID),
		cluster:     cl,
		peerRegions: regionsCopy,
		isolated:    make(map[string]bool),
	}
	if coord.clusterID == "" {
		coord.clusterID = "raft_cp_default"
	}

	if cl.Leader() == nil {
		first := cl.Nodes[cleanIDs[0]]
		if first != nil {
			_ = first.Campaign(context.Background())
			_, _ = first.BroadcastAppendEntries(context.Background())
		}
	}
	return coord, nil
}

// Close shuts down all Raft nodes and releases durable WAL locks.
func (c *ControlPlaneQuorumCoordinator) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cluster.Close()
}

// ElectOrTransferLeader campaigns targetNodeID to become the active Raft leader in a higher term
// and replicates heartbeats so any prior leader immediately steps down to follower.
func (c *ControlPlaneQuorumCoordinator) ElectOrTransferLeader(ctx context.Context, targetNodeID string) (QuorumClusterSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	target := strings.TrimSpace(targetNodeID)
	if target == "" {
		for _, id := range c.cluster.NodeOrder {
			if !c.isolated[id] {
				target = id
				break
			}
		}
	}
	node, ok := c.cluster.Nodes[target]
	if !ok || node == nil {
		return c.summaryLocked(ctx), fmt.Errorf("raft: unknown peer %q", targetNodeID)
	}
	if c.isolated[target] {
		return c.summaryLocked(ctx), fmt.Errorf("%w: target peer %q is currently isolated", ErrQuorumUnreachable, target)
	}
	if err := node.Campaign(ctx); err != nil {
		return c.summaryLocked(ctx), err
	}
	if st := node.Status(); st.Role != RoleLeader {
		return c.summaryLocked(ctx), ErrQuorumUnreachable
	}
	_, _ = node.BroadcastAppendEntries(ctx)
	return c.summaryLocked(ctx), nil
}

// SetPeerIsolation simulates or heals a network partition on nodeID. When isolating the current leader
// while a majority remains connected, a healthy remaining voter automatically campaigns for failover.
func (c *ControlPlaneQuorumCoordinator) SetPeerIsolation(ctx context.Context, nodeID string, isolated bool, autoFailover bool) (QuorumClusterSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	clean := strings.TrimSpace(nodeID)
	if _, ok := c.cluster.Nodes[clean]; !ok {
		return c.summaryLocked(ctx), fmt.Errorf("raft: unknown peer %q", clean)
	}
	if isolated {
		c.cluster.Transport.Isolate(clean)
		c.isolated[clean] = true
		if autoFailover {
			curLeader := c.activeReachableLeaderLocked()
			if curLeader == nil {
				for _, id := range c.cluster.NodeOrder {
					if !c.isolated[id] {
						if cand := c.cluster.Nodes[id]; cand != nil {
							if err := cand.Campaign(ctx); err == nil && cand.Status().Role == RoleLeader {
								_, _ = cand.BroadcastAppendEntries(ctx)
								break
							}
						}
					}
				}
			}
		}
	} else {
		c.cluster.Transport.Reconnect(clean)
		delete(c.isolated, clean)
		if leader := c.activeReachableLeaderLocked(); leader != nil {
			_, _ = leader.BroadcastAppendEntries(ctx)
		}
	}
	return c.summaryLocked(ctx), nil
}

// ProposeFencedOperation replicates a linearizable control-plane state entry and issues a strictly monotonic
// Raft fencing token on resource. Fails closed with ErrQuorumUnreachable if majority quorum is lost.
func (c *ControlPlaneQuorumCoordinator) ProposeFencedOperation(
	ctx context.Context,
	resource string,
	summary string,
) (uint64, uint64, QuorumClusterSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	leader := c.activeReachableLeaderLocked()
	if leader == nil {
		return 0, 0, c.summaryLocked(ctx), ErrQuorumUnreachable
	}
	resKey := strings.TrimSpace(resource)
	if resKey == "" {
		resKey = "control_plane:mutator"
	}
	c.opSeq++
	owner := fmt.Sprintf("%s:op-%d", leader.Status().NodeID, c.opSeq)

	// Release any previous lock owner on resKey if held so the next AcquireLock mints a strictly higher fencing token.
	if existing, ok := leader.DefaultStateMachine().GetLock(resKey); ok && existing != nil {
		_ = leader.ReleaseLock(ctx, resKey, existing.Owner, existing.FencingToken)
	}
	lock, err := leader.AcquireLock(ctx, resKey, owner, 30*time.Second, map[string]string{
		"summary": summary,
	})
	if err != nil {
		return 0, 0, c.summaryLocked(ctx), err
	}
	payload, _ := json.Marshal(map[string]any{
		"resource":      resKey,
		"summary":       summary,
		"fencing_token": lock.FencingToken,
		"leader_id":     leader.Status().NodeID,
	})
	applyRes, err := leader.ProposeKV(ctx, "cp:last_op:"+resKey, payload)
	if err != nil {
		return 0, 0, c.summaryLocked(ctx), err
	}
	_, _ = leader.BroadcastAppendEntries(ctx)
	return lock.FencingToken, applyRes.Index, c.summaryLocked(ctx), nil
}

// CompactSnapshot compacts committed Raft log entries on the active leader into a Snapshot and replicates to followers.
func (c *ControlPlaneQuorumCoordinator) CompactSnapshot(ctx context.Context) (QuorumClusterSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	leader := c.activeReachableLeaderLocked()
	if leader == nil {
		return c.summaryLocked(ctx), ErrQuorumUnreachable
	}
	if _, err := leader.TakeSnapshot(0); err != nil && !errors.Is(err, ErrSnapshotNotNeeded) {
		// Ignore benign empty-log snapshot attempts while propagating real storage errors
		if st := leader.Status(); st.LastApplied == 0 {
			return c.summaryLocked(ctx), nil
		}
		return c.summaryLocked(ctx), err
	}
	_, _ = leader.BroadcastAppendEntries(ctx)
	return c.summaryLocked(ctx), nil
}

// Summary returns an atomic QuorumClusterSummary across all configured Raft voters.
func (c *ControlPlaneQuorumCoordinator) Summary(ctx context.Context) QuorumClusterSummary {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.summaryLocked(ctx)
}

func (c *ControlPlaneQuorumCoordinator) activeReachableLeaderLocked() *Node {
	var best *Node
	var bestTerm uint64
	for _, id := range c.cluster.NodeOrder {
		if c.isolated[id] {
			continue
		}
		n := c.cluster.Nodes[id]
		if n == nil {
			continue
		}
		st := n.Status()
		if st.Role == RoleLeader && st.Term >= bestTerm {
			best = n
			bestTerm = st.Term
		}
	}
	return best
}

var ErrSnapshotNotNeeded = errors.New("raft: snapshot not needed")

func (c *ControlPlaneQuorumCoordinator) summaryLocked(ctx context.Context) QuorumClusterSummary {
	total := len(c.cluster.NodeOrder)
	quorumSize := (total / 2) + 1
	peers := make([]QuorumPeerSummary, 0, total)

	var (
		healthyVoters int
		bestTerm      uint64
		leaderID      string
		commitIdx     uint64
		lastApplied   uint64
		snapIdx       uint64
		maxFence      uint64
		linReadOK     bool
	)

	leader := c.activeReachableLeaderLocked()
	if leader != nil {
		lst := leader.Status()
		leaderID = lst.NodeID
		bestTerm = lst.Term
		commitIdx = lst.CommitIndex
		lastApplied = lst.LastApplied
		snapIdx = lst.SnapshotIndex
		if _, _, _, rErr := leader.LinearizableGet(ctx, "cp:probe"); rErr == nil {
			linReadOK = true
		}
		sm := leader.DefaultStateMachine()
		sm.mu.RLock()
		for _, tok := range sm.MaxFencingTokens {
			if tok > maxFence {
				maxFence = tok
			}
		}
		sm.mu.RUnlock()
	}

	ids := append([]string(nil), c.cluster.NodeOrder...)
	sort.Strings(ids)
	for _, id := range ids {
		n := c.cluster.Nodes[id]
		if n == nil {
			continue
		}
		st := n.Status()
		iso := c.isolated[id]
		healthy := !iso && st.StorageError == ""
		if healthy {
			healthyVoters++
		}
		if st.Term > bestTerm && !iso {
			bestTerm = st.Term
		}
		if st.CommitIndex > commitIdx && !iso {
			commitIdx = st.CommitIndex
		}
		if st.LastApplied > lastApplied && !iso {
			lastApplied = st.LastApplied
		}
		if st.SnapshotIndex > snapIdx && !iso {
			snapIdx = st.SnapshotIndex
		}
		peers = append(peers, QuorumPeerSummary{
			NodeID:        id,
			Region:        c.peerRegions[id],
			Role:          st.Role,
			Term:          st.Term,
			LeaderID:      st.LeaderID,
			VotedFor:      st.VotedFor,
			CommitIndex:   st.CommitIndex,
			LastApplied:   st.LastApplied,
			LastLogIndex:  st.LastLogIndex,
			SnapshotIndex: st.SnapshotIndex,
			HasValidLease: st.HasValidLease,
			Isolated:      iso,
			Healthy:       healthy,
		})
	}

	quorumOK := healthyVoters >= quorumSize && leaderID != "" && linReadOK
	return QuorumClusterSummary{
		ClusterID:          c.clusterID,
		LeaderID:           leaderID,
		Term:               bestTerm,
		QuorumSize:         quorumSize,
		HealthyVoters:      healthyVoters,
		QuorumHealthy:      quorumOK,
		CommitIndex:        commitIdx,
		LastApplied:        lastApplied,
		SnapshotIndex:      snapIdx,
		MaxFencingToken:    maxFence,
		LinearizableReadOK: linReadOK,
		Peers:              peers,
		EvaluatedAt:        time.Now().UTC(),
	}
}
