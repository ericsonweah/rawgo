package mvc

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// ClusterConfig configures a node's participation in the RawGo Multi-Node Cluster Mesh.
type ClusterConfig struct {
	ClusterID         string             `json:"cluster_id"`
	NodeID            string             `json:"node_id"`
	Addr              string             `json:"addr"`
	Role              string             `json:"role"` // "peer", "primary", "candidate", "replica"
	Term              uint64             `json:"term"`
	FencingToken      uint64             `json:"fencing_token"`
	ConsensusEnabled  bool               `json:"consensus_enabled"`
	WriteConcern      store.WriteConcern `json:"write_concern,omitempty"`
	SharedSecret      string             `json:"-"`
	SeedAddrs         []string           `json:"seed_addrs,omitempty"`
	HeartbeatInterval time.Duration      `json:"heartbeat_interval"`
	SuspectTimeout    time.Duration      `json:"suspect_timeout"`
	DeadTimeout       time.Duration      `json:"dead_timeout"`
	ElectionTimeout   time.Duration      `json:"election_timeout,omitempty"`
	Metadata          map[string]string  `json:"metadata,omitempty"`
}

// ClusterPeerInfo describes a peer node discovered in the cluster mesh.
type ClusterPeerInfo struct {
	NodeID         string            `json:"node_id"`
	ClusterID      string            `json:"cluster_id"`
	Addr           string            `json:"addr"`
	Role           string            `json:"role"`
	Status         string            `json:"status"` // "alive", "suspect", "dead", "left"
	Term           uint64            `json:"term"`
	FencingToken   uint64            `json:"fencing_token,omitempty"`
	LastTxID       uint64            `json:"last_tx_id"`
	ReplicatedTxID uint64            `json:"replicated_tx_id"`
	PendingJobs    int               `json:"pending_jobs,omitempty"`
	DeadLetterJobs int               `json:"dead_letter_jobs,omitempty"`
	JoinedAt       time.Time         `json:"joined_at"`
	LastSeenAt     time.Time         `json:"last_seen_at"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// ClusterBeacon is the UDP Envelope v1 heartbeat & gossip discovery payload exchanged between nodes.
type ClusterBeacon struct {
	ClusterID      string            `json:"cluster_id"`
	NodeID         string            `json:"node_id"`
	Addr           string            `json:"addr"`
	Role           string            `json:"role"`
	Term           uint64            `json:"term"`
	FencingToken   uint64            `json:"fencing_token,omitempty"`
	LeaderID       string            `json:"leader_id,omitempty"`
	LeaderAddr     string            `json:"leader_addr,omitempty"`
	LastTxID       uint64            `json:"last_tx_id"`
	PendingJobs    int               `json:"pending_jobs,omitempty"`
	DeadLetterJobs int               `json:"dead_letter_jobs,omitempty"`
	JoinedAt       time.Time         `json:"joined_at"`
	SentAt         time.Time         `json:"sent_at"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	KnownPeers     []ClusterPeerInfo `json:"known_peers,omitempty"`
	Signature      string            `json:"signature,omitempty"`
}

// ClusterVoteRequest is exchanged over UDP/TCP Envelope v1 (`CLUSTER.VOTE.REQUEST`) during Raft-lite leader elections.
type ClusterVoteRequest struct {
	ClusterID     string `json:"cluster_id"`
	CandidateID   string `json:"candidate_id"`
	CandidateAddr string `json:"candidate_addr"`
	Term          uint64 `json:"term"`
	FencingToken  uint64 `json:"fencing_token"`
	LastTxID      uint64 `json:"last_tx_id"`
	Signature     string `json:"signature,omitempty"`
}

// ClusterVoteResponse is returned by a voting peer in response to a ClusterVoteRequest.
type ClusterVoteResponse struct {
	ClusterID    string `json:"cluster_id"`
	VoterID      string `json:"voter_id"`
	Term         uint64 `json:"term"`
	FencingToken uint64 `json:"fencing_token"`
	VoteGranted  bool   `json:"vote_granted"`
	Reason       string `json:"reason,omitempty"`
	LeaderID     string `json:"leader_id,omitempty"`
	LeaderAddr   string `json:"leader_addr,omitempty"`
	LastTxID     uint64 `json:"last_tx_id"`
	Signature    string `json:"signature,omitempty"`
}

// ClusterDistributedLock represents a cluster-wide singleton lock lease held by a node.
type ClusterDistributedLock struct {
	Key          string    `json:"key"`
	ScheduleID   string    `json:"schedule_id"`
	OccurrenceID string    `json:"occurrence_id"`
	HolderNodeID string    `json:"holder_node_id"`
	HolderAddr   string    `json:"holder_addr"`
	Token        string    `json:"token"`
	FencingToken uint64    `json:"fencing_token"`
	AcquiredAt   time.Time `json:"acquired_at"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// ClusterLockRequest is exchanged over TCP Envelope v1 (`CLUSTER.LOCK.ACQUIRE`, `CLUSTER.LOCK.RENEW`, `CLUSTER.LOCK.RELEASE`).
type ClusterLockRequest struct {
	ClusterID    string        `json:"cluster_id"`
	ScheduleID   string        `json:"schedule_id"`
	OccurrenceID string        `json:"occurrence_id"`
	NodeID       string        `json:"node_id"`
	NodeAddr     string        `json:"node_addr"`
	Token        string        `json:"token,omitempty"`
	TTL          time.Duration `json:"ttl"`
}

// ClusterLockResponse is returned by the lock coordinator over TCP Envelope v1.
type ClusterLockResponse struct {
	Acquired    bool                   `json:"acquired"`
	Reason      string                 `json:"reason,omitempty"`
	Coordinator string                 `json:"coordinator_node_id"`
	Lock        ClusterDistributedLock `json:"lock"`
}

// ClusterDeadLetterEntry wraps a dead-lettered queue.Job with the cluster node where it resides.
type ClusterDeadLetterEntry struct {
	NodeID   string    `json:"node_id"`
	NodeAddr string    `json:"node_addr"`
	Job      queue.Job `json:"job"`
}

// ClusterMetricsSnapshot reports operational counters for UDP discovery/heartbeats, consensus, and TCP WAL replication.
type ClusterMetricsSnapshot struct {
	HeartbeatsSent         uint64 `json:"heartbeats_sent"`
	HeartbeatsReceived     uint64 `json:"heartbeats_received"`
	WALFramesPushed        uint64 `json:"wal_frames_pushed"`
	WALFramesReceived      uint64 `json:"wal_frames_received"`
	WALFramesApplied       uint64 `json:"wal_frames_applied"`
	ModelEventsPushed      uint64 `json:"model_events_pushed"`
	ModelEventsReceived    uint64 `json:"model_events_received"`
	ModelEventsApplied     uint64 `json:"model_events_applied"`
	SnapshotsExported      uint64 `json:"snapshots_exported"`
	SnapshotsApplied       uint64 `json:"snapshots_applied"`
	ElectionsStarted       uint64 `json:"elections_started"`
	ElectionsWon           uint64 `json:"elections_won"`
	VotesGranted           uint64 `json:"votes_granted"`
	VotesRejected          uint64 `json:"votes_rejected"`
	QuorumCommits          uint64 `json:"quorum_commits"`
	QuorumFailures         uint64 `json:"quorum_failures"`
	FencingRejections      uint64 `json:"fencing_rejections"`
	StepDowns              uint64 `json:"step_downs"`
	JobsStolenIn           uint64 `json:"jobs_stolen_in"`
	JobsStolenOut          uint64 `json:"jobs_stolen_out"`
	JobsDispatchedPeer     uint64 `json:"jobs_dispatched_peer"`
	DLQJobsReplayed        uint64 `json:"dlq_jobs_replayed"`
	LocksAcquired          uint64 `json:"locks_acquired"`
	LocksRejected          uint64 `json:"locks_rejected"`
	LocksReleased          uint64 `json:"locks_released"`
	PresenceDeltasPushed   uint64 `json:"presence_deltas_pushed"`
	PresenceDeltasReceived uint64 `json:"presence_deltas_received"`
	PresenceDeltasApplied  uint64 `json:"presence_deltas_applied"`
	SearchDeltasPushed     uint64 `json:"search_deltas_pushed"`
	SearchDeltasReceived   uint64 `json:"search_deltas_received"`
	SearchDeltasApplied    uint64 `json:"search_deltas_applied"`
	VectorDeltasPushed     uint64 `json:"vector_deltas_pushed"`
	VectorDeltasReceived   uint64 `json:"vector_deltas_received"`
	VectorDeltasApplied    uint64 `json:"vector_deltas_applied"`
	IndexSnapshotsSynced   uint64 `json:"index_snapshots_synced"`
	ScatterGatherQueries   uint64 `json:"scatter_gather_queries"`
}

// ClusterStatus summarizes the local node and its view of the multi-node cluster mesh.
type ClusterStatus struct {
	ClusterID        string                 `json:"cluster_id"`
	NodeID           string                 `json:"node_id"`
	Addr             string                 `json:"addr"`
	Role             string                 `json:"role"`
	Term             uint64                 `json:"term"`
	FencingToken     uint64                 `json:"fencing_token"`
	LeaderID         string                 `json:"leader_id,omitempty"`
	LeaderAddr       string                 `json:"leader_addr,omitempty"`
	VotedFor         string                 `json:"voted_for,omitempty"`
	ConsensusEnabled bool                   `json:"consensus_enabled"`
	WriteConcern     store.WriteConcern     `json:"write_concern"`
	ReadOnlyReplica  bool                   `json:"read_only_replica"`
	LastTxID         uint64                 `json:"last_tx_id"`
	PeerWatermarks   map[string]uint64      `json:"peer_watermarks"`
	Peers            []ClusterPeerInfo      `json:"peers"`
	Metrics          ClusterMetricsSnapshot `json:"metrics"`
}

type clusterTCPSubscriber struct {
	nodeID string
	addr   string
	conn   *rawunified.TCPConn
}

// ClusterMesh coordinates UDP Envelope v1 peer discovery/heartbeats, term-based Raft-lite leader election,
// split-brain fencing, and TCP Envelope v1 streaming WAL & ModelEvent replication on the shared unified server port.
type ClusterMesh struct {
	app               *App
	mu                sync.RWMutex
	electionMu        sync.Mutex
	cfg               ClusterConfig
	joinedAt          time.Time
	leaderID          string
	leaderAddr        string
	votedFor          string
	lastLeaderContact time.Time
	isolatedPeers     map[string]bool             // keyed by NodeID or Addr (for split-brain / partition control)
	peers             map[string]*ClusterPeerInfo // keyed by NodeID

	tcpSubMu       sync.RWMutex
	tcpSubscribers map[uint64]*clusterTCPSubscriber // keyed by TCPConn.ID()

	clientMu       sync.Mutex
	tcpClients     map[string]*rawunified.TCPClient // keyed by peer Addr
	tcpPushCancels map[string]context.CancelFunc    // keyed by peer Addr

	walUnsub    func()
	eventUnsub  func()
	searchUnsub func()
	vectorUnsub func()

	autoReplicateIndexes atomic.Bool

	hbMu     sync.Mutex
	hbCancel context.CancelFunc
	hbDone   chan struct{}

	lockMu             sync.Mutex
	activeLocks        map[string]*ClusterDistributedLock
	claimedOccurrences map[string]time.Time

	presenceSubMu sync.Mutex
	presenceSubs  map[string]func()

	heartbeatsSent         atomic.Uint64
	heartbeatsReceived     atomic.Uint64
	walFramesPushed        atomic.Uint64
	walFramesReceived      atomic.Uint64
	walFramesApplied       atomic.Uint64
	modelEventsPushed      atomic.Uint64
	modelEventsReceived    atomic.Uint64
	modelEventsApplied     atomic.Uint64
	snapshotsExported      atomic.Uint64
	snapshotsApplied       atomic.Uint64
	electionsStarted       atomic.Uint64
	electionsWon           atomic.Uint64
	votesGranted           atomic.Uint64
	votesRejected          atomic.Uint64
	quorumCommits          atomic.Uint64
	quorumFailures         atomic.Uint64
	fencingRejections      atomic.Uint64
	stepDowns              atomic.Uint64
	jobsStolenIn           atomic.Uint64
	jobsStolenOut          atomic.Uint64
	jobsDispatchedPeer     atomic.Uint64
	dlqJobsReplayed        atomic.Uint64
	locksAcquired          atomic.Uint64
	locksRejected          atomic.Uint64
	locksReleased          atomic.Uint64
	presenceDeltasPushed   atomic.Uint64
	presenceDeltasReceived atomic.Uint64
	presenceDeltasApplied  atomic.Uint64
	searchDeltasPushed     atomic.Uint64
	searchDeltasReceived   atomic.Uint64
	searchDeltasApplied    atomic.Uint64
	vectorDeltasPushed     atomic.Uint64
	vectorDeltasReceived   atomic.Uint64
	vectorDeltasApplied    atomic.Uint64
	indexSnapshotsSynced   atomic.Uint64
	scatterGatherQueries   atomic.Uint64
}

func newClusterNodeID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "node-" + hex.EncodeToString(b[:])
}

// NewClusterMesh initializes a ClusterMesh bound to app and wires local WAL & ModelEvent listeners.
func NewClusterMesh(app *App, cfg ClusterConfig) *ClusterMesh {
	if strings.TrimSpace(cfg.ClusterID) == "" {
		cfg.ClusterID = "rawgo-default-cluster"
	}
	if strings.TrimSpace(cfg.NodeID) == "" {
		cfg.NodeID = newClusterNodeID()
	}
	if strings.TrimSpace(cfg.Role) == "" {
		cfg.Role = "peer"
	}
	if cfg.Term == 0 {
		cfg.Term = 1
	}
	if cfg.FencingToken == 0 {
		cfg.FencingToken = cfg.Term * 100
	}
	if cfg.WriteConcern == "" {
		cfg.WriteConcern = store.WriteConcernLocal
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 2 * time.Second
	}
	if cfg.SuspectTimeout <= 0 {
		cfg.SuspectTimeout = 3 * cfg.HeartbeatInterval
	}
	if cfg.DeadTimeout <= 0 {
		cfg.DeadTimeout = 6 * cfg.HeartbeatInterval
	}
	if cfg.ElectionTimeout <= 0 {
		cfg.ElectionTimeout = 2 * cfg.SuspectTimeout
	}
	if cfg.Metadata == nil {
		cfg.Metadata = make(map[string]string)
	}

	now := time.Now().UTC()
	cm := &ClusterMesh{
		app:                app,
		cfg:                cfg,
		joinedAt:           now,
		lastLeaderContact:  now,
		isolatedPeers:      make(map[string]bool),
		peers:              make(map[string]*ClusterPeerInfo),
		tcpSubscribers:     make(map[uint64]*clusterTCPSubscriber),
		tcpClients:         make(map[string]*rawunified.TCPClient),
		tcpPushCancels:     make(map[string]context.CancelFunc),
		activeLocks:        make(map[string]*ClusterDistributedLock),
		claimedOccurrences: make(map[string]time.Time),
		presenceSubs:       make(map[string]func()),
	}
	cm.autoReplicateIndexes.Store(true)
	if cfg.Role == "primary" {
		cm.leaderID = cfg.NodeID
		cm.leaderAddr = cfg.Addr
	}
	if app != nil && app.Scheduler != nil {
		app.Scheduler.SetClusterLeaseCoordinator(cm.SchedulerLeaseCoordinator())
	}
	if app != nil && app.Presence != nil {
		app.Presence.SetNodeID(cfg.NodeID)
		app.Presence.SetReplicationHook(func(ctx context.Context, delta realtime.PresenceChannelDelta) {
			cm.broadcastLocalPresenceDelta(ctx, delta)
		})
	}
	if app != nil && app.Search != nil {
		app.Search.SetNodeID(cfg.NodeID)
		cm.searchUnsub = app.Search.Replication().Subscribe(func(ctx context.Context, delta search.SearchReplicationDelta) {
			cm.broadcastLocalSearchDelta(ctx, delta)
		})
	}
	if app != nil && app.Vectors != nil {
		app.Vectors.SetNodeID(cfg.NodeID)
		cm.vectorUnsub = app.Vectors.Replication().Subscribe(func(ctx context.Context, delta vector.VectorReplicationDelta) {
			cm.broadcastLocalVectorDelta(ctx, delta)
		})
	}
	if app != nil && app.Telemetry != nil {
		app.Telemetry.SetNodeID(cfg.NodeID)
	}

	if app != nil && app.DB != nil {
		app.DB.SetNodeID(cfg.NodeID)
		app.DB.SetReplicationTerm(cfg.Term)
		app.DB.SetFencingToken(cfg.FencingToken)
		app.DB.SetWriteConcern(cfg.WriteConcern)
		app.DB.SetQuorumCommitter(cm.replicateQuorumWALFrame)
		if cfg.ConsensusEnabled {
			app.DB.SetRejectStaleFencing(true)
			app.DB.SetReadOnlyReplica(cfg.Role == "replica" || cfg.Role == "candidate")
		}

		_, cm.walUnsub = app.DB.WALReplication().SubscribeReadOnly(func(ctx context.Context, frame store.WALReplicationFrame) {
			cm.broadcastLocalWALFrame(ctx, frame)
		})

		cm.eventUnsub = app.DB.ModelEvents().Subscribe("eloquent.*", func(ctx context.Context, ev store.ModelEvent) {
			if !ev.Committed || ev.Replicated {
				return
			}
			// Standard record mutations (created, updated, deleted, restored) are emitted
			// atomically on replicas by ApplyWALFrame immediately after the WAL table state is committed.
			// Only broadcast auxiliary/custom stages (e.g. saved, attached, detached, synced) separately.
			switch ev.Stage {
			case "created", "updated", "deleted", "restored":
				return
			}
			ev.OriginNodeID = cm.NodeID()
			if ev.TxID == 0 && app.DB != nil {
				ev.TxID = app.DB.LastTxID()
			}
			cm.broadcastLocalModelEvent(ctx, ev)
		})
	}

	return cm
}

func (app *App) configureClusterIntegration() error {
	clusterID := app.Config.String("CLUSTER_ID", "rawgo-default-cluster")
	nodeID := app.Config.String("CLUSTER_NODE_ID", "")
	role := app.Config.String("CLUSTER_ROLE", "peer")
	secret := app.Config.String("CLUSTER_SECRET", "")
	consensusEnabled, _ := app.Config.Bool("CLUSTER_CONSENSUS", false)
	writeConcern := store.WriteConcern(strings.TrimSpace(app.Config.String("CLUSTER_WRITE_CONCERN", "local")))
	seedsRaw := app.Config.String("CLUSTER_SEEDS", "")
	var seeds []string
	for _, s := range strings.Split(seedsRaw, ",") {
		if clean := strings.TrimSpace(s); clean != "" {
			seeds = append(seeds, clean)
		}
	}

	app.Cluster = NewClusterMesh(app, ClusterConfig{
		ClusterID:        clusterID,
		NodeID:           nodeID,
		Role:             role,
		ConsensusEnabled: consensusEnabled,
		WriteConcern:     writeConcern,
		SharedSecret:     secret,
		SeedAddrs:        seeds,
	})

	app.Router.Get("/api/cluster/status", func(w http.ResponseWriter, r *http.Request) {
		rawunified.JSON(w, http.StatusOK, app.Cluster.Status())
	})

	app.Router.Post("/api/cluster/join", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Seeds []string `json:"seeds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := app.Cluster.Join(r.Context(), req.Seeds...); err != nil {
			_ = rawunified.JSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, app.Cluster.Status())
	})

	app.Router.Post("/api/cluster/elect", func(w http.ResponseWriter, r *http.Request) {
		won, err := app.Cluster.StartElection(r.Context())
		status := http.StatusOK
		if err != nil || !won {
			status = http.StatusConflict
		}
		_ = rawunified.JSON(w, status, map[string]any{
			"won":    won,
			"error":  errString(err),
			"status": app.Cluster.Status(),
		})
	})

	app.Router.Post("/api/cluster/stepdown", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Term         uint64 `json:"term"`
			FencingToken uint64 `json:"fencing_token"`
			LeaderID     string `json:"leader_id"`
			LeaderAddr   string `json:"leader_addr"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Term == 0 {
			req.Term = app.Cluster.Term()
		}
		if req.FencingToken == 0 {
			req.FencingToken = app.Cluster.FencingToken()
		}
		app.Cluster.StepDown(req.Term, req.FencingToken, req.LeaderID, req.LeaderAddr)
		_ = rawunified.JSON(w, http.StatusOK, app.Cluster.Status())
	})

	app.RegisterOperation("cluster.status", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		return a.Cluster.Status(), nil
	})

	app.RegisterOperation("cluster.elect", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		won, err := a.Cluster.StartElection(ctx)
		return map[string]any{
			"won":    won,
			"status": a.Cluster.Status(),
		}, err
	})

	app.Router.Post("/api/cluster/queue/steal", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PeerAddr   string   `json:"peer_addr,omitempty"`
			MaxPerPeer int      `json:"max_per_peer,omitempty"`
			Queues     []string `json:"queues,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.MaxPerPeer <= 0 {
			req.MaxPerPeer = 10
		}
		var stolen []queue.Job
		var err error
		if strings.TrimSpace(req.PeerAddr) != "" {
			stolen, err = app.Cluster.StealWorkFromPeerTCP(r.Context(), req.PeerAddr, req.MaxPerPeer, req.Queues...)
		} else {
			stolen, err = app.Cluster.StealWorkFromPeers(r.Context(), req.MaxPerPeer, req.Queues...)
		}
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "stolen": len(stolen)})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"stolen": len(stolen),
			"jobs":   stolen,
		})
	})

	app.Router.Get("/api/cluster/dlq", func(w http.ResponseWriter, r *http.Request) {
		entries, err := app.Cluster.ClusterDeadLetters(r.Context())
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "entries": entries})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"count":   len(entries),
			"entries": entries,
		})
	})

	app.Router.Post("/api/cluster/dlq/replay", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			JobID        string `json:"job_id,omitempty"`
			StealToLocal bool   `json:"steal_to_local,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		replayed, err := app.Cluster.ReplayClusterDeadLetters(r.Context(), req.JobID, req.StealToLocal)
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "replayed": replayed})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"replayed": replayed,
		})
	})

	app.Router.Post("/api/cluster/rag/search", func(w http.ResponseWriter, r *http.Request) {
		var req FederatedRAGRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := app.FederatedHybridSearchRAG(r.Context(), req)
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, res)
	})

	app.Router.Get("/api/cluster/rag/search", func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		if q == "" {
			q = strings.TrimSpace(r.URL.Query().Get("query"))
		}
		res, err := app.FederatedHybridSearchRAG(r.Context(), FederatedRAGRequest{Query: q})
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, res)
	})

	app.Router.Post("/api/cluster/search/query", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			search.SearchRequest
			LocalOnly bool `json:"local_only,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var res *search.SearchResult
		var err error
		if req.LocalOnly || app.Cluster == nil {
			res, err = app.Search.Search(r.Context(), req.SearchRequest)
		} else {
			res, err = app.Cluster.ScatterGatherSearch(r.Context(), req.SearchRequest)
		}
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, res)
	})

	app.Router.Post("/api/cluster/vector/query", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			vector.SearchRequest
			LocalOnly bool `json:"local_only,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var hits []vector.Hit
		var err error
		if req.LocalOnly || app.Cluster == nil {
			hits, err = app.Vectors.Search(req.SearchRequest)
		} else {
			hits, err = app.Cluster.ScatterGatherVectorSearch(r.Context(), req.SearchRequest)
		}
		if err != nil {
			_ = rawunified.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{"hits": hits})
	})

	app.Router.Post("/api/cluster/index/sync", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PeerAddr string `json:"peer_addr"`
			Shards   []int  `json:"shards,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if err := app.Cluster.SyncIndexesFromPeerTCP(r.Context(), req.PeerAddr, req.Shards...); err != nil {
			_ = rawunified.JSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"status":       "synced",
			"search_stats": app.Search.Stats(),
			"vector_stats": app.Vectors.Stats(),
		})
	})

	return nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// NodeID returns the local cluster node identifier.
