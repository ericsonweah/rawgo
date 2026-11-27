package petri

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

// Version identifies the release version of the petri primitive.
const Version = "v0.2.0"

// OmegaInfinity is the sentinel integer representation (-1) for unbounded \omega token counts.
const OmegaInfinity = -1

var (
	// ErrNilPetriNet is returned when a nil *Net is supplied to a verification routine.
	ErrNilPetriNet = errors.New("petri: nil Petri net")
	// ErrNonMonotonicInhibitorNet is returned when running Karp-Miller coverability on a net with inhibitor arcs.
	ErrNonMonotonicInhibitorNet = errors.New("petri: Karp-Miller coverability requires monotonic VASS/Petri net without inhibitor arcs")
	// ErrKarpMillerNodeLimit is returned if a Karp-Miller coverability tree exceeds the safety node cap.
	ErrKarpMillerNodeLimit = errors.New("petri: Karp-Miller coverability tree exceeded safety node limit")
)

// ============================================================================
// 1. Karp-Miller \omega-Coverability Tree for Unbounded Petri Nets / VASS
// ============================================================================

// OmegaVal represents an extended token count in N U {\omega} for Karp-Miller VASS coverability analysis.
type OmegaVal struct {
	Tokens  int  `json:"tokens"`
	IsOmega bool `json:"is_omega"`
}

// FiniteOmegaVal constructs a finite token count k >= 0 in N U {\omega}.
func FiniteOmegaVal(tokens int) OmegaVal {
	if tokens < 0 {
		return Omega()
	}
	return OmegaVal{Tokens: tokens, IsOmega: false}
}

// Omega constructs the unbounded \omega value (IsOmega: true, Tokens: OmegaInfinity).
func Omega() OmegaVal {
	return OmegaVal{Tokens: OmegaInfinity, IsOmega: true}
}

// String formats an OmegaVal as "w" (omega) or its decimal integer value.
func (v OmegaVal) String() string {
	if v.IsOmega || v.Tokens == OmegaInfinity {
		return "w"
	}
	return fmt.Sprintf("%d", v.Tokens)
}

func (v OmegaVal) normalized() OmegaVal {
	if v.IsOmega || v.Tokens < 0 {
		return Omega()
	}
	return FiniteOmegaVal(v.Tokens)
}

// Equal reports whether two OmegaVals represent the exact same element of N U {\omega}.
func (v OmegaVal) Equal(other OmegaVal) bool {
	a := v.normalized()
	b := other.normalized()
	if a.IsOmega != b.IsOmega {
		return false
	}
	if a.IsOmega {
		return true
	}
	return a.Tokens == b.Tokens
}

// GreaterOrEqual reports whether v >= other in the standard order on N U {\omega}.
func (v OmegaVal) GreaterOrEqual(other OmegaVal) bool {
	a := v.normalized()
	b := other.normalized()
	if a.IsOmega {
		return true
	}
	if b.IsOmega {
		return false
	}
	return a.Tokens >= b.Tokens
}

// StrictlyGreater reports whether v > other in N U {\omega}.
func (v OmegaVal) StrictlyGreater(other OmegaVal) bool {
	return v.GreaterOrEqual(other) && !v.Equal(other)
}

// OmegaMarking maps place IDs to extended token counts in (N U {\omega})^P.
type OmegaMarking map[string]OmegaVal

// Clone returns a deep copy of an OmegaMarking.
func (m OmegaMarking) Clone() OmegaMarking {
	cp := make(OmegaMarking, len(m))
	for k, v := range m {
		cp[k] = v.normalized()
	}
	return cp
}

// CanonicalKey returns a deterministic string encoding of m over placeOrder.
func (m OmegaMarking) CanonicalKey(placeOrder []string) string {
	var b strings.Builder
	for i, p := range placeOrder {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%s", p, m[p].String())
	}
	return b.String()
}

// Equal reports whether m and other have identical extended token values across placeOrder.
func (m OmegaMarking) Equal(other OmegaMarking, placeOrder []string) bool {
	for _, p := range placeOrder {
		if !m[p].Equal(other[p]) {
			return false
		}
	}
	return true
}

// CoversTarget reports whether m >= target componentwise (i.e. m[p] == \omega or m[p].Tokens >= target[p]).
func (m OmegaMarking) CoversTarget(target Marking) bool {
	for p, req := range target {
		if req <= 0 {
			continue
		}
		v, ok := m[p]
		if !ok {
			return false
		}
		nv := v.normalized()
		if !nv.IsOmega && nv.Tokens < req {
			return false
		}
	}
	return true
}

// vassDominatesOrEqual checks VASS dominance m >= anc:
//   - On finite-capacity places (Capacity > 0, acting as finite VASS control states): m[p] == anc[p]
//   - On unbounded places (Capacity == 0): m[p] >= anc[p] in N U {\omega}.
func vassDominatesOrEqual(m, anc OmegaMarking, net *Net) bool {
	for _, p := range net.placeOrder {
		pl := net.Places[p]
		if pl != nil && pl.Capacity > 0 {
			if !m[p].Equal(anc[p]) {
				return false
			}
			continue
		}
		if !m[p].GreaterOrEqual(anc[p]) {
			return false
		}
	}
	return true
}

func isOmegaEnabled(net *Net, m OmegaMarking, tID string) bool {
	tr, ok := net.Transitions[tID]
	if !ok {
		return false
	}
	for pID, w := range tr.Inputs {
		v := m[pID].normalized()
		if !v.IsOmega && v.Tokens < w {
			return false
		}
	}
	for pID, outW := range tr.Outputs {
		pl, exists := net.Places[pID]
		if !exists {
			return false
		}
		if pl.Capacity > 0 {
			v := m[pID].normalized()
			if v.IsOmega {
				return false
			}
			next := v.Tokens - tr.Inputs[pID] + outW
			if next > pl.Capacity {
				return false
			}
		}
	}
	return true
}

func fireOmegaRaw(net *Net, m OmegaMarking, tID string) OmegaMarking {
	tr := net.Transitions[tID]
	next := m.Clone()
	for pID, inW := range tr.Inputs {
		v := next[pID].normalized()
		if !v.IsOmega {
			next[pID] = FiniteOmegaVal(v.Tokens - inW)
		}
	}
	for pID, outW := range tr.Outputs {
		v := next[pID].normalized()
		if !v.IsOmega {
			next[pID] = FiniteOmegaVal(v.Tokens + outW)
		}
	}
	return next
}

// KarpMillerNode represents a node in the finite Karp-Miller \omega-coverability tree.
type KarpMillerNode struct {
	ID                int            `json:"id"`
	ParentID          int            `json:"parent_id"`
	ViaTransition     string         `json:"via_transition,omitempty"`
	RawPreAccel       OmegaMarking   `json:"raw_pre_accel"`
	Marking           OmegaMarking   `json:"marking"`
	Children          []int          `json:"children,omitempty"`
	IsDuplicate       bool           `json:"is_duplicate"`
	DuplicateOfID     int            `json:"duplicate_of_id"`
	IsDeadEnd         bool           `json:"is_dead_end"`
	AcceleratedPlaces []string       `json:"accelerated_places,omitempty"`
	AccelSourceByPlace map[string]int `json:"accel_source_by_place,omitempty"`
}

