package tensor

import (
	"math"
	"math/rand"
	"sync/atomic"
	"testing"
)

type benchLinearSystem struct {
	A     [][]float64
	xTrue []float64
	b     []float64
}

func makeBenchNonsingularSystem(n int, seed int64) benchLinearSystem {
	rng := rand.New(rand.NewSource(seed))
	A := make([][]float64, n)
	for i := 0; i < n; i++ {
		row := make([]float64, n)
		for j := 0; j < n; j++ {
			row[j] = rng.Float64()*2.0 - 1.0
		}
		// Moderate diagonal boost keeps kappa_2(A) well-behaved; subsequent row permutation
		// ensures partial pivoting exercises genuine off-diagonal pivot selection and swaps.
		row[i] += 3.0 + 0.1*float64(i%5)
		A[i] = row
	}
	for i := n - 1; i > 0; i-- {
		j := rng.Intn(i + 1)
		A[i], A[j] = A[j], A[i]
	}

	xTrue := make([]float64, n)
	for j := 0; j < n; j++ {
		xTrue[j] = math.Sin(0.37*float64(j+1)) + 0.5*math.Cos(0.19*float64(j+1))
	}

	b := make([]float64, n)
	for i := 0; i < n; i++ {
		var sum float64
		for j := 0; j < n; j++ {
			sum += A[i][j] * xTrue[j]
		}
		b[i] = sum
	}
	return benchLinearSystem{A: A, xTrue: xTrue, b: b}
}

func makeBenchSPDSystem(n int, seed int64) benchLinearSystem {
	rng := rand.New(rand.NewSource(seed))
	B := make([][]float64, n)
	scale := 1.0 / math.Sqrt(float64(n))
	for i := 0; i < n; i++ {
		B[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			B[i][j] = (rng.Float64()*2.0 - 1.0) * scale
		}
	}

	S := make([][]float64, n)
	for i := 0; i < n; i++ {
		S[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			var dot float64
			for k := 0; k < n; k++ {
				dot += B[i][k] * B[j][k]
			}
			if i == j {
				dot += 1.5
			}
			S[i][j] = dot
			S[j][i] = dot
		}
	}

	xTrue := make([]float64, n)
	for j := 0; j < n; j++ {
		xTrue[j] = math.Cos(0.29*float64(j+1)) - 0.25*math.Sin(0.13*float64(j+1))
	}

	b := make([]float64, n)
	for i := 0; i < n; i++ {
		var sum float64
		for j := 0; j < n; j++ {
			sum += S[i][j] * xTrue[j]
		}
		b[i] = sum
	}
	return benchLinearSystem{A: S, xTrue: xTrue, b: b}
}

// residualAxMinusBInf computes ||Ax - b||_inf = max_i |(Ax - b)_i|.
func residualAxMinusBInf(A [][]float64, x, b []float64) float64 {
	maxAbs := 0.0
	for i := range A {
		var sum float64
		row := A[i]
		for j := range x {
			sum += row[j] * x[j]
		}
		if diff := math.Abs(sum - b[i]); diff > maxAbs {
			maxAbs = diff
		}
	}
	return maxAbs
}

// residualCholeskyFrob computes ||L L^T - A||_F.
func residualCholeskyFrob(L, A [][]float64) float64 {
	n := len(A)
	var sumSq float64
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			kLim := i
			if j < kLim {
				kLim = j
			}
			var llt float64
			for k := 0; k <= kLim; k++ {
				llt += L[i][k] * L[j][k]
			}
			diff := llt - A[i][j]
			sumSq += diff * diff
		}
	}
	return math.Sqrt(sumSq)
}

// residualOrthogonalityFrob computes ||Q^T Q - I||_F.
func residualOrthogonalityFrob(Q [][]float64) float64 {
	m := len(Q)
	var sumSq float64
	for i := 0; i < m; i++ {
		for j := 0; j < m; j++ {
			var dot float64
			for k := 0; k < m; k++ {
				dot += Q[k][i] * Q[k][j]
			}
			if i == j {
				dot -= 1.0
			}
			sumSq += dot * dot
		}
	}
	return math.Sqrt(sumSq)
}

