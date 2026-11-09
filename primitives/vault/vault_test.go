package vault

import (
	"bytes"
	"testing"
	"time"
)

func TestShamirSecretSharingEnvelopeKMSLeasesAndPedersenCommitments(t *testing.T) {
	// 1. Standalone GF(2^8) Shamir 3-of-5 split & combine
	secret := []byte("rawgo-enclave-master-secret-256b")
	shares, err := SplitSecret(secret, 3, 5)
	if err != nil || len(shares) != 5 {
		t.Fatalf("SplitSecret failed: %v", err)
	}
	reconstructed, err := CombineShares([]Share{shares[4], shares[1], shares[3]})
	if err != nil || !bytes.Equal(reconstructed, secret) {
		t.Fatalf("CombineShares subset [4,1,3] mismatch: got %q want %q (err=%v)", string(reconstructed), string(secret), err)
	}

	// 2. Vault Initialize (3-of-5), Seal, and Threshold Unseal
	v := New()
	unsealShares, err := v.Initialize(3, 5)
	if err != nil {
		t.Fatalf("Vault Initialize failed: %v", err)
	}
	if _, err := v.CreateKey("orders-kek"); err != nil {
		t.Fatalf("CreateKey failed: %v", err)
	}

	v.Seal()
	if !v.IsSealed() {
		t.Fatalf("expected Vault to be sealed")
	}
	if _, _, err := v.SubmitUnsealShare(unsealShares[0]); err != nil {
		t.Fatalf("SubmitUnsealShare 0 failed: %v", err)
	}
	if _, _, err := v.SubmitUnsealShare(unsealShares[2]); err != nil {
		t.Fatalf("SubmitUnsealShare 2 failed: %v", err)
	}
	if v.IsSealed() != true {
		t.Fatalf("expected Vault still sealed after 2 of 3 shares")
	}
	unsealed, rem, err := v.SubmitUnsealShare(unsealShares[4])
	if err != nil || !unsealed || rem != 0 || v.IsSealed() {
		t.Fatalf("expected Vault unsealed on 3rd share: unsealed=%v rem=%d err=%v", unsealed, rem, err)
	}

	// 3. Envelope Encryption & Automated DEK/KEK Key Rotation Epochs
	aad := []byte("tenant:acme|order:9001")
	plaintext := []byte(`{"card_last4":"4242","iban":"DE89370400440532013000"}`)
	envV1, err := v.EncryptEnvelope("orders-kek", plaintext, aad)
	if err != nil || envV1.KeyVersion != 1 {
		t.Fatalf("EncryptEnvelope v1 failed: %+v err=%v", envV1, err)
	}

	rotInfo, err := v.RotateKey("orders-kek")
	if err != nil || rotInfo.LatestVersion != 2 {
		t.Fatalf("RotateKey failed: %+v err=%v", rotInfo, err)
	}

	// Historical v1 envelope still decrypts seamlessly
	decV1, err := v.DecryptEnvelope(envV1, aad)
	if err != nil || !bytes.Equal(decV1, plaintext) {
		t.Fatalf("DecryptEnvelope v1 after rotation failed: %v", err)
	}

	// Rewrap v1 envelope to v2 without exposing plaintext
	envV2, err := v.RewrapEnvelope(envV1)
	if err != nil || envV2.KeyVersion != 2 {
		t.Fatalf("RewrapEnvelope to v2 failed: %+v err=%v", envV2, err)
	}
	decV2, err := v.DecryptEnvelope(envV2, aad)
	if err != nil || !bytes.Equal(decV2, plaintext) {
		t.Fatalf("DecryptEnvelope v2 after rewrap failed: %v", err)
	}

	// 4. Dynamic Short-Lived Leases & Revocation
	if err := v.PutSecret("db/prod-postgres", map[string]string{"user": "app_rw", "password": "s3cr3t-password"}); err != nil {
		t.Fatalf("PutSecret failed: %v", err)
	}
	lease, err := v.IssueSecretLease("db/prod-postgres", "worker-node-1", 50*time.Millisecond, 2)
	if err != nil || lease.Data["lease_ephemeral_token"] == "" {
		t.Fatalf("IssueSecretLease failed: %+v err=%v", lease, err)
	}
	renewed, err := v.RenewLease(lease.LeaseID, 100*time.Millisecond)
	if err != nil || renewed.Renewals != 1 {
		t.Fatalf("RenewLease failed: %+v err=%v", renewed, err)
	}
	if err := v.RevokeLease(lease.LeaseID); err != nil {
		t.Fatalf("RevokeLease failed: %v", err)
	}
	if _, err := v.RenewLease(lease.LeaseID, time.Minute); err == nil {
		t.Fatalf("expected RenewLease on revoked lease to fail")
	}

	// 5. Pedersen Homomorphic Commitments & Zero-Knowledge Equality/Range Proofs
	b1 := []byte("blinding-factor-alpha-001")
	b2 := []byte("blinding-factor-beta-002")
	c1 := CommitValue(420, b1)
	c2 := CommitValue(80, b2)
	if !VerifyCommitment(c1, 420, b1) {
		t.Fatalf("VerifyCommitment c1 failed")
	}
	sumComm, err := AddCommitments(c1, c2)
	if err != nil {
		t.Fatalf("AddCommitments failed: %v", err)
	}
	sumBlind := AddBlindings(b1, b2)
	if !VerifyCommitment(sumComm, 500, sumBlind) {
		t.Fatalf("homomorphic Pedersen commitment verification failed for 420 + 80 = 500")
	}

	eqProof := ProveCommitmentEquality(777, b1, b2)
	if !VerifyCommitmentEquality(eqProof) {
		t.Fatalf("VerifyCommitmentEquality failed for valid NIZK equality proof")
	}

	rangeProof, err := ProveRangeCommitment(250, 100, 500, b1)
	if err != nil || !VerifyRangeCommitment(rangeProof, 100, 500) {
		t.Fatalf("ProveRangeCommitment / VerifyRangeCommitment failed: err=%v", err)
	}
	if _, err := ProveRangeCommitment(999, 100, 500, b1); err == nil {
		t.Fatalf("expected ProveRangeCommitment to reject out-of-range value")
	}

	// 6. Verify Tamper-Evident Audit Chain
	if !v.VerifyAuditChain() || len(v.AuditLog()) < 6 {
		t.Fatalf("expected valid hash-chained audit trail, got len=%d valid=%v", len(v.AuditLog()), v.VerifyAuditChain())
	}
}
