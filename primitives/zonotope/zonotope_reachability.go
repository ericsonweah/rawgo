package zonotope

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Verdict constants for Zonotope Minkowski Set-Propagation & Girard Order-Reduction Reachability.
const (
	VerdictCertifiedZonotopeSafe = "CERTIFIED_ZONOTOPE_TUBE_DISJOINT_SAFE"
	VerdictWarnGirardGraze       = "WARN_GIRARD_ORDER_REDUCTION_GRAZE"
	VerdictViolatedHyperplane    = "VIOLATED_ZONOTOPE_HYPERPLANE_BREACH"
)

// HalfspaceGuard defines an unsafe threshold boundary a^T x <= b on R^3 (CPU, DRAM, Thermal).
type HalfspaceGuard struct {
	GuardLabel string     `json:"guard_label"`
	Normal     [3]float64 `json:"normal"`
	Bound      float64    `json:"bound"`
}

// ZonotopeSpec configures multi-step affine Minkowski propagation X_{k+1} = A X_k (+) u (+) W with Girard reduction.
type ZonotopeSpec struct {
	HostProfileName   string           `json:"host_profile_name"`
	Preset            string           `json:"preset"`
	HorizonSteps      int              `json:"horizon_steps"`
	MaxOrderM         int              `json:"max_order_m"` // Max generators = MaxOrderM * 3
	MatrixA           [3][3]float64    `json:"matrix_a"`
	DriftU            [3]float64       `json:"drift_u"`
	InitialCenter     [3]float64       `json:"initial_center"`
	InitialGenerators [][3]float64     `json:"initial_generators"`
	DisturbanceGens   [][3]float64     `json:"disturbance_gens"`
	Guards            []HalfspaceGuard `json:"guards"`
}

// StepTubeAudit records the reachable zonotope center, generator count, and tightest guard margin at step k.
type StepTubeAudit struct {
	Step              int        `json:"step"`
	Center            [3]float64 `json:"center"`
	GeneratorsBefore  int        `json:"generators_before"`
	GeneratorsAfter   int        `json:"generators_after"`
	TightestGuard     string     `json:"tightest_guard"`
	SupportValue      float64    `json:"support_value"`
	GuardMargin       float64    `json:"guard_margin"`
	GirardReduced     bool       `json:"girard_reduced"`
}

// ZonotopeReport summarizes exact support-function hyperplane margins and Girard outer-inclusion soundness.
type ZonotopeReport struct {
	ProofID                string          `json:"proof_id"`
	HostProfileName        string          `json:"host_profile_name"`
	Preset                 string          `json:"preset"`
	Dimension              int             `json:"dimension"`
	HorizonSteps           int             `json:"horizon_steps"`
	MaxAllowedGenerators   int             `json:"max_allowed_generators"`
	TotalReductionsApplied int             `json:"total_reductions_applied"`
	MinSafetyMargin        float64         `json:"min_safety_margin"`
	WorstGuardLabel        string          `json:"worst_guard_label"`
	WorstStep              int             `json:"worst_step"`
	PeakSupportRatioPct    float64         `json:"peak_support_ratio_pct"`
	OuterInclusionSound    bool            `json:"outer_inclusion_sound"`
	AllGuardsSatisfied     bool            `json:"all_guards_satisfied"`
	SafetyScorePct         int             `json:"safety_score_pct"`
	Diagnostic             string          `json:"diagnostic"`
	TubeSteps              []StepTubeAudit `json:"tube_steps"`
	Verdict                string          `json:"verdict"`
	GateSafe               bool            `json:"gate_safe"`
	ProofDigestSHA256      string          `json:"proof_digest_sha256"`
}

