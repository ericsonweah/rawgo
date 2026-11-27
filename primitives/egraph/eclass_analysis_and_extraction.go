package egraph

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// Version identifies the semantic version of github.com/ericsonweah/rawgo/primitives/egraph.
const Version = "v0.3.0"

var (
	// ErrInvalidRootEClass indicates that an extraction root is missing or unpopulated in the E-Graph.
	ErrInvalidRootEClass = errors.New("egraph: invalid or empty root e-class")
	// ErrEmptyMultiPattern indicates a multi-pattern query with zero pattern clauses.
	ErrEmptyMultiPattern = errors.New("egraph: multi-pattern requires at least one clause")
)

// EClassAnalysis defines Egg-style semilattice E-class analysis hooks maintained across
// Add, Merge, and Rebuild congruence closure.
//
// Domain values D form a join-semilattice ordered by information precision:
//   - Make synthesizes abstract domain data for an E-node from its children's domain values.
//   - Join computes a semilattice join (least upper bound of information) and reports whether
//     the joined value strictly refined/changed relative to its first argument `a`.
//   - Modify optionally enriches or prunes an E-class (e.g., constant materialization) when its
//     abstract value updates.
type EClassAnalysis[D any] interface {
	Make(op string, children []D) D
	Join(a, b D) (D, bool)
	Modify(g *AnalyzedEGraph[D], id EClassID, data D)
}

// AnalyzedEGraph couples a congruence-closed EGraph with an Egg-style semilattice EClassAnalysis[D].
type AnalyzedEGraph[D any] struct {
	inner            *EGraph
	analysis         EClassAnalysis[D]
	data             map[EClassID]D
	analysisWorklist []EClassID
	modifying        map[EClassID]bool
}

// NewAnalyzedEGraph constructs an empty AnalyzedEGraph driven by analysis.
func NewAnalyzedEGraph[D any](analysis EClassAnalysis[D]) *AnalyzedEGraph[D] {
	return &AnalyzedEGraph[D]{
		inner:     NewEGraph(),
		analysis:  analysis,
		data:      make(map[EClassID]D),
		modifying: make(map[EClassID]bool),
	}
}

// EGraph returns the underlying congruence-closed EGraph.
func (g *AnalyzedEGraph[D]) EGraph() *EGraph {
	return g.inner
}

// Find returns the canonical representative EClassID.
func (g *AnalyzedEGraph[D]) Find(id EClassID) EClassID {
	return g.inner.Find(id)
}

// NumClasses returns the number of canonical equivalence classes.
func (g *AnalyzedEGraph[D]) NumClasses() int {
	return g.inner.NumClasses()
}

// NumNodes returns the total number of E-nodes across all canonical equivalence classes.
func (g *AnalyzedEGraph[D]) NumNodes() int {
	return g.inner.NumNodes()
}

// Data returns the current semilattice analysis value associated with canonical class Find(id).
func (g *AnalyzedEGraph[D]) Data(id EClassID) D {
	return g.data[g.inner.Find(id)]
}

// LookupData returns the current semilattice analysis value and whether the class exists.
func (g *AnalyzedEGraph[D]) LookupData(id EClassID) (D, bool) {
	cid := g.inner.Find(id)
	d, ok := g.data[cid]
	return d, ok
}

// SetData refines the abstract data of id by joining next into its semilattice state.
func (g *AnalyzedEGraph[D]) SetData(id EClassID, next D) bool {
	cid := g.inner.Find(id)
	cur, ok := g.data[cid]
	if !ok {
		g.data[cid] = next
		g.analysisWorklist = append(g.analysisWorklist, cid)
		g.runModify(cid)
		return true
	}
	joined, changed := g.analysis.Join(cur, next)
	if changed {
		g.data[cid] = joined
		g.analysisWorklist = append(g.analysisWorklist, cid)
		g.runModify(cid)
		return true
	}
	return false
}

func (g *AnalyzedEGraph[D]) evalENode(n ENode) D {
	if len(n.Children) == 0 {
		return g.analysis.Make(n.Op, nil)
	}
	children := make([]D, len(n.Children))
	for i, c := range n.Children {
		children[i] = g.data[g.inner.Find(c)]
	}
	return g.analysis.Make(n.Op, children)
}

func (g *AnalyzedEGraph[D]) runModify(id EClassID) {
	cid := g.inner.Find(id)
	if g.modifying[cid] {
		return
	}
	d, ok := g.data[cid]
	if !ok {
		return
	}
	g.modifying[cid] = true
	g.analysis.Modify(g, cid, d)
	delete(g.modifying, cid)
}

// Add inserts an ENode, computes its initial semilattice analysis value via Make,
// triggers Modify hooks, and returns its canonical EClassID.
func (g *AnalyzedEGraph[D]) Add(n ENode) EClassID {
	canon := g.inner.canonicalize(n)
	if existing, ok := g.inner.hashcons[canon.key()]; ok {
		return g.inner.Find(existing)
	}
	id := g.inner.Add(canon)
	cid := g.inner.Find(id)
	nodeData := g.evalENode(canon)
	if cur, exists := g.data[cid]; exists {
		if joined, changed := g.analysis.Join(cur, nodeData); changed {
			g.data[cid] = joined
			g.analysisWorklist = append(g.analysisWorklist, cid)
		}
	} else {
		g.data[cid] = nodeData
	}
	g.runModify(cid)
	return g.inner.Find(cid)
}

// AddExpr recursively inserts an S-expression AST into the AnalyzedEGraph.
func (g *AnalyzedEGraph[D]) AddExpr(e *Expr) EClassID {
	children := make([]EClassID, len(e.Children))
	for i, c := range e.Children {
		children[i] = g.AddExpr(c)
	}
	return g.Add(ENode{Op: e.Op, Children: children})
}

// Merge unifies two equivalence classes and joins their semilattice analysis data.
func (g *AnalyzedEGraph[D]) Merge(id1, id2 EClassID) (EClassID, bool) {
	r1 := g.inner.Find(id1)
	r2 := g.inner.Find(id2)
	if r1 == r2 {
		return r1, false
	}
	d1, ok1 := g.data[r1]
	d2, ok2 := g.data[r2]

	mergedID, _ := g.inner.Union(r1, r2)
	canon := g.inner.Find(mergedID)
	other := r2
	if canon == r2 {
		other = r1
	}
	delete(g.data, other)

	switch {
	case ok1 && ok2:
		joined, changedFrom1 := g.analysis.Join(d1, d2)
		_, changedFrom2 := g.analysis.Join(d2, joined)
		g.data[canon] = joined
		if changedFrom1 || changedFrom2 {
			g.analysisWorklist = append(g.analysisWorklist, canon)
		}
	case ok1:
		g.data[canon] = d1
	case ok2:
		g.data[canon] = d2
	}
	g.runModify(canon)
	return g.inner.Find(canon), true
}

// Union is an alias for Merge preserving parity with EGraph.Union.
func (g *AnalyzedEGraph[D]) Union(id1, id2 EClassID) (EClassID, bool) {
	return g.Merge(id1, id2)
}

// PruneToLeaf replaces compound E-nodes in canonical class id with the single canonical leaf E-node
// leafOp while keeping existing hashcons keys mapped to id so pruned compound terms are not re-expanded.
func (g *AnalyzedEGraph[D]) PruneToLeaf(id EClassID, leafOp string) {
	cid := g.inner.Find(id)
	cls := g.inner.classes[cid]
	if cls == nil {
		return
	}
	leaf := ENode{Op: leafOp}
	g.inner.hashcons[leaf.key()] = cid
	cls.Nodes = []ENode{leaf}
}

