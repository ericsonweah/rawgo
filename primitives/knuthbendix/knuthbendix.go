// Package knuthbendix implements zero-dependency Donald Knuth & Peter Bendix (1970)
// equational term-rewriting completion with Lexicographic Path Ordering (LPO),
// Knuth-Bendix Ordering (KBO), Robinson syntactic unification, Huet interreduction,
// Newman's Lemma critical-pair confluence verification, and canonical word-problem solving.
package knuthbendix

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// Term represents a first-order algebraic term: either a universally quantified variable
// (IsVar == true, len(Args) == 0) or a function/constant application Symbol(Args...).
type Term struct {
	Symbol string `json:"symbol"`
	IsVar  bool   `json:"is_var"`
	Args   []Term `json:"args,omitempty"`
}

// String formats a Term in canonical algebraic notation, e.g. "mul(inv(x), x)".
func (t Term) String() string {
	if len(t.Args) == 0 {
		return t.Symbol
	}
	var sb strings.Builder
	sb.WriteString(t.Symbol)
	sb.WriteByte('(')
	for i, a := range t.Args {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(a.String())
	}
	sb.WriteByte(')')
	return sb.String()
}

// Equal reports exact syntactic equality of two terms.
func (t Term) Equal(o Term) bool {
	if t.IsVar != o.IsVar || t.Symbol != o.Symbol || len(t.Args) != len(o.Args) {
		return false
	}
	for i := range t.Args {
		if !t.Args[i].Equal(o.Args[i]) {
			return false
		}
	}
	return true
}

// Size returns the number of AST nodes in t.
func (t Term) Size() int {
	s := 1
	for _, a := range t.Args {
		s += a.Size()
	}
	return s
}

func (t Term) clone() Term {
	if len(t.Args) == 0 {
		return Term{Symbol: t.Symbol, IsVar: t.IsVar}
	}
	ch := make([]Term, len(t.Args))
	for i, a := range t.Args {
		ch[i] = a.clone()
	}
	return Term{Symbol: t.Symbol, IsVar: false, Args: ch}
}

// Equation represents an unoriented algebraic identity LHS = RHS.
type Equation struct {
	LHS string `json:"lhs"`
	RHS string `json:"rhs"`
}

// RewriteRule represents an oriented reduction rule LHS -> RHS.
type RewriteRule struct {
	ID  int    `json:"id"`
	LHS string `json:"lhs"`
	RHS string `json:"rhs"`
}

// WordProblemQuery tests decidability of word equivalence s =_E t via canonical normal forms.
type WordProblemQuery struct {
	LHS         string `json:"lhs"`
	RHS         string `json:"rhs"`
	ExpectEqual bool   `json:"expect_equal"`
}

// WordProblemAnswer reports normal-form evaluation for a WordProblemQuery.
type WordProblemAnswer struct {
	LHS        string `json:"lhs"`
	RHS        string `json:"rhs"`
	LHSNormal  string `json:"lhs_normal"`
	RHSNormal  string `json:"rhs_normal"`
	DecidedEq  bool   `json:"decided_eq"`
	MatchesExp bool   `json:"matches_expected"`
}

// CompleteRequest configures Knuth-Bendix equational completion.
type CompleteRequest struct {
	Ordering       string             `json:"ordering"`        // "lpo" (default) or "kbo"
	Precedence     []string           `json:"precedence"`      // highest-to-lowest symbol precedence, e.g. ["inv", "mul", "e"]
	SymbolWeights  map[string]int     `json:"symbol_weights"`  // optional KBO weights (default 1; unary top-precedence may be 0)
	VarWeight      int                `json:"var_weight"`      // KBO variable weight w0 > 0 (default 1)
	Variables      []string           `json:"variables"`       // explicit variable names (defaults to x,y,z,u,v,w and ?-prefixed)
	Equations      []Equation         `json:"equations"`       // input equational axioms
	WordQueries    []WordProblemQuery `json:"word_queries"`    // optional word-problem queries
	MaxRules       int                `json:"max_rules"`       // completion rule cap (default 128)
	MaxSteps       int                `json:"max_steps"`       // completion iteration cap (default 2000)
	MaxRewriteStep int                `json:"max_rewrite_step"` // normalization step cap (default 1000)
}

