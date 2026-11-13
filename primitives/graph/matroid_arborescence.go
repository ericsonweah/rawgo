// Package graph includes self-contained Edmonds-Lawler Graphic + Partition Matroid Intersection
// (provider-diversified spanning forest synthesis) incorporated from github.com/ericsonweah/rawgo/primitives/matroid
// per RawGo's zero-dependency policy.
package graph

// ProviderLink represents an undirected network link with a cloud provider color/zone ID.
type ProviderLink struct {
	ID       int `json:"id"`
	U        int `json:"u"`
	V        int `json:"v"`
	Provider int `json:"provider"`
}

// DiversifiedBackboneReport summarizes a provider-constrained spanning tree found via matroid intersection.
type DiversifiedBackboneReport struct {
	SelectedLinkIDs []int       `json:"selected_link_ids"`
	SpanningRank    int         `json:"spanning_rank"`
	ProviderUsage   map[int]int `json:"provider_usage"`
	Augmentations   int         `json:"augmentations"`
}

func graphIsForest(n int, links []ProviderLink, inS []bool) bool {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	find := func(x int) int {
		for p[x] != x {
			p[x] = p[p[x]]
			x = p[x]
		}
		return x
	}
	for i, keep := range inS {
		if !keep {
			continue
		}
		ru, rv := find(links[i].U), find(links[i].V)
		if ru == rv {
			return false
		}
		p[ru] = rv
	}
	return true
}

func graphIsQuotaOK(links []ProviderLink, caps map[int]int, inS []bool) bool {
	cnt := make(map[int]int)
	for i, keep := range inS {
		if !keep {
			continue
		}
		pr := links[i].Provider
		cnt[pr]++
		if lim, ok := caps[pr]; ok && cnt[pr] > lim {
			return false
		}
	}
	return true
}

// ComputeDiversifiedSpanningBackbone finds a maximum-cardinality forest over numNodes respecting
// per-provider link quotas providerCaps via Edmonds-Lawler matroid intersection.
func ComputeDiversifiedSpanningBackbone(numNodes int, links []ProviderLink, providerCaps map[int]int) *DiversifiedBackboneReport {
	m := len(links)
	inS := make([]bool, m)
	aug := 0
	for {
		x1 := make([]bool, m)
		x2 := make([]bool, m)
		adj := make([][]int, m)
		for y := 0; y < m; y++ {
			if inS[y] {
				continue
			}
			inS[y] = true
			x1[y] = graphIsForest(numNodes, links, inS)
			x2[y] = graphIsQuotaOK(links, providerCaps, inS)
			inS[y] = false
		}
		for x := 0; x < m; x++ {
			if !inS[x] {
				continue
			}
			inS[x] = false
			for y := 0; y < m; y++ {
				if inS[y] || y == x {
					continue
				}
				inS[y] = true
				if graphIsForest(numNodes, links, inS) {
					adj[x] = append(adj[x], y)
				}
				if graphIsQuotaOK(links, providerCaps, inS) {
					adj[y] = append(adj[y], x)
				}
				inS[y] = false
			}
			inS[x] = true
		}

		dist := make([]int, m)
		prev := make([]int, m)
		for i := range dist {
			dist[i] = -1
			prev[i] = -1
		}
		var q []int
		sink := -1
		for y := 0; y < m; y++ {
			if x1[y] {
				dist[y] = 0
				q = append(q, y)
				if x2[y] {
					sink = y
					break
				}
			}
		}
		for len(q) > 0 && sink == -1 {
			u := q[0]
			q = q[1:]
			for _, v := range adj[u] {
				if dist[v] == -1 {
					dist[v] = dist[u] + 1
					prev[v] = u
					if x2[v] {
						sink = v
						break
					}
					q = append(q, v)
				}
			}
		}
		if sink == -1 {
			break
		}
		for cur := sink; cur != -1; cur = prev[cur] {
			inS[cur] = !inS[cur]
		}
		aug++
	}

	var ids []int
	usage := make(map[int]int)
	for i, keep := range inS {
		if keep {
			ids = append(ids, links[i].ID)
			usage[links[i].Provider]++
		}
	}
	return &DiversifiedBackboneReport{
		SelectedLinkIDs: ids,
		SpanningRank:    len(ids),
		ProviderUsage:   usage,
		Augmentations:   aug,
	}
}
