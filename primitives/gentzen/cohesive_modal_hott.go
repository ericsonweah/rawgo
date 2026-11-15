package gentzen

import (
	"errors"
	"fmt"
)

var (
	// ErrModalContingentVarInBox indicates that a contingent/cohesive variable from Gamma was referenced
	// inside a crisp Box type formation or BoxIntro term where Gamma is cleared to empty.
	ErrModalContingentVarInBox = errors.New("gentzen/modal: contingent variable from cohesive context Gamma forbidden inside crisp Box")
	// ErrModalInvalidElimTarget indicates an attempt to eliminate lax possibility Dia(A) into a non-Dia target type.
	ErrModalInvalidElimTarget = errors.New("gentzen/modal: LetDia elimination target type must be a lax modal Dia(B) type")
)

const (
	// CubicalKindModalBox represents the comonadic crisp/flat necessity modality Box(A) (\flat A).
	CubicalKindModalBox CubicalKind = "modal_box"
	// CubicalKindBoxIntro represents crisp necessity introduction box(t) : Box(A) (clearing Gamma -> .).
	CubicalKindBoxIntro CubicalKind = "box_intro"
	// CubicalKindLetBox represents comonadic elimination letbox x = e in b (binding crisp x :: A in Delta).
	CubicalKindLetBox CubicalKind = "let_box"
	// CubicalKindModalDia represents the lax possibility modality Dia(A) (\Diamond A).
	CubicalKindModalDia CubicalKind = "modal_dia"
	// CubicalKindDiaIntro represents lax possibility introduction dia(t) : Dia(A).
	CubicalKindDiaIntro CubicalKind = "dia_intro"
	// CubicalKindLetDia represents monadic lax elimination letdia x = d in b into any Dia(B) target.
	CubicalKindLetDia CubicalKind = "let_dia"
	// CubicalKindBoxPathDecode witnesses Shulman cohesive discreteness Path_{Box A}(box a0, box a1) -> Box(Path_A(a0, a1)).
	CubicalKindBoxPathDecode CubicalKind = "box_path_decode"
)

// --- 1. Dual-Context Pfenning-Davies / Shulman Crisp-Cohesive Modal Context (Delta ; Gamma ; Xi) ---

// DualModalContext represents a Pfenning-Davies / Shulman dual typing context (Delta ; Gamma ; Xi):
//   - Crisp (Delta):      crisp / global / flat hypotheses x :: A valid across all cohesive stages
//   - CrispDefs:          optional crisp definitions x :: A := val unfolded during normalization
//   - Contingent (Gamma): cohesive / contingent / local hypotheses y : B cleared upon entering Box
//   - Intervals (Xi):     active De Morgan cubical interval variables i : I
type DualModalContext struct {
	Crisp             map[string]CubicalTerm
	CrispDefs         map[string]CubicalTerm
	Contingent        map[string]CubicalTerm
	Intervals         map[string]bool
	clearedContingent map[string]bool
}

// NewDualModalContext constructs an empty Pfenning-Davies / Shulman dual context (. ; . ; .).
func NewDualModalContext() DualModalContext {
	return DualModalContext{
		Crisp:      make(map[string]CubicalTerm),
		CrispDefs:  make(map[string]CubicalTerm),
		Contingent: make(map[string]CubicalTerm),
		Intervals:  make(map[string]bool),
	}
}

func (d DualModalContext) toCubicalContext() CubicalContext {
	c := NewCubicalContext()
	for k, v := range d.Contingent {
		c.Vars[k] = v
	}
	for k, v := range d.Crisp {
		c.CrispVars[k] = v
	}
	for k, v := range d.CrispDefs {
		c.CrispDefs[k] = v
	}
	for k, v := range d.Intervals {
		c.Intervals[k] = v
	}
	if len(d.clearedContingent) > 0 {
		c.clearedVars = make(map[string]bool, len(d.clearedContingent))
		for k, v := range d.clearedContingent {
			c.clearedVars[k] = v
		}
	}
	return c
}

func fromCubicalContext(c CubicalContext) DualModalContext {
	d := NewDualModalContext()
	for k, v := range c.Vars {
		d.Contingent[k] = v
	}
	for k, v := range c.CrispVars {
		d.Crisp[k] = v
	}
	for k, v := range c.CrispDefs {
		d.CrispDefs[k] = v
	}
	for k, v := range c.Intervals {
		d.Intervals[k] = v
	}
	if len(c.clearedVars) > 0 {
		d.clearedContingent = make(map[string]bool, len(c.clearedVars))
		for k, v := range c.clearedVars {
			d.clearedContingent[k] = v
		}
	}
	return d
}

// WithCrisp extends the crisp/global context Delta with x :: ty (Delta, x :: ty ; Gamma ; Xi).
func (d DualModalContext) WithCrisp(name string, ty CubicalTerm) DualModalContext {
	return fromCubicalContext(d.toCubicalContext().withCrispVar(name, ty))
}

// WithCrispDef extends Delta with a crisp definition x :: ty := val (Delta, x :: ty := val ; Gamma ; Xi).
func (d DualModalContext) WithCrispDef(name string, ty, val CubicalTerm) DualModalContext {
	return fromCubicalContext(d.toCubicalContext().withCrispDef(name, ty, val))
}

// WithContingent extends the cohesive/contingent context Gamma with x : ty (Delta ; Gamma, x : ty ; Xi).
func (d DualModalContext) WithContingent(name string, ty CubicalTerm) DualModalContext {
	return fromCubicalContext(d.toCubicalContext().withVar(name, ty))
}

// WithInterval extends the De Morgan interval context Xi with ivar : I (Delta ; Gamma ; Xi, ivar : I).
func (d DualModalContext) WithInterval(ivar string) DualModalContext {
	return fromCubicalContext(d.toCubicalContext().withInterval(ivar))
}

// CrispOnly clears/demotes the contingent context Gamma to empty (Delta ; . ; Xi) for checking Box.
func (d DualModalContext) CrispOnly() DualModalContext {
	return fromCubicalContext(d.toCubicalContext().crispOnly())
}

func (c CubicalContext) withCrispVar(name string, ty CubicalTerm) CubicalContext {
	nv, nc, nd, ni, ncl := c.cloneMaps()
	if name != "" && name != "_" {
		nc[name] = ty
		delete(nv, name)
		delete(nd, name)
		if ncl != nil {
			delete(ncl, name)
		}
	}
	return CubicalContext{Vars: nv, CrispVars: nc, CrispDefs: nd, Intervals: ni, clearedVars: ncl}
}

