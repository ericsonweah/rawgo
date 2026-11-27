// Package pdr implements Aaron R. Bradley's IC3 / Een-Mishchenko-Brayton Property-Directed
// Reachability (PDR) SAT-based symbolic transition-system safety model checker with Tseitin
// circuit compilation, MIC inductive clause generalization, monotone frame propagation, and
// independent inductive-invariant & counterexample-trace verifiers using 100% Go stdlib.
package pdr

import (
	"container/heap"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

var (
	// ErrInvalidSystem indicates missing state variables, malformed expressions, or invalid transition specs.
	ErrInvalidSystem = errors.New("pdr: invalid symbolic transition system specification")
	// ErrFrameBoundReached indicates IC3/PDR reached MaxFrames without converging or finding a counterexample.
	ErrFrameBoundReached = errors.New("pdr: maximum frame bound reached before fixpoint or counterexample")
)

// SystemSpec defines a finite-state symbolic synchronous transition system S = <X, U, Init(X), Trans(X,U,X'), Safety(X)>.
type SystemSpec struct {
	Name           string            `json:"name,omitempty"`
	StateVars      []string          `json:"state_vars"`
	InputVars      []string          `json:"input_vars,omitempty"`
	InitExpr       string            `json:"init_expr"`        // Boolean formula over StateVars
	NextStateExprs map[string]string `json:"next_state_exprs"` // stateVar -> Boolean formula over StateVars U InputVars
	SafetyExpr     string            `json:"safety_expr"`      // P(X) over StateVars
	MaxFrames      int               `json:"max_frames,omitempty"`
}

// TraceStep captures one concrete cycle in a falsifying counterexample trace.
type TraceStep struct {
	Cycle  int             `json:"cycle"`
	States map[string]bool `json:"states"`
	Inputs map[string]bool `json:"inputs,omitempty"`
}

// ProveResult summarizes IC3/PDR symbolic safety verification, synthesized inductive invariant clauses,
// or a concrete step-by-step counterexample trace with formal SAT certificates.
type ProveResult struct {
	SystemName               string      `json:"system_name,omitempty"`
	NumStateVars             int         `json:"num_state_vars"`
	NumInputVars             int         `json:"num_input_vars"`
	Safe                     bool        `json:"safe"`
	PropertyAloneInductive   bool        `json:"property_alone_inductive"`
	FramesExplored           int         `json:"frames_explored"`
	InvariantFrameIndex      int         `json:"invariant_frame_index,omitempty"`
	SATCalls                 int         `json:"sat_calls"`
	BlockedCubes             int         `json:"blocked_cubes"`
	InductiveInvariantClauses [][]int    `json:"inductive_invariant_clauses,omitempty"`
	InvariantReadable        []string    `json:"invariant_readable,omitempty"`
	Counterexample           []TraceStep `json:"counterexample,omitempty"`
	InitiationVerified       bool        `json:"initiation_verified"`
	ConsecutionVerified      bool        `json:"consecution_verified"`
	SafetyEntailmentVerified bool        `json:"safety_entailment_verified"`
	CounterexampleVerified   bool        `json:"counterexample_verified"`
}

// --- Boolean AST & Tseitin CNF Compiler ---

type exprKind int

const (
	ekConst exprKind = iota
	ekVar
	ekNot
	ekAnd
	ekOr
	ekXor
	ekImp
	ekIff
)

type boolExpr struct {
	kind exprKind
	val  bool
	name string
	l, r *boolExpr
}

type exprParser struct {
	src string
	pos int
}

func parseBoolExpr(s string) (*boolExpr, error) {
	p := &exprParser{src: s}
	e, err := p.parseIff()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.src) {
		return nil, fmt.Errorf("%w: unexpected trailing input %q", ErrInvalidSystem, p.src[p.pos:])
	}
	return e, nil
}

func (p *exprParser) skipWS() {
	for p.pos < len(p.src) && unicode.IsSpace(rune(p.src[p.pos])) {
		p.pos++
	}
}

func (p *exprParser) match(tok string) bool {
	p.skipWS()
	if strings.HasPrefix(p.src[p.pos:], tok) {
		p.pos += len(tok)
		return true
	}
	return false
}

func (p *exprParser) parseIff() (*boolExpr, error) {
	left, err := p.parseImp()
	if err != nil {
		return nil, err
	}
	for p.match("<->") {
		right, err := p.parseImp()
		if err != nil {
			return nil, err
		}
		left = &boolExpr{kind: ekIff, l: left, r: right}
	}
	return left, nil
}

func (p *exprParser) parseImp() (*boolExpr, error) {
	left, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.match("->") {
		right, err := p.parseImp()
		if err != nil {
			return nil, err
		}
		return &boolExpr{kind: ekImp, l: left, r: right}, nil
	}
	return left, nil
}

func (p *exprParser) parseOr() (*boolExpr, error) {
	left, err := p.parseXor()
	if err != nil {
		return nil, err
	}
	for p.match("||") || p.match("|") {
		right, err := p.parseXor()
		if err != nil {
			return nil, err
		}
		left = &boolExpr{kind: ekOr, l: left, r: right}
	}
	return left, nil
}

