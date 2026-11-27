package tensor

import (
	"math"
	"testing"
)

func TestForwardDualAndExactHyperDualHessian(t *testing.T) {
	// f(x, y, z) = exp(x * sin(y)) + tanh(y * z) / sqrt(x^2 + 1) + softplus(x - z)^2.5
	pt := []float64{0.7, -0.4, 1.1}

	fnDual := func(v []Dual) Dual {
		x, y, z := v[0], v[1], v[2]
		term1 := x.Mul(y.Sin()).Exp()
		term2 := y.Mul(z).Tanh().Div(x.Mul(x).Add(ConstDual(1.0)).Sqrt())
		term3 := x.Sub(z).Softplus().Pow(2.5)
		return term1.Add(term2).Add(term3)
	}

	fnHyper := func(v []HyperDual) HyperDual {
		x, y, z := v[0], v[1], v[2]
		term1 := x.Mul(y.Sin()).Exp()
		term2 := y.Mul(z).Tanh().Div(x.Mul(x).Add(ConstHyperDual(1.0)).Sqrt())
		term3 := x.Sub(z).Softplus().Pow(2.5)
		return term1.Add(term2).Add(term3)
	}

	valD, gradD, err := ForwardGrad(fnDual, pt)
	if err != nil {
		t.Fatalf("ForwardGrad failed: %v", err)
	}
	valH, gradH, hessH, err := HyperDualHessian(fnHyper, pt)
	if err != nil {
		t.Fatalf("HyperDualHessian failed: %v", err)
	}

	if math.Abs(valD-valH) > 1e-14 {
		t.Fatalf("value mismatch: Dual=%g vs HyperDual=%g", valD, valH)
	}
	for i := range pt {
		if math.Abs(gradD[i]-gradH[i]) > 1e-14 {
			t.Fatalf("grad[%d] mismatch: Dual=%.15g vs HyperDual=%.15g", i, gradD[i], gradH[i])
		}
	}

	// Verify Hessian symmetry and compare against 4th-order Richardson finite differences of exact ForwardGrad
	const h = 1e-4
	for j := 0; j < len(pt); j++ {
		evalGradAt := func(delta float64) []float64 {
			p := append([]float64(nil), pt...)
			p[j] += delta
			_, g, gErr := ForwardGrad(fnDual, p)
			if gErr != nil {
				t.Fatalf("ForwardGrad perturbed failed: %v", gErr)
			}
			return g
		}
		gP2 := evalGradAt(2 * h)
		gP1 := evalGradAt(h)
		gM1 := evalGradAt(-h)
		gM2 := evalGradAt(-2 * h)
		for i := 0; i < len(pt); i++ {
			if hessH[i][j] != hessH[j][i] {
				t.Fatalf("Hessian not symmetric at (%d,%d)", i, j)
			}
			fdHess := (-gP2[i] + 8*gP1[i] - 8*gM1[i] + gM2[i]) / (12.0 * h)
			if math.Abs(hessH[i][j]-fdHess) > 1e-10 {
				t.Fatalf("Hessian[%d][%d] mismatch: HyperDual=%.15g vs RichardsonFD=%.15g", i, j, hessH[i][j], fdHess)
			}
		}
	}

	// Verify ForwardJacobian on polar-to-helix map [r*cos(theta), r*sin(theta), log(r)*z]
	vecFn := func(v []Dual) []Dual {
		r, th, z := v[0], v[1], v[2]
		return []Dual{
			r.Mul(th.Cos()),
			r.Mul(th.Sin()),
			r.Log().Mul(z),
		}
	}
	vals, jac, err := ForwardJacobian(vecFn, []float64{2.0, math.Pi / 3.0, 1.5})
	if err != nil {
		t.Fatalf("ForwardJacobian failed: %v", err)
	}
	if len(vals) != 3 || len(jac) != 3 || len(jac[0]) != 3 {
		t.Fatalf("unexpected Jacobian dimensions")
	}
	// At r=2, theta=pi/3: d(r cos theta)/dtheta = -r sin(pi/3) = -sqrt(3)
	if math.Abs(jac[0][1]-(-math.Sqrt(3.0))) > 1e-14 {
		t.Fatalf("jac[0][1] = %.15g, want %.15g", jac[0][1], -math.Sqrt(3.0))
	}
	// d(ln(r)*z)/dr = z/r = 0.75
	if math.Abs(jac[2][0]-0.75) > 1e-14 {
		t.Fatalf("jac[2][0] = %.15g, want 0.75", jac[2][0])
	}
}

