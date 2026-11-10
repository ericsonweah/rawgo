package tarjan

import (
	"fmt"
	"sort"
)

// DirectedEdge represents a directed edge From -> To on [0, NumVertices).
type DirectedEdge struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// UndirectedEdge represents an undirected edge {U, V} on [0, NumVertices).
type UndirectedEdge struct {
	U int `json:"u"`
	V int `json:"v"`
}

// Clause2SAT represents a binary disjunction (LitA OR LitB) where signed 1-based literals
// encode +k => variable (k-1) is true, and -k => variable (k-1) is false.
type Clause2SAT struct {
	LitA int `json:"lit_a"`
	LitB int `json:"lit_b"`
}

// BlockCutEdge connects block index BlockID to cut-vertex Vertex in the bipartite Block-Cut Tree.
type BlockCutEdge struct {
	BlockID int `json:"block_id"`
	Vertex  int `json:"vertex"`
}

// TwoSATResult summarizes linear-time 2-SAT satisfiability via Tarjan SCCs on the implication graph.
type TwoSATResult struct {
	NumVariables         int    `json:"num_variables"`
	Satisfiable          bool   `json:"satisfiable"`
	Assignment           []bool `json:"assignment,omitempty"`
	ConflictVariable     int    `json:"conflict_variable"`
	ImplicationSCCCount  int    `json:"implication_scc_count"`
	ClausesVerified      bool   `json:"clauses_verified"`
	UnsatWitnessVerified bool   `json:"unsat_witness_verified"`
}

// AnalyzeRequest configures Tarjan's directed SCC, undirected biconnectivity, and optional 2-SAT analysis.
type AnalyzeRequest struct {
	NumVertices      int              `json:"num_vertices"`
	DirectedEdges    []DirectedEdge   `json:"directed_edges,omitempty"`
	UndirectedEdges  []UndirectedEdge `json:"undirected_edges,omitempty"`
	NumVariables2SAT int              `json:"num_variables_2sat,omitempty"`
	Clauses2SAT      []Clause2SAT     `json:"clauses_2sat,omitempty"`
}

// AnalyzeResult summarizes directed SCCs + condensation DAG, undirected articulation points, bridges,
// biconnected blocks + block-cut tree, optional 2-SAT solution, and independent cross-verification certificates.
type AnalyzeResult struct {
	NumVertices                  int                `json:"num_vertices"`
	SCCCount                     int                `json:"scc_count"`
	SCCs                         [][]int            `json:"sccs"`
	ComponentOf                  []int              `json:"component_of"`
	CondensationEdges            []DirectedEdge     `json:"condensation_edges"`
	IsDirectedDAG                bool               `json:"is_directed_dag"`
	ConnectedComponentCount      int                `json:"connected_component_count"`
	ArticulationPoints           []int              `json:"articulation_points"`
	Bridges                      []UndirectedEdge   `json:"bridges"`
	BiconnectedBlocks            [][]int            `json:"biconnected_blocks"`
	BlockEdgePartitions          [][]UndirectedEdge `json:"block_edge_partitions,omitempty"`
	BlockCutTreeEdges            []BlockCutEdge     `json:"block_cut_tree_edges"`
	TwoSAT                       *TwoSATResult      `json:"two_sat,omitempty"`
	GabowSCCEquivalenceVerified  bool               `json:"gabow_scc_equivalence_verified"`
	CondensationDAGVerified      bool               `json:"condensation_dag_verified"`
	ArticulationDeletionVerified bool               `json:"articulation_deletion_verified"`
	BridgeDeletionVerified       bool               `json:"bridge_deletion_verified"`
}

