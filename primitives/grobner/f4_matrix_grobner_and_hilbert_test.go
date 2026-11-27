package grobner

import (
	"math/big"
	"testing"
)

// assertCanonicalReducedGrobnerBasis certifies via Buchberger's S-polynomial theorem and tail-divisibility
// checks that res.ReducedBasis is the unique canonical monic reduced Gröbner basis of generators.
func assertCanonicalReducedGrobnerBasis(t *testing.T, label string, generators []RatPoly, res F4Result) {
	t.Helper()
	G := res.ReducedBasis
	n := res.NumVars
	ord := res.Order

	if len(G) == 0 {
		t.Fatalf("%s: empty reduced basis", label)
	}

	// 1. Every original generator must reduce to 0 modulo G
	for idx, f := range generators {
		rem := ReduceRatPoly(f, G, n, ord)
		if !rem.IsZero() {
			t.Fatalf("%s: generator %d did not reduce to 0 modulo G: rem=%+v", label, idx, rem)
		}
	}

	// 2. Monic + mutually completely tail-reduced check
	one := big.NewRat(1, 1)
	for i, gi := range G {
		if gi.LeadingCoeff().Cmp(one) != 0 {
			t.Fatalf("%s: basis element %d is not monic: lc=%v", label, i, gi.LeadingCoeff())
		}
		for j, gj := range G {
			if i == j {
				continue
			}
			lmJ := gj.LeadingMonomial()
			for _, term := range gi.Terms {
				if dividesMonomial(lmJ, term.Exps) {
					t.Fatalf("%s: basis element %d term %v is divisible by LM(g_%d)=%v", label, i, term.Exps, j, lmJ)
				}
			}
		}
	}

	// 3. Buchberger's Theorem: every S-polynomial S(g_i, g_j) must reduce to 0 modulo G
	for i := 0; i < len(G); i++ {
		for j := i + 1; j < len(G); j++ {
			lmI := G[i].LeadingMonomial()
			lmJ := G[j].LeadingMonomial()
			lcm := lcmMonomial(lmI, lmJ)
			shI := make([]int, n)
			shJ := make([]int, n)
			for v := 0; v < n; v++ {
				shI[v] = lcm[v] - lmI[v]
				shJ[v] = lcm[v] - lmJ[v]
			}
			sp := SubRatPoly(shiftMonomialRatPoly(shI, G[i]), shiftMonomialRatPoly(shJ, G[j]), n, ord)
			rem := ReduceRatPoly(sp, G, n, ord)
			if !rem.IsZero() {
				t.Fatalf("%s: S(g_%d, g_%d) failed zero reduction: rem=%+v", label, i, j, rem)
			}
		}
	}
}

func buildCyclic4Generators(ord MonomialOrder) []RatPoly {
	// c1 = x0 + x1 + x2 + x3
	c1 := NewRatPoly(4, ord, []RatTerm{
		NewRatTerm(1, 1, 1, 0, 0, 0),
		NewRatTerm(1, 1, 0, 1, 0, 0),
		NewRatTerm(1, 1, 0, 0, 1, 0),
		NewRatTerm(1, 1, 0, 0, 0, 1),
	})
	// c2 = x0*x1 + x1*x2 + x2*x3 + x3*x0
	c2 := NewRatPoly(4, ord, []RatTerm{
		NewRatTerm(1, 1, 1, 1, 0, 0),
		NewRatTerm(1, 1, 0, 1, 1, 0),
		NewRatTerm(1, 1, 0, 0, 1, 1),
		NewRatTerm(1, 1, 1, 0, 0, 1),
	})
	// c3 = x0*x1*x2 + x1*x2*x3 + x2*x3*x0 + x3*x0*x1
	c3 := NewRatPoly(4, ord, []RatTerm{
		NewRatTerm(1, 1, 1, 1, 1, 0),
		NewRatTerm(1, 1, 0, 1, 1, 1),
		NewRatTerm(1, 1, 1, 0, 1, 1),
		NewRatTerm(1, 1, 1, 1, 0, 1),
	})
	// c4 = x0*x1*x2*x3 - 1
	c4 := NewRatPoly(4, ord, []RatTerm{
		NewRatTerm(1, 1, 1, 1, 1, 1),
		NewRatTerm(-1, 1, 0, 0, 0, 0),
	})
	return []RatPoly{c1, c2, c3, c4}
}