// CompleteResult contains the completed canonical TRS, statistics, word-problem answers,
// and Newman's Lemma confluence / termination / interreduction certificates.
type CompleteResult struct {
	Ordering                      string              `json:"ordering"`
	Precedence                    []string            `json:"precedence"`
	InputEquationCount            int                 `json:"input_equation_count"`
	CompletedRuleCount            int                 `json:"completed_rule_count"`
	Rules                         []RewriteRule       `json:"rules"`
	CriticalPairsGenerated        int                 `json:"critical_pairs_generated"`
	CompletionSteps               int                 `json:"completion_steps"`
	FinalCriticalPairsChecked     int                 `json:"final_critical_pairs_checked"`
	FinalCriticalPairsJoinable    int                 `json:"final_critical_pairs_joinable"`
	WordAnswers                   []WordProblemAnswer `json:"word_answers,omitempty"`
	TerminationOrderingVerified   bool                `json:"termination_ordering_verified"`
	AxiomsProvableVerified        bool                `json:"axioms_provable_verified"`
	LocalConfluenceNewmanVerified bool                `json:"local_confluence_newman_verified"`
	InterreducedCanonicalVerified bool                `json:"interreduced_canonical_verified"`
	WordQueriesVerified           bool                `json:"word_queries_verified"`
}

func defaultVarSet(vars []string) map[string]bool {
	m := make(map[string]bool)
	if len(vars) == 0 {
		for _, v := range []string{"x", "y", "z", "u", "v", "w"} {
			m[v] = true
		}
		return m
	}
	for _, v := range vars {
		v = strings.TrimSpace(v)
		if v != "" {
			m[v] = true
		}
	}
	return m
}

func isVarName(sym string, varSet map[string]bool) bool {
	if strings.HasPrefix(sym, "?") {
		return true
	}
	return varSet[sym]
}

// ParseTerm parses an algebraic term expression such as "mul(inv(x), mul(x, y))".
func ParseTerm(src string, varSet map[string]bool) (Term, error) {
	s := strings.TrimSpace(src)
	if s == "" {
		return Term{}, fmt.Errorf("knuthbendix: empty term")
	}
	pos := 0
	skipWS := func() {
		for pos < len(s) && unicode.IsSpace(rune(s[pos])) {
			pos++
		}
	}
	var parseExpr func() (Term, error)
	parseExpr = func() (Term, error) {
		skipWS()
		start := pos
		for pos < len(s) {
			ch := s[pos]
			if ch == '(' || ch == ')' || ch == ',' || unicode.IsSpace(rune(ch)) {
				break
			}
			pos++
		}
		if pos == start {
			return Term{}, fmt.Errorf("knuthbendix: expected identifier at byte %d in %q", pos, src)
		}
		sym := s[start:pos]
		skipWS()
		if pos < len(s) && s[pos] == '(' {
			pos++ // consume '('
			skipWS()
			var args []Term
			if pos < len(s) && s[pos] == ')' {
				pos++
				return Term{Symbol: sym, IsVar: false, Args: nil}, nil
			}
			for {
				arg, err := parseExpr()
				if err != nil {
					return Term{}, err
				}
				args = append(args, arg)
				skipWS()
				if pos >= len(s) {
					return Term{}, fmt.Errorf("knuthbendix: unclosed '(' in %q", src)
				}
				if s[pos] == ')' {
					pos++
					break
				}
				if s[pos] != ',' {
					return Term{}, fmt.Errorf("knuthbendix: expected ',' or ')' at byte %d in %q", pos, src)
				}
				pos++ // consume ','
			}
			return Term{Symbol: sym, IsVar: false, Args: args}, nil
		}
		return Term{Symbol: sym, IsVar: isVarName(sym, varSet)}, nil
	}
	t, err := parseExpr()
	if err != nil {
		return Term{}, err
	}
	skipWS()
	if pos != len(s) {
		return Term{}, fmt.Errorf("knuthbendix: unexpected trailing token %q in %q", s[pos:], src)
	}
	return t, nil
}

type subst map[string]Term

func applySubst(t Term, sigma subst) Term {
	if t.IsVar {
		if rep, ok := sigma[t.Symbol]; ok {
			return rep.clone()
		}
		return t.clone()
	}
	if len(t.Args) == 0 {
		return t.clone()
	}
	args := make([]Term, len(t.Args))
	for i, a := range t.Args {
		args[i] = applySubst(a, sigma)
	}
	return Term{Symbol: t.Symbol, IsVar: false, Args: args}
}

