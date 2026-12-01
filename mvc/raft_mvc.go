package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// RaftCoordinator integrates primitives/raft (leader election, log replication, compacted snapshots,
// linearizable ReadIndex/lease reads, durable CRC32C WAL, and fenced distributed locks) with store.DB, app.Cluster, and app.Workflows.
type RaftCoordinator struct {
	mu               sync.RWMutex
	persistMu        sync.Mutex
	lastCompactedIdx uint64
	app              *App
	Node             *raft.Node
	Cluster          *raft.Cluster
	DataDir          string
}

func (app *App) configureRaftIntegration(opts Options) error {
	ctx := context.Background()
	if app.DB != nil {
		_ = app.DB.EnsureRaftTables(ctx)
	}
	nodeID := "raft-node-1"

	rc := &RaftCoordinator{app: app}
	baseCfg := raft.Config{
		PreVote:          true,
		LeaseReadEnabled: true,
		LeaseDuration:    3 * time.Second,
		WALOptions:       raft.WALOptions{SyncPolicy: raft.SyncAlways},
		OnStateChange: func(nID string, role raft.Role, term uint64, leaderID string) {
			if nID == nodeID {
				rc.broadcastLive("raft.state", map[string]any{
					"node_id":   nID,
					"role":      role,
					"term":      term,
					"leader_id": leaderID,
				})
			}
		},
		OnCommit: func(nID string, entry raft.LogEntry, result raft.ApplyResult) {
			if nID == nodeID {
				rc.persistCommittedEntry(ctx, nID, entry, result)
				rc.broadcastLive("raft.commit", map[string]any{
					"node_id": nID,
					"index":   entry.Index,
					"term":    entry.Term,
					"op":      result.Op,
					"key":     result.Key,
				})
			}
		},
	}

	persistentWAL := opts.EnablePersistentRaft || strings.EqualFold(app.Config.String("RAFT_PERSISTENT", ""), "true")
	rc.mu.Lock()
	var cluster *raft.Cluster
	if persistentWAL && strings.TrimSpace(app.DataDir) != "" {
		raftRoot := filepath.Join(app.DataDir, "raft")
		opened, err := raft.OpenDurableCluster(raftRoot, []string{nodeID, "raft-peer-2", "raft-peer-3"}, baseCfg)
		if err != nil {
			rc.mu.Unlock()
			return err
		}
		cluster = opened
		rc.DataDir = raftRoot
	} else {
		cluster = raft.NewCluster([]string{nodeID, "raft-peer-2", "raft-peer-3"}, baseCfg)
	}
	rc.Cluster = cluster
	rc.Node = cluster.Nodes[nodeID]
	rc.mu.Unlock()

	// Hydrate any prior durable state from store.DB when running without dedicated file WAL
	if !persistentWAL && app.DB != nil {
		hsRec, hasHS, _ := app.DB.LoadRaftHardState(ctx, nodeID)
		snapRec, hasSnap, _ := app.DB.LoadRaftSnapshot(ctx, nodeID)
		logRecs, _ := app.DB.ListRaftLogEntries(ctx, nodeID, 1)
		if hasHS || hasSnap || len(logRecs) > 0 {
			var snap raft.Snapshot
			if hasSnap {
				snap = raft.Snapshot{
					Metadata: raft.SnapshotMetadata{
						LastIncludedIndex: snapRec.LastIncludedIndex,
						LastIncludedTerm:  snapRec.LastIncludedTerm,
						Peers:             snapRec.Peers,
					},
					Data: snapRec.StateJSON,
				}
			}
			entries := make([]raft.LogEntry, 0, len(logRecs))
			for _, lr := range logRecs {
				entries = append(entries, raft.LogEntry{
					Index:   lr.Index,
					Term:    lr.Term,
					Type:    raft.LogEntryType(lr.EntryType),
					Key:     lr.Key,
					Command: lr.CommandJSON,
				})
			}
			_ = rc.Node.RestoreFromDurableState(raft.HardState{
				Term:        hsRec.Term,
				VotedFor:    hsRec.VotedFor,
				CommitIndex: hsRec.CommitIndex,
			}, snap, entries)
		}
	}

	// Elect primary node as initial cluster leader so it is immediately ready for proposals and ReadIndex
	_ = rc.Node.Campaign(ctx)

	app.Raft = rc
	app.registerRaftRoutes()
	return nil
}

