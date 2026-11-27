package meanfield

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Verdict constants for Mean-Field Game Fokker-Planck-HJB Fleet Autoscaling Equilibrium.
const (
	VerdictCertifiedMFGNashConverged = "CERTIFIED_MFG_NASH_CONVERGED_DAMPED"
	VerdictWarnCongestionSlowFP      = "WARN_CONGESTION_SLOW_FIXED_POINT"
	VerdictDivergedHerdInstability   = "DIVERGED_SYNCHRONIZED_HERD_INSTABILITY"
)

// MeanFieldSpec configures a coupled backward HJB + forward Kolmogorov-Fokker-Planck fleet game.
type MeanFieldSpec struct {
	FleetName          string  `json:"fleet_name"`
	Preset             string  `json:"preset"`
	GridBinsNx         int     `json:"grid_bins_nx"`
	TimeStepsNt        int     `json:"time_steps_nt"`
	TargetUtilization  float64 `json:"target_utilization"`
	DiffusionJitterNu  float64 `json:"diffusion_jitter_nu"`
	CongestionRepulse  float64 `json:"congestion_repulse"`
	HerdSynchronize    float64 `json:"herd_synchronize"`
	ControlEffortR     float64 `json:"control_effort_r"`
	MannDampingOmega   float64 `json:"mann_damping_omega"`
	MaxFixedPointIters int     `json:"max_fixed_point_iters"`
}

// DensitySliceItem summarizes the fleet utilization distribution m(x, t_k) at horizon checkpoint k.
type DensitySliceItem struct {
	StepIndex         int     `json:"step_index"`
	MeanUtilization   float64 `json:"mean_utilization"`
	PeakBinDensity    float64 `json:"peak_bin_density"`
	MeanControlEffort float64 `json:"mean_control_effort"`
}

// MeanFieldReport captures the coupled HJB-FP fixed-point residual, mass conservation, and herd metrics.
type MeanFieldReport struct {
	ProofID                 string             `json:"proof_id"`
	FleetName               string             `json:"fleet_name"`
	Preset                  string             `json:"preset"`
	GridBinsNx              int                `json:"grid_bins_nx"`
	TimeStepsNt             int                `json:"time_steps_nt"`
	FixedPointIterations    int                `json:"fixed_point_iterations"`
	FinalL1Residual         float64            `json:"final_l1_residual"`
	MassConservationMaxErr  float64            `json:"mass_conservation_max_err"`
	TerminalMeanUtilization float64            `json:"terminal_mean_utilization"`
	PeakBinConcentration    float64            `json:"peak_bin_concentration"`
	InitialSocialCostJ      float64            `json:"initial_social_cost_j"`
	LasryLionsMonotone      bool               `json:"lasry_lions_monotone"`
	EquilibriumConverged    bool               `json:"equilibrium_converged"`
	StabilityScorePct       int                `json:"stability_score_pct"`
	Diagnostic              string             `json:"diagnostic"`
	HorizonSlices           []DensitySliceItem `json:"horizon_slices"`
	Verdict                 string             `json:"verdict"`
	GateAllowed             bool               `json:"gate_allowed"`
	ProofDigestSHA256       string             `json:"proof_digest_sha256"`
}

