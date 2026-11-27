package dkg

import (
	"errors"
	"math/big"
	"reflect"
	"testing"
)

func signWithSubset(t *testing.T, pub *FROSTGroupPublic, signers []FROSTSignerKeyShare, msg []byte) *FROSTSignature {
	t.Helper()
	noncesList := make([]*FROSTSigningNonces, len(signers))
	comms := make([]FROSTCommitment, len(signers))
	for i, s := range signers {
		nonces, comm, err := FROSTRound1Commit(s)
		if err != nil {
			t.Fatalf("FROSTRound1Commit(signer %d) failed: %v", s.ID, err)
		}
		noncesList[i] = nonces
		comms[i] = comm
	}

	shares := make([]FROSTSignatureShare, len(signers))
	for i, s := range signers {
		sh, err := FROSTRound2SignShare(s, noncesList[i], msg, comms, pub.GroupPublicKey, pub.Threshold)
		if err != nil {
			t.Fatalf("FROSTRound2SignShare(signer %d) failed: %v", s.ID, err)
		}
		shares[i] = sh
	}

	sig, cheaters, err := FROSTAggregate(pub, msg, comms, shares)
	if err != nil {
		t.Fatalf("FROSTAggregate failed unexpectedly (cheaters=%v): %v", cheaters, err)
	}
	if len(cheaters) != 0 {
		t.Fatalf("expected zero cheaters, got %v", cheaters)
	}
	return sig
}

