package scheduler

import (
	"errors"
	"sort"
)

// WorkerPairLink represents a low-latency compatibility link between two worker nodes.
type WorkerPairLink struct {
	WorkerA string `json:"worker_a"`
	WorkerB string `json:"worker_b"`
}

// WorkerPairingPlan holds the maximum-cardinality active-standby worker pairing computed via Edmonds' Blossom algorithm.
type WorkerPairingPlan struct {
	Workers        []string          `json:"workers"`
	PairedNodes    [][2]string       `json:"paired_nodes"`
	UnpairedNodes  []string          `json:"unpaired_nodes"`
	TotalPairs     int               `json:"total_pairs"`
	FullRedundancy bool              `json:"full_redundancy"`
}

// PairRedundantWorkersBlossom pairs worker nodes into mutually-compatible active-standby redundancy pairs
// over a general topology graph (including odd-length rings) using Edmonds' Blossom shrinking algorithm.
func PairRedundantWorkersBlossom(workers []string, links []WorkerPairLink) (WorkerPairingPlan, error) {
	n := len(workers)
	if n == 0 {
		return WorkerPairingPlan{}, errors.New("scheduler: workers list must not be empty")
	}
	idx := make(map[string]int, n)
	for i, w := range workers {
		idx[w] = i
	}
	adj := make([][]int, n)
	for _, l := range links {
		u, ok1 := idx[l.WorkerA]
		v, ok2 := idx[l.WorkerB]
		if ok1 && ok2 && u != v {
			adj[u] = append(adj[u], v)
			adj[v] = append(adj[v], u)
		}
	}
	for i := range adj {
		sort.Ints(adj[i])
	}

	match := make([]int, n)
	for i := range match {
		match[i] = -1
	}
	p := make([]int, n)
	base := make([]int, n)
	used := make([]bool, n)
	blossom := make([]bool, n)
	lcaUsed := make([]int, n)
	timer := 0

	lca := func(a, b int) int {
		timer++
		for {
			a = base[a]
			lcaUsed[a] = timer
			if match[a] == -1 {
				break
			}
			a = p[match[a]]
		}
		for {
			b = base[b]
			if lcaUsed[b] == timer {
				return b
			}
			b = p[match[b]]
		}
	}

	markPath := func(v, b, children int) {
		for base[v] != b {
			blossom[base[v]] = true
			blossom[base[match[v]]] = true
			p[v] = children
			children = match[v]
			v = p[match[v]]
		}
	}

	findPath := func(root int) int {
		for i := 0; i < n; i++ {
			used[i] = false
			p[i] = -1
			base[i] = i
		}
		used[root] = true
		q := []int{root}
		for len(q) > 0 {
			v := q[0]
			q = q[1:]
			for _, to := range adj[v] {
				if base[v] == base[to] || match[v] == to {
					continue
				}
				if to == root || (match[to] != -1 && p[match[to]] != -1) {
					cur := lca(v, to)
					for i := 0; i < n; i++ {
						blossom[i] = false
					}
					markPath(v, cur, to)
					markPath(to, cur, v)
					for i := 0; i < n; i++ {
						if blossom[base[i]] {
							base[i] = cur
							if !used[i] {
								used[i] = true
								q = append(q, i)
							}
						}
					}
				} else if p[to] == -1 {
					p[to] = v
					if match[to] == -1 {
						return to
					}
					tm := match[to]
					used[tm] = true
					q = append(q, tm)
				}
			}
		}
		return -1
	}

	for i := 0; i < n; i++ {
		if match[i] == -1 {
			v := findPath(i)
			for v != -1 {
				pv := p[v]
				ppv := match[pv]
				match[v] = pv
				match[pv] = v
				v = ppv
			}
		}
	}

	var pairs [][2]string
	var unpaired []string
	for i := 0; i < n; i++ {
		if match[i] == -1 {
			unpaired = append(unpaired, workers[i])
		} else if i < match[i] {
			pairs = append(pairs, [2]string{workers[i], workers[match[i]]})
		}
	}

	return WorkerPairingPlan{
		Workers:        workers,
		PairedNodes:    pairs,
		UnpairedNodes:  unpaired,
		TotalPairs:     len(pairs),
		FullRedundancy: len(unpaired) == 0 && n%2 == 0,
	}, nil
}
