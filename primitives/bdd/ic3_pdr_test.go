package bdd

import "testing"

func TestProveSafetyIC3PDRSafeAndUnsafePipelinedArbiter(t *testing.T) {
	sv := []string{"gnt_a", "gnt_b", "s2_a", "s2_b", "err_sticky"}
	iv := []string{"sel_a"}
	initExpr := "!gnt_a & !gnt_b & !s2_a & !s2_b & !err_sticky"

	safeNext := map[string]string{
		"gnt_a":      "!gnt_a & !gnt_b & sel_a",
		"gnt_b":      "!gnt_a & !gnt_b & !sel_a",
		"s2_a":       "gnt_a",
		"s2_b":       "gnt_b",
		"err_sticky": "err_sticky | (s2_a & s2_b)",
	}
	repSafe, err := ProveSafetyIC3PDR(sv, iv, initExpr, safeNext, "!err_sticky", 24)
	if err != nil {
		t.Fatalf("ProveSafetyIC3PDR safe failed: %v", err)
	}
	if !repSafe.Safe || repSafe.PropertyAloneInductive || !repSafe.InitiationVerified || !repSafe.ConsecutionVerified || !repSafe.SafetyEntailmentVerified {
		t.Fatalf("unexpected safe IC3PDRReport: %+v", repSafe)
	}

	bugNext := map[string]string{
		"gnt_a":      "(!gnt_a & !gnt_b & sel_a) | (gnt_a & sel_a)",
		"gnt_b":      "(!gnt_a & !gnt_b & !sel_a) | (gnt_a & sel_a)",
		"s2_a":       "gnt_a",
		"s2_b":       "gnt_b",
		"err_sticky": "err_sticky | (s2_a & s2_b)",
	}
	repBug, err := ProveSafetyIC3PDR(sv, iv, initExpr, bugNext, "!err_sticky", 24)
	if err != nil {
		t.Fatalf("ProveSafetyIC3PDR buggy failed: %v", err)
	}
	if repBug.Safe || !repBug.CounterexampleVerified || repBug.CounterexampleDepth < 4 {
		t.Fatalf("unexpected buggy IC3PDRReport: %+v", repBug)
	}
}
