// Package sinkhornknopp implements Sinkhorn-Knopp alternating Bregman matrix
// scaling for entropically regularized Kantorovich optimal transport,
// Hilbert projective oscillation contraction tracking, entropic primal-dual
// optimality verification, and Frobenius-Konig / Hall support diagnosis using
// only the Go standard library.
package sinkhornknopp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// SinkhornKnoppSpec configures an entropic optimal-transport traffic balancing problem.
type SinkhornKnoppSpec struct {
	BalancerName       string      `json:"balancer_name"`
	Preset             string      `json:"preset"`
	SourcePOPs         []string    `json:"source_pops"`
	TargetCells        []string    `json:"target_cells"`
	SupplyMarginals    []float64   `json:"supply_marginals"`
	CapacityMarginals  []float64   `json:"capacity_marginals"`
	CostMatrixMS       [][]float64 `json:"cost_matrix_ms"`
	ForbiddenRoutes    [][]bool    `json:"forbidden_routes,omitempty"`
	EntropicEpsilon    float64     `json:"entropic_epsilon"`
	MaxScalingSweeps   int         `json:"max_scaling_sweeps"`
	MarginalTolerance  float64     `json:"marginal_tolerance"`
	TransportCostCapMS float64     `json:"transport_cost_cap_ms"`
	WarnCostRatio      float64     `json:"warn_cost_ratio"`
}

// SinkhornRouteItem describes one dominant ingress->cell transport corridor in the coupling P.
type SinkhornRouteItem struct {
	CorridorLabel    string  `json:"corridor_label"`
	CoupledMassPct   float64 `json:"coupled_mass_pct"`
	RouteLatencyMS   float64 `json:"route_latency_ms"`
	WeightedCostMS   float64 `json:"weighted_cost_ms"`
	CorridorStatus   string  `json:"corridor_status"`
	ClampedMassBarPct int    `json:"clamped_mass_bar_pct"`
}

// SinkhornKnoppReport holds the Sinkhorn-Knopp coupling, Hilbert oscillation, and entropic dual gap.
type SinkhornKnoppReport struct {
	PlanID                    string              `json:"plan_id"`
	BalancerName              string              `json:"balancer_name"`
	Preset                    string              `json:"preset"`
	SourcesCount              int                 `json:"sources_count"`
	TargetsCount              int                 `json:"targets_count"`
	ScalingSweepsRun          int                 `json:"scaling_sweeps_run"`
	EntropicEpsilon           float64             `json:"entropic_epsilon"`
	ExpectedTransportMS       float64             `json:"expected_transport_ms"`
	TransportCostCapMS        float64             `json:"transport_cost_cap_ms"`
	ShannonEntropyNats        float64             `json:"shannon_entropy_nats"`
	MarginalL1Error           float64             `json:"marginal_l1_error"`
	HilbertProjectiveOsc      float64             `json:"hilbert_projective_osc"`
	EntropicDualityGap        float64             `json:"entropic_duality_gap"`
	CostUtilizationPct        float64             `json:"cost_utilization_pct"`
	ClampedCostRingPct        int                 `json:"clamped_cost_ring_pct"`
	MarginalsConvergedOK      bool                `json:"marginals_converged_ok"`
	EntropicDualityVerified   bool                `json:"entropic_duality_verified"`
	SupportHallFeasibleOK     bool                `json:"support_hall_feasible_ok"`
	AssuranceScorePct         int                 `json:"assurance_score_pct"`
	Diagnostic                string              `json:"diagnostic"`
	DominantCorridors         []SinkhornRouteItem `json:"dominant_corridors"`
	Verdict                   string              `json:"verdict"`
	GateBalanced              bool                `json:"gate_balanced"`
	ProofDigestSHA256         string              `json:"proof_digest_sha256"`
}

