package sde

import (
	"errors"
	"math"
)

var (
	// ErrInvalidSDEParams is returned when horizon, steps, or option parameters are non-positive.
	ErrInvalidSDEParams = errors.New("sde: invalid stochastic differential equation or option parameters")
)

// DriftFunc computes mu(t, x) in dX_t = mu(t, X_t)dt + sigma(t, X_t)dW_t.
type DriftFunc func(t, x float64) float64

// DiffusionFunc computes sigma(t, x) in dX_t = mu(t, X_t)dt + sigma(t, X_t)dW_t.
type DiffusionFunc func(t, x float64) float64

// DiffusionDerivFunc computes d(sigma)/dx(t, x) for the Milstein Itô-Taylor correction term.
type DiffusionDerivFunc func(t, x float64) float64

// BoxMullerPRNG generates deterministic standard normal N(0,1) variates via SplitMix64 + Box-Muller.
type BoxMullerPRNG struct {
	state uint64
	hasSpare bool
	spare    float64
}

// NewBoxMullerPRNG creates a deterministic Gaussian PRNG seeded with seed.
func NewBoxMullerPRNG(seed uint64) *BoxMullerPRNG {
	if seed == 0 {
		seed = 0x9e3779b97f4a7c15
	}
	return &BoxMullerPRNG{state: seed}
}

func (r *BoxMullerPRNG) nextUniformOpen() float64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z = z ^ (z >> 31)
	// Map to (0, 1) strictly away from 0
	return (float64(z>>11) + 0.5) / float64(uint64(1)<<53)
}

// NextNormal returns a standard normal N(0, 1) sample.
func (r *BoxMullerPRNG) NextNormal() float64 {
	if r.hasSpare {
		r.hasSpare = false
		return r.spare
	}
	u1 := r.nextUniformOpen()
	u2 := r.nextUniformOpen()
	mag := math.Sqrt(-2.0 * math.Log(u1))
	theta := 2.0 * math.Pi * u2
	r.spare = mag * math.Sin(theta)
	r.hasSpare = true
	return mag * math.Cos(theta)
}

// GenerateBrownianIncrements generates N increments dW_k ~ N(0, dt) for a horizon T = N * dt.
func GenerateBrownianIncrements(steps int, dt float64, seed uint64) ([]float64, error) {
	if steps <= 0 || dt <= 0 {
		return nil, ErrInvalidSDEParams
	}
	rng := NewBoxMullerPRNG(seed)
	sqrtDT := math.Sqrt(dt)
	dW := make([]float64, steps)
	for i := 0; i < steps; i++ {
		dW[i] = rng.NextNormal() * sqrtDT
	}
	return dW, nil
}

// IntegrateEulerMaruyama integrates dX_t = mu(t, X_t)dt + sigma(t, X_t)dW_t over the given
// Brownian increments dW with step dt using the Euler-Maruyama scheme (strong order 0.5).
func IntegrateEulerMaruyama(x0, dt float64, dW []float64, drift DriftFunc, diff DiffusionFunc) ([]float64, error) {
	if dt <= 0 || len(dW) == 0 || drift == nil || diff == nil {
		return nil, ErrInvalidSDEParams
	}
	path := make([]float64, len(dW)+1)
	path[0] = x0
	x := x0
	t := 0.0
	for k, dw := range dW {
		x = x + drift(t, x)*dt + diff(t, x)*dw
		t += dt
		path[k+1] = x
	}
	return path, nil
}

// IntegrateMilstein integrates dX_t = mu(t, X_t)dt + sigma(t, X_t)dW_t using Milstein's
// strong-order-1.0 scheme: X_{k+1} = X_k + mu*dt + sigma*dW + 0.5*sigma*sigma'*((dW)^2 - dt).
func IntegrateMilstein(x0, dt float64, dW []float64, drift DriftFunc, diff DiffusionFunc, diffDeriv DiffusionDerivFunc) ([]float64, error) {
	if dt <= 0 || len(dW) == 0 || drift == nil || diff == nil || diffDeriv == nil {
		return nil, ErrInvalidSDEParams
	}
	path := make([]float64, len(dW)+1)
	path[0] = x0
	x := x0
	t := 0.0
	for k, dw := range dW {
		sig := diff(t, x)
		sigPrime := diffDeriv(t, x)
		itoCorrection := 0.5 * sig * sigPrime * (dw*dw - dt)
		x = x + drift(t, x)*dt + sig*dw + itoCorrection
		t += dt
		path[k+1] = x
	}
	return path, nil
}

// OrnsteinUhlenbeckParams defines dX_t = Theta*(Mu - X_t)dt + Sigma*dW_t.
type OrnsteinUhlenbeckParams struct {
	Theta float64 `json:"theta"`
	Mu    float64 `json:"mu"`
	Sigma float64 `json:"sigma"`
}

// OrnsteinUhlenbeckMoments returns the exact analytical mean E[X_t | X_0 = x0] and variance Var(X_t | X_0 = x0).
func OrnsteinUhlenbeckMoments(p OrnsteinUhlenbeckParams, x0, t float64) (mean, variance float64, err error) {
	if p.Theta <= 0 || p.Sigma < 0 || t < 0 {
		return 0, 0, ErrInvalidSDEParams
	}
	decay := math.Exp(-p.Theta * t)
	mean = p.Mu + (x0-p.Mu)*decay
	variance = (p.Sigma * p.Sigma / (2.0 * p.Theta)) * (1.0 - decay*decay)
	return mean, variance, nil
}

