package erasure

import (
	"bytes"
	"errors"
	"testing"
)

func TestGeoDispersedBackupVaultEncodeFaultScrubAndSelfHeal(t *testing.T) {
	vault := NewGeoDispersedBackupVault([]byte("wave16-erasure-vault-test-key"))
	payload := bytes.Repeat([]byte("RawGoCore-Wave16-GeoDispersed-Snapshot-Block|"), 128)

	summary, err := vault.DisperseArchive(GeoVaultEncodeInput{
		ArchiveLabel: "prod-sqlite-wal-snapshot-v20",
		TenantID:     "org_alpha",
		DataShards:   4,
		ParityShards: 2,
		Payload:      payload,
	})
	if err != nil {
		t.Fatalf("DisperseArchive failed: %v", err)
	}
	if summary.TotalShards != 6 || summary.HealthyShards != 6 || summary.QuorumStatus != "OPTIMAL" {
		t.Fatalf("unexpected initial archive summary: %+v", summary)
	}
	if len(summary.Placements) != 6 {
		t.Fatalf("expected 6 regional placements, got %d", len(summary.Placements))
	}

	// Verify sub-quorum indistinguishability (< k shards cannot reconstruct).
	subQuorumOK, err := vault.VerifySubQuorumIndistinguishability(summary.VaultID)
	if err != nil || !subQuorumOK {
		t.Fatalf("expected sub-quorum confidentiality check true, got ok=%v err=%v", subQuorumOK, err)
	}

	// Inject simultaneous faults across 2 independent regions: shard 1 (data bitrot) + shard 4 (parity outage).
	degSummary, scrubRep, err := vault.InjectRegionalFault(summary.VaultID, []int{0}, "bitrot")
	if err != nil {
		t.Fatalf("InjectRegionalFault bitrot failed: %v", err)
	}
	degSummary, scrubRep, err = vault.InjectRegionalFault(summary.VaultID, []int{4}, "outage")
	if err != nil {
		t.Fatalf("InjectRegionalFault outage failed: %v", err)
	}
	if degSummary.QuorumStatus != "DEGRADED_RECOVERABLE" || degSummary.HealthyShards != 4 || !scrubRep.Recoverable {
		t.Fatalf("expected DEGRADED_RECOVERABLE with 4 healthy shards, got summary=%+v scrub=%+v", degSummary, scrubRep)
	}

	// Self-heal via Gauss-Jordan GF(2^8) reconstruction + AONT unseal verification.
	healed, err := vault.ScrubAndSelfHeal(summary.VaultID)
	if err != nil {
		t.Fatalf("ScrubAndSelfHeal failed: %v", err)
	}
	if !healed.VerifiedSHA256 || !bytes.Equal(healed.RecoveredPayload, payload) {
		t.Fatalf("reconstructed payload mismatch; verified=%v len=%d", healed.VerifiedSHA256, len(healed.RecoveredPayload))
	}
	if healed.Summary.QuorumStatus != "OPTIMAL" || healed.Summary.HealthyShards != 6 || healed.Summary.TotalHealsPerformed != 1 {
		t.Fatalf("expected healed OPTIMAL state, got %+v", healed.Summary)
	}

	// Verify losing > m shards (3 shards out of 4+2) fails cleanly with ErrTooManyMissingShards.
	_, _, err = vault.InjectRegionalFault(summary.VaultID, []int{1, 2, 5}, "outage")
	if err != nil {
		t.Fatalf("InjectRegionalFault quorum-loss failed: %v", err)
	}
	_, err = vault.ScrubAndSelfHeal(summary.VaultID)
	if !errors.Is(err, ErrTooManyMissingShards) {
		t.Fatalf("expected ErrTooManyMissingShards when 3 > m=2 shards lost, got %v", err)
	}
}