func (p *exprParser) parseXor() (*boolExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.match("^") {
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &boolExpr{kind: ekXor, l: left, r: right}
	}
	return left, nil
}

func (p *exprParser) parseAnd() (*boolExpr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		p.skipWS()
		if p.match("&&") || p.match("&") {
			right, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			left = &boolExpr{kind: ekAnd, l: left, r: right}
		} else {
			break
		}
	}
	return left, nil
}

func (p *exprParser) parseUnary() (*boolExpr, error) {
	p.skipWS()
	if p.match("!") || p.match("~") {
		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &boolExpr{kind: ekNot, l: sub}, nil
	}
	if p.match("(") {
		sub, err := p.parseIff()
		if err != nil {
			return nil, err
		}
		if !p.match(")") {
			return nil, fmt.Errorf("%w: missing ')'", ErrInvalidSystem)
		}
		return sub, nil
	}
	p.skipWS()
	start := p.pos
	for p.pos < len(p.src) {
		r := rune(p.src[p.pos])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			p.pos++
		} else {
			break
		}
	}
	if start == p.pos {
		return nil, fmt.Errorf("%w: expected identifier or constant at pos %d", ErrInvalidSystem, p.pos)
	}
	tok := p.src[start:p.pos]
	switch strings.ToLower(tok) {
	case "1", "true":
		return &boolExpr{kind: ekConst, val: true}, nil
	case "0", "false":
		return &boolExpr{kind: ekConst, val: false}, nil
	default:
		return &boolExpr{kind: ekVar, name: tok}, nil
	}
}

func evalBoolExpr(e *boolExpr, env map[string]bool) (bool, error) {
	switch e.kind {
	case ekConst:
		return e.val, nil
	case ekVar:
		v, ok := env[e.name]
		if !ok {
			return false, fmt.Errorf("%w: unknown variable %q", ErrInvalidSystem, e.name)
		}
		return v, nil
	case ekNot:
		v, err := evalBoolExpr(e.l, env)
		return !v, err
	case ekAnd:
		lv, err := evalBoolExpr(e.l, env)
		if err != nil || !lv {
			return false, err
		}
		return evalBoolExpr(e.r, env)
	case ekOr:
		lv, err := evalBoolExpr(e.l, env)
		if err != nil {
			return false, err
		}
		if lv {
			return true, nil
		}
		return evalBoolExpr(e.r, env)
	case ekXor:
		lv, err := evalBoolExpr(e.l, env)
		if err != nil {
			return false, err
		}
		rv, err := evalBoolExpr(e.r, env)
		return lv != rv, err
	case ekImp:
		lv, err := evalBoolExpr(e.l, env)
		if err != nil {
			return false, err
		}
		if !lv {
			return true, nil
		}
		return evalBoolExpr(e.r, env)
	case ekIff:
		lv, err := evalBoolExpr(e.l, env)
		if err != nil {
			return false, err
		}
		rv, err := evalBoolExpr(e.r, env)
		return lv == rv, err
	default:
		return false, ErrInvalidSystem
	}
}

type tseitinBuilder struct {
	nextVar  int
	clauses  [][]int
	memo     map[[3]int]int
	trueVar  int
	falseVar int
}

func (tb *tseitinBuilder) resetMemo() {
	tb.memo = nil
	tb.trueVar = 0
	tb.falseVar = 0
}

func (tb *tseitinBuilder) allocVar() int {
	v := tb.nextVar
	tb.nextVar++
	return v
}

func (tb *tseitinBuilder) constLit(val bool) int {
	if val {
		if tb.trueVar == 0 {
			tb.trueVar = tb.allocVar()
			tb.addClause(tb.trueVar)
		}
		return tb.trueVar
	}
	if tb.falseVar == 0 {
		tb.falseVar = tb.allocVar()
		tb.addClause(-tb.falseVar)
	}
	return tb.falseVar
}

func (tb *tseitinBuilder) addClause(lits ...int) {
	cp := make([]int, len(lits))
	copy(cp, lits)
	tb.clauses = append(tb.clauses, cp)
}

