package sessiontype

import (
	"fmt"
	"sort"
	"strings"
)

// LinearOp identifies a connective in Jean-Yves Girard's (1987) Intuitionistic Linear Logic (ILL).
type LinearOp string

const (
	OpAtom   LinearOp = "atom"   // Atomic linear proposition A
	OpOne    LinearOp = "one"    // Multiplicative unit 1 (empty linear context / terminated channel)
	OpTop    LinearOp = "top"    // Additive truth Top
	OpZero   LinearOp = "zero"   // Additive falsehood 0
	OpTensor LinearOp = "tensor" // Multiplicative conjunction A * B (simultaneous resources)
	OpLolli  LinearOp = "lolli"  // Linear implication A -o B (consumes one A, produces one B)
	OpWith   LinearOp = "with"   // Additive conjunction A & B (external choice, shared linear context)
	OpPlus   LinearOp = "plus"   // Additive disjunction A + B (internal choice)
	OpBang   LinearOp = "bang"   // Exponential modality !A (explicitly promoted unrestricted fact)
)

// LinearProp represents a formula in Intuitionistic Linear Logic (ILL).
type LinearProp struct {
	Op    LinearOp    `json:"op"`
	Atom  string      `json:"atom,omitempty"`
	Left  *LinearProp `json:"left,omitempty"`
	Right *LinearProp `json:"right,omitempty"`
}

// Constructors for Girard Intuitionistic Linear Logic propositions.
func LinearAtom(name string) LinearProp        { return LinearProp{Op: OpAtom, Atom: strings.TrimSpace(name)} }
func LinearOne() LinearProp                    { return LinearProp{Op: OpOne} }
func LinearTop() LinearProp                    { return LinearProp{Op: OpTop} }
func LinearZero() LinearProp                   { return LinearProp{Op: OpZero} }
func LinearTensor(a, b LinearProp) LinearProp  { return LinearProp{Op: OpTensor, Left: &a, Right: &b} }
func LinearLolli(a, b LinearProp) LinearProp   { return LinearProp{Op: OpLolli, Left: &a, Right: &b} }
func LinearWith(a, b LinearProp) LinearProp    { return LinearProp{Op: OpWith, Left: &a, Right: &b} }
func LinearPlus(a, b LinearProp) LinearProp    { return LinearProp{Op: OpPlus, Left: &a, Right: &b} }
func LinearBang(a LinearProp) LinearProp       { return LinearProp{Op: OpBang, Left: &a} }

// String formats a LinearProp in canonical linear-logic notation.
func (p LinearProp) String() string {
	switch p.Op {
	case OpAtom:
		return p.Atom
	case OpOne:
		return "1"
	case OpTop:
		return "Top"
	case OpZero:
		return "0"
	case OpTensor:
		return fmt.Sprintf("(%s * %s)", p.Left.String(), p.Right.String())
	case OpLolli:
		return fmt.Sprintf("(%s -o %s)", p.Left.String(), p.Right.String())
	case OpWith:
		return fmt.Sprintf("(%s & %s)", p.Left.String(), p.Right.String())
	case OpPlus:
		return fmt.Sprintf("(%s + %s)", p.Left.String(), p.Right.String())
	case OpBang:
		return fmt.Sprintf("!%s", p.Left.String())
	default:
		return "?"
	}
}

// Equal checks exact syntactic equality of two LinearProp formulas.
func (p LinearProp) Equal(other LinearProp) bool {
	if p.Op != other.Op {
		return false
	}
	switch p.Op {
	case OpAtom:
		return p.Atom == other.Atom
	case OpOne, OpTop, OpZero:
		return true
	case OpBang:
		return p.Left != nil && other.Left != nil && p.Left.Equal(*other.Left)
	default:
		return p.Left != nil && other.Left != nil && p.Right != nil && other.Right != nil &&
			p.Left.Equal(*other.Left) && p.Right.Equal(*other.Right)
	}
}

// ProofNode represents a verified inference step in a dyadic Girard ILL proof tree (Gamma ; Delta |- Goal).
type ProofNode struct {
	Rule         string       `json:"rule"`
	Unrestricted []string     `json:"unrestricted,omitempty"`
	LinearCtx    []string     `json:"linear_ctx"`
	Goal         string       `json:"goal"`
	Premises     []*ProofNode `json:"premises,omitempty"`
}

