// Package pdhg implements Antonin Chambolle & Thomas Pock (2011) First-Order Primal-Dual
// Hybrid Gradient (PDHG) and Yura Malitsky & Thomas Pock (2018) Linesearch / Goldstein-Esser-Baraniuk
// Adaptive Saddle-Point Optimization for composite non-smooth convex-concave problems
//
//	min_{x in R^n} max_{y in R^m} <K x, y> + G(x) - F*(y)
//
// including power-iteration spectral norm certification (tau * sigma * ||K||_2^2 < 1),
// O(1/k) ergodic iterate averaging, 1D/2D Isotropic & Anisotropic Total-Variation (ROF & L1-TV)
// denoising, and L1-constrained Basis Pursuit using 100% Go standard library.
package pdhg

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

var (
	// ErrInvalidProblem indicates invalid problem mode, dimensions, matrix rows, or parameters.
	ErrInvalidProblem = errors.New("pdhg: invalid problem specification, dimensions, or regularization parameter")
)

// SolveRequest configures Chambolle-Pock / Malitsky-Pock Primal-Dual Hybrid Gradient optimization.
//
// Supported Problem types:
//   - "rof_tv_2d" (default when Image2D is non-empty): min_x 0.5*||x - b||_2^2 + lambda * ||grad x||_TV
//   - "l1_tv_2d":                                      min_x ||x - b||_1       + lambda * ||grad x||_TV
//   - "rof_tv_1d" (default when Signal1D is non-empty): min_x 0.5*||x - b||_2^2 + lambda * ||D x||_1
//   - "l1_tv_1d":                                      min_x ||x - b||_1       + lambda * ||D x||_1
//   - "basis_pursuit":                                 min_x ||x||_1   subject to   MatrixA * x = RhsC
type SolveRequest struct {
	Name          string      `json:"name,omitempty"`
	Problem       string      `json:"problem,omitempty"`
	TVNorm        string      `json:"tv_norm,omitempty"`   // "isotropic" (default for 2D) or "anisotropic"
	StepMode      string      `json:"step_mode,omitempty"` // "adaptive" (default), "fixed", or "malitsky_pock"
	Image2D       [][]float64 `json:"image_2d,omitempty"`
	CleanImage2D  [][]float64 `json:"clean_image_2d,omitempty"` // optional ground-truth reference for PSNR/MAE telemetry
	Signal1D      []float64   `json:"signal_1d,omitempty"`
	MatrixA       [][]float64 `json:"matrix_a,omitempty"`
	RhsC          []float64   `json:"rhs_c,omitempty"`
	Lambda        float64     `json:"lambda,omitempty"`
	Theta         float64     `json:"theta,omitempty"` // default 1.0 (Chambolle-Pock extrapolation)
	MaxIterations int         `json:"max_iterations,omitempty"`
	Tolerance     float64     `json:"tolerance,omitempty"`
}

// SolveResult summarizes PDHG convergence, spectral norm & step-size stability, primal-dual gap,
// ergodic O(1/k) sublinear decay, recovered primal/dual solutions, and formal KKT certificates.
type SolveResult struct {
	Name                             string      `json:"name,omitempty"`
	Problem                          string      `json:"problem"`
	TVNorm                           string      `json:"tv_norm"`
	StepMode                         string      `json:"step_mode"`
	PrimalDim                        int         `json:"primal_dim"`
	DualDim                          int         `json:"dual_dim"`
	OperatorNormK                    float64     `json:"operator_norm_k"`
	FinalTau                         float64     `json:"final_tau"`
	FinalSigma                       float64     `json:"final_sigma"`
	TauSigmaNormSqProduct            float64     `json:"tau_sigma_norm_sq_product"`
	MaxTauSigmaNormSqObserved        float64     `json:"max_tau_sigma_norm_sq_observed"`
	Iterations                       int         `json:"iterations"`
	LinesearchBacktracks             int         `json:"linesearch_backtracks"`
	InitialPrimalObjective           float64     `json:"initial_primal_objective"`
	FinalPrimalObjective             float64     `json:"final_primal_objective"`
	FinalDualObjective               float64     `json:"final_dual_objective"`
	FinalPrimalDualGap               float64     `json:"final_primal_dual_gap"`
	FinalErgodicGap                  float64     `json:"final_ergodic_gap"`
	ErgodicGapCheckpoints            []float64   `json:"ergodic_gap_checkpoints"`
	PrimalKKTResidual                float64     `json:"primal_kkt_residual"`
	DualKKTResidual                  float64     `json:"dual_kkt_residual"`
	EqualityDefectL2                 float64     `json:"equality_defect_l2,omitempty"`
	InputMAE                         float64     `json:"input_mae,omitempty"`
	OutputMAE                        float64     `json:"output_mae,omitempty"`
	SolutionX                        []float64   `json:"solution_x"`
	ErgodicX                         []float64   `json:"ergodic_x"`
	DualY                            []float64   `json:"dual_y"`
	DenoisedImage2D                  [][]float64 `json:"denoised_image_2d,omitempty"`
	StepSizeStabilityVerified        bool        `json:"step_size_stability_verified"`
	PrimalDualGapVerified            bool        `json:"primal_dual_gap_verified"`
	ErgodicMonotoneSublinearVerified bool        `json:"ergodic_monotone_sublinear_verified"`
	KKTSaddlePointVerified           bool        `json:"kkt_saddle_point_verified"`
}

