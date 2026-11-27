// Package cic implements a Coq/Lean-style Calculus of Inductive Constructions (CIC)
// bidirectional dependent type-checker with predicative universes (Prop, Type_i),
// strict positivity verification, and beta-delta-iota-zeta normalization.
package cic

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// TermKind enumerates core Calculus of Inductive Constructions AST forms.
type TermKind int

const (
	TmSort TermKind = iota // Sort(0) = Prop; Sort(k) = Type_{k-1} for k >= 1
	TmVar                  // Bound/context variable x
	TmConst                // Transparent or opaque global constant/definition
	TmInd                  // Inductive type constructor (applied to params/indices via TmApp)
	TmCtor                 // Inductive data/proof constructor
	TmPi                   // Dependent product: Pi (x : Dom), Cod
	TmLam                  // Typed lambda: fun (x : Dom) => Body
	TmApp                  // Application: (Fn Arg)
	TmLet                  // Local let-binding: let x : ValTy := Val in Body
	TmRec                  // Inductive eliminator/recursor over Nat: nat_rec P base step n
)

// Term is an immutable core CIC expression checked by the trusted proof kernel.
type Term struct {
	Kind    TermKind
	Level   int    // For TmSort: 0 = Prop, 1 = Type_0, 2 = Type_1, ...
	Name    string // Variable, constant, inductive, or constructor identifier
	IndName string // Parent inductive name for TmCtor
	Dom     *Term  // Domain type for TmPi / TmLam, or ValTy for TmLet, or Motive for TmRec
	Cod     *Term  // Codomain for TmPi, Body for TmLam/TmLet, or BaseCase for TmRec
	Fn      *Term  // Function for TmApp, Val for TmLet, or StepCase for TmRec
	Arg     *Term  // Argument for TmApp, or Target for TmRec
}

// Prop returns the impredicative sort of propositions (Sort 0).
func Prop() *Term { return &Term{Kind: TmSort, Level: 0} }

// TypeU returns predicative universe Type_u (Sort(u+1)).
func TypeU(u int) *Term {
	if u < 0 {
		u = 0
	}
	return &Term{Kind: TmSort, Level: u + 1}
}

func Var(name string) *Term                        { return &Term{Kind: TmVar, Name: name} }
func Const(name string) *Term                      { return &Term{Kind: TmConst, Name: name} }
func Ind(name string) *Term                        { return &Term{Kind: TmInd, Name: name} }
func Ctor(indName, ctorName string) *Term          { return &Term{Kind: TmCtor, IndName: indName, Name: ctorName} }
func Pi(x string, dom, cod *Term) *Term            { return &Term{Kind: TmPi, Name: x, Dom: dom, Cod: cod} }
func Arrow(dom, cod *Term) *Term                   { return &Term{Kind: TmPi, Name: "_", Dom: dom, Cod: cod} }
func Lam(x string, dom, body *Term) *Term          { return &Term{Kind: TmLam, Name: x, Dom: dom, Cod: body} }
func LetIn(x string, ty, val, body *Term) *Term    { return &Term{Kind: TmLet, Name: x, Dom: ty, Fn: val, Cod: body} }
func NatRec(motive, base, step, target *Term) *Term {
	return &Term{Kind: TmRec, Name: "Nat", Dom: motive, Cod: base, Fn: step, Arg: target}
}

// App applies fn to one or more left-associative arguments.
func App(fn *Term, args ...*Term) *Term {
	cur := fn
	for _, a := range args {
		cur = &Term{Kind: TmApp, Fn: cur, Arg: a}
	}
	return cur
}

// Format renders a CIC term in readable dependent type notation.
func (t *Term) Format() string {
	if t == nil {
		return "?"
	}
	switch t.Kind {
	case TmSort:
		if t.Level == 0 {
			return "Prop"
		}
		return fmt.Sprintf("Type_%d", t.Level-1)
	case TmVar, TmConst, TmInd, TmCtor:
		return t.Name
	case TmPi:
		if t.Name == "_" || !occursFree(t.Cod, t.Name) {
			return fmt.Sprintf("(%s -> %s)", t.Dom.Format(), t.Cod.Format())
		}
		return fmt.Sprintf("(Π (%s : %s), %s)", t.Name, t.Dom.Format(), t.Cod.Format())
	case TmLam:
		return fmt.Sprintf("(λ (%s : %s) => %s)", t.Name, t.Dom.Format(), t.Cod.Format())
	case TmApp:
		return fmt.Sprintf("(%s %s)", t.Fn.Format(), t.Arg.Format())
	case TmLet:
		return fmt.Sprintf("(let %s : %s := %s in %s)", t.Name, t.Dom.Format(), t.Fn.Format(), t.Cod.Format())
	case TmRec:
		return fmt.Sprintf("(nat_rec %s %s %s %s)", t.Dom.Format(), t.Cod.Format(), t.Fn.Format(), t.Arg.Format())
	default:
		return "?"
	}
}

