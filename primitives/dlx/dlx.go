// Package dlx implements Donald E. Knuth's Dancing Links (Algorithm X for Exact Cover
// and Algorithm C forExact Cover with Secondary Items & Color Constraints) over a
// toroidal 4-way doubly-linked sparse matrix with S-heuristic (MRV) branching and
// independent exact-cover / color-consistency certificate verification.
package dlx

import (
	"errors"
	"fmt"
	"sort"
)

// ItemEntry represents one item (column) touched by an option (row).
// For primary columns, Color is ignored (must be 0). For secondary columns,
// Color == 0 means the secondary column may be covered at most once;
// Color > 0 means multiple options may touch this secondary column iff they share the same Color.
type ItemEntry struct {
	Column int `json:"column"`
	Color  int `json:"color,omitempty"`
}

// OptionRow represents a candidate subset/placement in an Exact Cover or Algorithm C instance.
type OptionRow struct {
	ID    string      `json:"id"`
	Items []ItemEntry `json:"items"`
}

// Request specifies an Algorithm X / Algorithm C problem instance.
// Columns 0 .. NumPrimary-1 are mandatory primary items (covered >= 1 and <= 1 time).
// Columns NumPrimary .. NumPrimary+NumSecondary-1 are optional secondary items.
type Request struct {
	Name         string      `json:"name,omitempty"`
	ColumnNames  []string    `json:"column_names,omitempty"`
	NumPrimary   int         `json:"num_primary"`
	NumSecondary int         `json:"num_secondary,omitempty"`
	Options      []OptionRow `json:"options"`
	MaxSolutions int         `json:"max_solutions,omitempty"` // 0 defaults to enumerating up to 1000 solutions
}

// Solution records one verified selection of OptionRow indices and IDs.
type Solution struct {
	OptionIndices []int    `json:"option_indices"`
	OptionIDs     []string `json:"option_ids"`
}

// Result reports all enumerated solutions (up to MaxSolutions), search-tree telemetry,
// uniqueness status, and independent exact-cover / color certificate verification.
type Result struct {
	Name                   string     `json:"name,omitempty"`
	NumPrimary             int        `json:"num_primary"`
	NumSecondary           int        `json:"num_secondary"`
	NumOptions             int        `json:"num_options"`
	Satisfiable            bool       `json:"satisfiable"`
	UniqueSolution         bool       `json:"unique_solution"`
	SolutionCount          int        `json:"solution_count"`
	AllSolutionsEnumerated bool       `json:"all_solutions_enumerated"`
	Solutions              []Solution `json:"solutions,omitempty"`
	SearchNodes            int64      `json:"search_nodes"`
	Updates                int64      `json:"updates"`
	CertificateVerified    bool       `json:"certificate_verified"`
}

type dlxNode struct {
	left, right int
	up, down    int
	col         int // header node index (1..totalCols)
	rowIdx      int // index into Request.Options (-1 for column headers)
	color       int // 0 = uncolored, >0 = Algorithm C color, -1 = purified secondary header
	size        int // active node count on column headers
}

