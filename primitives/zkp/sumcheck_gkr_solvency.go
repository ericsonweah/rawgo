package zkp

import (
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"sync"
)

var (
	ErrInvalidMultilinearDim = errors.New("zkp: multilinear table length must equal 2^numVars")
	ErrInvalidSumcheckProof  = errors.New("zkp: LFKN sumcheck proof verification failed")
	ErrInvalidGKRCircuit     = errors.New("zkp: invalid GKR layered circuit specification")
	ErrInvalidGKRProof       = errors.New("zkp: GKR layered circuit proof verification failed")
	ErrGeneratorInvalid      = errors.New("zkp: Pedersen curve generators failed independence verification")
	ErrInvalidCurvePoint     = errors.New("zkp: elliptic curve point is not on P-256")
	ErrRangeOutOfBounds      = errors.New("zkp: secret value outside [0, 2^n) range")
	ErrInvalidRangeProof     = errors.New("zkp: Pedersen bit-range proof verification failed")
	ErrInsolventReserves     = errors.New("zkp: reserve assets minus liabilities below required minimum buffer")
	ErrInvalidSolvencyProof  = errors.New("zkp: confidential solvency proof verification failed")
	ErrInvalidLiabilityLeaf  = errors.New("zkp: customer liability inclusion opening failed verification")
)

// =============================================================================
// 1. 127-Bit Mersenne Prime Field F_{2^127 - 1} via math/big
// =============================================================================

var (
	mersenne127Once sync.Once
	mersenne127Val  *big.Int
	bigZero         = big.NewInt(0)
	bigOne          = big.NewInt(1)
)

func m127() *big.Int {
	mersenne127Once.Do(func() {
		// M_127 = 2^127 - 1 = 170141183460469231731687303715884105727 (prime)
		p := new(big.Int).Lsh(big.NewInt(1), 127)
		p.Sub(p, big.NewInt(1))
		mersenne127Val = p
	})
	return mersenne127Val
}

// Mersenne127Modulus returns a fresh copy of the 127-bit Mersenne prime p = 2^127 - 1.
func Mersenne127Modulus() *big.Int {
	return new(big.Int).Set(m127())
}

// F127Mod reduces a into the canonical representative [0, 2^127 - 1).
func F127Mod(a *big.Int) *big.Int {
	if a == nil {
		return new(big.Int)
	}
	p := m127()
	if a.Sign() >= 0 && a.Cmp(p) < 0 {
		return new(big.Int).Set(a)
	}
	return new(big.Int).Mod(a, p)
}

// F127FromInt64 lifts a signed int64 into F_{2^127 - 1}.
func F127FromInt64(v int64) *big.Int {
	return F127Mod(big.NewInt(v))
}

// F127FromUint64 lifts an unsigned uint64 into F_{2^127 - 1}.
func F127FromUint64(v uint64) *big.Int {
	return F127Mod(new(big.Int).SetUint64(v))
}

// F127Add computes (a + b) mod (2^127 - 1).
func F127Add(a, b *big.Int) *big.Int {
	p := m127()
	z := new(big.Int).Add(F127Mod(a), F127Mod(b))
	if z.Cmp(p) >= 0 {
		z.Sub(z, p)
	}
	return z
}

// F127Sub computes (a - b) mod (2^127 - 1).
func F127Sub(a, b *big.Int) *big.Int {
	p := m127()
	z := new(big.Int).Sub(F127Mod(a), F127Mod(b))
	if z.Sign() < 0 {
		z.Add(z, p)
	}
	return z
}

// F127Neg computes (-a) mod (2^127 - 1).
func F127Neg(a *big.Int) *big.Int {
	am := F127Mod(a)
	if am.Sign() == 0 {
		return am
	}
	return new(big.Int).Sub(m127(), am)
}

// F127Mul computes (a * b) mod (2^127 - 1) using fast Mersenne folding (z & M_127) + (z >> 127).
func F127Mul(a, b *big.Int) *big.Int {
	p := m127()
	am := a
	if am.Sign() < 0 || am.Cmp(p) >= 0 {
		am = new(big.Int).Mod(am, p)
	}
	bm := b
	if bm.Sign() < 0 || bm.Cmp(p) >= 0 {
		bm = new(big.Int).Mod(bm, p)
	}
	prod := new(big.Int).Mul(am, bm)
	if prod.Cmp(p) < 0 {
		return prod
	}
	return reduceMersenne127NonNeg(prod)
}

func reduceMersenne127NonNeg(z *big.Int) *big.Int {
	p := m127()
	for z.BitLen() > 127 {
		hi := new(big.Int).Rsh(z, 127)
		lo := z.And(z, p)
		z = lo.Add(lo, hi)
	}
	if z.Cmp(p) >= 0 {
		z.Sub(z, p)
	}
	return z
}

// F127Pow computes base^exp mod (2^127 - 1).
func F127Pow(base, exp *big.Int) *big.Int {
	return new(big.Int).Exp(F127Mod(base), exp, m127())
}

// F127Inv computes the multiplicative inverse a^{-1} mod (2^127 - 1).
func F127Inv(a *big.Int) *big.Int {
	inv := new(big.Int).ModInverse(F127Mod(a), m127())
	if inv == nil {
		return new(big.Int)
	}
	return inv
}

// F127Equal reports whether a == b in F_{2^127 - 1}.
func F127Equal(a, b *big.Int) bool {
	return F127Mod(a).Cmp(F127Mod(b)) == 0
}

// F127PolyEval evaluates a univariate polynomial coeffs[0] + coeffs[1]*x + ... at x in F_{2^127 - 1}.
func F127PolyEval(coeffs []*big.Int, x *big.Int) *big.Int {
	res := new(big.Int)
	xm := F127Mod(x)
	for i := len(coeffs) - 1; i >= 0; i-- {
		res = F127Add(F127Mul(res, xm), coeffs[i])
	}
	return res
}

// F127InterpolateUnivariate computes the unique polynomial of degree < len(ys) in F_{2^127-1}[X]
// passing through (0, ys[0]), (1, ys[1]), ..., (d, ys[d]).
func F127InterpolateUnivariate(ys []*big.Int) []*big.Int {
	m := len(ys)
	if m == 0 {
		return []*big.Int{new(big.Int)}
	}
	res := make([]*big.Int, m)
	for i := range res {
		res[i] = new(big.Int)
	}

	for i := 0; i < m; i++ {
		yi := F127Mod(ys[i])
		if yi.Sign() == 0 {
			continue
		}
		xi := F127FromInt64(int64(i))
		num := []*big.Int{ big.NewInt(1) }
		den := big.NewInt(1)
		for j := 0; j < m; j++ {
			if i == j {
				continue
			}
			xj := F127FromInt64(int64(j))
			// Multiply num by (X - xj)
			negXj := F127Neg(xj)
			nextNum := make([]*big.Int, len(num)+1)
			for k := range nextNum {
				nextNum[k] = new(big.Int)
			}
			for k, c := range num {
				nextNum[k] = F127Add(nextNum[k], F127Mul(c, negXj))
				nextNum[k+1] = F127Add(nextNum[k+1], c)
			}
			num = nextNum
			den = F127Mul(den, F127Sub(xi, xj))
		}
		scale := F127Mul(yi, F127Inv(den))
		for k, c := range num {
			res[k] = F127Add(res[k], F127Mul(c, scale))
		}
	}
	return res
}

// =============================================================================
// 2. Multilinear Extensions & Non-Interactive LFKN Sumcheck over F_{2^127 - 1}
// =============================================================================

// EqMultilinear evaluates the multilinear equality predicate ~eq(r, b) = prod_i (r_i*b_i + (1-r_i)*(1-b_i))
// in F_{2^127 - 1}.
func EqMultilinear(r, b []*big.Int) *big.Int {
	acc := big.NewInt(1)
	for i := 0; i < len(r) && i < len(b); i++ {
		ri := F127Mod(r[i])
		bi := F127Mod(b[i])
		oneMinusR := F127Sub(bigOne, ri)
		oneMinusB := F127Sub(bigOne, bi)
		term := F127Add(F127Mul(ri, bi), F127Mul(oneMinusR, oneMinusB))
		acc = F127Mul(acc, term)
	}
	return acc
}

// eqBooleanIndex evaluates ~eq(r, bits(idx)) where idx in [0, 2^v) is unpacked MSB-first.
func eqBooleanIndex(r []*big.Int, idx int) *big.Int {
	v := len(r)
	acc := big.NewInt(1)
	for bit := 0; bit < v; bit++ {
		ri := r[bit]
		b := (idx >> (v - 1 - bit)) & 1
		if b == 1 {
			acc = F127Mul(acc, ri)
		} else {
			acc = F127Mul(acc, F127Sub(bigOne, ri))
		}
	}
	return acc
}

// buildEqTable computes [~eq(r, 0), ~eq(r, 1), ..., ~eq(r, 2^v - 1)] in O(2^v) field multiplications
// using MSB-first indexing (index = b_0*2^{v-1} + ... + b_{v-1}).
func buildEqTable(r []*big.Int) []*big.Int {
	table := []*big.Int{big.NewInt(1)}
	for _, riRaw := range r {
		ri := F127Mod(riRaw)
		oneMinusR := F127Sub(bigOne, ri)
		next := make([]*big.Int, len(table)*2)
		for j, prev := range table {
			next[2*j] = F127Mul(prev, oneMinusR)
			next[2*j+1] = F127Mul(prev, ri)
		}
		table = next
	}
	return table
}

// EvalMultilinear evaluates the unique multilinear extension ~f(point) of the hypercube truth table
// evals (length 2^v, indexed MSB-first where index = b_0*2^{v-1} + ... + b_{v-1}) at point in F_{2^127 - 1}^v.
func EvalMultilinear(evals []*big.Int, point []*big.Int) (*big.Int, error) {
	v := len(point)
	if v > 30 || len(evals) != (1<<v) {
		return nil, ErrInvalidMultilinearDim
	}
	cur := make([]*big.Int, len(evals))
	for i, val := range evals {
		cur[i] = F127Mod(val)
	}
	for round := 0; round < v; round++ {
		r := F127Mod(point[round])
		half := len(cur) / 2
		next := make([]*big.Int, half)
		for j := 0; j < half; j++ {
			// (1 - r)*cur[j] + r*cur[half+j] = cur[j] + r*(cur[half+j] - cur[j])
			diff := F127Sub(cur[half+j], cur[j])
			next[j] = F127Add(cur[j], F127Mul(r, diff))
		}
		cur = next
	}
	return cur[0], nil
}

