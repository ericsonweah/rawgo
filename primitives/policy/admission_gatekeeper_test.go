package policy

import (
	"slices"
	"testing"
)

func TestAdmissionGatekeeperDatalogBundleAndProofs(t *testing.T) {
	gk := NewAdmissionGatekeeper([]byte("gatekeeper-test-hmac-secret-key!"))
	sum, err := gk.InstallBundle("org_acme", Bundle{
		ID:      "bndl_prod_v1",
		Version: "v1.3.0",
		Source:  DefaultProductionGatekeeperSource(),
	})
	if err != nil {
		t.Fatalf("InstallBundle failed: %v", err)
	}
	if sum.RuleCount < 6 || sum.Signature == "" {
		t.Fatalf("unexpected bundle summary: %+v", sum)
	}

	// 1. Production deploy missing PQC signature & Enclave PCR should be rejected with explicit reasons.
	rejected, err := gk.EvaluateAdmission("org_acme", AdmissionWorkloadSpec{
		Subject:            "dev@acme.io",
		Action:             "deploy",
		Resource:           "env:production/payments",
		ActorRole:          "developer",
		EnvironmentKind:    "production",
		HasPQCSignature:    false,
		EnclavePCRVerified: false,
		EgressRestricted:   false,
		PublicCIDRExposed:  true,
	})
	if err != nil {
		t.Fatalf("EvaluateAdmission rejected case failed: %v", err)
	}
	if rejected.Allowed || !rejected.Denied || rejected.Verdict != "rejected" {
		t.Fatalf("expected rejected verdict, got %+v", rejected)
	}
	for _, wantReason := range []string{"production_requires_pqc_signature", "production_requires_enclave_pcr", "public_cidr_requires_egress_guard"} {
		if !slices.Contains(rejected.DenyReasons, wantReason) {
			t.Fatalf("missing expected deny reason %q in %v", wantReason, rejected.DenyReasons)
		}
	}
	if len(rejected.ProofTree) == 0 || !gk.VerifyVerdict(rejected) {
		t.Fatalf("expected non-empty proof tree and valid HMAC receipt: %+v", rejected)
	}

	// 2. Production deploy WITH PQC signature, Enclave PCR verified, and Egress guard should be admitted!
	admitted, err := gk.EvaluateAdmission("org_acme", AdmissionWorkloadSpec{
		Subject:            "admin@acme.io",
		Action:             "deploy",
		Resource:           "env:production/payments",
		ActorRole:          "admin",
		EnvironmentKind:    "production",
		HasPQCSignature:    true,
		EnclavePCRVerified: true,
		EgressRestricted:   true,
		PublicCIDRExposed:  true,
	})
	if err != nil {
		t.Fatalf("EvaluateAdmission admitted case failed: %v", err)
	}
	if !admitted.Allowed || admitted.Denied || admitted.Verdict != "admitted" || !gk.VerifyVerdict(admitted) {
		t.Fatalf("expected admitted verdict with valid HMAC, got %+v", admitted)
	}
}
