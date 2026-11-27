package brezinskitheta

import (
	"math"
	"testing"
)

func TestMilestone600DualKernelAndSubNanodollarAcceleration(t *testing.T) {
	if PrimitiveOrdinal != 600 {
		t.Fatalf("expected PrimitiveOrdinal == 600, got %d", PrimitiveOrdinal)
	}
	if !verifyExactGeometricAndRationalKernels() {
		t.Fatalf("expected exact 1-step annihilation of both geometric S*+c*lambda^n and rational S*+c/(n+1) kernels")
	}

	rep, err := SolveBrezinskiTheta(PresetBrezinskiThetaSpec("brezinski_theta_600th_equilibrium", "test-600th"))
	if err != nil {
		t.Fatalf("SolveBrezinskiTheta error: %v", err)
	}
	if !rep.Milestone600Reached || rep.MilestoneBanner != Milestone600Banner {
		t.Fatalf("expected Milestone600Reached=true, got %+v", rep)
	}
	if !rep.GateBrezinskiThetaSafe || !rep.ExactDualKernelVerified || !rep.TwoDimLozengeOracleOK || !rep.SubMicrodollarPrecisionOK {
		t.Fatalf("expected all Brezinski theta invariants true, got %+v", rep)
	}
	if rep.MaxThetaErrorUSD >= 1e-6 {
		t.Fatalf("expected sub-microdollar error < 1e-6 USD across both alternating & logarithmic Basel series, got %.3e", rep.MaxThetaErrorUSD)
	}
	if rep.LogarithmicBeatsWynnRatio < 1e5 {
		t.Fatalf("expected Brezinski theta to beat Wynn-epsilon by >= 1e5x on logarithmic Basel series, got %.2ex", rep.LogarithmicBeatsWynnRatio)
	}

	wantTotal := 500.0*math.Ln2 + 420.0*(math.Pi*math.Pi/6.0)
	if math.Abs(rep.ProjectedThetaLimitUSD-wantTotal) >= 1e-6 {
		t.Fatalf("ProjectedThetaLimitUSD=%.12f, want %.12f", rep.ProjectedThetaLimitUSD, wantTotal)
	}

	warn, err := SolveBrezinskiTheta(PresetBrezinskiThetaSpec("brezinski_theta_drift_warn", "test-warn"))
	if err != nil || warn.GateBrezinskiThetaSafe || warn.Verdict != "BREZINSKI_THETA_DRIFT_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := SolveBrezinskiTheta(PresetBrezinskiThetaSpec("brezinski_theta_budget_breach", "test-breach"))
	if err != nil || breach.GateBrezinskiThetaSafe || breach.Verdict != "BREZINSKI_THETA_BUDGET_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
