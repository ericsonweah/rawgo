package multigrid

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Version identifies the release version of the multigrid primitive.
const Version = "v0.2.0"

// CycleType specifies the recursive multigrid cycle schedule.
type CycleType string

const (
	// CycleV executes one recursive coarse-grid visit per level.
	CycleV CycleType = "V"
	// CycleW executes two recursive coarse-grid visits per intermediate level.
	CycleW CycleType = "W"
)

// CSRMatrix stores a sparse matrix in Compressed Sparse Row format with sorted column indices per row.
type CSRMatrix struct {
	Rows   int       `json:"rows"`
	Cols   int       `json:"cols"`
	RowPtr []int     `json:"row_ptr"`
	ColIdx []int     `json:"col_idx"`
	Values []float64 `json:"values"`
}

// Validate checks structural invariants of the CSR representation.
func (m *CSRMatrix) Validate() error {
	if m == nil {
		return errors.New("multigrid: nil CSRMatrix")
	}
	if m.Rows <= 0 || m.Cols <= 0 {
		return fmt.Errorf("multigrid: invalid CSR dimensions %dx%d", m.Rows, m.Cols)
	}
	if len(m.RowPtr) != m.Rows+1 {
		return fmt.Errorf("multigrid: RowPtr length %d does not match Rows+1 (%d)", len(m.RowPtr), m.Rows+1)
	}
	if m.RowPtr[0] != 0 {
		return fmt.Errorf("multigrid: RowPtr[0] must be 0, got %d", m.RowPtr[0])
	}
	nnz := m.RowPtr[m.Rows]
	if nnz != len(m.ColIdx) || nnz != len(m.Values) {
		return fmt.Errorf("multigrid: CSR nnz mismatch rowPtr=%d colIdx=%d values=%d", nnz, len(m.ColIdx), len(m.Values))
	}
	for i := 0; i < m.Rows; i++ {
		if m.RowPtr[i] > m.RowPtr[i+1] {
			return fmt.Errorf("multigrid: non-monotonic RowPtr at row %d", i)
		}
		for p := m.RowPtr[i]; p < m.RowPtr[i+1]; p++ {
			c := m.ColIdx[p]
			if c < 0 || c >= m.Cols {
				return fmt.Errorf("multigrid: out-of-range column %d at row %d", c, i)
			}
			v := m.Values[p]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("multigrid: non-finite entry at (%d, %d)", i, c)
			}
		}
	}
	return nil
}

// NNZ returns the number of stored sparse entries.
func (m *CSRMatrix) NNZ() int {
	if m == nil {
		return 0
	}
	return len(m.Values)
}

// NewCSRFromTriplets assembles a canonically sorted CSRMatrix from coordinate triplets, summing duplicates.
func NewCSRFromTriplets(rows, cols int, rowIdx, colIdx []int, vals []float64) (*CSRMatrix, error) {
	if rows <= 0 || cols <= 0 {
		return nil, fmt.Errorf("multigrid: invalid CSR dimensions %dx%d", rows, cols)
	}
	if len(rowIdx) != len(colIdx) || len(rowIdx) != len(vals) {
		return nil, errors.New("multigrid: triplet slice lengths must match")
	}

	type colVal struct {
		col int
		val float64
	}
	buckets := make([][]colVal, rows)
	for k := range vals {
		r, c, v := rowIdx[k], colIdx[k], vals[k]
		if r < 0 || r >= rows || c < 0 || c >= cols {
			return nil, fmt.Errorf("multigrid: triplet index (%d,%d) out of bounds %dx%d", r, c, rows, cols)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("multigrid: non-finite triplet value at (%d,%d)", r, c)
		}
		buckets[r] = append(buckets[r], colVal{col: c, val: v})
	}

	rowPtr := make([]int, rows+1)
	outCols := make([]int, 0, len(vals))
	outVals := make([]float64, 0, len(vals))

	for i := 0; i < rows; i++ {
		b := buckets[i]
		if len(b) > 1 {
			sort.Slice(b, func(p, q int) bool { return b[p].col < b[q].col })
		}
		for p := 0; p < len(b); {
			c := b[p].col
			sum := b[p].val
			p++
			for p < len(b) && b[p].col == c {
				sum += b[p].val
				p++
			}
			if sum != 0 || rEqualsC(i, c, rows, cols) {
				if sum == 0 {
					continue
				}
				outCols = append(outCols, c)
				outVals = append(outVals, sum)
			}
		}
		rowPtr[i+1] = len(outVals)
	}

	return &CSRMatrix{
		Rows:   rows,
		Cols:   cols,
		RowPtr: rowPtr,
		ColIdx: outCols,
		Values: outVals,
	}, nil
}

func rEqualsC(r, c, rows, cols int) bool {
	return rows == cols && r == c
}

// MatVec computes y = A * x into preallocated y (len(y) == A.Rows, len(x) == A.Cols).
func (m *CSRMatrix) MatVec(x, y []float64) {
	rp := m.RowPtr
	ci := m.ColIdx
	vv := m.Values
	for i := 0; i < m.Rows; i++ {
		sum := 0.0
		for p := rp[i]; p < rp[i+1]; p++ {
			sum += vv[p] * x[ci[p]]
		}
		y[i] = sum
	}
}

// Apply returns a newly allocated slice containing A * x.
func (m *CSRMatrix) Apply(x []float64) []float64 {
	y := make([]float64, m.Rows)
	m.MatVec(x, y)
	return y
}

// Residual computes r = b - A * x and returns ||r||_2.
func (m *CSRMatrix) Residual(x, b, r []float64) float64 {
	rp := m.RowPtr
	ci := m.ColIdx
	vv := m.Values
	sumSq := 0.0
	for i := 0; i < m.Rows; i++ {
		ax := 0.0
		for p := rp[i]; p < rp[i+1]; p++ {
			ax += vv[p] * x[ci[p]]
		}
		ri := b[i] - ax
		r[i] = ri
		sumSq += ri * ri
	}
	return math.Sqrt(sumSq)
}

// Transpose returns the sparse transpose A^T in CSR format with sorted column indices per row.
func (m *CSRMatrix) Transpose() *CSRMatrix {
	tRows := m.Cols
	tCols := m.Rows
	nnz := len(m.Values)
	rowPtr := make([]int, tRows+1)

	for _, c := range m.ColIdx {
		rowPtr[c+1]++
	}
	for i := 0; i < tRows; i++ {
		rowPtr[i+1] += rowPtr[i]
	}

	colIdx := make([]int, nnz)
	vals := make([]float64, nnz)
	cursor := make([]int, tRows)
	copy(cursor, rowPtr[:tRows])

	// Scanning rows i = 0..m.Rows-1 in ascending order automatically produces sorted column indices!
	for i := 0; i < m.Rows; i++ {
		for p := m.RowPtr[i]; p < m.RowPtr[i+1]; p++ {
			c := m.ColIdx[p]
			dst := cursor[c]
			colIdx[dst] = i
			vals[dst] = m.Values[p]
			cursor[c] = dst + 1
		}
	}

	return &CSRMatrix{
		Rows:   tRows,
		Cols:   tCols,
		RowPtr: rowPtr,
		ColIdx: colIdx,
		Values: vals,
	}
}

// SpGEMM computes the sparse matrix product C = A * B using Gustavson's row-wise accumulator.
func (m *CSRMatrix) SpGEMM(B *CSRMatrix) *CSRMatrix {
	if m.Cols != B.Rows {
		panic(fmt.Sprintf("multigrid: incompatible SpGEMM dimensions (%dx%d) * (%dx%d)", m.Rows, m.Cols, B.Rows, B.Cols))
	}
	rows := m.Rows
	cols := B.Cols

	marker := make([]int, cols)
	for j := range marker {
		marker[j] = -1
	}
	acc := make([]float64, cols)
	rowCols := make([]int, 0, 32)

	rowPtr := make([]int, rows+1)
	estNNZ := len(m.Values) + len(B.Values)
	outCols := make([]int, 0, estNNZ)
	outVals := make([]float64, 0, estNNZ)

	for i := 0; i < rows; i++ {
		rowCols = rowCols[:0]
		for pa := m.RowPtr[i]; pa < m.RowPtr[i+1]; pa++ {
			k := m.ColIdx[pa]
			aik := m.Values[pa]
			if aik == 0 {
				continue
			}
			for pb := B.RowPtr[k]; pb < B.RowPtr[k+1]; pb++ {
				j := B.ColIdx[pb]
				prod := aik * B.Values[pb]
				if marker[j] != i {
					marker[j] = i
					acc[j] = prod
					rowCols = append(rowCols, j)
				} else {
					acc[j] += prod
				}
			}
		}
		sort.Ints(rowCols)
		for _, j := range rowCols {
			v := acc[j]
			if v != 0 || (rows == cols && i == j) {
				if v == 0 {
					continue
				}
				outCols = append(outCols, j)
				outVals = append(outVals, v)
			}
		}
		rowPtr[i+1] = len(outVals)
	}

	return &CSRMatrix{
		Rows:   rows,
		Cols:   cols,
		RowPtr: rowPtr,
		ColIdx: outCols,
		Values: outVals,
	}
}

