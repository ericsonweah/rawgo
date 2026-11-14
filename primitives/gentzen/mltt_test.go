package gentzen

import (
	"errors"
	"testing"
)

func TestMLTTConstructiveDependentKernelAndBenchmarks(t *testing.T) {
	rep, err := VerifyMLTTConstructiveBenchmark()
	if err != nil {
		t.Fatalf("VerifyMLTTConstructiveBenchmark failed: %v (report=%+v)", err, rep)
	}
	if rep.ExtractedSigmaWitnessNormalized != "<3, refl(5)>" {
		t.Fatalf("expected normalized constructive Sigma witness <3, refl(5)>, got %q", rep.ExtractedSigmaWitnessNormalized)
	}
}

func TestMLTTBetaEtaConversionCoproductsAndAbsurdity(t *testing.T) {
	// 1. Function eta-conversion: Pi(f : Nat -> Nat). Id(Nat -> Nat, \x. f x, f)
	fnTy := MLTTArrow(MLTTNat(), MLTTNat())
	etaFnGoal := MLTTPi("f", fnTy,
		MLTTId(fnTy, MLTTLam("x", MLTTApp(MLTTVar("f"), MLTTVar("x"))), MLTTVar("f")),
	)
	etaFnProof := MLTTLam("f", MLTTRefl(MLTTVar("f")))
	if j, err := CheckMLTTTheorem(etaFnProof, etaFnGoal); err != nil || !j.Valid {
		t.Fatalf("expected function eta-conversion to hold definitionally, got err=%v", err)
	}

	// 2. Surjective pairing Sigma eta-conversion: Pi(p : Sigma(n:Nat). Id(Nat, n, n)). Id(..., <fst p, snd p>, p)
	sigTy := MLTTSigma("n", MLTTNat(), MLTTId(MLTTNat(), MLTTVar("n"), MLTTVar("n")))
	etaSigGoal := MLTTPi("p", sigTy,
		MLTTId(sigTy, MLTTPair(MLTTFst(MLTTVar("p")), MLTTSnd(MLTTVar("p"))), MLTTVar("p")),
	)
	etaSigProof := MLTTLam("p", MLTTRefl(MLTTVar("p")))
	if j, err := CheckMLTTTheorem(etaSigProof, etaSigGoal); err != nil || !j.Valid {
		t.Fatalf("expected Sigma surjective pairing eta-conversion to hold definitionally, got err=%v", err)
	}

	// 3. Constructive Disjunction Commutativity: Pi(A:U0). Pi(B:U0). (A + B) -> (B + A)
	commSumGoal := MLTTPi("A", MLTTUniverse(0),
		MLTTPi("B", MLTTUniverse(0),
			MLTTArrow(
				MLTTSum(MLTTVar("A"), MLTTVar("B")),
				MLTTSum(MLTTVar("B"), MLTTVar("A")),
			),
		),
	)
	commSumProof := MLTTLam("A", MLTTLam("B", MLTTLam("s",
		MLTTCase(
			MLTTVar("s"),
			"_", MLTTSum(MLTTVar("B"), MLTTVar("A")),
			"a", MLTTInr(MLTTVar("a")),
			"b", MLTTInl(MLTTVar("b")),
		),
	)))
	if j, err := CheckMLTTTheorem(commSumProof, commSumGoal); err != nil || !j.Valid {
		t.Fatalf("expected coproduct commutativity proof to check, got err=%v", err)
	}

	// 4. Intuitionistic Disjunctive Syllogism: Pi(A:U0). Pi(B:U0). (A + B) -> (A -> Bot) -> B
	dsGoal := MLTTPi("A", MLTTUniverse(0),
		MLTTPi("B", MLTTUniverse(0),
			MLTTArrow(
				MLTTSum(MLTTVar("A"), MLTTVar("B")),
				MLTTArrow(
					MLTTArrow(MLTTVar("A"), MLTTEmpty()),
					MLTTVar("B"),
				),
			),
		),
	)
	dsProof := MLTTLam("A", MLTTLam("B", MLTTLam("s", MLTTLam("notA",
		MLTTCase(
			MLTTVar("s"),
			"_", MLTTVar("B"),
			"a", MLTTAbsurd(MLTTVar("B"), MLTTApp(MLTTVar("notA"), MLTTVar("a"))),
			"b", MLTTVar("b"),
		),
	))))
	if j, err := CheckMLTTTheorem(dsProof, dsGoal); err != nil || !j.Valid {
		t.Fatalf("expected intuitionistic disjunctive syllogism via Empty/Absurd to check, got err=%v", err)
	}

	// 5. Negative check: wrong witness <2, refl(5)> for Sigma(k:Nat). Id(Nat, add k 2, 5) MUST fail!
	addFn := BuildPeanoAddTerm()
	sigmaGoal := MLTTSigma("k", MLTTNat(),
		MLTTId(MLTTNat(), MLTTApps(addFn, MLTTVar("k"), MLTTNatLit(2)), MLTTNatLit(5)),
	)
	badWitness := MLTTPair(MLTTNatLit(2), MLTTRefl(MLTTNatLit(5)))
	if _, err := CheckMLTTTheorem(badWitness, sigmaGoal); !errors.Is(err, ErrMLTTTypeMismatch) {
		t.Fatalf("expected ErrMLTTTypeMismatch on forged witness <2, refl(5)>, got %v", err)
	}

	// 6. NbE definitional computation check: add(3, 4) == 7 in Nat
	eq, err := CheckMLTTDefinitionalEquality(
		MLTTApps(addFn, MLTTNatLit(3), MLTTNatLit(4)),
		MLTTNatLit(7),
		MLTTNat(),
	)
	if err != nil || !eq {
		t.Fatalf("expected add(3,4) == 7 definitionally, got eq=%v err=%v", eq, err)
	}
}

func BenchmarkMLTTConstructiveKernel(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, err := VerifyMLTTConstructiveBenchmark(); err != nil {
			b.Fatal(err)
		}
	}
}
