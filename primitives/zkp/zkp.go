package zkp

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

const (
	// PrimeP is the Mersenne prime 2^31 - 1 (2147483647) used for exact 64-bit overflow-free field arithmetic.
	PrimeP uint64 = 2147483647
)

var (
	ErrWitnessUnsatisfied = errors.New("zkp: R1CS constraint unsatisfied by witness")
	ErrQAPNotDivisible    = errors.New("zkp: QAP polynomial A(X)*B(X)-C(X) is not divisible by vanishing polynomial Z(X)")
	ErrInvalidProof       = errors.New("zkp: succinct QAP proof verification failed")
)

// FieldAdd computes (a + b) mod PrimeP.
func FieldAdd(a, b uint64) uint64 {
	return (a%PrimeP + b%PrimeP) % PrimeP
}

// FieldSub computes (a - b) mod PrimeP.
func FieldSub(a, b uint64) uint64 {
	a %= PrimeP
	b %= PrimeP
	if a >= b {
		return a - b
	}
	return PrimeP - (b - a)
}

// FieldMul computes (a * b) mod PrimeP.
func FieldMul(a, b uint64) uint64 {
	return ((a % PrimeP) * (b % PrimeP)) % PrimeP
}

// FieldPow computes base^exp mod PrimeP.
func FieldPow(base, exp uint64) uint64 {
	res := uint64(1)
	b := base % PrimeP
	e := exp
	for e > 0 {
		if e&1 == 1 {
			res = FieldMul(res, b)
		}
		b = FieldMul(b, b)
		e >>= 1
	}
	return res
}

// FieldInv computes the multiplicative inverse a^(PrimeP-2) mod PrimeP via Fermat's Little Theorem.
func FieldInv(a uint64) uint64 {
	return FieldPow(a, PrimeP-2)
}

// Poly represents a univariate polynomial in F_p[X] with coefficients in ascending degree order.
type Poly []uint64

func trimPoly(p Poly) Poly {
	i := len(p) - 1
	for i > 0 && p[i]%PrimeP == 0 {
		i--
	}
	if len(p) == 0 {
		return Poly{0}
	}
	out := make(Poly, i+1)
	for j := 0; j <= i; j++ {
		out[j] = p[j] % PrimeP
	}
	return out
}

// PolyEval evaluates p(x) mod PrimeP using Horner's method.
func PolyEval(p Poly, x uint64) uint64 {
	res := uint64(0)
	for i := len(p) - 1; i >= 0; i-- {
		res = FieldAdd(FieldMul(res, x), p[i])
	}
	return res
}

// PolyAdd computes p + q in F_p[X].
func PolyAdd(p, q Poly) Poly {
	n := len(p)
	if len(q) > n {
		n = len(q)
	}
	out := make(Poly, n)
	for i := 0; i < n; i++ {
		var a, b uint64
		if i < len(p) {
			a = p[i]
		}
		if i < len(q) {
			b = q[i]
		}
		out[i] = FieldAdd(a, b)
	}
	return trimPoly(out)
}

// PolySub computes p - q in F_p[X].
func PolySub(p, q Poly) Poly {
	n := len(p)
	if len(q) > n {
		n = len(q)
	}
	out := make(Poly, n)
	for i := 0; i < n; i++ {
		var a, b uint64
		if i < len(p) {
			a = p[i]
		}
		if i < len(q) {
			b = q[i]
		}
		out[i] = FieldSub(a, b)
	}
	return trimPoly(out)
}

// PolyMul computes p * q in F_p[X].
func PolyMul(p, q Poly) Poly {
	if len(p) == 0 || len(q) == 0 {
		return Poly{0}
	}
	out := make(Poly, len(p)+len(q)-1)
	for i, a := range p {
		for j, b := range q {
			out[i+j] = FieldAdd(out[i+j], FieldMul(a, b))
		}
	}
	return trimPoly(out)
}

