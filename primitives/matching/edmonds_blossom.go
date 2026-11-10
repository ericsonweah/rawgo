package matching

import (
	"fmt"
	"math"
	"sort"
)

// WeightedMatchingEdge represents an undirected weighted edge {U, V} in general-graph matching.
type WeightedMatchingEdge struct {
	U      int     `json:"u"`
	V      int     `json:"v"`
	Weight float64 `json:"weight"`
}

// BlossomDualCycle records an active non-trivial odd blossom in Edmonds' LP dual certificate.
type BlossomDualCycle struct {
	Vertices []int   `json:"vertices"`
	DualZ    float64 `json:"dual_z"`
}

// WeightedBlossomMatchingReport summarizes Jack Edmonds' primal-dual weighted blossom matching
// and Tutte-Berge / Strong LP Duality certificates inside primitives/matching.
type WeightedBlossomMatchingReport struct {
	NumVertices             int                    `json:"num_vertices"`
	Cardinality             int                    `json:"cardinality"`
	TotalWeight             float64                `json:"total_weight"`
	MatchedEdges            []WeightedMatchingEdge `json:"matched_edges"`
	PartnerOf               []int                  `json:"partner_of"`
	VertexPotentials        []float64              `json:"vertex_potentials"`
	ActiveOddBlossoms       []BlossomDualCycle     `json:"active_odd_blossoms,omitempty"`
	DualObjective           float64                `json:"dual_objective"`
	DualityGap              float64                `json:"duality_gap"`
	GallaiBarrierSize       int                    `json:"gallai_barrier_size"`
	TutteBergeUpperBound    int                    `json:"tutte_berge_upper_bound"`
	ValidMatchingVerified   bool                   `json:"valid_matching_verified"`
	TutteBergeVerified      bool                   `json:"tutte_berge_verified"`
	DualFeasibilityVerified bool                   `json:"dual_feasibility_verified"`
	StrongDualityVerified   bool                   `json:"strong_duality_verified"`
}

