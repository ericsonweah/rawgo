package mpc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExecuteConfidentialCohortSQLAndKAnonymityGate(t *testing.T) {
	tenant := []CohortMemberRecord{
		{MemberID: "alice@acme.example", MetricMinor: 12000, Converted: true},
		{MemberID: "bob@acme.example", MetricMinor: 18500, Converted: true},
		{MemberID: "carol@acme.example", MetricMinor: 9500, Converted: true},
		{MemberID: "dave@acme.example", MetricMinor: 4500, Converted: false},
		{MemberID: "erin@acme.example", MetricMinor: 6000, Converted: false},
	}
	partner := []CohortMemberRecord{
		{MemberID: "ALICE@acme.example", MetricMinor: 3000, Converted: true},
		{MemberID: "bob@acme.example", MetricMinor: 4200, Converted: true},
		{MemberID: "carol@acme.example", MetricMinor: 2800, Converted: false},
		{MemberID: "frank@partner.example", MetricMinor: 9100, Converted: true},
	}

	rep, err := ExecuteConfidentialCohortSQL(ConfidentialCohortQuery{
		TenantCohortLabel:  "enterprise_paid_orgs",
		PartnerCohortLabel: "cloud_marketplace_leads",
		MinKAnonymity:      3,
		TenantRecords:      tenant,
		PartnerRecords:     partner,
	})
	if err != nil {
		t.Fatalf("ExecuteConfidentialCohortSQL: %v", err)
	}
	if rep.Verdict != "VERIFIED_CONFIDENTIAL_JOIN" || !rep.KAnonymitySatisfied || !rep.SPDZMACVerified {
		t.Fatalf("unexpected verdict: %+v", rep)
	}
	if rep.IntersectionCardinality != 3 {
		t.Fatalf("expected intersection cardinality 3, got %d", rep.IntersectionCardinality)
	}
	// 12000 + 18500 + 9500 = 40000; 3000 + 4200 + 2800 = 10000
	if rep.ConfidentialTenantSumMinor != 40000 || rep.ConfidentialPartnerSumMinor != 10000 || rep.CombinedAttributedMinor != 50000 {
		t.Fatalf("unexpected SPDZ sums: %+v", rep)
	}
	if rep.JointConvertedCount != 3 || rep.SPDZCommitmentRootHex == "" {
		t.Fatalf("unexpected converted count or commitment root: %+v", rep)
	}

	// Ensure zero raw identifiers appear anywhere in serialized JSON output!
	rawJSON, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	s := strings.ToLower(string(rawJSON))
	for _, secretID := range []string{"alice@", "bob@", "carol@", "dave@", "erin@", "frank@"} {
		if strings.Contains(s, secretID) {
			t.Fatalf("confidential report leaked raw identifier %q in JSON: %s", secretID, s)
		}
	}

	// Verify k-anonymity suppression when intersection < MinKAnonymity (3 < 4).
	suppressed, err := ExecuteConfidentialCohortSQL(ConfidentialCohortQuery{
		TenantCohortLabel:  "enterprise_paid_orgs",
		PartnerCohortLabel: "cloud_marketplace_leads",
		MinKAnonymity:      4,
		TenantRecords:      tenant,
		PartnerRecords:     partner,
	})
	if err != nil {
		t.Fatalf("ExecuteConfidentialCohortSQL(suppressed): %v", err)
	}
	if suppressed.Verdict != "K_ANONYMITY_SUPPRESSED" || suppressed.KAnonymitySatisfied {
		t.Fatalf("expected K_ANONYMITY_SUPPRESSED, got %+v", suppressed)
	}
	if suppressed.ConfidentialTenantSumMinor != 0 || suppressed.CombinedAttributedMinor != 0 {
		t.Fatalf("suppressed report leaked sums: %+v", suppressed)
	}
}
