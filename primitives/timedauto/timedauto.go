package timedauto

import (
	"errors"
)

// Version identifies the release version of the timedauto primitive.
const Version = "v0.2.0"

var (
	// ErrInvalidAutomaton indicates an invalid location, clock name, or constraint operator.
	ErrInvalidAutomaton = errors.New("timedauto: invalid timed automaton specification")
)

const dbmInf = 1 << 28

func packBound(val int, strict bool) int {
	if strict {
		return 2 * val
	}
	return 2*val + 1
}

func unpackBound(b int) (val int, strict bool, isInf bool) {
	if b >= dbmInf {
		return 0, true, true
	}
	strict = (b & 1) == 0
	val = (b - (b & 1)) / 2
	return val, strict, false
}

func addBounds(b1, b2 int) int {
	if b1 >= dbmInf || b2 >= dbmInf {
		return dbmInf
	}
	s1 := b1 & 1
	s2 := b2 & 1
	v1 := (b1 - s1) / 2
	v2 := (b2 - s2) / 2
	return 2*(v1+v2) + (s1 & s2)
}

// ClockConstraint represents a clock constraint Clock op Bound (e.g., x <= 5 or x >= 2).
type ClockConstraint struct {
	Clock  string `json:"clock"`
	Op     string `json:"op"` // "<=", "<", ">=", ">", "=="
	Bound  int    `json:"bound"`
}

// Location represents a control location with optional clock invariants and urgency.
type Location struct {
	Name       string            `json:"name"`
	Invariants []ClockConstraint `json:"invariants,omitempty"`
	Urgent     bool              `json:"urgent,omitempty"`
}

// Edge represents a timed transition between Source and Target locations.
type Edge struct {
	Source string            `json:"source"`
	Target string            `json:"target"`
	Action string            `json:"action"`
	Guards []ClockConstraint `json:"guards,omitempty"`
	Resets []string          `json:"resets,omitempty"`
}

// TimedAutomaton specifies an Alur-Dill Timed Automaton.
type TimedAutomaton struct {
	Clocks          []string   `json:"clocks"`
	Locations       []Location `json:"locations"`
	InitialLocation string     `json:"initial_location"`
	Edges           []Edge     `json:"edges"`
}

// ClockZoneDBM represents a Difference-Bound Matrix over C+1 clocks (index 0 is reference clock 0).
type ClockZoneDBM struct {
	Dim int     `json:"dim"`
	M   [][]int `json:"m"`
}

// NewZeroZone creates a DBM where all clocks x_1..x_C equal 0.
func NewZeroZone(numClocks int) *ClockZoneDBM {
	dim := numClocks + 1
	m := make([][]int, dim)
	zeroLE := packBound(0, false)
	for i := 0; i < dim; i++ {
		m[i] = make([]int, dim)
		for j := 0; j < dim; j++ {
			m[i][j] = zeroLE
		}
	}
	return &ClockZoneDBM{Dim: dim, M: m}
}

// Clone returns a deep copy of the DBM.
func (z *ClockZoneDBM) Clone() *ClockZoneDBM {
	m := make([][]int, z.Dim)
	for i := 0; i < z.Dim; i++ {
		m[i] = append([]int(nil), z.M[i]...)
	}
	return &ClockZoneDBM{Dim: z.Dim, M: m}
}

// Canonicalize computes the tightest shortest-path closure via Floyd-Warshall in O(Dim^3).
// Returns false if the zone is inconsistent (empty).
func (z *ClockZoneDBM) Canonicalize() bool {
	zeroLE := packBound(0, false)
	for k := 0; k < z.Dim; k++ {
		for i := 0; i < z.Dim; i++ {
			if z.M[i][k] >= dbmInf {
				continue
			}
			for j := 0; j < z.Dim; j++ {
				if z.M[k][j] >= dbmInf {
					continue
				}
				cand := addBounds(z.M[i][k], z.M[k][j])
				if cand < z.M[i][j] {
					z.M[i][j] = cand
				}
			}
			if z.M[i][i] < zeroLE {
				return false
			}
		}
	}
	return true
}

