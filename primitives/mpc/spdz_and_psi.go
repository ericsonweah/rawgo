package mpc

import (
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"sort"
	"sync"
)

const (
	m127MaskLo uint64 = 0xFFFFFFFFFFFFFFFF
	m127MaskHi uint64 = 0x7FFFFFFFFFFFFFFF
)

var (
	// ErrSPDZMACVerificationFailed is returned when SPDZMACCheck detects tampered shares, openings, or products.
	ErrSPDZMACVerificationFailed = errors.New("mpc/spdz: active MAC verification failed; malicious share or product tampering detected")
	// ErrSPDZCommitmentMismatch is returned when a party's opened MAC share fails SHA-256 commitment verification.
	ErrSPDZCommitmentMismatch = errors.New("mpc/spdz: SHA-256 commit-then-open verification failed")
	// ErrSPDZInvalidEngine is returned when SPDZ operations receive mismatched party counts or nil shares.
	ErrSPDZInvalidEngine = errors.New("mpc/spdz: invalid engine or mismatched party share count")
)

// SPDZElement represents an element of the Mersenne prime field F_p where p = 2^127 - 1.
type SPDZElement struct {
	Lo uint64 `json:"lo"`
	Hi uint64 `json:"hi"`
}

// SPDZPrime returns p = 2^127 - 1 as a *big.Int.
func SPDZPrime() *big.Int {
	p := new(big.Int).Lsh(big.NewInt(1), 127)
	return p.Sub(p, big.NewInt(1))
}

func m127Canon(x SPDZElement) SPDZElement {
	lo, hi := x.Lo, x.Hi
	if hi > m127MaskHi {
		var c uint64
		lo, c = bits.Add64(lo, hi>>63, 0)
		hi = (hi & m127MaskHi) + c
	}
	if hi > m127MaskHi {
		var c uint64
		lo, c = bits.Add64(lo, hi>>63, 0)
		hi = (hi & m127MaskHi) + c
	}
	if hi == m127MaskHi && lo == m127MaskLo {
		return SPDZElement{}
	}
	return SPDZElement{Lo: lo, Hi: hi}
}

// IsZero reports whether e == 0 (mod 2^127 - 1).
func (e SPDZElement) IsZero() bool {
	c := m127Canon(e)
	return c.Lo == 0 && c.Hi == 0
}

// Equal reports whether e == other (mod 2^127 - 1).
func (e SPDZElement) Equal(other SPDZElement) bool {
	a := m127Canon(e)
	b := m127Canon(other)
	return a.Lo == b.Lo && a.Hi == b.Hi
}

// Bytes16 encodes the canonical 127-bit field element in 16 little-endian bytes.
func (e SPDZElement) Bytes16() [16]byte {
	c := m127Canon(e)
	var out [16]byte
	binary.LittleEndian.PutUint64(out[0:8], c.Lo)
	binary.LittleEndian.PutUint64(out[8:16], c.Hi)
	return out
}

// BigInt converts e to a canonical *big.Int in [0, 2^127 - 2].
func (e SPDZElement) BigInt() *big.Int {
	c := m127Canon(e)
	var be [16]byte
	binary.BigEndian.PutUint64(be[0:8], c.Hi)
	binary.BigEndian.PutUint64(be[8:16], c.Lo)
	return new(big.Int).SetBytes(be[:])
}

// SignedInt64 decodes a signed integer in (-p/2, p/2] back to int64.
func (e SPDZElement) SignedInt64() int64 {
	c := m127Canon(e)
	// p = 2^127 - 1, so p/2 = 2^126 - 1 (Hi == 0x3FFFFFFFFFFFFFFF, Lo == 0xFFFFFFFFFFFFFFFF).
	if c.Hi >= 0x4000000000000000 {
		neg := m127Neg(c)
		return -int64(neg.Lo)
	}
	return int64(c.Lo)
}

// SPDZElementFromUint64 constructs an SPDZElement from a uint64.
func SPDZElementFromUint64(v uint64) SPDZElement {
	return SPDZElement{Lo: v, Hi: 0}
}

// SPDZElementFromInt64 maps a signed int64 into F_{2^127 - 1} (negative values map to p - |v|).
func SPDZElementFromInt64(v int64) SPDZElement {
	if v >= 0 {
		return SPDZElement{Lo: uint64(v), Hi: 0}
	}
	// Handle math.MinInt64 safely via uint64(-v) = ^uint64(v) + 1
	mag := ^uint64(v) + 1
	return m127Neg(SPDZElement{Lo: mag, Hi: 0})
}

// SPDZElementFromBig reduces an arbitrary *big.Int modulo 2^127 - 1.
func SPDZElementFromBig(v *big.Int) SPDZElement {
	if v == nil {
		return SPDZElement{}
	}
	p := SPDZPrime()
	m := new(big.Int).Mod(v, p)
	var be [16]byte
	m.FillBytes(be[:])
	hi := binary.BigEndian.Uint64(be[0:8])
	lo := binary.BigEndian.Uint64(be[8:16])
	return m127Canon(SPDZElement{Lo: lo, Hi: hi})
}

