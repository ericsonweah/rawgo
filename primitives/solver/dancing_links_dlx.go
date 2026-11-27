// Origin: Native RawGo companion implementation aligned with primitives/dlx (Donald E. Knuth Dancing Links Algorithm X & Algorithm C).
// Maintained independently inside primitives/solver with zero sibling-module imports per AGENTS.md.
package solver

import (
	"errors"
	"fmt"
	"sort"
)

// DLXItemEntry specifies a column (and optional Algorithm C secondary color) touched by an option row.
type DLXItemEntry struct {
	Column int `json:"column"`
	Color  int `json:"color,omitempty"`
}

// DLXOptionRow specifies one candidate subset in an Exact Cover / Algorithm C problem.
type DLXOptionRow struct {
	ID    string         `json:"id"`
	Items []DLXItemEntry `json:"items"`
}

// DLXExactCoverRequest configures a Dancing Links Exact Cover / Algorithm C solve in primitives/solver.
type DLXExactCoverRequest struct {
	NumPrimary   int            `json:"num_primary"`
	NumSecondary int            `json:"num_secondary,omitempty"`
	Options      []DLXOptionRow `json:"options"`
	MaxSolutions int            `json:"max_solutions,omitempty"`
}

// DLXExactCoverResult reports enumerated covers, search telemetry, and certificate verification.
type DLXExactCoverResult struct {
	Satisfiable            bool       `json:"satisfiable"`
	UniqueSolution         bool       `json:"unique_solution"`
	SolutionCount          int        `json:"solution_count"`
	AllSolutionsEnumerated bool       `json:"all_solutions_enumerated"`
	FirstSolutionIDs       []string   `json:"first_solution_ids,omitempty"`
	Solutions              [][]string `json:"solutions,omitempty"`
	SearchNodes            int64      `json:"search_nodes"`
	CertificateVerified    bool       `json:"certificate_verified"`
}

type solverDLXNode struct {
	left, right int
	up, down    int
	col         int
	rowIdx      int
	color       int
	size        int
}

