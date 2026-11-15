package absinterp

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

var (
	// ErrOctagonVarNotFound indicates an unknown variable name or mismatched variable environment.
	ErrOctagonVarNotFound = errors.New("absinterp/octagon: variable not found or domain variable mismatch")
	// ErrOctagonInvalidConstraint indicates an invalid sign coefficient outside {-1, 0, +1}.
	ErrOctagonInvalidConstraint = errors.New("absinterp/octagon: sign coefficient must be in {-1, 0, +1}")
)

// OctagonState implements Antoine Miné's (2006) Relational Octagon Abstract Domain
// over n integer variables (x_0, ..., x_{n-1}) using a 2n x 2n Difference-Bound Matrix
// over signed variables:
//
//	v_{2i}   = +x_i
//	v_{2i+1} = -x_i   (with bar involution bar(p) = p ^ 1 so v_{bar(p)} = -v_p)
//
// Matrix[p][q] encodes the upper bound v_p - v_q <= Matrix[p][q] (with PosInf representing +infinity):
//   - Unary upper bound: x_i <= u  <=>  v_{2i} - v_{2i+1} = 2*x_i <= 2*u  (Matrix[2i][2i+1] <= 2*u)
//   - Unary lower bound: x_i >= l  <=>  v_{2i+1} - v_{2i} = -2*x_i <= -2*l (Matrix[2i+1][2i] <= -2*l)
//   - Binary difference: x_i - x_j <= c  <=>  Matrix[2i][2j] <= c  and  Matrix[2j+1][2i+1] <= c
//   - Binary sum:        x_i + x_j <= c  <=>  Matrix[2i][2j+1] <= c and Matrix[2j][2i+1] <= c
//   - Negated sum:      -x_i - x_j <= c  <=>  Matrix[2i+1][2j] <= c and Matrix[2j+1][2i] <= c
type OctagonState struct {
	Vars   []string       `json:"vars"`
	varIdx map[string]int // variable name -> 0..n-1
	Matrix [][]int64      `json:"matrix"` // 2n x 2n coherent difference-bound matrix
	Bottom bool           `json:"bottom"`
}

// NewOctagonState constructs the unconstrained Top octagon state over vars.
func NewOctagonState(vars []string) *OctagonState {
	n := len(vars)
	dim := 2 * n
	copied := make([]string, n)
	idx := make(map[string]int, n)
	for i, v := range vars {
		copied[i] = v
		idx[v] = i
	}
	mat := make([][]int64, dim)
	for p := 0; p < dim; p++ {
		row := make([]int64, dim)
		for q := 0; q < dim; q++ {
			if p == q {
				row[q] = 0
			} else {
				row[q] = PosInf
			}
		}
		mat[p] = row
	}
	return &OctagonState{
		Vars:   copied,
		varIdx: idx,
		Matrix: mat,
	}
}

// BottomOctagonState returns the unreachable/empty Bottom octagon state over vars.
func BottomOctagonState(vars []string) *OctagonState {
	st := NewOctagonState(vars)
	st.Bottom = true
	return st
}

// OctagonBar computes Miné's signed-variable bar involution bar(p) = p ^ 1 (2i <-> 2i+1).
func OctagonBar(p int) int { return p ^ 1 }

func floorDiv2(x int64) int64 {
	if x >= 0 {
		return x / 2
	}
	return (x - 1) / 2
}

func octNeg(v int64) int64 {
	if v == math.MinInt64 || v <= NegInf {
		return PosInf
	}
	if v >= PosInf {
		return NegInf
	}
	return -v
}

func octDouble(v int64) int64 {
	if v >= PosInf || v > PosInf/2 {
		return PosInf
	}
	if v <= NegInf || v < NegInf/2 {
		return NegInf
	}
	return 2 * v
}

func octAdd(a, b int64) int64 {
	if a >= PosInf || b >= PosInf {
		return PosInf
	}
	if b > 0 && a > PosInf-b {
		return PosInf
	}
	if b < 0 && a < NegInf-b {
		return NegInf
	}
	return a + b
}

func octClamp(v int64) int64 {
	if v >= PosInf {
		return PosInf
	}
	if v <= NegInf {
		return NegInf
	}
	return v
}

// Clone returns an independent deep copy of o.
func (o *OctagonState) Clone() *OctagonState {
	if o == nil {
		return nil
	}
	out := NewOctagonState(o.Vars)
	out.Bottom = o.Bottom
	for p := range o.Matrix {
		copy(out.Matrix[p], o.Matrix[p])
	}
	return out
}

// IsBottom reports whether the octagon represents the empty set of integer valuations.
func (o *OctagonState) IsBottom() bool {
	return o == nil || o.Bottom
}

// Dim returns the signed variable matrix dimension 2n.
func (o *OctagonState) Dim() int {
	if o == nil {
		return 0
	}
	return len(o.Matrix)
}

func (o *OctagonState) sameVars(other *OctagonState) bool {
	if o == nil || other == nil || len(o.Vars) != len(other.Vars) {
		return false
	}
	for i := range o.Vars {
		if o.Vars[i] != other.Vars[i] {
			return false
		}
	}
	return true
}

func (o *OctagonState) tightenEntry(p, q int, bound int64) {
	if o.Bottom {
		return
	}
	b := octClamp(bound)
	if b < o.Matrix[p][q] {
		o.Matrix[p][q] = b
	}
	qb, pb := q^1, p^1
	if b < o.Matrix[qb][pb] {
		o.Matrix[qb][pb] = b
	}
	if p == q && b < 0 {
		o.Bottom = true
	}
}

