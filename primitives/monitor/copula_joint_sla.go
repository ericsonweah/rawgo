package monitor

import (
	"errors"
	"math"
)

// JointSLACopulaReport summarizes correlated bivariate SLA breach amplification under Gumbel and Clayton copulas.
type JointSLACopulaReport struct {
	SampleSize          int     `json:"sample_size"`
	KendallsTau         float64 `json:"kendalls_tau"`
	GumbelTheta         float64 `json:"gumbel_theta"`
	UpperTailLambdaU    float64 `json:"upper_tail_lambda_u"`
	ClaytonTheta        float64 `json:"clayton_theta"`
	LowerTailLambdaL    float64 `json:"lower_tail_lambda_l"`
	QuantileLevel       float64 `json:"quantile_level"`
	IndependentBreachPr float64 `json:"independent_breach_pr"`
	GumbelJointBreachPr float64 `json:"gumbel_joint_breach_pr"`
	RiskAmplification   float64 `json:"risk_amplification"`
}

// EvaluateJointMetricSLATailRisk computes Kendall's tau rank correlation between two telemetry series
// (e.g., p99 latency and CPU saturation) and estimates joint SLA tail-breach amplification via Gumbel & Clayton copulas.
func EvaluateJointMetricSLATailRisk(metricA, metricB []float64, quantile float64) (JointSLACopulaReport, error) {
	n := len(metricA)
	if n < 3 || len(metricB) != n {
		return JointSLACopulaReport{}, errors.New("monitor: requires at least 3 paired metric observations")
	}
	if quantile <= 0 || quantile >= 1 {
		quantile = 0.95
	}
	var conc, disc int
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			prod := (metricA[i] - metricA[j]) * (metricB[i] - metricB[j])
			if prod > 0 {
				conc++
			} else if prod < 0 {
				disc++
			}
		}
	}
	tau := float64(conc-disc) / (float64(n*(n-1)) / 2.0)
	tauPos := math.Max(0.01, math.Min(0.95, tau))

	gumbelTheta := 1.0 / (1.0 - tauPos)
	lamU := 2.0 - math.Pow(2.0, 1.0/gumbelTheta)
	claytonTheta := (2.0 * tauPos) / (1.0 - tauPos)
	lamL := math.Pow(2.0, -1.0/claytonTheta)

	lq := math.Pow(-math.Log(quantile), gumbelTheta)
	cGumbel := math.Exp(-math.Pow(2.0*lq, 1.0/gumbelTheta))
	jointBreach := math.Max(0, 1.0-2.0*quantile+cGumbel)
	indepBreach := (1.0 - quantile) * (1.0 - quantile)
	amp := 1.0
	if indepBreach > 0 {
		amp = jointBreach / indepBreach
	}

	return JointSLACopulaReport{
		SampleSize:          n,
		KendallsTau:         tau,
		GumbelTheta:         gumbelTheta,
		UpperTailLambdaU:    lamU,
		ClaytonTheta:        claytonTheta,
		LowerTailLambdaL:    lamL,
		QuantileLevel:       quantile,
		IndependentBreachPr: indepBreach,
		GumbelJointBreachPr: jointBreach,
		RiskAmplification:   amp,
	}, nil
}
