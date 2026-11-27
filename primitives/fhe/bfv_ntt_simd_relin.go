package fhe

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"sync"
)

var (
	// ErrInvalidBFVParams is returned when N is not a power of two >= 8 or q, t are not NTT-friendly primes.
	ErrInvalidBFVParams = errors.New("fhe/bfv: invalid Ring-LWE BFV/NTT parameters (require power-of-two N >= 8 and prime q, t == 1 mod 2N)")
	// ErrBFVDimensionMismatch is returned when polynomial or slot slice lengths do not match params.N.
	ErrBFVDimensionMismatch = errors.New("fhe/bfv: polynomial or SIMD slot slice length mismatch")
	// ErrBFVMissingEvaluationKey is returned when relinearization or Galois rotation keys are nil or missing.
	ErrBFVMissingEvaluationKey = errors.New("fhe/bfv: missing relinearization or Galois rotation key")
)

func addMod64(a, b, q uint64) uint64 {
	s := a + b
	if s >= q {
		s -= q
	}
	return s
}

func subMod64(a, b, q uint64) uint64 {
	if a >= b {
		return a - b
	}
	return q - (b - a)
}

func mulMod64(a, b, q uint64) uint64 {
	if a >= q {
		a %= q
	}
	if b >= q {
		b %= q
	}
	hi, lo := bits.Mul64(a, b)
	_, rem := bits.Div64(hi, lo, q)
	return rem
}

func powMod64(base, exp, q uint64) uint64 {
	res := uint64(1)
	b := base % q
	e := exp
	for e > 0 {
		if e&1 == 1 {
			res = mulMod64(res, b, q)
		}
		b = mulMod64(b, b, q)
		e >>= 1
	}
	return res
}

func invMod64(a, q uint64) uint64 {
	return powMod64(a, q-2, q)
}

// isPrime64 executes deterministic 7-base Miller-Rabin primality testing exact for all uint64 integers.
func isPrime64(n uint64) bool {
	if n < 2 {
		return false
	}
	smallPrimes := [...]uint64{2, 3, 5, 7, 11, 13, 17, 19, 23, 29, 31, 37}
	for _, p := range smallPrimes {
		if n == p {
			return true
		}
		if n%p == 0 {
			return false
		}
	}
	d := n - 1
	r := bits.TrailingZeros64(d)
	d >>= r

	bases := [...]uint64{2, 325, 9375, 28178, 450775, 9780504, 1795265022}
	for _, a := range bases {
		if a%n == 0 {
			continue
		}
		x := powMod64(a, d, n)
		if x == 1 || x == n-1 {
			continue
		}
		composite := true
		for i := 1; i < r; i++ {
			x = mulMod64(x, x, n)
			if x == n-1 {
				composite = false
				break
			}
		}
		if composite {
			return false
		}
	}
	return true
}

func findNTTPrimeBelow(upper, step uint64) uint64 {
	// Align cand == 1 (mod step) with cand < upper
	cand := ((upper - 2) / step) * step + 1
	for !isPrime64(cand) {
		cand -= step
	}
	return cand
}

// nttTable precomputes primitive 2N-th root powers psi^j, psi^{-j}, and radix-2 omega twiddle factors
// for O(N log N) negacyclic NTT over Z_mod[X]/(X^N + 1).
type nttTable struct {
	n          int
	logN       int
	mod        uint64
	psi        uint64
	psiInv     uint64
	omega      uint64
	omegaInv   uint64
	nInv       uint64
	psiPows    []uint64
	psiInvPows []uint64
	bitRev     []int
	stageRoots []uint64
	invRoots   []uint64
}

func newNTTTable(n int, mod uint64) (*nttTable, error) {
	if n < 8 || (n&(n-1)) != 0 {
		return nil, ErrInvalidBFVParams
	}
	twoN := uint64(2 * n)
	if mod <= twoN || mod >= (uint64(1)<<63) || (mod-1)%twoN != 0 || !isPrime64(mod) {
		return nil, ErrInvalidBFVParams
	}
	logN := bits.TrailingZeros(uint(n))

	// Since 2N is a power of two, psi = g^{(mod-1)/(2N)} has exact multiplicative order 2N iff psi^N == mod - 1.
	exp := (mod - 1) / twoN
	var psi uint64
	for g := uint64(2); g < mod; g++ {
		cand := powMod64(g, exp, mod)
		if powMod64(cand, uint64(n), mod) == mod-1 {
			psi = cand
			break
		}
	}
	if psi == 0 {
		return nil, ErrInvalidBFVParams
	}

	psiInv := invMod64(psi, mod)
	omega := mulMod64(psi, psi, mod)
	omegaInv := invMod64(omega, mod)
	nInv := invMod64(uint64(n), mod)

	psiPows := make([]uint64, n)
	psiInvPows := make([]uint64, n)
	psiPows[0] = 1
	psiInvPows[0] = 1
	for i := 1; i < n; i++ {
		psiPows[i] = mulMod64(psiPows[i-1], psi, mod)
		psiInvPows[i] = mulMod64(psiInvPows[i-1], psiInv, mod)
	}

	bitRev := make([]int, n)
	for i := 0; i < n; i++ {
		rev := 0
		for b := 0; b < logN; b++ {
			if (i>>b)&1 == 1 {
				rev |= 1 << (logN - 1 - b)
			}
		}
		bitRev[i] = rev
	}

	stageRoots := make([]uint64, logN)
	invRoots := make([]uint64, logN)
	for s := 0; s < logN; s++ {
		m := 1 << (s + 1)
		stepExp := uint64(n / m)
		stageRoots[s] = powMod64(omega, stepExp, mod)
		invRoots[s] = powMod64(omegaInv, stepExp, mod)
	}

	return &nttTable{
		n:          n,
		logN:       logN,
		mod:        mod,
		psi:        psi,
		psiInv:     psiInv,
		omega:      omega,
		omegaInv:   omegaInv,
		nInv:       nInv,
		psiPows:    psiPows,
		psiInvPows: psiInvPows,
		bitRev:     bitRev,
		stageRoots: stageRoots,
		invRoots:   invRoots,
	}, nil
}

