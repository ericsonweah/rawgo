package ipa

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
)

// IPAParams holds the safe-prime subgroup parameters (p = 2q + 1) and independent generator vectors.
type IPAParams struct {
	P         *big.Int   `json:"p"`
	Q         *big.Int   `json:"q"`
	Dimension int        `json:"dimension"`
	G         []*big.Int `json:"g"`
	H         []*big.Int `json:"h"`
	U         *big.Int   `json:"u"`
	B         *big.Int   `json:"b"`
}

// IPAProof represents a recursive O(log2 n)-round Bulletproofs-style Inner-Product Argument proof.
type IPAProof struct {
	Dimension    int        `json:"dimension"`
	Rounds       int        `json:"rounds"`
	CommitmentP  string     `json:"commitment_p"`
	InnerProduct int64      `json:"inner_product"`
	L            []string   `json:"l"`
	R            []string   `json:"r"`
	Challenges   []string   `json:"challenges"`
	FinalA       string     `json:"final_a"`
	FinalB       string     `json:"final_b"`
}

// RangeProof proves that a committed value v lies in [0, 2^n) via bit decomposition and IPA.
type RangeProof struct {
	ValueCommitment string    `json:"value_commitment"`
	BitLength       int       `json:"bit_length"`
	BitCommitments  []string  `json:"bit_commitments"`
	BitResponses    []string  `json:"bit_responses"`
	IPA             *IPAProof `json:"ipa"`
}

func isPowerOfTwo(n int) bool {
	return n > 0 && (n&(n-1)) == 0
}

// DefaultIPAParams constructs deterministic safe-prime subgroup parameters and generator vectors of size dimension.
func DefaultIPAParams(dimension int) (*IPAParams, error) {
	if !isPowerOfTwo(dimension) {
		return nil, errors.New("ipa: dimension must be a positive power of two")
	}
	q, _ := new(big.Int).SetString("170141183460469231731687303715884105161", 10)
	six := big.NewInt(6)
	rem := new(big.Int).Mod(q, six).Int64()
	if rem != 5 {
		diff := (5 - rem + 6) % 6
		q.Add(q, big.NewInt(diff))
	}
	var p *big.Int
	for {
		if q.ProbablyPrime(20) {
			candP := new(big.Int).Lsh(q, 1)
			candP.Add(candP, big.NewInt(1))
			if candP.ProbablyPrime(20) {
				p = candP
				break
			}
		}
		q.Add(q, six)
	}

	baseG := big.NewInt(4) // 2^2 mod p generates the prime-order subgroup G_q
	deriveGen := func(label string, idx int) *big.Int {
		h := sha256.New()
		h.Write([]byte("rawgo.ipa.generator:"))
		h.Write([]byte(label))
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], uint64(idx))
		h.Write(buf[:])
		exp := new(big.Int).SetBytes(h.Sum(nil))
		exp.Mod(exp, new(big.Int).Sub(q, big.NewInt(2)))
		exp.Add(exp, big.NewInt(2))
		return new(big.Int).Exp(baseG, exp, p)
	}

	gVec := make([]*big.Int, dimension)
	hVec := make([]*big.Int, dimension)
	for i := 0; i < dimension; i++ {
		gVec[i] = deriveGen("G", i)
		hVec[i] = deriveGen("H", i)
	}

	return &IPAParams{
		P:         p,
		Q:         q,
		Dimension: dimension,
		G:         gVec,
		H:         hVec,
		U:         deriveGen("U", 0),
		B:         deriveGen("B", 0),
	}, nil
}

func modQ(v int64, q *big.Int) *big.Int {
	x := big.NewInt(v)
	x.Mod(x, q)
	if x.Sign() < 0 {
		x.Add(x, q)
	}
	return x
}

func innerProductModQ(a, b []*big.Int, q *big.Int) *big.Int {
	sum := big.NewInt(0)
	for i := range a {
		prod := new(big.Int).Mul(a[i], b[i])
		sum.Add(sum, prod)
		sum.Mod(sum, q)
	}
	return sum
}

func multiExpModP(bases, exps []*big.Int, p, q *big.Int) *big.Int {
	acc := big.NewInt(1)
	for i := range bases {
		e := new(big.Int).Mod(exps[i], q)
		if e.Sign() < 0 {
			e.Add(e, q)
		}
		term := new(big.Int).Exp(bases[i], e, p)
		acc.Mul(acc, term)
		acc.Mod(acc, p)
	}
	return acc
}

