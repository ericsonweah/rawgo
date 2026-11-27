package kripke

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

var (
	// ErrPDELInvalidModel indicates a malformed ProbEpistemicModel or ProbActionModel
	// (e.g., negative probabilities, unnormalized distribution != 1, or unknown world/event references).
	ErrPDELInvalidModel = errors.New("kripke/pdel: invalid probabilistic epistemic model or action model")
	// ErrPDELInvalidFormula indicates a malformed PDELFormula in Probabilistic DEL evaluation.
	ErrPDELInvalidFormula = errors.New("kripke/pdel: invalid probabilistic dynamic epistemic formula")
	// ErrPDELUnknownWorld indicates that a queried world ID does not exist in the model.
	ErrPDELUnknownWorld = errors.New("kripke/pdel: world not found in probabilistic epistemic model")
	// ErrZeroProbabilityObservation indicates a zero-denominator Bayesian conditioning attempt
	// on an impossible public announcement or zero-likelihood action observation.
	ErrZeroProbabilityObservation = errors.New("kripke/pdel: zero prior probability for observed announcement or action event")
)

const (
	pdelNormTol    = 1e-9
	pdelNumericEps = 1e-12
	pdelSupportEps = 1e-15
)

// --- 1. Multi-Agent Epistemic-Probabilistic Models M = (W, {R_a}, {\mu_{a,w}}, V) ---

// ProbEpistemicModel represents a Kooi (2003) / van Benthem-Gerbrandy-Kooi (2009)
// multi-agent epistemic-probabilistic structure (W, {R_a}_{a in Ag}, {\mu_{a,w}}_{a in Ag, w in W}, V).
type ProbEpistemicModel struct {
	Worlds          []string                                  `json:"worlds"`
	DesignatedWorld string                                    `json:"designated_world,omitempty"`
	Agents          []string                                  `json:"agents"`
	Relations       map[string]map[string][]string            `json:"relations"`     // agent -> fromWorld -> []toWorld
	Probabilities   map[string]map[string]map[string]float64  `json:"probabilities"` // agent -> fromWorld -> toWorld -> prob
	Valuation       map[string]map[string]bool                `json:"valuation"`     // world -> atom -> bool
}

// NewProbEpistemicModel creates an empty multi-agent ProbEpistemicModel for the given agents.
func NewProbEpistemicModel(agents []string) ProbEpistemicModel {
	seen := make(map[string]bool, len(agents))
	cleanAgents := make([]string, 0, len(agents))
	rels := make(map[string]map[string][]string, len(agents))
	probs := make(map[string]map[string]map[string]float64, len(agents))
	for _, raw := range agents {
		a := strings.TrimSpace(raw)
		if a != "" && !seen[a] {
			seen[a] = true
			cleanAgents = append(cleanAgents, a)
			rels[a] = make(map[string][]string)
			probs[a] = make(map[string]map[string]float64)
		}
	}
	return ProbEpistemicModel{
		Agents:        cleanAgents,
		Relations:     rels,
		Probabilities: probs,
		Valuation:     make(map[string]map[string]bool),
	}
}

// AddWorld adds world id with true atomic propositions atoms (first added world becomes DesignatedWorld if unset).
func (m *ProbEpistemicModel) AddWorld(id string, atoms ...string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	if m.Valuation == nil {
		m.Valuation = make(map[string]map[string]bool)
	}
	if _, exists := m.Valuation[id]; !exists {
		m.Worlds = append(m.Worlds, id)
		m.Valuation[id] = make(map[string]bool, len(atoms))
	}
	for _, at := range atoms {
		at = strings.TrimSpace(at)
		if at != "" {
			m.Valuation[id][at] = true
		}
	}
	if m.DesignatedWorld == "" {
		m.DesignatedWorld = id
	}
}

func (m *ProbEpistemicModel) ensureAgent(agent string) string {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return ""
	}
	if m.Relations == nil {
		m.Relations = make(map[string]map[string][]string)
	}
	if m.Probabilities == nil {
		m.Probabilities = make(map[string]map[string]map[string]float64)
	}
	has := false
	for _, a := range m.Agents {
		if a == agent {
			has = true
			break
		}
	}
	if !has {
		m.Agents = append(m.Agents, agent)
	}
	if m.Relations[agent] == nil {
		m.Relations[agent] = make(map[string][]string)
	}
	if m.Probabilities[agent] == nil {
		m.Probabilities[agent] = make(map[string]map[string]float64)
	}
	return agent
}

// AddRelation adds directed epistemic accessibility pair (from, to) in R_agent.
func (m *ProbEpistemicModel) AddRelation(agent, from, to string) {
	agent = m.ensureAgent(agent)
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	if agent == "" || from == "" || to == "" {
		return
	}
	for _, existing := range m.Relations[agent][from] {
		if existing == to {
			return
		}
	}
	m.Relations[agent][from] = append(m.Relations[agent][from], to)
}

// SetDistribution sets subjective probability distribution \mu_{agent, world} : W -> [0, 1].
func (m *ProbEpistemicModel) SetDistribution(agent, world string, dist map[string]float64) {
	agent = m.ensureAgent(agent)
	world = strings.TrimSpace(world)
	if agent == "" || world == "" {
		return
	}
	cp := make(map[string]float64, len(dist))
	for rawU, p := range dist {
		u := strings.TrimSpace(rawU)
		if u != "" {
			cp[u] = p
		}
	}
	m.Probabilities[agent][world] = cp
}

// SetUniformOverAccessible sets \mu_{agent, w} to the uniform distribution over R_agent(w) for every world w in W.
func (m *ProbEpistemicModel) SetUniformOverAccessible(agent string) {
	agent = m.ensureAgent(agent)
	if agent == "" {
		return
	}
	for _, w := range m.Worlds {
		tos := m.Relations[agent][w]
		if len(tos) == 0 {
			continue
		}
		weight := 1.0 / float64(len(tos))
		dist := make(map[string]float64, len(tos))
		for _, u := range tos {
			dist[u] = weight
		}
		m.Probabilities[agent][w] = dist
	}
}

// CloseS5 closes every agent's accessibility relation under reflexivity, symmetry, and transitivity.
func (m *ProbEpistemicModel) CloseS5() {
	n := len(m.Worlds)
	if n == 0 {
		return
	}
	idxOf := make(map[string]int, n)
	for i, w := range m.Worlds {
		idxOf[w] = i
	}
	if m.Relations == nil {
		m.Relations = make(map[string]map[string][]string, len(m.Agents))
	}
	for _, ag := range m.Agents {
		mat := make([][]bool, n)
		for i := 0; i < n; i++ {
			mat[i] = make([]bool, n)
			mat[i][i] = true
		}
		for from, tos := range m.Relations[ag] {
			u, okU := idxOf[from]
			if !okU {
				continue
			}
			for _, to := range tos {
				if v, okV := idxOf[to]; okV {
					mat[u][v] = true
					mat[v][u] = true
				}
			}
		}
		for k := 0; k < n; k++ {
			for u := 0; u < n; u++ {
				if !mat[u][k] {
					continue
				}
				for v := 0; v < n; v++ {
					if mat[k][v] {
						mat[u][v] = true
					}
				}
			}
		}
		adj := make(map[string][]string, n)
		for u := 0; u < n; u++ {
			row := make([]string, 0, n)
			for v := 0; v < n; v++ {
				if mat[u][v] {
					row = append(row, m.Worlds[v])
				}
			}
			adj[m.Worlds[u]] = row
		}
		m.Relations[ag] = adj
	}
}

// Validate checks that m has non-empty worlds, valid accessibility relations, and non-negative
// normalized subjective probability distributions (\sum_{u in W} \mu_{a,w}(u) == 1) for every agent and world.
func (m ProbEpistemicModel) Validate() error {
	_, err := compilePDELModel(m)
	return err
}

// --- 2. Linear Probability & Dynamic Epistemic-Probabilistic Formula AST (PDELFormula) ---

// ProbTerm represents a weighted probability term c_k * P_a(\varphi_k) inside a Fagin-Halpern-Megiddo / Kooi
// linear probability inequality \sum_{k=1}^m c_k P_a(\varphi_k) >= b.
type ProbTerm struct {
	Coeff   float64     `json:"coeff"`
	Formula PDELFormula `json:"formula"`
}

// PDELFormula represents a formula of Kooi-van Benthem Probabilistic Dynamic Epistemic Logic (PDEL):
//   - Propositional: "top", "bot", "atom", "not", "and", "or", "implies", "iff"
//   - Epistemic:     "K" (Knows), "M" (Possible), "E" (EveryoneKnows), "C" (CommonKnowledge)
//   - Probabilistic: "LIN_PROB" (\sum_{k=1}^m c_k P_agent(\varphi_k) >= Threshold, or > Threshold if Strict)
//   - Dynamic:       "PUB_ANNOUNCE" ([!\varphi]_{prob} \psi), "CAN_PUB_ANNOUNCE" (<!\varphi>_{prob} \psi),
//                    "ACTION_BOX" ([A, e]_{prob} \psi), "ACTION_DIA" (<A, e>_{prob} \psi)
type PDELFormula struct {
	Op        string           `json:"op"`
	Atom      string           `json:"atom,omitempty"`
	Agent     string           `json:"agent,omitempty"`
	Group     []string         `json:"group,omitempty"`
	Left      *PDELFormula     `json:"left,omitempty"`
	Right     *PDELFormula     `json:"right,omitempty"`
	Terms     []ProbTerm       `json:"terms,omitempty"`
	Threshold float64          `json:"threshold,omitempty"`
	Strict    bool             `json:"strict,omitempty"`
	Action    *ProbActionModel `json:"action,omitempty"`
	EventID   string           `json:"event_id,omitempty"`
}

func boxPDEL(f PDELFormula) *PDELFormula {
	c := f
	return &c
}

func PDELTop() PDELFormula { return PDELFormula{Op: "top"} }
func PDELBot() PDELFormula { return PDELFormula{Op: "bot"} }

func PDELAtom(atom string) PDELFormula {
	return PDELFormula{Op: "atom", Atom: strings.TrimSpace(atom)}
}

func PDELNot(phi PDELFormula) PDELFormula {
	return PDELFormula{Op: "not", Left: boxPDEL(phi)}
}

func PDELAnd(l, r PDELFormula) PDELFormula {
	return PDELFormula{Op: "and", Left: boxPDEL(l), Right: boxPDEL(r)}
}

func PDELOr(l, r PDELFormula) PDELFormula {
	return PDELFormula{Op: "or", Left: boxPDEL(l), Right: boxPDEL(r)}
}

func PDELImplies(l, r PDELFormula) PDELFormula {
	return PDELFormula{Op: "implies", Left: boxPDEL(l), Right: boxPDEL(r)}
}

func PDELIff(l, r PDELFormula) PDELFormula {
	return PDELFormula{Op: "iff", Left: boxPDEL(l), Right: boxPDEL(r)}
}

func PDELKnows(agent string, phi PDELFormula) PDELFormula {
	return PDELFormula{Op: "K", Agent: strings.TrimSpace(agent), Left: boxPDEL(phi)}
}

func PDELPossible(agent string, phi PDELFormula) PDELFormula {
	return PDELFormula{Op: "M", Agent: strings.TrimSpace(agent), Left: boxPDEL(phi)}
}

