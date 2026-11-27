package edmondskarp

import (
	"math"
	"testing"
)

func TestCertifyEdmondsKarpMaxFlowAndMinCut(t *testing.T) {
	optRep, err := CertifyEdmondsKarpMaxFlow(PresetEdmondsKarpSpec("certified_maxflow_mincut_fabric_optimal", "fabric-opt"))
	if err != nil {
		t.Fatalf("CertifyEdmondsKarpMaxFlow optimal failed: %v", err)
	}
	if optRep.Verdict != "CERTIFIED_MAXFLOW_MINCUT_DUAL_OPTIMAL" || !optRep.GatePassable {
		t.Fatalf("expected CERTIFIED_MAXFLOW_MINCUT_DUAL_OPTIMAL, got %+v", optRep)
	}
	if !optRep.MaxFlowMinCutZeroGapVerified || !optRep.DinicAgreementVerified || !optRep.FlowConservationVerified {
		t.Fatalf("expected strong duality and Dinic agreement, got %+v", optRep)
	}
	if math.Abs(optRep.MaxFlowGbps-72.0) > 1e-6 || math.Abs(optRep.MinCutCapacityGbps-72.0) > 1e-6 {
		t.Fatalf("expected maxflow=mincut=72.0 Gbps, got %.4f / %.4f", optRep.MaxFlowGbps, optRep.MinCutCapacityGbps)
	}

	warnRep, err := CertifyEdmondsKarpMaxFlow(PresetEdmondsKarpSpec("tight_mincut_n1_bottleneck_warn", "fabric-warn"))
	if err != nil {
		t.Fatalf("CertifyEdmondsKarpMaxFlow warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_MINCUT_BOTTLENECK_NEAR_DEMAND" || !warnRep.GatePassable {
		t.Fatalf("expected WARN_MINCUT_BOTTLENECK_NEAR_DEMAND, got %+v", warnRep)
	}
	if math.Abs(warnRep.MaxFlowGbps-46.0) > 1e-6 || warnRep.WorstNMinus1FlowGbps >= warnRep.RequiredSLAGbps {
		t.Fatalf("expected maxflow=46.0 Gbps with N-1 drop below 42.0 Gbps, got %+v", warnRep)
	}

	brkRep, err := CertifyEdmondsKarpMaxFlow(PresetEdmondsKarpSpec("severed_backbone_mincut_deficit_breach", "fabric-breach"))
	if err != nil {
		t.Fatalf("CertifyEdmondsKarpMaxFlow breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_MINCUT_CAPACITY_DEFICIT" || brkRep.GatePassable {
		t.Fatalf("expected VIOLATED_MINCUT_CAPACITY_DEFICIT, got %+v", brkRep)
	}
	if math.Abs(brkRep.MinCutCapacityGbps-31.0) > 1e-6 || len(brkRep.MinCutEdges) == 0 {
		t.Fatalf("expected exact min-cut capacity 31.0 Gbps, got %.4f (%v)", brkRep.MinCutCapacityGbps, brkRep.MinCutEdges)
	}
}