func (rc *RaftCoordinator) persistCommittedEntry(ctx context.Context, nodeID string, entry raft.LogEntry, res raft.ApplyResult) {
	rc.mu.RLock()
	node := rc.Node
	app := rc.app
	rc.mu.RUnlock()
	if node == nil || app == nil || app.DB == nil {
		return
	}
	hs := node.HardState()
	rc.persistMu.Lock()
	defer rc.persistMu.Unlock()
	_ = app.DB.SaveRaftHardState(ctx, store.RaftHardStateRecord{
		NodeID:      nodeID,
		Term:        hs.Term,
		VotedFor:    hs.VotedFor,
		CommitIndex: hs.CommitIndex,
	})
	if entry.Index > rc.lastCompactedIdx {
		_ = app.DB.AppendRaftLogEntry(ctx, store.RaftLogRecord{
			NodeID:      nodeID,
			Index:       entry.Index,
			Term:        entry.Term,
			EntryType:   string(entry.Type),
			Key:         entry.Key,
			CommandJSON: entry.Command,
		})
	}
	if res.Lock != nil {
		_ = app.DB.SaveRaftLease(ctx, store.RaftLeaseRecord{
			Resource:          res.Lock.Resource,
			Owner:             res.Lock.Owner,
			FencingToken:      res.Lock.FencingToken,
			AcquiredTerm:      res.Lock.AcquiredTerm,
			ExpiresAtUnixNano: res.Lock.ExpiresAtUnixNano,
			Metadata:          res.Lock.Metadata,
		})
	}
}

func (rc *RaftCoordinator) broadcastLive(eventName string, payload map[string]any) {
	rc.mu.RLock()
	app := rc.app
	node := rc.Node
	rc.mu.RUnlock()
	if node == nil || app == nil {
		return
	}
	if app.Live != nil {
		_, _ = app.PublishLiveEnvelope(context.Background(), "raft:events", eventName, "", payload)
	}
	if app.Events != nil {
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:    eventName,
			Source:  "raft",
			Payload: payload,
		})
	}
}

// Close cleanly shuts down all Raft nodes and releases durable WAL locks.
func (rc *RaftCoordinator) Close() error {
	if rc == nil {
		return nil
	}
	rc.mu.RLock()
	cluster := rc.Cluster
	rc.mu.RUnlock()
	if cluster == nil {
		return nil
	}
	return cluster.Close()
}

// ActiveLeader returns the current active leader Node in the Raft cluster.
func (rc *RaftCoordinator) ActiveLeader() *raft.Node {
	rc.mu.RLock()
	cluster := rc.Cluster
	node := rc.Node
	rc.mu.RUnlock()
	if cluster != nil {
		if l := cluster.Leader(); l != nil {
			return l
		}
	}
	return node
}

// Status returns the Raft consensus status of the primary node and cluster leader.
func (rc *RaftCoordinator) Status() raft.NodeStatus {
	return rc.ActiveLeader().Status()
}

// ProposeKV replicates a key-value write through Raft quorum consensus and caches it in app.Cache.
func (rc *RaftCoordinator) ProposeKV(ctx context.Context, key string, value []byte) (raft.ApplyResult, error) {
	return rc.ProposeKVWithSession(ctx, key, value, "", 0)
}

// ProposeKVWithSession replicates an idempotent key-value write using optional (clientID, sequenceNum) deduplication.
func (rc *RaftCoordinator) ProposeKVWithSession(ctx context.Context, key string, value []byte, clientID string, sequenceNum uint64) (raft.ApplyResult, error) {
	leader := rc.ActiveLeader()
	var (
		res raft.ApplyResult
		err error
	)
	if clientID != "" && sequenceNum > 0 {
		res, err = leader.Propose(ctx, raft.CommandOp{
			Op:          "kv_put",
			Key:         key,
			Value:       value,
			ClientID:    clientID,
			SequenceNum: sequenceNum,
		})
	} else {
		res, err = leader.ProposeKV(ctx, key, value)
	}
	if err != nil {
		return res, err
	}
	if rc.app != nil && rc.app.Cache != nil {
		_ = rc.app.Cache.Set(ctx, "raft:kv:"+key, string(value), 10*time.Minute)
	}
	return res, nil
}

// LinearizableGet performs a linearizable ReadIndex / leader-lease read from the Raft state machine.
func (rc *RaftCoordinator) LinearizableGet(ctx context.Context, key string) ([]byte, uint64, bool, error) {
	return rc.ActiveLeader().LinearizableGet(ctx, key)
}

// ReadIndex confirms quorum leadership and returns the linearizable commit index.
func (rc *RaftCoordinator) ReadIndex(ctx context.Context) (uint64, error) {
	return rc.ActiveLeader().ReadIndex(ctx)
}

// AcquireDistributedLock acquires a Raft-replicated lock with a monotonic fencing token.
func (rc *RaftCoordinator) AcquireDistributedLock(ctx context.Context, resource, owner string, ttl time.Duration, metadata map[string]string) (*raft.DistributedLock, error) {
	lock, err := rc.ActiveLeader().AcquireLock(ctx, resource, owner, ttl, metadata)
	if err == nil && lock != nil {
		rc.broadcastLive("raft.lock", map[string]any{
			"action":        "acquired",
			"resource":      lock.Resource,
			"owner":         lock.Owner,
			"fencing_token": lock.FencingToken,
		})
	}
	return lock, err
}

