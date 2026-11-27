// Package hjireach implements a zero-dependency Hamilton-Jacobi-Isaacs (HJI)
// Differential-Game Backward Reachability Safety-Tube Verifier solved via an
// upwind Local Lax-Friedrichs level-set PDE scheme.
//
// It models a continuous 2D canary rollout state x = (q, e) in [0, 1]^2 where
// q is queue saturation pressure and e is canary error-rate pressure. The
// defender (autoscaler / traffic shedder) maximizes the signed safety margin
// V(t, x) with control u in [0, u_max]^2 while an adversary (traffic burst +
// dependency jitter) minimizes V(t, x) with disturbance d in [-d_max, d_max]^2.
package hjireach

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// HJI reachability safety verdicts.
const (
	VerdictCertifiedSafeTube      = "CERTIFIED_HJI_BACKWARD_SAFE_TUBE"
	VerdictDegradedSaddleMargin   = "DEGRADED_BOUNDARY_SADDLE_MARGIN"
	VerdictBlockedReachViolation  = "BLOCKED_UNAVOIDABLE_REACH_VIOLATION"
)

// HostHJISpec configures an upwind Lax-Friedrichs HJI reachability verification.
type HostHJISpec struct {
	PolicyName        string  `json:"policy_name"`
	Preset            string  `json:"preset"`
	GridResolution    int     `json:"grid_resolution"`     // N x N Cartesian grid (default 21)
	HorizonSeconds    float64 `json:"horizon_seconds"`     // Backward rollout window T
	InitialQueueLoad  float64 `json:"initial_queue_load"`  // q0 in [0, 1]
	InitialErrorRate  float64 `json:"initial_error_rate"`  // e0 in [0, 1]
	CriticalQueueMax  float64 `json:"critical_queue_max"`  // q_crit unsafe boundary
	CriticalErrorMax  float64 `json:"critical_error_max"`  // e_crit unsafe boundary
	DefenderControlU  float64 `json:"defender_control_u"`  // u_max >= 0
	AdversaryDisturbD float64 `json:"adversary_disturb_d"` // d_max >= 0
	NaturalDrainQ     float64 `json:"natural_drain_q"`     // a_q
	NaturalDecayE     float64 `json:"natural_decay_e"`     // a_e
	CouplingQToE      float64 `json:"coupling_q_to_e"`     // k_qe
	BaselineArrivalQ  float64 `json:"baseline_arrival_q"`  // b_q * c_q
}

// HJISlice records the level-set safety value and safe-tube coverage at a time slice.
type HJISlice struct {
	TimeRemainingSec   float64 `json:"time_remaining_sec"`
	ValueAtInitial     float64 `json:"value_at_initial"`
	SafeGridPct        float64 `json:"safe_grid_pct"`
	MinValueDomain     float64 `json:"min_value_domain"`
	MaxValueDomain     float64 `json:"max_value_domain"`
}

// HostHJIReport returns the viscosity solution metrics and minimax control policy.
type HostHJIReport struct {
	ProofID                 string     `json:"proof_id"`
	PolicyName              string     `json:"policy_name"`
	Preset                  string     `json:"preset"`
	GridResolution          int        `json:"grid_resolution"`
	PDEStepsExecuted        int        `json:"pde_steps_executed"`
	CFLNumber               float64    `json:"cfl_number"`
	TerminalMarginL0        float64    `json:"terminal_margin_l0"`
	BackwardTubeValueV0     float64    `json:"backward_tube_value_v0"`
	SafeTubeCoveragePct     float64    `json:"safe_tube_coverage_pct"`
	OptimalDefenderControlQ float64    `json:"optimal_defender_control_q"`
	OptimalDefenderControlE float64    `json:"optimal_defender_control_e"`
	WorstAdversaryDisturbQ  float64    `json:"worst_adversary_disturb_q"`
	WorstAdversaryDisturbE  float64    `json:"worst_adversary_disturb_e"`
	DefenderAuthorityRatio  float64    `json:"defender_authority_ratio"`
	SafetyScorePct          int        `json:"safety_score_pct"`
	TubeSlices              []HJISlice `json:"tube_slices"`
	Diagnostic              string     `json:"diagnostic,omitempty"`
	Verdict                 string     `json:"verdict"`
	GateAllowed             bool       `json:"gate_allowed"`
	ProofDigestSHA256       string     `json:"proof_digest_sha256"`
	ProofHeadHex            string     `json:"proof_head_hex"`
	ProofTailHex            string     `json:"proof_tail_hex"`
}

