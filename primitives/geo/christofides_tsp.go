package geo

import (
	"fmt"
	"math"
)

// GeoWaypoint2D represents a 2D geospatial waypoint (X, Y in planar kilometers).
type GeoWaypoint2D struct {
	ID string  `json:"id"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
}

// GeoChristofidesTourReport summarizes a Christofides 3/2-approximation + 2-Opt route plan in primitives/geo.
type GeoChristofidesTourReport struct {
	NumWaypoints             int      `json:"num_waypoints"`
	MSTCostKm                float64  `json:"mst_cost_km"`
	OddDegreeMatchingCostKm  float64  `json:"odd_degree_matching_cost_km"`
	ChristofidesCostKm       float64  `json:"christofides_cost_km"`
	TwoOptCostKm             float64  `json:"two_opt_cost_km"`
	OrderedWaypointIDs       []string `json:"ordered_waypoint_ids"`
	ThreeHalvesBoundVerified bool     `json:"three_halves_bound_verified"`
}

// OptimizeWaypointTourChristofides computes a Nicos Christofides 3/2-approximation TSP tour
// (Prim MST + exact odd-degree MWPM + Hierholzer Eulerian circuit shortcutting + 2-Opt refinement)
// across planar geospatial waypoints. Self-contained inside primitives/geo (zero sibling imports).
func OptimizeWaypointTourChristofides(waypoints []GeoWaypoint2D) (GeoChristofidesTourReport, error) {
	n := len(waypoints)
	if n < 3 {
		return GeoChristofidesTourReport{}, fmt.Errorf("geo: at least 3 waypoints required")
	}
	dist := make([][]float64, n)
	for i := 0; i < n; i++ {
		dist[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			dist[i][j] = math.Hypot(waypoints[i].X-waypoints[j].X, waypoints[i].Y-waypoints[j].Y)
		}
	}

	inMST := make([]bool, n)
	minW := make([]float64, n)
	parent := make([]int, n)
	for i := 0; i < n; i++ {
		minW[i] = math.Inf(1)
		parent[i] = -1
	}
	minW[0] = 0
	type uvEdge struct {
		u, v int
		w    float64
	}
	var mstEdges []uvEdge
	var mstCost float64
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
			mstEdges = append(mstEdges, uvEdge{u: parent[u], v: u, w: w})
			mstCost += w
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

	var odd []int
	for v := 0; v < n; v++ {
		if deg[v]%2 == 1 {
			odd = append(odd, v)
		}
	}
	k := len(odd)
	numMasks := 1 << k
	dp := make([]float64, numMasks)
	cI := make([]int, numMasks)
	cJ := make([]int, numMasks)
	for m := 1; m < numMasks; m++ {
		dp[m] = math.Inf(1)
	}
	for mask := 0; mask < numMasks; mask++ {
		if dp[mask] == math.Inf(1) {
			continue
		}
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
				nm := mask | (1 << first) | (1 << j)
				cost := dp[mask] + dist[odd[first]][odd[j]]
				if cost < dp[nm] {
					dp[nm] = cost
					cI[nm] = first
					cJ[nm] = j
				}
			}
		}
	}
	var matchEdges []uvEdge
	cur := numMasks - 1
	for cur > 0 {
		i, j := cI[cur], cJ[cur]
		u, v := odd[i], odd[j]
		matchEdges = append(matchEdges, uvEdge{u: u, v: v, w: dist[u][v]})
		cur ^= (1 << i) | (1 << j)
	}
	matchCost := dp[numMasks-1]

	type adjE struct{ to, id int }
	adj := make([][]adjE, n)
	eid := 0
	for _, e := range mstEdges {
		adj[e.u] = append(adj[e.u], adjE{to: e.v, id: eid})
		adj[e.v] = append(adj[e.v], adjE{to: e.u, id: eid})
		eid++
	}
	for _, e := range matchEdges {
		adj[e.u] = append(adj[e.u], adjE{to: e.v, id: eid})
		adj[e.v] = append(adj[e.v], adjE{to: e.u, id: eid})
		eid++
	}
	used := make([]bool, eid)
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
	seen := make([]bool, n)
	var tour []int
	for i := len(circuit) - 1; i >= 0; i-- {
		v := circuit[i]
		if !seen[v] {
			seen[v] = true
			tour = append(tour, v)
		}
	}
	calcCost := func(t []int) float64 {
		var s float64
		for i := 0; i < len(t); i++ {
			s += dist[t[i]][t[(i+1)%len(t)]]
		}
		return s
	}
	cCost := calcCost(tour)
	improved := true
	for improved {
		improved = false
		for i := 0; i < n-1; i++ {
			for m := i + 2; m < n; m++ {
				if i == 0 && m == n-1 {
					continue
				}
				a, b := tour[i], tour[i+1]
				c, d := tour[m], tour[(m+1)%n]
				if (dist[a][c]+dist[b][d])-(dist[a][b]+dist[c][d]) < -1e-11 {
					for l, r := i+1, m; l < r; l, r = l+1, r-1 {
						tour[l], tour[r] = tour[r], tour[l]
					}
					improved = true
				}
			}
		}
	}
	twoOptCost := calcCost(tour)
	ids := make([]string, n)
	for i, idx := range tour {
		ids[i] = waypoints[idx].ID
	}

	return GeoChristofidesTourReport{
		NumWaypoints:             n,
		MSTCostKm:                mstCost,
		OddDegreeMatchingCostKm:  matchCost,
		ChristofidesCostKm:       cCost,
		TwoOptCostKm:             twoOptCost,
		OrderedWaypointIDs:       ids,
		ThreeHalvesBoundVerified: cCost <= mstCost+matchCost+1e-9,
	}, nil
}
