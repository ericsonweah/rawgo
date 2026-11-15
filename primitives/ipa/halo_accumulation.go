package ipa

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
)

var (
	// ErrInvalidIPAClaim is returned when an IPA polynomial opening claim or proof is malformed or fails algebraic checks.
	ErrInvalidIPAClaim = errors.New("ipa/halo: invalid polynomial commitment opening claim or proof")
	// ErrEmptyAccumulationBatch is returned when zero opening claims are supplied to Halo accumulation.
	ErrEmptyAccumulationBatch = errors.New("ipa/halo: at least one IPA opening claim is required")
)

// SuccinctChallengePoly represents the Halo challenge polynomial
// b(X) = prod_{j=1}^{log2(d)} (1 + u_{log2(d) - j} * X^{2^{j-1}}) over Z_q,
// evaluable at any point z in O(log2(d)) field operations and expandable to Commit(b(X)) == G_final.
type SuccinctChallengePoly struct {
	DegreeBound int        `json:"degree_bound"`
	Challenges  []*big.Int `json:"challenges"`
	Q           *big.Int   `json:"q"`
}

// EvalSuccinct evaluates b(z) = prod_{j=1}^{k} (1 + u_{k-j} * z^{2^{j-1}}) mod q in O(log2(d)) field operations.
func (cp *SuccinctChallengePoly) EvalSuccinct(z *big.Int) *big.Int {
	if cp == nil || cp.Q == nil || z == nil {
		return big.NewInt(0)
	}
	k := len(cp.Challenges)
	acc := big.NewInt(1)
	zPow := new(big.Int).Mod(z, cp.Q)
	if zPow.Sign() < 0 {
		zPow.Add(zPow, cp.Q)
	}

	one := big.NewInt(1)
	for j := 1; j <= k; j++ {
		u := cp.Challenges[k-j]
		term := new(big.Int).Mul(u, zPow)
		term.Add(term, one)
		term.Mod(term, cp.Q)

		acc.Mul(acc, term)
		acc.Mod(acc, cp.Q)
		if j < k {
			zPow.Mul(zPow, zPow)
			zPow.Mod(zPow, cp.Q)
		}
	}
	return acc
}

// ExpandCoefficients expands b(X) into its d = 2^k monomial coefficients (b_0, b_1, ..., b_{d-1}) mod q
// using d - 1 field multiplications (zero group exponentiations).
func (cp *SuccinctChallengePoly) ExpandCoefficients() []*big.Int {
	if cp == nil || cp.Q == nil {
		return nil
	}
	k := len(cp.Challenges)
	d := 1 << k
	coeffs := make([]*big.Int, d)
	coeffs[0] = big.NewInt(1)

	for j := 1; j <= k; j++ {
		step := 1 << (j - 1)
		u := cp.Challenges[k-j]
		for idx := 0; idx < step; idx++ {
			prod := new(big.Int).Mul(coeffs[idx], u)
			prod.Mod(prod, cp.Q)
			coeffs[step+idx] = prod
		}
	}
	return coeffs
}

// HaloOpeningProof holds the logarithmic round commitments (L_r, R_r), Fiat-Shamir challenges u_r,
// final folded scalar FinalA, and succinct final generator FinalGenerator == Commit(b(X)).
type HaloOpeningProof struct {
	Dimension      int        `json:"dimension"`
	Rounds         int        `json:"rounds"`
	L              []*big.Int `json:"l"`
	R              []*big.Int `json:"r"`
	Challenges     []*big.Int `json:"challenges"`
	FinalA         *big.Int   `json:"final_a"`
	FinalGenerator *big.Int   `json:"final_generator"`
}

// IPAOpeningClaim represents an opening claim (C, z, v, pi) asserting that polynomial C = Commit(p(X))
// evaluates to p(z) == v (mod q).
type IPAOpeningClaim struct {
	Commitment *big.Int          `json:"commitment"`
	Point      *big.Int          `json:"point"`
	Value      *big.Int          `json:"value"`
	Proof      *HaloOpeningProof `json:"proof"`
}

