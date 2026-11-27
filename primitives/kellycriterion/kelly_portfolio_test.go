package kellycriterion

import (
	"encoding/json"
	"testing"
)

func TestKellyCriterionAllRegimes(t *testing.T) {
	repCert, err := OptimizeKellyPortfolio(PresetKellyCriterionSpec("certified_doob_supermartingale_fractional_kelly", "test-kly-cert"))
	if err != nil {
		t.Fatalf("certified OptimizeKellyPortfolio failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_KELLY_DOOB_DRAWDOWN_SAFE" || !repCert.GateStable {
		t.Fatalf("expected CERTIFIED_KELLY_DOOB_DRAWDOWN_SAFE, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.DoobSupermartingaleVerified || !repCert.KKTOptimalityVerified {
		t.Fatalf("expected Doob supermartingale & KKT proofs verified: %+v", repCert)
	}

	repWarn, err := OptimizeKellyPortfolio(PresetKellyCriterionSpec("high_volatility_fractional_dampening_warn", "test-kly-warn"))
	if err != nil {
		t.Fatalf("warn OptimizeKellyPortfolio failed: %v", err)
	}
	if repWarn.Verdict != "WARN_DRAWDOWN_CONSTRAINT_DAMPENED_YIELD" || !repWarn.GateStable {
		t.Fatalf("expected WARN_DRAWDOWN_CONSTRAINT_DAMPENED_YIELD, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := OptimizeKellyPortfolio(PresetKellyCriterionSpec("negative_edge_or_ruin_cap_infeasible", "test-kly-bad"))
	if err != nil {
		t.Fatalf("infeasible OptimizeKellyPortfolio failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_KELLY_GROWTH_OR_RUIN_BREACH" || repBad.GateStable {
		t.Fatalf("expected VIOLATED_KELLY_GROWTH_OR_RUIN_BREACH & !GateStable, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*KellyCriterionReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
