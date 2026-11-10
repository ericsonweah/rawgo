package shapley

import (
	"math"
	"testing"
)

func TestShapleyValueConvexGameCoreAndBanzhafVotingPower(t *testing.T) {
	// 3-player glove/synergy convex game:
	// v({}) = 0, v({0})=10, v({1})=20, v({0,1})=40, v({2})=30, v({0,2})=50, v({1,2})=60, v({0,1,2})=100
	players := []string{"channel-search", "channel-social", "channel-email"}
	v := []float64{
		0,   // 000: {}
		10,  // 001: {0}
		20,  // 010: {1}
		40,  // 011: {0,1}
		30,  // 100: {2}
		50,  // 101: {0,2}
		60,  // 110: {1,2}
		100, // 111: {0,1,2}
	}

	res, err := ComputeShapleyValues(players, v)
	if err != nil {
		t.Fatalf("ComputeShapleyValues failed: %v", err)
	}
	if res.EfficiencyError > 1e-12 {
		t.Fatalf("Shapley efficiency axiom violated: %e", res.EfficiencyError)
	}
	if !res.IsConvex || !res.ShapleyInCore {
		t.Fatalf("expected convex game with Shapley value in Core, got convex=%v inCore=%v excess=%f",
			res.IsConvex, res.ShapleyInCore, res.MaxCoalitionExcess)
	}

	// Classic weighted voting game [4: 3, 2, 1] -> Voter 0 (weight 3) has veto power; Voter 1 & 2 are symmetric!
	vp, err := ComputeWeightedVotingPower([]string{"v0", "v1", "v2"}, []float64{3, 2, 1}, 4)
	if err != nil {
		t.Fatalf("ComputeWeightedVotingPower failed: %v", err)
	}
	// Despite weights 2 vs 1, v1 and v2 have identical swing counts (1 each) and identical Banzhaf (1/5) & Shapley-Shubik (1/6)!
	if math.Abs(vp.NormalizedBanzhaf[1]-vp.NormalizedBanzhaf[2]) > 1e-12 {
		t.Fatalf("expected equal Banzhaf power for v1 and v2 in [4: 3,2,1], got %v", vp.NormalizedBanzhaf)
	}
	if math.Abs(vp.ShapleyShubik[0]-4.0/6.0) > 1e-12 {
		t.Fatalf("expected Shapley-Shubik[0] == 4/6, got %.6f", vp.ShapleyShubik[0])
	}
}