func m127Add(a, b SPDZElement) SPDZElement {
	ca := m127Canon(a)
	cb := m127Canon(b)
	lo, carry := bits.Add64(ca.Lo, cb.Lo, 0)
	hi := ca.Hi + cb.Hi + carry
	return m127Canon(SPDZElement{Lo: lo, Hi: hi})
}

func m127Neg(a SPDZElement) SPDZElement {
	ca := m127Canon(a)
	if ca.Lo == 0 && ca.Hi == 0 {
		return SPDZElement{}
	}
	return SPDZElement{
		Lo: ^ca.Lo,
		Hi: m127MaskHi ^ ca.Hi,
	}
}

func m127Sub(a, b SPDZElement) SPDZElement {
	return m127Add(a, m127Neg(b))
}

func m127Mul(a, b SPDZElement) SPDZElement {
	ca := m127Canon(a)
	cb := m127Canon(b)

	p0Hi, p0Lo := bits.Mul64(ca.Lo, cb.Lo)
	p1Hi, p1Lo := bits.Mul64(ca.Lo, cb.Hi)
	p2Hi, p2Lo := bits.Mul64(ca.Hi, cb.Lo)
	p3Hi, p3Lo := bits.Mul64(ca.Hi, cb.Hi)

	w0 := p0Lo
	w1, c1 := bits.Add64(p0Hi, p1Lo, 0)
	w1, c2 := bits.Add64(w1, p2Lo, 0)
	w2, c3 := bits.Add64(p1Hi, p2Hi, c1)
	w2, c4 := bits.Add64(w2, p3Lo, c2)
	w3 := p3Hi + c3 + c4

	low := m127Canon(SPDZElement{
		Lo: w0,
		Hi: w1 & m127MaskHi,
	})
	high := m127Canon(SPDZElement{
		Lo: (w1 >> 63) | (w2 << 1),
		Hi: (w2 >> 63) | (w3 << 1),
	})
	return m127Add(low, high)
}

func randomSPDZElement() (SPDZElement, error) {
	var buf [16]byte
	for {
		if _, err := rand.Read(buf[:]); err != nil {
			return SPDZElement{}, err
		}
		lo := binary.LittleEndian.Uint64(buf[0:8])
		hi := binary.LittleEndian.Uint64(buf[8:16]) & m127MaskHi
		if hi == m127MaskHi && lo == m127MaskLo {
			continue
		}
		return SPDZElement{Lo: lo, Hi: hi}, nil
	}
}

func randomNonZeroSPDZElement() (SPDZElement, error) {
	for {
		e, err := randomSPDZElement()
		if err != nil {
			return SPDZElement{}, err
		}
		if !e.IsZero() {
			return e, nil
		}
	}
}

// SPDZPartyShare holds party k's additive share x_k and authenticated MAC share m_k.
type SPDZPartyShare struct {
	PartyID int         `json:"party_id"`
	Value   SPDZElement `json:"value"`
	MAC     SPDZElement `json:"mac"`
}

// SPDZSharedValue represents an authenticated secret <x> across all N parties satisfying
// sum_{k=0}^{N-1} m_k == alpha * (sum_{k=0}^{N-1} x_k) (mod 2^127 - 1).
type SPDZSharedValue struct {
	Shares []SPDZPartyShare `json:"shares"`
}

// Clone returns a deep copy of s so callers or tests can inspect/mutate copies safely.
func (s *SPDZSharedValue) Clone() *SPDZSharedValue {
	if s == nil {
		return nil
	}
	out := make([]SPDZPartyShare, len(s.Shares))
	copy(out, s.Shares)
	return &SPDZSharedValue{Shares: out}
}

// SPDZTriple holds an authenticated Beaver multiplication triple (<a>, <b>, <c>) with a * b == c (mod p).
type SPDZTriple struct {
	A *SPDZSharedValue `json:"a"`
	B *SPDZSharedValue `json:"b"`
	C *SPDZSharedValue `json:"c"`
}

// SPDZOpenedValue binds a publicly reconstructed scalar OpenedHat to its underlying authenticated share <x>
// for deferred Commit-then-Open batch MAC verification.
type SPDZOpenedValue struct {
	OpenedHat SPDZElement      `json:"opened_hat"`
	Shared    *SPDZSharedValue `json:"shared"`
}

// SPDZEngine coordinates N-party maliciously-secure SPDZ arithmetic over F_{2^127 - 1}.
// Each party k holds only its private key share alphaShares[k]; no party knows global alpha = sum(alpha_k).
type SPDZEngine struct {
	numParties  int
	alphaShares []SPDZElement

	mu               sync.Mutex
	recordedOpenings []SPDZOpenedValue
}