func buildKatsura3Generators(ord MonomialOrder) []RatPoly {
	// Variables u0, u1, u2, u3:
	// f0 = u0 + 2*u1 + 2*u2 + 2*u3 - 1
	f0 := NewRatPoly(4, ord, []RatTerm{
		NewRatTerm(1, 1, 1, 0, 0, 0),
		NewRatTerm(2, 1, 0, 1, 0, 0),
		NewRatTerm(2, 1, 0, 0, 1, 0),
		NewRatTerm(2, 1, 0, 0, 0, 1),
		NewRatTerm(-1, 1, 0, 0, 0, 0),
	})
	// f1 = u0^2 + 2*u1^2 + 2*u2^2 + 2*u3^2 - u0
	f1 := NewRatPoly(4, ord, []RatTerm{
		NewRatTerm(1, 1, 2, 0, 0, 0),
		NewRatTerm(2, 1, 0, 2, 0, 0),
		NewRatTerm(2, 1, 0, 0, 2, 0),
		NewRatTerm(2, 1, 0, 0, 0, 2),
		NewRatTerm(-1, 1, 1, 0, 0, 0),
	})
	// f2 = 2*u0*u1 + 2*u1*u2 + 2*u2*u3 - u1
	f2 := NewRatPoly(4, ord, []RatTerm{
		NewRatTerm(2, 1, 1, 1, 0, 0),
		NewRatTerm(2, 1, 0, 1, 1, 0),
		NewRatTerm(2, 1, 0, 0, 1, 1),
		NewRatTerm(-1, 1, 0, 1, 0, 0),
	})
	// f3 = u1^2 + 2*u0*u2 + 2*u1*u3 - u2
	f3 := NewRatPoly(4, ord, []RatTerm{
		NewRatTerm(1, 1, 0, 2, 0, 0),
		NewRatTerm(2, 1, 1, 0, 1, 0),
		NewRatTerm(2, 1, 0, 1, 0, 1),
		NewRatTerm(-1, 1, 0, 0, 1, 0),
	})
	return []RatPoly{f0, f1, f2, f3}
}

