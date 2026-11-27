package frankwolfelp

import "testing"

func TestSolveFrankWolfePortfolioPresets(t *testing.T) {
	okSpec := PresetFrankWolfeLPSpec("certified_frank_wolfe_polytope_optimal", "test-fwl-ok")
	okRep, err := SolveFrankWolfePortfolio(okSpec)
	if err != nil {
		t.Fatalf("SolveFrankWolfePortfolio optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_FRANK_WOLFE_DUALITY_GAP_OPTIMAL" || !okRep.GateFrankWolfeSafe {
		t.Fatalf("expected CERTIFIED_FRANK_WOLFE_DUALITY_GAP_OPTIMAL, got %+v", okRep)
	}
	if !okRep.ProjectionFreeInDomainOK || !okRep.DualityGapConvergedOK || okRep.FrankWolfeDualityGapUSD > 1e-5 {
		t.Fatalf("unexpected Frank-Wolfe duality gap or domain: %+v", okRep)
	}

	warnSpec := PresetFrankWolfeLPSpec("tight_facet_away_steps_budget_warn", "test-fwl-warn")
	warnRep, err := SolveFrankWolfePortfolio(warnSpec)
	if err != nil {
		t.Fatalf("SolveFrankWolfePortfolio warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_BOUNDARY_ZIGZAG_OR_BUDGET_TIGHT" || !warnRep.GateFrankWolfeSafe || warnRep.ActiveBoundFacetsCount < 1 {
		t.Fatalf("expected WARN_BOUNDARY_ZIGZAG_OR_BUDGET_TIGHT with active facet, got %+v", warnRep)
	}

	brkSpec := PresetFrankWolfeLPSpec("surge_tariff_or_infeasible_polytope_breach", "test-fwl-breach")
	brkRep, err := SolveFrankWolfePortfolio(brkSpec)
	if err != nil {
		t.Fatalf("SolveFrankWolfePortfolio breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_POLYTOPE_INFEASIBLE_OR_BUDGET_BREACH" || brkRep.GateFrankWolfeSafe {
		t.Fatalf("expected VIOLATED_POLYTOPE_INFEASIBLE_OR_BUDGET_BREACH, got %+v", brkRep)
	}
}
