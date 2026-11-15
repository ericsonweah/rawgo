package gentzen

import (
	"fmt"
)

const (
	// CubicalKindGlue represents Voevodsky-CCHM Glue(r, A, B, equiv) reducing to A at r=0 and B at r=1.
	CubicalKindGlue CubicalKind = "glue"
	// CubicalKindS1 represents the Higher Inductive Circle S^1 : U_0.
	CubicalKindS1 CubicalKind = "s1"
	// CubicalKindS1Base represents the point constructor base : S^1.
	CubicalKindS1Base CubicalKind = "s1_base"
	// CubicalKindS1Loop represents the 1-cell constructor loop(r) : S^1 for r : I (with loop(0)=base, loop(1)=base).
	CubicalKindS1Loop CubicalKind = "s1_loop"
	// CubicalKindS1Elim represents the dependent/non-dependent Circle eliminator S1Elim(P, baseCase, loopPath, target).
	CubicalKindS1Elim CubicalKind = "s1_elim"
	// CubicalKindInt represents the signed integer type Z : U_0 (pos n for n>=0, negSucc n for -(n+1)).
	CubicalKindInt CubicalKind = "int"
	// CubicalKindIntPos represents non-negative integer constructor pos(n) : Int for n : Nat.
	CubicalKindIntPos CubicalKind = "int_pos"
	// CubicalKindIntNegSucc represents negative integer constructor negSucc(n) : Int (encoding -(n+1)) for n : Nat.
	CubicalKindIntNegSucc CubicalKind = "int_neg_succ"
	// CubicalKindIntElim represents dependent elimination over Int: IntElim(P, onPos, onNegSucc, target).
	CubicalKindIntElim CubicalKind = "int_elim"
)

// CubicalDefEq decides judgmental (definitional) beta-eta + De Morgan interval + boundary equality in ctx.
func CubicalDefEq(ctx CubicalContext, a, b CubicalTerm) bool {
	return CubicalEqual(ctx, a, b)
}

// CubicalEval evaluates/normalizes a CubicalTerm under CCHM computational rules (including Glue/ua/S^1).
func CubicalEval(ctx CubicalContext, t CubicalTerm) CubicalTerm {
	return CubicalNormalize(ctx, t)
}

// CubicalSym constructs path reversal sym(p) := <i> p @ (1 - i).
func CubicalSym(p CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeIntervalVars(&p, avoid)
	ivar := freshCubicalName("i_sym", avoid)
	return CubicalPathLam(ivar, CubicalPathApp(p, IntervalNeg(IntervalVar(ivar))))
}

// CubicalProd constructs non-dependent Cartesian product type A x B := Sigma (_ : A). B.
func CubicalProd(A, B CubicalTerm) CubicalTerm {
	return CubicalSigma("_", A, B)
}

// DecodeCubicalBool extracts a canonical Go bool from a closed normalized Bool term (true/false).
func DecodeCubicalBool(t CubicalTerm) (bool, bool) {
	switch t.Kind {
	case CubicalKindTrue:
		return true, true
	case CubicalKindFalse:
		return false, true
	default:
		return false, false
	}
}

// DecodeCubicalInt extracts a canonical Go signed int from a closed normalized Int term:
//   - pos(n)     -> +n
//   - negSucc(n) -> -(n + 1)
func DecodeCubicalInt(t CubicalTerm) (int, bool) {
	switch t.Kind {
	case CubicalKindIntPos:
		if t.T1 == nil {
			return 0, false
		}
		n, ok := decodeCubicalNat(*t.T1)
		return n, ok
	case CubicalKindIntNegSucc:
		if t.T1 == nil {
			return 0, false
		}
		n, ok := decodeCubicalNat(*t.T1)
		if !ok {
			return 0, false
		}
		return -(n + 1), true
	default:
		return 0, false
	}
}

// --- Constructive Cubical Equivalences (A ≃ B) ---

// CubicalEquiv represents a constructive cubical homotopy equivalence e : A ≃ B consisting of:
//   - Dom:     domain type A : U_k
//   - Cod:     codomain type B : U_k
//   - Forward: forward map f : A -> B
//   - Inverse: homotopy inverse map g : B -> A
//   - Section: section path family sec : Pi (y : B). Path B (f (g y)) y
//   - Retract: retraction path family ret : Pi (x : A). Path A (g (f x)) x
type CubicalEquiv struct {
	Dom     CubicalTerm `json:"dom"`
	Cod     CubicalTerm `json:"cod"`
	Forward CubicalTerm `json:"forward"`
	Inverse CubicalTerm `json:"inverse"`
	Section CubicalTerm `json:"section"`
	Retract CubicalTerm `json:"retract"`
}

func checkEquivTyping(ctx CubicalContext, A, B, fwd, inv, sec, ret CubicalTerm) (int, error) {
	lA, err := inferUniverseLevel(ctx, A)
	if err != nil {
		return 0, fmt.Errorf("equiv domain universe check failed: %w", err)
	}
	lB, err := inferUniverseLevel(ctx, B)
	if err != nil {
		return 0, fmt.Errorf("equiv codomain universe check failed: %w", err)
	}
	lvl := lA
	if lB > lvl {
		lvl = lB
	}
	if err := CubicalCheck(ctx, fwd, CubicalArrow(A, B)); err != nil {
		return 0, fmt.Errorf("equiv forward map f : A -> B failed: %w", err)
	}
	if err := CubicalCheck(ctx, inv, CubicalArrow(B, A)); err != nil {
		return 0, fmt.Errorf("equiv inverse map g : B -> A failed: %w", err)
	}
	avoid := make(map[string]bool)
	for v := range ctx.Vars {
		avoid[v] = true
	}
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	collectFreeTermVars(&fwd, avoid)
	collectFreeTermVars(&inv, avoid)

	yVar := freshCubicalName("y_sec", avoid)
	wantSec := CubicalPi(
		yVar,
		B,
		CubicalPath(B, CubicalApp(fwd, CubicalApp(inv, CubicalVar(yVar))), CubicalVar(yVar)),
	)
	if err := CubicalCheck(ctx, sec, wantSec); err != nil {
		return 0, fmt.Errorf("equiv section homotopy Pi y:B. Path B (f(g(y))) y failed: %w", err)
	}

	avoid[yVar] = true
	xVar := freshCubicalName("x_ret", avoid)
	wantRet := CubicalPi(
		xVar,
		A,
		CubicalPath(A, CubicalApp(inv, CubicalApp(fwd, CubicalVar(xVar))), CubicalVar(xVar)),
	)
	if err := CubicalCheck(ctx, ret, wantRet); err != nil {
		return 0, fmt.Errorf("equiv retraction homotopy Pi x:A. Path A (g(f(x))) x failed: %w", err)
	}
	return lvl, nil
}