// BuildPoisson2DCSR builds the SPD 5-point finite-difference matrix for -Laplacian(u) = f
// on interior nodes of (0,1)^2 with nx * ny unknowns and homogeneous Dirichlet boundaries.
func BuildPoisson2DCSR(nx, ny int) *CSRMatrix {
	if nx <= 0 || ny <= 0 {
		return nil
	}
	n := nx * ny
	hx := 1.0 / float64(nx+1)
	hy := 1.0 / float64(ny+1)
	invHx2 := 1.0 / (hx * hx)
	invHy2 := 1.0 / (hy * hy)
	diag := 2.0*(invHx2 + invHy2)

	rowPtr := make([]int, n+1)
	cols := make([]int, 0, 5*n)
	vals := make([]float64, 0, 5*n)

	for j := 0; j < ny; j++ {
		for i := 0; i < nx; i++ {
			row := j*nx + i
			if j > 0 {
				cols = append(cols, row-nx)
				vals = append(vals, -invHy2)
			}
			if i > 0 {
				cols = append(cols, row-1)
				vals = append(vals, -invHx2)
			}
			cols = append(cols, row)
			vals = append(vals, diag)
			if i+1 < nx {
				cols = append(cols, row+1)
				vals = append(vals, -invHx2)
			}
			if j+1 < ny {
				cols = append(cols, row+nx)
				vals = append(vals, -invHy2)
			}
			rowPtr[row+1] = len(vals)
		}
	}

	return &CSRMatrix{
		Rows:   n,
		Cols:   n,
		RowPtr: rowPtr,
		ColIdx: cols,
		Values: vals,
	}
}

// BuildPoisson3DCSR builds the SPD 7-point finite-difference matrix for -Laplacian(u) = f
// on interior nodes of (0,1)^3 with nx * ny * nz unknowns and homogeneous Dirichlet boundaries.
func BuildPoisson3DCSR(nx, ny, nz int) *CSRMatrix {
	if nx <= 0 || ny <= 0 || nz <= 0 {
		return nil
	}
	n := nx * ny * nz
	hx := 1.0 / float64(nx+1)
	hy := 1.0 / float64(ny+1)
	hz := 1.0 / float64(nz+1)
	invHx2 := 1.0 / (hx * hx)
	invHy2 := 1.0 / (hy * hy)
	invHz2 := 1.0 / (hz * hz)
	diag := 2.0 * (invHx2 + invHy2 + invHz2)
	slab := nx * ny

	rowPtr := make([]int, n+1)
	cols := make([]int, 0, 7*n)
	vals := make([]float64, 0, 7*n)

	for k := 0; k < nz; k++ {
		for j := 0; j < ny; j++ {
			for i := 0; i < nx; i++ {
				row := k*slab + j*nx + i
				if k > 0 {
					cols = append(cols, row-slab)
					vals = append(vals, -invHz2)
				}
				if j > 0 {
					cols = append(cols, row-nx)
					vals = append(vals, -invHy2)
				}
				if i > 0 {
					cols = append(cols, row-1)
					vals = append(vals, -invHx2)
				}
				cols = append(cols, row)
				vals = append(vals, diag)
				if i+1 < nx {
					cols = append(cols, row+1)
					vals = append(vals, -invHx2)
				}
				if j+1 < ny {
					cols = append(cols, row+nx)
					vals = append(vals, -invHy2)
				}
				if k+1 < nz {
					cols = append(cols, row+slab)
					vals = append(vals, -invHz2)
				}
				rowPtr[row+1] = len(vals)
			}
		}
	}

	return &CSRMatrix{
		Rows:   n,
		Cols:   n,
		RowPtr: rowPtr,
		ColIdx: cols,
		Values: vals,
	}
}

// BuildHighContrastElliptic2DCSR builds the conservative harmonic-face-averaged SPD M-matrix
// for -div(kappa(x,y) grad(u)) = f on (0,1)^2 with nx * ny cell-centered/interior unknowns
// and homogeneous Dirichlet boundary conditions.
func BuildHighContrastElliptic2DCSR(nx, ny int, kappa func(x, y float64) float64) *CSRMatrix {
	if nx <= 0 || ny <= 0 || kappa == nil {
		return nil
	}
	n := nx * ny
	hx := 1.0 / float64(nx+1)
	hy := 1.0 / float64(ny+1)
	invHx2 := 1.0 / (hx * hx)
	invHy2 := 1.0 / (hy * hy)

	harmonic := func(k1, k2 float64) float64 {
		if k1 <= 0 || k2 <= 0 {
			return 1.0
		}
		return (2.0 * k1 * k2) / (k1 + k2)
	}

	kCell := make([]float64, n)
	for j := 0; j < ny; j++ {
		y := float64(j+1) * hy
		for i := 0; i < nx; i++ {
			x := float64(i+1) * hx
			v := kappa(x, y)
			if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
				v = 1.0
			}
			kCell[j*nx+i] = v
		}
	}

	rowPtr := make([]int, n+1)
	cols := make([]int, 0, 5*n)
	vals := make([]float64, 0, 5*n)

	for j := 0; j < ny; j++ {
		y := float64(j+1) * hy
		for i := 0; i < nx; i++ {
			x := float64(i+1) * hx
			row := j*nx + i
			kc := kCell[row]

			// South face
			var kS float64
			if j > 0 {
				kS = harmonic(kc, kCell[row-nx])
			} else {
				kS = harmonic(kc, kappa(x, 0.0))
			}
			// West face
			var kW float64
			if i > 0 {
				kW = harmonic(kc, kCell[row-1])
			} else {
				kW = harmonic(kc, kappa(0.0, y))
			}
			// East face
			var kE float64
			if i+1 < nx {
				kE = harmonic(kc, kCell[row+1])
			} else {
				kE = harmonic(kc, kappa(1.0, y))
			}
			// North face
			var kN float64
			if j+1 < ny {
				kN = harmonic(kc, kCell[row+nx])
			} else {
				kN = harmonic(kc, kappa(x, 1.0))
			}

			wS := kS * invHy2
			wW := kW * invHx2
			wE := kE * invHx2
			wN := kN * invHy2
			diag := wS + wW + wE + wN

			if j > 0 {
				cols = append(cols, row-nx)
				vals = append(vals, -wS)
			}
			if i > 0 {
				cols = append(cols, row-1)
				vals = append(vals, -wW)
			}
			cols = append(cols, row)
			vals = append(vals, diag)
			if i+1 < nx {
				cols = append(cols, row+1)
				vals = append(vals, -wE)
			}
			if j+1 < ny {
				cols = append(cols, row+nx)
				vals = append(vals, -wN)
			}
			rowPtr[row+1] = len(vals)
		}
	}

	return &CSRMatrix{
		Rows:   n,
		Cols:   n,
		RowPtr: rowPtr,
		ColIdx: cols,
		Values: vals,
	}
}

// AMGConfig parameterizes classical Ruge-Stuben Algebraic Multigrid setup and solve phases.
type AMGConfig struct {
	Theta         float64   `json:"theta"`           // Strength-of-connection threshold in (0, 1), default 0.25
	MaxLevels     int       `json:"max_levels"`      // Maximum hierarchy levels, default 12
	MinCoarseSize int       `json:"min_coarse_size"` // Direct dense solve threshold, default 48
	Cycle         CycleType `json:"cycle"`           // CycleV ("V", default) or CycleW ("W")
	PreSmooth     int       `json:"pre_smooth"`      // Symmetric Gauss-Seidel pre-smoothing sweeps, default 1
	PostSmooth    int       `json:"post_smooth"`     // Symmetric Gauss-Seidel post-smoothing sweeps, default 1
	MaxIterations int       `json:"max_iterations"`  // Maximum outer AMG or AMGCG iterations, default 100
	Tolerance     float64   `json:"tolerance"`       // Relative L2 residual convergence tolerance, default 1e-10
}

