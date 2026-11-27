package scicomp

import (
	"context"
	"fmt"
	"math"
	"math/cmplx"

	"github.com/ericsonweah/rawgo/primitives/etdrk4"
	"github.com/ericsonweah/rawgo/primitives/fmm"
	"github.com/ericsonweah/rawgo/primitives/tucker"
)

// FMM3DETDRK4TTALSReport summarizes end-to-end verification of SciComp Pack Wave 7:
//   - fmm v0.2.0 (3D Spherical-Harmonic Laplace & Screened Yukawa Octree FMM with momentum conservation)
//   - etdrk4 v0.2.0 (Adaptive ETDRK4(3) cached phi-table stiff solver + Merton Jump-Diffusion PIDE)
//   - tucker v0.2.0 (6D 16^6 = 16,777,216-point coupled basket PDE solved via Tensor-Train ALS)
type FMM3DETDRK4TTALSReport struct {
	FMMVersion                 string  `json:"fmm_version"`
	ETDRK4Version              string  `json:"etdrk4_version"`
	TuckerVersion              string  `json:"tucker_version"`
	LaplaceParticles           int     `json:"laplace_particles"`
	LaplacePotentialRelL2Error float64 `json:"laplace_potential_rel_l2_error"`
	LaplaceFieldRelL2Error     float64 `json:"laplace_field_rel_l2_error"`
	LaplaceFarFieldCompression float64 `json:"laplace_far_field_compression"`
	YukawaPotentialRelL2Error  float64 `json:"yukawa_potential_rel_l2_error"`
	YukawaFieldRelL2Error      float64 `json:"yukawa_field_rel_l2_error"`
	AdaptiveAcceptedSteps      int     `json:"adaptive_accepted_steps"`
	AdaptiveRejectedSteps      int     `json:"adaptive_rejected_steps"`
	AdaptivePhiCacheHits       int     `json:"adaptive_phi_cache_hits"`
	AdaptiveMaxAnalyticalError float64 `json:"adaptive_max_analytical_error"`
	MertonPIDEPrice            float64 `json:"merton_pide_price"`
	MertonExactPrice           float64 `json:"merton_exact_price"`
	MertonAbsError             float64 `json:"merton_abs_error"`
	MertonCrossValidated       bool    `json:"merton_cross_validated"`
	TTGridPoints               float64 `json:"tt_grid_points"`
	TTCompressionRatio         float64 `json:"tt_compression_ratio"`
	TTRelativeResidual         float64 `json:"tt_relative_residual"`
	TTRelativeFrobeniusError   float64 `json:"tt_relative_frobenius_error"`
	AllCertified               bool    `json:"all_certified"`
}

// RunFMM3DETDRK4AndTTALSPipeline executes the SciComp Wave 7 pipeline inside the pack's CPUExecutionBudget.
func (p *Pack) RunFMM3DETDRK4AndTTALSPipeline(ctx context.Context) (*FMM3DETDRK4TTALSReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var out *FMM3DETDRK4TTALSReport
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		var rErr error
		out, rErr = ExecuteFMM3DETDRK4AndTTALSSuite(runCtx)
		return rErr
	})
	return out, err
}

