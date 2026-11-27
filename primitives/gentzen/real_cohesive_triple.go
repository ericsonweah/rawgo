package gentzen

import (
	"errors"
	"fmt"
)

var (
	// ErrSharpCohesiveElimForbidden indicates an attempt to eliminate Sharp(A) (unsharp)
	// on a cohesive/contingent term outside a crisp context (refuting Sharp(A) -> A collapse).
	ErrSharpCohesiveElimForbidden = errors.New("gentzen/cohesive: unsharp elimination requires crisp context (cohesive Sharp(A) -> A forbidden)")
	// ErrShapeNonDiscreteTarget indicates an attempt to eliminate Shape(A) into a non-discrete cohesive type.
	ErrShapeNonDiscreteTarget = errors.New("gentzen/cohesive: ShapeElim target family must be crisp-discrete / shape-modal")
)

const (
	// CubicalKindModalSharp represents Shulman's codiscrete monad Sharp(A) (\sharp A), right adjoint to Flat (\flat \dashv \sharp).
	CubicalKindModalSharp CubicalKind = "modal_sharp"
	// CubicalKindSharpIntro represents crisp-coinductive introduction sharp(t) : Sharp(A) (demoting Gamma -> Delta).
	CubicalKindSharpIntro CubicalKind = "sharp_intro"
	// CubicalKindUnsharp represents crisp elimination unsharp(u) : A permitted ONLY when Delta | . |- u : Sharp(A).
	CubicalKindUnsharp CubicalKind = "unsharp"

	// CubicalKindShape represents Shulman's shape modality Shape(A) (\Pi_{shape} A), left adjoint to Flat (\Pi_{shape} \dashv \flat).
	CubicalKindShape CubicalKind = "modal_shape"
	// CubicalKindShapeIntro represents cohesive shape introduction shape(a) : Shape(A).
	CubicalKindShapeIntro CubicalKind = "shape_intro"
	// CubicalKindShapeElim represents discrete shape elimination ShapeElim(C, p, x. body) into crisp-discrete / Flat families.
	CubicalKindShapeElim CubicalKind = "shape_elim"
	// CubicalKindShapeContract represents the Real-Cohesion path contraction shapeIntervalContract(r) : Path(Shape(IntervalType), shape(0_I), shape(r)).
	CubicalKindShapeContract CubicalKind = "shape_interval_contract"

	// CubicalKindCohesiveInterval represents the continuous real/cohesive unit interval space IntervalType : U_0.
	CubicalKindCohesiveInterval CubicalKind = "cohesive_interval"
	// CubicalKindCohesiveIntervalZero represents left endpoint 0_I : IntervalType.
	CubicalKindCohesiveIntervalZero CubicalKind = "cohesive_interval_zero"
	// CubicalKindCohesiveIntervalOne represents right endpoint 1_I : IntervalType.
	CubicalKindCohesiveIntervalOne CubicalKind = "cohesive_interval_one"
	// CubicalKindCohesiveIntervalMid represents dyadic midpoint mid(x, y) : IntervalType for x, y : IntervalType.
	CubicalKindCohesiveIntervalMid CubicalKind = "cohesive_interval_mid"

	// CubicalKindUnit represents the discrete terminal/unit type 1 : U_0.
	CubicalKindUnit CubicalKind = "unit"
	// CubicalKindStar represents the canonical inhabitant star : 1.
	CubicalKindStar CubicalKind = "star"
	// CubicalKindUnitElim represents dependent elimination UnitElim(motive, onStar, target) over 1.
	CubicalKindUnitElim CubicalKind = "unit_elim"
)

// --- 1. Dual-Context Promotion for Sharp Coinduction (Delta, Gamma^flat | .) ---

func (c CubicalContext) promoteAllToCrisp() CubicalContext {
	_, nc, nd, ni, ncl := c.cloneMaps()
	for k, v := range c.Vars {
		nc[k] = v
		delete(nd, k)
		if ncl != nil {
			delete(ncl, k)
		}
	}
	return CubicalContext{
		Vars:        make(map[string]CubicalTerm),
		CrispVars:   nc,
		CrispDefs:   nd,
		Intervals:   ni,
		clearedVars: ncl,
	}
}

// PromoteToCrisp moves all cohesive hypotheses from Gamma into the crisp context Delta (Delta, Gamma^flat ; . ; Xi),
// modeling Shulman's crisp-demotion context transition when entering SharpIntro.
func (d DualModalContext) PromoteToCrisp() DualModalContext {
	return fromCubicalContext(d.toCubicalContext().promoteAllToCrisp())
}

// --- 2. Unit Type (1) & Continuous Cohesive Interval Space (IntervalType) ---

// CubicalUnit constructs the discrete singleton type 1 : U_0.
func CubicalUnit() CubicalTerm { return CubicalTerm{Kind: CubicalKindUnit} }

// CubicalStar constructs the canonical point star : 1.
func CubicalStar() CubicalTerm { return CubicalTerm{Kind: CubicalKindStar} }

// CubicalUnitElim constructs dependent elimination UnitElim(motive, onStar, target) over 1.
func CubicalUnitElim(motive, onStar, target CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindUnitElim,
		T1:   boxCubical(motive),
		T2:   boxCubical(onStar),
		T3:   boxCubical(target),
	}
}

// CohesiveIntervalType constructs the cohesive continuum interval space IntervalType : U_0.
// Unlike Bool/Nat, IntervalType is non-discrete and cohesive; under Shape, Real-Cohesion contracts it to 1.
func CohesiveIntervalType() CubicalTerm { return CubicalTerm{Kind: CubicalKindCohesiveInterval} }

// IntervalType is an alias for CohesiveIntervalType() (\mathbb{I} : U_0).
func IntervalType() CubicalTerm { return CohesiveIntervalType() }

// IntervalZeroTerm constructs cohesive endpoint 0_I : IntervalType.
func IntervalZeroTerm() CubicalTerm { return CubicalTerm{Kind: CubicalKindCohesiveIntervalZero} }

// IntervalOneTerm constructs cohesive endpoint 1_I : IntervalType.
func IntervalOneTerm() CubicalTerm { return CubicalTerm{Kind: CubicalKindCohesiveIntervalOne} }

// IntervalMidpoint constructs the cohesive dyadic midpoint mid(a, b) : IntervalType for a, b : IntervalType.
func IntervalMidpoint(a, b CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindCohesiveIntervalMid,
		T1:   boxCubical(a),
		T2:   boxCubical(b),
	}
}

// --- 3. Shulman's Adjoint Triple Constructors: Shape (\Pi_{shape}) -| Flat (\flat) -| Sharp (\sharp) ---

// FlatType constructs Shulman's coreflective discrete/crisp comonad \flat A (harmonized with crisp necessity \Box A).
// Formation rule: Delta ; . |- A : U_k  ==>  Delta ; Gamma |- FlatType(A) : U_k.
func FlatType(A CubicalTerm) CubicalTerm { return ModalBox(A) }

// FlatIntro constructs crisp flat introduction flat(t) : FlatType(A) (requiring Gamma-free crisp t).
func FlatIntro(t CubicalTerm) CubicalTerm { return BoxIntro(t) }

// DecodeFlatIntro extracts the inner crisp witness t from a normalized flat(t) term.
func DecodeFlatIntro(t CubicalTerm) (CubicalTerm, bool) { return DecodeBoxIntro(t) }

// LetFlat constructs dependent or non-dependent comonadic elimination letflat x = u in body.
func LetFlat(x string, flatTerm, motive, body CubicalTerm) CubicalTerm {
	return LetBox(x, flatTerm, motive, body)
}

// FlatCounit constructs counit_flat : FlatType(A) -> A (\u : Flat(A). letflat x = u in x).
func FlatCounit(A CubicalTerm) CubicalTerm { return ModalCounitT(A) }

// FlatComul constructs comul_flat : FlatType(A) -> FlatType(FlatType(A)) (\u : Flat(A). letflat x = u in flat(flat(x))).
func FlatComul(A CubicalTerm) CubicalTerm { return ModalComul4(A) }

// FlatMap lifts a crisp map f :: A -> B to FlatType(A) -> FlatType(B).
func FlatMap(A, B, crispFn CubicalTerm) CubicalTerm { return ModalBoxMap(A, B, crispFn) }

// SharpType constructs Shulman's codiscrete monad \sharp A, right adjoint to \flat (\flat \dashv \sharp).
// Formation rule: Delta ; . |- A : U_k  ==>  Delta ; Gamma |- SharpType(A) : U_k.
func SharpType(A CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindModalSharp, T1: boxCubical(A)}
}

// SharpIntro constructs crisp-coinductive introduction sharp(t) : SharpType(A).
// Typing rule (Shulman 2018, Section 3):
//
//	Delta ; . |- A : U_k
//	Delta, Gamma^flat ; . |- t : A
//	------------------------------------
//	Delta ; Gamma |- SharpIntro(t) : SharpType(A)
func SharpIntro(t CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindSharpIntro, T1: boxCubical(t)}
}

// DecodeSharpIntro extracts the inner witness t from a normalized sharp(t) term.
func DecodeSharpIntro(t CubicalTerm) (CubicalTerm, bool) {
	if t.Kind == CubicalKindSharpIntro && t.T1 != nil {
		return *t.T1, true
	}
	return CubicalTerm{}, false
}

// EtaSharp applies the cohesive sharp unit to any cohesive term a : A, yielding sharp(a) : SharpType(A).
func EtaSharp(a CubicalTerm) CubicalTerm {
	return SharpIntro(a)
}

