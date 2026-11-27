package knuthbendix

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Version identifies the release version of the knuthbendix primitive.
const Version = "v0.2.0"

var (
	// ErrInvalidKBOSpec indicates an inadmissible Knuth-Bendix Ordering weight or precedence specification.
	ErrInvalidKBOSpec = errors.New("knuthbendix: invalid KBO specification")
	// ErrEmptyEquationalTheory indicates an EquationalTheorySpec with zero input equations.
	ErrEmptyEquationalTheory = errors.New("knuthbendix: equational theory requires at least one equation")
	// ErrNilTheoryResult indicates a nil EquationalCompletionResult passed to DecideWordProblem.
	ErrNilTheoryResult = errors.New("knuthbendix: nil equational completion result")
)

// OrderComparison represents the strict partial reduction-order comparison between two terms s and t.
type OrderComparison string

const (
	// OrderGreater indicates s > t in the reduction ordering.
	OrderGreater OrderComparison = "greater"
	// OrderLess indicates s < t in the reduction ordering.
	OrderLess OrderComparison = "less"
	// OrderEqual indicates syntactic equality s == t.
	OrderEqual OrderComparison = "equal"
	// OrderIncomparable indicates neither s >= t nor t >= s (e.g., x + y vs y + x).
	OrderIncomparable OrderComparison = "incomparable"
)

// KBOSpec configures a Knuth-Bendix Ordering (KBO) with symbol precedence, weights, and variable weight w0 > 0.
type KBOSpec struct {
	Precedence    []string       `json:"precedence"`
	SymbolWeights map[string]int `json:"symbol_weights,omitempty"`
	SymbolArities map[string]int `json:"symbol_arities,omitempty"`
	VarWeight     int            `json:"var_weight"`
}

func buildLPOOrderSpec(precedence []string) *orderSpec {
	precRank := make(map[string]int, len(precedence))
	rank := 0
	for _, s := range precedence {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, exists := precRank[s]; !exists {
			precRank[s] = rank
			rank++
		}
	}
	top := ""
	if len(precedence) > 0 {
		top = strings.TrimSpace(precedence[0])
	}
	return &orderSpec{
		mode:      "lpo",
		precRank:  precRank,
		topSym:    top,
		varWeight: 1,
	}
}

// CompareLPO compares first-order terms s and t under the recursive Lexicographic Path Ordering (LPO)
// induced by precedence (listed highest-precedence first).
//
// LPO is a simplification ordering: well-founded on finite signatures, closed under contexts (monotonic),
// invariant under substitutions (s >_LPO t => \sigma(s) >_LPO \sigma(t)), and total on ground terms
// whenever precedence totally orders all ground function/constant symbols.
func CompareLPO(s, t Term, precedence []string) OrderComparison {
	if s.Equal(t) {
		return OrderEqual
	}
	ord := buildLPOOrderSpec(precedence)
	if ord.lpoGreater(s, t) {
		return OrderGreater
	}
	if ord.lpoGreater(t, s) {
		return OrderLess
	}
	return OrderIncomparable
}

func buildKBOOrderSpec(spec KBOSpec, extraTerms ...Term) (*orderSpec, error) {
	varWeight := spec.VarWeight
	if varWeight == 0 {
		varWeight = 1
	}
	if varWeight < 0 {
		return nil, fmt.Errorf("%w: var_weight must be > 0, got %d", ErrInvalidKBOSpec, varWeight)
	}

	arities := make(map[string]int)
	for sym, ar := range spec.SymbolArities {
		if ar < 0 {
			return nil, fmt.Errorf("%w: negative arity %d for symbol %q", ErrInvalidKBOSpec, ar, sym)
		}
		arities[sym] = ar
	}
	for _, tm := range extraTerms {
		collectFuncSymbols(tm, arities)
	}

	prec := make([]string, 0, len(spec.Precedence)+len(arities))
	seen := make(map[string]bool)
	for _, s := range spec.Precedence {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			prec = append(prec, s)
		}
	}
	var discovered []string
	for sym := range arities {
		if !seen[sym] {
			discovered = append(discovered, sym)
		}
	}
	sort.Slice(discovered, func(i, j int) bool {
		if arities[discovered[i]] != arities[discovered[j]] {
			return arities[discovered[i]] > arities[discovered[j]]
		}
		return discovered[i] < discovered[j]
	})
	prec = append(prec, discovered...)

	precRank := make(map[string]int, len(prec))
	for i, sym := range prec {
		precRank[sym] = i
	}
	topSym := ""
	if len(prec) > 0 {
		topSym = prec[0]
	}

	defaultSymWeight := varWeight
	if defaultSymWeight < 1 {
		defaultSymWeight = 1
	}
	weights := make(map[string]int, len(prec)+len(spec.SymbolWeights))
	for _, sym := range prec {
		weights[sym] = defaultSymWeight
	}
	for sym, w := range spec.SymbolWeights {
		if w < 0 {
			return nil, fmt.Errorf("%w: negative weight %d for symbol %q", ErrInvalidKBOSpec, w, sym)
		}
		weights[sym] = w
	}

	// Verify Knuth & Bendix (1970) KBO admissibility conditions:
	//  1. Every constant c (arity 0) has weight(c) >= varWeight.
	//  2. At most one unary symbol may have weight 0, and if weight(f) == 0 then f must have
	//     strictly maximal precedence above every other function symbol!
	for sym, w := range weights {
		ar, hasAr := arities[sym]
		if hasAr && ar == 0 && w < varWeight {
			return nil, fmt.Errorf("%w: constant %q weight %d < var_weight %d", ErrInvalidKBOSpec, sym, w, varWeight)
		}
		if w == 0 {
			if sym != topSym {
				return nil, fmt.Errorf("%w: weight-0 symbol %q must be highest in precedence (top is %q)", ErrInvalidKBOSpec, sym, topSym)
			}
			if hasAr && ar != 1 {
				return nil, fmt.Errorf("%w: weight-0 symbol %q must be unary (got arity %d)", ErrInvalidKBOSpec, sym, ar)
			}
		}
	}

	return &orderSpec{
		mode:      "kbo",
		precRank:  precRank,
		topSym:    topSym,
		weights:   weights,
		varWeight: varWeight,
	}, nil
}

// CompareKBO compares first-order terms s and t under the Knuth-Bendix Ordering (KBO),
// validating KBO weight admissibility (w0 > 0, w(c) >= w0 for constants, and at most one
// unary maximum-precedence weight-0 operator).
func CompareKBO(s, t Term, spec KBOSpec) (OrderComparison, error) {
	ord, err := buildKBOOrderSpec(spec, s, t)
	if err != nil {
		return OrderIncomparable, err
	}
	if s.Equal(t) {
		return OrderEqual, nil
	}
	if ord.kboGreater(s, t) {
		return OrderGreater, nil
	}
	if ord.kboGreater(t, s) {
		return OrderLess, nil
	}
	return OrderIncomparable, nil
}

