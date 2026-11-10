package solver

import "errors"

// ConstraintChordalityReport holds the Rose-Tarjan-Lueker LexBFS Perfect Elimination Ordering,
// chordality verification, and exact minimum register/slot coloring of a binary constraint graph.
type ConstraintChordalityReport struct {
	Variables          []string       `json:"variables"`
	PerfectElimOrder   []string       `json:"perfect_elim_order"`
	IsChordal          bool           `json:"is_chordal"`
	CliqueNumberOmega  int            `json:"clique_number_omega"`
	ChromaticNumberChi int            `json:"chromatic_number_chi"`
	ColorAssignment    map[string]int `json:"color_assignment"`
}

// AnalyzeConstraintGraphChordalityAndColoring runs Rose-Tarjan-Lueker LexBFS on a binary constraint
// interference graph, checks if the graph is chordal (enabling backtrack-free directional arc consistency),
// and computes an exact minimum coloring when chordal.
func AnalyzeConstraintGraphChordalityAndColoring(variables []string, conflicts [][2]string) (ConstraintChordalityReport, error) {
	n := len(variables)
	if n == 0 {
		return ConstraintChordalityReport{}, errors.New("solver: variables list must not be empty")
	}
	idx := make(map[string]int, n)
	for i, v := range variables {
		idx[v] = i
	}
	adj := make([][]bool, n)
	for i := 0; i < n; i++ {
		adj[i] = make([]bool, n)
	}
	for _, c := range conflicts {
		u, ok1 := idx[c[0]]
		v, ok2 := idx[c[1]]
		if ok1 && ok2 && u != v {
			adj[u][v] = true
			adj[v][u] = true
		}
	}

	placed := make([]bool, n)
	labels := make([][]int, n)
	lexOrder := make([]int, 0, n)

	cmpLbl := func(a, b []int) int {
		ml := len(a)
		if len(b) < ml {
			ml = len(b)
		}
		for i := 0; i < ml; i++ {
			if a[i] != b[i] {
				if a[i] > b[i] {
					return 1
				}
				return -1
			}
		}
		if len(a) > len(b) {
			return 1
		}
		if len(a) < len(b) {
			return -1
		}
		return 0
	}

	for step := n; step >= 1; step-- {
		best := -1
		for v := 0; v < n; v++ {
			if !placed[v] && (best == -1 || cmpLbl(labels[v], labels[best]) > 0) {
				best = v
			}
		}
		placed[best] = true
		lexOrder = append(lexOrder, best)
		for u := 0; u < n; u++ {
			if !placed[u] && adj[best][u] {
				labels[u] = append(labels[u], step)
			}
		}
	}

	peo := make([]int, n)
	posInPEO := make([]int, n)
	peoNames := make([]string, n)
	for i := 0; i < n; i++ {
		v := lexOrder[n-1-i]
		peo[i] = v
		posInPEO[v] = i
		peoNames[i] = variables[v]
	}

	isChordal := true
	omega := 0
	for pos, v := range peo {
		var later []int
		for u := 0; u < n; u++ {
			if adj[v][u] && posInPEO[u] > pos {
				later = append(later, u)
			}
		}
		for i := 0; i < len(later) && isChordal; i++ {
			for j := i + 1; j < len(later); j++ {
				if !adj[later[i]][later[j]] {
					isChordal = false
					break
				}
			}
		}
		if len(later)+1 > omega {
			omega = len(later) + 1
		}
	}

	colors := make([]int, n)
	colorMap := make(map[string]int, n)
	chi := 0
	for _, v := range lexOrder {
		used := make(map[int]bool)
		for u := 0; u < n; u++ {
			if adj[v][u] && colors[u] > 0 {
				used[colors[u]] = true
			}
		}
		c := 1
		for used[c] {
			c++
		}
		colors[v] = c
		colorMap[variables[v]] = c
		if c > chi {
			chi = c
		}
	}

	return ConstraintChordalityReport{
		Variables:          variables,
		PerfectElimOrder:   peoNames,
		IsChordal:          isChordal,
		CliqueNumberOmega:  omega,
		ChromaticNumberChi: chi,
		ColorAssignment:    colorMap,
	}, nil
}
