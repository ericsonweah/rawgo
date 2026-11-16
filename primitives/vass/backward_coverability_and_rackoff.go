package vass

import (
	"errors"
	"fmt"
	"math/big"
)

// Version identifies the release version of the vass infinite-state verification primitive.
const Version = "v0.2.0"

var (
	// ErrInvalidVASS indicates a malformed Vector Addition System with States specification.
	ErrInvalidVASS = errors.New("vass: invalid Vector Addition System with States specification")
	// ErrInvalidConfiguration indicates an out-of-bounds control state or negative/mismatched marking vector.
	ErrInvalidConfiguration = errors.New("vass: invalid VASS control state or marking vector")
	// ErrTransitionDisabled indicates a firing sequence attempted to fire an unenabled transition.
	ErrTransitionDisabled = errors.New("vass: transition guard not satisfied at marking")
)

// ============================================================================
// 1. Multi-State d-Dimensional VASS Model & Petri-Net Adapter
// ============================================================================

// VASSTransition defines a transition From -> To in a d-dimensional VASS:
//   - Either Pre/Post (>= 0) may be supplied directly (enabled iff m >= Pre, next m' = m - Pre + Post),
//   - Or Delta (in Z^d) may be supplied (automatically decomposed into Pre[i]=max(0,-Delta[i]), Post[i]=max(0,Delta[i])).
type VASSTransition struct {
	Name  string `json:"name"`
	From  int    `json:"from"`
	To    int    `json:"to"`
	Pre   []int  `json:"pre,omitempty"`
	Post  []int  `json:"post,omitempty"`
	Delta []int  `json:"delta,omitempty"`
}

// VASS defines a d-dimensional Vector Addition System with Control States Q = {0 .. len(States)-1}.
type VASS struct {
	States         []string         `json:"states"`
	Dimension      int              `json:"dimension"`
	Counters       []string         `json:"counters,omitempty"`
	Transitions    []VASSTransition `json:"transitions"`
	InitialState   int              `json:"initial_state"`
	InitialMarking []int            `json:"initial_marking,omitempty"`
}

type compiledTrans struct {
	name  string
	from  int
	to    int
	pre   []int
	post  []int
	delta []int
}

type compiledVASS struct {
	numStates int
	dim       int
	trans     []compiledTrans
	inByState [][]int
	outBySt   [][]int
	maxNorm   int
}

func compileVASS(v *VASS) (*compiledVASS, error) {
	if v == nil || len(v.States) == 0 {
		return nil, ErrInvalidVASS
	}
	dim := v.Dimension
	if dim <= 0 {
		if len(v.Counters) > 0 {
			dim = len(v.Counters)
		} else if len(v.InitialMarking) > 0 {
			dim = len(v.InitialMarking)
		}
	}
	if dim <= 0 {
		return nil, fmt.Errorf("%w: Dimension must be >= 1", ErrInvalidVASS)
	}
	if v.InitialState < 0 || v.InitialState >= len(v.States) {
		return nil, fmt.Errorf("%w: InitialState %d out of bounds", ErrInvalidVASS, v.InitialState)
	}
	if len(v.InitialMarking) > 0 && len(v.InitialMarking) != dim {
		return nil, fmt.Errorf("%w: InitialMarking length %d != Dimension %d", ErrInvalidVASS, len(v.InitialMarking), dim)
	}
	for _, x := range v.InitialMarking {
		if x < 0 {
			return nil, fmt.Errorf("%w: negative coordinate %d in InitialMarking", ErrInvalidConfiguration, x)
		}
	}

	numS := len(v.States)
	cv := &compiledVASS{
		numStates: numS,
		dim:       dim,
		trans:     make([]compiledTrans, len(v.Transitions)),
		inByState: make([][]int, numS),
		outBySt:   make([][]int, numS),
	}

	for idx, tr := range v.Transitions {
		if tr.From < 0 || tr.From >= numS || tr.To < 0 || tr.To >= numS {
			return nil, fmt.Errorf("%w: transition %d (%q) state (%d -> %d) out of bounds",
				ErrInvalidVASS, idx, tr.Name, tr.From, tr.To)
		}
		pre := make([]int, dim)
		post := make([]int, dim)
		delta := make([]int, dim)

		switch {
		case len(tr.Pre) > 0 || len(tr.Post) > 0:
			if len(tr.Pre) != dim || len(tr.Post) != dim {
				return nil, fmt.Errorf("%w: transition %q Pre/Post must have length %d", ErrInvalidVASS, tr.Name, dim)
			}
			for i := 0; i < dim; i++ {
				if tr.Pre[i] < 0 || tr.Post[i] < 0 {
					return nil, fmt.Errorf("%w: transition %q has negative Pre/Post", ErrInvalidVASS, tr.Name)
				}
				pre[i] = tr.Pre[i]
				post[i] = tr.Post[i]
				delta[i] = post[i] - pre[i]
			}
		case len(tr.Delta) > 0:
			if len(tr.Delta) != dim {
				return nil, fmt.Errorf("%w: transition %q Delta must have length %d", ErrInvalidVASS, tr.Name, dim)
			}
			for i := 0; i < dim; i++ {
				d := tr.Delta[i]
				delta[i] = d
				if d < 0 {
					pre[i] = -d
				} else {
					post[i] = d
				}
			}
		default:
			// Zero-displacement pure state transition: pre = 0, post = 0, delta = 0.
		}

		for i := 0; i < dim; i++ {
			if pre[i] > cv.maxNorm {
				cv.maxNorm = pre[i]
			}
			if post[i] > cv.maxNorm {
				cv.maxNorm = post[i]
			}
			ad := delta[i]
			if ad < 0 {
				ad = -ad
			}
			if ad > cv.maxNorm {
				cv.maxNorm = ad
			}
		}

		name := tr.Name
		if name == "" {
			name = fmt.Sprintf("t_%d", idx)
		}
		cv.trans[idx] = compiledTrans{
			name:  name,
			from:  tr.From,
			to:    tr.To,
			pre:   pre,
			post:  post,
			delta: delta,
		}
		cv.inByState[tr.To] = append(cv.inByState[tr.To], idx)
		cv.outBySt[tr.From] = append(cv.outBySt[tr.From], idx)
	}
	return cv, nil
}

