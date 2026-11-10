package tensor

import (
	"fmt"
	"math"
	"sort"
)

// TensorRPCADecompositionReport summarizes Robust Principal Component Analysis (RPCA)
// via Principal Component Pursuit (min ||L||_* + lambda ||S||_1 s.t. M = L + S) in primitives/tensor.
type TensorRPCADecompositionReport struct {
	Rows                             int         `json:"rows"`
	Cols                             int         `json:"cols"`
	Lambda                           float64     `json:"lambda"`
	Iterations                       int         `json:"iterations"`
	LowRank                          [][]float64 `json:"low_rank"`
	Sparse                           [][]float64 `json:"sparse"`
	RecoveredRank                    int         `json:"recovered_rank"`
	SparseSupportSize                int         `json:"sparse_support_size"`
	NuclearNormL                     float64     `json:"nuclear_norm_l"`
	L1NormS                          float64     `json:"l1_norm_s"`
	RelativePrimalResidual           float64     `json:"relative_primal_residual"`
	RelativeDualityGap               float64     `json:"relative_duality_gap"`
	PrimalFeasibilityVerified        bool        `json:"primal_feasibility_verified"`
	KKTSubdifferentialVerified       bool        `json:"kkt_subdifferential_verified"`
	StrongDualityCertificateVerified bool        `json:"strong_duality_certificate_verified"`
}

func rpcaThinJacobiSVD(A [][]float64) ([][]float64, []float64, [][]float64) {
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
		uT, sT, vT := rpcaThinJacobiSVD(AT)
		return vT, sT, uT
	}

	W := make([][]float64, m)
	for i := 0; i < m; i++ {
		W[i] = make([]float64, n)
		copy(W[i], A[i])
	}
	V := make([][]float64, n)
	for j := 0; j < n; j++ {
		V[j] = make([]float64, n)
		V[j][j] = 1.0
	}

	for sweep := 0; sweep < 50; sweep++ {
		maxOff := 0.0
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				var alpha, beta, gamma float64
				for i := 0; i < m; i++ {
					wp, wq := W[i][p], W[i][q]
					alpha += wp * wp
					beta += wq * wq
					gamma += wp * wq
				}
				den := math.Sqrt(alpha * beta)
				if den <= 1e-30 || math.Abs(gamma) <= 1e-15*den {
					continue
				}
				if rel := math.Abs(gamma) / den; rel > maxOff {
					maxOff = rel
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
					wp, wq := W[i][p], W[i][q]
					W[i][p] = c*wp - s*wq
					W[i][q] = s*wp + c*wq
				}
				for i := 0; i < n; i++ {
					vp, vq := V[i][p], V[i][q]
					V[i][p] = c*vp - s*vq
					V[i][q] = s*vp + c*vq
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
	}

	rawS := make([]float64, n)
	ord := make([]int, n)
	for j := 0; j < n; j++ {
		var sq float64
		for i := 0; i < m; i++ {
			sq += W[i][j] * W[i][j]
		}
		rawS[j] = math.Sqrt(sq)
		ord[j] = j
	}
	sort.Slice(ord, func(a, b int) bool { return rawS[ord[a]] > rawS[ord[b]] })

	S := make([]float64, n)
	U := make([][]float64, m)
	for i := range U {
		U[i] = make([]float64, n)
	}
	sV := make([][]float64, n)
	for i := range sV {
		sV[i] = make([]float64, n)
	}
	for k, old := range ord {
		sig := rawS[old]
		S[k] = sig
		for i := 0; i < n; i++ {
			sV[i][k] = V[i][old]
		}
		if sig > 1e-14 {
			inv := 1.0 / sig
			for i := 0; i < m; i++ {
				U[i][k] = W[i][old] * inv
			}
		}
	}
	return U, S, sV
}

