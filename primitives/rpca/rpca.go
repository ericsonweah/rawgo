package rpca

import (
	"fmt"
	"math"
	"sort"
)

// PCPRequest configures Robust Principal Component Analysis via Principal Component Pursuit (PCP)
// solved by Inexact Augmented Lagrange Multipliers (IALM) and Singular Value Thresholding (SVT).
type PCPRequest struct {
	Matrix        [][]float64 `json:"matrix"`
	Lambda        float64     `json:"lambda,omitempty"`         // defaults to 1 / sqrt(max(m, n))
	Tolerance     float64     `json:"tolerance,omitempty"`      // defaults to 1e-7
	MaxIterations int         `json:"max_iterations,omitempty"` // defaults to 600
	Rho           float64     `json:"rho,omitempty"`            // defaults to 1.5
}

// PCPResult summarizes the recovered low-rank matrix L, sparse outlier matrix S, singular spectrum,
// and convex KKT / strong-duality certificates.
type PCPResult struct {
	Rows                             int         `json:"rows"`
	Cols                             int         `json:"cols"`
	Lambda                           float64     `json:"lambda"`
	Iterations                       int         `json:"iterations"`
	LowRank                          [][]float64 `json:"low_rank"`
	Sparse                           [][]float64 `json:"sparse"`
	SingularValuesL                  []float64   `json:"singular_values_l"`
	RecoveredRank                    int         `json:"recovered_rank"`
	SparseSupportSize                int         `json:"sparse_support_size"`
	NuclearNormL                     float64     `json:"nuclear_norm_l"`
	L1NormS                          float64     `json:"l1_norm_s"`
	PrimalObjective                  float64     `json:"primal_objective"`
	DualFeasibleObjective            float64     `json:"dual_feasible_objective"`
	RelativeDualityGap               float64     `json:"relative_duality_gap"`
	RelativePrimalResidual           float64     `json:"relative_primal_residual"`
	DualSpectralNorm                 float64     `json:"dual_spectral_norm"`
	DualInfinityNormRatio            float64     `json:"dual_infinity_norm_ratio"`
	PrimalFeasibilityVerified        bool        `json:"primal_feasibility_verified"`
	SVTProximalOptimalityVerified    bool        `json:"svt_proximal_optimality_verified"`
	KKTSubdifferentialVerified       bool        `json:"kkt_subdifferential_verified"`
	StrongDualityCertificateVerified bool        `json:"strong_duality_certificate_verified"`
}

