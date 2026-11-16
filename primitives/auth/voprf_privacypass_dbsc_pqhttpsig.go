package auth

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// 1. RFC 9497 Verifiable Oblivious PRF (P256-SHA256) &
//    RFC 9576 / RFC 9577 / RFC 9578 Unlinkable Privacy Pass Rate-Limit Tokens
// ============================================================================

const (
	// VOPRFContextP256SHA256 is the RFC 9497 §3.1 & §4.3 context string for modeVOPRF (0x01) over P256-SHA256.
	VOPRFContextP256SHA256 = "OPRFV1-\x01-P256-SHA256"

	// RFC9380SuiteP256SSWU identifies the NIST P-256 random-oracle hash-to-curve suite (RFC 9380 §8.2).
	RFC9380SuiteP256SSWU = "P256_XMD:SHA-256_SSWU_RO_"

	// VOPRFElementBytes is the SEC 1 compressed NIST P-256 point size (Ne = 33).
	VOPRFElementBytes = 33

	// VOPRFScalarBytes is the NIST P-256 scalar encoding size (Ns = 32).
	VOPRFScalarBytes = 32

	// VOPRFProofBytes is the RFC 9497 Chaum-Pedersen DLEQ proof size (c[32] || s[32] = 64).
	VOPRFProofBytes = 64

	// VOPRFOutputBytes is the SHA-256 finalized VOPRF output length (Nh = 32).
	VOPRFOutputBytes = 32

	// PrivacyPassTokenTypeVOPRFP256 is RFC 9578 §5 Token Type 0x0001 (VOPRF(P-256, SHA-256)).
	PrivacyPassTokenTypeVOPRFP256 uint16 = 0x0001

	// PrivacyPassAuthScheme is the RFC 9577 HTTP authentication scheme name.
	PrivacyPassAuthScheme = "PrivateToken"

	// PrivacyPassTokenBytes is the binary length of a Type 0x0001 Privacy Pass token (2+32+32+32+32 = 130).
	PrivacyPassTokenBytes = 130

	// PrivacyPassTokenInputBytes is the 98-byte token_input hashed into VOPRF (type[2]||nonce[32]||context[32]||key_id[32]).
	PrivacyPassTokenInputBytes = 98

	// PrivacyPassTokenRequestBytes is the 36-byte RFC 9578 §5.2 TokenRequest wire length (type[2]||key_id_lsb[1]||blinded[33]).
	PrivacyPassTokenRequestBytes = 36

	// PrivacyPassTokenResponseBytes is the 97-byte RFC 9578 §5.2 TokenResponse wire length (evaluated[33]||proof[64]).
	PrivacyPassTokenResponseBytes = 97

	voprfHashToFieldL           = 48
	defaultPrivacyPassMaxStrike = 32768
	defaultPrivacyPassStrikeTTL = 24 * time.Hour
)

// NIST P-256 (secp256r1) field & curve constants initialized once for RFC 9380 Simplified SWU
// and Jacobian prime-order group arithmetic (avoiding deprecated elliptic.Curve methods).
var (
	p256FieldP     = mustBigHex("ffffffff00000001000000000000000000000000ffffffffffffffffffffffff")
	p256OrderN     = mustBigHex("ffffffff00000000ffffffffffffffffbce6faada7179e84f3b9cac2fc632551")
	p256CurveA     = new(big.Int).Sub(p256FieldP, big.NewInt(3)) // p - 3
	p256CurveB     = mustBigHex("5ac635d8aa3a93e7b3ebbd55769886bc651d06b0cc53b0f63bce3c3e27d2604b")
	p256GenX       = mustBigHex("6b17d1f2e12c4247f8bce6e563a440f277037d812deb33a0f4a13945d898c296")
	p256GenY       = mustBigHex("4fe342e2fe1a7f9b8ee7eb4a7c0f9e162bce33576b315ececbb6406837bf51f5")
	p256SSWUZ      = new(big.Int).Sub(p256FieldP, big.NewInt(10)) // Z = -10 mod p (RFC 9380 §8.2)
	p256SqrtExp    = new(big.Int).Rsh(new(big.Int).Add(p256FieldP, big.NewInt(1)), 2)
	p256NegBOverA  = computeModMulInv(new(big.Int).Sub(p256FieldP, p256CurveB), p256CurveA, p256FieldP)
	p256BOverZA    = computeModMulInv(p256CurveB, new(big.Int).Mod(new(big.Int).Mul(p256SSWUZ, p256CurveA), p256FieldP), p256FieldP)
	bigOne         = big.NewInt(1)
	bigThree       = big.NewInt(3)
)

func mustBigHex(h string) *big.Int {
	v, ok := new(big.Int).SetString(h, 16)
	if !ok {
		panic("auth: invalid hex constant: " + h)
	}
	return v
}

func computeModMulInv(num, den, mod *big.Int) *big.Int {
	inv := new(big.Int).ModInverse(den, mod)
	if inv == nil {
		panic("auth: denominator not invertible")
	}
	out := new(big.Int).Mul(num, inv)
	return out.Mod(out, mod)
}

// p256JacPoint represents a point on NIST P-256 in Jacobian coordinates (X : Y : Z),
// corresponding to affine (X/Z^2, Y/Z^3) when !inf.
type p256JacPoint struct {
	x   *big.Int
	y   *big.Int
	z   *big.Int
	inf bool
}

func p256Infinity() p256JacPoint {
	return p256JacPoint{inf: true}
}

func p256FromAffine(x, y *big.Int) p256JacPoint {
	return p256JacPoint{
		x: new(big.Int).Set(x),
		y: new(big.Int).Set(y),
		z: big.NewInt(1),
	}
}

func p256Generator() p256JacPoint {
	return p256FromAffine(p256GenX, p256GenY)
}

func p256ModP(v *big.Int) *big.Int {
	r := new(big.Int).Mod(v, p256FieldP)
	if r.Sign() < 0 {
		r.Add(r, p256FieldP)
	}
	return r
}

func p256Double(pt p256JacPoint) p256JacPoint {
	if pt.inf || pt.y.Sign() == 0 {
		return p256Infinity()
	}
	// 3M + 5S complete doubling for a = -3:
	// delta = Z1^2; gamma = Y1^2; beta = X1*gamma; alpha = 3*(X1-delta)*(X1+delta)
	delta := p256ModP(new(big.Int).Mul(pt.z, pt.z))
	gamma := p256ModP(new(big.Int).Mul(pt.y, pt.y))
	beta := p256ModP(new(big.Int).Mul(pt.x, gamma))

	xMinusDelta := p256ModP(new(big.Int).Sub(pt.x, delta))
	xPlusDelta := p256ModP(new(big.Int).Add(pt.x, delta))
	alpha := p256ModP(new(big.Int).Mul(bigThree, p256ModP(new(big.Int).Mul(xMinusDelta, xPlusDelta))))

	eightBeta := p256ModP(new(big.Int).Lsh(beta, 3))
	x3 := p256ModP(new(big.Int).Sub(new(big.Int).Mul(alpha, alpha), eightBeta))

	yPlusZ := p256ModP(new(big.Int).Add(pt.y, pt.z))
	z3 := p256ModP(new(big.Int).Sub(new(big.Int).Sub(new(big.Int).Mul(yPlusZ, yPlusZ), gamma), delta))

	fourBeta := p256ModP(new(big.Int).Lsh(beta, 2))
	term1 := p256ModP(new(big.Int).Mul(alpha, p256ModP(new(big.Int).Sub(fourBeta, x3))))
	gammaSq := p256ModP(new(big.Int).Mul(gamma, gamma))
	eightGammaSq := p256ModP(new(big.Int).Lsh(gammaSq, 3))
	y3 := p256ModP(new(big.Int).Sub(term1, eightGammaSq))

	return p256JacPoint{x: x3, y: y3, z: z3}
}

func p256Add(p1, p2 p256JacPoint) p256JacPoint {
	if p1.inf {
		return p2
	}
	if p2.inf {
		return p1
	}
	z1z1 := p256ModP(new(big.Int).Mul(p1.z, p1.z))
	z2z2 := p256ModP(new(big.Int).Mul(p2.z, p2.z))
	u1 := p256ModP(new(big.Int).Mul(p1.x, z2z2))
	u2 := p256ModP(new(big.Int).Mul(p2.x, z1z1))

	z2Cubed := p256ModP(new(big.Int).Mul(p2.z, z2z2))
	z1Cubed := p256ModP(new(big.Int).Mul(p1.z, z1z1))
	s1 := p256ModP(new(big.Int).Mul(p1.y, z2Cubed))
	s2 := p256ModP(new(big.Int).Mul(p2.y, z1Cubed))

	h := p256ModP(new(big.Int).Sub(u2, u1))
	r := p256ModP(new(big.Int).Sub(s2, s1))
	if h.Sign() == 0 {
		if r.Sign() == 0 {
			return p256Double(p1)
		}
		return p256Infinity()
	}

	hh := p256ModP(new(big.Int).Mul(h, h))
	hhh := p256ModP(new(big.Int).Mul(h, hh))
	v := p256ModP(new(big.Int).Mul(u1, hh))

	twoV := p256ModP(new(big.Int).Lsh(v, 1))
	x3 := p256ModP(new(big.Int).Sub(new(big.Int).Sub(new(big.Int).Mul(r, r), hhh), twoV))

	vMinusX3 := p256ModP(new(big.Int).Sub(v, x3))
	s1HHH := p256ModP(new(big.Int).Mul(s1, hhh))
	y3 := p256ModP(new(big.Int).Sub(new(big.Int).Mul(r, vMinusX3), s1HHH))

	z1z2 := p256ModP(new(big.Int).Mul(p1.z, p2.z))
	z3 := p256ModP(new(big.Int).Mul(z1z2, h))
	return p256JacPoint{x: x3, y: y3, z: z3}
}

func p256ToAffine(pt p256JacPoint) (*big.Int, *big.Int, error) {
	if pt.inf || pt.z == nil || pt.z.Sign() == 0 {
		return nil, nil, ErrInvalidVOPRFPoint
	}
	zInv := new(big.Int).ModInverse(pt.z, p256FieldP)
	if zInv == nil {
		return nil, nil, ErrInvalidVOPRFPoint
	}
	zInv2 := p256ModP(new(big.Int).Mul(zInv, zInv))
	zInv3 := p256ModP(new(big.Int).Mul(zInv2, zInv))
	ax := p256ModP(new(big.Int).Mul(pt.x, zInv2))
	ay := p256ModP(new(big.Int).Mul(pt.y, zInv3))
	return ax, ay, nil
}

type p256Scratch struct {
	ax, ay, az                   big.Int
	k                            big.Int
	delta, gamma, beta, alpha    big.Int
	z1z1, z2z2, u1, u2, s1, s2   big.Int
	h, r, hh, hhh, v             big.Int
	t0, t1, t2                   big.Int
}

var p256ScratchPool = sync.Pool{
	New: func() any { return new(p256Scratch) },
}

func p256DoubleInPlace(ax, ay, az *big.Int, inf *bool, s *p256Scratch) {
	if *inf || ay.Sign() == 0 {
		*inf = true
		return
	}
	s.delta.Mul(az, az)
	s.delta.Mod(&s.delta, p256FieldP)
	s.gamma.Mul(ay, ay)
	s.gamma.Mod(&s.gamma, p256FieldP)
	s.beta.Mul(ax, &s.gamma)
	s.beta.Mod(&s.beta, p256FieldP)

	s.t0.Sub(ax, &s.delta)
	if s.t0.Sign() < 0 {
		s.t0.Add(&s.t0, p256FieldP)
	}
	s.t1.Add(ax, &s.delta)
	if s.t1.Cmp(p256FieldP) >= 0 {
		s.t1.Sub(&s.t1, p256FieldP)
	}
	s.alpha.Mul(&s.t0, &s.t1)
	s.alpha.Mod(&s.alpha, p256FieldP)
	s.alpha.Mul(&s.alpha, bigThree)
	s.alpha.Mod(&s.alpha, p256FieldP)

	s.t0.Add(ay, az)
	s.t0.Mul(&s.t0, &s.t0)
	s.t0.Mod(&s.t0, p256FieldP)
	s.t0.Sub(&s.t0, &s.gamma)
	if s.t0.Sign() < 0 {
		s.t0.Add(&s.t0, p256FieldP)
	}
	s.t0.Sub(&s.t0, &s.delta)
	if s.t0.Sign() < 0 {
		s.t0.Add(&s.t0, p256FieldP)
	}
	az.Set(&s.t0)

	s.t1.Lsh(&s.beta, 3)
	s.t1.Mod(&s.t1, p256FieldP)
	s.t2.Mul(&s.alpha, &s.alpha)
	s.t2.Mod(&s.t2, p256FieldP)
	s.t2.Sub(&s.t2, &s.t1)
	if s.t2.Sign() < 0 {
		s.t2.Add(&s.t2, p256FieldP)
	}
	ax.Set(&s.t2)

	s.t1.Lsh(&s.beta, 2)
	s.t1.Mod(&s.t1, p256FieldP)
	s.t1.Sub(&s.t1, ax)
	if s.t1.Sign() < 0 {
		s.t1.Add(&s.t1, p256FieldP)
	}
	s.t1.Mul(&s.alpha, &s.t1)
	s.t1.Mod(&s.t1, p256FieldP)

	s.t2.Mul(&s.gamma, &s.gamma)
	s.t2.Mod(&s.t2, p256FieldP)
	s.t2.Lsh(&s.t2, 3)
	s.t2.Mod(&s.t2, p256FieldP)
	s.t1.Sub(&s.t1, &s.t2)
	if s.t1.Sign() < 0 {
		s.t1.Add(&s.t1, p256FieldP)
	}
	ay.Set(&s.t1)
}

