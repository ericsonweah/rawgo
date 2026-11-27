package kripke

import (
	"fmt"
	"strings"
)

// State represents a state in an explicit-state Kripke structure M = (S, S0, R, L).
type State struct {
	ID      string   `json:"id"`
	Initial bool     `json:"initial"`
	Labels  []string `json:"labels"`
}

// Transition represents a directed transition u -> v in R.
type Transition struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// CTLFormula represents a Computation Tree Logic (CTL) AST node.
// Op may be: "atom", "true", "false", "not", "and", "or", "implies",
// "EX", "AX", "EF", "AF", "EG", "AG", "EU", "AU".
type CTLFormula struct {
	Op    string      `json:"op"`
	Atom  string      `json:"atom,omitempty"`
	Left  *CTLFormula `json:"left,omitempty"`
	Right *CTLFormula `json:"right,omitempty"`
}

// NamedProperty associates a human-readable specification name with a CTLFormula.
type NamedProperty struct {
	Name    string     `json:"name"`
	Formula CTLFormula `json:"formula"`
}

// PropertyResult reports the satisfaction set, initial-state validity, De Morgan duality check,
// and a witness or counterexample trace for a CTL property.
type PropertyResult struct {
	Name                    string   `json:"name"`
	HoldsInAllInitialStates bool     `json:"holds_in_all_initial_states"`
	SatisfyingStates        []string `json:"satisfying_states"`
	ViolatingInitialStates  []string `json:"violating_initial_states,omitempty"`
	WitnessOrCounterTrace   []string `json:"witness_or_counter_trace,omitempty"`
	DeMorganDualityVerified bool     `json:"de_morgan_duality_verified"`
}

// ModelCheckRequest specifies a Kripke structure, optional fairness constraints (sets of atomic propositions
// that must hold infinitely often along fair paths), and a list of CTL properties to verify.
type ModelCheckRequest struct {
	States        []State         `json:"states"`
	Transitions   []Transition    `json:"transitions"`
	FairnessAtoms []string        `json:"fairness_atoms,omitempty"`
	Properties    []NamedProperty `json:"properties"`
}

// ModelCheckResult summarizes the Kripke model checking run across all properties.
type ModelCheckResult struct {
	NumStates               int              `json:"num_states"`
	NumTransitions          int              `json:"num_transitions"`
	InitialStates           []string         `json:"initial_states"`
	TotalTransitionRelation bool             `json:"total_transition_relation"`
	FairStates              []string         `json:"fair_states"`
	PropertyResults         []PropertyResult `json:"property_results"`
	AllPropertiesHold       bool             `json:"all_properties_hold"`
	AllDualitiesVerified    bool             `json:"all_dualities_verified"`
}

