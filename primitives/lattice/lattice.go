package lattice

import (
	"errors"
	"math"
)

var (
	// ErrInvalidBasis indicates an empty, ragged, or linearly dependent lattice basis.
	ErrInvalidBasis = errors.New("lattice: invalid or linearly dependent basis")
	// ErrInvalidDelta indicates Lovasz parameter delta outside (0.25, 1.0).
	ErrInvalidDelta = errors.New("lattice: Lovasz delta must be in (0.25, 1.0)")
	// ErrDimensionMismatch indicates mismatched vector or matrix dimensions.
	ErrDimensionMismatch = errors.New("lattice: dimension mismatch")
	// ErrInvalidSISInstance indicates invalid matrix or modulus for SIS kernel construction.
	ErrInvalidSISInstance = errors.New("lattice: invalid SIS instance parameters")
)

// GramSchmidtResult holds the Gram-Schmidt orthogonalization of a row-major basis B.
type GramSchmidtResult struct {
	Basis               [][]float64 `json:"basis"`
	OrthogonalBasis     [][]float64 `json:"orthogonal_basis"`
	Mu                  [][]float64 `json:"mu"`
	SquaredNorms        []float64   `json:"squared_norms"`
	Determinant         float64     `json:"determinant"`
	OrthogonalityDefect float64     `json:"orthogonality_defect"`
}

// LLLResult holds an LLL-reduced integer lattice basis, its unimodular transform U, and diagnostics.
type LLLResult struct {
	ReducedBasis          [][]int64   `json:"reduced_basis"`
	UnimodularTransform   [][]int64   `json:"unimodular_transform"`
	ShortestVector        []int64     `json:"shortest_vector"`
	ShortestNorm          float64     `json:"shortest_norm"`
	Determinant           float64     `json:"determinant"`
	InitialDefect         float64     `json:"initial_defect"`
	ReducedDefect         float64     `json:"reduced_defect"`
	RootHermiteFactor     float64     `json:"root_hermite_factor"`
	Swaps                 int         `json:"swaps"`
	SizeReductions        int         `json:"size_reductions"`
	SizeReduced           bool        `json:"size_reduced"`
	LovaszSatisfied       bool        `json:"lovasz_satisfied"`
	Mu                    [][]float64 `json:"mu"`
	GramSchmidtNormsSq    []float64   `json:"gram_schmidt_norms_sq"`
}

// CVPResult holds the result of Babai's Nearest-Plane algorithm for the Closest Vector Problem.
type CVPResult struct {
	Target          []float64 `json:"target"`
	LatticeVector   []int64   `json:"lattice_vector"`
	Coefficients    []int64   `json:"coefficients"`
	ResidualError   []float64 `json:"residual_error"`
	Distance        float64   `json:"distance"`
	ApproximationOK bool      `json:"approximation_ok"`
}

// SISResult holds a short integer solution z != 0 to A * z = 0 (mod q).
type SISResult struct {
	Modulus         int64   `json:"modulus"`
	ShortVector     []int64 `json:"short_vector"`
	EuclideanNorm   float64 `json:"euclidean_norm"`
	InfinityNorm    int64   `json:"infinity_norm"`
	SyndromeZeroMod bool    `json:"syndrome_zero_mod"`
}