// OrderingLawsReport summarizes machine-checked reduction-ordering axioms on a term suite.
type OrderingLawsReport struct {
	Ordering                       string `json:"ordering"`
	PairsChecked                   int    `json:"pairs_checked"`
	TriplesChecked                 int    `json:"triples_checked"`
	IrreflexiveVerified            bool   `json:"irreflexive_verified"`
	AsymmetricVerified             bool   `json:"asymmetric_verified"`
	TransitiveVerified             bool   `json:"transitive_verified"`
	SubtermPropertyVerified        bool   `json:"subterm_property_verified"`
	ContextMonotonicityVerified    bool   `json:"context_monotonicity_verified"`
	SubstitutionInvarianceVerified bool   `json:"substitution_invariance_verified"`
	GroundTotalityVerified         bool   `json:"ground_totality_verified"`
}

func isGroundTerm(t Term) bool {
	if t.IsVar {
		return false
	}
	for _, a := range t.Args {
		if !isGroundTerm(a) {
			return false
		}
	}
	return true
}

// VerifyReductionOrderingLaws checks irreflexivity, asymmetry, transitivity, strict subterm dominance,
// context monotonicity, substitution invariance, and ground totality for LPO or KBO over terms.
func VerifyReductionOrderingLaws(
	ordering string,
	precedence []string,
	kboSpec *KBOSpec,
	terms []Term,
	substitutions []map[string]Term,
) (*OrderingLawsReport, error) {
	mode := strings.ToLower(strings.TrimSpace(ordering))
	if mode == "" {
		mode = "lpo"
	}
	if mode != "lpo" && mode != "kbo" {
		return nil, fmt.Errorf("knuthbendix: unsupported ordering %q", ordering)
	}

	arities := make(map[string]int)
	for _, tm := range terms {
		collectFuncSymbols(tm, arities)
	}
	for _, sub := range substitutions {
		for _, tm := range sub {
			collectFuncSymbols(tm, arities)
		}
	}

	var kSpec KBOSpec
	if mode == "kbo" {
		if kboSpec != nil {
			kSpec = *kboSpec
		} else {
			kSpec = KBOSpec{Precedence: precedence, VarWeight: 1}
		}
		if kSpec.SymbolArities == nil {
			kSpec.SymbolArities = arities
		}
		if _, err := buildKBOOrderSpec(kSpec, terms...); err != nil {
			return nil, err
		}
	}

	cmp := func(a, b Term) (OrderComparison, error) {
		if mode == "kbo" {
			return CompareKBO(a, b, kSpec)
		}
		return CompareLPO(a, b, precedence), nil
	}

	irreflOK := true
	asymOK := true
	subtermOK := true
	monoOK := true
	substOK := true
	groundTotOK := true

	// Pick unary and binary function symbols from signature for context monotonicity checks.
	var unarySyms, binarySyms []string
	for sym, ar := range arities {
		switch ar {
		case 1:
			unarySyms = append(unarySyms, sym)
		case 2:
			binarySyms = append(binarySyms, sym)
		}
	}
	sort.Strings(unarySyms)
	sort.Strings(binarySyms)

	pairsChecked := 0
	for i, s := range terms {
		cSelf, err := cmp(s, s)
		if err != nil {
			return nil, err
		}
		if cSelf != OrderEqual {
			irreflOK = false
		}
		for _, arg := range s.Args {
			cSub, err := cmp(s, arg)
			if err != nil {
				return nil, err
			}
			if cSub != OrderGreater {
				subtermOK = false
			}
		}

		for j, t := range terms {
			pairsChecked++
			relST, err := cmp(s, t)
			if err != nil {
				return nil, err
			}
			relTS, err := cmp(t, s)
			if err != nil {
				return nil, err
			}

			if relST == OrderGreater && relTS != OrderLess {
				asymOK = false
			}
			if relST == OrderLess && relTS != OrderGreater {
				asymOK = false
			}
			if i != j && !s.Equal(t) && isGroundTerm(s) && isGroundTerm(t) {
				if relST != OrderGreater && relST != OrderLess {
					groundTotOK = false
				}
			}

			if relST == OrderGreater {
				// Context monotonicity: u(s) > u(t) and b(s, w) > b(t, w), b(w, s) > b(w, t)
				for _, uSym := range unarySyms {
					us := Term{Symbol: uSym, Args: []Term{s.clone()}}
					ut := Term{Symbol: uSym, Args: []Term{t.clone()}}
					if r, err := cmp(us, ut); err != nil || r != OrderGreater {
						monoOK = false
					}
				}
				if len(terms) > 0 {
					w := terms[0]
					for _, bSym := range binarySyms {
						bs1 := Term{Symbol: bSym, Args: []Term{s.clone(), w.clone()}}
						bt1 := Term{Symbol: bSym, Args: []Term{t.clone(), w.clone()}}
						bs2 := Term{Symbol: bSym, Args: []Term{w.clone(), s.clone()}}
						bt2 := Term{Symbol: bSym, Args: []Term{w.clone(), t.clone()}}
						r1, err1 := cmp(bs1, bt1)
						r2, err2 := cmp(bs2, bt2)
						if err1 != nil || err2 != nil || r1 != OrderGreater || r2 != OrderGreater {
							monoOK = false
						}
					}
				}

				// Substitution invariance: \sigma(s) > \sigma(t)
				for _, subMap := range substitutions {
					sig := make(subst, len(subMap))
					for k, v := range subMap {
						sig[k] = v
					}
					ss := applySubst(s, sig)
					tt := applySubst(t, sig)
					rSub, err := cmp(ss, tt)
					if err != nil || rSub != OrderGreater {
						substOK = false
					}
				}
			}
		}
	}

	transOK := true
	triplesChecked := 0
	for _, s := range terms {
		for _, t := range terms {
			rST, _ := cmp(s, t)
			if rST != OrderGreater {
				continue
			}
			for _, u := range terms {
				triplesChecked++
				rTU, _ := cmp(t, u)
				if rTU == OrderGreater {
					rSU, err := cmp(s, u)
					if err != nil || rSU != OrderGreater {
						transOK = false
					}
				}
			}
		}
	}

	return &OrderingLawsReport{
		Ordering:                       mode,
		PairsChecked:                   pairsChecked,
		TriplesChecked:                 triplesChecked,
		IrreflexiveVerified:            irreflOK,
		AsymmetricVerified:             asymOK,
		TransitiveVerified:             transOK,
		SubtermPropertyVerified:        subtermOK,
		ContextMonotonicityVerified:    monoOK,
		SubstitutionInvarianceVerified: substOK,
		GroundTotalityVerified:         groundTotOK,
	}, nil
}

// ============================================================================
// 2. Interreduced Knuth-Bendix & Bachmair-Dershowitz-Plaisted Unfailing Completion
// ============================================================================