// KarpMillerTree represents the complete finite Karp-Miller \omega-coverability tree of a Petri net / VASS.
type KarpMillerTree struct {
	NetName          string            `json:"net_name"`
	PlaceOrder       []string          `json:"place_order"`
	TransitionOrder  []string          `json:"transition_order"`
	Nodes            []*KarpMillerNode `json:"nodes"`
	HasOmega         bool              `json:"has_omega"`
	BoundedPlaces    []string          `json:"bounded_places"`
	UnboundedPlaces  []string          `json:"unbounded_places"`
	PlaceUpperBounds map[string]int    `json:"place_upper_bounds"`
}

const defaultKarpMillerMaxNodes = 50000

// BuildKarpMillerTree executes the exact Karp-Miller (1969) \omega-coverability tree construction.
// Whenever a newly reached marking M' along a branch dominates an ancestor M (M' >= M componentwise)
// and has M'[p] > M[p], coordinate p is accelerated to \omega. By Dickson's Lemma on N^|P|,
// termination is finite even on unbounded producer/buffer VASS nets.
func BuildKarpMillerTree(net *Net) (*KarpMillerTree, error) {
	if net == nil {
		return nil, ErrNilPetriNet
	}
	for _, tID := range net.transitionOrder {
		tr := net.Transitions[tID]
		if len(tr.Inhibitors) > 0 {
			return nil, fmt.Errorf("%w: transition %q has inhibitor arcs", ErrNonMonotonicInhibitorNet, tID)
		}
	}

	rootMarking := make(OmegaMarking, len(net.placeOrder))
	for _, pID := range net.placeOrder {
		rootMarking[pID] = FiniteOmegaVal(net.Places[pID].InitialTokens)
	}

	root := &KarpMillerNode{
		ID:            0,
		ParentID:      -1,
		RawPreAccel:   rootMarking.Clone(),
		Marking:       rootMarking,
		DuplicateOfID: -1,
	}

	nodes := []*KarpMillerNode{root}
	queue := []int{0}

	// Helper returning ancestor IDs from root..u inclusive.
	ancestorsOf := func(uID int) []int {
		var rev []int
		for cur := uID; cur >= 0; cur = nodes[cur].ParentID {
			rev = append(rev, cur)
		}
		for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
			rev[i], rev[j] = rev[j], rev[i]
		}
		return rev
	}

	for len(queue) > 0 {
		uID := queue[0]
		queue = queue[1:]
		u := nodes[uID]
		if u.IsDuplicate {
			continue
		}

		var enabled []string
		for _, tID := range net.transitionOrder {
			if isOmegaEnabled(net, u.Marking, tID) {
				enabled = append(enabled, tID)
			}
		}
		if len(enabled) == 0 {
			u.IsDeadEnd = true
			continue
		}

		ancs := ancestorsOf(uID)
		for _, tID := range enabled {
			if len(nodes) >= defaultKarpMillerMaxNodes {
				return nil, ErrKarpMillerNodeLimit
			}
			raw := fireOmegaRaw(net, u.Marking, tID)
			cur := raw.Clone()

			dupID := -1
			for _, aID := range ancs {
				if cur.Equal(nodes[aID].Marking, net.placeOrder) {
					dupID = aID
					break
				}
			}

			var accelPlaces []string
			var accelSrc map[string]int
			if dupID < 0 {
				// Monotone \omega-acceleration fixpoint against all branch ancestors.
				changed := true
				for changed {
					changed = false
					for _, aID := range ancs {
						ancM := nodes[aID].Marking
						if !vassDominatesOrEqual(cur, ancM, net) {
							continue
						}
						for _, pID := range net.placeOrder {
							pl := net.Places[pID]
							if pl != nil && pl.Capacity > 0 {
								continue
							}
							if !cur[pID].IsOmega && cur[pID].StrictlyGreater(ancM[pID]) {
								cur[pID] = Omega()
								accelPlaces = append(accelPlaces, pID)
								if accelSrc == nil {
									accelSrc = make(map[string]int)
								}
								accelSrc[pID] = aID
								changed = true
							}
						}
					}
				}
				sort.Strings(accelPlaces)

				// Re-check ancestor duplicate equality after \omega-acceleration!
				for _, aID := range ancs {
					if cur.Equal(nodes[aID].Marking, net.placeOrder) {
						dupID = aID
						break
					}
				}
			}

			childID := len(nodes)
			child := &KarpMillerNode{
				ID:                 childID,
				ParentID:           uID,
				ViaTransition:      tID,
				RawPreAccel:        raw,
				Marking:            cur,
				IsDuplicate:        dupID >= 0,
				DuplicateOfID:      dupID,
				AcceleratedPlaces:  accelPlaces,
				AccelSourceByPlace: accelSrc,
			}
			nodes = append(nodes, child)
			u.Children = append(u.Children, childID)
			if !child.IsDuplicate {
				queue = append(queue, childID)
			}
		}
	}

	upperBounds := make(map[string]int, len(net.placeOrder))
	hasOmegaByPlace := make(map[string]bool, len(net.placeOrder))
	for _, pID := range net.placeOrder {
		upperBounds[pID] = net.Places[pID].InitialTokens
	}
	hasAnyOmega := false
	for _, nd := range nodes {
		for _, pID := range net.placeOrder {
			v := nd.Marking[pID].normalized()
			if v.IsOmega {
				hasOmegaByPlace[pID] = true
				upperBounds[pID] = OmegaInfinity
				hasAnyOmega = true
			} else if !hasOmegaByPlace[pID] && v.Tokens > upperBounds[pID] {
				upperBounds[pID] = v.Tokens
			}
		}
	}

	var bounded, unbounded []string
	for _, pID := range net.placeOrder {
		if hasOmegaByPlace[pID] {
			unbounded = append(unbounded, pID)
		} else {
			bounded = append(bounded, pID)
		}
	}

	return &KarpMillerTree{
		NetName:          net.Name,
		PlaceOrder:       append([]string(nil), net.placeOrder...),
		TransitionOrder:  append([]string(nil), net.transitionOrder...),
		Nodes:            nodes,
		HasOmega:         hasAnyOmega,
		BoundedPlaces:    bounded,
		UnboundedPlaces:  unbounded,
		PlaceUpperBounds: upperBounds,
	}, nil
}

// BoundednessReport summarizes exact boundedness and per-place bounded/unbounded classification via Karp-Miller.
type BoundednessReport struct {
	NetName          string         `json:"net_name"`
	IsBounded        bool           `json:"is_bounded"`
	KBound           int            `json:"k_bound"`
	BoundedPlaces    []string       `json:"bounded_places"`
	UnboundedPlaces  []string       `json:"unbounded_places"`
	PlaceUpperBounds map[string]int `json:"place_upper_bounds"`
	TreeNodes        int            `json:"tree_nodes"`
}

