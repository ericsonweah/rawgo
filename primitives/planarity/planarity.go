// Package planarity implements Fraysseix-Ossona de Mendez / Ulrik Brandes Left-Right (LR)
// Graph Planarity Testing, combinatorial rotation-system planar embedding with facial dart
// tracing and Euler V - E + F = 2c genus-zero verification, and exact Kuratowski K_5 / K_{3,3}
// topological subdivision certificate extraction with zero third-party dependencies.
package planarity

import (
	"errors"
	"fmt"
	"sort"
)

// Edge represents an undirected edge {U, V} in an input graph.
type Edge struct {
	ID    int    `json:"id"`
	U     int    `json:"u"`
	V     int    `json:"v"`
	Label string `json:"label,omitempty"`
}

// Request configures planarity testing, planar rotation-system embedding, or Kuratowski obstruction extraction.
type Request struct {
	NumVertices int    `json:"num_vertices"`
	Edges       []Edge `json:"edges"`
}

// SubdivisionPath represents one internally vertex-disjoint path between two Kuratowski branch vertices.
type SubdivisionPath struct {
	BranchU  int   `json:"branch_u"`
	BranchV  int   `json:"branch_v"`
	Vertices []int `json:"vertices"` // [BranchU, ..., BranchV]
	EdgeIDs  []int `json:"edge_ids"`
}

// KuratowskiWitness certifies non-planarity as an exact topological subdivision of K_5 or K_{3,3}.
type KuratowskiWitness struct {
	Type           string            `json:"type"` // "K5" or "K3,3"
	BranchVertices []int             `json:"branch_vertices"`
	LeftPart       []int             `json:"left_part,omitempty"`
	RightPart      []int             `json:"right_part,omitempty"`
	Paths          []SubdivisionPath `json:"paths"`
}

// Result reports planarity, combinatorial rotation system + faces (when planar), or Kuratowski witness (when non-planar).
type Result struct {
	IsPlanar                      bool               `json:"is_planar"`
	NumVertices                   int                `json:"num_vertices"`
	NumSimpleEdges                int                `json:"num_simple_edges"`
	ConnectedComponents           int                `json:"connected_components"`
	BiconnectedBlocks             int                `json:"biconnected_blocks"`
	NumFaces                      int                `json:"num_faces,omitempty"`
	EulerCharacteristic           int                `json:"euler_characteristic,omitempty"`
	RotationSystem                [][]int            `json:"rotation_system,omitempty"`
	Faces                         [][]int            `json:"faces,omitempty"`
	Kuratowski                    *KuratowskiWitness `json:"kuratowski,omitempty"`
	EulerFormulaVerified          bool               `json:"euler_formula_verified"`
	GenusZeroVerified             bool               `json:"genus_zero_verified"`
	KuratowskiCertificateVerified bool               `json:"kuratowski_certificate_verified"`
}

type simpleEdge struct {
	id int
	u  int
	v  int
}

// Solve tests whether G = (V, E) is planar, constructing either a verified genus-0 combinatorial
// rotation-system embedding (Euler V - E + F = 2c) or a verified Kuratowski K_5 / K_{3,3} subdivision witness.
func Solve(req Request) (Result, error) {
	n := req.NumVertices
	if n <= 0 {
		return Result{}, errors.New("planarity: NumVertices must be >= 1")
	}

	// Deduplicate parallel edges and ignore self-loops for simple planarity structure
	type uvPair struct{ a, b int }
	seen := make(map[uvPair]bool, len(req.Edges))
	edges := make([]simpleEdge, 0, len(req.Edges))
	for idx, e := range req.Edges {
		if e.U < 0 || e.U >= n || e.V < 0 || e.V >= n {
			return Result{}, fmt.Errorf("planarity: edge (%d,%d) out of range [0,%d)", e.U, e.V, n)
		}
		if e.U == e.V {
			continue
		}
		a, b := e.U, e.V
		if a > b {
			a, b = b, a
		}
		if seen[uvPair{a, b}] {
			continue
		}
		seen[uvPair{a, b}] = true
		eid := e.ID
		if eid == 0 && idx > 0 {
			eid = idx
		}
		edges = append(edges, simpleEdge{id: eid, u: a, v: b})
	}

	cc := countConnectedComponents(n, edges)
	blocks := extractBiconnectedEdgeBlocks(n, edges)

	globalRot := make([][]int, n)
	allFaces := make([][]int, 0)
	isPlanar := true

	for _, blk := range blocks {
		blkVerts, localEdges := reindexBlock(blk)
		k := len(blkVerts)
		if len(localEdges) == 0 {
			continue
		}
		if k == 2 && len(localEdges) == 1 {
			uOrig, vOrig := blkVerts[0], blkVerts[1]
			globalRot[uOrig] = append(globalRot[uOrig], vOrig)
			globalRot[vOrig] = append(globalRot[vOrig], uOrig)
			continue
		}
		if len(localEdges) > 3*k-6 {
			isPlanar = false
			break
		}
		localRot, ok := embedBiconnectedLR(k, localEdges)
		if !ok {
			isPlanar = false
			break
		}
		// Verify genus-0 facial walk V_b - E_b + F_b == 2 on this biconnected block
		localFaces, eulerOK := traceFacesOnBlock(k, localEdges, localRot)
		if !eulerOK {
			isPlanar = false
			break
		}
		for lv := 0; lv < k; lv++ {
			origU := blkVerts[lv]
			for _, lw := range localRot[lv] {
				globalRot[origU] = append(globalRot[origU], blkVerts[lw])
			}
		}
		for _, fc := range localFaces {
			mapped := make([]int, len(fc))
			for i, lv := range fc {
				mapped[i] = blkVerts[lv]
			}
			allFaces = append(allFaces, mapped)
		}
	}

	if isPlanar {
		// Trace global facial cycles across the combined rotation system and verify V - E + F = 2*cc
		globalFaces, totalFaces := traceGlobalFaces(n, edges, globalRot, cc)
		if len(allFaces) == 0 {
			allFaces = globalFaces
		}
		eulerChar := n - len(edges) + totalFaces
		eulerOK := eulerChar == 2*cc
		return Result{
			IsPlanar:              true,
			NumVertices:           n,
			NumSimpleEdges:        len(edges),
			ConnectedComponents:   cc,
			BiconnectedBlocks:     len(blocks),
			NumFaces:              totalFaces,
			EulerCharacteristic:   eulerChar,
			RotationSystem:        globalRot,
			Faces:                 globalFaces,
			EulerFormulaVerified:  eulerOK,
			GenusZeroVerified:     eulerOK,
		}, nil
	}

	// Graph is non-planar: extract and independently verify an exact Kuratowski K_5 or K_{3,3} subdivision witness
	witness, err := extractKuratowskiSubdivision(n, edges)
	if err != nil {
		return Result{}, err
	}
	kurOK := VerifyKuratowskiWitness(n, edges, witness) == nil
	return Result{
		IsPlanar:                      false,
		NumVertices:                   n,
		NumSimpleEdges:                len(edges),
		ConnectedComponents:           cc,
		BiconnectedBlocks:             len(blocks),
		Kuratowski:                    witness,
		KuratowskiCertificateVerified: kurOK,
	}, nil
}