// EquationalTheorySpec configures standard or Bachmair-Dershowitz-Plaisted (1989)
// Unfailing (Ordered) Equational Completion.
type EquationalTheorySpec struct {
	Name            string         `json:"name,omitempty"`
	Ordering        string         `json:"ordering"`                   // "lpo" (default) or "kbo"
	Precedence      []string       `json:"precedence"`                 // highest-to-lowest symbol precedence
	SymbolWeights   map[string]int `json:"symbol_weights,omitempty"`   // optional KBO symbol weights
	VarWeight       int            `json:"var_weight"`                 // KBO variable weight w0 > 0 (default 1)
	Variables       []string       `json:"variables,omitempty"`        // variable names (defaults to x,y,z,u,v,w and ?-prefixed)
	Equations       []Equation     `json:"equations"`                  // input equational axioms
	ForbidUnfailing bool           `json:"forbid_unfailing,omitempty"` // if true, fail on unorientable equations instead of ordered completion
	MaxRules        int            `json:"max_rules,omitempty"`        // default 128
	MaxSteps        int            `json:"max_steps,omitempty"`        // default 3000
	MaxRewriteSteps int            `json:"max_rewrite_steps,omitempty"`
}

// EquationalCompletionResult holds the completed equational system (R, E):
//   - Rules (R): interreduced strictly oriented rewrite rules l -> r (l > r)
//   - OrderedEquations (E): simplified unorientable equations u = v (e.g. commutativity x + y = y + x)
//     applied strictly in decreasing reduction order (\sigma(u) > \sigma(v)) during ordered rewriting!
type EquationalCompletionResult struct {
	Name                        string         `json:"name,omitempty"`
	Mode                        string         `json:"mode"` // "convergent_trs" or "unfailing_ordered_trs"
	Ordering                    string         `json:"ordering"`
	Precedence                  []string       `json:"precedence"`
	SymbolWeights               map[string]int `json:"symbol_weights,omitempty"`
	VarWeight                   int            `json:"var_weight"`
	Variables                   []string       `json:"variables"`
	Rules                       []RewriteRule  `json:"rules"`
	OrderedEquations            []Equation     `json:"ordered_equations,omitempty"`
	ACSymbols                   []string       `json:"ac_symbols,omitempty"`
	CriticalPairsGenerated      int            `json:"critical_pairs_generated"`
	CompletionSteps             int            `json:"completion_steps"`
	TerminationVerified         bool           `json:"termination_verified"`
	AxiomsJoinableVerified      bool           `json:"axioms_joinable_verified"`
	InterreducedVerified        bool           `json:"interreduced_verified"`
	ConfluenceVerified          bool           `json:"confluence_verified"`
}

// WordDecision records canonical normal-form evaluation for a word-problem query s =_E t.
type WordDecision struct {
	LHS          string `json:"lhs"`
	RHS          string `json:"rhs"`
	LHSNormal    string `json:"lhs_normal"`
	RHSNormal    string `json:"rhs_normal"`
	Equal        bool   `json:"equal"`
	UsedUnfailing bool  `json:"used_unfailing"`
}

type internalEquation struct {
	id  int
	lhs Term
	rhs Term
}

func isAssociativityRule(r internalRule) (string, bool) {
	// Matches op(op(x, y), z) -> op(x, op(y, z)) with 3 distinct variables.
	if r.lhs.IsVar || r.rhs.IsVar || len(r.lhs.Args) != 2 || len(r.rhs.Args) != 2 {
		return "", false
	}
	op := r.lhs.Symbol
	if r.rhs.Symbol != op {
		return "", false
	}
	leftInner := r.lhs.Args[0]
	zL := r.lhs.Args[1]
	xR := r.rhs.Args[0]
	rightInner := r.rhs.Args[1]
	if leftInner.IsVar || rightInner.IsVar || leftInner.Symbol != op || rightInner.Symbol != op ||
		len(leftInner.Args) != 2 || len(rightInner.Args) != 2 {
		return "", false
	}
	xL, yL := leftInner.Args[0], leftInner.Args[1]
	yR, zR := rightInner.Args[0], rightInner.Args[1]
	if !xL.IsVar || !yL.IsVar || !zL.IsVar {
		return "", false
	}
	if xL.Symbol == yL.Symbol || yL.Symbol == zL.Symbol || xL.Symbol == zL.Symbol {
		return "", false
	}
	if xL.Equal(xR) && yL.Equal(yR) && zL.Equal(zR) {
		return op, true
	}
	return "", false
}

func isCommutativityEquation(e internalEquation) (string, bool) {
	if e.lhs.IsVar || e.rhs.IsVar || e.lhs.Symbol != e.rhs.Symbol || len(e.lhs.Args) != 2 || len(e.rhs.Args) != 2 {
		return "", false
	}
	a, b := e.lhs.Args[0], e.lhs.Args[1]
	c, d := e.rhs.Args[0], e.rhs.Args[1]
	if !a.IsVar || !b.IsVar || a.Symbol == b.Symbol {
		return "", false
	}
	if a.Equal(d) && b.Equal(c) {
		return e.lhs.Symbol, true
	}
	return "", false
}

func isLeftCommutativityEquation(e internalEquation, op string) bool {
	if e.lhs.IsVar || e.rhs.IsVar || e.lhs.Symbol != op || e.rhs.Symbol != op ||
		len(e.lhs.Args) != 2 || len(e.rhs.Args) != 2 {
		return false
	}
	x1, inner1 := e.lhs.Args[0], e.lhs.Args[1]
	y2, inner2 := e.rhs.Args[0], e.rhs.Args[1]
	if inner1.IsVar || inner2.IsVar || inner1.Symbol != op || inner2.Symbol != op ||
		len(inner1.Args) != 2 || len(inner2.Args) != 2 {
		return false
	}
	y1, z1 := inner1.Args[0], inner1.Args[1]
	x2, z2 := inner2.Args[0], inner2.Args[1]
	if !x1.IsVar || !y1.IsVar || !z1.IsVar {
		return false
	}
	if x1.Symbol == y1.Symbol || y1.Symbol == z1.Symbol || x1.Symbol == z1.Symbol {
		return false
	}
	return x1.Equal(x2) && y1.Equal(y2) && z1.Equal(z2)
}

func detectCertifiedACSymbols(rules []internalRule, eqs []internalEquation) map[string]bool {
	assoc := make(map[string]bool)
	comm := make(map[string]bool)
	leftComm := make(map[string]bool)
	for _, r := range rules {
		if op, ok := isAssociativityRule(r); ok {
			assoc[op] = true
		}
	}
	for _, e := range eqs {
		if op, ok := isCommutativityEquation(e); ok {
			comm[op] = true
		}
	}
	for op := range assoc {
		if !comm[op] {
			continue
		}
		for _, e := range eqs {
			if isLeftCommutativityEquation(e, op) {
				leftComm[op] = true
				break
			}
		}
	}
	out := make(map[string]bool)
	for op := range leftComm {
		out[op] = true
	}
	return out
}

