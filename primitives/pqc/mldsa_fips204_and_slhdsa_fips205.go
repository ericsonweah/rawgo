package pqc

import (
	"crypto"
	"crypto/hmac"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
)

// Version identifies the primitives/pqc release version.
const Version = "v0.2.0"

// ============================================================================
// 1. NIST FIPS 204 ML-DSA (ML-DSA-44, ML-DSA-65, ML-DSA-87) & Dilithium Ring
// ============================================================================

const (
	// MLDSAQ is the FIPS 204 (CRYSTALS-Dilithium) prime modulus q = 2^23 - 2^13 + 1 = 8380417.
	MLDSAQ int32 = 8380417
	// MLDSAN is the FIPS 204 cyclotomic polynomial ring degree n = 256 for Z_q[X]/(X^256 + 1).
	MLDSAN = 256
	// MLDSAD is the FIPS 204 dropped bits parameter d = 13 used in Power2Round.
	MLDSAD = 13
	// MLDSAZeta is the canonical primitive 512-th root of unity 1753 mod 8380417 in FIPS 204.
	MLDSAZeta int32 = 1753
	// MLDSAGamma2_44 is the low-order rounding range (q - 1) / 88 = 95232 for ML-DSA-44.
	MLDSAGamma2_44 int32 = (MLDSAQ - 1) / 88
	// MLDSAGamma2_65_87 is the low-order rounding range (q - 1) / 32 = 261888 for ML-DSA-65 and ML-DSA-87.
	MLDSAGamma2_65_87 int32 = (MLDSAQ - 1) / 32
)

// MLDSALevel selects one of the three NIST FIPS 204 parameter sets.
type MLDSALevel string

const (
	MLDSA44 MLDSALevel = "ML-DSA-44"
	MLDSA65 MLDSALevel = "ML-DSA-65"
	MLDSA87 MLDSALevel = "ML-DSA-87"
)

var (
	ErrUnsupportedMLDSALevel   = errors.New("pqc: unsupported ML-DSA parameter set")
	ErrMLDSAContextTooLong     = errors.New("pqc: ML-DSA domain-separation context exceeds 255 bytes")
	ErrInvalidMLDSASignature   = errors.New("pqc: ML-DSA signature verification failed")
	ErrInvalidMLDSAPublicKey   = errors.New("pqc: invalid ML-DSA public key encoding")
	ErrInvalidMLDSAPrivateKey  = errors.New("pqc: nil ML-DSA private key")
	ErrInvalidGamma2           = errors.New("pqc: unsupported ML-DSA gamma2 decomposition parameter")
	ErrUnsupportedSLHDSAParams = errors.New("pqc: unsupported SLH-DSA parameter set")
	ErrInvalidSLHDSASeed       = errors.New("pqc: SLH-DSA seed must be 48 bytes (3n) or 32 bytes")
	ErrSLHDSAContextTooLong    = errors.New("pqc: SLH-DSA domain-separation context exceeds 255 bytes")
	ErrInvalidSLHDSAPublicKey  = errors.New("pqc: invalid SLH-DSA public key length")
	ErrInvalidSLHDSASignature  = errors.New("pqc: SLH-DSA signature verification failed")
)

// MLDSAKeyPair holds a FIPS 204 ML-DSA keypair backed by Go 1.27 stdlib crypto/mldsa.
type MLDSAKeyPair struct {
	Level          MLDSALevel        `json:"level"`
	Seed           [32]byte          `json:"seed"`
	PublicKeyBytes []byte            `json:"public_key_bytes"`
	PublicKey      *mldsa.PublicKey  `json:"-"`
	PrivateKey     *mldsa.PrivateKey `json:"-"`
}

// String redacts the 32-byte FIPS 204 private xi seed from logs.
func (kp *MLDSAKeyPair) String() string {
	if kp == nil {
		return "<nil>"
	}
	return fmt.Sprintf("MLDSAKeyPair{Level:%q, [REDACTED]}", kp.Level)
}

// GoString redacts the 32-byte FIPS 204 private xi seed from %#v formatting.
func (kp *MLDSAKeyPair) GoString() string { return kp.String() }

// Zeroize scrubs the retained 32-byte xi seed and detaches the private key handle.
func (kp *MLDSAKeyPair) Zeroize() {
	if kp == nil {
		return
	}
	clear(kp.Seed[:])
	kp.PrivateKey = nil
}

func resolveMLDSAParams(level MLDSALevel) (mldsa.Parameters, error) {
	switch level {
	case MLDSA44:
		return mldsa.MLDSA44(), nil
	case MLDSA65:
		return mldsa.MLDSA65(), nil
	case MLDSA87:
		return mldsa.MLDSA87(), nil
	default:
		return mldsa.Parameters{}, ErrUnsupportedMLDSALevel
	}
}

// GenerateMLDSAKeyPair generates a fresh random FIPS 204 ML-DSA keypair for the specified security level.
func GenerateMLDSAKeyPair(level MLDSALevel) (*MLDSAKeyPair, error) {
	params, err := resolveMLDSAParams(level)
	if err != nil {
		return nil, err
	}
	sk, err := mldsa.GenerateKey(params)
	if err != nil {
		return nil, err
	}
	pk := sk.PublicKey()
	var seed [32]byte
	copy(seed[:], sk.Bytes())
	return &MLDSAKeyPair{
		Level:          level,
		Seed:           seed,
		PublicKeyBytes: pk.Bytes(),
		PublicKey:      pk,
		PrivateKey:     sk,
	}, nil
}