func (tb *tseitinBuilder) encode(e *boolExpr, varMap map[string]int) (int, error) {
	if tb.memo == nil {
		tb.memo = make(map[[3]int]int, 64)
	}
	switch e.kind {
	case ekConst:
		return tb.constLit(e.val), nil
	case ekVar:
		id, ok := varMap[e.name]
		if !ok {
			return 0, fmt.Errorf("%w: unknown variable %q", ErrInvalidSystem, e.name)
		}
		return id, nil
	case ekNot:
		sub, err := tb.encode(e.l, varMap)
		if err != nil {
			return 0, err
		}
		if tb.trueVar != 0 && sub == tb.trueVar {
			return tb.constLit(false), nil
		}
		if tb.falseVar != 0 && sub == tb.falseVar {
			return tb.constLit(true), nil
		}
		return -sub, nil
	case ekAnd:
		a, err := tb.encode(e.l, varMap)
		if err != nil {
			return 0, err
		}
		b, err := tb.encode(e.r, varMap)
		if err != nil {
			return 0, err
		}
		if (tb.falseVar != 0 && (a == tb.falseVar || b == tb.falseVar)) || a == -b {
			return tb.constLit(false), nil
		}
		if tb.trueVar != 0 && a == tb.trueVar {
			return b, nil
		}
		if tb.trueVar != 0 && b == tb.trueVar {
			return a, nil
		}
		if a == b {
			return a, nil
		}
		if a > b {
			a, b = b, a
		}
		key := [3]int{int(ekAnd), a, b}
		if z, ok := tb.memo[key]; ok {
			return z, nil
		}
		z := tb.allocVar()
		// z <-> (a & b)
		tb.addClause(-z, a)
		tb.addClause(-z, b)
		tb.addClause(z, -a, -b)
		tb.memo[key] = z
		return z, nil
	case ekOr:
		a, err := tb.encode(e.l, varMap)
		if err != nil {
			return 0, err
		}
		b, err := tb.encode(e.r, varMap)
		if err != nil {
			return 0, err
		}
		if (tb.trueVar != 0 && (a == tb.trueVar || b == tb.trueVar)) || a == -b {
			return tb.constLit(true), nil
		}
		if tb.falseVar != 0 && a == tb.falseVar {
			return b, nil
		}
		if tb.falseVar != 0 && b == tb.falseVar {
			return a, nil
		}
		if a == b {
			return a, nil
		}
		if a > b {
			a, b = b, a
		}
		key := [3]int{int(ekOr), a, b}
		if z, ok := tb.memo[key]; ok {
			return z, nil
		}
		z := tb.allocVar()
		// z <-> (a | b)
		tb.addClause(z, -a)
		tb.addClause(z, -b)
		tb.addClause(-z, a, b)
		tb.memo[key] = z
		return z, nil
	case ekXor:
		a, err := tb.encode(e.l, varMap)
		if err != nil {
			return 0, err
		}
		b, err := tb.encode(e.r, varMap)
		if err != nil {
			return 0, err
		}
		if a == b {
			return tb.constLit(false), nil
		}
		if a == -b {
			return tb.constLit(true), nil
		}
		if a > b {
			a, b = b, a
		}
		key := [3]int{int(ekXor), a, b}
		if z, ok := tb.memo[key]; ok {
			return z, nil
		}
		z := tb.allocVar()
		tb.addClause(-z, -a, -b)
		tb.addClause(-z, a, b)
		tb.addClause(z, -a, b)
		tb.addClause(z, a, -b)
		tb.memo[key] = z
		return z, nil
	case ekImp:
		a, err := tb.encode(e.l, varMap)
		if err != nil {
			return 0, err
		}
		b, err := tb.encode(e.r, varMap)
		if err != nil {
			return 0, err
		}
		key := [3]int{int(ekImp), a, b}
		if z, ok := tb.memo[key]; ok {
			return z, nil
		}
		z := tb.allocVar()
		// z <-> (!a | b)
		tb.addClause(z, a)
		tb.addClause(z, -b)
		tb.addClause(-z, -a, b)
		tb.memo[key] = z
		return z, nil
	case ekIff:
		a, err := tb.encode(e.l, varMap)
		if err != nil {
			return 0, err
		}
		b, err := tb.encode(e.r, varMap)
		if err != nil {
			return 0, err
		}
		if a == b {
			return tb.constLit(true), nil
		}
		if a == -b {
			return tb.constLit(false), nil
		}
		if a > b {
			a, b = b, a
		}
		key := [3]int{int(ekIff), a, b}
		if z, ok := tb.memo[key]; ok {
			return z, nil
		}
		z := tb.allocVar()
		tb.addClause(-z, -a, b)
		tb.addClause(-z, a, -b)
		tb.addClause(z, a, b)
		tb.addClause(z, -a, -b)
		tb.memo[key] = z
		return z, nil
	default:
		return 0, ErrInvalidSystem
	}
}

// --- Clean Deterministic DPLL SAT Solver with Unit Propagation & Assumptions ---

