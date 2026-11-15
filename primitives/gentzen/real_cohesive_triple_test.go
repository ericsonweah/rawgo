package gentzen

import (
	"errors"
	"sync"
	"testing"
)

func TestRealCohesiveAdjointTripleSuite(t *testing.T) {
	rep, err := VerifyRealCohesiveSuite()
	if err != nil {
		t.Fatalf("VerifyRealCohesiveSuite failed: %v", err)
	}
	if !rep.AllChecksPassed {
		t.Fatalf("expected all v0.6.0 Real-Cohesive HoTT checks to pass, got %+v", rep)
	}
	if !rep.FlatComonadVerified || !rep.SharpMonadAndFunctorVerified {
		t.Fatalf("expected Flat comonad and Sharp monad/functor laws verified, got %+v", rep)
	}
	if !rep.AdjunctionShapeFlatVerified || !rep.AdjunctionFlatSharpCrispVerified {
		t.Fatalf("expected both (Shape -| Flat) and crisp (Flat -| Sharp) adjunctions verified, got %+v", rep)
	}
	if !rep.ShapeBoolEquivVerified || !rep.ShapeBoolToFlatBoolTrueVal || rep.ShapeBoolToFlatBoolFalseVal {
		t.Fatalf("expected Shape(Bool) ≃ Bool with shape(true)->flat(true), shape(false)->flat(false), got %+v", rep)
	}
	if !rep.ShapeIntervalContractibleVerified || !rep.CohesiveContinuityConstancyVerified || !rep.ShapeS1LoopPathConnectedVerified {
		t.Fatalf("expected Real-Cohesion IntervalType contraction, continuity constancy, and Shape(S^1) loop connectedness, got %+v", rep)
	}
	if !rep.NaiveSharpCounitRejected || rep.NaiveSharpCounitError == "" ||
		!rep.NaiveFlatUnitRejected || rep.NaiveFlatUnitError == "" ||
		!rep.ShapeNonDiscreteElimRejected || rep.ShapeNonDiscreteElimError == "" {
		t.Fatalf("expected all modal/cohesive non-collapse rejections verified, got %+v", rep)
	}
	if rep.SharpUnivalenceResult != false || !rep.SharpUnivalenceCommutationVerified {
		t.Fatalf("expected crisp Sharp(ua(notEquiv)) transport true -> false, got %+v", rep)
	}
}

func TestSharpCrispDemotionLetSharpAndFailClosedBoundaries(t *testing.T) {
	dctx := NewDualModalContext()
	boolTy := CubicalBool()
	sharpBool := SharpType(boolTy)

	// 1. LetSharpCrisp succeeds on crisp u :: Sharp(Bool), computing not(true) = false,
	//    and fails closed with ErrSharpCohesiveElimForbidden on cohesive z : Sharp(Bool).
	crispUCtx := dctx.WithCrispDef("u_cr", sharpBool, SharpIntro(CubicalTrue()))
	letSharpOK := LetSharpCrisp("b", CubicalVar("u_cr"), boolTy, CubicalApp(CubicalNotTerm(), CubicalVar("b")))
	if err := ModalCheck(crispUCtx, letSharpOK, boolTy); err != nil {
		t.Fatalf("LetSharpCrisp on crisp Sharp(Bool) failed: %v", err)
	}
	if !ModalDefEq(crispUCtx, letSharpOK, CubicalFalse()) {
		t.Fatalf("expected LetSharpCrisp to evaluate to false, got %+v", ModalNormalize(crispUCtx, letSharpOK))
	}

	cohesiveLetSharp := CubicalLam("z_coh", sharpBool,
		LetSharpCrisp("b", CubicalVar("z_coh"), boolTy, CubicalVar("b")),
	)
	if err := ModalCheck(dctx, cohesiveLetSharp, CubicalArrow(sharpBool, boolTy)); !errors.Is(err, ErrSharpCohesiveElimForbidden) {
		t.Fatalf("expected ErrSharpCohesiveElimForbidden for cohesive LetSharpCrisp, got %v", err)
	}

	// 2. Shadowing safety: crisp u_cr :: Sharp(Bool) shadowed by cohesive \u_cr : Sharp(Bool). unsharp(u_cr) MUST fail closed!
	shadowedUnsharp := CubicalLam("u_cr", sharpBool, Unsharp(CubicalVar("u_cr")))
	if err := ModalCheck(crispUCtx, shadowedUnsharp, CubicalArrow(sharpBool, boolTy)); !errors.Is(err, ErrSharpCohesiveElimForbidden) {
		t.Fatalf("expected shadowed cohesive variable in Unsharp to fail with ErrSharpCohesiveElimForbidden, got %v", err)
	}

	// 3. Contingent variable inside SharpType formation MUST fail closed!
	badSharpType := CubicalLam("x", boolTy, SharpType(CubicalPath(boolTy, CubicalVar("x"), CubicalTrue())))
	if err := ModalCheck(dctx, badSharpType, CubicalArrow(boolTy, CubicalUniverse(0))); !errors.Is(err, ErrModalContingentVarInBox) {
		t.Fatalf("expected ErrModalContingentVarInBox inside SharpType formation, got %v", err)
	}

	// 4. Cleared contingent variable outside BoxIntro CANNOT be resurrected inside an inner SharpIntro!
	badBoxSharp := CubicalLam("x", boolTy, BoxIntro(SharpIntro(CubicalVar("x"))))
	if err := ModalCheck(dctx, badBoxSharp, CubicalArrow(boolTy, FlatType(sharpBool))); !errors.Is(err, ErrModalContingentVarInBox) {
		t.Fatalf("expected BoxIntro(SharpIntro(x)) on contingent x to fail with ErrModalContingentVarInBox, got %v", err)
	}

	// 5. Dependent type leak prevention: \a : Bool. \p : Path Bool a true. sharp(p) cannot synthesize Sharp(Path Bool a true)
	//    because 'a' is contingent in the outer context!
	depLeak := CubicalLam("a", boolTy,
		CubicalLam("p", CubicalPath(boolTy, CubicalVar("a"), CubicalTrue()),
			SharpIntro(CubicalVar("p")),
		),
	)
	if _, err := ModalInfer(dctx, depLeak); !errors.Is(err, ErrModalContingentVarInBox) {
		t.Fatalf("expected dependent type leak in SharpIntro to fail with ErrModalContingentVarInBox, got %v", err)
	}
}

