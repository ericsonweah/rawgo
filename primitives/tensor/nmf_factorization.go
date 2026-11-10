package tensor

import (
	"fmt"
	"math"
)

// TensorNMFFactorizationReport summarizes a Lee-Seung Non-Negative Matrix Factorization on a 2D non-negative tensor slice.
type TensorNMFFactorizationReport struct {
	Rows                              int         `json:"rows"`
	Cols                              int         `json:"cols"`
	Rank                              int         `json:"rank"`
	Iterations                        int         `json:"iterations"`
	W                                 [][]float64 `json:"w"`
	H                                 [][]float64 `json:"h"`
	RelativeFrobeniusError            float64     `json:"relative_frobenius_error"`
	KLDivergence                      float64     `json:"kl_divergence"`
	MaxKKTSlacknessResidual           float64     `json:"max_kkt_slackness_residual"`
	NonNegativityVerified             bool        `json:"non_negativity_verified"`
	MonotonicDescentVerified          bool        `json:"monotonic_descent_verified"`
	KKTComplementarySlacknessVerified bool        `json:"kkt_complementary_slackness_verified"`
}

// FactorizeNonNegativeMatrixLeeSeung decomposes a non-negative 2D matrix V \approx W * H inside primitives/tensor
// using Lee & Seung's multiplicative updates with monotonic descent and KKT complementary slackness verification.
func FactorizeNonNegativeMatrixLeeSeung(V [][]float64, rank int, maxIterations int) (TensorNMFFactorizationReport, error) {
	m := len(V)
	if m < 2 || len(V[0]) < 2 {
		return TensorNMFFactorizationReport{}, fmt.Errorf("tensor: matrix V must be at least 2x2")
	}
	n := len(V[0])
	vNormSq := 0.0
	for i := 0; i < m; i++ {
		if len(V[i]) != n {
			return TensorNMFFactorizationReport{}, fmt.Errorf("tensor: ragged matrix row %d", i)
		}
		for j := 0; j < n; j++ {
			if V[i][j] < 0 {
				return TensorNMFFactorizationReport{}, fmt.Errorf("tensor: negative entry V[%d][%d]", i, j)
			}
			vNormSq += V[i][j] * V[i][j]
		}
	}
	if rank <= 0 || rank > m || rank > n {
		return TensorNMFFactorizationReport{}, fmt.Errorf("tensor: invalid rank %d", rank)
	}
	if maxIterations <= 0 {
		maxIterations = 400
	}

	seed := uint64(0x20261110b30)
	nextRand := func() float64 {
		seed += 0x9e3779b97f4a7c15
		z := seed
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		z = z ^ (z >> 31)
		return float64(z>>11) / float64(uint64(1)<<53)
	}

	W := make([][]float64, m)
	for i := 0; i < m; i++ {
		W[i] = make([]float64, rank)
		for a := 0; a < rank; a++ {
			W[i][a] = 0.2 + 0.8*nextRand()
		}
	}
	H := make([][]float64, rank)
	for a := 0; a < rank; a++ {
		H[a] = make([]float64, n)
		for j := 0; j < n; j++ {
			H[a][j] = 0.2 + 0.8*nextRand()
		}
	}

	const eps = 1e-12
	WH := make([][]float64, m)
	for i := 0; i < m; i++ {
		WH[i] = make([]float64, n)
	}
	recomputeWH := func() {
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				sum := 0.0
				for a := 0; a < rank; a++ {
					sum += W[i][a] * H[a][j]
				}
				WH[i][j] = sum
			}
		}
	}
	evalLoss := func() (frob, kl float64) {
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				vij := V[i][j]
				wh := math.Max(WH[i][j], eps)
				d := vij - WH[i][j]
				frob += 0.5 * d * d
				if vij > 0 {
					kl += vij*math.Log(vij/wh) - vij + wh
				} else {
					kl += wh
				}
			}
		}
		return frob, kl
	}

	recomputeWH()
	prevLoss, _ := evalLoss()
	monotonic := true
	itersUsed := 0

	for iter := 1; iter <= maxIterations; iter++ {
		itersUsed = iter
		for a := 0; a < rank; a++ {
			for j := 0; j < n; j++ {
				num, den := 0.0, 0.0
				for i := 0; i < m; i++ {
					num += W[i][a] * V[i][j]
					den += W[i][a] * WH[i][j]
				}
				H[a][j] *= num / (den + eps)
			}
		}
		recomputeWH()
		for i := 0; i < m; i++ {
			for a := 0; a < rank; a++ {
				num, den := 0.0, 0.0
				for j := 0; j < n; j++ {
					num += V[i][j] * H[a][j]
					den += WH[i][j] * H[a][j]
				}
				W[i][a] *= num / (den + eps)
			}
		}
		recomputeWH()
		curLoss, _ := evalLoss()
		if curLoss > prevLoss+1e-9 {
			monotonic = false
		}
		prevLoss = curLoss
	}

	frobLoss, klLoss := evalLoss()
	maxKKT := 0.0
	nonNeg := true
	for i := 0; i < m; i++ {
		for a := 0; a < rank; a++ {
			if W[i][a] < 0 {
				nonNeg = false
			}
			gradW := 0.0
			for j := 0; j < n; j++ {
				gradW += (WH[i][j] - V[i][j]) * H[a][j]
			}
			if s := math.Abs(W[i][a] * gradW); s > maxKKT {
				maxKKT = s
			}
		}
	}
	for a := 0; a < rank; a++ {
		for j := 0; j < n; j++ {
			if H[a][j] < 0 {
				nonNeg = false
			}
			gradH := 0.0
			for i := 0; i < m; i++ {
				gradH += W[i][a] * (WH[i][j] - V[i][j])
			}
			if s := math.Abs(H[a][j] * gradH); s > maxKKT {
				maxKKT = s
			}
		}
	}

	relErr := 0.0
	if vNormSq > 0 {
		relErr = math.Sqrt((2.0 * frobLoss) / vNormSq)
	}

	return TensorNMFFactorizationReport{
		Rows:                              m,
		Cols:                              n,
		Rank:                              rank,
		Iterations:                        itersUsed,
		W:                                 W,
		H:                                 H,
		RelativeFrobeniusError:            relErr,
		KLDivergence:                      klLoss,
		MaxKKTSlacknessResidual:           maxKKT,
		NonNegativityVerified:             nonNeg,
		MonotonicDescentVerified:          monotonic,
		KKTComplementarySlacknessVerified: maxKKT < 0.05*math.Max(1.0, math.Sqrt(vNormSq)),
	}, nil
}
