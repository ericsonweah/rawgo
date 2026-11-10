package tucker

import (
	"errors"
	"math"
	"sort"
)

var (
	// ErrInvalidTensor indicates empty or ragged 3D tensor dimensions or invalid multilinear ranks.
	ErrInvalidTensor = errors.New("tucker: invalid tensor dimensions or ranks")
)

// HOSVDResult holds a Tucker Higher-Order SVD decomposition of a 3rd-order tensor.
type HOSVDResult struct {
	Shape            [3]int        `json:"shape"`
	Ranks            [3]int        `json:"ranks"`
	Core             [][][]float64 `json:"core"`
	FactorU1         [][]float64   `json:"factor_u1"`
	FactorU2         [][]float64   `json:"factor_u2"`
	FactorU3         [][]float64   `json:"factor_u3"`
	Reconstructed    [][][]float64 `json:"reconstructed"`
	RelativeError    float64       `json:"relative_error"`
	CompressionRatio float64       `json:"compression_ratio"`
}

// CPALSResult holds a CANDECOMP/PARAFAC Alternating Least Squares decomposition.
type CPALSResult struct {
	Rank          int           `json:"rank"`
	Weights       []float64     `json:"weights"`
	FactorA       [][]float64   `json:"factor_a"`
	FactorB       [][]float64   `json:"factor_b"`
	FactorC       [][]float64   `json:"factor_c"`
	Reconstructed [][][]float64 `json:"reconstructed"`
	RelativeError float64       `json:"relative_error"`
	Iterations    int           `json:"iterations"`
}

// MatrixCompletionResult holds the output of Soft-Impute nuclear-norm matrix completion.
type MatrixCompletionResult struct {
	CompletedMatrix [][]float64 `json:"completed_matrix"`
	SingularValues  []float64   `json:"singular_values"`
	ObservedRMSE    float64     `json:"observed_rmse"`
	Iterations      int         `json:"iterations"`
}

func validateTensor3D(T [][][]float64) (int, int, int, error) {
	d1 := len(T)
	if d1 == 0 {
		return 0, 0, 0, ErrInvalidTensor
	}
	d2 := len(T[0])
	if d2 == 0 {
		return 0, 0, 0, ErrInvalidTensor
	}
	d3 := len(T[0][0])
	if d3 == 0 {
		return 0, 0, 0, ErrInvalidTensor
	}
	for i := 0; i < d1; i++ {
		if len(T[i]) != d2 {
			return 0, 0, 0, ErrInvalidTensor
		}
		for j := 0; j < d2; j++ {
			if len(T[i][j]) != d3 {
				return 0, 0, 0, ErrInvalidTensor
			}
		}
	}
	return d1, d2, d3, nil
}

func frobeniusNorm3D(T [][][]float64) float64 {
	var s float64
	for i := range T {
		for j := range T[i] {
			for k := range T[i][j] {
				v := T[i][j][k]
				s += v * v
			}
		}
	}
	return math.Sqrt(s)
}

func frobeniusDiff3D(A, B [][][]float64) float64 {
	var s float64
	for i := range A {
		for j := range A[i] {
			for k := range A[i][j] {
				d := A[i][j][k] - B[i][j][k]
				s += d * d
			}
		}
	}
	return math.Sqrt(s)
}

// UnfoldMode matricizes a 3D tensor along mode 1 (I x JK), mode 2 (J x IK), or mode 3 (K x IJ).
func UnfoldMode(T [][][]float64, mode int) ([][]float64, error) {
	d1, d2, d3, err := validateTensor3D(T)
	if err != nil {
		return nil, err
	}
	switch mode {
	case 1:
		out := make([][]float64, d1)
		for i := 0; i < d1; i++ {
			row := make([]float64, d2*d3)
			for j := 0; j < d2; j++ {
				for k := 0; k < d3; k++ {
					row[j*d3+k] = T[i][j][k]
				}
			}
			out[i] = row
		}
		return out, nil
	case 2:
		out := make([][]float64, d2)
		for j := 0; j < d2; j++ {
			row := make([]float64, d1*d3)
			for i := 0; i < d1; i++ {
				for k := 0; k < d3; k++ {
					row[i*d3+k] = T[i][j][k]
				}
			}
			out[j] = row
		}
		return out, nil
	case 3:
		out := make([][]float64, d3)
		for k := 0; k < d3; k++ {
			row := make([]float64, d1*d2)
			for i := 0; i < d1; i++ {
				for j := 0; j < d2; j++ {
					row[i*d2+j] = T[i][j][k]
				}
			}
			out[k] = row
		}
		return out, nil
	default:
		return nil, ErrInvalidTensor
	}
}