func canonicalACForm(t Term, acSyms map[string]bool) Term {
	if t.IsVar || len(t.Args) == 0 {
		return t.clone()
	}
	if acSyms[t.Symbol] && len(t.Args) == 2 {
		var raw []Term
		flattenAC(t, t.Symbol, &raw)
		norm := make([]Term, len(raw))
		for i, el := range raw {
			norm[i] = canonicalACForm(el, acSyms)
		}
		sort.Slice(norm, func(i, j int) bool {
			return norm[i].String() < norm[j].String()
		})
		return rebuildRightAssoc(t.Symbol, norm)
	}
	args := make([]Term, len(t.Args))
	for i, a := range t.Args {
		args[i] = canonicalACForm(a, acSyms)
	}
	return Term{Symbol: t.Symbol, IsVar: false, Args: args}
}

// isRedundantPureACPermutation reports whether a == b are syntactically identical modulo
// associativity and commutativity of already-certified AC operators in acSyms.
func isRedundantPureACPermutation(a, b Term, acSyms map[string]bool) bool {
	if len(acSyms) == 0 {
		return false
	}
	return canonicalACForm(a, acSyms).Equal(canonicalACForm(b, acSyms))
}

func flattenAC(t Term, op string, dst *[]Term) {
	if !t.IsVar && t.Symbol == op && len(t.Args) == 2 {
		flattenAC(t.Args[0], op, dst)
		flattenAC(t.Args[1], op, dst)
		return
	}
	*dst = append(*dst, t)
}

func rebuildRightAssoc(op string, elems []Term) Term {
	res := elems[len(elems)-1].clone()
	for i := len(elems) - 2; i >= 0; i-- {
		res = Term{
			Symbol: op,
			IsVar:  false,
			Args:   []Term{elems[i].clone(), res},
		}
	}
	return res
}

func cloneSubstMap(s subst) subst {
	cp := make(subst, len(s))
	for k, v := range s {
		cp[k] = v
	}
	return cp
}

func matchACSubmultiset(pats []Term, patIdx int, elems []Term, used []bool, sigma subst) (subst, bool) {
	if patIdx >= len(pats) {
		return sigma, true
	}
	for i := 0; i < len(elems); i++ {
		if used[i] {
			continue
		}
		nextSig := cloneSubstMap(sigma)
		if matchOneWay(pats[patIdx], elems[i], nextSig) {
			used[i] = true
			if finalSig, ok := matchACSubmultiset(pats, patIdx+1, elems, used, nextSig); ok {
				return finalSig, true
			}
			used[i] = false
		}
	}
	return nil, false
}

// stepOrderedRewrite performs one innermost reduction step using:
//  1. Oriented rules l -> r in R
//  2. Ordered instances of unorientable equations u = v in E where \sigma(u) > \sigma(v)
//  3. AC sub-multiset reduction and ordered bubble-sorting on certified AC operators!
func stepOrderedRewrite(
	t Term,
	rules []internalRule,
	eqs []internalEquation,
	acSyms map[string]bool,
	ord *orderSpec,
) (Term, bool) {
	for i, a := range t.Args {
		if redA, ok := stepOrderedRewrite(a, rules, eqs, acSyms, ord); ok {
			out := t.clone()
			out.Args[i] = redA
			return out, true
		}
	}
	if t.IsVar {
		return t, false
	}

	// 1. Standard oriented rule match at root
	for _, r := range rules {
		sigma := make(subst)
		if matchOneWay(r.lhs, t, sigma) {
			return applySubst(r.rhs, sigma), true
		}
	}

	// 2. Certified AC sub-multiset reduction & ordered canonical sorting at root
	if acSyms[t.Symbol] && len(t.Args) == 2 {
		op := t.Symbol
		var elems []Term
		flattenAC(t, op, &elems)

		// Try matching any op-rooted collapsing rule (flattened to pats of len >= 2) against any sub-multiset of elems!
		for _, r := range rules {
			if r.lhs.IsVar || r.lhs.Symbol != op || len(r.lhs.Args) != 2 {
				continue
			}
			if _, isAssoc := isAssociativityRule(r); isAssoc {
				continue
			}
			var pats []Term
			flattenAC(r.lhs, op, &pats)
			if len(pats) < 2 || len(pats) > len(elems) {
				continue
			}
			used := make([]bool, len(elems))
			if sigma, ok := matchACSubmultiset(pats, 0, elems, used, make(subst)); ok {
				matchedElems := make([]Term, 0, len(pats))
				for k := range elems {
					if used[k] {
						matchedElems = append(matchedElems, elems[k])
					}
				}
				matchedTerm := rebuildRightAssoc(op, matchedElems)
				rep := applySubst(r.rhs, sigma)
				if ord.greater(matchedTerm, rep) || ord.greater(applySubst(r.lhs, sigma), rep) {
					nextElems := make([]Term, 0, len(elems)-len(pats)+1)
					nextElems = append(nextElems, rep)
					for k := range elems {
						if !used[k] {
							nextElems = append(nextElems, elems[k])
						}
					}
					if len(nextElems) == 1 {
						return nextElems[0], true
					}
					return rebuildRightAssoc(op, nextElems), true
				}
			}
		}

		// Adjacent ordered swap (the exact effect of associativity + commutativity + left-commutativity)
		swapped := false
		for pass := 0; pass < len(elems); pass++ {
			changedPass := false
			for i := 0; i+1 < len(elems); i++ {
				if ord.greater(elems[i], elems[i+1]) {
					elems[i], elems[i+1] = elems[i+1], elems[i]
					swapped = true
					changedPass = true
				}
			}
			if !changedPass {
				break
			}
		}
		rebuilt := rebuildRightAssoc(op, elems)
		if swapped || !rebuilt.Equal(t) {
			return rebuilt, true
		}
	}

	// 3. Ordered equation rewrite u = v in E whenever \sigma(u) > \sigma(v)
	for _, e := range eqs {
		sigma := make(subst)
		if matchOneWay(e.lhs, t, sigma) {
			rhsInst := applySubst(e.rhs, sigma)
			if ord.greater(t, rhsInst) {
				return rhsInst, true
			}
		}
		sigmaRev := make(subst)
		if matchOneWay(e.rhs, t, sigmaRev) {
			lhsInst := applySubst(e.lhs, sigmaRev)
			if ord.greater(t, lhsInst) {
				return lhsInst, true
			}
		}
	}

	return t, false
}

func normalizeOrdered(
	t Term,
	rules []internalRule,
	eqs []internalEquation,
	acSyms map[string]bool,
	ord *orderSpec,
	maxSteps int,
) Term {
	cur := t.clone()
	for step := 0; step < maxSteps; step++ {
		next, changed := stepOrderedRewrite(cur, rules, eqs, acSyms, ord)
		if !changed {
			return cur
		}
		cur = next
	}
	return cur
}

func canonicalizeEquationPair(a, b Term) (Term, Term) {
	la, ra := canonicalizeRuleVars(a, b)
	lb, rb := canonicalizeRuleVars(b, a)
	keyA := la.String() + " = " + ra.String()
	keyB := lb.String() + " = " + rb.String()
	if keyB < keyA {
		return lb, rb
	}
	return la, ra
}