// PresetZonotopeSpec returns deterministic 3D (CPU, DRAM, Thermal) host reachability regimes for Wave 30.
func PresetZonotopeSpec(preset, profileName string) ZonotopeSpec {
	name := strings.TrimSpace(profileName)
	if name == "" {
		name = "baremetal-cpu-dram-thermal-zono-v34"
	}
	baseA := [3][3]float64{
		{0.75, 0.04, 0.00},
		{0.03, 0.78, 0.00},
		{0.06, 0.02, 0.76},
	}
	guards := []HalfspaceGuard{
		{GuardLabel: "cpu_saturation_ceiling", Normal: [3]float64{1, 0, 0}, Bound: 0.90},
		{GuardLabel: "dram_oom_wall", Normal: [3]float64{0, 1, 0}, Bound: 0.88},
		{GuardLabel: "junction_thermal_95c", Normal: [3]float64{0, 0, 1}, Bound: 0.85},
		{GuardLabel: "coupled_rack_power_cap", Normal: [3]float64{0.5, 0.3, 0.5}, Bound: 1.05},
	}
	initGens := [][3]float64{
		{0.025, 0.005, 0.004},
		{0.004, 0.025, 0.004},
		{0.003, 0.003, 0.020},
	}

	p := strings.TrimSpace(preset)
	switch p {
	case "girard_order_reduction_boundary_graze":
		// Steady center c* = [0.66, 0.64, 0.695] with u = (I - A)c* and MaxOrderM = 2 (6 generators):
		// Girard interval-hull reduction keeps Z_exact inside Z_reduced, grazing junction_thermal_95c with margin ~ +0.022 in (0, 0.06)!
		return ZonotopeSpec{
			HostProfileName:   name,
			Preset:            p,
			HorizonSteps:      10,
			MaxOrderM:         2,
			MatrixA:           baseA,
			DriftU:            [3]float64{0.1394, 0.1210, 0.1144},
			InitialCenter:     [3]float64{0.66, 0.64, 0.695},
			InitialGenerators: initGens,
			DisturbanceGens: [][3]float64{
				{0.014, 0.010, 0.017},
				{0.010, -0.010, 0.013},
			},
			Guards: guards,
		}
	case "unclamped_burst_hyperplane_breach":
		// Elevated burst load + disturbance intersects junction_thermal_95c & cpu_saturation_ceiling (margin < 0)!
		return ZonotopeSpec{
			HostProfileName:   name,
			Preset:            p,
			HorizonSteps:      10,
			MaxOrderM:         3,
			MatrixA:           baseA,
			DriftU:            [3]float64{0.215, 0.195, 0.205},
			InitialCenter:     [3]float64{0.72, 0.70, 0.76},
			InitialGenerators: initGens,
			DisturbanceGens: [][3]float64{
				{0.024, 0.018, 0.026},
				{0.016, -0.015, 0.020},
			},
			Guards: guards,
		}
	default:
		// Damped host load c* ~ [0.51, 0.50, 0.54] with wide margin > +0.18 across all 4 guards!
		return ZonotopeSpec{
			HostProfileName:   name,
			Preset:            "certified_damped_host_zonotope_tube",
			HorizonSteps:      10,
			MaxOrderM:         4,
			MatrixA:           baseA,
			DriftU:            [3]float64{0.107, 0.095, 0.089},
			InitialCenter:     [3]float64{0.50, 0.49, 0.52},
			InitialGenerators: initGens,
			DisturbanceGens: [][3]float64{
				{0.012, 0.008, 0.012},
				{0.008, -0.007, 0.009},
			},
			Guards: guards,
		}
	}
}

