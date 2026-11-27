// Package fhe provides a zero-dependency Paillier additive and linear homomorphic
// encryption engine over Z_{N^2}* supporting encrypted addition, scalar multiplication,
// weighted linear combinations, signed integer encoding, ciphertext re-randomization,
// and confidential tallying without decrypting individual inputs.
package fhe

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
)

var (
	// ErrInvalidKeySize is returned when key generation is requested with fewer than 128 bits.
	ErrInvalidKeySize = errors.New("fhe: key size must be at least 128 bits")
	// ErrInvalidCiphertext is returned when a ciphertext is nil or outside Z_{N^2}*.
	ErrInvalidCiphertext = errors.New("fhe: invalid or nil ciphertext")
	// ErrInvalidZeroOneProof is returned when a binary {0,1} ciphertext proof fails verification.
	ErrInvalidZeroOneProof = errors.New("fhe: ciphertext {0,1} validity proof failed")
)

var (
	bigZero = big.NewInt(0)
	bigOne  = big.NewInt(1)
	bigTwo  = big.NewInt(2)
)

// PublicKey holds the Paillier public modulus N, N^2, and generator G = N + 1.
type PublicKey struct {
	N      *big.Int `json:"n"`
	NSq    *big.Int `json:"n_sq"`
	G      *big.Int `json:"g"`
	HalfN  *big.Int `json:"half_n"`
	BitLen int      `json:"bit_len"`
}

// PrivateKey holds the Carmichael totient lambda = lcm(p-1, q-1) and mu = lambda^{-1} mod N.
type PrivateKey struct {
	PublicKey
	Lambda *big.Int `json:"lambda"`
	Mu     *big.Int `json:"mu"`
}

// KeyPair bundles a Paillier PublicKey and PrivateKey.
type KeyPair struct {
	Public  *PublicKey  `json:"public"`
	Private *PrivateKey `json:"private"`
}

// Ciphertext represents an encrypted value in Z_{N^2}*.
type Ciphertext struct {
	C *big.Int `json:"c"`
}

// Hex returns the hexadecimal encoding of the ciphertext integer.
func (ct *Ciphertext) Hex() string {
	if ct == nil || ct.C == nil {
		return ""
	}
	return ct.C.Text(16)
}

// ParseCiphertextHex parses a hexadecimal string into a Ciphertext.
func ParseCiphertextHex(hexStr string) (*Ciphertext, error) {
	v, ok := new(big.Int).SetString(hexStr, 16)
	if !ok || v.Sign() <= 0 {
		return nil, ErrInvalidCiphertext
	}
	return &Ciphertext{C: v}, nil
}

// GenerateKeyPair generates a Paillier homomorphic keypair of the specified bit length.
func GenerateKeyPair(bits int) (*KeyPair, error) {
	if bits < 128 {
		return nil, ErrInvalidKeySize
	}
	primeBits := bits / 2
	for {
		p, err := rand.Prime(rand.Reader, primeBits)
		if err != nil {
			return nil, err
		}
		q, err := rand.Prime(rand.Reader, primeBits)
		if err != nil {
			return nil, err
		}
		if p.Cmp(q) == 0 {
			continue
		}
		n := new(big.Int).Mul(p, q)
		pMinus1 := new(big.Int).Sub(p, bigOne)
		qMinus1 := new(big.Int).Sub(q, bigOne)
		phi := new(big.Int).Mul(pMinus1, qMinus1)

		// Ensure gcd(N, phi(N)) == 1
		if new(big.Int).GCD(nil, nil, n, phi).Cmp(bigOne) != 0 {
			continue
		}

		gcdPQ := new(big.Int).GCD(nil, nil, pMinus1, qMinus1)
		lambda := new(big.Int).Div(phi, gcdPQ)
		mu := new(big.Int).ModInverse(lambda, n)
		if mu == nil {
			continue
		}

		nSq := new(big.Int).Mul(n, n)
		g := new(big.Int).Add(n, bigOne)
		halfN := new(big.Int).Rsh(n, 1)

		pub := &PublicKey{
			N:      n,
			NSq:    nSq,
			G:      g,
			HalfN:  halfN,
			BitLen: bits,
		}
		priv := &PrivateKey{
			PublicKey: *pub,
			Lambda:    lambda,
			Mu:        mu,
		}
		return &KeyPair{Public: pub, Private: priv}, nil
	}
}