// SolveExactCoverDLX solves an Exact Cover / Algorithm C instance using Knuth's Dancing Links
// with S-heuristic MRV column branching and verifies every discovered cover independently.
func SolveExactCoverDLX(req DLXExactCoverRequest) (DLXExactCoverResult, error) {
	if req.NumPrimary <= 0 || req.NumSecondary < 0 {
		return DLXExactCoverResult{}, errors.New("solver/dlx: invalid primary/secondary column counts")
	}
	totalCols := req.NumPrimary + req.NumSecondary
	maxSols := req.MaxSolutions
	if maxSols <= 0 {
		maxSols = 500
	}

	nodes := make([]solverDLXNode, totalCols+1, totalCols+1+len(req.Options)*4)
	nodes[0] = solverDLXNode{left: req.NumPrimary, right: 1, up: 0, down: 0, col: 0, rowIdx: -1}
	for c := 1; c <= totalCols; c++ {
		if c <= req.NumPrimary {
			r := c + 1
			if c == req.NumPrimary {
				r = 0
			}
			nodes[c] = solverDLXNode{left: c - 1, right: r, up: c, down: c, col: c, rowIdx: -1}
		} else {
			nodes[c] = solverDLXNode{left: c, right: c, up: c, down: c, col: c, rowIdx: -1}
		}
	}

	for rIdx, opt := range req.Options {
		first, prev := -1, -1
		for _, it := range opt.Items {
			if it.Column < 0 || it.Column >= totalCols {
				return DLXExactCoverResult{}, fmt.Errorf("solver/dlx: column %d out of range", it.Column)
			}
			hdr := it.Column + 1
			idx := len(nodes)
			up := nodes[hdr].up
			nd := solverDLXNode{left: idx, right: idx, up: up, down: hdr, col: hdr, rowIdx: rIdx, color: it.Color}
			if first == -1 {
				first = idx
			} else {
				nd.left = prev
				nd.right = first
				nodes[prev].right = idx
				nodes[first].left = idx
			}
			prev = idx
			nodes = append(nodes, nd)
			nodes[up].down = idx
			nodes[hdr].up = idx
			nodes[hdr].size++
		}
	}

	cover := func(c int) {
		l, r := nodes[c].left, nodes[c].right
		nodes[r].left = l
		nodes[l].right = r
		for i := nodes[c].down; i != c; i = nodes[i].down {
			for j := nodes[i].right; j != i; j = nodes[j].right {
				if nodes[j].color >= 0 {
					u, d := nodes[j].up, nodes[j].down
					nodes[d].up = u
					nodes[u].down = d
					nodes[nodes[j].col].size--
				}
			}
		}
	}
	uncover := func(c int) {
		for i := nodes[c].up; i != c; i = nodes[i].up {
			for j := nodes[i].left; j != i; j = nodes[j].left {
				if nodes[j].color >= 0 {
					nodes[nodes[j].col].size++
					u, d := nodes[j].up, nodes[j].down
					nodes[d].up = j
					nodes[u].down = j
				}
			}
		}
		l, r := nodes[c].left, nodes[c].right
		nodes[r].left = c
		nodes[l].right = c
	}
	purify := func(p int) {
		c := nodes[p].col
		want := nodes[p].color
		nodes[c].color = want
		for i := nodes[c].down; i != c; i = nodes[i].down {
			if nodes[i].color == want {
				nodes[i].color = -1
			} else {
				for j := nodes[i].right; j != i; j = nodes[j].right {
					if nodes[j].color >= 0 {
						u, d := nodes[j].up, nodes[j].down
						nodes[d].up = u
						nodes[u].down = d
						nodes[nodes[j].col].size--
					}
				}
			}
		}
	}
	unpurify := func(p int) {
		c := nodes[p].col
		want := nodes[c].color
		for i := nodes[c].up; i != c; i = nodes[i].up {
			if nodes[i].color < 0 {
				nodes[i].color = want
			} else {
				for j := nodes[i].left; j != i; j = nodes[j].left {
					if nodes[j].color >= 0 {
						nodes[nodes[j].col].size++
						u, d := nodes[j].up, nodes[j].down
						nodes[d].up = j
						nodes[u].down = j
					}
				}
			}
		}
		nodes[c].color = 0
	}

	probeLimit := maxSols + 1
	var raw [][]int
	var stack []int
	var searchNodes int64
	truncated := false

	var search func()
	search = func() {
		if len(raw) >= probeLimit {
			truncated = true
			return
		}
		searchNodes++
		if nodes[0].right == 0 {
			cp := append([]int(nil), stack...)
			sort.Ints(cp)
			raw = append(raw, cp)
			return
		}
		best := nodes[0].right
		for c := nodes[best].right; c != 0; c = nodes[c].right {
			if nodes[c].size < nodes[best].size {
				best = c
			}
		}
		if nodes[best].size == 0 {
			return
		}
		cover(best)
		for r := nodes[best].down; r != best; r = nodes[r].down {
			stack = append(stack, nodes[r].rowIdx)
			for j := nodes[r].right; j != r; j = nodes[j].right {
				if nodes[j].color == 0 {
					cover(nodes[j].col)
				} else if nodes[j].color > 0 {
					purify(j)
				}
			}
			search()
			for j := nodes[r].left; j != r; j = nodes[j].left {
				if nodes[j].color == 0 {
					uncover(nodes[j].col)
				} else if nodes[j].color > 0 {
					unpurify(j)
				}
			}
			stack = stack[:len(stack)-1]
			if len(raw) >= probeLimit {
				truncated = true
				break
			}
		}
		uncover(best)
	}
	search()

	unique := len(raw) == 1 && !truncated
	allEnum := !truncated && len(raw) <= maxSols
	if len(raw) > maxSols {
		raw = raw[:maxSols]
		allEnum = false
	}

	certOK := true
	solIDs := make([][]string, len(raw))
	for i, idxs := range raw {
		prim := make([]int, req.NumPrimary)
		ids := make([]string, len(idxs))
		for k, rIdx := range idxs {
			ids[k] = req.Options[rIdx].ID
			for _, it := range req.Options[rIdx].Items {
				if it.Column < req.NumPrimary {
					prim[it.Column]++
				}
			}
		}
		for _, cnt := range prim {
			if cnt != 1 {
				certOK = false
			}
		}
		solIDs[i] = ids
	}

	var first []string
	if len(solIDs) > 0 {
		first = solIDs[0]
	}

	return DLXExactCoverResult{
		Satisfiable:            len(solIDs) > 0,
		UniqueSolution:         unique,
		SolutionCount:          len(solIDs),
		AllSolutionsEnumerated: allEnum,
		FirstSolutionIDs:       first,
		Solutions:              solIDs,
		SearchNodes:            searchNodes,
		CertificateVerified:    certOK,
	}, nil
}
