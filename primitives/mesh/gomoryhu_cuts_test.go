package mesh

import "testing"

func TestComputeMeshAllPairsGomoryHuCuts(t *testing.T) {
	rep, err := ComputeMeshAllPairsGomoryHuCuts([][]int64{
		{0, 10, 8, 0, 0, 0},
		{10, 0, 5, 4, 0, 0},
		{8, 5, 0, 0, 7, 0},
		{0, 4, 0, 0, 6, 9},
		{0, 0, 7, 6, 0, 11},
		{0, 0, 0, 9, 11, 0},
	})
	if err != nil {
		t.Fatalf("ComputeMeshAllPairsGomoryHuCuts failed: %v", err)
	}
	if !rep.AllPairsCutExactMatchVerified || !rep.UltrametricInequalityVerified || rep.GlobalMinCutBandwidth != 11 {
		t.Fatalf("unexpected mesh Gomory-Hu report: %+v", rep)
	}
}