// LinearSequentRequest specifies a dyadic sequent Gamma ; Delta |- Goal.
type LinearSequentRequest struct {
	Unrestricted []LinearProp `json:"unrestricted,omitempty"` // Persistent context Gamma
	Linear       []LinearProp `json:"linear"`                 // Strict linear multiset Delta
	Goal         LinearProp   `json:"goal"`                   // Succedent C
	MaxCopyDepth int          `json:"max_copy_depth,omitempty"`
}

// LinearSequentResult reports Girard ILL provability, the constructive proof tree when valid,
// and structural violation diagnostics (Weakening resource leak vs. Contraction double-spend) when invalid.
type LinearSequentResult struct {
	Provable             bool       `json:"provable"`
	Proof                *ProofNode `json:"proof,omitempty"`
	ViolationKind        string     `json:"violation_kind,omitempty"` // "", "weakening_resource_leak", "contraction_double_spend", "logically_invalid"
	ViolationExplanation string     `json:"violation_explanation,omitempty"`
}

type illMode int

const (
	modeStrictLinear illMode = iota // Exact Girard ILL: NO Weakening, NO Contraction on Delta
	modeAffineAllowWeakening        // Affine Logic: Weakening allowed (detects leaked linear resources)
	modeRelevantAllowContraction    // Relevant Logic: Contraction allowed (detects double-spent resources)
)

func formatPropSlice(ps []LinearProp) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.String()
	}
	return out
}

func sequentKey(gamma, delta []LinearProp, goal LinearProp, copyLeft int, mode illMode) string {
	gStrs := formatPropSlice(gamma)
	sort.Strings(gStrs)
	dStrs := formatPropSlice(delta)
	sort.Strings(dStrs)
	return fmt.Sprintf("m=%d|c=%d|G=[%s]|D=[%s]|-%s",
		mode, copyLeft, strings.Join(gStrs, ","), strings.Join(dStrs, ","), goal.String())
}

func removeAt(slice []LinearProp, idx int) []LinearProp {
	out := make([]LinearProp, 0, len(slice)-1)
	out = append(out, slice[:idx]...)
	out = append(out, slice[idx+1:]...)
	return out
}

// generatePartitions enumerates all 2^k ways to split multiset delta into disjoint sub-multisets (d1, d2).
func generatePartitions(delta []LinearProp) [][2][]LinearProp {
	k := len(delta)
	total := 1 << k
	out := make([][2][]LinearProp, 0, total)
	for mask := 0; mask < total; mask++ {
		var d1, d2 []LinearProp
		for i := 0; i < k; i++ {
			if (mask & (1 << i)) != 0 {
				d1 = append(d1, delta[i])
			} else {
				d2 = append(d2, delta[i])
			}
		}
		out = append(out, [2][]LinearProp{d1, d2})
	}
	return out
}

type illSearcher struct {
	mode     illMode
	visiting map[string]bool
	failed   map[string]bool
}