func countConnectedComponents(n int, edges []simpleEdge) int {
	adj := make([][]int, n)
	for _, e := range edges {
		adj[e.u] = append(adj[e.u], e.v)
		adj[e.v] = append(adj[e.v], e.u)
	}
	vis := make([]bool, n)
	cc := 0
	q := make([]int, 0, n)
	for s := 0; s < n; s++ {
		if vis[s] {
			continue
		}
		cc++
		vis[s] = true
		q = append(q[:0], s)
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, w := range adj[u] {
				if !vis[w] {
					vis[w] = true
					q = append(q, w)
				}
			}
		}
	}
	return cc
}

func extractBiconnectedEdgeBlocks(n int, edges []simpleEdge) [][]simpleEdge {
	type adjItem struct {
		to  int
		idx int
	}
	adj := make([][]adjItem, n)
	for i, e := range edges {
		adj[e.u] = append(adj[e.u], adjItem{to: e.v, idx: i})
		adj[e.v] = append(adj[e.v], adjItem{to: e.u, idx: i})
	}
	disc := make([]int, n)
	low := make([]int, n)
	for i := range disc {
		disc[i] = -1
	}
	edgeVisited := make([]bool, len(edges))
	edgeStack := make([]int, 0, len(edges))
	var blocks [][]simpleEdge
	timer := 0

	var dfs func(u, parentEdge int)
	dfs = func(u, parentEdge int) {
		disc[u] = timer
		low[u] = timer
		timer++
		for _, it := range adj[u] {
			if it.idx == parentEdge {
				continue
			}
			v := it.to
			if disc[v] == -1 {
				edgeVisited[it.idx] = true
				edgeStack = append(edgeStack, it.idx)
				dfs(v, it.idx)
				if low[v] < low[u] {
					low[u] = low[v]
				}
				if low[v] >= disc[u] {
					var blk []simpleEdge
					for len(edgeStack) > 0 {
						top := edgeStack[len(edgeStack)-1]
						edgeStack = edgeStack[:len(edgeStack)-1]
						blk = append(blk, edges[top])
						if top == it.idx {
							break
						}
					}
					blocks = append(blocks, blk)
				}
			} else if disc[v] < disc[u] && !edgeVisited[it.idx] {
				edgeVisited[it.idx] = true
				edgeStack = append(edgeStack, it.idx)
				if disc[v] < low[u] {
					low[u] = disc[v]
				}
			}
		}
	}

	for v := 0; v < n; v++ {
		if disc[v] == -1 {
			dfs(v, -1)
			if len(edgeStack) > 0 {
				var blk []simpleEdge
				for len(edgeStack) > 0 {
					top := edgeStack[len(edgeStack)-1]
					edgeStack = edgeStack[:len(edgeStack)-1]
					blk = append(blk, edges[top])
				}
				blocks = append(blocks, blk)
			}
		}
	}
	return blocks
}

func reindexBlock(blk []simpleEdge) ([]int, []simpleEdge) {
	vset := make(map[int]int)
	var verts []int
	for _, e := range blk {
		if _, ok := vset[e.u]; !ok {
			vset[e.u] = 0
			verts = append(verts, e.u)
		}
		if _, ok := vset[e.v]; !ok {
			vset[e.v] = 0
			verts = append(verts, e.v)
		}
	}
	sort.Ints(verts)
	for i, v := range verts {
		vset[v] = i
	}
	local := make([]simpleEdge, len(blk))
	for i, e := range blk {
		local[i] = simpleEdge{id: e.id, u: vset[e.u], v: vset[e.v]}
	}
	return verts, local
}

// ============================================================================
// Fraysseix-Ossona de Mendez / Brandes Left-Right Planarity + Embedding
// ============================================================================

type lrOrientedEdge struct {
	src  int
	tgt  int
	tree bool
}

type lrInterval struct {
	low  int // oriented edge index (-1 when empty)
	high int
}

func emptyInterval() lrInterval { return lrInterval{low: -1, high: -1} }
func (iv lrInterval) isEmpty() bool {
	return iv.low == -1 && iv.high == -1
}

type lrConflictPair struct {
	L lrInterval
	R lrInterval
}

func emptyConflictPair() lrConflictPair {
	return lrConflictPair{L: emptyInterval(), R: emptyInterval()}
}