func (c CubicalContext) withCrispDef(name string, ty, val CubicalTerm) CubicalContext {
	nv, nc, nd, ni, ncl := c.cloneMaps()
	if name != "" && name != "_" {
		nc[name] = ty
		nd[name] = val
		delete(nv, name)
		if ncl != nil {
			delete(ncl, name)
		}
	}
	return CubicalContext{Vars: nv, CrispVars: nc, CrispDefs: nd, Intervals: ni, clearedVars: ncl}
}

func (c CubicalContext) crispOnly() CubicalContext {
	_, nc, nd, ni, ncl := c.cloneMaps()
	if len(c.Vars) > 0 {
		if ncl == nil {
			ncl = make(map[string]bool, len(c.Vars))
		}
		for k := range c.Vars {
			ncl[k] = true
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

// ModalCheck bidirectionally checks Delta ; Gamma ; Xi |- term : wantTy in Crisp-Cohesive Cubical HoTT.
func ModalCheck(ctx DualModalContext, term, wantTy CubicalTerm) error {
	return CubicalCheck(ctx.toCubicalContext(), term, wantTy)
}

// ModalInfer synthesizes the type A such that Delta ; Gamma ; Xi |- term : A in Crisp-Cohesive Cubical HoTT.
func ModalInfer(ctx DualModalContext, term CubicalTerm) (CubicalTerm, error) {
	return CubicalInfer(ctx.toCubicalContext(), term)
}

// ModalNormalize reduces term to canonical normal form under cubical + Glue/ua + modal beta/eta rules.
func ModalNormalize(ctx DualModalContext, term CubicalTerm) CubicalTerm {
	return CubicalNormalize(ctx.toCubicalContext(), term)
}

// ModalDefEq decides judgmental (definitional) equality Delta ; Gamma ; Xi |- a === b.
func ModalDefEq(ctx DualModalContext, a, b CubicalTerm) bool {
	return CubicalEqual(ctx.toCubicalContext(), a, b)
}

// --- 2. Modal AST Constructors: Comonadic Necessity Box(A) & Lax Possibility Dia(A) ---

// ModalBox constructs the comonadic crisp/flat necessity type Box(A) (\Box A).
// Formation rule: Delta ; . |- A : U_k  ==>  Delta ; Gamma |- Box(A) : U_k.
func ModalBox(A CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindModalBox, T1: boxCubical(A)}
}

// CubicalModalBox is an alias for ModalBox(A) (\Box A).
func CubicalModalBox(A CubicalTerm) CubicalTerm {
	return ModalBox(A)
}

// BoxIntro constructs necessity introduction box(t) : Box(A).
// Introduction rule: Delta ; . |- t : A  ==>  Delta ; Gamma |- box(t) : Box(A).
// Critically, contingent variables in Gamma are cleared and rejected fail-closed inside box(t).
func BoxIntro(t CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindBoxIntro, T1: boxCubical(t)}
}

// DecodeBoxIntro extracts the inner crisp witness t from a normalized box(t) term.
func DecodeBoxIntro(t CubicalTerm) (CubicalTerm, bool) {
	if t.Kind == CubicalKindBoxIntro && t.T1 != nil {
		return *t.T1, true
	}
	return CubicalTerm{}, false
}

// LetBox constructs comonadic Box elimination: letbox x = boxed in body.
// Motive may be either a dependent type family (\z : Box(A). C(z)) : Box(A) -> U_l
// or a direct non-dependent target type C : U_l.
// Typing rule:
//
//	Delta ; Gamma |- boxed : Box(A)
//	Delta, x :: A ; Gamma |- body : C[x |-> box(x)]
//	------------------------------------------------
//	Delta ; Gamma |- LetBox(x, boxed, C, body) : C[boxed]
//
// Computation rule: LetBox(x, box(t), C, body) ->> body[x := t].
func LetBox(x string, boxed, motive, body CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindLetBox,
		Name: x,
		T1:   boxCubical(boxed),
		T2:   boxCubical(motive),
		T3:   boxCubical(body),
	}
}

// ModalDia constructs the lax possibility monad type Dia(A) (\Diamond A).
// Formation rule: Delta ; Gamma |- A : U_k  ==>  Delta ; Gamma |- Dia(A) : U_k.
func ModalDia(A CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindModalDia, T1: boxCubical(A)}
}

// CubicalModalDia is an alias for ModalDia(A) (\Diamond A).
func CubicalModalDia(A CubicalTerm) CubicalTerm {
	return ModalDia(A)
}

// DiaIntro constructs lax possibility introduction dia(t) : Dia(A).
// Introduction rule: Delta ; Gamma |- t : A  ==>  Delta ; Gamma |- dia(t) : Dia(A).
func DiaIntro(t CubicalTerm) CubicalTerm {
	return CubicalTerm{Kind: CubicalKindDiaIntro, T1: boxCubical(t)}
}

// DecodeDiaIntro extracts the inner witness t from a normalized dia(t) term.
func DecodeDiaIntro(t CubicalTerm) (CubicalTerm, bool) {
	if t.Kind == CubicalKindDiaIntro && t.T1 != nil {
		return *t.T1, true
	}
	return CubicalTerm{}, false
}

// LetDia constructs monadic lax possibility elimination: letdia x = diaTerm in body : Dia(B).
// Typing rule:
//
//	Delta ; Gamma |- diaTerm : Dia(A)
//	Delta ; Gamma |- targetDiaType === Dia(B) : U_l
//	Delta ; Gamma, x : A |- body : Dia(B)
//	----------------------------------------------------
//	Delta ; Gamma |- LetDia(x, diaTerm, Dia(B), body) : Dia(B)
//
// Computation rule: LetDia(x, dia(t), Dia(B), body) ->> body[x := t].
func LetDia(x string, diaTerm, targetDiaType, body CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindLetDia,
		Name: x,
		T1:   boxCubical(diaTerm),
		T2:   boxCubical(targetDiaType),
		T3:   boxCubical(body),
	}
}

// BoxPathDecode constructs the crisp/flat cohesive discreteness witness decoding a path in Box(A)
// q : Path_{Box(A)}(box(a0), box(a1)) (for crisp A, a0, a1) into Box(Path_A(a0, a1)),
// reducing judgmentally on canonical paths: BoxPathDecode(A, a0, a1, <i> box(t(i))) ->> box(<i> t(i)).
func BoxPathDecode(A, a0, a1, pathInBoxA CubicalTerm) CubicalTerm {
	return CubicalTerm{
		Kind: CubicalKindBoxPathDecode,
		T1:   boxCubical(A),
		T2:   boxCubical(a0),
		T3:   boxCubical(a1),
		T4:   boxCubical(pathInBoxA),
	}
}