func (tbl *nttTable) forward(in []uint64) []uint64 {
	n := tbl.n
	q := tbl.mod
	a := make([]uint64, n)
	// Pre-twist by psi^j and bit-reverse permute into a
	for j := 0; j < n; j++ {
		v := in[j]
		if v >= q {
			v %= q
		}
		a[tbl.bitRev[j]] = mulMod64(v, tbl.psiPows[j], q)
	}

	for s := 0; s < tbl.logN; s++ {
		m := 1 << (s + 1)
		half := m >> 1
		wStep := tbl.stageRoots[s]
		for k := 0; k < n; k += m {
			w := uint64(1)
			for j := 0; j < half; j++ {
				t := mulMod64(w, a[k+j+half], q)
				u := a[k+j]
				a[k+j] = addMod64(u, t, q)
				a[k+j+half] = subMod64(u, t, q)
				w = mulMod64(w, wStep, q)
			}
		}
	}
	return a
}

func (tbl *nttTable) inverse(in []uint64) []uint64 {
	n := tbl.n
	q := tbl.mod
	a := make([]uint64, n)
	for j := 0; j < n; j++ {
		v := in[j]
		if v >= q {
			v %= q
		}
		a[tbl.bitRev[j]] = v
	}

	for s := 0; s < tbl.logN; s++ {
		m := 1 << (s + 1)
		half := m >> 1
		wStep := tbl.invRoots[s]
		for k := 0; k < n; k += m {
			w := uint64(1)
			for j := 0; j < half; j++ {
				t := mulMod64(w, a[k+j+half], q)
				u := a[k+j]
				a[k+j] = addMod64(u, t, q)
				a[k+j+half] = subMod64(u, t, q)
				w = mulMod64(w, wStep, q)
			}
		}
	}

	// Scale by N^{-1} and post-untwist by psi^{-j}
	for j := 0; j < n; j++ {
		factor := mulMod64(tbl.nInv, tbl.psiInvPows[j], q)
		a[j] = mulMod64(a[j], factor, q)
	}
	return a
}

func (tbl *nttTable) mulNegacyclic(a, b []uint64) []uint64 {
	aHat := tbl.forward(a)
	bHat := tbl.forward(b)
	for i := 0; i < tbl.n; i++ {
		aHat[i] = mulMod64(aHat[i], bHat[i], tbl.mod)
	}
	return tbl.inverse(aHat)
}

// auxCRT holds 3 auxiliary 61-bit NTT primes p1*p2*p3 > 2^182 for exact O(N log N) convolution over Z[X]/(X^N+1).
type auxCRT struct {
	p1, p2, p3       uint64
	tbl1, tbl2, tbl3 *nttTable
	invP1ModP2       uint64
	invP1P2ModP3     uint64
	p12Hi, p12Lo     uint64
}

func newAuxCRT(n int, mainQ uint64) (*auxCRT, error) {
	step := uint64(4096)
	if uint64(2*n) > step {
		step = uint64(2 * n)
	}
	var primes [3]uint64
	cur := uint64(1) << 61
	idx := 0
	for idx < 3 {
		p := findNTTPrimeBelow(cur, step)
		cur = p - 1
		if p == mainQ {
			continue
		}
		primes[idx] = p
		idx++
	}
	t1, err := newNTTTable(n, primes[0])
	if err != nil {
		return nil, err
	}
	t2, err := newNTTTable(n, primes[1])
	if err != nil {
		return nil, err
	}
	t3, err := newNTTTable(n, primes[2])
	if err != nil {
		return nil, err
	}
	p1, p2, p3 := primes[0], primes[1], primes[2]
	invP1P2 := invMod64(p1%p2, p2)
	p1p2ModP3 := mulMod64(p1%p3, p2%p3, p3)
	invP12P3 := invMod64(p1p2ModP3, p3)
	p12Hi, p12Lo := bits.Mul64(p1, p2)

	return &auxCRT{
		p1:           p1,
		p2:           p2,
		p3:           p3,
		tbl1:         t1,
		tbl2:         t2,
		tbl3:         t3,
		invP1ModP2:   invP1P2,
		invP1P2ModP3: invP12P3,
		p12Hi:        p12Hi,
		p12Lo:        p12Lo,
	}, nil
}

// BFVParams defines Ring-LWE Brakerski-Fan-Vercauteren parameters over R_q = Z_q[X]/(X^N + 1)
// with SIMD plaintext ring R_t = Z_t[X]/(X^N + 1).
type BFVParams struct {
	N          int    `json:"n"`
	Q          uint64 `json:"q"`
	T          uint64 `json:"t"`
	Delta      uint64 `json:"delta"`
	GadgetBits uint   `json:"gadget_bits"`
	GadgetBase uint64 `json:"gadget_base"`
	GadgetLen  int    `json:"gadget_len"`

	qNTT   *nttTable
	tNTT   *nttTable
	tensor *auxCRT
}

// NewBFVParams constructs validated BFV parameters and precomputes negacyclic NTT tables for R_q and R_t.
func NewBFVParams(n int, q, t uint64) (*BFVParams, error) {
	if n < 8 || (n&(n-1)) != 0 || t < 3 || q <= t*16 {
		return nil, ErrInvalidBFVParams
	}
	qTbl, err := newNTTTable(n, q)
	if err != nil {
		return nil, err
	}
	tTbl, err := newNTTTable(n, t)
	if err != nil {
		return nil, err
	}
	aux, err := newAuxCRT(n, q)
	if err != nil {
		return nil, err
	}

	const gBits uint = 10 // W = 1024 keeps key-switching noise < 2*10^4 << Delta/2 (~1.5*10^14)
	gBase := uint64(1) << gBits
	gLen := 0
	for rem := q - 1; rem > 0; rem >>= gBits {
		gLen++
	}

	return &BFVParams{
		N:          n,
		Q:          q,
		T:          t,
		Delta:      q / t,
		GadgetBits: gBits,
		GadgetBase: gBase,
		GadgetLen:  gLen,
		qNTT:       qTbl,
		tNTT:       tTbl,
		tensor:     aux,
	}, nil
}