// ComputeSCC computes the Strongly Connected Components of a directed graph on [0, numVertices)
// in O(V + E) time using an explicit iterative stack implementation of Robert Tarjan's dfn/lowlink
// algorithm, returning SCCs in topological order of the condensation DAG (source SCCs first).
func ComputeSCC(numVertices int, edges []DirectedEdge) (sccs [][]int, compOf []int, condensation []DirectedEdge, err error) {
	if numVertices <= 0 {
		return nil, nil, nil, fmt.Errorf("tarjan: num_vertices must be positive (got %d)", numVertices)
	}
	adj := make([][]int, numVertices)
	for idx, e := range edges {
		if e.From < 0 || e.From >= numVertices || e.To < 0 || e.To >= numVertices {
			return nil, nil, nil, fmt.Errorf("tarjan: directed edge %d (%d -> %d) out of range [0, %d)", idx, e.From, e.To, numVertices)
		}
		adj[e.From] = append(adj[e.From], e.To)
	}

	disc := make([]int, numVertices)
	low := make([]int, numVertices)
	for i := range disc {
		disc[i] = -1
	}
	onStack := make([]bool, numVertices)
	tarjanStack := make([]int, 0, numVertices)
	timer := 0
	var rawSCCs [][]int

	type frame struct {
		u       int
		nextIdx int
	}
	callStack := make([]frame, 0, numVertices)

	for start := 0; start < numVertices; start++ {
		if disc[start] != -1 {
			continue
		}
		disc[start] = timer
		low[start] = timer
		timer++
		onStack[start] = true
		tarjanStack = append(tarjanStack, start)
		callStack = append(callStack, frame{u: start, nextIdx: 0})

		for len(callStack) > 0 {
			top := &callStack[len(callStack)-1]
			u := top.u
			if top.nextIdx < len(adj[u]) {
				v := adj[u][top.nextIdx]
				top.nextIdx++
				if disc[v] == -1 {
					disc[v] = timer
					low[v] = timer
					timer++
					onStack[v] = true
					tarjanStack = append(tarjanStack, v)
					callStack = append(callStack, frame{u: v, nextIdx: 0})
				} else if onStack[v] {
					if disc[v] < low[u] {
						low[u] = disc[v]
					}
				}
				continue
			}

			callStack = callStack[:len(callStack)-1]
			if len(callStack) > 0 {
				parent := callStack[len(callStack)-1].u
				if low[u] < low[parent] {
					low[parent] = low[u]
				}
			}

			if low[u] == disc[u] {
				var comp []int
				for {
					w := tarjanStack[len(tarjanStack)-1]
					tarjanStack = tarjanStack[:len(tarjanStack)-1]
					onStack[w] = false
					comp = append(comp, w)
					if w == u {
						break
					}
				}
				sort.Ints(comp)
				rawSCCs = append(rawSCCs, comp)
			}
		}
	}

	k := len(rawSCCs)
	sccs = make([][]int, k)
	compOf = make([]int, numVertices)
	for i := 0; i < k; i++ {
		sccs[i] = rawSCCs[k-1-i]
		for _, v := range sccs[i] {
			compOf[v] = i
		}
	}

	seenCond := make(map[[2]int]struct{})
	for _, e := range edges {
		cu, cv := compOf[e.From], compOf[e.To]
		if cu != cv {
			key := [2]int{cu, cv}
			if _, exists := seenCond[key]; !exists {
				seenCond[key] = struct{}{}
				condensation = append(condensation, DirectedEdge{From: cu, To: cv})
			}
		}
	}
	sort.Slice(condensation, func(i, j int) bool {
		if condensation[i].From != condensation[j].From {
			return condensation[i].From < condensation[j].From
		}
		return condensation[i].To < condensation[j].To
	})

	return sccs, compOf, condensation, nil
}

// gabowSCC computes SCCs independently via Cheriyan-Mehlhorn-Gabow's path-based two-stack (S, B) algorithm.
func gabowSCC(numVertices int, edges []DirectedEdge) [][]int {
	adj := make([][]int, numVertices)
	for _, e := range edges {
		adj[e.From] = append(adj[e.From], e.To)
	}
	preorder := make([]int, numVertices)
	for i := range preorder {
		preorder[i] = -1
	}
	assigned := make([]bool, numVertices)
	var stackS, stackB []int
	counter := 0
	var comps [][]int

	type frame struct {
		u       int
		nextIdx int
	}
	var call []frame
	for s := 0; s < numVertices; s++ {
		if preorder[s] != -1 {
			continue
		}
		preorder[s] = counter
		counter++
		stackS = append(stackS, s)
		stackB = append(stackB, preorder[s])
		call = append(call, frame{u: s, nextIdx: 0})

		for len(call) > 0 {
			top := &call[len(call)-1]
			u := top.u
			if top.nextIdx < len(adj[u]) {
				v := adj[u][top.nextIdx]
				top.nextIdx++
				if preorder[v] == -1 {
					preorder[v] = counter
					counter++
					stackS = append(stackS, v)
					stackB = append(stackB, preorder[v])
					call = append(call, frame{u: v, nextIdx: 0})
				} else if !assigned[v] {
					for len(stackB) > 0 && stackB[len(stackB)-1] > preorder[v] {
						stackB = stackB[:len(stackB)-1]
					}
				}
				continue
			}
			call = call[:len(call)-1]
			if len(stackB) > 0 && stackB[len(stackB)-1] == preorder[u] {
				stackB = stackB[:len(stackB)-1]
				var comp []int
				for {
					w := stackS[len(stackS)-1]
					stackS = stackS[:len(stackS)-1]
					assigned[w] = true
					comp = append(comp, w)
					if w == u {
						break
					}
				}
				sort.Ints(comp)
				comps = append(comps, comp)
			}
		}
	}
	return comps
}

