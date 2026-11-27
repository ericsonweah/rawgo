package sde

import (
	"math"
	"math/bits"
	"math/cmplx"
)

// HestonParams specifies Heston's (1993) stochastic volatility dynamics:
//
//	dS_t = r S_t dt + sqrt(V_t) S_t dW_1
//	dV_t = kappa * (theta - V_t) dt + xi * sqrt(V_t) dW_2,   Cov(dW_1, dW_2) = rho * dt.
type HestonParams struct {
	Spot     float64 `json:"spot"`
	Strike   float64 `json:"strike"`
	Rate     float64 `json:"rate"`
	Maturity float64 `json:"maturity"`
	V0       float64 `json:"v0"`    // initial variance > 0
	Kappa    float64 `json:"kappa"` // mean-reversion speed > 0
	Theta    float64 `json:"theta"` // long-run variance > 0
	Xi       float64 `json:"xi"`    // vol-of-vol > 0
	Rho      float64 `json:"rho"`   // spot-vol correlation in (-1, 1)
}

// HestonCOSResult reports Fang-Oosterlee Fourier-Cosine European option prices and Feller diagnostics.
type HestonCOSResult struct {
	CallPrice          float64 `json:"call_price"`
	PutPrice           float64 `json:"put_price"`
	PutCallParityError float64 `json:"put_call_parity_error"`
	FellerSatisfied    bool    `json:"feller_satisfied"`
	CosineTermsN       int     `json:"cosine_terms_n"`
}

// hestonLogReturnCF evaluates the characteristic function E[exp(i u ln(S_T / K))] under Albrecher's
// "Little Heston Trap" formulation (branch-cut free across arbitrarily long maturities).
func hestonLogReturnCF(u float64, p HestonParams) complex128 {
	if u == 0 {
		return complex(1, 0)
	}
	iu := complex(0, u)
	x0 := math.Log(p.Spot / p.Strike)
	xi2 := p.Xi * p.Xi

	b := complex(p.Kappa, -p.Rho*p.Xi*u)
	// d = sqrt((kappa - i*rho*xi*u)^2 + xi^2 * (i*u + u^2))
	rad := b*b + complex(xi2*u*u, xi2*u)
	d := cmplx.Sqrt(rad)
	if real(d) < 0 {
		d = -d
	}
	g := (b - d) / (b + d)
	expNegDT := cmplx.Exp(-d * complex(p.Maturity, 0))
	oneMinusGExp := 1.0 - g*expNegDT
	oneMinusG := 1.0 - g

	cTerm := iu*complex(x0+p.Rate*p.Maturity, 0) +
		complex((p.Kappa*p.Theta)/xi2, 0)*(complex(p.Maturity, 0)*(b-d)-2.0*cmplx.Log(oneMinusGExp/oneMinusG))
	dTerm := ((b - d) / complex(xi2, 0)) * ((1.0 - expNegDT) / oneMinusGExp)

	return cmplx.Exp(cTerm + dTerm*complex(p.V0, 0))
}

