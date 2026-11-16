package processmine

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Version identifies the release version of the processmine primitive.
const Version = "v0.2.0"

var (
	// ErrNilProcessTree indicates a nil ProcessTree supplied for Petri net synthesis.
	ErrNilProcessTree = errors.New("processmine: nil process tree")
	// ErrInvalidProcessTree indicates a malformed ProcessTree operator or child arity.
	ErrInvalidProcessTree = errors.New("processmine: invalid process tree")
	// ErrNilPetriWorkflowNet indicates a nil PetriWorkflowNet supplied to alignment or soundness checks.
	ErrNilPetriWorkflowNet = errors.New("processmine: nil Petri workflow net")
	// ErrUnreachableSinkAlignment indicates a malformed net whose sink marking is unreachable.
	ErrUnreachableSinkAlignment = errors.New("processmine: sink marking is unreachable in workflow net")
)

// ============================================================================
// 1. Leemans-Fahland-van der Aalst Inductive Miner & Sound Petri Workflow Nets
// ============================================================================

// ProcessTreeOp enumerates block-structured Process Tree operators.
type ProcessTreeOp string

const (
	// OpLeaf represents a visible activity leaf node.
	OpLeaf ProcessTreeOp = "leaf"
	// OpTau represents a silent / invisible transition \tau.
	OpTau ProcessTreeOp = "tau"
	// OpSequence represents sequential composition ->(T_1, ..., T_k).
	OpSequence ProcessTreeOp = "->"
	// OpExclusiveChoice represents exclusive XOR choice xor(T_1, ..., T_k).
	OpExclusiveChoice ProcessTreeOp = "xor"
	// OpParallel represents concurrent interleaving and(T_1, ..., T_k).
	OpParallel ProcessTreeOp = "and"
	// OpRedoLoop represents structured redo-loop loop(T_do, T_redo_1, ...).
	OpRedoLoop ProcessTreeOp = "loop"
)

// ProcessTree represents a block-structured process model discovered by the Inductive Miner.
// Every ProcessTree translates by structural induction into a guaranteed sound, 1-safe,
// deadlock-free Petri workflow net.
type ProcessTree struct {
	Op       ProcessTreeOp  `json:"op"`
	Activity string         `json:"activity,omitempty"`
	Children []*ProcessTree `json:"children,omitempty"`
}

// String formats a ProcessTree in algebraic notation, e.g. "->(Submit, and(KYC, Risk), Settle)".
func (pt *ProcessTree) String() string {
	if pt == nil {
		return "<nil>"
	}
	switch pt.Op {
	case OpLeaf:
		return pt.Activity
	case OpTau:
		return "tau"
	default:
		parts := make([]string, len(pt.Children))
		for i, ch := range pt.Children {
			parts[i] = ch.String()
		}
		return fmt.Sprintf("%s(%s)", pt.Op, strings.Join(parts, ", "))
	}
}

// InductiveMinerOptions configures optional noise filtering for Inductive Miner (IM / IMf).
type InductiveMinerOptions struct {
	// NoiseThreshold in [0, 1) filters outgoing DFG arcs with frequency < NoiseThreshold * maxOutgoingFreq(a).
	NoiseThreshold float64 `json:"noise_threshold"`
	// MaxRecursionDepth guards pathological logs (defaults to 64).
	MaxRecursionDepth int `json:"max_recursion_depth"`
}

type dfgGraph struct {
	activities []string
	actIdx     map[string]int
	starts     map[string]int
	ends       map[string]int
	edges      map[string]map[string]int
	hasEmpty   bool
}

func buildDFG(sublog [][]string, noiseThreshold float64) *dfgGraph {
	actSet := make(map[string]bool)
	starts := make(map[string]int)
	ends := make(map[string]int)
	rawEdges := make(map[string]map[string]int)
	hasEmpty := false

	for _, seq := range sublog {
		if len(seq) == 0 {
			hasEmpty = true
			continue
		}
		starts[seq[0]]++
		ends[seq[len(seq)-1]]++
		for i, a := range seq {
			actSet[a] = true
			if i+1 < len(seq) {
				b := seq[i+1]
				if rawEdges[a] == nil {
					rawEdges[a] = make(map[string]int)
				}
				rawEdges[a][b]++
			}
		}
	}

	acts := sortedKeys(actSet)
	actIdx := make(map[string]int, len(acts))
	for i, a := range acts {
		actIdx[a] = i
	}

	edges := make(map[string]map[string]int, len(acts))
	for _, a := range acts {
		edges[a] = make(map[string]int)
		maxOut := 0
		for _, cnt := range rawEdges[a] {
			if cnt > maxOut {
				maxOut = cnt
			}
		}
		minKeep := 1
		if noiseThreshold > 0 && maxOut > 0 {
			thresh := int(math.Ceil(noiseThreshold * float64(maxOut)))
			if thresh > minKeep {
				minKeep = thresh
			}
		}
		for b, cnt := range rawEdges[a] {
			if cnt >= minKeep {
				edges[a][b] = cnt
			}
		}
	}

	return &dfgGraph{
		activities: acts,
		actIdx:     actIdx,
		starts:     starts,
		ends:       ends,
		edges:      edges,
		hasEmpty:   hasEmpty,
	}
}

// DiscoverProcessTreeInductive executes the Leemans-Fahland-van der Aalst Inductive Miner on traces,
// recursively decomposing the Directly-Follows Graph via exclusive-choice (xor), sequence (->),
// parallel (and), and structured redo-loop (loop) cuts.
func DiscoverProcessTreeInductive(traces []Trace, opts ...InductiveMinerOptions) (*ProcessTree, error) {
	if len(traces) == 0 {
		return nil, ErrEmptyEventLog
	}
	var cfg InductiveMinerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.NoiseThreshold < 0 {
		cfg.NoiseThreshold = 0
	}
	if cfg.NoiseThreshold >= 1 {
		cfg.NoiseThreshold = 0.99
	}
	if cfg.MaxRecursionDepth <= 0 {
		cfg.MaxRecursionDepth = 64
	}

	var sublog [][]string
	totalEvents := 0
	for _, tr := range traces {
		if len(tr.Events) == 0 {
			continue
		}
		seq := make([]string, 0, len(tr.Events))
		for _, ev := range tr.Events {
			if ev.Activity != "" {
				seq = append(seq, ev.Activity)
				totalEvents++
			}
		}
		if len(seq) > 0 {
			sublog = append(sublog, seq)
		}
	}
	if totalEvents == 0 || len(sublog) == 0 {
		return nil, ErrEmptyEventLog
	}

	tree := mineProcessTreeRecursive(sublog, cfg.NoiseThreshold, 0, cfg.MaxRecursionDepth)
	return normalizeProcessTree(tree), nil
}

func mineProcessTreeRecursive(sublog [][]string, noise float64, depth, maxDepth int) *ProcessTree {
	if len(sublog) == 0 {
		return &ProcessTree{Op: OpTau}
	}
	dfg := buildDFG(sublog, noise)
	if len(dfg.activities) == 0 {
		return &ProcessTree{Op: OpTau}
	}

	// Base case 1: Mix of empty traces \epsilon and non-empty traces -> xor(tau, IM(L_{!=\epsilon}))
	if dfg.hasEmpty {
		nonEmpty := make([][]string, 0, len(sublog))
		for _, seq := range sublog {
			if len(seq) > 0 {
				nonEmpty = append(nonEmpty, seq)
			}
		}
		if len(nonEmpty) == 0 {
			return &ProcessTree{Op: OpTau}
		}
		if depth >= maxDepth {
			return buildFlowerTree(dfg.activities, true)
		}
		return &ProcessTree{
			Op: OpExclusiveChoice,
			Children: []*ProcessTree{
				mineProcessTreeRecursive(nonEmpty, noise, depth+1, maxDepth),
				{Op: OpTau},
			},
		}
	}

	// Base case 2: Single activity {a}
	if len(dfg.activities) == 1 {
		a := dfg.activities[0]
		hasRepeat := dfg.edges[a][a] > 0
		if !hasRepeat {
			for _, seq := range sublog {
				if len(seq) > 1 {
					hasRepeat = true
					break
				}
			}
		}
		if !hasRepeat {
			return &ProcessTree{Op: OpLeaf, Activity: a}
		}
		// Self-loop a+ -> loop(a, tau)
		return &ProcessTree{
			Op: OpRedoLoop,
			Children: []*ProcessTree{
				{Op: OpLeaf, Activity: a},
				{Op: OpTau},
			},
		}
	}

	if depth >= maxDepth {
		return buildFlowerTree(dfg.activities, false)
	}

	// Cut 1: Exclusive Choice (xor) — disconnected components of undirected DFG
	if groups, ok := findExclusiveChoiceCut(dfg); ok {
		children := make([]*ProcessTree, len(groups))
		for i, grp := range groups {
			proj := splitLogExclusiveChoice(sublog, grp)
			children[i] = mineProcessTreeRecursive(proj, noise, depth+1, maxDepth)
		}
		return &ProcessTree{Op: OpExclusiveChoice, Children: children}
	}

	// Cut 2: Sequence (->) — strict topological chain of reachability components
	if groups, ok := findSequenceCut(dfg); ok {
		projLogs := splitLogSequenceDP(sublog, groups)
		children := make([]*ProcessTree, len(groups))
		for i := range groups {
			children[i] = mineProcessTreeRecursive(projLogs[i], noise, depth+1, maxDepth)
		}
		return &ProcessTree{Op: OpSequence, Children: children}
	}

	// Cut 3: Parallel (and) — full bidirectional DFG connectivity across components with Start & End
	if groups, ok := findParallelCut(dfg); ok {
		children := make([]*ProcessTree, len(groups))
		for i, grp := range groups {
			proj := projectLogOntoSet(sublog, grp)
			children[i] = mineProcessTreeRecursive(proj, noise, depth+1, maxDepth)
		}
		return &ProcessTree{Op: OpParallel, Children: children}
	}

	// Cut 4a: Structured Redo-Loop (loop(do, redo_1, ..., redo_m))
	if doSet, redoGroups, ok := findRedoLoopCut(dfg); ok {
		doLog, redoLogs := splitLogRedoLoop(sublog, doSet, redoGroups)
		children := make([]*ProcessTree, 1+len(redoGroups))
		children[0] = mineProcessTreeRecursive(doLog, noise, depth+1, maxDepth)
		for i := range redoGroups {
			children[1+i] = mineProcessTreeRecursive(redoLogs[i], noise, depth+1, maxDepth)
		}
		return &ProcessTree{Op: OpRedoLoop, Children: children}
	}

	// Cut 4b: Tau-Redo Loop (e.g. [A, B, A, B] where End -> Start directly without separate redo activities)
	if doLog, ok := findTauRedoLoopCut(dfg, sublog); ok {
		return &ProcessTree{
			Op: OpRedoLoop,
			Children: []*ProcessTree{
				mineProcessTreeRecursive(doLog, noise, depth+1, maxDepth),
				{Op: OpTau},
			},
		}
	}

	// Fallthrough: Canonical sound Flower model loop(tau, a_1, ..., a_n)
	return buildFlowerTree(dfg.activities, false)
}