// VerifyCubicalEquivalence machine-checks that equiv : Dom ≃ Cod is a valid cubical equivalence in ctx
// (verifying universe levels, f : A -> B, g : B -> A, section Pi y:B. Path B (f(g(y))) y, and retraction
// Pi x:A. Path A (g(f(x))) x) and additionally verifies roundtrip path & endpoint equalities on all supplied
// concrete domain and codomain witnesses.
func VerifyCubicalEquivalence(ctx CubicalContext, equiv CubicalEquiv, domWitnesses []CubicalTerm, codWitnesses []CubicalTerm) error {
	if _, err := checkEquivTyping(ctx, equiv.Dom, equiv.Cod, equiv.Forward, equiv.Inverse, equiv.Section, equiv.Retract); err != nil {
		return err
	}
	for idx, a := range domWitnesses {
		if err := CubicalCheck(ctx, a, equiv.Dom); err != nil {
			return fmt.Errorf("domain witness[%d] failed typecheck: %w", idx, err)
		}
		fa := CubicalNormalize(ctx, CubicalApp(equiv.Forward, a))
		if err := CubicalCheck(ctx, fa, equiv.Cod); err != nil {
			return fmt.Errorf("domain witness[%d] forward image failed typecheck: %w", idx, err)
		}
		gfa := CubicalNormalize(ctx, CubicalApp(equiv.Inverse, fa))
		retPath := CubicalApp(equiv.Retract, a)
		if err := CubicalCheck(ctx, retPath, CubicalPath(equiv.Dom, gfa, a)); err != nil {
			return fmt.Errorf("domain witness[%d] retraction path failed: %w", idx, err)
		}
		if !CubicalDefEq(ctx, CubicalPathApp(retPath, IntervalZero()), gfa) ||
			!CubicalDefEq(ctx, CubicalPathApp(retPath, IntervalOne()), a) {
			return fmt.Errorf("%w: domain witness[%d] retraction endpoint mismatch", ErrCubicalBoundaryMismatch, idx)
		}
	}
	for idx, b := range codWitnesses {
		if err := CubicalCheck(ctx, b, equiv.Cod); err != nil {
			return fmt.Errorf("codomain witness[%d] failed typecheck: %w", idx, err)
		}
		gb := CubicalNormalize(ctx, CubicalApp(equiv.Inverse, b))
		if err := CubicalCheck(ctx, gb, equiv.Dom); err != nil {
			return fmt.Errorf("codomain witness[%d] inverse image failed typecheck: %w", idx, err)
		}
		fgb := CubicalNormalize(ctx, CubicalApp(equiv.Forward, gb))
		secPath := CubicalApp(equiv.Section, b)
		if err := CubicalCheck(ctx, secPath, CubicalPath(equiv.Cod, fgb, b)); err != nil {
			return fmt.Errorf("codomain witness[%d] section path failed: %w", idx, err)
		}
		if !CubicalDefEq(ctx, CubicalPathApp(secPath, IntervalZero()), fgb) ||
			!CubicalDefEq(ctx, CubicalPathApp(secPath, IntervalOne()), b) {
			return fmt.Errorf("%w: codomain witness[%d] section endpoint mismatch", ErrCubicalBoundaryMismatch, idx)
		}
	}
	return nil
}

// IdentityCubicalEquiv constructs the canonical identity equivalence idEquiv(A) : A ≃ A.
func IdentityCubicalEquiv(A CubicalTerm) CubicalEquiv {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	xVar := freshCubicalName("x_id", avoid)
	idFn := CubicalLam(xVar, A, CubicalVar(xVar))
	reflHom := CubicalLam(xVar, A, CubicalRefl(CubicalVar(xVar)))
	return CubicalEquiv{
		Dom:     A,
		Cod:     A,
		Forward: idFn,
		Inverse: idFn,
		Section: reflHom,
		Retract: reflHom,
	}
}

// InverseCubicalEquiv constructs the inverse equivalence e^{-1} : B ≃ A from e : A ≃ B.
func InverseCubicalEquiv(equiv CubicalEquiv) CubicalEquiv {
	return CubicalEquiv{
		Dom:     equiv.Cod,
		Cod:     equiv.Dom,
		Forward: equiv.Inverse,
		Inverse: equiv.Forward,
		Section: equiv.Retract,
		Retract: equiv.Section,
	}
}

// --- Voevodsky-CCHM Glue Types & Computational Univalence ua(e) ---

// CubicalGlueType constructs Glue(r, A, B, equiv) satisfying strict CCHM judgmental face reductions:
//   - Glue(0, A, B, equiv) === A
//   - Glue(1, A, B, equiv) === B
//   - Glue(i, A, B, equiv) : U_k when A, B : U_k and equiv : A ≃ B
func CubicalGlueType(r IntervalExpr, A, B CubicalTerm, equiv CubicalEquiv) CubicalTerm {
	return CubicalTerm{
		Kind:     CubicalKindGlue,
		Interval: boxInterval(r),
		T1:       boxCubical(A),
		T2:       boxCubical(B),
		T3:       boxCubical(equiv.Forward),
		T4:       boxCubical(equiv.Inverse),
		T5:       boxCubical(equiv.Section),
		T6:       boxCubical(equiv.Retract),
	}
}

// CubicalUA constructs Voevodsky's univalence path ua(equiv) := <i> Glue(i, A, B, equiv) : Path(U_k, A, B).
func CubicalUA(A, B CubicalTerm, equiv CubicalEquiv) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeIntervalVars(&A, avoid)
	collectFreeIntervalVars(&B, avoid)
	collectFreeIntervalVars(&equiv.Forward, avoid)
	collectFreeIntervalVars(&equiv.Inverse, avoid)
	collectFreeIntervalVars(&equiv.Section, avoid)
	collectFreeIntervalVars(&equiv.Retract, avoid)
	ivar := freshCubicalName("i_ua", avoid)
	return CubicalPathLam(ivar, CubicalGlueType(IntervalVar(ivar), A, B, equiv))
}

// UnivalentTransport transports term : A along a path in a universe typePath : Path(U_k, A, B)
// (such as ua(e), sym(ua(e)), or compPath(ua(e1), ua(e2))) via CCHM transp, normalizing canonically.
func UnivalentTransport(ctx CubicalContext, typePath, term CubicalTerm) (CubicalTerm, error) {
	pTy, err := CubicalInfer(ctx, typePath)
	if err != nil {
		return CubicalTerm{}, err
	}
	pNF := CubicalNormalize(ctx, pTy)
	if pNF.Kind != CubicalKindPathP {
		return CubicalTerm{}, fmt.Errorf("%w: expected universe path Path(U_k, A, B), got %s", ErrCubicalTypeMismatch, pNF.Kind)
	}
	avoid := make(map[string]bool)
	for k := range ctx.Intervals {
		avoid[k] = true
	}
	collectFreeIntervalVars(&typePath, avoid)
	ivar := freshCubicalName("i_utr", avoid)

	tr := CubicalTransp(ivar, CubicalPathApp(typePath, IntervalVar(ivar)), IntervalZero(), term)
	if err := CubicalCheck(ctx, tr, *pNF.T3); err != nil {
		return CubicalTerm{}, err
	}
	return CubicalNormalize(ctx, tr), nil
}