func p256AddInPlace(ax, ay, az *big.Int, inf *bool, bx, by, bz *big.Int, s *p256Scratch) {
	if *inf {
		ax.Set(bx)
		ay.Set(by)
		az.Set(bz)
		*inf = false
		return
	}
	s.z1z1.Mul(az, az)
	s.z1z1.Mod(&s.z1z1, p256FieldP)
	s.z2z2.Mul(bz, bz)
	s.z2z2.Mod(&s.z2z2, p256FieldP)
	s.u1.Mul(ax, &s.z2z2)
	s.u1.Mod(&s.u1, p256FieldP)
	s.u2.Mul(bx, &s.z1z1)
	s.u2.Mod(&s.u2, p256FieldP)

	s.t0.Mul(bz, &s.z2z2)
	s.t0.Mod(&s.t0, p256FieldP)
	s.s1.Mul(ay, &s.t0)
	s.s1.Mod(&s.s1, p256FieldP)

	s.t1.Mul(az, &s.z1z1)
	s.t1.Mod(&s.t1, p256FieldP)
	s.s2.Mul(by, &s.t1)
	s.s2.Mod(&s.s2, p256FieldP)

	s.h.Sub(&s.u2, &s.u1)
	if s.h.Sign() < 0 {
		s.h.Add(&s.h, p256FieldP)
	}
	s.r.Sub(&s.s2, &s.s1)
	if s.r.Sign() < 0 {
		s.r.Add(&s.r, p256FieldP)
	}
	if s.h.Sign() == 0 {
		if s.r.Sign() == 0 {
			p256DoubleInPlace(ax, ay, az, inf, s)
			return
		}
		*inf = true
		return
	}

	s.hh.Mul(&s.h, &s.h)
	s.hh.Mod(&s.hh, p256FieldP)
	s.hhh.Mul(&s.h, &s.hh)
	s.hhh.Mod(&s.hhh, p256FieldP)
	s.v.Mul(&s.u1, &s.hh)
	s.v.Mod(&s.v, p256FieldP)

	s.t0.Mul(az, bz)
	s.t0.Mod(&s.t0, p256FieldP)
	az.Mul(&s.t0, &s.h)
	az.Mod(az, p256FieldP)

	s.t0.Mul(&s.r, &s.r)
	s.t0.Mod(&s.t0, p256FieldP)
	s.t0.Sub(&s.t0, &s.hhh)
	if s.t0.Sign() < 0 {
		s.t0.Add(&s.t0, p256FieldP)
	}
	s.t1.Lsh(&s.v, 1)
	if s.t1.Cmp(p256FieldP) >= 0 {
		s.t1.Sub(&s.t1, p256FieldP)
	}
	s.t0.Sub(&s.t0, &s.t1)
	if s.t0.Sign() < 0 {
		s.t0.Add(&s.t0, p256FieldP)
	}
	ax.Set(&s.t0)

	s.t0.Sub(&s.v, ax)
	if s.t0.Sign() < 0 {
		s.t0.Add(&s.t0, p256FieldP)
	}
	s.t0.Mul(&s.r, &s.t0)
	s.t0.Mod(&s.t0, p256FieldP)
	s.t1.Mul(&s.s1, &s.hhh)
	s.t1.Mod(&s.t1, p256FieldP)
	s.t0.Sub(&s.t0, &s.t1)
	if s.t0.Sign() < 0 {
		s.t0.Add(&s.t0, p256FieldP)
	}
	ay.Set(&s.t0)
}

func p256ScalarMult(pt p256JacPoint, scalar *big.Int) p256JacPoint {
	if pt.inf {
		return p256Infinity()
	}
	s := p256ScratchPool.Get().(*p256Scratch)
	defer p256ScratchPool.Put(s)

	s.k.Mod(scalar, p256OrderN)
	if s.k.Sign() < 0 {
		s.k.Add(&s.k, p256OrderN)
	}
	if s.k.Sign() == 0 {
		return p256Infinity()
	}

	inf := true
	for i := s.k.BitLen() - 1; i >= 0; i-- {
		p256DoubleInPlace(&s.ax, &s.ay, &s.az, &inf, s)
		if s.k.Bit(i) == 1 {
			p256AddInPlace(&s.ax, &s.ay, &s.az, &inf, pt.x, pt.y, pt.z, s)
		}
	}
	if inf {
		return p256Infinity()
	}
	return p256JacPoint{
		x: new(big.Int).Set(&s.ax),
		y: new(big.Int).Set(&s.ay),
		z: new(big.Int).Set(&s.az),
	}
}

// p256ScalarBaseMult computes k * G using Go's constant-time assembly-backed crypto/ecdh P-256 implementation.
func p256ScalarBaseMult(scalar *big.Int) (p256JacPoint, error) {
	k := new(big.Int).Mod(scalar, p256OrderN)
	if k.Sign() < 0 {
		k.Add(k, p256OrderN)
	}
	if k.Sign() == 0 {
		return p256Infinity(), nil
	}
	var rawScalar [32]byte
	k.FillBytes(rawScalar[:])
	defer clear(rawScalar[:])

	priv, err := ecdh.P256().NewPrivateKey(rawScalar[:])
	if err != nil {
		return p256Infinity(), ErrInvalidVOPRFScalar
	}
	uncompressed := priv.PublicKey().Bytes() // 0x04 || X[32] || Y[32]
	if len(uncompressed) != 65 || uncompressed[0] != 0x04 {
		return p256Infinity(), ErrInvalidVOPRFPoint
	}
	x := new(big.Int).SetBytes(uncompressed[1:33])
	y := new(big.Int).SetBytes(uncompressed[33:65])
	return p256FromAffine(x, y), nil
}

func p256SerializeCompressed(pt p256JacPoint) ([]byte, error) {
	ax, ay, err := p256ToAffine(pt)
	if err != nil {
		return nil, err
	}
	// Cross-validate point membership via stdlib crypto/ecdh.P256().
	var uncomp [65]byte
	uncomp[0] = 0x04
	ax.FillBytes(uncomp[1:33])
	ay.FillBytes(uncomp[33:65])
	if _, err := ecdh.P256().NewPublicKey(uncomp[:]); err != nil {
		return nil, ErrInvalidVOPRFPoint
	}
	out := make([]byte, VOPRFElementBytes)
	if ay.Bit(0) == 0 {
		out[0] = 0x02
	} else {
		out[0] = 0x03
	}
	copy(out[1:33], uncomp[1:33])
	return out, nil
}

func p256DeserializeCompressed(buf []byte) (p256JacPoint, error) {
	if len(buf) != VOPRFElementBytes || (buf[0] != 0x02 && buf[0] != 0x03) {
		return p256Infinity(), ErrInvalidVOPRFPoint
	}
	x := new(big.Int).SetBytes(buf[1:33])
	if x.Cmp(p256FieldP) >= 0 {
		return p256Infinity(), ErrInvalidVOPRFPoint
	}
	// rhs = x^3 + a*x + b mod p
	x2 := p256ModP(new(big.Int).Mul(x, x))
	x3 := p256ModP(new(big.Int).Mul(x2, x))
	ax := p256ModP(new(big.Int).Mul(p256CurveA, x))
	rhs := p256ModP(new(big.Int).Add(p256ModP(new(big.Int).Add(x3, ax)), p256CurveB))

	y := new(big.Int).Exp(rhs, p256SqrtExp, p256FieldP)
	if p256ModP(new(big.Int).Mul(y, y)).Cmp(rhs) != 0 {
		return p256Infinity(), ErrInvalidVOPRFPoint
	}
	wantOdd := uint(buf[0] & 1)
	if y.Sign() == 0 && wantOdd == 1 {
		return p256Infinity(), ErrInvalidVOPRFPoint
	}
	if y.Bit(0) != wantOdd {
		y.Sub(p256FieldP, y)
	}

	var uncomp [65]byte
	uncomp[0] = 0x04
	x.FillBytes(uncomp[1:33])
	y.FillBytes(uncomp[33:65])
	if _, err := ecdh.P256().NewPublicKey(uncomp[:]); err != nil {
		return p256Infinity(), ErrInvalidVOPRFPoint
	}
	return p256FromAffine(x, y), nil
}

// expandMessageXMDSHA256 implements RFC 9380 §5.3.1 expand_message_xmd with SHA-256 (b=32, s=64).
func expandMessageXMDSHA256(msg []byte, dst string, lenInBytes int) ([]byte, error) {
	if lenInBytes <= 0 || lenInBytes > 255*sha256.Size {
		return nil, errors.New("auth: expand_message_xmd length out of bounds")
	}
	dstBytes := []byte(dst)
	if len(dstBytes) > 255 {
		h := sha256.New()
		_, _ = h.Write([]byte("H2C-OVERSIZE-DST-"))
		_, _ = h.Write(dstBytes)
		dstBytes = h.Sum(nil)
	}
	dstPrime := make([]byte, len(dstBytes)+1)
	copy(dstPrime, dstBytes)
	dstPrime[len(dstBytes)] = byte(len(dstBytes))

	ell := (lenInBytes + sha256.Size - 1) / sha256.Size
	var zPad [64]byte
	var libStr [2]byte
	binary.BigEndian.PutUint16(libStr[:], uint16(lenInBytes))

	h0 := sha256.New()
	_, _ = h0.Write(zPad[:])
	_, _ = h0.Write(msg)
	_, _ = h0.Write(libStr[:])
	_, _ = h0.Write([]byte{0x00})
	_, _ = h0.Write(dstPrime)
	b0 := h0.Sum(nil)

	h1 := sha256.New()
	_, _ = h1.Write(b0)
	_, _ = h1.Write([]byte{0x01})
	_, _ = h1.Write(dstPrime)
	bi := h1.Sum(nil)

	uniform := make([]byte, 0, ell*sha256.Size)
	uniform = append(uniform, bi...)

	var xored [sha256.Size]byte
	for i := 2; i <= ell; i++ {
		for j := range sha256.Size {
			xored[j] = b0[j] ^ bi[j]
		}
		hi := sha256.New()
		_, _ = hi.Write(xored[:])
		_, _ = hi.Write([]byte{byte(i)})
		_, _ = hi.Write(dstPrime)
		bi = hi.Sum(nil)
		uniform = append(uniform, bi...)
	}
	return uniform[:lenInBytes], nil
}

// mapToCurveSimpleSWUP256 implements RFC 9380 §6.6.2 & §8.2 Simplified Shallue-van de Woestijne-Ulas
// for NIST P-256 (A = -3, B != 0, Z = -10, p == 3 mod 4, cofactor h = 1).
func mapToCurveSimpleSWUP256(u *big.Int) p256JacPoint {
	uMod := p256ModP(u)
	u2 := p256ModP(new(big.Int).Mul(uMod, uMod))
	t1 := p256ModP(new(big.Int).Mul(p256SSWUZ, u2)) // Z * u^2
	t2 := p256ModP(new(big.Int).Mul(t1, t1))         // Z^2 * u^4
	denom := p256ModP(new(big.Int).Add(t1, t2))      // Z^2 * u^4 + Z * u^2

	var x1 *big.Int
	if denom.Sign() == 0 {
		x1 = new(big.Int).Set(p256BOverZA)
	} else {
		tv1 := new(big.Int).ModInverse(denom, p256FieldP)
		onePlusTV1 := p256ModP(new(big.Int).Add(bigOne, tv1))
		x1 = p256ModP(new(big.Int).Mul(p256NegBOverA, onePlusTV1))
	}

	evalG := func(x *big.Int) *big.Int {
		xSq := p256ModP(new(big.Int).Mul(x, x))
		xCu := p256ModP(new(big.Int).Mul(xSq, x))
		ax := p256ModP(new(big.Int).Mul(p256CurveA, x))
		return p256ModP(new(big.Int).Add(p256ModP(new(big.Int).Add(xCu, ax)), p256CurveB))
	}

	gx1 := evalG(x1)
	candY1 := new(big.Int).Exp(gx1, p256SqrtExp, p256FieldP)
	var xOut, yOut *big.Int
	if p256ModP(new(big.Int).Mul(candY1, candY1)).Cmp(gx1) == 0 {
		xOut = x1
		yOut = candY1
	} else {
		x2 := p256ModP(new(big.Int).Mul(t1, x1)) // Z * u^2 * x1
		gx2 := evalG(x2)
		xOut = x2
		yOut = new(big.Int).Exp(gx2, p256SqrtExp, p256FieldP)
	}

	// RFC 9380 §4.1 sgn0(z) = z mod 2 for prime fields.
	if uMod.Bit(0) != yOut.Bit(0) {
		if yOut.Sign() != 0 {
			yOut = new(big.Int).Sub(p256FieldP, yOut)
		}
	}
	return p256FromAffine(xOut, yOut)
}

func hashToCurveP256Jac(msg []byte, dst string) (p256JacPoint, error) {
	uniform, err := expandMessageXMDSHA256(msg, dst, 2*voprfHashToFieldL)
	if err != nil {
		return p256Infinity(), err
	}
	u0 := p256ModP(new(big.Int).SetBytes(uniform[0:voprfHashToFieldL]))
	u1 := p256ModP(new(big.Int).SetBytes(uniform[voprfHashToFieldL : 2*voprfHashToFieldL]))

	q0 := mapToCurveSimpleSWUP256(u0)
	q1 := mapToCurveSimpleSWUP256(u1)
	r := p256Add(q0, q1) // P-256 cofactor h = 1; clear_cofactor is the identity map.
	if r.inf {
		return p256Infinity(), ErrInvalidVOPRFPoint
	}
	return r, nil
}

// HashToCurveP256SSWU hashes arbitrary message bytes onto NIST P-256 using the random-oracle
// suite RFC 9380 §8.2 P256_XMD:SHA-256_SSWU_RO_ (expand_message_xmd + two-element Simplified SWU
// with Z = -10 + elliptic curve point addition) and returns the 33-byte SEC 1 compressed point.
func HashToCurveP256SSWU(msg []byte, dst string) ([]byte, error) {
	if dst == "" {
		return nil, errors.New("auth: RFC 9380 domain separation tag (DST) must be non-empty")
	}
	pt, err := hashToCurveP256Jac(msg, dst)
	if err != nil {
		return nil, err
	}
	return p256SerializeCompressed(pt)
}

func voprfHashToGroup(input []byte) (p256JacPoint, error) {
	return hashToCurveP256Jac(input, "HashToGroup-"+VOPRFContextP256SHA256)
}

func voprfHashToScalar(msg []byte, dst string) (*big.Int, error) {
	uniform, err := expandMessageXMDSHA256(msg, dst, voprfHashToFieldL)
	if err != nil {
		return nil, err
	}
	s := new(big.Int).Mod(new(big.Int).SetBytes(uniform), p256OrderN)
	return s, nil
}

func sampleRandomP256Scalar() (*big.Int, [32]byte, error) {
	var buf [32]byte
	for range 256 {
		if _, err := io.ReadFull(rand.Reader, buf[:]); err != nil {
			return nil, [32]byte{}, fmt.Errorf("auth: VOPRF CSPRNG failure: %w", err)
		}
		k := new(big.Int).SetBytes(buf[:])
		if k.Sign() > 0 && k.Cmp(p256OrderN) < 0 {
			return k, buf, nil
		}
	}
	return nil, [32]byte{}, ErrInvalidVOPRFScalar
}

func parseNonZeroP256Scalar(raw []byte) (*big.Int, [32]byte, error) {
	var out [32]byte
	if len(raw) != VOPRFScalarBytes {
		return nil, out, ErrInvalidVOPRFScalar
	}
	k := new(big.Int).SetBytes(raw)
	if k.Sign() <= 0 || k.Cmp(p256OrderN) >= 0 {
		return nil, out, ErrInvalidVOPRFScalar
	}
	copy(out[:], raw)
	return k, out, nil
}

func appendI2OSP2Prefixed(dst, item []byte) []byte {
	var l [2]byte
	binary.BigEndian.PutUint16(l[:], uint16(len(item)))
	dst = append(dst, l[:]...)
	return append(dst, item...)
}

// VOPRFIssuer holds an RFC 9497 P256-SHA256 Verifiable Oblivious PRF secret scalar k and public key Y = k*G.
// Secret key material is unexported and redacted across String(), GoString(), and MarshalJSON().
type VOPRFIssuer struct {
	sk       *big.Int
	skBytes  [32]byte
	pubBytes [VOPRFElementBytes]byte
	keyID    [32]byte
}

