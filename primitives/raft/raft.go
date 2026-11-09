package raft

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNotLeader indicates a write or linearizable read was attempted on a non-leader node.
	ErrNotLeader = errors.New("raft: node is not leader")
	// ErrQuorumUnreachable indicates a majority of peers could not confirm leadership or commit an entry.
	ErrQuorumUnreachable = errors.New("raft: majority quorum unreachable")
	// ErrLockHeld indicates a distributed lock is currently held by another owner with an active lease.
	ErrLockHeld = errors.New("raft: distributed lock held by another owner")
	// ErrStaleFencingToken indicates a caller presented a fencing token older than the latest lock token.
	ErrStaleFencingToken = errors.New("raft: stale fencing token")
	// ErrNodeClosed indicates the Raft node has been stopped.
	ErrNodeClosed = errors.New("raft: node is closed")
)

// Role represents the Raft state of a node.
type Role string

const (
	RoleFollower     Role = "follower"
	RolePreCandidate Role = "pre_candidate"
	RoleCandidate    Role = "candidate"
	RoleLeader       Role = "leader"
)

// LogEntryType classifies entries in the Raft replicated log.
type LogEntryType string

const (
	EntryNoop         LogEntryType = "noop"
	EntryCommand      LogEntryType = "command"
	EntryLock         LogEntryType = "lock"
	EntryConfigChange LogEntryType = "config_change"
)

// LogEntry is a single entry in the replicated Raft log.
type LogEntry struct {
	Index             uint64       `json:"index"`
	Term              uint64       `json:"term"`
	Type              LogEntryType `json:"type"`
	Key               string       `json:"key,omitempty"`
	Command           []byte       `json:"command,omitempty"`
	TimestampUnixNano int64        `json:"timestamp_unix_nano"`
}

// HardState captures the durable Raft metadata that must survive restarts.
type HardState struct {
	Term        uint64 `json:"term"`
	VotedFor    string `json:"voted_for"`
	CommitIndex uint64 `json:"commit_index"`
}

// SnapshotMetadata describes a compacted point-in-time state machine snapshot.
type SnapshotMetadata struct {
	LastIncludedIndex uint64   `json:"last_included_index"`
	LastIncludedTerm  uint64   `json:"last_included_term"`
	Peers             []string `json:"peers"`
	CreatedAtUnixNano int64    `json:"created_at_unix_nano"`
}

// Snapshot holds a compacted state machine image and its Raft log boundary metadata.
type Snapshot struct {
	Metadata SnapshotMetadata `json:"metadata"`
	Data     []byte           `json:"data"`
}

// RequestVoteRequest is the RPC payload for Raft RequestVote and PreVote phases.
type RequestVoteRequest struct {
	Term         uint64 `json:"term"`
	CandidateID  string `json:"candidate_id"`
	LastLogIndex uint64 `json:"last_log_index"`
	LastLogTerm  uint64 `json:"last_log_term"`
	PreVote      bool   `json:"pre_vote,omitempty"`
}

// RequestVoteResponse is the RPC response for RequestVote and PreVote.
type RequestVoteResponse struct {
	Term        uint64 `json:"term"`
	VoteGranted bool   `json:"vote_granted"`
	PreVote     bool   `json:"pre_vote,omitempty"`
	From        string `json:"from"`
}

// AppendEntriesRequest is the RPC payload for Raft log replication and leader heartbeats.
type AppendEntriesRequest struct {
	Term              uint64     `json:"term"`
	LeaderID          string     `json:"leader_id"`
	PrevLogIndex      uint64     `json:"prev_log_index"`
	PrevLogTerm       uint64     `json:"prev_log_term"`
	Entries           []LogEntry `json:"entries,omitempty"`
	LeaderCommit      uint64     `json:"leader_commit"`
	ReadIndexSeq      uint64     `json:"read_index_seq,omitempty"`
	LeaseDurationNano int64      `json:"lease_duration_nano,omitempty"`
	SentAtUnixNano    int64      `json:"sent_at_unix_nano"`
}

// AppendEntriesResponse is the RPC response for AppendEntries.
type AppendEntriesResponse struct {
	Term          uint64 `json:"term"`
	Success       bool   `json:"success"`
	MatchIndex    uint64 `json:"match_index"`
	ConflictIndex uint64 `json:"conflict_index,omitempty"`
	ConflictTerm  uint64 `json:"conflict_term,omitempty"`
	ReadIndexSeq  uint64 `json:"read_index_seq,omitempty"`
	From          string `json:"from"`
}

// InstallSnapshotRequest transfers a compacted state machine snapshot to a lagging follower.
type InstallSnapshotRequest struct {
	Term              uint64   `json:"term"`
	LeaderID          string   `json:"leader_id"`
	LastIncludedIndex uint64   `json:"last_included_index"`
	LastIncludedTerm  uint64   `json:"last_included_term"`
	Peers             []string `json:"peers,omitempty"`
	Data              []byte   `json:"data"`
}

// InstallSnapshotResponse acknowledges snapshot installation on a follower.
type InstallSnapshotResponse struct {
	Term       uint64 `json:"term"`
	Success    bool   `json:"success"`
	MatchIndex uint64 `json:"match_index"`
	From       string `json:"from"`
}

