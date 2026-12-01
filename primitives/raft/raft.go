package raft

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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
	// ErrOverloaded indicates in-flight proposals reached Config.MaxInFlightProposals.
	ErrOverloaded = errors.New("raft: max in-flight proposals exceeded")
	// ErrProposalOutcomeUnknown indicates a proposal was durably appended to the leader's log,
	// so it may or may not commit if quorum later succeeds or a new leader replicates it.
	// Callers should use ClientID + SequenceNum on CommandOp for safe idempotent retries.
	ErrProposalOutcomeUnknown = errors.New("raft: proposal appended to leader log; commit outcome unknown")
)

// UncertainProposalError is returned when a proposal was appended to the leader's log at (Term, Index)
// before quorum replication failed or timed out. Callers must NOT treat it as a guaranteed abort.
type UncertainProposalError struct {
	Index uint64 `json:"index"`
	Term  uint64 `json:"term"`
	Cause error  `json:"-"`
}

func (e *UncertainProposalError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s (term=%d index=%d): %v", ErrProposalOutcomeUnknown.Error(), e.Term, e.Index, e.Cause)
	}
	return fmt.Sprintf("%s (term=%d index=%d)", ErrProposalOutcomeUnknown.Error(), e.Term, e.Index)
}

func (e *UncertainProposalError) Unwrap() error {
	return e.Cause
}

func (e *UncertainProposalError) Is(target error) bool {
	return target == ErrProposalOutcomeUnknown
}

// IsUncertainProposal reports whether err indicates an appended Raft entry with unknown commit status.
func IsUncertainProposal(err error) (*UncertainProposalError, bool) {
	var ue *UncertainProposalError
	if errors.As(err, &ue) {
		return ue, true
	}
	return nil, false
}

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
	LastIncludedIndex uint64         `json:"last_included_index"`
	LastIncludedTerm  uint64         `json:"last_included_term"`
	Peers             []string       `json:"peers"`
	ClusterConfig     *ClusterConfig `json:"cluster_config,omitempty"`
	CreatedAtUnixNano int64          `json:"created_at_unix_nano"`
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
	Term              uint64         `json:"term"`
	LeaderID          string         `json:"leader_id"`
	LastIncludedIndex uint64         `json:"last_included_index"`
	LastIncludedTerm  uint64         `json:"last_included_term"`
	Peers             []string       `json:"peers,omitempty"`
	ClusterConfig     *ClusterConfig `json:"cluster_config,omitempty"`
	Data              []byte         `json:"data"`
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
	ClientID       string            `json:"client_id,omitempty"`
	SequenceNum    uint64            `json:"sequence_num,omitempty"`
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
	Index        uint64                `json:"index"`
	Term         uint64                `json:"term"`
	Op           string                `json:"op"`
	Key          string                `json:"key,omitempty"`
	Value        []byte                `json:"value,omitempty"`
	Applied      bool                  `json:"applied"`
	Deduplicated bool                  `json:"deduplicated,omitempty"`
	CASMatched   bool                  `json:"cas_matched,omitempty"`
	Lock         *DistributedLock      `json:"lock,omitempty"`
	Workflow     *WorkflowReplicaState `json:"workflow,omitempty"`
	Error        string                `json:"error,omitempty"`
}

// ClientSessionRecord stores the latest deterministic ApplyResult for an idempotent client session.
type ClientSessionRecord struct {
	LastSequence      uint64      `json:"last_sequence"`
	LastResult        ApplyResult `json:"last_result"`
	UpdatedAtUnixNano int64       `json:"updated_at_unix_nano"`
}

// StateMachine is the deterministic state machine driven by committed Raft log entries.
type StateMachine interface {
	Apply(entry LogEntry) ApplyResult
	Snapshot() ([]byte, error)
	Restore(data []byte) error
}

const defaultMaxClientSessions = 4096

// ReplicatedStateMachine is the default built-in StateMachine supporting KV, CAS, fenced distributed locks,
// replicated workflow execution state, and bounded linearizable client session deduplication.
type ReplicatedStateMachine struct {
	mu                sync.RWMutex
	KV                map[string][]byte                `json:"kv"`
	Locks             map[string]*DistributedLock      `json:"locks"`
	MaxFencingTokens  map[string]uint64                `json:"max_fencing_tokens"`
	Workflows         map[string]*WorkflowReplicaState `json:"workflows"`
	Sessions          map[string]ClientSessionRecord   `json:"sessions,omitempty"`
	MaxClientSessions int                              `json:"max_client_sessions,omitempty"`
}

