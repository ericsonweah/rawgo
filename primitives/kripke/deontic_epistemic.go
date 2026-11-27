package kripke

import (
	"fmt"
	"sort"
	"strings"
)

// DeonticWorld represents a possible world in a Standard Deontic Logic (KD) or
// Hansson preference-ranked dyadic deontic Kripke structure.
type DeonticWorld struct {
	ID     string   `json:"id"`
	Actual bool     `json:"actual,omitempty"`
	Rank   int      `json:"rank,omitempty"` // 0 = most ideal; higher integer = less ideal (for CTD O(psi | phi))
	Labels []string `json:"labels"`
}

// DeonticFormula represents an SDL (KD) or Dyadic Deontic Logic formula AST.
// Op values: "true", "false", "atom", "not", "and", "or", "implies", "iff",
// "O" (Obligatory), "P" (Permitted), "F" (Forbidden),
// "O_COND" (Dyadic Conditional Obligation O(Left | Right) over minimal-rank Right-worlds).
type DeonticFormula struct {
	Op    string          `json:"op"`
	Atom  string          `json:"atom,omitempty"`
	Left  *DeonticFormula `json:"left,omitempty"`
	Right *DeonticFormula `json:"right,omitempty"`
}

func DAtom(a string) DeonticFormula                   { return DeonticFormula{Op: "atom", Atom: a} }
func DNot(f DeonticFormula) DeonticFormula            { return DeonticFormula{Op: "not", Left: &f} }
func DAnd(l, r DeonticFormula) DeonticFormula         { return DeonticFormula{Op: "and", Left: &l, Right: &r} }
func DOr(l, r DeonticFormula) DeonticFormula          { return DeonticFormula{Op: "or", Left: &l, Right: &r} }
func DImplies(l, r DeonticFormula) DeonticFormula     { return DeonticFormula{Op: "implies", Left: &l, Right: &r} }
func DObligatory(f DeonticFormula) DeonticFormula     { return DeonticFormula{Op: "O", Left: &f} }
func DPermitted(f DeonticFormula) DeonticFormula      { return DeonticFormula{Op: "P", Left: &f} }
func DForbidden(f DeonticFormula) DeonticFormula      { return DeonticFormula{Op: "F", Left: &f} }
func DCondObligatory(psi, givenPhi DeonticFormula) DeonticFormula {
	return DeonticFormula{Op: "O_COND", Left: &psi, Right: &givenPhi}
}

// NamedDeonticProperty pairs a norm identifier with a DeonticFormula.
type NamedDeonticProperty struct {
	Name    string         `json:"name"`
	Formula DeonticFormula `json:"formula"`
}

// DeonticConflictCertificate provides a machine-verifiable Kripke countermodel explanation
// when a deontic norm fails at an actual world.
type DeonticConflictCertificate struct {
	ViolatedNorm             string   `json:"violated_norm"`
	ActualWorld              string   `json:"actual_world"`
	CounterexampleIdealWorld string   `json:"counterexample_ideal_world,omitempty"`
	ActualWorldLabels        []string `json:"actual_world_labels,omitempty"`
	IdealWorldLabels         []string `json:"ideal_world_labels,omitempty"`
	MissingPrerequisites     []string `json:"missing_prerequisites,omitempty"`
	ForbiddenAtomsTriggered  []string `json:"forbidden_atoms_triggered,omitempty"`
	ReparationalObligations  []string `json:"reparational_obligations,omitempty"`
	Explanation              string   `json:"explanation"`
}

// DeonticPropertyResult reports evaluation of a single deontic specification.
type DeonticPropertyResult struct {
	Name                 string                      `json:"name"`
	HoldsInActualWorlds  bool                        `json:"holds_in_actual_worlds"`
	SatisfyingWorlds     []string                    `json:"satisfying_worlds"`
	ViolatingActual      []string                    `json:"violating_actual,omitempty"`
	DualityVerified      bool                        `json:"duality_verified"`
	ConflictCertificates []DeonticConflictCertificate `json:"conflict_certificates,omitempty"`
}

// DeonticCheckRequest specifies a KD / Hansson deontic Kripke model and properties.
// If IdealityEdges is empty, R_D automatically connects every world to all minimum-Rank worlds.
type DeonticCheckRequest struct {
	Worlds        []DeonticWorld         `json:"worlds"`
	IdealityEdges []Transition           `json:"ideality_edges,omitempty"`
	Properties    []NamedDeonticProperty `json:"properties"`
}

// DeonticCheckResult summarizes KD seriality (Axiom D), deontic duality, and property satisfaction.
type DeonticCheckResult struct {
	NumWorlds            int                     `json:"num_worlds"`
	ActualWorlds         []string                `json:"actual_worlds"`
	AxiomDSerialVerified bool                    `json:"axiom_d_serial_verified"`
	AllDualitiesVerified bool                    `json:"all_dualities_verified"`
	AllPropertiesHold    bool                    `json:"all_properties_hold"`
	Results              []DeonticPropertyResult `json:"results"`
}

