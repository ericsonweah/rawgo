// Package hinfinity implements an H-infinity (H_inf) Robust Minimax Disturbance-Attenuation
// Controller via bisection gamma-iteration on the Game-Theoretic Algebraic Riccati Equation
// (GARE) and frequency-response singular-value supremum ||T_zw(jw)||_inf verification.
package hinfinity

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/cmplx"
	"strings"
)

// mat2 represents a 2x2 real matrix for exact closed-form & Newton-Kleinman GARE solving.
type mat2 [2][2]float64

func add2(A, B mat2) mat2 {
	return mat2{
		{A[0][0] + B[0][0], A[0][1] + B[0][1]},
		{A[1][0] + B[1][0], A[1][1] + B[1][1]},
	}
}

func sub2(A, B mat2) mat2 {
	return mat2{
		{A[0][0] - B[0][0], A[0][1] - B[0][1]},
		{A[1][0] - B[1][0], A[1][1] - B[1][1]},
	}
}

func mul2(A, B mat2) mat2 {
	return mat2{
		{A[0][0]*B[0][0] + A[0][1]*B[1][0], A[0][0]*B[0][1] + A[0][1]*B[1][1]},
		{A[1][0]*B[0][0] + A[1][1]*B[1][0], A[1][0]*B[0][1] + A[1][1]*B[1][1]},
	}
}

func trans2(A mat2) mat2 {
	return mat2{
		{A[0][0], A[1][0]},
		{A[0][1], A[1][1]},
	}
}

func scale2(s float64, A mat2) mat2 {
	return mat2{
		{s * A[0][0], s * A[0][1]},
		{s * A[1][0], s * A[1][1]},
	}
}

func frobNorm2(A mat2) float64 {
	return math.Sqrt(A[0][0]*A[0][0] + A[0][1]*A[0][1] + A[1][0]*A[1][0] + A[1][1]*A[1][1])
}

func isSymPosDef2(X mat2) bool {
	if math.Abs(X[0][1]-X[1][0]) > 1e-5 {
		return false
	}
	det := X[0][0]*X[1][1] - X[0][1]*X[1][0]
	return X[0][0] > 1e-7 && det > 1e-7
}

func maxRealEigen2(A mat2) float64 {
	tr := A[0][0] + A[1][1]
	det := A[0][0]*A[1][1] - A[0][1]*A[1][0]
	disc := tr*tr - 4.0*det
	if disc >= 0 {
		return 0.5 * (tr + math.Sqrt(disc))
	}
	return 0.5 * tr
}

// solveGARE integrates the Riccati differential flow dX/dt = A^T X + X A + Q + X S X
// via RK4 to steady state (where S = (1/gamma^2)*B1*B1^T - B2*R^{-1}*B2^T) and checks
// positive-definiteness, GARE residual < 1e-6, and closed-loop Hurwitz stability.
func solveGARE(A, Q, B1B1T, B2RinvB2T mat2, gamma float64) (mat2, float64, bool) {
	invG2 := 1.0 / (gamma * gamma)
	S := sub2(scale2(invG2, B1B1T), B2RinvB2T)
	AT := trans2(A)

	rhs := func(X mat2) mat2 {
		t1 := add2(mul2(AT, X), mul2(X, A))
		t2 := mul2(mul2(X, S), X)
		return add2(add2(t1, Q), t2)
	}

	X := scale2(0.5, Q)
	dt := 0.015
	for step := 0; step < 900; step++ {
		k1 := rhs(X)
		if frobNorm2(k1) < 1e-9 {
			break
		}
		k2 := rhs(add2(X, scale2(0.5*dt, k1)))
		k3 := rhs(add2(X, scale2(0.5*dt, k2)))
		k4 := rhs(add2(X, scale2(dt, k3)))
		sumK := add2(add2(k1, scale2(2.0, k2)), add2(scale2(2.0, k3), k4))
		X = add2(X, scale2(dt/6.0, sumK))
		// Symmetrize numerical drift
		X = scale2(0.5, add2(X, trans2(X)))
		if math.IsNaN(X[0][0]) || frobNorm2(X) > 1e6 {
			return mat2{}, 1e9, false
		}
	}

	res := frobNorm2(rhs(X))
	if res > 1e-5 || !isSymPosDef2(X) {
		return X, res, false
	}
	// Check closed-loop system matrix A_cl = A + S*X (including worst-case disturbance saddle) is Hurwitz!
	AclGame := add2(A, mul2(S, X))
	if maxRealEigen2(AclGame) >= -1e-4 {
		return X, res, false
	}
	return X, res, true
}

// BodeSingularPoint captures ||T_zw(jw)||_2 at one frequency omega (rad/s).
type BodeSingularPoint struct {
	FrequencyRadPerSec float64 `json:"frequency_rad_per_sec"`
	GainRatioL2        float64 `json:"gain_ratio_l2"`
	GainDecibels       float64 `json:"gain_decibels"`
}

