package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

type clusterTenantAccount struct {
	ID        string    `db:"id,primary" json:"id"`
	Name      string    `db:"name,required" json:"name"`
	Tier      string    `db:"tier,index" json:"tier"`
	Region    string    `db:"region,index" json:"region"`
	SecretKey string    `db:"secret_key,hidden" json:"secret_key,omitempty"`
	CreatedAt time.Time `db:"created_at,auto_now_add" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at,auto_now" json:"updated_at"`
}

func (clusterTenantAccount) TableName() string { return "cluster_tenant_accounts" }

func newClusterTestNode(t *testing.T, ctx context.Context, nodeID, clusterID, secret string) (*App, string) {
	t.Helper()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":        "ClusterMesh-" + nodeID,
		"APP_ENV":         "testing",
		"APP_SECRET":      "0123456789abcdef0123456789abcdef",
		"DATA_DIR":        t.TempDir(),
		"UNIFIED_ADDR":    "127.0.0.1:0",
		"CLUSTER_ID":      clusterID,
		"CLUSTER_NODE_ID": nodeID,
		"CLUSTER_ROLE":    "peer",
		"CLUSTER_SECRET":  secret,
	}))
	if err != nil {
		t.Fatalf("config.Load(%s) failed: %v", nodeID, err)
	}
	app, err := New(Options{
		Config:                  cfg,
		EnablePersistentSearch:  true,
		EnablePersistentVectors: true,
	})
	if err != nil {
		t.Fatalf("mvc.New(%s) failed: %v", nodeID, err)
	}
	if err := AutoMigrate[clusterTenantAccount](ctx, app); err != nil {
		t.Fatalf("AutoMigrate(%s) failed: %v", nodeID, err)
	}
	RegisterModel[clusterTenantAccount](app)
	ObserveHybridRAG[clusterTenantAccount](app)

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start(%s) failed: %v", nodeID, err)
	}
	addr := app.UnifiedServer.TCPAddr().String()
	return app, addr
}

func TestMultiNodeClusterMeshUDPGossipHeartbeatAndTCPWALModelEventReplication(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	const clusterID = "rawgo-prod-mesh-v1"
	const sharedSecret = "cluster-hmac-secret-key-2026"

	// 1. Start a 3-node cluster (NodeA, NodeB, NodeC), each on its own single unified port (HTTP + WS + TCP + UDP).
	nodeA, addrA := newClusterTestNode(t, ctx, "node-a", clusterID, sharedSecret)
	requesttest.InstallLoopbackBearer(t, nodeA.TokenSigner)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeA.Shutdown(shCtx)
	}()

	nodeB, addrB := newClusterTestNode(t, ctx, "node-b", clusterID, sharedSecret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeB.Shutdown(shCtx)
	}()

	nodeC, addrC := newClusterTestNode(t, ctx, "node-c", clusterID, sharedSecret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeC.Shutdown(shCtx)
	}()

	// 2. Join NodeB -> NodeA, and NodeC -> NodeB (testing transitive UDP Envelope v1 gossip discovery!).
	if err := nodeB.Cluster.Join(ctx, addrA); err != nil {
		t.Fatalf("nodeB.Cluster.Join(addrA) failed: %v", err)
	}
	if err := nodeC.Cluster.Join(ctx, addrB); err != nil {
		t.Fatalf("nodeC.Cluster.Join(addrB) failed: %v", err)
	}
	// Ping NodeA from NodeB once more so NodeA's gossip table also learns about NodeC immediately.
	if _, err := nodeB.Cluster.PingPeerUDP(ctx, addrA); err != nil {
		t.Fatalf("nodeB.Cluster.PingPeerUDP(addrA) failed: %v", err)
	}

	// Verify all 3 nodes know the other 2 peers as "alive".
	for name, n := range map[string]*App{"node-a": nodeA, "node-b": nodeB, "node-c": nodeC} {
		peers := n.Cluster.Peers()
		if len(peers) != 2 {
			t.Fatalf("expected %s to know 2 peers via UDP gossip, got %d: %+v", name, len(peers), peers)
		}
		for _, p := range peers {
			if p.Status != "alive" {
				t.Fatalf("expected peer %s on %s to be alive, got %s", p.NodeID, name, p.Status)
			}
		}
	}

	// 3. Negative Security Check: Rogue UDP CLUSTER.PING with invalid HMAC secret is rejected!
	rogueUClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addrA))
	if err != nil {
		t.Fatalf("NewUDPClient rogue: %v", err)
	}
	defer rogueUClient.Close()
	roguePayload, _ := json.Marshal(ClusterBeacon{
		ClusterID: clusterID,
		NodeID:    "node-rogue",
		Addr:      "127.0.0.1:65530",
		Signature: "bad-hmac-signature",
	})
	if _, err := rogueUClient.Call(ctx, rawunified.UDPRequest{
		Route:      "CLUSTER.PING",
		Payload:    roguePayload,
		Idempotent: true,
	}); err == nil {
		t.Fatalf("expected rogue UDP CLUSTER.PING with invalid HMAC signature to be rejected")
	}

	// 4. Connect a WebSocket client to NodeC and subscribe to both eloquent.subscribe and eloquent.live_query.subscribe!
	wsClientC, err := rawunified.DialWS(ctx, fmt.Sprintf("ws://%s/ws", addrC), rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS to NodeC failed: %v", err)
	}
	defer wsClientC.Close(rawunified.CloseNormalClosure, "done")

	nodeCEventCh := make(chan store.ModelEvent, 16)
	nodeCLiveDeltaCh := make(chan store.LiveQueryDelta, 16)
	wsClientC.On("eloquent.event", func(c *rawunified.WSContext) error {
		var ev store.ModelEvent
		if err := c.Bind(&ev); err == nil {
			nodeCEventCh <- ev
		}
		return nil
	})
	wsClientC.On("eloquent.live_query", func(c *rawunified.WSContext) error {
		var d store.LiveQueryDelta
		if err := c.Bind(&d); err == nil {
			nodeCLiveDeltaCh <- d
		}
		return nil
	})

	if _, err := wsClientC.Call(ctx, "eloquent.subscribe", map[string]any{
		"pattern": "eloquent.cluster_tenant_accounts.*",
	}); err != nil {
		t.Fatalf("wsClientC eloquent.subscribe failed: %v", err)
	}
	if _, err := wsClientC.Call(ctx, "eloquent.live_query.subscribe", store.LiveQuerySpec{
		SubscriptionID: "sub-enterprise-tenants",
		Table:          "cluster_tenant_accounts",
		Where: map[string]any{
			"tier": "enterprise",
		},
		OrderBy: "id",
	}); err != nil {
		t.Fatalf("wsClientC eloquent.live_query.subscribe failed: %v", err)
	}

	// 5. Mutate Eloquent models on NodeA and NodeB -> verify real-time TCP Envelope v1 WAL & ModelEvent replication to NodeB & NodeC!
	acc1 := clusterTenantAccount{
		ID:        "ten-1",
		Name:      "Acme Quantum Cloud",
		Tier:      "enterprise",
		Region:    "us-east",
		SecretKey: "sk_live_acme_top_secret",
	}
	if err := Model[clusterTenantAccount](nodeA).Create(ctx, &acc1); err != nil {
		t.Fatalf("Create acc1 on NodeA failed: %v", err)
	}

	// Wait for NodeC's WebSocket client to receive the replicated ModelEvent ("created") and LiveQueryDelta!
	deadlineEv := time.After(3 * time.Second)
	for {
		select {
		case ev := <-nodeCEventCh:
			if ev.ModelID != "ten-1" || !ev.Replicated || ev.OriginNodeID != "node-a" || (ev.Stage != "created" && ev.Stage != "saved") {
				t.Fatalf("unexpected replicated ModelEvent on NodeC: %+v", ev)
			}
			if _, leaked := ev.Model["secret_key"]; leaked {
				t.Fatalf("SECURITY VIOLATION: secret_key leaked in replicated ModelEvent on NodeC: %+v", ev.Model)
			}
			if ev.Stage == "created" {
				goto gotCreatedEvent
			}
		case <-deadlineEv:
			t.Fatalf("timed out waiting for replicated created ModelEvent on NodeC")
		}
	}