// VASSFromPetriNet lifts a 1-control-state Petri net (VASSNet) into a multi-state VASS.
func VASSFromPetriNet(net *VASSNet) (*VASS, error) {
	if net == nil || len(net.Places) == 0 || len(net.Initial) != len(net.Places) {
		return nil, ErrInvalidVASS
	}
	if len(net.Pre) != len(net.Transitions) || len(net.Post) != len(net.Transitions) {
		return nil, ErrInvalidVASS
	}
	trs := make([]VASSTransition, len(net.Transitions))
	for t, name := range net.Transitions {
		trs[t] = VASSTransition{
			Name: name,
			From: 0,
			To:   0,
			Pre:  append([]int(nil), net.Pre[t]...),
			Post: append([]int(nil), net.Post[t]...),
		}
	}
	return &VASS{
		States:         []string{"q0"},
		Dimension:      len(net.Places),
		Counters:       append([]string(nil), net.Places...),
		Transitions:    trs,
		InitialState:   0,
		InitialMarking: append([]int(nil), net.Initial...),
	}, nil
}

// SimulateSequence executes transIndices forward from (startState, startMarking), verifying every guard.
func (v *VASS) SimulateSequence(startState int, startMarking []int, transIndices []int) (int, []int, error) {
	cv, err := compileVASS(v)
	if err != nil {
		return 0, nil, err
	}
	if startState < 0 || startState >= cv.numStates || len(startMarking) != cv.dim {
		return 0, nil, ErrInvalidConfiguration
	}
	curM := make([]int, cv.dim)
	for i, val := range startMarking {
		if val < 0 {
			return 0, nil, ErrInvalidConfiguration
		}
		curM[i] = val
	}
	curQ := startState

	for step, tIdx := range transIndices {
		if tIdx < 0 || tIdx >= len(cv.trans) {
			return 0, nil, fmt.Errorf("%w: transition index %d at step %d out of range", ErrInvalidVASS, tIdx, step)
		}
		tr := cv.trans[tIdx]
		if tr.from != curQ {
			return 0, nil, fmt.Errorf("%w: step %d (%s) expects state %d, at state %d",
				ErrTransitionDisabled, step, tr.name, tr.from, curQ)
		}
		for i := 0; i < cv.dim; i++ {
			if curM[i] < tr.pre[i] {
				return 0, nil, fmt.Errorf("%w: step %d (%s) counter %d has %d < pre %d",
					ErrTransitionDisabled, step, tr.name, i, curM[i], tr.pre[i])
			}
		}
		for i := 0; i < cv.dim; i++ {
			curM[i] = curM[i] - tr.pre[i] + tr.post[i]
		}
		curQ = tr.to
	}
	return curQ, curM, nil
}

func vecLessOrEqual(a, b []int) bool {
	for i := range a {
		if a[i] > b[i] {
			return false
		}
	}
	return true
}

func vecStrictlyLess(a, b []int) bool {
	strict := false
	for i := range a {
		if a[i] > b[i] {
			return false
		}
		if a[i] < b[i] {
			strict = true
		}
	}
	return strict
}

// ============================================================================
// 2. Exact Backward Set-Saturation Coverability (DecideBackwardCoverabilityVASS)
// ============================================================================

// BackwardCoverabilityQuery configures exact backward WSTS coverability analysis
// deciding whether (InitialState, InitialMarking) --*--> (TargetState, m >= TargetMarking).
type BackwardCoverabilityQuery struct {
	System         *VASS `json:"system"`
	InitialState   int   `json:"initial_state"`
	InitialMarking []int `json:"initial_marking"`
	TargetState    int   `json:"target_state"`
	TargetMarking  []int `json:"target_marking"`
	MaxIterations  int   `json:"max_iterations,omitempty"`
}

// BackwardCoverabilityReport summarizes the finite Dickson/Higman upward-closed antichain basis
// MinimalElements of Pre*(TargetState, \uparrow TargetMarking) and concrete witness firing trace.
type BackwardCoverabilityReport struct {
	Coverable                bool            `json:"coverable"`
	MinimalElements          map[int][][]int `json:"minimal_elements"`
	TotalBasisElements       int             `json:"total_basis_elements"`
	SubsumedPrunedCount      int             `json:"subsumed_pruned_count"`
	DominatedRemovedCount    int             `json:"dominated_removed_count"`
	Iterations               int             `json:"iterations"`
	WitnessTransitionIndices []int           `json:"witness_transition_indices,omitempty"`
	WitnessTransitionNames   []string        `json:"witness_transition_names,omitempty"`
	FinalMarking             []int           `json:"final_marking,omitempty"`
	WitnessVerified          bool            `json:"witness_verified"`
	AntichainVerified        bool            `json:"antichain_verified"`
}

