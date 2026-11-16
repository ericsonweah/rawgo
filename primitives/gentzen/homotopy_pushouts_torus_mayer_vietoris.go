package gentzen

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
)

// Version identifies the release version of the gentzen primitive.
const Version = "v0.11.0"

var (
	// ErrInvalidCellularComplex indicates an invalid CW/cellular chain complex (e.g., d_{k-1} o d_k != 0 or unknown boundary cell).
	ErrInvalidCellularComplex = errors.New("gentzen/mayer-vietoris: invalid cellular chain complex or non-zero d^2")
	// ErrInvalidCellularChainMap indicates a cellular map violating d o f == f o d.
	ErrInvalidCellularChainMap = errors.New("gentzen/mayer-vietoris: cellular map violates chain-map commutativity d o f = f o d")
)

const (
	// CubicalKindPushout represents Homotopy Pushout Pushout(C, A, B, f : C->A, g : C->B) : U_{max(lC,lA,lB)}.
	CubicalKindPushout CubicalKind = "pushout"
	// CubicalKindPushInl represents left point injection PushInl(a) : Pushout(f, g).
	CubicalKindPushInl CubicalKind = "push_inl"
	// CubicalKindPushInr represents right point injection PushInr(b) : Pushout(f, g).
	CubicalKindPushInr CubicalKind = "push_inr"
	// CubicalKindPushGlue represents untyped bidirectional path constructor PushGlue(c) : Path(Pushout, inl(f(c)), inr(g(c))).
	CubicalKindPushGlue CubicalKind = "push_glue"
	// CubicalKindPushGlueAt represents interval-applied pushout glue point PushGlueAt(span, c, r) : Pushout(f, g).
	CubicalKindPushGlueAt CubicalKind = "push_glue_at"
	// CubicalKindPushoutElim represents dependent/non-dependent pushout elimination ElimPushout(span, motive, leftFn, rightFn, glueFn, target).
	CubicalKindPushoutElim CubicalKind = "pushout_elim"

	// CubicalKindCompFill represents the CCHM Kan open-box 2-cell filler hfill for CompPath(ty, a, b, c, p, q) at (r, s) in I^2.
	CubicalKindCompFill CubicalKind = "comp_fill"

	// CubicalKindTorus represents the Higher Inductive 2-Torus T^2 : U_0.
	CubicalKindTorus CubicalKind = "torus"
	// CubicalKindTorusBase represents the basepoint TorusBase : T^2.
	CubicalKindTorusBase CubicalKind = "torus_base"
	// CubicalKindTorusLoopP represents the first meridian 1-cell point TorusLoopPAt(r) : T^2.
	CubicalKindTorusLoopP CubicalKind = "torus_loop_p"
	// CubicalKindTorusLoopQ represents the second longitude 1-cell point TorusLoopQAt(r) : T^2.
	CubicalKindTorusLoopQ CubicalKind = "torus_loop_q"
	// CubicalKindTorusSurf represents the 2-dimensional surface square point TorusSurfAt(r, s) : T^2
	// witnessing Path (Path T^2 TorusBase TorusBase) (Comp LoopP LoopQ) (Comp LoopQ LoopP).
	CubicalKindTorusSurf CubicalKind = "torus_surf"
	// CubicalKindTorusElim represents dependent/non-dependent 2-Torus elimination ElimTorus(motive, baseCase, loopP, loopQ, surf, target).
	CubicalKindTorusElim CubicalKind = "torus_elim"

	// CubicalKindEquivData packages a constructive CubicalEquiv inside an internal term slot.
	CubicalKindEquivData CubicalKind = "equiv_data"
	// CubicalKindUACommuteAt represents the univalence commutation 2-cell point UACommuteAt(eP, eQ, eBoth, r, s) : U_k
	// for commuting self-equivalences eQ o eP === eBoth === eP o eQ.
	CubicalKindUACommuteAt CubicalKind = "ua_commute_at"
)

// --- 1. Homotopy Pushouts Pushout(f : C -> A, g : C -> B) & Suspension \Sigma A ---

// PushoutSpan specifies a homotopy pushout span A <--f-- C --g--> B in CCHM Cubical Type Theory.
type PushoutSpan struct {
	C CubicalTerm `json:"c"`
	A CubicalTerm `json:"a"`
	B CubicalTerm `json:"b"`
	F CubicalTerm `json:"f"` // f : C -> A
	G CubicalTerm `json:"g"` // g : C -> B
}

// NewPushoutSpan constructs a PushoutSpan(C, A, B, f : C -> A, g : C -> B).
func NewPushoutSpan(C, A, B, f, g CubicalTerm) PushoutSpan {
	return PushoutSpan{C: C, A: A, B: B, F: f, G: g}
}

func unpackPushoutSpan(po CubicalTerm) (PushoutSpan, bool) {
	if po.Kind != CubicalKindPushout || po.T1 == nil || po.T2 == nil || po.T3 == nil || po.T4 == nil || po.T5 == nil {
		return PushoutSpan{}, false
	}
	return PushoutSpan{
		C: *po.T1,
		A: *po.T2,
		B: *po.T3,
		F: *po.T4,
		G: *po.T5,
	}, true
}

// PushoutType constructs the Higher Inductive Homotopy Pushout type Pushout(f : C -> A, g : C -> B).
func PushoutType(span PushoutSpan) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindPushout,
		T1:   boxCubical(span.C),
		T2:   boxCubical(span.A),
		T3:   boxCubical(span.B),
		T4:   boxCubical(span.F),
		T5:   boxCubical(span.G),
	}
}

// PushInl constructs the left point constructor inl(a) : Pushout(f, g) for a : A.
func PushInl(a CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindPushInl, T1: boxCubical(a)}
}

// PushInr constructs the right point constructor inr(b) : Pushout(f, g) for b : B.
func PushInr(b CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindPushInr, T1: boxCubical(b)}
}

// PushGlueAt constructs the interval-indexed pushout glue point pglue(c, r) : Pushout(span)
// satisfying strict judgmental endpoint reductions:
//   - PushGlueAt(span, c, 0) === PushInl(f(c))
//   - PushGlueAt(span, c, 1) === PushInr(g(c))
func PushGlueAt(span PushoutSpan, c CubicalTerm, r IntervalExpr) CubicalTerm {
	return CubicalTerm{
		Kind:     CubicalKindPushGlueAt,
		Interval: boxInterval(r),
		T1:       boxCubical(c),
		T2:       boxCubical(PushoutType(span)),
	}
}

// PushGlue constructs the 1-dimensional path constructor witnessing
// Path_{Pushout(f, g)}(PushInl(f(c)), PushInr(g(c))) for c : C.
// When span is supplied, PushGlue(c, span) synthesizes its Path type directly and reduces at 0/1 standalone;
// when omitted, PushGlue(c) checks bidirectionally against Path(Pushout(span), PushInl(f(c)), PushInr(g(c)))
// and reduces via glueFn(c) inside ElimPushout.
func PushGlue(c CubicalTerm, span ...PushoutSpan) CubicalTerm {
	if len(span) > 0 {
		sp := span[0]
		po := PushoutType(sp)
		avoid := make(map[string]bool)
		collectFreeIntervalVars(&c, avoid)
		collectFreeIntervalVars(&po, avoid)
		ivar := freshCubicalName("i_pglue", avoid)
		return CubicalPathLam(ivar, PushGlueAt(sp, c, IntervalVar(ivar)))
	}
	return CubicalTerm{Kind: CubicalKindPushGlue, T1: boxCubical(c)}
}

// ElimPushout constructs the dependent or non-dependent Homotopy Pushout eliminator:
//   - Non-dependent (motive = D : U_l):
//     leftFn : A -> D, rightFn : B -> D, glueFn : Pi (c : C). Path D (leftFn(f(c))) (rightFn(g(c)))
//   - Dependent (motive = P : Pushout(span) -> U_l):
//     leftFn : Pi (a : A). P(PushInl(a)), rightFn : Pi (b : B). P(PushInr(b)),
//     glueFn : Pi (c : C). PathP (<i> P(PushGlueAt(span, c, i))) (leftFn(f(c))) (rightFn(g(c)))
//
// Computation rules:
//   - ElimPushout(..., PushInl(a)) === leftFn(a)
//   - ElimPushout(..., PushInr(b)) === rightFn(b)
//   - <i> ElimPushout(..., PushGlue(c) @ i) === glueFn(c)
func ElimPushout(span PushoutSpan, motive, leftFn, rightFn, glueFn, target CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindPushoutElim,
		T1:   boxCubical(PushoutType(span)),
		T2:   boxCubical(motive),
		T3:   boxCubical(leftFn),
		T4:   boxCubical(rightFn),
		T5:   boxCubical(glueFn),
		T6:   boxCubical(target),
	}
}

// ApdElimPushoutGlue computes apd_{ElimPushout}(PushGlue(c)) := <i> ElimPushout(span, motive, leftFn, rightFn, glueFn, PushGlueAt(span, c, i)),
// witnessing PathP(<i> P(PushGlueAt(span, c, i)), leftFn(f(c)), rightFn(g(c))) and reducing judgmentally to glueFn(c).
func ApdElimPushoutGlue(span PushoutSpan, motive, leftFn, rightFn, glueFn, c CubicalTerm) CubicalTerm {
	po := PushoutType(span)
	avoid := make(map[string]bool)
	collectFreeIntervalVars(&po, avoid)
	collectFreeIntervalVars(&motive, avoid)
	collectFreeIntervalVars(&leftFn, avoid)
	collectFreeIntervalVars(&rightFn, avoid)
	collectFreeIntervalVars(&glueFn, avoid)
	collectFreeIntervalVars(&c, avoid)
	ivar := freshCubicalName("i_apd_po", avoid)
	return CubicalPathLam(
		ivar,
		ElimPushout(span, motive, leftFn, rightFn, glueFn, PushGlueAt(span, c, IntervalVar(ivar))),
	)
}

// CubicalCompFill constructs the CCHM Kan open-box 2-cell filler hfill(ty, a, b, c, p, q, r, s) : ty
// for p : Path ty a b and q : Path ty b c over (r, s) in I x I:
//   - s = 0 -> p @ r
//   - s = 1 -> CompPath(ty, a, b, c, p, q) @ r
//   - r = 0 -> a
//   - r = 1 -> q @ s
func CubicalCompFill(ty, a, b, c, p, q CubicalTerm, r, s IntervalExpr) CubicalTerm {
	return CubicalTerm{
		Kind:      CubicalKindCompFill,
		Interval:  boxInterval(r),
		Interval2: boxInterval(s),
		T1:        boxCubical(ty),
		T2:        boxCubical(a),
		T3:        boxCubical(b),
		T4:        boxCubical(c),
		T5:        boxCubical(p),
		T6:        boxCubical(q),
	}
}

// --- Derived Suspension \Sigma A = Pushout(A -> 1, A -> 1) & \Sigma 2 ≃ S^1 ---

// SuspensionSpan constructs the canonical pushout span 1 <--const star-- A --const star--> 1 for \Sigma A.
func SuspensionSpan(A CubicalTerm) PushoutSpan {
	constStar := CubicalLam("_", A, CubicalStar())
	return NewPushoutSpan(A, CubicalUnit(), CubicalUnit(), constStar, constStar)
}

// SuspensionType constructs the Suspension type \Sigma A := Pushout(A -> 1, A -> 1).
func SuspensionType(A CubicalTerm) CubicalTerm {
	return PushoutType(SuspensionSpan(A))
}

// North constructs the north pole North := PushInl(star) : \Sigma A.
func North() CubicalTerm {
	return PushInl(CubicalStar())
}

// South constructs the south pole South := PushInr(star) : \Sigma A.
func South() CubicalTerm {
	return PushInr(CubicalStar())
}

// Merid constructs the meridian path Merid(a) : Path_{\Sigma A}(North, South) for a : A.
// If elemTy is omitted and a is a closed term, its type A is inferred automatically; otherwise pass elemTy.
func Merid(a CubicalTerm, elemTy ...CubicalTerm) CubicalTerm {
	if len(elemTy) > 0 {
		return PushGlue(a, SuspensionSpan(elemTy[0]))
	}
	if inferred, err := CubicalInfer(NewCubicalContext(), a); err == nil {
		return PushGlue(a, SuspensionSpan(inferred))
	}
	return PushGlue(a)
}

// ElimSuspension eliminates over \Sigma A = Pushout(A -> 1, A -> 1) given northCase, southCase, and meridFn.
func ElimSuspension(A, motive, northCase, southCase, meridFn, target CubicalTerm) CubicalTerm {
	sp := SuspensionSpan(A)
	var leftFn, rightFn CubicalTerm
	// Use UnitElim for dependent motives so u : 1 reduces strictly to star at North/South!
	mTy, err := CubicalInfer(NewCubicalContext(), motive)
	if err == nil && CubicalNormalize(NewCubicalContext(), mTy).Kind == CubicalKindUniverse {
		leftFn = CubicalLam("_", CubicalUnit(), northCase)
		rightFn = CubicalLam("_", CubicalUnit(), southCase)
	} else {
		uL := freshCubicalName("u_nl", map[string]bool{})
		uR := freshCubicalName("u_sr", map[string]bool{uL: true})
		leftMotive := CubicalLam(uL, CubicalUnit(), CubicalApp(motive, PushInl(CubicalVar(uL))))
		rightMotive := CubicalLam(uR, CubicalUnit(), CubicalApp(motive, PushInr(CubicalVar(uR))))
		leftFn = CubicalLam(uL, CubicalUnit(), CubicalUnitElim(leftMotive, northCase, CubicalVar(uL)))
		rightFn = CubicalLam(uR, CubicalUnit(), CubicalUnitElim(rightMotive, southCase, CubicalVar(uR)))
	}
	return ElimPushout(sp, motive, leftFn, rightFn, meridFn, target)
}

// SuspensionBoolFundamentalLoop returns merid(true) . merid(false)^{-1} : Path_{\Sigma Bool}(North, North).
func SuspensionBoolFundamentalLoop() CubicalTerm {
	susp2 := SuspensionType(CubicalBool())
	mTrue := Merid(CubicalTrue(), CubicalBool())
	mFalse := Merid(CubicalFalse(), CubicalBool())
	return CubicalCompPath(susp2, North(), South(), North(), mTrue, CubicalSym(mFalse))
}

// SuspensionBoolToS1 constructs the forward equivalence map \Phi : \Sigma Bool -> S^1 sending:
//   - North        |-> base
//   - South        |-> base
//   - merid(true)  |-> loop
//   - merid(false) |-> refl(base)
// so that merid(true) . merid(false)^{-1} |-> loop!
func SuspensionBoolToS1() CubicalTerm {
	s1 := CubicalS1Type()
	base := CubicalS1Base()
	loop := CubicalS1LoopPath()
	loopTy := CubicalPath(s1, base, base)

	meridFn := CubicalLam("b_m2", CubicalBool(),
		CubicalBoolElim(
			CubicalLam("_", CubicalBool(), loopTy),
			loop,
			CubicalRefl(base),
			CubicalVar("b_m2"),
		),
	)
	return CubicalLam("x_sb", SuspensionType(CubicalBool()),
		ElimSuspension(CubicalBool(), s1, base, base, meridFn, CubicalVar("x_sb")),
	)
}

// S1ToSuspensionBool constructs the inverse equivalence map \Psi : S^1 -> \Sigma Bool sending:
//   - base |-> North
//   - loop |-> merid(true) . merid(false)^{-1}
func S1ToSuspensionBool() CubicalTerm {
	susp2 := SuspensionType(CubicalBool())
	motive := CubicalLam("_", CubicalS1Type(), susp2)
	return CubicalLam("y_s1", CubicalS1Type(),
		CubicalS1Elim(motive, North(), SuspensionBoolFundamentalLoop(), CubicalVar("y_s1")),
	)
}

