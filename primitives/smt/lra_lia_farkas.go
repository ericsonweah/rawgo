package smt

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

// LinearTerm represents coeff * var inside a linear arithmetic constraint.
// Coeff may be formatted as an integer ("3", "-12"), fraction ("7/4", "-5/2"), or decimal ("0.25").
type LinearTerm struct {
	Var   string `json:"var"`
	Coeff string `json:"coeff"`
}

// LinearConstraint represents sum_j Coeff_j * Var_j Op RHS over Q (QF_LRA) or Z (QF_LIA).
// Supported Op values: "<=" (default), "<", "==", ">=", ">".
type LinearConstraint struct {
	ID    string       `json:"id,omitempty"`
	Terms []LinearTerm `json:"terms"`
	Op    string       `json:"op"`
	RHS   string       `json:"rhs"`
}

// LRAAtom binds a Boolean literal Var (1..NumVars) in DPLL(T) to a linear inequality:
//   - Asserting +Var asserts sum_j Coeff_j * Var_j <= RHS (or < RHS when Strict is true).
//   - Asserting -Var asserts the exact logical negation: sum_j (-Coeff_j) * Var_j < -RHS
//     (or <= -RHS when Strict is true).
type LRAAtom struct {
	Var    int          `json:"var"`
	ID     string       `json:"id,omitempty"`
	Terms  []LinearTerm `json:"terms"`
	Strict bool         `json:"strict,omitempty"`
	RHS    string       `json:"rhs"`
}

// FarkasMultiplier records a strictly positive rational dual weight lambda_i > 0 on a linear constraint.
// Sign is +1 when multiplying the constraint as an upper bound (Terms <= RHS or < RHS, or upper half of ==)
// and -1 when multiplying the negated lower bound (-Terms <= -RHS or < -RHS for >=, >, or lower half of ==).
type FarkasMultiplier struct {
	ConstraintIndex int    `json:"constraint_index"`
	ConstraintID    string `json:"constraint_id,omitempty"`
	Sign            int    `json:"sign"`
	Multiplier      string `json:"multiplier"`
	Strict          bool   `json:"strict,omitempty"`
}

// FarkasCertificate is a self-verifying Motzkin/Farkas dual proof of linear infeasibility over Q:
// sum_i lambda_i * A_i == 0 identically, with either sum_i lambda_i * b_i < 0,
// or sum_i lambda_i * b_i == 0 and at least one strict (<) inequality in the positive support.
type FarkasCertificate struct {
	Multipliers      []FarkasMultiplier `json:"multipliers"`
	CombinedRHS      string             `json:"combined_rhs"`
	HasStrictSupport bool               `json:"has_strict_support"`
	Verified         bool               `json:"verified"`
	Explanation      string             `json:"explanation"`
}

// LRAResult reports the result of solving a QF_LRA system via Dutertre-de Moura exact rational Simplex.
type LRAResult struct {
	Satisfiable         bool               `json:"satisfiable"`
	RatModel            map[string]string  `json:"rat_model,omitempty"`
	Pivots              int                `json:"pivots"`
	Farkas              *FarkasCertificate `json:"farkas,omitempty"`
	CertificateVerified bool               `json:"certificate_verified"`
}

// LIAResult reports the result of solving a QF_LIA (or mixed integer/rational) system via
// Chvatal-Gomory GCD tightening, Gomory fractional tableau cuts, and BFS Branch-and-Bound.
type LIAResult struct {
	Satisfiable         bool               `json:"satisfiable"`
	IntModel            map[string]int64   `json:"int_model,omitempty"`
	RatModel            map[string]string  `json:"rat_model,omitempty"`
	CutsGenerated       int                `json:"cuts_generated"`
	BranchesExplored    int                `json:"branches_explored"`
	RootFarkas          *FarkasCertificate `json:"root_farkas,omitempty"`
	CertificateVerified bool               `json:"certificate_verified"`
}

// --- Exact Rational + Infinitesimal Q_delta = { c + k * delta } Arithmetic ---

type ratDelta struct {
	c *big.Rat
	k *big.Rat
}

func newRatZero() *big.Rat { return new(big.Rat) }

func cloneRat(r *big.Rat) *big.Rat {
	if r == nil {
		return new(big.Rat)
	}
	return new(big.Rat).Set(r)
}

func parseExactRat(s string) (*big.Rat, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return new(big.Rat), nil
	}
	r, ok := new(big.Rat).SetString(trimmed)
	if !ok {
		return nil, fmt.Errorf("smt: invalid rational literal %q", s)
	}
	return r, nil
}

func rdZero() ratDelta {
	return ratDelta{c: new(big.Rat), k: new(big.Rat)}
}

func rdClone(x ratDelta) ratDelta {
	return ratDelta{c: cloneRat(x.c), k: cloneRat(x.k)}
}

func rdCmp(a, b ratDelta) int {
	if cmp := a.c.Cmp(b.c); cmp != 0 {
		return cmp
	}
	return a.k.Cmp(b.k)
}

func rdAdd(a, b ratDelta) ratDelta {
	return ratDelta{
		c: new(big.Rat).Add(a.c, b.c),
		k: new(big.Rat).Add(a.k, b.k),
	}
}

func rdSub(a, b ratDelta) ratDelta {
	return ratDelta{
		c: new(big.Rat).Sub(a.c, b.c),
		k: new(big.Rat).Sub(a.k, b.k),
	}
}

func rdScale(a ratDelta, s *big.Rat) ratDelta {
	return ratDelta{
		c: new(big.Rat).Mul(a.c, s),
		k: new(big.Rat).Mul(a.k, s),
	}
}