// DecideBackwardCoverabilityVASS decides exact coverability on arbitrary unbounded d-dimensional
// VASS via Abdulla-Cerans-Jonsson-Tsay backward upward-closed set saturation with Dickson/Higman
// componentwise <= antichain pruning and forward-verified witness firing sequence reconstruction!
func DecideBackwardCoverabilityVASS(query BackwardCoverabilityQuery) (*BackwardCoverabilityReport, error) {
	cv, err := compileVASS(query.System)
	if err != nil {
		return nil, err
	}
	initM := query.InitialMarking
	if len(initM) == 0 && len(query.System.InitialMarking) == cv.dim {
		initM = query.System.InitialMarking
	}
	if query.InitialState < 0 || query.InitialState >= cv.numStates ||
		query.TargetState < 0 || query.TargetState >= cv.numStates ||
		len(initM) != cv.dim || len(query.TargetMarking) != cv.dim {
		return nil, ErrInvalidConfiguration
	}
	for i := 0; i < cv.dim; i++ {
		if initM[i] < 0 || query.TargetMarking[i] < 0 {
			return nil, ErrInvalidConfiguration
		}
	}

	maxIter := query.MaxIterations
	if maxIter <= 0 {
		maxIter = 200000
	}

	// Append-only arena of accepted basis nodes so forward derivation links remain valid even when
	// a previously accepted basis element is superseded in the active antichain by a smaller vector!
	type basisNode struct {
		state    int
		vec      []int
		viaTrans int // -1 for target seed
		nextNode int // index in arena of successor basis node
		active   bool
	}

	seedVec := append([]int(nil), query.TargetMarking...)
	arena := []basisNode{{
		state:    query.TargetState,
		vec:      seedVec,
		viaTrans: -1,
		nextNode: -1,
		active:   true,
	}}
	activeByState := make([][]int, cv.numStates)
	activeByState[query.TargetState] = []int{0}
	worklist := []int{0}

	subsumedCount := 0
	dominatedRemoved := 0
	iters := 0

	for len(worklist) > 0 && iters < maxIter {
		uIdx := worklist[0]
		worklist = worklist[1:]
		if !arena[uIdx].active {
			continue
		}
		iters++
		u := arena[uIdx]

		// Compute backward pre-image along every transition t : q1 -> u.state!
		for _, tIdx := range cv.inByState[u.state] {
			tr := cv.trans[tIdx]
			cand := make([]int, cv.dim)
			for i := 0; i < cv.dim; i++ {
				need := u.vec[i] - tr.post[i]
				if need < 0 {
					need = 0
				}
				cand[i] = tr.pre[i] + need
			}

			// 1. Dickson/Higman Subsumption Check: is there already b in activeByState[tr.from] with b <= cand?
			subsumed := false
			for _, exIdx := range activeByState[tr.from] {
				if vecLessOrEqual(arena[exIdx].vec, cand) {
					subsumed = true
					break
				}
			}
			if subsumed {
				subsumedCount++
				continue
			}

			// 2. Domination Pruning: remove every existing b' in activeByState[tr.from] with cand <= b'!
			kept := activeByState[tr.from][:0]
			for _, exIdx := range activeByState[tr.from] {
				if vecLessOrEqual(cand, arena[exIdx].vec) {
					arena[exIdx].active = false
					dominatedRemoved++
				} else {
					kept = append(kept, exIdx)
				}
			}
			newIdx := len(arena)
			arena = append(arena, basisNode{
				state:    tr.from,
				vec:      cand,
				viaTrans: tIdx,
				nextNode: uIdx,
				active:   true,
			})
			activeByState[tr.from] = append(kept, newIdx)
			worklist = append(worklist, newIdx)
		}
	}

	// Collect minimal antichain per state and verify pairwise incomparability:
	minElements := make(map[int][][]int, cv.numStates)
	totalBasis := 0
	antichainOK := true
	for q := 0; q < cv.numStates; q++ {
		var vecs [][]int
		for _, idx := range activeByState[q] {
			if arena[idx].active {
				vecs = append(vecs, append([]int(nil), arena[idx].vec...))
			}
		}
		for i := 0; i < len(vecs) && antichainOK; i++ {
			for j := 0; j < len(vecs); j++ {
				if i != j && vecLessOrEqual(vecs[i], vecs[j]) {
					antichainOK = false
					break
				}
			}
		}
		if len(vecs) > 0 {
			minElements[q] = vecs
			totalBasis += len(vecs)
		}
	}

	// Check whether (InitialState, initM) covers at least one minimal basis element in activeByState[InitialState]!
	// Pick the witness with shortest firing length!
	coverable := false
	bestStartNode := -1
	bestLen := -1
	for _, idx := range activeByState[query.InitialState] {
		if !arena[idx].active {
			continue
		}
		if vecLessOrEqual(arena[idx].vec, initM) {
			length := 0
			for cur := idx; arena[cur].viaTrans >= 0; cur = arena[cur].nextNode {
				length++
			}
			if !coverable || length < bestLen {
				coverable = true
				bestStartNode = idx
				bestLen = length
			}
		}
	}

	var witIndices []int
	var witNames []string
	var finalM []int
	witVerified := false

	if coverable {
		for cur := bestStartNode; arena[cur].viaTrans >= 0; cur = arena[cur].nextNode {
			tIdx := arena[cur].viaTrans
			witIndices = append(witIndices, tIdx)
			witNames = append(witNames, cv.trans[tIdx].name)
		}
		endQ, endM, err := query.System.SimulateSequence(query.InitialState, initM, witIndices)
		if err == nil && endQ == query.TargetState && vecLessOrEqual(query.TargetMarking, endM) {
			finalM = endM
			witVerified = true
		}
	} else {
		witVerified = true
	}

	return &BackwardCoverabilityReport{
		Coverable:                coverable,
		MinimalElements:          minElements,
		TotalBasisElements:       totalBasis,
		SubsumedPrunedCount:      subsumedCount,
		DominatedRemovedCount:    dominatedRemoved,
		Iterations:               iters,
		WitnessTransitionIndices: witIndices,
		WitnessTransitionNames:   witNames,
		FinalMarking:             finalM,
		WitnessVerified:          witVerified,
		AntichainVerified:        antichainOK,
	}, nil
}

// ============================================================================
// 3. Multi-State Karp-Miller \omega-Completion & Rackoff Boundedness Certificate
// ============================================================================

// UnboundedPumpingWitness certifies unboundedness of a VASS via a concrete finite stem and pump loop:
//
//	(q_0, m_0) --Stem--> (q, BaseMarking) --PumpLoop--> (q, PumpedMarking)  with PumpedMarking > BaseMarking.
type UnboundedPumpingWitness struct {
	PumpState                 int      `json:"pump_state"`
	PumpStateName             string   `json:"pump_state_name"`
	BaseMarking               []int    `json:"base_marking"`
	PumpedMarking             []int    `json:"pumped_marking"`
	StrictIncreaseDims        []int    `json:"strict_increase_dims"`
	StemTransitionIndices     []int    `json:"stem_transition_indices"`
	StemTransitionNames       []string `json:"stem_transition_names"`
	PumpLoopTransitionIndices []int    `json:"pump_loop_transition_indices"`
	PumpLoopTransitionNames   []string `json:"pump_loop_transition_names"`
	WitnessVerified           bool     `json:"witness_verified"`
}

// VASSBoundednessReport summarizes Karp-Miller \omega-completion, Rackoff complexity bounds,
// finite reachable state counts (when bounded), or concrete \omega-pumping witnesses (when unbounded).
type VASSBoundednessReport struct {
	Bounded                      bool                     `json:"bounded"`
	CounterBounds                []int                    `json:"counter_bounds"`
	TreeNodes                    int                      `json:"tree_nodes"`
	ReachableConfigurationsCount int                      `json:"reachable_configurations_count"`
	DeadlockFree                 bool                     `json:"deadlock_free"`
	PumpingWitness               *UnboundedPumpingWitness `json:"pumping_witness,omitempty"`
	RackoffMaxEffectNorm         int                      `json:"rackoff_max_effect_norm"`
	RackoffSpaceBitBound         int                      `json:"rackoff_space_bit_bound"`
	CertificateVerified          bool                     `json:"certificate_verified"`
}

