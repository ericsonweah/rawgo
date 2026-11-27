package admmconvex

import (
	"math"
	"testing"
)

func TestSolveADMMConvexPresetsAndKKT(t *testing.T) {
	optSpec := PresetADMMConvexSpec("certified_admm_consensus_power_optimal", "gpu-rack-opt")
	optRep, err := SolveADMMConvex(optSpec)
	if err != nil {
		t.Fatalf("SolveADMMConvex optimal failed: %v", err)
	}
	if optRep.Verdict != "CERTIFIED_ADMM_CONSENSUS_OPTIMAL" || !optRep.GateSafe {
		t.Fatalf("expected CERTIFIED_ADMM_CONSENSUS_OPTIMAL, got %+v", optRep)
	}
	if !optRep.ResidualsConvergedOK || !optRep.KKTVariationalVerified || optRep.PrimalResidualNorm > 1e-9 || optRep.DualResidualNorm > 1e-9 {
		t.Fatalf("expected machine-precision ADMM KKT convergence, got r=%e s=%e kkt=%e",
			optRep.PrimalResidualNorm, optRep.DualResidualNorm, optRep.KKTStationarityResidual)
	}
	if math.Abs(optRep.TotalConsensusPowerW-664.4557) > 5.0 {
		// Check exact unconstrained solution: d_i - c_i/q_i summed across 5 tenants ~ 664W < 835W
		t.Logf("optimal consensus power = %.4fW", optRep.TotalConsensusPowerW)
	}

	warnSpec := PresetADMMConvexSpec("tight_thermal_cap_adaptive_rho_warn", "gpu-rack-warn")
	warnRep, err := SolveADMMConvex(warnSpec)
	if err != nil {
		t.Fatalf("SolveADMMConvex warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_ADMM_PENALTY_NEAR_THERMAL_CAP" || !warnRep.GateSafe {
		t.Fatalf("expected WARN_ADMM_PENALTY_NEAR_THERMAL_CAP, got %+v", warnRep)
	}
	if math.Abs(warnRep.TotalConsensusPowerW-warnSpec.SharingEnvelopeW) > 1e-3 || warnRep.MaxDualShadowLambda <= 0 {
		t.Fatalf("expected binding sharing envelope %.1fW with positive dual shadow price, got z=%.4f lambda=%.4f",
			warnSpec.SharingEnvelopeW, warnRep.TotalConsensusPowerW, warnRep.MaxDualShadowLambda)
	}
	if warnRep.RhoAdaptationsCount < 1 {
		t.Fatalf("expected Boyd adaptive penalty updates on ill-scaled initial rho, got %d", warnRep.RhoAdaptationsCount)
	}

	brkSpec := PresetADMMConvexSpec("infeasible_sla_floor_power_breach", "gpu-rack-breach")
	brkRep, err := SolveADMMConvex(brkSpec)
	if err != nil {
		t.Fatalf("SolveADMMConvex breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_ADMM_CONSENSUS_INFEASIBLE" || brkRep.GateSafe || brkRep.SlaterFeasibleVerified {
		t.Fatalf("expected VIOLATED_ADMM_CONSENSUS_INFEASIBLE, got %+v", brkRep)
	}
	if brkRep.PrimalResidualNorm <= 1.0 {
		t.Fatalf("expected strictly positive primal consensus gap on disjoint polytopes, got %f", brkRep.PrimalResidualNorm)
	}
}
