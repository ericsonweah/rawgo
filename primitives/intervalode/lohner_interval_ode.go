// Package intervalode implements Lohner's QR-Preconditioned Parallelotope and
// Validated Picard-Lindelof Interval Taylor-Model ODE Flowpipe Encloser for
// nonlinear continuous-time host electro-thermal and voltage-droop transients,
// guaranteeing rigorous continuous-time safety tubes while suppressing Moore's wrapping effect.
package intervalode

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Interval represents a closed real interval [Lo, Hi] with outward rounding inflation.
type Interval struct {
	Lo float64 `json:"lo"`
	Hi float64 `json:"hi"`
}

const ulpPad = 4.440892098500626e-16 // 2 * machine epsilon outward safety pad

func iv(lo, hi float64) Interval {
	if lo > hi {
		lo, hi = hi, lo
	}
	span := math.Max(1.0, math.Max(math.Abs(lo), math.Abs(hi)))
	return Interval{Lo: lo - span*ulpPad, Hi: hi + span*ulpPad}
}

func ivExact(v float64) Interval { return Interval{Lo: v, Hi: v} }
func (a Interval) mid() float64  { return 0.5 * (a.Lo + a.Hi) }
func (a Interval) rad() float64  { return 0.5 * (a.Hi - a.Lo) }
func (a Interval) width() float64 {
	if a.Hi < a.Lo {
		return 0
	}
	return a.Hi - a.Lo
}

func ivAdd(a, b Interval) Interval { return iv(a.Lo+b.Lo, a.Hi+b.Hi) }
func ivSub(a, b Interval) Interval { return iv(a.Lo-b.Hi, a.Hi-b.Lo) }

func ivMul(a, b Interval) Interval {
	p1 := a.Lo * b.Lo
	p2 := a.Lo * b.Hi
	p3 := a.Hi * b.Lo
	p4 := a.Hi * b.Hi
	lo := math.Min(math.Min(p1, p2), math.Min(p3, p4))
	hi := math.Max(math.Max(p1, p2), math.Max(p3, p4))
	return iv(lo, hi)
}

func ivScale(s float64, a Interval) Interval {
	if s >= 0 {
		return iv(s*a.Lo, s*a.Hi)
	}
	return iv(s*a.Hi, s*a.Lo)
}

func ivSq(a Interval) Interval {
	p1 := a.Lo * a.Lo
	p2 := a.Hi * a.Hi
	if a.Lo <= 0 && a.Hi >= 0 {
		return iv(0, math.Max(p1, p2))
	}
	return iv(math.Min(p1, p2), math.Max(p1, p2))
}

func ivContains(outer, inner Interval) bool {
	return outer.Lo <= inner.Lo+1e-12 && outer.Hi >= inner.Hi-1e-12
}

// IntervalODESpec configures a 3-state nonlinear host electro-thermal ODE flowpipe integration.
// State vector x = [die_temp_c, vrm_temp_c, rail_droop_mv].
type IntervalODESpec struct {
	ModelName        string      `json:"model_name"`
	Preset           string      `json:"preset"`
	StepSizeSec      float64     `json:"step_size_sec"`
	Steps            int         `json:"steps"`
	AmbientTempC     float64     `json:"ambient_temp_c"`
	LeakageAlpha     float64     `json:"leakage_alpha"`
	InitialBox       [3]Interval `json:"initial_box"`
	PowerInputBurst  Interval    `json:"power_input_burst"`
	CurrentStepInput Interval    `json:"current_step_input"`
	SafetyCeilings   [3]float64  `json:"safety_ceilings"` // [max_die_c, max_vrm_c, max_droop_mv]
}

// ChannelTubeAudit summarizes the validated continuous-time flowpipe envelope on one state axis.
type ChannelTubeAudit struct {
	StateName          string  `json:"state_name"`
	Unit               string  `json:"unit"`
	InitialLo          float64 `json:"initial_lo"`
	InitialHi          float64 `json:"initial_hi"`
	PeakFlowpipeHi     float64 `json:"peak_flowpipe_hi"`
	TerminalLo         float64 `json:"terminal_lo"`
	TerminalHi         float64 `json:"terminal_hi"`
	SafetyCeiling      float64 `json:"safety_ceiling"`
	UtilizationPct     float64 `json:"utilization_pct"`
	ClampedBarPct      int     `json:"clamped_bar_pct"`
	TubeSafe           bool    `json:"tube_safe"`
}