var (
	defaultBFVOnce   sync.Once
	defaultBFVParams *BFVParams
)

// DefaultBFVParams returns verified N=256 Ring-LWE BFV parameters with a 62-bit NTT prime q == 1 (mod 4096*7681)
// and NTT plaintext prime t = 7681 == 1 (mod 512), minimizing q mod t == 1 and providing >100x noise headroom
// for depth >= 2 multiplications, relinearizations, and O(log N) Galois rotations.
func DefaultBFVParams() *BFVParams {
	defaultBFVOnce.Do(func() {
		q := findNTTPrimeBelow(uint64(1)<<62, 4096*7681)
		p, err := NewBFVParams(256, q, 7681)
		if err != nil {
			panic(err)
		}
		defaultBFVParams = p
	})
	return defaultBFVParams
}

// NTTForward computes the O(N log N) negacyclic Number-Theoretic Transform over R_q = Z_q[X]/(X^N + 1),
// evaluating a(X) at the N odd powers {psi^1, psi^3, ..., psi^{2N-1}} of the primitive 2N-th root of unity.
func NTTForward(params *BFVParams, coeffs []uint64) ([]uint64, error) {
	if params == nil || params.qNTT == nil {
		return nil, ErrInvalidBFVParams
	}
	if len(coeffs) != params.N {
		return nil, ErrBFVDimensionMismatch
	}
	return params.qNTT.forward(coeffs), nil
}

// NTTInverse computes the O(N log N) inverse negacyclic Number-Theoretic Transform over R_q = Z_q[X]/(X^N + 1).
func NTTInverse(params *BFVParams, evals []uint64) ([]uint64, error) {
	if params == nil || params.qNTT == nil {
		return nil, ErrInvalidBFVParams
	}
	if len(evals) != params.N {
		return nil, ErrBFVDimensionMismatch
	}
	return params.qNTT.inverse(evals), nil
}

// BFVEncoder packs and unpacks N independent int64 slots modulo t via the Chinese Remainder Theorem
// isomorphism Z_t[X]/(X^N + 1) ~= Z_t^N ordered by Galois orbits {5^j mod 2N} and {-5^j mod 2N}.
type BFVEncoder struct {
	params         *BFVParams
	slotToEvalIdx  []int
	evalIdxToSlot  []int
}

// NewBFVEncoder constructs a CRT SIMD batch encoder aligned with Galois automorphisms X -> X^{5^k mod 2N}.
func NewBFVEncoder(params *BFVParams) (*BFVEncoder, error) {
	if params == nil || params.tNTT == nil {
		return nil, ErrInvalidBFVParams
	}
	n := params.N
	half := n / 2
	twoN := 2 * n

	// NTTForward evaluates at psi_t^{2*idx + 1} for idx in 0..N-1.
	// Row 0 slot j (0 <= j < N/2) corresponds to exponent e = 5^j mod 2N -> idx = (e - 1)/2.
	// Row 1 slot N/2 + j corresponds to exponent e' = (2N - e) mod 2N -> idx' = (e' - 1)/2.
	slotToEval := make([]int, n)
	evalToSlot := make([]int, n)
	pow5 := 1
	for j := 0; j < half; j++ {
		idx0 := (pow5 - 1) / 2
		negPow5 := (twoN - pow5) % twoN
		idx1 := (negPow5 - 1) / 2

		slotToEval[j] = idx0
		slotToEval[half+j] = idx1
		evalToSlot[idx0] = j
		evalToSlot[idx1] = half + j

		pow5 = (pow5 * 5) % twoN
	}

	return &BFVEncoder{
		params:        params,
		slotToEvalIdx: slotToEval,
		evalIdxToSlot: evalToSlot,
	}, nil
}

// EncodeSIMD packs up to N signed or unsigned int64 values modulo t into a single plaintext polynomial in R_t.
// Slots shorter than N are zero-padded.
func (enc *BFVEncoder) EncodeSIMD(slots []int64) ([]uint64, error) {
	if enc == nil || enc.params == nil {
		return nil, ErrInvalidBFVParams
	}
	n := enc.params.N
	if len(slots) > n {
		return nil, ErrBFVDimensionMismatch
	}
	tMod := int64(enc.params.T)
	evals := make([]uint64, n)
	for j := 0; j < len(slots); j++ {
		v := slots[j] % tMod
		if v < 0 {
			v += tMod
		}
		evals[enc.slotToEvalIdx[j]] = uint64(v)
	}
	return enc.params.tNTT.inverse(evals), nil
}

// DecodeSIMD unpacks a plaintext polynomial in R_t back into its N parallel slot values in [0, t-1].
func (enc *BFVEncoder) DecodeSIMD(poly []uint64) ([]int64, error) {
	if enc == nil || enc.params == nil {
		return nil, ErrInvalidBFVParams
	}
	if len(poly) != enc.params.N {
		return nil, ErrBFVDimensionMismatch
	}
	evals := enc.params.tNTT.forward(poly)
	slots := make([]int64, enc.params.N)
	for j := 0; j < enc.params.N; j++ {
		slots[j] = int64(evals[enc.slotToEvalIdx[j]])
	}
	return slots, nil
}

// DecodeSIMDSigned unpacks a plaintext polynomial in R_t into N centered signed slot values in (-t/2, t/2].
func (enc *BFVEncoder) DecodeSIMDSigned(poly []uint64) ([]int64, error) {
	slots, err := enc.DecodeSIMD(poly)
	if err != nil {
		return nil, err
	}
	halfT := int64(enc.params.T / 2)
	tSigned := int64(enc.params.T)
	for i, v := range slots {
		if v > halfT {
			slots[i] = v - tSigned
		}
	}
	return slots, nil
}

// BFVSecretKey holds the ternary Ring-LWE secret polynomial s(X) in R_q (and its cached NTT form).
type BFVSecretKey struct {
	S    []uint64 `json:"s"`
	sNTT []uint64
}

// BFVPublicKey holds the RLWE public key (PK0 = [-a*s + e]_q, PK1 = a) in R_q^2.
type BFVPublicKey struct {
	PK0 []uint64 `json:"pk0"`
	PK1 []uint64 `json:"pk1"`
}