// TransportUnaryOpAlongUA applies Voevodsky's Structure Identity Principle (SIP) to transport a unary
// operation opOnA : A -> A across ua(equiv) : Path(U_k, A, B) via cubical Pi + Glue transport,
// yielding the conjugated operation \b:B. equiv.Forward(opOnA(equiv.Inverse(b))) : B -> B.
func TransportUnaryOpAlongUA(ctx CubicalContext, A, B CubicalTerm, equiv CubicalEquiv, opOnA CubicalTerm) (CubicalTerm, error) {
	if err := CubicalCheck(ctx, opOnA, CubicalArrow(A, A)); err != nil {
		return CubicalTerm{}, fmt.Errorf("opOnA must have type A -> A: %w", err)
	}
	uaPath := CubicalUA(A, B, equiv)
	avoid := make(map[string]bool)
	for k := range ctx.Intervals {
		avoid[k] = true
	}
	collectFreeIntervalVars(&uaPath, avoid)
	ivar := freshCubicalName("i_sip", avoid)

	fiber := CubicalPathApp(uaPath, IntervalVar(ivar))
	trOp := CubicalTransp(ivar, CubicalArrow(fiber, fiber), IntervalZero(), opOnA)
	if err := CubicalCheck(ctx, trOp, CubicalArrow(B, B)); err != nil {
		return CubicalTerm{}, err
	}
	return CubicalNormalize(ctx, trOp), nil
}

// TransportPredicateAlongUA transports a property/predicate predOnA : A -> C (for any codomain C
// independent of the interval, such as U_k or Bool) across ua(equiv) : Path(U_k, A, B),
// yielding \b:B. predOnA(equiv.Inverse(b)) : B -> C.
func TransportPredicateAlongUA(ctx CubicalContext, A, B CubicalTerm, equiv CubicalEquiv, predOnA CubicalTerm) (CubicalTerm, error) {
	predTy, err := CubicalInfer(ctx, predOnA)
	if err != nil {
		return CubicalTerm{}, err
	}
	predNF := CubicalNormalize(ctx, predTy)
	if predNF.Kind != CubicalKindPi || !CubicalDefEq(ctx, *predNF.T1, A) {
		return CubicalTerm{}, fmt.Errorf("%w: predOnA must have domain A", ErrCubicalTypeMismatch)
	}
	fvCod := make(map[string]bool)
	collectFreeTermVars(predNF.T2, fvCod)
	if predNF.Name != "_" && predNF.Name != "" && fvCod[predNF.Name] {
		return CubicalTerm{}, fmt.Errorf("%w: TransportPredicateAlongUA expects non-dependent codomain C", ErrCubicalTypeMismatch)
	}
	cod := *predNF.T2

	uaPath := CubicalUA(A, B, equiv)
	avoid := make(map[string]bool)
	for k := range ctx.Intervals {
		avoid[k] = true
	}
	collectFreeIntervalVars(&uaPath, avoid)
	collectFreeIntervalVars(&cod, avoid)
	ivar := freshCubicalName("i_pred", avoid)

	fiber := CubicalPathApp(uaPath, IntervalVar(ivar))
	trPred := CubicalTransp(ivar, CubicalArrow(fiber, cod), IntervalZero(), predOnA)
	if err := CubicalCheck(ctx, trPred, CubicalArrow(B, cod)); err != nil {
		return CubicalTerm{}, err
	}
	return CubicalNormalize(ctx, trPred), nil
}

// --- Built-in Equivalences: BoolNotEquiv & SigmaSwapEquiv ---

// CubicalNotTerm returns Boolean negation \b:Bool. BoolElim(\_:Bool. Bool, false, true, b).
func CubicalNotTerm() CubicalTerm {
	return CubicalLam("b_not", CubicalBool(),
		CubicalBoolElim(
			CubicalLam("_", CubicalBool(), CubicalBool()),
			CubicalFalse(),
			CubicalTrue(),
			CubicalVar("b_not"),
		),
	)
}

// BoolNotEquiv constructs the non-trivial self-equivalence notEquiv : Bool ≃ Bool
// whose univalence path ua(notEquiv) : Path(U_0, Bool, Bool) is NOT judgmentally equal to refl(Bool).
func BoolNotEquiv() CubicalEquiv {
	notFn := CubicalNotTerm()
	invMotive := CubicalLam("b_inv", CubicalBool(),
		CubicalPath(CubicalBool(), CubicalApp(notFn, CubicalApp(notFn, CubicalVar("b_inv"))), CubicalVar("b_inv")),
	)
	invProof := CubicalLam("b_inv", CubicalBool(),
		CubicalBoolElim(
			invMotive,
			CubicalRefl(CubicalTrue()),
			CubicalRefl(CubicalFalse()),
			CubicalVar("b_inv"),
		),
	)
	return CubicalEquiv{
		Dom:     CubicalBool(),
		Cod:     CubicalBool(),
		Forward: notFn,
		Inverse: notFn,
		Section: invProof,
		Retract: invProof,
	}
}

// SigmaSwapEquiv constructs the Cartesian product symmetry equivalence (A x B) ≃ (B x A)
// swapping pair components <a, b> |-> <b, a>.
func SigmaSwapEquiv(A, B CubicalTerm) CubicalEquiv {
	ab := CubicalProd(A, B)
	ba := CubicalProd(B, A)

	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	pVar := freshCubicalName("p_sw", avoid)
	avoid[pVar] = true
	qVar := freshCubicalName("q_sw", avoid)

	fwd := CubicalLam(pVar, ab, CubicalPair(CubicalSnd(CubicalVar(pVar)), CubicalFst(CubicalVar(pVar)), ba))
	inv := CubicalLam(qVar, ba, CubicalPair(CubicalSnd(CubicalVar(qVar)), CubicalFst(CubicalVar(qVar)), ab))
	// By surjective pairing eta (<fst q, snd q> === q), f(g(q)) === q and g(f(p)) === p judgmentally!
	sec := CubicalLam(qVar, ba, CubicalRefl(CubicalVar(qVar)))
	ret := CubicalLam(pVar, ab, CubicalRefl(CubicalVar(pVar)))

	return CubicalEquiv{
		Dom:     ab,
		Cod:     ba,
		Forward: fwd,
		Inverse: inv,
		Section: sec,
		Retract: ret,
	}
}

// --- Signed Integers Z (CubicalInt) & SuccIntEquiv : Int ≃ Int ---

// CubicalInt returns the signed integer type Int : U_0.
func CubicalInt() CubicalTerm { return CubicalTerm{Kind: CubicalKindInt} }

// CubicalIntPos returns canonical non-negative integer constructor pos(n) (+n for n : Nat).
func CubicalIntPos(n CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindIntPos, T1: boxCubical(n)}
}

// CubicalIntNegSucc returns canonical negative integer constructor negSucc(n) (-(n+1) for n : Nat).
func CubicalIntNegSucc(n CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindIntNegSucc, T1: boxCubical(n)}
}

// CubicalIntLit encodes Go int z into canonical CubicalInt syntax:
//   - z >= 0: pos(NatLit(z))
//   - z < 0:  negSucc(NatLit(-z - 1))
func CubicalIntLit(z int) CubicalTerm {
	if z >= 0 {
		return CubicalIntPos(CubicalNatLit(z))
	}
	return CubicalIntNegSucc(CubicalNatLit(-z - 1))
}

// CubicalIntElim constructs dependent elimination IntElim(motive, onPos, onNegSucc, target) over Int.
func CubicalIntElim(motive, onPos, onNegSucc, target CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindIntElim,
		T1:   boxCubical(motive),
		T2:   boxCubical(onPos),
		T3:   boxCubical(onNegSucc),
		T4:   boxCubical(target),
	}
}