// VerifyZonotopeReachability propagates the affine zonotope tube across HorizonSteps with Girard L1-Linf
// order reduction and evaluates exact support-function margins against all HalfspaceGuards.
func VerifyZonotopeReachability(spec ZonotopeSpec) (*ZonotopeReport, error) {
	if len(spec.Guards) == 0 {
		return nil, errors.New("zonotope: at least one HalfspaceGuard is required")
	}
	steps := spec.HorizonSteps
	if steps < 1 || steps > 60 {
		steps = 10
	}
	orderM := spec.MaxOrderM
	if orderM < 1 || orderM > 20 {
		orderM = 3
	}
	maxGens := maxInt(3, orderM*3)

	center := spec.InitialCenter
	gens := make([][3]float64, len(spec.InitialGenerators))
	copy(gens, spec.InitialGenerators)

	minMargin := math.MaxFloat64
	worstGuard := spec.Guards[0].GuardLabel
	worstStep := 0
	peakRatioPct := 0.0
	reductions := 0
	inclusionOK := true

	testDirs := [][3]float64{
		{1, 0, 0}, {0, 1, 0}, {0, 0, 1},
		{1, 1, 1}, {1, -1, 0.5}, {-0.5, 0.8, -1.0},
	}

	audits := make([]StepTubeAudit, 0, steps+1)

	evalStep := func(k int, c [3]float64, g [][3]float64, beforeCnt int, reduced bool) {
		stepMin := math.MaxFloat64
		stepGuard := spec.Guards[0].GuardLabel
		stepSupp := 0.0
		for _, gd := range spec.Guards {
			supp := supportFunc(c, g, gd.Normal)
			margin := gd.Bound - supp
			if gd.Bound > 1e-9 {
				if r := 100.0 * supp / gd.Bound; r > peakRatioPct {
					peakRatioPct = r
				}
			}
			if margin < stepMin {
				stepMin = margin
				stepGuard = gd.GuardLabel
				stepSupp = supp
			}
			if margin < minMargin {
				minMargin = margin
				worstGuard = gd.GuardLabel
				worstStep = k
			}
		}
		audits = append(audits, StepTubeAudit{
			Step:             k,
			Center:           c,
			GeneratorsBefore: beforeCnt,
			GeneratorsAfter:  len(g),
			TightestGuard:    stepGuard,
			SupportValue:     stepSupp,
			GuardMargin:      stepMin,
			GirardReduced:    reduced,
		})
	}

	evalStep(0, center, gens, len(gens), false)

	for k := 1; k <= steps; k++ {
		// Linear image + drift: c_{k} = A c_{k-1} + u
		center = addVec3(matVec3(spec.MatrixA, center), spec.DriftU)

		// Minkowski sum: concatenate A * gens and DisturbanceGens
		nextGens := make([][3]float64, 0, len(gens)+len(spec.DisturbanceGens))
		for _, g := range gens {
			ag := matVec3(spec.MatrixA, g)
			if norm1Vec3(ag) > 1e-12 {
				nextGens = append(nextGens, ag)
			}
		}
		for _, w := range spec.DisturbanceGens {
			if norm1Vec3(w) > 1e-12 {
				nextGens = append(nextGens, w)
			}
		}

		beforeCnt := len(nextGens)
		reduced := false
		if beforeCnt > maxGens {
			reducedGens := girardOrderReduce3D(nextGens, maxGens)
			// Verify outer-approximation inclusion h_{reduced}(d) >= h_{exact}(d) - 1e-12:
			for _, d := range testDirs {
				if supportFunc(center, reducedGens, d)+1e-12 < supportFunc(center, nextGens, d) {
					inclusionOK = false
				}
			}
			nextGens = reducedGens
			reduced = true
			reductions++
		}
		gens = nextGens
		evalStep(k, center, gens, beforeCnt, reduced)
	}

	allSafe := minMargin >= 0.0

	var verdict, diag string
	var gateSafe bool
	var score int

	if !allSafe || !inclusionOK {
		verdict = VerdictViolatedHyperplane
		gateSafe = false
		score = 0
		diag = fmt.Sprintf("Zonotope reachability BREACHED %s at step k=%d: support margin=%+.4f < 0 (peak guard ratio=%.1f%%, Girard reductions=%d).",
			worstGuard, worstStep, minMargin, peakRatioPct, reductions)
	} else if minSafetyGraze(minMargin) {
		verdict = VerdictWarnGirardGraze
		gateSafe = true
		score = 72
		diag = fmt.Sprintf("Girard order-reduced zonotope tube safe but grazing %s at k=%d: margin=%+.4f in [0, 0.06) (%d reductions, outer inclusion sound=%v).",
			worstGuard, worstStep, minMargin, reductions, inclusionOK)
	} else {
		verdict = VerdictCertifiedZonotopeSafe
		gateSafe = true
		score = 99
		diag = fmt.Sprintf("Certified disjoint zonotope reachability tube across %d steps: min margin=%+.4f on %s (peak ratio=%.1f%%, %d Girard reductions).",
			steps, minMargin, worstGuard, peakRatioPct, reductions)
	}

	pName := strings.TrimSpace(spec.HostProfileName)
	if pName == "" {
		pName = "baremetal-cpu-dram-thermal-zono-v34"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeZonoDigest(pName, preset, verdict, minMargin, worstGuard, worstStep, reductions)

	return &ZonotopeReport{
		ProofID:                "zn_" + digest[:12],
		HostProfileName:        pName,
		Preset:                 preset,
		Dimension:              3,
		HorizonSteps:           steps,
		MaxAllowedGenerators:   maxGens,
		TotalReductionsApplied: reductions,
		MinSafetyMargin:        minMargin,
		WorstGuardLabel:        worstGuard,
		WorstStep:              worstStep,
		PeakSupportRatioPct:    peakRatioPct,
		OuterInclusionSound:    inclusionOK,
		AllGuardsSatisfied:     allSafe,
		SafetyScorePct:         score,
		Diagnostic:             diag,
		TubeSteps:              audits,
		Verdict:                verdict,
		GateSafe:               gateSafe,
		ProofDigestSHA256:      digest,
	}, nil
}

func minSafetyGraze(m float64) bool {
	return m >= 0.0 && m < 0.06
}

// girardOrderReduce3D reduces p > maxGens generators to maxGens while guaranteeing Z(G) subseteq Z(G_red).
func girardOrderReduce3D(gens [][3]float64, maxGens int) [][3]float64 {
	if len(gens) <= maxGens {
		return gens
	}
	type scoredGen struct {
		g     [3]float64
		score float64
	}
	scored := make([]scoredGen, len(gens))
	for i, g := range gens {
		l1 := math.Abs(g[0]) + math.Abs(g[1]) + math.Abs(g[2])
		linf := math.Max(math.Abs(g[0]), math.Max(math.Abs(g[1]), math.Abs(g[2])))
		scored[i] = scoredGen{g: g, score: l1 - linf}
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].score < scored[j].score
	})

	keepUnreduced := maxInt(0, maxGens-3)
	foldCnt := len(scored) - keepUnreduced
	var boxDiag [3]float64
	for i := 0; i < foldCnt; i++ {
		boxDiag[0] += math.Abs(scored[i].g[0])
		boxDiag[1] += math.Abs(scored[i].g[1])
		boxDiag[2] += math.Abs(scored[i].g[2])
	}

	out := make([][3]float64, 0, maxGens)
	for i := foldCnt; i < len(scored); i++ {
		out = append(out, scored[i].g)
	}
	if boxDiag[0] > 1e-12 {
		out = append(out, [3]float64{boxDiag[0], 0, 0})
	}
	if boxDiag[1] > 1e-12 {
		out = append(out, [3]float64{0, boxDiag[1], 0})
	}
	if boxDiag[2] > 1e-12 {
		out = append(out, [3]float64{0, 0, boxDiag[2]})
	}
	return out
}

