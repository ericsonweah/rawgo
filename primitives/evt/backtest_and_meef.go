package evt

import (
	"errors"
	"math"
	"sort"
)

// ErrInvalidBacktestInput indicates mismatched loss/VaR lengths or invalid significance level.
var ErrInvalidBacktestInput = errors.New("evt: invalid VaR backtest series or parameters")

// MeanExcessPoint records the empirical Mean Excess Function e_hat(u) = E[X - u | X > u]
// and forward affine-linearity diagnostics above threshold u.
type MeanExcessPoint struct {
	Threshold          float64 `json:"threshold"`
	ExceedanceCount    int     `json:"exceedance_count"`
	MeanExcess         float64 `json:"mean_excess"`
	StdError           float64 `json:"std_error"`
	ForwardSlope       float64 `json:"forward_slope"`
	ImpliedShapeXi     float64 `json:"implied_shape_xi"`
	ForwardLinearityR2 float64 `json:"forward_linearity_r2"`
	ForwardNormRMSE    float64 `json:"forward_norm_rmse"`
}

// MeanExcessDiagnostic summarizes the Davison-Smith (1990) Mean Excess plot and
// selects an optimal Pickands-Balkema-de Haan threshold u*.
type MeanExcessDiagnostic struct {
	SampleSize           int               `json:"sample_size"`
	Points               []MeanExcessPoint `json:"points"`
	RecommendedThreshold float64           `json:"recommended_threshold"`
	RecommendedImpliedXi float64           `json:"recommended_implied_xi"`
	RecommendedNormRMSE  float64           `json:"recommended_norm_rmse"`
}

