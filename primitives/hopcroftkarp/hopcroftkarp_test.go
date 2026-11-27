package hopcroftkarp

import "testing"

func TestHopcroftKarpDMBlockTriangularAndHallDeficiency(t *testing.T) {
	// 1. Scrambled 8x8 sparse DAE structural matrix with 3 coupled fine square Hall blocks (2, 3, 3)
	res1, err := Solve(BuildSparseDAEBlockTriangularBenchmark())
	if err != nil {
		t.Fatalf("Solve sparse DAE benchmark failed: %v", err)
	}
	if res1.Cardinality != 8 || !res1.HallMarriageSatisfiedForLeft || res1.KonigCoverSize != 8 {
		t.Fatalf("expected full rank 8 matching & Konig cover 8, got %+v", res1)
	}
	if !res1.ValidDisjointMatchingVerified || !res1.StrictlyIncreasingPhaseLengthsVerified ||
		!res1.KonigStrongDualityVerified || !res1.HallDeficiencyCertificateVerified || !res1.DMBlockUpperTriangularVerified {
		t.Fatalf("expected all formal certificates true on DAE benchmark: %+v", res1)
	}
	if len(res1.DulmageMendelsohn.FineSquareBlocks) != 3 {
		t.Fatalf("expected 3 fine Dulmage-Mendelsohn square blocks, got %d (%+v)", len(res1.DulmageMendelsohn.FineSquareBlocks), res1.DulmageMendelsohn.FineSquareBlocks)
	}
	dims := []int{
		res1.DulmageMendelsohn.FineSquareBlocks[0].Dimension,
		res1.DulmageMendelsohn.FineSquareBlocks[1].Dimension,
		res1.DulmageMendelsohn.FineSquareBlocks[2].Dimension,
	}
	if dims[0] != 2 || dims[1] != 3 || dims[2] != 3 {
		t.Fatalf("expected fine block dimensions [2, 3, 3] in upper-triangular topological order, got %v", dims)
	}

	// 2. Simultaneous Underdetermined + Well-Determined + Overdetermined Hall-deficient system
	res2, err := Solve(BuildOverconstrainedHallDeficiencyBenchmark())
	if err != nil {
		t.Fatalf("Solve Hall deficiency benchmark failed: %v", err)
	}
	if res2.Cardinality != 6 || res2.HallMarriageSatisfiedForLeft || res2.HallDeficiency != 1 {
		t.Fatalf("expected cardinality 6 and Hall deficiency 1, got card=%d def=%d", res2.Cardinality, res2.HallDeficiency)
	}
	if len(res2.DulmageMendelsohn.UnderdeterminedLeft) != 1 || len(res2.DulmageMendelsohn.UnderdeterminedRight) != 2 {
		t.Fatalf("expected 1x2 underdetermined block, got %dx%d", len(res2.DulmageMendelsohn.UnderdeterminedLeft), len(res2.DulmageMendelsohn.UnderdeterminedRight))
	}
	if len(res2.DulmageMendelsohn.WellDeterminedLeft) != 3 || len(res2.DulmageMendelsohn.OverdeterminedLeft) != 3 || len(res2.DulmageMendelsohn.OverdeterminedRight) != 2 {
		t.Fatalf("unexpected DM coarse partition sizes: %+v", res2.DulmageMendelsohn)
	}
	if !res2.ValidDisjointMatchingVerified || !res2.StrictlyIncreasingPhaseLengthsVerified ||
		!res2.KonigStrongDualityVerified || !res2.HallDeficiencyCertificateVerified || !res2.DMBlockUpperTriangularVerified {
		t.Fatalf("expected all formal certificates true on Hall deficiency benchmark: %+v", res2)
	}
	if len(res2.MinEdgeCover) != res2.LeftSize+res2.RightSize-res2.Cardinality {
		t.Fatalf("Gallai identity violated: |edgeCover|=%d want %d", len(res2.MinEdgeCover), res2.LeftSize+res2.RightSize-res2.Cardinality)
	}

	// 3. Multi-phase Hopcroft-Karp augmentation path length strict monotonicity (paths of length 1, 3, 5)
	chainEdges := []BipartiteEdge{
		// Phase 1 takes (0,0), (1,1) of length 1; then (2,0)-(0,0)-(0,1)-(1,1)-(1,2) has length 5!
		{U: 0, V: 0}, {U: 0, V: 1},
		{U: 1, V: 1}, {U: 1, V: 2},
		{U: 2, V: 0},
	}
	res3, err := Solve(MatchingRequest{LeftSize: 3, RightSize: 3, Edges: chainEdges})
	if err != nil {
		t.Fatalf("Solve multi-phase test failed: %v", err)
	}
	if res3.Cardinality != 3 || res3.PhaseCount < 2 || !res3.StrictlyIncreasingPhaseLengthsVerified {
		t.Fatalf("expected cardinality 3 in >=2 strictly increasing phases, got %+v", res3)
	}
}