// SetInterval encodes unary bounds x in [iv.Low, iv.High] as 2*x <= 2*High and -2*x <= -2*Low.
func (o *OctagonState) SetInterval(x string, iv Interval) error {
	if o.IsBottom() {
		return nil
	}
	idx, ok := o.varIdx[x]
	if !ok {
		return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, x)
	}
	if iv.IsBottom() {
		o.Bottom = true
		return nil
	}
	if iv.High < PosInf {
		o.tightenEntry(2*idx, 2*idx+1, octDouble(iv.High))
	}
	if iv.Low > NegInf {
		o.tightenEntry(2*idx+1, 2*idx, octDouble(octNeg(iv.Low)))
	}
	return nil
}

// AddConstraint encodes a general octagonal guard (signX * x + signY * y <= c)
// where signX, signY in {-1, 0, +1}. Both coherent matrix entries (m_{pq} and m_{bar(q)bar(p)}) are updated.
func (o *OctagonState) AddConstraint(x string, signX int, y string, signY int, c int64) error {
	if o.IsBottom() {
		return nil
	}
	if signX < -1 || signX > 1 || signY < -1 || signY > 1 {
		return ErrOctagonInvalidConstraint
	}
	c = octClamp(c)
	if c >= PosInf {
		return nil
	}
	if signX == 0 && signY == 0 {
		if c < 0 {
			o.Bottom = true
		}
		return nil
	}
	if signY == 0 || y == "" {
		ix, ok := o.varIdx[x]
		if !ok {
			return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, x)
		}
		if signX == 1 {
			o.tightenEntry(2*ix, 2*ix+1, octDouble(c))
		} else if signX == -1 {
			o.tightenEntry(2*ix+1, 2*ix, octDouble(c))
		}
		return nil
	}
	if signX == 0 || x == "" {
		return o.AddConstraint(y, signY, "", 0, c)
	}
	ix, okX := o.varIdx[x]
	iy, okY := o.varIdx[y]
	if !okX {
		return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, x)
	}
	if !okY {
		return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, y)
	}
	if ix == iy {
		sumSign := signX + signY
		switch sumSign {
		case 0:
			if c < 0 {
				o.Bottom = true
			}
		case 2:
			// 2*x <= c  <=>  x <= floor(c/2)  <=>  2*x <= 2*floor(c/2)
			o.tightenEntry(2*ix, 2*ix+1, octDouble(floorDiv2(c)))
		case -2:
			o.tightenEntry(2*ix+1, 2*ix, octDouble(floorDiv2(c)))
		}
		return nil
	}
	// Binary constraint: (signX * x_ix) - (-signY * x_iy) <= c
	p := 2 * ix
	if signX == -1 {
		p = 2*ix + 1
	}
	q := 2*iy + 1
	if signY == -1 {
		q = 2 * iy
	}
	o.tightenEntry(p, q, c)
	return nil
}

// AddDiffLeq encodes x - y <= c.
func (o *OctagonState) AddDiffLeq(x, y string, c int64) error {
	return o.AddConstraint(x, +1, y, -1, c)
}

// AddSumLeq encodes x + y <= c.
func (o *OctagonState) AddSumLeq(x, y string, c int64) error {
	return o.AddConstraint(x, +1, y, +1, c)
}

// AddSumGeq encodes x + y >= c (equivalently -x - y <= -c).
func (o *OctagonState) AddSumGeq(x, y string, c int64) error {
	return o.AddConstraint(x, -1, y, -1, octNeg(c))
}

// AddSumEq encodes exact conservation equality x + y == c.
func (o *OctagonState) AddSumEq(x, y string, c int64) error {
	if err := o.AddSumLeq(x, y, c); err != nil {
		return err
	}
	return o.AddSumGeq(x, y, c)
}

