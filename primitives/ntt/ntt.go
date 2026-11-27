// Package ntt implements exact Number-Theoretic Transforms (NTT) over prime finite fields F_p,
// 2-prime Garner Chinese Remainder Theorem (CRT) exact integer polynomial convolution,
// and psi-twisted / CRT negacyclic polynomial ring multiplication in R_q = Z_q[X]/(X^N + 1)
// (supporting FIPS 204 ML-DSA/Dilithium q=8380417, Falcon q=12289, and ML-KEM/Kyber q=3329).
package ntt

import (
	"errors"
	"fmt"
)

const (
	// Prime1 is 998244353 = 119 * 2^23 + 1 (primitive root g = 3).
	Prime1 int64 = 998244353
	// Prime2 is 1004535809 = 479 * 2^21 + 1 (primitive root g = 3).
	Prime2 int64 = 1004535809
	// DilithiumQ is the FIPS 204 ML-DSA prime modulus 8380417 = 1023 * 2^13 + 1 (primitive root g = 7).
	DilithiumQ int64 = 8380417
	// FalconQ is the Falcon / NewHope prime modulus 12289 = 3 * 2^12 + 1 (primitive root g = 11).
	FalconQ int64 = 12289
)

// ConvolutionRequest specifies two signed integer polynomials A(X), B(X) for exact convolution over Z[X].
type ConvolutionRequest struct {
	Name string  `json:"name,omitempty"`
	A    []int64 `json:"a"`
	B    []int64 `json:"b"`
}

// ConvolutionResult reports the exact integer product C(X) = A(X)*B(X), NTT size, and certificate checks.
type ConvolutionResult struct {
	Name                   string  `json:"name,omitempty"`
	TransformLength        int     `json:"transform_length"`
	Product                []int64 `json:"product"`
	ParsevalIdentityModP1  bool    `json:"parseval_identity_mod_p1"`
	InversionRoundTripOK   bool    `json:"inversion_round_trip_ok"`
	DirectConvolutionMatch bool    `json:"direct_convolution_match"`
	CertificateVerified    bool    `json:"certificate_verified"`
}

// NegacyclicRequest specifies two degree-<N polynomials in R_q = Z_q[X]/(X^N + 1).
type NegacyclicRequest struct {
	Name    string  `json:"name,omitempty"`
	N       int     `json:"n"`
	Modulus int64   `json:"modulus"`
	A       []int64 `json:"a"`
	B       []int64 `json:"b"`
}

// NegacyclicResult reports C(X) = A(X)*B(X) mod (X^N + 1, q), execution mode ("twisted-ntt" or "garner-crt-ntt"),
// and independent schoolbook negacyclic verification.
type NegacyclicResult struct {
	Name                string  `json:"name,omitempty"`
	N                   int     `json:"n"`
	Modulus             int64   `json:"modulus"`
	Mode                string  `json:"mode"`
	Product             []int64 `json:"product"`
	PsiRoot             int64   `json:"psi_root,omitempty"`
	CertificateVerified bool    `json:"certificate_verified"`
}

func modNorm(x, p int64) int64 {
	r := x % p
	if r < 0 {
		r += p
	}
	return r
}

func modAdd(a, b, p int64) int64 {
	s := a + b
	if s >= p {
		s -= p
	}
	return s
}

func modSub(a, b, p int64) int64 {
	d := a - b
	if d < 0 {
		d += p
	}
	return d
}

// modMul computes (a * b) mod p safely without int64 overflow for p < 3e9.
func modMul(a, b, p int64) int64 {
	return (modNorm(a, p) * modNorm(b, p)) % p
}

func modPow(base, exp, p int64) int64 {
	res := int64(1)
	b := modNorm(base, p)
	e := exp
	for e > 0 {
		if e&1 == 1 {
			res = (res * b) % p
		}
		b = (b * b) % p
		e >>= 1
	}
	return res
}

func modInv(a, p int64) (int64, error) {
	a = modNorm(a, p)
	if a == 0 {
		return 0, errors.New("ntt: modular inverse of zero")
	}
	// Extended Euclidean Algorithm (works for any coprime modulus, prime or not)
	t, newT := int64(0), int64(1)
	r, newR := p, a
	for newR != 0 {
		q := r / newR
		t, newT = newT, t-q*newT
		r, newR = newR, r-q*newR
	}
	if r != 1 {
		return 0, fmt.Errorf("ntt: %d is not invertible mod %d (gcd=%d)", a, p, r)
	}
	if t < 0 {
		t += p
	}
	return t, nil
}

