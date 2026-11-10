package gp

import (
	"errors"
	"math"
)

var (
	// ErrInvalidGPInput indicates empty training data, mismatched dimensions, or non-PD covariance matrix.
	ErrInvalidGPInput = errors.New("gp: invalid training data or non-positive-definite covariance")
)

// KernelSpec configures the covariance kernel and noise variance for a Gaussian Process.
type KernelSpec struct {
	Type           string  `json:"type"` // "rbf", "matern32", "matern52"
	LengthScale    float64 `json:"length_scale"`
	SignalVariance float64 `json:"signal_variance"`
	NoiseVariance  float64 `json:"noise_variance"`
}

// GPModel holds a fitted Gaussian Process posterior and Cholesky factor L.
type GPModel struct {
	Kernel                KernelSpec  `json:"kernel"`
	TrainX                [][]float64 `json:"train_x"`
	TrainY                []float64   `json:"train_y"`
	Alpha                 []float64   `json:"alpha"`
	CholeskyL             [][]float64 `json:"cholesky_l"`
	LogMarginalLikelihood float64     `json:"log_marginal_likelihood"`
	BestObservedY         float64     `json:"best_observed_y"`
	BestObservedX         []float64   `json:"best_observed_x"`
}

// GPPrediction holds the posterior mean, variance, standard deviation, EI, and UCB at a query point.
type GPPrediction struct {
	Point               []float64 `json:"point"`
	Mean                float64   `json:"mean"`
	Variance            float64   `json:"variance"`
	StdDev              float64   `json:"std_dev"`
	ExpectedImprovement float64   `json:"expected_improvement"`
	UCB                 float64   `json:"ucb"`
}

// BayesOptRecommendation holds the Bayesian Optimization acquisition scores and recommended next point.
type BayesOptRecommendation struct {
	BestObservedY         float64        `json:"best_observed_y"`
	LogMarginalLikelihood float64        `json:"log_marginal_likelihood"`
	BestEIPoint           []float64      `json:"best_ei_point"`
	BestEIScore           float64        `json:"best_ei_score"`
	BestUCBPoint          []float64      `json:"best_ucb_point"`
	BestUCBScore          float64        `json:"best_ucb_score"`
	Predictions           []GPPrediction `json:"predictions"`
}

// EvalKernel evaluates the covariance kernel k(x1, x2) under spec.
func EvalKernel(spec KernelSpec, x1, x2 []float64) float64 {
	ell := spec.LengthScale
	if ell <= 0 {
		ell = 1.0
	}
	sf2 := spec.SignalVariance
	if sf2 <= 0 {
		sf2 = 1.0
	}
	var distSq float64
	for i := range x1 {
		d := x1[i] - x2[i]
		distSq += d * d
	}
	r := math.Sqrt(distSq)

	switch spec.Type {
	case "matern32":
		z := math.Sqrt(3.0) * r / ell
		return sf2 * (1.0 + z) * math.Exp(-z)
	case "matern52":
		z := math.Sqrt(5.0) * r / ell
		return sf2 * (1.0 + z + (5.0*distSq)/(3.0*ell*ell)) * math.Exp(-z)
	default: // "rbf"
		return sf2 * math.Exp(-0.5*distSq/(ell*ell))
	}
}

func choleskyDecompose(A [][]float64) ([][]float64, error) {
	n := len(A)
	L := make([][]float64, n)
	for i := 0; i < n; i++ {
		L[i] = make([]float64, n)
		for j := 0; j <= i; j++ {
			var sum float64
			for k := 0; k < j; k++ {
				sum += L[i][k] * L[j][k]
			}
			if i == j {
				diag := A[i][i] - sum
				if diag <= 1e-15 {
					return nil, ErrInvalidGPInput
				}
				L[i][j] = math.Sqrt(diag)
			} else {
				L[i][j] = (A[i][j] - sum) / L[j][j]
			}
		}
	}
	return L, nil
}

func solveLower(L [][]float64, b []float64) []float64 {
	n := len(b)
	y := make([]float64, n)
	for i := 0; i < n; i++ {
		s := b[i]
		for j := 0; j < i; j++ {
			s -= L[i][j] * y[j]
		}
		y[i] = s / L[i][i]
	}
	return y
}

func solveUpperFromLower(L [][]float64, y []float64) []float64 {
	n := len(y)
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := y[i]
		for j := i + 1; j < n; j++ {
			s -= L[j][i] * x[j]
		}
		x[i] = s / L[i][i]
	}
	return x
}

func normalPDF(z float64) float64 {
	return math.Exp(-0.5*z*z) / math.Sqrt(2.0*math.Pi)
}

func normalCDF(z float64) float64 {
	return 0.5 * (1.0 + math.Erf(z/math.Sqrt2))
}

