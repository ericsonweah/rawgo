package absinterp

import (
	"errors"
	"fmt"
	"math"
)

const (
	// NegInf represents -infinity in extended integer interval arithmetic.
	NegInf int64 = math.MinInt64 / 4
	// PosInf represents +infinity in extended integer interval arithmetic.
	PosInf int64 = math.MaxInt64 / 4
)

var (
	// ErrPotentialDivByZero is returned when an abstract divisor interval contains 0.
	ErrPotentialDivByZero = errors.New("absinterp: abstract divisor interval contains zero")
)

// Interval represents an element of the Interval lattice [Low, High] U {Bottom}.
type Interval struct {
	Bottom bool  `json:"bottom"`
	Low    int64 `json:"low"`
	High   int64 `json:"high"`
}

// BottomInterval returns the empty (unreachable) abstract interval.
func BottomInterval() Interval {
	return Interval{Bottom: true, Low: 1, High: -1}
}

// TopInterval returns [-inf, +inf].
func TopInterval() Interval {
	return Interval{Low: NegInf, High: PosInf}
}

// ConstInterval returns the singleton interval [c, c].
func ConstInterval(c int64) Interval {
	return Interval{Low: c, High: c}
}

// NewInterval constructs [low, high], normalizing to Bottom if low > high.
func NewInterval(low, high int64) Interval {
	if low < NegInf {
		low = NegInf
	}
	if high > PosInf {
		high = PosInf
	}
	if low > high {
		return BottomInterval()
	}
	return Interval{Low: low, High: high}
}

// IsBottom reports whether the interval is empty.
func (iv Interval) IsBottom() bool {
	return iv.Bottom || iv.Low > iv.High
}

// Contains reports whether x lies inside iv.
func (iv Interval) Contains(x int64) bool {
	if iv.IsBottom() {
		return false
	}
	return x >= iv.Low && x <= iv.High
}

// SubsetEq reports whether iv is a subset of other in the interval lattice.
func (iv Interval) SubsetEq(other Interval) bool {
	if iv.IsBottom() {
		return true
	}
	if other.IsBottom() {
		return false
	}
	return iv.Low >= other.Low && iv.High <= other.High
}

// Equal reports whether two intervals are identical.
func (iv Interval) Equal(other Interval) bool {
	if iv.IsBottom() && other.IsBottom() {
		return true
	}
	if iv.IsBottom() != other.IsBottom() {
		return false
	}
	return iv.Low == other.Low && iv.High == other.High
}

// String formats the interval using mathematical notation.
func (iv Interval) String() string {
	if iv.IsBottom() {
		return "⊥"
	}
	lo := fmt.Sprintf("%d", iv.Low)
	if iv.Low <= NegInf {
		lo = "-∞"
	}
	hi := fmt.Sprintf("%d", iv.High)
	if iv.High >= PosInf {
		hi = "+∞"
	}
	return fmt.Sprintf("[%s, %s]", lo, hi)
}

// Join computes the least upper bound (convex hull) of two intervals.
func (iv Interval) Join(other Interval) Interval {
	if iv.IsBottom() {
		return other
	}
	if other.IsBottom() {
		return iv
	}
	lo := iv.Low
	if other.Low < lo {
		lo = other.Low
	}
	hi := iv.High
	if other.High > hi {
		hi = other.High
	}
	return NewInterval(lo, hi)
}

// Meet computes the greatest lower bound (intersection) of two intervals.
func (iv Interval) Meet(other Interval) Interval {
	if iv.IsBottom() || other.IsBottom() {
		return BottomInterval()
	}
	lo := iv.Low
	if other.Low > lo {
		lo = other.Low
	}
	hi := iv.High
	if other.High < hi {
		hi = other.High
	}
	if lo > hi {
		return BottomInterval()
	}
	return NewInterval(lo, hi)
}