// AccumulatedIPAInstance holds the Halo-folded commitment C_acc and accumulated polynomial witness
// b_acc(X) = sum_{i=0}^{m-1} alpha^i * b_i(X) mod q allowing all m claims to be verified with one O(d) MSM.
type AccumulatedIPAInstance struct {
	NumClaims             int        `json:"num_claims"`
	AlphaChallenge        *big.Int   `json:"alpha_challenge"`
	AccumulatedCommitment *big.Int   `json:"accumulated_commitment"`
	AccumulatedPoly       []*big.Int `json:"accumulated_poly"`
}

func normModQ(x, q *big.Int) *big.Int {
	if x == nil {
		return big.NewInt(0)
	}
	out := new(big.Int).Mod(x, q)
	if out.Sign() < 0 {
		out.Add(out, q)
	}
	return out
}

func isInPrimeSubgroup(elem, p, q *big.Int) bool {
	if elem == nil || elem.Sign() <= 0 || elem.Cmp(p) >= 0 {
		return false
	}
	return new(big.Int).Exp(elem, q, p).Cmp(big.NewInt(1)) == 0
}

func writeBigWithLen(h interface{ Write([]byte) (int, error) }, v *big.Int) {
	b := v.Bytes()
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(b)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write(b)
}

func haloBindingScalar(q, cCommit, z, v *big.Int) *big.Int {
	h := sha256.New()
	h.Write([]byte("rawgo.ipa.halo.bind_u.v1:"))
	writeBigWithLen(h, cCommit)
	writeBigWithLen(h, z)
	writeBigWithLen(h, v)
	s := new(big.Int).SetBytes(h.Sum(nil))
	s.Mod(s, new(big.Int).Sub(q, big.NewInt(2)))
	return s.Add(s, big.NewInt(2))
}

func haloRoundChallenge(q, cCommit, z, v, curP, l, r *big.Int, round int) *big.Int {
	h := sha256.New()
	h.Write([]byte("rawgo.ipa.halo.round.v1:"))
	var rBuf [4]byte
	binary.BigEndian.PutUint32(rBuf[:], uint32(round))
	h.Write(rBuf[:])
	writeBigWithLen(h, cCommit)
	writeBigWithLen(h, z)
	writeBigWithLen(h, v)
	writeBigWithLen(h, curP)
	writeBigWithLen(h, l)
	writeBigWithLen(h, r)
	u := new(big.Int).SetBytes(h.Sum(nil))
	u.Mod(u, new(big.Int).Sub(q, big.NewInt(2)))
	return u.Add(u, big.NewInt(2))
}

func haloAccumulationChallenge(q *big.Int, claims []*IPAOpeningClaim) *big.Int {
	h := sha256.New()
	h.Write([]byte("rawgo.ipa.halo.accumulate.v1:"))
	var countBuf [4]byte
	binary.BigEndian.PutUint32(countBuf[:], uint32(len(claims)))
	h.Write(countBuf[:])
	for _, cl := range claims {
		writeBigWithLen(h, cl.Commitment)
		writeBigWithLen(h, cl.Point)
		writeBigWithLen(h, cl.Value)
		writeBigWithLen(h, cl.Proof.FinalA)
		writeBigWithLen(h, cl.Proof.FinalGenerator)
		for r := range cl.Proof.L {
			writeBigWithLen(h, cl.Proof.L[r])
			writeBigWithLen(h, cl.Proof.R[r])
			writeBigWithLen(h, cl.Proof.Challenges[r])
		}
	}
	alpha := new(big.Int).SetBytes(h.Sum(nil))
	alpha.Mod(alpha, new(big.Int).Sub(q, big.NewInt(2)))
	return alpha.Add(alpha, big.NewInt(2))
}

// CommitPolynomial commits to p(X) = sum_{i=0}^{d-1} coeffs[i] * X^i (mod q) as prod_{i=0}^{d-1} G_i^{coeffs[i]} mod p.
func CommitPolynomial(params *IPAParams, coeffs []*big.Int) (*big.Int, error) {
	if params == nil || len(coeffs) != params.Dimension {
		return nil, errors.New("ipa/halo: polynomial degree slice must match IPAParams.Dimension")
	}
	return multiExpModP(params.G, coeffs, params.P, params.Q), nil
}

