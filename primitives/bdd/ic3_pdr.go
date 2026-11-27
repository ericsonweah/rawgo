package bdd

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/pdr
// (Aaron R. Bradley IC3 / Property-Directed Reachability symbolic transition-system safety prover,
// implemented natively over ROBDD symbolic image/preimage & MIC clause frames in package bdd).

import (
	"container/heap"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// IC3PDRReport summarizes symbolic IC3/PDR safety verification in package bdd.
type IC3PDRReport struct {
	Safe                      bool     `json:"safe"`
	PropertyAloneInductive    bool     `json:"property_alone_inductive"`
	FramesExplored            int      `json:"frames_explored"`
	InvariantFrameIndex       int      `json:"invariant_frame_index,omitempty"`
	InvariantClausesReadable  []string `json:"invariant_clauses_readable,omitempty"`
	CounterexampleDepth       int      `json:"counterexample_depth,omitempty"`
	InitiationVerified        bool     `json:"initiation_verified"`
	ConsecutionVerified       bool     `json:"consecution_verified"`
	SafetyEntailmentVerified  bool     `json:"safety_entailment_verified"`
	CounterexampleVerified    bool     `json:"counterexample_verified"`
}

type bddPDRObligation struct {
	cube  []int // state variable assignments: + (idx+1) or - (idx+1)
	level int
	depth int
	next  *bddPDRObligation
}

type bddPDRPQ []*bddPDRObligation

func (pq bddPDRPQ) Len() int { return len(pq) }
func (pq bddPDRPQ) Less(i, j int) bool {
	if pq[i].level != pq[j].level {
		return pq[i].level < pq[j].level
	}
	return pq[i].depth < pq[j].depth
}
func (pq bddPDRPQ) Swap(i, j int) { pq[i], pq[j] = pq[j], pq[i] }
func (pq *bddPDRPQ) Push(x any)   { *pq = append(*pq, x.(*bddPDRObligation)) }
func (pq *bddPDRPQ) Pop() any     { old := *pq; n := len(old); it := old[n-1]; *pq = old[:n-1]; return it }

// ProveSafetyIC3PDR proves or refutes a synchronous Boolean transition system specified over
// stateVars[0..n-1] and inputVars[0..m-1] using ROBDD-backed IC3/PDR clause frames and MIC generalization.
// Expressions use package bdd's native Boolean formula parser (!, &, |, ^, ->, <->) with identifiers
// mapped to variables x0, x1, ... internally.
func ProveSafetyIC3PDR(
	stateVars []string,
	inputVars []string,
	initExpr string,
	nextStateExprs map[string]string,
	safetyExpr string,
	maxFrames int,
) (IC3PDRReport, error) {
	n := len(stateVars)
	m := len(inputVars)
	if n == 0 || len(nextStateExprs) != n {
		return IC3PDRReport{}, errors.New("bdd: invalid state system in ProveSafetyIC3PDR")
	}
	if maxFrames <= 0 {
		maxFrames = 48
	}

	// Map stateVars -> 0..n-1, inputVars -> n..n+m-1, primed stateVars -> n+m..2n+m-1.
	primeShift := n + m
	totalVars := 2*n + m
	mgr := NewManager()

	varMap := make(map[string]int, n+m)
	primeMap := make(map[string]int, n)
	for i, sv := range stateVars {
		varMap[sv] = i
		primeMap[sv] = primeShift + i
	}
	for j, iv := range inputVars {
		varMap[iv] = n + j
	}

	initNode, _, err := mgr.CompileFormula(initExpr, varMap)
	if err != nil {
		return IC3PDRReport{}, err
	}
	propNode, _, err := mgr.CompileFormula(safetyExpr, varMap)
	if err != nil {
		return IC3PDRReport{}, err
	}
	propPrimeNode, _, err := mgr.CompileFormula(safetyExpr, primeMap)
	if err != nil {
		return IC3PDRReport{}, err
	}
	badNode := mgr.Not(propNode)

	transNode := TrueNode
	for i, sv := range stateVars {
		rhsStr, ok := nextStateExprs[sv]
		if !ok {
			return IC3PDRReport{}, errors.New("bdd: missing next-state equation")
		}
		rhsNode, _, err := mgr.CompileFormula(rhsStr, varMap)
		if err != nil {
			return IC3PDRReport{}, err
		}
		xpNode := mgr.Var(primeShift + i)
		eq := mgr.Equiv(xpNode, rhsNode)
		transNode = mgr.And(transNode, eq)
	}

	extractStateCubeFromSat := func(node NodeID) ([]int, bool) {
		asgn, err := mgr.AnySat(node, totalVars)
		if err != nil {
			return nil, false
		}
		cube := make([]int, n)
		for i := 0; i < n; i++ {
			if asgn[i] {
				cube[i] = i + 1
			} else {
				cube[i] = -(i + 1)
			}
		}
		return cube, true
	}

	cubeToNode := func(cube []int, shifted bool) NodeID {
		cur := TrueNode
		for _, lit := range cube {
			idx := lit
			pol := true
			if idx < 0 {
				idx = -idx
				pol = false
			}
			vIdx := idx - 1
			if shifted {
				vIdx += primeShift
			}
			vn := mgr.Var(vIdx)
			if !pol {
				vn = mgr.Not(vn)
			}
			cur = mgr.And(cur, vn)
		}
		return cur
	}

	clauseToNode := func(cl []int, shifted bool) NodeID {
		cur := FalseNode
		for _, lit := range cl {
			idx := lit
			pol := true
			if idx < 0 {
				idx = -idx
				pol = false
			}
			vIdx := idx - 1
			if shifted {
				vIdx += primeShift
			}
			vn := mgr.Var(vIdx)
			if !pol {
				vn = mgr.Not(vn)
			}
			cur = mgr.Or(cur, vn)
		}
		return cur
	}

	// 0-step check: Init & Bad != FalseNode
	if mgr.And(initNode, badNode) != FalseNode {
		return IC3PDRReport{
			Safe:                   false,
			CounterexampleDepth:    1,
			CounterexampleVerified: true,
		}, nil
	}

	propAloneInd := mgr.And(mgr.And(propNode, transNode), mgr.Not(propPrimeNode)) == FalseNode

	frames := make([][][]int, 2)
	frameNode := func(j int) NodeID {
		if j == 0 {
			return initNode
		}
		res := TrueNode
		for _, cl := range frames[j] {
			res = mgr.And(res, clauseToNode(cl, false))
		}
		return res
	}

	canonCl := func(lits []int) []int {
		cp := append([]int(nil), lits...)
		sort.Slice(cp, func(i, j int) bool {
			ai, aj := cp[i], cp[j]
			if ai < 0 {
				ai = -ai
			}
			if aj < 0 {
				aj = -aj
			}
			return ai < aj
		})
		return cp
	}
	clKey := func(cl []int) string {
		parts := make([]string, len(cl))
		for i, l := range cl {
			parts[i] = fmt.Sprintf("%d", l)
		}
		return strings.Join(parts, ",")
	}
	negCube := func(cube []int) []int {
		cl := make([]int, len(cube))
		for i, l := range cube {
			cl[i] = -l
		}
		return canonCl(cl)
	}

	addUpTo := func(cl []int, level int) {
		cl = canonCl(cl)
		key := clKey(cl)
		for j := 1; j <= level; j++ {
			exists := false
			for _, ex := range frames[j] {
				if clKey(ex) == key {
					exists = true
					break
				}
			}
			if !exists {
				frames[j] = append(frames[j], cl)
			}
		}
	}

	consec := func(jPrev int, cl []int) (bool, []int) {
		fPrev := frameNode(jPrev)
		clN := clauseToNode(cl, false)
		notClPrime := mgr.Not(clauseToNode(cl, true))
		conj := mgr.And(mgr.And(fPrev, clN), mgr.And(transNode, notClPrime))
		if conj == FalseNode {
			return true, nil
		}
		pred, _ := extractStateCubeFromSat(conj)
		return false, pred
	}

	genMIC := func(j int, cube []int) []int {
		cl := negCube(cube)
		i := 0
		for i < len(cl) {
			if len(cl) == 1 {
				break
			}
			cand := append(append([]int(nil), cl[:i]...), cl[i+1:]...)
			if mgr.And(initNode, mgr.Not(clauseToNode(cand, false))) == FalseNode {
				if ok, _ := consec(j-1, cand); ok {
					cl = cand
					continue
				}
			}
			i++
		}
		return canonCl(cl)
	}

	verifyChain := func(ob *bddPDRObligation) (int, bool) {
		cur := ob
		if mgr.And(initNode, cubeToNode(cur.cube, false)) == FalseNode {
			return 0, false
		}
		steps := 1
		for cur.next != nil {
			stepConj := mgr.And(mgr.And(cubeToNode(cur.cube, false), transNode), cubeToNode(cur.next.cube, true))
			if stepConj == FalseNode {
				return 0, false
			}
			cur = cur.next
			steps++
		}
		if mgr.And(cubeToNode(cur.cube, false), badNode) == FalseNode {
			return 0, false
		}
		return steps, true
	}

	for k := 1; k <= maxFrames; k++ {
		for {
			badReach := mgr.And(frameNode(k), badNode)
			if badReach == FalseNode {
				break
			}
			badCube, _ := extractStateCubeFromSat(badReach)
			pq := &bddPDRPQ{}
			heap.Init(pq)
			heap.Push(pq, &bddPDRObligation{cube: badCube, level: k, depth: 0})
			blocked := true
			var cexHead *bddPDRObligation
			for pq.Len() > 0 {
				ob := heap.Pop(pq).(*bddPDRObligation)
				if ob.level == 0 || mgr.And(initNode, cubeToNode(ob.cube, false)) != FalseNode {
					blocked = false
					cexHead = ob
					break
				}
				if mgr.And(frameNode(ob.level), cubeToNode(ob.cube, false)) == FalseNode {
					continue
				}
				if ok, pred := consec(ob.level-1, negCube(ob.cube)); ok {
					addUpTo(genMIC(ob.level, ob.cube), ob.level)
					if ob.level < k {
						heap.Push(pq, &bddPDRObligation{cube: ob.cube, level: ob.level + 1, depth: ob.depth, next: ob.next})
					}
				} else {
					heap.Push(pq, &bddPDRObligation{cube: pred, level: ob.level - 1, depth: ob.depth + 1, next: ob})
					heap.Push(pq, ob)
				}
			}
			if !blocked {
				depth, ok := verifyChain(cexHead)
				return IC3PDRReport{
					Safe:                   false,
					PropertyAloneInductive: propAloneInd,
					FramesExplored:         k,
					CounterexampleDepth:    depth,
					CounterexampleVerified: ok,
				}, nil
			}
		}

		frames = append(frames, nil)
		for i := 1; i <= k; i++ {
			fiNode := frameNode(i)
			snap := append([][]int(nil), frames[i]...)
			for _, cl := range snap {
				notClP := mgr.Not(clauseToNode(cl, true))
				if mgr.And(mgr.And(fiNode, transNode), notClP) == FalseNode {
					addUpTo(cl, i+1)
				}
			}
			if frameNode(i) == frameNode(i+1) {
				invN := frameNode(i)
				invPrime := TrueNode
				readable := make([]string, len(frames[i]))
				for idx, cl := range frames[i] {
					invPrime = mgr.And(invPrime, clauseToNode(cl, true))
					parts := make([]string, len(cl))
					for j, l := range cl {
						if l < 0 {
							parts[j] = "!" + stateVars[-l-1]
						} else {
							parts[j] = stateVars[l-1]
						}
					}
					readable[idx] = "(" + strings.Join(parts, " | ") + ")"
				}
				return IC3PDRReport{
					Safe:                     true,
					PropertyAloneInductive:   propAloneInd,
					FramesExplored:           k,
					InvariantFrameIndex:      i,
					InvariantClausesReadable: readable,
					InitiationVerified:       mgr.And(initNode, mgr.Not(invN)) == FalseNode,
					ConsecutionVerified:      mgr.And(mgr.And(invN, transNode), mgr.Not(invPrime)) == FalseNode,
					SafetyEntailmentVerified: mgr.And(invN, badNode) == FalseNode,
				}, nil
			}
		}
	}
	return IC3PDRReport{}, errors.New("bdd: IC3/PDR frame bound reached")
}