func (s *illSearcher) search(gamma, delta []LinearProp, goal LinearProp, copyBudget int) (*ProofNode, bool) {
	if len(delta) > 14 {
		return nil, false
	}
	key := sequentKey(gamma, delta, goal, copyBudget, s.mode)
	if s.failed[key] || s.visiting[key] {
		return nil, false
	}
	s.visiting[key] = true
	defer func() { delete(s.visiting, key) }()

	mkNode := func(rule string, premises ...*ProofNode) *ProofNode {
		return &ProofNode{
			Rule:         rule,
			Unrestricted: formatPropSlice(gamma),
			LinearCtx:    formatPropSlice(delta),
			Goal:         goal.String(),
			Premises:     premises,
		}
	}

	// 1. Async / Invertible Left & Right Rules (preserve exact provability)
	// 0L: Ex falso quodlibet (consumes arbitrary linear context)
	for _, p := range delta {
		if p.Op == OpZero {
			return mkNode("0L"), true
		}
	}
	// TopR: Additive truth succeeds for any linear context
	if goal.Op == OpTop {
		return mkNode("TopR"), true
	}
	// 1L: Eliminate multiplicative unit 1 from linear context
	for i, p := range delta {
		if p.Op == OpOne {
			sub, ok := s.search(gamma, removeAt(delta, i), goal, copyBudget)
			if !ok {
				s.failed[key] = true
				return nil, false
			}
			return mkNode("1L", sub), true
		}
	}
	// TensorL: Decompose (A * B) in Delta into A, B
	for i, p := range delta {
		if p.Op == OpTensor {
			nextDelta := append(removeAt(delta, i), *p.Left, *p.Right)
			sub, ok := s.search(gamma, nextDelta, goal, copyBudget)
			if !ok {
				s.failed[key] = true
				return nil, false
			}
			return mkNode("*L", sub), true
		}
	}
	// !L: Move !A from linear context Delta into unrestricted context Gamma
	for i, p := range delta {
		if p.Op == OpBang {
			alreadyInGamma := false
			for _, g := range gamma {
				if g.Equal(*p.Left) {
					alreadyInGamma = true
					break
				}
			}
			nextGamma := gamma
			if !alreadyInGamma {
				nextGamma = append(append([]LinearProp(nil), gamma...), *p.Left)
			}
			sub, ok := s.search(nextGamma, removeAt(delta, i), goal, copyBudget)
			if !ok {
				s.failed[key] = true
				return nil, false
			}
			return mkNode("!L", sub), true
		}
	}
	// +L: Additive disjunction in Delta must hold in BOTH branches with identical remaining Delta
	for i, p := range delta {
		if p.Op == OpPlus {
			rem := removeAt(delta, i)
			dLeft := append(append([]LinearProp(nil), rem...), *p.Left)
			dRight := append(append([]LinearProp(nil), rem...), *p.Right)
			sub1, ok1 := s.search(gamma, dLeft, goal, copyBudget)
			if !ok1 {
				s.failed[key] = true
				return nil, false
			}
			sub2, ok2 := s.search(gamma, dRight, goal, copyBudget)
			if !ok2 {
				s.failed[key] = true
				return nil, false
			}
			return mkNode("+L", sub1, sub2), true
		}
	}
	// -oR: Goal (A -o B) introduces A into linear context Delta
	if goal.Op == OpLolli {
		nextDelta := append(append([]LinearProp(nil), delta...), *goal.Left)
		sub, ok := s.search(gamma, nextDelta, *goal.Right, copyBudget)
		if !ok {
			s.failed[key] = true
			return nil, false
		}
		return mkNode("-oR", sub), true
	}
	// &R: Goal (A & B) shares the exact same linear context Delta across both branches
	if goal.Op == OpWith {
		sub1, ok1 := s.search(gamma, delta, *goal.Left, copyBudget)
		if !ok1 {
			s.failed[key] = true
			return nil, false
		}
		sub2, ok2 := s.search(gamma, delta, *goal.Right, copyBudget)
		if !ok2 {
			s.failed[key] = true
			return nil, false
		}
		return mkNode("&R", sub1, sub2), true
	}

	// 2. Synchronous / Non-Invertible Right Rules
	// Identity (Id): Strict ILL requires len(delta) == 1 (or >= 1 in Affine weakening mode)
	if goal.Op == OpAtom {
		if s.mode == modeAffineAllowWeakening {
			for _, p := range delta {
				if p.Equal(goal) {
					return mkNode("Id(Affine)"), true
				}
			}
			for _, g := range gamma {
				if g.Equal(goal) {
					return mkNode("Id(!Gamma)"), true
				}
			}
		} else {
			if len(delta) == 1 && delta[0].Equal(goal) {
				return mkNode("Id"), true
			}
			if len(delta) == 0 {
				for _, g := range gamma {
					if g.Equal(goal) {
						return mkNode("Copy+Id"), true
					}
				}
			}
		}
	}

	// 1R: Multiplicative unit 1 succeeds iff Delta is empty (or any Delta in Affine mode)
	if goal.Op == OpOne {
		if len(delta) == 0 || s.mode == modeAffineAllowWeakening {
			return mkNode("1R"), true
		}
	}

	// !R (Promotion): Gamma ; empty |- !A iff Gamma ; empty |- A
	if goal.Op == OpBang {
		if len(delta) == 0 || s.mode == modeAffineAllowWeakening {
			var emptyDelta []LinearProp
			if sub, ok := s.search(gamma, emptyDelta, *goal.Left, copyBudget); ok {
				return mkNode("!R", sub), true
			}
		}
	}

	// *R: Multiplicative conjunction splits Delta into disjoint Delta_1 uplus Delta_2
	if goal.Op == OpTensor {
		for _, part := range generatePartitions(delta) {
			if sub1, ok1 := s.search(gamma, part[0], *goal.Left, copyBudget); ok1 {
				if sub2, ok2 := s.search(gamma, part[1], *goal.Right, copyBudget); ok2 {
					return mkNode("*R", sub1, sub2), true
				}
			}
		}
	}

	// +R1 / +R2: Internal choice
	if goal.Op == OpPlus {
		if sub, ok := s.search(gamma, delta, *goal.Left, copyBudget); ok {
			return mkNode("+R1", sub), true
		}
		if sub, ok := s.search(gamma, delta, *goal.Right, copyBudget); ok {
			return mkNode("+R2", sub), true
		}
	}

	// 3. Synchronous Left Rules on Delta
	for i, p := range delta {
		rem := removeAt(delta, i)
		switch p.Op {
		case OpLolli:
			// -oL: Split rem = d1 uplus d2; prove Gamma ; d1 |- A and Gamma ; d2, B |- Goal
			for _, part := range generatePartitions(rem) {
				if sub1, ok1 := s.search(gamma, part[0], *p.Left, copyBudget); ok1 {
					d2WithB := append(append([]LinearProp(nil), part[1]...), *p.Right)
					if sub2, ok2 := s.search(gamma, d2WithB, goal, copyBudget); ok2 {
						return mkNode("-oL", sub1, sub2), true
					}
				}
			}
		case OpWith:
			// &L1 / &L2: Project either A or B from (A & B)
			d1 := append(append([]LinearProp(nil), rem...), *p.Left)
			if sub, ok := s.search(gamma, d1, goal, copyBudget); ok {
				return mkNode("&L1", sub), true
			}
			d2 := append(append([]LinearProp(nil), rem...), *p.Right)
			if sub, ok := s.search(gamma, d2, goal, copyBudget); ok {
				return mkNode("&L2", sub), true
			}
		}
	}

	// 4. Unrestricted Copy / Dereliction from Gamma (when !A was promoted into Gamma)
	if copyBudget > 0 && len(gamma) > 0 {
		for _, g := range gamma {
			nextDelta := append(append([]LinearProp(nil), delta...), g)
			if sub, ok := s.search(gamma, nextDelta, goal, copyBudget-1); ok {
				return mkNode("Copy(!)", sub), true
			}
		}
	}

	// 5. Relevant-mode Contraction probe (used ONLY during failure diagnosis to detect double-spends!)
	if s.mode == modeRelevantAllowContraction && copyBudget > 0 {
		for _, p := range delta {
			dupDelta := append(append([]LinearProp(nil), delta...), p)
			if sub, ok := s.search(gamma, dupDelta, goal, copyBudget-1); ok {
				return mkNode("ContractionProbe", sub), true
			}
		}
	}

	s.failed[key] = true
	return nil, false
}