func TestVersionAndF4Cyclic4Katsura3TwistedCubicAndNoArbitrage(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %q", Version)
	}

	// 1. Cyclic-4 across GrevLex, GrLex, and Lex
	for _, ord := range []MonomialOrder{OrderGrevLex, OrderGrLex, OrderLex} {
		gens := buildCyclic4Generators(ord)
		res, err := ComputeGrobnerF4(F4Config{
			NumVars:    4,
			Order:      ord,
			Generators: gens,
		})
		if err != nil {
			t.Fatalf("ComputeGrobnerF4(Cyclic-4, %s) failed: %v", ord, err)
		}
		assertCanonicalReducedGrobnerBasis(t, "Cyclic-4/"+string(ord), gens, res)
		if ord == OrderGrevLex && len(res.ReducedBasis) != 7 {
			t.Fatalf("expected 7 canonical polynomials in Cyclic-4 GrevLex basis, got %d", len(res.ReducedBasis))
		}
		if res.Stats.PairsPrunedGM == 0 {
			t.Fatalf("expected Gebauer-Moller pair pruning on Cyclic-4 (%s), got stats=%+v", ord, res.Stats)
		}
		t.Logf("Cyclic-4 (%s): basis=%d, batches=%d, selected=%d, prunedGM=%d, maxMat=%dx%d",
			ord, len(res.ReducedBasis), res.Stats.BatchesProcessed, res.Stats.PairsSelected,
			res.Stats.PairsPrunedGM, res.Stats.MaxMacaulayRows, res.Stats.MaxMacaulayCols)
	}

	// Cyclic-4 is a 1-dimensional curve (x2 = -x0, x3 = -x1, x0^2*x1^2 = 1), so NOT zero-dimensional!
	cycStair, err := AnalyzeQuotientAlgebra(buildCyclic4Generators(OrderGrevLex), 4, OrderGrevLex)
	if err != nil {
		t.Fatalf("AnalyzeQuotientAlgebra(Cyclic-4) failed: %v", err)
	}
	if cycStair.IsZeroDimensional {
		t.Fatalf("expected Cyclic-4 quotient algebra to be positive-dimensional (1D), got zero-dimensional")
	}

	// 2. Katsura-3 across GrevLex, GrLex, and Lex (exact big.Rat avoids float drift completely!)
	for _, ord := range []MonomialOrder{OrderGrevLex, OrderGrLex, OrderLex} {
		gens := buildKatsura3Generators(ord)
		res, err := ComputeGrobnerF4(F4Config{
			NumVars:    4,
			Order:      ord,
			Generators: gens,
		})
		if err != nil {
			t.Fatalf("ComputeGrobnerF4(Katsura-3, %s) failed: %v", ord, err)
		}
		assertCanonicalReducedGrobnerBasis(t, "Katsura-3/"+string(ord), gens, res)
		t.Logf("Katsura-3 (%s): basis=%d, batches=%d, selected=%d, prunedGM=%d, maxMat=%dx%d",
			ord, len(res.ReducedBasis), res.Stats.BatchesProcessed, res.Stats.PairsSelected,
			res.Stats.PairsPrunedGM, res.Stats.MaxMacaulayRows, res.Stats.MaxMacaulayCols)
	}

	// 3. Twisted Cubic I = <y - x^2, z - x^3> in Q[x, y, z]
	for _, ord := range []MonomialOrder{OrderGrevLex, OrderGrLex, OrderLex} {
		tcGens := []RatPoly{
			NewRatPoly(3, ord, []RatTerm{NewRatTerm(1, 1, 2, 0, 0), NewRatTerm(-1, 1, 0, 1, 0)}), // x^2 - y
			NewRatPoly(3, ord, []RatTerm{NewRatTerm(1, 1, 3, 0, 0), NewRatTerm(-1, 1, 0, 0, 1)}), // x^3 - z
		}
		res, err := ComputeGrobnerF4(F4Config{NumVars: 3, Order: ord, Generators: tcGens})
		if err != nil {
			t.Fatalf("Twisted cubic (%s) failed: %v", ord, err)
		}
		assertCanonicalReducedGrobnerBasis(t, "TwistedCubic/"+string(ord), tcGens, res)
		// Known determinant identity y^3 - z^2 = (x^2)^3 - (x^3)^2 = 0 must lie in I!
		cusp := NewRatPoly(3, ord, []RatTerm{NewRatTerm(1, 1, 0, 3, 0), NewRatTerm(-1, 1, 0, 0, 2)})
		if !ReduceRatPoly(cusp, res.ReducedBasis, 3, ord).IsZero() {
			t.Fatalf("expected y^3 - z^2 to reduce to 0 in twisted cubic ideal (%s)", ord)
		}
	}

	// 4. Multi-Asset Polynomial No-Arbitrage Pricing Ideal in State Prices (q0, q1, q2):
	// True risk-neutral Arrow-Debreu kernel q* = (2/11, 3/11, 5/11):
	//   Bond:        q0 + q1 + q2 - 10/11 = 0
	//   Asset 1:     q0 + 2*q1 + 3*q2 - 23/11 = 0
	//   Power Swap:  q0^2 + q1^2 + q2^2 - 38/121 = 0
	mktGens := []RatPoly{
		NewRatPoly(3, OrderLex, []RatTerm{
			NewRatTerm(1, 1, 1, 0, 0), NewRatTerm(1, 1, 0, 1, 0), NewRatTerm(1, 1, 0, 0, 1), NewRatTerm(-10, 11, 0, 0, 0),
		}),
		NewRatPoly(3, OrderLex, []RatTerm{
			NewRatTerm(1, 1, 1, 0, 0), NewRatTerm(2, 1, 0, 1, 0), NewRatTerm(3, 1, 0, 0, 1), NewRatTerm(-23, 11, 0, 0, 0),
		}),
		NewRatPoly(3, OrderLex, []RatTerm{
			NewRatTerm(1, 1, 2, 0, 0), NewRatTerm(1, 1, 0, 2, 0), NewRatTerm(1, 1, 0, 0, 2), NewRatTerm(-38, 121, 0, 0, 0),
		}),
	}
	mktStair, err := AnalyzeQuotientAlgebra(mktGens, 3, OrderLex)
	if err != nil {
		t.Fatalf("No-arbitrage market ideal failed: %v", err)
	}
	assertCanonicalReducedGrobnerBasis(t, "NoArbitrageMarket", mktGens, F4Result{
		NumVars: 3, Order: OrderLex, ReducedBasis: mktStair.ReducedBasis,
	})
	if mktStair.IsUnitIdeal || !mktStair.IsZeroDimensional || mktStair.VectorSpaceDimension != 2 {
		t.Fatalf("expected arbitrage-free 2-branch market state-price ideal (dim=2), got %+v", mktStair)
	}

	// Adding a mispriced redundant claim (q0 + q1 + q2 - 9/11 = 0) creates arbitrage -> unit ideal <1>!
	arbGens := append(append([]RatPoly(nil), mktGens...), NewRatPoly(3, OrderLex, []RatTerm{
		NewRatTerm(1, 1, 1, 0, 0), NewRatTerm(1, 1, 0, 1, 0), NewRatTerm(1, 1, 0, 0, 1), NewRatTerm(-9, 11, 0, 0, 0),
	}))
	arbStair, err := AnalyzeQuotientAlgebra(arbGens, 3, OrderGrevLex)
	if err != nil {
		t.Fatalf("Arbitrage detection failed: %v", err)
	}
	if !arbStair.IsUnitIdeal || arbStair.VectorSpaceDimension != 0 {
		t.Fatalf("expected mispriced market to reduce to unit ideal <1> (dim=0), got %+v", arbStair)
	}
}