// StrongClosure executes Miné's coherent strong closure + Bagnara-Hill-Zaffanella integer tight closure:
//  1. Enforces bar-symmetry m_{ij} = min(m_{ij}, m_{bar(j)bar(i)}).
//  2. Runs 2n x 2n all-pairs shortest-path Floyd-Warshall respecting bar-symmetry.
//  3. Detects negative cycles m_{ii} < 0 (marking Bottom and returning false).
//  4. Tightens integer unary bounds m_{i,bar(i)} = 2 * floor(m_{i,bar(i)} / 2) and checks unary consistency.
//  5. Applies unary-to-binary strengthening: m_{ij} = min(m_{ij}, floor((m_{i,bar(i)} + m_{bar(j),j}) / 2)).
func (o *OctagonState) StrongClosure() bool {
	if o.IsBottom() {
		return false
	}
	dim := len(o.Matrix)
	if dim == 0 {
		return true
	}

	// 1. Symmetrize coherent pairs m_{ij} = m_{bar(j)bar(i)}
	for i := 0; i < dim; i++ {
		ib := i ^ 1
		for j := 0; j < dim; j++ {
			jb := j ^ 1
			if o.Matrix[jb][ib] < o.Matrix[i][j] {
				o.Matrix[i][j] = o.Matrix[jb][ib]
			} else if o.Matrix[i][j] < o.Matrix[jb][ib] {
				o.Matrix[jb][ib] = o.Matrix[i][j]
			}
		}
	}

	// 2. Coherent Floyd-Warshall all-pairs shortest paths (including Miné's 2k <-> 2k+1 indirect paths)
	for k := 0; k < dim; k++ {
		for i := 0; i < dim; i++ {
			mik := o.Matrix[i][k]
			if mik >= PosInf {
				continue
			}
			rowI := o.Matrix[i]
			rowK := o.Matrix[k]
			for j := 0; j < dim; j++ {
				mkj := rowK[j]
				if mkj >= PosInf {
					continue
				}
				cand := octAdd(mik, mkj)
				if cand < rowI[j] {
					rowI[j] = cand
				}
			}
		}
	}

	// 3. Negative-cycle emptiness check & diagonal normalization
	for i := 0; i < dim; i++ {
		if o.Matrix[i][i] < 0 {
			o.Bottom = true
			return false
		}
		o.Matrix[i][i] = 0
	}

	// 4. Integer Z-octagon unary parity tightening: 2*v_i <= c  ==>  2*v_i <= 2*floor(c/2)
	for i := 0; i < dim; i++ {
		ib := i ^ 1
		if o.Matrix[i][ib] < PosInf {
			o.Matrix[i][ib] = octDouble(floorDiv2(o.Matrix[i][ib]))
		}
	}
	for v := 0; v < dim; v += 2 {
		if o.Matrix[v][v+1] < PosInf && o.Matrix[v+1][v] < PosInf {
			if octAdd(o.Matrix[v][v+1], o.Matrix[v+1][v]) < 0 {
				o.Bottom = true
				return false
			}
		}
	}

	// 5. Miné's unary-tightening strengthening:
	//    m_{ij} = min(m_{ij}, floor((m_{i,bar(i)} + m_{bar(j),j}) / 2))
	for i := 0; i < dim; i++ {
		ib := i ^ 1
		miiBar := o.Matrix[i][ib]
		if miiBar >= PosInf {
			continue
		}
		for j := 0; j < dim; j++ {
			if i == j {
				continue
			}
			jb := j ^ 1
			mjBarj := o.Matrix[jb][j]
			if mjBarj >= PosInf {
				continue
			}
			sum := octAdd(miiBar, mjBarj)
			if sum < PosInf {
				cand := floorDiv2(sum)
				if cand < o.Matrix[i][j] {
					o.Matrix[i][j] = cand
				}
			}
		}
	}

	// 6. Final coherence check & negative-diagonal guard
	for i := 0; i < dim; i++ {
		if o.Matrix[i][i] < 0 {
			o.Bottom = true
			return false
		}
		o.Matrix[i][i] = 0
		ib := i ^ 1
		for j := 0; j < dim; j++ {
			jb := j ^ 1
			if o.Matrix[jb][ib] < o.Matrix[i][j] {
				o.Matrix[i][j] = o.Matrix[jb][ib]
			} else if o.Matrix[i][j] < o.Matrix[jb][ib] {
				o.Matrix[jb][ib] = o.Matrix[i][j]
			}
		}
	}
	return true
}

// IsStronglyClosed checks whether o is either Bottom or already invariant under StrongClosure().
func (o *OctagonState) IsStronglyClosed() bool {
	if o.IsBottom() {
		return true
	}
	cp := o.Clone()
	if !cp.StrongClosure() {
		return false
	}
	dim := len(o.Matrix)
	for i := 0; i < dim; i++ {
		for j := 0; j < dim; j++ {
			if o.Matrix[i][j] != cp.Matrix[i][j] {
				return false
			}
		}
	}
	return true
}

// ExtractInterval projects variable x onto an Interval [ -m_{2i+1,2i}/2, m_{2i,2i+1}/2 ].
func (o *OctagonState) ExtractInterval(x string) Interval {
	if o.IsBottom() {
		return BottomInterval()
	}
	ix, ok := o.varIdx[x]
	if !ok {
		return TopInterval()
	}
	hi := PosInf
	if o.Matrix[2*ix][2*ix+1] < PosInf {
		hi = floorDiv2(o.Matrix[2*ix][2*ix+1])
	}
	lo := NegInf
	if o.Matrix[2*ix+1][2*ix] < PosInf {
		// -2*x <= c  <=>  x >= ceil(-c/2) = -floor(c/2)
		lo = octNeg(floorDiv2(o.Matrix[2*ix+1][2*ix]))
	}
	return NewInterval(lo, hi)
}

// ExtractSumInterval extracts the exact relational interval bound on x + y from the octagon.
func (o *OctagonState) ExtractSumInterval(x, y string) Interval {
	if o.IsBottom() {
		return BottomInterval()
	}
	ix, okX := o.varIdx[x]
	iy, okY := o.varIdx[y]
	if !okX || !okY {
		return TopInterval()
	}
	if ix == iy {
		iv := o.ExtractInterval(x)
		return iv.Add(iv)
	}
	// x + y <= Matrix[2*ix][2*iy+1] and -(x + y) <= Matrix[2*ix+1][2*iy]
	hi := o.Matrix[2*ix][2*iy+1]
	lo := NegInf
	if o.Matrix[2*ix+1][2*iy] < PosInf {
		lo = octNeg(o.Matrix[2*ix+1][2*iy])
	}
	return NewInterval(lo, hi)
}

// ExtractDiffInterval extracts the exact relational interval bound on x - y from the octagon.
func (o *OctagonState) ExtractDiffInterval(x, y string) Interval {
	if o.IsBottom() {
		return BottomInterval()
	}
	ix, okX := o.varIdx[x]
	iy, okY := o.varIdx[y]
	if !okX || !okY {
		return TopInterval()
	}
	if ix == iy {
		return ConstInterval(0)
	}
	// x - y <= Matrix[2*ix][2*iy] and y - x <= Matrix[2*iy][2*ix]
	hi := o.Matrix[2*ix][2*iy]
	lo := NegInf
	if o.Matrix[2*iy][2*ix] < PosInf {
		lo = octNeg(o.Matrix[2*iy][2*ix])
	}
	return NewInterval(lo, hi)
}

// --- 2. Abstract Transformers (Forget, Constant, Invertible Shift/Sign, Linear Var+Offset) ---