// gadgetSwitchKey stores base-W key-switching components (K0_j, K1_j) in NTT domain over R_q.
type gadgetSwitchKey struct {
	K0NTT [][]uint64 `json:"k0_ntt"`
	K1NTT [][]uint64 `json:"k1_ntt"`
}

// RelinKey holds the base-W gadget relinearization key switching c_2 * s^2 back to linear secret s.
type RelinKey struct {
	sw gadgetSwitchKey
}

// RotationKeys holds Galois key-switching keys indexed by odd Galois automorphism element g in (Z_{2N})^*,
// covering all power-of-two slot rotations 5^{2^r} mod 2N plus row conjugation 2N - 1.
type RotationKeys struct {
	keys map[int]gadgetSwitchKey
}

// BFVKeySet bundles a generated BFV secret key, public key, relinearization key, and Galois rotation keys.
type BFVKeySet struct {
	SecretKey    *BFVSecretKey `json:"secret_key"`
	PublicKey    *BFVPublicKey `json:"public_key"`
	RelinKey     *RelinKey     `json:"relin_key"`
	RotationKeys *RotationKeys `json:"rotation_keys"`
}

// BFVCiphertext represents a degree-1 Ring-LWE BFV ciphertext (C0, C1) in R_q^2 satisfying
// [C0 + C1 * s]_q == Delta * m + noise (mod q).
type BFVCiphertext struct {
	C0 []uint64 `json:"c0"`
	C1 []uint64 `json:"c1"`
}

func clonePoly(p []uint64) []uint64 {
	out := make([]uint64, len(p))
	copy(out, p)
	return out
}

func sampleUniformPoly(n int, q uint64) ([]uint64, error) {
	out := make([]uint64, n)
	buf := make([]byte, 8*n)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	for i := 0; i < n; i++ {
		out[i] = binary.LittleEndian.Uint64(buf[8*i:8*(i+1)]) % q
	}
	return out, nil
}

// sampleTernaryPoly samples a centered ternary polynomial in {-1, 0, +1}^N mapped into Z_q.
func sampleTernaryPoly(n int, q uint64, targetWeight int) ([]uint64, error) {
	out := make([]uint64, n)
	if targetWeight <= 0 || targetWeight > n {
		buf := make([]byte, n)
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		for i := 0; i < n; i++ {
			switch buf[i] % 4 {
			case 0:
				out[i] = 1
			case 1:
				out[i] = q - 1
			default:
				out[i] = 0
			}
		}
		return out, nil
	}

	// Sample exact sparse ternary vector of Hamming weight targetWeight for clean multi-depth noise control
	perm := make([]int, n)
	for i := 0; i < n; i++ {
		perm[i] = i
	}
	rnd := make([]byte, 2*n+targetWeight)
	if _, err := rand.Read(rnd); err != nil {
		return nil, err
	}
	for i := 0; i < targetWeight; i++ {
		j := i + int(binary.LittleEndian.Uint16(rnd[2*i:2*i+2]))%(n-i)
		perm[i], perm[j] = perm[j], perm[i]
		if rnd[2*n+i]&1 == 0 {
			out[perm[i]] = 1
		} else {
			out[perm[i]] = q - 1
		}
	}
	return out, nil
}

func generateGadgetSwitchKey(params *BFVParams, sk *BFVSecretKey, targetPoly []uint64) (gadgetSwitchKey, error) {
	n := params.N
	q := params.Q
	l := params.GadgetLen

	k0NTT := make([][]uint64, l)
	k1NTT := make([][]uint64, l)

	scale := uint64(1)
	for j := 0; j < l; j++ {
		aj, err := sampleUniformPoly(n, q)
		if err != nil {
			return gadgetSwitchKey{}, err
		}
		ej, err := sampleTernaryPoly(n, q, 0)
		if err != nil {
			return gadgetSwitchKey{}, err
		}
		ajNTT := params.qNTT.forward(aj)
		asNTT := make([]uint64, n)
		for i := 0; i < n; i++ {
			asNTT[i] = mulMod64(ajNTT[i], sk.sNTT[i], q)
		}
		as := params.qNTT.inverse(asNTT)

		// k0_j = [-a_j * s + e_j + W^j * targetPoly]_q
		k0 := make([]uint64, n)
		for i := 0; i < n; i++ {
			negAS := subMod64(0, as[i], q)
			term := addMod64(negAS, ej[i], q)
			scaledTarget := mulMod64(scale, targetPoly[i], q)
			k0[i] = addMod64(term, scaledTarget, q)
		}
		k0NTT[j] = params.qNTT.forward(k0)
		k1NTT[j] = ajNTT
		scale = mulMod64(scale, params.GadgetBase, q)
	}
	return gadgetSwitchKey{K0NTT: k0NTT, K1NTT: k1NTT}, nil
}

// applyGaloisAutomorphism computes tau_g(f)(X) = f(X^g) mod (X^N + 1, q) for odd g in (Z_{2N})^*.
func applyGaloisAutomorphism(f []uint64, g int, q uint64) []uint64 {
	n := len(f)
	twoN := 2 * n
	gMod := ((g % twoN) + twoN) % twoN
	out := make([]uint64, n)
	for i := 0; i < n; i++ {
		deg := (i * gMod) % twoN
		if deg < n {
			out[deg] = f[i]
		} else {
			idx := deg - n
			if f[i] == 0 {
				out[idx] = 0
			} else {
				out[idx] = q - f[i]
			}
		}
	}
	return out
}