// SuspensionBoolS1Equiv constructs the full machine-checked homotopy equivalence \Sigma Bool ≃ S^1
// with constructive section Pi (y : S^1). Path S^1 (\Phi(\Psi(y))) y and retraction
// Pi (x : \Sigma Bool). Path (\Sigma Bool) (\Psi(\Phi(x))) x proved via ElimPushout, De Morgan
// meet connections, and Kan open-box filling (CubicalCompFill)!
func SuspensionBoolS1Equiv() CubicalEquiv {
	susp2 := SuspensionType(CubicalBool())
	s1 := CubicalS1Type()
	fwd := SuspensionBoolToS1()
	inv := S1ToSuspensionBool()

	// 1. Section: Pi (y : S^1). Path S^1 (fwd(inv(y))) y
	// Because fwd(inv(base)) === base and fwd(inv(S1Loop(i))) === (loop . refl(base)) @ i === S1Loop(i),
	// <i> refl(S1Loop(i)) inhabits PathP(<i> Path S^1 (fwd(inv(S1Loop(i)))) (S1Loop(i)), refl(base), refl(base))!
	secMotive := CubicalLam("y_sec", s1,
		CubicalPath(s1, CubicalApp(fwd, CubicalApp(inv, CubicalVar("y_sec"))), CubicalVar("y_sec")),
	)
	secLoop := CubicalPathLam("i_sec", CubicalRefl(CubicalS1Loop(IntervalVar("i_sec"))))
	section := CubicalLam("y_sec", s1,
		CubicalS1Elim(secMotive, CubicalRefl(CubicalS1Base()), secLoop, CubicalVar("y_sec")),
	)

	// 2. Retraction: Pi (x : \Sigma Bool). Path (\Sigma Bool) (inv(fwd(x))) x
	//   - On North: refl(North) : Path (\Sigma Bool) North North
	//   - On South: Merid(false) : Path (\Sigma Bool) North South
	//   - On Merid(false) @ i: inv(fwd(Merid(false) @ i)) === North, filled by connection <i> <j> Merid(false) @ (i /\ j)!
	//   - On Merid(true) @ i:  inv(fwd(Merid(true) @ i)) === (Merid(true) . sym(Merid(false))) @ i,
	//     filled by Kan open-box filler <i> <j> CompFill(\Sigma 2, North, South, North, Merid(true), sym(Merid(false)), i, 1 - j)!
	mTrue := Merid(CubicalTrue(), CubicalBool())
	mFalse := Merid(CubicalFalse(), CubicalBool())
	retMotive := CubicalLam("x_ret", susp2,
		CubicalPath(susp2, CubicalApp(inv, CubicalApp(fwd, CubicalVar("x_ret"))), CubicalVar("x_ret")),
	)

	glueMotive := CubicalLam("b_rg", CubicalBool(),
		CubicalPathP(
			"i_rg",
			CubicalApp(retMotive, PushGlueAt(SuspensionSpan(CubicalBool()), CubicalVar("b_rg"), IntervalVar("i_rg"))),
			CubicalRefl(North()),
			mFalse,
		),
	)
	onTrueSquare := CubicalPathLam("i_rt",
		CubicalPathLam("j_rt",
			CubicalCompFill(
				susp2,
				North(),
				South(),
				North(),
				mTrue,
				CubicalSym(mFalse),
				IntervalVar("i_rt"),
				IntervalNeg(IntervalVar("j_rt")),
			),
		),
	)
	onFalseSquare := CubicalPathLam("i_rf",
		CubicalPathLam("j_rf",
			CubicalPathApp(mFalse, IntervalMeet(IntervalVar("i_rf"), IntervalVar("j_rf"))),
		),
	)
	retGlue := CubicalLam("b_rg", CubicalBool(),
		CubicalBoolElim(glueMotive, onTrueSquare, onFalseSquare, CubicalVar("b_rg")),
	)
	retract := CubicalLam("x_ret", susp2,
		ElimSuspension(CubicalBool(), retMotive, CubicalRefl(North()), mFalse, retGlue, CubicalVar("x_ret")),
	)

	return CubicalEquiv{
		Dom:     susp2,
		Cod:     s1,
		Forward: fwd,
		Inverse: inv,
		Section: section,
		Retract: retract,
	}
}

// --- 2. Higher Inductive 2-Torus T^2, \pi_1(T^2) ≅ Z x Z & Wedge S^1 \vee S^1 Separation ---

// TorusType returns the Higher Inductive 2-Torus type T^2 : U_0.
func TorusType() CubicalTerm { return CubicalTerm{Kind: CubicalKindTorus} }

// TorusBase returns the basepoint constructor TorusBase : T^2.
func TorusBase() CubicalTerm { return CubicalTerm{Kind: CubicalKindTorusBase} }

// TorusLoopPAt returns the interval-applied meridian 1-cell point TorusLoopPAt(r) : T^2
// reducing judgmentally to TorusBase at r=0 and r=1.
func TorusLoopPAt(r IntervalExpr) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindTorusLoopP, Interval: boxInterval(r)}
}

// TorusLoopQAt returns the interval-applied longitude 1-cell point TorusLoopQAt(r) : T^2
// reducing judgmentally to TorusBase at r=0 and r=1.
func TorusLoopQAt(r IntervalExpr) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindTorusLoopQ, Interval: boxInterval(r)}
}

// LoopP returns the first fundamental 1-loop <i> TorusLoopPAt(i) : Path(T^2, TorusBase, TorusBase).
func LoopP() CubicalTerm {
	return CubicalPathLam("i_tp", TorusLoopPAt(IntervalVar("i_tp")))
}

// LoopQ returns the second fundamental 1-loop <i> TorusLoopQAt(i) : Path(T^2, TorusBase, TorusBase).
func LoopQ() CubicalTerm {
	return CubicalPathLam("i_tq", TorusLoopQAt(IntervalVar("i_tq")))
}

// CompTorusLoops composes two closed loops p, q : Path(T^2, TorusBase, TorusBase) via Kan CompPath.
func CompTorusLoops(p, q CubicalTerm) CubicalTerm {
	return CubicalCompPath(TorusType(), TorusBase(), TorusBase(), TorusBase(), p, q)
}

// TorusSurfAt returns the 2-cell surface square point TorusSurfAt(r, s) : T^2 for (r, s) in I x I:
//   - s = 0 -> TorusBase
//   - s = 1 -> TorusBase
//   - r = 0 -> (Comp LoopP LoopQ) @ s
//   - r = 1 -> (Comp LoopQ LoopP) @ s
func TorusSurfAt(r, s IntervalExpr) CubicalTerm {
	return CubicalTerm{
		Kind:      CubicalKindTorusSurf,
		Interval:  boxInterval(r),
		Interval2: boxInterval(s),
	}
}

// TorusSurf returns the 2-dimensional commutativity surface 2-cell
// <r> <s> TorusSurfAt(r, s) : Path (Path T^2 TorusBase TorusBase) (Comp LoopP LoopQ) (Comp LoopQ LoopP).
func TorusSurf() CubicalTerm {
	return CubicalPathLam("i_tsurf",
		CubicalPathLam("j_tsurf",
			TorusSurfAt(IntervalVar("i_tsurf"), IntervalVar("j_tsurf")),
		),
	)
}

// ElimTorus constructs the dependent or non-dependent 2-Torus eliminator:
//   - TorusBase          |-> baseCase
//   - TorusLoopPAt(r)    |-> loopPCase @ r
//   - TorusLoopQAt(r)    |-> loopQCase @ r
//   - TorusSurfAt(r, s)  |-> (surfCase @ r) @ s
func ElimTorus(motive, baseCase, loopPCase, loopQCase, surfCase, target CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindTorusElim,
		T1:   boxCubical(motive),
		T2:   boxCubical(baseCase),
		T3:   boxCubical(loopPCase),
		T4:   boxCubical(loopQCase),
		T5:   boxCubical(surfCase),
		T6:   boxCubical(target),
	}
}

func packEquivData(e CubicalEquiv) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindEquivData,
		T1:   boxCubical(e.Dom),
		T2:   boxCubical(e.Cod),
		T3:   boxCubical(e.Forward),
		T4:   boxCubical(e.Inverse),
		T5:   boxCubical(e.Section),
		T6:   boxCubical(e.Retract),
	}
}

func unpackEquivData(t CubicalTerm) (CubicalEquiv, bool) {
	if t.Kind != CubicalKindEquivData || t.T1 == nil || t.T2 == nil ||
		t.T3 == nil || t.T4 == nil || t.T5 == nil || t.T6 == nil {
		return CubicalEquiv{}, false
	}
	return CubicalEquiv{
		Dom:     *t.T1,
		Cod:     *t.T2,
		Forward: *t.T3,
		Inverse: *t.T4,
		Section: *t.T5,
		Retract: *t.T6,
	}, true
}

// UACommute2Cell constructs the univalence commutation 2-cell
// Path (Path U_k A A) (Comp ua(eP) ua(eQ)) (Comp ua(eQ) ua(eP))
// whenever eP, eQ, eBoth : A ≃ A are verified equivalences satisfying eQ o eP === eBoth === eP o eQ.
// Non-commuting equivalences fail closed with ErrCubicalBoundaryMismatch during typechecking!
func UACommute2Cell(A CubicalTerm, eP, eQ, eBoth CubicalEquiv) CubicalTerm {
	edP := packEquivData(eP)
	edQ := packEquivData(eQ)
	edB := packEquivData(eBoth)
	return CubicalPathLam("i_uac",
		CubicalPathLam("j_uac",
			CubicalTerm{
				Kind:      CubicalKindUACommuteAt,
				Interval:  boxInterval(IntervalVar("i_uac")),
				Interval2: boxInterval(IntervalVar("j_uac")),
				T1:        boxCubical(A),
				T2:        boxCubical(edP),
				T3:        boxCubical(edQ),
				T4:        boxCubical(edB),
			},
		),
	)
}

// ShiftFirstIntEquiv constructs <m, n> |-> <m + 1, n> : (Int x Int) ≃ (Int x Int).
func ShiftFirstIntEquiv() CubicalEquiv {
	zxz := CubicalProd(CubicalInt(), CubicalInt())
	succEq := SuccIntEquiv()
	fwd := CubicalLam("p_sf", zxz,
		CubicalPair(CubicalApp(succEq.Forward, CubicalFst(CubicalVar("p_sf"))), CubicalSnd(CubicalVar("p_sf")), zxz),
	)
	inv := CubicalLam("p_sf", zxz,
		CubicalPair(CubicalApp(succEq.Inverse, CubicalFst(CubicalVar("p_sf"))), CubicalSnd(CubicalVar("p_sf")), zxz),
	)
	sec := CubicalLam("p_sf", zxz,
		CubicalPathLam("i_sf",
			CubicalPair(
				CubicalPathApp(CubicalApp(succEq.Section, CubicalFst(CubicalVar("p_sf"))), IntervalVar("i_sf")),
				CubicalSnd(CubicalVar("p_sf")),
				zxz,
			),
		),
	)
	ret := CubicalLam("p_sf", zxz,
		CubicalPathLam("i_sf",
			CubicalPair(
				CubicalPathApp(CubicalApp(succEq.Retract, CubicalFst(CubicalVar("p_sf"))), IntervalVar("i_sf")),
				CubicalSnd(CubicalVar("p_sf")),
				zxz,
			),
		),
	)
	return CubicalEquiv{Dom: zxz, Cod: zxz, Forward: fwd, Inverse: inv, Section: sec, Retract: ret}
}

// ShiftSecondIntEquiv constructs <m, n> |-> <m, n + 1> : (Int x Int) ≃ (Int x Int).
func ShiftSecondIntEquiv() CubicalEquiv {
	zxz := CubicalProd(CubicalInt(), CubicalInt())
	succEq := SuccIntEquiv()
	fwd := CubicalLam("p_ss", zxz,
		CubicalPair(CubicalFst(CubicalVar("p_ss")), CubicalApp(succEq.Forward, CubicalSnd(CubicalVar("p_ss"))), zxz),
	)
	inv := CubicalLam("p_ss", zxz,
		CubicalPair(CubicalFst(CubicalVar("p_ss")), CubicalApp(succEq.Inverse, CubicalSnd(CubicalVar("p_ss"))), zxz),
	)
	sec := CubicalLam("p_ss", zxz,
		CubicalPathLam("i_ss",
			CubicalPair(
				CubicalFst(CubicalVar("p_ss")),
				CubicalPathApp(CubicalApp(succEq.Section, CubicalSnd(CubicalVar("p_ss"))), IntervalVar("i_ss")),
				zxz,
			),
		),
	)
	ret := CubicalLam("p_ss", zxz,
		CubicalPathLam("i_ss",
			CubicalPair(
				CubicalFst(CubicalVar("p_ss")),
				CubicalPathApp(CubicalApp(succEq.Retract, CubicalSnd(CubicalVar("p_ss"))), IntervalVar("i_ss")),
				zxz,
			),
		),
	)
	return CubicalEquiv{Dom: zxz, Cod: zxz, Forward: fwd, Inverse: inv, Section: sec, Retract: ret}
}

// ShiftBothIntEquiv constructs <m, n> |-> <m + 1, n + 1> : (Int x Int) ≃ (Int x Int),
// which equals BOTH ShiftSecond o ShiftFirst AND ShiftFirst o ShiftSecond judgmentally!
func ShiftBothIntEquiv() CubicalEquiv {
	zxz := CubicalProd(CubicalInt(), CubicalInt())
	succEq := SuccIntEquiv()
	fwd := CubicalLam("p_sb", zxz,
		CubicalPair(
			CubicalApp(succEq.Forward, CubicalFst(CubicalVar("p_sb"))),
			CubicalApp(succEq.Forward, CubicalSnd(CubicalVar("p_sb"))),
			zxz,
		),
	)
	inv := CubicalLam("p_sb", zxz,
		CubicalPair(
			CubicalApp(succEq.Inverse, CubicalFst(CubicalVar("p_sb"))),
			CubicalApp(succEq.Inverse, CubicalSnd(CubicalVar("p_sb"))),
			zxz,
		),
	)
	sec := CubicalLam("p_sb", zxz,
		CubicalPathLam("i_sb",
			CubicalPair(
				CubicalPathApp(CubicalApp(succEq.Section, CubicalFst(CubicalVar("p_sb"))), IntervalVar("i_sb")),
				CubicalPathApp(CubicalApp(succEq.Section, CubicalSnd(CubicalVar("p_sb"))), IntervalVar("i_sb")),
				zxz,
			),
		),
	)
	ret := CubicalLam("p_sb", zxz,
		CubicalPathLam("i_sb",
			CubicalPair(
				CubicalPathApp(CubicalApp(succEq.Retract, CubicalFst(CubicalVar("p_sb"))), IntervalVar("i_sb")),
				CubicalPathApp(CubicalApp(succEq.Retract, CubicalSnd(CubicalVar("p_sb"))), IntervalVar("i_sb")),
				zxz,
			),
		),
	)
	return CubicalEquiv{Dom: zxz, Cod: zxz, Forward: fwd, Inverse: inv, Section: sec, Retract: ret}
}

// TorusCoverTerm constructs the universal covering family Cover_{T^2} : T^2 -> U_0 sending:
//   - TorusBase  |-> Int x Int
//   - LoopP      |-> ua(ShiftFirstIntEquiv)
//   - LoopQ      |-> ua(ShiftSecondIntEquiv)
//   - TorusSurf  |-> UACommute2Cell(Int x Int, ShiftFirstIntEquiv, ShiftSecondIntEquiv, ShiftBothIntEquiv)
func TorusCoverTerm() CubicalTerm {
	zxz := CubicalProd(CubicalInt(), CubicalInt())
	eP := ShiftFirstIntEquiv()
	eQ := ShiftSecondIntEquiv()
	eBoth := ShiftBothIntEquiv()
	uaP := CubicalUA(zxz, zxz, eP)
	uaQ := CubicalUA(zxz, zxz, eQ)
	surfUA := UACommute2Cell(zxz, eP, eQ, eBoth)
	return CubicalLam("x_t2", TorusType(),
		ElimTorus(CubicalUniverse(0), zxz, uaP, uaQ, surfUA, CubicalVar("x_t2")),
	)
}

// DecodeTorusWinding maps (dp, dq) in Z x Z to the canonical loop LoopP^{dp} . LoopQ^{dq} : Path(T^2, TorusBase, TorusBase).
func DecodeTorusWinding(dp, dq int) CubicalTerm {
	iter := func(gen CubicalTerm, k int) CubicalTerm {
		if k == 0 {
			return CubicalRefl(TorusBase())
		}
		step := gen
		cnt := k
		if k < 0 {
			step = CubicalSym(gen)
			cnt = -k
		}
		acc := step
		for i := 1; i < cnt; i++ {
			acc = CompTorusLoops(acc, step)
		}
		return acc
	}
	pPart := iter(LoopP(), dp)
	qPart := iter(LoopQ(), dq)
	if dp == 0 {
		return qPart
	}
	if dq == 0 {
		return pPart
	}
	return CompTorusLoops(pPart, qPart)
}