// Widen applies the standard Cousot-Cousot interval widening operator (iv ∇ next)
// with optional threshold landmarks.
func (iv Interval) Widen(next Interval, thresholds ...int64) Interval {
	if iv.IsBottom() {
		return next
	}
	if next.IsBottom() {
		return iv
	}
	lo := iv.Low
	if next.Low < iv.Low {
		lo = NegInf
		for _, t := range thresholds {
			if t <= next.Low && t > lo {
				lo = t
			}
		}
	}
	hi := iv.High
	if next.High > iv.High {
		hi = PosInf
		for _, t := range thresholds {
			if t >= next.High && t < hi {
				hi = t
			}
		}
	}
	return NewInterval(lo, hi)
}

// Narrow applies the Cousot-Cousot interval narrowing operator (iv Δ next)
// to recover precision after widening.
func (iv Interval) Narrow(next Interval) Interval {
	if iv.IsBottom() || next.IsBottom() {
		return BottomInterval()
	}
	lo := iv.Low
	if iv.Low <= NegInf {
		lo = next.Low
	}
	hi := iv.High
	if iv.High >= PosInf {
		hi = next.High
	}
	return NewInterval(lo, hi)
}

func satAdd(a, b int64) int64 {
	if a <= NegInf || b <= NegInf {
		return NegInf
	}
	if a >= PosInf || b >= PosInf {
		return PosInf
	}
	s := a + b
	if s < NegInf {
		return NegInf
	}
	if s > PosInf {
		return PosInf
	}
	return s
}

func satSub(a, b int64) int64 {
	if a <= NegInf || b >= PosInf {
		return NegInf
	}
	if a >= PosInf || b <= NegInf {
		return PosInf
	}
	d := a - b
	if d < NegInf {
		return NegInf
	}
	if d > PosInf {
		return PosInf
	}
	return d
}

func satMul(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	if a <= NegInf {
		if b > 0 {
			return NegInf
		}
		return PosInf
	}
	if a >= PosInf {
		if b > 0 {
			return PosInf
		}
		return NegInf
	}
	if b <= NegInf {
		if a > 0 {
			return NegInf
		}
		return PosInf
	}
	if b >= PosInf {
		if a > 0 {
			return PosInf
		}
		return NegInf
	}
	prod := float64(a) * float64(b)
	if prod <= float64(NegInf) {
		return NegInf
	}
	if prod >= float64(PosInf) {
		return PosInf
	}
	return a * b
}

// Add computes abstract interval addition iv + other.
func (iv Interval) Add(other Interval) Interval {
	if iv.IsBottom() || other.IsBottom() {
		return BottomInterval()
	}
	return NewInterval(satAdd(iv.Low, other.Low), satAdd(iv.High, other.High))
}

// Sub computes abstract interval subtraction iv - other.
func (iv Interval) Sub(other Interval) Interval {
	if iv.IsBottom() || other.IsBottom() {
		return BottomInterval()
	}
	return NewInterval(satSub(iv.Low, other.High), satSub(iv.High, other.Low))
}

// Mul computes abstract interval multiplication iv * other.
func (iv Interval) Mul(other Interval) Interval {
	if iv.IsBottom() || other.IsBottom() {
		return BottomInterval()
	}
	p1 := satMul(iv.Low, other.Low)
	p2 := satMul(iv.Low, other.High)
	p3 := satMul(iv.High, other.Low)
	p4 := satMul(iv.High, other.High)
	lo := p1
	for _, v := range []int64{p2, p3, p4} {
		if v < lo {
			lo = v
		}
	}
	hi := p1
	for _, v := range []int64{p2, p3, p4} {
		if v > hi {
			hi = v
		}
	}
	return NewInterval(lo, hi)
}

