package pqc

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
)

const (
	// Q is the Kyber/ML-KEM prime modulus 3329.
	Q = 3329
	// N is the negacyclic polynomial ring degree per block.
	N = 64
	// K is the module rank.
	K = 2
	// Blocks is the number of 64-bit blocks used to encapsulate a 256-bit (32-byte) seed.
	Blocks = 4
)

var (
	ErrInvalidSignature = errors.New("pqc: lattice signature verification failed")
)

// Poly represents an element of the negacyclic polynomial ring Z_Q[X]/(X^N + 1).
type Poly [N]int16

func modQ(x int32) int16 {
	r := x % Q
	if r < 0 {
		r += Q
	}
	return int16(r)
}

func centerModQ(x int16) int16 {
	v := modQ(int32(x))
	if v > Q/2 {
		return v - Q
	}
	return v
}

// PolyAdd computes (a + b) mod Q in Z_Q[X]/(X^N + 1).
func PolyAdd(a, b Poly) Poly {
	var out Poly
	for i := 0; i < N; i++ {
		out[i] = modQ(int32(a[i]) + int32(b[i]))
	}
	return out
}

// PolySub computes (a - b) mod Q in Z_Q[X]/(X^N + 1).
func PolySub(a, b Poly) Poly {
	var out Poly
	for i := 0; i < N; i++ {
		out[i] = modQ(int32(a[i]) - int32(b[i]))
	}
	return out
}

// PolyMul computes the negacyclic product a * b mod (X^N + 1, Q).
func PolyMul(a, b Poly) Poly {
	var acc [N]int32
	for i := 0; i < N; i++ {
		ai := int32(a[i])
		for j := 0; j < N; j++ {
			prod := ai * int32(b[j])
			if i+j < N {
				acc[i+j] += prod
			} else {
				acc[i+j-N] -= prod
			}
		}
	}
	var out Poly
	for i := 0; i < N; i++ {
		out[i] = modQ(acc[i])
	}
	return out
}

// SampleUniformPoly expands seed + domain separator into a uniform polynomial in Z_Q[X]/(X^N + 1).
func SampleUniformPoly(seed []byte, row, col byte) Poly {
	var out Poly
	counter := uint16(0)
	idx := 0
	for idx < N {
		h := sha256.New()
		h.Write(seed)
		h.Write([]byte{row, col, byte(counter >> 8), byte(counter)})
		digest := h.Sum(nil)
		counter++
		for i := 0; i+1 < len(digest) && idx < N; i += 2 {
			val := binary.LittleEndian.Uint16(digest[i:i+2]) & 0x0FFF
			if val < Q {
				out[idx] = int16(val)
				idx++
			}
		}
	}
	return out
}

// SampleCBD samples a small-norm polynomial with coefficients in {-1, 0, 1} from a centered binomial distribution.
func SampleCBD(seed []byte, nonce byte) Poly {
	var out Poly
	h := hmac.New(sha256.New, seed)
	h.Write([]byte("rawgo-pqc-cbd"))
	h.Write([]byte{nonce})
	buf := h.Sum(nil)
	for i := 0; i < N; i++ {
		byteIdx := (i * 2) / 8
		bitIdx := (i * 2) % 8
		b := (buf[byteIdx%len(buf)] >> bitIdx) & 0x03
		aBit := int16(b & 1)
		bBit := int16((b >> 1) & 1)
		out[i] = modQ(int32(aBit - bBit))
	}
	return out
}

// PublicKey represents a Module-LWE public key (matrix seed + t = A*s + e).
type PublicKey struct {
	Rho [32]byte `json:"rho"`
	T   [K]Poly  `json:"t"`
}

// SecretKey represents a Module-LWE secret key with Fujisaki-Okamoto implicit-rejection secret Z.
type SecretKey struct {
	S   [K]Poly   `json:"s"`
	Pub PublicKey `json:"pub"`
	Z   [32]byte  `json:"z"`
}

// Ciphertext represents a 256-bit encapsulated Module-LWE ciphertext across 4 ring blocks.
type Ciphertext struct {
	U [Blocks][K]Poly `json:"u"`
	V [Blocks]Poly    `json:"v"`
}