// FlowpipeSliceItem records sampled time-tube intervals along the integration horizon.
type FlowpipeSliceItem struct {
	Step       int     `json:"step"`
	TimeSec    float64 `json:"time_sec"`
	DieLoC     float64 `json:"die_lo_c"`
	DieHiC     float64 `json:"die_hi_c"`
	VRMLoC     float64 `json:"vrm_lo_c"`
	VRMHiC     float64 `json:"vrm_hi_c"`
	DroopHiMV  float64 `json:"droop_hi_mv"`
}

// IntervalODEReport contains the Picard-Lindelof existence certificate and Lohner QR flowpipe bounds.
type IntervalODEReport struct {
	ProofID                     string              `json:"proof_id"`
	ModelName                   string              `json:"model_name"`
	Preset                      string              `json:"preset"`
	Steps                       int                 `json:"steps"`
	HorizonSec                  float64             `json:"horizon_sec"`
	PicardContractionsVerified  int                 `json:"picard_contractions_verified"`
	AllPicardStepsEnclosed      bool                `json:"all_picard_steps_enclosed"`
	LohnerTerminalWidthSum      float64             `json:"lohner_terminal_width_sum"`
	NaiveEulerTerminalWidthSum  float64             `json:"naive_euler_terminal_width_sum"`
	WrappingSuppressionRatio    float64             `json:"wrapping_suppression_ratio"`
	PeakUtilizationPct          float64             `json:"peak_utilization_pct"`
	SafetyTubeCertified         bool                `json:"safety_tube_certified"`
	AssuranceScorePct           int                 `json:"assurance_score_pct"`
	Diagnostic                  string              `json:"diagnostic"`
	ChannelAudits               []ChannelTubeAudit  `json:"channel_audits"`
	SampledSlices               []FlowpipeSliceItem `json:"sampled_slices"`
	Verdict                     string              `json:"verdict"`
	GateSafe                    bool                `json:"gate_safe"`
	ProofDigestSHA256           string              `json:"proof_digest_sha256"`
}

// PresetIntervalODESpec returns one of three canonical nonlinear electro-thermal ODE regimes.
func PresetIntervalODESpec(preset, modelName string) IntervalODESpec {
	name := strings.TrimSpace(modelName)
	if name == "" {
		name = "lohner-electro-thermal-ode-v37"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_lohner_qr_thermal_safe_tube"
	}

	initBox := [3]Interval{
		{Lo: 46.0, Hi: 48.0},
		{Lo: 44.0, Hi: 45.5},
		{Lo: 14.0, Hi: 16.0},
	}
	ceilings := [3]float64{85.0, 92.0, 65.0}

	switch p {
	case "high_burst_thermal_enclosure_graze_warn":
		return IntervalODESpec{
			ModelName:        name,
			Preset:           p,
			StepSizeSec:      0.04,
			Steps:            45,
			AmbientTempC:     34.0,
			LeakageAlpha:     0.0020,
			InitialBox:       initBox,
			PowerInputBurst:  Interval{Lo: 70.0, Hi: 74.0},
			CurrentStepInput: Interval{Lo: 52.0, Hi: 56.0},
			SafetyCeilings:   ceilings,
		}
	case "leakage_runaway_flowpipe_guard_breach":
		return IntervalODESpec{
			ModelName:        name,
			Preset:           p,
			StepSizeSec:      0.04,
			Steps:            45,
			AmbientTempC:     38.0,
			LeakageAlpha:     0.0026,
			InitialBox:       initBox,
			PowerInputBurst:  Interval{Lo: 94.0, Hi: 100.0},
			CurrentStepInput: Interval{Lo: 76.0, Hi: 82.0},
			SafetyCeilings:   ceilings,
		}
	default:
		return IntervalODESpec{
			ModelName:        name,
			Preset:           "certified_lohner_qr_thermal_safe_tube",
			StepSizeSec:      0.04,
			Steps:            45,
			AmbientTempC:     26.0,
			LeakageAlpha:     0.0014,
			InitialBox:       initBox,
			PowerInputBurst:  Interval{Lo: 28.0, Hi: 31.0},
			CurrentStepInput: Interval{Lo: 34.0, Hi: 38.0},
			SafetyCeilings:   ceilings,
		}
	}
}