// IsEmpty returns true if the zone has a negative cycle on the diagonal.
func (z *ClockZoneDBM) IsEmpty() bool {
	zeroLE := packBound(0, false)
	for i := 0; i < z.Dim; i++ {
		if z.M[i][i] < zeroLE {
			return true
		}
	}
	return false
}

// Future applies the delay operator Z^\uparrow (unbounding x_i - x_0 for all i >= 1) and canonicalizes.
func (z *ClockZoneDBM) Future() {
	for i := 1; i < z.Dim; i++ {
		z.M[i][0] = dbmInf
	}
	z.Canonicalize()
}

// Reset sets clock idx (1..C) to value val >= 0.
func (z *ClockZoneDBM) Reset(idx int, val int) {
	pos := packBound(val, false)
	neg := packBound(-val, false)
	for j := 0; j < z.Dim; j++ {
		if j == idx {
			z.M[idx][idx] = packBound(0, false)
			continue
		}
		z.M[idx][j] = addBounds(pos, z.M[0][j])
		z.M[j][idx] = addBounds(z.M[j][0], neg)
	}
	z.Canonicalize()
}

// ApplyConstraint intersects the zone with a clock constraint on clockIdx (1..C) and canonicalizes.
func (z *ClockZoneDBM) ApplyConstraint(clockIdx int, op string, bound int) bool {
	switch op {
	case "<=":
		b := packBound(bound, false)
		if b < z.M[clockIdx][0] {
			z.M[clockIdx][0] = b
		}
	case "<":
		b := packBound(bound, true)
		if b < z.M[clockIdx][0] {
			z.M[clockIdx][0] = b
		}
	case ">=":
		// x_i >= bound  <=>  x_0 - x_i <= -bound
		b := packBound(-bound, false)
		if b < z.M[0][clockIdx] {
			z.M[0][clockIdx] = b
		}
	case ">":
		// x_i > bound  <=>  x_0 - x_i < -bound
		b := packBound(-bound, true)
		if b < z.M[0][clockIdx] {
			z.M[0][clockIdx] = b
		}
	case "==":
		bUp := packBound(bound, false)
		if bUp < z.M[clockIdx][0] {
			z.M[clockIdx][0] = bUp
		}
		bLow := packBound(-bound, false)
		if bLow < z.M[0][clockIdx] {
			z.M[0][clockIdx] = bLow
		}
	default:
		return false
	}
	return z.Canonicalize()
}

// NormalizeK performs k-extrapolation using ceiling maxK so the symbolic zone graph is finite.
func (z *ClockZoneDBM) NormalizeK(maxK int) {
	upperCeiling := packBound(maxK, false)
	lowerCeiling := packBound(-maxK, true)
	for i := 0; i < z.Dim; i++ {
		for j := 0; j < z.Dim; j++ {
			if i == j {
				continue
			}
			if z.M[i][j] < dbmInf && z.M[i][j] > upperCeiling {
				z.M[i][j] = dbmInf
			} else if z.M[i][j] < lowerCeiling {
				z.M[i][j] = lowerCeiling
			}
		}
	}
	z.Canonicalize()
}

// Includes returns true if z contains all clock valuations in other (other subset of z).
func (z *ClockZoneDBM) Includes(other *ClockZoneDBM) bool {
	if z.Dim != other.Dim {
		return false
	}
	for i := 0; i < z.Dim; i++ {
		for j := 0; j < z.Dim; j++ {
			if other.M[i][j] > z.M[i][j] {
				return false
			}
		}
	}
	return true
}

// ClockInterval returns the lower and upper bounds [minVal, maxVal] of clock idx (1..C) in zone z.
func (z *ClockZoneDBM) ClockInterval(idx int) (minVal int, maxVal int, unbounded bool) {
	negLow, _, _ := unpackBound(z.M[0][idx])
	minVal = -negLow
	up, _, inf := unpackBound(z.M[idx][0])
	return minVal, up, inf
}

// ReachabilityResult summarizes symbolic DBM zone-graph exploration of a TimedAutomaton.
type ReachabilityResult struct {
	TargetLocation     string         `json:"target_location"`
	TargetReachable    bool           `json:"target_reachable"`
	ReachableLocations []string       `json:"reachable_locations"`
	ExploredZones      int            `json:"explored_zones"`
	WitnessActions     []string       `json:"witness_actions,omitempty"`
	TargetClockBounds  map[string][2]int `json:"target_clock_bounds,omitempty"`
}