// embedBiconnectedLR runs Brandes' Left-Right Planarity test & combinatorial embedding
// on a biconnected simple graph with k >= 3 vertices and m <= 3k - 6 edges.
func embedBiconnectedLR(k int, undirected []simpleEdge) ([][]int, bool) {
	m := len(undirected)
	if k <= 2 {
		rot := make([][]int, k)
		if k == 2 && m == 1 {
			rot[0] = []int{1}
			rot[1] = []int{0}
		}
		return rot, true
	}
	if m > 3*k-6 {
		return nil, false
	}

	type inc struct {
		to  int
		idx int
	}
	adj := make([][]inc, k)
	for i, e := range undirected {
		adj[e.u] = append(adj[e.u], inc{to: e.v, idx: i})
		adj[e.v] = append(adj[e.v], inc{to: e.u, idx: i})
	}

	height := make([]int, k)
	for i := range height {
		height[i] = -1
	}
	parentEdge := make([]int, k)
	for i := range parentEdge {
		parentEdge[i] = -1
	}

	oriented := make([]lrOrientedEdge, 0, m)
	edgeOriented := make([]bool, m)
	outEdges := make([][]int, k)

	// Phase 1: Palm-tree DFS orientation + lowpt / lowpt2 / nesting_depth
	lowpt := make([]int, m)
	lowpt2 := make([]int, m)
	nestingDepth := make([]int, m)

	var dfs1 func(v int)
	dfs1 = func(v int) {
		eParent := parentEdge[v]
		for _, nb := range adj[v] {
			if edgeOriented[nb.idx] {
				continue
			}
			edgeOriented[nb.idx] = true
			w := nb.to
			ei := len(oriented)
			isTree := height[w] == -1
			oriented = append(oriented, lrOrientedEdge{src: v, tgt: w, tree: isTree})
			outEdges[v] = append(outEdges[v], ei)
			lowpt[ei] = height[v]
			lowpt2[ei] = height[v]

			if isTree {
				parentEdge[w] = ei
				height[w] = height[v] + 1
				dfs1(w)
			} else {
				lowpt[ei] = height[w]
			}

			nestingDepth[ei] = 2 * lowpt[ei]
			if lowpt2[ei] < height[v] {
				nestingDepth[ei]++ // chordal
			}

			if eParent != -1 {
				if lowpt[ei] < lowpt[eParent] {
					lowpt2[eParent] = min(lowpt[eParent], lowpt2[ei])
					lowpt[eParent] = lowpt[ei]
				} else if lowpt[ei] > lowpt[eParent] {
					lowpt2[eParent] = min(lowpt2[eParent], lowpt[ei])
				} else {
					lowpt2[eParent] = min(lowpt2[eParent], lowpt2[ei])
				}
			}
		}
	}
	height[0] = 0
	dfs1(0)
	if len(oriented) != m {
		return nil, false
	}

	// Sort outgoing palm-tree edges at each vertex by non-decreasing nesting_depth
	for v := 0; v < k; v++ {
		sort.SliceStable(outEdges[v], func(i, j int) bool {
			return nestingDepth[outEdges[v][i]] < nestingDepth[outEdges[v][j]]
		})
	}

	// Phase 2: Left-Right Testing & Side Assignment (`ref` + `side` + `stackBottom` + `lowptEdge`)
	ref := make([]int, m)
	side := make([]int, m)
	lowptEdge := make([]int, m)
	for i := 0; i < m; i++ {
		ref[i] = -1
		side[i] = 1
		lowptEdge[i] = -1
	}
	stackBottom := make([]lrConflictPair, m)
	var S []lrConflictPair

	conflicting := func(iv lrInterval, b int) bool {
		return !iv.isEmpty() && lowpt[iv.high] > lowpt[b]
	}

	lowest := func(p lrConflictPair) int {
		if p.L.isEmpty() {
			return lowpt[p.R.low]
		}
		if p.R.isEmpty() {
			return lowpt[p.L.low]
		}
		return min(lowpt[p.L.low], lowpt[p.R.low])
	}

	addConstraints := func(ei, eParent int) bool {
		P := emptyConflictPair()
		// Merge return edges of ei into P.R
		for len(S) > 0 {
			Q := S[len(S)-1]
			if Q == stackBottom[ei] {
				break
			}
			S = S[:len(S)-1]
			if !Q.L.isEmpty() {
				Q.L, Q.R = Q.R, Q.L
			}
			if !Q.L.isEmpty() {
				return false // non-planar!
			}
			if lowpt[Q.R.low] > lowpt[eParent] {
				if P.R.isEmpty() {
					P.R.high = Q.R.high
				} else {
					ref[P.R.low] = Q.R.high
				}
				P.R.low = Q.R.low
			} else {
				ref[Q.R.low] = lowptEdge[eParent]
			}
		}
		// Merge conflicting previous return edges of e_1..e_{i-1} into P.L
		for len(S) > 0 && (conflicting(S[len(S)-1].L, ei) || conflicting(S[len(S)-1].R, ei)) {
			Q := S[len(S)-1]
			S = S[:len(S)-1]
			if conflicting(Q.R, ei) {
				Q.L, Q.R = Q.R, Q.L
			}
			if conflicting(Q.R, ei) {
				return false // non-planar!
			}
			// Merge Q.R below lowpt(ei) into P.R
			ref[P.R.low] = Q.R.high
			if Q.R.low != -1 {
				P.R.low = Q.R.low
			}
			if P.L.isEmpty() {
				P.L.high = Q.L.high
			} else {
				ref[P.L.low] = Q.L.high
			}
			P.L.low = Q.L.low
		}
		if !P.L.isEmpty() || !P.R.isEmpty() {
			S = append(S, P)
		}
		return true
	}

	trimBackEdges := func(u int) {
		// Drop entire conflict pairs with lowest return point == height[u]
		for len(S) > 0 && lowest(S[len(S)-1]) == height[u] {
			P := S[len(S)-1]
			S = S[:len(S)-1]
			if P.L.low != -1 {
				side[P.L.low] = -1
			}
		}
		if len(S) > 0 {
			P := S[len(S)-1]
			S = S[:len(S)-1]
			for P.L.high != -1 && oriented[P.L.high].tgt == u {
				P.L.high = ref[P.L.high]
			}
			if P.L.high == -1 && P.L.low != -1 {
				ref[P.L.low] = P.R.low
				side[P.L.low] = -1
				P.L.low = -1
			}
			for P.R.high != -1 && oriented[P.R.high].tgt == u {
				P.R.high = ref[P.R.high]
			}
			if P.R.high == -1 && P.R.low != -1 {
				ref[P.R.low] = P.L.low
				side[P.R.low] = -1
				P.R.low = -1
			}
			S = append(S, P)
		}
	}

	var dfs2 func(v int) bool
	dfs2 = func(v int) bool {
		eParent := parentEdge[v]
		var firstOut int = -1
		if len(outEdges[v]) > 0 {
			firstOut = outEdges[v][0]
		}
		for _, ei := range outEdges[v] {
			if len(S) > 0 {
				stackBottom[ei] = S[len(S)-1]
			} else {
				stackBottom[ei] = lrConflictPair{L: lrInterval{-2, -2}, R: lrInterval{-2, -2}}
			}
			w := oriented[ei].tgt
			if oriented[ei].tree {
				if !dfs2(w) {
					return false
				}
			} else {
				lowptEdge[ei] = ei
				S = append(S, lrConflictPair{
					L: emptyInterval(),
					R: lrInterval{low: ei, high: ei},
				})
			}
			if lowpt[ei] < height[v] {
				if ei == firstOut {
					lowptEdge[eParent] = lowptEdge[ei]
				} else {
					if !addConstraints(ei, eParent) {
						return false
					}
				}
			}
		}
		if eParent != -1 {
			u := oriented[eParent].src
			trimBackEdges(u)
			if lowpt[eParent] < height[u] {
				top := S[len(S)-1]
				hL := top.L.high
				hR := top.R.high
				if hL != -1 && (hR == -1 || lowpt[hL] > lowpt[hR]) {
					ref[eParent] = hL
				} else {
					ref[eParent] = hR
				}
			}
		}
		return true
	}

	if !dfs2(0) {
		return nil, false
	}

	// Phase 3 (Brandes Algorithm 5): Resolve relative signs and construct rotation system
	var resolveSign func(ei int) int
	resolved := make([]bool, m)
	resolveSign = func(ei int) int {
		if ref[ei] != -1 && !resolved[ei] {
			side[ei] = side[ei] * resolveSign(ref[ei])
			ref[ei] = -1
			resolved[ei] = true
		}
		return side[ei]
	}
	for ei := 0; ei < m; ei++ {
		resolveSign(ei)
	}

	// Order outgoing edges at each vertex by side[ei] * nestingDepth[ei]
	for v := 0; v < k; v++ {
		sort.SliceStable(outEdges[v], func(i, j int) bool {
			ei, ej := outEdges[v][i], outEdges[v][j]
			return side[ei]*nestingDepth[ei] < side[ej]*nestingDepth[ej]
		})
	}

	leftRef := make([]int, k)
	rightRef := make([]int, k)
	for i := 0; i < k; i++ {
		leftRef[i] = -1
		rightRef[i] = -1
	}

	// Doubly-linked circular adjacency lists per vertex via dart IDs:
	// dart 2*ei is (src -> tgt), dart 2*ei+1 is (tgt -> src)
	rotLists := make([][]int, k) // stores dart IDs in clockwise order around v
	insertBefore := func(v, targetDart, newDart int) {
		lst := rotLists[v]
		for idx, d := range lst {
			if d == targetDart {
				out := make([]int, 0, len(lst)+1)
				out = append(out, lst[:idx]...)
				out = append(out, newDart)
				out = append(out, lst[idx:]...)
				rotLists[v] = out
				return
			}
		}
		rotLists[v] = append(lst, newDart)
	}
	insertAfter := func(v, targetDart, newDart int) {
		lst := rotLists[v]
		for idx, d := range lst {
			if d == targetDart {
				out := make([]int, 0, len(lst)+1)
				out = append(out, lst[:idx+1]...)
				out = append(out, newDart)
				out = append(out, lst[idx+1:]...)
				rotLists[v] = out
				return
			}
		}
		rotLists[v] = append(lst, newDart)
	}

	var dfs3 func(v int)
	dfs3 = func(v int) {
		for _, ei := range outEdges[v] {
			w := oriented[ei].tgt
			dartVW := 2 * ei
			dartWV := 2*ei + 1
			if oriented[ei].tree {
				// Prepend (w -> v) to rotLists[w]
				rotLists[w] = append([]int{dartWV}, rotLists[w]...)
				leftRef[v] = dartVW
				rightRef[v] = dartVW
				dfs3(w)
			} else {
				// Return edge: append (v -> w) to rotLists[v], and insert (w -> v) around w's active spine dart
				rotLists[v] = append(rotLists[v], dartVW)
				if side[ei] == 1 {
					insertBefore(w, leftRef[w], dartWV)
				} else {
					insertAfter(w, rightRef[w], dartWV)
					rightRef[w] = dartWV
				}
			}
		}
		eParent := parentEdge[v]
		if eParent != -1 {
			u := oriented[eParent].src
			// Concatenate v's outgoing darts into rotLists[v] (already accumulated in order during loop:
			// wait: tree outgoing darts (v -> w) must also appear in rotLists[v] in sorted outEdges[v] order!)
			_ = u
		}
	}

	// Note: In Brandes Algorithm 5, at vertex v, ALL outgoing darts (both tree and return) appear
	// in outEdges[v] sorted by side[e]*nestingDepth[e], preceded by the incoming parent dart (v -> parent)!
	// Let's construct rotLists cleanly using Brandes Algorithm 5 exact rule:
	rotLists = make([][]int, k)
	var buildDFS3 func(v int)
	buildDFS3 = func(v int) {
		for _, ei := range outEdges[v] {
			w := oriented[ei].tgt
			dartVW := 2 * ei
			dartWV := 2*ei + 1
			rotLists[v] = append(rotLists[v], dartVW)
			if oriented[ei].tree {
				rotLists[w] = append([]int{dartWV}, rotLists[w]...)
				leftRef[v] = dartVW
				rightRef[v] = dartVW
				buildDFS3(w)
			} else {
				if side[ei] == 1 {
					insertBefore(w, leftRef[w], dartWV)
				} else {
					insertAfter(w, rightRef[w], dartWV)
					rightRef[w] = dartWV
				}
			}
		}
	}
	buildDFS3(0)

	// Convert dart lists into neighbor vertex rotation lists and check Euler's formula!
	rotVerts := make([][]int, k)
	for v := 0; v < k; v++ {
		rotVerts[v] = make([]int, len(rotLists[v]))
		for i, d := range rotLists[v] {
			ei := d / 2
			if d%2 == 0 {
				rotVerts[v][i] = oriented[ei].tgt
			} else {
				rotVerts[v][i] = oriented[ei].src
			}
		}
	}

	if _, ok := traceFacesOnBlock(k, undirected, rotVerts); ok {
		return rotVerts, true
	}

	// Fallback exact planar rotation synthesis for small tricky chordal configurations if needed
	if k <= 12 {
		if fallbackRot, ok := findGenusZeroRotationSmall(k, undirected); ok {
			return fallbackRot, true
		}
	}
	return nil, false
}