// ForgetVar projects out variable x, erasing all constraints mentioning +x or -x.
// When called on a strongly closed octagon, all transitive relations among the remaining variables are preserved!
func (o *OctagonState) ForgetVar(x string) error {
	if o.IsBottom() {
		return nil
	}
	ix, ok := o.varIdx[x]
	if !ok {
		return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, x)
	}
	dim := len(o.Matrix)
	p0, p1 := 2*ix, 2*ix+1
	for k := 0; k < dim; k++ {
		o.Matrix[p0][k] = PosInf
		o.Matrix[p1][k] = PosInf
		o.Matrix[k][p0] = PosInf
		o.Matrix[k][p1] = PosInf
	}
	o.Matrix[p0][p0] = 0
	o.Matrix[p1][p1] = 0
	return nil
}

// AssignConst applies the non-invertible assignment x := c.
func (o *OctagonState) AssignConst(x string, c int64) error {
	if o.IsBottom() {
		return nil
	}
	if _, ok := o.varIdx[x]; !ok {
		return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, x)
	}
	if !o.StrongClosure() {
		return nil
	}
	if err := o.ForgetVar(x); err != nil {
		return err
	}
	if err := o.SetInterval(x, ConstInterval(c)); err != nil {
		return err
	}
	o.StrongClosure()
	return nil
}

// AssignAddConst applies the exact invertible octagon translation x := x + c in O(n) time,
// preserving strong closure and all relational sum/difference invariants without precision loss!
func (o *OctagonState) AssignAddConst(x string, c int64) error {
	if o.IsBottom() || c == 0 {
		return nil
	}
	ix, ok := o.varIdx[x]
	if !ok {
		return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, x)
	}
	dim := len(o.Matrix)
	pos := 2 * ix
	neg := 2*ix + 1
	negC := octNeg(c)
	twoC := octDouble(c)
	negTwoC := octDouble(negC)

	for k := 0; k < dim; k++ {
		if k == pos || k == neg {
			continue
		}
		// v'_pos - v_k = (v_pos - v_k) + c
		o.Matrix[pos][k] = octAdd(o.Matrix[pos][k], c)
		// v_k - v'_pos = (v_k - v_pos) - c
		o.Matrix[k][pos] = octAdd(o.Matrix[k][pos], negC)
		// v'_neg - v_k = (v_neg - v_k) - c
		o.Matrix[neg][k] = octAdd(o.Matrix[neg][k], negC)
		// v_k - v'_neg = (v_k - v_neg) + c
		o.Matrix[k][neg] = octAdd(o.Matrix[k][neg], c)
	}
	// Unary entries: 2*x' = 2*x + 2*c and -2*x' = -2*x - 2*c
	o.Matrix[pos][neg] = octAdd(o.Matrix[pos][neg], twoC)
	o.Matrix[neg][pos] = octAdd(o.Matrix[neg][pos], negTwoC)
	return nil
}

// AssignNegate applies the exact invertible negation x := -x by swapping signed indices 2i <-> 2i+1.
func (o *OctagonState) AssignNegate(x string) error {
	if o.IsBottom() {
		return nil
	}
	ix, ok := o.varIdx[x]
	if !ok {
		return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, x)
	}
	dim := len(o.Matrix)
	p0, p1 := 2*ix, 2*ix+1
	o.Matrix[p0], o.Matrix[p1] = o.Matrix[p1], o.Matrix[p0]
	for k := 0; k < dim; k++ {
		o.Matrix[k][p0], o.Matrix[k][p1] = o.Matrix[k][p1], o.Matrix[k][p0]
	}
	return nil
}

// AssignVarOffset applies the octagonal assignment dst := signSrc * src + c where signSrc in {-1, +1}:
//   - Invertible self-updates (dst == src): handled exactly via AssignAddConst / AssignNegate.
//   - Non-invertible copies (dst != src): closes o, forgets dst, imposes dst - signSrc*src == c, and re-closes.
func (o *OctagonState) AssignVarOffset(dst string, signSrc int, src string, c int64) error {
	if o.IsBottom() {
		return nil
	}
	if signSrc != 1 && signSrc != -1 {
		return ErrOctagonInvalidConstraint
	}
	if _, ok := o.varIdx[dst]; !ok {
		return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, dst)
	}
	if _, ok := o.varIdx[src]; !ok {
		return fmt.Errorf("%w: %s", ErrOctagonVarNotFound, src)
	}
	if dst == src {
		if signSrc == 1 {
			return o.AssignAddConst(dst, c)
		}
		if err := o.AssignNegate(dst); err != nil {
			return err
		}
		return o.AssignAddConst(dst, c)
	}
	if !o.StrongClosure() {
		return nil
	}
	if err := o.ForgetVar(dst); err != nil {
		return err
	}
	// dst - signSrc * src <= c  AND  -dst + signSrc * src <= -c
	if err := o.AddConstraint(dst, +1, src, -signSrc, c); err != nil {
		return err
	}
	if err := o.AddConstraint(dst, -1, src, +signSrc, octNeg(c)); err != nil {
		return err
	}
	o.StrongClosure()
	return nil
}

// --- 3. Lattice Operations: SubsetEq, Equal, Join (sqcup), Meet (sqcap), Widening (nabla), Narrowing (Delta) ---

// SubsetEq decides the abstract order o <= other (after closing copies of non-bottom inputs).
func (o *OctagonState) SubsetEq(other *OctagonState) bool {
	if o.IsBottom() {
		return true
	}
	if other.IsBottom() || !o.sameVars(other) {
		return false
	}
	a := o.Clone()
	if !a.StrongClosure() {
		return true
	}
	b := other.Clone()
	if !b.StrongClosure() {
		return false
	}
	for i := range a.Matrix {
		for j := range a.Matrix[i] {
			if a.Matrix[i][j] > b.Matrix[i][j] {
				return false
			}
		}
	}
	return true
}

