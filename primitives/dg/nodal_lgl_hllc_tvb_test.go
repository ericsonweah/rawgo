package dg

import (
	"math"
	"testing"
)

func TestNodalReferenceElement1DAllOrdersP1To6(t *testing.T) {
	for p := 1; p <= 6; p++ {
		ref, err := NewNodalReferenceElement1D(p)
		if err != nil {
			t.Fatalf("NewNodalReferenceElement1D(%d): %v", p, err)
		}
		if ref.NodesXi[0] != -1.0 || ref.NodesXi[p] != 1.0 {
			t.Fatalf("P=%d: expected endpoints -1 and +1, got [%v, %v]", p, ref.NodesXi[0], ref.NodesXi[p])
		}
		for i := 0; i < p; i++ {
			if !(ref.NodesXi[i] < ref.NodesXi[i+1]) {
				t.Fatalf("P=%d: nodes not strictly increasing at %d: %v", p, i, ref.NodesXi)
			}
			if ref.WeightsW[i] <= 0 {
				t.Fatalf("P=%d: non-positive LGL weight at %d: %v", p, i, ref.WeightsW[i])
			}
		}
		if ref.QuadratureExactnessResidual > 1e-13 {
			t.Fatalf("P=%d: quadrature exactness residual %.3e > 1e-13", p, ref.QuadratureExactnessResidual)
		}
		if ref.VandermondeInverseResidual > 1e-13 {
			t.Fatalf("P=%d: Vandermonde inverse residual %.3e > 1e-13", p, ref.VandermondeInverseResidual)
		}
		if ref.DifferentiationResidual > 1e-12 {
			t.Fatalf("P=%d: differentiation residual %.3e > 1e-12", p, ref.DifferentiationResidual)
		}

		// Verify Nodal <-> Modal round-trip and EvaluateAt polynomial exactness.
		nodal := make([]float64, p+1)
		modal := make([]float64, p+1)
		recon := make([]float64, p+1)
		for i, xi := range ref.NodesXi {
			nodal[i] = 0.7 - 1.3*xi + 0.5*intPowFloat(xi, p)
		}
		ref.NodalToModal(nodal, modal)
		ref.ModalToNodal(modal, recon)
		for i := range nodal {
			if math.Abs(nodal[i]-recon[i]) > 1e-13 {
				t.Fatalf("P=%d: modal round-trip mismatch at %d: got %v want %v", p, i, recon[i], nodal[i])
			}
		}
		testXi := 0.37
		gotEval := ref.EvaluateAt(nodal, testXi)
		wantEval := 0.7 - 1.3*testXi + 0.5*intPowFloat(testXi, p)
		if math.Abs(gotEval-wantEval) > 1e-13 {
			t.Fatalf("P=%d: EvaluateAt(%v)=%v, want %v", p, testXi, gotEval, wantEval)
		}
	}

	if _, err := NewNodalReferenceElement1D(0); err == nil {
		t.Fatalf("expected error for P=0")
	}
	if _, err := NewNodalReferenceElement1D(7); err == nil {
		t.Fatalf("expected error for P=7")
	}
}

func TestRiemannFluxesHLLCAndRusanovConsistencyAndShockExactness(t *testing.T) {
	const g = 9.81
	h0, q0 := 1.75, 2.45
	u0 := q0 / h0
	wantFH := q0
	wantFQ := q0*u0 + 0.5*g*h0*h0

	fH, fQ, _ := HLLCShallowWaterFlux(h0, q0, h0, q0, g)
	if math.Abs(fH-wantFH) > 1e-13 || math.Abs(fQ-wantFQ) > 1e-13 {
		t.Fatalf("HLLC consistency failed: got (%v, %v), want (%v, %v)", fH, fQ, wantFH, wantFQ)
	}

	rFH, rFQ, _ := RusanovShallowWaterFlux(h0, q0, h0, q0, g)
	if math.Abs(rFH-wantFH) > 1e-13 || math.Abs(rFQ-wantFQ) > 1e-13 {
		t.Fatalf("Rusanov consistency failed: got (%v, %v), want (%v, %v)", rFH, rFQ, wantFH, wantFQ)
	}

	// Reflective wall symmetry: U_L = (h, -q), U_R = (h, +q) => zero mass flux!
	wallFH, _, _ := HLLCShallowWaterFlux(h0, -q0, h0, q0, g)
	if math.Abs(wallFH) > 1e-14 {
		t.Fatalf("expected zero HLLC mass flux at reflective wall, got %.3e", wallFH)
	}

	// Verify Rankine-Hugoniot shock relation on Stoker's exact dam-break shock.
	stoker, err := SolveExactStokerDamBreak(2.5, 0.4, 1.0, 0.0)
	if err != nil {
		t.Fatalf("SolveExactStokerDamBreak: %v", err)
	}
	if stoker.RankineHugoniotRes > 1e-13 {
		t.Fatalf("expected Stoker Rankine-Hugoniot residual < 1e-13, got %.3e", stoker.RankineHugoniotRes)
	}
}