func (cm *ClusterMesh) NodeID() string {
	if cm == nil {
		return ""
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.cfg.NodeID
}

// SetNodeID updates the local cluster node identifier on both the mesh and app.DB.
func (cm *ClusterMesh) SetNodeID(nodeID string) {
	if cm == nil {
		return
	}
	clean := strings.TrimSpace(nodeID)
	if clean == "" {
		return
	}
	cm.mu.Lock()
	cm.cfg.NodeID = clean
	cm.mu.Unlock()
	if cm.app != nil && cm.app.DB != nil {
		cm.app.DB.SetNodeID(clean)
	}
	if cm.app != nil && cm.app.Presence != nil {
		cm.app.Presence.SetNodeID(clean)
	}
	if cm.app != nil && cm.app.Search != nil {
		cm.app.Search.SetNodeID(clean)
	}
	if cm.app != nil && cm.app.Vectors != nil {
		cm.app.Vectors.SetNodeID(clean)
	}
	if cm.app != nil && cm.app.Telemetry != nil {
		cm.app.Telemetry.SetNodeID(clean)
	}
}

// Role returns the local node's role ("peer", "primary", or "replica").
func (cm *ClusterMesh) Role() string {
	if cm == nil {
		return ""
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.cfg.Role
}

// SetRole updates the local node's cluster role ("peer", "primary", "candidate", or "replica").
func (cm *ClusterMesh) SetRole(role string) {
	if cm == nil {
		return
	}
	clean := strings.TrimSpace(role)
	addr := cm.LocalAddr()
	cm.mu.Lock()
	cm.cfg.Role = clean
	consensus := cm.cfg.ConsensusEnabled
	if clean == "primary" {
		cm.leaderID = cm.cfg.NodeID
		if addr != "" {
			cm.leaderAddr = addr
		}
		cm.lastLeaderContact = time.Now().UTC()
	}
	cm.mu.Unlock()
	if consensus && cm.app != nil && cm.app.DB != nil {
		cm.app.DB.SetReadOnlyReplica(clean == "replica" || clean == "candidate")
	}
}

// Term returns the current cluster leadership/epoch term on this node.
func (cm *ClusterMesh) Term() uint64 {
	if cm == nil {
		return 0
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.cfg.Term
}

// FencingToken returns the current monotonic split-brain fencing token on this node.
func (cm *ClusterMesh) FencingToken() uint64 {
	if cm == nil {
		return 0
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.cfg.FencingToken
}

// LeaderID returns the NodeID of the currently recognized cluster primary/leader.
func (cm *ClusterMesh) LeaderID() string {
	if cm == nil {
		return ""
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.leaderID
}

// LeaderAddr returns the unified address of the currently recognized cluster primary/leader.
func (cm *ClusterMesh) LeaderAddr() string {
	if cm == nil {
		return ""
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.leaderAddr
}

// EnableConsensus enables or disables Raft-lite term-based leader election, automatic read-replica
// promotion, and strict split-brain fencing on this node.
func (cm *ClusterMesh) EnableConsensus(enabled bool) {
	if cm == nil {
		return
	}
	addr := cm.LocalAddr()
	cm.mu.Lock()
	cm.cfg.ConsensusEnabled = enabled
	role := cm.cfg.Role
	term := cm.cfg.Term
	token := cm.cfg.FencingToken
	if token == 0 {
		token = term * 100
		cm.cfg.FencingToken = token
	}
	if role == "primary" {
		cm.leaderID = cm.cfg.NodeID
		if addr != "" {
			cm.leaderAddr = addr
		}
	}
	cm.lastLeaderContact = time.Now().UTC()
	cm.mu.Unlock()

	if cm.app != nil && cm.app.DB != nil {
		cm.app.DB.SetReplicationTerm(term)
		cm.app.DB.SetFencingToken(token)
		cm.app.DB.SetRejectStaleFencing(enabled)
		if enabled {
			cm.app.DB.SetReadOnlyReplica(role == "replica" || role == "candidate")
		} else {
			cm.app.DB.SetReadOnlyReplica(false)
		}
	}
}

// ConsensusEnabled reports whether Raft-lite leader election and split-brain fencing are enabled.
func (cm *ClusterMesh) ConsensusEnabled() bool {
	if cm == nil {
		return false
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.cfg.ConsensusEnabled
}

// SetWriteConcern configures the synchronous write acknowledgment level (WriteConcernLocal, WriteConcernMajority, WriteConcernAll).
func (cm *ClusterMesh) SetWriteConcern(concern store.WriteConcern) {
	if cm == nil {
		return
	}
	if strings.TrimSpace(string(concern)) == "" {
		concern = store.WriteConcernLocal
	}
	cm.mu.Lock()
	cm.cfg.WriteConcern = concern
	cm.mu.Unlock()
	if cm.app != nil && cm.app.DB != nil {
		cm.app.DB.SetWriteConcern(concern)
		cm.app.DB.SetQuorumCommitter(cm.replicateQuorumWALFrame)
	}
}

// WriteConcern returns the configured cluster write concern on this node.
func (cm *ClusterMesh) WriteConcern() store.WriteConcern {
	if cm == nil {
		return store.WriteConcernLocal
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	if cm.cfg.WriteConcern == "" {
		return store.WriteConcernLocal
	}
	return cm.cfg.WriteConcern
}

// IsolatePeers simulates or enforces a network partition blocking communication with the specified peer NodeIDs or Addrs.
func (cm *ClusterMesh) IsolatePeers(peers ...string) {
	if cm == nil {
		return
	}
	cm.mu.Lock()
	if cm.isolatedPeers == nil {
		cm.isolatedPeers = make(map[string]bool)
	}
	for _, p := range peers {
		clean := strings.TrimSpace(p)
		if clean != "" {
			cm.isolatedPeers[clean] = true
		}
	}
	cm.mu.Unlock()
}

// HealPartitions clears all peer network partition blocks on this node.
func (cm *ClusterMesh) HealPartitions() {
	if cm == nil {
		return
	}
	cm.mu.Lock()
	cm.isolatedPeers = make(map[string]bool)
	cm.mu.Unlock()
}

// IsPeerIsolated reports whether communication with nodeIDOrAddr is currently blocked by a partition.
func (cm *ClusterMesh) IsPeerIsolated(nodeIDOrAddr string) bool {
	if cm == nil {
		return false
	}
	clean := strings.TrimSpace(nodeIDOrAddr)
	if clean == "" {
		return false
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	if cm.isolatedPeers[clean] {
		return true
	}
	for _, p := range cm.peers {
		if (p.NodeID == clean || p.Addr == clean) && (cm.isolatedPeers[p.NodeID] || cm.isolatedPeers[p.Addr]) {
			return true
		}
	}
	return false
}

// SetSharedSecret configures the HMAC-SHA256 secret used to sign and verify UDP beacons.
func (cm *ClusterMesh) SetSharedSecret(secret string) {
	if cm == nil {
		return
	}
	cm.mu.Lock()
	cm.cfg.SharedSecret = secret
	cm.mu.Unlock()
}

// SetTimeouts configures heartbeat interval, suspect timeout, and dead timeout.
func (cm *ClusterMesh) SetTimeouts(heartbeat, suspect, dead time.Duration) {
	if cm == nil {
		return
	}
	cm.mu.Lock()
	if heartbeat > 0 {
		cm.cfg.HeartbeatInterval = heartbeat
	}
	if suspect > 0 {
		cm.cfg.SuspectTimeout = suspect
	}
	if dead > 0 {
		cm.cfg.DeadTimeout = dead
	}
	cm.cfg.ElectionTimeout = 2 * cm.cfg.SuspectTimeout
	cm.mu.Unlock()
}

// SetElectionTimeout configures the leader inactivity timeout before a replica initiates an election.
func (cm *ClusterMesh) SetElectionTimeout(timeout time.Duration) {
	if cm == nil || timeout <= 0 {
		return
	}
	cm.mu.Lock()
	cm.cfg.ElectionTimeout = timeout
	cm.mu.Unlock()
}

// LocalAddr returns the local node's bound unified host:port address.
func (cm *ClusterMesh) LocalAddr() string {
	if cm == nil {
		return ""
	}
	cm.mu.RLock()
	addr := cm.cfg.Addr
	cm.mu.RUnlock()
	if addr != "" {
		return addr
	}
	if cm.app != nil && cm.app.UnifiedServer != nil {
		if tcpAddr := cm.app.UnifiedServer.TCPAddr(); tcpAddr != nil {
			resolved := tcpAddr.String()
			cm.mu.Lock()
			cm.cfg.Addr = resolved
			cm.mu.Unlock()
			return resolved
		}
		if udpAddr := cm.app.UnifiedServer.UDPAddr(); udpAddr != nil {
			resolved := udpAddr.String()
			cm.mu.Lock()
			cm.cfg.Addr = resolved
			cm.mu.Unlock()
			return resolved
		}
	}
	return ""
}

func (cm *ClusterMesh) signBeacon(b ClusterBeacon) string {
	cm.mu.RLock()
	secret := cm.cfg.SharedSecret
	cm.mu.RUnlock()
	if secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "%s|%s|%s|%s|%d|%d", b.ClusterID, b.NodeID, b.Addr, b.Role, b.Term, b.LastTxID)
	return hex.EncodeToString(mac.Sum(nil))
}

func (cm *ClusterMesh) verifyBeacon(b ClusterBeacon) error {
	cm.mu.RLock()
	expectedCluster := cm.cfg.ClusterID
	secret := cm.cfg.SharedSecret
	cm.mu.RUnlock()

	if b.ClusterID != "" && expectedCluster != "" && b.ClusterID != expectedCluster {
		return fmt.Errorf("cluster: cluster_id mismatch (expected %q, got %q)", expectedCluster, b.ClusterID)
	}
	if secret != "" {
		expectedSig := cm.signBeacon(b)
		if !hmac.Equal([]byte(expectedSig), []byte(b.Signature)) {
			return errors.New("cluster: invalid beacon HMAC signature")
		}
	}
	return nil
}

// BuildBeacon constructs a signed ClusterBeacon representing the local node and its known peers.
func (cm *ClusterMesh) BuildBeacon() ClusterBeacon {
	addr := cm.LocalAddr()
	var lastTxID uint64
	if cm.app != nil && cm.app.DB != nil {
		lastTxID = cm.app.DB.LastTxID()
	}
	var pendingJobs, dlqJobs int
	if cm.app != nil && cm.app.Queue != nil {
		qStats := cm.app.Queue.Stats()
		pendingJobs = qStats.Pending
		dlqJobs = qStats.Failed
	}

	cm.mu.RLock()
	leaderID := cm.leaderID
	leaderAddr := cm.leaderAddr
	if cm.cfg.Role == "primary" {
		leaderID = cm.cfg.NodeID
		leaderAddr = addr
	}
	b := ClusterBeacon{
		ClusterID:      cm.cfg.ClusterID,
		NodeID:         cm.cfg.NodeID,
		Addr:           addr,
		Role:           cm.cfg.Role,
		Term:           cm.cfg.Term,
		FencingToken:   cm.cfg.FencingToken,
		LeaderID:       leaderID,
		LeaderAddr:     leaderAddr,
		LastTxID:       lastTxID,
		PendingJobs:    pendingJobs,
		DeadLetterJobs: dlqJobs,
		JoinedAt:       cm.joinedAt,
		SentAt:         time.Now().UTC(),
		Metadata:       cloneStringMap(cm.cfg.Metadata),
		KnownPeers:     cm.snapshotPeersLocked(),
	}
	cm.mu.RUnlock()
	b.Signature = cm.signBeacon(b)
	return b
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

func (cm *ClusterMesh) snapshotPeersLocked() []ClusterPeerInfo {
	out := make([]ClusterPeerInfo, 0, len(cm.peers))
	for _, p := range cm.peers {
		cp := *p
		cp.Metadata = cloneStringMap(p.Metadata)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].NodeID < out[j].NodeID
	})
	return out
}

// Peers returns the sorted list of known cluster peers and their current liveness status.
func (cm *ClusterMesh) Peers() []ClusterPeerInfo {
	if cm == nil {
		return nil
	}
	cm.evaluatePeerLiveness()
	var watermarks map[string]uint64
	if cm.app != nil && cm.app.DB != nil {
		watermarks = cm.app.DB.PeerWatermarks()
	}
	cm.mu.RLock()
	peers := cm.snapshotPeersLocked()
	cm.mu.RUnlock()
	for i := range peers {
		if wm, ok := watermarks[peers[i].NodeID]; ok && wm > peers[i].ReplicatedTxID {
			peers[i].ReplicatedTxID = wm
		}
	}
	return peers
}

// Status returns a complete ClusterStatus snapshot including local watermark, consensus state, and replication metrics.
func (cm *ClusterMesh) Status() ClusterStatus {
	if cm == nil {
		return ClusterStatus{}
	}
	cm.evaluatePeerLiveness()
	addr := cm.LocalAddr()
	var lastTxID uint64
	var watermarks map[string]uint64
	var readOnlyReplica bool
	if cm.app != nil && cm.app.DB != nil {
		lastTxID = cm.app.DB.LastTxID()
		watermarks = cm.app.DB.PeerWatermarks()
		readOnlyReplica = cm.app.DB.IsReadOnlyReplica()
	}

	cm.mu.RLock()
	peers := cm.snapshotPeersLocked()
	leaderID := cm.leaderID
	leaderAddr := cm.leaderAddr
	if cm.cfg.Role == "primary" {
		leaderID = cm.cfg.NodeID
		leaderAddr = addr
	}
	wc := cm.cfg.WriteConcern
	if wc == "" {
		wc = store.WriteConcernLocal
	}
	status := ClusterStatus{
		ClusterID:        cm.cfg.ClusterID,
		NodeID:           cm.cfg.NodeID,
		Addr:             addr,
		Role:             cm.cfg.Role,
		Term:             cm.cfg.Term,
		FencingToken:     cm.cfg.FencingToken,
		LeaderID:         leaderID,
		LeaderAddr:       leaderAddr,
		VotedFor:         cm.votedFor,
		ConsensusEnabled: cm.cfg.ConsensusEnabled,
		WriteConcern:     wc,
		ReadOnlyReplica:  readOnlyReplica,
		LastTxID:         lastTxID,
		PeerWatermarks:   watermarks,
		Peers:            peers,
		Metrics: ClusterMetricsSnapshot{
			HeartbeatsSent:         cm.heartbeatsSent.Load(),
			HeartbeatsReceived:     cm.heartbeatsReceived.Load(),
			WALFramesPushed:        cm.walFramesPushed.Load(),
			WALFramesReceived:      cm.walFramesReceived.Load(),
			WALFramesApplied:       cm.walFramesApplied.Load(),
			ModelEventsPushed:      cm.modelEventsPushed.Load(),
			ModelEventsReceived:    cm.modelEventsReceived.Load(),
			ModelEventsApplied:     cm.modelEventsApplied.Load(),
			SnapshotsExported:      cm.snapshotsExported.Load(),
			SnapshotsApplied:       cm.snapshotsApplied.Load(),
			ElectionsStarted:       cm.electionsStarted.Load(),
			ElectionsWon:           cm.electionsWon.Load(),
			VotesGranted:           cm.votesGranted.Load(),
			VotesRejected:          cm.votesRejected.Load(),
			QuorumCommits:          cm.quorumCommits.Load(),
			QuorumFailures:         cm.quorumFailures.Load(),
			FencingRejections:      cm.fencingRejections.Load(),
			StepDowns:              cm.stepDowns.Load(),
			JobsStolenIn:           cm.jobsStolenIn.Load(),
			JobsStolenOut:          cm.jobsStolenOut.Load(),
			JobsDispatchedPeer:     cm.jobsDispatchedPeer.Load(),
			DLQJobsReplayed:        cm.dlqJobsReplayed.Load(),
			LocksAcquired:          cm.locksAcquired.Load(),
			LocksRejected:          cm.locksRejected.Load(),
			LocksReleased:          cm.locksReleased.Load(),
			PresenceDeltasPushed:   cm.presenceDeltasPushed.Load(),
			PresenceDeltasReceived: cm.presenceDeltasReceived.Load(),
			PresenceDeltasApplied:  cm.presenceDeltasApplied.Load(),
			SearchDeltasPushed:     cm.searchDeltasPushed.Load(),
			SearchDeltasReceived:   cm.searchDeltasReceived.Load(),
			SearchDeltasApplied:    cm.searchDeltasApplied.Load(),
			VectorDeltasPushed:     cm.vectorDeltasPushed.Load(),
			VectorDeltasReceived:   cm.vectorDeltasReceived.Load(),
			VectorDeltasApplied:    cm.vectorDeltasApplied.Load(),
			IndexSnapshotsSynced:   cm.indexSnapshotsSynced.Load(),
			ScatterGatherQueries:   cm.scatterGatherQueries.Load(),
		},
	}
	cm.mu.RUnlock()
	for i := range status.Peers {
		if wm, ok := watermarks[status.Peers[i].NodeID]; ok && wm > status.Peers[i].ReplicatedTxID {
			status.Peers[i].ReplicatedTxID = wm
		}
	}
	return status
}

func (cm *ClusterMesh) evaluatePeerLiveness() {
	now := time.Now().UTC()
	cm.mu.Lock()
	defer cm.mu.Unlock()
	for _, p := range cm.peers {
		if p.Status == "left" {
			continue
		}
		elapsed := now.Sub(p.LastSeenAt)
		if cm.cfg.DeadTimeout > 0 && elapsed >= cm.cfg.DeadTimeout {
			p.Status = "dead"
		} else if cm.cfg.SuspectTimeout > 0 && elapsed >= cm.cfg.SuspectTimeout {
			p.Status = "suspect"
		}
	}
}

// StepDown demotes the local node to "replica", updates its leadership term, fencing token,
// and recognized leader, and enables read-only replica fencing on app.DB when consensus is enabled.
func (cm *ClusterMesh) StepDown(newTerm uint64, newFencingToken uint64, newLeaderID, newLeaderAddr string) {
	if cm == nil {
		return
	}
	cm.mu.Lock()
	wasPrimaryOrCandidate := cm.cfg.Role == "primary" || cm.cfg.Role == "candidate"
	if newTerm > cm.cfg.Term {
		cm.cfg.Term = newTerm
		cm.votedFor = ""
	}
	if newFencingToken > cm.cfg.FencingToken {
		cm.cfg.FencingToken = newFencingToken
	} else if newTerm*100 > cm.cfg.FencingToken {
		cm.cfg.FencingToken = newTerm * 100
	}
	if cm.cfg.ConsensusEnabled || wasPrimaryOrCandidate {
		cm.cfg.Role = "replica"
	}
	if strings.TrimSpace(newLeaderID) != "" {
		cm.leaderID = strings.TrimSpace(newLeaderID)
	}
	if strings.TrimSpace(newLeaderAddr) != "" {
		cm.leaderAddr = strings.TrimSpace(newLeaderAddr)
	}
	cm.lastLeaderContact = time.Now().UTC()
	curTerm := cm.cfg.Term
	curToken := cm.cfg.FencingToken
	consensus := cm.cfg.ConsensusEnabled
	cm.mu.Unlock()

	if wasPrimaryOrCandidate {
		cm.stepDowns.Add(1)
	}
	if cm.app != nil && cm.app.DB != nil {
		cm.app.DB.SetReplicationTerm(curTerm)
		cm.app.DB.SetFencingToken(curToken)
		if consensus {
			cm.app.DB.SetRejectStaleFencing(true)
			cm.app.DB.SetReadOnlyReplica(true)
		}
	}
}

// IngestBeacon processes an incoming UDP Envelope v1 ClusterBeacon and merges gossiped peers.
// It returns a slice of newly discovered or behind peer addresses that should be synced over TCP.
func (cm *ClusterMesh) IngestBeacon(b ClusterBeacon, remoteFallbackAddr string) ([]ClusterPeerInfo, error) {
	if err := cm.verifyBeacon(b); err != nil {
		return nil, err
	}
	localID := cm.NodeID()
	localAddr := cm.LocalAddr()
	if b.NodeID == "" || b.NodeID == localID {
		return nil, nil
	}
	peerAddr := strings.TrimSpace(b.Addr)
	if peerAddr == "" {
		peerAddr = strings.TrimSpace(remoteFallbackAddr)
	}
	if cm.IsPeerIsolated(b.NodeID) || cm.IsPeerIsolated(peerAddr) {
		return nil, errors.New("cluster: peer isolated by partition")
	}

	now := time.Now().UTC()
	var toSync []ClusterPeerInfo

	var watermarks map[string]uint64
	if cm.app != nil && cm.app.DB != nil {
		watermarks = cm.app.DB.PeerWatermarks()
	}

	var updatedTerm uint64
	var updatedToken uint64
	var shouldStepDown bool
	var stepDownLeaderID string
	var stepDownLeaderAddr string

	cm.mu.Lock()
	existing, exists := cm.peers[b.NodeID]
	if !exists {
		info := &ClusterPeerInfo{
			NodeID:         b.NodeID,
			ClusterID:      b.ClusterID,
			Addr:           peerAddr,
			Role:           b.Role,
			Status:         "alive",
			Term:           b.Term,
			FencingToken:   b.FencingToken,
			LastTxID:       b.LastTxID,
			PendingJobs:    b.PendingJobs,
			DeadLetterJobs: b.DeadLetterJobs,
			JoinedAt:       b.JoinedAt,
			LastSeenAt:     now,
			Metadata:       cloneStringMap(b.Metadata),
		}
		cm.peers[b.NodeID] = info
		if peerAddr != "" && peerAddr != localAddr {
			toSync = append(toSync, *info)
		}
	} else {
		if peerAddr != "" {
			existing.Addr = peerAddr
		}
		existing.Role = b.Role
		existing.Status = "alive"
		if b.Term > existing.Term {
			existing.Term = b.Term
		}
		if b.FencingToken > existing.FencingToken {
			existing.FencingToken = b.FencingToken
		}
		if b.LastTxID > existing.LastTxID {
			existing.LastTxID = b.LastTxID
		}
		existing.PendingJobs = b.PendingJobs
		existing.DeadLetterJobs = b.DeadLetterJobs
		existing.LastSeenAt = now
		if len(b.Metadata) > 0 {
			existing.Metadata = cloneStringMap(b.Metadata)
		}
		if b.LastTxID > watermarks[b.NodeID] && existing.Addr != "" && existing.Addr != localAddr {
			toSync = append(toSync, *existing)
		}
	}

	// Consensus & Split-Brain Fencing evaluation on incoming beacon:
	if b.Term > cm.cfg.Term || b.FencingToken > cm.cfg.FencingToken {
		if b.Term > cm.cfg.Term {
			cm.cfg.Term = b.Term
			cm.votedFor = ""
		}
		if b.FencingToken > cm.cfg.FencingToken {
			cm.cfg.FencingToken = b.FencingToken
		}
		updatedTerm = cm.cfg.Term
		updatedToken = cm.cfg.FencingToken
		if cm.cfg.Role == "primary" || cm.cfg.Role == "candidate" {
			shouldStepDown = true
			if b.Role == "primary" {
				stepDownLeaderID = b.NodeID
				stepDownLeaderAddr = peerAddr
			} else if b.LeaderID != "" {
				stepDownLeaderID = b.LeaderID
				stepDownLeaderAddr = b.LeaderAddr
			}
		}
	}
	if b.Role == "primary" && b.Term >= cm.cfg.Term {
		cm.leaderID = b.NodeID
		cm.leaderAddr = peerAddr
		cm.lastLeaderContact = now
		if cm.cfg.ConsensusEnabled && cm.cfg.Role == "primary" && b.NodeID != localID && (b.Term > cm.cfg.Term || b.FencingToken >= cm.cfg.FencingToken) {
			shouldStepDown = true
			stepDownLeaderID = b.NodeID
			stepDownLeaderAddr = peerAddr
		}
	} else if b.LeaderID != "" && b.Term >= cm.cfg.Term && cm.leaderID == "" {
		cm.leaderID = b.LeaderID
		cm.leaderAddr = b.LeaderAddr
		cm.lastLeaderContact = now
	}

	// Merge gossiped KnownPeers transitively!
	for _, gp := range b.KnownPeers {
		if gp.NodeID == "" || gp.NodeID == localID {
			continue
		}
		if gp.Addr != "" && gp.Addr == localAddr {
			continue
		}
		if gp.Status == "left" || gp.Status == "dead" {
			continue
		}
		cur, known := cm.peers[gp.NodeID]
		if !known {
			info := &ClusterPeerInfo{
				NodeID:       gp.NodeID,
				ClusterID:    gp.ClusterID,
				Addr:         gp.Addr,
				Role:         gp.Role,
				Status:       "alive",
				Term:         gp.Term,
				FencingToken: gp.FencingToken,
				LastTxID:     gp.LastTxID,
				JoinedAt:     gp.JoinedAt,
				LastSeenAt:   now,
				Metadata:     cloneStringMap(gp.Metadata),
			}
			cm.peers[gp.NodeID] = info
			if gp.Addr != "" {
				toSync = append(toSync, *info)
			}
		} else if gp.LastTxID > cur.LastTxID {
			cur.LastTxID = gp.LastTxID
			if gp.LastTxID > watermarks[gp.NodeID] && cur.Addr != "" {
				toSync = append(toSync, *cur)
			}
		}
	}
	cm.mu.Unlock()

	if shouldStepDown {
		cm.StepDown(updatedTerm, updatedToken, stepDownLeaderID, stepDownLeaderAddr)
	} else if updatedTerm > 0 || updatedToken > 0 {
		if cm.app != nil && cm.app.DB != nil {
			if updatedTerm > 0 {
				cm.app.DB.SetReplicationTerm(updatedTerm)
			}
			if updatedToken > 0 {
				cm.app.DB.SetFencingToken(updatedToken)
			}
		}
	}

	return toSync, nil
}

// MarkPeerLeft marks a peer node as having gracefully left the cluster.
func (cm *ClusterMesh) MarkPeerLeft(nodeID string) {
	if cm == nil || strings.TrimSpace(nodeID) == "" {
		return
	}
	clean := strings.TrimSpace(nodeID)
	cm.mu.Lock()
	if p, ok := cm.peers[clean]; ok {
		p.Status = "left"
		p.LastSeenAt = time.Now().UTC()
	}
	if cm.leaderID == clean {
		cm.leaderID = ""
		cm.leaderAddr = ""
	}
	cm.mu.Unlock()
}

// PingPeerUDP sends a CLUSTER.PING datagram over UDP Envelope v1 to peerAddr,
// ingests the returned ClusterBeacon and gossiped peers, and returns the remote beacon.
func (cm *ClusterMesh) PingPeerUDP(ctx context.Context, peerAddr string) (ClusterBeacon, error) {
	peerAddr = strings.TrimSpace(peerAddr)
	if peerAddr == "" {
		return ClusterBeacon{}, errors.New("cluster: empty peer address")
	}
	if cm.IsPeerIsolated(peerAddr) {
		return ClusterBeacon{}, errors.New("cluster: peer isolated by partition")
	}
	uCfg := rawunified.DefaultUDPClientConfig(peerAddr)
	uCfg.DefaultTimeout = 1500 * time.Millisecond
	uClient, err := rawunified.NewUDPClient(uCfg)
	if err != nil {
		return ClusterBeacon{}, err
	}
	defer uClient.Close()

	beacon := cm.BuildBeacon()
	rawPayload, err := json.Marshal(beacon)
	if err != nil {
		return ClusterBeacon{}, err
	}

	cm.heartbeatsSent.Add(1)
	resp, err := uClient.Call(ctx, rawunified.UDPRequest{
		Route:      "CLUSTER.PING",
		Payload:    rawPayload,
		Idempotent: true,
	})
	if err != nil {
		return ClusterBeacon{}, err
	}
	var remoteBeacon ClusterBeacon
	if err := resp.DecodeJSON(&remoteBeacon); err != nil {
		return ClusterBeacon{}, err
	}
	cm.heartbeatsReceived.Add(1)

	toSync, err := cm.IngestBeacon(remoteBeacon, peerAddr)
	if err != nil {
		return ClusterBeacon{}, err
	}

	for _, peer := range toSync {
		_ = cm.SyncFromPeerTCP(ctx, peer.Addr)
	}
	return remoteBeacon, nil
}

// Join discovers the cluster via UDP Envelope v1 (`CLUSTER.PING`) across seedAddrs,
// transitively contacts any gossip-discovered peers over UDP Envelope v1, and establishes
// TCP Envelope v1 WAL & ModelEvent replication links (`CLUSTER.WAL.SUBSCRIBE` + snapshot/frame catch-up).
func (cm *ClusterMesh) Join(ctx context.Context, seedAddrs ...string) error {
	if cm == nil {
		return errors.New("cluster: nil ClusterMesh")
	}
	if len(seedAddrs) == 0 {
		cm.mu.RLock()
		seedAddrs = append([]string(nil), cm.cfg.SeedAddrs...)
		cm.mu.RUnlock()
	}
	localAddr := cm.LocalAddr()
	var firstErr error
	visited := make(map[string]bool)
	if localAddr != "" {
		visited[localAddr] = true
	}

	queue := make([]string, 0, len(seedAddrs))
	for _, s := range seedAddrs {
		clean := strings.TrimSpace(s)
		if clean != "" && !visited[clean] {
			queue = append(queue, clean)
		}
	}

	for len(queue) > 0 {
		addr := queue[0]
		queue = queue[1:]
		if visited[addr] {
			continue
		}
		visited[addr] = true

		remoteBeacon, err := cm.PingPeerUDP(ctx, addr)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := cm.SyncFromPeerTCP(ctx, addr); err != nil && firstErr == nil {
			firstErr = err
		}
		for _, gp := range remoteBeacon.KnownPeers {
			if gp.Addr != "" && !visited[gp.Addr] && gp.Status != "left" && gp.Status != "dead" {
				queue = append(queue, gp.Addr)
			}
		}
	}
	return firstErr
}

// Leave broadcasts a graceful CLUSTER.LEAVE notification over UDP Envelope v1 to all known peers
// and closes outbound TCP replication clients.
func (cm *ClusterMesh) Leave(ctx context.Context) error {
	if cm == nil {
		return nil
	}
	cm.StopHeartbeatLoop()
	peers := cm.Peers()
	beacon := cm.BuildBeacon()
	rawPayload, _ := json.Marshal(beacon)

	for _, p := range peers {
		if p.Addr == "" || p.Status == "left" || p.Status == "dead" {
			continue
		}
		uCfg := rawunified.DefaultUDPClientConfig(p.Addr)
		uCfg.DefaultTimeout = 500 * time.Millisecond
		if uClient, err := rawunified.NewUDPClient(uCfg); err == nil {
			_, _ = uClient.Call(ctx, rawunified.UDPRequest{
				Route:      "CLUSTER.LEAVE",
				Payload:    rawPayload,
				Idempotent: true,
			})
			_ = uClient.Close()
		}
	}

	cm.clientMu.Lock()
	for addr, cancel := range cm.tcpPushCancels {
		if cancel != nil {
			cancel()
		}
		delete(cm.tcpPushCancels, addr)
	}
	for addr, cli := range cm.tcpClients {
		_ = cli.Close()
		delete(cm.tcpClients, addr)
	}
	cm.clientMu.Unlock()
	return nil
}

// StartHeartbeatLoop starts background periodic UDP Envelope v1 heartbeats, gossip, and
// automatic Raft-lite read-replica failover elections across peers.
func (cm *ClusterMesh) StartHeartbeatLoop(ctx context.Context, interval time.Duration) {
	if cm == nil {
		return
	}
	cm.hbMu.Lock()
	if cm.hbCancel != nil {
		cm.hbMu.Unlock()
		return
	}
	if interval > 0 {
		cm.mu.Lock()
		cm.cfg.HeartbeatInterval = interval
		cm.mu.Unlock()
	} else {
		cm.mu.RLock()
		interval = cm.cfg.HeartbeatInterval
		cm.mu.RUnlock()
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	cm.hbCancel = cancel
	cm.hbDone = done
	cm.hbMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				cm.evaluatePeerLiveness()
				peers := cm.Peers()
				for _, p := range peers {
					if p.Addr == "" || p.Status == "left" {
						continue
					}
					if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
						continue
					}
					pingCtx, pCancel := context.WithTimeout(loopCtx, 1*time.Second)
					_, _ = cm.PingPeerUDP(pingCtx, p.Addr)
					pCancel()
				}
				cm.checkLeaderHealthAndMaybePromote(loopCtx)
			}
		}
	}()
}

func (cm *ClusterMesh) checkLeaderHealthAndMaybePromote(ctx context.Context) {
	if cm == nil {
		return
	}
	var localLastTxID uint64
	if cm.app != nil && cm.app.DB != nil {
		localLastTxID = cm.app.DB.LastTxID()
	}

	now := time.Now().UTC()
	cm.mu.RLock()
	consensus := cm.cfg.ConsensusEnabled
	role := cm.cfg.Role
	leaderID := cm.leaderID
	lastContact := cm.lastLeaderContact
	electionTimeout := cm.cfg.ElectionTimeout
	if electionTimeout <= 0 {
		electionTimeout = 2 * cm.cfg.SuspectTimeout
	}
	var leaderDeadOrMissing bool
	if leaderID == "" {
		leaderDeadOrMissing = true
	} else if lp, ok := cm.peers[leaderID]; ok {
		if lp.Status == "dead" || lp.Status == "left" || cm.isolatedPeers[lp.NodeID] || cm.isolatedPeers[lp.Addr] {
			leaderDeadOrMissing = true
		}
	}
	// Check if another alive replica has a strictly higher LastTxID so the most caught-up replica campaigns first.
	var betterReplicaAlive bool
	for _, p := range cm.peers {
		if p.Status == "alive" && !cm.isolatedPeers[p.NodeID] && !cm.isolatedPeers[p.Addr] {
			if p.LastTxID > localLastTxID || (p.LastTxID == localLastTxID && p.NodeID < cm.cfg.NodeID) {
				betterReplicaAlive = true
			}
		}
	}
	cm.mu.RUnlock()

	if !consensus || role == "primary" || role == "peer" {
		return
	}
	effectiveTimeout := electionTimeout
	if betterReplicaAlive {
		effectiveTimeout = electionTimeout + (electionTimeout / 2)
	}
	if leaderDeadOrMissing && now.Sub(lastContact) >= electionTimeout/2 {
		if !betterReplicaAlive || now.Sub(lastContact) >= effectiveTimeout {
			electCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, _ = cm.StartElection(electCtx)
			cancel()
		}
		return
	}
	if now.Sub(lastContact) >= effectiveTimeout {
		electCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, _ = cm.StartElection(electCtx)
		cancel()
	}
}

// StopHeartbeatLoop stops the background UDP heartbeat loop if running.
func (cm *ClusterMesh) StopHeartbeatLoop() {
	if cm == nil {
		return
	}
	cm.hbMu.Lock()
	cancel := cm.hbCancel
	done := cm.hbDone
	cm.hbCancel = nil
	cm.hbDone = nil
	cm.hbMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Close stops background heartbeats, unsubscribes local WAL/ModelEvent hooks, and closes cached TCP clients.
func (cm *ClusterMesh) Close() {
	if cm == nil {
		return
	}
	cm.StopHeartbeatLoop()
	if cm.walUnsub != nil {
		cm.walUnsub()
	}
	if cm.eventUnsub != nil {
		cm.eventUnsub()
	}
	cm.presenceSubMu.Lock()
	for k, unsub := range cm.presenceSubs {
		if unsub != nil {
			unsub()
		}
		delete(cm.presenceSubs, k)
	}
	cm.presenceSubMu.Unlock()
	cm.clientMu.Lock()
	for addr, cancel := range cm.tcpPushCancels {
		if cancel != nil {
			cancel()
		}
		delete(cm.tcpPushCancels, addr)
	}
	for addr, cli := range cm.tcpClients {
		_ = cli.Close()
		delete(cm.tcpClients, addr)
	}
	cm.clientMu.Unlock()
}

func (cm *ClusterMesh) handlePeerPushEnvelope(peerAddr string, env *rawunified.TCPEnvelope) {
	if env == nil || cm.IsPeerIsolated(peerAddr) {
		return
	}
	switch env.Route {
	case "cluster.wal.frame":
		var frame store.WALReplicationFrame
		if err := json.Unmarshal(env.Payload, &frame); err == nil {
			if cm.IsPeerIsolated(frame.NodeID) {
				return
			}
			if frame.Term > cm.Term() || frame.FencingToken > cm.FencingToken() {
				cm.StepDown(frame.Term, frame.FencingToken, frame.NodeID, peerAddr)
			}
			cm.walFramesReceived.Add(1)
			if cm.app != nil && cm.app.DB != nil {
				if applied, err := cm.app.DB.ApplyWALFrame(context.Background(), frame); err == nil && applied {
					cm.walFramesApplied.Add(1)
					cm.updatePeerReplicatedTxID(frame.NodeID, frame.TxID)
				} else if errors.Is(err, store.ErrStaleFencingToken) {
					cm.fencingRejections.Add(1)
				}
			}
		}
	case "cluster.event.push":
		var ev store.ModelEvent
		if err := json.Unmarshal(env.Payload, &ev); err == nil {
			if cm.IsPeerIsolated(ev.OriginNodeID) {
				return
			}
			cm.modelEventsReceived.Add(1)
			if cm.app != nil && cm.app.DB != nil {
				if cm.app.DB.ApplyReplicatedModelEvent(context.Background(), ev) {
					cm.modelEventsApplied.Add(1)
				}
			}
		}
	case "cluster.presence.delta":
		var delta realtime.PresenceChannelDelta
		if err := json.Unmarshal(env.Payload, &delta); err == nil {
			if cm.IsPeerIsolated(delta.OriginNodeID) {
				return
			}
			cm.presenceDeltasReceived.Add(1)
			if cm.app != nil && cm.app.Presence != nil {
				if applied, err := cm.app.Presence.ApplyDelta(context.Background(), delta); err == nil && applied {
					cm.presenceDeltasApplied.Add(1)
				}
			}
		}
	case "cluster.search.delta":
		var delta search.SearchReplicationDelta
		if err := json.Unmarshal(env.Payload, &delta); err == nil {
			if cm.IsPeerIsolated(delta.OriginNodeID) {
				return
			}
			cm.searchDeltasReceived.Add(1)
			if cm.app != nil && cm.app.Search != nil {
				if applied, err := cm.app.Search.ApplyDelta(context.Background(), delta); err == nil && applied {
					cm.searchDeltasApplied.Add(1)
				}
			}
		}
	case "cluster.vector.delta":
		var delta vector.VectorReplicationDelta
		if err := json.Unmarshal(env.Payload, &delta); err == nil {
			if cm.IsPeerIsolated(delta.OriginNodeID) {
				return
			}
			cm.vectorDeltasReceived.Add(1)
			if cm.app != nil && cm.app.Vectors != nil {
				if applied, err := cm.app.Vectors.ApplyDelta(context.Background(), delta); err == nil && applied {
					cm.vectorDeltasApplied.Add(1)
				}
			}
		}
	}
}

func (cm *ClusterMesh) getOrCreateTCPClient(peerAddr string) (*rawunified.TCPClient, bool, error) {
	peerAddr = strings.TrimSpace(peerAddr)
	if peerAddr == "" {
		return nil, false, errors.New("cluster: empty peer TCP address")
	}
	cm.clientMu.Lock()
	defer cm.clientMu.Unlock()
	if existing, ok := cm.tcpClients[peerAddr]; ok {
		return existing, false, nil
	}

	pushCtx, pushCancel := context.WithCancel(context.Background())
	pushQueue := make(chan *rawunified.TCPEnvelope, 256)

	tCfg := rawunified.DefaultTCPClientConfig(peerAddr)
	tCfg.PushHandler = func(env *rawunified.TCPEnvelope) {
		if env == nil || cm.IsPeerIsolated(peerAddr) {
			return
		}
		cp := env.Clone()
		select {
		case <-pushCtx.Done():
			return
		case pushQueue <- cp:
		default:
			go cm.handlePeerPushEnvelope(peerAddr, cp)
		}
	}

	cli, err := rawunified.NewTCPClient(tCfg)
	if err != nil {
		pushCancel()
		return nil, false, err
	}
	go func() {
		for {
			select {
			case <-pushCtx.Done():
				return
			case env := <-pushQueue:
				cm.handlePeerPushEnvelope(peerAddr, env)
			}
		}
	}()
	cm.tcpClients[peerAddr] = cli
	cm.tcpPushCancels[peerAddr] = pushCancel
	return cli, true, nil
}

func (cm *ClusterMesh) updatePeerReplicatedTxID(nodeID string, txID uint64) {
	if nodeID == "" || txID == 0 {
		return
	}
	cm.mu.Lock()
	if p, ok := cm.peers[nodeID]; ok {
		if txID > p.ReplicatedTxID {
			p.ReplicatedTxID = txID
		}
		if txID > p.LastTxID {
			p.LastTxID = txID
		}
		p.LastSeenAt = time.Now().UTC()
	}
	cm.mu.Unlock()
}

// SyncFromPeerTCP establishes a TCP Envelope v1 WAL subscription (`CLUSTER.WAL.SUBSCRIBE`) to peerAddr
// and performs incremental WAL frame pull (`CLUSTER.WAL.PULL`) or full snapshot bootstrap (`CLUSTER.SNAPSHOT.EXPORT`).
func (cm *ClusterMesh) SyncFromPeerTCP(ctx context.Context, peerAddr string) error {
	peerAddr = strings.TrimSpace(peerAddr)
	if peerAddr == "" || peerAddr == cm.LocalAddr() {
		return nil
	}
	cli, isNew, err := cm.getOrCreateTCPClient(peerAddr)
	if err != nil {
		return err
	}

	// Determine highest TxID we have already applied from this peer (if known).
	var sinceTxID uint64
	var peerNodeID string
	cm.mu.RLock()
	for _, p := range cm.peers {
		if p.Addr == peerAddr {
			peerNodeID = p.NodeID
			break
		}
	}
	cm.mu.RUnlock()
	if peerNodeID != "" && cm.app != nil && cm.app.DB != nil {
		sinceTxID = cm.app.DB.PeerWatermarks()[peerNodeID]
	}

	if isNew {
		subReq, _ := json.Marshal(map[string]any{
			"node_id":     cm.NodeID(),
			"addr":        cm.LocalAddr(),
			"since_tx_id": sinceTxID,
		})
		resp, err := cli.Call(ctx, rawunified.TCPRequest{
			Route:      "CLUSTER.WAL.SUBSCRIBE",
			Payload:    subReq,
			Idempotent: true,
		})
		if err != nil {
			return err
		}
		var subOut struct {
			Status         string `json:"status"`
			SubID          string `json:"sub_id"`
			NodeID         string `json:"node_id"`
			LastTxID       uint64 `json:"last_tx_id"`
			ReplayedFrames int    `json:"replayed_frames"`
			NeedSnapshot   bool   `json:"need_snapshot"`
		}
		_ = json.Unmarshal(resp.Payload, &subOut)
		if subOut.NeedSnapshot {
			_ = cm.SyncPresenceFromPeerTCP(ctx, peerAddr)
			if cm.AutoReplicateIndexes() {
				_ = cm.SyncIndexesFromPeerTCP(ctx, peerAddr)
			}
			return cm.PullSnapshotTCP(ctx, peerAddr)
		}
	}

	// Also pull any missed frames since sinceTxID directly via CLUSTER.WAL.PULL.
	pullReq, _ := json.Marshal(map[string]any{
		"node_id":     cm.NodeID(),
		"since_tx_id": sinceTxID,
	})
	pullResp, err := cli.Call(ctx, rawunified.TCPRequest{
		Route:      "CLUSTER.WAL.PULL",
		Payload:    pullReq,
		Idempotent: true,
	})
	if err != nil {
		return err
	}
	var pullOut struct {
		NodeID       string                      `json:"node_id"`
		NeedSnapshot bool                        `json:"need_snapshot"`
		LastTxID     uint64                      `json:"last_tx_id"`
		Frames       []store.WALReplicationFrame `json:"frames"`
	}
	if err := json.Unmarshal(pullResp.Payload, &pullOut); err != nil {
		return err
	}
	if pullOut.NeedSnapshot {
		_ = cm.SyncPresenceFromPeerTCP(ctx, peerAddr)
		if cm.AutoReplicateIndexes() {
			_ = cm.SyncIndexesFromPeerTCP(ctx, peerAddr)
		}
		return cm.PullSnapshotTCP(ctx, peerAddr)
	}
	if cm.app != nil && cm.app.DB != nil {
		for _, frame := range pullOut.Frames {
			cm.walFramesReceived.Add(1)
			applied, applyErr := cm.app.DB.ApplyWALFrame(ctx, frame)
			if applyErr != nil {
				return applyErr
			}
			if applied {
				cm.walFramesApplied.Add(1)
				cm.updatePeerReplicatedTxID(frame.NodeID, frame.TxID)
			}
		}
	}
	_ = cm.SyncPresenceFromPeerTCP(ctx, peerAddr)
	if cm.AutoReplicateIndexes() {
		_ = cm.SyncIndexesFromPeerTCP(ctx, peerAddr)
	}
	return nil
}

// PullSnapshotTCP fetches a full ReplicationSnapshot from peerAddr over TCP Envelope v1 (`CLUSTER.SNAPSHOT.EXPORT`)
// and applies it to the local database.
func (cm *ClusterMesh) PullSnapshotTCP(ctx context.Context, peerAddr string) error {
	cli, _, err := cm.getOrCreateTCPClient(peerAddr)
	if err != nil {
		return err
	}
	resp, err := cli.Call(ctx, rawunified.TCPRequest{
		Route:      "CLUSTER.SNAPSHOT.EXPORT",
		Payload:    []byte("{}"),
		Idempotent: true,
	})
	if err != nil {
		return err
	}
	var snap store.ReplicationSnapshot
	if err := json.Unmarshal(resp.Payload, &snap); err != nil {
		return err
	}
	if cm.app == nil || cm.app.DB == nil {
		return nil
	}
	applied, err := cm.app.DB.ApplyReplicationSnapshot(ctx, snap)
	if err != nil {
		return err
	}
	if applied {
		cm.snapshotsApplied.Add(1)
		cm.updatePeerReplicatedTxID(snap.NodeID, snap.LastTxID)
	}
	return nil
}

func (cm *ClusterMesh) registerTCPSubscriber(conn *rawunified.TCPConn, nodeID, addr string) {
	if conn == nil {
		return
	}
	cm.tcpSubMu.Lock()
	cm.tcpSubscribers[conn.ID()] = &clusterTCPSubscriber{
		nodeID: strings.TrimSpace(nodeID),
		addr:   strings.TrimSpace(addr),
		conn:   conn,
	}
	cm.tcpSubMu.Unlock()
}

func (cm *ClusterMesh) unregisterTCPSubscriber(conn *rawunified.TCPConn) {
	if conn == nil {
		return
	}
	cm.tcpSubMu.Lock()
	delete(cm.tcpSubscribers, conn.ID())
	cm.tcpSubMu.Unlock()
}

func (cm *ClusterMesh) broadcastLocalWALFrame(ctx context.Context, frame store.WALReplicationFrame) {
	if cm == nil || cm.Role() == "replica" {
		return
	}
	if frame.NodeID == "" {
		frame.NodeID = cm.NodeID()
	}
	rawFrame, err := json.Marshal(frame)
	if err != nil {
		return
	}

	// 1. Push to all subscribed TCP connections ("cluster.wal.frame")
	cm.tcpSubMu.RLock()
	subs := make([]*clusterTCPSubscriber, 0, len(cm.tcpSubscribers))
	for _, s := range cm.tcpSubscribers {
		subs = append(subs, s)
	}
	cm.tcpSubMu.RUnlock()

	var deadConns []*rawunified.TCPConn
	for _, sub := range subs {
		if sub.nodeID != "" && sub.nodeID == frame.NodeID {
			continue
		}
		if cm.IsPeerIsolated(sub.nodeID) || cm.IsPeerIsolated(sub.addr) {
			continue
		}
		if err := sub.conn.SendPush("cluster.wal.frame", rawFrame, nil); err != nil {
			deadConns = append(deadConns, sub.conn)
		} else {
			cm.walFramesPushed.Add(1)
		}
	}
	for _, dc := range deadConns {
		cm.unregisterTCPSubscriber(dc)
	}

	// 2. Actively push over TCP Envelope v1 ("CLUSTER.WAL.PUSH") to all alive peers
	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		if p.ReplicatedTxID >= frame.TxID {
			continue
		}
		cli, _, err := cm.getOrCreateTCPClient(p.Addr)
		if err != nil {
			continue
		}
		pushCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		resp, err := cli.Call(pushCtx, rawunified.TCPRequest{
			Route:      "CLUSTER.WAL.PUSH",
			Payload:    rawFrame,
			Idempotent: true,
		})
		cancel()
		if err == nil {
			var pushRes struct {
				Applied      bool   `json:"applied"`
				StaleFencing bool   `json:"stale_fencing"`
				CurrentTerm  uint64 `json:"current_term"`
				FencingToken uint64 `json:"fencing_token"`
				LeaderID     string `json:"leader_id"`
				LeaderAddr   string `json:"leader_addr"`
			}
			_ = json.Unmarshal(resp.Payload, &pushRes)
			if pushRes.StaleFencing {
				cm.fencingRejections.Add(1)
				cm.StepDown(pushRes.CurrentTerm, pushRes.FencingToken, pushRes.LeaderID, pushRes.LeaderAddr)
				return
			}
			cm.walFramesPushed.Add(1)
			cm.updatePeerReplicatedTxID(p.NodeID, frame.TxID)
		}
	}
}

func (cm *ClusterMesh) broadcastLocalModelEvent(ctx context.Context, ev store.ModelEvent) {
	if cm == nil || cm.Role() == "replica" || ev.Replicated {
		return
	}
	if ev.OriginNodeID == "" {
		ev.OriginNodeID = cm.NodeID()
	}
	rawEv, err := json.Marshal(ev)
	if err != nil {
		return
	}

	// 1. Push to all subscribed TCP connections ("cluster.event.push")
	cm.tcpSubMu.RLock()
	subs := make([]*clusterTCPSubscriber, 0, len(cm.tcpSubscribers))
	for _, s := range cm.tcpSubscribers {
		subs = append(subs, s)
	}
	cm.tcpSubMu.RUnlock()

	for _, sub := range subs {
		if sub.nodeID != "" && sub.nodeID == ev.OriginNodeID {
			continue
		}
		if cm.IsPeerIsolated(sub.nodeID) || cm.IsPeerIsolated(sub.addr) {
			continue
		}
		if err := sub.conn.SendPush("cluster.event.push", rawEv, nil); err == nil {
			cm.modelEventsPushed.Add(1)
		}
	}

	// 2. Actively push over TCP Envelope v1 ("CLUSTER.EVENT.PUSH") to all alive peers
	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		cli, _, err := cm.getOrCreateTCPClient(p.Addr)
		if err != nil {
			continue
		}
		pushCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if _, err := cli.Call(pushCtx, rawunified.TCPRequest{
			Route:      "CLUSTER.EVENT.PUSH",
			Payload:    rawEv,
			Idempotent: true,
		}); err == nil {
			cm.modelEventsPushed.Add(1)
		}
		cancel()
	}
}

func (cm *ClusterMesh) signVoteRequest(req ClusterVoteRequest) string {
	cm.mu.RLock()
	secret := cm.cfg.SharedSecret
	cm.mu.RUnlock()
	if secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "vote_req|%s|%s|%s|%d|%d|%d", req.ClusterID, req.CandidateID, req.CandidateAddr, req.Term, req.FencingToken, req.LastTxID)
	return hex.EncodeToString(mac.Sum(nil))
}

func (cm *ClusterMesh) verifyVoteRequest(req ClusterVoteRequest) error {
	cm.mu.RLock()
	expectedCluster := cm.cfg.ClusterID
	secret := cm.cfg.SharedSecret
	cm.mu.RUnlock()

	if req.ClusterID != "" && expectedCluster != "" && req.ClusterID != expectedCluster {
		return fmt.Errorf("cluster: vote cluster_id mismatch (expected %q, got %q)", expectedCluster, req.ClusterID)
	}
	if secret != "" {
		expectedSig := cm.signVoteRequest(req)
		if !hmac.Equal([]byte(expectedSig), []byte(req.Signature)) {
			return errors.New("cluster: invalid vote request HMAC signature")
		}
	}
	return nil
}

func (cm *ClusterMesh) signVoteResponse(resp ClusterVoteResponse) string {
	cm.mu.RLock()
	secret := cm.cfg.SharedSecret
	cm.mu.RUnlock()
	if secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "vote_resp|%s|%s|%d|%d|%v|%d", resp.ClusterID, resp.VoterID, resp.Term, resp.FencingToken, resp.VoteGranted, resp.LastTxID)
	return hex.EncodeToString(mac.Sum(nil))
}

// HandleVoteRequest processes an incoming Raft-lite ClusterVoteRequest over UDP or TCP Envelope v1.
func (cm *ClusterMesh) HandleVoteRequest(req ClusterVoteRequest, remoteFallbackAddr string) (ClusterVoteResponse, error) {
	if cm == nil {
		return ClusterVoteResponse{}, errors.New("cluster: nil ClusterMesh")
	}
	if err := cm.verifyVoteRequest(req); err != nil {
		cm.votesRejected.Add(1)
		return ClusterVoteResponse{}, err
	}
	candidateAddr := strings.TrimSpace(req.CandidateAddr)
	if candidateAddr == "" {
		candidateAddr = strings.TrimSpace(remoteFallbackAddr)
	}
	if cm.IsPeerIsolated(req.CandidateID) || cm.IsPeerIsolated(candidateAddr) {
		return ClusterVoteResponse{}, errors.New("cluster: candidate isolated by partition")
	}

	var localLastTxID uint64
	if cm.app != nil && cm.app.DB != nil {
		localLastTxID = cm.app.DB.LastTxID()
	}

	var steppedDown bool
	var curTerm, curToken uint64
	var consensus bool

	cm.mu.Lock()
	// Ensure candidate is tracked in peers table
	if req.CandidateID != "" && req.CandidateID != cm.cfg.NodeID {
		now := time.Now().UTC()
		if existing, ok := cm.peers[req.CandidateID]; !ok {
			cm.peers[req.CandidateID] = &ClusterPeerInfo{
				NodeID:       req.CandidateID,
				ClusterID:    req.ClusterID,
				Addr:         candidateAddr,
				Role:         "candidate",
				Status:       "alive",
				Term:         req.Term,
				FencingToken: req.FencingToken,
				LastTxID:     req.LastTxID,
				JoinedAt:     now,
				LastSeenAt:   now,
			}
		} else {
			if candidateAddr != "" {
				existing.Addr = candidateAddr
			}
			existing.Status = "alive"
			existing.LastSeenAt = now
			if req.LastTxID > existing.LastTxID {
				existing.LastTxID = req.LastTxID
			}
		}
	}

	resp := ClusterVoteResponse{
		ClusterID: cm.cfg.ClusterID,
		VoterID:   cm.cfg.NodeID,
		LastTxID:  localLastTxID,
	}

	if req.Term < cm.cfg.Term {
		resp.Term = cm.cfg.Term
		resp.FencingToken = cm.cfg.FencingToken
		resp.VoteGranted = false
		resp.Reason = "stale_term"
		resp.LeaderID = cm.leaderID
		resp.LeaderAddr = cm.leaderAddr
		cm.mu.Unlock()
		resp.Signature = cm.signVoteResponse(resp)
		cm.votesRejected.Add(1)
		return resp, nil
	}

	if req.Term > cm.cfg.Term {
		cm.cfg.Term = req.Term
		if req.FencingToken > cm.cfg.FencingToken {
			cm.cfg.FencingToken = req.FencingToken
		} else if req.Term*100 > cm.cfg.FencingToken {
			cm.cfg.FencingToken = req.Term * 100
		}
		cm.votedFor = ""
		if cm.cfg.Role == "primary" || cm.cfg.Role == "candidate" {
			cm.cfg.Role = "replica"
			steppedDown = true
		}
	}

	curTerm = cm.cfg.Term
	curToken = cm.cfg.FencingToken
	consensus = cm.cfg.ConsensusEnabled
	resp.Term = curTerm
	resp.FencingToken = curToken

	// Raft log up-to-date check: candidate must have at least as recent a LastTxID as the voter.
	if req.LastTxID < localLastTxID {
		resp.VoteGranted = false
		resp.Reason = "candidate_log_behind"
		resp.LeaderID = cm.leaderID
		resp.LeaderAddr = cm.leaderAddr
		cm.mu.Unlock()
	} else if cm.votedFor != "" && cm.votedFor != req.CandidateID {
		resp.VoteGranted = false
		resp.Reason = "already_voted_in_term"
		resp.LeaderID = cm.leaderID
		resp.LeaderAddr = cm.leaderAddr
		cm.mu.Unlock()
	} else {
		cm.votedFor = req.CandidateID
		cm.lastLeaderContact = time.Now().UTC()
		resp.VoteGranted = true
		resp.Reason = "granted"
		cm.mu.Unlock()
	}

	if steppedDown {
		cm.stepDowns.Add(1)
	}
	if cm.app != nil && cm.app.DB != nil {
		cm.app.DB.SetReplicationTerm(curTerm)
		cm.app.DB.SetFencingToken(curToken)
		if consensus && steppedDown {
			cm.app.DB.SetRejectStaleFencing(true)
			cm.app.DB.SetReadOnlyReplica(true)
		}
	}

	resp.Signature = cm.signVoteResponse(resp)
	if resp.VoteGranted {
		cm.votesGranted.Add(1)
	} else {
		cm.votesRejected.Add(1)
	}
	return resp, nil
}

// HandleLeaderAnnounce processes a newly elected primary's authority announcement (`CLUSTER.LEADER.ANNOUNCE`).
func (cm *ClusterMesh) HandleLeaderAnnounce(beacon ClusterBeacon, remoteFallbackAddr string) error {
	if cm == nil {
		return errors.New("cluster: nil ClusterMesh")
	}
	toSync, err := cm.IngestBeacon(beacon, remoteFallbackAddr)
	if err != nil {
		return err
	}
	if beacon.Role == "primary" && beacon.NodeID != cm.NodeID() {
		leaderAddr := strings.TrimSpace(beacon.Addr)
		if leaderAddr == "" {
			leaderAddr = strings.TrimSpace(remoteFallbackAddr)
		}
		cm.StepDown(beacon.Term, beacon.FencingToken, beacon.NodeID, leaderAddr)
	}
	go func(peers []ClusterPeerInfo) {
		for _, p := range peers {
			syncCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = cm.SyncFromPeerTCP(syncCtx, p.Addr)
			cancel()
		}
	}(toSync)
	return nil
}

// AnnounceLeadership broadcasts this primary node's authority (Term, FencingToken, LeaderID)
// over both UDP (`CLUSTER.PING`) and TCP (`CLUSTER.LEADER.ANNOUNCE`) to all reachable peers.
func (cm *ClusterMesh) AnnounceLeadership(ctx context.Context) {
	if cm == nil || cm.Role() != "primary" {
		return
	}
	beacon := cm.BuildBeacon()
	rawBeacon, err := json.Marshal(beacon)
	if err != nil {
		return
	}
	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		pCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
		_, _ = cm.PingPeerUDP(pCtx, p.Addr)
		if cli, _, err := cm.getOrCreateTCPClient(p.Addr); err == nil {
			_, _ = cli.Call(pCtx, rawunified.TCPRequest{
				Route:      "CLUSTER.LEADER.ANNOUNCE",
				Payload:    rawBeacon,
				Idempotent: true,
			})
		}
		cancel()
	}
}