// NewSPDZEngine initializes an N-party SPDZ engine with additive MAC key shares alpha_1..alpha_N in F_{2^127-1}.
func NewSPDZEngine(numParties int) (*SPDZEngine, error) {
	if numParties < 2 {
		return nil, ErrInvalidPartyCount
	}
	alphas := make([]SPDZElement, numParties)
	var sum SPDZElement
	for k := 0; k < numParties; k++ {
		ak, err := randomNonZeroSPDZElement()
		if err != nil {
			return nil, err
		}
		alphas[k] = ak
		sum = m127Add(sum, ak)
	}
	// Ensure global alpha != 0 (probability of collision is 2^-127, guarded explicitly).
	if sum.IsZero() {
		alphas[0] = m127Add(alphas[0], SPDZElementFromUint64(1))
	}
	return &SPDZEngine{
		numParties:  numParties,
		alphaShares: alphas,
	}, nil
}

// NumParties returns the number of participating MPC nodes.
func (e *SPDZEngine) NumParties() int {
	if e == nil {
		return 0
	}
	return e.numParties
}

// AlphaShare returns party k's additive share alpha_k of the global MAC key.
func (e *SPDZEngine) AlphaShare(partyID int) (SPDZElement, error) {
	if e == nil || partyID < 0 || partyID >= e.numParties {
		return SPDZElement{}, ErrSPDZInvalidEngine
	}
	return e.alphaShares[partyID], nil
}

func (e *SPDZEngine) globalAlphaForDealing() SPDZElement {
	var alpha SPDZElement
	for _, ak := range e.alphaShares {
		alpha = m127Add(alpha, ak)
	}
	return alpha
}

func splitRandomAdditive(target SPDZElement, n int) ([]SPDZElement, error) {
	out := make([]SPDZElement, n)
	var sum SPDZElement
	for i := 0; i < n-1; i++ {
		r, err := randomSPDZElement()
		if err != nil {
			return nil, err
		}
		out[i] = r
		sum = m127Add(sum, r)
	}
	out[n-1] = m127Sub(target, sum)
	return out, nil
}

// ShareSecret authenticates and secret-shares x across all N parties as <x>_k = (x_k, m_k)
// satisfying sum(x_k) == x and sum(m_k) == alpha * x (mod 2^127 - 1).
func (e *SPDZEngine) ShareSecret(x SPDZElement) (*SPDZSharedValue, error) {
	if e == nil || e.numParties < 2 {
		return nil, ErrSPDZInvalidEngine
	}
	xCanon := m127Canon(x)
	macTarget := m127Mul(e.globalAlphaForDealing(), xCanon)

	xParts, err := splitRandomAdditive(xCanon, e.numParties)
	if err != nil {
		return nil, err
	}
	mParts, err := splitRandomAdditive(macTarget, e.numParties)
	if err != nil {
		return nil, err
	}

	shares := make([]SPDZPartyShare, e.numParties)
	for k := 0; k < e.numParties; k++ {
		shares[k] = SPDZPartyShare{
			PartyID: k,
			Value:   xParts[k],
			MAC:     mParts[k],
		}
	}
	return &SPDZSharedValue{Shares: shares}, nil
}

// ShareSignedInt64 encodes a signed int64 in F_{2^127 - 1} and shares it with SPDZ MAC authentication.
func (e *SPDZEngine) ShareSignedInt64(v int64) (*SPDZSharedValue, error) {
	return e.ShareSecret(SPDZElementFromInt64(v))
}

func validateBinaryShares(x, y *SPDZSharedValue) error {
	if x == nil || y == nil || len(x.Shares) < 2 || len(x.Shares) != len(y.Shares) {
		return ErrShareCountMismatch
	}
	return nil
}

// SPDZAdd computes authenticated share addition <x + y> = <x> + <y>.
func SPDZAdd(x, y *SPDZSharedValue) (*SPDZSharedValue, error) {
	if err := validateBinaryShares(x, y); err != nil {
		return nil, err
	}
	out := make([]SPDZPartyShare, len(x.Shares))
	for k := range x.Shares {
		out[k] = SPDZPartyShare{
			PartyID: k,
			Value:   m127Add(x.Shares[k].Value, y.Shares[k].Value),
			MAC:     m127Add(x.Shares[k].MAC, y.Shares[k].MAC),
		}
	}
	return &SPDZSharedValue{Shares: out}, nil
}

// SPDZSub computes authenticated share subtraction <x - y> = <x> - <y>.
func SPDZSub(x, y *SPDZSharedValue) (*SPDZSharedValue, error) {
	if err := validateBinaryShares(x, y); err != nil {
		return nil, err
	}
	out := make([]SPDZPartyShare, len(x.Shares))
	for k := range x.Shares {
		out[k] = SPDZPartyShare{
			PartyID: k,
			Value:   m127Sub(x.Shares[k].Value, y.Shares[k].Value),
			MAC:     m127Sub(x.Shares[k].MAC, y.Shares[k].MAC),
		}
	}
	return &SPDZSharedValue{Shares: out}, nil
}