func buildFlowerTree(activities []string, allowEmpty bool) *ProcessTree {
	children := make([]*ProcessTree, 1+len(activities))
	children[0] = &ProcessTree{Op: OpTau}
	for i, a := range activities {
		children[1+i] = &ProcessTree{Op: OpLeaf, Activity: a}
	}
	_ = allowEmpty // loop(tau, a_1, ..., a_n) already permits 0 or more executions cleanly
	return &ProcessTree{Op: OpRedoLoop, Children: children}
}

func normalizeProcessTree(pt *ProcessTree) *ProcessTree {
	if pt == nil || pt.Op == OpLeaf || pt.Op == OpTau {
		return pt
	}
	normChildren := make([]*ProcessTree, 0, len(pt.Children))
	for _, ch := range pt.Children {
		nc := normalizeProcessTree(ch)
		// Flatten associative operators ->, xor, and
		if (pt.Op == OpSequence || pt.Op == OpExclusiveChoice || pt.Op == OpParallel) && nc.Op == pt.Op {
			normChildren = append(normChildren, nc.Children...)
		} else {
			normChildren = append(normChildren, nc)
		}
	}
	if len(normChildren) == 1 && (pt.Op == OpSequence || pt.Op == OpExclusiveChoice || pt.Op == OpParallel) {
		return normChildren[0]
	}
	return &ProcessTree{
		Op:       pt.Op,
		Children: normChildren,
	}
}

// --- Inductive Miner Cut Detectors & Log Splitters ---

func findExclusiveChoiceCut(dfg *dfgGraph) ([]map[string]bool, bool) {
	n := len(dfg.activities)
	visited := make([]bool, n)
	var comps []map[string]bool

	for i := 0; i < n; i++ {
		if visited[i] {
			continue
		}
		comp := make(map[string]bool)
		queue := []int{i}
		visited[i] = true
		for len(queue) > 0 {
			uIdx := queue[0]
			queue = queue[1:]
			u := dfg.activities[uIdx]
			comp[u] = true
			for j, v := range dfg.activities {
				if visited[j] {
					continue
				}
				if dfg.edges[u][v] > 0 || dfg.edges[v][u] > 0 {
					visited[j] = true
					queue = append(queue, j)
				}
			}
		}
		comps = append(comps, comp)
	}
	if len(comps) < 2 {
		return nil, false
	}
	return comps, true
}

func splitLogExclusiveChoice(sublog [][]string, group map[string]bool) [][]string {
	var out [][]string
	for _, seq := range sublog {
		// Assign trace to the group containing the majority of its events (exact partition on clean logs).
		var filtered []string
		for _, a := range seq {
			if group[a] {
				filtered = append(filtered, a)
			}
		}
		if len(filtered)*2 >= len(seq) && len(filtered) > 0 {
			out = append(out, filtered)
		}
	}
	return out
}

func computeDFGReachability(dfg *dfgGraph) [][]bool {
	n := len(dfg.activities)
	reach := make([][]bool, n)
	for i := 0; i < n; i++ {
		reach[i] = make([]bool, n)
		u := dfg.activities[i]
		for v, cnt := range dfg.edges[u] {
			if cnt > 0 {
				reach[i][dfg.actIdx[v]] = true
			}
		}
	}
	// Floyd-Warshall transitive closure
	for k := 0; k < n; k++ {
		for i := 0; i < n; i++ {
			if !reach[i][k] {
				continue
			}
			for j := 0; j < n; j++ {
				if reach[k][j] {
					reach[i][j] = true
				}
			}
		}
	}
	return reach
}

func findSequenceCut(dfg *dfgGraph) ([]map[string]bool, bool) {
	n := len(dfg.activities)
	reach := computeDFGReachability(dfg)

	// Start with singleton blocks; iteratively merge any two blocks A, B that do NOT satisfy
	// strict one-way reachability (\forall u in A, v in B: u ~> v && !(v ~> u)) or vice versa.
	blocks := make([][]int, n)
	for i := 0; i < n; i++ {
		blocks[i] = []int{i}
	}

	strictOrder := func(b1, b2 []int) bool {
		for _, u := range b1 {
			for _, v := range b2 {
				if !reach[u][v] || reach[v][u] {
					return false
				}
			}
		}
		return true
	}

	merged := true
	for merged && len(blocks) > 1 {
		merged = false
		for i := 0; i < len(blocks) && !merged; i++ {
			for j := i + 1; j < len(blocks); j++ {
				if !strictOrder(blocks[i], blocks[j]) && !strictOrder(blocks[j], blocks[i]) {
					blocks[i] = append(blocks[i], blocks[j]...)
					blocks = append(blocks[:j], blocks[j+1:]...)
					merged = true
					break
				}
			}
		}
	}

	if len(blocks) < 2 {
		return nil, false
	}

	// Sort blocks topologically by strictOrder.
	sort.Slice(blocks, func(i, j int) bool {
		return strictOrder(blocks[i], blocks[j])
	})
	for i := 0; i < len(blocks); i++ {
		for j := i + 1; j < len(blocks); j++ {
			if !strictOrder(blocks[i], blocks[j]) {
				return nil, false
			}
		}
	}

	out := make([]map[string]bool, len(blocks))
	for i, blk := range blocks {
		m := make(map[string]bool, len(blk))
		for _, idx := range blk {
			m[dfg.activities[idx]] = true
		}
		out[i] = m
	}
	return out, true
}

// splitLogSequenceDP splits each trace optimally across ordered sequence blocks \Sigma_0 .. \Sigma_{k-1}
// via dynamic programming (preserving empty sub-traces \epsilon when a sequence block is skipped!).
func splitLogSequenceDP(sublog [][]string, groups []map[string]bool) [][][]string {
	k := len(groups)
	out := make([][][]string, k)
	for _, seq := range sublog {
		m := len(seq)
		// dp[g][pos] = max matching events when placing blocks 0..g over prefix seq[:pos]
		dp := make([][]int, k)
		splitAt := make([][]int, k)
		for g := 0; g < k; g++ {
			dp[g] = make([]int, m+1)
			splitAt[g] = make([]int, m+1)
		}

		// Prefix match counts for each group
		pref := make([][]int, k)
		for g := 0; g < k; g++ {
			pref[g] = make([]int, m+1)
			for p := 0; p < m; p++ {
				add := 0
				if groups[g][seq[p]] {
					add = 1
				}
				pref[g][p+1] = pref[g][p] + add
			}
		}

		for pos := 0; pos <= m; pos++ {
			dp[0][pos] = pref[0][pos]
			splitAt[0][pos] = 0
		}
		for g := 1; g < k; g++ {
			for pos := 0; pos <= m; pos++ {
				bestVal := -1
				bestPrev := 0
				for prev := 0; prev <= pos; prev++ {
					cand := dp[g-1][prev] + (pref[g][pos] - pref[g][prev])
					if cand > bestVal {
						bestVal = cand
						bestPrev = prev
					}
				}
				dp[g][pos] = bestVal
				splitAt[g][pos] = bestPrev
			}
		}

		// Reconstruct cut boundaries b[0]=0 <= b[1] <= ... <= b[k]=m
		bounds := make([]int, k+1)
		bounds[k] = m
		for g := k - 1; g >= 1; g-- {
			bounds[g] = splitAt[g][bounds[g+1]]
		}
		bounds[0] = 0

		for g := 0; g < k; g++ {
			var seg []string
			for p := bounds[g]; p < bounds[g+1]; p++ {
				if groups[g][seq[p]] {
					seg = append(seg, seq[p])
				}
			}
			out[g] = append(out[g], seg)
		}
	}
	return out
}