// DistributedLock represents a Raft-replicated lease lock with a monotonic fencing token.
type DistributedLock struct {
	Resource          string            `json:"resource"`
	Owner             string            `json:"owner"`
	FencingToken      uint64            `json:"fencing_token"`
	AcquiredTerm      uint64            `json:"acquired_term"`
	AcquiredAtUnix    int64             `json:"acquired_at_unix_nano"`
	ExpiresAtUnixNano int64             `json:"expires_at_unix_nano"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// WorkflowReplicaState tracks replicated workflow execution state in the Raft state machine.
type WorkflowReplicaState struct {
	WorkflowID        string            `json:"workflow_id"`
	WorkflowType      string            `json:"workflow_type"`
	Status            string            `json:"status"`
	LastEventID       uint64            `json:"last_event_id"`
	FencingToken      uint64            `json:"fencing_token"`
	UpdatedAtUnixNano int64             `json:"updated_at_unix_nano"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// CommandOp is the canonical JSON command payload applied to the built-in Raft state machine.
type CommandOp struct {
	Op             string            `json:"op"` // "kv_put", "kv_delete", "kv_cas", "lock_acquire", "lock_renew", "lock_release", "workflow_transition"
	Key            string            `json:"key,omitempty"`
	Value          []byte            `json:"value,omitempty"`
	Expected       []byte            `json:"expected,omitempty"`
	Resource       string            `json:"resource,omitempty"`
	Owner          string            `json:"owner,omitempty"`
	FencingToken   uint64            `json:"fencing_token,omitempty"`
	TTLNano        int64             `json:"ttl_nano,omitempty"`
	WorkflowID     string            `json:"workflow_id,omitempty"`
	WorkflowType   string            `json:"workflow_type,omitempty"`
	WorkflowStatus string            `json:"workflow_status,omitempty"`
	LastEventID    uint64            `json:"last_event_id,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// ApplyResult reports the deterministic outcome of applying a committed LogEntry to the StateMachine.
type ApplyResult struct {
	Index      uint64                `json:"index"`
	Term       uint64                `json:"term"`
	Op         string                `json:"op"`
	Key        string                `json:"key,omitempty"`
	Value      []byte                `json:"value,omitempty"`
	Applied    bool                  `json:"applied"`
	CASMatched bool                  `json:"cas_matched,omitempty"`
	Lock       *DistributedLock      `json:"lock,omitempty"`
	Workflow   *WorkflowReplicaState `json:"workflow,omitempty"`
	Error      string                `json:"error,omitempty"`
}

// StateMachine is the deterministic state machine driven by committed Raft log entries.
type StateMachine interface {
	Apply(entry LogEntry) ApplyResult
	Snapshot() ([]byte, error)
	Restore(data []byte) error
}

// ReplicatedStateMachine is the default built-in StateMachine supporting KV, CAS, fenced distributed locks,
// and replicated workflow execution state.
type ReplicatedStateMachine struct {
	mu               sync.RWMutex
	KV               map[string][]byte                `json:"kv"`
	Locks            map[string]*DistributedLock      `json:"locks"`
	MaxFencingTokens map[string]uint64                `json:"max_fencing_tokens"`
	Workflows        map[string]*WorkflowReplicaState `json:"workflows"`
}

// NewReplicatedStateMachine creates an initialized ReplicatedStateMachine.
func NewReplicatedStateMachine() *ReplicatedStateMachine {
	return &ReplicatedStateMachine{
		KV:               make(map[string][]byte),
		Locks:            make(map[string]*DistributedLock),
		MaxFencingTokens: make(map[string]uint64),
		Workflows:        make(map[string]*WorkflowReplicaState),
	}
}

// Apply deterministically applies a committed LogEntry to the state machine.
func (sm *ReplicatedStateMachine) Apply(entry LogEntry) ApplyResult {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	res := ApplyResult{
		Index:   entry.Index,
		Term:    entry.Term,
		Applied: true,
	}
	if entry.Type == EntryNoop || len(entry.Command) == 0 {
		res.Op = "noop"
		return res
	}

	var cmd CommandOp
	if err := json.Unmarshal(entry.Command, &cmd); err != nil {
		// Treat raw command bytes on EntryCommand with Key as raw KV put
		if entry.Key != "" {
			cp := append([]byte(nil), entry.Command...)
			sm.KV[entry.Key] = cp
			res.Op = "kv_put"
			res.Key = entry.Key
			res.Value = cp
			return res
		}
		res.Applied = false
		res.Error = err.Error()
		return res
	}

	res.Op = cmd.Op
	res.Key = cmd.Key
	nowNano := entry.TimestampUnixNano
	if nowNano <= 0 {
		nowNano = time.Now().UnixNano()
	}

	switch cmd.Op {
	case "kv_put", "cluster_put":
		cp := append([]byte(nil), cmd.Value...)
		sm.KV[cmd.Key] = cp
		res.Value = cp

	case "kv_delete":
		delete(sm.KV, cmd.Key)

	case "kv_cas":
		cur := sm.KV[cmd.Key]
		if bytes.Equal(cur, cmd.Expected) {
			cp := append([]byte(nil), cmd.Value...)
			sm.KV[cmd.Key] = cp
			res.CASMatched = true
			res.Value = cp
		} else {
			res.CASMatched = false
			res.Value = append([]byte(nil), cur...)
		}

	case "lock_acquire":
		resource := strings.TrimSpace(cmd.Resource)
		if resource == "" {
			resource = strings.TrimSpace(cmd.Key)
		}
		existing := sm.Locks[resource]
		if existing != nil && existing.Owner != cmd.Owner && existing.ExpiresAtUnixNano > nowNano {
			res.Applied = false
			res.Error = ErrLockHeld.Error()
			cpLock := *existing
			res.Lock = &cpLock
			return res
		}
		ttl := cmd.TTLNano
		if ttl <= 0 {
			ttl = int64(30 * time.Second)
		}
		fencing := entry.Index
		if prevMax := sm.MaxFencingTokens[resource]; fencing <= prevMax {
			fencing = prevMax + 1
		}
		sm.MaxFencingTokens[resource] = fencing
		lock := &DistributedLock{
			Resource:          resource,
			Owner:             cmd.Owner,
			FencingToken:      fencing,
			AcquiredTerm:      entry.Term,
			AcquiredAtUnix:    nowNano,
			ExpiresAtUnixNano: nowNano + ttl,
			Metadata:          cloneStringMap(cmd.Metadata),
		}
		sm.Locks[resource] = lock
		cpLock := *lock
		res.Lock = &cpLock

	case "lock_renew":
		resource := strings.TrimSpace(cmd.Resource)
		if resource == "" {
			resource = strings.TrimSpace(cmd.Key)
		}
		existing := sm.Locks[resource]
		if existing == nil || existing.Owner != cmd.Owner {
			res.Applied = false
			res.Error = ErrLockHeld.Error()
			return res
		}
		if cmd.FencingToken > 0 && cmd.FencingToken < existing.FencingToken {
			res.Applied = false
			res.Error = ErrStaleFencingToken.Error()
			return res
		}
		ttl := cmd.TTLNano
		if ttl <= 0 {
			ttl = int64(30 * time.Second)
		}
		existing.ExpiresAtUnixNano = nowNano + ttl
		cpLock := *existing
		res.Lock = &cpLock

	case "lock_release":
		resource := strings.TrimSpace(cmd.Resource)
		if resource == "" {
			resource = strings.TrimSpace(cmd.Key)
		}
		existing := sm.Locks[resource]
		if existing == nil || existing.Owner != cmd.Owner {
			res.Applied = false
			res.Error = ErrLockHeld.Error()
			return res
		}
		if cmd.FencingToken > 0 && cmd.FencingToken < existing.FencingToken {
			res.Applied = false
			res.Error = ErrStaleFencingToken.Error()
			return res
		}
		delete(sm.Locks, resource)

	case "workflow_transition":
		wfID := strings.TrimSpace(cmd.WorkflowID)
		if wfID == "" {
			wfID = strings.TrimSpace(cmd.Key)
		}
		st := &WorkflowReplicaState{
			WorkflowID:        wfID,
			WorkflowType:      cmd.WorkflowType,
			Status:            cmd.WorkflowStatus,
			LastEventID:       cmd.LastEventID,
			FencingToken:      entry.Index,
			UpdatedAtUnixNano: nowNano,
			Metadata:          cloneStringMap(cmd.Metadata),
		}
		sm.Workflows[wfID] = st
		cpWf := *st
		res.Workflow = &cpWf
	}

	return res
}

// GetKV reads a key from the state machine.
func (sm *ReplicatedStateMachine) GetKV(key string) ([]byte, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	v, ok := sm.KV[key]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), v...), true
}

// GetLock returns a copy of the current lock for resource.
func (sm *ReplicatedStateMachine) GetLock(resource string) (*DistributedLock, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	l, ok := sm.Locks[resource]
	if !ok || l == nil {
		return nil, false
	}
	cp := *l
	cp.Metadata = cloneStringMap(l.Metadata)
	return &cp, true
}

// ValidateFencingToken verifies that token is at least as recent as the highest fencing token issued for resource.
func (sm *ReplicatedStateMachine) ValidateFencingToken(resource string, token uint64) error {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	maxTok := sm.MaxFencingTokens[resource]
	if token < maxTok {
		return fmt.Errorf("%w: token %d < current %d for %s", ErrStaleFencingToken, token, maxTok, resource)
	}
	return nil
}

// GetWorkflow returns the replicated state of a workflow execution.
func (sm *ReplicatedStateMachine) GetWorkflow(workflowID string) (*WorkflowReplicaState, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	w, ok := sm.Workflows[workflowID]
	if !ok || w == nil {
		return nil, false
	}
	cp := *w
	cp.Metadata = cloneStringMap(w.Metadata)
	return &cp, true
}

// Snapshot serializes the state machine into JSON bytes.
func (sm *ReplicatedStateMachine) Snapshot() ([]byte, error) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	type snapPayload struct {
		KV               map[string][]byte                `json:"kv"`
		Locks            map[string]*DistributedLock      `json:"locks"`
		MaxFencingTokens map[string]uint64                `json:"max_fencing_tokens"`
		Workflows        map[string]*WorkflowReplicaState `json:"workflows"`
	}
	return json.Marshal(snapPayload{
		KV:               sm.KV,
		Locks:            sm.Locks,
		MaxFencingTokens: sm.MaxFencingTokens,
		Workflows:        sm.Workflows,
	})
}

// Restore replaces the state machine contents from a serialized snapshot.
func (sm *ReplicatedStateMachine) Restore(data []byte) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if len(data) == 0 {
		sm.KV = make(map[string][]byte)
		sm.Locks = make(map[string]*DistributedLock)
		sm.MaxFencingTokens = make(map[string]uint64)
		sm.Workflows = make(map[string]*WorkflowReplicaState)
		return nil
	}
	var payload struct {
		KV               map[string][]byte                `json:"kv"`
		Locks            map[string]*DistributedLock      `json:"locks"`
		MaxFencingTokens map[string]uint64                `json:"max_fencing_tokens"`
		Workflows        map[string]*WorkflowReplicaState `json:"workflows"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return err
	}
	if payload.KV == nil {
		payload.KV = make(map[string][]byte)
	}
	if payload.Locks == nil {
		payload.Locks = make(map[string]*DistributedLock)
	}
	if payload.MaxFencingTokens == nil {
		payload.MaxFencingTokens = make(map[string]uint64)
	}
	if payload.Workflows == nil {
		payload.Workflows = make(map[string]*WorkflowReplicaState)
	}
	sm.KV = payload.KV
	sm.Locks = payload.Locks
	sm.MaxFencingTokens = payload.MaxFencingTokens
	sm.Workflows = payload.Workflows
	return nil
}