// DeriveMLDSAKeyPairFromSeed deterministically expands a 32-byte FIPS 204 xi seed into an ML-DSA keypair.
func DeriveMLDSAKeyPairFromSeed(level MLDSALevel, seed32 [32]byte) (*MLDSAKeyPair, error) {
	params, err := resolveMLDSAParams(level)
	if err != nil {
		return nil, err
	}
	sk, err := mldsa.NewPrivateKey(params, seed32[:])
	if err != nil {
		return nil, err
	}
	pk := sk.PublicKey()
	return &MLDSAKeyPair{
		Level:          level,
		Seed:           seed32,
		PublicKeyBytes: pk.Bytes(),
		PublicKey:      pk,
		PrivateKey:     sk,
	}, nil
}

// SignMLDSA signs message under kp with FIPS 204 domain-separation context (0..255 bytes) in either
// deterministic mode (deterministic=true) or hedged randomized mode (deterministic=false).
func SignMLDSA(kp *MLDSAKeyPair, message []byte, context string, deterministic bool) ([]byte, error) {
	if kp == nil || kp.PrivateKey == nil {
		return nil, ErrInvalidMLDSAPrivateKey
	}
	if len(context) > 255 {
		return nil, ErrMLDSAContextTooLong
	}
	var opts crypto.SignerOpts
	if context != "" {
		opts = &mldsa.Options{Context: context}
	}
	if deterministic {
		return kp.PrivateKey.SignDeterministic(message, opts)
	}
	return kp.PrivateKey.Sign(rand.Reader, message, opts)
}

// VerifyMLDSA verifies a FIPS 204 ML-DSA signature against a serialized public key, message, and context string.
func VerifyMLDSA(level MLDSALevel, publicKeyBytes, message, signature []byte, context string) error {
	if len(context) > 255 {
		return ErrMLDSAContextTooLong
	}
	params, err := resolveMLDSAParams(level)
	if err != nil {
		return err
	}
	pk, err := mldsa.NewPublicKey(params, publicKeyBytes)
	if err != nil {
		return ErrInvalidMLDSAPublicKey
	}
	var opts *mldsa.Options
	if context != "" {
		opts = &mldsa.Options{Context: context}
	}
	if err := mldsa.Verify(pk, message, signature, opts); err != nil {
		return ErrInvalidMLDSASignature
	}
	return nil
}

// MLDSAPoly represents an element of the FIPS 204 Dilithium ring R_q = Z_8380417[X]/(X^256 + 1).
type MLDSAPoly [MLDSAN]int32

// mldsaBarrettMu64 is floor((2^64 - 1) / 8380417), computed exactly by the Go compiler.
// For every uint64 x, bits.Mul64(x, mldsaBarrettMu64) yields hi in {floor(x/q) - 1, floor(x/q)},
// enabling 100% branchless, division-free constant-time modular reduction.
const mldsaBarrettMu64 uint64 = ^uint64(0) / uint64(MLDSAQ)

func barrettModQU64(x uint64) uint32 {
	const q = uint64(MLDSAQ)
	hi, _ := bits.Mul64(x, mldsaBarrettMu64)
	r := x - hi*q // guaranteed in [0, 2q]
	geMask1 := -(((q - 1) - r) >> 63)
	r -= geMask1 & q
	geMask2 := -(((q - 1) - r) >> 63)
	r -= geMask2 & q
	return uint32(r)
}

func mldsaModQ(x int64) int32 {
	// Branchless magnitude + sign extraction without variable-time IDIV.
	negMask := uint64(x >> 63) // all-1s if x < 0, else 0
	mag := (uint64(x) ^ negMask) - negMask
	rem := uint64(barrettModQU64(mag))
	// nonZeroMask is all-1s iff rem != 0.
	nonZeroMask := -((rem | -rem) >> 63)
	// If x < 0 and rem != 0, result is q - rem; otherwise rem.
	negRes := uint64(MLDSAQ) - rem
	sel := negMask & nonZeroMask
	out := (rem & ^sel) | (negRes & sel)
	return int32(out)
}

func mldsaAddModQ(a, b int32) int32 {
	sum := uint32(a) + uint32(b)
	// mask is all-1s iff sum >= MLDSAQ.
	mask := -((uint32(MLDSAQ-1) - sum) >> 31)
	return int32(sum - (mask & uint32(MLDSAQ)))
}

func mldsaSubModQ(a, b int32) int32 {
	diff := uint32(a) - uint32(b)
	// mask is all-1s iff a < b (unsigned borrow bit).
	mask := -(diff >> 31)
	return int32(diff + (mask & uint32(MLDSAQ)))
}

func mldsaMulModQ(a, b int32) int32 {
	return int32(barrettModQU64(uint64(uint32(a)) * uint64(uint32(b))))
}

func mldsaModPow(base, exp int64) int32 {
	res := int32(1)
	b := mldsaModQ(base)
	e := exp
	for e > 0 {
		if e&1 == 1 {
			res = mldsaMulModQ(res, b)
		}
		b = mldsaMulModQ(b, b)
		e >>= 1
	}
	return res
}

func bitRev8(x int) int {
	var r int
	for i := 0; i < 8; i++ {
		r = (r << 1) | ((x >> i) & 1)
	}
	return r
}

// mldsaZetas stores FIPS 204 Section 7.5 twiddle factors zetas[k] = 1753^BitRev8(k) mod 8380417.
var mldsaZetas = func() [MLDSAN]int32 {
	var tbl [MLDSAN]int32
	for k := 0; k < MLDSAN; k++ {
		tbl[k] = mldsaModPow(int64(MLDSAZeta), int64(bitRev8(k)))
	}
	return tbl
}()

// mldsaInv256 is 256^-1 mod 8380417 = 8347681.
const mldsaInv256 int32 = 8347681

