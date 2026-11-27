package gentzen

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrMLTTUnboundVar indicates a free variable not bound in the current typing context.
	ErrMLTTUnboundVar = errors.New("gentzen/mltt: unbound variable in typing context")
	// ErrMLTTTypeMismatch indicates a definitional inequality or subtype failure during bidirectional checking.
	ErrMLTTTypeMismatch = errors.New("gentzen/mltt: definitional type mismatch")
	// ErrMLTTUniverseParadox indicates an invalid universe level or self-referential Girard/Russell typing attempt.
	ErrMLTTUniverseParadox = errors.New("gentzen/mltt: predicative universe violation (Girard/Russell paradox blocked)")
	// ErrMLTTCannotInfer indicates an unannotated introduction term passed to Infer without a checking type.
	ErrMLTTCannotInfer = errors.New("gentzen/mltt: term requires bidirectional Check mode or explicit annotation")
)

// MLTTKind enumerates surface/core term constructors in Martin-Lof Intuitionistic Type Theory.
type MLTTKind string

const (
	MLTTKindVar      MLTTKind = "var"
	MLTTKindUniverse MLTTKind = "universe"
	MLTTKindPi       MLTTKind = "pi"
	MLTTKindLam      MLTTKind = "lam"
	MLTTKindApp      MLTTKind = "app"
	MLTTKindSigma    MLTTKind = "sigma"
	MLTTKindPair     MLTTKind = "pair"
	MLTTKindFst      MLTTKind = "fst"
	MLTTKindSnd      MLTTKind = "snd"
	MLTTKindId       MLTTKind = "id"
	MLTTKindRefl     MLTTKind = "refl"
	MLTTKindJ        MLTTKind = "j"
	MLTTKindSum      MLTTKind = "sum"
	MLTTKindInl      MLTTKind = "inl"
	MLTTKindInr      MLTTKind = "inr"
	MLTTKindCase     MLTTKind = "case"
	MLTTKindEmpty    MLTTKind = "empty"
	MLTTKindAbsurd   MLTTKind = "absurd"
	MLTTKindUnit     MLTTKind = "unit"
	MLTTKindStar     MLTTKind = "star"
	MLTTKindNat      MLTTKind = "nat"
	MLTTKindZero     MLTTKind = "zero"
	MLTTKindSucc     MLTTKind = "succ"
	MLTTKindNatRec   MLTTKind = "nat_rec"
	MLTTKindAnn      MLTTKind = "ann"
	MLTTKindLet      MLTTKind = "let"
)

// MLTTTerm represents a named surface AST node in intensional Martin-Lof Dependent Type Theory.
// Internally, the kernel resolves bound names to nameless de Bruijn indices and evaluates via
// Normalization-by-Evaluation (NbE) with predicative cumulative universes U_0 : U_1 : U_2 : ...
type MLTTTerm struct {
	Kind   MLTTKind  `json:"kind"`
	Name   string    `json:"name,omitempty"`
	Name2  string    `json:"name2,omitempty"`
	Name3  string    `json:"name3,omitempty"`
	Level  int       `json:"level,omitempty"`
	T1     *MLTTTerm `json:"t1,omitempty"`
	T2     *MLTTTerm `json:"t2,omitempty"`
	T3     *MLTTTerm `json:"t3,omitempty"`
	T4     *MLTTTerm `json:"t4,omitempty"`
	T5     *MLTTTerm `json:"t5,omitempty"`
	T6     *MLTTTerm `json:"t6,omitempty"`
}

func boxTerm(t MLTTTerm) *MLTTTerm {
	c := t
	return &c
}

// MLTTVar constructs a variable reference.
func MLTTVar(name string) MLTTTerm { return MLTTTerm{Kind: MLTTKindVar, Name: name} }

// MLTTUniverse constructs predicative cumulative universe U_level (level >= 0).
func MLTTUniverse(level int) MLTTTerm { return MLTTTerm{Kind: MLTTKindUniverse, Level: level} }

// MLTTPi constructs dependent function space Pi (x : dom). cod.
func MLTTPi(x string, dom, cod MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindPi, Name: x, T1: boxTerm(dom), T2: boxTerm(cod)}
}

// MLTTArrow constructs non-dependent function type A -> B := Pi (_ : A). B.
func MLTTArrow(dom, cod MLTTTerm) MLTTTerm {
	return MLTTPi("_", dom, cod)
}

// MLTTLam constructs an unannotated lambda abstraction \x. body (checked via bidirectional Check).
func MLTTLam(x string, body MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindLam, Name: x, T2: boxTerm(body)}
}

// MLTTLamAnn constructs a domain-annotated lambda abstraction \(x : dom). body (inferable via Infer).
func MLTTLamAnn(x string, dom, body MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindLam, Name: x, T1: boxTerm(dom), T2: boxTerm(body)}
}

// MLTTApp constructs dependent application fn(arg).
func MLTTApp(fn, arg MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindApp, T1: boxTerm(fn), T2: boxTerm(arg)}
}

// MLTTApps left-associatively applies fn to args.
func MLTTApps(fn MLTTTerm, args ...MLTTTerm) MLTTTerm {
	acc := fn
	for _, a := range args {
		acc = MLTTApp(acc, a)
	}
	return acc
}

// MLTTSigma constructs dependent pair / constructive existential type Sigma (x : dom). cod.
func MLTTSigma(x string, dom, cod MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindSigma, Name: x, T1: boxTerm(dom), T2: boxTerm(cod)}
}

// MLTTProd constructs non-dependent Cartesian product A x B := Sigma (_ : A). B.
func MLTTProd(a, b MLTTTerm) MLTTTerm {
	return MLTTSigma("_", a, b)
}

// MLTTPair constructs dependent witness pair <fst, snd>.
func MLTTPair(fst, snd MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindPair, T1: boxTerm(fst), T2: boxTerm(snd)}
}

// MLTTFst constructs first projection pi_1(p).
func MLTTFst(p MLTTTerm) MLTTTerm { return MLTTTerm{Kind: MLTTKindFst, T1: boxTerm(p)} }

// MLTTSnd constructs dependent second projection pi_2(p).
func MLTTSnd(p MLTTTerm) MLTTTerm { return MLTTTerm{Kind: MLTTKindSnd, T1: boxTerm(p)} }

// MLTTId constructs intensional propositional equality type Id_A(x, y).
func MLTTId(tyA, x, y MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindId, T1: boxTerm(tyA), T2: boxTerm(x), T3: boxTerm(y)}
}

// MLTTRefl constructs canonical reflexivity proof refl(x).
func MLTTRefl(x MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindRefl, T1: boxTerm(x)}
}

// MLTTJ constructs Martin-Lof path induction J(A, x, (y, p) => motive, baseCase, targetY, eqProof)
// where motive is typed under y : A, p : Id_A(x, y), baseCase : motive[x, refl(x)],
// targetY : A, eqProof : Id_A(x, targetY), and J(A, x, motive, d, x, refl(x)) == d definitionally.
func MLTTJ(tyA, x MLTTTerm, yName, pName string, motive, baseCase, targetY, eqProof MLTTTerm) MLTTTerm {
	return MLTTTerm{
		Kind:  MLTTKindJ,
		Name:  yName,
		Name2: pName,
		T1:    boxTerm(tyA),
		T2:    boxTerm(x),
		T3:    boxTerm(motive),
		T4:    boxTerm(baseCase),
		T5:    boxTerm(targetY),
		T6:    boxTerm(eqProof),
	}
}

// MLTTSum constructs intuitionistic disjoint union / coproduct A + B.
func MLTTSum(a, b MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindSum, T1: boxTerm(a), T2: boxTerm(b)}
}

// MLTTInl constructs left injection inl(a).
func MLTTInl(a MLTTTerm) MLTTTerm { return MLTTTerm{Kind: MLTTKindInl, T1: boxTerm(a)} }

// MLTTInr constructs right injection inr(b).
func MLTTInr(b MLTTTerm) MLTTTerm { return MLTTTerm{Kind: MLTTKindInr, T1: boxTerm(b)} }

// MLTTCase constructs dependent coproduct elimination case(scrut, z => motive, x => leftBranch, y => rightBranch).
func MLTTCase(scrut MLTTTerm, zName string, motive MLTTTerm, xName string, leftBranch MLTTTerm, yName string, rightBranch MLTTTerm) MLTTTerm {
	return MLTTTerm{
		Kind:  MLTTKindCase,
		Name:  zName,
		Name2: xName,
		Name3: yName,
		T1:    boxTerm(scrut),
		T2:    boxTerm(motive),
		T3:    boxTerm(leftBranch),
		T4:    boxTerm(rightBranch),
	}
}

// MLTTEmpty constructs the uninhabited absurd type Bot : U_0.
func MLTTEmpty() MLTTTerm { return MLTTTerm{Kind: MLTTKindEmpty} }

// MLTTAbsurd constructs ex-falso elimination absurd(motiveType, botProof) : motiveType.
func MLTTAbsurd(motiveType, botProof MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindAbsurd, T1: boxTerm(motiveType), T2: boxTerm(botProof)}
}