func TestFROSTKeyGenRogueKeyDefenseThresholdSignIdentifiableAbortAndRefresh(t *testing.T) {
	// 1. Run (3, 5) Pedersen + Feldman Verifiable FROST KeyGen over NIST P-256
	kg, err := RunFROSTKeyGen(3, 5)
	if err != nil {
		t.Fatalf("RunFROSTKeyGen(3, 5) failed: %v", err)
	}
	if !kg.GroupPublic.GroupPublicKey.IsValidP256() {
		t.Fatalf("expected valid non-identity P-256 group public key")
	}

	// Verify Lagrange interpolation in the exponent matches Y for distinct subsets
	order := p256Order()
	for _, subsetIDs := range [][]int{{1, 3, 5}, {2, 4, 5}, {1, 2, 3, 4}} {
		acc := ECPoint{}
		for _, id := range subsetIDs {
			lam := LagrangeCoefficient(id, subsetIDs, order)
			yi := kg.GroupPublic.VerificationShares[id]
			acc = p256Add(acc, p256ScalarMult(yi, lam))
		}
		if !acc.Equal(kg.GroupPublic.GroupPublicKey) {
			t.Fatalf("Lagrange P-256 verification share interpolation mismatch for subset %v", subsetIDs)
		}
	}

	// 2. Rogue-Key Attack Defense via Schnorr Proof-of-Knowledge on a_{i,0}
	r1 := make([]FROSTKeyGenRound1Package, 3)
	dealerShares := make([][]FROSTKeyGenSecretShare, 3)
	for j := 0; j < 3; j++ {
		pkg, sh, err := GenerateFROSTDealerArtifacts(j+1, 2, 3)
		if err != nil {
			t.Fatalf("GenerateFROSTDealerArtifacts failed: %v", err)
		}
		r1[j] = pkg
		dealerShares[j] = sh
	}
	// Attacker (Participant 2) attempts rogue-key cancellation: C'_{2,0} = attackerScalar*G - C_{1,0}
	negC1Y := new(big.Int).Sub(
		p256ScalarBaseMult(big.NewInt(1)).X, // dummy init
		big.NewInt(0),
	)
	_ = negC1Y
	c1Neg := ECPoint{
		X: new(big.Int).Set(r1[0].FeldmanCommitments[0].X),
		Y: new(big.Int).Sub(p256ScalarBaseMult(big.NewInt(1)).Y, r1[0].FeldmanCommitments[0].Y),
	}
	// Properly negate C_{1,0} over F_p: -P = (X, p - Y)
	fieldP := FROSTPedersenGeneratorH() // trigger curve init
	_ = fieldP
	attackerTarget := p256ScalarBaseMult(big.NewInt(99999))
	c1NegProper := ECPoint{
		X: new(big.Int).Set(r1[0].FeldmanCommitments[0].X),
		Y: new(big.Int).Sub(new(big.Int).SetBytes([]byte{
			0xff, 0xff, 0xff, 0xff, 0x00, 0x00, 0x00, 0x01,
			0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
			0x00, 0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0xff,
			0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
		}), r1[0].FeldmanCommitments[0].Y),
	}
	rogueC20 := p256Add(attackerTarget, c1NegProper)
	rogueR1 := make([]FROSTKeyGenRound1Package, 3)
	copy(rogueR1, r1)
	rogueFeldman := append([]ECPoint(nil), r1[1].FeldmanCommitments...)
	rogueFeldman[0] = rogueC20
	rogueR1[1].FeldmanCommitments = rogueFeldman

	if VerifyFROSTSchnorrPoK(2, rogueC20, rogueR1[1].ProofOfKnowledge) {
		t.Fatalf("expected rogue-key C_{2,0} without discrete-log knowledge to fail Schnorr PoK")
	}
	if _, err := CombineFROSTKeyGenPackages(2, 3, rogueR1, dealerShares); !errors.Is(err, ErrFROSTInvalidPoK) {
		t.Fatalf("expected ErrFROSTInvalidPoK on rogue-key attack, got %v", err)
	}
	_ = c1Neg

	// Also verify tampered Pedersen blinding / secret share is rejected
	badShares := make([][]FROSTKeyGenSecretShare, 3)
	for j := range dealerShares {
		badShares[j] = append([]FROSTKeyGenSecretShare(nil), dealerShares[j]...)
	}
	badShares[2][0].BlindingEval = new(big.Int).Add(badShares[2][0].BlindingEval, big.NewInt(1))
	if _, err := CombineFROSTKeyGenPackages(2, 3, r1, badShares); !errors.Is(err, ErrFROSTInvalidVSSShare) {
		t.Fatalf("expected ErrFROSTInvalidVSSShare on tampered Pedersen share, got %v", err)
	}

	// 3. RFC 9591 Two-Round FROST Threshold Signing across multiple signer subsets
	msg := []byte("RawGo-Grand-Unification-II:CustodyTransfer:$250000000:ISO20022-pacs.008")
	subset135 := []FROSTSignerKeyShare{kg.SignerShares[0], kg.SignerShares[2], kg.SignerShares[4]}
	sig1 := signWithSubset(t, kg.GroupPublic, subset135, msg)
	if !FROSTVerify(kg.GroupPublic.GroupPublicKey, msg, sig1) {
		t.Fatalf("FROSTVerify failed for honest 3-of-5 signature (signers 1,3,5)")
	}

	subset1234 := []FROSTSignerKeyShare{kg.SignerShares[0], kg.SignerShares[1], kg.SignerShares[2], kg.SignerShares[3]}
	sig2 := signWithSubset(t, kg.GroupPublic, subset1234, msg)
	if !FROSTVerify(kg.GroupPublic.GroupPublicKey, msg, sig2) {
		t.Fatalf("FROSTVerify failed for honest 4-of-5 signature (signers 1,2,3,4)")
	}
	if FROSTVerify(kg.GroupPublic.GroupPublicKey, []byte("tampered-payload"), sig1) {
		t.Fatalf("expected tampered message to fail FROSTVerify")
	}
	// Signature malleability check: z + n must be rejected
	malleated := &FROSTSignature{R: sig1.R, Z: new(big.Int).Add(sig1.Z, order)}
	if FROSTVerify(kg.GroupPublic.GroupPublicKey, msg, malleated) {
		t.Fatalf("expected non-canonical scalar z >= n to fail FROSTVerify")
	}

	// Single-use nonce enforcement check
	nOnce, cOnce, err := FROSTRound1Commit(kg.SignerShares[0])
	if err != nil {
		t.Fatalf("FROSTRound1Commit failed: %v", err)
	}
	_, n2, _ := FROSTRound1Commit(kg.SignerShares[1])
	_, n3, _ := FROSTRound1Commit(kg.SignerShares[2])
	commsOnce := []FROSTCommitment{cOnce, n2, n3}
	if _, err := FROSTRound2SignShare(kg.SignerShares[0], nOnce, msg, commsOnce, kg.GroupPublic.GroupPublicKey, 3); err != nil {
		t.Fatalf("first FROSTRound2SignShare failed: %v", err)
	}
	if _, err := FROSTRound2SignShare(kg.SignerShares[0], nOnce, []byte("second-msg"), commsOnce, kg.GroupPublic.GroupPublicKey, 3); !errors.Is(err, ErrFROSTNonceReused) {
		t.Fatalf("expected ErrFROSTNonceReused on second Round-2 sign with same nonces, got %v", err)
	}

	// 4. Identifiable Abort: Signers {1, 2, 4, 5} participate; Signers 2 and 5 inject corrupted shares
	signers4 := []FROSTSignerKeyShare{kg.SignerShares[0], kg.SignerShares[1], kg.SignerShares[3], kg.SignerShares[4]}
	nonces4 := make([]*FROSTSigningNonces, 4)
	comms4 := make([]FROSTCommitment, 4)
	for i, s := range signers4 {
		nonces4[i], comms4[i], err = FROSTRound1Commit(s)
		if err != nil {
			t.Fatalf("Round1Commit failed: %v", err)
		}
	}
	shares4 := make([]FROSTSignatureShare, 4)
	for i, s := range signers4 {
		shares4[i], err = FROSTRound2SignShare(s, nonces4[i], msg, comms4, kg.GroupPublic.GroupPublicKey, 3)
		if err != nil {
			t.Fatalf("Round2SignShare failed: %v", err)
		}
	}
	// Corrupt signer ID 2 (index 1) and signer ID 5 (index 3)
	shares4[1].Z = new(big.Int).Add(shares4[1].Z, big.NewInt(7))
	shares4[1].Z.Mod(shares4[1].Z, order)
	shares4[3].Z = new(big.Int).Sub(shares4[3].Z, big.NewInt(13))
	shares4[3].Z.Mod(shares4[3].Z, order)

	badSig, cheaters, abortErr := FROSTAggregate(kg.GroupPublic, msg, comms4, shares4)
	if badSig != nil || !errors.Is(abortErr, ErrFROSTIdentifiableAbort) {
		t.Fatalf("expected ErrFROSTIdentifiableAbort, got sig=%v err=%v", badSig, abortErr)
	}
	expectedCheaters := []int{2, 5}
	if !reflect.DeepEqual(cheaters, expectedCheaters) {
		t.Fatalf("expected exact CheaterIDs %v, got %v", expectedCheaters, cheaters)
	}

	// 5. Proactive Share Refresh (f_j(0) = 0): rotates all s_i & Y_i while keeping Y 100% unchanged!
	refreshed, err := FROSTRefreshShares(kg)
	if err != nil {
		t.Fatalf("FROSTRefreshShares failed: %v", err)
	}
	if !refreshed.GroupPublic.GroupPublicKey.Equal(kg.GroupPublic.GroupPublicKey) {
		t.Fatalf("expected group public key Y to remain 100%% unchanged across proactive share refresh")
	}
	for i := 0; i < 5; i++ {
		if refreshed.SignerShares[i].SecretShare.Cmp(kg.SignerShares[i].SecretShare) == 0 {
			t.Fatalf("expected custodian %d secret share to rotate during refresh", i+1)
		}
		if refreshed.SignerShares[i].VerificationShare.Equal(kg.SignerShares[i].VerificationShare) {
			t.Fatalf("expected custodian %d verification share Y_i to rotate during refresh", i+1)
		}
	}

	// Refreshed shares produce valid signatures verifiable under original unchanged GroupPublicKey Y!
	msgEpoch2 := []byte("RawGo-Custody-Epoch-2:Post-Refresh-Authorization")
	refreshedSubset := []FROSTSignerKeyShare{refreshed.SignerShares[1], refreshed.SignerShares[2], refreshed.SignerShares[4]}
	sigRefreshed := signWithSubset(t, refreshed.GroupPublic, refreshedSubset, msgEpoch2)
	if !FROSTVerify(kg.GroupPublic.GroupPublicKey, msgEpoch2, sigRefreshed) {
		t.Fatalf("refreshed threshold signature failed verification against original unchanged group public key Y")
	}

	// Mixing 2 leaked old Epoch-1 shares (IDs 1, 2) with 1 honest Epoch-2 share (ID 3) MUST fail!
	mixedSigners := []FROSTSignerKeyShare{kg.SignerShares[0], kg.SignerShares[1], refreshed.SignerShares[2]}
	mNonces := make([]*FROSTSigningNonces, 3)
	mComms := make([]FROSTCommitment, 3)
	for i, s := range mixedSigners {
		mNonces[i], mComms[i], err = FROSTRound1Commit(s)
		if err != nil {
			t.Fatalf("Round1Commit failed: %v", err)
		}
	}
	mShares := make([]FROSTSignatureShare, 3)
	for i, s := range mixedSigners {
		mShares[i], err = FROSTRound2SignShare(s, mNonces[i], msgEpoch2, mComms, refreshed.GroupPublic.GroupPublicKey, 3)
		if err != nil {
			t.Fatalf("Round2SignShare failed: %v", err)
		}
	}
	_, mixedCheaters, mixedErr := FROSTAggregate(refreshed.GroupPublic, msgEpoch2, mComms, mShares)
	if !errors.Is(mixedErr, ErrFROSTIdentifiableAbort) || !reflect.DeepEqual(mixedCheaters, []int{1, 2}) {
		t.Fatalf("expected stale leaked Epoch-1 shares [1, 2] to be caught by identifiable abort, got cheaters=%v err=%v", mixedCheaters, mixedErr)
	}
	// Even if an attacker bypassed coordinator checks and summed z_i directly, FROSTVerify against Y MUST reject!
	rawZ := big.NewInt(0)
	for _, sh := range mShares {
		rawZ.Add(rawZ, sh.Z)
		rawZ.Mod(rawZ, order)
	}
	_, _, _, rMixed, _, _ := computeFROSTSessionValues(kg.GroupPublic.GroupPublicKey, msgEpoch2, mComms)
	if FROSTVerify(kg.GroupPublic.GroupPublicKey, msgEpoch2, &FROSTSignature{R: rMixed, Z: rawZ}) {
		t.Fatalf("expected forged cross-epoch mixed signature to fail FROSTVerify")
	}
}