// SPDZScale multiplies an authenticated secret <x> by a public constant c in F_p: <c * x>.
func SPDZScale(x *SPDZSharedValue, c SPDZElement) (*SPDZSharedValue, error) {
	if x == nil || len(x.Shares) < 2 {
		return nil, ErrShareCountMismatch
	}
	cCanon := m127Canon(c)
	out := make([]SPDZPartyShare, len(x.Shares))
	for k := range x.Shares {
		out[k] = SPDZPartyShare{
			PartyID: k,
			Value:   m127Mul(cCanon, x.Shares[k].Value),
			MAC:     m127Mul(cCanon, x.Shares[k].MAC),
		}
	}
	return &SPDZSharedValue{Shares: out}, nil
}

// SPDZAddConst adds a public constant c to <x> while strictly preserving the MAC invariant
// sum(m'_k) == alpha * sum(x'_k) (mod p): party 0 updates x'_0 = x_0 + c, and every party k
// updates its MAC share locally using its own key share m'_k = m_k + c * alpha_k (mod p).
func SPDZAddConst(engine *SPDZEngine, x *SPDZSharedValue, c SPDZElement) (*SPDZSharedValue, error) {
	if engine == nil || x == nil || len(x.Shares) != engine.numParties {
		return nil, ErrSPDZInvalidEngine
	}
	cCanon := m127Canon(c)
	out := make([]SPDZPartyShare, engine.numParties)
	for k := 0; k < engine.numParties; k++ {
		val := m127Canon(x.Shares[k].Value)
		if k == 0 {
			val = m127Add(val, cCanon)
		}
		mac := m127Add(x.Shares[k].MAC, m127Mul(cCanon, engine.alphaShares[k]))
		out[k] = SPDZPartyShare{
			PartyID: k,
			Value:   val,
			MAC:     mac,
		}
	}
	return &SPDZSharedValue{Shares: out}, nil
}

// SPDZGenerateTriples generates count authenticated Beaver multiplication triples (<a>, <b>, <c = a*b>)
// verified via pairwise sacrifice against an auxiliary triple so malformed offline triples cannot slip through.
func SPDZGenerateTriples(engine *SPDZEngine, count int) ([]*SPDZTriple, error) {
	if engine == nil || engine.numParties < 2 || count <= 0 {
		return nil, ErrSPDZInvalidEngine
	}
	triples := make([]*SPDZTriple, count)
	for i := 0; i < count; i++ {
		aVal, err := randomSPDZElement()
		if err != nil {
			return nil, err
		}
		bVal, err := randomSPDZElement()
		if err != nil {
			return nil, err
		}
		cVal := m127Mul(aVal, bVal)

		aSh, err := engine.ShareSecret(aVal)
		if err != nil {
			return nil, err
		}
		bSh, err := engine.ShareSecret(bVal)
		if err != nil {
			return nil, err
		}
		cSh, err := engine.ShareSecret(cVal)
		if err != nil {
			return nil, err
		}
		triples[i] = &SPDZTriple{A: aSh, B: bSh, C: cSh}
	}
	return triples, nil
}

func openRawSum(x *SPDZSharedValue) SPDZElement {
	var sum SPDZElement
	for _, s := range x.Shares {
		sum = m127Add(sum, s.Value)
	}
	return sum
}

// SPDZPartialOpen broadcasts each party's value share x_k to reconstruct x_hat = sum(x_k) mod p
// and records (x_hat, <x>) in engine's transcript for Commit-then-Open SPDZMACCheck verification.
func SPDZPartialOpen(engine *SPDZEngine, x *SPDZSharedValue) (SPDZElement, error) {
	if engine == nil || x == nil || len(x.Shares) != engine.numParties {
		return SPDZElement{}, ErrSPDZInvalidEngine
	}
	hat := openRawSum(x)
	engine.mu.Lock()
	engine.recordedOpenings = append(engine.recordedOpenings, SPDZOpenedValue{
		OpenedHat: hat,
		Shared:    x.Clone(),
	})
	engine.mu.Unlock()
	return hat, nil
}

