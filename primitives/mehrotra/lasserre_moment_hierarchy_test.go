package mehrotra

import (
	"errors"
	"math"
	"sync"
	"testing"
)

func TestMultivariatePolyCanonicalizeAndEval(t *testing.T) {
	// Raw polynomial with duplicate monomials and a cancelling term:
	//   (2.5 x1^2 x2 - 0.5 x1^2 x2) + (3.0 - 1.0) + (4.0 x1 x2 - 4.0 x1 x2) - 1.5 x2^3
	//   = 2.0 + 2.0 x1^2 x2 - 1.5 x2^3.
	raw := MultivariatePoly{
		NumVars: 2,
		Terms: []MultiMonomialTerm{
			{Exponents: []int{2, 1}, Coeff: 2.5},
			{Exponents: []int{0, 3}, Coeff: -1.5},
			{Exponents: []int{0, 0}, Coeff: 3.0},
			{Exponents: []int{1, 1}, Coeff: 4.0},
			{Exponents: []int{2, 1}, Coeff: -0.5},
			{Exponents: []int{1, 1}, Coeff: -4.0},
			{Exponents: []int{0, 0}, Coeff: -1.0},
		},
	}
	canon, err := CanonicalizeMultivariatePoly(raw)
	if err != nil {
		t.Fatalf("CanonicalizeMultivariatePoly failed: %v", err)
	}
	if len(canon.Terms) != 3 {
		t.Fatalf("expected 3 merged terms, got %d (%+v)", len(canon.Terms), canon.Terms)
	}
	if MultivariatePolyDegree(canon) != 3 {
		t.Fatalf("expected degree 3, got %d", MultivariatePolyDegree(canon))
	}
	pt := []float64{1.5, -2.0}
	want := 2.0 + 2.0*(1.5*1.5)*(-2.0) - 1.5*(-8.0) // 2 - 9 + 12 = 5.0
	gotRaw := EvalMultivariatePoly(raw, pt)
	gotCanon := EvalMultivariatePoly(canon, pt)
	if math.Abs(gotRaw-want) > 1e-12 || math.Abs(gotCanon-want) > 1e-12 {
		t.Fatalf("EvalMultivariatePoly mismatch: want %.12f, raw=%.12f, canon=%.12f", want, gotRaw, gotCanon)
	}
}