// String redacts VOPRF secret scalar material.
func (iss *VOPRFIssuer) String() string {
	if iss == nil {
		return "<nil>"
	}
	return fmt.Sprintf("VOPRFIssuer{Suite:%q, PublicKey:%x, [REDACTED]}", VOPRFContextP256SHA256, iss.pubBytes[:])
}

// GoString redacts VOPRF secret scalar material when formatted with %#v.
func (iss *VOPRFIssuer) GoString() string { return iss.String() }

// MarshalJSON exports only safe public metadata and redacts secret scalar material.
func (iss *VOPRFIssuer) MarshalJSON() ([]byte, error) {
	if iss == nil {
		return []byte("null"), nil
	}
	return json.Marshal(map[string]any{
		"suite":         VOPRFContextP256SHA256,
		"public_key":    hex.EncodeToString(iss.pubBytes[:]),
		"token_key_id":  hex.EncodeToString(iss.keyID[:]),
		"secret_scalar": "[REDACTED]",
	})
}

// PublicKeyBytes returns a copy of the 33-byte SEC 1 compressed public key Y = k * G.
func (iss *VOPRFIssuer) PublicKeyBytes() []byte {
	if iss == nil {
		return nil
	}
	return bytes.Clone(iss.pubBytes[:])
}

// TokenKeyID returns a copy of the 32-byte RFC 9578 SHA-256 token_key_id over the issuer public key.
func (iss *VOPRFIssuer) TokenKeyID() []byte {
	if iss == nil {
		return nil
	}
	return bytes.Clone(iss.keyID[:])
}

// GenerateVOPRFIssuer generates a fresh RFC 9497 P256-SHA256 VOPRF issuer keypair using crypto/rand.
func GenerateVOPRFIssuer() (*VOPRFIssuer, error) {
	_, raw, err := sampleRandomP256Scalar()
	if err != nil {
		return nil, err
	}
	defer clear(raw[:])
	return NewVOPRFIssuerFromScalar(raw[:])
}

// NewVOPRFIssuerFromScalar constructs a VOPRFIssuer from an exact 32-byte big-endian scalar in [1, n-1].
func NewVOPRFIssuerFromScalar(scalar32 []byte) (*VOPRFIssuer, error) {
	k, raw, err := parseNonZeroP256Scalar(scalar32)
	if err != nil {
		return nil, err
	}
	pubJac, err := p256ScalarBaseMult(k)
	if err != nil {
		return nil, err
	}
	pubComp, err := p256SerializeCompressed(pubJac)
	if err != nil {
		return nil, err
	}
	iss := &VOPRFIssuer{
		sk:      k,
		skBytes: raw,
		keyID:   sha256.Sum256(pubComp),
	}
	copy(iss.pubBytes[:], pubComp)
	return iss, nil
}

// DeriveVOPRFIssuer deterministically derives a VOPRFIssuer per RFC 9497 §3.2.1 DeriveKeyPair(seed, info).
func DeriveVOPRFIssuer(seed []byte, info string) (*VOPRFIssuer, error) {
	if len(seed) < 16 || len(info) > 65535 {
		return nil, ErrInvalidVOPRFScalar
	}
	deriveInput := make([]byte, 0, len(seed)+2+len(info)+1)
	deriveInput = append(deriveInput, seed...)
	deriveInput = appendI2OSP2Prefixed(deriveInput, []byte(info))

	dst := "DeriveKeyPair" + VOPRFContextP256SHA256
	for counter := range 256 {
		attempt := append(bytes.Clone(deriveInput), byte(counter))
		skS, err := voprfHashToScalar(attempt, dst)
		if err != nil {
			return nil, err
		}
		if skS.Sign() != 0 {
			var sBuf [32]byte
			skS.FillBytes(sBuf[:])
			defer clear(sBuf[:])
			return NewVOPRFIssuerFromScalar(sBuf[:])
		}
	}
	return nil, ErrInvalidVOPRFScalar
}

// Evaluate computes Z = k * M and a Chaum-Pedersen DLEQ proof pi = (c, s) proving log_G(Y) == log_M(Z).
func (iss *VOPRFIssuer) Evaluate(blindedElement []byte) ([]byte, []byte, error) {
	return VOPRFEvaluate(iss, blindedElement)
}

// ComputePRFOutput computes the unblinded VOPRF output F_k(input) directly using the issuer secret scalar k.
func (iss *VOPRFIssuer) ComputePRFOutput(input []byte) ([]byte, error) {
	if iss == nil || iss.sk == nil || len(input) > 65535 {
		return nil, ErrInvalidVOPRFScalar
	}
	p, err := voprfHashToGroup(input)
	if err != nil {
		return nil, err
	}
	nPt := p256ScalarMult(p, iss.sk)
	unblinded, err := p256SerializeCompressed(nPt)
	if err != nil {
		return nil, err
	}
	return computeVOPRFFinalizeHash(input, unblinded), nil
}

// VerifyFinalizedOutput verifies in constant time that candidateOutput equals F_k(input).
func (iss *VOPRFIssuer) VerifyFinalizedOutput(input, candidateOutput []byte) error {
	if len(candidateOutput) != VOPRFOutputBytes {
		return ErrInvalidPrivacyPassToken
	}
	expected, err := iss.ComputePRFOutput(input)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(expected, candidateOutput) != 1 {
		return ErrInvalidPrivacyPassToken
	}
	return nil
}

// VOPRFBlindResult holds the client's 33-byte blinded element M = r * H(t) and unexported blinding scalar r.
type VOPRFBlindResult struct {
	BlindedElement []byte
	blindScalar    [32]byte
}

// String redacts the client blinding scalar r.
func (b *VOPRFBlindResult) String() string {
	if b == nil {
		return "<nil>"
	}
	return fmt.Sprintf("VOPRFBlindResult{BlindedElement:%x, BlindScalar:[REDACTED]}", b.BlindedElement)
}

// GoString redacts the client blinding scalar r.
func (b *VOPRFBlindResult) GoString() string { return b.String() }

// BlindScalarBytes returns a fresh copy of the 32-byte blinding scalar r.
func (b *VOPRFBlindResult) BlindScalarBytes() []byte {
	if b == nil {
		return nil
	}
	return bytes.Clone(b.blindScalar[:])
}

// Zeroize overwrites the client blinding scalar r in memory.
func (b *VOPRFBlindResult) Zeroize() {
	if b != nil {
		clear(b.blindScalar[:])
	}
}

// VOPRFBlind hashes input onto P-256 via RFC 9380 P256_XMD:SHA-256_SSWU_RO_ and blinds it with a
// fresh CSPRNG scalar r in [1, n-1]: M = r * HashToGroup(input) (RFC 9497 §3.3.2).
func VOPRFBlind(input []byte) (*VOPRFBlindResult, error) {
	_, rawScalar, err := sampleRandomP256Scalar()
	if err != nil {
		return nil, err
	}
	defer clear(rawScalar[:])
	return VOPRFBlindWithScalar(input, rawScalar[:])
}

// VOPRFBlindWithScalar performs deterministic RFC 9497 VOPRF blinding using an explicit 32-byte scalar r in [1, n-1].
func VOPRFBlindWithScalar(input, scalar32 []byte) (*VOPRFBlindResult, error) {
	if len(input) > 65535 {
		return nil, ErrInvalidVOPRFPoint
	}
	rScalar, rawR, err := parseNonZeroP256Scalar(scalar32)
	if err != nil {
		return nil, err
	}
	hPt, err := voprfHashToGroup(input)
	if err != nil {
		return nil, err
	}
	mPt := p256ScalarMult(hPt, rScalar)
	mBytes, err := p256SerializeCompressed(mPt)
	if err != nil {
		return nil, err
	}
	return &VOPRFBlindResult{
		BlindedElement: mBytes,
		blindScalar:    rawR,
	}, nil
}

func voprfComputeCompositeScalar(bm, ci, di []byte) (*big.Int, error) {
	seedDST := []byte("Seed-" + VOPRFContextP256SHA256)
	seedInput := make([]byte, 0, 2+len(bm)+2+len(seedDST))
	seedInput = appendI2OSP2Prefixed(seedInput, bm)
	seedInput = appendI2OSP2Prefixed(seedInput, seedDST)
	seed := sha256.Sum256(seedInput)

	compInput := make([]byte, 0, 2+len(seed)+2+2+len(ci)+2+len(di))
	compInput = appendI2OSP2Prefixed(compInput, seed[:])
	compInput = append(compInput, 0x00, 0x00) // I2OSP(index=0, 2)
	compInput = appendI2OSP2Prefixed(compInput, ci)
	compInput = appendI2OSP2Prefixed(compInput, di)
	return voprfHashToScalar(compInput, "Composite-"+VOPRFContextP256SHA256)
}

func voprfComputeDLEQChallenge(bm, a0, a1, a2, a3 []byte) (*big.Int, error) {
	chalTag := []byte("Challenge")
	buf := make([]byte, 0, 5*(2+VOPRFElementBytes)+len(chalTag))
	buf = appendI2OSP2Prefixed(buf, bm)
	buf = appendI2OSP2Prefixed(buf, a0)
	buf = appendI2OSP2Prefixed(buf, a1)
	buf = appendI2OSP2Prefixed(buf, a2)
	buf = appendI2OSP2Prefixed(buf, a3)
	buf = append(buf, chalTag...)
	return voprfHashToScalar(buf, "Challenge-"+VOPRFContextP256SHA256)
}

// VOPRFEvaluate evaluates blindedElement (M) under issuer's secret key (Z = k * M) and produces
// the 64-byte RFC 9497 §2.2.1 Chaum-Pedersen DLEQ proof pi = (c, s) proving log_G(Y) == log_M(Z).
func VOPRFEvaluate(issuer *VOPRFIssuer, blindedElement []byte) ([]byte, []byte, error) {
	_, nonceBytes, err := sampleRandomP256Scalar()
	if err != nil {
		return nil, nil, err
	}
	defer clear(nonceBytes[:])
	return VOPRFEvaluateDeterministic(issuer, blindedElement, nonceBytes[:])
}

// VOPRFEvaluateDeterministic evaluates blindedElement using an explicit 32-byte DLEQ proof nonce scalar
// (matching RFC 9497 §2.2.1 GenerateProof(k, G, Y, [M], [Z]) deterministically for cross-language test vectors).
func VOPRFEvaluateDeterministic(issuer *VOPRFIssuer, blindedElement, proofRandomScalar32 []byte) ([]byte, []byte, error) {
	if issuer == nil || issuer.sk == nil {
		return nil, nil, ErrInvalidVOPRFScalar
	}
	rProof, _, err := parseNonZeroP256Scalar(proofRandomScalar32)
	if err != nil {
		return nil, nil, err
	}
	mPt, err := p256DeserializeCompressed(blindedElement)
	if err != nil {
		return nil, nil, err
	}
	zPt := p256ScalarMult(mPt, issuer.sk)
	zBytes, err := p256SerializeCompressed(zPt)
	if err != nil {
		return nil, nil, err
	}

	d0, err := voprfComputeCompositeScalar(issuer.pubBytes[:], blindedElement, zBytes)
	if err != nil {
		return nil, nil, err
	}
	if d0.Sign() == 0 {
		return nil, nil, ErrInvalidVOPRFProof
	}
	mComp := p256ScalarMult(mPt, d0)
	zComp := p256ScalarMult(mComp, issuer.sk)
	a0, err := p256SerializeCompressed(mComp)
	if err != nil {
		return nil, nil, err
	}
	a1, err := p256SerializeCompressed(zComp)
	if err != nil {
		return nil, nil, err
	}

	t2, err := p256ScalarBaseMult(rProof)
	if err != nil {
		return nil, nil, err
	}
	t3 := p256ScalarMult(mComp, rProof)
	a2, err := p256SerializeCompressed(t2)
	if err != nil {
		return nil, nil, err
	}
	a3, err := p256SerializeCompressed(t3)
	if err != nil {
		return nil, nil, err
	}

	cScalar, err := voprfComputeDLEQChallenge(issuer.pubBytes[:], a0, a1, a2, a3)
	if err != nil {
		return nil, nil, err
	}
	// s = (rProof - c * k) mod n
	ck := new(big.Int).Mod(new(big.Int).Mul(cScalar, issuer.sk), p256OrderN)
	sScalar := new(big.Int).Mod(new(big.Int).Sub(rProof, ck), p256OrderN)
	if sScalar.Sign() < 0 {
		sScalar.Add(sScalar, p256OrderN)
	}

	proof := make([]byte, VOPRFProofBytes)
	cScalar.FillBytes(proof[0:32])
	sScalar.FillBytes(proof[32:64])
	return zBytes, proof, nil
}

// VerifyVOPRFDLEQProof verifies an RFC 9497 §2.2.2 Chaum-Pedersen DLEQ proof pi = (c, s)
// confirming Z = k * M was evaluated with the exact discrete logarithm k of Y = k * G.
func VerifyVOPRFDLEQProof(issuerPublicKey, blindedElement, evaluatedElement, proof []byte) error {
	if len(proof) != VOPRFProofBytes {
		return ErrInvalidVOPRFProof
	}
	yPt, err := p256DeserializeCompressed(issuerPublicKey)
	if err != nil {
		return ErrInvalidVOPRFPoint
	}
	mPt, err := p256DeserializeCompressed(blindedElement)
	if err != nil {
		return ErrInvalidVOPRFPoint
	}
	zPt, err := p256DeserializeCompressed(evaluatedElement)
	if err != nil {
		return ErrInvalidVOPRFPoint
	}

	cScalar := new(big.Int).SetBytes(proof[0:32])
	sScalar := new(big.Int).SetBytes(proof[32:64])
	if cScalar.Cmp(p256OrderN) >= 0 || sScalar.Cmp(p256OrderN) >= 0 {
		return ErrInvalidVOPRFProof
	}

	d0, err := voprfComputeCompositeScalar(issuerPublicKey, blindedElement, evaluatedElement)
	if err != nil || d0.Sign() == 0 {
		return ErrInvalidVOPRFProof
	}
	mComp := p256ScalarMult(mPt, d0)
	zComp := p256ScalarMult(zPt, d0)
	a0, err := p256SerializeCompressed(mComp)
	if err != nil {
		return ErrInvalidVOPRFProof
	}
	a1, err := p256SerializeCompressed(zComp)
	if err != nil {
		return ErrInvalidVOPRFProof
	}

	// t2 = s*G + c*Y; t3 = s*M_comp + c*Z_comp
	sG, err := p256ScalarBaseMult(sScalar)
	if err != nil {
		return ErrInvalidVOPRFProof
	}
	cY := p256ScalarMult(yPt, cScalar)
	t2 := p256Add(sG, cY)
	a2, err := p256SerializeCompressed(t2)
	if err != nil {
		return ErrInvalidVOPRFProof
	}

	sM := p256ScalarMult(mComp, sScalar)
	cZ := p256ScalarMult(zComp, cScalar)
	t3 := p256Add(sM, cZ)
	a3, err := p256SerializeCompressed(t3)
	if err != nil {
		return ErrInvalidVOPRFProof
	}

	expectedC, err := voprfComputeDLEQChallenge(issuerPublicKey, a0, a1, a2, a3)
	if err != nil {
		return ErrInvalidVOPRFProof
	}
	var expectedCBytes [32]byte
	expectedC.FillBytes(expectedCBytes[:])
	if subtle.ConstantTimeCompare(proof[0:32], expectedCBytes[:]) != 1 {
		return ErrInvalidVOPRFProof
	}
	return nil
}

