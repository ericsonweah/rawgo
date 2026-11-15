package ipa

import (
	"math/big"
	"testing"
)

func cloneClaim(cl *IPAOpeningClaim) *IPAOpeningClaim {
	lCopy := make([]*big.Int, len(cl.Proof.L))
	rCopy := make([]*big.Int, len(cl.Proof.R))
	uCopy := make([]*big.Int, len(cl.Proof.Challenges))
	for i := range cl.Proof.L {
		lCopy[i] = new(big.Int).Set(cl.Proof.L[i])
		rCopy[i] = new(big.Int).Set(cl.Proof.R[i])
		uCopy[i] = new(big.Int).Set(cl.Proof.Challenges[i])
	}
	return &IPAOpeningClaim{
		Commitment: new(big.Int).Set(cl.Commitment),
		Point:      new(big.Int).Set(cl.Point),
		Value:      new(big.Int).Set(cl.Value),
		Proof: &HaloOpeningProof{
			Dimension:      cl.Proof.Dimension,
			Rounds:         cl.Proof.Rounds,
			L:              lCopy,
			R:              rCopy,
			Challenges:     uCopy,
			FinalA:         new(big.Int).Set(cl.Proof.FinalA),
			FinalGenerator: new(big.Int).Set(cl.Proof.FinalGenerator),
		},
	}
}

func TestHaloSuccinctChallengePolyIdentityAndAccumulation(t *testing.T) {
	params, err := DefaultIPAParams(16)
	if err != nil {
		t.Fatalf("DefaultIPAParams(16) failed: %v", err)
	}

	// 1. Verify b(X) = prod_{j=1}^{log2 d} (1 + u_{log2 d - j} X^{2^{j-1}})
	//    satisfies O(log d) EvalSuccinct(z) == O(d) EvalPolynomialModQ(b, z)
	//    AND Commit(b(X)) == Proof.FinalGenerator!
	poly0 := make([]*big.Int, 16)
	for i := 0; i < 16; i++ {
		poly0[i] = big.NewInt(int64(3*i*i - 5*i + 11))
	}
	z0 := big.NewInt(19)
	claim0, bPoly0, err := ProveOpeningWithSuccinctChallengePoly(params, poly0, z0)
	if err != nil {
		t.Fatalf("ProveOpeningWithSuccinctChallengePoly failed: %v", err)
	}
	if claim0.Proof.Rounds != 4 {
		t.Fatalf("expected log2(16)=4 rounds, got %d", claim0.Proof.Rounds)
	}

	expandedB0 := bPoly0.ExpandCoefficients()
	for _, testPt := range []*big.Int{big.NewInt(0), big.NewInt(1), big.NewInt(7), z0, new(big.Int).Sub(params.Q, big.NewInt(5))} {
		gotFast := bPoly0.EvalSuccinct(testPt)
		wantFull := EvalPolynomialModQ(expandedB0, testPt, params.Q)
		if gotFast.Cmp(wantFull) != 0 {
			t.Fatalf("O(log d) EvalSuccinct mismatch at z=%s: got %s, want %s", testPt, gotFast, wantFull)
		}
	}

	commitB0, err := CommitPolynomial(params, expandedB0)
	if err != nil {
		t.Fatalf("CommitPolynomial(b(X)) failed: %v", err)
	}
	if commitB0.Cmp(claim0.Proof.FinalGenerator) != 0 {
		t.Fatalf("Halo generator identity failed: Commit(b(X)) != Proof.FinalGenerator")
	}
	if !VerifySingleOpening(params, claim0) {
		t.Fatalf("VerifySingleOpening failed on honest opening claim")
	}

	// 2. Accumulate m = 8 distinct polynomial commitment opening claims via FoldIPA / AccumulateIPAInstances
	const m = 8
	claims := make([]*IPAOpeningClaim, m)
	for idx := 0; idx < m; idx++ {
		coeffs := make([]*big.Int, 16)
		for j := 0; j < 16; j++ {
			coeffs[j] = modQ(int64((idx+2)*(j+3)+7*idx-j*j), params.Q)
		}
		zPt := big.NewInt(int64(13*idx + 5))
		cl, _, err := ProveOpeningWithSuccinctChallengePoly(params, coeffs, zPt)
		if err != nil {
			t.Fatalf("ProveOpeningWithSuccinctChallengePoly(idx=%d) failed: %v", idx, err)
		}
		claims[idx] = cl
	}

	acc, err := FoldIPA(params, claims)
	if err != nil {
		t.Fatalf("FoldIPA / AccumulateIPAInstances failed: %v", err)
	}
	if !VerifyAccumulatedIPA(params, claims, acc) {
		t.Fatalf("VerifyAccumulatedIPA failed on honest batch of %d openings", m)
	}

	// 3. Adversarial Case A: Forged evaluation v'_3 = v_3 + 1
	badClaimsA := make([]*IPAOpeningClaim, m)
	for i := range claims {
		badClaimsA[i] = cloneClaim(claims[i])
	}
	badClaimsA[3].Value.Add(badClaimsA[3].Value, big.NewInt(1))
	if _, err := AccumulateIPAInstances(params, badClaimsA); err == nil {
		t.Fatalf("expected AccumulateIPAInstances to reject forged evaluation value")
	}
	if VerifyAccumulatedIPA(params, badClaimsA, acc) {
		t.Fatalf("expected VerifyAccumulatedIPA to reject forged evaluation value")
	}

	// 4. Adversarial Case B: Malicious prover crafts a fake FinalGenerator' on claim 2 so the O(log d)
	//    succinct check passes for a tampered FinalA', attempting to fool the accumulated MSM check!
	forgedClaims := make([]*IPAOpeningClaim, m)
	for i := range claims {
		forgedClaims[i] = cloneClaim(claims[i])
	}
	fc := forgedClaims[2]
	// Recompute curP at final round for fc
	gamma := haloBindingScalar(params.Q, fc.Commitment, fc.Point, fc.Value)
	uBind := new(big.Int).Exp(params.U, gamma, params.P)
	curP := new(big.Int).Mul(fc.Commitment, new(big.Int).Exp(uBind, fc.Value, params.P))
	curP.Mod(curP, params.P)
	for r := 0; r < fc.Proof.Rounds; r++ {
		u := fc.Proof.Challenges[r]
		uInv := new(big.Int).ModInverse(u, params.Q)
		nextP := new(big.Int).Exp(fc.Proof.L[r], uInv, params.P)
		nextP.Mul(nextP, curP)
		nextP.Mod(nextP, params.P)
		nextP.Mul(nextP, new(big.Int).Exp(fc.Proof.R[r], u, params.P))
		nextP.Mod(nextP, params.P)
		curP = nextP
	}
	bp2 := &SuccinctChallengePoly{DegreeBound: 16, Challenges: fc.Proof.Challenges, Q: params.Q}
	bz2 := bp2.EvalSuccinct(fc.Point)
	fakeA := new(big.Int).Add(fc.Proof.FinalA, big.NewInt(1))
	fakeA.Mod(fakeA, params.Q)
	if fakeA.Sign() == 0 {
		fakeA.SetInt64(2)
	}
	// Solve fakeG^{fakeA} == curP * U_z^{-fakeA * b(z)} mod p so verifyClaimSuccinctly passes!
	negExp := new(big.Int).Sub(params.Q, new(big.Int).Mod(new(big.Int).Mul(fakeA, bz2), params.Q))
	negExp.Mod(negExp, params.Q)
	target := new(big.Int).Mul(curP, new(big.Int).Exp(uBind, negExp, params.P))
	target.Mod(target, params.P)
	fakeG := new(big.Int).Exp(target, new(big.Int).ModInverse(fakeA, params.Q), params.P)
	fc.Proof.FinalA = fakeA
	fc.Proof.FinalGenerator = fakeG

	// AccumulateIPAInstances produces C_acc from fakeG, and VerifyAccumulatedIPA MUST catch C_acc != Commit(b_acc)!
	forgedAcc, err := AccumulateIPAInstances(params, forgedClaims)
	if err != nil {
		t.Fatalf("expected succinct check to defer MSM verification to VerifyAccumulatedIPA, got err: %v", err)
	}
	if VerifyAccumulatedIPA(params, forgedClaims, forgedAcc) {
		t.Fatalf("expected VerifyAccumulatedIPA single O(d) MSM check to catch forged FinalGenerator!")
	}

	// 5. Adversarial Case C: Tampered AccumulatedPoly coefficient rejected
	badAccPoly := make([]*big.Int, len(acc.AccumulatedPoly))
	for i, c := range acc.AccumulatedPoly {
		badAccPoly[i] = new(big.Int).Set(c)
	}
	badAccPoly[0].Add(badAccPoly[0], big.NewInt(1))
	badAcc := &AccumulatedIPAInstance{
		NumClaims:             acc.NumClaims,
		AlphaChallenge:        acc.AlphaChallenge,
		AccumulatedCommitment: acc.AccumulatedCommitment,
		AccumulatedPoly:       badAccPoly,
	}
	if VerifyAccumulatedIPA(params, claims, badAcc) {
		t.Fatalf("expected tampered AccumulatedPoly to fail VerifyAccumulatedIPA")
	}
}

