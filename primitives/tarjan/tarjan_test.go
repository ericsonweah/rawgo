package tarjan

import "testing"

func TestTarjanSCCBiconnectivityAnd2SAT(t *testing.T) {
	req := BuildTarjanConnectivityBenchmark()
	res, err := Analyze(req)
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if res.SCCCount != 3 {
		t.Fatalf("expected 3 SCCs, got %d (%v)", res.SCCCount, res.SCCs)
	}
	if !res.GabowSCCEquivalenceVerified || !res.CondensationDAGVerified {
		t.Fatalf("expected Gabow SCC & condensation DAG verification, got %+v", res)
	}
	if !res.ArticulationDeletionVerified || !res.BridgeDeletionVerified {
		t.Fatalf("expected articulation & bridge deletion cross-verification, got %+v", res)
	}
	if len(res.ArticulationPoints) != 4 || len(res.Bridges) != 3 {
		t.Fatalf("expected 4 articulation points and 3 bridges, got arts=%v bridges=%v", res.ArticulationPoints, res.Bridges)
	}
	if res.TwoSAT == nil || !res.TwoSAT.Satisfiable || !res.TwoSAT.ClausesVerified {
		t.Fatalf("expected satisfiable verified 2-SAT, got %+v", res.TwoSAT)
	}
	if !res.TwoSAT.Assignment[0] || !res.TwoSAT.Assignment[2] || res.TwoSAT.Assignment[3] {
		t.Fatalf("unexpected forced assignment (x1=T, x3=T, x4=F): %v", res.TwoSAT.Assignment)
	}
}

func TestUnsatisfiable2SATAndParallelMultiEdges(t *testing.T) {
	unsat, err := Solve2SAT(2, []Clause2SAT{
		{LitA: 1, LitB: 1},
		{LitA: -1, LitB: 2},
		{LitA: -2, LitB: -1},
	})
	if err != nil {
		t.Fatalf("Solve2SAT failed: %v", err)
	}
	if unsat.Satisfiable || !unsat.UnsatWitnessVerified || unsat.ConflictVariable < 0 {
		t.Fatalf("expected UNSAT with mutual implication witness verified, got %+v", unsat)
	}

	res, err := Analyze(AnalyzeRequest{
		NumVertices: 3,
		UndirectedEdges: []UndirectedEdge{
			{U: 0, V: 1},
			{U: 1, V: 2},
			{U: 1, V: 2},
		},
	})
	if err != nil {
		t.Fatalf("Analyze multigraph failed: %v", err)
	}
	if len(res.Bridges) != 1 || res.Bridges[0] != (UndirectedEdge{U: 0, V: 1}) {
		t.Fatalf("expected only {0,1} to be a bridge under parallel edge {1,2}, got %v", res.Bridges)
	}
	if !res.ArticulationDeletionVerified || !res.BridgeDeletionVerified {
		t.Fatalf("deletion verifiers failed on multigraph: %+v", res)
	}
}