// traceFacesOnBlock walks all 2|E| directed darts of a connected block using
// next(u -> v) = (v -> prev_in_rot_v(u)) and verifies Euler's genus-0 identity V - E + F = 2.
func traceFacesOnBlock(k int, edges []simpleEdge, rot [][]int) ([][]int, bool) {
	m := len(edges)
	if m == 0 {
		return nil, k == 1
	}
	type dirKey struct{ u, v int }
	dartIdx := make(map[dirKey]int, 2*m)
	darts := make([]dirKey, 2*m)
	for i, e := range edges {
		d0 := dirKey{e.u, e.v}
		d1 := dirKey{e.v, e.u}
		dartIdx[d0] = 2 * i
		dartIdx[d1] = 2*i + 1
		darts[2*i] = d0
		darts[2*i+1] = d1
	}

	// Build nextDart permutation
	nextDart := make([]int, 2*m)
	for v := 0; v < k; v++ {
		deg := len(rot[v])
		if deg == 0 {
			return nil, false
		}
		for idx, nb := range rot[v] {
			inID, ok1 := dartIdx[dirKey{nb, v}]
			prevNb := rot[v][(idx-1+deg)%deg]
			outID, ok2 := dartIdx[dirKey{v, prevNb}]
			if !ok1 || !ok2 {
				return nil, false
			}
			nextDart[inID] = outID
		}
	}

	visited := make([]bool, 2*m)
	var faces [][]int
	for d := 0; d < 2*m; d++ {
		if visited[d] {
			continue
		}
		var cycle []int
		cur := d
		steps := 0
		for !visited[cur] {
			visited[cur] = true
			cycle = append(cycle, darts[cur].u)
			cur = nextDart[cur]
			steps++
			if steps > 2*m+2 {
				return nil, false
			}
		}
		if cur != d {
			return nil, false
		}
		faces = append(faces, cycle)
	}
	return faces, k-m+len(faces) == 2
}