func findParallelCut(dfg *dfgGraph) ([]map[string]bool, bool) {
	n := len(dfg.activities)
	// Activities u != v must share a parallel block if they do NOT have bidirectional DFG edges.
	parent := make([]int, n)
	for i := 0; i < n; i++ {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra < rb {
			parent[rb] = ra
		} else if rb < ra {
			parent[ra] = rb
		}
	}

	for i := 0; i < n; i++ {
		u := dfg.activities[i]
		for j := i + 1; j < n; j++ {
			v := dfg.activities[j]
			if dfg.edges[u][v] == 0 || dfg.edges[v][u] == 0 {
				union(i, j)
			}
		}
	}

	compMap := make(map[int][]int)
	for i := 0; i < n; i++ {
		r := find(i)
		compMap[r] = append(compMap[r], i)
	}
	if len(compMap) < 2 {
		return nil, false
	}

	var roots []int
	for r := range compMap {
		roots = append(roots, r)
	}
	sort.Ints(roots)
	blocks := make([][]int, 0, len(roots))
	for _, r := range roots {
		blocks = append(blocks, compMap[r])
	}

	hasStartAndEnd := func(blk []int) bool {
		hasS, hasE := false, false
		for _, idx := range blk {
			a := dfg.activities[idx]
			if dfg.starts[a] > 0 {
				hasS = true
			}
			if dfg.ends[a] > 0 {
				hasE = true
			}
		}
		return hasS && hasE
	}

	// Merge any block lacking Start or End into an adjacent block.
	changed := true
	for changed && len(blocks) > 1 {
		changed = false
		for i := range blocks {
			if !hasStartAndEnd(blocks[i]) {
				target := 0
				if i == 0 {
					target = 1
				}
				blocks[target] = append(blocks[target], blocks[i]...)
				blocks = append(blocks[:i], blocks[i+1:]...)
				changed = true
				break
			}
		}
	}

	if len(blocks) < 2 {
		return nil, false
	}
	for _, blk := range blocks {
		if !hasStartAndEnd(blk) {
			return nil, false
		}
	}

	out := make([]map[string]bool, len(blocks))
	for i, blk := range blocks {
		m := make(map[string]bool, len(blk))
		for _, idx := range blk {
			m[dfg.activities[idx]] = true
		}
		out[i] = m
	}
	return out, true
}

func projectLogOntoSet(sublog [][]string, group map[string]bool) [][]string {
	out := make([][]string, 0, len(sublog))
	for _, seq := range sublog {
		var proj []string
		for _, a := range seq {
			if group[a] {
				proj = append(proj, a)
			}
		}
		out = append(out, proj)
	}
	return out
}

func findRedoLoopCut(dfg *dfgGraph) (map[string]bool, []map[string]bool, bool) {
	doSet := make(map[string]bool)
	for a, cnt := range dfg.starts {
		if cnt > 0 {
			doSet[a] = true
		}
	}
	for a, cnt := range dfg.ends {
		if cnt > 0 {
			doSet[a] = true
		}
	}
	if len(doSet) == 0 || len(doSet) == len(dfg.activities) {
		return nil, nil, false
	}

	// Iteratively absorb into doSet any external connected component violating structured redo boundaries:
	//  - Edges from doSet into redoComp may originate ONLY from dfg.ends
	//  - Edges from redoComp into doSet may target ONLY dfg.starts
	for {
		var rem []string
		for _, a := range dfg.activities {
			if !doSet[a] {
				rem = append(rem, a)
			}
		}
		if len(rem) == 0 {
			return nil, nil, false
		}

		// Connected components of undirected DFG restricted to rem
		visited := make(map[string]bool, len(rem))
		var redoComps []map[string]bool
		for _, r := range rem {
			if visited[r] {
				continue
			}
			comp := make(map[string]bool)
			q := []string{r}
			visited[r] = true
			for len(q) > 0 {
				u := q[0]
				q = q[1:]
				comp[u] = true
				for _, v := range rem {
					if !visited[v] && (dfg.edges[u][v] > 0 || dfg.edges[v][u] > 0) {
						visited[v] = true
						q = append(q, v)
					}
				}
			}
			redoComps = append(redoComps, comp)
		}

		absorbed := false
		for _, comp := range redoComps {
			valid := true
			hasEntry := false
			hasExit := false
			for u := range doSet {
				for v := range comp {
					if dfg.edges[u][v] > 0 {
						hasEntry = true
						if dfg.ends[u] == 0 {
							valid = false
						}
					}
					if dfg.edges[v][u] > 0 {
						hasExit = true
						if dfg.starts[u] == 0 {
							valid = false
						}
					}
				}
			}
			if !valid || !hasEntry || !hasExit {
				for v := range comp {
					doSet[v] = true
				}
				absorbed = true
			}
		}
		if !absorbed {
			return doSet, redoComps, len(redoComps) >= 1
		}
	}
}

func splitLogRedoLoop(sublog [][]string, doSet map[string]bool, redoGroups []map[string]bool) ([][]string, [][][]string) {
	var doLog [][]string
	redoLogs := make([][][]string, len(redoGroups))

	groupOf := func(a string) int {
		if doSet[a] {
			return 0
		}
		for i, rg := range redoGroups {
			if rg[a] {
				return i + 1
			}
		}
		return 0
	}

	for _, seq := range sublog {
		if len(seq) == 0 {
			continue
		}
		curGrp := groupOf(seq[0])
		curSeg := []string{seq[0]}
		for i := 1; i < len(seq); i++ {
			g := groupOf(seq[i])
			if g == curGrp {
				curSeg = append(curSeg, seq[i])
			} else {
				if curGrp == 0 {
					doLog = append(doLog, curSeg)
				} else {
					redoLogs[curGrp-1] = append(redoLogs[curGrp-1], curSeg)
				}
				curGrp = g
				curSeg = []string{seq[i]}
			}
		}
		if curGrp == 0 {
			doLog = append(doLog, curSeg)
		} else {
			redoLogs[curGrp-1] = append(redoLogs[curGrp-1], curSeg)
		}
	}
	return doLog, redoLogs
}

func findTauRedoLoopCut(dfg *dfgGraph, sublog [][]string) ([][]string, bool) {
	// Detects direct End -> Start loop without explicit redo activity (e.g. [A, B, A, B]).
	for s, cnt := range dfg.starts {
		if cnt > 0 && dfg.ends[s] > 0 {
			return nil, false
		}
	}
	hasLoopBack := false
	for e, eCnt := range dfg.ends {
		if eCnt == 0 {
			continue
		}
		for s, sCnt := range dfg.starts {
			if sCnt == 0 {
				continue
			}
			if dfg.edges[e][s] > 0 {
				hasLoopBack = true
			}
		}
	}
	if !hasLoopBack {
		return nil, false
	}

	var doLog [][]string
	splitOccurred := false
	for _, seq := range sublog {
		if len(seq) == 0 {
			continue
		}
		cur := []string{seq[0]}
		for i := 1; i < len(seq); i++ {
			prev := seq[i-1]
			next := seq[i]
			if dfg.ends[prev] > 0 && dfg.starts[next] > 0 && dfg.edges[prev][next] > 0 {
				doLog = append(doLog, cur)
				cur = []string{next}
				splitOccurred = true
			} else {
				cur = append(cur, next)
			}
		}
		doLog = append(doLog, cur)
	}
	if !splitOccurred {
		return nil, false
	}
	return doLog, true
}

// --- Sound Petri Workflow Net Translation & State-Space Soundness Verifier ---

// PetriPlace represents a place in a PetriWorkflowNet.
type PetriPlace struct {
	ID string `json:"id"`
}

// PetriTransition represents a visible or silent (\tau) transition in a PetriWorkflowNet.
type PetriTransition struct {
	ID       string   `json:"id"`
	Label    string   `json:"label,omitempty"`
	IsSilent bool     `json:"is_silent"`
	Inputs   []string `json:"inputs"`
	Outputs  []string `json:"outputs"`
}

// PetriWorkflowNet represents a block-structured Petri Workflow Net (P, T, F, SourcePlace, SinkPlace)
// with a unique source place (empty preset) and unique sink place (empty postset).
type PetriWorkflowNet struct {
	Places      []PetriPlace      `json:"places"`
	Transitions []PetriTransition `json:"transitions"`
	SourcePlace string            `json:"source_place"`
	SinkPlace   string            `json:"sink_place"`
	Activities  []string          `json:"activities"`
}