// residualSVDFrob computes ||U diag(S) V^T - A||_F.
func residualSVDFrob(U [][]float64, S []float64, Vt, A [][]float64) float64 {
	m := len(A)
	n := len(A[0])
	r := len(S)
	var sumSq float64
	for i := 0; i < m; i++ {
		uRow := U[i]
		for j := 0; j < n; j++ {
			var recon float64
			for k := 0; k < r; k++ {
				recon += uRow[k] * S[k] * Vt[k][j]
			}
			diff := recon - A[i][j]
			sumSq += diff * diff
		}
	}
	return math.Sqrt(sumSq)
}

func atomicUpdateMaxFloat64(dst *atomic.Uint64, candidate float64) {
	for {
		curBits := dst.Load()
		cur := math.Float64frombits(curBits)
		if candidate <= cur {
			return
		}
		if dst.CompareAndSwap(curBits, math.Float64bits(candidate)) {
			return
		}
	}
}

func runBenchPivotedLU(b *testing.B, n int) {
	sys := makeBenchNonsingularSystem(n, int64(1000+n))
	var (
		lastLU *LUDecomposition
		lastX  []float64
		err    error
	)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lastLU, err = DecomposeLU(sys.A)
		if err != nil {
			b.Fatalf("DecomposeLU(%dx%d): %v", n, n, err)
		}
		lastX, _, err = lastLU.Solve(sys.b)
		if err != nil {
			b.Fatalf("LU.Solve(%dx%d): %v", n, n, err)
		}
	}
	b.StopTimer()

	residual := residualAxMinusBInf(sys.A, lastX, sys.b)
	if residual > 1e-10 {
		b.Fatalf("excessive LU ||Ax-b||_inf residual for %dx%d: %e", n, n, residual)
	}
	b.ReportMetric(residual, "max_abs_err")
	b.ReportMetric(residual/scicompMachEps, "err_mach_eps")
}

func BenchmarkPivotedLU_64x64(b *testing.B) {
	runBenchPivotedLU(b, 64)
}

func BenchmarkPivotedLU_128x128(b *testing.B) {
	runBenchPivotedLU(b, 128)
}

func runBenchCholesky(b *testing.B, n int) {
	sys := makeBenchSPDSystem(n, int64(2000+n))
	var (
		lastChol *CholeskyDecomposition
		lastX    []float64
		err      error
	)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lastChol, err = DecomposeCholesky(sys.A)
		if err != nil {
			b.Fatalf("DecomposeCholesky(%dx%d): %v", n, n, err)
		}
		lastX, _, err = lastChol.Solve(sys.b)
		if err != nil {
			b.Fatalf("Cholesky.Solve(%dx%d): %v", n, n, err)
		}
	}
	b.StopTimer()

	_ = lastX
	residual := residualCholeskyFrob(lastChol.L, sys.A)
	if residual > 1e-10 {
		b.Fatalf("excessive Cholesky ||LL^T-A||_F residual for %dx%d: %e", n, n, residual)
	}
	b.ReportMetric(residual, "max_abs_err")
	b.ReportMetric(residual/scicompMachEps, "err_mach_eps")
}

func BenchmarkCholesky_64x64(b *testing.B) {
	runBenchCholesky(b, 64)
}

func BenchmarkCholesky_128x128(b *testing.B) {
	runBenchCholesky(b, 128)
}

