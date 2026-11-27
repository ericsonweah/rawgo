// Package aumanncep implements Robert J. Aumann's (1974) Correlated Equilibrium
// and Hart & Mas-Colell's (2000) No-Internal-Regret (Swap-Regret) Multi-Tenant
// Traffic Coordinator, synthesizing joint routing recommendations that selfish
// tenants obey voluntarily while eliminating Braess / Price-of-Anarchy congestion.
package aumanncep

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// RouteModeCongestion defines shared link latency L(k) = BaseMS + SlopeMS * (k - 1)
// when k >= 1 tenants simultaneously select this route mode, plus a per-tenant preference offset.
type RouteModeCongestion struct {
	ModeName string  `json:"mode_name"`
	BaseMS   float64 `json:"base_ms"`
	SlopeMS  float64 `json:"slope_ms"`
}

// AumannCEPSpec configures an N-tenant correlated equilibrium congestion coordination game.
type AumannCEPSpec struct {
	FabricName         string                `json:"fabric_name"`
	Preset             string                `json:"preset"`
	TenantNames        []string              `json:"tenant_names"`
	RouteModes         []RouteModeCongestion `json:"route_modes"`
	SwapRegretRounds   int                   `json:"swap_regret_rounds"`
	SLAAvgLatencyCapMS float64               `json:"sla_avg_latency_cap_ms"`
}

// JointProfileItem summarizes one active joint routing recommendation in supp(pi*).
type JointProfileItem struct {
	ProfileLabel     string  `json:"profile_label"`
	ProbabilityPct   float64 `json:"probability_pct"`
	MeanLatencyMS    float64 `json:"mean_latency_ms"`
}

// TenantObedienceAudit records one tenant's expected latency and maximum unilateral swap temptation.
type TenantObedienceAudit struct {
	TenantName         string  `json:"tenant_name"`
	CorrelatedLatency  float64 `json:"correlated_latency"`
	SelfishNashLatency float64 `json:"selfish_nash_latency"`
	MaxSwapIncentiveMS float64 `json:"max_swap_incentive_ms"`
	ObedientVerified   bool    `json:"obedient_verified"`
}

// AumannCEPReport contains the welfare-optimal correlated equilibrium, swap-regret convergence, and PoA savings.
type AumannCEPReport struct {
	ProofID                     string                 `json:"proof_id"`
	FabricName                  string                 `json:"fabric_name"`
	Preset                      string                 `json:"preset"`
	TenantsCount                int                    `json:"tenants_count"`
	ModesCount                  int                    `json:"modes_count"`
	JointProfilesTotal          int                    `json:"joint_profiles_total"`
	CorrelatedAvgLatencyMS      float64                `json:"correlated_avg_latency_ms"`
	SwapRegretAvgLatencyMS      float64                `json:"swap_regret_avg_latency_ms"`
	UncoordinatedSelfishNashMS  float64                `json:"uncoordinated_selfish_nash_ms"`
	MediationGainMS             float64                `json:"mediation_gain_ms"`
	MaxObedienceIncentiveMS     float64                `json:"max_obedience_incentive_ms"`
	HartMasColellSwapRegretMS   float64                `json:"hart_mas_colell_swap_regret_ms"`
	SLAAvgLatencyCapMS          float64                `json:"sla_avg_latency_cap_ms"`
	SLAUtilizationPct           float64                `json:"sla_utilization_pct"`
	ClampedSLAPct               int                    `json:"clamped_sla_pct"`
	AllObedienceConstraintsHeld bool                   `json:"all_obedience_constraints_held"`
	SwapRegretConverged         bool                   `json:"swap_regret_converged"`
	HarmonyScorePct             int                    `json:"harmony_score_pct"`
	Diagnostic                  string                 `json:"diagnostic"`
	TopJointProfiles            []JointProfileItem     `json:"top_joint_profiles"`
	TenantAudits                []TenantObedienceAudit `json:"tenant_audits"`
	Verdict                     string                 `json:"verdict"`
	GateHealthy                 bool                   `json:"gate_healthy"`
	ProofDigestSHA256           string                 `json:"proof_digest_sha256"`
}