// Transport abstracts RPC communication between Raft nodes.
type Transport interface {
	SendRequestVote(ctx context.Context, target string, req RequestVoteRequest) (RequestVoteResponse, error)
	SendAppendEntries(ctx context.Context, target string, req AppendEntriesRequest) (AppendEntriesResponse, error)
	SendInstallSnapshot(ctx context.Context, target string, req InstallSnapshotRequest) (InstallSnapshotResponse, error)
}

// Config configures a Raft Node.
type Config struct {
	NodeID                 string
	Peers                  []string
	ElectionTick           int
	HeartbeatTick          int
	PreVote                bool
	LeaseReadEnabled       bool
	LeaseDuration          time.Duration
	SnapshotThreshold      int
	TrailingLogsOnSnapshot int
	StateMachine           StateMachine
	Transport              Transport
	OnStateChange          func(nodeID string, role Role, term uint64, leaderID string)
	OnCommit               func(nodeID string, entry LogEntry, result ApplyResult)
}

func (c Config) withDefaults() Config {
	if strings.TrimSpace(c.NodeID) == "" {
		c.NodeID = "node-1"
	}
	if c.ElectionTick <= 0 {
		c.ElectionTick = 10
	}
	if c.HeartbeatTick <= 0 {
		c.HeartbeatTick = 3
	}
	if c.LeaseDuration <= 0 {
		c.LeaseDuration = 2 * time.Second
	}
	if c.SnapshotThreshold <= 0 {
		c.SnapshotThreshold = 256
	}
	if c.TrailingLogsOnSnapshot < 0 {
		c.TrailingLogsOnSnapshot = 16
	}
	return c
}

// NodeStatus summarizes the live state of a Raft Node.
type NodeStatus struct {
	NodeID            string   `json:"node_id"`
	Role              Role     `json:"role"`
	Term              uint64   `json:"term"`
	LeaderID          string   `json:"leader_id"`
	VotedFor          string   `json:"voted_for"`
	CommitIndex       uint64   `json:"commit_index"`
	LastApplied       uint64   `json:"last_applied"`
	LastLogIndex      uint64   `json:"last_log_index"`
	LastLogTerm       uint64   `json:"last_log_term"`
	SnapshotIndex     uint64   `json:"snapshot_index"`
	SnapshotTerm      uint64   `json:"snapshot_term"`
	LogLength         int      `json:"log_length"`
	Peers             []string `json:"peers"`
	HasValidLease     bool     `json:"has_valid_lease"`
	LeaseExpiresUnix  int64    `json:"lease_expires_unix_nano,omitempty"`
}

// Node is a concurrency-safe Raft consensus state machine and log replicator.
type Node struct {
	mu                sync.Mutex
	closed            bool
	cfg               Config
	role              Role
	term              uint64
	votedFor          string
	leaderID          string
	peers             []string
	log               []LogEntry // entries after snapshot.Metadata.LastIncludedIndex
	snapshot          Snapshot
	commitIndex       uint64
	lastApplied       uint64
	nextIndex         map[string]uint64
	matchIndex        map[string]uint64
	peerLeaseAckUnix  map[string]int64
	leaseUntilUnix    int64
	electionElapsed   int
	heartbeatElapsed  int
	readIndexSeq      uint64
	sm                StateMachine
	defaultSM         *ReplicatedStateMachine
	applyHistory      map[uint64]ApplyResult
}

// NewNode constructs a Raft Node.
func NewNode(cfg Config) *Node {
	cfg = cfg.withDefaults()
	defaultSM := NewReplicatedStateMachine()
	sm := cfg.StateMachine
	if sm == nil {
		sm = defaultSM
	} else if rsm, ok := sm.(*ReplicatedStateMachine); ok {
		defaultSM = rsm
	}
	peerSet := make(map[string]struct{}, len(cfg.Peers)+1)
	peerSet[cfg.NodeID] = struct{}{}
	for _, p := range cfg.Peers {
		p = strings.TrimSpace(p)
		if p != "" {
			peerSet[p] = struct{}{}
		}
	}
	peers := make([]string, 0, len(peerSet))
	for p := range peerSet {
		peers = append(peers, p)
	}
	sort.Strings(peers)

	return &Node{
		cfg:              cfg,
		role:             RoleFollower,
		peers:            peers,
		nextIndex:        make(map[string]uint64),
		matchIndex:       make(map[string]uint64),
		peerLeaseAckUnix: make(map[string]int64),
		sm:               sm,
		defaultSM:        defaultSM,
		applyHistory:     make(map[uint64]ApplyResult),
	}
}

// DefaultStateMachine returns the built-in ReplicatedStateMachine if configured.
func (n *Node) DefaultStateMachine() *ReplicatedStateMachine {
	return n.defaultSM
}

// SetTransport attaches or replaces the RPC Transport on the Node.
func (n *Node) SetTransport(tr Transport) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cfg.Transport = tr
}