gotCreatedEvent:

	select {
	case delta := <-nodeCLiveDeltaCh:
		if len(delta.Added) != 1 || fmt.Sprint(delta.Added[0]["id"]) != "ten-1" {
			t.Fatalf("expected LiveQueryDelta Added=[ten-1] on NodeC, got %+v", delta)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for LiveQueryDelta on NodeC")
	}

	// Verify NodeB and NodeC both have ten-1 durably stored in their local store.DB AND indexed in their Hybrid RAG!
	for name, n := range map[string]*App{"node-b": nodeB, "node-c": nodeC} {
		got, err := Model[clusterTenantAccount](n).Find(ctx, "ten-1")
		if err != nil || got.Name != "Acme Quantum Cloud" || got.SecretKey != "sk_live_acme_top_secret" {
			t.Fatalf("expected ten-1 replicated in %s DB, got %+v (err=%v)", name, got, err)
		}
		ragRes, err := n.HybridSearchRAG(ctx, "Acme Quantum Cloud", 3)
		if err != nil || len(ragRes.Hits) == 0 || !strings.Contains(ragRes.Hits[0].ID, "ten-1") {
			t.Fatalf("expected HybridSearchRAG on %s to auto-index replicated ten-1, got %+v (err=%v)", name, ragRes, err)
		}
	}

	// Now create a second record on NodeB and update ten-1 on NodeB (multi-master mesh replication -> NodeA & NodeC)!
	acc2 := clusterTenantAccount{
		ID:        "ten-2",
		Name:      "Stellar Orbital Systems",
		Tier:      "enterprise",
		Region:    "eu-central",
		SecretKey: "sk_live_stellar_secret",
	}
	if err := Model[clusterTenantAccount](nodeB).Create(ctx, &acc2); err != nil {
		t.Fatalf("Create acc2 on NodeB failed: %v", err)
	}
	if _, err := Model[clusterTenantAccount](nodeB).Update(ctx, "ten-1", map[string]any{
		"name": "Acme Quantum Cloud Global",
	}); err != nil {
		t.Fatalf("Update ten-1 on NodeB failed: %v", err)
	}

	// Verify NodeA and NodeC both receive NodeB's mutations!
	for name, n := range map[string]*App{"node-a": nodeA, "node-c": nodeC} {
		var got1, got2 clusterTenantAccount
		var err1, err2 error
		for attempt := 0; attempt < 20; attempt++ {
			got1, err1 = Model[clusterTenantAccount](n).Find(ctx, "ten-1")
			got2, err2 = Model[clusterTenantAccount](n).Find(ctx, "ten-2")
			if err1 == nil && err2 == nil && got1.Name == "Acme Quantum Cloud Global" && got2.Name == "Stellar Orbital Systems" {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if err1 != nil || got1.Name != "Acme Quantum Cloud Global" {
			t.Fatalf("expected updated ten-1 on %s, got %+v (err=%v)", name, got1, err1)
		}
		if err2 != nil || got2.Name != "Stellar Orbital Systems" {
			t.Fatalf("expected ten-2 on %s, got %+v (err=%v)", name, got2, err2)
		}
	}

	// 6. Rolled-back transaction on NodeA must NEVER replicate to NodeB or NodeC!
	_ = nodeA.DB.WithTx(ctx, func(tx *store.Tx) error {
		phantom := clusterTenantAccount{
			ID:        "ten-phantom",
			Name:      "Phantom Rolled Back Corp",
			Tier:      "enterprise",
			Region:    "us-west",
			SecretKey: "sk_phantom",
		}
		if err := ModelTx[clusterTenantAccount](tx).Create(ctx, &phantom); err != nil {
			return err
		}
		return fmt.Errorf("simulated transaction failure")
	})
	if _, err := Model[clusterTenantAccount](nodeC).Find(ctx, "ten-phantom"); err == nil {
		t.Fatalf("rolled-back transaction leaked ten-phantom to NodeC!")
	}

	// 7. Late-joining 4th node (NodeD) catches up on existing cluster state via snapshot/WAL sync and then leaves gracefully!
	nodeD, _ := newClusterTestNode(t, ctx, "node-d", clusterID, sharedSecret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeD.Shutdown(shCtx)
	}()

	// Force NodeA's WAL retention to 1 frame so NodeD exercises full snapshot bootstrap (CLUSTER.SNAPSHOT.EXPORT) over TCP Envelope v1!
	nodeA.DB.WALReplication().SetRetentionLimit(1)
	acc3 := clusterTenantAccount{
		ID:        "ten-3",
		Name:      "Hyperion Deep Space",
		Tier:      "enterprise",
		Region:    "ap-south",
		SecretKey: "sk_live_hyperion",
	}
	if err := Model[clusterTenantAccount](nodeA).Create(ctx, &acc3); err != nil {
		t.Fatalf("Create acc3 on NodeA failed: %v", err)
	}

	if err := nodeD.Cluster.Join(ctx, addrA); err != nil {
		t.Fatalf("nodeD.Cluster.Join(addrA) failed: %v", err)
	}

	allOnD, err := Model[clusterTenantAccount](nodeD).OrderBy("id", false).Get(ctx)
	if err != nil || len(allOnD) != 3 {
		t.Fatalf("expected late-joining NodeD to catch up all 3 records via TCP snapshot/WAL sync, got %d (%+v, err=%v)", len(allOnD), allOnD, err)
	}
	if nodeD.Cluster.Status().Metrics.SnapshotsApplied == 0 {
		t.Fatalf("expected NodeD SnapshotsApplied > 0 after snapshot bootstrap, got %+v", nodeD.Cluster.Status().Metrics)
	}

	// Verify HTTP /api/cluster/status endpoint on NodeA
	resp, err := http.Get(fmt.Sprintf("http://%s/api/cluster/status", addrA))
	if err != nil {
		t.Fatalf("GET /api/cluster/status failed: %v", err)
	}
	defer resp.Body.Close()
	var statusA ClusterStatus
	if err := json.NewDecoder(resp.Body).Decode(&statusA); err != nil {
		t.Fatalf("Decode /api/cluster/status failed: %v", err)
	}
	if statusA.NodeID != "node-a" || statusA.ClusterID != clusterID || len(statusA.Peers) < 3 {
		t.Fatalf("unexpected ClusterStatus on NodeA: %+v", statusA)
	}

	// Graceful Leave over UDP Envelope v1 from NodeD
	if err := nodeD.Cluster.Leave(ctx); err != nil {
		t.Fatalf("nodeD.Cluster.Leave failed: %v", err)
	}
	foundLeft := false
	for _, p := range nodeA.Cluster.Peers() {
		if p.NodeID == "node-d" && p.Status == "left" {
			foundLeft = true
			break
		}
	}
	if !foundLeft {
		t.Fatalf("expected NodeA to mark node-d as 'left' after UDP CLUSTER.LEAVE, got %+v", nodeA.Cluster.Peers())
	}
}

func TestClusterConsensusLeaderElectionQuorumWritesFailoverAndSplitBrainFencing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	const clusterID = "rawgo-consensus-mesh-v1"
	const sharedSecret = "consensus-hmac-secret-2026"

	// 1. Start a 3-node cluster (NodeA, NodeB, NodeC) on unified ports and form the mesh.
	nodeA, addrA := newClusterTestNode(t, ctx, "node-a", clusterID, sharedSecret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeA.Shutdown(shCtx)
	}()

	nodeB, addrB := newClusterTestNode(t, ctx, "node-b", clusterID, sharedSecret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeB.Shutdown(shCtx)
	}()

	nodeC, addrC := newClusterTestNode(t, ctx, "node-c", clusterID, sharedSecret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeC.Shutdown(shCtx)
	}()

	if err := nodeB.Cluster.Join(ctx, addrA); err != nil {
		t.Fatalf("nodeB.Join(addrA) failed: %v", err)
	}
	if err := nodeC.Cluster.Join(ctx, addrB); err != nil {
		t.Fatalf("nodeC.Join(addrB) failed: %v", err)
	}
	if err := nodeA.Cluster.Join(ctx, addrC); err != nil {
		t.Fatalf("nodeA.Join(addrC) failed: %v", err)
	}

	// Enable Raft-lite consensus & majority write concern on all 3 nodes.
	for _, n := range []*App{nodeA, nodeB, nodeC} {
		n.Cluster.SetRole("replica")
		n.Cluster.EnableConsensus(true)
		n.Cluster.SetWriteConcern(store.WriteConcernMajority)
	}

	// 2. Elect NodeA as initial cluster primary (Term 2, FencingToken >= 200).
	won, err := nodeA.Cluster.StartElection(ctx)
	if err != nil || !won {
		t.Fatalf("expected NodeA to win initial leader election, got won=%v err=%v", won, err)
	}
	if nodeA.Cluster.Role() != "primary" || nodeA.Cluster.LeaderID() != "node-a" {
		t.Fatalf("expected NodeA role=primary leader=node-a, got status=%+v", nodeA.Cluster.Status())
	}
	initialTerm := nodeA.Cluster.Term()
	initialToken := nodeA.Cluster.FencingToken()
	if initialTerm < 2 || initialToken < 200 {
		t.Fatalf("expected NodeA Term>=2 and FencingToken>=200, got term=%d token=%d", initialTerm, initialToken)
	}

	// Verify NodeB and NodeC recognize NodeA as leader and enforce read-only replica fencing!
	for _, rep := range []*App{nodeB, nodeC} {
		if rep.Cluster.Role() != "replica" || rep.Cluster.LeaderID() != "node-a" || !rep.DB.IsReadOnlyReplica() {
			t.Fatalf("expected %s to be read-only replica following node-a, got status=%+v", rep.Cluster.NodeID(), rep.Cluster.Status())
		}
		blockedWrite := clusterTenantAccount{
			ID:        "blocked-" + rep.Cluster.NodeID(),
			Name:      "Replica Direct Write",
			Tier:      "starter",
			Region:    "us-east",
			SecretKey: "sk_blocked",
		}
		if wErr := Model[clusterTenantAccount](rep).Create(ctx, &blockedWrite); !errors.Is(wErr, store.ErrReadOnlyReplica) {
			t.Fatalf("expected direct write on replica %s to fail with ErrReadOnlyReplica, got %v", rep.Cluster.NodeID(), wErr)
		}
	}

	// 3. Execute synchronous WriteConcernMajority write on primary NodeA -> replicated synchronously to NodeB & NodeC!
	acc1 := clusterTenantAccount{
		ID:        "cons-1",
		Name:      "Sovereign Quorum Corp",
		Tier:      "enterprise",
		Region:    "eu-central",
		SecretKey: "sk_quorum_1",
	}
	if err := Model[clusterTenantAccount](nodeA).Create(ctx, &acc1); err != nil {
		t.Fatalf("Create acc1 with WriteConcernMajority on NodeA failed: %v", err)
	}
	if nodeA.Cluster.Status().Metrics.QuorumCommits == 0 {
		t.Fatalf("expected NodeA QuorumCommits > 0, got %+v", nodeA.Cluster.Status().Metrics)
	}
	for _, n := range []*App{nodeA, nodeB, nodeC} {
		got, findErr := Model[clusterTenantAccount](n).Find(ctx, "cons-1")
		if findErr != nil || got.Name != "Sovereign Quorum Corp" {
			t.Fatalf("expected cons-1 present on %s immediately after majority commit, got %+v (err=%v)", n.Cluster.NodeID(), got, findErr)
		}
	}

	// 4. Simulate Split-Brain Partition: isolate primary NodeA from {NodeB, NodeC}.
	// Verify that a write on isolated NodeA (1-of-3 minority partition) fails WriteConcernMajority and rolls back!
	nodeA.Cluster.IsolatePeers("node-b", "node-c", addrB, addrC)
	nodeB.Cluster.IsolatePeers("node-a", addrA)
	nodeC.Cluster.IsolatePeers("node-a", addrA)

	accMinority := clusterTenantAccount{
		ID:        "cons-minority-fail",
		Name:      "Partitioned Split-Brain Write",
		Tier:      "enterprise",
		Region:    "us-west",
		SecretKey: "sk_split_brain",
	}
	if err := Model[clusterTenantAccount](nodeA).Create(ctx, &accMinority); !errors.Is(err, store.ErrWriteQuorumFailed) {
		t.Fatalf("expected minority partition write on isolated NodeA to fail with ErrWriteQuorumFailed, got %v", err)
	}
	if _, findErr := Model[clusterTenantAccount](nodeA).Find(ctx, "cons-minority-fail"); !errors.Is(findErr, store.ErrNotFound) {
		t.Fatalf("expected cons-minority-fail to be rolled back on NodeA, got err=%v", findErr)
	}
	if nodeA.Cluster.Status().Metrics.QuorumFailures == 0 {
		t.Fatalf("expected NodeA QuorumFailures > 0 after minority write rejection, got %+v", nodeA.Cluster.Status().Metrics)
	}

	// 5. Automatic Read-Replica Promotion in the {NodeB, NodeC} majority partition!
	nodeB.Cluster.SetTimeouts(35*time.Millisecond, 70*time.Millisecond, 140*time.Millisecond)
	nodeB.Cluster.SetElectionTimeout(90 * time.Millisecond)
	nodeC.Cluster.SetTimeouts(35*time.Millisecond, 70*time.Millisecond, 140*time.Millisecond)
	nodeC.Cluster.SetElectionTimeout(140 * time.Millisecond)

	nodeB.Cluster.StartHeartbeatLoop(ctx, 35*time.Millisecond)
	defer nodeB.Cluster.StopHeartbeatLoop()
	nodeC.Cluster.StartHeartbeatLoop(ctx, 35*time.Millisecond)
	defer nodeC.Cluster.StopHeartbeatLoop()

	var newPrimary *App
	var remainingReplica *App
	promoteDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(promoteDeadline) {
		if nodeB.Cluster.Role() == "primary" {
			newPrimary = nodeB
			remainingReplica = nodeC
			break
		}
		if nodeC.Cluster.Role() == "primary" {
			newPrimary = nodeC
			remainingReplica = nodeB
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if newPrimary == nil {
		t.Fatalf("expected automatic replica promotion in {NodeB, NodeC} majority partition; statusB=%+v statusC=%+v",
			nodeB.Cluster.Status(), nodeC.Cluster.Status())
	}
	if newPrimary.Cluster.Term() <= initialTerm || newPrimary.Cluster.FencingToken() <= initialToken {
		t.Fatalf("expected promoted primary %s to advance Term (>%d) and FencingToken (>%d), got term=%d token=%d",
			newPrimary.Cluster.NodeID(), initialTerm, initialToken, newPrimary.Cluster.Term(), newPrimary.Cluster.FencingToken())
	}

	// Write acc2 ("cons-2") on the newly promoted primary (2-of-3 majority quorum between NodeB & NodeC).
	acc2 := clusterTenantAccount{
		ID:        "cons-2",
		Name:      "Failover Promoted Primary Corp",
		Tier:      "enterprise",
		Region:    "ap-northeast",
		SecretKey: "sk_failover_2",
	}
	if err := Model[clusterTenantAccount](newPrimary).Create(ctx, &acc2); err != nil {
		t.Fatalf("Create acc2 on promoted primary %s failed: %v", newPrimary.Cluster.NodeID(), err)
	}
	if got2, err := Model[clusterTenantAccount](remainingReplica).Find(ctx, "cons-2"); err != nil || got2.Name != "Failover Promoted Primary Corp" {
		t.Fatalf("expected cons-2 replicated to remaining replica %s, got %+v (err=%v)", remainingReplica.Cluster.NodeID(), got2, err)
	}

	// 6. Heal Partition & Verify Split-Brain Fencing Token Rejection + Deposed Primary Step-Down!
	nodeA.Cluster.HealPartitions()
	nodeB.Cluster.HealPartitions()
	nodeC.Cluster.HealPartitions()

	// Before NodeA receives a heartbeat, suppose deposed NodeA (still at Term=initialTerm, FencingToken=initialToken)
	// attempts a write or pushes a stale WAL frame to the cluster:
	// The replicas reject NodeA's stale FencingToken, and NodeA immediately steps down to "replica"!
	staleAttempt := clusterTenantAccount{
		ID:        "cons-stale-leader",
		Name:      "Deposed Leader Attempt",
		Tier:      "starter",
		Region:    "us-east",
		SecretKey: "sk_stale",
	}
	err = Model[clusterTenantAccount](nodeA).Create(ctx, &staleAttempt)
	if !errors.Is(err, store.ErrStaleFencingToken) && !errors.Is(err, store.ErrReadOnlyReplica) {
		t.Fatalf("expected deposed primary NodeA write to be fenced with ErrStaleFencingToken or ErrReadOnlyReplica, got %v", err)
	}
	if nodeA.Cluster.Role() != "replica" || !nodeA.DB.IsReadOnlyReplica() {
		t.Fatalf("expected deposed NodeA to automatically step down to fenced read-only replica, got status=%+v", nodeA.Cluster.Status())
	}
	if nodeA.Cluster.Term() < newPrimary.Cluster.Term() || nodeA.Cluster.FencingToken() < newPrimary.Cluster.FencingToken() {
		t.Fatalf("expected deposed NodeA to adopt new Term (%d) and FencingToken (%d), got term=%d token=%d",
			newPrimary.Cluster.Term(), newPrimary.Cluster.FencingToken(), nodeA.Cluster.Term(), nodeA.Cluster.FencingToken())
	}

	// Sync deposed NodeA with the new primary and verify full 3-node convergence on {cons-1, cons-2}!
	if err := nodeA.Cluster.SyncFromPeerTCP(ctx, newPrimary.Cluster.LocalAddr()); err != nil {
		t.Fatalf("nodeA.SyncFromPeerTCP(newPrimary) failed: %v", err)
	}
	for _, n := range []*App{nodeA, nodeB, nodeC} {
		all, gErr := Model[clusterTenantAccount](n).OrderBy("id", false).Get(ctx)
		if gErr != nil || len(all) != 2 || all[0].ID != "cons-1" || all[1].ID != "cons-2" {
			t.Fatalf("expected node %s to converge on [cons-1, cons-2], got %+v (err=%v)", n.Cluster.NodeID(), all, gErr)
		}
	}
}

func TestClusterDistributedJobQueueWorkStealingOnOneServerCronAndDLQReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	const clusterID = "rawgo-dist-queue-sched-v1"
	const sharedSecret = "cluster-queue-sched-secret-2026"

	nodeA, addrA := newClusterTestNode(t, ctx, "node-a", clusterID, sharedSecret)
	requesttest.InstallLoopbackBearer(t, nodeA.TokenSigner)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeA.Shutdown(shCtx)
	}()

	nodeB, addrB := newClusterTestNode(t, ctx, "node-b", clusterID, sharedSecret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeB.Shutdown(shCtx)
	}()

	nodeC, addrC := newClusterTestNode(t, ctx, "node-c", clusterID, sharedSecret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeC.Shutdown(shCtx)
	}()

	// Form full 3-node mesh and elect NodeA as primary coordinator.
	if err := nodeB.Cluster.Join(ctx, addrA); err != nil {
		t.Fatalf("nodeB.Join(addrA) failed: %v", err)
	}
	if err := nodeC.Cluster.Join(ctx, addrB); err != nil {
		t.Fatalf("nodeC.Join(addrB) failed: %v", err)
	}
	_, _ = nodeA.Cluster.PingPeerUDP(ctx, addrC)

	for _, n := range []*App{nodeA, nodeB, nodeC} {
		n.Cluster.EnableConsensus(true)
	}
	if won, err := nodeA.Cluster.StartElection(ctx); err != nil || !won {
		t.Fatalf("expected NodeA to win election, won=%v err=%v", won, err)
	}

	// =========================================================================
	// Part 1: Cluster-Wide Work Stealing over TCP Envelope v1 (`CLUSTER.QUEUE.STEAL`)
	// =========================================================================
	var executedByNode sync.Map
	var stolenCompletedCount atomic.Int32

	for _, n := range []*App{nodeA, nodeB, nodeC} {
		nodeName := n.Cluster.NodeID()
		n.Queue.Register("cluster.compute", func(ctx context.Context, job queue.Job) error {
			executedByNode.Store(job.Payload["task_key"], nodeName)
			stolenCompletedCount.Add(1)
			return nil
		})
	}

	// Enqueue 6 jobs onto NodeA while NodeA's workers are NOT started (simulating a backlogged node).
	for i := 1; i <= 6; i++ {
		key := fmt.Sprintf("task-%d", i)
		if _, err := nodeA.Queue.Enqueue(ctx, queue.Job{
			Type:    "cluster.compute",
			Queue:   "default",
			Payload: map[string]string{"task_key": key},
		}); err != nil {
			t.Fatalf("nodeA.Queue.Enqueue(%s) failed: %v", key, err)
		}
	}
	if got := nodeA.Queue.Stats().Pending; got != 6 {
		t.Fatalf("expected 6 pending jobs on NodeA before work stealing, got %d", got)
	}

	// Exchange heartbeats so NodeB and NodeC see NodeA's PendingJobs=6 in ClusterPeerInfo.
	_, _ = nodeB.Cluster.PingPeerUDP(ctx, addrA)
	_, _ = nodeC.Cluster.PingPeerUDP(ctx, addrA)

	// NodeB steals up to 3 jobs from peers; NodeC steals up to 3 jobs via HTTP POST /api/cluster/queue/steal!
	stolenB, err := nodeB.Cluster.StealWorkFromPeers(ctx, 3, "default")
	if err != nil || len(stolenB) != 3 {
		t.Fatalf("expected NodeB to steal 3 jobs from NodeA, got %d (err=%v)", len(stolenB), err)
	}

	stealReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addrC+"/api/cluster/queue/steal",
		strings.NewReader(fmt.Sprintf(`{"peer_addr":%q,"max_per_peer":3,"queues":["default"]}`, addrA)))
	stealReq.Header.Set("Content-Type", "application/json")
	stealReq.Header.Set("X-Requested-With", "RawGo-Cluster")
	requesttest.AddCSRF(t, nodeC.CSRF, stealReq)
	httpResp, err := http.DefaultClient.Do(stealReq)
	if err != nil {
		t.Fatalf("POST /api/cluster/queue/steal on NodeC failed: %v", err)
	}
	var stealHTTPOut struct {
		Stolen int         `json:"stolen"`
		Jobs   []queue.Job `json:"jobs"`
	}
	_ = json.NewDecoder(httpResp.Body).Decode(&stealHTTPOut)
	_ = httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK || stealHTTPOut.Stolen != 3 {
		t.Fatalf("expected HTTP work steal on NodeC to steal 3 jobs, status=%d out=%+v", httpResp.StatusCode, stealHTTPOut)
	}

	if got := nodeA.Queue.Stats().Pending; got != 0 {
		t.Fatalf("expected 0 pending jobs remaining on NodeA after work stealing, got %d", got)
	}
	if got := nodeA.Cluster.Status().Metrics.JobsStolenOut; got != 6 {
		t.Fatalf("expected NodeA JobsStolenOut == 6, got %d", got)
	}

	// Start workers on NodeB and NodeC to execute the stolen jobs.
	nodeB.Queue.StartWorkers(ctx, 2)
	nodeC.Queue.StartWorkers(ctx, 2)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && stolenCompletedCount.Load() < 6 {
		time.Sleep(15 * time.Millisecond)
	}
	if got := stolenCompletedCount.Load(); got != 6 {
		t.Fatalf("expected all 6 stolen jobs to complete on NodeB & NodeC, got %d", got)
	}
	for i := 1; i <= 6; i++ {
		key := fmt.Sprintf("task-%d", i)
		val, ok := executedByNode.Load(key)
		if !ok || (val != "node-b" && val != "node-c") {
			t.Fatalf("expected %s to be executed by node-b or node-c, got %v (ok=%v)", key, val, ok)
		}
	}

	// =========================================================================
	// Part 2: Distributed Cron Singleton Locks (`OnOneServer()`) across ClusterMesh
	// =========================================================================
	var singletonRuns atomic.Int32
	var everyServerRuns atomic.Int32

	baseNow := time.Now().UTC().Add(-50 * time.Millisecond)
	for _, n := range []*App{nodeA, nodeB, nodeC} {
		// 1) Singleton schedule with OnOneServer() enabled: must run on at most 1 node per occurrence!
		_, err := n.Scheduler.Register(scheduler.Definition{
			ID:          "cluster.singleton.billing",
			Name:        "cluster.singleton.billing",
			Kind:        scheduler.KindFixedRate,
			Interval:    100 * time.Millisecond,
			RunAt:       baseNow,
			OnOneServer: true,
			LeaseTTL:    5 * time.Second,
			Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
				singletonRuns.Add(1)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("Scheduler.Register(singleton) on %s failed: %v", n.Cluster.NodeID(), err)
		}

		// 2) Standard non-singleton schedule: runs locally on every node!
		_, err = n.Scheduler.Register(scheduler.Definition{
			ID:          "cluster.local.telemetry",
			Name:        "cluster.local.telemetry",
			Kind:        scheduler.KindFixedRate,
			Interval:    100 * time.Millisecond,
			RunAt:       baseNow,
			OnOneServer: false,
			Handler: func(ctx context.Context, exec scheduler.ExecutionContext) error {
				everyServerRuns.Add(1)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("Scheduler.Register(telemetry) on %s failed: %v", n.Cluster.NodeID(), err)
		}
	}

	// Tick all 3 nodes for Occurrence #1 (`baseNow + 10ms`)
	tick1 := baseNow.Add(10 * time.Millisecond)
	nodeA.Scheduler.Tick(ctx, tick1, false)
	nodeB.Scheduler.Tick(ctx, tick1, false)
	nodeC.Scheduler.Tick(ctx, tick1, false)

	if got := singletonRuns.Load(); got != 1 {
		t.Fatalf("expected OnOneServer singleton schedule to run exactly 1 time across 3 nodes on Tick #1, got %d", got)
	}
	if got := everyServerRuns.Load(); got != 3 {
		t.Fatalf("expected non-singleton schedule to run 3 times across 3 nodes on Tick #1, got %d", got)
	}

	// Tick all 3 nodes for Occurrence #2 (`baseNow + 110ms`)
	tick2 := baseNow.Add(110 * time.Millisecond)
	nodeB.Scheduler.Tick(ctx, tick2, false)
	nodeC.Scheduler.Tick(ctx, tick2, false)
	nodeA.Scheduler.Tick(ctx, tick2, false)

	if got := singletonRuns.Load(); got != 2 {
		t.Fatalf("expected OnOneServer singleton schedule to run 2 times total after Tick #2, got %d", got)
	}
	if got := everyServerRuns.Load(); got != 6 {
		t.Fatalf("expected non-singleton schedule to run 6 times total after Tick #2, got %d", got)
	}

	// Verify coordinator lock metrics on NodeA
	coordMetrics := nodeA.Cluster.Status().Metrics
	if coordMetrics.LocksAcquired < 2 || coordMetrics.LocksRejected < 4 {
		t.Fatalf("expected coordinator NodeA LocksAcquired>=2 and LocksRejected>=4, got %+v", coordMetrics)
	}

	// =========================================================================
	// Part 3: Dead-Letter Queue (DLQ) Inspection & Replay over TCP Envelope v1
	// =========================================================================
	var allowFlakySuccess atomic.Bool
	var dlqRecoveredBy sync.Map

	nodeA.Queue.StartWorkers(ctx, 1)
	for _, n := range []*App{nodeA, nodeB, nodeC} {
		nodeName := n.Cluster.NodeID()
		n.Queue.Register("cluster.webhook.flaky", func(ctx context.Context, job queue.Job) error {
			if !allowFlakySuccess.Load() {
				return errors.New("webhook endpoint 503 unavailable")
			}
			dlqRecoveredBy.Store(job.Payload["webhook_id"], nodeName)
			return nil
		})
	}

	// Enqueue failing jobs on NodeA ("wh-alpha") and NodeB ("wh-beta") with MaxAttempts: 1
	jobAlpha, err := nodeA.Queue.Enqueue(ctx, queue.Job{
		Type:        "cluster.webhook.flaky",
		Queue:       "default",
		MaxAttempts: 1,
		Payload:     map[string]string{"webhook_id": "wh-alpha"},
	})
	if err != nil {
		t.Fatalf("Enqueue wh-alpha on NodeA failed: %v", err)
	}
	jobBeta, err := nodeB.Queue.Enqueue(ctx, queue.Job{
		Type:        "cluster.webhook.flaky",
		Queue:       "default",
		MaxAttempts: 1,
		Payload:     map[string]string{"webhook_id": "wh-beta"},
	})
	if err != nil {
		t.Fatalf("Enqueue wh-beta on NodeB failed: %v", err)
	}

	// Wait for both jobs to exhaust retries and enter Dead-Letter Queues on NodeA and NodeB
	dlqDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(dlqDeadline) {
		if nodeA.Queue.Stats().Failed == 1 && nodeB.Queue.Stats().Failed == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if nodeA.Queue.Stats().Failed != 1 || nodeB.Queue.Stats().Failed != 1 {
		t.Fatalf("expected 1 DLQ job on NodeA and 1 DLQ job on NodeB, got A=%d B=%d",
			nodeA.Queue.Stats().Failed, nodeB.Queue.Stats().Failed)
	}

	// Inspect cluster-wide DLQ from NodeC via `ClusterDeadLetters` (and HTTP GET /api/cluster/dlq)
	dlqEntries, err := nodeC.Cluster.ClusterDeadLetters(ctx)
	if err != nil || len(dlqEntries) != 2 {
		t.Fatalf("expected NodeC ClusterDeadLetters to discover 2 DLQ jobs across cluster, got %+v (err=%v)", dlqEntries, err)
	}

	// Now allow flaky webhook handler to succeed and replay across the cluster over TCP Envelope v1!
	allowFlakySuccess.Store(true)

	// 1) Replay jobAlpha in-place on NodeA triggered remotely from NodeC
	replayedAlpha, err := nodeC.Cluster.ReplayClusterDeadLetters(ctx, jobAlpha.ID, false)
	if err != nil || replayedAlpha != 1 {
		t.Fatalf("expected ReplayClusterDeadLetters(jobAlpha) from NodeC to replay 1 job, got %d (err=%v)", replayedAlpha, err)
	}

	// 2) Replay remaining DLQ jobs (jobBeta on NodeB) with stealToLocal=true so NodeC extracts it over TCP and executes it locally!
	replayedBeta, err := nodeC.Cluster.ReplayClusterDeadLetters(ctx, jobBeta.ID, true)
	if err != nil || replayedBeta != 1 {
		t.Fatalf("expected ReplayClusterDeadLetters(jobBeta, stealToLocal=true) on NodeC to replay 1 job, got %d (err=%v)", replayedBeta, err)
	}

	replayDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(replayDeadline) {
		_, okA := dlqRecoveredBy.Load("wh-alpha")
		_, okB := dlqRecoveredBy.Load("wh-beta")
		if okA && okB {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	execAlpha, okA := dlqRecoveredBy.Load("wh-alpha")
	execBeta, okB := dlqRecoveredBy.Load("wh-beta")
	if !okA || execAlpha != "node-a" {
		t.Fatalf("expected wh-alpha to be replayed in-place on node-a, got %v (ok=%v)", execAlpha, okA)
	}
	if !okB || execBeta != "node-c" {
		t.Fatalf("expected wh-beta to be extracted from node-b and replayed locally on node-c, got %v (ok=%v)", execBeta, okB)
	}

	// Verify cluster-wide DLQ is now completely empty across all 3 nodes!
	remainingDLQ, err := nodeC.Cluster.ClusterDeadLetters(ctx)
	if err != nil || len(remainingDLQ) != 0 {
		t.Fatalf("expected 0 remaining DLQ jobs across cluster after replay, got %+v (err=%v)", remainingDLQ, err)
	}
}

func TestClusterRealtimePresenceTypingCursorAndCRDTMeshAcrossWS_TCP_UDP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const clusterID = "rawgo-presence-crdt-cluster"
	const secret = "presence-crdt-hmac-secret-key-2026"
	const channel = "doc:collab-rfc"

	nodeA, addrA := newClusterTestNode(t, ctx, "node-a", clusterID, secret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeA.Shutdown(shCtx)
	}()
	nodeB, addrB := newClusterTestNode(t, ctx, "node-b", clusterID, secret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeB.Shutdown(shCtx)
	}()
	nodeC, addrC := newClusterTestNode(t, ctx, "node-c", clusterID, secret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeC.Shutdown(shCtx)
	}()

	if err := nodeB.Cluster.Join(ctx, addrA); err != nil {
		t.Fatalf("nodeB Join(addrA): %v", err)
	}
	if err := nodeC.Cluster.Join(ctx, addrB); err != nil {
		t.Fatalf("nodeC Join(addrB): %v", err)
	}
	if err := nodeA.Cluster.Join(ctx, addrB, addrC); err != nil {
		t.Fatalf("nodeA Join(addrB, addrC): %v", err)
	}

	// =========================================================================
	// 1. Subscribe WebSocket Client on NodeA, TCP Client on NodeB, UDP Client on NodeC
	// =========================================================================

	// (a) WebSocket Client on NodeA ("client-ws-alice")
	wsClientA, err := rawunified.DialWS(ctx, "ws://"+addrA+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS to NodeA: %v", err)
	}
	defer wsClientA.Close(rawunified.CloseNormalClosure, "done")

	var wsDeltasMu sync.Mutex
	var wsDeltas []realtime.PresenceChannelDelta
	wsClientA.On("presence.delta", func(c *rawunified.WSContext) error {
		var d realtime.PresenceChannelDelta
		if err := c.Bind(&d); err == nil {
			wsDeltasMu.Lock()
			wsDeltas = append(wsDeltas, d)
			wsDeltasMu.Unlock()
		}
		return nil
	})

	if _, err := wsClientA.Call(ctx, "presence.subscribe", PresenceSubscribeRequest{
		Channel:  channel,
		ClientID: "client-ws-alice",
		UserID:   "u-alice",
		Name:     "Alice (WS@NodeA)",
		Role:     "editor",
	}); err != nil {
		t.Fatalf("wsClientA presence.subscribe: %v", err)
	}

	// (b) TCP Envelope v1 Client on NodeB ("client-tcp-bob")
	var tcpDeltasMu sync.Mutex
	var tcpDeltas []realtime.PresenceChannelDelta

	tcpCfg := rawunified.DefaultTCPClientConfig(addrB)
	tcpCfg.PushHandler = func(env *rawunified.TCPEnvelope) {
		if env != nil && env.Route == "presence.delta."+channel {
			var d realtime.PresenceChannelDelta
			if err := json.Unmarshal(env.Payload, &d); err == nil {
				tcpDeltasMu.Lock()
				tcpDeltas = append(tcpDeltas, d)
				tcpDeltasMu.Unlock()
			}
		}
	}
	tcpClient, err := rawunified.NewTCPClient(tcpCfg)
	if err != nil {
		t.Fatalf("NewTCPClient to NodeB: %v", err)
	}
	defer tcpClient.Close()

	tcpSubPayload, _ := json.Marshal(PresenceSubscribeRequest{
		Channel:  channel,
		ClientID: "client-tcp-bob",
		UserID:   "u-bob",
		Name:     "Bob (TCP@NodeB)",
		Role:     "reviewer",
	})
	if _, err := tcpClient.Call(ctx, rawunified.TCPRequest{
		Route:   "PRESENCE.SUBSCRIBE",
		Payload: tcpSubPayload,
	}); err != nil {
		t.Fatalf("TCP PRESENCE.SUBSCRIBE on NodeB: %v", err)
	}

	// (c) UDP Envelope v1 Client on NodeC ("client-udp-charlie")
	udpRemoteAddr, err := net.ResolveUDPAddr("udp", addrC)
	if err != nil {
		t.Fatalf("ResolveUDPAddr NodeC: %v", err)
	}
	udpConn, err := net.DialUDP("udp", nil, udpRemoteAddr)
	if err != nil {
		t.Fatalf("DialUDP NodeC: %v", err)
	}
	defer udpConn.Close()

	var udpDeltasMu sync.Mutex
	var udpDeltas []realtime.PresenceChannelDelta
	udpSubAckCh := make(chan struct{}, 1)
	udpMutAckCh := make(chan struct{}, 8)

	go func() {
		buf := make([]byte, 65535)
		for {
			n, err := udpConn.Read(buf)
			if err != nil {
				return
			}
			env, err := rawunified.DecodeUDPEnvelope(buf[:n], 65535)
			if err != nil {
				continue
			}
			if env.Type == rawunified.UDPMsgResponse && env.RequestID == 7001 {
				select {
				case udpSubAckCh <- struct{}{}:
				default:
				}
				continue
			}
			if env.Type == rawunified.UDPMsgResponse {
				select {
				case udpMutAckCh <- struct{}{}:
				default:
				}
				continue
			}
			if env.Type == rawunified.UDPMsgDatagram && env.Route == "presence.delta."+channel {
				var d realtime.PresenceChannelDelta
				if err := json.Unmarshal(env.Payload, &d); err == nil {
					udpDeltasMu.Lock()
					udpDeltas = append(udpDeltas, d)
					udpDeltasMu.Unlock()
				}
			}
		}
	}()

	udpSubPayload, _ := json.Marshal(PresenceSubscribeRequest{
		Channel:  channel,
		ClientID: "client-udp-charlie",
		UserID:   "u-charlie",
		Name:     "Charlie (UDP@NodeC)",
		Role:     "observer",
	})
	udpSubWire, err := rawunified.EncodeUDPEnvelope(&rawunified.UDPEnvelope{
		Version:   1,
		Type:      rawunified.UDPMsgRequest,
		Flags:     1,
		RequestID: 7001,
		Route:     "PRESENCE.SUBSCRIBE",
		Payload:   udpSubPayload,
	})
	if err != nil {
		t.Fatalf("EncodeUDPEnvelope subscribe: %v", err)
	}
	if _, err := udpConn.Write(udpSubWire); err != nil {
		t.Fatalf("udpConn.Write subscribe: %v", err)
	}
	select {
	case <-udpSubAckCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for UDP PRESENCE.SUBSCRIBE response on NodeC")
	}

	// =========================================================================
	// 2. Typing Indicator (WS on NodeA) & Cursor Position (TCP on NodeB)
	// =========================================================================
	if _, err := wsClientA.Call(ctx, "presence.typing", PresenceTypingRequest{
		Channel:      channel,
		ClientID:     "client-ws-alice",
		Field:        "title-input",
		IsTyping:     true,
		DraftPreview: "Distributed CRDT...",
	}); err != nil {
		t.Fatalf("wsClientA presence.typing: %v", err)
	}

	cursorPayload, _ := json.Marshal(PresenceCursorRequest{
		Channel:  channel,
		ClientID: "client-tcp-bob",
		Cursor: realtime.CursorPosition{
			X:              512.0,
			Y:              256.0,
			Line:           19,
			Column:         8,
			SelectionStart: 40,
			SelectionEnd:   55,
			ElementID:      "code-pane",
			Color:          "#3b82f6",
		},
	})
	if _, err := tcpClient.Call(ctx, rawunified.TCPRequest{
		Route:   "PRESENCE.CURSOR",
		Payload: cursorPayload,
	}); err != nil {
		t.Fatalf("TCP PRESENCE.CURSOR on NodeB: %v", err)
	}

	// =========================================================================
	// 3. Mutate All 4 CRDT Types Across WS (NodeA), TCP (NodeB), and UDP (NodeC)
	// =========================================================================

	// (a) LWW-Element-Map on NodeA (WS) and NodeB (TCP)
	if _, err := wsClientA.Call(ctx, "presence.crdt.mutate", PresenceCRDTRequest{
		Channel:  channel,
		Op:       "lww_set",
		Key:      "doc_title",
		Value:    "RawGo Realtime CRDT Mesh",
		ClientID: "client-ws-alice",
	}); err != nil {
		t.Fatalf("wsClientA lww_set: %v", err)
	}

	tcpLWWPayload, _ := json.Marshal(PresenceCRDTRequest{
		Channel:  channel,
		Op:       "lww_set",
		Key:      "doc_stage",
		Value:    "verified",
		ClientID: "client-tcp-bob",
	})
	if _, err := tcpClient.Call(ctx, rawunified.TCPRequest{
		Route:   "PRESENCE.CRDT.MUTATE",
		Payload: tcpLWWPayload,
	}); err != nil {
		t.Fatalf("TCP lww_set on NodeB: %v", err)
	}

	// (b) PN-Counter across NodeA (+10 via WS), NodeB (+7 via TCP), and NodeC (-2 via UDP) => net 15
	if _, err := wsClientA.Call(ctx, "presence.crdt.mutate", PresenceCRDTRequest{
		Channel:  channel,
		Op:       "pn_increment",
		Key:      "revisions",
		Delta:    10,
		ClientID: "client-ws-alice",
	}); err != nil {
		t.Fatalf("wsClientA pn_increment: %v", err)
	}

	tcpPNPayload, _ := json.Marshal(PresenceCRDTRequest{
		Channel:  channel,
		Op:       "pn_increment",
		Key:      "revisions",
		Delta:    7,
		ClientID: "client-tcp-bob",
	})
	if _, err := tcpClient.Call(ctx, rawunified.TCPRequest{
		Route:   "PRESENCE.CRDT.MUTATE",
		Payload: tcpPNPayload,
	}); err != nil {
		t.Fatalf("TCP pn_increment on NodeB: %v", err)
	}

	sendUDPCRDT := func(reqID uint64, req PresenceCRDTRequest) {
		raw, _ := json.Marshal(req)
		wire, err := rawunified.EncodeUDPEnvelope(&rawunified.UDPEnvelope{
			Version:   1,
			Type:      rawunified.UDPMsgRequest,
			Flags:     1,
			RequestID: reqID,
			Route:     "PRESENCE.CRDT.MUTATE",
			Payload:   raw,
		})
		if err != nil {
			t.Fatalf("EncodeUDPEnvelope CRDT: %v", err)
		}
		if _, err := udpConn.Write(wire); err != nil {
			t.Fatalf("udpConn.Write CRDT: %v", err)
		}
		select {
		case <-udpMutAckCh:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for UDP CRDT ack %d", reqID)
		}
	}

	sendUDPCRDT(7002, PresenceCRDTRequest{
		Channel:  channel,
		Op:       "pn_increment",
		Key:      "revisions",
		Delta:    -2,
		ClientID: "client-udp-charlie",
	})

	// (c) OR-Set across NodeA (WS) and NodeC (UDP)
	if _, err := wsClientA.Call(ctx, "presence.crdt.mutate", PresenceCRDTRequest{
		Channel:  channel,
		Op:       "orset_add",
		Key:      "badges",
		Element:  "zero-deps",
		ClientID: "client-ws-alice",
	}); err != nil {
		t.Fatalf("wsClientA orset_add: %v", err)
	}

	sendUDPCRDT(7003, PresenceCRDTRequest{
		Channel:  channel,
		Op:       "orset_add",
		Key:      "badges",
		Element:  "multiprotocol",
		ClientID: "client-udp-charlie",
	})

	// (d) RGA Sequence across NodeA (WS), NodeB (TCP), and NodeC (UDP)
	if _, err := wsClientA.Call(ctx, "presence.crdt.mutate", PresenceCRDTRequest{
		Channel:   channel,
		Op:        "rga_insert",
		Key:       "checklist",
		AfterID:   "",
		ElementID: "item-1",
		Value:     "1. Handshake",
		ClientID:  "client-ws-alice",
	}); err != nil {
		t.Fatalf("wsClientA rga_insert: %v", err)
	}

	tcpRGAPayload, _ := json.Marshal(PresenceCRDTRequest{
		Channel:   channel,
		Op:        "rga_insert",
		Key:       "checklist",
		AfterID:   "item-1",
		ElementID: "item-2",
		Value:     "2. Quorum",
		ClientID:  "client-tcp-bob",
	})
	if _, err := tcpClient.Call(ctx, rawunified.TCPRequest{
		Route:   "PRESENCE.CRDT.MUTATE",
		Payload: tcpRGAPayload,
	}); err != nil {
		t.Fatalf("TCP rga_insert on NodeB: %v", err)
	}

	sendUDPCRDT(7004, PresenceCRDTRequest{
		Channel:   channel,
		Op:        "rga_insert",
		Key:       "checklist",
		AfterID:   "item-2",
		ElementID: "item-3",
		Value:     "3. CRDT Merge",
		ClientID:  "client-udp-charlie",
	})

	// =========================================================================
	// 4. Verify Real-Time Convergence Across NodeA, NodeB, NodeC & Multiprotocol Pushes
	// =========================================================================
	convergeDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(convergeDeadline) {
		sA := nodeA.Presence.ChannelSnapshot(channel)
		sB := nodeB.Presence.ChannelSnapshot(channel)
		sC := nodeC.Presence.ChannelSnapshot(channel)
		if len(sA.Members) == 3 && len(sB.Members) == 3 && len(sC.Members) == 3 &&
			sA.CRDT.Counters["revisions"] == 15 &&
			sB.CRDT.Counters["revisions"] == 15 &&
			sC.CRDT.Counters["revisions"] == 15 &&
			len(sA.CRDT.Lists["checklist"]) == 3 &&
			len(sB.CRDT.Lists["checklist"]) == 3 &&
			len(sC.CRDT.Lists["checklist"]) == 3 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Spin up a 4th node (NodeD) that joins late and syncs via anti-entropy CLUSTER.PRESENCE.SNAPSHOT over TCP!
	nodeD, _ := newClusterTestNode(t, ctx, "node-d", clusterID, secret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeD.Shutdown(shCtx)
	}()
	if err := nodeD.Cluster.Join(ctx, addrA); err != nil {
		t.Fatalf("nodeD Join(addrA): %v", err)
	}

	for name, n := range map[string]*App{
		"nodeA": nodeA,
		"nodeB": nodeB,
		"nodeC": nodeC,
		"nodeD": nodeD,
	} {
		snap := n.Presence.ChannelSnapshot(channel)
		if len(snap.Members) != 3 {
			t.Fatalf("%s: expected 3 active members (Alice, Bob, Charlie), got %d: %+v", name, len(snap.Members), snap.Members)
		}
		// Verify Alice's typing indicator and Bob's cursor position replicated across all nodes
		var foundAliceTyping, foundBobCursor bool
		for _, m := range snap.Members {
			if m.ClientID == "client-ws-alice" && m.Typing.IsTyping && m.Typing.Field == "title-input" {
				foundAliceTyping = true
			}
			if m.ClientID == "client-tcp-bob" && m.Cursor != nil && m.Cursor.Line == 19 && m.Cursor.ElementID == "code-pane" {
				foundBobCursor = true
			}
		}
		if !foundAliceTyping {
			t.Fatalf("%s: expected Alice's typing state to be replicated, got %+v", name, snap.Members)
		}
		if !foundBobCursor {
			t.Fatalf("%s: expected Bob's cursor state to be replicated, got %+v", name, snap.Members)
		}
		if got := snap.CRDT.Map["doc_title"]; got != "RawGo Realtime CRDT Mesh" {
			t.Fatalf("%s: expected doc_title='RawGo Realtime CRDT Mesh', got %v", name, got)
		}
		if got := snap.CRDT.Map["doc_stage"]; got != "verified" {
			t.Fatalf("%s: expected doc_stage='verified', got %v", name, got)
		}
		if got := snap.CRDT.Counters["revisions"]; got != 15 {
			t.Fatalf("%s: expected PNCounter revisions=15, got %d", name, got)
		}
		badges := snap.CRDT.Sets["badges"]
		if len(badges) != 2 || badges[0] != "multiprotocol" || badges[1] != "zero-deps" {
			t.Fatalf("%s: expected ORSet badges [multiprotocol zero-deps], got %v", name, badges)
		}
		checklist := snap.CRDT.Lists["checklist"]
		if len(checklist) != 3 || checklist[0] != "1. Handshake" || checklist[1] != "2. Quorum" || checklist[2] != "3. CRDT Merge" {
			t.Fatalf("%s: expected RGA checklist [1. Handshake, 2. Quorum, 3. CRDT Merge], got %v", name, checklist)
		}
	}

	// Verify all 3 client transports (WS on NodeA, TCP on NodeB, UDP on NodeC) received live delta pushes
	wsDeltasMu.Lock()
	wsCount := len(wsDeltas)
	wsDeltasMu.Unlock()

	tcpDeltasMu.Lock()
	tcpCount := len(tcpDeltas)
	tcpDeltasMu.Unlock()

	udpDeltasMu.Lock()
	udpCount := len(udpDeltas)
	udpDeltasMu.Unlock()

	if wsCount < 4 || tcpCount < 4 || udpCount < 4 {
		t.Fatalf("expected WS, TCP, and UDP subscribers to each receive >=4 live presence/CRDT deltas, got ws=%d tcp=%d udp=%d",
			wsCount, tcpCount, udpCount)
	}
}

func TestMVCReactiveBladePresenceAndCRDTDirectivesAcrossClusterMeshAndWSLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const clusterID = "rawgo-blade-presence-crdt-cluster"
	const secret = "blade-presence-crdt-hmac-secret-2026"
	const room = "collab-room"
	const docKey = "architecture-doc"

	nodeA, addrA := newClusterTestNode(t, ctx, "node-a", clusterID, secret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeA.Shutdown(shCtx)
	}()
	nodeB, addrB := newClusterTestNode(t, ctx, "node-b", clusterID, secret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeB.Shutdown(shCtx)
	}()

	if err := nodeB.Cluster.Join(ctx, addrA); err != nil {
		t.Fatalf("nodeB Join(addrA): %v", err)
	}
	if err := nodeA.Cluster.Join(ctx, addrB); err != nil {
		t.Fatalf("nodeA Join(addrB): %v", err)
	}

	// 1. Render a Blade view on NodeA using declarative @presence('collab-room') and @crdt('collab-room', 'architecture-doc')
	bladeSource := strings.Join([]string{
		`<div class="workspace-collab">`,
		`  @presence('collab-room', ['id' => 'pres-collab-1', 'user_id' => 'u-alice', 'name' => 'Alice (NodeA)', 'role' => 'lead', 'color' => '#0b57d0'])`,
		`  @crdt('collab-room', 'architecture-doc', ['id' => 'crdt-collab-1', 'user_id' => 'u-alice', 'name' => 'Alice (NodeA)'])`,
		`</div>`,
	}, "\n")

	ssrHTML, err := nodeA.Views.RenderBladeFragment(bladeSource, map[string]any{})
	if err != nil {
		t.Fatalf("RenderBladeFragment on NodeA: %v", err)
	}

	for _, want := range []string{
		`id="pres-collab-1"`,
		`raw-live="presence"`,
		`data-raw-presence-room="collab-room"`,
		`Alice (NodeA)`,
		`id="crdt-collab-1"`,
		`raw-live="crdt"`,
		`data-raw-crdt-room="collab-room"`,
		`data-raw-crdt-doc="architecture-doc"`,
	} {
		if !strings.Contains(ssrHTML, want) {
			t.Fatalf("expected SSR HTML from @presence / @crdt to contain %q, got:\n%s", want, ssrHTML)
		}
	}

	// Extract snapshots and signatures for pres-collab-1 and crdt-collab-1
	extractCompSnap := func(compID string) (string, string) {
		idx := strings.Index(ssrHTML, `id="`+compID+`"`)
		if idx == -1 {
			t.Fatalf("component %s not found in SSR HTML", compID)
		}
		sub := ssrHTML[idx:]
		snapIdx := strings.Index(sub, `raw-snapshot="`)
		sigIdx := strings.Index(sub, `raw-signature="`)
		if snapIdx == -1 || sigIdx == -1 {
			t.Fatalf("snapshot/signature missing for %s", compID)
		}
		snapSub := sub[snapIdx+len(`raw-snapshot="`):]
		snapEnd := strings.IndexByte(snapSub, '"')
		sigSub := sub[sigIdx+len(`raw-signature="`):]
		sigEnd := strings.IndexByte(sigSub, '"')
		return snapSub[:snapEnd], sigSub[:sigEnd]
	}

	presSnap, presSig := extractCompSnap("pres-collab-1")
	crdtSnap, crdtSig := extractCompSnap("crdt-collab-1")

	// 2. Connect a browser WebSocket client to /ws/live on NodeA and hydrate both components
	wsLiveA, err := realtime.DialWebSocket(ctx, "http://"+addrA+"/ws/live", nil)
	if err != nil {
		t.Fatalf("DialWebSocket /ws/live on NodeA: %v", err)
	}
	defer wsLiveA.Close()

	if err := wsLiveA.WriteJSON(realtime.LiveEnvelope{
		Version: 2,
		ID:      "sync_collab",
		Type:    "recovery_sync",
		AckID:   "sync_collab",
		Payload: map[string]any{
			"snapshots": map[string]any{
				"pres-collab-1": map[string]any{
					"snapshot":  presSnap,
					"signature": presSig,
				},
				"crdt-collab-1": map[string]any{
					"snapshot":  crdtSnap,
					"signature": crdtSig,
				},
			},
		},
	}); err != nil {
		t.Fatalf("wsLiveA WriteJSON recovery_sync: %v", err)
	}

	var recAck realtime.LiveEnvelope
	if err := wsLiveA.ReadJSON(&recAck); err != nil || recAck.Type != "ack" {
		t.Fatalf("expected recovery_sync ack from /ws/live on NodeA, got %+v (err=%v)", recAck, err)
	}

	// 3. On NodeB (remote peer in ClusterMesh), mount a programmatic @crdt subscription for Bob
	// and execute collaborative actions (Join, SetTyping, MoveCursor, SetValue, Increment, AddItem, AppendItem)
	_, bobSub, err := nodeB.Live.SubscribeComponent(ctx, "crdt", map[string]any{
		"id":      "crdt-bob-nodeb",
		"channel": room,
		"doc":     docKey,
		"user_id": "u-bob",
		"name":    "Bob (NodeB)",
		"role":    "reviewer",
		"color":   "#16a34a",
	}, nil)
	if err != nil {
		t.Fatalf("nodeB SubscribeComponent crdt: %v", err)
	}
	defer bobSub.Close()

	if _, _, err := bobSub.Action(ctx, "SetTyping", []any{true, docKey, "drafting CRDT section..."}, nil); err != nil {
		t.Fatalf("bobSub SetTyping: %v", err)
	}
	if _, _, err := bobSub.Action(ctx, "MoveCursor", []any{140, 64, 12, 24, "editor-canvas"}, nil); err != nil {
		t.Fatalf("bobSub MoveCursor: %v", err)
	}
	if _, _, err := bobSub.Action(ctx, "SetValue", []any{"Zero-Boilerplate Collaborative UI"}, nil); err != nil {
		t.Fatalf("bobSub SetValue: %v", err)
	}
	if _, _, err := bobSub.Action(ctx, "Increment", []any{7}, nil); err != nil {
		t.Fatalf("bobSub Increment: %v", err)
	}
	if _, _, err := bobSub.Action(ctx, "AddItem", []any{"crdt-ui"}, nil); err != nil {
		t.Fatalf("bobSub AddItem: %v", err)
	}
	if _, _, err := bobSub.Action(ctx, "AppendItem", []any{"Step 1: Mount @crdt"}, nil); err != nil {
		t.Fatalf("bobSub AppendItem: %v", err)
	}

	// 4. Read real-time LiveProtocol v2 "patch" envelopes pushed over /ws/live on NodeA
	// and verify that both @presence and @crdt DOM roots morph with Bob's avatar, typing indicator,
	// remote cursor coordinates, and conflict-free CRDT state!
	latestHTMLByComp := make(map[string]string)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var env realtime.LiveEnvelope
		if err := wsLiveA.ReadJSON(&env); err != nil {
			t.Fatalf("wsLiveA ReadJSON: %v", err)
		}
		if env.Type == "patch" {
			pm, _ := env.Payload.(map[string]any)
			htmlStr, _ := pm["html"].(string)
			latestHTMLByComp[env.ComponentID] = htmlStr

			presHTML := latestHTMLByComp["pres-collab-1"]
			crdtHTML := latestHTMLByComp["crdt-collab-1"]
			if strings.Contains(presHTML, "Bob (NodeB) is typing...") &&
				strings.Contains(presHTML, `data-cursor-x="140"`) &&
				strings.Contains(crdtHTML, "Zero-Boilerplate Collaborative UI") &&
				strings.Contains(crdtHTML, `data-crdt-counter-value="7"`) &&
				strings.Contains(crdtHTML, `data-crdt-set-item="crdt-ui"`) &&
				strings.Contains(crdtHTML, "Step 1: Mount @crdt") {
				break
			}
		}
	}

	presHTML := latestHTMLByComp["pres-collab-1"]
	crdtHTML := latestHTMLByComp["crdt-collab-1"]
	for _, want := range []string{
		`2 online`,
		`Alice (NodeA)`,
		`Bob (NodeB)`,
		`Bob (NodeB) is typing...`,
		`drafting CRDT section...`,
		`data-cursor-x="140"`,
		`data-cursor-y="64"`,
	} {
		if !strings.Contains(presHTML, want) {
			t.Fatalf("expected morphed @presence HTML on NodeA /ws/live to contain %q, got:\n%s", want, presHTML)
		}
	}
	for _, want := range []string{
		`Zero-Boilerplate Collaborative UI`,
		`data-crdt-counter-value="7"`,
		`data-crdt-set-item="crdt-ui"`,
		`Step 1: Mount @crdt`,
	} {
		if !strings.Contains(crdtHTML, want) {
			t.Fatalf("expected morphed @crdt HTML on NodeA /ws/live to contain %q, got:\n%s", want, crdtHTML)
		}
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("timed out waiting for %s", desc)
	}
}

func TestClusterDistributedBM25FAndHNSWShardReplicaSyncAndScatterGatherRAGAcrossHTTP_WS_TCP_UDP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	clusterID := "rawgo-rag-cluster"
	secret := "rawgo-rag-secret-key-2026"

	nodeA, addrA := newClusterTestNode(t, ctx, "node-a", clusterID, secret)
	requesttest.InstallLoopbackBearer(t, nodeA.TokenSigner)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeA.Shutdown(shCtx)
	}()
	nodeB, addrB := newClusterTestNode(t, ctx, "node-b", clusterID, secret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeB.Shutdown(shCtx)
	}()
	nodeC, addrC := newClusterTestNode(t, ctx, "node-c", clusterID, secret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeC.Shutdown(shCtx)
	}()

	// Partition into 2 shards:
	// - nodeA owns Shard 0 only
	// - nodeB owns Shard 1 only
	// - nodeC replicates all shards (ReplicaAll = true)
	nodeA.Cluster.ConfigureIndexSharding(2, []int{0}, false)
	nodeB.Cluster.ConfigureIndexSharding(2, []int{1}, false)
	nodeC.Cluster.ConfigureIndexSharding(2, []int{0, 1}, true)

	if err := nodeA.Cluster.Join(ctx, addrB, addrC); err != nil {
		t.Fatalf("nodeA Join: %v", err)
	}
	if err := nodeB.Cluster.Join(ctx, addrA, addrC); err != nil {
		t.Fatalf("nodeB Join: %v", err)
	}
	if err := nodeC.Cluster.Join(ctx, addrA, addrB); err != nil {
		t.Fatalf("nodeC Join: %v", err)
	}

	waitForCondition(t, 4*time.Second, func() bool {
		return len(nodeA.Cluster.Peers()) >= 2 &&
			len(nodeB.Cluster.Peers()) >= 2 &&
			len(nodeC.Cluster.Peers()) >= 2
	}, "3-node RAG cluster peer discovery")

	// Find 2 document IDs for shard 0 and 2 document IDs for shard 1
	var shard0IDs, shard1IDs []string
	for i := 1; len(shard0IDs) < 2 || len(shard1IDs) < 2; i++ {
		id := fmt.Sprintf("rag-doc-%d", i)
		if search.ShardForID(id, 2) == 0 && len(shard0IDs) < 2 {
			shard0IDs = append(shard0IDs, id)
		} else if search.ShardForID(id, 2) == 1 && len(shard1IDs) < 2 {
			shard1IDs = append(shard1IDs, id)
		}
	}

	// Index Shard 0 documents on nodeA
	if err := nodeA.IndexHybridDocument(ctx, shard0IDs[0],
		"Distributed Raft Consensus & Quorum Fencing",
		"RawGo ClusterMesh elects leaders with Raft-lite terms, majority quorum writes, and split-brain fencing tokens.",
		map[string]string{"topic": "consensus", "shard": "0"},
	); err != nil {
		t.Fatalf("nodeA IndexHybridDocument shard0[0]: %v", err)
	}
	if err := nodeA.IndexHybridDocument(ctx, shard0IDs[1],
		"BM25F Full-Text Inverted Index",
		"RawGo search primitive implements field-weighted BM25F ranking, porter stemming, and causal delta replication.",
		map[string]string{"topic": "bm25f", "shard": "0"},
	); err != nil {
		t.Fatalf("nodeA IndexHybridDocument shard0[1]: %v", err)
	}

	// Index Shard 1 documents on nodeB
	if err := nodeB.IndexHybridDocument(ctx, shard1IDs[0],
		"HNSW Vector Graph & Reciprocal Rank Fusion",
		"RawGo vector primitive provides multi-layer HNSW approximate nearest neighbor search fused with BM25F via RRF.",
		map[string]string{"topic": "hnsw", "shard": "1"},
	); err != nil {
		t.Fatalf("nodeB IndexHybridDocument shard1[0]: %v", err)
	}
	if err := nodeB.IndexHybridDocument(ctx, shard1IDs[1],
		"Collaborative CRDT & Presence Channels",
		"RawGo realtime primitive synchronizes conflict-free replicated state and live cursors across ClusterMesh.",
		map[string]string{"topic": "crdt", "shard": "1"},
	); err != nil {
		t.Fatalf("nodeB IndexHybridDocument shard1[1]: %v", err)
	}

	// Wait for real-time CLUSTER.SEARCH.DELTA and CLUSTER.VECTOR.DELTA replication to nodeC (ReplicaAll = true)
	// while verifying shard isolation on nodeA (only shard 0) and nodeB (only shard 1).
	waitForCondition(t, 5*time.Second, func() bool {
		return nodeC.Search.Stats().Documents == 4 && nodeC.Vectors.Stats().Count == 4
	}, "real-time BM25F + HNSW delta replication to full replica nodeC")

	if nodeA.Search.Stats().Documents != 2 || nodeA.Vectors.Stats().Count != 2 {
		t.Fatalf("expected nodeA (Shard 0 owner) to store 2 docs/vectors, got search=%d vector=%d",
			nodeA.Search.Stats().Documents, nodeA.Vectors.Stats().Count)
	}
	if nodeB.Search.Stats().Documents != 2 || nodeB.Vectors.Stats().Count != 2 {
		t.Fatalf("expected nodeB (Shard 1 owner) to store 2 docs/vectors, got search=%d vector=%d",
			nodeB.Search.Stats().Documents, nodeB.Vectors.Stats().Count)
	}

	// Verify late-joiner anti-entropy snapshot sync (CLUSTER.SEARCH.SNAPSHOT + CLUSTER.VECTOR.SNAPSHOT)
	nodeD, _ := newClusterTestNode(t, ctx, "node-d", clusterID, secret)
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shCancel()
		_ = nodeD.Shutdown(shCtx)
	}()
	nodeD.Cluster.ConfigureIndexSharding(2, []int{0, 1}, true)
	if err := nodeD.Cluster.SyncIndexesFromPeerTCP(ctx, addrC); err != nil {
		t.Fatalf("nodeD SyncIndexesFromPeerTCP from nodeC: %v", err)
	}
	if nodeD.Search.Stats().Documents != 4 || nodeD.Vectors.Stats().Count != 4 {
		t.Fatalf("expected nodeD snapshot sync to apply 4 search + 4 vector records, got searchLen=%d vecLen=%d",
			nodeD.Search.Stats().Documents, nodeD.Vectors.Stats().Count)
	}

	assertValidFederatedRAG := func(proto string, resp *HybridRAGResponse) {
		t.Helper()
		if resp == nil {
			t.Fatalf("[%s] nil HybridRAGResponse", proto)
		}
		if len(resp.Hits) < 2 {
			t.Fatalf("[%s] expected at least 2 federated hybrid hits across shards, got %d (%+v)", proto, len(resp.Hits), resp)
		}
		if resp.ShardsQueried < 2 {
			t.Fatalf("[%s] expected ShardsQueried >= 2, got %d", proto, resp.ShardsQueried)
		}
		if len(resp.ParticipatingNodes) < 2 {
			t.Fatalf("[%s] expected >= 2 participating nodes, got %v", proto, resp.ParticipatingNodes)
		}
		if strings.TrimSpace(resp.Answer) == "" {
			t.Fatalf("[%s] expected synthesized RAG Answer to be non-empty", proto)
		}
		seenShard0 := false
		seenShard1 := false
		for _, h := range resp.Hits {
			if h.RRFScore <= 0 {
				t.Fatalf("[%s] expected positive RRFScore on hit %s, got %f", proto, h.ID, h.RRFScore)
			}
			if h.ID == shard0IDs[0] || h.ID == shard0IDs[1] {
				seenShard0 = true
			}
			if h.ID == shard1IDs[0] || h.ID == shard1IDs[1] {
				seenShard1 = true
			}
		}
		if !seenShard0 || !seenShard1 {
			t.Fatalf("[%s] expected scatter-gather hits from BOTH Shard 0 and Shard 1, got seenShard0=%v seenShard1=%v hits=%+v",
				proto, seenShard0, seenShard1, resp.Hits)
		}
	}

	queryText := "RawGo BM25F HNSW RRF Raft consensus vector search"

	// 1. Verify Scatter-Gather Federated Hybrid RAG over HTTP (POST /api/cluster/rag/search on nodeA, which only owns Shard 0!)
	httpReqBody, _ := json.Marshal(FederatedRAGRequest{
		Query: queryText,
		TopK:  4,
	})
	httpResp, err := http.Post("http://"+addrA+"/api/cluster/rag/search", "application/json", bytes.NewReader(httpReqBody))
	if err != nil {
		t.Fatalf("HTTP POST /api/cluster/rag/search failed: %v", err)
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP POST /api/cluster/rag/search status = %d", httpResp.StatusCode)
	}
	var httpRAGResp HybridRAGResponse
	if err := json.NewDecoder(httpResp.Body).Decode(&httpRAGResp); err != nil {
		t.Fatalf("decode HTTP RAG response: %v", err)
	}
	assertValidFederatedRAG("HTTP", &httpRAGResp)

	// 2. Verify Scatter-Gather Federated Hybrid RAG over WebSocket (/ws -> cluster.rag.search)
	wsClient, err := rawunified.DialWS(ctx, "ws://"+addrA+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS to NodeA failed: %v", err)
	}
	defer wsClient.Close(rawunified.CloseNormalClosure, "done")

	wsResp, err := wsClient.Call(ctx, "cluster.rag.search", FederatedRAGRequest{
		Query: queryText,
		TopK:  4,
	})
	if err != nil {
		t.Fatalf("wsClient Call cluster.rag.search: %v", err)
	}
	var wsRAGResp HybridRAGResponse
	if err := json.Unmarshal(wsResp.Payload, &wsRAGResp); err != nil {
		t.Fatalf("unmarshal WS cluster.rag.search response: %v", err)
	}
	assertValidFederatedRAG("WebSocket", &wsRAGResp)

	// 3. Verify Scatter-Gather Federated Hybrid RAG over TCP Envelope v1 (CLUSTER.RAG.SEARCH)
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addrA))
	if err != nil {
		t.Fatalf("NewTCPClient to NodeA: %v", err)
	}
	defer tcpClient.Close()

	wireReq, _ := json.Marshal(FederatedRAGRequest{
		Query: queryText,
		TopK:  4,
	})
	tcpResp, err := tcpClient.Call(ctx, rawunified.TCPRequest{
		Route:      "CLUSTER.RAG.SEARCH",
		Payload:    wireReq,
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("tcpClient Call CLUSTER.RAG.SEARCH: %v", err)
	}
	var tcpRAGResp HybridRAGResponse
	if err := json.Unmarshal(tcpResp.Payload, &tcpRAGResp); err != nil {
		t.Fatalf("unmarshal TCP CLUSTER.RAG.SEARCH response: %v", err)
	}
	assertValidFederatedRAG("TCP", &tcpRAGResp)

	// 4. Verify Scatter-Gather Federated Hybrid RAG over UDP Envelope v1 (CLUSTER.RAG.SEARCH)
	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addrA))
	if err != nil {
		t.Fatalf("NewUDPClient to NodeA: %v", err)
	}
	defer udpClient.Close()

	udpResp, err := udpClient.Call(ctx, rawunified.UDPRequest{
		Route:      "CLUSTER.RAG.SEARCH",
		Payload:    wireReq,
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("udpClient Call CLUSTER.RAG.SEARCH: %v", err)
	}
	if udpResp.StatusCode != rawunified.UDPStatusOK {
		t.Fatalf("UDP CLUSTER.RAG.SEARCH returned status=%d payload=%s", udpResp.StatusCode, string(udpResp.Payload))
	}
	var udpRAGResp HybridRAGResponse
	if err := json.Unmarshal(udpResp.Payload, &udpRAGResp); err != nil {
		t.Fatalf("unmarshal UDP CLUSTER.RAG.SEARCH response: %v", err)
	}
	assertValidFederatedRAG("UDP", &udpRAGResp)
}