func computeVOPRFFinalizeHash(input, unblindedElement []byte) []byte {
	finalizeTag := []byte("Finalize")
	buf := make([]byte, 0, 2+len(input)+2+len(unblindedElement)+len(finalizeTag))
	buf = appendI2OSP2Prefixed(buf, input)
	buf = appendI2OSP2Prefixed(buf, unblindedElement)
	buf = append(buf, finalizeTag...)
	sum := sha256.Sum256(buf)
	return sum[:]
}

// VOPRFFinalize verifies the issuer's Chaum-Pedersen DLEQ proof pi = (c, s), unblinds N = r^-1 * Z,
// and computes the 32-byte RFC 9497 §3.3.2 VOPRF output SHA-256(I2OSP(len(t),2)||t||I2OSP(33,2)||N||"Finalize").
func VOPRFFinalize(input []byte, blind *VOPRFBlindResult, evaluatedElement, proof, issuerPublicKey []byte) ([]byte, error) {
	if blind == nil || len(blind.BlindedElement) != VOPRFElementBytes || len(input) > 65535 {
		return nil, ErrInvalidVOPRFScalar
	}
	rScalar, _, err := parseNonZeroP256Scalar(blind.blindScalar[:])
	if err != nil {
		return nil, err
	}
	if err := VerifyVOPRFDLEQProof(issuerPublicKey, blind.BlindedElement, evaluatedElement, proof); err != nil {
		return nil, err
	}
	zPt, err := p256DeserializeCompressed(evaluatedElement)
	if err != nil {
		return nil, err
	}
	rInv := new(big.Int).ModInverse(rScalar, p256OrderN)
	if rInv == nil {
		return nil, ErrInvalidVOPRFScalar
	}
	nPt := p256ScalarMult(zPt, rInv)
	unblinded, err := p256SerializeCompressed(nPt)
	if err != nil {
		return nil, err
	}
	return computeVOPRFFinalizeHash(input, unblinded), nil
}

// PrivacyPassChallenge represents an RFC 9577 §2.1 TokenChallenge structure for Type 0x0001 VOPRF tokens.
type PrivacyPassChallenge struct {
	TokenType         uint16
	IssuerName        string
	RedemptionContext []byte // 0 or 32 bytes per RFC 9577 §2.1.1
	OriginInfo        string
}

// MarshalBinary serializes TokenChallenge per RFC 9577 §2.1 TLS presentation syntax.
func (c PrivacyPassChallenge) MarshalBinary() ([]byte, error) {
	tokType := c.TokenType
	if tokType == 0 {
		tokType = PrivacyPassTokenTypeVOPRFP256
	}
	issName := strings.TrimSpace(c.IssuerName)
	if issName == "" || len(issName) > 65535 {
		return nil, ErrInvalidPrivacyPassToken
	}
	if len(c.RedemptionContext) != 0 && len(c.RedemptionContext) != 32 {
		return nil, ErrInvalidPrivacyPassToken
	}
	if len(c.OriginInfo) > 65535 {
		return nil, ErrInvalidPrivacyPassToken
	}

	out := make([]byte, 0, 2+2+len(issName)+1+len(c.RedemptionContext)+2+len(c.OriginInfo))
	var u16 [2]byte
	binary.BigEndian.PutUint16(u16[:], tokType)
	out = append(out, u16[:]...)
	out = appendI2OSP2Prefixed(out, []byte(issName))
	out = append(out, byte(len(c.RedemptionContext)))
	out = append(out, c.RedemptionContext...)
	out = appendI2OSP2Prefixed(out, []byte(c.OriginInfo))
	return out, nil
}