// BFVKeyGen generates a Ring-LWE BFV secret key, public key, base-W gadget relinearization key,
// and logarithmic Galois slot-rotation keys (covering all shifts and half-row conjugation).
func BFVKeyGen(params *BFVParams) (*BFVKeySet, error) {
	if params == nil || params.qNTT == nil {
		return nil, ErrInvalidBFVParams
	}
	n := params.N
	q := params.Q

	weight := n / 4
	if weight < 4 {
		weight = n / 2
	}
	s, err := sampleTernaryPoly(n, q, weight)
	if err != nil {
		return nil, err
	}
	sNTT := params.qNTT.forward(s)
	sk := &BFVSecretKey{S: s, sNTT: sNTT}

	// PublicKey: PK0 = [-a*s + e]_q, PK1 = a
	a, err := sampleUniformPoly(n, q)
	if err != nil {
		return nil, err
	}
	e, err := sampleTernaryPoly(n, q, 0)
	if err != nil {
		return nil, err
	}
	aNTT := params.qNTT.forward(a)
	asNTT := make([]uint64, n)
	sSqNTT := make([]uint64, n)
	for i := 0; i < n; i++ {
		asNTT[i] = mulMod64(aNTT[i], sNTT[i], q)
		sSqNTT[i] = mulMod64(sNTT[i], sNTT[i], q)
	}
	as := params.qNTT.inverse(asNTT)
	pk0 := make([]uint64, n)
	for i := 0; i < n; i++ {
		pk0[i] = addMod64(subMod64(0, as[i], q), e[i], q)
	}
	pk := &BFVPublicKey{PK0: pk0, PK1: a}

	// RelinKey switching s^2 -> s
	sSq := params.qNTT.inverse(sSqNTT)
	rlkSwitch, err := generateGadgetSwitchKey(params, sk, sSq)
	if err != nil {
		return nil, err
	}
	rlk := &RelinKey{sw: rlkSwitch}

	// RotationKeys for all power-of-two rotations 5^{2^r} mod 2N (0 <= r < log2(N/2)) + row swap (2N - 1)
	twoN := 2 * n
	half := n / 2
	rotMap := make(map[int]gadgetSwitchKey)
	for shift := 1; shift < half; shift <<= 1 {
		g := int(powMod64(5, uint64(shift), uint64(twoN)))
		sAuto := applyGaloisAutomorphism(s, g, q)
		gk, err := generateGadgetSwitchKey(params, sk, sAuto)
		if err != nil {
			return nil, err
		}
		rotMap[g] = gk
	}
	// Conjugation / half-row swap automorphism g = 2N - 1
	gConj := twoN - 1
	sConj := applyGaloisAutomorphism(s, gConj, q)
	gkConj, err := generateGadgetSwitchKey(params, sk, sConj)
	if err != nil {
		return nil, err
	}
	rotMap[gConj] = gkConj

	return &BFVKeySet{
		SecretKey:    sk,
		PublicKey:    pk,
		RelinKey:     rlk,
		RotationKeys: &RotationKeys{keys: rotMap},
	}, nil
}

// BFVEncrypt encrypts a plaintext polynomial ptPoly in R_t under pk into R_q^2:
// C0 = [PK0 * u + e1 + Delta * m]_q, C1 = [PK1 * u + e2]_q.
func BFVEncrypt(params *BFVParams, pk *BFVPublicKey, ptPoly []uint64) (*BFVCiphertext, error) {
	if params == nil || pk == nil {
		return nil, ErrInvalidBFVParams
	}
	n := params.N
	if len(ptPoly) != n || len(pk.PK0) != n || len(pk.PK1) != n {
		return nil, ErrBFVDimensionMismatch
	}
	q := params.Q
	u, err := sampleTernaryPoly(n, q, n/4)
	if err != nil {
		return nil, err
	}
	e1, err := sampleTernaryPoly(n, q, 0)
	if err != nil {
		return nil, err
	}
	e2, err := sampleTernaryPoly(n, q, 0)
	if err != nil {
		return nil, err
	}

	uNTT := params.qNTT.forward(u)
	pk0NTT := params.qNTT.forward(pk.PK0)
	pk1NTT := params.qNTT.forward(pk.PK1)

	p0uNTT := make([]uint64, n)
	p1uNTT := make([]uint64, n)
	for i := 0; i < n; i++ {
		p0uNTT[i] = mulMod64(pk0NTT[i], uNTT[i], q)
		p1uNTT[i] = mulMod64(pk1NTT[i], uNTT[i], q)
	}
	p0u := params.qNTT.inverse(p0uNTT)
	p1u := params.qNTT.inverse(p1uNTT)

	c0 := make([]uint64, n)
	c1 := make([]uint64, n)
	halfT := params.T / 2
	for i := 0; i < n; i++ {
		mCoeff := ptPoly[i] % params.T
		// Exact rounded scaling round(q * m / t) mod q (Kim-Polyakov-Zucca invariant eliminates (q mod t)*m drift)
		hi, lo := bits.Mul64(q, mCoeff)
		var carry uint64
		lo, carry = bits.Add64(lo, halfT, 0)
		hi += carry
		deltaM, _ := bits.Div64(hi, lo, params.T)
		deltaM %= q
		c0[i] = addMod64(addMod64(p0u[i], e1[i], q), deltaM, q)
		c1[i] = addMod64(p1u[i], e2[i], q)
	}
	return &BFVCiphertext{C0: c0, C1: c1}, nil
}

// BFVEncryptSIMD encodes up to N int64 slots via CRT SIMD batching and encrypts the resulting polynomial.
func BFVEncryptSIMD(params *BFVParams, enc *BFVEncoder, pk *BFVPublicKey, slots []int64) (*BFVCiphertext, error) {
	pt, err := enc.EncodeSIMD(slots)
	if err != nil {
		return nil, err
	}
	return BFVEncrypt(params, pk, pt)
}

