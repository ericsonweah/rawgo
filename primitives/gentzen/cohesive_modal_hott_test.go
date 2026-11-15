package gentzen

import (
	"errors"
	"sync"
	"testing"
)

func TestCohesiveModalHoTTSuite(t *testing.T) {
	rep, err := VerifyCohesiveModalSuite()
	if err != nil {
		t.Fatalf("VerifyCohesiveModalSuite failed: %v", err)
	}
	if !rep.AllChecksPassed {
		t.Fatalf("expected all v0.5.0 cohesive modal HoTT checks to pass, got %+v", rep)
	}
	if !rep.AxiomKVerified || !rep.CounitTVerified || !rep.Comul4Verified || !rep.ComonadLawsVerified {
		t.Fatalf("expected S4 comonad K, T, 4, and round-trip laws verified, got %+v", rep)
	}
	if !rep.DiaMonadVerified || !rep.BoxToDiaVerified || !rep.DiaElimNonModalRejected {
		t.Fatalf("expected lax Dia monad laws, Box->Dia, and non-modal LetDia rejection verified, got %+v", rep)
	}
	if !rep.NonCollapseRefuted || rep.NonCollapseError == "" {
		t.Fatalf("expected modal non-collapse refutation on \\x:Bool. box(x), got %+v", rep)
	}
	if rep.ModalLiftNotBoolEvaluated != false || !rep.ModalLiftNotBoolVerified || !rep.DependentLetBoxVerified {
		t.Fatalf("expected lifted modal not(true)=false and dependent LetBox involution verified, got %+v", rep)
	}
	if rep.ModalUnivalenceResult != false || !rep.ModalUnivalenceVerified {
		t.Fatalf("expected crisp modal univalence transport box(true) -> box(false), got %+v", rep)
	}
	if !rep.BoxPathRoundTripVerified || !rep.BoxPathEquivVerified {
		t.Fatalf("expected Box-Path equivalence and round-trip verified, got %+v", rep)
	}
}