// --- 3. Kernel Hooks for Normalization, Kan Transport & Type Checking ---

func normalizeCohesiveModalTransp(ctx CubicalContext, ivar string, line CubicalTerm, phi IntervalExpr, u0 CubicalTerm) (CubicalTerm, bool) {
	if !isIntervalZero(phi) {
		return CubicalTerm{}, false
	}
	// Crisp Modal Univalence / Kan transport across Box:
	// transp (<i> Box(A(i))) 0 (box(t0)) ->> box(transp (<i> A(i)) 0 t0)
	if line.Kind == CubicalKindModalBox && line.T1 != nil && u0.Kind == CubicalKindBoxIntro && u0.T1 != nil {
		innerTransp := CubicalTransp(ivar, *line.T1, phi, *u0.T1)
		return CubicalNormalize(ctx, BoxIntro(innerTransp)), true
	}
	// Lax Kan transport across Dia:
	// transp (<i> Dia(A(i))) 0 (dia(t0)) ->> dia(transp (<i> A(i)) 0 t0)
	if line.Kind == CubicalKindModalDia && line.T1 != nil && u0.Kind == CubicalKindDiaIntro && u0.T1 != nil {
		innerTransp := CubicalTransp(ivar, *line.T1, phi, *u0.T1)
		return CubicalNormalize(ctx, DiaIntro(innerTransp)), true
	}
	return normalizeRealCohesiveTransp(ctx, ivar, line, phi, u0)
}

func normalizeCohesiveModal(ctx CubicalContext, t CubicalTerm) CubicalTerm {
	switch t.Kind {
	case CubicalKindModalBox:
		if t.T1 == nil {
			return t
		}
		return ModalBox(CubicalNormalize(ctx.crispOnly(), *t.T1))
	case CubicalKindBoxIntro:
		if t.T1 == nil {
			return t
		}
		return BoxIntro(CubicalNormalize(ctx.crispOnly(), *t.T1))
	case CubicalKindLetBox:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil {
			return t
		}
		boxed := CubicalNormalize(ctx, *t.T1)
		// Beta reduction: letbox x = box(v) in body ->> body[x := v]
		if boxed.Kind == CubicalKindBoxIntro && boxed.T1 != nil {
			return CubicalNormalize(ctx, substTermInCubical(*t.T3, t.Name, *boxed.T1))
		}
		motive := CubicalNormalize(ctx, *t.T2)
		elemTy := CubicalUniverse(0)
		if bTy, err := CubicalInfer(ctx, boxed); err == nil {
			bTyNF := CubicalNormalize(ctx, bTy)
			if bTyNF.Kind == CubicalKindModalBox && bTyNF.T1 != nil {
				elemTy = *bTyNF.T1
			}
		}
		body := CubicalNormalize(ctx.withCrispVar(t.Name, elemTy), *t.T3)
		// Cohesive Box-Path commuting eta reduction:
		// letbox p = BoxPathDecode(A, a0, a1, q) in <i> box(p @ r) ->> <i> (q @ r)
		if boxed.Kind == CubicalKindBoxPathDecode && boxed.T4 != nil &&
			body.Kind == CubicalKindPathLam && body.T1 != nil &&
			body.T1.Kind == CubicalKindBoxIntro && body.T1.T1 != nil &&
			body.T1.T1.Kind == CubicalKindPathApp && body.T1.T1.Interval != nil &&
			body.T1.T1.T1 != nil && body.T1.T1.T1.Kind == CubicalKindVar &&
			body.T1.T1.T1.Name == t.Name {
			return CubicalNormalize(ctx, CubicalPathLam(body.Name, CubicalPathApp(*boxed.T4, *body.T1.T1.Interval)))
		}
		if etaRed, ok := tryLetBoxComonadicEta(ctx, t.Name, boxed, body); ok {
			return CubicalNormalize(ctx, etaRed)
		}
		return LetBox(t.Name, boxed, motive, body)
	case CubicalKindModalDia:
		if t.T1 == nil {
			return t
		}
		return ModalDia(CubicalNormalize(ctx, *t.T1))
	case CubicalKindDiaIntro:
		if t.T1 == nil {
			return t
		}
		return DiaIntro(CubicalNormalize(ctx, *t.T1))
	case CubicalKindLetDia:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil {
			return t
		}
		diaVal := CubicalNormalize(ctx, *t.T1)
		// Beta reduction: letdia x = dia(v) in body ->> body[x := v]
		if diaVal.Kind == CubicalKindDiaIntro && diaVal.T1 != nil {
			return CubicalNormalize(ctx, substTermInCubical(*t.T3, t.Name, *diaVal.T1))
		}
		targetTy := CubicalNormalize(ctx, *t.T2)
		elemTy := CubicalUniverse(0)
		if dTy, err := CubicalInfer(ctx, diaVal); err == nil {
			dTyNF := CubicalNormalize(ctx, dTy)
			if dTyNF.Kind == CubicalKindModalDia && dTyNF.T1 != nil {
				elemTy = *dTyNF.T1
			}
		}
		body := CubicalNormalize(ctx.withVar(t.Name, elemTy), *t.T3)
		// Lax monad right-unit eta: letdia x = d in dia(x) ->> d
		if body.Kind == CubicalKindDiaIntro && body.T1 != nil &&
			body.T1.Kind == CubicalKindVar && body.T1.Name == t.Name {
			return diaVal
		}
		return LetDia(t.Name, diaVal, targetTy, body)
	case CubicalKindBoxPathDecode:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil || t.T4 == nil {
			return t
		}
		crispCtx := ctx.crispOnly()
		A := CubicalNormalize(crispCtx, *t.T1)
		a0 := CubicalNormalize(crispCtx, *t.T2)
		a1 := CubicalNormalize(crispCtx, *t.T3)
		q := CubicalNormalize(ctx, *t.T4)
		// Beta reduction: BoxPathDecode(A, a0, a1, <i> box(inner)) ->> box(<i> inner) when inner is crisp!
		if q.Kind == CubicalKindPathLam && q.T1 != nil && q.T1.Kind == CubicalKindBoxIntro && q.T1.T1 != nil {
			fvInner := make(map[string]bool)
			collectFreeTermVars(q.T1.T1, fvInner)
			hasContingent := false
			for v := range fvInner {
				if _, inGamma := ctx.Vars[v]; inGamma {
					hasContingent = true
					break
				}
			}
			if !hasContingent {
				return CubicalNormalize(ctx, BoxIntro(CubicalPathLam(q.Name, *q.T1.T1)))
			}
		}
		return BoxPathDecode(A, a0, a1, q)
	default:
		return normalizeRealCohesive(ctx, t)
	}
}