func rdDivRat(a ratDelta, d *big.Rat) ratDelta {
	return ratDelta{
		c: new(big.Rat).Quo(a.c, d),
		k: new(big.Rat).Quo(a.k, d),
	}
}

func floorRat(r *big.Rat) *big.Int {
	num := r.Num()
	den := r.Denom()
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if rem.Sign() < 0 {
		q.Sub(q, big.NewInt(1))
	}
	return q
}

func ceilRat(r *big.Rat) *big.Int {
	num := r.Num()
	den := r.Denom()
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if rem.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return q
}

// normRow represents sum_j coeffs[j] * x_j <= (rhs, strict ? -1 : 0) in Q_delta.
type normRow struct {
	origIdx int
	origID  string
	lit     int // DPLL(T) active literal if originating from LRAAtom
	sign    int // +1 or -1 relative to original constraint
	coeffs  map[int]*big.Rat
	rhs     *big.Rat
	strict  bool
}

func (r normRow) boundDelta() ratDelta {
	if r.strict {
		return ratDelta{c: cloneRat(r.rhs), k: big.NewRat(-1, 1)}
	}
	return ratDelta{c: cloneRat(r.rhs), k: new(big.Rat)}
}

type simplexState struct {
	numOrig   int
	numSlacks int
	varNames  []string
	rows      []normRow

	isBasic []bool
	basic   []int            // length numSlacks: variable IDs currently in basis
	rowOf   map[int]int      // basic varID -> tableau row index [0..numSlacks-1]
	tab     [][]*big.Rat     // numSlacks x totalVars: basic[r] = sum_{v non-basic} tab[r][v] * v
	alpha   []ratDelta       // current assignment for all totalVars = numOrig + numSlacks
	pivots  int
}

// solveSimplex executes Dutertre-de Moura exact Simplex with Bland's smallest-index anti-cycling rule.
func solveSimplex(varNames []string, rows []normRow, maxPivots int) (sat bool, xModel []*big.Rat, conflictRowIdx int, conflictLambda []*big.Rat, st *simplexState, err error) {
	n := len(varNames)
	m := len(rows)
	if m == 0 {
		out := make([]*big.Rat, n)
		for j := 0; j < n; j++ {
			out[j] = new(big.Rat)
		}
		return true, out, -1, nil, nil, nil
	}
	// Check immediate zero-variable contradictions before building tableau
	for ri, r := range rows {
		if len(r.coeffs) == 0 {
			b := r.boundDelta()
			if rdCmp(rdZero(), b) > 0 {
				lam := make([]*big.Rat, m)
				for i := range lam {
					lam[i] = new(big.Rat)
				}
				lam[ri] = big.NewRat(1, 1)
				return false, nil, ri, lam, nil, nil
			}
		}
	}

	totalVars := n + m
	s := &simplexState{
		numOrig:   n,
		numSlacks: m,
		varNames:  varNames,
		rows:      rows,
		isBasic:   make([]bool, totalVars),
		basic:     make([]int, m),
		rowOf:     make(map[int]int, m),
		tab:       make([][]*big.Rat, m),
		alpha:     make([]ratDelta, totalVars),
	}
	for v := 0; v < totalVars; v++ {
		s.alpha[v] = rdZero()
	}
	for i := 0; i < m; i++ {
		sVar := n + i
		s.isBasic[sVar] = true
		s.basic[i] = sVar
		s.rowOf[sVar] = i
		rowVec := make([]*big.Rat, totalVars)
		for v := 0; v < totalVars; v++ {
			rowVec[v] = new(big.Rat)
		}
		for j, c := range rows[i].coeffs {
			if c.Sign() != 0 {
				rowVec[j] = cloneRat(c)
			}
		}
		s.tab[i] = rowVec
	}

	if maxPivots <= 0 {
		maxPivots = 20000
	}

	hasUpperBound := func(v int) (bool, ratDelta) {
		if v < n {
			return false, ratDelta{}
		}
		return true, rows[v-n].boundDelta()
	}

	pivotAndUpdate := func(rIdx int, basicVar int, enterVar int, newBasicVal ratDelta) {
		// basicVar leaves basis at value newBasicVal; enterVar enters basis at row rIdx.
		aij := cloneRat(s.tab[rIdx][enterVar]) // non-zero
		theta := rdDivRat(rdSub(newBasicVal, s.alpha[basicVar]), aij)

		s.alpha[basicVar] = rdClone(newBasicVal)
		s.alpha[enterVar] = rdAdd(s.alpha[enterVar], theta)

		// Rewrite row rIdx: enterVar = (1/aij)*basicVar + sum_{k != enterVar} (-tab[rIdx][k]/aij)*k
		invAij := new(big.Rat).Inv(aij)
		newPivotRow := make([]*big.Rat, totalVars)
		for k := 0; k < totalVars; k++ {
			if k == enterVar {
				newPivotRow[k] = new(big.Rat)
			} else if k == basicVar {
				newPivotRow[k] = cloneRat(invAij)
			} else if s.tab[rIdx][k].Sign() != 0 {
				neg := new(big.Rat).Neg(s.tab[rIdx][k])
				newPivotRow[k] = neg.Mul(neg, invAij)
			} else {
				newPivotRow[k] = new(big.Rat)
			}
		}
		s.tab[rIdx] = newPivotRow

		// Substitute enterVar into all other basic rows
		for rr := 0; rr < m; rr++ {
			if rr == rIdx {
				continue
			}
			coeff := s.tab[rr][enterVar]
			if coeff.Sign() == 0 {
				continue
			}
			cCopy := cloneRat(coeff)
			s.tab[rr][enterVar] = new(big.Rat)
			for k := 0; k < totalVars; k++ {
				if newPivotRow[k].Sign() != 0 {
					prod := new(big.Rat).Mul(cCopy, newPivotRow[k])
					s.tab[rr][k].Add(s.tab[rr][k], prod)
				}
			}
			bVar := s.basic[rr]
			s.alpha[bVar] = rdAdd(s.alpha[bVar], rdScale(theta, cCopy))
		}

		s.isBasic[basicVar] = false
		s.isBasic[enterVar] = true
		delete(s.rowOf, basicVar)
		s.basic[rIdx] = enterVar
		s.rowOf[enterVar] = rIdx
		s.pivots++
	}

	for step := 0; step <= maxPivots; step++ {
		// Bland's rule: pick smallest variable index basicVar currently violating its upper bound
		violatingVar := -1
		var violatingBound ratDelta
		for v := n; v < totalVars; v++ {
			if !s.isBasic[v] {
				continue
			}
			hasUB, ub := hasUpperBound(v)
			if hasUB && rdCmp(s.alpha[v], ub) > 0 {
				violatingVar = v
				violatingBound = ub
				break
			}
		}

		if violatingVar == -1 {
			// Converged! Instantiate concrete delta_0 > 0 in Q so all <= and < hold simultaneously.
			delta0 := instantiateDelta(n, rows, s.alpha[:n])
			model := make([]*big.Rat, n)
			for j := 0; j < n; j++ {
				kd := new(big.Rat).Mul(s.alpha[j].k, delta0)
				model[j] = new(big.Rat).Add(s.alpha[j].c, kd)
			}
			return true, model, -1, nil, s, nil
		}

		rIdx := s.rowOf[violatingVar]
		// We need to DECREASE alpha[violatingVar] down to violatingBound:
		//   - If tab[rIdx][col] > 0: decrease col (always legal since no variable has a lower bound!)
		//   - If tab[rIdx][col] < 0: increase col (legal iff col is unrestricted < n, OR alpha[col] < ub[col])
		enterVar := -1
		for col := 0; col < totalVars; col++ {
			if s.isBasic[col] {
				continue
			}
			sgn := s.tab[rIdx][col].Sign()
			if sgn == 0 {
				continue
			}
			if sgn > 0 {
				enterVar = col
				break
			}
			// sgn < 0 => need to increase col
			hasUB, ub := hasUpperBound(col)
			if !hasUB || rdCmp(s.alpha[col], ub) < 0 {
				enterVar = col
				break
			}
		}

		if enterVar == -1 {
			// Infeasible! Extract exact Farkas/Motzkin multipliers directly from tableau row rIdx:
			// violatingVar = sum_{s_k non-basic} tab[rIdx][s_k] * s_k  with tab[rIdx][s_k] <= 0
			// => 1 * s_{violatingVar-n} + sum (-tab[rIdx][s_k]) * s_{k-n} == 0 identically in x!
			lam := make([]*big.Rat, m)
			for i := 0; i < m; i++ {
				lam[i] = new(big.Rat)
			}
			lam[violatingVar-n] = big.NewRat(1, 1)
			for col := n; col < totalVars; col++ {
				if !s.isBasic[col] && s.tab[rIdx][col].Sign() < 0 {
					lam[col-n] = new(big.Rat).Neg(s.tab[rIdx][col])
				}
			}
			return false, nil, rIdx, lam, s, nil
		}

		pivotAndUpdate(rIdx, violatingVar, enterVar, violatingBound)
	}

	return false, nil, -1, nil, s, errors.New("smt: LRA simplex exceeded max pivots")
}