func PDELEveryoneKnows(group []string, phi PDELFormula) PDELFormula {
	return PDELFormula{Op: "E", Group: append([]string(nil), group...), Left: boxPDEL(phi)}
}

func PDELCommonKnowledge(group []string, phi PDELFormula) PDELFormula {
	return PDELFormula{Op: "C", Group: append([]string(nil), group...), Left: boxPDEL(phi)}
}

// PDELLinearProb constructs the linear probability inequality \sum_{k=1}^m c_k P_agent(\varphi_k) >= threshold.
func PDELLinearProb(agent string, terms []ProbTerm, threshold float64) PDELFormula {
	return PDELFormula{
		Op:        "LIN_PROB",
		Agent:     strings.TrimSpace(agent),
		Terms:     append([]ProbTerm(nil), terms...),
		Threshold: threshold,
		Strict:    false,
	}
}

// PDELLinearProbStrict constructs the strict linear probability inequality \sum_{k=1}^m c_k P_agent(\varphi_k) > threshold.
func PDELLinearProbStrict(agent string, terms []ProbTerm, threshold float64) PDELFormula {
	return PDELFormula{
		Op:        "LIN_PROB",
		Agent:     strings.TrimSpace(agent),
		Terms:     append([]ProbTerm(nil), terms...),
		Threshold: threshold,
		Strict:    true,
	}
}

// PDELProbAtLeast constructs P_agent(phi) >= b.
func PDELProbAtLeast(agent string, phi PDELFormula, b float64) PDELFormula {
	return PDELLinearProb(agent, []ProbTerm{{Coeff: 1.0, Formula: phi}}, b)
}

// PDELProbAtMost constructs P_agent(phi) <= b (encoded as -P_agent(phi) >= -b).
func PDELProbAtMost(agent string, phi PDELFormula, b float64) PDELFormula {
	return PDELLinearProb(agent, []ProbTerm{{Coeff: -1.0, Formula: phi}}, -b)
}

// PDELProbEquals constructs P_agent(phi) == b (encoded as P_agent(phi) >= b /\ P_agent(phi) <= b).
func PDELProbEquals(agent string, phi PDELFormula, b float64) PDELFormula {
	return PDELAnd(PDELProbAtLeast(agent, phi, b), PDELProbAtMost(agent, phi, b))
}

// PDELProbGreater constructs P_agent(phi) > b.
func PDELProbGreater(agent string, phi PDELFormula, b float64) PDELFormula {
	return PDELLinearProbStrict(agent, []ProbTerm{{Coeff: 1.0, Formula: phi}}, b)
}

// PDELCondProbAtLeast constructs conditional probability P_agent(phi | givenPsi) >= b
// via Fagin-Halpern-Megiddo / Kooi polynomial clearing of denominators:
//
//	P_agent(phi /\ givenPsi) - b * P_agent(givenPsi) >= 0
//
// completely avoiding division-by-zero when P_agent(givenPsi) == 0!
func PDELCondProbAtLeast(agent string, phi, givenPsi PDELFormula, b float64) PDELFormula {
	return PDELLinearProb(
		agent,
		[]ProbTerm{
			{Coeff: 1.0, Formula: PDELAnd(phi, givenPsi)},
			{Coeff: -b, Formula: givenPsi},
		},
		0.0,
	)
}

// PDELCondProbAtMost constructs conditional probability P_agent(phi | givenPsi) <= b
// via polynomial clearing of denominators: b * P_agent(givenPsi) - P_agent(phi /\ givenPsi) >= 0.
func PDELCondProbAtMost(agent string, phi, givenPsi PDELFormula, b float64) PDELFormula {
	return PDELLinearProb(
		agent,
		[]ProbTerm{
			{Coeff: -1.0, Formula: PDELAnd(phi, givenPsi)},
			{Coeff: b, Formula: givenPsi},
		},
		0.0,
	)
}

// PDELCondProbEquals constructs P_agent(phi | givenPsi) == b without division-by-zero.
func PDELCondProbEquals(agent string, phi, givenPsi PDELFormula, b float64) PDELFormula {
	return PDELAnd(
		PDELCondProbAtLeast(agent, phi, givenPsi, b),
		PDELCondProbAtMost(agent, phi, givenPsi, b),
	)
}

// PDELAfterPublicAnnouncement constructs Kooi's dynamic public announcement box [!\varphi]_{prob} \psi:
// holds at (M, w) iff (M, w |= \varphi  ==>  (M|_\varphi, w) |= \psi).
func PDELAfterPublicAnnouncement(announcePhi, postPsi PDELFormula) PDELFormula {
	return PDELFormula{Op: "PUB_ANNOUNCE", Left: boxPDEL(announcePhi), Right: boxPDEL(postPsi)}
}

// PDELCanPublicAnnounce constructs Kooi's dynamic public announcement diamond <!\varphi>_{prob} \psi:
// holds at (M, w) iff (M, w |= \varphi  &&  (M|_\varphi, w) |= \psi).
func PDELCanPublicAnnounce(announcePhi, postPsi PDELFormula) PDELFormula {
	return PDELFormula{Op: "CAN_PUB_ANNOUNCE", Left: boxPDEL(announcePhi), Right: boxPDEL(postPsi)}
}

// PDELAfterAction constructs van Benthem-Gerbrandy-Kooi dynamic action-model box [A, eventID]_{prob} \psi:
// holds at (M, w) iff (preProb(eventID, w) > 0  ==>  (M (x) A, w@eventID) |= \psi).
func PDELAfterAction(actionModel ProbActionModel, eventID string, postPsi PDELFormula) PDELFormula {
	amCopy := actionModel
	return PDELFormula{
		Op:      "ACTION_BOX",
		Action:  &amCopy,
		EventID: strings.TrimSpace(eventID),
		Left:    boxPDEL(postPsi),
	}
}

// PDELCanExecuteAction constructs dynamic action-model diamond <A, eventID>_{prob} \psi:
// holds at (M, w) iff (preProb(eventID, w) > 0  &&  (M (x) A, w@eventID) |= \psi).
func PDELCanExecuteAction(actionModel ProbActionModel, eventID string, postPsi PDELFormula) PDELFormula {
	amCopy := actionModel
	return PDELFormula{
		Op:      "ACTION_DIA",
		Action:  &amCopy,
		EventID: strings.TrimSpace(eventID),
		Left:    boxPDEL(postPsi),
	}
}

// --- 3. Probabilistic Action Model A = (E, {\sim_a}, {preProb_e}, {\Phi_a}, {post_e}) ---

// WeightedPrecondition pairs a protocol guard formula Condition with an action-execution weight Prob in [0, 1].
type WeightedPrecondition struct {
	Condition PDELFormula `json:"condition"`
	Prob      float64     `json:"prob"`
}

// ProbActionEvent represents an event e in E of a van Benthem-Gerbrandy-Kooi Probabilistic Action Model:
//   - ID:               unique event identifier
//   - Precondition:     optional crisp boolean guard formula (if non-nil and false at w, preProb(e, w) = 0)
//   - WorldPreProbs:    optional explicit per-world occurrence probabilities w |-> P(e | w) in [0, 1]
//   - FormulaPreProbs:  optional state-formula protocol weights (enabling world-name-independent randomized protocols!)
//   - Postconditions:   optional factual/ontic valuation updates atom |-> formula evaluated in pre-state (M, w)
type ProbActionEvent struct {
	ID              string                  `json:"id"`
	Precondition    *PDELFormula            `json:"precondition,omitempty"`
	WorldPreProbs   map[string]float64      `json:"world_pre_probs,omitempty"`
	FormulaPreProbs []WeightedPrecondition  `json:"formula_pre_probs,omitempty"`
	Postconditions  map[string]PDELFormula  `json:"postconditions,omitempty"`
}

// ProbActionModel represents a Kooi / van Benthem-Gerbrandy-Kooi Probabilistic Action Model:
//   - Events:           non-empty set E of probabilistic/ontic events
//   - DesignatedEvent:  optional actual executed event e_0 in E
//   - Agents:           participating agents
//   - Relations:        epistemic event indistinguishability ~_a (if omitted for a, derived from ObservationProbs > 0)
//   - ObservationProbs: agent observation likelihoods \Phi_{a, e}(f) (agent -> actualEvent e -> candidateEvent f -> prob;
//                       if omitted for (a, e), defaults to uniform over Relations[a][e], or point mass 1 on {e})
type ProbActionModel struct {
	Events           []ProbActionEvent                          `json:"events"`
	DesignatedEvent  string                                     `json:"designated_event,omitempty"`
	Agents           []string                                   `json:"agents"`
	Relations        map[string]map[string][]string             `json:"relations,omitempty"`
	ObservationProbs map[string]map[string]map[string]float64   `json:"observation_probs,omitempty"`
}

// --- 4. Model Compiler & PDEL Evaluator ---

type compiledPDELModel struct {
	raw     ProbEpistemicModel
	worlds  []string
	idxByW  map[string]int
	agents  []string
	idxByAg map[string]int
	succ    [][][]int     // [agentIdx][worldIdx] -> []worldIdx
	mu      [][][]float64 // [agentIdx][worldIdx][targetWorldIdx] -> prob in [0,1]
	labels  []map[string]bool
}