// ExecuteFMM3DETDRK4AndTTALSSuite runs the standalone SciComp Wave 7 scientific verification suite.
func ExecuteFMM3DETDRK4AndTTALSSuite(ctx context.Context) (*FMM3DETDRK4TTALSReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. FMM v0.2.0: 3D Spherical-Harmonic Laplace & Screened Yukawa Octree FMM.
	particles := fmm.BuildClustered3DPlumeBenchmark(256, 1.0)
	lapRes, err := fmm.Solve3DLaplaceFMM(ctx, fmm.Solve3DRequest{
		Name:              "scicomp_wave7_laplace_3d",
		Particles:         particles,
		OrderP:            10,
		OpeningTheta:      0.38,
		MaxLeafCapacity:   24,
		Workers:           2,
		VerifyDirectNBody: true,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: Solve3DLaplaceFMM: %w", err)
	}
	if !lapRes.WellSeparatedCriterionVerified || !lapRes.DirectNBodyRelativeErrorVerified ||
		!lapRes.ZeroNetForceNewtonThirdLawVerified || lapRes.PotentialRelL2Error >= 1e-6 {
		return nil, fmt.Errorf("scicomp/wave7: 3D Laplace FMM certificate failed: %+v", lapRes)
	}

	yukRes, err := fmm.Solve3DScreenedYukawaFMM(ctx, fmm.Solve3DRequest{
		Name:              "scicomp_wave7_yukawa_3d",
		Particles:         particles,
		OrderP:            10,
		YukawaKappa:       0.80,
		OpeningTheta:      0.38,
		MaxLeafCapacity:   24,
		Workers:           2,
		VerifyDirectNBody: true,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: Solve3DScreenedYukawaFMM: %w", err)
	}
	if !yukRes.WellSeparatedCriterionVerified || !yukRes.ZeroNetForceNewtonThirdLawVerified ||
		yukRes.PotentialRelL2Error >= 1e-6 {
		return nil, fmt.Errorf("scicomp/wave7: 3D Yukawa FMM certificate failed: %+v", yukRes)
	}

	// 2. ETDRK4 v0.2.0: Adaptive ETDRK4(3) stiff system + Merton Jump-Diffusion PIDE.
	const modes = 16
	lambda := make([]complex128, modes)
	u0 := make([]complex128, modes)
	for m := 0; m < modes; m++ {
		kf := float64(m + 1)
		lambda[m] = complex(-kf*kf-0.06*kf*kf*kf*kf, 0)
		u0[m] = complex(1.0/float64(m+1), 0)
	}
	// Manufactured exact decay u_m(t) = u0[m] * exp(-0.4*(m+1)*t):
	// du_m/dt - lambda[m]*u_m = (-0.4*(m+1) - lambda[m])*u_m - |u_m|^2*u_m + |u_exact_m(t)|^2*u_exact_m(t).
	exactMode := func(m int, tm float64) complex128 {
		rate := -0.4 * float64(m+1)
		return complex(math.Exp(rate*tm)/float64(m+1), 0)
	}
	nonlin := func(tm float64, u []complex128) []complex128 {
		out := make([]complex128, modes)
		for m := 0; m < modes; m++ {
			rate := complex(-0.4*float64(m+1), 0)
			uEx := exactMode(m, tm)
			absU2 := complex(real(u[m])*real(u[m])+imag(u[m])*imag(u[m]), 0)
			absEx2 := complex(real(uEx)*real(uEx)+imag(uEx)*imag(uEx), 0)
			out[m] = (rate-lambda[m])*uEx - absU2*u[m] + absEx2*uEx
		}
		return out
	}
	adRes, err := etdrk4.IntegrateAdaptiveETDRK43(etdrk4.AdaptiveETDRK43Request{
		Lambda:      lambda,
		Nonlinear:   nonlin,
		T0:          0.0,
		TEnd:        0.5,
		U0:          u0,
		InitialStep: 0.25, // triggers PI rejection/retry then cached phi-table hits
		MaxStep:     0.25,
		ATol:        1e-10,
		RTol:        1e-9,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: IntegrateAdaptiveETDRK43: %w", err)
	}
	maxAdErr := 0.0
	for m := 0; m < modes; m++ {
		if d := cmplx.Abs(adRes.FinalState[m] - exactMode(m, 0.5)); d > maxAdErr {
			maxAdErr = d
		}
	}
	if adRes.AcceptedSteps == 0 || adRes.PhiTableCacheHits == 0 || maxAdErr > 1e-7 {
		return nil, fmt.Errorf("scicomp/wave7: unexpected AdaptiveETDRK43 result: steps=%d hits=%d err=%.3e",
			adRes.AcceptedSteps, adRes.PhiTableCacheHits, maxAdErr)
	}

	mertonRes, err := etdrk4.SolveMertonJumpPIDEETDRK4(etdrk4.MertonJumpPIDERequest{
		Spot:          100.0,
		Strike:        100.0,
		Rate:          0.05,
		Dividend:      0.015,
		Sigma:         0.20,
		Maturity:      0.50,
		JumpIntensity: 0.75,
		JumpMean:      -0.10,
		JumpStd:       0.16,
		IsCall:        true,
		FourierModes:  2048,
		LogDomainHalf: 9.0,
		Steps:         24,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: SolveMertonJumpPIDEETDRK4: %w", err)
	}
	if !mertonRes.CrossValidatedUnder1e5 || mertonRes.AbsError >= 1e-5 {
		return nil, fmt.Errorf("scicomp/wave7: Merton Jump PIDE cross-validation failed: %+v", mertonRes)
	}

	// 3. Tucker v0.2.0: 6D (16^6 = 16,777,216 grid points) Coupled Basket PDE via TT-ALS.
	const d = 6
	const n = 16
	diff := []float64{0.50, 0.42, 0.38, 0.45, 0.52, 0.40}
	drift := []float64{0.08, -0.05, 0.06, -0.04, 0.07, 0.03}
	corr := []float64{0.12, -0.08, 0.10, 0.09, -0.07}
	op, err := tucker.NewCoupledBasketEllipticTTOperator(d, n, diff, drift, corr, 0.25, 0.15)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: NewCoupledBasketEllipticTTOperator: %w", err)
	}

	h := 1.0 / float64(n+1)
	vecsA := make([][]float64, d)
	vecsB := make([][]float64, d)
	for k := 0; k < d; k++ {
		va := make([]float64, n)
		vb := make([]float64, n)
		for i := 0; i < n; i++ {
			x := float64(i+1) * h
			va[i] = math.Sin(math.Pi * x)
			vb[i] = 4.0 * x * (1.0 - x) * math.Exp(0.10*float64(k+1)*x)
			if k == 0 {
				vb[i] *= 0.35
			}
		}
		vecsA[k] = va
		vecsB[k] = vb
	}
	tA, err := tucker.NewRank1TT(vecsA)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: NewRank1TT(A): %w", err)
	}
	tB, err := tucker.NewRank1TT(vecsB)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: NewRank1TT(B): %w", err)
	}
	exactTT, err := tucker.TTAdd(tA, tB)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: TTAdd: %w", err)
	}
	rhsRaw, err := tucker.ApplyTTOperator(op, exactTT)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: ApplyTTOperator: %w", err)
	}
	rhs, err := tucker.TTRound(rhsRaw, 1e-13, 0)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: TTRound: %w", err)
	}
	alsRes, err := tucker.SolveTTALS(op, rhs, tucker.TTALSConfig{
		MaxSweeps:    6,
		SolutionRank: 4,
		Tolerance:    1e-10,
	})
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: SolveTTALS: %w", err)
	}
	negExact, err := tucker.TTScale(exactTT, -1.0)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: TTScale: %w", err)
	}
	errTT, err := tucker.TTAdd(alsRes.Solution, negExact)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave7: TTAdd(err): %w", err)
	}
	relFrobErr := tucker.TTNorm(errTT) / tucker.TTNorm(exactTT)
	if !alsRes.Converged || alsRes.DenseElements != 16777216 || alsRes.CompressionRatio <= 500.0 || relFrobErr >= 1e-8 {
		return nil, fmt.Errorf("scicomp/wave7: SolveTTALS 6D verification failed: converged=%v comp=%.1f err=%.3e",
			alsRes.Converged, alsRes.CompressionRatio, relFrobErr)
	}

	return &FMM3DETDRK4TTALSReport{
		FMMVersion:                 fmm.Version,
		ETDRK4Version:              etdrk4.Version,
		TuckerVersion:              tucker.Version,
		LaplaceParticles:           len(particles),
		LaplacePotentialRelL2Error: lapRes.PotentialRelL2Error,
		LaplaceFieldRelL2Error:     lapRes.FieldRelL2Error,
		LaplaceFarFieldCompression: lapRes.FarFieldCompressionRatio,
		YukawaPotentialRelL2Error:  yukRes.PotentialRelL2Error,
		YukawaFieldRelL2Error:      yukRes.FieldRelL2Error,
		AdaptiveAcceptedSteps:      adRes.AcceptedSteps,
		AdaptiveRejectedSteps:      adRes.RejectedSteps,
		AdaptivePhiCacheHits:       adRes.PhiTableCacheHits,
		AdaptiveMaxAnalyticalError: maxAdErr,
		MertonPIDEPrice:            mertonRes.PIDEPrice,
		MertonExactPrice:           mertonRes.ExactMertonPrice,
		MertonAbsError:             mertonRes.AbsError,
		MertonCrossValidated:       mertonRes.CrossValidatedUnder1e5,
		TTGridPoints:               alsRes.DenseElements,
		TTCompressionRatio:         alsRes.CompressionRatio,
		TTRelativeResidual:         alsRes.RelativeResidual,
		TTRelativeFrobeniusError:   relFrobErr,
		AllCertified:               true,
	}, nil
}