// Equal decides canonical equivalence of two OctagonStates over the same variable list.
func (o *OctagonState) Equal(other *OctagonState) bool {
	if o.IsBottom() && other.IsBottom() {
		return true
	}
	if o.IsBottom() != other.IsBottom() || !o.sameVars(other) {
		return false
	}
	a := o.Clone()
	b := other.Clone()
	okA := a.StrongClosure()
	okB := b.StrongClosure()
	if !okA && !okB {
		return true
	}
	if okA != okB {
		return false
	}
	for i := range a.Matrix {
		for j := range a.Matrix[i] {
			if a.Matrix[i][j] != b.Matrix[i][j] {
				return false
			}
		}
	}
	return true
}

// Join computes the least upper bound (o sqcup other) via point-wise maximum on strongly closed arguments.
// By Miné (2006, Theorem 3), the point-wise maximum of two strongly closed octagons is strongly closed!
func (o *OctagonState) Join(other *OctagonState) (*OctagonState, error) {
	if o == nil && other == nil {
		return nil, ErrOctagonVarNotFound
	}
	if o != nil && other != nil && !o.sameVars(other) {
		return nil, ErrOctagonVarNotFound
	}
	if o.IsBottom() {
		cp := other.Clone()
		cp.StrongClosure()
		return cp, nil
	}
	if other.IsBottom() {
		cp := o.Clone()
		cp.StrongClosure()
		return cp, nil
	}
	a := o.Clone()
	b := other.Clone()
	okA := a.StrongClosure()
	okB := b.StrongClosure()
	if !okA && !okB {
		return BottomOctagonState(o.Vars), nil
	}
	if !okA {
		return b, nil
	}
	if !okB {
		return a, nil
	}
	out := a.Clone()
	for i := range out.Matrix {
		for j := range out.Matrix[i] {
			if b.Matrix[i][j] > out.Matrix[i][j] {
				out.Matrix[i][j] = b.Matrix[i][j]
			}
		}
	}
	return out, nil
}

// Meet computes the greatest lower bound (o sqcap other) via point-wise minimum followed by StrongClosure().
func (o *OctagonState) Meet(other *OctagonState) (*OctagonState, error) {
	if o == nil || other == nil || !o.sameVars(other) {
		return nil, ErrOctagonVarNotFound
	}
	if o.IsBottom() || other.IsBottom() {
		return BottomOctagonState(o.Vars), nil
	}
	out := o.Clone()
	for i := range out.Matrix {
		for j := range out.Matrix[i] {
			if other.Matrix[i][j] < out.Matrix[i][j] {
				out.Matrix[i][j] = other.Matrix[i][j]
			}
		}
	}
	out.StrongClosure()
	return out, nil
}

// Widen computes Miné's octagon widening (o nabla next) with optional finite threshold landmarks.
//
// CRITICAL (Miné 2006, Section 3.6 / Theorem 5):
// StrongClosure MUST NOT be applied to the output of Widen during ascending Kleene iteration,
// nor to the left-hand accumulator o (which may hold pre-closed widened entries), otherwise
// unary strengthening can re-tighten widened entries and cause non-termination!
// The right-hand operand next may safely be strongly closed prior to widening.
func (o *OctagonState) Widen(next *OctagonState, thresholds ...int64) (*OctagonState, error) {
	if o == nil || next == nil || !o.sameVars(next) {
		return nil, ErrOctagonVarNotFound
	}
	if o.IsBottom() {
		cp := next.Clone()
		cp.StrongClosure()
		return cp, nil
	}
	if next.IsBottom() {
		return o.Clone(), nil
	}
	rhs := next.Clone()
	if !rhs.StrongClosure() {
		return o.Clone(), nil
	}

	var sortedT []int64
	if len(thresholds) > 0 {
		sortedT = append([]int64(nil), thresholds...)
		sort.Slice(sortedT, func(a, b int) bool { return sortedT[a] < sortedT[b] })
	}

	out := o.Clone()
	for i := range out.Matrix {
		ib := i ^ 1
		for j := range out.Matrix[i] {
			if i == j {
				out.Matrix[i][j] = 0
				continue
			}
			if rhs.Matrix[i][j] <= o.Matrix[i][j] {
				out.Matrix[i][j] = o.Matrix[i][j]
				continue
			}
			// Entry grew: jump to smallest threshold >= rhs.Matrix[i][j] (scaled by 2 on unary entries j == i^1), or PosInf.
			widened := PosInf
			if rhs.Matrix[i][j] < PosInf && len(sortedT) > 0 {
				for _, t := range sortedT {
					candT := t
					if j == ib {
						candT = octDouble(t)
					}
					if candT >= rhs.Matrix[i][j] && candT < widened {
						widened = candT
						break
					}
				}
			}
			out.Matrix[i][j] = widened
		}
	}
	return out, nil
}

// Narrow computes octagon narrowing (o Delta next), refining +infinity entries of o with finite bounds
// from next followed by StrongClosure().
func (o *OctagonState) Narrow(next *OctagonState) (*OctagonState, error) {
	if o == nil || next == nil || !o.sameVars(next) {
		return nil, ErrOctagonVarNotFound
	}
	if o.IsBottom() || next.IsBottom() {
		return BottomOctagonState(o.Vars), nil
	}
	rhs := next.Clone()
	if !rhs.StrongClosure() {
		return BottomOctagonState(o.Vars), nil
	}
	out := o.Clone()
	for i := range out.Matrix {
		for j := range out.Matrix[i] {
			if out.Matrix[i][j] >= PosInf && rhs.Matrix[i][j] < PosInf {
				out.Matrix[i][j] = rhs.Matrix[i][j]
			}
		}
	}
	out.StrongClosure()
	return out, nil
}

