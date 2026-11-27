package copula

import (
	"errors"
	"math"
)

var (
	// ErrInvalidStudentTParams indicates invalid degrees of freedom, correlation matrix, or quantile.
	ErrInvalidStudentTParams = errors.New("copula: invalid Student-t degrees of freedom or correlation parameters")
)

// betacf evaluates the continued fraction for the incomplete beta function via Lentz's method.
func betacf(a, b, x float64) float64 {
	const (
		maxIter = 200
		eps     = 3.0e-15
		fpMin   = 1.0e-300
	)
	qab := a + b
	qap := a + 1.0
	qam := a - 1.0
	c := 1.0
	d := 1.0 - qab*x/qap
	if math.Abs(d) < fpMin {
		d = fpMin
	}
	d = 1.0 / d
	h := d
	for m := 1; m <= maxIter; m++ {
		m2 := 2 * m
		mf := float64(m)
		m2f := float64(m2)
		aa := mf * (b - mf) * x / ((qam + m2f) * (a + m2f))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		h *= d * c

		aa = -(a + mf) * (qab + mf) * x / ((a + m2f) * (qap + m2f))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		del := d * c
		h *= del
		if math.Abs(del-1.0) < eps {
			break
		}
	}
	return h
}

// regularizedIncompleteBeta computes I_x(a, b) for x in [0, 1], a > 0, b > 0.
func regularizedIncompleteBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	lgAB, _ := math.Lgamma(a + b)
	lgA, _ := math.Lgamma(a)
	lgB, _ := math.Lgamma(b)
	bt := math.Exp(lgAB - lgA - lgB + a*math.Log(x) + b*math.Log(1.0-x))
	if x < (a+1.0)/(a+b+2.0) {
		return bt * betacf(a, b, x) / a
	}
	return 1.0 - bt*betacf(b, a, 1.0-x)/b
}

// StudentTCDF evaluates the exact cumulative distribution function F_nu(t) of the
// standard univariate Student-t distribution with df > 0 degrees of freedom.
func StudentTCDF(t, df float64) float64 {
	if df <= 0 || math.IsNaN(df) || math.IsNaN(t) {
		return math.NaN()
	}
	if math.IsInf(t, -1) {
		return 0
	}
	if math.IsInf(t, 1) {
		return 1
	}
	if t == 0 {
		return 0.5
	}
	x := df / (df + t*t)
	ib := regularizedIncompleteBeta(0.5*df, 0.5, x)
	if t > 0 {
		return 1.0 - 0.5*ib
	}
	return 0.5 * ib
}

func studentTPDF(t, df float64) float64 {
	lgHalfNu1, _ := math.Lgamma(0.5 * (df + 1.0))
	lgHalfNu, _ := math.Lgamma(0.5 * df)
	logC := lgHalfNu1 - lgHalfNu - 0.5*math.Log(df*math.Pi)
	return math.Exp(logC - 0.5*(df+1.0)*math.Log1p((t*t)/df))
}