// NewReplicatedStateMachine creates an initialized ReplicatedStateMachine.
func NewReplicatedStateMachine() *ReplicatedStateMachine {
	return &ReplicatedStateMachine{
		KV:                make(map[string][]byte),
		Locks:             make(map[string]*DistributedLock),
		MaxFencingTokens:  make(map[string]uint64),
		Workflows:         make(map[string]*WorkflowReplicaState),
		Sessions:          make(map[string]ClientSessionRecord),
		MaxClientSessions: defaultMaxClientSessions,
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
	if entry.Type == EntryConfigChange {
		res.Op = "config_change"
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

	clientID := strings.TrimSpace(cmd.ClientID)
	if clientID != "" && cmd.SequenceNum > 0 {
		if sm.Sessions == nil {
			sm.Sessions = make(map[string]ClientSessionRecord)
		}
		if prev, exists := sm.Sessions[clientID]; exists && cmd.SequenceNum <= prev.LastSequence {
			if cmd.SequenceNum == prev.LastSequence {
				dup := prev.LastResult
				dup.Deduplicated = true
				return dup
			}
			res.Deduplicated = true
			return res
		}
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
		} else {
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
		}

	case "lock_renew":
		resource := strings.TrimSpace(cmd.Resource)
		if resource == "" {
			resource = strings.TrimSpace(cmd.Key)
		}
		existing := sm.Locks[resource]
		if existing == nil || existing.Owner != cmd.Owner {
			res.Applied = false
			res.Error = ErrLockHeld.Error()
		} else if cmd.FencingToken > 0 && cmd.FencingToken < existing.FencingToken {
			res.Applied = false
			res.Error = ErrStaleFencingToken.Error()
		} else {
			ttl := cmd.TTLNano
			if ttl <= 0 {
				ttl = int64(30 * time.Second)
			}
			existing.ExpiresAtUnixNano = nowNano + ttl
			cpLock := *existing
			res.Lock = &cpLock
		}

	case "lock_release":
		resource := strings.TrimSpace(cmd.Resource)
		if resource == "" {
			resource = strings.TrimSpace(cmd.Key)
		}
		existing := sm.Locks[resource]
		if existing == nil || existing.Owner != cmd.Owner {
			res.Applied = false
			res.Error = ErrLockHeld.Error()
		} else if cmd.FencingToken > 0 && cmd.FencingToken < existing.FencingToken {
			res.Applied = false
			res.Error = ErrStaleFencingToken.Error()
		} else {
			delete(sm.Locks, resource)
		}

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

	if clientID != "" && cmd.SequenceNum > 0 {
		sm.recordSessionLocked(clientID, cmd.SequenceNum, res, nowNano)
	}

	return res
}

func (sm *ReplicatedStateMachine) recordSessionLocked(clientID string, seq uint64, res ApplyResult, nowNano int64) {
	if sm.Sessions == nil {
		sm.Sessions = make(map[string]ClientSessionRecord)
	}
	maxSess := sm.MaxClientSessions
	if maxSess <= 0 {
		maxSess = defaultMaxClientSessions
	}
	if _, exists := sm.Sessions[clientID]; !exists && len(sm.Sessions) >= maxSess {
		// Deterministic eviction of oldest (UpdatedAtUnixNano, lexicographic clientID tie-breaker)
		var evictID string
		var evictTime int64
		for id, rec := range sm.Sessions {
			if evictID == "" || rec.UpdatedAtUnixNano < evictTime || (rec.UpdatedAtUnixNano == evictTime && id < evictID) {
				evictID = id
				evictTime = rec.UpdatedAtUnixNano
			}
		}
		if evictID != "" {
			delete(sm.Sessions, evictID)
		}
	}
	stored := res
	if len(res.Value) > 0 {
		stored.Value = append([]byte(nil), res.Value...)
	}
	sm.Sessions[clientID] = ClientSessionRecord{
		LastSequence:      seq,
		LastResult:        stored,
		UpdatedAtUnixNano: nowNano,
	}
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
		Sessions         map[string]ClientSessionRecord   `json:"sessions,omitempty"`
	}
	return json.Marshal(snapPayload{
		KV:               sm.KV,
		Locks:            sm.Locks,
		MaxFencingTokens: sm.MaxFencingTokens,
		Workflows:        sm.Workflows,
		Sessions:         sm.Sessions,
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
		sm.Sessions = make(map[string]ClientSessionRecord)
		return nil
	}
	var payload struct {
		KV               map[string][]byte                `json:"kv"`
		Locks            map[string]*DistributedLock      `json:"locks"`
		MaxFencingTokens map[string]uint64                `json:"max_fencing_tokens"`
		Workflows        map[string]*WorkflowReplicaState `json:"workflows"`
		Sessions         map[string]ClientSessionRecord   `json:"sessions,omitempty"`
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
	if payload.Sessions == nil {
		payload.Sessions = make(map[string]ClientSessionRecord)
	}
	sm.KV = payload.KV
	sm.Locks = payload.Locks
	sm.MaxFencingTokens = payload.MaxFencingTokens
	sm.Workflows = payload.Workflows
	sm.Sessions = payload.Sessions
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
	NodeID                  string
	Peers                   []string
	Learners                []string
	PeerAddresses           map[string]string
	NonVoter                bool
	DataDir                 string
	Storage                 Storage
	WALOptions              WALOptions
	ElectionTick            int
	HeartbeatTick           int
	PreVote                 bool
	LeaseReadEnabled        bool
	LeaseDuration           time.Duration
	ReadIndexCoalesceWindow time.Duration
	RPCTimeout              time.Duration
	MaxInFlightProposals    int
	MaxProposalBatchSize    int
	DisableProposalBatching bool
	MaxApplyHistory         int
	SnapshotThreshold       int
	TrailingLogsOnSnapshot  int
	StateMachine            StateMachine
	Transport               Transport
	OnStateChange           func(nodeID string, role Role, term uint64, leaderID string)
	OnCommit                func(nodeID string, entry LogEntry, result ApplyResult)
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
	if c.ReadIndexCoalesceWindow == 0 {
		c.ReadIndexCoalesceWindow = 150 * time.Microsecond
	}
	if c.RPCTimeout <= 0 {
		c.RPCTimeout = 500 * time.Millisecond
	}
	if c.MaxInFlightProposals <= 0 {
		c.MaxInFlightProposals = 256
	}
	if c.MaxProposalBatchSize <= 0 {
		c.MaxProposalBatchSize = 64
	}
	if c.MaxApplyHistory <= 0 {
		c.MaxApplyHistory = 1024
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
	NodeID             string         `json:"node_id"`
	Role               Role           `json:"role"`
	Term               uint64         `json:"term"`
	LeaderID           string         `json:"leader_id"`
	VotedFor           string         `json:"voted_for"`
	CommitIndex        uint64         `json:"commit_index"`
	LastApplied        uint64         `json:"last_applied"`
	LastLogIndex       uint64         `json:"last_log_index"`
	LastLogTerm        uint64         `json:"last_log_term"`
	SnapshotIndex      uint64         `json:"snapshot_index"`
	SnapshotTerm       uint64         `json:"snapshot_term"`
	LogLength          int            `json:"log_length"`
	Peers              []string       `json:"peers"`
	Learners           []string       `json:"learners,omitempty"`
	ClusterConfig      *ClusterConfig `json:"cluster_config,omitempty"`
	Durable            bool           `json:"durable"`
	InFlightProposals  int            `json:"in_flight_proposals"`
	ProposalBatches    uint64         `json:"proposal_batches,omitempty"`
	CoalescedProposals uint64         `json:"coalesced_proposals,omitempty"`
	DroppedCallbacks   int64          `json:"dropped_callbacks,omitempty"`
	StorageError       string         `json:"storage_error,omitempty"`
	HasValidLease      bool           `json:"has_valid_lease"`
	LeaseExpiresUnix   int64          `json:"lease_expires_unix_nano,omitempty"`
	ReadIndexRounds    uint64         `json:"read_index_rounds,omitempty"`
}

type proposalTicket struct {
	ctx       context.Context
	entryType LogEntryType
	key       string
	cmdBytes  []byte
	index     uint64
	term      uint64
	res       ApplyResult
	err       error
	done      chan struct{}
}

// Node is a concurrency-safe Raft consensus state machine and log replicator.
type Node struct {
	mu                  sync.Mutex
	closed              bool
	cfg                 Config
	role                Role
	term                uint64
	votedFor            string
	leaderID            string
	peers               []string
	bootstrapCfg        ClusterConfig
	clusterCfg          ClusterConfig
	reconfigInProgress  bool
	pendingReadBatch    *readIndexBatch
	readHeartbeatMu     sync.Mutex
	readRoundCount      atomic.Uint64
	propBatchMu         sync.Mutex
	propFlushRunning    bool
	pendingProposals    []*proposalTicket
	proposalBatches     atomic.Uint64
	coalescedProposals  atomic.Uint64
	applyNotifyCh       chan struct{}
	log                 []LogEntry // entries after snapshot.Metadata.LastIncludedIndex
	snapshot            Snapshot
	commitIndex         uint64
	lastApplied         uint64
	nextIndex           map[string]uint64
	matchIndex          map[string]uint64
	peerLeaseAckUnix    map[string]int64
	peerSem             map[string]chan struct{}
	leaseUntilUnix      int64
	electionElapsed     int
	heartbeatElapsed    int
	readIndexSeq        uint64
	inFlightProposals   int
	sm                  StateMachine
	defaultSM           *ReplicatedStateMachine
	applyHistory        map[uint64]ApplyResult
	storage             Storage
	ownedStorage        bool
	storageErr          error
	closeCh             chan struct{}
	bgWG                sync.WaitGroup
	cbStarted           bool
	cbCh                chan func()
	cbWG                sync.WaitGroup
	droppedCallbacks    atomic.Int64
}

// OpenNode constructs a Raft Node and, when Config.Storage or Config.DataDir is provided,
// opens and replays durable HardState, Snapshot, and WAL entries before returning.
func OpenNode(cfg Config) (*Node, error) {
	cfg = cfg.withDefaults()
	defaultSM := NewReplicatedStateMachine()
	sm := cfg.StateMachine
	if sm == nil {
		sm = defaultSM
	} else if rsm, ok := sm.(*ReplicatedStateMachine); ok {
		defaultSM = rsm
	}
	peerSet := make(map[string]struct{}, len(cfg.Peers)+1)
	if !cfg.NonVoter {
		peerSet[cfg.NodeID] = struct{}{}
	}
	for _, p := range cfg.Peers {
		p = strings.TrimSpace(p)
		if p != "" {
			peerSet[p] = struct{}{}
		}
	}
	if cfg.NonVoter {
		delete(peerSet, cfg.NodeID)
	}
	peers := make([]string, 0, len(peerSet))
	peerSem := make(map[string]chan struct{}, len(peerSet)+len(cfg.Learners)+1)
	for p := range peerSet {
		peers = append(peers, p)
		peerSem[p] = make(chan struct{}, 1)
	}
	sort.Strings(peers)
	bootstrapCfg := buildBootstrapClusterConfig(cfg, peers)
	for _, m := range bootstrapCfg.AllMembers() {
		if _, ok := peerSem[m]; !ok {
			peerSem[m] = make(chan struct{}, 1)
		}
	}

	n := &Node{
		cfg:              cfg,
		role:             RoleFollower,
		peers:            bootstrapCfg.VotingMembers(),
		bootstrapCfg:     bootstrapCfg,
		clusterCfg:       bootstrapCfg.Clone(),
		applyNotifyCh:    make(chan struct{}),
		nextIndex:        make(map[string]uint64),
		matchIndex:       make(map[string]uint64),
		peerLeaseAckUnix: make(map[string]int64),
		peerSem:          peerSem,
		sm:               sm,
		defaultSM:        defaultSM,
		applyHistory:     make(map[uint64]ApplyResult),
		closeCh:          make(chan struct{}),
	}
	n.syncTransportPeersLocked()

	st := cfg.Storage
	owned := false
	if st == nil && strings.TrimSpace(cfg.DataDir) != "" {
		ws, err := OpenWALStorage(cfg.DataDir, cfg.WALOptions)
		if err != nil {
			return nil, err
		}
		st = ws
		owned = true
	}
	if st != nil {
		n.storage = st
		n.ownedStorage = owned
		hs, snap, entries, err := st.LoadState()
		if err != nil {
			if owned {
				_ = st.Close()
			}
			return nil, err
		}
		if err := n.RestoreFromDurableState(hs, snap, entries); err != nil {
			if owned {
				_ = st.Close()
			}
			return nil, err
		}
	}
	return n, nil
}

// NewNode constructs a Raft Node. If Config.DataDir or Config.Storage fails on open,
// the error is recorded on the Node and fails closed on subsequent operations; prefer OpenNode for explicit startup error handling.
func NewNode(cfg Config) *Node {
	n, err := OpenNode(cfg)
	if err == nil {
		return n
	}
	fallbackCfg := cfg
	fallbackCfg.DataDir = ""
	fallbackCfg.Storage = nil
	n, _ = OpenNode(fallbackCfg)
	n.storageErr = err
	return n
}

// Storage returns the attached durable Storage, if any.
func (n *Node) Storage() Storage {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.storage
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
	n.syncTransportPeersLocked()
}

// Status returns an atomic snapshot of the Node's Raft consensus state.
func (n *Node) Status() NodeStatus {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	var stErr string
	if n.storageErr != nil {
		stErr = n.storageErr.Error()
	}
	return NodeStatus{
		NodeID:             n.cfg.NodeID,
		Role:               n.role,
		Term:               n.term,
		LeaderID:           n.leaderID,
		VotedFor:           n.votedFor,
		CommitIndex:        n.commitIndex,
		LastApplied:        n.lastApplied,
		LastLogIndex:       n.lastLogIndexLocked(),
		LastLogTerm:        n.lastLogTermLocked(),
		SnapshotIndex:      n.snapshot.Metadata.LastIncludedIndex,
		SnapshotTerm:       n.snapshot.Metadata.LastIncludedTerm,
		LogLength:          len(n.log),
		Peers:              append([]string(nil), n.peers...),
		Learners:           append([]string(nil), n.clusterCfg.Learners...),
		ClusterConfig:      n.clusterCfg.ClonePtr(),
		Durable:            n.storage != nil,
		InFlightProposals:  n.inFlightProposals,
		ProposalBatches:    n.proposalBatches.Load(),
		CoalescedProposals: n.coalescedProposals.Load(),
		DroppedCallbacks:   n.droppedCallbacks.Load(),
		StorageError:       stErr,
		HasValidLease:      n.hasValidLeaseLocked(now),
		LeaseExpiresUnix:   n.leaseUntilUnix,
		ReadIndexRounds:    n.readRoundCount.Load(),
	}
}

func (n *Node) ensurePeerSemLocked(peer string) chan struct{} {
	if sem, ok := n.peerSem[peer]; ok {
		return sem
	}
	sem := make(chan struct{}, 1)
	n.peerSem[peer] = sem
	return sem
}

func (n *Node) enqueueCallbackLocked(fn func()) {
	if fn == nil || n.closed {
		return
	}
	if !n.cbStarted {
		n.cbStarted = true
		n.cbCh = make(chan func(), 256)
		ch := n.cbCh
		n.cbWG.Add(1)
		go func() {
			defer n.cbWG.Done()
			for task := range ch {
				func() {
					defer func() { _ = recover() }()
					task()
				}()
			}
		}()
	}
	select {
	case n.cbCh <- fn:
	default:
		n.droppedCallbacks.Add(1)
	}
}

func (n *Node) hardStateLocked() HardState {
	return HardState{
		Term:        n.term,
		VotedFor:    n.votedFor,
		CommitIndex: n.commitIndex,
	}
}

func (n *Node) persistLocked(saveHS bool, appendEntries []LogEntry, truncateFrom uint64) error {
	if n.storageErr != nil {
		return n.storageErr
	}
	if n.storage == nil {
		return nil
	}
	var hsPtr *HardState
	if saveHS {
		hs := n.hardStateLocked()
		hsPtr = &hs
	}
	if err := n.storage.SaveState(hsPtr, appendEntries, truncateFrom); err != nil {
		n.storageErr = err
		return err
	}
	return nil
}

func (n *Node) pruneApplyHistoryLocked(upToIndex uint64) {
	keep := uint64(n.cfg.MaxApplyHistory)
	if keep < 64 {
		keep = 64
	}
	if uint64(n.cfg.MaxProposalBatchSize)*2 > keep {
		keep = uint64(n.cfg.MaxProposalBatchSize) * 2
	}
	var cutoff uint64
	if upToIndex > keep {
		cutoff = upToIndex - keep
	}
	for idx := range n.applyHistory {
		if idx <= cutoff {
			delete(n.applyHistory, idx)
		}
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
		curTerm := n.term
		n.enqueueCallbackLocked(func() {
			cb(nodeID, role, curTerm, leaderID)
		})
	}
}

func (n *Node) becomeLeaderLocked() LogEntry {
	n.transitionLocked(RoleLeader, n.term, n.cfg.NodeID)
	lastIdx := n.lastLogIndexLocked()
	nowNano := time.Now().UnixNano()
	for _, p := range n.clusterCfg.AllMembers() {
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
	if n.clusterCfg.HasQuorum(func(id string) bool { return id == n.cfg.NodeID }) {
		n.leaseUntilUnix = nowNano + int64(n.cfg.LeaseDuration)
		n.advanceCommitIndexLocked()
	}
	return noop
}

func (n *Node) advanceCommitIndexLocked() {
	if n.role == RoleLeader {
		lastIdx := n.lastLogIndexLocked()
		for idx := lastIdx; idx > n.commitIndex; idx-- {
			termAt, ok := n.termAtLocked(idx)
			if !ok {
				continue
			}
			if termAt < n.term {
				break
			}
			if termAt != n.term {
				continue
			}
			if n.clusterCfg.HasQuorum(func(id string) bool {
				if id == n.cfg.NodeID {
					return lastIdx >= idx
				}
				return n.matchIndex[id] >= idx
			}) {
				n.commitIndex = idx
				break
			}
		}
	}
	n.applyCommittedLocked()
}

func (n *Node) applyCommittedLocked() {
	prevApplied := n.lastApplied
	maxHist := uint64(n.cfg.MaxApplyHistory)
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
		if maxHist > 0 && nextIdx > maxHist {
			delete(n.applyHistory, nextIdx-maxHist)
		}
		if n.cfg.OnCommit != nil {
			cb := n.cfg.OnCommit
			nodeID := n.cfg.NodeID
			entCopy := entry
			resCopy := res
			n.enqueueCallbackLocked(func() {
				cb(nodeID, entCopy, resCopy)
			})
		}
	}
	if n.lastApplied != prevApplied && n.applyNotifyCh != nil {
		close(n.applyNotifyCh)
		n.applyNotifyCh = make(chan struct{})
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
	if n.storageErr != nil {
		err := n.storageErr
		n.mu.Unlock()
		return err
	}
	if n.role == RoleLeader {
		n.heartbeatElapsed++
		if n.heartbeatElapsed >= n.cfg.HeartbeatTick {
			n.heartbeatElapsed = 0
			n.mu.Unlock()
			_, _ = n.BroadcastAppendEntries(ctx)
			n.completeCommittedJointConfigIfNeeded(ctx)
			return nil
		}
		n.mu.Unlock()
		return nil
	}
	if !n.clusterCfg.IsVoter(n.cfg.NodeID) {
		n.electionElapsed = 0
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
	if n.storageErr != nil {
		err := n.storageErr
		n.mu.Unlock()
		return err
	}
	if !n.clusterCfg.IsVoter(n.cfg.NodeID) {
		n.mu.Unlock()
		return ErrLearnerCannotCampaign
	}
	if n.clusterCfg.HasQuorum(func(id string) bool { return id == n.cfg.NodeID }) {
		n.term++
		n.votedFor = n.cfg.NodeID
		noop := n.becomeLeaderLocked()
		if err := n.persistLocked(true, []LogEntry{noop}, 0); err != nil {
			n.mu.Unlock()
			return err
		}
		hasRemotes := len(n.clusterCfg.AllMembers()) > 1
		tr := n.cfg.Transport
		n.mu.Unlock()
		if hasRemotes && tr != nil {
			_, _ = n.BroadcastAppendEntries(ctx)
		}
		n.completeCommittedJointConfigIfNeeded(ctx)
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
	if ctx == nil {
		ctx = context.Background()
	}
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return false, ErrNodeClosed
	}
	if n.storageErr != nil {
		err := n.storageErr
		n.mu.Unlock()
		return false, err
	}
	if !n.clusterCfg.IsVoter(n.cfg.NodeID) {
		n.mu.Unlock()
		return false, ErrLearnerCannotCampaign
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
		if err := n.persistLocked(true, nil, 0); err != nil {
			n.mu.Unlock()
			return false, err
		}
	}
	req := RequestVoteRequest{
		Term:         reqTerm,
		CandidateID:  n.cfg.NodeID,
		LastLogIndex: n.lastLogIndexLocked(),
		LastLogTerm:  n.lastLogTermLocked(),
		PreVote:      preVote,
	}
	cfgSnap := n.clusterCfg.Clone()
	peers := cfgSnap.VotingMembers()
	tr := n.cfg.Transport
	rpcTimeout := n.cfg.RPCTimeout
	n.mu.Unlock()

	grantedVoters := make(map[string]bool, len(peers))
	grantedVoters[req.CandidateID] = true
	if cfgSnap.HasQuorum(func(id string) bool { return grantedVoters[id] }) {
		if !preVote {
			n.mu.Lock()
			if n.role == RoleCandidate && n.term == reqTerm {
				noop := n.becomeLeaderLocked()
				if err := n.persistLocked(true, []LogEntry{noop}, 0); err != nil {
					n.mu.Unlock()
					return false, err
				}
			}
			n.mu.Unlock()
			n.completeCommittedJointConfigIfNeeded(ctx)
		}
		return true, nil
	}
	if tr == nil {
		return false, ErrQuorumUnreachable
	}

	type voteRes struct {
		peer string
		resp RequestVoteResponse
		err  error
	}
	remoteCount := 0
	for _, p := range peers {
		if p != req.CandidateID {
			remoteCount++
		}
	}
	roundCtx, cancelRound := context.WithCancel(ctx)
	defer cancelRound()

	resCh := make(chan voteRes, remoteCount)
	for _, peer := range peers {
		if peer == req.CandidateID {
			continue
		}
		peer := peer
		go func() {
			pCtx, pCancel := context.WithTimeout(roundCtx, rpcTimeout)
			defer pCancel()
			resp, err := tr.SendRequestVote(pCtx, peer, req)
			resCh <- voteRes{peer: peer, resp: resp, err: err}
		}()
	}

	for i := 0; i < remoteCount; i++ {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case vr := <-resCh:
			if vr.err != nil {
				continue
			}
			n.mu.Lock()
			if vr.resp.Term > reqTerm {
				n.transitionLocked(RoleFollower, vr.resp.Term, "")
				_ = n.persistLocked(true, nil, 0)
				n.mu.Unlock()
				return false, nil
			}
			if vr.resp.VoteGranted && vr.resp.Term == reqTerm {
				voterID := vr.resp.From
				if voterID == "" {
					voterID = vr.peer
				}
				grantedVoters[voterID] = true
				if n.clusterCfg.HasQuorum(func(id string) bool { return grantedVoters[id] }) {
					if !preVote && n.role == RoleCandidate && n.term == reqTerm {
						noop := n.becomeLeaderLocked()
						if err := n.persistLocked(true, []LogEntry{noop}, 0); err != nil {
							n.mu.Unlock()
							return false, err
						}
						n.mu.Unlock()
						cancelRound()
						// Replicate initial leader noop entry immediately
						_, _ = n.BroadcastAppendEntries(ctx)
						n.completeCommittedJointConfigIfNeeded(ctx)
						return true, nil
					}
					n.mu.Unlock()
					cancelRound()
					return true, nil
				}
			}
			n.mu.Unlock()
		}
	}

	n.mu.Lock()
	won := n.clusterCfg.HasQuorum(func(id string) bool { return grantedVoters[id] })
	n.mu.Unlock()
	return won, nil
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
	if n.closed || n.storageErr != nil {
		return resp
	}
	if n.clusterCfg.Index > 0 && n.clusterCfg.IsLearner(n.cfg.NodeID) {
		return resp
	}
	if req.Term < n.term {
		return resp
	}
	hsChanged := false
	if !req.PreVote && req.Term > n.term {
		n.transitionLocked(RoleFollower, req.Term, "")
		resp.Term = n.term
		hsChanged = true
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

	prevVotedFor := n.votedFor
	if (n.votedFor == "" || n.votedFor == req.CandidateID) && upToDate {
		if n.votedFor != req.CandidateID {
			n.votedFor = req.CandidateID
			hsChanged = true
		}
		if hsChanged {
			if err := n.persistLocked(true, nil, 0); err != nil {
				n.votedFor = prevVotedFor
				resp.VoteGranted = false
				return resp
			}
		}
		n.electionElapsed = 0
		resp.VoteGranted = true
		resp.Term = n.term
		return resp
	}
	if hsChanged {
		if err := n.persistLocked(true, nil, 0); err != nil {
			resp.VoteGranted = false
			return resp
		}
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
	if n.closed || n.storageErr != nil {
		return resp
	}
	if req.Term < n.term {
		return resp
	}
	hsChanged := false
	if req.Term > n.term {
		hsChanged = true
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
			if hsChanged {
				if err := n.persistLocked(true, nil, 0); err != nil {
					return resp
				}
			}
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
		if hsChanged {
			_ = n.persistLocked(true, nil, 0)
		}
		resp.Success = false
		resp.ConflictIndex = n.lastLogIndexLocked() + 1
		return resp
	}
	if prevTerm != req.PrevLogTerm {
		if hsChanged {
			_ = n.persistLocked(true, nil, 0)
		}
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
	var truncateFrom uint64
	var appended []LogEntry
	for i, entry := range req.Entries {
		existingTerm, exists := n.termAtLocked(entry.Index)
		if exists && existingTerm != entry.Term {
			cutOffset := int(entry.Index - snapIdx - 1)
			if cutOffset >= 0 && cutOffset < len(n.log) {
				n.log = n.log[:cutOffset]
				if truncateFrom == 0 || entry.Index < truncateFrom {
					truncateFrom = entry.Index
				}
			}
		}
		if _, existsAfter := n.termAtLocked(entry.Index); !existsAfter {
			for _, rem := range req.Entries[i:] {
				cloned := cloneLogEntry(rem)
				n.log = append(n.log, cloned)
				appended = append(appended, cloned)
			}
			break
		}
	}

	if len(appended) > 0 || truncateFrom > 0 {
		n.recomputeClusterConfigLocked()
	}

	newCommit := n.commitIndex
	if req.LeaderCommit > newCommit {
		lastNew := n.lastLogIndexLocked()
		if req.LeaderCommit < lastNew {
			newCommit = req.LeaderCommit
		} else {
			newCommit = lastNew
		}
		if newCommit != n.commitIndex {
			n.commitIndex = newCommit
			hsChanged = true
		}
	}

	if hsChanged || len(appended) > 0 || truncateFrom > 0 {
		if err := n.persistLocked(hsChanged, appended, truncateFrom); err != nil {
			resp.Success = false
			return resp
		}
	}
	if n.lastApplied < n.commitIndex {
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
	if n.closed || n.storageErr != nil {
		return resp
	}
	if req.Term < n.term {
		return resp
	}
	hsChanged := req.Term > n.term
	if req.Term > n.term || n.role != RoleFollower {
		n.transitionLocked(RoleFollower, req.Term, req.LeaderID)
	}
	resp.Term = n.term

	if req.LastIncludedIndex <= n.commitIndex || req.LastIncludedIndex <= n.snapshot.Metadata.LastIncludedIndex {
		if hsChanged {
			if err := n.persistLocked(true, nil, 0); err != nil {
				return resp
			}
		}
		resp.Success = true
		resp.MatchIndex = n.lastLogIndexLocked()
		return resp
	}

	if err := n.sm.Restore(req.Data); err != nil {
		return resp
	}

	// Retain any log entries after req.LastIncludedIndex
	var retained []LogEntry
	for _, entry := range n.log {
		if entry.Index > req.LastIncludedIndex {
			retained = append(retained, cloneLogEntry(entry))
		}
	}
	newSnap := Snapshot{
		Metadata: SnapshotMetadata{
			LastIncludedIndex: req.LastIncludedIndex,
			LastIncludedTerm:  req.LastIncludedTerm,
			Peers:             append([]string(nil), req.Peers...),
			ClusterConfig:     req.ClusterConfig.ClonePtr(),
			CreatedAtUnixNano: time.Now().UnixNano(),
		},
		Data: append([]byte(nil), req.Data...),
	}
	if n.commitIndex < req.LastIncludedIndex {
		n.commitIndex = req.LastIncludedIndex
	}
	if n.lastApplied < req.LastIncludedIndex {
		n.lastApplied = req.LastIncludedIndex
	}
	if n.storage != nil {
		if err := n.storage.SaveSnapshot(n.hardStateLocked(), newSnap, retained); err != nil {
			n.storageErr = err
			return resp
		}
	}
	n.log = retained
	n.snapshot = newSnap
	n.recomputeClusterConfigLocked()
	n.pruneApplyHistoryLocked(req.LastIncludedIndex)
	if n.applyNotifyCh != nil {
		close(n.applyNotifyCh)
		n.applyNotifyCh = make(chan struct{})
	}

	resp.Success = true
	resp.MatchIndex = n.lastLogIndexLocked()
	return resp
}

// BroadcastAppendEntries replicates log entries (or sends heartbeats / InstallSnapshot) to all reachable followers
// and returns true if a majority quorum acknowledged the round.
func (n *Node) BroadcastAppendEntries(ctx context.Context) (bool, error) {
	return n.broadcastRound(ctx, 0, true)
}

func (n *Node) replicateToSinglePeer(ctx context.Context, tr Transport, selfID, peer string, readSeq uint64, leaseDur time.Duration, sentAt int64) (acked bool, higherTerm uint64) {
	sendSnapshotIfNeeded := func() (done bool, ht uint64) {
		n.mu.Lock()
		if n.closed || n.role != RoleLeader {
			n.mu.Unlock()
			return true, 0
		}
		nextIdx := n.nextIndex[peer]
		if nextIdx == 0 {
			nextIdx = n.lastLogIndexLocked() + 1
		}
		snapIdx := n.snapshot.Metadata.LastIncludedIndex
		if nextIdx > snapIdx {
			n.mu.Unlock()
			return false, 0
		}
		snapReq := InstallSnapshotRequest{
			Term:              n.term,
			LeaderID:          selfID,
			LastIncludedIndex: n.snapshot.Metadata.LastIncludedIndex,
			LastIncludedTerm:  n.snapshot.Metadata.LastIncludedTerm,
			Peers:             append([]string(nil), n.snapshot.Metadata.Peers...),
			ClusterConfig:     n.snapshot.Metadata.ClusterConfig.ClonePtr(),
			Data:              append([]byte(nil), n.snapshot.Data...),
		}
		if len(snapReq.Peers) == 0 {
			snapReq.Peers = append([]string(nil), n.peers...)
		}
		n.mu.Unlock()

		snapResp, err := tr.SendInstallSnapshot(ctx, peer, snapReq)
		if err != nil {
			return true, 0
		}
		n.mu.Lock()
		if snapResp.Term > n.term {
			ht := snapResp.Term
			n.transitionLocked(RoleFollower, ht, "")
			_ = n.persistLocked(true, nil, 0)
			n.mu.Unlock()
			return true, ht
		}
		if snapResp.Success {
			if snapResp.MatchIndex > n.matchIndex[peer] {
				n.matchIndex[peer] = snapResp.MatchIndex
			}
			n.nextIndex[peer] = n.matchIndex[peer] + 1
			n.peerLeaseAckUnix[peer] = sentAt
			acked = true
		}
		n.mu.Unlock()
		return false, 0
	}

	if done, ht := sendSnapshotIfNeeded(); done || ht > 0 {
		return acked, ht
	}

	for attempt := 0; attempt < 3; attempt++ {
		n.mu.Lock()
		if n.closed || n.role != RoleLeader {
			n.mu.Unlock()
			return acked, 0
		}
		nextIdx := n.nextIndex[peer]
		if nextIdx == 0 {
			nextIdx = n.lastLogIndexLocked() + 1
		}
		needSnap := nextIdx <= n.snapshot.Metadata.LastIncludedIndex
		if needSnap {
			n.mu.Unlock()
			if done, ht := sendSnapshotIfNeeded(); done || ht > 0 {
				return acked, ht
			}
			n.mu.Lock()
			if n.closed || n.role != RoleLeader {
				n.mu.Unlock()
				return acked, 0
			}
			nextIdx = n.nextIndex[peer]
			if nextIdx <= n.snapshot.Metadata.LastIncludedIndex {
				nextIdx = n.snapshot.Metadata.LastIncludedIndex + 1
			}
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
			ht := resp.Term
			n.transitionLocked(RoleFollower, ht, "")
			_ = n.persistLocked(true, nil, 0)
			n.mu.Unlock()
			return false, ht
		}
		if resp.Success {
			if resp.MatchIndex > n.matchIndex[peer] {
				n.matchIndex[peer] = resp.MatchIndex
			}
			n.nextIndex[peer] = n.matchIndex[peer] + 1
			n.peerLeaseAckUnix[peer] = sentAt
			acked = true
			n.mu.Unlock()
			break
		}
		if resp.ConflictIndex > 0 {
			n.nextIndex[peer] = resp.ConflictIndex
		} else if n.nextIndex[peer] > 1 {
			n.nextIndex[peer]--
		}
		n.mu.Unlock()
	}
	return acked, 0
}

func (n *Node) newNodeBoundContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	pCtx, cancel := context.WithTimeout(context.Background(), timeout)
	stopWatch := make(chan struct{})
	var once sync.Once
	go func() {
		select {
		case <-n.closeCh:
			cancel()
		case <-pCtx.Done():
		case <-stopWatch:
		}
	}()
	return pCtx, func() {
		once.Do(func() { close(stopWatch) })
		cancel()
	}
}

func (n *Node) broadcastRound(ctx context.Context, readSeq uint64, waitAll bool) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return false, ErrNodeClosed
	}
	if n.storageErr != nil {
		err := n.storageErr
		n.mu.Unlock()
		return false, err
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return false, ErrNotLeader
	}
	cfgSnap := n.clusterCfg.Clone()
	allMembers := cfgSnap.AllMembers()
	selfID := n.cfg.NodeID
	tr := n.cfg.Transport
	leaseDur := n.cfg.LeaseDuration
	rpcTimeout := n.cfg.RPCTimeout
	sentAt := time.Now().UnixNano()
	n.peerLeaseAckUnix[selfID] = sentAt

	if len(allMembers) == 1 && allMembers[0] == selfID && cfgSnap.HasQuorum(func(id string) bool { return id == selfID }) {
		prevCommit := n.commitIndex
		n.leaseUntilUnix = sentAt + int64(leaseDur)
		n.advanceCommitIndexLocked()
		if n.commitIndex != prevCommit {
			if err := n.persistLocked(true, nil, 0); err != nil {
				n.mu.Unlock()
				return false, err
			}
		}
		if n.cfg.SnapshotThreshold > 0 && len(n.log) >= n.cfg.SnapshotThreshold {
			_, _ = n.takeSnapshotLocked(n.cfg.TrailingLogsOnSnapshot)
		}
		n.mu.Unlock()
		return true, nil
	}

	type peerDispatch struct {
		peer  string
		sem   chan struct{}
		fresh bool
	}
	dispatches := make([]peerDispatch, 0, len(allMembers))
	freshCount := 0
	for _, peer := range allMembers {
		if peer == selfID {
			continue
		}
		sem := n.ensurePeerSemLocked(peer)
		fresh := false
		select {
		case sem <- struct{}{}:
			fresh = true
			freshCount++
		default:
		}
		dispatches = append(dispatches, peerDispatch{peer: peer, sem: sem, fresh: fresh})
	}
	n.bgWG.Add(len(dispatches))
	n.mu.Unlock()

	if tr == nil {
		for _, d := range dispatches {
			if d.fresh {
				<-d.sem
			}
			n.bgWG.Done()
		}
		if cfgSnap.HasQuorum(func(id string) bool { return id == selfID }) {
			return true, nil
		}
		return false, ErrQuorumUnreachable
	}

	type peerReplResult struct {
		peer       string
		acked      bool
		higherTerm uint64
		fresh      bool
	}
	roundDone := make(chan struct{})
	var closeRoundOnce sync.Once
	finishRound := func() { closeRoundOnce.Do(func() { close(roundDone) }) }
	defer finishRound()

	resCh := make(chan peerReplResult, len(dispatches))
	for _, d := range dispatches {
		d := d
		go func() {
			defer n.bgWG.Done()
			if !d.fresh {
				select {
				case d.sem <- struct{}{}:
				case <-roundDone:
					resCh <- peerReplResult{peer: d.peer, fresh: false}
					return
				case <-ctx.Done():
					resCh <- peerReplResult{peer: d.peer, fresh: false}
					return
				case <-n.closeCh:
					resCh <- peerReplResult{peer: d.peer, fresh: false}
					return
				}
			}
			defer func() { <-d.sem }()
			pCtx, pCancel := n.newNodeBoundContext(rpcTimeout)
			defer pCancel()
			acked, ht := n.replicateToSinglePeer(pCtx, tr, selfID, d.peer, readSeq, leaseDur, sentAt)
			resCh <- peerReplResult{peer: d.peer, acked: acked, higherTerm: ht, fresh: d.fresh}
		}()
	}

	ackedSet := make(map[string]bool, len(allMembers)+1)
	ackedSet[selfID] = true
	hasQuorum := func() bool {
		return cfgSnap.HasQuorum(func(id string) bool { return ackedSet[id] })
	}
	ackedPeers := make([]string, 0, len(dispatches))
	received := 0
	freshDone := 0
	var coalesceCh <-chan time.Time
	var coalesceTimer *time.Timer
	defer func() {
		if coalesceTimer != nil {
			coalesceTimer.Stop()
		}
	}()

	for received < len(dispatches) {
		quorumMet := hasQuorum()
		if !waitAll && quorumMet && freshDone >= freshCount {
			break
		}
		if !waitAll && quorumMet && coalesceTimer == nil {
			coalesceTimer = time.NewTimer(150 * time.Microsecond)
			coalesceCh = coalesceTimer.C
		}
		select {
		case <-ctx.Done():
			if hasQuorum() {
				goto commitPhase
			}
			return false, ctx.Err()
		case <-n.closeCh:
			return false, ErrNodeClosed
		case <-coalesceCh:
			goto commitPhase
		case r := <-resCh:
			received++
			if r.fresh {
				freshDone++
			}
			if r.higherTerm > 0 {
				return false, ErrNotLeader
			}
			if r.acked {
				ackedSet[r.peer] = true
				ackedPeers = append(ackedPeers, r.peer)
			}
		}
	}

commitPhase:
	// Drain any already-buffered fast peer completions without blocking
	for {
		select {
		case r := <-resCh:
			received++
			if r.higherTerm > 0 {
				return false, ErrNotLeader
			}
			if r.acked {
				ackedSet[r.peer] = true
				ackedPeers = append(ackedPeers, r.peer)
			}
		default:
			goto finalizePhase
		}
	}

finalizePhase:
	finishRound()

	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return false, ErrNodeClosed
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return false, ErrNotLeader
	}
	if !n.clusterCfg.HasQuorum(func(id string) bool { return ackedSet[id] }) {
		n.mu.Unlock()
		return false, ErrQuorumUnreachable
	}

	prevCommit := n.commitIndex
	if n.clusterCfg.IsVoter(selfID) {
		n.leaseUntilUnix = sentAt + int64(leaseDur)
	} else {
		n.leaseUntilUnix = 0
	}
	n.advanceCommitIndexLocked()
	commitChanged := n.commitIndex != prevCommit
	if commitChanged {
		if err := n.persistLocked(true, nil, 0); err != nil {
			n.mu.Unlock()
			return false, err
		}
	}

	// Build lightweight commit-index notifications for responsive followers concurrently
	type commitNotice struct {
		peer string
		sem  chan struct{}
		req  AppendEntriesRequest
	}
	var notices []commitNotice
	if len(ackedPeers) > 0 && tr != nil {
		commitTerm := n.term
		leaderCommit := n.commitIndex
		for _, peer := range ackedPeers {
			prevIdx := n.matchIndex[peer]
			prevTerm, ok := n.termAtLocked(prevIdx)
			if !ok {
				continue
			}
			sem := n.ensurePeerSemLocked(peer)
			notices = append(notices, commitNotice{
				peer: peer,
				sem:  sem,
				req: AppendEntriesRequest{
					Term:           commitTerm,
					LeaderID:       selfID,
					PrevLogIndex:   prevIdx,
					PrevLogTerm:    prevTerm,
					LeaderCommit:   leaderCommit,
					SentAtUnixNano: sentAt,
				},
			})
		}
	}
	if n.cfg.SnapshotThreshold > 0 && len(n.log) >= n.cfg.SnapshotThreshold {
		_, _ = n.takeSnapshotLocked(n.cfg.TrailingLogsOnSnapshot)
	}
	n.mu.Unlock()

	if len(notices) > 0 {
		var cwg sync.WaitGroup
		for _, cn := range notices {
			select {
			case cn.sem <- struct{}{}:
				cwg.Add(1)
				cn := cn
				go func() {
					defer cwg.Done()
					defer func() { <-cn.sem }()
					cCtx, cCancel := context.WithTimeout(ctx, rpcTimeout)
					defer cCancel()
					_, _ = tr.SendAppendEntries(cCtx, cn.peer, cn.req)
				}()
			default:
			}
		}
		cwg.Wait()
	}

	return true, nil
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

// ProposeBatch appends a slice of CommandOps to the leader's log in a single atomic binary WAL frame
// and replicates them across a majority quorum in a single AppendEntries round.
func (n *Node) ProposeBatch(ctx context.Context, ops []CommandOp) ([]ApplyResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ops) == 0 {
		return nil, nil
	}

	rawItems := make([][]byte, len(ops))
	entryTypes := make([]LogEntryType, len(ops))
	for i := range ops {
		raw, err := json.Marshal(ops[i])
		if err != nil {
			return nil, err
		}
		rawItems[i] = raw
		if strings.HasPrefix(ops[i].Op, "lock_") {
			entryTypes[i] = EntryLock
		} else {
			entryTypes[i] = EntryCommand
		}
	}

	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil, ErrNodeClosed
	}
	if n.storageErr != nil {
		err := n.storageErr
		n.mu.Unlock()
		return nil, err
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return nil, ErrNotLeader
	}
	if n.inFlightProposals+len(ops) > n.cfg.MaxInFlightProposals {
		n.mu.Unlock()
		return nil, ErrOverloaded
	}
	n.inFlightProposals += len(ops)
	defer func() {
		n.mu.Lock()
		if n.inFlightProposals >= len(ops) {
			n.inFlightProposals -= len(ops)
		} else {
			n.inFlightProposals = 0
		}
		n.mu.Unlock()
	}()
	n.mu.Unlock()

	tickets := make([]*proposalTicket, len(ops))
	for i := range ops {
		tickets[i] = &proposalTicket{
			ctx:       ctx,
			entryType: entryTypes[i],
			key:       ops[i].Key,
			cmdBytes:  rawItems[i],
		}
	}
	n.executeProposalWave(tickets)

	results := make([]ApplyResult, len(ops))
	var firstErr error
	for i, t := range tickets {
		results[i] = t.res
		if t.err != nil && firstErr == nil {
			firstErr = t.err
		}
	}
	return results, firstErr
}

func mapApplyResultError(res ApplyResult) error {
	if res.Error == "" {
		return nil
	}
	if strings.Contains(res.Error, ErrLockHeld.Error()) {
		return ErrLockHeld
	}
	if strings.Contains(res.Error, ErrStaleFencingToken.Error()) {
		return ErrStaleFencingToken
	}
	return errors.New(res.Error)
}

// ProposeRaw appends raw command bytes to the leader's log and commits across a majority quorum.
// Concurrent callers automatically coalesce via work-conserving leader-follower batching into a single
// binary WAL write + fsync + quorum replication round unless Config.DisableProposalBatching is true.
// If an entry is durably appended to the leader's log before replication times out or loses quorum,
// ProposeRaw returns *UncertainProposalError (matching ErrProposalOutcomeUnknown and the underlying cause).
func (n *Node) ProposeRaw(ctx context.Context, entryType LogEntryType, key string, cmdBytes []byte) (ApplyResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ApplyResult{}, err
	}

	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return ApplyResult{}, ErrNodeClosed
	}
	if n.storageErr != nil {
		err := n.storageErr
		n.mu.Unlock()
		return ApplyResult{}, err
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		return ApplyResult{}, ErrNotLeader
	}
	if n.inFlightProposals >= n.cfg.MaxInFlightProposals {
		n.mu.Unlock()
		return ApplyResult{}, ErrOverloaded
	}
	n.inFlightProposals++
	batchDisabled := n.cfg.DisableProposalBatching
	maxBatch := n.cfg.MaxProposalBatchSize
	n.mu.Unlock()

	defer func() {
		n.mu.Lock()
		if n.inFlightProposals > 0 {
			n.inFlightProposals--
		}
		n.mu.Unlock()
	}()

	cmdCopy := append([]byte(nil), cmdBytes...)

	if batchDisabled || maxBatch <= 1 {
		single := &proposalTicket{
			ctx:       ctx,
			entryType: entryType,
			key:       key,
			cmdBytes:  cmdCopy,
		}
		n.executeProposalWave([]*proposalTicket{single})
		return single.res, single.err
	}

	n.propBatchMu.Lock()
	if !n.propFlushRunning {
		// Uncontended fast path: become wave leader inline with 0 channel or goroutine allocations.
		n.propFlushRunning = true
		wave := n.popPendingProposalWaveLocked(maxBatch - 1)
		n.propBatchMu.Unlock()

		selfTicket := proposalTicket{
			ctx:       ctx,
			entryType: entryType,
			key:       key,
			cmdBytes:  cmdCopy,
		}
		var fullWave []*proposalTicket
		if len(wave) == 0 {
			var inlineArr [1]*proposalTicket
			inlineArr[0] = &selfTicket
			fullWave = inlineArr[:]
		} else {
			fullWave = make([]*proposalTicket, 0, 1+len(wave))
			fullWave = append(fullWave, &selfTicket)
			fullWave = append(fullWave, wave...)
		}

		n.executeProposalWave(fullWave)
		for _, follower := range wave {
			close(follower.done)
		}

		n.drainProposalWaves(maxBatch)
		return selfTicket.res, selfTicket.err
	}

	ticket := &proposalTicket{
		ctx:       ctx,
		entryType: entryType,
		key:       key,
		cmdBytes:  cmdCopy,
		done:      make(chan struct{}),
	}
	n.pendingProposals = append(n.pendingProposals, ticket)
	n.propBatchMu.Unlock()

	select {
	case <-ticket.done:
		return ticket.res, ticket.err
	case <-ctx.Done():
		// Check whether a wave has already claimed this ticket. If still unclaimed in pendingProposals,
		// remove it cleanly before log append so pre-append cancellation causes zero side effects.
		n.propBatchMu.Lock()
		removed := false
		for i, cand := range n.pendingProposals {
			if cand == ticket {
				copy(n.pendingProposals[i:], n.pendingProposals[i+1:])
				n.pendingProposals[len(n.pendingProposals)-1] = nil
				n.pendingProposals = n.pendingProposals[:len(n.pendingProposals)-1]
				removed = true
				break
			}
		}
		n.propBatchMu.Unlock()
		if removed {
			return ApplyResult{}, ctx.Err()
		}
		<-ticket.done
		return ticket.res, ticket.err
	}
}

func (n *Node) popPendingProposalWaveLocked(limit int) []*proposalTicket {
	if limit <= 0 || len(n.pendingProposals) == 0 {
		return nil
	}
	var wave []*proposalTicket
	readIdx := 0
	for readIdx < len(n.pendingProposals) && len(wave) < limit {
		t := n.pendingProposals[readIdx]
		n.pendingProposals[readIdx] = nil
		readIdx++
		if err := t.ctx.Err(); err != nil {
			t.err = err
			close(t.done)
			continue
		}
		wave = append(wave, t)
	}
	if readIdx >= len(n.pendingProposals) {
		n.pendingProposals = n.pendingProposals[:0]
	} else {
		rem := len(n.pendingProposals) - readIdx
		copy(n.pendingProposals[:rem], n.pendingProposals[readIdx:])
		for k := rem; k < len(n.pendingProposals); k++ {
			n.pendingProposals[k] = nil
		}
		n.pendingProposals = n.pendingProposals[:rem]
	}
	return wave
}

func (n *Node) drainProposalWaves(maxBatch int) {
	for {
		n.propBatchMu.Lock()
		wave := n.popPendingProposalWaveLocked(maxBatch)
		if len(wave) == 0 {
			if len(n.pendingProposals) == 0 {
				n.propFlushRunning = false
				n.propBatchMu.Unlock()
				return
			}
			n.propBatchMu.Unlock()
			continue
		}
		n.propBatchMu.Unlock()

		n.executeProposalWave(wave)
		for _, t := range wave {
			close(t.done)
		}
	}
}

func (n *Node) executeProposalWave(wave []*proposalTicket) {
	if len(wave) == 0 {
		return
	}

	failPreAppend := func(err error) {
		for _, t := range wave {
			if t.err == nil {
				t.err = err
			}
		}
	}

	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		failPreAppend(ErrNodeClosed)
		return
	}
	if n.storageErr != nil {
		err := n.storageErr
		n.mu.Unlock()
		failPreAppend(err)
		return
	}
	if n.role != RoleLeader {
		n.mu.Unlock()
		failPreAppend(ErrNotLeader)
		return
	}

	nowNano := time.Now().UnixNano()
	entryTerm := n.term
	prevLogLen := len(n.log)
	prevMatch := n.matchIndex[n.cfg.NodeID]
	prevNext := n.nextIndex[n.cfg.NodeID]
	baseIdx := n.lastLogIndexLocked()

	batchEntries := make([]LogEntry, 0, len(wave))
	activeTickets := make([]*proposalTicket, 0, len(wave))
	for _, t := range wave {
		if cErr := t.ctx.Err(); cErr != nil {
			t.err = cErr
			continue
		}
		baseIdx++
		t.index = baseIdx
		t.term = entryTerm
		entry := LogEntry{
			Index:             baseIdx,
			Term:              entryTerm,
			Type:              t.entryType,
			Key:               t.key,
			Command:           t.cmdBytes,
			TimestampUnixNano: nowNano,
		}
		n.log = append(n.log, entry)
		batchEntries = append(batchEntries, entry)
		activeTickets = append(activeTickets, t)
	}

	if len(batchEntries) == 0 {
		n.mu.Unlock()
		return
	}

	lastIdx := batchEntries[len(batchEntries)-1].Index
	n.matchIndex[n.cfg.NodeID] = lastIdx
	n.nextIndex[n.cfg.NodeID] = lastIdx + 1

	if err := n.persistLocked(false, batchEntries, 0); err != nil {
		// Pre-broadcast local storage sync failed: roll back in-memory appends so commit is impossible.
		n.log = n.log[:prevLogLen]
		n.matchIndex[n.cfg.NodeID] = prevMatch
		n.nextIndex[n.cfg.NodeID] = prevNext
		n.mu.Unlock()
		for _, t := range activeTickets {
			t.err = err
		}
		return
	}
	n.mu.Unlock()

	if len(activeTickets) > 1 {
		n.proposalBatches.Add(1)
		n.coalescedProposals.Add(uint64(len(activeTickets)))
	}

	roundCtx := activeTickets[0].ctx
	var roundCancel context.CancelFunc
	if len(activeTickets) > 1 {
		// Keep the shared broadcast round alive until every ticket in the wave cancels or finishes.
		var wCtx context.Context
		wCtx, roundCancel = context.WithCancel(context.Background())
		doneWave := make(chan struct{})
		go func() {
			for _, t := range activeTickets {
				select {
				case <-doneWave:
					return
				case <-t.ctx.Done():
				}
			}
			roundCancel()
		}()
		defer func() {
			close(doneWave)
			roundCancel()
		}()
		roundCtx = wCtx
	}

	ok, bErr := n.broadcastRound(roundCtx, 0, false)

	n.mu.Lock()
	defer n.mu.Unlock()
	for _, t := range activeTickets {
		if n.commitIndex < t.index {
			cause := bErr
			if cErr := t.ctx.Err(); cErr != nil {
				cause = cErr
			} else if cause == nil || ok {
				cause = ErrQuorumUnreachable
			}
			t.err = &UncertainProposalError{Index: t.index, Term: t.term, Cause: cause}
			continue
		}
		res := n.applyHistory[t.index]
		t.res = res
		t.err = mapApplyResultError(res)
	}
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
// It ensures the leader has committed an entry in its current term, confirms leadership via a
// coalesced quorum heartbeat round (or active lease when LeaseReadEnabled is explicitly set),
// waits until lastApplied >= readIndex, and returns readIndex with 0 WAL disk writes.
func (n *Node) ReadIndex(ctx context.Context) (uint64, error) {
	return n.readIndexImpl(ctx, false)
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
	cfgAtSnap := n.clusterConfigAtOrBeforeLocked(targetIdx)
	var remaining []LogEntry
	for _, entry := range n.log {
		if entry.Index > targetIdx {
			remaining = append(remaining, cloneLogEntry(entry))
		}
	}
	newSnap := Snapshot{
		Metadata: SnapshotMetadata{
			LastIncludedIndex: targetIdx,
			LastIncludedTerm:  targetTerm,
			Peers:             cfgAtSnap.VotingMembers(),
			ClusterConfig:     cfgAtSnap.ClonePtr(),
			CreatedAtUnixNano: time.Now().UnixNano(),
		},
		Data: data,
	}
	if n.storage != nil {
		if err := n.storage.SaveSnapshot(n.hardStateLocked(), newSnap, remaining); err != nil {
			n.storageErr = err
			return Snapshot{}, err
		}
	}
	n.log = remaining
	n.snapshot = newSnap
	n.recomputeClusterConfigLocked()
	n.pruneApplyHistoryLocked(targetIdx)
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
			ClusterConfig:     n.snapshot.Metadata.ClusterConfig.ClonePtr(),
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
	if snap.Metadata.LastIncludedIndex > 0 || len(snap.Data) > 0 || snap.Metadata.ClusterConfig != nil {
		if err := n.sm.Restore(snap.Data); err != nil {
			return err
		}
		n.snapshot = Snapshot{
			Metadata: SnapshotMetadata{
				LastIncludedIndex: snap.Metadata.LastIncludedIndex,
				LastIncludedTerm:  snap.Metadata.LastIncludedTerm,
				Peers:             append([]string(nil), snap.Metadata.Peers...),
				ClusterConfig:     snap.Metadata.ClusterConfig.ClonePtr(),
				CreatedAtUnixNano: snap.Metadata.CreatedAtUnixNano,
			},
			Data: append([]byte(nil), snap.Data...),
		}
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
	n.recomputeClusterConfigLocked()
	n.applyCommittedLocked()
	return nil
}

// Close stops the Raft Node, cancels in-flight replication goroutines, drains callback workers,
// and closes owned durable storage.
func (n *Node) Close() error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	n.closed = true
	closeCh := n.closeCh
	cbStarted := n.cbStarted
	cbCh := n.cbCh
	st := n.storage
	owned := n.ownedStorage
	n.mu.Unlock()

	if closeCh != nil {
		close(closeCh)
	}
	n.bgWG.Wait()

	if cbStarted && cbCh != nil {
		close(cbCh)
		n.cbWG.Wait()
	}

	if owned && st != nil {
		return st.Close()
	}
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

// OpenDurableCluster opens or recovers a multi-node Raft cluster backed by per-node WALStorage directories under rootDir.
func OpenDurableCluster(rootDir string, nodeIDs []string, baseCfg Config) (*Cluster, error) {
	tr := NewMemoryTransport()
	nodes := make(map[string]*Node, len(nodeIDs))
	order := make([]string, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		cfg := baseCfg
		cfg.NodeID = id
		cfg.Peers = append([]string(nil), nodeIDs...)
		cfg.Transport = tr
		if strings.TrimSpace(rootDir) != "" {
			cfg.DataDir = filepath.Join(rootDir, id)
		}
		node, err := OpenNode(cfg)
		if err != nil {
			for _, opened := range nodes {
				_ = opened.Close()
			}
			return nil, err
		}
		nodes[id] = node
		order = append(order, id)
		tr.Register(node)
	}
	return &Cluster{
		Transport: tr,
		Nodes:     nodes,
		NodeOrder: order,
	}, nil
}

// Close cleanly shuts down all nodes in the Cluster and releases any durable WAL locks.
func (c *Cluster) Close() error {
	if c == nil {
		return nil
	}
	var errs []error
	for _, id := range c.NodeOrder {
		if n := c.Nodes[id]; n != nil {
			if err := n.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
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
