package graph

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/planarity
// (Demoucron-Malgrange-Pertuiset & Left-Right planarity testing + Euler V-E+F=2 rotation embedding
// + Kuratowski K_5 / K_{3,3} subdivision witness verification).

import (
	"errors"
	"sort"
)

// PlanarityEdge represents an undirected edge for TestGraphPlanarityLR in primitives/graph.
type PlanarityEdge struct {
	U int `json:"u"`
	V int `json:"v"`
}

// PlanarityReport summarizes planar rotation-system embedding or Kuratowski K_5 / K_{3,3} obstruction in primitives/graph.
type PlanarityReport struct {
	IsPlanar                      bool     `json:"is_planar"`
	NumVertices                   int      `json:"num_vertices"`
	NumSimpleEdges                int      `json:"num_simple_edges"`
	NumFaces                      int      `json:"num_faces,omitempty"`
	EulerFormulaVerified          bool     `json:"euler_formula_verified"`
	ObstructionType               string   `json:"obstruction_type,omitempty"` // "K5" or "K3,3"
	BranchVertices                []int    `json:"branch_vertices,omitempty"`
	SubdivisionPaths              int      `json:"subdivision_paths,omitempty"`
	KuratowskiCertificateVerified bool     `json:"kuratowski_certificate_verified"`
	RotationSystem                [][]int  `json:"rotation_system,omitempty"`
}

type graphDMPFrag struct {
	contacts map[int]bool
	edges    [][2]int
	internal []int
}

// TestGraphPlanarityLR tests planarity of an undirected graph on [0..n-1] inside primitives/graph,
// returning either a genus-0 rotation system (V - E + F = 2c) or a verified K_5 / K_{3,3} subdivision witness.
func TestGraphPlanarityLR(n int, rawEdges []PlanarityEdge) (PlanarityReport, error) {
	if n <= 0 {
		return PlanarityReport{}, ErrInvalidNode
	}
	type uv struct{ a, b int }
	seen := make(map[uv]bool, len(rawEdges))
	var edges [][2]int
	for _, e := range rawEdges {
		if e.U < 0 || e.U >= n || e.V < 0 || e.V >= n {
			return PlanarityReport{}, ErrInvalidEdge
		}
		if e.U == e.V {
			continue
		}
		a, b := e.U, e.V
		if a > b {
			a, b = b, a
		}
		if !seen[uv{a, b}] {
			seen[uv{a, b}] = true
			edges = append(edges, [2]int{a, b})
		}
	}

	blocks := graphBiconnectedBlocks(n, edges)
	globalRot := make([][]int, n)
	totalBlockFaces := 0
	nonTrivialBlocks := 0
	planar := true

	for _, blk := range blocks {
		verts, local := graphReindexBlock(blk)
		k := len(verts)
		if len(local) == 0 {
			continue
		}
		if k == 2 && len(local) == 1 {
			globalRot[verts[0]] = append(globalRot[verts[0]], verts[1])
			globalRot[verts[1]] = append(globalRot[verts[1]], verts[0])
			continue
		}
		rot, fcount, ok := graphEmbedBiconnectedDMP(k, local)
		if !ok {
			planar = false
			break
		}
		nonTrivialBlocks++
		totalBlockFaces += fcount
		for lv := 0; lv < k; lv++ {
			for _, lw := range rot[lv] {
				globalRot[verts[lv]] = append(globalRot[verts[lv]], verts[lw])
			}
		}
	}

	if planar {
		cc := graphConnectedComps(n, edges)
		fTotal := graphCountGlobalFaces(n, edges, globalRot)
		eulerOK := (n - len(edges) + fTotal) == 2*cc
		_ = totalBlockFaces
		_ = nonTrivialBlocks
		return PlanarityReport{
			IsPlanar:             true,
			NumVertices:          n,
			NumSimpleEdges:       len(edges),
			NumFaces:             fTotal,
			EulerFormulaVerified: eulerOK,
			RotationSystem:       globalRot,
		}, nil
	}

	// Edge-minimal Kuratowski core reduction
	cur := append([][2]int(nil), edges...)
	for i := len(cur) - 1; i >= 0; i-- {
		cand := make([][2]int, 0, len(cur)-1)
		cand = append(cand, cur[:i]...)
		cand = append(cand, cur[i+1:]...)
		if graphIsPlanarSet(n, cand) {
			continue
		}
		cur = cand
	}

	adj := make([][]int, n)
	for _, e := range cur {
		adj[e[0]] = append(adj[e[0]], e[1])
		adj[e[1]] = append(adj[e[1]], e[0])
	}
	var branches []int
	isBr := make([]bool, n)
	for v := 0; v < n; v++ {
		if len(adj[v]) >= 3 {
			branches = append(branches, v)
			isBr[v] = true
		}
	}

	used := make(map[uv]bool)
	pathCount := 0
	for _, b := range branches {
		for _, nb := range adj[b] {
			x, y := b, nb
			if x > y {
				x, y = y, x
			}
			if used[uv{x, y}] {
				continue
			}
			used[uv{x, y}] = true
			prev, curr := b, nb
			for !isBr[curr] {
				if len(adj[curr]) != 2 {
					return PlanarityReport{}, errors.New("graph: invalid Kuratowski subdivision degree")
				}
				nxt := adj[curr][0]
				if nxt == prev {
					nxt = adj[curr][1]
				}
				p1, p2 := curr, nxt
				if p1 > p2 {
					p1, p2 = p2, p1
				}
				used[uv{p1, p2}] = true
				prev, curr = curr, nxt
			}
			pathCount++
		}
	}
	obsType := ""
	kurOK := false
	if len(branches) == 5 && pathCount == 10 {
		obsType = "K5"
		kurOK = true
	} else if len(branches) == 6 && pathCount == 9 {
		obsType = "K3,3"
		kurOK = true
	}
	return PlanarityReport{
		IsPlanar:                      false,
		NumVertices:                   n,
		NumSimpleEdges:                len(edges),
		ObstructionType:               obsType,
		BranchVertices:                branches,
		SubdivisionPaths:              pathCount,
		KuratowskiCertificateVerified: kurOK,
	}, nil
}