// MLDSANTT256 computes the forward FIPS 204 Algorithm 41 Number-Theoretic Transform
// over Z_8380417[X]/(X^256 + 1) using branchless, division-free constant-time butterfly arithmetic.
func MLDSANTT256(w MLDSAPoly) MLDSAPoly {
	var out MLDSAPoly
	for i := 0; i < MLDSAN; i++ {
		out[i] = mldsaModQ(int64(w[i]))
	}
	m := 0
	for length := 128; length >= 1; length >>= 1 {
		for start := 0; start < MLDSAN; start += 2 * length {
			m++
			z := mldsaZetas[m]
			for j := start; j < start+length; j++ {
				t := mldsaMulModQ(z, out[j+length])
				u := out[j]
				out[j+length] = mldsaSubModQ(u, t)
				out[j] = mldsaAddModQ(u, t)
			}
		}
	}
	return out
}

// MLDSAInvNTT256 computes the inverse FIPS 204 Algorithm 42 Number-Theoretic Transform
// over Z_8380417[X]/(X^256 + 1) using branchless, division-free constant-time butterfly arithmetic.
func MLDSAInvNTT256(wHat MLDSAPoly) MLDSAPoly {
	var out MLDSAPoly
	for i := 0; i < MLDSAN; i++ {
		out[i] = mldsaModQ(int64(wHat[i]))
	}
	m := 256
	for length := 1; length < MLDSAN; length <<= 1 {
		for start := 0; start < MLDSAN; start += 2 * length {
			m--
			zNeg := MLDSAQ - mldsaZetas[m]
			for j := start; j < start+length; j++ {
				t := out[j]
				v := out[j+length]
				out[j] = mldsaAddModQ(t, v)
				out[j+length] = mldsaMulModQ(zNeg, mldsaSubModQ(t, v))
			}
		}
	}
	for j := 0; j < MLDSAN; j++ {
		out[j] = mldsaMulModQ(mldsaInv256, out[j])
	}
	return out
}

// MLDSAPolyMulNTT multiplies two Dilithium polynomials in Z_8380417[X]/(X^256 + 1) via MLDSANTT256 and MLDSAInvNTT256.
func MLDSAPolyMulNTT(a, b MLDSAPoly) MLDSAPoly {
	aHat := MLDSANTT256(a)
	bHat := MLDSANTT256(b)
	var cHat MLDSAPoly
	for i := 0; i < MLDSAN; i++ {
		cHat[i] = mldsaMulModQ(aHat[i], bHat[i])
	}
	return MLDSAInvNTT256(cHat)
}

// MLDSAPower2Round implements FIPS 204 Algorithm 35: decomposes r mod q into (r1, r0)
// with r0 in (-2^(d-1), 2^(d-1)] such that r mod q == r1 * 2^d + r0.
func MLDSAPower2Round(r int32, d int) (r1 int32, r0 int32) {
	rPlus := mldsaModQ(int64(r))
	if d <= 0 {
		return rPlus, 0
	}
	twoD := int32(1) << uint(d)
	r0 = rPlus & (twoD - 1)
	if r0 > (twoD >> 1) {
		r0 -= twoD
	}
	r1 = (rPlus - r0) >> uint(d)
	return r1, r0
}

// MLDSADecompose implements FIPS 204 Algorithm 36: decomposes r mod q into (r1, r0)
// with r0 in [-gamma2, gamma2] and (r1 * 2*gamma2 + r0) == r (mod q).
func MLDSADecompose(r, gamma2 int32) (r1 int32, r0 int32) {
	if gamma2 <= 0 || (MLDSAQ-1)%(2*gamma2) != 0 {
		panic(ErrInvalidGamma2)
	}
	rPlus := mldsaModQ(int64(r))
	twoGamma2 := 2 * gamma2
	r0 = rPlus % twoGamma2
	if r0 > gamma2 {
		r0 -= twoGamma2
	}
	if rPlus-r0 == MLDSAQ-1 {
		return 0, r0 - 1
	}
	return (rPlus - r0) / twoGamma2, r0
}

// MLDSAHighBits implements FIPS 204 Algorithm 37, returning r1 from Decompose(r, gamma2).
func MLDSAHighBits(r, gamma2 int32) int32 {
	r1, _ := MLDSADecompose(r, gamma2)
	return r1
}

// MLDSALowBits implements FIPS 204 Algorithm 38, returning r0 from Decompose(r, gamma2).
func MLDSALowBits(r, gamma2 int32) int32 {
	_, r0 := MLDSADecompose(r, gamma2)
	return r0
}

// MLDSAMakeHint implements FIPS 204 Algorithm 39, reporting whether adding z alters HighBits(r, gamma2).
func MLDSAMakeHint(z, r, gamma2 int32) bool {
	r1 := MLDSAHighBits(r, gamma2)
	v1 := MLDSAHighBits(mldsaModQ(int64(r)+int64(z)), gamma2)
	return r1 != v1
}

// MLDSAUseHint implements FIPS 204 Algorithm 40, recovering HighBits using a 1-bit overflow hint.
// By FIPS 204 Lemma 1, for |z| <= gamma2:
//   - MLDSAUseHint(MLDSAMakeHint(z, r, gamma2), r, gamma2) == MLDSAHighBits(r + z, gamma2)
//   - MLDSAUseHint(MLDSAMakeHint(z, r, gamma2), r + z, gamma2) == MLDSAHighBits(r, gamma2)
func MLDSAUseHint(hint bool, r, gamma2 int32) int32 {
	m := (MLDSAQ - 1) / (2 * gamma2)
	r1, r0 := MLDSADecompose(r, gamma2)
	if !hint {
		return r1
	}
	if r0 > 0 {
		return (r1 + 1) % m
	}
	return (r1 - 1 + m) % m
}

// ============================================================================
// 2. Pure-Go NIST FIPS 205 SLH-DSA (SLH-DSA-SHA2-128s & SLH-DSA-SHA2-128f)
// ============================================================================

// SLHDSAParamSet identifies a NIST FIPS 205 SHA2 stateless hash-based signature parameter set.
type SLHDSAParamSet string

