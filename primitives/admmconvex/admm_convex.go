// Package admmconvex implements the Alternating Direction Method of Multipliers (ADMM)
// with over-relaxation and Boyd-Parikh-Chu-Peleato-Eckstein adaptive penalty scaling
// for separable multi-tenant host GPU power, thermal, and NVMe IOPS consensus allocation.
package admmconvex

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// TenantBlock defines one separable quadratic-cost tenant workload i:
// f_i(x_i) = 0.5 * QuadCurvatureQ * (x_i - DesiredPowerW)^2 + LinearTariffC * x_i
// subject to SLAFloorW <= x_i <= SLACeilingW.
type TenantBlock struct {
	TenantName     string  `json:"tenant_name"`
	QuadCurvatureQ float64 `json:"quad_curvature_q"`
	LinearTariffC  float64 `json:"linear_tariff_c"`
	DesiredPowerW  float64 `json:"desired_power_w"`
	SLAFloorW      float64 `json:"sla_floor_w"`
	SLACeilingW    float64 `json:"sla_ceiling_w"`
}

// ADMMConvexSpec configures a coupled consensus sharing ADMM solve:
// min_{x, z} sum_i f_i(x_i)  s.t.  x_i - z_i = 0,  l_i <= x_i <= u_i,  sum_i z_i <= SharingEnvelopeW, z_i >= 0.
type ADMMConvexSpec struct {
	ClusterName      string        `json:"cluster_name"`
	Preset           string        `json:"preset"`
	Tenants          []TenantBlock `json:"tenants"`
	SharingEnvelopeW float64       `json:"sharing_envelope_w"`
	HostBreakerCapW  float64       `json:"host_breaker_cap_w"`
	InitialRho       float64       `json:"initial_rho"`
	OverRelaxAlpha   float64       `json:"over_relax_alpha"`
	MaxIterations    int           `json:"max_iterations"`
	Tolerance        float64       `json:"tolerance"`
}

// TenantAllocation summarizes the converged primal-dual consensus state for one tenant.
type TenantAllocation struct {
	TenantName        string  `json:"tenant_name"`
	PrimalPowerW      float64 `json:"primal_power_w"`
	ConsensusPowerW   float64 `json:"consensus_power_w"`
	DesiredPowerW     float64 `json:"desired_power_w"`
	SLAFloorW         float64 `json:"sla_floor_w"`
	SLACeilingW       float64 `json:"sla_ceiling_w"`
	DualPriceLambda   float64 `json:"dual_price_lambda"`
	ConsensusGapW     float64 `json:"consensus_gap_w"`
	ClampedUtilBarPct int     `json:"clamped_util_bar_pct"`
}

// ADMMConvexReport certifies primal/dual residual convergence, Boyd adaptive rho scaling,
// and coupled sharing envelope solvency.
type ADMMConvexReport struct {
	PlanID                   string             `json:"plan_id"`
	ClusterName              string             `json:"cluster_name"`
	Preset                   string             `json:"preset"`
	TenantsCount             int                `json:"tenants_count"`
	IterationsRun            int                `json:"iterations_run"`
	FinalPenaltyRho          float64            `json:"final_penalty_rho"`
	RhoAdaptationsCount      int                `json:"rho_adaptations_count"`
	PrimalObjectiveCost      float64            `json:"primal_objective_cost"`
	TotalConsensusPowerW     float64            `json:"total_consensus_power_w"`
	TotalDesiredPowerW       float64            `json:"total_desired_power_w"`
	TotalSLAFloorW           float64            `json:"total_sla_floor_w"`
	SharingEnvelopeW         float64            `json:"sharing_envelope_w"`
	HostBreakerCapW          float64            `json:"host_breaker_cap_w"`
	PrimalResidualNorm       float64            `json:"primal_residual_norm"`
	DualResidualNorm         float64            `json:"dual_residual_norm"`
	MaxDualShadowLambda      float64            `json:"max_dual_shadow_lambda"`
	KKTStationarityResidual  float64            `json:"kkt_stationarity_residual"`
	BreakerUtilizationPct    float64            `json:"breaker_utilization_pct"`
	ClampedBreakerRingPct    int                `json:"clamped_breaker_ring_pct"`
	SlaterFeasibleVerified   bool               `json:"slater_feasible_verified"`
	ResidualsConvergedOK     bool               `json:"residuals_converged_ok"`
	KKTVariationalVerified   bool               `json:"kkt_variational_verified"`
	AssuranceScorePct        int                `json:"assurance_score_pct"`
	Diagnostic               string             `json:"diagnostic"`
	TenantAllocations        []TenantAllocation `json:"tenant_allocations"`
	Verdict                  string             `json:"verdict"`
	GateSafe                 bool               `json:"gate_safe"`
	ProofDigestSHA256        string             `json:"proof_digest_sha256"`
}

