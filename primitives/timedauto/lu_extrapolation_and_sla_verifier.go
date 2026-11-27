package timedauto

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrInvalidTrace indicates that a concrete timed execution trace violates an automaton invariant, guard, reset, urgency, or target condition.
	ErrInvalidTrace = errors.New("timedauto: concrete timed trace replay verification failed")
	// ErrInvalidComposition indicates an invalid network of timed automata for parallel product composition.
	ErrInvalidComposition = errors.New("timedauto: invalid parallel timed automata composition")
)

// NoClockBound represents -infinity in Behrmann-Bouyer-Larsen-Pelanek LU-extrapolation
// (indicating a clock has no active lower or upper comparison bound from a location onward).
const NoClockBound = -1

// ExtrapolationMode selects the symbolic zone normalization operator during state-space exploration.
type ExtrapolationMode string

const (
	// ExtrapolationExtraLUPlus uses Behrmann-Bouyer-Larsen-Pelanek per-location Extra_{LU}^+ with dead-clock reduction.
	ExtrapolationExtraLUPlus ExtrapolationMode = "ExtraLUPlus"
	// ExtrapolationNormalizeK uses isotropic global ceiling k-normalization (NormalizeK).
	ExtrapolationNormalizeK ExtrapolationMode = "NormalizeK"
)

// ClockLUBounds stores per-location static lower bounds L(x), upper bounds U(x), and inactive (dead) clocks
// computed via backward control-flow fixpoint analysis.
type ClockLUBounds struct {
	Clocks     []string            `json:"clocks"`
	L          map[string][]int    `json:"l"`
	U          map[string][]int    `json:"u"`
	DeadClocks map[string][]string `json:"dead_clocks"`
	GlobalMaxK int                 `json:"global_max_k"`
}

func validConstraintOp(op string) bool {
	switch op {
	case "<=", "<", ">=", ">", "==":
		return true
	default:
		return false
	}
}

func validateAutomaton(ta *TimedAutomaton) (map[string]int, map[string]Location, error) {
	if ta == nil || len(ta.Locations) == 0 || ta.InitialLocation == "" {
		return nil, nil, ErrInvalidAutomaton
	}
	clockIdx := make(map[string]int, len(ta.Clocks))
	for i, c := range ta.Clocks {
		if c == "" {
			return nil, nil, fmt.Errorf("%w: empty clock name", ErrInvalidAutomaton)
		}
		if _, dup := clockIdx[c]; dup {
			return nil, nil, fmt.Errorf("%w: duplicate clock %q", ErrInvalidAutomaton, c)
		}
		clockIdx[c] = i + 1
	}
	locMap := make(map[string]Location, len(ta.Locations))
	for _, l := range ta.Locations {
		if l.Name == "" {
			return nil, nil, fmt.Errorf("%w: empty location name", ErrInvalidAutomaton)
		}
		if _, dup := locMap[l.Name]; dup {
			return nil, nil, fmt.Errorf("%w: duplicate location %q", ErrInvalidAutomaton, l.Name)
		}
		for _, inv := range l.Invariants {
			if _, ok := clockIdx[inv.Clock]; !ok || !validConstraintOp(inv.Op) || inv.Bound < 0 {
				return nil, nil, fmt.Errorf("%w: invalid invariant %+v at %q", ErrInvalidAutomaton, inv, l.Name)
			}
		}
		locMap[l.Name] = l
	}
	if _, ok := locMap[ta.InitialLocation]; !ok {
		return nil, nil, fmt.Errorf("%w: unknown initial location %q", ErrInvalidAutomaton, ta.InitialLocation)
	}
	for _, e := range ta.Edges {
		if _, ok := locMap[e.Source]; !ok {
			return nil, nil, fmt.Errorf("%w: unknown edge source %q", ErrInvalidAutomaton, e.Source)
		}
		if _, ok := locMap[e.Target]; !ok {
			return nil, nil, fmt.Errorf("%w: unknown edge target %q", ErrInvalidAutomaton, e.Target)
		}
		for _, g := range e.Guards {
			if _, ok := clockIdx[g.Clock]; !ok || !validConstraintOp(g.Op) || g.Bound < 0 {
				return nil, nil, fmt.Errorf("%w: invalid guard %+v on %s->%s", ErrInvalidAutomaton, g, e.Source, e.Target)
			}
		}
		for _, r := range e.Resets {
			if _, ok := clockIdx[r]; !ok {
				return nil, nil, fmt.Errorf("%w: unknown reset clock %q on %s->%s", ErrInvalidAutomaton, r, e.Source, e.Target)
			}
		}
	}
	return clockIdx, locMap, nil
}

func accumulateConstraintLU(c ClockConstraint, clockIdx map[string]int, lArr, uArr []int, globalMax *int) error {
	idx1, ok := clockIdx[c.Clock]
	if !ok || !validConstraintOp(c.Op) || c.Bound < 0 {
		return fmt.Errorf("%w: invalid clock constraint %+v", ErrInvalidAutomaton, c)
	}
	pos := idx1 - 1
	if c.Bound > *globalMax {
		*globalMax = c.Bound
	}
	switch c.Op {
	case "<=", "<":
		if c.Bound > uArr[pos] {
			uArr[pos] = c.Bound
		}
	case ">=", ">":
		if c.Bound > lArr[pos] {
			lArr[pos] = c.Bound
		}
	case "==":
		if c.Bound > lArr[pos] {
			lArr[pos] = c.Bound
		}
		if c.Bound > uArr[pos] {
			uArr[pos] = c.Bound
		}
	}
	return nil
}

// ComputeLocationLUBounds performs backward static control-flow fixpoint analysis over ta
// (plus any optional target-location safety guards) to compute exact per-location lower L(x)
// and upper U(x) clock bounds and identify dead/inactive clocks (L(x) == -1 && U(x) == -1).
func ComputeLocationLUBounds(ta *TimedAutomaton, extraLocGuards ...map[string][]ClockConstraint) (*ClockLUBounds, error) {
	clockIdx, locMap, err := validateAutomaton(ta)
	if err != nil {
		return nil, err
	}
	numClocks := len(ta.Clocks)
	lMap := make(map[string][]int, len(ta.Locations))
	uMap := make(map[string][]int, len(ta.Locations))
	globalMax := 0

	for _, loc := range ta.Locations {
		lArr := make([]int, numClocks)
		uArr := make([]int, numClocks)
		for i := 0; i < numClocks; i++ {
			lArr[i] = NoClockBound
			uArr[i] = NoClockBound
		}
		for _, inv := range loc.Invariants {
			if err := accumulateConstraintLU(inv, clockIdx, lArr, uArr, &globalMax); err != nil {
				return nil, err
			}
		}
		lMap[loc.Name] = lArr
		uMap[loc.Name] = uArr
	}

	for _, extra := range extraLocGuards {
		for locName, cs := range extra {
			if _, ok := locMap[locName]; !ok {
				return nil, fmt.Errorf("%w: unknown extra guard location %q", ErrInvalidAutomaton, locName)
			}
			for _, c := range cs {
				if err := accumulateConstraintLU(c, clockIdx, lMap[locName], uMap[locName], &globalMax); err != nil {
					return nil, err
				}
			}
		}
	}

	// Outgoing edge guards are tested at edge.Source BEFORE resets.
	edgeResetMask := make([][]bool, len(ta.Edges))
	for eIdx, edge := range ta.Edges {
		for _, g := range edge.Guards {
			if err := accumulateConstraintLU(g, clockIdx, lMap[edge.Source], uMap[edge.Source], &globalMax); err != nil {
				return nil, err
			}
		}
		mask := make([]bool, numClocks)
		for _, r := range edge.Resets {
			mask[clockIdx[r]-1] = true
		}
		edgeResetMask[eIdx] = mask
	}

	// Backward dataflow fixpoint across control-flow edges (killing bounds of clocks reset on the edge).
	changed := true
	for changed {
		changed = false
		for eIdx, edge := range ta.Edges {
			srcL := lMap[edge.Source]
			srcU := uMap[edge.Source]
			dstL := lMap[edge.Target]
			dstU := uMap[edge.Target]
			resets := edgeResetMask[eIdx]
			for c := 0; c < numClocks; c++ {
				if resets[c] {
					continue
				}
				if dstL[c] > srcL[c] {
					srcL[c] = dstL[c]
					changed = true
				}
				if dstU[c] > srcU[c] {
					srcU[c] = dstU[c]
					changed = true
				}
			}
		}
	}

	dead := make(map[string][]string, len(ta.Locations))
	for _, loc := range ta.Locations {
		var dc []string
		lArr := lMap[loc.Name]
		uArr := uMap[loc.Name]
		for c := 0; c < numClocks; c++ {
			if lArr[c] == NoClockBound && uArr[c] == NoClockBound {
				dc = append(dc, ta.Clocks[c])
			}
		}
		dead[loc.Name] = dc
	}

	return &ClockLUBounds{
		Clocks:     append([]string(nil), ta.Clocks...),
		L:          lMap,
		U:          uMap,
		DeadClocks: dead,
		GlobalMaxK: globalMax,
	}, nil
}