func TestWengertTapeTranscendentalsAndLogSumExpStability(t *testing.T) {
	// Test LogSumExp shift invariance at extreme +1000 logits
	extreme, err := New([]int{3}, []float64{1000.0, 1001.0, 1002.0}, true)
	if err != nil {
		t.Fatal(err)
	}
	lse := LogSumExp(extreme)
	lse.Backward()
	wantLSE := 1002.0 + math.Log(math.Exp(-2.0)+math.Exp(-1.0)+1.0)
	if math.IsNaN(lse.Data[0]) || math.IsInf(lse.Data[0], 0) || math.Abs(lse.Data[0]-wantLSE) > 1e-12 {
		t.Fatalf("LogSumExp extreme = %.15g, want %.15g", lse.Data[0], wantLSE)
	}
	gradSum := extreme.Grad[0] + extreme.Grad[1] + extreme.Grad[2]
	if math.Abs(gradSum-1.0) > 1e-14 {
		t.Fatalf("LogSumExp softmax gradient sum = %.15g, want 1.0", gradSum)
	}

	// Composite graph exercising Sub, Neg, Scale, Div, Transpose, Exp, Log, Tanh, Softplus, QuadraticForm, Mean
	xInit := []float64{0.4, -0.3, 0.8}
	aInit := []float64{
		2.1, 0.3, -0.2,
		0.5, 1.7, 0.4,
		-0.1, 0.2, 1.9,
	}

	evalGraph := func(xv, av []float64, reqGrad bool) (*Tensor, *Tensor, *Tensor) {
		x, _ := New([]int{3}, xv, reqGrad)
		A, _ := New([]int{3, 3}, av, reqGrad)
		AT, _ := Transpose(A)
		symA, _ := Add(A, AT)
		qf, _ := QuadraticForm(x, symA) // scalar [1]

		sp := Softplus(x)
		lg, _ := Log(Exp(Scale(Neg(x), 0.5)))
		th := Tanh(sp)
		diff, _ := Sub(th, lg)
		denom := Softplus(Scale(x, 1.2))
		ratio, _ := Div(diff, denom)
		m := TensorMean(ratio)
		s := Sum(sp)
		tot1, _ := Add(qf, m)
		tot, _ := Add(tot1, Scale(s, 0.25))
		return tot, x, A
	}

	loss, xT, aT := evalGraph(xInit, aInit, true)
	loss.Backward()

	const eps = 1e-6
	for i := range xInit {
		xp := append([]float64(nil), xInit...)
		xm := append([]float64(nil), xInit...)
		xp[i] += eps
		xm[i] -= eps
		lp, _, _ := evalGraph(xp, aInit, false)
		lm, _, _ := evalGraph(xm, aInit, false)
		fd := (lp.Data[0] - lm.Data[0]) / (2 * eps)
		if math.Abs(xT.Grad[i]-fd) > 1e-8 {
			t.Fatalf("x.Grad[%d] = %.12g, FD = %.12g", i, xT.Grad[i], fd)
		}
	}
	for i := range aInit {
		ap := append([]float64(nil), aInit...)
		am := append([]float64(nil), aInit...)
		ap[i] += eps
		am[i] -= eps
		lp, _, _ := evalGraph(xInit, ap, false)
		lm, _, _ := evalGraph(xInit, am, false)
		fd := (lp.Data[0] - lm.Data[0]) / (2 * eps)
		if math.Abs(aT.Grad[i]-fd) > 1e-8 {
			t.Fatalf("A.Grad[%d] = %.12g, FD = %.12g", i, aT.Grad[i], fd)
		}
	}
}