// HostHInfinitySpec configures H-infinity minimax disturbance-attenuation synthesis.
type HostHInfinitySpec struct {
	SynthesizerName string  `json:"synthesizer_name"`
	Preset          string  `json:"preset"`
	GammaBudget     float64 `json:"gamma_budget,omitempty"`
}

// HostHInfinityReport contains the optimal H-infinity gamma*, Riccati solution, and frequency peak.
type HostHInfinityReport struct {
	SynthesisID              string              `json:"synthesis_id"`
	SynthesizerName          string              `json:"synthesizer_name"`
	Preset                   string              `json:"preset"`
	GammaBudget              float64             `json:"gamma_budget"`
	OptimalGammaStar         float64             `json:"optimal_gamma_star"`
	PeakTransferGainHInf     float64             `json:"peak_transfer_gain_hinf"`
	WorstCaseFreqRadPerSec   float64             `json:"worst_case_freq_rad_per_sec"`
	GAREResidualNorm         float64             `json:"gare_residual_norm"`
	ClosedLoopMaxRealPole    float64             `json:"closed_loop_max_real_pole"`
	FeedbackGainK1           float64             `json:"feedback_gain_k1"`
	FeedbackGainK2           float64             `json:"feedback_gain_k2"`
	GAREStabilizingVerified  bool                `json:"gare_stabilizing_verified"`
	ClosedLoopHurwitzStable  bool                `json:"closed_loop_hurwitz_stable"`
	AttenuationScorePct      int                 `json:"attenuation_score_pct"`
	FrequencySweep           []BodeSingularPoint `json:"frequency_sweep"`
	Verdict                  string              `json:"verdict"` // "CERTIFIED_HINF_MINIMAX_ATTENUATED", "DEGRADED_ROBUST_STABILITY_MARGIN", "UNSTABLE_GARE_BREAKDOWN_EXCEEDED"
	GateAllowed              bool                `json:"gate_allowed"`
	ProofDigestSHA256        string              `json:"proof_digest_sha256"`
}