// Div computes abstract integer division iv / other, returning ErrPotentialDivByZero if 0 ∈ other.
func (iv Interval) Div(other Interval) (Interval, error) {
	if iv.IsBottom() || other.IsBottom() {
		return BottomInterval(), nil
	}
	if other.Contains(0) {
		return TopInterval(), ErrPotentialDivByZero
	}
	var candidates []int64
	for _, num := range []int64{iv.Low, iv.High} {
		for _, den := range []int64{other.Low, other.High} {
			if num <= NegInf {
				if den > 0 {
					candidates = append(candidates, NegInf)
				} else {
					candidates = append(candidates, PosInf)
				}
			} else if num >= PosInf {
				if den > 0 {
					candidates = append(candidates, PosInf)
				} else {
					candidates = append(candidates, NegInf)
				}
			} else if den <= NegInf || den >= PosInf {
				candidates = append(candidates, 0)
			} else {
				candidates = append(candidates, num/den)
			}
		}
	}
	lo, hi := candidates[0], candidates[0]
	for _, c := range candidates[1:] {
		if c < lo {
			lo = c
		}
		if c > hi {
			hi = c
		}
	}
	return NewInterval(lo, hi), nil
}

// DBM implements a Relational Difference-Bound Matrix (Zone Abstract Domain)
// tracking constraints of the form v_i - v_j <= Matrix[i][j], where index 0 is the constant 0.
type DBM struct {
	Vars   []string          `json:"vars"`
	varIdx map[string]int
	Matrix [][]int64         `json:"matrix"`
	Bottom bool              `json:"bottom"`
}

// NewDBM creates an unconstrained Difference-Bound Matrix over the given variable names.
func NewDBM(vars []string) *DBM {
	n := len(vars) + 1 // index 0 is the zero variable v_0 = 0
	idx := make(map[string]int, len(vars))
	copied := make([]string, len(vars))
	for i, v := range vars {
		copied[i] = v
		idx[v] = i + 1
	}
	mat := make([][]int64, n)
	for i := 0; i < n; i++ {
		mat[i] = make([]int64, n)
		for j := 0; j < n; j++ {
			if i == j {
				mat[i][j] = 0
			} else {
				mat[i][j] = PosInf
			}
		}
	}
	return &DBM{
		Vars:   copied,
		varIdx: idx,
		Matrix: mat,
	}
}

// Clone returns a deep copy of the DBM.
func (d *DBM) Clone() *DBM {
	out := NewDBM(d.Vars)
	out.Bottom = d.Bottom
	for i := range d.Matrix {
		copy(out.Matrix[i], d.Matrix[i])
	}
	return out
}

// AddDiffConstraint adds the relational constraint x - y <= c (pass "" for v_0 = 0).
func (d *DBM) AddDiffConstraint(x, y string, c int64) {
	if d.Bottom {
		return
	}
	ix := 0
	if x != "" {
		var ok bool
		ix, ok = d.varIdx[x]
		if !ok {
			return
		}
	}
	iy := 0
	if y != "" {
		var ok bool
		iy, ok = d.varIdx[y]
		if !ok {
			return
		}
	}
	if c < d.Matrix[ix][iy] {
		d.Matrix[ix][iy] = c
	}
}

// SetIntervalBounds encodes low <= x <= high into the DBM (x - 0 <= high and 0 - x <= -low).
func (d *DBM) SetIntervalBounds(x string, iv Interval) {
	if iv.IsBottom() {
		d.Bottom = true
		return
	}
	if iv.High < PosInf {
		d.AddDiffConstraint(x, "", iv.High)
	}
	if iv.Low > NegInf {
		d.AddDiffConstraint("", x, -iv.Low)
	}
}

// CloseFloydWarshall computes the canonical shortest-path closure of the DBM in O(V^3)
// and returns false if the system of difference constraints is inconsistent (negative cycle).
func (d *DBM) CloseFloydWarshall() bool {
	if d.Bottom {
		return false
	}
	n := len(d.Matrix)
	for k := 0; k < n; k++ {
		for i := 0; i < n; i++ {
			if d.Matrix[i][k] >= PosInf {
				continue
			}
			for j := 0; j < n; j++ {
				if d.Matrix[k][j] >= PosInf {
					continue
				}
				cand := satAdd(d.Matrix[i][k], d.Matrix[k][j])
				if cand < d.Matrix[i][j] {
					d.Matrix[i][j] = cand
				}
			}
		}
	}
	for i := 0; i < n; i++ {
		if d.Matrix[i][i] < 0 {
			d.Bottom = true
			return false
		}
		d.Matrix[i][i] = 0
	}
	return true
}