func equationSubsumed(a, b Term, eqs []internalEquation) bool {
	for _, e := range eqs {
		s1 := make(subst)
		if matchOneWay(e.lhs, a, s1) && applySubst(e.rhs, s1).Equal(b) {
			return true
		}
		s2 := make(subst)
		if matchOneWay(e.rhs, a, s2) && applySubst(e.lhs, s2).Equal(b) {
			return true
		}
	}
	return false
}

type orientedVariant struct {
	key        string
	lhs        Term
	rhs        Term
	isEquation bool
}

func collectOverlapVariants(rules []internalRule, eqs []internalEquation, acSyms map[string]bool) []orientedVariant {
	var out []orientedVariant
	seen := make(map[string]bool)
	addVar := func(v orientedVariant) {
		if !seen[v.key] {
			seen[v.key] = true
			out = append(out, v)
		}
	}

	for _, r := range rules {
		addVar(orientedVariant{
			key:        fmt.Sprintf("R:%d", r.id),
			lhs:        r.lhs,
			rhs:        r.rhs,
			isEquation: false,
		})
		// Peterson-Stickel AC-extension for binary AC-rooted collapsing rules op(l1, l2) -> rhs:
		// synthesizes op(l1, op(l2, z_ext)) -> op(rhs, z_ext) so subterm unifications into op(l2, z_ext) fire!
		if !r.lhs.IsVar && acSyms[r.lhs.Symbol] && len(r.lhs.Args) == 2 {
			if _, isAssoc := isAssociativityRule(r); !isAssoc {
				op := r.lhs.Symbol
				l1, l2 := r.lhs.Args[0], r.lhs.Args[1]
				if (l1.IsVar || l1.Symbol != op) && (l2.IsVar || l2.Symbol != op) {
					extVar := Term{Symbol: "_z_ac_ext", IsVar: true}
					extLHS := Term{Symbol: op, Args: []Term{l1.clone(), Term{Symbol: op, Args: []Term{l2.clone(), extVar}}}}
					extRHS := Term{Symbol: op, Args: []Term{r.rhs.clone(), extVar}}
					cL, cR := canonicalizeRuleVars(extLHS, extRHS)
					addVar(orientedVariant{
						key:        fmt.Sprintf("R_ext:%d:fwd", r.id),
						lhs:        cL,
						rhs:        cR,
						isEquation: false,
					})
					// Symmetric commutativity partner op(l2, op(l1, z_ext)) -> op(rhs, z_ext)
					extLHSSym := Term{Symbol: op, Args: []Term{l2.clone(), Term{Symbol: op, Args: []Term{l1.clone(), extVar}}}}
					cLS, cRS := canonicalizeRuleVars(extLHSSym, extRHS)
					if !cLS.Equal(cL) || !cRS.Equal(cR) {
						addVar(orientedVariant{
							key:        fmt.Sprintf("R_ext:%d:sym", r.id),
							lhs:        cLS,
							rhs:        cRS,
							isEquation: false,
						})
					}
				}
			}
		}
	}

	for _, e := range eqs {
		c1L, c1R := canonicalizeRuleVars(e.lhs, e.rhs)
		addVar(orientedVariant{
			key:        fmt.Sprintf("E:%d:fwd", e.id),
			lhs:        c1L,
			rhs:        c1R,
			isEquation: true,
		})
		c2L, c2R := canonicalizeRuleVars(e.rhs, e.lhs)
		if !c2L.Equal(c1L) || !c2R.Equal(c1R) {
			addVar(orientedVariant{
				key:        fmt.Sprintf("E:%d:rev", e.id),
				lhs:        c2L,
				rhs:        c2R,
				isEquation: true,
			})
		}
	}
	return out
}

// orderedCriticalPairs computes Bachmair-Dershowitz-Plaisted ordered critical pairs where v2.lhs
// unifies with a non-variable subterm of v1.lhs under MGU \sigma, pruning overlaps where
// \sigma(v1.rhs) > \sigma(v1.lhs) or \sigma(v2.rhs) > \sigma(v2.lhs).
func orderedCriticalPairs(v1, v2 orientedVariant, ord *orderSpec) []termPair {
	l1 := renameVars(v1.lhs, "_1")
	r1 := renameVars(v1.rhs, "_1")
	l2 := renameVars(v2.lhs, "_2")
	r2 := renameVars(v2.rhs, "_2")

	var out []termPair
	var visit func(cur Term, atRoot bool, rebuild func(Term) Term)
	visit = func(cur Term, atRoot bool, rebuild func(Term) Term) {
		if cur.IsVar {
			return
		}
		if !(atRoot && v1.key == v2.key) {
			if sigma, ok := Unify(cur, l2); ok {
				// BDP ordering filter: if an unoriented equation side is strictly dominated in \sigma, skip!
				skip := false
				if v1.isEquation {
					s1 := applySubst(l1, sigma)
					t1 := applySubst(r1, sigma)
					if ord.greater(t1, s1) {
						skip = true
					}
				}
				if !skip && v2.isEquation {
					s2 := applySubst(l2, sigma)
					t2 := applySubst(r2, sigma)
					if ord.greater(t2, s2) {
						skip = true
					}
				}
				if !skip {
					cpLeft := applySubst(rebuild(r2), sigma)
					cpRight := applySubst(r1, sigma)
					if !cpLeft.Equal(cpRight) {
						out = append(out, termPair{cpLeft, cpRight})
					}
				}
			}
		}
		for idx := range cur.Args {
			argIdx := idx
			visit(cur.Args[argIdx], false, func(rep Term) Term {
				cp := cur.clone()
				cp.Args[argIdx] = rep
				return rebuild(cp)
			})
		}
	}
	visit(l1, true, func(rep Term) Term { return rep })
	return out
}

// skolemizeVariables replaces all variables in t1 and t2 with fresh ground Skolem constants
// ordered deterministically below user signature symbols so ground-total reduction orderings
// decide universal equational validity s(\vec{x}) =_E t(\vec{x}).
func skolemizeVariables(t1, t2 Term) (Term, Term, map[string]string, []string) {
	varsMap := make(map[string]int)
	collectVarCounts(t1, varsMap)
	collectVarCounts(t2, varsMap)
	if len(varsMap) == 0 {
		return t1, t2, nil, nil
	}
	varNames := make([]string, 0, len(varsMap))
	for v := range varsMap {
		varNames = append(varNames, v)
	}
	sort.Strings(varNames)

	varToSk := make(subst, len(varNames))
	skToVar := make(map[string]string, len(varNames))
	// Reverse precedence so varNames[0] (e.g. "x") < varNames[1] (e.g. "y") < varNames[2] (e.g. "z"):
	// then add(y, x) > add(x, y) rewrites canonically to add(x, y)!
	skPrec := make([]string, 0, len(varNames))
	for i := len(varNames) - 1; i >= 0; i-- {
		v := varNames[i]
		sk := fmt.Sprintf("__sk_%02d_%s", i, v)
		varToSk[v] = Term{Symbol: sk, IsVar: false}
		skToVar[sk] = v
		skPrec = append(skPrec, sk)
	}
	return applySubst(t1, varToSk), applySubst(t2, varToSk), skToVar, skPrec
}