// SoundnessReport summarizes exhaustive state-space soundness and deadlock-freedom verification
// of a PetriWorkflowNet starting from [SourcePlace].
type SoundnessReport struct {
	ReachableMarkingsCount   int  `json:"reachable_markings_count"`
	SourceHasEmptyPreset     bool `json:"source_has_empty_preset"`
	SinkHasEmptyPostset      bool `json:"sink_has_empty_postset"`
	OneSafeBounded           bool `json:"one_safe_bounded"`
	DeadlockFree             bool `json:"deadlock_free"`
	OptionToCompleteVerified bool `json:"option_to_complete_verified"`
	ProperCompletionVerified bool `json:"proper_completion_verified"`
	AllVisibleTransitionsLive bool `json:"all_visible_transitions_live"`
	IsSound                  bool `json:"is_sound"`
}

type wfBuilder struct {
	nextPlace int
	nextTrans int
	places    []string
	trans     []PetriTransition
	actSet    map[string]bool
}

func (b *wfBuilder) newPlace(prefix string) string {
	b.nextPlace++
	id := fmt.Sprintf("%s_%d", prefix, b.nextPlace)
	b.places = append(b.places, id)
	return id
}

func (b *wfBuilder) addVisible(label string, ins, outs []string) {
	b.nextTrans++
	b.actSet[label] = true
	b.trans = append(b.trans, PetriTransition{
		ID:       fmt.Sprintf("t_%d_%s", b.nextTrans, label),
		Label:    label,
		IsSilent: false,
		Inputs:   ins,
		Outputs:  outs,
	})
}

func (b *wfBuilder) addTau(tag string, ins, outs []string) {
	b.nextTrans++
	b.trans = append(b.trans, PetriTransition{
		ID:       fmt.Sprintf("tau_%d_%s", b.nextTrans, tag),
		Label:    "",
		IsSilent: true,
		Inputs:   ins,
		Outputs:  outs,
	})
}

func (b *wfBuilder) buildSubtree(pt *ProcessTree, src, snk string) error {
	if pt == nil {
		return ErrNilProcessTree
	}
	switch pt.Op {
	case OpLeaf:
		if pt.Activity == "" {
			return fmt.Errorf("%w: leaf with empty activity", ErrInvalidProcessTree)
		}
		b.addVisible(pt.Activity, []string{src}, []string{snk})
		return nil

	case OpTau:
		b.addTau("silent", []string{src}, []string{snk})
		return nil

	case OpSequence:
		if len(pt.Children) == 0 {
			return fmt.Errorf("%w: sequence operator with 0 children", ErrInvalidProcessTree)
		}
		curIn := src
		for i, ch := range pt.Children {
			curOut := snk
			if i+1 < len(pt.Children) {
				curOut = b.newPlace("p_seq")
			}
			if err := b.buildSubtree(ch, curIn, curOut); err != nil {
				return err
			}
			curIn = curOut
		}
		return nil

	case OpExclusiveChoice:
		if len(pt.Children) == 0 {
			return fmt.Errorf("%w: xor operator with 0 children", ErrInvalidProcessTree)
		}
		// Because every subtree strictly preserves empty preset on src and empty postset on snk,
		// sharing (src, snk) across XOR branches is 100% free of cross-branch interference!
		for _, ch := range pt.Children {
			if err := b.buildSubtree(ch, src, snk); err != nil {
				return err
			}
		}
		return nil

	case OpParallel:
		if len(pt.Children) == 0 {
			return fmt.Errorf("%w: parallel operator with 0 children", ErrInvalidProcessTree)
		}
		branchIns := make([]string, len(pt.Children))
		branchOuts := make([]string, len(pt.Children))
		for i, ch := range pt.Children {
			branchIns[i] = b.newPlace("p_and_in")
			branchOuts[i] = b.newPlace("p_and_out")
			if err := b.buildSubtree(ch, branchIns[i], branchOuts[i]); err != nil {
				return err
			}
		}
		b.addTau("and_split", []string{src}, branchIns)
		b.addTau("and_join", branchOuts, []string{snk})
		return nil

	case OpRedoLoop:
		if len(pt.Children) < 2 {
			return fmt.Errorf("%w: loop operator requires >= 2 children (do + redo)", ErrInvalidProcessTree)
		}
		pLoopEntry := b.newPlace("p_loop_in")
		pLoopExit := b.newPlace("p_loop_mid")
		b.addTau("loop_enter", []string{src}, []string{pLoopEntry})
		if err := b.buildSubtree(pt.Children[0], pLoopEntry, pLoopExit); err != nil {
			return err
		}
		for _, redoChild := range pt.Children[1:] {
			if err := b.buildSubtree(redoChild, pLoopExit, pLoopEntry); err != nil {
				return err
			}
		}
		b.addTau("loop_exit", []string{pLoopExit}, []string{snk})
		return nil

	default:
		return fmt.Errorf("%w: unknown operator %q", ErrInvalidProcessTree, pt.Op)
	}
}

// ProcessTreeToWorkflowNet translates a block-structured ProcessTree into an explicit,
// 1-safe, sound, deadlock-free PetriWorkflowNet.
func ProcessTreeToWorkflowNet(tree *ProcessTree) (*PetriWorkflowNet, error) {
	if tree == nil {
		return nil, ErrNilProcessTree
	}
	b := &wfBuilder{actSet: make(map[string]bool)}
	src := b.newPlace("i_source")
	snk := b.newPlace("o_sink")
	if err := b.buildSubtree(tree, src, snk); err != nil {
		return nil, err
	}
	places := make([]PetriPlace, len(b.places))
	for i, pid := range b.places {
		places[i] = PetriPlace{ID: pid}
	}
	return &PetriWorkflowNet{
		Places:      places,
		Transitions: b.trans,
		SourcePlace: src,
		SinkPlace:   snk,
		Activities:  sortedKeys(b.actSet),
	}, nil
}

type indexedPetriNet struct {
	numPlaces  int
	placeIdx   map[string]int
	srcIdx     int
	snkIdx     int
	transIn    [][]int
	transOut   [][]int
	trans      []PetriTransition
}

func indexPetriNet(net *PetriWorkflowNet) (*indexedPetriNet, error) {
	if net == nil || len(net.Places) == 0 {
		return nil, ErrNilPetriWorkflowNet
	}
	pIdx := make(map[string]int, len(net.Places))
	for i, p := range net.Places {
		pIdx[p.ID] = i
	}
	srcIdx, okS := pIdx[net.SourcePlace]
	snkIdx, okT := pIdx[net.SinkPlace]
	if !okS || !okT {
		return nil, fmt.Errorf("%w: missing source or sink place", ErrNilPetriWorkflowNet)
	}
	inIdx := make([][]int, len(net.Transitions))
	outIdx := make([][]int, len(net.Transitions))
	for ti, tr := range net.Transitions {
		inIdx[ti] = make([]int, len(tr.Inputs))
		for k, pid := range tr.Inputs {
			idx, ok := pIdx[pid]
			if !ok {
				return nil, fmt.Errorf("%w: transition %q references unknown input place %q", ErrNilPetriWorkflowNet, tr.ID, pid)
			}
			inIdx[ti][k] = idx
		}
		outIdx[ti] = make([]int, len(tr.Outputs))
		for k, pid := range tr.Outputs {
			idx, ok := pIdx[pid]
			if !ok {
				return nil, fmt.Errorf("%w: transition %q references unknown output place %q", ErrNilPetriWorkflowNet, tr.ID, pid)
			}
			outIdx[ti][k] = idx
		}
	}
	return &indexedPetriNet{
		numPlaces: len(net.Places),
		placeIdx:  pIdx,
		srcIdx:    srcIdx,
		snkIdx:    snkIdx,
		transIn:   inIdx,
		transOut:  outIdx,
		trans:     net.Transitions,
	}, nil
}

func encodeMarking(m []uint8) string {
	return string(m)
}

func isTransEnabled(m []uint8, inputs []int) bool {
	for _, p := range inputs {
		if m[p] == 0 {
			return false
		}
	}
	return true
}

func fireTrans(m []uint8, inputs, outputs []int) []uint8 {
	next := make([]uint8, len(m))
	copy(next, m)
	for _, p := range inputs {
		next[p]--
	}
	for _, p := range outputs {
		next[p]++
	}
	return next
}