// PolyDiv performs Euclidean polynomial division num / den in F_p[X], returning (quotient, remainder).
func PolyDiv(num, den Poly) (Poly, Poly) {
	rem := trimPoly(num)
	den = trimPoly(den)
	degDen := len(den) - 1
	if len(rem)-1 < degDen || (degDen == 0 && den[0] == 0) {
		return Poly{0}, rem
	}
	quot := make(Poly, len(rem)-degDen)
	invLead := FieldInv(den[degDen])

	for len(rem)-1 >= degDen && !(len(rem) == 1 && rem[0] == 0) {
		degDiff := (len(rem) - 1) - degDen
		coeff := FieldMul(rem[len(rem)-1], invLead)
		quot[degDiff] = coeff

		term := make(Poly, degDiff+1)
		term[degDiff] = coeff
		rem = PolySub(rem, PolyMul(term, den))
		if degDiff == 0 {
			break
		}
	}
	return trimPoly(quot), trimPoly(rem)
}

// InterpolateLagrange interpolates the unique polynomial of degree < len(ys) passing through (1, ys[0]), (2, ys[1]), ..., (m, ys[m-1]).
func InterpolateLagrange(ys []uint64) Poly {
	m := len(ys)
	res := Poly{0}
	for i := 0; i < m; i++ {
		xi := uint64(i + 1)
		num := Poly{1}
		den := uint64(1)
		for j := 0; j < m; j++ {
			if i == j {
				continue
			}
			xj := uint64(j + 1)
			// Multiply by (X - xj)
			num = PolyMul(num, Poly{FieldSub(0, xj), 1})
			den = FieldMul(den, FieldSub(xi, xj))
		}
		scale := FieldMul(ys[i]%PrimeP, FieldInv(den))
		res = PolyAdd(res, PolyMul(num, Poly{scale}))
	}
	return res
}

// R1CSConstraint represents one Rank-1 Constraint (A . w) * (B . w) = (C . w) mod PrimeP.
type R1CSConstraint struct {
	A map[int]uint64 `json:"a"`
	B map[int]uint64 `json:"b"`
	C map[int]uint64 `json:"c"`
}

// Circuit compiles arithmetic constraints into an R1CS and QAP.
type Circuit struct {
	NumWires    int              `json:"num_wires"`
	PublicWires []int            `json:"public_wires"`
	Constraints []R1CSConstraint `json:"constraints"`
}

// NewCircuit creates an arithmetic circuit where Wire 0 is the constant 1.
func NewCircuit() *Circuit {
	return &Circuit{
		NumWires: 1, // Wire 0 = 1
	}
}

// AllocPublic allocates a public input/output wire index.
func (c *Circuit) AllocPublic() int {
	id := c.NumWires
	c.NumWires++
	c.PublicWires = append(c.PublicWires, id)
	return id
}

// AllocSecret allocates a private witness wire index.
func (c *Circuit) AllocSecret() int {
	id := c.NumWires
	c.NumWires++
	return id
}

// AddConstraint appends a Rank-1 constraint (a . w) * (b . w) = (c . w).
func (c *Circuit) AddConstraint(a, b, out map[int]uint64) {
	c.Constraints = append(c.Constraints, R1CSConstraint{A: a, B: b, C: out})
}

func evalLinearComb(lc map[int]uint64, witness []uint64) uint64 {
	sum := uint64(0)
	for wireIdx, coeff := range lc {
		if wireIdx < len(witness) {
			sum = FieldAdd(sum, FieldMul(coeff, witness[wireIdx]))
		}
	}
	return sum
}

// CheckWitness verifies that witness satisfies every R1CS constraint in the circuit.
func (c *Circuit) CheckWitness(witness []uint64) error {
	if len(witness) < c.NumWires || witness[0] != 1 {
		return ErrWitnessUnsatisfied
	}
	for _, con := range c.Constraints {
		av := evalLinearComb(con.A, witness)
		bv := evalLinearComb(con.B, witness)
		cv := evalLinearComb(con.C, witness)
		if FieldMul(av, bv) != cv {
			return ErrWitnessUnsatisfied
		}
	}
	return nil
}

