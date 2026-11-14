// Package smt implements a DPLL(T) Satisfiability Modulo Theories solver combining
// propositional unit propagation & lemma learning with two exact decision procedures:
//   1. QF_EUF (Quantifier-Free Equality with Uninterpreted Functions) via hash-consed
//      congruence closure and proof-forest conflict explanations.
//   2. QF_IDL (Quantifier-Free Integer Difference Logic, x - y <= c) via Bellman-Ford
//      potential models and minimal negative-weight cycle conflict lemma extraction.
package smt

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Term represents an uninterpreted constant (len(Args)==0) or function application Symbol(Args...).
type Term struct {
	Symbol string `json:"symbol"`
	Args   []Term `json:"args,omitempty"`
}

// Const constructs a 0-ary uninterpreted constant/variable term.
func Const(name string) Term { return Term{Symbol: name} }

// App constructs an uninterpreted function application f(args...).
func App(symbol string, args ...Term) Term { return Term{Symbol: symbol, Args: args} }

// String formats a Term canonically as "a" or "f(a,g(b))".
func (t Term) String() string {
	if len(t.Args) == 0 {
		return t.Symbol
	}
	parts := make([]string, len(t.Args))
	for i, a := range t.Args {
		parts[i] = a.String()
	}
	return t.Symbol + "(" + strings.Join(parts, ",") + ")"
}

// EUFAtom binds a propositional variable Var (1..NumVars) to the equality LHS = RHS.
// Asserting +Var asserts LHS = RHS; asserting -Var asserts LHS != RHS.
type EUFAtom struct {
	Var int  `json:"var"`
	LHS Term `json:"lhs"`
	RHS Term `json:"rhs"`
}

// IDLAtom binds a propositional variable Var (1..NumVars) to the integer difference
// constraint X - Y <= Bound (where X, Y are integer variable names).
// Asserting +Var asserts X - Y <= Bound; asserting -Var asserts Y - X <= -Bound - 1.
type IDLAtom struct {
	Var   int    `json:"var"`
	X     string `json:"x"`
	Y     string `json:"y"`
	Bound int64  `json:"bound"`
}

// FormulaRequest specifies a hybrid Boolean + QF_EUF + QF_IDL + QF_LRA + QF_LIA SMT formula.
type FormulaRequest struct {
	Name       string    `json:"name,omitempty"`
	NumVars    int       `json:"num_vars"`
	Clauses    [][]int   `json:"clauses"`
	EUFAtoms   []EUFAtom `json:"euf_atoms,omitempty"`
	IDLAtoms   []IDLAtom `json:"idl_atoms,omitempty"`
	LRAAtoms   []LRAAtom `json:"lra_atoms,omitempty"`
	IntVars    []string  `json:"int_vars,omitempty"`
	MaxTLemmas int       `json:"max_t_lemmas,omitempty"`
}

// Result reports satisfiability, Boolean/integer/rational/congruence models, learned T-lemmas,
// Farkas dual certificates (when UNSAT under LRA), and independent certificate verification.
type Result struct {
	Name                string             `json:"name,omitempty"`
	Satisfiable         bool               `json:"satisfiable"`
	BoolModel           map[int]bool       `json:"bool_model,omitempty"`
	IntModel            map[string]int64   `json:"int_model,omitempty"`
	RatModel            map[string]string  `json:"rat_model,omitempty"`
	EUFClasses          map[string]int     `json:"euf_classes,omitempty"`
	TheoryLemmasLearned int                `json:"theory_lemmas_learned"`
	TheoryLemmas        [][]int            `json:"theory_lemmas,omitempty"`
	Farkas              *FarkasCertificate `json:"farkas,omitempty"`
	LIACutsGenerated    int                `json:"lia_cuts_generated,omitempty"`
	LIABranchesExplored int                `json:"lia_branches_explored,omitempty"`
	DPLLCalls           int                `json:"dpll_calls"`
	CertificateVerified bool               `json:"certificate_verified"`
}