// VerifyWorkflowNetSoundness performs exhaustive reachability-graph exploration from [SourcePlace]
// to machine-check Van der Aalst Workflow-Net Soundness:
//  1. 1-Safeness / boundedness across all reachable markings
//  2. Deadlock-freedom & Option to Complete ([SinkPlace] reachable from EVERY reachable marking)
//  3. Proper Completion (whenever SinkPlace has >= 1 token, all other places have 0 tokens and SinkPlace == 1)
//  4. Absence of dead visible transitions.
func VerifyWorkflowNetSoundness(net *PetriWorkflowNet) (*SoundnessReport, error) {
	ipn, err := indexPetriNet(net)
	if err != nil {
		return nil, err
	}

	srcEmptyPreset := true
	snkEmptyPostset := true
	for ti := range ipn.trans {
		for _, outP := range ipn.transOut[ti] {
			if outP == ipn.srcIdx {
				srcEmptyPreset = false
			}
		}
		for _, inP := range ipn.transIn[ti] {
			if inP == ipn.snkIdx {
				snkEmptyPostset = false
			}
		}
	}

	initM := make([]uint8, ipn.numPlaces)
	initM[ipn.srcIdx] = 1
	sinkM := make([]uint8, ipn.numPlaces)
	sinkM[ipn.snkIdx] = 1
	sinkKey := encodeMarking(sinkM)

	const maxMarkings = 20000
	markings := [][]uint8{initM}
	keyToID := map[string]int{encodeMarking(initM): 0}
	revAdj := make(map[int][]int)
	transFired := make([]bool, len(ipn.trans))

	oneSafe := true
	deadlockFree := true
	properCompletion := true

	for head := 0; head < len(markings); head++ {
		cur := markings[head]
		curKey := encodeMarking(cur)

		for p, tok := range cur {
			if tok > 1 {
				oneSafe = false
			}
			if cur[ipn.snkIdx] > 0 && p != ipn.snkIdx && tok > 0 {
				properCompletion = false
			}
		}
		if cur[ipn.snkIdx] > 1 {
			properCompletion = false
		}

		anyEnabled := false
		for ti := range ipn.trans {
			if !isTransEnabled(cur, ipn.transIn[ti]) {
				continue
			}
			anyEnabled = true
			transFired[ti] = true
			if !oneSafe {
				continue
			}
			nxt := fireTrans(cur, ipn.transIn[ti], ipn.transOut[ti])
			for _, tok := range nxt {
				if tok > 2 {
					oneSafe = false
				}
			}
			nxtKey := encodeMarking(nxt)
			nxtID, seen := keyToID[nxtKey]
			if !seen {
				if len(markings) >= maxMarkings {
					return nil, fmt.Errorf("processmine: state space exceeded %d markings", maxMarkings)
				}
				nxtID = len(markings)
				keyToID[nxtKey] = nxtID
				markings = append(markings, nxt)
			}
			revAdj[nxtID] = append(revAdj[nxtID], head)
		}

		if !anyEnabled && curKey != sinkKey {
			deadlockFree = false
		}
	}

	// Backward BFS from sinkID to verify Option-to-Complete from EVERY reachable marking!
	sinkID, sinkReached := keyToID[sinkKey]
	canReachSink := make([]bool, len(markings))
	if sinkReached {
		canReachSink[sinkID] = true
		bq := []int{sinkID}
		for len(bq) > 0 {
			u := bq[0]
			bq = bq[1:]
			for _, prev := range revAdj[u] {
				if !canReachSink[prev] {
					canReachSink[prev] = true
					bq = append(bq, prev)
				}
			}
		}
	}

	optionToComplete := sinkReached
	for id := range markings {
		if !canReachSink[id] {
			optionToComplete = false
			break
		}
	}

	allVisLive := true
	for ti, tr := range ipn.trans {
		if !tr.IsSilent && !transFired[ti] {
			allVisLive = false
			break
		}
	}

	isSound := srcEmptyPreset && snkEmptyPostset && oneSafe && deadlockFree &&
		optionToComplete && properCompletion && allVisLive

	return &SoundnessReport{
		ReachableMarkingsCount:    len(markings),
		SourceHasEmptyPreset:      srcEmptyPreset,
		SinkHasEmptyPostset:       snkEmptyPostset,
		OneSafeBounded:            oneSafe,
		DeadlockFree:              deadlockFree,
		OptionToCompleteVerified:  optionToComplete,
		ProperCompletionVerified:  properCompletion,
		AllVisibleTransitionsLive: allVisLive,
		IsSound:                   isSound,
	}, nil
}

// ============================================================================
// 2. A*-Optimal Trace-to-Model Alignment, Fitness, Precision & SLA Diagnostics
// ============================================================================

// AlignmentMoveKind classifies a step in a synchronous-product trace-to-model alignment.
type AlignmentMoveKind string

const (
	// MoveSync indicates simultaneous execution of log event a and enabled visible transition t(a) (cost 0).
	MoveSync AlignmentMoveKind = "SYNC"
	// MoveLog indicates a trace event a occurred in the log without firing in the model (LOG_MOVE, cost >= 1).
	MoveLog AlignmentMoveKind = "LOG_MOVE"
	// MoveModel indicates a model transition fired without consuming a trace event (MODEL_MOVE: cost 0 for tau, >= 1 for visible).
	MoveModel AlignmentMoveKind = "MODEL_MOVE"
)

// AlignmentMove represents a single move (log, model) in an optimal trace alignment.
type AlignmentMove struct {
	Kind          AlignmentMoveKind `json:"kind"`
	LogActivity   string            `json:"log_activity,omitempty"`
	ModelActivity string            `json:"model_activity,omitempty"`
	TransitionID  string            `json:"transition_id,omitempty"`
	IsSilent      bool              `json:"is_silent,omitempty"`
	Cost          int               `json:"cost"`
	TimestampMs   int64             `json:"timestamp_ms,omitempty"`
}

// AlignmentCostConfig customizes per-activity LOG_MOVE and visible MODEL_MOVE costs (default 1)
// and optional disablement of heuristic (UseZeroHeuristic=true runs uniform-cost Dijkstra for cross-checking).
type AlignmentCostConfig struct {
	DefaultLogMoveCost   int            `json:"default_log_move_cost"`
	DefaultModelMoveCost int            `json:"default_model_move_cost"`
	LogMoveCosts         map[string]int `json:"log_move_costs,omitempty"`
	ModelMoveCosts       map[string]int `json:"model_move_costs,omitempty"`
	UseZeroHeuristic     bool           `json:"use_zero_heuristic,omitempty"`
}

func (c AlignmentCostConfig) logCost(act string) int {
	if c.LogMoveCosts != nil {
		if v, ok := c.LogMoveCosts[act]; ok && v > 0 {
			return v
		}
	}
	if c.DefaultLogMoveCost > 0 {
		return c.DefaultLogMoveCost
	}
	return 1
}

func (c AlignmentCostConfig) modelCost(act string) int {
	if c.ModelMoveCosts != nil {
		if v, ok := c.ModelMoveCosts[act]; ok && v > 0 {
			return v
		}
	}
	if c.DefaultModelMoveCost > 0 {
		return c.DefaultModelMoveCost
	}
	return 1
}

// TraceAlignment holds the minimum-cost A* alignment of a single Trace against a PetriWorkflowNet.
type TraceAlignment struct {
	CaseID          string          `json:"case_id"`
	OptimalCost     int             `json:"optimal_cost"`
	ReferenceCost   int             `json:"reference_cost"`
	Fitness         float64         `json:"fitness"`
	SyncMoves       int             `json:"sync_moves"`
	LogMoves        int             `json:"log_moves"`
	VisibleModelMoves int           `json:"visible_model_moves"`
	SilentModelMoves  int           `json:"silent_model_moves"`
	ExpandedStates  int             `json:"expanded_states"`
	Moves           []AlignmentMove `json:"moves"`
}

type netReachGraph struct {
	ipn               *indexedPetriNet
	markings          [][]uint8
	keyToID           map[string]int
	sinkID            int
	outEdges          [][]netEdge
	reachableActs     []map[string]bool // markingID -> visible labels reachable along paths to sink
	minEmptyModelCost []int             // markingID -> min visible model-move cost to reach sink with no free log activities
}

type netEdge struct {
	toID    int
	transID int
}