func TestClusterDistributedTracingWaterfallAndFlamegraphAcrossHTTP_WS_TCP_UDP_Eloquent_Queue(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	clusterID := "rawgo-telemetry-mesh-v1"
	secret := "super-secret-telemetry-cluster-hmac-key"

	nodeA, addrA := newClusterTestNode(t, ctx, "node-a", clusterID, secret)
	requesttest.InstallLoopbackBearer(t, nodeA.TokenSigner)
	nodeB, addrB := newClusterTestNode(t, ctx, "node-b", clusterID, secret)
	nodeC, addrC := newClusterTestNode(t, ctx, "node-c", clusterID, secret)

	// Configure 2 shards across the 3-node cluster so ScatterGatherHybridRAG exercises cross-node TCP/UDP shard RPCs.
	nodeA.Cluster.SetAutoReplicateIndexes(false)
	nodeB.Cluster.SetAutoReplicateIndexes(false)
	nodeC.Cluster.SetAutoReplicateIndexes(false)
	nodeA.Cluster.ConfigureIndexSharding(2, []int{0}, true)
	nodeB.Cluster.ConfigureIndexSharding(2, []int{1}, true)
	nodeC.Cluster.ConfigureIndexSharding(2, []int{0, 1}, true)

	if err := nodeA.Cluster.Join(ctx, addrB, addrC); err != nil {
		t.Fatalf("nodeA Join: %v", err)
	}
	if err := nodeB.Cluster.Join(ctx, addrA, addrC); err != nil {
		t.Fatalf("nodeB Join: %v", err)
	}
	if err := nodeC.Cluster.Join(ctx, addrA, addrB); err != nil {
		t.Fatalf("nodeC Join: %v", err)
	}

	// Seed a document on nodeA (shard 0) and nodeB (shard 1) for ScatterGatherHybridRAG.
	var shard0DocID, shard1DocID string
	for i := 1; shard0DocID == "" || shard1DocID == ""; i++ {
		id := fmt.Sprintf("trace-doc-%d", i)
		if search.ShardForID(id, 2) == 0 && shard0DocID == "" {
			shard0DocID = id
		} else if search.ShardForID(id, 2) == 1 && shard1DocID == "" {
			shard1DocID = id
		}
	}
	if err := nodeA.IndexHybridDocument(ctx, shard0DocID,
		"Distributed Tracing & W3C Traceparent",
		"OpenTelemetry-compatible W3C traceparent and Envelope v1 propagation across HTTP, WS, TCP, and UDP.",
		map[string]string{"topic": "telemetry"},
	); err != nil {
		t.Fatalf("nodeA IndexHybridDocument: %v", err)
	}
	if err := nodeB.IndexHybridDocument(ctx, shard1DocID,
		"Cluster Flamegraphs & Critical Path",
		"Multi-node flamegraph aggregation across Eloquent queries, Queue workers, and ClusterMesh RPCs.",
		map[string]string{"topic": "flamegraph"},
	); err != nil {
		t.Fatalf("nodeB IndexHybridDocument: %v", err)
	}

	// Register a business operation on nodeA that performs a scatter-gather federated RAG query across the cluster.
	nodeA.RegisterOperation("workflow.federated_rag", func(opCtx context.Context, a *App, input map[string]any) (any, error) {
		q, _ := input["query"].(string)
		return a.Cluster.ScatterGatherHybridRAG(opCtx, FederatedRAGRequest{
			Query: q,
			TopK:  4,
		})
	})

	// Register a background queue job handler on nodeB that processes a stolen job from nodeA,
	// queries Eloquent on nodeB, and invokes a UDP Envelope v1 RPC on nodeC!
	var jobProcessed TraceIDCapture
	nodeB.Queue.Register("audit.index_sync", func(jobCtx context.Context, job queue.Job) error {
		// 1. Eloquent read inside the background queue worker on nodeB (linked to parent Queue.Process span!)
		_, err := Model[clusterTenantAccount](nodeB).Where("tier", "=", "enterprise").Get(jobCtx)
		if err != nil {
			return err
		}
		// 2. Outbound UDP Envelope v1 RPC from nodeB worker to nodeC ("OP.EXEC cluster.status")
		udpCliBC, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addrC))
		if err != nil {
			return err
		}
		defer udpCliBC.Close()
		uResp, err := udpCliBC.Call(jobCtx, rawunified.UDPRequest{
			Route:      "OP.EXEC cluster.status",
			Payload:    []byte(`{}`),
			Idempotent: true,
		})
		if err != nil {
			return err
		}
		if uResp.StatusCode != rawunified.UDPStatusOK {
			return fmt.Errorf("unexpected UDP status %d", uResp.StatusCode)
		}
		if sc, ok := telemetry.SpanContextFromContext(jobCtx); ok {
			jobProcessed.Store(sc.TraceID, sc.SpanID)
		}
		return nil
	})

	// Register an HTTP endpoint on nodeA that orchestrates:
	//   HTTP Request -> Eloquent Create + Select -> Business Operation (Scatter-Gather Cluster RAG over TCP) -> Queue.Enqueue
	nodeA.Router.Get("/api/distributed-workflow", func(w http.ResponseWriter, r *http.Request) {
		reqCtx := r.Context()

		// 1. Eloquent Write on nodeA
		acct := &clusterTenantAccount{
			ID:        "acct-trace-1",
			Name:      "Acme Distributed Telemetry",
			Tier:      "enterprise",
			Region:    "us-east",
			SecretKey: "sk_live_redact_me",
		}
		if err := Model[clusterTenantAccount](nodeA).Create(reqCtx, acct); err != nil {
			_ = rawunified.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}

		// 2. Eloquent Read on nodeA
		rows, err := Model[clusterTenantAccount](nodeA).Where("tier", "=", "enterprise").Get(reqCtx)
		if err != nil {
			_ = rawunified.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}

		// 3. Reusable Operation on nodeA that scatter-gathers across nodeB & nodeC over TCP Envelope v1
		ragRes, err := nodeA.ExecuteOperation(reqCtx, "workflow.federated_rag", map[string]any{
			"query": "Distributed Tracing Flamegraphs W3C traceparent",
		})
		if err != nil {
			_ = rawunified.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}

		// 4. Enqueue a background job on nodeA (to be stolen and executed by nodeB!)
		job, err := nodeA.Queue.Enqueue(reqCtx, queue.Job{
			Queue: "default",
			Type:  "audit.index_sync",
			Payload: map[string]string{
				"account_id": acct.ID,
			},
		})
		if err != nil {
			_ = rawunified.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}

		_ = rawunified.JSON(w, http.StatusOK, map[string]any{
			"accounts": len(rows),
			"job_id":   job.ID,
			"rag":      ragRes,
		})
	})

	// Initiate the distributed trace from an upstream W3C traceparent header over HTTP to nodeA!
	upstreamTraceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	upstreamSpanID := "00f067aa0ba902b7"
	upstreamTraceparent := fmt.Sprintf("00-%s-%s-01", upstreamTraceID, upstreamSpanID)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addrA+"/api/distributed-workflow", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("traceparent", upstreamTraceparent)
	req.Header.Set("tracestate", "vendor=upstream")

	httpResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/distributed-workflow: %v", err)
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(httpResp.Body)
		t.Fatalf("expected 200 OK from /api/distributed-workflow, got %d: %s", httpResp.StatusCode, string(body))
	}

	// Verify HTTP response headers include propagated W3C traceparent and X-Trace-Id.
	if gotTraceID := httpResp.Header.Get("X-Trace-Id"); gotTraceID != upstreamTraceID {
		t.Fatalf("expected X-Trace-Id=%s, got %q", upstreamTraceID, gotTraceID)
	}
	if respTP := httpResp.Header.Get("Traceparent"); !strings.HasPrefix(respTP, "00-"+upstreamTraceID+"-") {
		t.Fatalf("expected response Traceparent to carry traceID %s, got %q", upstreamTraceID, respTP)
	}

	// Wait briefly for WAL replication of clusterTenantAccount to reach nodeB, then steal the queued job from nodeA to nodeB!
	_ = nodeB.Cluster.SyncFromPeerTCP(ctx, addrA)
	stolen, err := nodeB.Cluster.StealWorkFromPeerTCP(ctx, addrA, 5, "default")
	if err != nil {
		t.Fatalf("nodeB StealWorkFromPeerTCP from nodeA: %v", err)
	}
	if len(stolen) != 1 {
		t.Fatalf("expected nodeB to steal 1 job from nodeA, got %d", len(stolen))
	}
	// Verify stolen job preserved W3C traceparent metadata across nodes!
	if !strings.HasPrefix(stolen[0].Metadata["traceparent"], "00-"+upstreamTraceID+"-") {
		t.Fatalf("expected stolen job Metadata[traceparent] to carry trace %s, got %q", upstreamTraceID, stolen[0].Metadata["traceparent"])
	}

	// Process the stolen job on nodeB (which also queries Eloquent on nodeB and calls nodeC over UDP Envelope v1!).
	processed, err := nodeB.Queue.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("nodeB ProcessNext failed: processed=%v err=%v", processed, err)
	}
	if gotJobTrace, _ := jobProcessed.Load(); gotJobTrace != upstreamTraceID {
		t.Fatalf("expected nodeB queue worker to execute under TraceID %s, got %q", upstreamTraceID, gotJobTrace)
	}

	// Also verify direct client-to-server W3C traceparent propagation over WebSocket, TCP, and UDP!
	wsClient, err := rawunified.DialWS(ctx, "ws://"+addrA+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS to nodeA: %v", err)
	}
	defer wsClient.Close(rawunified.CloseNormalClosure, "done")

	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addrA))
	if err != nil {
		t.Fatalf("NewTCPClient to nodeA: %v", err)
	}
	defer tcpClient.Close()

	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addrA))
	if err != nil {
		t.Fatalf("NewUDPClient to nodeA: %v", err)
	}
	defer udpClient.Close()

	// Execute a WebSocket RPC inside the same distributed trace context so WS also appears in the trace waterfall!
	wsTraceCtx := telemetry.ContextWithSpanContext(ctx, telemetry.SpanContext{
		TraceID:    upstreamTraceID,
		SpanID:     upstreamSpanID,
		TraceFlags: telemetry.FlagSampled,
		NodeID:     "external-client",
	})
	wsTraceCtx = telemetry.ContextWithTracer(wsTraceCtx, nodeA.Telemetry)
	wsOpResp, err := wsClient.Call(wsTraceCtx, "op.exec", map[string]any{
		"operation": "cluster.status",
		"input":     map[string]any{},
	})
	if err != nil {
		t.Fatalf("wsClient.Call op.exec: %v", err)
	}
	if wsOpResp.Meta["trace_id"] != upstreamTraceID {
		t.Fatalf("expected WS response Meta[trace_id]=%s, got %+v", upstreamTraceID, wsOpResp.Meta)
	}

	// Assert helper to validate the multi-node TraceWaterfall and Cluster Flamegraph across all 4 protocols.
	assertValidWaterfallAndFlamegraph := func(proto string, wf *telemetry.TraceWaterfall, fg *telemetry.FlamegraphReport) {
		t.Helper()
		if wf == nil {
			t.Fatalf("[%s] nil TraceWaterfall", proto)
		}
		if wf.TraceID != upstreamTraceID {
			t.Fatalf("[%s] expected TraceID=%s, got %s", proto, upstreamTraceID, wf.TraceID)
		}
		if wf.SpanCount < 10 {
			t.Fatalf("[%s] expected at least 10 spans across HTTP, Eloquent, TCP, UDP, WS, and Queue, got %d", proto, wf.SpanCount)
		}
		// Must include all 3 cluster nodes (node-a, node-b, node-c).
		nodeSet := make(map[string]bool)
		for _, n := range wf.Nodes {
			nodeSet[n] = true
		}
		for _, expectedNode := range []string{"node-a", "node-b", "node-c"} {
			if !nodeSet[expectedNode] {
				t.Fatalf("[%s] expected Nodes to include %q, got %v", proto, expectedNode, wf.Nodes)
			}
		}
		if wf.CrossNodeHops < 3 {
			t.Fatalf("[%s] expected CrossNodeHops >= 3 (node-a->node-b/node-c RAG, node-a->node-b Queue steal, node-b->node-c UDP), got %d", proto, wf.CrossNodeHops)
		}
		// Must include all transports: http, db, tcp, udp, ws, queue, internal.
		trSet := make(map[string]bool)
		for _, tr := range wf.Transports {
			trSet[tr] = true
		}
		for _, tr := range []string{"http", "db", "tcp", "udp", "ws", "queue", "internal"} {
			if !trSet[tr] {
				t.Fatalf("[%s] expected Transports to include %q, got %v", proto, tr, wf.Transports)
			}
		}
		if len(wf.CriticalPathSpanIDs) == 0 {
			t.Fatalf("[%s] expected non-empty CriticalPathSpanIDs", proto)
		}
		if fg == nil {
			t.Fatalf("[%s] nil FlamegraphReport", proto)
		}
		if fg.SpanCount < 10 {
			t.Fatalf("[%s] expected Flamegraph SpanCount >= 10, got %d", proto, fg.SpanCount)
		}
		joinedFolded := strings.Join(fg.FoldedStacks, "\n")
		if !strings.Contains(joinedFolded, "[node-a|") || !strings.Contains(joinedFolded, "[node-b|") || !strings.Contains(joinedFolded, "[node-c|") {
			t.Fatalf("[%s] expected FoldedStacks to contain [node-a|, [node-b|, and [node-c|, got:\n%s", proto, joinedFolded)
		}
	}

	// 1. Query Distributed Trace Waterfall & Flamegraph over HTTP (`GET /api/telemetry/traces/:traceID`)
	traceHTTPResp, err := http.Get("http://" + addrA + "/api/telemetry/traces/" + upstreamTraceID)
	if err != nil {
		t.Fatalf("GET /api/telemetry/traces/:traceID: %v", err)
	}
	defer traceHTTPResp.Body.Close()
	if traceHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/telemetry/traces/:traceID status=%d", traceHTTPResp.StatusCode)
	}
	var httpTraceOut struct {
		Waterfall  *telemetry.TraceWaterfall   `json:"waterfall"`
		Flamegraph *telemetry.FlamegraphReport `json:"flamegraph"`
	}
	if err := json.NewDecoder(traceHTTPResp.Body).Decode(&httpTraceOut); err != nil {
		t.Fatalf("decode HTTP trace response: %v", err)
	}
	assertValidWaterfallAndFlamegraph("HTTP", httpTraceOut.Waterfall, httpTraceOut.Flamegraph)

	// Verify HTTP SVG Flamegraph (`GET /api/telemetry/flamegraph?trace_id=...&format=svg`)
	svgResp, err := http.Get("http://" + addrB + "/api/telemetry/flamegraph?trace_id=" + upstreamTraceID + "&format=svg")
	if err != nil {
		t.Fatalf("GET /api/telemetry/flamegraph?format=svg: %v", err)
	}
	defer svgResp.Body.Close()
	svgBytes, _ := io.ReadAll(svgResp.Body)
	if svgResp.StatusCode != http.StatusOK || !strings.Contains(string(svgBytes), "<svg") || !strings.Contains(string(svgBytes), "[node-b|") {
		t.Fatalf("expected valid SVG flamegraph from nodeB, got status=%d len=%d", svgResp.StatusCode, len(svgBytes))
	}

	// Verify HTTP OTLP/JSON export (`GET /api/telemetry/otlp?trace_id=...`)
	otlpResp, err := http.Get("http://" + addrC + "/api/telemetry/otlp?trace_id=" + upstreamTraceID)
	if err != nil {
		t.Fatalf("GET /api/telemetry/otlp: %v", err)
	}
	defer otlpResp.Body.Close()
	otlpBytes, _ := io.ReadAll(otlpResp.Body)
	if otlpResp.StatusCode != http.StatusOK || !strings.Contains(string(otlpBytes), `"resourceSpans"`) || !strings.Contains(string(otlpBytes), upstreamTraceID) {
		t.Fatalf("expected valid OTLP/JSON export from nodeC, got status=%d body=%s", otlpResp.StatusCode, string(otlpBytes))
	}

	// Verify Interactive HTML Inspector (`GET /_telemetry?trace_id=...`)
	htmlResp, err := http.Get("http://" + addrA + "/_telemetry?trace_id=" + upstreamTraceID)
	if err != nil {
		t.Fatalf("GET /_telemetry: %v", err)
	}
	defer htmlResp.Body.Close()
	htmlBytes, _ := io.ReadAll(htmlResp.Body)
	if htmlResp.StatusCode != http.StatusOK || !strings.Contains(string(htmlBytes), "Trace Waterfall") || !strings.Contains(string(htmlBytes), "Cluster Flamegraph") {
		t.Fatalf("expected valid HTML inspector at /_telemetry, got status=%d", htmlResp.StatusCode)
	}

	// 2. Query Distributed Trace Waterfall & Flamegraph over WebSocket (`telemetry.trace.get`)
	wsTraceResp, err := wsClient.Call(ctx, "telemetry.trace.get", map[string]any{
		"trace_id": upstreamTraceID,
	})
	if err != nil {
		t.Fatalf("WS telemetry.trace.get: %v", err)
	}
	var wsTraceOut struct {
		Waterfall  *telemetry.TraceWaterfall   `json:"waterfall"`
		Flamegraph *telemetry.FlamegraphReport `json:"flamegraph"`
	}
	if err := json.Unmarshal(wsTraceResp.Payload, &wsTraceOut); err != nil {
		t.Fatalf("unmarshal WS telemetry.trace.get: %v", err)
	}
	assertValidWaterfallAndFlamegraph("WebSocket", wsTraceOut.Waterfall, wsTraceOut.Flamegraph)

	// 3. Query Distributed Trace Waterfall & Flamegraph over TCP Envelope v1 (`TELEMETRY.TRACE.GET`)
	reqTraceBytes, _ := json.Marshal(map[string]string{"trace_id": upstreamTraceID})
	tcpTraceResp, err := tcpClient.Call(ctx, rawunified.TCPRequest{
		Route:      "TELEMETRY.TRACE.GET",
		Payload:    reqTraceBytes,
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("TCP TELEMETRY.TRACE.GET: %v", err)
	}
	var tcpTraceOut struct {
		Waterfall  *telemetry.TraceWaterfall   `json:"waterfall"`
		Flamegraph *telemetry.FlamegraphReport `json:"flamegraph"`
	}
	if err := json.Unmarshal(tcpTraceResp.Payload, &tcpTraceOut); err != nil {
		t.Fatalf("unmarshal TCP TELEMETRY.TRACE.GET: %v", err)
	}
	assertValidWaterfallAndFlamegraph("TCP", tcpTraceOut.Waterfall, tcpTraceOut.Flamegraph)

	// 4. Query Distributed Trace Waterfall & Flamegraph over UDP Envelope v1 (`TELEMETRY.TRACE.GET`)
	udpTraceResp, err := udpClient.Call(ctx, rawunified.UDPRequest{
		Route:      "TELEMETRY.TRACE.GET",
		Payload:    reqTraceBytes,
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("UDP TELEMETRY.TRACE.GET: %v", err)
	}
	if udpTraceResp.StatusCode != rawunified.UDPStatusOK {
		t.Fatalf("UDP TELEMETRY.TRACE.GET status=%d payload=%s", udpTraceResp.StatusCode, string(udpTraceResp.Payload))
	}
	var udpTraceOut struct {
		Waterfall  *telemetry.TraceWaterfall   `json:"waterfall"`
		Flamegraph *telemetry.FlamegraphReport `json:"flamegraph"`
	}
	if err := json.Unmarshal(udpTraceResp.Payload, &udpTraceOut); err != nil {
		t.Fatalf("unmarshal UDP TELEMETRY.TRACE.GET: %v", err)
	}
	assertValidWaterfallAndFlamegraph("UDP", udpTraceOut.Waterfall, udpTraceOut.Flamegraph)
}

type TraceIDCapture struct {
	mu      sync.Mutex
	traceID string
	spanID  string
}

func (c *TraceIDCapture) Store(traceID, spanID string) {
	c.mu.Lock()
	c.traceID = traceID
	c.spanID = spanID
	c.mu.Unlock()
}

func (c *TraceIDCapture) Load() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.traceID, c.spanID
}