// CheckDeonticKD evaluates Standard Deontic Logic (KD) and Hansson Dyadic Conditional Obligations
// O(psi | phi), verifying Sahlqvist seriality (Axiom D: O(p) -> P(p)) and modal dualities.
func CheckDeonticKD(req DeonticCheckRequest) (DeonticCheckResult, error) {
	n := len(req.Worlds)
	if n == 0 {
		return DeonticCheckResult{}, fmt.Errorf("kripke: deontic model requires at least one world")
	}
	if len(req.Properties) == 0 {
		return DeonticCheckResult{}, fmt.Errorf("kripke: at least one deontic property is required")
	}

	idxByID := make(map[string]int, n)
	labels := make([]map[string]bool, n)
	var actualIdx []int
	var actualIDs []string
	minRank := req.Worlds[0].Rank

	for i, w := range req.Worlds {
		id := strings.TrimSpace(w.ID)
		if id == "" {
			return DeonticCheckResult{}, fmt.Errorf("kripke: empty world ID at index %d", i)
		}
		if _, dup := idxByID[id]; dup {
			return DeonticCheckResult{}, fmt.Errorf("kripke: duplicate world ID %q", id)
		}
		idxByID[id] = i
		labels[i] = make(map[string]bool, len(w.Labels))
		for _, lb := range w.Labels {
			labels[i][strings.TrimSpace(lb)] = true
		}
		if w.Actual {
			actualIdx = append(actualIdx, i)
			actualIDs = append(actualIDs, id)
		}
		if w.Rank < minRank {
			minRank = w.Rank
		}
	}
	if len(actualIdx) == 0 {
		actualIdx = []int{0}
		actualIDs = []string{req.Worlds[0].ID}
	}

	idealSucc := make([][]int, n)
	if len(req.IdealityEdges) > 0 {
		seen := make(map[[2]int]bool)
		for _, e := range req.IdealityEdges {
			u, okU := idxByID[strings.TrimSpace(e.From)]
			v, okV := idxByID[strings.TrimSpace(e.To)]
			if !okU || !okV {
				return DeonticCheckResult{}, fmt.Errorf("kripke: unknown world in ideality edge %q -> %q", e.From, e.To)
			}
			if !seen[[2]int{u, v}] {
				seen[[2]int{u, v}] = true
				idealSucc[u] = append(idealSucc[u], v)
			}
		}
	} else {
		// Induce R_D from minimal Rank (most deontically ideal worlds)
		var best []int
		for i, w := range req.Worlds {
			if w.Rank == minRank {
				best = append(best, i)
			}
		}
		for u := 0; u < n; u++ {
			idealSucc[u] = append([]int(nil), best...)
		}
	}

	// Axiom D (O phi -> P phi) holds on frame (W, R_D) iff R_D is serial (every world has >=1 ideal successor)
	serialOK := true
	for u := 0; u < n; u++ {
		if len(idealSucc[u]) == 0 {
			serialOK = false
			break
		}
	}

	notSet := func(a []bool) []bool {
		out := make([]bool, n)
		for i := range a {
			out[i] = !a[i]
		}
		return out
	}
	andSet := func(a, b []bool) []bool {
		out := make([]bool, n)
		for i := range a {
			out[i] = a[i] && b[i]
		}
		return out
	}
	orSet := func(a, b []bool) []bool {
		out := make([]bool, n)
		for i := range a {
			out[i] = a[i] || b[i]
		}
		return out
	}
	eqSet := func(a, b []bool) bool {
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	evalO := func(phi []bool) []bool {
		out := make([]bool, n)
		for u := 0; u < n; u++ {
			holdAll := true
			for _, v := range idealSucc[u] {
				if !phi[v] {
					holdAll = false
					break
				}
			}
			out[u] = holdAll
		}
		return out
	}
	evalP := func(phi []bool) []bool {
		out := make([]bool, n)
		for u := 0; u < n; u++ {
			holdAny := false
			for _, v := range idealSucc[u] {
				if phi[v] {
					holdAny = true
					break
				}
			}
			out[u] = holdAny
		}
		return out
	}

	var eval func(f DeonticFormula) ([]bool, error)
	eval = func(f DeonticFormula) ([]bool, error) {
		switch strings.ToUpper(strings.TrimSpace(f.Op)) {
		case "TRUE":
			out := make([]bool, n)
			for i := range out {
				out[i] = true
			}
			return out, nil
		case "FALSE":
			return make([]bool, n), nil
		case "ATOM":
			atom := strings.TrimSpace(f.Atom)
			out := make([]bool, n)
			for i := 0; i < n; i++ {
				out[i] = labels[i][atom]
			}
			return out, nil
		case "NOT":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: deontic NOT requires Left")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			return notSet(l), nil
		case "AND":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: deontic AND requires Left and Right")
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
				return nil, fmt.Errorf("kripke: deontic OR requires Left and Right")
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
				return nil, fmt.Errorf("kripke: deontic IMPLIES requires Left and Right")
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
		case "IFF":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: deontic IFF requires Left and Right")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			r, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			out := make([]bool, n)
			for i := 0; i < n; i++ {
				out[i] = l[i] == r[i]
			}
			return out, nil
		case "O":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: deontic O requires Left")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			return evalO(l), nil
		case "P":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: deontic P requires Left")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			return evalP(l), nil
		case "F":
			// F(phi) == O(not phi)
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: deontic F requires Left")
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			return evalO(notSet(l)), nil
		case "O_COND":
			// Hansson Dyadic Conditional Obligation O(psi | phi):
			// Among all worlds satisfying condition Right (phi), restrict to those of minimal Rank;
			// Left (psi) must hold in every such best phi-world (vacuously true if no phi-world exists).
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: deontic O_COND requires Left (consequent) and Right (antecedent)")
			}
			psi, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			phi, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			bestPhiRank := 0
			hasPhi := false
			for i := 0; i < n; i++ {
				if phi[i] {
					if !hasPhi || req.Worlds[i].Rank < bestPhiRank {
						bestPhiRank = req.Worlds[i].Rank
						hasPhi = true
					}
				}
			}
			holds := true
			if hasPhi {
				for i := 0; i < n; i++ {
					if phi[i] && req.Worlds[i].Rank == bestPhiRank && !psi[i] {
						holds = false
						break
					}
				}
			}
			out := make([]bool, n)
			for i := 0; i < n; i++ {
				out[i] = holds
			}
			return out, nil
		default:
			return nil, fmt.Errorf("kripke: unsupported deontic operator %q", f.Op)
		}
	}

	allHold := true
	allDual := true
	results := make([]DeonticPropertyResult, 0, len(req.Properties))

	for _, prop := range req.Properties {
		sat, err := eval(prop.Formula)
		if err != nil {
			return DeonticCheckResult{}, err
		}
		// Verify Deontic Duality on evaluated proposition S:
		//   P(S) == !O(!S)  AND  F(S) == !P(S)  AND  (if serial) O(S) -> P(S)
		pS := evalP(sat)
		notONotS := notSet(evalO(notSet(sat)))
		fS := evalO(notSet(sat))
		notPS := notSet(pS)
		oS := evalO(sat)
		axiomDOK := true
		if serialOK {
			for i := 0; i < n; i++ {
				if oS[i] && !pS[i] {
					axiomDOK = false
					break
				}
			}
		}
		dualOK := eqSet(pS, notONotS) && eqSet(fS, notPS) && axiomDOK
		if !dualOK {
			allDual = false
		}

		var satIDs []string
		for i := 0; i < n; i++ {
			if sat[i] {
				satIDs = append(satIDs, req.Worlds[i].ID)
			}
		}

		holdsActual := true
		var violating []string
		var certs []DeonticConflictCertificate
		for _, aIdx := range actualIdx {
			if !sat[aIdx] {
				holdsActual = false
				wID := req.Worlds[aIdx].ID
				violating = append(violating, wID)
				counterIdeal := ""
				var idealLbls []string
				if len(idealSucc[aIdx]) > 0 {
					// Pick an ideal successor as witness/reference
					idealIdx := idealSucc[aIdx][0]
					if strings.EqualFold(prop.Formula.Op, "O") && prop.Formula.Left != nil {
						if sub, sErr := eval(*prop.Formula.Left); sErr == nil {
							for _, v := range idealSucc[aIdx] {
								if !sub[v] {
									idealIdx = v
									break
								}
							}
						}
					}
					counterIdeal = req.Worlds[idealIdx].ID
					idealLbls = append([]string(nil), req.Worlds[idealIdx].Labels...)
				}
				certs = append(certs, DeonticConflictCertificate{
					ViolatedNorm:             prop.Name,
					ActualWorld:              wID,
					CounterexampleIdealWorld: counterIdeal,
					ActualWorldLabels:        append([]string(nil), req.Worlds[aIdx].Labels...),
					IdealWorldLabels:         idealLbls,
					Explanation:              fmt.Sprintf("deontic property %q violated at actual world %q (reference ideal world %q)", prop.Name, wID, counterIdeal),
				})
			}
		}
		if !holdsActual {
			allHold = false
		}

		results = append(results, DeonticPropertyResult{
			Name:                 prop.Name,
			HoldsInActualWorlds:  holdsActual,
			SatisfyingWorlds:     satIDs,
			ViolatingActual:      violating,
			DualityVerified:      dualOK,
			ConflictCertificates: certs,
		})
	}

	return DeonticCheckResult{
		NumWorlds:            n,
		ActualWorlds:         actualIDs,
		AxiomDSerialVerified: serialOK,
		AllDualitiesVerified: allDual,
		AllPropertiesHold:    allHold,
		Results:              results,
	}, nil
}