// CubicalSuccIntTerm returns the integer successor function succInt : Int -> Int:
//   - pos(n)          |-> pos(succ n)
//   - negSucc(0)      |-> pos(0)
//   - negSucc(succ k) |-> negSucc(k)
func CubicalSuccIntTerm() CubicalTerm {
	constIntMotive := CubicalLam("_", CubicalInt(), CubicalInt())
	constNatIntMotive := CubicalLam("_", CubicalNat(), CubicalInt())
	onPos := CubicalLam("n_sp", CubicalNat(), CubicalIntPos(CubicalSucc(CubicalVar("n_sp"))))
	onNeg := CubicalLam("n_sn", CubicalNat(),
		CubicalNatRec(
			constNatIntMotive,
			CubicalIntPos(CubicalZero()),
			CubicalLam("k_sn", CubicalNat(), CubicalLam("_", CubicalInt(), CubicalIntNegSucc(CubicalVar("k_sn")))),
			CubicalVar("n_sn"),
		),
	)
	return CubicalLam("z_succ", CubicalInt(),
		CubicalIntElim(constIntMotive, onPos, onNeg, CubicalVar("z_succ")),
	)
}

// CubicalPredIntTerm returns the integer predecessor function predInt : Int -> Int:
//   - pos(0)          |-> negSucc(0)
//   - pos(succ k)     |-> pos(k)
//   - negSucc(n)      |-> negSucc(succ n)
func CubicalPredIntTerm() CubicalTerm {
	constIntMotive := CubicalLam("_", CubicalInt(), CubicalInt())
	constNatIntMotive := CubicalLam("_", CubicalNat(), CubicalInt())
	onPos := CubicalLam("n_pp", CubicalNat(),
		CubicalNatRec(
			constNatIntMotive,
			CubicalIntNegSucc(CubicalZero()),
			CubicalLam("k_pp", CubicalNat(), CubicalLam("_", CubicalInt(), CubicalIntPos(CubicalVar("k_pp")))),
			CubicalVar("n_pp"),
		),
	)
	onNeg := CubicalLam("n_pn", CubicalNat(), CubicalIntNegSucc(CubicalSucc(CubicalVar("n_pn"))))
	return CubicalLam("z_pred", CubicalInt(),
		CubicalIntElim(constIntMotive, onPos, onNeg, CubicalVar("z_pred")),
	)
}

// SuccIntEquiv constructs the machine-checked integer shift equivalence SuccIntEquiv : Int ≃ Int
// powering the universal cover Helix : S^1 -> U_0 of the Higher Inductive Circle!
func SuccIntEquiv() CubicalEquiv {
	succZ := CubicalSuccIntTerm()
	predZ := CubicalPredIntTerm()

	// Section: Pi (z : Int). Path Int (succZ (predZ z)) z
	secMotive := CubicalLam("z_s", CubicalInt(),
		CubicalPath(CubicalInt(), CubicalApp(succZ, CubicalApp(predZ, CubicalVar("z_s"))), CubicalVar("z_s")),
	)
	secPosNatMotive := CubicalLam("n_s", CubicalNat(), CubicalApp(secMotive, CubicalIntPos(CubicalVar("n_s"))))
	secOnPos := CubicalLam("n_s", CubicalNat(),
		CubicalNatRec(
			secPosNatMotive,
			CubicalRefl(CubicalIntPos(CubicalZero())),
			CubicalLam("k_s", CubicalNat(),
				CubicalLam("_", CubicalApp(secPosNatMotive, CubicalVar("k_s")),
					CubicalRefl(CubicalIntPos(CubicalSucc(CubicalVar("k_s")))),
				),
			),
			CubicalVar("n_s"),
		),
	)
	secOnNeg := CubicalLam("n_sn", CubicalNat(), CubicalRefl(CubicalIntNegSucc(CubicalVar("n_sn"))))
	sectionProof := CubicalLam("z_s", CubicalInt(),
		CubicalIntElim(secMotive, secOnPos, secOnNeg, CubicalVar("z_s")),
	)

	// Retract: Pi (z : Int). Path Int (predZ (succZ z)) z
	retMotive := CubicalLam("z_r", CubicalInt(),
		CubicalPath(CubicalInt(), CubicalApp(predZ, CubicalApp(succZ, CubicalVar("z_r"))), CubicalVar("z_r")),
	)
	retOnPos := CubicalLam("n_rp", CubicalNat(), CubicalRefl(CubicalIntPos(CubicalVar("n_rp"))))
	retNegNatMotive := CubicalLam("n_r", CubicalNat(), CubicalApp(retMotive, CubicalIntNegSucc(CubicalVar("n_r"))))
	retOnNeg := CubicalLam("n_r", CubicalNat(),
		CubicalNatRec(
			retNegNatMotive,
			CubicalRefl(CubicalIntNegSucc(CubicalZero())),
			CubicalLam("k_r", CubicalNat(),
				CubicalLam("_", CubicalApp(retNegNatMotive, CubicalVar("k_r")),
					CubicalRefl(CubicalIntNegSucc(CubicalSucc(CubicalVar("k_r")))),
				),
			),
			CubicalVar("n_r"),
		),
	)
	retractProof := CubicalLam("z_r", CubicalInt(),
		CubicalIntElim(retMotive, retOnPos, retOnNeg, CubicalVar("z_r")),
	)

	return CubicalEquiv{
		Dom:     CubicalInt(),
		Cod:     CubicalInt(),
		Forward: succZ,
		Inverse: predZ,
		Section: sectionProof,
		Retract: retractProof,
	}
}

// --- Higher Inductive Circle S^1 & Winding Number Isomorphism Omega(S^1, base) ≃ Z ---

// CubicalS1Type returns the Higher Inductive Circle type S^1 : U_0.
func CubicalS1Type() CubicalTerm { return CubicalTerm{Kind: CubicalKindS1} }

// CubicalS1Base returns the point constructor base : S^1.
func CubicalS1Base() CubicalTerm { return CubicalTerm{Kind: CubicalKindS1Base} }

// CubicalS1Loop returns the path-constructor point S1Loop(r) : S^1 for interval expression r : I.
// Judgmentally: S1Loop(0) === S1Base and S1Loop(1) === S1Base, whereas S1Loop(i) != S1Base for free i : I!
func CubicalS1Loop(r IntervalExpr) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindS1Loop, Interval: boxInterval(r)}
}

// CubicalS1LoopPath returns the fundamental non-trivial 1-loop <i> S1Loop(i) : Path(S^1, base, base).
func CubicalS1LoopPath() CubicalTerm {
	return CubicalPathLam("i_loop", CubicalS1Loop(IntervalVar("i_loop")))
}

// CubicalS1Elim constructs the Circle eliminator S1Elim(motive, baseCase, loopPath, target) satisfying:
//   - S1Elim(P, b, l, base) === b
//   - <i> S1Elim(P, b, l, S1Loop(i)) === l
func CubicalS1Elim(motive, baseCase, loopPath, target CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindS1Elim,
		T1:   boxCubical(motive),
		T2:   boxCubical(baseCase),
		T3:   boxCubical(loopPath),
		T4:   boxCubical(target),
	}
}