// StartElection initiates a term-based Raft-lite leader election across all known voting cluster peers
// over UDP Envelope v1 (with TCP Envelope v1 fallback). If a majority of voting nodes grant their vote,
// this node promotes itself to "primary", increments the cluster FencingToken, unlocks local writes,
// and announces its leadership to fence any stale primaries.
func (cm *ClusterMesh) StartElection(ctx context.Context) (bool, error) {
	if cm == nil {
		return false, errors.New("cluster: nil ClusterMesh")
	}
	cm.electionMu.Lock()
	defer cm.electionMu.Unlock()

	localAddr := cm.LocalAddr()
	var localLastTxID uint64
	if cm.app != nil && cm.app.DB != nil {
		localLastTxID = cm.app.DB.LastTxID()
	}

	cm.mu.Lock()
	cm.cfg.ConsensusEnabled = true
	cm.cfg.Term++
	newTerm := cm.cfg.Term
	nextToken := cm.cfg.FencingToken + 1
	if newTerm*100 > nextToken {
		nextToken = newTerm * 100
	}
	cm.cfg.FencingToken = nextToken
	cm.cfg.Role = "candidate"
	cm.votedFor = cm.cfg.NodeID
	cm.lastLeaderContact = time.Now().UTC()
	clusterID := cm.cfg.ClusterID
	localNodeID := cm.cfg.NodeID

	var votingPeers []ClusterPeerInfo
	for _, p := range cm.peers {
		if p.Status == "left" || p.Addr == "" || p.Addr == localAddr {
			continue
		}
		votingPeers = append(votingPeers, *p)
	}
	cm.mu.Unlock()

	cm.electionsStarted.Add(1)
	if cm.app != nil && cm.app.DB != nil {
		cm.app.DB.SetReplicationTerm(newTerm)
		cm.app.DB.SetFencingToken(nextToken)
		cm.app.DB.SetRejectStaleFencing(true)
	}

	totalVoters := 1 + len(votingPeers)
	quorum := (totalVoters / 2) + 1
	votes := 1 // Vote for self

	if votes >= quorum {
		cm.promoteToPrimary(ctx, newTerm, nextToken)
		return true, nil
	}

	voteReq := ClusterVoteRequest{
		ClusterID:     clusterID,
		CandidateID:   localNodeID,
		CandidateAddr: localAddr,
		Term:          newTerm,
		FencingToken:  nextToken,
		LastTxID:      localLastTxID,
	}
	voteReq.Signature = cm.signVoteRequest(voteReq)
	rawReq, _ := json.Marshal(voteReq)

	type voteResult struct {
		resp ClusterVoteResponse
		err  error
	}
	resCh := make(chan voteResult, len(votingPeers))
	for _, peer := range votingPeers {
		go func(p ClusterPeerInfo) {
			if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
				resCh <- voteResult{err: errors.New("cluster: peer isolated")}
				return
			}
			vCtx, vCancel := context.WithTimeout(ctx, 800*time.Millisecond)
			defer vCancel()

			// 1. Request vote over UDP Envelope v1 (`CLUSTER.VOTE.REQUEST`)
			uCfg := rawunified.DefaultUDPClientConfig(p.Addr)
			uCfg.DefaultTimeout = 500 * time.Millisecond
			if uClient, err := rawunified.NewUDPClient(uCfg); err == nil {
				uResp, callErr := uClient.Call(vCtx, rawunified.UDPRequest{
					Route:      "CLUSTER.VOTE.REQUEST",
					Payload:    rawReq,
					Idempotent: true,
				})
				_ = uClient.Close()
				if callErr == nil {
					var vr ClusterVoteResponse
					if decErr := uResp.DecodeJSON(&vr); decErr == nil {
						resCh <- voteResult{resp: vr}
						return
					}
				}
			}

			// 2. Fallback to TCP Envelope v1 (`CLUSTER.VOTE.REQUEST`)
			if cli, _, err := cm.getOrCreateTCPClient(p.Addr); err == nil {
				tResp, callErr := cli.Call(vCtx, rawunified.TCPRequest{
					Route:      "CLUSTER.VOTE.REQUEST",
					Payload:    rawReq,
					Idempotent: true,
				})
				if callErr == nil {
					var vr ClusterVoteResponse
					if decErr := json.Unmarshal(tResp.Payload, &vr); decErr == nil {
						resCh <- voteResult{resp: vr}
						return
					}
				}
			}
			resCh <- voteResult{err: errors.New("cluster: vote request unreachable")}
		}(peer)
	}

	var highestPeerTerm uint64
	var highestPeerToken uint64
	var discoveredLeaderID string
	var discoveredLeaderAddr string

	for i := 0; i < len(votingPeers); i++ {
		vr := <-resCh
		if vr.err != nil {
			continue
		}
		if vr.resp.Term > newTerm || vr.resp.FencingToken > nextToken {
			if vr.resp.Term > highestPeerTerm {
				highestPeerTerm = vr.resp.Term
			}
			if vr.resp.FencingToken > highestPeerToken {
				highestPeerToken = vr.resp.FencingToken
			}
			if vr.resp.LeaderID != "" {
				discoveredLeaderID = vr.resp.LeaderID
				discoveredLeaderAddr = vr.resp.LeaderAddr
			}
			continue
		}
		if vr.resp.VoteGranted && vr.resp.Term == newTerm {
			votes++
		}
	}

	if highestPeerTerm > newTerm || highestPeerToken > nextToken {
		cm.StepDown(highestPeerTerm, highestPeerToken, discoveredLeaderID, discoveredLeaderAddr)
		return false, store.ErrStaleFencingToken
	}

	if votes >= quorum {
		cm.promoteToPrimary(ctx, newTerm, nextToken)
		return true, nil
	}

	cm.StepDown(newTerm, nextToken, discoveredLeaderID, discoveredLeaderAddr)
	return false, fmt.Errorf("%w: election got %d/%d votes in term %d", store.ErrWriteQuorumFailed, votes, quorum, newTerm)
}