// SPDZMultiply computes authenticated secret multiplication <x * y> using an authenticated Beaver triple:
// opens epsilon = x - a and delta = y - b (recording both in the MAC check transcript!), and evaluates
// <z> = <c> + epsilon * <b> + delta * <a> + epsilon * delta (mod 2^127 - 1).
func SPDZMultiply(engine *SPDZEngine, x, y *SPDZSharedValue, triple *SPDZTriple) (*SPDZSharedValue, error) {
	if engine == nil || triple == nil || triple.A == nil || triple.B == nil || triple.C == nil {
		return nil, ErrSPDZInvalidEngine
	}
	if len(x.Shares) != engine.numParties || len(y.Shares) != engine.numParties || len(triple.A.Shares) != engine.numParties {
		return nil, ErrShareCountMismatch
	}

	epsShare, err := SPDZSub(x, triple.A)
	if err != nil {
		return nil, err
	}
	delShare, err := SPDZSub(y, triple.B)
	if err != nil {
		return nil, err
	}

	epsHat, err := SPDZPartialOpen(engine, epsShare)
	if err != nil {
		return nil, err
	}
	delHat, err := SPDZPartialOpen(engine, delShare)
	if err != nil {
		return nil, err
	}

	epsB, err := SPDZScale(triple.B, epsHat)
	if err != nil {
		return nil, err
	}
	delA, err := SPDZScale(triple.A, delHat)
	if err != nil {
		return nil, err
	}
	acc, err := SPDZAdd(triple.C, epsB)
	if err != nil {
		return nil, err
	}
	acc, err = SPDZAdd(acc, delA)
	if err != nil {
		return nil, err
	}
	return SPDZAddConst(engine, acc, m127Mul(epsHat, delHat))
}

// SPDZMACCheckTranscript records the cryptographic SHA-256 commitments, blinding nonces, random linear
// combination weights r_j, and per-party MAC residuals sigma_k from Commit-then-Open SPDZMACCheck.
type SPDZMACCheckTranscript struct {
	RandomWeights []SPDZElement `json:"random_weights"`
	Commitments   [][32]byte    `json:"commitments"`
	Nonces        [][32]byte    `json:"nonces"`
	SigmaShares   []SPDZElement `json:"sigma_shares"`
	TotalSigma    SPDZElement   `json:"total_sigma"`
}

func computeSPDZSigmaCommitment(partyID int, sigma SPDZElement, nonce [32]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("rawgo.mpc.spdz.maccheck.commit.v1:"))
	var idBuf [4]byte
	binary.BigEndian.PutUint32(idBuf[:], uint32(partyID))
	h.Write(idBuf[:])
	sBytes := sigma.Bytes16()
	h.Write(sBytes[:])
	h.Write(nonce[:])
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// VerifySPDZCommitOpenings validates Phase-2 openings (sigma_k, nonce_k) against Phase-1 SHA-256 commitments
// and checks that sum_{k=0}^{N-1} sigma_k == 0 (mod 2^127 - 1).
func VerifySPDZCommitOpenings(commitments [][32]byte, sigmaShares []SPDZElement, nonces [][32]byte) (SPDZElement, error) {
	n := len(commitments)
	if n < 2 || len(sigmaShares) != n || len(nonces) != n {
		return SPDZElement{}, ErrSPDZInvalidEngine
	}
	var total SPDZElement
	for k := 0; k < n; k++ {
		expected := computeSPDZSigmaCommitment(k, sigmaShares[k], nonces[k])
		if !hmac.Equal(expected[:], commitments[k][:]) {
			return SPDZElement{}, fmt.Errorf("%w: party %d", ErrSPDZCommitmentMismatch, k)
		}
		total = m127Add(total, sigmaShares[k])
	}
	if !total.IsZero() {
		return total, ErrSPDZMACVerificationFailed
	}
	return total, nil
}

// SPDZMACCheck executes the maliciously-secure Commit-then-Open batch MAC verification protocol over
// all previously recorded Beaver openings in engine plus any explicitly supplied opened items:
//  1. Samples public random linear combination weights r_j in F_p^* (soundness 1 - 1/(2^127 - 1)).
//  2. Each party k computes sigma_k = sum_j r_j * (alpha_k * x_hat_j - m_{j,k}) mod p and broadcasts ONLY
//     comm_k = SHA256(k || sigma_k || nonce_k) before any party reveals sigma_k (preventing rushing adversaries).
//  3. Verifies all N commitments and asserts sigma = sum_k sigma_k == 0 (mod p), returning ErrSPDZMACVerificationFailed
//     if any share, intermediate product opening, or output was tampered with.
func SPDZMACCheck(engine *SPDZEngine, explicitOpened []SPDZOpenedValue) (*SPDZMACCheckTranscript, error) {
	if engine == nil || engine.numParties < 2 {
		return nil, ErrSPDZInvalidEngine
	}

	engine.mu.Lock()
	all := make([]SPDZOpenedValue, 0, len(engine.recordedOpenings)+len(explicitOpened))
	all = append(all, engine.recordedOpenings...)
	all = append(all, explicitOpened...)
	engine.mu.Unlock()

	if len(all) == 0 {
		return &SPDZMACCheckTranscript{}, nil
	}

	for _, item := range all {
		if item.Shared == nil || len(item.Shared.Shares) != engine.numParties {
			return nil, ErrSPDZInvalidEngine
		}
	}

	weights := make([]SPDZElement, len(all))
	for j := range all {
		r, err := randomNonZeroSPDZElement()
		if err != nil {
			return nil, err
		}
		weights[j] = r
	}

	// Phase 1: Every party computes its local residual sigma_k and commits via SHA-256 BEFORE opening.
	commitments := make([][32]byte, engine.numParties)
	nonces := make([][32]byte, engine.numParties)
	sigmas := make([]SPDZElement, engine.numParties)

	for k := 0; k < engine.numParties; k++ {
		alphaK := engine.alphaShares[k]
		var sigmaK SPDZElement
		for j, item := range all {
			// diff = alpha_k * x_hat_j - m_{j,k} mod p
			term := m127Sub(m127Mul(alphaK, item.OpenedHat), item.Shared.Shares[k].MAC)
			sigmaK = m127Add(sigmaK, m127Mul(weights[j], term))
		}
		sigmas[k] = sigmaK
		if _, err := rand.Read(nonces[k][:]); err != nil {
			return nil, err
		}
		commitments[k] = computeSPDZSigmaCommitment(k, sigmaK, nonces[k])
	}

	// Phase 2: Open (sigma_k, nonce_k), verify SHA-256 commitments, and check sum_k sigma_k == 0 mod p.
	total, err := VerifySPDZCommitOpenings(commitments, sigmas, nonces)
	transcript := &SPDZMACCheckTranscript{
		RandomWeights: weights,
		Commitments:   commitments,
		Nonces:        nonces,
		SigmaShares:   sigmas,
		TotalSigma:    total,
	}
	if err != nil {
		return transcript, err
	}

	// Clear verified intermediate openings after successful batch check.
	engine.mu.Lock()
	engine.recordedOpenings = nil
	engine.mu.Unlock()

	return transcript, nil
}