// Proof is a succinct non-interactive QAP divisibility proof.
type Proof struct {
	Tau         uint64   `json:"tau"`
	ATau        uint64   `json:"a_tau"`
	BTau        uint64   `json:"b_tau"`
	CTau        uint64   `json:"c_tau"`
	HTau        uint64   `json:"h_tau"`
	Commitment  [32]byte `json:"commitment"`
	PublicInput []uint64 `json:"public_input"`
}

func vanishingPoly(m int) Poly {
	z := Poly{1}
	for r := 1; r <= m; r++ {
		z = PolyMul(z, Poly{FieldSub(0, uint64(r)), 1})
	}
	return z
}

func deriveChallengeTau(pubInputs []uint64, numConstraints int) ([32]byte, uint64) {
	h := sha256.New()
	h.Write([]byte("rawgo-zkp-qap-fiat-shamir-v1"))
	var b [8]byte
	for _, p := range pubInputs {
		binary.LittleEndian.PutUint64(b[:], p)
		h.Write(b[:])
	}
	binary.LittleEndian.PutUint64(b[:], uint64(numConstraints))
	h.Write(b[:])
	var comm [32]byte
	copy(comm[:], h.Sum(nil))
	tau := (binary.LittleEndian.Uint64(comm[:8]) % (PrimeP - uint64(numConstraints) - 10)) + uint64(numConstraints) + 5
	return comm, tau
}

// Prove reduces the R1CS + witness into a Quadratic Arithmetic Program (QAP), computes H(X) = (A(X)B(X)-C(X))/Z(X),
// and evaluates the succinct Fiat-Shamir proof at challenge point tau.
func (c *Circuit) Prove(witness []uint64) (Proof, error) {
	if err := c.CheckWitness(witness); err != nil {
		return Proof{}, err
	}
	m := len(c.Constraints)
	aVals := make([]uint64, m)
	bVals := make([]uint64, m)
	cVals := make([]uint64, m)
	for i, con := range c.Constraints {
		aVals[i] = evalLinearComb(con.A, witness)
		bVals[i] = evalLinearComb(con.B, witness)
		cVals[i] = evalLinearComb(con.C, witness)
	}

	polyA := InterpolateLagrange(aVals)
	polyB := InterpolateLagrange(bVals)
	polyC := InterpolateLagrange(cVals)
	polyZ := vanishingPoly(m)

	lhs := PolySub(PolyMul(polyA, polyB), polyC)
	polyH, rem := PolyDiv(lhs, polyZ)
	if len(rem) != 1 || rem[0] != 0 {
		return Proof{}, ErrQAPNotDivisible
	}

	pubInputs := make([]uint64, len(c.PublicWires))
	for i, wIdx := range c.PublicWires {
		pubInputs[i] = witness[wIdx] % PrimeP
	}
	comm, tau := deriveChallengeTau(pubInputs, m)

	return Proof{
		Tau:         tau,
		ATau:        PolyEval(polyA, tau),
		BTau:        PolyEval(polyB, tau),
		CTau:        PolyEval(polyC, tau),
		HTau:        PolyEval(polyH, tau),
		Commitment:  comm,
		PublicInput: pubInputs,
	}, nil
}

// Verify checks a succinct QAP Proof in O(1) field multiplications by verifying the transcript challenge
// and the QAP polynomial identity A(tau)*B(tau) - C(tau) == H(tau)*Z(tau) (mod PrimeP).
func (c *Circuit) Verify(proof Proof) error {
	m := len(c.Constraints)
	expectedComm, expectedTau := deriveChallengeTau(proof.PublicInput, m)
	if proof.Commitment != expectedComm || proof.Tau != expectedTau {
		return ErrInvalidProof
	}
	polyZ := vanishingPoly(m)
	zTau := PolyEval(polyZ, proof.Tau)

	lhs := FieldSub(FieldMul(proof.ATau, proof.BTau), proof.CTau)
	rhs := FieldMul(proof.HTau, zTau)
	if lhs != rhs {
		return ErrInvalidProof
	}
	return nil
}
