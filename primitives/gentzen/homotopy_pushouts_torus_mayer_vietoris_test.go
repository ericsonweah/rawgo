package gentzen

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

func TestHomotopyPushoutConstructorsEliminatorAndApd(t *testing.T) {
	ctx := NewCubicalContext()

	// Span: Bool <--id-- Bool --step--> Nat where step(true) = 2, step(false) = 0.
	stepToNat := CubicalLam("b_sp", CubicalBool(),
		CubicalBoolElim(
			CubicalLam("_", CubicalBool(), CubicalNat()),
			CubicalNatLit(2),
			CubicalNatLit(0),
			CubicalVar("b_sp"),
		),
	)
	idBool := CubicalLam("b_id", CubicalBool(), CubicalVar("b_id"))
	span := NewPushoutSpan(CubicalBool(), CubicalNat(), CubicalBool(), stepToNat, idBool)
	poTy := PushoutType(span)

	if err := CubicalCheck(ctx, poTy, CubicalUniverse(0)); err != nil {
		t.Fatalf("PushoutType failed universe check: %v", err)
	}
	if err := CubicalCheck(ctx, PushInl(CubicalNatLit(2)), poTy); err != nil {
		t.Fatalf("PushInl failed check: %v", err)
	}
	if err := CubicalCheck(ctx, PushInr(CubicalTrue()), poTy); err != nil {
		t.Fatalf("PushInr failed check: %v", err)
	}

	// Test both 1-arg PushGlue(c) (bidirectional check) and 2-arg PushGlue(c, span) (type synthesis + strict endpoints).
	wantGlueTrueTy := CubicalPath(poTy, PushInl(CubicalNatLit(2)), PushInr(CubicalTrue()))
	if err := CubicalCheck(ctx, PushGlue(CubicalTrue()), wantGlueTrueTy); err != nil {
		t.Fatalf("1-arg PushGlue(true) failed check: %v", err)
	}
	glueSynthesized := PushGlue(CubicalTrue(), span)
	if _, err := CubicalInfer(ctx, glueSynthesized); err != nil {
		t.Fatalf("2-arg PushGlue(true, span) failed infer: %v", err)
	}
	if !CubicalDefEq(ctx, CubicalPathApp(glueSynthesized, IntervalZero()), PushInl(CubicalNatLit(2))) {
		t.Fatalf("PushGlue(true, span) @ 0 did not reduce strictly to PushInl(2)")
	}
	if !CubicalDefEq(ctx, CubicalPathApp(glueSynthesized, IntervalOne()), PushInr(CubicalTrue())) {
		t.Fatalf("PushGlue(true, span) @ 1 did not reduce strictly to PushInr(true)")
	}

	// Fail-closed check: mismatched PushGlue endpoint must fail with ErrCubicalBoundaryMismatch.
	wrongGlueTy := CubicalPath(poTy, PushInl(CubicalNatLit(1)), PushInr(CubicalTrue()))
	if err := CubicalCheck(ctx, PushGlue(CubicalTrue()), wrongGlueTy); !errors.Is(err, ErrCubicalBoundaryMismatch) {
		t.Fatalf("expected ErrCubicalBoundaryMismatch on wrong PushGlue left endpoint, got: %v", err)
	}

	// Non-dependent ElimPushout into Bool:
	//   leftFn(n) := isEven(n)  (0 -> true, 1 -> false, 2 -> true)
	//   rightFn(b) := true      (constant true? Wait: leftFn(f(false)) = isEven(0) = true, rightFn(false) must equal true!
	//                            Instead map rightFn(b) := true so leftFn(f(true)) = isEven(2) = true == rightFn(true)
	//                            and leftFn(f(false)) = isEven(0) = true == rightFn(false)!)
	isEven := CubicalLam("n_ev", CubicalNat(),
		CubicalNatRec(
			CubicalLam("_", CubicalNat(), CubicalBool()),
			CubicalTrue(),
			CubicalLam("_", CubicalNat(),
				CubicalLam("ih_ev", CubicalBool(),
					CubicalApp(BoolNotEquiv().Forward, CubicalVar("ih_ev")),
				),
			),
			CubicalVar("n_ev"),
		),
	)
	constTrue := CubicalLam("_", CubicalBool(), CubicalTrue())
	glueRefl := CubicalLam("_", CubicalBool(), CubicalRefl(CubicalTrue()))

	elimInl2 := ElimPushout(span, CubicalBool(), isEven, constTrue, glueRefl, PushInl(CubicalNatLit(2)))
	elimInl1 := ElimPushout(span, CubicalBool(), isEven, constTrue, glueRefl, PushInl(CubicalNatLit(1)))
	elimInrF := ElimPushout(span, CubicalBool(), isEven, constTrue, glueRefl, PushInr(CubicalFalse()))

	if !CubicalDefEq(ctx, elimInl2, CubicalApp(isEven, CubicalNatLit(2))) || !CubicalDefEq(ctx, elimInl2, CubicalTrue()) {
		t.Fatalf("ElimPushout(inl(2)) strict beta failed")
	}
	if !CubicalDefEq(ctx, elimInl1, CubicalApp(isEven, CubicalNatLit(1))) || !CubicalDefEq(ctx, elimInl1, CubicalFalse()) {
		t.Fatalf("ElimPushout(inl(1)) strict beta failed")
	}
	if !CubicalDefEq(ctx, elimInrF, CubicalApp(constTrue, CubicalFalse())) || !CubicalDefEq(ctx, elimInrF, CubicalTrue()) {
		t.Fatalf("ElimPushout(inr(false)) strict beta failed")
	}

	// Verify 1-arg PushGlue(c) inside ElimPushout reduces via glueFn(c) AND ApdElimPushoutGlue reduces to glueFn(c)!
	ap1Arg := CubicalPathLam("i_g1",
		ElimPushout(span, CubicalBool(), isEven, constTrue, glueRefl, CubicalPathApp(PushGlue(CubicalTrue()), IntervalVar("i_g1"))),
	)
	if !CubicalDefEq(ctx, ap1Arg, CubicalApp(glueRefl, CubicalTrue())) {
		t.Fatalf("ElimPushout over 1-arg PushGlue(true) did not reduce to glueFn(true)")
	}
	apdNonDep := ApdElimPushoutGlue(span, CubicalBool(), isEven, constTrue, glueRefl, CubicalTrue())
	if !CubicalDefEq(ctx, apdNonDep, CubicalApp(glueRefl, CubicalTrue())) {
		t.Fatalf("ApdElimPushoutGlue did not reduce to glueFn(true)")
	}

	// Dependent ElimPushout over P(z) := Path Bool (Elim(z)) true on Suspension(Bool) -> Bool:
	// First define non-trivial family Code : Pushout(span) -> U_0 sending inl(_) |-> Bool, inr(_) |-> Bool,
	// glue(true) |-> ua(BoolNotEquiv), glue(false) |-> refl(Bool).
	uaNot := CubicalUA(CubicalBool(), CubicalBool(), BoolNotEquiv())
	codeLeft := CubicalLam("_", CubicalNat(), CubicalBool())
	codeRight := CubicalLam("_", CubicalBool(), CubicalBool())
	codeGlue := CubicalLam("c_cg", CubicalBool(),
		CubicalBoolElim(
			CubicalLam("_", CubicalBool(), CubicalPath(CubicalUniverse(0), CubicalBool(), CubicalBool())),
			uaNot,
			CubicalRefl(CubicalBool()),
			CubicalVar("c_cg"),
		),
	)
	codeFam := CubicalLam("z_cf", poTy,
		ElimPushout(span, CubicalUniverse(0), codeLeft, codeRight, codeGlue, CubicalVar("z_cf")),
	)
	if err := CubicalCheck(ctx, codeFam, CubicalArrow(poTy, CubicalUniverse(0))); err != nil {
		t.Fatalf("Code family over Pushout failed check: %v", err)
	}
	apdCodeTrue := ApdElimPushoutGlue(span, CubicalUniverse(0), codeLeft, codeRight, codeGlue, CubicalTrue())
	if !CubicalDefEq(ctx, apdCodeTrue, uaNot) {
		t.Fatalf("ApdElimPushoutGlue(code, true) did not reduce to ua(BoolNotEquiv)")
	}

	// Fail-closed dependent ElimPushout check when glueFn endpoints violate leftFn(f(c)) / rightFn(g(c)):
	depMotiveConst := CubicalLam("_", poTy, CubicalBool())
	badDepGlue := CubicalLam("_", CubicalBool(), CubicalRefl(CubicalFalse()))
	badDepElim := ElimPushout(span, depMotiveConst, isEven, constTrue, badDepGlue, PushInl(CubicalNatLit(0)))
	if _, err := CubicalInfer(ctx, badDepElim); !errors.Is(err, ErrCubicalBoundaryMismatch) {
		t.Fatalf("expected ErrCubicalBoundaryMismatch for mismatched dependent glueFn, got: %v", err)
	}
}