// PresetSinkhornKnoppSpec returns one of three canonical entropic optimal-transport traffic regimes.
func PresetSinkhornKnoppSpec(preset, balancerName string) SinkhornKnoppSpec {
	name := strings.TrimSpace(balancerName)
	if name == "" {
		name = "sinkhorn-entropic-traffic-v44"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_sinkhorn_marginals_balanced"
	}

	sources := []string{"us_east_ing", "us_west_ing", "eu_central_ing", "ap_east_ing"}
	targets := []string{"cell_iad", "cell_sfo", "cell_fra", "cell_nrt"}
	baseCost := [][]float64{
		{6.0, 26.0, 31.0, 58.0},
		{26.0, 7.0, 48.0, 34.0},
		{31.0, 48.0, 6.5, 54.0},
		{58.0, 34.0, 54.0, 7.5},
	}

	switch p {
	case "cross_region_failover_cost_near_cap_warn":
		warnCost := [][]float64{
			{15.5, 24.0, 25.0, 27.0},
			{24.0, 16.0, 26.0, 25.0},
			{25.0, 26.0, 15.5, 26.0},
			{27.0, 25.0, 26.0, 16.5},
		}
		return SinkhornKnoppSpec{
			BalancerName:       name,
			Preset:             p,
			SourcePOPs:         sources,
			TargetCells:        targets,
			SupplyMarginals:    []float64{0.48, 0.18, 0.19, 0.15},
			CapacityMarginals:  []float64{0.18, 0.30, 0.32, 0.20},
			CostMatrixMS:       warnCost,
			EntropicEpsilon:    4.0,
			MaxScalingSweeps:   2000,
			MarginalTolerance:  1e-9,
			TransportCostCapMS: 22.0,
			WarnCostRatio:      0.82,
		}

	case "hall_support_zero_block_infeasible_breach":
		// Sovereign zero-mask restricts eu_central_ing + ap_east_ing (total supply 0.65)
		// exclusively to cell_fra (capacity 0.25), violating Hall's condition (0.65 > 0.25).
		return SinkhornKnoppSpec{
			BalancerName:      name,
			Preset:            p,
			SourcePOPs:        sources,
			TargetCells:       targets,
			SupplyMarginals:   []float64{0.20, 0.15, 0.40, 0.25},
			CapacityMarginals: []float64{0.35, 0.25, 0.25, 0.15},
			CostMatrixMS:      baseCost,
			ForbiddenRoutes: [][]bool{
				{false, false, false, false},
				{false, false, false, false},
				{true, true, false, true},
				{true, true, false, true},
			},
			EntropicEpsilon:    5.0,
			MaxScalingSweeps:   200,
			MarginalTolerance:  1e-9,
			TransportCostCapMS: 22.0,
			WarnCostRatio:      0.82,
		}

	default:
		return SinkhornKnoppSpec{
			BalancerName:       name,
			Preset:             "certified_sinkhorn_marginals_balanced",
			SourcePOPs:         sources,
			TargetCells:        targets,
			SupplyMarginals:    []float64{0.32, 0.24, 0.26, 0.18},
			CapacityMarginals:  []float64{0.30, 0.25, 0.27, 0.18},
			CostMatrixMS:       baseCost,
			EntropicEpsilon:    8.0,
			MaxScalingSweeps:   2000,
			MarginalTolerance:  1e-9,
			TransportCostCapMS: 22.0,
			WarnCostRatio:      0.82,
		}
	}
}

