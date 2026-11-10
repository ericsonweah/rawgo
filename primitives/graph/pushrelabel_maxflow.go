package graph

import "fmt"

// GraphPushRelabelCutReport summarizes Goldberg-Tarjan Push-Relabel max-flow/min-cut on a capacity graph.
type GraphPushRelabelCutReport struct {
	NumVertices               int   `json:"num_vertices"`
	MaxFlow                   int64 `json:"max_flow"`
	MinCutCapacity            int64 `json:"min_cut_capacity"`
	SourcePartition           []int `json:"source_partition"`
	SinkPartition             []int `json:"sink_partition"`
	PushOperations            int   `json:"push_operations"`
	RelabelOperations         int   `json:"relabel_operations"`
	MaxFlowMinCutDualityValid bool  `json:"max_flow_min_cut_duality_valid"`
}

// ComputeGraphMaxFlowMinCutPushRelabel computes maximum s-t flow and minimum s-t cut on a directed
// capacity matrix `capMatrix[u][v]` using the Goldberg-Tarjan Push-Relabel algorithm.
// Self-contained inside primitives/graph (zero sibling imports).
func ComputeGraphMaxFlowMinCutPushRelabel(capMatrix [][]int64, s, t int) (GraphPushRelabelCutReport, error) {
	n := len(capMatrix)
	if n < 2 || s < 0 || s >= n || t < 0 || t >= n || s == t {
		return GraphPushRelabelCutReport{}, fmt.Errorf("graph: invalid capacity matrix or terminals")
	}
	flow := make([][]int64, n)
	for i := 0; i < n; i++ {
		if len(capMatrix[i]) != n {
			return GraphPushRelabelCutReport{}, fmt.Errorf("graph: row %d length mismatch", i)
		}
		flow[i] = make([]int64, n)
	}

	h := make([]int, n)
	ex := make([]int64, n)
	cnt := make([]int, 2*n+2)
	cur := make([]int, n)
	h[s] = n
	cnt[0] = n - 1
	cnt[n] = 1

	var pushes, relabels int
	for v := 0; v < n; v++ {
		if capMatrix[s][v] > 0 {
			c := capMatrix[s][v]
			flow[s][v] = c
			flow[v][s] = -c
			ex[s] -= c
			ex[v] += c
			pushes++
		}
	}

	push := func(u, v int) {
		rem := capMatrix[u][v] - flow[u][v]
		d := ex[u]
		if rem < d {
			d = rem
		}
		flow[u][v] += d
		flow[v][u] -= d
		ex[u] -= d
		ex[v] += d
		pushes++
	}

	relabel := func(u int) {
		oldH := h[u]
		minH := 2 * n
		for v := 0; v < n; v++ {
			if capMatrix[u][v]-flow[u][v] > 0 && h[v]+1 < minH {
				minH = h[v] + 1
			}
		}
		cnt[oldH]--
		h[u] = minH
		if minH < len(cnt) {
			cnt[minH]++
		}
		relabels++
		if oldH > 0 && oldH < n && cnt[oldH] == 0 {
			for v := 0; v < n; v++ {
				if v != s && h[v] > oldH && h[v] < n {
					cnt[h[v]]--
					h[v] = n + 1
					cnt[h[v]]++
					cur[v] = 0
				}
			}
		}
	}

	discharge := func(u int) {
		for ex[u] > 0 {
			if cur[u] < n {
				v := cur[u]
				if capMatrix[u][v]-flow[u][v] > 0 && h[u] == h[v]+1 {
					push(u, v)
				} else {
					cur[u]++
				}
			} else {
				relabel(u)
				cur[u] = 0
			}
		}
	}

	for {
		u := -1
		bestH := -1
		for v := 0; v < n; v++ {
			if v != s && v != t && ex[v] > 0 && h[v] < n && h[v] > bestH {
				bestH = h[v]
				u = v
			}
		}
		if u == -1 {
			break
		}
		discharge(u)
	}
	for {
		u := -1
		bestH := -1
		for v := 0; v < n; v++ {
			if v != s && v != t && ex[v] > 0 && h[v] > bestH {
				bestH = h[v]
				u = v
			}
		}
		if u == -1 {
			break
		}
		discharge(u)
	}

	vis := make([]bool, n)
	vis[s] = true
	q := []int{s}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for v := 0; v < n; v++ {
			if capMatrix[u][v]-flow[u][v] > 0 && !vis[v] {
				vis[v] = true
				q = append(q, v)
			}
		}
	}

	var srcPart, snkPart []int
	var cutCap int64
	for u := 0; u < n; u++ {
		if vis[u] {
			srcPart = append(srcPart, u)
			for v := 0; v < n; v++ {
				if !vis[v] && capMatrix[u][v] > 0 {
					cutCap += capMatrix[u][v]
				}
			}
		} else {
			snkPart = append(snkPart, u)
		}
	}

	return GraphPushRelabelCutReport{
		NumVertices:               n,
		MaxFlow:                   ex[t],
		MinCutCapacity:            cutCap,
		SourcePartition:           srcPart,
		SinkPartition:             snkPart,
		PushOperations:            pushes,
		RelabelOperations:         relabels,
		MaxFlowMinCutDualityValid: ex[t] == cutCap && !vis[t],
	}, nil
}