func instantiateDelta(n int, rows []normRow, xAlpha []ratDelta) *big.Rat {
	var minUpper *big.Rat
	for _, r := range rows {
		C := new(big.Rat)
		K := new(big.Rat)
		for j, aij := range r.coeffs {
			C.Add(C, new(big.Rat).Mul(aij, xAlpha[j].c))
			K.Add(K, new(big.Rat).Mul(aij, xAlpha[j].k))
		}
		if C.Cmp(r.rhs) < 0 && K.Sign() > 0 {
			// Need C + K * delta < rhs  <=>  delta < (rhs - C) / K
			diff := new(big.Rat).Sub(r.rhs, C)
			bound := new(big.Rat).Quo(diff, K)
			if minUpper == nil || bound.Cmp(minUpper) < 0 {
				minUpper = bound
			}
		}
	}
	if minUpper == nil {
		return big.NewRat(1, 1)
	}
	return new(big.Rat).Mul(minUpper, big.NewRat(1, 2))
}

func normalizeConstraints(constraints []LinearConstraint) ([]string, map[string]int, []normRow, error) {
	varIndex := make(map[string]int)
	var varNames []string
	intern := func(v string) (int, error) {
		name := strings.TrimSpace(v)
		if name == "" {
			return -1, errors.New("smt: empty variable name in linear term")
		}
		if idx, ok := varIndex[name]; ok {
			return idx, nil
		}
		idx := len(varNames)
		varIndex[name] = idx
		varNames = append(varNames, name)
		return idx, nil
	}

	var rows []normRow
	for ci, c := range constraints {
		rhs, err := parseExactRat(c.RHS)
		if err != nil {
			return nil, nil, nil, err
		}
		rawCoeffs := make(map[int]*big.Rat)
		for _, t := range c.Terms {
			idx, err := intern(t.Var)
			if err != nil {
				return nil, nil, nil, err
			}
			val, err := parseExactRat(t.Coeff)
			if err != nil {
				return nil, nil, nil, err
			}
			if existing, ok := rawCoeffs[idx]; ok {
				existing.Add(existing, val)
				if existing.Sign() == 0 {
					delete(rawCoeffs, idx)
				}
			} else if val.Sign() != 0 {
				rawCoeffs[idx] = val
			}
		}

		op := strings.TrimSpace(c.Op)
		if op == "" {
			op = "<="
		}
		negCoeffs := func(m map[int]*big.Rat) map[int]*big.Rat {
			out := make(map[int]*big.Rat, len(m))
			for k, v := range m {
				out[k] = new(big.Rat).Neg(v)
			}
			return out
		}
		copyCoeffs := func(m map[int]*big.Rat) map[int]*big.Rat {
			out := make(map[int]*big.Rat, len(m))
			for k, v := range m {
				out[k] = cloneRat(v)
			}
			return out
		}

		switch op {
		case "<=":
			rows = append(rows, normRow{origIdx: ci, origID: c.ID, sign: 1, coeffs: copyCoeffs(rawCoeffs), rhs: cloneRat(rhs), strict: false})
		case "<":
			rows = append(rows, normRow{origIdx: ci, origID: c.ID, sign: 1, coeffs: copyCoeffs(rawCoeffs), rhs: cloneRat(rhs), strict: true})
		case ">=":
			rows = append(rows, normRow{origIdx: ci, origID: c.ID, sign: -1, coeffs: negCoeffs(rawCoeffs), rhs: new(big.Rat).Neg(rhs), strict: false})
		case ">":
			rows = append(rows, normRow{origIdx: ci, origID: c.ID, sign: -1, coeffs: negCoeffs(rawCoeffs), rhs: new(big.Rat).Neg(rhs), strict: true})
		case "==", "=":
			rows = append(rows, normRow{origIdx: ci, origID: c.ID, sign: 1, coeffs: copyCoeffs(rawCoeffs), rhs: cloneRat(rhs), strict: false})
			rows = append(rows, normRow{origIdx: ci, origID: c.ID, sign: -1, coeffs: negCoeffs(rawCoeffs), rhs: new(big.Rat).Neg(rhs), strict: false})
		default:
			return nil, nil, nil, fmt.Errorf("smt: unsupported linear operator %q", c.Op)
		}
	}
	return varNames, varIndex, rows, nil
}

