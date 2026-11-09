package sde

import (
	"math"
	"testing"
)

func TestMilsteinStrongConvergenceOrnsteinUhlenbeckAndBlackScholesGreeks(t *testing.T) {
	// 1. Compare Euler-Maruyama vs Milstein strong pathwise accuracy on Geometric Brownian Motion:
	// dS_t = mu * S_t dt + sigma * S_t dW_t, exact S_T = S_0 * exp((mu - 0.5*sigma^2)T + sigma*W_T)
	s0 := 100.0
	mu := 0.08
	sigma := 0.35
	steps := 250
	dt := 1.0 / float64(steps)

	var errEMSum, errMilSum float64
	trials := 100
	for tr := 1; tr <= trials; tr++ {
		dW, err := GenerateBrownianIncrements(steps, dt, uint64(tr)*4099)
		if err != nil {
			t.Fatalf("GenerateBrownianIncrements failed: %v", err)
		}
		var wT float64
		for _, dw := range dW {
			wT += dw
		}
		exactST := s0 * math.Exp((mu-0.5*sigma*sigma)*1.0+sigma*wT)

		emPath, _ := IntegrateEulerMaruyama(s0, dt, dW,
			func(_, x float64) float64 { return mu * x },
			func(_, x float64) float64 { return sigma * x },
		)
		milPath, _ := IntegrateMilstein(s0, dt, dW,
			func(_, x float64) float64 { return mu * x },
			func(_, x float64) float64 { return sigma * x },
			func(_, _ float64) float64 { return sigma },
		)
		errEMSum += math.Abs(emPath[steps] - exactST)
		errMilSum += math.Abs(milPath[steps] - exactST)
	}
	if errMilSum >= errEMSum*0.35 {
		t.Fatalf("expected Milstein strong error (%.4f) << Euler-Maruyama strong error (%.4f)", errMilSum/float64(trials), errEMSum/float64(trials))
	}

	// 2. Ornstein-Uhlenbeck mean reversion & analytical moments
	ou := OrnsteinUhlenbeckParams{Theta: 3.0, Mu: 5.0, Sigma: 0.4}
	mean, variance, err := OrnsteinUhlenbeckMoments(ou, 10.0, 2.0)
	if err != nil {
		t.Fatalf("OrnsteinUhlenbeckMoments failed: %v", err)
	}
	if math.Abs(mean-5.0) > 0.02 || variance <= 0 {
		t.Fatalf("expected OU mean to revert near 5.0, got mean=%.4f var=%.4f", mean, variance)
	}

	// 3. Black-Scholes Analytical Put-Call Parity & Antithetic Monte-Carlo Convergence
	bs, err := BlackScholesAnalytical(100.0, 100.0, 0.05, 0.20, 1.0)
	if err != nil {
		t.Fatalf("BlackScholesAnalytical failed: %v", err)
	}
	// Put-Call Parity: C - P = S - K * exp(-rT)
	lhs := bs.CallPrice - bs.PutPrice
	rhs := 100.0 - 100.0*math.Exp(-0.05)
	if math.Abs(lhs-rhs) > 1e-10 {
		t.Fatalf("Put-Call parity violated: lhs=%.12f rhs=%.12f", lhs, rhs)
	}

	mc, err := BlackScholesMonteCarloAntithetic(100.0, 100.0, 0.05, 0.20, 1.0, 10000, 1337)
	if err != nil {
		t.Fatalf("BlackScholesMonteCarloAntithetic failed: %v", err)
	}
	if math.Abs(mc.CallPrice-bs.CallPrice) > 0.15 || math.Abs(mc.PutPrice-bs.PutPrice) > 0.15 {
		t.Fatalf("Antithetic MC (call=%.4f, put=%.4f) diverged from analytical BS (call=%.4f, put=%.4f)",
			mc.CallPrice, mc.PutPrice, bs.CallPrice, bs.PutPrice)
	}
}