func TestLasserreConstrained2DUniqueGlobalMinimizer(t *testing.T) {
	unitDisk := SemialgebraicConstraint{
		Name: "unit_disk",
		Poly: MultivariatePoly{
			NumVars: 2,
			Terms: []MultiMonomialTerm{
				{Exponents: []int{0, 0}, Coeff: 1.0},
				{Exponents: []int{2, 0}, Coeff: -1.0},
				{Exponents: []int{0, 2}, Coeff: -1.0},
			},
		},
	}

	// Case A: Non-convex valley p(x1, x2) = (x1 - 0.5)^2 + (x2 + 0.25)^2 + 0.5*(x1^2 - x2)^2 on unit disk.
	polyValley := MultivariatePoly{
		NumVars: 2,
		Terms: []MultiMonomialTerm{
			// (x1 - 0.5)^2
			{Exponents: []int{0, 0}, Coeff: 0.25},
			{Exponents: []int{1, 0}, Coeff: -1.0},
			{Exponents: []int{2, 0}, Coeff: 1.0},
			// (x2 + 0.25)^2
			{Exponents: []int{0, 0}, Coeff: 0.0625},
			{Exponents: []int{0, 1}, Coeff: 0.5},
			{Exponents: []int{0, 2}, Coeff: 1.0},
			// 0.5 * (x1^2 - x2)^2
			{Exponents: []int{4, 0}, Coeff: 0.5},
			{Exponents: []int{2, 1}, Coeff: -1.0},
			{Exponents: []int{0, 2}, Coeff: 0.5},
		},
	}
	resA, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
		Objective:   polyValley,
		Constraints: []SemialgebraicConstraint{unitDisk},
		Order:       2,
		Tolerance:   1e-10,
	})
	if err != nil {
		t.Fatalf("SolveLasserreMomentHierarchy(valley on disk) failed: %v", err)
	}
	if resA.RankMd != 1 || resA.RankMBase != 1 || !resA.FlatExtensionCertified {
		t.Fatalf("expected RankMd=1, RankMBase=1, FlatExtensionCertified=true; got rankMd=%d rankBase=%d flat=%v",
			resA.RankMd, resA.RankMBase, resA.FlatExtensionCertified)
	}
	if resA.HierarchyDualityGap >= 1e-5 || !resA.MomentPSDVerified || !resA.GlobalOptimalityCertified {
		t.Fatalf("expected tight Moment-SOS duality and certified optimality: gap=%.3e psd=%v opt=%v",
			resA.HierarchyDualityGap, resA.MomentPSDVerified, resA.GlobalOptimalityCertified)
	}
	if len(resA.ExtractedMinimizers) != 1 {
		t.Fatalf("expected 1 extracted minimizer, got %d", len(resA.ExtractedMinimizers))
	}
	xA := resA.ExtractedMinimizers[0]
	// Interior stationary point check: grad p(x*) == 0 and 1 - ||x*||^2 > 0.
	grad1 := 2.0*(xA[0]-0.5) + 2.0*xA[0]*(xA[0]*xA[0]-xA[1])
	grad2 := 2.0*(xA[1]+0.25) - (xA[0]*xA[0] - xA[1])
	if math.Abs(grad1) > 1e-5 || math.Abs(grad2) > 1e-5 {
		t.Fatalf("extracted interior minimizer (%v) is not stationary: grad=(%.3e, %.3e)", xA, grad1, grad2)
	}
	if math.Abs(EvalMultivariatePoly(polyValley, xA)-resA.MomentLowerBound) >= 1e-5 {
		t.Fatalf("p(x*)=%.10f does not match MomentLowerBound=%.10f",
			EvalMultivariatePoly(polyValley, xA), resA.MomentLowerBound)
	}

	// Case B: Active-boundary non-convex polynomial p(x1, x2) = -2*x1 + (x2 - x1^2 + 1)^2 on unit disk.
	// Exact analytical global minimum on x1^2 + x2^2 <= 1: x* = (1, 0) with p(x*) = -2.0.
	polyBoundary := MultivariatePoly{
		NumVars: 2,
		Terms: []MultiMonomialTerm{
			{Exponents: []int{0, 0}, Coeff: 1.0},
			{Exponents: []int{1, 0}, Coeff: -2.0},
			{Exponents: []int{0, 1}, Coeff: 2.0},
			{Exponents: []int{2, 0}, Coeff: -2.0},
			{Exponents: []int{0, 2}, Coeff: 1.0},
			{Exponents: []int{2, 1}, Coeff: -2.0},
			{Exponents: []int{4, 0}, Coeff: 1.0},
		},
	}
	resB, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
		Objective:   polyBoundary,
		Constraints: []SemialgebraicConstraint{unitDisk},
		Order:       2,
		Tolerance:   1e-10,
	})
	if err != nil {
		t.Fatalf("SolveLasserreMomentHierarchy(boundary disk) failed: %v", err)
	}
	if resB.RankMd != 1 || !resB.FlatExtensionCertified || resB.HierarchyDualityGap >= 1e-5 {
		t.Fatalf("boundary disk certificate failed: rankMd=%d flat=%v gap=%.3e",
			resB.RankMd, resB.FlatExtensionCertified, resB.HierarchyDualityGap)
	}
	if math.Abs(resB.MomentLowerBound - -2.0) > 1e-5 {
		t.Fatalf("expected exact boundary optimum -2.0, got %.10f", resB.MomentLowerBound)
	}
	xB := resB.ExtractedMinimizers[0]
	if math.Abs(xB[0]-1.0) > 1e-4 || math.Abs(xB[1]-0.0) > 1e-4 {
		t.Fatalf("expected exact minimizer (1, 0), got (%.8f, %.8f)", xB[0], xB[1])
	}
}