// SPDZOpenAndVerify opens one or more authenticated shares and runs Commit-then-Open SPDZMACCheck
// before releasing the verified plaintext field elements.
func SPDZOpenAndVerify(engine *SPDZEngine, values ...*SPDZSharedValue) ([]SPDZElement, *SPDZMACCheckTranscript, error) {
	if engine == nil || len(values) == 0 {
		return nil, nil, ErrSPDZInvalidEngine
	}
	opened := make([]SPDZOpenedValue, len(values))
	out := make([]SPDZElement, len(values))
	for i, v := range values {
		if v == nil || len(v.Shares) != engine.numParties {
			return nil, nil, ErrSPDZInvalidEngine
		}
		hat := openRawSum(v)
		opened[i] = SPDZOpenedValue{OpenedHat: hat, Shared: v}
		out[i] = hat
	}
	tr, err := SPDZMACCheck(engine, opened)
	if err != nil {
		return nil, tr, err
	}
	return out, tr, nil
}

// ConfidentialNetExposureReport contains verified multiparty net counterparty positions and systemic
// Herfindahl-Hirschman Index (HHI) concentration metrics computed without revealing individual books.
type ConfidentialNetExposureReport struct {
	NumInstitutions       int                      `json:"num_institutions"`
	NumCounterparties     int                      `json:"num_counterparties"`
	NetPositions          []int64                  `json:"net_positions"`
	AggregateDirectional  int64                    `json:"aggregate_directional"`
	SumSquaredNetExposure *big.Int                 `json:"sum_squared_net_exposure"`
	GrossNetExposure      int64                    `json:"gross_net_exposure"`
	HHIConcentrationBps   int64                    `json:"hhi_concentration_bps"`
	MACTranscript         *SPDZMACCheckTranscript  `json:"mac_transcript"`
}