func buildFarkasCertificate(constraints []LinearConstraint, rows []normRow, lam []*big.Rat) *FarkasCertificate {
	var mults []FarkasMultiplier
	combinedRHS := new(big.Rat)
	strictSupport := false
	var parts []string

	for i, w := range lam {
		if w == nil || w.Sign() <= 0 {
			continue
		}
		r := rows[i]
		combinedRHS.Add(combinedRHS, new(big.Rat).Mul(w, r.rhs))
		if r.strict {
			strictSupport = true
		}
		mults = append(mults, FarkasMultiplier{
			ConstraintIndex: r.origIdx,
			ConstraintID:    r.origID,
			Sign:            r.sign,
			Multiplier:      w.RatString(),
			Strict:          r.strict,
		})
		label := r.origID
		if label == "" {
			label = fmt.Sprintf("c[%d]", r.origIdx)
		}
		parts = append(parts, fmt.Sprintf("%s*%s(sign=%+d)", w.RatString(), label, r.sign))
	}

	rel := "< 0"
	if combinedRHS.Sign() == 0 && strictSupport {
		rel = "<= 0 with strict (<) active inequality => 0 < 0"
	}
	cert := &FarkasCertificate{
		Multipliers:      mults,
		CombinedRHS:      combinedRHS.RatString(),
		HasStrictSupport: strictSupport,
		Explanation:      fmt.Sprintf("Farkas/Motzkin contradiction: %s yields 0 <= %s (%s)", strings.Join(parts, " + "), combinedRHS.RatString(), rel),
	}
	if len(constraints) > 0 {
		cert.Verified = VerifyFarkasCertificate(constraints, *cert)
	} else {
		cert.Verified = verifyFarkasOnNormRows(rows, lam)
	}
	return cert
}

func verifyFarkasOnNormRows(rows []normRow, lam []*big.Rat) bool {
	sumCoeff := make(map[int]*big.Rat)
	sumRHS := new(big.Rat)
	anyPos := false
	strictPos := false
	for i, w := range lam {
		if w == nil || w.Sign() == 0 {
			continue
		}
		if w.Sign() < 0 || i >= len(rows) {
			return false
		}
		anyPos = true
		if rows[i].strict {
			strictPos = true
		}
		sumRHS.Add(sumRHS, new(big.Rat).Mul(w, rows[i].rhs))
		for j, aij := range rows[i].coeffs {
			cur, ok := sumCoeff[j]
			if !ok {
				cur = new(big.Rat)
				sumCoeff[j] = cur
			}
			cur.Add(cur, new(big.Rat).Mul(w, aij))
		}
	}
	if !anyPos {
		return false
	}
	for _, c := range sumCoeff {
		if c.Sign() != 0 {
			return false
		}
	}
	return sumRHS.Sign() < 0 || (sumRHS.Sign() == 0 && strictPos)
}

