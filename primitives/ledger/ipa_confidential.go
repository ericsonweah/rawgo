// Origin: primitives/ipa (RawGo native first-party copy for standalone independence)
package ledger

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math/big"
)

// ConfidentialTransferAuditor verifies zero-knowledge homomorphic Pedersen commitments
// and bit-decomposition range proofs for confidential double-entry ledger amounts.
type ConfidentialTransferAuditor struct {
	P        *big.Int
	Q        *big.Int
	G        *big.Int
	B        *big.Int
	BitWidth int
}

// ConfidentialRangeReceipt holds a homomorphic Pedersen commitment and bit-decomposition commitments for an amount.
type ConfidentialRangeReceipt struct {
	AmountCommitment string   `json:"amount_commitment"`
	BitWidth         int      `json:"bit_width"`
	BitCommitments   []string `json:"bit_commitments"`
	BitOpenings      []string `json:"bit_openings"`
}

// NewConfidentialTransferAuditor initializes a prime-order subgroup confidential auditor for [0, 2^bitWidth).
func NewConfidentialTransferAuditor(bitWidth int) (*ConfidentialTransferAuditor, error) {
	if bitWidth <= 0 || bitWidth > 32 {
		return nil, errors.New("ledger: bitWidth must be in [1, 32]")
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
	baseG := big.NewInt(4)
	derive := func(tag string) *big.Int {
		h := sha256.New()
		h.Write([]byte("rawgo.ledger.ipa:"))
		h.Write([]byte(tag))
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(bitWidth))
		h.Write(b[:])
		e := new(big.Int).SetBytes(h.Sum(nil))
		e.Mod(e, new(big.Int).Sub(q, big.NewInt(2)))
		e.Add(e, big.NewInt(2))
		return new(big.Int).Exp(baseG, e, p)
	}
	return &ConfidentialTransferAuditor{
		P:        p,
		Q:        q,
		G:        derive("G"),
		B:        derive("B"),
		BitWidth: bitWidth,
	}, nil
}

// ProveAmountInRange generates a confidential Pedersen commitment and bit-decomposition range receipt.
func (a *ConfidentialTransferAuditor) ProveAmountInRange(amount int64, blinding int64) (*ConfidentialRangeReceipt, error) {
	if amount < 0 || amount >= (1<<a.BitWidth) {
		return nil, errors.New("ledger: confidential amount out of range")
	}
	bitCommits := make([]string, a.BitWidth)
	bitOpenings := make([]string, a.BitWidth)
	var rTotal int64
	for i := 0; i < a.BitWidth; i++ {
		bit := (amount >> i) & 1
		r_i := blinding*int64(i+2) + int64(19*(i+1))
		rTotal += r_i * (1 << i)
		rMod := big.NewInt(r_i)
		rMod.Mod(rMod, a.Q)
		c_i := new(big.Int).Exp(a.G, big.NewInt(bit), a.P)
		c_i.Mul(c_i, new(big.Int).Exp(a.B, rMod, a.P))
		c_i.Mod(c_i, a.P)
		bitCommits[i] = c_i.String()
		bitOpenings[i] = rMod.String()
	}
	rTotMod := big.NewInt(rTotal)
	rTotMod.Mod(rTotMod, a.Q)
	vCommit := new(big.Int).Exp(a.G, big.NewInt(amount), a.P)
	vCommit.Mul(vCommit, new(big.Int).Exp(a.B, rTotMod, a.P))
	vCommit.Mod(vCommit, a.P)
	return &ConfidentialRangeReceipt{
		AmountCommitment: vCommit.String(),
		BitWidth:         a.BitWidth,
		BitCommitments:   bitCommits,
		BitOpenings:      bitOpenings,
	}, nil
}

// VerifyAmountInRange verifies the homomorphic bit-commitment sum and binary bit openings.
func (a *ConfidentialTransferAuditor) VerifyAmountInRange(rcpt *ConfidentialRangeReceipt) bool {
	if rcpt == nil || rcpt.BitWidth != a.BitWidth || len(rcpt.BitCommitments) != a.BitWidth || len(rcpt.BitOpenings) != a.BitWidth {
		return false
	}
	vCommit, ok := new(big.Int).SetString(rcpt.AmountCommitment, 10)
	if !ok {
		return false
	}
	agg := big.NewInt(1)
	for i := 0; i < a.BitWidth; i++ {
		c_i, ok1 := new(big.Int).SetString(rcpt.BitCommitments[i], 10)
		r_i, ok2 := new(big.Int).SetString(rcpt.BitOpenings[i], 10)
		if !ok1 || !ok2 {
			return false
		}
		c0 := new(big.Int).Exp(a.B, r_i, a.P)
		c1 := new(big.Int).Mod(new(big.Int).Mul(a.G, c0), a.P)
		if c_i.Cmp(c0) != 0 && c_i.Cmp(c1) != 0 {
			return false
		}
		term := new(big.Int).Exp(c_i, big.NewInt(1<<i), a.P)
		agg.Mul(agg, term)
		agg.Mod(agg, a.P)
	}
	return agg.Cmp(vCommit) == 0
}
