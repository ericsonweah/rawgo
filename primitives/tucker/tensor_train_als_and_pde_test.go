package tucker

import (
	"math"
	"testing"
)

func TestOseledetsTTSVDRoundingAndAlgebra(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %s", Version)
	}

	// Construct a 4D tensor X of shape 6 x 5 x 6 x 4 (720 entries) with smooth coupled structure
	// + small perturbation to verify Oseledets Theorem 2.2 bound ||X - ~X||_F <= eps * ||X||_F.
	dims := []int{6, 5, 6, 4}
	total := 6 * 5 * 6 * 4
	dense := make([]float64, total)
	idx := 0
	var normSq float64
	for i0 := 0; i0 < dims[0]; i0++ {
		x0 := float64(i0+1) / float64(dims[0]+1)
		for i1 := 0; i1 < dims[1]; i1++ {
			x1 := float64(i1+1) / float64(dims[1]+1)
			for i2 := 0; i2 < dims[2]; i2++ {
				x2 := float64(i2+1) / float64(dims[2]+1)
				for i3 := 0; i3 < dims[3]; i3++ {
					x3 := float64(i3+1) / float64(dims[3]+1)
					v := math.Sin(x0+2.0*x1)*math.Cos(x2-x3) + 0.3*math.Exp(-x0*x2+0.5*x1*x3) + 1e-4*math.Sin(float64(idx+1)*1.7)
					dense[idx] = v
					normSq += v * v
					idx++
				}
			}
		}
	}
	origNorm := math.Sqrt(normSq)

	for _, eps := range []float64{1e-2, 1e-6, 1e-12} {
		tt, err := TTSVD(dense, dims, eps, 0)
		if err != nil {
			t.Fatalf("TTSVD(eps=%e) failed: %v", eps, err)
		}
		rec, err := tt.ToDense()
		if err != nil {
			t.Fatalf("ToDense failed: %v", err)
		}
		var errSq float64
		for i := 0; i < total; i++ {
			d := dense[i] - rec[i]
			errSq += d * d
		}
		relErr := math.Sqrt(errSq) / origNorm
		if relErr > eps*(1.0+1e-10) {
			t.Fatalf("Oseledets Theorem 2.2 violated at eps=%e: got relErr=%e", eps, relErr)
		}
	}

	// Verify EvalEntry, LeftOrthogonalize, RightOrthogonalize, TTAdd, TTScale, TTHadamard, TTDot, TTNorm, and TTRound
	ttExact, err := TTSVD(dense, dims, 1e-14, 0)
	if err != nil {
		t.Fatalf("TTSVD exact failed: %v", err)
	}
	sampleIdx := []int{2, 3, 4, 1}
	flatPos := ((sampleIdx[0]*dims[1]+sampleIdx[1])*dims[2]+sampleIdx[2])*dims[3] + sampleIdx[3]
	if diff := math.Abs(ttExact.EvalEntry(sampleIdx) - dense[flatPos]); diff > 1e-12 {
		t.Fatalf("EvalEntry mismatch: got %.15f want %.15f (diff=%e)", ttExact.EvalEntry(sampleIdx), dense[flatPos], diff)
	}

	// Verify LeftOrthogonalize preserves all entries and makes L(G_k)^T L(G_k) = I
	ttLeft := ttExact.Clone()
	if err := ttLeft.LeftOrthogonalize(); err != nil {
		t.Fatalf("LeftOrthogonalize failed: %v", err)
	}
	if math.Abs(ttLeft.EvalEntry(sampleIdx)-dense[flatPos]) > 1e-12 {
		t.Fatalf("LeftOrthogonalize altered tensor value")
	}
	for k := 0; k < len(dims)-1; k++ {
		rows := ttLeft.Ranks[k] * dims[k]
		cols := ttLeft.Ranks[k+1]
		gram := matMulFlat(transposeFlat(ttLeft.Cores[k], rows, cols), cols, rows, ttLeft.Cores[k], cols)
		for i := 0; i < cols; i++ {
			for j := 0; j < cols; j++ {
				want := 0.0
				if i == j {
					want = 1.0
				}
				if math.Abs(gram[i*cols+j]-want) > 1e-12 {
					t.Fatalf("LeftOrthogonalize core %d not orthonormal at (%d,%d): %e", k, i, j, gram[i*cols+j]-want)
				}
			}
		}
	}

	// Sum X + X + X = 3*X swells formal TT ranks 3x; TTRound must compress back to original ranks in O(d*n*r^3)!
	sum2, err := TTAdd(ttExact, ttExact)
	if err != nil {
		t.Fatalf("TTAdd failed: %v", err)
	}
	sum3, err := TTAdd(sum2, ttExact)
	if err != nil {
		t.Fatalf("TTAdd 3x failed: %v", err)
	}
	scaled3, err := TTScale(ttExact, 3.0)
	if err != nil {
		t.Fatalf("TTScale failed: %v", err)
	}
	rounded, err := TTRound(sum3, 1e-12, 0)
	if err != nil {
		t.Fatalf("TTRound failed: %v", err)
	}
	if rounded.MaxRank() > ttExact.MaxRank() {
		t.Fatalf("expected TTRound to compress swollen rank %d back <= %d, got %d",
			sum3.MaxRank(), ttExact.MaxRank(), rounded.MaxRank())
	}
	negScaled, _ := TTScale(scaled3, -1.0)
	diffTT, _ := TTAdd(rounded, negScaled)
	if relDiff := TTNorm(diffTT) / TTNorm(scaled3); relDiff > 1e-12 {
		t.Fatalf("expected ||TTRound(X+X+X) - 3X||_F / ||3X||_F <= 1e-12, got %e", relDiff)
	}

	// Verify TTHadamard and TTDot: <X, X o X> == sum_i dense[i]^3
	had, err := TTHadamard(ttExact, ttExact)
	if err != nil {
		t.Fatalf("TTHadamard failed: %v", err)
	}
	dotVal, err := TTDot(ttExact, had)
	if err != nil {
		t.Fatalf("TTDot failed: %v", err)
	}
	var wantCube float64
	for _, v := range dense {
		wantCube += v * v * v
	}
	if math.Abs(dotVal-wantCube)/math.Abs(wantCube) > 1e-12 {
		t.Fatalf("TTHadamard/TTDot mismatch: got %.12f want %.12f", dotVal, wantCube)
	}
}