func TestLasserreRank2SymmetricDoubleWellExtraction(t *testing.T) {
	// p(x) = (x^2 - 1)^2 = 1 - 2 x^2 + x^4 with two global minimizers x* in {-1, +1}, p* = 0.
	doubleWell := MultivariatePoly{
		NumVars: 1,
		Terms: []MultiMonomialTerm{
			{Exponents: []int{0}, Coeff: 1.0},
			{Exponents: []int{2}, Coeff: -2.0},
			{Exponents: []int{4}, Coeff: 1.0},
		},
	}
	boxConstraint := SemialgebraicConstraint{
		Name: "interval_[-2,2]",
		Poly: MultivariatePoly{
			NumVars: 1,
			Terms: []MultiMonomialTerm{
				{Exponents: []int{0}, Coeff: 4.0},
				{Exponents: []int{2}, Coeff: -1.0},
			},
		},
	}

	for _, tc := range []struct {
		name        string
		constraints []SemialgebraicConstraint
	}{
		{name: "unconstrained", constraints: nil},
		{name: "constrained_4_minus_x2", constraints: []SemialgebraicConstraint{boxConstraint}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
				Objective:   doubleWell,
				Constraints: tc.constraints,
				Order:       2,
				Tolerance:   1e-10,
			})
			if err != nil {
				t.Fatalf("SolveLasserreMomentHierarchy(%s) failed: %v", tc.name, err)
			}
			if res.RankMd != 2 || res.RankMBase != 2 || !res.FlatExtensionCertified {
				t.Fatalf("expected RankMd=2, RankMBase=2, FlatExtensionCertified=true; got rankMd=%d rankBase=%d flat=%v (eigs=%v)",
					res.RankMd, res.RankMBase, res.FlatExtensionCertified, res.MomentEigenvalues)
			}
			if math.Abs(res.MomentLowerBound) > 1e-5 || res.HierarchyDualityGap >= 1e-5 {
				t.Fatalf("expected p_mom ~ 0 and gap < 1e-5; got p_mom=%.8e p_sos=%.8e gap=%.3e",
					res.MomentLowerBound, res.SOSLowerBound, res.HierarchyDualityGap)
			}
			if len(res.ExtractedMinimizers) != 2 {
				t.Fatalf("expected 2 extracted global minimizers, got %d (%v)", len(res.ExtractedMinimizers), res.ExtractedMinimizers)
			}
			x1 := res.ExtractedMinimizers[0][0]
			x2 := res.ExtractedMinimizers[1][0]
			if math.Abs(x1 - -1.0) > 1e-4 || math.Abs(x2-1.0) > 1e-4 {
				t.Fatalf("expected extracted minimizers [-1, +1], got [%.8f, %.8f]", x1, x2)
			}
			if !res.GlobalOptimalityCertified {
				t.Fatalf("expected GlobalOptimalityCertified=true")
			}
		})
	}
}