func TestDifferentiableLinearSolveAndCholeskyLogDetGaussianMarginalLikelihood(t *testing.T) {
	// Part 1: General non-symmetric LinearSolve with 2D multi-RHS B [3, 2]
	aRaw := []float64{
		3.2, -0.7, 0.4,
		0.9, 2.5, -0.6,
		-0.5, 0.8, 2.9,
	}
	bRaw := []float64{
		1.2, -0.5,
		0.4, 1.7,
		-0.9, 0.8,
	}

	evalMultiSolve := func(av, bv []float64, req bool) (*Tensor, *Tensor, *Tensor) {
		A, _ := New([]int{3, 3}, av, req)
		B, _ := New([]int{3, 2}, bv, req)
		X, err := LinearSolve(A, B)
		if err != nil {
			t.Fatalf("LinearSolve 2D failed: %v", err)
		}
		// Weighted squared loss sum(X * W)
		W, _ := New([]int{3, 2}, []float64{0.7, -1.1, 1.3, 0.5, -0.4, 0.9}, false)
		prod, _ := Mul(X, W)
		return Sum(prod), A, B
	}

	lossM, AM, BM := evalMultiSolve(aRaw, bRaw, true)
	lossM.Backward()

	const h = 1e-5
	for i := range aRaw {
		evalAt := func(d float64) float64 {
			p := append([]float64(nil), aRaw...)
			p[i] += d
			l, _, _ := evalMultiSolve(p, bRaw, false)
			return l.Data[0]
		}
		fd := (-evalAt(2*h) + 8*evalAt(h) - 8*evalAt(-h) + evalAt(-2*h)) / (12 * h)
		if math.Abs(AM.Grad[i]-fd) > 1e-10 {
			t.Fatalf("Multi-RHS A.Grad[%d] = %.14g, want %.14g", i, AM.Grad[i], fd)
		}
	}
	for i := range bRaw {
		evalAt := func(d float64) float64 {
			p := append([]float64(nil), bRaw...)
			p[i] += d
			l, _, _ := evalMultiSolve(aRaw, p, false)
			return l.Data[0]
		}
		fd := (-evalAt(2*h) + 8*evalAt(h) - 8*evalAt(-h) + evalAt(-2*h)) / (12 * h)
		if math.Abs(BM.Grad[i]-fd) > 1e-10 {
			t.Fatalf("Multi-RHS B.Grad[%d] = %.14g, want %.14g", i, BM.Grad[i], fd)
		}
	}

	// Part 2: Exact Gaussian Process / Factor Covariance negative log-marginal likelihood:
	// S(F) = F @ F^T + diag(0.5),  NLL(F, y) = 0.5 * ln det(S) + 0.5 * y^T * LinearSolve(S, y)
	fRaw := []float64{
		1.1, -0.4,
		0.3, 0.9,
		-0.6, 0.7,
	}
	yRaw := []float64{0.8, -1.1, 0.5}

	evalGP := func(fv, yv []float64, req bool) (*Tensor, *Tensor, *Tensor) {
		F, _ := New([]int{3, 2}, fv, req)
		FT, _ := Transpose(F)
		FFt, _ := MatMul(F, FT)
		jitter, _ := New([]int{3, 3}, []float64{
			0.5, 0, 0,
			0, 0.5, 0,
			0, 0, 0.5,
		}, false)
		S, _ := Add(FFt, jitter)

		y, _ := New([]int{3}, yv, req)
		alpha, err := LinearSolve(S, y)
		if err != nil {
			t.Fatalf("LinearSolve GP failed: %v", err)
		}
		yAlphaProd, _ := Mul(y, alpha)
		quad := Sum(yAlphaProd)
		logDet, err := CholeskyLogDet(S)
		if err != nil {
			t.Fatalf("CholeskyLogDet failed: %v", err)
		}
		sumTerm, _ := Add(logDet, quad)
		return Scale(sumTerm, 0.5), F, y
	}

	nll, FTens, yTens := evalGP(fRaw, yRaw, true)
	nll.Backward()

	for i := range fRaw {
		evalAt := func(d float64) float64 {
			p := append([]float64(nil), fRaw...)
			p[i] += d
			l, _, _ := evalGP(p, yRaw, false)
			return l.Data[0]
		}
		fd := (-evalAt(2*h) + 8*evalAt(h) - 8*evalAt(-h) + evalAt(-2*h)) / (12 * h)
		if math.Abs(FTens.Grad[i]-fd) > 1e-10 {
			t.Fatalf("GP factor F.Grad[%d] = %.14g, want %.14g", i, FTens.Grad[i], fd)
		}
	}
	for i := range yRaw {
		evalAt := func(d float64) float64 {
			p := append([]float64(nil), yRaw...)
			p[i] += d
			l, _, _ := evalGP(fRaw, p, false)
			return l.Data[0]
		}
		fd := (-evalAt(2*h) + 8*evalAt(h) - 8*evalAt(-h) + evalAt(-2*h)) / (12 * h)
		if math.Abs(yTens.Grad[i]-fd) > 1e-10 {
			t.Fatalf("GP obs y.Grad[%d] = %.14g, want %.14g", i, yTens.Grad[i], fd)
		}
	}
}

func BenchmarkHyperDualHessian4D(b *testing.B) {
	x := []float64{0.6, -0.3, 1.1, 0.4}
	fn := func(v []HyperDual) HyperDual {
		s := ConstHyperDual(0)
		for i := 0; i < len(v)-1; i++ {
			diff := v[i+1].Sub(v[i].Mul(v[i]))
			oneMinus := ConstHyperDual(1.0).Sub(v[i])
			s = s.Add(diff.Mul(diff).Scale(100.0)).Add(oneMinus.Mul(oneMinus)).Add(v[i].Tanh().Exp())
		}
		return s
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _, err := HyperDualHessian(fn, x)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkImplicitLinearSolveAndLogDetGrad(b *testing.B) {
	const n = 8
	fRaw := make([]float64, n*3)
	for i := range fRaw {
		fRaw[i] = math.Sin(float64(i+1) * 0.41)
	}
	yRaw := make([]float64, n)
	diagRaw := make([]float64, n*n)
	for i := 0; i < n; i++ {
		yRaw[i] = math.Cos(float64(i+1) * 0.37)
		diagRaw[i*n+i] = 0.5
	}
	jitter, _ := New([]int{n, n}, diagRaw, false)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		F, _ := New([]int{n, 3}, fRaw, true)
		FT, _ := Transpose(F)
		FFt, _ := MatMul(F, FT)
		S, _ := Add(FFt, jitter)
		y, _ := New([]int{n}, yRaw, true)
		alpha, err := LinearSolve(S, y)
		if err != nil {
			b.Fatal(err)
		}
		ld, err := CholeskyLogDet(S)
		if err != nil {
			b.Fatal(err)
		}
		prod, _ := Mul(y, alpha)
		loss, _ := Add(ld, Sum(prod))
		loss.Backward()
	}
}