func compilePDELModel(m ProbEpistemicModel) (*compiledPDELModel, error) {
	n := len(m.Worlds)
	if n == 0 {
		return nil, fmt.Errorf("%w: model requires at least one world", ErrPDELInvalidModel)
	}
	worlds := make([]string, n)
	idxByW := make(map[string]int, n)
	labels := make([]map[string]bool, n)

	for i, rawW := range m.Worlds {
		w := strings.TrimSpace(rawW)
		if w == "" {
			return nil, fmt.Errorf("%w: empty world ID at index %d", ErrPDELInvalidModel, i)
		}
		if _, dup := idxByW[w]; dup {
			return nil, fmt.Errorf("%w: duplicate world ID %q", ErrPDELInvalidModel, w)
		}
		worlds[i] = w
		idxByW[w] = i
		vmap := make(map[string]bool)
		if src := m.Valuation[w]; src != nil {
			for rawAt, truth := range src {
				if truth {
					at := strings.TrimSpace(rawAt)
					if at != "" {
						vmap[at] = true
					}
				}
			}
		}
		labels[i] = vmap
	}

	if dw := strings.TrimSpace(m.DesignatedWorld); dw != "" {
		if _, ok := idxByW[dw]; !ok {
			return nil, fmt.Errorf("%w: designated world %q not in worlds", ErrPDELInvalidModel, dw)
		}
	}

	idxByAg := make(map[string]int)
	var agents []string
	addAg := func(raw string) {
		a := strings.TrimSpace(raw)
		if a != "" {
			if _, ok := idxByAg[a]; !ok {
				idxByAg[a] = len(agents)
				agents = append(agents, a)
			}
		}
	}
	for _, a := range m.Agents {
		addAg(a)
	}
	if len(m.Relations) > 0 {
		keys := make([]string, 0, len(m.Relations))
		for k := range m.Relations {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			addAg(k)
		}
	}
	if len(m.Probabilities) > 0 {
		keys := make([]string, 0, len(m.Probabilities))
		for k := range m.Probabilities {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			addAg(k)
		}
	}
	if len(agents) == 0 {
		return nil, fmt.Errorf("%w: model requires at least one agent", ErrPDELInvalidModel)
	}

	numAg := len(agents)
	mu := make([][][]float64, numAg)
	succ := make([][][]int, numAg)

	for ai, ag := range agents {
		agProbs := m.Probabilities[ag]
		if agProbs == nil {
			return nil, fmt.Errorf("%w: missing probability distributions for agent %q", ErrPDELInvalidModel, ag)
		}
		mu[ai] = make([][]float64, n)
		for u, w := range worlds {
			dist := agProbs[w]
			if dist == nil {
				return nil, fmt.Errorf("%w: missing probability distribution mu_{%s, %s}", ErrPDELInvalidModel, ag, w)
			}
			row := make([]float64, n)
			sum := 0.0
			for rawTarget, p := range dist {
				v, ok := idxByW[strings.TrimSpace(rawTarget)]
				if !ok {
					return nil, fmt.Errorf("%w: mu_{%s, %s} references unknown world %q", ErrPDELInvalidModel, ag, w, rawTarget)
				}
				if math.IsNaN(p) || math.IsInf(p, 0) || p < -pdelNumericEps || p > 1.0+pdelNormTol {
					return nil, fmt.Errorf("%w: invalid probability %.6g in mu_{%s, %s}(%s)", ErrPDELInvalidModel, p, ag, w, rawTarget)
				}
				if p < 0 {
					p = 0
				}
				row[v] += p
				sum += p
			}
			if math.Abs(sum-1.0) > pdelNormTol {
				return nil, fmt.Errorf("%w: mu_{%s, %s} sums to %.12f (expected 1.0)", ErrPDELInvalidModel, ag, w, sum)
			}
			mu[ai][u] = row
		}

		succ[ai] = make([][]int, n)
		agRel := m.Relations[ag]
		for u, w := range worlds {
			if agRel != nil && len(agRel[w]) > 0 {
				seen := make(map[int]bool, len(agRel[w]))
				row := make([]int, 0, len(agRel[w]))
				for _, rawTo := range agRel[w] {
					v, ok := idxByW[strings.TrimSpace(rawTo)]
					if !ok {
						return nil, fmt.Errorf("%w: R_%s(%s) references unknown world %q", ErrPDELInvalidModel, ag, w, rawTo)
					}
					if !seen[v] {
						seen[v] = true
						row = append(row, v)
					}
				}
				succ[ai][u] = row
			} else {
				// Auto-derive R_a(w) from support of \mu_{a, w} when explicit R_a(w) is omitted
				var row []int
				for v := 0; v < n; v++ {
					if mu[ai][u][v] > pdelSupportEps {
						row = append(row, v)
					}
				}
				succ[ai][u] = row
			}
		}
	}

	return &compiledPDELModel{
		raw:     m,
		worlds:  worlds,
		idxByW:  idxByW,
		agents:  agents,
		idxByAg: idxByAg,
		succ:    succ,
		mu:      mu,
		labels:  labels,
	}, nil
}

func (cm *compiledPDELModel) resolveGroup(grp []string) ([]int, error) {
	if len(grp) == 0 {
		out := make([]int, len(cm.agents))
		for i := range cm.agents {
			out[i] = i
		}
		return out, nil
	}
	seen := make(map[int]bool, len(grp))
	out := make([]int, 0, len(grp))
	for _, g := range grp {
		ai, ok := cm.idxByAg[strings.TrimSpace(g)]
		if !ok {
			return nil, fmt.Errorf("%w: unknown agent %q in group modality", ErrPDELInvalidFormula, g)
		}
		if !seen[ai] {
			seen[ai] = true
			out = append(out, ai)
		}
	}
	return out, nil
}

func (cm *compiledPDELModel) evalVec(f PDELFormula) ([]bool, error) {
	n := len(cm.worlds)
	out := make([]bool, n)

	switch strings.ToUpper(strings.TrimSpace(f.Op)) {
	case "TOP", "TRUE":
		for i := range out {
			out[i] = true
		}
		return out, nil

	case "BOT", "FALSE":
		return out, nil

	case "ATOM":
		at := strings.TrimSpace(f.Atom)
		if at == "" {
			return nil, fmt.Errorf("%w: empty atom name", ErrPDELInvalidFormula)
		}
		for u := 0; u < n; u++ {
			out[u] = cm.labels[u][at]
		}
		return out, nil

	case "NOT":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: NOT requires subformula", ErrPDELInvalidFormula)
		}
		l, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = !l[u]
		}
		return out, nil

	case "AND":
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: AND requires Left and Right", ErrPDELInvalidFormula)
		}
		l, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		r, err := cm.evalVec(*f.Right)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = l[u] && r[u]
		}
		return out, nil

	case "OR":
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: OR requires Left and Right", ErrPDELInvalidFormula)
		}
		l, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		r, err := cm.evalVec(*f.Right)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = l[u] || r[u]
		}
		return out, nil

	case "IMPLIES":
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: IMPLIES requires Left and Right", ErrPDELInvalidFormula)
		}
		l, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		r, err := cm.evalVec(*f.Right)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = !l[u] || r[u]
		}
		return out, nil

	case "IFF":
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: IFF requires Left and Right", ErrPDELInvalidFormula)
		}
		l, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		r, err := cm.evalVec(*f.Right)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = l[u] == r[u]
		}
		return out, nil

	case "K":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: Knows requires subformula", ErrPDELInvalidFormula)
		}
		ai, ok := cm.idxByAg[strings.TrimSpace(f.Agent)]
		if !ok {
			return nil, fmt.Errorf("%w: unknown agent %q in K", ErrPDELInvalidFormula, f.Agent)
		}
		phi, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			knows := true
			for _, v := range cm.succ[ai][u] {
				if !phi[v] {
					knows = false
					break
				}
			}
			out[u] = knows
		}
		return out, nil

	case "M", "POSSIBLE":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: Possible requires subformula", ErrPDELInvalidFormula)
		}
		ai, ok := cm.idxByAg[strings.TrimSpace(f.Agent)]
		if !ok {
			return nil, fmt.Errorf("%w: unknown agent %q in Possible", ErrPDELInvalidFormula, f.Agent)
		}
		phi, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			for _, v := range cm.succ[ai][u] {
				if phi[v] {
					out[u] = true
					break
				}
			}
		}
		return out, nil

	case "E":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: EveryoneKnows requires subformula", ErrPDELInvalidFormula)
		}
		grp, err := cm.resolveGroup(f.Group)
		if err != nil {
			return nil, err
		}
		phi, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			allKnow := true
			for _, ai := range grp {
				for _, v := range cm.succ[ai][u] {
					if !phi[v] {
						allKnow = false
						break
					}
				}
				if !allKnow {
					break
				}
			}
			out[u] = allKnow
		}
		return out, nil

	case "C":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: CommonKnowledge requires subformula", ErrPDELInvalidFormula)
		}
		grp, err := cm.resolveGroup(f.Group)
		if err != nil {
			return nil, err
		}
		phi, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		visited := make([]int, n)
		queue := make([]int, 0, n)
		for u := 0; u < n; u++ {
			stamp := u + 1
			queue = queue[:0]
			okCK := true
			for _, ai := range grp {
				for _, v := range cm.succ[ai][u] {
					if visited[v] != stamp {
						visited[v] = stamp
						if !phi[v] {
							okCK = false
							break
						}
						queue = append(queue, v)
					}
				}
				if !okCK {
					break
				}
			}
			for head := 0; okCK && head < len(queue); head++ {
				curr := queue[head]
				for _, ai := range grp {
					for _, nxt := range cm.succ[ai][curr] {
						if visited[nxt] != stamp {
							visited[nxt] = stamp
							if !phi[nxt] {
								okCK = false
								break
							}
							queue = append(queue, nxt)
						}
					}
					if !okCK {
						break
					}
				}
			}
			out[u] = okCK
		}
		return out, nil

	case "LIN_PROB":
		ai, ok := cm.idxByAg[strings.TrimSpace(f.Agent)]
		if !ok {
			return nil, fmt.Errorf("%w: unknown agent %q in linear probability formula", ErrPDELInvalidFormula, f.Agent)
		}
		if len(f.Terms) == 0 {
			return nil, fmt.Errorf("%w: linear probability formula requires at least one term", ErrPDELInvalidFormula)
		}
		if math.IsNaN(f.Threshold) || math.IsInf(f.Threshold, 0) {
			return nil, fmt.Errorf("%w: non-finite threshold in linear probability formula", ErrPDELInvalidFormula)
		}
		termSats := make([][]bool, len(f.Terms))
		for k, tm := range f.Terms {
			if math.IsNaN(tm.Coeff) || math.IsInf(tm.Coeff, 0) {
				return nil, fmt.Errorf("%w: non-finite coefficient in linear probability formula", ErrPDELInvalidFormula)
			}
			sv, err := cm.evalVec(tm.Formula)
			if err != nil {
				return nil, err
			}
			termSats[k] = sv
		}
		for u := 0; u < n; u++ {
			dist := cm.mu[ai][u]
			lhs := 0.0
			for k, tm := range f.Terms {
				p := 0.0
				sv := termSats[k]
				for v := 0; v < n; v++ {
					if sv[v] {
						p += dist[v]
					}
				}
				lhs += tm.Coeff * p
			}
			if f.Strict {
				out[u] = lhs > f.Threshold+pdelNumericEps
			} else {
				out[u] = lhs+pdelNumericEps >= f.Threshold
			}
		}
		return out, nil

	case "PUB_ANNOUNCE", "CAN_PUB_ANNOUNCE":
		isBox := strings.ToUpper(strings.TrimSpace(f.Op)) == "PUB_ANNOUNCE"
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: public announcement modality requires Left and Right", ErrPDELInvalidFormula)
		}
		satPhi, err := cm.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		anyPhi := false
		for _, s := range satPhi {
			if s {
				anyPhi = true
				break
			}
		}
		if !anyPhi {
			if isBox {
				for i := range out {
					out[i] = true
				}
			}
			return out, nil
		}
		baseNoDesig := cm.raw
		baseNoDesig.DesignatedWorld = ""
		updated, err := restrictProbPublicAnnouncementCompiled(cm, satPhi, false)
		if err != nil {
			return nil, err
		}
		cmUpd, err := compilePDELModel(updated)
		if err != nil {
			return nil, err
		}
		satPsi, err := cmUpd.evalVec(*f.Right)
		if err != nil {
			return nil, err
		}
		for u, w := range cm.worlds {
			if !satPhi[u] {
				out[u] = isBox
				continue
			}
			uUpd := cmUpd.idxByW[w]
			out[u] = satPsi[uUpd]
		}
		return out, nil

	case "ACTION_BOX", "ACTION_DIA":
		isBox := strings.ToUpper(strings.TrimSpace(f.Op)) == "ACTION_BOX"
		if f.Action == nil || f.Left == nil || strings.TrimSpace(f.EventID) == "" {
			return nil, fmt.Errorf("%w: action modality requires Action, EventID, and post-formula", ErrPDELInvalidFormula)
		}
		evID := strings.TrimSpace(f.EventID)
		preProbs, eventIdx, err := computeActionPreProbs(cm, *f.Action)
		if err != nil {
			return nil, err
		}
		ei, okE := eventIdx[evID]
		if !okE {
			return nil, fmt.Errorf("%w: unknown event %q in action modality", ErrPDELInvalidFormula, evID)
		}
		anyExec := false
		for u := 0; u < n; u++ {
			if preProbs[ei][u] > pdelSupportEps {
				anyExec = true
				break
			}
		}
		if !anyExec {
			if isBox {
				for i := range out {
					out[i] = true
				}
			}
			return out, nil
		}
		noDesigAM := *f.Action
		noDesigAM.DesignatedEvent = ""
		baseNoDesig := cm.raw
		baseNoDesig.DesignatedWorld = ""
		updated, err := productUpdateProbCompiled(cm, baseNoDesig, noDesigAM, preProbs, eventIdx)
		if err != nil {
			return nil, err
		}
		cmUpd, err := compilePDELModel(updated)
		if err != nil {
			return nil, err
		}
		satPsi, err := cmUpd.evalVec(*f.Left)
		if err != nil {
			return nil, err
		}
		for u, w := range cm.worlds {
			if preProbs[ei][u] <= pdelSupportEps {
				out[u] = isBox
				continue
			}
			prodID := w + "@" + evID
			uUpd := cmUpd.idxByW[prodID]
			out[u] = satPsi[uUpd]
		}
		return out, nil

	default:
		return nil, fmt.Errorf("%w: unsupported PDEL operator %q", ErrPDELInvalidFormula, f.Op)
	}
}

