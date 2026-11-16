package grobner

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// Version identifies the release version of the grobner primitive.
const Version = "v0.2.0"

// MonomialOrder specifies a global admissible monomial well-ordering on Z_{>=0}^n.
type MonomialOrder string

const (
	// OrderLex compares exponent vectors lexicographically x_0 > x_1 > ... > x_{n-1}.
	OrderLex MonomialOrder = "lex"
	// OrderGrLex compares total degree first, breaking ties by OrderLex.
	OrderGrLex MonomialOrder = "grlex"
	// OrderGrevLex compares total degree first, breaking ties by reverse lexicographic minimal last exponent.
	OrderGrevLex MonomialOrder = "grevlex"
)

func normalizeOrder(ord MonomialOrder) (MonomialOrder, error) {
	s := MonomialOrder(strings.ToLower(strings.TrimSpace(string(ord))))
	if s == "" {
		return OrderGrevLex, nil
	}
	if s != OrderLex && s != OrderGrLex && s != OrderGrevLex {
		return "", fmt.Errorf("grobner: unsupported monomial order %q (expected lex, grlex, or grevlex)", ord)
	}
	return s, nil
}

// CompareMonomials returns +1 if x^a > x^b, -1 if x^a < x^b, and 0 if a == b under order.
func CompareMonomials(a, b []int, order MonomialOrder) int {
	n := len(a)
	if order == OrderGrLex || order == OrderGrevLex {
		degA, degB := 0, 0
		for i := 0; i < n; i++ {
			degA += a[i]
			degB += b[i]
		}
		if degA != degB {
			if degA > degB {
				return 1
			}
			return -1
		}
		if order == OrderGrevLex {
			for i := n - 1; i >= 0; i-- {
				if a[i] != b[i] {
					if a[i] < b[i] {
						return 1
					}
					return -1
				}
			}
			return 0
		}
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			if a[i] > b[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

// RatTerm represents an exact rational term c * x_0^{e_0} * ... * x_{n-1}^{e_{n-1}} in Q[x].
type RatTerm struct {
	Coeff *big.Rat `json:"coeff"`
	Exps  []int    `json:"exps"`
}

// NewRatTerm creates a RatTerm with rational coefficient num/den and exponent vector exps.
func NewRatTerm(num, den int64, exps ...int) RatTerm {
	e := make([]int, len(exps))
	copy(e, exps)
	return RatTerm{
		Coeff: big.NewRat(num, den),
		Exps:  e,
	}
}

// RatPoly represents a multivariate polynomial over Q with exact arbitrary-precision *big.Rat coefficients,
// stored in strictly descending MonomialOrder with no zero terms and merged like monomials.
type RatPoly struct {
	NumVars int       `json:"num_vars"`
	Terms   []RatTerm `json:"terms"`
}

// NewRatPoly normalizes, sorts, and combines like terms over Q under the specified MonomialOrder.
func NewRatPoly(numVars int, order MonomialOrder, terms []RatTerm) RatPoly {
	if numVars <= 0 || len(terms) == 0 {
		return RatPoly{NumVars: numVars}
	}
	clean := make([]RatTerm, 0, len(terms))
	for _, t := range terms {
		if t.Coeff == nil || t.Coeff.Sign() == 0 {
			continue
		}
		ex := make([]int, numVars)
		copy(ex, t.Exps)
		c := new(big.Rat).Set(t.Coeff)
		clean = append(clean, RatTerm{Coeff: c, Exps: ex})
	}
	if len(clean) == 0 {
		return RatPoly{NumVars: numVars}
	}
	sort.Slice(clean, func(i, j int) bool {
		return CompareMonomials(clean[i].Exps, clean[j].Exps, order) > 0
	})
	merged := make([]RatTerm, 0, len(clean))
	for _, t := range clean {
		if len(merged) > 0 && CompareMonomials(merged[len(merged)-1].Exps, t.Exps, order) == 0 {
			last := &merged[len(merged)-1]
			last.Coeff.Add(last.Coeff, t.Coeff)
			if last.Coeff.Sign() == 0 {
				merged = merged[:len(merged)-1]
			}
		} else {
			merged = append(merged, t)
		}
	}
	return RatPoly{NumVars: numVars, Terms: merged}
}

// Clone returns a deep copy of p.
func (p RatPoly) Clone() RatPoly {
	out := make([]RatTerm, len(p.Terms))
	for i, t := range p.Terms {
		ex := make([]int, len(t.Exps))
		copy(ex, t.Exps)
		out[i] = RatTerm{Coeff: new(big.Rat).Set(t.Coeff), Exps: ex}
	}
	return RatPoly{NumVars: p.NumVars, Terms: out}
}

// IsZero reports whether p is the zero polynomial.
func (p RatPoly) IsZero() bool {
	return len(p.Terms) == 0
}

// IsConstant reports whether p is a non-zero constant polynomial (degree 0).
func (p RatPoly) IsConstant() bool {
	if len(p.Terms) != 1 {
		return false
	}
	for _, e := range p.Terms[0].Exps {
		if e != 0 {
			return false
		}
	}
	return true
}

// TotalDegree returns max_{t in p} sum_i e_i, or -1 for the zero polynomial.
func (p RatPoly) TotalDegree() int {
	if len(p.Terms) == 0 {
		return -1
	}
	maxDeg := 0
	for _, t := range p.Terms {
		d := 0
		for _, e := range t.Exps {
			d += e
		}
		if d > maxDeg {
			maxDeg = d
		}
	}
	return maxDeg
}

// LeadingMonomial returns a copy of the leading exponent vector of p, or nil if p == 0.
func (p RatPoly) LeadingMonomial() []int {
	if len(p.Terms) == 0 {
		return nil
	}
	ex := make([]int, len(p.Terms[0].Exps))
	copy(ex, p.Terms[0].Exps)
	return ex
}

// LeadingCoeff returns a copy of the leading *big.Rat coefficient of p, or 0 if p == 0.
func (p RatPoly) LeadingCoeff() *big.Rat {
	if len(p.Terms) == 0 {
		return new(big.Rat)
	}
	return new(big.Rat).Set(p.Terms[0].Coeff)
}

// Equal reports whether two normalized RatPoly instances have identical terms and exact rational coefficients.
func (p RatPoly) Equal(other RatPoly) bool {
	if len(p.Terms) != len(other.Terms) {
		return false
	}
	for i := range p.Terms {
		if p.Terms[i].Coeff.Cmp(other.Terms[i].Coeff) != 0 {
			return false
		}
		if len(p.Terms[i].Exps) != len(other.Terms[i].Exps) {
			return false
		}
		for k := range p.Terms[i].Exps {
			if p.Terms[i].Exps[k] != other.Terms[i].Exps[k] {
				return false
			}
		}
	}
	return true
}

func makeMonicRatPoly(p RatPoly) RatPoly {
	if len(p.Terms) == 0 {
		return p
	}
	lc := p.Terms[0].Coeff
	if lc.IsInt() && lc.Num().Cmp(big.NewInt(1)) == 0 {
		return p.Clone()
	}
	invLC := new(big.Rat).Inv(lc)
	out := make([]RatTerm, len(p.Terms))
	for i, t := range p.Terms {
		ex := make([]int, len(t.Exps))
		copy(ex, t.Exps)
		c := new(big.Rat).Mul(t.Coeff, invLC)
		out[i] = RatTerm{Coeff: c, Exps: ex}
	}
	return RatPoly{NumVars: p.NumVars, Terms: out}
}

// AddRatPoly computes a + b over Q under order.
func AddRatPoly(a, b RatPoly, numVars int, order MonomialOrder) RatPoly {
	all := make([]RatTerm, 0, len(a.Terms)+len(b.Terms))
	all = append(all, a.Terms...)
	all = append(all, b.Terms...)
	return NewRatPoly(numVars, order, all)
}

// SubRatPoly computes a - b over Q under order.
func SubRatPoly(a, b RatPoly, numVars int, order MonomialOrder) RatPoly {
	all := make([]RatTerm, 0, len(a.Terms)+len(b.Terms))
	all = append(all, a.Terms...)
	for _, t := range b.Terms {
		all = append(all, RatTerm{Coeff: new(big.Rat).Neg(t.Coeff), Exps: t.Exps})
	}
	return NewRatPoly(numVars, order, all)
}

// MulRatPoly computes a * b over Q under order.
func MulRatPoly(a, b RatPoly, numVars int, order MonomialOrder) RatPoly {
	if len(a.Terms) == 0 || len(b.Terms) == 0 {
		return RatPoly{NumVars: numVars}
	}
	terms := make([]RatTerm, 0, len(a.Terms)*len(b.Terms))
	for _, ta := range a.Terms {
		for _, tb := range b.Terms {
			ex := make([]int, numVars)
			for k := 0; k < numVars; k++ {
				ex[k] = ta.Exps[k] + tb.Exps[k]
			}
			c := new(big.Rat).Mul(ta.Coeff, tb.Coeff)
			terms = append(terms, RatTerm{Coeff: c, Exps: ex})
		}
	}
	return NewRatPoly(numVars, order, terms)
}

func shiftMonomialRatPoly(shiftExps []int, p RatPoly) RatPoly {
	n := p.NumVars
	out := make([]RatTerm, len(p.Terms))
	for i, t := range p.Terms {
		ex := make([]int, n)
		for k := 0; k < n; k++ {
			ex[k] = t.Exps[k] + shiftExps[k]
		}
		// Monomial multiplication is order-preserving for every global monomial order!
		out[i] = RatTerm{Coeff: new(big.Rat).Set(t.Coeff), Exps: ex}
	}
	return RatPoly{NumVars: n, Terms: out}
}

// ReduceRatPoly computes the exact multivariate normal-form remainder of p modulo basis G over Q.
func ReduceRatPoly(p RatPoly, basis []RatPoly, numVars int, order MonomialOrder) RatPoly {
	f := NewRatPoly(numVars, order, p.Terms)
	var rem []RatTerm
	for len(f.Terms) > 0 {
		lt := f.Terms[0]
		reduced := false
		for _, g := range basis {
			if len(g.Terms) == 0 {
				continue
			}
			ltG := g.Terms[0]
			if dividesMonomial(ltG.Exps, lt.Exps) {
				diff := make([]int, numVars)
				for k := 0; k < numVars; k++ {
					diff[k] = lt.Exps[k] - ltG.Exps[k]
				}
				qCoeff := new(big.Rat).Quo(lt.Coeff, ltG.Coeff)
				subTerms := make([]RatTerm, len(g.Terms))
				for m, gt := range g.Terms {
					ex := make([]int, numVars)
					for k := 0; k < numVars; k++ {
						ex[k] = gt.Exps[k] + diff[k]
					}
					subTerms[m] = RatTerm{Coeff: new(big.Rat).Mul(qCoeff, gt.Coeff), Exps: ex}
				}
				f = SubRatPoly(f, RatPoly{NumVars: numVars, Terms: subTerms}, numVars, order)
				reduced = true
				break
			}
		}
		if !reduced {
			rem = append(rem, RatTerm{
				Coeff: new(big.Rat).Set(lt.Coeff),
				Exps:  append([]int(nil), lt.Exps...),
			})
			f = RatPoly{NumVars: numVars, Terms: f.Terms[1:]}
		}
	}
	return NewRatPoly(numVars, order, rem)
}

func monoKey(exps []int) string {
	var b strings.Builder
	b.Grow(len(exps) * 3)
	for i, e := range exps {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(e))
	}
	return b.String()
}

func lcmMonomial(a, b []int) []int {
	out := make([]int, len(a))
	for i := range a {
		if a[i] > b[i] {
			out[i] = a[i]
		} else {
			out[i] = b[i]
		}
	}
	return out
}

func isCoprimeMonomial(a, b []int) bool {
	for i := range a {
		if a[i] > 0 && b[i] > 0 {
			return false
		}
	}
	return true
}

func totalDegExps(a []int) int {
	d := 0
	for _, e := range a {
		d += e
	}
	return d
}

func equalExps(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// CriticalPair represents a critical pair (i, j) with lcm leading monomial and sugar degree.
type CriticalPair struct {
	I     int   `json:"i"`
	J     int   `json:"j"`
	LCM   []int `json:"lcm"`
	Sugar int   `json:"sugar"`
}

// MacaulayEntry stores a sparse column entry in a rational Macaulay matrix row.
type MacaulayEntry struct {
	Col   int      `json:"col"`
	Coeff *big.Rat `json:"coeff"`
}

// MacaulayMatrix holds the sparse symbolic-preprocessed F4 matrix over ordered monomial columns.
type MacaulayMatrix struct {
	Columns        [][]int           `json:"columns"`
	Rows           [][]MacaulayEntry `json:"rows"`
	ReducerColumns map[int]bool      `json:"reducer_columns"`
}

// F4Config configures Faugere's F4 Gröbner basis engine over exact Q.
type F4Config struct {
	NumVars    int           `json:"num_vars"`
	Order      MonomialOrder `json:"order"`
	Generators []RatPoly     `json:"generators"`
	MaxBatches int           `json:"max_batches"`
}

// F4Stats tracks F4 batch sizes, Gebauer-Moller prunings, Macaulay dimensions, and zero reductions.
type F4Stats struct {
	BatchesProcessed  int `json:"batches_processed"`
	PairsSelected     int `json:"pairs_selected"`
	PairsPrunedGM     int `json:"pairs_pruned_gm"`
	ZeroReductions    int `json:"zero_reductions"`
	MaxMacaulayRows   int `json:"max_macaulay_rows"`
	MaxMacaulayCols   int `json:"max_macaulay_cols"`
	TotalMacaulayRows int `json:"total_macaulay_rows"`
}

// F4Result contains the unique monic canonical reduced Gröbner basis and F4 execution diagnostics.
type F4Result struct {
	NumVars      int           `json:"num_vars"`
	Order        MonomialOrder `json:"order"`
	ReducedBasis []RatPoly     `json:"reduced_basis"`
	Stats        F4Stats       `json:"stats"`
}

// gebauerMollerUpdate appends monic polynomial h to G (with sugarh) and updates pair set P
// using Gebauer & Moller's (1988) B, M, F, and Product criteria.
func gebauerMollerUpdate(
	G []RatPoly,
	sugars []int,
	P []CriticalPair,
	h RatPoly,
	sugarH int,
	stats *F4Stats,
) ([]RatPoly, []int, []CriticalPair) {
	k := len(G)
	lmH := h.Terms[0].Exps
	degLMH := totalDegExps(lmH)

	if k == 0 {
		return append(G, h), append(sugars, sugarH), P
	}

	lcms := make([][]int, k)
	coprime := make([]bool, k)
	for i := 0; i < k; i++ {
		lmI := G[i].Terms[0].Exps
		lcms[i] = lcmMonomial(lmI, lmH)
		coprime[i] = isCoprimeMonomial(lmI, lmH)
	}

	// 1. Criterion B (Buchberger's Chain Criterion) on existing pairs (i, j) in P
	keptP := make([]CriticalPair, 0, len(P))
	for _, pr := range P {
		if dividesMonomial(lmH, pr.LCM) && !equalExps(lcms[pr.I], pr.LCM) && !equalExps(lcms[pr.J], pr.LCM) {
			stats.PairsPrunedGM++
			continue
		}
		keptP = append(keptP, pr)
	}

	// 2. Criterion M & Criterion F on candidate pairs {(i, k) : 0 <= i < k}
	discard := make([]bool, k)
	for i := 0; i < k; i++ {
		if discard[i] {
			continue
		}
		for j := 0; j < k; j++ {
			if i == j {
				continue
			}
			// Strict divisibility: lcms[j] | lcms[i] and lcms[j] != lcms[i] -> discard i (Criterion M)
			if dividesMonomial(lcms[j], lcms[i]) {
				if !equalExps(lcms[j], lcms[i]) {
					discard[i] = true
					stats.PairsPrunedGM++
					break
				}
				// Equal LCMs: if any equal-LCM peer is coprime, all pairs in the class reduce to 0;
				// otherwise keep the earliest surviving representative (Criterion F).
				if coprime[j] {
					discard[i] = true
					stats.PairsPrunedGM++
					break
				}
				if !discard[j] && j < i {
					discard[i] = true
					stats.PairsPrunedGM++
					break
				}
			}
		}
	}

	// 3. Product Criterion (disjoint leading monomials) on surviving candidates
	for i := 0; i < k; i++ {
		if discard[i] {
			continue
		}
		if coprime[i] {
			discard[i] = true
			stats.PairsPrunedGM++
			continue
		}
		degLCM := totalDegExps(lcms[i])
		degLMI := totalDegExps(G[i].Terms[0].Exps)
		s1 := sugars[i] + degLCM - degLMI
		s2 := sugarH + degLCM - degLMH
		sug := s1
		if s2 > sug {
			sug = s2
		}
		keptP = append(keptP, CriticalPair{
			I:     i,
			J:     k,
			LCM:   lcms[i],
			Sugar: sug,
		})
	}

	G = append(G, h)
	sugars = append(sugars, sugarH)
	return G, sugars, keptP
}

// SymbolicPreprocessing executes Faugere's F4 symbolic preprocessing over a batch of critical pairs,
// assembling all half-S-polynomials and recursively required monomial-shifted reducers into a sparse
// Macaulay matrix whose columns are ordered strictly descending under order.
func SymbolicPreprocessing(pairs []CriticalPair, basis []RatPoly, numVars int, order MonomialOrder) *MacaulayMatrix {
	polyRows := make([]RatPoly, 0, 2*len(pairs)+16)
	addedRowKeys := make(map[string]bool, 2*len(pairs)+16)
	doneMono := make(map[string]bool, 64)
	reducerLM := make(map[string]bool, 64)
	todo := make([][]int, 0, 64)

	addShiftedGenerator := func(genIdx int, shift []int) {
		rk := strconv.Itoa(genIdx) + ":" + monoKey(shift)
		if addedRowKeys[rk] {
			return
		}
		addedRowKeys[rk] = true
		shifted := shiftMonomialRatPoly(shift, basis[genIdx])
		polyRows = append(polyRows, shifted)

		lmKey := monoKey(shifted.Terms[0].Exps)
		doneMono[lmKey] = true
		reducerLM[lmKey] = true

		for tIdx := 1; tIdx < len(shifted.Terms); tIdx++ {
			ex := shifted.Terms[tIdx].Exps
			mk := monoKey(ex)
			if !doneMono[mk] {
				doneMono[mk] = true
				todo = append(todo, ex)
			}
		}
	}

	for _, pr := range pairs {
		gI := basis[pr.I]
		gJ := basis[pr.J]
		shiftI := make([]int, numVars)
		shiftJ := make([]int, numVars)
		for k := 0; k < numVars; k++ {
			shiftI[k] = pr.LCM[k] - gI.Terms[0].Exps[k]
			shiftJ[k] = pr.LCM[k] - gJ.Terms[0].Exps[k]
		}
		addShiftedGenerator(pr.I, shiftI)
		addShiftedGenerator(pr.J, shiftJ)
	}

	for len(todo) > 0 {
		m := todo[len(todo)-1]
		todo = todo[:len(todo)-1]

		// Choose the sparsest divisor g_k in basis whose LM divides m
		bestIdx := -1
		bestLen := 0
		for k := 0; k < len(basis); k++ {
			if dividesMonomial(basis[k].Terms[0].Exps, m) {
				if bestIdx == -1 || len(basis[k].Terms) < bestLen {
					bestIdx = k
					bestLen = len(basis[k].Terms)
				}
			}
		}
		if bestIdx != -1 {
			shift := make([]int, numVars)
			lmG := basis[bestIdx].Terms[0].Exps
			for v := 0; v < numVars; v++ {
				shift[v] = m[v] - lmG[v]
			}
			addShiftedGenerator(bestIdx, shift)
		}
	}

	// Collect all distinct monomials across polyRows and sort descending
	monoMap := make(map[string][]int, len(doneMono)+16)
	for _, p := range polyRows {
		for _, t := range p.Terms {
			mk := monoKey(t.Exps)
			if _, ok := monoMap[mk]; !ok {
				monoMap[mk] = t.Exps
			}
		}
	}
	cols := make([][]int, 0, len(monoMap))
	for _, ex := range monoMap {
		cols = append(cols, ex)
	}
	sort.Slice(cols, func(a, b int) bool {
		return CompareMonomials(cols[a], cols[b], order) > 0
	})

	colIdxMap := make(map[string]int, len(cols))
	redColSet := make(map[int]bool, len(reducerLM))
	for c, ex := range cols {
		mk := monoKey(ex)
		colIdxMap[mk] = c
		if reducerLM[mk] {
			redColSet[c] = true
		}
	}

	rows := make([][]MacaulayEntry, len(polyRows))
	for rIdx, p := range polyRows {
		row := make([]MacaulayEntry, len(p.Terms))
		for tIdx, t := range p.Terms {
			row[tIdx] = MacaulayEntry{
				Col:   colIdxMap[monoKey(t.Exps)],
				Coeff: new(big.Rat).Set(t.Coeff),
			}
		}
		rows[rIdx] = row
	}

	return &MacaulayMatrix{
		Columns:        cols,
		Rows:           rows,
		ReducerColumns: redColSet,
	}
}

// reduceMacaulayMatrix performs exact *big.Rat Gaussian RREF reduction on the Macaulay matrix,
// returning monic tail-reduced new basis polynomials whose leading columns lie outside ReducerColumns.
func reduceMacaulayMatrix(mat *MacaulayMatrix, numVars int, stats *F4Stats) []RatPoly {
	numCols := len(mat.Columns)
	if numCols == 0 || len(mat.Rows) == 0 {
		return nil
	}

	pivots := make([][]MacaulayEntry, numCols)
	toReduce := make([][]MacaulayEntry, 0, len(mat.Rows))

	for _, row := range mat.Rows {
		if len(row) == 0 {
			continue
		}
		leadCol := row[0].Col
		if pivots[leadCol] == nil && mat.ReducerColumns[leadCol] {
			// Shifted basis polynomials are already monic!
			pivots[leadCol] = makeMonicSparseRow(row)
		} else {
			toReduce = append(toReduce, row)
		}
	}

	// Preallocate dense *big.Rat row workspace reused across all rows in the batch
	acc := make([]*big.Rat, numCols)
	for c := 0; c < numCols; c++ {
		acc[c] = new(big.Rat)
	}
	nonZero := make([]bool, numCols)
	tmpFactor := new(big.Rat)
	tmpProd := new(big.Rat)

	newPivotCols := make([]int, 0, len(toReduce))

	for _, row := range toReduce {
		minCol := numCols
		for _, ent := range row {
			acc[ent.Col].Set(ent.Coeff)
			nonZero[ent.Col] = true
			if ent.Col < minCol {
				minCol = ent.Col
			}
		}

		for c := minCol; c < numCols; c++ {
			if !nonZero[c] {
				continue
			}
			if acc[c].Sign() == 0 {
				nonZero[c] = false
				continue
			}
			piv := pivots[c]
			if piv == nil {
				continue
			}
			tmpFactor.Set(acc[c])
			acc[c].SetInt64(0)
			nonZero[c] = false

			for pIdx := 1; pIdx < len(piv); pIdx++ {
				k := piv[pIdx].Col
				tmpProd.Mul(tmpFactor, piv[pIdx].Coeff)
				if nonZero[k] {
					acc[k].Sub(acc[k], tmpProd)
					if acc[k].Sign() == 0 {
						nonZero[k] = false
					}
				} else {
					acc[k].Neg(tmpProd)
					if acc[k].Sign() != 0 {
						nonZero[k] = true
					}
				}
			}
		}

		leadCol := -1
		for c := minCol; c < numCols; c++ {
			if nonZero[c] && acc[c].Sign() != 0 {
				leadCol = c
				break
			}
		}
		if leadCol == -1 {
			stats.ZeroReductions++
			continue
		}

		invLead := new(big.Rat).Inv(acc[leadCol])
		newRow := make([]MacaulayEntry, 0, 8)
		for c := leadCol; c < numCols; c++ {
			if nonZero[c] {
				if acc[c].Sign() != 0 {
					val := new(big.Rat)
					if c == leadCol {
						val.SetInt64(1)
					} else {
						val.Mul(acc[c], invLead)
					}
					newRow = append(newRow, MacaulayEntry{Col: c, Coeff: val})
				}
				acc[c].SetInt64(0)
				nonZero[c] = false
			}
		}

		pivots[leadCol] = newRow
		if !mat.ReducerColumns[leadCol] {
			newPivotCols = append(newPivotCols, leadCol)
		}
	}

	if len(newPivotCols) == 0 {
		return nil
	}

	// Sort new pivot columns descending (rightmost/smallest LM first) and back-reduce earlier new pivots
	sort.Slice(newPivotCols, func(a, b int) bool { return newPivotCols[a] > newPivotCols[b] })

	if len(newPivotCols) > 1 {
		for idx := 1; idx < len(newPivotCols); idx++ {
			col := newPivotCols[idx]
			row := pivots[col]
			for _, ent := range row {
				acc[ent.Col].Set(ent.Coeff)
				nonZero[ent.Col] = true
			}
			for prev := idx - 1; prev >= 0; prev-- {
				pCol := newPivotCols[prev]
				if !nonZero[pCol] || acc[pCol].Sign() == 0 {
					continue
				}
				piv := pivots[pCol]
				tmpFactor.Set(acc[pCol])
				acc[pCol].SetInt64(0)
				nonZero[pCol] = false
				for pIdx := 1; pIdx < len(piv); pIdx++ {
					k := piv[pIdx].Col
					tmpProd.Mul(tmpFactor, piv[pIdx].Coeff)
					if nonZero[k] {
						acc[k].Sub(acc[k], tmpProd)
						if acc[k].Sign() == 0 {
							nonZero[k] = false
						}
					} else {
						acc[k].Neg(tmpProd)
						if acc[k].Sign() != 0 {
							nonZero[k] = true
						}
					}
				}
			}
			cleaned := make([]MacaulayEntry, 0, len(row))
			for c := col; c < numCols; c++ {
				if nonZero[c] {
					if acc[c].Sign() != 0 {
						cleaned = append(cleaned, MacaulayEntry{Col: c, Coeff: new(big.Rat).Set(acc[c])})
					}
					acc[c].SetInt64(0)
					nonZero[c] = false
				}
			}
			pivots[col] = cleaned
		}
	}

	out := make([]RatPoly, 0, len(newPivotCols))
	for _, col := range newPivotCols {
		row := pivots[col]
		terms := make([]RatTerm, len(row))
		for i, ent := range row {
			ex := make([]int, numVars)
			copy(ex, mat.Columns[ent.Col])
			terms[i] = RatTerm{Coeff: ent.Coeff, Exps: ex}
		}
		out = append(out, RatPoly{NumVars: numVars, Terms: terms})
	}
	return out
}

func makeMonicSparseRow(row []MacaulayEntry) []MacaulayEntry {
	if len(row) == 0 {
		return row
	}
	lc := row[0].Coeff
	if lc.IsInt() && lc.Num().Cmp(big.NewInt(1)) == 0 {
		return row
	}
	inv := new(big.Rat).Inv(lc)
	out := make([]MacaulayEntry, len(row))
	for i, ent := range row {
		c := new(big.Rat)
		if i == 0 {
			c.SetInt64(1)
		} else {
			c.Mul(ent.Coeff, inv)
		}
		out[i] = MacaulayEntry{Col: ent.Col, Coeff: c}
	}
	return out
}

// ComputeGrobnerF4 computes the unique canonical monic reduced Gröbner basis over Q using Faugere's F4
// symbolic-preprocessing Macaulay matrix reduction, lowest-sugar batch selection, and Gebauer-Moller pruning.
func ComputeGrobnerF4(cfg F4Config) (F4Result, error) {
	n := cfg.NumVars
	if n <= 0 || n > 16 {
		return F4Result{}, fmt.Errorf("grobner: num_vars must be in [1, 16], got %d", n)
	}
	order, err := normalizeOrder(cfg.Order)
	if err != nil {
		return F4Result{}, err
	}
	maxBatches := cfg.MaxBatches
	if maxBatches <= 0 {
		maxBatches = 1000
	}

	initPolys := make([]RatPoly, 0, len(cfg.Generators))
	for _, g := range cfg.Generators {
		ng := makeMonicRatPoly(NewRatPoly(n, order, g.Terms))
		if !ng.IsZero() {
			initPolys = append(initPolys, ng)
		}
	}
	if len(initPolys) == 0 {
		return F4Result{}, errors.New("grobner: at least one non-zero generator is required")
	}

	// Sort initial generators ascending by leading monomial so smaller LMs enter Gebauer-Moller first
	sort.Slice(initPolys, func(a, b int) bool {
		return CompareMonomials(initPolys[a].Terms[0].Exps, initPolys[b].Terms[0].Exps, order) < 0
	})

	var stats F4Stats
	G := make([]RatPoly, 0, len(initPolys)*2)
	sugars := make([]int, 0, len(initPolys)*2)
	var P []CriticalPair

	for _, g := range initPolys {
		rem := ReduceRatPoly(g, G, n, order)
		if rem.IsZero() {
			continue
		}
		monic := makeMonicRatPoly(rem)
		if monic.IsConstant() {
			return F4Result{
				NumVars:      n,
				Order:        order,
				ReducedBasis: []RatPoly{monic},
				Stats:        stats,
			}, nil
		}
		G, sugars, P = gebauerMollerUpdate(G, sugars, P, monic, monic.TotalDegree(), &stats)
	}

	for len(P) > 0 && stats.BatchesProcessed < maxBatches {
		// Lowest-sugar normal selection strategy: select ALL critical pairs attaining minSugar
		minSugar := P[0].Sugar
		for _, pr := range P[1:] {
			if pr.Sugar < minSugar {
				minSugar = pr.Sugar
			}
		}

		batch := make([]CriticalPair, 0, 8)
		remP := make([]CriticalPair, 0, len(P))
		for _, pr := range P {
			if pr.Sugar == minSugar {
				batch = append(batch, pr)
			} else {
				remP = append(remP, pr)
			}
		}
		P = remP

		stats.BatchesProcessed++
		stats.PairsSelected += len(batch)

		mat := SymbolicPreprocessing(batch, G, n, order)
		rCount := len(mat.Rows)
		cCount := len(mat.Columns)
		stats.TotalMacaulayRows += rCount
		if rCount > stats.MaxMacaulayRows {
			stats.MaxMacaulayRows = rCount
		}
		if cCount > stats.MaxMacaulayCols {
			stats.MaxMacaulayCols = cCount
		}

		newPolys := reduceMacaulayMatrix(mat, n, &stats)
		for _, np := range newPolys {
			if np.IsConstant() {
				unitPoly := makeMonicRatPoly(np)
				return F4Result{
					NumVars:      n,
					Order:        order,
					ReducedBasis: []RatPoly{unitPoly},
					Stats:        stats,
				}, nil
			}
			sug := minSugar
			if td := np.TotalDegree(); td > sug {
				sug = td
			}
			G, sugars, P = gebauerMollerUpdate(G, sugars, P, np, sug, &stats)
		}
	}

	reduced := interreduceRatBasis(G, n, order)
	return F4Result{
		NumVars:      n,
		Order:        order,
		ReducedBasis: reduced,
		Stats:        stats,
	}, nil
}

func interreduceRatBasis(G []RatPoly, numVars int, order MonomialOrder) []RatPoly {
	// 1. Minimal Gröbner basis: eliminate redundant leading monomials
	minimal := make([]RatPoly, 0, len(G))
	for i := 0; i < len(G); i++ {
		if G[i].IsZero() {
			continue
		}
		lmI := G[i].Terms[0].Exps
		redundant := false
		for j := 0; j < len(G); j++ {
			if i == j || G[j].IsZero() {
				continue
			}
			lmJ := G[j].Terms[0].Exps
			if dividesMonomial(lmJ, lmI) {
				if !equalExps(lmJ, lmI) || j < i {
					redundant = true
					break
				}
			}
		}
		if !redundant {
			minimal = append(minimal, G[i].Clone())
		}
	}

	// 2. Tail-reduce each element modulo all other elements and make monic
	reduced := make([]RatPoly, len(minimal))
	copy(reduced, minimal)
	for i := 0; i < len(reduced); i++ {
		others := make([]RatPoly, 0, len(reduced)-1)
		for j := 0; j < len(reduced); j++ {
			if i != j {
				others = append(others, reduced[j])
			}
		}
		reduced[i] = makeMonicRatPoly(ReduceRatPoly(reduced[i], others, numVars, order))
	}

	sort.Slice(reduced, func(a, b int) bool {
		return CompareMonomials(reduced[a].Terms[0].Exps, reduced[b].Terms[0].Exps, order) > 0
	})
	return reduced
}

// RadicalMembershipReport summarizes Rabinowitsch's Nullstellensatz radical membership certificate.
type RadicalMembershipReport struct {
	InRadical         bool      `json:"in_radical"`
	InIdealDirectly   bool      `json:"in_ideal_directly"`
	RadicalExponent   int       `json:"radical_exponent"` // Minimal m >= 1 found (up to search cap) with f^m in I
	ExtendedNumVars   int       `json:"extended_num_vars"`
	RabinowitschBasis []RatPoly `json:"rabinowitsch_basis"`
	Stats             F4Stats   `json:"stats"`
}

// ProveRadicalIdealMembership decides constructively whether target f belongs to sqrt(<g_1, ..., g_s>)
// via Rabinowitsch's trick: f in sqrt(I) <=> <g_1, ..., g_s, 1 - t*f> == <1> in Q[x_0, ..., x_{n-1}, t].
func ProveRadicalIdealMembership(
	generators []RatPoly,
	target RatPoly,
	numVars int,
	order MonomialOrder,
) (RadicalMembershipReport, error) {
	if numVars <= 0 || numVars > 15 {
		return RadicalMembershipReport{}, fmt.Errorf("grobner: num_vars must be in [1, 15], got %d", numVars)
	}
	ord, err := normalizeOrder(order)
	if err != nil {
		return RadicalMembershipReport{}, err
	}

	fNorm := NewRatPoly(numVars, ord, target.Terms)
	if fNorm.IsZero() {
		return RadicalMembershipReport{
			InRadical:       true,
			InIdealDirectly: true,
			RadicalExponent: 1,
			ExtendedNumVars: numVars + 1,
			RabinowitschBasis: []RatPoly{
				NewRatPoly(numVars+1, ord, []RatTerm{NewRatTerm(1, 1, make([]int, numVars+1)...)}),
			},
		}, nil
	}

	extVars := numVars + 1
	embedPoly := func(p RatPoly) RatPoly {
		terms := make([]RatTerm, len(p.Terms))
		for i, t := range p.Terms {
			ex := make([]int, extVars)
			copy(ex, t.Exps)
			terms[i] = RatTerm{Coeff: new(big.Rat).Set(t.Coeff), Exps: ex}
		}
		return NewRatPoly(extVars, ord, terms)
	}

	extGens := make([]RatPoly, 0, len(generators)+1)
	for _, g := range generators {
		eg := embedPoly(g)
		if !eg.IsZero() {
			extGens = append(extGens, eg)
		}
	}
	if len(extGens) == 0 {
		return RadicalMembershipReport{}, errors.New("grobner: at least one non-zero generator is required")
	}

	// Construct Rabinowitsch polynomial: 1 - t * f(x) where t = x_{numVars}
	rabTerms := make([]RatTerm, 0, len(fNorm.Terms)+1)
	rabTerms = append(rabTerms, RatTerm{
		Coeff: big.NewRat(1, 1),
		Exps:  make([]int, extVars),
	})
	for _, t := range fNorm.Terms {
		ex := make([]int, extVars)
		copy(ex, t.Exps)
		ex[numVars] = 1
		rabTerms = append(rabTerms, RatTerm{
			Coeff: new(big.Rat).Neg(t.Coeff),
			Exps:  ex,
		})
	}
	extGens = append(extGens, NewRatPoly(extVars, ord, rabTerms))

	rabRes, err := ComputeGrobnerF4(F4Config{
		NumVars:    extVars,
		Order:      ord,
		Generators: extGens,
	})
	if err != nil {
		return RadicalMembershipReport{}, err
	}

	inRadical := len(rabRes.ReducedBasis) == 1 && rabRes.ReducedBasis[0].IsConstant()
	inIdeal := false
	radExp := 0

	if inRadical {
		baseRes, err := ComputeGrobnerF4(F4Config{
			NumVars:    numVars,
			Order:      ord,
			Generators: generators,
		})
		if err == nil {
			pow := fNorm
			for m := 1; m <= 16; m++ {
				if ReduceRatPoly(pow, baseRes.ReducedBasis, numVars, ord).IsZero() {
					radExp = m
					if m == 1 {
						inIdeal = true
					}
					break
				}
				pow = ReduceRatPoly(MulRatPoly(pow, fNorm, numVars, ord), baseRes.ReducedBasis, numVars, ord)
			}
		}
	}

	return RadicalMembershipReport{
		InRadical:         inRadical,
		InIdealDirectly:   inIdeal,
		RadicalExponent:   radExp,
		ExtendedNumVars:   extVars,
		RabinowitschBasis: rabRes.ReducedBasis,
		Stats:             rabRes.Stats,
	}, nil
}

// QuotientStaircaseReport summarizes the monomial staircase, vector-space dimension dim_Q(Q[x]/I),
// Artinian Hilbert degree counts, and exact multiplication companion matrices M_{x_i}.
type QuotientStaircaseReport struct {
	NumVars              int              `json:"num_vars"`
	Order                MonomialOrder    `json:"order"`
	ReducedBasis         []RatPoly        `json:"reduced_basis"`
	IsUnitIdeal          bool             `json:"is_unit_ideal"`
	IsZeroDimensional    bool             `json:"is_zero_dimensional"`
	PurePowerDegrees     []int            `json:"pure_power_degrees"`
	VectorSpaceDimension int              `json:"vector_space_dimension"` // dim_Q(Q[x]/I), or -1 if positive-dimensional
	StandardMonomials    [][]int          `json:"standard_monomials"`
	DegreeCounts         []int            `json:"degree_counts"`
	CompanionMatrices    [][][]*big.Rat   `json:"companion_matrices"`
	CompanionTraces      []*big.Rat       `json:"companion_traces"`
	CommutingVerified    bool             `json:"commuting_verified"`
}

// AnalyzeQuotientAlgebra computes the reduced F4 Gröbner basis of I = <generators>, decides whether
// A = Q[x]/I is zero-dimensional (every variable x_i admits a pure-power leading term x_i^{d_i}),
// enumerates all standard monomials under the staircase to determine dim_Q(Q[x]/I), and builds the
// exact commuting multiplication companion matrices M_{x_i} over *big.Rat.
func AnalyzeQuotientAlgebra(generators []RatPoly, numVars int, order MonomialOrder) (QuotientStaircaseReport, error) {
	f4Res, err := ComputeGrobnerF4(F4Config{
		NumVars:    numVars,
		Order:      order,
		Generators: generators,
	})
	if err != nil {
		return QuotientStaircaseReport{}, err
	}
	G := f4Res.ReducedBasis
	ord := f4Res.Order

	if len(G) == 1 && G[0].IsConstant() {
		return QuotientStaircaseReport{
			NumVars:              numVars,
			Order:                ord,
			ReducedBasis:         G,
			IsUnitIdeal:          true,
			IsZeroDimensional:    true,
			PurePowerDegrees:     make([]int, numVars),
			VectorSpaceDimension: 0,
			CommutingVerified:    true,
		}, nil
	}

	// Check Finiteness Criterion: every variable i in 0..numVars-1 must have a pure power x_i^{d_i} in LM(G)
	pureDegs := make([]int, numVars)
	for _, g := range G {
		lm := g.Terms[0].Exps
		nonZeroVar := -1
		pure := true
		for v, e := range lm {
			if e > 0 {
				if nonZeroVar != -1 {
					pure = false
					break
				}
				nonZeroVar = v
			}
		}
		if pure && nonZeroVar != -1 {
			d := lm[nonZeroVar]
			if pureDegs[nonZeroVar] == 0 || d < pureDegs[nonZeroVar] {
				pureDegs[nonZeroVar] = d
			}
		}
	}

	zeroDim := true
	for v := 0; v < numVars; v++ {
		if pureDegs[v] == 0 {
			zeroDim = false
			break
		}
	}

	if !zeroDim {
		return QuotientStaircaseReport{
			NumVars:              numVars,
			Order:                ord,
			ReducedBasis:         G,
			IsUnitIdeal:          false,
			IsZeroDimensional:    false,
			PurePowerDegrees:     pureDegs,
			VectorSpaceDimension: -1,
		}, nil
	}

	// Enumerate standard monomials x^alpha not divisible by any LM(g) via pruned backtracking
	isInLM := func(cand []int) bool {
		for _, g := range G {
			if dividesMonomial(g.Terms[0].Exps, cand) {
				return true
			}
		}
		return false
	}

	var stdMonos [][]int
	cur := make([]int, numVars)
	var backtrack func(v int)
	backtrack = func(v int) {
		if v == numVars {
			cp := make([]int, numVars)
			copy(cp, cur)
			stdMonos = append(stdMonos, cp)
			return
		}
		for e := 0; e < pureDegs[v]; e++ {
			cur[v] = e
			for rem := v + 1; rem < numVars; rem++ {
				cur[rem] = 0
			}
			if isInLM(cur) {
				// Any larger exponent at v (or subsequent variables) will remain divisible!
				cur[v] = 0
				break
			}
			backtrack(v + 1)
		}
		cur[v] = 0
	}
	backtrack(0)

	// Sort standard monomials ascending in MonomialOrder so e_0 = 1
	sort.Slice(stdMonos, func(a, b int) bool {
		return CompareMonomials(stdMonos[a], stdMonos[b], ord) < 0
	})

	dim := len(stdMonos)
	monoIndex := make(map[string]int, dim)
	maxDeg := 0
	for idx, m := range stdMonos {
		monoIndex[monoKey(m)] = idx
		if d := totalDegExps(m); d > maxDeg {
			maxDeg = d
		}
	}
	degCounts := make([]int, maxDeg+1)
	for _, m := range stdMonos {
		degCounts[totalDegExps(m)]++
	}

	// Build multiplication companion matrices M_{x_v} of size dim x dim over *big.Rat
	companions := make([][][]*big.Rat, numVars)
	traces := make([]*big.Rat, numVars)

	for v := 0; v < numVars; v++ {
		matV := make([][]*big.Rat, dim)
		for r := 0; r < dim; r++ {
			matV[r] = make([]*big.Rat, dim)
			for c := 0; c < dim; c++ {
				matV[r][c] = new(big.Rat)
			}
		}

		for col, m := range stdMonos {
			shifted := make([]int, numVars)
			copy(shifted, m)
			shifted[v]++
			prodPoly := RatPoly{
				NumVars: numVars,
				Terms:   []RatTerm{{Coeff: big.NewRat(1, 1), Exps: shifted}},
			}
			nf := ReduceRatPoly(prodPoly, G, numVars, ord)
			for _, t := range nf.Terms {
				if row, ok := monoIndex[monoKey(t.Exps)]; ok {
					matV[row][col].Set(t.Coeff)
				}
			}
		}

		tr := new(big.Rat)
		for d := 0; d < dim; d++ {
			tr.Add(tr, matV[d][d])
		}
		companions[v] = matV
		traces[v] = tr
	}

	commOK := verifyRationalMatricesCommute(companions, dim)

	return QuotientStaircaseReport{
		NumVars:              numVars,
		Order:                ord,
		ReducedBasis:         G,
		IsUnitIdeal:          false,
		IsZeroDimensional:    true,
		PurePowerDegrees:     pureDegs,
		VectorSpaceDimension: dim,
		StandardMonomials:    stdMonos,
		DegreeCounts:         degCounts,
		CompanionMatrices:    companions,
		CompanionTraces:      traces,
		CommutingVerified:    commOK,
	}, nil
}

func verifyRationalMatricesCommute(mats [][][]*big.Rat, dim int) bool {
	if len(mats) <= 1 || dim <= 1 {
		return true
	}
	ab := new(big.Rat)
	ba := new(big.Rat)
	prod := new(big.Rat)

	for p := 0; p < len(mats); p++ {
		for q := p + 1; q < len(mats); q++ {
			A, B := mats[p], mats[q]
			for i := 0; i < dim; i++ {
				for j := 0; j < dim; j++ {
					ab.SetInt64(0)
					ba.SetInt64(0)
					for k := 0; k < dim; k++ {
						if A[i][k].Sign() != 0 && B[k][j].Sign() != 0 {
							prod.Mul(A[i][k], B[k][j])
							ab.Add(ab, prod)
						}
						if B[i][k].Sign() != 0 && A[k][j].Sign() != 0 {
							prod.Mul(B[i][k], A[k][j])
							ba.Add(ba, prod)
						}
					}
					if ab.Cmp(ba) != 0 {
						return false
					}
				}
			}
		}
	}
	return true
}
