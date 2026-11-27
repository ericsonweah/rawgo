package symplectic

import (
	"math"
	"testing"
)

func TestPropagateVariationalTangentMapSymplecticityAndFDParity(t *testing.T) {
	q0, p0 := BuildEccentricKeplerBenchmark()
	res, err := PropagateVariationalTangentMap(VariationalRequest{
		System:   "kepler",
		Method:   "yoshida4",
		Q0:       q0,
		P0:       p0,
		StepSize: 0.01,
		Steps:    1500,
	})
	if err != nil {
		t.Fatalf("PropagateVariationalTangentMap failed: %v", err)
	}
	if !res.SymplecticityVerified || res.NormalizedSymplecticResidual > 1e-13 || res.SymplecticResidualFrob > 1e-10 {
		t.Fatalf("expected SymplecticityVerified (norm<=1e-13, frob<=1e-10), got norm=%.15g frob=%.15g",
			res.NormalizedSymplecticResidual, res.SymplecticResidualFrob)
	}
	if !res.LiouvilleVerified || math.Abs(res.TangentDeterminant-1.0) > 1e-10 {
		t.Fatalf("expected |det(Phi)-1| <= 1e-10, got det=%.15g", res.TangentDeterminant)
	}

	// Verify exact tangent matrix Phi(T) against 4th-order Richardson FD on a 60-step Hénon-Heiles flow
	hhQ0 := []float64{0.12, -0.08}
	hhP0 := []float64{0.25, 0.19}
	vHH, err := PropagateVariationalTangentMap(VariationalRequest{
		System:   "henon_heiles",
		Method:   "yoshida6",
		Q0:       hhQ0,
		P0:       hhP0,
		StepSize: 0.02,
		Steps:    60,
	})
	if err != nil {
		t.Fatalf("PropagateVariationalTangentMap Hénon-Heiles failed: %v", err)
	}
	if !vHH.SymplecticityVerified || !vHH.LiouvilleVerified {
		t.Fatalf("Hénon-Heiles variational invariants failed: sym=%g det=%g", vHH.SymplecticResidualFrob, vHH.TangentDeterminant)
	}

	evalEnd := func(z []float64) []float64 {
		ir, iErr := Integrate(IntegrateRequest{
			System:   "henon_heiles",
			Method:   "yoshida6",
			Q0:       z[:2],
			P0:       z[2:],
			StepSize: 0.02,
			Steps:    60,
		})
		if iErr != nil {
			t.Fatal(iErr)
		}
		return []float64{ir.FinalQ[0], ir.FinalQ[1], ir.FinalP[0], ir.FinalP[1]}
	}

	z0 := []float64{hhQ0[0], hhQ0[1], hhP0[0], hhP0[1]}
	const eps = 1e-5
	for col := 0; col < 4; col++ {
		pert := func(d float64) []float64 {
			zp := append([]float64(nil), z0...)
			zp[col] += d
			return evalEnd(zp)
		}
		fp2, fp1, fm1, fm2 := pert(2*eps), pert(eps), pert(-eps), pert(-2*eps)
		for row := 0; row < 4; row++ {
			fd := (-fp2[row] + 8*fp1[row] - 8*fm1[row] + fm2[row]) / (12 * eps)
			if math.Abs(vHH.TangentMatrix[row][col]-fd) > 1e-9 {
				t.Fatalf("Phi[%d][%d] = %.14g, Richardson FD = %.14g", row, col, vHH.TangentMatrix[row][col], fd)
			}
		}
	}
}

func TestBenettinLyapunovSpectrumIntegrableVsChaoticHenonHeiles(t *testing.T) {
	// 1. Integrable Kepler orbit: maximal Lyapunov exponent -> 0, Liouville sum == 0
	kq0, kp0 := BuildEccentricKeplerBenchmark()
	kepLyap, err := ComputeLyapunovSpectrum(LyapunovRequest{
		System:      "kepler",
		Method:      "yoshida4",
		Q0:          kq0,
		P0:          kp0,
		StepSize:    0.02,
		Steps:       12000,
		WarmupSteps: 1000,
		ReorthEvery: 10,
	})
	if err != nil {
		t.Fatalf("ComputeLyapunovSpectrum kepler failed: %v", err)
	}
	if kepLyap.IsChaotic || kepLyap.Regime != "regular_integrable" {
		t.Fatalf("expected integrable kepler to be regular_integrable, got max_lyap=%.5f exponents=%v", kepLyap.MaxLyapunov, kepLyap.Exponents)
	}
	if !kepLyap.LiouvilleZeroSumVerified {
		t.Fatalf("kepler Liouville sum violated: sum=%.15g", kepLyap.ExponentsSum)
	}
	if kepLyap.PairingSymmetryResidual > 2e-3 {
		t.Fatalf("kepler pairing symmetry residual too large: %.6g (exponents=%v)", kepLyap.PairingSymmetryResidual, kepLyap.Exponents)
	}

	// 2. Chaotic Hénon-Heiles orbit at E = 1/6: strictly positive maximal Lyapunov exponent + exact pairing
	hq0, hp0 := BuildChaoticHenonHeilesBenchmark()
	hhLyap, err := ComputeLyapunovSpectrum(LyapunovRequest{
		System:      "henon_heiles",
		Method:      "yoshida4",
		Q0:          hq0,
		P0:          hp0,
		StepSize:    0.025,
		Steps:       24000,
		WarmupSteps: 2000,
		ReorthEvery: 10,
	})
	if err != nil {
		t.Fatalf("ComputeLyapunovSpectrum chaotic Hénon-Heiles failed: %v", err)
	}
	if !hhLyap.IsChaotic || hhLyap.Regime != "chaotic" || hhLyap.MaxLyapunov < 0.04 {
		t.Fatalf("expected chaotic Hénon-Heiles (lambda_max > 0.04), got regime=%s lambda_max=%.5f exponents=%v",
			hhLyap.Regime, hhLyap.MaxLyapunov, hhLyap.Exponents)
	}
	if !hhLyap.LiouvilleZeroSumVerified {
		t.Fatalf("Hénon-Heiles Liouville sum violated: sum=%.15g", hhLyap.ExponentsSum)
	}
	if hhLyap.PairingSymmetryResidual > 5e-3 {
		t.Fatalf("Hénon-Heiles symplectic pairing symmetry violated: residual=%.6g exponents=%v",
			hhLyap.PairingSymmetryResidual, hhLyap.Exponents)
	}
}

func BenchmarkBenettinLyapunovHenonHeiles(b *testing.B) {
	hq0, hp0 := BuildChaoticHenonHeilesBenchmark()
	req := LyapunovRequest{
		System:      "henon_heiles",
		Method:      "yoshida4",
		Q0:          hq0,
		P0:          hp0,
		StepSize:    0.025,
		Steps:       1000,
		WarmupSteps: 100,
		ReorthEvery: 10,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeLyapunovSpectrum(req); err != nil {
			b.Fatal(err)
		}
	}
}