// SharpUnit constructs the cohesive unit combinator \eta_\sharp : A -> SharpType(A) (\a : A. sharp(a)).
func SharpUnit(A CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	a := freshCubicalName("a_su", avoid)
	return CubicalLam(a, A, SharpIntro(CubicalVar(a)))
}

// Unsharp constructs crisp sharp elimination unsharp(u) : A.
// Typing rule (Shulman 2018):
//
//	Delta ; . |- u : SharpType(A)
//	----------------------------------
//	Delta ; Gamma |- Unsharp(u) : A
//
// Critically, u is checked in crisp context Delta ; . — any cohesive variable z : Sharp(A) in Gamma
// is rejected fail-closed with ErrSharpCohesiveElimForbidden, refuting naive Sharp(A) -> A collapse!
func Unsharp(u CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindUnsharp, T1: boxCubical(u)}
}

// LetSharpCrisp constructs crisp let-elimination (let sharp x := u in body) when Delta ; . |- u : SharpType(A),
// binding crisp x :: A in Delta for body (and rejecting cohesive u in Gamma with ErrSharpCohesiveElimForbidden).
func LetSharpCrisp(x string, sharpTerm, motive, body CubicalTerm) CubicalTerm {
	return LetBox(x, BoxIntro(Unsharp(sharpTerm)), motive, body)
}

// SharpMult constructs codiscrete monad multiplication \mu_\sharp : Sharp(Sharp(A)) -> Sharp(A):
//
//	\zz : Sharp(Sharp(A)). sharp(unsharp(unsharp(zz)))
func SharpMult(A CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	zz := freshCubicalName("zz_sm", avoid)
	return CubicalLam(zz, SharpType(SharpType(A)),
		SharpIntro(Unsharp(Unsharp(CubicalVar(zz)))),
	)
}

// SharpAp constructs codiscrete modal applicative functoriality Sharp(A -> B) -> Sharp(A) -> Sharp(B):
//
//	\uf : Sharp(A -> B). \ua : Sharp(A). sharp((unsharp uf) (unsharp ua))
func SharpAp(A, B CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	uf := freshCubicalName("uf_sa", avoid)
	avoid[uf] = true
	ua := freshCubicalName("ua_sa", avoid)
	return CubicalLam(uf, SharpType(CubicalArrow(A, B)),
		CubicalLam(ua, SharpType(A),
			SharpIntro(CubicalApp(Unsharp(CubicalVar(uf)), Unsharp(CubicalVar(ua)))),
		),
	)
}

// SharpMap lifts a crisp function f :: A -> B to SharpType(A) -> SharpType(B):
//
//	\ua : Sharp(A). sharp(f (unsharp ua))
func SharpMap(A, B, crispFn CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	collectFreeTermVars(&crispFn, avoid)
	ua := freshCubicalName("ua_smap", avoid)
	return CubicalLam(ua, SharpType(A),
		SharpIntro(CubicalApp(crispFn, Unsharp(CubicalVar(ua)))),
	)
}

// FlatToSharp constructs the canonical discrete-to-codiscrete comparison map FlatType(A) -> SharpType(A):
//
//	\u : Flat(A). letflat x = u in sharp(x)
func FlatToSharp(A CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	u := freshCubicalName("u_fs", avoid)
	avoid[u] = true
	x := freshCubicalName("x_fs", avoid)
	return CubicalLam(u, FlatType(A),
		LetFlat(x, CubicalVar(u), SharpType(A), SharpIntro(CubicalVar(x))),
	)
}

// ShapeType constructs Shulman's shape modality \Pi_{shape}(A), left adjoint to \flat (\Pi_{shape} \dashv \flat).
// Formation rule: Delta ; Gamma |- A : U_k  ==>  Delta ; Gamma |- ShapeType(A) : U_k.
func ShapeType(A CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindShape, T1: boxCubical(A)}
}

// ShapeIntro constructs cohesive shape introduction shape(a) : ShapeType(A) for cohesive a : A.
func ShapeIntro(a CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindShapeIntro, T1: boxCubical(a)}
}

// DecodeShapeIntro extracts the inner witness a from a normalized shape(a) term.
func DecodeShapeIntro(t CubicalTerm) (CubicalTerm, bool) {
	if t.Kind == CubicalKindShapeIntro && t.T1 != nil {
		return *t.T1, true
	}
	return CubicalTerm{}, false
}

// ShapeUnit constructs the cohesive shape unit \eta_{\Pi} : A -> ShapeType(A) (\a : A. shape(a)).
func ShapeUnit(A CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	a := freshCubicalName("a_sh", avoid)
	return CubicalLam(a, A, ShapeIntro(CubicalVar(a)))
}

// ShapeIntervalContract constructs the Real-Cohesion path contraction witness
// shapeIntervalContract(r) : Path(Shape(IntervalType), shape(0_I), shape(r)) for any r : IntervalType,
// computing judgmentally to refl(shape(0_I)) when r === 0_I.
func ShapeIntervalContract(r CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindShapeContract, T1: boxCubical(r)}
}

// ShapeLinePath maps any continuous cubical interval line (ivar : I |- lineBody : A) into a path
// <ivar> shape(lineBody) : Path(Shape(A), shape(lineBody[0/ivar]), shape(lineBody[1/ivar])).
func ShapeLinePath(ivar string, lineBody CubicalTerm) CubicalTerm {
	return CubicalPathLam(ivar, ShapeIntro(lineBody))
}

// ShapeCohesiveCurvePath contracts any continuous curve gamma : IntervalType -> A into a homotopy path
// in ShapeType(A) connecting shape(gamma(0_I)) to shape(gamma(1_I)) via the Real-Cohesion Axiom!
func ShapeCohesiveCurvePath(A, gamma CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&gamma, avoid)
	tVar := freshCubicalName("t_sc", avoid)

	avoidI := make(map[string]bool)
	collectFreeIntervalVars(&A, avoidI)
	collectFreeIntervalVars(&gamma, avoidI)
	iVar := freshCubicalName("i_sc", avoidI)

	contractOne := ShapeIntervalContract(IntervalOneTerm())
	return CubicalPathLam(iVar,
		ShapeElim(
			ShapeType(A),
			CubicalPathApp(contractOne, IntervalVar(iVar)),
			tVar,
			ShapeIntro(CubicalApp(gamma, CubicalVar(tVar))),
		),
	)
}

// ShapeElim constructs discrete elimination ShapeElim(targetOrMotive, shapeTerm, x, body) over p : ShapeType(A).
// targetOrMotive may be a crisp-discrete target type D : U_l (e.g. Flat(B), Bool, Nat, Int, Unit, Shape(X))
// or a dependent family (\z : Shape(A). P(z)) : Shape(A) -> U_l whose fibers P(z) are crisp-discrete.
// Attempting to eliminate Shape(A) into a non-discrete cohesive type (such as IntervalType, S^1, Sharp(B),
// or an arbitrary cohesive type variable A) fails closed with ErrShapeNonDiscreteTarget!
func ShapeElim(targetOrMotive, shapeTerm CubicalTerm, x string, body CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindShapeElim,
		Name: x,
		T1:   boxCubical(shapeTerm),
		T2:   boxCubical(targetOrMotive),
		T3:   boxCubical(body),
	}
}

// IsCrispDiscreteType reports whether ty is verified crisp-discrete / shape-modal in ctx.
func IsCrispDiscreteType(ctx DualModalContext, ty CubicalTerm) bool {
	return isShapeDiscreteType(ctx.toCubicalContext(), ty)
}

func isShapeDiscreteType(ctx CubicalContext, ty CubicalTerm) bool {
	nf := CubicalNormalize(ctx, ty)
	switch nf.Kind {
	case CubicalKindModalBox, CubicalKindShape,
		CubicalKindUnit, CubicalKindBool, CubicalKindNat, CubicalKindInt:
		return true
	case CubicalKindPi:
		if nf.T1 == nil || nf.T2 == nil {
			return false
		}
		bName := nf.Name
		if bName == "" || bName == "_" {
			bName = freshModalBoundVar(ctx, "x_disc", nf.T2)
		}
		cod := substTermInCubical(*nf.T2, nf.Name, CubicalVar(bName))
		return isShapeDiscreteType(ctx.withVar(bName, *nf.T1), cod)
	case CubicalKindSigma:
		if nf.T1 == nil || nf.T2 == nil {
			return false
		}
		if !isShapeDiscreteType(ctx, *nf.T1) {
			return false
		}
		bName := nf.Name
		if bName == "" || bName == "_" {
			bName = freshModalBoundVar(ctx, "x_sdisc", nf.T2)
		}
		cod := substTermInCubical(*nf.T2, nf.Name, CubicalVar(bName))
		return isShapeDiscreteType(ctx.withVar(bName, *nf.T1), cod)
	case CubicalKindPathP:
		if nf.T1 == nil {
			return false
		}
		return isShapeDiscreteType(ctx.withInterval(nf.Name), *nf.T1)
	default:
		return false
	}
}

// --- 4. Kernel Normalization, Eta-Reduction, Kan Transport, and Type-Checking Hooks ---

