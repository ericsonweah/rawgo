package privacy

import (
	"strings"
	"testing"
)

func TestPIIRedactionAndDPPipelineReceipts(t *testing.T) {
	reg := NewPrivacyPipelineRegistry([]byte("test-privacy-hmac-secret-32bytes!"))
	pol := DefaultPIIRedactionPolicy("org_acme")
	pol.KAnonymityMinCohort = 5
	pol.MaxEpsilon = 2.0
	pol.PerReleaseEpsilon = 0.5

	metrics, err := reg.SetPolicy(pol)
	if err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	if !metrics.Enabled || metrics.RemainingEpsilon != 2.0 {
		t.Fatalf("unexpected initial metrics: %+v", metrics)
	}

	raw := `user=alice@example.com ip=203.0.113.42 ssn=123-45-6789 card=4532-0151-1283-0366 Authorization: Bearer sk_live_9876543210abcdef api_key="topsecret999"`

	// 1. Small cohort (< 5) should scrub all 6 PII categories AND suppress the metric for k-anonymity.
	rcptSmall, err := reg.ScrubAndAggregate("org_acme", raw, 42.0, 3)
	if err != nil {
		t.Fatalf("ScrubAndAggregate small cohort failed: %v", err)
	}
	if rcptSmall.TotalRedactions < 6 {
		t.Fatalf("expected >= 6 redactions across categories, got %d (%v) text=%q", rcptSmall.TotalRedactions, rcptSmall.CountsByCategory, rcptSmall.RedactedText)
	}
	for _, leaked := range []string{"alice@example.com", "203.0.113.42", "123-45-6789", "4532-0151-1283-0366", "sk_live_9876543210abcdef", "topsecret999"} {
		if strings.Contains(rcptSmall.RedactedText, leaked) {
			t.Fatalf("PII leaked in redacted text: %q in %q", leaked, rcptSmall.RedactedText)
		}
	}
	if rcptSmall.KAnonymitySatisfied || !rcptSmall.SuppressedMetric {
		t.Fatalf("expected cohort=3 to be k-anonymity suppressed: %+v", rcptSmall)
	}
	if !reg.VerifyReceipt(rcptSmall) {
		t.Fatalf("expected valid HMAC receipt verification")
	}

	// Tamper check
	tampered := rcptSmall
	tampered.TotalRedactions++
	if reg.VerifyReceipt(tampered) {
		t.Fatalf("expected tampered receipt verification to fail")
	}

	// 2. Satisfied cohort (>= 5) should release calibrated DP noisy metric and consume epsilon.
	rcptOK, err := reg.ScrubAndAggregate("org_acme", raw, 100.0, 12)
	if err != nil {
		t.Fatalf("ScrubAndAggregate valid cohort failed: %v", err)
	}
	if !rcptOK.KAnonymitySatisfied || rcptOK.SuppressedMetric || rcptOK.EpsilonConsumed != 0.5 {
		t.Fatalf("expected DP noisy release with epsilon=0.5, got %+v", rcptOK)
	}
	if rcptOK.RemainingEpsilon != 1.5 {
		t.Fatalf("expected remaining epsilon 1.5, got %v", rcptOK.RemainingEpsilon)
	}
}
