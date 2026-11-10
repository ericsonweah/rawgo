package copula

import (
	"errors"
	"math"
	"sort"
)

var (
	// ErrInvalidCopulaSample indicates fewer than 3 paired observations or mismatched lengths.
	ErrInvalidCopulaSample = errors.New("copula: requires at least 3 paired observations of equal length")
)

// RankCorrelationSummary holds empirical pseudo-observations and non-parametric rank correlation metrics.
type RankCorrelationSummary struct {
	SampleSize       int       `json:"sample_size"`
	KendallsTau      float64   `json:"kendalls_tau"`
	SpearmansRho     float64   `json:"spearmans_rho"`
	PseudoU          []float64 `json:"pseudo_u"`
	PseudoV          []float64 `json:"pseudo_v"`
	EmpiricalTailUp  float64   `json:"empirical_tail_up"`
	EmpiricalTailLow float64   `json:"empirical_tail_low"`
}

// CopulaSpec describes a fitted bivariate copula family and its tail-dependence coefficients.
type CopulaSpec struct {
	Family               string  `json:"family"` // "gaussian", "clayton", "gumbel", "frank"
	Parameter            float64 `json:"parameter"`
	LowerTailDependence  float64 `json:"lower_tail_dependence"`  // lambda_L
	UpperTailDependence  float64 `json:"upper_tail_dependence"`  // lambda_U
	JointExceedanceProb  float64 `json:"joint_exceedance_prob"`  // Pr(U > q, V > q)
	IndependentExceedPr  float64 `json:"independent_exceed_pr"`  // (1-q)^2
	TailRiskAmplifier    float64 `json:"tail_risk_amplifier"`    // Pr(U>q,V>q) / (1-q)^2
}

// CopulaFitReport summarizes all calibrated copula families at a target tail quantile q.
type CopulaFitReport struct {
	Summary          RankCorrelationSummary `json:"summary"`
	TargetQuantile   float64                `json:"target_quantile"`
	Gaussian         CopulaSpec             `json:"gaussian"`
	Clayton          CopulaSpec             `json:"clayton"`
	Gumbel           CopulaSpec             `json:"gumbel"`
	Frank            CopulaSpec             `json:"frank"`
	RecommendedModel string                 `json:"recommended_model"`
}

func computePseudoObservations(x []float64) []float64 {
	n := len(x)
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(i, j int) bool {
		if x[idx[i]] == x[idx[j]] {
			return idx[i] < idx[j]
		}
		return x[idx[i]] < x[idx[j]]
	})
	u := make([]float64, n)
	denom := float64(n + 1)
	for rank, orig := range idx {
		u[orig] = float64(rank+1) / denom
	}
	return u
}

// ComputeRankCorrelation computes empirical pseudo-observations (U_i, V_i), Kendall's tau,
// Spearman's rho, and empirical upper/lower tail exceedance rates.
func ComputeRankCorrelation(x, y []float64) (RankCorrelationSummary, error) {
	n := len(x)
	if n < 3 || len(y) != n {
		return RankCorrelationSummary{}, ErrInvalidCopulaSample
	}
	u := computePseudoObservations(x)
	v := computePseudoObservations(y)

	var concordant, discordant int
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			dx := x[i] - x[j]
			dy := y[i] - y[j]
			prod := dx * dy
			if prod > 0 {
				concordant++
			} else if prod < 0 {
				discordant++
			}
		}
	}
	pairs := float64(n*(n-1)) / 2.0
	tau := float64(concordant-discordant) / pairs

	var meanU, meanV float64
	for i := 0; i < n; i++ {
		meanU += u[i]
		meanV += v[i]
	}
	meanU /= float64(n)
	meanV /= float64(n)
	var covUV, varU, varV float64
	for i := 0; i < n; i++ {
		du := u[i] - meanU
		dv := v[i] - meanV
		covUV += du * dv
		varU += du * du
		varV += dv * dv
	}
	var rho float64
	if varU > 0 && varV > 0 {
		rho = covUV / math.Sqrt(varU*varV)
	}

	var upCount, upDenom, lowCount, lowDenom int
	for i := 0; i < n; i++ {
		if u[i] >= 0.80 {
			upDenom++
			if v[i] >= 0.80 {
				upCount++
			}
		}
		if u[i] <= 0.20 {
			lowDenom++
			if v[i] <= 0.20 {
				lowCount++
			}
		}
	}
	var empUp, empLow float64
	if upDenom > 0 {
		empUp = float64(upCount) / float64(upDenom)
	}
	if lowDenom > 0 {
		empLow = float64(lowCount) / float64(lowDenom)
	}

	return RankCorrelationSummary{
		SampleSize:       n,
		KendallsTau:      tau,
		SpearmansRho:     rho,
		PseudoU:          u,
		PseudoV:          v,
		EmpiricalTailUp:  empUp,
		EmpiricalTailLow: empLow,
	}, nil
}