func (cm *ClusterMesh) promoteToPrimary(ctx context.Context, term, fencingToken uint64) {
	addr := cm.LocalAddr()
	cm.mu.Lock()
	if cm.cfg.Term > term {
		cm.mu.Unlock()
		return
	}
	cm.cfg.Term = term
	if fencingToken > cm.cfg.FencingToken {
		cm.cfg.FencingToken = fencingToken
	}
	cm.cfg.Role = "primary"
	cm.leaderID = cm.cfg.NodeID
	cm.leaderAddr = addr
	cm.lastLeaderContact = time.Now().UTC()
	curToken := cm.cfg.FencingToken
	cm.mu.Unlock()

	cm.electionsWon.Add(1)
	if cm.app != nil && cm.app.DB != nil {
		cm.app.DB.SetReplicationTerm(term)
		cm.app.DB.SetFencingToken(curToken)
		cm.app.DB.SetRejectStaleFencing(true)
		cm.app.DB.SetReadOnlyReplica(false)
	}
	cm.AnnounceLeadership(ctx)
}

func (cm *ClusterMesh) replicateQuorumWALFrame(ctx context.Context, frame store.WALReplicationFrame, concern store.WriteConcern) error {
	if cm == nil {
		return nil
	}
	localAddr := cm.LocalAddr()
	cm.mu.RLock()
	consensus := cm.cfg.ConsensusEnabled
	role := cm.cfg.Role
	if frame.NodeID == "" {
		frame.NodeID = cm.cfg.NodeID
	}
	if frame.Term == 0 {
		frame.Term = cm.cfg.Term
	}
	if frame.FencingToken == 0 {
		frame.FencingToken = cm.cfg.FencingToken
	}
	var votingPeers []ClusterPeerInfo
	for _, p := range cm.peers {
		if p.Status == "left" || p.Addr == "" || p.Addr == localAddr {
			continue
		}
		votingPeers = append(votingPeers, *p)
	}
	cm.mu.RUnlock()

	if consensus && role != "primary" {
		cm.quorumFailures.Add(1)
		return store.ErrReadOnlyReplica
	}

	totalVoters := 1 + len(votingPeers)
	acksNeeded := (totalVoters / 2) + 1
	if concern == store.WriteConcernAll {
		acksNeeded = totalVoters
	}
	acks := 1 // Local primary counts as 1 vote
	if acks >= acksNeeded {
		cm.quorumCommits.Add(1)
		return nil
	}

	rawFrame, err := json.Marshal(frame)
	if err != nil {
		return err
	}

	type pushResult struct {
		nodeID       string
		acked        bool
		staleFencing bool
		peerTerm     uint64
		peerToken    uint64
		leaderID     string
		leaderAddr   string
	}
	resCh := make(chan pushResult, len(votingPeers))
	for _, peer := range votingPeers {
		go func(p ClusterPeerInfo) {
			if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
				resCh <- pushResult{nodeID: p.NodeID}
				return
			}
			cli, _, err := cm.getOrCreateTCPClient(p.Addr)
			if err != nil {
				resCh <- pushResult{nodeID: p.NodeID}
				return
			}
			pCtx, pCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer pCancel()
			resp, err := cli.Call(pCtx, rawunified.TCPRequest{
				Route:      "CLUSTER.WAL.PUSH",
				Payload:    rawFrame,
				Idempotent: true,
			})
			if err != nil {
				resCh <- pushResult{nodeID: p.NodeID}
				return
			}
			var pushOut struct {
				Applied      bool   `json:"applied"`
				StaleFencing bool   `json:"stale_fencing"`
				CurrentTerm  uint64 `json:"current_term"`
				FencingToken uint64 `json:"fencing_token"`
				LeaderID     string `json:"leader_id"`
				LeaderAddr   string `json:"leader_addr"`
			}
			_ = json.Unmarshal(resp.Payload, &pushOut)
			if pushOut.StaleFencing {
				resCh <- pushResult{
					nodeID:       p.NodeID,
					staleFencing: true,
					peerTerm:     pushOut.CurrentTerm,
					peerToken:    pushOut.FencingToken,
					leaderID:     pushOut.LeaderID,
					leaderAddr:   pushOut.LeaderAddr,
				}
				return
			}
			resCh <- pushResult{
				nodeID: p.NodeID,
				acked:  true,
			}
		}(peer)
	}

	for i := 0; i < len(votingPeers); i++ {
		pr := <-resCh
		if pr.staleFencing {
			cm.fencingRejections.Add(1)
			cm.quorumFailures.Add(1)
			cm.StepDown(pr.peerTerm, pr.peerToken, pr.leaderID, pr.leaderAddr)
			return store.ErrStaleFencingToken
		}
		if pr.acked {
			acks++
			cm.walFramesPushed.Add(1)
			cm.updatePeerReplicatedTxID(pr.nodeID, frame.TxID)
		}
	}

	if acks >= acksNeeded {
		cm.quorumCommits.Add(1)
		return nil
	}
	cm.quorumFailures.Add(1)
	return fmt.Errorf("%w: got %d/%d acks across %d cluster members", store.ErrWriteQuorumFailed, acks, acksNeeded, totalVoters)
}

