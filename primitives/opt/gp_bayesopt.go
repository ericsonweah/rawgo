// Package opt includes self-contained Gaussian Process (Kriging) Expected Improvement Bayesian
// Optimization incorporated from github.com/ericsonweah/rawgo/primitives/gp per RawGo's zero-dependency policy.
package opt

import "math"

// BayesOptStepResult holds the Gaussian Process posterior and Expected Improvement recommendation.
type BayesOptStepResult struct {
	RecommendedX float64 `json:"recommended_x"`
	ExpectedImp  float64 `json:"expected_imp"`
	PredMean     float64 `json:"pred_mean"`
	PredStd      float64 `json:"pred_std"`
}

func optRBF(x1, x2, ell float64) float64 {
	d := (x1 - x2) / ell
	return math.Exp(-0.5 * d * d)
}

// SuggestHyperparameterBayesOpt1D fits a 1D RBF Gaussian Process via Cholesky decomposition
// to observed (obsX, obsY) and selects the candidate in candidates maximizing Expected Improvement.
func SuggestHyperparameterBayesOpt1D(obsX, obsY, candidates []float64, lengthScale float64) *BayesOptStepResult {
	n := len(obsX)
	L := make([][]float64, n)
	bestY := obsY[0]
	for i := 0; i < n; i++ {
		if obsY[i] > bestY {
			bestY = obsY[i]
		}
		L[i] = make([]float64, n)
		for j := 0; j <= i; j++ {
			var s float64
			for k := 0; k < j; k++ {
				s += L[i][k] * L[j][k]
			}
			kv := optRBF(obsX[i], obsX[j], lengthScale)
			if i == j {
				kv += 1e-6
				L[i][j] = math.Sqrt(math.Max(1e-12, kv-s))
			} else {
				L[i][j] = (kv - s) / L[j][j]
			}
		}
	}

	v := make([]float64, n)
	for i := 0; i < n; i++ {
		s := obsY[i]
		for j := 0; j < i; j++ {
			s -= L[i][j] * v[j]
		}
		v[i] = s / L[i][i]
	}
	alpha := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := v[i]
		for j := i + 1; j < n; j++ {
			s -= L[j][i] * alpha[j]
		}
		alpha[i] = s / L[i][i]
	}

	bestRes := &BayesOptStepResult{RecommendedX: candidates[0]}
	for _, x := range candidates {
		kStar := make([]float64, n)
		var mean float64
		for i := 0; i < n; i++ {
			kStar[i] = optRBF(obsX[i], x, lengthScale)
			mean += kStar[i] * alpha[i]
		}
		w := make([]float64, n)
		var wSq float64
		for i := 0; i < n; i++ {
			s := kStar[i]
			for j := 0; j < i; j++ {
				s -= L[i][j] * w[j]
			}
			w[i] = s / L[i][i]
			wSq += w[i] * w[i]
		}
		std := math.Sqrt(math.Max(0, 1.0-wSq))
		var ei float64
		if std > 1e-12 {
			imp := mean - bestY - 0.01
			z := imp / std
			cdf := 0.5 * (1.0 + math.Erf(z/math.Sqrt2))
			pdf := math.Exp(-0.5*z*z) / math.Sqrt(2.0*math.Pi)
			ei = imp*cdf + std*pdf
		}
		if ei > bestRes.ExpectedImp {
			bestRes = &BayesOptStepResult{
				RecommendedX: x,
				ExpectedImp:  ei,
				PredMean:     mean,
				PredStd:      std,
			}
		}
	}
	return bestRes
}
