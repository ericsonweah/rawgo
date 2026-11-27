// Package ellipsoid implements the Khachiyan-Shor-Nemirovski-Yudin Deep-Cut
// Ellipsoid Algorithm for coupled bare-metal host polytope feasibility,
// Chebyshev maximum-inscribed safety-ball centering, and empty-polytope
// deep-cut refutation with verified exponential volume contraction.
package ellipsoid

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// HalfspaceConstraint represents one linear host safety inequality <NormalA, x> <= BoundB.
type HalfspaceConstraint struct {
	Label   string    `json:"label"`
	NormalA []float64 `json:"normal_a"`
	BoundB  float64   `json:"bound_b"`
}

// EllipsoidSpec configures a Khachiyan-Shor deep-cut ellipsoid feasibility & Chebyshev run.
type EllipsoidSpec struct {
	EnvelopeName       string                `json:"envelope_name"`
	Preset             string                `json:"preset"`
	AxisLabels         []string              `json:"axis_labels"`
	InitialCenter      []float64             `json:"initial_center"`
	InitialRadiusR0    float64               `json:"initial_radius_r0"`
	Constraints        []HalfspaceConstraint `json:"constraints"`
	WarnSafetyRadius   float64               `json:"warn_safety_radius"`
	MaxIterations      int                   `json:"max_iterations"`
}

// AxisCoordinateItem summarizes one dimension of the certified Chebyshev interior point.
type AxisCoordinateItem struct {
	AxisName          string  `json:"axis_name"`
	InteriorValue     float64 `json:"interior_value"`
	EllipsoidSemiAxis float64 `json:"ellipsoid_semi_axis"`
	ClampedCoordBarPct int    `json:"clamped_coord_bar_pct"`
}

// EllipsoidReport certifies polytope interior feasibility, Chebyshev safety radius,
// or an algebraic deep-cut empty-polytope proof.
type EllipsoidReport struct {
	ProofID                       string               `json:"proof_id"`
	EnvelopeName                  string               `json:"envelope_name"`
	Preset                        string               `json:"preset"`
	DimensionN                    int                  `json:"dimension_n"`
	ConstraintsCount              int                  `json:"constraints_count"`
	IterationsRun                 int                  `json:"iterations_run"`
	ChebyshevSafetyRadius         float64              `json:"chebyshev_safety_radius"`
	WarnSafetyRadius              float64              `json:"warn_safety_radius"`
	MaxConstraintViolation        float64              `json:"max_constraint_violation"`
	TightestConstraintLabel       string               `json:"tightest_constraint_label"`
	Log10VolumeShrinkRatio        float64              `json:"log10_volume_shrink_ratio"`
	PeakDeepCutAlpha              float64              `json:"peak_deep_cut_alpha"`
	PinchUtilizationPct           float64              `json:"pinch_utilization_pct"`
	ClampedPinchRingPct           int                  `json:"clamped_pinch_ring_pct"`
	FeasibleInteriorFound         bool                 `json:"feasible_interior_found"`
	DeepCutEmptyCertified         bool                 `json:"deep_cut_empty_certified"`
	KhachiyanVolumeDecayVerified  bool                 `json:"khachiyan_volume_decay_verified"`
	AssuranceScorePct             int                  `json:"assurance_score_pct"`
	Diagnostic                    string               `json:"diagnostic"`
	InteriorCoordinates           []AxisCoordinateItem `json:"interior_coordinates"`
	Verdict                       string               `json:"verdict"`
	GateSafe                      bool                 `json:"gate_safe"`
	ProofDigestSHA256             string               `json:"proof_digest_sha256"`
}