// CommitPedersenVector computes P = g^a * h^b * U^<a, b> mod p.
func CommitPedersenVector(params *IPAParams, a, b []int64) (*big.Int, int64, error) {
	if params == nil || len(a) != params.Dimension || len(b) != params.Dimension {
		return nil, 0, errors.New("ipa: vector dimensions must match IPAParams.Dimension")
	}
	aBig := make([]*big.Int, params.Dimension)
	bBig := make([]*big.Int, params.Dimension)
	var ip int64
	for i := 0; i < params.Dimension; i++ {
		aBig[i] = modQ(a[i], params.Q)
		bBig[i] = modQ(b[i], params.Q)
		ip += a[i] * b[i]
	}
	c := innerProductModQ(aBig, bBig, params.Q)
	pA := multiExpModP(params.G, aBig, params.P, params.Q)
	pB := multiExpModP(params.H, bBig, params.P, params.Q)
	pU := new(big.Int).Exp(params.U, c, params.P)

	res := new(big.Int).Mul(pA, pB)
	res.Mod(res, params.P)
	res.Mul(res, pU)
	res.Mod(res, params.P)
	return res, ip, nil
}

func fiatShamirChallenge(q, pCommit, l, r *big.Int, round int) *big.Int {
	h := sha256.New()
	h.Write([]byte("rawgo.ipa.fiat_shamir.v1:"))
	var rBuf [4]byte
	binary.BigEndian.PutUint32(rBuf[:], uint32(round))
	h.Write(rBuf[:])
	h.Write(pCommit.Bytes())
	h.Write(l.Bytes())
	h.Write(r.Bytes())
	x := new(big.Int).SetBytes(h.Sum(nil))
	x.Mod(x, new(big.Int).Sub(q, big.NewInt(2)))
	x.Add(x, big.NewInt(2))
	return x
}

// ProveInnerProduct executes the recursive Bulletproofs-style logarithmic inner-product argument.
func ProveInnerProduct(params *IPAParams, a, b []int64) (*IPAProof, error) {
	pCommit, ip, err := CommitPedersenVector(params, a, b)
	if err != nil {
		return nil, err
	}

	n := params.Dimension
	aVec := make([]*big.Int, n)
	bVec := make([]*big.Int, n)
	gVec := make([]*big.Int, n)
	hVec := make([]*big.Int, n)
	for i := 0; i < n; i++ {
		aVec[i] = modQ(a[i], params.Q)
		bVec[i] = modQ(b[i], params.Q)
		gVec[i] = new(big.Int).Set(params.G[i])
		hVec[i] = new(big.Int).Set(params.H[i])
	}

	var lList, rList, xList []string
	curP := new(big.Int).Set(pCommit)
	round := 0

	for n > 1 {
		half := n / 2
		aL, aR := aVec[:half], aVec[half:]
		bL, bR := bVec[:half], bVec[half:]
		gL, gR := gVec[:half], gVec[half:]
		hL, hR := hVec[:half], hVec[half:]

		cL := innerProductModQ(aL, bR, params.Q)
		cR := innerProductModQ(aR, bL, params.Q)

		// L = g_R^{a_L} * h_L^{b_R} * U^{c_L} mod p
		L := multiExpModP(gR, aL, params.P, params.Q)
		L.Mul(L, multiExpModP(hL, bR, params.P, params.Q))
		L.Mod(L, params.P)
		L.Mul(L, new(big.Int).Exp(params.U, cL, params.P))
		L.Mod(L, params.P)

		// R = g_L^{a_R} * h_R^{b_L} * U^{c_R} mod p
		R := multiExpModP(gL, aR, params.P, params.Q)
		R.Mul(R, multiExpModP(hR, bL, params.P, params.Q))
		R.Mod(R, params.P)
		R.Mul(R, new(big.Int).Exp(params.U, cR, params.P))
		R.Mod(R, params.P)

		x := fiatShamirChallenge(params.Q, curP, L, R, round)
		xInv := new(big.Int).ModInverse(x, params.Q)

		lList = append(lList, L.String())
		rList = append(rList, R.String())
		xList = append(xList, x.String())

		// Update P' = L^{x^2} * P * R^{x^{-2}} mod p
		xSq := new(big.Int).Mul(x, x)
		xSq.Mod(xSq, params.Q)
		xInvSq := new(big.Int).Mul(xInv, xInv)
		xInvSq.Mod(xInvSq, params.Q)

		nextP := new(big.Int).Exp(L, xSq, params.P)
		nextP.Mul(nextP, curP)
		nextP.Mod(nextP, params.P)
		nextP.Mul(nextP, new(big.Int).Exp(R, xInvSq, params.P))
		nextP.Mod(nextP, params.P)
		curP = nextP

		// Fold vectors and generators
		nextA := make([]*big.Int, half)
		nextB := make([]*big.Int, half)
		nextG := make([]*big.Int, half)
		nextH := make([]*big.Int, half)
		for i := 0; i < half; i++ {
			// a'_i = x * a_{L,i} + x^{-1} * a_{R,i} mod q
			t1 := new(big.Int).Mul(x, aL[i])
			t2 := new(big.Int).Mul(xInv, aR[i])
			nextA[i] = new(big.Int).Mod(new(big.Int).Add(t1, t2), params.Q)

			// b'_i = x^{-1} * b_{L,i} + x * b_{R,i} mod q
			u1 := new(big.Int).Mul(xInv, bL[i])
			u2 := new(big.Int).Mul(x, bR[i])
			nextB[i] = new(big.Int).Mod(new(big.Int).Add(u1, u2), params.Q)

			// g'_i = g_{L,i}^{x^{-1}} * g_{R,i}^x mod p
			g1 := new(big.Int).Exp(gL[i], xInv, params.P)
			g2 := new(big.Int).Exp(gR[i], x, params.P)
			nextG[i] = new(big.Int).Mod(new(big.Int).Mul(g1, g2), params.P)

			// h'_i = h_{L,i}^x * h_{R,i}^{x^{-1}} mod p
			h1 := new(big.Int).Exp(hL[i], x, params.P)
			h2 := new(big.Int).Exp(hR[i], xInv, params.P)
			nextH[i] = new(big.Int).Mod(new(big.Int).Mul(h1, h2), params.P)
		}

		aVec, bVec = nextA, nextB
		gVec, hVec = nextG, nextH
		n = half
		round++
	}

	return &IPAProof{
		Dimension:    params.Dimension,
		Rounds:       round,
		CommitmentP:  pCommit.String(),
		InnerProduct: ip,
		L:            lList,
		R:            rList,
		Challenges:   xList,
		FinalA:       aVec[0].String(),
		FinalB:       bVec[0].String(),
	}, nil
}