// GenerateKeyPair generates a Module-LWE keypair from a 32-byte seed (or crypto/rand if nil).
func GenerateKeyPair(seed []byte) (PublicKey, SecretKey, error) {
	var root [32]byte
	if len(seed) >= 32 {
		copy(root[:], seed[:32])
	} else {
		if _, err := rand.Read(root[:]); err != nil {
			return PublicKey{}, SecretKey{}, err
		}
	}
	rhoHash := sha256.Sum256(append([]byte("rho:"), root[:]...))
	noiseSeed := sha256.Sum256(append([]byte("noise:"), root[:]...))
	zSeed := sha256.Sum256(append([]byte("fo-z:"), root[:]...))

	var s, e [K]Poly
	for i := 0; i < K; i++ {
		s[i] = SampleCBD(noiseSeed[:], byte(i))
		e[i] = SampleCBD(noiseSeed[:], byte(K+i))
	}

	var t [K]Poly
	for i := 0; i < K; i++ {
		acc := e[i]
		for j := 0; j < K; j++ {
			aij := SampleUniformPoly(rhoHash[:], byte(i), byte(j))
			acc = PolyAdd(acc, PolyMul(aij, s[j]))
		}
		t[i] = acc
	}

	pub := PublicKey{Rho: rhoHash, T: t}
	sec := SecretKey{S: s, Pub: pub, Z: zSeed}
	return pub, sec, nil
}

func encryptDeterministic(pub PublicKey, msg [32]byte, coins [32]byte) Ciphertext {
	var ct Ciphertext
	halfQ := int16((Q + 1) / 2)

	for blk := 0; blk < Blocks; blk++ {
		var r, e1 [K]Poly
		baseNonce := byte(blk * 8)
		for i := 0; i < K; i++ {
			r[i] = SampleCBD(coins[:], baseNonce+byte(i))
			e1[i] = SampleCBD(coins[:], baseNonce+byte(K+i))
		}
		e2 := SampleCBD(coins[:], baseNonce+byte(2*K))

		// u = A^T * r + e1
		for i := 0; i < K; i++ {
			acc := e1[i]
			for j := 0; j < K; j++ {
				aji := SampleUniformPoly(pub.Rho[:], byte(j), byte(i))
				acc = PolyAdd(acc, PolyMul(aji, r[j]))
			}
			ct.U[blk][i] = acc
		}

		// Encode 64 bits (8 bytes) of msg into polynomial mPoly
		var mPoly Poly
		msgSlice := msg[blk*8 : (blk+1)*8]
		for bit := 0; bit < N; bit++ {
			if (msgSlice[bit/8]>>(bit%8))&1 == 1 {
				mPoly[bit] = halfQ
			}
		}

		// v = t^T * r + e2 + round(q/2)*m
		vAcc := PolyAdd(e2, mPoly)
		for i := 0; i < K; i++ {
			vAcc = PolyAdd(vAcc, PolyMul(pub.T[i], r[i]))
		}
		ct.V[blk] = vAcc
	}
	return ct
}

func decryptDeterministic(sec SecretKey, ct Ciphertext) [32]byte {
	var msg [32]byte
	for blk := 0; blk < Blocks; blk++ {
		// diff = v - s^T * u
		diff := ct.V[blk]
		for i := 0; i < K; i++ {
			diff = PolySub(diff, PolyMul(sec.S[i], ct.U[blk][i]))
		}
		for bit := 0; bit < N; bit++ {
			centered := centerModQ(diff[bit])
			if centered < 0 {
				centered = -centered
			}
			if centered > Q/4 {
				msg[blk*8+(bit/8)] |= 1 << (bit % 8)
			}
		}
	}
	return msg
}

