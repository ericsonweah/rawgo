package dkg

import (
	"math/big"
	"testing"
)

func TestFeldmanVSSJointDKGAndThresholdSchnorrSigning(t *testing.T) {
	params := DefaultSafePrimeGroup()

	// 1. Feldman VSS dealing & share verification
	secret := big.NewInt(42424242)
	dealing, err := DealFeldmanVSS(params, secret, 3, 5)
	if err != nil {
		t.Fatalf("DealFeldmanVSS failed: %v", err)
	}
	for _, sh := range dealing.Shares {
		if !VerifyFeldmanShare(params, dealing.Commitments, sh) {
			t.Fatalf("VerifyFeldmanShare failed for honest share %d", sh.Index)
		}
	}
	// Tamper with a share and verify detection
	badShare := Share{Index: 1, Value: new(big.Int).Add(dealing.Shares[0].Value, big.NewInt(1))}
	if VerifyFeldmanShare(params, dealing.Commitments, badShare) {
		t.Fatalf("expected tampered share to fail Feldman VSS verification")
	}

	// Reconstruct secret from any 3-of-5 subset (e.g., participants 2, 4, 5)
	recon := ReconstructSecretLagrange(params, []Share{dealing.Shares[1], dealing.Shares[3], dealing.Shares[4]})
	if recon.Cmp(secret) != 0 {
		t.Fatalf("expected reconstructed secret %s, got %s", secret.String(), recon.String())
	}

	// 2. Dealerless Joint-Feldman DKG with 1 Byzantine dealer (node 4 corrupts its dealing)
	res, err := RunJointFeldmanDKG(params, 3, 5, map[int]bool{4: true})
	if err != nil {
		t.Fatalf("RunJointFeldmanDKG failed: %v", err)
	}
	if len(res.DisqualifiedNodes) != 1 || res.DisqualifiedNodes[0] != 4 {
		t.Fatalf("expected dealer 4 to be disqualified, got %v", res.DisqualifiedNodes)
	}
	if len(res.QualifiedDealers) != 4 {
		t.Fatalf("expected 4 qualified dealers, got %d", len(res.QualifiedDealers))
	}

	// Verify every participant's combined share satisfies the joint Feldman commitments
	for _, ps := range res.ParticipantShares {
		if !VerifyFeldmanShare(params, res.JointCommitments, Share{Index: ps.Index, Value: ps.SecretShare}) {
			t.Fatalf("joint Feldman share verification failed for participant %d", ps.Index)
		}
	}

	// Verify Lagrange interpolation in the exponent matches JointPublicKey for two distinct 3-of-5 subsets
	subsetA := []DKGParticipantShare{res.ParticipantShares[0], res.ParticipantShares[2], res.ParticipantShares[4]}
	subsetB := []DKGParticipantShare{res.ParticipantShares[1], res.ParticipantShares[2], res.ParticipantShares[3]}
	pubA := ReconstructPublicKeyInExponent(params, subsetA)
	pubB := ReconstructPublicKeyInExponent(params, subsetB)
	if pubA.Cmp(res.JointPublicKey) != 0 || pubB.Cmp(res.JointPublicKey) != 0 {
		t.Fatalf("Lagrange interpolation in the exponent mismatch")
	}

	// 3. 3-of-5 Threshold Schnorr signature generation and verification
	msg := []byte("RawGo-BFT-Epoch-42-Threshold-Consensus-Block-Commit")
	sig, err := ThresholdSignSchnorr(params, res.JointPublicKey, 3, subsetA, msg)
	if err != nil {
		t.Fatalf("ThresholdSignSchnorr failed: %v", err)
	}
	if !VerifySchnorrSignature(params, res.JointPublicKey, msg, sig) {
		t.Fatalf("VerifySchnorrSignature failed for valid 3-of-5 threshold signature")
	}
	if VerifySchnorrSignature(params, res.JointPublicKey, []byte("tampered-message"), sig) {
		t.Fatalf("expected tampered message to fail Schnorr verification")
	}
}