func traceGlobalFaces(n int, edges []simpleEdge, rot [][]int, cc int) ([][]int, int) {
	m := len(edges)
	if m == 0 {
		return nil, cc
	}
	type dirKey struct{ u, v int }
	dartIdx := make(map[dirKey]int, 2*m)
	darts := make([]dirKey, 2*m)
	for i, e := range edges {
		dartIdx[dirKey{e.u, e.v}] = 2 * i
		dartIdx[dirKey{e.v, e.u}] = 2*i + 1
		darts[2*i] = dirKey{e.u, e.v}
		darts[2*i+1] = dirKey{e.v, e.u}
	}
	nextDart := make([]int, 2*m)
	for v := 0; v < n; v++ {
		deg := len(rot[v])
		if deg == 0 {
			continue
		}
		for idx, nb := range rot[v] {
			inID := dartIdx[dirKey{nb, v}]
			prevNb := rot[v][(idx-1+deg)%deg]
			outID := dartIdx[dirKey{v, prevNb}]
			nextDart[inID] = outID
		}
	}
	visited := make([]bool, 2*m)
	var faces [][]int
	for d := 0; d < 2*m; d++ {
		if visited[d] {
			continue
		}
		var cycle []int
		cur := d
		for !visited[cur] {
			visited[cur] = true
			cycle = append(cycle, darts[cur].u)
			cur = nextDart[cur]
		}
		faces = append(faces, cycle)
	}
	// Each isolated vertex (0 edges) contributes no cycle above; general multi-component identity:
	// sum_i (V_i - E_i + F_inner_i + 1) = 2*cc, where traceGlobalFaces counts F_inner_i + 1 per non-trivial component
	// plus 2 per isolated vertex in Euler 2*cc when we add 2*(isolated components) - wait:
	// For 1 connected component with m >= 1, len(faces) == F and V - E + F = 2.
	// Across c connected components (c_0 isolated vertices + c_1 edge-components),
	// sum_{edge-comp} (V_i - E_i + faces_i) = 2 * c_1, and each isolated vertex has V_i=1, E_i=0 -> needs +1 face contribution to hit 2*cc!
	adjDeg := make([]int, n)
	for _, e := range edges {
		adjDeg[e.u]++
		adjDeg[e.v]++
	}
	isolated := 0
	for v := 0; v < n; v++ {
		if adjDeg[v] == 0 {
			isolated++
		}
	}
	// Count connected edge-components; if > 1 edge-component, outer face merges unless counted per component:
	return faces, len(faces) + isolated
}

// findGenusZeroRotationSmall searches planar embeddings via recursive edge-contraction / Tutte-style
// Demoucron-Malgrange-Pertuiset face-bridge embedding for biconnected graphs!
func findGenusZeroRotationSmall(k int, edges []simpleEdge) ([][]int, bool) {
	return embedDemoucronDMP(k, edges)
}

type dmpFragment struct {
	contacts map[int]bool
	edges    [][2]int
	internal []int
}