// EvalPDELAll evaluates phi across every world w in m, returning a world -> bool satisfaction map.
func EvalPDELAll(m ProbEpistemicModel, phi PDELFormula) (map[string]bool, error) {
	cm, err := compilePDELModel(m)
	if err != nil {
		return nil, err
	}
	sat, err := cm.evalVec(phi)
	if err != nil {
		return nil, err
	}
	res := make(map[string]bool, len(cm.worlds))
	for i, w := range cm.worlds {
		res[w] = sat[i]
	}
	return res, nil
}

// EvalPDELAt evaluates M, world |= phi on a pointed ProbEpistemicModel.
func EvalPDELAt(m ProbEpistemicModel, world string, phi PDELFormula) (bool, error) {
	cm, err := compilePDELModel(m)
	if err != nil {
		return false, err
	}
	u, ok := cm.idxByW[strings.TrimSpace(world)]
	if !ok {
		return false, fmt.Errorf("%w: %q", ErrPDELUnknownWorld, world)
	}
	sat, err := cm.evalVec(phi)
	if err != nil {
		return false, err
	}
	return sat[u], nil
}

// EvalPDELProbAt computes exact numerical subjective probability P_{agent, world}(phi) in [0, 1].
func EvalPDELProbAt(m ProbEpistemicModel, agent, world string, phi PDELFormula) (float64, error) {
	cm, err := compilePDELModel(m)
	if err != nil {
		return 0, err
	}
	ai, okA := cm.idxByAg[strings.TrimSpace(agent)]
	if !okA {
		return 0, fmt.Errorf("%w: unknown agent %q", ErrPDELInvalidFormula, agent)
	}
	u, okW := cm.idxByW[strings.TrimSpace(world)]
	if !okW {
		return 0, fmt.Errorf("%w: %q", ErrPDELUnknownWorld, world)
	}
	sat, err := cm.evalVec(phi)
	if err != nil {
		return 0, err
	}
	prob := 0.0
	for v, holds := range sat {
		if holds {
			prob += cm.mu[ai][u][v]
		}
	}
	return prob, nil
}

// EvalPDELCondProbAt computes numerical conditional probability P_{agent, world}(phi | givenPsi),
// returning ErrZeroProbabilityObservation if P_{agent, world}(givenPsi) == 0.
func EvalPDELCondProbAt(m ProbEpistemicModel, agent, world string, phi, givenPsi PDELFormula) (float64, error) {
	denom, err := EvalPDELProbAt(m, agent, world, givenPsi)
	if err != nil {
		return 0, err
	}
	if denom <= pdelSupportEps {
		return 0, fmt.Errorf("%w: P_%s(givenPsi) == 0 at %q", ErrZeroProbabilityObservation, agent, world)
	}
	num, err := EvalPDELProbAt(m, agent, world, PDELAnd(phi, givenPsi))
	if err != nil {
		return 0, err
	}
	return num / denom, nil
}

// --- 5. Kooi's Probabilistic Public Announcement & Bayesian Action-Model Product Update ---

func restrictProbPublicAnnouncementCompiled(cm *compiledPDELModel, keep []bool, enforceDesignated bool) (ProbEpistemicModel, error) {
	var keptIdx []int
	keepName := make(map[string]bool)
	for i, w := range cm.worlds {
		if keep[i] {
			keptIdx = append(keptIdx, i)
			keepName[w] = true
		}
	}
	if len(keptIdx) == 0 {
		return ProbEpistemicModel{}, fmt.Errorf("%w: no world satisfies announced formula", ErrZeroProbabilityObservation)
	}
	desig := strings.TrimSpace(cm.raw.DesignatedWorld)
	if enforceDesignated && desig != "" && !keepName[desig] {
		return ProbEpistemicModel{}, fmt.Errorf("%w: designated world %q refutes truthful announcement", ErrZeroProbabilityObservation, desig)
	}

	out := NewProbEpistemicModel(cm.agents)
	for _, u := range keptIdx {
		w := cm.worlds[u]
		out.Worlds = append(out.Worlds, w)
		vcopy := make(map[string]bool, len(cm.labels[u]))
		for at, truth := range cm.labels[u] {
			if truth {
				vcopy[at] = true
			}
		}
		out.Valuation[w] = vcopy
	}
	if desig != "" && keepName[desig] {
		out.DesignatedWorld = desig
	} else {
		out.DesignatedWorld = out.Worlds[0]
	}

	for ai, ag := range cm.agents {
		adj := make(map[string][]string, len(keptIdx))
		pMap := make(map[string]map[string]float64, len(keptIdx))

		for _, u := range keptIdx {
			w := cm.worlds[u]
			var row []string
			for _, v := range cm.succ[ai][u] {
				if keep[v] {
					row = append(row, cm.worlds[v])
				}
			}
			if len(row) > 0 {
				adj[w] = row
			}

			denom := 0.0
			for _, v := range keptIdx {
				denom += cm.mu[ai][u][v]
			}
			if denom <= pdelSupportEps {
				return ProbEpistemicModel{}, fmt.Errorf(
					"%w: agent %q at world %q assigns zero prior probability to announced formula",
					ErrZeroProbabilityObservation, ag, w,
				)
			}
			dist := make(map[string]float64, len(keptIdx))
			for _, v := range keptIdx {
				p := cm.mu[ai][u][v] / denom
				if p > 0 {
					dist[cm.worlds[v]] = p
				}
			}
			pMap[w] = dist
		}
		out.Relations[ag] = adj
		out.Probabilities[ag] = pMap
	}
	return out, nil
}

// ProbabilisticPublicAnnouncement computes Kooi's (2003) probabilistic model restriction M|_phi:
//   - W' = { w in W | M, w |= phi }
//   - R'_a = R_a intersect (W' x W')
//   - \mu'_{a,w}(u) = \mu_{a,w}(u) / \sum_{v in W'} \mu_{a,w}(v)
//
// Returns ErrZeroProbabilityObservation if phi is false everywhere, false at DesignatedWorld (when set),
// or assigned zero prior probability by any agent at a surviving world.
func ProbabilisticPublicAnnouncement(m ProbEpistemicModel, phi PDELFormula) (ProbEpistemicModel, error) {
	cm, err := compilePDELModel(m)
	if err != nil {
		return ProbEpistemicModel{}, err
	}
	keep, err := cm.evalVec(phi)
	if err != nil {
		return ProbEpistemicModel{}, err
	}
	return restrictProbPublicAnnouncementCompiled(cm, keep, true)
}

func computeActionPreProbs(cm *compiledPDELModel, actionModel ProbActionModel) ([][]float64, map[string]int, error) {
	numE := len(actionModel.Events)
	if numE == 0 {
		return nil, nil, fmt.Errorf("%w: ProbActionModel requires at least one event", ErrPDELInvalidModel)
	}
	numW := len(cm.worlds)
	eventIdx := make(map[string]int, numE)
	preProbs := make([][]float64, numE)

	for ei, ev := range actionModel.Events {
		eid := strings.TrimSpace(ev.ID)
		if eid == "" {
			return nil, nil, fmt.Errorf("%w: empty event ID at index %d", ErrPDELInvalidModel, ei)
		}
		if _, dup := eventIdx[eid]; dup {
			return nil, nil, fmt.Errorf("%w: duplicate event ID %q", ErrPDELInvalidModel, eid)
		}
		eventIdx[eid] = ei

		row := make([]float64, numW)
		for u := 0; u < numW; u++ {
			row[u] = 1.0
		}

		if ev.Precondition != nil {
			sat, err := cm.evalVec(*ev.Precondition)
			if err != nil {
				return nil, nil, fmt.Errorf("precondition of event %q failed: %w", eid, err)
			}
			for u := 0; u < numW; u++ {
				if !sat[u] {
					row[u] = 0.0
				}
			}
		}

		if len(ev.FormulaPreProbs) > 0 {
			condSats := make([][]bool, len(ev.FormulaPreProbs))
			for k, wp := range ev.FormulaPreProbs {
				if math.IsNaN(wp.Prob) || math.IsInf(wp.Prob, 0) || wp.Prob < -pdelNumericEps || wp.Prob > 1.0+pdelNormTol {
					return nil, nil, fmt.Errorf("%w: invalid FormulaPreProb %.6g on event %q", ErrPDELInvalidModel, wp.Prob, eid)
				}
				cs, err := cm.evalVec(wp.Condition)
				if err != nil {
					return nil, nil, fmt.Errorf("FormulaPreProbs[%d] on event %q failed: %w", k, eid, err)
				}
				condSats[k] = cs
			}
			for u := 0; u < numW; u++ {
				matched := false
				matchedVal := 0.0
				for k, wp := range ev.FormulaPreProbs {
					if condSats[k][u] {
						val := wp.Prob
						if val < 0 {
							val = 0
						}
						if matched && math.Abs(matchedVal-val) > pdelNormTol {
							return nil, nil, fmt.Errorf("%w: overlapping conflicting FormulaPreProbs on event %q at world %q", ErrPDELInvalidModel, eid, cm.worlds[u])
						}
						matched = true
						matchedVal = val
					}
				}
				if matched {
					row[u] *= matchedVal
				} else {
					row[u] = 0.0
				}
			}
		}

		if len(ev.WorldPreProbs) > 0 {
			wVec := make([]float64, numW)
			for rawW, p := range ev.WorldPreProbs {
				u, ok := cm.idxByW[strings.TrimSpace(rawW)]
				if !ok {
					return nil, nil, fmt.Errorf("%w: WorldPreProbs on event %q references unknown world %q", ErrPDELInvalidModel, eid, rawW)
				}
				if math.IsNaN(p) || math.IsInf(p, 0) || p < -pdelNumericEps || p > 1.0+pdelNormTol {
					return nil, nil, fmt.Errorf("%w: invalid WorldPreProb %.6g on event %q at %q", ErrPDELInvalidModel, p, eid, rawW)
				}
				if p < 0 {
					p = 0
				}
				wVec[u] = p
			}
			for u := 0; u < numW; u++ {
				row[u] *= wVec[u]
			}
		}

		preProbs[ei] = row
	}

	return preProbs, eventIdx, nil
}