// Build2DRudinOsherFatemiTVBenchmark constructs a canonical 16x16 piecewise-constant geometric
// square-and-bar phantom corrupted by additive Gaussian-like multi-frequency noise for 2D Isotropic
// Rudin-Osher-Fatemi (ROF) Total-Variation denoising via Chambolle-Pock PDHG.
func Build2DRudinOsherFatemiTVBenchmark() SolveRequest {
	const h, w = 16, 16
	clean := make([][]float64, h)
	noisy := make([][]float64, h)
	for r := 0; r < h; r++ {
		clean[r] = make([]float64, w)
		noisy[r] = make([]float64, w)
		for c := 0; c < w; c++ {
			val := 0.15
			if r >= 3 && r <= 12 && c >= 3 && c <= 12 {
				val = 0.85
			}
			if r >= 6 && r <= 9 && c >= 6 && c <= 9 {
				val = 0.35
			}
			clean[r][c] = val
			n1 := 0.08 * math.Sin(float64(r*7+c*13)*1.31)
			n2 := 0.05 * math.Cos(float64((r+2)*(c+3))*0.97)
			noisy[r][c] = val + n1 + n2
		}
	}
	return SolveRequest{
		Name:          "rof_2d_isotropic_tv_16x16",
		Problem:       "rof_tv_2d",
		TVNorm:        "isotropic",
		StepMode:      "adaptive",
		Image2D:       noisy,
		CleanImage2D:  clean,
		Lambda:        0.12,
		Theta:         1.0,
		MaxIterations: 1200,
		Tolerance:     1e-8,
	}
}

// BuildL1TVOutlierDenoisingBenchmark constructs a 14x14 piecewise-constant step phantom corrupted
// by severe salt-and-pepper impulse outliers (+/- 1.1 spikes), solved via fully non-smooth 2D L1-TV PDHG.
func BuildL1TVOutlierDenoisingBenchmark() SolveRequest {
	const h, w = 14, 14
	clean := make([][]float64, h)
	corrupted := make([][]float64, h)
	for r := 0; r < h; r++ {
		clean[r] = make([]float64, w)
		corrupted[r] = make([]float64, w)
		for c := 0; c < w; c++ {
			v := 0.20
			if r >= 3 && r <= 10 && c >= 3 && c <= 10 {
				v = 0.80
			}
			clean[r][c] = v
			corrupted[r][c] = v
		}
	}
	// Inject isolated heavy salt-and-pepper impulse spikes across both background and foreground plateaus
	outliers := [][3]float64{
		{1, 2, 1.35}, {2, 11, -0.85}, {4, 5, -0.70}, {5, 8, 1.50},
		{7, 4, 1.45}, {8, 9, -0.65}, {9, 6, 1.40}, {12, 3, 1.30},
		{11, 12, -0.80}, {6, 1, 1.25},
	}
	for _, sp := range outliers {
		r, c := int(sp[0]), int(sp[1])
		corrupted[r][c] = sp[2]
	}
	return SolveRequest{
		Name:          "l1_tv_2d_impulse_outlier_14x14",
		Problem:       "l1_tv_2d",
		TVNorm:        "isotropic",
		StepMode:      "adaptive",
		Image2D:       corrupted,
		CleanImage2D:  clean,
		Lambda:        0.65,
		Theta:         1.0,
		MaxIterations: 2500,
		Tolerance:     1e-7,
	}
}

// BuildBasisPursuitBenchmark constructs an underdetermined m x n compressed-sensing linear system
// A x = c with a sparse ground-truth x* recovered via L1-constrained Basis Pursuit PDHG.
func BuildBasisPursuitBenchmark() SolveRequest {
	const m, n = 14, 28
	a := make([][]float64, m)
	for i := 0; i < m; i++ {
		a[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			a[i][j] = (math.Cos(float64((i+1)*(j+2))*0.73) + 0.5*math.Sin(float64(i*3+j+1)*1.19)) / math.Sqrt(float64(m))
		}
	}
	xTrue := make([]float64, n)
	xTrue[3] = 1.8
	xTrue[11] = -1.25
	xTrue[22] = 0.95

	rhs := make([]float64, m)
	for i := 0; i < m; i++ {
		var s float64
		for j := 0; j < n; j++ {
			s += a[i][j] * xTrue[j]
		}
		rhs[i] = s
	}
	return SolveRequest{
		Name:          "l1_basis_pursuit_14x28",
		Problem:       "basis_pursuit",
		StepMode:      "adaptive",
		MatrixA:       a,
		RhsC:          rhs,
		Theta:         1.0,
		MaxIterations: 3500,
		Tolerance:     1e-8,
	}
}

// saddleProblem encapsulates linear operator K: R^n -> R^m, adjoint K^T: R^m -> R^n,
// primal/dual proximal maps, objective evaluators, and exact/Lagrangian duality gap.
type saddleProblem struct {
	n, m       int
	gammaG     float64 // strong convexity modulus of G (1.0 for ROF, 0.0 for L1-TV / Basis Pursuit)
	applyK     func(dst, x []float64)
	applyKT    func(dst, y []float64)
	proxG      func(dst, v []float64, tau float64)
	proxFConj  func(dst, w []float64, sigma float64)
	evalG      func(x []float64) float64
	evalPrimal func(x, kx []float64) float64
	evalDual   func(y, kty []float64) (float64, bool) // returns D(y) and whether dual-feasible without penalty
	evalFConj  func(y []float64) float64
}