func absLit(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// --- Hash-Consed Congruence Closure Engine with Explanation Forest ---

type flatNode struct {
	key  string
	sym  string
	args []int
}

type termDAG struct {
	nodes []flatNode
	index map[string]int
}

func newTermDAG() *termDAG {
	return &termDAG{index: make(map[string]int)}
}

func (d *termDAG) intern(t Term) int {
	argIDs := make([]int, len(t.Args))
	argStrs := make([]string, len(t.Args))
	for i, a := range t.Args {
		id := d.intern(a)
		argIDs[i] = id
		argStrs[i] = fmt.Sprintf("#%d", id)
	}
	key := t.Symbol
	if len(argStrs) > 0 {
		key = t.Symbol + "(" + strings.Join(argStrs, ",") + ")"
	}
	if id, ok := d.index[key]; ok {
		return id
	}
	id := len(d.nodes)
	d.nodes = append(d.nodes, flatNode{
		key:  t.String(),
		sym:  t.Symbol,
		args: argIDs,
	})
	d.index[key] = id
	return id
}

type assertedEq struct {
	u, v int
	lit  int // >0 input literal, 0 derived congruence
	argU []int
	argV []int
}

// checkEUF runs congruence closure on active positive EUF equalities and checks all active disequalities.
// Returns (consistent, conflictClause, classMap).
func checkEUF(dag *termDAG, eqs []EUFAtom, posLits map[int]bool, negLits map[int]bool) (bool, []int, map[string]int) {
	n := len(dag.nodes)
	if n == 0 {
		return true, nil, nil
	}
	parent := make([]int, n)
	for i := 0; i < n; i++ {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			x = parent[x]
		}
		return x
	}

	// Proof-forest undirected adjacency for explaining u == v
	type forestEdge struct {
		to   int
		eqID int
	}
	adj := make([][]forestEdge, n)
	var eqLog []assertedEq

	type pendingMerge struct {
		u, v int
		eqID int
	}
	var queue []pendingMerge

	for _, atom := range eqs {
		if posLits[atom.Var] {
			u := dag.intern(atom.LHS)
			v := dag.intern(atom.RHS)
			id := len(eqLog)
			eqLog = append(eqLog, assertedEq{u: u, v: v, lit: atom.Var})
			queue = append(queue, pendingMerge{u: u, v: v, eqID: id})
		}
	}

	for len(queue) > 0 {
		m := queue[0]
		queue = queue[1:]
		ru, rv := find(m.u), find(m.v)
		if ru == rv {
			continue
		}
		parent[ru] = rv
		adj[m.u] = append(adj[m.u], forestEdge{to: m.v, eqID: m.eqID})
		adj[m.v] = append(adj[m.v], forestEdge{to: m.u, eqID: m.eqID})

		// Propagate congruences across all application nodes
		for i := 0; i < n; i++ {
			if len(dag.nodes[i].args) == 0 {
				continue
			}
			for j := i + 1; j < n; j++ {
				if dag.nodes[i].sym != dag.nodes[j].sym || len(dag.nodes[i].args) != len(dag.nodes[j].args) {
					continue
				}
				if find(i) == find(j) {
					continue
				}
				allCong := true
				for k := range dag.nodes[i].args {
					if find(dag.nodes[i].args[k]) != find(dag.nodes[j].args[k]) {
						allCong = false
						break
					}
				}
				if allCong {
					cid := len(eqLog)
					eqLog = append(eqLog, assertedEq{
						u:    i,
						v:    j,
						lit:  0,
						argU: dag.nodes[i].args,
						argV: dag.nodes[j].args,
					})
					queue = append(queue, pendingMerge{u: i, v: j, eqID: cid})
				}
			}
		}
	}

	// Explain why src == dst using BFS over the proof forest + recursive congruence explanations
	usedLits := make(map[int]bool)
	var explainPair func(src, dst int)
	explainPair = func(src, dst int) {
		if src == dst {
			return
		}
		prevNode := make([]int, n)
		prevEq := make([]int, n)
		for i := range prevNode {
			prevNode[i] = -1
			prevEq[i] = -1
		}
		prevNode[src] = src
		bfs := []int{src}
		for len(bfs) > 0 {
			cur := bfs[0]
			bfs = bfs[1:]
			if cur == dst {
				break
			}
			for _, e := range adj[cur] {
				if prevNode[e.to] == -1 {
					prevNode[e.to] = cur
					prevEq[e.to] = e.eqID
					bfs = append(bfs, e.to)
				}
			}
		}
		for cur := dst; cur != src && cur != -1; cur = prevNode[cur] {
			eid := prevEq[cur]
			if eid < 0 {
				break
			}
			rec := eqLog[eid]
			if rec.lit != 0 {
				usedLits[rec.lit] = true
			} else {
				for k := range rec.argU {
					explainPair(rec.argU[k], rec.argV[k])
				}
			}
		}
	}

	for _, atom := range eqs {
		if negLits[atom.Var] {
			u := dag.intern(atom.LHS)
			v := dag.intern(atom.RHS)
			if find(u) == find(v) {
				explainPair(u, v)
				// Conflict: (/\_{l in usedLits} l) /\ (-atom.Var) is T-inconsistent
				// => T-valid blocking lemma: (\/_{l in usedLits} -l) \/ (+atom.Var)
				lemma := make([]int, 0, len(usedLits)+1)
				for l := range usedLits {
					lemma = append(lemma, -l)
				}
				lemma = append(lemma, atom.Var)
				sort.Ints(lemma)
				return false, lemma, nil
			}
		}
	}

	classes := make(map[string]int, n)
	for i, nd := range dag.nodes {
		classes[nd.key] = find(i)
	}
	return true, nil, classes
}