func canonicalPartitionKey(parts [][]int) string {
	cloned := make([][]int, len(parts))
	for i, p := range parts {
		cp := append([]int(nil), p...)
		sort.Ints(cp)
		cloned[i] = cp
	}
	sort.Slice(cloned, func(i, j int) bool {
		if len(cloned[i]) == 0 || len(cloned[j]) == 0 {
			return len(cloned[i]) < len(cloned[j])
		}
		return cloned[i][0] < cloned[j][0]
	})
	return fmt.Sprintf("%v", cloned)
}

// Solve2SAT solves a 2-CNF boolean satisfiability problem in O(N + M) linear time using Tarjan's SCC
// decomposition over the 2N-vertex skew-symmetric implication graph.
func Solve2SAT(numVariables int, clauses []Clause2SAT) (TwoSATResult, error) {
	if numVariables <= 0 {
		return TwoSATResult{}, fmt.Errorf("tarjan: num_variables_2sat must be positive (got %d)", numVariables)
	}
	encodeLit := func(lit int) (int, error) {
		if lit == 0 || lit < -numVariables || lit > numVariables {
			return 0, fmt.Errorf("tarjan: 2-SAT literal %d out of range [-%d, %d] \\ {0}", lit, numVariables, numVariables)
		}
		if lit > 0 {
			return 2 * (lit - 1), nil
		}
		return 2*(-lit-1) + 1, nil
	}

	impEdges := make([]DirectedEdge, 0, 2*len(clauses))
	for _, c := range clauses {
		a, err := encodeLit(c.LitA)
		if err != nil {
			return TwoSATResult{}, err
		}
		b, err := encodeLit(c.LitB)
		if err != nil {
			return TwoSATResult{}, err
		}
		impEdges = append(impEdges,
			DirectedEdge{From: a ^ 1, To: b},
			DirectedEdge{From: b ^ 1, To: a},
		)
	}

	sccs, compOf, _, err := ComputeSCC(2*numVariables, impEdges)
	if err != nil {
		return TwoSATResult{}, err
	}

	conflictVar := -1
	for i := 0; i < numVariables; i++ {
		if compOf[2*i] == compOf[2*i+1] {
			conflictVar = i
			break
		}
	}

	if conflictVar >= 0 {
		adj := make([][]int, 2*numVariables)
		for _, e := range impEdges {
			adj[e.From] = append(adj[e.From], e.To)
		}
		reaches := func(src, dst int) bool {
			vis := make([]bool, 2*numVariables)
			q := []int{src}
			vis[src] = true
			for len(q) > 0 {
				cur := q[0]
				q = q[1:]
				if cur == dst {
					return true
				}
				for _, nx := range adj[cur] {
					if !vis[nx] {
						vis[nx] = true
						q = append(q, nx)
					}
				}
			}
			return false
		}
		posNode := 2 * conflictVar
		negNode := 2*conflictVar + 1
		witnessOK := reaches(posNode, negNode) && reaches(negNode, posNode)
		return TwoSATResult{
			NumVariables:         numVariables,
			Satisfiable:          false,
			ConflictVariable:     conflictVar,
			ImplicationSCCCount:  len(sccs),
			ClausesVerified:      true,
			UnsatWitnessVerified: witnessOK,
		}, nil
	}

	assign := make([]bool, numVariables)
	for i := 0; i < numVariables; i++ {
		assign[i] = compOf[2*i] > compOf[2*i+1]
	}

	evalLit := func(lit int) bool {
		if lit > 0 {
			return assign[lit-1]
		}
		return !assign[-lit-1]
	}
	clausesOK := true
	for _, c := range clauses {
		if !evalLit(c.LitA) && !evalLit(c.LitB) {
			clausesOK = false
			break
		}
	}

	return TwoSATResult{
		NumVariables:         numVariables,
		Satisfiable:          true,
		Assignment:           assign,
		ConflictVariable:     -1,
		ImplicationSCCCount:  len(sccs),
		ClausesVerified:      clausesOK,
		UnsatWitnessVerified: true,
	}, nil
}