func dotFloat(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func normFloat(a []float64) float64 {
	return math.Sqrt(dotFloat(a, a))
}

func normInt(a []int64) float64 {
	var s float64
	for _, v := range a {
		f := float64(v)
		s += f * f
	}
	return math.Sqrt(s)
}

// GramSchmidt computes the Gram-Schmidt orthogonalization of row-major basis B (n vectors in R^m).
func GramSchmidt(basis [][]float64) (*GramSchmidtResult, error) {
	n := len(basis)
	if n == 0 {
		return nil, ErrInvalidBasis
	}
	m := len(basis[0])
	if m < n || m == 0 {
		return nil, ErrInvalidBasis
	}

	bCopy := make([][]float64, n)
	bStar := make([][]float64, n)
	mu := make([][]float64, n)
	sqNorms := make([]float64, n)

	for i := 0; i < n; i++ {
		if len(basis[i]) != m {
			return nil, ErrInvalidBasis
		}
		bCopy[i] = make([]float64, m)
		copy(bCopy[i], basis[i])
		bStar[i] = make([]float64, m)
		copy(bStar[i], basis[i])
		mu[i] = make([]float64, n)
		mu[i][i] = 1.0

		for j := 0; j < i; j++ {
			if sqNorms[j] <= 1e-18 {
				return nil, ErrInvalidBasis
			}
			mu[i][j] = dotFloat(bCopy[i], bStar[j]) / sqNorms[j]
			for c := 0; c < m; c++ {
				bStar[i][c] -= mu[i][j] * bStar[j][c]
			}
		}
		sqNorms[i] = dotFloat(bStar[i], bStar[i])
		if sqNorms[i] <= 1e-14 {
			return nil, ErrInvalidBasis
		}
	}

	det := 1.0
	prodNorms := 1.0
	for i := 0; i < n; i++ {
		det *= math.Sqrt(sqNorms[i])
		prodNorms *= normFloat(bCopy[i])
	}
	defect := 1.0
	if det > 1e-15 {
		defect = prodNorms / det
	}

	return &GramSchmidtResult{
		Basis:               bCopy,
		OrthogonalBasis:     bStar,
		Mu:                  mu,
		SquaredNorms:        sqNorms,
		Determinant:         det,
		OrthogonalityDefect: defect,
	}, nil
}

func intBasisToFloat(basis [][]int64) [][]float64 {
	out := make([][]float64, len(basis))
	for i := range basis {
		out[i] = make([]float64, len(basis[i]))
		for j := range basis[i] {
			out[i][j] = float64(basis[i][j])
		}
	}
	return out
}

// LLLReduce performs Lenstra-Lenstra-Lovasz lattice basis reduction on an n x m integer basis
// with Lovasz parameter delta in (0.25, 1.0) (defaults to 0.75 if delta == 0).
func LLLReduce(basis [][]int64, delta float64) (*LLLResult, error) {
	if delta == 0 {
		delta = 0.75
	}
	if delta <= 0.25 || delta >= 1.0 || math.IsNaN(delta) {
		return nil, ErrInvalidDelta
	}
	n := len(basis)
	if n == 0 {
		return nil, ErrInvalidBasis
	}
	m := len(basis[0])
	if m < n || m == 0 {
		return nil, ErrInvalidBasis
	}

	initGS, err := GramSchmidt(intBasisToFloat(basis))
	if err != nil {
		return nil, err
	}

	B := make([][]int64, n)
	U := make([][]int64, n)
	for i := 0; i < n; i++ {
		if len(basis[i]) != m {
			return nil, ErrInvalidBasis
		}
		B[i] = make([]int64, m)
		copy(B[i], basis[i])
		U[i] = make([]int64, n)
		U[i][i] = 1
	}

	gs, err := GramSchmidt(intBasisToFloat(B))
	if err != nil {
		return nil, err
	}

	swaps := 0
	sizeReductions := 0
	k := 1
	maxIter := n * n * 5000
	if maxIter < 10000 {
		maxIter = 10000
	}

	for iter := 0; k < n && iter < maxIter; iter++ {
		for j := k - 1; j >= 0; j-- {
			if math.Abs(gs.Mu[k][j]) > 0.5+1e-12 {
				q := int64(math.Round(gs.Mu[k][j]))
				if q != 0 {
					for c := 0; c < m; c++ {
						B[k][c] -= q * B[j][c]
					}
					for c := 0; c < n; c++ {
						U[k][c] -= q * U[j][c]
					}
					sizeReductions++
					gs, err = GramSchmidt(intBasisToFloat(B))
					if err != nil {
						return nil, err
					}
				}
			}
		}

		lhs := gs.SquaredNorms[k]
		rhs := (delta - gs.Mu[k][k-1]*gs.Mu[k][k-1]) * gs.SquaredNorms[k-1]
		if lhs+1e-12 >= rhs {
			k++
		} else {
			B[k], B[k-1] = B[k-1], B[k]
			U[k], U[k-1] = U[k-1], U[k]
			swaps++
			gs, err = GramSchmidt(intBasisToFloat(B))
			if err != nil {
				return nil, err
			}
			if k > 1 {
				k--
			} else {
				k = 1
			}
		}
	}

	sizeReduced := true
	lovaszOK := true
	for i := 0; i < n; i++ {
		for j := 0; j < i; j++ {
			if math.Abs(gs.Mu[i][j]) > 0.5+1e-6 {
				sizeReduced = false
			}
		}
		if i > 0 {
			lhs := gs.SquaredNorms[i]
			rhs := (delta - gs.Mu[i][i-1]*gs.Mu[i][i-1]) * gs.SquaredNorms[i-1]
			if lhs+1e-7 < rhs {
				lovaszOK = false
			}
		}
	}

	shortestIdx := 0
	shortestNorm := normInt(B[0])
	for i := 1; i < n; i++ {
		nm := normInt(B[i])
		if nm < shortestNorm {
			shortestNorm = nm
			shortestIdx = i
		}
	}
	shortestVec := make([]int64, m)
	copy(shortestVec, B[shortestIdx])

	rootHermite := 1.0
	if gs.Determinant > 1e-15 && n > 0 {
		detRoot := math.Pow(gs.Determinant, 1.0/float64(n))
		rootHermite = math.Pow( normInt(B[0])/detRoot, 1.0/float64(n) )
	}

	return &LLLResult{
		ReducedBasis:        B,
		UnimodularTransform: U,
		ShortestVector:      shortestVec,
		ShortestNorm:        shortestNorm,
		Determinant:         gs.Determinant,
		InitialDefect:       initGS.OrthogonalityDefect,
		ReducedDefect:       gs.OrthogonalityDefect,
		RootHermiteFactor:   rootHermite,
		Swaps:               swaps,
		SizeReductions:      sizeReductions,
		SizeReduced:         sizeReduced,
		LovaszSatisfied:     lovaszOK,
		Mu:                  gs.Mu,
		GramSchmidtNormsSq:  gs.SquaredNorms,
	}, nil
}

// BabaiNearestPlane solves the approximate Closest Vector Problem (CVP) for target vector t
// using Babai's Nearest-Plane algorithm on an LLL-reduced basis of basis.
func BabaiNearestPlane(basis [][]int64, target []float64, delta float64) (*CVPResult, error) {
	lllRes, err := LLLReduce(basis, delta)
	if err != nil {
		return nil, err
	}
	B := lllRes.ReducedBasis
	n := len(B)
	m := len(B[0])
	if len(target) != m {
		return nil, ErrDimensionMismatch
	}

	gs, err := GramSchmidt(intBasisToFloat(B))
	if err != nil {
		return nil, err
	}

	b := make([]float64, m)
	copy(b, target)
	coeffs := make([]int64, n)

	for i := n - 1; i >= 0; i-- {
		ci := dotFloat(b, gs.OrthogonalBasis[i]) / gs.SquaredNorms[i]
		z := int64(math.Round(ci))
		coeffs[i] = z
		for c := 0; c < m; c++ {
			b[c] -= float64(z) * float64(B[i][c])
		}
	}

	latticeVec := make([]int64, m)
	for i := 0; i < n; i++ {
		for c := 0; c < m; c++ {
			latticeVec[c] += coeffs[i] * B[i][c]
		}
	}

	residual := make([]float64, m)
	for c := 0; c < m; c++ {
		residual[c] = target[c] - float64(latticeVec[c])
	}
	dist := normFloat(residual)

	// Babai nearest-plane residual satisfies ||t - v||^2 <= (1/4) sum_i ||b*_i||^2
	var maxResidualSq float64
	for i := 0; i < n; i++ {
		maxResidualSq += 0.25 * gs.SquaredNorms[i]
	}

	return &CVPResult{
		Target:          append([]float64(nil), target...),
		LatticeVector:   latticeVec,
		Coefficients:    coeffs,
		ResidualError:   residual,
		Distance:        dist,
		ApproximationOK: dist*dist <= maxResidualSq+1e-7,
	}, nil
}

// FindSISShortVector finds a short non-zero integer vector z in Z^m \ {0} such that
// A * z = 0 (mod q), where A is an r x m integer matrix with m > r and modulus q >= 2.
// It constructs an embedded lattice basis in Z^(m+r) with penalty weight W*q on the syndrome
// coordinates, reduces it via LLL, and extracts the shortest vector whose last r coordinates vanish.
func FindSISShortVector(A [][]int64, q int64, delta float64) (*SISResult, error) {
	r := len(A)
	if r == 0 || q < 2 {
		return nil, ErrInvalidSISInstance
	}
	m := len(A[0])
	if m <= r {
		return nil, ErrInvalidSISInstance
	}
	for i := 0; i < r; i++ {
		if len(A[i]) != m {
			return nil, ErrInvalidSISInstance
		}
	}

	// Penalty weight W so any non-zero mod-q residual has huge norm compared to z
	weight := q * int64(m+r) * 16
	if weight < 1024 {
		weight = 1024
	}

	rows := m + r
	cols := m + r
	emb := make([][]int64, rows)
	for j := 0; j < m; j++ {
		row := make([]int64, cols)
		row[j] = 1
		for i := 0; i < r; i++ {
			val := A[i][j] % q
			if val < 0 {
				val += q
			}
			row[m+i] = weight * val
		}
		emb[j] = row
	}
	for i := 0; i < r; i++ {
		row := make([]int64, cols)
		row[m+i] = weight * q
		emb[m+i] = row
	}

	// Because the first m coordinates of rows m..m+r-1 are 0, add tiny full-rank perturbation
	// on column indices isn't needed since rows is m+r and cols is m+r: wait!
	// Let's check linear independence of emb (size (m+r) x (m+r)):
	// First m rows have I_m in first m columns; last r rows have weight*q*I_r in last r columns!
	// So emb is block upper-triangular with non-zero diagonal entries (1 repeated m times, weight*q repeated r times).
	// Therefore det(emb) = (weight*q)^r != 0, and emb is strictly full-rank!
	lllRes, err := LLLReduce(emb, delta)
	if err != nil {
		return nil, err
	}

	var bestZ []int64
	bestNorm := math.Inf(1)
	for _, vec := range lllRes.ReducedBasis {
		syndromeZero := true
		for i := 0; i < r; i++ {
			if vec[m+i] != 0 {
				syndromeZero = false
				break
			}
		}
		if !syndromeZero {
			continue
		}
		z := vec[:m]
		allZero := true
		for _, v := range z {
			if v != 0 {
				allZero = false
				break
			}
		}
		if allZero {
			continue
		}
		nm := normInt(z)
		if nm < bestNorm {
			bestNorm = nm
			bestZ = append([]int64(nil), z...)
		}
	}

	if len(bestZ) == 0 {
		return nil, ErrInvalidSISInstance
	}

	// Verify A * bestZ == 0 (mod q)
	syndromeOK := true
	for i := 0; i < r; i++ {
		var sum int64
		for j := 0; j < m; j++ {
			sum = (sum + (A[i][j]%q)*(bestZ[j]%q)) % q
		}
		if sum%q != 0 {
			syndromeOK = false
			break
		}
	}

	var infNorm int64
	for _, v := range bestZ {
		av := v
		if av < 0 {
			av = -av
		}
		if av > infNorm {
			infNorm = av
		}
	}

	return &SISResult{
		Modulus:         q,
		ShortVector:     bestZ,
		EuclideanNorm:   bestNorm,
		InfinityNorm:    infNorm,
		SyndromeZeroMod: syndromeOK,
	}, nil
}