func normalizeAMGConfig(cfg AMGConfig) (AMGConfig, error) {
	if cfg.Theta <= 0 {
		cfg.Theta = 0.25
	}
	if cfg.Theta >= 1.0 {
		return cfg, fmt.Errorf("multigrid: AMG theta must be in (0, 1), got %v", cfg.Theta)
	}
	if cfg.MaxLevels <= 0 {
		cfg.MaxLevels = 12
	}
	if cfg.MinCoarseSize <= 0 {
		cfg.MinCoarseSize = 48
	}
	c := CycleType(strings.ToUpper(strings.TrimSpace(string(cfg.Cycle))))
	if c == "" {
		c = CycleV
	}
	if c != CycleV && c != CycleW {
		return cfg, fmt.Errorf("multigrid: unsupported AMG cycle %q (expected V or W)", cfg.Cycle)
	}
	cfg.Cycle = c
	if cfg.PreSmooth <= 0 {
		cfg.PreSmooth = 1
	}
	if cfg.PostSmooth <= 0 {
		cfg.PostSmooth = 1
	}
	if cfg.MaxIterations <= 0 {
		cfg.MaxIterations = 100
	}
	if cfg.Tolerance <= 0 {
		cfg.Tolerance = 1e-10
	}
	return cfg, nil
}

// AMGLevel represents a single level in a Ruge-Stuben AMG hierarchy.
type AMGLevel struct {
	Level       int        `json:"level"`
	A           *CSRMatrix `json:"a"`
	P           *CSRMatrix `json:"p,omitempty"`
	R           *CSRMatrix `json:"r,omitempty"`
	InvDiag     []float64  `json:"inv_diag"`
	CFMarker    []int8     `json:"cf_marker,omitempty"`    // 1 = Coarse (C), -1 = Fine (F)
	CoarseIndex []int      `json:"coarse_index,omitempty"` // Fine index -> Coarse index (or -1)
}

// AMGHierarchy encapsulates the precomputed Ruge-Stuben multigrid operators and coarsest dense solver.
type AMGHierarchy struct {
	Levels             []*AMGLevel `json:"levels"`
	Config             AMGConfig   `json:"config"`
	OperatorComplexity float64     `json:"operator_complexity"`
	GridComplexity     float64     `json:"grid_complexity"`

	coarseN     int
	coarseChol  []float64
	coarseLU    []float64
	coarsePiv   []int
	coarseIsSPD bool
}

// AMGResult summarizes convergence history, complexity metrics, and the computed solution vector.
type AMGResult struct {
	Iterations           int       `json:"iterations"`
	Converged            bool      `json:"converged"`
	InitialResidual      float64   `json:"initial_residual"`
	FinalResidual        float64   `json:"final_residual"`
	RelativeResidual     float64   `json:"relative_residual"`
	AvgConvergenceFactor float64   `json:"avg_convergence_factor"`
	ResidualHistory      []float64 `json:"residual_history"`
	Solution             []float64 `json:"solution"`
	Levels               int       `json:"levels"`
	OperatorComplexity   float64   `json:"operator_complexity"`
	GridComplexity       float64   `json:"grid_complexity"`
}

// BuildAMGHierarchy constructs a classical Ruge-Stuben Algebraic Multigrid hierarchy:
//  1. Strength-of-connection graph S_i = { j != i : -a_ij >= theta * max_{k != i}(-a_ik) }.
//  2. Two-pass greedy C/F splitting (independent-set measure pass + strong F-F common-C pass).
//  3. Classical direct/standard prolongation P_l, restriction R_l = P_l^T, and Galerkin coarse A_{l+1} = R_l A_l P_l.
//  4. Exact dense Cholesky (with partial-pivoting LU fallback) on the coarsest level.
func BuildAMGHierarchy(A *CSRMatrix, cfg AMGConfig) (*AMGHierarchy, error) {
	if err := A.Validate(); err != nil {
		return nil, err
	}
	if A.Rows != A.Cols {
		return nil, fmt.Errorf("multigrid: AMG requires square matrix, got %dx%d", A.Rows, A.Cols)
	}
	var err error
	cfg, err = normalizeAMGConfig(cfg)
	if err != nil {
		return nil, err
	}

	levels := make([]*AMGLevel, 0, cfg.MaxLevels)
	curA := A
	totalNNZ := 0
	totalRows := 0

	for lvl := 0; lvl < cfg.MaxLevels; lvl++ {
		n := curA.Rows
		invDiag, err := extractInvDiag(curA)
		if err != nil {
			return nil, fmt.Errorf("multigrid: level %d diagonal error: %w", lvl, err)
		}
		amgLvl := &AMGLevel{
			Level:   lvl,
			A:       curA,
			InvDiag: invDiag,
		}
		levels = append(levels, amgLvl)
		totalNNZ += curA.NNZ()
		totalRows += n

		if n <= cfg.MinCoarseSize || lvl == cfg.MaxLevels-1 {
			break
		}

		sPtr, sCol, stPtr, stCol, isStrong := buildStrengthGraph(curA, cfg.Theta)
		cf, nCoarse, coarseIdx := rugeStubenCFSplitting(n, sPtr, sCol, stPtr, stCol)
		if nCoarse == 0 || nCoarse >= n || float64(nCoarse) > 0.90*float64(n) {
			break
		}

		P := buildClassicalProlongation(curA, cf, nCoarse, coarseIdx, isStrong, sPtr, sCol)
		if P.NNZ() == 0 {
			break
		}
		R := P.Transpose()
		AP := curA.SpGEMM(P)
		coarseA := R.SpGEMM(AP)
		if coarseA.Rows == 0 || coarseA.NNZ() == 0 {
			break
		}

		amgLvl.CFMarker = cf
		amgLvl.CoarseIndex = coarseIdx
		amgLvl.P = P
		amgLvl.R = R
		curA = coarseA
	}

	coarsestA := levels[len(levels)-1].A
	h := &AMGHierarchy{
		Levels:             levels,
		Config:             cfg,
		OperatorComplexity: float64(totalNNZ) / float64(A.NNZ()),
		GridComplexity:     float64(totalRows) / float64(A.Rows),
		coarseN:            coarsestA.Rows,
	}
	if err := h.factorizeCoarsest(coarsestA); err != nil {
		return nil, err
	}
	return h, nil
}

func extractInvDiag(A *CSRMatrix) ([]float64, error) {
	invD := make([]float64, A.Rows)
	for i := 0; i < A.Rows; i++ {
		found := false
		var diag float64
		for p := A.RowPtr[i]; p < A.RowPtr[i+1]; p++ {
			if A.ColIdx[p] == i {
				diag = A.Values[p]
				found = true
				break
			}
		}
		if !found || math.Abs(diag) < 1e-30 {
			return nil, fmt.Errorf("zero or missing diagonal at row %d", i)
		}
		invD[i] = 1.0 / diag
	}
	return invD, nil
}

// buildStrengthGraph computes S_i = { j != i : -a_ij >= theta * max_{k != i}(-a_ik) }
// together with its transpose S^T and a parallel entry-level boolean flag isStrong[p] matching A.Values.
func buildStrengthGraph(A *CSRMatrix, theta float64) (sPtr, sCol, stPtr, stCol []int, isStrong []bool) {
	n := A.Rows
	nnz := len(A.Values)
	isStrong = make([]bool, nnz)
	sPtr = make([]int, n+1)
	sCol = make([]int, 0, nnz)
	stCounts := make([]int, n)

	for i := 0; i < n; i++ {
		maxNeg := 0.0
		for p := A.RowPtr[i]; p < A.RowPtr[i+1]; p++ {
			if A.ColIdx[p] == i {
				continue
			}
			neg := -A.Values[p]
			if neg > maxNeg {
				maxNeg = neg
			}
		}
		if maxNeg > 0 {
			thresh := theta * maxNeg
			for p := A.RowPtr[i]; p < A.RowPtr[i+1]; p++ {
				j := A.ColIdx[p]
				if j == i {
					continue
				}
				if -A.Values[p] >= thresh {
					isStrong[p] = true
					sCol = append(sCol, j)
					stCounts[j]++
				}
			}
		}
		sPtr[i+1] = len(sCol)
	}

	stPtr = make([]int, n+1)
	for i := 0; i < n; i++ {
		stPtr[i+1] = stPtr[i] + stCounts[i]
	}
	stCol = make([]int, len(sCol))
	cursor := make([]int, n)
	copy(cursor, stPtr[:n])
	for i := 0; i < n; i++ {
		for p := sPtr[i]; p < sPtr[i+1]; p++ {
			j := sCol[p]
			dst := cursor[j]
			stCol[dst] = i
			cursor[j] = dst + 1
		}
	}
	return sPtr, sCol, stPtr, stCol, isStrong
}

