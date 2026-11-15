package kripke

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

var (
	// ErrDELInvalidModel indicates an invalid MultiAgentKripkeModel or EpistemicActionModel.
	ErrDELInvalidModel = errors.New("kripke/del: invalid epistemic model or action model")
	// ErrDELInvalidFormula indicates a malformed EpistemicFormula in DEL evaluation.
	ErrDELInvalidFormula = errors.New("kripke/del: invalid dynamic epistemic formula")
	// ErrDELUnknownWorld indicates that a queried world ID does not exist in the model.
	ErrDELUnknownWorld = errors.New("kripke/del: world not found in epistemic model")
)

// DELFormula aliases EpistemicFormula so all PAL, S5, and BMS action-model APIs compose seamlessly.
type DELFormula = EpistemicFormula

// --- 1. Multi-Agent Epistemic + Common Knowledge + Plaza PAL Formula Constructors ---

// DELTop constructs propositional verum (T).
func DELTop() EpistemicFormula { return EpistemicFormula{Op: "true"} }

// DELBot constructs propositional falsum (bot).
func DELBot() EpistemicFormula { return EpistemicFormula{Op: "false"} }

// Atom constructs an atomic proposition p.
func Atom(atom string) EpistemicFormula {
	return EpistemicFormula{Op: "atom", Atom: strings.TrimSpace(atom)}
}

// Not constructs propositional negation ~phi.
func Not(phi EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "not", Left: &phi}
}

// And constructs propositional conjunction (l /\ r).
func And(l, r EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "and", Left: &l, Right: &r}
}

// Or constructs propositional disjunction (l \/ r).
func Or(l, r EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "or", Left: &l, Right: &r}
}

// Implies constructs material implication (l -> r).
func Implies(l, r EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "implies", Left: &l, Right: &r}
}

// Knows constructs individual epistemic knowledge K_agent(phi).
func Knows(agent string, phi EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "K", Agent: strings.TrimSpace(agent), Left: &phi}
}

// Possible constructs epistemic possibility \hat{K}_agent(phi) (dual of Knows).
func Possible(agent string, phi EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "M", Agent: strings.TrimSpace(agent), Left: &phi}
}

// EveryoneKnows constructs mutual knowledge E_group(phi) := /\_{a in group} K_a(phi).
func EveryoneKnows(group []string, phi EpistemicFormula) EpistemicFormula {
	cp := append([]string(nil), group...)
	return EpistemicFormula{Op: "E", Group: cp, Left: &phi}
}

// CommonKnowledge constructs group common knowledge C_group(phi) evaluated via exact
// breadth-first transitive-closure reachability over U_{a in group} R_a.
func CommonKnowledge(group []string, phi EpistemicFormula) EpistemicFormula {
	cp := append([]string(nil), group...)
	return EpistemicFormula{Op: "C", Group: cp, Left: &phi}
}

// AfterPublicAnnouncement constructs Plaza's box public announcement [psi!]phi:
// holds at (M, w) iff (M, w |= psi  ==>  M|psi, w |= phi).
func AfterPublicAnnouncement(psi, phi EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "ANNOUNCE", Left: &psi, Right: &phi}
}

// CanAnnounce constructs Plaza's diamond public announcement <psi!>phi:
// holds at (M, w) iff (M, w |= psi  &&  M|psi, w |= phi).
func CanAnnounce(psi, phi EpistemicFormula) EpistemicFormula {
	return EpistemicFormula{Op: "CAN_ANNOUNCE", Left: &psi, Right: &phi}
}

// --- 2. Explicit Multi-Agent Kripke Model M = (W, {R_a}_{a in Ag}, V) ---

// MultiAgentKripkeModel represents a multi-agent epistemic Kripke structure (W, {R_a}_{a in Ag}, V).
type MultiAgentKripkeModel struct {
	Worlds          []string                       `json:"worlds"`
	DesignatedWorld string                         `json:"designated_world,omitempty"`
	Agents          []string                       `json:"agents"`
	Relations       map[string]map[string][]string `json:"relations"` // agent -> fromWorld -> []toWorld
	Valuation       map[string]map[string]bool     `json:"valuation"` // world -> atom -> bool
}

// NewMultiAgentKripkeModel creates an empty multi-agent Kripke model for the given agents.
func NewMultiAgentKripkeModel(agents []string) MultiAgentKripkeModel {
	seen := make(map[string]bool, len(agents))
	cleanAgents := make([]string, 0, len(agents))
	rels := make(map[string]map[string][]string, len(agents))
	for _, a := range agents {
		a = strings.TrimSpace(a)
		if a != "" && !seen[a] {
			seen[a] = true
			cleanAgents = append(cleanAgents, a)
			rels[a] = make(map[string][]string)
		}
	}
	return MultiAgentKripkeModel{
		Agents:    cleanAgents,
		Relations: rels,
		Valuation: make(map[string]map[string]bool),
	}
}

// AddWorld adds world id with true atomic propositions atoms (first added world becomes DesignatedWorld if unset).
func (m *MultiAgentKripkeModel) AddWorld(id string, atoms ...string) {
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

// AddRelation adds directed accessibility pair (from, to) in R_agent.
func (m *MultiAgentKripkeModel) AddRelation(agent, from, to string) {
	agent = strings.TrimSpace(agent)
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	if agent == "" || from == "" || to == "" {
		return
	}
	if m.Relations == nil {
		m.Relations = make(map[string]map[string][]string)
	}
	if m.Relations[agent] == nil {
		m.Relations[agent] = make(map[string][]string)
		hasAg := false
		for _, a := range m.Agents {
			if a == agent {
				hasAg = true
				break
			}
		}
		if !hasAg {
			m.Agents = append(m.Agents, agent)
		}
	}
	for _, existing := range m.Relations[agent][from] {
		if existing == to {
			return
		}
	}
	m.Relations[agent][from] = append(m.Relations[agent][from], to)
}

// CloseS5 closes every agent's relation in m under reflexivity, symmetry, and transitivity.
func (m *MultiAgentKripkeModel) CloseS5() {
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

type compiledDELModel struct {
	worlds   []string
	idxByW   map[string]int
	agents   []string
	idxByAg  map[string]int
	succ     [][][]int // [agentIdx][worldIdx] -> []worldIdx
	labels   []map[string]bool
	allAtoms []string
}

func compileDELModel(m MultiAgentKripkeModel) (*compiledDELModel, error) {
	n := len(m.Worlds)
	idxByW := make(map[string]int, n)
	worlds := make([]string, n)
	labels := make([]map[string]bool, n)
	atomSet := make(map[string]bool)

	for i, rawW := range m.Worlds {
		w := strings.TrimSpace(rawW)
		if w == "" {
			return nil, fmt.Errorf("%w: empty world ID at index %d", ErrDELInvalidModel, i)
		}
		if _, dup := idxByW[w]; dup {
			return nil, fmt.Errorf("%w: duplicate world ID %q", ErrDELInvalidModel, w)
		}
		idxByW[w] = i
		worlds[i] = w
		vmap := make(map[string]bool)
		if src := m.Valuation[w]; src != nil {
			for at, truth := range src {
				if truth {
					atClean := strings.TrimSpace(at)
					if atClean != "" {
						vmap[atClean] = true
						atomSet[atClean] = true
					}
				}
			}
		}
		labels[i] = vmap
	}

	idxByAg := make(map[string]int, len(m.Agents))
	var agents []string
	addAg := func(raw string) {
		a := strings.TrimSpace(raw)
		if a == "" {
			return
		}
		if _, exists := idxByAg[a]; !exists {
			idxByAg[a] = len(agents)
			agents = append(agents, a)
		}
	}
	for _, a := range m.Agents {
		addAg(a)
	}
	if len(m.Relations) > 0 {
		extra := make([]string, 0, len(m.Relations))
		for a := range m.Relations {
			extra = append(extra, a)
		}
		sort.Strings(extra)
		for _, a := range extra {
			addAg(a)
		}
	}

	numAg := len(agents)
	succ := make([][][]int, numAg)
	for ai, ag := range agents {
		succ[ai] = make([][]int, n)
		agMap := m.Relations[ag]
		if agMap == nil {
			continue
		}
		for u, w := range worlds {
			tos := agMap[w]
			if len(tos) == 0 {
				continue
			}
			seen := make(map[int]bool, len(tos))
			row := make([]int, 0, len(tos))
			for _, to := range tos {
				v, ok := idxByW[strings.TrimSpace(to)]
				if !ok {
					return nil, fmt.Errorf("%w: relation for agent %q from %q references unknown world %q", ErrDELInvalidModel, ag, w, to)
				}
				if !seen[v] {
					seen[v] = true
					row = append(row, v)
				}
			}
			succ[ai][u] = row
		}
	}

	allAtoms := make([]string, 0, len(atomSet))
	for at := range atomSet {
		allAtoms = append(allAtoms, at)
	}
	sort.Strings(allAtoms)

	return &compiledDELModel{
		worlds:   worlds,
		idxByW:   idxByW,
		agents:   agents,
		idxByAg:  idxByAg,
		succ:     succ,
		labels:   labels,
		allAtoms: allAtoms,
	}, nil
}

func (cm *compiledDELModel) resolveGroup(grp []string) ([]int, error) {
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
			return nil, fmt.Errorf("%w: unknown agent %q in group modality", ErrDELInvalidFormula, g)
		}
		if !seen[ai] {
			seen[ai] = true
			out = append(out, ai)
		}
	}
	return out, nil
}

