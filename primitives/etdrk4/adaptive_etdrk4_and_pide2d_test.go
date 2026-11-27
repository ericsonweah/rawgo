package etdrk4

import (
	"math"
	"math/cmplx"
	"testing"
)

func TestAdaptiveETDRK43CachedPhiAndRejectionRetry(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %s", Version)
	}

	// 1. Manufactured stiff 4th-order biharmonic PDE solved via IntegrateAdaptiveETDRK43
	n := 32
	dom := 2.0 * math.Pi
	nu := 0.08
	xGrid := make([]float64, n)
	for j := 0; j < n; j++ {
		xGrid[j] = dom * float64(j) / float64(n)
	}
	linRate1 := -1.0 - nu*1.0
	linRate2 := -4.0 - nu*16.0
	exactAt := func(x, tm float64) float64 {
		return math.Exp(-0.5*tm)*math.Sin(x) + 0.25*math.Exp(-1.2*tm)*math.Cos(2.0*x)
	}
	sourceAt := func(x, tm float64) float64 {
		a1 := math.Exp(-0.5*tm) * math.Sin(x)
		a2 := 0.25 * math.Exp(-1.2*tm) * math.Cos(2.0*x)
		ut := -0.5*a1 - 1.2*a2
		lu := linRate1*a1 + linRate2*a2
		u := a1 + a2
		return ut - lu + u*u*u
	}

	kVec := spectralWavenumbers(n, dom)
	lambda := make([]complex128, n)
	for m := 0; m < n; m++ {
		km2 := kVec[m] * kVec[m]
		lambda[m] = complex(-km2-nu*km2*km2, 0)
	}

	u0 := make([]complex128, n)
	for j := 0; j < n; j++ {
		u0[j] = complex(exactAt(xGrid[j], 0), 0)
	}
	_ = fftRadix2(u0, false)

	nonlin := func(tm float64, uHat []complex128) []complex128 {
		phys := make([]complex128, n)
		copy(phys, uHat)
		_ = fftRadix2(phys, true)
		for j := 0; j < n; j++ {
			uj := real(phys[j])
			phys[j] = complex(-uj*uj*uj+sourceAt(xGrid[j], tm), 0)
		}
		_ = fftRadix2(phys, false)
		return phys
	}

	// Start with an intentionally huge InitialStep = 0.25 under tight tolerance to trigger step rejection/retry,
	// then settle into constant-step phi-table cache hits!
	res, err := IntegrateAdaptiveETDRK43(AdaptiveETDRK43Request{
		Lambda:      lambda,
		Nonlinear:   nonlin,
		T0:          0.0,
		TEnd:        0.5,
		U0:          u0,
		InitialStep: 0.25,
		MaxStep:     0.25,
		ATol:        1e-10,
		RTol:        1e-9,
	})
	if err != nil {
		t.Fatalf("IntegrateAdaptiveETDRK43 failed: %v", err)
	}
	if res.RejectedSteps == 0 {
		t.Fatalf("expected oversized initial step h=0.25 at tol=1e-10 to trigger step rejection/retry, got %+v", res)
	}
	if res.PhiTableCacheHits == 0 {
		t.Fatalf("expected constant-h deadbeat controller to achieve cached phi-table hits, got builds=%d hits=%d",
			res.PhiTableBuilds, res.PhiTableCacheHits)
	}

	uEnd := append([]complex128(nil), res.FinalState...)
	_ = fftRadix2(uEnd, true)
	maxErr := 0.0
	for j := 0; j < n; j++ {
		diff := math.Abs(real(uEnd[j]) - exactAt(xGrid[j], 0.5))
		if diff > maxErr {
			maxErr = diff
		}
	}
	if maxErr > 1e-8 {
		t.Fatalf("expected adaptive ETDRK4(3) L_inf analytical error < 1e-8, got %.3e", maxErr)
	}
}

func TestSolve2DAllenCahnFreeEnergyMonotonicityAndGrayScott(t *testing.T) {
	// Verify 2D FFT roundtrip first
	nx, ny := 16, 32
	orig := make([]complex128, nx*ny)
	buf := make([]complex128, nx*ny)
	for i := range orig {
		orig[i] = complex(math.Sin(float64(i)*0.37), math.Cos(float64(i)*0.21))
		buf[i] = orig[i]
	}
	if err := fft2DRadix2(buf, nx, ny, false); err != nil {
		t.Fatalf("fft2DRadix2 forward failed: %v", err)
	}
	if err := fft2DRadix2(buf, nx, ny, true); err != nil {
		t.Fatalf("fft2DRadix2 inverse failed: %v", err)
	}
	for i := range orig {
		if cmplx.Abs(buf[i]-orig[i]) > 1e-13 {
			t.Fatalf("fft2DRadix2 roundtrip mismatch at %d: %v vs %v", i, buf[i], orig[i])
		}
	}

	acRes, err := Solve2DAllenCahnETDRK4(AllenCahn2DRequest{
		Nx:      32,
		Ny:      32,
		DomainX: 2.0 * math.Pi,
		DomainY: 2.0 * math.Pi,
		Epsilon: 0.12,
		T0:      0.0,
		TEnd:    2.0,
		Steps:   40,
	})
	if err != nil {
		t.Fatalf("Solve2DAllenCahnETDRK4 failed: %v", err)
	}
	if !acRes.FreeEnergyMonotoneDecreased || !acRes.MaximumPrincipleBounded {
		t.Fatalf("Allen-Cahn 2D certificate failure: E0=%.6f Eend=%.6f maxInc=%.3e maxAbs=%.6f",
			acRes.InitialFreeEnergy, acRes.FinalFreeEnergy, acRes.MaxStepEnergyIncrease, acRes.MaxAbsValue)
	}
	for k := 1; k < len(acRes.EnergyHistory); k++ {
		if acRes.EnergyHistory[k] > acRes.EnergyHistory[k-1]+1e-11 {
			t.Fatalf("Ginzburg-Landau energy increased at step %d: %.12f -> %.12f",
				k, acRes.EnergyHistory[k-1], acRes.EnergyHistory[k])
		}
	}

	gsRes, err := Solve2DGrayScottETDRK4(GrayScott2DRequest{
		Nx:           32,
		Ny:           32,
		DomainLength: 2.5,
		TEnd:         20.0,
		Steps:        40,
	})
	if err != nil {
		t.Fatalf("Solve2DGrayScottETDRK4 failed: %v", err)
	}
	if !gsRes.PositivityIntact {
		t.Fatalf("Gray-Scott 2D positivity violated: minU=%.3e maxU=%.3e minV=%.3e maxV=%.3e",
			gsRes.MinU, gsRes.MaxU, gsRes.MinV, gsRes.MaxV)
	}
}