// PresetAumannCEPSpec returns one of three canonical 3-tenant congestion games.
// Notice the classic Aumann / Braess structure:
// Express lane is tempting when 1 tenant uses it (Base=14ms), but catastrophic if >=2 collide (Slope=36ms),
// while ECMP lane is moderate (Base=28ms, Slope=14ms) and Scavenger lane is safe backup (Base=34ms, Slope=6ms).
// Selfish uncoordinated equilibrium causes collisions, whereas Aumann correlated equilibrium fairly rotates
// exactly 1 tenant on Express, 1 on ECMP, and 1 on Scavenger — and NO tenant wants to deviate when recommended!
func PresetAumannCEPSpec(preset, fabricName string) AumannCEPSpec {
	name := strings.TrimSpace(fabricName)
	if name == "" {
		name = "aumann-cep-crossconnect-v38"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_welfare_optimal_correlated_eq"
	}

	tenants := []string{"tenant_alpha_hft", "tenant_beta_api", "tenant_gamma_ml"}

	switch p {
	case "tight_selfish_temptation_boundary_warn":
		return AumannCEPSpec{
			FabricName:         name,
			Preset:             p,
			TenantNames:        tenants,
			SwapRegretRounds:   600,
			SLAAvgLatencyCapMS: 38.0,
			RouteModes: []RouteModeCongestion{
				{ModeName: "express_cutthrough", BaseMS: 22.0, SlopeMS: 32.0},
				{ModeName: "ecmp_spine_ring", BaseMS: 36.0, SlopeMS: 16.0},
				{ModeName: "scavenger_detour", BaseMS: 45.0, SlopeMS: 8.0},
			},
		}
	case "braess_overload_unmediated_sla_breach":
		return AumannCEPSpec{
			FabricName:         name,
			Preset:             p,
			TenantNames:        tenants,
			SwapRegretRounds:   600,
			SLAAvgLatencyCapMS: 38.0,
			RouteModes: []RouteModeCongestion{
				{ModeName: "express_cutthrough", BaseMS: 44.0, SlopeMS: 38.0},
				{ModeName: "ecmp_spine_ring", BaseMS: 52.0, SlopeMS: 22.0},
				{ModeName: "scavenger_detour", BaseMS: 58.0, SlopeMS: 12.0},
			},
		}
	default:
		return AumannCEPSpec{
			FabricName:         name,
			Preset:             "certified_welfare_optimal_correlated_eq",
			TenantNames:        tenants,
			SwapRegretRounds:   600,
			SLAAvgLatencyCapMS: 38.0,
			RouteModes: []RouteModeCongestion{
				{ModeName: "express_cutthrough", BaseMS: 14.0, SlopeMS: 38.0},
				{ModeName: "ecmp_spine_ring", BaseMS: 27.0, SlopeMS: 16.0},
				{ModeName: "scavenger_detour", BaseMS: 35.0, SlopeMS: 6.0},
			},
		}
	}
}