// TorusFundamentalGroupResult captures exact encode-decode (\Delta p, \Delta q) in Z x Z for a closed loop on T^2.
type TorusFundamentalGroupResult struct {
	DeltaP                int         `json:"delta_p"`
	DeltaQ                int         `json:"delta_q"`
	EncodedPairTerm       CubicalTerm `json:"encoded_pair_term"`
	DecodedCanonicalLoop  CubicalTerm `json:"decoded_canonical_loop"`
	RoundTripEncodeVerify bool        `json:"round_trip_encode_verify"`
}

// EncodeTorusLoop transports <0, 0> : Int x Int along <i_enc> TorusCoverTerm()(loopExpr @ i_enc)
// via computational univalence to extract exact (\Delta p, \Delta q) in Z x Z.
func EncodeTorusLoop(loopExpr CubicalTerm) (int, int, CubicalTerm, error) {
	ctx := NewCubicalContext()
	loopTy := CubicalPath(TorusType(), TorusBase(), TorusBase())
	if err := CubicalCheck(ctx, loopExpr, loopTy); err != nil {
		return 0, 0, CubicalTerm{}, fmt.Errorf("loopExpr is not a valid Path(T^2, TorusBase, TorusBase): %w", err)
	}
	zxz := CubicalProd(CubicalInt(), CubicalInt())
	zeroPair := CubicalPair(CubicalIntLit(0), CubicalIntLit(0), zxz)
	cover := TorusCoverTerm()

	avoid := make(map[string]bool)
	collectFreeIntervalVars(&loopExpr, avoid)
	ivar := freshCubicalName("i_t2enc", avoid)

	tr := CubicalTransp(
		ivar,
		CubicalApp(cover, CubicalPathApp(loopExpr, IntervalVar(ivar))),
		IntervalZero(),
		zeroPair,
	)
	if err := CubicalCheck(ctx, tr, zxz); err != nil {
		return 0, 0, CubicalTerm{}, fmt.Errorf("torus cover transport failed typecheck: %w", err)
	}
	nf := CubicalNormalize(ctx, tr)
	fstNF := CubicalNormalize(ctx, CubicalFst(nf))
	sndNF := CubicalNormalize(ctx, CubicalSnd(nf))
	dp, okP := DecodeCubicalInt(fstNF)
	dq, okQ := DecodeCubicalInt(sndNF)
	if !okP || !okQ {
		return 0, 0, nf, fmt.Errorf("%w: torus winding transport did not normalize to Int x Int: %+v", ErrCubicalTypeMismatch, nf)
	}
	return dp, dq, nf, nil
}

// EncodeDecodeTorusFundamentalGroup executes the constructive HoTT encode-decode loop invariant for \pi_1(T^2) ≅ Z x Z:
//  1. Machine-checks loopExpr : Path(T^2, TorusBase, TorusBase).
//  2. Computes Encode(loopExpr) = (\Delta p, \Delta q) in Z x Z via computational univalence over TorusCoverTerm.
//  3. Synthesizes Decode(\Delta p, \Delta q) = LoopP^{\Delta p} . LoopQ^{\Delta q} and verifies Encode(Decode(\Delta p, \Delta q)) == (\Delta p, \Delta q).
func EncodeDecodeTorusFundamentalGroup(loopExpr CubicalTerm) (*TorusFundamentalGroupResult, error) {
	dp, dq, pairNF, err := EncodeTorusLoop(loopExpr)
	if err != nil {
		return nil, err
	}
	decoded := DecodeTorusWinding(dp, dq)
	rtP, rtQ, _, err := EncodeTorusLoop(decoded)
	if err != nil {
		return nil, err
	}
	return &TorusFundamentalGroupResult{
		DeltaP:                dp,
		DeltaQ:                dq,
		EncodedPairTerm:       pairNF,
		DecodedCanonicalLoop:  decoded,
		RoundTripEncodeVerify: rtP == dp && rtQ == dq,
	}, nil
}

// --- Figure-Eight Wedge S^1 \vee S^1 = Pushout(1 -> S^1, 1 -> S^1) (Non-Abelian Separation vs T^2) ---

// WedgeS1S1Span returns the homotopy pushout span S^1 <--base-- 1 --base--> S^1 for the figure-eight wedge S^1 \vee S^1.
func WedgeS1S1Span() PushoutSpan {
	constBase := CubicalLam("_", CubicalUnit(), CubicalS1Base())
	return NewPushoutSpan(CubicalUnit(), CubicalS1Type(), CubicalS1Type(), constBase, constBase)
}

// WedgeS1S1Type returns the figure-eight wedge type S^1 \vee S^1 := Pushout(1 -> S^1, 1 -> S^1).
func WedgeS1S1Type() CubicalTerm {
	return PushoutType(WedgeS1S1Span())
}

// WedgeBase returns the canonical basepoint PushInl(base) : S^1 \vee S^1.
func WedgeBase() CubicalTerm {
	return PushInl(CubicalS1Base())
}

// WedgeLoopA returns the left circle generator a := <i> PushInl(S1Loop(i)) : Path(S^1 \vee S^1, WedgeBase, WedgeBase).
func WedgeLoopA() CubicalTerm {
	return CubicalPathLam("i_wa", PushInl(CubicalS1Loop(IntervalVar("i_wa"))))
}

// WedgeLoopB returns the right circle generator b := glue(star) . (<i> PushInr(S1Loop(i))) . glue(star)^{-1}
// based at WedgeBase = PushInl(base).
func WedgeLoopB() CubicalTerm {
	sp := WedgeS1S1Span()
	wTy := WedgeS1S1Type()
	x0 := PushInl(CubicalS1Base())
	y0 := PushInr(CubicalS1Base())
	g0 := PushGlue(CubicalStar(), sp)
	inrLoop := CubicalPathLam("i_wb", PushInr(CubicalS1Loop(IntervalVar("i_wb"))))
	tail := CubicalCompPath(wTy, y0, y0, x0, inrLoop, CubicalSym(g0))
	return CubicalCompPath(wTy, x0, y0, x0, g0, tail)
}

// FlipFirstBoolPairEquiv constructs <u, v> |-> <not(u), v> : (Bool x Bool) ≃ (Bool x Bool),
// which does NOT commute with SigmaSwapEquiv(Bool, Bool) (<u, v> |-> <v, u>), generating D_4 monodromy!
func FlipFirstBoolPairEquiv() CubicalEquiv {
	bxb := CubicalProd(CubicalBool(), CubicalBool())
	notEq := BoolNotEquiv()
	fwd := CubicalLam("p_fb", bxb,
		CubicalPair(CubicalApp(notEq.Forward, CubicalFst(CubicalVar("p_fb"))), CubicalSnd(CubicalVar("p_fb")), bxb),
	)
	sec := CubicalLam("p_fb", bxb,
		CubicalPathLam("i_fb",
			CubicalPair(
				CubicalPathApp(CubicalApp(notEq.Section, CubicalFst(CubicalVar("p_fb"))), IntervalVar("i_fb")),
				CubicalSnd(CubicalVar("p_fb")),
				bxb,
			),
		),
	)
	return CubicalEquiv{Dom: bxb, Cod: bxb, Forward: fwd, Inverse: fwd, Section: sec, Retract: sec}
}

// WedgeNonAbelianCoverTerm constructs the non-abelian dihedral D_4 covering family P_{wedge} : S^1 \vee S^1 -> U_0
// via ElimPushout, mapping generator a to ua(SigmaSwapEquiv) and generator b to ua(FlipFirstBoolPairEquiv).
func WedgeNonAbelianCoverTerm() CubicalTerm {
	bxb := CubicalProd(CubicalBool(), CubicalBool())
	sigmaA := SigmaSwapEquiv(CubicalBool(), CubicalBool())
	sigmaB := FlipFirstBoolPairEquiv()
	uaA := CubicalUA(bxb, bxb, sigmaA)
	uaB := CubicalUA(bxb, bxb, sigmaB)

	s1 := CubicalS1Type()
	u0 := CubicalUniverse(0)
	s1Motive := CubicalLam("_", s1, u0)

	leftFn := CubicalLam("x_wl", s1, CubicalS1Elim(s1Motive, bxb, uaA, CubicalVar("x_wl")))
	rightFn := CubicalLam("y_wr", s1, CubicalS1Elim(s1Motive, bxb, uaB, CubicalVar("y_wr")))
	glueFn := CubicalLam("_", CubicalUnit(), CubicalRefl(bxb))

	return CubicalLam("w_pt", WedgeS1S1Type(),
		ElimPushout(WedgeS1S1Span(), u0, leftFn, rightFn, glueFn, CubicalVar("w_pt")),
	)
}

// FreeGroupGen represents a signed generator (+a, -a, +b, -b) in the free group F_2 = <a, b>.
type FreeGroupGen string

const (
	GenPosA FreeGroupGen = "+a"
	GenNegA FreeGroupGen = "-a"
	GenPosB FreeGroupGen = "+b"
	GenNegB FreeGroupGen = "-b"
)

func inverseFreeGen(g FreeGroupGen) FreeGroupGen {
	switch g {
	case GenPosA:
		return GenNegA
	case GenNegA:
		return GenPosA
	case GenPosB:
		return GenNegB
	case GenNegB:
		return GenPosB
	default:
		return g
	}
}

// ReduceFreeGroupWord performs exact Nielsen-Schreier free-group cancellation in F_2 = \pi_1(S^1 \vee S^1)
// WITHOUT abelianizing (so [+a, +b] and [+b, +a] remain distinct reduced words!).
func ReduceFreeGroupWord(word []FreeGroupGen) []FreeGroupGen {
	var stack []FreeGroupGen
	for _, g := range word {
		if len(stack) > 0 && stack[len(stack)-1] == inverseFreeGen(g) {
			stack = stack[:len(stack)-1]
		} else {
			stack = append(stack, g)
		}
	}
	return stack
}

// TorusVsWedgeCoherenceReport summarizes the 2-cell commutation separation between T^2 and S^1 \vee S^1.
type TorusVsWedgeCoherenceReport struct {
	TorusSurfTypechecked            bool           `json:"torus_surf_typechecked"`
	TorusPQWinding                  [2]int         `json:"torus_pq_winding"`
	TorusQPWinding                  [2]int         `json:"torus_qp_winding"`
	TorusCommutatorWinding          [2]int         `json:"torus_commutator_winding"`
	TorusSurfSliceEncodeConstantOK  bool           `json:"torus_surf_slice_encode_constant_ok"`
	WedgeABMonodromyImage           [2]bool        `json:"wedge_ab_monodromy_image"`
	WedgeBAMonodromyImage           [2]bool        `json:"wedge_ba_monodromy_image"`
	WedgeNonAbelianSeparated        bool           `json:"wedge_non_abelian_separated"`
	WedgeReducedAB                  []FreeGroupGen `json:"wedge_reduced_ab"`
	WedgeReducedBA                  []FreeGroupGen `json:"wedge_reduced_ba"`
	WedgeCommutatorReducedLen       int            `json:"wedge_commutator_reduced_len"`
	NonCommutingTorusCoverRejected  bool           `json:"non_commuting_torus_cover_rejected"`
}

// VerifyTorusVsFigureEightWedge proves BOTH:
//  1. On T^2: TorusSurf : Path (Comp LoopP LoopQ) (Comp LoopQ LoopP) typechecks, Encode(LoopP . LoopQ) == (1, 1) == Encode(LoopQ . LoopP),
//     <r> Encode(TorusSurf @ r) === refl(<1, 1>), and the commutator LoopP . LoopQ . LoopP^{-1} . LoopQ^{-1} encodes to (0, 0).
//  2. On S^1 \vee S^1 (pushout over 1 WITHOUT TorusSurf): the D_4 covering family P_{wedge} : S^1 \vee S^1 -> U_0
//     transports <true, true> to <false, true> along a.b vs <true, false> along b.a (proving ab != ba in \pi_1(S^1 \vee S^1)),
//     while attempting to lift the same non-commuting D_4 equivalences to T^2 fails closed with ErrCubicalBoundaryMismatch!
func VerifyTorusVsFigureEightWedge() (*TorusVsWedgeCoherenceReport, error) {
	ctx := NewCubicalContext()
	rep := &TorusVsWedgeCoherenceReport{}

	// 1. TorusSurf 2-cell check & Torus encode-decode invariance
	pq := CompTorusLoops(LoopP(), LoopQ())
	qp := CompTorusLoops(LoopQ(), LoopP())
	surfTy := CubicalPath(CubicalPath(TorusType(), TorusBase(), TorusBase()), pq, qp)
	if err := CubicalCheck(ctx, TorusSurf(), surfTy); err != nil {
		return nil, fmt.Errorf("TorusSurf typecheck failed: %w", err)
	}
	rep.TorusSurfTypechecked = true

	resPQ, err := EncodeDecodeTorusFundamentalGroup(pq)
	if err != nil || !resPQ.RoundTripEncodeVerify {
		return nil, fmt.Errorf("EncodeDecode(LoopP . LoopQ) failed: %v", err)
	}
	resQP, err := EncodeDecodeTorusFundamentalGroup(qp)
	if err != nil || !resQP.RoundTripEncodeVerify {
		return nil, fmt.Errorf("EncodeDecode(LoopQ . LoopP) failed: %v", err)
	}
	commutator := CompTorusLoops(pq, CompTorusLoops(CubicalSym(LoopP()), CubicalSym(LoopQ())))
	resComm, err := EncodeDecodeTorusFundamentalGroup(commutator)
	if err != nil || !resComm.RoundTripEncodeVerify {
		return nil, fmt.Errorf("EncodeDecode([LoopP, LoopQ]) failed: %v", err)
	}
	rep.TorusPQWinding = [2]int{resPQ.DeltaP, resPQ.DeltaQ}
	rep.TorusQPWinding = [2]int{resQP.DeltaP, resQP.DeltaQ}
	rep.TorusCommutatorWinding = [2]int{resComm.DeltaP, resComm.DeltaQ}

	// Verify 2-cell invariance <r> Encode(TorusSurf @ r) === refl(<1, 1>) in open interval context r : I!
	zxz := CubicalProd(CubicalInt(), CubicalInt())
	zeroPair := CubicalPair(CubicalIntLit(0), CubicalIntLit(0), zxz)
	oneOnePair := CubicalPair(CubicalIntLit(1), CubicalIntLit(1), zxz)
	cover := TorusCoverTerm()
	if err := CubicalCheck(ctx, cover, CubicalArrow(TorusType(), CubicalUniverse(0))); err != nil {
		return nil, fmt.Errorf("TorusCoverTerm typecheck failed: %w", err)
	}
	encodeSurfPath := CubicalPathLam("r_coh",
		CubicalTransp(
			"s_coh",
			CubicalApp(cover, TorusSurfAt(IntervalVar("r_coh"), IntervalVar("s_coh"))),
			IntervalZero(),
			zeroPair,
		),
	)
	if err := CubicalCheck(ctx, encodeSurfPath, CubicalPath(zxz, oneOnePair, oneOnePair)); err != nil {
		return nil, fmt.Errorf("encode(TorusSurf) 2-cell invariance check failed: %w", err)
	}
	rep.TorusSurfSliceEncodeConstantOK = CubicalDefEq(ctx, encodeSurfPath, CubicalRefl(oneOnePair))

	// 2. Figure-Eight Wedge S^1 \vee S^1 non-abelian separation ab != ba
	wCover := WedgeNonAbelianCoverTerm()
	if err := CubicalCheck(ctx, wCover, CubicalArrow(WedgeS1S1Type(), CubicalUniverse(0))); err != nil {
		return nil, fmt.Errorf("WedgeNonAbelianCoverTerm typecheck failed: %w", err)
	}
	wTy := WedgeS1S1Type()
	wBase := WedgeBase()
	aLoop := WedgeLoopA()
	bLoop := WedgeLoopB()
	abLoop := CubicalCompPath(wTy, wBase, wBase, wBase, aLoop, bLoop)
	baLoop := CubicalCompPath(wTy, wBase, wBase, wBase, bLoop, aLoop)

	bxb := CubicalProd(CubicalBool(), CubicalBool())
	seed := CubicalPair(CubicalTrue(), CubicalTrue(), bxb)

	evalWedgeMonodromy := func(loop CubicalTerm) ([2]bool, error) {
		tr := CubicalTransp(
			"i_wm",
			CubicalApp(wCover, CubicalPathApp(loop, IntervalVar("i_wm"))),
			IntervalZero(),
			seed,
		)
		if err := CubicalCheck(ctx, tr, bxb); err != nil {
			return [2]bool{}, err
		}
		nf := CubicalNormalize(ctx, tr)
		b1, ok1 := DecodeCubicalBool(CubicalNormalize(ctx, CubicalFst(nf)))
		b2, ok2 := DecodeCubicalBool(CubicalNormalize(ctx, CubicalSnd(nf)))
		if !ok1 || !ok2 {
			return [2]bool{}, fmt.Errorf("wedge monodromy did not reduce to canonical Bool x Bool: %+v", nf)
		}
		return [2]bool{b1, b2}, nil
	}

	imgAB, err := evalWedgeMonodromy(abLoop)
	if err != nil {
		return nil, fmt.Errorf("wedge ab monodromy failed: %w", err)
	}
	imgBA, err := evalWedgeMonodromy(baLoop)
	if err != nil {
		return nil, fmt.Errorf("wedge ba monodromy failed: %w", err)
	}
	rep.WedgeABMonodromyImage = imgAB
	rep.WedgeBAMonodromyImage = imgBA
	rep.WedgeReducedAB = ReduceFreeGroupWord([]FreeGroupGen{GenPosA, GenPosB})
	rep.WedgeReducedBA = ReduceFreeGroupWord([]FreeGroupGen{GenPosB, GenPosA})
	rep.WedgeCommutatorReducedLen = len(ReduceFreeGroupWord([]FreeGroupGen{GenPosA, GenPosB, GenNegA, GenNegB}))
	rep.WedgeNonAbelianSeparated = (imgAB != imgBA) && (rep.WedgeCommutatorReducedLen == 4)

	// Attempting to pass non-commuting D_4 equivalences into UACommute2Cell MUST fail closed!
	sigmaA := SigmaSwapEquiv(CubicalBool(), CubicalBool())
	sigmaB := FlipFirstBoolPairEquiv()
	bogus2Cell := UACommute2Cell(bxb, sigmaA, sigmaB, sigmaA)
	if _, err := CubicalInfer(ctx, bogus2Cell); errors.Is(err, ErrCubicalBoundaryMismatch) {
		rep.NonCommutingTorusCoverRejected = true
	}

	return rep, nil
}

