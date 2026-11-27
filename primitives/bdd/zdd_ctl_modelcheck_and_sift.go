package bdd

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"sync"
)

// ============================================================================
// 1. Minato Zero-Suppressed Binary Decision Diagrams (ZDD)
// ============================================================================

// ZDDNodeID uniquely identifies a canonical Zero-Suppressed BDD node inside a ZDDManager.
type ZDDNodeID int

const (
	// EmptyZDD (0) represents the empty family of sets: \emptyset (0 sets).
	EmptyZDD ZDDNodeID = 0
	// UnitZDD (1) represents the unit family containing only the empty set: \{\emptyset\} (1 set).
	UnitZDD ZDDNodeID = 1
)

// ZDDNode represents an internal or terminal node in a canonical Minato ZDD.
type ZDDNode struct {
	ID   ZDDNodeID `json:"id"`
	Var  int       `json:"var"`  // -1 for EmptyZDD and UnitZDD
	Low  ZDDNodeID `json:"low"`  // 0-edge: subsets NOT containing Var
	High ZDDNodeID `json:"high"` // 1-edge: remainders of subsets containing Var
}

type zddNodeKey struct {
	v    int
	low  ZDDNodeID
	high ZDDNodeID
}

type zddOpKind uint8

const (
	zddOpUnion zddOpKind = iota + 1
	zddOpIntersect
	zddOpDiff
	zddOpProduct
	zddOpNonSuperset
)

type zddBinOpKey struct {
	op zddOpKind
	p  ZDDNodeID
	q  ZDDNodeID
}

type zddVarOpKey struct {
	op uint8 // 1=Change, 2=Subset1, 3=Subset0
	p  ZDDNodeID
	v  int
}

// ZDDManager maintains hash-consed Zero-Suppressed BDD nodes and memoized set-family algebra caches.
type ZDDManager struct {
	mu          sync.RWMutex
	nodes       []ZDDNode
	unique      map[zddNodeKey]ZDDNodeID
	binMemo     map[zddBinOpKey]ZDDNodeID
	varMemo     map[zddVarOpKey]ZDDNodeID
	minSetMemo  map[ZDDNodeID]ZDDNodeID
	hitSetMemo  map[ZDDNodeID]ZDDNodeID
}

// NewZDDManager creates a canonical Minato ZDDManager initialized with EmptyZDD (0) and UnitZDD (1).
func NewZDDManager() *ZDDManager {
	return &ZDDManager{
		nodes: []ZDDNode{
			{ID: EmptyZDD, Var: -1, Low: EmptyZDD, High: EmptyZDD},
			{ID: UnitZDD, Var: -1, Low: UnitZDD, High: UnitZDD},
		},
		unique:     make(map[zddNodeKey]ZDDNodeID, 256),
		binMemo:    make(map[zddBinOpKey]ZDDNodeID, 512),
		varMemo:    make(map[zddVarOpKey]ZDDNodeID, 256),
		minSetMemo: make(map[ZDDNodeID]ZDDNodeID, 128),
		hitSetMemo: make(map[ZDDNodeID]ZDDNodeID, 128),
	}
}

// EmptyFamily returns the canonical terminal EmptyZDD (\emptyset).
func (z *ZDDManager) EmptyFamily() ZDDNodeID { return EmptyZDD }

// UnitFamily returns the canonical terminal UnitZDD (\{\emptyset\}).
func (z *ZDDManager) UnitFamily() ZDDNodeID { return UnitZDD }

// NodeCount returns the total number of canonical ZDD nodes allocated in the manager.
func (z *ZDDManager) NodeCount() int {
	z.mu.RLock()
	defer z.mu.RUnlock()
	return len(z.nodes)
}

// GetNode retrieves a ZDDNode by ID.
func (z *ZDDManager) GetNode(id ZDDNodeID) (ZDDNode, bool) {
	z.mu.RLock()
	defer z.mu.RUnlock()
	if id < 0 || int(id) >= len(z.nodes) {
		return ZDDNode{}, false
	}
	return z.nodes[id], true
}

// mkLocked enforces Minato's Zero-Suppressed reduction rule:
//   - Eliminate node whenever high == EmptyZDD (return low).
//   - Hash-cons (varIdx, low, high) in unique table.
func (z *ZDDManager) mkLocked(varIdx int, low, high ZDDNodeID) ZDDNodeID {
	if high == EmptyZDD {
		return low
	}
	key := zddNodeKey{v: varIdx, low: low, high: high}
	if id, ok := z.unique[key]; ok {
		return id
	}
	id := ZDDNodeID(len(z.nodes))
	z.nodes = append(z.nodes, ZDDNode{
		ID:   id,
		Var:  varIdx,
		Low:  low,
		High: high,
	})
	z.unique[key] = id
	return id
}

func (z *ZDDManager) containsEmptyLocked(p ZDDNodeID) bool {
	cur := p
	for cur > UnitZDD {
		cur = z.nodes[cur].Low
	}
	return cur == UnitZDD
}