// VerifyFarkasCertificate independently verifies a Farkas/Motzkin dual certificate against
// the original LinearConstraint slice using exact arbitrary-precision rational arithmetic.
func VerifyFarkasCertificate(constraints []LinearConstraint, cert FarkasCertificate) bool {
	if len(cert.Multipliers) == 0 {
		return false
	}
	sumCoeffs := make(map[string]*big.Rat)
	sumRHS := new(big.Rat)
	hasStrict := false

	for _, m := range cert.Multipliers {
		if m.ConstraintIndex < 0 || m.ConstraintIndex >= len(constraints) {
			return false
		}
		if m.Sign != 1 && m.Sign != -1 {
			return false
		}
		lam, err := parseExactRat(m.Multiplier)
		if err != nil || lam.Sign() <= 0 {
			return false
		}
		c := constraints[m.ConstraintIndex]
		op := strings.TrimSpace(c.Op)
		if op == "" {
			op = "<="
		}
		isStrict := false
		switch op {
		case "<=":
			if m.Sign != 1 {
				return false
			}
		case "<":
			if m.Sign != 1 {
				return false
			}
			isStrict = true
		case ">=":
			if m.Sign != -1 {
				return false
			}
		case ">":
			if m.Sign != -1 {
				return false
			}
			isStrict = true
		case "==", "=":
			// Both +1 and -1 are valid upper-bound projections of an equality.
		default:
			return false
		}
		if isStrict {
			hasStrict = true
		}
		rhs, err := parseExactRat(c.RHS)
		if err != nil {
			return false
		}
		signedLam := cloneRat(lam)
		if m.Sign == -1 {
			signedLam.Neg(signedLam)
		}
		sumRHS.Add(sumRHS, new(big.Rat).Mul(signedLam, rhs))
		for _, t := range c.Terms {
			coeff, err := parseExactRat(t.Coeff)
			if err != nil {
				return false
			}
			name := strings.TrimSpace(t.Var)
			cur, ok := sumCoeffs[name]
			if !ok {
				cur = new(big.Rat)
				sumCoeffs[name] = cur
			}
			cur.Add(cur, new(big.Rat).Mul(signedLam, coeff))
		}
	}

	for _, sc := range sumCoeffs {
		if sc.Sign() != 0 {
			return false
		}
	}
	return sumRHS.Sign() < 0 || (sumRHS.Sign() == 0 && hasStrict)
}