// RenewDistributedLock renews an active distributed lock lease.
func (rc *RaftCoordinator) RenewDistributedLock(ctx context.Context, resource, owner string, fencingToken uint64, ttl time.Duration) (*raft.DistributedLock, error) {
	return rc.ActiveLeader().RenewLock(ctx, resource, owner, fencingToken, ttl)
}

// ReleaseDistributedLock releases a distributed lock held by owner.
func (rc *RaftCoordinator) ReleaseDistributedLock(ctx context.Context, resource, owner string, fencingToken uint64) error {
	err := rc.ActiveLeader().ReleaseLock(ctx, resource, owner, fencingToken)
	if err == nil {
		rc.broadcastLive("raft.lock", map[string]any{
			"action":        "released",
			"resource":      resource,
			"owner":         owner,
			"fencing_token": fencingToken,
		})
	}
	return err
}

// ValidateFencingToken verifies that token is not stale for resource.
func (rc *RaftCoordinator) ValidateFencingToken(resource string, token uint64) bool {
	return rc.ActiveLeader().DefaultStateMachine().ValidateFencingToken(resource, token) == nil
}

// RecordWorkflowTransition replicates a workflow execution state transition across the Raft cluster.
func (rc *RaftCoordinator) RecordWorkflowTransition(ctx context.Context, workflowID, workflowType, status string, lastEventID uint64, metadata map[string]any) (raft.ApplyResult, error) {
	strMeta := make(map[string]string, len(metadata))
	for k, v := range metadata {
		if b, err := json.Marshal(v); err == nil {
			strMeta[k] = string(b)
		}
	}
	return rc.ActiveLeader().Propose(ctx, raft.CommandOp{
		Op:             "workflow_transition",
		WorkflowID:     workflowID,
		WorkflowType:   workflowType,
		WorkflowStatus: status,
		LastEventID:    lastEventID,
		Metadata:       strMeta,
	})
}

// TakeSnapshot compacts the Raft log up to commitIndex and persists the snapshot in store.DB.
func (rc *RaftCoordinator) TakeSnapshot(ctx context.Context, trailingLogs int) (raft.Snapshot, error) {
	leader := rc.ActiveLeader()
	snap, err := leader.TakeSnapshot(trailingLogs)
	if err != nil {
		return raft.Snapshot{}, err
	}
	if rc.app != nil && rc.app.DB != nil {
		leaderID := leader.Status().NodeID
		trailing := leader.LogEntries()
		rc.persistMu.Lock()
		if snap.Metadata.LastIncludedIndex > rc.lastCompactedIdx {
			rc.lastCompactedIdx = snap.Metadata.LastIncludedIndex
		}
		_ = rc.app.DB.SaveRaftSnapshot(ctx, store.RaftSnapshotRecord{
			NodeID:            leaderID,
			LastIncludedIndex: snap.Metadata.LastIncludedIndex,
			LastIncludedTerm:  snap.Metadata.LastIncludedTerm,
			Peers:             snap.Metadata.Peers,
			StateJSON:         snap.Data,
		})
		for _, entry := range trailing {
			if entry.Index > snap.Metadata.LastIncludedIndex {
				_ = rc.app.DB.AppendRaftLogEntry(ctx, store.RaftLogRecord{
					NodeID:      leaderID,
					Index:       entry.Index,
					Term:        entry.Term,
					EntryType:   string(entry.Type),
					Key:         entry.Key,
					CommandJSON: entry.Command,
				})
			}
		}
		rc.persistMu.Unlock()
	}
	_, _ = leader.BroadcastAppendEntries(ctx)
	rc.broadcastLive("raft.snapshot", map[string]any{
		"last_included_index": snap.Metadata.LastIncludedIndex,
		"last_included_term":  snap.Metadata.LastIncludedTerm,
	})
	return snap, nil
}