// ProveLinearSequent decides Girard Intuitionistic Linear Logic (ILL) sequent validity
// (Gamma ; Delta |- Goal) with strict resource accounting (forbidding both structural
// Weakening and Contraction on Delta) and diagnoses structural violations when unprovable.
func ProveLinearSequent(req LinearSequentRequest) LinearSequentResult {
	budget := req.MaxCopyDepth
	if budget <= 0 {
		budget = 3
	}
	strict := &illSearcher{
		mode:     modeStrictLinear,
		visiting: make(map[string]bool),
		failed:   make(map[string]bool),
	}
	if proof, ok := strict.search(req.Unrestricted, req.Linear, req.Goal, budget); ok {
		return LinearSequentResult{
			Provable: true,
			Proof:    proof,
		}
	}

	// Diagnose WHY strict Girard ILL rejected the sequent:
	affine := &illSearcher{
		mode:     modeAffineAllowWeakening,
		visiting: make(map[string]bool),
		failed:   make(map[string]bool),
	}
	if _, okWeak := affine.search(req.Unrestricted, req.Linear, req.Goal, budget); okWeak {
		return LinearSequentResult{
			Provable:      false,
			ViolationKind: "weakening_resource_leak",
			ViolationExplanation: "Sequent requires structural Weakening (unused linear resource left unconsumed in Delta); " +
				"Girard ILL forbids silently dropping linear obligations without explicit consumption or compensation.",
		}
	}

	relevant := &illSearcher{
		mode:     modeRelevantAllowContraction,
		visiting: make(map[string]bool),
		failed:   make(map[string]bool),
	}
	if _, okContract := relevant.search(req.Unrestricted, req.Linear, req.Goal, 2); okContract {
		return LinearSequentResult{
			Provable:      false,
			ViolationKind: "contraction_double_spend",
			ViolationExplanation: "Sequent requires structural Contraction (duplicating a single linear resource in Delta); " +
				"Girard ILL forbids spending a non-exponential linear capability more than once.",
		}
	}

	return LinearSequentResult{
		Provable:             false,
		ViolationKind:        "logically_invalid",
		ViolationExplanation: "Sequent is not derivable in Intuitionistic Linear Logic.",
	}
}