// ExtractInterval projects variable x from the closed DBM onto an Interval [ -Matrix[0][x], Matrix[x][0] ].
func (d *DBM) ExtractInterval(x string) Interval {
	if d.Bottom {
		return BottomInterval()
	}
	ix, ok := d.varIdx[x]
	if !ok {
		return TopInterval()
	}
	hi := d.Matrix[ix][0]
	lo := NegInf
	if d.Matrix[0][ix] < PosInf {
		lo = -d.Matrix[0][ix]
	}
	return NewInterval(lo, hi)
}

// MaxDiff returns the tightest upper bound on x - y from the DBM.
func (d *DBM) MaxDiff(x, y string) int64 {
	if d.Bottom {
		return NegInf
	}
	ix := d.varIdx[x]
	iy := d.varIdx[y]
	return d.Matrix[ix][iy]
}

// JoinDBM computes the point-wise maximum (join) of two closed DBMs.
func (d *DBM) JoinDBM(other *DBM) *DBM {
	if d.Bottom {
		return other.Clone()
	}
	if other.Bottom {
		return d.Clone()
	}
	out := d.Clone()
	for i := range out.Matrix {
		for j := range out.Matrix[i] {
			if other.Matrix[i][j] > out.Matrix[i][j] {
				out.Matrix[i][j] = other.Matrix[i][j]
			}
		}
	}
	return out
}

// WidenDBM applies point-wise widening on two DBMs: if next[i][j] > d[i][j], relax to +infinity.
func (d *DBM) WidenDBM(next *DBM) *DBM {
	if d.Bottom {
		return next.Clone()
	}
	if next.Bottom {
		return d.Clone()
	}
	out := d.Clone()
	for i := range out.Matrix {
		for j := range out.Matrix[i] {
			if next.Matrix[i][j] > d.Matrix[i][j] {
				out.Matrix[i][j] = PosInf
			}
		}
	}
	return out
}

// LoopAnalysisSpec specifies a counter-controlled loop with affine body updates and array accesses.
type LoopAnalysisSpec struct {
	IndexVar       string            `json:"index_var"`
	InitLow        int64             `json:"init_low"`
	InitHigh       int64             `json:"init_high"`
	GuardUpperExcl int64             `json:"guard_upper_excl"` // loop runs while IndexVar < GuardUpperExcl
	StepLow        int64             `json:"step_low"`
	StepHigh       int64             `json:"step_high"`
	AuxVars        map[string]AffineTransfer `json:"aux_vars,omitempty"`
	ArrayLengths   map[string]int64  `json:"array_lengths,omitempty"` // arrayName -> length checked at IndexVar + offset
	AccessOffsets  map[string]int64  `json:"access_offsets,omitempty"`
}

// AffineTransfer represents AuxVar := Scale * IndexVar + Offset inside the loop body.
type AffineTransfer struct {
	InitLow  int64 `json:"init_low"`
	InitHigh int64 `json:"init_high"`
	Scale    int64 `json:"scale"`
	Offset   int64 `json:"offset"`
}

// LoopFixpointReport summarizes the converged widening/narrowing abstract state and safety checks.
type LoopFixpointReport struct {
	WideningIterations  int                   `json:"widening_iterations"`
	NarrowingIterations int                   `json:"narrowing_iterations"`
	LoopHeadInvariant   map[string]Interval   `json:"loop_head_invariant"`
	LoopBodyInvariant   map[string]Interval   `json:"loop_body_invariant"`
	LoopExitInvariant   map[string]Interval   `json:"loop_exit_invariant"`
	RelationalMaxDiffs  map[string]int64      `json:"relational_max_diffs"`
	ArrayBoundsSafe     bool                  `json:"array_bounds_safe"`
	Violations          []string              `json:"violations,omitempty"`
}