// DeonticNormRule defines a declarative compliance norm for guarding autonomous actions / MCP tools:
//   - Kind "forbid": if all ConditionAtoms hold, TargetAtom is Forbidden (F(TargetAtom)); i.e. compliant worlds cannot assert TargetAtom.
//   - Kind "oblige_prereq": if all ConditionAtoms hold, TargetAtom is Obligatory (O(TargetAtom)); actual execution must satisfy TargetAtom.
//   - Kind "contrary_to_duty": if a primary violation occurs (all ConditionAtoms hold), TargetAtom becomes reparationally obligatory.
type DeonticNormRule struct {
	ID             string   `json:"id"`
	Kind           string   `json:"kind"` // "forbid", "oblige_prereq", "contrary_to_duty"
	ConditionAtoms []string `json:"condition_atoms,omitempty"`
	TargetAtom     string   `json:"target_atom"`
	Description    string   `json:"description,omitempty"`
}

// DeonticActionVerdict reports whether a proposed set of action/context propositions complies with KD norms.
type DeonticActionVerdict struct {
	Allowed              bool                        `json:"allowed"`
	AxiomDSerialVerified bool                        `json:"axiom_d_serial_verified"`
	DualityVerified      bool                        `json:"duality_verified"`
	ViolatedRuleIDs      []string                    `json:"violated_rule_ids,omitempty"`
	ConflictCertificate  *DeonticConflictCertificate `json:"conflict_certificate,omitempty"`
	KDModelReport        DeonticCheckResult          `json:"kd_model_report"`
}

