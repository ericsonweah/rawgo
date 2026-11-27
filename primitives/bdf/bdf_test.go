package bdf

import (
	"math"
	"testing"
)

func TestGearDahlquistWedgeAndRobertsonStiffKinetics(t *testing.T) {
	audits, orderOK, wedgeOK := AuditDahlquistStability()
	if !orderOK || !wedgeOK {
		t.Fatalf("expected Gear order conditions and Dahlquist A(alpha) wedge verified, got orderOK=%v wedgeOK=%v audits=%+v",
			orderOK, wedgeOK, audits)
	}

	res, err := Integrate(BuildRobertsonStiffKineticsBenchmark())
	if err != nil {
		t.Fatalf("Robertson stiff kinetics failed: %v", err)
	}
	if !res.GearOrderConditionsVerified || !res.DahlquistWedgeVerified ||
		!res.NonlinearNewtonConvergedVerified || !res.MassOrAnalyticalInvariantVerified {
		t.Fatalf("expected all 4 Robertson BDF certificates true, got %+v", res)
	}
	if res.MaxOrderUsed < 3 {
		t.Fatalf("expected variable-order promotion to at least BDF3 on Robertson, got max_order=%d", res.MaxOrderUsed)
	}
	if res.StepDynamicRange < 1e5 {
		t.Fatalf("expected wide adaptive step dynamic range on Robertson, got %g", res.StepDynamicRange)
	}
	if res.MaxLinearInvariantDrift > 1e-11 {
		t.Fatalf("expected machine-precision mass conservation, got drift=%g", res.MaxLinearInvariantDrift)
	}
}

func TestCurtissHirschfelderExactAndFiniteDiffJacobian(t *testing.T) {
	req := BuildCurtissHirschfelderBenchmark()
	res, err := Integrate(req)
	if err != nil {
		t.Fatalf("Curtiss-Hirschfelder failed: %v", err)
	}
	if !res.MassOrAnalyticalInvariantVerified || res.ExactTerminalLInfError > 1e-6 {
		t.Fatalf("expected tight exact terminal error on Curtiss-Hirschfelder, got err=%g", res.ExactTerminalLInfError)
	}

	// Also verify finite-difference Jacobian path (nil JacobianFunc) on stiff Van der Pol
	vdpReq := BuildStiffVanDerPolBenchmark()
	vdpReq.TEnd = 40.0
	fVDP := func(_ float64, y []float64) []float64 {
		return []float64{y[1], 50.0*(1.0-y[0]*y[0])*y[1] - y[0]}
	}
	fdRes, err := IntegrateFunc(fVDP, nil, vdpReq)
	if err != nil {
		t.Fatalf("Van der Pol finite-difference Jacobian BDF failed: %v", err)
	}
	if !fdRes.NonlinearNewtonConvergedVerified || math.Abs(fdRes.FinalY[0]) > 2.5 {
		t.Fatalf("unexpected Van der Pol final state: %+v", fdRes.FinalY)
	}
}