func buildNetReachGraph(net *PetriWorkflowNet, cfg AlignmentCostConfig) (*netReachGraph, error) {
	ipn, err := indexPetriNet(net)
	if err != nil {
		return nil, err
	}
	initM := make([]uint8, ipn.numPlaces)
	initM[ipn.srcIdx] = 1
	sinkM := make([]uint8, ipn.numPlaces)
	sinkM[ipn.snkIdx] = 1
	sinkKey := encodeMarking(sinkM)

	const maxStates = 20000
	markings := [][]uint8{initM}
	keyToID := map[string]int{encodeMarking(initM): 0}
	outEdges := [][]netEdge{{}}

	for head := 0; head < len(markings); head++ {
		cur := markings[head]
		for ti := range ipn.trans {
			if !isTransEnabled(cur, ipn.transIn[ti]) {
				continue
			}
			nxt := fireTrans(cur, ipn.transIn[ti], ipn.transOut[ti])
			// Bound token accumulation per place for general nets
			exceeded := false
			for _, tok := range nxt {
				if tok > 3 {
					exceeded = true
					break
				}
			}
			if exceeded {
				continue
			}
			k := encodeMarking(nxt)
			nxtID, ok := keyToID[k]
			if !ok {
				if len(markings) >= maxStates {
					break
				}
				nxtID = len(markings)
				keyToID[k] = nxtID
				markings = append(markings, nxt)
				outEdges = append(outEdges, nil)
			}
			outEdges[head] = append(outEdges[head], netEdge{toID: nxtID, transID: ti})
		}
	}

	sinkID, ok := keyToID[sinkKey]
	if !ok {
		return nil, ErrUnreachableSinkAlignment
	}

	// Build reverse edges to precompute:
	//  1. minEmptyModelCost[m]: shortest visible-move cost from m to sinkID
	//  2. reachableActs[m]: all visible activities fireable from m along valid markings
	numM := len(markings)
	revEdges := make([][]netEdge, numM)
	for u := 0; u < numM; u++ {
		for _, e := range outEdges[u] {
			revEdges[e.toID] = append(revEdges[e.toID], netEdge{toID: u, transID: e.transID})
		}
	}

	const infCost = 1 << 29
	minEmpty := make([]int, numM)
	for i := range minEmpty {
		minEmpty[i] = infCost
	}
	minEmpty[sinkID] = 0
	// Bellman-Ford / relaxation on small reachability graph
	changed := true
	for changed {
		changed = false
		for u := 0; u < numM; u++ {
			for _, e := range outEdges[u] {
				if minEmpty[e.toID] >= infCost {
					continue
				}
				tr := ipn.trans[e.transID]
				stepCost := 0
				if !tr.IsSilent {
					stepCost = cfg.modelCost(tr.Label)
				}
				if minEmpty[e.toID]+stepCost < minEmpty[u] {
					minEmpty[u] = minEmpty[e.toID] + stepCost
					changed = true
				}
			}
		}
	}

	reachActs := make([]map[string]bool, numM)
	for i := 0; i < numM; i++ {
		reachActs[i] = make(map[string]bool)
	}
	actChanged := true
	for actChanged {
		actChanged = false
		for u := 0; u < numM; u++ {
			for _, e := range outEdges[u] {
				if minEmpty[e.toID] >= infCost {
					continue
				}
				tr := ipn.trans[e.transID]
				if !tr.IsSilent && !reachActs[u][tr.Label] {
					reachActs[u][tr.Label] = true
					actChanged = true
				}
				for act := range reachActs[e.toID] {
					if !reachActs[u][act] {
						reachActs[u][act] = true
						actChanged = true
					}
				}
			}
		}
	}

	return &netReachGraph{
		ipn:               ipn,
		markings:          markings,
		keyToID:           keyToID,
		sinkID:            sinkID,
		outEdges:          outEdges,
		reachableActs:     reachActs,
		minEmptyModelCost: minEmpty,
	}, nil
}

// computeAdmissibleHeuristic computes a strictly admissible lower bound h(traceIdx, markingID) <= h*(traceIdx, markingID):
//  1. hLog: every remaining log event whose activity CANNOT fire anywhere from markingID to sink MUST be a LOG_MOVE!
//  2. hModel: shortest path from markingID to sink where tau and any visible transition present in trace[traceIdx:]
//     cost 0, while visible transitions absent from trace[traceIdx:] MUST be MODEL_MOVEs!
//
// Since LOG_MOVEs and MODEL_MOVEs are strictly disjoint alignment steps, hLog + hModel never overestimates!
func (rg *netReachGraph) computeAdmissibleHeuristic(
	events []TraceEvent,
	traceIdx int,
	markingID int,
	cfg AlignmentCostConfig,
	suffixModelCache map[int][]int,
) int {
	if cfg.UseZeroHeuristic {
		return 0
	}
	const infCost = 1 << 29
	if rg.minEmptyModelCost[markingID] >= infCost {
		return infCost
	}

	// 1. Disjoint LOG_MOVE lower bound from unreachable remaining activities
	hLog := 0
	reach := rg.reachableActs[markingID]
	for k := traceIdx; k < len(events); k++ {
		act := events[k].Activity
		if !reach[act] {
			hLog += cfg.logCost(act)
		}
	}

	// 2. Disjoint MODEL_MOVE lower bound cached per trace suffix index traceIdx
	distTable, ok := suffixModelCache[traceIdx]
	if !ok {
		avail := make(map[string]bool, len(events)-traceIdx)
		for k := traceIdx; k < len(events); k++ {
			avail[events[k].Activity] = true
		}
		numM := len(rg.markings)
		distTable = make([]int, numM)
		for i := range distTable {
			distTable[i] = infCost
		}
		distTable[rg.sinkID] = 0
		// 0-1 / small-integer Dijkstra backward or relaxation to sinkID
		changed := true
		for changed {
			changed = false
			for u := 0; u < numM; u++ {
				for _, e := range rg.outEdges[u] {
					if distTable[e.toID] >= infCost {
						continue
					}
					tr := rg.ipn.trans[e.transID]
					step := 0
					if !tr.IsSilent && !avail[tr.Label] {
						step = cfg.modelCost(tr.Label)
					}
					if distTable[e.toID]+step < distTable[u] {
						distTable[u] = distTable[e.toID] + step
						changed = true
					}
				}
			}
		}
		suffixModelCache[traceIdx] = distTable
	}

	return hLog + distTable[markingID]
}

type astarNode struct {
	stateKey  [2]int // [traceIdx, markingID]
	g         int
	f         int
	tauSteps  int
	parentIdx int
	move      AlignmentMove
	seq       int
}

type astarHeap []astarNode