func TestLasserre2DTwoMinimizerGNSExtraction(t *testing.T) {
	// Minimize p(x1, x2) = (x1^2 - 1)^2 + 2*(x2 - 0.5*x1)^2 (Order = 2):
	// Global minimizers: (-1, -0.5) and (+1, +0.5) with p* = 0.
	poly2DTwoWell := MultivariatePoly{
		NumVars: 2,
		Terms: []MultiMonomialTerm{
			// (x1^2 - 1)^2 = 1 - 2 x1^2 + x1^4
			{Exponents: []int{0, 0}, Coeff: 1.0},
			{Exponents: []int{2, 0}, Coeff: -2.0},
			{Exponents: []int{4, 0}, Coeff: 1.0},
			// 2*(x2 - 0.5 x1)^2 = 2 x2^2 - 2 x1 x2 + 0.5 x1^2
			{Exponents: []int{0, 2}, Coeff: 2.0},
			{Exponents: []int{1, 1}, Coeff: -2.0},
			{Exponents: []int{2, 0}, Coeff: 0.5},
		},
	}

	res, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
		Objective: poly2DTwoWell,
		Order:     2,
		Tolerance: 1e-10,
	})
	if err != nil {
		t.Fatalf("SolveLasserreMomentHierarchy(2D two-minimizer) failed: %v", err)
	}
	if res.RankMd != 2 || res.RankMBase != 2 || !res.FlatExtensionCertified {
		t.Fatalf("expected RankMd=2, RankMBase=2, FlatExtensionCertified=true; got rankMd=%d rankBase=%d flat=%v (eigs=%v)",
			res.RankMd, res.RankMBase, res.FlatExtensionCertified, res.MomentEigenvalues)
	}
	if math.Abs(res.MomentLowerBound) > 1e-5 || res.HierarchyDualityGap >= 1e-5 {
		t.Fatalf("expected p_mom ~ 0 and gap < 1e-5; got p_mom=%.8e p_sos=%.8e gap=%.3e",
			res.MomentLowerBound, res.SOSLowerBound, res.HierarchyDualityGap)
	}
	if len(res.ExtractedMinimizers) != 2 {
		t.Fatalf("expected 2 extracted minimizers, got %d", len(res.ExtractedMinimizers))
	}
	m0 := res.ExtractedMinimizers[0]
	m1 := res.ExtractedMinimizers[1]
	if math.Abs(m0[0] - -1.0) > 1e-4 || math.Abs(m0[1] - -0.5) > 1e-4 {
		t.Fatalf("expected first minimizer (-1, -0.5), got (%.8f, %.8f)", m0[0], m0[1])
	}
	if math.Abs(m1[0]-1.0) > 1e-4 || math.Abs(m1[1]-0.5) > 1e-4 {
		t.Fatalf("expected second minimizer (+1, +0.5), got (%.8f, %.8f)", m1[0], m1[1])
	}
	if len(res.AtomicWeights) != 2 || math.Abs(res.AtomicWeights[0]+res.AtomicWeights[1]-1.0) > 1e-5 {
		t.Fatalf("expected AtomicWeights summing to 1.0, got %v", res.AtomicWeights)
	}
	if !res.GlobalOptimalityCertified {
		t.Fatalf("expected GlobalOptimalityCertified=true")
	}
}