func checkCohesiveModalIntro(ctx CubicalContext, term, wantNF CubicalTerm) (bool, error) {
	if term.Kind == CubicalKindBoxIntro && wantNF.Kind == CubicalKindModalBox {
		if term.T1 == nil || wantNF.T1 == nil {
			return true, ErrCubicalTypeMismatch
		}
		// Verify Box(A) is well-formed (Delta ; . |- A : U_k)
		if _, err := inferUniverseLevel(ctx, wantNF); err != nil {
			return true, err
		}
		// CRITICAL Pfenning-Davies / Shulman rule: clear Gamma -> . when checking inside box(t)!
		return true, CubicalCheck(ctx.crispOnly(), *term.T1, *wantNF.T1)
	}
	if term.Kind == CubicalKindDiaIntro && wantNF.Kind == CubicalKindModalDia {
		if term.T1 == nil || wantNF.T1 == nil {
			return true, ErrCubicalTypeMismatch
		}
		if _, err := inferUniverseLevel(ctx, wantNF); err != nil {
			return true, err
		}
		return true, CubicalCheck(ctx, *term.T1, *wantNF.T1)
	}
	return checkRealCohesiveIntro(ctx, term, wantNF)
}

func freshModalBoundVar(ctx CubicalContext, base string, terms ...*CubicalTerm) string {
	avoid := make(map[string]bool)
	for v := range ctx.Vars {
		avoid[v] = true
	}
	for v := range ctx.CrispVars {
		avoid[v] = true
	}
	for _, t := range terms {
		collectFreeTermVars(t, avoid)
	}
	return freshCubicalName(base, avoid)
}

