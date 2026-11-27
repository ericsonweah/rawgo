package ops

import (
	"math"

	"github.com/ericsonweah/rawgo/primitives/mehrotra"
)

// SOSLyapunovGuardRequest configures Sum-of-Squares (SOS) Positivstellensatz nonlinear Lyapunov
// stability synthesis, Motzkin non-SOS refutation, and Goemans-Williamson Max-Cut SDP verification.
type SOSLyapunovGuardRequest struct {
	Epsilon float64 `json:"epsilon,omitempty"`
}

// SOSLyapunovGuardReport summarizes machine-checked SOS nonlinear Lyapunov stability certificates
// and Goemans-Williamson Max-Cut SDP bounds for control & cluster partition diagnostics.
type SOSLyapunovGuardReport struct {
	SynthesizedQuadraticPlant mehrotra.SOSLyapunovResult2D `json:"synthesized_quadratic_plant"`
	CubicDampingPlant         mehrotra.SOSLyapunovResult2D `json:"cubic_damping_plant"`
	MotzkinNonSOSRefuted      bool                         `json:"motzkin_non_sos_refuted"`
	MotzkinEigenvalueMargin   float64                      `json:"motzkin_eigenvalue_margin"`
	MaxCutCycleC4             mehrotra.MaxCutSDPResult     `json:"max_cut_cycle_c4"`
	MaxCutTriangleK3          mehrotra.MaxCutSDPResult     `json:"max_cut_triangle_k3"`
	AllCertified              bool                         `json:"all_certified"`
}

// VerifyNonlinearSOSLyapunovGuard certifies global asymptotic stability of nonlinear polynomial
// vector fields via Parrilo SOS Positivstellensatz SDP certificates, verifies that Motzkin's
// globally non-negative polynomial is refuted as non-SOS, and solves Goemans-Williamson Max-Cut SDPs.
func VerifyNonlinearSOSLyapunovGuard(req SOSLyapunovGuardRequest) (SOSLyapunovGuardReport, error) {
	eps := req.Epsilon
	if !(eps > 0) {
		eps = 0.2
	}

	// 1. Automatic SDP synthesis of V(x) on nonlinear quadratic plant:
	//    dx1/dt = -x1 + x2^2,  dx2/dt = -x2 - x1*x2
	synthRes, err := mehrotra.VerifySOSLyapunovStability2D(mehrotra.SOSLyapunovRequest2D{
		F1:              []mehrotra.BivariateTerm{{DegX1: 1, DegX2: 0, Coeff: -1.0}, {DegX1: 0, DegX2: 2, Coeff: 1.0}},
		F2:              []mehrotra.BivariateTerm{{DegX1: 0, DegX2: 1, Coeff: -1.0}, {DegX1: 1, DegX2: 1, Coeff: -1.0}},
		SynthesisDegree: 2,
		Epsilon:         eps,
		Tolerance:       1e-9,
	})
	if err != nil {
		return SOSLyapunovGuardReport{}, err
	}

	// 2. Anisotropic SOS certificate on nonlinear cubic plant:
	//    dx1/dt = -x1 - 2*x2^2 - x1^3,  dx2/dt = -x2 + x1*x2 - x2^3
	cubicRes, err := mehrotra.VerifySOSLyapunovStability2D(mehrotra.SOSLyapunovRequest2D{
		F1: []mehrotra.BivariateTerm{
			{DegX1: 1, DegX2: 0, Coeff: -1.0},
			{DegX1: 0, DegX2: 2, Coeff: -2.0},
			{DegX1: 3, DegX2: 0, Coeff: -1.0},
		},
		F2: []mehrotra.BivariateTerm{
			{DegX1: 0, DegX2: 1, Coeff: -1.0},
			{DegX1: 1, DegX2: 1, Coeff: 1.0},
			{DegX1: 0, DegX2: 3, Coeff: -1.0},
		},
		CandidateV: []mehrotra.BivariateTerm{
			{DegX1: 2, DegX2: 0, Coeff: 1.0},
			{DegX1: 0, DegX2: 2, Coeff: 2.0},
		},
		Epsilon:   eps,
		Tolerance: 1e-9,
	})
	if err != nil {
		return SOSLyapunovGuardReport{}, err
	}

	// 3. Motzkin (1967) polynomial x1^4*x2^2 + x1^2*x2^4 - 3*x1^2*x2^2 + 1 >= 0, but NOT SOS!
	motzkinRes, err := mehrotra.VerifyBivariateSOS(mehrotra.BivariateSOSRequest{
		Polynomial: []mehrotra.BivariateTerm{
			{DegX1: 4, DegX2: 2, Coeff: 1.0},
			{DegX1: 2, DegX2: 4, Coeff: 1.0},
			{DegX1: 2, DegX2: 2, Coeff: -3.0},
			{DegX1: 0, DegX2: 0, Coeff: 1.0},
		},
		Tolerance: 1e-9,
	})
	if err != nil {
		return SOSLyapunovGuardReport{}, err
	}

	// 4. Goemans-Williamson Max-Cut SDP on C_4 (exact 4.0) and K_3 (exact 9/4 = 2.25)
	c4Res, err := mehrotra.SolveGoemansWilliamsonMaxCutSDP(4, []mehrotra.MaxCutEdge{
		{U: 0, V: 1, Weight: 1},
		{U: 1, V: 2, Weight: 1},
		{U: 2, V: 3, Weight: 1},
		{U: 3, V: 0, Weight: 1},
	}, 1e-9)
	if err != nil {
		return SOSLyapunovGuardReport{}, err
	}
	k3Res, err := mehrotra.SolveGoemansWilliamsonMaxCutSDP(3, []mehrotra.MaxCutEdge{
		{U: 0, V: 1, Weight: 1},
		{U: 1, V: 2, Weight: 1},
		{U: 2, V: 0, Weight: 1},
	}, 1e-9)
	if err != nil {
		return SOSLyapunovGuardReport{}, err
	}

	motzkinRefuted := !motzkinRes.IsSOS && motzkinRes.MinEigenvalueMargin < -1e-3
	c4OK := c4Res.SDPResult.ZeroDualityGapVerified && math.Abs(c4Res.SDPBound-4.0) < 1e-5
	k3OK := k3Res.SDPResult.ZeroDualityGapVerified && math.Abs(k3Res.SDPBound-2.25) < 1e-5

	return SOSLyapunovGuardReport{
		SynthesizedQuadraticPlant: synthRes,
		CubicDampingPlant:         cubicRes,
		MotzkinNonSOSRefuted:      motzkinRefuted,
		MotzkinEigenvalueMargin:   motzkinRes.MinEigenvalueMargin,
		MaxCutCycleC4:             c4Res,
		MaxCutTriangleK3:          k3Res,
		AllCertified:              synthRes.GloballyAsymptoticallyStable && cubicRes.GloballyAsymptoticallyStable && motzkinRefuted && c4OK && k3OK,
	}, nil
}