// jacobiSymmetricEigen computes eigenvalues (descending) and column eigenvectors of symmetric n x n matrix S.
func jacobiSymmetricEigen(S [][]float64) ([]float64, [][]float64) {
	n := len(S)
	A := make([][]float64, n)
	V := make([][]float64, n)
	for i := 0; i < n; i++ {
		A[i] = append([]float64(nil), S[i]...)
		V[i] = make([]float64, n)
		V[i][i] = 1.0
	}

	for sweep := 0; sweep < 80; sweep++ {
		var off float64
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				off += A[i][j] * A[i][j]
			}
		}
		if off < 1e-24 {
			break
		}
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				apq := A[p][q]
				if math.Abs(apq) < 1e-15 {
					continue
				}
				tau := (A[q][q] - A[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Hypot(1.0, tau))
				} else {
					t = -1.0 / (-tau + math.Hypot(1.0, tau))
				}
				c := 1.0 / math.Hypot(1.0, t)
				s := t * c
				app := A[p][p]
				aqq := A[q][q]
				A[p][p] = app - t*apq
				A[q][q] = aqq + t*apq
				A[p][q] = 0
				A[q][p] = 0
				for r := 0; r < n; r++ {
					if r != p && r != q {
						arp := A[r][p]
						arq := A[r][q]
						A[r][p] = c*arp - s*arq
						A[p][r] = A[r][p]
						A[r][q] = s*arp + c*arq
						A[q][r] = A[r][q]
					}
					vrp := V[r][p]
					vrq := V[r][q]
					V[r][p] = c*vrp - s*vrq
					V[r][q] = s*vrp + c*vrq
				}
			}
		}
	}

	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(i, j int) bool {
		return A[idx[i]][idx[i]] > A[idx[j]][idx[j]]
	})

	vals := make([]float64, n)
	vecs := make([][]float64, n)
	for i := 0; i < n; i++ {
		vecs[i] = make([]float64, n)
	}
	for col, oldCol := range idx {
		vals[col] = math.Max(0, A[oldCol][oldCol])
		for row := 0; row < n; row++ {
			vecs[row][col] = V[row][oldCol]
		}
	}
	return vals, vecs
}

func topLeftSingularVectors(M [][]float64, rank int) [][]float64 {
	rows := len(M)
	cols := len(M[0])
	gram := make([][]float64, rows)
	for i := 0; i < rows; i++ {
		gram[i] = make([]float64, rows)
		for j := 0; j <= i; j++ {
			var s float64
			for k := 0; k < cols; k++ {
				s += M[i][k] * M[j][k]
			}
			gram[i][j] = s
			gram[j][i] = s
		}
	}
	_, vecs := jacobiSymmetricEigen(gram)
	U := make([][]float64, rows)
	for i := 0; i < rows; i++ {
		U[i] = append([]float64(nil), vecs[i][:rank]...)
	}
	return U
}

func transposeMatrix(A [][]float64) [][]float64 {
	r := len(A)
	c := len(A[0])
	out := make([][]float64, c)
	for j := 0; j < c; j++ {
		out[j] = make([]float64, r)
		for i := 0; i < r; i++ {
			out[j][i] = A[i][j]
		}
	}
	return out
}