func normalizeRealCohesiveTransp(ctx CubicalContext, ivar string, line CubicalTerm, phi IntervalExpr, u0 CubicalTerm) (CubicalTerm, bool) {
	if !isIntervalZero(phi) {
		return CubicalTerm{}, false
	}
	// Codiscrete Kan transport across Sharp:
	// transp (<i> Sharp(A(i))) 0 (sharp(t0)) ->> sharp(transp (<i> A(i)) 0 t0)
	if line.Kind == CubicalKindModalSharp && line.T1 != nil && u0.Kind == CubicalKindSharpIntro && u0.T1 != nil {
		innerTransp := CubicalTransp(ivar, *line.T1, phi, *u0.T1)
		return CubicalNormalize(ctx, SharpIntro(innerTransp)), true
	}
	// Shape Kan transport:
	// transp (<i> Shape(A(i))) 0 (shape(t0)) ->> shape(transp (<i> A(i)) 0 t0)
	if line.Kind == CubicalKindShape && line.T1 != nil && u0.Kind == CubicalKindShapeIntro && u0.T1 != nil {
		innerTransp := CubicalTransp(ivar, *line.T1, phi, *u0.T1)
		return CubicalNormalize(ctx, ShapeIntro(innerTransp)), true
	}
	return normalizePushoutAndTorusTransp(ctx, ivar, line, phi, u0)
}

func tryLetBoxComonadicEta(ctx CubicalContext, xName string, boxed, body CubicalTerm) (CubicalTerm, bool) {
	if xName == "" || xName == "_" {
		return CubicalTerm{}, false
	}
	fvBoxed := make(map[string]bool)
	collectFreeTermVars(&boxed, fvBoxed)
	allowUnderCrispClear := true
	for v := range fvBoxed {
		if _, inGamma := ctx.Vars[v]; inGamma {
			allowUnderCrispClear = false
			break
		}
	}
	fvBoxedI := make(map[string]bool)
	collectFreeIntervalVars(&boxed, fvBoxedI)

	replaced, ok, used := replaceWrappedVarOnly(body, xName, CubicalKindBoxIntro, boxed, fvBoxed, fvBoxedI, allowUnderCrispClear)
	if !ok || !used {
		return CubicalTerm{}, false
	}
	return replaced, true
}

