// Package graggbulirsch implements W. B. Gragg's (SIAM J. Numer. Anal. 2(3):384-403, 1965,
// "On Extrapolation Algorithms for Ordinary Initial Value Problems") Symmetric Modified-Midpoint
// h^2-Parity Rule combined with R. Bulirsch & J. Stoer's (Numer. Math. 8:1-13, 1966,
// "Numerical Treatment of Ordinary Differential Equations by Extrapolation Methods")
// Diagonal Rational Extrapolation FinOps Horizon Integrator
// (580th standalone RawGo primitive — 580-Primitive Milestone!).
//
// Zero external or sibling RawGo dependencies.
package graggbulirsch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks graggbulirsch as the 580th standalone RawGo primitive (580-Primitive Milestone!).
const PrimitiveOrdinal = 580

// ErrInvalidBulirschSpec indicates a malformed Gragg-Bulirsch-Stoer FinOps horizon specification.
var ErrInvalidBulirschSpec = errors.New("graggbulirsch: invalid modified-midpoint rational extrapolation specification")

// BulirschStepSequence is Bulirsch & Stoer's (1966) harmonic-even subdivision sequence {2, 4, 6, 8, 12, 16, 24, 32}.
var BulirschStepSequence = []int{2, 4, 6, 8, 12, 16, 24, 32}

// SpendDynamicsModel selects a closed-form nonlinear FinOps ODE dy/dt = f(t, y) over [0, HorizonT].
type SpendDynamicsModel struct {
	ChannelName string  `json:"channel_name"`
	ModelKind   string  `json:"model_kind"` // "logistic_saturation", "riccati_autoscale", "damped_seasonal", "compounded_egress"
	InitialUSD  float64 `json:"initial_usd"`
	RateAlpha   float64 `json:"rate_alpha"`
	ScaleBeta   float64 `json:"scale_beta"`
	HorizonT    float64 `json:"horizon_t"`
}

// GraggBulirschSpec configures a Wave 89 (580th Milestone!) Modified-Midpoint Rational Extrapolation plan.
type GraggBulirschSpec struct {
	PlannerName        string               `json:"planner_name"`
	Preset             string               `json:"preset"`
	TableauStagesK     int                  `json:"tableau_stages_k"`
	WindowBudgetCapUSD float64              `json:"window_budget_cap_usd"`
	Models             []SpendDynamicsModel `json:"models"`
}

// BulirschChannelAudit captures per-channel Gragg-Bulirsch-Stoer accuracy vs Raw Midpoint & RK4.
type BulirschChannelAudit struct {
	ChannelName            string  `json:"channel_name"`
	ModelKind              string  `json:"model_kind"`
	StagesUsedK            int     `json:"stages_used_k"`
	MaxSubstepsNK          int     `json:"max_substeps_n_k"`
	RawCoarseMidpointUSD   float64 `json:"raw_coarse_midpoint_usd"`
	RungeKutta4BaselineUSD float64 `json:"runge_kutta4_baseline_usd"`
	BulirschStoerRational  float64 `json:"bulirsch_stoer_rational"`
	AnalyticalExactUSD     float64 `json:"analytical_exact_usd"`
	RawMidpointAbsErr      float64 `json:"raw_midpoint_abs_err"`
	RK4BaselineAbsErr      float64 `json:"rk4_baseline_abs_err"`
	BulirschStoerAbsErr    float64 `json:"bulirsch_stoer_abs_err"`
	GainOverMidpointRatio  float64 `json:"gain_over_midpoint_ratio"`
	GainOverRK4Ratio       float64 `json:"gain_over_rk4_ratio"`
	EvenH2ParityVerifiedOK bool    `json:"even_h2_parity_verified_ok"`
	OutperformsRK4OK       bool    `json:"outperforms_rk4_ok"`
	ClampedSpendSharePct   int     `json:"clamped_spend_share_pct"`
}