func TestVerifyNodalDGSpectralOrderP3AndP4WithTVBExtremaPreservation(t *testing.T) {
	// P = 3 unlimited: order >= 3.8
	repP3, err := VerifyNodalDGSpectralOrder(3, false, 0)
	if err != nil {
		t.Fatalf("VerifyNodalDGSpectralOrder(P=3, unlimited): %v", err)
	}
	if !repP3.OrderVerified || repP3.AverageOrderL2 < 3.8 {
		t.Fatalf("expected P=3 empirical L2 order >= 3.8, got %.4f (report=%+v)", repP3.AverageOrderL2, repP3)
	}

	// P = 3 WITH Cockburn-Shu TVB limiter (M = 50 >= (2/3)*4*pi^2 ~ 26.3):
	// Smooth extrema must NOT be clipped and full 4th-order spectral convergence (>= 3.8) must hold!
	repP3TVB, err := VerifyNodalDGSpectralOrder(3, true, 50.0)
	if err != nil {
		t.Fatalf("VerifyNodalDGSpectralOrder(P=3, TVB M=50): %v", err)
	}
	if !repP3TVB.OrderVerified || repP3TVB.AverageOrderL2 < 3.8 {
		t.Fatalf("expected P=3 with TVB M=50 to preserve smooth extrema order >= 3.8, got %.4f (hits=%d)",
			repP3TVB.AverageOrderL2, repP3TVB.TotalLimiterHits)
	}

	// P = 4: order >= 4.7
	repP4, err := VerifyNodalDGSpectralOrder(4, true, 50.0)
	if err != nil {
		t.Fatalf("VerifyNodalDGSpectralOrder(P=4, TVB M=50): %v", err)
	}
	if !repP4.OrderVerified || repP4.AverageOrderL2 < 4.7 {
		t.Fatalf("expected P=4 empirical L2 order >= 4.7, got %.4f (report=%+v)", repP4.AverageOrderL2, repP4)
	}
}

func TestInviscidBurgersShockFormationDG(t *testing.T) {
	rep, err := VerifyBurgersShockFormationDG(3, 64, 2.0)
	if err != nil {
		t.Fatalf("VerifyBurgersShockFormationDG: %v", err)
	}
	if !rep.SmoothAndShockCaptureValid {
		t.Fatalf("expected valid pre-shock & post-shock Burgers capture, got %+v", rep)
	}
}

func TestShallowWaterHLLCLiquidityDamBreakStokerVerification(t *testing.T) {
	rep, err := SimulateLiquidityShockWaveDG(LiquidityDamBreakConfig{
		NumElements: 160,
		OrderP:      3,
		DomainA:     -1.0,
		DomainB:     1.0,
		DamX0:       0.0,
		BidDepthHL:  2.0,
		AskDepthHR:  0.5,
		ElasticityG: 1.0,
		FinalTime:   0.30,
		TVBM:        0.0,
	})
	if err != nil {
		t.Fatalf("SimulateLiquidityShockWaveDG: %v", err)
	}
	if !rep.PositivityVerified || rep.Simulation.MinNodalDepth <= 0 {
		t.Fatalf("positivity violated: min nodal depth = %.6e", rep.Simulation.MinNodalDepth)
	}
	if !rep.MassConservationVerified || rep.Simulation.MassDriftAbs >= 1e-12 {
		t.Fatalf("mass conservation violated: |M(T)-M(0)| = %.3e >= 1e-12", rep.Simulation.MassDriftAbs)
	}
	if !rep.NonOscillatoryVerified {
		t.Fatalf("non-oscillatory shock/rarefaction violated: TV=%.6f (exact=%.6f), over=%.3e, under=%.3e",
			rep.Simulation.TotalVariationH, rep.ExactTotalVariationDepth, rep.MaxOvershootDepth, rep.MaxUndershootDepth)
	}
	if !rep.StokerAgreementVerified {
		t.Fatalf("Stoker dam-break accuracy insufficient: L1(h)=%.4e, L2(h)=%.4e, L1(u)=%.4e",
			rep.StokerL1ErrorDepth, rep.StokerL2ErrorDepth, rep.StokerL1ErrorVelocity)
	}

	// Also test severe near-vacuum 100:1 liquidity cliff (h_L=2.0, h_R=0.02) to stress positivity preservation!
	severe, err := SolveShallowWaterDGHLLC(ShallowWaterDGConfig{
		NumElements:   120,
		OrderP:        3,
		DomainA:       -1.0,
		DomainB:       1.0,
		FinalTime:     0.20,
		GravityG:      1.0,
		Riemann:       RiemannHLLC,
		Boundary:      BoundaryReflectiveWall,
		UseTVBLimiter: true,
		TVBM:          0.0,
		InitialCondFunc: func(x float64) (h, q float64) {
			if x < 0.0 {
				return 2.0, 0.0
			}
			return 0.02, 0.0
		},
	})
	if err != nil {
		t.Fatalf("severe 100:1 liquidity dam-break failed: %v", err)
	}
	if !severe.PositivityVerified || !severe.MassConservationVerified {
		t.Fatalf("severe 100:1 dam-break violated positivity (minH=%.3e) or conservation (drift=%.3e)",
			severe.MinNodalDepth, severe.MassDriftAbs)
	}
}

func BenchmarkNodalDGP3HLLCTVBStep(b *testing.B) {
	stepper, err := NewShallowWaterDGStepper(
		3, 128, -1.0, 1.0, 1.0,
		RiemannHLLC, BoundaryReflectiveWall, true, 1.0,
	)
	if err != nil {
		b.Fatalf("NewShallowWaterDGStepper: %v", err)
	}
	np := stepper.Ref.NumNodes
	for k := 0; k < stepper.NumElements; k++ {
		xC := -1.0 + (float64(k)+0.5)*stepper.DX
		for i := 0; i < np; i++ {
			x := xC + stepper.Jac*stepper.Ref.NodesXi[i]
			if x < 0 {
				stepper.H[k*np+i] = 2.0 + 0.05*math.Sin(math.Pi*x)
			} else {
				stepper.H[k*np+i] = 0.5 + 0.02*math.Cos(math.Pi*x)
			}
			stepper.Q[k*np+i] = 0.0
		}
	}
	dt := 0.04 * stepper.DX / stepper.MaxWaveSpeed()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		stepper.StepSSPRK3(dt)
	}
}