func TestShapeCurveContractionAndCohesiveUnivalenceTransport(t *testing.T) {
	dctx := NewDualModalContext()

	// 1. ShapeCohesiveCurvePath contracts any continuous curve gamma : IntervalType -> A into a homotopy path in Shape(A)!
	curveCtx := dctx.
		WithContingent("A", CubicalUniverse(0)).
		WithContingent("gamma", CubicalArrow(IntervalType(), CubicalVar("A")))
	curvePath := ShapeCohesiveCurvePath(CubicalVar("A"), CubicalVar("gamma"))
	wantCurvePathTy := CubicalPath(
		ShapeType(CubicalVar("A")),
		ShapeIntro(CubicalApp(CubicalVar("gamma"), IntervalZeroTerm())),
		ShapeIntro(CubicalApp(CubicalVar("gamma"), IntervalOneTerm())),
	)
	if err := ModalCheck(curveCtx, curvePath, wantCurvePathTy); err != nil {
		t.Fatalf("ShapeCohesiveCurvePath failed typecheck: %v", err)
	}

	// 2. Kan univalent transport across Shape(ua(SigmaSwapEquiv) @ i) and Sharp(ua(SigmaSwapEquiv) @ i):
	natXBool := CubicalProd(CubicalNat(), CubicalBool())
	boolXNat := CubicalProd(CubicalBool(), CubicalNat())
	uaSwap := CubicalUA(natXBool, boolXNat, SigmaSwapEquiv(CubicalNat(), CubicalBool()))
	swapCtx := dctx.WithCrispDef("ua_sw", CubicalPath(CubicalUniverse(0), natXBool, boolXNat), uaSwap)

	shapedPair := ShapeIntro(CubicalPair(CubicalNatLit(3), CubicalTrue(), natXBool))
	trShape := CubicalTransp(
		"i_sh",
		ShapeType(CubicalPathApp(CubicalVar("ua_sw"), IntervalVar("i_sh"))),
		IntervalZero(),
		shapedPair,
	)
	if err := ModalCheck(swapCtx, trShape, ShapeType(boolXNat)); err != nil {
		t.Fatalf("Shape SigmaSwap transport failed typecheck: %v", err)
	}
	wantShapedSwapped := ShapeIntro(CubicalPair(CubicalTrue(), CubicalNatLit(3), boolXNat))
	if !ModalDefEq(swapCtx, trShape, wantShapedSwapped) {
		t.Fatalf("expected Shape transport to reduce to shape(<true, 3>), got %+v", ModalNormalize(swapCtx, trShape))
	}

	sharpedPair := SharpIntro(CubicalPair(CubicalNatLit(4), CubicalFalse(), natXBool))
	trSharp := CubicalTransp(
		"i_sr",
		SharpType(CubicalPathApp(CubicalVar("ua_sw"), IntervalVar("i_sr"))),
		IntervalZero(),
		sharpedPair,
	)
	if err := ModalCheck(swapCtx, trSharp, SharpType(boolXNat)); err != nil {
		t.Fatalf("Sharp SigmaSwap transport failed typecheck: %v", err)
	}
	wantSharpedSwapped := SharpIntro(CubicalPair(CubicalFalse(), CubicalNatLit(4), boolXNat))
	if !ModalDefEq(swapCtx, trSharp, wantSharpedSwapped) {
		t.Fatalf("expected Sharp transport to reduce to sharp(<false, 4>), got %+v", ModalNormalize(swapCtx, trSharp))
	}
}

func TestRealCohesiveConcurrentRaceSafety(t *testing.T) {
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := VerifyRealCohesiveSuite()
			if err != nil {
				errCh <- err
				return
			}
			if !rep.AllChecksPassed {
				errCh <- errors.New("VerifyRealCohesiveSuite failed check under concurrency")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent VerifyRealCohesiveSuite race failure: %v", err)
	}
}

func BenchmarkRealCohesiveAdjointTriple(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifyRealCohesiveSuite()
		if err != nil || !rep.AllChecksPassed {
			b.Fatalf("BenchmarkRealCohesiveAdjointTriple failed: err=%v rep=%+v", err, rep)
		}
	}
}
