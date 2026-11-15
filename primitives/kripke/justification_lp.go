package kripke

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrLPInvalidFormula indicates a malformed LPFormula or ProofTerm AST.
	ErrLPInvalidFormula = errors.New("kripke/lp: invalid justification logic formula or proof polynomial")
	// ErrLPUnprovable indicates that a formula could not be derived in Artemov's Logic of Proofs (LP).
	ErrLPUnprovable = errors.New("kripke/lp: formula is not derivable from the supplied LP axiom specification")
)

// --- 1. Artemov Proof Polynomials (ProofTerm) & Justification Logic Formulas (LPFormula) ---

// ProofTermKind enumerates syntax constructors of Sergei Artemov's Logic of Proofs (LP) proof polynomials.
type ProofTermKind string

const (
	ProofTermVar   ProofTermKind = "var"   // Proof variable x
	ProofTermConst ProofTermKind = "const" // Axiom constant c
	ProofTermApp   ProofTermKind = "app"   // Application t * s (Modus Ponens on justifications)
	ProofTermSum   ProofTermKind = "sum"   // Epistemic sum t + s (monotonic union of evidence)
	ProofTermCheck ProofTermKind = "check" // Proof checker !t (positive introspection on justifications)
)

// ProofTerm represents an explicit proof polynomial in Artemov's Logic of Proofs (LP).
type ProofTerm struct {
	Kind  ProofTermKind `json:"kind"`
	Name  string        `json:"name,omitempty"`
	Left  *ProofTerm    `json:"left,omitempty"`
	Right *ProofTerm    `json:"right,omitempty"`
}

func boxProofTerm(t ProofTerm) *ProofTerm {
	c := t
	return &c
}

// PVar constructs a proof variable x.
func PVar(name string) ProofTerm {
	return ProofTerm{Kind: ProofTermVar, Name: strings.TrimSpace(name)}
}

// PConst constructs an axiom constant c.
func PConst(name string) ProofTerm {
	return ProofTerm{Kind: ProofTermConst, Name: strings.TrimSpace(name)}
}

// PApp constructs proof application (t * s) justifying psi from t : (phi -> psi) and s : phi.
func PApp(t, s ProofTerm) ProofTerm {
	return ProofTerm{Kind: ProofTermApp, Left: boxProofTerm(t), Right: boxProofTerm(s)}
}

// PSum constructs epistemic sum (t + s) combining admissible evidence of t and s.
func PSum(t, s ProofTerm) ProofTerm {
	return ProofTerm{Kind: ProofTermSum, Left: boxProofTerm(t), Right: boxProofTerm(s)}
}

// PCheck constructs proof-checker term !t justifying (t : phi) whenever t justifies phi.
func PCheck(t ProofTerm) ProofTerm {
	return ProofTerm{Kind: ProofTermCheck, Left: boxProofTerm(t)}
}

// String returns the canonical unambiguous ASCII representation of a ProofTerm.
func (t ProofTerm) String() string {
	switch t.Kind {
	case ProofTermVar, ProofTermConst:
		return t.Name
	case ProofTermCheck:
		if t.Left == nil {
			return "!"
		}
		return "!" + t.Left.String()
	case ProofTermApp:
		if t.Left == nil || t.Right == nil {
			return "(*)"
		}
		return "(" + t.Left.String() + " * " + t.Right.String() + ")"
	case ProofTermSum:
		if t.Left == nil || t.Right == nil {
			return "(+)"
		}
		return "(" + t.Left.String() + " + " + t.Right.String() + ")"
	default:
		return "?"
	}
}

// Complexity returns the total AST node count (>= 1) of the proof polynomial.
func (t ProofTerm) Complexity() int {
	switch t.Kind {
	case ProofTermVar, ProofTermConst:
		return 1
	case ProofTermCheck:
		if t.Left == nil {
			return 1
		}
		return 1 + t.Left.Complexity()
	case ProofTermApp, ProofTermSum:
		l, r := 0, 0
		if t.Left != nil {
			l = t.Left.Complexity()
		}
		if t.Right != nil {
			r = t.Right.Complexity()
		}
		return 1 + l + r
	default:
		return 0
	}
}

// Depth returns the operator nesting depth of the proof polynomial (0 for variables and constants).
func (t ProofTerm) Depth() int {
	switch t.Kind {
	case ProofTermVar, ProofTermConst:
		return 0
	case ProofTermCheck:
		if t.Left == nil {
			return 1
		}
		return 1 + t.Left.Depth()
	case ProofTermApp, ProofTermSum:
		l, r := 0, 0
		if t.Left != nil {
			l = t.Left.Depth()
		}
		if t.Right != nil {
			r = t.Right.Depth()
		}
		if r > l {
			l = r
		}
		return 1 + l
	default:
		return 0
	}
}

// Equal reports exact structural equality of two ProofTerms.
func (t ProofTerm) Equal(o ProofTerm) bool {
	if t.Kind != o.Kind || t.Name != o.Name {
		return false
	}
	if (t.Left == nil) != (o.Left == nil) || (t.Right == nil) != (o.Right == nil) {
		return false
	}
	if t.Left != nil && !t.Left.Equal(*o.Left) {
		return false
	}
	if t.Right != nil && !t.Right.Equal(*o.Right) {
		return false
	}
	return true
}

func validateProofTerm(t ProofTerm) error {
	switch t.Kind {
	case ProofTermVar, ProofTermConst:
		if strings.TrimSpace(t.Name) == "" {
			return ErrLPInvalidFormula
		}
		return nil
	case ProofTermCheck:
		if t.Left == nil {
			return ErrLPInvalidFormula
		}
		return validateProofTerm(*t.Left)
	case ProofTermApp, ProofTermSum:
		if t.Left == nil || t.Right == nil {
			return ErrLPInvalidFormula
		}
		if err := validateProofTerm(*t.Left); err != nil {
			return err
		}
		return validateProofTerm(*t.Right)
	default:
		return ErrLPInvalidFormula
	}
}

// LPFormula represents a formula in hybrid Explicit Justification Logic (LP) + Implicit Modal Epistemic Logic:
//   - Propositional: "top", "bot", "atom", "not", "and", "or", "implies", "iff"
//   - Explicit Factive Justification: "justified" (t : phi — Fitting semantics: phi in E(w,t) AND forall u in R(w), u |= phi)
//   - Fallible Local JTB:             "jtb_raw"   (w |=_JTB_raw (t : phi) — phi in E(w,t) AND w |= phi, separating Gettier cases)
//   - Implicit Modal Knowledge:       "knows"     (K_a phi — Hintikka semantics: forall u in R_a(w), u |= phi)
type LPFormula struct {
	Op    string     `json:"op"`
	Atom  string     `json:"atom,omitempty"`
	Agent string     `json:"agent,omitempty"`
	Term  *ProofTerm `json:"term,omitempty"`
	Left  *LPFormula `json:"left,omitempty"`
	Right *LPFormula `json:"right,omitempty"`
}

func boxLPFormula(f LPFormula) *LPFormula {
	c := f
	return &c
}

func LPTop() LPFormula                  { return LPFormula{Op: "top"} }
func LPBot() LPFormula                  { return LPFormula{Op: "bot"} }
func LPAtom(atom string) LPFormula      { return LPFormula{Op: "atom", Atom: strings.TrimSpace(atom)} }
func LPNot(phi LPFormula) LPFormula     { return LPFormula{Op: "not", Left: boxLPFormula(phi)} }
func LPAnd(l, r LPFormula) LPFormula    { return LPFormula{Op: "and", Left: boxLPFormula(l), Right: boxLPFormula(r)} }
func LPOr(l, r LPFormula) LPFormula     { return LPFormula{Op: "or", Left: boxLPFormula(l), Right: boxLPFormula(r)} }
func LPImplies(l, r LPFormula) LPFormula { return LPFormula{Op: "implies", Left: boxLPFormula(l), Right: boxLPFormula(r)} }
func LPIff(l, r LPFormula) LPFormula    { return LPFormula{Op: "iff", Left: boxLPFormula(l), Right: boxLPFormula(r)} }