// CubicalHelixTerm returns the universal cover family Helix : S^1 -> U_0 sending:
//   - base      |-> Int
//   - S1Loop(i) |-> Glue(i, Int, Int, SuccIntEquiv)
func CubicalHelixTerm() CubicalTerm {
	motive := CubicalLam("_", CubicalS1Type(), CubicalUniverse(0))
	uaSucc := CubicalUA(CubicalInt(), CubicalInt(), SuccIntEquiv())
	return CubicalLam("x_s1", CubicalS1Type(),
		CubicalS1Elim(motive, CubicalInt(), uaSucc, CubicalVar("x_s1")),
	)
}

// WindingNumberS1 computes the topological winding number in Z of any closed loop
// loopExpr : Path(S^1, base, base) by transporting pos(0) : Helix(base) === Int along
// <i_wn> Helix(loopExpr @ i_wn) via computational univalence!
func WindingNumberS1(loopExpr CubicalTerm) (int, CubicalTerm, error) {
	ctx := NewCubicalContext()
	s1LoopTy := CubicalPath(CubicalS1Type(), CubicalS1Base(), CubicalS1Base())
	if err := CubicalCheck(ctx, loopExpr, s1LoopTy); err != nil {
		return 0, CubicalTerm{}, fmt.Errorf("loopExpr is not a valid Path(S1, base, base): %w", err)
	}
	helix := CubicalHelixTerm()
	avoid := make(map[string]bool)
	collectFreeIntervalVars(&loopExpr, avoid)
	ivar := freshCubicalName("i_wn", avoid)

	encodeTerm := CubicalTransp(
		ivar,
		CubicalApp(helix, CubicalPathApp(loopExpr, IntervalVar(ivar))),
		IntervalZero(),
		CubicalIntLit(0),
	)
	if err := CubicalCheck(ctx, encodeTerm, CubicalInt()); err != nil {
		return 0, CubicalTerm{}, fmt.Errorf("winding transport failed typecheck: %w", err)
	}
	nf := CubicalNormalize(ctx, encodeTerm)
	winding, ok := DecodeCubicalInt(nf)
	if !ok {
		return 0, nf, fmt.Errorf("%w: winding number transport did not reduce to canonical Int: %+v", ErrCubicalTypeMismatch, nf)
	}
	return winding, nf, nil
}

// --- Kernel Normalization & Type-Inference Hooks for Glue, Int, and S^1 ---

func normalizeUnivalentTransp(ctx CubicalContext, ivar string, line CubicalTerm, phi IntervalExpr, u0 CubicalTerm) (CubicalTerm, bool) {
	if !isIntervalZero(phi) {
		return CubicalTerm{}, false
	}
	// 1. Computational Univalence along Glue(r, A, B, equiv):
	if line.Kind == CubicalKindGlue && line.Interval != nil {
		r := *line.Interval
		r0 := substIntervalInInterval(r, ivar, IntervalZero())
		r1 := substIntervalInInterval(r, ivar, IntervalOne())
		// Forward along Glue: r(0) == 0 (at A) and r(1) == 1 (at B) => apply equiv.Forward then transport in B
		if isIntervalZero(r0) && isIntervalOne(r1) {
			f0 := substIntervalInCubical(*line.T3, ivar, IntervalZero())
			mapped := CubicalApp(f0, u0)
			return CubicalNormalize(ctx, CubicalTransp(ivar, *line.T2, phi, mapped)), true
		}
		// Inverse along reversed Glue (e.g. sym(ua(e))): r(0) == 1 (at B) and r(1) == 0 (at A) => apply equiv.Inverse then transport in A
		if isIntervalOne(r0) && isIntervalZero(r1) {
			g0 := substIntervalInCubical(*line.T4, ivar, IntervalZero())
			mapped := CubicalApp(g0, u0)
			return CubicalNormalize(ctx, CubicalTransp(ivar, *line.T1, phi, mapped)), true
		}
	}
	// 2. Functorial Kan transport along composite path in a universe: (compPath U_k A B C p q) @ r
	if line.Kind == CubicalKindPathApp && line.Interval != nil && line.T1 != nil && line.T1.Kind == CubicalKindCompPath {
		comp := *line.T1
		fvComp := make(map[string]bool)
		collectFreeIntervalVars(&comp, fvComp)
		if !fvComp[ivar] {
			r := *line.Interval
			r0 := substIntervalInInterval(r, ivar, IntervalZero())
			r1 := substIntervalInInterval(r, ivar, IntervalOne())
			avoid := map[string]bool{ivar: true}
			for k := range ctx.Intervals {
				avoid[k] = true
			}
			for k := range fvComp {
				avoid[k] = true
			}
			kVar := freshCubicalName("i_cptr", avoid)
			if isIntervalZero(r0) && isIntervalOne(r1) {
				step1 := CubicalTransp(kVar, CubicalPathApp(*comp.T5, IntervalVar(kVar)), IntervalZero(), u0)
				step2 := CubicalTransp(kVar, CubicalPathApp(*comp.T6, IntervalVar(kVar)), IntervalZero(), step1)
				return CubicalNormalize(ctx, step2), true
			}
			if isIntervalOne(r0) && isIntervalZero(r1) {
				step1 := CubicalTransp(kVar, CubicalPathApp(*comp.T6, IntervalNeg(IntervalVar(kVar))), IntervalZero(), u0)
				step2 := CubicalTransp(kVar, CubicalPathApp(*comp.T5, IntervalNeg(IntervalVar(kVar))), IntervalZero(), step1)
				return CubicalNormalize(ctx, step2), true
			}
		}
	}
	return normalizeCohesiveModalTransp(ctx, ivar, line, phi, u0)
}