// Change toggles element varIdx across every subset in family p: \{ S \oplus \{varIdx\} \mid S \in p \}.
func (z *ZDDManager) Change(p ZDDNodeID, varIdx int) ZDDNodeID {
	if varIdx < 0 {
		return EmptyZDD
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.changeLocked(p, varIdx)
}

func (z *ZDDManager) changeLocked(p ZDDNodeID, varIdx int) ZDDNodeID {
	if p == EmptyZDD {
		return EmptyZDD
	}
	if p == UnitZDD {
		return z.mkLocked(varIdx, EmptyZDD, UnitZDD)
	}
	n := z.nodes[p]
	if n.Var > varIdx {
		return z.mkLocked(varIdx, EmptyZDD, p)
	}
	if n.Var == varIdx {
		return z.mkLocked(varIdx, n.High, n.Low)
	}
	key := zddVarOpKey{op: 1, p: p, v: varIdx}
	if res, ok := z.varMemo[key]; ok {
		return res
	}
	res := z.mkLocked(n.Var, z.changeLocked(n.Low, varIdx), z.changeLocked(n.High, varIdx))
	z.varMemo[key] = res
	return res
}

// Subset1 returns the 1-cofactor \{ S \setminus \{varIdx\} \mid S \in p \land varIdx \in S \}.
func (z *ZDDManager) Subset1(p ZDDNodeID, varIdx int) ZDDNodeID {
	if varIdx < 0 {
		return EmptyZDD
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.subset1Locked(p, varIdx)
}

func (z *ZDDManager) subset1Locked(p ZDDNodeID, varIdx int) ZDDNodeID {
	if p <= UnitZDD {
		return EmptyZDD
	}
	n := z.nodes[p]
	if n.Var > varIdx {
		return EmptyZDD
	}
	if n.Var == varIdx {
		return n.High
	}
	key := zddVarOpKey{op: 2, p: p, v: varIdx}
	if res, ok := z.varMemo[key]; ok {
		return res
	}
	res := z.mkLocked(n.Var, z.subset1Locked(n.Low, varIdx), z.subset1Locked(n.High, varIdx))
	z.varMemo[key] = res
	return res
}

// Subset0 returns the 0-cofactor \{ S \mid S \in p \land varIdx \notin S \}.
func (z *ZDDManager) Subset0(p ZDDNodeID, varIdx int) ZDDNodeID {
	if varIdx < 0 {
		return p
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.subset0Locked(p, varIdx)
}

func (z *ZDDManager) subset0Locked(p ZDDNodeID, varIdx int) ZDDNodeID {
	if p <= UnitZDD {
		return p
	}
	n := z.nodes[p]
	if n.Var > varIdx {
		return p
	}
	if n.Var == varIdx {
		return n.Low
	}
	key := zddVarOpKey{op: 3, p: p, v: varIdx}
	if res, ok := z.varMemo[key]; ok {
		return res
	}
	res := z.mkLocked(n.Var, z.subset0Locked(n.Low, varIdx), z.subset0Locked(n.High, varIdx))
	z.varMemo[key] = res
	return res
}

// Union computes the set-family union p \cup q.
func (z *ZDDManager) Union(p, q ZDDNodeID) ZDDNodeID {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.unionLocked(p, q)
}

func (z *ZDDManager) unionLocked(p, q ZDDNodeID) ZDDNodeID {
	if p == EmptyZDD {
		return q
	}
	if q == EmptyZDD {
		return p
	}
	if p == q {
		return p
	}
	if p > q {
		p, q = q, p
	}
	key := zddBinOpKey{op: zddOpUnion, p: p, q: q}
	if res, ok := z.binMemo[key]; ok {
		return res
	}
	var res ZDDNodeID
	if p == UnitZDD {
		qn := z.nodes[q]
		res = z.mkLocked(qn.Var, z.unionLocked(UnitZDD, qn.Low), qn.High)
	} else {
		pn, qn := z.nodes[p], z.nodes[q]
		if pn.Var < qn.Var {
			res = z.mkLocked(pn.Var, z.unionLocked(pn.Low, q), pn.High)
		} else if pn.Var > qn.Var {
			res = z.mkLocked(qn.Var, z.unionLocked(p, qn.Low), qn.High)
		} else {
			res = z.mkLocked(pn.Var, z.unionLocked(pn.Low, qn.Low), z.unionLocked(pn.High, qn.High))
		}
	}
	z.binMemo[key] = res
	return res
}

// Intersect computes the set-family intersection p \cap q.
func (z *ZDDManager) Intersect(p, q ZDDNodeID) ZDDNodeID {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.intersectLocked(p, q)
}

func (z *ZDDManager) intersectLocked(p, q ZDDNodeID) ZDDNodeID {
	if p == EmptyZDD || q == EmptyZDD {
		return EmptyZDD
	}
	if p == q {
		return p
	}
	if p > q {
		p, q = q, p
	}
	if p == UnitZDD {
		if z.containsEmptyLocked(q) {
			return UnitZDD
		}
		return EmptyZDD
	}
	key := zddBinOpKey{op: zddOpIntersect, p: p, q: q}
	if res, ok := z.binMemo[key]; ok {
		return res
	}
	pn, qn := z.nodes[p], z.nodes[q]
	var res ZDDNodeID
	if pn.Var < qn.Var {
		res = z.intersectLocked(pn.Low, q)
	} else if pn.Var > qn.Var {
		res = z.intersectLocked(p, qn.Low)
	} else {
		res = z.mkLocked(pn.Var, z.intersectLocked(pn.Low, qn.Low), z.intersectLocked(pn.High, qn.High))
	}
	z.binMemo[key] = res
	return res
}

// Difference computes the set-family difference p \setminus q.
func (z *ZDDManager) Difference(p, q ZDDNodeID) ZDDNodeID {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.diffLocked(p, q)
}

func (z *ZDDManager) diffLocked(p, q ZDDNodeID) ZDDNodeID {
	if p == EmptyZDD || p == q {
		return EmptyZDD
	}
	if q == EmptyZDD {
		return p
	}
	if p == UnitZDD {
		if z.containsEmptyLocked(q) {
			return EmptyZDD
		}
		return UnitZDD
	}
	key := zddBinOpKey{op: zddOpDiff, p: p, q: q}
	if res, ok := z.binMemo[key]; ok {
		return res
	}
	var res ZDDNodeID
	if q == UnitZDD {
		pn := z.nodes[p]
		res = z.mkLocked(pn.Var, z.diffLocked(pn.Low, UnitZDD), pn.High)
	} else {
		pn, qn := z.nodes[p], z.nodes[q]
		if pn.Var < qn.Var {
			res = z.mkLocked(pn.Var, z.diffLocked(pn.Low, q), pn.High)
		} else if pn.Var > qn.Var {
			res = z.diffLocked(p, qn.Low)
		} else {
			res = z.mkLocked(pn.Var, z.diffLocked(pn.Low, qn.Low), z.diffLocked(pn.High, qn.High))
		}
	}
	z.binMemo[key] = res
	return res
}

// Product computes the unate cube / join product \{ A \cup B \mid A \in p,\, B \in q \}.
func (z *ZDDManager) Product(p, q ZDDNodeID) ZDDNodeID {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.productLocked(p, q)
}

func (z *ZDDManager) productLocked(p, q ZDDNodeID) ZDDNodeID {
	if p == EmptyZDD || q == EmptyZDD {
		return EmptyZDD
	}
	if p == UnitZDD {
		return q
	}
	if q == UnitZDD {
		return p
	}
	if p > q {
		p, q = q, p
	}
	key := zddBinOpKey{op: zddOpProduct, p: p, q: q}
	if res, ok := z.binMemo[key]; ok {
		return res
	}
	pn, qn := z.nodes[p], z.nodes[q]
	var res ZDDNodeID
	if pn.Var < qn.Var {
		res = z.mkLocked(pn.Var, z.productLocked(pn.Low, q), z.productLocked(pn.High, q))
	} else if pn.Var > qn.Var {
		res = z.mkLocked(qn.Var, z.productLocked(p, qn.Low), z.productLocked(p, qn.High))
	} else {
		lo := z.productLocked(pn.Low, qn.Low)
		// (P1 * Q1) U (P1 * Q0) U (P0 * Q1) == (P1 * (Q0 U Q1)) U (P0 * Q1)
		hi := z.unionLocked(
			z.productLocked(pn.High, z.unionLocked(qn.Low, qn.High)),
			z.productLocked(pn.Low, qn.High),
		)
		res = z.mkLocked(pn.Var, lo, hi)
	}
	z.binMemo[key] = res
	return res
}

// CountSets returns the exact uint64 cardinality |p| (number of subsets in family p) in O(|G|) time.
func (z *ZDDManager) CountSets(p ZDDNodeID) uint64 {
	z.mu.RLock()
	defer z.mu.RUnlock()
	memo := make(map[ZDDNodeID]uint64)
	var count func(id ZDDNodeID) uint64
	count = func(id ZDDNodeID) uint64 {
		if id == EmptyZDD {
			return 0
		}
		if id == UnitZDD {
			return 1
		}
		if c, ok := memo[id]; ok {
			return c
		}
		n := z.nodes[id]
		res := count(n.Low) + count(n.High)
		memo[id] = res
		return res
	}
	return count(p)
}

// CountSetsBig returns the exact arbitrary-precision *big.Int cardinality |p| for massive combinatorial families.
func (z *ZDDManager) CountSetsBig(p ZDDNodeID) *big.Int {
	z.mu.RLock()
	defer z.mu.RUnlock()
	memo := make(map[ZDDNodeID]*big.Int)
	var count func(id ZDDNodeID) *big.Int
	count = func(id ZDDNodeID) *big.Int {
		if id == EmptyZDD {
			return big.NewInt(0)
		}
		if id == UnitZDD {
			return big.NewInt(1)
		}
		if c, ok := memo[id]; ok {
			return c
		}
		n := z.nodes[id]
		res := new(big.Int).Add(count(n.Low), count(n.High))
		memo[id] = res
		return res
	}
	return new(big.Int).Set(count(p))
}

func (z *ZDDManager) nonSupersetLocked(f, g ZDDNodeID) ZDDNodeID {
	if f == EmptyZDD {
		return EmptyZDD
	}
	if g == EmptyZDD {
		return f
	}
	if z.containsEmptyLocked(g) {
		return EmptyZDD
	}
	if f == UnitZDD {
		return UnitZDD
	}
	key := zddBinOpKey{op: zddOpNonSuperset, p: f, q: g}
	if res, ok := z.binMemo[key]; ok {
		return res
	}
	fn, gn := z.nodes[f], z.nodes[g]
	var res ZDDNodeID
	if fn.Var < gn.Var {
		res = z.mkLocked(fn.Var, z.nonSupersetLocked(fn.Low, g), z.nonSupersetLocked(fn.High, g))
	} else if fn.Var > gn.Var {
		res = z.nonSupersetLocked(f, gn.Low)
	} else {
		lo := z.nonSupersetLocked(fn.Low, gn.Low)
		hi := z.nonSupersetLocked(z.nonSupersetLocked(fn.High, gn.Low), gn.High)
		res = z.mkLocked(fn.Var, lo, hi)
	}
	z.binMemo[key] = res
	return res
}

func (z *ZDDManager) minimalSetsLocked(f ZDDNodeID) ZDDNodeID {
	if f <= UnitZDD {
		return f
	}
	if z.containsEmptyLocked(f) {
		return UnitZDD
	}
	if res, ok := z.minSetMemo[f]; ok {
		return res
	}
	fn := z.nodes[f]
	lo := z.minimalSetsLocked(fn.Low)
	hi := z.nonSupersetLocked(z.minimalSetsLocked(fn.High), lo)
	res := z.mkLocked(fn.Var, lo, hi)
	z.minSetMemo[f] = res
	return res
}

// MinimalSets prunes all strict supersets from family f: \min_\subseteq(f) = \{ A \in f \mid \neg \exists B \in f.\, B \subsetneq A \}.
func (z *ZDDManager) MinimalSets(f ZDDNodeID) ZDDNodeID {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.minimalSetsLocked(f)
}

// MinimalHittingSets computes the canonical ZDD of all inclusion-minimal hitting sets (hypergraph transversals /
// minimal fault-tree cut-sets) of set family p:
//   H \in MinimalHittingSets(p) \iff (\forall S \in p,\; H \cap S \neq \emptyset) \text{ and } H \text{ is }\subseteq\text{-minimal}.
func (z *ZDDManager) MinimalHittingSets(p ZDDNodeID) ZDDNodeID {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.minimalHittingSetsLocked(z.minimalSetsLocked(p))
}

func (z *ZDDManager) minimalHittingSetsLocked(f ZDDNodeID) ZDDNodeID {
	if f == EmptyZDD {
		return UnitZDD
	}
	if z.containsEmptyLocked(f) {
		return EmptyZDD
	}
	if res, ok := z.hitSetMemo[f]; ok {
		return res
	}
	fn := z.nodes[f]
	// Sets containing fn.Var only need to hit fn.Low (all sets without fn.Var)
	h1 := z.minimalHittingSetsLocked(z.minimalSetsLocked(fn.Low))
	// Sets omitting fn.Var must hit BOTH fn.Low AND the remainders fn.High
	var h0 ZDDNodeID
	if z.containsEmptyLocked(fn.High) {
		h0 = EmptyZDD
	} else {
		combined := z.minimalSetsLocked(z.unionLocked(fn.Low, fn.High))
		h0 = z.minimalHittingSetsLocked(combined)
	}
	cleanH1 := z.nonSupersetLocked(h1, h0)
	res := z.mkLocked(fn.Var, h0, cleanH1)
	z.hitSetMemo[f] = res
	return res
}

// FamilyFromSets constructs the canonical ZDD representing a slice of integer element subsets.
func (z *ZDDManager) FamilyFromSets(sets [][]int) ZDDNodeID {
	z.mu.Lock()
	defer z.mu.Unlock()
	fam := EmptyZDD
	for _, s := range sets {
		cp := slices.Clone(s)
		slices.Sort(cp)
		cp = slices.Compact(cp)
		term := UnitZDD
		for i := len(cp) - 1; i >= 0; i-- {
			if cp[i] >= 0 {
				term = z.mkLocked(cp[i], EmptyZDD, term)
			}
		}
		fam = z.unionLocked(fam, term)
	}
	return fam
}

// EnumerateSets materializes all subsets stored in ZDD family p in sorted lexicographic order.
func (z *ZDDManager) EnumerateSets(p ZDDNodeID) [][]int {
	z.mu.RLock()
	defer z.mu.RUnlock()
	var out [][]int
	var dfs func(id ZDDNodeID, prefix []int)
	dfs = func(id ZDDNodeID, prefix []int) {
		if id == EmptyZDD {
			return
		}
		if id == UnitZDD {
			out = append(out, slices.Clone(prefix))
			return
		}
		n := z.nodes[id]
		dfs(n.Low, prefix)
		dfs(n.High, append(prefix, n.Var))
	}
	dfs(p, nil)
	sort.Slice(out, func(i, j int) bool {
		for k := 0; k < len(out[i]) && k < len(out[j]); k++ {
			if out[i][k] != out[j][k] {
				return out[i][k] < out[j][k]
			}
		}
		return len(out[i]) < len(out[j])
	})
	return out
}

// SubgraphSize returns the number of reachable ZDD nodes under p (including terminals).
func (z *ZDDManager) SubgraphSize(p ZDDNodeID) int {
	z.mu.RLock()
	defer z.mu.RUnlock()
	seen := make(map[ZDDNodeID]bool)
	var dfs func(id ZDDNodeID)
	dfs = func(id ZDDNodeID) {
		if seen[id] {
			return
		}
		seen[id] = true
		if id <= UnitZDD {
			return
		}
		n := z.nodes[id]
		dfs(n.Low)
		dfs(n.High)
	}
	dfs(p)
	return len(seen)
}

// ============================================================================
// 2. Symbolic CTL Model Checker over ROBDD Relational Product (`RelProd`)
// ============================================================================

type relProdKey struct {
	f NodeID
	g NodeID
}

// RelProd computes the fused relational product \exists existVars.\, (f \land g) in a single
// memoized Shannon pass over Manager m without materializing the unquantified conjunction.
func (m *Manager) RelProd(f, g NodeID, existVars []int) NodeID {
	quantSet := make(map[int]bool, len(existVars))
	for _, v := range existVars {
		quantSet[v] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	memo := make(map[relProdKey]NodeID, 256)
	return m.relProdLocked(f, g, quantSet, memo)
}

func (m *Manager) relProdLocked(f, g NodeID, quantSet map[int]bool, memo map[relProdKey]NodeID) NodeID {
	if f == FalseNode || g == FalseNode {
		return FalseNode
	}
	if f == TrueNode && g == TrueNode {
		return TrueNode
	}
	if f > g {
		f, g = g, f
	}
	key := relProdKey{f: f, g: g}
	if res, ok := memo[key]; ok {
		return res
	}
	v := m.topVarLocked(f, g, TrueNode)
	f0, f1 := m.cofactorPairLocked(f, v)
	g0, g1 := m.cofactorPairLocked(g, v)

	r0 := m.relProdLocked(f0, g0, quantSet, memo)
	if quantSet[v] && r0 == TrueNode {
		memo[key] = TrueNode
		return TrueNode
	}
	r1 := m.relProdLocked(f1, g1, quantSet, memo)

	var res NodeID
	if quantSet[v] {
		res = m.iteLocked(r0, TrueNode, r1)
	} else {
		res = m.mkLocked(v, r0, r1)
	}
	memo[key] = res
	return res
}

// RenameVars simultaneously substitutes variables fromVars[i] -> toVars[i] inside ROBDD u.
func (m *Manager) RenameVars(u NodeID, fromVars, toVars []int) NodeID {
	if len(fromVars) != len(toVars) || len(fromVars) == 0 {
		return u
	}
	subst := make(map[int]int, len(fromVars))
	for i, fv := range fromVars {
		subst[fv] = toVars[i]
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	memo := make(map[NodeID]NodeID, 128)
	var rec func(id NodeID) NodeID
	rec = func(id NodeID) NodeID {
		if id <= TrueNode {
			return id
		}
		if res, ok := memo[id]; ok {
			return res
		}
		n := m.nodes[id]
		lo := rec(n.Low)
		hi := rec(n.High)
		targetVar := n.Var
		if tv, ok := subst[n.Var]; ok {
			targetVar = tv
		}
		vNode := m.mkLocked(targetVar, FalseNode, TrueNode)
		res := m.iteLocked(vNode, hi, lo)
		memo[id] = res
		return res
	}
	return rec(u)
}

type ctlOp uint8

const (
	ctlOpAtom ctlOp = iota + 1
	ctlOpNot
	ctlOpAnd
	ctlOpOr
	ctlOpEX
	ctlOpAX
	ctlOpEF
	ctlOpAF
	ctlOpEG
	ctlOpAG
	ctlOpEU
	ctlOpAU
)

// CTLFormula represents a Computation Tree Logic temporal specification AST.
type CTLFormula struct {
	op    ctlOp
	atom  string
	left  *CTLFormula
	right *CTLFormula
}

// CTLAtom constructs an atomic proposition formula (`p`, `"true"`, or `"false"`).
func CTLAtom(name string) CTLFormula { return CTLFormula{op: ctlOpAtom, atom: name} }

// CTLNot constructs \neg \varphi.
func CTLNot(sub CTLFormula) CTLFormula { return CTLFormula{op: ctlOpNot, left: &sub} }

// CTLAnd constructs \varphi \land \psi.
func CTLAnd(left, right CTLFormula) CTLFormula {
	return CTLFormula{op: ctlOpAnd, left: &left, right: &right}
}

// CTLOr constructs \varphi \lor \psi.
func CTLOr(left, right CTLFormula) CTLFormula {
	return CTLFormula{op: ctlOpOr, left: &left, right: &right}
}

// CTLEX constructs \mathbf{EX}\,\varphi (exists a next state satisfying \varphi).
func CTLEX(sub CTLFormula) CTLFormula { return CTLFormula{op: ctlOpEX, left: &sub} }

// CTLAX constructs \mathbf{AX}\,\varphi (all next states satisfy \varphi).
func CTLAX(sub CTLFormula) CTLFormula { return CTLFormula{op: ctlOpAX, left: &sub} }

// CTLEF constructs \mathbf{EF}\,\varphi (\mu Z.\, \varphi \lor \mathbf{EX}\,Z).
func CTLEF(sub CTLFormula) CTLFormula { return CTLFormula{op: ctlOpEF, left: &sub} }

// CTLAF constructs \mathbf{AF}\,\varphi (\mu Z.\, \varphi \lor (\mathbf{AX}\,Z \land \mathbf{EX}\,\top)).
func CTLAF(sub CTLFormula) CTLFormula { return CTLFormula{op: ctlOpAF, left: &sub} }

// CTLEG constructs \mathbf{EG}\,\varphi (\nu Z.\, \varphi \land \mathbf{EX}\,Z).
func CTLEG(sub CTLFormula) CTLFormula { return CTLFormula{op: ctlOpEG, left: &sub} }

// CTLAG constructs \mathbf{AG}\,\varphi (\nu Z.\, \varphi \land \mathbf{AX}\,Z).
func CTLAG(sub CTLFormula) CTLFormula { return CTLFormula{op: ctlOpAG, left: &sub} }

// CTLEU constructs \mathbf{E}[\varphi \mathbin{\mathbf{U}} \psi] (\mu Z.\, \psi \lor (\varphi \land \mathbf{EX}\,Z)).
func CTLEU(phi, psi CTLFormula) CTLFormula {
	return CTLFormula{op: ctlOpEU, left: &phi, right: &psi}
}

// CTLAU constructs \mathbf{A}[\varphi \mathbin{\mathbf{U}} \psi] (\mu Z.\, \psi \lor (\varphi \land \mathbf{AX}\,Z \land \mathbf{EX}\,\top)).
func CTLAU(phi, psi CTLFormula) CTLFormula {
	return CTLFormula{op: ctlOpAU, left: &phi, right: &psi}
}

// SymbolicKripkeBDD encodes a finite-state Kripke structure symbolically over ROBDD current-state
// and next-state variables inside Manager.
type SymbolicKripkeBDD struct {
	Manager       *Manager
	StateVars     []int
	NextStateVars []int
	Init          NodeID
	Trans         NodeID
	Atoms         map[string]NodeID
}

// CTLVerificationReport summarizes symbolic CTL model checking over a SymbolicKripkeBDD.
type CTLVerificationReport struct {
	Holds                bool         `json:"holds"`
	SatStates            NodeID       `json:"sat_states"`
	SatisfyingStateCount uint64       `json:"satisfying_state_count"`
	FixpointIterations   int          `json:"fixpoint_iterations"`
	ViolatingInitState   map[int]bool `json:"violating_init_state,omitempty"`
}

// VerifySymbolicCTL evaluates a CTLFormula symbolically using exact backward \mu/\nu fixpoints
// over RelProd and verifies whether Init \subseteq \llbracket formula \rrbracket.
func VerifySymbolicCTL(kripke *SymbolicKripkeBDD, formula CTLFormula) (CTLVerificationReport, error) {
	if kripke == nil || kripke.Manager == nil || len(kripke.StateVars) == 0 || len(kripke.StateVars) != len(kripke.NextStateVars) {
		return CTLVerificationReport{}, errors.New("bdd: invalid SymbolicKripkeBDD configuration")
	}
	mgr := kripke.Manager
	fixpointSteps := 0

	preExists := func(target NodeID) NodeID {
		primed := mgr.RenameVars(target, kripke.StateVars, kripke.NextStateVars)
		return mgr.RelProd(kripke.Trans, primed, kripke.NextStateVars)
	}
	preForall := func(target NodeID) NodeID {
		return mgr.Not(preExists(mgr.Not(target)))
	}
	hasSucc := preExists(TrueNode)

	var eval func(f CTLFormula) (NodeID, error)
	eval = func(f CTLFormula) (NodeID, error) {
		switch f.op {
		case ctlOpAtom:
			if f.atom == "true" || f.atom == "1" {
				return TrueNode, nil
			}
			if f.atom == "false" || f.atom == "0" {
				return FalseNode, nil
			}
			if node, ok := kripke.Atoms[f.atom]; ok {
				return node, nil
			}
			return FalseNode, fmt.Errorf("bdd: unknown CTL atomic proposition %q", f.atom)
		case ctlOpNot:
			s, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			return mgr.Not(s), nil
		case ctlOpAnd:
			l, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			r, err := eval(*f.right)
			if err != nil {
				return FalseNode, err
			}
			return mgr.And(l, r), nil
		case ctlOpOr:
			l, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			r, err := eval(*f.right)
			if err != nil {
				return FalseNode, err
			}
			return mgr.Or(l, r), nil
		case ctlOpEX:
			s, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			fixpointSteps++
			return preExists(s), nil
		case ctlOpAX:
			s, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			fixpointSteps++
			return preForall(s), nil
		case ctlOpEF:
			// \mu Z. (sub \lor EX(Z))
			p, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			z := FalseNode
			for {
				fixpointSteps++
				next := mgr.Or(p, preExists(z))
				if next == z {
					return z, nil
				}
				z = next
			}
		case ctlOpAF:
			// \mu Z. (sub \lor (AX(Z) \land EX(\top)))
			p, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			z := FalseNode
			for {
				fixpointSteps++
				next := mgr.Or(p, mgr.And(preForall(z), hasSucc))
				if next == z {
					return z, nil
				}
				z = next
			}
		case ctlOpEG:
			// \nu Z. (sub \land EX(Z))
			p, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			z := p
			for {
				fixpointSteps++
				next := mgr.And(p, preExists(z))
				if next == z {
					return z, nil
				}
				z = next
			}
		case ctlOpAG:
			// \nu Z. (sub \land AX(Z))
			p, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			z := p
			for {
				fixpointSteps++
				next := mgr.And(p, preForall(z))
				if next == z {
					return z, nil
				}
				z = next
			}
		case ctlOpEU:
			// \mu Z. (psi \lor (phi \land EX(Z)))
			phi, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			psi, err := eval(*f.right)
			if err != nil {
				return FalseNode, err
			}
			z := FalseNode
			for {
				fixpointSteps++
				next := mgr.Or(psi, mgr.And(phi, preExists(z)))
				if next == z {
					return z, nil
				}
				z = next
			}
		case ctlOpAU:
			// \mu Z. (psi \lor (phi \land AX(Z) \land EX(\top)))
			phi, err := eval(*f.left)
			if err != nil {
				return FalseNode, err
			}
			psi, err := eval(*f.right)
			if err != nil {
				return FalseNode, err
			}
			z := FalseNode
			for {
				fixpointSteps++
				next := mgr.Or(psi, mgr.And(phi, mgr.And(preForall(z), hasSucc)))
				if next == z {
					return z, nil
				}
				z = next
			}
		default:
			return FalseNode, errors.New("bdd: invalid CTLFormula operator")
		}
	}

	satStates, err := eval(formula)
	if err != nil {
		return CTLVerificationReport{}, err
	}

	// Compute state-space cardinality by mapping StateVars -> dense 0..k-1 inside a counting projection
	denseVars := make([]int, len(kripke.StateVars))
	for i := range denseVars {
		denseVars[i] = i
	}
	denseSat := satStates
	if !slices.Equal(kripke.StateVars, denseVars) {
		denseMgr := NewManager()
		denseSat = copySubgraphRemapVars(mgr, denseMgr, satStates, kripke.StateVars, denseVars)
		satCount := denseMgr.SatCount(denseSat, len(denseVars))
		violating := mgr.And(kripke.Init, mgr.Not(satStates))
		holds := violating == FalseNode
		var witness map[int]bool
		if !holds {
			maxV := 0
			for _, sv := range kripke.StateVars {
				if sv+1 > maxV {
					maxV = sv + 1
				}
			}
			fullAsgn, _ := mgr.AnySat(violating, maxV)
			witness = make(map[int]bool, len(kripke.StateVars))
			for _, sv := range kripke.StateVars {
				witness[sv] = fullAsgn[sv]
			}
		}
		return CTLVerificationReport{
			Holds:                holds,
			SatStates:            satStates,
			SatisfyingStateCount: satCount,
			FixpointIterations:   fixpointSteps,
			ViolatingInitState:   witness,
		}, nil
	}

	satCount := mgr.SatCount(satStates, len(kripke.StateVars))
	violating := mgr.And(kripke.Init, mgr.Not(satStates))
	holds := violating == FalseNode
	var witness map[int]bool
	if !holds {
		fullAsgn, _ := mgr.AnySat(violating, len(kripke.StateVars))
		witness = make(map[int]bool, len(kripke.StateVars))
		for _, sv := range kripke.StateVars {
			witness[sv] = fullAsgn[sv]
		}
	}
	return CTLVerificationReport{
		Holds:                holds,
		SatStates:            satStates,
		SatisfyingStateCount: satCount,
		FixpointIterations:   fixpointSteps,
		ViolatingInitState:   witness,
	}, nil
}

func copySubgraphRemapVars(src, dst *Manager, root NodeID, fromVars, toVars []int) NodeID {
	remap := make(map[int]int, len(fromVars))
	for i, fv := range fromVars {
		remap[fv] = toVars[i]
	}
	memo := make(map[NodeID]NodeID)
	var rec func(id NodeID) NodeID
	rec = func(id NodeID) NodeID {
		if id <= TrueNode {
			return id
		}
		if r, ok := memo[id]; ok {
			return r
		}
		n, _ := src.GetNode(id)
		tv, ok := remap[n.Var]
		if !ok {
			tv = n.Var
		}
		vNode := dst.Var(tv)
		res := dst.ITE(vNode, rec(n.High), rec(n.Low))
		memo[id] = res
		return res
	}
	return rec(root)
}

// ============================================================================
// 3. Rudell's Dynamic Variable Sifting (`SiftVariableOrder`)
// ============================================================================

type siftNode struct {
	level    int
	low      int
	high     int
	refCount int
}

type siftTable struct {
	nodes       []siftNode
	levelUnique []map[[2]int]int
	order       []int // level -> original variable index
	varToLevel  []int // original variable index -> level
	liveInternal int
	swaps       int
}

// SiftResult reports the variable ordering and ROBDD compaction achieved by SiftVariableOrder.
type SiftResult struct {
	Manager        *Manager    `json:"-"`
	SiftedRoots    []NodeID    `json:"sifted_roots"`
	VariableOrder  []int       `json:"variable_order"`  // level 0..numVars-1 -> original variable index
	VarToLevel     map[int]int `json:"var_to_level"`    // original variable index -> level 0..numVars-1
	InitialNodes   int         `json:"initial_nodes"`   // including terminals
	FinalNodes     int         `json:"final_nodes"`     // including terminals
	SwapsPerformed int         `json:"swaps_performed"`
	ReductionRatio float64     `json:"reduction_ratio"` // 1.0 - float64(FinalNodes)/float64(InitialNodes)
}

func newSiftTable(numVars int) *siftTable {
	lu := make([]map[[2]int]int, numVars)
	order := make([]int, numVars)
	v2l := make([]int, numVars)
	for i := 0; i < numVars; i++ {
		lu[i] = make(map[[2]int]int, 16)
		order[i] = i
		v2l[i] = i
	}
	return &siftTable{
		nodes: []siftNode{
			{level: -1, low: 0, high: 0, refCount: 1},
			{level: -1, low: 1, high: 1, refCount: 1},
		},
		levelUnique: lu,
		order:       order,
		varToLevel:  v2l,
	}
}

func (st *siftTable) incRef(id int) {
	if id >= 2 {
		st.nodes[id].refCount++
	}
}

func (st *siftTable) decRef(id int) {
	if id < 2 {
		return
	}
	st.nodes[id].refCount--
	if st.nodes[id].refCount == 0 {
		lv := st.nodes[id].level
		lo := st.nodes[id].low
		hi := st.nodes[id].high
		if lv >= 0 && lv < len(st.levelUnique) {
			if cur, ok := st.levelUnique[lv][[2]int{lo, hi}]; ok && cur == id {
				delete(st.levelUnique[lv], [2]int{lo, hi})
			}
		}
		st.liveInternal--
		st.decRef(lo)
		st.decRef(hi)
	}
}

func (st *siftTable) mkAtLevel(level, low, high int) int {
	if low == high {
		return low
	}
	key := [2]int{low, high}
	if id, ok := st.levelUnique[level][key]; ok {
		return id
	}
	id := len(st.nodes)
	st.nodes = append(st.nodes, siftNode{
		level:    level,
		low:      low,
		high:     high,
		refCount: 0,
	})
	st.levelUnique[level][key] = id
	st.liveInternal++
	st.incRef(low)
	st.incRef(high)
	return id
}

// swapAdjacentLevels swaps level l and level l+1 in-place using Rudell's (ICCAD 1993) local cofactor redirection.
// Node IDs of parents above l are never invalidated, so each adjacent swap touches only levels l and l+1.
func (st *siftTable) swapAdjacentLevels(l int) {
	st.swaps++

	oldL := make([]int, 0, len(st.levelUnique[l]))
	for _, id := range st.levelUnique[l] {
		oldL = append(oldL, id)
	}
	oldL1 := make([]int, 0, len(st.levelUnique[l+1]))
	for _, id := range st.levelUnique[l+1] {
		oldL1 = append(oldL1, id)
	}

	clear(st.levelUnique[l])
	clear(st.levelUnique[l+1])

	var indepL, depL []int
	for _, u := range oldL {
		n := st.nodes[u]
		loAtL1 := n.low >= 2 && st.nodes[n.low].level == l+1
		hiAtL1 := n.high >= 2 && st.nodes[n.high].level == l+1
		if !loAtL1 && !hiAtL1 {
			indepL = append(indepL, u)
		} else {
			depL = append(depL, u)
		}
	}

	// 1. Nodes at old level l independent of level l+1 move directly to level l+1
	for _, u := range indepL {
		st.nodes[u].level = l + 1
		st.levelUnique[l+1][[2]int{st.nodes[u].low, st.nodes[u].high}] = u
	}

	// 2. Nodes at old level l depending on level l+1 rewrite cofactors in-place
	for _, u := range depL {
		oldLo := st.nodes[u].low
		oldHi := st.nodes[u].high

		f00, f01 := oldLo, oldLo
		if oldLo >= 2 && st.nodes[oldLo].level == l+1 {
			f00, f01 = st.nodes[oldLo].low, st.nodes[oldLo].high
		}
		f10, f11 := oldHi, oldHi
		if oldHi >= 2 && st.nodes[oldHi].level == l+1 {
			f10, f11 = st.nodes[oldHi].low, st.nodes[oldHi].high
		}

		newLo := st.mkAtLevel(l+1, f00, f10)
		newHi := st.mkAtLevel(l+1, f01, f11)
		st.incRef(newLo)
		st.incRef(newHi)

		st.nodes[u].level = l
		st.nodes[u].low = newLo
		st.nodes[u].high = newHi
		st.levelUnique[l][[2]int{newLo, newHi}] = u

		st.decRef(oldLo)
		st.decRef(oldHi)
	}

	// 3. Surviving nodes from old level l+1 (referenced directly by levels < l or roots) move up to level l
	for _, w := range oldL1 {
		if st.nodes[w].refCount > 0 {
			st.nodes[w].level = l
			st.levelUnique[l][[2]int{st.nodes[w].low, st.nodes[w].high}] = w
		}
	}

	vA, vB := st.order[l], st.order[l+1]
	st.order[l], st.order[l+1] = vB, vA
	st.varToLevel[vA] = l + 1
	st.varToLevel[vB] = l
}

// SiftVariableOrder applies Rudell's Dynamic Variable Sifting algorithm over roots in Manager m
// across variables 0..numVars-1, returning a compacted Manager whose level indices 0..numVars-1
// correspond to VariableOrder[level].
func SiftVariableOrder(m *Manager, roots []NodeID, numVars int) (SiftResult, error) {
	if m == nil || numVars <= 0 || len(roots) == 0 {
		return SiftResult{}, errors.New("bdd: invalid SiftVariableOrder arguments")
	}

	st := newSiftTable(numVars)
	importMemo := make(map[NodeID]int)

	m.mu.RLock()
	var importNode func(id NodeID) (int, error)
	importNode = func(id NodeID) (int, error) {
		if id == FalseNode {
			return 0, nil
		}
		if id == TrueNode {
			return 1, nil
		}
		if mapped, ok := importMemo[id]; ok {
			return mapped, nil
		}
		if id < 0 || int(id) >= len(m.nodes) {
			return 0, errors.New("bdd: root NodeID out of range")
		}
		n := m.nodes[id]
		if n.Var < 0 || n.Var >= numVars {
			return 0, fmt.Errorf("bdd: node variable %d outside 0..%d", n.Var, numVars-1)
		}
		lo, err := importNode(n.Low)
		if err != nil {
			return 0, err
		}
		hi, err := importNode(n.High)
		if err != nil {
			return 0, err
		}
		sid := st.mkAtLevel(n.Var, lo, hi)
		importMemo[id] = sid
		return sid, nil
	}

	sRoots := make([]int, len(roots))
	for i, r := range roots {
		sid, err := importNode(r)
		if err != nil {
			m.mu.RUnlock()
			return SiftResult{}, err
		}
		sRoots[i] = sid
		st.incRef(sid)
	}
	m.mu.RUnlock()

	initialNodes := st.liveInternal + 2

	// Sort candidate variables in descending order of initial level width (Rudell heuristic)
	candidates := make([]int, numVars)
	widths := make([]int, numVars)
	for v := 0; v < numVars; v++ {
		candidates[v] = v
		widths[v] = len(st.levelUnique[v])
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return widths[candidates[i]] > widths[candidates[j]]
	})

	for _, v := range candidates {
		startPos := st.varToLevel[v]
		bestPos := startPos
		bestSize := st.liveInternal

		if startPos < numVars/2 {
			// Move up to 0 first, then sweep down to numVars-1, then restore to bestPos
			for cur := startPos; cur > 0; cur-- {
				st.swapAdjacentLevels(cur - 1)
				if st.liveInternal < bestSize {
					bestSize = st.liveInternal
					bestPos = cur - 1
				}
			}
			for cur := 0; cur < numVars-1; cur++ {
				st.swapAdjacentLevels(cur)
				if st.liveInternal < bestSize {
					bestSize = st.liveInternal
					bestPos = cur + 1
				}
			}
			for cur := numVars - 1; cur > bestPos; cur-- {
				st.swapAdjacentLevels(cur - 1)
			}
		} else {
			// Move down to numVars-1 first, then sweep up to 0, then restore to bestPos
			for cur := startPos; cur < numVars-1; cur++ {
				st.swapAdjacentLevels(cur)
				if st.liveInternal < bestSize {
					bestSize = st.liveInternal
					bestPos = cur + 1
				}
			}
			for cur := numVars - 1; cur > 0; cur-- {
				st.swapAdjacentLevels(cur - 1)
				if st.liveInternal < bestSize {
					bestSize = st.liveInternal
					bestPos = cur - 1
				}
			}
			for cur := 0; cur < bestPos; cur++ {
				st.swapAdjacentLevels(cur)
			}
		}
	}

	// Export compacted ROBDD into a clean *Manager where Var == new level index (0..numVars-1)
	outMgr := NewManager()
	exportMemo := map[int]NodeID{0: FalseNode, 1: TrueNode}
	var exportNode func(sid int) NodeID
	exportNode = func(sid int) NodeID {
		if nid, ok := exportMemo[sid]; ok {
			return nid
		}
		sn := st.nodes[sid]
		nid := outMgr.Mk(sn.level, exportNode(sn.low), exportNode(sn.high))
		exportMemo[sid] = nid
		return nid
	}

	outRoots := make([]NodeID, len(sRoots))
	for i, sr := range sRoots {
		outRoots[i] = exportNode(sr)
	}

	finalNodes := st.liveInternal + 2
	v2lMap := make(map[int]int, numVars)
	for lvl, origV := range st.order {
		v2lMap[origV] = lvl
	}
	ratio := 0.0
	if initialNodes > 0 {
		ratio = 1.0 - float64(finalNodes)/float64(initialNodes)
	}

	return SiftResult{
		Manager:        outMgr,
		SiftedRoots:    outRoots,
		VariableOrder:  slices.Clone(st.order),
		VarToLevel:     v2lMap,
		InitialNodes:   initialNodes,
		FinalNodes:     finalNodes,
		SwapsPerformed: st.swaps,
		ReductionRatio: ratio,
	}, nil
}

// EvalWithOrder evaluates ROBDD u inside a sifted Manager where node.Var represents the level index
// and varToLevel maps original variable indices to their sifted levels.
func (m *Manager) EvalWithOrder(u NodeID, origAssignment map[int]bool, varToLevel map[int]int) bool {
	levelAsgn := make(map[int]bool, len(origAssignment))
	for origV, val := range origAssignment {
		if lvl, ok := varToLevel[origV]; ok {
			levelAsgn[lvl] = val
		} else {
			levelAsgn[origV] = val
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cur := u
	for cur > TrueNode {
		n := m.nodes[cur]
		if levelAsgn[n.Var] {
			cur = n.High
		} else {
			cur = n.Low
		}
	}
	return cur == TrueNode
}