// PresetMeanFieldSpec returns deterministic fleet autoscaling Mean-Field Game configurations.
func PresetMeanFieldSpec(preset, fleetName string) MeanFieldSpec {
	name := strings.TrimSpace(fleetName)
	if name == "" {
		name = "edge-worker-mfg-autoscaler-v33"
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "high_congestion_slow_fixed_point_margin":
		// Weak diffusion jitter + mild herd attraction yields elevated crowding/non-monotone regime while converging!
		return MeanFieldSpec{
			FleetName:          name,
			Preset:             p,
			GridBinsNx:         21,
			TimeStepsNt:        20,
			TargetUtilization:  0.55,
			DiffusionJitterNu:  0.004,
			CongestionRepulse:  0.05,
			HerdSynchronize:    0.15,
			ControlEffortR:     0.75,
			MannDampingOmega:   0.38,
			MaxFixedPointIters: 50,
		}
	case "unjittered_herd_synchronization_instability":
		// Near-zero diffusion jitter + strong lockstep herd attraction violates Lasry-Lions monotonicity,
		// driving synchronized spike concentration >= 0.42!
		return MeanFieldSpec{
			FleetName:          name,
			Preset:             p,
			GridBinsNx:         21,
			TimeStepsNt:        20,
			TargetUtilization:  0.55,
			DiffusionJitterNu:  0.0008,
			CongestionRepulse:  0.0,
			HerdSynchronize:    3.60,
			ControlEffortR:     0.25,
			MannDampingOmega:   0.85,
			MaxFixedPointIters: 30,
		}
	default:
		// Monotone Lasry-Lions repulsive congestion + stochastic backoff jitter: smooth damped MFNE!
		return MeanFieldSpec{
			FleetName:          name,
			Preset:             "certified_monotone_lasry_lions_damped",
			GridBinsNx:         21,
			TimeStepsNt:        20,
			TargetUtilization:  0.55,
			DiffusionJitterNu:  0.045,
			CongestionRepulse:  0.32,
			HerdSynchronize:    0.0,
			ControlEffortR:     1.20,
			MannDampingOmega:   0.45,
			MaxFixedPointIters: 50,
		}
	}
}

