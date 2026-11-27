package graph

import (
	"math"
	"testing"
)

func TestComputeGraphMinCutKargerStein(t *testing.T) {
	// 8-vertex barbell of two 4-cliques (weight 8.0) bridged by cut capacity 2.5
	capMat := make([][]float64, 8)
	for i := range capMat {
		capMat[i] = make([]float64, 8)
	}
	for u := 0; u < 4; u++ {
		for v := u + 1; v < 4; v++ {
			capMat[u][v], capMat[v][u] = 8.0, 8.0
		}
	}
	for u := 4; u < 8; u++ {
		for v := u + 1; v < 8; v++ {
			capMat[u][v], capMat[v][u] = 8.0, 8.0
		}
	}
	capMat[1][4], capMat[4][1] = 1.5, 1.5
	capMat[3][6], capMat[6][3] = 1.0, 1.0

	rep, err := ComputeGraphMinCutKargerStein(capMat, 10, 20261110)
	if err != nil {
		t.Fatalf("ComputeGraphMinCutKargerStein failed: %v", err)
	}
	if math.Abs(rep.MinCutWeight-2.5) > 1e-9 || !rep.PartitionValidVerified || !rep.CutCapacityExactVerified || !rep.StoerWagnerMatchVerified {
		t.Fatalf("unexpected Karger-Stein graph report: %+v", rep)
	}
}
