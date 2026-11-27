package crypto

import (
	"crypto/rand"
	"errors"
	"math/big"
)

// Origin: RawGo Paillier Homomorphic Tally Aggregator (synchronized with primitives/fhe).
// Maintains standalone independence of primitives/crypto while providing additive and
// scalar-multiplicative homomorphic aggregation over Z_{N^2}*.

var (
	fheBigOne = big.NewInt(1)
)

// PaillierTallyKey holds the public and private parameters for homomorphic tally aggregation in crypto.
type PaillierTallyKey struct {
	N      *big.Int `json:"n"`
	NSq    *big.Int `json:"n_sq"`
	HalfN  *big.Int `json:"half_n"`
	Lambda *big.Int `json:"lambda"`
	Mu     *big.Int `json:"mu"`
}

// GeneratePaillierTallyKey generates a Paillier homomorphic key of the given bit size.
func GeneratePaillierTallyKey(bits int) (*PaillierTallyKey, error) {
	if bits < 128 {
		return nil, errors.New("crypto/fhe: key size must be >= 128 bits")
	}
	half := bits / 2
	for {
		p, err := rand.Prime(rand.Reader, half)
		if err != nil {
			return nil, err
		}
		q, err := rand.Prime(rand.Reader, half)
		if err != nil {
			return nil, err
		}
		if p.Cmp(q) == 0 {
			continue
		}
		n := new(big.Int).Mul(p, q)
		p1 := new(big.Int).Sub(p, fheBigOne)
		q1 := new(big.Int).Sub(q, fheBigOne)
		phi := new(big.Int).Mul(p1, q1)
		if new(big.Int).GCD(nil, nil, n, phi).Cmp(fheBigOne) != 0 {
			continue
		}
		gcdPQ := new(big.Int).GCD(nil, nil, p1, q1)
		lambda := new(big.Int).Div(phi, gcdPQ)
		mu := new(big.Int).ModInverse(lambda, n)
		if mu == nil {
			continue
		}
		return &PaillierTallyKey{
			N:      n,
			NSq:    new(big.Int).Mul(n, n),
			HalfN:  new(big.Int).Rsh(n, 1),
			Lambda: lambda,
			Mu:     mu,
		}, nil
	}
}

// EncryptValue encrypts a signed int64 value under the Paillier public key N.
func (k *PaillierTallyKey) EncryptValue(val int64) (*big.Int, error) {
	m := big.NewInt(val)
	m.Mod(m, k.N)
	if m.Sign() < 0 {
		m.Add(m, k.N)
	}
	gm := new(big.Int).Mul(m, k.N)
	gm.Add(gm, fheBigOne)
	gm.Mod(gm, k.NSq)

	var r *big.Int
	for {
		cand, err := rand.Int(rand.Reader, k.N)
		if err != nil {
			return nil, err
		}
		if cand.Sign() > 0 && new(big.Int).GCD(nil, nil, cand, k.N).Cmp(fheBigOne) == 0 {
			r = cand
			break
		}
	}
	rn := new(big.Int).Exp(r, k.N, k.NSq)
	c := new(big.Int).Mul(gm, rn)
	c.Mod(c, k.NSq)
	return c, nil
}

// AggregateCiphertexts multiplies ciphertexts modulo N^2 to homomorphically sum their plaintexts.
func (k *PaillierTallyKey) AggregateCiphertexts(ciphertexts ...*big.Int) *big.Int {
	acc := big.NewInt(1)
	for _, ct := range ciphertexts {
		if ct == nil {
			continue
		}
		acc.Mul(acc, ct)
		acc.Mod(acc, k.NSq)
	}
	return acc
}

// DecryptValue recovers the signed int64 plaintext from an aggregated Paillier ciphertext.
func (k *PaillierTallyKey) DecryptValue(ct *big.Int) int64 {
	u := new(big.Int).Exp(ct, k.Lambda, k.NSq)
	lu := new(big.Int).Sub(u, fheBigOne)
	lu.Div(lu, k.N)
	m := new(big.Int).Mul(lu, k.Mu)
	m.Mod(m, k.N)
	if m.Cmp(k.HalfN) > 0 {
		m.Sub(m, k.N)
	}
	return m.Int64()
}