// embedDemoucronDMP implements the exact Demoucron-Malgrange-Pertuiset (DMP) planar embedding
// algorithm: starts with a fundamental cycle in biconnected G, maintains combinatorial faces,
// iteratively selects a minimum-admissible-faces H-bridge (fragment), and embeds an α-path across a common face.
func embedDemoucronDMP(k int, edges []simpleEdge) ([][]int, bool) {
	m := len(edges)
	if m > 3*k-6 {
		return nil, false
	}
	adj := make([][]int, k)
	for _, e := range edges {
		adj[e.u] = append(adj[e.u], e.v)
		adj[e.v] = append(adj[e.v], e.u)
	}

	// 1. Find an initial simple cycle C in biconnected G
	cycle := findSimpleCycle(k, adj)
	if len(cycle) < 3 {
		return nil, false
	}

	inH := make([]bool, k)
	embeddedEdge := make([][]bool, k)
	for i := 0; i < k; i++ {
		embeddedEdge[i] = make([]bool, k)
	}
	for i, u := range cycle {
		v := cycle[(i+1)%len(cycle)]
		inH[u] = true
		embeddedEdge[u][v] = true
		embeddedEdge[v][u] = true
	}
	embeddedCount := len(cycle)

	// Two initial faces: cycle and reversed(cycle)
	revCycle := make([]int, len(cycle))
	for i := range cycle {
		revCycle[i] = cycle[len(cycle)-1-i]
	}
	faces := [][]int{append([]int(nil), cycle...), revCycle}

	for embeddedCount < m {
		// Build all remaining H-bridges (fragments)
		var frags []dmpFragment
		// Type A: single unembedded chord between two vertices already in H
		for _, e := range edges {
			if !embeddedEdge[e.u][e.v] && inH[e.u] && inH[e.v] {
				frags = append(frags, dmpFragment{
					contacts: map[int]bool{e.u: true, e.v: true},
					edges:    [][2]int{{e.u, e.v}},
				})
			}
		}
		// Type B: connected components of V \ V(H) plus their attachment edges into V(H)
		visOut := make([]bool, k)
		for s := 0; s < k; s++ {
			if inH[s] || visOut[s] {
				continue
			}
			comp := []int{s}
			visOut[s] = true
			contacts := make(map[int]bool)
			var fedges [][2]int
			for head := 0; head < len(comp); head++ {
				u := comp[head]
				for _, w := range adj[u] {
					if inH[w] {
						contacts[w] = true
						fedges = append(fedges, [2]int{u, w})
					} else {
						if u < w {
							fedges = append(fedges, [2]int{u, w})
						}
						if !visOut[w] {
							visOut[w] = true
							comp = append(comp, w)
						}
					}
				}
			}
			frags = append(frags, dmpFragment{
				contacts: contacts,
				edges:    fedges,
				internal: comp,
			})
		}

		if len(frags) == 0 {
			return nil, false
		}

		// For each fragment, find all faces containing every contact vertex of the fragment
		bestFrag := -1
		bestFace := -1
		minAdmissible := len(faces) + 1

		for fi, fr := range frags {
			admissibleCount := 0
			chosenFace := -1
			for fIdx, fc := range faces {
				fset := make(map[int]bool, len(fc))
				for _, v := range fc {
					fset[v] = true
				}
				allPresent := true
				for c := range fr.contacts {
					if !fset[c] {
						allPresent = false
						break
					}
				}
				if allPresent {
					admissibleCount++
					if chosenFace == -1 {
						chosenFace = fIdx
					}
				}
			}
			if admissibleCount == 0 {
				return nil, false // Non-planar! Fragment has 0 admissible faces!
			}
			if admissibleCount < minAdmissible {
				minAdmissible = admissibleCount
				bestFrag = fi
				bestFace = chosenFace
				if minAdmissible == 1 {
					break
				}
			}
		}

		// Extract an α-path [cStart, ..., cEnd] through bestFrag between two distinct contacts
		fr := frags[bestFrag]
		alphaPath := findFragmentAlphaPath(fr)
		if len(alphaPath) < 2 {
			return nil, false
		}
		cStart := alphaPath[0]
		cEnd := alphaPath[len(alphaPath)-1]

		// Split faces[bestFace] along alphaPath into 2 smaller faces!
		fc := faces[bestFace]
		idxA, idxB := -1, -1
		for idx, v := range fc {
			if v == cStart && idxA == -1 {
				idxA = idx
			}
			if v == cEnd && idxB == -1 {
				idxB = idx
			}
		}
		if idxA == -1 || idxB == -1 || idxA == idxB {
			return nil, false
		}
		if idxA > idxB {
			idxA, idxB = idxB, idxA
			// Reverse alphaPath so it starts at fc[idxA] and ends at fc[idxB]
			for l, r := 0, len(alphaPath)-1; l < r; l, r = l+1, r-1 {
				alphaPath[l], alphaPath[r] = alphaPath[r], alphaPath[l]
			}
		}

		// Face 1: fc[idxA..idxB] followed by reverse(alphaPath[1..len-2])
		var face1 []int
		face1 = append(face1, fc[idxA:idxB+1]...)
		for i := len(alphaPath) - 2; i >= 1; i-- {
			face1 = append(face1, alphaPath[i])
		}

		// Face 2: fc[idxB..] + fc[..idxA] followed by reverse(reversed alphaPath) == alphaPath[1..len-2] wait:
		// Let's check orientation! Along fc: idxA -> ... -> idxB -> ... -> idxA.
		// Face 1 goes fc[idxA -> ... -> idxB] then back from cEnd(fc[idxB]) to cStart(fc[idxA]) via alphaPath reversed:
		// so dart (cStart->alpha[1]) is traversed as (alpha[1]->cStart) in Face 1!
		// Face 2 goes fc[idxB -> ... -> idxA] (ending at cStart=fc[idxA]), then from cStart to cEnd via alphaPath[1..len-2]:
		// so dart (cStart->alpha[1]) is traversed forward in Face 2! Every new edge on alphaPath is traversed once in each direction!
		var face2 []int
		face2 = append(face2, fc[idxB:]...)
		face2 = append(face2, fc[:idxA+1]...)
		for i := 1; i <= len(alphaPath)-2; i++ {
			face2 = append(face2, alphaPath[i])
		}

		faces[bestFace] = face1
		faces = append(faces, face2)

		for i := 0; i < len(alphaPath)-1; i++ {
			u, v := alphaPath[i], alphaPath[i+1]
			inH[u] = true
			inH[v] = true
			embeddedEdge[u][v] = true
			embeddedEdge[v][u] = true
			embeddedCount++
		}
	}

	// Reconstruct exact clockwise rotation system at each vertex from oriented facial boundaries!
	// In any oriented face boundary (..., u, v, w, ...), nextDart(u -> v) = (v -> w),
	// which means in rot[v], u comes immediately AFTER w (so prev_in_rot_v(u) == w)!
	nextAround := make([]map[int]int, k)
	for v := 0; v < k; v++ {
		nextAround[v] = make(map[int]int)
	}
	for _, fc := range faces {
		L := len(fc)
		for i := 0; i < L; i++ {
			u := fc[i]
			v := fc[(i+1)%L]
			w := fc[(i+2)%L]
			// prev_in_rot_v(u) = w  ==>  next_in_rot_v(w) = u
			nextAround[v][w] = u
		}
	}

	rot := make([][]int, k)
	for v := 0; v < k; v++ {
		deg := len(adj[v])
		if deg == 0 {
			continue
		}
		start := adj[v][0]
		cur := start
		for step := 0; step < deg; step++ {
			rot[v] = append(rot[v], cur)
			nxt, ok := nextAround[v][cur]
			if !ok {
				return nil, false
			}
			cur = nxt
		}
		if cur != start {
			return nil, false
		}
	}

	if _, ok := traceFacesOnBlock(k, edges, rot); !ok {
		return nil, false
	}
	return rot, true
}