func lookupLUBound(bounds []int, dim int, clockIdx int) int {
	if clockIdx == 0 {
		return 0
	}
	if len(bounds) == dim {
		return bounds[clockIdx]
	}
	if clockIdx-1 >= 0 && clockIdx-1 < len(bounds) {
		return bounds[clockIdx-1]
	}
	return NoClockBound
}

// NormalizeExtraLUPlus applies Behrmann-Bouyer-Larsen-Pelanek Extra_{LU}^+ extrapolation
// with automatic dead-clock reduction (when L(x) < 0 && U(x) < 0) to a ClockZoneDBM.
// Both 0-indexed slices of length C (matching TimedAutomaton.Clocks) and 1-indexed slices
// of length Dim = C+1 are accepted.
func (z *ClockZoneDBM) NormalizeExtraLUPlus(L, U []int) {
	if z == nil || z.Dim <= 1 {
		return
	}
	if !z.Canonicalize() {
		return
	}
	orig := z.Clone()
	zeroLE := packBound(0, false)

	for i := 0; i < z.Dim; i++ {
		li := lookupLUBound(L, z.Dim, i)
		iExceedsL := i >= 1 && (li < 0 || orig.M[0][i] <= packBound(-li, true))

		for j := 0; j < z.Dim; j++ {
			if i == j {
				continue
			}
			uj := lookupLUBound(U, z.Dim, j)

			// 1. M_{ij} > (<= L(x_i))  (including L(x_i) == -inf for i >= 1)
			if i >= 1 && (li < 0 || orig.M[i][j] > packBound(li, false)) {
				z.M[i][j] = dbmInf
				continue
			}
			// 2. -M_{0i} > L(x_i)  (all valuations in z already satisfy x_i > L(x_i))
			if iExceedsL {
				z.M[i][j] = dbmInf
				continue
			}
			// 3. -M_{0j} > U(x_j)  (all valuations in z already satisfy x_j > U(x_j), or U(x_j) == -inf)
			if j >= 1 && (uj < 0 || orig.M[0][j] <= packBound(-uj, true)) {
				if i == 0 {
					if uj < 0 {
						z.M[0][j] = zeroLE
					} else {
						z.M[0][j] = packBound(-uj, true)
					}
				} else {
					z.M[i][j] = dbmInf
				}
			}
		}
	}
	z.Canonicalize()
}

// --- Exact Rational Arithmetic & Concrete Timed Witness Synthesis ---

// TimedRational represents an exact reduced rational timestamp or clock valuation Num / Den (Den > 0).
type TimedRational struct {
	Num int64 `json:"num"`
	Den int64 `json:"den"`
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
	if a == 0 {
		return 1
	}
	return a
}

// NewTimedRational constructs a canonical reduced TimedRational Num/Den with Den > 0.
func NewTimedRational(num, den int64) TimedRational {
	if den == 0 {
		den = 1
	}
	if den < 0 {
		num = -num
		den = -den
	}
	g := gcdInt64(num, den)
	return TimedRational{Num: num / g, Den: den / g}
}

// Float64 converts the rational value to float64 (exact for all dyadic rationals p / 2^k synthesized by DBM solver).
func (r TimedRational) Float64() float64 {
	if r.Den == 0 {
		return float64(r.Num)
	}
	return float64(r.Num) / float64(r.Den)
}

// String formats r as an integer when Den == 1 or "Num/Den" otherwise.
func (r TimedRational) String() string {
	rn := r.norm()
	if rn.Den == 1 {
		return fmt.Sprintf("%d", rn.Num)
	}
	return fmt.Sprintf("%d/%d", rn.Num, rn.Den)
}

func (r TimedRational) norm() TimedRational {
	if r.Den <= 0 {
		return NewTimedRational(r.Num, 1)
	}
	return NewTimedRational(r.Num, r.Den)
}

func addRat(a, b TimedRational) TimedRational {
	a = a.norm()
	b = b.norm()
	return NewTimedRational(a.Num*b.Den+b.Num*a.Den, a.Den*b.Den)
}

func subRat(a, b TimedRational) TimedRational {
	a = a.norm()
	b = b.norm()
	return NewTimedRational(a.Num*b.Den-b.Num*a.Den, a.Den*b.Den)
}

func midRat(a, b TimedRational) TimedRational {
	s := addRat(a, b)
	return NewTimedRational(s.Num, s.Den*2)
}

func cmpRat(a, b TimedRational) int {
	a = a.norm()
	b = b.norm()
	lhs := a.Num * b.Den
	rhs := b.Num * a.Den
	if lhs < rhs {
		return -1
	}
	if lhs > rhs {
		return 1
	}
	return 0
}

func evalConstraintRat(val TimedRational, op string, bound int) bool {
	b := NewTimedRational(int64(bound), 1)
	cmp := cmpRat(val, b)
	switch op {
	case "<=":
		return cmp <= 0
	case "<":
		return cmp < 0
	case ">=":
		return cmp >= 0
	case ">":
		return cmp > 0
	case "==":
		return cmp == 0
	default:
		return false
	}
}

// TimedTraceStep represents one concrete delay + discrete transition step in a real-valued/rational execution trace.
type TimedTraceStep struct {
	StepIndex           int                      `json:"step_index"`
	Location            string                   `json:"location"`
	Urgent              bool                     `json:"urgent"`
	Delay               float64                  `json:"delay"`
	DelayRational       TimedRational            `json:"delay_rational"`
	EntryClocks         map[string]float64       `json:"entry_clocks"`
	ExitClocks          map[string]float64       `json:"exit_clocks"`
	EntryClocksRational map[string]TimedRational `json:"entry_clocks_rational"`
	ExitClocksRational  map[string]TimedRational `json:"exit_clocks_rational"`
	Action              string                   `json:"action,omitempty"`
	NextLocation        string                   `json:"next_location,omitempty"`
	Resets              []string                 `json:"resets,omitempty"`
}

// TimedSafetySpec specifies an unsafe/SLA-violation reachability query for VerifyTimedSafetyWithWitness.
type TimedSafetySpec struct {
	UnsafeLocation   string            `json:"unsafe_location,omitempty"`
	UnsafeLocations  []string          `json:"unsafe_locations,omitempty"`
	UnsafeGuards     []ClockConstraint `json:"unsafe_guards,omitempty"`
	Extrapolation    ExtrapolationMode `json:"extrapolation,omitempty"`
	MaxExploredZones int               `json:"max_explored_zones,omitempty"`
}