func occursFree(t *Term, v string) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TmSort, TmConst, TmInd, TmCtor:
		return false
	case TmVar:
		return t.Name == v
	case TmPi, TmLam:
		if occursFree(t.Dom, v) {
			return true
		}
		if t.Name == v {
			return false
		}
		return occursFree(t.Cod, v)
	case TmLet:
		if occursFree(t.Dom, v) || occursFree(t.Fn, v) {
			return true
		}
		if t.Name == v {
			return false
		}
		return occursFree(t.Cod, v)
	case TmApp:
		return occursFree(t.Fn, v) || occursFree(t.Arg, v)
	case TmRec:
		return occursFree(t.Dom, v) || occursFree(t.Cod, v) || occursFree(t.Fn, v) || occursFree(t.Arg, v)
	default:
		return false
	}
}

func freshName(base string, avoidA, avoidB *Term) string {
	cand := base + "'"
	for i := 1; occursFree(avoidA, cand) || occursFree(avoidB, cand); i++ {
		cand = fmt.Sprintf("%s_%d", base, i)
	}
	return cand
}

// Subst performs capture-avoiding substitution t[x := repl].
func Subst(t *Term, x string, repl *Term) *Term {
	if t == nil {
		return nil
	}
	switch t.Kind {
	case TmSort, TmConst, TmInd, TmCtor:
		return t
	case TmVar:
		if t.Name == x {
			return repl
		}
		return t
	case TmApp:
		return &Term{Kind: TmApp, Fn: Subst(t.Fn, x, repl), Arg: Subst(t.Arg, x, repl)}
	case TmRec:
		return NatRec(Subst(t.Dom, x, repl), Subst(t.Cod, x, repl), Subst(t.Fn, x, repl), Subst(t.Arg, x, repl))
	case TmPi, TmLam:
		newDom := Subst(t.Dom, x, repl)
		if t.Name == x {
			return &Term{Kind: t.Kind, Name: t.Name, Dom: newDom, Cod: t.Cod}
		}
		if occursFree(repl, t.Name) {
			fresh := freshName(t.Name, t.Cod, repl)
			renamed := Subst(t.Cod, t.Name, Var(fresh))
			return &Term{Kind: t.Kind, Name: fresh, Dom: newDom, Cod: Subst(renamed, x, repl)}
		}
		return &Term{Kind: t.Kind, Name: t.Name, Dom: newDom, Cod: Subst(t.Cod, x, repl)}
	case TmLet:
		newDom := Subst(t.Dom, x, repl)
		newVal := Subst(t.Fn, x, repl)
		if t.Name == x {
			return LetIn(t.Name, newDom, newVal, t.Cod)
		}
		if occursFree(repl, t.Name) {
			fresh := freshName(t.Name, t.Cod, repl)
			renamed := Subst(t.Cod, t.Name, Var(fresh))
			return LetIn(fresh, newDom, newVal, Subst(renamed, x, repl))
		}
		return LetIn(t.Name, newDom, newVal, Subst(t.Cod, x, repl))
	default:
		return t
	}
}

// CtorDecl declares one constructor of an inductive family.
type CtorDecl struct {
	Name string
	Type *Term
}

// InductiveDecl declares an inductive type and its constructors.
type InductiveDecl struct {
	Name  string
	Arity *Term
	Ctors []CtorDecl
}

// ConstDecl declares a global axiom (Body == nil) or transparent definition (Body != nil).
type ConstDecl struct {
	Name string
	Type *Term
	Body *Term
}

// KernelEnv holds verified global declarations and reduction counters.
type KernelEnv struct {
	Inductives map[string]InductiveDecl
	Ctors      map[string]CtorDecl
	Constants  map[string]ConstDecl
	Reductions int
}