// fsTranscript implements a domain-separated SHA-256 Fiat-Shamir sponge over F_{2^127 - 1}.
type fsTranscript struct {
	state [32]byte
}

func newFSTranscript(domain string, label string) *fsTranscript {
	h := sha256.New()
	h.Write([]byte(domain))
	h.Write([]byte{0})
	h.Write([]byte(label))
	var st [32]byte
	copy(st[:], h.Sum(nil))
	return &fsTranscript{state: st}
}

func (t *fsTranscript) absorbBytes(tag string, data []byte) {
	h := sha256.New()
	h.Write(t.state[:])
	h.Write([]byte(tag))
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(data)))
	h.Write(lenBuf[:])
	h.Write(data)
	copy(t.state[:], h.Sum(nil))
}

func (t *fsTranscript) absorbUint64(tag string, v uint64) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	t.absorbBytes(tag, b[:])
}

func (t *fsTranscript) absorbF127(tag string, x *big.Int) {
	xm := F127Mod(x)
	var buf [16]byte
	xm.FillBytes(buf[:])
	t.absorbBytes(tag, buf[:])
}

func (t *fsTranscript) squeezeF127(tag string) *big.Int {
	h := sha256.New()
	h.Write(t.state[:])
	h.Write([]byte("squeeze:"))
	h.Write([]byte(tag))
	digest := h.Sum(nil)
	copy(t.state[:], digest)

	// Extract 256 bits and reduce modulo M_127 (statistical bias < 2^-127).
	raw := new(big.Int).SetBytes(digest)
	return F127Mod(raw)
}

// SumcheckOracle represents a v-variate polynomial g(X_1, ..., X_v) over F_{2^127 - 1}
// with individual degree <= MaxDegree() in each variable.
type SumcheckOracle interface {
	NumVars() int
	MaxDegree() int
	Eval(point []*big.Int) (*big.Int, error)
}

type productMLEOracle struct {
	numVars int
	factors [][]*big.Int
}

// NewMultilinearSumcheck wraps a single multilinear truth table (length 2^v) for LFKN Sumcheck.
func NewMultilinearSumcheck(evals []*big.Int) (SumcheckOracle, error) {
	return NewProductMultilinearSumcheck(evals)
}

// NewProductMultilinearSumcheck wraps a product g(x) = prod_k ~f_k(x) of d multilinear extensions
// (individual degree d in each variable) over {0,1}^v.
func NewProductMultilinearSumcheck(factors ...[]*big.Int) (SumcheckOracle, error) {
	if len(factors) == 0 || len(factors[0]) == 0 {
		return nil, ErrInvalidMultilinearDim
	}
	n := len(factors[0])
	if n&(n-1) != 0 {
		return nil, ErrInvalidMultilinearDim
	}
	v := 0
	for (1 << v) < n {
		v++
	}
	copied := make([][]*big.Int, len(factors))
	for fi, f := range factors {
		if len(f) != n {
			return nil, ErrInvalidMultilinearDim
		}
		cp := make([]*big.Int, n)
		for i, val := range f {
			cp[i] = F127Mod(val)
		}
		copied[fi] = cp
	}
	return &productMLEOracle{numVars: v, factors: copied}, nil
}

func (p *productMLEOracle) NumVars() int   { return p.numVars }
func (p *productMLEOracle) MaxDegree() int { return len(p.factors) }

func (p *productMLEOracle) Eval(point []*big.Int) (*big.Int, error) {
	if len(point) != p.numVars {
		return nil, ErrInvalidMultilinearDim
	}
	acc := big.NewInt(1)
	for _, f := range p.factors {
		val, err := EvalMultilinear(f, point)
		if err != nil {
			return nil, err
		}
		acc = F127Mul(acc, val)
	}
	return acc, nil
}

// SumcheckProof is a non-interactive Fiat-Shamir LFKN Sumcheck proof over F_{2^127 - 1}.
type SumcheckProof struct {
	ClaimedSum *big.Int     `json:"claimed_sum"`
	NumVars    int          `json:"num_vars"`
	MaxDegree  int          `json:"max_degree"`
	RoundPolys [][]*big.Int `json:"round_polys"`
	Challenges []*big.Int   `json:"challenges"`
	FinalEval  *big.Int     `json:"final_eval"`
}

// ProveSumcheck executes the Lund-Fortnow-Karloff-Nisan (LFKN) sumcheck protocol made
// non-interactive via Fiat-Shamir over F_{2^127 - 1}.
func ProveSumcheck(label string, oracle SumcheckOracle) (*SumcheckProof, error) {
	if oracle == nil || oracle.NumVars() < 0 || oracle.MaxDegree() < 1 {
		return nil, ErrInvalidSumcheckProof
	}
	v := oracle.NumVars()
	d := oracle.MaxDegree()

	// Fast path when oracle is productMLEOracle: linear-time folding O(d * 2^v)!
	if pm, ok := oracle.(*productMLEOracle); ok {
		return proveProductMLESumcheck(label, pm)
	}

	// Generic oracle evaluation over {0,1}^v
	totalPoints := 1 << v
	claimed := new(big.Int)
	pt := make([]*big.Int, v)
	for mask := 0; mask < totalPoints; mask++ {
		for bit := 0; bit < v; bit++ {
			if (mask>>(v-1-bit))&1 == 1 {
				pt[bit] = bigOne
			} else {
				pt[bit] = bigZero
			}
		}
		val, err := oracle.Eval(pt)
		if err != nil {
			return nil, err
		}
		claimed = F127Add(claimed, val)
	}

	tr := newFSTranscript("rawgo-zkp-lfkn-sumcheck-v1", label)
	tr.absorbUint64("num_vars", uint64(v))
	tr.absorbUint64("max_deg", uint64(d))
	tr.absorbF127("claimed_sum", claimed)

	roundPolys := make([][]*big.Int, v)
	challenges := make([]*big.Int, v)

	for round := 0; round < v; round++ {
		remVars := v - 1 - round
		remHyper := 1 << remVars
		ys := make([]*big.Int, d+1)
		for evalX := 0; evalX <= d; evalX++ {
			sumAtX := new(big.Int)
			xBig := F127FromInt64(int64(evalX))
			for mask := 0; mask < remHyper; mask++ {
				for i := 0; i < round; i++ {
					pt[i] = challenges[i]
				}
				pt[round] = xBig
				for bit := 0; bit < remVars; bit++ {
					if (mask>>(remVars-1-bit))&1 == 1 {
						pt[round+1+bit] = bigOne
					} else {
						pt[round+1+bit] = bigZero
					}
				}
				val, err := oracle.Eval(pt)
				if err != nil {
					return nil, err
				}
				sumAtX = F127Add(sumAtX, val)
			}
			ys[evalX] = sumAtX
		}
		coeffs := F127InterpolateUnivariate(ys)
		roundPolys[round] = coeffs
		for ci, c := range coeffs {
			tr.absorbF127(fmt.Sprintf("r%d_c%d", round, ci), c)
		}
		challenges[round] = tr.squeezeF127(fmt.Sprintf("r%d", round))
	}

	finalEval, err := oracle.Eval(challenges)
	if err != nil {
		return nil, err
	}
	return &SumcheckProof{
		ClaimedSum: claimed,
		NumVars:    v,
		MaxDegree:  d,
		RoundPolys: roundPolys,
		Challenges: challenges,
		FinalEval:  finalEval,
	}, nil
}

func proveProductMLESumcheck(label string, pm *productMLEOracle) (*SumcheckProof, error) {
	v := pm.numVars
	d := len(pm.factors)
	n := 1 << v

	tables := make([][]*big.Int, d)
	for fi, f := range pm.factors {
		cp := make([]*big.Int, n)
		copy(cp, f)
		tables[fi] = cp
	}

	claimed := new(big.Int)
	for idx := 0; idx < n; idx++ {
		prod := big.NewInt(1)
		for fi := 0; fi < d; fi++ {
			prod = F127Mul(prod, tables[fi][idx])
		}
		claimed = F127Add(claimed, prod)
	}

	tr := newFSTranscript("rawgo-zkp-lfkn-sumcheck-v1", label)
	tr.absorbUint64("num_vars", uint64(v))
	tr.absorbUint64("max_deg", uint64(d))
	tr.absorbF127("claimed_sum", claimed)

	roundPolys := make([][]*big.Int, v)
	challenges := make([]*big.Int, v)

	for round := 0; round < v; round++ {
		half := len(tables[0]) / 2
		ys := make([]*big.Int, d+1)
		for evalX := 0; evalX <= d; evalX++ {
			xVal := F127FromInt64(int64(evalX))
			sumAtX := new(big.Int)
			for j := 0; j < half; j++ {
				prod := big.NewInt(1)
				for fi := 0; fi < d; fi++ {
					v0 := tables[fi][j]
					v1 := tables[fi][half+j]
					// v0 + xVal * (v1 - v0)
					atX := v0
					if evalX == 1 {
						atX = v1
					} else if evalX > 1 {
						atX = F127Add(v0, F127Mul(xVal, F127Sub(v1, v0)))
					}
					prod = F127Mul(prod, atX)
				}
				sumAtX = F127Add(sumAtX, prod)
			}
			ys[evalX] = sumAtX
		}
		coeffs := F127InterpolateUnivariate(ys)
		roundPolys[round] = coeffs
		for ci, c := range coeffs {
			tr.absorbF127(fmt.Sprintf("r%d_c%d", round, ci), c)
		}
		rChal := tr.squeezeF127(fmt.Sprintf("r%d", round))
		challenges[round] = rChal

		// Fold every factor table in O(half)
		for fi := 0; fi < d; fi++ {
			next := make([]*big.Int, half)
			for j := 0; j < half; j++ {
				diff := F127Sub(tables[fi][half+j], tables[fi][j])
				next[j] = F127Add(tables[fi][j], F127Mul(rChal, diff))
			}
			tables[fi] = next
		}
	}

	finalEval := big.NewInt(1)
	for fi := 0; fi < d; fi++ {
		finalEval = F127Mul(finalEval, tables[fi][0])
	}
	return &SumcheckProof{
		ClaimedSum: claimed,
		NumVars:    v,
		MaxDegree:  d,
		RoundPolys: roundPolys,
		Challenges: challenges,
		FinalEval:  finalEval,
	}, nil
}