func deskolemizeTerm(t Term, skToVar map[string]string) Term {
	if len(skToVar) == 0 {
		return t
	}
	if len(t.Args) == 0 && !t.IsVar {
		if origVar, ok := skToVar[t.Symbol]; ok {
			return Term{Symbol: origVar, IsVar: true}
		}
		return t.clone()
	}
	if t.IsVar {
		return t.clone()
	}
	args := make([]Term, len(t.Args))
	for i, a := range t.Args {
		args[i] = deskolemizeTerm(a, skToVar)
	}
	return Term{Symbol: t.Symbol, IsVar: false, Args: args}
}

func extendOrderSpecWithSkolems(base *orderSpec, skPrec []string) *orderSpec {
	if len(skPrec) == 0 {
		return base
	}
	precRank := make(map[string]int, len(base.precRank)+len(skPrec))
	maxRank := 0
	for k, r := range base.precRank {
		precRank[k] = r
		if r+1 > maxRank {
			maxRank = r + 1
		}
	}
	weights := make(map[string]int, len(base.weights)+len(skPrec))
	for k, w := range base.weights {
		weights[k] = w
	}
	defW := base.varWeight
	if defW < 1 {
		defW = 1
	}
	for i, sk := range skPrec {
		precRank[sk] = maxRank + i
		weights[sk] = defW
	}
	return &orderSpec{
		mode:      base.mode,
		precRank:  precRank,
		topSym:    base.topSym,
		weights:   weights,
		varWeight: base.varWeight,
	}
}