// Status returns an atomic snapshot of the Node's Raft consensus state.
func (n *Node) Status() NodeStatus {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	return NodeStatus{
		NodeID:           n.cfg.NodeID,
		Role:             n.role,
		Term:             n.term,
		LeaderID:         n.leaderID,
		VotedFor:         n.votedFor,
		CommitIndex:      n.commitIndex,
		LastApplied:      n.lastApplied,
		LastLogIndex:     n.lastLogIndexLocked(),
		LastLogTerm:      n.lastLogTermLocked(),
		SnapshotIndex:    n.snapshot.Metadata.LastIncludedIndex,
		SnapshotTerm:     n.snapshot.Metadata.LastIncludedTerm,
		LogLength:        len(n.log),
		Peers:            append([]string(nil), n.peers...),
		HasValidLease:    n.hasValidLeaseLocked(now),
		LeaseExpiresUnix: n.leaseUntilUnix,
	}
}

func (n *Node) quorumSizeLocked() int {
	return (len(n.peers) / 2) + 1
}

func (n *Node) lastLogIndexLocked() uint64 {
	if len(n.log) > 0 {
		return n.log[len(n.log)-1].Index
	}
	return n.snapshot.Metadata.LastIncludedIndex
}

func (n *Node) lastLogTermLocked() uint64 {
	if len(n.log) > 0 {
		return n.log[len(n.log)-1].Term
	}
	return n.snapshot.Metadata.LastIncludedTerm
}

func (n *Node) termAtLocked(index uint64) (uint64, bool) {
	if index == 0 {
		return 0, true
	}
	snapIdx := n.snapshot.Metadata.LastIncludedIndex
	if index == snapIdx {
		return n.snapshot.Metadata.LastIncludedTerm, true
	}
	if index < snapIdx {
		return 0, false
	}
	offset := int(index - snapIdx - 1)
	if offset < 0 || offset >= len(n.log) {
		return 0, false
	}
	return n.log[offset].Term, true
}

func (n *Node) entryAtLocked(index uint64) (LogEntry, bool) {
	snapIdx := n.snapshot.Metadata.LastIncludedIndex
	if index <= snapIdx {
		return LogEntry{}, false
	}
	offset := int(index - snapIdx - 1)
	if offset < 0 || offset >= len(n.log) {
		return LogEntry{}, false
	}
	return cloneLogEntry(n.log[offset]), true
}

func (n *Node) entriesFromLocked(startIndex uint64) []LogEntry {
	snapIdx := n.snapshot.Metadata.LastIncludedIndex
	if startIndex <= snapIdx {
		return nil
	}
	offset := int(startIndex - snapIdx - 1)
	if offset < 0 || offset >= len(n.log) {
		return nil
	}
	out := make([]LogEntry, len(n.log)-offset)
	for i := range out {
		out[i] = cloneLogEntry(n.log[offset+i])
	}
	return out
}

func (n *Node) transitionLocked(role Role, term uint64, leaderID string) {
	changed := n.role != role || n.term != term || n.leaderID != leaderID
	if term > n.term {
		n.term = term
		n.votedFor = ""
	}
	n.role = role
	n.leaderID = leaderID
	n.electionElapsed = 0
	n.heartbeatElapsed = 0
	if role != RoleLeader {
		n.leaseUntilUnix = 0
	}
	if changed && n.cfg.OnStateChange != nil {
		cb := n.cfg.OnStateChange
		nodeID := n.cfg.NodeID
		go cb(nodeID, role, n.term, leaderID)
	}
}

func (n *Node) becomeLeaderLocked() {
	n.transitionLocked(RoleLeader, n.term, n.cfg.NodeID)
	lastIdx := n.lastLogIndexLocked()
	nowNano := time.Now().UnixNano()
	for _, p := range n.peers {
		n.nextIndex[p] = lastIdx + 1
		if p == n.cfg.NodeID {
			n.matchIndex[p] = lastIdx
			n.peerLeaseAckUnix[p] = nowNano
		} else {
			n.matchIndex[p] = 0
		}
	}
	// Append initial leader no-op entry to commit entries from previous terms per Raft Section 5.4.2
	noop := LogEntry{
		Index:             lastIdx + 1,
		Term:              n.term,
		Type:              EntryNoop,
		TimestampUnixNano: nowNano,
	}
	n.log = append(n.log, noop)
	n.matchIndex[n.cfg.NodeID] = noop.Index
	n.nextIndex[n.cfg.NodeID] = noop.Index + 1
	if len(n.peers) == 1 {
		n.leaseUntilUnix = nowNano + int64(n.cfg.LeaseDuration)
		n.advanceCommitIndexLocked()
	}
}

func (n *Node) advanceCommitIndexLocked() {
	if n.role == RoleLeader {
		matches := make([]uint64, 0, len(n.peers))
		for _, p := range n.peers {
			if p == n.cfg.NodeID {
				matches = append(matches, n.lastLogIndexLocked())
			} else {
				matches = append(matches, n.matchIndex[p])
			}
		}
		sort.Slice(matches, func(i, j int) bool { return matches[i] > matches[j] })
		quorumIdx := matches[n.quorumSizeLocked()-1]
		if quorumIdx > n.commitIndex {
			if termAt, ok := n.termAtLocked(quorumIdx); ok && termAt == n.term {
				n.commitIndex = quorumIdx
			}
		}
	}
	n.applyCommittedLocked()
}

func (n *Node) applyCommittedLocked() {
	for n.lastApplied < n.commitIndex {
		nextIdx := n.lastApplied + 1
		entry, ok := n.entryAtLocked(nextIdx)
		if !ok {
			if nextIdx <= n.snapshot.Metadata.LastIncludedIndex {
				n.lastApplied = n.snapshot.Metadata.LastIncludedIndex
				continue
			}
			break
		}
		res := n.sm.Apply(entry)
		n.lastApplied = nextIdx
		n.applyHistory[nextIdx] = res
		if n.cfg.OnCommit != nil {
			cb := n.cfg.OnCommit
			nodeID := n.cfg.NodeID
			go cb(nodeID, entry, res)
		}
	}
}

func (n *Node) hasValidLeaseLocked(now time.Time) bool {
	if n.role != RoleLeader {
		return false
	}
	if !n.cfg.LeaseReadEnabled {
		return false
	}
	return now.UnixNano() < n.leaseUntilUnix
}

// Tick advances the logical election/heartbeat clock by 1 tick.
func (n *Node) Tick(ctx context.Context) error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return ErrNodeClosed
	}
	if n.role == RoleLeader {
		n.heartbeatElapsed++
		if n.heartbeatElapsed >= n.cfg.HeartbeatTick {
			n.heartbeatElapsed = 0
			n.mu.Unlock()
			_, _ = n.BroadcastAppendEntries(ctx)
			return nil
		}
		n.mu.Unlock()
		return nil
	}
	n.electionElapsed++
	if n.electionElapsed >= n.cfg.ElectionTick {
		n.electionElapsed = 0
		n.mu.Unlock()
		return n.Campaign(ctx)
	}
	n.mu.Unlock()
	return nil
}

// Campaign initiates an election (running PreVote first if configured) and transitions to Leader if granted a majority quorum.
func (n *Node) Campaign(ctx context.Context) error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return ErrNodeClosed
	}
	if len(n.peers) == 1 {
		n.term++
		n.votedFor = n.cfg.NodeID
		n.becomeLeaderLocked()
		n.mu.Unlock()
		return nil
	}
	preVote := n.cfg.PreVote
	tr := n.cfg.Transport
	n.mu.Unlock()

	if preVote && tr != nil {
		granted, err := n.runElectionRound(ctx, true)
		if err != nil || !granted {
			return err
		}
	}
	_, err := n.runElectionRound(ctx, false)
	return err
}