// VerifySumcheck verifies a non-interactive LFKN sumcheck proof against the Fiat-Shamir
// transcript, round-by-round degree bounds and hypercube consistency g_k(0) + g_k(1) == g_{k-1}(r_{k-1}),
// and final evaluation oracle g(r_1, ..., r_v).
func VerifySumcheck(label string, proof *SumcheckProof, finalOracle func(point []*big.Int) (*big.Int, error)) error {
	if proof == nil || proof.ClaimedSum == nil || proof.FinalEval == nil || proof.NumVars < 0 || proof.MaxDegree < 1 {
		return ErrInvalidSumcheckProof
	}
	v := proof.NumVars
	if len(proof.RoundPolys) != v || len(proof.Challenges) != v {
		return ErrInvalidSumcheckProof
	}

	tr := newFSTranscript("rawgo-zkp-lfkn-sumcheck-v1", label)
	tr.absorbUint64("num_vars", uint64(v))
	tr.absorbUint64("max_deg", uint64(proof.MaxDegree))
	expected := F127Mod(proof.ClaimedSum)
	tr.absorbF127("claimed_sum", expected)

	derivedChallenges := make([]*big.Int, v)
	for round := 0; round < v; round++ {
		poly := proof.RoundPolys[round]
		if len(poly) == 0 || len(poly) > proof.MaxDegree+1 {
			return ErrInvalidSumcheckProof
		}
		g0 := F127PolyEval(poly, bigZero)
		g1 := F127PolyEval(poly, bigOne)
		if !F127Equal(F127Add(g0, g1), expected) {
			return ErrInvalidSumcheckProof
		}
		for ci, c := range poly {
			tr.absorbF127(fmt.Sprintf("r%d_c%d", round, ci), c)
		}
		rChal := tr.squeezeF127(fmt.Sprintf("r%d", round))
		if proof.Challenges[round] == nil || !F127Equal(rChal, proof.Challenges[round]) {
			return ErrInvalidSumcheckProof
		}
		derivedChallenges[round] = rChal
		expected = F127PolyEval(poly, rChal)
	}

	if !F127Equal(expected, proof.FinalEval) {
		return ErrInvalidSumcheckProof
	}
	if finalOracle != nil {
		oracleVal, err := finalOracle(derivedChallenges)
		if err != nil || !F127Equal(oracleVal, expected) {
			return ErrInvalidSumcheckProof
		}
	}
	return nil
}

// =============================================================================
// 3. Goldwasser-Kalai-Rothblum (GKR) Layered Arithmetic Circuit Protocol
// =============================================================================

// GKRGateOp identifies the operation of a gate in a layered GKR arithmetic circuit.
type GKRGateOp uint8

const (
	GKRConstZero GKRGateOp = 0
	GKRAdd       GKRGateOp = 1
	GKRMul       GKRGateOp = 2
)

// GKRGate defines one binary gate in layer L taking Left and Right wire indices from layer L-1.
type GKRGate struct {
	Op    GKRGateOp `json:"op"`
	Left  int       `json:"left"`
	Right int       `json:"right"`
}

// GKRLayer holds the 2^VarBits gates of one layer in a LayeredCircuit.
type GKRLayer struct {
	VarBits int       `json:"var_bits"`
	Gates   []GKRGate `json:"gates"`
}

// LayeredCircuit represents a layered fan-in-2 arithmetic circuit over F_{2^127 - 1}
// where Layer 0 is the input layer (2^InputBits wires) and Layers[len(Layers)-1] is the output layer.
// Zero trusted setup is required.
type LayeredCircuit struct {
	InputBits int        `json:"input_bits"`
	Layers    []GKRLayer `json:"layers"`
}

// NewLayeredCircuit creates a GKR layered circuit accepting 2^inputBits input field elements.
func NewLayeredCircuit(inputBits int) (*LayeredCircuit, error) {
	if inputBits < 0 || inputBits > 20 {
		return nil, ErrInvalidGKRCircuit
	}
	return &LayeredCircuit{InputBits: inputBits}, nil
}

// AddLayer appends a computation layer above the previous layer (auto-padding gate count up to a power of 2).
func (c *LayeredCircuit) AddLayer(gates []GKRGate) error {
	if c == nil || len(gates) == 0 {
		return ErrInvalidGKRCircuit
	}
	prevSize := 1 << c.InputBits
	if len(c.Layers) > 0 {
		prevSize = 1 << c.Layers[len(c.Layers)-1].VarBits
	}
	varBits := 0
	for (1 << varBits) < len(gates) {
		varBits++
	}
	padded := make([]GKRGate, 1<<varBits)
	for i, g := range gates {
		if g.Op != GKRAdd && g.Op != GKRMul && g.Op != GKRConstZero {
			return ErrInvalidGKRCircuit
		}
		if g.Op != GKRConstZero {
			if g.Left < 0 || g.Left >= prevSize || g.Right < 0 || g.Right >= prevSize {
				return ErrInvalidGKRCircuit
			}
		}
		padded[i] = g
	}
	c.Layers = append(c.Layers, GKRLayer{
		VarBits: varBits,
		Gates:   padded,
	})
	return nil
}

// Evaluate evaluates every layer of the circuit from inputs (length 2^InputBits) up to the output layer,
// returning all wire tables wireEvals[0..D] and the final output slice wireEvals[D].
func (c *LayeredCircuit) Evaluate(inputs []*big.Int) ([][]*big.Int, []*big.Int, error) {
	if c == nil || len(c.Layers) == 0 {
		return nil, nil, ErrInvalidGKRCircuit
	}
	inSize := 1 << c.InputBits
	if len(inputs) != inSize {
		return nil, nil, ErrInvalidGKRCircuit
	}
	all := make([][]*big.Int, len(c.Layers)+1)
	inCopy := make([]*big.Int, inSize)
	for i, v := range inputs {
		inCopy[i] = F127Mod(v)
	}
	all[0] = inCopy

	for li, layer := range c.Layers {
		prev := all[li]
		out := make([]*big.Int, len(layer.Gates))
		for gi, g := range layer.Gates {
			switch g.Op {
			case GKRAdd:
				out[gi] = F127Add(prev[g.Left], prev[g.Right])
			case GKRMul:
				out[gi] = F127Mul(prev[g.Left], prev[g.Right])
			default:
				out[gi] = new(big.Int)
			}
		}
		all[li+1] = out
	}
	return all, all[len(all)-1], nil
}

// EvalWiringPredicates evaluates the multilinear wiring predicates (~add_L(z, b, c), ~mul_L(z, b, c))
// for gate layer layerIdx in [0, len(c.Layers)).
func (c *LayeredCircuit) EvalWiringPredicates(layerIdx int, z, b, cPt []*big.Int) (*big.Int, *big.Int, error) {
	if c == nil || layerIdx < 0 || layerIdx >= len(c.Layers) {
		return nil, nil, ErrInvalidGKRCircuit
	}
	layer := c.Layers[layerIdx]
	prevBits := c.InputBits
	if layerIdx > 0 {
		prevBits = c.Layers[layerIdx-1].VarBits
	}
	if len(z) != layer.VarBits || len(b) != prevBits || len(cPt) != prevBits {
		return nil, nil, ErrInvalidGKRCircuit
	}

	eqZ := buildEqTable(z)
	eqB := buildEqTable(b)
	eqC := buildEqTable(cPt)

	addVal := new(big.Int)
	mulVal := new(big.Int)
	for gi, g := range layer.Gates {
		if g.Op == GKRConstZero {
			continue
		}
		term := F127Mul(eqZ[gi], F127Mul(eqB[g.Left], eqC[g.Right]))
		if g.Op == GKRAdd {
			addVal = F127Add(addVal, term)
		} else if g.Op == GKRMul {
			mulVal = F127Add(mulVal, term)
		}
	}
	return addVal, mulVal, nil
}

func (c *LayeredCircuit) absorbStructure(tr *fsTranscript) {
	tr.absorbUint64("input_bits", uint64(c.InputBits))
	tr.absorbUint64("num_layers", uint64(len(c.Layers)))
	for li, layer := range c.Layers {
		tr.absorbUint64(fmt.Sprintf("L%d_bits", li), uint64(layer.VarBits))
		for gi, g := range layer.Gates {
			var buf [17]byte
			buf[0] = byte(g.Op)
			binary.BigEndian.PutUint64(buf[1:9], uint64(g.Left))
			binary.BigEndian.PutUint64(buf[9:17], uint64(g.Right))
			tr.absorbBytes(fmt.Sprintf("L%d_G%d", li, gi), buf[:])
		}
	}
}

// GKRLayerProof contains the LFKN sumcheck proof and line-restriction reduction for one GKR circuit layer.
type GKRLayerProof struct {
	RoundPolys      [][]*big.Int `json:"round_polys"`
	Challenges      []*big.Int   `json:"challenges"`
	LeftEval        *big.Int     `json:"left_eval"`        // ~W_{i-1}(b*)
	RightEval       *big.Int     `json:"right_eval"`       // ~W_{i-1}(c*)
	LineRestriction []*big.Int   `json:"line_restriction"` // q_i(t) = ~W_{i-1}((1-t)*b* + t*c*)
	LineChallenge   *big.Int     `json:"line_challenge"`   // t* in F_{2^127-1}
}

// GKRProof is a zero-trusted-setup non-interactive GKR proof reducing circuit output claims down to the input layer.
type GKRProof struct {
	Outputs      []*big.Int      `json:"outputs"`
	InitialPoint []*big.Int      `json:"initial_point"`
	InitialClaim *big.Int        `json:"initial_claim"`
	LayerProofs  []GKRLayerProof `json:"layer_proofs"` // ordered from top output layer down to layer 0
	InputPoint   []*big.Int      `json:"input_point"`
	InputEval    *big.Int        `json:"input_eval"`
}

func evalLinePoint(bStar, cStar []*big.Int, t *big.Int) []*big.Int {
	tm := F127Mod(t)
	oneMinusT := F127Sub(bigOne, tm)
	out := make([]*big.Int, len(bStar))
	for i := range bStar {
		out[i] = F127Add(F127Mul(oneMinusT, bStar[i]), F127Mul(tm, cStar[i]))
	}
	return out
}