// Acklam's rational approximation for standard normal quantile Phi^{-1}(p) used to seed Halley's method.
func AcklamNormInv(p float64) float64 {
	if p <= 0 {
		return math.Inf(-1)
	}
	if p >= 1 {
		return math.Inf(1)
	}
	const (
		a1 = -3.969683028665376e+01
		a2 = 2.209460984245205e+02
		a3 = -2.759285104469687e+02
		a4 = 1.383577518672690e+02
		a5 = -3.066479806614716e+01
		a6 = 2.506628277459239e+00

		b1 = -5.447609879822406e+01
		b2 = 1.615858368580409e+02
		b3 = -1.556989798598866e+02
		b4 = 6.680131188771972e+01
		b5 = -1.328068155288572e+01

		c1 = -7.784894002430293e-03
		c2 = -3.223964580411365e-01
		c3 = -2.400758277161838e+00
		c4 = -2.549732539343734e+00
		c5 = 4.374664141464968e+00
		c6 = 2.938163982698783e+00

		d1 = 7.784695709041462e-03
		d2 = 3.224671290700398e-01
		d3 = 2.445134137142996e+00
		d4 = 3.754408661907416e+00

		pLow  = 0.02425
		pHigh = 1.0 - pLow
	)
	if p < pLow {
		q := math.Sqrt(-2.0 * math.Log(p))
		return (((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1.0)
	}
	if p <= pHigh {
		q := p - 0.5
		r := q * q
		return (((((a1*r+a2)*r+a3)*r+a4)*r+a5)*r + a6) * q / (((((b1*r+b2)*r+b3)*r+b4)*r+b5)*r + 1.0)
	}
	q := math.Sqrt(-2.0 * math.Log(1.0-p))
	return -(((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1.0)
}

// StudentTQuantile evaluates the inverse CDF F_nu^{-1}(p) to machine precision via
// Cornish-Fisher initialization followed by safeguarded Halley's method.
func StudentTQuantile(p, df float64) float64 {
	if df <= 0 || math.IsNaN(df) || math.IsNaN(p) || p < 0 || p > 1 {
		return math.NaN()
	}
	if p == 0 {
		return math.Inf(-1)
	}
	if p == 1 {
		return math.Inf(1)
	}
	if p == 0.5 {
		return 0
	}
	// Exact closed-form cases for df=1 (Cauchy) and df=2:
	if math.Abs(df-1.0) < 1e-13 {
		return math.Tan(math.Pi * (p - 0.5))
	}
	if math.Abs(df-2.0) < 1e-13 {
		return (2.0*p - 1.0) / math.Sqrt(2.0*p*(1.0-p))
	}

	sign := 1.0
	pUpper := p
	if p < 0.5 {
		sign = -1.0
		pUpper = 1.0 - p
	}
	z := AcklamNormInv(pUpper)
	// Peizer-Pratt / Cornish-Fisher initial guess for t > 0:
	g1 := (z*z*z + z) / (4.0 * df)
	g2 := ((5.0*z*z+16.0)*z*z*z + 3.0*z) / (96.0 * df * df)
	t := z + g1 + g2
	if df < 4.0 && pUpper > 0.98 {
		// Asymptotic power-law tail initial guess when df is small
		tailScale := math.Pow(2.0*(1.0-pUpper), -1.0/df) * math.Sqrt(df)
		if tailScale > t {
			t = tailScale
		}
	}

	for iter := 0; iter < 25; iter++ {
		err := StudentTCDF(t, df) - pUpper
		if math.Abs(err) <= 1e-14 {
			break
		}
		pdf := studentTPDF(t, df)
		if pdf <= 1e-300 {
			break
		}
		// For Student-t PDF f'(t)/f(t) = -(df + 1)*t / (df + t^2)
		ratio := err / pdf
		fPrimeOverF := -(df + 1.0) * t / (df + t*t)
		denom := 1.0 - 0.5*ratio*fPrimeOverF
		var step float64
		if denom > 0.25 {
			step = ratio / denom
		} else {
			step = ratio
		}
		tNext := t - step
		if tNext <= 0 {
			tNext = 0.5 * t
		}
		t = tNext
		if math.Abs(step) <= 1e-13*(1.0+t) {
			break
		}
	}
	return sign * t
}

// EvalStudentTTailDependence computes the exact symmetric lower and upper tail-dependence
// coefficient of the bivariate Student-t copula (Demarta & McNeil 2005):
//
//	lambda_L = lambda_U = 2 * F_{df+1}( -sqrt( (df + 1) * (1 - rho) / (1 + rho) ) )
func EvalStudentTTailDependence(rho, df float64) (float64, error) {
	if df <= 0 || math.IsNaN(df) || rho <= -1.0 || rho >= 1.0 || math.IsNaN(rho) {
		if rho == 1.0 && df > 0 {
			return 1.0, nil
		}
		return 0, ErrInvalidStudentTParams
	}
	arg := -math.Sqrt((df + 1.0) * (1.0 - rho) / (1.0 + rho))
	return 2.0 * StudentTCDF(arg, df+1.0), nil
}

func bivariateStudentTCopulaLogDensity(u, v, rho, df float64) float64 {
	t1 := StudentTQuantile(u, df)
	t2 := StudentTQuantile(v, df)
	lgNu2, _ := math.Lgamma(0.5 * (df + 2.0))
	lgNu, _ := math.Lgamma(0.5 * df)
	lgNu1, _ := math.Lgamma(0.5 * (df + 1.0))

	oneMinusRho2 := 1.0 - rho*rho
	quad := (t1*t1 + t2*t2 - 2.0*rho*t1*t2) / (df * oneMinusRho2)

	logNum := lgNu2 + lgNu - 2.0*lgNu1 - 0.5*math.Log(oneMinusRho2) - 0.5*(df+2.0)*math.Log1p(quad)
	logDen := -0.5*(df+1.0)*math.Log1p(t1*t1/df) - 0.5*(df+1.0)*math.Log1p(t2*t2/df)
	return logNum - logDen
}

func bivariateGaussianCopulaLogDensity(u, v, rho float64) float64 {
	z1 := AcklamNormInv(u)
	z2 := AcklamNormInv(v)
	oneMinusRho2 := 1.0 - rho*rho
	quad := (z1*z1 + z2*z2 - 2.0*rho*z1*z2)/oneMinusRho2 - (z1*z1 + z2*z2)
	return -0.5*math.Log(oneMinusRho2) - 0.5*quad
}

// StudentTCopulaFit summarizes the Maximum Pseudo-Likelihood Student-t copula fit
// and its tail-dependence comparison against the Gaussian copula.
type StudentTCopulaFit struct {
	SampleSize             int     `json:"sample_size"`
	KendallsTau            float64 `json:"kendalls_tau"`
	CorrelationRho         float64 `json:"correlation_rho"`
	DegreesOfFreedomNu     float64 `json:"degrees_of_freedom_nu"`
	SymmetricTailDepLambda float64 `json:"symmetric_tail_dep_lambda"`
	StudentTLogLikelihood  float64 `json:"student_t_log_likelihood"`
	GaussianLogLikelihood  float64 `json:"gaussian_log_likelihood"`
	StudentTAIC            float64 `json:"student_t_aic"`
	GaussianAIC            float64 `json:"gaussian_aic"`
	PrefersHeavyTails      bool    `json:"prefers_heavy_tails"`
}

// FitStudentTCopula calibrates a bivariate Student-t copula using exact elliptical
// Kendall's tau inversion rho = sin(pi * tau / 2) and Maximum Pseudo-Likelihood
// golden-section optimization over degrees of freedom nu in [2.1, 60.0].
func FitStudentTCopula(x, y []float64) (StudentTCopulaFit, error) {
	summary, err := ComputeRankCorrelation(x, y)
	if err != nil {
		return StudentTCopulaFit{}, err
	}
	rho := math.Sin(0.5 * math.Pi * summary.KendallsTau)
	if rho > 0.999 {
		rho = 0.999
	}
	if rho < -0.999 {
		rho = -0.999
	}

	evalLL := func(nu float64) float64 {
		var ll float64
		for i := range summary.PseudoU {
			ll += bivariateStudentTCopulaLogDensity(summary.PseudoU[i], summary.PseudoV[i], rho, nu)
		}
		return ll
	}

	// Coarse scan across log-spaced degrees of freedom + golden-section refinement
	grid := []float64{2.1, 2.5, 3.0, 4.0, 5.0, 7.0, 10.0, 15.0, 25.0, 40.0, 60.0}
	bestIdx := 0
	bestLL := math.Inf(-1)
	for idx, nu := range grid {
		ll := evalLL(nu)
		if ll > bestLL {
			bestLL = ll
			bestIdx = idx
		}
	}

	low := grid[0]
	if bestIdx > 0 {
		low = grid[bestIdx-1]
	}
	high := grid[len(grid)-1]
	if bestIdx+1 < len(grid) {
		high = grid[bestIdx+1]
	}

	const invPhi = 0.6180339887498949 // (sqrt(5) - 1) / 2
	c := high - invPhi*(high-low)
	d := low + invPhi*(high-low)
	fc := evalLL(c)
	fd := evalLL(d)
	for iter := 0; iter < 30; iter++ {
		if fc > fd {
			high = d
			d = c
			fd = fc
			c = high - invPhi*(high-low)
			fc = evalLL(c)
		} else {
			low = c
			c = d
			fc = fd
			d = low + invPhi*(high-low)
			fd = evalLL(d)
		}
	}
	nuOpt := 0.5 * (low + high)
	llOpt := evalLL(nuOpt)
	if bestLL > llOpt {
		nuOpt = grid[bestIdx]
		llOpt = bestLL
	}

	var gaussLL float64
	for i := range summary.PseudoU {
		gaussLL += bivariateGaussianCopulaLogDensity(summary.PseudoU[i], summary.PseudoV[i], rho)
	}

	tailDep, _ := EvalStudentTTailDependence(rho, nuOpt)
	// Student-t has k=2 parameters (rho, nu); Gaussian has k=1 parameter (rho)
	aicT := 2.0*2.0 - 2.0*llOpt
	aicG := 2.0*1.0 - 2.0*gaussLL

	return StudentTCopulaFit{
		SampleSize:             summary.SampleSize,
		KendallsTau:            summary.KendallsTau,
		CorrelationRho:         rho,
		DegreesOfFreedomNu:     nuOpt,
		SymmetricTailDepLambda: tailDep,
		StudentTLogLikelihood:  llOpt,
		GaussianLogLikelihood:  gaussLL,
		StudentTAIC:            aicT,
		GaussianAIC:            aicG,
		PrefersHeavyTails:      aicT < aicG,
	}, nil
}

// StudentTSimulationRequest configures multivariate d-dimensional Student-t copula simulation.
type StudentTSimulationRequest struct {
	CorrelationMatrix [][]float64
	DegreesOfFreedom  float64
	NumScenarios      int
	TailThreshold     float64 // Optional u* in (0, 1) (defaults to 0.95) for joint crash/boom diagnostics
	Seed              uint64
}

// StudentTSimulationResult holds simulated uniform marginals U in (0, 1)^{N x d}
// and joint systemic tail co-exceedance diagnostics.
type StudentTSimulationResult struct {
	UniformScenarios       [][]float64 `json:"uniform_scenarios"`
	Dimension              int         `json:"dimension"`
	NumScenarios           int         `json:"num_scenarios"`
	TailThreshold          float64     `json:"tail_threshold"`
	AllAssetsLowerTailProb float64     `json:"all_assets_lower_tail_prob"` // Pr(U_1 < 1-q, ..., U_d < 1-q)
	AllAssetsUpperTailProb float64     `json:"all_assets_upper_tail_prob"` // Pr(U_1 > q, ..., U_d > q)
}

type splitMix64Copula struct {
	state uint64
}

func (s *splitMix64Copula) nextUint64() uint64 {
	s.state += 0x9e3779b97f4a7c15
	z := s.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (s *splitMix64Copula) nextUniformOpen() float64 {
	return (float64(s.nextUint64()>>11) + 0.5) / float64(uint64(1)<<53)
}

func (s *splitMix64Copula) nextStdNormal() float64 {
	u1 := s.nextUniformOpen()
	u2 := s.nextUniformOpen()
	return math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*u2)
}

// Marsaglia-Tsang exact Gamma(shape, 1) sampler for chi-square W = 2 * Gamma(df/2, 1).
func (s *splitMix64Copula) nextGammaUnitRate(shape float64) float64 {
	if shape < 1.0 {
		u := s.nextUniformOpen()
		return s.nextGammaUnitRate(shape+1.0) * math.Pow(u, 1.0/shape)
	}
	d := shape - 1.0/3.0
	c := 1.0 / math.Sqrt(9.0*d)
	for {
		x := s.nextStdNormal()
		v := 1.0 + c*x
		if v <= 0 {
			continue
		}
		v = v * v * v
		u := s.nextUniformOpen()
		if u < 1.0-0.0331*(x*x)*(x*x) {
			return d * v
		}
		if math.Log(u) < 0.5*x*x+d*(1.0-v+math.Log(v)) {
			return d * v
		}
	}
}

// SimulateStudentTCopula generates d-dimensional correlated uniform pseudo-observations
// from the multivariate Student-t_{nu, R} copula via exact Cholesky + Marsaglia-Tsang chi-square mixing.
func SimulateStudentTCopula(req StudentTSimulationRequest) (StudentTSimulationResult, error) {
	d := len(req.CorrelationMatrix)
	if d < 2 || req.DegreesOfFreedom <= 0 || math.IsNaN(req.DegreesOfFreedom) || req.NumScenarios <= 0 {
		return StudentTSimulationResult{}, ErrInvalidStudentTParams
	}
	q := req.TailThreshold
	if q <= 0 {
		q = 0.95
	}
	if q >= 1.0 || math.IsNaN(q) {
		return StudentTSimulationResult{}, ErrInvalidStudentTParams
	}

	// Validate correlation matrix R (unit diagonal, symmetric, SPD via Cholesky)
	chol := make([][]float64, d)
	for i := 0; i < d; i++ {
		if len(req.CorrelationMatrix[i]) != d || math.Abs(req.CorrelationMatrix[i][i]-1.0) > 1e-9 {
			return StudentTSimulationResult{}, ErrInvalidStudentTParams
		}
		chol[i] = make([]float64, d)
		for j := 0; j <= i; j++ {
			rij := req.CorrelationMatrix[i][j]
			if math.IsNaN(rij) || math.Abs(rij-req.CorrelationMatrix[j][i]) > 1e-9 || math.Abs(rij) > 1.0 {
				return StudentTSimulationResult{}, ErrInvalidStudentTParams
			}
			sum := rij
			for k := 0; k < j; k++ {
				sum -= chol[i][k] * chol[j][k]
			}
			if i == j {
				if sum <= 1e-12 {
					return StudentTSimulationResult{}, ErrInvalidStudentTParams
				}
				chol[i][j] = math.Sqrt(sum)
			} else {
				chol[i][j] = sum / chol[j][j]
			}
		}
	}

	seed := req.Seed
	if seed == 0 {
		seed = 0x517cc1b727220a95
	}
	rng := &splitMix64Copula{state: seed}

	scenarios := make([][]float64, req.NumScenarios)
	z := make([]float64, d)
	var allLow, allHigh int
	lowCut := 1.0 - q

	for s := 0; s < req.NumScenarios; s++ {
		for j := 0; j < d; j++ {
			z[j] = rng.nextStdNormal()
		}
		chiSq := 2.0 * rng.nextGammaUnitRate(0.5*req.DegreesOfFreedom)
		scale := math.Sqrt(chiSq / req.DegreesOfFreedom)

		uRow := make([]float64, d)
		isAllLow, isAllHigh := true, true
		for i := 0; i < d; i++ {
			var corrZ float64
			for k := 0; k <= i; k++ {
				corrZ += chol[i][k] * z[k]
			}
			tVal := corrZ / scale
			u := StudentTCDF(tVal, req.DegreesOfFreedom)
			uRow[i] = u
			if u >= lowCut {
				isAllLow = false
			}
			if u <= q {
				isAllHigh = false
			}
		}
		if isAllLow {
			allLow++
		}
		if isAllHigh {
			allHigh++
		}
		scenarios[s] = uRow
	}

	return StudentTSimulationResult{
		UniformScenarios:       scenarios,
		Dimension:              d,
		NumScenarios:           req.NumScenarios,
		TailThreshold:          q,
		AllAssetsLowerTailProb: float64(allLow) / float64(req.NumScenarios),
		AllAssetsUpperTailProb: float64(allHigh) / float64(req.NumScenarios),
	}, nil
}