func (n *Node) runElectionRound(ctx context.Context, preVote bool) (bool, error) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return false, ErrNodeClosed
	}
	var reqTerm uint64
	if preVote {
		reqTerm = n.term + 1
		n.transitionLocked(RolePreCandidate, n.term, "")
	} else {
		n.term++
		reqTerm = n.term
		n.votedFor = n.cfg.NodeID
		n.transitionLocked(RoleCandidate, n.term, "")
	}
	req := RequestVoteRequest{
		Term:         reqTerm,
		CandidateID:  n.cfg.NodeID,
		LastLogIndex: n.lastLogIndexLocked(),
		LastLogTerm:  n.lastLogTermLocked(),
		PreVote:      preVote,
	}
	peers := append([]string(nil), n.peers...)
	quorum := n.quorumSizeLocked()
	tr := n.cfg.Transport
	n.mu.Unlock()

	votes := 1 // vote for self
	if votes >= quorum {
		if !preVote {
			n.mu.Lock()
			if n.role == RoleCandidate && n.term == reqTerm {
				n.becomeLeaderLocked()
			}
			n.mu.Unlock()
		}
		return true, nil
	}
	if tr == nil {
		return false, ErrQuorumUnreachable
	}

	for _, peer := range peers {
		if peer == req.CandidateID {
			continue
		}
		resp, err := tr.SendRequestVote(ctx, peer, req)
		if err != nil {
			continue
		}
		n.mu.Lock()
		if resp.Term > reqTerm {
			n.transitionLocked(RoleFollower, resp.Term, "")
			n.mu.Unlock()
			return false, nil
		}
		if resp.VoteGranted && resp.Term == reqTerm {
			votes++
			if votes >= quorum {
				if !preVote && n.role == RoleCandidate && n.term == reqTerm {
					n.becomeLeaderLocked()
					n.mu.Unlock()
					// Replicate initial leader noop entry immediately
					_, _ = n.BroadcastAppendEntries(ctx)
					return true, nil
				}
				n.mu.Unlock()
				return true, nil
			}
		}
		n.mu.Unlock()
	}

	return votes >= quorum, nil
}

// HandleRequestVote processes an incoming RequestVote or PreVote RPC.
func (n *Node) HandleRequestVote(req RequestVoteRequest) RequestVoteResponse {
	n.mu.Lock()
	defer n.mu.Unlock()

	resp := RequestVoteResponse{
		Term:    n.term,
		PreVote: req.PreVote,
		From:    n.cfg.NodeID,
	}
	if req.Term < n.term {
		return resp
	}
	if !req.PreVote && req.Term > n.term {
		n.transitionLocked(RoleFollower, req.Term, "")
		resp.Term = n.term
	}

	myLastTerm := n.lastLogTermLocked()
	myLastIdx := n.lastLogIndexLocked()
	upToDate := req.LastLogTerm > myLastTerm || (req.LastLogTerm == myLastTerm && req.LastLogIndex >= myLastIdx)

	if req.PreVote {
		if upToDate && req.Term >= n.term {
			resp.VoteGranted = true
			resp.Term = req.Term
		}
		return resp
	}

	if (n.votedFor == "" || n.votedFor == req.CandidateID) && upToDate {
		n.votedFor = req.CandidateID
		n.electionElapsed = 0
		resp.VoteGranted = true
		resp.Term = n.term
	}
	return resp
}

// HandleAppendEntries processes an incoming AppendEntries RPC from the cluster leader.
func (n *Node) HandleAppendEntries(req AppendEntriesRequest) AppendEntriesResponse {
	n.mu.Lock()
	defer n.mu.Unlock()

	resp := AppendEntriesResponse{
		Term:         n.term,
		ReadIndexSeq: req.ReadIndexSeq,
		From:         n.cfg.NodeID,
	}
	if req.Term < n.term {
		return resp
	}
	if req.Term > n.term || n.role != RoleFollower || n.leaderID != req.LeaderID {
		n.transitionLocked(RoleFollower, req.Term, req.LeaderID)
	}
	n.electionElapsed = 0
	resp.Term = n.term

	snapIdx := n.snapshot.Metadata.LastIncludedIndex
	if req.PrevLogIndex < snapIdx {
		// Prefix overlaps already-compacted snapshot; trim prefix entries that are <= snapIdx
		trimCount := int(snapIdx - req.PrevLogIndex)
		if trimCount >= len(req.Entries) {
			resp.Success = true
			resp.MatchIndex = n.lastLogIndexLocked()
			return resp
		}
		req.Entries = req.Entries[trimCount:]
		req.PrevLogIndex = snapIdx
		req.PrevLogTerm = n.snapshot.Metadata.LastIncludedTerm
	}

	prevTerm, ok := n.termAtLocked(req.PrevLogIndex)
	if !ok {
		resp.Success = false
		resp.ConflictIndex = n.lastLogIndexLocked() + 1
		return resp
	}
	if prevTerm != req.PrevLogTerm {
		resp.Success = false
		resp.ConflictTerm = prevTerm
		conflictIdx := req.PrevLogIndex
		for conflictIdx > snapIdx+1 {
			if t, ok := n.termAtLocked(conflictIdx - 1); ok && t == prevTerm {
				conflictIdx--
			} else {
				break
			}
		}
		resp.ConflictIndex = conflictIdx
		return resp
	}

	// Append any new entries and truncate conflicting suffix
	for i, entry := range req.Entries {
		existingTerm, exists := n.termAtLocked(entry.Index)
		if exists && existingTerm != entry.Term {
			cutOffset := int(entry.Index - snapIdx - 1)
			if cutOffset >= 0 && cutOffset < len(n.log) {
				n.log = n.log[:cutOffset]
			}
		}
		if _, existsAfter := n.termAtLocked(entry.Index); !existsAfter {
			for _, rem := range req.Entries[i:] {
				n.log = append(n.log, cloneLogEntry(rem))
			}
			break
		}
	}

	if req.LeaderCommit > n.commitIndex {
		lastNew := n.lastLogIndexLocked()
		if req.LeaderCommit < lastNew {
			n.commitIndex = req.LeaderCommit
		} else {
			n.commitIndex = lastNew
		}
		n.applyCommittedLocked()
	}

	resp.Success = true
	resp.MatchIndex = n.lastLogIndexLocked()
	return resp
}