func inferCohesiveModal(ctx CubicalContext, term CubicalTerm) (CubicalTerm, error) {
	switch term.Kind {
	case CubicalKindModalBox:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		// Formation: Delta ; . |- A : U_k  ==>  Delta ; Gamma |- Box(A) : U_k
		lvl, err := inferUniverseLevel(ctx.crispOnly(), *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		return CubicalUniverse(lvl), nil

	case CubicalKindBoxIntro:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		// Introduction: clear Gamma -> . so contingent variables fail closed with ErrModalContingentVarInBox!
		crispCtx := ctx.crispOnly()
		innerTy, err := CubicalInfer(crispCtx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		if _, err := inferUniverseLevel(crispCtx, innerTy); err != nil {
			return CubicalTerm{}, err
		}
		return ModalBox(CubicalNormalize(crispCtx, innerTy)), nil

	case CubicalKindLetBox:
		if term.T1 == nil || term.T2 == nil || term.T3 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		boxedTy, err := CubicalInfer(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		boxedNF := CubicalNormalize(ctx, boxedTy)
		if boxedNF.Kind != CubicalKindModalBox || boxedNF.T1 == nil {
			return CubicalTerm{}, fmt.Errorf("%w: LetBox scrutinee must have type Box(A), got %s", ErrCubicalTypeMismatch, boxedNF.Kind)
		}
		elemTy := *boxedNF.T1

		xName := term.Name
		bodyTerm := *term.T3
		if xName == "" || xName == "_" {
			xName = freshModalBoundVar(ctx, "x_lb", term.T2, term.T3)
		}
		bodyCtx := ctx.withCrispVar(xName, elemTy)

		motiveTy, err := CubicalInfer(ctx, *term.T2)
		if err != nil {
			return CubicalTerm{}, err
		}
		motiveTyNF := CubicalNormalize(ctx, motiveTy)

		switch motiveTyNF.Kind {
		case CubicalKindPi:
			// Dependent elimination motive: C : Box(A) -> U_l
			if !CubicalEqual(ctx, *motiveTyNF.T1, boxedNF) {
				return CubicalTerm{}, fmt.Errorf("%w: LetBox motive domain mismatch", ErrCubicalTypeMismatch)
			}
			mVar := motiveTyNF.Name
			if mVar == "" || mVar == "_" {
				mVar = freshModalBoundVar(ctx, "z_m", motiveTyNF.T2)
			}
			codTy := substTermInCubical(*motiveTyNF.T2, motiveTyNF.Name, CubicalVar(mVar))
			if CubicalNormalize(ctx.withVar(mVar, *motiveTyNF.T1), codTy).Kind != CubicalKindUniverse {
				return CubicalTerm{}, fmt.Errorf("%w: LetBox motive must return a Universe", ErrCubicalTypeMismatch)
			}
			wantBodyTy := CubicalApp(*term.T2, BoxIntro(CubicalVar(xName)))
			if err := CubicalCheck(bodyCtx, bodyTerm, wantBodyTy); err != nil {
				return CubicalTerm{}, err
			}
			return CubicalNormalize(ctx, CubicalApp(*term.T2, *term.T1)), nil

		case CubicalKindUniverse:
			// Non-dependent elimination target type: C : U_l
			if err := CubicalCheck(bodyCtx, bodyTerm, *term.T2); err != nil {
				return CubicalTerm{}, err
			}
			return CubicalNormalize(ctx, *term.T2), nil

		default:
			return CubicalTerm{}, fmt.Errorf("%w: LetBox motive must be Box(A) -> U_l or U_l, got %s", ErrCubicalTypeMismatch, motiveTyNF.Kind)
		}

	case CubicalKindModalDia:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		lvl, err := inferUniverseLevel(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		return CubicalUniverse(lvl), nil

	case CubicalKindDiaIntro:
		if term.T1 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		innerTy, err := CubicalInfer(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		if _, err := inferUniverseLevel(ctx, innerTy); err != nil {
			return CubicalTerm{}, err
		}
		return ModalDia(CubicalNormalize(ctx, innerTy)), nil

	case CubicalKindLetDia:
		if term.T1 == nil || term.T2 == nil || term.T3 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		diaTy, err := CubicalInfer(ctx, *term.T1)
		if err != nil {
			return CubicalTerm{}, err
		}
		diaNF := CubicalNormalize(ctx, diaTy)
		if diaNF.Kind != CubicalKindModalDia || diaNF.T1 == nil {
			return CubicalTerm{}, fmt.Errorf("%w: LetDia scrutinee must have type Dia(A), got %s", ErrCubicalTypeMismatch, diaNF.Kind)
		}
		if _, err := inferUniverseLevel(ctx, *term.T2); err != nil {
			return CubicalTerm{}, err
		}
		targetNF := CubicalNormalize(ctx, *term.T2)
		if targetNF.Kind != CubicalKindModalDia {
			return CubicalTerm{}, fmt.Errorf("%w: target type %s is not Dia(B)", ErrModalInvalidElimTarget, targetNF.Kind)
		}
		xName := term.Name
		if xName == "" || xName == "_" {
			xName = freshModalBoundVar(ctx, "x_ld", term.T2, term.T3)
		}
		if err := CubicalCheck(ctx.withVar(xName, *diaNF.T1), *term.T3, targetNF); err != nil {
			return CubicalTerm{}, err
		}
		return targetNF, nil

	case CubicalKindBoxPathDecode:
		if term.T1 == nil || term.T2 == nil || term.T3 == nil || term.T4 == nil {
			return CubicalTerm{}, ErrCubicalTypeMismatch
		}
		crispCtx := ctx.crispOnly()
		if _, err := inferUniverseLevel(crispCtx, *term.T1); err != nil {
			return CubicalTerm{}, err
		}
		if err := CubicalCheck(crispCtx, *term.T2, *term.T1); err != nil {
			return CubicalTerm{}, err
		}
		if err := CubicalCheck(crispCtx, *term.T3, *term.T1); err != nil {
			return CubicalTerm{}, err
		}
		wantPathBox := CubicalPath(ModalBox(*term.T1), BoxIntro(*term.T2), BoxIntro(*term.T3))
		if err := CubicalCheck(ctx, *term.T4, wantPathBox); err != nil {
			return CubicalTerm{}, err
		}
		return ModalBox(CubicalPath(*term.T1, *term.T2, *term.T3)), nil

	default:
		return inferRealCohesive(ctx, term)
	}
}

// --- 4. Canonical S4 Comonad (Box), Lax Monad (Dia), & Box-Path Commutation Combinators ---

// ModalAxiomK constructs the modal K applicative combinator:
//
//	ModalAxiomK(A, B) : Box(A -> B) -> Box(A) -> Box(B)
//	\uf : Box(A -> B). \ux : Box(A). letbox f = uf in letbox x = ux in box(f x)
func ModalAxiomK(A, B CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	uf := freshCubicalName("uf_k", avoid)
	avoid[uf] = true
	ux := freshCubicalName("ux_k", avoid)
	avoid[ux] = true
	f := freshCubicalName("f_k", avoid)
	avoid[f] = true
	x := freshCubicalName("x_k", avoid)

	boxAB := ModalBox(CubicalArrow(A, B))
	boxA := ModalBox(A)
	boxB := ModalBox(B)
	return CubicalLam(uf, boxAB,
		CubicalLam(ux, boxA,
			LetBox(f, CubicalVar(uf), boxB,
				LetBox(x, CubicalVar(ux), boxB,
					BoxIntro(CubicalApp(CubicalVar(f), CubicalVar(x))),
				),
			),
		),
	)
}

// ModalCounitT constructs the S4 comonad counit (Axiom T / factivity):
//
//	ModalCounitT(A) : Box(A) -> A
//	\u : Box(A). letbox x = u in x
func ModalCounitT(A CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	u := freshCubicalName("u_t", avoid)
	avoid[u] = true
	x := freshCubicalName("x_t", avoid)
	return CubicalLam(u, ModalBox(A), LetBox(x, CubicalVar(u), A, CubicalVar(x)))
}

// ModalComul4 constructs the S4 comonad comultiplication (Axiom 4 / positive introspection):
//
//	ModalComul4(A) : Box(A) -> Box(Box(A))
//	\u : Box(A). letbox x = u in box(box(x))
func ModalComul4(A CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	u := freshCubicalName("u_4", avoid)
	avoid[u] = true
	x := freshCubicalName("x_4", avoid)
	return CubicalLam(u, ModalBox(A),
		LetBox(x, CubicalVar(u), ModalBox(ModalBox(A)), BoxIntro(BoxIntro(CubicalVar(x)))),
	)
}

// ModalBoxMap lifts a crisp function f :: A -> B to Box(A) -> Box(B):
//
//	\u : Box(A). letbox x = u in box(f x)
func ModalBoxMap(A, B, crispFn CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	collectFreeTermVars(&crispFn, avoid)
	u := freshCubicalName("u_bm", avoid)
	avoid[u] = true
	x := freshCubicalName("x_bm", avoid)
	return CubicalLam(u, ModalBox(A),
		LetBox(x, CubicalVar(u), ModalBox(B), BoxIntro(CubicalApp(crispFn, CubicalVar(x)))),
	)
}

// ModalDiaUnit constructs the lax possibility monad unit:
//
//	ModalDiaUnit(A) : A -> Dia(A)
//	\x : A. dia(x)
func ModalDiaUnit(A CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	x := freshCubicalName("x_du", avoid)
	return CubicalLam(x, A, DiaIntro(CubicalVar(x)))
}

// ModalDiaMult constructs the lax possibility monad multiplication:
//
//	ModalDiaMult(A) : Dia(Dia(A)) -> Dia(A)
//	\dd : Dia(Dia(A)). letdia d = dd in d
func ModalDiaMult(A CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	dd := freshCubicalName("dd_dm", avoid)
	avoid[dd] = true
	d := freshCubicalName("d_dm", avoid)
	diaA := ModalDia(A)
	return CubicalLam(dd, ModalDia(diaA),
		LetDia(d, CubicalVar(dd), diaA, CubicalVar(d)),
	)
}

// ModalDiaMap constructs functorial map for the lax possibility monad:
//
//	ModalDiaMap(A, B) : (A -> B) -> Dia(A) -> Dia(B)
//	\f : (A -> B). \d : Dia(A). letdia x = d in dia(f x)
func ModalDiaMap(A, B CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&B, avoid)
	f := freshCubicalName("f_df", avoid)
	avoid[f] = true
	d := freshCubicalName("d_df", avoid)
	avoid[d] = true
	x := freshCubicalName("x_df", avoid)
	diaB := ModalDia(B)
	return CubicalLam(f, CubicalArrow(A, B),
		CubicalLam(d, ModalDia(A),
			LetDia(x, CubicalVar(d), diaB, DiaIntro(CubicalApp(CubicalVar(f), CubicalVar(x)))),
		),
	)
}

// ModalBoxToDia constructs the canonical necessity-implies-possibility inclusion:
//
//	ModalBoxToDia(A) : Box(A) -> Dia(A)
//	\u : Box(A). letbox x = u in dia(x)
func ModalBoxToDia(A CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	u := freshCubicalName("u_bd", avoid)
	avoid[u] = true
	x := freshCubicalName("x_bd", avoid)
	return CubicalLam(u, ModalBox(A), LetBox(x, CubicalVar(u), ModalDia(A), DiaIntro(CubicalVar(x))))
}

// BoxPathToPathBox constructs the forward Box-Path commutation map:
//
//	Box(Path_A(a0, a1)) -> Path_{Box(A)}(box(a0), box(a1))
//	\u : Box(Path_A(a0, a1)). letbox p = u in <i> box(p @ i)
func BoxPathToPathBox(A, a0, a1 CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&a0, avoid)
	collectFreeTermVars(&a1, avoid)
	u := freshCubicalName("u_bp", avoid)
	avoid[u] = true
	p := freshCubicalName("p_bp", avoid)

	avoidI := make(map[string]bool)
	collectFreeIntervalVars(&A, avoidI)
	collectFreeIntervalVars(&a0, avoidI)
	collectFreeIntervalVars(&a1, avoidI)
	ivar := freshCubicalName("i_bp", avoidI)

	dom := ModalBox(CubicalPath(A, a0, a1))
	cod := CubicalPath(ModalBox(A), BoxIntro(a0), BoxIntro(a1))
	return CubicalLam(u, dom,
		LetBox(p, CubicalVar(u), cod,
			CubicalPathLam(ivar, BoxIntro(CubicalPathApp(CubicalVar(p), IntervalVar(ivar)))),
		),
	)
}

// PathBoxToBoxPath constructs the inverse Box-Path commutation map:
//
//	Path_{Box(A)}(box(a0), box(a1)) -> Box(Path_A(a0, a1))
func PathBoxToBoxPath(A, a0, a1 CubicalTerm) CubicalTerm {
	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&a0, avoid)
	collectFreeTermVars(&a1, avoid)
	q := freshCubicalName("q_pb", avoid)
	dom := CubicalPath(ModalBox(A), BoxIntro(a0), BoxIntro(a1))
	return CubicalLam(q, dom, BoxPathDecode(A, a0, a1, CubicalVar(q)))
}

// BoxPathEquiv constructs the full machine-checked homotopy equivalence:
//
//	Box(Path_A(a0, a1)) ≃ Path_{Box(A)}(box(a0), box(a1))
//
// for crisp A : U_k and crisp endpoints a0, a1 : A.
func BoxPathEquiv(A, a0, a1 CubicalTerm) CubicalEquiv {
	dom := ModalBox(CubicalPath(A, a0, a1))
	cod := CubicalPath(ModalBox(A), BoxIntro(a0), BoxIntro(a1))
	fwd := BoxPathToPathBox(A, a0, a1)
	inv := PathBoxToBoxPath(A, a0, a1)

	avoid := make(map[string]bool)
	collectFreeTermVars(&A, avoid)
	collectFreeTermVars(&a0, avoid)
	collectFreeTermVars(&a1, avoid)
	u := freshCubicalName("u_bpe", avoid)
	avoid[u] = true
	z := freshCubicalName("z_bpe", avoid)
	avoid[z] = true
	p := freshCubicalName("p_bpe", avoid)
	avoid[p] = true
	q := freshCubicalName("q_bpe", avoid)

	// Retraction: Pi (u : Box(Path A a0 a1)). Path_{Box(Path A a0 a1)}(inv(fwd(u)), u)
	// Proved by dependent LetBox: for crisp p :: Path A a0 a1, inv(fwd(box(p))) === box(p) by refl!
	retMotive := CubicalLam(z, dom,
		CubicalPath(dom, CubicalApp(inv, CubicalApp(fwd, CubicalVar(z))), CubicalVar(z)),
	)
	retract := CubicalLam(u, dom,
		LetBox(p, CubicalVar(u), retMotive, CubicalRefl(BoxIntro(CubicalVar(p)))),
	)

	// Section: Pi (q : Path_{Box A}(box a0, box a1)). Path_{Path_{Box A}(...)}(fwd(inv(q)), q)
	section := CubicalLam(q, cod, CubicalRefl(CubicalVar(q)))

	return CubicalEquiv{
		Dom:     dom,
		Cod:     cod,
		Forward: fwd,
		Inverse: inv,
		Section: section,
		Retract: retract,
	}
}

// --- 5. Deterministic Verification Suite (v0.5.0) ---

// CohesiveModalReport summarizes machine-checked Crisp-Cohesive Modal HoTT theorems and non-collapse refutations.
type CohesiveModalReport struct {
	AxiomKVerified            bool   `json:"axiom_k_verified"`
	CounitTVerified           bool   `json:"counit_t_verified"`
	Comul4Verified            bool   `json:"comul_4_verified"`
	ComonadLawsVerified       bool   `json:"comonad_laws_verified"`
	DiaMonadVerified          bool   `json:"dia_monad_verified"`
	BoxToDiaVerified          bool   `json:"box_to_dia_verified"`
	DiaElimNonModalRejected   bool   `json:"dia_elim_non_modal_rejected"`
	NonCollapseRefuted        bool   `json:"non_collapse_refuted"`
	NonCollapseError          string `json:"non_collapse_error"`
	ModalLiftNotBoolEvaluated bool   `json:"modal_lift_not_bool_evaluated"`
	ModalLiftNotBoolVerified  bool   `json:"modal_lift_not_bool_verified"`
	DependentLetBoxVerified   bool   `json:"dependent_let_box_verified"`
	ModalUnivalenceResult     bool   `json:"modal_univalence_result"`
	ModalUnivalenceVerified   bool   `json:"modal_univalence_verified"`
	BoxPathRoundTripVerified  bool   `json:"box_path_round_trip_verified"`
	BoxPathEquivVerified      bool   `json:"box_path_equiv_verified"`
	AllChecksPassed           bool   `json:"all_checks_passed"`
}

// VerifyCohesiveModalSuite machine-checks the complete v0.5.0 Crisp-Cohesive Modal HoTT suite:
//  1. Modal Axiom K: Box(A -> B) -> Box(A) -> Box(B) type-checking + canonical beta evaluation.
//  2. Comonad counit T (Box A -> A) & comultiplication 4 (Box A -> Box(Box A)) + comonad counit/comul round-trips.
//  3. Lax Dia monad unit (A -> Dia A), multiplication (Dia(Dia A) -> Dia A), functoriality, Box A -> Dia A,
//     and fail-closed rejection of Dia A -> A into non-modal target types.
//  4. Modal Non-Collapse Refutation: \x:Bool. box(x) : Bool -> Box(Bool) MUST fail closed with ErrModalContingentVarInBox,
//     while \u:Box(Bool). letbox x = u in box(not(x)) : Box(Bool) -> Box(Bool) succeeds and evaluates box(true) -> box(false),
//     plus dependent LetBox proving Pi (u : Box Bool). Path_{Box Bool}(liftNot(liftNot(u)), u).
//  5. Crisp Modal Univalence & Box-Path Equivalence: crisp ua(notEquiv) in Delta transports box(true) : Box(Bool)
//     along i. Box(ua(notEquiv) @ i) canonically to box(false), and verifies Box(Path_A(a0, a1)) <-> Path_{Box A}(box(a0), box(a1)).
func VerifyCohesiveModalSuite() (CohesiveModalReport, error) {
	rep := CohesiveModalReport{}
	dctx := NewDualModalContext()
	boolTy := CubicalBool()
	boxBool := ModalBox(boolTy)
	notFn := CubicalNotTerm()

	// 1. Modal Axiom K: Box(Bool -> Bool) -> Box(Bool) -> Box(Bool)
	axK := ModalAxiomK(boolTy, boolTy)
	wantKTy := CubicalArrow(ModalBox(CubicalArrow(boolTy, boolTy)), CubicalArrow(boxBool, boxBool))
	if err := ModalCheck(dctx, axK, wantKTy); err != nil {
		return rep, fmt.Errorf("ModalAxiomK typecheck failed: %w", err)
	}
	evalK := ModalNormalize(dctx, CubicalApps(axK, BoxIntro(notFn), BoxIntro(CubicalTrue())))
	rep.AxiomKVerified = ModalDefEq(dctx, evalK, BoxIntro(CubicalFalse()))

	// 2. Comonad counit T: Box(Bool) -> Bool
	counitT := ModalCounitT(boolTy)
	if err := ModalCheck(dctx, counitT, CubicalArrow(boxBool, boolTy)); err != nil {
		return rep, fmt.Errorf("ModalCounitT typecheck failed: %w", err)
	}
	evalT := ModalNormalize(dctx, CubicalApp(counitT, BoxIntro(CubicalTrue())))
	rep.CounitTVerified = ModalDefEq(dctx, evalT, CubicalTrue())

	// 3. Comonad comultiplication 4: Box(Bool) -> Box(Box(Bool)) & comonad round-trip laws
	comul4 := ModalComul4(boolTy)
	if err := ModalCheck(dctx, comul4, CubicalArrow(boxBool, ModalBox(boxBool))); err != nil {
		return rep, fmt.Errorf("ModalComul4 typecheck failed: %w", err)
	}
	eval4 := ModalNormalize(dctx, CubicalApp(comul4, BoxIntro(CubicalTrue())))
	rep.Comul4Verified = ModalDefEq(dctx, eval4, BoxIntro(BoxIntro(CubicalTrue())))

	// Comonad round-trips:
	//   (a) counit_{Box Bool}(comul4(box(true))) === box(true)
	//   (b) fmapBox(counit_Bool)(comul4(box(true))) === box(true)
	counitBoxBool := ModalCounitT(boxBool)
	rt1 := ModalNormalize(dctx, CubicalApp(counitBoxBool, CubicalApp(comul4, BoxIntro(CubicalTrue()))))
	fmapCounit := ModalBoxMap(boxBool, boolTy, counitT)
	if err := ModalCheck(dctx, fmapCounit, CubicalArrow(ModalBox(boxBool), boxBool)); err != nil {
		return rep, fmt.Errorf("fmapBox(counit) typecheck failed: %w", err)
	}
	rt2 := ModalNormalize(dctx, CubicalApp(fmapCounit, CubicalApp(comul4, BoxIntro(CubicalTrue()))))
	rep.ComonadLawsVerified = rep.CounitTVerified && rep.Comul4Verified &&
		ModalDefEq(dctx, rt1, BoxIntro(CubicalTrue())) &&
		ModalDefEq(dctx, rt2, BoxIntro(CubicalTrue()))

	// 4. Lax Possibility Monad Dia: unit, mult, fmap, Box -> Dia, and fail-closed non-Dia elimination
	diaBool := ModalDia(boolTy)
	diaUnit := ModalDiaUnit(boolTy)
	diaMult := ModalDiaMult(boolTy)
	diaMap := ModalDiaMap(boolTy, boolTy)
	boxToDia := ModalBoxToDia(boolTy)

	if err := ModalCheck(dctx, diaUnit, CubicalArrow(boolTy, diaBool)); err != nil {
		return rep, fmt.Errorf("ModalDiaUnit typecheck failed: %w", err)
	}
	if err := ModalCheck(dctx, diaMult, CubicalArrow(ModalDia(diaBool), diaBool)); err != nil {
		return rep, fmt.Errorf("ModalDiaMult typecheck failed: %w", err)
	}
	if err := ModalCheck(dctx, diaMap, CubicalArrow(CubicalArrow(boolTy, boolTy), CubicalArrow(diaBool, diaBool))); err != nil {
		return rep, fmt.Errorf("ModalDiaMap typecheck failed: %w", err)
	}
	if err := ModalCheck(dctx, boxToDia, CubicalArrow(boxBool, diaBool)); err != nil {
		return rep, fmt.Errorf("ModalBoxToDia typecheck failed: %w", err)
	}

	diaTrue := DiaIntro(CubicalTrue())
	leftUnitDia := ModalNormalize(dctx, CubicalApp(diaMult, CubicalApp(diaUnit, diaTrue)))
	rightUnitDia := ModalNormalize(dctx, CubicalApp(diaMult, CubicalApps(diaMap, diaUnit, diaTrue)))
	mappedDia := ModalNormalize(dctx, CubicalApps(diaMap, notFn, diaTrue))
	bridgedDia := ModalNormalize(dctx, CubicalApp(boxToDia, BoxIntro(CubicalTrue())))

	rep.DiaMonadVerified = ModalDefEq(dctx, leftUnitDia, diaTrue) &&
		ModalDefEq(dctx, rightUnitDia, diaTrue) &&
		ModalDefEq(dctx, mappedDia, DiaIntro(CubicalFalse()))
	rep.BoxToDiaVerified = ModalDefEq(dctx, bridgedDia, diaTrue)

	// Attempting to eliminate Dia(Bool) into non-modal Bool MUST fail closed!
	bogusDiaEscape := CubicalLam("d_bad", diaBool, LetDia("x_bad", CubicalVar("d_bad"), boolTy, CubicalVar("x_bad")))
	if err := ModalCheck(dctx, bogusDiaEscape, CubicalArrow(diaBool, boolTy)); errors.Is(err, ErrModalInvalidElimTarget) {
		rep.DiaElimNonModalRejected = true
	}

	// 5. Modal Non-Collapse Refutation:
	//    \x : Bool. box(x) : Bool -> Box(Bool) MUST fail closed with ErrModalContingentVarInBox!
	bogusCollapse := CubicalLam("x_cont", boolTy, BoxIntro(CubicalVar("x_cont")))
	collapseErr := ModalCheck(dctx, bogusCollapse, CubicalArrow(boolTy, boxBool))
	if collapseErr != nil && errors.Is(collapseErr, ErrModalContingentVarInBox) {
		rep.NonCollapseRefuted = true
		rep.NonCollapseError = collapseErr.Error()
	} else {
		return rep, fmt.Errorf("CRITICAL: modal collapse \\x:Bool. box(x) was not rejected with ErrModalContingentVarInBox: got %v", collapseErr)
	}

	// Valid lifted modal negation: \u : Box(Bool). letbox x = u in box(not(x)) : Box(Bool) -> Box(Bool)
	liftNot := CubicalLam("u", boxBool,
		LetBox("x", CubicalVar("u"), boxBool, BoxIntro(CubicalApp(notFn, CubicalVar("x")))),
	)
	if err := ModalCheck(dctx, liftNot, CubicalArrow(boxBool, boxBool)); err != nil {
		return rep, fmt.Errorf("valid modal liftNot check failed: %w", err)
	}
	evalLiftNot := ModalNormalize(dctx, CubicalApp(liftNot, BoxIntro(CubicalTrue())))
	innerNotTerm, okBox := DecodeBoxIntro(evalLiftNot)
	innerNotBool, okBool := DecodeCubicalBool(innerNotTerm)
	rep.ModalLiftNotBoolEvaluated = innerNotBool
	rep.ModalLiftNotBoolVerified = okBox && okBool && !innerNotBool && ModalDefEq(dctx, evalLiftNot, BoxIntro(CubicalFalse()))

	// Dependent LetBox: prove Pi (u : Box(Bool)). Path_{Box(Bool)}(liftNot(liftNot(u)), u)
	notEquiv := BoolNotEquiv()
	depMotive := CubicalLam("z", boxBool,
		CubicalPath(boxBool, CubicalApp(liftNot, CubicalApp(liftNot, CubicalVar("z"))), CubicalVar("z")),
	)
	depInvProof := CubicalLam("u", boxBool,
		LetBox("x", CubicalVar("u"), depMotive,
			CubicalPathLam("i_dep",
				BoxIntro(CubicalPathApp(CubicalApp(notEquiv.Retract, CubicalVar("x")), IntervalVar("i_dep"))),
			),
		),
	)
	wantDepInvTy := CubicalPi("u", boxBool,
		CubicalPath(boxBool, CubicalApp(liftNot, CubicalApp(liftNot, CubicalVar("u"))), CubicalVar("u")),
	)
	if err := ModalCheck(dctx, depInvProof, wantDepInvTy); err != nil {
		return rep, fmt.Errorf("dependent LetBox involution proof failed: %w", err)
	}
	rep.DependentLetBoxVerified = true

	// 6. Crisp Modal Univalence Transport & Box-Path Equivalence:
	//    Bind crisp ua_not :: Path(U_0, Bool, Bool) := ua(BoolNotEquiv()) in Delta,
	//    then transport box(true) : Box(Bool) along i. Box(ua_not @ i) -> canonically reduces to box(false)!
	uaNot := CubicalUA(boolTy, boolTy, notEquiv)
	u0PathBool := CubicalPath(CubicalUniverse(0), boolTy, boolTy)
	crispUACtx := dctx.WithCrispDef("ua_not", u0PathBool, uaNot)

	modalUALine := ModalBox(CubicalPathApp(CubicalVar("ua_not"), IntervalVar("i_mua")))
	modalTranspTerm := CubicalTransp("i_mua", modalUALine, IntervalZero(), BoxIntro(CubicalTrue()))
	if err := ModalCheck(crispUACtx, modalTranspTerm, boxBool); err != nil {
		return rep, fmt.Errorf("modal univalence transport failed typecheck: %w", err)
	}
	modalTranspNF := ModalNormalize(crispUACtx, modalTranspTerm)
	unboxedUA, okUABox := DecodeBoxIntro(modalTranspNF)
	uaBoolVal, okUABool := DecodeCubicalBool(unboxedUA)
	rep.ModalUnivalenceResult = uaBoolVal
	rep.ModalUnivalenceVerified = okUABox && okUABool && !uaBoolVal &&
		ModalDefEq(crispUACtx, modalTranspNF, BoxIntro(CubicalFalse()))

	// Verify Box(Path_A(a0, a1)) <-> Path_{Box(A)}(box(a0), box(a1)) on crisp U_0 endpoints (Bool, Bool) with ua(notEquiv)!
	bpEquivU0 := BoxPathEquiv(CubicalUniverse(0), boolTy, boolTy)
	domWitnesses := []CubicalTerm{BoxIntro(uaNot), BoxIntro(CubicalRefl(boolTy))}
	codWitnesses := []CubicalTerm{
		CubicalPathLam("i_w", BoxIntro(CubicalPathApp(uaNot, IntervalVar("i_w")))),
		CubicalRefl(BoxIntro(boolTy)),
	}
	if err := VerifyCubicalEquivalence(dctx.toCubicalContext(), bpEquivU0, domWitnesses, codWitnesses); err != nil {
		return rep, fmt.Errorf("BoxPathEquiv(U_0, Bool, Bool) equivalence verification failed: %w", err)
	}
	fwdUA := ModalNormalize(dctx, CubicalApp(bpEquivU0.Forward, BoxIntro(uaNot)))
	bwdFwdUA := ModalNormalize(dctx, CubicalApp(bpEquivU0.Inverse, fwdUA))
	rep.BoxPathRoundTripVerified = ModalDefEq(dctx, bwdFwdUA, BoxIntro(uaNot))
	rep.BoxPathEquivVerified = true

	rep.AllChecksPassed = rep.AxiomKVerified &&
		rep.CounitTVerified &&
		rep.Comul4Verified &&
		rep.ComonadLawsVerified &&
		rep.DiaMonadVerified &&
		rep.BoxToDiaVerified &&
		rep.DiaElimNonModalRejected &&
		rep.NonCollapseRefuted &&
		rep.ModalLiftNotBoolVerified &&
		rep.DependentLetBoxVerified &&
		rep.ModalUnivalenceVerified &&
		rep.BoxPathRoundTripVerified &&
		rep.BoxPathEquivVerified

	return rep, nil
}