const (
	// SLHDSASHA2_128s is the NIST FIPS 205 compact parameter set (n=16, h=63, d=7, h'=9, a=12, k=14, lg_w=4; 7,856-byte signature).
	SLHDSASHA2_128s SLHDSAParamSet = "SLH-DSA-SHA2-128s"
	// SLHDSASHA2_128f is the NIST FIPS 205 fast parameter set (n=16, h=66, d=22, h'=3, a=6, k=33, lg_w=4; 17,088-byte signature).
	SLHDSASHA2_128f SLHDSAParamSet = "SLH-DSA-SHA2-128f"
)

type slhParams struct {
	name     SLHDSAParamSet
	n        int // 16
	h        int // total hypertree height
	d        int // hypertree layers
	hPrime   int // height per XMSS tree (h / d)
	a        int // FORS tree height
	k        int // number of FORS trees
	lgW      int // 4 (w = 16)
	wotsLen1 int // 32
	wotsLen2 int // 3
	wotsLen  int // 35
	mBytes   int // H_msg digest bytes
	sigBytes int // total signature bytes
}

func resolveSLHParams(ps SLHDSAParamSet) (slhParams, error) {
	switch ps {
	case SLHDSASHA2_128s, "":
		// n=16, h=63, d=7, h'=9, a=12, k=14, lg_w=4 => sig = 7856 bytes
		return slhParams{
			name:     SLHDSASHA2_128s,
			n:        16,
			h:        63,
			d:        7,
			hPrime:   9,
			a:        12,
			k:        14,
			lgW:      4,
			wotsLen1: 32,
			wotsLen2: 3,
			wotsLen:  35,
			mBytes:   30, // ceil(14*12/8)=21 + ceil(54/8)=7 + ceil(9/8)=2
			sigBytes: 7856,
		}, nil
	case SLHDSASHA2_128f:
		// n=16, h=66, d=22, h'=3, a=6, k=33, lg_w=4 => sig = 17088 bytes
		return slhParams{
			name:     SLHDSASHA2_128f,
			n:        16,
			h:        66,
			d:        22,
			hPrime:   3,
			a:        6,
			k:        33,
			lgW:      4,
			wotsLen1: 32,
			wotsLen2: 3,
			wotsLen:  35,
			mBytes:   34, // ceil(33*6/8)=25 + ceil(63/8)=8 + ceil(3/8)=1
			sigBytes: 17088,
		}, nil
	default:
		return slhParams{}, ErrUnsupportedSLHDSAParams
	}
}

// FIPS 205 Section 4.2 ADRS types.
const (
	slhAdrsWOTSHash  uint32 = 0
	slhAdrsWOTSPK    uint32 = 1
	slhAdrsTree      uint32 = 2
	slhAdrsFORSTree  uint32 = 3
	slhAdrsFORSRoots uint32 = 4
	slhAdrsWOTSPRF   uint32 = 5
	slhAdrsFORSPRF   uint32 = 6
)

// slhADRS represents a 32-byte FIPS 205 hash address with 22-byte SHA2 compression (ADRSc).
type slhADRS [32]byte

func (a *slhADRS) setLayerAddress(layer uint32) {
	binary.BigEndian.PutUint32(a[0:4], layer)
}

func (a *slhADRS) setTreeAddress(tree uint64) {
	binary.BigEndian.PutUint32(a[4:8], 0)
	binary.BigEndian.PutUint64(a[8:16], tree)
}

func (a *slhADRS) setTypeAndClear(typ uint32) {
	binary.BigEndian.PutUint32(a[16:20], typ)
	for i := 20; i < 32; i++ {
		a[i] = 0
	}
}

func (a *slhADRS) setKeyPairAddress(kp uint32) {
	binary.BigEndian.PutUint32(a[20:24], kp)
}

func (a *slhADRS) getKeyPairAddress() uint32 {
	return binary.BigEndian.Uint32(a[20:24])
}

func (a *slhADRS) setChainAddress(chain uint32) {
	binary.BigEndian.PutUint32(a[24:28], chain)
}

func (a *slhADRS) setTreeHeight(height uint32) {
	binary.BigEndian.PutUint32(a[24:28], height)
}

func (a *slhADRS) setHashAddress(hash uint32) {
	binary.BigEndian.PutUint32(a[28:32], hash)
}

func (a *slhADRS) setTreeIndex(idx uint32) {
	binary.BigEndian.PutUint32(a[28:32], idx)
}

func (a *slhADRS) getTreeIndex() uint32 {
	return binary.BigEndian.Uint32(a[28:32])
}

// compressed writes the 22-byte FIPS 205 Section 11.2 SHA2 compressed address ADRSc into dst.
func (a *slhADRS) compressed() [22]byte {
	var c [22]byte
	c[0] = a[3]
	copy(c[1:9], a[8:16])
	c[9] = a[19]
	copy(c[10:22], a[20:32])
	return c
}

// SLHDSAKeyPair holds a NIST FIPS 205 stateless hash-based keypair (32-byte PK, 64-byte SK for 128s/128f).
type SLHDSAKeyPair struct {
	ParamSet        SLHDSAParamSet `json:"param_set"`
	SKSeed          [16]byte       `json:"sk_seed"`
	SKPRF           [16]byte       `json:"sk_prf"`
	PKSeed          [16]byte       `json:"pk_seed"`
	PKRoot          [16]byte       `json:"pk_root"`
	PublicKeyBytes  []byte         `json:"public_key_bytes"`  // 32 bytes: PK.seed || PK.root
	PrivateKeyBytes []byte         `json:"private_key_bytes"` // 64 bytes: SK.seed || SK.prf || PK.seed || PK.root
}

// FIPS 205 Section 11.2.1 SHA-256 tweakable hash primitives for Category 1 (n = 16).
// PK.seed is padded to one 64-byte SHA-256 block: PK.seed (16B) || 0^48 (48B).