// ModeProduct computes the mode-n product T x_n U where U has shape (newDim x dim_n).
func ModeProduct(T [][][]float64, mode int, U [][]float64) ([][][]float64, error) {
	d1, d2, d3, err := validateTensor3D(T)
	if err != nil || len(U) == 0 {
		return nil, ErrInvalidTensor
	}
	r := len(U)
	cols := len(U[0])

	switch mode {
	case 1:
		if cols != d1 {
			return nil, ErrInvalidTensor
		}
		out := make([][][]float64, r)
		for p := 0; p < r; p++ {
			out[p] = make([][]float64, d2)
			for j := 0; j < d2; j++ {
				out[p][j] = make([]float64, d3)
				for k := 0; k < d3; k++ {
					var s float64
					for i := 0; i < d1; i++ {
						s += T[i][j][k] * U[p][i]
					}
					out[p][j][k] = s
				}
			}
		}
		return out, nil
	case 2:
		if cols != d2 {
			return nil, ErrInvalidTensor
		}
		out := make([][][]float64, d1)
		for i := 0; i < d1; i++ {
			out[i] = make([][]float64, r)
			for p := 0; p < r; p++ {
				out[i][p] = make([]float64, d3)
				for k := 0; k < d3; k++ {
					var s float64
					for j := 0; j < d2; j++ {
						s += T[i][j][k] * U[p][j]
					}
					out[i][p][k] = s
				}
			}
		}
		return out, nil
	case 3:
		if cols != d3 {
			return nil, ErrInvalidTensor
		}
		out := make([][][]float64, d1)
		for i := 0; i < d1; i++ {
			out[i] = make([][]float64, d2)
			for j := 0; j < d2; j++ {
				out[i][j] = make([]float64, r)
				for p := 0; p < r; p++ {
					var s float64
					for k := 0; k < d3; k++ {
						s += T[i][j][k] * U[p][k]
					}
					out[i][j][p] = s
				}
			}
		}
		return out, nil
	default:
		return nil, ErrInvalidTensor
	}
}

// DecomposeTuckerHOSVD computes the truncated Higher-Order SVD (Tucker decomposition) of 3D tensor T
// with multilinear target ranks (r1, r2, r3).
func DecomposeTuckerHOSVD(T [][][]float64, r1, r2, r3 int) (*HOSVDResult, error) {
	d1, d2, d3, err := validateTensor3D(T)
	if err != nil {
		return nil, err
	}
	if r1 <= 0 || r1 > d1 || r2 <= 0 || r2 > d2 || r3 <= 0 || r3 > d3 {
		return nil, ErrInvalidTensor
	}

	m1, _ := UnfoldMode(T, 1)
	m2, _ := UnfoldMode(T, 2)
	m3, _ := UnfoldMode(T, 3)

	u1 := topLeftSingularVectors(m1, r1)
	u2 := topLeftSingularVectors(m2, r2)
	u3 := topLeftSingularVectors(m3, r3)

	g1, _ := ModeProduct(T, 1, transposeMatrix(u1))
	g2, _ := ModeProduct(g1, 2, transposeMatrix(u2))
	core, _ := ModeProduct(g2, 3, transposeMatrix(u3))

	rec1, _ := ModeProduct(core, 1, u1)
	rec2, _ := ModeProduct(rec1, 2, u2)
	rec, _ := ModeProduct(rec2, 3, u3)

	origNorm := frobeniusNorm3D(T)
	relErr := 0.0
	if origNorm > 1e-15 {
		relErr = frobeniusDiff3D(T, rec) / origNorm
	}

	origParams := float64(d1 * d2 * d3)
	compParams := float64(r1*r2*r3 + d1*r1 + d2*r2 + d3*r3)

	return &HOSVDResult{
		Shape:            [3]int{d1, d2, d3},
		Ranks:            [3]int{r1, r2, r3},
		Core:             core,
		FactorU1:         u1,
		FactorU2:         u2,
		FactorU3:         u3,
		Reconstructed:    rec,
		RelativeError:    relErr,
		CompressionRatio: origParams / compParams,
	}, nil
}

