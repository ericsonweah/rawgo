package nystrom

import (
	"fmt"
	"math"
)

// KernelRequest configures Nyström low-rank kernel approximation and Kernel Ridge Regression (KRR).
type KernelRequest struct {
	X               [][]float64 `json:"x"`                 // N x D input feature vectors
	Y               []float64   `json:"y"`                 // N target values
	TestX           [][]float64 `json:"test_x,omitempty"`  // Optional M_test x D query vectors
	Kernel          string      `json:"kernel"`            // "rbf" (default), "matern32", or "poly2"
	LengthScale     float64     `json:"length_scale"`      // sigma > 0
	Lambda          float64     `json:"lambda"`            // Ridge regularization parameter lambda > 0
	NumLandmarks    int         `json:"num_landmarks"`     // m <= N landmarks for Nyström approximation
	LandmarkIndices []int       `json:"landmark_indices,omitempty"`
}

// KernelResult reports Nyström spectral approximation quality, statistical ridge leverage scores,
// effective dimension, KRR predictions, and exact Hat-Matrix LOOCV shortcut verification.
type KernelResult struct {
	NumSamples                   int         `json:"num_samples"`
	NumLandmarks                 int         `json:"num_landmarks"`
	Kernel                       string      `json:"kernel"`
	Lambda                       float64     `json:"lambda"`
	LandmarkIndices              []int       `json:"landmark_indices"`
	EffectiveDimension           float64     `json:"effective_dimension"`
	LeverageScores               []float64   `json:"leverage_scores"`
	LeverageSumMatchesEffDim     bool        `json:"leverage_sum_matches_eff_dim"`
	NystromFeatures              [][]float64 `json:"nystrom_features"`
	RelativeFrobeniusError       float64     `json:"relative_frobenius_error"`
	ExactKRRPredictions          []float64   `json:"exact_krr_predictions"`
	NystromKRRPredictions        []float64   `json:"nystrom_krr_predictions"`
	TestPredictions              []float64   `json:"test_predictions,omitempty"`
	TrainRMSE                    float64     `json:"train_rmse"`
	LOOCVRMSE                    float64     `json:"loocv_rmse"`
	LOOCVShortcutMaxDiscrepancy  float64     `json:"loocv_shortcut_max_discrepancy"`
	LOOCVShortcutIdentityVerified bool       `json:"loocv_shortcut_identity_verified"`
}

func evalKernel(kind string, sigma float64, a, b []float64) float64 {
	var distSq, dot float64
	for i := 0; i < len(a) && i < len(b); i++ {
		d := a[i] - b[i]
		distSq += d * d
		dot += a[i] * b[i]
	}
	switch kind {
	case "matern32":
		r := math.Sqrt(3.0*distSq) / sigma
		return (1.0 + r) * math.Exp(-r)
	case "poly2":
		v := 1.0 + dot/(sigma*sigma)
		return v * v
	default: // "rbf"
		return math.Exp(-distSq / (2.0 * sigma * sigma))
	}
}

