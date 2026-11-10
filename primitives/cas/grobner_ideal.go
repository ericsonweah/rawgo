package cas

import (
	"errors"
	"math"
	"sort"
)

// GrobnerTerm represents c * x^e_0 * y^e_1 ...
type GrobnerTerm struct {
	Coeff float64 `json:"coeff"`
	Exps  []int   `json:"exps"`
}

// GrobnerIdealReport summarizes a Buchberger Grobner basis ideal membership check inside CAS.
type GrobnerIdealReport struct {
	BasisSize             int             `json:"basisSize"`
	SPolynomialsEvaluated int             `json:"sPolynomialsEvaluated"`
	RemainderTerms        []GrobnerTerm   `json:"remainderTerms"`
	InIdeal               bool            `json:"inIdeal"`
}

// VerifyPolynomialIdealMembershipBuchberger computes a lexicographic Buchberger Grobner basis
// for generators and tests whether candidate reduces to zero modulo the basis.
func VerifyPolynomialIdealMembershipBuchberger(numVars int, generators [][]GrobnerTerm, candidate []GrobnerTerm) (GrobnerIdealReport, error) {
	if numVars <= 0 || len(generators) == 0 {
		return GrobnerIdealReport{}, errors.New("cas: invalid Grobner inputs")
	}
	cmp := func(a, b []int) int {
		for i := 0; i < numVars; i++ {
			if a[i] != b[i] {
				if a[i] > b[i] {
					return 1
				}
				return -1
			}
		}
		return 0
	}
	norm := func(p []GrobnerTerm) []GrobnerTerm {
		var c []GrobnerTerm
		for _, t := range p {
			if math.Abs(t.Coeff) <= 1e-10 {
				continue
			}
			ex := make([]int, numVars)
			copy(ex, t.Exps)
			c = append(c, GrobnerTerm{Coeff: t.Coeff, Exps: ex})
		}
		sort.Slice(c, func(i, j int) bool { return cmp(c[i].Exps, c[j].Exps) > 0 })
		var m []GrobnerTerm
		for _, t := range c {
			if len(m) > 0 && cmp(m[len(m)-1].Exps, t.Exps) == 0 {
				m[len(m)-1].Coeff += t.Coeff
				if math.Abs(m[len(m)-1].Coeff) <= 1e-10 {
					m = m[:len(m)-1]
				}
			} else {
				m = append(m, t)
			}
		}
		return m
	}
	sub := func(a, b []GrobnerTerm) []GrobnerTerm {
		out := append([]GrobnerTerm(nil), a...)
		for _, t := range b {
			out = append(out, GrobnerTerm{Coeff: -t.Coeff, Exps: t.Exps})
		}
		return norm(out)
	}
	mulTerm := func(tm GrobnerTerm, p []GrobnerTerm) []GrobnerTerm {
		out := make([]GrobnerTerm, len(p))
		for i, pt := range p {
			ex := make([]int, numVars)
			for k := 0; k < numVars; k++ {
				ex[k] = tm.Exps[k] + pt.Exps[k]
			}
			out[i] = GrobnerTerm{Coeff: tm.Coeff * pt.Coeff, Exps: ex}
		}
		return norm(out)
	}
	divs := func(d, tgt []int) bool {
		for i := 0; i < numVars; i++ {
			if d[i] > tgt[i] {
				return false
			}
		}
		return true
	}
	reduce := func(p []GrobnerTerm, basis [][]GrobnerTerm) []GrobnerTerm {
		f := norm(p)
		var rem []GrobnerTerm
		for len(f) > 0 {
			lt := f[0]
			red := false
			for _, g := range basis {
				if len(g) > 0 && divs(g[0].Exps, lt.Exps) {
					dex := make([]int, numVars)
					for i := 0; i < numVars; i++ {
						dex[i] = lt.Exps[i] - g[0].Exps[i]
					}
					f = sub(f, mulTerm(GrobnerTerm{Coeff: lt.Coeff / g[0].Coeff, Exps: dex}, g))
					red = true
					break
				}
			}
			if !red {
				rem = append(rem, lt)
				f = f[1:]
			}
		}
		return norm(rem)
	}

	var G [][]GrobnerTerm
	for _, g := range generators {
		if ng := norm(g); len(ng) > 0 {
			G = append(G, ng)
		}
	}
	type pair struct{ i, j int }
	var pairs []pair
	for i := 0; i < len(G); i++ {
		for j := i + 1; j < len(G); j++ {
			pairs = append(pairs, pair{i, j})
		}
	}
	sCount := 0
	for len(pairs) > 0 && sCount < 200 {
		pr := pairs[0]
		pairs = pairs[1:]
		sCount++
		f, g := G[pr.i], G[pr.j]
		mf := make([]int, numVars)
		mg := make([]int, numVars)
		for k := 0; k < numVars; k++ {
			mx := f[0].Exps[k]
			if g[0].Exps[k] > mx {
				mx = g[0].Exps[k]
			}
			mf[k] = mx - f[0].Exps[k]
			mg[k] = mx - g[0].Exps[k]
		}
		sp := sub(
			mulTerm(GrobnerTerm{Coeff: 1.0 / f[0].Coeff, Exps: mf}, f),
			mulTerm(GrobnerTerm{Coeff: 1.0 / g[0].Coeff, Exps: mg}, g),
		)
		rem := reduce(sp, G)
		if len(rem) > 0 {
			idx := len(G)
			G = append(G, rem)
			for k := 0; k < idx; k++ {
				pairs = append(pairs, pair{k, idx})
			}
		}
	}
	rem := reduce(candidate, G)
	return GrobnerIdealReport{
		BasisSize:             len(G),
		SPolynomialsEvaluated: sCount,
		RemainderTerms:        rem,
		InIdeal:               len(rem) == 0,
	}, nil
}
