package cdcl

import "testing"

func TestSolveCNFSatAndUnsatWith1UIP(t *testing.T) {
	// 1. Satisfiable 4-variable CNF requiring unit propagation and conflict learning
	satRes, err := SolveCNF(SATRequest{
		NumVars: 4,
		Clauses: [][]int{
			{1, 2},
			{-1, 3},
			{-1, -3, 4},
			{-2, 3},
			{-3, -4},
			{2, 4},
		},
	})
	if err != nil {
		t.Fatalf("SolveCNF SAT failed: %v", err)
	}
	if !satRes.Satisfiable || !satRes.CertificateVerified {
		t.Fatalf("expected SAT with verified certificate, got %+v", satRes)
	}

	// 2. Unsatisfiable Pigeonhole Principle PHP(3, 2) — 3 pigeons into 2 holes (6 vars)
	// x_{i,j} = 2*(i-1) + j for pigeon i in {1,2,3}, hole j in {1,2}
	unsatRes, err := SolveCNF(SATRequest{
		NumVars: 6,
		Clauses: [][]int{
			// Each pigeon in at least one hole
			{1, 2},
			{3, 4},
			{5, 6},
			// No two pigeons in hole 1
			{-1, -3},
			{-1, -5},
			{-3, -5},
			// No two pigeons in hole 2
			{-2, -4},
			{-2, -6},
			{-4, -6},
		},
	})
	if err != nil {
		t.Fatalf("SolveCNF UNSAT PHP(3,2) failed: %v", err)
	}
	if unsatRes.Satisfiable || !unsatRes.CertificateVerified || unsatRes.Conflicts == 0 {
		t.Fatalf("expected UNSAT PHP(3,2) with conflict clause learning, got %+v", unsatRes)
	}
}