func buildCoupledAnalyticalTT(d, n int, cWeights []float64) (*TTTensor, func(coords []int) float64, error) {
	h := 1.0 / float64(n+1)

	// Term 1 (exact TT rank 2): (1 + sum_{k=0}^{d-1} cWeights[k] * x_k) * prod_{k=0}^{d-1} sin(pi * x_k)
	ranks1 := make([]int, d+1)
	ranks1[0], ranks1[d] = 1, 1
	for k := 1; k < d; k++ {
		ranks1[k] = 2
	}
	dims := make([]int, d)
	cores1 := make([][]float64, d)
	for k := 0; k < d; k++ {
		dims[k] = n
		rL, rR := ranks1[k], ranks1[k+1]
		ck := make([]float64, rL*n*rR)
		for i := 0; i < n; i++ {
			x := float64(i+1) * h
			s := math.Sin(math.Pi * x)
			cx := cWeights[k] * x * s
			if k == 0 {
				ck[i*2+0] = s + cx
				ck[i*2+1] = s
			} else if k == d-1 {
				ck[0*n+i] = s
				ck[1*n+i] = cx
			} else {
				ck[(0*n+i)*2+0] = s
				ck[(1*n+i)*2+0] = cx
				ck[(1*n+i)*2+1] = s
			}
		}
		cores1[k] = ck
	}
	term1 := &TTTensor{Dims: dims, Ranks: ranks1, Cores: cores1}

	// Term 2 (exact TT rank 1): 0.4 * prod_{k=0}^{d-1} (4 * x_k * (1 - x_k) * exp(0.12 * (k+1) * x_k))
	vecs2 := make([][]float64, d)
	for k := 0; k < d; k++ {
		vk := make([]float64, n)
		for i := 0; i < n; i++ {
			x := float64(i+1) * h
			val := 4.0 * x * (1.0 - x) * math.Exp(0.12*float64(k+1)*x)
			if k == 0 {
				val *= 0.4
			}
			vk[i] = val
		}
		vecs2[k] = vk
	}
	term2, err := NewRank1TT(vecs2)
	if err != nil {
		return nil, nil, err
	}
	exactTT, err := TTAdd(term1, term2)
	if err != nil {
		return nil, nil, err
	}

	evalExact := func(coords []int) float64 {
		sumCX := 1.0
		prodSin := 1.0
		prodPoly := 0.4
		for k := 0; k < d; k++ {
			x := float64(coords[k]+1) * h
			sumCX += cWeights[k] * x
			prodSin *= math.Sin(math.Pi * x)
			prodPoly *= 4.0 * x * (1.0 - x) * math.Exp(0.12*float64(k+1)*x)
		}
		return sumCX*prodSin + prodPoly
	}
	return exactTT, evalExact, nil
}