func clampUnit(u float64) float64 {
	if u < 1e-9 {
		return 1e-9
	}
	if u > 1.0-1e-9 {
		return 1.0 - 1e-9
	}
	return u
}

// EvalCopulaCDF evaluates C(u, v) for the specified copula family and parameter.
func EvalCopulaCDF(family string, param, u, v float64) float64 {
	u = clampUnit(u)
	v = clampUnit(v)

	switch family {
	case "clayton":
		theta := param
		if theta <= 1e-6 {
			return u * v
		}
		base := math.Pow(u, -theta) + math.Pow(v, -theta) - 1.0
		if base <= 0 {
			return 0
		}
		return math.Pow(base, -1.0/theta)
	case "gumbel":
		theta := param
		if theta < 1.0 {
			theta = 1.0
		}
		lu := math.Pow(-math.Log(u), theta)
		lv := math.Pow(-math.Log(v), theta)
		return math.Exp(-math.Pow(lu+lv, 1.0/theta))
	case "frank":
		theta := param
		if math.Abs(theta) < 1e-6 {
			return u * v
		}
		num := (math.Exp(-theta*u) - 1.0) * (math.Exp(-theta*v) - 1.0)
		den := math.Exp(-theta) - 1.0
		return -math.Log(1.0+num/den) / theta
	default: // "gaussian" via Farlie-Gumbel-Morgenstern / Plackett normal-score approximation
		rho := param
		if math.Abs(rho) < 1e-6 {
			return u * v
		}
		// Bivariate Gaussian copula accurate Meyer/Plackett concordance interpolation
		indep := u * v
		comon := math.Min(u, v)
		counter := math.Max(0, u+v-1.0)
		alpha := (2.0 / math.Pi) * math.Asin(math.Max(-1.0, math.Min(1.0, rho)))
		if alpha >= 0 {
			return (1.0-alpha)*indep + alpha*comon
		}
		return (1.0+alpha)*indep - alpha*counter
	}
}

// EvalJointSurvivalProbability computes Pr(U > u, V > v) = 1 - u - v + C(u, v) via Sklar's survival identity.
func EvalJointSurvivalProbability(family string, param, u, v float64) float64 {
	c := EvalCopulaCDF(family, param, u, v)
	surv := 1.0 - u - v + c
	if surv < 0 {
		return 0
	}
	if surv > 1 {
		return 1
	}
	return surv
}

func buildCopulaSpec(family string, param, q float64) CopulaSpec {
	var lamL, lamU float64
	switch family {
	case "clayton":
		if param > 0 {
			lamL = math.Pow(2.0, -1.0/param)
		}
	case "gumbel":
		if param >= 1.0 {
			lamU = 2.0 - math.Pow(2.0, 1.0/param)
		}
	}
	joint := EvalJointSurvivalProbability(family, param, q, q)
	indep := (1.0 - q) * (1.0 - q)
	amp := 1.0
	if indep > 0 {
		amp = joint / indep
	}
	return CopulaSpec{
		Family:              family,
		Parameter:           param,
		LowerTailDependence: lamL,
		UpperTailDependence: lamU,
		JointExceedanceProb: joint,
		IndependentExceedPr: indep,
		TailRiskAmplifier:   amp,
	}
}

// FitArchimedeanAndGaussianCopulas fits Gaussian, Clayton, Gumbel, and Frank copulas via
// Kendall's tau inversion and evaluates joint tail exceedance probabilities at quantile q.
func FitArchimedeanAndGaussianCopulas(x, y []float64, q float64) (CopulaFitReport, error) {
	summary, err := ComputeRankCorrelation(x, y)
	if err != nil {
		return CopulaFitReport{}, err
	}
	if q <= 0 || q >= 1 {
		q = 0.95
	}
	tau := summary.KendallsTau
	tauPos := math.Max(0.01, math.Min(0.95, tau))

	gaussRho := math.Sin(0.5 * math.Pi * tau)
	claytonTheta := (2.0 * tauPos) / (1.0 - tauPos)
	gumbelTheta := 1.0 / (1.0 - tauPos)
	frankTheta := 9.0 * tau / (1.0 - tau*tau + 1e-6)

	gSpec := buildCopulaSpec("gaussian", gaussRho, q)
	cSpec := buildCopulaSpec("clayton", claytonTheta, q)
	uSpec := buildCopulaSpec("gumbel", gumbelTheta, q)
	fSpec := buildCopulaSpec("frank", frankTheta, q)

	rec := "gaussian"
	if summary.EmpiricalTailUp > summary.EmpiricalTailLow+0.05 {
		rec = "gumbel"
	} else if summary.EmpiricalTailLow > summary.EmpiricalTailUp+0.05 {
		rec = "clayton"
	} else if tau > 0.3 {
		rec = "gumbel"
	}

	return CopulaFitReport{
		Summary:          summary,
		TargetQuantile:   q,
		Gaussian:         gSpec,
		Clayton:          cSpec,
		Gumbel:           uSpec,
		Frank:            fSpec,
		RecommendedModel: rec,
	}, nil
}