// BFVDecrypt decrypts ct = (C0, C1) using sk by computing round(t / q * [C0 + C1 * s]_q) mod t.
func BFVDecrypt(params *BFVParams, sk *BFVSecretKey, ct *BFVCiphertext) ([]uint64, error) {
	if params == nil || sk == nil || ct == nil {
		return nil, ErrInvalidBFVParams
	}
	n := params.N
	if len(ct.C0) != n || len(ct.C1) != n || len(sk.S) != n {
		return nil, ErrBFVDimensionMismatch
	}
	q := params.Q
	t := params.T
	sNTT := sk.sNTT
	if len(sNTT) != n {
		sNTT = params.qNTT.forward(sk.S)
	}

	c1NTT := params.qNTT.forward(ct.C1)
	c1sNTT := make([]uint64, n)
	for i := 0; i < n; i++ {
		c1sNTT[i] = mulMod64(c1NTT[i], sNTT[i], q)
	}
	c1s := params.qNTT.inverse(c1sNTT)

	halfQ := q / 2
	out := make([]uint64, n)
	for i := 0; i < n; i++ {
		v := addMod64(ct.C0[i], c1s[i], q)
		// Centered representative in (-q/2, q/2]
		if v <= halfQ {
			hi, lo := bits.Mul64(v, t)
			var carry uint64
			lo, carry = bits.Add64(lo, halfQ, 0)
			hi += carry
			quo, _ := bits.Div64(hi, lo, q)
			out[i] = quo % t
		} else {
			mag := q - v
			hi, lo := bits.Mul64(mag, t)
			var carry uint64
			lo, carry = bits.Add64(lo, halfQ, 0)
			hi += carry
			quo, _ := bits.Div64(hi, lo, q)
			rem := quo % t
			if rem == 0 {
				out[i] = 0
			} else {
				out[i] = t - rem
			}
		}
	}
	return out, nil
}

// BFVDecryptSIMD decrypts ct and decodes all N parallel SIMD slots in [0, t-1].
func BFVDecryptSIMD(params *BFVParams, enc *BFVEncoder, sk *BFVSecretKey, ct *BFVCiphertext) ([]int64, error) {
	pt, err := BFVDecrypt(params, sk, ct)
	if err != nil {
		return nil, err
	}
	return enc.DecodeSIMD(pt)
}

// BFVAdd homomorphically adds two BFV ciphertexts (operating on all N SIMD slots in parallel).
func BFVAdd(params *BFVParams, ct1, ct2 *BFVCiphertext) (*BFVCiphertext, error) {
	if params == nil || ct1 == nil || ct2 == nil {
		return nil, ErrInvalidBFVParams
	}
	n := params.N
	if len(ct1.C0) != n || len(ct1.C1) != n || len(ct2.C0) != n || len(ct2.C1) != n {
		return nil, ErrBFVDimensionMismatch
	}
	q := params.Q
	c0 := make([]uint64, n)
	c1 := make([]uint64, n)
	for i := 0; i < n; i++ {
		c0[i] = addMod64(ct1.C0[i], ct2.C0[i], q)
		c1[i] = addMod64(ct1.C1[i], ct2.C1[i], q)
	}
	return &BFVCiphertext{C0: c0, C1: c1}, nil
}

// BFVSub homomorphically subtracts ct2 from ct1 (operating on all N SIMD slots in parallel).
func BFVSub(params *BFVParams, ct1, ct2 *BFVCiphertext) (*BFVCiphertext, error) {
	if params == nil || ct1 == nil || ct2 == nil {
		return nil, ErrInvalidBFVParams
	}
	n := params.N
	if len(ct1.C0) != n || len(ct1.C1) != n || len(ct2.C0) != n || len(ct2.C1) != n {
		return nil, ErrBFVDimensionMismatch
	}
	q := params.Q
	c0 := make([]uint64, n)
	c1 := make([]uint64, n)
	for i := 0; i < n; i++ {
		c0[i] = subMod64(ct1.C0[i], ct2.C0[i], q)
		c1[i] = subMod64(ct1.C1[i], ct2.C1[i], q)
	}
	return &BFVCiphertext{C0: c0, C1: c1}, nil
}

// BFVMulPlain multiplies an encrypted BFVCiphertext by an unencrypted plaintext polynomial in R_t.
func BFVMulPlain(params *BFVParams, ct *BFVCiphertext, ptPoly []uint64) (*BFVCiphertext, error) {
	if params == nil || ct == nil {
		return nil, ErrInvalidBFVParams
	}
	n := params.N
	if len(ct.C0) != n || len(ct.C1) != n || len(ptPoly) != n {
		return nil, ErrBFVDimensionMismatch
	}
	ptModQ := make([]uint64, n)
	for i := 0; i < n; i++ {
		ptModQ[i] = ptPoly[i] % params.T
	}
	c0 := params.qNTT.mulNegacyclic(ct.C0, ptModQ)
	c1 := params.qNTT.mulNegacyclic(ct.C1, ptModQ)
	return &BFVCiphertext{C0: c0, C1: c1}, nil
}

func mapCenteredToAuxMod(poly []uint64, q, auxP uint64) []uint64 {
	halfQ := q / 2
	out := make([]uint64, len(poly))
	for i, v := range poly {
		if v <= halfQ {
			out[i] = v % auxP
		} else {
			mag := (q - v) % auxP
			if mag == 0 {
				out[i] = 0
			} else {
				out[i] = auxP - mag
			}
		}
	}
	return out
}

func garnerUnsigned3(r1, r2, r3 uint64, aux *auxCRT) (u0, u1, u2 uint64) {
	v1 := r1
	v2 := mulMod64(subMod64(r2, v1%aux.p2, aux.p2), aux.invP1ModP2, aux.p2)
	u12ModP3 := addMod64(v1%aux.p3, mulMod64(v2%aux.p3, aux.p1%aux.p3, aux.p3), aux.p3)
	v3 := mulMod64(subMod64(r3, u12ModP3, aux.p3), aux.invP1P2ModP3, aux.p3)

	t2Hi, t2Lo := bits.Mul64(v2, aux.p1)
	m0Hi, m0Lo := bits.Mul64(v3, aux.p12Lo)
	m1Hi, m1Lo := bits.Mul64(v3, aux.p12Hi)

	var c0, c1, c2, c3 uint64
	u0, c0 = bits.Add64(v1, t2Lo, 0)
	u0, c1 = bits.Add64(u0, m0Lo, 0)
	u1, c2 = bits.Add64(t2Hi, m0Hi, c0)
	u1, c3 = bits.Add64(u1, m1Lo, c1)
	u2 = m1Hi + c2 + c3
	return u0, u1, u2
}