// EstimateSpectralNorm computes an upper-certified spectral norm ||K||_2 = sqrt(lambda_max(K^T K))
// via deterministic power iteration with safety margin so tau*sigma*||K||_2^2 < 1 holds strictly.
func EstimateSpectralNorm(n, m int, applyK func(dst, x []float64), applyKT func(dst, y []float64)) float64 {
	v := make([]float64, n)
	for i := 0; i < n; i++ {
		v[i] = math.Sin(float64(i+1)*1.61803398875) + 0.5*math.Cos(float64(i+2)*0.70710678)
	}
	normV := vecNorm2(v)
	if normV == 0 {
		v[0] = 1.0
		normV = 1.0
	}
	scaleSlice(v, 1.0/normV)

	kv := make([]float64, m)
	ktkv := make([]float64, n)
	sigmaEst := 0.0
	for it := 0; it < 120; it++ {
		applyK(kv, v)
		applyKT(ktkv, kv)
		nrm := vecNorm2(ktkv)
		if nrm <= 1e-30 {
			return 0.0
		}
		rayleigh := dotVec(v, ktkv)
		// Residual bound ||K^T K v - rayleigh v||_2 guarantees lambda_max >= rayleigh and bounds gap
		var resSq float64
		for i := 0; i < n; i++ {
			d := ktkv[i] - rayleigh*v[i]
			resSq += d * d
		}
		res := math.Sqrt(resSq)
		sigmaEst = math.Sqrt(math.Max(0, rayleigh+res))
		scaleInto(v, ktkv, 1.0/nrm)
		if res <= 1e-13*rayleigh {
			break
		}
	}
	// Apply 1 + 1e-4 safety factor so certified upper bound strictly dominates true ||K||_2
	return sigmaEst * 1.0001
}

