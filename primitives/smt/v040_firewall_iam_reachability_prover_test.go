package smt

import "testing"

func TestVerifyFirewallAndIAMReachabilityPresetsAndCounterexamples(t *testing.T) {
	safeRep, err := VerifyFirewallAndIAMReachability(PolicyReachabilitySpec{
		PolicyName: "prod-zero-trust",
		Preset:     "zero_trust_hardened",
	})
	if err != nil {
		t.Fatalf("VerifyFirewallAndIAMReachability(safe): %v", err)
	}
	if !safeRep.GatePassed || safeRep.Verdict != "PROVEN_ZERO_LEAKAGE" || safeRep.ProvenCount != 4 {
		t.Fatalf("expected 4/4 PROVEN_ZERO_LEAKAGE, got %+v", safeRep)
	}

	fwLeak, err := VerifyFirewallAndIAMReachability(PolicyReachabilitySpec{
		PolicyName: "misconfigured-ephemeral-fw",
		Preset:     "shadowed_public_db_ingress",
	})
	if err != nil {
		t.Fatalf("VerifyFirewallAndIAMReachability(fwLeak): %v", err)
	}
	if fwLeak.GatePassed || fwLeak.Verdict != "COUNTEREXAMPLE_FOUND" || fwLeak.ViolatedCount == 0 {
		t.Fatalf("expected COUNTEREXAMPLE_FOUND on shadowed DB ingress, got %+v", fwLeak)
	}
	if fwLeak.Theorems[0].Counterexample == nil || fwLeak.Theorems[0].Counterexample.DestPort != 5432 {
		t.Fatalf("expected concrete SAT witness for TCP/5432, got %+v", fwLeak.Theorems[0])
	}

	iamLeak, err := VerifyFirewallAndIAMReachability(PolicyReachabilitySpec{
		PolicyName: "wildcard-iam-bug",
		Preset:     "wildcard_iam_escalation",
	})
	if err != nil {
		t.Fatalf("VerifyFirewallAndIAMReachability(iamLeak): %v", err)
	}
	if iamLeak.GatePassed || iamLeak.Theorems[2].ProvenUnreachable || iamLeak.Theorems[2].Counterexample == nil {
		t.Fatalf("expected IAM escalation counterexample on THM_IAM_NO_ESCALATION, got %+v", iamLeak.Theorems[2])
	}
}