// Digest returns SHA-256(MarshalBinary()) used as challenge_digest (`context`) in RFC 9577 §2.2.
func (c PrivacyPassChallenge) Digest() ([32]byte, error) {
	raw, err := c.MarshalBinary()
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

// ParsePrivacyPassChallenge parses an RFC 9577 §2.1 binary TokenChallenge.
func ParsePrivacyPassChallenge(raw []byte) (*PrivacyPassChallenge, error) {
	if len(raw) < 7 {
		return nil, ErrInvalidPrivacyPassToken
	}
	tokType := binary.BigEndian.Uint16(raw[0:2])
	issLen := int(binary.BigEndian.Uint16(raw[2:4]))
	pos := 4
	if issLen == 0 || pos+issLen+1 > len(raw) {
		return nil, ErrInvalidPrivacyPassToken
	}
	issName := string(raw[pos : pos+issLen])
	pos += issLen

	ctxLen := int(raw[pos])
	pos++
	if (ctxLen != 0 && ctxLen != 32) || pos+ctxLen+2 > len(raw) {
		return nil, ErrInvalidPrivacyPassToken
	}
	redCtx := bytes.Clone(raw[pos : pos+ctxLen])
	pos += ctxLen

	origLen := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
	pos += 2
	if pos+origLen != len(raw) {
		return nil, ErrInvalidPrivacyPassToken
	}
	return &PrivacyPassChallenge{
		TokenType:         tokType,
		IssuerName:        issName,
		RedemptionContext: redCtx,
		OriginInfo:        string(raw[pos : pos+origLen]),
	}, nil
}

// PrivacyPassToken represents a finalized 130-byte RFC 9577 / RFC 9578 Type 0x0001 anonymous rate-limit token.
type PrivacyPassToken struct {
	TokenType       uint16
	Nonce           [32]byte
	ChallengeDigest [32]byte
	TokenKeyID      [32]byte
	Authenticator   [32]byte
}

// TokenInput returns the 98-byte token_input (`token_type[2] || nonce[32] || context[32] || key_id[32]`).
func (t *PrivacyPassToken) TokenInput() []byte {
	var out [PrivacyPassTokenInputBytes]byte
	binary.BigEndian.PutUint16(out[0:2], t.TokenType)
	copy(out[2:34], t.Nonce[:])
	copy(out[34:66], t.ChallengeDigest[:])
	copy(out[66:98], t.TokenKeyID[:])
	return out[:]
}

// Bytes serializes the 130-byte binary Privacy Pass token.
func (t *PrivacyPassToken) Bytes() []byte {
	var out [PrivacyPassTokenBytes]byte
	copy(out[0:PrivacyPassTokenInputBytes], t.TokenInput())
	copy(out[PrivacyPassTokenInputBytes:], t.Authenticator[:])
	return out[:]
}

// EncodeBase64URL encodes the 130-byte token using unpadded RFC 4648 base64url (RFC 9577 §2.2).
func (t *PrivacyPassToken) EncodeBase64URL() string {
	return base64.RawURLEncoding.EncodeToString(t.Bytes())
}

// AuthorizationHeader formats `PrivateToken token="<base64url>"` for HTTP `Authorization`.
func (t *PrivacyPassToken) AuthorizationHeader() string {
	return PrivacyPassAuthScheme + " token=" + t.EncodeBase64URL()
}

// ParsePrivacyPassTokenBytes parses a 130-byte RFC 9578 Type 0x0001 binary token.
func ParsePrivacyPassTokenBytes(raw []byte) (*PrivacyPassToken, error) {
	if len(raw) != PrivacyPassTokenBytes {
		return nil, ErrInvalidPrivacyPassToken
	}
	tokType := binary.BigEndian.Uint16(raw[0:2])
	if tokType != PrivacyPassTokenTypeVOPRFP256 {
		return nil, ErrInvalidPrivacyPassToken
	}
	tok := &PrivacyPassToken{TokenType: tokType}
	copy(tok.Nonce[:], raw[2:34])
	copy(tok.ChallengeDigest[:], raw[34:66])
	copy(tok.TokenKeyID[:], raw[66:98])
	copy(tok.Authenticator[:], raw[98:130])
	return tok, nil
}

// PrivacyPassIssuanceState retains client-side secret blinding state between request preparation and finalization.
type PrivacyPassIssuanceState struct {
	Nonce           [32]byte
	ChallengeDigest [32]byte
	TokenKeyID      [32]byte
	IssuerPublicKey [VOPRFElementBytes]byte
	TokenInput      [PrivacyPassTokenInputBytes]byte
	Blind           *VOPRFBlindResult
}

// PreparePrivacyPassTokenRequest prepares an RFC 9578 §5.1 blinded `TokenRequest` (36 bytes) for `challengeBytes`.
func PreparePrivacyPassTokenRequest(challengeBytes, issuerPublicKey []byte) (*PrivacyPassIssuanceState, []byte, error) {
	var nonce [32]byte
	if _, err := io.ReadFull(rand.Reader, nonce[:]); err != nil {
		return nil, nil, err
	}
	_, rawBlind, err := sampleRandomP256Scalar()
	if err != nil {
		return nil, nil, err
	}
	defer clear(rawBlind[:])
	return PreparePrivacyPassTokenRequestDeterministic(challengeBytes, issuerPublicKey, nonce[:], rawBlind[:])
}

// PreparePrivacyPassTokenRequestDeterministic prepares a blinded `TokenRequest` with explicit client nonce and blind scalar.
func PreparePrivacyPassTokenRequestDeterministic(challengeBytes, issuerPublicKey, nonce32, blindScalar32 []byte) (*PrivacyPassIssuanceState, []byte, error) {
	if len(issuerPublicKey) != VOPRFElementBytes || len(nonce32) != 32 {
		return nil, nil, ErrInvalidPrivacyPassToken
	}
	if _, err := p256DeserializeCompressed(issuerPublicKey); err != nil {
		return nil, nil, err
	}
	parsedChal, err := ParsePrivacyPassChallenge(challengeBytes)
	if err != nil || parsedChal.TokenType != PrivacyPassTokenTypeVOPRFP256 {
		return nil, nil, ErrInvalidPrivacyPassToken
	}
	chalDigest := sha256.Sum256(challengeBytes)
	keyID := sha256.Sum256(issuerPublicKey)

	var tokInput [PrivacyPassTokenInputBytes]byte
	binary.BigEndian.PutUint16(tokInput[0:2], PrivacyPassTokenTypeVOPRFP256)
	copy(tokInput[2:34], nonce32)
	copy(tokInput[34:66], chalDigest[:])
	copy(tokInput[66:98], keyID[:])

	blindRes, err := VOPRFBlindWithScalar(tokInput[:], blindScalar32)
	if err != nil {
		return nil, nil, err
	}

	var req [PrivacyPassTokenRequestBytes]byte
	binary.BigEndian.PutUint16(req[0:2], PrivacyPassTokenTypeVOPRFP256)
	req[2] = keyID[31] // truncated_token_key_id (LSB of SHA-256(pkI), RFC 9578 §5.2)
	copy(req[3:36], blindRes.BlindedElement)

	st := &PrivacyPassIssuanceState{
		ChallengeDigest: chalDigest,
		TokenKeyID:      keyID,
		TokenInput:      tokInput,
		Blind:           blindRes,
	}
	copy(st.Nonce[:], nonce32)
	copy(st.IssuerPublicKey[:], issuerPublicKey)
	return st, req[:], nil
}

// FinalizePrivacyPassToken verifies the issuer's 97-byte `TokenResponse` DLEQ proof and unblinds the 130-byte token.
func FinalizePrivacyPassToken(state *PrivacyPassIssuanceState, tokenResponse []byte) (*PrivacyPassToken, error) {
	if state == nil || state.Blind == nil || len(tokenResponse) != PrivacyPassTokenResponseBytes {
		return nil, ErrInvalidPrivacyPassToken
	}
	evalElem := tokenResponse[0:VOPRFElementBytes]
	proof := tokenResponse[VOPRFElementBytes:PrivacyPassTokenResponseBytes]
	authenticator, err := VOPRFFinalize(state.TokenInput[:], state.Blind, evalElem, proof, state.IssuerPublicKey[:])
	if err != nil {
		return nil, err
	}
	tok := &PrivacyPassToken{
		TokenType:       PrivacyPassTokenTypeVOPRFP256,
		Nonce:           state.Nonce,
		ChallengeDigest: state.ChallengeDigest,
		TokenKeyID:      state.TokenKeyID,
	}
	copy(tok.Authenticator[:], authenticator)
	return tok, nil
}

// PrivacyPassIssuerConfig configures a PrivacyPassIssuer.
type PrivacyPassIssuerConfig struct {
	IssuerName          string
	DefaultOriginInfo   string
	VOPRF               *VOPRFIssuer
	MaxTrackedTokens    int
	DoubleSpendCacheTTL time.Duration
	Now                 func() time.Time
}

type privacyPassRedeemedRecord struct {
	expiresAt time.Time
	strikes   uint64
}

// PrivacyPassIssuer issues unlinkable RFC 9578 Type 0x0001 VOPRF tokens and enforces atomic
// double-spend strike detection on token redemption without storing issuance transcripts.
type PrivacyPassIssuer struct {
	issuerName        string
	defaultOriginInfo string
	voprf             *VOPRFIssuer
	maxTracked        int
	strikeTTL         time.Duration
	nowFn             func() time.Time

	mu       sync.Mutex
	redeemed map[[32]byte]*privacyPassRedeemedRecord
	order    [][32]byte
}

// NewPrivacyPassIssuer constructs a PrivacyPassIssuer backed by an RFC 9497 P256-SHA256 VOPRF keypair.
func NewPrivacyPassIssuer(cfg PrivacyPassIssuerConfig) (*PrivacyPassIssuer, error) {
	voprf := cfg.VOPRF
	if voprf == nil {
		var err error
		voprf, err = GenerateVOPRFIssuer()
		if err != nil {
			return nil, err
		}
	}
	issName := strings.TrimSpace(cfg.IssuerName)
	if issName == "" {
		issName = "issuer.rawgo.local"
	}
	maxTracked := cfg.MaxTrackedTokens
	if maxTracked <= 0 {
		maxTracked = defaultPrivacyPassMaxStrike
	}
	ttl := cfg.DoubleSpendCacheTTL
	if ttl <= 0 {
		ttl = defaultPrivacyPassStrikeTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &PrivacyPassIssuer{
		issuerName:        issName,
		defaultOriginInfo: strings.TrimSpace(cfg.DefaultOriginInfo),
		voprf:             voprf,
		maxTracked:        maxTracked,
		strikeTTL:         ttl,
		nowFn:             nowFn,
		redeemed:          make(map[[32]byte]*privacyPassRedeemedRecord),
	}, nil
}

// VOPRF returns the underlying VOPRFIssuer.
func (p *PrivacyPassIssuer) VOPRF() *VOPRFIssuer {
	if p == nil {
		return nil
	}
	return p.voprf
}

// PublicKeyBytes returns the 33-byte SEC 1 compressed VOPRF public key.
func (p *PrivacyPassIssuer) PublicKeyBytes() []byte {
	if p == nil || p.voprf == nil {
		return nil
	}
	return p.voprf.PublicKeyBytes()
}

// TokenKeyID returns the 32-byte SHA-256 token_key_id.
func (p *PrivacyPassIssuer) TokenKeyID() []byte {
	if p == nil || p.voprf == nil {
		return nil
	}
	return p.voprf.TokenKeyID()
}

// IssueChallenge constructs a binary RFC 9577 TokenChallenge and formats the corresponding
// `WWW-Authenticate: PrivateToken challenge="...", token-key="..."` header value.
func (p *PrivacyPassIssuer) IssueChallenge(originInfo string, redemptionContext []byte) ([]byte, string, error) {
	if p == nil || p.voprf == nil {
		return nil, "", ErrInvalidPrivacyPassToken
	}
	orig := strings.TrimSpace(originInfo)
	if orig == "" {
		orig = p.defaultOriginInfo
	}
	chal := PrivacyPassChallenge{
		TokenType:         PrivacyPassTokenTypeVOPRFP256,
		IssuerName:        p.issuerName,
		RedemptionContext: redemptionContext,
		OriginInfo:        orig,
	}
	chalBytes, err := chal.MarshalBinary()
	if err != nil {
		return nil, "", err
	}
	hdr := fmt.Sprintf(`%s challenge=%q, token-key=%q`,
		PrivacyPassAuthScheme,
		base64.RawURLEncoding.EncodeToString(chalBytes),
		base64.RawURLEncoding.EncodeToString(p.voprf.PublicKeyBytes()),
	)
	return chalBytes, hdr, nil
}

// EvaluateTokenRequest processes a 36-byte RFC 9578 §5.2 `TokenRequest` and returns a 97-byte `TokenResponse`
// (`evaluated_msg[33] || evaluate_proof[64]`) without learning anything about the client's token_input or nonce.
func (p *PrivacyPassIssuer) EvaluateTokenRequest(tokenReq []byte) ([]byte, error) {
	if p == nil || p.voprf == nil || len(tokenReq) != PrivacyPassTokenRequestBytes {
		return nil, ErrInvalidPrivacyPassToken
	}
	tokType := binary.BigEndian.Uint16(tokenReq[0:2])
	if tokType != PrivacyPassTokenTypeVOPRFP256 {
		return nil, ErrInvalidPrivacyPassToken
	}
	keyID := p.voprf.TokenKeyID()
	if tokenReq[2] != keyID[31] {
		return nil, ErrInvalidPrivacyPassToken
	}
	evalElem, proof, err := VOPRFEvaluate(p.voprf, tokenReq[3:36])
	if err != nil {
		return nil, err
	}
	resp := make([]byte, PrivacyPassTokenResponseBytes)
	copy(resp[0:VOPRFElementBytes], evalElem)
	copy(resp[VOPRFElementBytes:], proof)
	return resp, nil
}

// ServeTokenIssuanceHTTP implements the RFC 9578 `application/private-token-request` -> `application/private-token-response` endpoint.
func (p *PrivacyPassIssuer) ServeTokenIssuanceHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	rawReq, err := io.ReadAll(io.LimitReader(r.Body, PrivacyPassTokenRequestBytes+1))
	if err != nil || len(rawReq) != PrivacyPassTokenRequestBytes {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	resp, err := p.EvaluateTokenRequest(rawReq)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/private-token-response")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp)
}

// PrivacyPassVerifyOptions optionally binds token redemption to a specific expected challenge digest.
type PrivacyPassVerifyOptions struct {
	ExpectedChallengeDigest []byte
	Now                     func() time.Time
}

// VerifiedPrivacyPassToken summarizes a verified, newly-redeemed Privacy Pass token.
type VerifiedPrivacyPassToken struct {
	TokenType       uint16
	Nonce           [32]byte
	ChallengeDigest [32]byte
	TokenKeyID      [32]byte
	RedeemedAt      time.Time
}

func extractPrivateTokenBase64(tokenOrHeader string) (string, error) {
	s := strings.TrimSpace(tokenOrHeader)
	if s == "" || containsForbiddenFieldChars(s) {
		return "", ErrInvalidPrivacyPassToken
	}
	if len(s) > len(PrivacyPassAuthScheme) && strings.EqualFold(s[:len(PrivacyPassAuthScheme)], PrivacyPassAuthScheme) {
		rest := strings.TrimSpace(s[len(PrivacyPassAuthScheme):])
		for _, part := range strings.Split(rest, ",") {
			kv := strings.TrimSpace(part)
			eq := strings.IndexByte(kv, '=')
			if eq <= 0 {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(kv[:eq]), "token") {
				val := strings.TrimSpace(kv[eq+1:])
				val = strings.Trim(val, `"`)
				if val == "" {
					return "", ErrInvalidPrivacyPassToken
				}
				return val, nil
			}
		}
		return "", ErrInvalidPrivacyPassToken
	}
	return s, nil
}

func decodeFlexibleBase64URL(s string) ([]byte, error) {
	cleaned := strings.TrimRight(s, "=")
	if cleaned == "" || strings.ContainsAny(cleaned, " \t\r\n") {
		return nil, ErrInvalidPrivacyPassToken
	}
	if strings.ContainsAny(cleaned, "+/") {
		return base64.RawStdEncoding.DecodeString(cleaned)
	}
	return base64.RawURLEncoding.DecodeString(cleaned)
}

// VerifyPrivacyPassToken validates a 130-byte RFC 9577 / RFC 9578 Type 0x0001 token (passed either as
// raw base64url or an `Authorization: PrivateToken token=...` header) against `issuer`, enforcing
// constant-time VOPRF MAC verification and atomic double-spend strike rejection (`ErrPrivacyPassDoubleSpend`).
func VerifyPrivacyPassToken(issuer *PrivacyPassIssuer, tokenOrHeader string, opts *PrivacyPassVerifyOptions) (*VerifiedPrivacyPassToken, error) {
	if issuer == nil || issuer.voprf == nil {
		return nil, ErrInvalidPrivacyPassToken
	}
	b64Tok, err := extractPrivateTokenBase64(tokenOrHeader)
	if err != nil {
		return nil, err
	}
	rawTok, err := decodeFlexibleBase64URL(b64Tok)
	if err != nil {
		return nil, ErrInvalidPrivacyPassToken
	}
	tok, err := ParsePrivacyPassTokenBytes(rawTok)
	if err != nil {
		return nil, err
	}

	if subtle.ConstantTimeCompare(tok.TokenKeyID[:], issuer.voprf.keyID[:]) != 1 {
		return nil, ErrInvalidPrivacyPassToken
	}
	if opts != nil && len(opts.ExpectedChallengeDigest) > 0 {
		if len(opts.ExpectedChallengeDigest) != 32 ||
			subtle.ConstantTimeCompare(tok.ChallengeDigest[:], opts.ExpectedChallengeDigest) != 1 {
			return nil, ErrInvalidPrivacyPassToken
		}
	}

	tokInput := tok.TokenInput()
	if err := issuer.voprf.VerifyFinalizedOutput(tokInput, tok.Authenticator[:]); err != nil {
		return nil, err
	}

	now := issuer.nowFn()
	if opts != nil && opts.Now != nil {
		now = opts.Now().UTC()
	}

	strikeKey := sha256.Sum256(tokInput)
	issuer.mu.Lock()
	defer issuer.mu.Unlock()

	if rec, exists := issuer.redeemed[strikeKey]; exists {
		if now.Before(rec.expiresAt) {
			rec.strikes++
			return nil, ErrPrivacyPassDoubleSpend
		}
		delete(issuer.redeemed, strikeKey)
	}
	if len(issuer.redeemed) >= issuer.maxTracked {
		issuer.evictExpiredLocked(now)
	}
	issuer.redeemed[strikeKey] = &privacyPassRedeemedRecord{
		expiresAt: now.Add(issuer.strikeTTL),
		strikes:   0,
	}
	issuer.order = append(issuer.order, strikeKey)

	return &VerifiedPrivacyPassToken{
		TokenType:       tok.TokenType,
		Nonce:           tok.Nonce,
		ChallengeDigest: tok.ChallengeDigest,
		TokenKeyID:      tok.TokenKeyID,
		RedeemedAt:      now,
	}, nil
}

// DoubleSpendStrikes returns the number of rejected replay attempts recorded for a redeemed token.
func (p *PrivacyPassIssuer) DoubleSpendStrikes(tok *PrivacyPassToken) uint64 {
	if p == nil || tok == nil {
		return 0
	}
	strikeKey := sha256.Sum256(tok.TokenInput())
	p.mu.Lock()
	defer p.mu.Unlock()
	if rec, ok := p.redeemed[strikeKey]; ok {
		return rec.strikes
	}
	return 0
}

func (p *PrivacyPassIssuer) evictExpiredLocked(now time.Time) {
	kept := p.order[:0]
	for _, k := range p.order {
		rec, ok := p.redeemed[k]
		if !ok {
			continue
		}
		if !now.Before(rec.expiresAt) {
			delete(p.redeemed, k)
			continue
		}
		kept = append(kept, k)
	}
	p.order = kept
	for len(p.redeemed) >= p.maxTracked && len(p.order) > 0 {
		oldest := p.order[0]
		p.order = p.order[1:]
		delete(p.redeemed, oldest)
	}
}

// RequirePrivateTokenMiddleware protects an HTTP handler with unlinkable RFC 9577 PrivateToken rate-limit authentication.
func (p *PrivacyPassIssuer) RequirePrivateTokenMiddleware(originInfo string, expectedChallengeDigest []byte) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHdr := r.Header.Get("Authorization")
			if authHdr == "" {
				_, wwwHdr, err := p.IssueChallenge(originInfo, nil)
				if err == nil {
					w.Header().Set("WWW-Authenticate", wwwHdr)
				}
				writeAuthError(w, r, http.StatusUnauthorized, ErrInvalidPrivacyPassToken)
				return
			}
			_, err := VerifyPrivacyPassToken(p, authHdr, &PrivacyPassVerifyOptions{
				ExpectedChallengeDigest: expectedChallengeDigest,
			})
			if err != nil {
				_, wwwHdr, chalErr := p.IssueChallenge(originInfo, nil)
				if chalErr == nil {
					w.Header().Set("WWW-Authenticate", wwwHdr)
				}
				writeAuthError(w, r, http.StatusUnauthorized, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ============================================================================
// 2. W3C Device-Bound Session Credentials (DBSC)
//    (Sec-Session-Registration, Sec-Session-Challenge, Sec-Session-Response)
// ============================================================================

const (
	DBSCJWTTyp             = "dbsc+jwt"
	DBSCHeaderRegistration = "Sec-Session-Registration"
	DBSCHeaderChallenge    = "Sec-Session-Challenge"
	DBSCHeaderResponse     = "Sec-Session-Response"
	DBSCHeaderSessionID    = "Sec-Session-Id"
	DBSCAlgES256           = "ES256"
	DBSCAlgEdDSA           = "EdDSA"

	defaultDBSCCookieName  = "__Host-rawgo_dbsc"
	defaultDBSCCookieTTL   = 5 * time.Minute
	defaultDBSCSessionTTL  = 24 * time.Hour
	defaultDBSCChalTTL     = 2 * time.Minute
	defaultDBSCRegPath     = "/auth/dbsc/register"
	defaultDBSCRefreshPath = "/auth/dbsc/refresh"
	maxDBSCJWTBytes        = 16384
)

// DBSCSessionRegistration holds the server-side state of a hardware-key-bound W3C DBSC session.
type DBSCSessionRegistration struct {
	SessionID            string         `json:"session_identifier"`
	Subject              string         `json:"subject"`
	Alg                  string         `json:"alg"`
	DeviceJKT            string         `json:"device_jkt"`
	PublicJWK            map[string]any `json:"public_jwk"`
	ScopeOrigin          string         `json:"scope_origin"`
	IncludeSite          bool           `json:"include_site"`
	RefreshURL           string         `json:"refresh_url"`
	CookieName           string         `json:"cookie_name"`
	CookieAttributes     string         `json:"cookie_attributes"`
	DeviceBindingContext string         `json:"device_binding_context,omitempty"`
	RotationEpoch        uint64         `json:"rotation_epoch"`
	CreatedAt            time.Time      `json:"created_at"`
	LastRotatedAt        time.Time      `json:"last_rotated_at"`
	CookieExpiresAt      time.Time      `json:"cookie_expires_at"`
	AbsoluteExpiresAt    time.Time      `json:"absolute_expires_at"`
	Revoked              bool           `json:"revoked"`

	ecdsaPub   *ecdsa.PublicKey
	ed25519Pub ed25519.PublicKey
}

// Clone returns a safe copy of DBSCSessionRegistration.
func (reg *DBSCSessionRegistration) Clone() *DBSCSessionRegistration {
	if reg == nil {
		return nil
	}
	cp := *reg
	if reg.PublicJWK != nil {
		cp.PublicJWK = make(map[string]any, len(reg.PublicJWK))
		for k, v := range reg.PublicJWK {
			cp.PublicJWK[k] = v
		}
	}
	if reg.ed25519Pub != nil {
		cp.ed25519Pub = bytes.Clone(reg.ed25519Pub)
	}
	return &cp
}

// DBSCRefreshChallenge represents a single-use W3C DBSC `Sec-Session-Challenge` nonce bound to a session.
type DBSCRefreshChallenge struct {
	Challenge string    `json:"challenge"`
	SessionID string    `json:"session_id"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Consumed  bool      `json:"consumed"`
}

// HeaderValue formats `Sec-Session-Challenge: "<challenge>";id="<SessionID>"` per W3C DBSC §4.2.
func (c *DBSCRefreshChallenge) HeaderValue() string {
	if c == nil {
		return ""
	}
	chalStr, err := formatRFC8941String(c.Challenge)
	if err != nil {
		chalStr = `"` + c.Challenge + `"`
	}
	idStr, err := formatRFC8941String(c.SessionID)
	if err != nil {
		idStr = `"` + c.SessionID + `"`
	}
	return chalStr + ";id=" + idStr
}

type dbscPendingRegistration struct {
	challenge         string
	subject           string
	authorizationBind string
	expiresAt         time.Time
	consumed          bool
}

// DBSCServerConfig configures a W3C Device-Bound Session Credentials server.
type DBSCServerConfig struct {
	Origin                    string
	CookieSecret              []byte
	CookieName                string
	CookieSecure              *bool
	IncludeSite               bool
	RegistrationPath          string
	RefreshPath               string
	CookieTTL                 time.Duration
	SessionTTL                time.Duration
	ChallengeTTL              time.Duration
	ClockSkew                 time.Duration
	RequireRegistrationTicket bool
	BindDeviceContextHeader   string // e.g., "Sec-CH-UA-Platform" or custom TLS/device fingerprint header
	Now                       func() time.Time
}

// DBSCServer manages W3C Device-Bound Session Credentials registration, challenge issuance,
// hardware-key `dbsc+jwt` proof verification (`ES256`/`EdDSA`), and short-lived cookie rotation.
type DBSCServer struct {
	origin                  string
	cookieSecret            [32]byte
	cookieName              string
	cookieSecure            bool
	includeSite             bool
	registrationPath        string
	refreshPath             string
	cookieTTL               time.Duration
	sessionTTL              time.Duration
	challengeTTL            time.Duration
	clockSkew               time.Duration
	requireRegTicket        bool
	bindDeviceContextHeader string
	nowFn                   func() time.Time

	mu           sync.Mutex
	pendingRegs  map[string]*dbscPendingRegistration
	sessions     map[string]*DBSCSessionRegistration
	refreshChals map[string]*DBSCRefreshChallenge
}

// NewDBSCServer creates a new W3C DBSC server.
func NewDBSCServer(cfg DBSCServerConfig) (*DBSCServer, error) {
	origin := strings.TrimRight(strings.TrimSpace(cfg.Origin), "/")
	if origin == "" {
		origin = "https://app.rawgo.local"
	}
	parsedOrigin, err := url.Parse(origin)
	if err != nil || (parsedOrigin.Scheme != "https" && parsedOrigin.Scheme != "http") || parsedOrigin.Host == "" {
		return nil, ErrDBSCRegistrationInvalid
	}

	var secret [32]byte
	if len(cfg.CookieSecret) > 0 {
		secret = sha256.Sum256(cfg.CookieSecret)
	} else {
		if _, err := io.ReadFull(rand.Reader, secret[:]); err != nil {
			return nil, err
		}
	}

	cookieSecure := parsedOrigin.Scheme == "https"
	if cfg.CookieSecure != nil {
		cookieSecure = *cfg.CookieSecure
	}
	cookieName := strings.TrimSpace(cfg.CookieName)
	if cookieName == "" {
		if cookieSecure {
			cookieName = defaultDBSCCookieName
		} else {
			cookieName = "rawgo_dbsc"
		}
	}

	regPath := strings.TrimSpace(cfg.RegistrationPath)
	if regPath == "" {
		regPath = defaultDBSCRegPath
	}
	refPath := strings.TrimSpace(cfg.RefreshPath)
	if refPath == "" {
		refPath = defaultDBSCRefreshPath
	}
	cookieTTL := cfg.CookieTTL
	if cookieTTL <= 0 {
		cookieTTL = defaultDBSCCookieTTL
	}
	sessionTTL := cfg.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = defaultDBSCSessionTTL
	}
	chalTTL := cfg.ChallengeTTL
	if chalTTL <= 0 {
		chalTTL = defaultDBSCChalTTL
	}
	skew := cfg.ClockSkew
	if skew <= 0 {
		skew = 60 * time.Second
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	return &DBSCServer{
		origin:                  origin,
		cookieSecret:            secret,
		cookieName:              cookieName,
		cookieSecure:            cookieSecure,
		includeSite:             cfg.IncludeSite,
		registrationPath:        regPath,
		refreshPath:             refPath,
		cookieTTL:               cookieTTL,
		sessionTTL:              sessionTTL,
		challengeTTL:            chalTTL,
		clockSkew:               skew,
		requireRegTicket:        cfg.RequireRegistrationTicket,
		bindDeviceContextHeader: strings.TrimSpace(cfg.BindDeviceContextHeader),
		nowFn:                   nowFn,
		pendingRegs:             make(map[string]*dbscPendingRegistration),
		sessions:                make(map[string]*DBSCSessionRegistration),
		refreshChals:            make(map[string]*DBSCRefreshChallenge),
	}, nil
}

// IssueRegistrationTrigger issues a single-use W3C DBSC registration challenge and writes the
// `Sec-Session-Registration: (ES256 EdDSA);path="...";challenge="..."` header when w != nil.
func (s *DBSCServer) IssueRegistrationTrigger(w http.ResponseWriter, subject, authorizationBind string) (string, string, error) {
	if s == nil || strings.TrimSpace(subject) == "" {
		return "", "", ErrDBSCRegistrationInvalid
	}
	chal, err := randomBase64URL(24)
	if err != nil {
		return "", "", err
	}
	now := s.nowFn()

	s.mu.Lock()
	s.pendingRegs[chal] = &dbscPendingRegistration{
		challenge:         chal,
		subject:           strings.TrimSpace(subject),
		authorizationBind: strings.TrimSpace(authorizationBind),
		expiresAt:         now.Add(s.challengeTTL),
	}
	s.mu.Unlock()

	pathQuoted, err := formatRFC8941String(s.registrationPath)
	if err != nil {
		return "", "", ErrDBSCRegistrationInvalid
	}
	chalQuoted, err := formatRFC8941String(chal)
	if err != nil {
		return "", "", ErrDBSCRegistrationInvalid
	}
	hdrVal := fmt.Sprintf("(ES256 EdDSA);path=%s;challenge=%s", pathQuoted, chalQuoted)
	if strings.TrimSpace(authorizationBind) != "" {
		authQuoted, authErr := formatRFC8941String(strings.TrimSpace(authorizationBind))
		if authErr != nil {
			return "", "", ErrDBSCRegistrationInvalid
		}
		hdrVal += ";authorization=" + authQuoted
	}
	if w != nil {
		w.Header().Set(DBSCHeaderRegistration, hdrVal)
	}
	return chal, hdrVal, nil
}

// IssueRefreshChallenge creates a single-use DBSCRefreshChallenge for sessionID and writes
// `Sec-Session-Challenge: "<challenge>";id="<sessionID>"` onto w when non-nil.
func (s *DBSCServer) IssueRefreshChallenge(w http.ResponseWriter, sessionID string) (*DBSCRefreshChallenge, error) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return nil, ErrDBSCSessionInvalid
	}
	now := s.nowFn()

	s.mu.Lock()
	reg, ok := s.sessions[sessionID]
	if !ok || reg.Revoked || !now.Before(reg.AbsoluteExpiresAt) {
		s.mu.Unlock()
		return nil, ErrDBSCSessionInvalid
	}
	chalNonce, err := randomBase64URL(24)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	chal := &DBSCRefreshChallenge{
		Challenge: chalNonce,
		SessionID: sessionID,
		IssuedAt:  now,
		ExpiresAt: now.Add(s.challengeTTL),
	}
	s.refreshChals[sessionID+":"+chalNonce] = chal
	s.mu.Unlock()

	if w != nil {
		w.Header().Set(DBSCHeaderChallenge, chal.HeaderValue())
	}
	return chal, nil
}

func (s *DBSCServer) extractDeviceBindingContext(r *http.Request) string {
	if s == nil || r == nil || s.bindDeviceContextHeader == "" {
		return ""
	}
	return strings.TrimSpace(r.Header.Get(s.bindDeviceContextHeader))
}

func (s *DBSCServer) mintBoundCookie(reg *DBSCSessionRegistration, now time.Time) *http.Cookie {
	expUnix := reg.CookieExpiresAt.Unix()
	payload := fmt.Sprintf("v1|%s|%d|%s|%d|%s",
		reg.SessionID,
		reg.RotationEpoch,
		reg.DeviceJKT,
		expUnix,
		sha256Hex(reg.DeviceBindingContext),
	)
	mac := hmac.New(sha256.New, s.cookieSecret[:])
	_, _ = mac.Write([]byte("rawgo-dbsc-cookie-v1|"))
	_, _ = mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	rawVal := base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig

	maxAge := int(reg.CookieExpiresAt.Sub(now).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	return &http.Cookie{
		Name:     reg.CookieName,
		Value:    rawVal,
		Path:     "/",
		Expires:  reg.CookieExpiresAt,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	}
}

// VerifySessionRequest validates the short-lived DBSC cookie on r, rejecting tampered MACs,
// expired short-lived cookies, superseded rotation epochs, or stolen cookies replayed from a
// different bound device context.
func (s *DBSCServer) VerifySessionRequest(r *http.Request) (*DBSCSessionRegistration, error) {
	if s == nil || r == nil {
		return nil, ErrDBSCSessionInvalid
	}
	c, err := r.Cookie(s.cookieName)
	if err != nil || c == nil || c.Value == "" {
		return nil, ErrDBSCSessionInvalid
	}
	dot := strings.IndexByte(c.Value, '.')
	if dot <= 0 || dot == len(c.Value)-1 {
		return nil, ErrDBSCSessionInvalid
	}
	payloadBytes, err := decodeStrictBase64URL(c.Value[:dot])
	if err != nil {
		return nil, ErrDBSCSessionInvalid
	}
	sigBytes, err := decodeStrictBase64URL(c.Value[dot+1:])
	if err != nil || len(sigBytes) != sha256.Size {
		return nil, ErrDBSCSessionInvalid
	}

	mac := hmac.New(sha256.New, s.cookieSecret[:])
	_, _ = mac.Write([]byte("rawgo-dbsc-cookie-v1|"))
	_, _ = mac.Write(payloadBytes)
	if !hmac.Equal(mac.Sum(nil), sigBytes) {
		return nil, ErrDBSCSessionInvalid
	}

	parts := strings.Split(string(payloadBytes), "|")
	if len(parts) != 6 || parts[0] != "v1" {
		return nil, ErrDBSCSessionInvalid
	}
	sessionID := parts[1]
	cookieEpoch, err := strconv.ParseUint(parts[2], 10, 64)
	if err != nil {
		return nil, ErrDBSCSessionInvalid
	}
	cookieJKT := parts[3]
	expUnix, err := strconv.ParseInt(parts[4], 10, 64)
	if err != nil {
		return nil, ErrDBSCSessionInvalid
	}
	cookieCtxHash := parts[5]

	now := s.nowFn()
	if !now.Before(time.Unix(expUnix, 0).UTC()) {
		return nil, ErrDBSCSessionInvalid
	}

	reqCtxHash := sha256Hex(s.extractDeviceBindingContext(r))
	if subtle.ConstantTimeCompare([]byte(cookieCtxHash), []byte(reqCtxHash)) != 1 {
		return nil, ErrDBSCSessionInvalid
	}

	s.mu.Lock()
	reg, ok := s.sessions[sessionID]
	if !ok || reg.Revoked || !now.Before(reg.AbsoluteExpiresAt) || !now.Before(reg.CookieExpiresAt) {
		s.mu.Unlock()
		return nil, ErrDBSCSessionInvalid
	}
	// Reject stale cookies from earlier epochs once the legitimate hardware device has rotated!
	if cookieEpoch != reg.RotationEpoch || subtle.ConstantTimeCompare([]byte(cookieJKT), []byte(reg.DeviceJKT)) != 1 {
		s.mu.Unlock()
		return nil, ErrDBSCSessionInvalid
	}
	cloned := reg.Clone()
	s.mu.Unlock()
	return cloned, nil
}

// RevokeSession immediately terminates a DBSC session.
func (s *DBSCServer) RevokeSession(sessionID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	reg, ok := s.sessions[sessionID]
	if !ok {
		return false
	}
	reg.Revoked = true
	return true
}

func parseDBSCJWKPublicKey(jwk map[string]any, expectedAlg string) (*ecdsa.PublicKey, ed25519.PublicKey, string, error) {
	jkt, err := ComputeJWKThumbprintSHA256(jwk)
	if err != nil {
		return nil, nil, "", ErrDBSCProofInvalid
	}
	switch expectedAlg {
	case DBSCAlgES256:
		kty, _ := jwk["kty"].(string)
		crv, _ := jwk["crv"].(string)
		xStr, _ := jwk["x"].(string)
		yStr, _ := jwk["y"].(string)
		if kty != "EC" || crv != "P-256" {
			return nil, nil, "", ErrDBSCProofInvalid
		}
		xBytes, errX := decodeStrictBase64URL(xStr)
		yBytes, errY := decodeStrictBase64URL(yStr)
		if errX != nil || errY != nil || len(xBytes) != 32 || len(yBytes) != 32 {
			return nil, nil, "", ErrDBSCProofInvalid
		}
		var uncomp [65]byte
		uncomp[0] = 0x04
		copy(uncomp[1:33], xBytes)
		copy(uncomp[33:65], yBytes)
		if _, err := ecdh.P256().NewPublicKey(uncomp[:]); err != nil {
			return nil, nil, "", ErrDBSCProofInvalid
		}
		return &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}, nil, jkt, nil

	case DBSCAlgEdDSA:
		kty, _ := jwk["kty"].(string)
		crv, _ := jwk["crv"].(string)
		xStr, _ := jwk["x"].(string)
		if kty != "OKP" || crv != "Ed25519" {
			return nil, nil, "", ErrDBSCProofInvalid
		}
		edBytes, err := decodeStrictBase64URL(xStr)
		if err != nil || len(edBytes) != ed25519.PublicKeySize {
			return nil, nil, "", ErrDBSCProofInvalid
		}
		return nil, ed25519.PublicKey(edBytes), jkt, nil

	default:
		return nil, nil, "", ErrDBSCProofInvalid
	}
}

type verifiedDBSCJWT struct {
	alg           string
	headerJWK     map[string]any
	jti           string
	aud           string
	sub           string
	authorization string
	iat           time.Time
}

func parseAndVerifyDBSCJWT(compact string, pinnedReg *DBSCSessionRegistration, expectedAud string, now time.Time, skew time.Duration) (*verifiedDBSCJWT, *ecdsa.PublicKey, ed25519.PublicKey, string, error) {
	trimmed := strings.TrimSpace(compact)
	trimmed = strings.Trim(trimmed, `"`) // tolerate RFC 8941 quoted string or raw token
	if trimmed == "" || len(trimmed) > maxDBSCJWTBytes || strings.ContainsAny(trimmed, " \t\r\n") {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}
	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}
	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}
	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}

	var hdr map[string]any
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}
	typ, _ := hdr["typ"].(string)
	alg, _ := hdr["alg"].(string)
	if !strings.EqualFold(typ, DBSCJWTTyp) || (alg != DBSCAlgES256 && alg != DBSCAlgEdDSA) {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}
	if _, hasCrit := hdr["crit"]; hasCrit {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}

	var ecPub *ecdsa.PublicKey
	var edPub ed25519.PublicKey
	var jkt string
	hdrJWK, hasHdrJWK := hdr["jwk"].(map[string]any)

	if pinnedReg != nil {
		if alg != pinnedReg.Alg {
			return nil, nil, nil, "", ErrDBSCProofInvalid
		}
		if hasHdrJWK {
			_, _, embeddedJKT, jwkErr := parseDBSCJWKPublicKey(hdrJWK, alg)
			if jwkErr != nil || subtle.ConstantTimeCompare([]byte(embeddedJKT), []byte(pinnedReg.DeviceJKT)) != 1 {
				return nil, nil, nil, "", ErrDBSCProofInvalid
			}
		}
		ecPub = pinnedReg.ecdsaPub
		edPub = pinnedReg.ed25519Pub
		jkt = pinnedReg.DeviceJKT
	} else {
		if !hasHdrJWK {
			return nil, nil, nil, "", ErrDBSCRegistrationInvalid
		}
		ecPub, edPub, jkt, err = parseDBSCJWKPublicKey(hdrJWK, alg)
		if err != nil {
			return nil, nil, nil, "", ErrDBSCRegistrationInvalid
		}
	}

	signingInput := []byte(parts[0] + "." + parts[1])
	switch alg {
	case DBSCAlgES256:
		if ecPub == nil || len(sigBytes) != 64 {
			return nil, nil, nil, "", ErrDBSCProofInvalid
		}
		rInt := new(big.Int).SetBytes(sigBytes[0:32])
		sInt := new(big.Int).SetBytes(sigBytes[32:64])
		if rInt.Sign() <= 0 || sInt.Sign() <= 0 {
			return nil, nil, nil, "", ErrDBSCProofInvalid
		}
		sum := sha256.Sum256(signingInput)
		if !ecdsa.Verify(ecPub, sum[:], rInt, sInt) {
			return nil, nil, nil, "", ErrDBSCProofInvalid
		}
	case DBSCAlgEdDSA:
		if len(edPub) != ed25519.PublicKeySize || len(sigBytes) != ed25519.SignatureSize {
			return nil, nil, nil, "", ErrDBSCProofInvalid
		}
		if !ed25519.Verify(edPub, signingInput, sigBytes) {
			return nil, nil, nil, "", ErrDBSCProofInvalid
		}
	}

	dec := json.NewDecoder(bytes.NewReader(payloadBytes))
	dec.UseNumber()
	var claims map[string]any
	if err := dec.Decode(&claims); err != nil || claims == nil {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}

	jti, _ := claims["jti"].(string)
	if jti == "" {
		jti, _ = claims["challenge"].(string)
	}
	sub, _ := claims["sub"].(string)
	authz, _ := claims["authorization"].(string)
	audList := pqCompExtractAudience(claims["aud"])
	if jti == "" || len(audList) == 0 {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}
	if expectedAud != "" && !slices.Contains(audList, expectedAud) {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}

	iatSec, okIAT := pqHybridJSONInt64(claims["iat"])
	if !okIAT {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}
	iatTime := time.Unix(iatSec, 0).UTC()
	if iatTime.After(now.Add(skew)) || now.Sub(iatTime) > 10*time.Minute+skew {
		return nil, nil, nil, "", ErrDBSCProofInvalid
	}

	return &verifiedDBSCJWT{
		alg:           alg,
		headerJWK:     hdrJWK,
		jti:           jti,
		aud:           audList[0],
		sub:           sub,
		authorization: authz,
		iat:           iatTime,
	}, ecPub, edPub, jkt, nil
}