// ProveGKR evaluates circ on inputs and generates a non-interactive GKR proof over F_{2^127 - 1}
// using the O(S) Libra two-phase multilinear sumcheck reduction per layer.
func ProveGKR(circ *LayeredCircuit, inputs []*big.Int) (*GKRProof, error) {
	wireEvals, outputs, err := circ.Evaluate(inputs)
	if err != nil {
		return nil, err
	}

	tr := newFSTranscript("rawgo-zkp-gkr-v1", "layered-circuit")
	circ.absorbStructure(tr)
	for i, inVal := range wireEvals[0] {
		tr.absorbF127(fmt.Sprintf("in_%d", i), inVal)
	}
	for i, outVal := range outputs {
		tr.absorbF127(fmt.Sprintf("out_%d", i), outVal)
	}

	numLayers := len(circ.Layers)
	topLayer := circ.Layers[numLayers-1]
	curPoint := make([]*big.Int, topLayer.VarBits)
	for b := 0; b < topLayer.VarBits; b++ {
		curPoint[b] = tr.squeezeF127(fmt.Sprintf("init_r_%d", b))
	}
	curClaim, err := EvalMultilinear(outputs, curPoint)
	if err != nil {
		return nil, err
	}

	initialPoint := append([]*big.Int(nil), curPoint...)
	initialClaim := new(big.Int).Set(curClaim)
	layerProofs := make([]GKRLayerProof, 0, numLayers)

	// Reduce from top layer (numLayers-1) down to bottom gate layer (0)
	for li := numLayers - 1; li >= 0; li-- {
		layer := circ.Layers[li]
		prevW := wireEvals[li]
		prevBits := circ.InputBits
		if li > 0 {
			prevBits = circ.Layers[li-1].VarBits
		}
		prevSize := 1 << prevBits

		eqZ := buildEqTable(curPoint)

		// Phase 1 (binding b_0 .. b_{prevBits-1} while c ranges over {0,1}^prevBits):
		// sum_{c in {0,1}^k} f_{r}(b, c) = ~A_coeff(b) * ~W_{li}(b) + ~A_lin(b)
		aCoeff := make([]*big.Int, prevSize)
		aLin := make([]*big.Int, prevSize)
		for i := 0; i < prevSize; i++ {
			aCoeff[i] = new(big.Int)
			aLin[i] = new(big.Int)
		}
		for gi, g := range layer.Gates {
			if g.Op == GKRConstZero {
				continue
			}
			ez := eqZ[gi]
			if ez.Sign() == 0 {
				continue
			}
			wr := prevW[g.Right]
			if g.Op == GKRAdd {
				aCoeff[g.Left] = F127Add(aCoeff[g.Left], ez)
				aLin[g.Left] = F127Add(aLin[g.Left], F127Mul(ez, wr))
			} else if g.Op == GKRMul {
				aCoeff[g.Left] = F127Add(aCoeff[g.Left], F127Mul(ez, wr))
			}
		}

		wFoldB := make([]*big.Int, prevSize)
		copy(wFoldB, prevW)

		roundPolys := make([][]*big.Int, 0, 2*prevBits)
		challenges := make([]*big.Int, 0, 2*prevBits)

		for rb := 0; rb < prevBits; rb++ {
			half := len(wFoldB) / 2
			ys := make([]*big.Int, 3) // degree <= 2
			for evalX := 0; evalX <= 2; evalX++ {
				xVal := F127FromInt64(int64(evalX))
				sumAtX := new(big.Int)
				for j := 0; j < half; j++ {
					var cAtX, lAtX, wAtX *big.Int
					if evalX == 0 {
						cAtX, lAtX, wAtX = aCoeff[j], aLin[j], wFoldB[j]
					} else if evalX == 1 {
						cAtX, lAtX, wAtX = aCoeff[half+j], aLin[half+j], wFoldB[half+j]
					} else {
						cAtX = F127Add(aCoeff[j], F127Mul(xVal, F127Sub(aCoeff[half+j], aCoeff[j])))
						lAtX = F127Add(aLin[j], F127Mul(xVal, F127Sub(aLin[half+j], aLin[j])))
						wAtX = F127Add(wFoldB[j], F127Mul(xVal, F127Sub(wFoldB[half+j], wFoldB[j])))
					}
					sumAtX = F127Add(sumAtX, F127Add(F127Mul(cAtX, wAtX), lAtX))
				}
				ys[evalX] = sumAtX
			}
			coeffs := F127InterpolateUnivariate(ys)
			roundPolys = append(roundPolys, coeffs)
			for ci, c := range coeffs {
				tr.absorbF127(fmt.Sprintf("L%d_b%d_c%d", li, rb, ci), c)
			}
			rChal := tr.squeezeF127(fmt.Sprintf("L%d_b%d", li, rb))
			challenges = append(challenges, rChal)

			nextCoeff := make([]*big.Int, half)
			nextLin := make([]*big.Int, half)
			nextW := make([]*big.Int, half)
			for j := 0; j < half; j++ {
				nextCoeff[j] = F127Add(aCoeff[j], F127Mul(rChal, F127Sub(aCoeff[half+j], aCoeff[j])))
				nextLin[j] = F127Add(aLin[j], F127Mul(rChal, F127Sub(aLin[half+j], aLin[j])))
				nextW[j] = F127Add(wFoldB[j], F127Mul(rChal, F127Sub(wFoldB[half+j], wFoldB[j])))
			}
			aCoeff, aLin, wFoldB = nextCoeff, nextLin, nextW
		}

		bStar := challenges[:prevBits]
		wbVal := wFoldB[0] // ~W_{li}(b*)
		eqB := buildEqTable(bStar)

		// Phase 2 (binding c_0 .. c_{prevBits-1} with b = b* fixed):
		// f_{r}(b*, c) = ~C_coeff(c) * ~W_{li}(c) + ~C_lin(c)
		cCoeff := make([]*big.Int, prevSize)
		cLin := make([]*big.Int, prevSize)
		for i := 0; i < prevSize; i++ {
			cCoeff[i] = new(big.Int)
			cLin[i] = new(big.Int)
		}
		for gi, g := range layer.Gates {
			if g.Op == GKRConstZero {
				continue
			}
			weight := F127Mul(eqZ[gi], eqB[g.Left])
			if weight.Sign() == 0 {
				continue
			}
			if g.Op == GKRAdd {
				cCoeff[g.Right] = F127Add(cCoeff[g.Right], weight)
				cLin[g.Right] = F127Add(cLin[g.Right], F127Mul(weight, wbVal))
			} else if g.Op == GKRMul {
				cCoeff[g.Right] = F127Add(cCoeff[g.Right], F127Mul(weight, wbVal))
			}
		}

		wFoldC := make([]*big.Int, prevSize)
		copy(wFoldC, prevW)

		for rc := 0; rc < prevBits; rc++ {
			half := len(wFoldC) / 2
			ys := make([]*big.Int, 3)
			for evalX := 0; evalX <= 2; evalX++ {
				xVal := F127FromInt64(int64(evalX))
				sumAtX := new(big.Int)
				for j := 0; j < half; j++ {
					var cAtX, lAtX, wAtX *big.Int
					if evalX == 0 {
						cAtX, lAtX, wAtX = cCoeff[j], cLin[j], wFoldC[j]
					} else if evalX == 1 {
						cAtX, lAtX, wAtX = cCoeff[half+j], cLin[half+j], wFoldC[half+j]
					} else {
						cAtX = F127Add(cCoeff[j], F127Mul(xVal, F127Sub(cCoeff[half+j], cCoeff[j])))
						lAtX = F127Add(cLin[j], F127Mul(xVal, F127Sub(cLin[half+j], cLin[j])))
						wAtX = F127Add(wFoldC[j], F127Mul(xVal, F127Sub(wFoldC[half+j], wFoldC[j])))
					}
					sumAtX = F127Add(sumAtX, F127Add(F127Mul(cAtX, wAtX), lAtX))
				}
				ys[evalX] = sumAtX
			}
			coeffs := F127InterpolateUnivariate(ys)
			roundPolys = append(roundPolys, coeffs)
			for ci, c := range coeffs {
				tr.absorbF127(fmt.Sprintf("L%d_c%d_c%d", li, rc, ci), c)
			}
			rChal := tr.squeezeF127(fmt.Sprintf("L%d_c%d", li, rc))
			challenges = append(challenges, rChal)

			nextCoeff := make([]*big.Int, half)
			nextLin := make([]*big.Int, half)
			nextW := make([]*big.Int, half)
			for j := 0; j < half; j++ {
				nextCoeff[j] = F127Add(cCoeff[j], F127Mul(rChal, F127Sub(cCoeff[half+j], cCoeff[j])))
				nextLin[j] = F127Add(cLin[j], F127Mul(rChal, F127Sub(cLin[half+j], cLin[j])))
				nextW[j] = F127Add(wFoldC[j], F127Mul(rChal, F127Sub(wFoldC[half+j], wFoldC[j])))
			}
			cCoeff, cLin, wFoldC = nextCoeff, nextLin, nextW
		}

		cStar := challenges[prevBits:]
		wcVal := wFoldC[0] // ~W_{li}(c*)

		// Line restriction q_li(t) = ~W_{li}((1-t)*b* + t*c*) of degree <= max(1, prevBits)
		lineDeg := prevBits
		if lineDeg < 1 {
			lineDeg = 1
		}
		lineYs := make([]*big.Int, lineDeg+1)
		lineYs[0] = wbVal
		lineYs[1] = wcVal
		for evalT := 2; evalT <= lineDeg; evalT++ {
			tVal := F127FromInt64(int64(evalT))
			ptT := evalLinePoint(bStar, cStar, tVal)
			valT, err := EvalMultilinear(prevW, ptT)
			if err != nil {
				return nil, err
			}
			lineYs[evalT] = valT
		}
		lineCoeffs := F127InterpolateUnivariate(lineYs)
		tr.absorbF127(fmt.Sprintf("L%d_wb", li), wbVal)
		tr.absorbF127(fmt.Sprintf("L%d_wc", li), wcVal)
		for ci, c := range lineCoeffs {
			tr.absorbF127(fmt.Sprintf("L%d_line_%d", li, ci), c)
		}
		tStar := tr.squeezeF127(fmt.Sprintf("L%d_t", li))

		curPoint = evalLinePoint(bStar, cStar, tStar)
		curClaim = F127PolyEval(lineCoeffs, tStar)

		layerProofs = append(layerProofs, GKRLayerProof{
			RoundPolys:      roundPolys,
			Challenges:      challenges,
			LeftEval:        wbVal,
			RightEval:       wcVal,
			LineRestriction: lineCoeffs,
			LineChallenge:   tStar,
		})
	}

	outCopy := make([]*big.Int, len(outputs))
	for i, v := range outputs {
		outCopy[i] = new(big.Int).Set(v)
	}
	return &GKRProof{
		Outputs:      outCopy,
		InitialPoint: initialPoint,
		InitialClaim: initialClaim,
		LayerProofs:  layerProofs,
		InputPoint:   curPoint,
		InputEval:    curClaim,
	}, nil
}