func runBenchHouseholderQR(b *testing.B, n int) {
	sys := makeBenchNonsingularSystem(n, int64(3000+n))
	var (
		lastQR *QRDecomposition
		lastX  []float64
		err    error
	)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lastQR, err = DecomposeQR(sys.A, true)
		if err != nil {
			b.Fatalf("DecomposeQR(%dx%d): %v", n, n, err)
		}
		lastX, _, err = lastQR.SolveLeastSquares(sys.b)
		if err != nil {
			b.Fatalf("QR.SolveLeastSquares(%dx%d): %v", n, n, err)
		}
	}
	b.StopTimer()

	_ = lastX
	residual := residualOrthogonalityFrob(lastQR.Q)
	if residual > 1e-10 {
		b.Fatalf("excessive Householder QR ||Q^TQ-I||_F orthogonality error for %dx%d: %e", n, n, residual)
	}
	b.ReportMetric(residual, "max_abs_err")
	b.ReportMetric(residual/scicompMachEps, "err_mach_eps")
}

func BenchmarkHouseholderQR_64x64(b *testing.B) {
	runBenchHouseholderQR(b, 64)
}

func BenchmarkHouseholderQR_128x128(b *testing.B) {
	runBenchHouseholderQR(b, 128)
}

func runBenchGolubKahanSVD(b *testing.B, n int) {
	sys := makeBenchNonsingularSystem(n, int64(4000+n))
	var (
		lastSVD *SVDDecomposition
		err     error
	)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lastSVD, err = DecomposeSVD(sys.A)
		if err != nil {
			b.Fatalf("DecomposeSVD(%dx%d): %v", n, n, err)
		}
	}
	b.StopTimer()

	residual := residualSVDFrob(lastSVD.U, lastSVD.S, lastSVD.Vt, sys.A)
	if residual > 1e-10 {
		b.Fatalf("excessive SVD ||USV^T-A||_F reconstruction error for %dx%d: %e", n, n, residual)
	}
	b.ReportMetric(residual, "max_abs_err")
	b.ReportMetric(residual/scicompMachEps, "err_mach_eps")
}

func BenchmarkGolubKahanSVD_64x64(b *testing.B) {
	runBenchGolubKahanSVD(b, 64)
}

func BenchmarkGolubKahanSVD_128x128(b *testing.B) {
	runBenchGolubKahanSVD(b, 128)
}

func BenchmarkBatchLinearSolve_64x64_Sequential(b *testing.B) {
	const batchCount = 16
	systems := make([]benchLinearSystem, batchCount)
	for k := 0; k < batchCount; k++ {
		systems[k] = makeBenchNonsingularSystem(64, int64(5000+k))
	}

	solutions := make([][]float64, batchCount)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := i & (batchCount - 1)
		sys := systems[idx]
		lu, err := DecomposeLU(sys.A)
		if err != nil {
			b.Fatalf("DecomposeLU batch[%d]: %v", idx, err)
		}
		x, _, err := lu.Solve(sys.b)
		if err != nil {
			b.Fatalf("LU.Solve batch[%d]: %v", idx, err)
		}
		solutions[idx] = x
	}
	b.StopTimer()

	maxRes := 0.0
	for k := 0; k < batchCount; k++ {
		if solutions[k] == nil {
			continue
		}
		if r := residualAxMinusBInf(systems[k].A, solutions[k], systems[k].b); r > maxRes {
			maxRes = r
		}
	}
	if maxRes > 1e-10 {
		b.Fatalf("excessive sequential batch ||Ax-b||_inf residual: %e", maxRes)
	}
	b.ReportMetric(maxRes, "max_abs_err")
}

func BenchmarkBatchLinearSolve_64x64_Parallel(b *testing.B) {
	const batchCount = 16
	systems := make([]benchLinearSystem, batchCount)
	for k := 0; k < batchCount; k++ {
		systems[k] = makeBenchNonsingularSystem(64, int64(5000+k))
	}

	var seq atomic.Uint64
	var maxResBits atomic.Uint64

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		var (
			lastIdx int = -1
			lastX   []float64
		)
		for pb.Next() {
			idx := int(seq.Add(1)-1) & (batchCount - 1)
			sys := systems[idx]
			lu, err := DecomposeLU(sys.A)
			if err != nil {
				b.Fatalf("DecomposeLU parallel batch[%d]: %v", idx, err)
			}
			x, _, err := lu.Solve(sys.b)
			if err != nil {
				b.Fatalf("LU.Solve parallel batch[%d]: %v", idx, err)
			}
			lastIdx = idx
			lastX = x
		}
		if lastIdx >= 0 && lastX != nil {
			r := residualAxMinusBInf(systems[lastIdx].A, lastX, systems[lastIdx].b)
			atomicUpdateMaxFloat64(&maxResBits, r)
		}
	})
	b.StopTimer()

	maxRes := math.Float64frombits(maxResBits.Load())
	if maxRes > 1e-10 {
		b.Fatalf("excessive parallel batch ||Ax-b||_inf residual: %e", maxRes)
	}
	b.ReportMetric(maxRes, "max_abs_err")
}