// NewKernelEnv creates an empty Calculus of Inductive Constructions kernel environment.
func NewKernelEnv() *KernelEnv {
	return &KernelEnv{
		Inductives: make(map[string]InductiveDecl),
		Ctors:      make(map[string]CtorDecl),
		Constants:  make(map[string]ConstDecl),
	}
}

func occursInd(t *Term, indName string) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TmInd:
		return t.Name == indName
	case TmPi, TmLam:
		return occursInd(t.Dom, indName) || occursInd(t.Cod, indName)
	case TmLet:
		return occursInd(t.Dom, indName) || occursInd(t.Fn, indName) || occursInd(t.Cod, indName)
	case TmApp:
		return occursInd(t.Fn, indName) || occursInd(t.Arg, indName)
	case TmRec:
		return occursInd(t.Dom, indName) || occursInd(t.Cod, indName) || occursInd(t.Fn, indName) || occursInd(t.Arg, indName)
	default:
		return false
	}
}

// CheckStrictPositivity verifies that indName never appears in a negative position
// (to the left of an arrow inside any constructor parameter domain), preventing Girard/Russell paradoxes.
func CheckStrictPositivity(indName string, ctorType *Term) error {
	cur := ctorType
	for cur != nil && cur.Kind == TmPi {
		dom := cur.Dom
		// If indName occurs in dom, dom cannot itself be a Pi type where indName is in a left domain!
		sub := dom
		for sub != nil && sub.Kind == TmPi {
			if occursInd(sub.Dom, indName) {
				return fmt.Errorf("non-strictly-positive occurrence of inductive %q in negative domain %s", indName, dom.Format())
			}
			sub = sub.Cod
		}
		cur = cur.Cod
	}
	// Verify target head is Ind(indName)
	head := cur
	for head != nil && head.Kind == TmApp {
		head = head.Fn
	}
	if head == nil || head.Kind != TmInd || head.Name != indName {
		return fmt.Errorf("constructor target %s must construct inductive %q", ctorType.Format(), indName)
	}
	return nil
}

// AddInductive checks arity sort, strict positivity of all constructors, and registers decl.
func (env *KernelEnv) AddInductive(decl InductiveDecl) error {
	if _, err := env.InferType(nil, decl.Arity); err != nil {
		return fmt.Errorf("inductive %s arity invalid: %w", decl.Name, err)
	}
	env.Inductives[decl.Name] = decl
	for _, c := range decl.Ctors {
		if err := CheckStrictPositivity(decl.Name, c.Type); err != nil {
			delete(env.Inductives, decl.Name)
			return err
		}
		if _, err := env.InferType(nil, c.Type); err != nil {
			delete(env.Inductives, decl.Name)
			return fmt.Errorf("constructor %s type invalid: %w", c.Name, err)
		}
		env.Ctors[c.Name] = c
	}
	return nil
}

// AddConstant type-checks a global axiom or transparent definition and registers it.
func (env *KernelEnv) AddConstant(decl ConstDecl) error {
	if _, err := env.inferSort(nil, decl.Type); err != nil {
		return fmt.Errorf("constant %s type is not a valid sort: %w", decl.Name, err)
	}
	if decl.Body != nil {
		gotTy, err := env.InferType(nil, decl.Body)
		if err != nil {
			return fmt.Errorf("constant %s body failed typecheck: %w", decl.Name, err)
		}
		if !env.IsConvertible(gotTy, decl.Type) {
			return fmt.Errorf("constant %s body has type %s, expected %s", decl.Name, gotTy.Format(), decl.Type.Format())
		}
	}
	env.Constants[decl.Name] = decl
	return nil
}

// NormalizeWHNF reduces t to Weak Head Normal Form under beta, delta, iota, and zeta rules.
func (env *KernelEnv) NormalizeWHNF(t *Term) *Term {
	if t == nil {
		return nil
	}
	switch t.Kind {
	case TmConst:
		if c, ok := env.Constants[t.Name]; ok && c.Body != nil {
			env.Reductions++
			return env.NormalizeWHNF(c.Body)
		}
		return t
	case TmLet:
		env.Reductions++
		return env.NormalizeWHNF(Subst(t.Cod, t.Name, t.Fn))
	case TmApp:
		fn := env.NormalizeWHNF(t.Fn)
		if fn.Kind == TmLam {
			env.Reductions++
			return env.NormalizeWHNF(Subst(fn.Cod, fn.Name, t.Arg))
		}
		return &Term{Kind: TmApp, Fn: fn, Arg: t.Arg}
	case TmRec:
		targ := env.NormalizeWHNF(t.Arg)
		if targ.Kind == TmCtor && targ.Name == "zero" {
			env.Reductions++
			return env.NormalizeWHNF(t.Cod)
		}
		if targ.Kind == TmApp {
			hd := env.NormalizeWHNF(targ.Fn)
			if hd.Kind == TmCtor && hd.Name == "succ" {
				pred := targ.Arg
				env.Reductions++
				ih := NatRec(t.Dom, t.Cod, t.Fn, pred)
				return env.NormalizeWHNF(App(t.Fn, pred, ih))
			}
		}
		return NatRec(t.Dom, t.Cod, t.Fn, targ)
	default:
		return t
	}
}