// TimedSafetyResult reports the verdict, symbolic exploration metrics, static LU bounds,
// and concrete counterexample witness trace (when UnsafeReachable is true).
type TimedSafetyResult struct {
	Safe                       bool              `json:"safe"`
	UnsafeReachable            bool              `json:"unsafe_reachable"`
	ReachedUnsafeLocation      string            `json:"reached_unsafe_location,omitempty"`
	ExploredZones              int               `json:"explored_zones"`
	ReachableLocations         []string          `json:"reachable_locations"`
	Extrapolation              ExtrapolationMode `json:"extrapolation"`
	LUBounds                   *ClockLUBounds    `json:"lu_bounds"`
	CounterexampleTrace        []TimedTraceStep  `json:"counterexample_trace,omitempty"`
	TotalTraceDuration         float64           `json:"total_trace_duration,omitempty"`
	TotalTraceDurationRational TimedRational     `json:"total_trace_duration_rational"`
}

func constrainDiffDBM(dbm *ClockZoneDBM, posVar, negVar int, op string, bound int) bool {
	// Constrains t[posVar] - t[negVar] op bound in dbm (without re-canonicalizing on every single call if caller canonicalizes,
	// or tighten entry directly).
	tighten := func(i, j, b int) {
		if b < dbm.M[i][j] {
			dbm.M[i][j] = b
		}
	}
	switch op {
	case "<=":
		tighten(posVar, negVar, packBound(bound, false))
	case "<":
		tighten(posVar, negVar, packBound(bound, true))
	case ">=":
		// t[pos] - t[neg] >= bound  <=>  t[neg] - t[pos] <= -bound
		tighten(negVar, posVar, packBound(-bound, false))
	case ">":
		tighten(negVar, posVar, packBound(-bound, true))
	case "==":
		tighten(posVar, negVar, packBound(bound, false))
		tighten(negVar, posVar, packBound(-bound, false))
	default:
		return false
	}
	return true
}

func synthesizeConcreteTraceFromEdges(
	ta *TimedAutomaton,
	locMap map[string]Location,
	clockIdx map[string]int,
	edges []Edge,
	finalLoc string,
	unsafeGuards []ClockConstraint,
) ([]TimedTraceStep, TimedRational, error) {
	m := len(edges)
	// Variables t_0, t_1, ..., t_{m+1}:
	// Step k (0 <= k <= m) enters loc_k at t_k and exits after delay delta_k = t_{k+1} - t_k at t_{k+1}.
	numVars := m + 2
	mat := make([][]int, numVars)
	zeroLE := packBound(0, false)
	for i := 0; i < numVars; i++ {
		mat[i] = make([]int, numVars)
		for j := 0; j < numVars; j++ {
			if i == j {
				mat[i][j] = zeroLE
			} else {
				mat[i][j] = dbmInf
			}
		}
	}
	timeDBM := &ClockZoneDBM{Dim: numVars, M: mat}

	locs := make([]string, m+1)
	locs[0] = ta.InitialLocation
	for k := 0; k < m; k++ {
		locs[k+1] = edges[k].Target
	}
	if locs[m] != finalLoc {
		return nil, NewTimedRational(0, 1), fmt.Errorf("%w: internal path target mismatch", ErrInvalidTrace)
	}

	// lastReset[c] stores step index rho in 0..k at which clock c (0..C-1) was initialized/reset (t_rho).
	lastReset := make([]int, len(ta.Clocks))

	for k := 0; k <= m; k++ {
		loc := locMap[locs[k]]
		// Non-negative delay: t_k - t_{k+1} <= 0  (i.e. t_{k+1} >= t_k)
		constrainDiffDBM(timeDBM, k, k+1, "<=", 0)
		if loc.Urgent {
			// Zero delay in urgent location: t_{k+1} - t_k <= 0
			constrainDiffDBM(timeDBM, k+1, k, "<=", 0)
		}
		// Location invariants hold at both entry (t_k) and exit (t_{k+1}) — and by convexity across [t_k, t_{k+1}].
		for _, inv := range loc.Invariants {
			cPos := clockIdx[inv.Clock] - 1
			rho := lastReset[cPos]
			if !constrainDiffDBM(timeDBM, k, rho, inv.Op, inv.Bound) ||
				!constrainDiffDBM(timeDBM, k+1, rho, inv.Op, inv.Bound) {
				return nil, NewTimedRational(0, 1), ErrInvalidAutomaton
			}
		}
		if k < m {
			edge := edges[k]
			for _, g := range edge.Guards {
				cPos := clockIdx[g.Clock] - 1
				rho := lastReset[cPos]
				if !constrainDiffDBM(timeDBM, k+1, rho, g.Op, g.Bound) {
					return nil, NewTimedRational(0, 1), ErrInvalidAutomaton
				}
			}
			for _, r := range edge.Resets {
				cPos := clockIdx[r] - 1
				lastReset[cPos] = k + 1
			}
		} else {
			for _, ug := range unsafeGuards {
				cPos := clockIdx[ug.Clock] - 1
				rho := lastReset[cPos]
				if !constrainDiffDBM(timeDBM, k+1, rho, ug.Op, ug.Bound) {
					return nil, NewTimedRational(0, 1), ErrInvalidAutomaton
				}
			}
		}
	}

	if !timeDBM.Canonicalize() {
		return nil, NewTimedRational(0, 1), fmt.Errorf("%w: timestamp difference-constraint system inconsistent", ErrInvalidTrace)
	}

	// Sequential shortest-path point instantiation in Q^{m+2} (guaranteed feasible by Floyd-Warshall closure!).
	timestamps := make([]TimedRational, numVars)
	timestamps[0] = NewTimedRational(0, 1)

	for k := 1; k < numVars; k++ {
		hasLow := false
		var lowVal TimedRational
		lowStrict := false

		hasUp := false
		var upVal TimedRational
		upStrict := false

		for j := 0; j < k; j++ {
			// Upper bound: t_k - t_j <=/< c_{kj}  =>  t_k <=/< t_j + c_{kj}
			if timeDBM.M[k][j] < dbmInf {
				cVal, cStrict, _ := unpackBound(timeDBM.M[k][j])
				cand := addRat(timestamps[j], NewTimedRational(int64(cVal), 1))
				if !hasUp {
					hasUp = true
					upVal = cand
					upStrict = cStrict
				} else {
					cmp := cmpRat(cand, upVal)
					if cmp < 0 || (cmp == 0 && cStrict && !upStrict) {
						upVal = cand
						upStrict = cStrict
					}
				}
			}
			// Lower bound: t_j - t_k <=/< c_{jk}  =>  t_k >=/> t_j - c_{jk}
			if timeDBM.M[j][k] < dbmInf {
				cVal, cStrict, _ := unpackBound(timeDBM.M[j][k])
				cand := subRat(timestamps[j], NewTimedRational(int64(cVal), 1))
				if !hasLow {
					hasLow = true
					lowVal = cand
					lowStrict = cStrict
				} else {
					cmp := cmpRat(cand, lowVal)
					if cmp > 0 || (cmp == 0 && cStrict && !lowStrict) {
						lowVal = cand
						lowStrict = cStrict
					}
				}
			}
		}

		if !hasLow {
			lowVal = timestamps[k-1]
			lowStrict = false
		}
		if !lowStrict {
			timestamps[k] = lowVal
		} else if !hasUp {
			// Strictly above lowVal with no upper bound: advance by +1/2 (dyadic rational).
			timestamps[k] = addRat(lowVal, NewTimedRational(1, 2))
		} else {
			// Strictly between lowVal and upVal: exact dyadic midpoint (lowVal + upVal) / 2.
			_ = upStrict
			timestamps[k] = midRat(lowVal, upVal)
		}
	}

	// Build concrete trace steps with exact rational & float64 valuations.
	steps := make([]TimedTraceStep, m+1)
	resetStep := make([]int, len(ta.Clocks))
	for k := 0; k <= m; k++ {
		loc := locMap[locs[k]]
		deltaRat := subRat(timestamps[k+1], timestamps[k])

		entryF := make(map[string]float64, len(ta.Clocks))
		exitF := make(map[string]float64, len(ta.Clocks))
		entryR := make(map[string]TimedRational, len(ta.Clocks))
		exitR := make(map[string]TimedRational, len(ta.Clocks))

		for cIdx, cName := range ta.Clocks {
			rho := resetStep[cIdx]
			en := subRat(timestamps[k], timestamps[rho])
			ex := subRat(timestamps[k+1], timestamps[rho])
			entryR[cName] = en
			exitR[cName] = ex
			entryF[cName] = en.Float64()
			exitF[cName] = ex.Float64()
		}

		step := TimedTraceStep{
			StepIndex:           k,
			Location:            locs[k],
			Urgent:              loc.Urgent,
			Delay:               deltaRat.Float64(),
			DelayRational:       deltaRat,
			EntryClocks:         entryF,
			ExitClocks:          exitF,
			EntryClocksRational: entryR,
			ExitClocksRational:  exitR,
		}
		if k < m {
			step.Action = edges[k].Action
			step.NextLocation = edges[k].Target
			if len(edges[k].Resets) > 0 {
				step.Resets = append([]string(nil), edges[k].Resets...)
			}
			for _, r := range edges[k].Resets {
				resetStep[clockIdx[r]-1] = k + 1
			}
		}
		steps[k] = step
	}

	return steps, timestamps[m+1], nil
}