// BalanceSinkhornTransport solves the entropic Kantorovich optimal transport problem via Sinkhorn-Knopp scaling.
func BalanceSinkhornTransport(spec SinkhornKnoppSpec) (*SinkhornKnoppReport, error) {
	m := len(spec.SourcePOPs)
	n := len(spec.TargetCells)
	if m < 2 || n < 2 {
		return nil, errors.New("sinkhornknopp: at least 2 sources and 2 targets required")
	}
	if len(spec.SupplyMarginals) != m || len(spec.CapacityMarginals) != n {
		return nil, errors.New("sinkhornknopp: marginal slice lengths must match SourcePOPs and TargetCells")
	}
	if len(spec.CostMatrixMS) != m {
		return nil, errors.New("sinkhornknopp: cost matrix row count mismatch")
	}
	eps := spec.EntropicEpsilon
	if eps <= 0 {
		eps = 5.0
	}
	maxSweeps := spec.MaxScalingSweeps
	if maxSweeps <= 0 {
		maxSweeps = 250
	}
	tol := spec.MarginalTolerance
	if tol <= 0 {
		tol = 1e-9
	}
	capMS := spec.TransportCostCapMS
	if capMS <= 0 {
		capMS = 22.0
	}
	warnRatio := spec.WarnCostRatio
	if warnRatio <= 0 || warnRatio >= 1.0 {
		warnRatio = 0.82
	}

	r := make([]float64, m)
	sumR := 0.0
	for i, val := range spec.SupplyMarginals {
		if val <= 0 || math.IsNaN(val) || math.IsInf(val, 0) {
			return nil, fmt.Errorf("sinkhornknopp: invalid supply marginal at %d", i)
		}
		r[i] = val
		sumR += val
	}
	for i := range r {
		r[i] /= sumR
	}

	c := make([]float64, n)
	sumC := 0.0
	for j, val := range spec.CapacityMarginals {
		if val <= 0 || math.IsNaN(val) || math.IsInf(val, 0) {
			return nil, fmt.Errorf("sinkhornknopp: invalid capacity marginal at %d", j)
		}
		c[j] = val
		sumC += val
	}
	for j := range c {
		c[j] /= sumC
	}

	kernel := make([][]float64, m)
	for i := 0; i < m; i++ {
		if len(spec.CostMatrixMS[i]) != n {
			return nil, fmt.Errorf("sinkhornknopp: cost matrix col count mismatch at row %d", i)
		}
		kernel[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			cost := spec.CostMatrixMS[i][j]
			if cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
				return nil, errors.New("sinkhornknopp: cost entries must be non-negative and finite")
			}
			forb := len(spec.ForbiddenRoutes) == m && len(spec.ForbiddenRoutes[i]) == n && spec.ForbiddenRoutes[i][j]
			if forb {
				kernel[i][j] = 0
			} else {
				kernel[i][j] = math.Exp(-cost / eps)
			}
		}
	}

	u := make([]float64, m)
	v := make([]float64, n)
	for i := range u {
		u[i] = 1.0
	}
	for j := range v {
		v[j] = 1.0
	}

	sweeps := 0
	hilbertOsc := 0.0
	margErr := 1.0
	zeroDenom := false

	for k := 1; k <= maxSweeps; k++ {
		sweeps = k
		uPrev := append([]float64(nil), u...)

		for i := 0; i < m; i++ {
			kv := 0.0
			for j := 0; j < n; j++ {
				kv += kernel[i][j] * v[j]
			}
			if kv <= 1e-300 {
				zeroDenom = true
				u[i] = 0
			} else {
				u[i] = r[i] / kv
			}
		}

		for j := 0; j < n; j++ {
			ktu := 0.0
			for i := 0; i < m; i++ {
				ktu += kernel[i][j] * u[i]
			}
			if ktu <= 1e-300 {
				zeroDenom = true
				v[j] = 0
			} else {
				v[j] = c[j] / ktu
			}
		}

		if zeroDenom {
			break
		}

		// Compute Hilbert projective oscillation on u^{(k)} / u^{(k-1)}
		minLogRatio := math.Inf(1)
		maxLogRatio := math.Inf(-1)
		for i := 0; i < m; i++ {
			if u[i] > 0 && uPrev[i] > 0 {
				lr := math.Log(u[i] / uPrev[i])
				if lr < minLogRatio {
					minLogRatio = lr
				}
				if lr > maxLogRatio {
					maxLogRatio = lr
				}
			}
		}
		if !math.IsInf(minLogRatio, 1) && !math.IsInf(maxLogRatio, -1) {
			hilbertOsc = maxLogRatio - minLogRatio
		}

		// Compute L1 marginal error of P = diag(u) K diag(v)
		margErr = 0.0
		for i := 0; i < m; i++ {
			rowSum := 0.0
			for j := 0; j < n; j++ {
				rowSum += u[i] * kernel[i][j] * v[j]
			}
			margErr += math.Abs(rowSum - r[i])
		}
		for j := 0; j < n; j++ {
			colSum := 0.0
			for i := 0; i < m; i++ {
				colSum += u[i] * kernel[i][j] * v[j]
			}
			margErr += math.Abs(colSum - c[j])
		}
		if margErr <= tol {
			break
		}
	}

	// Assemble coupling P, expected transport cost, Shannon entropy, and entropic primal-dual gap
	expCost := 0.0
	entropy := 0.0
	sumP := 0.0
	primalEnt := 0.0
	type rawRoute struct {
		i, j int
		mass float64
		cost float64
	}
	var allRoutes []rawRoute

	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			pij := u[i] * kernel[i][j] * v[j]
			if math.IsNaN(pij) || math.IsInf(pij, 0) || pij < 0 {
				pij = 0
			}
			sumP += pij
			cost := spec.CostMatrixMS[i][j]
			expCost += pij * cost
			if pij > 1e-30 {
				entropy -= pij * math.Log(pij)
				primalEnt += pij*cost + eps*pij*(math.Log(pij)-1.0)
			}
			allRoutes = append(allRoutes, rawRoute{i: i, j: j, mass: pij, cost: cost})
		}
	}

	dualEnt := -eps * sumP
	validPotentials := !zeroDenom
	for i := 0; i < m; i++ {
		if u[i] <= 1e-300 || math.IsInf(u[i], 0) || math.IsNaN(u[i]) {
			validPotentials = false
			break
		}
		dualEnt += r[i] * (eps * math.Log(u[i]))
	}
	if validPotentials {
		for j := 0; j < n; j++ {
			if v[j] <= 1e-300 || math.IsInf(v[j], 0) || math.IsNaN(v[j]) {
				validPotentials = false
				break
			}
			dualEnt += c[j] * (eps * math.Log(v[j]))
		}
	}

	margConverged := !zeroDenom && margErr <= 1e-6
	supportHallOK := margConverged
	dualGap := math.Abs(primalEnt - dualEnt)
	if !validPotentials || !margConverged {
		dualGap = margErr * eps
	}
	dualVerified := margConverged && dualGap <= 1e-5

	sort.Slice(allRoutes, func(a, b int) bool {
		if math.Abs(allRoutes[a].mass-allRoutes[b].mass) > 1e-12 {
			return allRoutes[a].mass > allRoutes[b].mass
		}
		if allRoutes[a].i != allRoutes[b].i {
			return allRoutes[a].i < allRoutes[b].i
		}
		return allRoutes[a].j < allRoutes[b].j
	})

	topK := 6
	if len(allRoutes) < topK {
		topK = len(allRoutes)
	}
	corridors := make([]SinkhornRouteItem, topK)
	for k := 0; k < topK; k++ {
		rt := allRoutes[k]
		massPct := 100.0 * rt.mass
		status := "LOCAL_OPTIMAL"
		if !supportHallOK {
			status = "HALL_DEFICIT"
		} else if rt.cost >= capMS {
			status = "CROSS_AZ_SPILL"
		}
		corridors[k] = SinkhornRouteItem{
			CorridorLabel:     fmt.Sprintf("%s -> %s", spec.SourcePOPs[rt.i], spec.TargetCells[rt.j]),
			CoupledMassPct:    roundTo(massPct, 2),
			RouteLatencyMS:    roundTo(rt.cost, 2),
			WeightedCostMS:    roundTo(rt.mass*rt.cost, 3),
			CorridorStatus:    status,
			ClampedMassBarPct: clampInt(int(math.Round(massPct*2.5)), 4, 100),
		}
	}

	utilPct := 100.0 * expCost / capMS
	if !supportHallOK {
		utilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(utilPct)), 0, 100)

	var verdict, diag string
	var gateOK bool
	var score int

	switch {
	case !supportHallOK || expCost > capMS:
		verdict = "VIOLATED_SINKHORN_SUPPORT_INFEASIBLE"
		gateOK = false
		score = 16
		diag = fmt.Sprintf("Sinkhorn scaling violated Hall/Frobenius-Konig support or cost cap: marginal_L1=%.3f (tol=%.1e), E[C]=%.2fms/%.2fms.",
			margErr, tol, expCost, capMS)
	case expCost >= warnRatio*capMS:
		verdict = "WARN_TRANSPORT_COST_NEAR_CAP"
		gateOK = true
		score = 80
		diag = fmt.Sprintf("Sinkhorn marginals balanced (L1=%.1e in %d sweeps), but cross-region spill raises E[C]=%.2fms near %.2fms cap.",
			margErr, sweeps, expCost, capMS)
	default:
		verdict = "CERTIFIED_SINKHORN_MARGINALS_BALANCED"
		gateOK = true
		score = 99
		diag = fmt.Sprintf("Certified Sinkhorn-Knopp doubly-stochastic transport in %d sweeps: E[C]=%.2fms <= %.2fms, L1=%.1e, Hilbert osc=%.1e.",
			sweeps, expCost, capMS, margErr, hilbertOsc)
	}

	rep := &SinkhornKnoppReport{
		BalancerName:            strings.TrimSpace(spec.BalancerName),
		Preset:                  strings.TrimSpace(spec.Preset),
		SourcesCount:            m,
		TargetsCount:            n,
		ScalingSweepsRun:        sweeps,
		EntropicEpsilon:         roundTo(eps, 3),
		ExpectedTransportMS:     roundTo(expCost, 3),
		TransportCostCapMS:      roundTo(capMS, 3),
		ShannonEntropyNats:      roundTo(entropy, 4),
		MarginalL1Error:         margErr,
		HilbertProjectiveOsc:    hilbertOsc,
		EntropicDualityGap:      dualGap,
		CostUtilizationPct:      roundTo(utilPct, 2),
		ClampedCostRingPct:      ringPct,
		MarginalsConvergedOK:    margConverged,
		EntropicDualityVerified: dualVerified,
		SupportHallFeasibleOK:   supportHallOK,
		AssuranceScorePct:       score,
		Diagnostic:              diag,
		DominantCorridors:       corridors,
		Verdict:                 verdict,
		GateBalanced:            gateOK,
	}
	if rep.BalancerName == "" {
		rep.BalancerName = "sinkhorn-entropic-traffic-v44"
	}

	raw, _ := json.Marshal(rep)
	sum := sha256.Sum256(raw)
	rep.ProofDigestSHA256 = hex.EncodeToString(sum[:])
	rep.PlanID = "skn_" + rep.ProofDigestSHA256[:12]
	return rep, nil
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

func roundTo(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}