// PresetADMMConvexSpec returns deterministic multi-tenant GPU power/IOPS sharing presets.
func PresetADMMConvexSpec(preset, clusterName string) ADMMConvexSpec {
	name := strings.TrimSpace(clusterName)
	if name == "" {
		name = "admm-gpu-power-consensus-v42"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_admm_consensus_power_optimal"
	}

	baseTenants := []TenantBlock{
		{TenantName: "A100-Train-0", QuadCurvatureQ: 1.40, LinearTariffC: 0.20, DesiredPowerW: 195.0, SLAFloorW: 90.0, SLACeilingW: 260.0},
		{TenantName: "H100-Infer-1", QuadCurvatureQ: 1.80, LinearTariffC: 0.15, DesiredPowerW: 175.0, SLAFloorW: 85.0, SLACeilingW: 240.0},
		{TenantName: "KV-Cache-2", QuadCurvatureQ: 1.20, LinearTariffC: 0.25, DesiredPowerW: 115.0, SLAFloorW: 55.0, SLACeilingW: 170.0},
		{TenantName: "NVMe-Compactor-3", QuadCurvatureQ: 0.95, LinearTariffC: 0.30, DesiredPowerW: 88.0, SLAFloorW: 40.0, SLACeilingW: 140.0},
		{TenantName: "Embed-Batch-4", QuadCurvatureQ: 1.10, LinearTariffC: 0.22, DesiredPowerW: 92.0, SLAFloorW: 45.0, SLACeilingW: 150.0},
	}

	switch p {
	case "tight_thermal_cap_adaptive_rho_warn":
		tight := make([]TenantBlock, len(baseTenants))
		copy(tight, baseTenants)
		for i := range tight {
			tight[i].DesiredPowerW *= 1.58
			tight[i].SLACeilingW *= 1.35
		}
		return ADMMConvexSpec{
			ClusterName:      name,
			Preset:           p,
			Tenants:          tight,
			SharingEnvelopeW: 828.0,
			HostBreakerCapW:  900.0,
			InitialRho:       0.35,
			OverRelaxAlpha:   1.65,
			MaxIterations:    400,
			Tolerance:        1e-10,
		}
	case "infeasible_sla_floor_power_breach":
		breach := []TenantBlock{
			{TenantName: "A100-Train-0", QuadCurvatureQ: 1.40, LinearTariffC: 0.20, DesiredPowerW: 270.0, SLAFloorW: 235.0, SLACeilingW: 300.0},
			{TenantName: "H100-Infer-1", QuadCurvatureQ: 1.80, LinearTariffC: 0.15, DesiredPowerW: 260.0, SLAFloorW: 225.0, SLACeilingW: 290.0},
			{TenantName: "KV-Cache-2", QuadCurvatureQ: 1.20, LinearTariffC: 0.25, DesiredPowerW: 210.0, SLAFloorW: 185.0, SLACeilingW: 240.0},
			{TenantName: "NVMe-Compactor-3", QuadCurvatureQ: 0.95, LinearTariffC: 0.30, DesiredPowerW: 190.0, SLAFloorW: 165.0, SLACeilingW: 220.0},
			{TenantName: "Embed-Batch-4", QuadCurvatureQ: 1.10, LinearTariffC: 0.22, DesiredPowerW: 195.0, SLAFloorW: 170.0, SLACeilingW: 225.0},
		}
		return ADMMConvexSpec{
			ClusterName:      name,
			Preset:           p,
			Tenants:          breach,
			SharingEnvelopeW: 820.0,
			HostBreakerCapW:  900.0,
			InitialRho:       1.20,
			OverRelaxAlpha:   1.0,
			MaxIterations:    260,
			Tolerance:        1e-9,
		}
	default:
		return ADMMConvexSpec{
			ClusterName:      name,
			Preset:           "certified_admm_consensus_power_optimal",
			Tenants:          baseTenants,
			SharingEnvelopeW: 835.0,
			HostBreakerCapW:  900.0,
			InitialRho:       1.0,
			OverRelaxAlpha:   1.60,
			MaxIterations:    320,
			Tolerance:        1e-11,
		}
	}
}