func solveCNF(numVars int, clauses [][]int, assumptions []int) (bool, []bool) {
	assign := make([]int8, numVars+1) // 0=unassigned, +1=true, -1=false
	for _, lit := range assumptions {
		v := lit
		val := int8(1)
		if v < 0 {
			v = -v
			val = -1
		}
		if v <= 0 || v > numVars {
			continue
		}
		if assign[v] != 0 && assign[v] != val {
			return false, nil
		}
		assign[v] = val
	}

	var dpll func([]int8) (bool, []int8)
	dpll = func(cur []int8) (bool, []int8) {
		// Unit propagation loop.
		for {
			progressed := false
			for _, cl := range clauses {
				sat := false
				unassignedLit := 0
				unassignedCnt := 0
				for _, lit := range cl {
					v := lit
					want := int8(1)
					if v < 0 {
						v = -v
						want = -1
					}
					a := cur[v]
					if a == want {
						sat = true
						break
					}
					if a == 0 {
						unassignedCnt++
						unassignedLit = lit
					}
				}
				if sat {
					continue
				}
				if unassignedCnt == 0 {
					return false, nil
				}
				if unassignedCnt == 1 {
					v := unassignedLit
					want := int8(1)
					if v < 0 {
						v = -v
						want = -1
					}
					cur[v] = want
					progressed = true
				}
			}
			if !progressed {
				break
			}
		}

		// Pick first unassigned variable appearing in an unsatisfied clause (or lowest unassigned).
		pickVar := 0
		pickPol := int8(1)
		bestLen := 1 << 30
		for _, cl := range clauses {
			sat := false
			uCnt := 0
			firstLit := 0
			for _, lit := range cl {
				v := lit
				want := int8(1)
				if v < 0 {
					v = -v
					want = -1
				}
				if cur[v] == want {
					sat = true
					break
				}
				if cur[v] == 0 {
					uCnt++
					if firstLit == 0 {
						firstLit = lit
					}
				}
			}
			if !sat && uCnt > 0 && uCnt < bestLen {
				bestLen = uCnt
				if firstLit > 0 {
					pickVar = firstLit
					pickPol = 1
				} else {
					pickVar = -firstLit
					pickPol = -1
				}
				if bestLen == 2 {
					break
				}
			}
		}

		if pickVar == 0 {
			for v := 1; v <= numVars; v++ {
				if cur[v] == 0 {
					cur[v] = -1
				}
			}
			return true, cur
		}

		branch1 := make([]int8, len(cur))
		copy(branch1, cur)
		branch1[pickVar] = pickPol
		if ok, sol := dpll(branch1); ok {
			return true, sol
		}

		branch2 := make([]int8, len(cur))
		copy(branch2, cur)
		branch2[pickVar] = -pickPol
		return dpll(branch2)
	}

	cp := make([]int8, len(assign))
	copy(cp, assign)
	ok, sol := dpll(cp)
	if !ok {
		return false, nil
	}
	model := make([]bool, numVars+1)
	for v := 1; v <= numVars; v++ {
		model[v] = sol[v] > 0
	}
	return true, model
}

// --- IC3 / PDR Priority Queue & Clause Utilities ---

type proofObligation struct {
	cube  []int // sorted conjunction of state literals over 1..n
	level int
	depth int
	next  *proofObligation
	input []bool // primary input witness leading from this cube to next.cube
}

type obligationPQ []*proofObligation

func (pq obligationPQ) Len() int { return len(pq) }
func (pq obligationPQ) Less(i, j int) bool {
	if pq[i].level != pq[j].level {
		return pq[i].level < pq[j].level
	}
	return pq[i].depth < pq[j].depth
}
func (pq obligationPQ) Swap(i, j int)       { pq[i], pq[j] = pq[j], pq[i] }
func (pq *obligationPQ) Push(x any)         { *pq = append(*pq, x.(*proofObligation)) }
func (pq *obligationPQ) Pop() any           { old := *pq; n := len(old); it := old[n-1]; *pq = old[:n-1]; return it }

func canonicalClause(lits []int) []int {
	cp := append([]int(nil), lits...)
	sort.Slice(cp, func(i, j int) bool {
		ai, aj := absInt(cp[i]), absInt(cp[j])
		if ai != aj {
			return ai < aj
		}
		return cp[i] < cp[j]
	})
	out := cp[:0]
	for _, l := range cp {
		if len(out) > 0 && out[len(out)-1] == l {
			continue
		}
		out = append(out, l)
	}
	return out
}

func clauseKey(cl []int) string {
	var sb strings.Builder
	for i, l := range cl {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(fmt.Sprintf("%d", l))
	}
	return sb.String()
}

// clauseSubsumes returns true if a subsumes b (every literal of sorted canonical a is in sorted canonical b).
func clauseSubsumes(a, b []int) bool {
	if len(a) > len(b) {
		return false
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if a[i] == b[j] {
			i++
			j++
		} else if absInt(a[i]) > absInt(b[j]) || (absInt(a[i]) == absInt(b[j]) && a[i] > b[j]) {
			j++
		} else {
			return false
		}
	}
	return i == len(a)
}

func negateCube(cube []int) []int {
	cl := make([]int, len(cube))
	for i, l := range cube {
		cl[i] = -l
	}
	return canonicalClause(cl)
}

func negateClauseToCube(cl []int) []int {
	cube := make([]int, len(cl))
	for i, l := range cl {
		cube[i] = -l
	}
	return cube
}

func shiftClausePrime(cl []int, shift int) []int {
	out := make([]int, len(cl))
	for i, l := range cl {
		if l > 0 {
			out[i] = l + shift
		} else {
			out[i] = l - shift
		}
	}
	return out
}