// PriceHestonCOS prices European Call and Put options under Heston stochastic volatility using
// Fang & Oosterlee's (2008) Fourier-Cosine (COS) expansion with Albrecher's stable characteristic function.
func PriceHestonCOS(p HestonParams, numTerms int) (HestonCOSResult, error) {
	if p.Spot <= 0 || p.Strike <= 0 || p.Maturity <= 0 || p.V0 <= 0 || p.Kappa <= 0 || p.Theta <= 0 || p.Xi <= 0 || p.Rho <= -1.0 || p.Rho >= 1.0 {
		return HestonCOSResult{}, ErrInvalidSDEParams
	}
	if numTerms <= 0 {
		numTerms = 256
	}

	// Truncation domain [a, b] for x = ln(S_T / K) from Heston cumulants c_1, c_2 (Fang-Oosterlee Section 5)
	t := p.Maturity
	c1 := p.Rate*t + (1.0-math.Exp(-p.Kappa*t))*(p.Theta-p.V0)/(2.0*p.Kappa) - 0.5*p.Theta*t
	// Effective variance scale covering vol-of-vol kurtosis
	effStd := math.Sqrt(math.Max(1e-6, (p.V0+p.Theta)*t+0.5*p.Xi*p.Xi*t*t))
	width := 12.0 * effStd
	x0 := math.Log(p.Spot / p.Strike)
	a := x0 + c1 - width
	b := x0 + c1 + width
	if a >= -0.5 {
		a = -4.0
	}
	if b <= 0.5 {
		b = 4.0
	}
	span := b - a

	// Cosine payoff coefficients U_k for Put on [a, 0] (Put is bounded on [a, 0], avoiding exp(b) overflow!)
	// For Put payoff K*(1 - e^y)_+ on y in [a, 0]:
	//   chi_k(a, 0) = int_a^0 e^y cos(k pi (y - a)/(b - a)) dy
	//   psi_k(a, 0) = int_a^0 cos(k pi (y - a)/(b - a)) dy
	disc := math.Exp(-p.Rate * t)
	var putSum float64
	for k := 0; k < numTerms; k++ {
		omega := float64(k) * math.Pi / span
		cf := hestonLogReturnCF(omega, p)
		phase := cmplx.Exp(complex(0, -omega*a))
		reTerm := real(cf * phase)

		var psiK float64
		if k == 0 {
			psiK = 0.0 - a
		} else {
			psiK = (math.Sin(-omega*a) - 0.0) / omega
		}
		denom := 1.0 + omega*omega
		chiK := (math.Cos(-omega*a) + omega*math.Sin(-omega*a) - math.Exp(a)) / denom

		ukPut := (2.0 / span) * (-chiK + psiK)
		if k == 0 {
			putSum += 0.5 * reTerm * ukPut
		} else {
			putSum += reTerm * ukPut
		}
	}
	putPrice := math.Max(0, p.Strike*disc*putSum)
	// Recover Call via exact Put-Call Parity: C - P = S_0 - K e^{-rT}
	callPrice := math.Max(0, putPrice+p.Spot-p.Strike*disc)
	parityErr := math.Abs((callPrice - putPrice) - (p.Spot - p.Strike*disc))

	return HestonCOSResult{
		CallPrice:          callPrice,
		PutPrice:           putPrice,
		PutCallParityError: parityErr,
		FellerSatisfied:    2.0*p.Kappa*p.Theta >= p.Xi*p.Xi,
		CosineTermsN:       numTerms,
	}, nil
}

// SimulateHestonQE simulates Heston paths using Leif Andersen's (2008) Quadratic-Exponential (QE)
// variance discretization scheme, guaranteeing non-negative variance V_t >= 0 without reflection bias.
func SimulateHestonQE(p HestonParams, steps, numPaths int, seed uint64) (MonteCarloResult, error) {
	if p.Spot <= 0 || p.Strike <= 0 || p.Maturity <= 0 || p.V0 <= 0 || p.Kappa <= 0 || p.Theta <= 0 || p.Xi <= 0 || p.Rho <= -1 || p.Rho >= 1 || steps <= 0 || numPaths <= 0 {
		return MonteCarloResult{}, ErrInvalidSDEParams
	}
	rng := NewBoxMullerPRNG(seed)
	dt := p.Maturity / float64(steps)
	expKDT := math.Exp(-p.Kappa * dt)
	oneMinusExp := 1.0 - expKDT
	xi2 := p.Xi * p.Xi
	const psiCrit = 1.5
	disc := math.Exp(-p.Rate * p.Maturity)

	k0 := -p.Rho * p.Kappa * p.Theta * dt / p.Xi
	k1 := 0.5*dt*(p.Kappa*p.Rho/p.Xi-0.5) - p.Rho/p.Xi
	k2 := 0.5*dt*(p.Kappa*p.Rho/p.Xi-0.5) + p.Rho/p.Xi
	k3 := 0.5 * dt * (1.0 - p.Rho*p.Rho)
	k4 := 0.5 * dt * (1.0 - p.Rho*p.Rho)

	var sumCall, sumCallSq, sumPut float64
	for pathIdx := 0; pathIdx < numPaths; pathIdx++ {
		logS := math.Log(p.Spot)
		v := p.V0
		for step := 0; step < steps; step++ {
			// Exact conditional mean m and variance s^2 of V_{t+dt} | V_t = v
			m := p.Theta + (v-p.Theta)*expKDT
			s2 := (v*xi2*expKDT/p.Kappa)*oneMinusExp + (p.Theta*xi2/(2.0*p.Kappa))*oneMinusExp*oneMinusExp
			psi := s2 / math.Max(m*m, 1e-24)

			var vNext float64
			uV := rng.nextUniformOpen()
			if psi <= psiCrit {
				invPsi := 2.0 / psi
				b2 := invPsi - 1.0 + math.Sqrt(invPsi)*math.Sqrt(math.Max(0, invPsi-1.0))
				aQE := m / (1.0 + b2)
				zV := invStdNormal(uV)
				bSqrt := math.Sqrt(b2)
				vNext = aQE * (bSqrt + zV) * (bSqrt + zV)
			} else {
				pZero := (psi - 1.0) / (psi + 1.0)
				beta := (1.0 - pZero) / math.Max(m, 1e-18)
				if uV <= pZero {
					vNext = 0.0
				} else {
					vNext = math.Log((1.0-pZero)/(1.0-uV)) / beta
				}
			}

			zS := rng.NextNormal()
			volTerm := math.Sqrt(math.Max(0, k3*v+k4*vNext))
			logS += p.Rate*dt + k0 + k1*v + k2*vNext + volTerm*zS
			v = vNext
		}
		sT := math.Exp(logS)
		cPay := disc * math.Max(0, sT-p.Strike)
		pPay := disc * math.Max(0, p.Strike-sT)
		sumCall += cPay
		sumCallSq += cPay * cPay
		sumPut += pPay
	}

	nf := float64(numPaths)
	meanCall := sumCall / nf
	meanPut := sumPut / nf
	variance := math.Max(0, sumCallSq/nf-meanCall*meanCall)
	return MonteCarloResult{
		CallPrice:     meanCall,
		PutPrice:      meanPut,
		StandardError: math.Sqrt(variance / nf),
		Paths:         numPaths,
	}, nil
}