// CommitPolynomialInt64 is a convenience wrapper committing to an int64 coefficient slice.
func CommitPolynomialInt64(params *IPAParams, coeffs []int64) (*big.Int, []*big.Int, error) {
	if params == nil || len(coeffs) != params.Dimension {
		return nil, nil, errors.New("ipa/halo: polynomial degree slice must match IPAParams.Dimension")
	}
	bigCoeffs := make([]*big.Int, len(coeffs))
	for i, c := range coeffs {
		bigCoeffs[i] = modQ(c, params.Q)
	}
	comm, err := CommitPolynomial(params, bigCoeffs)
	if err != nil {
		return nil, nil, err
	}
	return comm, bigCoeffs, nil
}

// EvalPolynomialModQ evaluates p(z) = sum_{i=0}^{d-1} coeffs[i] * z^i mod q via Horner's method.
func EvalPolynomialModQ(coeffs []*big.Int, z, q *big.Int) *big.Int {
	zMod := normModQ(z, q)
	acc := big.NewInt(0)
	for i := len(coeffs) - 1; i >= 0; i-- {
		acc.Mul(acc, zMod)
		acc.Add(acc, normModQ(coeffs[i], q))
		acc.Mod(acc, q)
	}
	return acc
}

// ProveOpeningWithSuccinctChallengePoly proves that committed polynomial p(X) opens to v = p(z) mod q
// in log2(d) Halo IPA rounds and extracts the succinct challenge polynomial
// b(X) = prod_{j=1}^{log2(d)} (1 + u_{log2(d)-j} X^{2^{j-1}}) satisfying Commit(b(X)) == Proof.FinalGenerator.
func ProveOpeningWithSuccinctChallengePoly(
	params *IPAParams,
	polyCoeffs []*big.Int,
	z *big.Int,
) (*IPAOpeningClaim, *SuccinctChallengePoly, error) {
	if params == nil || z == nil || len(polyCoeffs) != params.Dimension {
		return nil, nil, ErrInvalidIPAClaim
	}
	d := params.Dimension
	q := params.Q
	p := params.P

	aVec := make([]*big.Int, d)
	for i := 0; i < d; i++ {
		aVec[i] = normModQ(polyCoeffs[i], q)
	}
	zNorm := normModQ(z, q)
	v := EvalPolynomialModQ(aVec, zNorm, q)
	cCommit, err := CommitPolynomial(params, aVec)
	if err != nil {
		return nil, nil, err
	}

	gamma := haloBindingScalar(q, cCommit, zNorm, v)
	uBind := new(big.Int).Exp(params.U, gamma, p)

	// Initial combined commitment P_0 = C * U_z^v mod p
	curP := new(big.Int).Mul(cCommit, new(big.Int).Exp(uBind, v, p))
	curP.Mod(curP, p)

	zVec := make([]*big.Int, d)
	gVec := make([]*big.Int, d)
	zPow := big.NewInt(1)
	for i := 0; i < d; i++ {
		zVec[i] = new(big.Int).Set(zPow)
		zPow.Mul(zPow, zNorm)
		zPow.Mod(zPow, q)
		gVec[i] = new(big.Int).Set(params.G[i])
	}

	var lVec, rVec, challenges []*big.Int
	n := d
	round := 0

	for n > 1 {
		half := n / 2
		aL, aR := aVec[:half], aVec[half:]
		zL, zR := zVec[:half], zVec[half:]
		gL, gR := gVec[:half], gVec[half:]

		cL := innerProductModQ(aR, zL, q)
		cR := innerProductModQ(aL, zR, q)

		// L_r = G_L^{a_R} * U_z^{c_L} mod p
		L := multiExpModP(gL, aR, p, q)
		L.Mul(L, new(big.Int).Exp(uBind, cL, p))
		L.Mod(L, p)

		// R_r = G_R^{a_L} * U_z^{c_R} mod p
		R := multiExpModP(gR, aL, p, q)
		R.Mul(R, new(big.Int).Exp(uBind, cR, p))
		R.Mod(R, p)

		u := haloRoundChallenge(q, cCommit, zNorm, v, curP, L, R, round)
		uInv := new(big.Int).ModInverse(u, q)

		lVec = append(lVec, L)
		rVec = append(rVec, R)
		challenges = append(challenges, u)

		// P_{r+1} = L_r^{u_r^{-1}} * P_r * R_r^{u_r} mod p
		nextP := new(big.Int).Exp(L, uInv, p)
		nextP.Mul(nextP, curP)
		nextP.Mod(nextP, p)
		nextP.Mul(nextP, new(big.Int).Exp(R, u, p))
		nextP.Mod(nextP, p)
		curP = nextP

		// Halo asymmetric fold:
		// a'_i = a_{L,i} + u_r^{-1} * a_{R,i} mod q
		// z'_i = z_{L,i} + u_r * z_{R,i} mod q
		// G'_i = G_{L,i} * G_{R,i}^{u_r} mod p  =>  G_final == Commit(b(X))!
		nextA := make([]*big.Int, half)
		nextZ := make([]*big.Int, half)
		nextG := make([]*big.Int, half)
		for i := 0; i < half; i++ {
			arTerm := new(big.Int).Mul(uInv, aR[i])
			nextA[i] = new(big.Int).Mod(new(big.Int).Add(aL[i], arTerm), q)

			zrTerm := new(big.Int).Mul(u, zR[i])
			nextZ[i] = new(big.Int).Mod(new(big.Int).Add(zL[i], zrTerm), q)

			grTerm := new(big.Int).Exp(gR[i], u, p)
			nextG[i] = new(big.Int).Mod(new(big.Int).Mul(gL[i], grTerm), p)
		}

		aVec, zVec, gVec = nextA, nextZ, nextG
		n = half
		round++
	}

	chalPoly := &SuccinctChallengePoly{
		DegreeBound: d,
		Challenges:  challenges,
		Q:           new(big.Int).Set(q),
	}

	claim := &IPAOpeningClaim{
		Commitment: cCommit,
		Point:      zNorm,
		Value:      v,
		Proof: &HaloOpeningProof{
			Dimension:      d,
			Rounds:         round,
			L:              lVec,
			R:              rVec,
			Challenges:     challenges,
			FinalA:         aVec[0],
			FinalGenerator: gVec[0],
		},
	}
	return claim, chalPoly, nil
}