// VerifyTimedReachability performs forward DBM zone-graph reachability analysis on ta
// to determine whether targetLocation is reachable while respecting all location invariants and transition guards.
func VerifyTimedReachability(ta *TimedAutomaton, targetLocation string) (*ReachabilityResult, error) {
	if ta == nil || len(ta.Locations) == 0 || ta.InitialLocation == "" {
		return nil, ErrInvalidAutomaton
	}
	clockIdx := make(map[string]int, len(ta.Clocks))
	for i, c := range ta.Clocks {
		clockIdx[c] = i + 1
	}
	locMap := make(map[string]Location, len(ta.Locations))
	for _, l := range ta.Locations {
		locMap[l.Name] = l
	}
	if _, ok := locMap[ta.InitialLocation]; !ok {
		return nil, ErrInvalidAutomaton
	}

	maxK := 10
	applyList := func(z *ClockZoneDBM, cs []ClockConstraint) bool {
		for _, c := range cs {
			idx, ok := clockIdx[c.Clock]
			if !ok {
				return false
			}
			if c.Bound > maxK {
				maxK = c.Bound
			}
			if !z.ApplyConstraint(idx, c.Op, c.Bound) {
				return false
			}
		}
		return true
	}
	for _, l := range ta.Locations {
		for _, c := range l.Invariants {
			if c.Bound > maxK {
				maxK = c.Bound
			}
		}
	}
	for _, e := range ta.Edges {
		for _, c := range e.Guards {
			if c.Bound > maxK {
				maxK = c.Bound
			}
		}
	}
	maxK += 2

	initZone := NewZeroZone(len(ta.Clocks))
	if !locMap[ta.InitialLocation].Urgent {
		initZone.Future()
	}
	if !applyList(initZone, locMap[ta.InitialLocation].Invariants) {
		return &ReachabilityResult{
			TargetLocation:  targetLocation,
			TargetReachable: false,
		}, nil
	}
	initZone.NormalizeK(maxK)

	type symState struct {
		loc     string
		zone    *ClockZoneDBM
		actions []string
	}

	queue := []symState{{loc: ta.InitialLocation, zone: initZone, actions: nil}}
	visited := map[string][]*ClockZoneDBM{
		ta.InitialLocation: {initZone.Clone()},
	}
	reachableSet := map[string]bool{ta.InitialLocation: true}
	explored := 0

	var targetState *symState

	for len(queue) > 0 && explored < 2000 {
		curr := queue[0]
		queue = queue[1:]
		explored++

		if curr.loc == targetLocation && targetState == nil {
			cp := curr
			targetState = &cp
		}

		for _, edge := range ta.Edges {
			if edge.Source != curr.loc {
				continue
			}
			nextZ := curr.zone.Clone()
			if !applyList(nextZ, edge.Guards) {
				continue
			}
			for _, rClock := range edge.Resets {
				idx, ok := clockIdx[rClock]
				if !ok {
					return nil, ErrInvalidAutomaton
				}
				nextZ.Reset(idx, 0)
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
			nextZ.NormalizeK(maxK)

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
			nextActs := append(append([]string(nil), curr.actions...), edge.Action)
			queue = append(queue, symState{
				loc:     edge.Target,
				zone:    nextZ,
				actions: nextActs,
			})
		}
	}

	var reachLocs []string
	for _, l := range ta.Locations {
		if reachableSet[l.Name] {
			reachLocs = append(reachLocs, l.Name)
		}
	}

	res := &ReachabilityResult{
		TargetLocation:     targetLocation,
		TargetReachable:    targetState != nil,
		ReachableLocations: reachLocs,
		ExploredZones:      explored,
	}
	if targetState != nil {
		res.WitnessActions = targetState.actions
		bounds := make(map[string][2]int, len(ta.Clocks))
		for i, c := range ta.Clocks {
			lo, hi, inf := targetState.zone.ClockInterval(i + 1)
			if inf {
				hi = -1
			}
			bounds[c] = [2]int{lo, hi}
		}
		res.TargetClockBounds = bounds
	}
	return res, nil
}