// =============================================================================
// Distributed Cron Singleton Locks (`OnOneServer()`) over TCP Envelope v1
// =============================================================================

func (cm *ClusterMesh) cleanupExpiredLocksLocked(now time.Time) {
	for k, lock := range cm.activeLocks {
		if lock == nil || !now.Before(lock.ExpiresAt) {
			delete(cm.activeLocks, k)
		}
	}
	for k, exp := range cm.claimedOccurrences {
		if !now.Before(exp) {
			delete(cm.claimedOccurrences, k)
		}
	}
}

// HandleLockAcquire processes an incoming singleton schedule lock acquisition request (`CLUSTER.LOCK.ACQUIRE`)
// on the coordinator node. It tracks both active locks (`scheduleID`) and claimed occurrence slots
// (`scheduleID::occurrenceID`) so fast tasks that finish and release before slower peers tick for the same
// occurrence still prevent duplicate execution across the cluster.
func (cm *ClusterMesh) HandleLockAcquire(req ClusterLockRequest) (ClusterLockResponse, error) {
	if cm == nil {
		return ClusterLockResponse{}, errors.New("cluster: nil ClusterMesh")
	}
	scheduleID := strings.TrimSpace(req.ScheduleID)
	if scheduleID == "" {
		return ClusterLockResponse{}, errors.New("cluster: empty schedule_id")
	}
	occID := strings.TrimSpace(req.OccurrenceID)
	holderID := strings.TrimSpace(req.NodeID)
	if holderID == "" {
		holderID = cm.NodeID()
	}
	if cm.IsPeerIsolated(holderID) || cm.IsPeerIsolated(req.NodeAddr) {
		return ClusterLockResponse{}, errors.New("cluster: lock requester isolated by partition")
	}
	ttl := req.TTL
	if ttl <= 0 {
		ttl = 30 * time.Second
	}

	now := time.Now().UTC()
	occKey := scheduleID + "::" + occID

	cm.lockMu.Lock()
	defer cm.lockMu.Unlock()
	cm.cleanupExpiredLocksLocked(now)

	// 1. Check if this specific occurrence slot was already claimed by another server.
	if occID != "" {
		if exp, claimed := cm.claimedOccurrences[occKey]; claimed && now.Before(exp) {
			if existing, ok := cm.activeLocks[scheduleID]; ok && existing.HolderNodeID == holderID && existing.OccurrenceID == occID {
				return ClusterLockResponse{
					Acquired:    true,
					Reason:      "reacquired_same_holder",
					Coordinator: cm.NodeID(),
					Lock:        *existing,
				}, nil
			}
			cm.locksRejected.Add(1)
			var curLock ClusterDistributedLock
			if existing, ok := cm.activeLocks[scheduleID]; ok && existing != nil {
				curLock = *existing
			}
			return ClusterLockResponse{
				Acquired:    false,
				Reason:      "occurrence_already_claimed",
				Coordinator: cm.NodeID(),
				Lock:        curLock,
			}, nil
		}
	}

	// 2. Check if another node currently holds an active lock for this schedule.
	if existing, active := cm.activeLocks[scheduleID]; active && existing != nil && now.Before(existing.ExpiresAt) {
		if existing.HolderNodeID != holderID {
			cm.locksRejected.Add(1)
			return ClusterLockResponse{
				Acquired:    false,
				Reason:      "schedule_lock_held",
				Coordinator: cm.NodeID(),
				Lock:        *existing,
			}, nil
		}
	}

	// 3. Grant singleton lock & claim the occurrence slot.
	var randBytes [4]byte
	_, _ = rand.Read(randBytes[:])
	fencing := cm.FencingToken()
	token := fmt.Sprintf("lock-%s-%d-%s", cm.NodeID(), fencing, hex.EncodeToString(randBytes[:]))
	expiresAt := now.Add(ttl)
	lock := ClusterDistributedLock{
		Key:          occKey,
		ScheduleID:   scheduleID,
		OccurrenceID: occID,
		HolderNodeID: holderID,
		HolderAddr:   strings.TrimSpace(req.NodeAddr),
		Token:        token,
		FencingToken: fencing,
		AcquiredAt:   now,
		ExpiresAt:    expiresAt,
	}
	cm.activeLocks[scheduleID] = &lock
	if occID != "" {
		cm.claimedOccurrences[occKey] = expiresAt
	}
	cm.locksAcquired.Add(1)
	return ClusterLockResponse{
		Acquired:    true,
		Reason:      "granted",
		Coordinator: cm.NodeID(),
		Lock:        lock,
	}, nil
}