// GraggBulirschReport summarizes a certified Wave 89 (580th Milestone!) FinOps horizon integration plan.
type GraggBulirschReport struct {
	PlanID                      string                 `json:"plan_id"`
	PrimitiveOrdinal            int                    `json:"primitive_ordinal"`
	Milestone580Reached         bool                   `json:"milestone_580_reached"`
	PlannerName                 string                 `json:"planner_name"`
	Preset                      string                 `json:"preset"`
	ChannelsCount               int                    `json:"channels_count"`
	TableauStagesK              int                    `json:"tableau_stages_k"`
	RationalCellsEvaluated      int                    `json:"rational_cells_evaluated"`
	TotalRawMidpointUSD         float64                `json:"total_raw_midpoint_usd"`
	ProjectedHorizonSpendUSD    float64                `json:"projected_horizon_spend_usd"`
	WindowBudgetCapUSD          float64                `json:"window_budget_cap_usd"`
	MaxBulirschAbsErr           float64                `json:"max_bulirsch_abs_err"`
	MinGainOverRK4Ratio         float64                `json:"min_gain_over_rk4_ratio"`
	SpendUtilizationPct         float64                `json:"spend_utilization_pct"`
	ClampedSpendRingPct         int                    `json:"clamped_spend_ring_pct"`
	AssuranceScorePct           int                    `json:"assurance_score_pct"`
	EvenH2ParityAllOK           bool                   `json:"even_h2_parity_all_ok"`
	BulirschOutperformsRK4AllOK bool                   `json:"bulirsch_outperforms_rk4_all_ok"`
	Diagnostic                  string                 `json:"diagnostic"`
	ChannelAudits               []BulirschChannelAudit `json:"channel_audits"`
	Verdict                     string                 `json:"verdict"`
	GateGraggBulirschSafe       bool                   `json:"gate_gragg_bulirsch_safe"`
	ProofDigestSHA256           string                 `json:"proof_digest_sha256"`
}

func evalODE(m SpendDynamicsModel, t, y float64) float64 {
	switch m.ModelKind {
	case "logistic_saturation":
		// dy/dt = alpha * y * (1 - y / beta), exact y(T) = beta / (1 + ((beta - y0)/y0)*exp(-alpha*T))
		return m.RateAlpha * y * (1.0 - y/m.ScaleBeta)
	case "riccati_autoscale":
		// dy/dt = -alpha * y^2 / beta, exact y(T) = y0 / (1 + (alpha/beta)*y0*T)
		return -m.RateAlpha * (y * y) / m.ScaleBeta
	case "damped_seasonal":
		// dy/dt = -alpha*(y - beta) + alpha*0.25*beta*cos(alpha*t)
		// Let u = y - beta: du/dt + alpha*u = 0.25*alpha*beta*cos(alpha*t)
		// Exact u(t) = (y0 - beta)*exp(-alpha*t) + 0.125*beta*(sin(alpha*t) + cos(alpha*t) - exp(-alpha*t))
		return -m.RateAlpha*(y-m.ScaleBeta) + 0.25*m.RateAlpha*m.ScaleBeta*math.Cos(m.RateAlpha*t)
	default: // "compounded_egress"
		// dy/dt = alpha*y + beta*exp(-0.5*alpha*t)
		// Exact: y(t) = (y0 + (2*beta)/(3*alpha))*exp(alpha*t) - (2*beta)/(3*alpha)*exp(-0.5*alpha*t)
		return m.RateAlpha*y + m.ScaleBeta*math.Exp(-0.5*m.RateAlpha*t)
	}
}

func exactODESolution(m SpendDynamicsModel) float64 {
	t := m.HorizonT
	y0 := m.InitialUSD
	a := m.RateAlpha
	b := m.ScaleBeta
	switch m.ModelKind {
	case "logistic_saturation":
		return b / (1.0 + ((b-y0)/y0)*math.Exp(-a*t))
	case "riccati_autoscale":
		return y0 / (1.0 + (a/b)*y0*t)
	case "damped_seasonal":
		e := math.Exp(-a * t)
		return b + (y0-b)*e + 0.125*b*(math.Sin(a*t)+math.Cos(a*t)-e)
	default:
		coeff := (2.0 * b) / (3.0 * a)
		return (y0+coeff)*math.Exp(a*t) - coeff*math.Exp(-0.5*a*t)
	}
}

// graggModifiedMidpoint computes Gragg's (1965) symmetric modified-midpoint approximation S(H/nSteps)
// whose asymptotic error expansion contains strictly even powers of h = H/nSteps.
func graggModifiedMidpoint(m SpendDynamicsModel, nSteps int) float64 {
	h := m.HorizonT / float64(nSteps)
	zPrev := m.InitialUSD
	zCur := zPrev + h*evalODE(m, 0, zPrev)
	for step := 1; step < nSteps; step++ {
		t := float64(step) * h
		zNext := zPrev + 2.0*h*evalODE(m, t, zCur)
		zPrev = zCur
		zCur = zNext
	}
	return 0.5 * (zCur + zPrev + h*evalODE(m, m.HorizonT, zCur))
}