// HandleInstallSnapshot installs a compacted leader snapshot onto a follower.
func (n *Node) HandleInstallSnapshot(req InstallSnapshotRequest) InstallSnapshotResponse {
	n.mu.Lock()
	defer n.mu.Unlock()

	resp := InstallSnapshotResponse{
		Term: n.term,
		From: n.cfg.NodeID,
	}
	if req.Term < n.term {
		return resp
	}
	if req.Term > n.term || n.role != RoleFollower {
		n.transitionLocked(RoleFollower, req.Term, req.LeaderID)
	}
	resp.Term = n.term

	if req.LastIncludedIndex <= n.commitIndex || req.LastIncludedIndex <= n.snapshot.Metadata.LastIncludedIndex {
		resp.Success = true
		resp.MatchIndex = n.lastLogIndexLocked()
		return resp
	}

	if err := n.sm.Restore(req.Data); err != nil {
		return resp
	}

	// Retain any log entries after req.LastIncludedIndex if term matches
	var retained []LogEntry
	for _, entry := range n.log {
		if entry.Index > req.LastIncludedIndex {
			retained = append(retained, cloneLogEntry(entry))
		}
	}
	n.log = retained
	n.snapshot = Snapshot{
		Metadata: SnapshotMetadata{
			LastIncludedIndex: req.LastIncludedIndex,
			LastIncludedTerm:  req.LastIncludedTerm,
			Peers:             append([]string(nil), req.Peers...),
			CreatedAtUnixNano: time.Now().UnixNano(),
		},
		Data: append([]byte(nil), req.Data...),
	}
	if len(req.Peers) > 0 {
		n.peers = append([]string(nil), req.Peers...)
	}
	if n.commitIndex < req.LastIncludedIndex {
		n.commitIndex = req.LastIncludedIndex
	}
	if n.lastApplied < req.LastIncludedIndex {
		n.lastApplied = req.LastIncludedIndex
	}

	resp.Success = true
	resp.MatchIndex = n.lastLogIndexLocked()
	return resp
}

// BroadcastAppendEntries replicates log entries (or sends heartbeats / InstallSnapshot) to all followers
// and returns true if a majority quorum acknowledged the round.
func (n *Node) BroadcastAppendEntries(ctx context.Context) (bool, error) {
	return n.broadcastRound(ctx, 0)
}

func (n *Node) broadcastRound(ctx context.Context, readSeq uint64) (bool, error) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return false, ErrNodeClosed
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return false, ErrNotLeader
	}
	peers := append([]string(nil), n.peers...)
	quorum := n.quorumSizeLocked()
	selfID := n.cfg.NodeID
	tr := n.cfg.Transport
	leaseDur := n.cfg.LeaseDuration
	sentAt := time.Now().UnixNano()
	n.peerLeaseAckUnix[selfID] = sentAt

	if len(peers) == 1 {
		n.leaseUntilUnix = sentAt + int64(leaseDur)
		n.advanceCommitIndexLocked()
		n.mu.Unlock()
		return true, nil
	}
	n.mu.Unlock()

	if tr == nil {
		return false, ErrQuorumUnreachable
	}

	acks := 1 // self
	for _, peer := range peers {
		if peer == selfID {
			continue
		}
		n.mu.Lock()
		if n.role != RoleLeader {
			n.mu.Unlock()
			return false, ErrNotLeader
		}
		nextIdx := n.nextIndex[peer]
		if nextIdx == 0 {
			nextIdx = n.lastLogIndexLocked() + 1
		}
		snapIdx := n.snapshot.Metadata.LastIncludedIndex
		if nextIdx <= snapIdx {
			snapReq := InstallSnapshotRequest{
				Term:              n.term,
				LeaderID:          selfID,
				LastIncludedIndex: n.snapshot.Metadata.LastIncludedIndex,
				LastIncludedTerm:  n.snapshot.Metadata.LastIncludedTerm,
				Peers:             append([]string(nil), n.peers...),
				Data:              append([]byte(nil), n.snapshot.Data...),
			}
			n.mu.Unlock()
			snapResp, err := tr.SendInstallSnapshot(ctx, peer, snapReq)
			if err != nil {
				continue
			}
			n.mu.Lock()
			if snapResp.Term > n.term {
				n.transitionLocked(RoleFollower, snapResp.Term, "")
				n.mu.Unlock()
				return false, ErrNotLeader
			}
			if snapResp.Success {
				if snapResp.MatchIndex > n.matchIndex[peer] {
					n.matchIndex[peer] = snapResp.MatchIndex
				}
				n.nextIndex[peer] = n.matchIndex[peer] + 1
				n.peerLeaseAckUnix[peer] = sentAt
				acks++
			}
			n.mu.Unlock()
		} else {
			n.mu.Unlock()
		}

		// Now send AppendEntries with any remaining entries
		for attempt := 0; attempt < 3; attempt++ {
			n.mu.Lock()
			if n.role != RoleLeader {
				n.mu.Unlock()
				return false, ErrNotLeader
			}
			nextIdx = n.nextIndex[peer]
			if nextIdx <= n.snapshot.Metadata.LastIncludedIndex {
				nextIdx = n.snapshot.Metadata.LastIncludedIndex + 1
			}
			prevIdx := nextIdx - 1
			prevTerm, _ := n.termAtLocked(prevIdx)
			entries := n.entriesFromLocked(nextIdx)
			req := AppendEntriesRequest{
				Term:              n.term,
				LeaderID:          selfID,
				PrevLogIndex:      prevIdx,
				PrevLogTerm:       prevTerm,
				Entries:           entries,
				LeaderCommit:      n.commitIndex,
				ReadIndexSeq:      readSeq,
				LeaseDurationNano: int64(leaseDur),
				SentAtUnixNano:    sentAt,
			}
			n.mu.Unlock()

			resp, err := tr.SendAppendEntries(ctx, peer, req)
			if err != nil {
				break
			}
			n.mu.Lock()
			if resp.Term > n.term {
				n.transitionLocked(RoleFollower, resp.Term, "")
				n.mu.Unlock()
				return false, ErrNotLeader
			}
			if resp.Success {
				if resp.MatchIndex > n.matchIndex[peer] {
					n.matchIndex[peer] = resp.MatchIndex
				}
				n.nextIndex[peer] = n.matchIndex[peer] + 1
				n.peerLeaseAckUnix[peer] = sentAt
				acks++
				n.mu.Unlock()
				break
			}
			// Back up nextIndex using ConflictIndex
			if resp.ConflictIndex > 0 {
				n.nextIndex[peer] = resp.ConflictIndex
			} else if n.nextIndex[peer] > 1 {
				n.nextIndex[peer]--
			}
			n.mu.Unlock()
		}
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.role != RoleLeader {
		return false, ErrNotLeader
	}
	if acks >= quorum {
		n.leaseUntilUnix = sentAt + int64(leaseDur)
		n.advanceCommitIndexLocked()
		// Propagate updated LeaderCommit to followers so their commitIndex catches up immediately
		if len(peers) > 1 && tr != nil {
			commitTerm := n.term
			leaderCommit := n.commitIndex
			for _, peer := range peers {
				if peer == selfID {
					continue
				}
				prevIdx := n.matchIndex[peer]
				prevTerm, ok := n.termAtLocked(prevIdx)
				if !ok {
					continue
				}
				hb := AppendEntriesRequest{
					Term:           commitTerm,
					LeaderID:       selfID,
					PrevLogIndex:   prevIdx,
					PrevLogTerm:    prevTerm,
					LeaderCommit:   leaderCommit,
					SentAtUnixNano: sentAt,
				}
				n.mu.Unlock()
				_, _ = tr.SendAppendEntries(ctx, peer, hb)
				n.mu.Lock()
				if n.role != RoleLeader {
					return false, ErrNotLeader
				}
			}
		}
		if n.cfg.SnapshotThreshold > 0 && len(n.log) >= n.cfg.SnapshotThreshold {
			_, _ = n.takeSnapshotLocked(n.cfg.TrailingLogsOnSnapshot)
		}
		return true, nil
	}
	return false, ErrQuorumUnreachable
}

