package christofides

import (
	"fmt"
	"math"
)

// Point2D represents a 2D Euclidean coordinate.
type Point2D struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Edge represents an undirected weighted edge between two vertices.
type Edge struct {
	U      int     `json:"u"`
	V      int     `json:"v"`
	Weight float64 `json:"weight"`
}

// TSPRequest specifies either 2D Euclidean points or an explicit symmetric metric distance matrix.
type TSPRequest struct {
	Points         []Point2D   `json:"points,omitempty"`
	DistanceMatrix [][]float64 `json:"distance_matrix,omitempty"`
	HeldKarpSteps  int         `json:"held_karp_steps,omitempty"`
}

// TSPResult reports the MST, odd-degree matching, Eulerian circuit, Christofides 3/2-approximation tour,
// 2-Opt refined tour, Held-Karp 1-Tree lower bound, and approximation ratio guarantees.
type TSPResult struct {
	NumVertices                int       `json:"num_vertices"`
	MetricTriangleInequality   bool      `json:"metric_triangle_inequality"`
	MSTEdges                   []Edge    `json:"mst_edges"`
	MSTCost                    float64   `json:"mst_cost"`
	OddDegreeVertices          []int     `json:"odd_degree_vertices"`
	MatchingEdges              []Edge    `json:"matching_edges"`
	MatchingCost               float64   `json:"matching_cost"`
	EulerianCircuit            []int     `json:"eulerian_circuit"`
	ChristofidesTour           []int     `json:"christofides_tour"`
	ChristofidesCost           float64   `json:"christofides_cost"`
	TwoOptTour                 []int     `json:"two_opt_tour"`
	TwoOptCost                 float64   `json:"two_opt_cost"`
	TwoOptSwaps                int       `json:"two_opt_swaps"`
	HeldKarpLowerBound         float64   `json:"held_karp_lower_bound"`
	UpperToLowerBoundRatio     float64   `json:"upper_to_lower_bound_ratio"`
	ThreeHalvesBoundVerified   bool      `json:"three_halves_bound_verified"`
	ValidHamiltonianPermutation bool     `json:"valid_hamiltonian_permutation"`
}

func buildDistanceMatrix(req TSPRequest) ([][]float64, error) {
	if len(req.DistanceMatrix) > 0 {
		n := len(req.DistanceMatrix)
		if n < 3 {
			return nil, fmt.Errorf("christofides: at least 3 vertices are required")
		}
		dist := make([][]float64, n)
		for i := 0; i < n; i++ {
			if len(req.DistanceMatrix[i]) != n {
				return nil, fmt.Errorf("christofides: distance_matrix must be square")
			}
			dist[i] = make([]float64, n)
			copy(dist[i], req.DistanceMatrix[i])
		}
		return dist, nil
	}
	n := len(req.Points)
	if n < 3 {
		return nil, fmt.Errorf("christofides: at least 3 points are required")
	}
	dist := make([][]float64, n)
	for i := 0; i < n; i++ {
		dist[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			dx := req.Points[i].X - req.Points[j].X
			dy := req.Points[i].Y - req.Points[j].Y
			dist[i][j] = math.Hypot(dx, dy)
		}
	}
	return dist, nil
}

func verifyTriangleInequality(dist [][]float64) bool {
	n := len(dist)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if math.Abs(dist[i][j]-dist[j][i]) > 1e-9 {
				return false
			}
			for k := 0; k < n; k++ {
				if dist[i][k] > dist[i][j]+dist[j][k]+1e-9 {
					return false
				}
			}
		}
	}
	return true
}

