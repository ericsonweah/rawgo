package gossip

import "testing"

func TestPhiAccrualDetectorSWIMRefutationAndMerkleAntiEntropy(t *testing.T) {
	// 1. Hayashibara Phi-Accrual detector: steady 100ms heartbeats then silence
	det := NewPhiAccrualDetector(20, 10.0)
	for i := int64(0); i <= 10; i++ {
		det.RecordHeartbeat("node-b", i*100)
	}
	phiHealthy := det.Phi("node-b", 1050) // 50ms since last heartbeat (mean=100ms)
	phiSuspect := det.Phi("node-b", 1800) // 800ms since last heartbeat (8x mean)
	if phiHealthy >= 1.0 {
		t.Fatalf("expected healthy phi < 1.0 at +50ms, got %f", phiHealthy)
	}
	if phiSuspect < 8.0 {
		t.Fatalf("expected suspect phi >= 8.0 at +800ms, got %f", phiSuspect)
	}

	// 2. SWIM membership & suspicion refutation
	nodeA := NewSWIMNode("node-a", "10.0.0.1:7946", 2)
	nodeA.ApplyUpdate(GossipUpdate{NodeID: "node-b", Addr: "10.0.0.2:7946", Status: StatusAlive, Incarnation: 1})

	// If a peer falsely suspects node-a at incarnation 1, node-a refutes by bumping its incarnation to 2 (ALIVE)
	if !nodeA.ApplyUpdate(GossipUpdate{NodeID: "node-a", Addr: "10.0.0.1:7946", Status: StatusSuspect, Incarnation: 1}) {
		t.Fatalf("expected node-a to refute suspicion")
	}
	piggy := nodeA.SelectPiggyback(4)
	foundRefute := false
	for _, u := range piggy {
		if u.NodeID == "node-a" && u.Status == StatusAlive && u.Incarnation == 2 {
			foundRefute = true
		}
	}
	if !foundRefute {
		t.Fatalf("expected piggyback queue to contain node-a ALIVE incarnation=2 refutation, got %+v", piggy)
	}

	// 3. Bucketed Merkle Anti-Entropy reconciliation
	store1 := NewAntiEntropyStore("node-a")
	store2 := NewAntiEntropyStore("node-b")

	store1.Put("service:auth", "v1", 100)
	store1.Put("service:billing", "v2", 200)
	store2.Put("service:auth", "v1", 100)
	store2.Put("service:billing", "v1", 150) // older LWW version
	store2.Put("service:search", "v3", 300)  // missing on store1

	d1 := store1.ComputeDigest()
	d2 := store2.ComputeDigest()
	if d1.RootHash == d2.RootHash {
		t.Fatalf("expected divergent Merkle root hashes before anti-entropy")
	}

	diffBuckets := store1.DiffBuckets(d2)
	if len(diffBuckets) == 0 || len(diffBuckets) >= MerkleBucketCount {
		t.Fatalf("expected only modified buckets to differ, got %v", diffBuckets)
	}

	// Exchange only entries in the differing Merkle buckets
	deltaFrom1 := store1.EntriesForBuckets(diffBuckets)
	deltaFrom2 := store2.EntriesForBuckets(diffBuckets)
	store1.Merge(deltaFrom2)
	store2.Merge(deltaFrom1)

	if store1.ComputeDigest().RootHash != store2.ComputeDigest().RootHash {
		t.Fatalf("expected identical Merkle root hashes after bucket delta exchange")
	}
	if e, ok := store2.Get("service:billing"); !ok || e.Value != "v2" {
		t.Fatalf("expected store2 service:billing to converge to v2, got %+v", e)
	}
	if e, ok := store1.Get("service:search"); !ok || e.Value != "v3" {
		t.Fatalf("expected store1 service:search to converge to v3, got %+v", e)
	}
}