// MLTTUnit constructs the singleton type Top : U_0.
func MLTTUnit() MLTTTerm { return MLTTTerm{Kind: MLTTKindUnit} }

// MLTTStar constructs the canonical inhabitant star : Top.
func MLTTStar() MLTTTerm { return MLTTTerm{Kind: MLTTKindStar} }

// MLTTNat constructs Peano natural numbers Nat : U_0.
func MLTTNat() MLTTTerm { return MLTTTerm{Kind: MLTTKindNat} }

// MLTTZero constructs 0 : Nat.
func MLTTZero() MLTTTerm { return MLTTTerm{Kind: MLTTKindZero} }

// MLTTSucc constructs succ(n) : Nat.
func MLTTSucc(n MLTTTerm) MLTTTerm { return MLTTTerm{Kind: MLTTKindSucc, T1: boxTerm(n)} }

// MLTTNatLit constructs a Peano numeral succ^k(0).
func MLTTNatLit(k int) MLTTTerm {
	t := MLTTZero()
	for i := 0; i < k; i++ {
		t = MLTTSucc(t)
	}
	return t
}

// MLTTNatRec constructs dependent Peano induction natRec(k => motive, zeroCase, (pred, ih) => succCase, target).
func MLTTNatRec(kName string, motive, zeroCase MLTTTerm, predName, ihName string, succCase, target MLTTTerm) MLTTTerm {
	return MLTTTerm{
		Kind:  MLTTKindNatRec,
		Name:  kName,
		Name2: predName,
		Name3: ihName,
		T1:    boxTerm(motive),
		T2:    boxTerm(zeroCase),
		T3:    boxTerm(succCase),
		T4:    boxTerm(target),
	}
}

// MLTTAnn attaches an explicit type annotation (term : ty).
func MLTTAnn(term, ty MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindAnn, T1: boxTerm(term), T2: boxTerm(ty)}
}

// MLTTLet constructs a typed local definition let x : ty = val in body.
func MLTTLet(x string, ty, val, body MLTTTerm) MLTTTerm {
	return MLTTTerm{Kind: MLTTKindLet, Name: x, T1: boxTerm(ty), T2: boxTerm(val), T3: boxTerm(body)}
}

// --- Nameless de Bruijn Core & NbE Semantic Domain ---

type dbTerm struct {
	kind  MLTTKind
	ix    int // 0-based de Bruijn index (0 = innermost binder)
	level int // Universe level
	name  string
	name2 string
	name3 string
	t1    *dbTerm
	t2    *dbTerm
	t3    *dbTerm
	t4    *dbTerm
	t5    *dbTerm
	t6    *dbTerm
}

func resolveDB(scope []string, t *MLTTTerm) (*dbTerm, error) {
	if t == nil {
		return nil, nil
	}
	switch t.Kind {
	case MLTTKindVar:
		for i := len(scope) - 1; i >= 0; i-- {
			if scope[i] == t.Name && t.Name != "_" && t.Name != "" {
				return &dbTerm{kind: MLTTKindVar, ix: len(scope) - 1 - i, name: t.Name}, nil
			}
		}
		return nil, fmt.Errorf("%w: %q", ErrMLTTUnboundVar, t.Name)
	case MLTTKindUniverse:
		if t.Level < 0 {
			return nil, fmt.Errorf("%w: negative universe level %d", ErrMLTTUniverseParadox, t.Level)
		}
		return &dbTerm{kind: MLTTKindUniverse, level: t.Level}, nil
	case MLTTKindPi, MLTTKindSigma:
		if t.T1 == nil || t.T2 == nil {
			return nil, fmt.Errorf("%w: malformed %s", ErrMLTTTypeMismatch, t.Kind)
		}
		d1, err := resolveDB(scope, t.T1)
		if err != nil {
			return nil, err
		}
		d2, err := resolveDB(append(scope, t.Name), t.T2)
		if err != nil {
			return nil, err
		}
		return &dbTerm{kind: t.Kind, name: t.Name, t1: d1, t2: d2}, nil
	case MLTTKindLam:
		if t.T2 == nil {
			return nil, fmt.Errorf("%w: malformed lambda", ErrMLTTTypeMismatch)
		}
		var d1 *dbTerm
		var err error
		if t.T1 != nil {
			d1, err = resolveDB(scope, t.T1)
			if err != nil {
				return nil, err
			}
		}
		d2, err := resolveDB(append(scope, t.Name), t.T2)
		if err != nil {
			return nil, err
		}
		return &dbTerm{kind: MLTTKindLam, name: t.Name, t1: d1, t2: d2}, nil
	case MLTTKindJ:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil || t.T4 == nil || t.T5 == nil || t.T6 == nil {
			return nil, fmt.Errorf("%w: malformed J eliminator", ErrMLTTTypeMismatch)
		}
		dA, err := resolveDB(scope, t.T1)
		if err != nil {
			return nil, err
		}
		dx, err := resolveDB(scope, t.T2)
		if err != nil {
			return nil, err
		}
		dMotive, err := resolveDB(append(append(scope, t.Name), t.Name2), t.T3)
		if err != nil {
			return nil, err
		}
		dBase, err := resolveDB(scope, t.T4)
		if err != nil {
			return nil, err
		}
		dy, err := resolveDB(scope, t.T5)
		if err != nil {
			return nil, err
		}
		dp, err := resolveDB(scope, t.T6)
		if err != nil {
			return nil, err
		}
		return &dbTerm{
			kind: MLTTKindJ, name: t.Name, name2: t.Name2,
			t1: dA, t2: dx, t3: dMotive, t4: dBase, t5: dy, t6: dp,
		}, nil
	case MLTTKindCase:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil || t.T4 == nil {
			return nil, fmt.Errorf("%w: malformed case eliminator", ErrMLTTTypeMismatch)
		}
		dScrut, err := resolveDB(scope, t.T1)
		if err != nil {
			return nil, err
		}
		dMot, err := resolveDB(append(scope, t.Name), t.T2)
		if err != nil {
			return nil, err
		}
		dL, err := resolveDB(append(scope, t.Name2), t.T3)
		if err != nil {
			return nil, err
		}
		dR, err := resolveDB(append(scope, t.Name3), t.T4)
		if err != nil {
			return nil, err
		}
		return &dbTerm{
			kind: MLTTKindCase, name: t.Name, name2: t.Name2, name3: t.Name3,
			t1: dScrut, t2: dMot, t3: dL, t4: dR,
		}, nil
	case MLTTKindNatRec:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil || t.T4 == nil {
			return nil, fmt.Errorf("%w: malformed nat_rec eliminator", ErrMLTTTypeMismatch)
		}
		dMot, err := resolveDB(append(scope, t.Name), t.T1)
		if err != nil {
			return nil, err
		}
		dZero, err := resolveDB(scope, t.T2)
		if err != nil {
			return nil, err
		}
		dSucc, err := resolveDB(append(append(scope, t.Name2), t.Name3), t.T3)
		if err != nil {
			return nil, err
		}
		dTarget, err := resolveDB(scope, t.T4)
		if err != nil {
			return nil, err
		}
		return &dbTerm{
			kind: MLTTKindNatRec, name: t.Name, name2: t.Name2, name3: t.Name3,
			t1: dMot, t2: dZero, t3: dSucc, t4: dTarget,
		}, nil
	case MLTTKindLet:
		if t.T1 == nil || t.T2 == nil || t.T3 == nil {
			return nil, fmt.Errorf("%w: malformed let binding", ErrMLTTTypeMismatch)
		}
		dTy, err := resolveDB(scope, t.T1)
		if err != nil {
			return nil, err
		}
		dVal, err := resolveDB(scope, t.T2)
		if err != nil {
			return nil, err
		}
		dBody, err := resolveDB(append(scope, t.Name), t.T3)
		if err != nil {
			return nil, err
		}
		return &dbTerm{kind: MLTTKindLet, name: t.Name, t1: dTy, t2: dVal, t3: dBody}, nil
	default:
		d1, err := resolveDB(scope, t.T1)
		if err != nil {
			return nil, err
		}
		d2, err := resolveDB(scope, t.T2)
		if err != nil {
			return nil, err
		}
		d3, err := resolveDB(scope, t.T3)
		if err != nil {
			return nil, err
		}
		return &dbTerm{kind: t.Kind, name: t.Name, level: t.Level, t1: d1, t2: d2, t3: d3}, nil
	}
}

type valKind int

const (
	vkNeutral valKind = iota
	vkUniverse
	vkPi
	vkLam
	vkSigma
	vkPair
	vkId
	vkRefl
	vkSum
	vkInl
	vkInr
	vkEmpty
	vkUnit
	vkStar
	vkNat
	vkZero
	vkSucc
)

type mlttClosure struct {
	env  []*mlttVal
	name string
	body *dbTerm
}

type mlttClosure2 struct {
	env   []*mlttVal
	name1 string
	name2 string
	body  *dbTerm
}