func shiftCubePrime(cube []int, shift int) []int {
	return shiftClausePrime(cube, shift)
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// Prove executes Aaron Bradley's IC3 / Property-Directed Reachability (PDR) algorithm
// and independently verifies either the synthesized inductive invariant or the concrete counterexample trace.
func Prove(spec SystemSpec) (ProveResult, error) {
	n := len(spec.StateVars)
	m := len(spec.InputVars)
	if n == 0 || strings.TrimSpace(spec.InitExpr) == "" || strings.TrimSpace(spec.SafetyExpr) == "" || len(spec.NextStateExprs) != n {
		return ProveResult{}, ErrInvalidSystem
	}
	maxFrames := spec.MaxFrames
	if maxFrames <= 0 {
		maxFrames = 64
	}

	// Variable layout:
	// 1..n            : current state X
	// n+1..n+m        : primary inputs U
	// n+m+1..2n+m     : next state X' (primeShift = n + m)
	primeShift := n + m
	stateVarMap := make(map[string]int, n)
	stateInputMap := make(map[string]int, n+m)
	for i, name := range spec.StateVars {
		if name == "" {
			return ProveResult{}, ErrInvalidSystem
		}
		if _, dup := stateInputMap[name]; dup {
			return ProveResult{}, ErrInvalidSystem
		}
		stateVarMap[name] = i + 1
		stateInputMap[name] = i + 1
	}
	for j, name := range spec.InputVars {
		if name == "" {
			return ProveResult{}, ErrInvalidSystem
		}
		if _, dup := stateInputMap[name]; dup {
			return ProveResult{}, ErrInvalidSystem
		}
		stateInputMap[name] = n + j + 1
	}

	initAST, err := parseBoolExpr(spec.InitExpr)
	if err != nil {
		return ProveResult{}, err
	}
	propAST, err := parseBoolExpr(spec.SafetyExpr)
	if err != nil {
		return ProveResult{}, err
	}
	nextASTs := make([]*boolExpr, n)
	for i, sv := range spec.StateVars {
		exprStr, ok := spec.NextStateExprs[sv]
		if !ok {
			return ProveResult{}, fmt.Errorf("%w: missing next-state expression for %q", ErrInvalidSystem, sv)
		}
		ast, err := parseBoolExpr(exprStr)
		if err != nil {
			return ProveResult{}, err
		}
		nextASTs[i] = ast
	}

	// Build Tseitin CNFs over disjoint auxiliary variable ranges above 2n + m.
	tb := &tseitinBuilder{nextVar: 2*n + m + 1}

	tb.resetMemo()
	startIdx := len(tb.clauses)
	initRoot, err := tb.encode(initAST, stateVarMap)
	if err != nil {
		return ProveResult{}, err
	}
	initClauses := append([][]int(nil), tb.clauses[startIdx:]...)
	initClauses = append(initClauses, []int{initRoot})

	tb.resetMemo()
	startIdx = len(tb.clauses)
	propRoot, err := tb.encode(propAST, stateVarMap)
	if err != nil {
		return ProveResult{}, err
	}
	propBaseClauses := append([][]int(nil), tb.clauses[startIdx:]...)
	propClauses := append(append([][]int(nil), propBaseClauses...), []int{propRoot})
	badClauses := append(append([][]int(nil), propBaseClauses...), []int{-propRoot})

	// Also build primed P(X') / !P(X') for 1-inductiveness check.
	primedStateMap := make(map[string]int, n)
	for i, sv := range spec.StateVars {
		primedStateMap[sv] = primeShift + i + 1
	}
	tb.resetMemo()
	startIdx = len(tb.clauses)
	propPrimeRoot, err := tb.encode(propAST, primedStateMap)
	if err != nil {
		return ProveResult{}, err
	}
	badPrimeClauses := append(append([][]int(nil), tb.clauses[startIdx:]...), []int{-propPrimeRoot})

	tb.resetMemo()
	startIdx = len(tb.clauses)
	for i := 0; i < n; i++ {
		rhsLit, err := tb.encode(nextASTs[i], stateInputMap)
		if err != nil {
			return ProveResult{}, err
		}
		xp := primeShift + i + 1
		// xp <-> rhsLit
		tb.addClause(-xp, rhsLit)
		tb.addClause(xp, -rhsLit)
	}
	transClauses := append([][]int(nil), tb.clauses[startIdx:]...)
	totalVars := tb.nextVar - 1

	satCalls := 0
	callSAT := func(clauses [][]int, assumptions []int) (bool, []bool) {
		satCalls++
		return solveCNF(totalVars, clauses, assumptions)
	}

	extractStateCube := func(model []bool) []int {
		cube := make([]int, n)
		for i := 1; i <= n; i++ {
			if model[i] {
				cube[i-1] = i
			} else {
				cube[i-1] = -i
			}
		}
		return cube
	}
	extractInputs := func(model []bool) []bool {
		in := make([]bool, m)
		for j := 0; j < m; j++ {
			in[j] = model[n+j+1]
		}
		return in
	}

	buildStepFromCube := func(cycle int, cube []int, inputs []bool) TraceStep {
		st := make(map[string]bool, n)
		for _, lit := range cube {
			v := absInt(lit)
			st[spec.StateVars[v-1]] = lit > 0
		}
		var inp map[string]bool
		if m > 0 && len(inputs) == m {
			inp = make(map[string]bool, m)
			for j, iv := range spec.InputVars {
				inp[iv] = inputs[j]
			}
		}
		return TraceStep{Cycle: cycle, States: st, Inputs: inp}
	}

	verifyTrace := func(steps []TraceStep) bool {
		if len(steps) == 0 {
			return false
		}
		okInit, err := evalBoolExpr(initAST, steps[0].States)
		if err != nil || !okInit {
			return false
		}
		for t := 0; t+1 < len(steps); t++ {
			env := make(map[string]bool, n+m)
			for k, v := range steps[t].States {
				env[k] = v
			}
			for k, v := range steps[t].Inputs {
				env[k] = v
			}
			for i, sv := range spec.StateVars {
				nxt, err := evalBoolExpr(nextASTs[i], env)
				if err != nil || nxt != steps[t+1].States[sv] {
					return false
				}
			}
		}
		okPropLast, err := evalBoolExpr(propAST, steps[len(steps)-1].States)
		if err != nil || okPropLast {
			return false
		}
		return true
	}

	// Check whether P(X) alone is already 1-step inductive: !SAT(I & !P) && !SAT(P & T & !P').
	// 0-step check first: SAT(I(X) & !P(X))
	zeroQuery := append(append([][]int(nil), initClauses...), badClauses...)
	if sat0, model0 := callSAT(zeroQuery, nil); sat0 {
		c0 := extractStateCube(model0)
		cex := []TraceStep{buildStepFromCube(0, c0, nil)}
		return ProveResult{
			SystemName:             spec.Name,
			NumStateVars:           n,
			NumInputVars:           m,
			Safe:                   false,
			FramesExplored:         0,
			SATCalls:               satCalls,
			Counterexample:         cex,
			CounterexampleVerified: verifyTrace(cex),
		}, nil
	}

	oneStepIndQuery := make([][]int, 0, len(propClauses)+len(transClauses)+len(badPrimeClauses))
	oneStepIndQuery = append(oneStepIndQuery, propClauses...)
	oneStepIndQuery = append(oneStepIndQuery, transClauses...)
	oneStepIndQuery = append(oneStepIndQuery, badPrimeClauses...)
	satOneStep, _ := callSAT(oneStepIndQuery, nil)
	propAloneInductive := !satOneStep

	// Frames: frames[0] represents I(X) implicitly; frames[j] (j >= 1) stores canonical clauses over 1..n.
	// Invariant maintained: frames[j+1] subseteq frames[j] for all j >= 1, and I(X) => cl for every cl.
	frames := make([][][]int, 2) // frames[0] unused (uses initClauses), frames[1] = empty (top)
	blockedCubes := 0

	frameClauses := func(j int) [][]int {
		if j == 0 {
			return initClauses
		}
		return frames[j]
	}

	addClauseUpTo := func(cl []int, level int) {
		cl = canonicalClause(cl)
		for j := 1; j <= level; j++ {
			already := false
			filtered := frames[j][:0]
			for _, existing := range frames[j] {
				if clauseSubsumes(existing, cl) {
					already = true
				}
				if !already && clauseSubsumes(cl, existing) {
					continue
				}
				filtered = append(filtered, existing)
			}
			frames[j] = filtered
			if !already {
				frames[j] = append(frames[j], cl)
			}
		}
	}

	initiates := func(cl []int) bool {
		// Check !SAT(I(X) & !cl(X))
		sat, _ := callSAT(initClauses, negateClauseToCube(cl))
		return !sat
	}

	consecutes := func(jPrev int, cl []int) (bool, []bool) {
		// Check !SAT(F_{jPrev}(X) & cl(X) & T(X,U,X') & !cl(X'))
		base := frameClauses(jPrev)
		q := make([][]int, 0, len(base)+1+len(transClauses))
		q = append(q, base...)
		q = append(q, cl)
		q = append(q, transClauses...)
		assumps := shiftCubePrime(negateClauseToCube(cl), primeShift)
		sat, model := callSAT(q, assumps)
		return !sat, model
	}

	generalizeMIC := func(j int, cube []int) []int {
		cl := negateCube(cube)
		// Minimal Inductive Clause (MIC) literal dropping.
		i := 0
		for i < len(cl) {
			if len(cl) == 1 {
				break
			}
			cand := make([]int, 0, len(cl)-1)
			cand = append(cand, cl[:i]...)
			cand = append(cand, cl[i+1:]...)
			if initiates(cand) {
				if ok, _ := consecutes(j-1, cand); ok {
					cl = cand
					continue
				}
			}
			i++
		}
		return canonicalClause(cl)
	}

	reconstructTrace := func(ob *proofObligation, initModel []bool) []TraceStep {
		// Note: ob.cube satisfies I(X); simulate or follow chain ob -> ob.next -> ... -> bad state.
		var steps []TraceStep
		cur := ob
		// For cycle 0, if cur.next != nil, find concrete input from cur.cube -> cur.next.cube if not yet recorded.
		cycle := 0
		for cur != nil {
			var inp []bool
			if cur.next != nil {
				if len(cur.input) == m {
					inp = cur.input
				} else {
					q := append([][]int(nil), transClauses...)
					assumps := append(append([]int(nil), cur.cube...), shiftCubePrime(cur.next.cube, primeShift)...)
					if ok, mod := callSAT(q, assumps); ok {
						inp = extractInputs(mod)
					}
				}
			}
			steps = append(steps, buildStepFromCube(cycle, cur.cube, inp))
			cur = cur.next
			cycle++
		}
		return steps
	}

	blockObligation := func(badCube []int, frontier int) ([]TraceStep, bool) {
		pq := &obligationPQ{}
		heap.Init(pq)
		heap.Push(pq, &proofObligation{cube: badCube, level: frontier, depth: 0})

		for pq.Len() > 0 {
			ob := heap.Pop(pq).(*proofObligation)
			if ob.level == 0 {
				return reconstructTrace(ob, nil), false
			}
			// Check if ob.cube already intersects I(X)!
			if satInit, initMod := callSAT(initClauses, ob.cube); satInit {
				obInit := &proofObligation{
					cube:  extractStateCube(initMod),
					level: 0,
					depth: ob.depth,
					next:  ob.next,
					input: ob.input,
				}
				return reconstructTrace(obInit, initMod), false
			}
			// Check if ob.cube is already blocked in F_{ob.level}.
			if satCur, _ := callSAT(frameClauses(ob.level), ob.cube); !satCur {
				continue
			}

			// Relative consecution query: is !ob.cube inductive relative to F_{ob.level - 1}?
			notC := negateCube(ob.cube)
			indOK, predModel := consecutes(ob.level-1, notC)
			if indOK {
				genCl := generalizeMIC(ob.level, ob.cube)
				addClauseUpTo(genCl, ob.level)
				blockedCubes++
				if ob.level < frontier {
					heap.Push(pq, &proofObligation{
						cube:  ob.cube,
						level: ob.level + 1,
						depth: ob.depth,
						next:  ob.next,
						input: ob.input,
					})
				}
			} else {
				predCube := extractStateCube(predModel)
				predInp := extractInputs(predModel)
				heap.Push(pq, &proofObligation{
					cube:  predCube,
					level: ob.level - 1,
					depth: ob.depth + 1,
					next:  ob,
					input: predInp,
				})
				heap.Push(pq, ob)
			}
		}
		return nil, true
	}

	for k := 1; k <= maxFrames; k++ {
		// 1. Block all bad states reachable in F_k.
		for {
			qBad := make([][]int, 0, len(frames[k])+len(badClauses))
			qBad = append(qBad, frames[k]...)
			qBad = append(qBad, badClauses...)
			satBad, badModel := callSAT(qBad, nil)
			if !satBad {
				break
			}
			badCube := extractStateCube(badModel)
			cex, blocked := blockObligation(badCube, k)
			if !blocked {
				return ProveResult{
					SystemName:             spec.Name,
					NumStateVars:           n,
					NumInputVars:           m,
					Safe:                   false,
					PropertyAloneInductive: propAloneInductive,
					FramesExplored:         k,
					SATCalls:               satCalls,
					BlockedCubes:           blockedCubes,
					Counterexample:         cex,
					CounterexampleVerified: verifyTrace(cex),
				}, nil
			}
		}

		// 2. Open fresh empty frame F_{k+1} = top.
		frames = append(frames, nil)

		// 3. Clause propagation from F_i -> F_{i+1} for i = 1..k, checking fixpoint F_i == F_{i+1}.
		for i := 1; i <= k; i++ {
			nextSet := make(map[string]bool, len(frames[i+1]))
			for _, cl := range frames[i+1] {
				nextSet[clauseKey(cl)] = true
			}
			snapshot := append([][]int(nil), frames[i]...)
			for _, cl := range snapshot {
				key := clauseKey(cl)
				if nextSet[key] {
					continue
				}
				// Since cl is already in F_i, F_i & T & !cl' tests consecution F_i & T => cl'.
				qPush := make([][]int, 0, len(frames[i])+len(transClauses))
				qPush = append(qPush, frames[i]...)
				qPush = append(qPush, transClauses...)
				assumps := shiftCubePrime(negateClauseToCube(cl), primeShift)
				if satPush, _ := callSAT(qPush, assumps); !satPush {
					addClauseUpTo(cl, i+1)
					nextSet[key] = true
				}
			}

			// Canonical set equality check between F_i and F_{i+1}.
			if sameClauseSet(frames[i], frames[i+1]) {
				invClauses := append([][]int(nil), frames[i]...)
				sort.Slice(invClauses, func(a, b int) bool {
					return clauseKey(invClauses[a]) < clauseKey(invClauses[b])
				})
				initOK, consecOK, safeOK := verifyInductiveInvariant(
					totalVars, primeShift, initClauses, transClauses, badClauses, invClauses,
				)
				return ProveResult{
					SystemName:                spec.Name,
					NumStateVars:              n,
					NumInputVars:              m,
					Safe:                      true,
					PropertyAloneInductive:    propAloneInductive,
					FramesExplored:            k,
					InvariantFrameIndex:       i,
					SATCalls:                  satCalls,
					BlockedCubes:              blockedCubes,
					InductiveInvariantClauses: invClauses,
					InvariantReadable:         formatInvariantClauses(invClauses, spec.StateVars),
					InitiationVerified:        initOK,
					ConsecutionVerified:       consecOK,
					SafetyEntailmentVerified:  safeOK,
				}, nil
			}
		}
	}

	return ProveResult{}, ErrFrameBoundReached
}

func sameClauseSet(a, b [][]int) bool {
	if len(a) != len(b) {
		return false
	}
	ma := make(map[string]bool, len(a))
	for _, cl := range a {
		ma[clauseKey(cl)] = true
	}
	for _, cl := range b {
		if !ma[clauseKey(cl)] {
			return false
		}
	}
	return true
}

func verifyInductiveInvariant(
	totalVars, primeShift int,
	initClauses, transClauses, badClauses, invClauses [][]int,
) (initOK, consecOK, safeOK bool) {
	// 1. Initiation: I(X) => Inv(X): for every cl in Inv, I(X) & !cl(X) is UNSAT.
	initOK = true
	for _, cl := range invClauses {
		if sat, _ := solveCNF(totalVars, initClauses, negateClauseToCube(cl)); sat {
			initOK = false
			break
		}
	}

	// 2. Consecution: Inv(X) & T(X,U,X') => Inv(X'): for every cl in Inv, Inv(X) & T & !cl(X') is UNSAT.
	consecOK = true
	qConsec := make([][]int, 0, len(invClauses)+len(transClauses))
	qConsec = append(qConsec, invClauses...)
	qConsec = append(qConsec, transClauses...)
	for _, cl := range invClauses {
		if sat, _ := solveCNF(totalVars, qConsec, shiftCubePrime(negateClauseToCube(cl), primeShift)); sat {
			consecOK = false
			break
		}
	}

	// 3. Safety entailment: Inv(X) => P(X): Inv(X) & !P(X) is UNSAT.
	qSafe := make([][]int, 0, len(invClauses)+len(badClauses))
	qSafe = append(qSafe, invClauses...)
	qSafe = append(qSafe, badClauses...)
	satBad, _ := solveCNF(totalVars, qSafe, nil)
	safeOK = !satBad
	return initOK, consecOK, safeOK
}

func formatInvariantClauses(clauses [][]int, stateVars []string) []string {
	out := make([]string, len(clauses))
	for i, cl := range clauses {
		parts := make([]string, len(cl))
		for j, lit := range cl {
			v := absInt(lit)
			name := stateVars[v-1]
			if lit < 0 {
				parts[j] = "!" + name
			} else {
				parts[j] = name
			}
		}
		out[i] = "(" + strings.Join(parts, " | ") + ")"
	}
	return out
}

// BuildPipelinedArbiterSafeBenchmark returns a 5-state-bit, 1-input pipelined mutual-exclusion
// hardware circuit whose safety property !err_sticky is NOT 1-step or 2-step inductive alone,
// requiring IC3/PDR to synthesize a multi-stage inductive invariant (!err_sticky & (!s2_a | !s2_b) & (!gnt_a | !gnt_b)).
func BuildPipelinedArbiterSafeBenchmark() SystemSpec {
	return SystemSpec{
		Name:      "Pipelined-Arbiter-Safe-IC3",
		StateVars: []string{"gnt_a", "gnt_b", "s2_a", "s2_b", "err_sticky"},
		InputVars: []string{"sel_a"},
		InitExpr:  "!gnt_a & !gnt_b & !s2_a & !s2_b & !err_sticky",
		NextStateExprs: map[string]string{
			"gnt_a":      "!gnt_a & !gnt_b & sel_a",
			"gnt_b":      "!gnt_a & !gnt_b & !sel_a",
			"s2_a":       "gnt_a",
			"s2_b":       "gnt_b",
			"err_sticky": "err_sticky | (s2_a & s2_b)",
		},
		SafetyExpr: "!err_sticky",
		MaxFrames:  32,
	}
}

// BuildBuggyPipelinedArbiterUnsafeBenchmark introduces a dual-grant hazard into the pipelined arbiter
// that fires err_sticky only after a 3-cycle pipeline propagation delay, testing multi-frame IC3 falsification.
func BuildBuggyPipelinedArbiterUnsafeBenchmark() SystemSpec {
	return SystemSpec{
		Name:      "Buggy-Pipelined-Arbiter-Hazard",
		StateVars: []string{"gnt_a", "gnt_b", "s2_a", "s2_b", "err_sticky"},
		InputVars: []string{"sel_a"},
		InitExpr:  "!gnt_a & !gnt_b & !s2_a & !s2_b & !err_sticky",
		NextStateExprs: map[string]string{
			"gnt_a":      "(!gnt_a & !gnt_b & sel_a) | (gnt_a & sel_a)",
			"gnt_b":      "(!gnt_a & !gnt_b & !sel_a) | (gnt_a & sel_a)",
			"s2_a":       "gnt_a",
			"s2_b":       "gnt_b",
			"err_sticky": "err_sticky | (s2_a & s2_b)",
		},
		SafetyExpr: "!err_sticky",
		MaxFrames:  32,
	}
}
