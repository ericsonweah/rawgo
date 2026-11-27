package fhe

import (
	"testing"
)

func TestPaillierHomomorphicAdditionScalarMulSignedLinearCombinationAndBallots(t *testing.T) {
	kp, err := GenerateKeyPair(512)
	if err != nil {
		t.Fatalf("GenerateKeyPair(512) failed: %v", err)
	}

	c1, err := Encrypt(kp.Public, 12500)
	if err != nil {
		t.Fatalf("Encrypt(12500) failed: %v", err)
	}
	c2, err := Encrypt(kp.Public, -4200)
	if err != nil {
		t.Fatalf("Encrypt(-4200) failed: %v", err)
	}

	// Homomorphic addition of signed integers: 12500 + (-4200) = 8300
	sumCT := AddCiphertexts(kp.Public, c1, c2)
	gotSum, err := Decrypt(kp.Private, sumCT)
	if err != nil || gotSum != 8300 {
		t.Fatalf("expected 8300, got %d (err=%v)", gotSum, err)
	}

	// Homomorphic linear combination: 3 * 12500 + (-2) * (-4200) + 150 = 37500 + 8400 + 150 = 46050
	linCT, err := LinearCombination(kp.Public, []*Ciphertext{c1, c2}, []int64{3, -2}, 150)
	if err != nil {
		t.Fatalf("LinearCombination failed: %v", err)
	}
	rerandCT, err := Rerandomize(kp.Public, linCT)
	if err != nil {
		t.Fatalf("Rerandomize failed: %v", err)
	}
	if rerandCT.Hex() == linCT.Hex() {
		t.Fatalf("expected Rerandomize to produce distinct ciphertext representation")
	}
	gotLin, err := Decrypt(kp.Private, rerandCT)
	if err != nil || gotLin != 46050 {
		t.Fatalf("expected 46050 after LinearCombination + Rerandomize, got %d (err=%v)", gotLin, err)
	}

	// Confidential Binary Voting Tally (choices: 1, 0, 1, 1, 0 -> sum = 3)
	votes := []int64{1, 0, 1, 1, 0}
	var tallyCT *Ciphertext
	for i, v := range votes {
		b, err := EncryptBinaryBallot(kp.Public, "voter-"+string(rune('A'+i)), v)
		if err != nil {
			t.Fatalf("EncryptBinaryBallot failed: %v", err)
		}
		if err := VerifyBinaryBallot(kp.Public, b); err != nil {
			t.Fatalf("VerifyBinaryBallot failed: %v", err)
		}
		if tallyCT == nil {
			tallyCT = b.Ciphertext
		} else {
			tallyCT = AddCiphertexts(kp.Public, tallyCT, b.Ciphertext)
		}
	}
	finalTally, err := Decrypt(kp.Private, tallyCT)
	if err != nil || finalTally != 3 {
		t.Fatalf("expected confidential vote tally = 3, got %d (err=%v)", finalTally, err)
	}
}