// StartDBSCSession completes the W3C DBSC `Sec-Session-Registration` ceremony by verifying the client's
// `Sec-Session-Response` hardware key proof (`ES256` or `EdDSA`), pinning the device public key, setting
// the initial short-lived session cookie, and writing the W3C DBSC Session Configuration JSON onto w (when non-nil).
func StartDBSCSession(srv *DBSCServer, w http.ResponseWriter, r *http.Request, fallbackSubject string) (*DBSCSessionRegistration, error) {
	if srv == nil || r == nil {
		return nil, ErrDBSCRegistrationInvalid
	}
	rawProof := r.Header.Get(DBSCHeaderResponse)
	if rawProof == "" {
		return nil, ErrDBSCRegistrationInvalid
	}
	now := srv.nowFn()
	expectedAud := srv.origin + srv.registrationPath

	verified, ecPub, edPub, jkt, err := parseAndVerifyDBSCJWT(rawProof, nil, expectedAud, now, srv.clockSkew)
	if err != nil {
		return nil, err
	}

	srv.mu.Lock()
	var resolvedSubject string
	if pending, exists := srv.pendingRegs[verified.jti]; exists {
		if pending.consumed || !now.Before(pending.expiresAt) {
			srv.mu.Unlock()
			return nil, ErrDBSCChallengeInvalid
		}
		if pending.authorizationBind != "" &&
			subtle.ConstantTimeCompare([]byte(pending.authorizationBind), []byte(verified.authorization)) != 1 {
			srv.mu.Unlock()
			return nil, ErrDBSCRegistrationInvalid
		}
		pending.consumed = true
		resolvedSubject = pending.subject
	} else if srv.requireRegTicket {
		srv.mu.Unlock()
		return nil, ErrDBSCChallengeInvalid
	} else {
		resolvedSubject = strings.TrimSpace(fallbackSubject)
	}
	if resolvedSubject == "" {
		resolvedSubject = strings.TrimSpace(fallbackSubject)
	}
	if resolvedSubject == "" {
		srv.mu.Unlock()
		return nil, ErrDBSCRegistrationInvalid
	}

	sessionID, err := randomBase64URL(24)
	if err != nil {
		srv.mu.Unlock()
		return nil, err
	}
	cookieAttrs := "HttpOnly; SameSite=Lax; Path=/"
	if srv.cookieSecure {
		cookieAttrs = "Secure; " + cookieAttrs
	}

	reg := &DBSCSessionRegistration{
		SessionID:            sessionID,
		Subject:              resolvedSubject,
		Alg:                  verified.alg,
		DeviceJKT:            jkt,
		PublicJWK:            verified.headerJWK,
		ScopeOrigin:          srv.origin,
		IncludeSite:          srv.includeSite,
		RefreshURL:           srv.origin + srv.refreshPath,
		CookieName:           srv.cookieName,
		CookieAttributes:     cookieAttrs,
		DeviceBindingContext: srv.extractDeviceBindingContext(r),
		RotationEpoch:        1,
		CreatedAt:            now,
		LastRotatedAt:        now,
		CookieExpiresAt:      now.Add(srv.cookieTTL),
		AbsoluteExpiresAt:    now.Add(srv.sessionTTL),
		ecdsaPub:             ecPub,
		ed25519Pub:           edPub,
	}
	srv.sessions[sessionID] = reg
	cloned := reg.Clone()
	srv.mu.Unlock()

	cookie := srv.mintBoundCookie(cloned, now)
	if w != nil {
		http.SetCookie(w, cookie)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"session_identifier": cloned.SessionID,
			"refresh_url":        srv.refreshPath,
			"scope": map[string]any{
				"origin":       cloned.ScopeOrigin,
				"include_site": cloned.IncludeSite,
			},
			"credentials": []map[string]any{
				{
					"type":       "cookie",
					"name":       cloned.CookieName,
					"attributes": cloned.CookieAttributes,
				},
			},
		})
	}
	return cloned, nil
}