// rugeStubenCFSplitting executes classical 2-pass Ruge-Stuben Coarse/Fine splitting.
func rugeStubenCFSplitting(n int, sPtr, sCol, stPtr, stCol []int) (cf []int8, nCoarse int, coarseIdx []int) {
	cf = make([]int8, n)
	lambda := make([]int, n)

	maxBucket := 2*n + 2
	head := make([]int, maxBucket)
	for b := range head {
		head[b] = -1
	}
	prev := make([]int, n)
	next := make([]int, n)
	for i := range prev {
		prev[i] = -1
		next[i] = -1
	}

	insertBucket := func(node, val int) {
		if val < 0 {
			val = 0
		} else if val >= maxBucket {
			val = maxBucket - 1
		}
		lambda[node] = val
		first := head[val]
		prev[node] = -1
		next[node] = first
		if first != -1 {
			prev[first] = node
		}
		head[val] = node
	}

	removeBucket := func(node int) {
		val := lambda[node]
		p := prev[node]
		nx := next[node]
		if p != -1 {
			next[p] = nx
		} else if head[val] == node {
			head[val] = nx
		}
		if nx != -1 {
			prev[nx] = p
		}
		prev[node] = -1
		next[node] = -1
	}

	topBucket := 0
	undecided := 0
	// Insert in reverse order so smaller node indices sit at the front of each bucket for deterministic tie-breaking.
	for i := n - 1; i >= 0; i-- {
		degS := sPtr[i+1] - sPtr[i]
		degST := stPtr[i+1] - stPtr[i]
		if degS == 0 && degST == 0 {
			cf[i] = -1 // Isolated/Dirichlet node directly solved by smoother
			continue
		}
		insertBucket(i, degST)
		if degST > topBucket {
			topBucket = degST
		}
		undecided++
	}

	// Pass 1: Greedy maximal independent set weighted by |S_i^T|
	for undecided > 0 {
		for topBucket > 0 && head[topBucket] == -1 {
			topBucket--
		}
		if topBucket == 0 && head[0] == -1 {
			break
		}
		i := head[topBucket]
		removeBucket(i)
		undecided--

		if topBucket == 0 && (sPtr[i+1]-sPtr[i]) == 0 {
			cf[i] = -1
			continue
		}

		cf[i] = 1
		// Every undecided node j strongly influenced by i (j in S_i^T) becomes F
		for p := stPtr[i]; p < stPtr[i+1]; p++ {
			j := stCol[p]
			if cf[j] != 0 {
				continue
			}
			removeBucket(j)
			cf[j] = -1
			undecided--

			// Undecided k in S_j gain value as potential interpolatory C-points for F-node j
			for q := sPtr[j]; q < sPtr[j+1]; q++ {
				k := sCol[q]
				if cf[k] == 0 {
					removeBucket(k)
					newLam := lambda[k] + 1
					insertBucket(k, newLam)
					if newLam > topBucket {
						topBucket = newLam
					}
				}
			}
		}

		// Undecided j in S_i lose i as an undecided dependent
		for p := sPtr[i]; p < sPtr[i+1]; p++ {
			j := sCol[p]
			if cf[j] == 0 {
				removeBucket(j)
				newLam := lambda[j] - 1
				if newLam < 0 {
					newLam = 0
				}
				insertBucket(j, newLam)
			}
		}
	}

	// Pass 2: Ensure every strong F-F connection shares at least one common strong C-neighbor (Ruge-Stuben C1)
	inCi := make([]int, n)
	stamp := 0
	for i := 0; i < n; i++ {
		if cf[i] != -1 {
			continue
		}
		if sPtr[i+1] == sPtr[i] {
			continue
		}
		stamp++
		cCount := 0
		for p := sPtr[i]; p < sPtr[i+1]; p++ {
			k := sCol[p]
			if cf[k] == 1 {
				inCi[k] = stamp
				cCount++
			}
		}
		if cCount == 0 {
			cf[i] = 1
			continue
		}

		tentativeC := -1
		for p := sPtr[i]; p < sPtr[i+1]; p++ {
			m := sCol[p]
			if cf[m] != -1 {
				continue
			}
			hasCommon := false
			for q := sPtr[m]; q < sPtr[m+1]; q++ {
				if inCi[sCol[q]] == stamp {
					hasCommon = true
					break
				}
			}
			if !hasCommon {
				if tentativeC == -1 {
					cf[m] = 1
					inCi[m] = stamp
					tentativeC = m
				} else {
					cf[tentativeC] = -1
					cf[i] = 1
					break
				}
			}
		}
	}

	coarseIdx = make([]int, n)
	nCoarse = 0
	for i := 0; i < n; i++ {
		if cf[i] == 1 {
			coarseIdx[i] = nCoarse
			nCoarse++
		} else {
			coarseIdx[i] = -1
		}
	}
	return cf, nCoarse, coarseIdx
}

// buildClassicalProlongation constructs the classical Ruge-Stuben interpolation operator P_l.
func buildClassicalProlongation(
	A *CSRMatrix,
	cf []int8,
	nCoarse int,
	coarseIdx []int,
	isStrong []bool,
	sPtr, sCol []int,
) *CSRMatrix {
	n := A.Rows
	rowPtr := make([]int, n+1)
	outCols := make([]int, 0, 4*n)
	outVals := make([]float64, 0, 4*n)

	cPos := make([]int, n)
	for i := range cPos {
		cPos[i] = -1
	}

	type interpPair struct {
		col int
		val float64
	}
	var cNodes []int
	var cNumer []float64
	var mWeights []float64
	var mCols []int
	var pairs []interpPair

	for i := 0; i < n; i++ {
		if cf[i] == 1 {
			outCols = append(outCols, coarseIdx[i])
			outVals = append(outVals, 1.0)
			rowPtr[i+1] = len(outVals)
			continue
		}

		cNodes = cNodes[:0]
		cNumer = cNumer[:0]
		diag := 0.0
		weakSum := 0.0

		for p := A.RowPtr[i]; p < A.RowPtr[i+1]; p++ {
			j := A.ColIdx[p]
			v := A.Values[p]
			if j == i {
				diag = v
				continue
			}
			if !isStrong[p] {
				weakSum += v
				continue
			}
			if cf[j] == 1 {
				cPos[j] = len(cNodes)
				cNodes = append(cNodes, j)
				cNumer = append(cNumer, v)
			}
		}

		if len(cNodes) == 0 {
			rowPtr[i+1] = len(outVals)
			continue
		}

		aTildeII := diag + weakSum

		// Distribute strong F-connections D_i^s onto common strong C-points C_i
		for p := A.RowPtr[i]; p < A.RowPtr[i+1]; p++ {
			m := A.ColIdx[p]
			if m == i || !isStrong[p] || cf[m] != -1 {
				continue
			}
			aim := A.Values[p]
			mWeights = mWeights[:0]
			mCols = mCols[:0]
			sigmaM := 0.0

			for q := A.RowPtr[m]; q < A.RowPtr[m+1]; q++ {
				k := A.ColIdx[q]
				pos := cPos[k]
				if pos != -1 {
					amk := A.Values[q]
					if amk < 0 {
						sigmaM += amk
						mCols = append(mCols, pos)
						mWeights = append(mWeights, amk)
					}
				}
			}

			if sigmaM < 0 {
				scale := aim / sigmaM
				for idx, pos := range mCols {
					cNumer[pos] += scale * mWeights[idx]
				}
			} else {
				aTildeII += aim
			}
		}

		for _, j := range cNodes {
			cPos[j] = -1
		}

		if math.Abs(aTildeII) > 1e-30 {
			pairs = pairs[:0]
			invATilde := -1.0 / aTildeII
			for idx, j := range cNodes {
				w := cNumer[idx] * invATilde
				if w != 0 {
					pairs = append(pairs, interpPair{col: coarseIdx[j], val: w})
				}
			}
			sort.Slice(pairs, func(a, b int) bool { return pairs[a].col < pairs[b].col })
			for _, pr := range pairs {
				outCols = append(outCols, pr.col)
				outVals = append(outVals, pr.val)
			}
		}
		rowPtr[i+1] = len(outVals)
	}

	return &CSRMatrix{
		Rows:   n,
		Cols:   nCoarse,
		RowPtr: rowPtr,
		ColIdx: outCols,
		Values: outVals,
	}
}