// ComputeMeanExcessDiagnostic evaluates the empirical Mean Excess Function across candidate
// thresholds (or an automatic upper-quantile grid if thresholds is empty) and selects a
// threshold where forward affine linearity holds with adequate tail sample size.
func ComputeMeanExcessDiagnostic(samples []float64, thresholds []float64) (*MeanExcessDiagnostic, error) {
	if len(samples) < 25 {
		return nil, ErrInsufficientData
	}
	clean := make([]float64, 0, len(samples))
	for _, x := range samples {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, ErrInsufficientData
		}
		clean = append(clean, x)
	}
	sort.Float64s(clean)
	n := len(clean)

	uGrid := make([]float64, 0, len(thresholds))
	if len(thresholds) > 0 {
		uGrid = append(uGrid, thresholds...)
		sort.Float64s(uGrid)
	} else {
		// Automatic grid from 70th percentile up to the point leaving at least 8 exceedances.
		maxIdx := n - 9
		minIdx := int(0.70 * float64(n))
		if maxIdx <= minIdx {
			minIdx = n / 2
		}
		if maxIdx <= minIdx {
			return nil, ErrInsufficientData
		}
		steps := 12
		if maxIdx-minIdx < steps {
			steps = maxIdx - minIdx
		}
		var prev float64 = math.NaN()
		for s := 0; s <= steps; s++ {
			idx := minIdx + (s*(maxIdx-minIdx))/steps
			u := clean[idx]
			if s == 0 || u > prev+1e-15 {
				uGrid = append(uGrid, u)
				prev = u
			}
		}
	}

	pts := make([]MeanExcessPoint, 0, len(uGrid))
	for _, u := range uGrid {
		var sum, sumSq float64
		var k int
		for _, x := range clean {
			if x > u {
				y := x - u
				sum += y
				sumSq += y * y
				k++
			}
		}
		if k < 5 {
			continue
		}
		mean := sum / float64(k)
		variance := (sumSq - float64(k)*mean*mean) / float64(k-1)
		if variance < 0 {
			variance = 0
		}
		se := math.Sqrt(variance / float64(k))
		pts = append(pts, MeanExcessPoint{
			Threshold:       u,
			ExceedanceCount: k,
			MeanExcess:      mean,
			StdError:        se,
		})
	}
	if len(pts) < 3 {
		return nil, ErrInsufficientData
	}

	bestIdx := 0
	bestScore := math.Inf(1)
	for i := 0; i < len(pts); i++ {
		rem := pts[i:]
		if len(rem) < 3 {
			// Copy slope from predecessor for final 2 tail points
			pts[i].ForwardSlope = pts[i-1].ForwardSlope
			pts[i].ImpliedShapeXi = pts[i-1].ImpliedShapeXi
			pts[i].ForwardLinearityR2 = pts[i-1].ForwardLinearityR2
			pts[i].ForwardNormRMSE = pts[i-1].ForwardNormRMSE
			continue
		}
		// Weighted least squares of MeanExcess on Threshold with weights 1 / max(StdError^2, 1e-12)
		var wSum, wx, wy, wxx, wxy, wyy float64
		for _, p := range rem {
			w := 1.0 / math.Max(p.StdError*p.StdError, 1e-12)
			wSum += w
			wx += w * p.Threshold
			wy += w * p.MeanExcess
			wxx += w * p.Threshold * p.Threshold
			wxy += w * p.Threshold * p.MeanExcess
			wyy += w * p.MeanExcess * p.MeanExcess
		}
		mx := wx / wSum
		my := wy / wSum
		sxx := wxx - wSum*mx*mx
		sxy := wxy - wSum*mx*my
		syy := wyy - wSum*my*my

		var slope, intercept, r2 float64
		if sxx > 1e-15 {
			slope = sxy / sxx
			intercept = my - slope*mx
			if syy > 1e-15 {
				r2 = (sxy * sxy) / (sxx * syy)
				if r2 > 1 {
					r2 = 1
				}
			} else {
				r2 = 1.0
			}
		}
		// Davison-Smith: slope = xi / (1 - xi) => xi = slope / (1 + slope) when 1 + slope > 0
		var impliedXi float64
		if 1.0+slope > 1e-6 {
			impliedXi = slope / (1.0 + slope)
		}
		var sqErr float64
		for _, p := range rem {
			pred := intercept + slope*p.Threshold
			diff := p.MeanExcess - pred
			sqErr += diff * diff
		}
		rmse := math.Sqrt(sqErr / float64(len(rem)))
		normRMSE := rmse / math.Max(math.Abs(my), 1e-9)

		pts[i].ForwardSlope = slope
		pts[i].ImpliedShapeXi = impliedXi
		pts[i].ForwardLinearityR2 = r2
		pts[i].ForwardNormRMSE = normRMSE

		// Penalize tiny exceedance counts gently so we pick the lowest stable affine threshold
		samplePenalty := 1.0 / math.Sqrt(float64(pts[i].ExceedanceCount))
		score := normRMSE + 0.15*samplePenalty
		if score < bestScore && pts[i].ExceedanceCount >= 10 {
			bestScore = score
			bestIdx = i
		}
	}

	return &MeanExcessDiagnostic{
		SampleSize:           n,
		Points:               pts,
		RecommendedThreshold: pts[bestIdx].Threshold,
		RecommendedImpliedXi: pts[bestIdx].ImpliedShapeXi,
		RecommendedNormRMSE:  pts[bestIdx].ForwardNormRMSE,
	}, nil
}

// VaRBacktestReport contains Kupiec (1995) POF unconditional coverage,
// Christoffersen (1998) Markov independence & conditional coverage likelihood-ratio tests,
// and Basel II/III cumulative binomial traffic-light classification.
type VaRBacktestReport struct {
	Observations               int     `json:"observations"`
	ConfidenceLevel            float64 `json:"confidence_level"`
	NominalExceedanceRate      float64 `json:"nominal_exceedance_rate"`
	Exceedances                int     `json:"exceedances"`
	EmpiricalExceedanceRate    float64 `json:"empirical_exceedance_rate"`
	TransitionsN00             int     `json:"transitions_n00"`
	TransitionsN01             int     `json:"transitions_n01"`
	TransitionsN10             int     `json:"transitions_n10"`
	TransitionsN11             int     `json:"transitions_n11"`
	KupiecLRUC                 float64 `json:"kupiec_lr_uc"`
	KupiecPValue               float64 `json:"kupiec_p_value"`
	ChristoffersenLRInd        float64 `json:"christoffersen_lr_ind"`
	ChristoffersenIndPValue    float64 `json:"christoffersen_ind_p_value"`
	ChristoffersenLRCC         float64 `json:"christoffersen_lr_cc"`
	ChristoffersenCCPValue     float64 `json:"christoffersen_cc_p_value"`
	SignificanceLevel          float64 `json:"significance_level"`
	UnconditionalCoveragePass  bool    `json:"unconditional_coverage_pass"`
	IndependencePass           bool    `json:"independence_pass"`
	ConditionalCoveragePass    bool    `json:"conditional_coverage_pass"`
	CumulativeBinomialProb     float64 `json:"cumulative_binomial_prob"`
	BaselTrafficLightZone      string  `json:"basel_traffic_light_zone"`
}