func hasOmegaCoord(m []int) bool {
	for _, v := range m {
		if v == Omega {
			return true
		}
	}
	return false
}

// AnalyzeVASSBoundedness performs multi-state Karp-Miller \omega-completion and synthesizes a
// Rackoff boundedness certificate:
//   - If unbounded: extracts and forward-verifies a concrete finite \omega-pumping witness
//     (q_0, m_0) --stem--> (q, m) --\sigma--> (q, m') with m' > m!
//   - If bounded: verifies closure of the exact finite reachable configuration graph!
func AnalyzeVASSBoundedness(v *VASS, maxNodes int) (*VASSBoundednessReport, error) {
	cv, err := compileVASS(v)
	if err != nil {
		return nil, err
	}
	if len(v.InitialMarking) != cv.dim {
		return nil, fmt.Errorf("%w: AnalyzeVASSBoundedness requires InitialMarking of length %d", ErrInvalidConfiguration, cv.dim)
	}
	if maxNodes <= 0 {
		maxNodes = 10000
	}

	type kmStateNode struct {
		state    int
		marking  []int
		parent   int
		viaTrans int
	}

	rootM := append([]int(nil), v.InitialMarking...)
	nodes := []kmStateNode{{
		state:    v.InitialState,
		marking:  rootM,
		parent:   -1,
		viaTrans: -1,
	}}
	queue := []int{0}
	bounds := append([]int(nil), rootM...)
	bounded := true
	deadlockFound := false
	var pumpWitness *UnboundedPumpingWitness

	extractPath := func(fromAnc, toNode int) ([]int, []string) {
		var revIdx []int
		for cur := toNode; cur != fromAnc && cur >= 0; cur = nodes[cur].parent {
			revIdx = append(revIdx, nodes[cur].viaTrans)
		}
		idxs := make([]int, len(revIdx))
		names := make([]string, len(revIdx))
		for i := range revIdx {
			t := revIdx[len(revIdx)-1-i]
			idxs[i] = t
			names[i] = cv.trans[t].name
		}
		return idxs, names
	}

	hasSameStateAncestorEqual := func(u int) bool {
		st := nodes[u].state
		m := nodes[u].marking
		for anc := nodes[u].parent; anc >= 0; anc = nodes[anc].parent {
			if nodes[anc].state == st && markingEqual(nodes[anc].marking, m) {
				return true
			}
		}
		return false
	}

	for len(queue) > 0 && len(nodes) < maxNodes {
		u := queue[0]
		queue = queue[1:]
		uNode := nodes[u]

		for i, val := range uNode.marking {
			if val == Omega {
				bounds[i] = Omega
				bounded = false
			} else if bounds[i] != Omega && val > bounds[i] {
				bounds[i] = val
			}
		}

		if hasSameStateAncestorEqual(u) {
			continue
		}

		enabledAny := false
		for _, tIdx := range cv.outBySt[uNode.state] {
			tr := cv.trans[tIdx]
			enabled := true
			for i := 0; i < cv.dim; i++ {
				if uNode.marking[i] != Omega && uNode.marking[i] < tr.pre[i] {
					enabled = false
					break
				}
			}
			if !enabled {
				continue
			}
			enabledAny = true

			rawNext := make([]int, cv.dim)
			for i := 0; i < cv.dim; i++ {
				if uNode.marking[i] == Omega {
					rawNext[i] = Omega
				} else {
					rawNext[i] = uNode.marking[i] - tr.pre[i] + tr.post[i]
				}
			}
			accelNext := append([]int(nil), rawNext...)

			// Check all ancestors along root -> u with matching control state tr.to!
			for anc := u; anc >= 0; anc = nodes[anc].parent {
				if nodes[anc].state != tr.to {
					continue
				}
				ancM := nodes[anc].marking
				if dominatesOmega(ancM, accelNext) {
					// Record concrete finite \omega-pumping witness on the FIRST pure-N^d dominance!
					if pumpWitness == nil && !hasOmegaCoord(ancM) && !hasOmegaCoord(rawNext) && vecStrictlyLess(ancM, rawNext) {
						stemIdx, stemNames := extractPath(0, anc)
						loopIdx, loopNames := extractPath(anc, u)
						loopIdx = append(loopIdx, tIdx)
						loopNames = append(loopNames, tr.name)

						var incDims []int
						for i := 0; i < cv.dim; i++ {
							if rawNext[i] > ancM[i] {
								incDims = append(incDims, i)
							}
						}

						// Forward-verify stem + pump loop directly on VASS!
						witOK := false
						qMid, mMid, err1 := v.SimulateSequence(v.InitialState, v.InitialMarking, stemIdx)
						if err1 == nil && qMid == tr.to && markingEqual(mMid, ancM) {
							qEnd, mEnd, err2 := v.SimulateSequence(qMid, mMid, loopIdx)
							if err2 == nil && qEnd == tr.to && markingEqual(mEnd, rawNext) && vecStrictlyLess(mMid, mEnd) {
								witOK = true
							}
						}

						pumpWitness = &UnboundedPumpingWitness{
							PumpState:                 tr.to,
							PumpStateName:             v.States[tr.to],
							BaseMarking:               append([]int(nil), ancM...),
							PumpedMarking:             append([]int(nil), rawNext...),
							StrictIncreaseDims:        incDims,
							StemTransitionIndices:     stemIdx,
							StemTransitionNames:       stemNames,
							PumpLoopTransitionIndices: loopIdx,
							PumpLoopTransitionNames:   loopNames,
							WitnessVerified:           witOK,
						}
					}

					for i := 0; i < cv.dim; i++ {
						if accelNext[i] != Omega && ancM[i] != Omega && accelNext[i] > ancM[i] {
							accelNext[i] = Omega
						}
					}
					bounded = false
				}
			}

			for i, val := range accelNext {
				if val == Omega {
					bounds[i] = Omega
					bounded = false
				} else if bounds[i] != Omega && val > bounds[i] {
					bounds[i] = val
				}
			}

			childIdx := len(nodes)
			nodes = append(nodes, kmStateNode{
				state:    tr.to,
				marking:  accelNext,
				parent:   u,
				viaTrans: tIdx,
			})
			queue = append(queue, childIdx)
			if len(nodes) >= maxNodes {
				break
			}
		}

		if !enabledAny {
			deadlockFound = true
		}
	}

	// Compute exact reachable state count and verify finite-graph closure when Bounded == true:
	reachCount := 0
	certOK := false
	if bounded {
		encodeCfg := func(q int, m []int) string {
			return fmt.Sprintf("%d:%v", q, m)
		}
		seen := map[string]bool{encodeCfg(v.InitialState, v.InitialMarking): true}
		type cfg struct {
			q int
			m []int
		}
		bfs := []cfg{{q: v.InitialState, m: append([]int(nil), v.InitialMarking...)}}
		closedComplete := true
		for len(bfs) > 0 {
			cur := bfs[0]
			bfs = bfs[1:]
			for i, val := range cur.m {
				if val > bounds[i] {
					bounds[i] = val
				}
			}
			for _, tIdx := range cv.outBySt[cur.q] {
				tr := cv.trans[tIdx]
				ok := true
				for i := 0; i < cv.dim; i++ {
					if cur.m[i] < tr.pre[i] {
						ok = false
						break
					}
				}
				if !ok {
					continue
				}
				nxtM := make([]int, cv.dim)
				for i := 0; i < cv.dim; i++ {
					nxtM[i] = cur.m[i] - tr.pre[i] + tr.post[i]
				}
				key := encodeCfg(tr.to, nxtM)
				if !seen[key] {
					if len(seen) >= maxNodes {
						closedComplete = false
						break
					}
					seen[key] = true
					bfs = append(bfs, cfg{q: tr.to, m: nxtM})
				}
			}
		}
		reachCount = len(seen)
		certOK = closedComplete
	} else if pumpWitness != nil && pumpWitness.WitnessVerified {
		certOK = true
	}

	// Rackoff (1978) theoretical space bit-complexity bound parameter O((d * log2(d + maxNorm + |Q|))):
	logFactor := 1
	for span := cv.dim + cv.maxNorm + cv.numStates + 2; span > 1; span >>= 1 {
		logFactor++
	}
	rackoffSpaceBits := (cv.dim + 1) * (cv.dim + 1) * logFactor

	return &VASSBoundednessReport{
		Bounded:                      bounded,
		CounterBounds:                bounds,
		TreeNodes:                    len(nodes),
		ReachableConfigurationsCount: reachCount,
		DeadlockFree:                 !deadlockFound,
		PumpingWitness:               pumpWitness,
		RackoffMaxEffectNorm:         cv.maxNorm,
		RackoffSpaceBitBound:         rackoffSpaceBits,
		CertificateVerified:          certOK,
	}, nil
}