func (h astarHeap) Len() int { return len(h) }
func (h astarHeap) Less(i, j int) bool {
	if h[i].f != h[j].f {
		return h[i].f < h[j].f
	}
	if h[i].g != h[j].g {
		return h[i].g < h[j].g
	}
	if h[i].stateKey[0] != h[j].stateKey[0] {
		return h[i].stateKey[0] > h[j].stateKey[0] // prefer SYNC progress
	}
	if h[i].tauSteps != h[j].tauSteps {
		return h[i].tauSteps < h[j].tauSteps
	}
	return h[i].seq < h[j].seq
}
func (h astarHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *astarHeap) Push(x interface{}) { *h = append(*h, x.(astarNode)) }
func (h *astarHeap) Pop() interface{} {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// AlignTraceAStar computes a minimum-cost optimal alignment between trace and net using A* search
// over the synchronous product net with an admissible marking-reachability heuristic.
func AlignTraceAStar(net *PetriWorkflowNet, trace Trace, opts ...AlignmentCostConfig) (*TraceAlignment, error) {
	var cfg AlignmentCostConfig
	if len(opts) > 0 {
		cfg = opts[0]
	}
	rg, err := buildNetReachGraph(net, cfg)
	if err != nil {
		return nil, err
	}
	return alignTraceWithReachGraph(rg, trace, cfg)
}

func alignTraceWithReachGraph(rg *netReachGraph, trace Trace, cfg AlignmentCostConfig) (*TraceAlignment, error) {
	events := trace.Events
	nEvents := len(events)
	goalState := [2]int{nEvents, rg.sinkID}

	suffixCache := make(map[int][]int, nEvents+1)
	h0 := rg.computeAdmissibleHeuristic(events, 0, 0, cfg, suffixCache)

	var arena []astarNode
	arena = append(arena, astarNode{
		stateKey:  [2]int{0, 0},
		g:         0,
		f:         h0,
		tauSteps:  0,
		parentIdx: -1,
		seq:       0,
	})

	pq := &astarHeap{arena[0]}
	heap.Init(pq)

	bestCost := make(map[[2]int][2]int) // state -> [g, tauSteps]
	bestCost[[2]int{0, 0}] = [2]int{0, 0}
	closed := make(map[[2]int]bool)

	expanded := 0
	seqCounter := 1
	goalArenaIdx := -1

	for pq.Len() > 0 {
		cur := heap.Pop(pq).(astarNode)
		if closed[cur.stateKey] {
			continue
		}
		closed[cur.stateKey] = true
		expanded++

		curArenaIdx := len(arena)
		arena = append(arena, cur)

		if cur.stateKey == goalState {
			goalArenaIdx = curArenaIdx
			break
		}

		tIdx := cur.stateKey[0]
		mID := cur.stateKey[1]

		tryPush := func(nextState [2]int, stepCost int, nextTau int, mv AlignmentMove) {
			if closed[nextState] {
				return
			}
			ng := cur.g + stepCost
			if prev, exists := bestCost[nextState]; exists {
				if ng > prev[0] || (ng == prev[0] && nextTau >= prev[1]) {
					return
				}
			}
			h := rg.computeAdmissibleHeuristic(events, nextState[0], nextState[1], cfg, suffixCache)
			if h >= (1 << 28) {
				return
			}
			bestCost[nextState] = [2]int{ng, nextTau}
			seqCounter++
			heap.Push(pq, astarNode{
				stateKey:  nextState,
				g:         ng,
				f:         ng + h,
				tauSteps:  nextTau,
				parentIdx: curArenaIdx,
				move:      mv,
				seq:       seqCounter,
			})
		}

		// 1. SYNC moves: trace[tIdx].Activity matches an enabled visible transition at mID (cost 0)
		if tIdx < nEvents {
			ev := events[tIdx]
			for _, edge := range rg.outEdges[mID] {
				tr := rg.ipn.trans[edge.transID]
				if !tr.IsSilent && tr.Label == ev.Activity {
					tryPush(
						[2]int{tIdx + 1, edge.toID},
						0,
						0,
						AlignmentMove{
							Kind:          MoveSync,
							LogActivity:   ev.Activity,
							ModelActivity: tr.Label,
							TransitionID:  tr.ID,
							IsSilent:      false,
							Cost:          0,
							TimestampMs:   ev.TimestampMs,
						},
					)
				}
			}

			// 2. LOG_MOVE: consume trace[tIdx] without advancing model marking
			lc := cfg.logCost(ev.Activity)
			tryPush(
				[2]int{tIdx + 1, mID},
				lc,
				cur.tauSteps,
				AlignmentMove{
					Kind:          MoveLog,
					LogActivity:   ev.Activity,
					ModelActivity: ">>",
					Cost:          lc,
					TimestampMs:   ev.TimestampMs,
				},
			)
		}

		// 3. MODEL_MOVE: fire an enabled silent (cost 0) or visible (cost >= 1) transition without advancing log
		for _, edge := range rg.outEdges[mID] {
			tr := rg.ipn.trans[edge.transID]
			if tr.IsSilent {
				tryPush(
					[2]int{tIdx, edge.toID},
					0,
					cur.tauSteps+1,
					AlignmentMove{
						Kind:          MoveModel,
						LogActivity:   ">>",
						ModelActivity: "tau",
						TransitionID:  tr.ID,
						IsSilent:      true,
						Cost:          0,
					},
				)
			} else {
				mc := cfg.modelCost(tr.Label)
				tryPush(
					[2]int{tIdx, edge.toID},
					mc,
					0,
					AlignmentMove{
						Kind:          MoveModel,
						LogActivity:   ">>",
						ModelActivity: tr.Label,
						TransitionID:  tr.ID,
						IsSilent:      false,
						Cost:          mc,
					},
				)
			}
		}
	}

	if goalArenaIdx < 0 {
		return nil, ErrUnreachableSinkAlignment
	}

	// Reconstruct optimal move sequence
	var revMoves []AlignmentMove
	for idx := goalArenaIdx; idx >= 0 && arena[idx].parentIdx >= 0; idx = arena[idx].parentIdx {
		revMoves = append(revMoves, arena[idx].move)
	}
	moves := make([]AlignmentMove, len(revMoves))
	var syncCnt, logCnt, visModelCnt, tauModelCnt int
	for i := range revMoves {
		mv := revMoves[len(revMoves)-1-i]
		moves[i] = mv
		switch mv.Kind {
		case MoveSync:
			syncCnt++
		case MoveLog:
			logCnt++
		case MoveModel:
			if mv.IsSilent {
				tauModelCnt++
			} else {
				visModelCnt++
			}
		}
	}

	optCost := arena[goalArenaIdx].g
	logOnlyCost := 0
	for _, ev := range events {
		logOnlyCost += cfg.logCost(ev.Activity)
	}
	refCost := logOnlyCost + rg.minEmptyModelCost[0]
	fitness := 1.0
	if refCost > 0 {
		fitness = 1.0 - float64(optCost)/float64(refCost)
		if fitness < 0 {
			fitness = 0
		}
	}

	return &TraceAlignment{
		CaseID:            trace.CaseID,
		OptimalCost:       optCost,
		ReferenceCost:     refCost,
		Fitness:           fitness,
		SyncMoves:         syncCnt,
		LogMoves:          logCnt,
		VisibleModelMoves: visModelCnt,
		SilentModelMoves:  tauModelCnt,
		ExpandedStates:    expanded,
		Moves:             moves,
	}, nil
}

// --- Holistic Conformance, Escaping-Edges Precision & Settlement SLA Diagnostics ---

// ConformanceSuiteSpec configures end-to-end A* conformance checking, escaping-edges precision,
// and per-transition SLA bottleneck / protocol deviation diagnostics.
type ConformanceSuiteSpec struct {
	Net             *PetriWorkflowNet   `json:"net,omitempty"`
	ReferenceTraces []Trace             `json:"reference_traces,omitempty"`
	Traces          []Trace             `json:"traces"`
	CostConfig      AlignmentCostConfig `json:"cost_config"`
	// SLABudgetsMs maps activity name -> maximum acceptable sojourn latency (ms) before SLA violation.
	SLABudgetsMs map[string]int64 `json:"sla_budgets_ms,omitempty"`
}

// TransitionDiagnostic reports alignment deviations and SLA latency metrics for an activity/transition.
type TransitionDiagnostic struct {
	Activity              string  `json:"activity"`
	SyncCount             int     `json:"sync_count"`
	SkippedModelMoveCount int     `json:"skipped_model_move_count"`
	UnmodeledLogMoveCount int     `json:"unmodeled_log_move_count"`
	DeviationRate         float64 `json:"deviation_rate"`
	MeanSojournMs         float64 `json:"mean_sojourn_ms"`
	P95SojournMs          int64   `json:"p95_sojourn_ms"`
	MaxSojournMs          int64   `json:"max_sojourn_ms"`
	SLABudgetMs           int64   `json:"sla_budget_ms,omitempty"`
	SLAViolationCount     int     `json:"sla_violation_count"`
	SLABreachRate         float64 `json:"sla_breach_rate"`
	IsSLABottleneck       bool    `json:"is_sla_bottleneck"`
}

// CaseDeviationDiagnostic summarizes protocol & SLA anomalies detected on an individual case.
type CaseDeviationDiagnostic struct {
	CaseID            string   `json:"case_id"`
	Fitness           float64  `json:"fitness"`
	OptimalCost       int      `json:"optimal_cost"`
	SkippedControls   []string `json:"skipped_controls,omitempty"`
	UnmodeledSteps    []string `json:"unmodeled_steps,omitempty"`
	SLABreachedSteps  []string `json:"sla_breached_steps,omitempty"`
}

// ConformanceSuiteReport summarizes A*-optimal alignment fitness, Muñoz-Gama & Carmona escaping-edges
// precision, soundness verification, and settlement SLA bottleneck / protocol deviation diagnostics.
type ConformanceSuiteReport struct {
	DiscoveredTree        *ProcessTree              `json:"discovered_tree,omitempty"`
	Soundness             *SoundnessReport          `json:"soundness"`
	CaseCount             int                       `json:"case_count"`
	ConformantCaseCount   int                       `json:"conformant_case_count"`
	DeviantCaseCount      int                       `json:"deviant_case_count"`
	TotalOptimalCost      int                       `json:"total_optimal_cost"`
	TotalReferenceCost    int                       `json:"total_reference_cost"`
	Fitness               float64                   `json:"fitness"`
	Precision             float64                   `json:"precision"`
	TotalAllowedEdges     int                       `json:"total_allowed_edges"`
	TotalObservedEdges    int                       `json:"total_observed_edges"`
	EscapingEdgesCount    int                       `json:"escaping_edges_count"`
	PrimarySLABottleneck  string                    `json:"primary_sla_bottleneck,omitempty"`
	TransitionDiagnostics []TransitionDiagnostic    `json:"transition_diagnostics"`
	CaseDeviations        []CaseDeviationDiagnostic `json:"case_deviations,omitempty"`
	CaseAlignments        []TraceAlignment          `json:"case_alignments"`
}

// computeTauClosedEnabledActivities computes for each markingID the set of visible activity labels
// enabled after 0 or more silent (\tau) transitions.
func computeTauClosedEnabledActivities(rg *netReachGraph) []map[string]bool {
	numM := len(rg.markings)
	out := make([]map[string]bool, numM)
	for m := 0; m < numM; m++ {
		vis := make(map[string]bool)
		visitedTau := map[int]bool{m: true}
		q := []int{m}
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, e := range rg.outEdges[u] {
				tr := rg.ipn.trans[e.transID]
				if tr.IsSilent {
					if !visitedTau[e.toID] {
						visitedTau[e.toID] = true
						q = append(q, e.toID)
					}
				} else {
					vis[tr.Label] = true
				}
			}
		}
		out[m] = vis
	}
	return out
}