// HandleLockRenew processes a singleton lock lease renewal (`CLUSTER.LOCK.RENEW`) on the coordinator node.
func (cm *ClusterMesh) HandleLockRenew(req ClusterLockRequest) (ClusterLockResponse, error) {
	if cm == nil {
		return ClusterLockResponse{}, errors.New("cluster: nil ClusterMesh")
	}
	scheduleID := strings.TrimSpace(req.ScheduleID)
	holderID := strings.TrimSpace(req.NodeID)
	ttl := req.TTL
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	now := time.Now().UTC()

	cm.lockMu.Lock()
	defer cm.lockMu.Unlock()
	cm.cleanupExpiredLocksLocked(now)

	existing, active := cm.activeLocks[scheduleID]
	if !active || existing == nil || existing.HolderNodeID != holderID || (req.Token != "" && existing.Token != req.Token) {
		return ClusterLockResponse{
			Acquired:    false,
			Reason:      "lock_not_held",
			Coordinator: cm.NodeID(),
		}, nil
	}
	existing.ExpiresAt = now.Add(ttl)
	if existing.OccurrenceID != "" {
		cm.claimedOccurrences[scheduleID+"::"+existing.OccurrenceID] = existing.ExpiresAt
	}
	return ClusterLockResponse{
		Acquired:    true,
		Reason:      "renewed",
		Coordinator: cm.NodeID(),
		Lock:        *existing,
	}, nil
}

// HandleLockRelease releases the active lock for scheduleID (`CLUSTER.LOCK.RELEASE`) while preserving
// the claimed occurrence slot until its TTL expires so other servers ticking slightly later for the same
// occurrence still skip duplicate execution.
func (cm *ClusterMesh) HandleLockRelease(req ClusterLockRequest) error {
	if cm == nil {
		return errors.New("cluster: nil ClusterMesh")
	}
	scheduleID := strings.TrimSpace(req.ScheduleID)
	holderID := strings.TrimSpace(req.NodeID)

	cm.lockMu.Lock()
	defer cm.lockMu.Unlock()
	existing, active := cm.activeLocks[scheduleID]
	if active && existing != nil && existing.HolderNodeID == holderID && (req.Token == "" || existing.Token == req.Token) {
		delete(cm.activeLocks, scheduleID)
		cm.locksReleased.Add(1)
	}
	return nil
}

// lockCoordinatorCandidates returns the ordered list of candidate coordinator addresses (elected primary first,
// followed by alive non-isolated cluster members ordered deterministically by NodeID ascending).
func (cm *ClusterMesh) lockCoordinatorCandidates() []string {
	localAddr := cm.LocalAddr()
	localID := cm.NodeID()

	type member struct {
		nodeID string
		addr   string
	}
	var members []member
	if localID != "" {
		members = append(members, member{nodeID: localID, addr: localAddr})
	}

	cm.mu.RLock()
	leaderID := cm.leaderID
	leaderAddr := cm.leaderAddr
	if cm.cfg.Role == "primary" {
		leaderID = localID
		leaderAddr = localAddr
	}
	for _, p := range cm.peers {
		if p.Status == "left" || p.Status == "dead" || p.Addr == "" {
			continue
		}
		if cm.isolatedPeers[p.NodeID] || cm.isolatedPeers[p.Addr] {
			continue
		}
		members = append(members, member{nodeID: p.NodeID, addr: p.Addr})
	}
	cm.mu.RUnlock()

	sort.Slice(members, func(i, j int) bool {
		return members[i].nodeID < members[j].nodeID
	})

	var out []string
	seen := make(map[string]bool)
	if leaderAddr != "" && !cm.IsPeerIsolated(leaderID) && !cm.IsPeerIsolated(leaderAddr) {
		out = append(out, leaderAddr)
		seen[leaderAddr] = true
	}
	for _, m := range members {
		key := m.addr
		if key == "" {
			key = "local"
		}
		if !seen[key] {
			out = append(out, m.addr)
			seen[key] = true
		}
	}
	return out
}