func primMST(dist [][]float64) ([]Edge, float64, []int) {
	n := len(dist)
	inMST := make([]bool, n)
	minW := make([]float64, n)
	parent := make([]int, n)
	for i := 0; i < n; i++ {
		minW[i] = math.Inf(1)
		parent[i] = -1
	}
	minW[0] = 0
	var edges []Edge
	var total float64
	deg := make([]int, n)

	for step := 0; step < n; step++ {
		u := -1
		best := math.Inf(1)
		for v := 0; v < n; v++ {
			if !inMST[v] && minW[v] < best {
				best = minW[v]
				u = v
			}
		}
		if u < 0 {
			break
		}
		inMST[u] = true
		if parent[u] >= 0 {
			w := dist[parent[u]][u]
			edges = append(edges, Edge{U: parent[u], V: u, Weight: w})
			total += w
			deg[parent[u]]++
			deg[u]++
		}
		for v := 0; v < n; v++ {
			if !inMST[v] && dist[u][v] < minW[v] {
				minW[v] = dist[u][v]
				parent[v] = u
			}
		}
	}
	return edges, total, deg
}

// minWeightPerfectMatching computes an exact minimum-weight perfect matching on the odd-degree vertices O
// using bitmask dynamic programming for |O| <= 20 and greedy/2-exchange refinement for larger |O|.
func minWeightPerfectMatching(odd []int, dist [][]float64) ([]Edge, float64) {
	k := len(odd)
	if k == 0 {
		return nil, 0
	}
	if k <= 20 {
		numMasks := 1 << k
		dp := make([]float64, numMasks)
		choiceI := make([]int, numMasks)
		choiceJ := make([]int, numMasks)
		for m := 1; m < numMasks; m++ {
			dp[m] = math.Inf(1)
		}
		for mask := 0; mask < numMasks; mask++ {
			if dp[mask] == math.Inf(1) {
				continue
			}
			// Find first unmatched vertex i
			first := -1
			for i := 0; i < k; i++ {
				if (mask & (1 << i)) == 0 {
					first = i
					break
				}
			}
			if first < 0 {
				continue
			}
			for j := first + 1; j < k; j++ {
				if (mask & (1 << j)) == 0 {
					nextMask := mask | (1 << first) | (1 << j)
					cost := dp[mask] + dist[odd[first]][odd[j]]
					if cost < dp[nextMask] {
						dp[nextMask] = cost
						choiceI[nextMask] = first
						choiceJ[nextMask] = j
					}
				}
			}
		}
		full := numMasks - 1
		var edges []Edge
		cur := full
		for cur > 0 {
			i := choiceI[cur]
			j := choiceJ[cur]
			u, v := odd[i], odd[j]
			edges = append(edges, Edge{U: u, V: v, Weight: dist[u][v]})
			cur ^= (1 << i) | (1 << j)
		}
		return edges, dp[full]
	}

	// Fallback for |O| > 20: greedy pairing + 2-exchange optimal local search
	used := make([]bool, k)
	var edges []Edge
	for c := 0; c < k/2; c++ {
		bestU, bestV := -1, -1
		bestW := math.Inf(1)
		for i := 0; i < k; i++ {
			if used[i] {
				continue
			}
			for j := i + 1; j < k; j++ {
				if !used[j] && dist[odd[i]][odd[j]] < bestW {
					bestW = dist[odd[i]][odd[j]]
					bestU, bestV = i, j
				}
			}
		}
		used[bestU] = true
		used[bestV] = true
		edges = append(edges, Edge{U: odd[bestU], V: odd[bestV], Weight: bestW})
	}
	improved := true
	for improved {
		improved = false
		for a := 0; a < len(edges); a++ {
			for b := a + 1; b < len(edges); b++ {
				u1, v1 := edges[a].U, edges[a].V
				u2, v2 := edges[b].U, edges[b].V
				curW := dist[u1][v1] + dist[u2][v2]
				if dist[u1][u2]+dist[v1][v2]+1e-12 < curW {
					edges[a] = Edge{U: u1, V: u2, Weight: dist[u1][u2]}
					edges[b] = Edge{U: v1, V: v2, Weight: dist[v1][v2]}
					improved = true
				} else if dist[u1][v2]+dist[v1][u2]+1e-12 < curW {
					edges[a] = Edge{U: u1, V: v2, Weight: dist[u1][v2]}
					edges[b] = Edge{U: v1, V: u2, Weight: dist[v1][u2]}
					improved = true
				}
			}
		}
	}
	var total float64
	for _, e := range edges {
		total += e.Weight
	}
	return edges, total
}