// EvaluateConformanceSuite runs A*-optimal trace alignments, computes exact cost-based Fitness in [0, 1],
// Muñoz-Gama & Carmona Escaping-Edges Precision in [0, 1], and per-transition SLA Bottleneck & Protocol
// Deviation diagnostics.
func EvaluateConformanceSuite(spec ConformanceSuiteSpec) (*ConformanceSuiteReport, error) {
	if len(spec.Traces) == 0 {
		return nil, ErrEmptyEventLog
	}
	net := spec.Net
	var discoveredTree *ProcessTree
	var err error
	if net == nil {
		ref := spec.ReferenceTraces
		if len(ref) == 0 {
			ref = spec.Traces
		}
		discoveredTree, err = DiscoverProcessTreeInductive(ref)
		if err != nil {
			return nil, err
		}
		net, err = ProcessTreeToWorkflowNet(discoveredTree)
		if err != nil {
			return nil, err
		}
	}

	soundRep, err := VerifyWorkflowNetSoundness(net)
	if err != nil {
		return nil, err
	}
	rg, err := buildNetReachGraph(net, spec.CostConfig)
	if err != nil {
		return nil, err
	}
	tauEnabled := computeTauClosedEnabledActivities(rg)

	type prefixState struct {
		markingID int
		observed  map[string]bool
		visits    int
	}
	prefixStates := make(map[string]*prefixState)

	actSet := make(map[string]bool)
	for _, a := range net.Activities {
		actSet[a] = true
	}
	syncCounts := make(map[string]int)
	modelSkipCounts := make(map[string]int)
	logExtraCounts := make(map[string]int)
	sojournSamples := make(map[string][]int64)
	slaViolations := make(map[string]int)

	var alignments []TraceAlignment
	var caseDevs []CaseDeviationDiagnostic
	totalOpt := 0
	totalRef := 0
	conformantCases := 0

	for _, tr := range spec.Traces {
		al, err := alignTraceWithReachGraph(rg, tr, spec.CostConfig)
		if err != nil {
			return nil, err
		}
		alignments = append(alignments, *al)
		totalOpt += al.OptimalCost
		totalRef += al.ReferenceCost

		// Replay model moves along alignment to track exact decision marking before each visible step
		// (prior to silent \tau-chains) for Muñoz-Gama & Carmona Escaping-Edges Precision!
		curMarking := make([]uint8, rg.ipn.numPlaces)
		curMarking[rg.ipn.srcIdx] = 1
		decisionMarking := make([]uint8, rg.ipn.numPlaces)
		copy(decisionMarking, curMarking)
		var modelPrefix []string

		var skipped []string
		var unmodeled []string
		var slaBreached []string
		var prevSyncTs int64
		hasPrevTs := false
		if len(tr.Events) > 0 {
			prevSyncTs = tr.Events[0].TimestampMs
			hasPrevTs = true
		}

		for _, mv := range al.Moves {
			switch mv.Kind {
			case MoveSync:
				actSet[mv.ModelActivity] = true
				syncCounts[mv.ModelActivity]++

				// Record precision state at decisionMarking (before silent \tau transitions of this step)
				mID := rg.keyToID[encodeMarking(decisionMarking)]
				pKey := fmt.Sprintf("%d|%s", mID, strings.Join(modelPrefix, ">"))
				ps, exists := prefixStates[pKey]
				if !exists {
					ps = &prefixState{markingID: mID, observed: make(map[string]bool)}
					prefixStates[pKey] = ps
				}
				ps.visits++
				ps.observed[mv.ModelActivity] = true
				modelPrefix = append(modelPrefix, mv.ModelActivity)

				// Advance curMarking and update decisionMarking
				for ti, cand := range rg.ipn.trans {
					if cand.ID == mv.TransitionID {
						curMarking = fireTrans(curMarking, rg.ipn.transIn[ti], rg.ipn.transOut[ti])
						break
					}
				}
				copy(decisionMarking, curMarking)

				// Sojourn latency & SLA check
				dt := int64(0)
				if hasPrevTs && mv.TimestampMs >= prevSyncTs {
					dt = mv.TimestampMs - prevSyncTs
				}
				prevSyncTs = mv.TimestampMs
				hasPrevTs = true
				sojournSamples[mv.ModelActivity] = append(sojournSamples[mv.ModelActivity], dt)
				if budget, hasSLA := spec.SLABudgetsMs[mv.ModelActivity]; hasSLA && budget > 0 && dt > budget {
					slaViolations[mv.ModelActivity]++
					slaBreached = append(slaBreached, mv.ModelActivity)
				}

			case MoveModel:
				for ti, cand := range rg.ipn.trans {
					if cand.ID == mv.TransitionID {
						curMarking = fireTrans(curMarking, rg.ipn.transIn[ti], rg.ipn.transOut[ti])
						break
					}
				}
				if !mv.IsSilent {
					actSet[mv.ModelActivity] = true
					modelSkipCounts[mv.ModelActivity]++
					skipped = append(skipped, mv.ModelActivity)
					modelPrefix = append(modelPrefix, mv.ModelActivity)
					copy(decisionMarking, curMarking)
				}

			case MoveLog:
				actSet[mv.LogActivity] = true
				logExtraCounts[mv.LogActivity]++
				unmodeled = append(unmodeled, mv.LogActivity)
				if mv.TimestampMs > prevSyncTs {
					prevSyncTs = mv.TimestampMs
					hasPrevTs = true
				}
			}
		}

		if al.OptimalCost == 0 && len(slaBreached) == 0 {
			conformantCases++
		}
		if al.OptimalCost > 0 || len(slaBreached) > 0 {
			caseDevs = append(caseDevs, CaseDeviationDiagnostic{
				CaseID:           tr.CaseID,
				Fitness:          al.Fitness,
				OptimalCost:      al.OptimalCost,
				SkippedControls:  skipped,
				UnmodeledSteps:   unmodeled,
				SLABreachedSteps: slaBreached,
			})
		}
	}

	// Compute Escaping-Edges Precision: sum(visits * |observed|) / sum(visits * |allowed|)
	totalAllowed := 0
	totalObserved := 0
	escaping := 0
	for _, ps := range prefixStates {
		allowedSet := tauEnabled[ps.markingID]
		nAllowed := len(allowedSet)
		if nAllowed == 0 {
			continue
		}
		nObs := 0
		for act := range ps.observed {
			if allowedSet[act] {
				nObs++
			}
		}
		totalAllowed += ps.visits * nAllowed
		totalObserved += ps.visits * nObs
		if nAllowed > nObs {
			escaping += ps.visits * (nAllowed - nObs)
		}
	}
	precision := 1.0
	if totalAllowed > 0 {
		precision = float64(totalObserved) / float64(totalAllowed)
	}

	fitness := 1.0
	if totalRef > 0 {
		fitness = 1.0 - float64(totalOpt)/float64(totalRef)
		if fitness < 0 {
			fitness = 0
		}
	}

	// Build per-transition diagnostics & identify primary SLA bottleneck
	allActs := sortedKeys(actSet)
	transDiags := make([]TransitionDiagnostic, 0, len(allActs))
	primaryBottleneck := ""
	bestBreachScore := -1.0
	bestMeanMs := -1.0

	for _, act := range allActs {
		sc := syncCounts[act]
		mc := modelSkipCounts[act]
		lc := logExtraCounts[act]
		denom := sc + mc + lc
		devRate := 0.0
		if denom > 0 {
			devRate = float64(mc+lc) / float64(denom)
		}

		vals := append([]int64(nil), sojournSamples[act]...)
		sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
		var meanMs float64
		var p95Ms, maxMs int64
		if len(vals) > 0 {
			var sum int64
			for _, v := range vals {
				sum += v
			}
			meanMs = float64(sum) / float64(len(vals))
			p95Idx := int(math.Ceil(0.95*float64(len(vals)))) - 1
			if p95Idx < 0 {
				p95Idx = 0
			}
			p95Ms = vals[p95Idx]
			maxMs = vals[len(vals)-1]
		}

		budget := spec.SLABudgetsMs[act]
		viols := slaViolations[act]
		breachRate := 0.0
		if sc > 0 && budget > 0 {
			breachRate = float64(viols) / float64(sc)
		}
		isBottleneck := (budget > 0 && viols > 0)

		score := breachRate
		if budget == 0 {
			score = 0
		}
		if isBottleneck {
			if score > bestBreachScore || (score == bestBreachScore && meanMs > bestMeanMs) {
				bestBreachScore = score
				bestMeanMs = meanMs
				primaryBottleneck = act
			}
		}

		transDiags = append(transDiags, TransitionDiagnostic{
			Activity:              act,
			SyncCount:             sc,
			SkippedModelMoveCount: mc,
			UnmodeledLogMoveCount: lc,
			DeviationRate:         devRate,
			MeanSojournMs:         meanMs,
			P95SojournMs:          p95Ms,
			MaxSojournMs:          maxMs,
			SLABudgetMs:           budget,
			SLAViolationCount:     viols,
			SLABreachRate:         breachRate,
			IsSLABottleneck:       isBottleneck,
		})
	}

	// Fallback bottleneck if no explicit SLA budgets breached: highest MeanSojournMs
	if primaryBottleneck == "" {
		for _, td := range transDiags {
			if td.SyncCount > 0 && td.MeanSojournMs > bestMeanMs {
				bestMeanMs = td.MeanSojournMs
				primaryBottleneck = td.Activity
			}
		}
	}

	return &ConformanceSuiteReport{
		DiscoveredTree:        discoveredTree,
		Soundness:             soundRep,
		CaseCount:             len(spec.Traces),
		ConformantCaseCount:   conformantCases,
		DeviantCaseCount:      len(spec.Traces) - conformantCases,
		TotalOptimalCost:      totalOpt,
		TotalReferenceCost:    totalRef,
		Fitness:               fitness,
		Precision:             precision,
		TotalAllowedEdges:     totalAllowed,
		TotalObservedEdges:    totalObserved,
		EscapingEdgesCount:    escaping,
		PrimarySLABottleneck:  primaryBottleneck,
		TransitionDiagnostics: transDiags,
		CaseDeviations:        caseDevs,
		CaseAlignments:        alignments,
	}, nil
}