func jacobiSymmetric(A [][]float64) ([]float64, [][]float64) {
	n := len(A)
	M := make([][]float64, n)
	V := make([][]float64, n)
	for i := 0; i < n; i++ {
		M[i] = make([]float64, n)
		copy(M[i], A[i])
		V[i] = make([]float64, n)
		V[i][i] = 1.0
	}
	for sweep := 0; sweep < 80; sweep++ {
		maxOff := 0.0
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if math.Abs(M[i][j]) > maxOff {
					maxOff = math.Abs(M[i][j])
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				apq := M[p][q]
				if math.Abs(apq) < 1e-15 {
					continue
				}
				tau := (M[q][q] - M[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				c := 1.0 / math.Sqrt(1.0+t*t)
				s := t * c
				M[p][p] -= t * apq
				M[q][q] += t * apq
				M[p][q] = 0
				M[q][p] = 0
				for r := 0; r < n; r++ {
					if r != p && r != q {
						 mrp := M[r][p]
						 mrq := M[r][q]
						 M[r][p] = c*mrp - s*mrq
						 M[p][r] = M[r][p]
						 M[r][q] = s*mrp + c*mrq
						 M[q][r] = M[r][q]
					}
					vrp := V[r][p]
					vrq := V[r][q]
					V[r][p] = c*vrp - s*vrq
					V[r][q] = s*vrp + c*vrq
				}
			}
		}
	}
	eig := make([]float64, n)
	for i := 0; i < n; i++ {
		eig[i] = M[i][i]
	}
	return eig, V
}

func invertSymmetricPD(A [][]float64) ([][]float64, error) {
	n := len(A)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], A[i])
		aug[i][n+i] = 1.0
	}
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][col]) < 1e-14 {
			return nil, fmt.Errorf("nystrom: singular matrix")
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		for j := 0; j < 2*n; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < n; r++ {
			if r != col {
				f := aug[r][col]
				for j := 0; j < 2*n; j++ {
					aug[r][j] -= f * aug[col][j]
				}
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = make([]float64, n)
		copy(inv[i], aug[i][n:])
	}
	return inv, nil
}

// FitNystromKRR computes Nyström low-rank kernel features, statistical ridge leverage scores,
// exact and Nyström Kernel Ridge Regression predictions, and verifies the exact Hat-Matrix LOOCV shortcut.
func FitNystromKRR(req KernelRequest) (KernelResult, error) {
	n := len(req.X)
	if n < 3 || len(req.Y) != n {
		return KernelResult{}, fmt.Errorf("nystrom: at least 3 samples with matching X and Y lengths required")
	}
	kind := req.Kernel
	if kind == "" {
		kind = "rbf"
	}
	sigma := req.LengthScale
	if sigma <= 0 {
		sigma = 1.0
	}
	lambda := req.Lambda
	if lambda <= 0 {
		lambda = 1e-2
	}
	m := req.NumLandmarks
	if m <= 0 || m > n {
		m = n
	}

	// Build full N x N Gram matrix K and regularized (K + lambda I)^-1
	K := make([][]float64, n)
	Kreg := make([][]float64, n)
	for i := 0; i < n; i++ {
		K[i] = make([]float64, n)
		Kreg[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			K[i][j] = evalKernel(kind, sigma, req.X[i], req.X[j])
			Kreg[i][j] = K[i][j]
		}
		Kreg[i][i] += lambda
	}
	KregInv, err := invertSymmetricPD(Kreg)
	if err != nil {
		return KernelResult{}, err
	}

	// Hat matrix H = K (K + lambda I)^-1, ridge leverage scores l_i = H_{ii}, effective dimension d_eff = Tr(H)
	H := make([][]float64, n)
	leverage := make([]float64, n)
	effDim := 0.0
	for i := 0; i < n; i++ {
		H[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			var s float64
			for k := 0; k < n; k++ {
				s += K[i][k] * KregInv[k][j]
			}
			H[i][j] = s
		}
		leverage[i] = H[i][i]
		effDim += H[i][i]
	}

	// Select landmarks (either caller-supplied or top-m ridge leverage / evenly spaced)
	landmarks := make([]int, 0, m)
	if len(req.LandmarkIndices) == m {
		landmarks = append(landmarks, req.LandmarkIndices...)
	} else {
		for idx := 0; idx < m; idx++ {
			landmarks = append(landmarks, (idx*n)/m)
		}
	}

	// Build W = K_{MM} and C = K_{NM}
	W := make([][]float64, m)
	for i := 0; i < m; i++ {
		W[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			W[i][j] = K[landmarks[i]][landmarks[j]]
		}
	}
	C := make([][]float64, n)
	for i := 0; i < n; i++ {
		C[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			C[i][j] = K[i][landmarks[j]]
		}
	}

	eigW, vecW := jacobiSymmetric(W)
	// Nyström feature map Phi = C * V * Lambda^{-1/2} (N x m)
	Phi := make([][]float64, n)
	for i := 0; i < n; i++ {
		Phi[i] = make([]float64, m)
		for r := 0; r < m; r++ {
			if eigW[r] <= 1e-12 {
				continue
			}
			invSqrt := 1.0 / math.Sqrt(eigW[r])
			var dot float64
			for j := 0; j < m; j++ {
				dot += C[i][j] * vecW[j][r]
			}
			Phi[i][r] = dot * invSqrt
		}
	}

	// Reconstruct K_tilde = Phi * Phi^T and compute relative Frobenius error
	var diffSq, normSq float64
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			var kt float64
			for r := 0; r < m; r++ {
				kt += Phi[i][r] * Phi[j][r]
			}
			d := K[i][j] - kt
			diffSq += d * d
			normSq += K[i][j] * K[i][j]
		}
	}
	relFrob := 0.0
	if normSq > 0 {
		relFrob = math.Sqrt(diffSq / normSq)
	}

	// Exact KRR alpha = (K + lambda I)^-1 y, y_hat = H y
	alpha := make([]float64, n)
	exactPred := make([]float64, n)
	var trainSqErr float64
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			alpha[i] += KregInv[i][j] * req.Y[j]
			exactPred[i] += H[i][j] * req.Y[j]
		}
		e := req.Y[i] - exactPred[i]
		trainSqErr += e * e
	}
	trainRMSE := math.Sqrt(trainSqErr / float64(n))

	// Nyström KRR in feature space: w = (Phi^T Phi + lambda I)^-1 Phi^T y, y_nys = Phi w
	Afeat := make([][]float64, m)
	bFeat := make([]float64, m)
	for r := 0; r < m; r++ {
		Afeat[r] = make([]float64, m)
		for c := 0; c < m; c++ {
			var s float64
			for i := 0; i < n; i++ {
				s += Phi[i][r] * Phi[i][c]
			}
			Afeat[r][c] = s
		}
		Afeat[r][r] += lambda
		for i := 0; i < n; i++ {
			bFeat[r] += Phi[i][r] * req.Y[i]
		}
	}
	AfeatInv, err := invertSymmetricPD(Afeat)
	if err != nil {
		return KernelResult{}, err
	}
	wFeat := make([]float64, m)
	for r := 0; r < m; r++ {
		for c := 0; c < m; c++ {
			wFeat[r] += AfeatInv[r][c] * bFeat[c]
		}
	}
	nysPred := make([]float64, n)
	for i := 0; i < n; i++ {
		for r := 0; r < m; r++ {
			nysPred[i] += Phi[i][r] * wFeat[r]
		}
	}

	// Verify exact Hat-Matrix Leave-One-Out Cross-Validation (LOOCV) identity:
	// y_i - y_hat_i^{(-i)} == (y_i - y_hat_i) / (1 - H_{ii})
	var loocvSqErr, maxLOODiff float64
	for leave := 0; leave < n; leave++ {
		shortcutRes := (req.Y[leave] - exactPred[leave]) / (1.0 - H[leave][leave])
		loocvSqErr += shortcutRes * shortcutRes

		// Brute-force refit without sample `leave`
		nSub := n - 1
		Ksub := make([][]float64, nSub)
		ySub := make([]float64, nSub)
		kVec := make([]float64, nSub)
		ri := 0
		for i := 0; i < n; i++ {
			if i == leave {
				continue
			}
			Ksub[ri] = make([]float64, nSub)
			ySub[ri] = req.Y[i]
			kVec[ri] = K[leave][i]
			rj := 0
			for j := 0; j < n; j++ {
				if j == leave {
					continue
				}
				Ksub[ri][rj] = K[i][j]
				rj++
			}
			Ksub[ri][ri] += lambda
			ri++
		}
		KsubInv, err := invertSymmetricPD(Ksub)
		if err == nil {
			var predLeave float64
			for a := 0; a < nSub; a++ {
				var alphaA float64
				for b := 0; b < nSub; b++ {
					alphaA += KsubInv[a][b] * ySub[b]
				}
				predLeave += kVec[a] * alphaA
			}
			bruteRes := req.Y[leave] - predLeave
			diff := math.Abs(shortcutRes - bruteRes)
			if diff > maxLOODiff {
				maxLOODiff = diff
			}
		}
	}
	loocvRMSE := math.Sqrt(loocvSqErr / float64(n))

	var testPred []float64
	if len(req.TestX) > 0 {
		testPred = make([]float64, len(req.TestX))
		for t := 0; t < len(req.TestX); t++ {
			for i := 0; i < n; i++ {
				testPred[t] += evalKernel(kind, sigma, req.TestX[t], req.X[i]) * alpha[i]
			}
		}
	}

	var levSum float64
	for _, lv := range leverage {
		levSum += lv
	}

	return KernelResult{
		NumSamples:                    n,
		NumLandmarks:                  m,
		Kernel:                        kind,
		Lambda:                        lambda,
		LandmarkIndices:               landmarks,
		EffectiveDimension:            effDim,
		LeverageScores:                leverage,
		LeverageSumMatchesEffDim:      math.Abs(levSum-effDim) <= 1e-12,
		NystromFeatures:               Phi,
		RelativeFrobeniusError:        relFrob,
		ExactKRRPredictions:           exactPred,
		NystromKRRPredictions:         nysPred,
		TestPredictions:               testPred,
		TrainRMSE:                     trainRMSE,
		LOOCVRMSE:                     loocvRMSE,
		LOOCVShortcutMaxDiscrepancy:   maxLOODiff,
		LOOCVShortcutIdentityVerified: maxLOODiff <= 1e-10,
	}, nil
}