func (o *OctagonState) rawMatrixEqual(other *OctagonState) bool {
	if o.IsBottom() && other.IsBottom() {
		return true
	}
	if o.IsBottom() != other.IsBottom() || !o.sameVars(other) {
		return false
	}
	for i := range o.Matrix {
		for j := range o.Matrix[i] {
			if o.Matrix[i][j] != other.Matrix[i][j] {
				return false
			}
		}
	}
	return true
}

// --- 4. Imperative Octagon Loop Fixpoint Analyzer & Conservation Verifier ---

// OctagonGuard represents a linear octagonal condition SignX*X + SignY*Y <= Bound.
type OctagonGuard struct {
	X     string `json:"x"`
	SignX int    `json:"sign_x"`
	Y     string `json:"y,omitempty"`
	SignY int    `json:"sign_y,omitempty"`
	Bound int64  `json:"bound"`
}

// Negate returns the exact integer negation of g: -(SignX*X + SignY*Y) <= -(Bound + 1).
func (g OctagonGuard) Negate() OctagonGuard {
	return OctagonGuard{
		X:     g.X,
		SignX: -g.SignX,
		Y:     g.Y,
		SignY: -g.SignY,
		Bound: octAdd(octNeg(g.Bound), -1),
	}
}

// OctagonStmtKind enumerates imperative octagon loop body transfer statements.
type OctagonStmtKind string

const (
	OctStmtAssignConst     OctagonStmtKind = "assign_const"      // Dst := Const
	OctStmtAssignAddConst  OctagonStmtKind = "assign_add_const"  // Dst := Dst + Const
	OctStmtAssignVarOffset OctagonStmtKind = "assign_var_offset" // Dst := SignSrc * Src + Const
	OctStmtGuard           OctagonStmtKind = "guard"             // assume(Guard)
)

// OctagonStmt specifies a single abstract statement inside an analyzed loop body.
type OctagonStmt struct {
	Kind    OctagonStmtKind `json:"kind"`
	Dst     string          `json:"dst,omitempty"`
	SignSrc int             `json:"sign_src,omitempty"`
	Src     string          `json:"src,omitempty"`
	Const   int64           `json:"const,omitempty"`
	Guard   OctagonGuard    `json:"guard,omitempty"`
}

// OctagonLoopSpec configures relational fixpoint invariant synthesis via Miné widening + narrowing.
type OctagonLoopSpec struct {
	Initial        *OctagonState  `json:"initial"`
	LoopGuards     []OctagonGuard `json:"loop_guards"`
	ExitGuards     []OctagonGuard `json:"exit_guards,omitempty"` // if empty & len(LoopGuards)==1, defaults to [LoopGuards[0].Negate()]
	Body           []OctagonStmt  `json:"body"`
	Thresholds     []int64        `json:"thresholds,omitempty"`
	MaxWidenIters  int            `json:"max_widen_iters,omitempty"`
	MaxNarrowIters int            `json:"max_narrow_iters,omitempty"`
}

// OctagonLoopReport summarizes the converged loop head, body, and exit octagon invariants.
type OctagonLoopReport struct {
	WideningIterations  int           `json:"widening_iterations"`
	NarrowingIterations int           `json:"narrowing_iterations"`
	Converged           bool          `json:"converged"`
	HeadState           *OctagonState `json:"head_state"`
	BodyState           *OctagonState `json:"body_state"`
	ExitState           *OctagonState `json:"exit_state"`
}

func applyOctagonGuards(st *OctagonState, guards []OctagonGuard) (*OctagonState, error) {
	out := st.Clone()
	if out.IsBottom() {
		return out, nil
	}
	for _, g := range guards {
		if err := out.AddConstraint(g.X, g.SignX, g.Y, g.SignY, g.Bound); err != nil {
			return nil, err
		}
	}
	out.StrongClosure()
	return out, nil
}

func applyOctagonBody(st *OctagonState, body []OctagonStmt) (*OctagonState, error) {
	cur := st.Clone()
	for _, stmt := range body {
		if cur.IsBottom() {
			return cur, nil
		}
		switch stmt.Kind {
		case OctStmtAssignConst:
			if err := cur.AssignConst(stmt.Dst, stmt.Const); err != nil {
				return nil, err
			}
		case OctStmtAssignAddConst:
			if err := cur.AssignAddConst(stmt.Dst, stmt.Const); err != nil {
				return nil, err
			}
		case OctStmtAssignVarOffset:
			if err := cur.AssignVarOffset(stmt.Dst, stmt.SignSrc, stmt.Src, stmt.Const); err != nil {
				return nil, err
			}
		case OctStmtGuard:
			if err := cur.AddConstraint(stmt.Guard.X, stmt.Guard.SignX, stmt.Guard.Y, stmt.Guard.SignY, stmt.Guard.Bound); err != nil {
				return nil, err
			}
			cur.StrongClosure()
		default:
			return nil, fmt.Errorf("absinterp/octagon: unknown statement kind %q", stmt.Kind)
		}
	}
	cur.StrongClosure()
	return cur, nil
}