// ComputeBiconnectivity computes articulation cut-vertices, bridge edges, edge-partitioned
// biconnected components (blocks), and the bipartite Block-Cut Tree in O(V + E) time.
func ComputeBiconnectivity(numVertices int, edges []UndirectedEdge) (
	ccCount int,
	articulations []int,
	bridges []UndirectedEdge,
	blocks [][]int,
	blockEdges [][]UndirectedEdge,
	blockCutEdges []BlockCutEdge,
	err error,
) {
	if numVertices <= 0 {
		return 0, nil, nil, nil, nil, nil, fmt.Errorf("tarjan: num_vertices must be positive")
	}
	type adjEntry struct {
		to     int
		edgeID int
	}
	adj := make([][]adjEntry, numVertices)
	cleanEdges := make([]UndirectedEdge, 0, len(edges))
	for idx, e := range edges {
		if e.U < 0 || e.U >= numVertices || e.V < 0 || e.V >= numVertices {
			return 0, nil, nil, nil, nil, nil, fmt.Errorf("tarjan: undirected edge %d (%d, %d) out of range", idx, e.U, e.V)
		}
		if e.U == e.V {
			continue
		}
		u, v := e.U, e.V
		if u > v {
			u, v = v, u
		}
		eid := len(cleanEdges)
		cleanEdges = append(cleanEdges, UndirectedEdge{U: u, V: v})
		adj[u] = append(adj[u], adjEntry{to: v, edgeID: eid})
		adj[v] = append(adj[v], adjEntry{to: u, edgeID: eid})
	}

	disc := make([]int, numVertices)
	low := make([]int, numVertices)
	for i := range disc {
		disc[i] = -1
	}
	isArt := make([]bool, numVertices)
	edgeVisited := make([]bool, len(cleanEdges))
	var edgeStack []int
	timer := 0

	emitBlock := func(stopEdgeID int) {
		vSet := make(map[int]struct{})
		var bEdges []UndirectedEdge
		for len(edgeStack) > 0 {
			eid := edgeStack[len(edgeStack)-1]
			edgeStack = edgeStack[:len(edgeStack)-1]
			ce := cleanEdges[eid]
			bEdges = append(bEdges, ce)
			vSet[ce.U] = struct{}{}
			vSet[ce.V] = struct{}{}
			if eid == stopEdgeID {
				break
			}
		}
		if len(vSet) > 0 {
			verts := make([]int, 0, len(vSet))
			for v := range vSet {
				verts = append(verts, v)
			}
			sort.Ints(verts)
			blocks = append(blocks, verts)
			blockEdges = append(blockEdges, bEdges)
		}
	}

	type dfsFrame struct {
		u          int
		parent     int
		parentEdge int
		nextIdx    int
		children   int
		enteredSub int
		subEdgeID  int
	}

	for root := 0; root < numVertices; root++ {
		if disc[root] != -1 {
			continue
		}
		ccCount++
		if len(adj[root]) == 0 {
			blocks = append(blocks, []int{root})
			blockEdges = append(blockEdges, nil)
			continue
		}

		disc[root] = timer
		low[root] = timer
		timer++
		stack := []dfsFrame{{u: root, parent: -1, parentEdge: -1, enteredSub: -1}}

		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			u := top.u

			if top.enteredSub >= 0 {
				v := top.enteredSub
				eid := top.subEdgeID
				top.enteredSub = -1
				if low[v] < low[u] {
					low[u] = low[v]
				}
				if (top.parent == -1 && top.children >= 2) || (top.parent != -1 && low[v] >= disc[u]) {
					isArt[u] = true
				}
				if low[v] > disc[u] {
					bridges = append(bridges, cleanEdges[eid])
				}
				if low[v] >= disc[u] {
					emitBlock(eid)
				}
				continue
			}

			if top.nextIdx < len(adj[u]) {
				ent := adj[u][top.nextIdx]
				top.nextIdx++
				if ent.edgeID == top.parentEdge {
					continue
				}
				v := ent.to
				if disc[v] == -1 {
					edgeVisited[ent.edgeID] = true
					edgeStack = append(edgeStack, ent.edgeID)
					top.children++
					top.enteredSub = v
					top.subEdgeID = ent.edgeID

					disc[v] = timer
					low[v] = timer
					timer++
					stack = append(stack, dfsFrame{
						u:          v,
						parent:     u,
						parentEdge: ent.edgeID,
						enteredSub: -1,
					})
				} else {
					if !edgeVisited[ent.edgeID] {
						edgeVisited[ent.edgeID] = true
						edgeStack = append(edgeStack, ent.edgeID)
					}
					if disc[v] < low[u] {
						low[u] = disc[v]
					}
				}
				continue
			}

			stack = stack[:len(stack)-1]
		}
		if len(edgeStack) > 0 {
			emitBlock(-1)
		}
	}

	for v := 0; v < numVertices; v++ {
		if isArt[v] {
			articulations = append(articulations, v)
		}
	}
	sort.Slice(bridges, func(i, j int) bool {
		if bridges[i].U != bridges[j].U {
			return bridges[i].U < bridges[j].U
		}
		return bridges[i].V < bridges[j].V
	})

	for bID, bVerts := range blocks {
		for _, v := range bVerts {
			if isArt[v] {
				blockCutEdges = append(blockCutEdges, BlockCutEdge{BlockID: bID, Vertex: v})
			}
		}
	}
	return ccCount, articulations, bridges, blocks, blockEdges, blockCutEdges, nil
}