func (h *AMGHierarchy) factorizeCoarsest(A *CSRMatrix) error {
	n := A.Rows
	dense := make([]float64, n*n)
	for i := 0; i < n; i++ {
		rowOff := i * n
		for p := A.RowPtr[i]; p < A.RowPtr[i+1]; p++ {
			dense[rowOff+A.ColIdx[p]] = A.Values[p]
		}
	}

	// Check symmetry and attempt Cholesky A = L * L^T first
	symTol := 1e-10
	isSym := true
	maxDiag := 0.0
	for i := 0; i < n; i++ {
		d := math.Abs(dense[i*n+i])
		if d > maxDiag {
			maxDiag = d
		}
		for j := i + 1; j < n; j++ {
			a, b := dense[i*n+j], dense[j*n+i]
			if math.Abs(a-b) > symTol*(1.0+math.Abs(a)+math.Abs(b)) {
				isSym = false
				break
			}
		}
		if !isSym {
			break
		}
	}

	if isSym && maxDiag > 0 {
		L := make([]float64, n*n)
		spd := true
		for i := 0; i < n; i++ {
			for j := 0; j <= i; j++ {
				sum := dense[i*n+j]
				for k := 0; k < j; k++ {
					sum -= L[i*n+k] * L[j*n+k]
				}
				if i == j {
					if sum <= 1e-14*maxDiag {
						spd = false
						break
					}
					L[i*n+i] = math.Sqrt(sum)
				} else {
					L[i*n+j] = sum / L[j*n+j]
				}
			}
			if !spd {
				break
			}
		}
		if spd {
			h.coarseChol = L
			h.coarseIsSPD = true
			return nil
		}
	}

	// Fallback: dense LU factorization with partial pivoting
	lu := make([]float64, n*n)
	copy(lu, dense)
	piv := make([]int, n)
	for i := 0; i < n; i++ {
		piv[i] = i
	}

	for k := 0; k < n; k++ {
		pivRow := k
		maxVal := math.Abs(lu[k*n+k])
		for i := k + 1; i < n; i++ {
			if v := math.Abs(lu[i*n+k]); v > maxVal {
				maxVal = v
				pivRow = i
			}
		}
		if maxVal < 1e-30 {
			return fmt.Errorf("multigrid: singular coarsest AMG matrix (%dx%d) at pivot %d", n, n, k)
		}
		if pivRow != k {
			piv[k], piv[pivRow] = piv[pivRow], piv[k]
			for j := 0; j < n; j++ {
				lu[k*n+j], lu[pivRow*n+j] = lu[pivRow*n+j], lu[k*n+j]
			}
		}
		invPiv := 1.0 / lu[k*n+k]
		for i := k + 1; i < n; i++ {
			lu[i*n+k] *= invPiv
			lik := lu[i*n+k]
			for j := k + 1; j < n; j++ {
				lu[i*n+j] -= lik * lu[k*n+j]
			}
		}
	}
	h.coarseLU = lu
	h.coarsePiv = piv
	h.coarseIsSPD = false
	return nil
}

func (h *AMGHierarchy) solveCoarsest(b, x []float64) {
	n := h.coarseN
	if h.coarseIsSPD {
		L := h.coarseChol
		for i := 0; i < n; i++ {
			sum := b[i]
			row := i * n
			for k := 0; k < i; k++ {
				sum -= L[row+k] * x[k]
			}
			x[i] = sum / L[row+i]
		}
		for i := n - 1; i >= 0; i-- {
			sum := x[i]
			for k := i + 1; k < n; k++ {
				sum -= L[k*n+i] * x[k]
			}
			x[i] = sum / L[i*n+i]
		}
		return
	}

	lu := h.coarseLU
	piv := h.coarsePiv
	for i := 0; i < n; i++ {
		x[i] = b[piv[i]]
	}
	for i := 0; i < n; i++ {
		row := i * n
		sum := x[i]
		for k := 0; k < i; k++ {
			sum -= lu[row+k] * x[k]
		}
		x[i] = sum
	}
	for i := n - 1; i >= 0; i-- {
		row := i * n
		sum := x[i]
		for k := i + 1; k < n; k++ {
			sum -= lu[row+k] * x[k]
		}
		x[i] = sum / lu[row+i]
	}
}

type amgWorkspace struct {
	u [][]float64
	f [][]float64
	r [][]float64
}

func newAMGWorkspace(h *AMGHierarchy) *amgWorkspace {
	L := len(h.Levels)
	ws := &amgWorkspace{
		u: make([][]float64, L),
		f: make([][]float64, L),
		r: make([][]float64, L),
	}
	for l, lvl := range h.Levels {
		n := lvl.A.Rows
		ws.u[l] = make([]float64, n)
		ws.f[l] = make([]float64, n)
		ws.r[l] = make([]float64, n)
	}
	return ws
}

// smoothSGS executes sweeps of Symmetric Gauss-Seidel (forward sweep followed by backward sweep),
// ensuring self-adjoint smoothing so one AMG cycle defines an exact SPD preconditioner for CG.
func smoothSGS(A *CSRMatrix, invDiag, u, b []float64, sweeps int) {
	n := A.Rows
	rp := A.RowPtr
	ci := A.ColIdx
	vv := A.Values
	for sw := 0; sw < sweeps; sw++ {
		for i := 0; i < n; i++ {
			res := b[i]
			for p := rp[i]; p < rp[i+1]; p++ {
				res -= vv[p] * u[ci[p]]
			}
			u[i] += res * invDiag[i]
		}
		for i := n - 1; i >= 0; i-- {
			res := b[i]
			for p := rp[i]; p < rp[i+1]; p++ {
				res -= vv[p] * u[ci[p]]
			}
			u[i] += res * invDiag[i]
		}
	}
}

func (h *AMGHierarchy) executeCycle(ws *amgWorkspace, l int) {
	last := len(h.Levels) - 1
	if l == last {
		h.solveCoarsest(ws.f[l], ws.u[l])
		return
	}
	lvl := h.Levels[l]
	ul := ws.u[l]
	fl := ws.f[l]
	rl := ws.r[l]

	smoothSGS(lvl.A, lvl.InvDiag, ul, fl, h.Config.PreSmooth)
	_ = lvl.A.Residual(ul, fl, rl)

	// Restrict residual to coarse RHS: f[l+1] = R_l * r[l]
	lvl.R.MatVec(rl, ws.f[l+1])
	uc := ws.u[l+1]
	for i := range uc {
		uc[i] = 0
	}

	h.executeCycle(ws, l+1)
	if h.Config.Cycle == CycleW && l+1 < last {
		h.executeCycle(ws, l+1)
	}

	// Prolongate coarse error correction: u[l] += P_l * u[l+1]
	rp := lvl.P.RowPtr
	ci := lvl.P.ColIdx
	vv := lvl.P.Values
	for i := 0; i < lvl.P.Rows; i++ {
		corr := 0.0
		for p := rp[i]; p < rp[i+1]; p++ {
			corr += vv[p] * uc[ci[p]]
		}
		ul[i] += corr
	}

	smoothSGS(lvl.A, lvl.InvDiag, ul, fl, h.Config.PostSmooth)
}

