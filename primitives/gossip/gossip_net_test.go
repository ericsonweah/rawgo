package gossip

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestSWIMClusterUDPIndirectProbeRescueFailureDetectionAndTCPSync(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	secret := []byte("rawgo-gossip-v2-hmac-secret")
	mkAgent := func(id string) *ClusterAgent {
		t.Helper()
		ag, err := NewClusterAgent(ClusterConfig{
			NodeID:               id,
			BindUDPAddr:          "127.0.0.1:0",
			BindTCPAddr:          "127.0.0.1:0",
			ClusterSecret:        secret,
			MaxDatagramBytes:     1200,
			DirectProbeTimeout:   50 * time.Millisecond,
			IndirectProbeTimeout: 140 * time.Millisecond,
			SuspectTimeout:       180 * time.Millisecond,
			IndirectPeers:        2,
		})
		if err != nil {
			t.Fatalf("NewClusterAgent(%s): %v", id, err)
		}
		if err := ag.Start(ctx); err != nil {
			t.Fatalf("Start(%s): %v", id, err)
		}
		return ag
	}

	nodeA := mkAgent("node-a")
	defer nodeA.Shutdown(context.Background())
	nodeB := mkAgent("node-b")
	defer nodeB.Shutdown(context.Background())
	nodeC := mkAgent("node-c")
	defer nodeC.Shutdown(context.Background())

	// Join nodeB and nodeC to nodeA over real UDP sockets, then ensure full 3-node mesh visibility
	if err := nodeB.Join(ctx, nodeA.UDPAddr()); err != nil {
		t.Fatalf("nodeB.Join: %v", err)
	}
	if err := nodeC.Join(ctx, nodeA.UDPAddr(), nodeB.UDPAddr()); err != nil {
		t.Fatalf("nodeC.Join: %v", err)
	}
	// Exchange one probe round so nodeA and nodeB both know nodeC's UDP & TCP addresses
	if err := nodeA.Join(ctx, nodeB.UDPAddr(), nodeC.UDPAddr()); err != nil {
		t.Fatalf("nodeA.Join mesh: %v", err)
	}
	if err := nodeB.Join(ctx, nodeC.UDPAddr()); err != nil {
		t.Fatalf("nodeB.Join nodeC: %v", err)
	}

	// 1. Asymmetric direct UDP drop between nodeA and nodeC:
	// Block all direct UDP packets between nodeA <-> nodeC while keeping nodeA <-> nodeB and nodeB <-> nodeC healthy.
	cUDP := nodeC.UDPAddr()
	aUDP := nodeA.UDPAddr()
	nodeA.SetPacketDropFilter(func(_ string, remote string, _ uint8) bool {
		return remote == cUDP
	})
	nodeC.SetPacketDropFilter(func(_ string, remote string, _ uint8) bool {
		return remote == aUDP
	})

	var targetC Member
	for _, m := range nodeA.SWIM().Members() {
		if m.NodeID == "node-c" {
			targetC = m
		}
	}
	if targetC.NodeID != "node-c" {
		t.Fatalf("expected node-c in nodeA membership table, got %+v", nodeA.SWIM().Members())
	}

	// ProbePeer from nodeA -> nodeC must fail direct PING, fan out PING-REQ via nodeB, and succeed!
	if err := nodeA.ProbePeer(ctx, targetC); err != nil {
		t.Fatalf("expected indirect PING-REQ via nodeB to rescue asymmetric drop, got err=%v", err)
	}
	stA := nodeA.Stats()
	if stA.IndirectProbes == 0 || stA.IndirectProbeRescues == 0 {
		t.Fatalf("expected IndirectProbeRescues >= 1, got stats=%+v", stA)
	}
	for _, m := range nodeA.SWIM().Members() {
		if m.NodeID == "node-c" && m.Status != StatusAlive {
			t.Fatalf("expected node-c to remain ALIVE after indirect rescue, got %+v", m)
		}
	}

	// Clear drop filter and verify TCP push-pull Merkle anti-entropy + LWW tombstone convergence
	nodeA.SetPacketDropFilter(nil)
	nodeC.SetPacketDropFilter(nil)

	nodeA.Store().Put("config:region", "us-west-2", 100)
	nodeA.Store().Put("config:obsolete", "old-val", 110)
	nodeC.Store().Put("config:obsolete", "old-val", 110)
	nodeC.Store().Delete("config:obsolete", 250) // newer LWW tombstone on nodeC
	nodeC.Store().Put("config:feature_x", "enabled", 300)

	pushed, pulled, err := nodeA.SyncAntiEntropyTCP(ctx, nodeC.TCPAddr())
	if err != nil {
		t.Fatalf("SyncAntiEntropyTCP: %v", err)
	}
	if pushed == 0 || pulled == 0 {
		t.Fatalf("expected bidirectional push-pull delta application, got pushed=%d pulled=%d", pushed, pulled)
	}
	if _, ok := nodeA.Store().Get("config:obsolete"); ok {
		t.Fatalf("expected LWW tombstone from nodeC to delete config:obsolete on nodeA")
	}
	if v, ok := nodeC.Store().Get("config:region"); !ok || v.Value != "us-west-2" {
		t.Fatalf("expected nodeC to receive config:region, got %+v", v)
	}
	// Second TCP sync when already converged must transfer 0 entries
	pushed2, pulled2, err := nodeA.SyncAntiEntropyTCP(ctx, nodeC.TCPAddr())
	if err != nil || pushed2 != 0 || pulled2 != 0 {
		t.Fatalf("expected 0-delta O(1) root-hash short-circuit on converged stores, got pushed=%d pulled=%d err=%v", pushed2, pulled2, err)
	}

	// 2. Spoofed HMAC & malformed datagram rejection on live UDP socket
	rawConn, err := net.Dial("udp", nodeA.UDPAddr())
	if err != nil {
		t.Fatalf("raw udp dial: %v", err)
	}
	defer rawConn.Close()
	_, _ = rawConn.Write([]byte("CORRUPT_PACKET"))
	badAuthPkt, err := EncodeRGS1Datagram(SWIMWireMessage{
		MsgType: swimMsgPing,
		Seq:     999,
		FromID:  "attacker",
	}, []byte("wrong-secret"), 1200)
	if err != nil {
		t.Fatalf("EncodeRGS1Datagram bad auth: %v", err)
	}
	_, _ = rawConn.Write(badAuthPkt)

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s := nodeA.Stats()
		if s.UDPMalformedDrops >= 1 && s.UDPAuthFailures >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sAfterAttack := nodeA.Stats()
	if sAfterAttack.UDPMalformedDrops < 1 || sAfterAttack.UDPAuthFailures < 1 {
		t.Fatalf("expected malformed and bad-HMAC UDP packets to be rejected and counted, got %+v", sAfterAttack)
	}

	// 3. Genuine node failure: shut down nodeC -> ProbePeer marks SUSPECT -> SweepTimeouts promotes to DEAD
	if err := nodeC.Shutdown(ctx); err != nil {
		t.Fatalf("nodeC.Shutdown: %v", err)
	}
	if err := nodeA.ProbePeer(ctx, targetC); !errors.Is(err, ErrProbeTimeout) {
		t.Fatalf("expected ErrProbeTimeout after nodeC shutdown, got %v", err)
	}
	time.Sleep(210 * time.Millisecond)
	deaths := nodeA.SWIM().SweepTimeouts(time.Now().UTC())
	if len(deaths) != 1 || deaths[0].NodeID != "node-c" || deaths[0].Status != StatusDead {
		t.Fatalf("expected SweepTimeouts to transition node-c SUSPECT -> DEAD, got %+v", deaths)
	}
}