func TestProveRadicalIdealMembershipRabinowitsch(t *testing.T) {
	// Non-radical primary ideal I = <x^2, y^2> in Q[x, y]
	gens := []RatPoly{
		NewRatPoly(2, OrderGrevLex, []RatTerm{NewRatTerm(1, 1, 2, 0)}),
		NewRatPoly(2, OrderGrevLex, []RatTerm{NewRatTerm(1, 1, 0, 2)}),
	}
	// f = x + y: f not in I, f^2 = 2*x*y not in I, f^3 = x^3 + 3*x^2*y + 3*x*y^2 + y^3 in I!
	fInRad := NewRatPoly(2, OrderGrevLex, []RatTerm{
		NewRatTerm(1, 1, 1, 0),
		NewRatTerm(1, 1, 0, 1),
	})
	rep, err := ProveRadicalIdealMembership(gens, fInRad, 2, OrderGrevLex)
	if err != nil {
		t.Fatalf("ProveRadicalIdealMembership failed: %v", err)
	}
	if !rep.InRadical || rep.InIdealDirectly || rep.RadicalExponent != 3 {
		t.Fatalf("expected x+y in sqrt(<x^2,y^2>) with exact nilpotency index 3, got %+v", rep)
	}
	if len(rep.RabinowitschBasis) != 1 || !rep.RabinowitschBasis[0].IsConstant() {
		t.Fatalf("expected Rabinowitsch basis [1], got %+v", rep.RabinowitschBasis)
	}

	// Non-member h = x + y + 1 (evaluates to 1 at (0,0), so not in sqrt(I))
	hNotInRad := NewRatPoly(2, OrderGrevLex, []RatTerm{
		NewRatTerm(1, 1, 1, 0),
		NewRatTerm(1, 1, 0, 1),
		NewRatTerm(1, 1, 0, 0),
	})
	repOut, err := ProveRadicalIdealMembership(gens, hNotInRad, 2, OrderGrevLex)
	if err != nil {
		t.Fatalf("ProveRadicalIdealMembership non-member failed: %v", err)
	}
	if repOut.InRadical || repOut.RadicalExponent != 0 {
		t.Fatalf("expected x+y+1 NOT in sqrt(<x^2,y^2>), got %+v", repOut)
	}

	// Geometric multiplicity-2 twisted cubic thickening J = <(y - x^2)^2, z - x^3>:
	// p = y - x^2 belongs to sqrt(J) with exponent 2!
	jGens := []RatPoly{
		// (y - x^2)^2 = x^4 - 2*x^2*y + y^2
		NewRatPoly(3, OrderGrevLex, []RatTerm{
			NewRatTerm(1, 1, 4, 0, 0),
			NewRatTerm(-2, 1, 2, 1, 0),
			NewRatTerm(1, 1, 0, 2, 0),
		}),
		NewRatPoly(3, OrderGrevLex, []RatTerm{
			NewRatTerm(1, 1, 0, 0, 1),
			NewRatTerm(-1, 1, 3, 0, 0),
		}),
	}
	targetTC := NewRatPoly(3, OrderGrevLex, []RatTerm{
		NewRatTerm(1, 1, 0, 1, 0),
		NewRatTerm(-1, 1, 2, 0, 0),
	})
	repTC, err := ProveRadicalIdealMembership(jGens, targetTC, 3, OrderGrevLex)
	if err != nil {
		t.Fatalf("ProveRadicalIdealMembership twisted cubic failed: %v", err)
	}
	if !repTC.InRadical || repTC.InIdealDirectly || repTC.RadicalExponent != 2 {
		t.Fatalf("expected y - x^2 in sqrt(J) with exponent 2, got %+v", repTC)
	}
}