func isPowerOfTwo(n int) bool {
	return n > 0 && (n&(n-1)) == 0
}

func nextPow2(n int) int {
	p := 1
	for p < n {
		p <<= 1
	}
	return p
}

// FindPrimitiveRoot discovers the smallest multiplicative generator g of (Z/pZ)^* for prime p.
func FindPrimitiveRoot(p int64) (int64, error) {
	if p == Prime1 || p == Prime2 {
		return 3, nil
	}
	if p == DilithiumQ {
		return 7, nil
	}
	if p == FalconQ {
		return 11, nil
	}
	if p < 3 {
		return 0, errors.New("ntt: prime modulus must be >= 3")
	}
	phi := p - 1
	var factors []int64
	rem := phi
	for d := int64(2); d*d <= rem; d++ {
		if rem%d == 0 {
			factors = append(factors, d)
			for rem%d == 0 {
				rem /= d
			}
		}
	}
	if rem > 1 {
		factors = append(factors, rem)
	}
	for g := int64(2); g < p; g++ {
		if modPow(g, phi, p) != 1 {
			return 0, fmt.Errorf("ntt: modulus %d is not prime", p)
		}
		ok := true
		for _, f := range factors {
			if modPow(g, phi/f, p) == 1 {
				ok = false
				break
			}
		}
		if ok {
			return g, nil
		}
	}
	return 0, fmt.Errorf("ntt: failed to find primitive root mod %d", p)
}

// NTTInPlace executes an iterative radix-2 Cooley-Tukey Number-Theoretic Transform (or inverse
// when invert == true) in-place over slice a of power-of-two length N, requiring N | (p - 1).
func NTTInPlace(a []int64, p, primitiveRoot int64, invert bool) error {
	n := len(a)
	if !isPowerOfTwo(n) {
		return fmt.Errorf("ntt: length %d must be a power of two", n)
	}
	if (p-1)%int64(n) != 0 {
		return fmt.Errorf("ntt: length %d does not divide p-1 (%d)", n, p-1)
	}
	for i := range a {
		a[i] = modNorm(a[i], p)
	}

	// Bit-reversal permutation
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}

	root := modPow(primitiveRoot, (p-1)/int64(n), p)
	if invert {
		invRoot, err := modInv(root, p)
		if err != nil {
			return err
		}
		root = invRoot
	}

	for length := 2; length <= n; length <<= 1 {
		wLen := modPow(root, int64(n/length), p)
		half := length >> 1
		for i := 0; i < n; i += length {
			w := int64(1)
			for j := 0; j < half; j++ {
				u := a[i+j]
				v := modMul(a[i+j+half], w, p)
				a[i+j] = modAdd(u, v, p)
				a[i+j+half] = modSub(u, v, p)
				w = modMul(w, wLen, p)
			}
		}
	}

	if invert {
		nInv, err := modInv(int64(n), p)
		if err != nil {
			return err
		}
		for i := range a {
			a[i] = modMul(a[i], nInv, p)
		}
	}
	return nil
}

func convolveModPrime(a, b []int64, n int, p, g int64) ([]int64, []int64, error) {
	fa := make([]int64, n)
	fb := make([]int64, n)
	for i, v := range a {
		fa[i] = modNorm(v, p)
	}
	for i, v := range b {
		fb[i] = modNorm(v, p)
	}
	if err := NTTInPlace(fa, p, g, false); err != nil {
		return nil, nil, err
	}
	specA := append([]int64(nil), fa...)
	if err := NTTInPlace(fb, p, g, false); err != nil {
		return nil, nil, err
	}
	fc := make([]int64, n)
	for i := 0; i < n; i++ {
		fc[i] = modMul(fa[i], fb[i], p)
	}
	if err := NTTInPlace(fc, p, g, true); err != nil {
		return nil, nil, err
	}
	return fc, specA, nil
}