func BenchmarkFROSTKeyGen3of5(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := RunFROSTKeyGen(3, 5); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFROSTSignAndAggregate3of5(b *testing.B) {
	kg, err := RunFROSTKeyGen(3, 5)
	if err != nil {
		b.Fatal(err)
	}
	signers := []FROSTSignerKeyShare{kg.SignerShares[0], kg.SignerShares[2], kg.SignerShares[4]}
	msg := []byte("benchmark-frost-rfc9591-threshold-custody-payload")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var nonces [3]*FROSTSigningNonces
		var comms [3]FROSTCommitment
		for j := 0; j < 3; j++ {
			nonces[j], comms[j], err = FROSTRound1Commit(signers[j])
			if err != nil {
				b.Fatal(err)
			}
		}
		var shares [3]FROSTSignatureShare
		for j := 0; j < 3; j++ {
			shares[j], err = FROSTRound2SignShare(signers[j], nonces[j], msg, comms[:], kg.GroupPublic.GroupPublicKey, 3)
			if err != nil {
				b.Fatal(err)
			}
		}
		if _, _, err := FROSTAggregate(kg.GroupPublic, msg, comms[:], shares[:]); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFROSTVerify(b *testing.B) {
	kg, err := RunFROSTKeyGen(3, 5)
	if err != nil {
		b.Fatal(err)
	}
	msg := []byte("benchmark-frost-verify")
	signers := []FROSTSignerKeyShare{kg.SignerShares[0], kg.SignerShares[1], kg.SignerShares[2]}
	var nonces [3]*FROSTSigningNonces
	var comms [3]FROSTCommitment
	var shares [3]FROSTSignatureShare
	for j := 0; j < 3; j++ {
		nonces[j], comms[j], _ = FROSTRound1Commit(signers[j])
	}
	for j := 0; j < 3; j++ {
		shares[j], _ = FROSTRound2SignShare(signers[j], nonces[j], msg, comms[:], kg.GroupPublic.GroupPublicKey, 3)
	}
	sig, _, err := FROSTAggregate(kg.GroupPublic, msg, comms[:], shares[:])
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !FROSTVerify(kg.GroupPublic.GroupPublicKey, msg, sig) {
			b.Fatal("FROSTVerify failed")
		}
	}
}

func BenchmarkFROSTRefreshShares3of5(b *testing.B) {
	kg, err := RunFROSTKeyGen(3, 5)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		kg, err = FROSTRefreshShares(kg)
		if err != nil {
			b.Fatal(err)
		}
	}
}