// GlobalKind identifies a node in a Multiparty Global Session Type (Honda-Yoshida-Carbone 2008).
type GlobalKind string

const (
	GlobalEnd     GlobalKind = "end"
	GlobalMessage GlobalKind = "message" // From -> To : Label<Payload>.Next
	GlobalChoice  GlobalKind = "choice"  // From -> To : {l_i: G_i}
)

// GlobalType represents a branching multiparty global protocol choreography.
type GlobalType struct {
	Kind     GlobalKind             `json:"kind"`
	From     string                 `json:"from,omitempty"`
	To       string                 `json:"to,omitempty"`
	Label    string                 `json:"label,omitempty"`
	Payload  string                 `json:"payload,omitempty"`
	Next     *GlobalType            `json:"next,omitempty"`
	Branches map[string]*GlobalType `json:"branches,omitempty"`
}

// MultipartyVerificationReport summarizes global-to-local projection, Honda-Yoshida-Carbone
// branch mergeability, and synchronous multiparty deadlock-freedom exploration.
type MultipartyVerificationReport struct {
	Roles               []string                `json:"roles"`
	LocalProjections    map[string]*SessionType `json:"local_projections"`
	Projectable         bool                    `json:"projectable"`
	DeadlockFree        bool                    `json:"deadlock_free"`
	ReachableStates     int                     `json:"reachable_states"`
	TerminalStates      int                     `json:"terminal_states"`
	DeadlockedStateDesc string                  `json:"deadlocked_state_desc,omitempty"`
}

func collectGlobalRoles(g *GlobalType, roles map[string]bool) error {
	if g == nil || g.Kind == GlobalEnd {
		return nil
	}
	if g.From == "" || g.To == "" || g.From == g.To {
		return ErrInvalidChoreography
	}
	roles[g.From] = true
	roles[g.To] = true
	switch g.Kind {
	case GlobalMessage:
		if g.Label == "" {
			return ErrInvalidChoreography
		}
		return collectGlobalRoles(g.Next, roles)
	case GlobalChoice:
		if len(g.Branches) == 0 {
			return ErrInvalidChoreography
		}
		for lbl, sub := range g.Branches {
			if lbl == "" || sub == nil {
				return ErrInvalidChoreography
			}
			if err := collectGlobalRoles(sub, roles); err != nil {
				return err
			}
		}
		return nil
	default:
		return ErrInvalidChoreography
	}
}

func equalWithPeers(a, b *SessionType) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind || a.Peer != b.Peer || a.Label != b.Label || a.Payload != b.Payload {
		return false
	}
	if a.Kind == KindEnd {
		return true
	}
	if a.Kind == KindSend || a.Kind == KindRecv {
		return equalWithPeers(a.Next, b.Next)
	}
	if len(a.Branches) != len(b.Branches) {
		return false
	}
	for k, va := range a.Branches {
		vb, ok := b.Branches[k]
		if !ok || !equalWithPeers(va, vb) {
			return false
		}
	}
	return true
}