// CheckDeonticActionGuard constructs a two-tier KD Kripke model (ideal compliant world w_ideal at Rank 0
// vs proposed actual execution world w_actual at Rank 1) and checks whether w_actual satisfies all norms.
func CheckDeonticActionGuard(rules []DeonticNormRule, contextAtoms []string, actionAtoms []string) (DeonticActionVerdict, error) {
	actualSet := make(map[string]bool)
	for _, a := range contextAtoms {
		if s := strings.TrimSpace(a); s != "" {
			actualSet[s] = true
		}
	}
	for _, a := range actionAtoms {
		if s := strings.TrimSpace(a); s != "" {
			actualSet[s] = true
		}
	}

	idealSet := make(map[string]bool, len(actualSet))
	for k, v := range actualSet {
		idealSet[k] = v
	}

	condHolds := func(conds []string, m map[string]bool) bool {
		for _, c := range conds {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if strings.HasPrefix(c, "!") {
				if m[strings.TrimSpace(c[1:])] {
					return false
				}
			} else if !m[c] {
				return false
			}
		}
		return true
	}

	var violatedIDs []string
	var missingPrereqs []string
	var forbiddenTriggered []string
	var reparational []string
	var props []NamedDeonticProperty

	for _, r := range rules {
		kind := strings.ToLower(strings.TrimSpace(r.Kind))
		target := strings.TrimSpace(r.TargetAtom)
		if target == "" {
			continue
		}
		active := condHolds(r.ConditionAtoms, actualSet)
		switch kind {
		case "forbid":
			if active {
				delete(idealSet, target)
				// Norm holds in actual world iff O(!target) AND !target in actual world
				props = append(props, NamedDeonticProperty{
					Name:    r.ID,
					Formula: DAnd(DForbidden(DAtom(target)), DNot(DAtom(target))),
				})
				if actualSet[target] {
					violatedIDs = append(violatedIDs, r.ID)
					forbiddenTriggered = append(forbiddenTriggered, target)
				}
			}
		case "oblige_prereq":
			if active {
				idealSet[target] = true
				// Norm holds in actual world iff O(target) AND target in actual world
				props = append(props, NamedDeonticProperty{
					Name:    r.ID,
					Formula: DAnd(DObligatory(DAtom(target)), DAtom(target)),
				})
				if !actualSet[target] {
					violatedIDs = append(violatedIDs, r.ID)
					missingPrereqs = append(missingPrereqs, target)
				}
			}
		case "contrary_to_duty":
			if active && !actualSet[target] {
				reparational = append(reparational, target)
			}
		default:
			return DeonticActionVerdict{}, fmt.Errorf("kripke: unsupported norm rule kind %q", r.Kind)
		}
	}

	if len(props) == 0 {
		props = append(props, NamedDeonticProperty{
			Name:    "vacuous_permissibility",
			Formula: DeonticFormula{Op: "true"},
		})
	}

	toSortedSlice := func(m map[string]bool) []string {
		out := make([]string, 0, len(m))
		for k, v := range m {
			if v {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return out
	}

	kdReq := DeonticCheckRequest{
		Worlds: []DeonticWorld{
			{ID: "w_ideal", Rank: 0, Actual: false, Labels: toSortedSlice(idealSet)},
			{ID: "w_actual", Rank: 1, Actual: true, Labels: toSortedSlice(actualSet)},
		},
		IdealityEdges: []Transition{
			{From: "w_ideal", To: "w_ideal"},
			{From: "w_actual", To: "w_ideal"},
		},
		Properties: props,
	}
	kdRes, err := CheckDeonticKD(kdReq)
	if err != nil {
		return DeonticActionVerdict{}, err
	}

	allowed := kdRes.AllPropertiesHold && len(violatedIDs) == 0
	var cert *DeonticConflictCertificate
	if !allowed {
		cert = &DeonticConflictCertificate{
			ViolatedNorm:             strings.Join(violatedIDs, ","),
			ActualWorld:              "w_actual",
			CounterexampleIdealWorld: "w_ideal",
			ActualWorldLabels:        toSortedSlice(actualSet),
			IdealWorldLabels:         toSortedSlice(idealSet),
			MissingPrerequisites:     missingPrereqs,
			ForbiddenAtomsTriggered:  forbiddenTriggered,
			ReparationalObligations:  reparational,
			Explanation: fmt.Sprintf(
				"KD deontic guard blocked action: violated=[%s] missing_prereqs=[%s] forbidden=[%s] ctd_reparations=[%s]",
				strings.Join(violatedIDs, ","),
				strings.Join(missingPrereqs, ","),
				strings.Join(forbiddenTriggered, ","),
				strings.Join(reparational, ","),
			),
		}
	}

	return DeonticActionVerdict{
		Allowed:              allowed,
		AxiomDSerialVerified: kdRes.AxiomDSerialVerified,
		DualityVerified:      kdRes.AllDualitiesVerified,
		ViolatedRuleIDs:      violatedIDs,
		ConflictCertificate:  cert,
		KDModelReport:        kdRes,
	}, nil
}

// --- Multi-Agent Epistemic Logic (S5_n) & Plaza Public Announcement Logic (PAL) ---

// EpistemicEdge represents an indistinguishability pair (From ~_Agent To) in an epistemic model.
type EpistemicEdge struct {
	Agent string `json:"agent"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// EpistemicFormula represents a multi-agent S5 + Public Announcement Logic (PAL) AST.
// Op values:
//   - Propositional: "true", "false", "atom", "not", "and", "or", "implies", "iff"
//   - Single-agent:  "K" (Agent knows Left), "M" (Agent considers Left epistemically possible)
//   - Multi-agent:   "E" (Everyone in Group knows Left), "D" (Distributed knowledge of Group),
//                    "C" (Common knowledge of Group via transitive fixed point)
//   - Dynamic PAL:   "ANNOUNCE" ([Left!]Right: after public truthful announcement of Left, Right holds)
type EpistemicFormula struct {
	Op    string            `json:"op"`
	Atom  string            `json:"atom,omitempty"`
	Agent string            `json:"agent,omitempty"`
	Group []string          `json:"group,omitempty"`
	Left  *EpistemicFormula `json:"left,omitempty"`
	Right *EpistemicFormula `json:"right,omitempty"`
}

func EAtom(atom string) EpistemicFormula               { return EpistemicFormula{Op: "atom", Atom: atom} }
func ENot(f EpistemicFormula) EpistemicFormula         { return EpistemicFormula{Op: "not", Left: &f} }
func EAnd(l, r EpistemicFormula) EpistemicFormula      { return EpistemicFormula{Op: "and", Left: &l, Right: &r} }
func EOr(l, r EpistemicFormula) EpistemicFormula       { return EpistemicFormula{Op: "or", Left: &l, Right: &r} }
func EImplies(l, r EpistemicFormula) EpistemicFormula  { return EpistemicFormula{Op: "implies", Left: &l, Right: &r} }
func EKnows(agent string, f EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "K", Agent: agent, Left: &f}
}
func EPossible(agent string, f EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "M", Agent: agent, Left: &f}
}
func EEveryone(group []string, f EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "E", Group: group, Left: &f}
}
func EDistributed(group []string, f EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "D", Group: group, Left: &f}
}
func ECommon(group []string, f EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "C", Group: group, Left: &f}
}
func EAnnounce(announcement, consequent EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "ANNOUNCE", Left: &announcement, Right: &consequent}
}

// NamedEpistemicProperty pairs a name with an EpistemicFormula.
type NamedEpistemicProperty struct {
	Name    string           `json:"name"`
	Formula EpistemicFormula `json:"formula"`
}

// EpistemicCheckRequest specifies a multi-agent epistemic Kripke model and S5/PAL properties.
type EpistemicCheckRequest struct {
	Worlds      []State                  `json:"worlds"`
	Agents      []string                 `json:"agents"`
	Relations   []EpistemicEdge          `json:"relations"`
	AutoCloseS5 bool                     `json:"auto_close_s5"`
	Properties  []NamedEpistemicProperty `json:"properties"`
}

// EpistemicPropertyResult reports evaluation of one S5/PAL specification.
type EpistemicPropertyResult struct {
	Name                   string   `json:"name"`
	HoldsInDesignatedWorld bool     `json:"holds_in_designated_world"`
	SatisfyingWorlds       []string `json:"satisfying_worlds"`
	ViolatingDesignated    []string `json:"violating_designated,omitempty"`
}

// EpistemicCheckResult summarizes S5 equivalence axioms (T, 4, 5) and PAL property evaluations.
type EpistemicCheckResult struct {
	NumWorlds               int                       `json:"num_worlds"`
	Agents                  []string                  `json:"agents"`
	DesignatedWorlds        []string                  `json:"designated_worlds"`
	S5EquivalenceVerified   bool                      `json:"s5_equivalence_verified"`
	AllPropertiesHold       bool                      `json:"all_properties_hold"`
	Results                 []EpistemicPropertyResult `json:"results"`
}

// CheckEpistemicS5 evaluates Multi-Agent Epistemic Logic (S5_n: K_a, M_a, E_G, D_G, C_G)
// and Plaza's Dynamic Public Announcement Logic ([psi!]phi) over explicit Kripke structures.
func CheckEpistemicS5(req EpistemicCheckRequest) (EpistemicCheckResult, error) {
	n := len(req.Worlds)
	if n == 0 {
		return EpistemicCheckResult{}, fmt.Errorf("kripke: epistemic model requires at least one world")
	}
	if len(req.Agents) == 0 {
		return EpistemicCheckResult{}, fmt.Errorf("kripke: epistemic model requires at least one agent")
	}
	if len(req.Properties) == 0 {
		return EpistemicCheckResult{}, fmt.Errorf("kripke: at least one epistemic property is required")
	}

	idxByID := make(map[string]int, n)
	labels := make([]map[string]bool, n)
	var desigIdx []int
	var desigIDs []string
	for i, w := range req.Worlds {
		id := strings.TrimSpace(w.ID)
		if id == "" {
			return EpistemicCheckResult{}, fmt.Errorf("kripke: empty world ID at index %d", i)
		}
		idxByID[id] = i
		labels[i] = make(map[string]bool, len(w.Labels))
		for _, lb := range w.Labels {
			labels[i][strings.TrimSpace(lb)] = true
		}
		if w.Initial {
			desigIdx = append(desigIdx, i)
			desigIDs = append(desigIDs, id)
		}
	}
	if len(desigIdx) == 0 {
		desigIdx = []int{0}
		desigIDs = []string{req.Worlds[0].ID}
	}

	agentIdx := make(map[string]int, len(req.Agents))
	agents := make([]string, 0, len(req.Agents))
	for _, a := range req.Agents {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if _, dup := agentIdx[a]; !dup {
			agentIdx[a] = len(agents)
			agents = append(agents, a)
		}
	}
	numAgents := len(agents)

	// rel[a][u][v] == true iff u ~_a v
	rel := make([][][]bool, numAgents)
	for a := 0; a < numAgents; a++ {
		rel[a] = make([][]bool, n)
		for u := 0; u < n; u++ {
			rel[a][u] = make([]bool, n)
		}
	}
	for _, e := range req.Relations {
		ai, okA := agentIdx[strings.TrimSpace(e.Agent)]
		u, okU := idxByID[strings.TrimSpace(e.From)]
		v, okV := idxByID[strings.TrimSpace(e.To)]
		if !okA || !okU || !okV {
			return EpistemicCheckResult{}, fmt.Errorf("kripke: invalid epistemic edge agent=%q %q->%q", e.Agent, e.From, e.To)
		}
		rel[ai][u][v] = true
	}

	if req.AutoCloseS5 {
		for a := 0; a < numAgents; a++ {
			for u := 0; u < n; u++ {
				rel[a][u][u] = true
			}
			for u := 0; u < n; u++ {
				for v := 0; v < n; v++ {
					if rel[a][u][v] {
						rel[a][v][u] = true
					}
				}
			}
			// Floyd-Warshall transitive closure
			for k := 0; k < n; k++ {
				for u := 0; u < n; u++ {
					if !rel[a][u][k] {
						continue
					}
					for v := 0; v < n; v++ {
						if rel[a][k][v] {
							rel[a][u][v] = true
						}
					}
				}
			}
		}
	}

	// Verify S5 Equivalence Relation Axioms across all agents:
	//   - T (Reflexive):  u ~ u
	//   - B (Symmetric):  u ~ v => v ~ u
	//   - 4 (Transitive): u ~ k & k ~ v => u ~ v  (together with B implies 5 Euclidean!)
	s5OK := true
	for a := 0; a < numAgents && s5OK; a++ {
		for u := 0; u < n && s5OK; u++ {
			if !rel[a][u][u] {
				s5OK = false
				break
			}
			for v := 0; v < n && s5OK; v++ {
				if rel[a][u][v] != rel[a][v][u] {
					s5OK = false
					break
				}
				if rel[a][u][v] {
					for w := 0; w < n; w++ {
						if rel[a][v][w] && !rel[a][u][w] {
							s5OK = false
							break
						}
					}
				}
			}
		}
	}

	resolveGroup := func(grp []string) ([]int, error) {
		if len(grp) == 0 {
			all := make([]int, numAgents)
			for i := 0; i < numAgents; i++ {
				all[i] = i
			}
			return all, nil
		}
		out := make([]int, 0, len(grp))
		for _, g := range grp {
			ai, ok := agentIdx[strings.TrimSpace(g)]
			if !ok {
				return nil, fmt.Errorf("kripke: unknown epistemic agent %q", g)
			}
			out = append(out, ai)
		}
		return out, nil
	}

	// Recursive evaluator parameterized by active submodel mask active[0..n-1] for PAL [psi!]phi!
	var evalMask func(f EpistemicFormula, active []bool) ([]bool, error)
	evalMask = func(f EpistemicFormula, active []bool) ([]bool, error) {
		out := make([]bool, n)
		switch strings.ToUpper(strings.TrimSpace(f.Op)) {
		case "TRUE":
			for u := 0; u < n; u++ {
				out[u] = active[u]
			}
			return out, nil
		case "FALSE":
			return out, nil
		case "ATOM":
			atom := strings.TrimSpace(f.Atom)
			for u := 0; u < n; u++ {
				out[u] = active[u] && labels[u][atom]
			}
			return out, nil
		case "NOT":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: epistemic NOT requires Left")
			}
			l, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = active[u] && !l[u]
			}
			return out, nil
		case "AND":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: epistemic AND requires Left and Right")
			}
			l, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			r, err := evalMask(*f.Right, active)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = active[u] && l[u] && r[u]
			}
			return out, nil
		case "OR":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: epistemic OR requires Left and Right")
			}
			l, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			r, err := evalMask(*f.Right, active)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = active[u] && (l[u] || r[u])
			}
			return out, nil
		case "IMPLIES":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: epistemic IMPLIES requires Left and Right")
			}
			l, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			r, err := evalMask(*f.Right, active)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = active[u] && (!l[u] || r[u])
			}
			return out, nil
		case "IFF":
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: epistemic IFF requires Left and Right")
			}
			l, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			r, err := evalMask(*f.Right, active)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = active[u] && (l[u] == r[u])
			}
			return out, nil
		case "K":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: K requires Left")
			}
			ai, ok := agentIdx[strings.TrimSpace(f.Agent)]
			if !ok {
				return nil, fmt.Errorf("kripke: unknown agent %q in K", f.Agent)
			}
			l, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				if !active[u] {
					continue
				}
				knows := true
				for v := 0; v < n; v++ {
					if active[v] && rel[ai][u][v] && !l[v] {
						knows = false
						break
					}
				}
				out[u] = knows
			}
			return out, nil
		case "M", "POSSIBLE":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: M requires Left")
			}
			ai, ok := agentIdx[strings.TrimSpace(f.Agent)]
			if !ok {
				return nil, fmt.Errorf("kripke: unknown agent %q in M", f.Agent)
			}
			l, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				if !active[u] {
					continue
				}
				for v := 0; v < n; v++ {
					if active[v] && rel[ai][u][v] && l[v] {
						out[u] = true
						break
					}
				}
			}
			return out, nil
		case "E":
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: E requires Left")
			}
			grp, err := resolveGroup(f.Group)
			if err != nil {
				return nil, err
			}
			l, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				if !active[u] {
					continue
				}
				everyone := true
				for _, ai := range grp {
					for v := 0; v < n; v++ {
						if active[v] && rel[ai][u][v] && !l[v] {
							everyone = false
							break
						}
					}
					if !everyone {
						break
					}
				}
				out[u] = everyone
			}
			return out, nil
		case "D":
			// Distributed Knowledge D_G(phi): holds at u iff for all active v with (forall a in G: u ~_a v), phi(v) holds.
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: D requires Left")
			}
			grp, err := resolveGroup(f.Group)
			if err != nil {
				return nil, err
			}
			l, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				if !active[u] {
					continue
				}
				distOK := true
				for v := 0; v < n; v++ {
					if !active[v] {
						continue
					}
					inInter := true
					for _, ai := range grp {
						if !rel[ai][u][v] {
							inInter = false
							break
						}
					}
					if inInter && !l[v] {
						distOK = false
						break
					}
				}
				out[u] = distOK
			}
			return out, nil
		case "C":
			// Common Knowledge C_G(phi): greatest fixed point nu Z. E_G(phi ^ Z).
			if f.Left == nil {
				return nil, fmt.Errorf("kripke: C requires Left")
			}
			grp, err := resolveGroup(f.Group)
			if err != nil {
				return nil, err
			}
			phi, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			z := make([]bool, n)
			for u := 0; u < n; u++ {
				z[u] = active[u]
			}
			for {
				changed := false
				nextZ := make([]bool, n)
				for u := 0; u < n; u++ {
					if !active[u] {
						continue
					}
					okU := true
					for _, ai := range grp {
						for v := 0; v < n; v++ {
							if active[v] && rel[ai][u][v] && !(phi[v] && z[v]) {
								okU = false
								break
							}
						}
						if !okU {
							break
						}
					}
					nextZ[u] = okU
					if nextZ[u] != z[u] {
						changed = true
					}
				}
				z = nextZ
				if !changed {
					break
				}
			}
			return z, nil
		case "ANNOUNCE":
			// Plaza Public Announcement [psi!]phi:
			// M, u |= [psi!]phi  <=>  (M, u |= psi  ==>  M|psi, u |= phi)
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: ANNOUNCE requires Left (announcement) and Right (consequent)")
			}
			psi, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			subPhi, err := evalMask(*f.Right, psi)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				if !active[u] {
					continue
				}
				out[u] = !psi[u] || subPhi[u]
			}
			return out, nil
		case "CAN_ANNOUNCE":
			// Dual diamond public announcement <psi!>phi:
			// M, u |= <psi!>phi  <=>  (M, u |= psi  &&  M|psi, u |= phi)
			if f.Left == nil || f.Right == nil {
				return nil, fmt.Errorf("kripke: CAN_ANNOUNCE requires Left (announcement) and Right (consequent)")
			}
			psi, err := evalMask(*f.Left, active)
			if err != nil {
				return nil, err
			}
			subPhi, err := evalMask(*f.Right, psi)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = active[u] && psi[u] && subPhi[u]
			}
			return out, nil
		default:
			return nil, fmt.Errorf("kripke: unsupported epistemic operator %q", f.Op)
		}
	}

	fullActive := make([]bool, n)
	for i := 0; i < n; i++ {
		fullActive[i] = true
	}

	allHold := true
	results := make([]EpistemicPropertyResult, 0, len(req.Properties))
	for _, prop := range req.Properties {
		sat, err := evalMask(prop.Formula, fullActive)
		if err != nil {
			return EpistemicCheckResult{}, err
		}
		var satIDs []string
		for i := 0; i < n; i++ {
			if sat[i] {
				satIDs = append(satIDs, req.Worlds[i].ID)
			}
		}
		holdsDesig := true
		var violating []string
		for _, idx := range desigIdx {
			if !sat[idx] {
				holdsDesig = false
				violating = append(violating, req.Worlds[idx].ID)
			}
		}
		if !holdsDesig {
			allHold = false
		}
		results = append(results, EpistemicPropertyResult{
			Name:                   prop.Name,
			HoldsInDesignatedWorld: holdsDesig,
			SatisfyingWorlds:       satIDs,
			ViolatingDesignated:    violating,
		})
	}

	return EpistemicCheckResult{
		NumWorlds:             n,
		Agents:                agents,
		DesignatedWorlds:      desigIDs,
		S5EquivalenceVerified: s5OK,
		AllPropertiesHold:     allHold,
		Results:               results,
	}, nil
}

// BuildChisholmCTDBenchmark constructs Roderick Chisholm's (1963) Contrary-to-Duty Paradox
// in Hansson's preference-ranked dyadic deontic semantics without explosion:
//   - Rank 0 (Ideal):       go_assist & tell_coming
//   - Rank 1 (Sub-ideal):   !go_assist & !tell_coming  (reparational best world given !go_assist)
//   - Rank 2 (Worst):       !go_assist & tell_coming   (neither assists nor refrains from false notice)
//   - Rank 2 (Sub-optimal): go_assist & !tell_coming
func BuildChisholmCTDBenchmark() DeonticCheckRequest {
	return DeonticCheckRequest{
		Worlds: []DeonticWorld{
			{ID: "w_go_tell", Rank: 0, Labels: []string{"go", "tell"}},
			{ID: "w_notgo_nottell", Rank: 1, Actual: true, Labels: nil},
			{ID: "w_go_nottell", Rank: 2, Labels: []string{"go"}},
			{ID: "w_notgo_tell", Rank: 2, Labels: []string{"tell"}},
		},
		Properties: []NamedDeonticProperty{
			{Name: "1_primary_O_go", Formula: DObligatory(DAtom("go"))},
			{Name: "2_conditional_O_tell_given_go", Formula: DCondObligatory(DAtom("tell"), DAtom("go"))},
			{Name: "3_ctd_O_not_tell_given_not_go", Formula: DCondObligatory(DNot(DAtom("tell")), DNot(DAtom("go")))},
			{Name: "4_actual_fact_not_go", Formula: DNot(DAtom("go"))},
		},
	}
}

// BuildMuddyChildrenPALBenchmark constructs the classic n-agent Muddy Children puzzle with k muddy foreheads
// (agents 1..k muddy in the designated initial world), verifying via Public Announcement Logic (PAL) that:
//  1. After announcing "at least one child is muddy", if k==2 and n>=2:
//     - Before round-1 ignorance announcement, child 1 does NOT know m_1.
//     - After announcing (at_least_one_muddy), followed by announcing "nobody knows their own status",
//       ALL muddy children achieve Common Knowledge that they are muddy!
func BuildMuddyChildrenPALBenchmark(nAgents, kMuddy int) EpistemicCheckRequest {
	if nAgents < 2 {
		nAgents = 3
	}
	if kMuddy < 1 || kMuddy > nAgents {
		kMuddy = 2
	}
	agents := make([]string, nAgents)
	for i := 0; i < nAgents; i++ {
		agents[i] = fmt.Sprintf("a%d", i+1)
	}

	numWorlds := 1 << uint(nAgents)
	worlds := make([]State, numWorlds)
	actualMask := (1 << uint(kMuddy)) - 1
	for mask := 0; mask < numWorlds; mask++ {
		var bits strings.Builder
		var lbls []string
		for i := 0; i < nAgents; i++ {
			if (mask & (1 << uint(i))) != 0 {
				bits.WriteByte('1')
				lbls = append(lbls, fmt.Sprintf("m%d", i+1))
			} else {
				bits.WriteByte('0')
			}
		}
		worlds[mask] = State{
			ID:      "w_" + bits.String(),
			Initial: mask == actualMask,
			Labels:  lbls,
		}
	}

	// Agent i cannot observe bit i, so u ~_{a_i} v iff u and v agree on all bits j != i
	var edges []EpistemicEdge
	for i := 0; i < nAgents; i++ {
		ag := agents[i]
		bit := 1 << uint(i)
		for mask := 0; mask < numWorlds; mask++ {
			edges = append(edges,
				EpistemicEdge{Agent: ag, From: worlds[mask].ID, To: worlds[mask].ID},
				EpistemicEdge{Agent: ag, From: worlds[mask].ID, To: worlds[mask^bit].ID},
			)
		}
	}

	// Father's public announcement: V_{i=1..n} m_i ("at least one child has mud on their forehead")
	atLeastOne := EAtom("m1")
	for i := 2; i <= nAgents; i++ {
		atLeastOne = EOr(atLeastOne, EAtom(fmt.Sprintf("m%d", i)))
	}

	// Ignorance announcement: /\_{i=1..n} (!K_{a_i}(m_i) /\ !K_{a_i}(!m_i))
	knowsOwn := func(idx int) EpistemicFormula {
		ag := fmt.Sprintf("a%d", idx)
		mi := EAtom(fmt.Sprintf("m%d", idx))
		return EOr(EKnows(ag, mi), EKnows(ag, ENot(mi)))
	}
	nobodyKnows := ENot(knowsOwn(1))
	for i := 2; i <= nAgents; i++ {
		nobodyKnows = EAnd(nobodyKnows, ENot(knowsOwn(i)))
	}

	// Goal after kMuddy-1 rounds of ignorance announcements: Common Knowledge among muddy children of m1 /\ ... /\ m_k
	allMuddyFact := EAtom("m1")
	muddyGroup := []string{"a1"}
	for i := 2; i <= kMuddy; i++ {
		allMuddyFact = EAnd(allMuddyFact, EAtom(fmt.Sprintf("m%d", i)))
		muddyGroup = append(muddyGroup, fmt.Sprintf("a%d", i))
	}
	goal := ECommon(muddyGroup, allMuddyFact)
	for round := 0; round < kMuddy-1; round++ {
		goal = EAnnounce(nobodyKnows, goal)
	}
	palTheorem := EAnnounce(atLeastOne, goal)

	return EpistemicCheckRequest{
		Worlds:      worlds,
		Agents:      agents,
		Relations:   edges,
		AutoCloseS5: true,
		Properties: []NamedEpistemicProperty{
			{
				Name:    "initial_a1_does_not_know_own_mud",
				Formula: ENot(knowsOwn(1)),
			},
			{
				Name:    "distributed_knowledge_identifies_exact_mud_immediately",
				Formula: EDistributed(agents, allMuddyFact),
			},
			{
				Name:    "pal_announcements_yield_common_knowledge_at_round_k",
				Formula: palTheorem,
			},
		},
	}
}