func productUpdateProbCompiled(
	cm *compiledPDELModel,
	m ProbEpistemicModel,
	actionModel ProbActionModel,
	preProbs [][]float64,
	eventIdx map[string]int,
) (ProbEpistemicModel, error) {
	numW := len(cm.worlds)
	numE := len(actionModel.Events)

	// Evaluate ontic postconditions in pre-update model M
	postSat := make([]map[string][]bool, numE)
	for ei, ev := range actionModel.Events {
		if len(ev.Postconditions) > 0 {
			pm := make(map[string][]bool, len(ev.Postconditions))
			for rawAt, pf := range ev.Postconditions {
				at := strings.TrimSpace(rawAt)
				if at == "" {
					return ProbEpistemicModel{}, fmt.Errorf("%w: empty postcondition atom on event %q", ErrPDELInvalidModel, ev.ID)
				}
				sv, err := cm.evalVec(pf)
				if err != nil {
					return ProbEpistemicModel{}, fmt.Errorf("postcondition[%q] on event %q failed: %w", at, ev.ID, err)
				}
				pm[at] = sv
			}
			postSat[ei] = pm
		}
	}

	// Validate that action agents are known in M (every agent needs prior \mu_{a, w})
	for _, rawA := range actionModel.Agents {
		a := strings.TrimSpace(rawA)
		if a != "" {
			if _, ok := cm.idxByAg[a]; !ok {
				return ProbEpistemicModel{}, fmt.Errorf("%w: action model references agent %q without prior in M", ErrPDELInvalidModel, a)
			}
		}
	}

	numAg := len(cm.agents)
	// actionRel[ai][ei][fi] = true iff ei ~_a fi; obsPhi[ai][ei][fi] = \Phi_{a, ei}(fi)
	actionRel := make([][][]bool, numAg)
	obsPhi := make([][][]float64, numAg)

	for ai, ag := range cm.agents {
		actionRel[ai] = make([][]bool, numE)
		obsPhi[ai] = make([][]float64, numE)

		var relMap map[string][]string
		if actionModel.Relations != nil {
			relMap = actionModel.Relations[ag]
		}
		var obsMap map[string]map[string]float64
		if actionModel.ObservationProbs != nil {
			obsMap = actionModel.ObservationProbs[ag]
		}

		// Validate no unknown source event keys in relMap / obsMap
		for fromKey := range relMap {
			if _, ok := eventIdx[strings.TrimSpace(fromKey)]; !ok {
				return ProbEpistemicModel{}, fmt.Errorf("%w: Relations[%q] references unknown event %q", ErrPDELInvalidModel, ag, fromKey)
			}
		}
		for fromKey := range obsMap {
			if _, ok := eventIdx[strings.TrimSpace(fromKey)]; !ok {
				return ProbEpistemicModel{}, fmt.Errorf("%w: ObservationProbs[%q] references unknown event %q", ErrPDELInvalidModel, ag, fromKey)
			}
		}

		for ei, ev := range actionModel.Events {
			eid := strings.TrimSpace(ev.ID)
			relRow := make([]bool, numE)
			phiRow := make([]float64, numE)

			hasExplicitRel := relMap != nil && len(relMap[eid]) > 0
			hasExplicitObs := obsMap != nil && obsMap[eid] != nil

			if hasExplicitRel {
				for _, toKey := range relMap[eid] {
					fi, ok := eventIdx[strings.TrimSpace(toKey)]
					if !ok {
						return ProbEpistemicModel{}, fmt.Errorf("%w: Relations[%q][%q] references unknown target event %q", ErrPDELInvalidModel, ag, eid, toKey)
					}
					relRow[fi] = true
				}
			}

			if hasExplicitObs {
				sum := 0.0
				for toKey, p := range obsMap[eid] {
					fi, ok := eventIdx[strings.TrimSpace(toKey)]
					if !ok {
						return ProbEpistemicModel{}, fmt.Errorf("%w: ObservationProbs[%q][%q] references unknown event %q", ErrPDELInvalidModel, ag, eid, toKey)
					}
					if math.IsNaN(p) || math.IsInf(p, 0) || p < -pdelNumericEps || p > 1.0+pdelNormTol {
						return ProbEpistemicModel{}, fmt.Errorf("%w: invalid observation likelihood %.6g in Phi_{%s, %s}(%s)", ErrPDELInvalidModel, p, ag, eid, toKey)
					}
					if p < 0 {
						p = 0
					}
					phiRow[fi] += p
					sum += p
				}
				if math.Abs(sum-1.0) > pdelNormTol {
					return ProbEpistemicModel{}, fmt.Errorf("%w: ObservationProbs[%q][%q] sums to %.12f (expected 1.0)", ErrPDELInvalidModel, ag, eid, sum)
				}
				if !hasExplicitRel {
					for fi := 0; fi < numE; fi++ {
						if phiRow[fi] > pdelSupportEps {
							relRow[fi] = true
						}
					}
				}
			} else if hasExplicitRel {
				cnt := 0
				for fi := 0; fi < numE; fi++ {
					if relRow[fi] {
						cnt++
					}
				}
				unif := 1.0 / float64(cnt)
				for fi := 0; fi < numE; fi++ {
					if relRow[fi] {
						phiRow[fi] = unif
					}
				}
			} else {
				// Default: event eid is perfectly observed by agent ag
				relRow[ei] = true
				phiRow[ei] = 1.0
			}

			actionRel[ai][ei] = relRow
			obsPhi[ai][ei] = phiRow
		}
	}

	type prodState struct {
		wIdx int
		eIdx int
		id   string
	}
	grid := make([][]int, numW)
	for u := 0; u < numW; u++ {
		grid[u] = make([]int, numE)
		for ei := 0; ei < numE; ei++ {
			grid[u][ei] = -1
		}
	}

	out := NewProbEpistemicModel(cm.agents)
	var states []prodState
	for u, w := range cm.worlds {
		for ei, ev := range actionModel.Events {
			if preProbs[ei][u] <= pdelSupportEps {
				continue
			}
			pid := w + "@" + strings.TrimSpace(ev.ID)
			grid[u][ei] = len(states)
			states = append(states, prodState{wIdx: u, eIdx: ei, id: pid})
			out.Worlds = append(out.Worlds, pid)

			val := make(map[string]bool)
			for at, truth := range cm.labels[u] {
				if truth {
					val[at] = true
				}
			}
			if postSat[ei] != nil {
				for at, sv := range postSat[ei] {
					if sv[u] {
						val[at] = true
					} else {
						delete(val, at)
					}
				}
			}
			out.Valuation[pid] = val
		}
	}

	if len(states) == 0 {
		return ProbEpistemicModel{}, fmt.Errorf("%w: product update produced empty state space W'", ErrZeroProbabilityObservation)
	}

	desigW := strings.TrimSpace(m.DesignatedWorld)
	desigE := strings.TrimSpace(actionModel.DesignatedEvent)
	if desigE != "" {
		ei, okE := eventIdx[desigE]
		if !okE {
			return ProbEpistemicModel{}, fmt.Errorf("%w: designated event %q not in action model", ErrPDELInvalidModel, desigE)
		}
		if desigW != "" {
			u := cm.idxByW[desigW]
			if grid[u][ei] < 0 {
				return ProbEpistemicModel{}, fmt.Errorf(
					"%w: designated event %q has preProb == 0 at designated world %q",
					ErrZeroProbabilityObservation, desigE, desigW,
				)
			}
			out.DesignatedWorld = states[grid[u][ei]].id
		}
	}
	if out.DesignatedWorld == "" {
		out.DesignatedWorld = states[0].id
	}

	// Build product relations R'_a and exact Bayesian posteriors \mu'_{a, (w, e)}
	numS := len(states)
	weights := make([]float64, numS)

	for ai, ag := range cm.agents {
		adj := make(map[string][]string, numS)
		pMap := make(map[string]map[string]float64, numS)

		for _, st := range states {
			// 1. Epistemic relation R'_a: (w, e) R'_a (u, f) <=> w R_a u && e ~_a f
			var row []string
			for _, v := range cm.succ[ai][st.wIdx] {
				for fi := 0; fi < numE; fi++ {
					if actionRel[ai][st.eIdx][fi] && grid[v][fi] >= 0 {
						row = append(row, states[grid[v][fi]].id)
					}
				}
			}
			if len(row) > 0 {
				adj[st.id] = row
			}

			// 2. Exact Bayes' Rule (van Benthem-Gerbrandy-Kooi 2009):
			//    \mu'_{a,(w,e)}(u, f) = (\mu_{a,w}(u) * preProb(f, u) * \Phi_{a,e}(f)) / Z
			denom := 0.0
			priorRow := cm.mu[ai][st.wIdx]
			phiRow := obsPhi[ai][st.eIdx]
			for idx, cand := range states {
				num := priorRow[cand.wIdx] * preProbs[cand.eIdx][cand.wIdx] * phiRow[cand.eIdx]
				weights[idx] = num
				denom += num
			}
			if denom <= pdelSupportEps {
				return ProbEpistemicModel{}, fmt.Errorf(
					"%w: zero Bayes denominator for agent %q at product state %q",
					ErrZeroProbabilityObservation, ag, st.id,
				)
			}
			dist := make(map[string]float64)
			for idx, cand := range states {
				if weights[idx] > 0 {
					dist[cand.id] = weights[idx] / denom
				}
			}
			pMap[st.id] = dist
		}
		out.Relations[ag] = adj
		out.Probabilities[ag] = pMap
	}

	return out, nil
}

// ProbabilisticProductUpdate computes the Kooi / van Benthem-Gerbrandy-Kooi Bayesian Action-Model
// Product Update M (x) A = (W', {R'_a}, {\mu'_{a,(w,e)}}, V'):
//
//	\mu'_{a,(w,e)}(u, f) = \frac{\mu_{a,w}(u) \cdot preProb(f, u) \cdot \Phi_{a,e}(f)}{\sum_{(v,g) \in W'} \mu_{a,w}(v) \cdot preProb(g, v) \cdot \Phi_{a,e}(g)}
//
// Returns ErrZeroProbabilityObservation if W' is empty, if (DesignatedWorld, DesignatedEvent) has preProb == 0,
// or if any agent encounters a zero-denominator impossible observation.
func ProbabilisticProductUpdate(m ProbEpistemicModel, actionModel ProbActionModel) (ProbEpistemicModel, error) {
	cm, err := compilePDELModel(m)
	if err != nil {
		return ProbEpistemicModel{}, err
	}
	preProbs, eventIdx, err := computeActionPreProbs(cm, actionModel)
	if err != nil {
		return ProbEpistemicModel{}, err
	}
	return productUpdateProbCompiled(cm, m, actionModel, preProbs, eventIdx)
}

// --- 6. Theorem 1: Formal Monty Hall PDEL Paradox (Player 2/3 vs. Latecomer 1/2) ---