// --- QF_IDL Bellman-Ford Difference Logic Engine ---

type idlEdge struct {
	from   int // u -> v with weight w represents v - u <= w  (i.e. dist[v] <= dist[u] + w)
	to     int
	weight int64
	lit    int // active literal (+Var or -Var) responsible for this constraint
}

func checkIDL(atoms []IDLAtom, posLits map[int]bool, negLits map[int]bool) (bool, []int, map[string]int64) {
	if len(atoms) == 0 {
		return true, nil, nil
	}
	varIndex := make(map[string]int)
	var varNames []string
	internVar := func(name string) int {
		if id, ok := varIndex[name]; ok {
			return id
		}
		id := len(varNames)
		varIndex[name] = id
		varNames = append(varNames, name)
		return id
	}

	var edges []idlEdge
	for _, a := range atoms {
		ix := internVar(a.X)
		iy := internVar(a.Y)
		if posLits[a.Var] {
			// X - Y <= Bound  <=>  X <= Y + Bound  (edge Y -> X of weight Bound)
			edges = append(edges, idlEdge{from: iy, to: ix, weight: a.Bound, lit: a.Var})
		} else if negLits[a.Var] {
			// !(X - Y <= Bound) <=> X - Y >= Bound + 1 <=> Y - X <= -Bound - 1 (edge X -> Y of weight -Bound-1)
			edges = append(edges, idlEdge{from: ix, to: iy, weight: -a.Bound - 1, lit: -a.Var})
		}
	}

	nv := len(varNames)
	if nv == 0 {
		return true, nil, nil
	}

	dist := make([]int64, nv)
	predNode := make([]int, nv)
	predEdge := make([]int, nv)
	for i := 0; i < nv; i++ {
		predNode[i] = -1
		predEdge[i] = -1
	}

	lastUpdated := -1
	for iter := 0; iter < nv; iter++ {
		lastUpdated = -1
		for ei, e := range edges {
			if dist[e.from]+e.weight < dist[e.to] {
				dist[e.to] = dist[e.from] + e.weight
				predNode[e.to] = e.from
				predEdge[e.to] = ei
				lastUpdated = e.to
			}
		}
		if lastUpdated == -1 {
			break
		}
	}

	if lastUpdated != -1 {
		// Walk back nv steps to guarantee landing inside the negative-weight cycle
		curr := lastUpdated
		for i := 0; i < nv; i++ {
			curr = predNode[curr]
		}
		seenLits := make(map[int]bool)
		v := curr
		for {
			ei := predEdge[v]
			if ei >= 0 {
				seenLits[edges[ei].lit] = true
			}
			v = predNode[v]
			if v == curr || v == -1 {
				break
			}
		}
		lemma := make([]int, 0, len(seenLits))
		for l := range seenLits {
			lemma = append(lemma, -l)
		}
		sort.Ints(lemma)
		return false, lemma, nil
	}

	// Normalize shift if "ZERO" or "0" anchor exists so models are clean and human-readable
	shift := int64(0)
	if zIdx, ok := varIndex["ZERO"]; ok {
		shift = dist[zIdx]
	} else if zIdx, ok := varIndex["0"]; ok {
		shift = dist[zIdx]
	}
	model := make(map[string]int64, nv)
	for i, name := range varNames {
		model[name] = dist[i] - shift
	}
	return true, nil, model
}

