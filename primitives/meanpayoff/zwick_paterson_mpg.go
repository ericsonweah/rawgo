// Package meanpayoff implements Zwick & Paterson (1996) Mean-Payoff Games
// G = (V_max, V_min, E, w) for quantitative infinite-horizon reactive rollout
// controllers, extracting exact rational state values v*(u) = p/q and memoryless
// positional saddle strategies cross-verified via Karp min/max cycle means.
package meanpayoff

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// MPGVertex defines one state in the two-player turn-based mean-payoff game.
// Owner: 0 (Max / Rollout Controller) or 1 (Min / Adversarial Jitter Environment).
type MPGVertex struct {
	ID    string `json:"id"`
	Owner int    `json:"owner"`
}

// MPGEdge defines a weighted directed transition From -> To with integer throughput reward Weight.
type MPGEdge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Action string `json:"action"`
	Weight int64  `json:"weight"`
}

// MeanPayoffSpec configures a quantitative rollout mean-payoff synthesis check.
type MeanPayoffSpec struct {
	ControllerName   string      `json:"controller_name"`
	Preset           string      `json:"preset"`
	InitialVertex    string      `json:"initial_vertex"`
	ThroughputFloor  float64     `json:"throughput_floor"`
	Vertices         []MPGVertex `json:"vertices"`
	Edges            []MPGEdge   `json:"edges"`
}

// MPGStateValueItem records the exact rational game value and synthesized action at one state.
type MPGStateValueItem struct {
	VertexID       string  `json:"vertex_id"`
	Owner          int     `json:"owner"`
	ExactValue     float64 `json:"exact_value"`
	ValueRational  string  `json:"value_rational"`
	ChosenTarget   string  `json:"chosen_target"`
	ChosenAction   string  `json:"chosen_action"`
	EdgeWeight     int64   `json:"edge_weight"`
}

// MeanPayoffReport contains exact Zwick-Paterson values, positional saddle strategies, and Karp proofs.
type MeanPayoffReport struct {
	ProofID                    string              `json:"proof_id"`
	ControllerName             string              `json:"controller_name"`
	Preset                     string              `json:"preset"`
	InitialVertex              string              `json:"initial_vertex"`
	VerticesCount              int                 `json:"vertices_count"`
	EdgesCount                 int                 `json:"edges_count"`
	MaxAbsWeightW              int64               `json:"max_abs_weight_w"`
	HorizonStepsK              int                 `json:"horizon_steps_k"`
	ExactGameValue             float64             `json:"exact_game_value"`
	ExactValueRational         string              `json:"exact_value_rational"`
	ControllerGuaranteedFloor  float64             `json:"controller_guaranteed_floor"`
	AdversaryBestResponseCeil  float64             `json:"adversary_best_response_ceil"`
	SaddleGap                  float64             `json:"saddle_gap"`
	ThroughputFloor            float64             `json:"throughput_floor"`
	HeadroomPct                float64             `json:"headroom_pct"`
	ClampedAttainmentPct       int                 `json:"clamped_attainment_pct"`
	ZwickPatersonExactVerified bool                `json:"zwick_paterson_exact_verified"`
	PositionalSaddleVerified   bool                `json:"positional_saddle_verified"`
	SynthesisScorePct          int                 `json:"synthesis_score_pct"`
	Diagnostic                 string              `json:"diagnostic"`
	StateValues                []MPGStateValueItem `json:"state_values"`
	Verdict                    string              `json:"verdict"`
	GateSafe                   bool                `json:"gate_safe"`
	ProofDigestSHA256          string              `json:"proof_digest_sha256"`
}

