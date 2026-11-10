package chordal

import (
	"errors"
	"sort"
)

var (
	// ErrInvalidGraph indicates a non-positive vertex count.
	ErrInvalidGraph = errors.New("chordal: vertex count must be positive")
)

// Edge represents an undirected edge {U, V}.
type Edge struct {
	U int `json:"u"`
	V int `json:"v"`
}

// CliqueTreeEdge represents a separator edge between two maximal cliques in a chordal clique tree.
type CliqueTreeEdge struct {
	FromClique int   `json:"from_clique"`
	ToClique   int   `json:"to_clique"`
	Separator  []int `json:"separator"`
}

// ChordalAnalysisReport holds the LexBFS ordering, PEO, chordality status, maximal cliques,
// clique tree edges, chromatic number chi(G), and clique number omega(G).
type ChordalAnalysisReport struct {
	NumVertices        int              `json:"num_vertices"`
	LexBFSOrder        []int            `json:"lex_bfs_order"`
	PerfectElimOrder   []int            `json:"perfect_elim_order"`
	IsChordal          bool             `json:"is_chordal"`
	WitnessNonClique   []int            `json:"witness_non_clique,omitempty"`
	MaximalCliques     [][]int          `json:"maximal_cliques"`
	CliqueTreeEdges    []CliqueTreeEdge `json:"clique_tree_edges"`
	MaximumClique      []int            `json:"maximum_clique"`
	CliqueNumberOmega  int              `json:"clique_number_omega"`
	ChromaticNumberChi int              `json:"chromatic_number_chi"`
	VertexColors       []int            `json:"vertex_colors"`
}

// LexBFSOrdering computes the Rose-Tarjan-Lueker Lexicographic Breadth-First Search ordering
// and returns (lexBFSOrder, candidatePEO) where candidatePEO is the reverse of lexBFSOrder.
func LexBFSOrdering(numVertices int, adj [][]bool) ([]int, []int) {
	placed := make([]bool, numVertices)
	labels := make([][]int, numVertices)
	lexOrder := make([]int, 0, numVertices)

	for step := numVertices; step >= 1; step-- {
		bestV := -1
		for v := 0; v < numVertices; v++ {
			if placed[v] {
				continue
			}
			if bestV == -1 || compareLexLabel(labels[v], labels[bestV]) > 0 {
				bestV = v
			}
		}
		placed[bestV] = true
		lexOrder = append(lexOrder, bestV)
		for u := 0; u < numVertices; u++ {
			if !placed[u] && adj[bestV][u] {
				labels[u] = append(labels[u], step)
			}
		}
	}

	peo := make([]int, numVertices)
	for i := 0; i < numVertices; i++ {
		peo[i] = lexOrder[numVertices-1-i]
	}
	return lexOrder, peo
}