func normalizeUnivalenceAndHIT(ctx CubicalContext, t CubicalTerm) CubicalTerm {
	switch t.Kind {
	case CubicalKindGlue:
		if t.Interval == nil {
			return t
		}
		r := *t.Interval
		// Strict CCHM judgmental boundary reductions on Glue:
		if isIntervalZero(r) {
			return CubicalNormalize(ctx, *t.T1)
		}
		if isIntervalOne(r) {
			return CubicalNormalize(ctx, *t.T2)
		}
		dom := CubicalNormalize(ctx, *t.T1)
		cod := CubicalNormalize(ctx, *t.T2)
		fwd := CubicalNormalize(ctx, *t.T3)
		inv := CubicalNormalize(ctx, *t.T4)
		sec := CubicalNormalize(ctx, *t.T5)
		ret := CubicalNormalize(ctx, *t.T6)
		return CubicalGlueType(r, dom, cod, CubicalEquiv{
			Dom:     dom,
			Cod:     cod,
			Forward: fwd,
			Inverse: inv,
			Section: sec,
			Retract: ret,
		})
	case CubicalKindInt, CubicalKindS1, CubicalKindS1Base:
		return t
	case CubicalKindIntPos:
		return CubicalIntPos(CubicalNormalize(ctx, *t.T1))
	case CubicalKindIntNegSucc:
		return CubicalIntNegSucc(CubicalNormalize(ctx, *t.T1))
	case CubicalKindIntElim:
		target := CubicalNormalize(ctx, *t.T4)
		if target.Kind == CubicalKindIntPos {
			return CubicalNormalize(ctx, CubicalApp(*t.T2, *target.T1))
		}
		if target.Kind == CubicalKindIntNegSucc {
			return CubicalNormalize(ctx, CubicalApp(*t.T3, *target.T1))
		}
		motive := CubicalNormalize(ctx, *t.T1)
		onPos := CubicalNormalize(ctx, *t.T2)
		onNeg := CubicalNormalize(ctx, *t.T3)
		return CubicalIntElim(motive, onPos, onNeg, target)
	case CubicalKindS1Loop:
		if t.Interval == nil {
			return t
		}
		r := *t.Interval
		if isIntervalZero(r) || isIntervalOne(r) {
			return CubicalS1Base()
		}
		return CubicalS1Loop(r)
	case CubicalKindS1Elim:
		target := CubicalNormalize(ctx, *t.T4)
		if target.Kind == CubicalKindS1Base {
			return CubicalNormalize(ctx, *t.T2)
		}
		if target.Kind == CubicalKindS1Loop && target.Interval != nil {
			return CubicalNormalize(ctx, CubicalPathApp(*t.T3, *target.Interval))
		}
		motive := CubicalNormalize(ctx, *t.T1)
		baseCase := CubicalNormalize(ctx, *t.T2)
		loopPath := CubicalNormalize(ctx, *t.T3)
		// Kan hcomp preservation for non-dependent circle recursion (e.g. Helix on compPath(loop1, loop2) @ r):
		if target.Kind == CubicalKindPathApp && target.Interval != nil &&
			target.T1 != nil && target.T1.Kind == CubicalKindCompPath &&
			motive.Kind == CubicalKindLam {
			fvCod := make(map[string]bool)
			collectFreeTermVars(motive.T2, fvCod)
			if motive.Name == "_" || motive.Name == "" || !fvCod[motive.Name] {
				codTy := *motive.T2
				comp := *target.T1
				r := *target.Interval
				avoid := make(map[string]bool)
				for k := range ctx.Intervals {
					avoid[k] = true
				}
				collectFreeIntervalVars(&motive, avoid)
				collectFreeIntervalVars(&baseCase, avoid)
				collectFreeIntervalVars(&loopPath, avoid)
				collectFreeIntervalVars(&comp, avoid)
				freeIntervalVarsInExpr(r, avoid)
				jVar := freshCubicalName("j_s1c", avoid)

				fx := CubicalS1Elim(motive, baseCase, loopPath, *comp.T2)
				fy := CubicalS1Elim(motive, baseCase, loopPath, *comp.T3)
				fz := CubicalS1Elim(motive, baseCase, loopPath, *comp.T4)
				apP := CubicalPathLam(jVar, CubicalS1Elim(motive, baseCase, loopPath, CubicalPathApp(*comp.T5, IntervalVar(jVar))))
				apQ := CubicalPathLam(jVar, CubicalS1Elim(motive, baseCase, loopPath, CubicalPathApp(*comp.T6, IntervalVar(jVar))))
				return CubicalNormalize(ctx, CubicalPathApp(CubicalCompPath(codTy, fx, fy, fz, apP, apQ), r))
			}
		}
		return CubicalS1Elim(motive, baseCase, loopPath, target)
	default:
		return normalizeCohesiveModal(ctx, t)
	}
}