// --- Propositional DPLL / Unit-Propagation Engine ---

func solveBooleanCNF(numVars int, clauses [][]int) (bool, map[int]bool) {
	assign := make([]int8, numVars+1) // 0 unassigned, 1 true, -1 false

	litVal := func(lit int) int8 {
		v := assign[absLit(lit)]
		if v == 0 {
			return 0
		}
		if lit > 0 {
			return v
		}
		return -v
	}

	var search func() bool
	search = func() bool {
		var trail []int
		undo := func() {
			for _, v := range trail {
				assign[v] = 0
			}
		}

		// Unit propagation loop
		for {
			progressed := false
			for _, cl := range clauses {
				sat := false
				unassignedCount := 0
				unitLit := 0
				for _, lit := range cl {
					lv := litVal(lit)
					if lv == 1 {
						sat = true
						break
					}
					if lv == 0 {
						unassignedCount++
						unitLit = lit
					}
				}
				if sat {
					continue
				}
				if unassignedCount == 0 {
					undo()
					return false
				}
				if unassignedCount == 1 {
					v := absLit(unitLit)
					if unitLit > 0 {
						assign[v] = 1
					} else {
						assign[v] = -1
					}
					trail = append(trail, v)
					progressed = true
				}
			}
			if !progressed {
				break
			}
		}

		// Pick first unassigned variable
		nextVar := 0
		for v := 1; v <= numVars; v++ {
			if assign[v] == 0 {
				nextVar = v
				break
			}
		}
		if nextVar == 0 {
			return true
		}

		assign[nextVar] = 1
		if search() {
			return true
		}
		assign[nextVar] = -1
		if search() {
			return true
		}
		assign[nextVar] = 0
		undo()
		return false
	}

	if !search() {
		return false, nil
	}
	out := make(map[int]bool, numVars)
	for v := 1; v <= numVars; v++ {
		out[v] = assign[v] == 1
	}
	return true, out
}