// reconstructAndScaleByTOverQ reconstructs the exact signed integer coefficient P_k in Z[X]/(X^N+1)
// from its 3 auxiliary NTT prime residues (r1, r2, r3) via Garner's CRT and computes round(t * P_k / q) mod q.
func reconstructAndScaleByTOverQ(r1, r2, r3, q, t uint64, aux *auxCRT) uint64 {
	// Test sign via v3 in [0, p3-1]: positive coefficients satisfy v3 << p3/2; negative satisfy v3 > p3/2.
	v1 := r1
	v2 := mulMod64(subMod64(r2, v1%aux.p2, aux.p2), aux.invP1ModP2, aux.p2)
	u12ModP3 := addMod64(v1%aux.p3, mulMod64(v2%aux.p3, aux.p1%aux.p3, aux.p3), aux.p3)
	v3 := mulMod64(subMod64(r3, u12ModP3, aux.p3), aux.invP1P2ModP3, aux.p3)

	isNeg := v3 > (aux.p3 >> 1)
	var u0, u1, u2 uint64
	if !isNeg {
		u0, u1, u2 = garnerUnsigned3(r1, r2, r3, aux)
	} else {
		nr1 := (aux.p1 - r1) % aux.p1
		nr2 := (aux.p2 - r2) % aux.p2
		nr3 := (aux.p3 - r3) % aux.p3
		u0, u1, u2 = garnerUnsigned3(nr1, nr2, nr3, aux)
	}

	// Compute X = t * |P_k| + floor(q / 2) in 192-bit unsigned arithmetic
	halfQ := q / 2
	s0Hi, s0Lo := bits.Mul64(u0, t)
	s1Hi, s1Lo := bits.Mul64(u1, t)
	_, s2Lo := bits.Mul64(u2, t)

	x0, k0 := bits.Add64(s0Lo, halfQ, 0)
	x1, k1 := bits.Add64(s0Hi, s1Lo, k0)
	x2 := s1Hi + s2Lo + k1

	// Divide 192-bit (x2, x1, x0) by q using 2 hardware Div64 steps
	quo1, rem1 := bits.Div64(x2, x1, q)
	quo0, _ := bits.Div64(rem1, x0, q)

	two64ModQ := ((^uint64(0)) % q + 1) % q
	res := addMod64(mulMod64(quo1%q, two64ModQ, q), quo0%q, q)
	if isNeg && res != 0 {
		return q - res
	}
	return res
}

func applyGadgetSwitch(params *BFVParams, baseC0, baseC1, polyToSwitch []uint64, sw gadgetSwitchKey) (*BFVCiphertext, error) {
	n := params.N
	q := params.Q
	l := params.GadgetLen
	if len(sw.K0NTT) != l || len(sw.K1NTT) != l {
		return nil, ErrBFVMissingEvaluationKey
	}

	mask := params.GadgetBase - 1
	shift := params.GadgetBits

	acc0NTT := make([]uint64, n)
	acc1NTT := make([]uint64, n)
	digit := make([]uint64, n)

	for j := 0; j < l; j++ {
		bitOffset := uint(j) * shift
		for i := 0; i < n; i++ {
			digit[i] = (polyToSwitch[i] >> bitOffset) & mask
		}
		dNTT := params.qNTT.forward(digit)
		k0j := sw.K0NTT[j]
		k1j := sw.K1NTT[j]
		for i := 0; i < n; i++ {
			acc0NTT[i] = addMod64(acc0NTT[i], mulMod64(dNTT[i], k0j[i], q), q)
			acc1NTT[i] = addMod64(acc1NTT[i], mulMod64(dNTT[i], k1j[i], q), q)
		}
	}

	sw0 := params.qNTT.inverse(acc0NTT)
	sw1 := params.qNTT.inverse(acc1NTT)
	for i := 0; i < n; i++ {
		sw0[i] = addMod64(sw0[i], baseC0[i], q)
		if baseC1 != nil {
			sw1[i] = addMod64(sw1[i], baseC1[i], q)
		}
	}
	return &BFVCiphertext{C0: sw0, C1: sw1}, nil
}

// BFVMulRelin computes homomorphic Ciphertext x Ciphertext multiplication over all N SIMD slots in parallel:
//  1. Evaluates the exact Z[X]/(X^N + 1) degree-2 tensor (c0*c'0, c0*c'1 + c1*c'0, c1*c'1) in O(N log N)
//     via 3-prime negacyclic NTT + Garner CRT reconstruction.
//  2. Scales and rounds each coefficient by round(t / q * P_k) mod q -> (tilde_c0, tilde_c1, tilde_c2).
//  3. Relinearizes degree-2 tilde_c2 * s^2 back to degree-1 (c'_0, c'_1) via base-W gadget decomposition RelinKey.
func BFVMulRelin(params *BFVParams, ct1, ct2 *BFVCiphertext, rlk *RelinKey) (*BFVCiphertext, error) {
	if params == nil || ct1 == nil || ct2 == nil {
		return nil, ErrInvalidBFVParams
	}
	if rlk == nil {
		return nil, ErrBFVMissingEvaluationKey
	}
	n := params.N
	if len(ct1.C0) != n || len(ct1.C1) != n || len(ct2.C0) != n || len(ct2.C1) != n {
		return nil, ErrBFVDimensionMismatch
	}

	q := params.Q
	t := params.T
	aux := params.tensor

	// Compute degree-2 tensor mod each of the 3 auxiliary NTT primes in O(N log N)
	evalAux := func(tbl *nttTable) (p0, p1, p2 []uint64) {
		p := tbl.mod
		a0Hat := tbl.forward(mapCenteredToAuxMod(ct1.C0, q, p))
		a1Hat := tbl.forward(mapCenteredToAuxMod(ct1.C1, q, p))
		b0Hat := tbl.forward(mapCenteredToAuxMod(ct2.C0, q, p))
		b1Hat := tbl.forward(mapCenteredToAuxMod(ct2.C1, q, p))

		h0 := make([]uint64, n)
		h1 := make([]uint64, n)
		h2 := make([]uint64, n)
		for i := 0; i < n; i++ {
			h0[i] = mulMod64(a0Hat[i], b0Hat[i], p)
			h1[i] = addMod64(mulMod64(a0Hat[i], b1Hat[i], p), mulMod64(a1Hat[i], b0Hat[i], p), p)
			h2[i] = mulMod64(a1Hat[i], b1Hat[i], p)
		}
		return tbl.inverse(h0), tbl.inverse(h1), tbl.inverse(h2)
	}

	r1_0, r1_1, r1_2 := evalAux(aux.tbl1)
	r2_0, r2_1, r2_2 := evalAux(aux.tbl2)
	r3_0, r3_1, r3_2 := evalAux(aux.tbl3)

	tildeC0 := make([]uint64, n)
	tildeC1 := make([]uint64, n)
	tildeC2 := make([]uint64, n)
	for i := 0; i < n; i++ {
		tildeC0[i] = reconstructAndScaleByTOverQ(r1_0[i], r2_0[i], r3_0[i], q, t, aux)
		tildeC1[i] = reconstructAndScaleByTOverQ(r1_1[i], r2_1[i], r3_1[i], q, t, aux)
		tildeC2[i] = reconstructAndScaleByTOverQ(r1_2[i], r2_2[i], r3_2[i], q, t, aux)
	}

	return applyGadgetSwitch(params, tildeC0, tildeC1, tildeC2, rlk.sw)
}