func (c mlttClosure) apply(arg *mlttVal) *mlttVal {
	nextEnv := make([]*mlttVal, len(c.env)+1)
	copy(nextEnv, c.env)
	nextEnv[len(c.env)] = arg
	return evalDB(nextEnv, c.body)
}

func (c mlttClosure2) apply2(a1, a2 *mlttVal) *mlttVal {
	nextEnv := make([]*mlttVal, len(c.env)+2)
	copy(nextEnv, c.env)
	nextEnv[len(c.env)] = a1
	nextEnv[len(c.env)+1] = a2
	return evalDB(nextEnv, c.body)
}

type neutralKind int

const (
	nkVar neutralKind = iota
	nkApp
	nkFst
	nkSnd
	nkJ
	nkCase
	nkAbsurd
	nkNatRec
)

type mlttNeutral struct {
	kind   neutralKind
	lvl    int // de Bruijn level (0 = outermost context entry)
	name   string
	head   *mlttNeutral
	arg1   *mlttVal
	arg2   *mlttVal
	arg3   *mlttVal
	arg4   *mlttVal
	clos1  mlttClosure
	clos2  mlttClosure
	clos2A mlttClosure2
}

type mlttVal struct {
	kind  valKind
	level int
	neut  *mlttNeutral
	v1    *mlttVal
	v2    *mlttVal
	v3    *mlttVal
	clos  mlttClosure
}

func vVar(lvl int, name string) *mlttVal {
	return &mlttVal{kind: vkNeutral, neut: &mlttNeutral{kind: nkVar, lvl: lvl, name: name}}
}

func doApp(fn, arg *mlttVal) *mlttVal {
	if fn.kind == vkLam {
		return fn.clos.apply(arg)
	}
	return &mlttVal{kind: vkNeutral, neut: &mlttNeutral{kind: nkApp, head: fn.neut, arg1: arg}}
}

func doFst(p *mlttVal) *mlttVal {
	if p.kind == vkPair {
		return p.v1
	}
	return &mlttVal{kind: vkNeutral, neut: &mlttNeutral{kind: nkFst, head: p.neut}}
}

func doSnd(p *mlttVal) *mlttVal {
	if p.kind == vkPair {
		return p.v2
	}
	return &mlttVal{kind: vkNeutral, neut: &mlttNeutral{kind: nkSnd, head: p.neut}}
}

func doJ(vA, vx *mlttVal, motive mlttClosure2, vBase, vy, vp *mlttVal) *mlttVal {
	if vp.kind == vkRefl {
		return vBase
	}
	return &mlttVal{
		kind: vkNeutral,
		neut: &mlttNeutral{
			kind:   nkJ,
			head:   vp.neut,
			arg1:   vA,
			arg2:   vx,
			arg3:   vBase,
			arg4:   vy,
			clos2A: motive,
		},
	}
}

func doCase(scrut *mlttVal, motive mlttClosure, leftBr, rightBr mlttClosure) *mlttVal {
	switch scrut.kind {
	case vkInl:
		return leftBr.apply(scrut.v1)
	case vkInr:
		return rightBr.apply(scrut.v1)
	default:
		return &mlttVal{
			kind: vkNeutral,
			neut: &mlttNeutral{
				kind:  nkCase,
				head:  scrut.neut,
				clos1: leftBr,
				clos2: rightBr,
			},
		}
	}
}

func doNatRec(motive mlttClosure, vZero *mlttVal, succStep mlttClosure2, target *mlttVal) *mlttVal {
	switch target.kind {
	case vkZero:
		return vZero
	case vkSucc:
		ih := doNatRec(motive, vZero, succStep, target.v1)
		return succStep.apply2(target.v1, ih)
	default:
		return &mlttVal{
			kind: vkNeutral,
			neut: &mlttNeutral{
				kind:   nkNatRec,
				head:   target.neut,
				arg1:   vZero,
				clos1:  motive,
				clos2A: succStep,
			},
		}
	}
}

func evalDB(env []*mlttVal, t *dbTerm) *mlttVal {
	switch t.kind {
	case MLTTKindVar:
		return env[len(env)-1-t.ix]
	case MLTTKindUniverse:
		return &mlttVal{kind: vkUniverse, level: t.level}
	case MLTTKindPi:
		return &mlttVal{
			kind: vkPi,
			v1:   evalDB(env, t.t1),
			clos: mlttClosure{env: env, name: t.name, body: t.t2},
		}
	case MLTTKindLam:
		return &mlttVal{
			kind: vkLam,
			clos: mlttClosure{env: env, name: t.name, body: t.t2},
		}
	case MLTTKindApp:
		return doApp(evalDB(env, t.t1), evalDB(env, t.t2))
	case MLTTKindSigma:
		return &mlttVal{
			kind: vkSigma,
			v1:   evalDB(env, t.t1),
			clos: mlttClosure{env: env, name: t.name, body: t.t2},
		}
	case MLTTKindPair:
		return &mlttVal{kind: vkPair, v1: evalDB(env, t.t1), v2: evalDB(env, t.t2)}
	case MLTTKindFst:
		return doFst(evalDB(env, t.t1))
	case MLTTKindSnd:
		return doSnd(evalDB(env, t.t1))
	case MLTTKindId:
		return &mlttVal{kind: vkId, v1: evalDB(env, t.t1), v2: evalDB(env, t.t2), v3: evalDB(env, t.t3)}
	case MLTTKindRefl:
		return &mlttVal{kind: vkRefl, v1: evalDB(env, t.t1)}
	case MLTTKindJ:
		vA := evalDB(env, t.t1)
		vx := evalDB(env, t.t2)
		mot := mlttClosure2{env: env, name1: t.name, name2: t.name2, body: t.t3}
		vBase := evalDB(env, t.t4)
		vy := evalDB(env, t.t5)
		vp := evalDB(env, t.t6)
		return doJ(vA, vx, mot, vBase, vy, vp)
	case MLTTKindSum:
		return &mlttVal{kind: vkSum, v1: evalDB(env, t.t1), v2: evalDB(env, t.t2)}
	case MLTTKindInl:
		return &mlttVal{kind: vkInl, v1: evalDB(env, t.t1)}
	case MLTTKindInr:
		return &mlttVal{kind: vkInr, v1: evalDB(env, t.t1)}
	case MLTTKindCase:
		return doCase(
			evalDB(env, t.t1),
			mlttClosure{env: env, name: t.name, body: t.t2},
			mlttClosure{env: env, name: t.name2, body: t.t3},
			mlttClosure{env: env, name: t.name3, body: t.t4},
		)
	case MLTTKindEmpty:
		return &mlttVal{kind: vkEmpty}
	case MLTTKindAbsurd:
		vMot := evalDB(env, t.t1)
		vBot := evalDB(env, t.t2)
		return &mlttVal{kind: vkNeutral, neut: &mlttNeutral{kind: nkAbsurd, head: vBot.neut, arg1: vMot}}
	case MLTTKindUnit:
		return &mlttVal{kind: vkUnit}
	case MLTTKindStar:
		return &mlttVal{kind: vkStar}
	case MLTTKindNat:
		return &mlttVal{kind: vkNat}
	case MLTTKindZero:
		return &mlttVal{kind: vkZero}
	case MLTTKindSucc:
		return &mlttVal{kind: vkSucc, v1: evalDB(env, t.t1)}
	case MLTTKindNatRec:
		return doNatRec(
			mlttClosure{env: env, name: t.name, body: t.t1},
			evalDB(env, t.t2),
			mlttClosure2{env: env, name1: t.name2, name2: t.name3, body: t.t3},
			evalDB(env, t.t4),
		)
	case MLTTKindAnn:
		return evalDB(env, t.t1)
	case MLTTKindLet:
		vVal := evalDB(env, t.t2)
		nextEnv := make([]*mlttVal, len(env)+1)
		copy(nextEnv, env)
		nextEnv[len(env)] = vVal
		return evalDB(nextEnv, t.t3)
	default:
		return &mlttVal{kind: vkUnit}
	}
}

// convVal checks beta-eta definitional equality at binder depth lvl.
func convVal(lvl int, a, b *mlttVal) bool {
	if a.kind == vkUnit && b.kind == vkUnit {
		return true
	}
	if a.kind == vkStar || b.kind == vkStar {
		// Eta law for Unit (Top): any two inhabitants checked at Unit are definitionally equal,
		// and star == star. Here we handle canonical star equality; neutral unit eta is handled when needed.
		if a.kind == vkStar && b.kind == vkStar {
			return true
		}
	}
	// Eta-expansion for functions: \x. f(x) == f
	if a.kind == vkLam || b.kind == vkLam {
		fresh := vVar(lvl, "eta")
		return convVal(lvl+1, doApp(a, fresh), doApp(b, fresh))
	}
	// Surjective pairing eta-expansion for Sigma pairs: <fst(p), snd(p)> == p
	if a.kind == vkPair || b.kind == vkPair {
		return convVal(lvl, doFst(a), doFst(b)) && convVal(lvl, doSnd(a), doSnd(b))
	}
	if a.kind != b.kind {
		return false
	}
	switch a.kind {
	case vkUniverse:
		return a.level == b.level
	case vkPi, vkSigma:
		if !convVal(lvl, a.v1, b.v1) {
			return false
		}
		fresh := vVar(lvl, a.clos.name)
		return convVal(lvl+1, a.clos.apply(fresh), b.clos.apply(fresh))
	case vkId:
		return convVal(lvl, a.v1, b.v1) && convVal(lvl, a.v2, b.v2) && convVal(lvl, a.v3, b.v3)
	case vkRefl, vkInl, vkInr, vkSucc:
		return convVal(lvl, a.v1, b.v1)
	case vkSum:
		return convVal(lvl, a.v1, b.v1) && convVal(lvl, a.v2, b.v2)
	case vkEmpty, vkNat, vkZero:
		return true
	case vkNeutral:
		return convNeutral(lvl, a.neut, b.neut)
	default:
		return false
	}
}