// Solve executes the lazy DPLL(T) loop over CNF + QF_EUF + QF_IDL, learning minimal T-conflict
// clauses until either a T-consistent model is certified or propositional UNSAT is proven.
func Solve(req FormulaRequest) (Result, error) {
	if req.NumVars <= 0 || req.NumVars > 4000 {
		return Result{}, errors.New("smt: num_vars must be in [1, 4000]")
	}
	if len(req.Clauses) == 0 {
		return Result{}, errors.New("smt: at least one clause is required")
	}
	for ci, cl := range req.Clauses {
		for _, lit := range cl {
			v := absLit(lit)
			if v == 0 || v > req.NumVars {
				return Result{}, fmt.Errorf("smt: clause %d literal %d out of range [1, %d]", ci, lit, req.NumVars)
			}
		}
	}
	for _, a := range req.EUFAtoms {
		if a.Var <= 0 || a.Var > req.NumVars {
			return Result{}, fmt.Errorf("smt: EUF atom var %d out of range", a.Var)
		}
	}
	for _, a := range req.IDLAtoms {
		if a.Var <= 0 || a.Var > req.NumVars {
			return Result{}, fmt.Errorf("smt: IDL atom var %d out of range", a.Var)
		}
	}
	for _, a := range req.LRAAtoms {
		if a.Var <= 0 || a.Var > req.NumVars {
			return Result{}, fmt.Errorf("smt: LRA atom var %d out of range", a.Var)
		}
	}

	effectiveLRAAtoms := req.LRAAtoms
	effectiveIntVars := append([]string(nil), req.IntVars...)
	if len(req.LRAAtoms) > 0 && len(req.IDLAtoms) > 0 {
		effectiveLRAAtoms = append([]LRAAtom(nil), req.LRAAtoms...)
		seenInt := make(map[string]bool, len(effectiveIntVars))
		for _, iv := range effectiveIntVars {
			seenInt[strings.TrimSpace(iv)] = true
		}
		for _, idl := range req.IDLAtoms {
			effectiveLRAAtoms = append(effectiveLRAAtoms, LRAAtom{
				Var: idl.Var,
				Terms: []LinearTerm{
					{Var: idl.X, Coeff: "1"},
					{Var: idl.Y, Coeff: "-1"},
				},
				RHS: fmt.Sprintf("%d", idl.Bound),
			})
			for _, vn := range []string{idl.X, idl.Y} {
				if !seenInt[vn] {
					seenInt[vn] = true
					effectiveIntVars = append(effectiveIntVars, vn)
				}
			}
		}
	}

	maxLemmas := req.MaxTLemmas
	if maxLemmas <= 0 {
		maxLemmas = 2000
	}

	workClauses := make([][]int, len(req.Clauses))
	for i, c := range req.Clauses {
		workClauses[i] = append([]int(nil), c...)
	}

	dag := newTermDAG()
	for _, a := range req.EUFAtoms {
		dag.intern(a.LHS)
		dag.intern(a.RHS)
	}

	var learned [][]int
	var lastFarkas *FarkasCertificate
	totalCuts := 0
	totalBranches := 0
	dpllCalls := 0

	for step := 0; step <= maxLemmas; step++ {
		dpllCalls++
		sat, bModel := solveBooleanCNF(req.NumVars, workClauses)
		if !sat {
			// Verify every learned T-lemma is genuinely T-unsatisfiable when negated!
			certOK := verifyLearnedLemmas(req, effectiveLRAAtoms, effectiveIntVars, dag, learned)
			return Result{
				Name:                req.Name,
				Satisfiable:         false,
				TheoryLemmasLearned: len(learned),
				TheoryLemmas:        learned,
				Farkas:              lastFarkas,
				LIACutsGenerated:    totalCuts,
				LIABranchesExplored: totalBranches,
				DPLLCalls:           dpllCalls,
				CertificateVerified: certOK,
			}, nil
		}

		posLits := make(map[int]bool, req.NumVars)
		negLits := make(map[int]bool, req.NumVars)
		for v := 1; v <= req.NumVars; v++ {
			if bModel[v] {
				posLits[v] = true
			} else {
				negLits[v] = true
			}
		}

		eufOK, eufLemma, eufClasses := checkEUF(dag, req.EUFAtoms, posLits, negLits)
		if !eufOK {
			learned = append(learned, eufLemma)
			workClauses = append(workClauses, eufLemma)
			continue
		}

		var intModel map[string]int64
		var ratModel map[string]string
		if len(effectiveLRAAtoms) > 0 {
			lraOK, lraLemma, rMod, iMod, fk, cuts, branches, err := checkLRAOrLIA(effectiveLRAAtoms, effectiveIntVars, posLits, negLits)
			if err != nil {
				return Result{}, err
			}
			totalCuts += cuts
			totalBranches += branches
			if fk != nil {
				lastFarkas = fk
			}
			if !lraOK {
				learned = append(learned, lraLemma)
				workClauses = append(workClauses, lraLemma)
				continue
			}
			ratModel = rMod
			intModel = iMod
		} else {
			idlOK, idlLemma, iMod := checkIDL(req.IDLAtoms, posLits, negLits)
			if !idlOK {
				learned = append(learned, idlLemma)
				workClauses = append(workClauses, idlLemma)
				continue
			}
			intModel = iMod
		}

		// All active theories satisfied! Independently verify full model against original formula.
		certOK := verifySatModel(req, bModel, intModel, ratModel, dag)
		return Result{
			Name:                req.Name,
			Satisfiable:         true,
			BoolModel:           bModel,
			IntModel:            intModel,
			RatModel:            ratModel,
			EUFClasses:          eufClasses,
			TheoryLemmasLearned: len(learned),
			TheoryLemmas:        learned,
			LIACutsGenerated:    totalCuts,
			LIABranchesExplored: totalBranches,
			DPLLCalls:           dpllCalls,
			CertificateVerified: certOK,
		}, nil
	}

	return Result{}, errors.New("smt: exceeded max_t_lemmas limit")
}