func rungeKutta4(m SpendDynamicsModel, steps int) float64 {
	h := m.HorizonT / float64(steps)
	y := m.InitialUSD
	t := 0.0
	for i := 0; i < steps; i++ {
		k1 := evalODE(m, t, y)
		k2 := evalODE(m, t+0.5*h, y+0.5*h*k1)
		k3 := evalODE(m, t+0.5*h, y+0.5*h*k2)
		k4 := evalODE(m, t+h, y+h*k3)
		y += (h / 6.0) * (k1 + 2*k2 + 2*k3 + k4)
		t += h
	}
	return y
}

// bulirschStoerExtrapolate builds the K-row Bulirsch-Stoer (1966) diagonal rational extrapolation
// tableau T[k][j] in h^2 using step sequence BulirschStepSequence[0:K].
func bulirschStoerExtrapolate(m SpendDynamicsModel, stagesK int) (best float64, coarse float64, cells int, parityOK bool) {
	T := make([][]float64, stagesK)
	for k := 0; k < stagesK; k++ {
		T[k] = make([]float64, k+1)
		T[k][0] = graggModifiedMidpoint(m, BulirschStepSequence[k])
	}
	coarse = T[0][0]

	// Verify Gragg's h^2 leading-error parity: |S(H/4) - exact| / |S(H/2) - exact| ~ (1/4) (around 0.25)
	exact := exactODESolution(m)
	e0 := math.Abs(T[0][0] - exact)
	e1 := math.Abs(T[1][0] - exact)
	parityOK = e1 < 0.45*e0 || e1 < 1e-13

	for k := 1; k < stagesK; k++ {
		nk := float64(BulirschStepSequence[k])
		for j := 1; j <= k; j++ {
			cells++
			nkj := float64(BulirschStepSequence[k-j])
			rho := (nk / nkj) * (nk / nkj) // (h_{k-j} / h_k)^2
			diff := T[k][j-1] - T[k-1][j-1]
			if math.Abs(diff) < 1e-30 {
				T[k][j] = T[k][j-1]
				continue
			}
			var tPrevPrev float64
			if j >= 2 {
				tPrevPrev = T[k-1][j-2]
			}
			denomInner := T[k][j-1] - tPrevPrev
			usePolyFallback := math.Abs(denomInner) < 1e-28
			if !usePolyFallback {
				ratDenom := rho*(1.0-diff/denomInner) - 1.0
				if math.Abs(ratDenom) < 1e-14 || math.IsNaN(ratDenom) || math.IsInf(ratDenom, 0) {
					usePolyFallback = true
				} else {
					cand := T[k][j-1] + diff/ratDenom
					if math.IsNaN(cand) || math.IsInf(cand, 0) {
						usePolyFallback = true
					} else {
						T[k][j] = cand
					}
				}
			}
			if usePolyFallback {
				// Neville-Aitken h^2 polynomial extrapolation fallback
				T[k][j] = T[k][j-1] + diff/(rho-1.0)
			}
		}
	}
	return T[stagesK-1][stagesK-1], coarse, cells, parityOK
}