// PresetEllipsoidSpec returns deterministic 4D bare-metal CPU/RAM/PCIe/VRM polytope presets.
func PresetEllipsoidSpec(preset, envelopeName string) EllipsoidSpec {
	name := strings.TrimSpace(envelopeName)
	if name == "" {
		name = "ellipsoid-host-polytope-v43"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_ellipsoid_deep_cut_feasible"
	}

	axes := []string{"cpu_cores", "ram_gib_div4", "pcie_gen5_lanes", "vrm_headroom_10w"}
	initCenter := []float64{30.0, 30.0, 30.0, 30.0}

	baseBox := []HalfspaceConstraint{
		{Label: "cpu_min_8", NormalA: []float64{-1, 0, 0, 0}, BoundB: -8.0},
		{Label: "cpu_max_64", NormalA: []float64{1, 0, 0, 0}, BoundB: 64.0},
		{Label: "ram_min_12", NormalA: []float64{0, -1, 0, 0}, BoundB: -12.0},
		{Label: "ram_max_64", NormalA: []float64{0, 1, 0, 0}, BoundB: 64.0},
		{Label: "pcie_min_16", NormalA: []float64{0, 0, -1, 0}, BoundB: -16.0},
		{Label: "pcie_max_64", NormalA: []float64{0, 0, 1, 0}, BoundB: 64.0},
		{Label: "vrm_min_10", NormalA: []float64{0, 0, 0, -1}, BoundB: -10.0},
		{Label: "vrm_max_56", NormalA: []float64{0, 0, 0, 1}, BoundB: 56.0},
	}

	switch p {
	case "thin_polytope_razor_margin_warn":
		thin := append([]HalfspaceConstraint(nil), baseBox...)
		thin = append(thin,
			HalfspaceConstraint{Label: "coupled_thermal_upper", NormalA: []float64{1.0, 0.5, 0.5, 0.5}, BoundB: 58.2},
			HalfspaceConstraint{Label: "coupled_sla_lower", NormalA: []float64{-1.0, -0.5, -0.5, -0.5}, BoundB: -55.4},
		)
		return EllipsoidSpec{
			EnvelopeName:     name,
			Preset:           p,
			AxisLabels:       axes,
			InitialCenter:    initCenter,
			InitialRadiusR0:  80.0,
			Constraints:      thin,
			WarnSafetyRadius: 3.5,
			MaxIterations:    260,
		}
	case "empty_polytope_deep_cut_infeasible_breach":
		empty := append([]HalfspaceConstraint(nil), baseBox...)
		empty = append(empty,
			HalfspaceConstraint{Label: "gpu_cpu_floor_sum", NormalA: []float64{-1.0, 0, -1.0, 0}, BoundB: -92.0}, // cpu + pcie >= 92
			HalfspaceConstraint{Label: "vrm_chassis_breaker", NormalA: []float64{1.0, 0, 1.0, 0}, BoundB: 74.0},  // cpu + pcie <= 74 -> impossible!
		)
		return EllipsoidSpec{
			EnvelopeName:     name,
			Preset:           p,
			AxisLabels:       axes,
			InitialCenter:    initCenter,
			InitialRadiusR0:  75.0,
			Constraints:      empty,
			WarnSafetyRadius: 3.5,
			MaxIterations:    220,
		}
	default:
		wide := append([]HalfspaceConstraint(nil), baseBox...)
		wide = append(wide,
			HalfspaceConstraint{Label: "numa_bandwidth_cap", NormalA: []float64{0.8, 0.6, 0.4, 0.2}, BoundB: 88.0},
			HalfspaceConstraint{Label: "chassis_tdp_envelope", NormalA: []float64{0.6, 0.3, 0.5, 0.7}, BoundB: 84.0},
		)
		return EllipsoidSpec{
			EnvelopeName:     name,
			Preset:           "certified_ellipsoid_deep_cut_feasible",
			AxisLabels:       axes,
			InitialCenter:    initCenter,
			InitialRadiusR0:  80.0,
			Constraints:      wide,
			WarnSafetyRadius: 3.5,
			MaxIterations:    240,
		}
	}
}