// CompleteEquationalTheory executes interreduced Knuth-Bendix & Bachmair-Dershowitz-Plaisted (1989)
// Unfailing (Ordered) Completion on spec.Equations under LPO or KBO:
//   - Synthesizes canonical convergent TRSs when all derived identities orient strictly (e.g. the
//     10-rule canonical group TRS from 3 classical group axioms).
//   - Retains unorientable identities such as commutativity (x + y = y + x) in OrderedEquations
//     and completes ordered critical pairs (including Peterson-Stickel AC extensions) into a
//     ground-convergent ordered rewrite system!
func CompleteEquationalTheory(spec EquationalTheorySpec) (*EquationalCompletionResult, error) {
	if len(spec.Equations) == 0 {
		return nil, ErrEmptyEquationalTheory
	}
	mode := strings.ToLower(strings.TrimSpace(spec.Ordering))
	if mode == "" {
		mode = "lpo"
	}
	if mode != "lpo" && mode != "kbo" {
		return nil, fmt.Errorf("knuthbendix: unsupported ordering %q (expected \"lpo\" or \"kbo\")", spec.Ordering)
	}

	maxRules := spec.MaxRules
	if maxRules <= 0 {
		maxRules = 128
	}
	maxSteps := spec.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 3000
	}
	maxRewrite := spec.MaxRewriteSteps
	if maxRewrite <= 0 {
		maxRewrite = 1000
	}

	vset := defaultVarSet(spec.Variables)
	varList := sortedVarList(vset)

	parsedEqs := make([]termPair, 0, len(spec.Equations))
	funcArity := make(map[string]int)
	for i, eq := range spec.Equations {
		lhs, err := ParseTerm(eq.LHS, vset)
		if err != nil {
			return nil, fmt.Errorf("equation %d LHS: %w", i, err)
		}
		rhs, err := ParseTerm(eq.RHS, vset)
		if err != nil {
			return nil, fmt.Errorf("equation %d RHS: %w", i, err)
		}
		collectFuncSymbols(lhs, funcArity)
		collectFuncSymbols(rhs, funcArity)
		parsedEqs = append(parsedEqs, termPair{lhs, rhs})
	}

	prec := make([]string, 0, len(spec.Precedence)+len(funcArity))
	seenPrec := make(map[string]bool)
	for _, s := range spec.Precedence {
		s = strings.TrimSpace(s)
		if s != "" && !seenPrec[s] {
			seenPrec[s] = true
			prec = append(prec, s)
		}
	}
	var extraSyms []string
	for sym := range funcArity {
		if !seenPrec[sym] {
			extraSyms = append(extraSyms, sym)
		}
	}
	sort.Slice(extraSyms, func(i, j int) bool {
		if funcArity[extraSyms[i]] != funcArity[extraSyms[j]] {
			return funcArity[extraSyms[i]] > funcArity[extraSyms[j]]
		}
		return extraSyms[i] < extraSyms[j]
	})
	prec = append(prec, extraSyms...)

	var ord *orderSpec
	var weightsOut map[string]int
	varWeight := spec.VarWeight
	if varWeight <= 0 {
		varWeight = 1
	}

	if mode == "kbo" {
		symWeights := make(map[string]int, len(spec.SymbolWeights)+1)
		for k, w := range spec.SymbolWeights {
			symWeights[k] = w
		}
		// Standard Knuth-Bendix (1970) group-inverse convention when SymbolWeights omitted and top symbol is unary.
		if len(spec.SymbolWeights) == 0 && len(prec) > 0 && funcArity[prec[0]] == 1 {
			symWeights[prec[0]] = 0
		}
		kSpec := KBOSpec{
			Precedence:    prec,
			SymbolWeights: symWeights,
			SymbolArities: funcArity,
			VarWeight:     varWeight,
		}
		var err error
		ord, err = buildKBOOrderSpec(kSpec)
		if err != nil {
			return nil, err
		}
		weightsOut = ord.weights
	} else {
		ord = buildLPOOrderSpec(prec)
	}

	queue := make([]termPair, len(parsedEqs))
	copy(queue, parsedEqs)

	var activeRules []internalRule
	var activeEqs []internalEquation
	acSyms := make(map[string]bool)
	nextRuleID := 1
	nextEqID := 1
	processedPairs := make(map[[2]string]bool)
	cpGenerated := 0
	steps := 0

	interreduceSystem := func() {
		acSyms = detectCertifiedACSymbols(activeRules, activeEqs)
		// Normalize RHS of all active rules and check LHS collapse by other rules.
		changed := true
		for changed {
			changed = false
			acSyms = detectCertifiedACSymbols(activeRules, activeEqs)
			var keptRules []internalRule
			for i, r := range activeRules {
				others := make([]internalRule, 0, len(activeRules)-1)
				for j := range activeRules {
					if j != i {
						others = append(others, activeRules[j])
					}
				}
				otherAC := detectCertifiedACSymbols(others, activeEqs)
				if redL, ok := stepOrderedRewrite(r.lhs, others, activeEqs, otherAC, ord); ok {
					queue = append(queue, termPair{redL, r.rhs})
					activeRules = append(keptRules, activeRules[i+1:]...)
					changed = true
					break
				}
				newRHS := normalizeOrdered(r.rhs, activeRules, activeEqs, acSyms, ord, maxRewrite)
				cL, cR := canonicalizeRuleVars(r.lhs, newRHS)
				if !cR.Equal(r.rhs) || !cL.Equal(r.lhs) {
					r.lhs, r.rhs = cL, cR
				}
				keptRules = append(keptRules, r)
			}
			if !changed {
				activeRules = keptRules
			}
		}

		// Simplify active unorientable equations using activeRules and other equations.
		acSyms = detectCertifiedACSymbols(activeRules, activeEqs)
		var keptEqs []internalEquation
		for i, eq := range activeEqs {
			otherEqs := make([]internalEquation, 0, len(keptEqs)+len(activeEqs)-i-1)
			otherEqs = append(otherEqs, keptEqs...)
			otherEqs = append(otherEqs, activeEqs[i+1:]...)
			otherAC := detectCertifiedACSymbols(activeRules, otherEqs)
			na := normalizeOrdered(eq.lhs, activeRules, otherEqs, otherAC, ord, maxRewrite)
			nb := normalizeOrdered(eq.rhs, activeRules, otherEqs, otherAC, ord, maxRewrite)
			if na.Equal(nb) {
				continue
			}
			if ord.greater(na, nb) || ord.greater(nb, na) {
				queue = append(queue, termPair{na, nb})
				continue
			}
			cA, cB := canonicalizeEquationPair(na, nb)
			if isRedundantPureACPermutation(cA, cB, otherAC) || equationSubsumed(cA, cB, keptEqs) {
				continue
			}
			eq.lhs, eq.rhs = cA, cB
			keptEqs = append(keptEqs, eq)
		}
		activeEqs = keptEqs
		acSyms = detectCertifiedACSymbols(activeRules, activeEqs)
	}

	for steps < maxSteps {
		// Phase 1: Drain & orient/classify equations in queue (smallest-first Huet fairness).
		for len(queue) > 0 && steps < maxSteps {
			steps++
			bestIdx := 0
			bestSize := queue[0].a.Size() + queue[0].b.Size()
			for idx := 1; idx < len(queue); idx++ {
				sz := queue[idx].a.Size() + queue[idx].b.Size()
				if sz < bestSize {
					bestIdx = idx
					bestSize = sz
				}
			}
			eq := queue[bestIdx]
			queue = append(queue[:bestIdx], queue[bestIdx+1:]...)

			acSyms = detectCertifiedACSymbols(activeRules, activeEqs)
			s := normalizeOrdered(eq.a, activeRules, activeEqs, acSyms, ord, maxRewrite)
			t := normalizeOrdered(eq.b, activeRules, activeEqs, acSyms, ord, maxRewrite)
			if s.Equal(t) {
				continue
			}

			if ord.greater(s, t) {
				lhs, rhs := canonicalizeRuleVars(s, t)
				activeRules = append(activeRules, internalRule{id: nextRuleID, lhs: lhs, rhs: rhs})
				nextRuleID++
				interreduceSystem()
			} else if ord.greater(t, s) {
				lhs, rhs := canonicalizeRuleVars(t, s)
				activeRules = append(activeRules, internalRule{id: nextRuleID, lhs: lhs, rhs: rhs})
				nextRuleID++
				interreduceSystem()
			} else {
				if spec.ForbidUnfailing {
					return nil, fmt.Errorf("knuthbendix: unorientable equation %s = %s under %s", s, t, mode)
				}
				cA, cB := canonicalizeEquationPair(s, t)
				if isRedundantPureACPermutation(cA, cB, acSyms) || equationSubsumed(cA, cB, activeEqs) {
					continue
				}
				activeEqs = append(activeEqs, internalEquation{id: nextEqID, lhs: cA, rhs: cB})
				nextEqID++
				interreduceSystem()
			}

			if len(activeRules)+len(activeEqs) > maxRules {
				var sample []string
				for k := 0; k < len(activeRules) && k < 12; k++ {
					sample = append(sample, activeRules[k].lhs.String()+" -> "+activeRules[k].rhs.String())
				}
				for k := 0; k < len(activeEqs) && k < 12; k++ {
					sample = append(sample, activeEqs[k].lhs.String()+" == "+activeEqs[k].rhs.String())
				}
				return nil, fmt.Errorf("knuthbendix: system size (%d) exceeded max_rules (%d); sample=%v",
					len(activeRules)+len(activeEqs), maxRules, sample)
			}
		}

		if len(queue) > 0 {
			break
		}

		// Phase 2: Select smallest unprocessed overlap pair (v1, v2) from R U R_ext U E^<->.
		acSyms = detectCertifiedACSymbols(activeRules, activeEqs)
		variants := collectOverlapVariants(activeRules, activeEqs, acSyms)
		bestI, bestJ := -1, -1
		bestWeight := 0
		for i := range variants {
			for j := range variants {
				pairKey := [2]string{variants[i].key, variants[j].key}
				if processedPairs[pairKey] {
					continue
				}
				w := variants[i].lhs.Size() + variants[j].lhs.Size()
				if bestI < 0 || w < bestWeight {
					bestI, bestJ = i, j
					bestWeight = w
				}
			}
		}
		if bestI < 0 {
			break
		}

		v1, v2 := variants[bestI], variants[bestJ]
		processedPairs[[2]string{v1.key, v2.key}] = true
		cps := orderedCriticalPairs(v1, v2, ord)
		cpGenerated += len(cps)
		for _, cp := range cps {
			na := normalizeOrdered(cp.a, activeRules, activeEqs, acSyms, ord, maxRewrite)
			nb := normalizeOrdered(cp.b, activeRules, activeEqs, acSyms, ord, maxRewrite)
			if !na.Equal(nb) {
				cA, cB := canonicalizeEquationPair(na, nb)
				if !isRedundantPureACPermutation(cA, cB, acSyms) && !equationSubsumed(cA, cB, activeEqs) {
					queue = append(queue, termPair{na, nb})
				}
			}
		}
	}

	if len(queue) > 0 {
		return nil, fmt.Errorf("knuthbendix: equational completion did not converge within %d steps (remaining: %s = %s)",
			maxSteps, queue[0].a, queue[0].b)
	}

	interreduceSystem()

	// Sort rules & equations deterministically.
	sort.Slice(activeRules, func(i, j int) bool {
		if activeRules[i].lhs.Size() != activeRules[j].lhs.Size() {
			return activeRules[i].lhs.Size() < activeRules[j].lhs.Size()
		}
		return activeRules[i].lhs.String() < activeRules[j].lhs.String()
	})
	sort.Slice(activeEqs, func(i, j int) bool {
		if activeEqs[i].lhs.Size() != activeEqs[j].lhs.Size() {
			return activeEqs[i].lhs.Size() < activeEqs[j].lhs.Size()
		}
		return activeEqs[i].lhs.String() < activeEqs[j].lhs.String()
	})

	outRules := make([]RewriteRule, len(activeRules))
	for i, r := range activeRules {
		outRules[i] = RewriteRule{
			ID:  i + 1,
			LHS: r.lhs.String(),
			RHS: r.rhs.String(),
		}
	}
	outEqs := make([]Equation, len(activeEqs))
	for i, e := range activeEqs {
		outEqs[i] = Equation{
			LHS: e.lhs.String(),
			RHS: e.rhs.String(),
		}
	}
	var acList []string
	for op := range acSyms {
		acList = append(acList, op)
	}
	sort.Strings(acList)

	// Verify 1: Strict termination orientation l > r on all Rules.
	termOK := true
	for _, r := range activeRules {
		if !ord.greater(r.lhs, r.rhs) {
			termOK = false
			break
		}
	}

	// Verify 2: Interreduction of oriented rules.
	interreducedOK := true
	for i, r := range activeRules {
		if _, changed := stepOrderedRewrite(r.rhs, activeRules, activeEqs, acSyms, ord); changed {
			interreducedOK = false
			break
		}
		others := make([]internalRule, 0, len(activeRules)-1)
		for j := range activeRules {
			if j != i {
				others = append(others, activeRules[j])
			}
		}
		otherAC := detectCertifiedACSymbols(others, activeEqs)
		if _, changed := stepOrderedRewrite(r.lhs, others, activeEqs, otherAC, ord); changed {
			interreducedOK = false
			break
		}
	}

	modeLabel := "convergent_trs"
	if len(outEqs) > 0 {
		modeLabel = "unfailing_ordered_trs"
	}

	res := &EquationalCompletionResult{
		Name:                   spec.Name,
		Mode:                   modeLabel,
		Ordering:               mode,
		Precedence:             prec,
		SymbolWeights:          weightsOut,
		VarWeight:              varWeight,
		Variables:              varList,
		Rules:                  outRules,
		OrderedEquations:       outEqs,
		ACSymbols:              acList,
		CriticalPairsGenerated: cpGenerated,
		CompletionSteps:        steps,
		TerminationVerified:    termOK,
		InterreducedVerified:   interreducedOK,
	}

	// Verify 3: Every input axiom is decided equal via DecideWordProblem!
	axiomsOK := true
	for _, eq := range spec.Equations {
		dec, err := DecideWordProblem(res, eq.LHS, eq.RHS)
		if err != nil || !dec.Equal {
			axiomsOK = false
			break
		}
	}
	res.AxiomsJoinableVerified = axiomsOK

	// Verify 4: Exhaustive critical-pair joinability (Newman's Lemma for R when E == 0;
	// Skolemized ground joinability across all ordered critical pairs when E != 0).
	confluenceOK := true
	variants := collectOverlapVariants(activeRules, activeEqs, acSyms)
	for i := range variants {
		for j := range variants {
			cps := orderedCriticalPairs(variants[i], variants[j], ord)
			for _, cp := range cps {
				skA, skB, _, skPrec := skolemizeVariables(cp.a, cp.b)
				skOrd := extendOrderSpecWithSkolems(ord, skPrec)
				na := normalizeOrdered(skA, activeRules, activeEqs, acSyms, skOrd, maxRewrite)
				nb := normalizeOrdered(skB, activeRules, activeEqs, acSyms, skOrd, maxRewrite)
				if !na.Equal(nb) {
					confluenceOK = false
					break
				}
			}
			if !confluenceOK {
				break
			}
		}
		if !confluenceOK {
			break
		}
	}
	res.ConfluenceVerified = confluenceOK

	return res, nil
}

