package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/dkg"
)

func TestDKGShowcase(t *testing.T) {
	params := dkg.DefaultSafePrimeGroup()
	res, err := dkg.RunJointFeldmanDKG(params, 3, 5, nil)
	if err != nil {
		t.Fatalf("RunJointFeldmanDKG failed: %v", err)
	}
	sig, err := dkg.ThresholdSignSchnorr(params, res.JointPublicKey, 3, res.ParticipantShares[:3], []byte("showcase"))
	if err != nil {
		t.Fatalf("ThresholdSignSchnorr failed: %v", err)
	}
	if !dkg.VerifySchnorrSignature(params, res.JointPublicKey, []byte("showcase"), sig) {
		t.Fatalf("expected valid threshold Schnorr signature")
	}
}
