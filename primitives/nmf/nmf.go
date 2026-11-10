package nmf

import (
	"fmt"
	"math"
)

// FactorizeRequest configures a Non-Negative Matrix Factorization V \approx W * H.
type FactorizeRequest struct {
	V             [][]float64 `json:"v"`              // M x N non-negative matrix
	Rank          int         `json:"rank"`           // Target rank K
	Objective     string      `json:"objective"`      // "frobenius" (default) or "kl"
	MaxIterations int         `json:"max_iterations"` // Default 300
	Tolerance     float64     `json:"tolerance"`      // Default 1e-8
	Seed          uint64      `json:"seed"`
}

// FactorizeResult reports the non-negative basis matrix W, coefficient matrix H, reconstructed VHat = W*H,
// objective trajectory, and Lee-Seung / KKT invariant verifications.
type FactorizeResult struct {
	Rows                              int         `json:"rows"`
	Cols                              int         `json:"cols"`
	Rank                              int         `json:"rank"`
	Objective                         string      `json:"objective"`
	Iterations                        int         `json:"iterations"`
	W                                 [][]float64 `json:"w"`
	H                                 [][]float64 `json:"h"`
	Reconstructed                     [][]float64 `json:"reconstructed"`
	InitialObjective                  float64     `json:"initial_objective"`
	FinalObjective                    float64     `json:"final_objective"`
	RelativeFrobeniusError            float64     `json:"relative_frobenius_error"`
	KLDivergence                      float64     `json:"kl_divergence"`
	MaxKKTSlacknessResidual           float64     `json:"max_kkt_slackness_residual"`
	NonNegativityVerified             bool        `json:"non_negativity_verified"`
	MonotonicDescentVerified          bool        `json:"monotonic_descent_verified"`
	KKTComplementarySlacknessVerified bool        `json:"kkt_complementary_slackness_verified"`
}

func splitMix64Next(state *uint64) float64 {
	*state += 0x9e3779b97f4a7c15
	z := *state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z = z ^ (z >> 31)
	return float64(z>>11) / float64(uint64(1)<<53)
}