// --- Merton (1976) Log-Normal Jump-Diffusion Pricing & Simulation ---

// MertonJumpParams specifies dS_t / S_{t-} = (r - lambda*k_J) dt + sigma dW_t + (J - 1) dN_t,
// where ln(J) ~ N(MuJump, SigmaJump^2) and N_t ~ Poisson(Lambda * t).
type MertonJumpParams struct {
	Spot      float64 `json:"spot"`
	Strike    float64 `json:"strike"`
	Rate      float64 `json:"rate"`
	Sigma     float64 `json:"sigma"`
	Maturity  float64 `json:"maturity"`
	Lambda    float64 `json:"lambda"`     // jump arrival intensity >= 0
	MuJump    float64 `json:"mu_jump"`    // mean log-jump size
	SigmaJump float64 `json:"sigma_jump"` // std dev of log-jump size >= 0
}

// PriceMertonJumpAnalytical evaluates Merton's (1976) exact convergent Poisson-weighted series
// of Black-Scholes option prices up to machine precision.
func PriceMertonJumpAnalytical(p MertonJumpParams) (BlackScholesGreeks, error) {
	if p.Spot <= 0 || p.Strike <= 0 || p.Sigma <= 0 || p.Maturity <= 0 || p.Lambda < 0 || p.SigmaJump < 0 {
		return BlackScholesGreeks{}, ErrInvalidSDEParams
	}
	if p.Lambda == 0 {
		return BlackScholesAnalytical(p.Spot, p.Strike, p.Rate, p.Sigma, p.Maturity)
	}
	kJ := math.Exp(p.MuJump+0.5*p.SigmaJump*p.SigmaJump) - 1.0
	lamPrime := p.Lambda * (1.0 + kJ)
	lamPrimeT := lamPrime * p.Maturity

	weight := math.Exp(-lamPrimeT)
	var out BlackScholesGreeks
	for k := 0; k < 80; k++ {
		if k > 0 {
			weight *= lamPrimeT / float64(k)
		}
		if k > 10 && weight < 1e-15 {
			break
		}
		kf := float64(k)
		sigmaK := math.Sqrt(p.Sigma*p.Sigma + (kf*p.SigmaJump*p.SigmaJump)/p.Maturity)
		rateK := p.Rate - p.Lambda*kJ + (kf*(p.MuJump+0.5*p.SigmaJump*p.SigmaJump))/p.Maturity
		bsK, err := BlackScholesAnalytical(p.Spot, p.Strike, rateK, sigmaK, p.Maturity)
		if err != nil {
			return BlackScholesGreeks{}, err
		}
		out.CallPrice += weight * bsK.CallPrice
		out.PutPrice += weight * bsK.PutPrice
		out.CallDelta += weight * bsK.CallDelta
		out.PutDelta += weight * bsK.PutDelta
		out.Gamma += weight * bsK.Gamma
		out.Vega += weight * bsK.Vega
	}
	return out, nil
}