// projectCappedHalfSimplex computes exact Euclidean projection onto {z >= 0 : sum_i z_i <= cap}.
func projectCappedHalfSimplex(v []float64, capVal float64) []float64 {
	n := len(v)
	z := make([]float64, n)
	if capVal <= 0 {
		return z
	}
	sumPos := 0.0
	for i, val := range v {
		if val > 0 {
			z[i] = val
			sumPos += val
		}
	}
	if sumPos <= capVal+1e-14 {
		return z
	}
	// Project v onto {z >= 0 : sum_i z_i = capVal} via Duchi et al. (2008) O(N log N) sorting.
	sorted := make([]float64, n)
	copy(sorted, v)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] > sorted[j] })

	cum := 0.0
	rhoIdx := 0
	for j := 0; j < n; j++ {
		cum += sorted[j]
		theta := (cum - capVal) / float64(j+1)
		if sorted[j]-theta > 0 {
			rhoIdx = j + 1
		}
	}
	cumTop := 0.0
	for j := 0; j < rhoIdx; j++ {
		cumTop += sorted[j]
	}
	tau := (cumTop - capVal) / float64(max(1, rhoIdx))
	for i := 0; i < n; i++ {
		if v[i]-tau > 0 {
			z[i] = v[i] - tau
		} else {
			z[i] = 0
		}
	}
	return z
}