func TestDualContextCrispDemotionShadowingAndModalUnivalence(t *testing.T) {
	dctx := NewDualModalContext()

	// 1. Contingent variable inside Box type formation MUST fail closed!
	//    \x : Bool. Box(Path Bool x true) is invalid because Box(A) clears Gamma -> .!
	badBoxTypeLam := CubicalLam("x", CubicalBool(),
		CubicalModalBox(CubicalPath(CubicalBool(), CubicalVar("x"), CubicalTrue())),
	)
	if err := ModalCheck(dctx, badBoxTypeLam, CubicalArrow(CubicalBool(), CubicalUniverse(0))); !errors.Is(err, ErrModalContingentVarInBox) {
		t.Fatalf("expected ErrModalContingentVarInBox for contingent var inside ModalBox type formation, got %v", err)
	}

	// 2. Shadowing safety: if x :: Bool is crisp in Delta, but an inner lambda binds contingent x : Bool in Gamma,
	//    then inside that lambda x is CONTINGENT and box(x) MUST still fail closed with ErrModalContingentVarInBox!
	crispXCtx := dctx.WithCrisp("x", CubicalBool())
	if err := ModalCheck(crispXCtx, BoxIntro(CubicalVar("x")), ModalBox(CubicalBool())); err != nil {
		t.Fatalf("crisp x in Delta should be allowed inside BoxIntro: %v", err)
	}
	shadowedLam := CubicalLam("x", CubicalBool(), BoxIntro(CubicalVar("x")))
	if err := ModalCheck(crispXCtx, shadowedLam, CubicalArrow(CubicalBool(), ModalBox(CubicalBool()))); !errors.Is(err, ErrModalContingentVarInBox) {
		t.Fatalf("shadowing crisp x by contingent lambda x MUST fail closed inside BoxIntro, got %v", err)
	}

	// 3. Abstract crisp hypothesis in Delta: A :: U_0, a0 :: A, a1 :: A |- BoxPathEquiv(A, a0, a1)
	absCtx := dctx.
		WithCrisp("A", CubicalUniverse(0)).
		WithCrisp("a0", CubicalVar("A")).
		WithCrisp("a1", CubicalVar("A"))
	absBPEquiv := BoxPathEquiv(CubicalVar("A"), CubicalVar("a0"), CubicalVar("a1"))
	if err := VerifyCubicalEquivalence(absCtx.toCubicalContext(), absBPEquiv, nil, nil); err != nil {
		t.Fatalf("abstract crisp BoxPathEquiv(A, a0, a1) failed equivalence verification: %v", err)
	}

	// 4. Crisp Modal Univalence across SigmaSwapEquiv:
	//    Transport box(<7, true>) : Box(Nat x Bool) along i. Box(ua(SigmaSwapEquiv) @ i) -> box(<true, 7>)!
	natXBool := CubicalProd(CubicalNat(), CubicalBool())
	boolXNat := CubicalProd(CubicalBool(), CubicalNat())
	swapEq := SigmaSwapEquiv(CubicalNat(), CubicalBool())
	uaSwap := CubicalUA(natXBool, boolXNat, swapEq)

	swapCtx := dctx.WithCrispDef("ua_swap", CubicalPath(CubicalUniverse(0), natXBool, boolXNat), uaSwap)
	boxedPair := BoxIntro(CubicalPair(CubicalNatLit(7), CubicalTrue(), natXBool))
	trBoxedSwap := CubicalTransp(
		"i_sw",
		ModalBox(CubicalPathApp(CubicalVar("ua_swap"), IntervalVar("i_sw"))),
		IntervalZero(),
		boxedPair,
	)
	if err := ModalCheck(swapCtx, trBoxedSwap, ModalBox(boolXNat)); err != nil {
		t.Fatalf("modal SigmaSwapEquiv transport failed typecheck: %v", err)
	}
	trBoxedNF := ModalNormalize(swapCtx, trBoxedSwap)
	wantBoxedSwapped := BoxIntro(CubicalPair(CubicalTrue(), CubicalNatLit(7), boolXNat))
	if !ModalDefEq(swapCtx, trBoxedNF, wantBoxedSwapped) {
		t.Fatalf("expected modal SigmaSwap transport to reduce to box(<true, 7>), got %+v", trBoxedNF)
	}

	// 5. Lax Dia Kan transport along ua(BoolNotEquiv): dia(true) -> dia(false)
	uaNot := CubicalUA(CubicalBool(), CubicalBool(), BoolNotEquiv())
	trDia := CubicalTransp(
		"i_dia",
		CubicalModalDia(CubicalPathApp(uaNot, IntervalVar("i_dia"))),
		IntervalZero(),
		DiaIntro(CubicalTrue()),
	)
	if err := ModalCheck(dctx, trDia, CubicalModalDia(CubicalBool())); err != nil {
		t.Fatalf("Dia univalent transport failed typecheck: %v", err)
	}
	diaInner, okDia := DecodeDiaIntro(ModalNormalize(dctx, trDia))
	diaBool, okDB := DecodeCubicalBool(diaInner)
	if !okDia || !okDB || diaBool != false {
		t.Fatalf("expected dia(true) transported along ua(not) to reduce to dia(false), got %+v", trDia)
	}
}

func TestCohesiveModalConcurrentRaceSafety(t *testing.T) {
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := VerifyCohesiveModalSuite()
			if err != nil {
				errCh <- err
				return
			}
			if !rep.AllChecksPassed {
				errCh <- errors.New("VerifyCohesiveModalSuite reported failed check under concurrency")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent VerifyCohesiveModalSuite race failure: %v", err)
	}
}

func BenchmarkCohesiveModalAndUnivalence(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifyCohesiveModalSuite()
		if err != nil || !rep.AllChecksPassed {
			b.Fatalf("BenchmarkCohesiveModalAndUnivalence failed: err=%v rep=%+v", err, rep)
		}
	}
}