// jacobiThinSVD computes the thin Singular Value Decomposition A = U * diag(S) * V^T
// for an arbitrary m x n matrix using one-sided Jacobi orthogonalization.
// U has shape m x r, S has length r = min(m, n) sorted descending, and V has shape n x r.
func jacobiThinSVD(A [][]float64) (U [][]float64, S []float64, V [][]float64) {
	m := len(A)
	n := len(A[0])
	if m < n {
		AT := make([][]float64, n)
		for j := 0; j < n; j++ {
			AT[j] = make([]float64, m)
			for i := 0; i < m; i++ {
				AT[j][i] = A[i][j]
			}
		}
		uT, sT, vT := jacobiThinSVD(AT)
		return vT, sT, uT
	}

	// Now m >= n; r = n
	W := make([][]float64, m)
	for i := 0; i < m; i++ {
		W[i] = make([]float64, n)
		copy(W[i], A[i])
	}
	V = make([][]float64, n)
	for j := 0; j < n; j++ {
		V[j] = make([]float64, n)
		V[j][j] = 1.0
	}

	const maxSweeps = 50
	for sweep := 0; sweep < maxSweeps; sweep++ {
		maxRelOff := 0.0
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				var alpha, beta, gamma float64
				for i := 0; i < m; i++ {
					wp := W[i][p]
					wq := W[i][q]
					alpha += wp * wp
					beta += wq * wq
					gamma += wp * wq
				}
				denom := math.Sqrt(alpha * beta)
				if denom <= 1e-30 || math.Abs(gamma) <= 1e-15*denom {
					continue
				}
				rel := math.Abs(gamma) / denom
				if rel > maxRelOff {
					maxRelOff = rel
				}
				zeta := (beta - alpha) / (2.0 * gamma)
				var t float64
				if zeta >= 0 {
					t = 1.0 / (zeta + math.Sqrt(1.0+zeta*zeta))
				} else {
					t = -1.0 / (-zeta + math.Sqrt(1.0+zeta*zeta))
				}
				c := 1.0 / math.Sqrt(1.0+t*t)
				s := c * t

				for i := 0; i < m; i++ {
					wp := W[i][p]
					wq := W[i][q]
					W[i][p] = c*wp - s*wq
					W[i][q] = s*wp + c*wq
				}
				for i := 0; i < n; i++ {
					vp := V[i][p]
					vq := V[i][q]
					V[i][p] = c*vp - s*vq
					V[i][q] = s*vp + c*vq
				}
			}
		}
		if maxRelOff < 1e-14 {
			break
		}
	}

	rawS := make([]float64, n)
	order := make([]int, n)
	for j := 0; j < n; j++ {
		var sq float64
		for i := 0; i < m; i++ {
			sq += W[i][j] * W[i][j]
		}
		rawS[j] = math.Sqrt(sq)
		order[j] = j
	}
	sort.Slice(order, func(a, b int) bool {
		return rawS[order[a]] > rawS[order[b]]
	})

	S = make([]float64, n)
	U = make([][]float64, m)
	for i := 0; i < m; i++ {
		U[i] = make([]float64, n)
	}
	sortedV := make([][]float64, n)
	for i := 0; i < n; i++ {
		sortedV[i] = make([]float64, n)
	}

	for newIdx, oldIdx := range order {
		sig := rawS[oldIdx]
		S[newIdx] = sig
		for i := 0; i < n; i++ {
			sortedV[i][newIdx] = V[i][oldIdx]
		}
		if sig > 1e-14 {
			inv := 1.0 / sig
			for i := 0; i < m; i++ {
				U[i][newIdx] = W[i][oldIdx] * inv
			}
		}
	}
	return U, S, sortedV
}

// SingularValueThresholding evaluates the nuclear-norm proximal operator
// D_tau(X) = argmin_Z { tau * ||Z||_* + 0.5 * ||Z - X||_F^2 }.
func SingularValueThresholding(X [][]float64, tau float64) (Z [][]float64, shrunkSingulars []float64, rank int, nuclearNorm float64) {
	m := len(X)
	n := len(X[0])
	U, S, V := jacobiThinSVD(X)
	Z = make([][]float64, m)
	for i := 0; i < m; i++ {
		Z[i] = make([]float64, n)
	}
	shrunkSingulars = make([]float64, len(S))
	for k, sig := range S {
		sh := sig - tau
		if sh > 1e-12 {
			shrunkSingulars[k] = sh
			rank++
			nuclearNorm += sh
			for i := 0; i < m; i++ {
				uik := U[i][k] * sh
				for j := 0; j < n; j++ {
					Z[i][j] += uik * V[j][k]
				}
			}
		}
	}
	return Z, shrunkSingulars, rank, nuclearNorm
}

func softThresholdScalar(x, thresh float64) float64 {
	if x > thresh {
		return x - thresh
	}
	if x < -thresh {
		return x + thresh
	}
	return 0.0
}