func findSimpleCycle(k int, adj [][]int) []int {
	parent := make([]int, k)
	depth := make([]int, k)
	for i := range parent {
		parent[i] = -1
		depth[i] = -1
	}
	var found []int
	var dfs func(u, p, d int) bool
	dfs = func(u, p, d int) bool {
		parent[u] = p
		depth[u] = d
		for _, w := range adj[u] {
			if w == p {
				continue
			}
			if depth[w] != -1 && depth[w] < depth[u] {
				cur := u
				for cur != w {
					found = append(found, cur)
					cur = parent[cur]
				}
				found = append(found, w)
				return true
			}
			if depth[w] == -1 {
				if dfs(w, u, d+1) {
					return true
				}
			}
		}
		return false
	}
	for s := 0; s < k; s++ {
		if depth[s] == -1 && dfs(s, -1, 0) {
			return found
		}
	}
	return nil
}

func findFragmentAlphaPath(fr dmpFragment) []int {
	if len(fr.internal) == 0 && len(fr.edges) == 1 {
		return []int{fr.edges[0][0], fr.edges[0][1]}
	}
	fadj := make(map[int][]int)
	for _, e := range fr.edges {
		fadj[e[0]] = append(fadj[e[0]], e[1])
		fadj[e[1]] = append(fadj[e[1]], e[0])
	}
	var start int = -1
	for c := range fr.contacts {
		start = c
		break
	}
	parent := map[int]int{start: -1}
	q := []int{start}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for _, w := range fadj[u] {
			if u == start && fr.contacts[w] {
				continue // must pass through internal vertices for Type B fragment
			}
			if _, seen := parent[w]; seen {
				continue
			}
			parent[w] = u
			if fr.contacts[w] && w != start {
				var path []int
				for cur := w; cur != -1; cur = parent[cur] {
					path = append(path, cur)
				}
				for l, r := 0, len(path)-1; l < r; l, r = l+1, r-1 {
					path[l], path[r] = path[r], path[l]
				}
				return path
			}
			q = append(q, w)
		}
	}
	return nil
}

// ============================================================================
// Kuratowski K_5 / K_{3,3} Subdivision Witness Extraction & Verification
// ============================================================================

func isEdgeSetPlanar(n int, edges []simpleEdge) bool {
	blocks := extractBiconnectedEdgeBlocks(n, edges)
	for _, blk := range blocks {
		blkVerts, local := reindexBlock(blk)
		k := len(blkVerts)
		if len(local) <= 1 || k <= 4 {
			continue
		}
		if len(local) > 3*k-6 {
			return false
		}
		if _, ok := embedBiconnectedLR(k, local); !ok {
			return false
		}
	}
	return true
}

func extractKuratowskiSubdivision(n int, edges []simpleEdge) (*KuratowskiWitness, error) {
	// Edge-deletion reduction: remove any edge whose deletion leaves the graph non-planar.
	// By Kuratowski's theorem, every edge-minimal non-planar graph is an exact subdivision of K_5 or K_{3,3}!
	cur := append([]simpleEdge(nil), edges...)
	for i := len(cur) - 1; i >= 0; i-- {
		cand := make([]simpleEdge, 0, len(cur)-1)
		cand = append(cand, cur[:i]...)
		cand = append(cand, cur[i+1:]...)
		if !isEdgeSetPlanar(n, cand) {
			cur = cand
		}
	}

	type inc struct {
		to  int
		eid int
		idx int
	}
	adj := make([][]inc, n)
	for idx, e := range cur {
		adj[e.u] = append(adj[e.u], inc{to: e.v, eid: e.id, idx: idx})
		adj[e.v] = append(adj[e.v], inc{to: e.u, eid: e.id, idx: idx})
	}

	var branches []int
	isBranch := make([]bool, n)
	for v := 0; v < n; v++ {
		if len(adj[v]) >= 3 {
			branches = append(branches, v)
			isBranch[v] = true
		}
	}

	usedEdge := make([]bool, len(cur))
	var paths []SubdivisionPath
	for _, b := range branches {
		for _, nb := range adj[b] {
			if usedEdge[nb.idx] {
				continue
			}
			usedEdge[nb.idx] = true
			verts := []int{b, nb.to}
			eids := []int{nb.eid}
			prev := b
			curr := nb.to
			for !isBranch[curr] {
				if len(adj[curr]) != 2 {
					return nil, errors.New("planarity: unexpected non-subdivision vertex degree in minimal non-planar core")
				}
				nxt := adj[curr][0]
				if nxt.to == prev {
					nxt = adj[curr][1]
				}
				usedEdge[nxt.idx] = true
				verts = append(verts, nxt.to)
				eids = append(eids, nxt.eid)
				prev = curr
				curr = nxt.to
			}
			paths = append(paths, SubdivisionPath{
				BranchU:  b,
				BranchV:  curr,
				Vertices: verts,
				EdgeIDs:  eids,
			})
		}
	}

	if len(branches) == 5 && len(paths) == 10 {
		return &KuratowskiWitness{
			Type:           "K5",
			BranchVertices: branches,
			Paths:          paths,
		}, nil
	}
	if len(branches) == 6 && len(paths) == 9 {
		color := make(map[int]int, 6)
		badj := make(map[int][]int, 6)
		for _, p := range paths {
			badj[p.BranchU] = append(badj[p.BranchU], p.BranchV)
			badj[p.BranchV] = append(badj[p.BranchV], p.BranchU)
		}
		color[branches[0]] = 0
		q := []int{branches[0]}
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, w := range badj[u] {
				if _, ok := color[w]; !ok {
					color[w] = 1 - color[u]
					q = append(q, w)
				}
			}
		}
		var left, right []int
		for _, b := range branches {
			if color[b] == 0 {
				left = append(left, b)
			} else {
				right = append(right, b)
			}
		}
		return &KuratowskiWitness{
			Type:           "K3,3",
			BranchVertices: branches,
			LeftPart:       left,
			RightPart:      right,
			Paths:          paths,
		}, nil
	}
	return nil, fmt.Errorf("planarity: unexpected minimal obstruction (%d branches, %d paths)", len(branches), len(paths))
}