// SolveAMG solves A * x = b using standalone Ruge-Stuben Algebraic Multigrid V-cycles or W-cycles.
func SolveAMG(h *AMGHierarchy, b []float64, x0 []float64) (AMGResult, error) {
	if h == nil || len(h.Levels) == 0 {
		return AMGResult{}, errors.New("multigrid: empty AMGHierarchy")
	}
	n := h.Levels[0].A.Rows
	if len(b) != n {
		return AMGResult{}, fmt.Errorf("multigrid: RHS length %d does not match matrix dimension %d", len(b), n)
	}
	if len(x0) > 0 && len(x0) != n {
		return AMGResult{}, fmt.Errorf("multigrid: x0 length %d does not match matrix dimension %d", len(x0), n)
	}

	ws := newAMGWorkspace(h)
	copy(ws.f[0], b)
	if len(x0) == n {
		copy(ws.u[0], x0)
	}

	A0 := h.Levels[0].A
	initRes := A0.Residual(ws.u[0], ws.f[0], ws.r[0])
	bNorm := vecNorm2(b)
	refNorm := initRes
	if bNorm > refNorm {
		refNorm = bNorm
	}

	resHist := make([]float64, 0, h.Config.MaxIterations+1)
	resHist = append(resHist, initRes)

	if refNorm == 0 || initRes <= h.Config.Tolerance*refNorm {
		sol := make([]float64, n)
		copy(sol, ws.u[0])
		return AMGResult{
			Iterations:         0,
			Converged:          true,
			InitialResidual:    initRes,
			FinalResidual:      initRes,
			RelativeResidual:   0,
			ResidualHistory:    resHist,
			Solution:           sol,
			Levels:             len(h.Levels),
			OperatorComplexity: h.OperatorComplexity,
			GridComplexity:     h.GridComplexity,
		}, nil
	}

	converged := false
	iters := 0
	curRes := initRes
	for k := 1; k <= h.Config.MaxIterations; k++ {
		iters = k
		h.executeCycle(ws, 0)
		curRes = A0.Residual(ws.u[0], ws.f[0], ws.r[0])
		resHist = append(resHist, curRes)
		if curRes <= h.Config.Tolerance*refNorm {
			converged = true
			break
		}
	}

	relRes := 0.0
	if refNorm > 0 {
		relRes = curRes / refNorm
	}
	avgFactor := 0.0
	if initRes > 0 && curRes > 0 && iters > 0 {
		avgFactor = math.Pow(curRes/initRes, 1.0/float64(iters))
	}

	sol := make([]float64, n)
	copy(sol, ws.u[0])

	return AMGResult{
		Iterations:           iters,
		Converged:            converged,
		InitialResidual:      initRes,
		FinalResidual:        curRes,
		RelativeResidual:     relRes,
		AvgConvergenceFactor: avgFactor,
		ResidualHistory:      resHist,
		Solution:             sol,
		Levels:               len(h.Levels),
		OperatorComplexity:   h.OperatorComplexity,
		GridComplexity:       h.GridComplexity,
	}, nil
}

// SolveAMGCG solves SPD system A * x = b using Conjugate Gradient preconditioned by one symmetric
// Ruge-Stuben AMG cycle per iteration (z_k = M_AMG^{-1} r_k).
func SolveAMGCG(h *AMGHierarchy, b []float64, x0 []float64) (AMGResult, error) {
	if h == nil || len(h.Levels) == 0 {
		return AMGResult{}, errors.New("multigrid: empty AMGHierarchy")
	}
	n := h.Levels[0].A.Rows
	if len(b) != n {
		return AMGResult{}, fmt.Errorf("multigrid: RHS length %d does not match matrix dimension %d", len(b), n)
	}
	if len(x0) > 0 && len(x0) != n {
		return AMGResult{}, fmt.Errorf("multigrid: x0 length %d does not match matrix dimension %d", len(x0), n)
	}

	A := h.Levels[0].A
	x := make([]float64, n)
	if len(x0) == n {
		copy(x, x0)
	}
	r := make([]float64, n)
	initRes := A.Residual(x, b, r)
	bNorm := vecNorm2(b)
	refNorm := initRes
	if bNorm > refNorm {
		refNorm = bNorm
	}

	resHist := make([]float64, 0, h.Config.MaxIterations+1)
	resHist = append(resHist, initRes)

	if refNorm == 0 || initRes <= h.Config.Tolerance*refNorm {
		return AMGResult{
			Iterations:         0,
			Converged:          true,
			InitialResidual:    initRes,
			FinalResidual:      initRes,
			RelativeResidual:   0,
			ResidualHistory:    resHist,
			Solution:           x,
			Levels:             len(h.Levels),
			OperatorComplexity: h.OperatorComplexity,
			GridComplexity:     h.GridComplexity,
		}, nil
	}

	ws := newAMGWorkspace(h)
	applyPrecond := func(resVec, zOut []float64) {
		u0 := ws.u[0]
		for i := range u0 {
			u0[i] = 0
		}
		copy(ws.f[0], resVec)
		h.executeCycle(ws, 0)
		copy(zOut, ws.u[0])
	}

	z := make([]float64, n)
	p := make([]float64, n)
	ap := make([]float64, n)

	applyPrecond(r, z)
	copy(p, z)
	rz := vecDot(r, z)

	converged := false
	iters := 0
	curRes := initRes

	for k := 1; k <= h.Config.MaxIterations; k++ {
		iters = k
		A.MatVec(p, ap)
		pap := vecDot(p, ap)
		if math.Abs(pap) < 1e-300 {
			break
		}
		alpha := rz / pap
		for i := 0; i < n; i++ {
			x[i] += alpha * p[i]
			r[i] -= alpha * ap[i]
		}
		curRes = vecNorm2(r)
		if curRes <= h.Config.Tolerance*refNorm {
			// Verify true residual b - A*x; if recursive CG accumulated roundoff on high-contrast A,
			// refresh r = b - A*x and continue so true RelativeResidual strictly meets Tolerance.
			trueCheck := A.Residual(x, b, r)
			curRes = trueCheck
			resHist = append(resHist, curRes)
			if trueCheck <= h.Config.Tolerance*refNorm {
				converged = true
				break
			}
			applyPrecond(r, z)
			copy(p, z)
			rz = vecDot(r, z)
			continue
		}
		resHist = append(resHist, curRes)

		applyPrecond(r, z)
		rzNew := vecDot(r, z)
		if math.Abs(rz) < 1e-300 {
			break
		}
		beta := rzNew / rz
		for i := 0; i < n; i++ {
			p[i] = z[i] + beta*p[i]
		}
		rz = rzNew
	}

	// Recompute true residual ||b - A x||_2 to certify absence of recursive CG drift
	trueRes := A.Residual(x, b, r)
	resHist[len(resHist)-1] = trueRes

	relRes := 0.0
	if refNorm > 0 {
		relRes = trueRes / refNorm
	}
	avgFactor := 0.0
	if initRes > 0 && trueRes > 0 && iters > 0 {
		avgFactor = math.Pow(trueRes/initRes, 1.0/float64(iters))
	}

	return AMGResult{
		Iterations:           iters,
		Converged:            converged && trueRes <= 10.0*h.Config.Tolerance*refNorm,
		InitialResidual:      initRes,
		FinalResidual:        trueRes,
		RelativeResidual:     relRes,
		AvgConvergenceFactor: avgFactor,
		ResidualHistory:      resHist,
		Solution:             x,
		Levels:               len(h.Levels),
		OperatorComplexity:   h.OperatorComplexity,
		GridComplexity:       h.GridComplexity,
	}, nil
}

// SolveUnpreconditionedCG solves SPD system A * x = b using standard unpreconditioned Conjugate Gradient.
func SolveUnpreconditionedCG(A *CSRMatrix, b []float64, tol float64, maxIter int) (AMGResult, error) {
	if err := A.Validate(); err != nil {
		return AMGResult{}, err
	}
	if A.Rows != A.Cols || len(b) != A.Rows {
		return AMGResult{}, errors.New("multigrid: incompatible matrix/RHS dimensions in CG")
	}
	if tol <= 0 {
		tol = 1e-10
	}
	if maxIter <= 0 {
		maxIter = 2000
	}

	n := A.Rows
	x := make([]float64, n)
	r := make([]float64, n)
	copy(r, b)
	p := make([]float64, n)
	copy(p, r)
	ap := make([]float64, n)

	rr := vecDot(r, r)
	initRes := math.Sqrt(rr)
	resHist := make([]float64, 0, maxIter+1)
	resHist = append(resHist, initRes)

	if initRes == 0 {
		return AMGResult{Converged: true, ResidualHistory: resHist, Solution: x, Levels: 1, OperatorComplexity: 1, GridComplexity: 1}, nil
	}

	converged := false
	iters := 0
	curRes := initRes
	for k := 1; k <= maxIter; k++ {
		iters = k
		A.MatVec(p, ap)
		pap := vecDot(p, ap)
		if math.Abs(pap) < 1e-300 {
			break
		}
		alpha := rr / pap
		for i := 0; i < n; i++ {
			x[i] += alpha * p[i]
			r[i] -= alpha * ap[i]
		}
		rrNew := vecDot(r, r)
		curRes = math.Sqrt(rrNew)
		resHist = append(resHist, curRes)
		if curRes <= tol*initRes {
			converged = true
			break
		}
		beta := rrNew / rr
		for i := 0; i < n; i++ {
			p[i] = r[i] + beta*p[i]
		}
		rr = rrNew
	}

	trueRes := A.Residual(x, b, r)
	relRes := trueRes / initRes
	avgFactor := 0.0
	if iters > 0 && trueRes > 0 {
		avgFactor = math.Pow(trueRes/initRes, 1.0/float64(iters))
	}
	return AMGResult{
		Iterations:           iters,
		Converged:            converged,
		InitialResidual:      initRes,
		FinalResidual:        trueRes,
		RelativeResidual:     relRes,
		AvgConvergenceFactor: avgFactor,
		ResidualHistory:      resHist,
		Solution:             x,
		Levels:               1,
		OperatorComplexity:   1.0,
		GridComplexity:       1.0,
	}, nil
}

