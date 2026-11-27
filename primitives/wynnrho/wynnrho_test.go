package wynnrho_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/wynnrho"
)

func TestWynnRho560thMilestoneConvergenceAndPresets(t *testing.T) {
	if wynnrho.PrimitiveOrdinal != 560 {
		t.Fatalf("expected 560th Milestone PrimitiveOrdinal=560, got %d", wynnrho.PrimitiveOrdinal)
	}

	// Verify massive acceleration on Basel sum_{k=1}^{18} 1/k^2 -> pi^2 / 6
	sums := make([]float64, 18)
	var acc float64
	for k := 1; k <= 18; k++ {
		acc += 1.0 / float64(k*k)
		sums[k-1] = acc
	}
	exact := math.Pi * math.Pi / 6.0
	est, col2m, nodes, err := wynnrho.AccelerateWynnRho(sums, nil)
	if err != nil {
		t.Fatalf("AccelerateWynnRho failed: %v", err)
	}
	rawErr := math.Abs(sums[len(sums)-1] - exact)
	rhoErr := math.Abs(est - exact)
	if col2m%2 != 0 || col2m == 0 || nodes <= len(sums) || rhoErr > 1e-10 || rawErr/rhoErr < 1e7 {
		t.Fatalf("expected >10^7x acceleration on Basel zeta(2), got est=%.15f exact=%.15f rhoErr=%e rawErr=%e col=%d",
			est, exact, rhoErr, rawErr, col2m)
	}

	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"wynn_rho_milestone_560_equilibrium", "PASS", true},
		{"warn_wynn_rho_cap_margin", "WARN_WYNNRHO_BUDGET_MARGIN", true},
		{"overcap_wynn_rho_breach", "BLOCK_WYNNRHO_CAP_BREACH", false},
	} {
		rep, err := wynnrho.SolveWynnRho(wynnrho.PresetWynnRhoSpec(tc.preset, "test-560th-"+tc.preset))
		if err != nil {
			t.Fatalf("SolveWynnRho(%s): %v", tc.preset, err)
		}
		if !rep.IsMilestone560 || rep.PrimitiveOrdinal != 560 || rep.Verdict != tc.verdict || rep.GateWynnRhoSafe != tc.safe || !rep.RationalThieleExactOK || !rep.RhoOutperformsAitkenOK {
			t.Fatalf("unexpected 560th Milestone preset %s report: %+v", tc.preset, rep)
		}
	}
}