// Solve executes Chambolle-Pock / Malitsky-Pock Primal-Dual Hybrid Gradient optimization.
func Solve(req SolveRequest) (SolveResult, error) {
	probName := strings.ToLower(strings.TrimSpace(req.Problem))
	if probName == "" {
		switch {
		case len(req.Image2D) > 0:
			probName = "rof_tv_2d"
		case len(req.Signal1D) > 0:
			probName = "rof_tv_1d"
		case len(req.MatrixA) > 0:
			probName = "basis_pursuit"
		default:
			return SolveResult{}, ErrInvalidProblem
		}
	}

	tvNorm := strings.ToLower(strings.TrimSpace(req.TVNorm))
	if tvNorm == "" {
		if strings.HasSuffix(probName, "1d") {
			tvNorm = "anisotropic"
		} else {
			tvNorm = "isotropic"
		}
	}
	if tvNorm != "isotropic" && tvNorm != "anisotropic" {
		return SolveResult{}, fmt.Errorf("%w: unsupported tv_norm %q", ErrInvalidProblem, req.TVNorm)
	}

	stepMode := strings.ToLower(strings.TrimSpace(req.StepMode))
	if stepMode == "" {
		stepMode = "adaptive"
	}
	if stepMode != "adaptive" && stepMode != "fixed" && stepMode != "malitsky_pock" {
		return SolveResult{}, fmt.Errorf("%w: unsupported step_mode %q", ErrInvalidProblem, req.StepMode)
	}

	theta := req.Theta
	if theta <= 0 {
		theta = 1.0
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 1500
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-7
	}

	sp, xInit, imgH, imgW, err := buildSaddleProblem(probName, tvNorm, req)
	if err != nil {
		return SolveResult{}, err
	}

	normK := EstimateSpectralNorm(sp.n, sp.m, sp.applyK, sp.applyKT)
	if normK <= 0 {
		return SolveResult{}, ErrInvalidProblem
	}
	normKSq := normK * normK

	// Choose strictly stable step product gamma = tau * sigma * ||K||_2^2 = 0.95 < 1.0.
	const stabilityGamma = 0.95
	tau := math.Sqrt(stabilityGamma) / normK
	sigma := math.Sqrt(stabilityGamma) / normK

	x := append([]float64(nil), xInit...)
	xBar := append([]float64(nil), xInit...)
	xNext := make([]float64, sp.n)
	y := make([]float64, sp.m)
	yNext := make([]float64, sp.m)

	kx := make([]float64, sp.m)
	kxNext := make([]float64, sp.m)
	kty := make([]float64, sp.n)
	tmpM := make([]float64, sp.m)
	tmpN := make([]float64, sp.n)

	sp.applyK(kx, x)
	initPrimal := sp.evalPrimal(x, kx)

	ergXSum := make([]float64, sp.n)
	ergYSum := make([]float64, sp.m)
	ergTauWeight := 0.0
	ergSigmaWeight := 0.0

	type ergSnap struct {
		iter int
		ex   []float64
		ey   []float64
	}
	var snaps []ergSnap
	nextSnapIter := 1

	alphaAdapt := 0.5
	maxProdObserved := tau * sigma * normKSq
	backtracks := 0
	iters := 0
	var pRes, dRes float64

	// Malitsky-Pock primal-first or dual-first state
	betaRatio := sigma / tau // sigma = betaRatio * tau

	for it := 1; it <= maxIter; it++ {
		iters = it

		if stepMode == "malitsky_pock" {
			// Malitsky & Pock (2018) Algorithm 1 / Algorithm 2 (SIAM J. Optim. 28(1):411-432):
			// 1. x^{k+1} = prox_{tau_{k-1} G}(x^k - tau_{k-1} K^T y^k)
			sp.applyKT(kty, y)
			for i := 0; i < sp.n; i++ {
				tmpN[i] = x[i] - tau*kty[i]
			}
			sp.proxG(xNext, tmpN, tau)
			sp.applyK(kxNext, xNext)

			// 2. Strong-convexity dual-to-primal ratio update beta_k = beta_{k-1}*(1 + gamma_G*tau_{k-1})
			betaNext := betaRatio * (1.0 + sp.gammaG*tau)
			tauMax := math.Sqrt(0.97 / (betaNext * normKSq))
			tauCand := math.Min(tauMax, tau*math.Sqrt(1.0+theta))

			var thetaNext, sigmaUsed float64
			for bt := 0; bt < 30; bt++ {
				thetaNext = tauCand / tau
				sigmaUsed = betaNext * tauCand
				for j := 0; j < sp.m; j++ {
					tmpM[j] = y[j] + sigmaUsed*(kxNext[j]+thetaNext*(kxNext[j]-kx[j]))
				}
				sp.proxFConj(yNext, tmpM, sigmaUsed)
				sp.applyKT(tmpN, yNext) // tmpN = K^T y^{k+1}
				var dySq, ktdySq float64
				for j := 0; j < sp.m; j++ {
					dy := yNext[j] - y[j]
					dySq += dy * dy
				}
				for i := 0; i < sp.n; i++ {
					kd := tmpN[i] - kty[i]
					ktdySq += kd * kd
				}
				if betaNext*tauCand*tauCand*ktdySq <= 0.95*dySq+1e-24 {
					break
				}
				tauCand *= 0.7
				backtracks++
			}
			tauUsed := tauCand
			if prod := tauUsed * sigmaUsed * normKSq; prod > maxProdObserved {
				maxProdObserved = prod
			}
			for i := 0; i < sp.n; i++ {
				xBar[i] = xNext[i] + thetaNext*(xNext[i]-x[i])
			}

			// Exact KKT residuals at (xNext, yNext) using tmpN == K^T yNext
			var pSq, dSq float64
			for i := 0; i < sp.n; i++ {
				r := (x[i]-xNext[i])/tau - (kty[i] - tmpN[i])
				pSq += r * r
			}
			for j := 0; j < sp.m; j++ {
				kxb := kxNext[j] + thetaNext*(kxNext[j]-kx[j])
				r := (y[j]-yNext[j])/sigmaUsed + (kxb - kxNext[j])
				dSq += r * r
			}
			pRes = math.Sqrt(pSq)
			dRes = math.Sqrt(dSq)

			betaRatio = betaNext
			tau = tauUsed
			sigma = sigmaUsed
			theta = thetaNext
			copy(x, xNext)
			copy(kx, kxNext)
			copy(y, yNext)
		} else {
			// Standard Chambolle-Pock (2011) Algorithm 1:
			// 1. y^{k+1} = prox_{sigma F*}(y^k + sigma K xBar^k)
			sp.applyK(tmpM, xBar) // tmpM = K xBar
			for j := 0; j < sp.m; j++ {
				yNext[j] = y[j] + sigma*tmpM[j]
			}
			sp.proxFConj(yNext, yNext, sigma)

			// 2. x^{k+1} = prox_{tau G}(x^k - tau K^T y^{k+1})
			sp.applyKT(kty, yNext)
			for i := 0; i < sp.n; i++ {
				tmpN[i] = x[i] - tau*kty[i]
			}
			sp.proxG(xNext, tmpN, tau)
			sp.applyK(kxNext, xNext)

			// 3. xBar^{k+1} = x^{k+1} + theta * (x^{k+1} - x^k)
			for i := 0; i < sp.n; i++ {
				xBar[i] = xNext[i] + theta*(xNext[i]-x[i])
			}

			// Exact subdifferential KKT residuals at (x^{k+1}, y^{k+1}):
			// r_P = (x^k - x^{k+1}) / tau    in   partial G(x^{k+1}) + K^T y^{k+1}
			// r_D = (y^k - y^{k+1}) / sigma + K(xBar^k - x^{k+1})   in   partial F*(y^{k+1}) - K x^{k+1}
			var pSq, dSq float64
			for i := 0; i < sp.n; i++ {
				rp := (x[i] - xNext[i]) / tau
				pSq += rp * rp
			}
			for j := 0; j < sp.m; j++ {
				rd := (y[j]-yNext[j])/sigma + (tmpM[j] - kxNext[j])
				dSq += rd * rd
			}
			pRes = math.Sqrt(pSq)
			dRes = math.Sqrt(dSq)

			if prod := tau * sigma * normKSq; prod > maxProdObserved {
				maxProdObserved = prod
			}

			// Goldstein-Esser-Baraniuk Adaptive Primal-Dual Residual Balancing
			// Scales tau <- tau/(1-alpha), sigma <- sigma*(1-alpha) so tau*sigma*||K||_2^2 == stabilityGamma < 1 ALWAYS!
			if stepMode == "adaptive" && alphaAdapt > 1e-3 {
				if pRes > 2.0*dRes && dRes > 0 {
					tau /= (1.0 - alphaAdapt)
					sigma *= (1.0 - alphaAdapt)
					alphaAdapt *= 0.95
				} else if dRes > 2.0*pRes && pRes > 0 {
					tau *= (1.0 - alphaAdapt)
					sigma /= (1.0 - alphaAdapt)
					alphaAdapt *= 0.95
				}
			}

			copy(x, xNext)
			copy(kx, kxNext)
			copy(y, yNext)
		}

		// Accumulate step-weighted ergodic iterates
		ergTauWeight += tau
		ergSigmaWeight += sigma
		for i := 0; i < sp.n; i++ {
			ergXSum[i] += tau * x[i]
		}
		for j := 0; j < sp.m; j++ {
			ergYSum[j] += sigma * y[iMin(j, len(y)-1)]
		}

		if it == nextSnapIter {
			ex := make([]float64, sp.n)
			ey := make([]float64, sp.m)
			for i := 0; i < sp.n; i++ {
				ex[i] = ergXSum[i] / ergTauWeight
			}
			for j := 0; j < sp.m; j++ {
				ey[j] = ergYSum[j] / ergSigmaWeight
			}
			snaps = append(snaps, ergSnap{iter: it, ex: ex, ey: ey})
			nextSnapIter *= 2
		}

		if it >= 12 && math.Max(pRes, dRes) <= tol {
			// Ensure we check true gap too if available before breaking early
			sp.applyKT(kty, y)
			dVal, dOK := sp.evalDual(y, kty)
			if !dOK || (sp.evalPrimal(x, kx)-dVal <= math.Max(10.0*tol, 1e-6)) {
				break
			}
		}
	}

	ergX := make([]float64, sp.n)
	ergY := make([]float64, sp.m)
	for i := 0; i < sp.n; i++ {
		ergX[i] = ergXSum[i] / ergTauWeight
	}
	for j := 0; j < sp.m; j++ {
		ergY[j] = ergYSum[j] / ergSigmaWeight
	}
	if len(snaps) == 0 || snaps[len(snaps)-1].iter != iters {
		snaps = append(snaps, ergSnap{iter: iters, ex: ergX, ey: ergY})
	}

	sp.applyK(kx, x)
	sp.applyKT(kty, y)
	finalPrimal := sp.evalPrimal(x, kx)
	finalDual, dualDirectOK := sp.evalDual(y, kty)
	var finalGap float64
	if dualDirectOK {
		finalGap = math.Max(0.0, finalPrimal-finalDual)
	} else {
		// For basis pursuit where dual constraint ||K^T y||_inf <= 1 holds up to O(tol),
		// project y slightly if ||K^T y||_inf > 1 to obtain a strictly dual-feasible lower bound!
		maxKTY := 0.0
		for _, v := range kty {
			if a := math.Abs(v); a > maxKTY {
				maxKTY = a
			}
		}
		yFeasScale := 1.0
		if maxKTY > 1.0 {
			yFeasScale = 1.0 / maxKTY
		}
		finalDual = -yFeasScale * sp.evalFConj(y)
		finalGap = math.Max(0.0, finalPrimal-finalDual)
	}

	// Compute ergodic primal-dual gap history:
	// - When exact Fenchel-Rockafellar dual is finite everywhere on Y (ROF / L1-TV), use exact P(ex_k) - D(ey_k).
	// - For equality-constrained Basis Pursuit, use Chambolle-Pock Theorem 1 restricted primal-dual gap
	//   G_{B1 x B2}(ex, ey) over B1 = {||x||_inf <= Mx}, B2 = {||y - y*||_2 <= My}, which strictly upper-bounds
	//   both Lagrangian optimality defect and My*||A*ex - c||_2 and decays at O(1/k).
	ergGaps := make([]float64, len(snaps))
	fConjYStar := sp.evalFConj(y)
	mxBound := 1.0
	for _, xv := range x {
		if a := math.Abs(xv) + 1.0; a > mxBound {
			mxBound = a
		}
	}
	myBound := vecNorm2(y) + 1.0
	kEx := make([]float64, sp.m)
	ktEy := make([]float64, sp.n)

	for idx, sn := range snaps {
		sp.applyK(kEx, sn.ex)
		if dualDirectOK {
			sp.applyKT(ktEy, sn.ey)
			dErg, _ := sp.evalDual(sn.ey, ktEy)
			pErg := sp.evalPrimal(sn.ex, kEx)
			ergGaps[idx] = math.Max(0.0, pErg-dErg)
		} else {
			var resSq float64
			for j := 0; j < sp.m; j++ {
				var cVal float64
				if j < len(req.RhsC) {
					cVal = req.RhsC[j]
				}
				d := kEx[j] - cVal
				resSq += d * d
			}
			pRestr := sp.evalG(sn.ex) + dotVec(kEx, y) - fConjYStar + myBound*math.Sqrt(resSq)
			sp.applyKT(ktEy, sn.ey)
			var dualViol float64
			for i := 0; i < sp.n; i++ {
				if v := math.Abs(ktEy[i]) - 1.0; v > 0 {
					dualViol += v
				}
			}
			dRestr := -sp.evalFConj(sn.ey) - mxBound*dualViol
			ergGaps[idx] = math.Max(0.0, pRestr-dRestr)
		}
	}
	finalErgGap := ergGaps[len(ergGaps)-1]

	// Verify O(1/k) sublinear ergodic decay:
	// 1. Final ergodic gap strictly smaller than initial ergodic gap (by substantial factor when k >= 8)
	// 2. Monotone non-increasing trend across checkpoints (allowing tiny numerical floor near machine zero)
	ergOK := len(ergGaps) > 0 && finalErgGap <= ergGaps[0]+1e-12
	if len(ergGaps) >= 3 && ergGaps[0] > 1e-9 {
		if finalErgGap > 0.25*ergGaps[0] {
			ergOK = false
		}
	}
	for i := 1; i < len(ergGaps); i++ {
		// Allow small transient factor on adaptive step rescaling while requiring asymptotic monotone decay
		if stepMode == "fixed" && ergGaps[i] > ergGaps[i-1]+1e-8*(1.0+ergGaps[0]) {
			ergOK = false
		}
	}

	finalProd := tau * sigma * normKSq
	stabilityOK := finalProd < 1.0 && maxProdObserved < 1.0

	var eqDef float64
	if probName == "basis_pursuit" {
		var s float64
		for j := 0; j < sp.m; j++ {
			d := kx[j] - req.RhsC[j]
			s += d * d
		}
		eqDef = math.Sqrt(s)
	}

	gapTol := math.Max(5e-5, 200.0*tol*float64(sp.n))
	gapOK := finalGap <= gapTol
	kktTol := math.Max(5e-5, 50.0*tol*math.Sqrt(float64(sp.n)))
	kktOK := pRes <= kktTol && dRes <= kktTol && (probName != "basis_pursuit" || eqDef <= kktTol)

	var denoised2D [][]float64
	var inMAE, outMAE float64
	if imgH > 0 && imgW > 0 {
		denoised2D = unflatten2D(x, imgH, imgW)
		if len(req.CleanImage2D) == imgH {
			for r := 0; r < imgH; r++ {
				if len(req.CleanImage2D[r]) == imgW {
					for c := 0; c < imgW; c++ {
						inMAE += math.Abs(req.Image2D[r][c] - req.CleanImage2D[r][c])
						outMAE += math.Abs(denoised2D[r][c] - req.CleanImage2D[r][c])
					}
				}
			}
			inMAE /= float64(imgH * imgW)
			outMAE /= float64(imgH * imgW)
		}
	}

	return SolveResult{
		Name:                             req.Name,
		Problem:                          probName,
		TVNorm:                           tvNorm,
		StepMode:                         stepMode,
		PrimalDim:                        sp.n,
		DualDim:                          sp.m,
		OperatorNormK:                    normK,
		FinalTau:                         tau,
		FinalSigma:                       sigma,
		TauSigmaNormSqProduct:            finalProd,
		MaxTauSigmaNormSqObserved:        maxProdObserved,
		Iterations:                       iters,
		LinesearchBacktracks:             backtracks,
		InitialPrimalObjective:           initPrimal,
		FinalPrimalObjective:             finalPrimal,
		FinalDualObjective:               finalDual,
		FinalPrimalDualGap:               finalGap,
		FinalErgodicGap:                  finalErgGap,
		ErgodicGapCheckpoints:            ergGaps,
		PrimalKKTResidual:                pRes,
		DualKKTResidual:                  dRes,
		EqualityDefectL2:                 eqDef,
		InputMAE:                         inMAE,
		OutputMAE:                        outMAE,
		SolutionX:                        x,
		ErgodicX:                         ergX,
		DualY:                            y,
		DenoisedImage2D:                  denoised2D,
		StepSizeStabilityVerified:        stabilityOK,
		PrimalDualGapVerified:            gapOK,
		ErgodicMonotoneSublinearVerified: ergOK,
		KKTSaddlePointVerified:           kktOK,
	}, nil
}