func vecDot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func vecNorm2(a []float64) float64 {
	return math.Sqrt(vecDot(a, a))
}

// FMG2DRequest configures a Geometric Full Multigrid (nested iteration) solve of
// -Laplacian(u) + kappa * u = f on [0,1]^2 with Dirichlet boundary conditions.
type FMG2DRequest struct {
	Levels           int                         `json:"levels"`            // Dyadic hierarchy levels L in [2, 9], finest grid (2^L + 1) x (2^L + 1)
	VCyclesPerLevel  int                         `json:"v_cycles_per_level"` // V-cycles per nested FMG stage (default 1)
	PreSmooth        int                         `json:"pre_smooth"`        // Red-Black Gauss-Seidel pre-smoothing sweeps (default 2)
	PostSmooth       int                         `json:"post_smooth"`       // Red-Black Gauss-Seidel post-smoothing sweeps (default 2)
	FMGInterpolation string                      `json:"fmg_interpolation"` // "bicubic" (default, 4th-order outer prolongation) or "bilinear"
	HelmholtzKappa   float64                     `json:"helmholtz_kappa"`   // >= 0 for -Laplacian(u) + kappa*u = f
	ModeX            int                         `json:"mode_x"`            // Default manufactured mode sin(mode_x*pi*x)*sin(mode_y*pi*y) when RHSFunc == nil
	ModeY            int                         `json:"mode_y"`
	RHSFunc          func(x, y float64) float64  `json:"-"` // Optional custom right-hand side f(x, y)
	BoundaryFunc     func(x, y float64) float64  `json:"-"` // Optional Dirichlet boundary g(x, y) on dOmega (default 0)
	ExactFunc        func(x, y float64) float64  `json:"-"` // Optional exact solution u*(x, y) for O(h^2) error certification
}

// FMG2DResult reports the Full Multigrid nested-iteration solution and O(h^2) discretization accuracy.
type FMG2DResult struct {
	Levels                  int       `json:"levels"`
	FinestGridSize          int       `json:"finest_grid_size"`
	MeshSize                float64   `json:"mesh_size"`
	VCyclesPerLevel         int       `json:"v_cycles_per_level"`
	FMGInterpolation        string    `json:"fmg_interpolation"`
	FinestResidualL2        float64   `json:"finest_residual_l2"`
	DiscretizationL2Error   float64   `json:"discretization_l2_error"`
	DiscretizationLInfError float64   `json:"discretization_linf_error"`
	ScaledH2ErrorRatio      float64   `json:"scaled_h2_error_ratio"` // ||u_h - u*||_L2 / h^2
	LevelDiscretizationL2   []float64 `json:"level_discretization_l2"`
	Solution                []float64 `json:"solution"`
}

// SolveFMG2D executes nested Full Multigrid iteration from the coarsest 3x3 grid up to the
// finest (2^L + 1) x (2^L + 1) grid using bicubic (or bilinear) FMG prolongation and V-cycles,
// achieving O(h^2) discretization accuracy in a single FMG pass.
func SolveFMG2D(req FMG2DRequest) (FMG2DResult, error) {
	L := req.Levels
	if L == 0 {
		L = 6 // 65x65 finest grid by default
	}
	if L < 2 || L > 9 {
		return FMG2DResult{}, fmt.Errorf("multigrid: FMG levels must be in [2, 9], got %d", L)
	}
	vCycles := req.VCyclesPerLevel
	if vCycles <= 0 {
		vCycles = 1
	}
	nu1 := req.PreSmooth
	if nu1 <= 0 {
		nu1 = 2
	}
	nu2 := req.PostSmooth
	if nu2 <= 0 {
		nu2 = 2
	}
	interp := strings.ToLower(strings.TrimSpace(req.FMGInterpolation))
	if interp == "" {
		interp = "bicubic"
	}
	if interp != "bicubic" && interp != "bilinear" {
		return FMG2DResult{}, fmt.Errorf("multigrid: unsupported fmg_interpolation %q (use bicubic or bilinear)", req.FMGInterpolation)
	}
	kappa := req.HelmholtzKappa
	if kappa < 0 {
		return FMG2DResult{}, errors.New("multigrid: helmholtz_kappa must be non-negative")
	}

	mx := req.ModeX
	if mx <= 0 {
		mx = 1
	}
	my := req.ModeY
	if my <= 0 {
		my = 1
	}

	rhsFn := req.RHSFunc
	exactFn := req.ExactFunc
	bdyFn := req.BoundaryFunc
	if rhsFn == nil {
		eigVal := float64(mx*mx+my*my)*math.Pi*math.Pi + kappa
		rhsFn = func(x, y float64) float64 {
			return eigVal * math.Sin(float64(mx)*math.Pi*x) * math.Sin(float64(my)*math.Pi*y)
		}
		if exactFn == nil && bdyFn == nil {
			exactFn = func(x, y float64) float64 {
				return math.Sin(float64(mx)*math.Pi*x) * math.Sin(float64(my)*math.Pi*y)
			}
		}
	}
	if bdyFn == nil && exactFn != nil {
		bdyFn = exactFn
	}

	u := make([][]float64, L)
	f := make([][]float64, L)
	fPDE := make([][]float64, L)
	r := make([][]float64, L)
	nGrid := make([]int, L)
	hGrid := make([]float64, L)

	for l := 0; l < L; l++ {
		nl := (1 << uint(l+1)) + 1
		hl := 1.0 / float64(nl-1)
		nGrid[l] = nl
		hGrid[l] = hl
		u[l] = make([]float64, nl*nl)
		f[l] = make([]float64, nl*nl)
		fPDE[l] = make([]float64, nl*nl)
		r[l] = make([]float64, nl*nl)

		for j := 0; j < nl; j++ {
			y := float64(j) * hl
			for i := 0; i < nl; i++ {
				x := float64(i) * hl
				idx := j*nl + i
				if i == 0 || i == nl-1 || j == 0 || j == nl-1 {
					if bdyFn != nil {
						u[l][idx] = bdyFn(x, y)
					}
				} else {
					fPDE[l][idx] = rhsFn(x, y)
				}
			}
		}
	}

	smoothRBGS := func(l, sweeps int) {
		nl := nGrid[l]
		hl := hGrid[l]
		h2 := hl * hl
		diag := 4.0 + kappa*h2
		ul := u[l]
		fl := f[l]
		for sw := 0; sw < sweeps; sw++ {
			for color := 0; color < 2; color++ {
				for j := 1; j < nl-1; j++ {
					row := j * nl
					for i := 1; i < nl-1; i++ {
						if (i+j)&1 != color {
							continue
						}
						idx := row + i
						sumN := ul[idx-1] + ul[idx+1] + ul[idx-nl] + ul[idx+nl]
						ul[idx] = (h2*fl[idx] + sumN) / diag
					}
				}
			}
		}
	}

	computeResidual := func(l int) float64 {
		nl := nGrid[l]
		hl := hGrid[l]
		invH2 := 1.0 / (hl * hl)
		ul := u[l]
		fl := f[l]
		rl := r[l]
		sumSq := 0.0
		for j := 1; j < nl-1; j++ {
			row := j * nl
			for i := 1; i < nl-1; i++ {
				idx := row + i
				au := (4.0*ul[idx]-ul[idx-1]-ul[idx+1]-ul[idx-nl]-ul[idx+nl])*invH2 + kappa*ul[idx]
				res := fl[idx] - au
				rl[idx] = res
				sumSq += res * res
			}
		}
		return math.Sqrt(sumSq * hl * hl)
	}

	restrictFullWeighting := func(l int) {
		nfine := nGrid[l]
		ncoarse := nGrid[l-1]
		rf := r[l]
		fc := f[l-1]
		uc := u[l-1]
		for i := range uc {
			uc[i] = 0
			fc[i] = 0
		}
		for jc := 1; jc < ncoarse-1; jc++ {
			jf := 2 * jc
			for ic := 1; ic < ncoarse-1; ic++ {
				ifine := 2 * ic
				center := jf*nfine + ifine
				val := 4.0 * rf[center]
				val += 2.0 * (rf[center-1] + rf[center+1] + rf[center-nfine] + rf[center+nfine])
				val += rf[center-nfine-1] + rf[center-nfine+1] + rf[center+nfine-1] + rf[center+nfine+1]
				fc[jc*ncoarse+ic] = val / 16.0
			}
		}
	}

	prolongateCorrectionBilinear := func(l int) {
		nfine := nGrid[l]
		ncoarse := nGrid[l-1]
		uf := u[l]
		uc := u[l-1]
		for jc := 0; jc < ncoarse-1; jc++ {
			jf := 2 * jc
			for ic := 0; ic < ncoarse-1; ic++ {
				ifine := 2 * ic
				c00 := uc[jc*ncoarse+ic]
				c10 := uc[jc*ncoarse+ic+1]
				c01 := uc[(jc+1)*ncoarse+ic]
				c11 := uc[(jc+1)*ncoarse+ic+1]

				if jf > 0 && jf < nfine-1 && ifine > 0 && ifine < nfine-1 {
					uf[jf*nfine+ifine] += c00
				}
				if jf > 0 && jf < nfine-1 && ifine+1 < nfine-1 {
					uf[jf*nfine+ifine+1] += 0.5 * (c00 + c10)
				}
				if jf+1 < nfine-1 && ifine > 0 && ifine < nfine-1 {
					uf[(jf+1)*nfine+ifine] += 0.5 * (c00 + c01)
				}
				if jf+1 < nfine-1 && ifine+1 < nfine-1 {
					uf[(jf+1)*nfine+ifine+1] += 0.25 * (c00 + c10 + c01 + c11)
				}
			}
		}
	}

	var vCycle func(l int)
	vCycle = func(l int) {
		if l == 0 {
			h0 := hGrid[0]
			h2 := h0 * h0
			uc := u[0]
			sumBdy := uc[0*3+1] + uc[2*3+1] + uc[1*3+0] + uc[1*3+2]
			uc[1*3+1] = (h2*f[0][1*3+1] + sumBdy) / (4.0 + kappa*h2)
			return
		}
		smoothRBGS(l, nu1)
		_ = computeResidual(l)
		restrictFullWeighting(l)
		vCycle(l - 1)
		prolongateCorrectionBilinear(l)
		smoothRBGS(l, nu2)
	}

	levelErrL2 := make([]float64, L)
	evalError := func(l int) (float64, float64) {
		if exactFn == nil {
			return 0, 0
		}
		nl := nGrid[l]
		hl := hGrid[l]
		ul := u[l]
		errSq := 0.0
		errInf := 0.0
		for j := 0; j < nl; j++ {
			y := float64(j) * hl
			for i := 0; i < nl; i++ {
				x := float64(i) * hl
				diff := math.Abs(ul[j*nl+i] - exactFn(x, y))
				errSq += diff * diff
				if diff > errInf {
					errInf = diff
				}
			}
		}
		return math.Sqrt(errSq * hl * hl), errInf
	}

	// Stage l = 0: Exact solve on coarsest 3x3 grid
	copy(f[0], fPDE[0])
	vCycle(0)
	levelErrL2[0], _ = evalError(0)

	// Nested FMG progression l = 1 .. L-1
	for l := 1; l < L; l++ {
		if interp == "bicubic" {
			fmgProlongateBicubic(u[l-1], nGrid[l-1], u[l], nGrid[l])
		} else {
			fmgProlongateBilinearState(u[l-1], nGrid[l-1], u[l], nGrid[l])
		}
		// Restore exact Dirichlet boundary values on level l
		if bdyFn != nil {
			nl := nGrid[l]
			hl := hGrid[l]
			for i := 0; i < nl; i++ {
				t := float64(i) * hl
				u[l][i] = bdyFn(t, 0.0)
				u[l][(nl-1)*nl+i] = bdyFn(t, 1.0)
				u[l][i*nl] = bdyFn(0.0, t)
				u[l][i*nl+(nl-1)] = bdyFn(1.0, t)
			}
		} else {
			nl := nGrid[l]
			for i := 0; i < nl; i++ {
				u[l][i] = 0
				u[l][(nl-1)*nl+i] = 0
				u[l][i*nl] = 0
				u[l][i*nl+(nl-1)] = 0
			}
		}

		copy(f[l], fPDE[l])
		for c := 0; c < vCycles; c++ {
			vCycle(l)
		}
		levelErrL2[l], _ = evalError(l)
	}

	finest := L - 1
	finestRes := computeResidual(finest)
	errL2, errInf := evalError(finest)
	hf := hGrid[finest]
	sol := make([]float64, len(u[finest]))
	copy(sol, u[finest])

	return FMG2DResult{
		Levels:                  L,
		FinestGridSize:          nGrid[finest],
		MeshSize:                hf,
		VCyclesPerLevel:         vCycles,
		FMGInterpolation:        interp,
		FinestResidualL2:        finestRes,
		DiscretizationL2Error:   errL2,
		DiscretizationLInfError: errInf,
		ScaledH2ErrorRatio:      errL2 / (hf * hf),
		LevelDiscretizationL2:   levelErrL2,
		Solution:                sol,
	}, nil
}