// VerifyGKR verifies a GKR layered circuit proof against public inputs and claimedOutputs
// without evaluating the intermediate layers of the circuit and with zero trusted setup.
func VerifyGKR(circ *LayeredCircuit, inputs []*big.Int, claimedOutputs []*big.Int, proof *GKRProof) error {
	if circ == nil || len(circ.Layers) == 0 || proof == nil {
		return ErrInvalidGKRProof
	}
	inSize := 1 << circ.InputBits
	numLayers := len(circ.Layers)
	outLayer := circ.Layers[numLayers-1]
	outSize := 1 << outLayer.VarBits

	if len(inputs) != inSize || len(claimedOutputs) != outSize || len(proof.Outputs) != outSize || len(proof.LayerProofs) != numLayers {
		return ErrInvalidGKRProof
	}
	for i := 0; i < outSize; i++ {
		if claimedOutputs[i] == nil || proof.Outputs[i] == nil || !F127Equal(claimedOutputs[i], proof.Outputs[i]) {
			return ErrInvalidGKRProof
		}
	}

	tr := newFSTranscript("rawgo-zkp-gkr-v1", "layered-circuit")
	circ.absorbStructure(tr)
	for i, inVal := range inputs {
		tr.absorbF127(fmt.Sprintf("in_%d", i), inVal)
	}
	for i, outVal := range claimedOutputs {
		tr.absorbF127(fmt.Sprintf("out_%d", i), outVal)
	}

	curPoint := make([]*big.Int, outLayer.VarBits)
	for b := 0; b < outLayer.VarBits; b++ {
		curPoint[b] = tr.squeezeF127(fmt.Sprintf("init_r_%d", b))
		if b >= len(proof.InitialPoint) || !F127Equal(curPoint[b], proof.InitialPoint[b]) {
			return ErrInvalidGKRProof
		}
	}

	curClaim, err := EvalMultilinear(claimedOutputs, curPoint)
	if err != nil || proof.InitialClaim == nil || !F127Equal(curClaim, proof.InitialClaim) {
		return ErrInvalidGKRProof
	}

	for stepIdx := 0; stepIdx < numLayers; stepIdx++ {
		li := numLayers - 1 - stepIdx
		lp := proof.LayerProofs[stepIdx]
		prevBits := circ.InputBits
		if li > 0 {
			prevBits = circ.Layers[li-1].VarBits
		}

		if len(lp.RoundPolys) != 2*prevBits || len(lp.Challenges) != 2*prevBits {
			return ErrInvalidGKRProof
		}
		if lp.LeftEval == nil || lp.RightEval == nil || lp.LineChallenge == nil {
			return ErrInvalidGKRProof
		}

		expected := curClaim
		derivedChals := make([]*big.Int, 2*prevBits)

		for rb := 0; rb < prevBits; rb++ {
			poly := lp.RoundPolys[rb]
			if len(poly) == 0 || len(poly) > 3 { // quadratic degree <= 2
				return ErrInvalidGKRProof
			}
			sum01 := F127Add(F127PolyEval(poly, bigZero), F127PolyEval(poly, bigOne))
			if !F127Equal(sum01, expected) {
				return ErrInvalidGKRProof
			}
			for ci, c := range poly {
				tr.absorbF127(fmt.Sprintf("L%d_b%d_c%d", li, rb, ci), c)
			}
			rChal := tr.squeezeF127(fmt.Sprintf("L%d_b%d", li, rb))
			if lp.Challenges[rb] == nil || !F127Equal(rChal, lp.Challenges[rb]) {
				return ErrInvalidGKRProof
			}
			derivedChals[rb] = rChal
			expected = F127PolyEval(poly, rChal)
		}

		for rc := 0; rc < prevBits; rc++ {
			idx := prevBits + rc
			poly := lp.RoundPolys[idx]
			if len(poly) == 0 || len(poly) > 3 {
				return ErrInvalidGKRProof
			}
			sum01 := F127Add(F127PolyEval(poly, bigZero), F127PolyEval(poly, bigOne))
			if !F127Equal(sum01, expected) {
				return ErrInvalidGKRProof
			}
			for ci, c := range poly {
				tr.absorbF127(fmt.Sprintf("L%d_c%d_c%d", li, rc, ci), c)
			}
			rChal := tr.squeezeF127(fmt.Sprintf("L%d_c%d", li, rc))
			if lp.Challenges[idx] == nil || !F127Equal(rChal, lp.Challenges[idx]) {
				return ErrInvalidGKRProof
			}
			derivedChals[idx] = rChal
			expected = F127PolyEval(poly, rChal)
		}

		bStar := derivedChals[:prevBits]
		cStar := derivedChals[prevBits:]

		// Verify wiring predicate equation at (curPoint, b*, c*):
		// expected == ~add_li(curPoint, b*, c*) * (wb + wc) + ~mul_li(curPoint, b*, c*) * (wb * wc)
		addPred, mulPred, err := circ.EvalWiringPredicates(li, curPoint, bStar, cStar)
		if err != nil {
			return ErrInvalidGKRProof
		}
		wb := F127Mod(lp.LeftEval)
		wc := F127Mod(lp.RightEval)
		rhs := F127Add(
			F127Mul(addPred, F127Add(wb, wc)),
			F127Mul(mulPred, F127Mul(wb, wc)),
		)
		if !F127Equal(expected, rhs) {
			return ErrInvalidGKRProof
		}

		// Verify line restriction polynomial q_li(t) degree <= max(1, prevBits) and endpoint consistency
		maxLineDeg := prevBits
		if maxLineDeg < 1 {
			maxLineDeg = 1
		}
		if len(lp.LineRestriction) == 0 || len(lp.LineRestriction) > maxLineDeg+1 {
			return ErrInvalidGKRProof
		}
		if !F127Equal(F127PolyEval(lp.LineRestriction, bigZero), wb) || !F127Equal(F127PolyEval(lp.LineRestriction, bigOne), wc) {
			return ErrInvalidGKRProof
		}

		tr.absorbF127(fmt.Sprintf("L%d_wb", li), wb)
		tr.absorbF127(fmt.Sprintf("L%d_wc", li), wc)
		for ci, c := range lp.LineRestriction {
			tr.absorbF127(fmt.Sprintf("L%d_line_%d", li, ci), c)
		}
		tStar := tr.squeezeF127(fmt.Sprintf("L%d_t", li))
		if !F127Equal(tStar, lp.LineChallenge) {
			return ErrInvalidGKRProof
		}

		curPoint = evalLinePoint(bStar, cStar, tStar)
		curClaim = F127PolyEval(lp.LineRestriction, tStar)
	}

	// Final bottom-layer verification against the multilinear extension of public inputs!
	if len(proof.InputPoint) != len(curPoint) || proof.InputEval == nil || !F127Equal(curClaim, proof.InputEval) {
		return ErrInvalidGKRProof
	}
	for i := range curPoint {
		if !F127Equal(curPoint[i], proof.InputPoint[i]) {
			return ErrInvalidGKRProof
		}
	}
	trueInputEval, err := EvalMultilinear(inputs, curPoint)
	if err != nil || !F127Equal(curClaim, trueInputEval) {
		return ErrInvalidGKRProof
	}
	return nil
}

// =============================================================================
// 4. NIST P-256 Pedersen Commitments, Bit-Range Proofs & Confidential Solvency
// =============================================================================

const p256PedersenHSeed = "rawgo-zkp-p256-pedersen-H-v1"

// ECPoint represents an affine point on NIST P-256 (or the point at infinity when X == nil && Y == nil).
type ECPoint struct {
	X *big.Int `json:"x"`
	Y *big.Int `json:"y"`
}

// IsIdentity reports whether p is the group identity element O.
func (p ECPoint) IsIdentity() bool {
	return (p.X == nil && p.Y == nil) || (p.X != nil && p.Y != nil && p.X.Sign() == 0 && p.Y.Sign() == 0)
}

// Equal reports whether p and q represent the exact same group element on P-256.
func (p ECPoint) Equal(q ECPoint) bool {
	if p.IsIdentity() || q.IsIdentity() {
		return p.IsIdentity() && q.IsIdentity()
	}
	return p.X.Cmp(q.X) == 0 && p.Y.Cmp(q.Y) == 0
}

var (
	pedersenInitOnce sync.Once
	pedersenCurve    elliptic.Curve
	pedersenParams   *elliptic.CurveParams
	pedersenGenG     ECPoint
	pedersenGenH     ECPoint
	pedersenHCounter uint32
	// Precomputed 32x256 byte-window table T_H[byteIdx][val] = (val * 256^byteIdx) * H for fast fixed-base H scalar mul.
	pedersenHTable [32][256]ECPoint
)

func deriveGeneratorHFromSeed(curve elliptic.Curve, seed string) (ECPoint, uint32) {
	params := curve.Params()
	p := params.P
	bCoeff := params.B
	three := big.NewInt(3)

	for counter := uint32(0); ; counter++ {
		h := sha256.New()
		h.Write([]byte(seed))
		var cb [4]byte
		binary.BigEndian.PutUint32(cb[:], counter)
		h.Write(cb[:])
		digest := h.Sum(nil)

		x := new(big.Int).SetBytes(digest)
		if x.Sign() <= 0 || x.Cmp(p) >= 0 {
			continue
		}
		// y^2 = x^3 - 3*x + B (mod P) on NIST P-256
		x3 := new(big.Int).Exp(x, three, p)
		threeX := new(big.Int).Mul(three, x)
		rhs := new(big.Int).Sub(x3, threeX)
		rhs.Add(rhs, bCoeff)
		rhs.Mod(rhs, p)

		y := new(big.Int).ModSqrt(rhs, p)
		if y == nil || y.Sign() == 0 {
			continue
		}
		// Canonicalize to even Y coordinate
		if y.Bit(0) != 0 {
			y.Sub(p, y)
		}
		if !curve.IsOnCurve(x, y) {
			continue
		}
		if x.Cmp(params.Gx) == 0 {
			continue
		}
		return ECPoint{X: x, Y: y}, counter
	}
}