// Propose appends a command to the leader's log, replicates it to a majority quorum,
// applies it to the state machine, and returns the deterministic ApplyResult.
func (n *Node) Propose(ctx context.Context, op CommandOp) (ApplyResult, error) {
	raw, err := json.Marshal(op)
	if err != nil {
		return ApplyResult{}, err
	}
	entryType := EntryCommand
	if strings.HasPrefix(op.Op, "lock_") {
		entryType = EntryLock
	}
	return n.ProposeRaw(ctx, entryType, op.Key, raw)
}

// ProposeRaw appends raw command bytes to the leader's log and commits across a majority quorum.
func (n *Node) ProposeRaw(ctx context.Context, entryType LogEntryType, key string, cmdBytes []byte) (ApplyResult, error) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return ApplyResult{}, ErrNodeClosed
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return ApplyResult{}, ErrNotLeader
	}
	idx := n.lastLogIndexLocked() + 1
	entry := LogEntry{
		Index:             idx,
		Term:              n.term,
		Type:              entryType,
		Key:               key,
		Command:           append([]byte(nil), cmdBytes...),
		TimestampUnixNano: time.Now().UnixNano(),
	}
	n.log = append(n.log, entry)
	n.matchIndex[n.cfg.NodeID] = idx
	n.nextIndex[n.cfg.NodeID] = idx + 1
	n.mu.Unlock()

	ok, err := n.BroadcastAppendEntries(ctx)
	if err != nil {
		return ApplyResult{}, err
	}
	if !ok {
		return ApplyResult{}, ErrQuorumUnreachable
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.commitIndex < idx {
		return ApplyResult{}, ErrQuorumUnreachable
	}
	res := n.applyHistory[idx]
	if res.Error != "" {
		if strings.Contains(res.Error, ErrLockHeld.Error()) {
			return res, ErrLockHeld
		}
		if strings.Contains(res.Error, ErrStaleFencingToken.Error()) {
			return res, ErrStaleFencingToken
		}
		return res, errors.New(res.Error)
	}
	return res, nil
}

// ProposeKV proposes a replicated key-value write.
func (n *Node) ProposeKV(ctx context.Context, key string, value []byte) (ApplyResult, error) {
	return n.Propose(ctx, CommandOp{
		Op:    "kv_put",
		Key:   key,
		Value: value,
	})
}

// AcquireLock acquires a Raft-replicated distributed lock with a monotonic fencing token.
func (n *Node) AcquireLock(ctx context.Context, resource, owner string, ttl time.Duration, metadata map[string]string) (*DistributedLock, error) {
	res, err := n.Propose(ctx, CommandOp{
		Op:       "lock_acquire",
		Resource: resource,
		Owner:    owner,
		TTLNano:  int64(ttl),
		Metadata: metadata,
	})
	if err != nil {
		return res.Lock, err
	}
	return res.Lock, nil
}

// RenewLock renews an active distributed lock if owned by owner and fencingToken is valid.
func (n *Node) RenewLock(ctx context.Context, resource, owner string, fencingToken uint64, ttl time.Duration) (*DistributedLock, error) {
	res, err := n.Propose(ctx, CommandOp{
		Op:           "lock_renew",
		Resource:     resource,
		Owner:        owner,
		FencingToken: fencingToken,
		TTLNano:      int64(ttl),
	})
	if err != nil {
		return nil, err
	}
	return res.Lock, nil
}

// ReleaseLock releases a distributed lock held by owner.
func (n *Node) ReleaseLock(ctx context.Context, resource, owner string, fencingToken uint64) error {
	_, err := n.Propose(ctx, CommandOp{
		Op:           "lock_release",
		Resource:     resource,
		Owner:        owner,
		FencingToken: fencingToken,
	})
	return err
}

// ReadIndex implements Raft Section 6.4 linearizable read-only queries:
// If a valid leader lease is active (and LeaseReadEnabled is true), it returns commitIndex immediately
// without a network round-trip; otherwise it confirms leadership with a quorum heartbeat round.
func (n *Node) ReadIndex(ctx context.Context) (uint64, error) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return 0, ErrNodeClosed
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return 0, ErrNotLeader
	}
	if n.hasValidLeaseLocked(time.Now()) {
		n.applyCommittedLocked()
		readIdx := n.commitIndex
		n.mu.Unlock()
		return readIdx, nil
	}
	n.readIndexSeq++
	seq := n.readIndexSeq
	n.mu.Unlock()

	ok, err := n.broadcastRound(ctx, seq)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, ErrQuorumUnreachable
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.role != RoleLeader {
		return 0, ErrNotLeader
	}
	n.applyCommittedLocked()
	return n.commitIndex, nil
}

// LinearizableGet performs a linearizable read via ReadIndex (or leader lease) and returns the value and readIndex.
func (n *Node) LinearizableGet(ctx context.Context, key string) ([]byte, uint64, bool, error) {
	readIdx, err := n.ReadIndex(ctx)
	if err != nil {
		return nil, 0, false, err
	}
	if n.defaultSM == nil {
		return nil, readIdx, false, nil
	}
	val, ok := n.defaultSM.GetKV(key)
	return val, readIdx, ok, nil
}

// TakeSnapshot compacts the Raft log up to commitIndex (retaining trailingLogs entries) and returns the Snapshot.
func (n *Node) TakeSnapshot(trailingLogs int) (Snapshot, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.takeSnapshotLocked(trailingLogs)
}

func (n *Node) takeSnapshotLocked(trailingLogs int) (Snapshot, error) {
	if trailingLogs < 0 {
		trailingLogs = 0
	}
	n.applyCommittedLocked()
	if n.lastApplied <= n.snapshot.Metadata.LastIncludedIndex {
		return n.snapshot, nil
	}
	targetIdx := n.lastApplied
	if trailingLogs > 0 && len(n.log) > trailingLogs {
		candidate := n.log[len(n.log)-trailingLogs-1].Index
		if candidate > n.snapshot.Metadata.LastIncludedIndex && candidate <= n.lastApplied {
			targetIdx = candidate
		}
	}
	targetTerm, ok := n.termAtLocked(targetIdx)
	if !ok {
		return n.snapshot, nil
	}
	data, err := n.sm.Snapshot()
	if err != nil {
		return Snapshot{}, err
	}
	var remaining []LogEntry
	for _, entry := range n.log {
		if entry.Index > targetIdx {
			remaining = append(remaining, cloneLogEntry(entry))
		}
	}
	n.log = remaining
	n.snapshot = Snapshot{
		Metadata: SnapshotMetadata{
			LastIncludedIndex: targetIdx,
			LastIncludedTerm:  targetTerm,
			Peers:             append([]string(nil), n.peers...),
			CreatedAtUnixNano: time.Now().UnixNano(),
		},
		Data: data,
	}
	return n.snapshot, nil
}

// Snapshot returns the latest compacted Snapshot on the Node.
func (n *Node) Snapshot() Snapshot {
	n.mu.Lock()
	defer n.mu.Unlock()
	return Snapshot{
		Metadata: SnapshotMetadata{
			LastIncludedIndex: n.snapshot.Metadata.LastIncludedIndex,
			LastIncludedTerm:  n.snapshot.Metadata.LastIncludedTerm,
			Peers:             append([]string(nil), n.snapshot.Metadata.Peers...),
			CreatedAtUnixNano: n.snapshot.Metadata.CreatedAtUnixNano,
		},
		Data: append([]byte(nil), n.snapshot.Data...),
	}
}