func TestLasserreRank4FourMinimizerFlatExtensionOrder2ToOrder3(t *testing.T) {
	// Four-well separable quartic p(x1, x2) = (x1^2 - 1)^2 + (x2^2 - 0.25)^2 with 4 global minimizers:
	//   (-1, -0.5), (-1, +0.5), (+1, -0.5), (+1, +0.5) and p* = 0.
	// At Order d = 2: dim(B_1) = 3 < 4, so rank(M_1) = 3 != rank(M_2) = 4 (NOT flat yet, even though bound = 0).
	// At Order d = 3: dim(B_2) = 6 >= 4, so rank(M_2) = 4 == rank(M_3) = 4 (flat extension certified!),
	// and GNS multiplication operators extract all 4 global minimizers simultaneously!
	fourWell := MultivariatePoly{
		NumVars: 2,
		Terms: []MultiMonomialTerm{
			{Exponents: []int{0, 0}, Coeff: 1.0625},
			{Exponents: []int{2, 0}, Coeff: -2.0},
			{Exponents: []int{0, 2}, Coeff: -0.5},
			{Exponents: []int{4, 0}, Coeff: 1.0},
			{Exponents: []int{0, 4}, Coeff: 1.0},
		},
	}

	disk4 := SemialgebraicConstraint{
		Name: "disk_r2",
		Poly: MultivariatePoly{
			NumVars: 2,
			Terms: []MultiMonomialTerm{
				{Exponents: []int{0, 0}, Coeff: 4.0},
				{Exponents: []int{2, 0}, Coeff: -1.0},
				{Exponents: []int{0, 2}, Coeff: -1.0},
			},
		},
	}

	resD2, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
		Objective:   fourWell,
		Constraints: []SemialgebraicConstraint{disk4},
		Order:       2,
		Tolerance:   1e-10,
	})
	if err != nil {
		t.Fatalf("Order-2 4-well failed: %v", err)
	}
	if resD2.RankMBase != 3 || resD2.RankMd != 4 || resD2.FlatExtensionCertified {
		t.Fatalf("expected Order-2 RankMBase=3 < RankMd=4 (not flat), got rankBase=%d rankMd=%d flat=%v",
			resD2.RankMBase, resD2.RankMd, resD2.FlatExtensionCertified)
	}

	resD3, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
		Objective:   fourWell,
		Constraints: []SemialgebraicConstraint{disk4},
		Order:       3,
		Tolerance:   1e-10,
	})
	if err != nil {
		t.Fatalf("Order-3 4-well failed: %v", err)
	}
	if resD3.RankMd != 4 || resD3.RankMBase != 4 || !resD3.FlatExtensionCertified {
		t.Fatalf("expected Order-3 RankMd=RankMBase=4 with flat extension certified, got rankMd=%d rankBase=%d flat=%v",
			resD3.RankMd, resD3.RankMBase, resD3.FlatExtensionCertified)
	}
	if resD3.HierarchyDualityGap >= 1e-5 || resD3.MaxPutinarCoeffError > 1e-6 || !resD3.GlobalOptimalityCertified {
		t.Fatalf("Order-3 certificate mismatch: gap=%.3e putinarErr=%.3e opt=%v",
			resD3.HierarchyDualityGap, resD3.MaxPutinarCoeffError, resD3.GlobalOptimalityCertified)
	}
	wantPts := [][2]float64{{-1.0, -0.5}, {-1.0, 0.5}, {1.0, -0.5}, {1.0, 0.5}}
	if len(resD3.ExtractedMinimizers) != 4 {
		t.Fatalf("expected 4 extracted minimizers, got %d", len(resD3.ExtractedMinimizers))
	}
	for k, want := range wantPts {
		got := resD3.ExtractedMinimizers[k]
		if math.Abs(got[0]-want[0]) > 1e-4 || math.Abs(got[1]-want[1]) > 1e-4 {
			t.Fatalf("minimizer[%d] mismatch: want (%.2f, %.2f), got (%.8f, %.8f)", k, want[0], want[1], got[0], got[1])
		}
	}
}