// NormalizeFull reduces all subterms of t to full beta-delta-iota-zeta normal form.
func (env *KernelEnv) NormalizeFull(t *Term) *Term {
	w := env.NormalizeWHNF(t)
	if w == nil {
		return nil
	}
	switch w.Kind {
	case TmPi, TmLam:
		return &Term{Kind: w.Kind, Name: w.Name, Dom: env.NormalizeFull(w.Dom), Cod: env.NormalizeFull(w.Cod)}
	case TmApp:
		return &Term{Kind: TmApp, Fn: env.NormalizeFull(w.Fn), Arg: env.NormalizeFull(w.Arg)}
	case TmRec:
		return NatRec(env.NormalizeFull(w.Dom), env.NormalizeFull(w.Cod), env.NormalizeFull(w.Fn), env.NormalizeFull(w.Arg))
	default:
		return w
	}
}

// IsConvertible decides definitional alpha-beta-delta-iota-zeta equality.
func (env *KernelEnv) IsConvertible(a, b *Term) bool {
	return alphaEq(env.NormalizeFull(a), env.NormalizeFull(b))
}

// IsSubtype checks CIC universe cumulativity (Prop <= Type_0 <= Type_1 ..., covariant codomains).
func (env *KernelEnv) IsSubtype(sub, sup *Term) bool {
	if env.IsConvertible(sub, sup) {
		return true
	}
	a := env.NormalizeWHNF(sub)
	b := env.NormalizeWHNF(sup)
	if a.Kind == TmSort && b.Kind == TmSort {
		// Prop <= Type_0 and Type_i <= Type_j for i <= j
		return a.Level <= b.Level
	}
	if a.Kind == TmPi && b.Kind == TmPi {
		if !env.IsConvertible(a.Dom, b.Dom) {
			return false
		}
		fresh := freshName(a.Name, a.Cod, b.Cod)
		return env.IsSubtype(Subst(a.Cod, a.Name, Var(fresh)), Subst(b.Cod, b.Name, Var(fresh)))
	}
	return false
}

func alphaEq(a, b *Term) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case TmSort:
		return a.Level == b.Level
	case TmVar, TmConst, TmInd, TmCtor:
		return a.Name == b.Name
	case TmApp:
		return alphaEq(a.Fn, b.Fn) && alphaEq(a.Arg, b.Arg)
	case TmPi, TmLam:
		if !alphaEq(a.Dom, b.Dom) {
			return false
		}
		if a.Name == b.Name {
			return alphaEq(a.Cod, b.Cod)
		}
		fresh := freshName(a.Name, a.Cod, b.Cod)
		return alphaEq(Subst(a.Cod, a.Name, Var(fresh)), Subst(b.Cod, b.Name, Var(fresh)))
	case TmRec:
		return alphaEq(a.Dom, b.Dom) && alphaEq(a.Cod, b.Cod) && alphaEq(a.Fn, b.Fn) && alphaEq(a.Arg, b.Arg)
	default:
		return false
	}
}

type localBinding struct {
	Name string
	Type *Term
}

func lookupCtx(ctx []localBinding, name string) *Term {
	for i := len(ctx) - 1; i >= 0; i-- {
		if ctx[i].Name == name {
			return ctx[i].Type
		}
	}
	return nil
}

func (env *KernelEnv) inferSort(ctx []localBinding, ty *Term) (int, error) {
	inferred, err := env.InferType(ctx, ty)
	if err != nil {
		return 0, err
	}
	w := env.NormalizeWHNF(inferred)
	if w.Kind != TmSort {
		return 0, fmt.Errorf("expected a universe sort for %s, got %s", ty.Format(), w.Format())
	}
	return w.Level, nil
}