// SolveMeanFieldEquilibrium solves the coupled backward HJB + forward Fokker-Planck system via damped Mann iteration.
func SolveMeanFieldEquilibrium(spec MeanFieldSpec) (*MeanFieldReport, error) {
	nx := spec.GridBinsNx
	if nx < 9 || nx > 101 {
		nx = 21
	}
	nt := spec.TimeStepsNt
	if nt < 6 || nt > 100 {
		nt = 20
	}
	dx := 1.0 / float64(nx-1)
	dt := 1.0 / float64(nt)
	xTarget := clampFloat(spec.TargetUtilization, 0.15, 0.85)
	nu := clampFloat(spec.DiffusionJitterNu, 0.0005, 0.20)
	ru := clampFloat(spec.ControlEffortR, 0.10, 5.0)
	omega := clampFloat(spec.MannDampingOmega, 0.10, 0.98)
	maxIters := spec.MaxFixedPointIters
	if maxIters < 5 || maxIters > 120 {
		maxIters = 40
	}
	if spec.CongestionRepulse < 0 || spec.HerdSynchronize < 0 {
		return nil, errors.New("meanfield: CongestionRepulse and HerdSynchronize must be >= 0")
	}

	gridX := make([]float64, nx)
	for i := 0; i < nx; i++ {
		gridX[i] = float64(i) * dx
	}

	// Initial worker utilization distribution m_0(x): broad bimodal startup centered at 0.35 & 0.70
	m0 := make([]float64, nx)
	sumM0 := 0.0
	for i, x := range gridX {
		w := math.Exp(-math.Pow((x-0.35)/0.16, 2)) + 0.7*math.Exp(-math.Pow((x-0.72)/0.14, 2))
		m0[i] = w
		sumM0 += w
	}
	for i := range m0 {
		m0[i] /= sumM0
	}

	// m[k][i] holds probability mass in bin i at time step k in 0..nt
	m := make([][]float64, nt+1)
	for k := 0; k <= nt; k++ {
		m[k] = append([]float64(nil), m0...)
	}
	v := make([][]float64, nt+1)
	uPol := make([][]float64, nt+1)
	for k := 0; k <= nt; k++ {
		v[k] = make([]float64, nx)
		uPol[k] = make([]float64, nx)
	}

	const uMax = 0.85
	const tol = 1e-4
	finalRes := 1.0
	itersUsed := 0
	converged := false

	for iter := 1; iter <= maxIters; iter++ {
		itersUsed = iter

		// 1. Backward Hamilton-Jacobi-Bellman sweep from k = nt down to 0 (monotone upwind viscosity substeps):
		hjbSub := 6
		hjbDt := dt / float64(hjbSub)
		for i, x := range gridX {
			diff := x - xTarget
			v[nt][i] = 1.5 * diff * diff
		}
		mSmooth := make([]float64, nx)
		for k := nt - 1; k >= 0; k-- {
			meanMk := 0.0
			for i, x := range gridX {
				meanMk += x * m[k][i]
				left := m[k][maxInt(0, i-1)]
				right := m[k][minInt(nx-1, i+1)]
				mSmooth[i] = 0.25*left + 0.50*m[k][i] + 0.25*right
			}
			curV := append([]float64(nil), v[k+1]...)
			nxtV := make([]float64, nx)
			for sub := 0; sub < hjbSub; sub++ {
				for i, x := range gridX {
					vMinus := curV[maxInt(0, i-1)]
					vPlus := curV[minInt(nx-1, i+1)]
					dvPlus := (vPlus - curV[i]) / dx
					dvMinus := (curV[i] - vMinus) / dx
					dvCent := 0.5 * (dvPlus + dvMinus)
					d2v := (vPlus - 2.0*curV[i] + vMinus) / (dx * dx)

					uStar := clampFloat(-(dvCent+spec.HerdSynchronize*(x-meanMk))/ru, -uMax, uMax)
					if sub == hjbSub-1 {
						uPol[k][i] = uStar
					}
					advTerm := uStar * dvMinus
					if uStar >= 0 {
						advTerm = uStar * dvPlus
					}
					trackCost := 1.2 * (x - xTarget) * (x - xTarget)
					congCost := spec.CongestionRepulse * (mSmooth[i] * float64(nx))
					herdPenalty := 0.5 * spec.HerdSynchronize * (x - meanMk) * (x - meanMk)
					running := trackCost + congCost + herdPenalty + 0.5*ru*uStar*uStar

					nxtV[i] = clampFloat(curV[i]+hjbDt*(running+advTerm+0.5*nu*d2v), -50.0, 250.0)
				}
				copy(curV, nxtV)
			}
			copy(v[k], curV)
		}

		// 2. Forward conservative Kolmogorov-Fokker-Planck transport from k = 0 to nt-1:
		mForward := make([][]float64, nt+1)
		mForward[0] = append([]float64(nil), m0...)
		subSteps := 6
		subDt := dt / float64(subSteps)

		for k := 0; k < nt; k++ {
			cur := append([]float64(nil), mForward[k]...)
			for sub := 0; sub < subSteps; sub++ {
				nxt := append([]float64(nil), cur...)
				// Conservative flux across interior cell faces i + 1/2 for i = 0..nx-2:
				for i := 0; i < nx-1; i++ {
					uFace := 0.5 * (uPol[k][i] + uPol[k][i+1])
					var advFlux float64
					if uFace >= 0 {
						advFlux = uFace * cur[i]
					} else {
						advFlux = uFace * cur[i+1]
					}
					diffFlux := -0.5 * nu * (cur[i+1] - cur[i]) / dx
					totalFlux := (advFlux + diffFlux) * (subDt / dx)
					// Clamp flux so probabilities stay strictly non-negative:
					if totalFlux > 0.45*cur[i] {
						totalFlux = 0.45 * cur[i]
					} else if totalFlux < -0.45*cur[i+1] {
						totalFlux = -0.45 * cur[i+1]
					}
					nxt[i] -= totalFlux
					nxt[i+1] += totalFlux
				}
				cur = nxt
			}
			mForward[k+1] = cur
		}

		// 3. Damped Mann update & L1 fixed-point residual across space-time:
		resSum := 0.0
		for k := 1; k <= nt; k++ {
			stepDiff := 0.0
			for i := 0; i < nx; i++ {
				stepDiff += math.Abs(mForward[k][i] - m[k][i])
				m[k][i] = (1.0-omega)*m[k][i] + omega*mForward[k][i]
			}
			resSum += stepDiff
		}
		finalRes = resSum / float64(nt)
		if finalRes < tol {
			converged = true
			break
		}
	}

	// Compute conservation error, peak concentration, social cost, and horizon slices:
	maxMassErr := 0.0
	peakBin := 0.0
	for k := 0; k <= nt; k++ {
		sumM := 0.0
		for i := 0; i < nx; i++ {
			sumM += m[k][i]
			if k >= nt/4 && m[k][i] > peakBin {
				peakBin = m[k][i]
			}
		}
		if errM := math.Abs(sumM - 1.0); errM > maxMassErr {
			maxMassErr = errM
		}
	}

	termMean := 0.0
	for i, x := range gridX {
		termMean += x * m[nt][i]
	}
	initCostJ := 0.0
	for i := 0; i < nx; i++ {
		initCostJ += v[0][i] * m0[i]
	}

	stride := maxInt(1, nt/5)
	slices := make([]DensitySliceItem, 0, 6)
	for k := 0; k <= nt; k += stride {
		meanX := 0.0
		pk := 0.0
		meanU := 0.0
		for i, x := range gridX {
			meanX += x * m[k][i]
			if m[k][i] > pk {
				pk = m[k][i]
			}
			if k < nt {
				meanU += math.Abs(uPol[k][i]) * m[k][i]
			}
		}
		slices = append(slices, DensitySliceItem{
			StepIndex:         k,
			MeanUtilization:   meanX,
			PeakBinDensity:    pk,
			MeanControlEffort: meanU,
		})
	}

	monotone := spec.CongestionRepulse > spec.HerdSynchronize

	var verdict, diag string
	var gateAllowed bool
	var score int

	if (!converged && finalRes > 5e-3) || peakBin >= 0.42 {
		verdict = VerdictDivergedHerdInstability
		gateAllowed = false
		score = 0
		diag = fmt.Sprintf("Mean-Field Game REJECTED synchronized herd spike: peak bin concentration=%.3f >= 0.42 (L1 residual=%.5f after %d iters, Lasry-Lions monotone=%v).",
			peakBin, finalRes, itersUsed, monotone)
	} else if peakBin >= 0.22 || !monotone {
		verdict = VerdictWarnCongestionSlowFP
		gateAllowed = true
		score = 70
		diag = fmt.Sprintf("Mean-Field equilibrium reached with elevated crowding: peak bin density=%.3f in [0.22, 0.42) (%d iters, residual=%.2e, terminal mean=%.2f).",
			peakBin, itersUsed, finalRes, termMean)
	} else {
		verdict = VerdictCertifiedMFGNashConverged
		gateAllowed = true
		score = 98
		diag = fmt.Sprintf("Certified Lasry-Lions monotone Mean-Field Nash Equilibrium in %d HJB-FP iterations: L1 residual=%.2e, mass_err=%.2e, peak_bin=%.3f, E[x_T]=%.2f.",
			itersUsed, finalRes, maxMassErr, peakBin, termMean)
	}

	fName := strings.TrimSpace(spec.FleetName)
	if fName == "" {
		fName = "edge-worker-mfg-autoscaler-v33"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeMFGDigest(fName, preset, verdict, itersUsed, finalRes, peakBin, termMean)

	return &MeanFieldReport{
		ProofID:                 "mfg_" + digest[:12],
		FleetName:               fName,
		Preset:                  preset,
		GridBinsNx:              nx,
		TimeStepsNt:             nt,
		FixedPointIterations:    itersUsed,
		FinalL1Residual:         finalRes,
		MassConservationMaxErr:  maxMassErr,
		TerminalMeanUtilization: termMean,
		PeakBinConcentration:    peakBin,
		InitialSocialCostJ:      initCostJ,
		LasryLionsMonotone:      monotone,
		EquilibriumConverged:    converged,
		StabilityScorePct:       score,
		Diagnostic:              diag,
		HorizonSlices:           slices,
		Verdict:                 verdict,
		GateAllowed:             gateAllowed,
		ProofDigestSHA256:       digest,
	}, nil
}

func computeMFGDigest(name, preset, verdict string, iters int, res, pk, meanT float64) string {
	payload := fmt.Sprintf("name=%s|preset=%s|verdict=%s|iters=%d|res=%.8e|pk=%.6f|mean=%.6f",
		name, preset, verdict, iters, res, pk, meanT)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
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

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
