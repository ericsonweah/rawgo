package sharding

import (
	"fmt"
	"math"
)

// ShardTransferMove represents moving `ShardsMoved` shards from SourceNode to TargetNode at a given unit cost.
type ShardTransferMove struct {
	SourceNode  int   `json:"source_node"`
	TargetNode  int   `json:"target_node"`
	ShardsMoved int64 `json:"shards_moved"`
	UnitCost    int64 `json:"unit_cost"`
}

// ShardMinCostRebalanceReport summarizes a minimum-cost shard migration schedule across cluster nodes.
type ShardMinCostRebalanceReport struct {
	TotalShardsMoved               int64               `json:"total_shards_moved"`
	MinimumMigrationCost           int64               `json:"minimum_migration_cost"`
	Moves                          []ShardTransferMove `json:"moves"`
	Potentials                     []int64             `json:"potentials"`
	ComplementarySlacknessVerified bool                `json:"complementary_slackness_verified"`
}

// ComputeMinCostShardRebalanceSchedule computes a minimum-cost maximum shard migration plan from
// overloaded donor nodes (`supply[i] > 0`) to underloaded receiver nodes (`demand[j] > 0`)
// subject to link bandwidth caps `capMatrix[i][j]` and network transfer costs `costMatrix[i][j]`.
// Self-contained inside primitives/sharding (zero sibling imports).
func ComputeMinCostShardRebalanceSchedule(
	supply []int64,
	demand []int64,
	capMatrix [][]int64,
	costMatrix [][]int64,
) (ShardMinCostRebalanceReport, error) {
	k := len(supply)
	if k == 0 || len(demand) != k || len(capMatrix) != k || len(costMatrix) != k {
		return ShardMinCostRebalanceReport{}, fmt.Errorf("sharding: mismatched supply/demand/matrix dimensions")
	}

	// Build bipartite flow network:
	// 0 = super-source S
	// 1..k = donor nodes
	// k+1..2k = receiver nodes
	// 2k+1 = super-sink T
	numNodes := 2*k + 2
	src := 0
	snk := 2*k + 1

	type rEdge struct {
		to   int
		rev  int
		cap  int64
		flow int64
		cost int64
		i, j int // >=0 for donor i -> receiver j
	}
	adj := make([][]rEdge, numNodes)
	addEdge := func(u, v int, cap, cost int64, di, rj int) {
		fu := len(adj[u])
		rv := len(adj[v])
		adj[u] = append(adj[u], rEdge{to: v, rev: rv, cap: cap, cost: cost, i: di, j: rj})
		adj[v] = append(adj[v], rEdge{to: u, rev: fu, cap: 0, cost: -cost, i: -1, j: -1})
	}

	for i := 0; i < k; i++ {
		if supply[i] > 0 {
			addEdge(src, 1+i, supply[i], 0, -1, -1)
		}
		if demand[i] > 0 {
			addEdge(1+k+i, snk, demand[i], 0, -1, -1)
		}
		if len(capMatrix[i]) != k || len(costMatrix[i]) != k {
			return ShardMinCostRebalanceReport{}, fmt.Errorf("sharding: row %d matrix length mismatch", i)
		}
		for j := 0; j < k; j++ {
			if capMatrix[i][j] > 0 {
				addEdge(1+i, 1+k+j, capMatrix[i][j], costMatrix[i][j], i, j)
			}
		}
	}

	const inf int64 = math.MaxInt64 / 4
	pot := make([]int64, numNodes)
	dist := make([]int64, numNodes)
	used := make([]bool, numNodes)
	pNode := make([]int, numNodes)
	pEdge := make([]int, numNodes)

	var totalFlow, totalCost int64
	for {
		for v := 0; v < numNodes; v++ {
			dist[v] = inf
			used[v] = false
			pNode[v] = -1
			pEdge[v] = -1
		}
		dist[src] = 0
		for iter := 0; iter < numNodes; iter++ {
			u := -1
			best := inf
			for v := 0; v < numNodes; v++ {
				if !used[v] && dist[v] < best {
					best = dist[v]
					u = v
				}
			}
			if u == -1 {
				break
			}
			used[u] = true
			for ei, e := range adj[u] {
				if e.cap-e.flow <= 0 {
					continue
				}
				rc := e.cost + pot[u] - pot[e.to]
				if rc < 0 {
					rc = 0
				}
				if dist[u]+rc < dist[e.to] {
					dist[e.to] = dist[u] + rc
					pNode[e.to] = u
					pEdge[e.to] = ei
				}
			}
		}
		if dist[snk] == inf {
			break
		}
		for v := 0; v < numNodes; v++ {
			if dist[v] < inf {
				pot[v] += dist[v]
			}
		}
		push := inf
		for v := snk; v != src; v = pNode[v] {
			u := pNode[v]
			ei := pEdge[v]
			if rem := adj[u][ei].cap - adj[u][ei].flow; rem < push {
				push = rem
			}
		}
		for v := snk; v != src; v = pNode[v] {
			u := pNode[v]
			ei := pEdge[v]
			rev := adj[u][ei].rev
			adj[u][ei].flow += push
			adj[v][rev].flow -= push
			totalCost += push * adj[u][ei].cost
		}
		totalFlow += push
	}

	moves := make([]ShardTransferMove, 0)
	slackOK := true
	for u := 0; u < numNodes; u++ {
		for _, e := range adj[u] {
			rem := e.cap - e.flow
			rc := e.cost + pot[u] - pot[e.to]
			if rem > 0 && rc < 0 && dist[u] < inf && dist[e.to] < inf {
				slackOK = false
			}
			if e.i >= 0 && e.flow > 0 {
				moves = append(moves, ShardTransferMove{
					SourceNode:  e.i,
					TargetNode:  e.j,
					ShardsMoved: e.flow,
					UnitCost:    e.cost,
				})
			}
		}
	}

	return ShardMinCostRebalanceReport{
		TotalShardsMoved:               totalFlow,
		MinimumMigrationCost:           totalCost,
		Moves:                          moves,
		Potentials:                     pot,
		ComplementarySlacknessVerified: slackOK,
	}, nil
}