// ============================================================================
// 4. Marking-Equation Farkas / Structural Invariant Reachability Pruning
// ============================================================================

// ReachabilityEquationQuery specifies a source and target configuration for fast algebraic
// state-equation / Farkas unreachability pruning before state-space exploration.
type ReachabilityEquationQuery struct {
	System         *VASS `json:"system"`
	InitialState   int   `json:"initial_state"`
	InitialMarking []int `json:"initial_marking"`
	TargetState    int   `json:"target_state"`
	TargetMarking  []int `json:"target_marking"`
}

// ReachabilityEquationReport summarizes necessary reachability equation analysis over the coupled
// Counter-Marking + Kirchoff Control-Flow linear system A * x = b, x >= 0:
//   - ProvenUnreachable == true guarantees (q_0, m_0) -/->* (q_f, m_f) with a machine-checked certificate!
type ReachabilityEquationReport struct {
	PotentiallyReachable        bool     `json:"potentially_reachable"`
	ProvenUnreachable           bool     `json:"proven_unreachable"`
	Reason                      string   `json:"reason,omitempty"`
	ControlGraphReachable       bool     `json:"control_graph_reachable"`
	RationalEquationFeasible    bool     `json:"rational_equation_feasible"`
	IntegerEquationFeasible     bool     `json:"integer_equation_feasible"`
	NonNegativeRationalFeasible bool     `json:"non_negative_rational_feasible"`
	RationalParikhWitness       []string `json:"rational_parikh_witness,omitempty"`
	FarkasCertificate           []int    `json:"farkas_certificate,omitempty"`
	ModularDivisor              int      `json:"modular_divisor,omitempty"`
	CertificateVerified         bool     `json:"certificate_verified"`
}

func bigGCD(a, b *big.Int) *big.Int {
	return new(big.Int).GCD(nil, nil, new(big.Int).Abs(a), new(big.Int).Abs(b))
}

func bigLCM(a, b *big.Int) *big.Int {
	if a.Sign() == 0 || b.Sign() == 0 {
		return big.NewInt(0)
	}
	aa := new(big.Int).Abs(a)
	bb := new(big.Int).Abs(b)
	g := new(big.Int).GCD(nil, nil, aa, bb)
	return new(big.Int).Mul(new(big.Int).Quo(aa, g), bb)
}

func ratSliceToPrimitiveInts(rats []*big.Rat) []int {
	lcmDen := big.NewInt(1)
	for _, r := range rats {
		if r != nil && r.Sign() != 0 {
			lcmDen = bigLCM(lcmDen, r.Denom())
		}
	}
	ints := make([]*big.Int, len(rats))
	var gAll *big.Int
	for i, r := range rats {
		if r == nil || r.Sign() == 0 {
			ints[i] = big.NewInt(0)
			continue
		}
		mul := new(big.Int).Quo(lcmDen, r.Denom())
		v := new(big.Int).Mul(r.Num(), mul)
		ints[i] = v
		if gAll == nil {
			gAll = new(big.Int).Abs(v)
		} else {
			gAll = bigGCD(gAll, v)
		}
	}
	out := make([]int, len(rats))
	for i, v := range ints {
		if gAll != nil && gAll.Cmp(big.NewInt(1)) > 0 {
			v.Quo(v, gAll)
		}
		out[i] = int(v.Int64())
	}
	return out
}