func fmgProlongateBilinearState(uc []float64, nc int, uf []float64, nf int) {
	for jc := 0; jc < nc-1; jc++ {
		jf := 2 * jc
		for ic := 0; ic < nc-1; ic++ {
			ifine := 2 * ic
			c00 := uc[jc*nc+ic]
			c10 := uc[jc*nc+ic+1]
			c01 := uc[(jc+1)*nc+ic]
			c11 := uc[(jc+1)*nc+ic+1]

			uf[jf*nf+ifine] = c00
			uf[jf*nf+ifine+1] = 0.5 * (c00 + c10)
			uf[(jf+1)*nf+ifine] = 0.5 * (c00 + c01)
			uf[(jf+1)*nf+ifine+1] = 0.25 * (c00 + c10 + c01 + c11)
		}
		uf[jf*nf+(nf-1)] = uc[jc*nc+(nc-1)]
	}
	jfLast := nf - 1
	jcLast := nc - 1
	for ic := 0; ic < nc-1; ic++ {
		ifine := 2 * ic
		c0 := uc[jcLast*nc+ic]
		c1 := uc[jcLast*nc+ic+1]
		uf[jfLast*nf+ifine] = c0
		uf[jfLast*nf+ifine+1] = 0.5 * (c0 + c1)
	}
	uf[jfLast*nf+(nf-1)] = uc[jcLast*nc+(nc-1)]
}

// interp1DMidpoint interpolates midpoint ic + 1/2 along a 1D line of length nc >= 3
// using 3-point quadratic Lagrange when nc == 3 and 4-point cubic Lagrange when nc >= 4.
func interp1DMidpoint(get func(idx int) float64, nc, ic int) float64 {
	if nc == 3 {
		if ic == 0 {
			return (3.0*get(0) + 6.0*get(1) - get(2)) / 8.0
		}
		return (-get(0) + 6.0*get(1) + 3.0*get(2)) / 8.0
	}
	if ic == 0 {
		return (5.0*get(0) + 15.0*get(1) - 5.0*get(2) + get(3)) / 16.0
	}
	if ic == nc-2 {
		return (get(nc-4) - 5.0*get(nc-3) + 15.0*get(nc-2) + 5.0*get(nc-1)) / 16.0
	}
	return (-get(ic-1) + 9.0*get(ic) + 9.0*get(ic+1) - get(ic+2)) / 16.0
}

// fmgProlongateBicubic performs separable 4th-order tensor-product Lagrange prolongation.
func fmgProlongateBicubic(uc []float64, nc int, uf []float64, nf int) {
	// Pass 1: Interpolate horizontally along all coarse rows jc = 0..nc-1 -> even fine rows jf = 2*jc
	for jc := 0; jc < nc; jc++ {
		jf := 2 * jc
		cRow := jc * nc
		fRow := jf * nf
		for ic := 0; ic < nc; ic++ {
			uf[fRow+2*ic] = uc[cRow+ic]
		}
		getRow := func(idx int) float64 { return uc[cRow+idx] }
		for ic := 0; ic < nc-1; ic++ {
			uf[fRow+2*ic+1] = interp1DMidpoint(getRow, nc, ic)
		}
	}

	// Pass 2: Interpolate vertically along every fine column ifine = 0..nf-1 -> odd fine rows jf = 2*jc + 1
	for ifine := 0; ifine < nf; ifine++ {
		getCol := func(jc int) float64 { return uf[(2*jc)*nf+ifine] }
		for jc := 0; jc < nc-1; jc++ {
			uf[(2*jc+1)*nf+ifine] = interp1DMidpoint(getCol, nc, jc)
		}
	}
}