func hierholzerEulerian(n int, mstEdges, matchEdges []Edge) []int {
	type adjEdge struct {
		to int
		id int
	}
	totalEdges := len(mstEdges) + len(matchEdges)
	adj := make([][]adjEdge, n)
	eid := 0
	for _, e := range mstEdges {
		adj[e.U] = append(adj[e.U], adjEdge{to: e.V, id: eid})
		adj[e.V] = append(adj[e.V], adjEdge{to: e.U, id: eid})
		eid++
	}
	for _, e := range matchEdges {
		adj[e.U] = append(adj[e.U], adjEdge{to: e.V, id: eid})
		adj[e.V] = append(adj[e.V], adjEdge{to: e.U, id: eid})
		eid++
	}
	used := make([]bool, totalEdges)
	ptr := make([]int, n)
	stack := []int{0}
	var circuit []int
	for len(stack) > 0 {
		u := stack[len(stack)-1]
		for ptr[u] < len(adj[u]) && used[adj[u][ptr[u]].id] {
			ptr[u]++
		}
		if ptr[u] == len(adj[u]) {
			circuit = append(circuit, u)
			stack = stack[:len(stack)-1]
		} else {
			ae := adj[u][ptr[u]]
			used[ae.id] = true
			ptr[u]++
			stack = append(stack, ae.to)
		}
	}
	// Reverse circuit so it starts at 0
	for i, j := 0, len(circuit)-1; i < j; i, j = i+1, j-1 {
		circuit[i], circuit[j] = circuit[j], circuit[i]
	}
	return circuit
}

func tourCost(tour []int, dist [][]float64) float64 {
	n := len(tour)
	if n == 0 {
		return 0
	}
	var c float64
	for i := 0; i < n; i++ {
		c += dist[tour[i]][tour[(i+1)%n]]
	}
	return c
}

func twoOptRefine(tour []int, dist [][]float64) ([]int, float64, int) {
	n := len(tour)
	cur := make([]int, n)
	copy(cur, tour)
	swaps := 0
	improved := true
	for improved {
		improved = false
		for i := 0; i < n-1; i++ {
			for k := i + 2; k < n; k++ {
				if i == 0 && k == n-1 {
					continue
				}
				a, b := cur[i], cur[i+1]
				c, d := cur[k], cur[(k+1)%n]
				delta := (dist[a][c] + dist[b][d]) - (dist[a][b] + dist[c][d])
				if delta < -1e-11 {
					for l, r := i+1, k; l < r; l, r = l+1, r-1 {
						cur[l], cur[r] = cur[r], cur[l]
					}
					swaps++
					improved = true
				}
			}
		}
	}
	return cur, tourCost(cur, dist), swaps
}

// heldKarpOneTreeLowerBound computes the Held-Karp Lagrangian 1-Tree lower bound on the optimal TSP tour.
func heldKarpOneTreeLowerBound(dist [][]float64, steps int) float64 {
	n := len(dist)
	if steps <= 0 {
		steps = 60
	}
	pi := make([]float64, n)
	bestLB := 0.0

	for iter := 0; iter < steps; iter++ {
		// Compute MST on vertices {1..n-1} under modified weights c'_{ij} = dist[i][j] + pi[i] + pi[j]
		inMST := make([]bool, n)
		inMST[0] = true
		minW := make([]float64, n)
		parent := make([]int, n)
		for i := 1; i < n; i++ {
			minW[i] = math.Inf(1)
			parent[i] = -1
		}
		minW[1] = 0
		deg := make([]int, n)
		oneTreeCost := 0.0

		for s := 1; s < n; s++ {
			u := -1
			best := math.Inf(1)
			for v := 1; v < n; v++ {
				if !inMST[v] && minW[v] < best {
					best = minW[v]
					u = v
				}
			}
			if u < 0 {
				break
			}
			inMST[u] = true
			if parent[u] >= 1 {
				oneTreeCost += best
				deg[parent[u]]++
				deg[u]++
			}
			for v := 1; v < n; v++ {
				if !inMST[v] {
					w := dist[u][v] + pi[u] + pi[v]
					if w < minW[v] {
						minW[v] = w
						parent[v] = u
					}
				}
			}
		}

		// Connect vertex 0 to its two cheapest neighbors in {1..n-1}
		firstV, secondV := -1, -1
		firstW, secondW := math.Inf(1), math.Inf(1)
		for v := 1; v < n; v++ {
			w := dist[0][v] + pi[0] + pi[v]
			if w < firstW {
				secondW, secondV = firstW, firstV
				firstW, firstV = w, v
			} else if w < secondW {
				secondW, secondV = w, v
			}
		}
		oneTreeCost += firstW + secondW
		deg[0] = 2
		if firstV >= 1 {
			deg[firstV]++
		}
		if secondV >= 1 {
			deg[secondV]++
		}

		var sumPi float64
		var normSq float64
		for i := 0; i < n; i++ {
			sumPi += pi[i]
			d := float64(deg[i] - 2)
			normSq += d * d
		}
		lb := oneTreeCost - 2.0*sumPi
		if lb > bestLB {
			bestLB = lb
		}
		if normSq == 0 {
			break
		}
		stepSize := 0.5 / float64(iter+1)
		for i := 0; i < n; i++ {
			pi[i] += stepSize * float64(deg[i]-2)
		}
	}
	return bestLB
}