// MontyHallPDELReport summarizes machine-checked Bayesian & epistemic results for the Monty Hall PDEL paradox.
type MontyHallPDELReport struct {
	UpdatedWorldCount                 int     `json:"updated_world_count"`
	DesignatedProductWorld            string  `json:"designated_product_world"`
	PlayerPosteriorCar3AtW3Open2      float64 `json:"player_posterior_car3_at_w3_open2"`
	PlayerPosteriorCar1AtW3Open2      float64 `json:"player_posterior_car1_at_w3_open2"`
	PlayerPosteriorCar3AtW1Open2      float64 `json:"player_posterior_car3_at_w1_open2"`
	PlayerPosteriorCar1AtW1Open2      float64 `json:"player_posterior_car1_at_w1_open2"`
	LatecomerProductPosteriorCar3     float64 `json:"latecomer_product_posterior_car3"`
	LatecomerPublicAnnounceCar3       float64 `json:"latecomer_public_announce_car3"`
	MontyPosteriorCar3AtW3Open2       float64 `json:"monty_posterior_car3_at_w3_open2"`
	PlayerKnowsSwitchWinsTwoThirds    bool    `json:"player_knows_switch_wins_two_thirds"`
	CommonKnowledgePlayerSwitchProbOK bool    `json:"common_knowledge_player_switch_prob_ok"`
	PreUpdateDynamicActionFormulaOK   bool    `json:"pre_update_dynamic_action_formula_ok"`
	Verified                          bool    `json:"verified"`
}

// BuildMontyHallPriorModel constructs the 3-world Monty Hall prior epistemic-probabilistic model:
//   - Worlds: w1 (car_1, stay_wins), w2 (car_2), w3 (car_3; designated)
//   - "player" & "latecomer": S5 universal indistinguishability with uniform prior (1/3, 1/3, 1/3)
//   - "monty": knows the exact car world with point-mass probability 1 on the true car world.
func BuildMontyHallPriorModel() ProbEpistemicModel {
	agents := []string{"player", "latecomer", "monty"}
	m := NewProbEpistemicModel(agents)
	m.AddWorld("w1", "car_1", "stay_wins")
	m.AddWorld("w2", "car_2")
	m.AddWorld("w3", "car_3")
	m.DesignatedWorld = "w3"

	allW := []string{"w1", "w2", "w3"}
	unif := map[string]float64{"w1": 1.0 / 3.0, "w2": 1.0 / 3.0, "w3": 1.0 / 3.0}
	for _, w := range allW {
		for _, u := range allW {
			m.AddRelation("player", w, u)
			m.AddRelation("latecomer", w, u)
		}
		m.SetDistribution("player", w, unif)
		m.SetDistribution("latecomer", w, unif)

		m.AddRelation("monty", w, w)
		m.SetDistribution("monty", w, map[string]float64{w: 1.0})
	}
	return m
}

// BuildMontyHallActionModel constructs the van Benthem-Gerbrandy-Kooi Monty Hall Action Model A_Monty
// after the player initially selects Door 1:
//   - "open_2" (designated): Monty follows the host protocol (never opens Door 1 or the car door;
//     randomizes 1/2-1/2 between Door 2 and Door 3 when car_1 holds, opens Door 2 with prob 1 when car_3 holds).
//   - "open_3": symmetric host protocol opening Door 3 (preProb(w1)=1/2, preProb(w2)=1, preProb(w3)=0).
//   - "factual_not_car2" & "factual_not_car3": protocol-blind factual observations (~car_2 / ~car_3 with equal weights 1),
//     modeling the ignorant Latecomer who enters after Door 2 is open without knowing Monty's protocol!
func BuildMontyHallActionModel() ProbActionModel {
	car1 := PDELAtom("car_1")
	car2 := PDELAtom("car_2")
	car3 := PDELAtom("car_3")

	evOpen2 := ProbActionEvent{
		ID: "open_2",
		FormulaPreProbs: []WeightedPrecondition{
			{Condition: car1, Prob: 0.5},
			{Condition: car2, Prob: 0.0},
			{Condition: car3, Prob: 1.0},
		},
		Postconditions: map[string]PDELFormula{
			"door_2_open": PDELTop(),
			"switch_wins": car3,
		},
	}
	evOpen3 := ProbActionEvent{
		ID: "open_3",
		FormulaPreProbs: []WeightedPrecondition{
			{Condition: car1, Prob: 0.5},
			{Condition: car2, Prob: 1.0},
			{Condition: car3, Prob: 0.0},
		},
		Postconditions: map[string]PDELFormula{
			"door_3_open": PDELTop(),
			"switch_wins": car2,
		},
	}
	evFact2 := ProbActionEvent{
		ID: "factual_not_car2",
		FormulaPreProbs: []WeightedPrecondition{
			{Condition: car1, Prob: 1.0},
			{Condition: car2, Prob: 0.0},
			{Condition: car3, Prob: 1.0},
		},
		Postconditions: map[string]PDELFormula{
			"door_2_open": PDELTop(),
			"switch_wins": car3,
		},
	}
	evFact3 := ProbActionEvent{
		ID: "factual_not_car3",
		FormulaPreProbs: []WeightedPrecondition{
			{Condition: car1, Prob: 1.0},
			{Condition: car2, Prob: 1.0},
			{Condition: car3, Prob: 0.0},
		},
		Postconditions: map[string]PDELFormula{
			"door_3_open": PDELTop(),
			"switch_wins": car2,
		},
	}

	return ProbActionModel{
		Events:          []ProbActionEvent{evOpen2, evOpen3, evFact2, evFact3},
		DesignatedEvent: "open_2",
		Agents:          []string{"player", "latecomer", "monty"},
		Relations: map[string]map[string][]string{
			"player": {
				"open_2":           {"open_2"},
				"open_3":           {"open_3"},
				"factual_not_car2": {"factual_not_car2"},
				"factual_not_car3": {"factual_not_car3"},
			},
			"monty": {
				"open_2":           {"open_2"},
				"open_3":           {"open_3"},
				"factual_not_car2": {"factual_not_car2"},
				"factual_not_car3": {"factual_not_car3"},
			},
			"latecomer": {
				"open_2":           {"factual_not_car2"},
				"factual_not_car2": {"factual_not_car2"},
				"open_3":           {"factual_not_car3"},
				"factual_not_car3": {"factual_not_car3"},
			},
		},
		ObservationProbs: map[string]map[string]map[string]float64{
			"player": {
				"open_2":           {"open_2": 1.0},
				"open_3":           {"open_3": 1.0},
				"factual_not_car2": {"factual_not_car2": 1.0},
				"factual_not_car3": {"factual_not_car3": 1.0},
			},
			"monty": {
				"open_2":           {"open_2": 1.0},
				"open_3":           {"open_3": 1.0},
				"factual_not_car2": {"factual_not_car2": 1.0},
				"factual_not_car3": {"factual_not_car3": 1.0},
			},
			"latecomer": {
				"open_2":           {"factual_not_car2": 1.0},
				"factual_not_car2": {"factual_not_car2": 1.0},
				"open_3":           {"factual_not_car3": 1.0},
				"factual_not_car3": {"factual_not_car3": 1.0},
			},
		},
	}
}

// VerifyMontyHallPDEL machine-verifies the Monty Hall PDEL theorem:
//  1. After Monty opens Door 2, at BOTH (w3, open_2) and (w1, open_2), Player's posterior is
//     P_player(car_3) = 2/3 and P_player(car_1) = 1/3 (within 1e-12).
//  2. Meanwhile, ignorant Latecomer's posterior is 1/2 both in the unified product model and under
//     Kooi's factual public announcement [!\neg car_2]_{prob}.
//  3. Player KNOWS that switching doubles win probability: K_player(P_player(switch_wins) = 2/3),
//     and {player, monty} have Common Knowledge of P_player(switch_wins) = 2/3!
func VerifyMontyHallPDEL() (MontyHallPDELReport, error) {
	rep := MontyHallPDELReport{}
	prior := BuildMontyHallPriorModel()
	act := BuildMontyHallActionModel()

	car1 := PDELAtom("car_1")
	car2 := PDELAtom("car_2")
	car3 := PDELAtom("car_3")
	switchWins := PDELAtom("switch_wins")

	// Pre-update dynamic action modality check directly on prior model M at w3 and w1:
	postSpec := PDELAnd(
		PDELAnd(
			PDELProbEquals("player", car3, 2.0/3.0),
			PDELProbEquals("latecomer", car3, 0.5),
		),
		PDELKnows("player", PDELProbEquals("player", switchWins, 2.0/3.0)),
	)
	dynFormula := PDELAfterAction(act, "open_2", postSpec)
	dynAtW3, err := EvalPDELAt(prior, "w3", dynFormula)
	if err != nil {
		return rep, err
	}
	dynAtW1, err := EvalPDELAt(prior, "w1", dynFormula)
	if err != nil {
		return rep, err
	}
	rep.PreUpdateDynamicActionFormulaOK = dynAtW3 && dynAtW1

	updated, err := ProbabilisticProductUpdate(prior, act)
	if err != nil {
		return rep, err
	}
	rep.UpdatedWorldCount = len(updated.Worlds)
	rep.DesignatedProductWorld = updated.DesignatedWorld

	p3AtW3, err := EvalPDELProbAt(updated, "player", "w3@open_2", car3)
	if err != nil {
		return rep, err
	}
	p1AtW3, err := EvalPDELProbAt(updated, "player", "w3@open_2", car1)
	if err != nil {
		return rep, err
	}
	p3AtW1, err := EvalPDELProbAt(updated, "player", "w1@open_2", car3)
	if err != nil {
		return rep, err
	}
	p1AtW1, err := EvalPDELProbAt(updated, "player", "w1@open_2", car1)
	if err != nil {
		return rep, err
	}
	lateProd, err := EvalPDELProbAt(updated, "latecomer", "w3@open_2", car3)
	if err != nil {
		return rep, err
	}
	montyPost, err := EvalPDELProbAt(updated, "monty", "w3@open_2", car3)
	if err != nil {
		return rep, err
	}

	// Also verify Kooi's factual ProbabilisticPublicAnnouncement(!~car_2) for a purely factual observer:
	// (Note: Monty knows w2 != w3; to restrict the 2-agent {player, latecomer} projection cleanly,
	//  verify on the {player, latecomer} submodel where both have full support on ~car_2!)
	pubModel := NewProbEpistemicModel([]string{"latecomer"})
	pubModel.AddWorld("w1", "car_1")
	pubModel.AddWorld("w2", "car_2")
	pubModel.AddWorld("w3", "car_3")
	pubModel.DesignatedWorld = "w3"
	unif := map[string]float64{"w1": 1.0 / 3.0, "w2": 1.0 / 3.0, "w3": 1.0 / 3.0}
	for _, w := range pubModel.Worlds {
		for _, u := range pubModel.Worlds {
			pubModel.AddRelation("latecomer", w, u)
		}
		pubModel.SetDistribution("latecomer", w, unif)
	}
	pubRestricted, err := ProbabilisticPublicAnnouncement(pubModel, PDELNot(car2))
	if err != nil {
		return rep, err
	}
	latePub, err := EvalPDELProbAt(pubRestricted, "latecomer", "w3", car3)
	if err != nil {
		return rep, err
	}

	knowsSwitchFormula := PDELKnows("player", PDELProbEquals("player", switchWins, 2.0/3.0))
	knowsAtW3, err := EvalPDELAt(updated, "w3@open_2", knowsSwitchFormula)
	if err != nil {
		return rep, err
	}
	knowsAtW1, err := EvalPDELAt(updated, "w1@open_2", knowsSwitchFormula)
	if err != nil {
		return rep, err
	}
	knowsAtW2Open3, err := EvalPDELAt(updated, "w2@open_3", knowsSwitchFormula)
	if err != nil {
		return rep, err
	}
	ckFormula := PDELCommonKnowledge([]string{"player", "monty"}, PDELProbEquals("player", switchWins, 2.0/3.0))
	ckOK, err := EvalPDELAt(updated, "w3@open_2", ckFormula)
	if err != nil {
		return rep, err
	}

	rep.PlayerPosteriorCar3AtW3Open2 = p3AtW3
	rep.PlayerPosteriorCar1AtW3Open2 = p1AtW3
	rep.PlayerPosteriorCar3AtW1Open2 = p3AtW1
	rep.PlayerPosteriorCar1AtW1Open2 = p1AtW1
	rep.LatecomerProductPosteriorCar3 = lateProd
	rep.LatecomerPublicAnnounceCar3 = latePub
	rep.MontyPosteriorCar3AtW3Open2 = montyPost
	rep.PlayerKnowsSwitchWinsTwoThirds = knowsAtW3 && knowsAtW1 && knowsAtW2Open3
	rep.CommonKnowledgePlayerSwitchProbOK = ckOK

	rep.Verified = math.Abs(p3AtW3-2.0/3.0) <= pdelNumericEps &&
		math.Abs(p1AtW3-1.0/3.0) <= pdelNumericEps &&
		math.Abs(p3AtW1-2.0/3.0) <= pdelNumericEps &&
		math.Abs(p1AtW1-1.0/3.0) <= pdelNumericEps &&
		math.Abs(lateProd-0.5) <= pdelNumericEps &&
		math.Abs(latePub-0.5) <= pdelNumericEps &&
		math.Abs(montyPost-1.0) <= pdelNumericEps &&
		rep.PlayerKnowsSwitchWinsTwoThirds &&
		rep.CommonKnowledgePlayerSwitchProbOK &&
		rep.PreUpdateDynamicActionFormulaOK

	return rep, nil
}