// verifyClaimSuccinctly performs ONLY the O(log d) Halo succinct check on claim (zero O(d) generator folding!),
// returning the extracted SuccinctChallengePoly b_i(X) whose commitment must equal claim.Proof.FinalGenerator.
func verifyClaimSuccinctly(params *IPAParams, claim *IPAOpeningClaim) (*SuccinctChallengePoly, error) {
	if params == nil || claim == nil || claim.Proof == nil {
		return nil, ErrInvalidIPAClaim
	}
	pr := claim.Proof
	if pr.Dimension != params.Dimension || (1<<pr.Rounds) != params.Dimension {
		return nil, ErrInvalidIPAClaim
	}
	if len(pr.L) != pr.Rounds || len(pr.R) != pr.Rounds || len(pr.Challenges) != pr.Rounds {
		return nil, ErrInvalidIPAClaim
	}
	if claim.Commitment == nil || claim.Point == nil || claim.Value == nil || pr.FinalA == nil || pr.FinalGenerator == nil {
		return nil, ErrInvalidIPAClaim
	}

	p := params.P
	q := params.Q
	if pr.FinalA.Sign() < 0 || pr.FinalA.Cmp(q) >= 0 {
		return nil, ErrInvalidIPAClaim
	}
	if !isInPrimeSubgroup(claim.Commitment, p, q) || !isInPrimeSubgroup(pr.FinalGenerator, p, q) {
		return nil, ErrInvalidIPAClaim
	}

	zNorm := normModQ(claim.Point, q)
	vNorm := normModQ(claim.Value, q)
	gamma := haloBindingScalar(q, claim.Commitment, zNorm, vNorm)
	uBind := new(big.Int).Exp(params.U, gamma, p)

	curP := new(big.Int).Mul(claim.Commitment, new(big.Int).Exp(uBind, vNorm, p))
	curP.Mod(curP, p)

	uList := make([]*big.Int, pr.Rounds)
	for r := 0; r < pr.Rounds; r++ {
		L := pr.L[r]
		R := pr.R[r]
		if !isInPrimeSubgroup(L, p, q) || !isInPrimeSubgroup(R, p, q) {
			return nil, ErrInvalidIPAClaim
		}
		u := haloRoundChallenge(q, claim.Commitment, zNorm, vNorm, curP, L, R, r)
		if pr.Challenges[r] == nil || u.Cmp(pr.Challenges[r]) != 0 {
			return nil, fmt.Errorf("%w: round %d Fiat-Shamir challenge mismatch", ErrInvalidIPAClaim, r)
		}
		uList[r] = u
		uInv := new(big.Int).ModInverse(u, q)

		nextP := new(big.Int).Exp(L, uInv, p)
		nextP.Mul(nextP, curP)
		nextP.Mod(nextP, p)
		nextP.Mul(nextP, new(big.Int).Exp(R, u, p))
		nextP.Mod(nextP, p)
		curP = nextP
	}

	bPoly := &SuccinctChallengePoly{
		DegreeBound: params.Dimension,
		Challenges:  uList,
		Q:           new(big.Int).Set(q),
	}
	// Evaluate b(z) in O(log d) field operations!
	bz := bPoly.EvalSuccinct(zNorm)

	// Check P_final == FinalGenerator^{FinalA} * U_z^{FinalA * b(z) mod q} mod p
	abProd := new(big.Int).Mul(pr.FinalA, bz)
	abProd.Mod(abProd, q)

	rhs := new(big.Int).Exp(pr.FinalGenerator, pr.FinalA, p)
	rhs.Mul(rhs, new(big.Int).Exp(uBind, abProd, p))
	rhs.Mod(rhs, p)

	if curP.Cmp(rhs) != 0 {
		return nil, fmt.Errorf("%w: succinct algebraic opening equation failed", ErrInvalidIPAClaim)
	}
	return bPoly, nil
}