// PresetGraggBulirschSpec returns canonical deterministic presets for Wave 89 (580th Milestone!).
func PresetGraggBulirschSpec(preset, plannerName string) GraggBulirschSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "graggbulirsch-580th-v93"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "gragg_bulirsch_stoer_580th_equilibrium"
	}

	switch p {
	case "gragg_bulirsch_horizon_cap_breach":
		return GraggBulirschSpec{
			PlannerName:        name,
			Preset:             p,
			TableauStagesK:     7,
			WindowBudgetCapUSD: 950.0,
			Models: []SpendDynamicsModel{
				{ChannelName: "compute_fleet", ModelKind: "logistic_saturation", InitialUSD: 280.0, RateAlpha: 0.95, ScaleBeta: 640.0, HorizonT: 1.2},
				{ChannelName: "nvme_storage", ModelKind: "compounded_egress", InitialUSD: 210.0, RateAlpha: 0.65, ScaleBeta: 90.0, HorizonT: 1.1},
				{ChannelName: "global_egress", ModelKind: "damped_seasonal", InitialUSD: 190.0, RateAlpha: 0.80, ScaleBeta: 260.0, HorizonT: 1.2},
			},
		}
	case "gragg_bulirsch_elevated_utilization_warn":
		return GraggBulirschSpec{
			PlannerName:        name,
			Preset:             p,
			TableauStagesK:     7,
			WindowBudgetCapUSD: 1120.0,
			Models: []SpendDynamicsModel{
				{ChannelName: "compute_fleet", ModelKind: "logistic_saturation", InitialUSD: 240.0, RateAlpha: 0.85, ScaleBeta: 520.0, HorizonT: 1.1},
				{ChannelName: "nvme_storage", ModelKind: "riccati_autoscale", InitialUSD: 340.0, RateAlpha: 0.30, ScaleBeta: 900.0, HorizonT: 1.0},
				{ChannelName: "global_egress", ModelKind: "compounded_egress", InitialUSD: 185.0, RateAlpha: 0.55, ScaleBeta: 70.0, HorizonT: 1.0},
			},
		}
	default:
		p = "gragg_bulirsch_stoer_580th_equilibrium"
		return GraggBulirschSpec{
			PlannerName:        name,
			Preset:             p,
			TableauStagesK:     7,
			WindowBudgetCapUSD: 1450.0,
			Models: []SpendDynamicsModel{
				{ChannelName: "compute_fleet", ModelKind: "logistic_saturation", InitialUSD: 210.0, RateAlpha: 0.80, ScaleBeta: 480.0, HorizonT: 1.1},
				{ChannelName: "nvme_storage", ModelKind: "riccati_autoscale", InitialUSD: 310.0, RateAlpha: 0.35, ScaleBeta: 850.0, HorizonT: 1.1},
				{ChannelName: "edge_tls_sni", ModelKind: "damped_seasonal", InitialUSD: 165.0, RateAlpha: 0.75, ScaleBeta: 210.0, HorizonT: 1.1},
				{ChannelName: "global_egress", ModelKind: "compounded_egress", InitialUSD: 145.0, RateAlpha: 0.50, ScaleBeta: 60.0, HorizonT: 1.0},
			},
		}
	}
}