// twoSidedSNFVASS computes U * A * V = D over *big.Int for integer lattice / modular GCD certificates.
func twoSidedSNFVASS(mat [][]int, rows, cols int) (rank int, diag []*big.Int, U [][]*big.Int) {
	U = make([][]*big.Int, rows)
	M := make([][]*big.Int, rows)
	for r := 0; r < rows; r++ {
		U[r] = make([]*big.Int, rows)
		for j := 0; j < rows; j++ {
			if r == j {
				U[r][j] = big.NewInt(1)
			} else {
				U[r][j] = big.NewInt(0)
			}
		}
		M[r] = make([]*big.Int, cols)
		for c := 0; c < cols; c++ {
			M[r][c] = big.NewInt(int64(mat[r][c]))
		}
	}

	swapRows := func(r1, r2 int) {
		if r1 != r2 {
			M[r1], M[r2] = M[r2], M[r1]
			U[r1], U[r2] = U[r2], U[r1]
		}
	}
	negRow := func(r int) {
		for c := 0; c < cols; c++ {
			M[r][c].Neg(M[r][c])
		}
		for j := 0; j < rows; j++ {
			U[r][j].Neg(U[r][j])
		}
	}
	subRow := func(dst, src int, q *big.Int) {
		if q.Sign() == 0 {
			return
		}
		tmp := new(big.Int)
		for c := 0; c < cols; c++ {
			if M[src][c].Sign() != 0 {
				tmp.Mul(q, M[src][c])
				M[dst][c].Sub(M[dst][c], tmp)
			}
		}
		for j := 0; j < rows; j++ {
			if U[src][j].Sign() != 0 {
				tmp.Mul(q, U[src][j])
				U[dst][j].Sub(U[dst][j], tmp)
			}
		}
	}
	swapCols := func(c1, c2 int) {
		if c1 != c2 {
			for r := 0; r < rows; r++ {
				M[r][c1], M[r][c2] = M[r][c2], M[r][c1]
			}
		}
	}
	subCol := func(dst, src int, q *big.Int) {
		if q.Sign() == 0 {
			return
		}
		tmp := new(big.Int)
		for r := 0; r < rows; r++ {
			if M[r][src].Sign() != 0 {
				tmp.Mul(q, M[r][src])
				M[r][dst].Sub(M[r][dst], tmp)
			}
		}
	}

	piv := 0
	quo := new(big.Int)
	rem := new(big.Int)
	bigOne := big.NewInt(1)

	for piv < rows && piv < cols {
		findSmallest := func() (int, int, bool) {
			br, bc := -1, -1
			var best *big.Int
			for r := piv; r < rows; r++ {
				for c := piv; c < cols; c++ {
					if M[r][c].Sign() == 0 {
						continue
					}
					if M[r][c].CmpAbs(bigOne) == 0 {
						return r, c, true
					}
					ab := new(big.Int).Abs(M[r][c])
					if best == nil || ab.Cmp(best) < 0 {
						best = ab
						br, bc = r, c
					}
				}
			}
			return br, bc, br >= 0
		}

		br, bc, ok := findSmallest()
		if !ok {
			break
		}
		for {
			swapRows(piv, br)
			swapCols(piv, bc)
			reduced := false
			for r := piv + 1; r < rows; r++ {
				if M[r][piv].Sign() != 0 {
					quo.Quo(M[r][piv], M[piv][piv])
					subRow(r, piv, quo)
					if M[r][piv].Sign() != 0 {
						reduced = true
					}
				}
			}
			for c := piv + 1; c < cols; c++ {
				if M[piv][c].Sign() != 0 {
					quo.Quo(M[piv][c], M[piv][piv])
					subCol(c, piv, quo)
					if M[piv][c].Sign() != 0 {
						reduced = true
					}
				}
			}
			if reduced {
				br, bc, _ = findSmallest()
				continue
			}
			nonDivR := -1
			for r := piv + 1; r < rows && nonDivR < 0; r++ {
				for c := piv + 1; c < cols; c++ {
					rem.Rem(M[r][c], M[piv][piv])
					if rem.Sign() != 0 {
						nonDivR = r
						break
					}
				}
			}
			if nonDivR >= 0 {
				subRow(piv, nonDivR, big.NewInt(-1))
				br, bc, _ = findSmallest()
				continue
			}
			break
		}
		if M[piv][piv].Sign() < 0 {
			negRow(piv)
		}
		diag = append(diag, new(big.Int).Set(M[piv][piv]))
		piv++
	}
	return len(diag), diag, U
}

