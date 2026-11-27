package sdfdataflow

import "testing"

func TestSDFDataflowAllRegimes(t *testing.T) {
	repCert, err := AnalyzeSDFDataflow(PresetSDFDataflowSpec("certified_consistent_pass_bounded_buffers", "test-sdf-cert"))
	if err != nil {
		t.Fatalf("certified AnalyzeSDFDataflow failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_SDF_BALANCE_DEADLOCK_FREE" || !repCert.GateHealthy {
		t.Fatalf("expected CERTIFIED_SDF_BALANCE_DEADLOCK_FREE, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.SampleRateConsistent || !repCert.DeadlockFreePASS || !repCert.TokenConservationVerified {
		t.Fatalf("expected balance, PASS, and token conservation verified: %+v", repCert)
	}

	repWarn, err := AnalyzeSDFDataflow(PresetSDFDataflowSpec("high_decimation_ratio_buffer_swell_warn", "test-sdf-warn"))
	if err != nil {
		t.Fatalf("warn AnalyzeSDFDataflow failed: %v", err)
	}
	if repWarn.Verdict != "WARN_HIGH_REPETITION_BUFFER_SWELL" || !repWarn.GateHealthy {
		t.Fatalf("expected WARN_HIGH_REPETITION_BUFFER_SWELL, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}
	if repWarn.MaxRepetitionSkew < 10 || !repWarn.TokenConservationVerified {
		t.Fatalf("expected skew >= 10 and token conservation: %+v", repWarn)
	}

	repBad, err := AnalyzeSDFDataflow(PresetSDFDataflowSpec("inconsistent_or_under_delayed_deadlock_reject", "test-sdf-bad"))
	if err != nil {
		t.Fatalf("deadlock AnalyzeSDFDataflow failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_SDF_DEADLOCK_OR_RATE_MISMATCH" || repBad.GateHealthy {
		t.Fatalf("expected VIOLATED_SDF_DEADLOCK_OR_RATE_MISMATCH & !GateHealthy, got %s", repBad.Verdict)
	}
	if repBad.DeadlockFreePASS {
		t.Fatalf("expected DeadlockFreePASS=false under insufficient feedback credits")
	}
}