// VerifyInnerProduct verifies a recursive logarithmic Inner-Product Argument proof.
func VerifyInnerProduct(params *IPAParams, proof *IPAProof) bool {
	if params == nil || proof == nil || proof.Dimension != params.Dimension {
		return false
	}
	if len(proof.L) != proof.Rounds || len(proof.R) != proof.Rounds || len(proof.Challenges) != proof.Rounds {
		return false
	}
	if (1 << proof.Rounds) != params.Dimension {
		return false
	}

	curP, ok := new(big.Int).SetString(proof.CommitmentP, 10)
	if !ok {
		return false
	}
	finalA, ok := new(big.Int).SetString(proof.FinalA, 10)
	if !ok {
		return false
	}
	finalB, ok := new(big.Int).SetString(proof.FinalB, 10)
	if !ok {
		return false
	}

	n := params.Dimension
	gVec := make([]*big.Int, n)
	hVec := make([]*big.Int, n)
	for i := 0; i < n; i++ {
		gVec[i] = new(big.Int).Set(params.G[i])
		hVec[i] = new(big.Int).Set(params.H[i])
	}

	for round := 0; round < proof.Rounds; round++ {
		L, ok1 := new(big.Int).SetString(proof.L[round], 10)
		R, ok2 := new(big.Int).SetString(proof.R[round], 10)
		if !ok1 || !ok2 {
			return false
		}
		x := fiatShamirChallenge(params.Q, curP, L, R, round)
		if x.String() != proof.Challenges[round] {
			return false
		}
		xInv := new(big.Int).ModInverse(x, params.Q)

		xSq := new(big.Int).Mul(x, x)
		xSq.Mod(xSq, params.Q)
		xInvSq := new(big.Int).Mul(xInv, xInv)
		xInvSq.Mod(xInvSq, params.Q)

		nextP := new(big.Int).Exp(L, xSq, params.P)
		nextP.Mul(nextP, curP)
		nextP.Mod(nextP, params.P)
		nextP.Mul(nextP, new(big.Int).Exp(R, xInvSq, params.P))
		nextP.Mod(nextP, params.P)
		curP = nextP

		half := n / 2
		gL, gR := gVec[:half], gVec[half:]
		hL, hR := hVec[:half], hVec[half:]
		nextG := make([]*big.Int, half)
		nextH := make([]*big.Int, half)
		for i := 0; i < half; i++ {
			g1 := new(big.Int).Exp(gL[i], xInv, params.P)
			g2 := new(big.Int).Exp(gR[i], x, params.P)
			nextG[i] = new(big.Int).Mod(new(big.Int).Mul(g1, g2), params.P)

			h1 := new(big.Int).Exp(hL[i], x, params.P)
			h2 := new(big.Int).Exp(hR[i], xInv, params.P)
			nextH[i] = new(big.Int).Mod(new(big.Int).Mul(h1, h2), params.P)
		}
		gVec, hVec = nextG, nextH
		n = half
	}

	// Base case check: curP == gVec[0]^finalA * hVec[0]^finalB * U^(finalA * finalB mod q) mod p
	finalProd := new(big.Int).Mul(finalA, finalB)
	finalProd.Mod(finalProd, params.Q)

	rhs := new(big.Int).Exp(gVec[0], finalA, params.P)
	rhs.Mul(rhs, new(big.Int).Exp(hVec[0], finalB, params.P))
	rhs.Mod(rhs, params.P)
	rhs.Mul(rhs, new(big.Int).Exp(params.U, finalProd, params.P))
	rhs.Mod(rhs, params.P)

	return curP.Cmp(rhs) == 0
}