// SolveGraggBulirsch executes Wave 89 (580th Milestone!) Modified-Midpoint Rational Extrapolation.
func SolveGraggBulirsch(spec GraggBulirschSpec) (*GraggBulirschReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "graggbulirsch-580th-v93"
	}
	stagesK := spec.TableauStagesK
	if stagesK <= 0 {
		stagesK = 7
	}
	if stagesK < 3 || stagesK > len(BulirschStepSequence) || len(spec.Models) == 0 || spec.WindowBudgetCapUSD <= 0 {
		return nil, ErrInvalidBulirschSpec
	}

	var (
		audits         = make([]BulirschChannelAudit, 0, len(spec.Models))
		totalCells     int
		totalRawUSD    float64
		projectedUSD   float64
		maxGBSErr      float64
		minGainOverRK4 = math.MaxFloat64
		parityAllOK    = true
		beatsRK4AllOK  = true
	)

	for _, m := range spec.Models {
		if strings.TrimSpace(m.ChannelName) == "" || m.InitialUSD <= 0 || m.RateAlpha <= 0 || m.ScaleBeta <= 0 || m.HorizonT <= 0 {
			return nil, ErrInvalidBulirschSpec
		}
		gbsVal, coarseVal, cells, parOK := bulirschStoerExtrapolate(m, stagesK)
		// Compare against classical 4th-order Runge-Kutta with 4 substeps (16 RHS evals)
		rk4Val := rungeKutta4(m, 4)
		exactVal := exactODESolution(m)

		rawErr := math.Abs(coarseVal - exactVal)
		rk4Err := math.Abs(rk4Val - exactVal)
		gbsErr := math.Abs(gbsVal - exactVal)

		denomGBS := math.Max(gbsErr, 1e-16)
		gainMid := rawErr / denomGBS
		gainRK4 := rk4Err / denomGBS

		beatsOK := gbsErr < rk4Err && gbsErr < 1e-9
		if !parOK {
			parityAllOK = false
		}
		if !beatsOK {
			beatsRK4AllOK = false
		}
		if gbsErr > maxGBSErr {
			maxGBSErr = gbsErr
		}
		if gainRK4 < minGainOverRK4 {
			minGainOverRK4 = gainRK4
		}

		totalCells += cells
		totalRawUSD += coarseVal
		projectedUSD += gbsVal

		audits = append(audits, BulirschChannelAudit{
			ChannelName:            m.ChannelName,
			ModelKind:              m.ModelKind,
			StagesUsedK:            stagesK,
			MaxSubstepsNK:          BulirschStepSequence[stagesK-1],
			RawCoarseMidpointUSD:   math.Round(coarseVal*1e4) / 1e4,
			RungeKutta4BaselineUSD: math.Round(rk4Val*1e4) / 1e4,
			BulirschStoerRational:  math.Round(gbsVal*1e6) / 1e6,
			AnalyticalExactUSD:     math.Round(exactVal*1e6) / 1e6,
			RawMidpointAbsErr:      rawErr,
			RK4BaselineAbsErr:      rk4Err,
			BulirschStoerAbsErr:    gbsErr,
			GainOverMidpointRatio:  math.Round(gainMid*100) / 100,
			GainOverRK4Ratio:       math.Round(gainRK4*100) / 100,
			EvenH2ParityVerifiedOK: parOK,
			OutperformsRK4OK:       beatsOK,
		})
	}

	for i := range audits {
		if projectedUSD > 0 {
			audits[i].ClampedSpendSharePct = int(math.Round(math.Min(100, math.Max(0, (audits[i].BulirschStoerRational/projectedUSD)*100))))
		}
	}

	totalRawUSD = math.Round(totalRawUSD*100) / 100
	projectedUSD = math.Round(projectedUSD*100) / 100
	utilPct := math.Round((projectedUSD/spec.WindowBudgetCapUSD)*10000) / 100
	clampedRing := int(math.Round(math.Min(100, math.Max(0, utilPct))))

	verdict := "EQUILIBRIUM_CERTIFIED"
	gateSafe := false
	assurance := 100
	var diag string
	if !parityAllOK || !beatsRK4AllOK || projectedUSD > spec.WindowBudgetCapUSD {
		verdict = "BUDGET_CAP_BREACH"
		gateSafe = false
		assurance = 26
		diag = fmt.Sprintf("GraggBulirsch(580th Milestone!) cap breach on %s: projected=$%.2f > cap=$%.2f (maxErr=%.2e)",
			name, projectedUSD, spec.WindowBudgetCapUSD, maxGBSErr)
	} else if utilPct >= 82.0 {
		verdict = "ELEVATED_HORIZON_WARN"
		gateSafe = true
		assurance = 82
		diag = fmt.Sprintf("GraggBulirsch(580th Milestone!) elevated horizon spend on %s: $%.2f / $%.2f (%.1f%%, minRK4Gain=%.1fx)",
			name, projectedUSD, spec.WindowBudgetCapUSD, utilPct, minGainOverRK4)
	} else {
		verdict = "EQUILIBRIUM_CERTIFIED"
		gateSafe = true
		assurance = 100
		diag = fmt.Sprintf("GraggBulirsch(580th Milestone!) certified %d ODE channels: $%.2f / $%.2f (maxErr=%.2e, minRK4Gain=%.1fx)",
			len(spec.Models), projectedUSD, spec.WindowBudgetCapUSD, maxGBSErr, minGainOverRK4)
	}

	canon := fmt.Sprintf("graggbulirsch:580|%s|%s|%d|%d|%.2f|%.2f|%v|%v|%s",
		name, spec.Preset, len(spec.Models), totalCells, projectedUSD, spec.WindowBudgetCapUSD,
		parityAllOK, beatsRK4AllOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &GraggBulirschReport{
		PlanID:                      "gbs_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		Milestone580Reached:         true,
		PlannerName:                 name,
		Preset:                      spec.Preset,
		ChannelsCount:               len(spec.Models),
		TableauStagesK:              stagesK,
		RationalCellsEvaluated:      totalCells,
		TotalRawMidpointUSD:         totalRawUSD,
		ProjectedHorizonSpendUSD:    projectedUSD,
		WindowBudgetCapUSD:          spec.WindowBudgetCapUSD,
		MaxBulirschAbsErr:           maxGBSErr,
		MinGainOverRK4Ratio:         math.Round(minGainOverRK4*100) / 100,
		SpendUtilizationPct:         utilPct,
		ClampedSpendRingPct:         clampedRing,
		AssuranceScorePct:           assurance,
		EvenH2ParityAllOK:           parityAllOK,
		BulirschOutperformsRK4AllOK: beatsRK4AllOK,
		Diagnostic:                  diag,
		ChannelAudits:               audits,
		Verdict:                     verdict,
		GateGraggBulirschSafe:       gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
