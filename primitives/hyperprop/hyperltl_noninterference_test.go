package hyperprop_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/hyperprop"
)

func TestHyperLTL2SafetyNonInterferenceVerifier(t *testing.T) {
	okRep, err := hyperprop.VerifyHyperLTLNonInterference(hyperprop.HyperPropSpec{
		TargetHandlerName: "blinded-tenant-lookup",
		Preset:            "constant_time_blinded_tenant_isolation",
		EnforceConstTime:  true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_2SAFETY_NON_INTERFERENCE" || !okRep.GatePassed || okRep.MinEntropyLeakageBits != 0 {
		t.Fatalf("expected CERTIFIED_2SAFETY_NON_INTERFERENCE with 0 bits leaked, got %+v", okRep)
	}

	timRep, err := hyperprop.VerifyHyperLTLNonInterference(hyperprop.HyperPropSpec{
		TargetHandlerName: "early-exit-hmac-drill",
		Preset:            "early_exit_hmac_timing_side_channel",
		EnforceConstTime:  true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if timRep.Verdict != "VIOLATED_TIMING_SIDE_CHANNEL_HYPERLTL" || timRep.GatePassed || !timRep.ObservationalDeterministic || timRep.MinEntropyLeakageBits != 3.0 {
		t.Fatalf("expected VIOLATED_TIMING_SIDE_CHANNEL_HYPERLTL leaking 3.0 bits, got %+v", timRep)
	}

	orcRep, err := hyperprop.VerifyHyperLTLNonInterference(hyperprop.HyperPropSpec{
		TargetHandlerName: "existence-oracle-drill",
		Preset:            "cross_tenant_existence_error_oracle",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if orcRep.Verdict != "VIOLATED_LOW_OBSERVATIONAL_LEAKAGE" || orcRep.GatePassed || orcRep.ObservationalDeterministic {
		t.Fatalf("expected VIOLATED_LOW_OBSERVATIONAL_LEAKAGE, got %+v", orcRep)
	}
}
