package prismmdp

import (
	"encoding/json"
	"testing"
)

func TestVerifyPCTLMarkovDecisionProcessPresets(t *testing.T) {
	cert, err := VerifyPCTLMarkovDecisionProcess(PresetMDPSpec("certified_multi_az_quorum_failover_mdp", "mdp-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedPCTLBound || !cert.GateAllowed || !cert.PCTLSatisfied {
		t.Fatalf("expected %s allowed, got %s (diag=%s)", VerdictCertifiedPCTLBound, cert.Verdict, cert.Diagnostic)
	}
	if cert.WorstCasePMaxFail >= 0.010 || cert.WorstCasePMaxFail < cert.BestCasePMinFail {
		t.Fatalf("expected Pmin <= Pmax < 0.010, got pmin=%.5f pmax=%.5f", cert.BestCasePMinFail, cert.WorstCasePMaxFail)
	}
	if _, jErr := json.Marshal(cert); jErr != nil {
		t.Fatalf("json.Marshal(cert): %v", jErr)
	}

	warnRep, err := VerifyPCTLMarkovDecisionProcess(PresetMDPSpec("boundary_adversarial_scheduler_margin", "mdp-warn"))
	if err != nil {
		t.Fatalf("boundary preset failed: %v", err)
	}
	if warnRep.Verdict != VerdictWarnAdversarialMargin || !warnRep.GateAllowed {
		t.Fatalf("expected %s warn-allowed, got %s (pmax=%.5f, diag=%s)",
			VerdictWarnAdversarialMargin, warnRep.Verdict, warnRep.WorstCasePMaxFail, warnRep.Diagnostic)
	}
	if warnRep.WorstCasePMaxFail < 0.010 || warnRep.WorstCasePMaxFail > 0.020 {
		t.Fatalf("expected Pmax in [0.010, 0.020], got %.5f", warnRep.WorstCasePMaxFail)
	}
	if _, jErr := json.Marshal(warnRep); jErr != nil {
		t.Fatalf("json.Marshal(warnRep): %v", jErr)
	}

	viol, err := VerifyPCTLMarkovDecisionProcess(PresetMDPSpec("violated_unhedged_cascading_timeout_mdp", "mdp-viol"))
	if err != nil {
		t.Fatalf("violated preset failed: %v", err)
	}
	if viol.Verdict != VerdictViolatedPCTLReachability || viol.GateAllowed || viol.PCTLSatisfied {
		t.Fatalf("expected %s rejected, got %s (pmax=%.5f, diag=%s)",
			VerdictViolatedPCTLReachability, viol.Verdict, viol.WorstCasePMaxFail, viol.Diagnostic)
	}
	if _, jErr := json.Marshal(viol); jErr != nil {
		t.Fatalf("json.Marshal(viol): %v", jErr)
	}
}