// mergeLocalTypes implements Honda-Yoshida-Carbone (2008) projection mergeability (T1 cup T2)
// for a third role R not directly participating in a binary choice From -> To.
// R's local projections across branches are mergeable iff they are identical OR both are
// external branches (&) from the same peer whose overlapping labels recursively merge!
func mergeLocalTypes(a, b *SessionType) (*SessionType, bool) {
	if equalWithPeers(a, b) {
		return a, true
	}
	if a != nil && b != nil && a.Kind == KindBranch && b.Kind == KindBranch && a.Peer == b.Peer {
		merged := make(map[string]*SessionType, len(a.Branches)+len(b.Branches))
		for k, va := range a.Branches {
			merged[k] = va
		}
		for k, vb := range b.Branches {
			if va, exists := merged[k]; exists {
				m, ok := mergeLocalTypes(va, vb)
				if !ok {
					return nil, false
				}
				merged[k] = m
			} else {
				merged[k] = vb
			}
		}
		return Branch(a.Peer, merged), true
	}
	return nil, false
}

// ProjectGlobalType projects a branching multiparty GlobalType onto participant role's local SessionType,
// enforcing Honda-Yoshida-Carbone mergeability to reject choice-blindness bugs statically.
func ProjectGlobalType(g *GlobalType, role string) (*SessionType, error) {
	if g == nil || g.Kind == GlobalEnd {
		return End(), nil
	}
	switch g.Kind {
	case GlobalMessage:
		cont, err := ProjectGlobalType(g.Next, role)
		if err != nil {
			return nil, err
		}
		if role == g.From {
			return Send(g.To, g.Label, g.Payload, cont), nil
		}
		if role == g.To {
			return Recv(g.From, g.Label, g.Payload, cont), nil
		}
		return cont, nil

	case GlobalChoice:
		var keys []string
		for k := range g.Branches {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if role == g.From {
			br := make(map[string]*SessionType, len(keys))
			for _, k := range keys {
				sub, err := ProjectGlobalType(g.Branches[k], role)
				if err != nil {
					return nil, err
				}
				br[k] = sub
			}
			return Select(g.To, br), nil
		}
		if role == g.To {
			br := make(map[string]*SessionType, len(keys))
			for _, k := range keys {
				sub, err := ProjectGlobalType(g.Branches[k], role)
				if err != nil {
					return nil, err
				}
				br[k] = sub
			}
			return Branch(g.From, br), nil
		}
		// Third-party role: project all branches and require HYC mergeability!
		var acc *SessionType
		for i, k := range keys {
			sub, err := ProjectGlobalType(g.Branches[k], role)
			if err != nil {
				return nil, err
			}
			if i == 0 {
				acc = sub
			} else {
				merged, ok := mergeLocalTypes(acc, sub)
				if !ok {
					return nil, fmt.Errorf("%w: unmergeable choice projection for role %q across branch %q", ErrInvalidChoreography, role, k)
				}
				acc = merged
			}
		}
		return acc, nil

	default:
		return nil, ErrInvalidChoreography
	}
}

// VerifyMultipartyLocalSystem executes synchronous multiparty state-space exploration over
// arbitrary local SessionTypes map[role]*SessionType to verify global progress & deadlock-freedom.
func VerifyMultipartyLocalSystem(locals map[string]*SessionType) MultipartyVerificationReport {
	var roles []string
	for r := range locals {
		roles = append(roles, r)
	}
	sort.Strings(roles)

	stateKey := func(cfg map[string]*SessionType) string {
		var parts []string
		for _, r := range roles {
			st := cfg[r]
			p := "end"
			if st != nil && st.Kind != KindEnd {
				p = st.Peer + ":" + st.Format()
			}
			parts = append(parts, r+"="+p)
		}
		return strings.Join(parts, "||")
	}

	initCfg := make(map[string]*SessionType, len(locals))
	for r, s := range locals {
		if s == nil {
			initCfg[r] = End()
		} else {
			initCfg[r] = s
		}
	}

	visited := map[string]bool{stateKey(initCfg): true}
	queue := []map[string]*SessionType{initCfg}
	terminal := 0

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		allEnd := true
		for _, r := range roles {
			if cur[r] != nil && cur[r].Kind != KindEnd {
				allEnd = false
				break
			}
		}
		if allEnd {
			terminal++
			continue
		}

		progressed := false
		for _, p := range roles {
			sp := cur[p]
			if sp == nil || sp.Kind == KindEnd {
				continue
			}
			q := sp.Peer
			sq, ok := cur[q]
			if !ok || sq == nil {
				continue
			}
			// Case 1: p sends !lbl<payload>.next to q, and q receives ?lbl<payload>.next from p
			if sp.Kind == KindSend && sq.Kind == KindRecv && sq.Peer == p && sp.Label == sq.Label && sp.Payload == sq.Payload {
				progressed = true
				nextCfg := make(map[string]*SessionType, len(cur))
				for k, v := range cur {
					nextCfg[k] = v
				}
				nextCfg[p] = sp.Next
				nextCfg[q] = sq.Next
				kStr := stateKey(nextCfg)
				if !visited[kStr] {
					visited[kStr] = true
					queue = append(queue, nextCfg)
				}
			}
			// Case 2: p selects +{l_i: S_i} to q, and q branches &{l_j: T_j} from p (every selected label l_i must be handled by q!)
			if sp.Kind == KindSelect && sq.Kind == KindBranch && sq.Peer == p && len(sp.Branches) > 0 {
				allLabelsSupported := true
				for lbl := range sp.Branches {
					if _, has := sq.Branches[lbl]; !has {
						allLabelsSupported = false
						break
					}
				}
				if allLabelsSupported {
					progressed = true
					for lbl, nextP := range sp.Branches {
						nextCfg := make(map[string]*SessionType, len(cur))
						for k, v := range cur {
							nextCfg[k] = v
						}
						nextCfg[p] = nextP
						nextCfg[q] = sq.Branches[lbl]
						kStr := stateKey(nextCfg)
						if !visited[kStr] {
							visited[kStr] = true
							queue = append(queue, nextCfg)
						}
					}
				}
			}
		}

		if !progressed {
			return MultipartyVerificationReport{
				Roles:               roles,
				LocalProjections:    locals,
				Projectable:         true,
				DeadlockFree:        false,
				ReachableStates:     len(visited),
				TerminalStates:      terminal,
				DeadlockedStateDesc: stateKey(cur),
			}
		}
	}

	return MultipartyVerificationReport{
		Roles:            roles,
		LocalProjections: locals,
		Projectable:      true,
		DeadlockFree:     true,
		ReachableStates:  len(visited),
		TerminalStates:   terminal,
	}
}