func occurs(varName string, t Term) bool {
	if t.IsVar {
		return t.Symbol == varName
	}
	for _, a := range t.Args {
		if occurs(varName, a) {
			return true
		}
	}
	return false
}

// Unify computes the Most General Unifier (MGU) of t1 and t2 using Robinson/Martelli-Montanari
// syntactic unification with occurs check.
func Unify(t1, t2 Term) (map[string]Term, bool) {
	sigma := make(subst)
	type pair struct{ a, b Term }
	work := []pair{{t1, t2}}

	bind := func(v string, term Term) bool {
		if occurs(v, term) {
			return false
		}
		single := subst{v: term}
		for k, existing := range sigma {
			sigma[k] = applySubst(existing, single)
		}
		sigma[v] = term.clone()
		for i := range work {
			work[i].a = applySubst(work[i].a, single)
			work[i].b = applySubst(work[i].b, single)
		}
		return true
	}

	for len(work) > 0 {
		p := work[len(work)-1]
		work = work[:len(work)-1]
		a := applySubst(p.a, sigma)
		b := applySubst(p.b, sigma)
		if a.Equal(b) {
			continue
		}
		if a.IsVar {
			if !bind(a.Symbol, b) {
				return nil, false
			}
			continue
		}
		if b.IsVar {
			if !bind(b.Symbol, a) {
				return nil, false
			}
			continue
		}
		if a.Symbol != b.Symbol || len(a.Args) != len(b.Args) {
			return nil, false
		}
		for i := len(a.Args) - 1; i >= 0; i-- {
			work = append(work, pair{a.Args[i], b.Args[i]})
		}
	}
	return sigma, true
}

// matchOneWay finds sigma such that sigma(pat) == target (variables in target are treated as constants).
func matchOneWay(pat, target Term, sigma subst) bool {
	if pat.IsVar {
		if bound, ok := sigma[pat.Symbol]; ok {
			return bound.Equal(target)
		}
		sigma[pat.Symbol] = target.clone()
		return true
	}
	if target.IsVar || pat.Symbol != target.Symbol || len(pat.Args) != len(target.Args) {
		return false
	}
	for i := range pat.Args {
		if !matchOneWay(pat.Args[i], target.Args[i], sigma) {
			return false
		}
	}
	return true
}

func collectVarCounts(t Term, counts map[string]int) {
	if t.IsVar {
		counts[t.Symbol]++
		return
	}
	for _, a := range t.Args {
		collectVarCounts(a, counts)
	}
}

func collectFuncSymbols(t Term, syms map[string]int) {
	if t.IsVar {
		return
	}
	if prev, ok := syms[t.Symbol]; !ok || len(t.Args) > prev {
		syms[t.Symbol] = len(t.Args)
	}
	for _, a := range t.Args {
		collectFuncSymbols(a, syms)
	}
}

type orderSpec struct {
	mode       string // "lpo" or "kbo"
	precRank   map[string]int
	topSym     string
	weights    map[string]int
	varWeight  int
}

func (o *orderSpec) precGreater(f, g string) bool {
	if f == g {
		return false
	}
	rf, okF := o.precRank[f]
	rg, okG := o.precRank[g]
	if okF && okG {
		return rf < rg // lower index = higher precedence
	}
	if okF != okG {
		return okF
	}
	return f > g
}

func subtermOrEq(s, t Term) bool {
	if s.Equal(t) {
		return true
	}
	for _, a := range s.Args {
		if subtermOrEq(a, t) {
			return true
		}
	}
	return false
}