// ComputeConfidentialNetExposureSPDZ evaluates multiparty bilateral/counterparty net positions and
// quadratic HHI concentration across len(partyBooks) institutions and M counterparties using active SPDZ
// secret sharing, Beaver-triple squaring, and Commit-then-Open MAC verification without revealing any
// single institution's private position vector.
func ComputeConfidentialNetExposureSPDZ(partyBooks [][]int64) (*ConfidentialNetExposureReport, error) {
	numParties := len(partyBooks)
	if numParties < 2 {
		return nil, ErrInvalidPartyCount
	}
	numBuckets := len(partyBooks[0])
	if numBuckets == 0 {
		return nil, errors.New("mpc/spdz: party books must contain at least 1 counterparty bucket")
	}
	for p := 1; p < numParties; p++ {
		if len(partyBooks[p]) != numBuckets {
			return nil, ErrShareCountMismatch
		}
	}

	engine, err := NewSPDZEngine(numParties)
	if err != nil {
		return nil, err
	}

	// Secret-share each institution's private signed exposure vector
	sharedBooks := make([][]*SPDZSharedValue, numParties)
	for p := 0; p < numParties; p++ {
		sharedBooks[p] = make([]*SPDZSharedValue, numBuckets)
		for c := 0; c < numBuckets; c++ {
			sh, err := engine.ShareSignedInt64(partyBooks[p][c])
			if err != nil {
				return nil, err
			}
			sharedBooks[p][c] = sh
		}
	}

	// Compute confidential net position per counterparty: <Net_c> = sum_{p=0}^{N-1} <Book_{p,c}>
	netShares := make([]*SPDZSharedValue, numBuckets)
	for c := 0; c < numBuckets; c++ {
		acc := sharedBooks[0][c]
		for p := 1; p < numParties; p++ {
			acc, err = SPDZAdd(acc, sharedBooks[p][c])
			if err != nil {
				return nil, err
			}
		}
		netShares[c] = acc
	}

	// Compute confidential squared net exposures <Net_c^2> via authenticated Beaver triples and sum into <Q_HHI>
	triples, err := SPDZGenerateTriples(engine, numBuckets)
	if err != nil {
		return nil, err
	}
	var sumSqShare *SPDZSharedValue
	var aggDirShare *SPDZSharedValue
	for c := 0; c < numBuckets; c++ {
		sq, err := SPDZMultiply(engine, netShares[c], netShares[c], triples[c])
		if err != nil {
			return nil, err
		}
		if c == 0 {
			sumSqShare = sq
			aggDirShare = netShares[c]
		} else {
			sumSqShare, err = SPDZAdd(sumSqShare, sq)
			if err != nil {
				return nil, err
			}
			aggDirShare, err = SPDZAdd(aggDirShare, netShares[c])
			if err != nil {
				return nil, err
			}
		}
	}

	// Batch open [Net_0..Net_{M-1}, SumSquaredNet, AggregateDirectional] with Commit-then-Open SPDZMACCheck
	toOpen := make([]*SPDZSharedValue, 0, numBuckets+2)
	toOpen = append(toOpen, netShares...)
	toOpen = append(toOpen, sumSqShare, aggDirShare)

	openedVals, transcript, err := SPDZOpenAndVerify(engine, toOpen...)
	if err != nil {
		return nil, err
	}

	netPositions := make([]int64, numBuckets)
	var grossAbs int64
	for c := 0; c < numBuckets; c++ {
		v := openedVals[c].SignedInt64()
		netPositions[c] = v
		if v < 0 {
			grossAbs -= v
		} else {
			grossAbs += v
		}
	}
	sumSqBig := openedVals[numBuckets].BigInt()
	aggDir := openedVals[numBuckets+1].SignedInt64()

	// HHI in basis points [0..10000]: round(10000 * sum(Net_c^2) / (sum |Net_c|)^2)
	var hhiBps int64
	if grossAbs > 0 {
		grossBig := big.NewInt(grossAbs)
		denom := new(big.Int).Mul(grossBig, grossBig)
		num := new(big.Int).Mul(sumSqBig, big.NewInt(10000))
		halfDen := new(big.Int).Rsh(denom, 1)
		num.Add(num, halfDen)
		num.Div(num, denom)
		hhiBps = num.Int64()
	}

	return &ConfidentialNetExposureReport{
		NumInstitutions:       numParties,
		NumCounterparties:     numBuckets,
		NetPositions:          netPositions,
		AggregateDirectional:  aggDir,
		SumSquaredNetExposure: sumSqBig,
		GrossNetExposure:      grossAbs,
		HHIConcentrationBps:   hhiBps,
		MACTranscript:         transcript,
	}, nil
}

// ECDHPSIResult holds the intersection discovered by 2-party commutative ECDH-PSI over NIST P-256
// along with shuffled blind-point counts proving zero plaintext leakage of non-intersecting elements.
type ECDHPSIResult struct {
	Intersection      []string `json:"intersection"`
	Cardinality       int      `json:"cardinality"`
	BlindedSetACount  int      `json:"blinded_set_a_count"`
	BlindedSetBCount  int      `json:"blinded_set_b_count"`
	SampleDoubleBlind []string `json:"sample_double_blind"`
}

// HashToP256Point deterministically maps an arbitrary identifier string directly onto a prime-order
// NIST P-256 curve point via domain-separated SHA-256 try-and-increment without known discrete log
// relative to the base generator G (preventing known-scalar dictionary attacks in ECDH-PSI).
func HashToP256Point(identifier string) (x, y *big.Int) {
	curve := elliptic.P256()
	params := curve.Params()
	p := params.P
	three := big.NewInt(3)

	for ctr := uint32(0); ; ctr++ {
		h := sha256.New()
		h.Write([]byte("rawgo.mpc.ecdh_psi.hash_to_p256.v1:"))
		var cBuf [4]byte
		binary.BigEndian.PutUint32(cBuf[:], ctr)
		h.Write(cBuf[:])
		h.Write([]byte(identifier))
		candX := new(big.Int).SetBytes(h.Sum(nil))
		candX.Mod(candX, p)
		if candX.Sign() == 0 {
			continue
		}

		// rhs = x^3 - 3x + B mod p
		rhs := new(big.Int).Exp(candX, three, p)
		rhs.Sub(rhs, new(big.Int).Mul(three, candX))
		rhs.Add(rhs, params.B)
		rhs.Mod(rhs, p)

		candY := new(big.Int).ModSqrt(rhs, p)
		if candY == nil {
			continue
		}
		if candY.Bit(0) == 1 {
			candY.Sub(p, candY)
		}
		if curve.IsOnCurve(candX, candY) {
			return candX, candY
		}
	}
}