// SolveADMMConvex executes scaled ADMM with over-relaxation and Boyd adaptive penalty rho.
func SolveADMMConvex(spec ADMMConvexSpec) (*ADMMConvexReport, error) {
	n := len(spec.Tenants)
	if n == 0 {
		return nil, errors.New("admmconvex: at least one tenant block is required")
	}
	if spec.SharingEnvelopeW <= 0 || spec.HostBreakerCapW <= 0 {
		return nil, errors.New("admmconvex: sharing envelope and host breaker cap must be positive")
	}
	totalFloor := 0.0
	totalDesired := 0.0
	for i, tb := range spec.Tenants {
		if tb.QuadCurvatureQ <= 0 || math.IsNaN(tb.QuadCurvatureQ) {
			return nil, fmt.Errorf("admmconvex: tenant %d curvature q must be positive", i)
		}
		if tb.SLAFloorW < 0 || tb.SLACeilingW < tb.SLAFloorW {
			return nil, fmt.Errorf("admmconvex: invalid SLA box [%.2f, %.2f] on tenant %d", tb.SLAFloorW, tb.SLACeilingW, i)
		}
		totalFloor += tb.SLAFloorW
		totalDesired += tb.DesiredPowerW
	}

	rho := spec.InitialRho
	if rho <= 0 {
		rho = 1.0
	}
	alpha := spec.OverRelaxAlpha
	if alpha <= 0 || alpha > 1.95 {
		alpha = 1.5
	}
	maxIter := spec.MaxIterations
	if maxIter <= 0 {
		maxIter = 300
	}
	tol := spec.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}

	slaterFeasible := totalFloor <= spec.SharingEnvelopeW+1e-9

	x := make([]float64, n)
	z := make([]float64, n)
	zPrev := make([]float64, n)
	u := make([]float64, n)
	wIn := make([]float64, n)

	for i, tb := range spec.Tenants {
		z[i] = math.Max(tb.SLAFloorW, math.Min(tb.SLACeilingW, tb.DesiredPowerW))
	}
	z = projectCappedHalfSimplex(z, spec.SharingEnvelopeW)

	const muAdapt = 10.0
	const tauIncr = 2.0

	itersRun := 0
	rhoAdapts := 0
	primalRes := math.Inf(1)
	dualRes := math.Inf(1)

	for k := 1; k <= maxIter; k++ {
		itersRun = k
		copy(zPrev, z)

		// 1. Separable strongly-convex box-constrained x-update
		for i, tb := range spec.Tenants {
			unconstrained := (tb.QuadCurvatureQ*tb.DesiredPowerW - tb.LinearTariffC + rho*(z[i]-u[i])) / (tb.QuadCurvatureQ + rho)
			if unconstrained < tb.SLAFloorW {
				x[i] = tb.SLAFloorW
			} else if unconstrained > tb.SLACeilingW {
				x[i] = tb.SLACeilingW
			} else {
				x[i] = unconstrained
			}
			xHat := alpha*x[i] + (1.0-alpha)*z[i]
			wIn[i] = xHat + u[i]
		}

		// 2. Coupled Euclidean projection onto {z >= 0 : sum_i z_i <= SharingEnvelopeW}
		z = projectCappedHalfSimplex(wIn, spec.SharingEnvelopeW)

		// 3. Scaled dual ascent & residual norms
		rSq := 0.0
		sSq := 0.0
		for i := 0; i < n; i++ {
			xHat := alpha*x[i] + (1.0-alpha)*zPrev[i]
			u[i] += xHat - z[i]
			ri := x[i] - z[i]
			si := -rho * (z[i] - zPrev[i])
			rSq += ri * ri
			sSq += si * si
		}
		primalRes = math.Sqrt(rSq)
		dualRes = math.Sqrt(sSq)

		if slaterFeasible && primalRes <= tol && dualRes <= tol && k >= 6 {
			break
		}

		// Boyd §3.4.1 adaptive penalty scaling during initial phase, then fixed rho for KKT polish.
		if slaterFeasible && k <= maxIter/2 {
			if primalRes > muAdapt*dualRes && rho < 1e5 {
				rho *= tauIncr
				for i := range u {
					u[i] /= tauIncr
				}
				rhoAdapts++
			} else if dualRes > muAdapt*primalRes && rho > 1e-4 {
				rho /= tauIncr
				for i := range u {
					u[i] *= tauIncr
				}
				rhoAdapts++
			}
		}
	}

	objCost := 0.0
	totalZ := 0.0
	maxLambda := 0.0
	kktRes := 0.0
	allocs := make([]TenantAllocation, n)

	for i, tb := range spec.Tenants {
		diff := x[i] - tb.DesiredPowerW
		objCost += 0.5*tb.QuadCurvatureQ*diff*diff + tb.LinearTariffC*x[i]
		totalZ += z[i]
		lam := rho * u[i]
		if math.Abs(lam) > maxLambda {
			maxLambda = math.Abs(lam)
		}
		// Box variational KKT residual: || x_i - Proj_{[l_i, u_i]}(x_i - (grad_i + lam)) ||
		gradPlusLam := tb.QuadCurvatureQ*diff + tb.LinearTariffC + lam
		projStep := math.Max(tb.SLAFloorW, math.Min(tb.SLACeilingW, x[i]-gradPlusLam))
		viErr := math.Abs(x[i] - projStep)
		if viErr > kktRes {
			kktRes = viErr
		}
		barPct := clampInt(int(math.Round((x[i]/math.Max(1.0, tb.SLACeilingW))*100.0)), 0, 100)
		allocs[i] = TenantAllocation{
			TenantName:        tb.TenantName,
			PrimalPowerW:      round4(x[i]),
			ConsensusPowerW:   round4(z[i]),
			DesiredPowerW:     round4(tb.DesiredPowerW),
			SLAFloorW:         round4(tb.SLAFloorW),
			SLACeilingW:       round4(tb.SLACeilingW),
			DualPriceLambda:   round4(lam),
			ConsensusGapW:     round6(math.Abs(x[i] - z[i])),
			ClampedUtilBarPct: barPct,
		}
	}

	effectivePower := math.Max(totalZ, totalFloor)
	if slaterFeasible {
		effectivePower = totalZ
	}
	breakerUtilPct := (effectivePower / spec.HostBreakerCapW) * 100.0
	ringPct := clampInt(int(math.Round(breakerUtilPct)), 0, 100)

	residualsOK := slaterFeasible && primalRes <= 1e-6 && dualRes <= 1e-6
	kktOK := slaterFeasible && kktRes <= 1e-5

	verdict := "CERTIFIED_ADMM_CONSENSUS_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("ADMM converged in %d iterations (rho=%.2f, ||r||_2=%.2e, ||s||_2=%.2e): consensus power %.1fW / %.1fW breaker (%.1f%%).",
		itersRun, rho, primalRes, dualRes, totalZ, spec.HostBreakerCapW, breakerUtilPct)

	if !slaterFeasible || !residualsOK || effectivePower > spec.HostBreakerCapW+1e-6 {
		verdict = "VIOLATED_ADMM_CONSENSUS_INFEASIBLE"
		gateSafe = false
		score = 18
		diag = fmt.Sprintf("ADMM infeasibility certificate: mandatory SLA floors %.1fW exceed sharing envelope %.1fW (||x - z||_2=%.2fW).",
			totalFloor, spec.SharingEnvelopeW, primalRes)
	} else if breakerUtilPct >= 85.0 || maxLambda >= 15.0 {
		verdict = "WARN_ADMM_PENALTY_NEAR_THERMAL_CAP"
		gateSafe = true
		score = 83
		diag = fmt.Sprintf("ADMM consensus optimal near thermal ceiling: %.1fW / %.1fW breaker (%.1f%%), shadow price lambda*=%.2f after %d adaptive rho updates.",
			totalZ, spec.HostBreakerCapW, breakerUtilPct, maxLambda, rhoAdapts)
	}

	cname := strings.TrimSpace(spec.ClusterName)
	if cname == "" {
		cname = "admm-gpu-power-consensus-v42"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	digestPayload := fmt.Sprintf("admmconvex|%s|%s|%d|%.6f|%.6f|%.3e|%.3e|%s",
		cname, preset, itersRun, totalZ, objCost, primalRes, dualRes, verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &ADMMConvexReport{
		PlanID:                  "adm_" + digestHex[:12],
		ClusterName:             cname,
		Preset:                  preset,
		TenantsCount:            n,
		IterationsRun:           itersRun,
		FinalPenaltyRho:         round4(rho),
		RhoAdaptationsCount:     rhoAdapts,
		PrimalObjectiveCost:     round4(objCost),
		TotalConsensusPowerW:    round4(totalZ),
		TotalDesiredPowerW:      round4(totalDesired),
		TotalSLAFloorW:          round4(totalFloor),
		SharingEnvelopeW:        round4(spec.SharingEnvelopeW),
		HostBreakerCapW:         round4(spec.HostBreakerCapW),
		PrimalResidualNorm:      primalRes,
		DualResidualNorm:        dualRes,
		MaxDualShadowLambda:     round4(maxLambda),
		KKTStationarityResidual: kktRes,
		BreakerUtilizationPct:   round4(breakerUtilPct),
		ClampedBreakerRingPct:   ringPct,
		SlaterFeasibleVerified:  slaterFeasible,
		ResidualsConvergedOK:    residualsOK,
		KKTVariationalVerified:  kktOK,
		AssuranceScorePct:       score,
		Diagnostic:              diag,
		TenantAllocations:       allocs,
		Verdict:                 verdict,
		GateSafe:                gateSafe,
		ProofDigestSHA256:       digestHex,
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