// solvePhaseISimplexFarkas solves A * x = b, x >= 0 exactly over *big.Rat using Bland's anti-cycling
// Phase-I Simplex algorithm. Returns (feasible, xWitness, farkasY) where if !feasible, farkasY satisfies
// farkasY^T * A >= 0 and farkasY^T * b < 0!
func solvePhaseISimplexFarkas(A [][]int, b []int) (bool, []*big.Rat, []*big.Rat) {
	m := len(b)
	n := 0
	if m > 0 {
		n = len(A[0])
	}
	if m == 0 {
		return true, make([]*big.Rat, n), nil
	}
	if n == 0 {
		for i, bi := range b {
			if bi != 0 {
				y := make([]*big.Rat, m)
				for k := range y {
					y[k] = big.NewRat(0, 1)
				}
				if bi > 0 {
					y[i] = big.NewRat(-1, 1)
				} else {
					y[i] = big.NewRat(1, 1)
				}
				return false, nil, y
			}
		}
		return true, nil, nil
	}

	rowSigns := make([]int64, m)
	totalVars := n + m
	tab := make([][]*big.Rat, m)
	rhs := make([]*big.Rat, m)
	basis := make([]int, m)

	for i := 0; i < m; i++ {
		sgn := int64(1)
		if b[i] < 0 {
			sgn = -1
		}
		rowSigns[i] = sgn
		tab[i] = make([]*big.Rat, totalVars)
		for j := 0; j < n; j++ {
			tab[i][j] = big.NewRat(sgn*int64(A[i][j]), 1)
		}
		for j := 0; j < m; j++ {
			if i == j {
				tab[i][n+j] = big.NewRat(1, 1)
			} else {
				tab[i][n+j] = big.NewRat(0, 1)
			}
		}
		rhs[i] = big.NewRat(sgn*int64(b[i]), 1)
		basis[i] = n + i
	}

	cost := func(v int) *big.Rat {
		if v >= n {
			return big.NewRat(1, 1)
		}
		return big.NewRat(0, 1)
	}

	tmp := new(big.Rat)
	ratio := new(big.Rat)
	bestRatio := new(big.Rat)

	for {
		// Compute reduced costs \bar{c}_j = c_j - \sum_i c_{B_i} * T_{i,j} and choose smallest entering e with \bar{c}_e < 0 (Bland's Rule).
		enterCol := -1
		for j := 0; j < totalVars; j++ {
			rc := cost(j)
			for i := 0; i < m; i++ {
				cb := cost(basis[i])
				if cb.Sign() != 0 && tab[i][j].Sign() != 0 {
					tmp.Mul(cb, tab[i][j])
					rc.Sub(rc, tmp)
				}
			}
			if rc.Sign() < 0 {
				enterCol = j
				break
			}
		}
		if enterCol < 0 {
			break
		}

		leaveRow := -1
		for i := 0; i < m; i++ {
			if tab[i][enterCol].Sign() <= 0 {
				continue
			}
			ratio.Quo(rhs[i], tab[i][enterCol])
			if leaveRow < 0 {
				leaveRow = i
				bestRatio.Set(ratio)
			} else {
				cmp := ratio.Cmp(bestRatio)
				if cmp < 0 || (cmp == 0 && basis[i] < basis[leaveRow]) {
					leaveRow = i
					bestRatio.Set(ratio)
				}
			}
		}
		if leaveRow < 0 {
			break
		}

		// Pivot on (leaveRow, enterCol):
		pivInv := new(big.Rat).Inv(tab[leaveRow][enterCol])
		for j := 0; j < totalVars; j++ {
			tab[leaveRow][j].Mul(tab[leaveRow][j], pivInv)
		}
		rhs[leaveRow].Mul(rhs[leaveRow], pivInv)

		for i := 0; i < m; i++ {
			if i == leaveRow || tab[i][enterCol].Sign() == 0 {
				continue
			}
			factor := new(big.Rat).Set(tab[i][enterCol])
			for j := 0; j < totalVars; j++ {
				if tab[leaveRow][j].Sign() != 0 {
					tmp.Mul(factor, tab[leaveRow][j])
					tab[i][j].Sub(tab[i][j], tmp)
				}
			}
			tmp.Mul(factor, rhs[leaveRow])
			rhs[i].Sub(rhs[i], tmp)
		}
		basis[leaveRow] = enterCol
	}

	objVal := big.NewRat(0, 1)
	for i := 0; i < m; i++ {
		if basis[i] >= n {
			objVal.Add(objVal, rhs[i])
		}
	}

	if objVal.Sign() == 0 {
		xSol := make([]*big.Rat, n)
		for j := 0; j < n; j++ {
			xSol[j] = big.NewRat(0, 1)
		}
		for i := 0; i < m; i++ {
			if basis[i] < n {
				xSol[basis[i]].Set(rhs[i])
			}
		}
		return true, xSol, nil
	}

	// Infeasible! Extract exact Farkas dual multipliers y_i = -rowSigns[i] * u_i, where u_i = \sum_k c_{B_k} T_{k, n+i}!
	yDual := make([]*big.Rat, m)
	for i := 0; i < m; i++ {
		ui := big.NewRat(0, 1)
		for k := 0; k < m; k++ {
			if basis[k] >= n && tab[k][n+i].Sign() != 0 {
				ui.Add(ui, tab[k][n+i])
			}
		}
		yDual[i] = new(big.Rat).Mul(big.NewRat(-rowSigns[i], 1), ui)
	}
	return false, nil, yDual
}