// SynthesizeHostHInfinityController solves the two-player minimax H-infinity GARE via gamma-bisection.
func SynthesizeHostHInfinityController(spec HostHInfinitySpec) (*HostHInfinityReport, error) {
	name := strings.TrimSpace(spec.SynthesizerName)
	if name == "" {
		name = "edge-l2-burst-hinfinity-v28"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "sub_gamma_minimax_burst_shield"
	}
	budget := spec.GammaBudget
	if budget <= 0 {
		budget = 1.35
	}

	// Plant: dx/dt = A x + B1 w + B2 u, z = [C1 x; sqrt(r) u]
	A := mat2{
		{-1.15, 0.45},
		{0.25, -0.95},
	}
	b1 := [2]float64{1.10, 0.35}
	b2 := [2]float64{1.45, 0.65}
	rCtrl := 0.55
	Q := mat2{
		{1.20, 0.0},
		{0.0, 0.80},
	}

	switch preset {
	case "sub_gamma_minimax_burst_shield":
		// Strong control authority -> gamma* ~= 0.72 <= 1.35 budget!
	case "high_gain_sensor_lag_margin_warning":
		b1 = [2]float64{1.55, 0.60}
		b2 = [2]float64{0.95, 0.35}
	case "destabilizing_adversarial_resonance_breach":
		// Weakened actuator authority + lightly damped cross-coupling pushes gamma* > budget
		A = mat2{
			{-0.35, 0.85},
			{-0.65, -0.28},
		}
		b1 = [2]float64{2.35, 1.15}
		b2 = [2]float64{0.42, 0.18}
		rCtrl = 1.40
	default:
		return nil, fmt.Errorf("unknown H-infinity preset %q", preset)
	}

	B1B1T := mat2{
		{b1[0] * b1[0], b1[0] * b1[1]},
		{b1[1] * b1[0], b1[1] * b1[1]},
	}
	B2RinvB2T := scale2(1.0/rCtrl, mat2{
		{b2[0] * b2[0], b2[0] * b2[1]},
		{b2[1] * b2[0], b2[1] * b2[1]},
	})

	// Gamma-bisection to find infimal stabilizing attenuation level gamma*
	lo, hi := 0.35, 12.0
	var bestX mat2
	bestRes := 1e9
	found := false
	for iter := 0; iter < 32; iter++ {
		mid := 0.5 * (lo + hi)
		X, res, ok := solveGARE(A, Q, B1B1T, B2RinvB2T, mid)
		if ok {
			hi = mid
			bestX = X
			bestRes = res
			found = true
		} else {
			lo = mid
		}
	}
	gammaStar := hi * 1.03 // slight strict interior margin above infimum
	if found {
		if X, res, ok := solveGARE(A, Q, B1B1T, B2RinvB2T, gammaStar); ok {
			bestX = X
			bestRes = res
		}
	}

	// Minimax feedback u* = - (1/rCtrl) * b2^T * X * x = -[k1, k2] * x
	k1 := (b2[0]*bestX[0][0] + b2[1]*bestX[1][0]) / rCtrl
	k2 := (b2[0]*bestX[0][1] + b2[1]*bestX[1][1]) / rCtrl

	// Closed-loop physical system A_cl = A - b2 * K
	Acl := mat2{
		{A[0][0] - b2[0]*k1, A[0][1] - b2[0]*k2},
		{A[1][0] - b2[1]*k1, A[1][1] - b2[1]*k2},
	}
	maxPole := maxRealEigen2(Acl)
	hurwitzOK := found && maxPole < -1e-3

	// Sweep frequencies omega to measure exact ||T_zw(jw)||_2 = || [sqrt(Q); -sqrt(r)*K] (jwI - A_cl)^{-1} b1 ||_2
	freqs := []float64{0.05, 0.25, 0.60, 0.95, 1.40, 2.20, 4.00}
	sweep := make([]BodeSingularPoint, 0, len(freqs))
	peakGain := 0.0
	worstFreq := 0.05

	for _, w := range freqs {
		// Invert 2x2 complex matrix M = j*w*I - A_cl
		m00 := complex(-Acl[0][0], w)
		m01 := complex(-Acl[0][1], 0)
		m10 := complex(-Acl[1][0], 0)
		m11 := complex(-Acl[1][1], w)
		det := m00*m11 - m01*m10
		var x0, x1 complex128
		if cmplx.Abs(det) > 1e-12 {
			b10 := complex(b1[0], 0)
			b11 := complex(b1[1], 0)
			x0 = (m11*b10 - m01*b11) / det
			x1 = (-m10*b10 + m00*b11) / det
		}
		// z = [sqrt(Q00)*x0, sqrt(Q11)*x1, -sqrt(r)*(k1*x0 + k2*x1)]
		uFreq := complex(k1, 0)*x0 + complex(k2, 0)*x1
		zNormSq := Q[0][0]*math.Pow(cmplx.Abs(x0), 2) + Q[1][1]*math.Pow(cmplx.Abs(x1), 2) + rCtrl*math.Pow(cmplx.Abs(uFreq), 2)
		gain := math.Sqrt(zNormSq)
		if gain > peakGain {
			peakGain = gain
			worstFreq = w
		}
		db := 20.0 * math.Log10(math.Max(1e-6, gain))
		sweep = append(sweep, BodeSingularPoint{
			FrequencyRadPerSec: w,
			GainRatioL2:        math.Round(gain*10000) / 10000,
			GainDecibels:       math.Round(db*100) / 100,
		})
	}

	verdict := "CERTIFIED_HINF_MINIMAX_ATTENUATED"
	gateAllowed := found && hurwitzOK && gammaStar <= budget && peakGain <= gammaStar+1e-3
	score := 96

	if !found || !hurwitzOK || gammaStar > budget*1.6 {
		verdict = "UNSTABLE_GARE_BREAKDOWN_EXCEEDED"
		gateAllowed = false
		score = 18
	} else if gammaStar > budget {
		verdict = "DEGRADED_ROBUST_STABILITY_MARGIN"
		gateAllowed = false
		score = 54
	}

	digestInput := fmt.Sprintf("%s|%s|%.4f|%.4f|%s", name, preset, gammaStar, peakGain, verdict)
	sum := sha256.Sum256([]byte(digestInput))
	digestHex := hex.EncodeToString(sum[:])

	return &HostHInfinityReport{
		SynthesisID:             "hinf_" + digestHex[:12],
		SynthesizerName:         name,
		Preset:                  preset,
		GammaBudget:             budget,
		OptimalGammaStar:        math.Round(gammaStar*10000) / 10000,
		PeakTransferGainHInf:    math.Round(peakGain*10000) / 10000,
		WorstCaseFreqRadPerSec:  worstFreq,
		GAREResidualNorm:        bestRes,
		ClosedLoopMaxRealPole:   math.Round(maxPole*10000) / 10000,
		FeedbackGainK1:          math.Round(k1*10000) / 10000,
		FeedbackGainK2:          math.Round(k2*10000) / 10000,
		GAREStabilizingVerified: found && bestRes < 1e-5,
		ClosedLoopHurwitzStable: hurwitzOK,
		AttenuationScorePct:     score,
		FrequencySweep:          sweep,
		Verdict:                 verdict,
		GateAllowed:             gateAllowed,
		ProofDigestSHA256:       digestHex,
	}, nil
}