// LogEntries returns a copy of all uncompacted log entries currently held by the Node.
func (n *Node) LogEntries() []LogEntry {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]LogEntry, len(n.log))
	for i := range n.log {
		out[i] = cloneLogEntry(n.log[i])
	}
	return out
}

// HardState returns the current durable HardState of the Node.
func (n *Node) HardState() HardState {
	n.mu.Lock()
	defer n.mu.Unlock()
	return HardState{
		Term:        n.term,
		VotedFor:    n.votedFor,
		CommitIndex: n.commitIndex,
	}
}

// RestoreFromDurableState hydrates a Node from durable HardState, Snapshot, and LogEntries.
func (n *Node) RestoreFromDurableState(hs HardState, snap Snapshot, entries []LogEntry) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if snap.Metadata.LastIncludedIndex > 0 || len(snap.Data) > 0 {
		if err := n.sm.Restore(snap.Data); err != nil {
			return err
		}
		n.snapshot = snap
		n.lastApplied = snap.Metadata.LastIncludedIndex
		n.commitIndex = snap.Metadata.LastIncludedIndex
	}
	n.term = hs.Term
	n.votedFor = hs.VotedFor
	if hs.CommitIndex > n.commitIndex {
		n.commitIndex = hs.CommitIndex
	}
	n.log = nil
	for _, e := range entries {
		if e.Index > n.snapshot.Metadata.LastIncludedIndex {
			n.log = append(n.log, cloneLogEntry(e))
		}
	}
	n.applyCommittedLocked()
	return nil
}

// Close stops the Raft Node.
func (n *Node) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closed = true
	return nil
}

// MemoryTransport is an in-memory multi-node RPC mesh with programmable network partition support.
type MemoryTransport struct {
	mu          sync.RWMutex
	nodes       map[string]*Node
	partitioned map[string]map[string]bool
	isolated    map[string]bool
}

// NewMemoryTransport creates a MemoryTransport.
func NewMemoryTransport() *MemoryTransport {
	return &MemoryTransport{
		nodes:       make(map[string]*Node),
		partitioned: make(map[string]map[string]bool),
		isolated:    make(map[string]bool),
	}
}

// Register attaches a Node to the MemoryTransport.
func (mt *MemoryTransport) Register(node *Node) {
	mt.mu.Lock()
	defer mt.mu.Unlock()
	mt.nodes[node.cfg.NodeID] = node
}

// Isolate disconnects a single node from all peers.
func (mt *MemoryTransport) Isolate(nodeID string) {
	mt.mu.Lock()
	defer mt.mu.Unlock()
	mt.isolated[nodeID] = true
}

// Reconnect restores connectivity for an isolated node.
func (mt *MemoryTransport) Reconnect(nodeID string) {
	mt.mu.Lock()
	defer mt.mu.Unlock()
	delete(mt.isolated, nodeID)
}

// Partition blocks traffic symmetrically between groupA and groupB.
func (mt *MemoryTransport) Partition(groupA, groupB []string) {
	mt.mu.Lock()
	defer mt.mu.Unlock()
	for _, a := range groupA {
		if mt.partitioned[a] == nil {
			mt.partitioned[a] = make(map[string]bool)
		}
		for _, b := range groupB {
			mt.partitioned[a][b] = true
			if mt.partitioned[b] == nil {
				mt.partitioned[b] = make(map[string]bool)
			}
			mt.partitioned[b][a] = true
		}
	}
}

// Heal clears all network partitions and node isolations.
func (mt *MemoryTransport) Heal() {
	mt.mu.Lock()
	defer mt.mu.Unlock()
	mt.partitioned = make(map[string]map[string]bool)
	mt.isolated = make(map[string]bool)
}

func (mt *MemoryTransport) resolveTarget(from, target string) (*Node, error) {
	mt.mu.RLock()
	defer mt.mu.RUnlock()
	if mt.isolated[from] || mt.isolated[target] {
		return nil, fmt.Errorf("raft transport: link %s -> %s isolated", from, target)
	}
	if m := mt.partitioned[from]; m != nil && m[target] {
		return nil, fmt.Errorf("raft transport: link %s -> %s partitioned", from, target)
	}
	peer, ok := mt.nodes[target]
	if !ok {
		return nil, fmt.Errorf("raft transport: unknown node %s", target)
	}
	return peer, nil
}

// SendRequestVote delivers a RequestVote RPC across the in-memory mesh.
func (mt *MemoryTransport) SendRequestVote(ctx context.Context, target string, req RequestVoteRequest) (RequestVoteResponse, error) {
	if err := ctx.Err(); err != nil {
		return RequestVoteResponse{}, err
	}
	peer, err := mt.resolveTarget(req.CandidateID, target)
	if err != nil {
		return RequestVoteResponse{}, err
	}
	return peer.HandleRequestVote(req), nil
}

// SendAppendEntries delivers an AppendEntries RPC across the in-memory mesh.
func (mt *MemoryTransport) SendAppendEntries(ctx context.Context, target string, req AppendEntriesRequest) (AppendEntriesResponse, error) {
	if err := ctx.Err(); err != nil {
		return AppendEntriesResponse{}, err
	}
	peer, err := mt.resolveTarget(req.LeaderID, target)
	if err != nil {
		return AppendEntriesResponse{}, err
	}
	return peer.HandleAppendEntries(req), nil
}

// SendInstallSnapshot delivers an InstallSnapshot RPC across the in-memory mesh.
func (mt *MemoryTransport) SendInstallSnapshot(ctx context.Context, target string, req InstallSnapshotRequest) (InstallSnapshotResponse, error) {
	if err := ctx.Err(); err != nil {
		return InstallSnapshotResponse{}, err
	}
	peer, err := mt.resolveTarget(req.LeaderID, target)
	if err != nil {
		return InstallSnapshotResponse{}, err
	}
	return peer.HandleInstallSnapshot(req), nil
}

// Cluster manages a multi-node Raft cluster over a shared MemoryTransport.
type Cluster struct {
	Transport *MemoryTransport
	Nodes     map[string]*Node
	NodeOrder []string
}

// NewCluster creates a multi-node Raft cluster with the given node IDs.
func NewCluster(nodeIDs []string, baseCfg Config) *Cluster {
	tr := NewMemoryTransport()
	nodes := make(map[string]*Node, len(nodeIDs))
	order := make([]string, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		cfg := baseCfg
		cfg.NodeID = id
		cfg.Peers = append([]string(nil), nodeIDs...)
		cfg.Transport = tr
		node := NewNode(cfg)
		nodes[id] = node
		order = append(order, id)
		tr.Register(node)
	}
	return &Cluster{
		Transport: tr,
		Nodes:     nodes,
		NodeOrder: order,
	}
}

// Leader returns the current active leader with the highest term, if one exists.
func (c *Cluster) Leader() *Node {
	var best *Node
	var bestTerm uint64
	for _, id := range c.NodeOrder {
		n := c.Nodes[id]
		st := n.Status()
		if st.Role == RoleLeader && st.Term >= bestTerm {
			best = n
			bestTerm = st.Term
		}
	}
	return best
}

func cloneLogEntry(e LogEntry) LogEntry {
	cp := e
	if len(e.Command) > 0 {
		cp.Command = append([]byte(nil), e.Command...)
	}
	return cp
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
