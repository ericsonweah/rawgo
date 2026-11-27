package simplex

import (
	"math"
	"testing"
)

func TestCertifySimplexPlacementPresets(t *testing.T) {
	t.Run("certified_simplex_vertex_optimal", func(t *testing.T) {
		spec := PresetSimplexSpec("certified_simplex_vertex_optimal", "prod-4blade-simplex")
		rep, err := CertifySimplexPlacement(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_SIMPLEX_VERTEX_OPTIMAL" || !rep.GateVertexSafe {
			t.Fatalf("expected CERTIFIED_SIMPLEX_VERTEX_OPTIMAL, got %+v", rep)
		}
		if !rep.PrimalFeasibleVerified || !rep.DualOptimalityVerified || !rep.ZeroDualityGapVerified {
			t.Fatalf("expected primal, dual, and strong duality verified: %+v", rep)
		}
		if rep.StrongDualityGap > 1e-8 || rep.MaxComplementarySlacknessErr > 1e-8 {
			t.Fatalf("expected zero duality gap & complementary slackness, got gap=%e cs=%e", rep.StrongDualityGap, rep.MaxComplementarySlacknessErr)
		}
	})

	t.Run("bland_degenerate_vertex_stall_warn", func(t *testing.T) {
		spec := PresetSimplexSpec("bland_degenerate_vertex_stall_warn", "deg-beale-simplex")
		rep, err := CertifySimplexPlacement(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_BLAND_DEGENERACY_STALLS_ELEVATED" || !rep.GateVertexSafe {
			t.Fatalf("expected WARN_BLAND_DEGENERACY_STALLS_ELEVATED, got %+v", rep)
		}
		if !rep.ZeroDualityGapVerified || rep.Status != "OPTIMAL" {
			t.Fatalf("expected finite Bland termination at optimal vertex, got %+v", rep)
		}
	})

	t.Run("farkas_contradictory_quota_breach", func(t *testing.T) {
		spec := PresetSimplexSpec("farkas_contradictory_quota_breach", "contradictory-rack-simplex")
		rep, err := CertifySimplexPlacement(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_FARKAS_INFEASIBLE_OR_UNBOUNDED" || rep.GateVertexSafe {
			t.Fatalf("expected VIOLATED_FARKAS_INFEASIBLE_OR_UNBOUNDED, got %+v", rep)
		}
		if rep.Status != "INFEASIBLE" || !rep.FarkasRayVerified || rep.FarkasWitnessDotB >= 0 {
			t.Fatalf("expected verified Farkas dual ray on infeasible LP, got %+v", rep)
		}
	})

	t.Run("unbounded_extreme_ray_detection", func(t *testing.T) {
		spec := SimplexSpec{
			PlacementName: "unbounded-rebate-lp",
			Preset:        "custom",
			Variables: []VariableSpec{
				{Name: "x1", UnitCostUSD: -5.0, UnboundedUpper: true},
				{Name: "x2", UnitCostUSD: 2.0, UnboundedUpper: true},
			},
			Constraints: []ConstraintSpec{
				{Name: "diff_cap", Sense: "<=", RowCoeffs: []float64{1, -1}, RHS: 4},
			},
			HourlyBudgetCapUSD: 100.0,
		}
		rep, err := CertifySimplexPlacement(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Status != "UNBOUNDED" || !rep.UnboundedRayVerified || rep.GateVertexSafe {
			t.Fatalf("expected UNBOUNDED with verified extreme ray, got %+v", rep)
		}
	})

	t.Run("beale_classic_anti_cycling", func(t *testing.T) {
		// Classical Beale (1955) 7-variable, 3-constraint LP notorious for cycling under Dantzig's steepest-cost rule;
		// Bland's smallest-subscript rule must terminate finitely at p* = -1.25.
		spec := SimplexSpec{
			PlacementName: "beale-1955-anti-cycling",
			Preset:        "custom",
			Variables: []VariableSpec{
				{Name: "x1", UnitCostUSD: -0.75, UnboundedUpper: true},
				{Name: "x2", UnitCostUSD: 20.0, UnboundedUpper: true},
				{Name: "x3", UnitCostUSD: -0.5, UnboundedUpper: true},
				{Name: "x4", UnitCostUSD: 6.0, UnboundedUpper: true},
			},
			Constraints: []ConstraintSpec{
				{Name: "r1", Sense: "<=", RowCoeffs: []float64{0.25, -8.0, -1.0, 9.0}, RHS: 0.0},
				{Name: "r2", Sense: "<=", RowCoeffs: []float64{0.5, -12.0, -0.5, 3.0}, RHS: 0.0},
				{Name: "r3", Sense: "<=", RowCoeffs: []float64{0.0, 0.0, 1.0, 0.0}, RHS: 1.0},
			},
			HourlyBudgetCapUSD: 10.0,
			MaxPivots:          100,
		}
		rep, err := CertifySimplexPlacement(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Status != "OPTIMAL" || math.Abs(rep.PrimalObjectiveUSD-(-1.25)) > 1e-7 {
			t.Fatalf("expected Beale optimal p*=-1.25 without cycling, got p*=%f status=%s", rep.PrimalObjectiveUSD, rep.Status)
		}
	})
}