func replaceWrappedVarOnly(
	t CubicalTerm,
	xName string,
	wrapperKind CubicalKind,
	repl CubicalTerm,
	fvRepl map[string]bool,
	fvReplI map[string]bool,
	allowUnderCrispClear bool,
) (CubicalTerm, bool, bool) {
	if t.Kind == wrapperKind && t.T1 != nil && t.T1.Kind == CubicalKindVar && t.T1.Name == xName {
		return repl, true, true
	}
	switch t.Kind {
	case CubicalKindVar:
		if t.Name == xName {
			return t, false, true
		}
		return t, true, false

	case CubicalKindModalBox, CubicalKindBoxIntro, CubicalKindModalSharp, CubicalKindUnsharp, CubicalKindBoxPathDecode, CubicalKindSharpIntro:
		fvT := make(map[string]bool)
		collectFreeTermVars(&t, fvT)
		if !fvT[xName] {
			return t, true, false
		}
		if !allowUnderCrispClear {
			return t, false, true
		}
		cp := t
		usedAny := false
		ptrs := []*CubicalTerm{t.T1, t.T2, t.T3, t.T4}
		outPtrs := []**CubicalTerm{&cp.T1, &cp.T2, &cp.T3, &cp.T4}
		for idx, p := range ptrs {
			if p != nil {
				np, ok, u := replaceWrappedVarOnly(*p, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
				if !ok {
					return t, false, true
				}
				*outPtrs[idx] = boxCubical(np)
				usedAny = usedAny || u
			}
		}
		return cp, true, usedAny

	case CubicalKindPi, CubicalKindLam, CubicalKindSigma:
		n1, ok1, u1 := replaceWrappedVarOnly(*t.T1, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
		if !ok1 {
			return t, false, true
		}
		if t.Name == xName {
			return CubicalTerm{Kind: t.Kind, Name: t.Name, T1: boxCubical(n1), T2: t.T2}, true, u1
		}
		bName := t.Name
		bTerm := *t.T2
		if fvRepl[bName] {
			avoid := make(map[string]bool)
			for k := range fvRepl {
				avoid[k] = true
			}
			collectFreeTermVars(&bTerm, avoid)
			avoid[xName] = true
			fresh := freshCubicalName(bName, avoid)
			bTerm = substTermInCubical(bTerm, bName, CubicalVar(fresh))
			bName = fresh
		}
		n2, ok2, u2 := replaceWrappedVarOnly(bTerm, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
		if !ok2 {
			return t, false, true
		}
		return CubicalTerm{Kind: t.Kind, Name: bName, T1: boxCubical(n1), T2: boxCubical(n2)}, true, u1 || u2

	case CubicalKindLetBox, CubicalKindLetDia, CubicalKindShapeElim:
		n1, ok1, u1 := replaceWrappedVarOnly(*t.T1, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
		if !ok1 {
			return t, false, true
		}
		n2, ok2, u2 := replaceWrappedVarOnly(*t.T2, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
		if !ok2 {
			return t, false, true
		}
		if t.Name == xName {
			return CubicalTerm{Kind: t.Kind, Name: t.Name, T1: boxCubical(n1), T2: boxCubical(n2), T3: t.T3}, true, u1 || u2
		}
		bName := t.Name
		bTerm := *t.T3
		if fvRepl[bName] {
			avoid := make(map[string]bool)
			for k := range fvRepl {
				avoid[k] = true
			}
			collectFreeTermVars(&bTerm, avoid)
			avoid[xName] = true
			fresh := freshCubicalName(bName, avoid)
			bTerm = substTermInCubical(bTerm, bName, CubicalVar(fresh))
			bName = fresh
		}
		n3, ok3, u3 := replaceWrappedVarOnly(bTerm, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
		if !ok3 {
			return t, false, true
		}
		return CubicalTerm{Kind: t.Kind, Name: bName, T1: boxCubical(n1), T2: boxCubical(n2), T3: boxCubical(n3)}, true, u1 || u2 || u3

	case CubicalKindPathP, CubicalKindPathLam, CubicalKindTransp:
		iname := t.Name
		t1 := *t.T1
		if fvReplI[iname] {
			avoid := make(map[string]bool)
			for k := range fvReplI {
				avoid[k] = true
			}
			collectFreeIntervalVars(&t1, avoid)
			freshI := freshCubicalName(iname, avoid)
			t1 = substIntervalInCubical(t1, iname, IntervalVar(freshI))
			iname = freshI
		}
		n1, ok1, u1 := replaceWrappedVarOnly(t1, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
		if !ok1 {
			return t, false, true
		}
		cp := t
		cp.Name = iname
		cp.T1 = boxCubical(n1)
		usedAny := u1
		if t.T2 != nil {
			n2, ok2, u2 := replaceWrappedVarOnly(*t.T2, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
			if !ok2 {
				return t, false, true
			}
			cp.T2 = boxCubical(n2)
			usedAny = usedAny || u2
		}
		if t.T3 != nil {
			n3, ok3, u3 := replaceWrappedVarOnly(*t.T3, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
			if !ok3 {
				return t, false, true
			}
			cp.T3 = boxCubical(n3)
			usedAny = usedAny || u3
		}
		return cp, true, usedAny

	default:
		cp := t
		usedAny := false
		ptrs := []*CubicalTerm{t.T1, t.T2, t.T3, t.T4, t.T5, t.T6}
		outPtrs := []**CubicalTerm{&cp.T1, &cp.T2, &cp.T3, &cp.T4, &cp.T5, &cp.T6}
		for idx, p := range ptrs {
			if p != nil {
				np, ok, u := replaceWrappedVarOnly(*p, xName, wrapperKind, repl, fvRepl, fvReplI, allowUnderCrispClear)
				if !ok {
					return t, false, true
				}
				*outPtrs[idx] = boxCubical(np)
				usedAny = usedAny || u
			}
		}
		return cp, true, usedAny
	}
}

func isNonDependentMotiveType(ctx CubicalContext, motive CubicalTerm) bool {
	mTy, err := CubicalInfer(ctx, motive)
	if err != nil {
		return false
	}
	return CubicalNormalize(ctx, mTy).Kind == CubicalKindUniverse
}

func normalizeRealCohesive(ctx CubicalContext, t CubicalTerm) CubicalTerm {
	switch t.Kind {
	case CubicalKindUnit, CubicalKindStar,
		CubicalKindCohesiveInterval, CubicalKindCohesiveIntervalZero, CubicalKindCohesiveIntervalOne:
		return t

	case CubicalKindUnitElim:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil {
			return t
		}
		target := CubicalNormalize(ctx, *t.T3)
		if target.Kind == CubicalKindStar {
			return CubicalNormalize(ctx, *t.T2)
		}
		return CubicalUnitElim(CubicalNormalize(ctx, *t.T1), CubicalNormalize(ctx, *t.T2), target)

	case CubicalKindCohesiveIntervalMid:
		if t.T1 == nil || t.T2 == nil {
			return t
		}
		a := CubicalNormalize(ctx, *t.T1)
		b := CubicalNormalize(ctx, *t.T2)
		if a.Kind == CubicalKindCohesiveIntervalZero && b.Kind == CubicalKindCohesiveIntervalZero {
			return IntervalZeroTerm()
		}
		if a.Kind == CubicalKindCohesiveIntervalOne && b.Kind == CubicalKindCohesiveIntervalOne {
			return IntervalOneTerm()
		}
		return IntervalMidpoint(a, b)

	case CubicalKindModalSharp:
		if t.T1 == nil {
			return t
		}
		return SharpType(CubicalNormalize(ctx.crispOnly(), *t.T1))

	case CubicalKindSharpIntro:
		if t.T1 == nil {
			return t
		}
		promCtx := ctx.promoteAllToCrisp()
		inner := CubicalNormalize(promCtx, *t.T1)
		// Sharp modal eta: sharp(unsharp(e)) ->> e whenever Delta ; Gamma |- e : Sharp(A) in outer ctx!
		if inner.Kind == CubicalKindUnsharp && inner.T1 != nil {
			if eTy, err := CubicalInfer(ctx, *inner.T1); err == nil {
				if CubicalNormalize(ctx, eTy).Kind == CubicalKindModalSharp {
					return CubicalNormalize(ctx, *inner.T1)
				}
			}
		}
		return SharpIntro(inner)

	case CubicalKindUnsharp:
		if t.T1 == nil {
			return t
		}
		crispCtx := ctx.crispOnly()
		uNF := CubicalNormalize(crispCtx, *t.T1)
		// Sharp modal beta: unsharp(sharp(v)) ->> v
		if uNF.Kind == CubicalKindSharpIntro && uNF.T1 != nil {
			return CubicalNormalize(crispCtx, *uNF.T1)
		}
		return Unsharp(uNF)

	case CubicalKindShape:
		if t.T1 == nil {
			return t
		}
		return ShapeType(CubicalNormalize(ctx, *t.T1))

	case CubicalKindShapeIntro:
		if t.T1 == nil {
			return t
		}
		return ShapeIntro(CubicalNormalize(ctx, *t.T1))

	case CubicalKindShapeContract:
		if t.T1 == nil {
			return t
		}
		rNF := CubicalNormalize(ctx, *t.T1)
		// Computation rule at left endpoint: shapeIntervalContract(0_I) ->> refl(shape(0_I))
		if rNF.Kind == CubicalKindCohesiveIntervalZero {
			return CubicalRefl(ShapeIntro(IntervalZeroTerm()))
		}
		return ShapeIntervalContract(rNF)

	case CubicalKindShapeElim:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil {
			return t
		}
		shapeVal := CubicalNormalize(ctx, *t.T1)
		// Beta reduction: ShapeElim(C, shape(a), x. body) ->> body[x := a]
		if shapeVal.Kind == CubicalKindShapeIntro && shapeVal.T1 != nil {
			return CubicalNormalize(ctx, substTermInCubical(*t.T3, t.Name, *shapeVal.T1))
		}
		motive := CubicalNormalize(ctx, *t.T2)
		elemTy := CubicalUniverse(0)
		if sTy, err := CubicalInfer(ctx, shapeVal); err == nil {
			sTyNF := CubicalNormalize(ctx, sTy)
			if sTyNF.Kind == CubicalKindShape && sTyNF.T1 != nil {
				elemTy = *sTyNF.T1
			}
		}
		body := CubicalNormalize(ctx.withVar(t.Name, elemTy), *t.T3)

		// Universal property eta reduction for non-dependent discrete target C:
		// ShapeElim(C, p, x. E[shape(x)]) ->> E[p] (when every free occurrence of x in body is shape(x)).
		if isNonDependentMotiveType(ctx, motive) {
			if t.Name == "" || t.Name == "_" {
				return body
			}
			fvS := make(map[string]bool)
			collectFreeTermVars(&shapeVal, fvS)
			allowUnderCrisp := true
			for v := range fvS {
				if _, inGamma := ctx.Vars[v]; inGamma {
					allowUnderCrisp = false
					break
				}
			}
			fvSI := make(map[string]bool)
			collectFreeIntervalVars(&shapeVal, fvSI)
			if replaced, ok, _ := replaceWrappedVarOnly(body, t.Name, CubicalKindShapeIntro, shapeVal, fvS, fvSI, allowUnderCrisp); ok {
				return CubicalNormalize(ctx, replaced)
			}
		}
		return ShapeElim(motive, shapeVal, t.Name, body)

	default:
		return normalizePushoutAndTorus(ctx, t)
	}
}

func checkRealCohesiveIntro(ctx CubicalContext, term, wantNF CubicalTerm) (bool, error) {
	if term.Kind == CubicalKindSharpIntro && wantNF.Kind == CubicalKindModalSharp {
		if term.T1 == nil || wantNF.T1 == nil {
			return true, ErrCubicalTypeMismatch
		}
		// Verify Sharp(A) is well-formed in crisp context (Delta ; . |- A : U_k)
		if _, err := inferUniverseLevel(ctx.crispOnly(), *wantNF.T1); err != nil {
			return true, err
		}
		// Check body inside promoted crisp context Delta, Gamma^flat ; . |- t : A
		return true, CubicalCheck(ctx.promoteAllToCrisp(), *term.T1, *wantNF.T1)
	}
	if term.Kind == CubicalKindShapeIntro && wantNF.Kind == CubicalKindShape {
		if term.T1 == nil || wantNF.T1 == nil {
			return true, ErrCubicalTypeMismatch
		}
		if _, err := inferUniverseLevel(ctx, wantNF); err != nil {
			return true, err
		}
		return true, CubicalCheck(ctx, *term.T1, *wantNF.T1)
	}
	return checkPushoutAndTorusIntro(ctx, term, wantNF)
}

func inferRealCohesive(ctx CubicalContext, term CubicalTerm) (CubicalTerm, error) {
	switch term.Kind {
	case CubicalKindUnit, CubicalKindCohesiveInterval:
		return CubicalUniverse(0), nil

	case CubicalKindStar:
		return CubicalUnit(), nil

	case CubicalKindUnitElim:
		if term.T1 == nil || term.T2 == nil || term.T3 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		mTy, err := CubicalInfer(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		mNF := CubicalNormalize(ctx, mTy)
		if mNF.Kind != CubicalKindPi || CubicalNormalize(ctx, *mNF.T1).Kind != CubicalKindUnit {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if CubicalNormalize(ctx.withVar(mNF.Name, CubicalUnit()), *mNF.T2).Kind != CubicalKindUniverse {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := CubicalCheck(ctx, *term.T2, CubicalApp(*term.T1, CubicalStar())); err != nil {
			return CubicalTerm{}, err
		}
		if err := CubicalCheck(ctx, *term.T3, CubicalUnit()); err != nil {
			return CubicalTerm{}, err
		}
		return CubicalNormalize(ctx, CubicalApp(*term.T1, *term.T3)), nil

	case CubicalKindCohesiveIntervalZero, CubicalKindCohesiveIntervalOne:
		return CohesiveIntervalType(), nil

	case CubicalKindCohesiveIntervalMid:
		if term.T1 == nil || term.T2 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := CubicalCheck(ctx, *term.T1, CohesiveIntervalType()); err != nil {
			return CubicalTerm{}, err
		}
		if err := CubicalCheck(ctx, *term.T2, CohesiveIntervalType()); err != nil {
			return CubicalTerm{}, err
		}
		return CohesiveIntervalType(), nil

	case CubicalKindModalSharp:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		// Formation: Delta ; . |- A : U_k  ==>  Delta ; Gamma |- Sharp(A) : U_k
		lvl, err := inferUniverseLevel(ctx.crispOnly(), *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		return CubicalUniverse(lvl), nil

	case CubicalKindSharpIntro:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		promCtx := ctx.promoteAllToCrisp()
		innerTy, err := CubicalInfer(promCtx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		innerTyNF := CubicalNormalize(promCtx, innerTy)
		// Ensure A is well-formed in the OUTER crisp context Delta ; . |- A : U_k
		if _, err := inferUniverseLevel(ctx.crispOnly(), innerTyNF); err != nil {
			return CubicalTerm{}, err
		}
		return SharpType(CubicalNormalize(ctx.crispOnly(), innerTyNF)), nil

	case CubicalKindUnsharp:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		// CRITICAL Shulman rule: unsharp(u) checks u in crisp context Delta ; .!
		crispCtx := ctx.crispOnly()
		uTy, err := CubicalInfer(crispCtx, *term.T1)
		if err != nil {
			if errors.Is(err, ErrModalContingentVarInBox) {
				return CubicalTerm{}, fmt.Errorf("%w: %w", ErrSharpCohesiveElimForbidden, err)
			}
			return CubicalTerm{}, err
		}
		uNF := CubicalNormalize(crispCtx, uTy)
		if uNF.Kind != CubicalKindModalSharp || uNF.T1 == nil {
			return CubicalTerm{}, fmt.Errorf("%w: unsharp expects Sharp(A), got %s", ErrCubicalTypeMismatch, uNF.Kind)
		}
		return *uNF.T1, nil

	case CubicalKindShape:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		lvl, err := inferUniverseLevel(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		return CubicalUniverse(lvl), nil

	case CubicalKindShapeIntro:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		aTy, err := CubicalInfer(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		if _, err := inferUniverseLevel(ctx, aTy); err != nil {
			return CubicalTerm{}, err
		}
		return ShapeType(CubicalNormalize(ctx, aTy)), nil

	case CubicalKindShapeContract:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		if err := CubicalCheck(ctx, *term.T1, CohesiveIntervalType()); err != nil {
			return CubicalTerm{}, err
		}
		return CubicalPath(
			ShapeType(CohesiveIntervalType()),
			ShapeIntro(IntervalZeroTerm()),
			ShapeIntro(*term.T1),
		), nil

	case CubicalKindShapeElim:
		if term.T1 == nil || term.T2 == nil || term.T3 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		sTy, err := CubicalInfer(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		sNF := CubicalNormalize(ctx, sTy)
		if sNF.Kind != CubicalKindShape || sNF.T1 == nil {
			return CubicalTerm{}, fmt.Errorf("%w: ShapeElim scrutinee must have type Shape(A), got %s", ErrCubicalTypeMismatch, sNF.Kind)
		}
		elemTy := *sNF.T1

		xName := term.Name
		if xName == "" || xName == "_" {
			xName = freshModalBoundVar(ctx, "x_se", term.T2, term.T3)
		}
		bodyCtx := ctx.withVar(xName, elemTy)

		motiveTy, err := CubicalInfer(ctx, *term.T2)
		if err != nil {
			return CubicalTerm{}, err
		}
		motiveTyNF := CubicalNormalize(ctx, motiveTy)

		switch motiveTyNF.Kind {
		case CubicalKindUniverse:
			targetTy := *term.T2
			if !isShapeDiscreteType(ctx, targetTy) {
				return CubicalTerm{}, fmt.Errorf("%w: target type %s is not crisp-discrete", ErrShapeNonDiscreteTarget, CubicalNormalize(ctx, targetTy).Kind)
			}
			if err := CubicalCheck(bodyCtx, *term.T3, targetTy); err != nil {
				return CubicalTerm{}, err
			}
			return CubicalNormalize(ctx, targetTy), nil

		case CubicalKindPi:
			if !CubicalEqual(ctx, *motiveTyNF.T1, sNF) {
				return CubicalTerm{}, fmt.Errorf("%w: ShapeElim motive domain mismatch", ErrCubicalTypeMismatch)
			}
			zVar := motiveTyNF.Name
			if zVar == "" || zVar == "_" {
				zVar = freshModalBoundVar(ctx, "z_se", term.T2, motiveTyNF.T2)
			}
			zCtx := ctx.withVar(zVar, sNF)
			codAtZ := substTermInCubical(*motiveTyNF.T2, motiveTyNF.Name, CubicalVar(zVar))
			if CubicalNormalize(zCtx, codAtZ).Kind != CubicalKindUniverse {
				return CubicalTerm{}, fmt.Errorf("%w: ShapeElim motive must return a Universe", ErrCubicalTypeMismatch)
			}
			fiberAtZ := CubicalApp(*term.T2, CubicalVar(zVar))
			if !isShapeDiscreteType(zCtx, fiberAtZ) {
				return CubicalTerm{}, fmt.Errorf("%w: dependent motive fiber %s is not crisp-discrete", ErrShapeNonDiscreteTarget, CubicalNormalize(zCtx, fiberAtZ).Kind)
			}
			wantBodyTy := CubicalApp(*term.T2, ShapeIntro(CubicalVar(xName)))
			if err := CubicalCheck(bodyCtx, *term.T3, wantBodyTy); err != nil {
				return CubicalTerm{}, err
			}
			return CubicalNormalize(ctx, CubicalApp(*term.T2, *term.T1)), nil

		default:
			return CubicalTerm{}, fmt.Errorf("%w: ShapeElim motive must be Shape(A) -> U_l or U_l, got %s", ErrCubicalTypeMismatch, motiveTyNF.Kind)
		}

	default:
		return inferPushoutAndTorus(ctx, term)
	}
}

// --- 5. Real-Cohesive Adjoint Triple (\Pi_{shape} -| \flat -| \sharp) & Canonical Equivalences ---

// ShapeFlatTranspose constructs the forward hom-adjunction map for (\Pi_{shape} \dashv \flat):
//
//	ShapeFlatTranspose(A, B) : (Shape(A) -> Flat(B)) -> (A -> Flat(B))
//	\h : (Shape(A) -> Flat(B)). \a : A. h (shape(a))
func ShapeFlatTranspose(A, B CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	h := freshCubicalName("h_sft", avoid)
	avoid[h] = true
	a := freshCubicalName("a_sft", avoid)

	dom := CubicalArrow(ShapeType(A), FlatType(B))
	return CubicalLam(h, dom,
		CubicalLam(a, A, CubicalApp(CubicalVar(h), ShapeIntro(CubicalVar(a)))),
	)
}

// FlatShapeUntranspose constructs the inverse hom-adjunction map for (\Pi_{shape} \dashv \flat):
//
//	FlatShapeUntranspose(A, B) : (A -> Flat(B)) -> (Shape(A) -> Flat(B))
//	\g : (A -> Flat(B)). \p : Shape(A). ShapeElim(Flat(B), p, x. g x)
func FlatShapeUntranspose(A, B CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	g := freshCubicalName("g_fsu", avoid)
	avoid[g] = true
	p := freshCubicalName("p_fsu", avoid)
	avoid[p] = true
	x := freshCubicalName("x_fsu", avoid)

	flatB := FlatType(B)
	dom := CubicalArrow(A, flatB)
	return CubicalLam(g, dom,
		CubicalLam(p, ShapeType(A),
			ShapeElim(flatB, CubicalVar(p), x, CubicalApp(CubicalVar(g), CubicalVar(x))),
		),
	)
}

// ShapeFlatAdjunctionEquiv constructs the machine-checked internal hom-equivalence witnessing (\Pi_{shape} \dashv \flat):
//
//	(Shape(A) -> Flat(B)) ≃ (A -> Flat(B))
//
// for any cohesive type A and crisp type B, with judgmental beta-eta round-trip identities (refl!).
func ShapeFlatAdjunctionEquiv(A, B CubicalTerm) CubicalEquiv {
	dom := CubicalArrow(ShapeType(A), FlatType(B))
	cod := CubicalArrow(A, FlatType(B))
	fwd := ShapeFlatTranspose(A, B)
	inv := FlatShapeUntranspose(A, B)

	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	h := freshCubicalName("h_sfe", avoid)
	avoid[h] = true
	g := freshCubicalName("g_sfe", avoid)

	return CubicalEquiv{
		Dom:     dom,
		Cod:     cod,
		Forward: fwd,
		Inverse: inv,
		Section: CubicalLam(g, cod, CubicalRefl(CubicalVar(g))),
		Retract: CubicalLam(h, dom, CubicalRefl(CubicalVar(h))),
	}
}

// FlatSharpTranspose transposes a crisp map f :: Flat(A) -> B across (\flat \dashv \sharp) to A -> Sharp(B):
//
//	\a : A. sharp(f (flat(a)))
//
// Note how entering sharp(...) promotes cohesive a : A into crisp Delta, making flat(a) : Flat(A) well-typed!
func FlatSharpTranspose(A, B, crispFn CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	collectFreeTermVars(&crispFn, avoid)
	a := freshCubicalName("a_fst", avoid)
	return CubicalLam(a, A,
		SharpIntro(CubicalApp(crispFn, FlatIntro(CubicalVar(a)))),
	)
}

// SharpFlatUntranspose untransposes a crisp map g :: A -> Sharp(B) across (\flat \dashv \sharp) to Flat(A) -> B:
//
//	\u : Flat(A). letflat x = u in unsharp(g x)
//
// Note how letflat binds crisp x :: A in Delta, making g(x) : Sharp(B) crisp so unsharp(g(x)) : B is well-typed!
func SharpFlatUntranspose(A, B, crispFn CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	collectFreeTermVars(&crispFn, avoid)
	u := freshCubicalName("u_sfu", avoid)
	avoid[u] = true
	x := freshCubicalName("x_sfu", avoid)
	return CubicalLam(u, FlatType(A),
		LetFlat(x, CubicalVar(u), B, Unsharp(CubicalApp(crispFn, CubicalVar(x)))),
	)
}

// FlatSharpCrispHomEquiv internalizes the crisp hom-adjunction (\flat \dashv \sharp) as a full cubical equivalence:
//
//	Flat(Flat(A) -> B) ≃ Flat(A -> Sharp(B))
//
// for crisp types A, B : U_k, proved via dependent LetFlat + judgmental comonad/monad beta-eta round-trips!
func FlatSharpCrispHomEquiv(A, B CubicalTerm) CubicalEquiv {
	homLeft := CubicalArrow(FlatType(A), B)
	homRight := CubicalArrow(A, SharpType(B))
	dom := FlatType(homLeft)
	cod := FlatType(homRight)

	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	uf := freshCubicalName("uf_fse", avoid)
	avoid[uf] = true
	f := freshCubicalName("f_fse", avoid)
	avoid[f] = true
	ug := freshCubicalName("ug_fse", avoid)
	avoid[ug] = true
	g := freshCubicalName("g_fse", avoid)
	avoid[g] = true
	z := freshCubicalName("z_fse", avoid)

	fwd := CubicalLam(uf, dom,
		LetFlat(f, CubicalVar(uf), cod, FlatIntro(FlatSharpTranspose(A, B, CubicalVar(f)))),
	)
	inv := CubicalLam(ug, cod,
		LetFlat(g, CubicalVar(ug), dom, FlatIntro(SharpFlatUntranspose(A, B, CubicalVar(g)))),
	)

	retMotive := CubicalLam(z, dom,
		CubicalPath(dom, CubicalApp(inv, CubicalApp(fwd, CubicalVar(z))), CubicalVar(z)),
	)
	retract := CubicalLam(uf, dom,
		LetFlat(f, CubicalVar(uf), retMotive, CubicalRefl(FlatIntro(CubicalVar(f)))),
	)

	secMotive := CubicalLam(z, cod,
		CubicalPath(cod, CubicalApp(fwd, CubicalApp(inv, CubicalVar(z))), CubicalVar(z)),
	)
	section := CubicalLam(ug, cod,
		LetFlat(g, CubicalVar(ug), secMotive, CubicalRefl(FlatIntro(CubicalVar(g)))),
	)

	return CubicalEquiv{
		Dom:     dom,
		Cod:     cod,
		Forward: fwd,
		Inverse: inv,
		Section: section,
		Retract: retract,
	}
}

// ShapeBoolEquiv constructs the discrete preservation equivalence \Pi_{shape}(Bool) ≃ Bool.
func ShapeBoolEquiv() CubicalEquiv {
	boolTy := CubicalBool()
	shapeBool := ShapeType(boolTy)

	fwd := CubicalLam("p_sb", shapeBool,
		ShapeElim(boolTy, CubicalVar("p_sb"), "b_sb", CubicalVar("b_sb")),
	)
	inv := ShapeUnit(boolTy)

	section := CubicalLam("b_sec", boolTy, CubicalRefl(CubicalVar("b_sec")))

	retMotive := CubicalLam("z_sb", shapeBool,
		CubicalPath(shapeBool, CubicalApp(inv, CubicalApp(fwd, CubicalVar("z_sb"))), CubicalVar("z_sb")),
	)
	retract := CubicalLam("p_ret", shapeBool,
		ShapeElim(retMotive, CubicalVar("p_ret"), "b_ret", CubicalRefl(ShapeIntro(CubicalVar("b_ret")))),
	)

	return CubicalEquiv{
		Dom:     shapeBool,
		Cod:     boolTy,
		Forward: fwd,
		Inverse: inv,
		Section: section,
		Retract: retract,
	}
}

// BoolToFlatBool constructs the constructive discrete embedding Bool -> Flat(Bool)
// (\b : Bool. BoolElim(\_. Flat(Bool), flat(true), flat(false), b)) without violating crisp Box/Flat rules.
func BoolToFlatBool() CubicalTerm {
	flatBool := FlatType(CubicalBool())
	return CubicalLam("b_bf", CubicalBool(),
		CubicalBoolElim(
			CubicalLam("_", CubicalBool(), flatBool),
			FlatIntro(CubicalTrue()),
			FlatIntro(CubicalFalse()),
			CubicalVar("b_bf"),
		),
	)
}

// ShapeBoolToFlatBool constructs Shape(Bool) -> Flat(Bool) via (\Pi_{shape} \dashv \flat) untransposition
// of BoolToFlatBool, mapping shape(true) -> flat(true) and shape(false) -> flat(false).
func ShapeBoolToFlatBool() CubicalTerm {
	return CubicalApp(FlatShapeUntranspose(CubicalBool(), CubicalBool()), BoolToFlatBool())
}

// ShapeIntervalContractibleEquiv constructs the Real-Cohesion Axiom equivalence \Pi_{shape}(IntervalType) ≃ 1.
func ShapeIntervalContractibleEquiv() CubicalEquiv {
	shapeI := ShapeType(CohesiveIntervalType())
	unitTy := CubicalUnit()
	zeroShape := ShapeIntro(IntervalZeroTerm())

	fwd := CubicalLam("_", shapeI, CubicalStar())
	inv := CubicalLam("_", unitTy, zeroShape)

	secMotive := CubicalLam("u_sic", unitTy, CubicalPath(unitTy, CubicalStar(), CubicalVar("u_sic")))
	section := CubicalLam("u_s", unitTy,
		CubicalUnitElim(secMotive, CubicalRefl(CubicalStar()), CubicalVar("u_s")),
	)

	retMotive := CubicalLam("z_sic", shapeI, CubicalPath(shapeI, zeroShape, CubicalVar("z_sic")))
	retract := CubicalLam("p_sic", shapeI,
		ShapeElim(retMotive, CubicalVar("p_sic"), "r_sic", ShapeIntervalContract(CubicalVar("r_sic"))),
	)

	return CubicalEquiv{
		Dom:     shapeI,
		Cod:     unitTy,
		Forward: fwd,
		Inverse: inv,
		Section: section,
		Retract: retract,
	}
}

// CohesiveIntervalConstancyTheorem proves in the kernel that every cohesive function from IntervalType
// into any crisp-discrete type D is constant along [0_I, 1_I]:
//
//	Pi (f : IntervalType -> D). Path D (f 0_I) (f 1_I)
func CohesiveIntervalConstancyTheorem(discreteTy CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&discreteTy, avoid)
	fVar := freshCubicalName("f_ic", avoid)
	avoid[fVar] = true
	rVar := freshCubicalName("r_ic", avoid)

	avoidI := make(map[string]bool)
	collectFreeIntervalVars(&discreteTy, avoidI)
	iVar := freshCubicalName("i_ic", avoidI)

	dom := CubicalArrow(CohesiveIntervalType(), discreteTy)
	contract01 := ShapeIntervalContract(IntervalOneTerm())
	return CubicalLam(fVar, dom,
		CubicalPathLam(iVar,
			ShapeElim(
				discreteTy,
				CubicalPathApp(contract01, IntervalVar(iVar)),
				rVar,
				CubicalApp(CubicalVar(fVar), CubicalVar(rVar)),
			),
		),
	)
}

// --- 6. Deterministic v0.6.0 Real-Cohesive Verification Suite ---

// RealCohesiveReport summarizes machine-checked Shulman Real-Cohesive HoTT (\Pi_{shape} \dashv \flat \dashv \sharp) proofs.
type RealCohesiveReport struct {
	FlatComonadVerified                 bool   `json:"flat_comonad_verified"`
	SharpMonadAndFunctorVerified        bool   `json:"sharp_monad_and_functor_verified"`
	AdjunctionShapeFlatVerified         bool   `json:"adjunction_shape_flat_verified"`
	AdjunctionFlatSharpCrispVerified    bool   `json:"adjunction_flat_sharp_crisp_verified"`
	ShapeBoolEquivVerified              bool   `json:"shape_bool_equiv_verified"`
	ShapeBoolToFlatBoolTrueVal          bool   `json:"shape_bool_to_flat_bool_true_val"`
	ShapeBoolToFlatBoolFalseVal         bool   `json:"shape_bool_to_flat_bool_false_val"`
	ShapeIntervalContractibleVerified   bool   `json:"shape_interval_contractible_verified"`
	CohesiveContinuityConstancyVerified bool   `json:"cohesive_continuity_constancy_verified"`
	ShapeS1LoopPathConnectedVerified    bool   `json:"shape_s1_loop_path_connected_verified"`
	NaiveSharpCounitRejected            bool   `json:"naive_sharp_counit_rejected"`
	NaiveSharpCounitError               string `json:"naive_sharp_counit_error"`
	NaiveFlatUnitRejected               bool   `json:"naive_flat_unit_rejected"`
	NaiveFlatUnitError                  string `json:"naive_flat_unit_error"`
	ShapeNonDiscreteElimRejected        bool   `json:"shape_non_discrete_elim_rejected"`
	ShapeNonDiscreteElimError           string `json:"shape_non_discrete_elim_error"`
	SharpUnivalenceResult               bool   `json:"sharp_univalence_result"`
	SharpUnivalenceCommutationVerified  bool   `json:"sharp_univalence_commutation_verified"`
	AllChecksPassed                     bool   `json:"all_checks_passed"`
}

// VerifyRealCohesiveSuite machine-checks the complete v0.6.0 Shulman Real-Cohesive HoTT suite:
//  1. Flat comonad (\flat) & Sharp codiscrete monad (\sharp: unit \eta_\sharp, crisp unsharp, multiplication \mu_\sharp, applicative functoriality).
//  2. Adjunction 1 (\Pi_{shape} \dashv \flat): internal hom equivalence (Shape(A) -> Flat(B)) ≃ (A -> Flat(B)) with judgmental beta-eta round-trips.
//  3. Adjunction 2 (\flat \dashv \sharp): crisp hom-adjunction (Flat(A) -> B) ≃_crisp (A -> Sharp(B)) & Flat(Flat(A) -> B) ≃ Flat(A -> Sharp(B)).
//  4. Discrete Preservation vs. Continuous Contraction (No-Collapse & Brouwer Separation):
//     Shape(Bool) ≃ Bool (mapping shape(true)->flat(true), shape(false)->flat(false)), Shape(IntervalType) ≃ 1,
//     constancy of IntervalType -> Flat(Bool), continuous path connectedness along loop in Shape(S^1),
//     and fail-closed rejection of naive cohesive Sharp(A)->A, A->Flat(A), and non-discrete ShapeElim targets.
//  5. Sharp Univalence Commutation: crisp transport along sharp(ua(notEquiv)) computes true -> false.
func VerifyRealCohesiveSuite() (RealCohesiveReport, error) {
	rep := RealCohesiveReport{}
	dctx := NewDualModalContext()
	boolTy := CubicalBool()
	flatBool := FlatType(boolTy)
	sharpBool := SharpType(boolTy)
	notFn := CubicalNotTerm()

	// 1. Flat comonad & Sharp codiscrete monad laws
	counitFlat := FlatCounit(boolTy)
	comulFlat := FlatComul(boolTy)
	if err := ModalCheck(dctx, counitFlat, CubicalArrow(flatBool, boolTy)); err != nil {
		return rep, fmt.Errorf("FlatCounit check failed: %w", err)
	}
	if err := ModalCheck(dctx, comulFlat, CubicalArrow(flatBool, FlatType(flatBool))); err != nil {
		return rep, fmt.Errorf("FlatComul check failed: %w", err)
	}
	rep.FlatComonadVerified = ModalDefEq(dctx, CubicalApp(counitFlat, FlatIntro(CubicalTrue())), CubicalTrue()) &&
		ModalDefEq(dctx, CubicalApp(FlatCounit(flatBool), CubicalApp(comulFlat, FlatIntro(CubicalTrue()))), FlatIntro(CubicalTrue()))

	etaS := SharpUnit(boolTy)
	muS := SharpMult(boolTy)
	apS := SharpAp(boolTy, boolTy)
	f2s := FlatToSharp(boolTy)
	if err := ModalCheck(dctx, etaS, CubicalArrow(boolTy, sharpBool)); err != nil {
		return rep, fmt.Errorf("SharpUnit check failed: %w", err)
	}
	if err := ModalCheck(dctx, muS, CubicalArrow(SharpType(sharpBool), sharpBool)); err != nil {
		return rep, fmt.Errorf("SharpMult check failed: %w", err)
	}
	if err := ModalCheck(dctx, apS, CubicalArrow(SharpType(CubicalArrow(boolTy, boolTy)), CubicalArrow(sharpBool, sharpBool))); err != nil {
		return rep, fmt.Errorf("SharpAp check failed: %w", err)
	}
	if err := ModalCheck(dctx, f2s, CubicalArrow(flatBool, sharpBool)); err != nil {
		return rep, fmt.Errorf("FlatToSharp check failed: %w", err)
	}

	// Verify sharp monad unit & multiplication laws both on concrete sharp(true) AND abstract cohesive z : Sharp(Bool)!
	zCtx := dctx.WithContingent("z_sh", sharpBool)
	leftUnitSharp := ModalDefEq(zCtx, CubicalApp(muS, CubicalApp(SharpUnit(sharpBool), CubicalVar("z_sh"))), CubicalVar("z_sh"))
	rightUnitSharp := ModalDefEq(zCtx, CubicalApp(muS, CubicalApp(SharpMap(boolTy, sharpBool, etaS), CubicalVar("z_sh"))), CubicalVar("z_sh"))
	apEval := ModalNormalize(dctx, CubicalApps(apS, SharpIntro(notFn), EtaSharp(CubicalTrue())))
	rep.SharpMonadAndFunctorVerified = leftUnitSharp && rightUnitSharp &&
		ModalDefEq(dctx, apEval, SharpIntro(CubicalFalse())) &&
		ModalDefEq(dctx, CubicalApp(f2s, FlatIntro(CubicalTrue())), SharpIntro(CubicalTrue()))

	// 2. Adjunction 1 (\Pi_{shape} \dashv \flat): (Shape(A) -> Flat(B)) ≃ (A -> Flat(B))
	//    Verify on abstract cohesive A : U_0, crisp B :: U_0 AND on concrete (Bool, Bool) witnesses!
	adj1AbsCtx := dctx.WithCrisp("B", CubicalUniverse(0)).WithContingent("A", CubicalUniverse(0))
	adj1AbsEquiv := ShapeFlatAdjunctionEquiv(CubicalVar("A"), CubicalVar("B"))
	if err := VerifyCubicalEquivalence(adj1AbsCtx.toCubicalContext(), adj1AbsEquiv, nil, nil); err != nil {
		return rep, fmt.Errorf("abstract ShapeFlatAdjunctionEquiv(A, B) failed: %w", err)
	}

	adj1BoolEquiv := ShapeFlatAdjunctionEquiv(boolTy, boolTy)
	sbToFb := ShapeBoolToFlatBool()
	constFlatTrueOnShape := CubicalLam("_", ShapeType(boolTy), FlatIntro(CubicalTrue()))
	bToFb := BoolToFlatBool()
	constFlatTrueOnBool := CubicalLam("_", boolTy, FlatIntro(CubicalTrue()))
	if err := VerifyCubicalEquivalence(
		dctx.toCubicalContext(),
		adj1BoolEquiv,
		[]CubicalTerm{sbToFb, constFlatTrueOnShape},
		[]CubicalTerm{bToFb, constFlatTrueOnBool},
	); err != nil {
		return rep, fmt.Errorf("concrete ShapeFlatAdjunctionEquiv(Bool, Bool) failed: %w", err)
	}
	rep.AdjunctionShapeFlatVerified = true

	// 3. Adjunction 2 (\flat \dashv \sharp): crisp hom-adjunction (Flat(A) -> B) ≃_crisp (A -> Sharp(B))
	//    Verify BOTH open crisp judgmental round-trips AND internalized Flat(Flat(A)->B) ≃ Flat(A->Sharp(B))!
	adj2CrispCtx := dctx.
		WithCrisp("A", CubicalUniverse(0)).
		WithCrisp("B", CubicalUniverse(0)).
		WithCrisp("f_cr", CubicalArrow(FlatType(CubicalVar("A")), CubicalVar("B"))).
		WithCrisp("g_cr", CubicalArrow(CubicalVar("A"), SharpType(CubicalVar("B"))))

	varA := CubicalVar("A")
	varB := CubicalVar("B")
	trF := FlatSharpTranspose(varA, varB, CubicalVar("f_cr"))
	if err := ModalCheck(adj2CrispCtx.CrispOnly(), trF, CubicalArrow(varA, SharpType(varB))); err != nil {
		return rep, fmt.Errorf("FlatSharpTranspose check failed: %w", err)
	}
	untrTrF := SharpFlatUntranspose(varA, varB, trF)
	if err := ModalCheck(adj2CrispCtx.CrispOnly(), untrTrF, CubicalArrow(FlatType(varA), varB)); err != nil {
		return rep, fmt.Errorf("SharpFlatUntranspose(FlatSharpTranspose(f)) check failed: %w", err)
	}

	untrG := SharpFlatUntranspose(varA, varB, CubicalVar("g_cr"))
	if err := ModalCheck(adj2CrispCtx.CrispOnly(), untrG, CubicalArrow(FlatType(varA), varB)); err != nil {
		return rep, fmt.Errorf("SharpFlatUntranspose check failed: %w", err)
	}
	trUntrG := FlatSharpTranspose(varA, varB, untrG)
	if err := ModalCheck(adj2CrispCtx.CrispOnly(), trUntrG, CubicalArrow(varA, SharpType(varB))); err != nil {
		return rep, fmt.Errorf("FlatSharpTranspose(SharpFlatUntranspose(g)) check failed: %w", err)
	}

	openRoundTripOK := ModalDefEq(adj2CrispCtx.CrispOnly(), untrTrF, CubicalVar("f_cr")) &&
		ModalDefEq(adj2CrispCtx.CrispOnly(), trUntrG, CubicalVar("g_cr"))

	// Also verify internalized FlatSharpCrispHomEquiv(A, B) in abstract crisp context AND on concrete Bool witnesses!
	absCrispAB := dctx.WithCrisp("A", CubicalUniverse(0)).WithCrisp("B", CubicalUniverse(0))
	if err := VerifyCubicalEquivalence(absCrispAB.toCubicalContext(), FlatSharpCrispHomEquiv(varA, varB), nil, nil); err != nil {
		return rep, fmt.Errorf("abstract FlatSharpCrispHomEquiv(A, B) failed: %w", err)
	}
	counitNot := CubicalLam("u_cn", flatBool, LetFlat("b_cn", CubicalVar("u_cn"), boolTy, CubicalApp(notFn, CubicalVar("b_cn"))))
	sharpNot := CubicalLam("b_sn", boolTy, SharpIntro(CubicalApp(notFn, CubicalVar("b_sn"))))
	if err := VerifyCubicalEquivalence(
		dctx.toCubicalContext(),
		FlatSharpCrispHomEquiv(boolTy, boolTy),
		[]CubicalTerm{FlatIntro(counitFlat), FlatIntro(counitNot)},
		[]CubicalTerm{FlatIntro(etaS), FlatIntro(sharpNot)},
	); err != nil {
		return rep, fmt.Errorf("concrete FlatSharpCrispHomEquiv(Bool, Bool) failed: %w", err)
	}
	rep.AdjunctionFlatSharpCrispVerified = openRoundTripOK

	// 4. Discrete Preservation vs. Continuous Contraction & Fail-Closed No-Collapse Separations:
	// (a) Shape(Bool) ≃ Bool and ShapeBoolToFlatBool mapping shape(true)->flat(true), shape(false)->flat(false)
	sbEq := ShapeBoolEquiv()
	if err := VerifyCubicalEquivalence(
		dctx.toCubicalContext(),
		sbEq,
		[]CubicalTerm{ShapeIntro(CubicalTrue()), ShapeIntro(CubicalFalse())},
		[]CubicalTerm{CubicalTrue(), CubicalFalse()},
	); err != nil {
		return rep, fmt.Errorf("ShapeBoolEquiv failed: %w", err)
	}
	evalSBTrue := ModalNormalize(dctx, CubicalApp(sbToFb, ShapeIntro(CubicalTrue())))
	evalSBFalse := ModalNormalize(dctx, CubicalApp(sbToFb, ShapeIntro(CubicalFalse())))
	innerT, okT1 := DecodeFlatIntro(evalSBTrue)
	valT, okT2 := DecodeCubicalBool(innerT)
	innerF, okF1 := DecodeFlatIntro(evalSBFalse)
	valF, okF2 := DecodeCubicalBool(innerF)
	rep.ShapeBoolToFlatBoolTrueVal = valT
	rep.ShapeBoolToFlatBoolFalseVal = valF
	rep.ShapeBoolEquivVerified = okT1 && okT2 && valT && okF1 && okF2 && !valF &&
		!ModalDefEq(dctx, evalSBTrue, evalSBFalse)

	// (b) Real-Cohesion Axiom: Shape(IntervalType) ≃ 1 & constancy of cohesive maps IntervalType -> Flat(Bool)
	sicEq := ShapeIntervalContractibleEquiv()
	if err := VerifyCubicalEquivalence(
		dctx.toCubicalContext(),
		sicEq,
		[]CubicalTerm{
			ShapeIntro(IntervalZeroTerm()),
			ShapeIntro(IntervalOneTerm()),
			ShapeIntro(IntervalMidpoint(IntervalZeroTerm(), IntervalOneTerm())),
		},
		[]CubicalTerm{CubicalStar()},
	); err != nil {
		return rep, fmt.Errorf("ShapeIntervalContractibleEquiv failed: %w", err)
	}
	rep.ShapeIntervalContractibleVerified = !ModalDefEq(dctx, IntervalZeroTerm(), IntervalOneTerm())

	constThm := CohesiveIntervalConstancyTheorem(flatBool)
	wantConstThmTy := CubicalPi("f", CubicalArrow(CohesiveIntervalType(), flatBool),
		CubicalPath(flatBool, CubicalApp(CubicalVar("f"), IntervalZeroTerm()), CubicalApp(CubicalVar("f"), IntervalOneTerm())),
	)
	if err := ModalCheck(dctx, constThm, wantConstThmTy); err != nil {
		return rep, fmt.Errorf("CohesiveIntervalConstancyTheorem check failed: %w", err)
	}
	rep.CohesiveContinuityConstancyVerified = true

	// (c) Continuous path endpoints along loop in S^1 become path-connected in Shape(S^1)
	s1 := CubicalS1Type()
	shapeS1 := ShapeType(s1)
	dctxI := dctx.WithInterval("i_s1")
	s1PtI := CubicalS1Loop(IntervalVar("i_s1"))
	// Connect shape(base) to shape(loop(i_s1)) in Shape(S^1) via De Morgan connection j. shape(loop(i_s1 /\ j)):
	pathToLoopPt := ShapeLinePath("j_s1", CubicalS1Loop(IntervalMeet(IntervalVar("i_s1"), IntervalVar("j_s1"))))
	wantS1ConnTy := CubicalPath(shapeS1, ShapeIntro(CubicalS1Base()), ShapeIntro(s1PtI))
	if err := ModalCheck(dctxI, pathToLoopPt, wantS1ConnTy); err != nil {
		return rep, fmt.Errorf("Shape(S^1) loop point path-connectedness check failed: %w", err)
	}
	shapeLoopClosed := ShapeLinePath("i_sl", CubicalS1Loop(IntervalVar("i_sl")))
	if err := ModalCheck(dctx, shapeLoopClosed, CubicalPath(shapeS1, ShapeIntro(CubicalS1Base()), ShapeIntro(CubicalS1Base()))); err != nil {
		return rep, fmt.Errorf("Shape(S^1) closed loop check failed: %w", err)
	}
	rep.ShapeS1LoopPathConnectedVerified = !ModalDefEq(dctxI, s1PtI, CubicalS1Base())

	// (d) Sound fail-closed kernel rejections of modal/cohesive collapse:
	//     (i)   Naive cohesive counit \z : Sharp(Bool). unsharp(z) : Sharp(Bool) -> Bool MUST be rejected!
	bogusSharpCounit := CubicalLam("z_bad", sharpBool, Unsharp(CubicalVar("z_bad")))
	errSharp := ModalCheck(dctx, bogusSharpCounit, CubicalArrow(sharpBool, boolTy))
	if errSharp != nil && errors.Is(errSharp, ErrSharpCohesiveElimForbidden) {
		rep.NaiveSharpCounitRejected = true
		rep.NaiveSharpCounitError = errSharp.Error()
	} else {
		return rep, fmt.Errorf("CRITICAL: naive cohesive Sharp(Bool)->Bool was not rejected with ErrSharpCohesiveElimForbidden: %v", errSharp)
	}

	//     (ii)  Naive cohesive flat unit \x : Bool. flat(x) : Bool -> Flat(Bool) MUST be rejected!
	bogusFlatUnit := CubicalLam("x_bad", boolTy, FlatIntro(CubicalVar("x_bad")))
	errFlat := ModalCheck(dctx, bogusFlatUnit, CubicalArrow(boolTy, flatBool))
	if errFlat != nil && errors.Is(errFlat, ErrModalContingentVarInBox) {
		rep.NaiveFlatUnitRejected = true
		rep.NaiveFlatUnitError = errFlat.Error()
	} else {
		return rep, fmt.Errorf("CRITICAL: naive cohesive Bool->Flat(Bool) was not rejected with ErrModalContingentVarInBox: %v", errFlat)
	}

	//     (iii) Eliminating Shape(IntervalType) into non-discrete IntervalType (or Sharp(Bool), S^1, bare var A) MUST be rejected!
	bogusShapeToInterval := CubicalLam("p_bad", ShapeType(CohesiveIntervalType()),
		ShapeElim(CohesiveIntervalType(), CubicalVar("p_bad"), "r_bad", CubicalVar("r_bad")),
	)
	errShape1 := ModalCheck(dctx, bogusShapeToInterval, CubicalArrow(ShapeType(CohesiveIntervalType()), CohesiveIntervalType()))

	bogusShapeToSharp := CubicalLam("p_bad2", ShapeType(CohesiveIntervalType()),
		ShapeElim(sharpBool, CubicalVar("p_bad2"), "r_bad2", SharpIntro(CubicalTrue())),
	)
	errShape2 := ModalCheck(dctx, bogusShapeToSharp, CubicalArrow(ShapeType(CohesiveIntervalType()), sharpBool))

	bogusShapeToS1 := CubicalLam("p_bad3", shapeS1,
		ShapeElim(s1, CubicalVar("p_bad3"), "x_bad3", CubicalVar("x_bad3")),
	)
	errShape3 := ModalCheck(dctx, bogusShapeToS1, CubicalArrow(shapeS1, s1))

	absCohesiveACtx := dctx.WithContingent("A_coh", CubicalUniverse(0))
	bogusShapeToVarA := CubicalLam("p_bad4", ShapeType(CubicalVar("A_coh")),
		ShapeElim(CubicalVar("A_coh"), CubicalVar("p_bad4"), "x_bad4", CubicalVar("x_bad4")),
	)
	errShape4 := ModalCheck(absCohesiveACtx, bogusShapeToVarA, CubicalArrow(ShapeType(CubicalVar("A_coh")), CubicalVar("A_coh")))

	if errors.Is(errShape1, ErrShapeNonDiscreteTarget) &&
		errors.Is(errShape2, ErrShapeNonDiscreteTarget) &&
		errors.Is(errShape3, ErrShapeNonDiscreteTarget) &&
		errors.Is(errShape4, ErrShapeNonDiscreteTarget) {
		rep.ShapeNonDiscreteElimRejected = true
		rep.ShapeNonDiscreteElimError = errShape1.Error()
	} else {
		return rep, fmt.Errorf("CRITICAL: non-discrete ShapeElim not rejected: e1=%v e2=%v e3=%v e4=%v", errShape1, errShape2, errShape3, errShape4)
	}

	// 5. Sharp Univalence Commutation:
	//    Bind crisp s_ua :: Sharp(Path(U_0, Bool, Bool)) := sharp(ua(BoolNotEquiv())) in Delta;
	//    verify BOTH:
	//      (a) crisp elimination unsharp(s_ua) transports true : Bool -> false : Bool, AND
	//      (b) Kan transport across i. Sharp((unsharp s_ua) @ i) on sharp(true) reduces to sharp(false),
	//          whose crisp elimination unsharp(...) computes false!
	uaNot := CubicalUA(boolTy, boolTy, BoolNotEquiv())
	sharpUATy := SharpType(CubicalPath(CubicalUniverse(0), boolTy, boolTy))
	sharpUACtx := dctx.WithCrispDef("s_ua", sharpUATy, SharpIntro(uaNot))

	crispUnsharpUA := Unsharp(CubicalVar("s_ua"))
	trCrispDirect := CubicalTransp("i_sua1", CubicalPathApp(crispUnsharpUA, IntervalVar("i_sua1")), IntervalZero(), CubicalTrue())
	if err := ModalCheck(sharpUACtx, trCrispDirect, boolTy); err != nil {
		return rep, fmt.Errorf("crisp unsharp(sharp(ua(not))) transport check failed: %w", err)
	}
	nfDirect := ModalNormalize(sharpUACtx, trCrispDirect)
	valDirect, okDirect := DecodeCubicalBool(nfDirect)

	sharpLine := SharpType(CubicalPathApp(crispUnsharpUA, IntervalVar("i_sua2")))
	trSharpWrapped := CubicalTransp("i_sua2", sharpLine, IntervalZero(), SharpIntro(CubicalTrue()))
	if err := ModalCheck(sharpUACtx, trSharpWrapped, sharpBool); err != nil {
		return rep, fmt.Errorf("codiscrete Sharp(ua(not) @ i) transport check failed: %w", err)
	}
	elimSharpWrapped := ModalNormalize(sharpUACtx.CrispOnly(), Unsharp(trSharpWrapped))
	valWrapped, okWrapped := DecodeCubicalBool(elimSharpWrapped)

	rep.SharpUnivalenceResult = valDirect
	rep.SharpUnivalenceCommutationVerified = okDirect && !valDirect && okWrapped && !valWrapped &&
		ModalDefEq(sharpUACtx, trSharpWrapped, SharpIntro(CubicalFalse()))

	rep.AllChecksPassed = rep.FlatComonadVerified &&
		rep.SharpMonadAndFunctorVerified &&
		rep.AdjunctionShapeFlatVerified &&
		rep.AdjunctionFlatSharpCrispVerified &&
		rep.ShapeBoolEquivVerified &&
		rep.ShapeIntervalContractibleVerified &&
		rep.CohesiveContinuityConstancyVerified &&
		rep.ShapeS1LoopPathConnectedVerified &&
		rep.NaiveSharpCounitRejected &&
		rep.NaiveFlatUnitRejected &&
		rep.ShapeNonDiscreteElimRejected &&
		rep.SharpUnivalenceCommutationVerified

	return rep, nil
}