// --- 3. Kernel Normalization, Bidirectional Intro, Kan Transport, and Type-Inference Hooks ---

func extractNonDepMotiveCodomain(ctx CubicalContext, motive CubicalTerm) (CubicalTerm, bool) {
	mTy, err := CubicalInfer(ctx, motive)
	if err != nil {
		return CubicalTerm{}, false
	}
	mTyNF := CubicalNormalize(ctx, mTy)
	if mTyNF.Kind == CubicalKindUniverse {
		return CubicalNormalize(ctx, motive), true
	}
	mNF := CubicalNormalize(ctx, motive)
	if mNF.Kind == CubicalKindLam && mNF.T2 != nil {
		fv := make(map[string]bool)
		collectFreeTermVars(mNF.T2, fv)
		if mNF.Name == "" || mNF.Name == "_" || !fv[mNF.Name] {
			return *mNF.T2, true
		}
	}
	return CubicalTerm{}, false
}

func normalizePushoutAndTorusTransp(ctx CubicalContext, ivar string, line CubicalTerm, phi IntervalExpr, u0 CubicalTerm) (CubicalTerm, bool) {
	if !isIntervalZero(phi) {
		return CubicalTerm{}, false
	}
	if line.Kind == CubicalKindUACommuteAt && line.Interval != nil && line.Interval2 != nil &&
		line.T1 != nil && line.T4 != nil {
		eBoth, ok := unpackEquivData(*line.T4)
		if !ok {
			return CubicalTerm{}, false
		}
		fvMeta := make(map[string]bool)
		freeIntervalVarsInExpr(*line.Interval, fvMeta)
		collectFreeIntervalVars(line.T1, fvMeta)
		collectFreeIntervalVars(line.T4, fvMeta)
		if !fvMeta[ivar] {
			s := *line.Interval2
			s0 := substIntervalInInterval(s, ivar, IntervalZero())
			s1 := substIntervalInInterval(s, ivar, IntervalOne())
			if isIntervalZero(s0) && isIntervalOne(s1) {
				mapped := CubicalApp(eBoth.Forward, u0)
				return CubicalNormalize(ctx, CubicalTransp(ivar, *line.T1, phi, mapped)), true
			}
			if isIntervalOne(s0) && isIntervalZero(s1) {
				mapped := CubicalApp(eBoth.Inverse, u0)
				return CubicalNormalize(ctx, CubicalTransp(ivar, *line.T1, phi, mapped)), true
			}
		}
	}
	return CubicalTerm{}, false
}

func normalizePushoutAndTorus(ctx CubicalContext, t CubicalTerm) CubicalTerm {
	switch t.Kind {
	case CubicalKindTorus, CubicalKindTorusBase:
		return t

	case CubicalKindPushout:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil || t.T4 == nil || t.T5 == nil {
			return t
		}
		return PushoutType(PushoutSpan{
			C: CubicalNormalize(ctx, *t.T1),
			A: CubicalNormalize(ctx, *t.T2),
			B: CubicalNormalize(ctx, *t.T3),
			F: CubicalNormalize(ctx, *t.T4),
			G: CubicalNormalize(ctx, *t.T5),
		})

	case CubicalKindPushInl:
		if t.T1 == nil {
			return t
		}
		return PushInl(CubicalNormalize(ctx, *t.T1))

	case CubicalKindPushInr:
		if t.T1 == nil {
			return t
		}
		return PushInr(CubicalNormalize(ctx, *t.T1))

	case CubicalKindPushGlue:
		if t.T1 == nil {
			return t
		}
		return PushGlue(CubicalNormalize(ctx, *t.T1))

	case CubicalKindPushGlueAt:
		if t.Interval == nil || t.T1 == nil || t.T2 == nil {
			return t
		}
		r := *t.Interval
		sp, ok := unpackPushoutSpan(*t.T2)
		if !ok {
			return t
		}
		if isIntervalZero(r) {
			return CubicalNormalize(ctx, PushInl(CubicalApp(sp.F, *t.T1)))
		}
		if isIntervalOne(r) {
			return CubicalNormalize(ctx, PushInr(CubicalApp(sp.G, *t.T1)))
		}
		poNF := CubicalNormalize(ctx, *t.T2)
		spNF, okNF := unpackPushoutSpan(poNF)
		if !okNF {
			spNF = sp
		}
		return PushGlueAt(spNF, CubicalNormalize(ctx, *t.T1), r)

	case CubicalKindPushoutElim:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil || t.T4 == nil || t.T5 == nil || t.T6 == nil {
			return t
		}
		target := CubicalNormalize(ctx, *t.T6)
		// 1. Strict point computation rules:
		if target.Kind == CubicalKindPushInl && target.T1 != nil {
			return CubicalNormalize(ctx, CubicalApp(*t.T3, *target.T1))
		}
		if target.Kind == CubicalKindPushInr && target.T1 != nil {
			return CubicalNormalize(ctx, CubicalApp(*t.T4, *target.T1))
		}
		// 2. Path constructor computation rules:
		if target.Kind == CubicalKindPushGlueAt && target.Interval != nil && target.T1 != nil {
			return CubicalNormalize(ctx, CubicalPathApp(CubicalApp(*t.T5, *target.T1), *target.Interval))
		}
		if target.Kind == CubicalKindPathApp && target.Interval != nil &&
			target.T1 != nil && target.T1.Kind == CubicalKindPushGlue && target.T1.T1 != nil {
			r := *target.Interval
			cArg := *target.T1.T1
			if sp, ok := unpackPushoutSpan(*t.T1); ok {
				if isIntervalZero(r) {
					return CubicalNormalize(ctx, CubicalApp(*t.T3, CubicalApp(sp.F, cArg)))
				}
				if isIntervalOne(r) {
					return CubicalNormalize(ctx, CubicalApp(*t.T4, CubicalApp(sp.G, cArg)))
				}
			}
			return CubicalNormalize(ctx, CubicalPathApp(CubicalApp(*t.T5, cArg), r))
		}

		// 3. Functorial Kan CompPath preservation for non-dependent pushout recursion
		// (checked BEFORE normalizing leftFn/rightFn/glueFn so compound loop trees do not re-normalize unused branches at every node):
		if target.Kind == CubicalKindPathApp && target.Interval != nil &&
			target.T1 != nil && target.T1.Kind == CubicalKindCompPath {
			if spRaw, okRaw := unpackPushoutSpan(*t.T1); okRaw {
				if codTy, isNonDep := extractNonDepMotiveCodomain(ctx, *t.T2); isNonDep {
					comp := *target.T1
					r := *target.Interval
					avoid := make(map[string]bool)
					for k := range ctx.Intervals {
						avoid[k] = true
					}
					collectFreeIntervalVars(t.T1, avoid)
					collectFreeIntervalVars(t.T2, avoid)
					collectFreeIntervalVars(t.T3, avoid)
					collectFreeIntervalVars(t.T4, avoid)
					collectFreeIntervalVars(t.T5, avoid)
					collectFreeIntervalVars(&comp, avoid)
					freeIntervalVarsInExpr(r, avoid)
					jVar := freshCubicalName("j_poc", avoid)

					fx := CubicalNormalize(ctx, ElimPushout(spRaw, *t.T2, *t.T3, *t.T4, *t.T5, *comp.T2))
					fy := CubicalNormalize(ctx, ElimPushout(spRaw, *t.T2, *t.T3, *t.T4, *t.T5, *comp.T3))
					fz := CubicalNormalize(ctx, ElimPushout(spRaw, *t.T2, *t.T3, *t.T4, *t.T5, *comp.T4))
					apP := CubicalPathLam(jVar, ElimPushout(spRaw, *t.T2, *t.T3, *t.T4, *t.T5, CubicalPathApp(*comp.T5, IntervalVar(jVar))))
					apQ := CubicalPathLam(jVar, ElimPushout(spRaw, *t.T2, *t.T3, *t.T4, *t.T5, CubicalPathApp(*comp.T6, IntervalVar(jVar))))
					return CubicalNormalize(ctx, CubicalPathApp(CubicalCompPath(codTy, fx, fy, fz, apP, apQ), r))
				}
			}
		}

		poNF := CubicalNormalize(ctx, *t.T1)
		spNF, ok := unpackPushoutSpan(poNF)
		if !ok {
			return t
		}
		motive := CubicalNormalize(ctx, *t.T2)
		leftFn := CubicalNormalize(ctx, *t.T3)
		rightFn := CubicalNormalize(ctx, *t.T4)
		glueFn := CubicalNormalize(ctx, *t.T5)
		return ElimPushout(spNF, motive, leftFn, rightFn, glueFn, target)

	case CubicalKindCompFill:
		if t.Interval == nil || t.Interval2 == nil ||
			t.T1 == nil || t.T2 == nil || t.T3 == nil || t.T4 == nil || t.T5 == nil || t.T6 == nil {
			return t
		}
		r := *t.Interval
		s := *t.Interval2
		if isIntervalZero(s) {
			return CubicalNormalize(ctx, CubicalPathApp(*t.T5, r))
		}
		if isIntervalOne(s) {
			return CubicalNormalize(ctx, CubicalPathApp(CubicalCompPath(*t.T1, *t.T2, *t.T3, *t.T4, *t.T5, *t.T6), r))
		}
		if isIntervalZero(r) {
			return CubicalNormalize(ctx, *t.T2)
		}
		if isIntervalOne(r) {
			return CubicalNormalize(ctx, CubicalPathApp(*t.T6, s))
		}
		return CubicalCompFill(
			CubicalNormalize(ctx, *t.T1),
			CubicalNormalize(ctx, *t.T2),
			CubicalNormalize(ctx, *t.T3),
			CubicalNormalize(ctx, *t.T4),
			CubicalNormalize(ctx, *t.T5),
			CubicalNormalize(ctx, *t.T6),
			r, s,
		)

	case CubicalKindTorusLoopP:
		if t.Interval == nil {
			return t
		}
		r := *t.Interval
		if isIntervalZero(r) || isIntervalOne(r) {
			return TorusBase()
		}
		return TorusLoopPAt(r)

	case CubicalKindTorusLoopQ:
		if t.Interval == nil {
			return t
		}
		r := *t.Interval
		if isIntervalZero(r) || isIntervalOne(r) {
			return TorusBase()
		}
		return TorusLoopQAt(r)

	case CubicalKindTorusSurf:
		if t.Interval == nil || t.Interval2 == nil {
			return t
		}
		r := *t.Interval
		s := *t.Interval2
		if isIntervalZero(s) || isIntervalOne(s) {
			return TorusBase()
		}
		if isIntervalZero(r) {
			return CubicalNormalize(ctx, CubicalPathApp(CompTorusLoops(LoopP(), LoopQ()), s))
		}
		if isIntervalOne(r) {
			return CubicalNormalize(ctx, CubicalPathApp(CompTorusLoops(LoopQ(), LoopP()), s))
		}
		return TorusSurfAt(r, s)

	case CubicalKindTorusElim:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil || t.T4 == nil || t.T5 == nil || t.T6 == nil {
			return t
		}
		target := CubicalNormalize(ctx, *t.T6)
		if target.Kind == CubicalKindTorusBase {
			return CubicalNormalize(ctx, *t.T2)
		}
		if target.Kind == CubicalKindTorusLoopP && target.Interval != nil {
			return CubicalNormalize(ctx, CubicalPathApp(*t.T3, *target.Interval))
		}
		if target.Kind == CubicalKindTorusLoopQ && target.Interval != nil {
			return CubicalNormalize(ctx, CubicalPathApp(*t.T4, *target.Interval))
		}
		if target.Kind == CubicalKindTorusSurf && target.Interval != nil && target.Interval2 != nil {
			return CubicalNormalize(ctx, CubicalPathApp(CubicalPathApp(*t.T5, *target.Interval), *target.Interval2))
		}
		motive := CubicalNormalize(ctx, *t.T1)
		baseCase := CubicalNormalize(ctx, *t.T2)
		loopPCase := CubicalNormalize(ctx, *t.T3)
		loopQCase := CubicalNormalize(ctx, *t.T4)

		if target.Kind == CubicalKindPathApp && target.Interval != nil &&
			target.T1 != nil && target.T1.Kind == CubicalKindCompPath {
			if codTy, isNonDep := extractNonDepMotiveCodomain(ctx, motive); isNonDep {
				comp := *target.T1
				r := *target.Interval
				avoid := make(map[string]bool)
				for k := range ctx.Intervals {
					avoid[k] = true
				}
				collectFreeIntervalVars(&motive, avoid)
				collectFreeIntervalVars(&baseCase, avoid)
				collectFreeIntervalVars(&loopPCase, avoid)
				collectFreeIntervalVars(&loopQCase, avoid)
				collectFreeIntervalVars(t.T5, avoid)
				collectFreeIntervalVars(&comp, avoid)
				freeIntervalVarsInExpr(r, avoid)
				jVar := freshCubicalName("j_t2c", avoid)

				fx := CubicalNormalize(ctx, ElimTorus(motive, baseCase, loopPCase, loopQCase, *t.T5, *comp.T2))
				fy := CubicalNormalize(ctx, ElimTorus(motive, baseCase, loopPCase, loopQCase, *t.T5, *comp.T3))
				fz := CubicalNormalize(ctx, ElimTorus(motive, baseCase, loopPCase, loopQCase, *t.T5, *comp.T4))
				apP := CubicalPathLam(jVar, ElimTorus(motive, baseCase, loopPCase, loopQCase, *t.T5, CubicalPathApp(*comp.T5, IntervalVar(jVar))))
				apQ := CubicalPathLam(jVar, ElimTorus(motive, baseCase, loopPCase, loopQCase, *t.T5, CubicalPathApp(*comp.T6, IntervalVar(jVar))))
				return CubicalNormalize(ctx, CubicalPathApp(CubicalCompPath(codTy, fx, fy, fz, apP, apQ), r))
			}
		}

		surfCase := CubicalNormalize(ctx, *t.T5)
		return ElimTorus(motive, baseCase, loopPCase, loopQCase, surfCase, target)

	case CubicalKindEquivData:
		if e, ok := unpackEquivData(t); ok {
			return packEquivData(CubicalEquiv{
				Dom:     CubicalNormalize(ctx, e.Dom),
				Cod:     CubicalNormalize(ctx, e.Cod),
				Forward: CubicalNormalize(ctx, e.Forward),
				Inverse: CubicalNormalize(ctx, e.Inverse),
				Section: CubicalNormalize(ctx, e.Section),
				Retract: CubicalNormalize(ctx, e.Retract),
			})
		}
		return t

	case CubicalKindUACommuteAt:
		if t.Interval == nil || t.Interval2 == nil || t.T1 == nil || t.T2 == nil || t.T3 == nil || t.T4 == nil {
			return t
		}
		r := *t.Interval
		s := *t.Interval2
		A := CubicalNormalize(ctx, *t.T1)
		if isIntervalZero(s) || isIntervalOne(s) {
			return A
		}
		eP, okP := unpackEquivData(*t.T2)
		eQ, okQ := unpackEquivData(*t.T3)
		if !okP || !okQ {
			return t
		}
		if isIntervalZero(r) {
			lvl := 0
			if l, err := inferUniverseLevel(ctx, A); err == nil {
				lvl = l
			}
			uaP := CubicalUA(A, A, eP)
			uaQ := CubicalUA(A, A, eQ)
			return CubicalNormalize(ctx, CubicalPathApp(CubicalCompPath(CubicalUniverse(lvl), A, A, A, uaP, uaQ), s))
		}
		if isIntervalOne(r) {
			lvl := 0
			if l, err := inferUniverseLevel(ctx, A); err == nil {
				lvl = l
			}
			uaP := CubicalUA(A, A, eP)
			uaQ := CubicalUA(A, A, eQ)
			return CubicalNormalize(ctx, CubicalPathApp(CubicalCompPath(CubicalUniverse(lvl), A, A, A, uaQ, uaP), s))
		}
		return CubicalTerm{
			Kind:      CubicalKindUACommuteAt,
			Interval:  boxInterval(r),
			Interval2: boxInterval(s),
			T1:        boxCubical(A),
			T2:        boxCubical(CubicalNormalize(ctx, *t.T2)),
			T3:        boxCubical(CubicalNormalize(ctx, *t.T3)),
			T4:        boxCubical(CubicalNormalize(ctx, *t.T4)),
		}

	default:
		return t
	}
}