// CheckBoundedness decides exact Petri-net / VASS boundedness and classifies every place into
// BoundedPlaces vs UnboundedPlaces using the Karp-Miller \omega-coverability tree.
func CheckBoundedness(net *Net) (*BoundednessReport, error) {
	tree, err := BuildKarpMillerTree(net)
	if err != nil {
		return nil, err
	}
	kBound := OmegaInfinity
	if !tree.HasOmega {
		kBound = 0
		for _, b := range tree.PlaceUpperBounds {
			if b > kBound {
				kBound = b
			}
		}
	}
	return &BoundednessReport{
		NetName:          net.Name,
		IsBounded:        !tree.HasOmega,
		KBound:           kBound,
		BoundedPlaces:    tree.BoundedPlaces,
		UnboundedPlaces:  tree.UnboundedPlaces,
		PlaceUpperBounds: tree.PlaceUpperBounds,
		TreeNodes:        len(tree.Nodes),
	}, nil
}

// CoverabilityResult reports exact coverability (\exists M in Reach(M_0), M >= Target)
// together with a verified concrete firing sequence witness when coverable.
type CoverabilityResult struct {
	NetName              string       `json:"net_name"`
	Target               Marking      `json:"target"`
	Coverable            bool         `json:"coverable"`
	CoveringNodeID       int          `json:"covering_node_id"`
	CoveringOmegaMarking OmegaMarking `json:"covering_omega_marking,omitempty"`
	WitnessTrace         []string     `json:"witness_trace,omitempty"`
	WitnessMarking       Marking      `json:"witness_marking,omitempty"`
	WitnessVerified      bool         `json:"witness_verified"`
	TreeNodes            int          `json:"tree_nodes"`
}

func concreteCovers(m, target Marking) bool {
	for p, req := range target {
		if req > 0 && m[p] < req {
			return false
		}
	}
	return true
}

func simulateTrace(net *Net, trace []string) (Marking, bool) {
	cur := net.InitialMarking()
	for _, tID := range trace {
		next, err := net.Fire(cur, tID)
		if err != nil {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

// synthesizeConcreteWitness extracts a concrete firing sequence reaching M >= target once Karp-Miller
// has proved Coverable == true:
//  1. Fast bounded BFS (up to 2048 markings) finds the exact shortest witness for moderate targets.
//  2. Recursive Karp-Miller branch pump-unrolling handles arbitrarily large token targets on \omega-places.
func synthesizeConcreteWitness(net *Net, tree *KarpMillerTree, coverNodeID int, target Marking) ([]string, Marking, bool) {
	initM := net.InitialMarking()
	if concreteCovers(initM, target) {
		return nil, initM, true
	}

	// 1. Try bounded shortest-path BFS first (yields minimal-length witness when target token counts are small).
	const fastBFSCap = 2048
	visited := map[string]bool{initM.CanonicalKey(net.placeOrder): true}
	q := []bfsNode{{marking: initM, trace: nil}}
	for len(q) > 0 && len(visited) < fastBFSCap {
		curr := q[0]
		q = q[1:]
		for _, tID := range net.EnabledTransitions(curr.marking) {
			nextM, err := net.Fire(curr.marking, tID)
			if err != nil {
				continue
			}
			nextTrace := make([]string, len(curr.trace)+1)
			copy(nextTrace, curr.trace)
			nextTrace[len(curr.trace)] = tID
			if concreteCovers(nextM, target) {
				return nextTrace, nextM, true
			}
			key := nextM.CanonicalKey(net.placeOrder)
			if !visited[key] && len(visited) < fastBFSCap {
				visited[key] = true
				q = append(q, bfsNode{marking: nextM, trace: nextTrace})
			}
		}
	}

	// 2. Recursive Karp-Miller branch loop-pumping unroller along root -> coverNodeID!
	var branch []*KarpMillerNode
	for curID := coverNodeID; curID >= 0; curID = tree.Nodes[curID].ParentID {
		branch = append(branch, tree.Nodes[curID])
	}
	for i, j := 0, len(branch)-1; i < j; i, j = i+1, j-1 {
		branch[i], branch[j] = branch[j], branch[i]
	}
	idToBranchIdx := make(map[int]int, len(branch))
	for idx, nd := range branch {
		idToBranchIdx[nd.ID] = idx
	}

	pullBackStep := func(tID string, postReq map[string]int) map[string]int {
		tr := net.Transitions[tID]
		pre := make(map[string]int, len(net.placeOrder))
		for _, pID := range net.placeOrder {
			inW := tr.Inputs[pID]
			outW := tr.Outputs[pID]
			need := postReq[pID] - outW + inW
			if inW > need {
				need = inW
			}
			if need > 0 {
				pre[pID] = need
			}
		}
		return pre
	}

	var unrollSegment func(startIdx, endIdx int, postReq map[string]int) (map[string]int, []string)
	unrollSegment = func(startIdx, endIdx int, postReq map[string]int) (map[string]int, []string) {
		curReq := make(map[string]int, len(postReq))
		for k, v := range postReq {
			if v > 0 {
				curReq[k] = v
			}
		}
		if startIdx >= endIdx {
			return curReq, nil
		}

		var revChunks [][]string
		for idx := endIdx; idx > startIdx; idx-- {
			nd := branch[idx]
			// Pump any \omega-places introduced at nd whose demand exceeds RawPreAccel[p].Tokens!
			for {
				pumpedAny := false
				for _, pID := range nd.AcceleratedPlaces {
					rawTok := nd.RawPreAccel[pID].Tokens
					if curReq[pID] <= rawTok {
						continue
					}
					ancNodeID := nd.AccelSourceByPlace[pID]
					ancIdx, ok := idToBranchIdx[ancNodeID]
					if !ok || ancIdx < startIdx {
						continue
					}
					ancTok := branch[ancIdx].Marking[pID].Tokens
					gain := rawTok - ancTok
					if gain <= 0 {
						gain = 1
					}
					reps := (curReq[pID] - rawTok + gain - 1) / gain
					for r := 0; r < reps; r++ {
						subPre, subTrace := unrollSegment(ancIdx, idx, curReq)
						curReq = subPre
						revChunks = append(revChunks, subTrace)
					}
					pumpedAny = true
				}
				if !pumpedAny {
					break
				}
			}

			curReq = pullBackStep(nd.ViaTransition, curReq)
			revChunks = append(revChunks, []string{nd.ViaTransition})
		}

		var out []string
		for i := len(revChunks) - 1; i >= 0; i-- {
			out = append(out, revChunks[i]...)
		}
		return curReq, out
	}

	_, unrolled := unrollSegment(0, len(branch)-1, target)
	if finM, ok := simulateTrace(net, unrolled); ok && concreteCovers(finM, target) {
		return unrolled, finM, true
	}

	return nil, nil, false
}

// DecideCoverability decides whether there exists a reachable marking M in Reach(M_0) with M >= target
// using the Karp-Miller \omega-coverability tree, and synthesizes a concrete `net.Fire`-verified witness
// firing sequence when coverable.
func DecideCoverability(net *Net, target Marking) (*CoverabilityResult, error) {
	if net == nil {
		return nil, ErrNilPetriNet
	}
	for pID := range target {
		if _, exists := net.Places[pID]; !exists {
			return nil, fmt.Errorf("%w: %s", ErrUnknownPlace, pID)
		}
	}

	tree, err := BuildKarpMillerTree(net)
	if err != nil {
		return nil, err
	}

	coverNodeID := -1
	for _, nd := range tree.Nodes {
		if nd.Marking.CoversTarget(target) {
			coverNodeID = nd.ID
			break
		}
	}
	if coverNodeID < 0 {
		return &CoverabilityResult{
			NetName:        net.Name,
			Target:         target.Clone(),
			Coverable:      false,
			CoveringNodeID: -1,
			TreeNodes:      len(tree.Nodes),
		}, nil
	}

	trace, finM, ok := synthesizeConcreteWitness(net, tree, coverNodeID, target)
	return &CoverabilityResult{
		NetName:              net.Name,
		Target:               target.Clone(),
		Coverable:            true,
		CoveringNodeID:       coverNodeID,
		CoveringOmegaMarking: tree.Nodes[coverNodeID].Marking.Clone(),
		WitnessTrace:         trace,
		WitnessMarking:       finM,
		WitnessVerified:      ok,
		TreeNodes:            len(tree.Nodes),
	}, nil
}

// ============================================================================
// 2. Farkas-Fourier-Motzkin Minimal Semipositive P-Invariants & T-Invariants
// ============================================================================

// SemipositiveInvariant represents a minimal-support gcd-normalized semipositive integer
// P-invariant (y >= 0, y != 0, y^T C = 0) or T-invariant (x >= 0, x != 0, C x = 0).
type SemipositiveInvariant struct {
	Kind            string           `json:"kind"`                        // "P" or "T"
	Weights         map[string]int64 `json:"weights"`                     // ID -> positive integer weight
	Vector          []int64          `json:"vector"`                      // full vector aligned with PlaceOrder / TransitionOrder
	Support         []string         `json:"support"`                     // sorted IDs with weight > 0
	InitialTokenSum int64            `json:"initial_token_sum,omitempty"` // conserved sum y^T M_0 for P-invariants
}

// StructuralInvariantReport summarizes the exact int64 incidence matrix C = Post - Pre,
// minimal semipositive P/T-invariants, structural conservativeness, and repeatability consistency.
type StructuralInvariantReport struct {
	NetName              string                  `json:"net_name"`
	PlaceOrder           []string                `json:"place_order"`
	TransitionOrder      []string                `json:"transition_order"`
	IncidenceMatrix      [][]int64               `json:"incidence_matrix"`
	MinimalPInvariants   []SemipositiveInvariant `json:"minimal_p_invariants"`
	MinimalTInvariants   []SemipositiveInvariant `json:"minimal_t_invariants"`
	IsConservative       bool                    `json:"is_conservative"`
	IsConsistent         bool                    `json:"is_consistent"`
	ConservationVerified bool                    `json:"conservation_verified"`
}

// IncidenceMatrix constructs the exact |P| x |T| int64 incidence matrix C = Post - Pre
// aligned with net.placeOrder and net.transitionOrder.
func (n *Net) IncidenceMatrix() [][]int64 {
	pLen := len(n.placeOrder)
	tLen := len(n.transitionOrder)
	mat := make([][]int64, pLen)
	for i, pID := range n.placeOrder {
		row := make([]int64, tLen)
		for j, tID := range n.transitionOrder {
			tr := n.Transitions[tID]
			row[j] = int64(tr.Outputs[pID]) - int64(tr.Inputs[pID])
		}
		mat[i] = row
	}
	return mat
}

type farkasRow struct {
	d    []*big.Int // length k (residual row b^T A)
	b    []*big.Int // length m (semipositive generator >= 0)
	supp []bool     // support indicator of b (b[i] > 0)
	card int        // |supp(b)|
}

func normalizeFarkasRowInPlace(row *farkasRow) {
	var g *big.Int
	for _, v := range row.b {
		if v.Sign() > 0 {
			if g == nil {
				g = new(big.Int).Set(v)
			} else {
				g.GCD(nil, nil, g, v)
			}
		}
	}
	if g == nil || g.Cmp(big.NewInt(1)) <= 0 {
		return
	}
	for i := range row.d {
		if row.d[i].Sign() != 0 {
			row.d[i].Quo(row.d[i], g)
		}
	}
	for i := range row.b {
		if row.b[i].Sign() != 0 {
			row.b[i].Quo(row.b[i], g)
		}
	}
}

func supportSubsetOrEqual(sub, sup []bool) bool {
	for i := range sub {
		if sub[i] && !sup[i] {
			return false
		}
	}
	return true
}

func filterMinimalSupportRows(rows []*farkasRow) []*farkasRow {
	if len(rows) <= 1 {
		return rows
	}
	// Sort by ascending support cardinality so smaller supports prune strict supersets in one pass.
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].card != rows[j].card {
			return rows[i].card < rows[j].card
		}
		for idx := range rows[i].supp {
			if rows[i].supp[idx] != rows[j].supp[idx] {
				return rows[i].supp[idx] // true before false for deterministic order
			}
		}
		return false
	})

	kept := make([]*farkasRow, 0, len(rows))
	for _, cand := range rows {
		dominated := false
		for _, existing := range kept {
			if existing.card <= cand.card && supportSubsetOrEqual(existing.supp, cand.supp) {
				// Either existing has strictly smaller support, or identical minimal support (hence proportional!).
				dominated = true
				break
			}
		}
		if !dominated {
			kept = append(kept, cand)
		}
	}
	return kept
}