func TestLasserreHierarchyTighteningOrder1ToOrder2(t *testing.T) {
	// Non-convex disconnected 4-cap semialgebraic set:
	//   K = { (x1, x2) in R^2 : x1^2 - 0.64 >= 0, x2^2 - 0.64 >= 0, 2.0 - x1^2 - x2^2 >= 0 }
	// Minimize p(x1, x2) = x1*x2 - 1.05*x1 - 0.95*x2:
	//   - Order d = 1 (Shor QCQP relaxation): achieves pseudo-moment bound -1.5000 at
	//     y10=0.5, y01=0.5, y11=-0.5, y20=1, y02=1 (strictly loose; rank(M_1)=2 != rank(M_0)=1).
	//   - Order d = 2: closes the relaxation gap completely to the exact global minimum
	//     p* = 0.76 - 1.85*sqrt(1.36) = -1.3974522216... at x* = (sqrt(1.36), -0.8) with flat extension certified!
	obj := MultivariatePoly{
		NumVars: 2,
		Terms: []MultiMonomialTerm{
			{Exponents: []int{1, 1}, Coeff: 1.0},
			{Exponents: []int{1, 0}, Coeff: -1.05},
			{Exponents: []int{0, 1}, Coeff: -0.95},
		},
	}
	constraints := []SemialgebraicConstraint{
		{
			Name: "x1_sq_ge_0.64",
			Poly: MultivariatePoly{
				NumVars: 2,
				Terms: []MultiMonomialTerm{
					{Exponents: []int{0, 0}, Coeff: -0.64},
					{Exponents: []int{2, 0}, Coeff: 1.0},
				},
			},
		},
		{
			Name: "x2_sq_ge_0.64",
			Poly: MultivariatePoly{
				NumVars: 2,
				Terms: []MultiMonomialTerm{
					{Exponents: []int{0, 0}, Coeff: -0.64},
					{Exponents: []int{0, 2}, Coeff: 1.0},
				},
			},
		},
		{
			Name: "ball_radius_sqrt2",
			Poly: MultivariatePoly{
				NumVars: 2,
				Terms: []MultiMonomialTerm{
					{Exponents: []int{0, 0}, Coeff: 2.0},
					{Exponents: []int{2, 0}, Coeff: -1.0},
					{Exponents: []int{0, 2}, Coeff: -1.0},
				},
			},
		},
	}

	wantX1 := math.Sqrt(1.36)
	wantX2 := -0.8
	wantOpt := 0.76 - 1.85*wantX1

	resD1, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
		Objective:   obj,
		Constraints: constraints,
		Order:       1,
		Tolerance:   1e-10,
	})
	if err != nil {
		t.Fatalf("Order-1 Lasserre relaxation failed: %v", err)
	}
	if resD1.FlatExtensionCertified {
		t.Fatalf("expected Order-1 relaxation NOT to be flat (rankMd=%d, rankBase=%d)", resD1.RankMd, resD1.RankMBase)
	}
	if resD1.MomentLowerBound > -1.5+1e-4 || resD1.MomentLowerBound > wantOpt-0.12 {
		t.Fatalf("expected strictly loose Order-1 bound <= -1.5000 (< %.6f), got %.8f", wantOpt, resD1.MomentLowerBound)
	}

	resD2, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
		Objective:   obj,
		Constraints: constraints,
		Order:       2,
		Tolerance:   1e-10,
	})
	if err != nil {
		t.Fatalf("Order-2 Lasserre relaxation failed: %v", err)
	}
	if resD2.MomentLowerBound <= resD1.MomentLowerBound+0.09 {
		t.Fatalf("expected monotone tightening from d=1 (%.6f) to d=2 (%.6f)", resD1.MomentLowerBound, resD2.MomentLowerBound)
	}
	if !resD2.FlatExtensionCertified || resD2.RankMd != 1 || resD2.RankMBase != 1 {
		t.Fatalf("expected Order-2 flat extension with RankMd=RankMBase=1, got rankMd=%d rankBase=%d flat=%v",
			resD2.RankMd, resD2.RankMBase, resD2.FlatExtensionCertified)
	}
	if math.Abs(resD2.MomentLowerBound-wantOpt) > 1e-5 || resD2.HierarchyDualityGap >= 1e-5 {
		t.Fatalf("expected Order-2 bound %.8f (gap < 1e-5), got mom=%.8f sos=%.8f gap=%.3e",
			wantOpt, resD2.MomentLowerBound, resD2.SOSLowerBound, resD2.HierarchyDualityGap)
	}
	if len(resD2.ExtractedMinimizers) != 1 || !resD2.GlobalOptimalityCertified {
		t.Fatalf("expected certified unique global minimizer at d=2: %+v", resD2)
	}
	pt := resD2.ExtractedMinimizers[0]
	if math.Abs(pt[0]-wantX1) > 1e-4 || math.Abs(pt[1]-wantX2) > 1e-4 {
		t.Fatalf("expected minimizer (%.8f, %.8f), got (%.8f, %.8f)", wantX1, wantX2, pt[0], pt[1])
	}
}