// Solve executes Knuth's Dancing Links Algorithm X / Algorithm C with Minimum-Remaining-Values
// (S-heuristic) primary column selection and verifies every discovered solution independently.
func Solve(req Request) (Result, error) {
	if req.NumPrimary <= 0 {
		return Result{}, errors.New("dlx: num_primary must be >= 1")
	}
	if req.NumSecondary < 0 {
		return Result{}, errors.New("dlx: num_secondary must be >= 0")
	}
	totalCols := req.NumPrimary + req.NumSecondary
	if totalCols > 20000 {
		return Result{}, errors.New("dlx: total columns exceeds 20000")
	}
	if len(req.Options) == 0 {
		return Result{
			Name:                   req.Name,
			NumPrimary:             req.NumPrimary,
			NumSecondary:           req.NumSecondary,
			NumOptions:             0,
			Satisfiable:            false,
			AllSolutionsEnumerated: true,
			CertificateVerified:    true,
		}, nil
	}

	maxSols := req.MaxSolutions
	if maxSols <= 0 {
		maxSols = 1000
	}

	// Node 0 is the root header of the primary column list.
	// Nodes 1 .. NumPrimary are linked into root's horizontal circular list.
	// Nodes NumPrimary+1 .. totalCols are secondary headers (self-linked horizontally so S-heuristic never branches on them!).
	nodes := make([]dlxNode, totalCols+1, totalCols+1+len(req.Options)*4)
	nodes[0] = dlxNode{left: req.NumPrimary, right: 1, up: 0, down: 0, col: 0, rowIdx: -1}
	for c := 1; c <= totalCols; c++ {
		if c <= req.NumPrimary {
			l := c - 1
			r := c + 1
			if c == req.NumPrimary {
				r = 0
			}
			nodes[c] = dlxNode{left: l, right: r, up: c, down: c, col: c, rowIdx: -1}
		} else {
			// Secondary header: isolated horizontally so root traversal skips it,
			// while vertical circular list tracks conflicting options/colors!
			nodes[c] = dlxNode{left: c, right: c, up: c, down: c, col: c, rowIdx: -1}
		}
	}

	for rIdx, opt := range req.Options {
		if len(opt.Items) == 0 {
			continue
		}
		seenCol := make(map[int]bool, len(opt.Items))
		firstNode := -1
		prevNode := -1
		for _, item := range opt.Items {
			if item.Column < 0 || item.Column >= totalCols {
				return Result{}, fmt.Errorf("dlx: option %d (%q) column %d out of range [0, %d)", rIdx, opt.ID, item.Column, totalCols)
			}
			if item.Column < req.NumPrimary && item.Color != 0 {
				return Result{}, fmt.Errorf("dlx: option %d (%q) primary column %d cannot carry non-zero color %d", rIdx, opt.ID, item.Column, item.Color)
			}
			if item.Color < 0 {
				return Result{}, fmt.Errorf("dlx: option %d (%q) color must be >= 0", rIdx, opt.ID)
			}
			if seenCol[item.Column] {
				return Result{}, fmt.Errorf("dlx: option %d (%q) duplicates column %d", rIdx, opt.ID, item.Column)
			}
			seenCol[item.Column] = true

			hdr := item.Column + 1
			idx := len(nodes)
			upNode := nodes[hdr].up
			nd := dlxNode{
				left:   idx,
				right:  idx,
				up:     upNode,
				down:   hdr,
				col:    hdr,
				rowIdx: rIdx,
				color:  item.Color,
			}
			if firstNode == -1 {
				firstNode = idx
			} else {
				nd.left = prevNode
				nd.right = firstNode
				nodes[prevNode].right = idx
				nodes[firstNode].left = idx
			}
			prevNode = idx
			nodes = append(nodes, nd)
			nodes[upNode].down = idx
			nodes[hdr].up = idx
			nodes[hdr].size++
		}
	}

	var updates int64
	var searchNodes int64

	// cover removes header c and every option touching c (used for primary columns and uncolored secondary columns).
	cover := func(c int) {
		l, r := nodes[c].left, nodes[c].right
		nodes[r].left = l
		nodes[l].right = r
		updates++
		for i := nodes[c].down; i != c; i = nodes[i].down {
			for j := nodes[i].right; j != i; j = nodes[j].right {
				if nodes[j].color >= 0 {
					u, d := nodes[j].up, nodes[j].down
					nodes[d].up = u
					nodes[u].down = d
					nodes[nodes[j].col].size--
					updates++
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

	// purify implements Knuth's Algorithm C color purification for a colored secondary node p (color > 0):
	// options on p.col with a DIFFERENT color are hidden; options with the SAME color have their nodes
	// marked color = -1 so subsequent selections of the same color won't re-purify or corrupt links!
	purify := func(p int) {
		c := nodes[p].col
		wantColor := nodes[p].color
		nodes[c].color = wantColor
		for i := nodes[c].down; i != c; i = nodes[i].down {
			if nodes[i].color == wantColor {
				nodes[i].color = -1
			} else {
				for j := nodes[i].right; j != i; j = nodes[j].right {
					if nodes[j].color >= 0 {
						u, d := nodes[j].up, nodes[j].down
						nodes[d].up = u
						nodes[u].down = d
						nodes[nodes[j].col].size--
						updates++
					}
				}
			}
		}
	}

	unpurify := func(p int) {
		c := nodes[p].col
		wantColor := nodes[c].color
		for i := nodes[c].up; i != c; i = nodes[i].up {
			if nodes[i].color < 0 {
				nodes[i].color = wantColor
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

	commitItem := func(j int) {
		if nodes[j].color == 0 {
			cover(nodes[j].col)
		} else if nodes[j].color > 0 {
			purify(j)
		}
	}

	uncommitItem := func(j int) {
		if nodes[j].color == 0 {
			uncover(nodes[j].col)
		} else if nodes[j].color > 0 {
			unpurify(j)
		}
	}

	// Probe MaxSolutions + 1 so we know definitively whether AllSolutionsEnumerated is true
	// and whether UniqueSolution holds when MaxSolutions >= 1!
	probeLimit := maxSols + 1
	var rawSolutions [][]int
	var stack []int
	truncated := false

	var search func()
	search = func() {
		if len(rawSolutions) >= probeLimit {
			truncated = true
			return
		}
		searchNodes++
		if nodes[0].right == 0 {
			solCopy := append([]int(nil), stack...)
			sort.Ints(solCopy)
			rawSolutions = append(rawSolutions, solCopy)
			return
		}

		// S-heuristic (MRV): pick uncovered primary column minimizing Size
		bestCol := nodes[0].right
		bestSize := nodes[bestCol].size
		for c := nodes[bestCol].right; c != 0; c = nodes[c].right {
			if nodes[c].size < bestSize {
				bestCol = c
				bestSize = nodes[c].size
				if bestSize == 0 {
					break
				}
			}
		}
		if bestSize == 0 {
			return
		}

		cover(bestCol)
		for r := nodes[bestCol].down; r != bestCol; r = nodes[r].down {
			stack = append(stack, nodes[r].rowIdx)
			for j := nodes[r].right; j != r; j = nodes[j].right {
				commitItem(j)
			}
			search()
			for j := nodes[r].left; j != r; j = nodes[j].left {
				uncommitItem(j)
			}
			stack = stack[:len(stack)-1]
			if len(rawSolutions) >= probeLimit {
				truncated = true
				break
			}
		}
		uncover(bestCol)
	}

	search()

	allEnumerated := !truncated && len(rawSolutions) <= maxSols
	unique := len(rawSolutions) == 1 && !truncated
	if len(rawSolutions) > maxSols {
		rawSolutions = rawSolutions[:maxSols]
		allEnumerated = false
	}

	solutions := make([]Solution, len(rawSolutions))
	allVerified := true
	for i, idxs := range rawSolutions {
		ids := make([]string, len(idxs))
		for k, rIdx := range idxs {
			id := req.Options[rIdx].ID
			if id == "" {
				id = fmt.Sprintf("opt-%d", rIdx)
			}
			ids[k] = id
		}
		solutions[i] = Solution{
			OptionIndices: idxs,
			OptionIDs:     ids,
		}
		if err := VerifyCertificate(req, idxs); err != nil {
			allVerified = false
		}
	}

	return Result{
		Name:                   req.Name,
		NumPrimary:             req.NumPrimary,
		NumSecondary:           req.NumSecondary,
		NumOptions:             len(req.Options),
		Satisfiable:            len(solutions) > 0,
		UniqueSolution:         unique,
		SolutionCount:          len(solutions),
		AllSolutionsEnumerated: allEnumerated,
		Solutions:              solutions,
		SearchNodes:            searchNodes,
		Updates:                updates,
		CertificateVerified:    allVerified,
	}, nil
}

// VerifyCertificate independently checks that optionIndices satisfies all primary exact-cover
// constraints and all secondary at-most-once / color-consistency constraints of req.
func VerifyCertificate(req Request, optionIndices []int) error {
	totalCols := req.NumPrimary + req.NumSecondary
	primaryCount := make([]int, req.NumPrimary)
	secondaryCount := make([]int, req.NumSecondary)
	secondaryColor := make([]int, req.NumSecondary)
	seenRow := make(map[int]bool, len(optionIndices))

	for _, rIdx := range optionIndices {
		if rIdx < 0 || rIdx >= len(req.Options) {
			return fmt.Errorf("dlx: certificate row index %d out of range", rIdx)
		}
		if seenRow[rIdx] {
			return fmt.Errorf("dlx: certificate duplicates option index %d", rIdx)
		}
		seenRow[rIdx] = true
		for _, item := range req.Options[rIdx].Items {
			if item.Column < 0 || item.Column >= totalCols {
				return fmt.Errorf("dlx: certificate column %d out of range", item.Column)
			}
			if item.Column < req.NumPrimary {
				primaryCount[item.Column]++
			} else {
				secIdx := item.Column - req.NumPrimary
				if item.Color == 0 {
					if secondaryCount[secIdx] > 0 {
						return fmt.Errorf("dlx: uncolored secondary column %d covered multiple times", item.Column)
					}
					secondaryCount[secIdx] = 1
				} else {
					if secondaryColor[secIdx] != 0 && secondaryColor[secIdx] != item.Color {
						return fmt.Errorf("dlx: secondary column %d color conflict (%d vs %d)", item.Column, secondaryColor[secIdx], item.Color)
					}
					if secondaryColor[secIdx] == 0 && secondaryCount[secIdx] > 0 {
						return fmt.Errorf("dlx: secondary column %d mixes colored and uncolored options", item.Column)
					}
					secondaryColor[secIdx] = item.Color
					secondaryCount[secIdx]++
				}
			}
		}
	}

	for c := 0; c < req.NumPrimary; c++ {
		if primaryCount[c] != 1 {
			return fmt.Errorf("dlx: primary column %d covered %d times (want 1)", c, primaryCount[c])
		}
	}
	return nil
}

// BuildKnuthExactCover6x7Benchmark constructs Donald Knuth's canonical 6-option x 7-item
// Exact Cover benchmark from "Dancing Links" (2000), Eq. (3), whose unique cover is {A,D} + {B,G} + {C,E,F}.
func BuildKnuthExactCover6x7Benchmark() Request {
	cols := func(cs ...int) []ItemEntry {
		out := make([]ItemEntry, len(cs))
		for i, c := range cs {
			out[i] = ItemEntry{Column: c}
		}
		return out
	}
	return Request{
		Name:        "knuth-2000-6x7-exact-cover",
		ColumnNames: []string{"A", "B", "C", "D", "E", "F", "G"},
		NumPrimary:  7,
		Options: []OptionRow{
			{ID: "R1_CEF", Items: cols(2, 4, 5)},
			{ID: "R2_ADG", Items: cols(0, 3, 6)},
			{ID: "R3_BCF", Items: cols(1, 2, 5)},
			{ID: "R4_AD", Items: cols(0, 3)},
			{ID: "R5_BG", Items: cols(1, 6)},
			{ID: "R6_DEG", Items: cols(3, 4, 6)},
		},
		MaxSolutions: 100,
	}
}

// BuildNQueens8AlgorithmCBenchmark formulates the 8-Queens problem as an Algorithm C
// instance with 16 primary items (8 ranks + 8 files) and 30 secondary items (15 sum-diagonals
// + 15 difference-diagonals), yielding all 92 classic solutions.
func BuildNQueens8AlgorithmCBenchmark() Request {
	const n = 8
	numPrimary := 2 * n
	numSecondary := 2 * (2*n - 1)
	opts := make([]OptionRow, 0, n*n)
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			d1 := numPrimary + (r + c)
			d2 := numPrimary + (2*n - 1) + (r - c + (n - 1))
			opts = append(opts, OptionRow{
				ID: fmt.Sprintf("Q(%d,%d)", r+1, c+1),
				Items: []ItemEntry{
					{Column: r},
					{Column: n + c},
					{Column: d1},
					{Column: d2},
				},
			})
		}
	}
	return Request{
		Name:         "nqueens-8-algorithm-c",
		NumPrimary:   numPrimary,
		NumSecondary: numSecondary,
		Options:      opts,
		MaxSolutions: 200,
	}
}

// BuildSudoku4x4ShidokuExactCoverBenchmark encodes a 4x4 Shidoku Latin-box puzzle into a
// 64-primary-column Exact Cover instance with a provably unique solution.
func BuildSudoku4x4ShidokuExactCoverBenchmark() Request {
	// Clues (0 = empty):
	// [1, 0, 0, 4]
	// [0, 0, 1, 0]
	// [0, 4, 0, 0]
	// [2, 0, 0, 3]
	clues := [4][4]int{
		{1, 0, 0, 4},
		{0, 0, 1, 0},
		{0, 4, 0, 0},
		{2, 0, 0, 3},
	}
	var opts []OptionRow
	for r := 0; r < 4; r++ {
		for c := 0; c < 4; c++ {
			box := (r/2)*2 + (c / 2)
			for d := 1; d <= 4; d++ {
				if clues[r][c] != 0 && clues[r][c] != d {
					continue
				}
				dv := d - 1
				opts = append(opts, OptionRow{
					ID: fmt.Sprintf("R%dC%d=%d", r+1, c+1, d),
					Items: []ItemEntry{
						{Column: r*4 + c},          // Cell constraint
						{Column: 16 + r*4 + dv},    // Row-digit constraint
						{Column: 32 + c*4 + dv},    // Col-digit constraint
						{Column: 48 + box*4 + dv},  // 2x2 Box-digit constraint
					},
				})
			}
		}
	}
	return Request{
		Name:         "shidoku-4x4-exact-cover",
		NumPrimary:   64,
		Options:      opts,
		MaxSolutions: 10,
	}
}
