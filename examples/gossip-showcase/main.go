package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/gossip"
)

func runShowcase() (float64, uint64, bool) {
	det := gossip.NewPhiAccrualDetector(16, 10.0)
	for i := int64(0); i <= 8; i++ {
		det.RecordHeartbeat("peer-1", i*100)
	}
	phi := det.Phi("peer-1", 1500)

	node := gossip.NewSWIMNode("self", "127.0.0.1:7000", 2)
	node.ApplyUpdate(gossip.GossipUpdate{NodeID: "self", Addr: "127.0.0.1:7000", Status: gossip.StatusSuspect, Incarnation: 1})
	inc := node.Members()[0].Incarnation

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	secret := []byte("showcase-cluster-secret")

	mk := func(id string) (*gossip.ClusterAgent, error) {
		ag, err := gossip.NewClusterAgent(gossip.ClusterConfig{
			NodeID:               id,
			BindUDPAddr:          "127.0.0.1:0",
			BindTCPAddr:          "127.0.0.1:0",
			ClusterSecret:        secret,
			DirectProbeTimeout:   40 * time.Millisecond,
			IndirectProbeTimeout: 120 * time.Millisecond,
			SuspectTimeout:       200 * time.Millisecond,
		})
		if err != nil {
			return nil, err
		}
		if err := ag.Start(ctx); err != nil {
			return nil, err
		}
		return ag, nil
	}

	n1, err := mk("n1")
	if err != nil {
		return phi, inc, false
	}
	defer n1.Shutdown(context.Background())
	n2, err := mk("n2")
	if err != nil {
		return phi, inc, false
	}
	defer n2.Shutdown(context.Background())
	n3, err := mk("n3")
	if err != nil {
		return phi, inc, false
	}
	defer n3.Shutdown(context.Background())

	_ = n2.Join(ctx, n1.UDPAddr())
	_ = n3.Join(ctx, n1.UDPAddr(), n2.UDPAddr())
	_ = n1.Join(ctx, n2.UDPAddr(), n3.UDPAddr())
	_ = n2.Join(ctx, n3.UDPAddr())

	// Simulate asymmetric UDP link drop n1 <-> n3 rescued via indirect PING-REQ through n2
	n3UDP := n3.UDPAddr()
	n1.SetPacketDropFilter(func(_ string, remote string, _ uint8) bool { return remote == n3UDP })
	for _, m := range n1.SWIM().Members() {
		if m.NodeID == "n3" {
			_ = n1.ProbePeer(ctx, m)
		}
	}
	n1.SetPacketDropFilter(nil)

	// Replicate LWW state + tombstone deletion over RGST1 TCP stream sync
	n1.Store().Put("k1", "v2", 200)
	n1.Store().Put("stale", "v1", 100)
	n3.Store().Delete("stale", 300)
	_, _, syncErr := n1.SyncAntiEntropyTCP(ctx, n3.TCPAddr())
	_, stillExists := n1.Store().Get("stale")
	converged := syncErr == nil && !stillExists &&
		n1.Stats().IndirectProbeRescues >= 1 &&
		n1.Store().ComputeDigest().RootHash == n3.Store().ComputeDigest().RootHash

	return phi, inc, converged
}

func main() {
	phi, inc, conv := runShowcase()
	fmt.Printf("Gossip v0.2.0 Phi=%.2f RefutedIncarnation=%d UDPRescueAndTCPConverged=%v\n", phi, inc, conv)
}
