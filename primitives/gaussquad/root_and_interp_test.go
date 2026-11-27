package gaussquad

import (
	"errors"
	"math"
	"testing"
)

func TestAdaptiveG7K15RejectsNonFiniteIntegrandCallbacks(t *testing.T) {
	// 1. NaN on initial panel
	_, err := IntegrateAdaptiveG7K15(func(x float64) float64 {
		if math.Abs(x-0.5) < 0.05 {
			return math.NaN()
		}
		return x * x
	}, 0, 1, AdaptiveOptions{})
	if !errors.Is(err, ErrNonFiniteIntegrand) {
		t.Fatalf("expected ErrNonFiniteIntegrand for NaN callback, got %v", err)
	}

	// 2. +Inf deep inside adaptive bisection near x = 0.314159
	_, err = IntegrateAdaptiveG7K15(func(x float64) float64 {
		if math.Abs(x-0.31415926535) < 1e-3 {
			return math.Inf(1)
		}
		return 1.0 / (1e-6 + (x-0.31415926535)*(x-0.31415926535))
	}, 0, 1, AdaptiveOptions{AbsTol: 1e-10, RelTol: 1e-10, MaxSubintervals: 512})
	if !errors.Is(err, ErrNonFiniteIntegrand) {
		t.Fatalf("expected ErrNonFiniteIntegrand for +Inf interior callback during bisection, got %v", err)
	}

	// 3. IntegrateOnInterval also rejects -Inf callback
	_, err = IntegrateOnInterval(func(x float64) float64 {
		if x > 0 {
			return math.Inf(-1)
		}
		return x
	}, -1, 1, 8)
	if !errors.Is(err, ErrNonFiniteIntegrand) {
		t.Fatalf("expected ErrNonFiniteIntegrand from IntegrateOnInterval, got %v", err)
	}
}

func TestBrentRootSafeguardsAndAccuracy(t *testing.T) {
	// 1. Dottie number: cos(x) - x = 0 -> x ~= 0.7390851332151607
	res1, err := BrentRoot(func(x float64) float64 {
		return math.Cos(x) - x
	}, 0.0, 1.0, BrentOptions{XTol: 1e-15, FTol: 1e-15})
	if err != nil || !res1.Converged {
		t.Fatalf("BrentRoot Dottie failed: res=%+v err=%v", res1, err)
	}
	if math.Abs(res1.Root-0.7390851332151607) > 1e-14 || res1.AbsResidual > 1e-15 {
		t.Fatalf("unexpected Dottie root accuracy: %+v", res1)
	}

	// 2. Wallis cubic x^3 - 2x - 5 = 0 on reversed bracket [3, 1]
	res2, err := BrentRoot(func(x float64) float64 {
		return x*x*x - 2.0*x - 5.0
	}, 3.0, 1.0, BrentOptions{XTol: 1e-14})
	if err != nil || !res2.Converged {
		t.Fatalf("BrentRoot Wallis cubic failed: %v", err)
	}
	if math.Abs(res2.Root-2.0945514815423265) > 1e-13 || res2.AbsResidual > 1e-13 {
		t.Fatalf("unexpected Wallis cubic root: %+v", res2)
	}

	// 3. Invalid unbracketed interval must return ErrInvalidBracket
	if _, err := BrentRoot(func(x float64) float64 { return x*x + 1.0 }, -2, 2, BrentOptions{}); !errors.Is(err, ErrInvalidBracket) {
		t.Fatalf("expected ErrInvalidBracket, got %v", err)
	}

	// 4. Interior NaN callback must fail with ErrNonFiniteIntegrand
	_, err = BrentRoot(func(x float64) float64 {
		if x > -0.5 && x < 0.5 {
			return math.NaN()
		}
		return x
	}, -1.0, 2.0, BrentOptions{})
	if !errors.Is(err, ErrNonFiniteIntegrand) {
		t.Fatalf("expected ErrNonFiniteIntegrand on NaN callback, got %v", err)
	}

	// 5. MaxIterations stopping rule must return ErrRootNonConvergence when under-budgeted
	_, err = BrentRoot(func(x float64) float64 { return math.Sin(x) - 0.5 }, 0.0, 1.5, BrentOptions{
		XTol:          1e-15,
		FTol:          0,
		MaxIterations: 1,
	})
	if !errors.Is(err, ErrRootNonConvergence) {
		t.Fatalf("expected ErrRootNonConvergence for MaxIterations=1, got %v", err)
	}
}