func (o *orderSpec) lpoGreater(s, t Term) bool {
	if t.IsVar {
		return !s.Equal(t) && occurs(t.Symbol, s)
	}
	if s.IsVar {
		return false
	}
	// Clause 1: some si >=_LPO t
	for _, si := range s.Args {
		if si.Equal(t) || o.lpoGreater(si, t) {
			return true
		}
	}
	// Clause 2: f >_prec g and s >_LPO tj for all j
	if o.precGreater(s.Symbol, t.Symbol) {
		for _, tj := range t.Args {
			if !o.lpoGreater(s, tj) {
				return false
			}
		}
		return true
	}
	// Clause 3: same symbol, lexicographic arg comparison + dominance over remaining tj
	if s.Symbol == t.Symbol && len(s.Args) == len(t.Args) {
		diff := -1
		for i := range s.Args {
			if !s.Args[i].Equal(t.Args[i]) {
				diff = i
				break
			}
		}
		if diff < 0 || !o.lpoGreater(s.Args[diff], t.Args[diff]) {
			return false
		}
		for j := diff + 1; j < len(t.Args); j++ {
			if !o.lpoGreater(s, t.Args[j]) {
				return false
			}
		}
		return true
	}
	return false
}

func (o *orderSpec) termWeight(t Term) int {
	if t.IsVar {
		return o.varWeight
	}
	w, ok := o.weights[t.Symbol]
	if !ok {
		w = 1
	}
	for _, a := range t.Args {
		w += o.termWeight(a)
	}
	return w
}

func isUnaryChainOver(s, target Term, unarySym string) bool {
	cur := s
	steps := 0
	for !cur.IsVar && cur.Symbol == unarySym && len(cur.Args) == 1 {
		cur = cur.Args[0]
		steps++
		if cur.Equal(target) && steps >= 1 {
			return true
		}
	}
	return false
}

func (o *orderSpec) kboGreater(s, t Term) bool {
	vs := make(map[string]int)
	vt := make(map[string]int)
	collectVarCounts(s, vs)
	collectVarCounts(t, vt)
	for v, cntT := range vt {
		if vs[v] < cntT {
			return false
		}
	}
	ws := o.termWeight(s)
	wt := o.termWeight(t)
	if ws > wt {
		return true
	}
	if ws < wt {
		return false
	}
	// Equal weight tie-breakers (Knuth & Bendix 1970):
	if t.IsVar {
		return o.topSym != "" && o.weights[o.topSym] == 0 && isUnaryChainOver(s, t, o.topSym)
	}
	if s.IsVar {
		return false
	}
	if o.precGreater(s.Symbol, t.Symbol) {
		return true
	}
	if s.Symbol == t.Symbol && len(s.Args) == len(t.Args) {
		for i := range s.Args {
			if !s.Args[i].Equal(t.Args[i]) {
				return o.kboGreater(s.Args[i], t.Args[i])
			}
		}
	}
	return false
}

func (o *orderSpec) greater(s, t Term) bool {
	// Safety guard: rewrite rule LHS -> RHS must never introduce unbound variables on RHS
	vs := make(map[string]int)
	vt := make(map[string]int)
	collectVarCounts(s, vs)
	collectVarCounts(t, vt)
	for v := range vt {
		if vs[v] == 0 {
			return false
		}
	}
	if o.mode == "kbo" {
		return o.kboGreater(s, t)
	}
	return o.lpoGreater(s, t)
}

type internalRule struct {
	id  int
	lhs Term
	rhs Term
}

func renameVars(t Term, suffix string) Term {
	if t.IsVar {
		return Term{Symbol: t.Symbol + suffix, IsVar: true}
	}
	if len(t.Args) == 0 {
		return t.clone()
	}
	args := make([]Term, len(t.Args))
	for i, a := range t.Args {
		args[i] = renameVars(a, suffix)
	}
	return Term{Symbol: t.Symbol, IsVar: false, Args: args}
}

var canonVarPalette = []string{"x", "y", "z", "u", "v", "w"}

func canonicalizeRuleVars(lhs, rhs Term) (Term, Term) {
	mapping := make(map[string]string)
	nextIdx := 0
	var mapTerm func(Term) Term
	mapTerm = func(t Term) Term {
		if t.IsVar {
			name, ok := mapping[t.Symbol]
			if !ok {
				if nextIdx < len(canonVarPalette) {
					name = canonVarPalette[nextIdx]
				} else {
					name = fmt.Sprintf("x%d", nextIdx)
				}
				nextIdx++
				mapping[t.Symbol] = name
			}
			return Term{Symbol: name, IsVar: true}
		}
		if len(t.Args) == 0 {
			return t.clone()
		}
		args := make([]Term, len(t.Args))
		for i, a := range t.Args {
			args[i] = mapTerm(a)
		}
		return Term{Symbol: t.Symbol, IsVar: false, Args: args}
	}
	return mapTerm(lhs), mapTerm(rhs)
}