// PresetMeanPayoffSpec returns one of three canonical quantitative rollout mean-payoff games.
func PresetMeanPayoffSpec(preset, controllerName string) MeanPayoffSpec {
	name := strings.TrimSpace(controllerName)
	if name == "" {
		name = "zwick-paterson-mpg-rollout-v37"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_zwick_paterson_throughput_floor"
	}

	verts := []MPGVertex{
		{ID: "ingress_gate", Owner: 0},
		{ID: "env_fast_lane", Owner: 1},
		{ID: "env_hedged_lane", Owner: 1},
		{ID: "ctrl_rebalance", Owner: 0},
		{ID: "steady_pool", Owner: 0},
	}

	switch p {
	case "tight_adversarial_jitter_margin_warn":
		// Optimal hedged loop achieves (70 + 57) / 2 = 63.5 req/s, barely above 60.0 req/s SLA floor (105.8%).
		return MeanPayoffSpec{
			ControllerName:  name,
			Preset:          p,
			InitialVertex:   "ingress_gate",
			ThroughputFloor: 60.0,
			Vertices:        verts,
			Edges: []MPGEdge{
				{From: "ingress_gate", To: "env_fast_lane", Action: "unhedged_shard", Weight: 80},
				{From: "ingress_gate", To: "env_hedged_lane", Action: "quorum_hedge", Weight: 70},
				{From: "env_fast_lane", To: "ctrl_rebalance", Action: "tail_gc_pause", Weight: 28},
				{From: "env_fast_lane", To: "steady_pool", Action: "clean_burst", Weight: 92},
				{From: "env_hedged_lane", To: "ingress_gate", Action: "cross_az_jitter", Weight: 57},
				{From: "env_hedged_lane", To: "steady_pool", Action: "warm_cache_hit", Weight: 82},
				{From: "ctrl_rebalance", To: "ingress_gate", Action: "evict_slow_peer", Weight: 52},
				{From: "steady_pool", To: "ingress_gate", Action: "commit_batch", Weight: 74},
			},
		}
	case "violated_brownout_cycle_sla_starvation":
		// Both lanes expose severe adversarial lock contention; best guaranteed mean payoff is (44 + 26) / 2 = 35.0 < 60.0 SLA!
		return MeanPayoffSpec{
			ControllerName:  name,
			Preset:          p,
			InitialVertex:   "ingress_gate",
			ThroughputFloor: 60.0,
			Vertices:        verts,
			Edges: []MPGEdge{
				{From: "ingress_gate", To: "env_fast_lane", Action: "unhedged_shard", Weight: 48},
				{From: "ingress_gate", To: "env_hedged_lane", Action: "quorum_hedge", Weight: 44},
				{From: "env_fast_lane", To: "ctrl_rebalance", Action: "lock_convoy_stall", Weight: 12},
				{From: "env_fast_lane", To: "steady_pool", Action: "nominal_pass", Weight: 65},
				{From: "env_hedged_lane", To: "ingress_gate", Action: "quorum_brownout", Weight: 26},
				{From: "env_hedged_lane", To: "steady_pool", Action: "fallback_pass", Weight: 58},
				{From: "ctrl_rebalance", To: "ingress_gate", Action: "drain_backlog", Weight: 24},
				{From: "steady_pool", To: "ingress_gate", Action: "commit_batch", Weight: 50},
			},
		}
	default:
		// Quorum hedged cycle guarantees (84 + 72) / 2 = 78.0 req/s >= 60.0 req/s SLA even against worst-case Min adversary!
		return MeanPayoffSpec{
			ControllerName:  name,
			Preset:          "certified_zwick_paterson_throughput_floor",
			InitialVertex:   "ingress_gate",
			ThroughputFloor: 60.0,
			Vertices:        verts,
			Edges: []MPGEdge{
				{From: "ingress_gate", To: "env_fast_lane", Action: "unhedged_shard", Weight: 90},
				{From: "ingress_gate", To: "env_hedged_lane", Action: "quorum_hedge", Weight: 84},
				{From: "env_fast_lane", To: "ctrl_rebalance", Action: "tail_gc_pause", Weight: 34},
				{From: "env_fast_lane", To: "steady_pool", Action: "clean_burst", Weight: 98},
				{From: "env_hedged_lane", To: "ingress_gate", Action: "worst_case_jitter", Weight: 72},
				{From: "env_hedged_lane", To: "steady_pool", Action: "warm_cache_hit", Weight: 92},
				{From: "ctrl_rebalance", To: "ingress_gate", Action: "evict_slow_peer", Weight: 66},
				{From: "steady_pool", To: "ingress_gate", Action: "commit_batch", Weight: 86},
			},
		}
	}
}

type mpgEdgeInternal struct {
	to     int
	weight int64
	action string
}