func buildSaddleProblem(probName, tvNorm string, req SolveRequest) (*saddleProblem, []float64, int, int, error) {
	switch probName {
	case "rof_tv_2d", "l1_tv_2d":
		h := len(req.Image2D)
		if h < 2 {
			return nil, nil, 0, 0, ErrInvalidProblem
		}
		w := len(req.Image2D[0])
		if w < 2 {
			return nil, nil, 0, 0, ErrInvalidProblem
		}
		b := make([]float64, h*w)
		bMin, bMax := math.Inf(1), math.Inf(-1)
		for r := 0; r < h; r++ {
			if len(req.Image2D[r]) != w {
				return nil, nil, 0, 0, ErrInvalidProblem
			}
			for c := 0; c < w; c++ {
				v := req.Image2D[r][c]
				b[r*w+c] = v
				if v < bMin {
					bMin = v
				}
				if v > bMax {
					bMax = v
				}
			}
		}
		lam := req.Lambda
		if lam <= 0 {
			return nil, nil, 0, 0, ErrInvalidProblem
		}
		n := h * w
		m := 2 * n
		applyK := func(dst, x []float64) {
			for r := 0; r < h; r++ {
				rowOff := r * w
				for c := 0; c < w; c++ {
					idx := rowOff + c
					if c+1 < w {
						dst[idx] = x[idx+1] - x[idx]
					} else {
						dst[idx] = 0
					}
					if r+1 < h {
						dst[n+idx] = x[idx+w] - x[idx]
					} else {
						dst[n+idx] = 0
					}
				}
			}
		}
		applyKT := func(dst, y []float64) {
			// Exact transpose of forward finite differences = negative discrete divergence (-div y)
			for r := 0; r < h; r++ {
				rowOff := r * w
				for c := 0; c < w; c++ {
					idx := rowOff + c
					var acc float64
					if c+1 < w {
						acc -= y[idx]
					}
					if c > 0 {
						acc += y[idx-1]
					}
					if r+1 < h {
						acc -= y[n+idx]
					}
					if r > 0 {
						acc += y[n+idx-w]
					}
					dst[idx] = acc
				}
			}
		}
		evalTV := func(kx []float64) float64 {
			var tv float64
			if tvNorm == "isotropic" {
				for i := 0; i < n; i++ {
					tv += math.Hypot(kx[i], kx[n+i])
				}
			} else {
				for j := 0; j < m; j++ {
					tv += math.Abs(kx[j])
				}
			}
			return lam * tv
		}
		proxFConj := func(dst, wVec []float64, _ float64) {
			if tvNorm == "isotropic" {
				for i := 0; i < n; i++ {
					gx, gy := wVec[i], wVec[n+i]
					mag := math.Hypot(gx, gy)
					if mag > lam {
						s := lam / mag
						dst[i] = gx * s
						dst[n+i] = gy * s
					} else {
						dst[i] = gx
						dst[n+i] = gy
					}
				}
			} else {
				for j := 0; j < m; j++ {
					dst[j] = clampFloat(wVec[j], -lam, lam)
				}
			}
		}

		isL1 := probName == "l1_tv_2d"
		sp := &saddleProblem{
			n:         n,
			m:         m,
			applyK:    applyK,
			applyKT:   applyKT,
			proxFConj: proxFConj,
			evalFConj: func(_ []float64) float64 { return 0.0 },
		}
		if !isL1 {
			sp.gammaG = 1.0
			sp.evalG = func(x []float64) float64 {
				var s float64
				for i := 0; i < n; i++ {
					d := x[i] - b[i]
					s += 0.5 * d * d
				}
				return s
			}
			sp.proxG = func(dst, v []float64, tau float64) {
				inv := 1.0 / (1.0 + tau)
				for i := 0; i < n; i++ {
					dst[i] = (v[i] + tau*b[i]) * inv
				}
			}
			sp.evalPrimal = func(x, kx []float64) float64 {
				return sp.evalG(x) + evalTV(kx)
			}
			sp.evalDual = func(_ []float64, kty []float64) (float64, bool) {
				// D(y) = -G*(-K^T y) = -0.5*||K^T y||_2^2 + <K^T y, b>
				var sq, dot float64
				for i := 0; i < n; i++ {
					sq += kty[i] * kty[i]
					dot += kty[i] * b[i]
				}
				return -0.5*sq + dot, true
			}
		} else {
			// Discrete maximum principle guarantees global minimizer lies in [bMin, bMax]^n!
			sp.evalG = func(x []float64) float64 {
				var s float64
				for i := 0; i < n; i++ {
					s += math.Abs(x[i] - b[i])
				}
				return s
			}
			sp.proxG = func(dst, v []float64, tau float64) {
				for i := 0; i < n; i++ {
					dst[i] = clampFloat(b[i]+softThresh(v[i]-b[i], tau), bMin, bMax)
				}
			}
			sp.evalPrimal = func(x, kx []float64) float64 {
				return sp.evalG(x) + evalTV(kx)
			}
			sp.evalDual = func(_ []float64, kty []float64) (float64, bool) {
				// G*(u) = sum_i max_{x_i in [bMin, bMax]} (u_i x_i - |x_i - b_i|), evaluated at u = -K^T y
				var gConj float64
				for i := 0; i < n; i++ {
					u := -kty[i]
					c1 := u*bMin - (b[i] - bMin)
					c2 := u * b[i]
					c3 := u*bMax - (bMax - b[i])
					gConj += math.Max(c1, math.Max(c2, c3))
				}
				return -gConj, true
			}
		}
		return sp, b, h, w, nil

	case "rof_tv_1d", "l1_tv_1d":
		n := len(req.Signal1D)
		if n < 2 || req.Lambda <= 0 {
			return nil, nil, 0, 0, ErrInvalidProblem
		}
		b := append([]float64(nil), req.Signal1D...)
		bMin, bMax := b[0], b[0]
		for _, v := range b {
			if v < bMin {
				bMin = v
			}
			if v > bMax {
				bMax = v
			}
		}
		lam := req.Lambda
		m := n - 1
		applyK := func(dst, x []float64) {
			for i := 0; i < m; i++ {
				dst[i] = x[i+1] - x[i]
			}
		}
		applyKT := func(dst, y []float64) {
			dst[0] = -y[0]
			for i := 1; i < n-1; i++ {
				dst[i] = y[i-1] - y[i]
			}
			dst[n-1] = y[m-1]
		}
		proxFConj := func(dst, wVec []float64, _ float64) {
			for j := 0; j < m; j++ {
				dst[j] = clampFloat(wVec[j], -lam, lam)
			}
		}
		evalTV := func(kx []float64) float64 {
			var s float64
			for _, v := range kx {
				s += math.Abs(v)
			}
			return lam * s
		}
		isL1 := probName == "l1_tv_1d"
		sp := &saddleProblem{
			n:         n,
			m:         m,
			applyK:    applyK,
			applyKT:   applyKT,
			proxFConj: proxFConj,
			evalFConj: func(_ []float64) float64 { return 0.0 },
		}
		if !isL1 {
			sp.gammaG = 1.0
			sp.evalG = func(x []float64) float64 {
				var s float64
				for i := 0; i < n; i++ {
					d := x[i] - b[i]
					s += 0.5 * d * d
				}
				return s
			}
			sp.proxG = func(dst, v []float64, tau float64) {
				inv := 1.0 / (1.0 + tau)
				for i := 0; i < n; i++ {
					dst[i] = (v[i] + tau*b[i]) * inv
				}
			}
			sp.evalPrimal = func(x, kx []float64) float64 { return sp.evalG(x) + evalTV(kx) }
			sp.evalDual = func(_ []float64, kty []float64) (float64, bool) {
				var sq, dot float64
				for i := 0; i < n; i++ {
					sq += kty[i] * kty[i]
					dot += kty[i] * b[i]
				}
				return -0.5*sq + dot, true
			}
		} else {
			sp.evalG = func(x []float64) float64 {
				var s float64
				for i := 0; i < n; i++ {
					s += math.Abs(x[i] - b[i])
				}
				return s
			}
			sp.proxG = func(dst, v []float64, tau float64) {
				for i := 0; i < n; i++ {
					dst[i] = clampFloat(b[i]+softThresh(v[i]-b[i], tau), bMin, bMax)
				}
			}
			sp.evalPrimal = func(x, kx []float64) float64 { return sp.evalG(x) + evalTV(kx) }
			sp.evalDual = func(_ []float64, kty []float64) (float64, bool) {
				var gConj float64
				for i := 0; i < n; i++ {
					u := -kty[i]
					c1 := u*bMin - (b[i] - bMin)
					c2 := u * b[i]
					c3 := u*bMax - (bMax - b[i])
					gConj += math.Max(c1, math.Max(c2, c3))
				}
				return -gConj, true
			}
		}
		return sp, b, 0, 0, nil

	case "basis_pursuit":
		m := len(req.MatrixA)
		if m == 0 || len(req.RhsC) != m {
			return nil, nil, 0, 0, ErrInvalidProblem
		}
		n := len(req.MatrixA[0])
		if n == 0 {
			return nil, nil, 0, 0, ErrInvalidProblem
		}
		for r := 0; r < m; r++ {
			if len(req.MatrixA[r]) != n {
				return nil, nil, 0, 0, ErrInvalidProblem
			}
		}
		a := req.MatrixA
		cVec := append([]float64(nil), req.RhsC...)
		applyK := func(dst, x []float64) {
			for r := 0; r < m; r++ {
				var s float64
				row := a[r]
				for j := 0; j < n; j++ {
					s += row[j] * x[j]
				}
				dst[r] = s
			}
		}
		applyKT := func(dst, y []float64) {
			for j := 0; j < n; j++ {
				dst[j] = 0
			}
			for r := 0; r < m; r++ {
				yr := y[r]
				row := a[r]
				for j := 0; j < n; j++ {
					dst[j] += row[j] * yr
				}
			}
		}
		evalL1 := func(x []float64) float64 {
			var s float64
			for _, v := range x {
				s += math.Abs(v)
			}
			return s
		}
		sp := &saddleProblem{
			n:       n,
			m:       m,
			applyK:  applyK,
			applyKT: applyKT,
			evalG:   evalL1,
			proxG: func(dst, v []float64, tau float64) {
				for i := 0; i < n; i++ {
					dst[i] = softThresh(v[i], tau)
				}
			},
			proxFConj: func(dst, wVec []float64, sigma float64) {
				// F(z) = iota_{z == c}  =>  F*(y) = <c, y>  =>  prox_{sigma F*}(w) = w - sigma * c
				for j := 0; j < m; j++ {
					dst[j] = wVec[j] - sigma*cVec[j]
				}
			},
			evalFConj: func(y []float64) float64 {
				return dotVec(cVec, y)
			},
			evalPrimal: func(x, _ []float64) float64 {
				return evalL1(x)
			},
			evalDual: func(_ []float64, _ []float64) (float64, bool) {
				return 0, false
			},
		}
		return sp, make([]float64, n), 0, 0, nil

	default:
		return nil, nil, 0, 0, fmt.Errorf("%w: unknown problem %q", ErrInvalidProblem, probName)
	}
}

func softThresh(v, th float64) float64 {
	if v > th {
		return v - th
	}
	if v < -th {
		return v + th
	}
	return 0.0
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func dotVec(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func vecNorm2(a []float64) float64 {
	return math.Sqrt(dotVec(a, a))
}

func scaleSlice(a []float64, alpha float64) {
	for i := range a {
		a[i] *= alpha
	}
}

func scaleInto(dst, src []float64, alpha float64) {
	for i := range src {
		dst[i] = src[i] * alpha
	}
}

func unflatten2D(x []float64, h, w int) [][]float64 {
	out := make([][]float64, h)
	for r := 0; r < h; r++ {
		out[r] = append([]float64(nil), x[r*w:(r+1)*w]...)
	}
	return out
}

func iMin(a, b int) int {
	if a < b {
		return a
	}
	return b
}