// solveMinimalSemipositiveLeftKernel computes all minimal-support gcd-normalized semipositive integer
// vectors b in Z_{>=0}^m \ {0} satisfying b^T * mat == 0 (for mat of dimension m x k) via the
// Martinez-Silva / Colom-Silva Farkas-Fourier-Motzkin elimination algorithm.
func solveMinimalSemipositiveLeftKernel(mat [][]int64, m, k int) ([][]int64, error) {
	if m == 0 {
		return nil, nil
	}
	rows := make([]*farkasRow, m)
	for i := 0; i < m; i++ {
		dVec := make([]*big.Int, k)
		for j := 0; j < k; j++ {
			dVec[j] = big.NewInt(mat[i][j])
		}
		bVec := make([]*big.Int, m)
		supp := make([]bool, m)
		for idx := 0; idx < m; idx++ {
			if idx == i {
				bVec[idx] = big.NewInt(1)
				supp[idx] = true
			} else {
				bVec[idx] = big.NewInt(0)
			}
		}
		rows[i] = &farkasRow{
			d:    dVec,
			b:    bVec,
			supp: supp,
			card: 1,
		}
	}

	g := new(big.Int)
	wPos := new(big.Int)
	wNeg := new(big.Int)
	tmp1 := new(big.Int)
	tmp2 := new(big.Int)

	for col := 0; col < k; col++ {
		var zeroRows, posRows, negRows []*farkasRow
		for _, r := range rows {
			sgn := r.d[col].Sign()
			switch {
			case sgn == 0:
				zeroRows = append(zeroRows, r)
			case sgn > 0:
				posRows = append(posRows, r)
			default:
				negRows = append(negRows, r)
			}
		}
		if len(posRows) == 0 && len(negRows) == 0 {
			continue
		}

		candidates := make([]*farkasRow, 0, len(zeroRows)+len(posRows)*len(negRows))
		candidates = append(candidates, zeroRows...)

		for _, rp := range posRows {
			for _, rn := range negRows {
				unionSupp := make([]bool, m)
				unionCard := 0
				for idx := 0; idx < m; idx++ {
					if rp.supp[idx] || rn.supp[idx] {
						unionSupp[idx] = true
						unionCard++
					}
				}
				// Early Colom-Silva support check against zeroRows already in K_{col+1}:
				pruned := false
				for _, zr := range zeroRows {
					if zr.card <= unionCard && supportSubsetOrEqual(zr.supp, unionSupp) {
						pruned = true
						break
					}
				}
				if pruned {
					continue
				}

				// Combine |rn.d[col]| * rp + rp.d[col] * rn reduced by gcd(|rn.d[col]|, rp.d[col]).
				wPos.Abs(rn.d[col])
				wNeg.Set(rp.d[col])
				g.GCD(nil, nil, wPos, wNeg)
				if g.Cmp(big.NewInt(1)) > 0 {
					wPos.Quo(wPos, g)
					wNeg.Quo(wNeg, g)
				}

				newD := make([]*big.Int, k)
				for j := 0; j < k; j++ {
					if j <= col {
						newD[j] = big.NewInt(0)
						continue
					}
					tmp1.Mul(wPos, rp.d[j])
					tmp2.Mul(wNeg, rn.d[j])
					newD[j] = new(big.Int).Add(tmp1, tmp2)
				}

				newB := make([]*big.Int, m)
				for idx := 0; idx < m; idx++ {
					if !unionSupp[idx] {
						newB[idx] = big.NewInt(0)
						continue
					}
					tmp1.Mul(wPos, rp.b[idx])
					tmp2.Mul(wNeg, rn.b[idx])
					newB[idx] = new(big.Int).Add(tmp1, tmp2)
				}

				comb := &farkasRow{
					d:    newD,
					b:    newB,
					supp: unionSupp,
					card: unionCard,
				}
				normalizeFarkasRowInPlace(comb)
				candidates = append(candidates, comb)
			}
		}

		rows = filterMinimalSupportRows(candidates)
		if len(rows) == 0 {
			break
		}
	}

	out := make([][]int64, 0, len(rows))
	for _, r := range rows {
		normalizeFarkasRowInPlace(r)
		vec := make([]int64, m)
		for i := 0; i < m; i++ {
			if !r.b[i].IsInt64() {
				return nil, fmt.Errorf("petri: invariant coefficient %s overflows int64", r.b[i].String())
			}
			vec[i] = r.b[i].Int64()
		}
		out = append(out, vec)
	}

	// Deterministic canonical ordering: support size asc, then lexicographic support indices, then vector values.
	sort.Slice(out, func(i, j int) bool {
		si, sj := 0, 0
		for _, v := range out[i] {
			if v > 0 {
				si++
			}
		}
		for _, v := range out[j] {
			if v > 0 {
				sj++
			}
		}
		if si != sj {
			return si < sj
		}
		for idx := 0; idx < m; idx++ {
			bi := out[i][idx] > 0
			bj := out[j][idx] > 0
			if bi != bj {
				return bi
			}
		}
		for idx := 0; idx < m; idx++ {
			if out[i][idx] != out[j][idx] {
				return out[i][idx] < out[j][idx]
			}
		}
		return false
	})

	return out, nil
}