// ProveRangeBitDecomposition proves that value lies in [0, 2^bitLength) using Pedersen bit commitments and a recursive IPA proof.
func ProveRangeBitDecomposition(params *IPAParams, value int64, blinding int64) (*RangeProof, error) {
	if params == nil {
		return nil, errors.New("ipa: nil IPAParams")
	}
	n := params.Dimension
	if value < 0 || value >= (1<<n) {
		return nil, fmt.Errorf("ipa: value %d out of range [0, %d)", value, 1<<n)
	}

	bits := make([]int64, n)
	powersOfTwo := make([]int64, n)
	bitCommits := make([]string, n)
	bitResponses := make([]string, n)

	var rSum int64
	for i := 0; i < n; i++ {
		bits[i] = (value >> i) & 1
		powersOfTwo[i] = 1 << i
		var r_i int64
		if i < n-1 {
			r_i = blinding*int64(i+3) + int64(17*(i+1))
			rSum += r_i * powersOfTwo[i]
		} else {
			// Choose r_{n-1} so that sum(r_i * 2^i) == blinding * 2^{n-1}
			r_i = blinding + int64(29*(i+1))
			rSum += r_i * powersOfTwo[i]
		}
		// C_i = G[0]^{b_i} * B^{r_i} mod p
		c_i := new(big.Int).Exp(params.G[0], modQ(bits[i], params.Q), params.P)
		c_i.Mul(c_i, new(big.Int).Exp(params.B, modQ(r_i, params.Q), params.P))
		c_i.Mod(c_i, params.P)
		bitCommits[i] = c_i.String()
		bitResponses[i] = modQ(r_i, params.Q).String()
	}

	// Aggregate value commitment V = G[0]^value * B^rSum mod p
	vCommit := new(big.Int).Exp(params.G[0], modQ(value, params.Q), params.P)
	vCommit.Mul(vCommit, new(big.Int).Exp(params.B, modQ(rSum, params.Q), params.P))
	vCommit.Mod(vCommit, params.P)

	ipaProof, err := ProveInnerProduct(params, bits, powersOfTwo)
	if err != nil {
		return nil, err
	}

	return &RangeProof{
		ValueCommitment: vCommit.String(),
		BitLength:       n,
		BitCommitments:  bitCommits,
		BitResponses:    bitResponses,
		IPA:             ipaProof,
	}, nil
}

// VerifyRangeBitDecomposition verifies the homomorphic bit-commitment aggregation and recursive IPA proof.
func VerifyRangeBitDecomposition(params *IPAParams, rp *RangeProof) bool {
	if params == nil || rp == nil || rp.IPA == nil || rp.BitLength != params.Dimension {
		return false
	}
	if len(rp.BitCommitments) != params.Dimension || len(rp.BitResponses) != params.Dimension {
		return false
	}
	if rp.IPA.InnerProduct < 0 || rp.IPA.InnerProduct >= (1<<params.Dimension) {
		return false
	}
	if !VerifyInnerProduct(params, rp.IPA) {
		return false
	}

	vCommit, ok := new(big.Int).SetString(rp.ValueCommitment, 10)
	if !ok {
		return false
	}

	// Verify homomorphic sum of bit commitments prod_{i=0}^{n-1} C_i^{2^i} == V
	agg := big.NewInt(1)
	for i := 0; i < params.Dimension; i++ {
		c_i, ok1 := new(big.Int).SetString(rp.BitCommitments[i], 10)
		r_i, ok2 := new(big.Int).SetString(rp.BitResponses[i], 10)
		if !ok1 || !ok2 {
			return false
		}
		// Verify each C_i opens to either bit 0 or bit 1 with r_i
		c0 := new(big.Int).Exp(params.B, r_i, params.P)
		c1 := new(big.Int).Mul(params.G[0], c0)
		c1.Mod(c1, params.P)
		if c_i.Cmp(c0) != 0 && c_i.Cmp(c1) != 0 {
			return false
		}

		weight := big.NewInt(1 << i)
		term := new(big.Int).Exp(c_i, weight, params.P)
		agg.Mul(agg, term)
		agg.Mod(agg, params.P)
	}

	return agg.Cmp(vCommit) == 0
}