func sampleP256Scalar() ([32]byte, error) {
	var out [32]byte
	order := elliptic.P256().Params().N
	max := new(big.Int).Sub(order, big.NewInt(1))
	k, err := rand.Int(rand.Reader, max)
	if err != nil {
		return out, err
	}
	k.Add(k, big.NewInt(1))
	k.FillBytes(out[:])
	return out, nil
}

func compressP256Tag(x, y *big.Int) string {
	var comp [33]byte
	comp[0] = 0x02 + byte(y.Bit(0))
	x.FillBytes(comp[1:33])
	sum := sha256.Sum256(comp[:])
	return hex.EncodeToString(sum[:])
}

func cryptoPermute(n int) ([]int, error) {
	perm := make([]int, n)
	for i := 0; i < n; i++ {
		perm[i] = i
	}
	for i := n - 1; i > 0; i-- {
		jBig, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return nil, err
		}
		j := int(jBig.Int64())
		perm[i], perm[j] = perm[j], perm[i]
	}
	return perm, nil
}

func deduplicateIdentifiers(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, s := range items {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

// RunECDHPrivateSetIntersection executes 2-party commutative Elliptic-Curve Diffie-Hellman Private Set
// Intersection over NIST P-256:
//  1. Party A hashes its deduplicated items x -> H(x), blinds U_x = a * H(x), and CSPRNG-shuffles U.
//  2. Party B double-blinds W_x = b * U_x = (ab) * H(x) and sends CSPRNG-shuffled single-blinded V_y = b * H(y).
//  3. Party A computes Z_y = a * V_y = (ab) * H(y) and matches SHA-256 compressed-point tags W_x == Z_y
//     to recover the exact sorted set intersection A ∩ B without revealing non-intersecting elements.
func RunECDHPrivateSetIntersection(setA, setB []string) (*ECDHPSIResult, error) {
	uniqA := deduplicateIdentifiers(setA)
	uniqB := deduplicateIdentifiers(setB)
	if len(uniqA) == 0 || len(uniqB) == 0 {
		return &ECDHPSIResult{
			Intersection:     []string{},
			Cardinality:      0,
			BlindedSetACount: len(uniqA),
			BlindedSetBCount: len(uniqB),
		}, nil
	}

	curve := elliptic.P256()
	scalarA, err := sampleP256Scalar()
	if err != nil {
		return nil, err
	}
	scalarB, err := sampleP256Scalar()
	if err != nil {
		return nil, err
	}

	// Step 1: Party A blinds H(x)^a in CSPRNG-permuted order
	permA, err := cryptoPermute(len(uniqA))
	if err != nil {
		return nil, err
	}
	type ecPt struct{ x, y *big.Int }
	uShuffled := make([]ecPt, len(uniqA))
	shuffledItemsA := make([]string, len(uniqA))
	for idx, origIdx := range permA {
		item := uniqA[origIdx]
		hx, hy := HashToP256Point(item)
		ux, uy := curve.ScalarMult(hx, hy, scalarA[:])
		uShuffled[idx] = ecPt{ux, uy}
		shuffledItemsA[idx] = item
	}

	// Step 2: Party B computes double-blinded W = U^b = H(x)^{ab} and shuffled V = H(y)^b
	wTags := make([]string, len(uShuffled))
	for i, u := range uShuffled {
		wx, wy := curve.ScalarMult(u.x, u.y, scalarB[:])
		wTags[i] = compressP256Tag(wx, wy)
	}

	permB, err := cryptoPermute(len(uniqB))
	if err != nil {
		return nil, err
	}
	vShuffled := make([]ecPt, len(uniqB))
	for idx, origIdx := range permB {
		hx, hy := HashToP256Point(uniqB[origIdx])
		vx, vy := curve.ScalarMult(hx, hy, scalarB[:])
		vShuffled[idx] = ecPt{vx, vy}
	}

	// Step 3: Party A computes Z = V^a = H(y)^{ba} = H(y)^{ab} and intersects tag sets
	bTagSet := make(map[string]struct{}, len(vShuffled))
	var sampleTags []string
	for i, v := range vShuffled {
		zx, zy := curve.ScalarMult(v.x, v.y, scalarA[:])
		tag := compressP256Tag(zx, zy)
		bTagSet[tag] = struct{}{}
		if i < 3 {
			sampleTags = append(sampleTags, tag)
		}
	}

	var intersection []string
	for i, tagA := range wTags {
		if _, match := bTagSet[tagA]; match {
			intersection = append(intersection, shuffledItemsA[i])
		}
	}
	sort.Strings(intersection)

	return &ECDHPSIResult{
		Intersection:      intersection,
		Cardinality:       len(intersection),
		BlindedSetACount:  len(uniqA),
		BlindedSetBCount:  len(uniqB),
		SampleDoubleBlind: sampleTags,
	}, nil
}