func verifySatModel(req FormulaRequest, bModel map[int]bool, intModel map[string]int64, ratModel map[string]string, dag *termDAG) bool {
	for _, cl := range req.Clauses {
		sat := false
		for _, lit := range cl {
			val := bModel[absLit(lit)]
			if (lit > 0 && val) || (lit < 0 && !val) {
				sat = true
				break
			}
		}
		if !sat {
			return false
		}
	}
	pos := make(map[int]bool)
	neg := make(map[int]bool)
	for v, val := range bModel {
		if val {
			pos[v] = true
		} else {
			neg[v] = true
		}
	}
	if ok, _, _ := checkEUF(dag, req.EUFAtoms, pos, neg); !ok {
		return false
	}
	for _, a := range req.IDLAtoms {
		xv, okX := intModel[a.X]
		yv, okY := intModel[a.Y]
		if !okX || !okY {
			return false
		}
		if bModel[a.Var] {
			if xv-yv > a.Bound {
				return false
			}
		} else {
			if xv-yv <= a.Bound {
				return false
			}
		}
	}
	if len(req.LRAAtoms) > 0 {
		parsedModel := make(map[string]string, len(ratModel))
		for k, v := range ratModel {
			parsedModel[k] = v
		}
		var activeConstraints []LinearConstraint
		for _, a := range req.LRAAtoms {
			op := "<="
			if bModel[a.Var] {
				if a.Strict {
					op = "<"
				}
			} else {
				op = ">"
				if a.Strict {
					op = ">="
				}
			}
			activeConstraints = append(activeConstraints, LinearConstraint{
				ID:    a.ID,
				Terms: a.Terms,
				Op:    op,
				RHS:   a.RHS,
			})
		}
		if !verifyLRAModelStrings(activeConstraints, parsedModel, req.IntVars) {
			return false
		}
	}
	return true
}

func verifyLearnedLemmas(req FormulaRequest, effectiveLRAAtoms []LRAAtom, effectiveIntVars []string, dag *termDAG, lemmas [][]int) bool {
	for _, lem := range lemmas {
		if len(lem) == 0 {
			return false
		}
		pos := make(map[int]bool)
		neg := make(map[int]bool)
		// Negating clause (l_1 \/ ... \/ l_k) asserts (-l_1 /\ ... /\ -l_k)
		for _, lit := range lem {
			negated := -lit
			if negated > 0 {
				pos[negated] = true
			} else {
				neg[-negated] = true
			}
		}
		eufOK, _, _ := checkEUF(dag, req.EUFAtoms, pos, neg)
		var arithOK bool
		if len(effectiveLRAAtoms) > 0 {
			ok, _, _, _, _, _, _, err := checkLRAOrLIA(effectiveLRAAtoms, effectiveIntVars, pos, neg)
			arithOK = err == nil && ok
		} else {
			idlOK, _, _ := checkIDL(req.IDLAtoms, pos, neg)
			arithOK = idlOK
		}
		if eufOK && arithOK {
			return false
		}
	}
	return true
}

