// Package cbf implements Zeroing Control Barrier Functions (ZCBF) and Control Lyapunov
// Functions coupled via an exact KKT Active-Set Quadratic Program (CBF-CLF-QP)
// for real-time minimally invasive safety filtering over control-affine host dynamics.
package cbf

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
)

// LinearConstraint represents a0*u1 + a1*u2 + a2*delta <= b.
type LinearConstraint struct {
	Name string
	A    [3]float64
	B    float64
}

// QPSolution holds the exact KKT-verified solution to a 3-variable strictly convex CBF-CLF-QP.
type QPSolution struct {
	U1                 float64
	U2                 float64
	Delta              float64
	Objective          float64
	Feasible           bool
	KKTOptimalVerified bool
	StationarityNorm   float64
	ActiveConstraints  []string
}

// solveLinearN solves M * x = rhs via Gaussian elimination with partial pivoting.
func solveLinearN(M [][]float64, rhs []float64) ([]float64, bool) {
	n := len(rhs)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i][:n], M[i])
		aug[i][n] = rhs[i]
	}
	for col := 0; col < n; col++ {
		piv := col
		maxAbs := math.Abs(aug[col][col])
		for r := col + 1; r < n; r++ {
			if v := math.Abs(aug[r][col]); v > maxAbs {
				maxAbs = v
				piv = r
			}
		}
		if maxAbs < 1e-11 {
			return nil, false
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		diag := aug[col][col]
		for r := col + 1; r < n; r++ {
			f := aug[r][col] / diag
			for c := col; c <= n; c++ {
				aug[r][c] -= f * aug[col][c]
			}
		}
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := aug[i][n]
		for c := i + 1; c < n; c++ {
			s -= aug[i][c] * x[c]
		}
		x[i] = s / aug[i][i]
	}
	return x, true
}

// SolveCBFCLFQP solves:
//   min_{u1, u2, delta} 0.5*(u1 - u1Nom)^2 + 0.5*(u2 - u2Nom)^2 + 0.5*pSlack*delta^2
//   subject to A_i * [u1, u2, delta]^T <= b_i  for all i
// via exact combinatorial KKT active-set enumeration with primal/dual/stationarity verification.
func SolveCBFCLFQP(u1Nom, u2Nom, pSlack float64, constraints []LinearConstraint) QPSolution {
	if pSlack <= 0 {
		pSlack = 25.0
	}
	H := [3]float64{1.0, 1.0, pSlack}
	target := [3]float64{u1Nom, u2Nom, 0.0}

	evalObj := func(z [3]float64) float64 {
		d0 := z[0] - u1Nom
		d1 := z[1] - u2Nom
		return 0.5*(d0*d0+d1*d1) + 0.5*pSlack*z[2]*z[2]
	}
	isPrimalFeasible := func(z [3]float64) bool {
		for _, c := range constraints {
			lhs := c.A[0]*z[0] + c.A[1]*z[1] + c.A[2]*z[2]
			if lhs > c.B+1e-7 {
				return false
			}
		}
		return true
	}

	bestObj := math.Inf(1)
	var bestSol QPSolution

	tryWorkingSet := func(ws []int) {
		k := len(ws)
		dim := 3 + k
		K := make([][]float64, dim)
		for i := range K {
			K[i] = make([]float64, dim)
		}
		rhs := make([]float64, dim)
		for j := 0; j < 3; j++ {
			K[j][j] = H[j]
			rhs[j] = H[j] * target[j]
		}
		for idx, ci := range ws {
			c := constraints[ci]
			for j := 0; j < 3; j++ {
				K[j][3+idx] = c.A[j]
				K[3+idx][j] = c.A[j]
			}
			rhs[3+idx] = c.B
		}
		sol, ok := solveLinearN(K, rhs)
		if !ok {
			return
		}
		z := [3]float64{sol[0], sol[1], sol[2]}
		if !isPrimalFeasible(z) {
			return
		}
		for idx := 0; idx < k; idx++ {
			if sol[3+idx] < -1e-7 {
				return
			}
		}
		// Compute KKT stationarity residual || H*(z - target) + A_W^T lambda ||_2
		var grad [3]float64
		for j := 0; j < 3; j++ {
			grad[j] = H[j] * (z[j] - target[j])
		}
		for idx, ci := range ws {
			lam := math.Max(0, sol[3+idx])
			for j := 0; j < 3; j++ {
				grad[j] += constraints[ci].A[j] * lam
			}
		}
		statNorm := math.Sqrt(grad[0]*grad[0] + grad[1]*grad[1] + grad[2]*grad[2])
		obj := evalObj(z)
		if obj < bestObj {
			bestObj = obj
			names := make([]string, 0, k)
			for idx, ci := range ws {
				if sol[3+idx] > 1e-6 {
					names = append(names, constraints[ci].Name)
				}
			}
			bestSol = QPSolution{
				U1:                 z[0],
				U2:                 z[1],
				Delta:              z[2],
				Objective:          obj,
				Feasible:           true,
				KKTOptimalVerified: statNorm < 1e-6,
				StationarityNorm:   statNorm,
				ActiveConstraints:  names,
			}
		}
	}

	m := len(constraints)
	tryWorkingSet(nil)
	for i := 0; i < m; i++ {
		tryWorkingSet([]int{i})
		for j := i + 1; j < m; j++ {
			tryWorkingSet([]int{i, j})
			for l := j + 1; l < m; l++ {
				tryWorkingSet([]int{i, j, l})
			}
		}
	}
	return bestSol
}

