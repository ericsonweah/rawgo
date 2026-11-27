package fhe

import (
	"strings"
	"testing"
)

func TestBlindBillingMeteringHomomorphicAggregationAndConservation(t *testing.T) {
	eng := NewBlindBillingEngine(512)
	tariff := &BlindTariffSchedule{
		BasePlatformFeeMinor:   4900,
		PerComputeMinuteMinor:  3,
		PerEgressGBMinor:       11,
		PerTenThousandReqMinor: 5,
	}
	pk, _, err := eng.EnsureTenantKey("org_alpha", 512, tariff, false)
	if err != nil {
		t.Fatalf("EnsureTenantKey: %v", err)
	}

	env1, err := EncryptHostUsageSample(pk, "org_alpha", BlindHostUsagePlaintext{
		HostID:          "srv-iad-1",
		EpochID:         "2026-11-h1",
		ComputeMinutes:  420,
		EgressGB:        18,
		TenThousandReqs: 95,
	})
	if err != nil {
		t.Fatalf("EncryptHostUsageSample 1: %v", err)
	}
	if strings.Contains(env1.EncComputeHex, "420") && len(env1.EncComputeHex) < 64 {
		t.Fatalf("expected full Paillier ciphertext hex, got %s", env1.EncComputeHex)
	}

	env2, err := EncryptHostUsageSample(pk, "org_alpha", BlindHostUsagePlaintext{
		HostID:          "srv-fra-2",
		EpochID:         "2026-11-h2",
		ComputeMinutes:  310,
		EgressGB:        27,
		TenThousandReqs: 140,
	})
	if err != nil {
		t.Fatalf("EncryptHostUsageSample 2: %v", err)
	}

	if _, err := eng.SubmitEncryptedEnvelope(env1); err != nil {
		t.Fatalf("SubmitEncryptedEnvelope 1: %v", err)
	}
	agg, err := eng.SubmitEncryptedEnvelope(env2)
	if err != nil {
		t.Fatalf("SubmitEncryptedEnvelope 2: %v", err)
	}
	if agg.EnvelopesAggregated != 2 || len(agg.HostsContributing) != 2 {
		t.Fatalf("unexpected aggregate metadata: %+v", agg)
	}

	// Tampered envelope digest must be rejected before touching ciphertexts
	tampered := env2
	tampered.HostID = "srv-evil"
	if _, err := eng.SubmitEncryptedEnvelope(tampered); err == nil {
		t.Fatalf("expected tampered envelope rejection")
	}

	settlement, _, err := eng.UnsealAggregateSettlement("org_alpha")
	if err != nil {
		t.Fatalf("UnsealAggregateSettlement: %v", err)
	}
	if !settlement.HomomorphicVerified {
		t.Fatalf("expected HomomorphicVerified=true, got %+v", settlement)
	}
	if settlement.TotalComputeMinutes != 730 || settlement.TotalEgressGB != 45 || settlement.TotalTenThousandReqs != 235 {
		t.Fatalf("unexpected homomorphic counter sums: %+v", settlement)
	}
	wantInvoice := int64(4900 + 730*3 + 45*11 + 235*5)
	if settlement.TotalInvoiceMinor != wantInvoice {
		t.Fatalf("expected TotalInvoiceMinor=%d, got %d", wantInvoice, settlement.TotalInvoiceMinor)
	}
}