// AnalyzeLoopFixpoint executes Cousot-Cousot abstract interpretation with widening (∇)
// and narrowing (Δ) to synthesize inductive loop invariants and verify array bounds.
func AnalyzeLoopFixpoint(spec LoopAnalysisSpec) LoopFixpointReport {
	stepIv := NewInterval(spec.StepLow, spec.StepHigh)
	if stepIv.IsBottom() || stepIv.Low <= 0 {
		stepIv = ConstInterval(1)
	}
	guardBody := NewInterval(NegInf, spec.GuardUpperExcl-1)
	guardExit := NewInterval(spec.GuardUpperExcl, PosInf)
	thresholds := []int64{0, spec.InitLow, spec.GuardUpperExcl - 1, spec.GuardUpperExcl}

	head := NewInterval(spec.InitLow, spec.InitHigh)
	widenIters := 0
	for iter := 0; iter < 32; iter++ {
		widenIters++
		inBody := head.Meet(guardBody)
		afterStep := inBody.Add(stepIv)
		joined := NewInterval(spec.InitLow, spec.InitHigh).Join(afterStep)
		nextHead := head.Widen(joined, thresholds...)
		if nextHead.Equal(head) {
			break
		}
		head = nextHead
	}

	narrowIters := 0
	for iter := 0; iter < 16; iter++ {
		narrowIters++
		inBody := head.Meet(guardBody)
		afterStep := inBody.Add(stepIv)
		joined := NewInterval(spec.InitLow, spec.InitHigh).Join(afterStep)
		nextHead := head.Narrow(joined)
		if nextHead.Equal(head) {
			break
		}
		head = nextHead
	}

	bodyIdx := head.Meet(guardBody)
	exitIdx := head.Meet(guardExit)

	headMap := map[string]Interval{spec.IndexVar: head}
	bodyMap := map[string]Interval{spec.IndexVar: bodyIdx}
	exitMap := map[string]Interval{spec.IndexVar: exitIdx}

	vars := []string{spec.IndexVar}
	for aux := range spec.AuxVars {
		vars = append(vars, aux)
	}
	dbm := NewDBM(vars)
	dbm.SetIntervalBounds(spec.IndexVar, bodyIdx)

	for aux, tr := range spec.AuxVars {
		initIv := NewInterval(tr.InitLow, tr.InitHigh)
		bodyAux := bodyIdx.Mul(ConstInterval(tr.Scale)).Add(ConstInterval(tr.Offset))
		bodyMap[aux] = bodyAux
		headMap[aux] = initIv.Join(bodyAux)
		exitMap[aux] = exitIdx.Mul(ConstInterval(tr.Scale)).Add(ConstInterval(tr.Offset))
		dbm.SetIntervalBounds(aux, bodyAux)
		if tr.Scale == 1 {
			dbm.AddDiffConstraint(aux, spec.IndexVar, tr.Offset)
			dbm.AddDiffConstraint(spec.IndexVar, aux, -tr.Offset)
		}
	}
	dbm.CloseFloydWarshall()

	relDiffs := make(map[string]int64)
	for aux := range spec.AuxVars {
		relDiffs[aux+"-"+spec.IndexVar] = dbm.MaxDiff(aux, spec.IndexVar)
	}

	var violations []string
	for arr, length := range spec.ArrayLengths {
		offset := spec.AccessOffsets[arr]
		accessIv := bodyIdx.Add(ConstInterval(offset))
		if accessIv.IsBottom() {
			continue
		}
		if accessIv.Low < 0 || accessIv.High >= length {
			violations = append(violations, fmt.Sprintf("array %s[%s%+d] abstract range %s exceeds [0, %d]", arr, spec.IndexVar, offset, accessIv.String(), length-1))
		}
	}

	return LoopFixpointReport{
		WideningIterations:  widenIters,
		NarrowingIterations: narrowIters,
		LoopHeadInvariant:   headMap,
		LoopBodyInvariant:   bodyMap,
		LoopExitInvariant:   exitMap,
		RelationalMaxDiffs:  relDiffs,
		ArrayBoundsSafe:     len(violations) == 0,
		Violations:          violations,
	}
}