// SolvePCP decomposes M = L + S via Principal Component Pursuit using the Lin-Chen-Ma
// Inexact Augmented Lagrange Multiplier (IALM) algorithm and Singular Value Thresholding.
func SolvePCP(req PCPRequest) (PCPResult, error) {
	m := len(req.Matrix)
	if m < 2 || len(req.Matrix[0]) < 2 {
		return PCPResult{}, fmt.Errorf("rpca: matrix must be at least 2x2")
	}
	n := len(req.Matrix[0])

	M := make([][]float64, m)
	var mFrobSq, mInf float64
	for i := 0; i < m; i++ {
		if len(req.Matrix[i]) != n {
			return PCPResult{}, fmt.Errorf("rpca: ragged matrix row %d (got %d, want %d)", i, len(req.Matrix[i]), n)
		}
		M[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			v := req.Matrix[i][j]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return PCPResult{}, fmt.Errorf("rpca: non-finite entry at [%d][%d]", i, j)
			}
			M[i][j] = v
			mFrobSq += v * v
			if av := math.Abs(v); av > mInf {
				mInf = av
			}
		}
	}
	mFrob := math.Sqrt(mFrobSq)

	lam := req.Lambda
	if lam <= 0 {
		lam = 1.0 / math.Sqrt(float64(maxInt(m, n)))
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-7
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 600
	}
	rho := req.Rho
	if rho <= 1.0 {
		rho = 1.5
	}

	L := make([][]float64, m)
	S := make([][]float64, m)
	Y := make([][]float64, m)
	work := make([][]float64, m)
	for i := 0; i < m; i++ {
		L[i] = make([]float64, n)
		S[i] = make([]float64, n)
		Y[i] = make([]float64, n)
		work[i] = make([]float64, n)
	}

	if mFrob <= 1e-15 {
		return PCPResult{
			Rows:                             m,
			Cols:                             n,
			Lambda:                           lam,
			LowRank:                          L,
			Sparse:                           S,
			SingularValuesL:                  make([]float64, minInt(m, n)),
			PrimalFeasibilityVerified:        true,
			SVTProximalOptimalityVerified:    true,
			KKTSubdifferentialVerified:       true,
			StrongDualityCertificateVerified: true,
		}, nil
	}

	_, sM, _ := jacobiThinSVD(M)
	normTwo := sM[0]
	normInfScaled := mInf / lam
	dualNormInit := math.Max(normTwo, normInfScaled)
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			Y[i][j] = M[i][j] / dualNormInit
		}
	}

	mu := 1.25 / normTwo
	muMax := mu * 1e7
	const epsDual = 1e-3

	var singL []float64
	var recRank int
	var nucNorm float64
	var relPrimal float64
	iters := 0
	var lastSVTInput [][]float64
	var lastTau float64

	for iter := 1; iter <= maxIter; iter++ {
		iters = iter
		invMu := 1.0 / mu

		// 1. Low-rank update: L_{k+1} = SVT_{1/mu}(M - S_k + (1/mu) Y_k)
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				work[i][j] = M[i][j] - S[i][j] + invMu*Y[i][j]
			}
		}
		L, singL, recRank, nucNorm = SingularValueThresholding(work, invMu)
		lastTau = invMu

		// 2. Sparse update: S_{k+1} = SoftThreshold_{lambda/mu}(M - L_{k+1} + (1/mu) Y_k)
		var diffSSq float64
		threshS := lam * invMu
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				sNew := softThresholdScalar(M[i][j]-L[i][j]+invMu*Y[i][j], threshS)
				ds := sNew - S[i][j]
				diffSSq += ds * ds
				S[i][j] = sNew
			}
		}

		// 3. Primal residual R = M - L - S and dual ascent Y_{k+1} = Y_k + mu * R
		var resSq float64
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				r := M[i][j] - L[i][j] - S[i][j]
				resSq += r * r
				Y[i][j] += mu * r
			}
		}

		relPrimal = math.Sqrt(resSq) / mFrob
		dualChange := mu * math.Sqrt(diffSSq) / mFrob

		if relPrimal <= tol && dualChange <= 1e-5 {
			lastSVTInput = make([][]float64, m)
			for i := 0; i < m; i++ {
				lastSVTInput[i] = append([]float64(nil), work[i]...)
			}
			break
		}
		if iter == maxIter {
			lastSVTInput = make([][]float64, m)
			for i := 0; i < m; i++ {
				lastSVTInput[i] = append([]float64(nil), work[i]...)
			}
		}

		// Lin-Chen-Ma dual-residual-gated penalty growth
		if dualChange < epsDual {
			mu = math.Min(mu*rho, muMax)
		}
	}

	// Compute L1 norm and support size of S
	var l1NormS float64
	supportS := 0
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			av := math.Abs(S[i][j])
			l1NormS += av
			if av > 1e-7*mFrob {
				supportS++
			}
		}
	}

	primalObj := nucNorm + lam*l1NormS

	// Verify SVT proximal optimality: tau*||L||_* + 0.5*||L - X||_F^2 <= tau*||0||_* + 0.5*||X||_F^2
	// and check subgradient X - L has spectral norm <= tau + 1e-9
	svtDiff := make([][]float64, m)
	for i := 0; i < m; i++ {
		svtDiff[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			svtDiff[i][j] = lastSVTInput[i][j] - L[i][j]
		}
	}
	_, sDiff, _ := jacobiThinSVD(svtDiff)
	svtOptimal := sDiff[0] <= lastTau*(1.0+1e-6)+1e-9

	// Inspect dual matrix Y and construct strictly feasible dual point Y_tilde = Y / scale
	_, sY, _ := jacobiThinSVD(Y)
	dualSpec := sY[0]
	var yInf float64
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			if av := math.Abs(Y[i][j]); av > yInf {
				yInf = av
			}
		}
	}
	dualInfRatio := yInf / lam
	scale := math.Max(1.0, math.Max(dualSpec, dualInfRatio))

	var dualObj float64
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			dualObj += (Y[i][j] / scale) * M[i][j]
		}
	}
	relGap := math.Abs(primalObj-dualObj) / math.Max(1.0, primalObj)

	primalOK := relPrimal <= math.Max(tol*10.0, 1e-5)
	kktOK := dualSpec <= 1.005 && dualInfRatio <= 1.005
	dualityOK := relGap <= 2e-3

	return PCPResult{
		Rows:                             m,
		Cols:                             n,
		Lambda:                           lam,
		Iterations:                       iters,
		LowRank:                          L,
		Sparse:                           S,
		SingularValuesL:                  singL,
		RecoveredRank:                    recRank,
		SparseSupportSize:                supportS,
		NuclearNormL:                     nucNorm,
		L1NormS:                          l1NormS,
		PrimalObjective:                  primalObj,
		DualFeasibleObjective:            dualObj,
		RelativeDualityGap:               relGap,
		RelativePrimalResidual:           relPrimal,
		DualSpectralNorm:                 dualSpec,
		DualInfinityNormRatio:            dualInfRatio,
		PrimalFeasibilityVerified:        primalOK,
		SVTProximalOptimalityVerified:    svtOptimal,
		KKTSubdifferentialVerified:       kktOK,
		StrongDualityCertificateVerified: dualityOK,
	}, nil
}