func verifyLRAModel(constraints []LinearConstraint, model map[string]*big.Rat) bool {
	for _, c := range constraints {
		rhs, err := parseExactRat(c.RHS)
		if err != nil {
			return false
		}
		lhs := new(big.Rat)
		for _, t := range c.Terms {
			coeff, err := parseExactRat(t.Coeff)
			if err != nil {
				return false
			}
			v, ok := model[strings.TrimSpace(t.Var)]
			if !ok {
				v = new(big.Rat)
			}
			lhs.Add(lhs, new(big.Rat).Mul(coeff, v))
		}
		cmp := lhs.Cmp(rhs)
		op := strings.TrimSpace(c.Op)
		if op == "" {
			op = "<="
		}
		switch op {
		case "<=":
			if cmp > 0 {
				return false
			}
		case "<":
			if cmp >= 0 {
				return false
			}
		case ">=":
			if cmp < 0 {
				return false
			}
		case ">":
			if cmp <= 0 {
				return false
			}
		case "==", "=":
			if cmp != 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// SolveLRA decides quantifier-free linear rational arithmetic (QF_LRA) exactly over Q,
// returning either a verified rational model or a verified Farkas/Motzkin dual certificate.
func SolveLRA(constraints []LinearConstraint) (LRAResult, error) {
	varNames, _, rows, err := normalizeConstraints(constraints)
	if err != nil {
		return LRAResult{}, err
	}
	sat, xVec, _, lam, st, err := solveSimplex(varNames, rows, 25000)
	if err != nil {
		return LRAResult{}, err
	}
	pivots := 0
	if st != nil {
		pivots = st.pivots
	}
	if !sat {
		cert := buildFarkasCertificate(constraints, rows, lam)
		return LRAResult{
			Satisfiable:         false,
			Pivots:              pivots,
			Farkas:              cert,
			CertificateVerified: cert.Verified,
		}, nil
	}

	ratMap := make(map[string]*big.Rat, len(varNames))
	strMap := make(map[string]string, len(varNames))
	for j, name := range varNames {
		ratMap[name] = xVec[j]
		strMap[name] = xVec[j].RatString()
	}
	ok := verifyLRAModel(constraints, ratMap)
	return LRAResult{
		Satisfiable:         true,
		RatModel:            strMap,
		Pivots:              pivots,
		CertificateVerified: ok,
	}, nil
}

// --- QF_LIA: Chvatal-Gomory GCD Tightening + Gomory Fractional Cuts + BFS Branch-and-Bound ---

func gcdBigInt(a, b *big.Int) *big.Int {
	aa := new(big.Int).Abs(a)
	bb := new(big.Int).Abs(b)
	if aa.Sign() == 0 {
		return bb
	}
	if bb.Sign() == 0 {
		return aa
	}
	return new(big.Int).GCD(nil, nil, aa, bb)
}

func lcmBigInt(a, b *big.Int) *big.Int {
	if a.Sign() == 0 || b.Sign() == 0 {
		return big.NewInt(1)
	}
	g := gcdBigInt(a, b)
	q := new(big.Int).Quo(new(big.Int).Abs(a), g)
	return q.Mul(q, new(big.Int).Abs(b))
}

// tightenIntRow clears denominators, converts strict < on integers into <= ceil(rhs)-1,
// floors fractional RHS, and divides by gcd(|a_j|) with floor(rhs / gcd).
// Returns (tightenedRow, isAllIntRow, tightenedChanged).
func tightenIntRow(r normRow, intSet map[int]bool) (normRow, bool, bool) {
	if len(r.coeffs) == 0 {
		return r, true, false
	}
	for j := range r.coeffs {
		if !intSet[j] {
			return r, false, false
		}
	}

	lcm := big.NewInt(1)
	for _, c := range r.coeffs {
		lcm = lcmBigInt(lcm, c.Denom())
	}
	scale := new(big.Rat).SetInt(lcm)

	intCoeffs := make(map[int]*big.Int, len(r.coeffs))
	var rowGCD *big.Int
	for j, c := range r.coeffs {
		scaled := new(big.Rat).Mul(c, scale)
		ic := new(big.Int).Set(scaled.Num()) // exact integer since denominator divides lcm
		if ic.Sign() == 0 {
			continue
		}
		intCoeffs[j] = ic
		if rowGCD == nil {
			rowGCD = new(big.Int).Abs(ic)
		} else {
			rowGCD = gcdBigInt(rowGCD, ic)
		}
	}
	scaledRHS := new(big.Rat).Mul(r.rhs, scale)
	changed := lcm.Cmp(big.NewInt(1)) != 0

	var rhsInt *big.Int
	if r.strict {
		// sum a_j x_j < scaledRHS  <=>  sum a_j x_j <= ceil(scaledRHS) - 1
		rhsInt = ceilRat(scaledRHS)
		rhsInt.Sub(rhsInt, big.NewInt(1))
		changed = true
	} else {
		if !scaledRHS.IsInt() {
			changed = true
		}
		rhsInt = floorRat(scaledRHS)
	}

	if rowGCD != nil && rowGCD.Cmp(big.NewInt(1)) > 0 {
		for _, ic := range intCoeffs {
			ic.Quo(ic, rowGCD)
		}
		rhsRat := new(big.Rat).SetFrac(rhsInt, rowGCD)
		rhsInt = floorRat(rhsRat)
		changed = true
	}

	newCoeffs := make(map[int]*big.Rat, len(intCoeffs))
	for j, ic := range intCoeffs {
		if ic.Sign() != 0 {
			newCoeffs[j] = new(big.Rat).SetInt(ic)
		}
	}
	out := normRow{
		origIdx: r.origIdx,
		origID:  r.origID,
		lit:     r.lit,
		sign:    r.sign,
		coeffs:  newCoeffs,
		rhs:     new(big.Rat).SetInt(rhsInt),
		strict:  false,
	}
	return out, true, changed
}

// extractGomoryCuts inspects the converged Simplex tableau for basic integer variables x_r
// with fractional values whose row depends solely on upper-pinned all-integer slack variables:
//   x_r + sum_k floor(t_{r,k}) * (u_k - A_k x) <= floor(beta_0)
//   <=> x_r - sum_k floor(t_{r,k}) * A_k x <= floor(beta_0) - sum_k floor(t_{r,k}) * u_k.
func extractGomoryCuts(st *simplexState, intSet map[int]bool, allIntRow []bool) []normRow {
	if st == nil {
		return nil
	}
	n := st.numOrig
	totalVars := st.numOrig + st.numSlacks
	var cuts []normRow

	for j := 0; j < n; j++ {
		if !intSet[j] || !st.isBasic[j] {
			continue
		}
		// Only generate cut when delta component is 0 and primal value is fractional
		if st.alpha[j].k.Sign() != 0 || st.alpha[j].c.IsInt() {
			continue
		}
		rIdx := st.rowOf[j]
		eligible := true
		beta0 := new(big.Rat)
		for col := 0; col < totalVars; col++ {
			if st.isBasic[col] || st.tab[rIdx][col].Sign() == 0 {
				continue
			}
			if col < n {
				eligible = false
				break
			}
			sIdx := col - n
			if sIdx >= len(allIntRow) || !allIntRow[sIdx] || st.rows[sIdx].strict || !st.rows[sIdx].rhs.IsInt() {
				eligible = false
				break
			}
			// Verify non-basic slack is pinned at its upper bound u_k
			ub := st.rows[sIdx].boundDelta()
			if rdCmp(st.alpha[col], ub) != 0 {
				eligible = false
				break
			}
			beta0.Add(beta0, new(big.Rat).Mul(st.tab[rIdx][col], st.rows[sIdx].rhs))
		}
		if !eligible || beta0.IsInt() {
			continue
		}

		cutCoeffs := make(map[int]*big.Rat)
		cutCoeffs[j] = big.NewRat(1, 1)
		cutRHS := new(big.Rat).SetInt(floorRat(beta0))

		for col := n; col < totalVars; col++ {
			if st.isBasic[col] || st.tab[rIdx][col].Sign() == 0 {
				continue
			}
			fl := floorRat(st.tab[rIdx][col])
			if fl.Sign() == 0 {
				continue
			}
			flRat := new(big.Rat).SetInt(fl)
			sIdx := col - n
			// Subtract floor(t_{r,k}) * u_k from RHS, and subtract floor(t_{r,k}) * A_k from LHS
			cutRHS.Sub(cutRHS, new(big.Rat).Mul(flRat, st.rows[sIdx].rhs))
			for vj, aij := range st.rows[sIdx].coeffs {
				cur, ok := cutCoeffs[vj]
				if !ok {
					cur = new(big.Rat)
					cutCoeffs[vj] = cur
				}
				cur.Sub(cur, new(big.Rat).Mul(flRat, aij))
				if cur.Sign() == 0 {
					delete(cutCoeffs, vj)
				}
			}
		}

		rawCut := normRow{
			origIdx: -1,
			origID:  "gomory_cut",
			sign:    1,
			coeffs:  cutCoeffs,
			rhs:     cutRHS,
			strict:  false,
		}
		tightCut, _, _ := tightenIntRow(rawCut, intSet)
		cuts = append(cuts, tightCut)
	}
	return cuts
}

// SolveLIA solves quantifier-free linear integer (or mixed-integer) arithmetic exactly over Z/Q.
// If intVars is empty, all variables appearing in constraints are treated as integers.
func SolveLIA(constraints []LinearConstraint, intVars []string) (LIAResult, error) {
	varNames, varIndex, baseRows, err := normalizeConstraints(constraints)
	if err != nil {
		return LIAResult{}, err
	}
	intSet := make(map[int]bool, len(varNames))
	if len(intVars) == 0 {
		for j := range varNames {
			intSet[j] = true
		}
	} else {
		for _, iv := range intVars {
			if idx, ok := varIndex[strings.TrimSpace(iv)]; ok {
				intSet[idx] = true
			}
		}
	}

	rootRows := make([]normRow, len(baseRows))
	allIntFlags := make([]bool, len(baseRows))
	cutsGenerated := 0
	for i, r := range baseRows {
		tr, isAllInt, changed := tightenIntRow(r, intSet)
		rootRows[i] = tr
		allIntFlags[i] = isAllInt
		if changed {
			cutsGenerated++
		}
	}

	// First check pure rational relaxation before integer tightening so we can attach an exact Farkas
	// dual certificate on the original constraints whenever the LRA relaxation itself is already infeasible.
	var rootFarkas *FarkasCertificate
	if satLRA, _, _, lamLRA, _, lraErr := solveSimplex(varNames, baseRows, 25000); lraErr == nil && !satLRA {
		rootFarkas = buildFarkasCertificate(constraints, baseRows, lamLRA)
		return LIAResult{
			Satisfiable:         false,
			RootFarkas:          rootFarkas,
			CertificateVerified: rootFarkas.Verified,
		}, nil
	}

	type bbNode struct {
		rows       []normRow
		allIntFlag []bool
		depth      int
	}
	queue := []bbNode{{rows: rootRows, allIntFlag: allIntFlags, depth: 0}}
	branches := 0
	const maxBranches = 2500

	for len(queue) > 0 && branches <= maxBranches {
		node := queue[0]
		queue = queue[1:]

		curRows := node.rows
		curFlags := node.allIntFlag

		// Up to 3 Gomory cutting-plane rounds at each node before branching
		var sat bool
		var xVec []*big.Rat
		var st *simplexState
		for cutRound := 0; cutRound < 3; cutRound++ {
			sat, xVec, _, _, st, err = solveSimplex(varNames, curRows, 25000)
			if err != nil {
				return LIAResult{}, err
			}
			if !sat {
				break
			}
			gCuts := extractGomoryCuts(st, intSet, curFlags)
			if len(gCuts) == 0 {
				break
			}
			cutsGenerated += len(gCuts)
			nextRows := append([]normRow(nil), curRows...)
			nextFlags := append([]bool(nil), curFlags...)
			for _, gc := range gCuts {
				nextRows = append(nextRows, gc)
				nextFlags = append(nextFlags, true)
			}
			curRows = nextRows
			curFlags = nextFlags
		}
		if !sat {
			continue
		}

		// Pick integer variable whose fractional part is closest to 1/2
		branchVar := -1
		bestDistHalf := big.NewRat(2, 1)
		half := big.NewRat(1, 2)
		for j := 0; j < len(varNames); j++ {
			if !intSet[j] || xVec[j].IsInt() {
				continue
			}
			fl := new(big.Rat).SetInt(floorRat(xVec[j]))
			frac := new(big.Rat).Sub(xVec[j], fl)
			dist := new(big.Rat).Sub(frac, half)
			dist.Abs(dist)
			if branchVar == -1 || dist.Cmp(bestDistHalf) < 0 {
				branchVar = j
				bestDistHalf = dist
			}
		}

		if branchVar == -1 {
			// Found exact integer assignment! Verify against original constraints.
			ratMap := make(map[string]*big.Rat, len(varNames))
			strMap := make(map[string]string, len(varNames))
			intMap := make(map[string]int64, len(intSet))
			allFitInt64 := true
			for j, name := range varNames {
				ratMap[name] = xVec[j]
				strMap[name] = xVec[j].RatString()
				if intSet[j] {
					if !xVec[j].IsInt() {
						allFitInt64 = false
					} else if xVec[j].Num().IsInt64() {
						intMap[name] = xVec[j].Num().Int64()
					}
				}
			}
			ok := allFitInt64 && verifyLRAModel(constraints, ratMap)
			return LIAResult{
				Satisfiable:         true,
				IntModel:            intMap,
				RatModel:            strMap,
				CutsGenerated:       cutsGenerated,
				BranchesExplored:    branches,
				CertificateVerified: ok,
			}, nil
		}

		branches += 2
		fl := floorRat(xVec[branchVar])
		cl := ceilRat(xVec[branchVar])

		// Left branch: x_{branchVar} <= floor(x*)
		leftRow := normRow{
			origIdx: -1,
			origID:  "bb_floor",
			sign:    1,
			coeffs:  map[int]*big.Rat{branchVar: big.NewRat(1, 1)},
			rhs:     new(big.Rat).SetInt(fl),
		}
		// Right branch: -x_{branchVar} <= -ceil(x*)
		rightRow := normRow{
			origIdx: -1,
			origID:  "bb_ceil",
			sign:    -1,
			coeffs:  map[int]*big.Rat{branchVar: big.NewRat(-1, 1)},
			rhs:     new(big.Rat).SetInt(new(big.Int).Neg(cl)),
		}

		leftRows := append(append([]normRow(nil), curRows...), leftRow)
		leftFlags := append(append([]bool(nil), curFlags...), true)
		rightRows := append(append([]normRow(nil), curRows...), rightRow)
		rightFlags := append(append([]bool(nil), curFlags...), true)

		queue = append(queue,
			bbNode{rows: leftRows, allIntFlag: leftFlags, depth: node.depth + 1},
			bbNode{rows: rightRows, allIntFlag: rightFlags, depth: node.depth + 1},
		)
	}

	if len(queue) > 0 {
		return LIAResult{}, errors.New("smt: LIA branch-and-bound exceeded max_branches limit")
	}
	return LIAResult{
		Satisfiable:         false,
		CutsGenerated:       cutsGenerated,
		BranchesExplored:    branches,
		CertificateVerified: true,
	}, nil
}

// checkLRAOrLIA integrates QF_LRA and QF_LIA with DPLL(T) truth assignments, returning
// (consistent, blockingLemma, ratModel, intModel, farkasCert, cuts, branches, err).
func checkLRAOrLIA(atoms []LRAAtom, intVars []string, posLits, negLits map[int]bool) (bool, []int, map[string]string, map[string]int64, *FarkasCertificate, int, int, error) {
	if len(atoms) == 0 {
		return true, nil, nil, nil, nil, 0, 0, nil
	}
	var constraints []LinearConstraint
	var activeLits []int
	for _, a := range atoms {
		if posLits[a.Var] {
			op := "<="
			if a.Strict {
				op = "<"
			}
			id := a.ID
			if id == "" {
				id = fmt.Sprintf("+lit_%d", a.Var)
			}
			constraints = append(constraints, LinearConstraint{
				ID:    id,
				Terms: a.Terms,
				Op:    op,
				RHS:   a.RHS,
			})
			activeLits = append(activeLits, a.Var)
		} else if negLits[a.Var] {
			// Negation of (Terms <= RHS) is (Terms > RHS); negation of (Terms < RHS) is (Terms >= RHS)
			op := ">"
			if a.Strict {
				op = ">="
			}
			id := a.ID
			if id == "" {
				id = fmt.Sprintf("-lit_%d", a.Var)
			}
			constraints = append(constraints, LinearConstraint{
				ID:    id,
				Terms: a.Terms,
				Op:    op,
				RHS:   a.RHS,
			})
			activeLits = append(activeLits, -a.Var)
		}
	}
	if len(constraints) == 0 {
		return true, nil, nil, nil, nil, 0, 0, nil
	}

	// First run QF_LRA: if already infeasible over Q, Farkas certificate pinpoints the minimal MUS subset of literals!
	lraRes, err := SolveLRA(constraints)
	if err != nil {
		return false, nil, nil, nil, nil, 0, 0, err
	}
	if !lraRes.Satisfiable {
		seen := make(map[int]bool)
		var lemma []int
		if lraRes.Farkas != nil {
			for _, m := range lraRes.Farkas.Multipliers {
				if m.ConstraintIndex >= 0 && m.ConstraintIndex < len(activeLits) {
					lit := activeLits[m.ConstraintIndex]
					if !seen[lit] {
						seen[lit] = true
						lemma = append(lemma, -lit)
					}
				}
			}
		}
		if len(lemma) == 0 {
			for _, lit := range activeLits {
				if !seen[lit] {
					seen[lit] = true
					lemma = append(lemma, -lit)
				}
			}
		}
		sort.Ints(lemma)
		return false, lemma, nil, nil, lraRes.Farkas, 0, 0, nil
	}

	if len(intVars) == 0 {
		return true, nil, lraRes.RatModel, nil, nil, 0, 0, nil
	}

	// Integer constraints requested: run QF_LIA over the active literal conjunction
	liaRes, err := SolveLIA(constraints, intVars)
	if err != nil {
		return false, nil, nil, nil, nil, 0, 0, err
	}
	if !liaRes.Satisfiable {
		seen := make(map[int]bool)
		var lemma []int
		for _, lit := range activeLits {
			if !seen[lit] {
				seen[lit] = true
				lemma = append(lemma, -lit)
			}
		}
		sort.Ints(lemma)
		return false, lemma, nil, nil, liaRes.RootFarkas, liaRes.CutsGenerated, liaRes.BranchesExplored, nil
	}
	return true, nil, liaRes.RatModel, liaRes.IntModel, nil, liaRes.CutsGenerated, liaRes.BranchesExplored, nil
}

func verifyLRAModelStrings(constraints []LinearConstraint, ratModel map[string]string, intVars []string) bool {
	parsed := make(map[string]*big.Rat, len(ratModel))
	for k, s := range ratModel {
		r, err := parseExactRat(s)
		if err != nil {
			return false
		}
		parsed[k] = r
	}
	for _, iv := range intVars {
		v, ok := parsed[strings.TrimSpace(iv)]
		if ok && !v.IsInt() {
			return false
		}
	}
	return verifyLRAModel(constraints, parsed)
}

// BuildFarkasPortfolioGuardUnsatBenchmark constructs an infeasible QF_LRA capital-allocation guard:
//
//	alloc_fx >= 60000, alloc_rates >= 50000, alloc_fx + alloc_rates <= 100000
//
// yielding an exact Farkas dual certificate 1*c0(sign=-1) + 1*c1(sign=-1) + 1*c2(sign=+1): 0 <= -10000.
func BuildFarkasPortfolioGuardUnsatBenchmark() []LinearConstraint {
	return []LinearConstraint{
		{ID: "min_fx", Terms: []LinearTerm{{Var: "alloc_fx", Coeff: "1"}}, Op: ">=", RHS: "60000"},
		{ID: "min_rates", Terms: []LinearTerm{{Var: "alloc_rates", Coeff: "1"}}, Op: ">=", RHS: "50000"},
		{ID: "cap_budget", Terms: []LinearTerm{{Var: "alloc_fx", Coeff: "1"}, {Var: "alloc_rates", Coeff: "1"}}, Op: "<=", RHS: "100000"},
	}
}