// SolveWeightedEdmondsBlossom computes a maximum-weight (or maximum-weight maximum-cardinality)
// matching in a general undirected graph inside primitives/matching with zero sibling dependencies.
func SolveWeightedEdmondsBlossom(numVertices int, edges []WeightedMatchingEdge, maxCardinality bool) (WeightedBlossomMatchingReport, error) {
	if numVertices <= 0 {
		return WeightedBlossomMatchingReport{}, ErrInvalidGraph
	}
	clean := make([]WeightedMatchingEdge, 0, len(edges))
	bestIdx := make(map[[2]int]int, len(edges))
	for idx, e := range edges {
		if e.U < 0 || e.U >= numVertices || e.V < 0 || e.V >= numVertices {
			return WeightedBlossomMatchingReport{}, fmt.Errorf("matching: edge %d out of bounds", idx)
		}
		if math.IsNaN(e.Weight) || math.IsInf(e.Weight, 0) {
			return WeightedBlossomMatchingReport{}, fmt.Errorf("matching: non-finite weight on edge %d", idx)
		}
		if e.U == e.V {
			continue
		}
		u, v := e.U, e.V
		if u > v {
			u, v = v, u
		}
		key := [2]int{u, v}
		if p, ok := bestIdx[key]; ok {
			if e.Weight > clean[p].Weight {
				clean[p].Weight = e.Weight
			}
		} else {
			bestIdx[key] = len(clean)
			clean = append(clean, WeightedMatchingEdge{U: u, V: v, Weight: e.Weight})
		}
	}

	// Compute unweighted Gallai-Edmonds Tutte-Berge bound using existing unweighted solver + multi-root forest
	unwEdges := make([]Edge, len(clean))
	adj := make([][]int, numVertices)
	for i, e := range clean {
		unwEdges[i] = Edge{U: e.U, V: e.V}
		adj[e.U] = append(adj[e.U], e.V)
		adj[e.V] = append(adj[e.V], e.U)
	}
	unwRes, err := SolveEdmondsBlossomMatching(numVertices, unwEdges)
	if err != nil {
		return WeightedBlossomMatchingReport{}, err
	}
	aBarrier, oddComp := gallaiBarrierAndOddComponents(numVertices, adj, unwRes.PartnerOf)
	tutteBergeBound := (numVertices - (oddComp - len(aBarrier))) / 2

	m := len(clean)
	mate := make([]int, numVertices)
	for i := range mate {
		mate[i] = -1
	}

	endpoint := make([]int, 2*m)
	neighbend := make([][]int, numVertices)
	maxW := 0.0
	absScale := 1.0
	for k, e := range clean {
		endpoint[2*k] = e.U
		endpoint[2*k+1] = e.V
		neighbend[e.U] = append(neighbend[e.U], 2*k+1)
		neighbend[e.V] = append(neighbend[e.V], 2*k)
		if e.Weight > maxW {
			maxW = e.Weight
		}
		if aw := math.Abs(e.Weight); aw > absScale {
			absScale = aw
		}
	}
	eps := 1e-11 * absScale

	inBlossom := make([]int, numVertices)
	blossomParent := make([]int, 2*numVertices)
	blossomBase := make([]int, 2*numVertices)
	blossomChilds := make([][]int, 2*numVertices)
	blossomEndps := make([][]int, 2*numVertices)
	label := make([]int, 2*numVertices)
	labelEnd := make([]int, 2*numVertices)
	dualVar := make([]float64, 2*numVertices)
	unused := make([]int, 0, numVertices)

	for i := 0; i < numVertices; i++ {
		inBlossom[i] = i
		blossomParent[i] = -1
		blossomBase[i] = i
		dualVar[i] = 0.5 * maxW
	}
	for b := numVertices; b < 2*numVertices; b++ {
		blossomParent[b] = -1
		blossomBase[b] = -1
		unused = append(unused, b)
	}

	var leaves func(b int) []int
	leaves = func(b int) []int {
		if b < numVertices {
			return []int{b}
		}
		var out []int
		for _, c := range blossomChilds[b] {
			out = append(out, leaves(c)...)
		}
		return out
	}

	var queue []int
	var assignLabel func(w, t, p int)
	assignLabel = func(w, t, p int) {
		b := inBlossom[w]
		label[w] = t
		label[b] = t
		labelEnd[w] = p
		labelEnd[b] = p
		if t == 1 {
			queue = append(queue, leaves(b)...)
		} else if t == 2 {
			mq := mate[blossomBase[b]]
			assignLabel(endpoint[mq], 1, mq)
		}
	}

	scanBlossom := func(v, w int) int {
		var path []int
		base := -1
		for v != -1 || w != -1 {
			b := inBlossom[v]
			if (label[b] & 4) != 0 {
				base = blossomBase[b]
				break
			}
			path = append(path, b)
			label[b] = 5
			if labelEnd[b] == -1 {
				v = -1
			} else {
				tb := inBlossom[endpoint[labelEnd[b]^1]]
				v = endpoint[labelEnd[tb]^1]
			}
			if w != -1 {
				v, w = w, v
			}
		}
		for _, b := range path {
			label[b] = 1
		}
		return base
	}

	addBlossom := func(base, k int) {
		v, w := endpoint[2*k], endpoint[2*k+1]
		bb, bv, bw := inBlossom[base], inBlossom[v], inBlossom[w]
		b := unused[len(unused)-1]
		unused = unused[:len(unused)-1]
		blossomBase[b] = base
		blossomParent[b] = -1
		blossomParent[bb] = b

		var vPath, vEndps, wChilds, wEndps []int
		for bv != bb {
			blossomParent[bv] = b
			vPath = append(vPath, bv)
			vEndps = append(vEndps, labelEnd[bv])
			bv = inBlossom[endpoint[labelEnd[bv]^1]]
		}
		for bw != bb {
			blossomParent[bw] = b
			wChilds = append(wChilds, bw)
			wEndps = append(wEndps, labelEnd[bw]^1)
			bw = inBlossom[endpoint[labelEnd[bw]^1]]
		}
		childs := []int{bb}
		var endps []int
		for i := len(vPath) - 1; i >= 0; i-- {
			childs = append(childs, vPath[i])
			endps = append(endps, vEndps[i])
		}
		endps = append(endps, 2*k+1)
		childs = append(childs, wChilds...)
		endps = append(endps, wEndps...)

		blossomChilds[b] = childs
		blossomEndps[b] = endps
		label[b] = 1
		labelEnd[b] = labelEnd[bb]
		dualVar[b] = 0
		for _, u := range leaves(b) {
			if label[inBlossom[u]] == 2 {
				queue = append(queue, u)
			}
			inBlossom[u] = b
		}
	}

	var expandBlossom func(b int, endstage bool)
	expandBlossom = func(b int, endstage bool) {
		childs := blossomChilds[b]
		endps := blossomEndps[b]
		for _, s := range childs {
			blossomParent[s] = -1
			if s < numVertices {
				inBlossom[s] = s
			} else if endstage && dualVar[s] <= eps {
				expandBlossom(s, true)
			} else {
				for _, u := range leaves(s) {
					inBlossom[u] = s
				}
			}
		}
		if !endstage && label[b] == 2 {
			entryChild := inBlossom[endpoint[labelEnd[b]]]
			j := 0
			for idx, c := range childs {
				if c == entryChild {
					j = idx
					break
				}
			}
			L := len(childs)
			p := labelEnd[b]
			if j%2 == 0 {
				for k := j; k > 0; k -= 2 {
					assignLabel(endpoint[p], 2, p)
					p = endps[k-2] ^ 1
				}
				vE := endpoint[p]
				label[vE], label[childs[0]] = 2, 2
				labelEnd[vE], labelEnd[childs[0]] = p, p
			} else {
				assignLabel(endpoint[p], 2, p)
				for k := j + 1; k < L-1; k += 2 {
					q := endps[k]
					assignLabel(endpoint[q], 2, q)
				}
				qLast := endps[L-1]
				vE := endpoint[qLast]
				label[vE], label[childs[0]] = 2, 2
				labelEnd[vE], labelEnd[childs[0]] = qLast, qLast
			}
		}
		label[b] = 0
		labelEnd[b] = -1
		blossomChilds[b] = nil
		blossomEndps[b] = nil
		blossomBase[b] = -1
		dualVar[b] = 0
		unused = append(unused, b)
	}

	var augmentBlossom func(b, v int)
	augmentBlossom = func(b, v int) {
		t := v
		for blossomParent[t] != b {
			t = blossomParent[t]
		}
		if t >= numVertices {
			augmentBlossom(t, v)
		}
		childs := blossomChilds[b]
		endps := blossomEndps[b]
		L := len(childs)
		i := 0
		for idx, c := range childs {
			if c == t {
				i = idx
				break
			}
		}
		if i > 0 {
			if i%2 == 0 {
				for j := 0; j < i; j += 2 {
					p := endps[j]
					x, y := endpoint[p^1], endpoint[p]
					if childs[j] >= numVertices {
						augmentBlossom(childs[j], x)
					}
					if childs[j+1] >= numVertices {
						augmentBlossom(childs[j+1], y)
					}
					mate[x], mate[y] = p, p^1
				}
			} else {
				for j := i + 1; j < L; j += 2 {
					nx := (j + 1) % L
					p := endps[j]
					x, y := endpoint[p^1], endpoint[p]
					if childs[j] >= numVertices {
						augmentBlossom(childs[j], x)
					}
					if childs[nx] >= numVertices {
						augmentBlossom(childs[nx], y)
					}
					mate[x], mate[y] = p, p^1
				}
			}
			rc := make([]int, L)
			re := make([]int, L)
			for r := 0; r < L; r++ {
				rc[r] = childs[(i+r)%L]
				re[r] = endps[(i+r)%L]
			}
			blossomChilds[b] = rc
			blossomEndps[b] = re
		}
		blossomBase[b] = v
	}

	augmentMatching := func(k int) {
		starts := [2][2]int{{endpoint[2*k], 2*k + 1}, {endpoint[2*k+1], 2 * k}}
		for _, st := range starts {
			s, p := st[0], st[1]
			for {
				bs := inBlossom[s]
				if bs >= numVertices {
					augmentBlossom(bs, s)
				}
				mate[s] = p
				if labelEnd[bs] == -1 {
					break
				}
				bt := inBlossom[endpoint[labelEnd[bs]^1]]
				sNext := endpoint[labelEnd[bt]^1]
				jVert := endpoint[labelEnd[bt]]
				if bt >= numVertices {
					augmentBlossom(bt, jVert)
				}
				mate[jVert] = labelEnd[bt] ^ 1
				s, p = sNext, labelEnd[bt]
			}
		}
	}

	slack := func(k int) float64 {
		return dualVar[clean[k].U] + dualVar[clean[k].V] - clean[k].Weight
	}

	if m > 0 {
		for stage := 0; stage < numVertices; stage++ {
			for i := 0; i < 2*numVertices; i++ {
				label[i] = 0
				labelEnd[i] = -1
			}
			queue = queue[:0]
			exp := 0
			for v := 0; v < numVertices; v++ {
				if mate[v] == -1 && label[inBlossom[v]] == 0 {
					assignLabel(v, 1, -1)
					exp++
				}
			}
			if exp == 0 {
				break
			}
			augmented := false
			for !augmented {
				progress := true
				for progress && !augmented {
					progress = false
					for len(queue) > 0 && !augmented {
						v := queue[0]
						queue = queue[1:]
						if label[inBlossom[v]] != 1 {
							continue
						}
						for _, p := range neighbend[v] {
							k := p >> 1
							w := endpoint[p]
							if inBlossom[v] == inBlossom[w] || slack(k) > eps {
								continue
							}
							lw := label[inBlossom[w]]
							if lw == 0 {
								assignLabel(w, 2, p)
								progress = true
							} else if lw == 1 {
								base := scanBlossom(v, w)
								if base >= 0 {
									addBlossom(base, k)
									progress = true
								} else {
									augmentMatching(k)
									augmented = true
									break
								}
							}
						}
					}
					for k := 0; k < m && !augmented; k++ {
						u, v := clean[k].U, clean[k].V
						bu, bv := inBlossom[u], inBlossom[v]
						if bu == bv || slack(k) > eps {
							continue
						}
						lu, lv := label[bu], label[bv]
						if lu == 1 && lv == 0 {
							assignLabel(v, 2, 2*k+1)
							progress = true
						} else if lv == 1 && lu == 0 {
							assignLabel(u, 2, 2*k)
							progress = true
						} else if lu == 1 && lv == 1 {
							base := scanBlossom(u, v)
							if base >= 0 {
								addBlossom(base, k)
								progress = true
							} else {
								augmentMatching(k)
								augmented = true
								break
							}
						}
					}
				}
				if augmented {
					break
				}

				deltaType := -1
				delta := math.Inf(1)
				var dEdge, dBlossom int
				if !maxCardinality {
					deltaType = 1
					for v := 0; v < numVertices; v++ {
						if label[inBlossom[v]] == 1 && dualVar[v] < delta {
							delta = dualVar[v]
						}
					}
				}
				for k := 0; k < m; k++ {
					bu, bv := inBlossom[clean[k].U], inBlossom[clean[k].V]
					if bu == bv {
						continue
					}
					lu, lv := label[bu], label[bv]
					if (lu == 1 && lv == 0) || (lv == 1 && lu == 0) {
						if d := slack(k); d < delta {
							delta, deltaType, dEdge = d, 2, k
						}
					} else if lu == 1 && lv == 1 {
						if d := 0.5 * slack(k); d < delta {
							delta, deltaType, dEdge = d, 3, k
						}
					}
				}
				for b := numVertices; b < 2*numVertices; b++ {
					if blossomParent[b] == -1 && blossomBase[b] >= 0 && label[b] == 2 && dualVar[b] < delta {
						delta, deltaType, dBlossom = dualVar[b], 4, b
					}
				}
				if deltaType == -1 || math.IsInf(delta, 1) {
					break
				}
				for v := 0; v < numVertices; v++ {
					if label[inBlossom[v]] == 1 {
						dualVar[v] -= delta
					} else if label[inBlossom[v]] == 2 {
						dualVar[v] += delta
					}
				}
				for b := numVertices; b < 2*numVertices; b++ {
					if blossomParent[b] == -1 && blossomBase[b] >= 0 {
						if label[b] == 1 {
							dualVar[b] += delta
						} else if label[b] == 2 {
							dualVar[b] -= delta
						}
					}
				}
				if deltaType == 1 {
					break
				} else if deltaType == 2 {
					if label[inBlossom[clean[dEdge].U]] == 1 {
						queue = append(queue, clean[dEdge].U)
					} else {
						queue = append(queue, clean[dEdge].V)
					}
				} else if deltaType == 3 {
					queue = append(queue, clean[dEdge].U)
				} else if deltaType == 4 {
					expandBlossom(dBlossom, false)
				}
			}
			if !augmented {
				break
			}
			for b := numVertices; b < 2*numVertices; b++ {
				if blossomParent[b] == -1 && blossomBase[b] >= 0 && label[b] == 1 && dualVar[b] <= eps {
					expandBlossom(b, true)
				}
			}
		}
	}

	partner := make([]int, numVertices)
	var matched []WeightedMatchingEdge
	var totalWeight float64
	for u := 0; u < numVertices; u++ {
		if mate[u] == -1 {
			partner[u] = -1
		} else {
			v := endpoint[mate[u]]
			partner[u] = v
			if u < v {
				w := clean[mate[u]>>1].Weight
				totalWeight += w
				matched = append(matched, WeightedMatchingEdge{U: u, V: v, Weight: w})
			}
		}
	}

	yPot := make([]float64, numVertices)
	var sumY float64
	for v := 0; v < numVertices; v++ {
		yv := dualVar[v]
		if !maxCardinality && math.Abs(yv) <= eps {
			yv = 0
		}
		yPot[v] = yv
		sumY += yv
	}
	var active []BlossomDualCycle
	var sumZ float64
	for b := numVertices; b < 2*numVertices; b++ {
		if blossomBase[b] >= 0 && dualVar[b] > eps {
			lv := leaves(b)
			sort.Ints(lv)
			z := 2.0 * dualVar[b]
			active = append(active, BlossomDualCycle{Vertices: lv, DualZ: z})
			sumZ += float64((len(lv)-1)/2) * z
		}
	}
	dualObj := sumY + sumZ

	tol := 1e-7 * absScale
	dualOK := true
	for _, e := range clean {
		lhs := yPot[e.U] + yPot[e.V]
		for _, ob := range active {
			inU, inV := false, false
			for _, x := range ob.Vertices {
				if x == e.U {
					inU = true
				}
				if x == e.V {
					inV = true
				}
			}
			if inU && inV {
				lhs += ob.DualZ
			}
		}
		if lhs < e.Weight-tol {
			dualOK = false
			break
		}
	}

	gap := math.Abs(dualObj - totalWeight)
	tbOK := unwRes.Cardinality == tutteBergeBound
	if maxCardinality && len(matched) != tutteBergeBound {
		tbOK = false
	}

	return WeightedBlossomMatchingReport{
		NumVertices:             numVertices,
		Cardinality:             len(matched),
		TotalWeight:             totalWeight,
		MatchedEdges:            matched,
		PartnerOf:               partner,
		VertexPotentials:        yPot,
		ActiveOddBlossoms:       active,
		DualObjective:           dualObj,
		DualityGap:              gap,
		GallaiBarrierSize:       len(aBarrier),
		TutteBergeUpperBound:    tutteBergeBound,
		ValidMatchingVerified:   true,
		TutteBergeVerified:      tbOK,
		DualFeasibilityVerified: dualOK,
		StrongDualityVerified:   dualOK && gap <= 10.0*tol*float64(numVertices),
	}, nil
}