func initPedersenP256() {
	pedersenInitOnce.Do(func() {
		pedersenCurve = elliptic.P256()
		pedersenParams = pedersenCurve.Params()
		pedersenGenG = ECPoint{
			X: new(big.Int).Set(pedersenParams.Gx),
			Y: new(big.Int).Set(pedersenParams.Gy),
		}
		pedersenGenH, pedersenHCounter = deriveGeneratorHFromSeed(pedersenCurve, p256PedersenHSeed)

		// Build fixed-base window table for H: pedersenHTable[j][b] = (b * 256^j) * H
		base := clonePoint(pedersenGenH)
		for j := 0; j < 32; j++ {
			pedersenHTable[j][0] = ECPoint{}
			pedersenHTable[j][1] = clonePoint(base)
			for b := 2; b < 256; b++ {
				pedersenHTable[j][b] = pointAddRaw(pedersenHTable[j][b-1], base)
			}
			if j < 31 {
				for d := 0; d < 8; d++ {
					base = pointAddRaw(base, base)
				}
			}
		}
	})
}

func clonePoint(p ECPoint) ECPoint {
	if p.IsIdentity() {
		return ECPoint{}
	}
	return ECPoint{
		X: new(big.Int).Set(p.X),
		Y: new(big.Int).Set(p.Y),
	}
}

func isValidPoint(p ECPoint) bool {
	initPedersenP256()
	if p.IsIdentity() {
		return true
	}
	if p.X == nil || p.Y == nil || p.X.Sign() < 0 || p.Y.Sign() < 0 {
		return false
	}
	if p.X.Cmp(pedersenParams.P) >= 0 || p.Y.Cmp(pedersenParams.P) >= 0 {
		return false
	}
	return pedersenCurve.IsOnCurve(p.X, p.Y)
}

func pointNeg(p ECPoint) ECPoint {
	initPedersenP256()
	if p.IsIdentity() {
		return ECPoint{}
	}
	ny := new(big.Int).Sub(pedersenParams.P, p.Y)
	ny.Mod(ny, pedersenParams.P)
	return ECPoint{
		X: new(big.Int).Set(p.X),
		Y: ny,
	}
}

// pointAddRaw assumes pedersenCurve/pedersenParams are already initialized and inputs are valid.
func pointAddRaw(p1, p2 ECPoint) ECPoint {
	if p1.IsIdentity() {
		return clonePoint(p2)
	}
	if p2.IsIdentity() {
		return clonePoint(p1)
	}
	if p1.X.Cmp(p2.X) == 0 {
		sumY := new(big.Int).Add(p1.Y, p2.Y)
		if sumY.Cmp(pedersenParams.P) == 0 || p1.Y.Sign() == 0 {
			return ECPoint{}
		}
		rx, ry := pedersenCurve.Double(p1.X, p1.Y)
		if rx.Sign() == 0 && ry.Sign() == 0 {
			return ECPoint{}
		}
		return ECPoint{X: rx, Y: ry}
	}
	rx, ry := pedersenCurve.Add(p1.X, p1.Y, p2.X, p2.Y)
	if rx.Sign() == 0 && ry.Sign() == 0 {
		return ECPoint{}
	}
	return ECPoint{X: rx, Y: ry}
}

func scalarModN(k *big.Int) *big.Int {
	initPedersenP256()
	if k == nil {
		return new(big.Int)
	}
	n := pedersenParams.N
	if k.Sign() >= 0 && k.Cmp(n) < 0 {
		return new(big.Int).Set(k)
	}
	return new(big.Int).Mod(k, n)
}

func scalarMultBaseG(k *big.Int) ECPoint {
	initPedersenP256()
	km := scalarModN(k)
	if km.Sign() == 0 {
		return ECPoint{}
	}
	var buf [32]byte
	km.FillBytes(buf[:])
	rx, ry := pedersenCurve.ScalarBaseMult(buf[:])
	if rx.Sign() == 0 && ry.Sign() == 0 {
		return ECPoint{}
	}
	return ECPoint{X: rx, Y: ry}
}

func scalarMultBaseH(k *big.Int) ECPoint {
	initPedersenP256()
	km := scalarModN(k)
	if km.Sign() == 0 {
		return ECPoint{}
	}
	var buf [32]byte
	km.FillBytes(buf[:]) // big-endian: buf[31] is least significant byte (j=0)
	acc := ECPoint{}
	for j := 0; j < 32; j++ {
		b := buf[31-j]
		if b != 0 {
			acc = pointAddRaw(acc, pedersenHTable[j][b])
		}
	}
	return acc
}

func scalarMultPoint(p ECPoint, k *big.Int) ECPoint {
	initPedersenP256()
	if p.IsIdentity() {
		return ECPoint{}
	}
	km := scalarModN(k)
	if km.Sign() == 0 {
		return ECPoint{}
	}
	var buf [32]byte
	km.FillBytes(buf[:])
	rx, ry := pedersenCurve.ScalarMult(p.X, p.Y, buf[:])
	if rx.Sign() == 0 && ry.Sign() == 0 {
		return ECPoint{}
	}
	return ECPoint{X: rx, Y: ry}
}

func randomScalarN() (*big.Int, error) {
	initPedersenP256()
	nMinusOne := new(big.Int).Sub(pedersenParams.N, bigOne)
	r, err := rand.Int(rand.Reader, nMinusOne)
	if err != nil {
		return nil, err
	}
	return r.Add(r, bigOne), nil // in [1, N-1]
}

// PedersenGeneratorG returns the standard NIST P-256 base point G.
func PedersenGeneratorG() ECPoint {
	initPedersenP256()
	return clonePoint(pedersenGenG)
}

// PedersenGeneratorH returns the nothing-up-my-sleeve secondary generator H on NIST P-256
// derived deterministically via SHA-256 try-and-increment hash-to-curve so log_G(H) is unknown.
func PedersenGeneratorH() ECPoint {
	initPedersenP256()
	return clonePoint(pedersenGenH)
}

// PedersenOrderN returns the prime group order N of NIST P-256.
func PedersenOrderN() *big.Int {
	initPedersenP256()
	return new(big.Int).Set(pedersenParams.N)
}

// VerifyGeneratorsIndependent verifies that G and H are valid non-identity prime-order points on P-256,
// H != +-G, N*H == O, and H matches the deterministic SHA-256 hash-to-curve derivation from p256PedersenHSeed.
func VerifyGeneratorsIndependent() error {
	initPedersenP256()
	if pedersenGenG.IsIdentity() || pedersenGenH.IsIdentity() {
		return ErrGeneratorInvalid
	}
	if !isValidPoint(pedersenGenG) || !isValidPoint(pedersenGenH) {
		return ErrGeneratorInvalid
	}
	if pedersenGenG.Equal(pedersenGenH) || pedersenGenH.Equal(pointNeg(pedersenGenG)) {
		return ErrGeneratorInvalid
	}
	// Re-derive H from scratch from the public seed and confirm exact match
	rederivedH, counter := deriveGeneratorHFromSeed(pedersenCurve, p256PedersenHSeed)
	if counter != pedersenHCounter || !pedersenGenH.Equal(rederivedH) {
		return ErrGeneratorInvalid
	}
	// Confirm prime order N: N * H == O (note scalarMultPoint reduces mod N, so check (N-1)*H + H == O!)
	nMinusOne := new(big.Int).Sub(pedersenParams.N, bigOne)
	nMinusOneH := scalarMultPoint(pedersenGenH, nMinusOne)
	if !pointAddRaw(nMinusOneH, pedersenGenH).IsIdentity() {
		return ErrGeneratorInvalid
	}
	return nil
}

// PedersenCommit computes the homomorphic commitment C = value*G + blinding*H on NIST P-256.
func PedersenCommit(value, blinding *big.Int) (ECPoint, error) {
	initPedersenP256()
	vG := scalarMultBaseG(value)
	rH := scalarMultBaseH(blinding)
	return pointAddRaw(vG, rH), nil
}

// PedersenVerifyOpening checks whether comm == value*G + blinding*H.
func PedersenVerifyOpening(comm ECPoint, value, blinding *big.Int) bool {
	if !isValidPoint(comm) {
		return false
	}
	expected, err := PedersenCommit(value, blinding)
	if err != nil {
		return false
	}
	return comm.Equal(expected)
}

// PedersenAdd computes the homomorphic sum C1 + C2 = (v1 + v2)*G + (r1 + r2)*H.
func PedersenAdd(c1, c2 ECPoint) (ECPoint, error) {
	if !isValidPoint(c1) || !isValidPoint(c2) {
		return ECPoint{}, ErrInvalidCurvePoint
	}
	return pointAddRaw(c1, c2), nil
}

// PedersenSub computes the homomorphic difference C1 - C2 = (v1 - v2)*G + (r1 - r2)*H.
func PedersenSub(c1, c2 ECPoint) (ECPoint, error) {
	if !isValidPoint(c1) || !isValidPoint(c2) {
		return ECPoint{}, ErrInvalidCurvePoint
	}
	return pointAddRaw(c1, pointNeg(c2)), nil
}

func writePointToHash(h interface{ Write([]byte) (int, error) }, p ECPoint) {
	if p.IsIdentity() {
		var z [65]byte
		h.Write(z[:])
		return
	}
	var buf [65]byte
	buf[0] = 0x04
	p.X.FillBytes(buf[1:33])
	p.Y.FillBytes(buf[33:65])
	h.Write(buf[:])
}

func bitORChallenge(parentComm ECPoint, bitLen int, bitIdx int, bitComm, a0, a1 ECPoint) *big.Int {
	initPedersenP256()
	h := sha256.New()
	h.Write([]byte("rawgo-zkp-p256-bit-or-sigma-v1"))
	writePointToHash(h, parentComm)
	var b [8]byte
	binary.BigEndian.PutUint32(b[0:4], uint32(bitLen))
	binary.BigEndian.PutUint32(b[4:8], uint32(bitIdx))
	h.Write(b[:])
	writePointToHash(h, bitComm)
	writePointToHash(h, a0)
	writePointToHash(h, a1)
	return new(big.Int).Mod(new(big.Int).SetBytes(h.Sum(nil)), pedersenParams.N)
}