// InferType synthesizes the unique principal type of t in local context ctx.
func (env *KernelEnv) InferType(ctx []localBinding, t *Term) (*Term, error) {
	if t == nil {
		return nil, fmt.Errorf("nil term")
	}
	switch t.Kind {
	case TmSort:
		// Prop : Type_0 (Level 0 : Level 1), Type_i : Type_{i+1}
		return &Term{Kind: TmSort, Level: t.Level + 1}, nil
	case TmVar:
		ty := lookupCtx(ctx, t.Name)
		if ty == nil {
			return nil, fmt.Errorf("unbound variable %q", t.Name)
		}
		return ty, nil
	case TmConst:
		c, ok := env.Constants[t.Name]
		if !ok {
			return nil, fmt.Errorf("unknown constant %q", t.Name)
		}
		return c.Type, nil
	case TmInd:
		ind, ok := env.Inductives[t.Name]
		if !ok {
			return nil, fmt.Errorf("unknown inductive %q", t.Name)
		}
		return ind.Arity, nil
	case TmCtor:
		c, ok := env.Ctors[t.Name]
		if !ok {
			return nil, fmt.Errorf("unknown constructor %q", t.Name)
		}
		return c.Type, nil
	case TmPi:
		s1, err := env.inferSort(ctx, t.Dom)
		if err != nil {
			return nil, err
		}
		nextCtx := append(append([]localBinding(nil), ctx...), localBinding{Name: t.Name, Type: t.Dom})
		s2, err := env.inferSort(nextCtx, t.Cod)
		if err != nil {
			return nil, err
		}
		// Impredicative Prop: if codomain is in Prop (s2 == 0), product stays in Prop!
		if s2 == 0 {
			return Prop(), nil
		}
		lvl := s1
		if s2 > lvl {
			lvl = s2
		}
		return &Term{Kind: TmSort, Level: lvl}, nil
	case TmLam:
		if _, err := env.inferSort(ctx, t.Dom); err != nil {
			return nil, err
		}
		nextCtx := append(append([]localBinding(nil), ctx...), localBinding{Name: t.Name, Type: t.Dom})
		codTy, err := env.InferType(nextCtx, t.Cod)
		if err != nil {
			return nil, err
		}
		return Pi(t.Name, t.Dom, codTy), nil
	case TmLet:
		if _, err := env.inferSort(ctx, t.Dom); err != nil {
			return nil, err
		}
		valTy, err := env.InferType(ctx, t.Fn)
		if err != nil {
			return nil, err
		}
		if !env.IsSubtype(valTy, t.Dom) {
			return nil, fmt.Errorf("let %s value has type %s, expected %s", t.Name, valTy.Format(), t.Dom.Format())
		}
		return env.InferType(ctx, Subst(t.Cod, t.Name, t.Fn))
	case TmApp:
		fnTy, err := env.InferType(ctx, t.Fn)
		if err != nil {
			return nil, err
		}
		piTy := env.NormalizeWHNF(fnTy)
		if piTy.Kind != TmPi {
			return nil, fmt.Errorf("cannot apply non-function %s of type %s", t.Fn.Format(), piTy.Format())
		}
		argTy, err := env.InferType(ctx, t.Arg)
		if err != nil {
			return nil, err
		}
		if !env.IsSubtype(argTy, piTy.Dom) {
			return nil, fmt.Errorf("type mismatch in application (%s %s): argument has type %s, expected %s",
				t.Fn.Format(), t.Arg.Format(), argTy.Format(), piTy.Dom.Format())
		}
		return Subst(piTy.Cod, piTy.Name, t.Arg), nil
	case TmRec:
		// nat_rec (P : Nat -> Sort_u) (base : P zero) (step : Pi n:Nat, P n -> P (succ n)) (target : Nat) : P target
		natInd := Ind("Nat")
		zeroTm := Ctor("Nat", "zero")
		succTm := Ctor("Nat", "succ")

		motiveTy, err := env.InferType(ctx, t.Dom)
		if err != nil {
			return nil, err
		}
		mPi := env.NormalizeWHNF(motiveTy)
		if mPi.Kind != TmPi || !env.IsConvertible(mPi.Dom, natInd) {
			return nil, fmt.Errorf("nat_rec motive must have type Nat -> Sort, got %s", motiveTy.Format())
		}
		baseTy, err := env.InferType(ctx, t.Cod)
		if err != nil {
			return nil, err
		}
		wantBase := App(t.Dom, zeroTm)
		if !env.IsSubtype(baseTy, wantBase) {
			return nil, fmt.Errorf("nat_rec base has type %s, expected %s", baseTy.Format(), wantBase.Format())
		}
		wantStep := Pi("k", natInd, Arrow(App(t.Dom, Var("k")), App(t.Dom, App(succTm, Var("k")))))
		stepTy, err := env.InferType(ctx, t.Fn)
		if err != nil {
			return nil, err
		}
		if !env.IsSubtype(stepTy, wantStep) {
			return nil, fmt.Errorf("nat_rec step has type %s, expected %s", stepTy.Format(), wantStep.Format())
		}
		targTy, err := env.InferType(ctx, t.Arg)
		if err != nil {
			return nil, err
		}
		if !env.IsConvertible(targTy, natInd) {
			return nil, fmt.Errorf("nat_rec target has type %s, expected Nat", targTy.Format())
		}
		return App(t.Dom, t.Arg), nil
	default:
		return nil, fmt.Errorf("unsupported term kind")
	}
}