func supportFunc(c [3]float64, gens [][3]float64, dir [3]float64) float64 {
	val := dir[0]*c[0] + dir[1]*c[1] + dir[2]*c[2]
	for _, g := range gens {
		val += math.Abs(dir[0]*g[0] + dir[1]*g[1] + dir[2]*g[2])
	}
	return val
}

func matVec3(a [3][3]float64, x [3]float64) [3]float64 {
	return [3]float64{
		a[0][0]*x[0] + a[0][1]*x[1] + a[0][2]*x[2],
		a[1][0]*x[0] + a[1][1]*x[1] + a[1][2]*x[2],
		a[2][0]*x[0] + a[2][1]*x[1] + a[2][2]*x[2],
	}
}

func addVec3(a, b [3]float64) [3]float64 {
	return [3]float64{a[0] + b[0], a[1] + b[1], a[2] + b[2]}
}

func norm1Vec3(x [3]float64) float64 {
	return math.Abs(x[0]) + math.Abs(x[1]) + math.Abs(x[2])
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func computeZonoDigest(name, preset, verdict string, margin float64, guard string, step, red int) string {
	payload := fmt.Sprintf("name=%s|preset=%s|verdict=%s|margin=%.6f|guard=%s|step=%d|red=%d",
		name, preset, verdict, margin, guard, step, red)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