// AcquireDistributedLock acquires a cluster-wide singleton lock (`CLUSTER.LOCK.ACQUIRE`) over TCP Envelope v1.
func (cm *ClusterMesh) AcquireDistributedLock(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (ClusterLockResponse, error) {
	if cm == nil {
		return ClusterLockResponse{}, errors.New("cluster: nil ClusterMesh")
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	req := ClusterLockRequest{
		ClusterID:    cm.Status().ClusterID,
		ScheduleID:   scheduleID,
		OccurrenceID: occurrenceID,
		NodeID:       cm.NodeID(),
		NodeAddr:     cm.LocalAddr(),
		TTL:          ttl,
	}
	localAddr := cm.LocalAddr()
	candidates := cm.lockCoordinatorCandidates()
	if len(candidates) == 0 {
		return cm.HandleLockAcquire(req)
	}

	rawReq, _ := json.Marshal(req)
	for _, coordAddr := range candidates {
		if coordAddr == "" || coordAddr == localAddr {
			return cm.HandleLockAcquire(req)
		}
		cli, _, err := cm.getOrCreateTCPClient(coordAddr)
		if err != nil {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		resp, callErr := cli.Call(callCtx, rawunified.TCPRequest{
			Route:      "CLUSTER.LOCK.ACQUIRE",
			Payload:    rawReq,
			Idempotent: true,
		})
		cancel()
		if callErr != nil {
			continue
		}
		var lockResp ClusterLockResponse
		if err := json.Unmarshal(resp.Payload, &lockResp); err == nil {
			if lockResp.Acquired {
				cm.locksAcquired.Add(1)
			} else {
				cm.locksRejected.Add(1)
			}
			return lockResp, nil
		}
	}
	return cm.HandleLockAcquire(req)
}

// RenewDistributedLock renews a cluster-wide singleton lock (`CLUSTER.LOCK.RENEW`) over TCP Envelope v1.
func (cm *ClusterMesh) RenewDistributedLock(ctx context.Context, scheduleID, occurrenceID, token string, ttl time.Duration) (ClusterLockResponse, error) {
	if cm == nil {
		return ClusterLockResponse{}, errors.New("cluster: nil ClusterMesh")
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	req := ClusterLockRequest{
		ClusterID:    cm.Status().ClusterID,
		ScheduleID:   scheduleID,
		OccurrenceID: occurrenceID,
		NodeID:       cm.NodeID(),
		NodeAddr:     cm.LocalAddr(),
		Token:        token,
		TTL:          ttl,
	}
	localAddr := cm.LocalAddr()
	candidates := cm.lockCoordinatorCandidates()
	rawReq, _ := json.Marshal(req)
	for _, coordAddr := range candidates {
		if coordAddr == "" || coordAddr == localAddr {
			return cm.HandleLockRenew(req)
		}
		cli, _, err := cm.getOrCreateTCPClient(coordAddr)
		if err != nil {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		resp, callErr := cli.Call(callCtx, rawunified.TCPRequest{
			Route:      "CLUSTER.LOCK.RENEW",
			Payload:    rawReq,
			Idempotent: true,
		})
		cancel()
		if callErr != nil {
			continue
		}
		var lockResp ClusterLockResponse
		if err := json.Unmarshal(resp.Payload, &lockResp); err == nil {
			return lockResp, nil
		}
	}
	return cm.HandleLockRenew(req)
}

// ReleaseDistributedLock releases a cluster-wide singleton lock (`CLUSTER.LOCK.RELEASE`) over TCP Envelope v1.
func (cm *ClusterMesh) ReleaseDistributedLock(ctx context.Context, scheduleID, occurrenceID, token string) error {
	if cm == nil {
		return nil
	}
	req := ClusterLockRequest{
		ClusterID:    cm.Status().ClusterID,
		ScheduleID:   scheduleID,
		OccurrenceID: occurrenceID,
		NodeID:       cm.NodeID(),
		NodeAddr:     cm.LocalAddr(),
		Token:        token,
	}
	localAddr := cm.LocalAddr()
	candidates := cm.lockCoordinatorCandidates()
	rawReq, _ := json.Marshal(req)
	for _, coordAddr := range candidates {
		if coordAddr == "" || coordAddr == localAddr {
			return cm.HandleLockRelease(req)
		}
		cli, _, err := cm.getOrCreateTCPClient(coordAddr)
		if err != nil {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		_, callErr := cli.Call(callCtx, rawunified.TCPRequest{
			Route:      "CLUSTER.LOCK.RELEASE",
			Payload:    rawReq,
			Idempotent: true,
		})
		cancel()
		if callErr == nil {
			cm.locksReleased.Add(1)
			return nil
		}
	}
	return cm.HandleLockRelease(req)
}

type clusterSchedulerLeaseCoordinator struct {
	cm *ClusterMesh
}

func (c *clusterSchedulerLeaseCoordinator) Acquire(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (scheduler.LeaseToken, bool, error) {
	resp, err := c.cm.AcquireDistributedLock(ctx, scheduleID, occurrenceID, ttl)
	if err != nil {
		return scheduler.LeaseToken{}, false, err
	}
	if !resp.Acquired {
		return scheduler.LeaseToken{}, false, nil
	}
	return scheduler.LeaseToken{
		OwnerID:    c.cm.NodeID(),
		ScheduleID: scheduleID,
		FenceToken: resp.Lock.FencingToken,
		ExpiresAt:  resp.Lock.ExpiresAt,
	}, true, nil
}

func (c *clusterSchedulerLeaseCoordinator) Renew(ctx context.Context, token scheduler.LeaseToken, ttl time.Duration) (scheduler.LeaseToken, error) {
	resp, err := c.cm.RenewDistributedLock(ctx, token.ScheduleID, "", "", ttl)
	if err != nil {
		return scheduler.LeaseToken{}, err
	}
	if !resp.Acquired {
		return scheduler.LeaseToken{}, errors.New("cluster: lease renewal rejected")
	}
	token.ExpiresAt = resp.Lock.ExpiresAt
	return token, nil
}

func (c *clusterSchedulerLeaseCoordinator) Release(ctx context.Context, token scheduler.LeaseToken) error {
	return c.cm.ReleaseDistributedLock(ctx, token.ScheduleID, "", "")
}

// SchedulerLeaseCoordinator returns a scheduler.LeaseCoordinator backed by the ClusterMesh over TCP Envelope v1.
func (cm *ClusterMesh) SchedulerLeaseCoordinator() scheduler.LeaseCoordinator {
	return &clusterSchedulerLeaseCoordinator{cm: cm}
}

// QueueDistributedLocker returns a queue.DistributedLockFunc backed by the ClusterMesh over TCP Envelope v1.
func (cm *ClusterMesh) QueueDistributedLocker() queue.DistributedLockFunc {
	return func(ctx context.Context, taskName, slotKey string, ttl time.Duration) (bool, func(), error) {
		resp, err := cm.AcquireDistributedLock(ctx, taskName, slotKey, ttl)
		if err != nil || !resp.Acquired {
			return false, nil, err
		}
		release := func() {
			relCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			_ = cm.ReleaseDistributedLock(relCtx, taskName, slotKey, resp.Lock.Token)
		}
		return true, release, nil
	}
}

// =============================================================================
// Cluster-Wide Work Stealing & Job Dispatch over TCP Envelope v1
// =============================================================================

// StealWorkFromPeerTCP steals up to max ready pending jobs from peerAddr over TCP Envelope v1 (`CLUSTER.QUEUE.STEAL`)
// and enqueues them into the local node's queue for execution.
func (cm *ClusterMesh) StealWorkFromPeerTCP(ctx context.Context, peerAddr string, max int, queues ...string) ([]queue.Job, error) {
	if cm == nil || cm.app == nil || cm.app.Queue == nil {
		return nil, errors.New("cluster: queue not initialized")
	}
	peerAddr = strings.TrimSpace(peerAddr)
	if peerAddr == "" || peerAddr == cm.LocalAddr() {
		return nil, nil
	}
	if cm.IsPeerIsolated(peerAddr) {
		return nil, errors.New("cluster: peer isolated by partition")
	}
	if max <= 0 {
		max = 10
	}
	cli, _, err := cm.getOrCreateTCPClient(peerAddr)
	if err != nil {
		return nil, err
	}
	reqPayload, _ := json.Marshal(map[string]any{
		"node_id": cm.NodeID(),
		"max":     max,
		"queues":  queues,
	})
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resp, err := cli.Call(callCtx, rawunified.TCPRequest{
		Route:      "CLUSTER.QUEUE.STEAL",
		Payload:    reqPayload,
		Idempotent: false,
	})
	if err != nil {
		return nil, err
	}
	var stealOut struct {
		NodeID string      `json:"node_id"`
		Stolen int         `json:"stolen"`
		Jobs   []queue.Job `json:"jobs"`
	}
	if err := json.Unmarshal(resp.Payload, &stealOut); err != nil {
		return nil, err
	}
	if len(stealOut.Jobs) == 0 {
		return nil, nil
	}
	accepted, err := cm.app.Queue.AcceptStolenJobs(ctx, stealOut.Jobs...)
	if len(accepted) > 0 {
		cm.jobsStolenIn.Add(uint64(len(accepted)))
	}
	return accepted, err
}

// StealWorkFromPeers scans all alive, non-isolated peers in the cluster (prioritizing busy peers with
// the most pending jobs) and steals up to maxPerPeer ready jobs from each over TCP Envelope v1.
func (cm *ClusterMesh) StealWorkFromPeers(ctx context.Context, maxPerPeer int, queues ...string) ([]queue.Job, error) {
	if cm == nil {
		return nil, errors.New("cluster: nil ClusterMesh")
	}
	if maxPerPeer <= 0 {
		maxPerPeer = 10
	}
	peers := cm.Peers()
	localAddr := cm.LocalAddr()

	var candidates []ClusterPeerInfo
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		candidates = append(candidates, p)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].PendingJobs != candidates[j].PendingJobs {
			return candidates[i].PendingJobs > candidates[j].PendingJobs
		}
		return candidates[i].NodeID < candidates[j].NodeID
	})

	var allStolen []queue.Job
	var firstErr error
	for _, p := range candidates {
		stolen, err := cm.StealWorkFromPeerTCP(ctx, p.Addr, maxPerPeer, queues...)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if len(stolen) > 0 {
			allStolen = append(allStolen, stolen...)
		}
	}
	return allStolen, firstErr
}

// DispatchJobToPeerTCP dispatches one or more jobs directly to peerAddr's queue over TCP Envelope v1 (`CLUSTER.QUEUE.DISPATCH`).
func (cm *ClusterMesh) DispatchJobToPeerTCP(ctx context.Context, peerAddr string, jobs ...queue.Job) ([]queue.Job, error) {
	if cm == nil {
		return nil, errors.New("cluster: nil ClusterMesh")
	}
	peerAddr = strings.TrimSpace(peerAddr)
	if peerAddr == "" {
		return nil, errors.New("cluster: empty peer address")
	}
	if cm.IsPeerIsolated(peerAddr) {
		return nil, errors.New("cluster: peer isolated by partition")
	}
	cli, _, err := cm.getOrCreateTCPClient(peerAddr)
	if err != nil {
		return nil, err
	}
	rawReq, _ := json.Marshal(map[string]any{
		"node_id": cm.NodeID(),
		"jobs":    jobs,
	})
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resp, err := cli.Call(callCtx, rawunified.TCPRequest{
		Route:      "CLUSTER.QUEUE.DISPATCH",
		Payload:    rawReq,
		Idempotent: false,
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Accepted int         `json:"accepted"`
		Jobs     []queue.Job `json:"jobs"`
	}
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		return nil, err
	}
	cm.jobsDispatchedPeer.Add(uint64(len(out.Jobs)))
	return out.Jobs, nil
}

// =============================================================================
// Cluster-Wide Dead-Letter Queue (DLQ) Inspection & Replay over TCP Envelope v1
// =============================================================================

// ClusterDeadLetters inspects dead-letter queues across the local node and all alive peers over TCP Envelope v1 (`CLUSTER.DLQ.LIST`).
func (cm *ClusterMesh) ClusterDeadLetters(ctx context.Context) ([]ClusterDeadLetterEntry, error) {
	if cm == nil {
		return nil, errors.New("cluster: nil ClusterMesh")
	}
	var entries []ClusterDeadLetterEntry
	localID := cm.NodeID()
	localAddr := cm.LocalAddr()
	if cm.app != nil && cm.app.Queue != nil {
		for _, j := range cm.app.Queue.DeadLetters() {
			entries = append(entries, ClusterDeadLetterEntry{
				NodeID:   localID,
				NodeAddr: localAddr,
				Job:      j,
			})
		}
	}

	peers := cm.Peers()
	var firstErr error
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		cli, _, err := cm.getOrCreateTCPClient(p.Addr)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		resp, callErr := cli.Call(callCtx, rawunified.TCPRequest{
			Route:      "CLUSTER.DLQ.LIST",
			Payload:    []byte("{}"),
			Idempotent: true,
		})
		cancel()
		if callErr != nil {
			if firstErr == nil {
				firstErr = callErr
			}
			continue
		}
		var peerDLQ struct {
			NodeID string      `json:"node_id"`
			Addr   string      `json:"addr"`
			Jobs   []queue.Job `json:"jobs"`
		}
		if err := json.Unmarshal(resp.Payload, &peerDLQ); err == nil {
			nID := peerDLQ.NodeID
			if nID == "" {
				nID = p.NodeID
			}
			nAddr := peerDLQ.Addr
			if nAddr == "" {
				nAddr = p.Addr
			}
			for _, j := range peerDLQ.Jobs {
				entries = append(entries, ClusterDeadLetterEntry{
					NodeID:   nID,
					NodeAddr: nAddr,
					Job:      j,
				})
			}
		}
	}
	return entries, firstErr
}

// ReplayClusterDeadLetters replays dead-lettered jobs matching jobID (or all dead-lettered jobs across the cluster
// when jobID is "" or "*") over TCP Envelope v1 (`CLUSTER.DLQ.REPLAY`).
// When stealToLocal is true, dead-lettered jobs on remote peers are extracted over TCP and imported/replayed
// directly on the local node's queue!
func (cm *ClusterMesh) ReplayClusterDeadLetters(ctx context.Context, jobID string, stealToLocal ...bool) (int, error) {
	if cm == nil {
		return 0, errors.New("cluster: nil ClusterMesh")
	}
	jobID = strings.TrimSpace(jobID)
	steal := len(stealToLocal) > 0 && stealToLocal[0]
	totalReplayed := 0

	// 1. Replay matching dead-letter jobs on the local node first.
	if cm.app != nil && cm.app.Queue != nil {
		if jobID == "" || jobID == "*" {
			n, err := cm.app.Queue.ReplayAllDeadLetters(ctx)
			if err == nil && n > 0 {
				totalReplayed += n
				cm.dlqJobsReplayed.Add(uint64(n))
			}
		} else {
			if _, err := cm.app.Queue.ReplayDeadLetter(ctx, jobID); err == nil {
				totalReplayed++
				cm.dlqJobsReplayed.Add(1)
				return totalReplayed, nil
			}
		}
	}

	// 2. Replay or extract-and-replay across all alive cluster peers over TCP Envelope v1 (`CLUSTER.DLQ.REPLAY`).
	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	var firstErr error
	reqPayload, _ := json.Marshal(map[string]any{
		"node_id":         cm.NodeID(),
		"job_id":          jobID,
		"steal_to_caller": steal,
	})

	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		cli, _, err := cm.getOrCreateTCPClient(p.Addr)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		resp, callErr := cli.Call(callCtx, rawunified.TCPRequest{
			Route:      "CLUSTER.DLQ.REPLAY",
			Payload:    reqPayload,
			Idempotent: false,
		})
		cancel()
		if callErr != nil {
			if firstErr == nil {
				firstErr = callErr
			}
			continue
		}
		var replayOut struct {
			NodeID    string      `json:"node_id"`
			Replayed  int         `json:"replayed"`
			Extracted []queue.Job `json:"extracted,omitempty"`
		}
		if err := json.Unmarshal(resp.Payload, &replayOut); err != nil {
			continue
		}
		if steal && len(replayOut.Extracted) > 0 && cm.app != nil && cm.app.Queue != nil {
			for _, extJob := range replayOut.Extracted {
				if _, impErr := cm.app.Queue.ImportAndReplayDeadLetter(ctx, extJob); impErr == nil {
					totalReplayed++
					cm.dlqJobsReplayed.Add(1)
				}
			}
		} else if replayOut.Replayed > 0 {
			totalReplayed += replayOut.Replayed
			cm.dlqJobsReplayed.Add(uint64(replayOut.Replayed))
		}
		if jobID != "" && jobID != "*" && totalReplayed > 0 {
			break
		}
	}
	return totalReplayed, firstErr
}

// =============================================================================
// Realtime Collaborative Presence & CRDT Channels (ClusterMesh + Multiprotocol)
// =============================================================================

func (cm *ClusterMesh) broadcastLocalPresenceDelta(ctx context.Context, delta realtime.PresenceChannelDelta) {
	if cm == nil || delta.Replicated {
		return
	}
	if delta.OriginNodeID == "" {
		delta.OriginNodeID = cm.NodeID()
	}
	// Strip the full Snapshot from peer-to-peer delta broadcasts to keep payloads compact;
	// receiving peers reconstruct the converged snapshot locally from Member/RemovedMember/CRDTDelta.
	wireDelta := delta
	wireDelta.Snapshot = nil
	wireDelta.CRDT = nil
	rawDelta, err := json.Marshal(wireDelta)
	if err != nil {
		return
	}

	// 1. Push to all subscribed TCP connections ("cluster.presence.delta")
	cm.tcpSubMu.RLock()
	subs := make([]*clusterTCPSubscriber, 0, len(cm.tcpSubscribers))
	for _, s := range cm.tcpSubscribers {
		subs = append(subs, s)
	}
	cm.tcpSubMu.RUnlock()

	for _, sub := range subs {
		if sub.nodeID != "" && sub.nodeID == delta.OriginNodeID {
			continue
		}
		if cm.IsPeerIsolated(sub.nodeID) || cm.IsPeerIsolated(sub.addr) {
			continue
		}
		if err := sub.conn.SendPush("cluster.presence.delta", rawDelta, nil); err == nil {
			cm.presenceDeltasPushed.Add(1)
		}
	}

	// 2. Actively push over TCP Envelope v1 ("CLUSTER.PRESENCE.DELTA") with UDP fallback to all alive peers
	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if p.NodeID == delta.OriginNodeID {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		pushed := false
		if cli, _, err := cm.getOrCreateTCPClient(p.Addr); err == nil {
			pushCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			if _, callErr := cli.Call(pushCtx, rawunified.TCPRequest{
				Route:      "CLUSTER.PRESENCE.DELTA",
				Payload:    rawDelta,
				Idempotent: true,
			}); callErr == nil {
				cm.presenceDeltasPushed.Add(1)
				pushed = true
			}
			cancel()
		}
		if !pushed {
			uCfg := rawunified.DefaultUDPClientConfig(p.Addr)
			uCfg.DefaultTimeout = 500 * time.Millisecond
			if uClient, err := rawunified.NewUDPClient(uCfg); err == nil {
				pushCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
				if _, uErr := uClient.Call(pushCtx, rawunified.UDPRequest{
					Route:      "CLUSTER.PRESENCE.DELTA",
					Payload:    rawDelta,
					Idempotent: true,
				}); uErr == nil {
					cm.presenceDeltasPushed.Add(1)
				}
				cancel()
				_ = uClient.Close()
			}
		}
	}
}

// SyncPresenceFromPeerTCP pulls the converged Presence & CRDT ChannelStateSnapshots from peerAddr
// over TCP Envelope v1 (`CLUSTER.PRESENCE.SNAPSHOT`) and merges them into `app.Presence` (anti-entropy).
func (cm *ClusterMesh) SyncPresenceFromPeerTCP(ctx context.Context, peerAddr string, channels ...string) error {
	if cm == nil || cm.app == nil || cm.app.Presence == nil {
		return nil
	}
	peerAddr = strings.TrimSpace(peerAddr)
	if peerAddr == "" || peerAddr == cm.LocalAddr() || cm.IsPeerIsolated(peerAddr) {
		return nil
	}
	cli, _, err := cm.getOrCreateTCPClient(peerAddr)
	if err != nil {
		return err
	}
	reqPayload, _ := json.Marshal(map[string]any{
		"node_id":  cm.NodeID(),
		"channels": channels,
	})
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resp, err := cli.Call(callCtx, rawunified.TCPRequest{
		Route:      "CLUSTER.PRESENCE.SNAPSHOT",
		Payload:    reqPayload,
		Idempotent: true,
	})
	if err != nil {
		return err
	}
	var out struct {
		NodeID    string                                   `json:"node_id"`
		Snapshots map[string]realtime.ChannelStateSnapshot `json:"snapshots"`
	}
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		return err
	}
	if len(out.Snapshots) > 0 {
		merged, err := cm.app.Presence.MergeSnapshot(ctx, out.Snapshots)
		if err != nil {
			return err
		}
		if merged > 0 {
			cm.presenceDeltasApplied.Add(uint64(merged))
		}
	}
	return nil
}

func (cm *ClusterMesh) registerPresenceSub(key string, unsub func()) {
	cm.presenceSubMu.Lock()
	if prev, ok := cm.presenceSubs[key]; ok && prev != nil {
		prev()
	}
	cm.presenceSubs[key] = unsub
	cm.presenceSubMu.Unlock()
}

// UnsubscribePresence removes a client's real-time presence subscription for channel (and marks the member departed if joined).
func (cm *ClusterMesh) UnsubscribePresence(peerKey, channel string) {
	if cm == nil {
		return
	}
	key := peerKey + "|" + strings.TrimSpace(channel)
	cm.presenceSubMu.Lock()
	unsub, ok := cm.presenceSubs[key]
	if ok {
		delete(cm.presenceSubs, key)
	}
	cm.presenceSubMu.Unlock()
	if ok && unsub != nil {
		unsub()
	}
}

// SubscribePresenceWS subscribes a WebSocket session/connection to real-time Presence & CRDT updates on channel,
// optionally joining member, and streaming `"presence.delta"` envelopes.
func (cm *ClusterMesh) SubscribePresenceWS(
	ctx context.Context,
	session *rawunified.WSSession,
	conn *rawunified.WSConn,
	channel string,
	member *realtime.PresenceMember,
) (realtime.ChannelStateSnapshot, error) {
	if cm == nil || cm.app == nil || cm.app.Presence == nil {
		return realtime.ChannelStateSnapshot{}, errors.New("mvc: PresenceHub is not initialized")
	}
	peerID := ""
	if session != nil {
		peerID = session.ID()
	} else if conn != nil {
		peerID = conn.RemoteAddr()
	}
	if member != nil && strings.TrimSpace(member.Transport) == "" {
		member.Transport = "ws"
	}
	subKey := "ws:" + peerID + "|" + strings.TrimSpace(channel)
	snap, unsub, err := cm.app.Presence.Subscribe(ctx, channel, member, func(dCtx context.Context, delta realtime.PresenceChannelDelta) {
		wsEnv, err := rawunified.NewWSEventEnvelope("presence.delta", delta)
		if err != nil {
			return
		}
		var sendErr error
		if session != nil {
			sendErr = session.SendEnvelope(wsEnv)
		} else if conn != nil {
			raw, _ := json.Marshal(delta)
			sendErr = conn.WriteText(dCtx, string(raw))
		}
		if sendErr != nil {
			go cm.UnsubscribePresence("ws:"+peerID, channel)
		}
	})
	if err != nil {
		return realtime.ChannelStateSnapshot{}, err
	}
	cm.registerPresenceSub(subKey, unsub)
	return snap, nil
}

// SubscribePresenceTCP subscribes a TCP Envelope v1 connection to real-time Presence & CRDT updates on channel,
// optionally joining member, and pushing `"presence.delta.<channel>"` MsgServerPush frames.
func (cm *ClusterMesh) SubscribePresenceTCP(
	ctx context.Context,
	conn *rawunified.TCPConn,
	channel string,
	member *realtime.PresenceMember,
) (realtime.ChannelStateSnapshot, error) {
	if cm == nil || cm.app == nil || cm.app.Presence == nil || conn == nil {
		return realtime.ChannelStateSnapshot{}, errors.New("mvc: TCP connection and PresenceHub are required")
	}
	if member != nil && strings.TrimSpace(member.Transport) == "" {
		member.Transport = "tcp"
	}
	cleanCh := strings.TrimSpace(channel)
	subKey := fmt.Sprintf("tcp:%d|%s", conn.ID(), cleanCh)
	snap, unsub, err := cm.app.Presence.Subscribe(ctx, cleanCh, member, func(_ context.Context, delta realtime.PresenceChannelDelta) {
		raw, err := json.Marshal(delta)
		if err != nil {
			return
		}
		if err := conn.SendPush("presence.delta."+cleanCh, raw, map[string]string{
			"channel": cleanCh,
			"kind":    delta.Kind,
		}); err != nil {
			go cm.UnsubscribePresence(fmt.Sprintf("tcp:%d", conn.ID()), cleanCh)
		}
	})
	if err != nil {
		return realtime.ChannelStateSnapshot{}, err
	}
	cm.registerPresenceSub(subKey, unsub)
	return snap, nil
}

// SubscribePresenceUDP subscribes a UDP Envelope v1 endpoint to real-time Presence & CRDT updates on channel,
// optionally joining member, and pushing `"presence.delta.<channel>"` UDPMsgDatagram frames.
func (cm *ClusterMesh) SubscribePresenceUDP(
	ctx context.Context,
	pc net.PacketConn,
	remoteAddr net.Addr,
	channel string,
	member *realtime.PresenceMember,
) (realtime.ChannelStateSnapshot, error) {
	if cm == nil || cm.app == nil || cm.app.Presence == nil || pc == nil || remoteAddr == nil {
		return realtime.ChannelStateSnapshot{}, errors.New("mvc: UDP packetConn, remoteAddr, and PresenceHub are required")
	}
	if member != nil && strings.TrimSpace(member.Transport) == "" {
		member.Transport = "udp"
	}
	cleanCh := strings.TrimSpace(channel)
	subKey := "udp:" + remoteAddr.String() + "|" + cleanCh
	snap, unsub, err := cm.app.Presence.Subscribe(ctx, cleanCh, member, func(_ context.Context, delta realtime.PresenceChannelDelta) {
		udpDelta := delta
		raw, err := json.Marshal(udpDelta)
		if err != nil {
			return
		}
		// Keep UDP push datagrams comfortably within MTU by omitting redundant full Snapshot if large.
		if len(raw) > 1024 {
			udpDelta.Snapshot = nil
			raw, _ = json.Marshal(udpDelta)
		}
		wire, err := rawunified.EncodeUDPEnvelope(&rawunified.UDPEnvelope{
			Version:    1,
			Type:       rawunified.UDPMsgDatagram,
			Flags:      1, // uudp.FlagCompressed
			StatusCode: rawunified.UDPStatusOK,
			Route:      "presence.delta." + cleanCh,
			Metadata: map[string]string{
				"channel": cleanCh,
				"kind":    delta.Kind,
			},
			Payload: raw,
		})
		if err != nil {
			return
		}
		if _, err := pc.WriteTo(wire, remoteAddr); err != nil {
			go cm.UnsubscribePresence("udp:"+remoteAddr.String(), cleanCh)
		}
	})
	if err != nil {
		return realtime.ChannelStateSnapshot{}, err
	}
	cm.registerPresenceSub(subKey, unsub)
	return snap, nil
}

// =============================================================================
// Distributed Full-Text (BM25F) & Vector (HNSW) Shard/Replica Synchronization
// & Scatter-Gather Federated Hybrid RAG (`CLUSTER.RAG.SEARCH`)
// =============================================================================

// ConfigureIndexSharding configures consistent-hash shard assignment and replica filtering
// simultaneously on both `app.Search` (BM25F) and `app.Vectors` (HNSW).
func (cm *ClusterMesh) ConfigureIndexSharding(totalShards int, ownedShards []int, replicaAll bool) {
	if cm == nil || cm.app == nil {
		return
	}
	if cm.app.Search != nil {
		cm.app.Search.SetShardConfig(search.ShardConfig{
			TotalShards: totalShards,
			OwnedShards: ownedShards,
			ReplicaAll:  replicaAll,
		})
	}
	if cm.app.Vectors != nil {
		cm.app.Vectors.SetShardConfig(vector.ShardConfig{
			TotalShards: totalShards,
			OwnedShards: ownedShards,
			ReplicaAll:  replicaAll,
		})
	}
}

// SetAutoReplicateIndexes enables or disables automatic peer-to-peer delta & snapshot replication
// for `app.Search` and `app.Vectors`.
func (cm *ClusterMesh) SetAutoReplicateIndexes(enabled bool) {
	if cm == nil {
		return
	}
	cm.autoReplicateIndexes.Store(enabled)
}

// AutoReplicateIndexes reports whether automatic BM25F and HNSW delta replication is enabled.
func (cm *ClusterMesh) AutoReplicateIndexes() bool {
	if cm == nil {
		return false
	}
	return cm.autoReplicateIndexes.Load()
}

func (cm *ClusterMesh) broadcastLocalSearchDelta(ctx context.Context, delta search.SearchReplicationDelta) {
	if cm == nil || delta.Replicated || !cm.AutoReplicateIndexes() {
		return
	}
	if delta.OriginNodeID == "" {
		delta.OriginNodeID = cm.NodeID()
		delta.Checksum = search.ComputeSearchDeltaChecksum(delta)
	}
	rawDelta, err := json.Marshal(delta)
	if err != nil {
		return
	}

	cm.tcpSubMu.RLock()
	subs := make([]*clusterTCPSubscriber, 0, len(cm.tcpSubscribers))
	for _, s := range cm.tcpSubscribers {
		subs = append(subs, s)
	}
	cm.tcpSubMu.RUnlock()

	for _, sub := range subs {
		if sub.nodeID != "" && sub.nodeID == delta.OriginNodeID {
			continue
		}
		if cm.IsPeerIsolated(sub.nodeID) || cm.IsPeerIsolated(sub.addr) {
			continue
		}
		if err := sub.conn.SendPush("cluster.search.delta", rawDelta, nil); err == nil {
			cm.searchDeltasPushed.Add(1)
		}
	}

	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if p.NodeID == delta.OriginNodeID {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		pushed := false
		if cli, _, err := cm.getOrCreateTCPClient(p.Addr); err == nil {
			pushCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			if _, callErr := cli.Call(pushCtx, rawunified.TCPRequest{
				Route:      "CLUSTER.SEARCH.DELTA",
				Payload:    rawDelta,
				Idempotent: true,
			}); callErr == nil {
				cm.searchDeltasPushed.Add(1)
				pushed = true
			}
			cancel()
		}
		if !pushed {
			uCfg := rawunified.DefaultUDPClientConfig(p.Addr)
			uCfg.DefaultTimeout = 500 * time.Millisecond
			if uClient, err := rawunified.NewUDPClient(uCfg); err == nil {
				pushCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
				if _, uErr := uClient.Call(pushCtx, rawunified.UDPRequest{
					Route:      "CLUSTER.SEARCH.DELTA",
					Payload:    rawDelta,
					Idempotent: true,
				}); uErr == nil {
					cm.searchDeltasPushed.Add(1)
				}
				cancel()
				_ = uClient.Close()
			}
		}
	}
}

func (cm *ClusterMesh) broadcastLocalVectorDelta(ctx context.Context, delta vector.VectorReplicationDelta) {
	if cm == nil || delta.Replicated || !cm.AutoReplicateIndexes() {
		return
	}
	if delta.OriginNodeID == "" {
		delta.OriginNodeID = cm.NodeID()
		delta.Checksum = vector.ComputeVectorDeltaChecksum(delta)
	}
	rawDelta, err := json.Marshal(delta)
	if err != nil {
		return
	}

	cm.tcpSubMu.RLock()
	subs := make([]*clusterTCPSubscriber, 0, len(cm.tcpSubscribers))
	for _, s := range cm.tcpSubscribers {
		subs = append(subs, s)
	}
	cm.tcpSubMu.RUnlock()

	for _, sub := range subs {
		if sub.nodeID != "" && sub.nodeID == delta.OriginNodeID {
			continue
		}
		if cm.IsPeerIsolated(sub.nodeID) || cm.IsPeerIsolated(sub.addr) {
			continue
		}
		if err := sub.conn.SendPush("cluster.vector.delta", rawDelta, nil); err == nil {
			cm.vectorDeltasPushed.Add(1)
		}
	}

	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if p.NodeID == delta.OriginNodeID {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		pushed := false
		if cli, _, err := cm.getOrCreateTCPClient(p.Addr); err == nil {
			pushCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			if _, callErr := cli.Call(pushCtx, rawunified.TCPRequest{
				Route:      "CLUSTER.VECTOR.DELTA",
				Payload:    rawDelta,
				Idempotent: true,
			}); callErr == nil {
				cm.vectorDeltasPushed.Add(1)
				pushed = true
			}
			cancel()
		}
		if !pushed {
			uCfg := rawunified.DefaultUDPClientConfig(p.Addr)
			uCfg.DefaultTimeout = 500 * time.Millisecond
			if uClient, err := rawunified.NewUDPClient(uCfg); err == nil {
				pushCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
				if _, uErr := uClient.Call(pushCtx, rawunified.UDPRequest{
					Route:      "CLUSTER.VECTOR.DELTA",
					Payload:    rawDelta,
					Idempotent: true,
				}); uErr == nil {
					cm.vectorDeltasPushed.Add(1)
				}
				cancel()
				_ = uClient.Close()
			}
		}
	}
}

// SyncSearchIndexFromPeerTCP pulls a BM25F SearchReplicationSnapshot from peerAddr over TCP Envelope v1
// (`CLUSTER.SEARCH.SNAPSHOT`) and causally merges it into `app.Search`.
func (cm *ClusterMesh) SyncSearchIndexFromPeerTCP(ctx context.Context, peerAddr string, shards ...int) (int, error) {
	if cm == nil || cm.app == nil || cm.app.Search == nil {
		return 0, nil
	}
	peerAddr = strings.TrimSpace(peerAddr)
	if peerAddr == "" || peerAddr == cm.LocalAddr() || cm.IsPeerIsolated(peerAddr) {
		return 0, nil
	}
	cli, _, err := cm.getOrCreateTCPClient(peerAddr)
	if err != nil {
		return 0, err
	}
	reqPayload, _ := json.Marshal(map[string]any{
		"node_id": cm.NodeID(),
		"shards":  shards,
	})
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resp, err := cli.Call(callCtx, rawunified.TCPRequest{
		Route:      "CLUSTER.SEARCH.SNAPSHOT",
		Payload:    reqPayload,
		Idempotent: true,
	})
	if err != nil {
		return 0, err
	}
	var snap search.SearchReplicationSnapshot
	if err := json.Unmarshal(resp.Payload, &snap); err != nil {
		return 0, err
	}
	merged, err := cm.app.Search.MergeSnapshot(ctx, snap)
	if err != nil {
		return 0, err
	}
	cm.indexSnapshotsSynced.Add(1)
	if merged > 0 {
		cm.searchDeltasApplied.Add(uint64(merged))
	}
	return merged, nil
}

// SyncVectorIndexFromPeerTCP pulls an HNSW VectorReplicationSnapshot from peerAddr over TCP Envelope v1
// (`CLUSTER.VECTOR.SNAPSHOT`) and causally merges it into `app.Vectors`.
func (cm *ClusterMesh) SyncVectorIndexFromPeerTCP(ctx context.Context, peerAddr string, shards ...int) (int, error) {
	if cm == nil || cm.app == nil || cm.app.Vectors == nil {
		return 0, nil
	}
	peerAddr = strings.TrimSpace(peerAddr)
	if peerAddr == "" || peerAddr == cm.LocalAddr() || cm.IsPeerIsolated(peerAddr) {
		return 0, nil
	}
	cli, _, err := cm.getOrCreateTCPClient(peerAddr)
	if err != nil {
		return 0, err
	}
	reqPayload, _ := json.Marshal(map[string]any{
		"node_id": cm.NodeID(),
		"shards":  shards,
	})
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resp, err := cli.Call(callCtx, rawunified.TCPRequest{
		Route:      "CLUSTER.VECTOR.SNAPSHOT",
		Payload:    reqPayload,
		Idempotent: true,
	})
	if err != nil {
		return 0, err
	}
	var snap vector.VectorReplicationSnapshot
	if err := json.Unmarshal(resp.Payload, &snap); err != nil {
		return 0, err
	}
	merged, err := cm.app.Vectors.MergeSnapshot(ctx, snap)
	if err != nil {
		return 0, err
	}
	cm.indexSnapshotsSynced.Add(1)
	if merged > 0 {
		cm.vectorDeltasApplied.Add(uint64(merged))
	}
	return merged, nil
}

// SyncIndexesFromPeerTCP synchronizes both `app.Search` (BM25F) and `app.Vectors` (HNSW) snapshots from peerAddr.
func (cm *ClusterMesh) SyncIndexesFromPeerTCP(ctx context.Context, peerAddr string, shards ...int) error {
	if _, err := cm.SyncSearchIndexFromPeerTCP(ctx, peerAddr, shards...); err != nil {
		return err
	}
	if _, err := cm.SyncVectorIndexFromPeerTCP(ctx, peerAddr, shards...); err != nil {
		return err
	}
	return nil
}

// ScatterGatherSearch executes a distributed BM25F search across the local `app.Search` and all
// reachable cluster peers (`CLUSTER.SEARCH.QUERY`), merging hits and facet buckets via `search.MergeSearchResults`.
func (cm *ClusterMesh) ScatterGatherSearch(ctx context.Context, req search.SearchRequest) (*search.SearchResult, error) {
	if cm == nil || cm.app == nil || cm.app.Search == nil {
		return nil, errors.New("mvc: Search engine is not initialized")
	}
	cm.scatterGatherQueries.Add(1)

	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}

	// Each shard returns up to offset+limit candidates so global pagination is exact.
	shardReq := req
	shardReq.Offset = 0
	shardReq.Limit = offset + limit

	localRes, err := cm.app.Search.Search(ctx, shardReq)
	if err != nil {
		return nil, err
	}
	results := []*search.SearchResult{localRes}

	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	var activePeers []ClusterPeerInfo
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		activePeers = append(activePeers, p)
	}

	if len(activePeers) > 0 {
		wirePayload, _ := json.Marshal(struct {
			search.SearchRequest
			LocalOnly bool `json:"local_only"`
		}{
			SearchRequest: shardReq,
			LocalOnly:     true,
		})
		resCh := make(chan *search.SearchResult, len(activePeers))
		for _, peer := range activePeers {
			go func(p ClusterPeerInfo) {
				if cli, _, err := cm.getOrCreateTCPClient(p.Addr); err == nil {
					qCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
					resp, callErr := cli.Call(qCtx, rawunified.TCPRequest{
						Route:      "CLUSTER.SEARCH.QUERY",
						Payload:    wirePayload,
						Idempotent: true,
					})
					cancel()
					if callErr == nil && resp != nil {
						var pr search.SearchResult
						if json.Unmarshal(resp.Payload, &pr) == nil {
							for i := range pr.Hits {
								if pr.Hits[i].OriginNodeID == "" {
									pr.Hits[i].OriginNodeID = p.NodeID
								}
							}
							resCh <- &pr
							return
						}
					}
				}
				resCh <- nil
			}(peer)
		}
		for range activePeers {
			if pr := <-resCh; pr != nil {
				results = append(results, pr)
			}
		}
	}

	return search.MergeSearchResults(results, offset, limit, req.Facets), nil
}