// SimulateOrnsteinUhlenbeck simulates an exact-transition Ornstein-Uhlenbeck path over steps*dt.
func SimulateOrnsteinUhlenbeck(p OrnsteinUhlenbeckParams, x0, dt float64, steps int, seed uint64) ([]float64, error) {
	if p.Theta <= 0 || p.Sigma < 0 || dt <= 0 || steps <= 0 {
		return nil, ErrInvalidSDEParams
	}
	rng := NewBoxMullerPRNG(seed)
	decay := math.Exp(-p.Theta * dt)
	stdStep := math.Sqrt((p.Sigma * p.Sigma / (2.0 * p.Theta)) * (1.0 - decay*decay))
	path := make([]float64, steps+1)
	path[0] = x0
	x := x0
	for k := 1; k <= steps; k++ {
		x = p.Mu + (x-p.Mu)*decay + stdStep*rng.NextNormal()
		path[k] = x
	}
	return path, nil
}

// BlackScholesGreeks contains closed-form European Call/Put prices and first/second-order Greeks.
type BlackScholesGreeks struct {
	CallPrice float64 `json:"call_price"`
	PutPrice  float64 `json:"put_price"`
	CallDelta float64 `json:"call_delta"`
	PutDelta  float64 `json:"put_delta"`
	Gamma     float64 `json:"gamma"`
	Vega      float64 `json:"vega"`
	CallTheta float64 `json:"call_theta"`
	CallRho   float64 `json:"call_rho"`
}

func normCDF(z float64) float64 {
	return 0.5 * math.Erfc(-z/math.Sqrt2)
}

func normPDF(z float64) float64 {
	return math.Exp(-0.5*z*z) / math.Sqrt(2.0*math.Pi)
}

// BlackScholesAnalytical computes exact Black-Scholes-Merton European Call/Put prices and Greeks
// for spot S, strike K, risk-free rate r, volatility sigma, and time to maturity T (years).
func BlackScholesAnalytical(spot, strike, rate, sigma, maturity float64) (BlackScholesGreeks, error) {
	if spot <= 0 || strike <= 0 || sigma <= 0 || maturity <= 0 {
		return BlackScholesGreeks{}, ErrInvalidSDEParams
	}
	sqrtT := math.Sqrt(maturity)
	d1 := (math.Log(spot/strike) + (rate+0.5*sigma*sigma)*maturity) / (sigma * sqrtT)
	d2 := d1 - sigma*sqrtT

	nd1 := normCDF(d1)
	nd2 := normCDF(d2)
	nMinusd1 := normCDF(-d1)
	nMinusd2 := normCDF(-d2)
	pdfd1 := normPDF(d1)
	discK := strike * math.Exp(-rate*maturity)

	call := spot*nd1 - discK*nd2
	put := discK*nMinusd2 - spot*nMinusd1
	gamma := pdfd1 / (spot * sigma * sqrtT)
	vega := spot * pdfd1 * sqrtT
	callTheta := -(spot*pdfd1*sigma)/(2.0*sqrtT) - rate*discK*nd2
	callRho := maturity * discK * nd2

	return BlackScholesGreeks{
		CallPrice: call,
		PutPrice:  put,
		CallDelta: nd1,
		PutDelta:  nd1 - 1.0,
		Gamma:     gamma,
		Vega:      vega,
		CallTheta: callTheta,
		CallRho:   callRho,
	}, nil
}

// MonteCarloResult reports the Antithetic-Variates Monte-Carlo option price and standard error.
type MonteCarloResult struct {
	CallPrice     float64 `json:"call_price"`
	PutPrice      float64 `json:"put_price"`
	StandardError float64 `json:"standard_error"`
	Paths         int     `json:"paths"`
}

// BlackScholesMonteCarloAntithetic prices European Call and Put options using variance-reduced
// Antithetic Variates (+Z, -Z) over numPairs*2 terminal Geometric Brownian Motion paths.
func BlackScholesMonteCarloAntithetic(spot, strike, rate, sigma, maturity float64, numPairs int, seed uint64) (MonteCarloResult, error) {
	if spot <= 0 || strike <= 0 || sigma <= 0 || maturity <= 0 || numPairs <= 0 {
		return MonteCarloResult{}, ErrInvalidSDEParams
	}
	rng := NewBoxMullerPRNG(seed)
	drift := (rate - 0.5*sigma*sigma) * maturity
	volSqrtT := sigma * math.Sqrt(maturity)
	disc := math.Exp(-rate * maturity)

	var sumCall, sumCallSq, sumPut float64
	for i := 0; i < numPairs; i++ {
		z := rng.NextNormal()
		sPlus := spot * math.Exp(drift+volSqrtT*z)
		sMinus := spot * math.Exp(drift-volSqrtT*z)

		callPair := 0.5 * disc * (math.Max(0, sPlus-strike) + math.Max(0, sMinus-strike))
		putPair := 0.5 * disc * (math.Max(0, strike-sPlus) + math.Max(0, strike-sMinus))

		sumCall += callPair
		sumCallSq += callPair * callPair
		sumPut += putPair
	}
	n := float64(numPairs)
	meanCall := sumCall / n
	meanPut := sumPut / n
	variance := math.Max(0, (sumCallSq/n)-(meanCall*meanCall))
	stdErr := math.Sqrt(variance / n)

	return MonteCarloResult{
		CallPrice:     meanCall,
		PutPrice:      meanPut,
		StandardError: stdErr,
		Paths:         numPairs * 2,
	}, nil
}