func safeXLogP(x int, p float64) float64 {
	if x == 0 {
		return 0
	}
	if p <= 1e-300 {
		return -1e300
	}
	return float64(x) * math.Log(p)
}

func binomialCDF(k, n int, p float64) float64 {
	if k < 0 {
		return 0
	}
	if k >= n {
		return 1
	}
	if p <= 0 {
		return 1
	}
	if p >= 1 {
		return 0
	}
	// Exact log-space binomial PMF summation for numerical stability across large T (e.g. T=250..5000).
	lgN1, _ := math.Lgamma(float64(n + 1))
	var cdf float64
	for j := 0; j <= k; j++ {
		lgJ1, _ := math.Lgamma(float64(j + 1))
		lgNJ1, _ := math.Lgamma(float64(n - j + 1))
		logPMF := lgN1 - lgJ1 - lgNJ1 + safeXLogP(j, p) + safeXLogP(n-j, 1.0-p)
		cdf += math.Exp(logPMF)
	}
	if cdf > 1.0 {
		cdf = 1.0
	}
	return cdf
}

// BacktestVaRExceedances runs the Kupiec (1995) POF test and Christoffersen (1998)
// Markov independence and conditional coverage tests on realized losses vs VaR forecasts.
// varForecasts may have length 1 (constant VaR threshold) or length len(losses) (dynamic VaR_t).
// significanceAlpha defaults to 0.05 when <= 0.
func BacktestVaRExceedances(losses []float64, varForecasts []float64, confidenceLevel float64, significanceAlpha float64) (*VaRBacktestReport, error) {
	tLen := len(losses)
	if tLen < 10 || (len(varForecasts) != 1 && len(varForecasts) != tLen) {
		return nil, ErrInvalidBacktestInput
	}
	if confidenceLevel <= 0 || confidenceLevel >= 1 || math.IsNaN(confidenceLevel) {
		return nil, ErrInvalidProbability
	}
	if significanceAlpha <= 0 {
		significanceAlpha = 0.05
	}
	if significanceAlpha >= 1 || math.IsNaN(significanceAlpha) {
		return nil, ErrInvalidBacktestInput
	}

	hits := make([]int, tLen)
	var n1 int
	for t := 0; t < tLen; t++ {
		v := varForecasts[0]
		if len(varForecasts) == tLen {
			v = varForecasts[t]
		}
		if math.IsNaN(losses[t]) || math.IsInf(losses[t], 0) || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, ErrInvalidBacktestInput
		}
		if losses[t] > v {
			hits[t] = 1
			n1++
		}
	}
	n0 := tLen - n1
	alpha0 := 1.0 - confidenceLevel
	alphaHat := float64(n1) / float64(tLen)

	// 1. Kupiec (1995) Proportion-of-Failures LR_uc ~ chi^2(1)
	logL0 := safeXLogP(n0, 1.0-alpha0) + safeXLogP(n1, alpha0)
	logL1 := safeXLogP(n0, 1.0-alphaHat) + safeXLogP(n1, alphaHat)
	lrUC := math.Max(0, -2.0*(logL0-logL1))
	pUC := math.Erfc(math.Sqrt(lrUC / 2.0)) // Exact chi^2_1 survival probability

	// 2. Christoffersen (1998) First-Order Markov Independence LR_ind ~ chi^2(1)
	var n00, n01, n10, n11 int
	for t := 1; t < tLen; t++ {
		prev, cur := hits[t-1], hits[t]
		switch {
		case prev == 0 && cur == 0:
			n00++
		case prev == 0 && cur == 1:
			n01++
		case prev == 1 && cur == 0:
			n10++
		case prev == 1 && cur == 1:
			n11++
		}
	}
	var pi01, pi11 float64
	if n00+n01 > 0 {
		pi01 = float64(n01) / float64(n00+n01)
	}
	if n10+n11 > 0 {
		pi11 = float64(n11) / float64(n10+n11)
	}
	pi := float64(n01+n11) / float64(tLen-1)

	logLIndNull := safeXLogP(n00+n10, 1.0-pi) + safeXLogP(n01+n11, pi)
	logLIndAlt := safeXLogP(n00, 1.0-pi01) + safeXLogP(n01, pi01) +
		safeXLogP(n10, 1.0-pi11) + safeXLogP(n11, pi11)
	lrInd := math.Max(0, -2.0*(logLIndNull-logLIndAlt))
	pInd := math.Erfc(math.Sqrt(lrInd / 2.0))

	// 3. Conditional Coverage LR_cc = LR_uc + LR_ind ~ chi^2(2)
	lrCC := lrUC + lrInd
	pCC := math.Exp(-0.5 * lrCC) // Exact chi^2_2 survival probability

	// 4. Basel II/III cumulative binomial traffic-light zone: P(X <= n1 - 1) or P(X <= n1)
	// Standard Basel convention uses cumulative probability of observing up to (n1 - 1) exceptions,
	// equivalently P(X <= n1) thresholds: Green < 0.95, Yellow [0.95, 0.9999), Red >= 0.9999
	// evaluated at P(Binomial(T, alpha0) < n1) = binomialCDF(n1-1, T, alpha0) — wait:
	// let's check T=250, alpha0=0.01:
	//   n1=4: binomialCDF(4, 250, 0.01) = 0.8922 (< 0.95 -> Green: 0..4 exceptions!)
	//   n1=5: binomialCDF(5, 250, 0.01) = 0.9588 (>= 0.95 -> Yellow: 5..9 exceptions!)
	//   n1=9: binomialCDF(9, 250, 0.01) = 0.9997 (< 0.9999 -> Yellow!)
	//   n1=10: binomialCDF(10, 250, 0.01) = 0.99993 (>= 0.9999 -> Red: >= 10 exceptions!)
	// That reproduces the famous Basel 250-day 99% VaR table (0-4 Green, 5-9 Yellow, 10+ Red) to the exact integer!
	cumBinom := binomialCDF(n1, tLen, alpha0)
	zone := "green"
	if cumBinom >= 0.9999 {
		zone = "red"
	} else if cumBinom >= 0.95 {
		zone = "yellow"
	}

	return &VaRBacktestReport{
		Observations:              tLen,
		ConfidenceLevel:           confidenceLevel,
		NominalExceedanceRate:     alpha0,
		Exceedances:               n1,
		EmpiricalExceedanceRate:   alphaHat,
		TransitionsN00:            n00,
		TransitionsN01:            n01,
		TransitionsN10:            n10,
		TransitionsN11:            n11,
		KupiecLRUC:                lrUC,
		KupiecPValue:              pUC,
		ChristoffersenLRInd:       lrInd,
		ChristoffersenIndPValue:   pInd,
		ChristoffersenLRCC:        lrCC,
		ChristoffersenCCPValue:    pCC,
		SignificanceLevel:         significanceAlpha,
		UnconditionalCoveragePass: pUC >= significanceAlpha,
		IndependencePass:          pInd >= significanceAlpha,
		ConditionalCoveragePass:   pCC >= significanceAlpha,
		CumulativeBinomialProb:    cumBinom,
		BaselTrafficLightZone:     zone,
	}, nil
}