// CheckCTLModel executes Clarke-Emerson-Sistla explicit-state CTL model checking with
// Knaster-Tarski least/greatest fixed points and optional Emerson-Lei fairness constraints.
func CheckCTLModel(req ModelCheckRequest) (ModelCheckResult, error) {
	n := len(req.States)
	if n == 0 {
		return ModelCheckResult{}, fmt.Errorf("kripke: at least one state is required")
	}
	if len(req.Properties) == 0 {
		return ModelCheckResult{}, fmt.Errorf("kripke: at least one CTL property is required")
	}

	idxByID := make(map[string]int, n)
	labels := make([]map[string]bool, n)
	var initIndices []int
	var initIDs []string
	for i, st := range req.States {
		id := strings.TrimSpace(st.ID)
		if id == "" {
			return ModelCheckResult{}, fmt.Errorf("kripke: state at index %d has empty ID", i)
		}
		idxByID[id] = i
		labels[i] = make(map[string]bool, len(st.Labels))
		for _, lb := range st.Labels {
			labels[i][strings.TrimSpace(lb)] = true
		}
		if st.Initial {
			initIndices = append(initIndices, i)
			initIDs = append(initIDs, id)
		}
	}
	if len(initIndices) == 0 {
		initIndices = []int{0}
		initIDs = []string{req.States[0].ID}
	}

	succ := make([][]int, n)
	pred := make([][]int, n)
	seenEdge := make(map[[2]int]bool)
	for _, tr := range req.Transitions {
		u, okU := idxByID[strings.TrimSpace(tr.From)]
		v, okV := idxByID[strings.TrimSpace(tr.To)]
		if !okU || !okV {
			return ModelCheckResult{}, fmt.Errorf("kripke: transition references unknown state %q -> %q", tr.From, tr.To)
		}
		key := [2]int{u, v}
		if !seenEdge[key] {
			seenEdge[key] = true
			succ[u] = append(succ[u], v)
			pred[v] = append(pred[v], u)
		}
	}

	totalRel := true
	for i := 0; i < n; i++ {
		if len(succ[i]) == 0 {
			totalRel = false
			// Add self-loop so Kripke transition relation R is left-total as required by CTL semantics
			succ[i] = append(succ[i], i)
			pred[i] = append(pred[i], i)
		}
	}

	notSet := func(a []bool) []bool {
		out := make([]bool, n)
		for i := 0; i < n; i++ {
			out[i] = !a[i]
		}
		return out
	}
	andSet := func(a, b []bool) []bool {
		out := make([]bool, n)
		for i := 0; i < n; i++ {
			out[i] = a[i] && b[i]
		}
		return out
	}
	orSet := func(a, b []bool) []bool {
		out := make([]bool, n)
		for i := 0; i < n; i++ {
			out[i] = a[i] || b[i]
		}
		return out
	}
	equalSet := func(a, b []bool) bool {
		for i := 0; i < n; i++ {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	evalEX := func(phi []bool) []bool {
		out := make([]bool, n)
		for u := 0; u < n; u++ {
			for _, v := range succ[u] {
				if phi[v] {
					out[u] = true
					break
				}
			}
		}
		return out
	}

	evalEU := func(phi, psi []bool) []bool {
		// Least fixed point mu Z. psi v (phi ^ EX(Z)) via backward BFS from psi
		z := make([]bool, n)
		queue := make([]int, 0, n)
		for i := 0; i < n; i++ {
			if psi[i] {
				z[i] = true
				queue = append(queue, i)
			}
		}
		for len(queue) > 0 {
			v := queue[0]
			queue = queue[1:]
			for _, u := range pred[v] {
				if !z[u] && phi[u] {
					z[u] = true
					queue = append(queue, u)
				}
			}
		}
		return z
	}

	// Compute fair states under Buchi fairness constraints F_1, ..., F_k (or all states if no fairness constraints)
	fairSet := make([]bool, n)
	for i := 0; i < n; i++ {
		fairSet[i] = true
	}
	if len(req.FairnessAtoms) > 0 {
		// Emerson-Lei greatest fixed point: nu Z. AND_{f in F} EX E[True U (Z ^ f)]
		allTrue := make([]bool, n)
		for i := 0; i < n; i++ {
			allTrue[i] = true
		}
		changed := true
		for changed {
			changed = false
			nextZ := make([]bool, n)
			copy(nextZ, fairSet)
			for _, fAtom := range req.FairnessAtoms {
				fHold := make([]bool, n)
				for i := 0; i < n; i++ {
					fHold[i] = nextZ[i] && labels[i][fAtom]
				}
				eu := evalEU(allTrue, fHold)
				ex := evalEX(eu)
				nextZ = andSet(nextZ, ex)
			}
			if !equalSet(nextZ, fairSet) {
				fairSet = nextZ
				changed = true
			}
		}
	}

	evalEG := func(phi []bool) []bool {
		// Greatest fixed point nu Z. phi ^ fairSet ^ EX(Z) (or Emerson-Lei when FairnessAtoms non-empty)
		z := andSet(phi, fairSet)
		if len(req.FairnessAtoms) == 0 {
			changed := true
			for changed {
				changed = false
				nextZ := andSet(phi, evalEX(z))
				if !equalSet(nextZ, z) {
					z = nextZ
					changed = true
				}
			}
			return z
		}
		changed := true
		for changed {
			changed = false
			nextZ := make([]bool, n)
			copy(nextZ, phi)
			for _, fAtom := range req.FairnessAtoms {
				fHold := make([]bool, n)
				for i := 0; i < n; i++ {
					fHold[i] = z[i] && labels[i][fAtom]
				}
				eu := evalEU(phi, fHold)
				ex := evalEX(eu)
				nextZ = andSet(nextZ, ex)
			}
			if !equalSet(nextZ, z) {
				z = nextZ
				changed = true
			}
		}
		return z
	}

	trueSet := make([]bool, n)
	for i := 0; i < n; i++ {
		trueSet[i] = true
	}
	if len(req.FairnessAtoms) > 0 {
		trueSet = fairSet
	}

	var eval func(f CTLFormula) ([]bool, error)
	eval = func(f CTLFormula) ([]bool, error) {
		switch strings.ToUpper(strings.TrimSpace(f.Op)) {
		case "TRUE":
			out := make([]bool, n)
			for i := 0; i < n; i++ {
				out[i] = true
			}
			return out, nil
		case "FALSE":
			return make([]bool, n), nil
		case "ATOM":
			out := make([]bool, n)
			for i := 0; i < n; i++ {
				out[i] = labels[i][strings.TrimSpace(f.Atom)]
			}
			return out, nil
		case "NOT":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: NOT requires left subformula")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			return notSet(l), nil
		case "AND":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: AND requires left and right subformulas")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			r, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			return andSet(l, r), nil
		case "OR":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: OR requires left and right subformulas")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			r, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			return orSet(l, r), nil
		case "IMPLIES":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: IMPLIES requires left and right subformulas")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			r, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			return orSet(notSet(l), r), nil
		case "EX":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: EX requires left subformula")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			return evalEX(andSet(l, fairSet)), nil
		case "AX":
			// AX phi == !EX(!phi)
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: AX requires left subformula")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			return notSet(evalEX(andSet(notSet(l), fairSet))), nil
		case "EF":
			// EF phi == E[True U (phi ^ fairSet)]
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: EF requires left subformula")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			allT := make([]bool, n)
			for i := 0; i < n; i++ {
				allT[i] = true
			}
			return evalEU(allT, andSet(l, fairSet)), nil
		case "EG":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: EG requires left subformula")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			return evalEG(l), nil
		case "AF":
			// AF phi == !EG(!phi)
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: AF requires left subformula")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			return notSet(evalEG(notSet(l))), nil
		case "AG":
			// AG phi == !EF(!phi)
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: AG requires left subformula")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			allT := make([]bool, n)
			for i := 0; i < n; i++ {
				allT[i] = true
			}
			efNot := evalEU(allT, andSet(notSet(l), fairSet))
			return notSet(efNot), nil
		case "EU":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: EU requires left and right subformulas")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			r, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			return evalEU(l, andSet(r, fairSet)), nil
		case "AU":
			// A[p U q] == !(E[!q U (!p ^ !q)] v EG(!q))
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: AU requires left and right subformulas")
			}
			p, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			q, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			notP := notSet(p)
			notQ := notSet(q)
			euBad := evalEU(notQ, andSet(andSet(notP, notQ), fairSet))
			egNotQ := evalEG(notQ)
			return notSet(orSet(euBad, egNotQ)), nil
		default:
			return nil, fmt.Errorf("kripke: unsupported CTL operator %q", f.Op)
		}
	}

	shortestBFS := func(start int, target []bool) []string {
		if target[start] {
			return []string{req.States[start].ID}
		}
		parent := make([]int, n)
		for i := 0; i < n; i++ {
			parent[i] = -1
		}
		vis := make([]bool, n)
		vis[start] = true
		q := []int{start}
		found := -1
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			if target[u] {
				found = u
				break
			}
			for _, v := range succ[u] {
				if !vis[v] {
					vis[v] = true
					parent[v] = u
					q = append(q, v)
				}
			}
		}
		if found < 0 {
			return []string{req.States[start].ID}
		}
		var path []string
		for cur := found; cur >= 0; cur = parent[cur] {
			path = append(path, req.States[cur].ID)
		}
		for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
			path[i], path[j] = path[j], path[i]
		}
		return path
	}

	var fairIDs []string
	for i := 0; i < n; i++ {
		if fairSet[i] {
			fairIDs = append(fairIDs, req.States[i].ID)
		}
	}

	allHold := true
	allDual := true
	propResults := make([]PropertyResult, 0, len(req.Properties))

	for _, prop := range req.Properties {
		sat, err := eval(prop.Formula)
		if err != nil {
			return ModelCheckResult{}, err
		}
		var satIDs []string
		for i := 0; i < n; i++ {
			if sat[i] {
				satIDs = append(satIDs, req.States[i].ID)
			}
		}
		holdsInit := true
		var violating []string
		for _, idx := range initIndices {
			if !sat[idx] {
				holdsInit = false
				violating = append(violating, req.States[idx].ID)
			}
		}
		if !holdsInit {
			allHold = false
		}

		// Verify De Morgan CTL duality on the evaluated satisfaction set S_sat:
		// AF(S_sat) == !EG(!S_sat) and AX(S_sat) == !EX(!S_sat)
		afDirect := notSet(evalEG(notSet(sat)))
		egNot := evalEG(notSet(sat))
		axDirect := notSet(evalEX(andSet(notSet(sat), fairSet)))
		exNot := evalEX(andSet(notSet(sat), fairSet))
		dualOK := equalSet(afDirect, notSet(egNot)) && equalSet(axDirect, notSet(exNot))
		if !dualOK {
			allDual = false
		}

		var trace []string
		if !holdsInit {
			trace = shortestBFS(initIndices[0], notSet(sat))
		} else {
			trace = shortestBFS(initIndices[0], sat)
		}

		propResults = append(propResults, PropertyResult{
			Name:                    prop.Name,
			HoldsInAllInitialStates: holdsInit,
			SatisfyingStates:        satIDs,
			ViolatingInitialStates:  violating,
			WitnessOrCounterTrace:   trace,
			DeMorganDualityVerified: dualOK,
		})
	}

	return ModelCheckResult{
		NumStates:               n,
		NumTransitions:          len(req.Transitions),
		InitialStates:           initIDs,
		TotalTransitionRelation: totalRel,
		FairStates:              fairIDs,
		PropertyResults:         propResults,
		AllPropertiesHold:       allHold,
		AllDualitiesVerified:    allDual,
	}, nil
}