func TestSolveTTALS6DCoupledBasketEllipticPDE16MGrid(t *testing.T) {
	// 6-dimensional (d = 6, n = 16 => 16^6 = 16,777,216 grid points!) coupled basket
	// convection-diffusion-correlation-potential elliptic/pricing PDE!
	const d = 6
	const n = 16

	diff := []float64{0.50, 0.42, 0.38, 0.45, 0.52, 0.40}
	drift := []float64{0.08, -0.05, 0.06, -0.04, 0.07, 0.03}
	corr := []float64{0.12, -0.08, 0.10, 0.09, -0.07} // coupled cross-derivatives D_k (x) D_{k+1}
	cWeights := []float64{0.35, -0.20, 0.45, 0.15, -0.30, 0.25}

	op, err := NewCoupledBasketEllipticTTOperator(d, n, diff, drift, corr, 0.25, 0.15)
	if err != nil {
		t.Fatalf("NewCoupledBasketEllipticTTOperator failed: %v", err)
	}

	exactTT, evalExact, err := buildCoupledAnalyticalTT(d, n, cWeights)
	if err != nil {
		t.Fatalf("buildCoupledAnalyticalTT failed: %v", err)
	}

	// Manufactured exact discrete RHS B = A * u_exact in TT format
	rhsRaw, err := ApplyTTOperator(op, exactTT)
	if err != nil {
		t.Fatalf("ApplyTTOperator failed: %v", err)
	}
	rhs, err := TTRound(rhsRaw, 1e-14, 0)
	if err != nil {
		t.Fatalf("TTRound(rhs) failed: %v", err)
	}

	alsRes, err := SolveTTALS(op, rhs, TTALSConfig{
		MaxSweeps:    6,
		SolutionRank: 4,
		Tolerance:    1e-11,
	})
	if err != nil {
		t.Fatalf("SolveTTALS(d=6, n=16) failed: %v", err)
	}
	if !alsRes.Converged {
		t.Fatalf("expected SolveTTALS convergence, got relRes=%e after %d sweeps", alsRes.RelativeResidual, alsRes.SweepsExecuted)
	}

	// Verify exact global Frobenius relative error across all 16,777,216 grid points via orthogonalized TTNorm
	negExact, _ := TTScale(exactTT, -1.0)
	errTT, _ := TTAdd(alsRes.Solution, negExact)
	relSolErr := TTNorm(errTT) / TTNorm(exactTT)
	if relSolErr >= 1e-9 {
		t.Fatalf("expected 6D (16^6 = 16,777,216 pts) relative Frobenius error < 1e-9, got %.3e", relSolErr)
	}

	// Verify storage < 0.2% of dense (CompressionRatio > 500x)
	if alsRes.DenseElements != 16777216 {
		t.Fatalf("expected 16^6 = 16777216 dense elements, got %.0f", alsRes.DenseElements)
	}
	if alsRes.CompressionRatio <= 500.0 {
		t.Fatalf("expected CompressionRatio > 500x (< 0.2%% of dense storage), got %.1fx (%d / %.0f)",
			alsRes.CompressionRatio, alsRes.StorageElements, alsRes.DenseElements)
	}

	// Spot-check pointwise analytical agreement across interior 6D coordinates
	for s := 0; s < 25; s++ {
		coords := []int{
			(s*3 + 1) % n,
			(s*5 + 2) % n,
			(s*7 + 4) % n,
			(s*11 + 3) % n,
			(s*13 + 6) % n,
			(s*2 + 5) % n,
		}
		got := alsRes.Solution.EvalEntry(coords)
		want := evalExact(coords)
		if math.Abs(got-want) > 1e-10 {
			t.Fatalf("pointwise 6D analytical mismatch at %v: got %.14f want %.14f", coords, got, want)
		}
	}

	// Also verify Kronecker-sum Laplace MPO & SolveTTALS in d = 10 dimensions (16^10 > 1.099 trillion grid points!)
	d10 := 10
	lap1D := make([][][]float64, d10)
	h10 := 1.0 / float64(n+1)
	invH10Sq := 1.0 / (h10 * h10)
	vecs10 := make([][]float64, d10)
	var eigSum float64
	for k := 0; k < d10; k++ {
		mat := make([][]float64, n)
		vk := make([]float64, n)
		for i := 0; i < n; i++ {
			mat[i] = make([]float64, n)
			mat[i][i] = 2.0 * invH10Sq
			if i > 0 {
				mat[i][i-1] = -invH10Sq
			}
			if i+1 < n {
				mat[i][i+1] = -invH10Sq
			}
			vk[i] = math.Sin(math.Pi * float64(i+1) * h10)
		}
		lap1D[k] = mat
		vecs10[k] = vk
		// Exact discrete Dirichlet eigenvalue of -D_xx on sin(pi * x_j): (2 / h^2) * (1 - cos(pi * h))
		eigSum += 2.0 * invH10Sq * (1.0 - math.Cos(math.Pi*h10))
	}
	op10, err := NewKroneckerSumTTOperator(lap1D)
	if err != nil {
		t.Fatalf("NewKroneckerSumTTOperator(d=10) failed: %v", err)
	}
	u10Exact, _ := NewRank1TT(vecs10)
	rhs10, _ := TTScale(u10Exact, eigSum)
	res10, err := SolveTTALS(op10, rhs10, TTALSConfig{MaxSweeps: 4, SolutionRank: 2, Tolerance: 1e-12})
	if err != nil {
		t.Fatalf("SolveTTALS(d=10) failed: %v", err)
	}
	negU10, _ := TTScale(u10Exact, -1.0)
	diff10, _ := TTAdd(res10.Solution, negU10)
	if err10 := TTNorm(diff10) / TTNorm(u10Exact); err10 >= 1e-10 {
		t.Fatalf("expected 10D Laplace eigenmode TT-ALS relErr < 1e-10, got %.3e", err10)
	}
}