func slhHashF(pkSeed *[16]byte, adrs *slhADRS, m1 [16]byte) [16]byte {
	var buf [64 + 22 + 16]byte
	copy(buf[0:16], pkSeed[:])
	c := adrs.compressed()
	copy(buf[64:86], c[:])
	copy(buf[86:102], m1[:])
	sum := sha256.Sum256(buf[:])
	var out [16]byte
	copy(out[:], sum[:16])
	return out
}

func slhHashH(pkSeed *[16]byte, adrs *slhADRS, left, right [16]byte) [16]byte {
	var buf [64 + 22 + 32]byte
	copy(buf[0:16], pkSeed[:])
	c := adrs.compressed()
	copy(buf[64:86], c[:])
	copy(buf[86:102], left[:])
	copy(buf[102:118], right[:])
	sum := sha256.Sum256(buf[:])
	var out [16]byte
	copy(out[:], sum[:16])
	return out
}

func slhHashTl(pkSeed *[16]byte, adrs *slhADRS, msg []byte) [16]byte {
	h := sha256.New()
	var block [64]byte
	copy(block[0:16], pkSeed[:])
	h.Write(block[:])
	c := adrs.compressed()
	h.Write(c[:])
	h.Write(msg)
	sum := h.Sum(nil)
	var out [16]byte
	copy(out[:], sum[:16])
	return out
}

func slhPRF(pkSeed, skSeed *[16]byte, adrs *slhADRS) [16]byte {
	return slhHashF(pkSeed, adrs, *skSeed)
}

func slhPRFMsg(skPRF, optRand *[16]byte, mPrime []byte) [16]byte {
	mac := hmac.New(sha256.New, skPRF[:])
	mac.Write(optRand[:])
	mac.Write(mPrime)
	sum := mac.Sum(nil)
	var out [16]byte
	copy(out[:], sum[:16])
	return out
}

func slhHMsg(r, pkSeed, pkRoot *[16]byte, mPrime []byte, outLen int) []byte {
	inner := sha256.New()
	inner.Write(r[:])
	inner.Write(pkSeed[:])
	inner.Write(pkRoot[:])
	inner.Write(mPrime)
	innerDigest := inner.Sum(nil)

	// MGF1-SHA-256(R || PK.seed || SHA-256(R || PK.seed || PK.root || M'), outLen)
	var seed [16 + 16 + 32 + 4]byte
	copy(seed[0:16], r[:])
	copy(seed[16:32], pkSeed[:])
	copy(seed[32:64], innerDigest)

	out := make([]byte, 0, outLen+32)
	for ctr := uint32(0); len(out) < outLen; ctr++ {
		binary.BigEndian.PutUint32(seed[64:68], ctr)
		blk := sha256.Sum256(seed[:])
		out = append(out, blk[:]...)
	}
	return out[:outLen]
}

// slhBase2b implements FIPS 205 Algorithm 4: extracts outLen base-(2^b) big-endian digits from X.
func slhBase2b(x []byte, b int, outLen int) []uint32 {
	out := make([]uint32, outLen)
	in := 0
	bits := 0
	var total uint32
	mask := (uint32(1) << uint(b)) - 1
	for i := 0; i < outLen; i++ {
		for bits < b {
			total = (total << 8) | uint32(x[in])
			in++
			bits += 8
		}
		bits -= b
		out[i] = (total >> uint(bits)) & mask
	}
	return out
}

// WOTS+ (FIPS 205 Section 5: lg_w = 4, w = 16, len = 35).

func slhWOTSChain(x [16]byte, start, steps uint32, pkSeed *[16]byte, adrs *slhADRS) [16]byte {
	tmp := x
	for j := start; j < start+steps; j++ {
		adrs.setHashAddress(j)
		tmp = slhHashF(pkSeed, adrs, tmp)
	}
	return tmp
}

func slhWOTSDigitsAndChecksum(msg [16]byte) [35]uint32 {
	var digits [35]uint32
	var csum uint32
	for i := 0; i < 16; i++ {
		hi := uint32(msg[i] >> 4)
		lo := uint32(msg[i] & 0x0F)
		digits[2*i] = hi
		digits[2*i+1] = lo
		csum += (15 - hi) + (15 - lo)
	}
	// len2 = 3 nibbles; FIPS 205 left-shifts by (8 - ((3*4)%8))%8 = 4 bits into 2 big-endian bytes.
	digits[32] = (csum >> 8) & 0x0F
	digits[33] = (csum >> 4) & 0x0F
	digits[34] = csum & 0x0F
	return digits
}

func slhWOTSPKGen(skSeed, pkSeed *[16]byte, adrs *slhADRS) [16]byte {
	kpAddr := adrs.getKeyPairAddress()
	skADRS := *adrs
	skADRS.setTypeAndClear(slhAdrsWOTSPRF)
	skADRS.setKeyPairAddress(kpAddr)

	chainADRS := *adrs
	var tmp [35 * 16]byte
	for i := uint32(0); i < 35; i++ {
		skADRS.setChainAddress(i)
		sk := slhPRF(pkSeed, skSeed, &skADRS)
		chainADRS.setChainAddress(i)
		end := slhWOTSChain(sk, 0, 15, pkSeed, &chainADRS)
		copy(tmp[i*16:(i+1)*16], end[:])
	}

	pkADRS := *adrs
	pkADRS.setTypeAndClear(slhAdrsWOTSPK)
	pkADRS.setKeyPairAddress(kpAddr)
	return slhHashTl(pkSeed, &pkADRS, tmp[:])
}

func slhWOTSSign(msg [16]byte, skSeed, pkSeed *[16]byte, adrs *slhADRS, dst []byte) {
	digits := slhWOTSDigitsAndChecksum(msg)
	kpAddr := adrs.getKeyPairAddress()
	skADRS := *adrs
	skADRS.setTypeAndClear(slhAdrsWOTSPRF)
	skADRS.setKeyPairAddress(kpAddr)

	chainADRS := *adrs
	for i := uint32(0); i < 35; i++ {
		skADRS.setChainAddress(i)
		sk := slhPRF(pkSeed, skSeed, &skADRS)
		chainADRS.setChainAddress(i)
		sigElem := slhWOTSChain(sk, 0, digits[i], pkSeed, &chainADRS)
		copy(dst[i*16:(i+1)*16], sigElem[:])
	}
}