// DecomposeCPALS computes a rank-R CANDECOMP/PARAFAC decomposition via Alternating Least Squares.
func DecomposeCPALS(T [][][]float64, rank, maxIter int) (*CPALSResult, error) {
	d1, d2, d3, err := validateTensor3D(T)
	if err != nil || rank <= 0 {
		return nil, ErrInvalidTensor
	}
	if maxIter <= 0 {
		maxIter = 50
	}

	initFactor := func(rows, r int, seed float64) [][]float64 {
		F := make([][]float64, rows)
		for i := 0; i < rows; i++ {
			F[i] = make([]float64, r)
			for c := 0; c < r; c++ {
				F[i][c] = math.Sin(seed+float64(i*7+c*13+1))*0.5 + 0.6
			}
		}
		return F
	}
	A := initFactor(d1, rank, 1.1)
	B := initFactor(d2, rank, 2.3)
	C := initFactor(d3, rank, 3.7)
	weights := make([]float64, rank)

	solveSPD := func(G [][]float64, rhs []float64) []float64 {
		n := len(rhs)
		aug := make([][]float64, n)
		for i := 0; i < n; i++ {
			aug[i] = make([]float64, n+1)
			copy(aug[i], G[i])
			aug[i][i] += 1e-9 // Tikhonov regularization
			aug[i][n] = rhs[i]
		}
		for col := 0; col < n; col++ {
			piv := col
			for row := col + 1; row < n; row++ {
				if math.Abs(aug[row][col]) > math.Abs(aug[piv][col]) {
					piv = row
				}
			}
			aug[col], aug[piv] = aug[piv], aug[col]
			if math.Abs(aug[col][col]) < 1e-15 {
				continue
			}
			for row := col + 1; row < n; row++ {
				f := aug[row][col] / aug[col][col]
				for k := col; k <= n; k++ {
					aug[row][k] -= f * aug[col][k]
				}
			}
		}
		x := make([]float64, n)
		for i := n - 1; i >= 0; i-- {
			s := aug[i][n]
			for j := i + 1; j < n; j++ {
				s -= aug[i][j] * x[j]
			}
			if math.Abs(aug[i][i]) > 1e-15 {
				x[i] = s / aug[i][i]
			}
		}
		return x
	}

	gramFactor := func(F [][]float64) [][]float64 {
		G := make([][]float64, rank)
		for r1 := 0; r1 < rank; r1++ {
			G[r1] = make([]float64, rank)
			for r2 := 0; r2 < rank; r2++ {
				var s float64
				for i := 0; i < len(F); i++ {
					s += F[i][r1] * F[i][r2]
				}
				G[r1][r2] = s
			}
		}
		return G
	}

	hadamardGram := func(G1, G2 [][]float64) [][]float64 {
		G := make([][]float64, rank)
		for i := 0; i < rank; i++ {
			G[i] = make([]float64, rank)
			for j := 0; j < rank; j++ {
				G[i][j] = G1[i][j] * G2[i][j]
			}
		}
		return G
	}

	normalizeCols := func(F [][]float64) {
		for r := 0; r < rank; r++ {
			var s float64
			for i := 0; i < len(F); i++ {
				s += F[i][r] * F[i][r]
			}
			nm := math.Sqrt(s)
			weights[r] = nm
			if nm > 1e-12 {
				for i := 0; i < len(F); i++ {
					F[i][r] /= nm
				}
			}
		}
	}

	for iter := 0; iter < maxIter; iter++ {
		// Update A
		gBC := hadamardGram(gramFactor(B), gramFactor(C))
		for i := 0; i < d1; i++ {
			rhs := make([]float64, rank)
			for r := 0; r < rank; r++ {
				var s float64
				for j := 0; j < d2; j++ {
					for k := 0; k < d3; k++ {
						s += T[i][j][k] * B[j][r] * C[k][r]
					}
				}
				rhs[r] = s
			}
			A[i] = solveSPD(gBC, rhs)
		}
		normalizeCols(A)

		// Update B
		gAC := hadamardGram(gramFactor(A), gramFactor(C))
		for j := 0; j < d2; j++ {
			rhs := make([]float64, rank)
			for r := 0; r < rank; r++ {
				var s float64
				for i := 0; i < d1; i++ {
					for k := 0; k < d3; k++ {
						s += T[i][j][k] * A[i][r] * C[k][r]
					}
				}
				rhs[r] = s
			}
			B[j] = solveSPD(gAC, rhs)
		}
		normalizeCols(B)

		// Update C
		gAB := hadamardGram(gramFactor(A), gramFactor(B))
		for k := 0; k < d3; k++ {
			rhs := make([]float64, rank)
			for r := 0; r < rank; r++ {
				var s float64
				for i := 0; i < d1; i++ {
					for j := 0; j < d2; j++ {
						s += T[i][j][k] * A[i][r] * B[j][r]
					}
				}
				rhs[r] = s
			}
			C[k] = solveSPD(gAB, rhs)
		}
		normalizeCols(C)
	}

	rec := make([][][]float64, d1)
	for i := 0; i < d1; i++ {
		rec[i] = make([][]float64, d2)
		for j := 0; j < d2; j++ {
			rec[i][j] = make([]float64, d3)
			for k := 0; k < d3; k++ {
				var s float64
				for r := 0; r < rank; r++ {
					s += weights[r] * A[i][r] * B[j][r] * C[k][r]
				}
				rec[i][j][k] = s
			}
		}
	}

	origNorm := frobeniusNorm3D(T)
	relErr := 0.0
	if origNorm > 1e-15 {
		relErr = frobeniusDiff3D(T, rec) / origNorm
	}

	return &CPALSResult{
		Rank:          rank,
		Weights:       weights,
		FactorA:       A,
		FactorB:       B,
		FactorC:       C,
		Reconstructed: rec,
		RelativeError: relErr,
		Iterations:    maxIter,
	}, nil
}