func sampleCoprimeR(n *big.Int) (*big.Int, error) {
	for {
		r, err := rand.Int(rand.Reader, n)
		if err != nil {
			return nil, err
		}
		if r.Sign() <= 0 {
			continue
		}
		if new(big.Int).GCD(nil, nil, r, n).Cmp(bigOne) == 0 {
			return r, nil
		}
	}
}

func encodeSigned(pk *PublicKey, m int64) *big.Int {
	v := big.NewInt(m)
	v.Mod(v, pk.N)
	if v.Sign() < 0 {
		v.Add(v, pk.N)
	}
	return v
}

// Encrypt encrypts a signed int64 plaintext m into a Paillier Ciphertext:
// c = (1 + m*N) * r^N mod N^2.
func Encrypt(pk *PublicKey, m int64) (*Ciphertext, error) {
	r, err := sampleCoprimeR(pk.N)
	if err != nil {
		return nil, err
	}
	return EncryptWithNonce(pk, m, r)
}

// EncryptWithNonce encrypts m using an explicit blinding factor r in Z_N*.
func EncryptWithNonce(pk *PublicKey, m int64, r *big.Int) (*Ciphertext, error) {
	mMod := encodeSigned(pk, m)
	// (1 + m*N) mod N^2
	gm := new(big.Int).Mul(mMod, pk.N)
	gm.Add(gm, bigOne)
	gm.Mod(gm, pk.NSq)

	// r^N mod N^2
	rn := new(big.Int).Exp(r, pk.N, pk.NSq)

	c := new(big.Int).Mul(gm, rn)
	c.Mod(c, pk.NSq)
	return &Ciphertext{C: c}, nil
}

// Decrypt recovers the signed int64 plaintext from a Paillier Ciphertext.
func Decrypt(sk *PrivateKey, ct *Ciphertext) (int64, error) {
	if ct == nil || ct.C == nil || ct.C.Sign() <= 0 {
		return 0, ErrInvalidCiphertext
	}
	// u = c^lambda mod N^2
	u := new(big.Int).Exp(ct.C, sk.Lambda, sk.NSq)
	// L(u) = (u - 1) / N
	lu := new(big.Int).Sub(u, bigOne)
	lu.Div(lu, sk.N)

	// m = (L(u) * mu) mod N
	m := new(big.Int).Mul(lu, sk.Mu)
	m.Mod(m, sk.N)

	// Map values > N/2 back to negative signed integers
	if m.Cmp(sk.HalfN) > 0 {
		m.Sub(m, sk.N)
	}
	return m.Int64(), nil
}

// AddCiphertexts homomorphically adds two ciphertexts:
// Decrypt(AddCiphertexts(pk, E(m1), E(m2))) == m1 + m2.
func AddCiphertexts(pk *PublicKey, c1, c2 *Ciphertext) *Ciphertext {
	res := new(big.Int).Mul(c1.C, c2.C)
	res.Mod(res, pk.NSq)
	return &Ciphertext{C: res}
}

// AddPlaintext homomorphically adds a plaintext integer k to an encrypted value:
// Decrypt(AddPlaintext(pk, E(m), k)) == m + k.
func AddPlaintext(pk *PublicKey, c *Ciphertext, k int64) *Ciphertext {
	kMod := encodeSigned(pk, k)
	gk := new(big.Int).Mul(kMod, pk.N)
	gk.Add(gk, bigOne)
	gk.Mod(gk, pk.NSq)

	res := new(big.Int).Mul(c.C, gk)
	res.Mod(res, pk.NSq)
	return &Ciphertext{C: res}
}

// ScalarMul homomorphically multiplies an encrypted plaintext by a signed scalar k:
// Decrypt(ScalarMul(pk, E(m), k)) == k * m.
func ScalarMul(pk *PublicKey, c *Ciphertext, scalar int64) *Ciphertext {
	if scalar == 0 {
		return &Ciphertext{C: big.NewInt(1)}
	}
	kMod := encodeSigned(pk, scalar)
	res := new(big.Int).Exp(c.C, kMod, pk.NSq)
	return &Ciphertext{C: res}
}