// PresetHostHJISpec builds one of three canonical canary rollout differential-game regimes.
func PresetHostHJISpec(preset, policyName string, customDisturbD float64) HostHJISpec {
	name := strings.TrimSpace(policyName)
	if name == "" {
		name = "canary-hji-tube-v29"
	}
	base := HostHJISpec{
		PolicyName:        name,
		Preset:            "certified_backward_safe_canary",
		GridResolution:    21,
		HorizonSeconds:    1.2,
		InitialQueueLoad:  0.35,
		InitialErrorRate:  0.22,
		CriticalQueueMax:  0.80,
		CriticalErrorMax:  0.75,
		DefenderControlU:  0.55,
		AdversaryDisturbD: 0.22,
		NaturalDrainQ:     0.45,
		NaturalDecayE:     0.50,
		CouplingQToE:      0.30,
		BaselineArrivalQ:  0.35,
	}
	switch strings.TrimSpace(preset) {
	case "boundary_saddle_marginal_canary":
		base.Preset = "boundary_saddle_marginal_canary"
		base.InitialQueueLoad = 0.58
		base.InitialErrorRate = 0.52
		base.DefenderControlU = 0.38
		base.AdversaryDisturbD = 0.34
		base.BaselineArrivalQ = 0.42
	case "unavoidable_adversarial_reach_breach":
		base.Preset = "unavoidable_adversarial_reach_breach"
		base.InitialQueueLoad = 0.68
		base.InitialErrorRate = 0.60
		base.DefenderControlU = 0.14
		base.AdversaryDisturbD = 0.62
		base.BaselineArrivalQ = 0.48
	}
	if customDisturbD > 0 {
		base.AdversaryDisturbD = math.Min(1.2, math.Max(0.02, customDisturbD))
	}
	return base
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// VerifyHostHJIReachability solves the 2D Hamilton-Jacobi-Isaacs variational
// inequality backward in time on [0, 1]^2 using upwind Local Lax-Friedrichs.
func VerifyHostHJIReachability(spec HostHJISpec) (*HostHJIReport, error) {
	if spec.GridResolution < 9 {
		spec.GridResolution = 21
	}
	if spec.GridResolution > 41 {
		spec.GridResolution = 41
	}
	if spec.HorizonSeconds <= 0 || spec.HorizonSeconds > 10 {
		return nil, errors.New("hjireach: horizon_seconds must be in (0, 10]")
	}
	if spec.DefenderControlU < 0 || spec.AdversaryDisturbD < 0 {
		return nil, errors.New("hjireach: defender and adversary bounds must be non-negative")
	}
	if strings.TrimSpace(spec.PolicyName) == "" {
		spec.PolicyName = "unnamed-hji-policy"
	}

	N := spec.GridResolution
	dx := 1.0 / float64(N-1)

	// Terminal target function l(q, e) >= 0 inside safe region, < 0 in unsafe SLA breach
	lGrid := make([]float64, N*N)
	V := make([]float64, N*N)
	VNext := make([]float64, N*N)

	idx := func(i, j int) int { return i*N + j }
	for i := 0; i < N; i++ {
		q := float64(i) * dx
		for j := 0; j < N; j++ {
			e := float64(j) * dx
			val := math.Min(spec.CriticalQueueMax-q, spec.CriticalErrorMax-e)
			lGrid[idx(i, j)] = val
			V[idx(i, j)] = val
		}
	}

	// Global Lax-Friedrichs artificial dissipation bounds (maximum absolute wave speeds)
	maxSpeedQ := math.Abs(spec.NaturalDrainQ) + math.Abs(spec.BaselineArrivalQ) + spec.DefenderControlU + spec.AdversaryDisturbD
	maxSpeedE := math.Abs(spec.NaturalDecayE) + math.Abs(spec.CouplingQToE) + spec.DefenderControlU + spec.AdversaryDisturbD
	if maxSpeedQ < 0.05 {
		maxSpeedQ = 0.05
	}
	if maxSpeedE < 0.05 {
		maxSpeedE = 0.05
	}

	// CFL-stable time step: dt * (maxSpeedQ/dx + maxSpeedE/dx) <= 0.70
	dtMax := 0.70 * dx / (maxSpeedQ + maxSpeedE)
	steps := int(math.Ceil(spec.HorizonSeconds / dtMax))
	if steps < 4 {
		steps = 4
	}
	if steps > 400 {
		steps = 400
	}
	dt := spec.HorizonSeconds / float64(steps)
	cfl := dt * (maxSpeedQ + maxSpeedE) / dx

	bilinear := func(grid []float64, q, e float64) float64 {
		qc := math.Min(1, math.Max(0, q))
		ec := math.Min(1, math.Max(0, e))
		fi := qc / dx
		fj := ec / dx
		i0 := int(math.Floor(fi))
		j0 := int(math.Floor(fj))
		if i0 >= N-1 {
			i0 = N - 2
		}
		if j0 >= N-1 {
			j0 = N - 2
		}
		tx := fi - float64(i0)
		ty := fj - float64(j0)
		v00 := grid[idx(i0, j0)]
		v10 := grid[idx(i0+1, j0)]
		v01 := grid[idx(i0, j0+1)]
		v11 := grid[idx(i0+1, j0+1)]
		return (1-tx)*(1-ty)*v00 + tx*(1-ty)*v10 + (1-tx)*ty*v01 + tx*ty*v11
	}

	recordSlice := func(tRem float64, grid []float64) HJISlice {
		safeCnt := 0
		minV := math.Inf(1)
		maxV := math.Inf(-1)
		for _, v := range grid {
			if v >= 0 {
				safeCnt++
			}
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
		}
		return HJISlice{
			TimeRemainingSec: round4(tRem),
			ValueAtInitial:   round4(bilinear(grid, spec.InitialQueueLoad, spec.InitialErrorRate)),
			SafeGridPct:      round4(100.0 * float64(safeCnt) / float64(len(grid))),
			MinValueDomain:   round4(minV),
			MaxValueDomain:   round4(maxV),
		}
	}

	slices := make([]HJISlice, 0, 5)
	slices = append(slices, recordSlice(0, V))
	captureSteps := map[int]bool{
		steps / 4:       true,
		steps / 2:       true,
		(3 * steps) / 4: true,
		steps:           true,
	}

	// Backward Hamilton-Jacobi-Isaacs PDE integration (Lax-Friedrichs + Variational Inequality)
	for s := 1; s <= steps; s++ {
		for i := 0; i < N; i++ {
			q := float64(i) * dx
			im := i - 1
			if im < 0 {
				im = 0
			}
			ip := i + 1
			if ip >= N {
				ip = N - 1
			}
			for j := 0; j < N; j++ {
				e := float64(j) * dx
				jm := j - 1
				if jm < 0 {
					jm = 0
				}
				jp := j + 1
				if jp >= N {
					jp = N - 1
				}

				vC := V[idx(i, j)]
				// Upwind one-sided finite differences (with linear extrapolation at boundaries)
				var dqMinus, dqPlus float64
				if i == 0 {
					dqPlus = (V[idx(1, j)] - vC) / dx
					dqMinus = dqPlus
				} else if i == N-1 {
					dqMinus = (vC - V[idx(N-2, j)]) / dx
					dqPlus = dqMinus
				} else {
					dqMinus = (vC - V[idx(im, j)]) / dx
					dqPlus = (V[idx(ip, j)] - vC) / dx
				}

				var deMinus, dePlus float64
				if j == 0 {
					dePlus = (V[idx(i, 1)] - vC) / dx
					deMinus = dePlus
				} else if j == N-1 {
					deMinus = (vC - V[idx(i, N-2)]) / dx
					dePlus = deMinus
				} else {
					deMinus = (vC - V[idx(i, jm)]) / dx
					dePlus = (V[idx(i, jp)] - vC) / dx
				}

				pq := 0.5 * (dqMinus + dqPlus)
				pe := 0.5 * (deMinus + dePlus)

				driftQ := -spec.NaturalDrainQ*q + spec.BaselineArrivalQ
				driftE := -spec.NaturalDecayE*e + spec.CouplingQToE*q

				// Exact minimax Isaacs Hamiltonian:
				// max_{u in [0, u_max]} min_{d in [-d_max, d_max]} [ p_q*(driftQ + d_q - u_q) + p_e*(driftE + d_e - u_e) ]
				defTermQ := spec.DefenderControlU * math.Max(0, -pq)
				defTermE := spec.DefenderControlU * math.Max(0, -pe)
				advTermQ := spec.AdversaryDisturbD * math.Abs(pq)
				advTermE := spec.AdversaryDisturbD * math.Abs(pe)
				ham := pq*driftQ + pe*driftE + defTermQ + defTermE - advTermQ - advTermE

				// Local Lax-Friedrichs numerical Hamiltonian adds stabilizing viscosity
				diss := 0.5*maxSpeedQ*(dqPlus-dqMinus) + 0.5*maxSpeedE*(dePlus-deMinus)
				updated := vC + dt*(ham+diss)

				// Variational inequality enforces safety for all tau in [0, T]: V(t,x) <= l(x)
				if lGrid[idx(i, j)] < updated {
					updated = lGrid[idx(i, j)]
				}
				VNext[idx(i, j)] = updated
			}
		}
		V, VNext = VNext, V
		if captureSteps[s] {
			slices = append(slices, recordSlice(float64(s)*dt, V))
		}
	}

	termL0 := bilinear(lGrid, spec.InitialQueueLoad, spec.InitialErrorRate)
	v0 := bilinear(V, spec.InitialQueueLoad, spec.InitialErrorRate)

	// Extract spatial gradient at initial state for optimal minimax feedback control
	eps := dx * 0.5
	pq0 := (bilinear(V, spec.InitialQueueLoad+eps, spec.InitialErrorRate) - bilinear(V, spec.InitialQueueLoad-eps, spec.InitialErrorRate)) / (2 * eps)
	pe0 := (bilinear(V, spec.InitialQueueLoad, spec.InitialErrorRate+eps) - bilinear(V, spec.InitialQueueLoad, spec.InitialErrorRate-eps)) / (2 * eps)

	uStarQ := 0.0
	if pq0 < 0 {
		uStarQ = spec.DefenderControlU
	}
	uStarE := 0.0
	if pe0 < 0 {
		uStarE = spec.DefenderControlU
	}
	dStarQ := spec.AdversaryDisturbD
	if pq0 > 0 {
		dStarQ = -spec.AdversaryDisturbD
	}
	dStarE := spec.AdversaryDisturbD
	if pe0 > 0 {
		dStarE = -spec.AdversaryDisturbD
	}

	safeFinal := slices[len(slices)-1].SafeGridPct
	authRatio := 9.99
	if spec.AdversaryDisturbD > 1e-6 {
		authRatio = spec.DefenderControlU / spec.AdversaryDisturbD
	}

	verdict := VerdictCertifiedSafeTube
	gateAllowed := true
	score := 98
	diag := ""

	switch {
	case v0 < 0:
		verdict = VerdictBlockedReachViolation
		gateAllowed = false
		score = int(math.Max(8, math.Round(35+v0*80)))
		diag = fmt.Sprintf("Initial canary state (q=%.2f, e=%.2f) lies inside the Backward Reachable Avoid-Tube (V(0,x0)=%.4f < 0): worst-case adversary d_max=%.2f overpowers defender u_max=%.2f within %.2fs.",
			spec.InitialQueueLoad, spec.InitialErrorRate, v0, spec.AdversaryDisturbD, spec.DefenderControlU, spec.HorizonSeconds)
	case v0 < 0.08:
		verdict = VerdictDegradedSaddleMargin
		gateAllowed = true
		score = int(math.Round(62 + (v0/0.08)*22))
		diag = fmt.Sprintf("Canary state approaches the HJI saddle separatrix (V(0,x0)=%.4f < 0.08); activate traffic shedding u*=(%.2f, %.2f) before expanding canary weight.",
			v0, uStarQ, uStarE)
	default:
		verdict = VerdictCertifiedSafeTube
		gateAllowed = true
		score = int(math.Min(100, math.Round(85+v0*45)))
	}

	rep := &HostHJIReport{
		PolicyName:              spec.PolicyName,
		Preset:                  spec.Preset,
		GridResolution:          N,
		PDEStepsExecuted:        steps,
		CFLNumber:               round4(cfl),
		TerminalMarginL0:        round4(termL0),
		BackwardTubeValueV0:     round4(v0),
		SafeTubeCoveragePct:     safeFinal,
		OptimalDefenderControlQ: round4(uStarQ),
		OptimalDefenderControlE: round4(uStarE),
		WorstAdversaryDisturbQ:  round4(dStarQ),
		WorstAdversaryDisturbE:  round4(dStarE),
		DefenderAuthorityRatio:  round4(authRatio),
		SafetyScorePct:          score,
		TubeSlices:              slices,
		Diagnostic:              diag,
		Verdict:                 verdict,
		GateAllowed:             gateAllowed,
	}

	canon, _ := json.Marshal(struct {
		Policy   string     `json:"policy"`
		N        int        `json:"n"`
		Steps    int        `json:"steps"`
		V0       float64    `json:"v0"`
		SafePct  float64    `json:"safe_pct"`
		Verdict  string     `json:"verdict"`
		Slices   []HJISlice `json:"slices"`
	}{
		Policy:  rep.PolicyName,
		N:       rep.GridResolution,
		Steps:   rep.PDEStepsExecuted,
		V0:      rep.BackwardTubeValueV0,
		SafePct: rep.SafeTubeCoveragePct,
		Verdict: rep.Verdict,
		Slices:  rep.TubeSlices,
	})
	sum := sha256.Sum256(canon)
	hexStr := hex.EncodeToString(sum[:])
	rep.ProofDigestSHA256 = hexStr
	rep.ProofHeadHex = hexStr[:12]
	rep.ProofTailHex = hexStr[len(hexStr)-12:]
	rep.ProofID = "hjireach_" + hexStr[:14]
	return rep, nil
}
