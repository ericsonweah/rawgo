package evt

import (
	"errors"
	"math"
	"sort"
)

var (
	// ErrInsufficientData indicates too few observations or exceedances for EVT estimation.
	ErrInsufficientData = errors.New("evt: insufficient observations or threshold exceedances")
	// ErrInvalidProbability indicates a confidence level p outside (0, 1) or below the threshold quantile.
	ErrInvalidProbability = errors.New("evt: invalid tail probability level")
)

// GPDModel holds a fitted Peaks-Over-Threshold Generalized Pareto Distribution and tail risk metrics.
type GPDModel struct {
	Threshold       float64 `json:"threshold"`
	SampleSize      int     `json:"sample_size"`
	ExceedanceCount int     `json:"exceedance_count"`
	ExceedanceRate  float64 `json:"exceedance_rate"`
	ShapeXi         float64 `json:"shape_xi"`
	ScaleSigma      float64 `json:"scale_sigma"`
	MeanExceedance  float64 `json:"mean_exceedance"`
	ConfidenceLevel float64 `json:"confidence_level"`
	VaR             float64 `json:"var"`
	ExpectedShortfall float64 `json:"expected_shortfall"`
}

// HillResult holds the Hill tail-index estimator for upper order statistics.
type HillResult struct {
	OrderStatsK int     `json:"order_stats_k"`
	ThresholdXk float64 `json:"threshold_xk"`
	TailGamma   float64 `json:"tail_gamma"`
	ParetoAlpha float64 `json:"pareto_alpha"`
}

// GEVModel holds a fitted Generalized Extreme Value distribution for block maxima.
type GEVModel struct {
	BlockCount  int     `json:"block_count"`
	LocationMu  float64 `json:"location_mu"`
	ScaleSigma  float64 `json:"scale_sigma"`
	ShapeXi     float64 `json:"shape_xi"`
	ReturnPeriod float64 `json:"return_period"`
	ReturnLevel float64 `json:"return_level"`
}

// FitPeaksOverThresholdGPD fits a Generalized Pareto Distribution (GPD) to exceedances above threshold u
// using Hosking-Wallis Probability-Weighted Moments (PWM) and computes Value-at-Risk (VaR_p) and
// Expected Shortfall (ES_p / CVaR_p) at confidenceLevel p in (0, 1).
func FitPeaksOverThresholdGPD(samples []float64, threshold float64, confidenceLevel float64) (*GPDModel, error) {
	if len(samples) < 10 {
		return nil, ErrInsufficientData
	}
	if confidenceLevel <= 0 || confidenceLevel >= 1.0 || math.IsNaN(confidenceLevel) {
		return nil, ErrInvalidProbability
	}

	var exceed []float64
	for _, x := range samples {
		if x > threshold {
			exceed = append(exceed, x-threshold)
		}
	}
	k := len(exceed)
	if k < 4 {
		return nil, ErrInsufficientData
	}
	sort.Float64s(exceed)

	// Hosking & Wallis (1987) Probability-Weighted Moments:
	// alpha_0 = mean(Y)
	// alpha_1 = (1/k) * sum_{j=1..k} ((k - j) / (k - 1)) * Y_(j)
	var sum0, sum1 float64
	for j, y := range exceed {
		sum0 += y
		w := float64(k-1-j) / float64(k-1)
		sum1 += w * y
	}
	alpha0 := sum0 / float64(k)
	alpha1 := sum1 / float64(k)

	denom := alpha0 - 2.0*alpha1
	var xi, sigma float64
	if math.Abs(denom) < 1e-12 || alpha0 <= 0 {
		xi = 0.0
		sigma = alpha0
	} else {
		// Note: In Hosking-Wallis notation k_HW = -xi = alpha_0/(alpha_0 - 2*alpha_1) - 2,
		// so standard modern EVT shape parameter xi = 2 - alpha_0/(alpha_0 - 2*alpha_1).
		xi = 2.0 - alpha0/denom
		sigma = (2.0 * alpha0 * alpha1) / denom
	}
	if sigma <= 1e-12 {
		sigma = alpha0
		xi = 0.0
	}
	// Clamp xi < 0.95 so first moment and Expected Shortfall remain finite and well-conditioned
	if xi > 0.95 {
		xi = 0.95
	}
	if xi < -0.95 {
		xi = -0.95
	}

	n := float64(len(samples))
	nu := float64(k)
	zetaU := nu / n
	tailProb := 1.0 - confidenceLevel
	if tailProb >= zetaU {
		return nil, ErrInvalidProbability
	}

	var varP, esP float64
	ratio := (n / nu) * tailProb // = (1 - p) / zeta_u < 1
	if math.Abs(xi) < 1e-7 {
		varP = threshold - sigma*math.Log(ratio)
		esP = varP + sigma
	} else {
		varP = threshold + (sigma/xi)*(math.Pow(ratio, -xi)-1.0)
		esP = (varP + sigma - xi*threshold) / (1.0 - xi)
	}

	return &GPDModel{
		Threshold:         threshold,
		SampleSize:        len(samples),
		ExceedanceCount:   k,
		ExceedanceRate:    zetaU,
		ShapeXi:           xi,
		ScaleSigma:        sigma,
		MeanExceedance:    alpha0,
		ConfidenceLevel:   confidenceLevel,
		VaR:               varP,
		ExpectedShortfall: esP,
	}, nil
}