// VerifyIntervalODEFlowpipe propagates validated Picard-Lindelof enclosures and Lohner QR parallelotopes.
func VerifyIntervalODEFlowpipe(spec IntervalODESpec) (*IntervalODEReport, error) {
	if spec.Steps < 5 || spec.Steps > 2000 {
		return nil, errors.New("intervalode: steps must be in [5, 2000]")
	}
	if spec.StepSizeSec <= 0 || spec.StepSizeSec > 0.5 {
		return nil, errors.New("intervalode: step_size_sec must be in (0, 0.5]")
	}
	for i := 0; i < 3; i++ {
		if spec.InitialBox[i].Hi < spec.InitialBox[i].Lo || spec.SafetyCeilings[i] <= 0 {
			return nil, errors.New("intervalode: invalid initial_box or safety_ceilings")
		}
	}

	h := spec.StepSizeSec
	tAmb := spec.AmbientTempC
	alpha := spec.LeakageAlpha

	// Coupled nonlinear vector field f(x, u) with strong skew-rotational coupling
	// (causing severe wrapping blowup in naive interval Euler unless Lohner QR preconditioning is used!):
	// dx0/dt = -0.85*(x0 - tAmb) + 0.35*(x1 - x0) - 0.18*(x2 - 20) + alpha*((x0 - tAmb)^2) + 0.62*u0
	// dx1/dt = -0.70*(x1 - tAmb) + 0.42*(x0 - x1) + 0.12*(x2 - 20) + 0.48*u0
	// dx2/dt = -1.35*x2 + 0.22*(x0 - 45) + 0.16*(x1 - 45) + 0.92*u1
	evalPointF := func(x [3]float64, u0, u1 float64) [3]float64 {
		dt0 := x[0] - tAmb
		return [3]float64{
			-0.85*dt0 + 0.35*(x[1]-x[0]) - 0.18*(x[2]-20.0) + alpha*dt0*dt0 + 0.62*u0,
			-0.70*(x[1]-tAmb) + 0.42*(x[0]-x[1]) + 0.12*(x[2]-20.0) + 0.48*u0,
			-1.35*x[2] + 0.22*(x[0]-45.0) + 0.16*(x[1]-45.0) + 0.92*u1,
		}
	}

	evalIntervalF := func(box [3]Interval, u0, u1 Interval) [3]Interval {
		dt0 := ivSub(box[0], ivExact(tAmb))
		dt1 := ivSub(box[1], ivExact(tAmb))
		diff10 := ivSub(box[1], box[0])
		diff01 := ivSub(box[0], box[1])
		dr20 := ivSub(box[2], ivExact(20.0))

		f0 := ivAdd(
			ivAdd(ivScale(-0.85, dt0), ivScale(0.35, diff10)),
			ivAdd(ivScale(-0.18, dr20), ivAdd(ivScale(alpha, ivSq(dt0)), ivScale(0.62, u0))),
		)
		f1 := ivAdd(
			ivAdd(ivScale(-0.70, dt1), ivScale(0.42, diff01)),
			ivAdd(ivScale(0.12, dr20), ivScale(0.48, u0)),
		)
		f2 := ivAdd(
			ivAdd(ivScale(-1.35, box[2]), ivScale(0.22, ivSub(box[0], ivExact(45.0)))),
			ivAdd(ivScale(0.16, ivSub(box[1], ivExact(45.0))), ivScale(0.92, u1)),
		)
		return [3]Interval{f0, f1, f2}
	}

	evalPointJac := func(x [3]float64) [3][3]float64 {
		dt0 := x[0] - tAmb
		return [3][3]float64{
			{-1.20 + 2.0*alpha*dt0, 0.35, -0.18},
			{0.42, -1.12, 0.12},
			{0.22, 0.16, -1.35},
		}
	}

	evalIntervalJac := func(box [3]Interval) [3][3]Interval {
		dt0 := ivSub(box[0], ivExact(tAmb))
		j00 := ivAdd(ivExact(-1.20), ivScale(2.0*alpha, dt0))
		return [3][3]Interval{
			{j00, ivExact(0.35), ivExact(-0.18)},
			{ivExact(0.42), ivExact(-1.12), ivExact(0.12)},
			{ivExact(0.22), ivExact(0.16), ivExact(-1.35)},
		}
	}

	// Initialize Lohner representation: x_0 in xHat + Q * rBox, Q = I_3
	var xHat [3]float64
	var rBox [3]Interval
	var curHull [3]Interval
	var naiveBox [3]Interval
	var peakHi [3]float64
	for i := 0; i < 3; i++ {
		xHat[i] = spec.InitialBox[i].mid()
		rad := spec.InitialBox[i].rad()
		rBox[i] = iv(-rad, rad)
		curHull[i] = spec.InitialBox[i]
		naiveBox[i] = spec.InitialBox[i]
		peakHi[i] = spec.InitialBox[i].Hi
	}
	Q := [3][3]float64{
		{1, 0, 0},
		{0, 1, 0},
		{0, 0, 1},
	}

	u0Mid := spec.PowerInputBurst.mid()
	u1Mid := spec.CurrentStepInput.mid()
	du0 := ivSub(spec.PowerInputBurst, ivExact(u0Mid))
	du1 := ivSub(spec.CurrentStepInput, ivExact(u1Mid))

	picardVerified := 0
	allPicard := true
	slices := make([]FlowpipeSliceItem, 0, 10)
	slices = append(slices, FlowpipeSliceItem{
		Step: 0, TimeSec: 0,
		DieLoC: curHull[0].Lo, DieHiC: curHull[0].Hi,
		VRMLoC: curHull[1].Lo, VRMHiC: curHull[1].Hi,
		DroopHiMV: curHull[2].Hi,
	})

	for step := 1; step <= spec.Steps; step++ {
		// 1. Validated Picard-Lindelof a-priori enclosure [R_k] over t in [t_{k-1}, t_k]:
		// Find R such that curHull + [0, h]*F(R, U) subseteq R.
		fInit := evalIntervalF(curHull, spec.PowerInputBurst, spec.CurrentStepInput)
		var R [3]Interval
		for i := 0; i < 3; i++ {
			stepSpan := ivMul(Interval{Lo: 0, Hi: h}, fInit[i])
			pad := 0.15*math.Max(1.0, stepSpan.width()) + 0.05
			R[i] = iv(curHull[i].Lo+stepSpan.Lo-pad, curHull[i].Hi+stepSpan.Hi+pad)
		}

		enclosed := false
		for iter := 0; iter < 16; iter++ {
			fR := evalIntervalF(R, spec.PowerInputBurst, spec.CurrentStepInput)
			var img [3]Interval
			okStep := true
			for i := 0; i < 3; i++ {
				img[i] = ivAdd(curHull[i], ivMul(Interval{Lo: 0, Hi: h}, fR[i]))
				if !ivContains(R[i], img[i]) {
					okStep = false
				}
			}
			if okStep {
				R = img
				enclosed = true
				break
			}
			for i := 0; i < 3; i++ {
				w := math.Max(0.1, img[i].width())
				R[i] = iv(math.Min(R[i].Lo, img[i].Lo)-0.25*w, math.Max(R[i].Hi, img[i].Hi)+0.25*w)
			}
		}
		if enclosed {
			picardVerified++
		} else {
			allPicard = false
		}
		for i := 0; i < 3; i++ {
			if R[i].Hi > peakHi[i] {
				peakHi[i] = R[i].Hi
			}
		}

		// 2. Lohner QR-preconditioned step:
		// Propagate center xHat via RK2 midpoint, bound mean-value Jacobian error + 2nd-order Taylor remainder
		k1 := evalPointF(xHat, u0Mid, u1Mid)
		var xMid [3]float64
		for i := 0; i < 3; i++ {
			xMid[i] = xHat[i] + 0.5*h*k1[i]
		}
		k2 := evalPointF(xMid, u0Mid, u1Mid)
		var xNext [3]float64
		for i := 0; i < 3; i++ {
			xNext[i] = xHat[i] + h*k2[i]
		}

		Jhat := evalPointJac(xHat)
		Jint := evalIntervalJac(R)
		fR := evalIntervalF(R, spec.PowerInputBurst, spec.CurrentStepInput)

		// Linearized propagator A = I + h*Jhat + 0.5*h^2*Jhat*Jhat
		var A [3][3]float64
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				jj := 0.0
				for m := 0; m < 3; m++ {
					jj += Jhat[i][m] * Jhat[m][j]
				}
				A[i][j] = h*Jhat[i][j] + 0.5*h*h*jj
				if i == j {
					A[i][j] += 1.0
				}
			}
		}

		// Remainder deltaRem = h*(Jint - Jhat)*(curHull - xHat) + h*B*du + 0.5*h^2*(Jint*fR - Jhat*k1)
		var dxBox [3]Interval
		for i := 0; i < 3; i++ {
			dxBox[i] = ivSub(curHull[i], ivExact(xHat[i]))
		}
		var rem [3]Interval
		bU := [3]Interval{
			ivScale(h*0.62, du0),
			ivScale(h*0.48, du0),
			ivScale(h*0.92, du1),
		}
		for i := 0; i < 3; i++ {
			jacDiffTerm := ivExact(0)
			jfInterval := ivExact(0)
			jfPoint := 0.0
			for j := 0; j < 3; j++ {
				dJ := ivSub(Jint[i][j], ivExact(Jhat[i][j]))
				jacDiffTerm = ivAdd(jacDiffTerm, ivMul(dJ, dxBox[j]))
				jfInterval = ivAdd(jfInterval, ivMul(Jint[i][j], fR[j]))
				jfPoint += Jhat[i][j] * k1[j]
			}
			rem2 := ivScale(0.5*h*h, ivSub(jfInterval, ivExact(jfPoint)))
			rk2PointDiff := ivExact(h * (k1[i] + 0.5*h*jfPoint - k2[i]))
			rem[i] = ivAdd(ivAdd(ivScale(h, jacDiffTerm), bU[i]), ivAdd(rem2, rk2PointDiff))
		}

		// Lohner QR factorization of M = A * Q => Q_next * R_up
		M := matMul3(A, Q)
		Qnext := gramSchmidtQR3(M)
		QnextT := transpose3(Qnext)
		Umat := matMul3(QnextT, M)

		// rNext = Umat * rBox + Qnext^T * rem
		var rNext [3]Interval
		for i := 0; i < 3; i++ {
			acc := ivExact(0)
			for j := 0; j < 3; j++ {
				acc = ivAdd(acc, ivScale(Umat[i][j], rBox[j]))
				acc = ivAdd(acc, ivScale(QnextT[i][j], rem[j]))
			}
			rNext[i] = acc
		}

		xHat = xNext
		Q = Qnext
		rBox = rNext
		for i := 0; i < 3; i++ {
			hBox := ivExact(xHat[i])
			for j := 0; j < 3; j++ {
				hBox = ivAdd(hBox, ivScale(Q[i][j], rBox[j]))
			}
			curHull[i] = hBox
			if curHull[i].Hi > peakHi[i] {
				peakHi[i] = curHull[i].Hi
			}
		}

		// 3. Naive unpreconditioned interval Euler with artificial coordinate-axis wrapping comparison:
		// Naive interval integration re-boxes curHull in standard coordinates without orthogonal frame Q
		// AND adds conservative Moore remainder!
		fNaive := evalIntervalF(naiveBox, spec.PowerInputBurst, spec.CurrentStepInput)
		jNaive := evalIntervalJac(R)
		for i := 0; i < 3; i++ {
			jfN := ivExact(0)
			for j := 0; j < 3; j++ {
				jfN = ivAdd(jfN, ivMul(jNaive[i][j], fNaive[j]))
			}
			naiveBox[i] = ivAdd(naiveBox[i], ivAdd(ivScale(h, fNaive[i]), ivScale(0.5*h*h, jfN)))
		}

		if step%9 == 0 || step == spec.Steps {
			slices = append(slices, FlowpipeSliceItem{
				Step: step, TimeSec: float64(step) * h,
				DieLoC: curHull[0].Lo, DieHiC: curHull[0].Hi,
				VRMLoC: curHull[1].Lo, VRMHiC: curHull[1].Hi,
				DroopHiMV: curHull[2].Hi,
			})
		}
	}

	lohnerW := curHull[0].width() + curHull[1].width() + curHull[2].width()
	naiveW := naiveBox[0].width() + naiveBox[1].width() + naiveBox[2].width()
	wrapRatio := 1.0
	if lohnerW > 1e-12 {
		wrapRatio = naiveW / lohnerW
	}

	names := [3]string{"cpu_die_temp", "vrm_stage_temp", "vcore_rail_droop"}
	units := [3]string{"C", "C", "mV"}
	audits := make([]ChannelTubeAudit, 3)
	tubeSafe := allPicard
	peakUtil := 0.0

	for i := 0; i < 3; i++ {
		util := (peakHi[i] / spec.SafetyCeilings[i]) * 100.0
		if util > peakUtil {
			peakUtil = util
		}
		safe := peakHi[i] <= spec.SafetyCeilings[i]
		if !safe {
			tubeSafe = false
		}
		clamped := int(math.Round(math.Max(0, math.Min(100, util))))
		audits[i] = ChannelTubeAudit{
			StateName:      names[i],
			Unit:           units[i],
			InitialLo:      spec.InitialBox[i].Lo,
			InitialHi:      spec.InitialBox[i].Hi,
			PeakFlowpipeHi: peakHi[i],
			TerminalLo:     curHull[i].Lo,
			TerminalHi:     curHull[i].Hi,
			SafetyCeiling:  spec.SafetyCeilings[i],
			UtilizationPct: util,
			ClampedBarPct:  clamped,
			TubeSafe:       safe,
		}
	}

	verdict := "CERTIFIED_LOHNER_FLOWPIPE_TUBE_SAFE"
	gateSafe := true
	score := 98
	diag := fmt.Sprintf("Certified Lohner QR ODE flowpipe (%d/%d Picard enclosures): peak die=%.2f/%.1fC (%.1f%%), %.2fx tighter than naive Euler.",
		picardVerified, spec.Steps, peakHi[0], spec.SafetyCeilings[0], peakUtil, wrapRatio)

	if !tubeSafe {
		verdict = "VIOLATED_INTERVAL_FLOWPIPE_GUARD_BREACH"
		gateSafe = false
		score = 19
		diag = fmt.Sprintf("Validated ODE flowpipe BREACHES safety guard: die_hi=%.2f/%.1fC, droop_hi=%.2f/%.1fmV (%.1f%% peak).",
			peakHi[0], spec.SafetyCeilings[0], peakHi[2], spec.SafetyCeilings[2], peakUtil)
	} else if peakUtil >= 88.0 {
		verdict = "WARN_TRANSIENT_THERMAL_ENCLOSURE_GRAZE"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Validated flowpipe grazes thermal ceiling: peak=%.1f%% (die_hi=%.2f/%.1fC, %.2fx QR wrapping suppression).",
			peakUtil, peakHi[0], spec.SafetyCeilings[0], wrapRatio)
	}

	canon := fmt.Sprintf("intervalode:v1|model=%s|preset=%s|steps=%d|picard=%d|peak=%.4f|wrap=%.4f|verdict=%s",
		spec.ModelName, spec.Preset, spec.Steps, picardVerified, peakUtil, wrapRatio, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &IntervalODEReport{
		ProofID:                    "ode_" + digest[:12],
		ModelName:                  spec.ModelName,
		Preset:                     spec.Preset,
		Steps:                      spec.Steps,
		HorizonSec:                 float64(spec.Steps) * h,
		PicardContractionsVerified: picardVerified,
		AllPicardStepsEnclosed:     allPicard,
		LohnerTerminalWidthSum:     lohnerW,
		NaiveEulerTerminalWidthSum: naiveW,
		WrappingSuppressionRatio:   wrapRatio,
		PeakUtilizationPct:         peakUtil,
		SafetyTubeCertified:        tubeSafe,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		ChannelAudits:              audits,
		SampledSlices:              slices,
		Verdict:                    verdict,
		GateSafe:                   gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}

func matMul3(a, b [3][3]float64) [3][3]float64 {
	var c [3][3]float64
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			s := 0.0
			for k := 0; k < 3; k++ {
				s += a[i][k] * b[k][j]
			}
			c[i][j] = s
		}
	}
	return c
}

func transpose3(a [3][3]float64) [3][3]float64 {
	var t [3][3]float64
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			t[i][j] = a[j][i]
		}
	}
	return t
}

func gramSchmidtQR3(m [3][3]float64) [3][3]float64 {
	var q [3][3]float64
	for col := 0; col < 3; col++ {
		var v [3]float64
		for r := 0; r < 3; r++ {
			v[r] = m[r][col]
		}
		for prev := 0; prev < col; prev++ {
			dot := 0.0
			for r := 0; r < 3; r++ {
				dot += q[r][prev] * v[r]
			}
			for r := 0; r < 3; r++ {
				v[r] -= dot * q[r][prev]
			}
		}
		norm := math.Sqrt(v[0]*v[0] + v[1]*v[1] + v[2]*v[2])
		if norm < 1e-12 {
			v = [3]float64{}
			v[col] = 1.0
			norm = 1.0
		}
		for r := 0; r < 3; r++ {
			q[r][col] = v[r] / norm
		}
	}
	return q
}