func BenchmarkProveOpeningSuccinctDim32(b *testing.B) {
	params, err := DefaultIPAParams(32)
	if err != nil {
		b.Fatal(err)
	}
	coeffs := make([]*big.Int, 32)
	for i := 0; i < 32; i++ {
		coeffs[i] = big.NewInt(int64(i*7 + 3))
	}
	z := big.NewInt(29)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := ProveOpeningWithSuccinctChallengePoly(params, coeffs, z); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerify8OpeningsSeparateDim32(b *testing.B) {
	params, err := DefaultIPAParams(32)
	if err != nil {
		b.Fatal(err)
	}
	claims := make([]*IPAOpeningClaim, 8)
	for idx := 0; idx < 8; idx++ {
		coeffs := make([]*big.Int, 32)
		for j := 0; j < 32; j++ {
			coeffs[j] = big.NewInt(int64((idx+1)*(j+5) + 11))
		}
		claims[idx], _, err = ProveOpeningWithSuccinctChallengePoly(params, coeffs, big.NewInt(int64(idx+17)))
		if err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, cl := range claims {
			if !VerifySingleOpening(params, cl) {
				b.Fatal("VerifySingleOpening failed")
			}
		}
	}
}

func BenchmarkVerify8OpeningsHaloAccumulatedDim32(b *testing.B) {
	params, err := DefaultIPAParams(32)
	if err != nil {
		b.Fatal(err)
	}
	claims := make([]*IPAOpeningClaim, 8)
	for idx := 0; idx < 8; idx++ {
		coeffs := make([]*big.Int, 32)
		for j := 0; j < 32; j++ {
			coeffs[j] = big.NewInt(int64((idx+1)*(j+5) + 11))
		}
		claims[idx], _, err = ProveOpeningWithSuccinctChallengePoly(params, coeffs, big.NewInt(int64(idx+17)))
		if err != nil {
			b.Fatal(err)
		}
	}
	acc, err := AccumulateIPAInstances(params, claims)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !VerifyAccumulatedIPA(params, claims, acc) {
			b.Fatal("VerifyAccumulatedIPA failed")
		}
	}
}