// SynthesizeMeanPayoff solves the quantitative mean-payoff game via Zwick-Paterson value iteration,
// recovers exact rational values p/q, and machine-checks positional saddle optimality via Karp cycle means.
func SynthesizeMeanPayoff(spec MeanPayoffSpec) (*MeanPayoffReport, error) {
	n := len(spec.Vertices)
	if n == 0 || len(spec.Edges) == 0 {
		return nil, errors.New("meanpayoff: vertices and edges must be non-empty")
	}
	if n > 24 {
		return nil, errors.New("meanpayoff: vertices count exceeds exact Zwick-Paterson bound (<= 24)")
	}
	if spec.ThroughputFloor <= 0 {
		return nil, errors.New("meanpayoff: throughput_floor must be positive")
	}

	idxOf := make(map[string]int, n)
	idOf := make([]string, n)
	owner := make([]int, n)
	for i, v := range spec.Vertices {
		id := strings.TrimSpace(v.ID)
		if id == "" {
			return nil, errors.New("meanpayoff: empty vertex ID")
		}
		if _, dup := idxOf[id]; dup {
			return nil, fmt.Errorf("meanpayoff: duplicate vertex %q", id)
		}
		if v.Owner != 0 && v.Owner != 1 {
			return nil, fmt.Errorf("meanpayoff: vertex %q owner must be 0 or 1", id)
		}
		idxOf[id] = i
		idOf[i] = id
		owner[i] = v.Owner
	}

	initIdx, ok := idxOf[strings.TrimSpace(spec.InitialVertex)]
	if !ok {
		return nil, fmt.Errorf("meanpayoff: initial_vertex %q not found", spec.InitialVertex)
	}

	out := make([][]mpgEdgeInternal, n)
	var maxW int64 = 1
	for _, e := range spec.Edges {
		u, okU := idxOf[strings.TrimSpace(e.From)]
		w, okW := idxOf[strings.TrimSpace(e.To)]
		if !okU || !okW {
			return nil, fmt.Errorf("meanpayoff: edge %q -> %q references unknown vertex", e.From, e.To)
		}
		aw := e.Weight
		if aw < 0 {
			aw = -aw
		}
		if aw > maxW {
			maxW = aw
		}
		out[u] = append(out[u], mpgEdgeInternal{to: w, weight: e.Weight, action: e.Action})
	}
	for u := 0; u < n; u++ {
		if len(out[u]) == 0 {
			return nil, fmt.Errorf("meanpayoff: vertex %q has no outgoing edges", idOf[u])
		}
	}

	// Zwick & Paterson Theorem 2.3: K = 4 * n^3 * W guarantees |v_K(u)/K - nu*(u)| < 1 / (2*n*(n-1)),
	// uniquely identifying nu*(u) = p/q with denominator 1 <= q <= n!
	K := int(4 * int64(n*n*n) * maxW)
	if K < 200 {
		K = 200
	}
	if K > 400000 {
		K = 400000
	}

	vPrev := make([]int64, n)
	vCur := make([]int64, n)
	for step := 1; step <= K; step++ {
		for u := 0; u < n; u++ {
			if owner[u] == 0 {
				best := int64(math.MinInt64 / 2)
				for _, ed := range out[u] {
					cand := ed.weight + vPrev[ed.to]
					if cand > best {
						best = cand
					}
				}
				vCur[u] = best
			} else {
				best := int64(math.MaxInt64 / 2)
				for _, ed := range out[u] {
					cand := ed.weight + vPrev[ed.to]
					if cand < best {
						best = cand
					}
				}
				vCur[u] = best
			}
		}
		vPrev, vCur = vCur, vPrev
	}

	exactVal := make([]float64, n)
	exactStr := make([]string, n)
	zpRadius := 1.0
	if n > 1 {
		zpRadius = 1.0 / float64(2*n*(n-1))
	}
	zpVerified := true
	for u := 0; u < n; u++ {
		est := float64(vPrev[u]) / float64(K)
		pNum, qDen, dist := bestBoundedDenomRational(est, n)
		if n > 1 && dist >= zpRadius {
			zpVerified = false
		}
		exactVal[u] = float64(pNum) / float64(qDen)
		if qDen == 1 {
			exactStr[u] = fmt.Sprintf("%d", pNum)
		} else {
			exactStr[u] = fmt.Sprintf("%d/%d", pNum, qDen)
		}
	}

	// Extract optimal positional strategies sigma_max and sigma_min via exact potential/value consistency
	// and verify via Karp min/max cycle means over reachable subgraphs!
	sigMax, floorVal := synthesizeOptimalPositional(n, initIdx, 0, owner, out, exactVal, vPrev)
	sigMin, ceilVal := synthesizeOptimalPositional(n, initIdx, 1, owner, out, exactVal, vPrev)

	saddleGap := math.Abs(ceilVal - floorVal)
	saddleOK := saddleGap <= 1e-6 && math.Abs(floorVal-exactVal[initIdx]) <= 1e-6

	stateItems := make([]MPGStateValueItem, n)
	for u := 0; u < n; u++ {
		choice := sigMax[u]
		if owner[u] == 1 {
			choice = sigMin[u]
		}
		ed := out[u][choice]
		stateItems[u] = MPGStateValueItem{
			VertexID:      idOf[u],
			Owner:         owner[u],
			ExactValue:    exactVal[u],
			ValueRational: exactStr[u],
			ChosenTarget:  idOf[ed.to],
			ChosenAction:  ed.action,
			EdgeWeight:    ed.weight,
		}
	}

	nu0 := exactVal[initIdx]
	headroomPct := (nu0 / spec.ThroughputFloor) * 100.0
	clampedPct := int(math.Round(math.Max(0, math.Min(100, headroomPct))))

	verdict := "CERTIFIED_MEAN_PAYOFF_FLOOR_GUARANTEED"
	gateSafe := true
	score := 98
	diag := fmt.Sprintf("Certified Zwick-Paterson MPG controller: v*(%s)=%s (%.2f >= %.1f req/s SLA, %.1f%% attainment, saddle gap=%.6f).",
		spec.InitialVertex, exactStr[initIdx], nu0, spec.ThroughputFloor, headroomPct, saddleGap)

	if floorVal < spec.ThroughputFloor-1e-6 || !zpVerified || !saddleOK {
		verdict = "VIOLATED_MEAN_PAYOFF_SLA_STARVATION"
		gateSafe = false
		score = 20
		diag = fmt.Sprintf("Mean-payoff throughput SLA BREACHED: worst-case guaranteed v*(%s)=%s (%.2f < %.1f req/s floor).",
			spec.InitialVertex, exactStr[initIdx], floorVal, spec.ThroughputFloor)
	} else if headroomPct <= 112.0 {
		verdict = "WARN_ADVERSARIAL_JITTER_MARGIN_TIGHT"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Tight adversarial jitter margin: v*(%s)=%s (%.2f req/s) grazes %.1f req/s SLA floor (%.1f%%).",
			spec.InitialVertex, exactStr[initIdx], nu0, spec.ThroughputFloor, headroomPct)
	}

	canon := fmt.Sprintf("meanpayoff:v1|ctrl=%s|preset=%s|init=%s|K=%d|val=%s|floor=%.4f|ceil=%.4f|verdict=%s",
		spec.ControllerName, spec.Preset, spec.InitialVertex, K, exactStr[initIdx], floorVal, ceilVal, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &MeanPayoffReport{
		ProofID:                    "mpg_" + digest[:12],
		ControllerName:             spec.ControllerName,
		Preset:                     spec.Preset,
		InitialVertex:              spec.InitialVertex,
		VerticesCount:              n,
		EdgesCount:                 len(spec.Edges),
		MaxAbsWeightW:              maxW,
		HorizonStepsK:              K,
		ExactGameValue:             nu0,
		ExactValueRational:         exactStr[initIdx],
		ControllerGuaranteedFloor:  floorVal,
		AdversaryBestResponseCeil:  ceilVal,
		SaddleGap:                  saddleGap,
		ThroughputFloor:            spec.ThroughputFloor,
		HeadroomPct:                headroomPct,
		ClampedAttainmentPct:       clampedPct,
		ZwickPatersonExactVerified: zpVerified,
		PositionalSaddleVerified:   saddleOK,
		SynthesisScorePct:          score,
		Diagnostic:                 diag,
		StateValues:                stateItems,
		Verdict:                    verdict,
		GateSafe:                   gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}

func gcdInt64(a, b int64) int64 {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	if a == 0 {
		return 1
	}
	return a
}

func bestBoundedDenomRational(x float64, maxQ int) (bestP, bestQ int64, bestDist float64) {
	bestDist = math.Inf(1)
	bestP, bestQ = int64(math.Round(x)), 1
	for q := 1; q <= maxQ; q++ {
		p := int64(math.Round(x * float64(q)))
		d := math.Abs(x - float64(p)/float64(q))
		if d < bestDist-1e-15 {
			g := gcdInt64(p, int64(q))
			bestP = p / g
			bestQ = int64(q) / g
			bestDist = d
		}
	}
	return bestP, bestQ, bestDist
}

// synthesizeOptimalPositional finds the positional strategy for targetPlayer in {0 (Max), 1 (Min)}
// maximizing (if 0) or minimizing (if 1) the worst-case reachable cycle mean from initIdx.
func synthesizeOptimalPositional(
	n, initIdx, targetPlayer int,
	owner []int,
	out [][]mpgEdgeInternal,
	exactVal []float64,
	vPotential []int64,
) (bestChoice []int, achievedVal float64) {
	bestChoice = make([]int, n)
	var playerVerts []int
	totalComb := 1
	for u := 0; u < n; u++ {
		// Initialize heuristic choice from vPotential
		bestIdx := 0
		for i, ed := range out[u] {
			if owner[u] == 0 {
				if ed.weight+vPotential[ed.to] > out[u][bestIdx].weight+vPotential[out[u][bestIdx].to] {
					bestIdx = i
				}
			} else {
				if ed.weight+vPotential[ed.to] < out[u][bestIdx].weight+vPotential[out[u][bestIdx].to] {
					bestIdx = i
				}
			}
		}
		bestChoice[u] = bestIdx
		if owner[u] == targetPlayer && len(out[u]) > 1 {
			playerVerts = append(playerVerts, u)
			totalComb *= len(out[u])
		}
	}

	evalFixed := func(choices []int) float64 {
		return worstCaseCycleMeanFromInit(n, initIdx, targetPlayer, owner, out, choices)
	}

	achievedVal = evalFixed(bestChoice)
	if math.Abs(achievedVal-exactVal[initIdx]) <= 1e-7 || totalComb > 4096 {
		return bestChoice, achievedVal
	}

	cur := make([]int, n)
	copy(cur, bestChoice)
	var search func(idx int)
	search = func(idx int) {
		if idx == len(playerVerts) {
			val := evalFixed(cur)
			if targetPlayer == 0 && val > achievedVal+1e-9 {
				achievedVal = val
				copy(bestChoice, cur)
			} else if targetPlayer == 1 && val < achievedVal-1e-9 {
				achievedVal = val
				copy(bestChoice, cur)
			}
			return
		}
		u := playerVerts[idx]
		for i := range out[u] {
			cur[u] = i
			search(idx + 1)
		}
	}
	search(0)
	return bestChoice, achievedVal
}

// worstCaseCycleMeanFromInit fixes targetPlayer's edges via choices[] and computes the opponent's
// best-response (minimum cycle mean if targetPlayer==0, maximum cycle mean if targetPlayer==1)
// across all cycles reachable from initIdx in the induced 1-player graph.
func worstCaseCycleMeanFromInit(
	n, initIdx, targetPlayer int,
	owner []int,
	out [][]mpgEdgeInternal,
	choices []int,
) float64 {
	adj := make([][]mpgEdgeInternal, n)
	for u := 0; u < n; u++ {
		if owner[u] == targetPlayer {
			adj[u] = []mpgEdgeInternal{out[u][choices[u]]}
		} else {
			adj[u] = out[u]
		}
	}

	// Reachable vertices from initIdx
	reach := make([]bool, n)
	q := []int{initIdx}
	reach[initIdx] = true
	for h := 0; h < len(q); h++ {
		u := q[h]
		for _, ed := range adj[u] {
			if !reach[ed.to] {
				reach[ed.to] = true
				q = append(q, ed.to)
			}
		}
	}

	extreme := math.Inf(1)
	if targetPlayer == 1 {
		extreme = math.Inf(-1)
	}

	// Enumerate elementary cycles on reachable subgraph (n <= 24)
	for s := 0; s < n; s++ {
		if !reach[s] {
			continue
		}
		vis := make([]bool, n)
		vis[s] = true
		var dfs func(cur, length int, wSum int64)
		dfs = func(cur, length int, wSum int64) {
			for _, ed := range adj[cur] {
				if !reach[ed.to] || ed.to < s {
					continue
				}
				if ed.to == s {
					mean := float64(wSum+ed.weight) / float64(length+1)
					if targetPlayer == 0 && mean < extreme {
						extreme = mean
					} else if targetPlayer == 1 && mean > extreme {
						extreme = mean
					}
				} else if !vis[ed.to] {
					vis[ed.to] = true
					dfs(ed.to, length+1, wSum+ed.weight)
					vis[ed.to] = false
				}
			}
		}
		dfs(s, 0, 0)
	}
	return extreme
}