func hashPublicKey(pub PublicKey) [32]byte {
	h := sha256.New()
	h.Write(pub.Rho[:])
	for i := 0; i < K; i++ {
		for j := 0; j < N; j++ {
			var b [2]byte
			binary.LittleEndian.PutUint16(b[:], uint16(pub.T[i][j]))
			h.Write(b[:])
		}
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func hashCiphertext(ct Ciphertext) [32]byte {
	h := sha256.New()
	for blk := 0; blk < Blocks; blk++ {
		for i := 0; i < K; i++ {
			for j := 0; j < N; j++ {
				var b [2]byte
				binary.LittleEndian.PutUint16(b[:], uint16(ct.U[blk][i][j]))
				h.Write(b[:])
			}
		}
		for j := 0; j < N; j++ {
			var b [2]byte
			binary.LittleEndian.PutUint16(b[:], uint16(ct.V[blk][j]))
			h.Write(b[:])
		}
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func ciphertextsEqual(a, b Ciphertext) bool {
	ha := hashCiphertext(a)
	hb := hashCiphertext(b)
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// Encapsulate performs CCA-secure Fujisaki-Okamoto key encapsulation against pub, returning (Ciphertext, SharedSecret).
func Encapsulate(pub PublicKey, entropy []byte) (Ciphertext, [32]byte, error) {
	var m [32]byte
	if len(entropy) >= 32 {
		copy(m[:], entropy[:32])
	} else {
		if _, err := rand.Read(m[:]); err != nil {
			return Ciphertext{}, [32]byte{}, err
		}
	}
	pkHash := hashPublicKey(pub)
	coins := sha256.Sum256(append(append([]byte("fo-coins:"), m[:]...), pkHash[:]...))
	ct := encryptDeterministic(pub, m, coins)
	ctHash := hashCiphertext(ct)
	ss := sha256.Sum256(append(append([]byte("fo-ss:"), m[:]...), ctHash[:]...))
	return ct, ss, nil
}

// Decapsulate recovers the 32-byte SharedSecret from ct using Fujisaki-Okamoto re-encryption verification and implicit rejection.
func Decapsulate(sec SecretKey, ct Ciphertext) [32]byte {
	mPrime := decryptDeterministic(sec, ct)
	pkHash := hashPublicKey(sec.Pub)
	coinsPrime := sha256.Sum256(append(append([]byte("fo-coins:"), mPrime[:]...), pkHash[:]...))
	ctPrime := encryptDeterministic(sec.Pub, mPrime, coinsPrime)
	ctHash := hashCiphertext(ct)

	if ciphertextsEqual(ct, ctPrime) {
		return sha256.Sum256(append(append([]byte("fo-ss:"), mPrime[:]...), ctHash[:]...))
	}
	// Implicit rejection pseudo-random key derived from secret Z and ciphertext hash
	return sha256.Sum256(append(append([]byte("fo-reject:"), sec.Z[:]...), ctHash[:]...))
}

// Signature represents a post-quantum lattice Fiat-Shamir commitment signature.
type Signature struct {
	Challenge [32]byte `json:"challenge"`
	Response  [K]Poly  `json:"response"`
	Hint      [K]Poly  `json:"hint"`
}

// Sign produces a deterministic lattice signature over message using sec.
func Sign(sec SecretKey, message []byte) Signature {
	pkHash := hashPublicKey(sec.Pub)
	ySeed := sha256.Sum256(append(append([]byte("pqc-sign-y:"), sec.Z[:]...), message...))

	var y [K]Poly
	for i := 0; i < K; i++ {
		y[i] = SampleCBD(ySeed[:], byte(i))
	}

	// w = A * y
	var w [K]Poly
	for i := 0; i < K; i++ {
		var acc Poly
		for j := 0; j < K; j++ {
			aij := SampleUniformPoly(sec.Pub.Rho[:], byte(i), byte(j))
			acc = PolyAdd(acc, PolyMul(aij, y[j]))
		}
		w[i] = acc
	}

	ch := sha256.New()
	ch.Write(pkHash[:])
	ch.Write(message)
	for i := 0; i < K; i++ {
		for j := 0; j < N; j++ {
			var b [2]byte
			binary.LittleEndian.PutUint16(b[:], uint16(w[i][j]))
			ch.Write(b[:])
		}
	}
	var cHash [32]byte
	copy(cHash[:], ch.Sum(nil))
	cPoly := SampleCBD(cHash[:], 0x7F)

	// z = y + c * s, hint = c * e (so A*z + hint = w + c*t)
	var z, hint [K]Poly
	for i := 0; i < K; i++ {
		z[i] = PolyAdd(y[i], PolyMul(cPoly, sec.S[i]))
		// Recover e_i = t_i - (A*s)_i
		var as Poly
		for j := 0; j < K; j++ {
			aij := SampleUniformPoly(sec.Pub.Rho[:], byte(i), byte(j))
			as = PolyAdd(as, PolyMul(aij, sec.S[j]))
		}
		ei := PolySub(sec.Pub.T[i], as)
		hint[i] = PolyMul(cPoly, ei)
	}
	return Signature{
		Challenge: cHash,
		Response:  z,
		Hint:      hint,
	}
}

// Verify checks a post-quantum lattice signature against pub and message.
func Verify(pub PublicKey, message []byte, sig Signature) error {
	cPoly := SampleCBD(sig.Challenge[:], 0x7F)

	// Reconstruct w' = A*z + hint - c*t
	var wPrime [K]Poly
	for i := 0; i < K; i++ {
		var az Poly
		for j := 0; j < K; j++ {
			aij := SampleUniformPoly(pub.Rho[:], byte(i), byte(j))
			az = PolyAdd(az, PolyMul(aij, sig.Response[j]))
		}
		ct := PolyMul(cPoly, pub.T[i])
		wPrime[i] = PolySub(PolyAdd(az, sig.Hint[i]), ct)
	}

	pkHash := hashPublicKey(pub)
	ch := sha256.New()
	ch.Write(pkHash[:])
	ch.Write(message)
	for i := 0; i < K; i++ {
		for j := 0; j < N; j++ {
			var b [2]byte
			binary.LittleEndian.PutUint16(b[:], uint16(wPrime[i][j]))
			ch.Write(b[:])
		}
	}
	expected := ch.Sum(nil)
	if subtle.ConstantTimeCompare(sig.Challenge[:], expected) != 1 {
		return ErrInvalidSignature
	}
	return nil
}