func TestAnalyzeQuotientAlgebraKatsura3AndBezoutCompanionMatrices(t *testing.T) {
	// 1. Katsura-3: 1 linear + 3 quadratics in 4 variables -> Bezout dimension = 1 * 2 * 2 * 2 = 8!
	katStair, err := AnalyzeQuotientAlgebra(buildKatsura3Generators(OrderGrevLex), 4, OrderGrevLex)
	if err != nil {
		t.Fatalf("AnalyzeQuotientAlgebra(Katsura-3) failed: %v", err)
	}
	if !katStair.IsZeroDimensional || katStair.VectorSpaceDimension != 8 || !katStair.CommutingVerified {
		t.Fatalf("expected Katsura-3 zero-dim dim_Q=8 with commuting 8x8 companion matrices, got dim=%d zeroDim=%v comm=%v",
			katStair.VectorSpaceDimension, katStair.IsZeroDimensional, katStair.CommutingVerified)
	}
	if len(katStair.CompanionMatrices) != 4 || len(katStair.CompanionMatrices[0]) != 8 {
		t.Fatalf("expected four 8x8 companion matrices, got %d", len(katStair.CompanionMatrices))
	}

	// Verify Stickelberger trace identity on Katsura-3:
	// Since u0 + 2*u1 + 2*u2 + 2*u3 = 1 on all 8 roots, Tr(M_{u0} + 2*M_{u1} + 2*M_{u2} + 2*M_{u3}) == 8 * 1 = 8!
	linTrace := new(big.Rat).Set(katStair.CompanionTraces[0])
	two := big.NewRat(2, 1)
	for v := 1; v <= 3; v++ {
		linTrace.Add(linTrace, new(big.Rat).Mul(two, katStair.CompanionTraces[v]))
	}
	if linTrace.Cmp(big.NewRat(8, 1)) != 0 {
		t.Fatalf("expected Stickelberger linear trace = 8 on Katsura-3, got %v", linTrace)
	}

	// 2. Circle-Hyperbola intersection <x^2 + y^2 - 5, x*y - 2>: 4 roots (+-1, +-2), (+-2, +-1)
	// Tr(M_x) = 0, Tr(M_y) = 0, Tr(M_x^2) = 1 + 1 + 4 + 4 = 10!
	chGens := []RatPoly{
		NewRatPoly(2, OrderGrevLex, []RatTerm{
			NewRatTerm(1, 1, 2, 0), NewRatTerm(1, 1, 0, 2), NewRatTerm(-5, 1, 0, 0),
		}),
		NewRatPoly(2, OrderGrevLex, []RatTerm{
			NewRatTerm(1, 1, 1, 1), NewRatTerm(-2, 1, 0, 0),
		}),
	}
	chStair, err := AnalyzeQuotientAlgebra(chGens, 2, OrderGrevLex)
	if err != nil {
		t.Fatalf("AnalyzeQuotientAlgebra(Circle-Hyperbola) failed: %v", err)
	}
	if !chStair.IsZeroDimensional || chStair.VectorSpaceDimension != 4 || !chStair.CommutingVerified {
		t.Fatalf("expected dim=4 commuting quotient algebra, got %+v", chStair)
	}
	mx := chStair.CompanionMatrices[0]
	trMx2 := new(big.Rat)
	for i := 0; i < 4; i++ {
		for k := 0; k < 4; k++ {
			trMx2.Add(trMx2, new(big.Rat).Mul(mx[i][k], mx[k][i]))
		}
	}
	if trMx2.Cmp(big.NewRat(10, 1)) != 0 {
		t.Fatalf("expected Tr(M_x^2) == 10 (sum of x^2 over 4 Bezout roots), got %v", trMx2)
	}
}

func BenchmarkComputeGrobnerF4(b *testing.B) {
	gens := buildKatsura3Generators(OrderGrevLex)
	cfg := F4Config{
		NumVars:    4,
		Order:      OrderGrevLex,
		Generators: gens,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ComputeGrobnerF4(cfg)
		if err != nil || len(res.ReducedBasis) == 0 {
			b.Fatalf("ComputeGrobnerF4 benchmark failed: %v", err)
		}
	}
}