// ScatterGatherVectorSearch executes a distributed HNSW nearest-neighbor search across the local
// `app.Vectors` and all reachable cluster peers (`CLUSTER.VECTOR.QUERY`), merging hits via `vector.MergeVectorHits`.
func (cm *ClusterMesh) ScatterGatherVectorSearch(ctx context.Context, req vector.SearchRequest) ([]vector.Hit, error) {
	if cm == nil || cm.app == nil || cm.app.Vectors == nil {
		return nil, errors.New("mvc: Vector index is not initialized")
	}
	cm.scatterGatherQueries.Add(1)

	topK := req.TopK
	if topK <= 0 {
		topK = 10
	}

	var allHits [][]vector.Hit
	if localHits, err := cm.app.Vectors.Search(req); err == nil && len(localHits) > 0 {
		allHits = append(allHits, localHits)
	}

	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	var activePeers []ClusterPeerInfo
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		activePeers = append(activePeers, p)
	}

	if len(activePeers) > 0 {
		wirePayload, _ := json.Marshal(struct {
			vector.SearchRequest
			LocalOnly bool `json:"local_only"`
		}{
			SearchRequest: req,
			LocalOnly:     true,
		})
		resCh := make(chan []vector.Hit, len(activePeers))
		for _, peer := range activePeers {
			go func(p ClusterPeerInfo) {
				if cli, _, err := cm.getOrCreateTCPClient(p.Addr); err == nil {
					qCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
					resp, callErr := cli.Call(qCtx, rawunified.TCPRequest{
						Route:      "CLUSTER.VECTOR.QUERY",
						Payload:    wirePayload,
						Idempotent: true,
					})
					cancel()
					if callErr == nil && resp != nil {
						var out struct {
							Hits []vector.Hit `json:"hits"`
						}
						if json.Unmarshal(resp.Payload, &out) == nil {
							for i := range out.Hits {
								if out.Hits[i].OriginNodeID == "" {
									out.Hits[i].OriginNodeID = p.NodeID
								}
							}
							resCh <- out.Hits
							return
						}
					}
				}
				resCh <- nil
			}(peer)
		}
		for range activePeers {
			if ph := <-resCh; len(ph) > 0 {
				allHits = append(allHits, ph)
			}
		}
	}

	return vector.MergeVectorHits(allHits, topK), nil
}

// ScatterGatherHybridRAG executes a scatter-gather federated Hybrid RAG search (`CLUSTER.RAG.SEARCH`)
// across the local node and all reachable, non-isolated peers in `ClusterMesh`.
func (cm *ClusterMesh) ScatterGatherHybridRAG(ctx context.Context, req FederatedRAGRequest) (HybridRAGResponse, error) {
	if cm == nil || cm.app == nil {
		return HybridRAGResponse{}, errors.New("mvc: ClusterMesh is not initialized")
	}
	if _, _, err := resolveRAGRequestTenant(ctx, &req); err != nil {
		return HybridRAGResponse{}, err
	}
	cm.scatterGatherQueries.Add(1)

	if req.TopK <= 0 {
		req.TopK = 5
	}
	// Compute query embedding once on the coordinator node so all shards evaluate the exact same query vector.
	if len(req.QueryVector) == 0 && cm.app.AI != nil && strings.TrimSpace(req.Query) != "" {
		if embRes, err := cm.app.AI.Embed(ctx, &ai.EmbedRequest{Inputs: []string{req.Query}}); err == nil && len(embRes.Embeddings) > 0 {
			req.QueryVector = float64SliceToFloat32(embRes.Embeddings[0])
		}
	}

	localShardResp := cm.app.executeLocalShardRAG(ctx, req)
	shardResponses := []ShardRAGQueryResponse{localShardResp}

	if !req.LocalOnly {
		peers := cm.Peers()
		localAddr := cm.LocalAddr()
		var activePeers []ClusterPeerInfo
		for _, p := range peers {
			if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
				continue
			}
			if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
				continue
			}
			activePeers = append(activePeers, p)
		}

		if len(activePeers) > 0 {
			peerReq := req
			peerReq.LocalOnly = true
			peerReq.SkipSynthesis = true
			wirePayload, _ := json.Marshal(peerReq)

			resCh := make(chan *ShardRAGQueryResponse, len(activePeers))
			for _, peer := range activePeers {
				go func(p ClusterPeerInfo) {
					// 1. Try TCP Envelope v1 ("CLUSTER.RAG.SHARD_QUERY")
					if cli, _, err := cm.getOrCreateTCPClient(p.Addr); err == nil {
						qCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
						resp, callErr := cli.Call(qCtx, rawunified.TCPRequest{
							Route:      "CLUSTER.RAG.SHARD_QUERY",
							Payload:    wirePayload,
							Idempotent: true,
						})
						cancel()
						if callErr == nil && resp != nil {
							var sr ShardRAGQueryResponse
							if json.Unmarshal(resp.Payload, &sr) == nil {
								if sr.NodeID == "" {
									sr.NodeID = p.NodeID
								}
								resCh <- &sr
								return
							}
						}
					}
					// 2. Fallback to UDP Envelope v1 ("CLUSTER.RAG.SHARD_QUERY")
					uCfg := rawunified.DefaultUDPClientConfig(p.Addr)
					uCfg.DefaultTimeout = 500 * time.Millisecond
					if uClient, err := rawunified.NewUDPClient(uCfg); err == nil {
						qCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
						uResp, uErr := uClient.Call(qCtx, rawunified.UDPRequest{
							Route:      "CLUSTER.RAG.SHARD_QUERY",
							Payload:    wirePayload,
							Idempotent: true,
						})
						cancel()
						_ = uClient.Close()
						if uErr == nil && uResp.StatusCode == rawunified.UDPStatusOK {
							var sr ShardRAGQueryResponse
							if json.Unmarshal(uResp.Payload, &sr) == nil {
								if sr.NodeID == "" {
									sr.NodeID = p.NodeID
								}
								resCh <- &sr
								return
							}
						}
					}
					resCh <- nil
				}(peer)
			}

			for range activePeers {
				if sr := <-resCh; sr != nil {
					shardResponses = append(shardResponses, *sr)
				}
			}
		}
	}

	return cm.app.fuseShardRAGResponses(ctx, req, shardResponses, !req.LocalOnly)
}
