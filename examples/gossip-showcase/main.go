package main

import (
	"fmt"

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

	s1 := gossip.NewAntiEntropyStore("n1")
	s2 := gossip.NewAntiEntropyStore("n2")
	s1.Put("k1", "v2", 200)
	s2.Put("k1", "v1", 100)
	diffs := s1.DiffBuckets(s2.ComputeDigest())
	s2.Merge(s1.EntriesForBuckets(diffs))
	converged := s1.ComputeDigest().RootHash == s2.ComputeDigest().RootHash
	return phi, inc, converged
}

func main() {
	phi, inc, conv := runShowcase()
	fmt.Printf("Gossip Phi=%.2f RefutedIncarnation=%d Converged=%v\n", phi, inc, conv)
}