// Rebuild restores congruence closure AND propagates semilattice E-class analyses + Modify hooks
// upward across parent E-classes to simultaneous fixpoint.
func (g *AnalyzedEGraph[D]) Rebuild() {
	for {
		g.inner.Rebuild()

		// Reconcile any classes merged internally by upward congruence closure during inner.Rebuild().
		var stale []EClassID
		for id := range g.data {
			if g.inner.Find(id) != id {
				stale = append(stale, id)
			}
		}
		sort.Slice(stale, func(i, j int) bool { return stale[i] < stale[j] })
		for _, oldID := range stale {
			dOld := g.data[oldID]
			delete(g.data, oldID)
			canon := g.inner.Find(oldID)
			if cur, ok := g.data[canon]; ok {
				joined, ch1 := g.analysis.Join(cur, dOld)
				_, ch2 := g.analysis.Join(dOld, joined)
				g.data[canon] = joined
				if ch1 || ch2 {
					g.analysisWorklist = append(g.analysisWorklist, canon)
				}
			} else {
				g.data[canon] = dOld
				g.analysisWorklist = append(g.analysisWorklist, canon)
			}
		}

		// Also ensure every canonical class incorporates latest child lattice values across its nodes.
		classIDs := make([]EClassID, 0, len(g.inner.classes))
		for id := range g.inner.classes {
			classIDs = append(classIDs, id)
		}
		sort.Slice(classIDs, func(i, j int) bool { return classIDs[i] < classIDs[j] })
		for _, id := range classIDs {
			cid := g.inner.Find(id)
			cls := g.inner.classes[cid]
			if cls == nil {
				continue
			}
			for _, n := range cls.Nodes {
				nd := g.evalENode(n)
				if cur, ok := g.data[cid]; ok {
					if joined, ch := g.analysis.Join(cur, nd); ch {
						g.data[cid] = joined
						g.analysisWorklist = append(g.analysisWorklist, cid)
					}
				} else {
					g.data[cid] = nd
					g.analysisWorklist = append(g.analysisWorklist, cid)
				}
			}
		}

		// Propagate analysis updates upward through parent references until analysisWorklist is empty.
		for len(g.analysisWorklist) > 0 {
			todo := make([]EClassID, len(g.analysisWorklist))
			copy(todo, g.analysisWorklist)
			g.analysisWorklist = g.analysisWorklist[:0]

			seen := make(map[EClassID]bool, len(todo))
			for _, rawID := range todo {
				cid := g.inner.Find(rawID)
				if seen[cid] {
					continue
				}
				seen[cid] = true
				g.runModify(cid)

				cid = g.inner.Find(cid)
				cls := g.inner.classes[cid]
				if cls == nil {
					continue
				}
				parentsSnap := make([]parentRef, len(cls.parents))
				copy(parentsSnap, cls.parents)
				for _, pref := range parentsSnap {
					pCanon := g.inner.Find(pref.eclass)
					nd := g.evalENode(g.inner.canonicalize(pref.node))
					if cur, ok := g.data[pCanon]; ok {
						if joined, ch := g.analysis.Join(cur, nd); ch {
							g.data[pCanon] = joined
							g.analysisWorklist = append(g.analysisWorklist, pCanon)
						}
					} else {
						g.data[pCanon] = nd
						g.analysisWorklist = append(g.analysisWorklist, pCanon)
					}
				}
			}
		}

		if len(g.inner.worklist) == 0 && len(g.analysisWorklist) == 0 {
			break
		}
	}
}

// EMatch delegates single-pattern E-matching to the underlying E-Graph.
func (g *AnalyzedEGraph[D]) EMatch(pat *Pattern) []Match {
	return g.inner.EMatch(pat)
}