func TestSuspensionBoolCircleEquivalence(t *testing.T) {
	ctx := NewCubicalContext()

	susp2 := SuspensionType(CubicalBool())
	if err := CubicalCheck(ctx, North(), susp2); err != nil {
		t.Fatalf("North() failed check: %v", err)
	}
	if err := CubicalCheck(ctx, South(), susp2); err != nil {
		t.Fatalf("South() failed check: %v", err)
	}
	if err := CubicalCheck(ctx, Merid(CubicalTrue()), CubicalPath(susp2, North(), South())); err != nil {
		t.Fatalf("Merid(true) failed check: %v", err)
	}
	if err := CubicalCheck(ctx, Merid(CubicalFalse()), CubicalPath(susp2, North(), South())); err != nil {
		t.Fatalf("Merid(false) failed check: %v", err)
	}

	eq := SuspensionBoolS1Equiv()
	if err := VerifyCubicalEquivalence(
		ctx,
		eq,
		[]CubicalTerm{North(), South()},
		[]CubicalTerm{CubicalS1Base()},
	); err != nil {
		t.Fatalf("VerifyCubicalEquivalence(\\Sigma 2 ≃ S^1) failed: %v", err)
	}

	// Verify merid(true) . merid(false)^{-1} |-> loop (winding +1) and merid(false) . merid(true)^{-1} |-> sym(loop) (winding -1).
	phi := SuspensionBoolToS1()
	genLoop := SuspensionBoolFundamentalLoop()
	mappedFwd := CubicalPathLam("i_mf", CubicalApp(phi, CubicalPathApp(genLoop, IntervalVar("i_mf"))))
	if !CubicalDefEq(ctx, mappedFwd, CubicalS1LoopPath()) {
		t.Fatalf("Phi(merid(true) . merid(false)^-1) did not reduce judgmentally to S^1 loop")
	}
	wPos, _, err := WindingNumberS1(mappedFwd)
	if err != nil || wPos != 1 {
		t.Fatalf("expected winding number +1, got (%d, %v)", wPos, err)
	}

	invGenLoop := CubicalCompPath(
		susp2,
		North(),
		South(),
		North(),
		Merid(CubicalFalse(), CubicalBool()),
		CubicalSym(Merid(CubicalTrue(), CubicalBool())),
	)
	mappedInv := CubicalPathLam("i_mi", CubicalApp(phi, CubicalPathApp(invGenLoop, IntervalVar("i_mi"))))
	wNeg, _, err := WindingNumberS1(mappedInv)
	if err != nil || wNeg != -1 {
		t.Fatalf("expected winding number -1 for reversed meridians, got (%d, %v)", wNeg, err)
	}

	// Univalent transport along ua(SuspensionBoolS1Equiv) sends North : \Sigma 2 |-> base : S^1!
	uaSuspS1 := CubicalUA(susp2, CubicalS1Type(), eq)
	transportedPole, err := UnivalentTransport(ctx, uaSuspS1, North())
	if err != nil {
		t.Fatalf("UnivalentTransport along ua(\\Sigma 2 ≃ S^1) failed: %v", err)
	}
	if !CubicalDefEq(ctx, transportedPole, CubicalS1Base()) {
		t.Fatalf("expected North to transport to S1Base, got: %+v", transportedPole)
	}
}