// ConvolveExactCRT computes exact integer polynomial multiplication C(X) = A(X)*B(X) in Z[X]
// using dual radix-2 NTTs modulo Prime1 (998244353) and Prime2 (1004535809) combined via
// signed Garner mixed-radix Chinese Remainder reconstruction.
func ConvolveExactCRT(req ConvolutionRequest) (ConvolutionResult, error) {
	if len(req.A) == 0 || len(req.B) == 0 {
		return ConvolutionResult{}, errors.New("ntt: input polynomials A and B must be non-empty")
	}
	outLen := len(req.A) + len(req.B) - 1
	n := nextPow2(outLen)

	c1, specA1, err := convolveModPrime(req.A, req.B, n, Prime1, 3)
	if err != nil {
		return ConvolutionResult{}, err
	}
	c2, _, err := convolveModPrime(req.A, req.B, n, Prime2, 3)
	if err != nil {
		return ConvolutionResult{}, err
	}

	// Verify round-trip INTT(NTT(A)) == A mod Prime1 and finite-field Parseval/Plancherel identity:
	// sum_{t=0}^{N-1} a[t]^2 == (1/N) * sum_{k=0}^{N-1} A_hat[k] * A_hat[(-k) mod N]  (mod Prime1)
	roundTripBuf := append([]int64(nil), specA1...)
	_ = NTTInPlace(roundTripBuf, Prime1, 3, true)
	roundTripOK := true
	timeEnergy := int64(0)
	for i := 0; i < n; i++ {
		want := int64(0)
		if i < len(req.A) {
			want = modNorm(req.A[i], Prime1)
		}
		if roundTripBuf[i] != want {
			roundTripOK = false
		}
		timeEnergy = modAdd(timeEnergy, modMul(want, want, Prime1), Prime1)
	}
	freqEnergy := int64(0)
	for k := 0; k < n; k++ {
		negK := (n - k) & (n - 1)
		freqEnergy = modAdd(freqEnergy, modMul(specA1[k], specA1[negK], Prime1), Prime1)
	}
	nInv1, _ := modInv(int64(n), Prime1)
	freqEnergy = modMul(freqEnergy, nInv1, Prime1)
	parsevalOK := timeEnergy == freqEnergy

	// Garner mixed-radix CRT:
	// x = r1 + Prime1 * ((r2 - r1) * Prime1^{-1} mod Prime2), centered into (-M/2, M/2]
	p1InvModP2, err := modInv(Prime1, Prime2)
	if err != nil {
		return ConvolutionResult{}, err
	}
	bigM := Prime1 * Prime2 // ~1.00277e18, fits comfortably in signed int64 (max 9.22337e18)
	halfM := bigM / 2

	prod := make([]int64, outLen)
	for i := 0; i < outLen; i++ {
		r1 := c1[i]
		r2 := c2[i]
		k := modMul(modSub(r2, r1%Prime2, Prime2), p1InvModP2, Prime2)
		val := r1 + Prime1*k
		if val > halfM {
			val -= bigM
		}
		prod[i] = val
	}

	// Independent exact schoolbook verification
	directOK := true
	for i := range prod {
		acc := int64(0)
		jMin := 0
		if i-(len(req.B)-1) > jMin {
			jMin = i - (len(req.B) - 1)
		}
		jMax := len(req.A) - 1
		if i < jMax {
			jMax = i
		}
		for j := jMin; j <= jMax; j++ {
			acc += req.A[j] * req.B[i-j]
		}
		if acc != prod[i] {
			directOK = false
			break
		}
	}

	return ConvolutionResult{
		Name:                   req.Name,
		TransformLength:        n,
		Product:                prod,
		ParsevalIdentityModP1:  parsevalOK,
		InversionRoundTripOK:   roundTripOK,
		DirectConvolutionMatch: directOK,
		CertificateVerified:    parsevalOK && roundTripOK && directOK,
	}, nil
}