// BuildNelsonOppenF3F5EUFUnsatBenchmark constructs the classic QF_EUF theorem:
//
//	f(f(f(a))) = a  /\  f(f(f(f(f(a))))) = a  /\  f(a) != a
//
// which is T-unsatisfiable because f^3(a)=a => f^5(a)=f^2(a)=a => f^3(a)=f(a)=a.
func BuildNelsonOppenF3F5EUFUnsatBenchmark() FormulaRequest {
	a := Const("a")
	fa := App("f", a)
	f2a := App("f", fa)
	f3a := App("f", f2a)
	f4a := App("f", f3a)
	f5a := App("f", f4a)
	return FormulaRequest{
		Name:    "nelson-oppen-f3-f5-euf-unsat",
		NumVars: 3,
		Clauses: [][]int{
			{1},  // f^3(a) = a
			{2},  // f^5(a) = a
			{-3}, // f(a) != a
		},
		EUFAtoms: []EUFAtom{
			{Var: 1, LHS: f3a, RHS: a},
			{Var: 2, LHS: f5a, RHS: a},
			{Var: 3, LHS: fa, RHS: a},
		},
	}
}

// BuildJobShopDisjunctiveIDLSatBenchmark constructs a disjunctive mutual-exclusion
// scheduling problem in QF_IDL over 3 tasks (A, B, C) sharing a single critical machine
// with durations d_A=3, d_B=2, d_C=4 inside deadline window [0, 9].
func BuildJobShopDisjunctiveIDLSatBenchmark() FormulaRequest {
	return FormulaRequest{
		Name:    "jobshop-disjunctive-idl-sat",
		NumVars: 12,
		Clauses: [][]int{
			// Release times >= 0: ZERO - t_i <= 0
			{1}, {2}, {3},
			// Deadlines: t_A + 3 <= 9 (t_A - ZERO <= 6), t_B + 2 <= 9 (<= 7), t_C + 4 <= 9 (<= 5)
			{4}, {5}, {6},
			// Mutual exclusion disjunctions:
			{7, 8},   // (A before B: t_A - t_B <= -3) OR (B before A: t_B - t_A <= -2)
			{9, 10},  // (A before C: t_A - t_C <= -3) OR (C before A: t_C - t_A <= -4)
			{11, 12}, // (B before C: t_B - t_C <= -2) OR (C before B: t_C - t_B <= -4)
		},
		IDLAtoms: []IDLAtom{
			{Var: 1, X: "ZERO", Y: "tA", Bound: 0},
			{Var: 2, X: "ZERO", Y: "tB", Bound: 0},
			{Var: 3, X: "ZERO", Y: "tC", Bound: 0},
			{Var: 4, X: "tA", Y: "ZERO", Bound: 6},
			{Var: 5, X: "tB", Y: "ZERO", Bound: 7},
			{Var: 6, X: "tC", Y: "ZERO", Bound: 5},
			{Var: 7, X: "tA", Y: "tB", Bound: -3},
			{Var: 8, X: "tB", Y: "tA", Bound: -2},
			{Var: 9, X: "tA", Y: "tC", Bound: -3},
			{Var: 10, X: "tC", Y: "tA", Bound: -4},
			{Var: 11, X: "tB", Y: "tC", Bound: -2},
			{Var: 12, X: "tC", Y: "tB", Bound: -4},
		},
	}
}