// --- Cox-Ingersoll-Ross (CIR) / Short-Rate Affine Term Structure ---

// CIRShortRateParams defines dr_t = Kappa*(Theta - r_t) dt + Sigma*sqrt(r_t) dW_t.
type CIRShortRateParams struct {
	R0    float64 `json:"r0"`
	Kappa float64 `json:"kappa"`
	Theta float64 `json:"theta"`
	Sigma float64 `json:"sigma"`
}

// CIRZeroCouponBondPrice computes the exact closed-form Riccati zero-coupon bond price P(0, T) = A(T)*exp(-B(T)*r0).
func CIRZeroCouponBondPrice(p CIRShortRateParams, maturity float64) (price, yield float64, fellerOK bool, err error) {
	if p.R0 < 0 || p.Kappa <= 0 || p.Theta <= 0 || p.Sigma <= 0 || maturity <= 0 {
		return 0, 0, false, ErrInvalidSDEParams
	}
	h := math.Sqrt(p.Kappa*p.Kappa + 2.0*p.Sigma*p.Sigma)
	expHT := math.Exp(h * maturity)
	denom := 2.0*h + (p.Kappa+h)*(expHT-1.0)
	bT := 2.0 * (expHT - 1.0) / denom
	exponent := (2.0 * p.Kappa * p.Theta) / (p.Sigma * p.Sigma)
	aT := math.Pow((2.0*h*math.Exp(0.5*(p.Kappa+h)*maturity))/denom, exponent)
	price = aT * math.Exp(-bT*p.R0)
	yield = -math.Log(price) / maturity
	fellerOK = 2.0*p.Kappa*p.Theta >= p.Sigma*p.Sigma
	return price, yield, fellerOK, nil
}

// --- Joe-Kuo Low-Discrepancy Sobol Quasi-Monte Carlo Engine (Dimensions 1..8) ---

// SobolGenerator produces low-discrepancy Sobol sequences in (0, 1)^d using Antonov-Saleev Gray codes.
type SobolGenerator struct {
	dim   int
	index uint32
	x     []uint32
	v     [][32]uint32
}

// Joe & Kuo (2008) primitive polynomials (degree s, interior coefficients a, initial direction numbers m_1..m_s) for dims 2..8.
var sobolDirectionTable = []struct {
	s uint32
	a uint32
	m []uint32
}{
	{s: 1, a: 0, m: []uint32{1}},                   // dim 2: x + 1
	{s: 2, a: 1, m: []uint32{1, 3}},                // dim 3: x^2 + x + 1
	{s: 3, a: 1, m: []uint32{1, 3, 1}},             // dim 4: x^3 + x + 1
	{s: 3, a: 2, m: []uint32{1, 1, 1}},             // dim 5: x^3 + x^2 + 1
	{s: 4, a: 1, m: []uint32{1, 1, 3, 3}},          // dim 6: x^4 + x + 1
	{s: 4, a: 4, m: []uint32{1, 3, 5, 13}},         // dim 7: x^4 + x^3 + 1
	{s: 5, a: 2, m: []uint32{1, 1, 5, 5, 17}},      // dim 8: x^5 + x^2 + 1
}

// NewSobolGenerator constructs an exact Gray-code Sobol generator for dimension d in [1, 8].
func NewSobolGenerator(dim int) (*SobolGenerator, error) {
	if dim < 1 || dim > 8 {
		return nil, ErrInvalidSDEParams
	}
	g := &SobolGenerator{
		dim: dim,
		x:   make([]uint32, dim),
		v:   make([][32]uint32, dim),
	}
	// Dimension 1: van der Corput base-2 radical inverse
	for i := 0; i < 32; i++ {
		g.v[0][i] = uint32(1) << uint(31-i)
	}
	for d := 1; d < dim; d++ {
		spec := sobolDirectionTable[d-1]
		s := int(spec.s)
		for i := 0; i < s; i++ {
			g.v[d][i] = spec.m[i] << uint(31-i)
		}
		for i := s; i < 32; i++ {
			val := g.v[d][i-s] ^ (g.v[d][i-s] >> uint(s))
			for k := 1; k < s; k++ {
				if ((spec.a >> uint(s-1-k)) & 1) != 0 {
					val ^= g.v[d][i-k]
				}
			}
			g.v[d][i] = val
		}
	}
	return g, nil
}

