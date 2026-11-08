package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"rawgo.local/primitives/config"
	"rawgo.local/primitives/store"
	rawunified "rawgo.local/primitives/unified"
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

	// Wait for NodeC's WebSocket client to receive the replicated ModelEvent and LiveQueryDelta!
	select {
	case ev := <-nodeCEventCh:
		if ev.ModelID != "ten-1" || ev.Stage != "created" || !ev.Replicated || ev.OriginNodeID != "node-a" {
			t.Fatalf("unexpected replicated ModelEvent on NodeC: %+v", ev)
		}
		if _, leaked := ev.Model["secret_key"]; leaked {
			t.Fatalf("SECURITY VIOLATION: secret_key leaked in replicated ModelEvent on NodeC: %+v", ev.Model)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for replicated ModelEvent on NodeC")
	}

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