func checkPushoutAndTorusIntro(ctx CubicalContext, term, wantNF CubicalTerm) (bool, error) {
	if term.Kind == CubicalKindPushInl && wantNF.Kind == CubicalKindPushout {
		if term.T1 == nil || wantNF.T2 == nil {
			return true, ErrCubicalTypeMismatch
		}
		if _, err := inferUniverseLevel(ctx, wantNF); err != nil {
			return true, err
		}
		return true, CubicalCheck(ctx, *term.T1, *wantNF.T2)
	}
	if term.Kind == CubicalKindPushInr && wantNF.Kind == CubicalKindPushout {
		if term.T1 == nil || wantNF.T3 == nil {
			return true, ErrCubicalTypeMismatch
		}
		if _, err := inferUniverseLevel(ctx, wantNF); err != nil {
			return true, err
		}
		return true, CubicalCheck(ctx, *term.T1, *wantNF.T3)
	}
	if term.Kind == CubicalKindPushGlue && wantNF.Kind == CubicalKindPathP {
		if term.T1 == nil || wantNF.T1 == nil || wantNF.T2 == nil || wantNF.T3 == nil {
			return true, ErrCubicalTypeMismatch
		}
		lineNF := CubicalNormalize(ctx.withInterval(wantNF.Name), *wantNF.T1)
		sp, ok := unpackPushoutSpan(lineNF)
		if !ok {
			return true, fmt.Errorf("%w: PushGlue expects Path in Pushout type, got %s", ErrCubicalTypeMismatch, lineNF.Kind)
		}
		fvLine := make(map[string]bool)
		collectFreeIntervalVars(&lineNF, fvLine)
		if fvLine[wantNF.Name] {
			return true, fmt.Errorf("%w: PushGlue expects homogeneous Path in Pushout", ErrCubicalTypeMismatch)
		}
		if _, err := inferUniverseLevel(ctx, lineNF); err != nil {
			return true, err
		}
		if err := CubicalCheck(ctx, *term.T1, sp.C); err != nil {
			return true, err
		}
		wantLeft := PushInl(CubicalApp(sp.F, *term.T1))
		wantRight := PushInr(CubicalApp(sp.G, *term.T1))
		if !CubicalEqual(ctx, *wantNF.T2, wantLeft) {
			return true, fmt.Errorf("%w: PushGlue left endpoint != PushInl(f(c))", ErrCubicalBoundaryMismatch)
		}
		if !CubicalEqual(ctx, *wantNF.T3, wantRight) {
			return true, fmt.Errorf("%w: PushGlue right endpoint != PushInr(g(c))", ErrCubicalBoundaryMismatch)
		}
		return true, nil
	}
	return false, nil
}