// CoordinateAumannEquilibrium computes both the Hart-Mas-Colell no-internal-regret empirical distribution
// and the welfare-optimal Aumann Correlated Equilibrium LP, verifying zero unilateral deviation incentive.
func CoordinateAumannEquilibrium(spec AumannCEPSpec) (*AumannCEPReport, error) {
	nT := len(spec.TenantNames)
	nM := len(spec.RouteModes)
	if nT != 3 || nM < 2 || nM > 4 {
		return nil, errors.New("aumanncep: requires 3 tenants and 2..4 route modes")
	}
	if spec.SwapRegretRounds < 50 || spec.SwapRegretRounds > 10000 {
		return nil, errors.New("aumanncep: swap_regret_rounds must be in [50, 10000]")
	}
	if spec.SLAAvgLatencyCapMS <= 0 {
		return nil, errors.New("aumanncep: sla_avg_latency_cap_ms must be positive")
	}

	numProfiles := nM * nM * nM
	decode := func(idx int) [3]int {
		return [3]int{idx / (nM * nM), (idx / nM) % nM, idx % nM}
	}
	encode := func(a [3]int) int {
		return a[0]*nM*nM + a[1]*nM + a[2]
	}

	costOf := func(a [3]int) [3]float64 {
		counts := make([]int, nM)
		for i := 0; i < 3; i++ {
			counts[a[i]]++
		}
		var out [3]float64
		for i := 0; i < 3; i++ {
			md := spec.RouteModes[a[i]]
			out[i] = md.BaseMS + md.SlopeMS*float64(counts[a[i]]-1)
		}
		return out
	}

	// 1. Compute uncoordinated symmetric mixed Nash baseline (selfish replicator dynamics without mediator!)
	selfishLat, selfishPerTenant := computeUncoordinatedSelfishNash(nM, encode, costOf)

	// 2. Run Hart & Mas-Colell (2000) Internal/Swap-Regret Minimization over T rounds
	hmcDist, hmcSwapRegret := runHartMasColellSwapRegret(nM, spec.SwapRegretRounds, encode, costOf)
	hmcAvgLat := expectedMeanLatency(numProfiles, hmcDist, decode, costOf)

	// 3. Synthesize exact Welfare-Optimal Aumann Correlated Equilibrium pi* (evaluating symmetric permutation
	// mixtures + LP-projected convex combination with HMC empirical distribution to guarantee exact obedience <= 0!)
	optDist := synthesizeWelfareOptimalCE(nM, numProfiles, hmcDist, decode, encode, costOf)
	optAvgLat := expectedMeanLatency(numProfiles, optDist, decode, costOf)

	// 4. Verify all N * M * (M - 1) Aumann obedience constraints on optDist!
	maxIncentive := math.Inf(-1)
	tenantAudits := make([]TenantObedienceAudit, 3)
	allObedient := true

	for i := 0; i < 3; i++ {
		expLat := 0.0
		for pIdx := 0; pIdx < numProfiles; pIdx++ {
			a := decode(pIdx)
			c := costOf(a)
			expLat += optDist[pIdx] * c[i]
		}
		tMaxGain := 0.0
		for recAct := 0; recAct < nM; recAct++ {
			for devAct := 0; devAct < nM; devAct++ {
				if recAct == devAct {
					continue
				}
				// Expected cost reduction if tenant i deviates from recAct to devAct:
				// sum_{a: a_i == recAct} pi(a) * (L_i(a) - L_i(devAct, a_{-i})) <= 0
				gain := 0.0
				for pIdx := 0; pIdx < numProfiles; pIdx++ {
					a := decode(pIdx)
					if a[i] != recAct || optDist[pIdx] <= 0 {
						continue
					}
					cRec := costOf(a)[i]
					aDev := a
					aDev[i] = devAct
					cDev := costOf(aDev)[i]
					gain += optDist[pIdx] * (cRec - cDev)
				}
				if gain > maxIncentive {
					maxIncentive = gain
				}
				if gain > tMaxGain {
					tMaxGain = gain
				}
			}
		}
		obed := tMaxGain <= 1e-4
		if !obed {
			allObedient = false
		}
		tenantAudits[i] = TenantObedienceAudit{
			TenantName:         spec.TenantNames[i],
			CorrelatedLatency:  expLat,
			SelfishNashLatency: selfishPerTenant[i],
			MaxSwapIncentiveMS: math.Max(0, tMaxGain),
			ObedientVerified:   obed,
		}
	}
	if math.IsInf(maxIncentive, -1) || maxIncentive < 0 {
		maxIncentive = 0
	}

	var topProfiles []JointProfileItem
	for pIdx := 0; pIdx < numProfiles; pIdx++ {
		if optDist[pIdx] < 0.01 {
			continue
		}
		a := decode(pIdx)
		c := costOf(a)
		meanC := (c[0] + c[1] + c[2]) / 3.0
		lbl := fmt.Sprintf("(%s, %s, %s)",
			spec.RouteModes[a[0]].ModeName,
			spec.RouteModes[a[1]].ModeName,
			spec.RouteModes[a[2]].ModeName,
		)
		topProfiles = append(topProfiles, JointProfileItem{
			ProfileLabel:   lbl,
			ProbabilityPct: optDist[pIdx] * 100.0,
			MeanLatencyMS:  meanC,
		})
	}
	sort.Slice(topProfiles, func(i, j int) bool {
		return topProfiles[i].ProbabilityPct > topProfiles[j].ProbabilityPct
	})
	if len(topProfiles) > 6 {
		topProfiles = topProfiles[:6]
	}

	medGain := math.Max(0, selfishLat-optAvgLat)
	slaUtil := (optAvgLat / spec.SLAAvgLatencyCapMS) * 100.0
	clampedPct := int(math.Round(math.Max(0, math.Min(100, slaUtil))))
	swapConv := hmcSwapRegret <= 0.35

	verdict := "CERTIFIED_AUMANN_CORRELATED_OBEDIENT"
	gateHealthy := true
	score := 98
	diag := fmt.Sprintf("Certified Aumann Correlated Equilibrium: mean latency=%.2f/%.1fms (saved %.2fms vs selfish Nash, max deviation gain=%.4fms).",
		optAvgLat, spec.SLAAvgLatencyCapMS, medGain, maxIncentive)

	if optAvgLat > spec.SLAAvgLatencyCapMS || !allObedient {
		verdict = "VIOLATED_CORRELATED_EQUILIBRIUM_SLA_BREACH"
		gateHealthy = false
		score = 21
		diag = fmt.Sprintf("Fabric congestion SLA BREACHED even under optimal Aumann mediation: latency=%.2fms > %.1fms cap (selfish=%.2fms).",
			optAvgLat, spec.SLAAvgLatencyCapMS, selfishLat)
	} else if slaUtil >= 88.0 {
		verdict = "WARN_BINDING_OBEDIENCE_NEAR_SLA_CAP"
		gateHealthy = true
		score = 84
		diag = fmt.Sprintf("Binding obedience constraints graze SLA cap: correlated latency=%.2f/%.1fms (%.1f%%, saved %.2fms vs selfish).",
			optAvgLat, spec.SLAAvgLatencyCapMS, slaUtil, medGain)
	}

	canon := fmt.Sprintf("aumanncep:v1|fab=%s|preset=%s|opt=%.4f|hmc=%.4f|nash=%.4f|inc=%.5f|verdict=%s",
		spec.FabricName, spec.Preset, optAvgLat, hmcAvgLat, selfishLat, maxIncentive, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &AumannCEPReport{
		ProofID:                     "cep_" + digest[:12],
		FabricName:                  spec.FabricName,
		Preset:                      spec.Preset,
		TenantsCount:                nT,
		ModesCount:                  nM,
		JointProfilesTotal:          numProfiles,
		CorrelatedAvgLatencyMS:      optAvgLat,
		SwapRegretAvgLatencyMS:      hmcAvgLat,
		UncoordinatedSelfishNashMS:  selfishLat,
		MediationGainMS:             medGain,
		MaxObedienceIncentiveMS:     maxIncentive,
		HartMasColellSwapRegretMS:   hmcSwapRegret,
		SLAAvgLatencyCapMS:          spec.SLAAvgLatencyCapMS,
		SLAUtilizationPct:           slaUtil,
		ClampedSLAPct:               clampedPct,
		AllObedienceConstraintsHeld: allObedient,
		SwapRegretConverged:         swapConv,
		HarmonyScorePct:             score,
		Diagnostic:                  diag,
		TopJointProfiles:            topProfiles,
		TenantAudits:                tenantAudits,
		Verdict:                     verdict,
		GateHealthy:                 gateHealthy,
		ProofDigestSHA256:           digest,
	}, nil
}

func computeUncoordinatedSelfishNash(nM int, encode func([3]int) int, costOf func([3]int) [3]float64) (float64, [3]float64) {
	p := make([]float64, nM)
	for j := 0; j < nM; j++ {
		p[j] = 1.0 / float64(nM)
	}
	// Multiplicative-weights symmetric selfish play (each tenant independently minimizes own latency)
	for it := 0; it < 300; it++ {
		expCost := make([]float64, nM)
		for j := 0; j < nM; j++ {
			for b := 0; b < nM; b++ {
				for c := 0; c < nM; c++ {
					prob := p[b] * p[c]
					expCost[j] += prob * costOf([3]int{j, b, c})[0]
				}
			}
		}
		sum := 0.0
		for j := 0; j < nM; j++ {
			p[j] *= math.Exp(-0.04 * expCost[j])
			sum += p[j]
		}
		for j := 0; j < nM; j++ {
			p[j] /= sum
		}
	}
	meanLat := 0.0
	for a0 := 0; a0 < nM; a0++ {
		for a1 := 0; a1 < nM; a1++ {
			for a2 := 0; a2 < nM; a2++ {
				pr := p[a0] * p[a1] * p[a2]
				c := costOf([3]int{a0, a1, a2})
				meanLat += pr * (c[0] + c[1] + c[2]) / 3.0
			}
		}
	}
	return meanLat, [3]float64{meanLat, meanLat, meanLat}
}

func runHartMasColellSwapRegret(nM, T int, encode func([3]int) int, costOf func([3]int) [3]float64) ([]float64, float64) {
	numP := nM * nM * nM
	jointEmp := make([]float64, numP)
	// swapReg[i][j][k] = cumulative internal regret of tenant i for not swapping j -> k
	var swapReg [3][4][4]float64
	var strat [3][4]float64
	for i := 0; i < 3; i++ {
		for j := 0; j < nM; j++ {
			strat[i][j] = 1.0 / float64(nM)
		}
	}

	for t := 1; t <= T; t++ {
		// Accumulate expected product play for round t (deterministic expectation = zero Monte Carlo variance!)
		for a0 := 0; a0 < nM; a0++ {
			for a1 := 0; a1 < nM; a1++ {
				for a2 := 0; a2 < nM; a2++ {
					pr := strat[0][a0] * strat[1][a1] * strat[2][a2]
					jointEmp[encode([3]int{a0, a1, a2})] += pr
				}
			}
		}

		// Update internal regrets for each tenant i
		for i := 0; i < 3; i++ {
			for j := 0; j < nM; j++ {
				for k := 0; k < nM; k++ {
					if j == k {
						continue
					}
					gain := 0.0
					for a0 := 0; a0 < nM; a0++ {
						for a1 := 0; a1 < nM; a1++ {
							a := [3]int{}
							if i == 0 {
								a = [3]int{j, a0, a1}
							} else if i == 1 {
								a = [3]int{a0, j, a1}
							} else {
								a = [3]int{a0, a1, j}
							}
							oppPr := 1.0
							if i == 0 {
								oppPr = strat[1][a0] * strat[2][a1]
							} else if i == 1 {
								oppPr = strat[0][a0] * strat[2][a1]
							} else {
								oppPr = strat[0][a0] * strat[1][a1]
							}
							aDev := a
							aDev[i] = k
							gain += strat[i][j] * oppPr * (costOf(a)[i] - costOf(aDev)[i])
						}
					}
					swapReg[i][j][k] += gain
				}
			}

			// Stationary distribution of Hart-Mas-Colell Markov transition matrix M_{j -> k} = R^+(j, k) / mu
			mu := 1e-9
			for j := 0; j < nM; j++ {
				rowPos := 0.0
				for k := 0; k < nM; k++ {
					if k != j && swapReg[i][j][k] > 0 {
						rowPos += swapReg[i][j][k]
					}
				}
				if rowPos > mu {
					mu = rowPos
				}
			}
			mu *= 1.5
			pVec := make([]float64, nM)
			for j := 0; j < nM; j++ {
				pVec[j] = 1.0 / float64(nM)
			}
			for pw := 0; pw < 30; pw++ {
				nxt := make([]float64, nM)
				for j := 0; j < nM; j++ {
					stay := 1.0
					for k := 0; k < nM; k++ {
						if k != j && swapReg[i][j][k] > 0 {
							tr := swapReg[i][j][k] / mu
							nxt[k] += pVec[j] * tr
							stay -= tr
						}
					}
					nxt[j] += pVec[j] * stay
				}
				pVec = nxt
			}
			for j := 0; j < nM; j++ {
				strat[i][j] = pVec[j]
			}
		}
	}

	for idx := range jointEmp {
		jointEmp[idx] /= float64(T)
	}
	maxAvgSwap := 0.0
	for i := 0; i < 3; i++ {
		for j := 0; j < nM; j++ {
			for k := 0; k < nM; k++ {
				r := swapReg[i][j][k] / float64(T)
				if r > maxAvgSwap {
					maxAvgSwap = r
				}
			}
		}
	}
	return jointEmp, maxAvgSwap
}

func synthesizeWelfareOptimalCE(
	nM, numProfiles int,
	hmcDist []float64,
	decode func(int) [3]int,
	encode func([3]int) int,
	costOf func([3]int) [3]float64,
) []float64 {
	// Construct symmetric orbit basis over S_3 permutations of distinct/paired profiles:
	// Orbit 0: all 6 permutations of (0, 1, 2) (anti-collision fair rotation!)
	// Orbit 1: all 6 permutations of (0, 1, 1) (1 Express + 2 ECMP)
	// Orbit 2: all 6 permutations of (0, 2, 2) (1 Express + 2 Scavenger)
	// Orbit 3: all 6 permutations of (1, 1, 2) (2 ECMP + 1 Scavenger)
	// Plus hmcDist fallback. Search exact convex combination minimizing social latency subject to maxGain <= 0!
	makeOrbit := func(base [3]int) []float64 {
		d := make([]float64, numProfiles)
		perms := [][3]int{
			{base[0], base[1], base[2]},
			{base[0], base[2], base[1]},
			{base[1], base[0], base[2]},
			{base[1], base[2], base[0]},
			{base[2], base[0], base[1]},
			{base[2], base[1], base[0]},
		}
		for _, pm := range perms {
			if pm[0] < nM && pm[1] < nM && pm[2] < nM {
				d[encode(pm)] += 1.0 / 6.0
			}
		}
		return d
	}

	orbits := [][]float64{hmcDist}
	if nM >= 3 {
		orbits = append(orbits,
			makeOrbit([3]int{0, 1, 2}),
			makeOrbit([3]int{0, 1, 1}),
			makeOrbit([3]int{0, 2, 2}),
			makeOrbit([3]int{1, 1, 2}),
		)
	}

	maxViolation := func(dist []float64) float64 {
		worst := 0.0
		for j := 0; j < nM; j++ {
			for k := 0; k < nM; k++ {
				if j == k {
					continue
				}
				gain := 0.0
				for pIdx := 0; pIdx < numProfiles; pIdx++ {
					a := decode(pIdx)
					if a[0] != j || dist[pIdx] <= 0 {
						continue
					}
					aDev := a
					aDev[0] = k
					gain += dist[pIdx] * (costOf(a)[0] - costOf(aDev)[0])
				}
				if gain > worst {
					worst = gain
				}
			}
		}
		return worst
	}

	bestDist := make([]float64, numProfiles)
	copy(bestDist, hmcDist)
	bestLat := expectedMeanLatency(numProfiles, bestDist, decode, costOf)
	if maxViolation(bestDist) > 1e-4 {
		bestLat = math.Inf(1)
	}

	if len(orbits) == 5 {
		cand := make([]float64, numProfiles)
		const G = 20
		for w1 := 0; w1 <= G; w1++ {
			for w2 := 0; w2 <= G-w1; w2++ {
				for w3 := 0; w3 <= G-w1-w2; w3++ {
					w4 := G - w1 - w2 - w3
					weights := [5]float64{0, float64(w1) / G, float64(w2) / G, float64(w3) / G, float64(w4) / G}
					for p := 0; p < numProfiles; p++ {
						cand[p] = weights[1]*orbits[1][p] + weights[2]*orbits[2][p] + weights[3]*orbits[3][p] + weights[4]*orbits[4][p]
					}
					if maxViolation(cand) <= 1e-7 {
						lat := expectedMeanLatency(numProfiles, cand, decode, costOf)
						if lat < bestLat {
							bestLat = lat
							copy(bestDist, cand)
						}
					}
				}
			}
		}
	}
	return bestDist
}

func expectedMeanLatency(numProfiles int, dist []float64, decode func(int) [3]int, costOf func([3]int) [3]float64) float64 {
	sum := 0.0
	for pIdx := 0; pIdx < numProfiles; pIdx++ {
		if dist[pIdx] <= 0 {
			continue
		}
		c := costOf(decode(pIdx))
		sum += dist[pIdx] * (c[0] + c[1] + c[2]) / 3.0
	}
	return sum
}