// DecomposeTensorRPCA decomposes a 2D observation matrix M = L + S into a low-rank component L
// and sparse outlier matrix S using IALM + Singular Value Thresholding inside primitives/tensor.
func DecomposeTensorRPCA(M [][]float64, lambda float64, maxIterations int) (TensorRPCADecompositionReport, error) {
	m := len(M)
	if m < 2 || len(M[0]) < 2 {
		return TensorRPCADecompositionReport{}, fmt.Errorf("tensor: matrix M must be at least 2x2")
	}
	n := len(M[0])
	var mSq, mInf float64
	for i := 0; i < m; i++ {
		if len(M[i]) != n {
			return TensorRPCADecompositionReport{}, fmt.Errorf("tensor: ragged matrix row %d", i)
		}
		for j := 0; j < n; j++ {
			v := M[i][j]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return TensorRPCADecompositionReport{}, fmt.Errorf("tensor: invalid entry M[%d][%d]", i, j)
			}
			mSq += v * v
			if av := math.Abs(v); av > mInf {
				mInf = av
			}
		}
	}
	mFrob := math.Sqrt(mSq)
	if lambda <= 0 {
		mx := m
		if n > mx {
			mx = n
		}
		lambda = 1.0 / math.Sqrt(float64(mx))
	}
	if maxIterations <= 0 {
		maxIterations = 600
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
		return TensorRPCADecompositionReport{
			Rows: m, Cols: n, Lambda: lambda, LowRank: L, Sparse: S,
			PrimalFeasibilityVerified:        true,
			KKTSubdifferentialVerified:       true,
			StrongDualityCertificateVerified: true,
		}, nil
	}

	_, sM, _ := rpcaThinJacobiSVD(M)
	normTwo := sM[0]
	dualInit := math.Max(normTwo, mInf/lambda)
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			Y[i][j] = M[i][j] / dualInit
		}
	}

	mu := 1.25 / normTwo
	muMax := mu * 1e7
	var recRank, iters int
	var nucNorm, relPrimal float64

	for iter := 1; iter <= maxIterations; iter++ {
		iters = iter
		invMu := 1.0 / mu
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				work[i][j] = M[i][j] - S[i][j] + invMu*Y[i][j]
			}
		}
		uW, sW, vW := rpcaThinJacobiSVD(work)
		recRank = 0
		nucNorm = 0
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				L[i][j] = 0
			}
		}
		for k, sig := range sW {
			sh := sig - invMu
			if sh > 1e-12 {
				recRank++
				nucNorm += sh
				for i := 0; i < m; i++ {
					uik := uW[i][k] * sh
					for j := 0; j < n; j++ {
						L[i][j] += uik * vW[j][k]
					}
				}
			}
		}

		threshS := lambda * invMu
		var diffSSq, resSq float64
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				x := M[i][j] - L[i][j] + invMu*Y[i][j]
				var sNew float64
				if x > threshS {
					sNew = x - threshS
				} else if x < -threshS {
					sNew = x + threshS
				}
				ds := sNew - S[i][j]
				diffSSq += ds * ds
				S[i][j] = sNew

				r := M[i][j] - L[i][j] - sNew
				resSq += r * r
				Y[i][j] += mu * r
			}
		}
		relPrimal = math.Sqrt(resSq) / mFrob
		dualChange := mu * math.Sqrt(diffSSq) / mFrob
		if relPrimal <= 1e-7 && dualChange <= 1e-5 {
			break
		}
		if dualChange < 1e-3 {
			mu = math.Min(mu*1.5, muMax)
		}
	}

	var l1S, yInf float64
	support := 0
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			av := math.Abs(S[i][j])
			l1S += av
			if av > 1e-7*mFrob {
				support++
			}
			if yv := math.Abs(Y[i][j]); yv > yInf {
				yInf = yv
			}
		}
	}
	_, sY, _ := rpcaThinJacobiSVD(Y)
	dualSpec := sY[0]
	dualInfRatio := yInf / lambda
	scale := math.Max(1.0, math.Max(dualSpec, dualInfRatio))
	var dualObj float64
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			dualObj += (Y[i][j] / scale) * M[i][j]
		}
	}
	primalObj := nucNorm + lambda*l1S
	relGap := math.Abs(primalObj-dualObj) / math.Max(1.0, primalObj)

	return TensorRPCADecompositionReport{
		Rows:                             m,
		Cols:                             n,
		Lambda:                           lambda,
		Iterations:                       iters,
		LowRank:                          L,
		Sparse:                           S,
		RecoveredRank:                    recRank,
		SparseSupportSize:                support,
		NuclearNormL:                     nucNorm,
		L1NormS:                          l1S,
		RelativePrimalResidual:           relPrimal,
		RelativeDualityGap:               relGap,
		PrimalFeasibilityVerified:        relPrimal <= 1e-5,
		KKTSubdifferentialVerified:       dualSpec <= 1.005 && dualInfRatio <= 1.005,
		StrongDualityCertificateVerified: relGap <= 2e-3,
	}, nil
}