// FitGaussianProcess fits a Gaussian Process regression model to (trainX, trainY).
func FitGaussianProcess(spec KernelSpec, trainX [][]float64, trainY []float64) (*GPModel, error) {
	n := len(trainX)
	if n == 0 || len(trainY) != n {
		return nil, ErrInvalidGPInput
	}
	dim := len(trainX[0])
	if dim == 0 {
		return nil, ErrInvalidGPInput
	}
	for i := 0; i < n; i++ {
		if len(trainX[i]) != dim {
			return nil, ErrInvalidGPInput
		}
	}
	if spec.NoiseVariance <= 0 {
		spec.NoiseVariance = 1e-6
	}

	K := make([][]float64, n)
	bestY := trainY[0]
	bestIdx := 0
	for i := 0; i < n; i++ {
		if trainY[i] > bestY {
			bestY = trainY[i]
			bestIdx = i
		}
		K[i] = make([]float64, n)
		for j := 0; j <= i; j++ {
			kv := EvalKernel(spec, trainX[i], trainX[j])
			if i == j {
				kv += spec.NoiseVariance
			}
			K[i][j] = kv
			K[j][i] = kv
		}
	}

	L, err := choleskyDecompose(K)
	if err != nil {
		return nil, err
	}
	v := solveLower(L, trainY)
	alpha := solveUpperFromLower(L, v)

	var yDotAlpha, sumLogDiag float64
	for i := 0; i < n; i++ {
		yDotAlpha += trainY[i] * alpha[i]
		sumLogDiag += math.Log(L[i][i])
	}
	logML := -0.5*yDotAlpha - sumLogDiag - 0.5*float64(n)*math.Log(2.0*math.Pi)

	return &GPModel{
		Kernel:                spec,
		TrainX:                trainX,
		TrainY:                trainY,
		Alpha:                 alpha,
		CholeskyL:             L,
		LogMarginalLikelihood: logML,
		BestObservedY:         bestY,
		BestObservedX:         append([]float64(nil), trainX[bestIdx]...),
	}, nil
}

// Predict evaluates the posterior mean, variance, Expected Improvement, and UCB at query point xStar.
func (m *GPModel) Predict(xStar []float64, xi, kappa float64) (GPPrediction, error) {
	if m == nil || len(m.TrainX) == 0 || len(xStar) != len(m.TrainX[0]) {
		return GPPrediction{}, ErrInvalidGPInput
	}
	if kappa <= 0 {
		kappa = 1.96
	}
	n := len(m.TrainX)
	kStar := make([]float64, n)
	var mean float64
	for i := 0; i < n; i++ {
		kStar[i] = EvalKernel(m.Kernel, m.TrainX[i], xStar)
		mean += kStar[i] * m.Alpha[i]
	}

	v := solveLower(m.CholeskyL, kStar)
	var vNormSq float64
	for _, vi := range v {
		vNormSq += vi * vi
	}
	kxx := EvalKernel(m.Kernel, xStar, xStar)
	variance := math.Max(0, kxx-vNormSq)
	std := math.Sqrt(variance)

	var ei float64
	if std > 1e-12 {
		imp := mean - m.BestObservedY - xi
		z := imp / std
		ei = imp*normalCDF(z) + std*normalPDF(z)
		if ei < 0 {
			ei = 0
		}
	}
	ucb := mean + kappa*std

	return GPPrediction{
		Point:               append([]float64(nil), xStar...),
		Mean:                mean,
		Variance:            variance,
		StdDev:              std,
		ExpectedImprovement: ei,
		UCB:                 ucb,
	}, nil
}

// RecommendNextPointBayesOpt fits a GP to (trainX, trainY) and evaluates all candidatePoints
// to recommend the next Bayesian Optimization query point under both Expected Improvement and GP-UCB.
func RecommendNextPointBayesOpt(spec KernelSpec, trainX [][]float64, trainY []float64, candidatePoints [][]float64, xi, kappa float64) (*BayesOptRecommendation, error) {
	model, err := FitGaussianProcess(spec, trainX, trainY)
	if err != nil {
		return nil, err
	}
	if len(candidatePoints) == 0 {
		return nil, ErrInvalidGPInput
	}

	preds := make([]GPPrediction, len(candidatePoints))
	bestEIIdx := 0
	bestUCBIdx := 0

	for i, pt := range candidatePoints {
		p, err := model.Predict(pt, xi, kappa)
		if err != nil {
			return nil, err
		}
		preds[i] = p
		if p.ExpectedImprovement > preds[bestEIIdx].ExpectedImprovement {
			bestEIIdx = i
		}
		if p.UCB > preds[bestUCBIdx].UCB {
			bestUCBIdx = i
		}
	}

	return &BayesOptRecommendation{
		BestObservedY:         model.BestObservedY,
		LogMarginalLikelihood: model.LogMarginalLikelihood,
		BestEIPoint:           preds[bestEIIdx].Point,
		BestEIScore:           preds[bestEIIdx].ExpectedImprovement,
		BestUCBPoint:          preds[bestUCBIdx].Point,
		BestUCBScore:          preds[bestUCBIdx].UCB,
		Predictions:           preds,
	}, nil
}
