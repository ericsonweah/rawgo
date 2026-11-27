// Package ddl implements Platzer's Differential Dynamic Logic (dL) hybrid program
// safety verification ([alpha]phi), symbolic Lie-derivative barrier certificates,
// and validated RK4 + remainder enclosure over coupled discrete-continuous systems.
package ddl

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
)

// HybridThermalSafetySpec configures a Differential Dynamic Logic (dL) safety proof
// for a discrete DVFS/power-capping controller coupled with a continuous thermal/power ODE plant.
type HybridThermalSafetySpec struct {
	SystemName        string  `json:"system_name"`
	Preset            string  `json:"preset"` // "certified_dvfs_thermal_envelope", "delayed_polling_thermal_overshoot", "rack_breaker_inrush_cascade"
	ThrottleSetpointC float64 `json:"throttle_setpoint_c,omitempty"`
	PollingPeriodSec  float64 `json:"polling_period_sec,omitempty"`
	CriticalTempC     float64 `json:"critical_temp_c,omitempty"`
}

// ProofSequentObligation documents one dL sequent calculus obligation in [(ctrl ; plant)*]Safe.
type ProofSequentObligation struct {
	RuleName   string `json:"rule_name"`
	Sequent    string `json:"sequent"`
	Discharged bool   `json:"discharged"`
	Detail     string `json:"detail"`
}

// TrajectorySample records one continuous-time RK4 + interval-enclosure plant sample.
type TrajectorySample struct {
	TimeSec        float64 `json:"time_sec"`
	TempC          float64 `json:"temp_c"`
	UpperBoundTemp float64 `json:"upper_bound_temp_c"`
	PowerWatts     float64 `json:"power_watts"`
	Mode           string  `json:"mode"`
}

// HybridSafetyProofReport summarizes Differential Dynamic Logic invariant & barrier verification.
type HybridSafetyProofReport struct {
	ProofID                     string                   `json:"proof_id"`
	SystemName                  string                   `json:"system_name"`
	Preset                      string                   `json:"preset"`
	HybridProgramFormula        string                   `json:"hybrid_program_formula"`
	LoopInvariantFormula        string                   `json:"loop_invariant_formula"`
	ThrottleSetpointC           float64                  `json:"throttle_setpoint_c"`
	PollingPeriodSec            float64                  `json:"polling_period_sec"`
	CriticalTempC               float64                  `json:"critical_temp_c"`
	BreakerLimitWatts           float64                  `json:"breaker_limit_watts"`
	WorstCasePeakTempC          float64                  `json:"worst_case_peak_temp_c"`
	ThermalMarginC              float64                  `json:"thermal_margin_c"`
	BoundaryLieDerivativeCPerS  float64                  `json:"boundary_lie_derivative_c_per_s"`
	InductiveInitValid          bool                     `json:"inductive_init_valid"`
	DiscreteCtrlValid           bool                     `json:"discrete_ctrl_valid"`
	DifferentialBarrierValid    bool                     `json:"differential_barrier_valid"`
	InterSampleEnvelopeValid    bool                     `json:"inter_sample_envelope_valid"`
	BreachTimeSec               float64                  `json:"breach_time_sec,omitempty"`
	SafetyScorePct              int                      `json:"safety_score_pct"`
	Obligations                 []ProofSequentObligation `json:"obligations"`
	Trajectory                  []TrajectorySample       `json:"trajectory"`
	Verdict                     string                   `json:"verdict"` // "CERTIFIED_HYBRID_INVARIANT_SAFE", "UNSAFE_CONTINUOUS_THERMAL_BREACH", "UNSAFE_DISCRETE_GUARD_VIOLATION"
	GateAllowed                 bool                     `json:"gate_allowed"`
	ProofDigestSHA256           string                   `json:"proof_digest_sha256"`
}

// rk4Step advances dT/dt = P/C_th - (T - T_amb)/(R_th*C_th) by step dt with Peano/Taylor remainder enclosure.
func rk4Step(tempC, powerW, dt, cTh, rTh, tAmb float64) (nextT float64, remainderBound float64) {
	f := func(T float64) float64 {
		return (powerW / cTh) - (T-tAmb)/(rTh*cTh)
	}
	k1 := f(tempC)
	k2 := f(tempC + 0.5*dt*k1)
	k3 := f(tempC + 0.5*dt*k2)
	k4 := f(tempC + dt*k3)
	nextT = tempC + (dt/6.0)*(k1+2*k2+2*k3+k4)

	// Exact 5th-order local truncation bound for linear ODE y' = a - k*y: |R_5| <= (k^5 * |T_inf - T| * dt^5) / 120
	kc := 1.0 / (rTh * cTh)
	tInf := tAmb + powerW*rTh
	rem := (math.Pow(kc*dt, 5) * math.Abs(tInf-tempC)) / 120.0
	return nextT, rem + 1e-9
}