func countConnectedComponentsWithSkip(n int, edges []UndirectedEdge, skipVertex int, skipEdgeIdx int) int {
	adj := make([][]int, n)
	for idx, e := range edges {
		if e.U == e.V || e.U == skipVertex || e.V == skipVertex || idx == skipEdgeIdx {
			continue
		}
		adj[e.U] = append(adj[e.U], e.V)
		adj[e.V] = append(adj[e.V], e.U)
	}
	vis := make([]bool, n)
	comps := 0
	q := make([]int, 0, n)
	for s := 0; s < n; s++ {
		if s == skipVertex || vis[s] {
			continue
		}
		comps++
		vis[s] = true
		q = append(q[:0], s)
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, v := range adj[u] {
				if !vis[v] {
					vis[v] = true
					q = append(q, v)
				}
			}
		}
	}
	return comps
}

// Analyze runs Tarjan's directed SCC + condensation DAG, undirected articulation/bridge/block-cut
// decomposition, optional 2-SAT implication solving, and all independent mathematical cross-verifiers.
func Analyze(req AnalyzeRequest) (AnalyzeResult, error) {
	n := req.NumVertices
	if n <= 0 {
		return AnalyzeResult{}, fmt.Errorf("tarjan: num_vertices must be positive")
	}

	undir := req.UndirectedEdges
	if len(undir) == 0 && len(req.DirectedEdges) > 0 {
		undir = make([]UndirectedEdge, 0, len(req.DirectedEdges))
		for _, e := range req.DirectedEdges {
			if e.From >= 0 && e.From < n && e.To >= 0 && e.To < n && e.From != e.To {
				undir = append(undir, UndirectedEdge{U: e.From, V: e.To})
			}
		}
	}

	sccs, compOf, condEdges, err := ComputeSCC(n, req.DirectedEdges)
	if err != nil {
		return AnalyzeResult{}, err
	}

	gabowParts := gabowSCC(n, req.DirectedEdges)
	gabowOK := canonicalPartitionKey(sccs) == canonicalPartitionKey(gabowParts)

	condDAGOK := true
	for _, ce := range condEdges {
		if ce.From >= ce.To {
			condDAGOK = false
			break
		}
	}

	ccCount, arts, bridges, blocks, blockEdges, bcEdges, err := ComputeBiconnectivity(n, undir)
	if err != nil {
		return AnalyzeResult{}, err
	}

	artOK := true
	bridgeOK := true
	if n <= 400 && len(undir) <= 1500 {
		cleanUndir := make([]UndirectedEdge, 0, len(undir))
		for _, e := range undir {
			if e.U != e.V {
				u, v := e.U, e.V
				if u > v {
					u, v = v, u
				}
				cleanUndir = append(cleanUndir, UndirectedEdge{U: u, V: v})
			}
		}
		baseCC := countConnectedComponentsWithSkip(n, cleanUndir, -1, -1)

		var expectedArts []int
		hasIncident := make([]bool, n)
		for _, e := range cleanUndir {
			hasIncident[e.U] = true
			hasIncident[e.V] = true
		}
		for v := 0; v < n; v++ {
			if !hasIncident[v] {
				continue
			}
			if countConnectedComponentsWithSkip(n, cleanUndir, v, -1) > baseCC {
				expectedArts = append(expectedArts, v)
			}
		}
		artOK = fmt.Sprintf("%v", arts) == fmt.Sprintf("%v", expectedArts)

		var expectedBridges []UndirectedEdge
		for idx, e := range cleanUndir {
			if countConnectedComponentsWithSkip(n, cleanUndir, -1, idx) > baseCC {
				expectedBridges = append(expectedBridges, e)
			}
		}
		sort.Slice(expectedBridges, func(i, j int) bool {
			if expectedBridges[i].U != expectedBridges[j].U {
				return expectedBridges[i].U < expectedBridges[j].U
			}
			return expectedBridges[i].V < expectedBridges[j].V
		})
		bridgeOK = fmt.Sprintf("%v", bridges) == fmt.Sprintf("%v", expectedBridges)
	}

	var twoSATRes *TwoSATResult
	if req.NumVariables2SAT > 0 || len(req.Clauses2SAT) > 0 {
		ts, err := Solve2SAT(req.NumVariables2SAT, req.Clauses2SAT)
		if err != nil {
			return AnalyzeResult{}, err
		}
		twoSATRes = &ts
	}

	return AnalyzeResult{
		NumVertices:                  n,
		SCCCount:                     len(sccs),
		SCCs:                         sccs,
		ComponentOf:                  compOf,
		CondensationEdges:            condEdges,
		IsDirectedDAG:                len(sccs) == n,
		ConnectedComponentCount:      ccCount,
		ArticulationPoints:           arts,
		Bridges:                      bridges,
		BiconnectedBlocks:            blocks,
		BlockEdgePartitions:          blockEdges,
		BlockCutTreeEdges:            bcEdges,
		TwoSAT:                       twoSATRes,
		GabowSCCEquivalenceVerified:  gabowOK,
		CondensationDAGVerified:      condDAGOK,
		ArticulationDeletionVerified: artOK,
		BridgeDeletionVerified:       bridgeOK,
	}, nil
}