// BarrierMarginItem summarizes one Zeroing Control Barrier Function h_k(x) >= 0 and its Lie derivative condition.
type BarrierMarginItem struct {
	BarrierName     string  `json:"barrier_name"`
	Formula         string  `json:"formula"`
	BarrierValueH   float64 `json:"barrier_value_h"`
	NominalRateLHS  float64 `json:"nominal_rate_lhs"`  // L_f h + L_g h u_nom + alpha * h (unsafe if < 0!)
	FilteredRateLHS float64 `json:"filtered_rate_lhs"` // L_f h + L_g h u*    + alpha * h (>= 0 when safe!)
	ForwardSafe     bool    `json:"forward_safe"`
}

// HostCBFSafetySpec configures real-time CBF-CLF-QP actuation filtering over (CPU, Memory, IOPS) state.
type HostCBFSafetySpec struct {
	FilterName          string  `json:"filter_name"`
	Preset              string  `json:"preset"` // "nominal_interior_pass_through", "boundary_oom_minimally_invasive_clamp", "infeasible_conflicting_actuation_bounds"
	ClassKAlpha         float64 `json:"class_k_alpha,omitempty"`
	NominalAdmitScale   float64 `json:"nominal_admit_scale,omitempty"`
	NominalCompactBoost float64 `json:"nominal_compact_boost,omitempty"`
}

// HostCBFSafetyReport summarizes CBF-CLF-QP projection, KKT optimality, and forward-invariance margins.
type HostCBFSafetyReport struct {
	EvaluationID          string              `json:"evaluation_id"`
	FilterName            string              `json:"filter_name"`
	Preset                string              `json:"preset"`
	ObservedCPUPct        float64             `json:"observed_cpu_pct"`
	ObservedMemPct        float64             `json:"observed_mem_pct"`
	ObservedIOPSPct       float64             `json:"observed_iops_pct"`
	ClassKAlpha           float64             `json:"class_k_alpha"`
	NominalAdmitU1        float64             `json:"nominal_admit_u1"`
	NominalCompactU2      float64             `json:"nominal_compact_u2"`
	SafeFilteredAdmitU1   float64             `json:"safe_filtered_admit_u1"`
	SafeFilteredCompactU2 float64             `json:"safe_filtered_compact_u2"`
	CLFRelaxationSlack    float64             `json:"clf_relaxation_slack"`
	InterventionL2Norm    float64             `json:"intervention_l2_norm"`
	SafetyMarginPct       int                 `json:"safety_margin_pct"`
	QPFeasible            bool                `json:"qp_feasible"`
	KKTOptimalVerified    bool                `json:"kkt_optimal_verified"`
	ForwardInvariantSafe  bool                `json:"forward_invariant_safe"`
	ActiveBarriers        []string            `json:"active_barriers,omitempty"`
	Barriers              []BarrierMarginItem `json:"barriers"`
	Verdict               string              `json:"verdict"` // "SAFE_NOMINAL_UNMODIFIED", "SAFE_CBF_CLAMPED_INVARIANT", "INFEASIBLE_EMERGENCY_SHED"
	GateAllowed           bool                `json:"gate_allowed"`
	ProofDigestSHA256     string              `json:"proof_digest_sha256"`
}