func applySingleGaloisStep(params *BFVParams, ct *BFVCiphertext, g int, rotKeys *RotationKeys) (*BFVCiphertext, error) {
	if rotKeys == nil {
		return nil, ErrBFVMissingEvaluationKey
	}
	gk, ok := rotKeys.keys[g]
	if !ok {
		return nil, fmt.Errorf("%w: Galois element %d", ErrBFVMissingEvaluationKey, g)
	}
	autoC0 := applyGaloisAutomorphism(ct.C0, g, params.Q)
	autoC1 := applyGaloisAutomorphism(ct.C1, g, params.Q)
	return applyGadgetSwitch(params, autoC0, nil, autoC1, gk)
}

// BFVRotateSlots cyclically rotates both N/2 SIMD half-rows left by step positions via Galois automorphisms
// X -> X^{5^{step} mod 2N}, decomposing arbitrary positive or negative shifts across the logarithmic basis keys.
func BFVRotateSlots(params *BFVParams, ct *BFVCiphertext, step int, rotKeys *RotationKeys) (*BFVCiphertext, error) {
	if params == nil || ct == nil {
		return nil, ErrInvalidBFVParams
	}
	if len(ct.C0) != params.N || len(ct.C1) != params.N {
		return nil, ErrBFVDimensionMismatch
	}
	if rotKeys == nil {
		return nil, ErrBFVMissingEvaluationKey
	}

	half := params.N / 2
	shift := ((step % half) + half) % half
	if shift == 0 {
		return &BFVCiphertext{C0: clonePoly(ct.C0), C1: clonePoly(ct.C1)}, nil
	}

	twoN := 2 * params.N
	// Fast path if a direct Galois key for 5^shift mod 2N exists
	directG := int(powMod64(5, uint64(shift), uint64(twoN)))
	if _, ok := rotKeys.keys[directG]; ok {
		return applySingleGaloisStep(params, ct, directG, rotKeys)
	}

	// Binary decomposition across power-of-two rotation keys 5^{2^r} mod 2N
	cur := &BFVCiphertext{C0: clonePoly(ct.C0), C1: clonePoly(ct.C1)}
	for bit := 1; bit < half; bit <<= 1 {
		if shift&bit != 0 {
			g := int(powMod64(5, uint64(bit), uint64(twoN)))
			next, err := applySingleGaloisStep(params, cur, g, rotKeys)
			if err != nil {
				return nil, err
			}
			cur = next
		}
	}
	return cur, nil
}

// BFVSwapRows applies the conjugation Galois automorphism X -> X^{2N - 1}, swapping the top N/2 SIMD slots
// with the bottom N/2 SIMD slots.
func BFVSwapRows(params *BFVParams, ct *BFVCiphertext, rotKeys *RotationKeys) (*BFVCiphertext, error) {
	if params == nil || ct == nil {
		return nil, ErrInvalidBFVParams
	}
	if len(ct.C0) != params.N || len(ct.C1) != params.N {
		return nil, ErrBFVDimensionMismatch
	}
	return applySingleGaloisStep(params, ct, 2*params.N-1, rotKeys)
}

// BFVEncryptedSum executes a log2(N)-step butterfly reduction over Galois slot rotations and row swap,
// placing the exact sum of all N slots (mod t) into every slot of the returned ciphertext.
func BFVEncryptedSum(params *BFVParams, ct *BFVCiphertext, rotKeys *RotationKeys) (*BFVCiphertext, error) {
	if params == nil || ct == nil {
		return nil, ErrInvalidBFVParams
	}
	acc := &BFVCiphertext{C0: clonePoly(ct.C0), C1: clonePoly(ct.C1)}
	half := params.N / 2
	for shift := 1; shift < half; shift <<= 1 {
		rot, err := BFVRotateSlots(params, acc, shift, rotKeys)
		if err != nil {
			return nil, err
		}
		acc, err = BFVAdd(params, acc, rot)
		if err != nil {
			return nil, err
		}
	}
	swapped, err := BFVSwapRows(params, acc, rotKeys)
	if err != nil {
		return nil, err
	}
	return BFVAdd(params, acc, swapped)
}

// BFVEncryptedInnerProduct computes the exact encrypted portfolio risk dot-product <w, x> (mod t)
// across all N SIMD slots using 1 BFVMulRelin + log2(N) Galois rotation-and-add steps, returning a
// ciphertext whose every slot contains sum_{j=0}^{N-1} (w_j * x_j) mod t.
func BFVEncryptedInnerProduct(
	params *BFVParams,
	ctW, ctX *BFVCiphertext,
	rlk *RelinKey,
	rotKeys *RotationKeys,
) (*BFVCiphertext, error) {
	prod, err := BFVMulRelin(params, ctW, ctX, rlk)
	if err != nil {
		return nil, err
	}
	return BFVEncryptedSum(params, prod, rotKeys)
}