// VerifyMultipartyChoreography projects a branching multiparty GlobalType onto all roles
// and verifies synchronous multiparty progress and deadlock-freedom.
func VerifyMultipartyChoreography(g *GlobalType) (MultipartyVerificationReport, error) {
	roleSet := make(map[string]bool)
	if err := collectGlobalRoles(g, roleSet); err != nil {
		return MultipartyVerificationReport{}, err
	}
	var roles []string
	for r := range roleSet {
		roles = append(roles, r)
	}
	sort.Strings(roles)

	locals := make(map[string]*SessionType, len(roles))
	for _, r := range roles {
		proj, err := ProjectGlobalType(g, r)
		if err != nil {
			return MultipartyVerificationReport{Roles: roles, Projectable: false}, err
		}
		locals[r] = proj
	}
	return VerifyMultipartyLocalSystem(locals), nil
}

// BuildThreePartyEscrowSagaChoreography constructs a canonical 3-party Buyer-Seller-EscrowBank
// branching settlement saga choreography exercising Honda-Yoshida-Carbone third-role branch mergeability.
func BuildThreePartyEscrowSagaChoreography() *GlobalType {
	return &GlobalType{
		Kind:    GlobalMessage,
		From:    "Buyer",
		To:      "EscrowBank",
		Label:   "LockFunds",
		Payload: "EscrowToken",
		Next: &GlobalType{
			Kind: GlobalChoice,
			From: "EscrowBank",
			To:   "Buyer",
			Branches: map[string]*GlobalType{
				"FundsLocked": {
					Kind: GlobalChoice,
					From: "EscrowBank",
					To:   "Seller",
					Branches: map[string]*GlobalType{
						"Ready": {
							Kind:    GlobalMessage,
							From:    "Seller",
							To:      "Buyer",
							Label:   "DeliverAsset",
							Payload: "AssetTitle",
							Next:    &GlobalType{Kind: GlobalEnd},
						},
					},
				},
				"InsufficientCollateral": {
					Kind: GlobalChoice,
					From: "EscrowBank",
					To:   "Seller",
					Branches: map[string]*GlobalType{
						"Aborted": {Kind: GlobalEnd},
					},
				},
			},
		},
	}
}