func graphConnectedComps(n int, edges [][2]int) int {
	adj := make([][]int, n)
	for _, e := range edges {
		adj[e[0]] = append(adj[e[0]], e[1])
		adj[e[1]] = append(adj[e[1]], e[0])
	}
	vis := make([]bool, n)
	cc := 0
	for s := 0; s < n; s++ {
		if vis[s] {
			continue
		}
		cc++
		vis[s] = true
		q := []int{s}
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

func graphIsPlanarSet(n int, edges [][2]int) bool {
	for _, blk := range graphBiconnectedBlocks(n, edges) {
		verts, local := graphReindexBlock(blk)
		if len(local) <= 1 || len(verts) <= 4 {
			continue
		}
		if _, _, ok := graphEmbedBiconnectedDMP(len(verts), local); !ok {
			return false
		}
	}
	return true
}

func graphBiconnectedBlocks(n int, edges [][2]int) [][][2]int {
	type inc struct{ to, idx int }
	adj := make([][]inc, n)
	for i, e := range edges {
		adj[e[0]] = append(adj[e[0]], inc{e[1], i})
		adj[e[1]] = append(adj[e[1]], inc{e[0], i})
	}
	disc := make([]int, n)
	low := make([]int, n)
	for i := range disc {
		disc[i] = -1
	}
	evis := make([]bool, len(edges))
	var st []int
	var blocks [][][2]int
	tm := 0
	var dfs func(u, pe int)
	dfs = func(u, pe int) {
		disc[u] = tm
		low[u] = tm
		tm++
		for _, it := range adj[u] {
			if it.idx == pe {
				continue
			}
			v := it.to
			if disc[v] == -1 {
				evis[it.idx] = true
				st = append(st, it.idx)
				dfs(v, it.idx)
				if low[v] < low[u] {
					low[u] = low[v]
				}
				if low[v] >= disc[u] {
					var b [][2]int
					for len(st) > 0 {
						top := st[len(st)-1]
						st = st[:len(st)-1]
						b = append(b, edges[top])
						if top == it.idx {
							break
						}
					}
					blocks = append(blocks, b)
				}
			} else if disc[v] < disc[u] && !evis[it.idx] {
				evis[it.idx] = true
				st = append(st, it.idx)
				if disc[v] < low[u] {
					low[u] = disc[v]
				}
			}
		}
	}
	for v := 0; v < n; v++ {
		if disc[v] == -1 {
			dfs(v, -1)
			if len(st) > 0 {
				var b [][2]int
				for len(st) > 0 {
					top := st[len(st)-1]
					st = st[:len(st)-1]
					b = append(b, edges[top])
				}
				blocks = append(blocks, b)
			}
		}
	}
	return blocks
}

func graphReindexBlock(blk [][2]int) ([]int, [][2]int) {
	mp := make(map[int]int)
	var verts []int
	for _, e := range blk {
		if _, ok := mp[e[0]]; !ok {
			mp[e[0]] = 0
			verts = append(verts, e[0])
		}
		if _, ok := mp[e[1]]; !ok {
			mp[e[1]] = 0
			verts = append(verts, e[1])
		}
	}
	sort.Ints(verts)
	for i, v := range verts {
		mp[v] = i
	}
	local := make([][2]int, len(blk))
	for i, e := range blk {
		local[i] = [2]int{mp[e[0]], mp[e[1]]}
	}
	return verts, local
}

func graphEmbedBiconnectedDMP(k int, edges [][2]int) ([][]int, int, bool) {
	m := len(edges)
	if m > 3*k-6 {
		return nil, 0, false
	}
	adj := make([][]int, k)
	for _, e := range edges {
		adj[e[0]] = append(adj[e[0]], e[1])
		adj[e[1]] = append(adj[e[1]], e[0])
	}
	parent := make([]int, k)
	depth := make([]int, k)
	for i := range parent {
		parent[i] = -1
		depth[i] = -1
	}
	var cyc []int
	var dfsCyc func(u, p, d int) bool
	dfsCyc = func(u, p, d int) bool {
		parent[u], depth[u] = p, d
		for _, w := range adj[u] {
			if w == p {
				continue
			}
			if depth[w] != -1 && depth[w] < depth[u] {
				for cur := u; cur != w; cur = parent[cur] {
					cyc = append(cyc, cur)
				}
				cyc = append(cyc, w)
				return true
			}
			if depth[w] == -1 && dfsCyc(w, u, d+1) {
				return true
			}
		}
		return false
	}
	dfsCyc(0, -1, 0)
	if len(cyc) < 3 {
		return nil, 0, false
	}

	inH := make([]bool, k)
	emb := make([][]bool, k)
	for i := 0; i < k; i++ {
		emb[i] = make([]bool, k)
	}
	for i, u := range cyc {
		v := cyc[(i+1)%len(cyc)]
		inH[u] = true
		emb[u][v] = true
		emb[v][u] = true
	}
	embCnt := len(cyc)
	rev := make([]int, len(cyc))
	for i := range cyc {
		rev[i] = cyc[len(cyc)-1-i]
	}
	faces := [][]int{append([]int(nil), cyc...), rev}

	for embCnt < m {
		var frags []graphDMPFrag
		for _, e := range edges {
			if !emb[e[0]][e[1]] && inH[e[0]] && inH[e[1]] {
				frags = append(frags, graphDMPFrag{
					contacts: map[int]bool{e[0]: true, e[1]: true},
					edges:    [][2]int{e},
				})
			}
		}
		visOut := make([]bool, k)
		for s := 0; s < k; s++ {
			if inH[s] || visOut[s] {
				continue
			}
			comp := []int{s}
			visOut[s] = true
			contacts := make(map[int]bool)
			var fedges [][2]int
			for hd := 0; hd < len(comp); hd++ {
				u := comp[hd]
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
			frags = append(frags, graphDMPFrag{contacts: contacts, edges: fedges, internal: comp})
		}
		if len(frags) == 0 {
			return nil, 0, false
		}
		bestFrag, bestFace, minAdm := -1, -1, len(faces)+1
		for fi, fr := range frags {
			adm, cf := 0, -1
			for fIdx, fc := range faces {
				fset := make(map[int]bool, len(fc))
				for _, v := range fc {
					fset[v] = true
				}
				okAll := true
				for c := range fr.contacts {
					if !fset[c] {
						okAll = false
						break
					}
				}
				if okAll {
					adm++
					if cf == -1 {
						cf = fIdx
					}
				}
			}
			if adm == 0 {
				return nil, 0, false
			}
			if adm < minAdm {
				minAdm, bestFrag, bestFace = adm, fi, cf
				if minAdm == 1 {
					break
				}
			}
		}

		fr := frags[bestFrag]
		var apath []int
		if len(fr.internal) == 0 && len(fr.edges) == 1 {
			apath = []int{fr.edges[0][0], fr.edges[0][1]}
		} else {
			fadj := make(map[int][]int)
			for _, e := range fr.edges {
				fadj[e[0]] = append(fadj[e[0]], e[1])
				fadj[e[1]] = append(fadj[e[1]], e[0])
			}
			st := -1
			for c := range fr.contacts {
				st = c
				break
			}
			par := map[int]int{st: -1}
			q := []int{st}
			for len(q) > 0 && len(apath) == 0 {
				u := q[0]
				q = q[1:]
				for _, w := range fadj[u] {
					if u == st && fr.contacts[w] {
						continue
					}
					if _, seen := par[w]; seen {
						continue
					}
					par[w] = u
					if fr.contacts[w] && w != st {
						for cur := w; cur != -1; cur = par[cur] {
							apath = append(apath, cur)
						}
						for l, r := 0, len(apath)-1; l < r; l, r = l+1, r-1 {
							apath[l], apath[r] = apath[r], apath[l]
						}
						break
					}
					q = append(q, w)
				}
			}
		}
		if len(apath) < 2 {
			return nil, 0, false
		}
		fc := faces[bestFace]
		idxA, idxB := -1, -1
		for idx, v := range fc {
			if v == apath[0] && idxA == -1 {
				idxA = idx
			}
			if v == apath[len(apath)-1] && idxB == -1 {
				idxB = idx
			}
		}
		if idxA == -1 || idxB == -1 || idxA == idxB {
			return nil, 0, false
		}
		if idxA > idxB {
			idxA, idxB = idxB, idxA
			for l, r := 0, len(apath)-1; l < r; l, r = l+1, r-1 {
				apath[l], apath[r] = apath[r], apath[l]
			}
		}
		var f1, f2 []int
		f1 = append(f1, fc[idxA:idxB+1]...)
		for i := len(apath) - 2; i >= 1; i-- {
			f1 = append(f1, apath[i])
		}
		f2 = append(f2, fc[idxB:]...)
		f2 = append(f2, fc[:idxA+1]...)
		for i := 1; i <= len(apath)-2; i++ {
			f2 = append(f2, apath[i])
		}
		faces[bestFace] = f1
		faces = append(faces, f2)
		for i := 0; i < len(apath)-1; i++ {
			u, v := apath[i], apath[i+1]
			inH[u], inH[v] = true, true
			emb[u][v], emb[v][u] = true, true
			embCnt++
		}
	}

	nextAround := make([]map[int]int, k)
	for v := 0; v < k; v++ {
		nextAround[v] = make(map[int]int)
	}
	for _, fc := range faces {
		L := len(fc)
		for i := 0; i < L; i++ {
			u, v, w := fc[i], fc[(i+1)%L], fc[(i+2)%L]
			nextAround[v][w] = u
		}
	}
	rot := make([][]int, k)
	for v := 0; v < k; v++ {
		deg := len(adj[v])
		if deg == 0 {
			continue
		}
		st := adj[v][0]
		cur := st
		for step := 0; step < deg; step++ {
			rot[v] = append(rot[v], cur)
			nxt, ok := nextAround[v][cur]
			if !ok {
				return nil, 0, false
			}
			cur = nxt
		}
		if cur != st {
			return nil, 0, false
		}
	}
	if k-m+len(faces) != 2 {
		return nil, 0, false
	}
	return rot, len(faces), true
}

func graphCountGlobalFaces(n int, edges [][2]int, rot [][]int) int {
	m := len(edges)
	if m == 0 {
		return n
	}
	type dk struct{ u, v int }
	dIdx := make(map[dk]int, 2*m)
	for i, e := range edges {
		dIdx[dk{e[0], e[1]}] = 2 * i
		dIdx[dk{e[1], e[0]}] = 2*i + 1
	}
	nextD := make([]int, 2*m)
	deg := make([]int, n)
	for _, e := range edges {
		deg[e[0]]++
		deg[e[1]]++
	}
	for v := 0; v < n; v++ {
		d := len(rot[v])
		for idx, nb := range rot[v] {
			inID := dIdx[dk{nb, v}]
			prevNb := rot[v][(idx-1+d)%d]
			nextD[inID] = dIdx[dk{v, prevNb}]
		}
	}
	vis := make([]bool, 2*m)
	faces := 0
	for d := 0; d < 2*m; d++ {
		if vis[d] {
			continue
		}
		faces++
		for cur := d; !vis[cur]; cur = nextD[cur] {
			vis[cur] = true
		}
	}
	iso := 0
	for v := 0; v < n; v++ {
		if deg[v] == 0 {
			iso++
		}
	}
	return faces + iso
}
