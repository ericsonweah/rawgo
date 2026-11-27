package seplogic

import "testing"

func TestVerifyWorkloadResourceSeparation(t *testing.T) {
	okRep, err := VerifyWorkloadResourceSeparation(WorkloadSeparationSpec{
		BundleName: "prod-colocated-bundle",
		Preset:     "disjoint_co_located_tenant_frames",
	})
	if err != nil {
		t.Fatalf("disjoint_co_located_tenant_frames failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_DISJOINT_HEAP_FRAME" || !okRep.GatePassed || !okRep.DisjointConjunctionValid || !okRep.FrameRulePreserved {
		t.Fatalf("expected CERTIFIED_DISJOINT_HEAP_FRAME, got %+v", okRep)
	}

	aliasRep, err := VerifyWorkloadResourceSeparation(WorkloadSeparationSpec{
		BundleName: "aliased-shm-socket-drill",
		Preset:     "aliased_shm_and_socket_double_claim",
	})
	if err != nil {
		t.Fatalf("aliased_shm_and_socket_double_claim failed: %v", err)
	}
	if aliasRep.Verdict != "BLOCKED_SPATIAL_ALIASING_COLLISION" || aliasRep.DisjointConjunctionValid || len(aliasRep.SpatialCollisions) < 2 {
		t.Fatalf("expected BLOCKED_SPATIAL_ALIASING_COLLISION with >=2 collisions, got %+v", aliasRep)
	}

	uafRep, err := VerifyWorkloadResourceSeparation(WorkloadSeparationSpec{
		BundleName: "dangling-nvme-drill",
		Preset:     "dangling_volume_handle_after_decommission",
	})
	if err != nil {
		t.Fatalf("dangling_volume_handle_after_decommission failed: %v", err)
	}
	if uafRep.Verdict != "BLOCKED_USE_AFTER_FREE_FRAME_VIOLATION" || uafRep.UseAfterFreeSafe || uafRep.GatePassed {
		t.Fatalf("expected BLOCKED_USE_AFTER_FREE_FRAME_VIOLATION, got %+v", uafRep)
	}
}