// EstimateHillTailIndex computes Hill's tail-index estimator on the top k order statistics of positive samples.
func EstimateHillTailIndex(samples []float64, k int) (*HillResult, error) {
	if len(samples) <= k || k < 2 {
		return nil, ErrInsufficientData
	}
	sorted := make([]float64, 0, len(samples))
	for _, x := range samples {
		if x > 0 {
			sorted = append(sorted, x)
		}
	}
	if len(sorted) <= k {
		return nil, ErrInsufficientData
	}
	sort.Float64s(sorted)
	n := len(sorted)
	xk := sorted[n-k-1]
	if xk <= 0 {
		return nil, ErrInsufficientData
	}

	var logSum float64
	for i := 0; i < k; i++ {
		logSum += math.Log(sorted[n-1-i] / xk)
	}
	gamma := logSum / float64(k)
	alpha := 0.0
	if gamma > 1e-12 {
		alpha = 1.0 / gamma
	}
	return &HillResult{
		OrderStatsK: k,
		ThresholdXk: xk,
		TailGamma:   gamma,
		ParetoAlpha: alpha,
	}, nil
}

// FitGEVBlockMaxima fits a Generalized Extreme Value (GEV) distribution to blockMaxima using L-moments
// and evaluates the return level for returnPeriod (> 1).
func FitGEVBlockMaxima(blockMaxima []float64, returnPeriod float64) (*GEVModel, error) {
	n := len(blockMaxima)
	if n < 5 {
		return nil, ErrInsufficientData
	}
	if returnPeriod <= 1.0 {
		return nil, ErrInvalidProbability
	}

	sorted := append([]float64(nil), blockMaxima...)
	sort.Float64s(sorted)

	// Compute probability-weighted moments b0, b1, b2
	var b0, b1, b2 float64
	nf := float64(n)
	for j, x := range sorted {
		jf := float64(j)
		b0 += x
		b1 += (jf / (nf - 1.0)) * x
		b2 += (jf * (jf - 1.0) / ((nf - 1.0) * (nf - 2.0))) * x
	}
	b0 /= nf
	b1 /= nf
	b2 /= nf

	l1 := b0
	l2 := 2.0*b1 - b0
	l3 := 6.0*b2 - 6.0*b1 + b0
	if l2 <= 1e-12 {
		return nil, ErrInsufficientData
	}
	t3 := l3 / l2

	// Hosking, Wallis & Wood (1985) polynomial approximation for GEV shape k_HW = -xi
	c := 2.0/(3.0+t3) - math.Log(2.0)/math.Log(3.0)
	kHW := 7.8590*c + 2.9554*c*c
	xi := -kHW
	if xi > 0.8 {
		xi = 0.8
	}
	if xi < -0.8 {
		xi = -0.8
	}

	var sigma, mu float64
	eulerGamma := 0.5772156649015329
	if math.Abs(kHW) < 1e-6 {
		sigma = l2 / math.Log(2.0)
		mu = l1 - eulerGamma*sigma
	} else {
		g := math.Gamma(1.0 + kHW)
		sigma = (l2 * kHW) / (g * (1.0 - math.Pow(2.0, -kHW)))
		mu = l1 - sigma*(1.0-g)/kHW
	}

	yp := -math.Log(1.0 - 1.0/returnPeriod)
	var returnLevel float64
	if math.Abs(xi) < 1e-6 {
		returnLevel = mu - sigma*math.Log(yp)
	} else {
		returnLevel = mu + (sigma/xi)*(math.Pow(yp, -xi)-1.0)
	}

	return &GEVModel{
		BlockCount:   n,
		LocationMu:   mu,
		ScaleSigma:   sigma,
		ShapeXi:      xi,
		ReturnPeriod: returnPeriod,
		ReturnLevel:  returnLevel,
	}, nil
}