func inferPushoutAndTorus(ctx CubicalContext, term CubicalTerm) (CubicalTerm, error) {
	switch term.Kind {
	case CubicalKindPushout:
		sp, ok := unpackPushoutSpan(term)
		if !ok {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		lC, err := inferUniverseLevel(ctx, sp.C)
		if err != nil {
			return CubicalTerm{}, err
		}
		lA, err := inferUniverseLevel(ctx, sp.A)
		if err != nil {
			return CubicalTerm{}, err
		}
		lB, err := inferUniverseLevel(ctx, sp.B)
		if err != nil {
			return CubicalTerm{}, err
		}
		if err := CubicalCheck(ctx, sp.F, CubicalArrow(sp.C, sp.A)); err != nil {
			return CubicalTerm{}, fmt.Errorf("pushout span f : C -> A failed: %w", err)
		}
		if err := CubicalCheck(ctx, sp.G, CubicalArrow(sp.C, sp.B)); err != nil {
			return CubicalTerm{}, fmt.Errorf("pushout span g : C -> B failed: %w", err)
		}
		mx := lC
		if lA > mx {
			mx = lA
		}
		if lB > mx {
			mx = lB
		}
		return CubicalUniverse(mx), nil

	case CubicalKindPushGlueAt:
		if term.Interval == nil || term.T1 == nil || term.T2 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := checkIntervalWF(*term.Interval, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		poNF := CubicalNormalize(ctx, *term.T2)
		sp, ok := unpackPushoutSpan(poNF)
		if !ok {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if _, err := inferUniverseLevel(ctx, poNF); err != nil {
			return CubicalTerm{}, err
		}
		if err := CubicalCheck(ctx, *term.T1, sp.C); err != nil {
			return CubicalTerm{}, err
		}
		return poNF, nil

	case CubicalKindPushoutElim:
		if term.T1 == nil || term.T2 == nil || term.T3 == nil || term.T4 == nil || term.T5 == nil || term.T6 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		poNF := CubicalNormalize(ctx, *term.T1)
		sp, ok := unpackPushoutSpan(poNF)
		if !ok {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if _, err := inferUniverseLevel(ctx, poNF); err != nil {
			return CubicalTerm{}, err
		}
		if err := CubicalCheck(ctx, *term.T6, poNF); err != nil {
			return CubicalTerm{}, err
		}

		mTy, err := CubicalInfer(ctx, *term.T2)
		if err != nil {
			return CubicalTerm{}, err
		}
		mTyNF := CubicalNormalize(ctx, mTy)

		avoid := make(map[string]bool)
		for v := range ctx.Vars {
			avoid[v] = true
		}
		collectFreeTermVars(&poNF, avoid)
		collectFreeTermVars(term.T2, avoid)
		collectFreeTermVars(term.T3, avoid)
		collectFreeTermVars(term.T4, avoid)
		cVar := freshCubicalName("c_poe", avoid)

		switch mTyNF.Kind {
		case CubicalKindUniverse:
			codTy := *term.T2
			if err := CubicalCheck(ctx, *term.T3, CubicalArrow(sp.A, codTy)); err != nil {
				return CubicalTerm{}, fmt.Errorf("ElimPushout leftFn check failed: %w", err)
			}
			if err := CubicalCheck(ctx, *term.T4, CubicalArrow(sp.B, codTy)); err != nil {
				return CubicalTerm{}, fmt.Errorf("ElimPushout rightFn check failed: %w", err)
			}
			wantGlueTy := CubicalPi(cVar, sp.C,
				CubicalPath(
					codTy,
					CubicalApp(*term.T3, CubicalApp(sp.F, CubicalVar(cVar))),
					CubicalApp(*term.T4, CubicalApp(sp.G, CubicalVar(cVar))),
				),
			)
			if err := CubicalCheck(ctx, *term.T5, wantGlueTy); err != nil {
				return CubicalTerm{}, fmt.Errorf("ElimPushout glueFn check failed: %w", err)
			}
			return CubicalNormalize(ctx, codTy), nil

		case CubicalKindPi:
			if !CubicalEqual(ctx, *mTyNF.T1, poNF) {
				return CubicalTerm{}, fmt.Errorf("%w: ElimPushout motive domain mismatch", ErrCubicalTypeMismatch)
			}
			zVar := mTyNF.Name
			if zVar == "" || zVar == "_" {
				zVar = freshCubicalName("z_poe", avoid)
			}
			codAtZ := substTermInCubical(*mTyNF.T2, mTyNF.Name, CubicalVar(zVar))
			if CubicalNormalize(ctx.withVar(zVar, poNF), codAtZ).Kind != CubicalKindUniverse {
				return CubicalTerm{}, fmt.Errorf("%w: ElimPushout motive must target a Universe", ErrCubicalTypeMismatch)
			}

			avoid[cVar] = true
			aVar := freshCubicalName("a_poe", avoid)
			avoid[aVar] = true
			bVar := freshCubicalName("b_poe", avoid)

			wantLeftTy := CubicalPi(aVar, sp.A, CubicalApp(*term.T2, PushInl(CubicalVar(aVar))))
			if err := CubicalCheck(ctx, *term.T3, wantLeftTy); err != nil {
				return CubicalTerm{}, fmt.Errorf("ElimPushout dependent leftFn check failed: %w", err)
			}
			wantRightTy := CubicalPi(bVar, sp.B, CubicalApp(*term.T2, PushInr(CubicalVar(bVar))))
			if err := CubicalCheck(ctx, *term.T4, wantRightTy); err != nil {
				return CubicalTerm{}, fmt.Errorf("ElimPushout dependent rightFn check failed: %w", err)
			}

			avoidI := make(map[string]bool)
			for k := range ctx.Intervals {
				avoidI[k] = true
			}
			collectFreeIntervalVars(&poNF, avoidI)
			collectFreeIntervalVars(term.T2, avoidI)
			collectFreeIntervalVars(term.T3, avoidI)
			collectFreeIntervalVars(term.T4, avoidI)
			iVar := freshCubicalName("i_poeg", avoidI)

			wantGlueTy := CubicalPi(cVar, sp.C,
				CubicalPathP(
					iVar,
					CubicalApp(*term.T2, PushGlueAt(sp, CubicalVar(cVar), IntervalVar(iVar))),
					CubicalApp(*term.T3, CubicalApp(sp.F, CubicalVar(cVar))),
					CubicalApp(*term.T4, CubicalApp(sp.G, CubicalVar(cVar))),
				),
			)
			if err := CubicalCheck(ctx, *term.T5, wantGlueTy); err != nil {
				return CubicalTerm{}, fmt.Errorf("ElimPushout dependent glueFn check failed: %w", err)
			}
			return CubicalNormalize(ctx, CubicalApp(*term.T2, *term.T6)), nil

		default:
			return CubicalTerm{}, fmt.Errorf("%w: ElimPushout motive must be Pushout -> U_l or U_l", ErrCubicalTypeMismatch)
		}

	case CubicalKindCompFill:
		if term.Interval == nil || term.Interval2 == nil ||
			term.T1 == nil || term.T2 == nil || term.T3 == nil || term.T4 == nil || term.T5 == nil || term.T6 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := checkIntervalWF(*term.Interval, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		if err := checkIntervalWF(*term.Interval2, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		if _, err := CubicalInfer(ctx, CubicalCompPath(*term.T1, *term.T2, *term.T3, *term.T4, *term.T5, *term.T6)); err != nil {
			return CubicalTerm{}, err
		}
		return CubicalNormalize(ctx, *term.T1), nil

	case CubicalKindTorus:
		return CubicalUniverse(0), nil

	case CubicalKindTorusBase:
		return TorusType(), nil

	case CubicalKindTorusLoopP, CubicalKindTorusLoopQ:
		if term.Interval == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := checkIntervalWF(*term.Interval, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		return TorusType(), nil

	case CubicalKindTorusSurf:
		if term.Interval == nil || term.Interval2 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := checkIntervalWF(*term.Interval, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		if err := checkIntervalWF(*term.Interval2, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		return TorusType(), nil

	case CubicalKindTorusElim:
		if term.T1 == nil || term.T2 == nil || term.T3 == nil || term.T4 == nil || term.T5 == nil || term.T6 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := CubicalCheck(ctx, *term.T6, TorusType()); err != nil {
			return CubicalTerm{}, err
		}
		mTy, err := CubicalInfer(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		mTyNF := CubicalNormalize(ctx, mTy)

		switch mTyNF.Kind {
		case CubicalKindUniverse:
			D := *term.T1
			if err := CubicalCheck(ctx, *term.T2, D); err != nil {
				return CubicalTerm{}, err
			}
			loopDTy := CubicalPath(D, *term.T2, *term.T2)
			if err := CubicalCheck(ctx, *term.T3, loopDTy); err != nil {
				return CubicalTerm{}, err
			}
			if err := CubicalCheck(ctx, *term.T4, loopDTy); err != nil {
				return CubicalTerm{}, err
			}
			compPQ := CubicalCompPath(D, *term.T2, *term.T2, *term.T2, *term.T3, *term.T4)
			compQP := CubicalCompPath(D, *term.T2, *term.T2, *term.T2, *term.T4, *term.T3)
			if err := CubicalCheck(ctx, *term.T5, CubicalPath(loopDTy, compPQ, compQP)); err != nil {
				return CubicalTerm{}, err
			}
			return CubicalNormalize(ctx, D), nil

		case CubicalKindPi:
			if CubicalNormalize(ctx, *mTyNF.T1).Kind != CubicalKindTorus {
				return CubicalTerm{}, ErrCubicalTypeMismatch
			}
			if CubicalNormalize(ctx.withVar(mTyNF.Name, TorusType()), *mTyNF.T2).Kind != CubicalKindUniverse {
				return CubicalTerm{}, ErrCubicalTypeMismatch
			}
			if err := CubicalCheck(ctx, *term.T2, CubicalApp(*term.T1, TorusBase())); err != nil {
				return CubicalTerm{}, err
			}
			avoidI := make(map[string]bool)
			for k := range ctx.Intervals {
				avoidI[k] = true
			}
			collectFreeIntervalVars(term.T1, avoidI)
			collectFreeIntervalVars(term.T2, avoidI)
			collectFreeIntervalVars(term.T3, avoidI)
			collectFreeIntervalVars(term.T4, avoidI)
			iVar := freshCubicalName("i_t2m", avoidI)
			avoidI[iVar] = true
			jVar := freshCubicalName("j_t2m", avoidI)

			wantLP := CubicalPathP(iVar, CubicalApp(*term.T1, TorusLoopPAt(IntervalVar(iVar))), *term.T2, *term.T2)
			if err := CubicalCheck(ctx, *term.T3, wantLP); err != nil {
				return CubicalTerm{}, err
			}
			wantLQ := CubicalPathP(iVar, CubicalApp(*term.T1, TorusLoopQAt(IntervalVar(iVar))), *term.T2, *term.T2)
			if err := CubicalCheck(ctx, *term.T4, wantLQ); err != nil {
				return CubicalTerm{}, err
			}
			lhs2 := CubicalPathLam(jVar,
				ElimTorus(*term.T1, *term.T2, *term.T3, *term.T4, *term.T5, CubicalPathApp(CompTorusLoops(LoopP(), LoopQ()), IntervalVar(jVar))),
			)
			rhs2 := CubicalPathLam(jVar,
				ElimTorus(*term.T1, *term.T2, *term.T3, *term.T4, *term.T5, CubicalPathApp(CompTorusLoops(LoopQ(), LoopP()), IntervalVar(jVar))),
			)
			wantSurf := CubicalPathP(
				iVar,
				CubicalPathP(jVar, CubicalApp(*term.T1, TorusSurfAt(IntervalVar(iVar), IntervalVar(jVar))), *term.T2, *term.T2),
				lhs2,
				rhs2,
			)
			if err := CubicalCheck(ctx, *term.T5, wantSurf); err != nil {
				return CubicalTerm{}, err
			}
			return CubicalNormalize(ctx, CubicalApp(*term.T1, *term.T6)), nil

		default:
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}

	case CubicalKindUACommuteAt:
		if term.Interval == nil || term.Interval2 == nil ||
			term.T1 == nil || term.T2 == nil || term.T3 == nil || term.T4 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := checkIntervalWF(*term.Interval, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		if err := checkIntervalWF(*term.Interval2, ctx.Intervals); err != nil {
			return CubicalTerm{}, err
		}
		A := *term.T1
		eP, okP := unpackEquivData(*term.T2)
		eQ, okQ := unpackEquivData(*term.T3)
		eBoth, okB := unpackEquivData(*term.T4)
		if !okP || !okQ || !okB {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		lvlP, err := checkEquivTyping(ctx, A, A, eP.Forward, eP.Inverse, eP.Section, eP.Retract)
		if err != nil {
			return CubicalTerm{}, err
		}
		if _, err := checkEquivTyping(ctx, A, A, eQ.Forward, eQ.Inverse, eQ.Section, eQ.Retract); err != nil {
			return CubicalTerm{}, err
		}
		if _, err := checkEquivTyping(ctx, A, A, eBoth.Forward, eBoth.Inverse, eBoth.Section, eBoth.Retract); err != nil {
			return CubicalTerm{}, err
		}
		// Verify judgmental commutativity eQ o eP === eBoth.Forward === eP o eQ!
		avoid := make(map[string]bool)
		for v := range ctx.Vars {
			avoid[v] = true
		}
		collectFreeTermVars(&A, avoid)
		collectFreeTermVars(&eP.Forward, avoid)
		collectFreeTermVars(&eQ.Forward, avoid)
		collectFreeTermVars(&eBoth.Forward, avoid)
		aVar := freshCubicalName("a_uac", avoid)
		compPQ := CubicalLam(aVar, A, CubicalApp(eQ.Forward, CubicalApp(eP.Forward, CubicalVar(aVar))))
		compQP := CubicalLam(aVar, A, CubicalApp(eP.Forward, CubicalApp(eQ.Forward, CubicalVar(aVar))))
		if !CubicalEqual(ctx, compPQ, eBoth.Forward) || !CubicalEqual(ctx, compQP, eBoth.Forward) {
			return CubicalTerm{}, fmt.Errorf("%w: UACommute2Cell equivalences do not commute", ErrCubicalBoundaryMismatch)
		}
		return CubicalUniverse(lvlP), nil

	default:
		return CubicalTerm{}, ErrCubicalTypeMismatch
	}
}

// --- 4. Synthetic Mayer-Vietoris Long Exact Sequence over Finite CW / Pushout Spans ---

// CellularCell represents an oriented n-dimensional CW cell e_\alpha with integer boundary d_n(e_\alpha).
type CellularCell struct {
	ID       string         `json:"id"`
	Dim      int            `json:"dim"`
	Boundary map[string]int `json:"boundary,omitempty"`
}

// CellularComplex represents a finite cellular chain complex (C_*, d_*) over Z.
type CellularComplex struct {
	Name  string         `json:"name"`
	Cells []CellularCell `json:"cells"`
}

// MayerVietorisSpan specifies a cellular pushout span A <--MapToA-- C --MapToB--> B
// where MapToA[c][a] and MapToB[c][b] encode cellular chain maps (i_A)_* : C_*(C) -> C_*(A)
// and (i_B)_* : C_*(C) -> C_*(B).
type MayerVietorisSpan struct {
	Name   string                    `json:"name"`
	C      *CellularComplex          `json:"c"`
	A      *CellularComplex          `json:"a"`
	B      *CellularComplex          `json:"b"`
	MapToA map[string]map[string]int `json:"map_to_a"`
	MapToB map[string]map[string]int `json:"map_to_b"`
}

// MayerVietorisDegreeStep records the exact Mayer-Vietoris homological algebra invariants at degree n:
//
//	... -> H_n(C) --\phi_n--> H_n(A) (+) H_n(B) --\psi_n--> H_n(A \sqcup_C B) --\partial_n--> H_{n-1}(C) -> ...
type MayerVietorisDegreeStep struct {
	Dim                    int   `json:"dim"`
	BettiC                 int   `json:"betti_c"`
	BettiA                 int   `json:"betti_a"`
	BettiB                 int   `json:"betti_b"`
	RankPhi                int   `json:"rank_phi"`                 // rank(\phi_n : H_n(C) -> H_n(A) (+) H_n(B))
	ImagePsiRank           int   `json:"image_psi_rank"`           // coker(\phi_n) = \beta_n(A) + \beta_n(B) - rank(\phi_n)
	ConnectingBoundaryRank int   `json:"connecting_boundary_rank"` // im(\partial_n) = ker(\phi_{n-1}) = \beta_{n-1}(C) - rank(\phi_{n-1})
	PushoutBetti           int   `json:"pushout_betti"`            // \beta_n(A \sqcup_C B) = ImagePsiRank + ConnectingBoundaryRank
	TorsionFactors         []int `json:"torsion_factors,omitempty"`
}

// MayerVietorisResult summarizes the exact Betti numbers, torsion factors, Euler characteristic,
// and per-degree Long Exact Sequence ranks of a cellular pushout A \sqcup_C B.
type MayerVietorisResult struct {
	Name                string                    `json:"name"`
	MaxDim              int                       `json:"max_dim"`
	BettiC              []int                     `json:"betti_c"`
	BettiA              []int                     `json:"betti_a"`
	BettiB              []int                     `json:"betti_b"`
	PushoutBetti        []int                     `json:"pushout_betti"`
	TorsionByDim        map[int][]int             `json:"torsion_by_dim,omitempty"`
	EulerCharacteristic int                       `json:"euler_characteristic"`
	ExactSequenceSteps  []MayerVietorisDegreeStep `json:"exact_sequence_steps"`
	ConeCrossCheckMatch bool                      `json:"cone_cross_check_match"`
}

type indexedComplex struct {
	maxDim     int
	byDim      map[int][]string
	cellDim    map[string]int
	posInDim   map[string]int
	boundaries map[int][][]int // boundaries[k] has rows = len(byDim[k-1]), cols = len(byDim[k])
}

func indexAndValidateComplex(cc *CellularComplex) (*indexedComplex, error) {
	if cc == nil {
		return nil, fmt.Errorf("%w: nil complex", ErrInvalidCellularComplex)
	}
	ic := &indexedComplex{
		byDim:      make(map[int][]string),
		cellDim:    make(map[string]int, len(cc.Cells)),
		posInDim:   make(map[string]int, len(cc.Cells)),
		boundaries: make(map[int][][]int),
	}
	for _, cell := range cc.Cells {
		if cell.ID == "" || cell.Dim < 0 {
			return nil, fmt.Errorf("%w: invalid cell %+v in %q", ErrInvalidCellularComplex, cell, cc.Name)
		}
		if _, dup := ic.cellDim[cell.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate cell %q in %q", ErrInvalidCellularComplex, cell.ID, cc.Name)
		}
		ic.cellDim[cell.ID] = cell.Dim
		ic.posInDim[cell.ID] = len(ic.byDim[cell.Dim])
		ic.byDim[cell.Dim] = append(ic.byDim[cell.Dim], cell.ID)
		if cell.Dim > ic.maxDim {
			ic.maxDim = cell.Dim
		}
	}

	cellMap := make(map[string]CellularCell, len(cc.Cells))
	for _, cell := range cc.Cells {
		cellMap[cell.ID] = cell
		for bID, coeff := range cell.Boundary {
			if coeff == 0 {
				continue
			}
			bDim, ok := ic.cellDim[bID]
			if !ok || cell.Dim == 0 || bDim != cell.Dim-1 {
				return nil, fmt.Errorf("%w: cell %q (dim %d) has invalid boundary cell %q",
					ErrInvalidCellularComplex, cell.ID, cell.Dim, bID)
			}
		}
	}

	for k := 1; k <= ic.maxDim; k++ {
		rows := len(ic.byDim[k-1])
		cols := len(ic.byDim[k])
		mat := make([][]int, rows)
		for r := 0; r < rows; r++ {
			mat[r] = make([]int, cols)
		}
		for colIdx, cID := range ic.byDim[k] {
			for bID, coeff := range cellMap[cID].Boundary {
				if coeff != 0 {
					mat[ic.posInDim[bID]][colIdx] += coeff
				}
			}
		}
		ic.boundaries[k] = mat
	}

	// Verify fundamental chain complex law d_{k-1} o d_k == 0 for all k >= 2!
	for k := 2; k <= ic.maxDim; k++ {
		dkm1 := ic.boundaries[k-1]
		dk := ic.boundaries[k]
		if len(dkm1) == 0 || len(dk) == 0 || len(dk[0]) == 0 {
			continue
		}
		for i := 0; i < len(dkm1); i++ {
			for j := 0; j < len(dk[0]); j++ {
				sum := 0
				for m := 0; m < len(dk); m++ {
					sum += dkm1[i][m] * dk[m][j]
				}
				if sum != 0 {
					return nil, fmt.Errorf("%w: d_%d o d_%d != 0 at (%d,%d) in %q",
						ErrInvalidCellularComplex, k-1, k, i, j, cc.Name)
				}
			}
		}
	}

	return ic, nil
}

func buildAndValidateChainMap(
	src, dst *indexedComplex,
	spec map[string]map[string]int,
	maxDim int,
) (map[int][][]int, error) {
	mats := make(map[int][][]int, maxDim+1)
	for k := 0; k <= maxDim; k++ {
		rows := len(dst.byDim[k])
		cols := len(src.byDim[k])
		m := make([][]int, rows)
		for r := 0; r < rows; r++ {
			m[r] = make([]int, cols)
		}
		for colIdx, sID := range src.byDim[k] {
			for tID, coeff := range spec[sID] {
				if coeff == 0 {
					continue
				}
				tDim, ok := dst.cellDim[tID]
				if !ok || tDim != k {
					return nil, fmt.Errorf("%w: cell %q (dim %d) mapped to invalid cell %q",
						ErrInvalidCellularChainMap, sID, k, tID)
				}
				m[dst.posInDim[tID]][colIdx] += coeff
			}
		}
		mats[k] = m
	}
	for srID, row := range spec {
		if _, ok := src.cellDim[srID]; !ok {
			for _, coeff := range row {
				if coeff != 0 {
					return nil, fmt.Errorf("%w: unknown source cell %q in chain map", ErrInvalidCellularChainMap, srID)
				}
			}
		}
	}

	// Verify d^{dst}_k o f_k == f_{k-1} o d^{src}_k for all 1 <= k <= maxDim!
	for k := 1; k <= maxDim; k++ {
		dDst := dst.boundaries[k]
		fk := mats[k]
		fkm1 := mats[k-1]
		dSrc := src.boundaries[k]

		rows := len(dst.byDim[k-1])
		cols := len(src.byDim[k])
		for i := 0; i < rows; i++ {
			for j := 0; j < cols; j++ {
				lhs := 0
				for m := 0; m < len(dst.byDim[k]); m++ {
					lhs += dDst[i][m] * fk[m][j]
				}
				rhs := 0
				for m := 0; m < len(src.byDim[k-1]); m++ {
					rhs += fkm1[i][m] * dSrc[m][j]
				}
				if lhs != rhs {
					return nil, fmt.Errorf("%w: d_%d o f_%d (%d) != f_%d o d_%d (%d) at (%d,%d)",
						ErrInvalidCellularChainMap, k, k, lhs, k-1, k, rhs, i, j)
				}
			}
		}
	}

	return mats, nil
}

// exactRationalRREF computes the exact rank and a basis for ker(M) over Q using *big.Rat Gaussian elimination.
// Returns (rank, nullspaceCols) where nullspaceCols has length = dim(ker M), each of length numCols.
func exactRationalRREF(intMat [][]int, numRows, numCols int) (int, [][]*big.Rat) {
	if numCols == 0 {
		return 0, nil
	}
	if numRows == 0 {
		basis := make([][]*big.Rat, numCols)
		for c := 0; c < numCols; c++ {
			vec := make([]*big.Rat, numCols)
			for i := 0; i < numCols; i++ {
				if i == c {
					vec[i] = big.NewRat(1, 1)
				} else {
					vec[i] = big.NewRat(0, 1)
				}
			}
			basis[c] = vec
		}
		return 0, basis
	}

	mat := make([][]*big.Rat, numRows)
	for r := 0; r < numRows; r++ {
		mat[r] = make([]*big.Rat, numCols)
		for c := 0; c < numCols; c++ {
			v := 0
			if r < len(intMat) && c < len(intMat[r]) {
				v = intMat[r][c]
			}
			mat[r][c] = big.NewRat(int64(v), 1)
		}
	}

	return rrefRatMatrixInPlace(mat, numRows, numCols)
}

func rrefRatMatrixInPlace(mat [][]*big.Rat, numRows, numCols int) (int, [][]*big.Rat) {
	pivotCols := make([]int, 0, numRows)
	isPivot := make([]bool, numCols)
	r := 0
	tmp := new(big.Rat)

	for c := 0; c < numCols && r < numRows; c++ {
		piv := -1
		for i := r; i < numRows; i++ {
			if mat[i][c].Sign() != 0 {
				piv = i
				break
			}
		}
		if piv < 0 {
			continue
		}
		mat[r], mat[piv] = mat[piv], mat[r]
		inv := new(big.Rat).Inv(mat[r][c])
		for j := c; j < numCols; j++ {
			mat[r][j].Mul(mat[r][j], inv)
		}
		for i := 0; i < numRows; i++ {
			if i == r || mat[i][c].Sign() == 0 {
				continue
			}
			factor := new(big.Rat).Set(mat[i][c])
			for j := c; j < numCols; j++ {
				tmp.Mul(factor, mat[r][j])
				mat[i][j].Sub(mat[i][j], tmp)
			}
		}
		pivotCols = append(pivotCols, c)
		isPivot[c] = true
		r++
	}

	rank := len(pivotCols)
	var nullCols [][]*big.Rat
	for freeCol := 0; freeCol < numCols; freeCol++ {
		if isPivot[freeCol] {
			continue
		}
		vec := make([]*big.Rat, numCols)
		for j := 0; j < numCols; j++ {
			vec[j] = big.NewRat(0, 1)
		}
		vec[freeCol] = big.NewRat(1, 1)
		for pIdx, pCol := range pivotCols {
			vec[pCol] = new(big.Rat).Neg(mat[pIdx][freeCol])
		}
		nullCols = append(nullCols, vec)
	}
	return rank, nullCols
}

// smithNormalFormInvariants computes the exact integer rank and non-unit torsion invariant factors (> 1)
// of an integer boundary matrix via unimodular row/column GCD elimination over *big.Int.
func smithNormalFormInvariants(intMat [][]int, numRows, numCols int) (int, []int) {
	if numRows == 0 || numCols == 0 {
		return 0, nil
	}
	a := make([][]*big.Int, numRows)
	for r := 0; r < numRows; r++ {
		a[r] = make([]*big.Int, numCols)
		for c := 0; c < numCols; c++ {
			v := 0
			if r < len(intMat) && c < len(intMat[r]) {
				v = intMat[r][c]
			}
			a[r][c] = big.NewInt(int64(v))
		}
	}

	absBig := func(x *big.Int) *big.Int { return new(big.Int).Abs(x) }
	quo := new(big.Int)
	tmp := new(big.Int)

	piv := 0
	var diag []*big.Int
	for piv < numRows && piv < numCols {
		// Find smallest non-zero |a[r][c]| in submatrix [piv:, piv:].
		findSmallest := func() (int, int, bool) {
			bestR, bestC := -1, -1
			var bestAbs *big.Int
			for r := piv; r < numRows; r++ {
				for c := piv; c < numCols; c++ {
					if a[r][c].Sign() == 0 {
						continue
					}
					ab := absBig(a[r][c])
					if bestAbs == nil || ab.Cmp(bestAbs) < 0 {
						bestAbs = ab
						bestR, bestC = r, c
					}
				}
			}
			return bestR, bestC, bestR >= 0
		}

		br, bc, ok := findSmallest()
		if !ok {
			break
		}

		for {
			a[piv], a[br] = a[br], a[piv]
			for r := 0; r < numRows; r++ {
				a[r][piv], a[r][bc] = a[r][bc], a[r][piv]
			}

			// Eliminate column piv and row piv using Euclidean division until both are zero outside (piv, piv).
			reducedAny := false
			for r := piv + 1; r < numRows; r++ {
				if a[r][piv].Sign() != 0 {
					quo.Quo(a[r][piv], a[piv][piv])
					for c := piv; c < numCols; c++ {
						tmp.Mul(quo, a[piv][c])
						a[r][c].Sub(a[r][c], tmp)
					}
					if a[r][piv].Sign() != 0 {
						reducedAny = true
					}
				}
			}
			for c := piv + 1; c < numCols; c++ {
				if a[piv][c].Sign() != 0 {
					quo.Quo(a[piv][c], a[piv][piv])
					for r := piv; r < numRows; r++ {
						tmp.Mul(quo, a[r][piv])
						a[r][c].Sub(a[r][c], tmp)
					}
					if a[piv][c].Sign() != 0 {
						reducedAny = true
					}
				}
			}
			if reducedAny {
				br, bc, _ = findSmallest()
				continue
			}

			// Ensure divisibility across remaining submatrix for true Smith Normal Form invariant factors.
			nonDivR, nonDivC := -1, -1
			rem := new(big.Int)
			for r := piv + 1; r < numRows && nonDivR < 0; r++ {
				for c := piv + 1; c < numCols; c++ {
					rem.Rem(a[r][c], a[piv][piv])
					if rem.Sign() != 0 {
						nonDivR, nonDivC = r, c
						break
					}
				}
			}
			if nonDivR >= 0 {
				// Add row nonDivR into row piv so the next Euclidean step reduces |a[piv][piv]| to gcd!
				for c := piv; c < numCols; c++ {
					a[piv][c].Add(a[piv][c], a[nonDivR][c])
				}
				_ = nonDivC
				br, bc, _ = findSmallest()
				continue
			}
			break
		}

		if a[piv][piv].Sign() < 0 {
			a[piv][piv].Neg(a[piv][piv])
		}
		diag = append(diag, new(big.Int).Set(a[piv][piv]))
		piv++
	}

	var torsion []int
	for _, d := range diag {
		if d.Cmp(big.NewInt(1)) > 0 && d.IsInt64() {
			torsion = append(torsion, int(d.Int64()))
		}
	}
	sort.Ints(torsion)
	return len(diag), torsion
}

// ComputeMayerVietorisPushout computes the exact Betti numbers, torsion factors, Euler characteristic,
// and Long Exact Sequence ranks of a cellular homotopy pushout A \sqcup_C B via the Mayer-Vietoris sequence:
//
//	... -> H_n(C) --\phi_n--> H_n(A) (+) H_n(B) --\psi_n--> H_n(A \sqcup_C B) --\partial_n--> H_{n-1}(C) -> ...
//
// and cross-verifies every degree against the integer Smith Normal Form of the algebraic pushout cone complex!
func ComputeMayerVietorisPushout(span MayerVietorisSpan) (*MayerVietorisResult, error) {
	icC, err := indexAndValidateComplex(span.C)
	if err != nil {
		return nil, err
	}
	icA, err := indexAndValidateComplex(span.A)
	if err != nil {
		return nil, err
	}
	icB, err := indexAndValidateComplex(span.B)
	if err != nil {
		return nil, err
	}

	maxDim := icA.maxDim
	if icB.maxDim > maxDim {
		maxDim = icB.maxDim
	}
	if icC.maxDim+1 > maxDim {
		maxDim = icC.maxDim + 1
	}

	mapA, err := buildAndValidateChainMap(icC, icA, span.MapToA, maxDim)
	if err != nil {
		return nil, err
	}
	mapB, err := buildAndValidateChainMap(icC, icB, span.MapToB, maxDim)
	if err != nil {
		return nil, err
	}

	bettiOf := func(ic *indexedComplex) ([]int, map[int][][]*big.Rat) {
		betti := make([]int, maxDim+1)
		cycles := make(map[int][][]*big.Rat, maxDim+1)
		ranks := make([]int, maxDim+2)
		for k := 0; k <= maxDim+1; k++ {
			cols := len(ic.byDim[k])
			rows := 0
			if k >= 1 {
				rows = len(ic.byDim[k-1])
			}
			rk, ker := exactRationalRREF(ic.boundaries[k], rows, cols)
			ranks[k] = rk
			if k <= maxDim {
				cycles[k] = ker
			}
		}
		for k := 0; k <= maxDim; k++ {
			dimCk := len(ic.byDim[k])
			dimZk := dimCk - ranks[k]
			dimBk := ranks[k+1]
			betti[k] = dimZk - dimBk
		}
		return betti, cycles
	}

	bettiC, cyclesC := bettiOf(icC)
	bettiA, _ := bettiOf(icA)
	bettiB, _ := bettiOf(icB)

	// Compute rank(\phi_n : H_n(C) -> H_n(A) (+) H_n(B)) for each n = 0..maxDim:
	//   \Phi_n(z) = ((i_A)_n(z), -(i_B)_n(z)) in C_n(A) (+) C_n(B)
	//   rank(\phi_n) = rank([ \Phi_n(Z_n(C)) | B_n(A (+) B) ]) - rank(B_n(A (+) B))
	rankPhi := make([]int, maxDim+1)
	for n := 0; n <= maxDim; n++ {
		rowsA := len(icA.byDim[n])
		rowsB := len(icB.byDim[n])
		totalRows := rowsA + rowsB

		colsAnp1 := len(icA.byDim[n+1])
		colsBnp1 := len(icB.byDim[n+1])
		dAnp1 := icA.boundaries[n+1]
		dBnp1 := icB.boundaries[n+1]

		bndCols := colsAnp1 + colsBnp1
		bndMat := make([][]*big.Rat, totalRows)
		for r := 0; r < totalRows; r++ {
			bndMat[r] = make([]*big.Rat, bndCols)
			for c := 0; c < bndCols; c++ {
				bndMat[r][c] = big.NewRat(0, 1)
			}
		}
		for r := 0; r < rowsA; r++ {
			for c := 0; c < colsAnp1; c++ {
				bndMat[r][c] = big.NewRat(int64(dAnp1[r][c]), 1)
			}
		}
		for r := 0; r < rowsB; r++ {
			for c := 0; c < colsBnp1; c++ {
				bndMat[rowsA+r][colsAnp1+c] = big.NewRat(int64(dBnp1[r][c]), 1)
			}
		}

		rkBnd, _ := rrefRatMatrixInPlace(bndMat, totalRows, bndCols)

		cycC := cyclesC[n]
		combCols := len(cycC) + bndCols
		combMat := make([][]*big.Rat, totalRows)
		for r := 0; r < totalRows; r++ {
			combMat[r] = make([]*big.Rat, combCols)
			for c := 0; c < combCols; c++ {
				combMat[r][c] = big.NewRat(0, 1)
			}
		}
		fA := mapA[n]
		fB := mapB[n]
		dimCnC := len(icC.byDim[n])
		tmp := new(big.Rat)
		for zIdx, zVec := range cycC {
			for r := 0; r < rowsA; r++ {
				acc := big.NewRat(0, 1)
				for j := 0; j < dimCnC; j++ {
					if fA[r][j] != 0 {
						tmp.Mul(big.NewRat(int64(fA[r][j]), 1), zVec[j])
						acc.Add(acc, tmp)
					}
				}
				combMat[r][zIdx] = acc
			}
			for r := 0; r < rowsB; r++ {
				acc := big.NewRat(0, 1)
				for j := 0; j < dimCnC; j++ {
					if fB[r][j] != 0 {
						tmp.Mul(big.NewRat(int64(-fB[r][j]), 1), zVec[j])
						acc.Add(acc, tmp)
					}
				}
				combMat[rowsA+r][zIdx] = acc
			}
		}
		for r := 0; r < rowsA; r++ {
			for c := 0; c < colsAnp1; c++ {
				combMat[r][len(cycC)+c] = big.NewRat(int64(dAnp1[r][c]), 1)
			}
		}
		for r := 0; r < rowsB; r++ {
			for c := 0; c < colsBnp1; c++ {
				combMat[rowsA+r][len(cycC)+colsAnp1+c] = big.NewRat(int64(dBnp1[r][c]), 1)
			}
		}
		rkComb, _ := rrefRatMatrixInPlace(combMat, totalRows, combCols)
		rankPhi[n] = rkComb - rkBnd
	}

	// Independent cross-check via the integer algebraic pushout cone complex P_n = C_n(A) (+) C_n(B) (+) C_{n-1}(C):
	//   d^P_n(a, b, c) = (d^A_n(a) + (i_A)_{n-1}(c), d^B_n(b) - (i_B)_{n-1}(c), -d^C_{n-1}(c))
	coneDim := func(n int) int {
		if n < 0 {
			return 0
		}
		d := len(icA.byDim[n]) + len(icB.byDim[n])
		if n >= 1 {
			d += len(icC.byDim[n-1])
		}
		return d
	}
	coneRanks := make([]int, maxDim+2)
	coneTorsion := make(map[int][]int)
	for n := 1; n <= maxDim+1; n++ {
		rows := coneDim(n - 1)
		cols := coneDim(n)
		mat := make([][]int, rows)
		for r := 0; r < rows; r++ {
			mat[r] = make([]int, cols)
		}
		nA := len(icA.byDim[n])
		nB := len(icB.byDim[n])
		nCm1 := len(icC.byDim[n-1])

		rA := len(icA.byDim[n-1])
		rB := len(icB.byDim[n-1])
		rCm2 := 0
		if n >= 2 {
			rCm2 = len(icC.byDim[n-2])
		}

		// d^A_n : C_n(A) -> C_{n-1}(A)
		dAn := icA.boundaries[n]
		for r := 0; r < rA; r++ {
			for c := 0; c < nA; c++ {
				mat[r][c] = dAn[r][c]
			}
		}
		// d^B_n : C_n(B) -> C_{n-1}(B)
		dBn := icB.boundaries[n]
		for r := 0; r < rB; r++ {
			for c := 0; c < nB; c++ {
				mat[rA+r][nA+c] = dBn[r][c]
			}
		}
		// (i_A)_{n-1}(c) and -(i_B)_{n-1}(c)
		fAm1 := mapA[n-1]
		fBm1 := mapB[n-1]
		for c := 0; c < nCm1; c++ {
			for r := 0; r < rA; r++ {
				mat[r][nA+nB+c] = fAm1[r][c]
			}
			for r := 0; r < rB; r++ {
				mat[rA+r][nA+nB+c] = -fBm1[r][c]
			}
		}
		// -d^C_{n-1}(c)
		if n >= 2 {
			dCm1 := icC.boundaries[n-1]
			for r := 0; r < rCm2; r++ {
				for c := 0; c < nCm1; c++ {
					mat[rA+rB+r][nA+nB+c] = -dCm1[r][c]
				}
			}
		}
		rk, tors := smithNormalFormInvariants(mat, rows, cols)
		coneRanks[n] = rk
		if len(tors) > 0 && n-1 <= maxDim {
			coneTorsion[n-1] = tors
		}
	}

	steps := make([]MayerVietorisDegreeStep, maxDim+1)
	pushoutBetti := make([]int, maxDim+1)
	euler := 0
	crossMatch := true

	for n := 0; n <= maxDim; n++ {
		imPsi := bettiA[n] + bettiB[n] - rankPhi[n]
		connRank := 0
		if n >= 1 {
			connRank = bettiC[n-1] - rankPhi[n-1]
		}
		bn := imPsi + connRank
		pushoutBetti[n] = bn

		coneBn := coneDim(n) - coneRanks[n] - coneRanks[n+1]
		if coneBn != bn {
			crossMatch = false
		}
		if n%2 == 0 {
			euler += bn
		} else {
			euler -= bn
		}

		steps[n] = MayerVietorisDegreeStep{
			Dim:                    n,
			BettiC:                 bettiC[n],
			BettiA:                 bettiA[n],
			BettiB:                 bettiB[n],
			RankPhi:                rankPhi[n],
			ImagePsiRank:           imPsi,
			ConnectingBoundaryRank: connRank,
			PushoutBetti:           bn,
			TorsionFactors:         coneTorsion[n],
		}
	}

	// Trim trailing all-zero dimensions above actual cellular support while keeping at least dim 0.
	trimDim := maxDim
	for trimDim > 0 &&
		pushoutBetti[trimDim] == 0 &&
		bettiC[trimDim] == 0 &&
		bettiA[trimDim] == 0 &&
		bettiB[trimDim] == 0 &&
		len(coneTorsion[trimDim]) == 0 {
		trimDim--
	}

	res := &MayerVietorisResult{
		Name:                span.Name,
		MaxDim:              trimDim,
		BettiC:              bettiC[:trimDim+1],
		BettiA:              bettiA[:trimDim+1],
		BettiB:              bettiB[:trimDim+1],
		PushoutBetti:        pushoutBetti[:trimDim+1],
		EulerCharacteristic: euler,
		ExactSequenceSteps:  steps[:trimDim+1],
		ConeCrossCheckMatch: crossMatch,
	}
	if len(coneTorsion) > 0 {
		res.TorsionByDim = coneTorsion
	}
	return res, nil
}

// --- Canonical Mayer-Vietoris Cellular Pushout Builders: S^1, S^2, T^2, RP^2 ---

// NewCircleMayerVietorisSpan constructs S^1 = D^1_+ \sqcup_{S^0} D^1_- (two intervals glued along S^0).
func NewCircleMayerVietorisSpan() MayerVietorisSpan {
	s0 := &CellularComplex{
		Name: "S^0",
		Cells: []CellularCell{
			{ID: "p0", Dim: 0},
			{ID: "p1", Dim: 0},
		},
	}
	d1Plus := &CellularComplex{
		Name: "D^1_+",
		Cells: []CellularCell{
			{ID: "a0", Dim: 0},
			{ID: "a1", Dim: 0},
			{ID: "e_plus", Dim: 1, Boundary: map[string]int{"a1": 1, "a0": -1}},
		},
	}
	d1Minus := &CellularComplex{
		Name: "D^1_-",
		Cells: []CellularCell{
			{ID: "b0", Dim: 0},
			{ID: "b1", Dim: 0},
			{ID: "e_minus", Dim: 1, Boundary: map[string]int{"b1": 1, "b0": -1}},
		},
	}
	return MayerVietorisSpan{
		Name: "S^1 = D^1_+ U_{S^0} D^1_-",
		C:    s0,
		A:    d1Plus,
		B:    d1Minus,
		MapToA: map[string]map[string]int{
			"p0": {"a0": 1},
			"p1": {"a1": 1},
		},
		MapToB: map[string]map[string]int{
			"p0": {"b0": 1},
			"p1": {"b1": 1},
		},
	}
}

// NewSphere2MayerVietorisSpan constructs S^2 = D^2_+ \sqcup_{S^1} D^2_- (northern & southern hemispheres glued along S^1).
func NewSphere2MayerVietorisSpan() MayerVietorisSpan {
	s1 := &CellularComplex{
		Name: "S^1",
		Cells: []CellularCell{
			{ID: "v", Dim: 0},
			{ID: "eq_loop", Dim: 1},
		},
	}
	d2Plus := &CellularComplex{
		Name: "D^2_+",
		Cells: []CellularCell{
			{ID: "va", Dim: 0},
			{ID: "la", Dim: 1},
			{ID: "cap_north", Dim: 2, Boundary: map[string]int{"la": 1}},
		},
	}
	d2Minus := &CellularComplex{
		Name: "D^2_-",
		Cells: []CellularCell{
			{ID: "vb", Dim: 0},
			{ID: "lb", Dim: 1},
			{ID: "cap_south", Dim: 2, Boundary: map[string]int{"lb": 1}},
		},
	}
	return MayerVietorisSpan{
		Name: "S^2 = D^2_+ U_{S^1} D^2_-",
		C:    s1,
		A:    d2Plus,
		B:    d2Minus,
		MapToA: map[string]map[string]int{
			"v":       {"va": 1},
			"eq_loop": {"la": 1},
		},
		MapToB: map[string]map[string]int{
			"v":       {"vb": 1},
			"eq_loop": {"lb": 1},
		},
	}
}

// NewTorusMayerVietorisSpan constructs T^2 = Cyl_+ \sqcup_{S^1 \sqcup S^1} Cyl_-
// (two cylinders S^1 x D^1 glued along their two boundary circles S^1_0 \sqcup S^1_1).
func NewTorusMayerVietorisSpan() MayerVietorisSpan {
	twoCircles := &CellularComplex{
		Name: "S^1_0 U S^1_1",
		Cells: []CellularCell{
			{ID: "v0", Dim: 0},
			{ID: "v1", Dim: 0},
			{ID: "c0", Dim: 1},
			{ID: "c1", Dim: 1},
		},
	}
	cylPlus := &CellularComplex{
		Name: "Cyl_+",
		Cells: []CellularCell{
			{ID: "a0", Dim: 0},
			{ID: "a1", Dim: 0},
			{ID: "p0", Dim: 1},
			{ID: "p1", Dim: 1},
			{ID: "q_plus", Dim: 1, Boundary: map[string]int{"a1": 1, "a0": -1}},
			{ID: "surf_plus", Dim: 2, Boundary: map[string]int{"p0": 1, "p1": -1}},
		},
	}
	cylMinus := &CellularComplex{
		Name: "Cyl_-",
		Cells: []CellularCell{
			{ID: "b0", Dim: 0},
			{ID: "b1", Dim: 0},
			{ID: "m0", Dim: 1},
			{ID: "m1", Dim: 1},
			{ID: "q_minus", Dim: 1, Boundary: map[string]int{"b1": 1, "b0": -1}},
			{ID: "surf_minus", Dim: 2, Boundary: map[string]int{"m0": 1, "m1": -1}},
		},
	}
	return MayerVietorisSpan{
		Name: "T^2 = Cyl_+ U_{S^1 U S^1} Cyl_-",
		C:    twoCircles,
		A:    cylPlus,
		B:    cylMinus,
		MapToA: map[string]map[string]int{
			"v0": {"a0": 1},
			"v1": {"a1": 1},
			"c0": {"p0": 1},
			"c1": {"p1": 1},
		},
		MapToB: map[string]map[string]int{
			"v0": {"b0": 1},
			"v1": {"b1": 1},
			"c0": {"m0": 1},
			"c1": {"m1": 1},
		},
	}
}

// NewRealProjectivePlaneSpan constructs RP^2 = S^1 \sqcup_{x2} D^2 (attaching D^2 along 2 * loop on S^1),
// demonstrating integer 2-torsion H_1(RP^2; Z) = Z/2Z alongside rational Betti numbers (1, 0, 0).
func NewRealProjectivePlaneSpan() MayerVietorisSpan {
	s1 := &CellularComplex{
		Name: "S^1_attach",
		Cells: []CellularCell{
			{ID: "v", Dim: 0},
			{ID: "gamma", Dim: 1},
		},
	}
	targetS1 := &CellularComplex{
		Name: "S^1_base",
		Cells: []CellularCell{
			{ID: "p", Dim: 0},
			{ID: "loop", Dim: 1},
		},
	}
	disk2 := &CellularComplex{
		Name: "D^2",
		Cells: []CellularCell{
			{ID: "q", Dim: 0},
			{ID: "bdry", Dim: 1},
			{ID: "face", Dim: 2, Boundary: map[string]int{"bdry": 1}},
		},
	}
	return MayerVietorisSpan{
		Name: "RP^2 = S^1 U_{2} D^2",
		C:    s1,
		A:    targetS1,
		B:    disk2,
		MapToA: map[string]map[string]int{
			"v":     {"p": 1},
			"gamma": {"loop": 2},
		},
		MapToB: map[string]map[string]int{
			"v":     {"q": 1},
			"gamma": {"bdry": 1},
		},
	}
}

// --- 5. Deterministic Flagship / MVC Verification Suite (v0.8.0) ---

// HomotopyPushoutTorusReport summarizes deterministic verification of Homotopy Pushouts,
// Suspension \Sigma 2 ≃ S^1, Higher Inductive 2-Torus \pi_1(T^2) ≅ Z x Z, Figure-Eight Wedge S^1 \vee S^1
// non-abelian separation, and Synthetic Mayer-Vietoris homology across S^1, S^2, and T^2.
type HomotopyPushoutTorusReport struct {
	Version                              string `json:"version"`
	PushoutPointBetaVerified             bool   `json:"pushout_point_beta_verified"`
	PushoutDependentApdGlueVerified      bool   `json:"pushout_dependent_apd_glue_verified"`
	SuspensionBoolS1EquivVerified        bool   `json:"suspension_bool_s1_equiv_verified"`
	SuspensionMeridLoopMappedToS1Loop    bool   `json:"suspension_merid_loop_mapped_to_s1_loop"`
	SuspensionMeridWindingNumber         int    `json:"suspension_merid_winding_number"`
	TorusSurfCommutativityVerified       bool   `json:"torus_surf_commutativity_verified"`
	TorusEncodeDecodeRoundTripVerified   bool   `json:"torus_encode_decode_round_trip_verified"`
	TorusPQWinding                       [2]int `json:"torus_pq_winding"`
	TorusQPWinding                       [2]int `json:"torus_qp_winding"`
	TorusCommutatorWinding               [2]int `json:"torus_commutator_winding"`
	WedgeS1S1NonAbelianSeparated         bool   `json:"wedge_s1_s1_non_abelian_separated"`
	MayerVietorisS1Betti                 []int  `json:"mayer_vietoris_s1_betti"`
	MayerVietorisS2Betti                 []int  `json:"mayer_vietoris_s2_betti"`
	MayerVietorisTorusBetti              []int  `json:"mayer_vietoris_torus_betti"`
	MayerVietorisExactnessVerified       bool   `json:"mayer_vietoris_exactness_verified"`
	AllChecksPassed                      bool   `json:"all_checks_passed"`
}

func equalIntSlices(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// VerifyHomotopyPushoutTorusSuite runs deterministic verification of all v0.8.0 theorems for RawGo MVC / flagship integration.
func VerifyHomotopyPushoutTorusSuite() (*HomotopyPushoutTorusReport, error) {
	ctx := NewCubicalContext()
	rep := &HomotopyPushoutTorusReport{
		Version: Version,
	}

	// 1. Homotopy Pushout strict point computation & dependent ApdElimPushoutGlue reduction
	suspSpan := SuspensionSpan(CubicalBool())
	phiMap := SuspensionBoolToS1()
	if err := CubicalCheck(ctx, phiMap, CubicalArrow(SuspensionType(CubicalBool()), CubicalS1Type())); err != nil {
		return nil, fmt.Errorf("SuspensionBoolToS1 check failed: %w", err)
	}
	rep.PushoutPointBetaVerified =
		CubicalDefEq(ctx, CubicalApp(phiMap, North()), CubicalS1Base()) &&
			CubicalDefEq(ctx, CubicalApp(phiMap, South()), CubicalS1Base())

	// Dependent motive over Suspension(Bool) defined via ElimPushout into U_0:
	// Cover_{\Sigma 2} sends North |-> Int, South |-> Int, Merid(true) |-> ua(SuccIntEquiv), Merid(false) |-> refl(Int).
	uaSucc := CubicalUA(CubicalInt(), CubicalInt(), SuccIntEquiv())
	coverGlue := CubicalLam("b_cg", CubicalBool(),
		CubicalBoolElim(
			CubicalLam("_", CubicalBool(), CubicalPath(CubicalUniverse(0), CubicalInt(), CubicalInt())),
			uaSucc,
			CubicalRefl(CubicalInt()),
			CubicalVar("b_cg"),
		),
	)
	coverLeft := CubicalLam("_", CubicalUnit(), CubicalInt())
	coverRight := CubicalLam("_", CubicalUnit(), CubicalInt())
	depMotive := CubicalLam("x_dm", SuspensionType(CubicalBool()),
		ElimPushout(suspSpan, CubicalUniverse(0), coverLeft, coverRight, coverGlue, CubicalVar("x_dm")),
	)
	// Construct a dependent section s : Pi (x : \Sigma 2). Cover(x) sending:
	//   North |-> 0 : Int, South |-> 1 : Int,
	//   Merid(true) |-> <i> ... (ua(SuccInt) transports 0 |-> 1!)
	//   Wait: test ApdElimPushoutGlue directly on both cover (into U_0) and dependent section!
	apdCoverTrue := ApdElimPushoutGlue(suspSpan, CubicalUniverse(0), coverLeft, coverRight, coverGlue, CubicalTrue())
	apdCoverFalse := ApdElimPushoutGlue(suspSpan, CubicalUniverse(0), coverLeft, coverRight, coverGlue, CubicalFalse())

	// Also build a genuinely dependent motive P(x) := Path (\Sigma 2) (\Psi(\Phi(x))) x from SuspensionBoolS1Equiv!
	sbEquiv := SuspensionBoolS1Equiv()
	if err := VerifyCubicalEquivalence(
		ctx,
		sbEquiv,
		[]CubicalTerm{North(), South()},
		[]CubicalTerm{CubicalS1Base()},
	); err != nil {
		return nil, fmt.Errorf("SuspensionBoolS1Equiv equivalence verification failed: %w", err)
	}
	rep.SuspensionBoolS1EquivVerified = true

	// Extract the dependent ElimPushout inside sbEquiv.Retract and verify ApdElimPushoutGlue on true and false!
	retMotive := CubicalLam("x_ret", SuspensionType(CubicalBool()),
		CubicalPath(
			SuspensionType(CubicalBool()),
			CubicalApp(sbEquiv.Inverse, CubicalApp(sbEquiv.Forward, CubicalVar("x_ret"))),
			CubicalVar("x_ret"),
		),
	)
	uL := "u_apd_l"
	uR := "u_apd_r"
	depLeft := CubicalLam(uL, CubicalUnit(),
		CubicalUnitElim(
			CubicalLam(uL, CubicalUnit(), CubicalApp(retMotive, PushInl(CubicalVar(uL)))),
			CubicalRefl(North()),
			CubicalVar(uL),
		),
	)
	mFalse := Merid(CubicalFalse(), CubicalBool())
	depRight := CubicalLam(uR, CubicalUnit(),
		CubicalUnitElim(
			CubicalLam(uR, CubicalUnit(), CubicalApp(retMotive, PushInr(CubicalVar(uR)))),
			mFalse,
			CubicalVar(uR),
		),
	)
	// Extract glueFn from sbEquiv.Retract body (ElimPushout.T5)
	retElim := *sbEquiv.Retract.T2
	depGlueFn := *retElim.T5
	apdDepTrue := ApdElimPushoutGlue(suspSpan, retMotive, depLeft, depRight, depGlueFn, CubicalTrue())
	apdDepFalse := ApdElimPushoutGlue(suspSpan, retMotive, depLeft, depRight, depGlueFn, CubicalFalse())
	wantDepPathTy := CubicalPathP(
		"i_chk_apd",
		CubicalApp(retMotive, PushGlueAt(suspSpan, CubicalTrue(), IntervalVar("i_chk_apd"))),
		CubicalApp(depLeft, CubicalStar()),
		CubicalApp(depRight, CubicalStar()),
	)
	if err := CubicalCheck(ctx, apdDepTrue, wantDepPathTy); err != nil {
		return nil, fmt.Errorf("dependent ApdElimPushoutGlue check failed: %w", err)
	}
	_ = depMotive
	rep.PushoutDependentApdGlueVerified =
		CubicalDefEq(ctx, apdCoverTrue, CubicalApp(coverGlue, CubicalTrue())) &&
			CubicalDefEq(ctx, apdCoverFalse, CubicalApp(coverGlue, CubicalFalse())) &&
			CubicalDefEq(ctx, apdDepTrue, CubicalApp(depGlueFn, CubicalTrue())) &&
			CubicalDefEq(ctx, apdDepFalse, CubicalApp(depGlueFn, CubicalFalse()))

	// Verify merid(true) . merid(false)^{-1} |-> loop in S^1!
	meridLoop := SuspensionBoolFundamentalLoop()
	mappedLoop := CubicalPathLam("i_ml", CubicalApp(phiMap, CubicalPathApp(meridLoop, IntervalVar("i_ml"))))
	wn, _, err := WindingNumberS1(mappedLoop)
	if err != nil {
		return nil, fmt.Errorf("WindingNumberS1(Phi(merid(true).merid(false)^-1)) failed: %w", err)
	}
	rep.SuspensionMeridWindingNumber = wn
	rep.SuspensionMeridLoopMappedToS1Loop = CubicalDefEq(ctx, mappedLoop, CubicalS1LoopPath()) && wn == 1

	// 2. Higher Inductive 2-Torus T^2 & Figure-Eight Wedge S^1 \vee S^1 Separation
	twRep, err := VerifyTorusVsFigureEightWedge()
	if err != nil {
		return nil, err
	}
	// Test additional signed winding grid (-2, 3) round-trip
	resNeg2Pos3, err := EncodeDecodeTorusFundamentalGroup(DecodeTorusWinding(-2, 3))
	if err != nil {
		return nil, err
	}
	rep.TorusSurfCommutativityVerified = twRep.TorusSurfTypechecked &&
		twRep.TorusSurfSliceEncodeConstantOK &&
		twRep.TorusPQWinding == [2]int{1, 1} &&
		twRep.TorusQPWinding == [2]int{1, 1} &&
		twRep.TorusCommutatorWinding == [2]int{0, 0}
	rep.TorusEncodeDecodeRoundTripVerified = resNeg2Pos3.RoundTripEncodeVerify &&
		resNeg2Pos3.DeltaP == -2 && resNeg2Pos3.DeltaQ == 3
	rep.TorusPQWinding = twRep.TorusPQWinding
	rep.TorusQPWinding = twRep.TorusQPWinding
	rep.TorusCommutatorWinding = twRep.TorusCommutatorWinding
	rep.WedgeS1S1NonAbelianSeparated = twRep.WedgeNonAbelianSeparated && twRep.NonCommutingTorusCoverRejected

	// 3. Synthetic Mayer-Vietoris Homology over S^1, S^2, and T^2
	mvS1, err := ComputeMayerVietorisPushout(NewCircleMayerVietorisSpan())
	if err != nil {
		return nil, fmt.Errorf("Mayer-Vietoris S^1 failed: %w", err)
	}
	mvS2, err := ComputeMayerVietorisPushout(NewSphere2MayerVietorisSpan())
	if err != nil {
		return nil, fmt.Errorf("Mayer-Vietoris S^2 failed: %w", err)
	}
	mvT2, err := ComputeMayerVietorisPushout(NewTorusMayerVietorisSpan())
	if err != nil {
		return nil, fmt.Errorf("Mayer-Vietoris T^2 failed: %w", err)
	}

	rep.MayerVietorisS1Betti = mvS1.PushoutBetti
	rep.MayerVietorisS2Betti = mvS2.PushoutBetti
	rep.MayerVietorisTorusBetti = mvT2.PushoutBetti
	rep.MayerVietorisExactnessVerified =
		equalIntSlices(mvS1.PushoutBetti, []int{1, 1}) && mvS1.ConeCrossCheckMatch && mvS1.EulerCharacteristic == 0 &&
			equalIntSlices(mvS2.PushoutBetti, []int{1, 0, 1}) && mvS2.ConeCrossCheckMatch && mvS2.EulerCharacteristic == 2 &&
			equalIntSlices(mvT2.PushoutBetti, []int{1, 2, 1}) && mvT2.ConeCrossCheckMatch && mvT2.EulerCharacteristic == 0

	rep.AllChecksPassed = rep.PushoutPointBetaVerified &&
		rep.PushoutDependentApdGlueVerified &&
		rep.SuspensionBoolS1EquivVerified &&
		rep.SuspensionMeridLoopMappedToS1Loop &&
		rep.TorusSurfCommutativityVerified &&
		rep.TorusEncodeDecodeRoundTripVerified &&
		rep.WedgeS1S1NonAbelianSeparated &&
		rep.MayerVietorisExactnessVerified

	if !rep.AllChecksPassed {
		return rep, fmt.Errorf("homotopy pushout & torus suite incomplete: %+v", rep)
	}
	return rep, nil
}