// DecideWordProblem decides whether lhs =_E rhs holds in the completed equational theory
// by Skolemizing universally quantified variables to fresh ground constants (making LPO/KBO
// total on open terms under unfailing ordered rewriting) and computing canonical normal forms.
func DecideWordProblem(theory *EquationalCompletionResult, lhs, rhs string) (*WordDecision, error) {
	if theory == nil {
		return nil, ErrNilTheoryResult
	}
	vset := defaultVarSet(theory.Variables)
	tL, err := ParseTerm(lhs, vset)
	if err != nil {
		return nil, fmt.Errorf("lhs parse error: %w", err)
	}
	tR, err := ParseTerm(rhs, vset)
	if err != nil {
		return nil, fmt.Errorf("rhs parse error: %w", err)
	}

	rules := make([]internalRule, len(theory.Rules))
	arities := make(map[string]int)
	collectFuncSymbols(tL, arities)
	collectFuncSymbols(tR, arities)

	for i, r := range theory.Rules {
		rl, err := ParseTerm(r.LHS, vset)
		if err != nil {
			return nil, err
		}
		rr, err := ParseTerm(r.RHS, vset)
		if err != nil {
			return nil, err
		}
		collectFuncSymbols(rl, arities)
		collectFuncSymbols(rr, arities)
		rules[i] = internalRule{id: r.ID, lhs: rl, rhs: rr}
	}

	eqs := make([]internalEquation, len(theory.OrderedEquations))
	for i, e := range theory.OrderedEquations {
		el, err := ParseTerm(e.LHS, vset)
		if err != nil {
			return nil, err
		}
		er, err := ParseTerm(e.RHS, vset)
		if err != nil {
			return nil, err
		}
		collectFuncSymbols(el, arities)
		collectFuncSymbols(er, arities)
		eqs[i] = internalEquation{id: i + 1, lhs: el, rhs: er}
	}

	// Ensure any ground constants appearing in lhs/rhs but absent from Precedence receive
	// deterministic total precedence so ground LPO/KBO is 100% total!
	prec := make([]string, len(theory.Precedence))
	copy(prec, theory.Precedence)
	seen := make(map[string]bool, len(prec))
	for _, s := range prec {
		seen[s] = true
	}
	var extra []string
	for sym := range arities {
		if !seen[sym] {
			extra = append(extra, sym)
		}
	}
	sort.Strings(extra)
	// Place smaller alphabetical constants lower in precedence (c > b > a) so sums sort ascending (a + (b + c))!
	for i := len(extra) - 1; i >= 0; i-- {
		prec = append(prec, extra[i])
	}

	var baseOrd *orderSpec
	if theory.Ordering == "kbo" {
		baseOrd, err = buildKBOOrderSpec(KBOSpec{
			Precedence:    prec,
			SymbolWeights: theory.SymbolWeights,
			SymbolArities: arities,
			VarWeight:     theory.VarWeight,
		})
		if err != nil {
			return nil, err
		}
	} else {
		baseOrd = buildLPOOrderSpec(prec)
	}

	acSyms := detectCertifiedACSymbols(rules, eqs)
	skL, skR, skToVar, skPrec := skolemizeVariables(tL, tR)
	skOrd := extendOrderSpecWithSkolems(baseOrd, skPrec)

	normL := deskolemizeTerm(normalizeOrdered(skL, rules, eqs, acSyms, skOrd, 2000), skToVar)
	normR := deskolemizeTerm(normalizeOrdered(skR, rules, eqs, acSyms, skOrd, 2000), skToVar)

	return &WordDecision{
		LHS:           lhs,
		RHS:           rhs,
		LHSNormal:     normL.String(),
		RHSNormal:     normR.String(),
		Equal:         normL.Equal(normR),
		UsedUnfailing: len(eqs) > 0,
	}, nil
}

func sortedVarList(vset map[string]bool) []string {
	out := make([]string, 0, len(vset))
	for v := range vset {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