// EvaluateHostCBFSafetyFilter evaluates a 3-barrier CBF-CLF-QP over control-affine host state x = (cpu, mem, io):
//   dx_cpu/dt = -0.25*(x_cpu - 30) + 28*u_admit + 12*u_compact
//   dx_mem/dt = -0.12*(x_mem - 35) + 24*u_admit - 18*u_compact   (GC/compaction u_compact frees RAM at CPU/IO cost!)
//   dx_io/dt  = -0.30*(x_io  - 20) + 14*u_admit + 22*u_compact
func EvaluateHostCBFSafetyFilter(spec HostCBFSafetySpec) (*HostCBFSafetyReport, error) {
	name := strings.TrimSpace(spec.FilterName)
	if name == "" {
		name = "host-oom-cpu-cbf-qp-v26"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "boundary_oom_minimally_invasive_clamp"
	}

	alpha := spec.ClassKAlpha
	if alpha <= 0 {
		alpha = 0.85
	}

	const (
		cpuCeil = 92.0
		memCeil = 90.0
		ioCeil  = 115.0 // Coupled ceiling: x_io + 0.35 * x_cpu <= 115
	)

	var xCPU, xMem, xIO float64
	var u1Nom, u2Nom float64
	u1Min, u1Max := -1.5, 2.0
	u2Min, u2Max := 0.0, 1.5

	switch preset {
	case "nominal_interior_pass_through":
		xCPU, xMem, xIO = 44.0, 51.0, 32.0
		u1Nom, u2Nom = 0.85, 0.15
	case "boundary_oom_minimally_invasive_clamp":
		// Memory is dangerously close to 90% ceiling (87.8%) while aggressive nominal controller demands u1=1.45!
		// Notice CBF-QP simultaneously throttles admission u1* AND boosts memory compaction u2* just enough
		// to keep dh_mem/dt + alpha*h_mem = 0 without violating CPU or coupled IOPS barriers!
		xCPU, xMem, xIO = 62.0, 87.8, 48.0
		u1Nom, u2Nom = 1.45, 0.10
	case "infeasible_conflicting_actuation_bounds":
		// Host already severely overloaded near all ceilings while minimum floor u1Min=1.60 prevents admission backoff!
		xCPU, xMem, xIO = 91.5, 89.6, 82.8
		u1Nom, u2Nom = 1.80, 0.50
		u1Min = 1.60
	default:
		return nil, fmt.Errorf("unknown cbf preset %q", preset)
	}

	if spec.NominalAdmitScale != 0 {
		u1Nom = spec.NominalAdmitScale
	}
	if spec.NominalCompactBoost != 0 {
		u2Nom = spec.NominalCompactBoost
	}

	// Drift vector f(x)
	fCPU := -0.25 * (xCPU - 30.0)
	fMem := -0.12 * (xMem - 35.0)
	fIO := -0.30 * (xIO - 20.0)

	// Barrier 1: h_mem(x) = memCeil - xMem >= 0
	//   L_f h1 = -fMem ; L_g h1 = [-24, +18]
	//   Condition: -fMem - 24*u1 + 18*u2 + alpha*h1 >= 0  <=>  24*u1 - 18*u2 <= -fMem + alpha*h1
	hMem := memCeil - xMem
	bMem := -fMem + alpha*hMem

	// Barrier 2: h_cpu(x) = cpuCeil - xCPU >= 0
	//   L_f h2 = -fCPU ; L_g h2 = [-28, -12]
	//   Condition: 28*u1 + 12*u2 <= -fCPU + alpha*hCPU
	hCPU := cpuCeil - xCPU
	bCPU := -fCPU + alpha*hCPU

	// Barrier 3 (Coupled IOPS + DMA): h_io(x) = ioCeil - (xIO + 0.35*xCPU) >= 0
	//   L_f h3 = -(fIO + 0.35*fCPU) ; L_g h3 = [-(14 + 0.35*28), -(22 + 0.35*12)] = [-23.8, -26.2]
	hIO := ioCeil - (xIO + 0.35*xCPU)
	lfIO := -(fIO + 0.35*fCPU)
	bIO := lfIO + alpha*hIO

	// Soft Control Lyapunov Function V(x) = 0.5*(u_target_throughput): encourage u1 >= 0.8 via -u1 - delta <= -0.8
	constraints := []LinearConstraint{
		{Name: "cbf_mem_headroom", A: [3]float64{24.0, -18.0, 0}, B: bMem},
		{Name: "cbf_cpu_saturation", A: [3]float64{28.0, 12.0, 0}, B: bCPU},
		{Name: "cbf_coupled_nvme_dma", A: [3]float64{23.8, 26.2, 0}, B: bIO},
		{Name: "clf_throughput_goal", A: [3]float64{-1.0, 0, -1.0}, B: -0.80},
		{Name: "box_u1_max", A: [3]float64{1, 0, 0}, B: u1Max},
		{Name: "box_u1_min", A: [3]float64{-1, 0, 0}, B: -u1Min},
		{Name: "box_u2_max", A: [3]float64{0, 1, 0}, B: u2Max},
		{Name: "box_u2_min", A: [3]float64{0, -1, 0}, B: -u2Min},
	}

	sol := SolveCBFCLFQP(u1Nom, u2Nom, 20.0, constraints)

	u1Star, u2Star := sol.U1, sol.U2
	if !sol.Feasible {
		// Emergency fallback shed when actuation bounds conflict
		u1Star, u2Star = -1.0, 1.0
	}

	evalBarrier := func(bName, formula string, hVal, a1, a2, rhs float64) BarrierMarginItem {
		// Notice condition is: rhs - (a1*u1 + a2*u2) >= 0
		nomLHS := rhs - (a1*u1Nom + a2*u2Nom)
		filtLHS := rhs - (a1*u1Star + a2*u2Star)
		return BarrierMarginItem{
			BarrierName:     bName,
			Formula:         formula,
			BarrierValueH:   roundCBF(hVal, 3),
			NominalRateLHS:  roundCBF(nomLHS, 3),
			FilteredRateLHS: roundCBF(filtLHS, 3),
			ForwardSafe:     hVal >= -1e-6 && filtLHS >= -1e-5,
		}
	}

	barriers := []BarrierMarginItem{
		evalBarrier("Memory OOM Barrier h_mem", "90.0 - x_mem >= 0", hMem, 24.0, -18.0, bMem),
		evalBarrier("CPU Watchdog Barrier h_cpu", "92.0 - x_cpu >= 0", hCPU, 28.0, 12.0, bCPU),
		evalBarrier("Coupled NVMe+DMA Barrier h_io", "115.0 - (x_io + 0.35·x_cpu) >= 0", hIO, 23.8, 26.2, bIO),
	}

	allForwardSafe := sol.Feasible
	for _, bm := range barriers {
		if !bm.ForwardSafe {
			allForwardSafe = false
		}
	}

	du1 := u1Star - u1Nom
	du2 := u2Star - u2Nom
	intervention := math.Sqrt(du1*du1 + du2*du2)

	verdict := "SAFE_NOMINAL_UNMODIFIED"
	gateAllowed := true
	marginPct := clampIntCBF(int((math.Min(hMem, math.Min(hCPU, hIO))/35.0)*100.0), 8, 100)

	if !sol.Feasible {
		verdict = "INFEASIBLE_EMERGENCY_SHED"
		gateAllowed = false
		marginPct = 5
	} else if intervention > 1e-3 {
		verdict = "SAFE_CBF_CLAMPED_INVARIANT"
		// Minimally invasive clamp rescued the host! Keep marginPct proportional to active barrier clearance
		marginPct = clampIntCBF(68+int(math.Min(hMem, hCPU)*3.0), 65, 96)
	}

	digestIn := fmt.Sprintf("%s|%s|%.4f|%.4f|%.4f|%v|%s",
		name, preset, u1Star, u2Star, intervention, sol.KKTOptimalVerified, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &HostCBFSafetyReport{
		EvaluationID:          "cbf_" + digestHex[:12],
		FilterName:            name,
		Preset:                preset,
		ObservedCPUPct:        xCPU,
		ObservedMemPct:        xMem,
		ObservedIOPSPct:       xIO,
		ClassKAlpha:           roundCBF(alpha, 3),
		NominalAdmitU1:        roundCBF(u1Nom, 4),
		NominalCompactU2:      roundCBF(u2Nom, 4),
		SafeFilteredAdmitU1:   roundCBF(u1Star, 4),
		SafeFilteredCompactU2: roundCBF(u2Star, 4),
		CLFRelaxationSlack:    roundCBF(sol.Delta, 4),
		InterventionL2Norm:    roundCBF(intervention, 4),
		SafetyMarginPct:       marginPct,
		QPFeasible:            sol.Feasible,
		KKTOptimalVerified:    sol.KKTOptimalVerified,
		ForwardInvariantSafe:  allForwardSafe,
		ActiveBarriers:        sol.ActiveConstraints,
		Barriers:              barriers,
		Verdict:               verdict,
		GateAllowed:           gateAllowed,
		ProofDigestSHA256:     digestHex,
	}, nil
}

func roundCBF(v float64, dec int) float64 {
	p := math.Pow(10, float64(dec))
	return math.Round(v*p) / p
}

func clampIntCBF(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