// VerifySingleOpening performs standalone non-accumulated verification of one IPAOpeningClaim
// using an O(d) polynomial commitment check Commit(b(X)) == FinalGenerator.
func VerifySingleOpening(params *IPAParams, claim *IPAOpeningClaim) bool {
	bPoly, err := verifyClaimSuccinctly(params, claim)
	if err != nil {
		return false
	}
	commB, err := CommitPolynomial(params, bPoly.ExpandCoefficients())
	if err != nil {
		return false
	}
	return commB.Cmp(claim.Proof.FinalGenerator) == 0
}

// AccumulateIPAInstances executes the Halo accumulation prover over m IPA polynomial opening claims
// {(C_i, z_i, v_i, pi_i)}_{i=0}^{m-1}, folding their challenge commitments G_{final,i} and challenge
// polynomials b_i(X) via a Fiat-Shamir random linear combination into a single AccumulatedIPAInstance.
func AccumulateIPAInstances(params *IPAParams, claims []*IPAOpeningClaim) (*AccumulatedIPAInstance, error) {
	if params == nil {
		return nil, ErrInvalidIPAClaim
	}
	if len(claims) == 0 {
		return nil, ErrEmptyAccumulationBatch
	}

	bPolys := make([]*SuccinctChallengePoly, len(claims))
	for i, cl := range claims {
		bp, err := verifyClaimSuccinctly(params, cl)
		if err != nil {
			return nil, fmt.Errorf("claim %d: %w", i, err)
		}
		bPolys[i] = bp
	}

	q := params.Q
	p := params.P
	d := params.Dimension
	alpha := haloAccumulationChallenge(q, claims)

	accPoly := make([]*big.Int, d)
	for j := 0; j < d; j++ {
		accPoly[j] = big.NewInt(0)
	}
	accCommit := big.NewInt(1)
	alphaPow := big.NewInt(1)

	for i, cl := range claims {
		// Fold commitment: C_acc *= G_{final,i}^{alpha^i} mod p
		termC := new(big.Int).Exp(cl.Proof.FinalGenerator, alphaPow, p)
		accCommit.Mul(accCommit, termC)
		accCommit.Mod(accCommit, p)

		// Fold polynomial witness in Z_q: b_acc(X) += alpha^i * b_i(X) mod q
		coeffsI := bPolys[i].ExpandCoefficients()
		for j := 0; j < d; j++ {
			term := new(big.Int).Mul(alphaPow, coeffsI[j])
			accPoly[j].Add(accPoly[j], term)
			accPoly[j].Mod(accPoly[j], q)
		}

		alphaPow.Mul(alphaPow, alpha)
		alphaPow.Mod(alphaPow, q)
	}

	return &AccumulatedIPAInstance{
		NumClaims:             len(claims),
		AlphaChallenge:        alpha,
		AccumulatedCommitment: accCommit,
		AccumulatedPoly:       accPoly,
	}, nil
}

