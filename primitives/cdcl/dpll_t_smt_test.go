package cdcl

import "testing"

func TestSolveDPLLTSMTCompanion(t *testing.T) {
	res, err := SolveDPLLTSMT(DPLLTRequest{
		NumVars: 3,
		Clauses: [][]int{
			{1}, {2}, {3},
		},
		Atoms: []DifferenceAtom{
			{Var: 1, X: "x", Y: "y", Bound: -2}, // x - y <= -2
			{Var: 2, X: "y", Y: "z", Bound: -2}, // y - z <= -2
			{Var: 3, X: "z", Y: "x", Bound: 3},  // z - x <= 3  (sum = -1 < 0 => UNSAT!)
		},
	})
	if err != nil {
		t.Fatalf("SolveDPLLTSMT: %v", err)
	}
	if res.Satisfiable || res.TheoryLemmasLearned == 0 || !res.CertificateVerified {
		t.Fatalf("expected UNSAT via Bellman-Ford negative cycle lemma, got %+v", res)
	}
}