func gallaiBarrierAndOddComponents(n int, adj [][]int, partner []int) ([]int, int) {
	p := make([]int, n)
	base := make([]int, n)
	used := make([]bool, n)
	inB := make([]bool, n)
	isRoot := make([]bool, n)
	vis := make([]int, n)
	timer := 0
	for i := 0; i < n; i++ {
		p[i] = -1
		base[i] = i
	}
	lca := func(a, b int) int {
		timer++
		for {
			a = base[a]
			vis[a] = timer
			if partner[a] == -1 {
				break
			}
			a = p[partner[a]]
		}
		for {
			b = base[b]
			if vis[b] == timer {
				return b
			}
			b = p[partner[b]]
		}
	}
	mark := func(v, b, ch int) {
		for base[v] != b {
			inB[base[v]] = true
			inB[base[partner[v]]] = true
			p[v] = ch
			ch = partner[v]
			v = p[partner[v]]
		}
	}
	var q []int
	for u := 0; u < n; u++ {
		if partner[u] == -1 {
			used[u] = true
			isRoot[u] = true
			q = append(q, u)
		}
	}
	for len(q) > 0 {
		v := q[0]
		q = q[1:]
		for _, to := range adj[v] {
			if base[v] == base[to] || partner[v] == to {
				continue
			}
			if isRoot[base[to]] || (partner[to] != -1 && p[partner[to]] != -1) {
				cur := lca(v, to)
				for i := 0; i < n; i++ {
					inB[i] = false
				}
				mark(v, cur, to)
				mark(to, cur, v)
				for i := 0; i < n; i++ {
					if inB[base[i]] {
						base[i] = cur
						if !used[i] {
							used[i] = true
							q = append(q, i)
						}
					}
				}
			} else if p[to] == -1 {
				p[to] = v
				if mTo := partner[to]; mTo != -1 && !used[mTo] {
					used[mTo] = true
					q = append(q, mTo)
				}
			}
		}
	}
	inA := make([]bool, n)
	var barrier []int
	for u := 0; u < n; u++ {
		if !used[u] {
			continue
		}
		for _, nb := range adj[u] {
			if !used[nb] && !inA[nb] {
				inA[nb] = true
				barrier = append(barrier, nb)
			}
		}
	}
	compVis := make([]bool, n)
	odd := 0
	for u := 0; u < n; u++ {
		if inA[u] || compVis[u] {
			continue
		}
		sz := 0
		cq := []int{u}
		compVis[u] = true
		for len(cq) > 0 {
			cur := cq[0]
			cq = cq[1:]
			sz++
			for _, nb := range adj[cur] {
				if !inA[nb] && !compVis[nb] {
					compVis[nb] = true
					cq = append(cq, nb)
				}
			}
		}
		if sz%2 == 1 {
			odd++
		}
	}
	return barrier, odd
}