func slhWOTSPKFromSig(sig []byte, msg [16]byte, pkSeed *[16]byte, adrs *slhADRS) [16]byte {
	digits := slhWOTSDigitsAndChecksum(msg)
	kpAddr := adrs.getKeyPairAddress()
	chainADRS := *adrs
	var tmp [35 * 16]byte
	for i := uint32(0); i < 35; i++ {
		var sigElem [16]byte
		copy(sigElem[:], sig[i*16:(i+1)*16])
		chainADRS.setChainAddress(i)
		end := slhWOTSChain(sigElem, digits[i], 15-digits[i], pkSeed, &chainADRS)
		copy(tmp[i*16:(i+1)*16], end[:])
	}
	pkADRS := *adrs
	pkADRS.setTypeAndClear(slhAdrsWOTSPK)
	pkADRS.setKeyPairAddress(kpAddr)
	return slhHashTl(pkSeed, &pkADRS, tmp[:])
}

// XMSS (FIPS 205 Section 6): single-pass bottom-up Merkle builder computes both root and auth path.

func slhXMSSTreeAndAuth(msg [16]byte, skSeed, pkSeed *[16]byte, idx uint32, hPrime int, adrs *slhADRS, writeSig []byte) [16]byte {
	numLeaves := 1 << uint(hPrime)
	nodes := make([][16]byte, numLeaves)

	for i := 0; i < numLeaves; i++ {
		leafADRS := *adrs
		leafADRS.setTypeAndClear(slhAdrsWOTSHash)
		leafADRS.setKeyPairAddress(uint32(i))
		nodes[i] = slhWOTSPKGen(skSeed, pkSeed, &leafADRS)
	}

	if writeSig != nil {
		signADRS := *adrs
		signADRS.setTypeAndClear(slhAdrsWOTSHash)
		signADRS.setKeyPairAddress(idx)
		slhWOTSSign(msg, skSeed, pkSeed, &signADRS, writeSig[:35*16])
	}

	curIdx := int(idx)
	width := numLeaves
	for z := 1; z <= hPrime; z++ {
		if writeSig != nil {
			sibling := nodes[curIdx^1]
			off := 35*16 + (z-1)*16
			copy(writeSig[off:off+16], sibling[:])
			curIdx >>= 1
		}
		half := width >> 1
		for p := 0; p < half; p++ {
			treeADRS := *adrs
			treeADRS.setTypeAndClear(slhAdrsTree)
			treeADRS.setTreeHeight(uint32(z))
			treeADRS.setTreeIndex(uint32(p))
			nodes[p] = slhHashH(pkSeed, &treeADRS, nodes[2*p], nodes[2*p+1])
		}
		width = half
	}
	return nodes[0]
}

func slhXMSSPKFromSig(idx uint32, sigXMSS []byte, msg [16]byte, pkSeed *[16]byte, hPrime int, adrs *slhADRS) [16]byte {
	wotsADRS := *adrs
	wotsADRS.setTypeAndClear(slhAdrsWOTSHash)
	wotsADRS.setKeyPairAddress(idx)
	node := slhWOTSPKFromSig(sigXMSS[:35*16], msg, pkSeed, &wotsADRS)

	treeADRS := *adrs
	treeADRS.setTypeAndClear(slhAdrsTree)
	treeADRS.setTreeIndex(idx)
	for k := 0; k < hPrime; k++ {
		var auth [16]byte
		off := 35*16 + k*16
		copy(auth[:], sigXMSS[off:off+16])
		treeADRS.setTreeHeight(uint32(k + 1))
		if ((idx >> uint(k)) & 1) == 0 {
			treeADRS.setTreeIndex(treeADRS.getTreeIndex() / 2)
			node = slhHashH(pkSeed, &treeADRS, node, auth)
		} else {
			treeADRS.setTreeIndex((treeADRS.getTreeIndex() - 1) / 2)
			node = slhHashH(pkSeed, &treeADRS, auth, node)
		}
	}
	return node
}

// FORS (FIPS 205 Section 8): forest of random subsets few-time signature.

func slhFORSSignAndPK(md []byte, skSeed, pkSeed *[16]byte, p slhParams, adrs *slhADRS, dstSig []byte) [16]byte {
	indices := slhBase2b(md, p.a, p.k)
	kpAddr := adrs.getKeyPairAddress()
	leavesPerTree := 1 << uint(p.a)
	nodes := make([][16]byte, leavesPerTree)
	roots := make([]byte, p.k*16)
	treeSigBytes := (1 + p.a) * 16

	for t := 0; t < p.k; t++ {
		baseGlobal := uint32(t * leavesPerTree)
		targetIdx := indices[t]
		sigSlice := dstSig[t*treeSigBytes : (t+1)*treeSigBytes]

		for j := 0; j < leavesPerTree; j++ {
			gIdx := baseGlobal + uint32(j)
			prfADRS := *adrs
			prfADRS.setTypeAndClear(slhAdrsFORSPRF)
			prfADRS.setKeyPairAddress(kpAddr)
			prfADRS.setTreeIndex(gIdx)
			sk := slhPRF(pkSeed, skSeed, &prfADRS)
			if uint32(j) == targetIdx {
				copy(sigSlice[0:16], sk[:])
			}

			leafADRS := *adrs
			leafADRS.setTypeAndClear(slhAdrsFORSTree)
			leafADRS.setKeyPairAddress(kpAddr)
			leafADRS.setTreeHeight(0)
			leafADRS.setTreeIndex(gIdx)
			nodes[j] = slhHashF(pkSeed, &leafADRS, sk)
		}

		curIdx := int(targetIdx)
		width := leavesPerTree
		for z := 1; z <= p.a; z++ {
			sibling := nodes[curIdx^1]
			copy(sigSlice[z*16:(z+1)*16], sibling[:])
			curIdx >>= 1

			half := width >> 1
			baseAtZ := baseGlobal >> uint(z)
			for q := 0; q < half; q++ {
				nodeADRS := *adrs
				nodeADRS.setTypeAndClear(slhAdrsFORSTree)
				nodeADRS.setKeyPairAddress(kpAddr)
				nodeADRS.setTreeHeight(uint32(z))
				nodeADRS.setTreeIndex(baseAtZ + uint32(q))
				nodes[q] = slhHashH(pkSeed, &nodeADRS, nodes[2*q], nodes[2*q+1])
			}
			width = half
		}
		copy(roots[t*16:(t+1)*16], nodes[0][:])
	}

	rootsADRS := *adrs
	rootsADRS.setTypeAndClear(slhAdrsFORSRoots)
	rootsADRS.setKeyPairAddress(kpAddr)
	return slhHashTl(pkSeed, &rootsADRS, roots)
}