// --- 7. Theorem 2: Glosten-Milgrom (1985) Noisy Informed-Order-Flow Market Microstructure ---

// GlostenMilgromQuotePoint captures dealer posterior beliefs, competitive bid/ask quotes, spread,
// and martingale conservation for a single insider fraction alpha in (0, 1).
type GlostenMilgromQuotePoint struct {
	PriorHigh            float64 `json:"prior_high"`
	AlphaInsider         float64 `json:"alpha_insider"`
	ProbBuyOrder         float64 `json:"prob_buy_order"`
	ProbSellOrder        float64 `json:"prob_sell_order"`
	PosteriorHighGivenBuy  float64 `json:"posterior_high_given_buy"`
	PosteriorHighGivenSell float64 `json:"posterior_high_given_sell"`
	AskQuote             float64 `json:"ask_quote"`
	BidQuote             float64 `json:"bid_quote"`
	BidAskSpread         float64 `json:"bid_ask_spread"`
	ExpectedPosterior    float64 `json:"expected_posterior"`
	MartingaleError      float64 `json:"martingale_error"`
	DealerKnowsAskBelief bool    `json:"dealer_knows_ask_belief"`
}

// GlostenMilgromPDELReport summarizes verification of the Glosten-Milgrom (1985) adverse-selection model.
type GlostenMilgromPDELReport struct {
	QuoteCurve                    []GlostenMilgromQuotePoint `json:"quote_curve"`
	MonotoneSpreadWideningOK      bool                       `json:"monotone_spread_widening_ok"`
	MartingaleConservationOK      bool                       `json:"martingale_conservation_ok"`
	AsymmetricPriorMartingaleOK   bool                       `json:"asymmetric_prior_martingale_ok"`
	BalancedBuySellRoundTripPrior float64                    `json:"balanced_buy_sell_round_trip_prior"`
	SequentialOrderFlowOK         bool                       `json:"sequential_order_flow_ok"`
	Verified                      bool                       `json:"verified"`
}

// BuildGlostenMilgromOrderFlowAction constructs the 4-event Glosten-Milgrom (1985) order-flow action model:
//   - "insider_buy":  occurs with prob alpha when v_high holds, 0 when v_low holds
//   - "insider_sell": occurs with prob 0 when v_high holds, alpha when v_low holds
//   - "noise_buy":    liquidity trader buys with prob (1 - alpha)/2 regardless of fundamental value
//   - "noise_sell":   liquidity trader sells with prob (1 - alpha)/2 regardless of fundamental value
//
// The market-maker ("dealer") observes anonymous order direction only:
// {"insider_buy", "noise_buy"} vs. {"insider_sell", "noise_sell"}.
func BuildGlostenMilgromOrderFlowAction(alpha float64, designatedEvent string) ProbActionModel {
	vHigh := PDELAtom("v_high")
	vLow := PDELAtom("v_low")
	noiseHalf := 0.5 * (1.0 - alpha)

	events := []ProbActionEvent{
		{
			ID: "insider_buy",
			FormulaPreProbs: []WeightedPrecondition{
				{Condition: vHigh, Prob: alpha},
				{Condition: vLow, Prob: 0.0},
			},
			Postconditions: map[string]PDELFormula{
				"buy_order":    PDELTop(),
				"sell_order":   PDELBot(),
				"insider_flow": PDELTop(),
			},
		},
		{
			ID: "insider_sell",
			FormulaPreProbs: []WeightedPrecondition{
				{Condition: vHigh, Prob: 0.0},
				{Condition: vLow, Prob: alpha},
			},
			Postconditions: map[string]PDELFormula{
				"buy_order":    PDELBot(),
				"sell_order":   PDELTop(),
				"insider_flow": PDELTop(),
			},
		},
		{
			ID: "noise_buy",
			FormulaPreProbs: []WeightedPrecondition{
				{Condition: vHigh, Prob: noiseHalf},
				{Condition: vLow, Prob: noiseHalf},
			},
			Postconditions: map[string]PDELFormula{
				"buy_order":    PDELTop(),
				"sell_order":   PDELBot(),
				"insider_flow": PDELBot(),
			},
		},
		{
			ID: "noise_sell",
			FormulaPreProbs: []WeightedPrecondition{
				{Condition: vHigh, Prob: noiseHalf},
				{Condition: vLow, Prob: noiseHalf},
			},
			Postconditions: map[string]PDELFormula{
				"buy_order":    PDELBot(),
				"sell_order":   PDELTop(),
				"insider_flow": PDELBot(),
			},
		},
	}

	buyClass := []string{"insider_buy", "noise_buy"}
	sellClass := []string{"insider_sell", "noise_sell"}
	dealerRels := map[string][]string{
		"insider_buy":  buyClass,
		"noise_buy":    buyClass,
		"insider_sell": sellClass,
		"noise_sell":   sellClass,
	}
	insiderRels := map[string][]string{
		"insider_buy":  {"insider_buy"},
		"noise_buy":    {"noise_buy"},
		"insider_sell": {"insider_sell"},
		"noise_sell":   {"noise_sell"},
	}

	return ProbActionModel{
		Events:          events,
		DesignatedEvent: designatedEvent,
		Agents:          []string{"dealer", "insider"},
		Relations: map[string]map[string][]string{
			"dealer":  dealerRels,
			"insider": insiderRels,
		},
	}
}

// BuildGlostenMilgromPriorModel constructs the 2-world fundamental asset value model (w_high, w_low)
// with dealer prior P_dealer(v_high) = priorHigh in (0, 1) and informed insider knowing the true state.
func BuildGlostenMilgromPriorModel(priorHigh float64) ProbEpistemicModel {
	m := NewProbEpistemicModel([]string{"dealer", "insider"})
	m.AddWorld("w_high", "v_high")
	m.AddWorld("w_low", "v_low")
	m.DesignatedWorld = "w_high"

	dealerDist := map[string]float64{"w_high": priorHigh, "w_low": 1.0 - priorHigh}
	for _, w := range m.Worlds {
		for _, u := range m.Worlds {
			m.AddRelation("dealer", w, u)
		}
		m.SetDistribution("dealer", w, dealerDist)
		m.AddRelation("insider", w, w)
		m.SetDistribution("insider", w, map[string]float64{w: 1.0})
	}
	return m
}

// RunGlostenMilgromOrderFlowUpdate executes the Glosten-Milgrom PDEL product update for given
// priorHigh in (0, 1), insider fraction alpha in (0, 1), and fundamental values vLow < vHigh.
func RunGlostenMilgromOrderFlowUpdate(priorHigh, alpha, vLow, vHigh float64) (GlostenMilgromQuotePoint, error) {
	if priorHigh <= 0 || priorHigh >= 1 || alpha <= 0 || alpha >= 1 || vHigh <= vLow {
		return GlostenMilgromQuotePoint{}, fmt.Errorf(
			"%w: require priorHigh in (0,1), alpha in (0,1), and vLow < vHigh",
			ErrPDELInvalidModel,
		)
	}
	priorModel := BuildGlostenMilgromPriorModel(priorHigh)
	act := BuildGlostenMilgromOrderFlowAction(alpha, "insider_buy")
	updated, err := ProbabilisticProductUpdate(priorModel, act)
	if err != nil {
		return GlostenMilgromQuotePoint{}, err
	}

	vHighAtom := PDELAtom("v_high")
	// Posterior after BuyOrder (identical at w_high@insider_buy, w_high@noise_buy, w_low@noise_buy)
	muBuy, err := EvalPDELProbAt(updated, "dealer", "w_high@insider_buy", vHighAtom)
	if err != nil {
		return GlostenMilgromQuotePoint{}, err
	}
	// Posterior after SellOrder (identical at w_low@insider_sell, w_high@noise_sell, w_low@noise_sell)
	muSell, err := EvalPDELProbAt(updated, "dealer", "w_high@noise_sell", vHighAtom)
	if err != nil {
		return GlostenMilgromQuotePoint{}, err
	}

	// Unconditional ex-ante order arrival probabilities under priorHigh and protocol preProb:
	pBuy := priorHigh*(alpha+0.5*(1.0-alpha)) + (1.0-priorHigh)*(0.5*(1.0-alpha))
	pSell := priorHigh*(0.5*(1.0-alpha)) + (1.0-priorHigh)*(alpha+0.5*(1.0-alpha))

	ask := vLow + muBuy*(vHigh-vLow)
	bid := vLow + muSell*(vHigh-vLow)
	spread := ask - bid
	expPost := pBuy*muBuy + pSell*muSell
	martErr := math.Abs(expPost - priorHigh)

	knowsAsk, err := EvalPDELAt(
		updated,
		"w_high@insider_buy",
		PDELKnows("dealer", PDELProbEquals("dealer", vHighAtom, muBuy)),
	)
	if err != nil {
		return GlostenMilgromQuotePoint{}, err
	}

	return GlostenMilgromQuotePoint{
		PriorHigh:              priorHigh,
		AlphaInsider:           alpha,
		ProbBuyOrder:           pBuy,
		ProbSellOrder:          pSell,
		PosteriorHighGivenBuy:  muBuy,
		PosteriorHighGivenSell: muSell,
		AskQuote:               ask,
		BidQuote:               bid,
		BidAskSpread:           spread,
		ExpectedPosterior:      expPost,
		MartingaleError:        martErr,
		DealerKnowsAskBelief:   knowsAsk,
	}, nil
}