func BenchmarkPrefactoredBatchSolve_128x128_Sequential(b *testing.B) {
	const rhsCount = 16
	base := makeBenchNonsingularSystem(128, 6128)
	lu, err := DecomposeLU(base.A)
	if err != nil {
		b.Fatalf("DecomposeLU(128x128): %v", err)
	}
	rhsBatch := make([][]float64, rhsCount)
	for k := 0; k < rhsCount; k++ {
		alt := makeBenchNonsingularSystem(128, int64(6200+k))
		rhs := make([]float64, 128)
		for i := 0; i < 128; i++ {
			var sum float64
			for j := 0; j < 128; j++ {
				sum += base.A[i][j] * alt.xTrue[j]
			}
			rhs[i] = sum
		}
		rhsBatch[k] = rhs
	}

	var (
		lastIdx int
		lastX   []float64
	)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := i & (rhsCount - 1)
		x, _, solveErr := lu.Solve(rhsBatch[idx])
		if solveErr != nil {
			b.Fatalf("LU.Solve rhs[%d]: %v", idx, solveErr)
		}
		lastIdx = idx
		lastX = x
	}
	b.StopTimer()

	res := residualAxMinusBInf(base.A, lastX, rhsBatch[lastIdx])
	if res > 1e-10 {
		b.Fatalf("excessive prefactored sequential ||Ax-b||_inf residual: %e", res)
	}
	b.ReportMetric(res, "max_abs_err")
}

func BenchmarkPrefactoredBatchSolve_128x128_Parallel(b *testing.B) {
	const rhsCount = 16
	base := makeBenchNonsingularSystem(128, 6128)
	lu, err := DecomposeLU(base.A)
	if err != nil {
		b.Fatalf("DecomposeLU(128x128): %v", err)
	}
	rhsBatch := make([][]float64, rhsCount)
	for k := 0; k < rhsCount; k++ {
		alt := makeBenchNonsingularSystem(128, int64(6200+k))
		rhs := make([]float64, 128)
		for i := 0; i < 128; i++ {
			var sum float64
			for j := 0; j < 128; j++ {
				sum += base.A[i][j] * alt.xTrue[j]
			}
			rhs[i] = sum
		}
		rhsBatch[k] = rhs
	}

	var seq atomic.Uint64
	var maxResBits atomic.Uint64

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		var (
			lastIdx int = -1
			lastX   []float64
		)
		for pb.Next() {
			idx := int(seq.Add(1)-1) & (rhsCount - 1)
			x, _, solveErr := lu.Solve(rhsBatch[idx])
			if solveErr != nil {
				b.Fatalf("LU.Solve parallel rhs[%d]: %v", idx, solveErr)
			}
			lastIdx = idx
			lastX = x
		}
		if lastIdx >= 0 && lastX != nil {
			r := residualAxMinusBInf(base.A, lastX, rhsBatch[lastIdx])
			atomicUpdateMaxFloat64(&maxResBits, r)
		}
	})
	b.StopTimer()

	res := math.Float64frombits(maxResBits.Load())
	if res > 1e-10 {
		b.Fatalf("excessive prefactored parallel ||Ax-b||_inf residual: %e", res)
	}
	b.ReportMetric(res, "max_abs_err")
}