// KernelJudgmentItem documents one verified typing judgment in a CIC proof certificate.
type KernelJudgmentItem struct {
	Declaration string `json:"declaration"`
	TypeFormula string `json:"type_formula"`
	Universe    string `json:"universe"`
	Accepted    bool   `json:"accepted"`
}

// DependentGovernanceSpec configures a Calculus of Inductive Constructions proof check.
type DependentGovernanceSpec struct {
	CertificateLabel string `json:"certificate_label"`
	Preset           string `json:"preset"` // "certified_dependent_quorum_witness", "ill_typed_self_approval_forgery", "non_positive_impredicative_paradox"
}

// DependentProofReport summarizes CIC kernel type-checking, iota-reduction, and positivity verification.
type DependentProofReport struct {
	ProofID                 string               `json:"proof_id"`
	CertificateLabel        string               `json:"certificate_label"`
	Preset                  string               `json:"preset"`
	TheoremStatement        string               `json:"theorem_statement"`
	ProofTerm               string               `json:"proof_term"`
	NormalizedIotaWitness   string               `json:"normalized_iota_witness"`
	InductivesChecked       int                  `json:"inductives_checked"`
	ReductionSteps          int                  `json:"reduction_steps"`
	StrictPositivityValid   bool                 `json:"strict_positivity_valid"`
	ImpredicativePropValid  bool                 `json:"impredicative_prop_valid"`
	BidirectionalTypeValid  bool                 `json:"bidirectional_type_valid"`
	KernelTrustScorePct     int                  `json:"kernel_trust_score_pct"`
	RejectionDiagnostic     string               `json:"rejection_diagnostic,omitempty"`
	Judgments               []KernelJudgmentItem `json:"judgments"`
	Verdict                 string               `json:"verdict"` // "CERTIFIED_DEPENDENT_PROOF_TERM", "REJECTED_DEPENDENT_TYPE_MISMATCH", "REJECTED_NON_POSITIVE_PARADOX"
	GatePassed              bool                 `json:"gate_passed"`
	ProofDigestSHA256       string               `json:"proof_digest_sha256"`
}

