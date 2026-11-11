package smt

import "testing"

func TestNelsonOppenEUFUnsatAndProofExplanation(t *testing.T) {
	res, err := Solve(BuildNelsonOppenF3F5EUFUnsatBenchmark())
	if err != nil {
		t.Fatalf("Solve EUF benchmark: %v", err)
	}
	if res.Satisfiable || res.TheoryLemmasLearned == 0 || !res.CertificateVerified {
		t.Fatalf("expected UNSAT with verified T-lemma on f^3(a)=a & f^5(a)=a & f(a)!=a, got %+v", res)
	}
}

func TestJobShopDisjunctiveIDLSatAndTightDeadlineUnsat(t *testing.T) {
	satRes, err := Solve(BuildJobShopDisjunctiveIDLSatBenchmark())
	if err != nil {
		t.Fatalf("Solve IDL SAT benchmark: %v", err)
	}
	if !satRes.Satisfiable || !satRes.CertificateVerified {
		t.Fatalf("expected SAT with verified integer schedule, got %+v", satRes)
	}
	tA, tB, tC := satRes.IntModel["tA"], satRes.IntModel["tB"], satRes.IntModel["tC"]
	if tA < 0 || tB < 0 || tC < 0 || tA+3 > 9 || tB+2 > 9 || tC+4 > 9 {
		t.Fatalf("schedule violates window [0,9]: tA=%d tB=%d tC=%d", tA, tB, tC)
	}

	// Tighten total horizon from 9 to 8 (sum of durations 3+2+4 = 9 > 8 => provably UNSAT!)
	unsatReq := BuildJobShopDisjunctiveIDLSatBenchmark()
	unsatReq.IDLAtoms[3].Bound = 5 // tA <= 5 (end <= 8)
	unsatReq.IDLAtoms[4].Bound = 6 // tB <= 6 (end <= 8)
	unsatReq.IDLAtoms[5].Bound = 4 // tC <= 4 (end <= 8)
	unsatRes, err := Solve(unsatReq)
	if err != nil {
		t.Fatalf("Solve tight IDL UNSAT: %v", err)
	}
	if unsatRes.Satisfiable || unsatRes.TheoryLemmasLearned == 0 || !unsatRes.CertificateVerified {
		t.Fatalf("expected UNSAT with negative-cycle T-lemmas on horizon 8 < 9, got %+v", unsatRes)
	}
}
