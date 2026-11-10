package spectral

import (
	"errors"
	"math"
)

// LanczosRitzReport summarizes Cornelius Lanczos's symmetric Krylov tridiagonalization,
// extremal Ritz eigenpairs, Paige boundary residual identity, and Sturm interval counting
// inside primitives/spectral.
type LanczosRitzReport struct {
	Dimension                     int        `json:"dimension"`
	KrylovSteps                   int        `json:"krylov_steps"`
	SmallestRitzValue             float64    `json:"smallest_ritz_value"`
	LargestRitzValue              float64    `json:"largest_ritz_value"`
	SmallestRitzVector            []float64  `json:"smallest_ritz_vector"`
	LargestRitzVector             []float64  `json:"largest_ritz_vector"`
	SturmIntervalCount            int        `json:"sturm_interval_count"`
	OrthonormalityDefectFrob      float64    `json:"orthonormality_defect_frob"`
	MaxPaigeResidualDiscrepancy   float64    `json:"max_paige_residual_discrepancy"`
	KrylovOrthonormalityVerified  bool       `json:"krylov_orthonormality_verified"`
	RitzResidualIdentityVerified  bool       `json:"ritz_residual_identity_verified"`
	SturmCountConsistencyVerified bool       `json:"sturm_count_consistency_verified"`
}

// CountTridiagonalSturmEigenvalues counts the exact eigenvalues of symmetric tridiagonal
// T = tridiag(beta, alpha, beta) in [lo, hi) via Sylvester inertia / Sturm ratio sequence.
func CountTridiagonalSturmEigenvalues(alpha, beta []float64, lo, hi float64) int {
	if hi <= lo || len(alpha) == 0 {
		return 0
	}
	below := func(mu float64) int {
		const floor = 1e-30
		cnt := 0
		d := alpha[0] - mu
		if math.Abs(d) < floor {
			d = -floor
		}
		if d < 0 {
			cnt++
		}
		for j := 1; j < len(alpha); j++ {
			bp := beta[j-1]
			d = (alpha[j] - mu) - (bp*bp)/d
			if math.Abs(d) < floor {
				d = -floor
			}
			if d < 0 {
				cnt++
			}
		}
		return cnt
	}
	return below(hi) - below(lo)
}

// ComputeLanczosExtremalRitzPairs executes k-step symmetric Lanczos tridiagonalization with
// two-pass Paige/DGKS reorthogonalization inside primitives/spectral.
func ComputeLanczosExtremalRitzPairs(matrix [][]float64, krylovSteps int, intervalLo, intervalHi float64) (LanczosRitzReport, error) {
	n := len(matrix)
	if n < 2 {
		return LanczosRitzReport{}, errors.New("spectral: matrix dimension must be >= 2")
	}
	sym := make([][]float64, n)
	var frobSq float64
	for i := 0; i < n; i++ {
		if len(matrix[i]) != n {
			return LanczosRitzReport{}, errors.New("spectral: square matrix required")
		}
		sym[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			v := 0.5 * (matrix[i][j] + matrix[j][i])
			sym[i][j] = v
			frobSq += v * v
		}
	}
	if krylovSteps <= 0 || krylovSteps > n {
		krylovSteps = n
	}

	dot := func(a, b []float64) float64 {
		var s float64
		for i := range a {
			s += a[i] * b[i]
		}
		return s
	}
	norm2 := func(a []float64) float64 { return math.Sqrt(dot(a, a)) }
	reorth := func(w []float64, basis [][]float64) {
		for pass := 0; pass < 2; pass++ {
			for _, q := range basis {
				c := dot(q, w)
				for i := range w {
					w[i] -= c * q[i]
				}
			}
		}
	}

	v0 := make([]float64, n)
	for i := 0; i < n; i++ {
		v0[i] = 1.0 + 0.13*math.Sin(float64(i+1)*1.7)
	}
	nv0 := norm2(v0)
	for i := range v0 {
		v0[i] /= nv0
	}

	V := [][]float64{v0}
	var alpha, beta []float64
	var tailBeta float64

	for j := 0; j < krylovSteps; j++ {
		w := make([]float64, n)
		for i := 0; i < n; i++ {
			w[i] = dot(sym[i], V[j])
		}
		if j > 0 {
			bj1 := beta[j-1]
			for i := 0; i < n; i++ {
				w[i] -= bj1 * V[j-1][i]
			}
		}
		aj := dot(V[j], w)
		for i := 0; i < n; i++ {
			w[i] -= aj * V[j][i]
		}
		reorth(w, V)
		alpha = append(alpha, aj)
		bj := norm2(w)
		if j == krylovSteps-1 {
			tailBeta = bj
			break
		}
		if bj <= 1e-14 {
			tailBeta = 0
			break
		}
		vn := make([]float64, n)
		for i := 0; i < n; i++ {
			vn[i] = w[i] / bj
		}
		beta = append(beta, bj)
		V = append(V, vn)
	}

	k := len(alpha)
	Tk := make([][]float64, k)
	for i := 0; i < k; i++ {
		Tk[i] = make([]float64, k)
	}
	for i := 0; i < k; i++ {
		Tk[i][i] = alpha[i]
		if i+1 < k {
			Tk[i][i+1] = beta[i]
			Tk[i+1][i] = beta[i]
		}
	}

	// JacobiSymmetricEigen returns eigenvalues ascending and eigenvectors row-major (eigVecs[idx] is eigenvector idx)
	eigVals, eigVecs := JacobiSymmetricEigen(Tk, 120, 1e-15)

	lift := func(idx int) ([]float64, float64) {
		y := make([]float64, n)
		s := eigVecs[idx]
		for j := 0; j < k; j++ {
			for i := 0; i < n; i++ {
				y[i] += s[j] * V[j][i]
			}
		}
		paige := math.Abs(tailBeta * s[k-1])
		var resSq float64
		for i := 0; i < n; i++ {
			d := dot(sym[i], y) - eigVals[idx]*y[i]
			resSq += d * d
		}
		return y, math.Abs(paige - math.Sqrt(resSq))
	}

	yMin, dMin := lift(0)
	yMax, dMax := lift(k - 1)
	maxDisc := math.Max(dMin, dMax)

	var orthoSq float64
	for i := 0; i < k; i++ {
		for j := 0; j < k; j++ {
			ip := dot(V[i], V[j])
			if i == j {
				ip -= 1.0
			}
			orthoSq += ip * ip
		}
	}
	orthoDef := math.Sqrt(orthoSq)

	sturmCnt := CountTridiagonalSturmEigenvalues(alpha, beta, intervalLo, intervalHi)
	dirCnt := 0
	for _, ev := range eigVals {
		if ev >= intervalLo && ev < intervalHi {
			dirCnt++
		}
	}

	return LanczosRitzReport{
		Dimension:                     n,
		KrylovSteps:                   k,
		SmallestRitzValue:             eigVals[0],
		LargestRitzValue:              eigVals[k-1],
		SmallestRitzVector:            yMin,
		LargestRitzVector:             yMax,
		SturmIntervalCount:            sturmCnt,
		OrthonormalityDefectFrob:      orthoDef,
		MaxPaigeResidualDiscrepancy:   maxDisc,
		KrylovOrthonormalityVerified:  orthoDef <= 1e-12*float64(k),
		RitzResidualIdentityVerified:  maxDisc <= 1e-11*(1.0+math.Sqrt(frobSq)),
		SturmCountConsistencyVerified: sturmCnt == dirCnt,
	}, nil
}