func (cm *compiledDELModel) evalMask(f EpistemicFormula, active []bool) ([]bool, error) {
	n := len(cm.worlds)
	out := make([]bool, n)
	if n == 0 {
		return out, nil
	}

	switch strings.ToUpper(strings.TrimSpace(f.Op)) {
	case "TRUE", "TOP":
		for u := 0; u < n; u++ {
			out[u] = active[u]
		}
		return out, nil

	case "FALSE", "BOT":
		return out, nil

	case "ATOM":
		at := strings.TrimSpace(f.Atom)
		if at == "" {
			return nil, fmt.Errorf("%w: empty atom name", ErrDELInvalidFormula)
		}
		for u := 0; u < n; u++ {
			out[u] = active[u] && cm.labels[u][at]
		}
		return out, nil

	case "NOT":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: NOT requires subformula", ErrDELInvalidFormula)
		}
		l, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = active[u] && !l[u]
		}
		return out, nil

	case "AND":
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: AND requires Left and Right", ErrDELInvalidFormula)
		}
		l, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		r, err := cm.evalMask(*f.Right, active)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = active[u] && l[u] && r[u]
		}
		return out, nil

	case "OR":
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: OR requires Left and Right", ErrDELInvalidFormula)
		}
		l, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		r, err := cm.evalMask(*f.Right, active)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = active[u] && (l[u] || r[u])
		}
		return out, nil

	case "IMPLIES":
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: IMPLIES requires Left and Right", ErrDELInvalidFormula)
		}
		l, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		r, err := cm.evalMask(*f.Right, active)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = active[u] && (!l[u] || r[u])
		}
		return out, nil

	case "IFF":
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: IFF requires Left and Right", ErrDELInvalidFormula)
		}
		l, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		r, err := cm.evalMask(*f.Right, active)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = active[u] && (l[u] == r[u])
		}
		return out, nil

	case "K":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: K requires subformula", ErrDELInvalidFormula)
		}
		ai, ok := cm.idxByAg[strings.TrimSpace(f.Agent)]
		if !ok {
			return nil, fmt.Errorf("%w: unknown agent %q in K", ErrDELInvalidFormula, f.Agent)
		}
		phi, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			if !active[u] {
				continue
			}
			knows := true
			for _, v := range cm.succ[ai][u] {
				if active[v] && !phi[v] {
					knows = false
					break
				}
			}
			out[u] = knows
		}
		return out, nil

	case "M", "POSSIBLE":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: Possible requires subformula", ErrDELInvalidFormula)
		}
		ai, ok := cm.idxByAg[strings.TrimSpace(f.Agent)]
		if !ok {
			return nil, fmt.Errorf("%w: unknown agent %q in Possible", ErrDELInvalidFormula, f.Agent)
		}
		phi, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			if !active[u] {
				continue
			}
			for _, v := range cm.succ[ai][u] {
				if active[v] && phi[v] {
					out[u] = true
					break
				}
			}
		}
		return out, nil

	case "E":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: EveryoneKnows requires subformula", ErrDELInvalidFormula)
		}
		grp, err := cm.resolveGroup(f.Group)
		if err != nil {
			return nil, err
		}
		phi, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			if !active[u] {
				continue
			}
			allKnow := true
			for _, ai := range grp {
				for _, v := range cm.succ[ai][u] {
					if active[v] && !phi[v] {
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

	case "D":
		if f.Left == nil {
			return nil, fmt.Errorf("%w: Distributed knowledge requires subformula", ErrDELInvalidFormula)
		}
		grp, err := cm.resolveGroup(f.Group)
		if err != nil {
			return nil, err
		}
		phi, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		if len(grp) == 0 {
			for u := 0; u < n; u++ {
				if !active[u] {
					continue
				}
				allHold := true
				for v := 0; v < n; v++ {
					if active[v] && !phi[v] {
						allHold = false
						break
					}
				}
				out[u] = allHold
			}
			return out, nil
		}
		// Intersect successor sets across grp
		for u := 0; u < n; u++ {
			if !active[u] {
				continue
			}
			counts := make(map[int]int)
			for _, ai := range grp {
				for _, v := range cm.succ[ai][u] {
					if active[v] {
						counts[v]++
					}
				}
			}
			holds := true
			for v, c := range counts {
				if c == len(grp) && !phi[v] {
					holds = false
					break
				}
			}
			out[u] = holds
		}
		return out, nil

	case "C":
		// Exact transitive-closure breadth-first reachability over R_G = U_{a in G} R_a:
		// M, u |= C_G(phi)  <=>  forall v reachable in >= 1 steps from u via R_G within active, phi(v) holds!
		if f.Left == nil {
			return nil, fmt.Errorf("%w: CommonKnowledge requires subformula", ErrDELInvalidFormula)
		}
		grp, err := cm.resolveGroup(f.Group)
		if err != nil {
			return nil, err
		}
		phi, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		visited := make([]int, n) // stamp array (1-based stamp = u + 1) to avoid per-world allocations
		queue := make([]int, 0, n)
		for u := 0; u < n; u++ {
			if !active[u] {
				continue
			}
			stamp := u + 1
			queue = queue[:0]
			okCK := true
			for _, ai := range grp {
				for _, v := range cm.succ[ai][u] {
					if active[v] && visited[v] != stamp {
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
						if active[nxt] && visited[nxt] != stamp {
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

	case "ANNOUNCE":
		// [psi!]phi: M, u |= [psi!]phi  <=>  (M, u |= psi  ==>  M|psi, u |= phi)
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: AfterPublicAnnouncement requires psi and phi", ErrDELInvalidFormula)
		}
		psi, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		anyPsi := false
		for u := 0; u < n; u++ {
			if psi[u] {
				anyPsi = true
				break
			}
		}
		if !anyPsi {
			for u := 0; u < n; u++ {
				out[u] = active[u]
			}
			return out, nil
		}
		subPhi, err := cm.evalMask(*f.Right, psi)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = active[u] && (!psi[u] || subPhi[u])
		}
		return out, nil

	case "CAN_ANNOUNCE":
		// <psi!>phi: M, u |= <psi!>phi  <=>  (M, u |= psi  &&  M|psi, u |= phi)
		if f.Left == nil || f.Right == nil {
			return nil, fmt.Errorf("%w: CanAnnounce requires psi and phi", ErrDELInvalidFormula)
		}
		psi, err := cm.evalMask(*f.Left, active)
		if err != nil {
			return nil, err
		}
		anyPsi := false
		for u := 0; u < n; u++ {
			if psi[u] {
				anyPsi = true
				break
			}
		}
		if !anyPsi {
			return out, nil
		}
		subPhi, err := cm.evalMask(*f.Right, psi)
		if err != nil {
			return nil, err
		}
		for u := 0; u < n; u++ {
			out[u] = active[u] && psi[u] && subPhi[u]
		}
		return out, nil

	default:
		return nil, fmt.Errorf("%w: unsupported operator %q", ErrDELInvalidFormula, f.Op)
	}
}

// EvalDELAll evaluates phi across every world in m, returning a world -> bool satisfaction map.
func EvalDELAll(m MultiAgentKripkeModel, phi EpistemicFormula) (map[string]bool, error) {
	cm, err := compileDELModel(m)
	if err != nil {
		return nil, err
	}
	active := make([]bool, len(cm.worlds))
	for i := range active {
		active[i] = true
	}
	sat, err := cm.evalMask(phi, active)
	if err != nil {
		return nil, err
	}
	res := make(map[string]bool, len(cm.worlds))
	for i, w := range cm.worlds {
		res[w] = sat[i]
	}
	return res, nil
}

// EvalDELAt evaluates M, world |= phi on a pointed MultiAgentKripkeModel.
func EvalDELAt(m MultiAgentKripkeModel, world string, phi EpistemicFormula) (bool, error) {
	cm, err := compileDELModel(m)
	if err != nil {
		return false, err
	}
	wIdx, ok := cm.idxByW[strings.TrimSpace(world)]
	if !ok {
		return false, fmt.Errorf("%w: %q", ErrDELUnknownWorld, world)
	}
	active := make([]bool, len(cm.worlds))
	for i := range active {
		active[i] = true
	}
	sat, err := cm.evalMask(phi, active)
	if err != nil {
		return false, err
	}
	return sat[wIdx], nil
}

// RestrictPublicAnnouncement computes Plaza's restricted model M|psi retaining all worlds w in W
// satisfying M, w |= psi and restricting all accessibility relations and valuations to M|psi.
func RestrictPublicAnnouncement(m MultiAgentKripkeModel, psi EpistemicFormula) (MultiAgentKripkeModel, error) {
	cm, err := compileDELModel(m)
	if err != nil {
		return MultiAgentKripkeModel{}, err
	}
	active := make([]bool, len(cm.worlds))
	for i := range active {
		active[i] = true
	}
	keep, err := cm.evalMask(psi, active)
	if err != nil {
		return MultiAgentKripkeModel{}, err
	}

	restricted := NewMultiAgentKripkeModel(cm.agents)
	keepName := make(map[string]bool)
	for i, w := range cm.worlds {
		if !keep[i] {
			continue
		}
		keepName[w] = true
		restricted.Worlds = append(restricted.Worlds, w)
		vcopy := make(map[string]bool, len(cm.labels[i]))
		for at, val := range cm.labels[i] {
			if val {
				vcopy[at] = true
			}
		}
		restricted.Valuation[w] = vcopy
	}
	if keepName[strings.TrimSpace(m.DesignatedWorld)] {
		restricted.DesignatedWorld = strings.TrimSpace(m.DesignatedWorld)
	}
	for ai, ag := range cm.agents {
		adj := make(map[string][]string)
		for u, w := range cm.worlds {
			if !keep[u] {
				continue
			}
			var row []string
			for _, v := range cm.succ[ai][u] {
				if keep[v] {
					row = append(row, cm.worlds[v])
				}
			}
			if len(row) > 0 {
				adj[w] = row
			}
		}
		restricted.Relations[ag] = adj
	}
	return restricted, nil
}

// --- 3. Moore's Paradox / Unsuccessful Update & n-Agent, k-Muddy Muddy Children Solver ---

// MooreParadoxReport summarizes verification of Moore's Paradox (p /\ ~K_alice p) under PAL update.
type MooreParadoxReport struct {
	MooreFormula                EpistemicFormula `json:"moore_formula"`
	InitialWorldCount           int              `json:"initial_world_count"`
	SurvivingWorldsAfterUpdate  []string         `json:"surviving_worlds_after_update"`
	InitialMooreHoldsAtW0       bool             `json:"initial_moore_holds_at_w0"`
	PostUpdateAliceKnowsP       bool             `json:"post_update_alice_knows_p"`
	PostUpdateMooreHoldsAtW0    bool             `json:"post_update_moore_holds_at_w0"`
	NegAfterAnnounceMooreHolds  bool             `json:"neg_after_announce_moore_holds"`
	CanAnnounceAliceKnowsPHolds bool             `json:"can_announce_alice_knows_p_holds"`
	UnsuccessfulUpdateVerified  bool             `json:"unsuccessful_update_verified"`
}

// VerifyMooreParadoxPAL constructs the canonical 2-world epistemic model where V(w0)={p}, V(w1)={},
// and "alice" confuses w0 and w1, proving that mu = p /\ ~K_alice(p) is true at (M, w0) yet becomes
// FALSE after announcing mu! ((M|mu, w0) |= K_alice(p), hence (M, w0) |= ~[mu!]mu).
func VerifyMooreParadoxPAL() (MooreParadoxReport, error) {
	m := NewMultiAgentKripkeModel([]string{"alice"})
	m.AddWorld("w0", "p")
	m.AddWorld("w1")
	m.DesignatedWorld = "w0"
	m.AddRelation("alice", "w0", "w1")
	m.CloseS5()

	p := Atom("p")
	kAliceP := Knows("alice", p)
	moore := And(p, Not(kAliceP))

	initHolds, err := EvalDELAt(m, "w0", moore)
	if err != nil {
		return MooreParadoxReport{}, err
	}
	mUpdated, err := RestrictPublicAnnouncement(m, moore)
	if err != nil {
		return MooreParadoxReport{}, err
	}
	postKnowsP, err := EvalDELAt(mUpdated, "w0", kAliceP)
	if err != nil {
		return MooreParadoxReport{}, err
	}
	postMoore, err := EvalDELAt(mUpdated, "w0", moore)
	if err != nil {
		return MooreParadoxReport{}, err
	}
	negSelfUpdate, err := EvalDELAt(m, "w0", Not(AfterPublicAnnouncement(moore, moore)))
	if err != nil {
		return MooreParadoxReport{}, err
	}
	canLearnP, err := EvalDELAt(m, "w0", CanAnnounce(moore, kAliceP))
	if err != nil {
		return MooreParadoxReport{}, err
	}
	canKeepMoore, err := EvalDELAt(m, "w0", CanAnnounce(moore, moore))
	if err != nil {
		return MooreParadoxReport{}, err
	}

	verified := initHolds &&
		len(mUpdated.Worlds) == 1 &&
		mUpdated.Worlds[0] == "w0" &&
		postKnowsP &&
		!postMoore &&
		negSelfUpdate &&
		canLearnP &&
		!canKeepMoore

	return MooreParadoxReport{
		MooreFormula:                moore,
		InitialWorldCount:           len(m.Worlds),
		SurvivingWorldsAfterUpdate:  append([]string(nil), mUpdated.Worlds...),
		InitialMooreHoldsAtW0:       initHolds,
		PostUpdateAliceKnowsP:       postKnowsP,
		PostUpdateMooreHoldsAtW0:    postMoore,
		NegAfterAnnounceMooreHolds:  negSelfUpdate,
		CanAnnounceAliceKnowsPHolds: canLearnP,
		UnsuccessfulUpdateVerified:  verified,
	}, nil
}

// MuddyChildrenReport summarizes iterative PAL model restriction on the 2^n Muddy Children hypercube.
type MuddyChildrenReport struct {
	NAgents                   int      `json:"n_agents"`
	KMuddy                    int      `json:"k_muddy"`
	InitialWorldCount         int      `json:"initial_world_count"`
	DesignatedWorld           string   `json:"designated_world"`
	Agents                    []string `json:"agents"`
	MuddyAgents               []string `json:"muddy_agents"`
	SurvivingWorldsPerRound   []int    `json:"surviving_worlds_per_round"`
	MuddyKnowCountPerRound    []int    `json:"muddy_know_count_per_round"`
	ZeroKnowBeforeFinalRound  bool     `json:"zero_know_before_final_round"`
	AllMuddyKnowAtRoundK      bool     `json:"all_muddy_know_at_round_k"`
	CommonKnowledgeAchieved   bool     `json:"common_knowledge_achieved"`
	FinalSurvivingWorldCount  int      `json:"final_surviving_world_count"`
	Solved                    bool     `json:"solved"`
}

// SolveMuddyChildrenPAL constructs the 2^n-world epistemic hypercube for nAgents with kMuddy muddy children
// (children 0..kMuddy-1 muddy at the designated world), publicly announces V_{i=0..n-1} m_i (round 0),
// and iteratively announces "nobody knows whether they are muddy" /\_{i=0..n-1} (~K_i m_i /\ ~K_i ~m_i)
// for kMuddy-1 rounds, verifying that 0 muddy children know in rounds 0..kMuddy-2 and all kMuddy achieve
// individual knowledge K_i m_i and group Common Knowledge C_{Muddy}(/\_{i in Muddy} K_i m_i) at round k!
func SolveMuddyChildrenPAL(nAgents, kMuddy int) (MuddyChildrenReport, error) {
	if nAgents < 1 || nAgents > 16 {
		return MuddyChildrenReport{}, fmt.Errorf("%w: nAgents must be in 1..16, got %d", ErrDELInvalidModel, nAgents)
	}
	if kMuddy < 1 || kMuddy > nAgents {
		return MuddyChildrenReport{}, fmt.Errorf("%w: kMuddy must be in 1..nAgents (%d), got %d", ErrDELInvalidModel, nAgents, kMuddy)
	}

	agents := make([]string, nAgents)
	atomNames := make([]string, nAgents)
	for i := 0; i < nAgents; i++ {
		agents[i] = "child_" + strconv.Itoa(i)
		atomNames[i] = "m_" + strconv.Itoa(i)
	}
	muddyAgents := append([]string(nil), agents[:kMuddy]...)

	numWorlds := 1 << uint(nAgents)
	actualMask := (1 << uint(kMuddy)) - 1
	m := NewMultiAgentKripkeModel(agents)
	worldIDs := make([]string, numWorlds)

	for mask := 0; mask < numWorlds; mask++ {
		var sb strings.Builder
		sb.Grow(2 + nAgents)
		sb.WriteString("w_")
		var trueAtoms []string
		for i := 0; i < nAgents; i++ {
			if (mask & (1 << uint(i))) != 0 {
				sb.WriteByte('1')
				trueAtoms = append(trueAtoms, atomNames[i])
			} else {
				sb.WriteByte('0')
			}
		}
		wid := sb.String()
		worldIDs[mask] = wid
		m.AddWorld(wid, trueAtoms...)
	}
	actualWorld := worldIDs[actualMask]
	m.DesignatedWorld = actualWorld

	// Agent i sees every forehead j != i, so confuses mask with mask and mask ^ (1 << i).
	for i := 0; i < nAgents; i++ {
		ag := agents[i]
		adj := make(map[string][]string, numWorlds)
		bit := 1 << uint(i)
		for mask := 0; mask < numWorlds; mask++ {
			other := mask ^ bit
			if mask < other {
				adj[worldIDs[mask]] = []string{worldIDs[mask], worldIDs[other]}
			} else {
				adj[worldIDs[mask]] = []string{worldIDs[other], worldIDs[mask]}
			}
		}
		m.Relations[ag] = adj
	}

	// Father's announcement (Round 0): V_{i=0..n-1} m_i ("at least one child is muddy")
	atLeastOne := Atom(atomNames[0])
	for i := 1; i < nAgents; i++ {
		atLeastOne = Or(atLeastOne, Atom(atomNames[i]))
	}

	// Ignorance announcement: /\_{i=0..n-1} (~K_i m_i /\ ~K_i ~m_i)
	ignoranceOf := func(i int) EpistemicFormula {
		mi := Atom(atomNames[i])
		return And(Not(Knows(agents[i], mi)), Not(Knows(agents[i], Not(mi))))
	}
	nobodyKnows := ignoranceOf(0)
	for i := 1; i < nAgents; i++ {
		nobodyKnows = And(nobodyKnows, ignoranceOf(i))
	}

	curModel, err := RestrictPublicAnnouncement(m, atLeastOne)
	if err != nil {
		return MuddyChildrenReport{}, err
	}

	survivingPerRound := make([]int, 0, kMuddy)
	knowCountPerRound := make([]int, 0, kMuddy)

	countMuddyKnowing := func(mod MultiAgentKripkeModel) (int, error) {
		cnt := 0
		for i := 0; i < kMuddy; i++ {
			kh, err := EvalDELAt(mod, actualWorld, Knows(agents[i], Atom(atomNames[i])))
			if err != nil {
				return 0, err
			}
			if kh {
				cnt++
			}
		}
		return cnt, nil
	}

	c0, err := countMuddyKnowing(curModel)
	if err != nil {
		return MuddyChildrenReport{}, err
	}
	survivingPerRound = append(survivingPerRound, len(curModel.Worlds))
	knowCountPerRound = append(knowCountPerRound, c0)

	for round := 1; round < kMuddy; round++ {
		curModel, err = RestrictPublicAnnouncement(curModel, nobodyKnows)
		if err != nil {
			return MuddyChildrenReport{}, err
		}
		cr, err := countMuddyKnowing(curModel)
		if err != nil {
			return MuddyChildrenReport{}, err
		}
		survivingPerRound = append(survivingPerRound, len(curModel.Worlds))
		knowCountPerRound = append(knowCountPerRound, cr)
	}

	zeroBefore := true
	for r := 0; r <= kMuddy-2; r++ {
		if knowCountPerRound[r] != 0 {
			zeroBefore = false
			break
		}
	}
	allKnowFinal := knowCountPerRound[kMuddy-1] == kMuddy

	// Verify group Common Knowledge C_{Muddy}(/\_{i in Muddy} K_i m_i) at the designated actual world!
	conjKnows := Knows(agents[0], Atom(atomNames[0]))
	for i := 1; i < kMuddy; i++ {
		conjKnows = And(conjKnows, Knows(agents[i], Atom(atomNames[i])))
	}
	ckFormula := CommonKnowledge(muddyAgents, conjKnows)
	ckHolds, err := EvalDELAt(curModel, actualWorld, ckFormula)
	if err != nil {
		return MuddyChildrenReport{}, err
	}

	return MuddyChildrenReport{
		NAgents:                  nAgents,
		KMuddy:                   kMuddy,
		InitialWorldCount:        numWorlds,
		DesignatedWorld:          actualWorld,
		Agents:                   agents,
		MuddyAgents:              muddyAgents,
		SurvivingWorldsPerRound:  survivingPerRound,
		MuddyKnowCountPerRound:   knowCountPerRound,
		ZeroKnowBeforeFinalRound: zeroBefore,
		AllMuddyKnowAtRoundK:     allKnowFinal,
		CommonKnowledgeAchieved:  ckHolds,
		FinalSurvivingWorldCount: len(curModel.Worlds),
		Solved:                   zeroBefore && allKnowFinal && ckHolds,
	}, nil
}

// --- 4. Baltag-Moss-Solecki (BMS) Epistemic Action Models & Product Update (M x A) ---

// EpistemicActionEvent represents a single event e in E of a Baltag-Moss-Solecki action model:
//   - ID:             unique event identifier
//   - Precondition:   epistemic formula pre(e) governing executability at world w in M
//   - Postconditions: optional factual/ontic state change map (atom -> formula evaluated in pre-state (M, w))
type EpistemicActionEvent struct {
	ID             string                      `json:"id"`
	Precondition   EpistemicFormula            `json:"precondition"`
	Postconditions map[string]EpistemicFormula `json:"postconditions,omitempty"`
}

// EpistemicActionModel represents a pointed Baltag-Moss-Solecki (BMS) Action Model A = (E, {R^E_a}, pre, post, e_0).
type EpistemicActionModel struct {
	Events          []EpistemicActionEvent         `json:"events"`
	DesignatedEvent string                         `json:"designated_event,omitempty"`
	Agents          []string                       `json:"agents"`
	Relations       map[string]map[string][]string `json:"relations"` // agent -> eventID -> []eventID
}

// ProductUpdateBMS computes the Baltag-Moss-Solecki product update model M (x) A:
//   - W' = { w@e | w in W, e in E, M, w |= pre(e) }
//   - (w@e) R'_a (u@f)  <=>  w R_a u  &&  e R^E_a f
//   - p in V'(w@e)      <=>  M, w |= post(e)(p)  (if p in post(e)), else p in V(w).
func ProductUpdateBMS(m MultiAgentKripkeModel, actionModel EpistemicActionModel) (MultiAgentKripkeModel, error) {
	if len(actionModel.Events) == 0 {
		return MultiAgentKripkeModel{}, fmt.Errorf("%w: EpistemicActionModel requires at least one event", ErrDELInvalidModel)
	}
	cm, err := compileDELModel(m)
	if err != nil {
		return MultiAgentKripkeModel{}, err
	}

	numW := len(cm.worlds)
	numE := len(actionModel.Events)
	fullActive := make([]bool, numW)
	for i := range fullActive {
		fullActive[i] = true
	}

	eventIdx := make(map[string]int, numE)
	preSat := make([][]bool, numE)
	postSat := make([]map[string][]bool, numE)

	for ei, ev := range actionModel.Events {
		eid := strings.TrimSpace(ev.ID)
		if eid == "" {
			return MultiAgentKripkeModel{}, fmt.Errorf("%w: empty event ID at index %d", ErrDELInvalidModel, ei)
		}
		if _, dup := eventIdx[eid]; dup {
			return MultiAgentKripkeModel{}, fmt.Errorf("%w: duplicate event ID %q", ErrDELInvalidModel, eid)
		}
		eventIdx[eid] = ei

		sat, err := cm.evalMask(ev.Precondition, fullActive)
		if err != nil {
			return MultiAgentKripkeModel{}, fmt.Errorf("precondition of event %q failed: %w", eid, err)
		}
		preSat[ei] = sat

		if len(ev.Postconditions) > 0 {
			pm := make(map[string][]bool, len(ev.Postconditions))
			for rawAtom, postForm := range ev.Postconditions {
				at := strings.TrimSpace(rawAtom)
				if at == "" {
					return MultiAgentKripkeModel{}, fmt.Errorf("%w: empty postcondition atom on event %q", ErrDELInvalidModel, eid)
				}
				ps, err := cm.evalMask(postForm, fullActive)
				if err != nil {
					return MultiAgentKripkeModel{}, fmt.Errorf("postcondition[%q] of event %q failed: %w", at, eid, err)
				}
				pm[at] = ps
			}
			postSat[ei] = pm
		}
	}

	// Merge agent sets deterministically
	agentSeen := make(map[string]bool)
	var allAgents []string
	for _, a := range cm.agents {
		if !agentSeen[a] {
			agentSeen[a] = true
			allAgents = append(allAgents, a)
		}
	}
	for _, rawA := range actionModel.Agents {
		a := strings.TrimSpace(rawA)
		if a != "" && !agentSeen[a] {
			agentSeen[a] = true
			allAgents = append(allAgents, a)
		}
	}

	// Validate action relations
	actionRel := make(map[string][][]bool, len(allAgents))
	for _, ag := range allAgents {
		mat := make([][]bool, numE)
		for i := 0; i < numE; i++ {
			mat[i] = make([]bool, numE)
		}
		if agMap := actionModel.Relations[ag]; agMap != nil {
			for fromE, toEs := range agMap {
				ei, okFrom := eventIdx[strings.TrimSpace(fromE)]
				if !okFrom {
					return MultiAgentKripkeModel{}, fmt.Errorf("%w: unknown event %q in action relation for %q", ErrDELInvalidModel, fromE, ag)
				}
				for _, toE := range toEs {
					fi, okTo := eventIdx[strings.TrimSpace(toE)]
					if !okTo {
						return MultiAgentKripkeModel{}, fmt.Errorf("%w: unknown target event %q in action relation for %q", ErrDELInvalidModel, toE, ag)
					}
					mat[ei][fi] = true
				}
			}
		}
		actionRel[ag] = mat
	}

	type prodPair struct {
		wIdx int
		eIdx int
		id   string
	}
	pairGrid := make([][]int, numW)
	for u := 0; u < numW; u++ {
		pairGrid[u] = make([]int, numE)
		for ei := 0; ei < numE; ei++ {
			pairGrid[u][ei] = -1
		}
	}

	out := NewMultiAgentKripkeModel(allAgents)
	var pairs []prodPair
	for u, w := range cm.worlds {
		for ei, ev := range actionModel.Events {
			if !preSat[ei][u] {
				continue
			}
			pid := w + "@" + strings.TrimSpace(ev.ID)
			pairGrid[u][ei] = len(pairs)
			pairs = append(pairs, prodPair{wIdx: u, eIdx: ei, id: pid})
			out.Worlds = append(out.Worlds, pid)

			val := make(map[string]bool)
			for at, truth := range cm.labels[u] {
				if truth {
					val[at] = true
				}
			}
			if postSat[ei] != nil {
				for at, satVec := range postSat[ei] {
					if satVec[u] {
						val[at] = true
					} else {
						delete(val, at)
					}
				}
			}
			out.Valuation[pid] = val
		}
	}

	desigW := strings.TrimSpace(m.DesignatedWorld)
	desigE := strings.TrimSpace(actionModel.DesignatedEvent)
	if desigW != "" && desigE != "" {
		if u, okW := cm.idxByW[desigW]; okW {
			if ei, okE := eventIdx[desigE]; okE && pairGrid[u][ei] >= 0 {
				out.DesignatedWorld = pairs[pairGrid[u][ei]].id
			}
		}
	}
	if out.DesignatedWorld == "" && len(out.Worlds) > 0 {
		out.DesignatedWorld = out.Worlds[0]
	}

	for _, ag := range allAgents {
		adj := make(map[string][]string, len(pairs))
		ai, hasInM := cm.idxByAg[ag]
		eMat := actionRel[ag]
		for _, p := range pairs {
			if !hasInM {
				continue
			}
			var row []string
			for _, v := range cm.succ[ai][p.wIdx] {
				for fi := 0; fi < numE; fi++ {
					if eMat[p.eIdx][fi] && pairGrid[v][fi] >= 0 {
						row = append(row, pairs[pairGrid[v][fi]].id)
					}
				}
			}
			if len(row) > 0 {
				adj[p.id] = row
			}
		}
		out.Relations[ag] = adj
	}

	return out, nil
}

func buildPartitionRelation(events []string, classes [][]string) map[string][]string {
	adj := make(map[string][]string, len(events))
	for _, cl := range classes {
		cp := append([]string(nil), cl...)
		for _, e := range cl {
			adj[e] = cp
		}
	}
	return adj
}

// BuildPrivateAnnouncementAction constructs the BMS S5 Action Model for private truthful disclosure
// of psi to informedAgents among allAgents:
//   - Events: "private_announce" (designated, pre = psi) and "skip" (pre = Top).
//   - Informed agents distinguish {"private_announce"} from {"skip"}.
//   - Uninformed agents confuse {"private_announce", "skip"}, preserving S5 knowledge laws while
//     leaving uninformed agents ignorant of both psi and the fact that informedAgents learned psi!
func BuildPrivateAnnouncementAction(psi EpistemicFormula, informedAgents, allAgents []string) EpistemicActionModel {
	informedSet := make(map[string]bool, len(informedAgents))
	for _, a := range informedAgents {
		if s := strings.TrimSpace(a); s != "" {
			informedSet[s] = true
		}
	}
	seen := make(map[string]bool)
	var agents []string
	for _, a := range allAgents {
		if s := strings.TrimSpace(a); s != "" && !seen[s] {
			seen[s] = true
			agents = append(agents, s)
		}
	}
	for _, a := range informedAgents {
		if s := strings.TrimSpace(a); s != "" && !seen[s] {
			seen[s] = true
			agents = append(agents, s)
		}
	}

	evAnnounce := "private_announce"
	evSkip := "skip"
	evIDs := []string{evAnnounce, evSkip}
	rels := make(map[string]map[string][]string, len(agents))
	for _, ag := range agents {
		if informedSet[ag] {
			rels[ag] = buildPartitionRelation(evIDs, [][]string{{evAnnounce}, {evSkip}})
		} else {
			rels[ag] = buildPartitionRelation(evIDs, [][]string{{evAnnounce, evSkip}})
		}
	}

	return EpistemicActionModel{
		Events: []EpistemicActionEvent{
			{ID: evAnnounce, Precondition: psi},
			{ID: evSkip, Precondition: DELTop()},
		},
		DesignatedEvent: evAnnounce,
		Agents:          agents,
		Relations:       rels,
	}
}

// BuildWiretapAnnouncementAction constructs the 3-event BMS S5 Wiretap / Eavesdropping Action Model:
//   - "wiretapped_announce" (designated, pre = psi): intendedAgents receive psi AND wiretapAgents intercept psi.
//   - "clean_private_announce" (pre = psi): intendedAgents receive psi while wiretapAgents do NOT intercept.
//   - "skip" (pre = Top): no communication occurs.
//
// Indistinguishability partitions:
//   - wiretapAgents:  {{"wiretapped_announce"}, {"clean_private_announce", "skip"}}
//   - intendedAgents: {{"wiretapped_announce", "clean_private_announce"}, {"skip"}}
//   - bystanders:     {{"wiretapped_announce", "clean_private_announce", "skip"}}
//
// Consequently, at (w0, "wiretapped_announce"), both intendedAgents and wiretapAgents learn psi,
// wiretapAgents know intendedAgents learned psi, intendedAgents do NOT know wiretapAgents learned psi,
// and bystanders remain completely ignorant!
func BuildWiretapAnnouncementAction(psi EpistemicFormula, intendedAgents, wiretapAgents, allAgents []string) EpistemicActionModel {
	intendedSet := make(map[string]bool, len(intendedAgents))
	for _, a := range intendedAgents {
		if s := strings.TrimSpace(a); s != "" {
			intendedSet[s] = true
		}
	}
	wiretapSet := make(map[string]bool, len(wiretapAgents))
	for _, a := range wiretapAgents {
		if s := strings.TrimSpace(a); s != "" {
			wiretapSet[s] = true
		}
	}
	seen := make(map[string]bool)
	var agents []string
	for _, list := range [][]string{allAgents, intendedAgents, wiretapAgents} {
		for _, a := range list {
			if s := strings.TrimSpace(a); s != "" && !seen[s] {
				seen[s] = true
				agents = append(agents, s)
			}
		}
	}

	evTap := "wiretapped_announce"
	evClean := "clean_private_announce"
	evSkip := "skip"
	evIDs := []string{evTap, evClean, evSkip}

	rels := make(map[string]map[string][]string, len(agents))
	for _, ag := range agents {
		switch {
		case wiretapSet[ag] && intendedSet[ag]:
			rels[ag] = buildPartitionRelation(evIDs, [][]string{{evTap}, {evClean}, {evSkip}})
		case wiretapSet[ag]:
			rels[ag] = buildPartitionRelation(evIDs, [][]string{{evTap}, {evClean, evSkip}})
		case intendedSet[ag]:
			rels[ag] = buildPartitionRelation(evIDs, [][]string{{evTap, evClean}, {evSkip}})
		default:
			rels[ag] = buildPartitionRelation(evIDs, [][]string{{evTap, evClean, evSkip}})
		}
	}

	return EpistemicActionModel{
		Events: []EpistemicActionEvent{
			{ID: evTap, Precondition: psi},
			{ID: evClean, Precondition: psi},
			{ID: evSkip, Precondition: DELTop()},
		},
		DesignatedEvent: evTap,
		Agents:          agents,
		Relations:       rels,
	}
}

// --- 5. Multi-Agent Epistemic Bisimulation & Partition-Refinement Quotient ---

// BisimulationReport summarizes pointed multi-agent modal bisimulation checking (M1, w1) <-> (M2, w2).
type BisimulationReport struct {
	Bisimilar          bool        `json:"bisimilar"`
	RefinementRounds   int         `json:"refinement_rounds"`
	TotalQuotientBlocks int        `json:"total_quotient_blocks"`
	WitnessPairs       [][2]string `json:"witness_pairs,omitempty"`
}

func computePartitionRefinement(cm *compiledDELModel) (blockOf []int, numBlocks int, rounds int) {
	n := len(cm.worlds)
	if n == 0 {
		return nil, 0, 0
	}
	blockOf = make([]int, n)

	// Initial partition by sorted atomic valuation V(w)
	initIDBySig := make(map[string]int)
	for u := 0; u < n; u++ {
		var sb strings.Builder
		for _, at := range cm.allAtoms {
			if cm.labels[u][at] {
				sb.WriteString(at)
				sb.WriteByte('|')
			}
		}
		sig := sb.String()
		id, ok := initIDBySig[sig]
		if !ok {
			id = len(initIDBySig)
			initIDBySig[sig] = id
		}
		blockOf[u] = id
	}
	numBlocks = len(initIDBySig)

	// Iterative Kanellakis-Smolka / Paige-Tarjan color refinement across all agents
	for {
		rounds++
		nextIDBySig := make(map[string]int, numBlocks)
		nextBlock := make([]int, n)
		for u := 0; u < n; u++ {
			var sb strings.Builder
			sb.WriteString(strconv.Itoa(blockOf[u]))
			for ai := 0; ai < len(cm.agents); ai++ {
				sb.WriteByte('#')
				if len(cm.succ[ai][u]) > 0 {
					nbrBlocks := make([]int, len(cm.succ[ai][u]))
					for idx, v := range cm.succ[ai][u] {
						nbrBlocks[idx] = blockOf[v]
					}
					sort.Ints(nbrBlocks)
					prev := -1
					for _, nb := range nbrBlocks {
						if nb != prev {
							sb.WriteString(strconv.Itoa(nb))
							sb.WriteByte(',')
							prev = nb
						}
					}
				}
			}
			sig := sb.String()
			id, ok := nextIDBySig[sig]
			if !ok {
				id = len(nextIDBySig)
				nextIDBySig[sig] = id
			}
			nextBlock[u] = id
		}
		newCount := len(nextIDBySig)
		blockOf = nextBlock
		if newCount == numBlocks {
			break
		}
		numBlocks = newCount
	}
	return blockOf, numBlocks, rounds
}

// BisimulationQuotient computes the minimal bisimulation quotient M/<<->> via multi-agent
// partition refinement, returning the quotient model together with classOf mapping each
// original world w in M to its equivalence class state "[rep]" in M/<<->>.
func BisimulationQuotient(m MultiAgentKripkeModel) (MultiAgentKripkeModel, map[string]string, error) {
	cm, err := compileDELModel(m)
	if err != nil {
		return MultiAgentKripkeModel{}, nil, err
	}
	if len(cm.worlds) == 0 {
		return NewMultiAgentKripkeModel(cm.agents), map[string]string{}, nil
	}

	blockOf, numBlocks, _ := computePartitionRefinement(cm)
	repIdxForBlock := make([]int, numBlocks)
	classNameForBlock := make([]string, numBlocks)
	seenBlock := make([]bool, numBlocks)

	for u, w := range cm.worlds {
		b := blockOf[u]
		if !seenBlock[b] {
			seenBlock[b] = true
			repIdxForBlock[b] = u
			classNameForBlock[b] = "[" + w + "]"
		}
	}

	quotient := NewMultiAgentKripkeModel(cm.agents)
	classOf := make(map[string]string, len(cm.worlds))
	for u, w := range cm.worlds {
		classOf[w] = classNameForBlock[blockOf[u]]
	}

	for b := 0; b < numBlocks; b++ {
		cname := classNameForBlock[b]
		repU := repIdxForBlock[b]
		quotient.Worlds = append(quotient.Worlds, cname)
		vcopy := make(map[string]bool, len(cm.labels[repU]))
		for at, truth := range cm.labels[repU] {
			if truth {
				vcopy[at] = true
			}
		}
		quotient.Valuation[cname] = vcopy
	}

	if dw := strings.TrimSpace(m.DesignatedWorld); dw != "" {
		if c, ok := classOf[dw]; ok {
			quotient.DesignatedWorld = c
		}
	}
	if quotient.DesignatedWorld == "" && len(quotient.Worlds) > 0 {
		quotient.DesignatedWorld = quotient.Worlds[0]
	}

	for ai, ag := range cm.agents {
		adj := make(map[string][]string, numBlocks)
		for b := 0; b < numBlocks; b++ {
			repU := repIdxForBlock[b]
			seenTarget := make([]bool, numBlocks)
			var row []string
			for _, v := range cm.succ[ai][repU] {
				tb := blockOf[v]
				if !seenTarget[tb] {
					seenTarget[tb] = true
					row = append(row, classNameForBlock[tb])
				}
			}
			if len(row) > 0 {
				adj[classNameForBlock[b]] = row
			}
		}
		quotient.Relations[ag] = adj
	}

	return quotient, classOf, nil
}

// CheckPointedBisimulation decides exact multi-agent modal bisimulation (m1, w1) <-> (m2, w2)
// by running Kanellakis-Smolka partition refinement over the disjoint union m1 (+) m2.
func CheckPointedBisimulation(m1 MultiAgentKripkeModel, w1 string, m2 MultiAgentKripkeModel, w2 string) (BisimulationReport, error) {
	cm1, err := compileDELModel(m1)
	if err != nil {
		return BisimulationReport{}, fmt.Errorf("m1 invalid: %w", err)
	}
	cm2, err := compileDELModel(m2)
	if err != nil {
		return BisimulationReport{}, fmt.Errorf("m2 invalid: %w", err)
	}
	u1, ok1 := cm1.idxByW[strings.TrimSpace(w1)]
	if !ok1 {
		return BisimulationReport{}, fmt.Errorf("%w: w1=%q not in m1", ErrDELUnknownWorld, w1)
	}
	u2, ok2 := cm2.idxByW[strings.TrimSpace(w2)]
	if !ok2 {
		return BisimulationReport{}, fmt.Errorf("%w: w2=%q not in m2", ErrDELUnknownWorld, w2)
	}

	// Build disjoint union model M1 (+) M2
	agSeen := make(map[string]bool)
	var unionAgents []string
	for _, ag := range cm1.agents {
		if !agSeen[ag] {
			agSeen[ag] = true
			unionAgents = append(unionAgents, ag)
		}
	}
	for _, ag := range cm2.agents {
		if !agSeen[ag] {
			agSeen[ag] = true
			unionAgents = append(unionAgents, ag)
		}
	}
	sort.Strings(unionAgents)

	unionModel := NewMultiAgentKripkeModel(unionAgents)
	for i, w := range cm1.worlds {
		lid := "L:" + w
		unionModel.Worlds = append(unionModel.Worlds, lid)
		vcopy := make(map[string]bool, len(cm1.labels[i]))
		for at, val := range cm1.labels[i] {
			if val {
				vcopy[at] = true
			}
		}
		unionModel.Valuation[lid] = vcopy
	}
	for i, w := range cm2.worlds {
		rid := "R:" + w
		unionModel.Worlds = append(unionModel.Worlds, rid)
		vcopy := make(map[string]bool, len(cm2.labels[i]))
		for at, val := range cm2.labels[i] {
			if val {
				vcopy[at] = true
			}
		}
		unionModel.Valuation[rid] = vcopy
	}

	for _, ag := range unionAgents {
		adj := make(map[string][]string)
		if ai1, ok := cm1.idxByAg[ag]; ok {
			for u, w := range cm1.worlds {
				if len(cm1.succ[ai1][u]) > 0 {
					row := make([]string, len(cm1.succ[ai1][u]))
					for k, v := range cm1.succ[ai1][u] {
						row[k] = "L:" + cm1.worlds[v]
					}
					adj["L:"+w] = row
				}
			}
		}
		if ai2, ok := cm2.idxByAg[ag]; ok {
			for u, w := range cm2.worlds {
				if len(cm2.succ[ai2][u]) > 0 {
					row := make([]string, len(cm2.succ[ai2][u]))
					for k, v := range cm2.succ[ai2][u] {
						row[k] = "R:" + cm2.worlds[v]
					}
					adj["R:"+w] = row
				}
			}
		}
		unionModel.Relations[ag] = adj
	}

	cmUnion, err := compileDELModel(unionModel)
	if err != nil {
		return BisimulationReport{}, err
	}
	blockOf, numBlocks, rounds := computePartitionRefinement(cmUnion)

	n1 := len(cm1.worlds)
	bisimilar := blockOf[u1] == blockOf[n1+u2]

	var pairs [][2]string
	for i, lw := range cm1.worlds {
		for j, rw := range cm2.worlds {
			if blockOf[i] == blockOf[n1+j] {
				pairs = append(pairs, [2]string{lw, rw})
			}
		}
	}

	return BisimulationReport{
		Bisimilar:           bisimilar,
		RefinementRounds:    rounds,
		TotalQuotientBlocks: numBlocks,
		WitnessPairs:        pairs,
	}, nil
}

// --- 6. Dynamic Justification Announcement Bridging Artemov LP + Plaza PAL ---

// AnnounceJustificationCertificate performs a dynamic justification-logic public announcement
// [certTerm :_agent phi !] on a Fitting Kripke-Justification model M = (W, R, E, V):
// it restricts W to worlds w where phi in E_agent(w, certTerm) AND M, w |= phi, pruning
// epistemically accessible defeater worlds while keeping explicit proof-polynomial tracking intact!
func AnnounceJustificationCertificate(model FittingModel, agent string, certTerm ProofTerm, phi LPFormula) (FittingModel, error) {
	if err := validateProofTerm(certTerm); err != nil {
		return FittingModel{}, err
	}
	probe := model
	localCertFormula := LPFormula{
		Op:    "jtb_raw",
		Agent: strings.TrimSpace(agent),
		Term:  boxProofTerm(certTerm),
		Left:  boxLPFormula(phi),
	}
	probe.Properties = []NamedLPProperty{
		{Name: "__pal_lp_cert_precondition", Formula: localCertFormula},
	}
	res, err := CheckJustificationLP(probe)
	if err != nil {
		return FittingModel{}, err
	}
	keepSet := make(map[string]bool, len(res.Results[0].SatisfyingWorlds))
	for _, wid := range res.Results[0].SatisfyingWorlds {
		keepSet[wid] = true
	}

	var keptWorlds []State
	hasInitial := false
	for _, st := range model.Worlds {
		id := strings.TrimSpace(st.ID)
		if keepSet[id] {
			cp := State{
				ID:      id,
				Initial: st.Initial,
				Labels:  append([]string(nil), st.Labels...),
			}
			if cp.Initial {
				hasInitial = true
			}
			keptWorlds = append(keptWorlds, cp)
		}
	}
	if !hasInitial && len(keptWorlds) > 0 {
		keptWorlds[0].Initial = true
	}

	var keptRels []Transition
	for _, tr := range model.Relations {
		if keepSet[strings.TrimSpace(tr.From)] && keepSet[strings.TrimSpace(tr.To)] {
			keptRels = append(keptRels, tr)
		}
	}
	var keptAgentRels []EpistemicEdge
	for _, er := range model.AgentRelations {
		if keepSet[strings.TrimSpace(er.From)] && keepSet[strings.TrimSpace(er.To)] {
			keptAgentRels = append(keptAgentRels, er)
		}
	}
	var keptEvidence []WorldEvidenceEntry
	for _, ev := range model.Evidence {
		wSpec := strings.TrimSpace(ev.World)
		if wSpec == "" || wSpec == "*" || keepSet[wSpec] {
			keptEvidence = append(keptEvidence, ev)
		}
	}

	return FittingModel{
		Worlds:                keptWorlds,
		Agents:                append([]string(nil), model.Agents...),
		Relations:             keptRels,
		AgentRelations:        keptAgentRels,
		AutoCloseS4:           model.AutoCloseS4,
		AutoPropagateMonotone: model.AutoPropagateMonotone,
		MaxDeductionDepth:     model.MaxDeductionDepth,
		ConstantSpec:          append(ConstantSpec(nil), model.ConstantSpec...),
		Evidence:              keptEvidence,
		Properties:            append([]NamedLPProperty(nil), model.Properties...),
	}, nil
}

// DynamicJustificationReport summarizes the LP + PAL Dynamic Justification Announcement bridge.
type DynamicJustificationReport struct {
	InitialWorldCount                     int      `json:"initial_world_count"`
	PostAnnouncementWorldCount            int      `json:"post_announcement_world_count"`
	SurvivingWorlds                       []string `json:"surviving_worlds"`
	PreAnnouncementJustifiedHolds         bool     `json:"pre_announcement_justified_holds"`
	PostAnnouncementJustifiedHolds        bool     `json:"post_announcement_justified_holds"`
	PostAnnouncementDerivedConsequenceOK  bool     `json:"post_announcement_derived_consequence_ok"`
	ModalOmniscientOnUnprovedTautology    bool     `json:"modal_omniscient_on_unproved_tautology"`
	ExplicitOmniscienceBlockedOnTautology bool     `json:"explicit_omniscience_blocked_on_tautology"`
	Verified                              bool     `json:"verified"`
}

// VerifyDynamicJustificationAnnouncement demonstrates and verifies the LP + PAL bridge:
//  1. Initially, in a 3-world Fitting model (w0 designated with p & q and certificate t_sig for p;
//     w1 accessible defeater where ~p; w2 where p holds without certificate t_sig), factive justified
//     knowledge (t_sig :_verifier p) FAILS at w0 because of accessible defeater w1.
//  2. Publicly announcing explicit certificate (t_sig : p) via AnnounceJustificationCertificate
//     restricts the model exclusively to worlds where p in E(w, t_sig) and w |= p (eliminating both w1 and w2!).
//  3. In the updated model M|(t_sig : p), (t_sig :_verifier p) AND Modus Ponens consequence
//     ((c_imp * t_sig) :_verifier q) both hold factively at w0, yet unproved tautologies such as
//     tau = ((r -> s) -> r) -> r or (r \/ ~r) are STILL NOT explicitly justified by t_sig or (c_imp * t_sig)
//     (avoiding Hintikka modal logical omniscience K_verifier(tau) == true!).
func VerifyDynamicJustificationAnnouncement() (DynamicJustificationReport, error) {
	tSig := PVar("t_sig")
	cImp := PConst("c_imp")
	p := LPAtom("p")
	q := LPAtom("q")
	r := LPAtom("r")
	unprovedTautology := LPOr(r, LPNot(r))
	derivedTerm := PApp(cImp, tSig)

	baseModel := FittingModel{
		Worlds: []State{
			{ID: "w0_certified", Initial: true, Labels: []string{"p", "q"}},
			{ID: "w1_defeater", Initial: false, Labels: []string{"q"}},        // ~p defeats factive justification at w0!
			{ID: "w2_uncertified", Initial: false, Labels: []string{"p", "q"}}, // p holds, but lacks t_sig in E(w2, t_sig)!
		},
		Agents: []string{"verifier"},
		AgentRelations: []EpistemicEdge{
			{Agent: "verifier", From: "w0_certified", To: "w1_defeater"},
			{Agent: "verifier", From: "w1_defeater", To: "w0_certified"},
			{Agent: "verifier", From: "w0_certified", To: "w2_uncertified"},
			{Agent: "verifier", From: "w2_uncertified", To: "w0_certified"},
		},
		AutoCloseS4: true,
		ConstantSpec: ConstantSpec{
			{Constant: "c_imp", Formula: LPImplies(p, q), AxiomTag: "domain_rule"},
		},
		Evidence: []WorldEvidenceEntry{
			{World: "w0_certified", Agent: "verifier", Term: tSig, Formula: p},
			{World: "w1_defeater", Agent: "verifier", Term: tSig, Formula: p},
		},
	}

	preCheck, err := CheckJustificationLP(
		baseModel,
		NamedLPProperty{Name: "pre_just_p", Formula: LPJustifiedAgent("verifier", tSig, p)},
	)
	if err != nil {
		return DynamicJustificationReport{}, err
	}
	preJustHolds := preCheck.Results[0].HoldsInDesignatedWorld

	updatedModel, err := AnnounceJustificationCertificate(baseModel, "verifier", tSig, p)
	if err != nil {
		return DynamicJustificationReport{}, err
	}

	postCheck, err := CheckJustificationLP(
		updatedModel,
		NamedLPProperty{Name: "post_just_p", Formula: LPJustifiedAgent("verifier", tSig, p)},
		NamedLPProperty{Name: "post_derived_q", Formula: LPJustifiedAgent("verifier", derivedTerm, q)},
		NamedLPProperty{Name: "post_introspect_p", Formula: LPJustifiedAgent("verifier", PCheck(tSig), LPJustifiedAgent("verifier", tSig, p))},
		NamedLPProperty{Name: "modal_omniscient_taut", Formula: LPKnows("verifier", unprovedTautology)},
		NamedLPProperty{Name: "explicit_tsig_not_taut", Formula: LPNot(LPJustifiedAgent("verifier", tSig, unprovedTautology))},
		NamedLPProperty{Name: "explicit_derived_not_taut", Formula: LPNot(LPJustifiedAgent("verifier", derivedTerm, unprovedTautology))},
	)
	if err != nil {
		return DynamicJustificationReport{}, err
	}

	surviving := make([]string, len(updatedModel.Worlds))
	for i, w := range updatedModel.Worlds {
		surviving[i] = w.ID
	}

	postJust := postCheck.Results[0].HoldsInDesignatedWorld
	postDerived := postCheck.Results[1].HoldsInDesignatedWorld && postCheck.Results[2].HoldsInDesignatedWorld
	modalOmni := postCheck.Results[3].HoldsInDesignatedWorld
	explicitBlocksOmni := postCheck.Results[4].HoldsInDesignatedWorld && postCheck.Results[5].HoldsInDesignatedWorld

	verified := !preJustHolds &&
		len(surviving) == 1 &&
		surviving[0] == "w0_certified" &&
		postJust &&
		postDerived &&
		modalOmni &&
		explicitBlocksOmni

	return DynamicJustificationReport{
		InitialWorldCount:                     len(baseModel.Worlds),
		PostAnnouncementWorldCount:            len(updatedModel.Worlds),
		SurvivingWorlds:                       surviving,
		PreAnnouncementJustifiedHolds:         preJustHolds,
		PostAnnouncementJustifiedHolds:        postJust,
		PostAnnouncementDerivedConsequenceOK:  postDerived,
		ModalOmniscientOnUnprovedTautology:    modalOmni,
		ExplicitOmniscienceBlockedOnTautology: explicitBlocksOmni,
		Verified:                              verified,
	}, nil
}

// --- 7. Complete v0.4.0 DEL, BMS Action Model, Bisimulation & LP-PAL Suite ---

// DELSuiteReport aggregates verification results across PAL, Muddy Children, BMS Action Models,
// Epistemic Bisimulation Quotients, and Dynamic Justification Announcements.
type DELSuiteReport struct {
	MooreParadox                    MooreParadoxReport         `json:"moore_paradox"`
	Muddy3_2                        MuddyChildrenReport        `json:"muddy_3_2"`
	Muddy4_3                        MuddyChildrenReport        `json:"muddy_4_3"`
	Muddy4_4                        MuddyChildrenReport        `json:"muddy_4_4"`
	PrivateAnnouncementVerified     bool                       `json:"private_announcement_verified"`
	WiretapAnnouncementVerified     bool                       `json:"wiretap_announcement_verified"`
	BMSFactualPostconditionVerified bool                       `json:"bms_factual_postcondition_verified"`
	BisimulationOriginalWorlds      int                        `json:"bisimulation_original_worlds"`
	BisimulationQuotientWorlds      int                        `json:"bisimulation_quotient_worlds"`
	BisimulationTruthPreserved      bool                       `json:"bisimulation_truth_preserved"`
	BisimulationVerified            bool                       `json:"bisimulation_verified"`
	DynamicJustification            DynamicJustificationReport `json:"dynamic_justification"`
	AllChecksPassed                 bool                       `json:"all_checks_passed"`
}

// VerifyDELAndActionModelSuite runs and verifies the complete v0.4.0 Dynamic Epistemic Logic suite.
func VerifyDELAndActionModelSuite() (DELSuiteReport, error) {
	rep := DELSuiteReport{}

	// 1. Moore's Paradox / Unsuccessful Update
	mooreRep, err := VerifyMooreParadoxPAL()
	if err != nil {
		return rep, err
	}
	rep.MooreParadox = mooreRep

	// 2. Muddy Children (n=3,k=2), (n=4,k=3), and (n=4,k=4)
	mc32, err := SolveMuddyChildrenPAL(3, 2)
	if err != nil {
		return rep, err
	}
	mc43, err := SolveMuddyChildrenPAL(4, 3)
	if err != nil {
		return rep, err
	}
	mc44, err := SolveMuddyChildrenPAL(4, 4)
	if err != nil {
		return rep, err
	}
	rep.Muddy3_2 = mc32
	rep.Muddy4_3 = mc43
	rep.Muddy4_4 = mc44

	// 3. BMS Private Announcement: alice privately learns secret s; bob stays ignorant; alice knows bob is ignorant
	agents3 := []string{"alice", "bob", "eve"}
	baseEp := NewMultiAgentKripkeModel(agents3)
	baseEp.AddWorld("w_s1", "secret")
	baseEp.AddWorld("w_s0")
	baseEp.DesignatedWorld = "w_s1"
	for _, ag := range agents3 {
		baseEp.AddRelation(ag, "w_s1", "w_s0")
	}
	baseEp.CloseS5()

	secret := Atom("secret")
	privAct := BuildPrivateAnnouncementAction(secret, []string{"alice"}, []string{"alice", "bob"})
	privProd, err := ProductUpdateBMS(baseEp, privAct)
	if err != nil {
		return rep, err
	}
	bobIgnorant := And(Not(Knows("bob", secret)), Not(Knows("bob", Not(secret))))
	privSpec := And(
		Knows("alice", secret),
		And(
			bobIgnorant,
			And(
				Knows("alice", bobIgnorant),
				Not(Knows("bob", Knows("alice", secret))),
			),
		),
	)
	privOK, err := EvalDELAt(privProd, privProd.DesignatedWorld, privSpec)
	if err != nil {
		return rep, err
	}
	rep.PrivateAnnouncementVerified = privOK

	// 4. BMS Wiretap Announcement: alice receives secret, eve wiretaps; eve knows alice knows, alice does NOT know eve knows!
	tapAct := BuildWiretapAnnouncementAction(secret, []string{"alice"}, []string{"eve"}, agents3)
	tapProd, err := ProductUpdateBMS(baseEp, tapAct)
	if err != nil {
		return rep, err
	}
	tapSpec := And(
		And(Knows("alice", secret), Knows("eve", secret)),
		And(
			And(Knows("eve", Knows("alice", secret)), Not(Knows("alice", Knows("eve", secret)))),
			And(Knows("eve", Not(Knows("alice", Knows("eve", secret)))), bobIgnorant),
		),
	)
	tapOK, err := EvalDELAt(tapProd, tapProd.DesignatedWorld, tapSpec)
	if err != nil {
		return rep, err
	}
	rep.WiretapAnnouncementVerified = tapOK

	// 5. BMS Factual Postcondition (ontic bit-flip secret := ~secret observed by alice, confused with skip by bob)
	flipAct := EpistemicActionModel{
		Events: []EpistemicActionEvent{
			{
				ID:             "flip_secret",
				Precondition:   DELTop(),
				Postconditions: map[string]EpistemicFormula{"secret": Not(secret)},
			},
			{
				ID:           "skip",
				Precondition: DELTop(),
			},
		},
		DesignatedEvent: "flip_secret",
		Agents:          []string{"alice", "bob"},
		Relations: map[string]map[string][]string{
			"alice": buildPartitionRelation([]string{"flip_secret", "skip"}, [][]string{{"flip_secret"}, {"skip"}}),
			"bob":   buildPartitionRelation([]string{"flip_secret", "skip"}, [][]string{{"flip_secret", "skip"}}),
		},
	}
	// Apply ontic flip after alice already knew secret (in privProd): at w_s1@private_announce@flip_secret,
	// secret is now FALSE, alice knows ~secret (Wait: alice didn't know secret before in baseEp, she DID in privProd!)
	flippedModel, err := ProductUpdateBMS(privProd, flipAct)
	if err != nil {
		return rep, err
	}
	flipSpec := And(
		Not(secret),
		And(Knows("alice", Not(secret)), bobIgnorant),
	)
	flipOK, err := EvalDELAt(flippedModel, flippedModel.DesignatedWorld, flipSpec)
	if err != nil {
		return rep, err
	}
	rep.BMSFactualPostconditionVerified = flipOK

	// 6. Epistemic Bisimulation & Partition-Refinement Quotient:
	//    Construct a 6-world 2-agent model with 3 pairs of bisimilar clone worlds -> shrinks to 2 quotient states!
	dupModel := NewMultiAgentKripkeModel([]string{"alice", "bob"})
	dupModel.AddWorld("w_p_a", "p")
	dupModel.AddWorld("w_p_b", "p")
	dupModel.AddWorld("w_p_c", "p")
	dupModel.AddWorld("w_np_a")
	dupModel.AddWorld("w_np_b")
	dupModel.AddWorld("w_np_c")
	dupModel.DesignatedWorld = "w_p_a"
	// Alice confuses every world with every world; Bob distinguishes {p-worlds} from {~p-worlds}
	for _, u := range dupModel.Worlds {
		for _, v := range dupModel.Worlds {
			dupModel.AddRelation("alice", u, v)
		}
	}
	pGroup := []string{"w_p_a", "w_p_b", "w_p_c"}
	npGroup := []string{"w_np_a", "w_np_b", "w_np_c"}
	for _, u := range pGroup {
		for _, v := range pGroup {
			dupModel.AddRelation("bob", u, v)
		}
	}
	for _, u := range npGroup {
		for _, v := range npGroup {
			dupModel.AddRelation("bob", u, v)
		}
	}

	quotModel, classOf, err := BisimulationQuotient(dupModel)
	if err != nil {
		return rep, err
	}
	rep.BisimulationOriginalWorlds = len(dupModel.Worlds)
	rep.BisimulationQuotientWorlds = len(quotModel.Worlds)

	bisimRep, err := CheckPointedBisimulation(dupModel, "w_p_a", quotModel, classOf["w_p_a"])
	if err != nil {
		return rep, err
	}

	// Check truth preservation across PAL, EveryoneKnows, and CommonKnowledge formulas at every world!
	pAt := Atom("p")
	testFormulas := []EpistemicFormula{
		pAt,
		Knows("bob", pAt),
		Not(Knows("alice", pAt)),
		Possible("alice", Not(pAt)),
		EveryoneKnows([]string{"alice", "bob"}, Or(pAt, Not(pAt))),
		Not(CommonKnowledge([]string{"alice", "bob"}, pAt)),
		AfterPublicAnnouncement(pAt, CommonKnowledge([]string{"alice", "bob"}, pAt)),
		CanAnnounce(pAt, CommonKnowledge([]string{"alice", "bob"}, Knows("alice", pAt))),
	}
	truthPreserved := true
	for _, tf := range testFormulas {
		for _, w := range dupModel.Worlds {
			vOrig, err1 := EvalDELAt(dupModel, w, tf)
			vQuot, err2 := EvalDELAt(quotModel, classOf[w], tf)
			if err1 != nil || err2 != nil || vOrig != vQuot {
				truthPreserved = false
				break
			}
		}
		if !truthPreserved {
			break
		}
	}
	rep.BisimulationTruthPreserved = truthPreserved
	rep.BisimulationVerified = bisimRep.Bisimilar &&
		rep.BisimulationOriginalWorlds == 6 &&
		rep.BisimulationQuotientWorlds == 2 &&
		truthPreserved

	// 7. Dynamic Justification Announcement (LP + PAL)
	dynJustRep, err := VerifyDynamicJustificationAnnouncement()
	if err != nil {
		return rep, err
	}
	rep.DynamicJustification = dynJustRep

	rep.AllChecksPassed = rep.MooreParadox.UnsuccessfulUpdateVerified &&
		rep.Muddy3_2.Solved &&
		rep.Muddy4_3.Solved &&
		rep.Muddy4_4.Solved &&
		rep.PrivateAnnouncementVerified &&
		rep.WiretapAnnouncementVerified &&
		rep.BMSFactualPostconditionVerified &&
		rep.BisimulationVerified &&
		rep.DynamicJustification.Verified

	return rep, nil
}