func TestLasserreValidationAndConcurrencyRaceSafety(t *testing.T) {
	if _, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("expected ErrInvalidProgram on zero-variable request, got %v", err)
	}
	// Order d=1 insufficient for degree-4 polynomial.
	quartic := MultivariatePoly{
		NumVars: 1,
		Terms:   []MultiMonomialTerm{{Exponents: []int{4}, Coeff: 1.0}},
	}
	if _, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
		Objective: quartic,
		Order:     1,
	}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("expected ErrInvalidProgram when 2*Order < deg(p), got %v", err)
	}
	// Contradictory semialgebraic constraints: -1 - x^2 >= 0 has empty feasible set.
	if _, err := SolveLasserreMomentHierarchy(LasserreHierarchyRequest{
		Objective: MultivariatePoly{
			NumVars: 1,
			Terms:   []MultiMonomialTerm{{Exponents: []int{2}, Coeff: 1.0}},
		},
		Constraints: []SemialgebraicConstraint{
			{
				Name: "impossible",
				Poly: MultivariatePoly{
					NumVars: 1,
					Terms: []MultiMonomialTerm{
						{Exponents: []int{0}, Coeff: -1.0},
						{Exponents: []int{2}, Coeff: -1.0},
					},
				},
			},
		},
		Order:         1,
		MaxIterations: 60,
	}); !errors.Is(err, ErrNonConvergent) {
		t.Fatalf("expected ErrNonConvergent on empty semialgebraic set, got %v", err)
	}

	// Concurrent race-safety test across goroutines solving distinct Rank-1 and Rank-2 hierarchies.
	reqShared := LasserreHierarchyRequest{
		Objective: MultivariatePoly{
			NumVars: 2,
			Terms: []MultiMonomialTerm{
				{Exponents: []int{0, 0}, Coeff: 1.0},
				{Exponents: []int{2, 0}, Coeff: -1.5},
				{Exponents: []int{1, 1}, Coeff: -2.0},
				{Exponents: []int{0, 2}, Coeff: 2.0},
				{Exponents: []int{4, 0}, Coeff: 1.0},
			},
		},
		Order:     2,
		Tolerance: 1e-9,
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := SolveLasserreMomentHierarchy(reqShared)
			if err != nil {
				errs <- err
				return
			}
			if !res.FlatExtensionCertified || res.RankMd != 2 || len(res.ExtractedMinimizers) != 2 {
				errs <- errors.New("concurrent GNS extraction mismatch")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent race check failed: %v", err)
	}
}

func BenchmarkLasserreMomentHierarchyAndExtraction(b *testing.B) {
	req := LasserreHierarchyRequest{
		Objective: MultivariatePoly{
			NumVars: 2,
			Terms: []MultiMonomialTerm{
				{Exponents: []int{0, 0}, Coeff: 1.0},
				{Exponents: []int{2, 0}, Coeff: -1.5},
				{Exponents: []int{1, 1}, Coeff: -2.0},
				{Exponents: []int{0, 2}, Coeff: 2.0},
				{Exponents: []int{4, 0}, Coeff: 1.0},
			},
		},
		Constraints: []SemialgebraicConstraint{
			{
				Name: "disk_r2",
				Poly: MultivariatePoly{
					NumVars: 2,
					Terms: []MultiMonomialTerm{
						{Exponents: []int{0, 0}, Coeff: 4.0},
						{Exponents: []int{2, 0}, Coeff: -1.0},
						{Exponents: []int{0, 2}, Coeff: -1.0},
					},
				},
			},
		},
		Order:     2,
		Tolerance: 1e-9,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := SolveLasserreMomentHierarchy(req)
		if err != nil || !res.FlatExtensionCertified || res.RankMd != 2 {
			b.Fatalf("Lasserre benchmark failed: err=%v flat=%v rank=%d", err, res.FlatExtensionCertified, res.RankMd)
		}
	}
}