// VerifyHybridThermalPowerSafety proves or refutes [(alpha_ctrl ; {T' = f(T,P), t' = 1 & t <= tau})*](T <= T_crit & P <= P_max)
// using dL loop-induction, Lie-derivative barrier certificates, and validated RK4 reachability tubes.
func VerifyHybridThermalPowerSafety(spec HybridThermalSafetySpec) (*HybridSafetyProofReport, error) {
	name := strings.TrimSpace(spec.SystemName)
	if name == "" {
		name = "baremetal-dvfs-thermal-v25"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "certified_dvfs_thermal_envelope"
	}

	const (
		tAmb         = 24.0  // Ambient rack inlet °C
		cTh          = 38.0  // Die + vapor-chamber thermal capacitance (J/°C)
		rTh          = 0.145 // Thermal resistance (°C/W)
		breakerLimit = 650.0 // Per-node rack PDU breaker ceiling (W)
	)
	kc := 1.0 / (rTh * cTh) // ~0.181488 s^-1

	tCrit := spec.CriticalTempC
	if tCrit <= 40 {
		tCrit = 95.0
	}

	tTrig := spec.ThrottleSetpointC
	tau := spec.PollingPeriodSec
	pBoost := 610.0
	pThrottle := 210.0
	tInit := 52.0

	switch preset {
	case "certified_dvfs_thermal_envelope":
		if tTrig <= 0 {
			tTrig = 76.0
		}
		if tau <= 0 {
			tau = 1.6
		}
	case "delayed_polling_thermal_overshoot":
		if tTrig <= 0 {
			tTrig = 89.0
		}
		if tau <= 0 {
			tau = 4.2
		}
		pBoost = 625.0
	case "rack_breaker_inrush_cascade":
		if tTrig <= 0 {
			tTrig = 78.0
		}
		if tau <= 0 {
			tau = 1.6
		}
		// Uncoordinated dual-socket turbo surge exceeds 650W rack breaker before ODE step!
		pBoost = 720.0
	default:
		return nil, fmt.Errorf("unknown ddl preset %q", preset)
	}

	// 1. Inductive Base Case: Init |- Inv  (T_0 <= T_crit & P_0 <= P_breaker)
	initValid := tInit <= tCrit && pThrottle <= breakerLimit

	// 2. Discrete Controller Guard: Inv |- [ctrl]Inv_pre (Assigned power P in {P_boost, P_throttle} <= P_breaker)
	discreteValid := pBoost <= breakerLimit && pThrottle <= breakerLimit && tTrig < tCrit

	// 3. Symbolic Lie Derivative of Barrier B(T) = T - T_crit under Throttle Mode at Boundary T = T_crit:
	//    L_f(B)|_{T=T_crit, P=P_throttle} = P_throttle/C_th - (T_crit - T_amb)/(R_th*C_th)
	lieDerivAtBoundary := (pThrottle / cTh) - (tCrit-tAmb)/(rTh*cTh)
	barrierValid := lieDerivAtBoundary < 0

	// 4. Exact Worst-Case Continuous Envelope from Worst Unthrottled Pre-State T = T_trig^- over t in [0, tau]:
	//    T(tau) = T_inf(P_boost) + (T_trig - T_inf(P_boost)) * exp(-kc * tau)
	tInfBoost := tAmb + pBoost*rTh
	analyticalPeak := tInfBoost + (tTrig-tInfBoost)*math.Exp(-kc*tau)

	// Simulate multi-cycle hybrid execution starting near stressful pre-trigger state T = tTrig - 0.2°C
	// to cross-verify RK4 + remainder enclosure and synthesize concrete breach witness if unsafe.
	var traj []TrajectorySample
	curT := math.Min(tCrit-2.0, tTrig-0.25)
	accumRem := 0.0
	simTime := 0.0
	maxObservedUpper := curT
	breachTime := 0.0

	for cycle := 0; cycle < 3; cycle++ {
		// Discrete control transition (alpha_ctrl)
		mode := "boost"
		curP := pBoost
		if curT >= tTrig {
			mode = "dvfs_throttle"
			curP = pThrottle
		}
		subSteps := 10
		dt := tau / float64(subSteps)
		for s := 0; s < subSteps; s++ {
			if s == 0 && cycle == 0 {
				traj = append(traj, TrajectorySample{
					TimeSec:        roundTo(simTime, 2),
					TempC:          roundTo(curT, 2),
					UpperBoundTemp: roundTo(curT+accumRem, 2),
					PowerWatts:     curP,
					Mode:           mode,
				})
			}
			nextT, rem := rk4Step(curT, curP, dt, cTh, rTh, tAmb)
			curT = nextT
			accumRem += rem
			simTime += dt
			if curT+accumRem > maxObservedUpper {
				maxObservedUpper = curT + accumRem
			}
			if breachTime == 0 && (curT+accumRem > tCrit || curP > breakerLimit) {
				breachTime = roundTo(simTime, 2)
			}
		}
		traj = append(traj, TrajectorySample{
			TimeSec:        roundTo(simTime, 2),
			TempC:          roundTo(curT, 2),
			UpperBoundTemp: roundTo(curT+accumRem, 2),
			PowerWatts:     curP,
			Mode:           mode,
		})
	}

	worstPeak := math.Max(analyticalPeak, maxObservedUpper)
	marginC := tCrit - worstPeak
	envelopeValid := worstPeak <= tCrit

	obligations := []ProofSequentObligation{
		{
			RuleName:   "loop-init (I0)",
			Sequent:    fmt.Sprintf("T=%.1f°C & P=%.0fW |- T <= %.1f°C & P <= %.0fW", tInit, pThrottle, tCrit, breakerLimit),
			Discharged: initValid,
			Detail:     "Initial cold/steady rack state satisfies invariant envelope.",
		},
		{
			RuleName:   "choice-assign ([∪ :=])",
			Sequent:    fmt.Sprintf("Inv |- [?(T < %.1f); P:=%.0f ∪ ?(T >= %.1f); P:=%.0f](P <= %.0fW)", tTrig, pBoost, tTrig, pThrottle, breakerLimit),
			Discharged: discreteValid,
			Detail:     fmt.Sprintf("Boost=%.0fW, Throttle=%.0fW vs Breaker=%.0fW.", pBoost, pThrottle, breakerLimit),
		},
		{
			RuleName:   "dI-barrier (Lie Derivative)",
			Sequent:    fmt.Sprintf("T=%.1f°C & P=%.0fW |- L_f(T - T_crit) = %.3f °C/s < 0", tCrit, pThrottle, lieDerivAtBoundary),
			Discharged: barrierValid,
			Detail:     "Throttle cooling vector strictly points inward on thermal boundary.",
		},
		{
			RuleName:   "ODE-solve ([T'=f(T,P) & t<=τ])",
			Sequent:    fmt.Sprintf("T < %.1f°C & P=%.0fW |- ∀t∈[0,%.2fs] T(t) <= %.2f°C <= %.1f°C", tTrig, pBoost, tau, worstPeak, tCrit),
			Discharged: envelopeValid,
			Detail:     fmt.Sprintf("Worst-case inter-sample peak %.2f°C (margin %+.2f°C).", worstPeak, marginC),
		},
	}

	verdict := "CERTIFIED_HYBRID_INVARIANT_SAFE"
	gateAllowed := true
	score := 100
	if !discreteValid {
		verdict = "UNSAFE_DISCRETE_GUARD_VIOLATION"
		gateAllowed = false
		score = 15
	} else if !initValid || !barrierValid || !envelopeValid {
		verdict = "UNSAFE_CONTINUOUS_THERMAL_BREACH"
		gateAllowed = false
		score = clampScore(int(50.0 + marginC*6.0))
	}

	hpFormula := fmt.Sprintf("[((?(T < %.1f); P := %.0f ∪ ?(T >= %.1f); P := %.0f) ; {T' = P/%.0f - (T-%.0f)/%.2f, t' = 1 & t <= %.2f})*](T <= %.1f ∧ P <= %.0f)",
		tTrig, pBoost, tTrig, pThrottle, cTh, tAmb, rTh*cTh, tau, tCrit, breakerLimit)
	invFormula := fmt.Sprintf("T <= %.1f°C ∧ P <= %.0fW ∧ (P = %.0fW → T + %.2f <= %.1f°C)",
		tCrit, breakerLimit, pBoost, worstPeak-tTrig, tCrit)

	digestIn := fmt.Sprintf("%s|%s|%.2f|%.2f|%.4f|%.4f|%s",
		name, preset, tTrig, tau, worstPeak, lieDerivAtBoundary, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &HybridSafetyProofReport{
		ProofID:                    "ddl_" + digestHex[:12],
		SystemName:                 name,
		Preset:                     preset,
		HybridProgramFormula:       hpFormula,
		LoopInvariantFormula:       invFormula,
		ThrottleSetpointC:          roundTo(tTrig, 2),
		PollingPeriodSec:           roundTo(tau, 2),
		CriticalTempC:              roundTo(tCrit, 2),
		BreakerLimitWatts:          breakerLimit,
		WorstCasePeakTempC:         roundTo(worstPeak, 2),
		ThermalMarginC:             roundTo(marginC, 2),
		BoundaryLieDerivativeCPerS: roundTo(lieDerivAtBoundary, 3),
		InductiveInitValid:         initValid,
		DiscreteCtrlValid:          discreteValid,
		DifferentialBarrierValid:   barrierValid,
		InterSampleEnvelopeValid:   envelopeValid,
		BreachTimeSec:              breachTime,
		SafetyScorePct:             score,
		Obligations:                obligations,
		Trajectory:                 traj,
		Verdict:                    verdict,
		GateAllowed:                gateAllowed,
		ProofDigestSHA256:          digestHex,
	}, nil
}

func roundTo(v float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(v*p) / p
}

func clampScore(s int) int {
	if s < 5 {
		return 5
	}
	if s > 95 {
		return 95
	}
	return s
}