// FoldIPA is a direct alias for AccumulateIPAInstances implementing Halo-style random linear combination folding.
func FoldIPA(params *IPAParams, claims []*IPAOpeningClaim) (*AccumulatedIPAInstance, error) {
	return AccumulateIPAInstances(params, claims)
}

// VerifyAccumulatedIPA verifies m IPA polynomial commitment opening claims plus their AccumulatedIPAInstance
// using m succinct O(log d) checks and ONLY ONE single O(d) multi-scalar multiplication Commit(b_acc(X)) == C_acc.
func VerifyAccumulatedIPA(params *IPAParams, claims []*IPAOpeningClaim, acc *AccumulatedIPAInstance) bool {
	if params == nil || acc == nil || len(claims) == 0 || acc.NumClaims != len(claims) {
		return false
	}
	if acc.AlphaChallenge == nil || acc.AccumulatedCommitment == nil || len(acc.AccumulatedPoly) != params.Dimension {
		return false
	}
	if !isInPrimeSubgroup(acc.AccumulatedCommitment, params.P, params.Q) {
		return false
	}

	// Step 1: O(m * log d) succinct verification of every opening claim
	bPolys := make([]*SuccinctChallengePoly, len(claims))
	for i, cl := range claims {
		bp, err := verifyClaimSuccinctly(params, cl)
		if err != nil {
			return false
		}
		bPolys[i] = bp
	}

	// Step 2: Recompute Fiat-Shamir accumulation scalar alpha and verify C_acc and b_acc(X) consistency
	q := params.Q
	p := params.P
	d := params.Dimension
	expectedAlpha := haloAccumulationChallenge(q, claims)
	if expectedAlpha.Cmp(acc.AlphaChallenge) != 0 {
		return false
	}

	expectedCommit := big.NewInt(1)
	expectedPoly := make([]*big.Int, d)
	for j := 0; j < d; j++ {
		expectedPoly[j] = big.NewInt(0)
	}
	alphaPow := big.NewInt(1)

	for i, cl := range claims {
		termC := new(big.Int).Exp(cl.Proof.FinalGenerator, alphaPow, p)
		expectedCommit.Mul(expectedCommit, termC)
		expectedCommit.Mod(expectedCommit, p)

		coeffsI := bPolys[i].ExpandCoefficients()
		for j := 0; j < d; j++ {
			term := new(big.Int).Mul(alphaPow, coeffsI[j])
			expectedPoly[j].Add(expectedPoly[j], term)
			expectedPoly[j].Mod(expectedPoly[j], q)
		}

		alphaPow.Mul(alphaPow, expectedAlpha)
		alphaPow.Mod(alphaPow, q)
	}

	if expectedCommit.Cmp(acc.AccumulatedCommitment) != 0 {
		return false
	}
	for j := 0; j < d; j++ {
		if acc.AccumulatedPoly[j] == nil || normModQ(acc.AccumulatedPoly[j], q).Cmp(expectedPoly[j]) != 0 {
			return false
		}
	}

	// Step 3: ONE single O(d) multi-scalar multiplication verifying all m openings simultaneously!
	msmCommit, err := CommitPolynomial(params, expectedPoly)
	if err != nil {
		return false
	}
	return msmCommit.Cmp(acc.AccumulatedCommitment) == 0
}