func gcdInt64(a, b int64) int64 {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// ComputeMinimalPInvariants computes all minimal-support gcd-normalized semipositive integer
// P-invariants (y >= 0, y != 0, y^T C = 0) proving token/monetary conservation y^T M == y^T M_0
// across ALL reachable markings of net.
func ComputeMinimalPInvariants(net *Net) ([]SemipositiveInvariant, error) {
	if net == nil {
		return nil, ErrNilPetriNet
	}
	cMat := net.IncidenceMatrix()
	m := len(net.placeOrder)
	k := len(net.transitionOrder)

	rawVecs, err := solveMinimalSemipositiveLeftKernel(cMat, m, k)
	if err != nil {
		return nil, err
	}

	initM := net.InitialMarking()
	invs := make([]SemipositiveInvariant, 0, len(rawVecs))
	for _, vec := range rawVecs {
		weights := make(map[string]int64)
		var supp []string
		var initSum int64
		var g int64
		for i, pID := range net.placeOrder {
			w := vec[i]
			if w > 0 {
				weights[pID] = w
				supp = append(supp, pID)
				initSum += w * int64(initM[pID])
				g = gcdInt64(g, w)
			}
		}
		if g != 1 {
			return nil, fmt.Errorf("internal P-invariant gcd normalization failure (gcd=%d)", g)
		}
		// Self-verify y^T C == 0!
		for j := 0; j < k; j++ {
			var dot int64
			for i := 0; i < m; i++ {
				dot += vec[i] * cMat[i][j]
			}
			if dot != 0 {
				return nil, fmt.Errorf("internal P-invariant verification failed at transition %q: dot=%d",
					net.transitionOrder[j], dot)
			}
		}
		invs = append(invs, SemipositiveInvariant{
			Kind:            "P",
			Weights:         weights,
			Vector:          vec,
			Support:         supp,
			InitialTokenSum: initSum,
		})
	}
	return invs, nil
}

// ComputeMinimalTInvariants computes all minimal-support gcd-normalized semipositive integer
// T-invariants (x >= 0, x != 0, C x = 0) characterizing repeatable firing count vectors.
func ComputeMinimalTInvariants(net *Net) ([]SemipositiveInvariant, error) {
	if net == nil {
		return nil, ErrNilPetriNet
	}
	cMat := net.IncidenceMatrix()
	pLen := len(net.placeOrder)
	tLen := len(net.transitionOrder)

	// Solve x^T * C^T == 0 <=> C * x == 0.
	cTrans := make([][]int64, tLen)
	for j := 0; j < tLen; j++ {
		row := make([]int64, pLen)
		for i := 0; i < pLen; i++ {
			row[i] = cMat[i][j]
		}
		cTrans[j] = row
	}

	rawVecs, err := solveMinimalSemipositiveLeftKernel(cTrans, tLen, pLen)
	if err != nil {
		return nil, err
	}

	invs := make([]SemipositiveInvariant, 0, len(rawVecs))
	for _, vec := range rawVecs {
		weights := make(map[string]int64)
		var supp []string
		var g int64
		for j, tID := range net.transitionOrder {
			w := vec[j]
			if w > 0 {
				weights[tID] = w
				supp = append(supp, tID)
				g = gcdInt64(g, w)
			}
		}
		if g != 1 {
			return nil, fmt.Errorf("internal T-invariant gcd normalization failure (gcd=%d)", g)
		}
		// Self-verify C * x == 0!
		for i := 0; i < pLen; i++ {
			var dot int64
			for j := 0; j < tLen; j++ {
				dot += cMat[i][j] * vec[j]
			}
			if dot != 0 {
				return nil, fmt.Errorf("internal T-invariant verification failed at place %q: dot=%d",
					net.placeOrder[i], dot)
			}
		}
		invs = append(invs, SemipositiveInvariant{
			Kind:    "T",
			Weights: weights,
			Vector:  vec,
			Support: supp,
		})
	}
	return invs, nil
}

// AnalyzeStructuralInvariants computes the incidence matrix C = Post - Pre, all minimal semipositive
// P-invariants and T-invariants, structural conservativeness, and transition consistency.
func AnalyzeStructuralInvariants(net *Net) (*StructuralInvariantReport, error) {
	if net == nil {
		return nil, ErrNilPetriNet
	}
	cMat := net.IncidenceMatrix()
	pInvs, err := ComputeMinimalPInvariants(net)
	if err != nil {
		return nil, err
	}
	tInvs, err := ComputeMinimalTInvariants(net)
	if err != nil {
		return nil, err
	}

	coveredP := make(map[string]bool, len(net.placeOrder))
	for _, inv := range pInvs {
		for _, pID := range inv.Support {
			coveredP[pID] = true
		}
	}
	conservative := len(net.placeOrder) > 0 && len(coveredP) == len(net.placeOrder)

	coveredT := make(map[string]bool, len(net.transitionOrder))
	for _, inv := range tInvs {
		for _, tID := range inv.Support {
			coveredT[tID] = true
		}
	}
	consistent := len(net.transitionOrder) > 0 && len(coveredT) == len(net.transitionOrder)

	return &StructuralInvariantReport{
		NetName:              net.Name,
		PlaceOrder:           append([]string(nil), net.placeOrder...),
		TransitionOrder:      append([]string(nil), net.transitionOrder...),
		IncidenceMatrix:      cMat,
		MinimalPInvariants:   pInvs,
		MinimalTInvariants:   tInvs,
		IsConservative:       conservative,
		IsConsistent:         consistent,
		ConservationVerified: true,
	}, nil
}

// ============================================================================
// 3. Commoner's Siphon/Trap Certifier & Atomic PvP Settlement Liveness Suite
// ============================================================================

// SiphonAnalysisEntry details a minimal nonempty siphon S and its unique maximal embedded trap Q_max(S).
type SiphonAnalysisEntry struct {
	Siphon               []string `json:"siphon"`
	MaximalTrap          []string `json:"maximal_trap,omitempty"`
	TrapInitialTokens    int      `json:"trap_initial_tokens"`
	HasMarkedTrap        bool     `json:"has_marked_trap"`
}

// SiphonTrapReport summarizes Commoner's Siphon-Trap deadlock-freedom analysis on a Petri net.
type SiphonTrapReport struct {
	NetName                       string                `json:"net_name"`
	IsOrdinaryNet                 bool                  `json:"is_ordinary_net"`
	MinimalSiphons                [][]string            `json:"minimal_siphons"`
	MinimalTraps                  [][]string            `json:"minimal_traps"`
	SiphonEntries                 []SiphonAnalysisEntry `json:"siphon_entries"`
	ViolatingSiphons              [][]string            `json:"violating_siphons,omitempty"`
	CommonerPropertyHolds         bool                  `json:"commoner_property_holds"`
	StructuralDeadlockFreeProven  bool                  `json:"structural_deadlock_free_proven"`
}

func isOrdinaryPetriNet(net *Net) bool {
	for _, pl := range net.Places {
		if pl.Capacity > 0 {
			return false
		}
	}
	for _, tr := range net.Transitions {
		if len(tr.Inhibitors) > 0 {
			return false
		}
		for _, w := range tr.Inputs {
			if w > 1 {
				return false
			}
		}
		for _, w := range tr.Outputs {
			if w > 1 {
				return false
			}
		}
	}
	return len(net.Transitions) > 0
}

// computeMaximalEmbeddedTrap computes the unique largest trap Q_max <= S via monotone fixed-point pruning:
// repeatedly remove from Q all places consumed by any transition t in Q^\bullet \ ^\bullet Q.
func computeMaximalEmbeddedTrap(net *Net, siphon []string) []string {
	inQ := make(map[string]bool, len(siphon))
	for _, p := range siphon {
		inQ[p] = true
	}

	changed := true
	for changed && len(inQ) > 0 {
		changed = false
		for _, tID := range net.transitionOrder {
			tr := net.Transitions[tID]
			consumesFromQ := false
			for p := range tr.Inputs {
				if inQ[p] {
					consumesFromQ = true
					break
				}
			}
			if !consumesFromQ {
				continue
			}
			producesIntoQ := false
			for p := range tr.Outputs {
				if inQ[p] {
					producesIntoQ = true
					break
				}
			}
			if !producesIntoQ {
				for p := range tr.Inputs {
					if inQ[p] {
						delete(inQ, p)
						changed = true
					}
				}
			}
		}
	}

	if len(inQ) == 0 {
		return nil
	}
	res := make([]string, 0, len(inQ))
	for _, p := range net.placeOrder {
		if inQ[p] {
			res = append(res, p)
		}
	}
	return res
}

// enumerateMinimalRelationalSets finds all inclusion-minimal nonempty subsets S <= P satisfying
// the Horn-clause closure condition: for every p in S and every t in triggerTrans[p],
// S must intersect reqPlaces[t] (for Siphons: trigger = ^\bullet p, req = ^\bullet t;
// for Traps: trigger = p^\bullet, req = t^\bullet).
func enumerateMinimalRelationalSets(
	placeOrder []string,
	triggerTrans [][]int, // placeIdx -> list of transition indices
	reqPlaces [][]int,    // transIdx -> sorted list of place indices
) [][]string {
	n := len(placeOrder)
	if n == 0 {
		return nil
	}

	var minimal [] []bool
	containsExistingMinimal := func(sel []bool) bool {
		for _, m := range minimal {
			if supportSubsetOrEqual(m, sel) {
				return true
			}
		}
		return false
	}

	seenStates := make(map[string]bool)
	encodeState := func(sel, forbidden []bool) string {
		var b strings.Builder
		b.Grow(2 * n)
		for i := 0; i < n; i++ {
			if sel[i] {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		for i := 0; i < n; i++ {
			if forbidden[i] {
				b.WriteByte('x')
			} else {
				b.WriteByte('.')
			}
		}
		return b.String()
	}

	var search func(sel, forbidden []bool)
	search = func(sel, forbidden []bool) {
		// Unit-propagate deterministic Horn clauses: if t is triggered by sel and has <= 1 non-forbidden candidate in reqPlaces[t].
		sel = append([]bool(nil), sel...)
		for {
			if containsExistingMinimal(sel) {
				return
			}
			progressed := false
			for pIdx := 0; pIdx < n; pIdx++ {
				if !sel[pIdx] {
					continue
				}
				for _, tIdx := range triggerTrans[pIdx] {
					satisfied := false
					lastCand := -1
					candCount := 0
					for _, qIdx := range reqPlaces[tIdx] {
						if sel[qIdx] {
							satisfied = true
							break
						}
						if !forbidden[qIdx] {
							lastCand = qIdx
							candCount++
						}
					}
					if satisfied {
						continue
					}
					if candCount == 0 {
						return // dead branch: violated Horn clause with 0 allowed candidates
					}
					if candCount == 1 {
						sel[lastCand] = true
						progressed = true
					}
				}
			}
			if !progressed {
				break
			}
		}

		if containsExistingMinimal(sel) {
			return
		}
		stateKey := encodeState(sel, forbidden)
		if seenStates[stateKey] {
			return
		}
		seenStates[stateKey] = true

		// Find first unsatisfied triggered transition tIdx.
		unsatT := -1
		for pIdx := 0; pIdx < n && unsatT < 0; pIdx++ {
			if !sel[pIdx] {
				continue
			}
			for _, tIdx := range triggerTrans[pIdx] {
				ok := false
				for _, qIdx := range reqPlaces[tIdx] {
					if sel[qIdx] {
						ok = true
						break
					}
				}
				if !ok {
					unsatT = tIdx
					break
				}
			}
		}

		if unsatT < 0 {
			// sel is a valid nonempty closed set! Prune any previously recorded supersets and record sel.
			kept := minimal[:0]
			for _, m := range minimal {
				if !supportSubsetOrEqual(sel, m) {
					kept = append(kept, m)
				}
			}
			minimal = append(kept, sel)
			return
		}

		forbCopy := append([]bool(nil), forbidden...)
		for _, qIdx := range reqPlaces[unsatT] {
			if forbCopy[qIdx] {
				continue
			}
			nextSel := append([]bool(nil), sel...)
			nextSel[qIdx] = true
			search(nextSel, forbCopy)
			forbCopy[qIdx] = true
		}
	}

	forbiddenSeed := make([]bool, n)
	for seed := 0; seed < n; seed++ {
		sel := make([]bool, n)
		sel[seed] = true
		search(sel, forbiddenSeed)
		forbiddenSeed[seed] = true
	}

	// Convert bool masks to sorted []string slices in canonical order.
	result := make([][]string, 0, len(minimal))
	for _, mask := range minimal {
		var names []string
		for i, on := range mask {
			if on {
				names = append(names, placeOrder[i])
			}
		}
		result = append(result, names)
	}
	sort.Slice(result, func(i, j int) bool {
		if len(result[i]) != len(result[j]) {
			return len(result[i]) < len(result[j])
		}
		for k := range result[i] {
			if result[i][k] != result[j][k] {
				return result[i][k] < result[j][k]
			}
		}
		return false
	})
	return result
}

// VerifyCommonerSiphonTrap enumerates all minimal nonempty siphons (^\bullet S <= S^\bullet) and
// minimal nonempty traps (Q^\bullet <= ^\bullet Q), computes the maximal embedded trap inside every
// minimal siphon, and verifies Commoner's Siphon-Trap Property (every minimal nonempty siphon
// contains an initially marked trap).
func VerifyCommonerSiphonTrap(net *Net) (*SiphonTrapReport, error) {
	if net == nil {
		return nil, ErrNilPetriNet
	}
	pLen := len(net.placeOrder)
	tLen := len(net.transitionOrder)
	pIndex := make(map[string]int, pLen)
	for i, pID := range net.placeOrder {
		pIndex[pID] = i
	}

	// Siphon relation: p in S => for every t producing into p (t in ^\bullet p), S intersects ^\bullet t (inputs of t).
	prodIntoP := make([][]int, pLen)
	inputsOfT := make([][]int, tLen)
	// Trap relation: p in Q => for every t consuming from p (t in p^\bullet), Q intersects t^\bullet (outputs of t).
	consFromP := make([][]int, pLen)
	outputsOfT := make([][]int, tLen)

	for tIdx, tID := range net.transitionOrder {
		tr := net.Transitions[tID]
		for pID := range tr.Inputs {
			if pIdx, ok := pIndex[pID]; ok {
				inputsOfT[tIdx] = append(inputsOfT[tIdx], pIdx)
				consFromP[pIdx] = append(consFromP[pIdx], tIdx)
			}
		}
		sort.Ints(inputsOfT[tIdx])
		for pID := range tr.Outputs {
			if pIdx, ok := pIndex[pID]; ok {
				outputsOfT[tIdx] = append(outputsOfT[tIdx], pIdx)
				prodIntoP[pIdx] = append(prodIntoP[pIdx], tIdx)
			}
		}
		sort.Ints(outputsOfT[tIdx])
	}

	minSiphons := enumerateMinimalRelationalSets(net.placeOrder, prodIntoP, inputsOfT)
	minTraps := enumerateMinimalRelationalSets(net.placeOrder, consFromP, outputsOfT)

	initM := net.InitialMarking()
	entries := make([]SiphonAnalysisEntry, 0, len(minSiphons))
	var violating [][]string
	allMarkedTrap := true

	for _, s := range minSiphons {
		maxTrap := computeMaximalEmbeddedTrap(net, s)
		toks := 0
		for _, pID := range maxTrap {
			toks += initM[pID]
		}
		marked := len(maxTrap) > 0 && toks > 0
		if !marked {
			allMarkedTrap = false
			violating = append(violating, append([]string(nil), s...))
		}
		entries = append(entries, SiphonAnalysisEntry{
			Siphon:            s,
			MaximalTrap:       maxTrap,
			TrapInitialTokens: toks,
			HasMarkedTrap:     marked,
		})
	}

	ordinary := isOrdinaryPetriNet(net)
	// Ensure no source-less transition is vacuous.
	allTransHaveInput := true
	for _, inList := range inputsOfT {
		if len(inList) == 0 {
			allTransHaveInput = false
			break
		}
	}
	structuralDeadlockFree := ordinary && allTransHaveInput && len(minSiphons) > 0 && allMarkedTrap

	return &SiphonTrapReport{
		NetName:                      net.Name,
		IsOrdinaryNet:                ordinary,
		MinimalSiphons:               minSiphons,
		MinimalTraps:                 minTraps,
		SiphonEntries:                entries,
		ViolatingSiphons:             violating,
		CommonerPropertyHolds:        allMarkedTrap,
		StructuralDeadlockFreeProven: structuralDeadlockFree,
	}, nil
}

// BuildAtomicPvPSettlementNet constructs a multi-party Payment-versus-Payment (PvP) atomic escrow
// settlement Petri net with coordinator mutex, counterparty lifecycles, dual asset vaults, abort/refund,
// and atomic swap finality.
func BuildAtomicPvPSettlementNet() *Net {
	n := NewNet("atomic-pvp-escrow-settlement")
	n.AddPlace("alice_ready", 1, 0, false)
	n.AddPlace("bob_ready", 1, 0, false)
	n.AddPlace("asset_x_avail", 1, 0, false)
	n.AddPlace("asset_y_avail", 1, 0, false)
	n.AddPlace("escrow_mutex", 1, 0, false)
	n.AddPlace("alice_locked_x", 0, 0, false)
	n.AddPlace("pvp_matched", 0, 0, false)
	n.AddPlace("settlement_clearing", 0, 0, false)

	n.AddTransition(
		"stage_alice_leg",
		map[string]int{"alice_ready": 1, "asset_x_avail": 1, "escrow_mutex": 1},
		map[string]int{"alice_locked_x": 1},
		nil,
	)
	n.AddTransition(
		"abort_alice_leg",
		map[string]int{"alice_locked_x": 1},
		map[string]int{"alice_ready": 1, "asset_x_avail": 1, "escrow_mutex": 1},
		nil,
	)
	n.AddTransition(
		"stage_bob_leg",
		map[string]int{"alice_locked_x": 1, "bob_ready": 1, "asset_y_avail": 1},
		map[string]int{"pvp_matched": 1},
		nil,
	)
	n.AddTransition(
		"execute_atomic_swap",
		map[string]int{"pvp_matched": 1},
		map[string]int{"settlement_clearing": 1},
		nil,
	)
	n.AddTransition(
		"finalize_release",
		map[string]int{"settlement_clearing": 1},
		map[string]int{
			"alice_ready":   1,
			"bob_ready":     1,
			"asset_x_avail": 1,
			"asset_y_avail": 1,
			"escrow_mutex":  1,
		},
		nil,
	)
	return n
}

// BuildBuggySplitLockSettlementNet constructs an unguarded split-lock multi-party settlement Petri net
// where Alice locks Asset X before requesting Asset Y while Bob locks Asset Y before requesting Asset X:
// all monetary P-invariants and repeatable T-invariants STILL hold, yet Commoner's Siphon-Trap property
// fails and the net suffers a 2-step circular-wait deadlock!
func BuildBuggySplitLockSettlementNet() *Net {
	n := NewNet("buggy-unguarded-split-lock-settlement")
	n.AddPlace("alice_ready", 1, 0, false)
	n.AddPlace("alice_locked_x", 0, 0, false)
	n.AddPlace("alice_settling", 0, 0, false)
	n.AddPlace("bob_ready", 1, 0, false)
	n.AddPlace("bob_locked_y", 0, 0, false)
	n.AddPlace("bob_settling", 0, 0, false)
	n.AddPlace("asset_x_avail", 1, 0, false)
	n.AddPlace("asset_y_avail", 1, 0, false)

	n.AddTransition(
		"alice_lock_asset_x",
		map[string]int{"alice_ready": 1, "asset_x_avail": 1},
		map[string]int{"alice_locked_x": 1},
		nil,
	)
	n.AddTransition(
		"alice_lock_asset_y",
		map[string]int{"alice_locked_x": 1, "asset_y_avail": 1},
		map[string]int{"alice_settling": 1},
		nil,
	)
	n.AddTransition(
		"alice_release",
		map[string]int{"alice_settling": 1},
		map[string]int{"alice_ready": 1, "asset_x_avail": 1, "asset_y_avail": 1},
		nil,
	)

	n.AddTransition(
		"bob_lock_asset_y",
		map[string]int{"bob_ready": 1, "asset_y_avail": 1},
		map[string]int{"bob_locked_y": 1},
		nil,
	)
	n.AddTransition(
		"bob_lock_asset_x",
		map[string]int{"bob_locked_y": 1, "asset_x_avail": 1},
		map[string]int{"bob_settling": 1},
		nil,
	)
	n.AddTransition(
		"bob_release",
		map[string]int{"bob_settling": 1},
		map[string]int{"bob_ready": 1, "asset_x_avail": 1, "asset_y_avail": 1},
		nil,
	)
	return n
}

// SettlementCertificationReport contrasts formal liveness, Commoner siphon-trap, Farkas P/T conservation,
// and BFS deadlock-trace verification between the guarded Atomic PvP Settlement Net and the Buggy Split-Lock Net.
type SettlementCertificationReport struct {
	Version                        string                     `json:"version"`
	AtomicSiphonTrap               *SiphonTrapReport          `json:"atomic_siphon_trap"`
	AtomicStructuralInvariants     *StructuralInvariantReport `json:"atomic_structural_invariants"`
	AtomicVerification             *VerificationReport        `json:"atomic_verification"`
	AtomicBoundedness              *BoundednessReport         `json:"atomic_boundedness"`
	BuggySiphonTrap                *SiphonTrapReport          `json:"buggy_siphon_trap"`
	BuggyStructuralInvariants      *StructuralInvariantReport `json:"buggy_structural_invariants"`
	BuggyVerification              *VerificationReport        `json:"buggy_verification"`
	BuggyDeadlockTrace             []string                   `json:"buggy_deadlock_trace"`
	BuggyDeadlockMarking           Marking                    `json:"buggy_deadlock_marking"`
	BuggyDeadlockTraceVerified     bool                       `json:"buggy_deadlock_trace_verified"`
	AllCertificatesVerified        bool                       `json:"all_certificates_verified"`
}

// CertifyAtomicSettlementPetriNet certifies Commoner's Siphon-Trap deadlock-freedom, Farkas P/T monetary
// conservation & cycle repeatability, Karp-Miller 1-boundedness, and exhaustive liveness on the multi-party
// PvP escrow/settlement Petri net vs. the buggy unguarded split-lock net (synthesizing and replaying its
// exact shortest deadlock firing trace).
func CertifyAtomicSettlementPetriNet() (*SettlementCertificationReport, error) {
	atomicNet := BuildAtomicPvPSettlementNet()
	buggyNet := BuildBuggySplitLockSettlementNet()

	atomicST, err := VerifyCommonerSiphonTrap(atomicNet)
	if err != nil {
		return nil, err
	}
	atomicInv, err := AnalyzeStructuralInvariants(atomicNet)
	if err != nil {
		return nil, err
	}
	atomicBnd, err := CheckBoundedness(atomicNet)
	if err != nil {
		return nil, err
	}
	atomicVer := atomicNet.Explore(2000)

	buggyST, err := VerifyCommonerSiphonTrap(buggyNet)
	if err != nil {
		return nil, err
	}
	buggyInv, err := AnalyzeStructuralInvariants(buggyNet)
	if err != nil {
		return nil, err
	}
	buggyVer := buggyNet.Explore(2000)

	// Replay synthesized deadlock trace on buggyNet and verify 0 enabled transitions AND drained violating siphon!
	var dlMark Marking
	dlVerified := false
	if !buggyVer.DeadlockFree && len(buggyVer.DeadlockTrace) > 0 {
		if m, ok := simulateTrace(buggyNet, buggyVer.DeadlockTrace); ok {
			dlMark = m
			if len(buggyNet.EnabledTransitions(m)) == 0 && len(buggyST.ViolatingSiphons) > 0 {
				siphonSum := 0
				for _, pID := range buggyST.ViolatingSiphons[0] {
					siphonSum += m[pID]
				}
				dlVerified = siphonSum == 0
			}
		}
	}

	allOK := atomicST.CommonerPropertyHolds &&
		atomicST.StructuralDeadlockFreeProven &&
		atomicInv.IsConservative &&
		atomicInv.IsConsistent &&
		atomicInv.ConservationVerified &&
		atomicBnd.IsBounded &&
		atomicBnd.KBound == 1 &&
		atomicVer.DeadlockFree &&
		atomicVer.QuasiLive &&
		!buggyST.CommonerPropertyHolds &&
		len(buggyST.ViolatingSiphons) > 0 &&
		buggyInv.IsConservative &&
		buggyInv.IsConsistent &&
		!buggyVer.DeadlockFree &&
		dlVerified

	return &SettlementCertificationReport{
		Version:                    Version,
		AtomicSiphonTrap:           atomicST,
		AtomicStructuralInvariants: atomicInv,
		AtomicVerification:         atomicVer,
		AtomicBoundedness:          atomicBnd,
		BuggySiphonTrap:            buggyST,
		BuggyStructuralInvariants:  buggyInv,
		BuggyVerification:          buggyVer,
		BuggyDeadlockTrace:         buggyVer.DeadlockTrace,
		BuggyDeadlockMarking:       dlMark,
		BuggyDeadlockTraceVerified: dlVerified,
		AllCertificatesVerified:    allOK,
	}, nil
}