func convNeutral(lvl int, a, b *mlttNeutral) bool {
	if a == nil || b == nil || a.kind != b.kind {
		return false
	}
	switch a.kind {
	case nkVar:
		return a.lvl == b.lvl
	case nkApp:
		return convNeutral(lvl, a.head, b.head) && convVal(lvl, a.arg1, b.arg1)
	case nkFst, nkSnd:
		return convNeutral(lvl, a.head, b.head)
	case nkAbsurd:
		return convNeutral(lvl, a.head, b.head) && convVal(lvl, a.arg1, b.arg1)
	case nkJ:
		if !convNeutral(lvl, a.head, b.head) ||
			!convVal(lvl, a.arg1, b.arg1) ||
			!convVal(lvl, a.arg2, b.arg2) ||
			!convVal(lvl, a.arg3, b.arg3) ||
			!convVal(lvl, a.arg4, b.arg4) {
			return false
		}
		vy := vVar(lvl, "y")
		vp := vVar(lvl+1, "p")
		return convVal(lvl+2, a.clos2A.apply2(vy, vp), b.clos2A.apply2(vy, vp))
	case nkCase:
		if !convNeutral(lvl, a.head, b.head) {
			return false
		}
		vx := vVar(lvl, "x")
		return convVal(lvl+1, a.clos1.apply(vx), b.clos1.apply(vx)) &&
			convVal(lvl+1, a.clos2.apply(vx), b.clos2.apply(vx))
	case nkNatRec:
		if !convNeutral(lvl, a.head, b.head) || !convVal(lvl, a.arg1, b.arg1) {
			return false
		}
		vk := vVar(lvl, "k")
		vp := vVar(lvl, "pred")
		vih := vVar(lvl+1, "ih")
		return convVal(lvl+1, a.clos1.apply(vk), b.clos1.apply(vk)) &&
			convVal(lvl+2, a.clos2A.apply2(vp, vih), b.clos2A.apply2(vp, vih))
	default:
		return false
	}
}

// isSubType Val implements predicative cumulative subtyping:
//   U_i <= U_j for i <= j, lifted covariantly through Pi/Sigma/Sum codomains when domains match.
func isSubTypeVal(lvl int, sub, sup *mlttVal) bool {
	if convVal(lvl, sub, sup) {
		return true
	}
	if sub.kind == vkUniverse && sup.kind == vkUniverse {
		return sub.level <= sup.level
	}
	if sub.kind == vkPi && sup.kind == vkPi && convVal(lvl, sub.v1, sup.v1) {
		fresh := vVar(lvl, sub.clos.name)
		return isSubTypeVal(lvl+1, sub.clos.apply(fresh), sup.clos.apply(fresh))
	}
	if sub.kind == vkSigma && sup.kind == vkSigma && convVal(lvl, sub.v1, sup.v1) {
		fresh := vVar(lvl, sub.clos.name)
		return isSubTypeVal(lvl+1, sub.clos.apply(fresh), sup.clos.apply(fresh))
	}
	return false
}

// Quote back NbE semantic values to readable normal forms.
func quoteVal(lvl int, names []string, v *mlttVal) string {
	switch v.kind {
	case vkUniverse:
		return fmt.Sprintf("U%d", v.level)
	case vkPi:
		nm := freshPrintName(v.clos.name, lvl)
		domS := quoteVal(lvl, names, v.v1)
		codS := quoteVal(lvl+1, append(names, nm), v.clos.apply(vVar(lvl, nm)))
		if v.clos.name == "_" || v.clos.name == "" {
			return fmt.Sprintf("(%s -> %s)", domS, codS)
		}
		return fmt.Sprintf("Pi(%s:%s). %s", nm, domS, codS)
	case vkLam:
		nm := freshPrintName(v.clos.name, lvl)
		bodyS := quoteVal(lvl+1, append(names, nm), v.clos.apply(vVar(lvl, nm)))
		return fmt.Sprintf("\\%s. %s", nm, bodyS)
	case vkSigma:
		nm := freshPrintName(v.clos.name, lvl)
		domS := quoteVal(lvl, names, v.v1)
		codS := quoteVal(lvl+1, append(names, nm), v.clos.apply(vVar(lvl, nm)))
		return fmt.Sprintf("Sigma(%s:%s). %s", nm, domS, codS)
	case vkPair:
		return fmt.Sprintf("<%s, %s>", quoteVal(lvl, names, v.v1), quoteVal(lvl, names, v.v2))
	case vkId:
		return fmt.Sprintf("Id(%s, %s, %s)", quoteVal(lvl, names, v.v1), quoteVal(lvl, names, v.v2), quoteVal(lvl, names, v.v3))
	case vkRefl:
		return fmt.Sprintf("refl(%s)", quoteVal(lvl, names, v.v1))
	case vkSum:
		return fmt.Sprintf("(%s + %s)", quoteVal(lvl, names, v.v1), quoteVal(lvl, names, v.v2))
	case vkInl:
		return fmt.Sprintf("inl(%s)", quoteVal(lvl, names, v.v1))
	case vkInr:
		return fmt.Sprintf("inr(%s)", quoteVal(lvl, names, v.v1))
	case vkEmpty:
		return "Bot"
	case vkUnit:
		return "Top"
	case vkStar:
		return "star"
	case vkNat:
		return "Nat"
	case vkZero:
		return "0"
	case vkSucc:
		if k, ok := countPeanoVal(v); ok {
			return fmt.Sprintf("%d", k)
		}
		return fmt.Sprintf("succ(%s)", quoteVal(lvl, names, v.v1))
	case vkNeutral:
		return quoteNeutral(lvl, names, v.neut)
	default:
		return "?"
	}
}

func countPeanoVal(v *mlttVal) (int, bool) {
	k := 0
	cur := v
	for cur != nil && cur.kind == vkSucc {
		k++
		cur = cur.v1
	}
	if cur != nil && cur.kind == vkZero {
		return k, true
	}
	return 0, false
}

func freshPrintName(base string, lvl int) string {
	if base == "" || base == "_" {
		return fmt.Sprintf("x%d", lvl)
	}
	return fmt.Sprintf("%s_%d", base, lvl)
}

func quoteNeutral(lvl int, names []string, n *mlttNeutral) string {
	if n == nil {
		return "<nil>"
	}
	switch n.kind {
	case nkVar:
		if n.lvl >= 0 && n.lvl < len(names) {
			return names[n.lvl]
		}
		if n.name != "" {
			return n.name
		}
		return fmt.Sprintf("v%d", n.lvl)
	case nkApp:
		return fmt.Sprintf("(%s %s)", quoteNeutral(lvl, names, n.head), quoteVal(lvl, names, n.arg1))
	case nkFst:
		return fmt.Sprintf("fst(%s)", quoteNeutral(lvl, names, n.head))
	case nkSnd:
		return fmt.Sprintf("snd(%s)", quoteNeutral(lvl, names, n.head))
	case nkJ:
		return fmt.Sprintf("J(..., %s)", quoteNeutral(lvl, names, n.head))
	case nkCase:
		return fmt.Sprintf("case(%s)", quoteNeutral(lvl, names, n.head))
	case nkAbsurd:
		return fmt.Sprintf("absurd(%s)", quoteNeutral(lvl, names, n.head))
	case nkNatRec:
		return fmt.Sprintf("natRec(..., %s)", quoteNeutral(lvl, names, n.head))
	default:
		return "neutral"
	}
}

// --- Bidirectional Typing Context & Kernel (Infer / Check) ---

type mlttCtx struct {
	names []string
	types []*mlttVal
	env   []*mlttVal
}

func (c mlttCtx) depth() int { return len(c.env) }

func (c mlttCtx) extend(name string, ty *mlttVal) (mlttCtx, *mlttVal) {
	lvl := len(c.env)
	v := vVar(lvl, name)
	return mlttCtx{
		names: append(append([]string(nil), c.names...), name),
		types: append(append([]*mlttVal(nil), c.types...), ty),
		env:   append(append([]*mlttVal(nil), c.env...), v),
	}, v
}

