package zkp

import (
	"errors"
	"testing"
)

func TestSolvencyAndQuotaComplianceZeroKnowledgeAudit(t *testing.T) {
	quotas := []QuotaMetricWitness{
		{MetricName: "servers", SecretUsed: 3, PublicCap: 10},
		{MetricName: "projects", SecretUsed: 4, PublicCap: 15},
		{MetricName: "environments", SecretUsed: 6, PublicCap: 25},
	}
	assets := []int64{250_000, 150_000}     // $4,000.00 in treasury/escrow reserves
	liabilities := []int64{85_000, 110_000} // $1,950.00 in customer credits/prepayments

	bundle, openings, err := ProveSolvencyAndQuotaCompliance("org_fpl", "zk_audit_01", quotas, assets, liabilities, 50_000, 20)
	if err != nil {
		t.Fatalf("ProveSolvencyAndQuotaCompliance failed: %v", err)
	}
	if len(openings) != 2 {
		t.Fatalf("expected 2 customer liability Merkle openings, got %d", len(openings))
	}

	rep, err := VerifySolvencyAndQuotaCompliance(bundle)
	if err != nil || !rep.Verified || !rep.SchnorrAnchorVerified || rep.QuotaMetricsVerified != 3 {
		t.Fatalf("VerifySolvencyAndQuotaCompliance failed: err=%v rep=%+v", err, rep)
	}

	// Verify private Merkle inclusion opening for customer 1
	if err := VerifyCustomerLiabilityInclusion(bundle.SolvencyProof.LiabilityMerkleRoot, openings[1]); err != nil {
		t.Fatalf("VerifyCustomerLiabilityInclusion failed: %v", err)
	}

	// Over-quota witness must be rejected at prove time
	_, _, overErr := ProveSolvencyAndQuotaCompliance("org_fpl", "zk_bad", []QuotaMetricWitness{
		{MetricName: "servers", SecretUsed: 12, PublicCap: 10},
	}, assets, liabilities, 50_000, 20)
	if !errors.Is(overErr, ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", overErr)
	}

	// Tampered public cap on a valid proof must fail verification
	tampered := *bundle
	tamperedQuotas := append([]QuotaHeadroomProof(nil), bundle.QuotaProofs...)
	tamperedQuotas[0].PublicCap = 99
	tampered.QuotaProofs = tamperedQuotas
	if _, err := VerifySolvencyAndQuotaCompliance(&tampered); err == nil {
		t.Fatalf("expected tampered PublicCap proof verification to fail")
	}
}
