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
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rawgo.local/primitives/store"
	rawunified "rawgo.local/primitives/unified"
)

// ClusterConfig configures a node's participation in the RawGo Multi-Node Cluster Mesh.
type ClusterConfig struct {
	ClusterID         string            `json:"cluster_id"`
	NodeID            string            `json:"node_id"`
	Addr              string            `json:"addr"`
	Role              string            `json:"role"` // "peer", "primary", "replica"
	Term              uint64            `json:"term"`
	SharedSecret      string            `json:"-"`
	SeedAddrs         []string          `json:"seed_addrs,omitempty"`
	HeartbeatInterval time.Duration     `json:"heartbeat_interval"`
	SuspectTimeout    time.Duration     `json:"suspect_timeout"`
	DeadTimeout       time.Duration     `json:"dead_timeout"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// ClusterPeerInfo describes a peer node discovered in the cluster mesh.
type ClusterPeerInfo struct {
	NodeID         string            `json:"node_id"`
	ClusterID      string            `json:"cluster_id"`
	Addr           string            `json:"addr"`
	Role           string            `json:"role"`
	Status         string            `json:"status"` // "alive", "suspect", "dead", "left"
	Term           uint64            `json:"term"`
	LastTxID       uint64            `json:"last_tx_id"`
	ReplicatedTxID uint64            `json:"replicated_tx_id"`
	JoinedAt       time.Time         `json:"joined_at"`
	LastSeenAt     time.Time         `json:"last_seen_at"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// ClusterBeacon is the UDP Envelope v1 heartbeat & gossip discovery payload exchanged between nodes.
type ClusterBeacon struct {
	ClusterID  string            `json:"cluster_id"`
	NodeID     string            `json:"node_id"`
	Addr       string            `json:"addr"`
	Role       string            `json:"role"`
	Term       uint64            `json:"term"`
	LastTxID   uint64            `json:"last_tx_id"`
	JoinedAt   time.Time         `json:"joined_at"`
	SentAt     time.Time         `json:"sent_at"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	KnownPeers []ClusterPeerInfo `json:"known_peers,omitempty"`
	Signature  string            `json:"signature,omitempty"`
}

// ClusterMetricsSnapshot reports operational counters for UDP discovery/heartbeats and TCP WAL replication.
type ClusterMetricsSnapshot struct {
	HeartbeatsSent      uint64 `json:"heartbeats_sent"`
	HeartbeatsReceived  uint64 `json:"heartbeats_received"`
	WALFramesPushed     uint64 `json:"wal_frames_pushed"`
	WALFramesReceived   uint64 `json:"wal_frames_received"`
	WALFramesApplied    uint64 `json:"wal_frames_applied"`
	ModelEventsPushed   uint64 `json:"model_events_pushed"`
	ModelEventsReceived uint64 `json:"model_events_received"`
	ModelEventsApplied  uint64 `json:"model_events_applied"`
	SnapshotsExported   uint64 `json:"snapshots_exported"`
	SnapshotsApplied    uint64 `json:"snapshots_applied"`
}

// ClusterStatus summarizes the local node and its view of the multi-node cluster mesh.
type ClusterStatus struct {
	ClusterID      string                 `json:"cluster_id"`
	NodeID         string                 `json:"node_id"`
	Addr           string                 `json:"addr"`
	Role           string                 `json:"role"`
	Term           uint64                 `json:"term"`
	LastTxID       uint64                 `json:"last_tx_id"`
	PeerWatermarks map[string]uint64      `json:"peer_watermarks"`
	Peers          []ClusterPeerInfo      `json:"peers"`
	Metrics        ClusterMetricsSnapshot `json:"metrics"`
}

type clusterTCPSubscriber struct {
	nodeID string
	addr   string
	conn   *rawunified.TCPConn
}

// ClusterMesh coordinates UDP Envelope v1 peer discovery/heartbeats and TCP Envelope v1
// streaming WAL & ModelEvent replication on the shared unified server port.
type ClusterMesh struct {
	app      *App
	mu       sync.RWMutex
	cfg      ClusterConfig
	joinedAt time.Time
	peers    map[string]*ClusterPeerInfo // keyed by NodeID

	tcpSubMu       sync.RWMutex
	tcpSubscribers map[uint64]*clusterTCPSubscriber // keyed by TCPConn.ID()

	clientMu   sync.Mutex
	tcpClients map[string]*rawunified.TCPClient // keyed by peer Addr

	walUnsub   func()
	eventUnsub func()

	hbMu     sync.Mutex
	hbCancel context.CancelFunc
	hbDone   chan struct{}

	heartbeatsSent      atomic.Uint64
	heartbeatsReceived  atomic.Uint64
	walFramesPushed     atomic.Uint64
	walFramesReceived   atomic.Uint64
	walFramesApplied    atomic.Uint64
	modelEventsPushed   atomic.Uint64
	modelEventsReceived atomic.Uint64
	modelEventsApplied  atomic.Uint64
	snapshotsExported   atomic.Uint64
	snapshotsApplied    atomic.Uint64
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
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 2 * time.Second
	}
	if cfg.SuspectTimeout <= 0 {
		cfg.SuspectTimeout = 3 * cfg.HeartbeatInterval
	}
	if cfg.DeadTimeout <= 0 {
		cfg.DeadTimeout = 6 * cfg.HeartbeatInterval
	}
	if cfg.Metadata == nil {
		cfg.Metadata = make(map[string]string)
	}

	cm := &ClusterMesh{
		app:            app,
		cfg:            cfg,
		joinedAt:       time.Now().UTC(),
		peers:          make(map[string]*ClusterPeerInfo),
		tcpSubscribers: make(map[uint64]*clusterTCPSubscriber),
		tcpClients:     make(map[string]*rawunified.TCPClient),
	}

	if app != nil && app.DB != nil {
		app.DB.SetNodeID(cfg.NodeID)
		app.DB.SetReplicationTerm(cfg.Term)

		_, cm.walUnsub = app.DB.WALReplication().Subscribe(func(ctx context.Context, frame store.WALReplicationFrame) {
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
	seedsRaw := app.Config.String("CLUSTER_SEEDS", "")
	var seeds []string
	for _, s := range strings.Split(seedsRaw, ",") {
		if clean := strings.TrimSpace(s); clean != "" {
			seeds = append(seeds, clean)
		}
	}

	app.Cluster = NewClusterMesh(app, ClusterConfig{
		ClusterID:    clusterID,
		NodeID:       nodeID,
		Role:         role,
		SharedSecret: secret,
		SeedAddrs:    seeds,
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

	app.RegisterOperation("cluster.status", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		return a.Cluster.Status(), nil
	})

	return nil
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

// SetRole updates the local node's cluster role ("peer", "primary", or "replica").
func (cm *ClusterMesh) SetRole(role string) {
	if cm == nil {
		return
	}
	cm.mu.Lock()
	cm.cfg.Role = strings.TrimSpace(role)
	cm.mu.Unlock()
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

	cm.mu.RLock()
	b := ClusterBeacon{
		ClusterID:  cm.cfg.ClusterID,
		NodeID:     cm.cfg.NodeID,
		Addr:       addr,
		Role:       cm.cfg.Role,
		Term:       cm.cfg.Term,
		LastTxID:   lastTxID,
		JoinedAt:   cm.joinedAt,
		SentAt:     time.Now().UTC(),
		Metadata:   cloneStringMap(cm.cfg.Metadata),
		KnownPeers: cm.snapshotPeersLocked(),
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
	var watermarks map[string]uint64
	if cm.app != nil && cm.app.DB != nil {
		watermarks = cm.app.DB.PeerWatermarks()
	}
	out := make([]ClusterPeerInfo, 0, len(cm.peers))
	for _, p := range cm.peers {
		cp := *p
		cp.Metadata = cloneStringMap(p.Metadata)
		if wm, ok := watermarks[cp.NodeID]; ok && wm > cp.ReplicatedTxID {
			cp.ReplicatedTxID = wm
		}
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
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.snapshotPeersLocked()
}

// Status returns a complete ClusterStatus snapshot including local watermark and replication metrics.
func (cm *ClusterMesh) Status() ClusterStatus {
	if cm == nil {
		return ClusterStatus{}
	}
	cm.evaluatePeerLiveness()
	addr := cm.LocalAddr()
	var lastTxID uint64
	var watermarks map[string]uint64
	if cm.app != nil && cm.app.DB != nil {
		lastTxID = cm.app.DB.LastTxID()
		watermarks = cm.app.DB.PeerWatermarks()
	}

	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return ClusterStatus{
		ClusterID:      cm.cfg.ClusterID,
		NodeID:         cm.cfg.NodeID,
		Addr:           addr,
		Role:           cm.cfg.Role,
		Term:           cm.cfg.Term,
		LastTxID:       lastTxID,
		PeerWatermarks: watermarks,
		Peers:          cm.snapshotPeersLocked(),
		Metrics: ClusterMetricsSnapshot{
			HeartbeatsSent:      cm.heartbeatsSent.Load(),
			HeartbeatsReceived:  cm.heartbeatsReceived.Load(),
			WALFramesPushed:     cm.walFramesPushed.Load(),
			WALFramesReceived:   cm.walFramesReceived.Load(),
			WALFramesApplied:    cm.walFramesApplied.Load(),
			ModelEventsPushed:   cm.modelEventsPushed.Load(),
			ModelEventsReceived: cm.modelEventsReceived.Load(),
			ModelEventsApplied:  cm.modelEventsApplied.Load(),
			SnapshotsExported:   cm.snapshotsExported.Load(),
			SnapshotsApplied:    cm.snapshotsApplied.Load(),
		},
	}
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

	now := time.Now().UTC()
	var toSync []ClusterPeerInfo

	var watermarks map[string]uint64
	if cm.app != nil && cm.app.DB != nil {
		watermarks = cm.app.DB.PeerWatermarks()
	}

	cm.mu.Lock()
	existing, exists := cm.peers[b.NodeID]
	if !exists {
		info := &ClusterPeerInfo{
			NodeID:     b.NodeID,
			ClusterID:  b.ClusterID,
			Addr:       peerAddr,
			Role:       b.Role,
			Status:     "alive",
			Term:       b.Term,
			LastTxID:   b.LastTxID,
			JoinedAt:   b.JoinedAt,
			LastSeenAt: now,
			Metadata:   cloneStringMap(b.Metadata),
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
		if b.LastTxID > existing.LastTxID {
			existing.LastTxID = b.LastTxID
		}
		existing.LastSeenAt = now
		if len(b.Metadata) > 0 {
			existing.Metadata = cloneStringMap(b.Metadata)
		}
		if b.LastTxID > watermarks[b.NodeID] && existing.Addr != "" && existing.Addr != localAddr {
			toSync = append(toSync, *existing)
		}
	}

	if b.Term > cm.cfg.Term {
		cm.cfg.Term = b.Term
		if cm.app != nil && cm.app.DB != nil {
			cm.app.DB.SetReplicationTerm(b.Term)
		}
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
				NodeID:     gp.NodeID,
				ClusterID:  gp.ClusterID,
				Addr:       gp.Addr,
				Role:       gp.Role,
				Status:     "alive",
				Term:       gp.Term,
				LastTxID:   gp.LastTxID,
				JoinedAt:   gp.JoinedAt,
				LastSeenAt: now,
				Metadata:   cloneStringMap(gp.Metadata),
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

	return toSync, nil
}

// MarkPeerLeft marks a peer node as having gracefully left the cluster.
func (cm *ClusterMesh) MarkPeerLeft(nodeID string) {
	if cm == nil || strings.TrimSpace(nodeID) == "" {
		return
	}
	cm.mu.Lock()
	if p, ok := cm.peers[strings.TrimSpace(nodeID)]; ok {
		p.Status = "left"
		p.LastSeenAt = time.Now().UTC()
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
	for addr, cli := range cm.tcpClients {
		_ = cli.Close()
		delete(cm.tcpClients, addr)
	}
	cm.clientMu.Unlock()
	return nil
}

// StartHeartbeatLoop starts background periodic UDP Envelope v1 heartbeats & gossip across peers.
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
					pingCtx, pCancel := context.WithTimeout(loopCtx, 1*time.Second)
					_, _ = cm.PingPeerUDP(pingCtx, p.Addr)
					pCancel()
				}
			}
		}
	}()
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
	cm.clientMu.Lock()
	for addr, cli := range cm.tcpClients {
		_ = cli.Close()
		delete(cm.tcpClients, addr)
	}
	cm.clientMu.Unlock()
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

	tCfg := rawunified.DefaultTCPClientConfig(peerAddr)
	tCfg.PushHandler = func(env *rawunified.TCPEnvelope) {
		if env == nil {
			return
		}
		switch env.Route {
		case "cluster.wal.frame":
			var frame store.WALReplicationFrame
			if err := json.Unmarshal(env.Payload, &frame); err == nil {
				cm.walFramesReceived.Add(1)
				if cm.app != nil && cm.app.DB != nil {
					if applied, err := cm.app.DB.ApplyWALFrame(context.Background(), frame); err == nil && applied {
						cm.walFramesApplied.Add(1)
						cm.updatePeerReplicatedTxID(frame.NodeID, frame.TxID)
					}
				}
			}
		case "cluster.event.push":
			var ev store.ModelEvent
			if err := json.Unmarshal(env.Payload, &ev); err == nil {
				cm.modelEventsReceived.Add(1)
				if cm.app != nil && cm.app.DB != nil {
					if cm.app.DB.ApplyReplicatedModelEvent(context.Background(), ev) {
						cm.modelEventsApplied.Add(1)
					}
				}
			}
		}
	}

	cli, err := rawunified.NewTCPClient(tCfg)
	if err != nil {
		return nil, false, err
	}
	cm.tcpClients[peerAddr] = cli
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
		cli, _, err := cm.getOrCreateTCPClient(p.Addr)
		if err != nil {
			continue
		}
		pushCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if _, err := cli.Call(pushCtx, rawunified.TCPRequest{
			Route:      "CLUSTER.WAL.PUSH",
			Payload:    rawFrame,
			Idempotent: true,
		}); err == nil {
			cm.walFramesPushed.Add(1)
			cm.updatePeerReplicatedTxID(p.NodeID, frame.TxID)
		}
		cancel()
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