// AnalyzeOctagonLoop computes a sound relational post-fixpoint invariant over Imperative loops:
//  1. Strongly closes Initial state X_0.
//  2. Iterates X_{k+1} = X_k nabla (X_0 sqcup F^\#(X_k sqcap G)) WITHOUT closing X_{k+1} inside the widening loop
//     (guaranteeing termination by Miné's Theorem 5!).
//  3. Strongly closes the widened post-fixpoint and refines via Narrowing X_{m+1} = X_m Delta (X_0 sqcup F^\#(X_m sqcap G)).
//  4. Computes strongly closed HeadState, BodyState, and ExitState.
func AnalyzeOctagonLoop(spec OctagonLoopSpec) (OctagonLoopReport, error) {
	if spec.Initial == nil {
		return OctagonLoopReport{}, ErrOctagonVarNotFound
	}
	maxWiden := spec.MaxWidenIters
	if maxWiden <= 0 {
		maxWiden = 64
	}
	maxNarrow := spec.MaxNarrowIters
	if maxNarrow <= 0 {
		maxNarrow = 16
	}

	initClosed := spec.Initial.Clone()
	if !initClosed.StrongClosure() {
		empty := BottomOctagonState(spec.Initial.Vars)
		return OctagonLoopReport{
			Converged: true,
			HeadState: empty,
			BodyState: empty.Clone(),
			ExitState: empty.Clone(),
		}, nil
	}

	head := initClosed.Clone()
	widenIters := 0
	converged := false

	for iter := 0; iter < maxWiden; iter++ {
		widenIters++
		// Note: applyOctagonGuards closes a copy of head with LoopGuards so body transfer runs on a closed octagon,
		// while head itself remains un-closed across Widen steps per Miné's widening theorem!
		inBody, err := applyOctagonGuards(head, spec.LoopGuards)
		if err != nil {
			return OctagonLoopReport{}, err
		}
		afterBody, err := applyOctagonBody(inBody, spec.Body)
		if err != nil {
			return OctagonLoopReport{}, err
		}
		cand, err := initClosed.Join(afterBody)
		if err != nil {
			return OctagonLoopReport{}, err
		}
		nextHead, err := head.Widen(cand, spec.Thresholds...)
		if err != nil {
			return OctagonLoopReport{}, err
		}
		if nextHead.rawMatrixEqual(head) {
			head = nextHead
			converged = true
			break
		}
		head = nextHead
	}

	// Post-widening strong closure + narrowing refinement
	head.StrongClosure()
	narrowIters := 0
	for iter := 0; iter < maxNarrow; iter++ {
		narrowIters++
		inBody, err := applyOctagonGuards(head, spec.LoopGuards)
		if err != nil {
			return OctagonLoopReport{}, err
		}
		afterBody, err := applyOctagonBody(inBody, spec.Body)
		if err != nil {
			return OctagonLoopReport{}, err
		}
		cand, err := initClosed.Join(afterBody)
		if err != nil {
			return OctagonLoopReport{}, err
		}
		nextHead, err := head.Narrow(cand)
		if err != nil {
			return OctagonLoopReport{}, err
		}
		if nextHead.Equal(head) {
			head = nextHead
			break
		}
		head = nextHead
	}

	bodyState, err := applyOctagonGuards(head, spec.LoopGuards)
	if err != nil {
		return OctagonLoopReport{}, err
	}

	exitGuards := spec.ExitGuards
	if len(exitGuards) == 0 && len(spec.LoopGuards) == 1 {
		exitGuards = []OctagonGuard{spec.LoopGuards[0].Negate()}
	}
	var exitState *OctagonState
	if len(exitGuards) > 0 {
		// Note: if there were multiple conjunctive loop guards and explicit ExitGuards were provided, apply them;
		// if multiple loop guards had no ExitGuards specified, take the join of negating each loop guard!
		exitState, err = applyOctagonGuards(head, exitGuards)
		if err != nil {
			return OctagonLoopReport{}, err
		}
	} else if len(spec.LoopGuards) > 1 {
		acc := BottomOctagonState(head.Vars)
		for _, lg := range spec.LoopGuards {
			branch, err := applyOctagonGuards(head, []OctagonGuard{lg.Negate()})
			if err != nil {
				return OctagonLoopReport{}, err
			}
			acc, err = acc.Join(branch)
			if err != nil {
				return OctagonLoopReport{}, err
			}
		}
		exitState = acc
	} else {
		exitState = head.Clone()
	}

	return OctagonLoopReport{
		WideningIterations:  widenIters,
		NarrowingIterations: narrowIters,
		Converged:           converged,
		HeadState:           head,
		BodyState:           bodyState,
		ExitState:           exitState,
	}, nil
}

// ConservationLoopReport contrasts Miné's Relational Octagon domain against non-relational Interval analysis
// on the dual-account transfer loop:
//
//	i = 0; a = totalSupply; b = 0
//	while i < steps { a = a - stepSize; b = b + stepSize; i = i + 1 }
type ConservationLoopReport struct {
	TotalSupply                   int64    `json:"total_supply"`
	Steps                         int64    `json:"steps"`
	StepSize                      int64    `json:"step_size"`
	WideningIterations            int      `json:"widening_iterations"`
	NarrowingIterations           int      `json:"narrowing_iterations"`
	OctagonExitA                  Interval `json:"octagon_exit_a"`
	OctagonExitB                  Interval `json:"octagon_exit_b"`
	OctagonExitSumAB              Interval `json:"octagon_exit_sum_ab"`
	OctagonConservationCertified  bool     `json:"octagon_conservation_certified"`
	OctagonAccountBoundsCertified bool     `json:"octagon_account_bounds_certified"`
	IntervalExitA                 Interval `json:"interval_exit_a"`
	IntervalExitB                 Interval `json:"interval_exit_b"`
	IntervalExitSumAB             Interval `json:"interval_exit_sum_ab"`
	IntervalConservationCertified bool     `json:"interval_conservation_certified"`
}

