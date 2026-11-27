package gentzen

import (
	"errors"
	"testing"
)

func TestCubicalDeMorganIntervalAndHomotopySuite(t *testing.T) {
	rep, err := VerifyCubicalHomotopySuite(7)
	if err != nil {
		t.Fatalf("VerifyCubicalHomotopySuite failed: %v", err)
	}
	if !rep.DeMorganAlgebraDualityVerified {
		t.Fatal("expected De Morgan duality laws verified")
	}
	if !rep.DeMorganNonBooleanVerified {
		t.Fatal("expected De Morgan non-Boolean separation (i /\\ (1-i) != 0) verified")
	}
	if !rep.FunExtTypecheckedAndCanonicVerified || rep.FunExtEvaluatedValue != 7 {
		t.Fatalf("expected computational funext canonicity = 7, got %+v", rep)
	}
	if !rep.StrictInvolutiveSymmetryVerified {
		t.Fatal("expected judgmental sym(sym(p)) === p verified")
	}
	if !rep.SingletonContractibilityVerified {
		t.Fatal("expected 1-line De Morgan connection singleton contractibility verified")
	}
	if !rep.KanCompPathBoundariesVerified {
		t.Fatal("expected Kan compPath boundary verification")
	}
	if !rep.GirardParadoxBlocked {
		t.Fatal("expected Girard U0 : U0 paradox blocked")
	}
}

func TestCubicalBoundaryViolationFailClosedAndPiTransport(t *testing.T) {
	ctx := NewCubicalContext()
	// 1. Constant path <_> 0 must NOT check against Path Nat 0 1
	badPath := CubicalRefl(CubicalZero())
	err := CubicalCheck(ctx, badPath, CubicalPath(CubicalNat(), CubicalZero(), CubicalNatLit(1)))
	if !errors.Is(err, ErrCubicalBoundaryMismatch) {
		t.Fatalf("expected ErrCubicalBoundaryMismatch on mismatched path endpoints, got %v", err)
	}

	// 2. Degenerate transp (\i. Nat -> Nat) 1 (\n. succ n) applied to 4 reduces canonically to 5
	inc := CubicalLam("n", CubicalNat(), CubicalSucc(CubicalVar("n")))
	tr := CubicalTransp("i", CubicalArrow(CubicalNat(), CubicalNat()), IntervalOne(), inc)
	applied := CubicalNormalize(ctx, CubicalApp(tr, CubicalNatLit(4)))
	val, ok := decodeCubicalNat(applied)
	if !ok || val != 5 {
		t.Fatalf("expected degenerate transp reduction to 5, got ok=%v term=%+v", ok, applied)
	}
}

func BenchmarkCubicalPathAndKanKernel(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifyCubicalHomotopySuite(5)
		if err != nil || !rep.SingletonContractibilityVerified || !rep.StrictInvolutiveSymmetryVerified {
			b.Fatalf("cubical benchmark failed: %v", err)
		}
	}
}