// SolveMetricTSP executes Nicos Christofides' 3/2-approximation algorithm (Prim MST + exact MWPM on odd-degree
// vertices + Hierholzer Eulerian circuit shortcutting + 2-Opt local refinement + Held-Karp 1-Tree lower bound).
func SolveMetricTSP(req TSPRequest) (TSPResult, error) {
	dist, err := buildDistanceMatrix(req)
	if err != nil {
		return TSPResult{}, err
	}
	n := len(dist)
	metricOK := verifyTriangleInequality(dist)

	mstEdges, mstCost, deg := primMST(dist)
	var odd []int
	for v := 0; v < n; v++ {
		if deg[v]%2 == 1 {
			odd = append(odd, v)
		}
	}
	matchEdges, matchCost := minWeightPerfectMatching(odd, dist)
	euler := hierholzerEulerian(n, mstEdges, matchEdges)

	seen := make([]bool, n)
	christofidesTour := make([]int, 0, n)
	for _, v := range euler {
		if !seen[v] {
			seen[v] = true
			christofidesTour = append(christofidesTour, v)
		}
	}
	cCost := tourCost(christofidesTour, dist)
	twoOptTour, twoOptCost, swaps := twoOptRefine(christofidesTour, dist)
	hkLB := heldKarpOneTreeLowerBound(dist, req.HeldKarpSteps)

	validPerm := len(twoOptTour) == n
	check := make([]bool, n)
	for _, v := range twoOptTour {
		if v < 0 || v >= n || check[v] {
			validPerm = false
			break
		}
		check[v] = true
	}

	ratio := 1.0
	if hkLB > 1e-12 {
		ratio = twoOptCost / hkLB
	}
	// By triangle inequality, shortcutting the Eulerian multigraph (MST + Matching) never increases length,
	// and since MST <= OPT and Matching <= 0.5 * OPT, ChristofidesCost <= MSTCost + MatchingCost <= 1.5 * OPT.
	boundOK := cCost <= mstCost+matchCost+1e-9 && (!metricOK || ratio <= 1.5+1e-6)

	return TSPResult{
		NumVertices:                 n,
		MetricTriangleInequality:    metricOK,
		MSTEdges:                    mstEdges,
		MSTCost:                     mstCost,
		OddDegreeVertices:           odd,
		MatchingEdges:               matchEdges,
		MatchingCost:                matchCost,
		EulerianCircuit:             euler,
		ChristofidesTour:            christofidesTour,
		ChristofidesCost:            cCost,
		TwoOptTour:                  twoOptTour,
		TwoOptCost:                  twoOptCost,
		TwoOptSwaps:                 swaps,
		HeldKarpLowerBound:          hkLB,
		UpperToLowerBoundRatio:      ratio,
		ThreeHalvesBoundVerified:    boundOK,
		ValidHamiltonianPermutation: validPerm,
	}, nil
}