// BitORProof proves via a Cramer-Damgard-Schoenmakers Sigma OR-protocol that
// BitComm = b_i*G + r_i*H commits to b_i in {0, 1} without revealing b_i.
type BitORProof struct {
	Commitment ECPoint  `json:"commitment"`
	E0         *big.Int `json:"e0"`
	E1         *big.Int `json:"e1"`
	S0         *big.Int `json:"s0"`
	S1         *big.Int `json:"s1"`
}

// RangeProof proves in zero knowledge that Commitment = v*G + r*H opens to an integer v in [0, 2^BitLen).
type RangeProof struct {
	Commitment ECPoint      `json:"commitment"`
	BitLen     int          `json:"bit_len"`
	Bits       []BitORProof `json:"bits"`
}

// ProveRange constructs a non-interactive Fiat-Shamir n-bit range proof showing value in [0, 2^bitLen)
// for C = value*G + blinding*H via bit commitments C_i = b_i*G + r_i*H, CDS94 Sigma OR-proofs,
// and exact blinding decomposition sum_{i=0}^{n-1} 2^i * r_i == blinding (mod N).
func ProveRange(value, blinding *big.Int, bitLen int) (*RangeProof, error) {
	initPedersenP256()
	if bitLen <= 0 || bitLen > 128 {
		return nil, ErrRangeOutOfBounds
	}
	if value == nil || value.Sign() < 0 || value.BitLen() > bitLen {
		return nil, ErrRangeOutOfBounds
	}

	n := pedersenParams.N
	rTotal := scalarModN(blinding)
	comm, err := PedersenCommit(value, rTotal)
	if err != nil {
		return nil, err
	}

	// Choose r_0 .. r_{bitLen-2} uniformly in Z_N and solve for r_{bitLen-1} so sum_{i=0}^{bitLen-1} 2^i * r_i == rTotal (mod N)
	bitBlindings := make([]*big.Int, bitLen)
	weightedSum := new(big.Int)
	twoPow := big.NewInt(1)
	for i := 0; i < bitLen-1; i++ {
		ri, err := randomScalarN()
		if err != nil {
			return nil, err
		}
		bitBlindings[i] = ri
		weightedSum.Add(weightedSum, new(big.Int).Mul(twoPow, ri))
		weightedSum.Mod(weightedSum, n)
		twoPow.Lsh(twoPow, 1)
	}
	// twoPow is now 2^{bitLen-1}
	twoPowMod := new(big.Int).Mod(twoPow, n)
	invTopPow := new(big.Int).ModInverse(twoPowMod, n)
	remR := new(big.Int).Sub(rTotal, weightedSum)
	remR.Mod(remR, n)
	bitBlindings[bitLen-1] = remR.Mul(remR, invTopPow)
	bitBlindings[bitLen-1].Mod(bitBlindings[bitLen-1], n)

	negG := pointNeg(pedersenGenG)
	bits := make([]BitORProof, bitLen)

	for i := 0; i < bitLen; i++ {
		bi := value.Bit(i)
		ri := bitBlindings[i]

		// C_i = b_i*G + r_i*H
		ci := scalarMultBaseH(ri)
		if bi == 1 {
			ci = pointAddRaw(pedersenGenG, ci)
		}
		ciMinusG := pointAddRaw(ci, negG)

		kNonce, err := randomScalarN()
		if err != nil {
			return nil, err
		}
		eSim, err := randomScalarN()
		if err != nil {
			return nil, err
		}
		sSim, err := randomScalarN()
		if err != nil {
			return nil, err
		}

		var a0, a1 ECPoint
		var e0, e1, s0, s1 *big.Int

		if bi == 0 {
			// Branch 0 (C_i = r_i*H) is real; Branch 1 (C_i - G = r_i*H) is simulated: A_1 = s_1*H - e_1*(C_i - G)
			a0 = scalarMultBaseH(kNonce)
			s1H := scalarMultBaseH(sSim)
			e1P1 := scalarMultPoint(ciMinusG, eSim)
			a1 = pointAddRaw(s1H, pointNeg(e1P1))

			eFull := bitORChallenge(comm, bitLen, i, ci, a0, a1)
			e1 = eSim
			e0 = new(big.Int).Sub(eFull, e1)
			e0.Mod(e0, n)

			s1 = sSim
			s0 = new(big.Int).Mul(e0, ri)
			s0.Add(s0, kNonce)
			s0.Mod(s0, n)
		} else {
			// Branch 1 (C_i - G = r_i*H) is real; Branch 0 (C_i = r_i*H) is simulated: A_0 = s_0*H - e_0*C_i
			s0H := scalarMultBaseH(sSim)
			e0P0 := scalarMultPoint(ci, eSim)
			a0 = pointAddRaw(s0H, pointNeg(e0P0))
			a1 = scalarMultBaseH(kNonce)

			eFull := bitORChallenge(comm, bitLen, i, ci, a0, a1)
			e0 = eSim
			e1 = new(big.Int).Sub(eFull, e0)
			e1.Mod(e1, n)

			s0 = sSim
			s1 = new(big.Int).Mul(e1, ri)
			s1.Add(s1, kNonce)
			s1.Mod(s1, n)
		}

		bits[i] = BitORProof{
			Commitment: ci,
			E0:         e0,
			E1:         e1,
			S0:         s0,
			S1:         s1,
		}
	}

	return &RangeProof{
		Commitment: comm,
		BitLen:     bitLen,
		Bits:       bits,
	}, nil
}

// VerifyRange verifies a non-interactive n-bit range proof against commitment comm,
// ensuring each C_i opens to b_i in {0, 1} and sum_{i=0}^{bitLen-1} 2^i * C_i == comm.
func VerifyRange(comm ECPoint, bitLen int, proof *RangeProof) error {
	initPedersenP256()
	if proof == nil || bitLen <= 0 || bitLen > 128 || proof.BitLen != bitLen || len(proof.Bits) != bitLen {
		return ErrInvalidRangeProof
	}
	if !isValidPoint(comm) || !comm.Equal(proof.Commitment) {
		return ErrInvalidRangeProof
	}

	n := pedersenParams.N
	negG := pointNeg(pedersenGenG)

	for i := 0; i < bitLen; i++ {
		bp := proof.Bits[i]
		if !isValidPoint(bp.Commitment) {
			return ErrInvalidRangeProof
		}
		if bp.E0 == nil || bp.E1 == nil || bp.S0 == nil || bp.S1 == nil {
			return ErrInvalidRangeProof
		}
		if bp.E0.Sign() < 0 || bp.E0.Cmp(n) >= 0 || bp.E1.Sign() < 0 || bp.E1.Cmp(n) >= 0 {
			return ErrInvalidRangeProof
		}
		if bp.S0.Sign() < 0 || bp.S0.Cmp(n) >= 0 || bp.S1.Sign() < 0 || bp.S1.Cmp(n) >= 0 {
			return ErrInvalidRangeProof
		}

		// Reconstruct A_0 = s_0*H - e_0*C_i and A_1 = s_1*H - e_1*(C_i - G)
		a0 := pointAddRaw(scalarMultBaseH(bp.S0), pointNeg(scalarMultPoint(bp.Commitment, bp.E0)))
		ciMinusG := pointAddRaw(bp.Commitment, negG)
		a1 := pointAddRaw(scalarMultBaseH(bp.S1), pointNeg(scalarMultPoint(ciMinusG, bp.E1)))

		eExpected := bitORChallenge(comm, bitLen, i, bp.Commitment, a0, a1)
		eSum := new(big.Int).Add(bp.E0, bp.E1)
		eSum.Mod(eSum, n)
		if eSum.Cmp(eExpected) != 0 {
			return ErrInvalidRangeProof
		}
	}

	// Verify homomorphic bit-decomposition identity: sum_{i=0}^{bitLen-1} 2^i * C_i == comm via Horner doubling
	acc := ECPoint{}
	for i := bitLen - 1; i >= 0; i-- {
		acc = pointAddRaw(acc, acc)
		acc = pointAddRaw(acc, proof.Bits[i].Commitment)
	}
	if !acc.Equal(comm) {
		return ErrInvalidRangeProof
	}
	return nil
}

// LiabilityInclusionOpening allows an individual customer to verify that their exact liability
// balance is committed in LiabilityCommitments[CustomerIndex] and anchored in LiabilityMerkleRoot.
type LiabilityInclusionOpening struct {
	CustomerIndex   int        `json:"customer_index"`
	BalanceMinor    int64      `json:"balance_minor"`
	Blinding        *big.Int   `json:"blinding"`
	Commitment      ECPoint    `json:"commitment"`
	LeafHash        [32]byte   `json:"leaf_hash"`
	MerkleSiblings  [][32]byte `json:"merkle_siblings"`
	MerklePositions []bool     `json:"merkle_positions"` // true when sibling is on the right
}

// ConfidentialSolvencyProof proves in zero knowledge that total reserve assets minus total customer
// liabilities meets or exceeds MinBufferMinor without revealing any individual balance or the surplus.
type ConfidentialSolvencyProof struct {
	RangeBits            int          `json:"range_bits"`
	MinBufferMinor       int64        `json:"min_buffer_minor"`
	AssetCommitments     []ECPoint    `json:"asset_commitments"`
	LiabilityCommitments []ECPoint    `json:"liability_commitments"`
	LiabilityMerkleRoot  [32]byte     `json:"liability_merkle_root"`
	AssetRangeProofs     []RangeProof `json:"asset_range_proofs"`
	LiabilityRangeProofs []RangeProof `json:"liability_range_proofs"`
	SurplusCommitment    ECPoint      `json:"surplus_commitment"`
	SurplusRangeProof    RangeProof   `json:"surplus_range_proof"`
}