func TestSolveMertonJumpPIDEETDRK4CrossValidation(t *testing.T) {
	cases := []struct {
		name   string
		spot   float64
		isCall bool
	}{
		{"put_atm_100", 100.0, false},
		{"put_itm_90", 90.0, false},
		{"put_otm_112", 112.0, false},
		{"call_atm_100", 100.0, true},
		{"call_itm_112", 112.0, true},
	}

	var putATM, callATM float64
	for _, tc := range cases {
		req := MertonJumpPIDERequest{
			Spot:          tc.spot,
			Strike:        100.0,
			Rate:          0.05,
			Dividend:      0.015,
			Sigma:         0.20,
			Maturity:      0.50,
			JumpIntensity: 0.75,
			JumpMean:      -0.10,
			JumpStd:       0.16,
			IsCall:        tc.isCall,
			FourierModes:  2048,
			LogDomainHalf: 9.0,
			Steps:         24,
		}
		res, err := SolveMertonJumpPIDEETDRK4(req)
		if err != nil {
			t.Fatalf("SolveMertonJumpPIDEETDRK4(%s) failed: %v", tc.name, err)
		}
		if !res.CrossValidatedUnder1e5 || res.AbsError >= 1e-5 || res.RelError >= 1e-5 {
			t.Fatalf("%s expected error < 1e-5 vs Merton exact series, got pide=%.9f exact=%.9f absErr=%.3e relErr=%.3e",
				tc.name, res.PIDEPrice, res.ExactMertonPrice, res.AbsError, res.RelError)
		}
		if tc.name == "put_atm_100" {
			putATM = res.PIDEPrice
		}
		if tc.name == "call_atm_100" {
			callATM = res.PIDEPrice
		}
	}

	// Verify Put-Call parity between independent Fourier Call & Put PIDE solves: C - P = S*e^{-qT} - K*e^{-rT}
	parityExpected := 100.0*math.Exp(-0.015*0.50) - 100.0*math.Exp(-0.05*0.50)
	if parityErr := math.Abs((callATM - putATM) - parityExpected); parityErr >= 1e-5 {
		t.Fatalf("Put-Call parity error %.3e >= 1e-5 (call=%.8f put=%.8f)", parityErr, callATM, putATM)
	}
}

func BenchmarkAdaptiveETDRK43Biharmonic(b *testing.B) {
	n := 64
	kVec := spectralWavenumbers(n, 2.0*math.Pi)
	lam := make([]complex128, n)
	u0 := make([]complex128, n)
	for m := 0; m < n; m++ {
		km2 := kVec[m] * kVec[m]
		lam[m] = complex(-km2-0.05*km2*km2, 0)
		u0[m] = complex(math.Sin(2.0*math.Pi*float64(m)/float64(n)), 0)
	}
	_ = fftRadix2(u0, false)
	nonlin := func(_ float64, uHat []complex128) []complex128 {
		phys := make([]complex128, n)
		copy(phys, uHat)
		_ = fftRadix2(phys, true)
		for j := 0; j < n; j++ {
			u := real(phys[j])
			phys[j] = complex(-u*u*u, 0)
		}
		_ = fftRadix2(phys, false)
		return phys
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := IntegrateAdaptiveETDRK43(AdaptiveETDRK43Request{
			Lambda:      lam,
			Nonlinear:   nonlin,
			T0:          0,
			TEnd:        0.5,
			U0:          u0,
			InitialStep: 0.025,
			ATol:        1e-8,
			RTol:        1e-7,
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSolve2DAllenCahnETDRK4_32x32(b *testing.B) {
	req := AllenCahn2DRequest{Nx: 32, Ny: 32, Epsilon: 0.12, T0: 0, TEnd: 1.0, Steps: 20}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Solve2DAllenCahnETDRK4(req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSolveMertonJumpPIDEETDRK4_2048(b *testing.B) {
	req := MertonJumpPIDERequest{
		Spot:          100,
		Strike:        100,
		Rate:          0.05,
		Dividend:      0.015,
		Sigma:         0.20,
		Maturity:      0.5,
		JumpIntensity: 0.75,
		JumpMean:      -0.10,
		JumpStd:       0.16,
		FourierModes:  2048,
		Steps:         20,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveMertonJumpPIDEETDRK4(req); err != nil {
			b.Fatal(err)
		}
	}
}