// RefreshDBSCSession implements the W3C DBSC refresh endpoint.
//   - If `Sec-Session-Response` is absent, it issues a fresh single-use `Sec-Session-Challenge` on w
//     (status 403 Forbidden per W3C DBSC §4.2) and returns `ErrDBSCChallengeInvalid`.
//   - If `Sec-Session-Response` is present, it verifies the single-use challenge and hardware-key signature
//     against the session's pinned public key, advances `RotationEpoch` (invalidating stolen earlier cookies),
//     and sets a freshly rotated short-lived cookie!
func RefreshDBSCSession(srv *DBSCServer, w http.ResponseWriter, r *http.Request) (*DBSCSessionRegistration, *http.Cookie, error) {
	if srv == nil || r == nil {
		return nil, nil, ErrDBSCSessionInvalid
	}
	sessionID := strings.Trim(strings.TrimSpace(r.Header.Get(DBSCHeaderSessionID)), `"`)
	if sessionID == "" {
		return nil, nil, ErrDBSCSessionInvalid
	}

	rawProof := strings.TrimSpace(r.Header.Get(DBSCHeaderResponse))
	if rawProof == "" {
		chal, err := srv.IssueRefreshChallenge(w, sessionID)
		if err != nil {
			if w != nil {
				writeAuthError(w, r, http.StatusUnauthorized, err)
			}
			return nil, nil, err
		}
		if w != nil {
			w.Header().Set(DBSCHeaderChallenge, chal.HeaderValue())
			w.WriteHeader(http.StatusForbidden)
		}
		return nil, nil, ErrDBSCChallengeInvalid
	}

	now := srv.nowFn()
	srv.mu.Lock()
	reg, exists := srv.sessions[sessionID]
	if !exists || reg.Revoked || !now.Before(reg.AbsoluteExpiresAt) {
		srv.mu.Unlock()
		return nil, nil, ErrDBSCSessionInvalid
	}
	pinnedSnapshot := reg.Clone()
	pinnedSnapshot.ecdsaPub = reg.ecdsaPub
	pinnedSnapshot.ed25519Pub = reg.ed25519Pub
	srv.mu.Unlock()

	expectedAud := srv.origin + srv.refreshPath
	verified, _, _, _, err := parseAndVerifyDBSCJWT(rawProof, pinnedSnapshot, expectedAud, now, srv.clockSkew)
	if err != nil {
		return nil, nil, err
	}
	if verified.sub != "" && verified.sub != sessionID {
		return nil, nil, ErrDBSCProofInvalid
	}

	srv.mu.Lock()
	chalKey := sessionID + ":" + verified.jti
	chalRec, hasChal := srv.refreshChals[chalKey]
	if !hasChal || chalRec.Consumed || !now.Before(chalRec.ExpiresAt) {
		srv.mu.Unlock()
		return nil, nil, ErrDBSCChallengeInvalid
	}
	chalRec.Consumed = true

	regCurrent, stillOK := srv.sessions[sessionID]
	if !stillOK || regCurrent.Revoked || !now.Before(regCurrent.AbsoluteExpiresAt) {
		srv.mu.Unlock()
		return nil, nil, ErrDBSCSessionInvalid
	}
	if regCurrent.DeviceBindingContext != "" {
		if reqCtx := srv.extractDeviceBindingContext(r); reqCtx != regCurrent.DeviceBindingContext {
			srv.mu.Unlock()
			return nil, nil, ErrDBSCSessionInvalid
		}
	}

	regCurrent.RotationEpoch++
	regCurrent.LastRotatedAt = now
	regCurrent.CookieExpiresAt = now.Add(srv.cookieTTL)
	if regCurrent.CookieExpiresAt.After(regCurrent.AbsoluteExpiresAt) {
		regCurrent.CookieExpiresAt = regCurrent.AbsoluteExpiresAt
	}
	rotatedClone := regCurrent.Clone()
	srv.mu.Unlock()

	cookie := srv.mintBoundCookie(rotatedClone, now)
	if w != nil {
		http.SetCookie(w, cookie)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
	}
	return rotatedClone, cookie, nil
}

type dbscSessionContextKey struct{}

// DBSCSessionFromContext retrieves a verified *DBSCSessionRegistration from ctx.
func DBSCSessionFromContext(ctx context.Context) (*DBSCSessionRegistration, bool) {
	if ctx == nil {
		return nil, false
	}
	reg, ok := ctx.Value(dbscSessionContextKey{}).(*DBSCSessionRegistration)
	return reg, ok && reg != nil
}

// Middleware protects HTTP endpoints with W3C DBSC short-lived hardware-bound cookies, emitting
// `Sec-Session-Challenge` when `Sec-Session-Id` is supplied with an expired cookie.
func (s *DBSCServer) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reg, err := s.VerifySessionRequest(r)
		if err != nil {
			if sid := strings.Trim(strings.TrimSpace(r.Header.Get(DBSCHeaderSessionID)), `"`); sid != "" {
				_, _ = s.IssueRefreshChallenge(w, sid)
			}
			writeAuthError(w, r, http.StatusUnauthorized, err)
			return
		}
		ctx := context.WithValue(r.Context(), dbscSessionContextKey{}, reg)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// CreateDBSCProofJWT constructs a client-side `typ: "dbsc+jwt"` proof signed with either `*ecdsa.PrivateKey`