func slhFORSPKFromSig(sigFORS, md []byte, pkSeed *[16]byte, p slhParams, adrs *slhADRS) [16]byte {
	indices := slhBase2b(md, p.a, p.k)
	kpAddr := adrs.getKeyPairAddress()
	leavesPerTree := uint32(1) << uint(p.a)
	treeSigBytes := (1 + p.a) * 16
	roots := make([]byte, p.k*16)

	for t := 0; t < p.k; t++ {
		sigSlice := sigFORS[t*treeSigBytes : (t+1)*treeSigBytes]
		var sk [16]byte
		copy(sk[:], sigSlice[0:16])

		fADRS := *adrs
		fADRS.setTypeAndClear(slhAdrsFORSTree)
		fADRS.setKeyPairAddress(kpAddr)
		fADRS.setTreeHeight(0)
		fADRS.setTreeIndex(uint32(t)*leavesPerTree + indices[t])
		node := slhHashF(pkSeed, &fADRS, sk)

		for z := 0; z < p.a; z++ {
			var auth [16]byte
			copy(auth[:], sigSlice[(z+1)*16:(z+2)*16])
			fADRS.setTreeHeight(uint32(z + 1))
			if ((indices[t] >> uint(z)) & 1) == 0 {
				fADRS.setTreeIndex(fADRS.getTreeIndex() / 2)
				node = slhHashH(pkSeed, &fADRS, node, auth)
			} else {
				fADRS.setTreeIndex((fADRS.getTreeIndex() - 1) / 2)
				node = slhHashH(pkSeed, &fADRS, auth, node)
			}
		}
		copy(roots[t*16:(t+1)*16], node[:])
	}

	rootsADRS := *adrs
	rootsADRS.setTypeAndClear(slhAdrsFORSRoots)
	rootsADRS.setKeyPairAddress(kpAddr)
	return slhHashTl(pkSeed, &rootsADRS, roots)
}

// GenerateSLHDSAKeyPair generates a random FIPS 205 SLH-DSA keypair (defaulting to SLH-DSA-SHA2-128s if paramSet is empty).
func GenerateSLHDSAKeyPair(paramSet SLHDSAParamSet) (*SLHDSAKeyPair, error) {
	var seed [48]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return nil, err
	}
	return GenerateSLHDSAKeyPairFromSeed(paramSet, seed[:])
}

// GenerateSLHDSAKeyPairFromSeed deterministically generates a FIPS 205 SLH-DSA keypair from a 48-byte
// (SK.seed || SK.prf || PK.seed) seed or a 32-byte seed expanded via SHAKE256.
func GenerateSLHDSAKeyPairFromSeed(paramSet SLHDSAParamSet, seed []byte) (*SLHDSAKeyPair, error) {
	p, err := resolveSLHParams(paramSet)
	if err != nil {
		return nil, err
	}
	var raw [48]byte
	switch len(seed) {
	case 48:
		copy(raw[:], seed)
	case 32:
		sh := sha3.NewSHAKE256()
		_, _ = sh.Write([]byte("rawgo-fips205-keygen:"))
		_, _ = sh.Write(seed)
		_, _ = sh.Read(raw[:])
	default:
		return nil, ErrInvalidSLHDSASeed
	}

	var skSeed, skPRF, pkSeed [16]byte
	copy(skSeed[:], raw[0:16])
	copy(skPRF[:], raw[16:32])
	copy(pkSeed[:], raw[32:48])

	var adrs slhADRS
	adrs.setLayerAddress(uint32(p.d - 1))
	pkRoot := slhXMSSTreeAndAuth([16]byte{}, &skSeed, &pkSeed, 0, p.hPrime, &adrs, nil)

	pubBytes := make([]byte, 32)
	copy(pubBytes[0:16], pkSeed[:])
	copy(pubBytes[16:32], pkRoot[:])

	privBytes := make([]byte, 64)
	copy(privBytes[0:16], skSeed[:])
	copy(privBytes[16:32], skPRF[:])
	copy(privBytes[32:48], pkSeed[:])
	copy(privBytes[48:64], pkRoot[:])

	return &SLHDSAKeyPair{
		ParamSet:        p.name,
		SKSeed:          skSeed,
		SKPRF:           skPRF,
		PKSeed:          pkSeed,
		PKRoot:          pkRoot,
		PublicKeyBytes:  pubBytes,
		PrivateKeyBytes: privBytes,
	}, nil
}