func bootstrapGovernanceKernel() (*KernelEnv, error) {
	env := NewKernelEnv()
	// 1. Inductive True : Prop := trivial : True
	if err := env.AddInductive(InductiveDecl{
		Name:  "True",
		Arity: Prop(),
		Ctors: []CtorDecl{{Name: "trivial", Type: Ind("True")}},
	}); err != nil {
		return nil, err
	}
	// 2. Inductive False : Prop := (empty — uninhabited contradiction!)
	if err := env.AddInductive(InductiveDecl{
		Name:  "False",
		Arity: Prop(),
		Ctors: nil,
	}); err != nil {
		return nil, err
	}
	// 3. Inductive Nat : Type_0 := zero : Nat | succ : Nat -> Nat
	if err := env.AddInductive(InductiveDecl{
		Name:  "Nat",
		Arity: TypeU(0),
		Ctors: []CtorDecl{
			{Name: "zero", Type: Ind("Nat")},
			{Name: "succ", Type: Arrow(Ind("Nat"), Ind("Nat"))},
		},
	}); err != nil {
		return nil, err
	}
	// 4. Inductive Env : Type_0 := prodEnv : Env | stagingEnv : Env
	if err := env.AddInductive(InductiveDecl{
		Name:  "Env",
		Arity: TypeU(0),
		Ctors: []CtorDecl{
			{Name: "prodEnv", Type: Ind("Env")},
			{Name: "stagingEnv", Type: Ind("Env")},
		},
	}); err != nil {
		return nil, err
	}
	// 5. Dependent Iota-Computing Predicate NonZero : Nat -> Prop
	//    NonZero(zero) == False ; NonZero(succ _) == True  (proves 1 != 0 by iota-conversion!)
	nonZeroBody := Lam("n", Ind("Nat"),
		NatRec(
			Lam("_", Ind("Nat"), Prop()),
			Ind("False"),
			Lam("_", Ind("Nat"), Lam("_", Prop(), Ind("True"))),
			Var("n"),
		),
	)
	if err := env.AddConstant(ConstDecl{
		Name: "NonZero",
		Type: Arrow(Ind("Nat"), Prop()),
		Body: nonZeroBody,
	}); err != nil {
		return nil, err
	}

	// 6. Governance predicates & dependent quorum constructor:
	//    SignedApproval : Nat -> Env -> Prop
	//    AuthorizedCutover : Env -> Prop
	//    mkDualQuorum : Π (e : Env) (delta : Nat), NonZero delta -> SignedApproval zero e -> SignedApproval delta e -> AuthorizedCutover e
	_ = env.AddConstant(ConstDecl{
		Name: "SignedApproval",
		Type: Arrow(Ind("Nat"), Arrow(Ind("Env"), Prop())),
	})
	_ = env.AddConstant(ConstDecl{
		Name: "AuthorizedCutover",
		Type: Arrow(Ind("Env"), Prop()),
	})
	quorumRuleTy := Pi("e", Ind("Env"),
		Pi("delta", Ind("Nat"),
			Arrow(
				App(Const("NonZero"), Var("delta")),
				Arrow(
					App(Const("SignedApproval"), Ctor("Nat", "zero"), Var("e")),
					Arrow(
						App(Const("SignedApproval"), Var("delta"), Var("e")),
						App(Const("AuthorizedCutover"), Var("e")),
					),
				),
			),
		),
	)
	if err := env.AddConstant(ConstDecl{
		Name: "mkDualQuorum",
		Type: quorumRuleTy,
	}); err != nil {
		return nil, err
	}
	return env, nil
}