func (app *App) registerRaftRoutes() {
	if app == nil || app.Router == nil || app.Raft == nil {
		return
	}
	decodeRaftJSON := func(w http.ResponseWriter, r *http.Request, dst any) bool {
		reader := http.MaxBytesReader(w, r.Body, 1<<20)
		defer func() { _ = reader.Close() }()
		raw, err := io.ReadAll(reader)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				_ = rawhttp.JSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "request body exceeds 1 MiB limit"})
				return false
			}
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return false
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return false
		}
		return true
	}
	writeRaftErr := func(w http.ResponseWriter, err error, extra map[string]any) {
		body := map[string]any{
			"ok":    false,
			"error": err.Error(),
		}
		for k, v := range extra {
			body[k] = v
		}
		status := http.StatusConflict
		if ue, ok := raft.IsUncertainProposal(err); ok {
			status = http.StatusGatewayTimeout
			body["outcome_unknown"] = true
			body["log_index"] = ue.Index
			body["log_term"] = ue.Term
		} else if errors.Is(err, raft.ErrOverloaded) {
			status = http.StatusTooManyRequests
		}
		_ = rawhttp.JSON(w, status, body)
	}
	statusHandler := func(w http.ResponseWriter, r *http.Request) {
		st := app.Raft.Status()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"status":   st,
			"durable":  app.Raft.DataDir != "",
			"data_dir": app.Raft.DataDir,
		})
	}
	proposeHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key         string `json:"key"`
			Value       string `json:"value"`
			ClientID    string `json:"client_id,omitempty"`
			SequenceNum uint64 `json:"sequence_num,omitempty"`
		}
		if !decodeRaftJSON(w, r, &req) {
			return
		}
		res, err := app.Raft.ProposeKVWithSession(r.Context(), req.Key, []byte(req.Value), req.ClientID, req.SequenceNum)
		if err != nil {
			writeRaftErr(w, err, nil)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"result": res,
		})
	}
	readHandler := func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.URL.Query().Get("key"))
		val, readIdx, found, err := app.Raft.LinearizableGet(r.Context(), key)
		if err != nil {
			writeRaftErr(w, err, nil)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"key":        key,
			"found":      found,
			"value":      string(val),
			"read_index": readIdx,
		})
	}
	lockHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Action       string            `json:"action"` // "acquire", "renew", "release"
			Resource     string            `json:"resource"`
			Owner        string            `json:"owner"`
			FencingToken uint64            `json:"fencing_token"`
			TTLMs        int64             `json:"ttl_ms"`
			Metadata     map[string]string `json:"metadata"`
		}
		if !decodeRaftJSON(w, r, &req) {
			return
		}
		ttl := 30 * time.Second
		if req.TTLMs > 0 {
			ttl = time.Duration(req.TTLMs) * time.Millisecond
		}
		switch strings.ToLower(strings.TrimSpace(req.Action)) {
		case "release":
			if err := app.Raft.ReleaseDistributedLock(r.Context(), req.Resource, req.Owner, req.FencingToken); err != nil {
				writeRaftErr(w, err, nil)
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "released": true})
		case "renew":
			lk, err := app.Raft.RenewDistributedLock(r.Context(), req.Resource, req.Owner, req.FencingToken, ttl)
			if err != nil {
				writeRaftErr(w, err, nil)
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "lock": lk, "lease": lk})
		default:
			lk, err := app.Raft.AcquireDistributedLock(r.Context(), req.Resource, req.Owner, ttl, req.Metadata)
			if err != nil {
				writeRaftErr(w, err, map[string]any{"lock": lk, "lease": lk})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "lock": lk, "lease": lk})
		}
	}
	snapshotHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TrailingLogs *int `json:"trailing_logs"`
		}
		trailing := 2
		if r.Body != nil {
			reader := http.MaxBytesReader(w, r.Body, 1<<20)
			raw, rErr := io.ReadAll(reader)
			_ = reader.Close()
			if rErr == nil && strings.TrimSpace(string(raw)) != "" {
				if jErr := json.Unmarshal(raw, &req); jErr == nil && req.TrailingLogs != nil && *req.TrailingLogs >= 0 {
					trailing = *req.TrailingLogs
				}
			}
		}
		snap, err := app.Raft.TakeSnapshot(r.Context(), trailing)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"metadata": snap.Metadata,
			"snapshot": snap,
		})
	}

	for _, prefix := range []string{"/_rawgo/raft", "/api/raft"} {
		app.Router.Get(prefix+"/status", statusHandler)
		app.Router.Post(prefix+"/propose", proposeHandler)
		app.Router.Get(prefix+"/read", readHandler)
		app.Router.Get(prefix+"/kv", readHandler)
		app.Router.Post(prefix+"/lock", lockHandler)
		app.Router.Post(prefix+"/locks/acquire", lockHandler)
		app.Router.Post(prefix+"/snapshot", snapshotHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("raft.status", func(c *rawunified.WSContext) error {
			return c.Reply(200, map[string]any{"ok": true, "status": app.Raft.Status()})
		})
		app.UnifiedServer.TCP().Route("RAFT.STATUS", func(c *rawunified.TCPContext) error {
			return c.ReplyJSON(200, map[string]any{"ok": true, "status": app.Raft.Status()})
		})
		app.UnifiedServer.UDP().Route("RAFT.STATUS", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "status": app.Raft.Status()})
		})
	}
}
