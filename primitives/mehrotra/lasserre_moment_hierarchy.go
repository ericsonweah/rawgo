package mehrotra

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// MultiMonomialTerm represents Coeff * prod_{i=0}^{n-1} x_i^{Exponents[i]} in an n-variate polynomial.
type MultiMonomialTerm struct {
	Exponents []int   `json:"exponents"`
	Coeff     float64 `json:"coeff"`
}

// MultivariatePoly represents a real n-variate polynomial p(x) = sum_t Terms[t].Coeff * x^{Terms[t].Exponents}.
type MultivariatePoly struct {
	NumVars int                 `json:"num_vars"`
	Terms   []MultiMonomialTerm `json:"terms"`
}

// SemialgebraicConstraint represents a polynomial inequality constraint g_j(x) >= 0 defining a
// basic closed semialgebraic set K = {x in R^n : g_j(x) >= 0, j = 1..m}.
type SemialgebraicConstraint struct {
	Name string           `json:"name"`
	Poly MultivariatePoly `json:"poly"`
}

// LasserreHierarchyRequest configures Jean-Bernard Lasserre's (2001) Order-d Moment-SOS Dual
// Hierarchy and Curto-Fialkow / Henrion-Lasserre (2005) GNS global minimizer extraction for
// polynomial optimization over a basic closed semialgebraic set:
//
//	minimize    p(x)
//	subject to  g_j(x) >= 0   (j = 1..m),   x in R^n.
type LasserreHierarchyRequest struct {
	Objective     MultivariatePoly          `json:"objective"`
	Constraints   []SemialgebraicConstraint `json:"constraints,omitempty"`
	Order         int                       `json:"order,omitempty"`          // relaxation order d >= max(ceil(deg(p)/2), d_K); defaults to minimal valid order
	RankTolerance float64                   `json:"rank_tolerance,omitempty"` // relative eigenvalue threshold for Curto-Fialkow rank test (default 1e-4)
	Tolerance     float64                   `json:"tolerance,omitempty"`      // primal-dual SDP KKT tolerance (default 1e-9)
	MaxIterations int                       `json:"max_iterations,omitempty"` // primal-dual SDP iteration cap (default 140)
}

// LasserreHierarchyResult summarizes the optimal primal Putinar SOS certificate, dual Lasserre
// pseudo-moment sequence y*, moment/localizing matrices, Curto-Fialkow flat-extension rank test,
// and Henrion-Lasserre GNS extracted global minimizers.
type LasserreHierarchyResult struct {
	NumVars                   int           `json:"num_vars"`
	Order                     int           `json:"order"`
	DegreeOffsetDK            int           `json:"degree_offset_dk"`
	BasisD                    [][]int       `json:"basis_d"`
	Basis2D                   [][]int       `json:"basis_2d"`
	PseudoMoments             []float64     `json:"pseudo_moments"`
	MomentLowerBound          float64       `json:"moment_lower_bound"`
	SOSLowerBound             float64       `json:"sos_lower_bound"`
	HierarchyDualityGap       float64       `json:"hierarchy_duality_gap"`
	MomentMatrixMd            [][]float64   `json:"moment_matrix_md"`
	BaseMomentMatrix          [][]float64   `json:"base_moment_matrix"`
	LocalizingMatrices        [][][]float64 `json:"localizing_matrices,omitempty"`
	SOSGramQ0                 [][]float64   `json:"sos_gram_q0"`
	SOSLocalizingGrams        [][][]float64 `json:"sos_localizing_grams,omitempty"`
	MaxPutinarCoeffError      float64       `json:"max_putinar_coeff_error"`
	MomentEigenvalues         []float64     `json:"moment_eigenvalues"`
	BaseMomentEigenvalues     []float64     `json:"base_moment_eigenvalues"`
	RankMd                    int           `json:"rank_md"`
	RankMBase                 int           `json:"rank_m_base"`
	FlatExtensionCertified    bool          `json:"flat_extension_certified"`
	ExtractedMinimizers       [][]float64   `json:"extracted_minimizers,omitempty"`
	AtomicWeights             []float64     `json:"atomic_weights,omitempty"`
	MinimizerObjectives       []float64     `json:"minimizer_objectives,omitempty"`
	MinConstraintSlack        float64       `json:"min_constraint_slack"`
	MomentPSDVerified         bool          `json:"moment_psd_verified"`
	GlobalOptimalityCertified bool          `json:"global_optimality_certified"`
	SDPResult                 SDPResult     `json:"sdp_result"`
}

