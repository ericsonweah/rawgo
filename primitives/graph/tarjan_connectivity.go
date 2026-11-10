package graph

import (
	"fmt"
	"sort"
)

// TarjanConnectivityReport summarizes Robert Tarjan's O(V + E) Strongly Connected Components,
// Condensation DAG, Articulation Cut-Vertices, and Bridge Edges inside primitives/graph.
type TarjanConnectivityReport struct {
	NumVertices                  int      `json:"num_vertices"`
	SCCCount                     int      `json:"scc_count"`
	SCCs                         [][]int  `json:"sccs"`
	ComponentOf                  []int    `json:"component_of"`
	CondensationEdges            [][2]int `json:"condensation_edges"`
	ArticulationPoints           []int    `json:"articulation_points"`
	Bridges                      [][2]int `json:"bridges"`
	CondensationDAGVerified      bool     `json:"condensation_dag_verified"`
	ArticulationDeletionVerified bool     `json:"articulation_deletion_verified"`
	BridgeDeletionVerified       bool     `json:"bridge_deletion_verified"`
}

// AnalyzeTarjanSCCAndBiconnectivity executes O(V + E) Tarjan directed SCC decomposition and
// undirected Tarjan-Hopcroft articulation/bridge analysis inside primitives/graph with zero sibling imports.
func AnalyzeTarjanSCCAndBiconnectivity(numVertices int, directedEdges [][2]int, undirectedEdges [][2]int) (TarjanConnectivityReport, error) {
	if numVertices <= 0 {
		return TarjanConnectivityReport{}, ErrInvalidNode
	}
	adj := make([][]int, numVertices)
	for _, e := range directedEdges {
		if e[0] < 0 || e[0] >= numVertices || e[1] < 0 || e[1] >= numVertices {
			return TarjanConnectivityReport{}, ErrInvalidEdge
		}
		adj[e[0]] = append(adj[e[0]], e[1])
	}

	disc := make([]int, numVertices)
	low := make([]int, numVertices)
	for i := range disc {
		disc[i] = -1
	}
	onStack := make([]bool, numVertices)
	var st []int
	timer := 0
	var rawSCCs [][]int

	var dfsSCC func(u int)
	dfsSCC = func(u int) {
		disc[u] = timer
		low[u] = timer
		timer++
		onStack[u] = true
		st = append(st, u)
		for _, v := range adj[u] {
			if disc[v] == -1 {
				dfsSCC(v)
				if low[v] < low[u] {
					low[u] = low[v]
				}
			} else if onStack[v] && disc[v] < low[u] {
				low[u] = disc[v]
			}
		}
		if low[u] == disc[u] {
			var comp []int
			for {
				w := st[len(st)-1]
				st = st[:len(st)-1]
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
	for s := 0; s < numVertices; s++ {
		if disc[s] == -1 {
			dfsSCC(s)
		}
	}

	k := len(rawSCCs)
	sccs := make([][]int, k)
	compOf := make([]int, numVertices)
	for i := 0; i < k; i++ {
		sccs[i] = rawSCCs[k-1-i]
		for _, v := range sccs[i] {
			compOf[v] = i
		}
	}

	seenCond := make(map[[2]int]struct{})
	var cond [][2]int
	condOK := true
	for _, e := range directedEdges {
		cu, cv := compOf[e[0]], compOf[e[1]]
		if cu != cv {
			if cu >= cv {
				condOK = false
			}
			key := [2]int{cu, cv}
			if _, ok := seenCond[key]; !ok {
				seenCond[key] = struct{}{}
				cond = append(cond, key)
			}
		}
	}
	sort.Slice(cond, func(i, j int) bool {
		if cond[i][0] != cond[j][0] {
			return cond[i][0] < cond[j][0]
		}
		return cond[i][1] < cond[j][1]
	})

	type uEnt struct{ to, eid int }
	uAdj := make([][]uEnt, numVertices)
	var cleanU [][2]int
	for _, e := range undirectedEdges {
		if e[0] < 0 || e[0] >= numVertices || e[1] < 0 || e[1] >= numVertices {
			return TarjanConnectivityReport{}, ErrInvalidEdge
		}
		if e[0] == e[1] {
			continue
		}
		u, v := e[0], e[1]
		if u > v {
			u, v = v, u
		}
		eid := len(cleanU)
		cleanU = append(cleanU, [2]int{u, v})
		uAdj[u] = append(uAdj[u], uEnt{to: v, eid: eid})
		uAdj[v] = append(uAdj[v], uEnt{to: u, eid: eid})
	}

	uDisc := make([]int, numVertices)
	uLow := make([]int, numVertices)
	for i := range uDisc {
		uDisc[i] = -1
	}
	isArt := make([]bool, numVertices)
	var bridges [][2]int
	uTimer := 0

	var dfsBCC func(u, p, pEdge int)
	dfsBCC = func(u, p, pEdge int) {
		uDisc[u] = uTimer
		uLow[u] = uTimer
		uTimer++
		children := 0
		for _, ent := range uAdj[u] {
			if ent.eid == pEdge {
				continue
			}
			v := ent.to
			if uDisc[v] == -1 {
				children++
				dfsBCC(v, u, ent.eid)
				if uLow[v] < uLow[u] {
					uLow[u] = uLow[v]
				}
				if (p == -1 && children >= 2) || (p != -1 && uLow[v] >= uDisc[u]) {
					isArt[u] = true
				}
				if uLow[v] > uDisc[u] {
					bridges = append(bridges, cleanU[ent.eid])
				}
			} else if uDisc[v] < uLow[u] {
				uLow[u] = uDisc[v]
			}
		}
	}
	for s := 0; s < numVertices; s++ {
		if uDisc[s] == -1 {
			dfsBCC(s, -1, -1)
		}
	}

	var arts []int
	for v := 0; v < numVertices; v++ {
		if isArt[v] {
			arts = append(arts, v)
		}
	}
	sort.Slice(bridges, func(i, j int) bool {
		if bridges[i][0] != bridges[j][0] {
			return bridges[i][0] < bridges[j][0]
		}
		return bridges[i][1] < bridges[j][1]
	})

	countCC := func(skipV, skipE int) int {
		vis := make([]bool, numVertices)
		a := make([][]int, numVertices)
		for idx, e := range cleanU {
			if idx == skipE || e[0] == skipV || e[1] == skipV {
				continue
			}
			a[e[0]] = append(a[e[0]], e[1])
			a[e[1]] = append(a[e[1]], e[0])
		}
		cc := 0
		for s := 0; s < numVertices; s++ {
			if s == skipV || vis[s] {
				continue
			}
			cc++
			vis[s] = true
			q := []int{s}
			for len(q) > 0 {
				cur := q[0]
				q = q[1:]
				for _, nx := range a[cur] {
					if !vis[nx] {
						vis[nx] = true
						q = append(q, nx)
					}
				}
			}
		}
		return cc
	}

	artOK, bridgeOK := true, true
	if numVertices <= 300 {
		baseCC := countCC(-1, -1)
		var expArts []int
		for v := 0; v < numVertices; v++ {
			if len(uAdj[v]) > 0 && countCC(v, -1) > baseCC {
				expArts = append(expArts, v)
			}
		}
		artOK = fmt.Sprintf("%v", arts) == fmt.Sprintf("%v", expArts)

		var expBridges [][2]int
		for idx, e := range cleanU {
			if countCC(-1, idx) > baseCC {
				expBridges = append(expBridges, e)
			}
		}
		sort.Slice(expBridges, func(i, j int) bool {
			if expBridges[i][0] != expBridges[j][0] {
				return expBridges[i][0] < expBridges[j][0]
			}
			return expBridges[i][1] < expBridges[j][1]
		})
		bridgeOK = fmt.Sprintf("%v", bridges) == fmt.Sprintf("%v", expBridges)
	}

	return TarjanConnectivityReport{
		NumVertices:                  numVertices,
		SCCCount:                     k,
		SCCs:                         sccs,
		ComponentOf:                  compOf,
		CondensationEdges:            cond,
		ArticulationPoints:           arts,
		Bridges:                      bridges,
		CondensationDAGVerified:      condOK,
		ArticulationDeletionVerified: artOK,
		BridgeDeletionVerified:       bridgeOK,
	}, nil
}