func resolveUnsafeSet(locMap map[string]Location, spec TimedSafetySpec) (map[string]bool, error) {
	unsafeSet := make(map[string]bool)
	if spec.UnsafeLocation != "" {
		if _, ok := locMap[spec.UnsafeLocation]; !ok {
			return nil, fmt.Errorf("%w: unknown unsafe location %q", ErrInvalidAutomaton, spec.UnsafeLocation)
		}
		unsafeSet[spec.UnsafeLocation] = true
	}
	for _, u := range spec.UnsafeLocations {
		if _, ok := locMap[u]; !ok {
			return nil, fmt.Errorf("%w: unknown unsafe location %q", ErrInvalidAutomaton, u)
		}
		unsafeSet[u] = true
	}
	if len(unsafeSet) == 0 {
		return nil, fmt.Errorf("%w: empty unsafe target specification", ErrInvalidAutomaton)
	}
	return unsafeSet, nil
}

func rationalFromStepDelay(step TimedTraceStep) (TimedRational, error) {
	if step.DelayRational.Den > 0 {
		r := step.DelayRational.norm()
		diff := r.Float64() - step.Delay
		if diff < 0 {
			diff = -diff
		}
		if diff > 1e-9 {
			return TimedRational{}, fmt.Errorf("%w: step %d Delay (%v) disagrees with DelayRational (%s)", ErrInvalidTrace, step.StepIndex, step.Delay, r.String())
		}
		return r, nil
	}
	// Convert dyadic float64 (up to denominator 2^20) if DelayRational was omitted by manual caller.
	const scale = 1 << 20
	scaled := int64(step.Delay * float64(scale))
	if float64(scaled)/float64(scale) != step.Delay {
		return TimedRational{}, fmt.Errorf("%w: step %d non-dyadic float delay without DelayRational", ErrInvalidTrace, step.StepIndex)
	}
	return NewTimedRational(scaled, scale), nil
}

// ReplayConcreteTimedTrace independently replays a concrete timed execution trace against ta and spec
// WITHOUT using DBMs, verifying initial clock zeros, non-negative delays, zero-delay urgency,
// entry/exit location invariants, transition existence, edge guards, resets, and unsafe target conditions.
func ReplayConcreteTimedTrace(ta *TimedAutomaton, trace []TimedTraceStep, spec TimedSafetySpec) error {
	clockIdx, locMap, err := validateAutomaton(ta)
	if err != nil {
		return err
	}
	unsafeSet, err := resolveUnsafeSet(locMap, spec)
	if err != nil {
		return err
	}
	for _, ug := range spec.UnsafeGuards {
		if _, ok := clockIdx[ug.Clock]; !ok || !validConstraintOp(ug.Op) || ug.Bound < 0 {
			return ErrInvalidAutomaton
		}
	}
	if len(trace) == 0 {
		return fmt.Errorf("%w: empty trace", ErrInvalidTrace)
	}
	if trace[0].Location != ta.InitialLocation {
		return fmt.Errorf("%w: initial trace location %q != %q", ErrInvalidTrace, trace[0].Location, ta.InitialLocation)
	}

	clocks := make(map[string]TimedRational, len(ta.Clocks))
	for _, c := range ta.Clocks {
		clocks[c] = NewTimedRational(0, 1)
	}

	curLoc := ta.InitialLocation
	for k, step := range trace {
		if step.Location != curLoc {
			return fmt.Errorf("%w: step %d location %q != expected %q", ErrInvalidTrace, k, step.Location, curLoc)
		}
		loc, ok := locMap[curLoc]
		if !ok {
			return fmt.Errorf("%w: step %d unknown location %q", ErrInvalidTrace, k, curLoc)
		}
		delay, err := rationalFromStepDelay(step)
		if err != nil {
			return err
		}
		if cmpRat(delay, NewTimedRational(0, 1)) < 0 || step.Delay < 0 {
			return fmt.Errorf("%w: step %d negative delay %s", ErrInvalidTrace, k, delay.String())
		}
		if loc.Urgent && cmpRat(delay, NewTimedRational(0, 1)) != 0 {
			return fmt.Errorf("%w: step %d non-zero delay %s in urgent location %q", ErrInvalidTrace, k, delay.String(), curLoc)
		}

		// Verify recorded EntryClocks match actual concrete clock valuations.
		for _, c := range ta.Clocks {
			if recR, hasR := step.EntryClocksRational[c]; hasR && recR.Den > 0 {
				if cmpRat(recR, clocks[c]) != 0 {
					return fmt.Errorf("%w: step %d entry clock %q rational %s != %s", ErrInvalidTrace, k, c, recR.String(), clocks[c].String())
				}
			}
			if recF, hasF := step.EntryClocks[c]; hasF {
				diff := recF - clocks[c].Float64()
				if diff < 0 {
					diff = -diff
				}
				if diff > 1e-9 {
					return fmt.Errorf("%w: step %d entry clock %q float %v != %v", ErrInvalidTrace, k, c, recF, clocks[c].Float64())
				}
			}
		}

		// Check location invariants at entry.
		for _, inv := range loc.Invariants {
			if !evalConstraintRat(clocks[inv.Clock], inv.Op, inv.Bound) {
				return fmt.Errorf("%w: step %d entry at %q violates invariant %s %s %d (val=%s)",
					ErrInvalidTrace, k, curLoc, inv.Clock, inv.Op, inv.Bound, clocks[inv.Clock].String())
			}
		}

		// Elapse concrete delay delta_k >= 0.
		for _, c := range ta.Clocks {
			clocks[c] = addRat(clocks[c], delay)
		}

		// Verify recorded ExitClocks match delayed concrete clock valuations.
		for _, c := range ta.Clocks {
			if recR, hasR := step.ExitClocksRational[c]; hasR && recR.Den > 0 {
				if cmpRat(recR, clocks[c]) != 0 {
					return fmt.Errorf("%w: step %d exit clock %q rational %s != %s", ErrInvalidTrace, k, c, recR.String(), clocks[c].String())
				}
			}
			if recF, hasF := step.ExitClocks[c]; hasF {
				diff := recF - clocks[c].Float64()
				if diff < 0 {
					diff = -diff
				}
				if diff > 1e-9 {
					return fmt.Errorf("%w: step %d exit clock %q float %v != %v", ErrInvalidTrace, k, c, recF, clocks[c].Float64())
				}
			}
		}

		// Check location invariants at exit.
		for _, inv := range loc.Invariants {
			if !evalConstraintRat(clocks[inv.Clock], inv.Op, inv.Bound) {
				return fmt.Errorf("%w: step %d exit at %q violates invariant %s %s %d (val=%s)",
					ErrInvalidTrace, k, curLoc, inv.Clock, inv.Op, inv.Bound, clocks[inv.Clock].String())
			}
		}

		if k < len(trace)-1 {
			nextLoc := trace[k+1].Location
			if step.NextLocation != "" && step.NextLocation != nextLoc {
				return fmt.Errorf("%w: step %d NextLocation %q != step %d Location %q", ErrInvalidTrace, k, step.NextLocation, k+1, nextLoc)
			}
			// Find a valid enabled edge matching (curLoc, nextLoc, step.Action) whose guards hold and resets match.
			matchedEdge := -1
			for eIdx, e := range ta.Edges {
				if e.Source != curLoc || e.Target != nextLoc || e.Action != step.Action {
					continue
				}
				guardsOK := true
				for _, g := range e.Guards {
					if !evalConstraintRat(clocks[g.Clock], g.Op, g.Bound) {
						guardsOK = false
						break
					}
				}
				if !guardsOK {
					continue
				}
				if len(step.Resets) > 0 || len(e.Resets) > 0 {
					if len(step.Resets) != len(e.Resets) {
						continue
					}
					rMatch := true
					for ri := range e.Resets {
						if step.Resets[ri] != e.Resets[ri] {
							rMatch = false
							break
						}
					}
					if !rMatch {
						continue
					}
				}
				matchedEdge = eIdx
				break
			}
			if matchedEdge < 0 {
				return fmt.Errorf("%w: step %d no enabled edge %q --[%s]--> %q at clocks %v",
					ErrInvalidTrace, k, curLoc, step.Action, nextLoc, clocks)
			}
			for _, r := range ta.Edges[matchedEdge].Resets {
				clocks[r] = NewTimedRational(0, 1)
			}
			curLoc = nextLoc
		}
	}

	// Verify final step reaches an unsafe location and satisfies all UnsafeGuards.
	if !unsafeSet[curLoc] {
		return fmt.Errorf("%w: final location %q is not in unsafe target set", ErrInvalidTrace, curLoc)
	}
	for _, ug := range spec.UnsafeGuards {
		if !evalConstraintRat(clocks[ug.Clock], ug.Op, ug.Bound) {
			return fmt.Errorf("%w: final clocks at %q violate unsafe guard %s %s %d (val=%s)",
				ErrInvalidTrace, curLoc, ug.Clock, ug.Op, ug.Bound, clocks[ug.Clock].String())
		}
	}
	return nil
}