// Rational represents a normalized exact rational number Num / Den with Den > 0 and gcd(|Num|, Den) == 1.
type Rational struct {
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

// NewRational constructs a normalized exact Rational (returning false if den == 0 or int64 min overflow).
func NewRational(num, den int64) (Rational, bool) {
	if den == 0 || num == math.MinInt64 || den == math.MinInt64 {
		return Rational{}, false
	}
	if den < 0 {
		num = -num
		den = -den
	}
	if num == 0 {
		return Rational{Num: 0, Den: 1}, true
	}
	g := gcdInt64(num, den)
	return Rational{Num: num / g, Den: den / g}, true
}

func rationalFromBig(r *big.Rat) (Rational, bool) {
	if r == nil || !r.Num().IsInt64() || !r.Denom().IsInt64() {
		return Rational{}, false
	}
	return NewRational(r.Num().Int64(), r.Denom().Int64())
}

func (r Rational) toBig() *big.Rat {
	den := r.Den
	if den <= 0 {
		den = 1
	}
	return big.NewRat(r.Num, den)
}

// IsZero reports whether r == 0.
func (r Rational) IsZero() bool { return r.Num == 0 }

// IsInt64 returns (n, true) when r is an exact integer (Den == 1).
func (r Rational) IsInt64() (int64, bool) {
	if r.Den == 1 {
		return r.Num, true
	}
	return 0, false
}

// Float64 converts r to its IEEE-754 float64 approximation.
func (r Rational) Float64() float64 {
	if r.Den <= 0 {
		return 0
	}
	return float64(r.Num) / float64(r.Den)
}

// Equal reports exact rational equality.
func (r Rational) Equal(other Rational) bool {
	d1, d2 := r.Den, other.Den
	if d1 == 0 {
		d1 = 1
	}
	if d2 == 0 {
		d2 = 1
	}
	return r.Num == other.Num && d1 == d2
}

func (r Rational) String() string {
	if r.Den <= 1 {
		return strconv.FormatInt(r.Num, 10)
	}
	return fmt.Sprintf("%d/%d", r.Num, r.Den)
}

func ratAdd(a, b Rational) (Rational, bool) {
	return rationalFromBig(new(big.Rat).Add(a.toBig(), b.toBig()))
}

func ratSub(a, b Rational) (Rational, bool) {
	return rationalFromBig(new(big.Rat).Sub(a.toBig(), b.toBig()))
}

func ratMul(a, b Rational) (Rational, bool) {
	return rationalFromBig(new(big.Rat).Mul(a.toBig(), b.toBig()))
}

func ratDiv(a, b Rational) (Rational, bool) {
	if b.IsZero() {
		return Rational{}, false
	}
	return rationalFromBig(new(big.Rat).Quo(a.toBig(), b.toBig()))
}

// ConstIntervalData represents the semilattice element for ConstantAndIntervalAnalysis:
// exact rational/int64 constant knowledge + closed real interval [Lo, Hi] + non-zero proof state.
type ConstIntervalData struct {
	Initialized  bool     `json:"initialized"`
	HasConst     bool     `json:"has_const"`
	Const        Rational `json:"const"`
	IsExactInt   bool     `json:"is_exact_int"`
	IntConst     int64    `json:"int_const"`
	Lo           float64  `json:"lo"`
	Hi           float64  `json:"hi"`
	NonZeroKnown bool     `json:"non_zero_known"`
	Bottom       bool     `json:"bottom"`
}

func unboundedIntervalData() ConstIntervalData {
	return ConstIntervalData{
		Initialized: true,
		Lo:          math.Inf(-1),
		Hi:          math.Inf(1),
	}
}

func exactRationalData(r Rational) ConstIntervalData {
	v := r.Float64()
	iv, isInt := r.IsInt64()
	return ConstIntervalData{
		Initialized:  true,
		HasConst:     true,
		Const:        r,
		IsExactInt:   isInt,
		IntConst:     iv,
		Lo:           v,
		Hi:           v,
		NonZeroKnown: !r.IsZero(),
	}
}

func exactIntData(n int64) ConstIntervalData {
	r, ok := NewRational(n, 1)
	if !ok {
		return ConstIntervalData{
			Initialized:  true,
			Lo:           float64(n),
			Hi:           float64(n),
			NonZeroKnown: n != 0,
		}
	}
	return exactRationalData(r)
}

func boundedIntervalData(lo, hi float64, nonZero bool) ConstIntervalData {
	if lo > hi {
		return ConstIntervalData{Initialized: true, Bottom: true}
	}
	if !math.IsInf(lo, 0) && lo == hi && math.Trunc(lo) == lo && lo >= -1e15 && lo <= 1e15 {
		return exactIntData(int64(lo))
	}
	nz := nonZero || lo > 0 || hi < 0
	return ConstIntervalData{
		Initialized:  true,
		Lo:           lo,
		Hi:           hi,
		NonZeroKnown: nz,
	}
}

func normalizeConstInterval(d ConstIntervalData) ConstIntervalData {
	if !d.Initialized {
		return unboundedIntervalData()
	}
	return d
}

// DefinitelyNonZero reports whether every concrete value inhabiting this E-class is proven != 0
// via exact rational/int64 constant folding, strictly positive/negative closed interval bounds, or
// explicit non-zero assumptions.
func (d ConstIntervalData) DefinitelyNonZero() bool {
	if !d.Initialized || d.Bottom {
		return false
	}
	if d.HasConst {
		return !d.Const.IsZero()
	}
	if d.Lo > 0 || d.Hi < 0 {
		return true
	}
	return d.NonZeroKnown
}

func (d ConstIntervalData) equal(o ConstIntervalData) bool {
	if d.Initialized != o.Initialized ||
		d.Bottom != o.Bottom ||
		d.HasConst != o.HasConst ||
		d.IsExactInt != o.IsExactInt ||
		d.IntConst != o.IntConst ||
		d.NonZeroKnown != o.NonZeroKnown {
		return false
	}
	if d.HasConst && !d.Const.Equal(o.Const) {
		return false
	}
	return d.Lo == o.Lo && d.Hi == o.Hi
}

// ConstantAndIntervalAnalysis implements EClassAnalysis[ConstIntervalData] with exact rational/int64
// constant propagation, closed [Lo, Hi] interval arithmetic, DefinitelyNonZero() deduction, and
// on-the-fly constant E-class pruning.
type ConstantAndIntervalAnalysis struct {
	VarIntervals         map[string][2]float64
	NonZeroVars          map[string]bool
	PruneConstantClasses bool
	MaterializeRationals bool
}

// NewConstantAndIntervalAnalysis creates a ConstantAndIntervalAnalysis with on-the-fly constant
// E-class pruning enabled by default.
func NewConstantAndIntervalAnalysis() *ConstantAndIntervalAnalysis {
	return &ConstantAndIntervalAnalysis{
		VarIntervals:         make(map[string][2]float64),
		NonZeroVars:          make(map[string]bool),
		PruneConstantClasses: true,
		MaterializeRationals: false,
	}
}

// SetVarInterval declares a closed [lo, hi] domain bound for variable symbol name.
func (a *ConstantAndIntervalAnalysis) SetVarInterval(name string, lo, hi float64) {
	if a.VarIntervals == nil {
		a.VarIntervals = make(map[string][2]float64)
	}
	a.VarIntervals[name] = [2]float64{lo, hi}
	if lo > 0 || hi < 0 {
		a.SetVarNonZero(name)
	}
}

// SetVarNonZero declares variable symbol name to be strictly non-zero (name != 0).
func (a *ConstantAndIntervalAnalysis) SetVarNonZero(name string) {
	if a.NonZeroVars == nil {
		a.NonZeroVars = make(map[string]bool)
	}
	a.NonZeroVars[name] = true
}

func parseLeafLiteral(op string) (Rational, bool) {
	if n, err := strconv.ParseInt(op, 10, 64); err == nil {
		return NewRational(n, 1)
	}
	if idx := strings.IndexByte(op, '/'); idx > 0 && idx < len(op)-1 {
		num, err1 := strconv.ParseInt(op[:idx], 10, 64)
		den, err2 := strconv.ParseInt(op[idx+1:], 10, 64)
		if err1 == nil && err2 == nil && den != 0 {
			return NewRational(num, den)
		}
	}
	return Rational{}, false
}

func safeMulFloat(x, y float64) float64 {
	if x == 0 || y == 0 {
		return 0
	}
	return x * y
}

func intervalMul(lo1, hi1, lo2, hi2 float64) (float64, float64) {
	p1 := safeMulFloat(lo1, lo2)
	p2 := safeMulFloat(lo1, hi2)
	p3 := safeMulFloat(hi1, lo2)
	p4 := safeMulFloat(hi1, hi2)
	lo := math.Min(math.Min(p1, p2), math.Min(p3, p4))
	hi := math.Max(math.Max(p1, p2), math.Max(p3, p4))
	return lo, hi
}

// Make computes exact rational/int64 constants and closed [Lo, Hi] intervals for an E-node.
func (a *ConstantAndIntervalAnalysis) Make(op string, children []ConstIntervalData) ConstIntervalData {
	if len(children) == 0 {
		if r, ok := parseLeafLiteral(op); ok {
			return exactRationalData(r)
		}
		lo, hi := math.Inf(-1), math.Inf(1)
		if bnd, ok := a.VarIntervals[op]; ok {
			lo, hi = bnd[0], bnd[1]
		}
		return boundedIntervalData(lo, hi, a.NonZeroVars[op])
	}

	ch := make([]ConstIntervalData, len(children))
	for i, c := range children {
		ch[i] = normalizeConstInterval(c)
		if ch[i].Bottom {
			return ConstIntervalData{Initialized: true, Bottom: true}
		}
	}

	switch op {
	case "+", "add":
		if len(ch) == 2 {
			if ch[0].HasConst && ch[1].HasConst {
				if r, ok := ratAdd(ch[0].Const, ch[1].Const); ok {
					return exactRationalData(r)
				}
			}
			return boundedIntervalData(ch[0].Lo+ch[1].Lo, ch[0].Hi+ch[1].Hi, false)
		}
	case "-", "sub", "neg":
		if len(ch) == 1 {
			if ch[0].HasConst {
				if r, ok := ratSub(Rational{Num: 0, Den: 1}, ch[0].Const); ok {
					return exactRationalData(r)
				}
			}
			return boundedIntervalData(-ch[0].Hi, -ch[0].Lo, ch[0].DefinitelyNonZero())
		}
		if len(ch) == 2 {
			if ch[0].HasConst && ch[1].HasConst {
				if r, ok := ratSub(ch[0].Const, ch[1].Const); ok {
					return exactRationalData(r)
				}
			}
			return boundedIntervalData(ch[0].Lo-ch[1].Hi, ch[0].Hi-ch[1].Lo, false)
		}
	case "*", "mul":
		if len(ch) == 2 {
			// Annihilation: x * 0 == 0 and 0 * x == 0 even when the other factor is unbounded.
			if (ch[0].HasConst && ch[0].Const.IsZero()) || (ch[1].HasConst && ch[1].Const.IsZero()) {
				return exactIntData(0)
			}
			if ch[0].HasConst && ch[1].HasConst {
				if r, ok := ratMul(ch[0].Const, ch[1].Const); ok {
					return exactRationalData(r)
				}
			}
			lo, hi := intervalMul(ch[0].Lo, ch[0].Hi, ch[1].Lo, ch[1].Hi)
			return boundedIntervalData(lo, hi, ch[0].DefinitelyNonZero() && ch[1].DefinitelyNonZero())
		}
	case "/", "div":
		if len(ch) == 2 {
			if ch[1].HasConst && ch[1].Const.IsZero() {
				return unboundedIntervalData()
			}
			if ch[0].HasConst && ch[0].Const.IsZero() && ch[1].DefinitelyNonZero() {
				return exactIntData(0)
			}
			if ch[0].HasConst && ch[1].HasConst {
				if r, ok := ratDiv(ch[0].Const, ch[1].Const); ok {
					return exactRationalData(r)
				}
			}
			// Closed interval division is exact when 0 is strictly outside [Lo_1, Hi_1].
			if ch[1].Lo > 0 || ch[1].Hi < 0 {
				q1 := ch[0].Lo / ch[1].Lo
				q2 := ch[0].Lo / ch[1].Hi
				q3 := ch[0].Hi / ch[1].Lo
				q4 := ch[0].Hi / ch[1].Hi
				lo := math.Min(math.Min(q1, q2), math.Min(q3, q4))
				hi := math.Max(math.Max(q1, q2), math.Max(q3, q4))
				nz := ch[0].DefinitelyNonZero() && !math.IsInf(ch[1].Lo, 0) && !math.IsInf(ch[1].Hi, 0)
				return boundedIntervalData(lo, hi, nz)
			}
		}
	case "<<", "shl":
		if len(ch) == 2 && ch[1].IsExactInt && ch[1].IntConst >= 0 && ch[1].IntConst < 53 {
			shift := uint(ch[1].IntConst)
			scale := float64(int64(1) << shift)
			if ch[0].IsExactInt {
				// Guard against int64 overflow before folding exact constant
				limit := int64(math.MaxInt64) >> shift
				if ch[0].IntConst >= -limit && ch[0].IntConst <= limit {
					return exactIntData(ch[0].IntConst << shift)
				}
			}
			if ch[0].HasConst {
				if r, ok := ratMul(ch[0].Const, Rational{Num: int64(1) << shift, Den: 1}); ok {
					return exactRationalData(r)
				}
			}
			lo, hi := intervalMul(ch[0].Lo, ch[0].Hi, scale, scale)
			return boundedIntervalData(lo, hi, ch[0].DefinitelyNonZero())
		}
	case ">>", "shr":
		if len(ch) == 2 && ch[1].IsExactInt && ch[1].IntConst >= 0 && ch[1].IntConst < 53 {
			shift := uint(ch[1].IntConst)
			if ch[0].IsExactInt {
				return exactIntData(ch[0].IntConst >> shift)
			}
			scale := float64(int64(1) << shift)
			lo := math.Floor(ch[0].Lo / scale)
			hi := math.Floor(ch[0].Hi / scale)
			return boundedIntervalData(lo, hi, false)
		}
	case "abs":
		if len(ch) == 1 {
			if ch[0].HasConst {
				r := ch[0].Const
				if r.Num < 0 {
					r.Num = -r.Num
				}
				return exactRationalData(r)
			}
			if ch[0].Lo >= 0 {
				return boundedIntervalData(ch[0].Lo, ch[0].Hi, ch[0].DefinitelyNonZero())
			}
			if ch[0].Hi <= 0 {
				return boundedIntervalData(-ch[0].Hi, -ch[0].Lo, ch[0].DefinitelyNonZero())
			}
			return boundedIntervalData(0, math.Max(-ch[0].Lo, ch[0].Hi), ch[0].DefinitelyNonZero())
		}
	case "sqr":
		if len(ch) == 1 {
			if ch[0].HasConst {
				if r, ok := ratMul(ch[0].Const, ch[0].Const); ok {
					return exactRationalData(r)
				}
			}
			if ch[0].Lo >= 0 {
				return boundedIntervalData(safeMulFloat(ch[0].Lo, ch[0].Lo), safeMulFloat(ch[0].Hi, ch[0].Hi), ch[0].DefinitelyNonZero())
			}
			if ch[0].Hi <= 0 {
				return boundedIntervalData(safeMulFloat(ch[0].Hi, ch[0].Hi), safeMulFloat(ch[0].Lo, ch[0].Lo), ch[0].DefinitelyNonZero())
			}
			m := math.Max(-ch[0].Lo, ch[0].Hi)
			return boundedIntervalData(0, safeMulFloat(m, m), ch[0].DefinitelyNonZero())
		}
	}
	return unboundedIntervalData()
}

// Join computes the semilattice join (intersection of intervals & constant unification) of a and b,
// returning (joined, changedFromA).
func (a *ConstantAndIntervalAnalysis) Join(d1, d2 ConstIntervalData) (ConstIntervalData, bool) {
	if !d1.Initialized && !d2.Initialized {
		return d1, false
	}
	if !d1.Initialized {
		n2 := normalizeConstInterval(d2)
		return n2, true
	}
	if !d2.Initialized {
		return d1, false
	}
	if d1.Bottom {
		return d1, false
	}
	if d2.Bottom {
		return ConstIntervalData{Initialized: true, Bottom: true}, true
	}

	out := d1
	out.Lo = math.Max(d1.Lo, d2.Lo)
	out.Hi = math.Min(d1.Hi, d2.Hi)
	if out.Lo > out.Hi {
		bot := ConstIntervalData{Initialized: true, Bottom: true}
		return bot, !d1.equal(bot)
	}

	if d1.HasConst && d2.HasConst {
		if !d1.Const.Equal(d2.Const) {
			bot := ConstIntervalData{Initialized: true, Bottom: true}
			return bot, !d1.equal(bot)
		}
	} else if d2.HasConst {
		v := d2.Const.Float64()
		if v < out.Lo || v > out.Hi {
			bot := ConstIntervalData{Initialized: true, Bottom: true}
			return bot, !d1.equal(bot)
		}
		out.HasConst = true
		out.Const = d2.Const
		out.IsExactInt = d2.IsExactInt
		out.IntConst = d2.IntConst
		out.Lo = v
		out.Hi = v
	} else if d1.HasConst {
		v := d1.Const.Float64()
		if v < out.Lo || v > out.Hi {
			bot := ConstIntervalData{Initialized: true, Bottom: true}
			return bot, !d1.equal(bot)
		}
		out.Lo = v
		out.Hi = v
	} else if !math.IsInf(out.Lo, 0) && out.Lo == out.Hi && math.Trunc(out.Lo) == out.Lo && out.Lo >= -1e15 && out.Lo <= 1e15 {
		iv := int64(out.Lo)
		if r, ok := NewRational(iv, 1); ok {
			out.HasConst = true
			out.Const = r
			out.IsExactInt = true
			out.IntConst = iv
		}
	}

	out.NonZeroKnown = d1.NonZeroKnown || d2.NonZeroKnown || out.Lo > 0 || out.Hi < 0 || (out.HasConst && !out.Const.IsZero())
	if out.HasConst && out.Const.IsZero() && (d1.NonZeroKnown || d2.NonZeroKnown) {
		bot := ConstIntervalData{Initialized: true, Bottom: true}
		return bot, !d1.equal(bot)
	}
	return out, !d1.equal(out)
}

// Modify materializes exact integer (and optionally rational) constants into the E-class and
// prunes redundant compound E-nodes on the fly when PruneConstantClasses is enabled.
func (a *ConstantAndIntervalAnalysis) Modify(g *AnalyzedEGraph[ConstIntervalData], id EClassID, data ConstIntervalData) {
	if !data.Initialized || data.Bottom || !data.HasConst {
		return
	}
	var leafOp string
	if data.IsExactInt {
		leafOp = strconv.FormatInt(data.IntConst, 10)
	} else if a.MaterializeRationals {
		leafOp = data.Const.String()
	} else {
		return
	}

	constID := g.Add(ENode{Op: leafOp})
	mergedID, _ := g.Merge(id, constID)
	if a.PruneConstantClasses {
		g.PruneToLeaf(mergedID, leafOp)
	}
}

// PatternClause represents one pattern atom in a conjunctive MultiPattern query,
// optionally binding its matched root E-class to RootVar (e.g. "?root").
type PatternClause struct {
	RootVar string
	Pattern *Pattern
}

// MultiPattern represents a conjunctive multi-pattern E-matching query across multiple E-classes
// sharing metavariables (e.g. `{"?a = (* ?x ?y)", "?b = (* ?x ?z)"}`).
type MultiPattern struct {
	Clauses []PatternClause
}

// ParseMultiPattern parses one or more S-expression pattern clauses into a MultiPattern.
// Clauses may be written as `"?root = (op ?x ?y)"` or bare `"(op ?x ?y)"`.
func ParseMultiPattern(clauses ...string) (*MultiPattern, error) {
	if len(clauses) == 0 {
		return nil, ErrEmptyMultiPattern
	}
	out := make([]PatternClause, 0, len(clauses))
	for i, raw := range clauses {
		s := strings.TrimSpace(raw)
		rootVar := fmt.Sprintf("$clause_%d", i)
		patSrc := s
		if eqIdx := strings.IndexByte(s, '='); eqIdx > 0 {
			lhs := strings.TrimSpace(s[:eqIdx])
			rhs := strings.TrimSpace(s[eqIdx+1:])
			if strings.HasPrefix(lhs, "?") && !strings.ContainsAny(lhs, " ()\t\n\r") && rhs != "" {
				rootVar = lhs
				patSrc = rhs
			}
		}
		p, err := ParsePattern(patSrc)
		if err != nil {
			return nil, fmt.Errorf("clause %d: %w", i, err)
		}
		out = append(out, PatternClause{RootVar: rootVar, Pattern: p})
	}
	return &MultiPattern{Clauses: out}, nil
}

// EMatchMulti executes conjunctive multi-pattern E-matching across g, returning all consistent
// variable substitutions mapping shared metavariables (and clause RootVars) to canonical EClassIDs.
func (g *EGraph) EMatchMulti(mp *MultiPattern) []map[string]EClassID {
	if mp == nil || len(mp.Clauses) == 0 {
		return nil
	}
	classIDs := make([]EClassID, 0, len(g.classes))
	for id := range g.classes {
		classIDs = append(classIDs, g.Find(id))
	}
	sort.Slice(classIDs, func(i, j int) bool { return classIDs[i] < classIDs[j] })

	envs := []Substitution{make(Substitution)}
	for _, cl := range mp.Clauses {
		var nextEnvs []Substitution
		for _, env := range envs {
			if boundRoot, pinned := env[cl.RootVar]; pinned {
				for _, sub := range g.matchInClass(cl.Pattern, g.Find(boundRoot), env) {
					nextEnvs = append(nextEnvs, sub)
				}
				continue
			}
			for _, cid := range classIDs {
				seeded := env.clone()
				seeded[cl.RootVar] = cid
				for _, sub := range g.matchInClass(cl.Pattern, cid, seeded) {
					nextEnvs = append(nextEnvs, sub)
				}
			}
		}
		envs = nextEnvs
		if len(envs) == 0 {
			return nil
		}
	}

	out := make([]map[string]EClassID, len(envs))
	for i, sub := range envs {
		m := make(map[string]EClassID, len(sub))
		for k, v := range sub {
			m[k] = g.Find(v)
		}
		out[i] = m
	}
	return out
}

// EMatchMulti executes conjunctive multi-pattern E-matching over an AnalyzedEGraph.
func (g *AnalyzedEGraph[D]) EMatchMulti(mp *MultiPattern) []map[string]EClassID {
	return g.inner.EMatchMulti(mp)
}

// ConditionalRewriteRule represents a single-pattern or multi-pattern rewrite rule guarded by an
// Egg-style ApplierCondition inspecting E-class semilattice analysis data.
type ConditionalRewriteRule[D any] struct {
	Name             string
	LHS              *Pattern
	MultiLHS         *MultiPattern
	TargetVar        string // for MultiLHS: variable in subst whose EClass merges with instantiated RHS
	RHS              *Pattern
	ApplierCondition func(g *AnalyzedEGraph[D], subst map[string]EClassID) bool
}

// MakeConditionalRule parses LHS and RHS S-expressions and attaches cond (nil = unconditional).
func MakeConditionalRule[D any](
	name, lhs, rhs string,
	cond func(g *AnalyzedEGraph[D], subst map[string]EClassID) bool,
) (ConditionalRewriteRule[D], error) {
	lp, err := ParsePattern(lhs)
	if err != nil {
		return ConditionalRewriteRule[D]{}, err
	}
	rp, err := ParsePattern(rhs)
	if err != nil {
		return ConditionalRewriteRule[D]{}, err
	}
	return ConditionalRewriteRule[D]{
		Name:             name,
		LHS:              lp,
		RHS:              rp,
		ApplierCondition: cond,
	}, nil
}

// MakeMultiPatternRule constructs a multi-pattern conditional rule whose MultiLHS binds targetVar
// and merges targetVar with instantiated rhs whenever cond holds.
func MakeMultiPatternRule[D any](
	name string,
	lhsClauses []string,
	targetVar string,
	rhs string,
	cond func(g *AnalyzedEGraph[D], subst map[string]EClassID) bool,
) (ConditionalRewriteRule[D], error) {
	mp, err := ParseMultiPattern(lhsClauses...)
	if err != nil {
		return ConditionalRewriteRule[D]{}, err
	}
	rp, err := ParsePattern(rhs)
	if err != nil {
		return ConditionalRewriteRule[D]{}, err
	}
	if targetVar == "" {
		targetVar = mp.Clauses[0].RootVar
	}
	return ConditionalRewriteRule[D]{
		Name:             name,
		MultiLHS:         mp,
		TargetVar:        targetVar,
		RHS:              rp,
		ApplierCondition: cond,
	}, nil
}

func (g *AnalyzedEGraph[D]) instantiateAnalyzed(pat *Pattern, subst map[string]EClassID) (EClassID, bool) {
	if pat.IsVar {
		id, ok := subst[pat.Op]
		return g.Find(id), ok
	}
	children := make([]EClassID, len(pat.Children))
	for i, c := range pat.Children {
		cid, ok := g.instantiateAnalyzed(c, subst)
		if !ok {
			return 0, false
		}
		children[i] = cid
	}
	return g.Add(ENode{Op: pat.Op, Children: children}), true
}

// SaturateConditional runs equality saturation over g using single-pattern and multi-pattern
// ConditionalRewriteRules while maintaining semilattice E-class analyses across Add/Merge/Rebuild.
func (g *AnalyzedEGraph[D]) SaturateConditional(rules []ConditionalRewriteRule[D], maxIter, nodeLimit int) SaturationReport {
	if maxIter <= 0 {
		maxIter = 20
	}
	if nodeLimit <= 0 {
		nodeLimit = 4000
	}
	g.Rebuild()

	saturated := false
	iters := 0
	for it := 1; it <= maxIter; it++ {
		iters = it
		nodesBefore := g.NumNodes()
		classesBefore := g.NumClasses()

		type pendingApplication struct {
			target EClassID
			rhs    *Pattern
			subst  map[string]EClassID
		}
		var apps []pendingApplication

		for _, rule := range rules {
			if rule.MultiLHS != nil {
				for _, subst := range g.EMatchMulti(rule.MultiLHS) {
					if rule.ApplierCondition != nil && !rule.ApplierCondition(g, subst) {
						continue
					}
					targetID, ok := subst[rule.TargetVar]
					if !ok {
						continue
					}
					apps = append(apps, pendingApplication{
						target: targetID,
						rhs:    rule.RHS,
						subst:  subst,
					})
				}
				continue
			}
			if rule.LHS == nil {
				continue
			}
			for _, m := range g.inner.EMatch(rule.LHS) {
				subst := make(map[string]EClassID, len(m.Subst)+1)
				for k, v := range m.Subst {
					subst[k] = g.Find(v)
				}
				subst["$root"] = g.Find(m.EClass)
				if rule.ApplierCondition != nil && !rule.ApplierCondition(g, subst) {
					continue
				}
				apps = append(apps, pendingApplication{
					target: m.EClass,
					rhs:    rule.RHS,
					subst:  subst,
				})
			}
		}

		changed := false
		for _, app := range apps {
			if rhsID, ok := g.instantiateAnalyzed(app.rhs, app.subst); ok {
				if g.Find(app.target) != g.Find(rhsID) {
					if _, merged := g.Merge(app.target, rhsID); merged {
						changed = true
					}
				}
			}
		}
		g.Rebuild()

		if !changed && g.NumNodes() == nodesBefore && g.NumClasses() == classesBefore {
			saturated = true
			break
		}
		if g.NumNodes() >= nodeLimit {
			break
		}
	}

	return SaturationReport{
		Iterations: iters,
		Saturated:  saturated,
		Classes:    g.NumClasses(),
		Nodes:      g.NumNodes(),
	}
}

// StandardConditionalAlgebraicRules returns verified conditional algebraic and bit-shift rules
// guarded by ConstantAndIntervalAnalysis (e.g., x / x => 1 iff DefinitelyNonZero(x),
// (x * y) / y => x iff DefinitelyNonZero(y), (x << 1) / 2 => x, x * 0 => 0).
func StandardConditionalAlgebraicRules() []ConditionalRewriteRule[ConstIntervalData] {
	nonZeroVar := func(v string) func(g *AnalyzedEGraph[ConstIntervalData], subst map[string]EClassID) bool {
		return func(g *AnalyzedEGraph[ConstIntervalData], subst map[string]EClassID) bool {
			id, ok := subst[v]
			if !ok {
				return false
			}
			return g.Data(id).DefinitelyNonZero()
		}
	}

	type spec struct {
		name string
		lhs  string
		rhs  string
		cond func(g *AnalyzedEGraph[ConstIntervalData], subst map[string]EClassID) bool
	}
	specs := []spec{
		{name: "div-self-nonzero", lhs: "(/ ?x ?x)", rhs: "1", cond: nonZeroVar("?x")},
		{name: "div-mul-cancel-nonzero", lhs: "(/ (* ?x ?y) ?y)", rhs: "?x", cond: nonZeroVar("?y")},
		{name: "zero-div-nonzero", lhs: "(/ 0 ?x)", rhs: "0", cond: nonZeroVar("?x")},
		{name: "shl1-div2", lhs: "(/ (<< ?x 1) 2)", rhs: "?x", cond: nil},
		{name: "mul-two-shl", lhs: "(* ?x 2)", rhs: "(<< ?x 1)", cond: nil},
		{name: "shl1-mul2", lhs: "(<< ?x 1)", rhs: "(* ?x 2)", cond: nil},
		{name: "mul-zero-r", lhs: "(* ?x 0)", rhs: "0", cond: nil},
		{name: "mul-zero-l", lhs: "(* 0 ?x)", rhs: "0", cond: nil},
		{name: "mul-one-r", lhs: "(* ?x 1)", rhs: "?x", cond: nil},
		{name: "mul-one-l", lhs: "(* 1 ?x)", rhs: "?x", cond: nil},
		{name: "div-one", lhs: "(/ ?x 1)", rhs: "?x", cond: nil},
		{name: "add-zero-r", lhs: "(+ ?x 0)", rhs: "?x", cond: nil},
		{name: "add-zero-l", lhs: "(+ 0 ?x)", rhs: "?x", cond: nil},
		{name: "sub-zero", lhs: "(- ?x 0)", rhs: "?x", cond: nil},
		{name: "sub-self", lhs: "(- ?x ?x)", rhs: "0", cond: nil},
		{name: "mul-comm", lhs: "(* ?x ?y)", rhs: "(* ?y ?x)", cond: nil},
		{name: "add-comm", lhs: "(+ ?x ?y)", rhs: "(+ ?y ?x)", cond: nil},
		{name: "mul-assoc-r", lhs: "(* (* ?x ?y) ?z)", rhs: "(* ?x (* ?y ?z))", cond: nil},
		{name: "add-assoc-r", lhs: "(+ (+ ?x ?y) ?z)", rhs: "(+ ?x (+ ?y ?z))", cond: nil},
	}

	out := make([]ConditionalRewriteRule[ConstIntervalData], 0, len(specs))
	for _, s := range specs {
		r, err := MakeConditionalRule(s.name, s.lhs, s.rhs, s.cond)
		if err == nil {
			out = append(out, r)
		}
	}
	return out
}

// CostModel parameterizes operator latency weights for cycle-free AST and DAG-shared extraction.
type CostModel struct {
	OpWeights   map[string]float64
	DefaultOp   float64
	VarWeight   float64
	ConstWeight float64
	NodeCostFn  func(n ENode, childCosts []float64) float64
}

// DefaultCostModel returns instruction-weighted arithmetic/bitwise operator costs.
func DefaultCostModel() CostModel {
	return CostModel{
		OpWeights: map[string]float64{
			"/":   15.0,
			"div": 15.0,
			"*":   10.0,
			"mul": 10.0,
			"+":   3.0,
			"add": 3.0,
			"-":   3.0,
			"sub": 3.0,
			"&":   2.0,
			"|":   2.0,
			"^":   2.0,
			"<<":  2.0,
			"shl": 2.0,
			">>":  2.0,
			"shr": 2.0,
			"abs": 2.0,
			"sqr": 8.0,
		},
		DefaultOp:   4.0,
		VarWeight:   1.0,
		ConstWeight: 0.8,
	}
}

// LocalOpCost returns the non-negative intrinsic cost of executing E-node n once (excluding children).
func (cm CostModel) LocalOpCost(n ENode) float64 {
	if cm.OpWeights != nil {
		if w, ok := cm.OpWeights[n.Op]; ok && w >= 0 {
			return w
		}
	}
	if len(n.Children) == 0 {
		if _, ok := parseLeafLiteral(n.Op); ok {
			if cm.ConstWeight > 0 {
				return cm.ConstWeight
			}
			return 1.0
		}
		if cm.VarWeight > 0 {
			return cm.VarWeight
		}
		return 1.0
	}
	if cm.DefaultOp > 0 {
		return cm.DefaultOp
	}
	return DefaultAlgebraicCost(n.Op, nil)
}

// TreeNodeCost computes the tree cost of n given child optimal costs.
func (cm CostModel) TreeNodeCost(n ENode, childCosts []float64) float64 {
	if cm.NodeCostFn != nil {
		c := cm.NodeCostFn(n, childCosts)
		if c >= 0 {
			return c
		}
	}
	total := cm.LocalOpCost(n)
	for _, cc := range childCosts {
		total += cc
	}
	return total
}

// ExtractOptimalAST performs cycle-free dynamic programming over g under model, using lexicographic
// (cost, height, key) relaxation so zero-cost or self-referential E-class loops never form cycles.
func ExtractOptimalAST(g *EGraph, root EClassID, model CostModel) (*Expr, float64, error) {
	if g == nil {
		return nil, 0, ErrInvalidRootEClass
	}
	g.Rebuild()
	canonRoot := g.Find(root)
	if g.classes[canonRoot] == nil {
		return nil, 0, ErrInvalidRootEClass
	}

	type bestEntry struct {
		cost   float64
		height int
		node   ENode
		valid  bool
	}
	best := make(map[EClassID]bestEntry, len(g.classes))

	classIDs := make([]EClassID, 0, len(g.classes))
	for id := range g.classes {
		classIDs = append(classIDs, id)
	}
	sort.Slice(classIDs, func(i, j int) bool { return classIDs[i] < classIDs[j] })

	better := func(costA float64, heightA int, keyA string, b bestEntry) bool {
		if !b.valid {
			return true
		}
		const eps = 1e-12
		if costA+eps < b.cost {
			return true
		}
		if math.Abs(costA-b.cost) <= eps {
			if heightA != b.height {
				return heightA < b.height
			}
			return keyA < b.node.key()
		}
		return false
	}

	changed := true
	for changed {
		changed = false
		for _, id := range classIDs {
			cls := g.classes[id]
			if cls == nil {
				continue
			}
			for _, rawNode := range cls.Nodes {
				n := g.canonicalize(rawNode)
				childCosts := make([]float64, len(n.Children))
				maxChildHeight := -1
				ready := true
				selfLoop := false
				for i, ch := range n.Children {
					cCanon := g.Find(ch)
					if cCanon == id {
						selfLoop = true
						break
					}
					ce := best[cCanon]
					if !ce.valid {
						ready = false
						break
					}
					childCosts[i] = ce.cost
					if ce.height > maxChildHeight {
						maxChildHeight = ce.height
					}
				}
				if selfLoop || !ready {
					continue
				}
				candCost := model.TreeNodeCost(n, childCosts)
				candHeight := maxChildHeight + 1
				if better(candCost, candHeight, n.key(), best[id]) {
					best[id] = bestEntry{
						cost:   candCost,
						height: candHeight,
						node:   n,
						valid:  true,
					}
					changed = true
				}
			}
		}
	}

	rootBest := best[canonRoot]
	if !rootBest.valid {
		return nil, math.Inf(1), ErrInvalidRootEClass
	}

	var build func(id EClassID) *Expr
	build = func(id EClassID) *Expr {
		e := best[g.Find(id)]
		ch := make([]*Expr, len(e.node.Children))
		for i, cid := range e.node.Children {
			ch[i] = build(cid)
		}
		return &Expr{Op: e.node.Op, Children: ch}
	}
	return build(canonRoot), rootBest.cost, nil
}

// ExtractOptimalAST delegates cycle-free CostModel AST extraction to the underlying E-Graph.
func (g *AnalyzedEGraph[D]) ExtractOptimalAST(root EClassID, model CostModel) (*Expr, float64, error) {
	return ExtractOptimalAST(g.inner, root, model)
}

// DAGStep represents one topologically scheduled SSA instruction in a common-subexpression-shared DAG.
type DAGStep struct {
	Slot      int      `json:"slot"`
	VarName   string   `json:"var_name"`
	EClass    EClassID `json:"eclass"`
	Op        string   `json:"op"`
	ChildVars []int    `json:"child_vars,omitempty"`
	LocalCost float64  `json:"local_cost"`
	RefCount  int      `json:"ref_count"`
}

// DAGSchedule represents a common-subexpression-aware DAG extraction where shared E-classes are
// evaluated once and referenced across multiple parent operators or roots.
type DAGSchedule struct {
	Steps              []DAGStep `json:"steps"`
	RootSlots          []int     `json:"root_slots"`
	TotalDAGCost       float64   `json:"total_dag_cost"`
	EquivalentTreeCost float64   `json:"equivalent_tree_cost"`
	SharedClasses      int       `json:"shared_classes"`
}

// ToExpr unfolds rootIdx (default 0) of the DAGSchedule into an explicit S-expression tree.
func (s *DAGSchedule) ToExpr(rootIdx int) *Expr {
	if s == nil || len(s.RootSlots) == 0 || rootIdx < 0 || rootIdx >= len(s.RootSlots) {
		return nil
	}
	memo := make(map[int]*Expr, len(s.Steps))
	var build func(slot int) *Expr
	build = func(slot int) *Expr {
		if slot < 0 || slot >= len(s.Steps) {
			return nil
		}
		st := s.Steps[slot]
		ch := make([]*Expr, len(st.ChildVars))
		for i, cv := range st.ChildVars {
			ch[i] = build(cv)
		}
		e := &Expr{Op: st.Op, Children: ch}
		memo[slot] = e
		return e
	}
	return build(s.RootSlots[rootIdx])
}

// VerifyTopologicalAndAcyclic checks that every step only references strictly earlier slots
// and that TotalDAGCost equals the sum of unique step LocalCosts.
func (s *DAGSchedule) VerifyTopologicalAndAcyclic() bool {
	if s == nil {
		return false
	}
	seenClass := make(map[EClassID]bool, len(s.Steps))
	sum := 0.0
	for i, st := range s.Steps {
		if st.Slot != i || seenClass[st.EClass] {
			return false
		}
		seenClass[st.EClass] = true
		for _, cv := range st.ChildVars {
			if cv < 0 || cv >= i {
				return false
			}
		}
		sum += st.LocalCost
	}
	return math.Abs(sum-s.TotalDAGCost) <= 1e-9
}

// ExtractDAGSharedSchedule performs common-subexpression-aware DAG extraction over g for roots,
// counting shared E-class evaluations ONCE across the entire DAG schedule.
func ExtractDAGSharedSchedule(g *EGraph, roots []EClassID, model CostModel) (*DAGSchedule, error) {
	if g == nil || len(roots) == 0 {
		return nil, ErrInvalidRootEClass
	}
	g.Rebuild()

	canonRoots := make([]EClassID, len(roots))
	for i, r := range roots {
		cr := g.Find(r)
		if g.classes[cr] == nil {
			return nil, ErrInvalidRootEClass
		}
		canonRoots[i] = cr
	}

	classIDs := make([]EClassID, 0, len(g.classes))
	for id := range g.classes {
		classIDs = append(classIDs, id)
	}
	sort.Slice(classIDs, func(i, j int) bool { return classIDs[i] < classIDs[j] })

	// Phase 1: Bottom-up DAG-set fixpoint where each E-class tracks its chosen ENode,
	// transitive E-class dependency set (enforcing strict acyclicity), and exact sub-DAG union cost!
	choice := make(map[EClassID]ENode, len(g.classes))
	deps := make(map[EClassID]map[EClassID]float64, len(g.classes)) // class -> (depClass -> localCost)
	subDAGCost := make(map[EClassID]float64, len(g.classes))
	valid := make(map[EClassID]bool, len(g.classes))

	changed := true
	for changed {
		changed = false
		for _, id := range classIDs {
			cls := g.classes[id]
			if cls == nil {
				continue
			}
			for _, rawNode := range cls.Nodes {
				n := g.canonicalize(rawNode)
				ready := true
				createsCycle := false
				for _, ch := range n.Children {
					cID := g.Find(ch)
					if cID == id {
						createsCycle = true
						break
					}
					if !valid[cID] {
						ready = false
						break
					}
					if _, inSub := deps[cID][id]; inSub {
						createsCycle = true
						break
					}
				}
				if !ready || createsCycle {
					continue
				}

				// Compute exact deduplicated union of sub-DAG classes (shared E-classes counted once!).
				unionDeps := make(map[EClassID]float64, 4)
				localCost := model.LocalOpCost(n)
				unionDeps[id] = localCost
				total := localCost
				for _, ch := range n.Children {
					cID := g.Find(ch)
					for u, uCost := range deps[cID] {
						if _, seen := unionDeps[u]; !seen {
							unionDeps[u] = uCost
							total += uCost
						}
					}
				}

				const eps = 1e-12
				better := !valid[id] || total+eps < subDAGCost[id] ||
					(math.Abs(total-subDAGCost[id]) <= eps && n.key() < choice[id].key())
				if better {
					choice[id] = n
					deps[id] = unionDeps
					subDAGCost[id] = total
					valid[id] = true
					changed = true
				}
			}
		}
	}

	for _, cr := range canonRoots {
		if !valid[cr] {
			return nil, ErrInvalidRootEClass
		}
	}

	// Helper to evaluate global DAG cost from canonRoots and verify acyclicity for a candidate choice map.
	evalGlobalDAG := func(chMap map[EClassID]ENode) (float64, []EClassID, bool) {
		state := make(map[EClassID]uint8, len(chMap)) // 0=unvisited, 1=visiting, 2=done
		var postOrder []EClassID
		total := 0.0
		var dfs func(u EClassID) bool
		dfs = func(u EClassID) bool {
			cu := g.Find(u)
			switch state[cu] {
			case 1:
				return false // cycle!
			case 2:
				return true
			}
			n, ok := chMap[cu]
			if !ok {
				return false
			}
			state[cu] = 1
			for _, child := range n.Children {
				if !dfs(child) {
					return false
				}
			}
			state[cu] = 2
			postOrder = append(postOrder, cu)
			total += model.LocalOpCost(n)
			return true
		}
		for _, r := range canonRoots {
			if !dfs(r) {
				return math.Inf(1), nil, false
			}
		}
		return total, postOrder, true
	}

	bestTotal, bestOrder, ok := evalGlobalDAG(choice)
	if !ok {
		return nil, ErrInvalidRootEClass
	}

	// Phase 2: Coordinate-descent cross-branch sharing refinement across reachable classes.
	improved := true
	for pass := 0; pass < 8 && improved; pass++ {
		improved = false
		snap := make([]EClassID, len(bestOrder))
		copy(snap, bestOrder)
		for _, u := range snap {
			cls := g.classes[u]
			if cls == nil || len(cls.Nodes) <= 1 {
				continue
			}
			orig := choice[u]
			for _, rawAlt := range cls.Nodes {
				alt := g.canonicalize(rawAlt)
				if alt.key() == orig.key() {
					continue
				}
				choice[u] = alt
				candTotal, candOrder, candOK := evalGlobalDAG(choice)
				if candOK && candTotal+1e-12 < bestTotal {
					bestTotal = candTotal
					bestOrder = candOrder
					orig = alt
					improved = true
				} else {
					choice[u] = orig
				}
			}
		}
	}

	// Emit topological schedule (bestOrder is already post-order: children precede parents).
	slotOf := make(map[EClassID]int, len(bestOrder))
	steps := make([]DAGStep, len(bestOrder))
	for i, cid := range bestOrder {
		n := choice[cid]
		childSlots := make([]int, len(n.Children))
		for j, ch := range n.Children {
			cSlot := slotOf[g.Find(ch)]
			childSlots[j] = cSlot
			steps[cSlot].RefCount++
		}
		slotOf[cid] = i
		steps[i] = DAGStep{
			Slot:      i,
			VarName:   fmt.Sprintf("t%d", i),
			EClass:    cid,
			Op:        n.Op,
			ChildVars: childSlots,
			LocalCost: model.LocalOpCost(n),
		}
	}

	rootSlots := make([]int, len(canonRoots))
	for i, r := range canonRoots {
		rs := slotOf[r]
		rootSlots[i] = rs
		steps[rs].RefCount++
	}

	sharedCount := 0
	for _, st := range steps {
		if st.RefCount > 1 {
			sharedCount++
		}
	}

	// Compute equivalent unfolded tree cost of the same chosen DAG for direct comparison.
	treeCostMemo := make(map[int]float64, len(steps))
	for i, st := range steps {
		cc := make([]float64, len(st.ChildVars))
		for j, cv := range st.ChildVars {
			cc[j] = treeCostMemo[cv]
		}
		chIDs := make([]EClassID, len(st.ChildVars))
		for j, cv := range st.ChildVars {
			chIDs[j] = steps[cv].EClass
		}
		treeCostMemo[i] = model.TreeNodeCost(ENode{Op: st.Op, Children: chIDs}, cc)
	}
	equivTreeCost := 0.0
	for _, rs := range rootSlots {
		equivTreeCost += treeCostMemo[rs]
	}

	return &DAGSchedule{
		Steps:              steps,
		RootSlots:          rootSlots,
		TotalDAGCost:       bestTotal,
		EquivalentTreeCost: equivTreeCost,
		SharedClasses:      sharedCount,
	}, nil
}

// ExtractDAGSharedSchedule delegates common-subexpression-aware DAG extraction to the underlying E-Graph.
func (g *AnalyzedEGraph[D]) ExtractDAGSharedSchedule(roots []EClassID, model CostModel) (*DAGSchedule, error) {
	return ExtractDAGSharedSchedule(g.inner, roots, model)
}
