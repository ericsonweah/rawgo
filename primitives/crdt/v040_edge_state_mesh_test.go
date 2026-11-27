package crdt

import (
	"slices"
	"testing"
)

func TestEdgeStateMeshPartitionAndAntiEntropyConvergence(t *testing.T) {
	coord := NewEdgeStateMeshCoordinator()
	for _, node := range []struct{ id, reg string }{
		{"edge-us-east-1", "us-east"},
		{"edge-eu-west-1", "eu-west"},
		{"edge-ap-south-1", "ap-south"},
	} {
		if _, err := coord.EnsureReplica("mesh_prod", node.id, node.reg); err != nil {
			t.Fatalf("EnsureReplica(%s): %v", node.id, err)
		}
	}

	// Isolate ap-south-1 while concurrent writes hit all 3 edge replicas.
	if _, err := coord.SetPartitioned("mesh_prod", "edge-ap-south-1", true); err != nil {
		t.Fatalf("SetPartitioned: %v", err)
	}

	_, _ = coord.ApplyMutation(EdgeMeshMutation{MeshID: "mesh_prod", ReplicaID: "edge-us-east-1", Kind: "set_register", Key: "waf.mode", Value: "strict"})
	_, _ = coord.ApplyMutation(EdgeMeshMutation{MeshID: "mesh_prod", ReplicaID: "edge-eu-west-1", Kind: "add_set", Key: "banned_ips", Value: "198.51.100.77"})
	_, _ = coord.ApplyMutation(EdgeMeshMutation{MeshID: "mesh_prod", ReplicaID: "edge-ap-south-1", Kind: "add_set", Key: "banned_ips", Value: "203.0.113.99"})
	_, _ = coord.ApplyMutation(EdgeMeshMutation{MeshID: "mesh_prod", ReplicaID: "edge-ap-south-1", Kind: "inc_counter", Key: "edge_sessions", Delta: 7})

	partial, err := coord.SyncAntiEntropy("mesh_prod")
	if err != nil {
		t.Fatalf("SyncAntiEntropy partial: %v", err)
	}
	if partial.Converged || !partial.ConnectedSynced || partial.PartitionedCount != 1 {
		t.Fatalf("expected connected replicas synced while partitioned replica diverges: %+v", partial)
	}

	// Heal partition and run anti-entropy; all 3 replicas must converge to identical SHA-256 Merkle digests!
	_, _ = coord.SetPartitioned("mesh_prod", "edge-ap-south-1", false)
	healed, err := coord.SyncAntiEntropy("mesh_prod")
	if err != nil {
		t.Fatalf("SyncAntiEntropy healed: %v", err)
	}
	if !healed.Converged || healed.UniqueDigests != 1 || healed.ConsensusDigest == "" {
		t.Fatalf("expected full 3-way Merkle convergence after partition heal, got %+v", healed)
	}
	for _, rep := range healed.Replicas {
		if rep.Registers["waf.mode"] != "strict" {
			t.Fatalf("replica %s missing register waf.mode: %+v", rep.ReplicaID, rep.Registers)
		}
		if !slices.Contains(rep.Sets["banned_ips"], "198.51.100.77") || !slices.Contains(rep.Sets["banned_ips"], "203.0.113.99") {
			t.Fatalf("replica %s missing converged ORSet banned_ips: %+v", rep.ReplicaID, rep.Sets)
		}
		if rep.Counters["edge_sessions"] != 7 {
			t.Fatalf("replica %s missing counter edge_sessions=7: %+v", rep.ReplicaID, rep.Counters)
		}
	}
}