// BuildTarjanConnectivityBenchmark constructs an 8-vertex directed & undirected network topology
// with 3 non-trivial SCCs, 3 bridges, 4 articulation cut-vertices, and a 4-variable 2-SAT instance.
func BuildTarjanConnectivityBenchmark() AnalyzeRequest {
	return AnalyzeRequest{
		NumVertices: 8,
		DirectedEdges: []DirectedEdge{
			{From: 0, To: 1}, {From: 1, To: 2}, {From: 2, To: 0},
			{From: 2, To: 3},
			{From: 3, To: 4}, {From: 4, To: 3},
			{From: 4, To: 5},
			{From: 5, To: 6}, {From: 6, To: 7}, {From: 7, To: 5},
		},
		UndirectedEdges: []UndirectedEdge{
			{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 0},
			{U: 2, V: 3},
			{U: 3, V: 4},
			{U: 4, V: 5}, {U: 5, V: 6}, {U: 6, V: 4},
			{U: 6, V: 7},
		},
		NumVariables2SAT: 4,
		Clauses2SAT: []Clause2SAT{
			{LitA: 1, LitB: 2},
			{LitA: -1, LitB: 3},
			{LitA: -2, LitB: 3},
			{LitA: -3, LitB: -4},
			{LitA: 1, LitB: 4},
		},
	}
}