func compareLexLabel(a, b []int) int {
	minLen := len(a)
	if len(b) < minLen {
		minLen = len(b)
	}
	for i := 0; i < minLen; i++ {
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

func isStrictSubset(small, big []int) bool {
	if len(small) >= len(big) {
		return false
	}
	i, j := 0, 0
	for i < len(small) && j < len(big) {
		if small[i] == big[j] {
			i++
			j++
		} else if small[i] > big[j] {
			j++
		} else {
			return false
		}
	}
	return i == len(small)
}

func intersectSorted(a, b []int) []int {
	var out []int
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if a[i] == b[j] {
			out = append(out, a[i])
			i++
			j++
		} else if a[i] < b[j] {
			i++
		} else {
			j++
		}
	}
	return out
}

// AnalyzeChordalGraph executes Rose-Tarjan-Lueker LexBFS chordality recognition, extracts all maximal cliques
// and a maximum-weight separator Clique Tree (Gavril / Blair-Peyton theorem), and computes exact minimum vertex coloring.
func AnalyzeChordalGraph(numVertices int, edges []Edge) (ChordalAnalysisReport, error) {
	if numVertices <= 0 {
		return ChordalAnalysisReport{}, ErrInvalidGraph
	}
	adj := make([][]bool, numVertices)
	for i := 0; i < numVertices; i++ {
		adj[i] = make([]bool, numVertices)
	}
	for _, e := range edges {
		if e.U >= 0 && e.U < numVertices && e.V >= 0 && e.V < numVertices && e.U != e.V {
			adj[e.U][e.V] = true
			adj[e.V][e.U] = true
		}
	}

	lexOrder, peo := LexBFSOrdering(numVertices, adj)
	posInPEO := make([]int, numVertices)
	for pos, v := range peo {
		posInPEO[v] = pos
	}

	isChordal := true
	var witness []int
	candidateCliques := make([][]int, 0, numVertices)
	var maxClique []int

	for pos, v := range peo {
		var laterNbrs []int
		for u := 0; u < numVertices; u++ {
			if adj[v][u] && posInPEO[u] > pos {
				laterNbrs = append(laterNbrs, u)
			}
		}
		for i := 0; i < len(laterNbrs) && isChordal; i++ {
			for j := i + 1; j < len(laterNbrs); j++ {
				if !adj[laterNbrs[i]][laterNbrs[j]] {
					isChordal = false
					witness = []int{v, laterNbrs[i], laterNbrs[j]}
					break
				}
			}
		}
		clique := append([]int{v}, laterNbrs...)
		sort.Ints(clique)
		candidateCliques = append(candidateCliques, clique)
		if isChordal && len(clique) > len(maxClique) {
			maxClique = clique
		}
	}

	// Filter maximal cliques (not strictly contained in another candidate clique)
	var maximalCliques [][]int
	for i, c := range candidateCliques {
		sub := false
		for j, other := range candidateCliques {
			if i == j {
				continue
			}
			if len(c) == len(other) && i > j {
				same := true
				for k := range c {
					if c[k] != other[k] {
						same = false
						break
					}
				}
				if same {
					sub = true
					break
				}
			} else if isStrictSubset(c, other) {
				sub = true
				break
			}
		}
		if !sub {
			maximalCliques = append(maximalCliques, c)
		}
	}

	// Build maximum-weight spanning Clique Tree over maximalCliques (Prim/Kruskal on separator sizes)
	var treeEdges []CliqueTreeEdge
	numC := len(maximalCliques)
	if numC > 1 {
		inTree := make([]bool, numC)
		inTree[0] = true
		for added := 1; added < numC; added++ {
			bestU, bestV, bestW := -1, -1, -1
			var bestSep []int
			for u := 0; u < numC; u++ {
				if !inTree[u] {
					continue
				}
				for v := 0; v < numC; v++ {
					if inTree[v] {
						continue
					}
					sep := intersectSorted(maximalCliques[u], maximalCliques[v])
					if len(sep) > bestW {
						bestW = len(sep)
						bestU = u
						bestV = v
						bestSep = sep
					}
				}
			}
			if bestV == -1 {
				break
			}
			inTree[bestV] = true
			treeEdges = append(treeEdges, CliqueTreeEdge{
				FromClique: bestU,
				ToClique:   bestV,
				Separator:  bestSep,
			})
		}
	}

	// Greedy vertex coloring in LexBFS order (reverse PEO), which is guaranteed exact optimal chi(G) = omega(G) on chordal graphs
	colors := make([]int, numVertices)
	for i := range colors {
		colors[i] = -1
	}
	maxColor := 0
	for _, v := range lexOrder {
		usedColor := make(map[int]bool)
		for u := 0; u < numVertices; u++ {
			if adj[v][u] && colors[u] >= 0 {
				usedColor[colors[u]] = true
			}
		}
		c := 1
		for usedColor[c] {
			c++
		}
		colors[v] = c
		if c > maxColor {
			maxColor = c
		}
	}

	return ChordalAnalysisReport{
		NumVertices:        numVertices,
		LexBFSOrder:        lexOrder,
		PerfectElimOrder:   peo,
		IsChordal:          isChordal,
		WitnessNonClique:   witness,
		MaximalCliques:     maximalCliques,
		CliqueTreeEdges:    treeEdges,
		MaximumClique:      maxClique,
		CliqueNumberOmega:  len(maxClique),
		ChromaticNumberChi: maxColor,
		VertexColors:       colors,
	}, nil
}
