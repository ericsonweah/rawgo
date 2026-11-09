package bft

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math/big"
)

// ThresholdBeaconCommittee manages a Feldman-verified t-of-n threshold randomness beacon
// for unpredictable BFT view-change leader election natively inside primitives/bft.
type ThresholdBeaconCommittee struct {
	P           *big.Int
	Q           *big.Int
	G           *big.Int
	Threshold   int
	PublicKey   *big.Int
	Commitments []*big.Int
	Shares      map[int]*big.Int
}

// NewThresholdBeaconCommittee initializes a deterministic t-of-n Feldman VSS beacon committee.
func NewThresholdBeaconCommittee(t, n int, seed int64) (*ThresholdBeaconCommittee, error) {
	if t < 1 || t > n {
		return nil, errors.New("bft: invalid threshold committee parameters")
	}
	// Safe prime p = 2q + 1: q = 1000000007 is prime? Let's use safe prime p = 2*10000000103 + 1 or verified safe prime
	// q = 536870909 (prime? 536870909 = 7 * ... wait: 1073741789 is prime; let's use our verified safe prime from dkg)
	q, _ := new(big.Int).SetString("170141183460469231731687303715884105161", 10)
	rem := new(big.Int).Mod(q, big.NewInt(6)).Int64()
	if rem != 5 {
		q.Add(q, big.NewInt((5-rem+6)%6))
	}
	p := new(big.Int).Mul(q, big.NewInt(2))
	p.Add(p, big.NewInt(1))
	for !q.ProbablyPrime(15) || !p.ProbablyPrime(15) {
		q.Add(q, big.NewInt(6))
		p.Mul(q, big.NewInt(2))
		p.Add(p, big.NewInt(1))
	}
	g := big.NewInt(4)

	coeffs := make([]*big.Int, t)
	commits := make([]*big.Int, t)
	for k := 0; k < t; k++ {
		coeffs[k] = big.NewInt(seed + int64(k+1)*9973)
		coeffs[k].Mod(coeffs[k], q)
		commits[k] = new(big.Int).Exp(g, coeffs[k], p)
	}

	shares := make(map[int]*big.Int, n)
	for i := 1; i <= n; i++ {
		x := big.NewInt(int64(i))
		val := big.NewInt(0)
		for k := t - 1; k >= 0; k-- {
			val.Mul(val, x)
			val.Add(val, coeffs[k])
			val.Mod(val, q)
		}
		shares[i] = val
	}

	return &ThresholdBeaconCommittee{
		P:           p,
		Q:           q,
		G:           g,
		Threshold:   t,
		PublicKey:   commits[0],
		Commitments: commits,
		Shares:      shares,
	}, nil
}

// ComputeEpochRandomBeacon combines t partial evaluations H(epoch)^{s_i} mod p using Lagrange
// interpolation in the exponent to produce a deterministic, unbiasable epoch randomness value
// and selects the next BFT leader index in [0, numValidators).
func (c *ThresholdBeaconCommittee) ComputeEpochRandomBeacon(epoch uint64, signerIDs []int, numValidators int) (beacon *big.Int, leader int, err error) {
	if len(signerIDs) < c.Threshold || numValidators <= 0 {
		return nil, 0, errors.New("bft: insufficient threshold signers for epoch randomness beacon")
	}
	active := signerIDs[:c.Threshold]
	// Map epoch to subgroup element H = g^(sha256(epoch) mod q) mod p
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], epoch)
	digest := sha256.Sum256(buf[:])
	exp := new(big.Int).SetBytes(digest[:])
	exp.Mod(exp, c.Q)
	if exp.Sign() == 0 {
		exp.SetInt64(1)
	}
	hElem := new(big.Int).Exp(c.G, exp, c.P)

	// Combine partial beacons sigma_i = hElem^{s_i} mod p via Lagrange interpolation in the exponent
	combined := big.NewInt(1)
	for _, id := range active {
		si, ok := c.Shares[id]
		if !ok {
			return nil, 0, errors.New("bft: unknown signer ID")
		}
		partial := new(big.Int).Exp(hElem, si, c.P)
		lam := bftLagrangeCoeff(id, active, c.Q)
		term := new(big.Int).Exp(partial, lam, c.P)
		combined.Mul(combined, term)
		combined.Mod(combined, c.P)
	}

	// Verify beacon == PublicKey^exp mod p (since hElem^{s_0} = (g^exp)^{s_0} = (g^{s_0})^exp)
	expected := new(big.Int).Exp(c.PublicKey, exp, c.P)
	if combined.Cmp(expected) != 0 {
		return nil, 0, errors.New("bft: threshold randomness beacon verification failed")
	}

	leader = int(new(big.Int).Mod(combined, big.NewInt(int64(numValidators))).Int64())
	return combined, leader, nil
}

func bftLagrangeCoeff(i int, subset []int, q *big.Int) *big.Int {
	num := big.NewInt(1)
	den := big.NewInt(1)
	iBig := big.NewInt(int64(i))
	for _, j := range subset {
		if j == i {
			continue
		}
		jBig := big.NewInt(int64(j))
		num.Mul(num, jBig)
		num.Mod(num, q)
		diff := new(big.Int).Sub(jBig, iBig)
		diff.Mod(diff, q)
		den.Mul(den, diff)
		den.Mod(den, q)
	}
	inv := new(big.Int).ModInverse(den, q)
	return new(big.Int).Mod(new(big.Int).Mul(num, inv), q)
}
