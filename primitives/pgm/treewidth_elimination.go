package pgm

import (
	"errors"
	"sort"
)

// MoralEliminationSchedule holds the minimum-fill-in variable elimination order and induced treewidth
// for a Bayesian network or Markov Random Field factor graph.
type MoralEliminationSchedule struct {
	Variables        []string   `json:"variables"`
	EliminationOrder []string   `json:"elimination_order"`
	InducedTreewidth int        `json:"induced_treewidth"`
	FillEdgesAdded   int        `json:"fill_edges_added"`
	Cliques          [][]string `json:"cliques"`
}

// OptimizeMoralGraphEliminationOrder computes a Minimum-Fill-In elimination ordering over variables
// given factor scopes (each factor scope forms a clique in the moralized interaction graph).
func OptimizeMoralGraphEliminationOrder(variables []string, factorScopes [][]string) (MoralEliminationSchedule, error) {
	n := len(variables)
	if n == 0 {
		return MoralEliminationSchedule{}, errors.New("pgm: variables must not be empty")
	}
	idxByName := make(map[string]int, n)
	for i, v := range variables {
		idxByName[v] = i
	}
	adj := make([][]bool, n)
	for i := 0; i < n; i++ {
		adj[i] = make([]bool, n)
	}
	for _, scope := range factorScopes {
		for i := 0; i < len(scope); i++ {
			u, ok1 := idxByName[scope[i]]
			if !ok1 {
				continue
			}
			for j := i + 1; j < len(scope); j++ {
				v, ok2 := idxByName[scope[j]]
				if ok2 && u != v {
					adj[u][v] = true
					adj[v][u] = true
				}
			}
		}
	}

	eliminated := make([]bool, n)
	var order []string
	var cliques [][]string
	width := 0
	fillAdded := 0

	for step := 0; step < n; step++ {
		bestV := -1
		bestFill := 1 << 30
		bestDeg := 1 << 30
		for v := 0; v < n; v++ {
			if eliminated[v] {
				continue
			}
			var nbrs []int
			for u := 0; u < n; u++ {
				if !eliminated[u] && adj[v][u] {
					nbrs = append(nbrs, u)
				}
			}
			fill := 0
			for i := 0; i < len(nbrs); i++ {
				for j := i + 1; j < len(nbrs); j++ {
					if !adj[nbrs[i]][nbrs[j]] {
						fill++
					}
				}
			}
			if fill < bestFill || (fill == bestFill && len(nbrs) < bestDeg) {
				bestFill = fill
				bestDeg = len(nbrs)
				bestV = v
			}
		}

		var nbrs []int
		clique := []string{variables[bestV]}
		for u := 0; u < n; u++ {
			if !eliminated[u] && adj[bestV][u] {
				nbrs = append(nbrs, u)
				clique = append(clique, variables[u])
			}
		}
		sort.Strings(clique)
		cliques = append(cliques, clique)
		if len(nbrs) > width {
			width = len(nbrs)
		}
		for i := 0; i < len(nbrs); i++ {
			for j := i + 1; j < len(nbrs); j++ {
				u, w := nbrs[i], nbrs[j]
				if !adj[u][w] {
					adj[u][w] = true
					adj[w][u] = true
					fillAdded++
				}
			}
		}
		eliminated[bestV] = true
		order = append(order, variables[bestV])
	}

	return MoralEliminationSchedule{
		Variables:        variables,
		EliminationOrder: order,
		InducedTreewidth: width,
		FillEdgesAdded:   fillAdded,
		Cliques:          cliques,
	}, nil
}