// LPJustified constructs explicit factive justification formula (t : phi).
func LPJustified(t ProofTerm, phi LPFormula) LPFormula {
	return LPFormula{Op: "justified", Term: boxProofTerm(t), Left: boxLPFormula(phi)}
}

// LPJustifiedAgent constructs multi-agent explicit factive justification formula (t :_agent phi).
func LPJustifiedAgent(agent string, t ProofTerm, phi LPFormula) LPFormula {
	return LPFormula{Op: "justified", Agent: strings.TrimSpace(agent), Term: boxProofTerm(t), Left: boxLPFormula(phi)}
}

// LPJTBRaw constructs fallible / non-factive local Justified True Belief JTB_raw(t, phi):
// holds at w iff phi in E(w, t) AND w |= phi (capturing pre-Gettier justified true belief without modal undefeatedness).
func LPJTBRaw(t ProofTerm, phi LPFormula) LPFormula {
	return LPFormula{Op: "jtb_raw", Term: boxProofTerm(t), Left: boxLPFormula(phi)}
}

// LPKnows constructs Hintikka implicit modal knowledge K_agent(phi).
func LPKnows(agent string, phi LPFormula) LPFormula {
	return LPFormula{Op: "knows", Agent: strings.TrimSpace(agent), Left: boxLPFormula(phi)}
}

// String returns a canonical unambiguous string encoding of an LPFormula.
func (f LPFormula) String() string {
	switch strings.ToLower(strings.TrimSpace(f.Op)) {
	case "top", "true":
		return "top"
	case "bot", "false":
		return "bot"
	case "atom":
		return f.Atom
	case "not":
		if f.Left == nil {
			return "~?"
		}
		return "~" + f.Left.String()
	case "and":
		if f.Left == nil || f.Right == nil {
			return "(&)"
		}
		return "(" + f.Left.String() + " & " + f.Right.String() + ")"
	case "or":
		if f.Left == nil || f.Right == nil {
			return "(|)"
		}
		return "(" + f.Left.String() + " | " + f.Right.String() + ")"
	case "implies":
		if f.Left == nil || f.Right == nil {
			return "(->)"
		}
		return "(" + f.Left.String() + " -> " + f.Right.String() + ")"
	case "iff":
		if f.Left == nil || f.Right == nil {
			return "(<->)"
		}
		return "(" + f.Left.String() + " <-> " + f.Right.String() + ")"
	case "justified":
		if f.Term == nil || f.Left == nil {
			return "[:]"
		}
		if f.Agent != "" {
			return "[" + f.Term.String() + " :_" + f.Agent + " " + f.Left.String() + "]"
		}
		return "[" + f.Term.String() + " : " + f.Left.String() + "]"
	case "jtb_raw":
		if f.Term == nil || f.Left == nil {
			return "JTB_raw[:]"
		}
		return "JTB_raw[" + f.Term.String() + " : " + f.Left.String() + "]"
	case "knows":
		if f.Left == nil {
			return "K(?)"
		}
		return "K_" + f.Agent + "(" + f.Left.String() + ")"
	default:
		return "?"
	}
}

// Equal reports structural equality of two LPFormulas.
func (f LPFormula) Equal(o LPFormula) bool {
	return f.String() == o.String()
}

// canonicalAgentNormalized normalizes explicit defaultAgent annotations to "" when comparing formulas
// inside single-agent or default-agent evidence sets so [t : phi] and [t :_default phi] match seamlessly.
func canonicalAgentNormalized(f LPFormula, defaultAgent string) LPFormula {
	cp := f
	cp.Op = strings.ToLower(strings.TrimSpace(cp.Op))
	if cp.Op == "justified" && cp.Agent == defaultAgent {
		cp.Agent = ""
	}
	if cp.Left != nil {
		nl := canonicalAgentNormalized(*cp.Left, defaultAgent)
		cp.Left = &nl
	}
	if cp.Right != nil {
		nr := canonicalAgentNormalized(*cp.Right, defaultAgent)
		cp.Right = &nr
	}
	return cp
}

// --- 2. Fitting Kripke-Justification Semantics (FittingModel & CheckJustificationLP) ---

// ConstantSpecEntry binds an axiom constant c (PConst(Constant)) to an axiom instance Formula across all worlds.
type ConstantSpecEntry struct {
	Constant string    `json:"constant"`
	Formula  LPFormula `json:"formula"`
	AxiomTag string    `json:"axiom_tag,omitempty"`
}

// ConstantSpec is a finite constant specification CS assigning axiom instances to proof constants.
type ConstantSpec []ConstantSpecEntry

// WorldEvidenceEntry seeds Formula into admissible evidence E(World, Term) (use World="*" for all worlds).
type WorldEvidenceEntry struct {
	World   string    `json:"world"`
	Agent   string    `json:"agent,omitempty"`
	Term    ProofTerm `json:"term"`
	Formula LPFormula `json:"formula"`
}

// NamedLPProperty pairs a specification identifier with an LPFormula.
type NamedLPProperty struct {
	Name    string    `json:"name"`
	Formula LPFormula `json:"formula"`
}

// LPPropertyResult reports evaluation of a single LPFormula across a FittingModel.
type LPPropertyResult struct {
	Name                   string   `json:"name"`
	FormulaString          string   `json:"formula_string"`
	HoldsInDesignatedWorld bool     `json:"holds_in_designated_world"`
	SatisfyingWorlds       []string `json:"satisfying_worlds"`
	ViolatingDesignated    []string `json:"violating_designated,omitempty"`
}

// FittingModel specifies a Melvin Fitting (2005) Kripke-Justification model M = (W, R, E, V) with:
//   - Worlds W (using State: ID, Initial=designated actual world, Labels=atomic valuation V)
//   - Accessibility R (single-agent Transitions and/or per-agent AgentRelations; AutoCloseS4 closes under reflexivity & transitivity)
//   - Admissible evidence E(w, t) generated from ConstantSpec and Evidence up to MaxDeductionDepth
//     (MaxDeductionDepth <= 0 computes full structural fixpoint closure; > 0 caps polynomial operator depth).
type FittingModel struct {
	Worlds                []State              `json:"worlds"`
	Agents                []string             `json:"agents,omitempty"`
	Relations             []Transition         `json:"relations,omitempty"`
	AgentRelations        []EpistemicEdge      `json:"agent_relations,omitempty"`
	AutoCloseS4           bool                 `json:"auto_close_s4,omitempty"`
	AutoPropagateMonotone bool                 `json:"auto_propagate_monotone,omitempty"`
	MaxDeductionDepth     int                  `json:"max_deduction_depth,omitempty"`
	ConstantSpec          ConstantSpec         `json:"constant_spec,omitempty"`
	Evidence              []WorldEvidenceEntry `json:"evidence,omitempty"`
	Properties            []NamedLPProperty    `json:"properties,omitempty"`
}

// JustificationLPCheckResult summarizes S4 frame laws, R-monotonicity of E, and property evaluations.
type JustificationLPCheckResult struct {
	NumWorlds                    int                `json:"num_worlds"`
	Agents                       []string           `json:"agents"`
	DesignatedWorlds             []string           `json:"designated_worlds"`
	ReflexiveVerified            bool               `json:"reflexive_verified"`
	TransitiveVerified           bool               `json:"transitive_verified"`
	S4FrameVerified              bool               `json:"s4_frame_verified"`
	EvidenceMonotonicityVerified bool               `json:"evidence_monotonicity_verified"`
	MonotonicityViolations       []string           `json:"monotonicity_violations,omitempty"`
	AllPropertiesHold            bool               `json:"all_properties_hold"`
	Results                      []LPPropertyResult `json:"results"`
}

func collectSubProofTerms(t ProofTerm, out map[string]ProofTerm) {
	out[t.String()] = t
	if t.Left != nil {
		collectSubProofTerms(*t.Left, out)
	}
	if t.Right != nil {
		collectSubProofTerms(*t.Right, out)
	}
}

func collectFormulaProofTerms(f LPFormula, out map[string]ProofTerm) {
	if f.Term != nil {
		collectSubProofTerms(*f.Term, out)
	}
	if f.Left != nil {
		collectFormulaProofTerms(*f.Left, out)
	}
	if f.Right != nil {
		collectFormulaProofTerms(*f.Right, out)
	}
}