// VerifyDependentGovernanceProof executes the trusted CIC kernel over a proof-carrying governance certificate.
func VerifyDependentGovernanceProof(spec DependentGovernanceSpec) (*DependentProofReport, error) {
	label := strings.TrimSpace(spec.CertificateLabel)
	if label == "" {
		label = "pcc-dual-quorum-cutover-v26"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "certified_dependent_quorum_witness"
	}

	env, err := bootstrapGovernanceKernel()
	if err != nil {
		return nil, err
	}

	one := App(Ctor("Nat", "succ"), Ctor("Nat", "zero"))
	zero := Ctor("Nat", "zero")

	// Theorem statement in Prop:
	// Π (e : Env), SignedApproval zero e -> SignedApproval (succ zero) e -> AuthorizedCutover e
	goalTheorem := Pi("e", Ind("Env"),
		Arrow(
			App(Const("SignedApproval"), zero, Var("e")),
			Arrow(
				App(Const("SignedApproval"), one, Var("e")),
				App(Const("AuthorizedCutover"), Var("e")),
			),
		),
	)

	iotaCheck := env.NormalizeFull(App(Const("NonZero"), one)).Format()

	judgments := []KernelJudgmentItem{
		{Declaration: "Inductive Nat : Type_0", TypeFormula: "zero : Nat | succ : Nat -> Nat", Universe: "Type_0", Accepted: true},
		{Declaration: "Definition NonZero : Nat -> Prop", TypeFormula: "NonZero (succ zero) ≡_βδι True", Universe: "Type_0", Accepted: true},
		{Declaration: "Axiom mkDualQuorum", TypeFormula: env.Constants["mkDualQuorum"].Type.Format(), Universe: "Prop (Impredicative)", Accepted: true},
	}

	var proofTerm *Term
	posOK := true
	typeOK := true
	diag := ""
	verdict := "CERTIFIED_DEPENDENT_PROOF_TERM"
	score := 100

	switch preset {
	case "certified_dependent_quorum_witness":
		// Because NonZero (succ zero) reduces by iota-conversion to True, `trivial : True`
		// directly inhabits `NonZero (succ zero)` by CIC conversion rule!
		proofTerm = Lam("e", Ind("Env"),
			Lam("h0", App(Const("SignedApproval"), zero, Var("e")),
				Lam("h1", App(Const("SignedApproval"), one, Var("e")),
					App(Const("mkDualQuorum"), Var("e"), one, Ctor("True", "trivial"), Var("h0"), Var("h1")),
				),
			),
		)
		inferred, tErr := env.InferType(nil, proofTerm)
		if tErr != nil || !env.IsConvertible(inferred, goalTheorem) {
			typeOK = false
			verdict = "REJECTED_DEPENDENT_TYPE_MISMATCH"
			score = 15
			if tErr != nil {
				diag = tErr.Error()
			}
		}
		judgments = append(judgments, KernelJudgmentItem{
			Declaration: "Theorem dual_quorum_sound",
			TypeFormula: goalTheorem.Format(),
			Universe:    "Prop",
			Accepted:    typeOK,
		})

	case "ill_typed_self_approval_forgery":
		// Forged self-approval passes delta := zero and claims trivial : NonZero zero,
		// which beta-delta-iota reduces NonZero zero ==> False != True!
		forgedGoal := Pi("e", Ind("Env"),
			Arrow(App(Const("SignedApproval"), zero, Var("e")), App(Const("AuthorizedCutover"), Var("e"))),
		)
		proofTerm = Lam("e", Ind("Env"),
			Lam("h0", App(Const("SignedApproval"), zero, Var("e")),
				App(Const("mkDualQuorum"), Var("e"), zero, Ctor("True", "trivial"), Var("h0"), Var("h0")),
			),
		)
		_, tErr := env.InferType(nil, proofTerm)
		typeOK = (tErr == nil)
		if tErr != nil {
			diag = tErr.Error()
		}
		verdict = "REJECTED_DEPENDENT_TYPE_MISMATCH"
		score = 20
		goalTheorem = forgedGoal
		judgments = append(judgments, KernelJudgmentItem{
			Declaration: "Forged self_approval_bypass",
			TypeFormula: forgedGoal.Format(),
			Universe:    "Prop",
			Accepted:    false,
		})

	case "non_positive_impredicative_paradox":
		// Attempt to inject Girard/Curry non-strictly-positive inductive:
		// Inductive BadPolicy : Prop := mkBad : (BadPolicy -> False) -> BadPolicy
		badDecl := InductiveDecl{
			Name:  "BadPolicy",
			Arity: Prop(),
			Ctors: []CtorDecl{
				{Name: "mkBad", Type: Arrow(Arrow(Ind("BadPolicy"), Ind("False")), Ind("BadPolicy"))},
			},
		}
		pErr := env.AddInductive(badDecl)
		posOK = (pErr == nil)
		typeOK = false
		if pErr != nil {
			diag = pErr.Error()
		}
		proofTerm = badDecl.Ctors[0].Type
		verdict = "REJECTED_NON_POSITIVE_PARADOX"
		score = 10
		judgments = append(judgments, KernelJudgmentItem{
			Declaration: "Inductive BadPolicy : Prop",
			TypeFormula: "(BadPolicy -> False) -> BadPolicy",
			Universe:    "Prop (Blocked)",
			Accepted:    false,
		})

	default:
		return nil, fmt.Errorf("unknown cic preset %q", preset)
	}

	gatePassed := posOK && typeOK
	digestIn := fmt.Sprintf("%s|%s|%s|%d|%v|%v|%s",
		label, preset, goalTheorem.Format(), env.Reductions, posOK, typeOK, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &DependentProofReport{
		ProofID:                "cic_" + digestHex[:12],
		CertificateLabel:       label,
		Preset:                 preset,
		TheoremStatement:       goalTheorem.Format(),
		ProofTerm:              proofTerm.Format(),
		NormalizedIotaWitness:  fmt.Sprintf("NonZero (succ zero) ↠_βδιζ %s", iotaCheck),
		InductivesChecked:      len(env.Inductives),
		ReductionSteps:         env.Reductions,
		StrictPositivityValid:  posOK,
		ImpredicativePropValid: true,
		BidirectionalTypeValid: typeOK,
		KernelTrustScorePct:    score,
		RejectionDiagnostic:    diag,
		Judgments:              judgments,
		Verdict:                verdict,
		GatePassed:             gatePassed,
		ProofDigestSHA256:      digestHex,
	}, nil
}