// CompleteMatrixSoftImpute completes missing entries of matrix M (where observed[i][j] == false)
// using nuclear-norm Soft-Impute Singular Value Thresholding (SVT) with threshold tau.
func CompleteMatrixSoftImpute(M [][]float64, observed [][]bool, tau float64, maxIter int) (*MatrixCompletionResult, error) {
	rows := len(M)
	if rows == 0 || len(observed) != rows {
		return nil, ErrInvalidTensor
	}
	cols := len(M[0])
	if cols == 0 {
		return nil, ErrInvalidTensor
	}
	Z := make([][]float64, rows)
	for i := 0; i < rows; i++ {
		if len(M[i]) != cols || len(observed[i]) != cols {
			return nil, ErrInvalidTensor
		}
		Z[i] = make([]float64, cols)
		for j := 0; j < cols; j++ {
			if observed[i][j] {
				Z[i][j] = M[i][j]
			}
		}
	}
	if maxIter <= 0 {
		maxIter = 40
	}

	var singVals []float64
	for iter := 0; iter < maxIter; iter++ {
		// Enforce observed entries: W = P_Omega(M) + P_{Omega^perp}(Z)
		for i := 0; i < rows; i++ {
			for j := 0; j < cols; j++ {
				if observed[i][j] {
					Z[i][j] = M[i][j]
				}
			}
		}
		// Compute SVD of Z via Gram matrix Z * Z^T
		gram := make([][]float64, rows)
		for i := 0; i < rows; i++ {
			gram[i] = make([]float64, rows)
			for j := 0; j <= i; j++ {
				var s float64
				for k := 0; k < cols; k++ {
					s += Z[i][k] * Z[j][k]
				}
				gram[i][j] = s
				gram[j][i] = s
			}
		}
		eigVals, U := jacobiSymmetricEigen(gram)
		singVals = make([]float64, len(eigVals))
		nextZ := make([][]float64, rows)
		for i := 0; i < rows; i++ {
			nextZ[i] = make([]float64, cols)
		}

		for r, ev := range eigVals {
			sigma := math.Sqrt(math.Max(0, ev))
			effTau := tau
			if r > 0 && len(eigVals) > 0 {
				sigma0 := math.Sqrt(math.Max(0, eigVals[0]))
				if candTau := 0.25 * sigma0; candTau > effTau {
					effTau = candTau
				}
			}
			shrunk := math.Max(0, sigma-effTau)
			singVals[r] = shrunk
			if sigma <= 1e-12 || shrunk <= 0 {
				continue
			}
			// v_r = Z^T * u_r / sigma, contribution = shrunk * u_r * v_r^T = (shrunk / sigma) * u_r * (u_r^T * Z)
			scale := shrunk / sigma
			utZ := make([]float64, cols)
			for j := 0; j < cols; j++ {
				var s float64
				for i := 0; i < rows; i++ {
					s += U[i][r] * Z[i][j]
				}
				utZ[j] = s
			}
			for i := 0; i < rows; i++ {
				for j := 0; j < cols; j++ {
					nextZ[i][j] += scale * U[i][r] * utZ[j]
				}
			}
		}
		Z = nextZ
	}

	var sqErr float64
	obsCount := 0
	for i := 0; i < rows; i++ {
		for j := 0; j < cols; j++ {
			if observed[i][j] {
				d := Z[i][j] - M[i][j]
				sqErr += d * d
				obsCount++
			}
		}
	}
	rmse := 0.0
	if obsCount > 0 {
		rmse = math.Sqrt(sqErr / float64(obsCount))
	}

	return &MatrixCompletionResult{
		CompletedMatrix: Z,
		SingularValues:  singVals,
		ObservedRMSE:    rmse,
		Iterations:      maxIter,
	}, nil
}