// VerifyTimedSafetyWithWitness performs symbolic BFS zone-graph exploration with zone inclusion subsumption
// (z_old.Includes(z_new)) and Extra_{LU}^+ extrapolation (by default, or NormalizeK when configured).
// Whenever an unsafe location + guard is reachable, it backtracks through the symbolic zone parent chain,
// solves the path's difference constraints for exact dyadic rational delays & clock valuations, and verifies
// the synthesized concrete counterexample witness via ReplayConcreteTimedTrace.
func VerifyTimedSafetyWithWitness(ta *TimedAutomaton, spec TimedSafetySpec) (*TimedSafetyResult, error) {
	clockIdx, locMap, err := validateAutomaton(ta)
	if err != nil {
		return nil, err
	}
	unsafeSet, err := resolveUnsafeSet(locMap, spec)
	if err != nil {
		return nil, err
	}
	for _, ug := range spec.UnsafeGuards {
		if _, ok := clockIdx[ug.Clock]; !ok || !validConstraintOp(ug.Op) || ug.Bound < 0 {
			return nil, fmt.Errorf("%w: invalid unsafe guard %+v", ErrInvalidAutomaton, ug)
		}
	}

	mode := spec.Extrapolation
	if mode == "" {
		mode = ExtrapolationExtraLUPlus
	}
	if mode != ExtrapolationExtraLUPlus && mode != ExtrapolationNormalizeK {
		return nil, fmt.Errorf("%w: unknown extrapolation mode %q", ErrInvalidAutomaton, mode)
	}

	extraGuards := make(map[string][]ClockConstraint, len(unsafeSet))
	if len(spec.UnsafeGuards) > 0 {
		for uLoc := range unsafeSet {
			extraGuards[uLoc] = spec.UnsafeGuards
		}
	}
	luBounds, err := ComputeLocationLUBounds(ta, extraGuards)
	if err != nil {
		return nil, err
	}

	maxK := luBounds.GlobalMaxK
	if maxK < 10 {
		maxK = 10
	}
	maxK += 2

	normalizeAt := func(loc string, z *ClockZoneDBM) {
		if mode == ExtrapolationExtraLUPlus {
			z.NormalizeExtraLUPlus(luBounds.L[loc], luBounds.U[loc])
		} else {
			z.NormalizeK(maxK)
		}
	}

	applyList := func(z *ClockZoneDBM, cs []ClockConstraint) bool {
		for _, c := range cs {
			if !z.ApplyConstraint(clockIdx[c.Clock], c.Op, c.Bound) {
				return false
			}
		}
		return true
	}

	maxExplore := spec.MaxExploredZones
	if maxExplore <= 0 {
		maxExplore = 20000
	}

	initZone := NewZeroZone(len(ta.Clocks))
	if !locMap[ta.InitialLocation].Urgent {
		initZone.Future()
	}
	if !applyList(initZone, locMap[ta.InitialLocation].Invariants) {
		return &TimedSafetyResult{
			Safe:                       true,
			UnsafeReachable:            false,
			ExploredZones:              0,
			Extrapolation:              mode,
			LUBounds:                   luBounds,
			TotalTraceDurationRational: NewTimedRational(0, 1),
		}, nil
	}
	normalizeAt(ta.InitialLocation, initZone)

	type bfsNode struct {
		loc       string
		zone      *ClockZoneDBM
		parentIdx int
		edgeIdx   int
	}

	nodes := []bfsNode{{
		loc:       ta.InitialLocation,
		zone:      initZone,
		parentIdx: -1,
		edgeIdx:   -1,
	}}
	visited := map[string][]*ClockZoneDBM{
		ta.InitialLocation: {initZone.Clone()},
	}
	reachableSet := map[string]bool{ta.InitialLocation: true}
	explored := 0

	head := 0
	foundNodeIdx := -1

	for head < len(nodes) && explored < maxExplore {
		currIdx := head
		curr := nodes[head]
		head++
		explored++

		if unsafeSet[curr.loc] {
			candZ := curr.zone.Clone()
			if applyList(candZ, spec.UnsafeGuards) && !candZ.IsEmpty() {
				foundNodeIdx = currIdx
				break
			}
		}

		for eIdx, edge := range ta.Edges {
			if edge.Source != curr.loc {
				continue
			}
			nextZ := curr.zone.Clone()
			if !applyList(nextZ, edge.Guards) {
				continue
			}
			for _, rClock := range edge.Resets {
				nextZ.Reset(clockIdx[rClock], 0)
			}
			if !applyList(nextZ, locMap[edge.Target].Invariants) {
				continue
			}
			if !locMap[edge.Target].Urgent {
				nextZ.Future()
				if !applyList(nextZ, locMap[edge.Target].Invariants) {
					continue
				}
			}
			normalizeAt(edge.Target, nextZ)

			subsumed := false
			for _, prevZ := range visited[edge.Target] {
				if prevZ.Includes(nextZ) {
					subsumed = true
					break
				}
			}
			if subsumed {
				continue
			}
			visited[edge.Target] = append(visited[edge.Target], nextZ.Clone())
			reachableSet[edge.Target] = true
			nodes = append(nodes, bfsNode{
				loc:       edge.Target,
				zone:      nextZ,
				parentIdx: currIdx,
				edgeIdx:   eIdx,
			})
		}
	}

	var reachLocs []string
	for _, l := range ta.Locations {
		if reachableSet[l.Name] {
			reachLocs = append(reachLocs, l.Name)
		}
	}

	res := &TimedSafetyResult{
		Safe:                       foundNodeIdx < 0,
		UnsafeReachable:            foundNodeIdx >= 0,
		ExploredZones:              explored,
		ReachableLocations:         reachLocs,
		Extrapolation:              mode,
		LUBounds:                   luBounds,
		TotalTraceDurationRational: NewTimedRational(0, 1),
	}

	if foundNodeIdx >= 0 {
		// Backtrack through symbolic zone parent chain to recover discrete edge sequence.
		var revEdges []Edge
		for idx := foundNodeIdx; idx >= 0 && nodes[idx].parentIdx >= 0; idx = nodes[idx].parentIdx {
			revEdges = append(revEdges, ta.Edges[nodes[idx].edgeIdx])
		}
		edgePath := make([]Edge, len(revEdges))
		for i := range revEdges {
			edgePath[i] = revEdges[len(revEdges)-1-i]
		}
		reachedLoc := nodes[foundNodeIdx].loc
		trace, totalDur, err := synthesizeConcreteTraceFromEdges(ta, locMap, clockIdx, edgePath, reachedLoc, spec.UnsafeGuards)
		if err != nil {
			return nil, err
		}
		if err := ReplayConcreteTimedTrace(ta, trace, spec); err != nil {
			return nil, err
		}
		res.ReachedUnsafeLocation = reachedLoc
		res.CounterexampleTrace = trace
		res.TotalTraceDuration = totalDur.Float64()
		res.TotalTraceDurationRational = totalDur
	}

	return res, nil
}