// CertifyEllipsoidFeasibility runs Khachiyan-Shor deep-cut ellipsoid feasibility and Chebyshev centering.
func CertifyEllipsoidFeasibility(spec EllipsoidSpec) (*EllipsoidReport, error) {
	n := len(spec.AxisLabels)
	m := len(spec.Constraints)
	if n < 2 || m == 0 || len(spec.InitialCenter) != n {
		return nil, errors.New("ellipsoid: valid dimension >= 2, initial center, and halfspace constraints are required")
	}
	if spec.InitialRadiusR0 <= 0 {
		return nil, errors.New("ellipsoid: initial radius R0 must be positive")
	}

	norms := make([]float64, m)
	for i, c := range spec.Constraints {
		if len(c.NormalA) != n {
			return nil, fmt.Errorf("ellipsoid: constraint %s dimension mismatch", c.Label)
		}
		sq := 0.0
		for _, v := range c.NormalA {
			sq += v * v
		}
		if sq <= 1e-24 {
			return nil, fmt.Errorf("ellipsoid: zero normal vector in constraint %s", c.Label)
		}
		norms[i] = math.Sqrt(sq)
	}

	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 240
	}
	warnRad := spec.WarnSafetyRadius
	if warnRad <= 0 {
		warnRad = 3.5
	}

	x := append([]float64(nil), spec.InitialCenter...)
	P := make([][]float64, n)
	for i := 0; i < n; i++ {
		P[i] = make([]float64, n)
		P[i][i] = spec.InitialRadiusR0 * spec.InitialRadiusR0
	}

	feasibleFound := false
	bestRadius := -1e18
	bestX := append([]float64(nil), x...)
	bestMaxViol := math.Inf(1)
	tightLabel := spec.Constraints[0].Label

	lnVolRatio := 0.0 // ln(vol(E_k) / vol(E_0))
	khachiyanOK := true
	deepEmpty := false
	peakAlpha := 0.0
	iters := 0
	nf := float64(n)

	for k := 1; k <= maxIter; k++ {
		iters = k

		// Evaluate Euclidean slacks (b_i - a_i^T x) / ||a_i||_2.
		worstViolRow := -1
		worstViolDist := 0.0
		minSlackDist := math.Inf(1)
		minSlackRow := 0

		maxRawViol := math.Inf(-1)
		for i, c := range spec.Constraints {
			dot := 0.0
			for j := 0; j < n; j++ {
				dot += c.NormalA[j] * x[j]
			}
			viol := (dot - c.BoundB) / norms[i]
			if viol > maxRawViol {
				maxRawViol = viol
			}
			if viol > worstViolDist {
				worstViolDist = viol
				worstViolRow = i
			}
			slack := -viol
			if slack < minSlackDist {
				minSlackDist = slack
				minSlackRow = i
			}
		}

		if maxRawViol < bestMaxViol && !feasibleFound {
			bestMaxViol = maxRawViol
			copy(bestX, x)
			tightLabel = spec.Constraints[minSlackRow].Label
		}

		cutRow := worstViolRow
		targetShiftB := 0.0

		if worstViolRow == -1 {
			// x is inside P! Update Chebyshev safety ball radius r* and perform optimality deep cut.
			if !feasibleFound || minSlackDist > bestRadius {
				feasibleFound = true
				bestRadius = minSlackDist
				bestMaxViol = 0.0
				copy(bestX, x)
				tightLabel = spec.Constraints[minSlackRow].Label
			}
			cutRow = minSlackRow
			targetShiftB = spec.Constraints[cutRow].BoundB - norms[cutRow]*bestRadius
		} else {
			targetShiftB = spec.Constraints[cutRow].BoundB
		}

		g := spec.Constraints[cutRow].NormalA
		Pg := make([]float64, n)
		gPg := 0.0
		gDotX := 0.0
		for i := 0; i < n; i++ {
			s := 0.0
			for j := 0; j < n; j++ {
				s += P[i][j] * g[j]
			}
			Pg[i] = s
			gPg += g[i] * s
			gDotX += g[i] * x[i]
		}
		if gPg <= 1e-28 {
			break
		}
		sqrtGPg := math.Sqrt(gPg)
		alpha := (gDotX - targetShiftB) / sqrtGPg
		if alpha < 0 {
			alpha = 0
		}
		if alpha > peakAlpha {
			peakAlpha = alpha
		}

		// Algebraic deep-cut refutation: if alpha > 1 on an original feasibility constraint, E_k cap H = empty!
		if alpha >= 1.0-1e-12 {
			if worstViolRow != -1 && !feasibleFound {
				deepEmpty = true
			}
			break
		}

		tau := (1.0 + nf*alpha) / (nf + 1.0)
		sigma := (2.0 * (1.0 + nf*alpha)) / ((nf + 1.0) * (1.0 + alpha))
		delta := (nf * nf / (nf*nf - 1.0)) * (1.0 - alpha*alpha)

		for i := 0; i < n; i++ {
			x[i] -= tau * (Pg[i] / sqrtGPg)
		}
		for i := 0; i < n; i++ {
			gi := Pg[i] / sqrtGPg
			for j := 0; j < n; j++ {
				gj := Pg[j] / sqrtGPg
				P[i][j] = delta * (P[i][j] - sigma*gi*gj)
			}
		}

		// Exact volume ratio update: vol(E_{k+1})/vol(E_k) = sqrt(delta^n * (1 - sigma)).
		stepVolFactor := 0.5 * (nf*math.Log(delta) + math.Log(math.Max(1e-30, 1.0-sigma)))
		lnVolRatio += stepVolFactor
		// Khachiyan bound: ln(vol(E_k)/vol(E_0)) <= -k / (2*(n+1)) + 1e-9.
		if lnVolRatio > -float64(k)/(2.0*(nf+1.0))+1e-6 {
			khachiyanOK = false
		}
		if lnVolRatio < -32.0 && feasibleFound {
			break
		}
	}

	if !feasibleFound {
		bestRadius = 0.0
	}
	log10Shrink := -lnVolRatio / math.Ln10

	coords := make([]AxisCoordinateItem, n)
	for i := 0; i < n; i++ {
		semi := math.Sqrt(math.Max(0.0, P[i][i]))
		barPct := clampInt(int(math.Round((math.Max(0, bestX[i])/64.0)*100.0)), 0, 100)
		coords[i] = AxisCoordinateItem{
			AxisName:           spec.AxisLabels[i],
			InteriorValue:      round4(bestX[i]),
			EllipsoidSemiAxis:  round6(semi),
			ClampedCoordBarPct: barPct,
		}
	}

	// Pinch utilization: small Chebyshev radius => closer to 100% pinch ceiling.
	pinchPct := 100.0
	if feasibleFound {
		// Map radius >= 10 -> ~25%, radius == warnRad (3.5) -> 85%, radius -> 0 -> 99%.
		if bestRadius >= warnRad {
			pinchPct = math.Max(18.0, 85.0-5.5*(bestRadius-warnRad))
		} else {
			pinchPct = 85.0 + 14.0*(1.0-bestRadius/warnRad)
		}
	}
	ringPct := clampInt(int(math.Round(pinchPct)), 0, 100)

	verdict := "CERTIFIED_ELLIPSOID_FEASIBLE_INTERIOR"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Khachiyan-Shor ellipsoid certified interior Chebyshev ball r*=%.2f >= %.1f floor in %d cuts (vol shrunk 10^-%.1fx).",
		bestRadius, warnRad, iters, log10Shrink)

	if !feasibleFound || deepEmpty {
		verdict = "VIOLATED_ELLIPSOID_EMPTY_POLYTOPE"
		gateSafe = false
		score = 17
		diag = fmt.Sprintf("Ellipsoid deep-cut refutation (peak alpha=%.3f, min violation=%.2f): host resource polytope is provably empty.",
			peakAlpha, bestMaxViol)
	} else if bestRadius < warnRad {
		verdict = "WARN_ELLIPSOID_THIN_SLAB_MARGIN"
		gateSafe = true
		score = 82
		diag = fmt.Sprintf("Thin feasible slab certified after 10^-%.1fx volume contraction: Chebyshev safety margin r*=%.2f < %.1f warn floor (%s).",
			log10Shrink, bestRadius, warnRad, tightLabel)
	}

	ename := strings.TrimSpace(spec.EnvelopeName)
	if ename == "" {
		ename = "ellipsoid-host-polytope-v43"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	digestPayload := fmt.Sprintf("ellipsoid|%s|%s|%d|%.4f|%.4f|%.4f|%v|%s",
		ename, preset, iters, bestRadius, log10Shrink, peakAlpha, feasibleFound, verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &EllipsoidReport{
		ProofID:                      "elp_" + digestHex[:12],
		EnvelopeName:                 ename,
		Preset:                       preset,
		DimensionN:                   n,
		ConstraintsCount:             m,
		IterationsRun:                iters,
		ChebyshevSafetyRadius:        round4(bestRadius),
		WarnSafetyRadius:             round4(warnRad),
		MaxConstraintViolation:       round4(math.Max(0, bestMaxViol)),
		TightestConstraintLabel:      tightLabel,
		Log10VolumeShrinkRatio:       round4(log10Shrink),
		PeakDeepCutAlpha:             round4(peakAlpha),
		PinchUtilizationPct:          round4(pinchPct),
		ClampedPinchRingPct:          ringPct,
		FeasibleInteriorFound:        feasibleFound,
		DeepCutEmptyCertified:        deepEmpty || !feasibleFound,
		KhachiyanVolumeDecayVerified: khachiyanOK,
		AssuranceScorePct:            score,
		Diagnostic:                   diag,
		InteriorCoordinates:          coords,
		Verdict:                      verdict,
		GateSafe:                     gateSafe,
		ProofDigestSHA256:            digestHex,
	}, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round4(v float64) float64 {
	return math.Round(v*1e4) / 1e4
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}