// MultiplyNegacyclic computes C(X) = A(X)*B(X) mod (X^N + 1, q) in R_q = Z_q[X]/(X^N + 1).
// When q is prime and 2N | (q - 1) (e.g. Dilithium q=8380417 or Falcon q=12289), it executes
// a native single-modulus psi-twisted NTT of length N; otherwise (e.g. Kyber q=3329, N=256)
// it uses exact 2-prime Garner CRT convolution followed by exact negacyclic reduction.
func MultiplyNegacyclic(req NegacyclicRequest) (NegacyclicResult, error) {
	n := req.N
	q := req.Modulus
	if !isPowerOfTwo(n) {
		return NegacyclicResult{}, fmt.Errorf("ntt: ring degree N=%d must be a power of two", n)
	}
	if q <= 1 {
		return NegacyclicResult{}, errors.New("ntt: modulus q must be >= 2")
	}
	if len(req.A) != n || len(req.B) != n {
		return NegacyclicResult{}, fmt.Errorf("ntt: A and B must both have length N=%d", n)
	}

	var prod []int64
	mode := "garner-crt-ntt"
	psiRoot := int64(0)

	if q < 3_000_000_000 && (q-1)%int64(2*n) == 0 {
		if g, gErr := FindPrimitiveRoot(q); gErr == nil {
			// Native psi-twisted negacyclic NTT: psi^(2N) = 1 mod q, psi^N = -1 mod q
			psi := modPow(g, (q-1)/int64(2*n), q)
			psiInv, _ := modInv(psi, q)
			fa := make([]int64, n)
			fb := make([]int64, n)
			psiPow := int64(1)
			for i := 0; i < n; i++ {
				fa[i] = modMul(modNorm(req.A[i], q), psiPow, q)
				fb[i] = modMul(modNorm(req.B[i], q), psiPow, q)
				psiPow = modMul(psiPow, psi, q)
			}
			if err := NTTInPlace(fa, q, g, false); err == nil {
				if err := NTTInPlace(fb, q, g, false); err == nil {
					fc := make([]int64, n)
					for i := 0; i < n; i++ {
						fc[i] = modMul(fa[i], fb[i], q)
					}
					if err := NTTInPlace(fc, q, g, true); err == nil {
						prod = make([]int64, n)
						psiInvPow := int64(1)
						for i := 0; i < n; i++ {
							prod[i] = modMul(fc[i], psiInvPow, q)
							psiInvPow = modMul(psiInvPow, psiInv, q)
						}
						mode = "twisted-ntt"
						psiRoot = psi
					}
				}
			}
		}
	}

	if prod == nil {
		// Fallback to exact 2-prime Garner CRT linear convolution + (X^N + 1) wraparound
		aNorm := make([]int64, n)
		bNorm := make([]int64, n)
		for i := 0; i < n; i++ {
			aNorm[i] = modNorm(req.A[i], q)
			bNorm[i] = modNorm(req.B[i], q)
		}
		conv, err := ConvolveExactCRT(ConvolutionRequest{A: aNorm, B: bNorm})
		if err != nil {
			return NegacyclicResult{}, err
		}
		prod = make([]int64, n)
		for i, v := range conv.Product {
			if i < n {
				prod[i] = modNorm(prod[i]+v, q)
			} else {
				prod[i-n] = modNorm(prod[i-n]-v, q)
			}
		}
	}

	// Independent schoolbook negacyclic certificate check
	certOK := true
	for i := 0; i < n; i++ {
		acc := int64(0)
		for j := 0; j < n; j++ {
			term := modMul(req.A[j], req.B[(i-j+n)&(n-1)], q)
			if i >= j {
				acc = modAdd(acc, term, q)
			} else {
				acc = modSub(acc, term, q)
			}
		}
		if acc != prod[i] {
			certOK = false
			break
		}
	}

	return NegacyclicResult{
		Name:                req.Name,
		N:                   n,
		Modulus:             q,
		Mode:                mode,
		Product:             prod,
		PsiRoot:             psiRoot,
		CertificateVerified: certOK,
	}, nil
}

// BuildDilithiumNegacyclic256Benchmark constructs a degree-256 polynomial multiplication
// benchmark in the FIPS 204 ML-DSA (Dilithium) cyclotomic ring Z_8380417[X]/(X^256 + 1).
func BuildDilithiumNegacyclic256Benchmark() NegacyclicRequest {
	const n = 256
	a := make([]int64, n)
	b := make([]int64, n)
	for i := 0; i < n; i++ {
		a[i] = int64((i*73129 + 19457) % int(DilithiumQ))
		// Small eta-bounded secret/error style coefficients in [-2, 2]
		b[i] = int64((i*17+5)%5 - 2)
	}
	return NegacyclicRequest{
		Name:    "fips204-dilithium-r8380417-n256",
		N:       n,
		Modulus: DilithiumQ,
		A:       a,
		B:       b,
	}
}

// BuildExactLargeIntegerPolynomialCRTBenchmark constructs a signed polynomial convolution
// whose unreduced coefficients exceed 2^38 (requiring 2-prime Garner CRT beyond any 32-bit prime).
func BuildExactLargeIntegerPolynomialCRTBenchmark() ConvolutionRequest {
	a := make([]int64, 32)
	b := make([]int64, 32)
	for i := 0; i < 32; i++ {
		sign := int64(1)
		if i%3 == 1 {
			sign = -1
		}
		a[i] = sign * (100_000_000 + int64(i)*7_654_321)
		b[i] = 120_000_000 - int64(i)*3_333_333
	}
	return ConvolutionRequest{
		Name: "garner-2prime-crt-64bit-exact-poly",
		A:    a,
		B:    b,
	}
}
