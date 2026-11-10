// Package grobner implements a zero-dependency Buchberger reduced Grobner basis
// solver over multivariate polynomials with Lex, GrLex, and GRevLex monomial orderings,
// S-polynomial reduction, and ideal membership testing.
package grobner

import (
	"errors"
	"math"
	"sort"
)

const coeffEps = 1e-10

// Term represents c * x_0^{e_0} * ... * x_{n-1}^{e_{n-1}}.
type Term struct {
	Coeff float64 `json:"coeff"`
	Exps  []int   `json:"exps"`
}

// Polynomial is a sum of Terms sorted in descending monomial order.
type Polynomial struct {
	Terms []Term `json:"terms"`
}

// Config parameterizes a Buchberger reduced Grobner basis computation and ideal membership query.
type Config struct {
	NumVars        int          `json:"numVars"`
	Order          string       `json:"order"` // "lex", "grlex", "grevlex"
	Generators     []Polynomial `json:"generators"`
	TestPolynomial *Polynomial  `json:"testPolynomial,omitempty"`
}

// Analysis summarizes the reduced Grobner basis, S-polynomial reductions, and ideal membership result.
type Analysis struct {
	NumVars               int          `json:"numVars"`
	Order                 string       `json:"order"`
	ReducedBasis          []Polynomial `json:"reducedBasis"`
	SPolynomialsEvaluated int          `json:"sPolynomialsEvaluated"`
	ZeroReductions        int          `json:"zeroReductions"`
	TestRemainder         Polynomial   `json:"testRemainder"`
	InIdeal               bool         `json:"inIdeal"`
}

