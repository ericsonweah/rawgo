package pqc

import "testing"

func TestLatticeLLLBasisAuditInPQC(t *testing.T) {
	basis := [][]int64{
		{1, 1, 1},
		{-1, 0, 2},
		{3, 5, 6},
	}
	rep := AuditLatticeBasisLLL(basis, 0.75)
	if !rep.LovaszSatisfied || rep.ReducedDefect >= rep.InitialDefect {
		t.Fatalf("expected LLL basis audit improvement, got %+v", rep)
	}
	if rep.ShortestNorm > 2.0 {
		t.Fatalf("expected shortest norm <= 2.0, got %.4f", rep.ShortestNorm)
	}
}