func TestAntiEntropyBoundsTombstonePruningAndMTUPiggybackTrimming(t *testing.T) {
	store := NewAntiEntropyStoreWithOptions("node-1", AntiEntropyOptions{
		MaxEntries:    3,
		MaxKeyBytes:   32,
		MaxValueBytes: 64,
	})
	if err := store.PutChecked("k1", "v1", 10); err != nil {
		t.Fatalf("PutChecked k1: %v", err)
	}
	if err := store.PutChecked("k2", "v2", 20); err != nil {
		t.Fatalf("PutChecked k2: %v", err)
	}
	if err := store.PutChecked("k3", string(make([]byte, 100)), 30); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge, got %v", err)
	}
	if err := store.PutChecked("k3", "v3", 30); err != nil {
		t.Fatalf("PutChecked k3: %v", err)
	}
	if err := store.PutChecked("k4", "v4", 40); !errors.Is(err, ErrStoreFull) {
		t.Fatalf("expected ErrStoreFull at MaxEntries=3, got %v", err)
	}
	// Deleting existing key k2 must succeed even when store is at MaxEntries
	if !store.Delete("k2", 50) {
		t.Fatalf("expected Delete on existing key at capacity to succeed")
	}
	if store.Len() != 2 || store.TombstoneCount() != 1 {
		t.Fatalf("expected Len=2 TombstoneCount=1, got Len=%d TombstoneCount=%d", store.Len(), store.TombstoneCount())
	}
	if pruned := store.PruneTombstones(60); pruned != 1 {
		t.Fatalf("expected 1 pruned tombstone, got %d", pruned)
	}
	if err := store.PutChecked("k4", "v4", 70); err != nil {
		t.Fatalf("expected PutChecked k4 to succeed after tombstone prune, got %v", err)
	}

	// Verify MTU piggyback trimming preserves unsent updates instead of dropping them
	swim := NewSWIMNode("self", "127.0.0.1:7000", 2)
	for i := 0; i < 20; i++ {
		swim.ApplyUpdate(GossipUpdate{
			NodeID:      fmt.Sprintf("peer-%02d", i),
			Addr:        fmt.Sprintf("10.0.0.%d:7000", i+1),
			Status:      StatusAlive,
			Incarnation: 1,
		})
	}
	batch1, trimmed := swim.SelectPiggybackFitting(20, func(cand []GossipUpdate) bool {
		_, err := EncodeRGS1Datagram(SWIMWireMessage{
			MsgType: swimMsgPing,
			Seq:     1,
			FromID:  "self",
			Updates: cand,
		}, nil, 420)
		return err == nil
	})
	if len(batch1) == 0 || trimmed == 0 {
		t.Fatalf("expected partial batch fitting 420B MTU with >0 trimmed updates, got batch=%d trimmed=%d", len(batch1), trimmed)
	}
}