func extractSLHDigestIndices(digest []byte, p slhParams) (md []byte, idxTree uint64, idxLeaf uint32) {
	kaBytes := (p.k*p.a + 7) / 8
	treeBits := p.h - p.hPrime
	treeBytes := (treeBits + 7) / 8
	leafBits := p.hPrime
	leafBytes := (leafBits + 7) / 8

	md = digest[:kaBytes]
	for i := 0; i < treeBytes; i++ {
		idxTree = (idxTree << 8) | uint64(digest[kaBytes+i])
	}
	idxTree &= (uint64(1) << uint(treeBits)) - 1

	for i := 0; i < leafBytes; i++ {
		idxLeaf = (idxLeaf << 8) | uint32(digest[kaBytes+treeBytes+i])
	}
	idxLeaf &= (uint32(1) << uint(leafBits)) - 1
	return md, idxTree, idxLeaf
}

func encodeSLHMPrime(message []byte, context string) ([]byte, error) {
	if len(context) > 255 {
		return nil, ErrSLHDSAContextTooLong
	}
	mPrime := make([]byte, 2+len(context)+len(message))
	mPrime[0] = 0x00 // Pure SLH-DSA domain indicator per FIPS 205 Algorithm 22/24
	mPrime[1] = byte(len(context))
	copy(mPrime[2:2+len(context)], context)
	copy(mPrime[2+len(context):], message)
	return mPrime, nil
}

// SignSLHDSA produces a NIST FIPS 205 stateless hash-based signature with optional context string (0..255 bytes).
// When deterministic is true, opt_rand = PK.seed per FIPS 205 Section 10.2.1; otherwise 16 random bytes are drawn.
func SignSLHDSA(kp *SLHDSAKeyPair, message []byte, context string, deterministic bool) ([]byte, error) {
	if kp == nil {
		return nil, ErrUnsupportedSLHDSAParams
	}
	p, err := resolveSLHParams(kp.ParamSet)
	if err != nil {
		return nil, err
	}
	mPrime, err := encodeSLHMPrime(message, context)
	if err != nil {
		return nil, err
	}

	var optRand [16]byte
	if deterministic {
		optRand = kp.PKSeed
	} else {
		if _, err := rand.Read(optRand[:]); err != nil {
			return nil, err
		}
	}

	sig := make([]byte, p.sigBytes)
	r := slhPRFMsg(&kp.SKPRF, &optRand, mPrime)
	copy(sig[0:16], r[:])

	digest := slhHMsg(&r, &kp.PKSeed, &kp.PKRoot, mPrime, p.mBytes)
	md, idxTree, idxLeaf := extractSLHDigestIndices(digest, p)

	var forsADRS slhADRS
	forsADRS.setTreeAddress(idxTree)
	forsADRS.setTypeAndClear(slhAdrsFORSTree)
	forsADRS.setKeyPairAddress(idxLeaf)

	forsBytes := p.k * (1 + p.a) * 16
	pkFORS := slhFORSSignAndPK(md, &kp.SKSeed, &kp.PKSeed, p, &forsADRS, sig[16:16+forsBytes])

	// Hypertree (HT) signing across d layers of XMSS trees
	xmssBytes := (p.wotsLen + p.hPrime) * 16
	curMsg := pkFORS
	htOffset := 16 + forsBytes
	for layer := 0; layer < p.d; layer++ {
		var layerADRS slhADRS
		layerADRS.setLayerAddress(uint32(layer))
		layerADRS.setTreeAddress(idxTree)
		curMsg = slhXMSSTreeAndAuth(curMsg, &kp.SKSeed, &kp.PKSeed, idxLeaf, p.hPrime, &layerADRS, sig[htOffset:htOffset+xmssBytes])
		htOffset += xmssBytes

		idxLeaf = uint32(idxTree & ((uint64(1) << uint(p.hPrime)) - 1))
		idxTree >>= uint(p.hPrime)
	}
	return sig, nil
}

// VerifySLHDSA verifies a NIST FIPS 205 SLH-DSA signature against a 32-byte public key, message, and context string.
func VerifySLHDSA(paramSet SLHDSAParamSet, publicKeyBytes, message, signature []byte, context string) error {
	p, err := resolveSLHParams(paramSet)
	if err != nil {
		return err
	}
	mPrime, err := encodeSLHMPrime(message, context)
	if err != nil {
		return err
	}
	if len(publicKeyBytes) != 32 {
		return ErrInvalidSLHDSAPublicKey
	}
	if len(signature) != p.sigBytes {
		return ErrInvalidSLHDSASignature
	}

	var pkSeed, pkRoot, r [16]byte
	copy(pkSeed[:], publicKeyBytes[0:16])
	copy(pkRoot[:], publicKeyBytes[16:32])
	copy(r[:], signature[0:16])

	digest := slhHMsg(&r, &pkSeed, &pkRoot, mPrime, p.mBytes)
	md, idxTree, idxLeaf := extractSLHDigestIndices(digest, p)

	var forsADRS slhADRS
	forsADRS.setTreeAddress(idxTree)
	forsADRS.setTypeAndClear(slhAdrsFORSTree)
	forsADRS.setKeyPairAddress(idxLeaf)

	forsBytes := p.k * (1 + p.a) * 16
	node := slhFORSPKFromSig(signature[16:16+forsBytes], md, &pkSeed, p, &forsADRS)

	xmssBytes := (p.wotsLen + p.hPrime) * 16
	htOffset := 16 + forsBytes
	for layer := 0; layer < p.d; layer++ {
		var layerADRS slhADRS
		layerADRS.setLayerAddress(uint32(layer))
		layerADRS.setTreeAddress(idxTree)
		node = slhXMSSPKFromSig(idxLeaf, signature[htOffset:htOffset+xmssBytes], node, &pkSeed, p.hPrime, &layerADRS)
		htOffset += xmssBytes

		idxLeaf = uint32(idxTree & ((uint64(1) << uint(p.hPrime)) - 1))
		idxTree >>= uint(p.hPrime)
	}

	if subtle.ConstantTimeCompare(node[:], pkRoot[:]) != 1 {
		return ErrInvalidSLHDSASignature
	}
	return nil
}
