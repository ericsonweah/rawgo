package gentzen

import (
	"errors"
	"testing"
)

func TestUnivalenceGlueAndHigherInductiveCircleSuite(t *testing.T) {
	rep, err := VerifyUnivalenceAndS1Suite()
	if err != nil {
		t.Fatalf("VerifyUnivalenceAndS1Suite failed: %v", err)
	}
	if !rep.AllChecksPassed {
		t.Fatalf("expected all v0.4.0 univalence and S^1 checks to pass, got %+v", rep)
	}
	if !rep.BoolNotEquivVerified || !rep.GlueBoundaryReductionsVerified || !rep.UANotDefEqReflVerified {
		t.Fatalf("expected BoolNotEquiv, Glue boundaries, and ua(not) != refl(Bool), got %+v", rep)
	}
	if rep.UnivalentTransportBoolTrueResult != false || !rep.UnivalentDoubleNotRoundtripResult {
		t.Fatalf("unexpected Bool univalent transport results: %+v", rep)
	}
	if !rep.SigmaSwapEquivVerified || !rep.SigmaSwapTransportedFirstBool || rep.SigmaSwapTransportedSecondNat != 5 {
		t.Fatalf("unexpected SigmaSwapEquiv transport results: %+v", rep)
	}
	if !rep.UnivalentSymmetryTransportVerified || !rep.StructureIdentitySIPVerified {
		t.Fatalf("expected sym(ua) and SIP transport verified, got %+v", rep)
	}
	if rep.WindingRefl != 0 || rep.WindingLoop != 1 || rep.WindingSymLoop != -1 ||
		rep.WindingLoop2 != 2 || rep.WindingLoop3 != 3 || rep.WindingLoopCancelSym != 0 {
		t.Fatalf("unexpected S^1 winding numbers: %+v", rep)
	}
}

func TestFailClosedBogusEquivalenceAndDependentS1Elim(t *testing.T) {
	ctx := NewCubicalContext()

	// 1. Constant map (\_:Bool. true) is NOT an equivalence Bool ≃ Bool and MUST fail closed!
	constTrue := CubicalLam("_", CubicalBool(), CubicalTrue())
	bogusRefl := CubicalLam("b", CubicalBool(), CubicalRefl(CubicalVar("b")))
	bogusEquiv := CubicalEquiv{
		Dom:     CubicalBool(),
		Cod:     CubicalBool(),
		Forward: constTrue,
		Inverse: constTrue,
		Section: bogusRefl,
		Retract: bogusRefl,
	}
	if err := VerifyCubicalEquivalence(ctx, bogusEquiv, []CubicalTerm{CubicalTrue(), CubicalFalse()}, nil); !errors.Is(err, ErrCubicalBoundaryMismatch) {
		t.Fatalf("expected ErrCubicalBoundaryMismatch on non-bijective constant map, got %v", err)
	}
	bogusUA := CubicalUA(CubicalBool(), CubicalBool(), bogusEquiv)
	if err := CubicalCheck(ctx, bogusUA, CubicalPath(CubicalUniverse(0), CubicalBool(), CubicalBool())); !errors.Is(err, ErrCubicalBoundaryMismatch) {
		t.Fatalf("expected CubicalCheck to reject ua(bogusEquiv) with ErrCubicalBoundaryMismatch, got %v", err)
	}

	// 2. Dependent S1Elim: prove Pi (z : S1). Path U_0 (Helix z) (Helix z)
	helix := CubicalHelixTerm()
	depMotive := CubicalLam("z", CubicalS1Type(),
		CubicalPath(CubicalUniverse(0), CubicalApp(helix, CubicalVar("z")), CubicalApp(helix, CubicalVar("z"))),
	)
	depLoop := CubicalPathLam("i", CubicalRefl(CubicalApp(helix, CubicalS1Loop(IntervalVar("i")))))
	depSection := CubicalLam("z", CubicalS1Type(),
		CubicalS1Elim(depMotive, CubicalRefl(CubicalInt()), depLoop, CubicalVar("z")),
	)
	wantDepTy := CubicalPi("z", CubicalS1Type(),
		CubicalPath(CubicalUniverse(0), CubicalApp(helix, CubicalVar("z")), CubicalApp(helix, CubicalVar("z"))),
	)
	if err := CubicalCheck(ctx, depSection, wantDepTy); err != nil {
		t.Fatalf("dependent S1Elim check failed: %v", err)
	}

	// 3. Type-valued predicate transport Bool -> U_0 across ua(BoolNotEquiv):
	//    P(true) = Nat, P(false) = Bool  ==>  transported Q(false) == Nat, Q(true) == Bool!
	typePred := CubicalLam("b", CubicalBool(),
		CubicalBoolElim(
			CubicalLam("_", CubicalBool(), CubicalUniverse(0)),
			CubicalNat(),
			CubicalBool(),
			CubicalVar("b"),
		),
	)
	trTypePred, err := TransportPredicateAlongUA(ctx, CubicalBool(), CubicalBool(), BoolNotEquiv(), typePred)
	if err != nil {
		t.Fatalf("TransportPredicateAlongUA on Bool -> U_0 failed: %v", err)
	}
	if !CubicalDefEq(ctx, CubicalApp(trTypePred, CubicalFalse()), CubicalNat()) ||
		!CubicalDefEq(ctx, CubicalApp(trTypePred, CubicalTrue()), CubicalBool()) {
		t.Fatalf("unexpected transported type family values on Bool -> U_0")
	}

	// 4. Negative composite winding number: sym(loop) . sym(loop) |-> -2 (negSucc 1)
	loop := CubicalS1LoopPath()
	symLoop := CubicalSym(loop)
	neg2Loop := CubicalCompPath(CubicalS1Type(), CubicalS1Base(), CubicalS1Base(), CubicalS1Base(), symLoop, symLoop)
	wNeg2, termNeg2, err := WindingNumberS1(neg2Loop)
	if err != nil {
		t.Fatalf("WindingNumberS1(sym(loop).sym(loop)) failed: %v", err)
	}
	if wNeg2 != -2 || !CubicalDefEq(ctx, termNeg2, CubicalIntLit(-2)) {
		t.Fatalf("expected winding -2 (negSucc 1), got %d (%+v)", wNeg2, termNeg2)
	}
}

func BenchmarkUnivalenceGlueAndS1Winding(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifyUnivalenceAndS1Suite()
		if err != nil || !rep.AllChecksPassed {
			b.Fatalf("univalence & S^1 benchmark failed: err=%v rep=%+v", err, rep)
		}
	}
}