func TestHigherInductiveTorusEncodeDecodeAndSurfaceCoherence(t *testing.T) {
	ctx := NewCubicalContext()

	t2 := TorusType()
	base := TorusBase()
	lp := LoopP()
	lq := LoopQ()
	surf := TorusSurf()

	loopTy := CubicalPath(t2, base, base)
	if err := CubicalCheck(ctx, lp, loopTy); err != nil {
		t.Fatalf("LoopP failed check: %v", err)
	}
	if err := CubicalCheck(ctx, lq, loopTy); err != nil {
		t.Fatalf("LoopQ failed check: %v", err)
	}
	surfTy := CubicalPath(loopTy, CompTorusLoops(lp, lq), CompTorusLoops(lq, lp))
	if err := CubicalCheck(ctx, surf, surfTy); err != nil {
		t.Fatalf("TorusSurf failed 2-cell check: %v", err)
	}

	// 1. Encode-decode across signed winding grid in Z x Z.
	grid := [][2]int{
		{0, 0},
		{1, 0},
		{0, -1},
		{-2, 3},
		{2, -2},
		{3, 1},
	}
	for _, want := range grid {
		loop := DecodeTorusWinding(want[0], want[1])
		res, err := EncodeDecodeTorusFundamentalGroup(loop)
		if err != nil {
			t.Fatalf("EncodeDecodeTorusFundamentalGroup(%v) failed: %v", want, err)
		}
		if res.DeltaP != want[0] || res.DeltaQ != want[1] || !res.RoundTripEncodeVerify {
			t.Fatalf("winding mismatch for %v: got (%d, %d), roundTrip=%v",
				want, res.DeltaP, res.DeltaQ, res.RoundTripEncodeVerify)
		}
	}

	// 2. Free-group cancellation invariance: LoopP . sym(LoopP) . LoopQ . sym(LoopQ) . sym(LoopP) == (-1, 0).
	cancelledWord := CompTorusLoops(
		CompTorusLoops(lp, CubicalSym(lp)),
		CompTorusLoops(CompTorusLoops(lq, CubicalSym(lq)), CubicalSym(lp)),
	)
	resCancel, err := EncodeDecodeTorusFundamentalGroup(cancelledWord)
	if err != nil {
		t.Fatalf("cancelled torus word failed encode-decode: %v", err)
	}
	if resCancel.DeltaP != -1 || resCancel.DeltaQ != 0 || !resCancel.RoundTripEncodeVerify {
		t.Fatalf("expected (-1, 0) after free-group cancellation, got (%d, %d)", resCancel.DeltaP, resCancel.DeltaQ)
	}

	// 3. Commutativity 2-cell TorusSurf swap invariance:
	// Interleaved word LoopQ . LoopP . LoopQ . sym(LoopP) . LoopP . LoopP == (2, 2).
	interleaved := CompTorusLoops(
		CompTorusLoops(lq, lp),
		CompTorusLoops(
			CompTorusLoops(lq, CubicalSym(lp)),
			CompTorusLoops(lp, lp),
		),
	)
	resInter, err := EncodeDecodeTorusFundamentalGroup(interleaved)
	if err != nil {
		t.Fatalf("interleaved torus word failed encode-decode: %v", err)
	}
	if resInter.DeltaP != 2 || resInter.DeltaQ != 2 || !resInter.RoundTripEncodeVerify {
		t.Fatalf("expected (2, 2) on interleaved word, got (%d, %d)", resInter.DeltaP, resInter.DeltaQ)
	}
}