// VerifyGlostenMilgromPDEL machine-checks the Glosten-Milgrom (1985) PDEL microstructure theorem:
//  1. Exact Bayesian posteriors P_dealer(V=V_high | BuyOrder) and P_dealer(V=V_high | SellOrder) across alpha in (0,1).
//  2. Strict monotone bid-ask spread widening with insider fraction alpha in (0, 1).
//  3. Bayesian martingale conservation E[\mu_{post}] = \mu_{prior} on both symmetric (0.5) and asymmetric (0.35) priors.
//  4. Multi-step sequential order-flow product update (BuyOrder followed by SellOrder) cancelling back to prior!
func VerifyGlostenMilgromPDEL() (GlostenMilgromPDELReport, error) {
	rep := GlostenMilgromPDELReport{}
	alphas := []float64{0.10, 0.25, 0.50, 0.75, 0.90}
	vLow, vHigh := 100.0, 200.0
	priorSym := 0.50

	curve := make([]GlostenMilgromQuotePoint, 0, len(alphas))
	closedFormOK := true
	martingaleOK := true

	for _, alpha := range alphas {
		pt, err := RunGlostenMilgromOrderFlowUpdate(priorSym, alpha, vLow, vHigh)
		if err != nil {
			return rep, err
		}
		wantBuy := 0.5 * (1.0 + alpha)
		wantSell := 0.5 * (1.0 - alpha)
		wantSpread := alpha * (vHigh - vLow)
		if math.Abs(pt.PosteriorHighGivenBuy-wantBuy) > pdelNumericEps ||
			math.Abs(pt.PosteriorHighGivenSell-wantSell) > pdelNumericEps ||
			math.Abs(pt.BidAskSpread-wantSpread) > 1e-10 ||
			!pt.DealerKnowsAskBelief {
			closedFormOK = false
		}
		if pt.MartingaleError > pdelNumericEps {
			martingaleOK = false
		}
		curve = append(curve, pt)
	}
	rep.QuoteCurve = curve

	monotoneOK := len(curve) == len(alphas)
	for i := 1; i < len(curve); i++ {
		if !(curve[i].BidAskSpread > curve[i-1].BidAskSpread+1e-9 &&
			curve[i].AskQuote > curve[i-1].AskQuote+1e-9 &&
			curve[i].BidQuote < curve[i-1].BidQuote-1e-9) {
			monotoneOK = false
			break
		}
	}
	rep.MonotoneSpreadWideningOK = monotoneOK && closedFormOK

	// Verify Bayesian martingale conservation under asymmetric prior \pi_0 = 0.35 across all alphas:
	asymOK := true
	for _, alpha := range alphas {
		ptAsym, err := RunGlostenMilgromOrderFlowUpdate(0.35, alpha, vLow, vHigh)
		if err != nil {
			return rep, err
		}
		wantBuyAsym := (0.35 * (1.0 + alpha)) / (0.35*(1.0+alpha) + 0.65*(1.0-alpha))
		if math.Abs(ptAsym.PosteriorHighGivenBuy-wantBuyAsym) > pdelNumericEps ||
			ptAsym.MartingaleError > pdelNumericEps {
			asymOK = false
			break
		}
	}
	rep.MartingaleConservationOK = martingaleOK
	rep.AsymmetricPriorMartingaleOK = asymOK

	// Verify 2-step sequential order flow (BuyOrder then noise_sell) via iterated ProbabilisticProductUpdate:
	m0 := BuildGlostenMilgromPriorModel(0.50)
	step1, err := ProbabilisticProductUpdate(m0, BuildGlostenMilgromOrderFlowAction(0.40, "insider_buy"))
	if err != nil {
		return rep, err
	}
	step2, err := ProbabilisticProductUpdate(step1, BuildGlostenMilgromOrderFlowAction(0.40, "noise_sell"))
	if err != nil {
		return rep, err
	}
	roundTripPost, err := EvalPDELProbAt(step2, "dealer", step2.DesignatedWorld, PDELAtom("v_high"))
	if err != nil {
		return rep, err
	}
	rep.BalancedBuySellRoundTripPrior = roundTripPost
	rep.SequentialOrderFlowOK = math.Abs(roundTripPost-0.50) <= pdelNumericEps

	rep.Verified = rep.MonotoneSpreadWideningOK &&
		rep.MartingaleConservationOK &&
		rep.AsymmetricPriorMartingaleOK &&
		rep.SequentialOrderFlowOK

	return rep, nil
}

// --- 8. Complete v0.5.0 Probabilistic DEL Verification Suite ---

// ProbabilisticDELSuiteReport aggregates machine-checked results across Monty Hall PDEL,
// Glosten-Milgrom Market Microstructure, Linear/Conditional Probability Formulas, and Zero-Denominator Guards.
type ProbabilisticDELSuiteReport struct {
	MontyHall                       MontyHallPDELReport      `json:"monty_hall"`
	GlostenMilgrom                  GlostenMilgromPDELReport `json:"glosten_milgrom"`
	CondProbZeroDenomSugarVerified  bool                     `json:"cond_prob_zero_denom_sugar_verified"`
	PublicAnnounceBayesVerified     bool                     `json:"public_announce_bayes_verified"`
	ImpossibleObservationRejected   bool                     `json:"impossible_observation_rejected"`
	AllChecksPassed                 bool                     `json:"all_checks_passed"`
}

// VerifyProbabilisticDELSuite runs and verifies the complete v0.5.0 Kooi-van Benthem Probabilistic DEL suite.
func VerifyProbabilisticDELSuite() (ProbabilisticDELSuiteReport, error) {
	rep := ProbabilisticDELSuiteReport{}

	mh, err := VerifyMontyHallPDEL()
	if err != nil {
		return rep, err
	}
	rep.MontyHall = mh

	gm, err := VerifyGlostenMilgromPDEL()
	if err != nil {
		return rep, err
	}
	rep.GlostenMilgrom = gm

	// Verify conditional probability polynomial sugar P_a(phi | psi) >= b on BOTH positive and zero P_a(psi)!
	prior := BuildMontyHallPriorModel()
	car1 := PDELAtom("car_1")
	car2 := PDELAtom("car_2")
	car3 := PDELAtom("car_3")
	notCar2 := PDELNot(car2)

	// Conditional on ~car_2 (factual prior conditioning), P_player(car_3 | ~car_2) == 0.5:
	condHalfOK, err := EvalPDELAt(prior, "w3", PDELCondProbEquals("player", car3, notCar2, 0.5))
	if err != nil {
		return rep, err
	}
	// Linear combination P_player(car_1) + P_player(car_3) - 2*P_player(car_2) == 0:
	linZero := PDELAnd(
		PDELLinearProb("player", []ProbTerm{
			{Coeff: 1.0, Formula: car1},
			{Coeff: 1.0, Formula: car3},
			{Coeff: -2.0, Formula: car2},
		}, 0.0),
		PDELLinearProb("player", []ProbTerm{
			{Coeff: -1.0, Formula: car1},
			{Coeff: -1.0, Formula: car3},
			{Coeff: 2.0, Formula: car2},
		}, 0.0),
	)
	linZeroOK, err := EvalPDELAt(prior, "w3", linZero)
	if err != nil {
		return rep, err
	}
	// Zero-probability condition psi = Bot: P_player(car_3 | Bot) >= 0.75 holds vacuously without division-by-zero!
	zeroCondFormulaOK, err := EvalPDELAt(prior, "w3", PDELCondProbAtLeast("player", car3, PDELBot(), 0.75))
	if err != nil {
		return rep, err
	}
	rep.CondProbZeroDenomSugarVerified = condHalfOK && linZeroOK && zeroCondFormulaOK

	// Verify dynamic public announcement modality [!\neg car_2]_{prob} (P_latecomer(car_3) == 1/2) on {player, latecomer}
	twoAg := NewProbEpistemicModel([]string{"player", "latecomer"})
	twoAg.AddWorld("w1", "car_1")
	twoAg.AddWorld("w2", "car_2")
	twoAg.AddWorld("w3", "car_3")
	twoAg.DesignatedWorld = "w3"
	unif := map[string]float64{"w1": 1.0 / 3.0, "w2": 1.0 / 3.0, "w3": 1.0 / 3.0}
	for _, w := range twoAg.Worlds {
		for _, u := range twoAg.Worlds {
			twoAg.AddRelation("player", w, u)
			twoAg.AddRelation("latecomer", w, u)
		}
		twoAg.SetDistribution("player", w, unif)
		twoAg.SetDistribution("latecomer", w, unif)
	}
	pubModFormula := PDELAnd(
		PDELAfterPublicAnnouncement(notCar2, PDELProbEquals("player", car3, 0.5)),
		// Truthful-precondition guard: at w3, car_2 is false, so [!car_2]_{prob} Bot holds vacuously, while <!car_2>_{prob} Top is false!
		PDELAnd(
			PDELAfterPublicAnnouncement(car2, PDELBot()),
			PDELNot(PDELCanPublicAnnounce(car2, PDELTop())),
		),
	)
	pubOK, err := EvalPDELAt(twoAg, "w3", pubModFormula)
	if err != nil {
		return rep, err
	}
	rep.PublicAnnounceBayesVerified = pubOK

	// Verify fail-closed ErrZeroProbabilityObservation across:
	//  (a) false announcement at DesignatedWorld,
	//  (b) zero-denominator public announcement for a dogmatic prior,
	//  (c) zero-denominator Bayes observation likelihood in ProbabilisticProductUpdate, and
	//  (d) numerical EvalPDELCondProbAt with zero-probability condition.
	_, errImpDesig := ProbabilisticPublicAnnouncement(prior, car2)

	dogmatic := NewProbEpistemicModel([]string{"skeptic"})
	dogmatic.AddWorld("w2", "car_2")
	dogmatic.AddWorld("w3", "car_3")
	dogmatic.DesignatedWorld = "w2"
	dogmatic.AddRelation("skeptic", "w2", "w3")
	dogmatic.AddRelation("skeptic", "w3", "w3")
	dogmatic.SetDistribution("skeptic", "w2", map[string]float64{"w3": 1.0})
	dogmatic.SetDistribution("skeptic", "w3", map[string]float64{"w3": 1.0})
	_, errImpDenomPub := ProbabilisticPublicAnnouncement(dogmatic, car2)

	impAct := ProbActionModel{
		Events: []ProbActionEvent{
			{ID: "actual_e", WorldPreProbs: map[string]float64{"w1": 1.0, "w2": 1.0, "w3": 1.0}},
			{ID: "impossible_f", WorldPreProbs: map[string]float64{"w1": 0.0, "w2": 0.0, "w3": 0.0}},
		},
		DesignatedEvent: "actual_e",
		Agents:          []string{"player", "latecomer", "monty"},
		ObservationProbs: map[string]map[string]map[string]float64{
			"player": {
				"actual_e":     {"impossible_f": 1.0},
				"impossible_f": {"impossible_f": 1.0},
			},
		},
	}
	_, errImpBayesProd := ProbabilisticProductUpdate(prior, impAct)
	_, errImpCond := EvalPDELCondProbAt(prior, "player", "w3", car3, PDELBot())

	rep.ImpossibleObservationRejected = errors.Is(errImpDesig, ErrZeroProbabilityObservation) &&
		errors.Is(errImpDenomPub, ErrZeroProbabilityObservation) &&
		errors.Is(errImpBayesProd, ErrZeroProbabilityObservation) &&
		errors.Is(errImpCond, ErrZeroProbabilityObservation)

	rep.AllChecksPassed = rep.MontyHall.Verified &&
		rep.GlostenMilgrom.Verified &&
		rep.CondProbZeroDenomSugarVerified &&
		rep.PublicAnnounceBayesVerified &&
		rep.ImpossibleObservationRejected

	return rep, nil
}