// Next advances the Sobol generator and returns a d-dimensional point strictly inside (0, 1)^d.
func (g *SobolGenerator) Next() []float64 {
	// Skip index 0 origin so points lie strictly in (0, 1)^d for inverse Gaussian mapping
	c := bits.TrailingZeros32(^g.index)
	if c > 31 {
		c = 31
	}
	g.index++
	out := make([]float64, g.dim)
	const scale = 1.0 / 4294967296.0 // 2^-32
	for d := 0; d < g.dim; d++ {
		g.x[d] ^= g.v[d][c]
		u := float64(g.x[d]) * scale
		if u <= 1e-12 {
			u = 0.5 * scale
		} else if u >= 1.0-1e-12 {
			u = 1.0 - 0.5*scale
		}
		out[d] = u
	}
	return out
}

// invStdNormal computes Acklam's full double-precision rational inverse normal Phi^{-1}(u).
func invStdNormal(u float64) float64 {
	if u <= 1e-15 {
		u = 1e-15
	}
	if u >= 1.0-1e-15 {
		u = 1.0 - 1e-15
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

	if u < pLow {
		q := math.Sqrt(-2.0 * math.Log(u))
		return (((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1.0)
	}
	if u <= pHigh {
		q := u - 0.5
		r := q * q
		return (((((a1*r+a2)*r+a3)*r+a4)*r+a5)*r + a6) * q / (((((b1*r+b2)*r+b3)*r+b4)*r+b5)*r + 1.0)
	}
	q := math.Sqrt(-2.0 * math.Log(1.0-u))
	return -(((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1.0)
}

// PriceEuropeanOptionSobolQMC prices European Call and Put options via Sobol low-discrepancy Quasi-Monte Carlo.
func PriceEuropeanOptionSobolQMC(spot, strike, rate, sigma, maturity float64, numPoints int) (MonteCarloResult, error) {
	if spot <= 0 || strike <= 0 || sigma <= 0 || maturity <= 0 || numPoints <= 0 {
		return MonteCarloResult{}, ErrInvalidSDEParams
	}
	gen, err := NewSobolGenerator(1)
	if err != nil {
		return MonteCarloResult{}, err
	}
	drift := (rate - 0.5*sigma*sigma) * maturity
	volSqrtT := sigma * math.Sqrt(maturity)
	disc := math.Exp(-rate * maturity)

	var sumCall, sumPut float64
	for i := 0; i < numPoints; i++ {
		u := gen.Next()[0]
		z := invStdNormal(u)
		sT := spot * math.Exp(drift+volSqrtT*z)
		sumCall += disc * math.Max(0, sT-strike)
		sumPut += disc * math.Max(0, strike-sT)
	}
	nf := float64(numPoints)
	return MonteCarloResult{
		CallPrice: sumCall / nf,
		PutPrice:  sumPut / nf,
		Paths:     numPoints,
	}, nil
}

// --- Longstaff & Schwartz (2001) Least-Squares Monte Carlo (LSM) for American Options ---

// AmericanLSMResult reports the American option price, European benchmark, and early-exercise premium.
type AmericanLSMResult struct {
	AmericanPrice        float64 `json:"american_price"`
	EuropeanBenchmark    float64 `json:"european_benchmark"`
	EarlyExercisePremium float64 `json:"early_exercise_premium"`
	StandardError        float64 `json:"standard_error"`
	Paths                int     `json:"paths"`
	Steps                int     `json:"steps"`
}

// PriceAmericanOptionLSM prices an American Put (isPut=true) or Call (isPut=false) option via
// Longstaff & Schwartz's (2001) Least-Squares Monte Carlo with weighted Laguerre polynomial basis.
func PriceAmericanOptionLSM(spot, strike, rate, sigma, maturity float64, isPut bool, steps, numPaths int, seed uint64) (AmericanLSMResult, error) {
	if spot <= 0 || strike <= 0 || sigma <= 0 || maturity <= 0 || steps < 2 || numPaths < 16 {
		return AmericanLSMResult{}, ErrInvalidSDEParams
	}
	// Ensure even path count for antithetic variance reduction
	if numPaths%2 != 0 {
		numPaths++
	}
	rng := NewBoxMullerPRNG(seed)
	dt := maturity / float64(steps)
	drift := (rate - 0.5*sigma*sigma) * dt
	vol := sigma * math.Sqrt(dt)
	discStep := math.Exp(-rate * dt)

	paths := make([][]float64, numPaths)
	for i := 0; i < numPaths; i += 2 {
		p1 := make([]float64, steps+1)
		p2 := make([]float64, steps+1)
		p1[0], p2[0] = spot, spot
		for k := 1; k <= steps; k++ {
			z := rng.NextNormal()
			p1[k] = p1[k-1] * math.Exp(drift+vol*z)
			p2[k] = p2[k-1] * math.Exp(drift-vol*z)
		}
		paths[i] = p1
		paths[i+1] = p2
	}

	payoff := func(s float64) float64 {
		if isPut {
			return math.Max(0, strike-s)
		}
		return math.Max(0, s-strike)
	}

	cashflow := make([]float64, numPaths)
	for i := 0; i < numPaths; i++ {
		cashflow[i] = payoff(paths[i][steps])
	}

	// Laguerre basis functions on normalized moneyness x = S / K:
	//   phi_0 = 1, phi_1 = (1 - x), phi_2 = 0.5*(2 - 4x + x^2), phi_3 = (6 - 18x + 9x^2 - x^3)/6
	basis := func(s float64) [4]float64 {
		x := s / strike
		x2 := x * x
		return [4]float64{
			1.0,
			1.0 - x,
			0.5 * (2.0 - 4.0*x + x2),
			(6.0 - 18.0*x + 9.0*x2 - x2*x) / 6.0,
		}
	}

	for step := steps - 1; step >= 1; step-- {
		var itmIdx []int
		for i := 0; i < numPaths; i++ {
			cashflow[i] *= discStep
			if payoff(paths[i][step]) > 0 {
				itmIdx = append(itmIdx, i)
			}
		}
		if len(itmIdx) < 6 {
			continue
		}

		// Fit 4x4 OLS normal equations (X^T X + 1e-9 I) beta = X^T Y on in-the-money paths
		var xtx [4][4]float64
		var xty [4]float64
		for _, idx := range itmIdx {
			b := basis(paths[idx][step])
			y := cashflow[idx]
			for r := 0; r < 4; r++ {
				xty[r] += b[r] * y
				for c := 0; c < 4; c++ {
					xtx[r][c] += b[r] * b[c]
				}
			}
		}
		for r := 0; r < 4; r++ {
			xtx[r][r] += 1e-9
		}
		beta := solve4x4(xtx, xty)

		for _, idx := range itmIdx {
			exNow := payoff(paths[idx][step])
			b := basis(paths[idx][step])
			contVal := beta[0]*b[0] + beta[1]*b[1] + beta[2]*b[2] + beta[3]*b[3]
			if exNow > contVal {
				cashflow[idx] = exNow
			}
		}
	}

	var sum, sumSq float64
	for i := 0; i < numPaths; i++ {
		pv := cashflow[i] * discStep
		sum += pv
		sumSq += pv * pv
	}
	nf := float64(numPaths)
	mean := sum / nf
	// Also check immediate t=0 exercise value
	imm := payoff(spot)
	if imm > mean {
		mean = imm
	}
	variance := math.Max(0, sumSq/nf-mean*mean)

	bs, _ := BlackScholesAnalytical(spot, strike, rate, sigma, maturity)
	euroBench := bs.CallPrice
	if isPut {
		euroBench = bs.PutPrice
	}

	return AmericanLSMResult{
		AmericanPrice:        mean,
		EuropeanBenchmark:    euroBench,
		EarlyExercisePremium: math.Max(0, mean-euroBench),
		StandardError:        math.Sqrt(variance / nf),
		Paths:                numPaths,
		Steps:                steps,
	}, nil
}

func solve4x4(a [4][4]float64, b [4]float64) [4]float64 {
	var aug [4][5]float64
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			aug[i][j] = a[i][j]
		}
		aug[i][4] = b[i]
	}
	for col := 0; col < 4; col++ {
		piv := col
		for r := col + 1; r < 4; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		if math.Abs(div) < 1e-18 {
			continue
		}
		for c := col; c < 5; c++ {
			aug[col][c] /= div
		}
		for r := 0; r < 4; r++ {
			if r == col {
				continue
			}
			f := aug[r][col]
			for c := col; c < 5; c++ {
				aug[r][c] -= f * aug[col][c]
			}
		}
	}
	return [4]float64{aug[0][4], aug[1][4], aug[2][4], aug[3][4]}
}