func TestFigureEightWedgeNonAbelianSeparationVsTorus(t *testing.T) {
	rep, err := VerifyTorusVsFigureEightWedge()
	if err != nil {
		t.Fatalf("VerifyTorusVsFigureEightWedge failed: %v", err)
	}
	if !rep.TorusSurfTypechecked || !rep.TorusSurfSliceEncodeConstantOK {
		t.Fatalf("expected TorusSurf coherence checks to pass: %+v", rep)
	}
	if rep.TorusPQWinding != [2]int{1, 1} || rep.TorusQPWinding != [2]int{1, 1} || rep.TorusCommutatorWinding != [2]int{0, 0} {
		t.Fatalf("unexpected torus windings: %+v", rep)
	}
	if !rep.WedgeNonAbelianSeparated || rep.WedgeABMonodromyImage == rep.WedgeBAMonodromyImage {
		t.Fatalf("expected figure-eight wedge S^1 v S^1 to separate ab != ba: %+v", rep)
	}
	if rep.WedgeABMonodromyImage != [2]bool{false, true} || rep.WedgeBAMonodromyImage != [2]bool{true, false} {
		t.Fatalf("unexpected D_4 monodromy images: ab=%v, ba=%v", rep.WedgeABMonodromyImage, rep.WedgeBAMonodromyImage)
	}
	if !rep.NonCommutingTorusCoverRejected {
		t.Fatalf("expected non-commuting D_4 cover on T^2 to be rejected fail-closed")
	}

	// Also verify commutator [a, b] = a . b . a^{-1} . b^{-1} acts NON-TRIVIALLY on S^1 v S^1 (<true, true> |-> <false, false>)!
	ctx := NewCubicalContext()
	wTy := WedgeS1S1Type()
	wBase := WedgeBase()
	a := WedgeLoopA()
	b := WedgeLoopB()
	ab := CubicalCompPath(wTy, wBase, wBase, wBase, a, b)
	invAB := CubicalCompPath(wTy, wBase, wBase, wBase, CubicalSym(a), CubicalSym(b))
	commWedge := CubicalCompPath(wTy, wBase, wBase, wBase, ab, invAB)

	bxb := CubicalProd(CubicalBool(), CubicalBool())
	seed := CubicalPair(CubicalTrue(), CubicalTrue(), bxb)
	trComm := CubicalTransp(
		"i_wc",
		CubicalApp(WedgeNonAbelianCoverTerm(), CubicalPathApp(commWedge, IntervalVar("i_wc"))),
		IntervalZero(),
		seed,
	)
	nfComm := CubicalNormalize(ctx, trComm)
	c1, ok1 := DecodeCubicalBool(CubicalNormalize(ctx, CubicalFst(nfComm)))
	c2, ok2 := DecodeCubicalBool(CubicalNormalize(ctx, CubicalSnd(nfComm)))
	if !ok1 || !ok2 || c1 != false || c2 != false {
		t.Fatalf("expected [a, b] on S^1 v S^1 to map <true, true> |-> <false, false>, got (%v, %v)", c1, c2)
	}

	// Verify free-group word cancellation preserves non-abelian order while cancelling adjacent inverses.
	red := ReduceFreeGroupWord([]FreeGroupGen{GenPosA, GenPosB, GenNegB, GenNegA, GenPosB, GenPosA})
	wantRed := []FreeGroupGen{GenPosB, GenPosA}
	if !reflect.DeepEqual(red, wantRed) {
		t.Fatalf("ReduceFreeGroupWord mismatch: got %v, want %v", red, wantRed)
	}
}