func compareExps(a, b []int, order string) int {
	n := len(a)
	if order == "grlex" || order == "grevlex" {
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
		if order == "grevlex" {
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
	// Default "lex" (or tie-breaker for "grlex")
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

func normalizePoly(p Polynomial, nVars int, order string) Polynomial {
	var clean []Term
	for _, t := range p.Terms {
		if math.Abs(t.Coeff) <= coeffEps {
			continue
		}
		exps := make([]int, nVars)
		copy(exps, t.Exps)
		clean = append(clean, Term{Coeff: t.Coeff, Exps: exps})
	}
	sort.Slice(clean, func(i, j int) bool {
		return compareExps(clean[i].Exps, clean[j].Exps, order) > 0
	})
	var merged []Term
	for _, t := range clean {
		if len(merged) > 0 && compareExps(merged[len(merged)-1].Exps, t.Exps, order) == 0 {
			merged[len(merged)-1].Coeff += t.Coeff
			if math.Abs(merged[len(merged)-1].Coeff) <= coeffEps {
				merged = merged[:len(merged)-1]
			}
		} else {
			merged = append(merged, t)
		}
	}
	return Polynomial{Terms: merged}
}

func makeMonic(p Polynomial) Polynomial {
	if len(p.Terms) == 0 {
		return p
	}
	lc := p.Terms[0].Coeff
	out := make([]Term, len(p.Terms))
	for i, t := range p.Terms {
		ex := make([]int, len(t.Exps))
		copy(ex, t.Exps)
		out[i] = Term{Coeff: t.Coeff / lc, Exps: ex}
	}
	return Polynomial{Terms: out}
}

func addPoly(a, b Polynomial, nVars int, order string) Polynomial {
	terms := make([]Term, 0, len(a.Terms)+len(b.Terms))
	terms = append(terms, a.Terms...)
	terms = append(terms, b.Terms...)
	return normalizePoly(Polynomial{Terms: terms}, nVars, order)
}

func subPoly(a, b Polynomial, nVars int, order string) Polynomial {
	terms := make([]Term, 0, len(a.Terms)+len(b.Terms))
	terms = append(terms, a.Terms...)
	for _, t := range b.Terms {
		terms = append(terms, Term{Coeff: -t.Coeff, Exps: t.Exps})
	}
	return normalizePoly(Polynomial{Terms: terms}, nVars, order)
}

func mulTermPoly(tm Term, p Polynomial, nVars int, order string) Polynomial {
	out := make([]Term, len(p.Terms))
	for i, pt := range p.Terms {
		ex := make([]int, nVars)
		for k := 0; k < nVars; k++ {
			ex[k] = tm.Exps[k] + pt.Exps[k]
		}
		out[i] = Term{Coeff: tm.Coeff * pt.Coeff, Exps: ex}
	}
	return normalizePoly(Polynomial{Terms: out}, nVars, order)
}

func dividesMonomial(divisor, target []int) bool {
	for i := range divisor {
		if divisor[i] > target[i] {
			return false
		}
	}
	return true
}

func sPolynomial(f, g Polynomial, nVars int, order string) Polynomial {
	ltF := f.Terms[0]
	ltG := g.Terms[0]
	lcm := make([]int, nVars)
	mulF := make([]int, nVars)
	mulG := make([]int, nVars)
	for i := 0; i < nVars; i++ {
		if ltF.Exps[i] > ltG.Exps[i] {
			lcm[i] = ltF.Exps[i]
		} else {
			lcm[i] = ltG.Exps[i]
		}
		mulF[i] = lcm[i] - ltF.Exps[i]
		mulG[i] = lcm[i] - ltG.Exps[i]
	}
	termF := mulTermPoly(Term{Coeff: 1.0 / ltF.Coeff, Exps: mulF}, f, nVars, order)
	termG := mulTermPoly(Term{Coeff: 1.0 / ltG.Coeff, Exps: mulG}, g, nVars, order)
	return subPoly(termF, termG, nVars, order)
}

// ReducePolynomial computes the normal-form remainder of p modulo basis G.
func ReducePolynomial(p Polynomial, basis []Polynomial, nVars int, order string) Polynomial {
	f := normalizePoly(p, nVars, order)
	var rem []Term
	for len(f.Terms) > 0 {
		lt := f.Terms[0]
		reduced := false
		for _, g := range basis {
			if len(g.Terms) == 0 {
				continue
			}
			ltG := g.Terms[0]
			if dividesMonomial(ltG.Exps, lt.Exps) {
				diffExps := make([]int, nVars)
				for i := 0; i < nVars; i++ {
					diffExps[i] = lt.Exps[i] - ltG.Exps[i]
				}
				qTerm := Term{Coeff: lt.Coeff / ltG.Coeff, Exps: diffExps}
				f = subPoly(f, mulTermPoly(qTerm, g, nVars, order), nVars, order)
				reduced = true
				break
			}
		}
		if !reduced {
			rem = append(rem, lt)
			f = Polynomial{Terms: f.Terms[1:]}
		}
	}
	return normalizePoly(Polynomial{Terms: rem}, nVars, order)
}

// ComputeReducedGrobnerBasis runs Buchberger's algorithm and interreduces the basis to canonical monic form.
func ComputeReducedGrobnerBasis(cfg Config) (Analysis, error) {
	n := cfg.NumVars
	if n <= 0 || n > 8 {
		return Analysis{}, errors.New("grobner: numVars must be in [1, 8]")
	}
	order := cfg.Order
	if order == "" {
		order = "lex"
	}
	if order != "lex" && order != "grlex" && order != "grevlex" {
		return Analysis{}, errors.New("grobner: order must be lex, grlex, or grevlex")
	}
	var G []Polynomial
	for _, g := range cfg.Generators {
		np := makeMonic(normalizePoly(g, n, order))
		if len(np.Terms) > 0 {
			G = append(G, np)
		}
	}
	if len(G) == 0 {
		return Analysis{}, errors.New("grobner: generators must contain at least one non-zero polynomial")
	}

	type pair struct{ i, j int }
	var pairs []pair
	for i := 0; i < len(G); i++ {
		for j := i + 1; j < len(G); j++ {
			pairs = append(pairs, pair{i, j})
		}
	}

	sPolys := 0
	zeroReds := 0
	maxIter := 250
	for len(pairs) > 0 && sPolys < maxIter {
		pr := pairs[0]
		pairs = pairs[1:]
		sPolys++
		sp := sPolynomial(G[pr.i], G[pr.j], n, order)
		rem := ReducePolynomial(sp, G, n, order)
		if len(rem.Terms) == 0 {
			zeroReds++
			continue
		}
		monicRem := makeMonic(rem)
		newIdx := len(G)
		G = append(G, monicRem)
		for k := 0; k < newIdx; k++ {
			pairs = append(pairs, pair{k, newIdx})
		}
	}

	// Minimal basis: remove any g_i whose leading monomial is divisible by LM(g_j) for j != i
	var minimal []Polynomial
	for i := 0; i < len(G); i++ {
		redundant := false
		for j := 0; j < len(G); j++ {
			if i == j {
				continue
			}
			if dividesMonomial(G[j].Terms[0].Exps, G[i].Terms[0].Exps) {
				if compareExps(G[j].Terms[0].Exps, G[i].Terms[0].Exps, order) != 0 || j < i {
					redundant = true
					break
				}
			}
		}
		if !redundant {
			minimal = append(minimal, G[i])
		}
	}

	// Reduced basis: reduce each polynomial modulo all other elements in minimal
	reduced := make([]Polynomial, len(minimal))
	copy(reduced, minimal)
	for i := 0; i < len(reduced); i++ {
		others := make([]Polynomial, 0, len(reduced)-1)
		for j := 0; j < len(reduced); j++ {
			if i != j {
				others = append(others, reduced[j])
			}
		}
		reduced[i] = makeMonic(ReducePolynomial(reduced[i], others, n, order))
	}

	sort.Slice(reduced, func(i, j int) bool {
		return compareExps(reduced[i].Terms[0].Exps, reduced[j].Terms[0].Exps, order) > 0
	})

	var testRem Polynomial
	inIdeal := false
	if cfg.TestPolynomial != nil {
		testRem = ReducePolynomial(*cfg.TestPolynomial, reduced, n, order)
		inIdeal = len(testRem.Terms) == 0
	}

	return Analysis{
		NumVars:               n,
		Order:                 order,
		ReducedBasis:          reduced,
		SPolynomialsEvaluated: sPolys,
		ZeroReductions:        zeroReds,
		TestRemainder:         testRem,
		InIdeal:               inIdeal,
	}, nil
}