// VerifyConservationLoopOctagon analyzes the dual-account conservation transfer loop
// in both Miné's Octagon domain and the non-relational Interval domain, proving:
//  1. Octagon certifies exact supply conservation a + b == S_0 ([S_0, S_0]) AND non-negative boundedness 0 <= a <= S_0, 0 <= b <= S_0 at exit.
//  2. Non-relational Interval analysis loses the coupling between a and b, failing to certify a + b == S_0!
func VerifyConservationLoopOctagon(totalSupply, steps, stepSize int64) (ConservationLoopReport, error) {
	if totalSupply < 0 || steps < 0 || stepSize <= 0 || steps*stepSize > totalSupply {
		return ConservationLoopReport{}, fmt.Errorf("absinterp/octagon: require totalSupply>=0, steps>=0, stepSize>=1, and steps*stepSize<=totalSupply")
	}

	initOct := NewOctagonState([]string{"i", "a", "b"})
	_ = initOct.SetInterval("i", ConstInterval(0))
	_ = initOct.SetInterval("a", ConstInterval(totalSupply))
	_ = initOct.SetInterval("b", ConstInterval(0))
	initOct.StrongClosure()

	// Loop guard: i <= steps - 1 (and if stepSize > 1, balance check a >= stepSize, exiting at i >= steps).
	loopGuards := []OctagonGuard{
		{X: "i", SignX: +1, Bound: steps - 1},
	}
	var thresholds []int64
	if stepSize > 1 {
		loopGuards = append(loopGuards, OctagonGuard{X: "a", SignX: -1, Bound: -stepSize})
		thresholds = []int64{0, totalSupply}
	}
	exitGuards := []OctagonGuard{
		{X: "i", SignX: -1, Bound: -steps}, // i >= steps
	}

	octRep, err := AnalyzeOctagonLoop(OctagonLoopSpec{
		Initial:    initOct,
		LoopGuards: loopGuards,
		ExitGuards: exitGuards,
		Thresholds: thresholds,
		Body: []OctagonStmt{
			{Kind: OctStmtAssignAddConst, Dst: "a", Const: -stepSize},
			{Kind: OctStmtAssignAddConst, Dst: "b", Const: +stepSize},
			{Kind: OctStmtAssignAddConst, Dst: "i", Const: 1},
		},
	})
	if err != nil {
		return ConservationLoopReport{}, err
	}

	octA := octRep.ExitState.ExtractInterval("a")
	octB := octRep.ExitState.ExtractInterval("b")
	octSum := octRep.ExitState.ExtractSumInterval("a", "b")

	// Contrast against standard non-relational Interval Kleene iteration on (i, a, b) with the exact same guards/thresholds:
	ivI := ConstInterval(0)
	ivA := ConstInterval(totalSupply)
	ivB := ConstInterval(0)
	guardI := NewInterval(NegInf, steps-1)
	exitI := NewInterval(steps, PosInf)
	for iter := 0; iter < 32; iter++ {
		bodyI := ivI.Meet(guardI)
		bodyA := ivA
		if stepSize > 1 {
			bodyA = bodyA.Meet(NewInterval(stepSize, PosInf))
		}
		var nextI, nextA, nextB Interval
		if bodyI.IsBottom() || bodyA.IsBottom() {
			nextI, nextA, nextB = ConstInterval(0), ConstInterval(totalSupply), ConstInterval(0)
		} else {
			nextI = ConstInterval(0).Join(bodyI.Add(ConstInterval(1)))
			nextA = ConstInterval(totalSupply).Join(bodyA.Sub(ConstInterval(stepSize)))
			nextB = ConstInterval(0).Join(ivB.Add(ConstInterval(stepSize)))
		}
		wI := ivI.Widen(nextI, thresholds...)
		wA := ivA.Widen(nextA, thresholds...)
		wB := ivB.Widen(nextB, thresholds...)
		if wI.Equal(ivI) && wA.Equal(ivA) && wB.Equal(ivB) {
			break
		}
		ivI, ivA, ivB = wI, wA, wB
	}
	for iter := 0; iter < 16; iter++ {
		bodyI := ivI.Meet(guardI)
		bodyA := ivA
		if stepSize > 1 {
			bodyA = bodyA.Meet(NewInterval(stepSize, PosInf))
		}
		var nextI, nextA, nextB Interval
		if bodyI.IsBottom() || bodyA.IsBottom() {
			nextI, nextA, nextB = ConstInterval(0), ConstInterval(totalSupply), ConstInterval(0)
		} else {
			nextI = ConstInterval(0).Join(bodyI.Add(ConstInterval(1)))
			nextA = ConstInterval(totalSupply).Join(bodyA.Sub(ConstInterval(stepSize)))
			nextB = ConstInterval(0).Join(ivB.Add(ConstInterval(stepSize)))
		}
		nI := ivI.Narrow(nextI)
		nA := ivA.Narrow(nextA)
		nB := ivB.Narrow(nextB)
		if nI.Equal(ivI) && nA.Equal(ivA) && nB.Equal(ivB) {
			break
		}
		ivI, ivA, ivB = nI, nA, nB
	}
	_ = ivI.Meet(exitI)
	ivSum := ivA.Add(ivB)

	wantSum := ConstInterval(totalSupply)
	validBounds := NewInterval(0, totalSupply)
	return ConservationLoopReport{
		TotalSupply:                   totalSupply,
		Steps:                         steps,
		StepSize:                      stepSize,
		WideningIterations:            octRep.WideningIterations,
		NarrowingIterations:           octRep.NarrowingIterations,
		OctagonExitA:                  octA,
		OctagonExitB:                  octB,
		OctagonExitSumAB:              octSum,
		OctagonConservationCertified:  octSum.Equal(wantSum),
		OctagonAccountBoundsCertified: !octA.IsBottom() && octA.SubsetEq(validBounds) && !octB.IsBottom() && octB.SubsetEq(validBounds),
		IntervalExitA:                 ivA,
		IntervalExitB:                 ivB,
		IntervalExitSumAB:             ivSum,
		IntervalConservationCertified: ivSum.Equal(wantSum),
	}, nil
}
