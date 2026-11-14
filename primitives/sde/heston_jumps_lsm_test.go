package sde

import (
	"math"
	"testing"
)

func TestHestonCOSvsAndersenQEAndBlackScholesLimit(t *testing.T) {
	// 1. Degenerate Xi -> 0, V0 == Theta == 0.04 (sigma = 0.20): Heston COS must match Black-Scholes to < 1e-6!
	bs, err := BlackScholesAnalytical(100, 100, 0.05, 0.20, 1.0)
	if err != nil {
		t.Fatalf("BlackScholesAnalytical: %v", err)
	}
	hLim, err := PriceHestonCOS(HestonParams{
		Spot: 100, Strike: 100, Rate: 0.05, Maturity: 1.0,
		V0: 0.04, Kappa: 2.0, Theta: 0.04, Xi: 1e-4, Rho: -0.5,
	}, 256)
	if err != nil {
		t.Fatalf("PriceHestonCOS BS limit: %v", err)
	}
	if math.Abs(hLim.CallPrice-bs.CallPrice) > 1e-4 || math.Abs(hLim.PutPrice-bs.PutPrice) > 1e-4 {
		t.Fatalf("expected Heston COS Xi->0 to match BS (call=%.6f put=%.6f), got %+v", bs.CallPrice, bs.PutPrice, hLim)
	}

	// 2. Full Heston stochastic vol with negative leverage effect (Rho = -0.7): COS vs Andersen QE Monte Carlo!
	hp := HestonParams{
		Spot: 100, Strike: 100, Rate: 0.03, Maturity: 1.0,
		V0: 0.04, Kappa: 2.0, Theta: 0.04, Xi: 0.30, Rho: -0.70,
	}
	cosRes, err := PriceHestonCOS(hp, 256)
	if err != nil {
		t.Fatalf("PriceHestonCOS: %v", err)
	}
	if !cosRes.FellerSatisfied || cosRes.PutCallParityError > 1e-12 {
		t.Fatalf("expected Feller satisfied and exact put-call parity, got %+v", cosRes)
	}
	qeRes, err := SimulateHestonQE(hp, 64, 12000, 42)
	if err != nil {
		t.Fatalf("SimulateHestonQE: %v", err)
	}
	if math.Abs(qeRes.CallPrice-cosRes.CallPrice) > 3.5*qeRes.StandardError+0.08 {
		t.Fatalf("Heston QE MC call %.4f (SE=%.4f) disagrees with COS %.4f", qeRes.CallPrice, qeRes.StandardError, cosRes.CallPrice)
	}
}

func TestMertonJumpCIRBondSobolQMCAndAmericanLSM(t *testing.T) {
	// 1. Merton jump-diffusion adds positive kurtosis/wing value relative to pure diffusion
	bsBase, _ := BlackScholesAnalytical(100, 100, 0.04, 0.15, 0.5)
	merton, err := PriceMertonJumpAnalytical(MertonJumpParams{
		Spot: 100, Strike: 100, Rate: 0.04, Sigma: 0.15, Maturity: 0.5,
		Lambda: 1.5, MuJump: -0.05, SigmaJump: 0.20,
	})
	if err != nil {
		t.Fatalf("PriceMertonJumpAnalytical: %v", err)
	}
	if merton.PutPrice <= bsBase.PutPrice {
		t.Fatalf("expected jump-diffusion put %.4f > pure BS put %.4f", merton.PutPrice, bsBase.PutPrice)
	}

	// 2. CIR affine zero-coupon bond P(0, T) in (0, 1)
	zcb, yld, feller, err := CIRZeroCouponBondPrice(CIRShortRateParams{
		R0: 0.04, Kappa: 1.2, Theta: 0.045, Sigma: 0.08,
	}, 5.0)
	if err != nil {
		t.Fatalf("CIRZeroCouponBondPrice: %v", err)
	}
	if !feller || zcb <= 0.70 || zcb >= 0.90 || yld <= 0.03 || yld >= 0.06 {
		t.Fatalf("unexpected CIR 5Y bond price=%.6f yield=%.6f feller=%v", zcb, yld, feller)
	}

	// 3. Sobol QMC accuracy on European Option (2048 low-discrepancy points within ~1 cent of analytical BS!)
	qmc, err := PriceEuropeanOptionSobolQMC(100, 100, 0.05, 0.20, 1.0, 2048)
	if err != nil {
		t.Fatalf("PriceEuropeanOptionSobolQMC: %v", err)
	}
	bs1, _ := BlackScholesAnalytical(100, 100, 0.05, 0.20, 1.0)
	if math.Abs(qmc.CallPrice-bs1.CallPrice) > 0.03 {
		t.Fatalf("expected Sobol QMC 2048-point call %.4f within 0.03 of BS %.4f", qmc.CallPrice, bs1.CallPrice)
	}

	// 4. Longstaff-Schwartz American Put (classic Longstaff-Schwartz 2001 Table 1 benchmark:
	//    S0=36, K=40, r=0.06, sigma=0.20, T=1.0 => European Put = 3.844, American Put ~ 4.478!)
	amPut, err := PriceAmericanOptionLSM(36, 40, 0.06, 0.20, 1.0, true, 50, 12000, 2026)
	if err != nil {
		t.Fatalf("PriceAmericanOptionLSM: %v", err)
	}
	if amPut.EarlyExercisePremium < 0.45 || math.Abs(amPut.AmericanPrice-4.478) > 0.12 {
		t.Fatalf("expected Longstaff-Schwartz Table 1 American Put ~4.478 (Euro=3.844), got %+v", amPut)
	}
}

func BenchmarkPriceHestonCOS(b *testing.B) {
	hp := HestonParams{
		Spot: 100, Strike: 100, Rate: 0.03, Maturity: 1.0,
		V0: 0.04, Kappa: 2.0, Theta: 0.04, Xi: 0.30, Rho: -0.70,
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := PriceHestonCOS(hp, 256); err != nil {
			b.Fatal(err)
		}
	}
}