func TestSyntheticMayerVietorisLongExactSequence(t *testing.T) {
	// 1. Circle S^1 = D^1_+ U_{S^0} D^1_- => (\beta_0=1, \beta_1=1), \chi = 0
	resS1, err := ComputeMayerVietorisPushout(NewCircleMayerVietorisSpan())
	if err != nil {
		t.Fatalf("Mayer-Vietoris S^1 failed: %v", err)
	}
	if !reflect.DeepEqual(resS1.PushoutBetti, []int{1, 1}) || !resS1.ConeCrossCheckMatch || resS1.EulerCharacteristic != 0 {
		t.Fatalf("unexpected S^1 Mayer-Vietoris result: %+v", resS1)
	}
	// Connecting homomorphism \partial_1 : H_1(S^1) -> H_0(S^0) must have rank 1!
	if len(resS1.ExactSequenceSteps) < 2 || resS1.ExactSequenceSteps[1].ConnectingBoundaryRank != 1 {
		t.Fatalf("expected connecting boundary rank 1 at dim 1 for S^1, got: %+v", resS1.ExactSequenceSteps)
	}

	// 2. 2-Sphere S^2 = D^2_+ U_{S^1} D^2_- => (\beta_0=1, \beta_1=0, \beta_2=1), \chi = 2
	resS2, err := ComputeMayerVietorisPushout(NewSphere2MayerVietorisSpan())
	if err != nil {
		t.Fatalf("Mayer-Vietoris S^2 failed: %v", err)
	}
	if !reflect.DeepEqual(resS2.PushoutBetti, []int{1, 0, 1}) || !resS2.ConeCrossCheckMatch || resS2.EulerCharacteristic != 2 {
		t.Fatalf("unexpected S^2 Mayer-Vietoris result: %+v", resS2)
	}
	// Connecting homomorphism \partial_2 : H_2(S^2) -> H_1(S^1) must have rank 1!
	if len(resS2.ExactSequenceSteps) < 3 || resS2.ExactSequenceSteps[2].ConnectingBoundaryRank != 1 {
		t.Fatalf("expected connecting boundary rank 1 at dim 2 for S^2, got: %+v", resS2.ExactSequenceSteps)
	}

	// 3. 2-Torus T^2 = Cyl_+ U_{S^1 U S^1} Cyl_- => (\beta_0=1, \beta_1=2, \beta_2=1), \chi = 0
	resT2, err := ComputeMayerVietorisPushout(NewTorusMayerVietorisSpan())
	if err != nil {
		t.Fatalf("Mayer-Vietoris T^2 failed: %v", err)
	}
	if !reflect.DeepEqual(resT2.PushoutBetti, []int{1, 2, 1}) || !resT2.ConeCrossCheckMatch || resT2.EulerCharacteristic != 0 {
		t.Fatalf("unexpected T^2 Mayer-Vietoris result: %+v", resT2)
	}

	// 4. Figure-Eight Wedge S^1 v S^1 = S^1 U_{pt} S^1 => (\beta_0=1, \beta_1=2), \chi = -1
	pt := &CellularComplex{Name: "pt", Cells: []CellularCell{{ID: "p", Dim: 0}}}
	circleA := &CellularComplex{Name: "S^1_A", Cells: []CellularCell{{ID: "va", Dim: 0}, {ID: "la", Dim: 1}}}
	circleB := &CellularComplex{Name: "S^1_B", Cells: []CellularCell{{ID: "vb", Dim: 0}, {ID: "lb", Dim: 1}}}
	resWedge, err := ComputeMayerVietorisPushout(MayerVietorisSpan{
		Name:   "S^1 v S^1",
		C:      pt,
		A:      circleA,
		B:      circleB,
		MapToA: map[string]map[string]int{"p": {"va": 1}},
		MapToB: map[string]map[string]int{"p": {"vb": 1}},
	})
	if err != nil {
		t.Fatalf("Mayer-Vietoris S^1 v S^1 failed: %v", err)
	}
	if !reflect.DeepEqual(resWedge.PushoutBetti, []int{1, 2}) || resWedge.EulerCharacteristic != -1 || !resWedge.ConeCrossCheckMatch {
		t.Fatalf("unexpected S^1 v S^1 Mayer-Vietoris result: %+v", resWedge)
	}

	// 5. Real Projective Plane RP^2 = S^1 U_{x2} D^2 => rational Betti [1], \chi = 1, integer 2-torsion H_1(RP^2; Z) = Z/2Z!
	resRP2, err := ComputeMayerVietorisPushout(NewRealProjectivePlaneSpan())
	if err != nil {
		t.Fatalf("Mayer-Vietoris RP^2 failed: %v", err)
	}
	if resRP2.PushoutBetti[0] != 1 || resRP2.EulerCharacteristic != 1 || !resRP2.ConeCrossCheckMatch {
		t.Fatalf("unexpected RP^2 Mayer-Vietoris Betti/Euler: %+v", resRP2)
	}
	if !reflect.DeepEqual(resRP2.TorsionByDim[1], []int{2}) {
		t.Fatalf("expected H_1(RP^2; Z) 2-torsion [2], got: %+v", resRP2.TorsionByDim)
	}

	// 6. Fail-closed d^2 != 0 & non-chain-map rejection!
	badComplex := &CellularComplex{
		Name: "bad_d2",
		Cells: []CellularCell{
			{ID: "v0", Dim: 0},
			{ID: "v1", Dim: 0},
			{ID: "e", Dim: 1, Boundary: map[string]int{"v1": 1, "v0": -1}},
			{ID: "f", Dim: 2, Boundary: map[string]int{"e": 1}}, // d_1(d_2(f)) = v1 - v0 != 0!
		},
	}
	_, err = ComputeMayerVietorisPushout(MayerVietorisSpan{
		Name: "invalid_complex",
		C:    pt,
		A:    badComplex,
		B:    pt,
	})
	if !errors.Is(err, ErrInvalidCellularComplex) {
		t.Fatalf("expected ErrInvalidCellularComplex for d^2 != 0, got: %v", err)
	}

	badSpan := NewCircleMayerVietorisSpan()
	// Break chain-map commutativity by mapping a single point p0 -> a0 in D^1_+ while adding a 1-cell in C with wrong boundary image:
	badC := &CellularComplex{
		Name: "I",
		Cells: []CellularCell{
			{ID: "p0", Dim: 0},
			{ID: "p1", Dim: 0},
			{ID: "seg", Dim: 1, Boundary: map[string]int{"p1": 1, "p0": -1}},
		},
	}
	badSpan.C = badC
	badSpan.MapToA = map[string]map[string]int{
		"p0":  {"a0": 1},
		"p1":  {"a1": 1},
		"seg": {}, // d(f(seg)) = 0 != f(d(seg)) = a1 - a0!
	}
	if _, err := ComputeMayerVietorisPushout(badSpan); !errors.Is(err, ErrInvalidCellularChainMap) {
		t.Fatalf("expected ErrInvalidCellularChainMap, got: %v", err)
	}
}