// --- Parallel Network Composition (Binary Handshake chan! / chan? + Urgent Locations) ---

func parseSyncChannel(action string) (chanName string, kind byte, err error) {
	if strings.HasSuffix(action, "!") {
		ch := strings.TrimSuffix(action, "!")
		if ch == "" {
			return "", 0, fmt.Errorf("%w: empty channel send label %q", ErrInvalidComposition, action)
		}
		return ch, '!', nil
	}
	if strings.HasSuffix(action, "?") {
		ch := strings.TrimSuffix(action, "?")
		if ch == "" {
			return "", 0, fmt.Errorf("%w: empty channel receive label %q", ErrInvalidComposition, action)
		}
		return ch, '?', nil
	}
	return action, 0, nil
}

func cloneConstraints(cs []ClockConstraint) []ClockConstraint {
	if len(cs) == 0 {
		return nil
	}
	out := make([]ClockConstraint, len(cs))
	copy(out, cs)
	return out
}

func mergeResets(r1, r2 []string) []string {
	if len(r1) == 0 && len(r2) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(r1)+len(r2))
	var out []string
	for _, r := range r1 {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	for _, r := range r2 {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// ComposeTimedAutomataProduct computes the synchronized parallel product of multiple TimedAutomata:
//   - Binary channel handshake: edges labeled "chan!" in component p synchronize pairwise with edges
//     labeled "chan?" in component q (p != q) into a combined transition labeled "chan" (unmatched "!" or "?"
//     edges cannot fire unilaterally).
//   - Independent transitions: edges without "!" / "?" suffixes interleave asynchronously.
//   - Location invariants & urgency: a product location "l_0|l_1|...|l_{n-1}" inherits the conjunction of
//     component invariants and is Urgent iff at least one component location is Urgent.
func ComposeTimedAutomataProduct(automata ...*TimedAutomaton) (*TimedAutomaton, error) {
	if len(automata) == 0 {
		return nil, fmt.Errorf("%w: no automata provided", ErrInvalidComposition)
	}
	n := len(automata)
	compLocMaps := make([]map[string]Location, n)
	var allClocks []string
	seenClocks := make(map[string]bool)
	totalProductLocs := 1

	for i, ta := range automata {
		_, lm, err := validateAutomaton(ta)
		if err != nil {
			return nil, fmt.Errorf("%w: component[%d]: %v", ErrInvalidComposition, i, err)
		}
		compLocMaps[i] = lm
		for _, c := range ta.Clocks {
			if !seenClocks[c] {
				seenClocks[c] = true
				allClocks = append(allClocks, c)
			}
		}
		for _, e := range ta.Edges {
			if _, _, err := parseSyncChannel(e.Action); err != nil {
				return nil, err
			}
		}
		if len(ta.Locations) > 50000/totalProductLocs {
			return nil, fmt.Errorf("%w: product location space exceeds safety ceiling", ErrInvalidComposition)
		}
		totalProductLocs *= len(ta.Locations)
	}

	if n == 1 {
		// Single automaton: block unmatched chan!/chan? actions while preserving independent edges.
		src := automata[0]
		var edges []Edge
		for _, e := range src.Edges {
			_, kind, _ := parseSyncChannel(e.Action)
			if kind == 0 {
				edges = append(edges, Edge{
					Source: e.Source,
					Target: e.Target,
					Action: e.Action,
					Guards: cloneConstraints(e.Guards),
					Resets: mergeResets(e.Resets, nil),
				})
			}
		}
		locs := make([]Location, len(src.Locations))
		for i, l := range src.Locations {
			locs[i] = Location{
				Name:       l.Name,
				Invariants: cloneConstraints(l.Invariants),
				Urgent:     l.Urgent,
			}
		}
		return &TimedAutomaton{
			Clocks:          allClocks,
			Locations:       locs,
			InitialLocation: src.InitialLocation,
			Edges:           edges,
		}, nil
	}

	// Pre-index outgoing independent, send ("!"), and recv ("?") edges per component and source location.
	type compOutgoing struct {
		local []Edge
		sends map[string][]Edge
		recvs map[string][]Edge
	}
	outgoing := make([]map[string]*compOutgoing, n)
	for i, ta := range automata {
		m := make(map[string]*compOutgoing, len(ta.Locations))
		for _, l := range ta.Locations {
			m[l.Name] = &compOutgoing{
				sends: make(map[string][]Edge),
				recvs: make(map[string][]Edge),
			}
		}
		for _, e := range ta.Edges {
			ch, kind, _ := parseSyncChannel(e.Action)
			bucket := m[e.Source]
			switch kind {
			case '!':
				bucket.sends[ch] = append(bucket.sends[ch], e)
			case '?':
				bucket.recvs[ch] = append(bucket.recvs[ch], e)
			default:
				bucket.local = append(bucket.local, e)
			}
		}
		outgoing[i] = m
	}

	// Enumerate Cartesian product tuples deterministically.
	tuples := make([][]string, 0, totalProductLocs)
	curTuple := make([]string, n)
	var genTuples func(pos int)
	genTuples = func(pos int) {
		if pos == n {
			cp := make([]string, n)
			copy(cp, curTuple)
			tuples = append(tuples, cp)
			return
		}
		for _, l := range automata[pos].Locations {
			curTuple[pos] = l.Name
			genTuples(pos + 1)
		}
	}
	genTuples(0)

	prodLocations := make([]Location, 0, len(tuples))
	var prodEdges []Edge

	for _, tup := range tuples {
		prodName := strings.Join(tup, "|")
		var invs []ClockConstraint
		urgent := false
		for i := 0; i < n; i++ {
			cl := compLocMaps[i][tup[i]]
			invs = append(invs, cl.Invariants...)
			if cl.Urgent {
				urgent = true
			}
		}
		prodLocations = append(prodLocations, Location{
			Name:       prodName,
			Invariants: invs,
			Urgent:     urgent,
		})

		// 1. Interleaved independent transitions
		for i := 0; i < n; i++ {
			for _, e := range outgoing[i][tup[i]].local {
				nextTup := append([]string(nil), tup...)
				nextTup[i] = e.Target
				prodEdges = append(prodEdges, Edge{
					Source: prodName,
					Target: strings.Join(nextTup, "|"),
					Action: e.Action,
					Guards: cloneConstraints(e.Guards),
					Resets: mergeResets(e.Resets, nil),
				})
			}
		}

		// 2. Binary channel handshakes: sender p ("chan!") + receiver q ("chan?"), p != q
		for p := 0; p < n; p++ {
			pSends := outgoing[p][tup[p]].sends
			if len(pSends) == 0 {
				continue
			}
			var channels []string
			for ch := range pSends {
				channels = append(channels, ch)
			}
			sort.Strings(channels)

			for _, ch := range channels {
				sEdges := pSends[ch]
				for q := 0; q < n; q++ {
					if p == q {
						continue
					}
					rEdges := outgoing[q][tup[q]].recvs[ch]
					for _, se := range sEdges {
						for _, re := range rEdges {
							nextTup := append([]string(nil), tup...)
							nextTup[p] = se.Target
							nextTup[q] = re.Target
							var guards []ClockConstraint
							guards = append(guards, se.Guards...)
							guards = append(guards, re.Guards...)
							prodEdges = append(prodEdges, Edge{
								Source: prodName,
								Target: strings.Join(nextTup, "|"),
								Action: ch,
								Guards: guards,
								Resets: mergeResets(se.Resets, re.Resets),
							})
						}
					}
				}
			}
		}
	}

	initParts := make([]string, n)
	for i, ta := range automata {
		initParts[i] = ta.InitialLocation
	}

	return &TimedAutomaton{
		Clocks:          allClocks,
		Locations:       prodLocations,
		InitialLocation: strings.Join(initParts, "|"),
		Edges:           prodEdges,
	}, nil
}

// --- CLS PvP Settlement Window + Liquidity Timeout Monitor Suite (v0.2.0) ---

// BuildCLSPvPEngineAutomaton constructs a CLS Payment-versus-Payment (PvP) settlement engine timed automaton:
//   - pvp_init (Urgent): dispatches "match_trade!" at t = 0, resetting x_fund and x_poll.
//   - awaiting_nostro (Invariant x_fund <= maxFundingLagMs): polls SWIFT/RTGS liquidity every 25ms (resetting x_poll),
//     emits "nostro_funded!" once funding arrives (x_fund >= 50), or emits "nostro_timeout!" if funding lags > slaLimitMs.
//   - pvp_committing (Invariant x_commit <= commitExecMs): executes atomic dual-ledger book transfer and emits "pvp_settled!".
//   - pvp_liquidity_alert (Urgent): immediately raises "sla_alert!" with zero delay upon liquidity timeout.
func BuildCLSPvPEngineAutomaton(maxFundingLagMs, commitExecMs, slaLimitMs int) *TimedAutomaton {
	return &TimedAutomaton{
		Clocks: []string{"x_fund", "x_commit", "x_poll"},
		Locations: []Location{
			{Name: "pvp_init", Urgent: true},
			{
				Name:       "awaiting_nostro",
				Invariants: []ClockConstraint{{Clock: "x_fund", Op: "<=", Bound: maxFundingLagMs}},
			},
			{
				Name:       "pvp_committing",
				Invariants: []ClockConstraint{{Clock: "x_commit", Op: "<=", Bound: commitExecMs}},
			},
			{Name: "pvp_settled_ok"},
			{Name: "pvp_liquidity_alert", Urgent: true},
			{Name: "pvp_aborted"},
		},
		InitialLocation: "pvp_init",
		Edges: []Edge{
			{
				Source: "pvp_init",
				Target: "awaiting_nostro",
				Action: "match_trade!",
				Resets: []string{"x_fund", "x_poll"},
			},
			{
				Source: "awaiting_nostro",
				Target: "awaiting_nostro",
				Action: "poll_nostro",
				Guards: []ClockConstraint{
					{Clock: "x_poll", Op: "==", Bound: 25},
					{Clock: "x_fund", Op: "<=", Bound: maxFundingLagMs},
				},
				Resets: []string{"x_poll"},
			},
			{
				Source: "awaiting_nostro",
				Target: "pvp_committing",
				Action: "nostro_funded!",
				Guards: []ClockConstraint{
					{Clock: "x_fund", Op: ">=", Bound: 50},
					{Clock: "x_fund", Op: "<=", Bound: maxFundingLagMs},
				},
				Resets: []string{"x_commit"},
			},
			{
				Source: "awaiting_nostro",
				Target: "pvp_liquidity_alert",
				Action: "nostro_timeout!",
				Guards: []ClockConstraint{
					{Clock: "x_fund", Op: ">", Bound: slaLimitMs},
				},
			},
			{
				Source: "pvp_committing",
				Target: "pvp_settled_ok",
				Action: "pvp_settled!",
				Guards: []ClockConstraint{
					{Clock: "x_commit", Op: ">=", Bound: 10},
					{Clock: "x_commit", Op: "<=", Bound: commitExecMs},
				},
			},
			{
				Source: "pvp_liquidity_alert",
				Target: "pvp_aborted",
				Action: "sla_alert!",
			},
		},
	}
}

// BuildLiquiditySLAMonitorAutomaton constructs the real-time SLA compliance monitor timed automaton
// enforcing an end-to-end CLS PvP settlement window <= slaLimitMs (e.g., 300ms).
func BuildLiquiditySLAMonitorAutomaton(slaLimitMs int) *TimedAutomaton {
	return &TimedAutomaton{
		Clocks: []string{"x_sla"},
		Locations: []Location{
			{Name: "mon_idle"},
			{Name: "mon_watching"},
			{Name: "mon_funded"},
			{Name: "mon_timeout_pending"},
			{Name: "mon_compliant"},
			{Name: "mon_sla_breach"},
		},
		InitialLocation: "mon_idle",
		Edges: []Edge{
			{
				Source: "mon_idle",
				Target: "mon_watching",
				Action: "match_trade?",
				Resets: []string{"x_sla"},
			},
			{
				Source: "mon_watching",
				Target: "mon_funded",
				Action: "nostro_funded?",
				Guards: []ClockConstraint{{Clock: "x_sla", Op: "<=", Bound: slaLimitMs}},
			},
			{
				Source: "mon_watching",
				Target: "mon_timeout_pending",
				Action: "nostro_funded?",
				Guards: []ClockConstraint{{Clock: "x_sla", Op: ">", Bound: slaLimitMs}},
			},
			{
				Source: "mon_watching",
				Target: "mon_timeout_pending",
				Action: "nostro_timeout?",
				Guards: []ClockConstraint{{Clock: "x_sla", Op: ">", Bound: slaLimitMs}},
			},
			{
				Source: "mon_funded",
				Target: "mon_compliant",
				Action: "pvp_settled?",
				Guards: []ClockConstraint{{Clock: "x_sla", Op: "<=", Bound: slaLimitMs}},
			},
			{
				Source: "mon_funded",
				Target: "mon_sla_breach",
				Action: "pvp_settled?",
				Guards: []ClockConstraint{{Clock: "x_sla", Op: ">", Bound: slaLimitMs}},
			},
			{
				Source: "mon_timeout_pending",
				Target: "mon_sla_breach",
				Action: "pvp_settled?",
				Guards: []ClockConstraint{{Clock: "x_sla", Op: ">", Bound: slaLimitMs}},
			},
			{
				Source: "mon_timeout_pending",
				Target: "mon_sla_breach",
				Action: "sla_alert?",
			},
		},
	}
}

// SettlementSLATimedReport summarizes deterministic verification of the 2-automaton CLS PvP
// settlement window + liquidity timeout monitor and Extra_{LU}^+ zone reduction.
type SettlementSLATimedReport struct {
	SLADeadlineMs                 int              `json:"sla_deadline_ms"`
	CompliantWindowSafe           bool             `json:"compliant_window_safe"`
	CompliantSettledReachable     bool             `json:"compliant_settled_reachable"`
	CompliantExtraLUPlusZones     int              `json:"compliant_extra_lu_plus_zones"`
	CompliantNormalizeKZones      int              `json:"compliant_normalize_k_zones"`
	ExtraLUPlusStrictlyCoarser    bool             `json:"extra_lu_plus_strictly_coarser"`
	ReachabilityEquivalenceExact  bool             `json:"reachability_equivalence_exact"`
	LaggingNostroBreachDetected   bool             `json:"lagging_nostro_breach_detected"`
	LaggingBreachLocation         string           `json:"lagging_breach_location"`
	LaggingWitnessDurationMs      float64          `json:"lagging_witness_duration_ms"`
	LaggingWitnessRationalMs      string           `json:"lagging_witness_rational_ms"`
	LaggingWitnessStepCount       int              `json:"lagging_witness_step_count"`
	LaggingWitnessReplayVerified  bool             `json:"lagging_witness_replay_verified"`
	LaggingCounterexampleTrace    []TimedTraceStep `json:"lagging_counterexample_trace"`
	AllChecksPassed               bool             `json:"all_checks_passed"`
}

func collectBreachLocations(ta *TimedAutomaton) []string {
	var out []string
	for _, l := range ta.Locations {
		if strings.HasSuffix(l.Name, "|mon_sla_breach") {
			out = append(out, l.Name)
		}
	}
	return out
}

// VerifySettlementSLATimedSuite verifies the 2-automaton CLS PvP settlement window + liquidity SLA monitor:
//  1. Within 300ms SLA (maxFundingLag = 240ms, commitExec = 40ms => <= 280ms <= 300ms): proves SAFE
//     (mon_sla_breach unreachable, pvp_settled_ok|mon_compliant reachable) and demonstrates that Extra_{LU}^+
//     explores strictly fewer symbolic zones than NormalizeK while preserving 100% exact reachability.
//  2. Lagging Nostro funding > 300ms (maxFundingLag = 340ms, commitExec = 40ms): detects SLA breach,
//     synthesizes a concrete rational/real-valued timed counterexample trace (> 300ms), and independently
//     verifies the trace via ReplayConcreteTimedTrace.
func VerifySettlementSLATimedSuite() (*SettlementSLATimedReport, error) {
	const slaMs = 300
	rep := &SettlementSLATimedReport{
		SLADeadlineMs: slaMs,
	}

	// 1. Compliant 300ms CLS PvP profile (240ms max Nostro funding + 40ms atomic commit <= 280ms <= 300ms)
	safeEngine := BuildCLSPvPEngineAutomaton(240, 40, slaMs)
	safeMon := BuildLiquiditySLAMonitorAutomaton(slaMs)
	safeProd, err := ComposeTimedAutomataProduct(safeEngine, safeMon)
	if err != nil {
		return nil, fmt.Errorf("compliant CLS product composition failed: %w", err)
	}
	safeBreachLocs := collectBreachLocations(safeProd)

	safeLURes, err := VerifyTimedSafetyWithWitness(safeProd, TimedSafetySpec{
		UnsafeLocations: safeBreachLocs,
		Extrapolation:   ExtrapolationExtraLUPlus,
	})
	if err != nil {
		return nil, fmt.Errorf("compliant CLS ExtraLUPlus verification failed: %w", err)
	}
	safeKRes, err := VerifyTimedSafetyWithWitness(safeProd, TimedSafetySpec{
		UnsafeLocations: safeBreachLocs,
		Extrapolation:   ExtrapolationNormalizeK,
	})
	if err != nil {
		return nil, fmt.Errorf("compliant CLS NormalizeK verification failed: %w", err)
	}

	rep.CompliantWindowSafe = safeLURes.Safe && !safeLURes.UnsafeReachable && safeKRes.Safe
	rep.CompliantExtraLUPlusZones = safeLURes.ExploredZones
	rep.CompliantNormalizeKZones = safeKRes.ExploredZones
	rep.ExtraLUPlusStrictlyCoarser = safeLURes.ExploredZones < safeKRes.ExploredZones

	sameReach := len(safeLURes.ReachableLocations) == len(safeKRes.ReachableLocations)
	if sameReach {
		for i := range safeLURes.ReachableLocations {
			if safeLURes.ReachableLocations[i] != safeKRes.ReachableLocations[i] {
				sameReach = false
				break
			}
		}
	}
	rep.ReachabilityEquivalenceExact = sameReach
	for _, rl := range safeLURes.ReachableLocations {
		if rl == "pvp_settled_ok|mon_compliant" {
			rep.CompliantSettledReachable = true
			break
		}
	}

	// 2. Lagging Nostro funding profile (> 300ms: maxFundingLag = 340ms)
	lagEngine := BuildCLSPvPEngineAutomaton(340, 40, slaMs)
	lagMon := BuildLiquiditySLAMonitorAutomaton(slaMs)
	lagProd, err := ComposeTimedAutomataProduct(lagEngine, lagMon)
	if err != nil {
		return nil, fmt.Errorf("lagging CLS product composition failed: %w", err)
	}
	lagBreachLocs := collectBreachLocations(lagProd)
	lagSpec := TimedSafetySpec{
		UnsafeLocations: lagBreachLocs,
		Extrapolation:   ExtrapolationExtraLUPlus,
	}
	lagRes, err := VerifyTimedSafetyWithWitness(lagProd, lagSpec)
	if err != nil {
		return nil, fmt.Errorf("lagging CLS verification failed: %w", err)
	}
	if lagRes.Safe || !lagRes.UnsafeReachable || len(lagRes.CounterexampleTrace) == 0 {
		return nil, fmt.Errorf("expected SLA breach on lagging Nostro profile, got %+v", lagRes)
	}
	if err := ReplayConcreteTimedTrace(lagProd, lagRes.CounterexampleTrace, lagSpec); err != nil {
		return nil, fmt.Errorf("lagging CLS witness replay failed: %w", err)
	}

	rep.LaggingNostroBreachDetected = lagRes.UnsafeReachable
	rep.LaggingBreachLocation = lagRes.ReachedUnsafeLocation
	rep.LaggingWitnessDurationMs = lagRes.TotalTraceDuration
	rep.LaggingWitnessRationalMs = lagRes.TotalTraceDurationRational.String()
	rep.LaggingWitnessStepCount = len(lagRes.CounterexampleTrace)
	rep.LaggingWitnessReplayVerified = lagRes.TotalTraceDuration > float64(slaMs)
	rep.LaggingCounterexampleTrace = lagRes.CounterexampleTrace

	rep.AllChecksPassed = rep.CompliantWindowSafe &&
		rep.CompliantSettledReachable &&
		rep.ExtraLUPlusStrictlyCoarser &&
		rep.ReachabilityEquivalenceExact &&
		rep.LaggingNostroBreachDetected &&
		rep.LaggingWitnessReplayVerified

	if !rep.AllChecksPassed {
		return rep, fmt.Errorf("timedauto SLA suite incomplete: %+v", rep)
	}
	return rep, nil
}