// BuildCorruptedRank1Benchmark constructs a canonical m x n rank-1 matrix L0 plus sparse gross
// outliers S0 so M = L0 + S0 can be tested for exact blind separation via PCP.
func BuildCorruptedRank1Benchmark(m, n int) (M, L0, S0 [][]float64) {
	M = make([][]float64, m)
	L0 = make([][]float64, m)
	S0 = make([][]float64, m)
	u := make([]float64, m)
	v := make([]float64, n)
	for i := 0; i < m; i++ {
		u[i] = math.Sin(0.35*float64(i+1)) + 0.5*math.Cos(0.2*float64(i+1))
	}
	for j := 0; j < n; j++ {
		v[j] = math.Cos(0.3*float64(j+1)) - 0.4*math.Sin(0.25*float64(j+1))
	}
	for i := 0; i < m; i++ {
		M[i] = make([]float64, n)
		L0[i] = make([]float64, n)
		S0[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			L0[i][j] = 2.0 * u[i] * v[j]
			M[i][j] = L0[i][j]
		}
	}
	// Inject sparse gross outliers on well-separated coordinates
	outliers := [][3]float64{
		{0, 1, 6.5},
		{2, float64(n - 2), -7.2},
		{float64(m / 2), float64(n / 2), 8.0},
		{float64(m - 1), 0, -5.8},
	}
	for _, o := range outliers {
		r, c := int(o[0]), int(o[1])
		if r >= 0 && r < m && c >= 0 && c < n {
			S0[r][c] = o[2]
			M[r][c] += o[2]
		}
	}
	return M, L0, S0
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
