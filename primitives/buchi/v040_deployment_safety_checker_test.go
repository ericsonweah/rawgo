package buchi

import (
	"strings"
	"testing"
)

func TestVerifyDeploymentCutoverSafetyPresetsAndLassoCounterexamples(t *testing.T) {
	safeRep, err := VerifyDeploymentCutoverSafety(ReleaseCutoverSpec{
		ReleaseName: "rawxforge-v20-canary",
		Preset:      "safe_fenced_canary",
	})
	if err != nil {
		t.Fatalf("safe_fenced_canary failed: %v", err)
	}
	if !safeRep.AllInvariantsHold || safeRep.GateVerdict != "APPROVED" || safeRep.ViolatedCount != 0 {
		t.Fatalf("expected APPROVED for safe_fenced_canary, got %+v", safeRep)
	}

	cases := []struct {
		preset      string
		wantFormula string
		wantState   string
	}{
		{
			preset:      "unauthenticated_public_route",
			wantFormula: "G !(public_route && !auth_gate)",
			wantState:   "unauthenticated_ingress",
		},
		{
			preset:      "unfenced_dual_leader",
			wantFormula: "G !(old_leader_write && new_leader_write)",
			wantState:   "unfenced_dual_leader",
		},
		{
			preset:      "unbounded_retry_starvation",
			wantFormula: "G(cutover_started -> F(serving_healthy || rolled_back))",
			wantState:   "canary_backoff_loop",
		},
	}

	for _, tc := range cases {
		rep, err := VerifyDeploymentCutoverSafety(ReleaseCutoverSpec{
			ReleaseName: "faulty-" + tc.preset,
			Preset:      tc.preset,
		})
		if err != nil {
			t.Fatalf("preset %s returned unexpected error: %v", tc.preset, err)
		}
		if rep.AllInvariantsHold || rep.GateVerdict != "BLOCKED_COUNTEREXAMPLE" {
			t.Fatalf("preset %s expected BLOCKED_COUNTEREXAMPLE, got %+v", tc.preset, rep)
		}
		if rep.FirstViolatedFormula != tc.wantFormula {
			t.Fatalf("preset %s expected violated formula %q, got %q", tc.preset, tc.wantFormula, rep.FirstViolatedFormula)
		}
		if !strings.Contains(rep.FirstLassoFormatted, tc.wantState) || !strings.HasSuffix(rep.FirstLassoFormatted, "^omega") {
			t.Fatalf("preset %s expected lasso containing %q, got %q", tc.preset, tc.wantState, rep.FirstLassoFormatted)
		}
	}
}