func TestVerifyHomotopyPushoutTorusSuiteAndConcurrentSafety(t *testing.T) {
	rep, err := VerifyHomotopyPushoutTorusSuite()
	if err != nil {
		t.Fatalf("VerifyHomotopyPushoutTorusSuite failed: %v", err)
	}
	if rep.Version != "v0.10.0" || !rep.AllChecksPassed {
		t.Fatalf("unexpected suite report: %+v", rep)
	}

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := VerifyHomotopyPushoutTorusSuite()
			if e != nil {
				errCh <- e
				return
			}
			if !r.AllChecksPassed || !reflect.DeepEqual(r.MayerVietorisTorusBetti, []int{1, 2, 1}) {
				errCh <- errors.New("concurrent report mismatch")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent race failure: %v", e)
	}
}

func BenchmarkHomotopyPushoutSuspensionEquiv(b *testing.B) {
	ctx := NewCubicalContext()
	north := []CubicalTerm{North(), South()}
	s1Base := []CubicalTerm{CubicalS1Base()}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		eq := SuspensionBoolS1Equiv()
		if err := VerifyCubicalEquivalence(ctx, eq, north, s1Base); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTorusEncodeDecodeAndWedgeSeparation(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := VerifyTorusVsFigureEightWedge(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMayerVietorisPushoutHomology(b *testing.B) {
	s1 := NewCircleMayerVietorisSpan()
	s2 := NewSphere2MayerVietorisSpan()
	t2 := NewTorusMayerVietorisSpan()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeMayerVietorisPushout(s1); err != nil {
			b.Fatal(err)
		}
		if _, err := ComputeMayerVietorisPushout(s2); err != nil {
			b.Fatal(err)
		}
		if _, err := ComputeMayerVietorisPushout(t2); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyHomotopyPushoutTorusSuite(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := VerifyHomotopyPushoutTorusSuite(); err != nil {
			b.Fatal(err)
		}
	}
}