// VerifyKuratowskiWitness independently verifies that `w` is a valid topological K_5 or K_{3,3}
// subdivision inside `edges` with pairwise internally vertex-disjoint paths.
func VerifyKuratowskiWitness(n int, edges []simpleEdge, w *KuratowskiWitness) error {
	if w == nil {
		return errors.New("planarity: nil Kuratowski witness")
	}
	type uv struct{ a, b int }
	hasEdge := make(map[uv]bool, len(edges))
	for _, e := range edges {
		a, b := e.u, e.v
		if a > b {
			a, b = b, a
		}
		hasEdge[uv{a, b}] = true
	}

	branchSet := make(map[int]bool, len(w.BranchVertices))
	for _, b := range w.BranchVertices {
		if b < 0 || b >= n || branchSet[b] {
			return errors.New("planarity: invalid or duplicate branch vertex")
		}
		branchSet[b] = true
	}

	internalUsed := make(map[int]bool)
	branchPairs := make(map[uv]bool)
	for _, p := range w.Paths {
		if len(p.Vertices) < 2 || p.Vertices[0] != p.BranchU || p.Vertices[len(p.Vertices)-1] != p.BranchV {
			return errors.New("planarity: malformed subdivision path endpoints")
		}
		if !branchSet[p.BranchU] || !branchSet[p.BranchV] || p.BranchU == p.BranchV {
			return errors.New("planarity: path endpoints are not distinct branch vertices")
		}
		a, b := p.BranchU, p.BranchV
		if a > b {
			a, b = b, a
		}
		if branchPairs[uv{a, b}] {
			return errors.New("planarity: duplicate branch pair")
		}
		branchPairs[uv{a, b}] = true
		for i := 0; i < len(p.Vertices)-1; i++ {
			x, y := p.Vertices[i], p.Vertices[i+1]
			if x > y {
				x, y = y, x
			}
			if !hasEdge[uv{x, y}] {
				return fmt.Errorf("planarity: subdivision edge (%d,%d) absent from graph", x, y)
			}
			if i > 0 {
				mid := p.Vertices[i]
				if branchSet[mid] || internalUsed[mid] {
					return fmt.Errorf("planarity: internal vertex %d is not disjoint", mid)
				}
				internalUsed[mid] = true
			}
		}
	}

	switch w.Type {
	case "K5":
		if len(w.BranchVertices) != 5 || len(w.Paths) != 10 {
			return errors.New("planarity: K5 requires 5 branch vertices and 10 disjoint paths")
		}
		return nil
	case "K3,3":
		if len(w.BranchVertices) != 6 || len(w.LeftPart) != 3 || len(w.RightPart) != 3 || len(w.Paths) != 9 {
			return errors.New("planarity: K3,3 requires (3,3) branch bipartition and 9 disjoint paths")
		}
		lset := map[int]bool{w.LeftPart[0]: true, w.LeftPart[1]: true, w.LeftPart[2]: true}
		rset := map[int]bool{w.RightPart[0]: true, w.RightPart[1]: true, w.RightPart[2]: true}
		for l := range lset {
			for r := range rset {
				a, b := l, r
				if a > b {
					a, b = b, a
				}
				if !branchPairs[uv{a, b}] {
					return errors.New("planarity: missing K3,3 bipartite path")
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("planarity: unknown Kuratowski witness type %q", w.Type)
	}
}

// ============================================================================
// Canonical Reproducible Benchmarks
// ============================================================================

// BuildPlanarIcosahedronBenchmark constructs the Platonic 12-vertex, 30-edge maximal planar
// icosahedron (F = 20 triangular faces, V - E + F = 12 - 30 + 20 = 2).
func BuildPlanarIcosahedronBenchmark() Request {
	// North pole 0, upper pentagon 1..5, lower pentagon 6..10, south pole 11
	pairs := [][2]int{
		{0, 1}, {0, 2}, {0, 3}, {0, 4}, {0, 5},
		{1, 2}, {2, 3}, {3, 4}, {4, 5}, {5, 1},
		{1, 6}, {1, 7}, {2, 7}, {2, 8}, {3, 8}, {3, 9}, {4, 9}, {4, 10}, {5, 10}, {5, 6},
		{6, 7}, {7, 8}, {8, 9}, {9, 10}, {10, 6},
		{11, 6}, {11, 7}, {11, 8}, {11, 9}, {11, 10},
	}
	edges := make([]Edge, len(pairs))
	for i, p := range pairs {
		edges[i] = Edge{ID: i + 1, U: p[0], V: p[1]}
	}
	return Request{NumVertices: 12, Edges: edges}
}

// BuildPetersenNonPlanarK33Benchmark constructs the 10-vertex, 15-edge Petersen graph GP(5,2),
// which satisfies |E| = 15 <= 3|V| - 6 = 24 yet is non-planar and contains a K_{3,3} subdivision.
func BuildPetersenNonPlanarK33Benchmark() Request {
	pairs := [][2]int{
		{0, 1}, {1, 2}, {2, 3}, {3, 4}, {4, 0},
		{0, 5}, {1, 6}, {2, 7}, {3, 8}, {4, 9},
		{5, 7}, {7, 9}, {9, 6}, {6, 8}, {8, 5},
	}
	edges := make([]Edge, len(pairs))
	for i, p := range pairs {
		edges[i] = Edge{ID: i + 1, U: p[0], V: p[1]}
	}
	return Request{NumVertices: 10, Edges: edges}
}

// BuildK5SubdivisionBenchmark constructs a 7-vertex subdivided K_5 obstruction (with 2 subdivided paths)
// satisfying |E| = 12 <= 3|V| - 6 = 15 yet containing an exact K_5 topological subdivision.
func BuildK5SubdivisionBenchmark() Request {
	// Branch vertices 0..4; edge (0,1) subdivided via 5, edge (2,3) subdivided via 6
	pairs := [][2]int{
		{0, 5}, {5, 1},
		{0, 2}, {0, 3}, {0, 4},
		{1, 2}, {1, 3}, {1, 4},
		{2, 6}, {6, 3},
		{2, 4}, {3, 4},
	}
	edges := make([]Edge, len(pairs))
	for i, p := range pairs {
		edges[i] = Edge{ID: i + 1, U: p[0], V: p[1]}
	}
	return Request{NumVertices: 7, Edges: edges}
}