func encodeMultiExponentKey(exps []int) string {
	small := true
	for _, e := range exps {
		if e < 0 || e > 250 {
			small = false
			break
		}
	}
	if small {
		buf := make([]byte, len(exps))
		for i, e := range exps {
			buf[i] = byte(e)
		}
		return string(buf)
	}
	var sb strings.Builder
	for i, e := range exps {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.Itoa(e))
	}
	return sb.String()
}

func totalMultiDegree(exps []int) int {
	var s int
	for _, e := range exps {
		s += e
	}
	return s
}

// compareMultiGradedLex orders multi-indices by ascending total degree |alpha|, breaking ties
// by placing higher leading-variable exponents first:
// e.g. for n=2: (0,0), (1,0), (0,1), (2,0), (1,1), (0,2).
func compareMultiGradedLex(a, b []int) int {
	da := totalMultiDegree(a)
	db := totalMultiDegree(b)
	if da != db {
		if da < db {
			return -1
		}
		return 1
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] > b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// CanonicalizeMultivariatePoly validates an n-variate polynomial, merges duplicate exponent
// tuples, drops near-zero terms (|coeff| <= 1e-15), and sorts terms in graded lexicographic order.
func CanonicalizeMultivariatePoly(p MultivariatePoly) (MultivariatePoly, error) {
	if p.NumVars <= 0 {
		return MultivariatePoly{}, ErrInvalidProgram
	}
	type accumEntry struct {
		exps  []int
		coeff float64
	}
	merged := make(map[string]*accumEntry, len(p.Terms))
	for _, t := range p.Terms {
		if len(t.Exponents) != p.NumVars || math.IsNaN(t.Coeff) || math.IsInf(t.Coeff, 0) {
			return MultivariatePoly{}, ErrInvalidProgram
		}
		for _, e := range t.Exponents {
			if e < 0 {
				return MultivariatePoly{}, ErrInvalidProgram
			}
		}
		if t.Coeff == 0 {
			continue
		}
		key := encodeMultiExponentKey(t.Exponents)
		if cur, ok := merged[key]; ok {
			cur.coeff += t.Coeff
		} else {
			expsCopy := make([]int, p.NumVars)
			copy(expsCopy, t.Exponents)
			merged[key] = &accumEntry{exps: expsCopy, coeff: t.Coeff}
		}
	}
	terms := make([]MultiMonomialTerm, 0, len(merged))
	for _, entry := range merged {
		if math.Abs(entry.coeff) > 1e-15 {
			terms = append(terms, MultiMonomialTerm{
				Exponents: entry.exps,
				Coeff:     entry.coeff,
			})
		}
	}
	sort.Slice(terms, func(i, j int) bool {
		return compareMultiGradedLex(terms[i].Exponents, terms[j].Exponents) < 0
	})
	return MultivariatePoly{
		NumVars: p.NumVars,
		Terms:   terms,
	}, nil
}

// MultivariatePolyDegree returns the total degree of p (0 for zero or constant polynomials).
func MultivariatePolyDegree(p MultivariatePoly) int {
	maxDeg := 0
	for _, t := range p.Terms {
		if math.Abs(t.Coeff) <= 1e-15 {
			continue
		}
		if d := totalMultiDegree(t.Exponents); d > maxDeg {
			maxDeg = d
		}
	}
	return maxDeg
}

// EvalMultivariatePoly evaluates p(x) at x in R^{p.NumVars}.
func EvalMultivariatePoly(p MultivariatePoly, x []float64) float64 {
	if p.NumVars <= 0 || len(x) < p.NumVars {
		return math.NaN()
	}
	var sum float64
	for _, t := range p.Terms {
		if t.Coeff == 0 || len(t.Exponents) < p.NumVars {
			continue
		}
		prod := t.Coeff
		for i := 0; i < p.NumVars; i++ {
			exp := t.Exponents[i]
			if exp == 0 {
				continue
			}
			base := x[i]
			if base == 0 {
				prod = 0
				break
			}
			// Exponentiation by squaring for integer exponent >= 1.
			var pwr float64 = 1.0
			b := base
			e := exp
			for e > 0 {
				if e&1 == 1 {
					pwr *= b
				}
				b *= b
				e >>= 1
			}
			prod *= pwr
		}
		sum += prod
	}
	return sum
}

func lasserreBinom(n, k int) (int, bool) {
	if k < 0 || k > n {
		return 0, false
	}
	if k == 0 || k == n {
		return 1, true
	}
	if k > n-k {
		k = n - k
	}
	res := 1
	for i := 1; i <= k; i++ {
		if res > (math.MaxInt/2)/(n-k+i) {
			return 0, false
		}
		res = res * (n - k + i) / i
	}
	return res, true
}

func buildMultiGradedLexBasis(n, maxDeg int) [][]int {
	cnt, ok := lasserreBinom(n+maxDeg, maxDeg)
	if !ok {
		cnt = 64
	}
	out := make([][]int, 0, cnt)
	cur := make([]int, n)
	var rec func(varIdx, rem int)
	rec = func(varIdx, rem int) {
		if varIdx == n-1 {
			cur[varIdx] = rem
			cp := make([]int, n)
			copy(cp, cur)
			out = append(out, cp)
			return
		}
		for v := rem; v >= 0; v-- {
			cur[varIdx] = v
			rec(varIdx+1, rem-v)
		}
	}
	for deg := 0; deg <= maxDeg; deg++ {
		rec(0, deg)
	}
	return out
}

func numericalPSDMatrixRank(eigs []float64, relTol float64) int {
	if len(eigs) == 0 {
		return 0
	}
	maxEig := 1.0
	if top := eigs[len(eigs)-1]; top > maxEig {
		maxEig = top
	}
	cutoff := relTol * maxEig
	rank := 0
	for _, lam := range eigs {
		if lam > cutoff {
			rank++
		}
	}
	return rank
}

func cloneBasisPrefix(src [][]int, length int) [][]int {
	out := make([][]int, length)
	for i := 0; i < length; i++ {
		cp := make([]int, len(src[i]))
		copy(cp, src[i])
		out[i] = cp
	}
	return out
}

func canPackMultiRadix(n, maxExp int) (uint64, bool) {
	if n <= 0 || maxExp < 0 {
		return 0, false
	}
	base := uint64(maxExp + 1)
	if base <= 1 {
		return 2, true
	}
	prod := uint64(1)
	for i := 0; i < n; i++ {
		if prod > math.MaxUint64/base {
			return 0, false
		}
		prod *= base
	}
	return base, true
}

func packMultiRadix(exps []int, base uint64) uint64 {
	var key uint64
	for _, e := range exps {
		key = key*base + uint64(e)
	}
	return key
}

func buildMultiBasisLookup(basis [][]int, n, maxDeg int) func(exps []int) (int, bool) {
	if base, ok := canPackMultiRadix(n, maxDeg); ok {
		table := make(map[uint64]int, len(basis))
		for idx, exps := range basis {
			table[packMultiRadix(exps, base)] = idx
		}
		return func(exps []int) (int, bool) {
			for _, e := range exps {
				if e < 0 || e > maxDeg {
					return 0, false
				}
			}
			idx, exists := table[packMultiRadix(exps, base)]
			return idx, exists
		}
	}
	strTable := make(map[string]int, len(basis))
	for idx, exps := range basis {
		strTable[encodeMultiExponentKey(exps)] = idx
	}
	return func(exps []int) (int, bool) {
		idx, exists := strTable[encodeMultiExponentKey(exps)]
		return idx, exists
	}
}
// SolveLasserreMomentHierarchy solves the Order-d Lasserre (2001) Moment / Putinar (1993) SOS
// primal-dual semidefinite relaxation in a single interior-point SDP call, certifies Curto-Fialkow
// flat extension rank(M_d(y*)) == rank(M_{d - d_K}(y*)), and extracts global minimizers via
// Henrion-Lasserre (2005) symmetric Gelfand-Naimark-Segal (GNS) multiplication operators.
func SolveLasserreMomentHierarchy(req LasserreHierarchyRequest) (LasserreHierarchyResult, error) {
	pCanon, err := CanonicalizeMultivariatePoly(req.Objective)
	if err != nil {
		return LasserreHierarchyResult{}, err
	}
	n := pCanon.NumVars
	degP := MultivariatePolyDegree(pCanon)

	numConstraints := len(req.Constraints)
	gCanon := make([]MultivariatePoly, numConstraints)
	gScales := make([]float64, numConstraints)
	dJs := make([]int, numConstraints)
	dK := 1

	for j := 0; j < numConstraints; j++ {
		if req.Constraints[j].Poly.NumVars != n {
			return LasserreHierarchyResult{}, ErrInvalidProgram
		}
		gc, gErr := CanonicalizeMultivariatePoly(req.Constraints[j].Poly)
		if gErr != nil {
			return LasserreHierarchyResult{}, gErr
		}
		degG := MultivariatePolyDegree(gc)
		if degG == 0 {
			var c0 float64
			if len(gc.Terms) > 0 {
				c0 = gc.Terms[0].Coeff
			}
			if c0 < -1e-12 {
				return LasserreHierarchyResult{}, ErrNonConvergent
			}
			dJs[j] = 0
		} else {
			dJs[j] = (degG + 1) / 2
			if dJs[j] > dK {
				dK = dJs[j]
			}
		}
		var maxAbsG float64
		for _, t := range gc.Terms {
			if a := math.Abs(t.Coeff); a > maxAbsG {
				maxAbsG = a
			}
		}
		if maxAbsG <= 1e-15 {
			maxAbsG = 1.0
		}
		gCanon[j] = gc
		gScales[j] = maxAbsG
	}

	minOrder := dK
	if halfP := (degP + 1) / 2; halfP > minOrder {
		minOrder = halfP
	}
	if req.Order < 0 {
		return LasserreHierarchyResult{}, ErrInvalidProgram
	}
	d := req.Order
	if d == 0 {
		d = minOrder
	}
	if 2*d < degP || d < dK {
		return LasserreHierarchyResult{}, fmt.Errorf(
			"%w: Lasserre order d=%d insufficient for deg(p)=%d and d_K=%d (require d >= %d)",
			ErrInvalidProgram, d, degP, dK, minOrder,
		)
	}

	s2d, ok2d := lasserreBinom(n+2*d, 2*d)
	sd, okD := lasserreBinom(n+d, d)
	if !ok2d || !okD || s2d > 4000 {
		return LasserreHierarchyResult{}, fmt.Errorf("%w: Lasserre moment basis size exceeds tractable dense SDP limit", ErrInvalidProgram)
	}
	sBase, _ := lasserreBinom(n+d-dK, d-dK)
	sPrev, _ := lasserreBinom(n+d-1, d-1)

	basis2D := buildMultiGradedLexBasis(n, 2*d)
	lookupMono := buildMultiBasisLookup(basis2D, n, 2*d)

	// Precompute addition table sumIdx[beta][gamma] = index(beta + gamma) for beta, gamma in B_d.
	sumExps := make([]int, n)
	sumIdx := make([][]int, sd)
	sumIdxBuf := make([]int, sd*sd)
	for b := 0; b < sd; b++ {
		sumIdx[b] = sumIdxBuf[b*sd : (b+1)*sd]
	}
	for b := 0; b < sd; b++ {
		bb := basis2D[b]
		for g := b; g < sd; g++ {
			gg := basis2D[g]
			for i := 0; i < n; i++ {
				sumExps[i] = bb[i] + gg[i]
			}
			idx, _ := lookupMono(sumExps)
			sumIdx[b][g] = idx
			sumIdx[g][b] = idx
		}
	}

	// Extract objective coefficients p_alpha across B_{2d}.
	pVec := make([]float64, s2d)
	for _, t := range pCanon.Terms {
		idx, exists := lookupMono(t.Exponents)
		if !exists {
			return LasserreHierarchyResult{}, ErrInvalidProgram
		}
		pVec[idx] = t.Coeff
	}
	p0 := pVec[0]

	// Determine objective scaling s_p = max_{alpha != 0} |p_alpha| for scale-invariant SDP conditioning.
	var maxNonConstP float64
	for alpha := 1; alpha < s2d; alpha++ {
		if a := math.Abs(pVec[alpha]); a > maxNonConstP {
			maxNonConstP = a
		}
	}
	objScale := 1.0
	if maxNonConstP > 1e-12 {
		objScale = maxNonConstP
	}

	// Assemble block-diagonal Putinar SOS / Lasserre Moment SDP structure:
	//   Blocks = [s(d), s(d - d_1), ..., s(d - d_m)]
	//   Primal X = blkdiag(Q_0, Q_1, ..., Q_m) >=_PSD 0:
	//     minimize    <A_0, X>
	//     subject to  <A_alpha, X> = p_tilde_alpha   for alpha in B_{2d} \ {0}
	//   Dual multipliers w_alpha (alpha != 0) give exact Lasserre pseudo-moments:
	//     y_0 = 1,   y_alpha = -w_alpha,
	//     Z = A_0 - sum_{alpha != 0} w_alpha A_alpha = blkdiag(M_d(y), M_{d-d_1}(g_tilde_1 y), ...) >=_PSD 0.
	blocks := make([]int, 1+numConstraints)
	offsets := make([]int, 1+numConstraints)
	blocks[0] = sd
	totalDim := sd
	for j := 0; j < numConstraints; j++ {
		sj, _ := lasserreBinom(n+d-dJs[j], d-dJs[j])
		offsets[1+j] = totalDim
		blocks[1+j] = sj
		totalDim += sj
	}

	// Allocate A_alpha matrices for all alpha in 0 .. s(2d)-1 (A_0 becomes C; A_1..A_{s2d-1} are constraints).
	aAll := make([][][]float64, s2d)
	for alpha := 0; alpha < s2d; alpha++ {
		aAll[alpha] = allocMatrix(totalDim)
	}

	// Block 0: [A_alpha^{(0)}]_{beta, gamma} = 1_{beta + gamma == alpha} for beta, gamma in B_d.
	for b := 0; b < sd; b++ {
		for g := 0; g < sd; g++ {
			alpha := sumIdx[b][g]
			aAll[alpha][b][g] += 1.0
		}
	}

	// Blocks 1..m: [A_alpha^{(j)}]_{beta, gamma} = g_tilde_{j, alpha - beta - gamma} for beta, gamma in B_{d - d_j}.
	pureTopCoveredByConstraints := make([]bool, n)
	pureTopIdx := make([]int, n)
	for i := 0; i < n; i++ {
		for k := 0; k < n; k++ {
			sumExps[k] = 0
		}
		sumExps[i] = 2 * d
		pureTopIdx[i], _ = lookupMono(sumExps)
	}

	for j := 0; j < numConstraints; j++ {
		off := offsets[1+j]
		sj := blocks[1+j]
		invScale := 1.0 / gScales[j]
		for _, term := range gCanon[j].Terms {
			scaledCoeff := term.Coeff * invScale
			if math.Abs(scaledCoeff) <= 1e-16 {
				continue
			}
			for b := 0; b < sj; b++ {
				bb := basis2D[b]
				for g := b; g < sj; g++ {
					gg := basis2D[g]
					for i := 0; i < n; i++ {
						sumExps[i] = bb[i] + gg[i] + term.Exponents[i]
					}
					alpha, ok := lookupMono(sumExps)
					if !ok {
						continue
					}
					aAll[alpha][off+b][off+g] += scaledCoeff
					if b != g {
						aAll[alpha][off+g][off+b] += scaledCoeff
					}
					for i := 0; i < n; i++ {
						if alpha == pureTopIdx[i] {
							pureTopCoveredByConstraints[i] = true
						}
					}
				}
			}
		}
	}

	bSDP := make([]float64, s2d-1)
	for alpha := 1; alpha < s2d; alpha++ {
		bSDP[alpha-1] = pVec[alpha] / objScale
	}

	// If an unconstrained or non-Archimedean polynomial omits a pure top-degree power x_i^{2d}
	// (so Q_0 would lack strict interior on its x_i^d diagonal and y_{2d*e_i} would be unbounded
	// along the zero-cost dual ray), apply a small coercive stabilization 1e-5 on x_i^{2d}
	// paired with a tightened KKT tolerance <= 1e-11 so null eigenvalues mu/eps stay << 1e-5.
	const coerciveTopEps = 1e-5
	coerciveStabilized := false
	for i := 0; i < n; i++ {
		tIdx := pureTopIdx[i]
		if !pureTopCoveredByConstraints[i] && math.Abs(bSDP[tIdx-1]) <= 1e-15 {
			bSDP[tIdx-1] = coerciveTopEps
			coerciveStabilized = true
		}
	}

	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-9
	}
	if coerciveStabilized && tol > 1e-11 {
		tol = 1e-11
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 140
	}
	rankTol := req.RankTolerance
	if rankTol <= 0 {
		rankTol = 1e-4
	}

	sdpRes, err := SolveSDP(SDPRequest{
		C:             aAll[0],
		A:             aAll[1:],
		B:             bSDP,
		Blocks:        blocks,
		MaxIterations: maxIter,
		Tolerance:     tol,
	})
	if err != nil {
		return LasserreHierarchyResult{}, err
	}

	// Recover exact Lasserre pseudo-moment vector y* in R^{B_{2d}} (y*_0 = 1, y*_alpha = -w*_alpha).
	yStar := make([]float64, s2d)
	yStar[0] = 1.0
	for alpha := 1; alpha < s2d; alpha++ {
		yStar[alpha] = -sdpRes.DualY[alpha-1]
	}

	sosBound := p0 - objScale*sdpRes.PrimalObjective
	momBound := p0 - objScale*sdpRes.DualObjective
	gapHierarchy := math.Abs(momBound - sosBound)

	// Assemble exact Moment Matrix M_d(y*), truncated Base Moment Matrix M_{d - d_K}(y*),
	// and Localizing Matrices M_{d - d_j}(g_j y*) directly from y*.
	mdMat := allocMatrix(sd)
	for b := 0; b < sd; b++ {
		for g := b; g < sd; g++ {
			val := yStar[sumIdx[b][g]]
			mdMat[b][g] = val
			mdMat[g][b] = val
		}
	}
	baseMat := allocMatrix(sBase)
	for b := 0; b < sBase; b++ {
		copy(baseMat[b], mdMat[b][:sBase])
	}

	locMats := make([][][]float64, numConstraints)
	for j := 0; j < numConstraints; j++ {
		sj := blocks[1+j]
		mj := allocMatrix(sj)
		for b := 0; b < sj; b++ {
			bb := basis2D[b]
			for g := b; g < sj; g++ {
				gg := basis2D[g]
				var acc float64
				for _, term := range gCanon[j].Terms {
					for i := 0; i < n; i++ {
						sumExps[i] = bb[i] + gg[i] + term.Exponents[i]
					}
					alpha, ok := lookupMono(sumExps)
					if ok {
						acc += term.Coeff * yStar[alpha]
					}
				}
				mj[b][g] = acc
				mj[g][b] = acc
			}
		}
		locMats[j] = mj
	}

	// Extract rescaled Putinar SOS Gram matrices Q_0* and Q_1*, ..., Q_m* and audit polynomial coefficients.
	q0Gram := allocMatrix(sd)
	for b := 0; b < sd; b++ {
		for g := 0; g < sd; g++ {
			q0Gram[b][g] = objScale * sdpRes.PrimalX[b][g]
		}
	}
	qLocGrams := make([][][]float64, numConstraints)
	for j := 0; j < numConstraints; j++ {
		off := offsets[1+j]
		sj := blocks[1+j]
		scaleJ := objScale / gScales[j]
		qj := allocMatrix(sj)
		for b := 0; b < sj; b++ {
			for g := 0; g < sj; g++ {
				qj[b][g] = scaleJ * sdpRes.PrimalX[off+b][off+g]
			}
		}
		qLocGrams[j] = qj
	}

	reconPoly := make([]float64, s2d)
	reconPoly[0] += sosBound
	for b := 0; b < sd; b++ {
		for g := 0; g < sd; g++ {
			reconPoly[sumIdx[b][g]] += q0Gram[b][g]
		}
	}
	for j := 0; j < numConstraints; j++ {
		sj := blocks[1+j]
		qj := qLocGrams[j]
		for _, term := range gCanon[j].Terms {
			for b := 0; b < sj; b++ {
				bb := basis2D[b]
				for g := 0; g < sj; g++ {
					gg := basis2D[g]
					for i := 0; i < n; i++ {
						sumExps[i] = bb[i] + gg[i] + term.Exponents[i]
					}
					if alpha, ok := lookupMono(sumExps); ok {
						reconPoly[alpha] += term.Coeff * qj[b][g]
					}
				}
			}
		}
	}
	var maxPutinarErr float64
	for alpha := 0; alpha < s2d; alpha++ {
		if diff := math.Abs(reconPoly[alpha] - pVec[alpha]); diff > maxPutinarErr {
			maxPutinarErr = diff
		}
	}

	// Spectral audit of M_d(y*), M_{d - d_K}(y*), and localizing matrices.
	eigsMd, _, err := SymmetricJacobiEigen(mdMat)
	if err != nil {
		return LasserreHierarchyResult{}, err
	}
	eigsBase, _, err := SymmetricJacobiEigen(baseMat)
	if err != nil {
		return LasserreHierarchyResult{}, err
	}
	momentPSD := len(eigsMd) > 0 && eigsMd[0] >= -1e-6
	for j := 0; j < numConstraints && momentPSD; j++ {
		locEigs, _, locErr := SymmetricJacobiEigen(locMats[j])
		if locErr != nil || (len(locEigs) > 0 && locEigs[0] < -1e-6*(1.0+gScales[j])) {
			momentPSD = false
		}
	}

	rankMd := numericalPSDMatrixRank(eigsMd, rankTol)
	rankMBase := numericalPSDMatrixRank(eigsBase, rankTol)
	flatCertified := rankMd == rankMBase && rankMd >= 1

	// Curto-Fialkow & Henrion-Lasserre (2005) Symmetric GNS Global Minimizer Extraction.
	var extracted [][]float64
	var atomicWeights []float64

	if rankMd == 1 {
		pt := make([]float64, n)
		for i := 0; i < n; i++ {
			// In graded-lex order of B_{2d} (d >= 1), index 1 + i is the unit exponent e_i.
			pt[i] = yStar[1+i]
		}
		extracted = [][]float64{pt}
		atomicWeights = []float64{1.0}
	} else if rankMd >= 2 && flatCertified && d >= 1 && sPrev >= rankMd {
		r := rankMd
		mPrev := allocMatrix(sPrev)
		for b := 0; b < sPrev; b++ {
			copy(mPrev[b], mdMat[b][:sPrev])
		}
		eigsPrev, vecsPrev, prevErr := SymmetricJacobiEigen(mPrev)
		if prevErr == nil && eigsPrev[sPrev-r] > 1e-12 {
			// Orthonormalize the GNS quotient space R[x]_{d-1} / ker(M_{d-1}(y*)) via W = U_r * Sigma_r^{-1/2}.
			wMat := make([][]float64, sPrev)
			for p := 0; p < sPrev; p++ {
				wMat[p] = make([]float64, r)
			}
			for k := 0; k < r; k++ {
				col := sPrev - r + k
				invSqrtSig := 1.0 / math.Sqrt(eigsPrev[col])
				for p := 0; p < sPrev; p++ {
					wMat[p][k] = vecsPrev[p][col] * invSqrtSig
				}
			}

			// Precompute shifted basis lookup shiftIdx[i][beta] = idx(beta + e_i) in B_d for beta in B_{d-1}.
			nOps := make([][][]float64, n)
			nComb := allocMatrix(r)

			for i := 0; i < n; i++ {
				mShift := allocMatrix(sPrev)
				for b := 0; b < sPrev; b++ {
					copy(sumExps, basis2D[b])
					sumExps[i]++
					bShifted, _ := lookupMono(sumExps)
					for g := b; g < sPrev; g++ {
						val := yStar[sumIdx[bShifted][g]]
						mShift[b][g] = val
						mShift[g][b] = val
					}
				}
				// N_{x_i} = W^T * M^{(x_i)}_{d-1}(y*) * W (r x r symmetric GNS multiplication operator).
				mw := make([][]float64, sPrev)
				for b := 0; b < sPrev; b++ {
					row := make([]float64, r)
					for p := 0; p < sPrev; p++ {
						v := mShift[b][p]
						if v == 0 {
							continue
						}
						wp := wMat[p]
						for k := 0; k < r; k++ {
							row[k] += v * wp[k]
						}
					}
					mw[b] = row
				}
				nXi := allocMatrix(r)
				for k1 := 0; k1 < r; k1++ {
					for k2 := k1; k2 < r; k2++ {
						var acc float64
						for b := 0; b < sPrev; b++ {
							acc += wMat[b][k1] * mw[b][k2]
						}
						nXi[k1][k2] = acc
						nXi[k2][k1] = acc
					}
				}
				nOps[i] = nXi

				muI := 1.0 + 0.3719*float64(i+1) + 0.0513*float64((i+1)*(i+1))
				for k1 := 0; k1 < r; k1++ {
					for k2 := 0; k2 < r; k2++ {
						nComb[k1][k2] += muI * nXi[k1][k2]
					}
				}
			}

			_, qComb, combErr := SymmetricJacobiEigen(nComb)
			if combErr == nil {
				// First-column GNS projection c0 = W^T * M_{d-1}(y*) * e_0 recovers atomic weights lambda_k = (q_k^T c0)^2.
				c0 := make([]float64, r)
				for k := 0; k < r; k++ {
					var acc float64
					for b := 0; b < sPrev; b++ {
						acc += wMat[b][k] * mPrev[b][0]
					}
					c0[k] = acc
				}

				type weightedAtom struct {
					pt     []float64
					weight float64
				}
				atoms := make([]weightedAtom, r)
				for k := 0; k < r; k++ {
					pt := make([]float64, n)
					for i := 0; i < n; i++ {
						nXi := nOps[i]
						var rayleigh float64
						for a := 0; a < r; a++ {
							qa := qComb[a][k]
							for b := 0; b < r; b++ {
								rayleigh += qa * nXi[a][b] * qComb[b][k]
							}
						}
						pt[i] = rayleigh
					}
					var proj float64
					for a := 0; a < r; a++ {
						proj += qComb[a][k] * c0[a]
					}
					atoms[k] = weightedAtom{pt: pt, weight: proj * proj}
				}

				sort.Slice(atoms, func(a, b int) bool {
					for i := 0; i < n; i++ {
						diff := atoms[a].pt[i] - atoms[b].pt[i]
						if math.Abs(diff) > 1e-9 {
							return diff < 0
						}
					}
					return false
				})
				extracted = make([][]float64, r)
				atomicWeights = make([]float64, r)
				for k := 0; k < r; k++ {
					extracted[k] = atoms[k].pt
					atomicWeights[k] = atoms[k].weight
				}
			}
		}
	}

	minSlack := 0.0
	if numConstraints > 0 && len(extracted) > 0 {
		minSlack = math.Inf(1)
	}
	minObjs := make([]float64, len(extracted))
	allAtomsOptimal := flatCertified && len(extracted) == rankMd && momentPSD && gapHierarchy < 1e-4

	for k, pt := range extracted {
		val := EvalMultivariatePoly(pCanon, pt)
		minObjs[k] = val
		objTol := 1e-3 * (1.0 + math.Abs(momBound))
		if math.Abs(val-momBound) > objTol {
			allAtomsOptimal = false
		}
		for j := 0; j < numConstraints; j++ {
			sv := EvalMultivariatePoly(gCanon[j], pt)
			if sv < minSlack {
				minSlack = sv
			}
			if sv < -1e-3*(1.0+gScales[j]) {
				allAtomsOptimal = false
			}
		}
	}

	return LasserreHierarchyResult{
		NumVars:                   n,
		Order:                     d,
		DegreeOffsetDK:            dK,
		BasisD:                    cloneBasisPrefix(basis2D, sd),
		Basis2D:                   cloneBasisPrefix(basis2D, s2d),
		PseudoMoments:             yStar,
		MomentLowerBound:          momBound,
		SOSLowerBound:             sosBound,
		HierarchyDualityGap:       gapHierarchy,
		MomentMatrixMd:            mdMat,
		BaseMomentMatrix:          baseMat,
		LocalizingMatrices:        locMats,
		SOSGramQ0:                 q0Gram,
		SOSLocalizingGrams:        qLocGrams,
		MaxPutinarCoeffError:      maxPutinarErr,
		MomentEigenvalues:         eigsMd,
		BaseMomentEigenvalues:     eigsBase,
		RankMd:                    rankMd,
		RankMBase:                 rankMBase,
		FlatExtensionCertified:    flatCertified,
		ExtractedMinimizers:       extracted,
		AtomicWeights:             atomicWeights,
		MinimizerObjectives:       minObjs,
		MinConstraintSlack:        minSlack,
		MomentPSDVerified:         momentPSD,
		GlobalOptimalityCertified: allAtomsOptimal,
		SDPResult:                 sdpRes,
	}, nil
}