func (c mlttCtx) extendDef(name string, ty, val *mlttVal) mlttCtx {
	return mlttCtx{
		names: append(append([]string(nil), c.names...), name),
		types: append(append([]*mlttVal(nil), c.types...), ty),
		env:   append(append([]*mlttVal(nil), c.env...), val),
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func inferUniverseDB(ctx mlttCtx, t *dbTerm) (int, error) {
	ty, err := inferDB(ctx, t)
	if err != nil {
		return 0, err
	}
	if ty.kind != vkUniverse {
		return 0, fmt.Errorf("%w: expected universe type, got %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, ty))
	}
	return ty.level, nil
}

func inferDB(ctx mlttCtx, t *dbTerm) (*mlttVal, error) {
	switch t.kind {
	case MLTTKindVar:
		idx := len(ctx.types) - 1 - t.ix
		return ctx.types[idx], nil
	case MLTTKindUniverse:
		if t.level < 0 {
			return nil, ErrMLTTUniverseParadox
		}
		// Predicative cumulative hierarchy: U_i : U_{i+1} (strictly > i, blocking Girard's paradox!).
		return &mlttVal{kind: vkUniverse, level: t.level + 1}, nil
	case MLTTKindPi, MLTTKindSigma:
		lDom, err := inferUniverseDB(ctx, t.t1)
		if err != nil {
			return nil, err
		}
		vDom := evalDB(ctx.env, t.t1)
		ctx2, _ := ctx.extend(t.name, vDom)
		lCod, err := inferUniverseDB(ctx2, t.t2)
		if err != nil {
			return nil, err
		}
		return &mlttVal{kind: vkUniverse, level: maxInt(lDom, lCod)}, nil
	case MLTTKindLam:
		if t.t1 == nil {
			return nil, fmt.Errorf("%w: unannotated lambda \\%s", ErrMLTTCannotInfer, t.name)
		}
		if _, err := inferUniverseDB(ctx, t.t1); err != nil {
			return nil, err
		}
		vDom := evalDB(ctx.env, t.t1)
		ctx2, _ := ctx.extend(t.name, vDom)
		vCod, err := inferDB(ctx2, t.t2)
		if err != nil {
			return nil, err
		}
		// Quote codomain back or represent Pi via semantic closure:
		// To build a semantic closure for vCod without re-quoting AST, note vCod was inferred in ctx2!
		// Even cleaner: only infer annotated lambdas whose body can be re-inferred or store closure via quote.
		// Actually, let's check: in MLTT, Pi requires a closure `mlttClosure` over a dbTerm, OR mlttClosure can hold an optional callback!
		return &mlttVal{
			kind: vkPi,
			v1:   vDom,
			clos: makeSemanticClosure(ctx, t.name, vDom, t.t2, vCod),
		}, nil
	case MLTTKindApp:
		fnTy, err := inferDB(ctx, t.t1)
		if err != nil {
			return nil, err
		}
		if fnTy.kind != vkPi {
			return nil, fmt.Errorf("%w: expected Pi type in application, got %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, fnTy))
		}
		if err := checkDB(ctx, t.t2, fnTy.v1); err != nil {
			return nil, err
		}
		vArg := evalDB(ctx.env, t.t2)
		return fnTy.clos.apply(vArg), nil
	case MLTTKindFst:
		pTy, err := inferDB(ctx, t.t1)
		if err != nil {
			return nil, err
		}
		if pTy.kind != vkSigma {
			return nil, fmt.Errorf("%w: expected Sigma type in fst, got %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, pTy))
		}
		return pTy.v1, nil
	case MLTTKindSnd:
		pTy, err := inferDB(ctx, t.t1)
		if err != nil {
			return nil, err
		}
		if pTy.kind != vkSigma {
			return nil, fmt.Errorf("%w: expected Sigma type in snd, got %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, pTy))
		}
		vp := evalDB(ctx.env, t.t1)
		return pTy.clos.apply(doFst(vp)), nil
	case MLTTKindId:
		lA, err := inferUniverseDB(ctx, t.t1)
		if err != nil {
			return nil, err
		}
		vA := evalDB(ctx.env, t.t1)
		if err := checkDB(ctx, t.t2, vA); err != nil {
			return nil, err
		}
		if err := checkDB(ctx, t.t3, vA); err != nil {
			return nil, err
		}
		return &mlttVal{kind: vkUniverse, level: lA}, nil
	case MLTTKindJ:
		if _, err := inferUniverseDB(ctx, t.t1); err != nil {
			return nil, err
		}
		vA := evalDB(ctx.env, t.t1)
		if err := checkDB(ctx, t.t2, vA); err != nil {
			return nil, err
		}
		vx := evalDB(ctx.env, t.t2)
		ctxY, vyVar := ctx.extend(t.name, vA)
		ctxYP, _ := ctxY.extend(t.name2, &mlttVal{kind: vkId, v1: vA, v2: vx, v3: vyVar})
		if _, err := inferUniverseDB(ctxYP, t.t3); err != nil {
			return nil, err
		}
		motClos := mlttClosure2{env: ctx.env, name1: t.name, name2: t.name2, body: t.t3}
		expectedBaseTy := motClos.apply2(vx, &mlttVal{kind: vkRefl, v1: vx})
		if err := checkDB(ctx, t.t4, expectedBaseTy); err != nil {
			return nil, err
		}
		if err := checkDB(ctx, t.t5, vA); err != nil {
			return nil, err
		}
		vy := evalDB(ctx.env, t.t5)
		if err := checkDB(ctx, t.t6, &mlttVal{kind: vkId, v1: vA, v2: vx, v3: vy}); err != nil {
			return nil, err
		}
		vp := evalDB(ctx.env, t.t6)
		return motClos.apply2(vy, vp), nil
	case MLTTKindSum:
		lA, err := inferUniverseDB(ctx, t.t1)
		if err != nil {
			return nil, err
		}
		lB, err := inferUniverseDB(ctx, t.t2)
		if err != nil {
			return nil, err
		}
		return &mlttVal{kind: vkUniverse, level: maxInt(lA, lB)}, nil
	case MLTTKindCase:
		scrutTy, err := inferDB(ctx, t.t1)
		if err != nil {
			return nil, err
		}
		if scrutTy.kind != vkSum {
			return nil, fmt.Errorf("%w: expected Sum (A + B) in case, got %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, scrutTy))
		}
		ctxMot, _ := ctx.extend(t.name, scrutTy)
		if _, err := inferUniverseDB(ctxMot, t.t2); err != nil {
			return nil, err
		}
		motClos := mlttClosure{env: ctx.env, name: t.name, body: t.t2}
		ctxL, vx := ctx.extend(t.name2, scrutTy.v1)
		if err := checkDB(ctxL, t.t3, motClos.apply(&mlttVal{kind: vkInl, v1: vx})); err != nil {
			return nil, err
		}
		ctxR, vy := ctx.extend(t.name3, scrutTy.v2)
		if err := checkDB(ctxR, t.t4, motClos.apply(&mlttVal{kind: vkInr, v1: vy})); err != nil {
			return nil, err
		}
		return motClos.apply(evalDB(ctx.env, t.t1)), nil
	case MLTTKindEmpty, MLTTKindUnit, MLTTKindNat:
		return &mlttVal{kind: vkUniverse, level: 0}, nil
	case MLTTKindAbsurd:
		if _, err := inferUniverseDB(ctx, t.t1); err != nil {
			return nil, err
		}
		if err := checkDB(ctx, t.t2, &mlttVal{kind: vkEmpty}); err != nil {
			return nil, err
		}
		return evalDB(ctx.env, t.t1), nil
	case MLTTKindStar:
		return &mlttVal{kind: vkUnit}, nil
	case MLTTKindZero:
		return &mlttVal{kind: vkNat}, nil
	case MLTTKindSucc:
		if err := checkDB(ctx, t.t1, &mlttVal{kind: vkNat}); err != nil {
			return nil, err
		}
		return &mlttVal{kind: vkNat}, nil
	case MLTTKindNatRec:
		ctxMot, _ := ctx.extend(t.name, &mlttVal{kind: vkNat})
		if _, err := inferUniverseDB(ctxMot, t.t1); err != nil {
			return nil, err
		}
		motClos := mlttClosure{env: ctx.env, name: t.name, body: t.t1}
		if err := checkDB(ctx, t.t2, motClos.apply(&mlttVal{kind: vkZero})); err != nil {
			return nil, err
		}
		ctxPred, vPred := ctx.extend(t.name2, &mlttVal{kind: vkNat})
		ctxIH, _ := ctxPred.extend(t.name3, motClos.apply(vPred))
		if err := checkDB(ctxIH, t.t3, motClos.apply(&mlttVal{kind: vkSucc, v1: vPred})); err != nil {
			return nil, err
		}
		if err := checkDB(ctx, t.t4, &mlttVal{kind: vkNat}); err != nil {
			return nil, err
		}
		return motClos.apply(evalDB(ctx.env, t.t4)), nil
	case MLTTKindAnn:
		if _, err := inferUniverseDB(ctx, t.t2); err != nil {
			return nil, err
		}
		vTy := evalDB(ctx.env, t.t2)
		if err := checkDB(ctx, t.t1, vTy); err != nil {
			return nil, err
		}
		return vTy, nil
	case MLTTKindLet:
		if _, err := inferUniverseDB(ctx, t.t1); err != nil {
			return nil, err
		}
		vTy := evalDB(ctx.env, t.t1)
		if err := checkDB(ctx, t.t2, vTy); err != nil {
			return nil, err
		}
		vVal := evalDB(ctx.env, t.t2)
		ctxNext := ctx.extendDef(t.name, vTy, vVal)
		return inferDB(ctxNext, t.t3)
	case MLTTKindPair, MLTTKindRefl, MLTTKindInl, MLTTKindInr:
		return nil, fmt.Errorf("%w: %s requires Check against Sigma/Id/Sum type or MLTTAnn", ErrMLTTCannotInfer, t.kind)
	default:
		return nil, fmt.Errorf("%w: unsupported term kind %s", ErrMLTTCannotInfer, t.kind)
	}
}

// makeSemanticClosure enables annotated lambdas \(x:A). body to synthesize a dependent Pi codomain
// by quoting the inferred semantic codomain value back to a de Bruijn term.
func makeSemanticClosure(ctx mlttCtx, name string, dom *mlttVal, body *dbTerm, _ *mlttVal) mlttClosure {
	// Re-inferring body's type under any argument `arg` is achieved cleanly by storing a small callback on mlttClosure
	// or quoting `_` back into a dbTerm! Let's quote the inferred codomain value at depth ctx.depth()+1 into a dbTerm!
	ctx2, _ := ctx.extend(name, dom)
	codVal, _ := inferDB(ctx2, body)
	codDB := reifyValToDB(ctx2.depth(), codVal)
	return mlttClosure{env: ctx.env, name: name, body: codDB}
}

func reifyValToDB(lvl int, v *mlttVal) *dbTerm {
	switch v.kind {
	case vkUniverse:
		return &dbTerm{kind: MLTTKindUniverse, level: v.level}
	case vkPi:
		fresh := vVar(lvl, v.clos.name)
		return &dbTerm{
			kind: MLTTKindPi,
			name: v.clos.name,
			t1:   reifyValToDB(lvl, v.v1),
			t2:   reifyValToDB(lvl+1, v.clos.apply(fresh)),
		}
	case vkLam:
		fresh := vVar(lvl, v.clos.name)
		return &dbTerm{
			kind: MLTTKindLam,
			name: v.clos.name,
			t2:   reifyValToDB(lvl+1, v.clos.apply(fresh)),
		}
	case vkSigma:
		fresh := vVar(lvl, v.clos.name)
		return &dbTerm{
			kind: MLTTKindSigma,
			name: v.clos.name,
			t1:   reifyValToDB(lvl, v.v1),
			t2:   reifyValToDB(lvl+1, v.clos.apply(fresh)),
		}
	case vkPair:
		return &dbTerm{kind: MLTTKindPair, t1: reifyValToDB(lvl, v.v1), t2: reifyValToDB(lvl, v.v2)}
	case vkId:
		return &dbTerm{kind: MLTTKindId, t1: reifyValToDB(lvl, v.v1), t2: reifyValToDB(lvl, v.v2), t3: reifyValToDB(lvl, v.v3)}
	case vkRefl:
		return &dbTerm{kind: MLTTKindRefl, t1: reifyValToDB(lvl, v.v1)}
	case vkSum:
		return &dbTerm{kind: MLTTKindSum, t1: reifyValToDB(lvl, v.v1), t2: reifyValToDB(lvl, v.v2)}
	case vkInl:
		return &dbTerm{kind: MLTTKindInl, t1: reifyValToDB(lvl, v.v1)}
	case vkInr:
		return &dbTerm{kind: MLTTKindInr, t1: reifyValToDB(lvl, v.v1)}
	case vkEmpty:
		return &dbTerm{kind: MLTTKindEmpty}
	case vkUnit:
		return &dbTerm{kind: MLTTKindUnit}
	case vkStar:
		return &dbTerm{kind: MLTTKindStar}
	case vkNat:
		return &dbTerm{kind: MLTTKindNat}
	case vkZero:
		return &dbTerm{kind: MLTTKindZero}
	case vkSucc:
		return &dbTerm{kind: MLTTKindSucc, t1: reifyValToDB(lvl, v.v1)}
	case vkNeutral:
		return reifyNeutralToDB(lvl, v.neut)
	default:
		return &dbTerm{kind: MLTTKindUnit}
	}
}

func reifyNeutralToDB(lvl int, n *mlttNeutral) *dbTerm {
	switch n.kind {
	case nkVar:
		return &dbTerm{kind: MLTTKindVar, ix: lvl - 1 - n.lvl, name: n.name}
	case nkApp:
		return &dbTerm{kind: MLTTKindApp, t1: reifyNeutralToDB(lvl, n.head), t2: reifyValToDB(lvl, n.arg1)}
	case nkFst:
		return &dbTerm{kind: MLTTKindFst, t1: reifyNeutralToDB(lvl, n.head)}
	case nkSnd:
		return &dbTerm{kind: MLTTKindSnd, t1: reifyNeutralToDB(lvl, n.head)}
	case nkAbsurd:
		return &dbTerm{kind: MLTTKindAbsurd, t1: reifyValToDB(lvl, n.arg1), t2: reifyNeutralToDB(lvl, n.head)}
	case nkJ:
		vy := vVar(lvl, n.clos2A.name1)
		vp := vVar(lvl+1, n.clos2A.name2)
		return &dbTerm{
			kind:  MLTTKindJ,
			name:  n.clos2A.name1,
			name2: n.clos2A.name2,
			t1:    reifyValToDB(lvl, n.arg1),
			t2:    reifyValToDB(lvl, n.arg2),
			t3:    reifyValToDB(lvl+2, n.clos2A.apply2(vy, vp)),
			t4:    reifyValToDB(lvl, n.arg3),
			t5:    reifyValToDB(lvl, n.arg4),
			t6:    reifyNeutralToDB(lvl, n.head),
		}
	case nkCase:
		vx := vVar(lvl, n.clos1.name)
		vy := vVar(lvl, n.clos2.name)
		return &dbTerm{
			kind:  MLTTKindCase,
			name2: n.clos1.name,
			name3: n.clos2.name,
			t1:    reifyNeutralToDB(lvl, n.head),
			t3:    reifyValToDB(lvl+1, n.clos1.apply(vx)),
			t4:    reifyValToDB(lvl+1, n.clos2.apply(vy)),
		}
	case nkNatRec:
		vk := vVar(lvl, n.clos1.name)
		vp := vVar(lvl, n.clos2A.name1)
		vih := vVar(lvl+1, n.clos2A.name2)
		return &dbTerm{
			kind:  MLTTKindNatRec,
			name:  n.clos1.name,
			name2: n.clos2A.name1,
			name3: n.clos2A.name2,
			t1:    reifyValToDB(lvl+1, n.clos1.apply(vk)),
			t2:    reifyValToDB(lvl, n.arg1),
			t3:    reifyValToDB(lvl+2, n.clos2A.apply2(vp, vih)),
			t4:    reifyNeutralToDB(lvl, n.head),
		}
	default:
		return &dbTerm{kind: MLTTKindUnit}
	}
}

func checkDB(ctx mlttCtx, t *dbTerm, expected *mlttVal) error {
	switch t.kind {
	case MLTTKindLam:
		if expected.kind != vkPi {
			return fmt.Errorf("%w: lambda checked against non-Pi type %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, expected))
		}
		if t.t1 != nil {
			if _, err := inferUniverseDB(ctx, t.t1); err != nil {
				return err
			}
			vAnn := evalDB(ctx.env, t.t1)
			if !convVal(ctx.depth(), vAnn, expected.v1) {
				return fmt.Errorf("%w: lambda domain annotation %s != expected %s",
					ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, vAnn), quoteVal(ctx.depth(), ctx.names, expected.v1))
			}
		}
		ctx2, vArg := ctx.extend(t.name, expected.v1)
		return checkDB(ctx2, t.t2, expected.clos.apply(vArg))
	case MLTTKindPair:
		if expected.kind != vkSigma {
			return fmt.Errorf("%w: pair checked against non-Sigma type %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, expected))
		}
		if err := checkDB(ctx, t.t1, expected.v1); err != nil {
			return err
		}
		vFst := evalDB(ctx.env, t.t1)
		return checkDB(ctx, t.t2, expected.clos.apply(vFst))
	case MLTTKindRefl:
		if expected.kind != vkId {
			return fmt.Errorf("%w: refl checked against non-Id type %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, expected))
		}
		if err := checkDB(ctx, t.t1, expected.v1); err != nil {
			return err
		}
		vTerm := evalDB(ctx.env, t.t1)
		if !convVal(ctx.depth(), vTerm, expected.v2) || !convVal(ctx.depth(), expected.v2, expected.v3) {
			return fmt.Errorf("%w: refl(%s) cannot inhabit Id(%s, %s, %s) because endpoints are not definitionally equal",
				ErrMLTTTypeMismatch,
				quoteVal(ctx.depth(), ctx.names, vTerm),
				quoteVal(ctx.depth(), ctx.names, expected.v1),
				quoteVal(ctx.depth(), ctx.names, expected.v2),
				quoteVal(ctx.depth(), ctx.names, expected.v3),
			)
		}
		return nil
	case MLTTKindInl:
		if expected.kind != vkSum {
			return fmt.Errorf("%w: inl checked against non-Sum type %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, expected))
		}
		return checkDB(ctx, t.t1, expected.v1)
	case MLTTKindInr:
		if expected.kind != vkSum {
			return fmt.Errorf("%w: inr checked against non-Sum type %s", ErrMLTTTypeMismatch, quoteVal(ctx.depth(), ctx.names, expected))
		}
		return checkDB(ctx, t.t1, expected.v2)
	case MLTTKindLet:
		if _, err := inferUniverseDB(ctx, t.t1); err != nil {
			return err
		}
		vTy := evalDB(ctx.env, t.t1)
		if err := checkDB(ctx, t.t2, vTy); err != nil {
			return err
		}
		vVal := evalDB(ctx.env, t.t2)
		ctxNext := ctx.extendDef(t.name, vTy, vVal)
		return checkDB(ctxNext, t.t3, expected)
	default:
		inferred, err := inferDB(ctx, t)
		if err != nil {
			return err
		}
		// Specialize universe-self-typing error when someone attempts Check(U_i, U_j) with i >= j!
		if inferred.kind == vkUniverse && expected.kind == vkUniverse && inferred.level > expected.level {
			return fmt.Errorf("%w: inferred %s cannot fit inside %s",
				ErrMLTTUniverseParadox, quoteVal(ctx.depth(), ctx.names, inferred), quoteVal(ctx.depth(), ctx.names, expected))
		}
		if !isSubTypeVal(ctx.depth(), inferred, expected) {
			return fmt.Errorf("%w: inferred type %s is not definitionally convertible to expected %s",
				ErrMLTTTypeMismatch,
				quoteVal(ctx.depth(), ctx.names, inferred),
				quoteVal(ctx.depth(), ctx.names, expected),
			)
		}
		return nil
	}
}

// --- Public MLTT Kernel API ---

// MLTTJudgment summarizes a verified Curry-Howard typing & normalization judgment `|- term : goalType`.
type MLTTJudgment struct {
	Valid            bool   `json:"valid"`
	NormalizedTerm   string `json:"normalized_term"`
	NormalizedType   string `json:"normalized_type"`
	UniverseLevel    int    `json:"universe_level"`
	BetaEtaCanonical bool   `json:"beta_eta_canonical"`
}

// CheckMLTTTheorem verifies in the empty context that goalType is a well-formed type in some predicative
// universe U_l and that proofTerm constructively inhabits goalType (`|- proofTerm : goalType`), returning
// NbE beta-eta normal forms of both proofTerm and goalType.
func CheckMLTTTheorem(proofTerm, goalType MLTTTerm) (MLTTJudgment, error) {
	dbGoal, err := resolveDB(nil, &goalType)
	if err != nil {
		return MLTTJudgment{}, err
	}
	dbProof, err := resolveDB(nil, &proofTerm)
	if err != nil {
		return MLTTJudgment{}, err
	}
	var emptyCtx mlttCtx
	uLevel, err := inferUniverseDB(emptyCtx, dbGoal)
	if err != nil {
		return MLTTJudgment{}, err
	}
	vGoal := evalDB(nil, dbGoal)
	if err := checkDB(emptyCtx, dbProof, vGoal); err != nil {
		return MLTTJudgment{}, err
	}
	vProof := evalDB(nil, dbProof)
	return MLTTJudgment{
		Valid:            true,
		NormalizedTerm:   quoteVal(0, nil, vProof),
		NormalizedType:   quoteVal(0, nil, vGoal),
		UniverseLevel:    uLevel,
		BetaEtaCanonical: vProof.kind != vkNeutral,
	}, nil
}

// InferMLTTType synthesizes the type of term in the empty context and returns its NbE normal form.
func InferMLTTType(term MLTTTerm) (MLTTJudgment, error) {
	dbT, err := resolveDB(nil, &term)
	if err != nil {
		return MLTTJudgment{}, err
	}
	var emptyCtx mlttCtx
	vTy, err := inferDB(emptyCtx, dbT)
	if err != nil {
		return MLTTJudgment{}, err
	}
	vTerm := evalDB(nil, dbT)
	uLevel := 0
	if vTy.kind == vkUniverse {
		uLevel = vTy.level
	}
	return MLTTJudgment{
		Valid:            true,
		NormalizedTerm:   quoteVal(0, nil, vTerm),
		NormalizedType:   quoteVal(0, nil, vTy),
		UniverseLevel:    uLevel,
		BetaEtaCanonical: vTerm.kind != vkNeutral,
	}, nil
}

// CheckMLTTDefinitionalEquality checks whether t1 and t2 both check against ty and normalize to
// beta-eta identical NbE semantic values.
func CheckMLTTDefinitionalEquality(t1, t2, ty MLTTTerm) (bool, error) {
	dbTy, err := resolveDB(nil, &ty)
	if err != nil {
		return false, err
	}
	db1, err := resolveDB(nil, &t1)
	if err != nil {
		return false, err
	}
	db2, err := resolveDB(nil, &t2)
	if err != nil {
		return false, err
	}
	var emptyCtx mlttCtx
	if _, err := inferUniverseDB(emptyCtx, dbTy); err != nil {
		return false, err
	}
	vTy := evalDB(nil, dbTy)
	if err := checkDB(emptyCtx, db1, vTy); err != nil {
		return false, err
	}
	if err := checkDB(emptyCtx, db2, vTy); err != nil {
		return false, err
	}
	return convVal(0, evalDB(nil, db1), evalDB(nil, db2)), nil
}

// MLTTConstructiveBenchmarkReport summarizes comprehensive verification of RawGo's MLTT dependent proof kernel.
type MLTTConstructiveBenchmarkReport struct {
	GirardUniverseSelfTypeBlocked     bool   `json:"girard_universe_self_type_blocked"`
	CumulativeUniverseCheckVerified   bool   `json:"cumulative_universe_check_verified"`
	ZeroPlusNDefinitionalReflVerified bool   `json:"zero_plus_n_definitional_refl_verified"`
	NPlusZeroReflRejectedAsExpected   bool   `json:"n_plus_zero_refl_rejected_as_expected"`
	NPlusZeroInductiveProofVerified   bool   `json:"n_plus_zero_inductive_proof_verified"`
	IdentitySymmetryTransitivityJ     bool   `json:"identity_symmetry_transitivity_j"`
	ConstructiveAxiomOfChoiceVerified bool   `json:"constructive_axiom_of_choice_verified"`
	ExtractedSigmaWitnessNormalized   string `json:"extracted_sigma_witness_normalized"`
}

// BuildPeanoAddTerm returns `add : Nat -> Nat -> Nat` defined by recursion on its first argument:
//   add(0, m) := m
//   add(succ(pred), m) := succ(ih)
// Consequently `add(0, n)` reduces definitionally to `n`, whereas `add(n, 0)` is neutral on variable `n`
// and requires inductive proof `natRec` + congruence (`ap`) to inhabit `Id(Nat, add(n, 0), n)`.
func BuildPeanoAddTerm() MLTTTerm {
	return MLTTLamAnn("n", MLTTNat(),
		MLTTLamAnn("m", MLTTNat(),
			MLTTNatRec(
				"_", MLTTNat(),
				MLTTVar("m"),
				"pred", "ih", MLTTSucc(MLTTVar("ih")),
				MLTTVar("n"),
			),
		),
	)
}

// VerifyMLTTConstructiveBenchmark executes canonical constructive dependent-type proofs and negative checks:
//  1. Blocks Girard's U_0 : U_0 while accepting cumulative U_0 : U_1 and Nat : U_1;
//  2. Separates definitional equality `Pi(n:Nat). Id(Nat, 0+n, n)` (provable by `refl(n)`) from
//     propositional equality `Pi(n:Nat). Id(Nat, n+0, n)` (`refl(n)` rejected; proven via `natRec` + `J`);
//  3. Proves symmetry & transitivity of intensional `Id_A(x, y)` via Martin-Lof path induction `J`;
//  4. Proves the Constructive Type-Theoretic Axiom of Choice:
//       (Pi(x:A). Sigma(y:B(x)). R(x,y)) -> Sigma(f : Pi(x:A). B(x)). Pi(x:A). R(x, f(x))
//     and extracts a concrete verified Sigma witness `<3, refl(5)>` for `Sigma(k:Nat). Id(Nat, k+2, 5)`.
func VerifyMLTTConstructiveBenchmark() (MLTTConstructiveBenchmarkReport, error) {
	var rep MLTTConstructiveBenchmarkReport

	// 1. Predicative universes: Check(U_0, U_0) MUST fail with ErrMLTTUniverseParadox, while Check(Nat, U_1) succeeds!
	if _, err := CheckMLTTTheorem(MLTTUniverse(0), MLTTUniverse(0)); errors.Is(err, ErrMLTTUniverseParadox) {
		rep.GirardUniverseSelfTypeBlocked = true
	}
	if jCum, err := CheckMLTTTheorem(MLTTNat(), MLTTUniverse(1)); err == nil && jCum.Valid {
		rep.CumulativeUniverseCheckVerified = true
	}

	// 2. Definitional vs Propositional Equality on Peano addition `add`
	addFn := BuildPeanoAddTerm()
	addTy := MLTTArrow(MLTTNat(), MLTTArrow(MLTTNat(), MLTTNat()))

	// 2a. `Pi(n:Nat). Id(Nat, add 0 n, n)` holds definitionally by `\n. refl(n)`!
	zeroPlusNGoal := MLTTPi("n", MLTTNat(),
		MLTTId(MLTTNat(), MLTTApps(addFn, MLTTZero(), MLTTVar("n")), MLTTVar("n")),
	)
	if j0, err := CheckMLTTTheorem(MLTTLam("n", MLTTRefl(MLTTVar("n"))), zeroPlusNGoal); err == nil && j0.Valid {
		rep.ZeroPlusNDefinitionalReflVerified = true
	}

	// 2b. `Pi(n:Nat). Id(Nat, add n 0, n)` CANNOT be proven by `\n. refl(n)`!
	nPlusZeroGoal := MLTTPi("n", MLTTNat(),
		MLTTId(MLTTNat(), MLTTApps(addFn, MLTTVar("n"), MLTTZero()), MLTTVar("n")),
	)
	if _, err := CheckMLTTTheorem(MLTTLam("n", MLTTRefl(MLTTVar("n"))), nPlusZeroGoal); errors.Is(err, ErrMLTTTypeMismatch) {
		rep.NPlusZeroReflRejectedAsExpected = true
	}

	// 2c. Constructive inductive proof of `Pi(n:Nat). Id(Nat, add n 0, n)` using `natRec` and `J` congruence (`apSucc`)!
	// For any x, y : Nat and p : Id(Nat, x, y), J proves Id(Nat, succ(x), succ(y)) with base refl(succ(x)).
	apSucc := func(x, y, p MLTTTerm) MLTTTerm {
		return MLTTJ(
			MLTTNat(), x,
			"z", "_", MLTTId(MLTTNat(), MLTTSucc(x), MLTTSucc(MLTTVar("z"))),
			MLTTRefl(MLTTSucc(x)),
			y, p,
		)
	}
	nPlusZeroProof := MLTTLet("add", addTy, addFn,
		MLTTLam("n",
			MLTTNatRec(
				"k", MLTTId(MLTTNat(), MLTTApps(MLTTVar("add"), MLTTVar("k"), MLTTZero()), MLTTVar("k")),
				MLTTRefl(MLTTZero()),
				"pred", "ih",
				apSucc(
					MLTTApps(MLTTVar("add"), MLTTVar("pred"), MLTTZero()),
					MLTTVar("pred"),
					MLTTVar("ih"),
				),
				MLTTVar("n"),
			),
		),
	)
	if jInd, err := CheckMLTTTheorem(nPlusZeroProof, nPlusZeroGoal); err == nil && jInd.Valid {
		rep.NPlusZeroInductiveProofVerified = true
	}

	// 3. Symmetry and Transitivity of Intensional Identity `Id_A(x, y)` via Martin-Lof `J`:
	//    sym : Pi(A:U0). Pi(x:A). Pi(y:A). Id(A,x,y) -> Id(A,y,x)
	symGoal := MLTTPi("A", MLTTUniverse(0),
		MLTTPi("x", MLTTVar("A"),
			MLTTPi("y", MLTTVar("A"),
				MLTTArrow(
					MLTTId(MLTTVar("A"), MLTTVar("x"), MLTTVar("y")),
					MLTTId(MLTTVar("A"), MLTTVar("y"), MLTTVar("x")),
				),
			),
		),
	)
	symProof := MLTTLam("A", MLTTLam("x", MLTTLam("y", MLTTLam("p",
		MLTTJ(
			MLTTVar("A"), MLTTVar("x"),
			"z", "_", MLTTId(MLTTVar("A"), MLTTVar("z"), MLTTVar("x")),
			MLTTRefl(MLTTVar("x")),
			MLTTVar("y"), MLTTVar("p"),
		),
	))))
	//    trans : Pi(A:U0). Pi(x:A). Pi(y:A). Pi(z:A). Id(A,x,y) -> Id(A,y,z) -> Id(A,x,z)
	transGoal := MLTTPi("A", MLTTUniverse(0),
		MLTTPi("x", MLTTVar("A"),
			MLTTPi("y", MLTTVar("A"),
				MLTTPi("z", MLTTVar("A"),
					MLTTArrow(
						MLTTId(MLTTVar("A"), MLTTVar("x"), MLTTVar("y")),
						MLTTArrow(
							MLTTId(MLTTVar("A"), MLTTVar("y"), MLTTVar("z")),
							MLTTId(MLTTVar("A"), MLTTVar("x"), MLTTVar("z")),
						),
					),
				),
			),
		),
	)
	transProof := MLTTLam("A", MLTTLam("x", MLTTLam("y", MLTTLam("z", MLTTLam("p",
		MLTTJ(
			MLTTVar("A"), MLTTVar("x"),
			"w", "_", MLTTArrow(MLTTId(MLTTVar("A"), MLTTVar("w"), MLTTVar("z")), MLTTId(MLTTVar("A"), MLTTVar("x"), MLTTVar("z"))),
			MLTTLam("q", MLTTVar("q")),
			MLTTVar("y"), MLTTVar("p"),
		),
	)))))
	jSym, errSym := CheckMLTTTheorem(symProof, symGoal)
	jTrans, errTrans := CheckMLTTTheorem(transProof, transGoal)
	if errSym == nil && jSym.Valid && errTrans == nil && jTrans.Valid {
		rep.IdentitySymmetryTransitivityJ = true
	}

	// 4. Constructive Axiom of Choice in MLTT:
	//    Pi(A:U0). Pi(B: A -> U0). Pi(R: Pi(x:A). B(x) -> U0).
	//      (Pi(x:A). Sigma(y: B x). R x y) -> Sigma(f : Pi(x:A). B x). Pi(x:A). R x (f x)
	acGoal := MLTTPi("A", MLTTUniverse(0),
		MLTTPi("B", MLTTArrow(MLTTVar("A"), MLTTUniverse(0)),
			MLTTPi("R", MLTTPi("x", MLTTVar("A"), MLTTArrow(MLTTApp(MLTTVar("B"), MLTTVar("x")), MLTTUniverse(0))),
				MLTTArrow(
					MLTTPi("x", MLTTVar("A"),
						MLTTSigma("y", MLTTApp(MLTTVar("B"), MLTTVar("x")),
							MLTTApps(MLTTVar("R"), MLTTVar("x"), MLTTVar("y")),
						),
					),
					MLTTSigma("f", MLTTPi("x", MLTTVar("A"), MLTTApp(MLTTVar("B"), MLTTVar("x"))),
						MLTTPi("x", MLTTVar("A"),
							MLTTApps(MLTTVar("R"), MLTTVar("x"), MLTTApp(MLTTVar("f"), MLTTVar("x"))),
						),
					),
				),
			),
		),
	)
	acProof := MLTTLam("A", MLTTLam("B", MLTTLam("R", MLTTLam("h",
		MLTTPair(
			MLTTLam("x", MLTTFst(MLTTApp(MLTTVar("h"), MLTTVar("x")))),
			MLTTLam("x", MLTTSnd(MLTTApp(MLTTVar("h"), MLTTVar("x")))),
		),
	))))
	if jAC, err := CheckMLTTTheorem(acProof, acGoal); err == nil && jAC.Valid {
		rep.ConstructiveAxiomOfChoiceVerified = true
	}

	// 5. Concrete Constructive Sigma Existential Witness: Sigma(k:Nat). Id(Nat, add k 2, 5) witnessed by <3, refl(5)>!
	sigmaGoal := MLTTSigma("k", MLTTNat(),
		MLTTId(MLTTNat(), MLTTApps(addFn, MLTTVar("k"), MLTTNatLit(2)), MLTTNatLit(5)),
	)
	sigmaWitness := MLTTPair(MLTTNatLit(3), MLTTRefl(MLTTNatLit(5)))
	jWit, err := CheckMLTTTheorem(sigmaWitness, sigmaGoal)
	if err != nil {
		return rep, err
	}
	rep.ExtractedSigmaWitnessNormalized = strings.TrimSpace(jWit.NormalizedTerm)

	if !rep.GirardUniverseSelfTypeBlocked || !rep.CumulativeUniverseCheckVerified ||
		!rep.ZeroPlusNDefinitionalReflVerified || !rep.NPlusZeroReflRejectedAsExpected ||
		!rep.NPlusZeroInductiveProofVerified || !rep.IdentitySymmetryTransitivityJ ||
		!rep.ConstructiveAxiomOfChoiceVerified {
		return rep, fmt.Errorf("gentzen/mltt: one or more constructive benchmark obligations failed: %+v", rep)
	}
	return rep, nil
}