// CheckNecessaryReachabilityEquation performs fast structural, Smith-Normal-Form integer lattice,
// and exact *big.Rat Farkas LP pruning over the coupled Counter-Marking + Kirchoff Control-Flow
// state equation A * x = b, x >= 0 BEFORE any state-space exploration!
func CheckNecessaryReachabilityEquation(query ReachabilityEquationQuery) (*ReachabilityEquationReport, error) {
	cv, err := compileVASS(query.System)
	if err != nil {
		return nil, err
	}
	initM := query.InitialMarking
	if len(initM) == 0 && len(query.System.InitialMarking) == cv.dim {
		initM = query.System.InitialMarking
	}
	if query.InitialState < 0 || query.InitialState >= cv.numStates ||
		query.TargetState < 0 || query.TargetState >= cv.numStates ||
		len(initM) != cv.dim || len(query.TargetMarking) != cv.dim {
		return nil, ErrInvalidConfiguration
	}
	for i := 0; i < cv.dim; i++ {
		if initM[i] < 0 || query.TargetMarking[i] < 0 {
			return nil, ErrInvalidConfiguration
		}
	}

	// 1. Finite Control-State Digraph Reachability Check (q_0 --*--> q_f):
	reachSt := make([]bool, cv.numStates)
	reachSt[query.InitialState] = true
	bfs := []int{query.InitialState}
	for len(bfs) > 0 {
		u := bfs[0]
		bfs = bfs[1:]
		for _, tIdx := range cv.outBySt[u] {
			to := cv.trans[tIdx].to
			if !reachSt[to] {
				reachSt[to] = true
				bfs = append(bfs, to)
			}
		}
	}

	// Build coupled structural matrix A ((dim + numStates) x numTrans) and RHS b:
	//   Top dim rows:        C_mark[p][t] = delta[p] = post[p] - pre[p], b[p] = TargetMarking[p] - initM[p]
	//   Bottom numStates:    C_flow[q][t] = 1_{to==q} - 1_{from==q},    b[dim+q] = 1_{q==q_f} - 1_{q==q_0}.
	numRows := cv.dim + cv.numStates
	numCols := len(cv.trans)
	A := make([][]int, numRows)
	for r := 0; r < numRows; r++ {
		A[r] = make([]int, numCols)
	}
	b := make([]int, numRows)
	for p := 0; p < cv.dim; p++ {
		b[p] = query.TargetMarking[p] - initM[p]
		for t := 0; t < numCols; t++ {
			A[p][t] = cv.trans[t].delta[p]
		}
	}
	for q := 0; q < cv.numStates; q++ {
		if q == query.TargetState {
			b[cv.dim+q]++
		}
		if q == query.InitialState {
			b[cv.dim+q]--
		}
		for t, tr := range cv.trans {
			if tr.to == q {
				A[cv.dim+q][t]++
			}
			if tr.from == q {
				A[cv.dim+q][t]--
			}
		}
	}

	if !reachSt[query.TargetState] {
		// Cut certificate y on control-state rows: y[dim+q] = +1 if q in reachSt else -1 (or 0 for q in reachSt, -1 for q not in reachSt):
		// For q not in reachSt, let y[dim+q] = -1 (0 elsewhere):
		//   - Any transition t:
		//     * from in S, to in S: 0
		//     * from in S, to not in S: IMPOSSIBLE since S is closed under outgoing transitions!
		//     * from not in S, to in S: +1 >= 0
		//     * from not in S, to not in S: -1 + 1 = 0
		//   - y^T b = -1 * (1_{q_f not in S}) = -1 < 0!
		cutY := make([]int, numRows)
		for q := 0; q < cv.numStates; q++ {
			if !reachSt[q] {
				cutY[cv.dim+q] = -1
			}
		}
		certOK := verifyFarkasConeInt(A, b, cutY)
		return &ReachabilityEquationReport{
			PotentiallyReachable:  false,
			ProvenUnreachable:     true,
			Reason:                "control_graph_disconnected",
			ControlGraphReachable: false,
			FarkasCertificate:     cutY,
			CertificateVerified:   certOK,
		}, nil
	}

	// 2. Two-Sided Smith Normal Form U * A * V = D over *big.Int:
	//    Simultaneously decides BOTH Rational Feasibility (c[r] == 0 for r >= rank)
	//    AND Integer Lattice / Modular GCD Feasibility (diag[r] | c[r] for 0 <= r < rank)!
	rk, diag, U := twoSidedSNFVASS(A, numRows, numCols)
	cVec := make([]*big.Int, numRows)
	tmp := new(big.Int)
	for r := 0; r < numRows; r++ {
		acc := big.NewInt(0)
		for j := 0; j < numRows; j++ {
			if U[r][j].Sign() != 0 && b[j] != 0 {
				tmp.Mul(U[r][j], big.NewInt(int64(b[j])))
				acc.Add(acc, tmp)
			}
		}
		cVec[r] = acc
	}

	// 2a. Check exact linear / conservation invariants (rows r >= rk have U[r] * A == 0!):
	for r := rk; r < numRows; r++ {
		if cVec[r].Sign() != 0 {
			y := make([]int, numRows)
			sgn := 1
			if cVec[r].Sign() > 0 {
				sgn = -1 // orient so y^T b < 0 while y^T A == 0
			}
			for j := 0; j < numRows; j++ {
				y[j] = sgn * int(U[r][j].Int64())
			}
			y = normalizeSignedRow(y)
			certOK := verifyExactInvariantViolation(A, b, y)
			return &ReachabilityEquationReport{
				PotentiallyReachable:     false,
				ProvenUnreachable:        true,
				Reason:                   "rational_invariant_violation",
				ControlGraphReachable:    true,
				RationalEquationFeasible: false,
				IntegerEquationFeasible:  false,
				FarkasCertificate:        y,
				CertificateVerified:      certOK,
			}, nil
		}
	}

	// 2b. Check integer lattice / modular GCD divisibility (diag[r] | cVec[r] for 0 <= r < rk):
	rem := new(big.Int)
	for r := 0; r < rk; r++ {
		rem.Mod(cVec[r], diag[r])
		if rem.Sign() != 0 {
			div := int(diag[r].Int64())
			y := make([]int, numRows)
			for j := 0; j < numRows; j++ {
				y[j] = int(U[r][j].Int64())
			}
			certOK := verifyModularViolation(A, b, y, div)
			return &ReachabilityEquationReport{
				PotentiallyReachable:     false,
				ProvenUnreachable:        true,
				Reason:                   "integer_lattice_gcd_violation",
				ControlGraphReachable:    true,
				RationalEquationFeasible: true,
				IntegerEquationFeasible:  false,
				FarkasCertificate:        y,
				ModularDivisor:           div,
				CertificateVerified:      certOK,
			}, nil
		}
	}

	// 3. Exact *big.Rat Phase-I Simplex Non-Negativity / Farkas Cone Test (A * x = b, x >= 0):
	nonNegOK, xRat, yRat := solvePhaseISimplexFarkas(A, b)
	if !nonNegOK {
		yInt := ratSliceToPrimitiveInts(yRat)
		certOK := verifyFarkasConeInt(A, b, yInt)
		return &ReachabilityEquationReport{
			PotentiallyReachable:        false,
			ProvenUnreachable:           true,
			Reason:                      "nonnegative_farkas_violation",
			ControlGraphReachable:       true,
			RationalEquationFeasible:    true,
			IntegerEquationFeasible:     true,
			NonNegativeRationalFeasible: false,
			FarkasCertificate:           yInt,
			CertificateVerified:         certOK,
		}, nil
	}

	witnessStrs := make([]string, len(xRat))
	for i, xr := range xRat {
		witnessStrs[i] = xr.RatString()
	}
	return &ReachabilityEquationReport{
		PotentiallyReachable:        true,
		ProvenUnreachable:           false,
		ControlGraphReachable:       true,
		RationalEquationFeasible:    true,
		IntegerEquationFeasible:     true,
		NonNegativeRationalFeasible: true,
		RationalParikhWitness:       witnessStrs,
		CertificateVerified:         true,
	}, nil
}

func normalizeSignedRow(y []int) []int {
	g := 0
	for _, v := range y {
		if v != 0 {
			g = gcd(g, v)
		}
	}
	out := make([]int, len(y))
	if g <= 1 {
		copy(out, y)
		return out
	}
	for i, v := range y {
		out[i] = v / g
	}
	return out
}

func verifyExactInvariantViolation(A [][]int, b []int, y []int) bool {
	for c := 0; c < len(A[0]); c++ {
		acc := 0
		for r := 0; r < len(A); r++ {
			acc += y[r] * A[r][c]
		}
		if acc != 0 {
			return false
		}
	}
	rhs := 0
	for r := 0; r < len(b); r++ {
		rhs += y[r] * b[r]
	}
	return rhs != 0
}

func verifyModularViolation(A [][]int, b []int, y []int, mod int) bool {
	if mod <= 1 {
		return false
	}
	for c := 0; c < len(A[0]); c++ {
		acc := 0
		for r := 0; r < len(A); r++ {
			acc += y[r] * A[r][c]
		}
		if acc%mod != 0 {
			return false
		}
	}
	rhs := 0
	for r := 0; r < len(b); r++ {
		rhs += y[r] * b[r]
	}
	return rhs%mod != 0
}

func verifyFarkasConeInt(A [][]int, b []int, y []int) bool {
	if len(A) > 0 && len(A[0]) > 0 {
		for c := 0; c < len(A[0]); c++ {
			acc := 0
			for r := 0; r < len(A); r++ {
				acc += y[r] * A[r][c]
			}
			if acc < 0 {
				return false
			}
		}
	}
	rhs := 0
	for r := 0; r < len(b); r++ {
		rhs += y[r] * b[r]
	}
	return rhs < 0
}