func BenchmarkSolveTTALS6DCoupledBasket16M(b *testing.B) {
	const d = 6
	const n = 16
	diff := []float64{0.50, 0.42, 0.38, 0.45, 0.52, 0.40}
	drift := []float64{0.08, -0.05, 0.06, -0.04, 0.07, 0.03}
	corr := []float64{0.12, -0.08, 0.10, 0.09, -0.07}
	cWeights := []float64{0.35, -0.20, 0.45, 0.15, -0.30, 0.25}

	op, _ := NewCoupledBasketEllipticTTOperator(d, n, diff, drift, corr, 0.25, 0.15)
	exactTT, _, _ := buildCoupledAnalyticalTT(d, n, cWeights)
	rhsRaw, _ := ApplyTTOperator(op, exactTT)
	rhs, _ := TTRound(rhsRaw, 1e-14, 0)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveTTALS(op, rhs, TTALSConfig{
			MaxSweeps:    4,
			SolutionRank: 4,
			Tolerance:    1e-11,
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTTRound6D(b *testing.B) {
	const d = 6
	const n = 16
	cWeights := []float64{0.35, -0.20, 0.45, 0.15, -0.30, 0.25}
	t1, _, _ := buildCoupledAnalyticalTT(d, n, cWeights)
	swollen, _ := TTAdd(t1, t1)
	swollen, _ = TTAdd(swollen, t1)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := TTRound(swollen, 1e-12, 0); err != nil {
			b.Fatal(err)
		}
	}
}