func inferUnivalenceAndHIT(ctx CubicalContext, term CubicalTerm) (CubicalTerm, error) {
	switch term.Kind {
	case CubicalKindGlue:
		if term.Interval == nil || term.T1 == nil || term.T2 == nil ||
			term.T3 == nil || term.T4 == nil || term.T5 == nil || term.T6 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := checkIntervalWF(*term.Interval, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		lvl, err := checkEquivTyping(ctx, *term.T1, *term.T2, *term.T3, *term.T4, *term.T5, *term.T6)
		if err != nil {
			return CubicalTerm{}, err
		}
		return CubicalUniverse(lvl), nil
	case CubicalKindInt, CubicalKindS1:
		return CubicalUniverse(0), nil
	case CubicalKindIntPos, CubicalKindIntNegSucc:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := CubicalCheck(ctx, *term.T1, CubicalNat()); err != nil {
			return CubicalTerm{}, err
		}
		return CubicalInt(), nil
	case CubicalKindIntElim:
		if term.T1 == nil || term.T2 == nil || term.T3 == nil || term.T4 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		mTy, err := CubicalInfer(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		mNF := CubicalNormalize(ctx, mTy)
		if mNF.Kind != CubicalKindPi || CubicalNormalize(ctx, *mNF.T1).Kind != CubicalKindInt {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if _, err := inferUniverseLevel(ctx.withVar(mNF.Name, CubicalInt()), CubicalApp(*term.T1, CubicalVar(mNF.Name))); err != nil &&
			CubicalNormalize(ctx.withVar(mNF.Name, *mNF.T1), *mNF.T2).Kind != CubicalKindUniverse {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		avoid := make(map[string]bool)
		for v := range ctx.Vars {
			avoid[v] = true
		}
		collectFreeTermVars(term.T1, avoid)
		nVar := freshCubicalName("n_ie", avoid)
		wantPos := CubicalPi(nVar, CubicalNat(), CubicalApp(*term.T1, CubicalIntPos(CubicalVar(nVar))))
		if err := CubicalCheck(ctx, *term.T2, wantPos); err != nil {
			return CubicalTerm{}, err
		}
		wantNeg := CubicalPi(nVar, CubicalNat(), CubicalApp(*term.T1, CubicalIntNegSucc(CubicalVar(nVar))))
		if err := CubicalCheck(ctx, *term.T3, wantNeg); err != nil {
			return CubicalTerm{}, err
		}
		if err := CubicalCheck(ctx, *term.T4, CubicalInt()); err != nil {
			return CubicalTerm{}, err
		}
		return CubicalNormalize(ctx, CubicalApp(*term.T1, *term.T4)), nil
	case CubicalKindS1Base:
		return CubicalS1Type(), nil
	case CubicalKindS1Loop:
		if term.Interval == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := checkIntervalWF(*term.Interval, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		return CubicalS1Type(), nil
	case CubicalKindS1Elim:
		if term.T1 == nil || term.T2 == nil || term.T3 == nil || term.T4 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		mTy, err := CubicalInfer(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		mNF := CubicalNormalize(ctx, mTy)
		if mNF.Kind != CubicalKindPi || CubicalNormalize(ctx, *mNF.T1).Kind != CubicalKindS1 {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if CubicalNormalize(ctx.withVar(mNF.Name, *mNF.T1), *mNF.T2).Kind != CubicalKindUniverse {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := CubicalCheck(ctx, *term.T2, CubicalApp(*term.T1, CubicalS1Base())); err != nil {
			return CubicalTerm{}, err
		}
		avoidI := make(map[string]bool)
		for k := range ctx.Intervals {
			avoidI[k] = true
		}
		collectFreeIntervalVars(term.T1, avoidI)
		collectFreeIntervalVars(term.T2, avoidI)
		iVar := freshCubicalName("i_s1m", avoidI)
		wantLoopTy := CubicalPathP(
			iVar,
			CubicalApp(*term.T1, CubicalS1Loop(IntervalVar(iVar))),
			*term.T2,
			*term.T2,
		)
		if err := CubicalCheck(ctx, *term.T3, wantLoopTy); err != nil {
			return CubicalTerm{}, err
		}
		if err := CubicalCheck(ctx, *term.T4, CubicalS1Type()); err != nil {
			return CubicalTerm{}, err
		}
		return CubicalNormalize(ctx, CubicalApp(*term.T1, *term.T4)), nil
	default:
		return inferCohesiveModal(ctx, term)
	}
}

// --- High-Level Verification Suite (v0.4.0) ---

// UnivalenceSuiteReport summarizes machine-checked Voevodsky-CCHM Univalence (Glue/ua) and S^1 Winding theorems.
type UnivalenceSuiteReport struct {
	BoolNotEquivVerified               bool `json:"bool_not_equiv_verified"`
	GlueBoundaryReductionsVerified     bool `json:"glue_boundary_reductions_verified"`
	UANotDefEqReflVerified             bool `json:"ua_not_def_eq_refl_verified"`
	UnivalentTransportBoolTrueResult   bool `json:"univalent_transport_bool_true_result"`
	UnivalentTransportBoolVerified     bool `json:"univalent_transport_bool_verified"`
	UnivalentDoubleNotRoundtripResult  bool `json:"univalent_double_not_roundtrip_result"`
	UnivalentSymmetryTransportVerified bool `json:"univalent_symmetry_transport_verified"`
	SigmaSwapEquivVerified             bool `json:"sigma_swap_equiv_verified"`
	SigmaSwapTransportedFirstBool      bool `json:"sigma_swap_transported_first_bool"`
	SigmaSwapTransportedSecondNat      int  `json:"sigma_swap_transported_second_nat"`
	StructureIdentitySIPVerified       bool `json:"structure_identity_sip_verified"`
	S1LoopEndpointsAndDistinctVerified bool `json:"s1_loop_endpoints_and_distinct_verified"`
	S1ElimBetaAndLoopComputationOK     bool `json:"s1_elim_beta_and_loop_computation_ok"`
	SuccIntEquivVerified               bool `json:"succ_int_equiv_verified"`
	WindingRefl                        int  `json:"winding_refl"`
	WindingLoop                        int  `json:"winding_loop"`
	WindingSymLoop                     int  `json:"winding_sym_loop"`
	WindingLoop2                       int  `json:"winding_loop_2"`
	WindingLoop3                       int  `json:"winding_loop_3"`
	WindingLoopCancelSym               int  `json:"winding_loop_cancel_sym"`
	AllChecksPassed                    bool `json:"all_checks_passed"`
}

// VerifyUnivalenceAndS1Suite executes and verifies the complete v0.4.0 Computational Univalence & Circle S^1 suite:
//  1. Constructive equivalence verification on BoolNotEquiv, SigmaSwapEquiv, and SuccIntEquiv.
//  2. Strict Glue(0)==A and Glue(1)==B judgmental boundaries + ua(notEquiv) != refl(Bool).
//  3. Canonical univalent transport along ua(e), sym(ua(e)), and compPath(ua(e1), ua(e2)).
//  4. Structure Identity Principle (SIP) transporting unary operations and predicates across ua(e).
//  5. Higher Inductive Circle S^1 endpoints, dependent/non-dependent S1Elim, Helix : S^1 -> U_0, and WindingNumberS1.
func VerifyUnivalenceAndS1Suite() (UnivalenceSuiteReport, error) {
	rep := UnivalenceSuiteReport{}
	ctx := NewCubicalContext()

	// 1. BoolNotEquiv & Glue / ua(notEquiv)
	notEq := BoolNotEquiv()
	if err := VerifyCubicalEquivalence(
		ctx,
		notEq,
		[]CubicalTerm{CubicalTrue(), CubicalFalse()},
		[]CubicalTerm{CubicalTrue(), CubicalFalse()},
	); err != nil {
		return rep, fmt.Errorf("BoolNotEquiv verification failed: %w", err)
	}
	rep.BoolNotEquivVerified = true

	// Boundary checks on Glue(r, Nat, Bool, ...) or Glue(r, Bool, Bool, notEq)
	natXBool := CubicalProd(CubicalNat(), CubicalBool())
	boolXNat := CubicalProd(CubicalBool(), CubicalNat())
	swapEq := SigmaSwapEquiv(CubicalNat(), CubicalBool())
	glue0 := CubicalGlueType(IntervalZero(), natXBool, boolXNat, swapEq)
	glue1 := CubicalGlueType(IntervalOne(), natXBool, boolXNat, swapEq)
	ctxI := ctx.withInterval("i")
	glueI := CubicalGlueType(IntervalVar("i"), natXBool, boolXNat, swapEq)
	if err := CubicalCheck(ctxI, glueI, CubicalUniverse(0)); err != nil {
		return rep, fmt.Errorf("Glue(i, A, B, e) : U_0 check failed: %w", err)
	}
	rep.GlueBoundaryReductionsVerified = CubicalDefEq(ctx, glue0, natXBool) &&
		CubicalDefEq(ctx, glue1, boolXNat) &&
		!CubicalDefEq(ctxI, glueI, natXBool) &&
		!CubicalDefEq(ctxI, glueI, boolXNat)

	uaNot := CubicalUA(CubicalBool(), CubicalBool(), notEq)
	if err := CubicalCheck(ctx, uaNot, CubicalPath(CubicalUniverse(0), CubicalBool(), CubicalBool())); err != nil {
		return rep, fmt.Errorf("ua(notEquiv) typecheck failed: %w", err)
	}
	rep.UANotDefEqReflVerified = !CubicalDefEq(ctx, uaNot, CubicalRefl(CubicalBool()))

	trNotTrue, err := UnivalentTransport(ctx, uaNot, CubicalTrue())
	if err != nil {
		return rep, fmt.Errorf("UnivalentTransport(ua(notEquiv), true) failed: %w", err)
	}
	bNotTrue, okNot := DecodeCubicalBool(trNotTrue)
	rep.UnivalentTransportBoolTrueResult = bNotTrue
	rep.UnivalentTransportBoolVerified = okNot && !bNotTrue && CubicalDefEq(ctx, trNotTrue, CubicalFalse())

	compUANot := CubicalCompPath(CubicalUniverse(0), CubicalBool(), CubicalBool(), CubicalBool(), uaNot, uaNot)
	trDoubleNot, err := UnivalentTransport(ctx, compUANot, CubicalTrue())
	if err != nil {
		return rep, fmt.Errorf("UnivalentTransport(compPath(ua, ua), true) failed: %w", err)
	}
	bDouble, okDouble := DecodeCubicalBool(trDoubleNot)
	rep.UnivalentDoubleNotRoundtripResult = okDouble && bDouble

	// 2. SigmaSwapEquiv & inverse sym(ua(swapEq))
	pair5True := CubicalPair(CubicalNatLit(5), CubicalTrue(), natXBool)
	pairTrue5 := CubicalPair(CubicalTrue(), CubicalNatLit(5), boolXNat)
	if err := VerifyCubicalEquivalence(ctx, swapEq, []CubicalTerm{pair5True}, []CubicalTerm{pairTrue5}); err != nil {
		return rep, fmt.Errorf("SigmaSwapEquiv verification failed: %w", err)
	}
	uaSwap := CubicalUA(natXBool, boolXNat, swapEq)
	swappedTerm, err := UnivalentTransport(ctx, uaSwap, pair5True)
	if err != nil {
		return rep, fmt.Errorf("UnivalentTransport(uaSwap, <5, true>) failed: %w", err)
	}
	fstBool, okFst := DecodeCubicalBool(CubicalNormalize(ctx, CubicalFst(swappedTerm)))
	sndNat, okSnd := decodeCubicalNat(CubicalNormalize(ctx, CubicalSnd(swappedTerm)))
	rep.SigmaSwapTransportedFirstBool = fstBool
	rep.SigmaSwapTransportedSecondNat = sndNat
	rep.SigmaSwapEquivVerified = okFst && okSnd && fstBool && sndNat == 5 && CubicalDefEq(ctx, swappedTerm, pairTrue5)

	backTerm, err := UnivalentTransport(ctx, CubicalSym(uaSwap), pairTrue5)
	if err != nil {
		return rep, fmt.Errorf("UnivalentTransport(sym(uaSwap), <true, 5>) failed: %w", err)
	}
	rep.UnivalentSymmetryTransportVerified = CubicalDefEq(ctx, backTerm, pair5True)

	// 3. Structure Identity Principle (SIP) across ua(swapEq) and ua(notEq)
	// Increment first coordinate on (Nat x Bool): <n, b> |-> <succ n, b>.
	// Transported across ua(swapEq) to (Bool x Nat), it must map <true, 5> |-> <true, 6>!
	incFirstOnAB := CubicalLam("p", natXBool,
		CubicalPair(CubicalSucc(CubicalFst(CubicalVar("p"))), CubicalSnd(CubicalVar("p")), natXBool),
	)
	trOpBA, err := TransportUnaryOpAlongUA(ctx, natXBool, boolXNat, swapEq, incFirstOnAB)
	if err != nil {
		return rep, fmt.Errorf("TransportUnaryOpAlongUA failed: %w", err)
	}
	evalOpBA := CubicalNormalize(ctx, CubicalApp(trOpBA, pairTrue5))
	wantTrue6 := CubicalPair(CubicalTrue(), CubicalNatLit(6), boolXNat)

	// Transport predicate isTrue(b) := b : Bool -> Bool across ua(notEq) => maps false |-> true and true |-> false!
	idBoolPred := CubicalLam("b", CubicalBool(), CubicalVar("b"))
	trPredBool, err := TransportPredicateAlongUA(ctx, CubicalBool(), CubicalBool(), notEq, idBoolPred)
	if err != nil {
		return rep, fmt.Errorf("TransportPredicateAlongUA failed: %w", err)
	}
	predAtFalse := CubicalNormalize(ctx, CubicalApp(trPredBool, CubicalFalse()))
	predAtTrue := CubicalNormalize(ctx, CubicalApp(trPredBool, CubicalTrue()))
	rep.StructureIdentitySIPVerified = CubicalDefEq(ctx, evalOpBA, wantTrue6) &&
		CubicalDefEq(ctx, predAtFalse, CubicalTrue()) &&
		CubicalDefEq(ctx, predAtTrue, CubicalFalse())

	// 4. Higher Inductive Circle S^1, SuccIntEquiv, Helix, and WindingNumberS1
	loop := CubicalS1LoopPath()
	if err := CubicalCheck(ctx, loop, CubicalPath(CubicalS1Type(), CubicalS1Base(), CubicalS1Base())); err != nil {
		return rep, fmt.Errorf("S1 loop path typecheck failed: %w", err)
	}
	rep.S1LoopEndpointsAndDistinctVerified =
		CubicalDefEq(ctx, CubicalS1Loop(IntervalZero()), CubicalS1Base()) &&
			CubicalDefEq(ctx, CubicalS1Loop(IntervalOne()), CubicalS1Base()) &&
			!CubicalDefEq(ctxI, CubicalS1Loop(IntervalVar("i")), CubicalS1Base()) &&
			!CubicalDefEq(ctx, loop, CubicalRefl(CubicalS1Base()))

	helix := CubicalHelixTerm()
	if err := CubicalCheck(ctx, helix, CubicalArrow(CubicalS1Type(), CubicalUniverse(0))); err != nil {
		return rep, fmt.Errorf("Helix : S1 -> U_0 typecheck failed: %w", err)
	}
	uaSucc := CubicalUA(CubicalInt(), CubicalInt(), SuccIntEquiv())
	elimOnBase := CubicalNormalize(ctx, CubicalApp(helix, CubicalS1Base()))
	elimOnLoop := CubicalPathLam("i", CubicalApp(helix, CubicalS1Loop(IntervalVar("i"))))
	rep.S1ElimBetaAndLoopComputationOK = CubicalDefEq(ctx, elimOnBase, CubicalInt()) &&
		CubicalDefEq(ctx, elimOnLoop, uaSucc)

	succEq := SuccIntEquiv()
	intWitnesses := []CubicalTerm{CubicalIntLit(-2), CubicalIntLit(-1), CubicalIntLit(0), CubicalIntLit(1), CubicalIntLit(2)}
	if err := VerifyCubicalEquivalence(ctx, succEq, intWitnesses, intWitnesses); err != nil {
		return rep, fmt.Errorf("SuccIntEquiv verification failed: %w", err)
	}
	rep.SuccIntEquivVerified = true

	compS1 := func(p, q CubicalTerm) CubicalTerm {
		return CubicalCompPath(CubicalS1Type(), CubicalS1Base(), CubicalS1Base(), CubicalS1Base(), p, q)
	}
	w0, _, err := WindingNumberS1(CubicalRefl(CubicalS1Base()))
	if err != nil {
		return rep, err
	}
	w1, _, err := WindingNumberS1(loop)
	if err != nil {
		return rep, err
	}
	wNeg1, _, err := WindingNumberS1(CubicalSym(loop))
	if err != nil {
		return rep, err
	}
	loop2 := compS1(loop, loop)
	w2, _, err := WindingNumberS1(loop2)
	if err != nil {
		return rep, err
	}
	loop3 := compS1(loop, loop2)
	w3, _, err := WindingNumberS1(loop3)
	if err != nil {
		return rep, err
	}
	wCancel, _, err := WindingNumberS1(compS1(loop, CubicalSym(loop)))
	if err != nil {
		return rep, err
	}
	rep.WindingRefl = w0
	rep.WindingLoop = w1
	rep.WindingSymLoop = wNeg1
	rep.WindingLoop2 = w2
	rep.WindingLoop3 = w3
	rep.WindingLoopCancelSym = wCancel

	rep.AllChecksPassed = rep.BoolNotEquivVerified &&
		rep.GlueBoundaryReductionsVerified &&
		rep.UANotDefEqReflVerified &&
		rep.UnivalentTransportBoolVerified &&
		rep.UnivalentDoubleNotRoundtripResult &&
		rep.UnivalentSymmetryTransportVerified &&
		rep.SigmaSwapEquivVerified &&
		rep.StructureIdentitySIPVerified &&
		rep.S1LoopEndpointsAndDistinctVerified &&
		rep.S1ElimBetaAndLoopComputationOK &&
		rep.SuccIntEquivVerified &&
		w0 == 0 && w1 == 1 && wNeg1 == -1 && w2 == 2 && w3 == 3 && wCancel == 0

	return rep, nil
}