// FactorizeNMF executes Lee-Seung multiplicative updates for Non-Negative Matrix Factorization.
func FactorizeNMF(req FactorizeRequest) (FactorizeResult, error) {
	m := len(req.V)
	if m < 2 {
		return FactorizeResult{}, fmt.Errorf("nmf: matrix V must have at least 2 rows")
	}
	n := len(req.V[0])
	if n < 2 {
		return FactorizeResult{}, fmt.Errorf("nmf: matrix V must have at least 2 columns")
	}
	vNormSq := 0.0
	for i := 0; i < m; i++ {
		if len(req.V[i]) != n {
			return FactorizeResult{}, fmt.Errorf("nmf: ragged matrix row %d", i)
		}
		for j := 0; j < n; j++ {
			if req.V[i][j] < 0 || math.IsNaN(req.V[i][j]) {
				return FactorizeResult{}, fmt.Errorf("nmf: negative or NaN entry V[%d][%d]=%v", i, j, req.V[i][j])
			}
			vNormSq += req.V[i][j] * req.V[i][j]
		}
	}
	k := req.Rank
	if k <= 0 || k > m || k > n {
		return FactorizeResult{}, fmt.Errorf("nmf: rank %d must be in [1, min(%d,%d)]", k, m, n)
	}
	objMode := req.Objective
	if objMode == "" {
		objMode = "frobenius"
	}
	if objMode != "frobenius" && objMode != "kl" {
		return FactorizeResult{}, fmt.Errorf("nmf: unsupported objective %q (want frobenius or kl)", objMode)
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 300
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-8
	}
	seed := req.Seed
	if seed == 0 {
		seed = 0x20261110b30
	}

	W := make([][]float64, m)
	for i := 0; i < m; i++ {
		W[i] = make([]float64, k)
		for a := 0; a < k; a++ {
			W[i][a] = 0.2 + 0.8*splitMix64Next(&seed)
		}
	}
	H := make([][]float64, k)
	for a := 0; a < k; a++ {
		H[a] = make([]float64, n)
		for j := 0; j < n; j++ {
			H[a][j] = 0.2 + 0.8*splitMix64Next(&seed)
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
				for a := 0; a < k; a++ {
					sum += W[i][a] * H[a][j]
				}
				WH[i][j] = sum
			}
		}
	}

	evalObjective := func() (frobLoss, klLoss float64) {
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				vij := req.V[i][j]
				wh := math.Max(WH[i][j], eps)
				diff := vij - WH[i][j]
				frobLoss += 0.5 * diff * diff
				if vij > 0 {
					klLoss += vij*math.Log(vij/wh) - vij + wh
				} else {
					klLoss += wh
				}
			}
		}
		return frobLoss, klLoss
	}

	recomputeWH()
	initFrob, initKL := evalObjective()
	prevObj := initFrob
	if objMode == "kl" {
		prevObj = initKL
	}
	initObj := prevObj
	monotonic := true
	itersUsed := 0

	for iter := 1; iter <= maxIter; iter++ {
		itersUsed = iter
		if objMode == "frobenius" {
			// 1. Update H: H_{a,j} *= (W^T V)_{a,j} / ((W^T W H)_{a,j} + eps)
			for a := 0; a < k; a++ {
				for j := 0; j < n; j++ {
					num := 0.0
					den := 0.0
					for i := 0; i < m; i++ {
						num += W[i][a] * req.V[i][j]
						den += W[i][a] * WH[i][j]
					}
					H[a][j] *= num / (den + eps)
				}
			}
			recomputeWH()

			// 2. Update W: W_{i,a} *= (V H^T)_{i,a} / ((W H H^T)_{i,a} + eps)
			for i := 0; i < m; i++ {
				for a := 0; a < k; a++ {
					num := 0.0
					den := 0.0
					for j := 0; j < n; j++ {
						num += req.V[i][j] * H[a][j]
						den += WH[i][j] * H[a][j]
					}
					W[i][a] *= num / (den + eps)
				}
			}
			recomputeWH()
		} else {
			// KL Divergence Lee-Seung multiplicative updates
			// 1. Update H
			wColSum := make([]float64, k)
			for a := 0; a < k; a++ {
				for i := 0; i < m; i++ {
					wColSum[a] += W[i][a]
				}
			}
			for a := 0; a < k; a++ {
				for j := 0; j < n; j++ {
					num := 0.0
					for i := 0; i < m; i++ {
						num += W[i][a] * req.V[i][j] / math.Max(WH[i][j], eps)
					}
					H[a][j] *= num / (wColSum[a] + eps)
				}
			}
			recomputeWH()

			// 2. Update W
			hRowSum := make([]float64, k)
			for a := 0; a < k; a++ {
				for j := 0; j < n; j++ {
					hRowSum[a] += H[a][j]
				}
			}
			for i := 0; i < m; i++ {
				for a := 0; a < k; a++ {
					num := 0.0
					for j := 0; j < n; j++ {
						num += H[a][j] * req.V[i][j] / math.Max(WH[i][j], eps)
					}
					W[i][a] *= num / (hRowSum[a] + eps)
				}
			}
			recomputeWH()
		}

		frobLoss, klLoss := evalObjective()
		curObj := frobLoss
		if objMode == "kl" {
			curObj = klLoss
		}
		if curObj > prevObj+1e-9 {
			monotonic = false
		}
		if math.Abs(prevObj-curObj) <= tol*math.Max(1.0, initObj) && iter >= 20 {
			prevObj = curObj
			break
		}
		prevObj = curObj
	}

	frobLoss, klLoss := evalObjective()
	finalObj := frobLoss
	if objMode == "kl" {
		finalObj = klLoss
	}

	// Verify KKT complementary slackness: |W_{ia} * (\nabla_W L)_{ia}| and |H_{aj} * (\nabla_H L)_{aj}|
	maxKKT := 0.0
	nonNeg := true
	for i := 0; i < m; i++ {
		for a := 0; a < k; a++ {
			if W[i][a] < 0 || math.IsNaN(W[i][a]) {
				nonNeg = false
			}
			gradW := 0.0
			for j := 0; j < n; j++ {
				if objMode == "frobenius" {
					gradW += (WH[i][j] - req.V[i][j]) * H[a][j]
				} else {
					gradW += (1.0 - req.V[i][j]/math.Max(WH[i][j], eps)) * H[a][j]
				}
			}
			slack := math.Abs(W[i][a] * gradW)
			if slack > maxKKT {
				maxKKT = slack
			}
		}
	}
	for a := 0; a < k; a++ {
		for j := 0; j < n; j++ {
			if H[a][j] < 0 || math.IsNaN(H[a][j]) {
				nonNeg = false
			}
			gradH := 0.0
			for i := 0; i < m; i++ {
				if objMode == "frobenius" {
					gradH += W[i][a] * (WH[i][j] - req.V[i][j])
				} else {
					gradH += W[i][a] * (1.0 - req.V[i][j]/math.Max(WH[i][j], eps))
				}
			}
			slack := math.Abs(H[a][j] * gradH)
			if slack > maxKKT {
				maxKKT = slack
			}
		}
	}

	relFrob := 0.0
	if vNormSq > 0 {
		relFrob = math.Sqrt((2.0 * frobLoss) / vNormSq)
	}

	return FactorizeResult{
		Rows:                              m,
		Cols:                              n,
		Rank:                              k,
		Objective:                         objMode,
		Iterations:                        itersUsed,
		W:                                 W,
		H:                                 H,
		Reconstructed:                     WH,
		InitialObjective:                  initObj,
		FinalObjective:                    finalObj,
		RelativeFrobeniusError:            relFrob,
		KLDivergence:                      klLoss,
		MaxKKTSlacknessResidual:           maxKKT,
		NonNegativityVerified:             nonNeg,
		MonotonicDescentVerified:          monotonic && finalObj <= initObj+1e-9,
		KKTComplementarySlacknessVerified: maxKKT < 0.05*math.Max(1.0, math.Sqrt(vNormSq)),
	}, nil
}