func liabilityLeafHash(idx int, comm ECPoint) [32]byte {
	h := sha256.New()
	h.Write([]byte("rawgo-zkp-liability-leaf-v1"))
	var idxBuf [8]byte
	binary.BigEndian.PutUint64(idxBuf[:], uint64(idx))
	h.Write(idxBuf[:])
	writePointToHash(h, comm)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func merkleParentHash(left, right [32]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("rawgo-zkp-liability-node-v1"))
	h.Write(left[:])
	h.Write(right[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func buildLiabilityMerkleTree(comms []ECPoint) ([32]byte, [][][32]byte, [][]bool) {
	if len(comms) == 0 {
		return sha256.Sum256([]byte("rawgo-zkp-liability-empty-v1")), nil, nil
	}
	leaves := make([][32]byte, len(comms))
	for i, c := range comms {
		leaves[i] = liabilityLeafHash(i, c)
	}
	siblings := make([][][32]byte, len(comms))
	positions := make([][]bool, len(comms))

	// Track which original leaves sit under each node at the current tree level
	groups := make([][]int, len(comms))
	for i := range comms {
		groups[i] = []int{i}
	}
	cur := leaves

	for len(cur) > 1 {
		if len(cur)%2 == 1 {
			cur = append(cur, cur[len(cur)-1])
			groups = append(groups, nil)
		}
		next := make([][32]byte, len(cur)/2)
		nextGroups := make([][]int, len(cur)/2)
		for p := 0; p < len(cur); p += 2 {
			leftHash, rightHash := cur[p], cur[p+1]
			next[p/2] = merkleParentHash(leftHash, rightHash)
			for _, origIdx := range groups[p] {
				siblings[origIdx] = append(siblings[origIdx], rightHash)
				positions[origIdx] = append(positions[origIdx], true)
			}
			for _, origIdx := range groups[p+1] {
				siblings[origIdx] = append(siblings[origIdx], leftHash)
				positions[origIdx] = append(positions[origIdx], false)
			}
			merged := make([]int, 0, len(groups[p])+len(groups[p+1]))
			merged = append(merged, groups[p]...)
			merged = append(merged, groups[p+1]...)
			nextGroups[p/2] = merged
		}
		cur = next
		groups = nextGroups
	}
	return cur[0], siblings, positions
}

// ProveConfidentialSolvency generates a zero-knowledge Proof-of-Reserves proving:
//  1. Every asset balance a_i in [0, 2^rangeBits) and every customer liability l_j in [0, 2^rangeBits)
//     (preventing negative-liability inflation attacks).
//  2. Delta = sum(a_i) - sum(l_j) >= minBufferMinor >= 0 (specifically Delta - minBufferMinor in [0, 2^rangeBits)).
//  3. Individual customer liability commitments are anchored in LiabilityMerkleRoot with private openings.
func ProveConfidentialSolvency(assetsMinor []int64, liabilitiesMinor []int64, minBufferMinor int64, rangeBits int) (*ConfidentialSolvencyProof, []LiabilityInclusionOpening, error) {
	initPedersenP256()
	if rangeBits <= 0 {
		rangeBits = 64
	}
	if rangeBits > 128 || minBufferMinor < 0 {
		return nil, nil, ErrRangeOutOfBounds
	}
	if len(assetsMinor) == 0 {
		return nil, nil, ErrInsolventReserves
	}

	n := pedersenParams.N
	sumAssets := new(big.Int)
	sumAssetBlind := new(big.Int)

	assetComms := make([]ECPoint, len(assetsMinor))
	assetProofs := make([]RangeProof, len(assetsMinor))
	for i, a := range assetsMinor {
		if a < 0 {
			return nil, nil, ErrRangeOutOfBounds
		}
		aBig := big.NewInt(a)
		if aBig.BitLen() > rangeBits {
			return nil, nil, ErrRangeOutOfBounds
		}
		rA, err := randomScalarN()
		if err != nil {
			return nil, nil, err
		}
		rp, err := ProveRange(aBig, rA, rangeBits)
		if err != nil {
			return nil, nil, err
		}
		assetComms[i] = rp.Commitment
		assetProofs[i] = *rp
		sumAssets.Add(sumAssets, aBig)
		sumAssetBlind.Add(sumAssetBlind, rA)
		sumAssetBlind.Mod(sumAssetBlind, n)
	}

	sumLiabs := new(big.Int)
	sumLiabBlind := new(big.Int)
	liabComms := make([]ECPoint, len(liabilitiesMinor))
	liabBlindings := make([]*big.Int, len(liabilitiesMinor))
	liabProofs := make([]RangeProof, len(liabilitiesMinor))

	for j, l := range liabilitiesMinor {
		if l < 0 {
			return nil, nil, ErrRangeOutOfBounds
		}
		lBig := big.NewInt(l)
		if lBig.BitLen() > rangeBits {
			return nil, nil, ErrRangeOutOfBounds
		}
		rL, err := randomScalarN()
		if err != nil {
			return nil, nil, err
		}
		rp, err := ProveRange(lBig, rL, rangeBits)
		if err != nil {
			return nil, nil, err
		}
		liabComms[j] = rp.Commitment
		liabBlindings[j] = rL
		liabProofs[j] = *rp
		sumLiabs.Add(sumLiabs, lBig)
		sumLiabBlind.Add(sumLiabBlind, rL)
		sumLiabBlind.Mod(sumLiabBlind, n)
	}

	// Delta = sum(a_i) - sum(l_j); AdjustedSurplus = Delta - minBufferMinor
	delta := new(big.Int).Sub(sumAssets, sumLiabs)
	minBufBig := big.NewInt(minBufferMinor)
	adjustedSurplus := new(big.Int).Sub(delta, minBufBig)
	if adjustedSurplus.Sign() < 0 {
		return nil, nil, ErrInsolventReserves
	}
	if adjustedSurplus.BitLen() > rangeBits {
		return nil, nil, ErrRangeOutOfBounds
	}

	// Homomorphic blinding for C_Assets - C_Liabilities - minBufferMinor*G is (sumAssetBlind - sumLiabBlind) mod N
	surplusBlind := new(big.Int).Sub(sumAssetBlind, sumLiabBlind)
	surplusBlind.Mod(surplusBlind, n)

	surplusProof, err := ProveRange(adjustedSurplus, surplusBlind, rangeBits)
	if err != nil {
		return nil, nil, err
	}

	merkleRoot, sibs, pos := buildLiabilityMerkleTree(liabComms)
	openings := make([]LiabilityInclusionOpening, len(liabilitiesMinor))
	for j, l := range liabilitiesMinor {
		openings[j] = LiabilityInclusionOpening{
			CustomerIndex:   j,
			BalanceMinor:    l,
			Blinding:        new(big.Int).Set(liabBlindings[j]),
			Commitment:      clonePoint(liabComms[j]),
			LeafHash:        liabilityLeafHash(j, liabComms[j]),
			MerkleSiblings:  sibs[j],
			MerklePositions: pos[j],
		}
	}

	return &ConfidentialSolvencyProof{
		RangeBits:            rangeBits,
		MinBufferMinor:       minBufferMinor,
		AssetCommitments:     assetComms,
		LiabilityCommitments: liabComms,
		LiabilityMerkleRoot:  merkleRoot,
		AssetRangeProofs:     assetProofs,
		LiabilityRangeProofs: liabProofs,
		SurplusCommitment:    surplusProof.Commitment,
		SurplusRangeProof:    *surplusProof,
	}, openings, nil
}

// VerifyConfidentialSolvency verifies a ConfidentialSolvencyProof without learning any asset balance,
// liability balance, or the exact reserve surplus.
func VerifyConfidentialSolvency(proof *ConfidentialSolvencyProof) error {
	initPedersenP256()
	if err := VerifyGeneratorsIndependent(); err != nil {
		return err
	}
	if proof == nil || proof.RangeBits <= 0 || proof.RangeBits > 128 || proof.MinBufferMinor < 0 {
		return ErrInvalidSolvencyProof
	}
	if len(proof.AssetCommitments) == 0 || len(proof.AssetCommitments) != len(proof.AssetRangeProofs) {
		return ErrInvalidSolvencyProof
	}
	if len(proof.LiabilityCommitments) != len(proof.LiabilityRangeProofs) {
		return ErrInvalidSolvencyProof
	}

	totalAssetsComm := ECPoint{}
	for i, ac := range proof.AssetCommitments {
		if err := VerifyRange(ac, proof.RangeBits, &proof.AssetRangeProofs[i]); err != nil {
			return ErrInvalidSolvencyProof
		}
		totalAssetsComm = pointAddRaw(totalAssetsComm, ac)
	}

	totalLiabsComm := ECPoint{}
	for j, lc := range proof.LiabilityCommitments {
		if err := VerifyRange(lc, proof.RangeBits, &proof.LiabilityRangeProofs[j]); err != nil {
			return ErrInvalidSolvencyProof
		}
		totalLiabsComm = pointAddRaw(totalLiabsComm, lc)
	}

	expectedRoot, _, _ := buildLiabilityMerkleTree(proof.LiabilityCommitments)
	if expectedRoot != proof.LiabilityMerkleRoot {
		return ErrInvalidSolvencyProof
	}

	// Expected surplus commitment: sum(C_{A,i}) - sum(C_{L,j}) - MinBufferMinor*G
	netDeltaComm := pointAddRaw(totalAssetsComm, pointNeg(totalLiabsComm))
	minBufG := scalarMultBaseG(big.NewInt(proof.MinBufferMinor))
	expectedSurplusComm := pointAddRaw(netDeltaComm, pointNeg(minBufG))

	if !expectedSurplusComm.Equal(proof.SurplusCommitment) {
		return ErrInvalidSolvencyProof
	}
	if err := VerifyRange(expectedSurplusComm, proof.RangeBits, &proof.SurplusRangeProof); err != nil {
		return ErrInvalidSolvencyProof
	}
	return nil
}

// VerifyCustomerLiabilityInclusion verifies that a customer's secret balance & blinding open
// their Pedersen commitment and that the commitment is anchored in merkleRoot.
func VerifyCustomerLiabilityInclusion(merkleRoot [32]byte, opening LiabilityInclusionOpening) error {
	if opening.CustomerIndex < 0 || opening.BalanceMinor < 0 || opening.Blinding == nil {
		return ErrInvalidLiabilityLeaf
	}
	if len(opening.MerkleSiblings) != len(opening.MerklePositions) {
		return ErrInvalidLiabilityLeaf
	}
	if !PedersenVerifyOpening(opening.Commitment, big.NewInt(opening.BalanceMinor), opening.Blinding) {
		return ErrInvalidLiabilityLeaf
	}
	expectedLeaf := liabilityLeafHash(opening.CustomerIndex, opening.Commitment)
	if expectedLeaf != opening.LeafHash {
		return ErrInvalidLiabilityLeaf
	}
	cur := expectedLeaf
	for i, sib := range opening.MerkleSiblings {
		if opening.MerklePositions[i] {
			cur = merkleParentHash(cur, sib)
		} else {
			cur = merkleParentHash(sib, cur)
		}
	}
	if cur != merkleRoot {
		return ErrInvalidLiabilityLeaf
	}
	return nil
}