// (P-256 `ES256`, 64-byte IEEE P1363) or `ed25519.PrivateKey` (`EdDSA`).
func CreateDBSCProofJWT(privateKey any, challenge, audience, sessionID, authorization string, includePublicJWK bool, now time.Time) (string, error) {
	if strings.TrimSpace(challenge) == "" || strings.TrimSpace(audience) == "" {
		return "", ErrDBSCProofInvalid
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var alg string
	var jwk map[string]any
	switch k := privateKey.(type) {
	case *ecdsa.PrivateKey:
		if k == nil || k.Curve != elliptic.P256() {
			return "", ErrDBSCProofInvalid
		}
		alg = DBSCAlgES256
		if includePublicJWK {
			var xb, yb [32]byte
			k.PublicKey.X.FillBytes(xb[:])
			k.PublicKey.Y.FillBytes(yb[:])
			jwk = map[string]any{
				"kty": "EC",
				"crv": "P-256",
				"x":   base64.RawURLEncoding.EncodeToString(xb[:]),
				"y":   base64.RawURLEncoding.EncodeToString(yb[:]),
			}
		}
	case ed25519.PrivateKey:
		if len(k) != ed25519.PrivateKeySize {
			return "", ErrDBSCProofInvalid
		}
		alg = DBSCAlgEdDSA
		if includePublicJWK {
			pub := k.Public().(ed25519.PublicKey)
			jwk = map[string]any{
				"kty": "OKP",
				"crv": "Ed25519",
				"x":   base64.RawURLEncoding.EncodeToString(pub),
			}
		}
	default:
		return "", ErrDBSCProofInvalid
	}

	hdr := map[string]any{
		"typ": DBSCJWTTyp,
		"alg": alg,
	}
	if jwk != nil {
		hdr["jwk"] = jwk
	}
	claims := map[string]any{
		"jti": challenge,
		"aud": audience,
		"iat": now.UTC().Unix(),
	}
	if strings.TrimSpace(sessionID) != "" {
		claims["sub"] = strings.TrimSpace(sessionID)
	}
	if strings.TrimSpace(authorization) != "" {
		claims["authorization"] = strings.TrimSpace(authorization)
	}

	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)

	var sig []byte
	switch k := privateKey.(type) {
	case *ecdsa.PrivateKey:
		sum := sha256.Sum256([]byte(signingInput))
		rInt, sInt, err := ecdsa.Sign(rand.Reader, k, sum[:])
		if err != nil {
			return "", err
		}
		sig = make([]byte, 64)
		rInt.FillBytes(sig[0:32])
		sInt.FillBytes(sig[32:64])
	case ed25519.PrivateKey:
		sig = ed25519.Sign(k, []byte(signingInput))
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// ============================================================================
// 3. Post-Quantum Composite RFC 9421 HTTP Message Signatures + RFC 9530 Content-Digest
//    (`alg="mldsa65-ed25519"`, FIPS 204 ML-DSA-65 + Ed25519 Dual Verification)
// ============================================================================

const (
	// HTTPSigAlgMLDSA65Ed25519 is the RFC 9421 `alg` identifier for hybrid FIPS 204 ML-DSA-65 + Ed25519.
	HTTPSigAlgMLDSA65Ed25519 = "mldsa65-ed25519"

	// CompositePQHTTPSigContext domain-separates RFC 9421 HTTP Message Signatures from JWT/DPoP composite signatures.
	CompositePQHTTPSigContext = "RFC9421-HTTP-Message-Signatures"

	defaultPQHTTPSigTTL    = 5 * time.Minute
	defaultPQHTTPSigMaxAge = 5 * time.Minute
	defaultPQHTTPSigSkew   = 60 * time.Second
)

// PQHTTPMessageSignOptions configures SignPQCompositeHTTPMessage.
type PQHTTPMessageSignOptions struct {
	Label                string
	KeyID                string
	Components           []string
	IncludeContentDigest bool
	Created              time.Time
	Expires              time.Time
	TTL                  time.Duration
	OmitExpires          bool
	Nonce                string
	DisableAutoNonce     bool
	Tag                  string
	Context              string
	Deterministic        bool
	Now                  func() time.Time
}

// PQHTTPMessageVerifyOptions configures VerifyPQCompositeHTTPMessage and RequirePQHTTPMessageSignatureMiddleware.
type PQHTTPMessageVerifyOptions struct {
	Label                   string
	TrustedKeys             map[string]CompositePQPublicKeyProvider
	TrustedJWKS             []map[string]any
	KeyResolver             func(ctx context.Context, keyID string) (CompositePQPublicKeyProvider, error)
	RequiredComponents      []string
	RequireContentDigest    bool
	RequireNonce            bool
	RequireExpires          bool
	MaxBodyBytes            int64
	MaxAge                  time.Duration
	ClockSkew               time.Duration
	Context                 string
	NonceCache              *HTTPSignatureNonceCache
	DisableNonceReplayCheck bool
	Now                     func() time.Time
}

// SignPQCompositeHTTPMessage computes RFC 9530 `Content-Digest` (`sha-256=:...:`) when a body is
// present or requested, constructs the canonical RFC 9421 signature base covering `@method`,
// `@target-uri`, `@authority`, and `content-digest`, and writes `Signature-Input` & `Signature`
// headers signed with `alg="mldsa65-ed25519"` (`ML-DSA-65` 3309B || `Ed25519` 64B = 3373B).
func SignPQCompositeHTTPMessage(r *http.Request, kp *CompositePQKeyPair, opts *PQHTTPMessageSignOptions) error {
	if r == nil {
		return ErrInvalidHTTPSignature
	}
	if kp == nil || kp.mldsaPriv == nil || len(kp.ed25519Priv) != ed25519.PrivateKeySize {
		return ErrInvalidCompositePQKey
	}
	if r.Header == nil {
		r.Header = make(http.Header)
	}

	var cfg PQHTTPMessageSignOptions
	if opts != nil {
		cfg = *opts
	}
	label := strings.TrimSpace(cfg.Label)
	if label == "" {
		label = defaultHTTPSigLabel
	}
	if !isValidRFC8941Key(label) {
		return fmt.Errorf("%w: invalid signature label %q", ErrInvalidHTTPSignature, label)
	}

	components := make([]string, 0, len(cfg.Components)+4)
	for _, c := range cfg.Components {
		components = append(components, strings.ToLower(strings.TrimSpace(c)))
	}

	hasBody := r.Body != nil && r.Body != http.NoBody
	coversDigest := slices.Contains(components, "content-digest")
	hasExistingDigest := r.Header.Get("Content-Digest") != ""
	needDigest := cfg.IncludeContentDigest || coversDigest || hasBody || hasExistingDigest

	if needDigest && !hasExistingDigest {
		var bodyBytes []byte
		if hasBody {
			orig := r.Body
			readBytes, err := io.ReadAll(orig)
			_ = orig.Close()
			if err != nil {
				return fmt.Errorf("%w: reading request body: %v", ErrInvalidContentDigest, err)
			}
			bodyBytes = readBytes
			r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			r.ContentLength = int64(len(bodyBytes))
			r.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(bodyBytes)), nil
			}
		}
		r.Header.Set("Content-Digest", ComputeContentDigestSHA256(bodyBytes))
	}

	if len(components) == 0 {
		components = []string{"@method", "@target-uri", "@authority"}
		if needDigest {
			components = append(components, "content-digest")
		}
	} else if cfg.IncludeContentDigest && !coversDigest {
		components = append(components, "content-digest")
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	createdTime := cfg.Created
	if createdTime.IsZero() {
		createdTime = nowFn().UTC()
	} else {
		createdTime = createdTime.UTC()
	}

	expiresTime := cfg.Expires
	if expiresTime.IsZero() && !cfg.OmitExpires {
		ttl := cfg.TTL
		if ttl <= 0 {
			ttl = defaultPQHTTPSigTTL
		}
		expiresTime = createdTime.Add(ttl)
	}

	nonce := strings.TrimSpace(cfg.Nonce)
	if nonce == "" && !cfg.DisableAutoNonce {
		gen, err := randomBase64URL(16)
		if err != nil {
			return err
		}
		nonce = gen
	}

	keyID := strings.TrimSpace(cfg.KeyID)
	if keyID == "" {
		keyID = strings.TrimSpace(kp.KID)
	}

	params := RFC9421SignatureParams{
		Label:      label,
		Components: components,
		Created:    createdTime.Unix(),
		KeyID:      keyID,
		Alg:        HTTPSigAlgMLDSA65Ed25519,
		Nonce:      nonce,
		Tag:        cfg.Tag,
		hasCreated: true,
	}
	if !expiresTime.IsZero() {
		params.Expires = expiresTime.UTC().Unix()
		params.hasExpires = true
	}

	sigInputVal, err := params.SerializeSignatureParams()
	if err != nil {
		return err
	}
	sigBase, err := BuildRFC9421SignatureBase(r, params)
	if err != nil {
		return err
	}

	sigCtx := cfg.Context
	if sigCtx == "" {
		sigCtx = CompositePQHTTPSigContext
	}
	sigBytes, err := pqCompSignInput(kp, []byte(sigBase), sigCtx, cfg.Deterministic)
	if err != nil {
		return err
	}

	setOrReplaceDictionaryHeader(r.Header, "Signature-Input", label, label+"="+sigInputVal)
	setOrReplaceDictionaryHeader(r.Header, "Signature", label, label+"=:"+base64.StdEncoding.EncodeToString(sigBytes)+":")
	return nil
}

func resolvePQHTTPSigPublicKey(ctx context.Context, keyID string, primary CompositePQPublicKeyProvider, cfg PQHTTPMessageVerifyOptions) (*CompositePQPublicKey, error) {
	if cfg.KeyResolver != nil {
		resolved, err := cfg.KeyResolver(ctx, keyID)
		if err != nil || resolved == nil || resolved.CompositePublicKey() == nil {
			return nil, ErrInvalidCompositePQKey
		}
		return resolved.CompositePublicKey(), nil
	}
	if len(cfg.TrustedKeys) > 0 {
		if keyID == "" {
			return nil, ErrInvalidHTTPSignature
		}
		k, ok := cfg.TrustedKeys[keyID]
		if !ok || k == nil || k.CompositePublicKey() == nil {
			return nil, ErrInvalidCompositePQKey
		}
		return k.CompositePublicKey(), nil
	}
	return pqCompResolvePublicKey(primary, keyID, cfg.TrustedJWKS)
}

// VerifyPQCompositeHTTPMessage verifies an incoming HTTP request carrying an `alg="mldsa65-ed25519"`
// RFC 9421 HTTP Message Signature and RFC 9530 `Content-Digest`, failing closed if EITHER the post-quantum
// FIPS 204 ML-DSA-65 signature OR the classical Ed25519 signature is invalid, if covered components or
// Content-Digest fail validation, or if the signature nonce is replayed within the replay window!
func VerifyPQCompositeHTTPMessage(r *http.Request, pub CompositePQPublicKeyProvider, opts *PQHTTPMessageVerifyOptions) (*VerifiedHTTPSignature, error) {
	if r == nil {
		return nil, ErrInvalidHTTPSignature
	}
	var cfg PQHTTPMessageVerifyOptions
	if opts != nil {
		cfg = *opts
	}

	sigInputVals := r.Header.Values("Signature-Input")
	sigVals := r.Header.Values("Signature")
	if len(sigInputVals) == 0 || len(sigVals) == 0 {
		return nil, ErrInvalidHTTPSignature
	}
	for _, v := range sigInputVals {
		if containsForbiddenFieldChars(v) || len(v) > maxHTTPSignatureHeaderSize {
			return nil, ErrInvalidHTTPSignature
		}
	}
	for _, v := range sigVals {
		if containsForbiddenFieldChars(v) || len(v) > maxHTTPSignatureHeaderSize {
			return nil, ErrInvalidHTTPSignature
		}
	}

	parsedInputs, inputOrder, err := parseSignatureInputDictionary(strings.Join(sigInputVals, ", "))
	if err != nil {
		return nil, err
	}
	parsedSigs, err := parseSignatureByteSequenceDictionary(strings.Join(sigVals, ", "))
	if err != nil {
		return nil, err
	}

	var targetLabel string
	if strings.TrimSpace(cfg.Label) != "" {
		targetLabel = strings.TrimSpace(cfg.Label)
	} else {
		for _, lbl := range inputOrder {
			if _, ok := parsedSigs[lbl]; ok {
				targetLabel = lbl
				break
			}
		}
	}
	if targetLabel == "" {
		return nil, ErrInvalidHTTPSignature
	}

	params, hasInput := parsedInputs[targetLabel]
	sigBytes, hasSig := parsedSigs[targetLabel]
	if !hasInput || !hasSig {
		return nil, ErrInvalidHTTPSignature
	}
	if params.Alg != HTTPSigAlgMLDSA65Ed25519 {
		return nil, fmt.Errorf("%w: expected alg=%q, got %q", ErrInvalidHTTPSignature, HTTPSigAlgMLDSA65Ed25519, params.Alg)
	}
	if len(sigBytes) != CompositePQSignatureSize {
		return nil, fmt.Errorf("%w: expected %dB composite PQ signature, got %dB", ErrInvalidHTTPSignature, CompositePQSignatureSize, len(sigBytes))
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()
	skew := cfg.ClockSkew
	if skew <= 0 {
		skew = defaultPQHTTPSigSkew
	}
	maxAge := cfg.MaxAge
	if maxAge <= 0 {
		maxAge = defaultPQHTTPSigMaxAge
	}

	if !params.hasCreated {
		return nil, ErrHTTPSignatureExpired
	}
	createdTime := time.Unix(params.Created, 0).UTC()
	if createdTime.After(now.Add(skew)) || now.Sub(createdTime) > maxAge+skew {
		return nil, ErrHTTPSignatureExpired
	}
	if params.hasExpires {
		if params.Expires < params.Created {
			return nil, ErrHTTPSignatureExpired
		}
		expiresTime := time.Unix(params.Expires, 0).UTC()
		if now.After(expiresTime.Add(skew)) {
			return nil, ErrHTTPSignatureExpired
		}
	} else if cfg.RequireExpires {
		return nil, ErrHTTPSignatureExpired
	}

	requireNonce := cfg.RequireNonce || (cfg.NonceCache != nil && !cfg.DisableNonceReplayCheck)
	if requireNonce && params.Nonce == "" {
		return nil, ErrHTTPSignatureMissingComponent
	}

	reqComps := cfg.RequiredComponents
	if len(reqComps) == 0 {
		reqComps = []string{"@method", "@target-uri", "@authority"}
	}
	for _, rc := range reqComps {
		norm := strings.ToLower(strings.TrimSpace(rc))
		if norm != "" && !slices.Contains(params.Components, norm) {
			return nil, fmt.Errorf("%w: missing required component %q", ErrHTTPSignatureMissingComponent, norm)
		}
	}

	// Detect whether request carries a body or Content-Digest header; prevent unsigned body smuggling!
	bodyPresent := false
	if r.Body != nil && r.Body != http.NoBody {
		maxBytes := cfg.MaxBodyBytes
		if maxBytes <= 0 {
			maxBytes = defaultMaxDigestBodyBytes
		}
		origBody := r.Body
		peeked, readErr := io.ReadAll(io.LimitReader(origBody, maxBytes+1))
		_ = origBody.Close()
		r.Body = io.NopCloser(bytes.NewReader(peeked))
		r.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(peeked)), nil
		}
		if readErr != nil || int64(len(peeked)) > maxBytes {
			return nil, ErrInvalidContentDigest
		}
		bodyPresent = len(peeked) > 0
	}

	coversDigest := slices.Contains(params.Components, "content-digest")
	hasDigestHeader := len(r.Header.Values("Content-Digest")) > 0
	if (cfg.RequireContentDigest || bodyPresent || hasDigestHeader) && !coversDigest {
		return nil, fmt.Errorf("%w: missing required component \"content-digest\"", ErrHTTPSignatureMissingComponent)
	}

	contentDigestVerified := false
	if coversDigest || cfg.RequireContentDigest || bodyPresent {
		if _, err := VerifyContentDigestSHA256(r, cfg.MaxBodyBytes); err != nil {
			return nil, err
		}
		contentDigestVerified = true
	}

	resolvedPub, err := resolvePQHTTPSigPublicKey(r.Context(), params.KeyID, pub, cfg)
	if err != nil {
		return nil, err
	}

	sigBase, err := BuildRFC9421SignatureBase(r, params)
	if err != nil {
		return nil, err
	}
	sigCtx := cfg.Context
	if sigCtx == "" {
		sigCtx = CompositePQHTTPSigContext
	}
	if err := pqCompVerifyInput(resolvedPub, []byte(sigBase), sigBytes, sigCtx); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidHTTPSignature, err)
	}

	if cfg.NonceCache != nil && !cfg.DisableNonceReplayCheck && params.Nonce != "" {
		var replayExp time.Time
		if params.hasExpires {
			replayExp = time.Unix(params.Expires, 0).UTC().Add(skew)
		} else {
			replayExp = now.Add(maxAge + skew)
		}
		scope := params.KeyID
		if scope == "" {
			scope = resolvedPub.KID
		}
		if err := cfg.NonceCache.CheckAndRecord(scope, params.Nonce, replayExp, now); err != nil {
			return nil, err
		}
	}

	out := &VerifiedHTTPSignature{
		Label:                 targetLabel,
		KeyID:                 params.KeyID,
		Alg:                   HTTPSigAlgMLDSA65Ed25519,
		Components:            slices.Clone(params.Components),
		Created:               createdTime,
		Nonce:                 params.Nonce,
		Tag:                   params.Tag,
		ContentDigestVerified: contentDigestVerified,
		SignatureBase:         sigBase,
	}
	if params.hasExpires {
		out.Expires = time.Unix(params.Expires, 0).UTC()
	}
	return out, nil
}

// RequirePQHTTPMessageSignatureMiddleware enforces post-quantum composite `alg="mldsa65-ed25519"`
// RFC 9421 HTTP Message Signatures + RFC 9530 `Content-Digest` + bounded nonce replay protection,
// attaching `*VerifiedHTTPSignature` to `r.Context()` (`HTTPSignatureFromContext`).
func RequirePQHTTPMessageSignatureMiddleware(pub CompositePQPublicKeyProvider, opts *PQHTTPMessageVerifyOptions) func(http.Handler) http.Handler {
	var baseCfg PQHTTPMessageVerifyOptions
	if opts != nil {
		baseCfg = *opts
	}
	if baseCfg.NonceCache == nil && !baseCfg.DisableNonceReplayCheck {
		baseCfg.NonceCache = NewHTTPSignatureNonceCache(defaultNonceCacheMax, defaultNonceCacheTTL)
	}
	if !baseCfg.DisableNonceReplayCheck {
		baseCfg.RequireNonce = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			verified, err := VerifyPQCompositeHTTPMessage(r, pub, &baseCfg)
			if err != nil {
				writeAuthError(w, r, http.StatusUnauthorized, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithHTTPSignature(r.Context(), verified)))
		})
	}
}
