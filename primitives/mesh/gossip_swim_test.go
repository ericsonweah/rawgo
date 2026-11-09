package mesh

import "testing"

func TestMeshGossipMonitorPhiAccrualInMesh(t *testing.T) {
	mon := NewMeshGossipMonitor(4.0, 8.0)
	for i := int64(0); i <= 6; i++ {
		mon.RecordPeerHeartbeat("mesh-node-2", i*100, 1)
	}
	alive := mon.EvaluatePeer("mesh-node-2", 650)
	if alive.Status != "ALIVE" {
		t.Fatalf("expected ALIVE at 650ms, got %+v", alive)
	}
	dead := mon.EvaluatePeer("mesh-node-2", 1400)
	if dead.Status != "DEAD" || dead.Phi < 8.0 {
		t.Fatalf("expected DEAD at 1400ms, got %+v", dead)
	}
	d1 := mon.SetMetadata("region", "us-east")
	if len(d1) != 64 {
		t.Fatalf("expected 64-hex SHA-256 digest, got %q", d1)
	}
}