func TestNaturalCubicSplineAndPCHIPMonotoneInterpolation(t *testing.T) {
	// Validate rejection of bad inputs
	if _, err := NewNaturalCubicSpline([]float64{1, 1, 2}, []float64{0, 1, 2}); !errors.Is(err, ErrInvalidInterpolationData) {
		t.Fatalf("expected ErrInvalidInterpolationData on duplicate knots, got %v", err)
	}
	if _, err := NewPCHIPInterpolator([]float64{0, 1}, []float64{0, math.NaN()}); !errors.Is(err, ErrInvalidInterpolationData) {
		t.Fatalf("expected ErrInvalidInterpolationData on NaN value, got %v", err)
	}

	// 1. NaturalCubicSpline on smooth sin(x) over [0, pi]
	nKnots := 17
	xs := make([]float64, nKnots)
	ys := make([]float64, nKnots)
	for i := 0; i < nKnots; i++ {
		xs[i] = math.Pi * float64(i) / float64(nKnots-1)
		ys[i] = math.Sin(xs[i])
	}
	spline, err := NewNaturalCubicSpline(xs, ys)
	if err != nil {
		t.Fatalf("NewNaturalCubicSpline failed: %v", err)
	}
	// Boundary natural condition S''(0) == 0 and S''(pi) == 0
	if math.Abs(spline.SecondDerivative(0)) > 1e-14 || math.Abs(spline.SecondDerivative(math.Pi)) > 1e-14 {
		t.Fatalf("expected zero second derivatives at natural boundaries")
	}
	// Verify C^2 continuity across all interior knots
	for i := 1; i < nKnots-1; i++ {
		xk := xs[i]
		if math.Abs(spline.Eval(xk)-ys[i]) > 1e-14 {
			t.Fatalf("knot mismatch at %d", i)
		}
		eps := 1e-9
		if math.Abs(spline.Derivative(xk-eps)-spline.Derivative(xk+eps)) > 1e-6 {
			t.Fatalf("C^1 jump at knot %d", i)
		}
		if math.Abs(spline.SecondDerivative(xk-eps)-spline.SecondDerivative(xk+eps)) > 1e-5 {
			t.Fatalf("C^2 jump at knot %d", i)
		}
	}
	// Exact piecewise polynomial integration matches G7-K15 adaptive integral of spline.Eval to machine precision
	subIntegral := spline.Integrate(0.23, 2.71)
	gkIntegral, err := IntegrateAdaptiveG7K15(spline.Eval, 0.23, 2.71, AdaptiveOptions{AbsTol: 1e-13, RelTol: 1e-13})
	if err != nil {
		t.Fatalf("IntegrateAdaptiveG7K15 on spline: %v", err)
	}
	if math.Abs(subIntegral-gkIntegral.Integral) > 1e-13 {
		t.Fatalf("spline Integrate mismatch: exact=%.15f gk=%.15f", subIntegral, gkIntegral.Integral)
	}
	// Also close to analytical integral_0^pi sin(x) dx = 2.0
	if math.Abs(spline.Integrate(0, math.Pi)-2.0) > 2e-4 {
		t.Fatalf("expected spline integral of sin(x) near 2.0, got %.8f", spline.Integrate(0, math.Pi))
	}
	// Reversed limits negate the integral
	if math.Abs(spline.Integrate(2.71, 0.23)+subIntegral) > 1e-15 {
		t.Fatalf("expected Integrate(b,a) == -Integrate(a,b)")
	}

	// 2. Fritsch-Carlson PCHIP on Akima monotone step dataset (zero overshoot!)
	xAkima := []float64{0, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15}
	yAkima := []float64{10, 10, 10, 10, 10, 10, 10.5, 15, 50, 60, 85}
	pchip, err := NewPCHIPInterpolator(xAkima, yAkima)
	if err != nil {
		t.Fatalf("NewPCHIPInterpolator failed: %v", err)
	}
	prevVal := pchip.Eval(xAkima[0])
	for step := 0; step <= 600; step++ {
		xq := 15.0 * float64(step) / 600.0
		val := pchip.Eval(xq)
		deriv := pchip.Derivative(xq)
		if val < prevVal-1e-13 {
			t.Fatalf("PCHIP violated monotonicity at x=%.4f: val=%.12f < prev=%.12f", xq, val, prevVal)
		}
		if deriv < -1e-12 {
			t.Fatalf("PCHIP negative derivative %.3e on non-decreasing dataset at x=%.4f", deriv, xq)
		}
		// Flat plateau [0, 8] must stay identically at 10.0 with zero ringing
		if xq <= 8.0 && math.Abs(val-10.0) > 1e-14 {
			t.Fatalf("expected flat plateau 10.0 on [0,8], got %.15f at x=%.4f", val, xq)
		}
		prevVal = val
	}
	// Verify Derivative & SecondDerivative match central finite differences inside an active cubic piece (e.g. x=10.2)
	xt := 10.2
	h := 1e-6
	fd1 := (pchip.Eval(xt+h) - pchip.Eval(xt-h)) / (2 * h)
	fd2 := (pchip.Derivative(xt+h) - pchip.Derivative(xt-h)) / (2 * h)
	if math.Abs(pchip.Derivative(xt)-fd1) > 1e-7 || math.Abs(pchip.SecondDerivative(xt)-fd2) > 1e-6 {
		t.Fatalf("PCHIP derivatives mismatch finite difference: d1=%.8f (fd %.8f), d2=%.8f (fd %.8f)",
			pchip.Derivative(xt), fd1, pchip.SecondDerivative(xt), fd2)
	}
	// Exact PCHIP integral matches G7-K15 quadrature to machine precision
	pchipInt := pchip.Integrate(1.5, 14.3)
	pchipGK, err := IntegrateAdaptiveG7K15(pchip.Eval, 1.5, 14.3, AdaptiveOptions{AbsTol: 1e-12, RelTol: 1e-12})
	if err != nil {
		t.Fatalf("IntegrateAdaptiveG7K15 on pchip: %v", err)
	}
	if math.Abs(pchipInt-pchipGK.Integral) > 1e-11 {
		t.Fatalf("PCHIP Integrate mismatch: exact=%.14f gk=%.14f", pchipInt, pchipGK.Integral)
	}
}

func BenchmarkBrentAndSplines(b *testing.B) {
	b.Run("BrentRoot", func(b *testing.B) {
		fn := func(x float64) float64 { return math.Cos(x) - x*x*x }
		opts := BrentOptions{XTol: 1e-14}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, _ = BrentRoot(fn, 0.0, 1.5, opts)
		}
	})
	b.Run("PCHIPBuildAndIntegrate", func(b *testing.B) {
		xs := []float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
		ys := []float64{0, 0.5, 1.8, 2.0, 2.0, 3.4, 5.1, 8.9, 12.0, 15.5, 20.0}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sp, _ := NewPCHIPInterpolator(xs, ys)
			_ = sp.Integrate(0.5, 9.5)
		}
	})
}