func stepRewrite(t Term, rules []internalRule) (Term, bool) {
	// Innermost (bottom-up) reduction step
	for i, a := range t.Args {
		if redA, ok := stepRewrite(a, rules); ok {
			out := t.clone()
			out.Args[i] = redA
			return out, true
		}
	}
	if !t.IsVar {
		for _, r := range rules {
			sigma := make(subst)
			if matchOneWay(r.lhs, t, sigma) {
				return applySubst(r.rhs, sigma), true
			}
		}
	}
	return t, false
}

func normalizeTerm(t Term, rules []internalRule, maxSteps int) Term {
	cur := t.clone()
	for step := 0; step < maxSteps; step++ {
		next, changed := stepRewrite(cur, rules)
		if !changed {
			return cur
		}
		cur = next
	}
	return cur
}

type termPair struct {
	a, b Term
}

// criticalPairsBetween enumerates all overlaps where r2's LHS unifies with a non-variable subterm of r1's LHS.
func criticalPairsBetween(r1, r2 internalRule) []termPair {
	l1 := renameVars(r1.lhs, "_1")
	d1 := renameVars(r1.rhs, "_1")
	l2 := renameVars(r2.lhs, "_2")
	d2 := renameVars(r2.rhs, "_2")

	var out []termPair
	var visit func(cur Term, atRoot bool, rebuild func(Term) Term)
	visit = func(cur Term, atRoot bool, rebuild func(Term) Term) {
		if cur.IsVar {
			return
		}
		if !(atRoot && r1.id == r2.id) {
			if sigma, ok := Unify(cur, l2); ok {
				cpLeft := applySubst(rebuild(d2), sigma)
				cpRight := applySubst(d1, sigma)
				if !cpLeft.Equal(cpRight) {
					out = append(out, termPair{cpLeft, cpRight})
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

// RewriteToNormalForm parses expr and rewrites it to normal form using a slice of RewriteRule.
func RewriteToNormalForm(expr string, rules []RewriteRule, variables []string, maxSteps int) (string, error) {
	if maxSteps <= 0 {
		maxSteps = 1000
	}
	vset := defaultVarSet(variables)
	t, err := ParseTerm(expr, vset)
	if err != nil {
		return "", err
	}
	ir := make([]internalRule, 0, len(rules))
	for _, r := range rules {
		lhs, err := ParseTerm(r.LHS, vset)
		if err != nil {
			return "", err
		}
		rhs, err := ParseTerm(r.RHS, vset)
		if err != nil {
			return "", err
		}
		ir = append(ir, internalRule{id: r.ID, lhs: lhs, rhs: rhs})
	}
	return normalizeTerm(t, ir, maxSteps).String(), nil
}

// Complete runs Huet's interreduced Knuth-Bendix completion algorithm on req.Equations
// and verifies termination, axiom provability, Newman's Lemma confluence, and word-problem queries.
func Complete(req CompleteRequest) (CompleteResult, error) {
	if len(req.Equations) == 0 {
		return CompleteResult{}, fmt.Errorf("knuthbendix: at least one equation is required")
	}
	mode := strings.ToLower(strings.TrimSpace(req.Ordering))
	if mode == "" {
		mode = "lpo"
	}
	if mode != "lpo" && mode != "kbo" {
		return CompleteResult{}, fmt.Errorf("knuthbendix: unsupported ordering %q (expected \"lpo\" or \"kbo\")", req.Ordering)
	}

	maxRules := req.MaxRules
	if maxRules <= 0 {
		maxRules = 128
	}
	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 2000
	}
	maxRewrite := req.MaxRewriteStep
	if maxRewrite <= 0 {
		maxRewrite = 1000
	}

	vset := defaultVarSet(req.Variables)
	parsedEqs := make([]termPair, 0, len(req.Equations))
	funcArity := make(map[string]int)

	for i, eq := range req.Equations {
		lhs, err := ParseTerm(eq.LHS, vset)
		if err != nil {
			return CompleteResult{}, fmt.Errorf("equation %d LHS: %w", i, err)
		}
		rhs, err := ParseTerm(eq.RHS, vset)
		if err != nil {
			return CompleteResult{}, fmt.Errorf("equation %d RHS: %w", i, err)
		}
		collectFuncSymbols(lhs, funcArity)
		collectFuncSymbols(rhs, funcArity)
		parsedEqs = append(parsedEqs, termPair{lhs, rhs})
	}

	prec := make([]string, 0, len(req.Precedence)+len(funcArity))
	seenPrec := make(map[string]bool)
	for _, s := range req.Precedence {
		s = strings.TrimSpace(s)
		if s != "" && !seenPrec[s] {
			seenPrec[s] = true
			prec = append(prec, s)
		}
	}
	// Add any remaining discovered function/constant symbols sorted higher-arity first, then reverse-alpha
	var extraSyms []string
	for s := range funcArity {
		if !seenPrec[s] {
			extraSyms = append(extraSyms, s)
		}
	}
	sort.Slice(extraSyms, func(i, j int) bool {
		if funcArity[extraSyms[i]] != funcArity[extraSyms[j]] {
			return funcArity[extraSyms[i]] > funcArity[extraSyms[j]]
		}
		return extraSyms[i] < extraSyms[j]
	})
	prec = append(prec, extraSyms...)

	precRank := make(map[string]int, len(prec))
	for i, s := range prec {
		precRank[s] = i
	}

	varWeight := req.VarWeight
	if varWeight <= 0 {
		varWeight = 1
	}
	weights := make(map[string]int, len(prec))
	for _, s := range prec {
		weights[s] = 1
	}
	// Default Knuth-Bendix (1970) convenience: if KBO is requested without explicit weights and
	// the highest-precedence symbol is unary (e.g. group inverse `inv`), give it weight 0.
	if mode == "kbo" && len(req.SymbolWeights) == 0 && len(prec) > 0 && funcArity[prec[0]] == 1 {
		weights[prec[0]] = 0
	}
	for k, w := range req.SymbolWeights {
		if w < 0 {
			return CompleteResult{}, fmt.Errorf("knuthbendix: negative KBO weight %d for symbol %q", w, k)
		}
		weights[k] = w
	}
	// Validate KBO admissibility conditions
	topSym := ""
	if len(prec) > 0 {
		topSym = prec[0]
	}
	if mode == "kbo" {
		for sym, ar := range funcArity {
			w := weights[sym]
			if ar == 0 && w < varWeight {
				return CompleteResult{}, fmt.Errorf("knuthbendix: KBO constant %q weight %d must be >= var_weight %d", sym, w, varWeight)
			}
			if w == 0 && (ar != 1 || sym != topSym) {
				return CompleteResult{}, fmt.Errorf("knuthbendix: KBO weight 0 is permitted only for a unary highest-precedence symbol (got %q arity %d)", sym, ar)
			}
		}
	}

	ord := &orderSpec{
		mode:      mode,
		precRank:  precRank,
		topSym:    topSym,
		weights:   weights,
		varWeight: varWeight,
	}

	queue := make([]termPair, len(parsedEqs))
	copy(queue, parsedEqs)

	var active []internalRule
	nextRuleID := 1
	processed := make(map[[2]int]bool)
	cpGenerated := 0
	steps := 0

	for steps < maxSteps {
		// Phase 1: Orient and interreduce equations in queue
		progressed := false
		for len(queue) > 0 && steps < maxSteps {
			steps++
			// Pick smallest equation in queue (fairness / Huet size heuristic)
			bestIdx := -1
			bestSize := 0
			var orientedL, orientedR Term
			newQueue := make([]termPair, 0, len(queue))

			for _, eq := range queue {
				s := normalizeTerm(eq.a, active, maxRewrite)
				t := normalizeTerm(eq.b, active, maxRewrite)
				if s.Equal(t) {
					progressed = true
					continue
				}
				idx := len(newQueue)
				newQueue = append(newQueue, termPair{s, t})
				sz := s.Size() + t.Size()
				if ord.greater(s, t) {
					if bestIdx < 0 || sz < bestSize {
						bestIdx = idx
						bestSize = sz
						orientedL, orientedR = s, t
					}
				} else if ord.greater(t, s) {
					if bestIdx < 0 || sz < bestSize {
						bestIdx = idx
						bestSize = sz
						orientedL, orientedR = t, s
					}
				}
			}
			queue = newQueue
			if len(queue) == 0 {
				break
			}
			if bestIdx < 0 {
				// None of the remaining simplified equations in queue can currently be oriented
				break
			}

			// Remove bestIdx from queue
			queue = append(queue[:bestIdx], queue[bestIdx+1:]...)
			progressed = true

			lhs, rhs := canonicalizeRuleVars(orientedL, orientedR)
			newRule := internalRule{id: nextRuleID, lhs: lhs, rhs: rhs}
			nextRuleID++

			// Interreduce existing rules using newRule (Collapse + Compose)
			singleNew := []internalRule{newRule}
			kept := make([]internalRule, 0, len(active)+1)
			for _, old := range active {
				if redL, changed := stepRewrite(old.lhs, singleNew); changed {
					// Collapse: old rule's LHS is reducible by newRule
					queue = append(queue, termPair{redL, old.rhs})
					continue
				}
				kept = append(kept, old)
			}
			keptWithNew := append(kept, newRule)
			for i := range keptWithNew {
				keptWithNew[i].rhs = normalizeTerm(keptWithNew[i].rhs, keptWithNew, maxRewrite)
				keptWithNew[i].lhs, keptWithNew[i].rhs = canonicalizeRuleVars(keptWithNew[i].lhs, keptWithNew[i].rhs)
			}
			active = keptWithNew
			if len(active) > maxRules {
				return CompleteResult{}, fmt.Errorf("knuthbendix: rule limit (%d) exceeded before convergence", maxRules)
			}
		}

		// Phase 2: Deduce critical pairs from smallest unprocessed rule pair (r1, r2)
		bestI, bestJ := -1, -1
		bestPairWeight := 0
		for i := range active {
			for j := range active {
				key := [2]int{active[i].id, active[j].id}
				if processed[key] {
					continue
				}
				pw := active[i].lhs.Size() + active[j].lhs.Size()
				if bestI < 0 || pw < bestPairWeight {
					bestI, bestJ = i, j
					bestPairWeight = pw
				}
			}
		}

		if bestI < 0 {
			if len(queue) > 0 {
				return CompleteResult{}, fmt.Errorf("knuthbendix: unorientable equation %s = %s under %s", queue[0].a, queue[0].b, mode)
			}
			break
		}

		r1, r2 := active[bestI], active[bestJ]
		processed[[2]int{r1.id, r2.id}] = true
		cps := criticalPairsBetween(r1, r2)
		cpGenerated += len(cps)
		for _, cp := range cps {
			na := normalizeTerm(cp.a, active, maxRewrite)
			nb := normalizeTerm(cp.b, active, maxRewrite)
			if !na.Equal(nb) {
				queue = append(queue, termPair{na, nb})
				progressed = true
			}
		}
		if !progressed && len(queue) > 0 {
			// Continue deducing remaining unprocessed pairs before declaring unorientable failure
			continue
		}
	}

	if len(queue) > 0 {
		return CompleteResult{}, fmt.Errorf("knuthbendix: completion did not converge within %d steps (remaining equation: %s = %s)", maxSteps, queue[0].a, queue[0].b)
	}

	// Sort completed rules deterministically by LHS size then lexicographic string
	sort.Slice(active, func(i, j int) bool {
		if active[i].lhs.Size() != active[j].lhs.Size() {
			return active[i].lhs.Size() < active[j].lhs.Size()
		}
		return active[i].lhs.String() < active[j].lhs.String()
	})
	outRules := make([]RewriteRule, len(active))
	for i := range active {
		active[i].id = i + 1
		outRules[i] = RewriteRule{
			ID:  i + 1,
			LHS: active[i].lhs.String(),
			RHS: active[i].rhs.String(),
		}
	}

	// Certificate 1: Termination ordering l_i > r_i
	termOK := true
	for _, r := range active {
		if !ord.greater(r.lhs, r.rhs) {
			termOK = false
			break
		}
	}

	// Certificate 2: All input equations reduce to identical canonical normal forms
	axiomsOK := true
	for _, eq := range parsedEqs {
		nl := normalizeTerm(eq.a, active, maxRewrite)
		nr := normalizeTerm(eq.b, active, maxRewrite)
		if !nl.Equal(nr) {
			axiomsOK = false
			break
		}
	}

	// Certificate 3: Newman's Lemma — exhaustive critical-pair joinability across completed rules
	finalCPChecked := 0
	finalCPJoinable := 0
	for i := range active {
		for j := range active {
			cps := criticalPairsBetween(active[i], active[j])
			for _, cp := range cps {
				finalCPChecked++
				nl := normalizeTerm(cp.a, active, maxRewrite)
				nr := normalizeTerm(cp.b, active, maxRewrite)
				if nl.Equal(nr) {
					finalCPJoinable++
				}
			}
		}
	}
	newmanOK := finalCPChecked == finalCPJoinable

	// Certificate 4: Huet interreduction — each RHS is normal and each LHS is irreducible by all other rules
	interreducedOK := true
	for i, r := range active {
		if _, changed := stepRewrite(r.rhs, active); changed {
			interreducedOK = false
			break
		}
		others := make([]internalRule, 0, len(active)-1)
		for j := range active {
			if j != i {
				others = append(others, active[j])
			}
		}
		if _, changed := stepRewrite(r.lhs, others); changed {
			interreducedOK = false
			break
		}
	}

	// Certificate 5: Word-problem decision queries
	answers := make([]WordProblemAnswer, 0, len(req.WordQueries))
	queriesOK := true
	for _, q := range req.WordQueries {
		ql, err := ParseTerm(q.LHS, vset)
		if err != nil {
			return CompleteResult{}, fmt.Errorf("word query LHS %q: %w", q.LHS, err)
		}
		qr, err := ParseTerm(q.RHS, vset)
		if err != nil {
			return CompleteResult{}, fmt.Errorf("word query RHS %q: %w", q.RHS, err)
		}
		nl := normalizeTerm(ql, active, maxRewrite)
		nr := normalizeTerm(qr, active, maxRewrite)
		eq := nl.Equal(nr)
		match := eq == q.ExpectEqual
		if !match {
			queriesOK = false
		}
		answers = append(answers, WordProblemAnswer{
			LHS:        q.LHS,
			RHS:        q.RHS,
			LHSNormal:  nl.String(),
			RHSNormal:  nr.String(),
			DecidedEq:  eq,
			MatchesExp: match,
		})
	}

	return CompleteResult{
		Ordering:                      mode,
		Precedence:                    prec,
		InputEquationCount:            len(req.Equations),
		CompletedRuleCount:            len(outRules),
		Rules:                         outRules,
		CriticalPairsGenerated:        cpGenerated,
		CompletionSteps:               steps,
		FinalCriticalPairsChecked:     finalCPChecked,
		FinalCriticalPairsJoinable:    finalCPJoinable,
		WordAnswers:                   answers,
		TerminationOrderingVerified:   termOK,
		AxiomsProvableVerified:        axiomsOK,
		LocalConfluenceNewmanVerified: newmanOK,
		InterreducedCanonicalVerified: interreducedOK,
		WordQueriesVerified:           queriesOK,
	}, nil
}

// BuildGroupTheoryCompletionBenchmark constructs the classic Knuth & Bendix (1970) 3-axiom
// free group completion problem (left identity, left inverse, associativity), which completes
// into the canonical 10-rule convergent group TRS and decides non-trivial group identities.
func BuildGroupTheoryCompletionBenchmark() CompleteRequest {
	return CompleteRequest{
		Ordering:   "lpo",
		Precedence: []string{"inv", "mul", "e", "a", "b", "c"},
		Variables:  []string{"x", "y", "z"},
		Equations: []Equation{
			{LHS: "mul(e, x)", RHS: "x"},
			{LHS: "mul(inv(x), x)", RHS: "e"},
			{LHS: "mul(mul(x, y), z)", RHS: "mul(x, mul(y, z))"},
		},
		WordQueries: []WordProblemQuery{
			{LHS: "inv(mul(a, b))", RHS: "mul(inv(b), inv(a))", ExpectEqual: true},
			{LHS: "mul(a, inv(a))", RHS: "e", ExpectEqual: true},
			{LHS: "inv(inv(mul(a, e)))", RHS: "a", ExpectEqual: true},
			{LHS: "mul(a, b)", RHS: "mul(b, a)", ExpectEqual: false},
		},
	}
}