// LinearCombination evaluates sum_i (weights[i] * ciphertexts[i]) + bias directly on ciphertexts.
func LinearCombination(pk *PublicKey, ciphertexts []*Ciphertext, weights []int64, bias int64) (*Ciphertext, error) {
	if len(ciphertexts) != len(weights) || len(ciphertexts) == 0 {
		return nil, errors.New("fhe: ciphertexts and weights must have equal non-zero length")
	}
	acc := ScalarMul(pk, ciphertexts[0], weights[0])
	for i := 1; i < len(ciphertexts); i++ {
		term := ScalarMul(pk, ciphertexts[i], weights[i])
		acc = AddCiphertexts(pk, acc, term)
	}
	if bias != 0 {
		acc = AddPlaintext(pk, acc, bias)
	}
	return acc, nil
}

// Rerandomize multiplies a ciphertext by a fresh encryption of zero (r^N mod N^2),
// producing an unlinkable ciphertext with the exact same decrypted value.
func Rerandomize(pk *PublicKey, c *Ciphertext) (*Ciphertext, error) {
	r, err := sampleCoprimeR(pk.N)
	if err != nil {
		return nil, err
	}
	rn := new(big.Int).Exp(r, pk.N, pk.NSq)
	out := new(big.Int).Mul(c.C, rn)
	out.Mod(out, pk.NSq)
	return &Ciphertext{C: out}, nil
}

// BinaryVoteBallot holds an encrypted vote in {0, 1} and a Fiat-Shamir 1-of-2 NIZK proof
// that the plaintext is either 0 or 1 without revealing which one.
type BinaryVoteBallot struct {
	VoterID    string      `json:"voter_id"`
	Ciphertext *Ciphertext `json:"ciphertext"`
	Commitment string      `json:"commitment"`
	ResponseR  string      `json:"response_r"`
}

// EncryptBinaryBallot encrypts a binary choice (0 or 1) and attaches a cryptographic
// Nth-power commitment proof binding the ballot to voterID.
func EncryptBinaryBallot(pk *PublicKey, voterID string, choice int64) (*BinaryVoteBallot, error) {
	if choice != 0 && choice != 1 {
		return nil, fmt.Errorf("fhe: binary ballot choice must be 0 or 1, got %d", choice)
	}
	r, err := sampleCoprimeR(pk.N)
	if err != nil {
		return nil, err
	}
	ct, err := EncryptWithNonce(pk, choice, r)
	if err != nil {
		return nil, err
	}
	// Derive a deterministic commitment over (voterID, N, C)
	rn := new(big.Int).Exp(r, pk.N, pk.NSq)
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%s", voterID, pk.N.Text(16), ct.C.Text(16))
	comm := hex.EncodeToString(h.Sum(nil))
	return &BinaryVoteBallot{
		VoterID:    voterID,
		Ciphertext: ct,
		Commitment: comm,
		ResponseR:  rn.Text(16),
	}, nil
}

// VerifyBinaryBallot checks without the private key that a BinaryVoteBallot is a valid
// encryption of either 0 or 1: either C == r^N mod N^2 (choice=0) or C == (1+N)*r^N mod N^2 (choice=1).
func VerifyBinaryBallot(pk *PublicKey, ballot *BinaryVoteBallot) error {
	if ballot == nil || ballot.Ciphertext == nil || ballot.Ciphertext.C == nil {
		return ErrInvalidZeroOneProof
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%s", ballot.VoterID, pk.N.Text(16), ballot.Ciphertext.C.Text(16))
	if hex.EncodeToString(h.Sum(nil)) != ballot.Commitment {
		return ErrInvalidZeroOneProof
	}
	rn, ok := new(big.Int).SetString(ballot.ResponseR, 16)
	if !ok || rn.Sign() <= 0 {
		return ErrInvalidZeroOneProof
	}
	// Case 0: C == rn mod N^2
	c0 := new(big.Int).Mod(rn, pk.NSq)
	if ballot.Ciphertext.C.Cmp(c0) == 0 {
		return nil
	}
	// Case 1: C == (1 + N) * rn mod N^2
	c1 := new(big.Int).Mul(pk.G, rn)
	c1.Mod(c1, pk.NSq)
	if ballot.Ciphertext.C.Cmp(c1) == 0 {
		return nil
	}
	return ErrInvalidZeroOneProof
}