// CheckJustificationLP evaluates hybrid Explicit Justification Logic (LP) and Implicit Epistemic Logic (K_a)
// on a Fitting Kripke-Justification model, closing E(w, t) under ConstantSpec, Application (*), Sum (+),
// and Proof-Checker (!), and verifying S4 reflexivity/transitivity and R-monotonicity.
func CheckJustificationLP(model FittingModel, extraProperties ...NamedLPProperty) (JustificationLPCheckResult, error) {
	n := len(model.Worlds)
	if n == 0 {
		return JustificationLPCheckResult{}, fmt.Errorf("kripke/lp: FittingModel requires at least one world")
	}
	props := make([]NamedLPProperty, 0, len(model.Properties)+len(extraProperties))
	props = append(props, model.Properties...)
	props = append(props, extraProperties...)
	if len(props) == 0 {
		return JustificationLPCheckResult{}, fmt.Errorf("kripke/lp: at least one LP property is required")
	}

	idxByID := make(map[string]int, n)
	labels := make([]map[string]bool, n)
	var desigIdx []int
	var desigIDs []string
	for i, w := range model.Worlds {
		id := strings.TrimSpace(w.ID)
		if id == "" {
			return JustificationLPCheckResult{}, fmt.Errorf("kripke/lp: empty world ID at index %d", i)
		}
		if _, dup := idxByID[id]; dup {
			return JustificationLPCheckResult{}, fmt.Errorf("kripke/lp: duplicate world ID %q", id)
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
		desigIDs = []string{model.Worlds[0].ID}
	}

	agentIdx := make(map[string]int)
	var agents []string
	addAgent := func(a string) int {
		a = strings.TrimSpace(a)
		if a == "" {
			return 0
		}
		if idx, ok := agentIdx[a]; ok {
			return idx
		}
		idx := len(agents)
		agentIdx[a] = idx
		agents = append(agents, a)
		return idx
	}
	for _, a := range model.Agents {
		if strings.TrimSpace(a) != "" {
			addAgent(a)
		}
	}
	for _, er := range model.AgentRelations {
		if strings.TrimSpace(er.Agent) != "" {
			addAgent(er.Agent)
		}
	}
	if len(agents) == 0 {
		agents = []string{"default"}
		agentIdx["default"] = 0
	}
	defaultAgent := agents[0]
	numAgents := len(agents)

	resolveAgent := func(a string) (int, error) {
		a = strings.TrimSpace(a)
		if a == "" {
			return 0, nil
		}
		idx, ok := agentIdx[a]
		if !ok {
			return 0, fmt.Errorf("kripke/lp: unknown agent %q", a)
		}
		return idx, nil
	}

	rel := make([][][]bool, numAgents)
	for a := 0; a < numAgents; a++ {
		rel[a] = make([][]bool, n)
		for u := 0; u < n; u++ {
			rel[a][u] = make([]bool, n)
		}
	}

	for _, tr := range model.Relations {
		u, okU := idxByID[strings.TrimSpace(tr.From)]
		v, okV := idxByID[strings.TrimSpace(tr.To)]
		if !okU || !okV {
			return JustificationLPCheckResult{}, fmt.Errorf("kripke/lp: unknown world in relation %q -> %q", tr.From, tr.To)
		}
		for a := 0; a < numAgents; a++ {
			rel[a][u][v] = true
		}
	}
	for _, er := range model.AgentRelations {
		ai, err := resolveAgent(er.Agent)
		if err != nil {
			return JustificationLPCheckResult{}, err
		}
		u, okU := idxByID[strings.TrimSpace(er.From)]
		v, okV := idxByID[strings.TrimSpace(er.To)]
		if !okU || !okV {
			return JustificationLPCheckResult{}, fmt.Errorf("kripke/lp: unknown world in agent relation %q: %q -> %q", er.Agent, er.From, er.To)
		}
		rel[ai][u][v] = true
	}

	if model.AutoCloseS4 {
		for a := 0; a < numAgents; a++ {
			for u := 0; u < n; u++ {
				rel[a][u][u] = true
			}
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

	reflOK := true
	transOK := true
	for a := 0; a < numAgents; a++ {
		for u := 0; u < n; u++ {
			if !rel[a][u][u] {
				reflOK = false
			}
			for v := 0; v < n; v++ {
				if rel[a][u][v] {
					for w := 0; w < n; w++ {
						if rel[a][v][w] && !rel[a][u][w] {
							transOK = false
						}
					}
				}
			}
		}
	}

	// Index seed evidence E_0(ai, u, termKey) -> map[formulaKey]LPFormula
	type evKey struct {
		ai      int
		u       int
		termStr string
	}
	seedEvidence := make(map[evKey]map[string]LPFormula)
	putSeed := func(ai, u int, termStr string, phi LPFormula) {
		normPhi := canonicalAgentNormalized(phi, defaultAgent)
		k := evKey{ai: ai, u: u, termStr: termStr}
		m := seedEvidence[k]
		if m == nil {
			m = make(map[string]LPFormula)
			seedEvidence[k] = m
		}
		m[normPhi.String()] = normPhi
	}

	relevantTerms := make(map[string]ProofTerm)
	for _, cs := range model.ConstantSpec {
		cname := strings.TrimSpace(cs.Constant)
		if cname == "" {
			return JustificationLPCheckResult{}, fmt.Errorf("%w: empty constant name in ConstantSpec", ErrLPInvalidFormula)
		}
		ct := PConst(cname)
		collectSubProofTerms(ct, relevantTerms)
		collectFormulaProofTerms(cs.Formula, relevantTerms)
		for a := 0; a < numAgents; a++ {
			for u := 0; u < n; u++ {
				putSeed(a, u, ct.String(), cs.Formula)
			}
		}
	}

	for _, ev := range model.Evidence {
		if err := validateProofTerm(ev.Term); err != nil {
			return JustificationLPCheckResult{}, err
		}
		collectSubProofTerms(ev.Term, relevantTerms)
		collectFormulaProofTerms(ev.Formula, relevantTerms)

		var targetAgents []int
		if strings.TrimSpace(ev.Agent) == "" {
			for a := 0; a < numAgents; a++ {
				targetAgents = append(targetAgents, a)
			}
		} else {
			ai, err := resolveAgent(ev.Agent)
			if err != nil {
				return JustificationLPCheckResult{}, err
			}
			targetAgents = []int{ai}
		}

		var targetWorlds []int
		wSpec := strings.TrimSpace(ev.World)
		if wSpec == "*" || wSpec == "" {
			for u := 0; u < n; u++ {
				targetWorlds = append(targetWorlds, u)
			}
		} else {
			u, ok := idxByID[wSpec]
			if !ok {
				return JustificationLPCheckResult{}, fmt.Errorf("kripke/lp: unknown world %q in Evidence", ev.World)
			}
			targetWorlds = []int{u}
		}

		tStr := ev.Term.String()
		for _, ai := range targetAgents {
			for _, u := range targetWorlds {
				putSeed(ai, u, tStr, ev.Formula)
				if model.AutoPropagateMonotone {
					for v := 0; v < n; v++ {
						if rel[ai][u][v] {
							putSeed(ai, v, tStr, ev.Formula)
						}
					}
				}
			}
		}
	}

	for _, prop := range props {
		collectFormulaProofTerms(prop.Formula, relevantTerms)
	}

	// Memoized structural evidence closure E(ai, u, t) under ConstantSpec, App (*), Sum (+), and Check (!)
	memoEvidence := make(map[evKey]map[string]LPFormula)
	var evidenceAt func(ai, u int, t ProofTerm) map[string]LPFormula
	evidenceAt = func(ai, u int, t ProofTerm) map[string]LPFormula {
		tStr := t.String()
		k := evKey{ai: ai, u: u, termStr: tStr}
		if cached, ok := memoEvidence[k]; ok {
			return cached
		}
		out := make(map[string]LPFormula)
		if seeded, ok := seedEvidence[k]; ok {
			for fk, fv := range seeded {
				out[fk] = fv
			}
		}
		// Apply compound closure rules iff unbounded (MaxDeductionDepth <= 0) or within deduction depth budget:
		withinBudget := model.MaxDeductionDepth <= 0 || t.Depth() <= model.MaxDeductionDepth
		if withinBudget {
			switch t.Kind {
			case ProofTermApp:
				if t.Left != nil && t.Right != nil {
					eLeft := evidenceAt(ai, u, *t.Left)
					eRight := evidenceAt(ai, u, *t.Right)
					for _, imp := range eLeft {
						if imp.Op == "implies" && imp.Left != nil && imp.Right != nil {
							ant := canonicalAgentNormalized(*imp.Left, defaultAgent)
							if _, hasAnt := eRight[ant.String()]; hasAnt {
								cons := canonicalAgentNormalized(*imp.Right, defaultAgent)
								out[cons.String()] = cons
							}
						}
					}
				}
			case ProofTermSum:
				if t.Left != nil && t.Right != nil {
					for fk, fv := range evidenceAt(ai, u, *t.Left) {
						out[fk] = fv
					}
					for fk, fv := range evidenceAt(ai, u, *t.Right) {
						out[fk] = fv
					}
				}
			case ProofTermCheck:
				if t.Left != nil {
					for _, phi := range evidenceAt(ai, u, *t.Left) {
						var just LPFormula
						if ai == 0 {
							just = canonicalAgentNormalized(LPJustified(*t.Left, phi), defaultAgent)
						} else {
							just = canonicalAgentNormalized(LPJustifiedAgent(agents[ai], *t.Left, phi), defaultAgent)
						}
						out[just.String()] = just
					}
				}
			}
		}
		memoEvidence[k] = out
		return out
	}

	// Verify R-monotonicity: w R_a u ==> E_a(w, t) subseteq E_a(u, t) across all relevant proof terms
	sortedTermKeys := make([]string, 0, len(relevantTerms))
	for tk := range relevantTerms {
		sortedTermKeys = append(sortedTermKeys, tk)
	}
	sort.Strings(sortedTermKeys)

	monoOK := true
	var monoViolations []string
	for a := 0; a < numAgents; a++ {
		for u := 0; u < n; u++ {
			for v := 0; v < n; v++ {
				if !rel[a][u][v] || u == v {
					continue
				}
				for _, tk := range sortedTermKeys {
					pt := relevantTerms[tk]
					eu := evidenceAt(a, u, pt)
					ev := evidenceAt(a, v, pt)
					for fk := range eu {
						if _, ok := ev[fk]; !ok {
							monoOK = false
							monoViolations = append(monoViolations, fmt.Sprintf(
								"agent=%s %s->%s term=%s formula=%s missing at %s",
								agents[a], model.Worlds[u].ID, model.Worlds[v].ID, tk, fk, model.Worlds[v].ID,
							))
						}
					}
				}
			}
		}
	}

	var eval func(f LPFormula) ([]bool, error)
	eval = func(f LPFormula) ([]bool, error) {
		out := make([]bool, n)
		switch strings.ToLower(strings.TrimSpace(f.Op)) {
		case "top", "true":
			for u := 0; u < n; u++ {
				out[u] = true
			}
			return out, nil
		case "bot", "false":
			return out, nil
		case "atom":
			atom := strings.TrimSpace(f.Atom)
			for u := 0; u < n; u++ {
				out[u] = labels[u][atom]
			}
			return out, nil
		case "not":
			if f.Left == nil {
				return nil, ErrLPInvalidFormula
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = !l[u]
			}
			return out, nil
		case "and":
			if f.Left == nil || f.Right == nil {
				return nil, ErrLPInvalidFormula
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			r, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = l[u] && r[u]
			}
			return out, nil
		case "or":
			if f.Left == nil || f.Right == nil {
				return nil, ErrLPInvalidFormula
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			r, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = l[u] || r[u]
			}
			return out, nil
		case "implies":
			if f.Left == nil || f.Right == nil {
				return nil, ErrLPInvalidFormula
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			r, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = !l[u] || r[u]
			}
			return out, nil
		case "iff":
			if f.Left == nil || f.Right == nil {
				return nil, ErrLPInvalidFormula
			}
			l, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			r, err := eval(*f.Right)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				out[u] = l[u] == r[u]
			}
			return out, nil
		case "knows":
			if f.Left == nil {
				return nil, ErrLPInvalidFormula
			}
			ai, err := resolveAgent(f.Agent)
			if err != nil {
				return nil, err
			}
			phiSat, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			for u := 0; u < n; u++ {
				holdsAll := true
				for v := 0; v < n; v++ {
					if rel[ai][u][v] && !phiSat[v] {
						holdsAll = false
						break
					}
				}
				out[u] = holdsAll
			}
			return out, nil
		case "justified":
			if f.Term == nil || f.Left == nil {
				return nil, ErrLPInvalidFormula
			}
			if err := validateProofTerm(*f.Term); err != nil {
				return nil, err
			}
			ai, err := resolveAgent(f.Agent)
			if err != nil {
				return nil, err
			}
			phiSat, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			normSub := canonicalAgentNormalized(*f.Left, defaultAgent)
			subKey := normSub.String()
			for u := 0; u < n; u++ {
				evMap := evidenceAt(ai, u, *f.Term)
				if _, admissible := evMap[subKey]; !admissible {
					continue
				}
				holdsAll := true
				for v := 0; v < n; v++ {
					if rel[ai][u][v] && !phiSat[v] {
						holdsAll = false
						break
					}
				}
				out[u] = holdsAll
			}
			return out, nil
		case "jtb_raw":
			// Fallible / non-factive perceptual Justified True Belief at u:
			//   phi in E_a(u, t)  AND  u |= phi  (without requiring undefeated truth across all v in R_a(u))!
			if f.Term == nil || f.Left == nil {
				return nil, ErrLPInvalidFormula
			}
			if err := validateProofTerm(*f.Term); err != nil {
				return nil, err
			}
			ai, err := resolveAgent(f.Agent)
			if err != nil {
				return nil, err
			}
			phiSat, err := eval(*f.Left)
			if err != nil {
				return nil, err
			}
			normSub := canonicalAgentNormalized(*f.Left, defaultAgent)
			subKey := normSub.String()
			for u := 0; u < n; u++ {
				if !phiSat[u] {
					continue
				}
				evMap := evidenceAt(ai, u, *f.Term)
				_, admissible := evMap[subKey]
				out[u] = admissible
			}
			return out, nil
		default:
			return nil, fmt.Errorf("%w: unsupported operator %q", ErrLPInvalidFormula, f.Op)
		}
	}

	allHold := true
	results := make([]LPPropertyResult, 0, len(props))
	for _, prop := range props {
		sat, err := eval(prop.Formula)
		if err != nil {
			return JustificationLPCheckResult{}, err
		}
		var satIDs []string
		for u := 0; u < n; u++ {
			if sat[u] {
				satIDs = append(satIDs, model.Worlds[u].ID)
			}
		}
		holdsDesig := true
		var violating []string
		for _, dIdx := range desigIdx {
			if !sat[dIdx] {
				holdsDesig = false
				violating = append(violating, model.Worlds[dIdx].ID)
			}
		}
		if !holdsDesig {
			allHold = false
		}
		results = append(results, LPPropertyResult{
			Name:                   prop.Name,
			FormulaString:          prop.Formula.String(),
			HoldsInDesignatedWorld: holdsDesig,
			SatisfyingWorlds:       satIDs,
			ViolatingDesignated:    violating,
		})
	}

	return JustificationLPCheckResult{
		NumWorlds:                    n,
		Agents:                       agents,
		DesignatedWorlds:             desigIDs,
		ReflexiveVerified:            reflOK,
		TransitiveVerified:           transOK,
		S4FrameVerified:              reflOK && transOK,
		EvidenceMonotonicityVerified: monoOK,
		MonotonicityViolations:       monoViolations,
		AllPropertiesHold:            allHold,
		Results:                      results,
	}, nil
}

// --- 3. Constructive Artemov S4 -> LP Realization, Internalization Lemma & Separators ---

// ClassifyLPAxiom inspects whether phi is an instance of an Artemov Logic of Proofs (LP) axiom schema:
//   - "LP_application": (s : (F -> G)) -> ((t : F) -> ((s * t) : G))
//   - "LP_factivity":   (t : F) -> F
//   - "LP_checker":     (t : F) -> (!t : (t : F))
//   - "LP_sum_left":    (t : F) -> ((t + s) : F)
//   - "LP_sum_right":   (s : F) -> ((t + s) : F)
//   - "prop_tautology": classical truth-functional tautology over its non-boolean subformulas
func ClassifyLPAxiom(phi LPFormula) (string, bool) {
	op := strings.ToLower(strings.TrimSpace(phi.Op))
	if op == "implies" && phi.Left != nil && phi.Right != nil {
		lhs := *phi.Left
		rhs := *phi.Right
		lhsOp := strings.ToLower(strings.TrimSpace(lhs.Op))
		rhsOp := strings.ToLower(strings.TrimSpace(rhs.Op))

		if lhsOp == "justified" && lhs.Term != nil && lhs.Left != nil {
			t := *lhs.Term
			F := *lhs.Left
			// A2 Factivity: (t : F) -> F
			if F.Equal(rhs) {
				return "LP_factivity", true
			}
			// A3 Proof Checker: (t : F) -> (!t : (t : F))
			if rhsOp == "justified" && rhs.Term != nil && rhs.Left != nil &&
				rhs.Term.Kind == ProofTermCheck && rhs.Term.Left != nil &&
				rhs.Term.Left.Equal(t) && rhs.Left.Equal(lhs) {
				return "LP_checker", true
			}
			// A4 Epistemic Sum: (t : F) -> ((t + s) : F) or (t : F) -> ((s + t) : F)
			if rhsOp == "justified" && rhs.Term != nil && rhs.Left != nil &&
				rhs.Term.Kind == ProofTermSum && rhs.Term.Left != nil && rhs.Term.Right != nil &&
				rhs.Left.Equal(F) {
				if rhs.Term.Left.Equal(t) {
					return "LP_sum_left", true
				}
				if rhs.Term.Right.Equal(t) {
					return "LP_sum_right", true
				}
			}
			// A1 Application: (s : (F0 -> G0)) -> ((t0 : F0) -> ((s * t0) : G0))
			if strings.ToLower(strings.TrimSpace(F.Op)) == "implies" && F.Left != nil && F.Right != nil &&
				rhsOp == "implies" && rhs.Left != nil && rhs.Right != nil {
				mid := *rhs.Left
				concl := *rhs.Right
				if strings.ToLower(strings.TrimSpace(mid.Op)) == "justified" && mid.Term != nil && mid.Left != nil &&
					strings.ToLower(strings.TrimSpace(concl.Op)) == "justified" && concl.Term != nil && concl.Left != nil &&
					concl.Term.Kind == ProofTermApp && concl.Term.Left != nil && concl.Term.Right != nil &&
					concl.Term.Left.Equal(t) && concl.Term.Right.Equal(*mid.Term) &&
					mid.Left.Equal(*F.Left) && concl.Left.Equal(*F.Right) {
					return "LP_application", true
				}
			}
		}
	}
	if isPropositionalTautologyLP(phi) {
		return "prop_tautology", true
	}
	return "", false
}

func isPropositionalTautologyLP(phi LPFormula) bool {
	atomMap := make(map[string]int)
	var collectSkeleton func(f LPFormula) bool
	collectSkeleton = func(f LPFormula) bool {
		switch strings.ToLower(strings.TrimSpace(f.Op)) {
		case "top", "true", "bot", "false":
			return true
		case "not":
			if f.Left == nil {
				return false
			}
			return collectSkeleton(*f.Left)
		case "and", "or", "implies", "iff":
			if f.Left == nil || f.Right == nil {
				return false
			}
			return collectSkeleton(*f.Left) && collectSkeleton(*f.Right)
		case "atom", "justified", "knows", "jtb_raw":
			k := f.String()
			if _, ok := atomMap[k]; !ok {
				if len(atomMap) >= 16 {
					return false
				}
				atomMap[k] = len(atomMap)
			}
			return true
		default:
			return false
		}
	}
	if !collectSkeleton(phi) {
		return false
	}

	var evalBool func(f LPFormula, mask int) bool
	evalBool = func(f LPFormula, mask int) bool {
		switch strings.ToLower(strings.TrimSpace(f.Op)) {
		case "top", "true":
			return true
		case "bot", "false":
			return false
		case "not":
			return !evalBool(*f.Left, mask)
		case "and":
			return evalBool(*f.Left, mask) && evalBool(*f.Right, mask)
		case "or":
			return evalBool(*f.Left, mask) || evalBool(*f.Right, mask)
		case "implies":
			return !evalBool(*f.Left, mask) || evalBool(*f.Right, mask)
		case "iff":
			return evalBool(*f.Left, mask) == evalBool(*f.Right, mask)
		default:
			bit := atomMap[f.String()]
			return (mask & (1 << uint(bit))) != 0
		}
	}

	total := 1 << uint(len(atomMap))
	for mask := 0; mask < total; mask++ {
		if !evalBool(phi, mask) {
			return false
		}
	}
	return true
}

// LPDerivationStep records one machine-checked Hilbert step in an LP derivation or internalization proof.
type LPDerivationStep struct {
	Index            int       `json:"index"`
	Formula          LPFormula `json:"formula"`
	Rule             string    `json:"rule"`
	InternalizedTerm ProofTerm `json:"internalized_term"`
}

// ModalRealizationWitness records an S4 modal principle alongside its constructive LP realization.
type ModalRealizationWitness struct {
	PrincipleName     string    `json:"principle_name"`
	ModalPrinciple    string    `json:"modal_principle"`
	RealizedLPFormula LPFormula `json:"realized_lp_formula"`
	AxiomSchema       string    `json:"axiom_schema"`
	InternalizedBy    ProofTerm `json:"internalized_by"`
	VerifiedInLP      bool      `json:"verified_in_lp"`
	VerifiedOnFitting bool      `json:"verified_on_fitting"`
}

// LPInternalizationResult reports the constructive Artemov Internalization proof (|- phi ==> |- p : phi)
// together with machine-checked realizations of canonical S4 modal principles.
type LPInternalizationResult struct {
	TargetFormula         LPFormula                 `json:"target_formula"`
	InternalizedTerm      ProofTerm                 `json:"internalized_term"`
	InternalizedJudgment  LPFormula                 `json:"internalized_judgment"`
	DerivationSteps       []LPDerivationStep        `json:"derivation_steps"`
	ExtendedSpec          ConstantSpec              `json:"extended_spec"`
	CanonicalRealizations []ModalRealizationWitness `json:"canonical_realizations"`
	FittingSoundnessOK    bool                      `json:"fitting_soundness_ok"`
}

type hilbertNode struct {
	formula LPFormula
	rule    string
	constID string // if axiom or R2
	mpImp   int    // index of (chi -> psi) if Modus Ponens, else -1
	mpAnt   int    // index of chi if Modus Ponens, else -1
}

// VerifyLPInternalizationLemma constructively proves Artemov's Lemma of Internalization
// (|-_LP phi ==> exists proof polynomial p, |-_LP p : phi) for phi from axiomSpec,
// synthesizes p by induction on the Hilbert LP derivation (using PConst on axioms, PCheck (!)
// on ConstantSpec justifications, and PApp (*) across Modus Ponens steps), verifies canonical
// S4 -> LP modal realizations, and checks semantic soundness on a Fitting model.
func VerifyLPInternalizationLemma(phi LPFormula, axiomSpec ConstantSpec) (LPInternalizationResult, error) {
	extSpec := make(ConstantSpec, 0, len(axiomSpec)+4)
	usedConstNames := make(map[string]bool)
	constForFormula := make(map[string]string)

	for _, cs := range axiomSpec {
		cname := strings.TrimSpace(cs.Constant)
		if cname == "" {
			return LPInternalizationResult{}, ErrLPInvalidFormula
		}
		// Validate that every entry in axiomSpec is a genuine LP axiom schema instance
		tag, ok := ClassifyLPAxiom(cs.Formula)
		if !ok {
			return LPInternalizationResult{}, fmt.Errorf("%w: ConstantSpec entry %s : %s is not a valid LP axiom instance", ErrLPUnprovable, cname, cs.Formula.String())
		}
		entry := cs
		if entry.AxiomTag == "" {
			entry.AxiomTag = tag
		}
		extSpec = append(extSpec, entry)
		usedConstNames[cname] = true
		if _, exists := constForFormula[cs.Formula.String()]; !exists {
			constForFormula[cs.Formula.String()] = cname
		}
	}

	allocFreshConst := func(axFormula LPFormula, tag string) string {
		if existing, ok := constForFormula[axFormula.String()]; ok {
			return existing
		}
		for idx := 1; ; idx++ {
			cand := fmt.Sprintf("c_lp_%d", idx)
			if !usedConstNames[cand] {
				usedConstNames[cand] = true
				constForFormula[axFormula.String()] = cand
				extSpec = append(extSpec, ConstantSpecEntry{
					Constant: cand,
					Formula:  axFormula,
					AxiomTag: tag,
				})
				return cand
			}
		}
	}

	// Build forward Hilbert derivation pool from axiomSpec (prioritizing Modus Ponens derivations
	// from supplied axioms before single-axiom fallback so compound MP proofs synthesize PApp terms!).
	var nodes []hilbertNode
	indexByStr := make(map[string]int)
	addNode := func(nd hilbertNode) bool {
		k := nd.formula.String()
		if _, exists := indexByStr[k]; exists {
			return false
		}
		indexByStr[k] = len(nodes)
		nodes = append(nodes, nd)
		return true
	}

	for _, cs := range extSpec {
		addNode(hilbertNode{
			formula: cs.Formula,
			rule:    "Axiom(" + cs.AxiomTag + ")",
			constID: cs.Constant,
			mpImp:   -1,
			mpAnt:   -1,
		})
		addNode(hilbertNode{
			formula: LPJustified(PConst(cs.Constant), cs.Formula),
			rule:    "R2:ConstantSpec(" + cs.Constant + ")",
			constID: cs.Constant,
			mpImp:   -1,
			mpAnt:   -1,
		})
	}

	targetKey := phi.String()
	const maxPoolNodes = 256
	for len(nodes) < maxPoolNodes {
		if _, found := indexByStr[targetKey]; found {
			break
		}
		progressed := false
		curLen := len(nodes)
		for i := 0; i < curLen && len(nodes) < maxPoolNodes; i++ {
			fi := nodes[i].formula
			if strings.ToLower(strings.TrimSpace(fi.Op)) == "implies" && fi.Left != nil && fi.Right != nil {
				if antIdx, ok := indexByStr[fi.Left.String()]; ok {
					if addNode(hilbertNode{
						formula: *fi.Right,
						rule:    "R1:ModusPonens",
						mpImp:   i,
						mpAnt:   antIdx,
					}) {
						progressed = true
						if fi.Right.String() == targetKey {
							break
						}
					}
				}
			}
		}
		if !progressed {
			break
		}
	}

	// If not already in pool, check if phi itself is an LP axiom schema instance
	if _, found := indexByStr[targetKey]; !found {
		if tag, ok := ClassifyLPAxiom(phi); ok {
			cname := allocFreshConst(phi, tag)
			addNode(hilbertNode{
				formula: phi,
				rule:    "Axiom(" + tag + ")",
				constID: cname,
				mpImp:   -1,
				mpAnt:   -1,
			})
		}
	}

	targetIdx, found := indexByStr[targetKey]
	if !found {
		return LPInternalizationResult{}, fmt.Errorf("%w: %s", ErrLPUnprovable, phi.String())
	}

	// Extract reachable sub-derivation DAG for targetIdx and constructively internalize each step!
	needed := make([]bool, len(nodes))
	var markNeeded func(idx int)
	markNeeded = func(idx int) {
		if idx < 0 || needed[idx] {
			return
		}
		needed[idx] = true
		if nodes[idx].mpImp >= 0 {
			markNeeded(nodes[idx].mpImp)
			markNeeded(nodes[idx].mpAnt)
		}
	}
	markNeeded(targetIdx)

	internTerms := make([]ProofTerm, len(nodes))
	var steps []LPDerivationStep
	for idx := 0; idx <= targetIdx; idx++ {
		if !needed[idx] {
			continue
		}
		nd := nodes[idx]
		var pTerm ProofTerm
		switch {
		case nd.mpImp >= 0 && nd.mpAnt >= 0:
			// Constructive Modus Ponens Internalization via A1:
			// p_imp : (chi -> psi) and p_ant : chi  ==>  (p_imp * p_ant) : psi
			pTerm = PApp(internTerms[nd.mpImp], internTerms[nd.mpAnt])
		case strings.HasPrefix(nd.rule, "R2:ConstantSpec"):
			// Constructive Axiom-Necessitation Internalization via A3:
			// c : A  ==>  !c : (c : A)
			pTerm = PCheck(PConst(nd.constID))
		default:
			// Axiom instance A with constant c : A in ExtendedSpec  ==>  c : A
			pTerm = PConst(nd.constID)
		}
		internTerms[idx] = pTerm
		steps = append(steps, LPDerivationStep{
			Index:            len(steps) + 1,
			Formula:          nd.formula,
			Rule:             nd.rule,
			InternalizedTerm: pTerm,
		})
	}

	finalTerm := internTerms[targetIdx]
	internalizedJudgment := LPJustified(finalTerm, phi)

	// Construct and machine-check the canonical S4 -> LP modal realizations:
	pAtom := LPAtom("p")
	qAtom := LPAtom("q")
	xVar := PVar("x")
	yVar := PVar("y")

	realK := LPImplies(
		LPJustified(xVar, LPImplies(pAtom, qAtom)),
		LPImplies(LPJustified(yVar, pAtom), LPJustified(PApp(xVar, yVar), qAtom)),
	)
	real4 := LPImplies(
		LPJustified(xVar, pAtom),
		LPJustified(PCheck(xVar), LPJustified(xVar, pAtom)),
	)
	realSum := LPImplies(
		LPJustified(xVar, pAtom),
		LPJustified(PSum(xVar, yVar), pAtom),
	)
	realT := LPImplies(
		LPJustified(xVar, pAtom),
		pAtom,
	)

	canonicalSpecs := []struct {
		name  string
		modal string
		form  LPFormula
	}{
		{
			name:  "Explicit_K_Application",
			modal: "[](p -> q) -> ([]p -> []q)",
			form:  realK,
		},
		{
			name:  "Explicit_4_ProofChecker",
			modal: "[]p -> [][]p",
			form:  real4,
		},
		{
			name:  "Explicit_Sum_Monotonicity",
			modal: "(x : p) -> ((x + y) : p)",
			form:  realSum,
		},
		{
			name:  "Explicit_T_Factivity",
			modal: "[]p -> p",
			form:  realT,
		},
	}

	realizations := make([]ModalRealizationWitness, 0, len(canonicalSpecs))
	verifyProps := []NamedLPProperty{
		{Name: "internalized_target", Formula: internalizedJudgment},
	}

	for _, cs := range canonicalSpecs {
		schema, ok := ClassifyLPAxiom(cs.form)
		cname := allocFreshConst(cs.form, schema)
		cTerm := PConst(cname)
		realizations = append(realizations, ModalRealizationWitness{
			PrincipleName:     cs.name,
			ModalPrinciple:    cs.modal,
			RealizedLPFormula: cs.form,
			AxiomSchema:       schema,
			InternalizedBy:    cTerm,
			VerifiedInLP:      ok,
		})
		verifyProps = append(verifyProps,
			NamedLPProperty{Name: cs.name, Formula: cs.form},
			NamedLPProperty{Name: cs.name + "_internalized", Formula: LPJustified(cTerm, cs.form)},
		)
	}

	// Verify semantic soundness on a 2-world S4 Fitting model (w0 -> w1, reflexive & transitive)
	s4Model := FittingModel{
		Worlds: []State{
			{ID: "w0", Initial: true, Labels: []string{"p"}},
			{ID: "w1", Initial: false, Labels: []string{"p", "q"}},
		},
		Relations: []Transition{
			{From: "w0", To: "w1"},
		},
		AutoCloseS4:           true,
		AutoPropagateMonotone: true,
		ConstantSpec:          extSpec,
		Evidence: []WorldEvidenceEntry{
			{World: "w0", Term: xVar, Formula: pAtom},
			{World: "w0", Term: xVar, Formula: LPImplies(pAtom, qAtom)},
			{World: "w0", Term: yVar, Formula: pAtom},
		},
		Properties: verifyProps,
	}
	semRes, err := CheckJustificationLP(s4Model)
	if err != nil {
		return LPInternalizationResult{}, err
	}
	soundOK := semRes.S4FrameVerified && semRes.EvidenceMonotonicityVerified && semRes.AllPropertiesHold
	for i := range realizations {
		realizations[i].VerifiedOnFitting = soundOK
	}

	return LPInternalizationResult{
		TargetFormula:         phi,
		InternalizedTerm:      finalTerm,
		InternalizedJudgment:  internalizedJudgment,
		DerivationSteps:       steps,
		ExtendedSpec:          extSpec,
		CanonicalRealizations: realizations,
		FittingSoundnessOK:    soundOK,
	}, nil
}

// SynthesizeModusPonensChain explicitly constructs the nested LP application polynomial
//   c_n * (c_{n-1} * (... * (c_1 * baseTerm)))
// justifying chainAtoms[n-1] from baseTerm : baseAtom and ruleConstants[i] : (p_i -> p_{i+1}).
func SynthesizeModusPonensChain(baseTerm ProofTerm, baseAtom string, ruleConstants []string, chainAtoms []string) (ProofTerm, LPFormula, error) {
	if err := validateProofTerm(baseTerm); err != nil {
		return ProofTerm{}, LPFormula{}, err
	}
	if strings.TrimSpace(baseAtom) == "" || len(ruleConstants) == 0 || len(ruleConstants) != len(chainAtoms) {
		return ProofTerm{}, LPFormula{}, ErrLPInvalidFormula
	}
	accTerm := baseTerm
	for i, cname := range ruleConstants {
		cname = strings.TrimSpace(cname)
		if cname == "" || strings.TrimSpace(chainAtoms[i]) == "" {
			return ProofTerm{}, LPFormula{}, ErrLPInvalidFormula
		}
		accTerm = PApp(PConst(cname), accTerm)
	}
	targetAtom := LPAtom(chainAtoms[len(chainAtoms)-1])
	return accTerm, LPJustified(accTerm, targetAtom), nil
}

// BuildStoppedClockGettierModel constructs Bertrand Russell's (1948) / Edmund Gettier's (1963)
// Stopped-Clock countermodel in hybrid Fitting Kripke-Justification semantics:
//   - w_stopped_noon (designated actual world): clock reads 12:00, clock is broken, time happens to be 12:00 noon.
//   - w_stopped_midnight (epistemically accessible): clock still reads 12:00, clock is broken, time is 00:00 midnight.
//   - w_calibrated_noon (isolated synchronized world): clock reads 12:00, NTP calibrated, time is 12:00 noon.
func BuildStoppedClockGettierModel() FittingModel {
	eGlance := PVar("e_glance")
	cNTP := PConst("c_ntp")
	isNoon := LPAtom("is_noon")

	return FittingModel{
		Worlds: []State{
			{
				ID:      "w_stopped_noon",
				Initial: true,
				Labels:  []string{"clock_reads_12", "clock_broken", "is_noon"},
			},
			{
				ID:      "w_stopped_midnight",
				Initial: false,
				Labels:  []string{"clock_reads_12", "clock_broken", "is_midnight"},
			},
			{
				ID:      "w_calibrated_noon",
				Initial: false,
				Labels:  []string{"clock_reads_12", "ntp_synchronized", "is_noon"},
			},
		},
		Agents: []string{"observer"},
		AgentRelations: []EpistemicEdge{
			{Agent: "observer", From: "w_stopped_noon", To: "w_stopped_midnight"},
			{Agent: "observer", From: "w_stopped_midnight", To: "w_stopped_noon"},
		},
		AutoCloseS4: true,
		Evidence: []WorldEvidenceEntry{
			// Perceptual glance at "12:00" gives fallible local justification for is_noon wherever clock_reads_12 holds
			{World: "w_stopped_noon", Agent: "observer", Term: eGlance, Formula: isNoon},
			{World: "w_stopped_midnight", Agent: "observer", Term: eGlance, Formula: isNoon},
			{World: "w_calibrated_noon", Agent: "observer", Term: eGlance, Formula: isNoon},
			// Calibrated atomic/NTP certificate c_ntp is present ONLY in verified synchronized world w_calibrated_noon
			{World: "w_calibrated_noon", Agent: "observer", Term: cNTP, Formula: isNoon},
		},
	}
}

// JustificationLPSuiteReport summarizes machine-checked Artemov LP, Omniscience Refutation, and Gettier results.
type JustificationLPSuiteReport struct {
	S4FrameAndMonotonicityVerified        bool   `json:"s4_frame_and_monotonicity_verified"`
	HintikkaOmniscienceForcesDistantQ     bool   `json:"hintikka_omniscience_forces_distant_q"`
	ExplicitLPBlocksPrematureOmniscience  bool   `json:"explicit_lp_blocks_premature_omniscience"`
	SynthesizedChainPolynomial            string `json:"synthesized_chain_polynomial"`
	SynthesizedChainDepth                 int    `json:"synthesized_chain_depth"`
	SynthesizedChainComplexity            int    `json:"synthesized_chain_complexity"`
	SynthesizedChainJustifiesDistantQ     bool   `json:"synthesized_chain_justifies_distant_q"`
	GettierStoppedClockLocalJTBHolds      bool   `json:"gettier_stopped_clock_local_jtb_holds"`
	GettierStoppedClockFactiveKnowsFails  bool   `json:"gettier_stopped_clock_factive_knows_fails"`
	CalibratedNTPCertificateSucceeds      bool   `json:"calibrated_ntp_certificate_succeeds"`
	CalibratedNTPProofCheckerIntrospectOK bool   `json:"calibrated_ntp_proof_checker_introspect_ok"`
	InternalizationLemmaVerified          bool   `json:"internalization_lemma_verified"`
	ModalRealizationPrinciplesVerified    bool   `json:"modal_realization_principles_verified"`
	AllChecksPassed                       bool   `json:"all_checks_passed"`
}

// VerifyGettierAndOmniscienceSuite runs and verifies the v0.3.0 Artemov LP & Philosophical Epistemology suite:
//  1. Logical Omniscience Separation: Hintikka K_a forces K_a(q_distant) at depth 0, whereas explicit ProofTerm
//     tracking blocks premature knowledge until SynthesizeModusPonensChain builds c_5 * (c_4 * (c_3 * (c_2 * (c_1 * x)))).
//  2. Russell / Gettier Stopped-Clock Countermodel: local JTB holds at w_stopped_noon via e_glance, yet factive
//     Fitting e_glance : is_noon fails due to accessible w_stopped_midnight, while c_ntp : is_noon succeeds at w_calibrated_noon.
//  3. Constructive Artemov Internalization Lemma & S4 -> LP modal realizations.
func VerifyGettierAndOmniscienceSuite() (JustificationLPSuiteReport, error) {
	rep := JustificationLPSuiteReport{}

	// --- Part 1: Logical Omniscience Separation on a 5-step Deductive Chain ---
	ruleConsts := []string{"c1", "c2", "c3", "c4", "c5"}
	chainAtoms := []string{"p1", "p2", "p3", "p4", "q_distant"}
	allTrueLabels := []string{"p0", "p1", "p2", "p3", "p4", "q_distant"}

	xFact := PVar("x")
	evEntries := []WorldEvidenceEntry{
		{World: "*", Agent: "reasoner", Term: xFact, Formula: LPAtom("p0")},
	}
	prevAtom := "p0"
	for i, cname := range ruleConsts {
		evEntries = append(evEntries, WorldEvidenceEntry{
			World:   "*",
			Agent:   "reasoner",
			Term:    PConst(cname),
			Formula: LPImplies(LPAtom(prevAtom), LPAtom(chainAtoms[i])),
		})
		prevAtom = chainAtoms[i]
	}

	chainTerm, chainJudgment, err := SynthesizeModusPonensChain(xFact, "p0", ruleConsts, chainAtoms)
	if err != nil {
		return rep, err
	}
	rep.SynthesizedChainPolynomial = chainTerm.String()
	rep.SynthesizedChainDepth = chainTerm.Depth()
	rep.SynthesizedChainComplexity = chainTerm.Complexity()

	// Partial chain (only 4 steps instead of 5) and atomic tokens cannot justify q_distant:
	partialTerm, _, err := SynthesizeModusPonensChain(xFact, "p0", ruleConsts[:4], chainAtoms[:4])
	if err != nil {
		return rep, err
	}

	// Evaluate under bounded deduction depth (MaxDeductionDepth=2) first:
	// Hintikka LPKnows STILL immediately forces K_reasoner(q_distant) == true (Logical Omniscience!),
	// whereas neither x, c5, partialTerm, nor even chainTerm (at budget 2 < depth 5) justifies q_distant!
	boundedModel := FittingModel{
		Worlds: []State{
			{ID: "w_epistemic_1", Initial: true, Labels: allTrueLabels},
			{ID: "w_epistemic_2", Initial: false, Labels: allTrueLabels},
		},
		Agents: []string{"reasoner"},
		AgentRelations: []EpistemicEdge{
			{Agent: "reasoner", From: "w_epistemic_1", To: "w_epistemic_2"},
		},
		AutoCloseS4:       true,
		MaxDeductionDepth: 2,
		Evidence:          evEntries,
		Properties: []NamedLPProperty{
			{Name: "hintikka_knows_p0", Formula: LPKnows("reasoner", LPAtom("p0"))},
			{Name: "hintikka_omniscient_q_distant", Formula: LPKnows("reasoner", LPAtom("q_distant"))},
			{Name: "explicit_x_justifies_p0", Formula: LPJustified(xFact, LPAtom("p0"))},
			{Name: "explicit_x_not_q_distant", Formula: LPNot(LPJustified(xFact, LPAtom("q_distant")))},
			{Name: "explicit_partial_not_q_distant", Formula: LPNot(LPJustified(partialTerm, LPAtom("q_distant")))},
			{Name: "bounded_budget_blocks_deep_chain", Formula: LPNot(chainJudgment)},
		},
	}
	boundedRes, err := CheckJustificationLP(boundedModel)
	if err != nil {
		return rep, err
	}
	rep.HintikkaOmniscienceForcesDistantQ = boundedRes.Results[1].HoldsInDesignatedWorld
	rep.ExplicitLPBlocksPrematureOmniscience = boundedRes.Results[2].HoldsInDesignatedWorld &&
		boundedRes.Results[3].HoldsInDesignatedWorld &&
		boundedRes.Results[4].HoldsInDesignatedWorld &&
		boundedRes.Results[5].HoldsInDesignatedWorld

	// Now evaluate with full fixpoint closure (MaxDeductionDepth=0) after synthesizing chainTerm:
	unboundedModel := boundedModel
	unboundedModel.MaxDeductionDepth = 0
	unboundedModel.Properties = []NamedLPProperty{
		{Name: "synthesized_chain_justifies_q_distant", Formula: chainJudgment},
		{Name: "partial_still_not_q_distant", Formula: LPNot(LPJustified(partialTerm, LPAtom("q_distant")))},
	}
	unboundedRes, err := CheckJustificationLP(unboundedModel)
	if err != nil {
		return rep, err
	}
	rep.SynthesizedChainJustifiesDistantQ = unboundedRes.AllPropertiesHold

	// --- Part 2: Russell / Gettier Stopped-Clock Countermodel ---
	gettierModel := BuildStoppedClockGettierModel()
	eGlance := PVar("e_glance")
	cNTP := PConst("c_ntp")
	isNoon := LPAtom("is_noon")

	gettierProps := []NamedLPProperty{
		{Name: "local_jtb_raw_at_stopped_noon", Formula: LPJTBRaw(eGlance, isNoon)},
		{Name: "factive_glance_knowledge_at_stopped_noon", Formula: LPJustified(eGlance, isNoon)},
		{Name: "hintikka_knows_at_stopped_noon", Formula: LPKnows("observer", isNoon)},
		{Name: "calibrated_ntp_knowledge", Formula: LPJustified(cNTP, isNoon)},
		{Name: "calibrated_ntp_proof_checker", Formula: LPJustified(PCheck(cNTP), LPJustified(cNTP, isNoon))},
	}
	gettierRes, err := CheckJustificationLP(gettierModel, gettierProps...)
	if err != nil {
		return rep, err
	}
	rep.S4FrameAndMonotonicityVerified = boundedRes.S4FrameVerified &&
		boundedRes.EvidenceMonotonicityVerified &&
		gettierRes.S4FrameVerified &&
		gettierRes.EvidenceMonotonicityVerified

	// At w_stopped_noon (designated): JTB_raw is TRUE, while e_glance : is_noon and K_observer(is_noon) are FALSE!
	rep.GettierStoppedClockLocalJTBHolds = gettierRes.Results[0].HoldsInDesignatedWorld
	rep.GettierStoppedClockFactiveKnowsFails = !gettierRes.Results[1].HoldsInDesignatedWorld &&
		!gettierRes.Results[2].HoldsInDesignatedWorld

	// c_ntp : is_noon holds ONLY in ["w_calibrated_noon"], NOT in "w_stopped_noon"!
	ntpWorlds := gettierRes.Results[3].SatisfyingWorlds
	chkWorlds := gettierRes.Results[4].SatisfyingWorlds
	rep.CalibratedNTPCertificateSucceeds = len(ntpWorlds) == 1 && ntpWorlds[0] == "w_calibrated_noon"
	rep.CalibratedNTPProofCheckerIntrospectOK = len(chkWorlds) == 1 && chkWorlds[0] == "w_calibrated_noon"

	// --- Part 3: Constructive Artemov Internalization Lemma (SK proof of p -> p) ---
	p := LPAtom("p")
	q := LPAtom("q")
	axS := LPImplies(
		LPImplies(p, LPImplies(LPImplies(p, p), p)),
		LPImplies(LPImplies(p, LPImplies(p, p)), LPImplies(p, p)),
	)
	axK1 := LPImplies(p, LPImplies(LPImplies(p, p), p))
	axK2 := LPImplies(p, LPImplies(p, p))
	skSpec := ConstantSpec{
		{Constant: "c_S", Formula: axS},
		{Constant: "c_K1", Formula: axK1},
		{Constant: "c_K2", Formula: axK2},
	}
	internRes, err := VerifyLPInternalizationLemma(LPImplies(p, p), skSpec)
	if err != nil {
		return rep, err
	}
	// Expect compound SK polynomial ((c_S * c_K1) * c_K2) justifying (p -> p), plus all 4 canonical realizations!
	_ = q
	rep.InternalizationLemmaVerified = internRes.FittingSoundnessOK &&
		internRes.InternalizedTerm.Equal(PApp(PApp(PConst("c_S"), PConst("c_K1")), PConst("c_K2")))
	allRealOK := len(internRes.CanonicalRealizations) == 4
	for _, rw := range internRes.CanonicalRealizations {
		if !rw.VerifiedInLP || !rw.VerifiedOnFitting {
			allRealOK = false
		}
	}
	rep.ModalRealizationPrinciplesVerified = allRealOK

	rep.AllChecksPassed = rep.S4FrameAndMonotonicityVerified &&
		rep.HintikkaOmniscienceForcesDistantQ &&
		rep.ExplicitLPBlocksPrematureOmniscience &&
		rep.SynthesizedChainDepth == 5 &&
		rep.SynthesizedChainJustifiesDistantQ &&
		rep.GettierStoppedClockLocalJTBHolds &&
		rep.GettierStoppedClockFactiveKnowsFails &&
		rep.CalibratedNTPCertificateSucceeds &&
		rep.CalibratedNTPProofCheckerIntrospectOK &&
		rep.InternalizationLemmaVerified &&
		rep.ModalRealizationPrinciplesVerified

	return rep, nil
}
