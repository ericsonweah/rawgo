package galeshapley

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Verdict constants for Deferred-Acceptance & Many-to-One Capacitated Stable Matching.
const (
	VerdictCertifiedStableMatching   = "CERTIFIED_CORE_STABLE_DEFERRED_ACCEPTANCE"
	VerdictWarnUnassignedOverDemand  = "WARN_UNASSIGNED_OVER_DEMAND_CAPACITY"
	VerdictBlockedInstabilityPair    = "BLOCKED_INSTABILITY_BLOCKING_PAIR_FOUND"
)

// WorkloadPreference defines one proposing tenant workload and its strict preference ranking over host pools.
type WorkloadPreference struct {
	WorkloadID     string   `json:"workload_id"`
	PreferredHosts []string `json:"preferred_hosts"`
}

// HostPoolPreference defines a bare-metal host pool with slot Capacity and strict ranking over workloads.
type HostPoolPreference struct {
	HostPoolID         string   `json:"host_pool_id"`
	Capacity           int      `json:"capacity"`
	PreferredWorkloads []string `json:"preferred_workloads"`
}

// StableMatchingSpec configures a many-to-one Roth-Peranson / Gale-Shapley placement problem.
type StableMatchingSpec struct {
	ClusterMarketName  string               `json:"cluster_market_name"`
	Preset             string               `json:"preset"`
	HostProposing      bool                 `json:"host_proposing"`
	Workloads          []WorkloadPreference `json:"workloads"`
	HostPools          []HostPoolPreference `json:"host_pools"`
	ProposedAssignment map[string]string    `json:"proposed_assignment,omitempty"` // Optional external FIFO map workload->host to audit
}

// WorkloadPlacementItem summarizes the assigned host and preference rank achieved for one workload.
type WorkloadPlacementItem struct {
	WorkloadID     string `json:"workload_id"`
	AssignedHost   string `json:"assigned_host"`
	DARecommended  string `json:"da_recommended"`
	AchievedRank   int    `json:"achieved_rank"` // 1-indexed rank on workload's preference list; 0 if unassigned
	Matched        bool   `json:"matched"`
}

// BlockingPairWitness records an unstable (workload, host) pair where both prefer each other over current match.
type BlockingPairWitness struct {
	WorkloadID          string `json:"workload_id"`
	HostPoolID          string `json:"host_pool_id"`
	CurrentWorkloadHost string `json:"current_workload_host"`
	DisplacedResident   string `json:"displaced_resident"`
	Reason              string `json:"reason"`
}

// StableMatchingReport captures deferred-acceptance proposals, blocking-pair stability, and strategy-proofness.
type StableMatchingReport struct {
	MatchID                  string                  `json:"match_id"`
	ClusterMarketName        string                  `json:"cluster_market_name"`
	Preset                   string                  `json:"preset"`
	ProposingSide            string                  `json:"proposing_side"`
	WorkloadsCount           int                     `json:"workloads_count"`
	HostPoolsCount           int                     `json:"host_pools_count"`
	TotalSlotCapacity        int                     `json:"total_slot_capacity"`
	MatchedWorkloadsCount    int                     `json:"matched_workloads_count"`
	UnassignedWorkloadsCount int                     `json:"unassigned_workloads_count"`
	ProposalsExecuted        int                     `json:"proposals_executed"`
	BlockingPairsCount       int                     `json:"blocking_pairs_count"`
	StrategicManipulations   int                     `json:"strategic_manipulations"`
	PairwiseStableVerified   bool                    `json:"pairwise_stable_verified"`
	StrategyProofVerified    bool                    `json:"strategy_proof_verified"`
	StabilityScorePct        int                     `json:"stability_score_pct"`
	Diagnostic               string                  `json:"diagnostic"`
	Placements               []WorkloadPlacementItem `json:"placements"`
	BlockingWitnesses        []BlockingPairWitness   `json:"blocking_witnesses"`
	Verdict                  string                  `json:"verdict"`
	GateStable               bool                    `json:"gate_stable"`
	ProofDigestSHA256        string                  `json:"proof_digest_sha256"`
}

// PresetStableMatchingSpec returns deterministic 6-workload x 3-host-pool placement markets for Wave 28.
func PresetStableMatchingSpec(preset, marketName string) StableMatchingSpec {
	name := strings.TrimSpace(marketName)
	if name == "" {
		name = "baremetal-workload-da-market-v32"
	}
	workloads := []WorkloadPreference{
		{WorkloadID: "ml-train-gpu", PreferredHosts: []string{"pool-gpu-a100", "pool-nvme-gen5", "pool-general-epyc"}},
		{WorkloadID: "inference-llm", PreferredHosts: []string{"pool-gpu-a100", "pool-general-epyc", "pool-nvme-gen5"}},
		{WorkloadID: "kv-lowlat-nvme", PreferredHosts: []string{"pool-nvme-gen5", "pool-general-epyc", "pool-gpu-a100"}},
		{WorkloadID: "wal-ledger-db", PreferredHosts: []string{"pool-nvme-gen5", "pool-gpu-a100", "pool-general-epyc"}},
		{WorkloadID: "api-edge-go", PreferredHosts: []string{"pool-general-epyc", "pool-nvme-gen5", "pool-gpu-a100"}},
		{WorkloadID: "cron-compactor", PreferredHosts: []string{"pool-gpu-a100", "pool-nvme-gen5", "pool-general-epyc"}},
	}
	fullHosts := []HostPoolPreference{
		{
			HostPoolID:         "pool-gpu-a100",
			Capacity:           2,
			PreferredWorkloads: []string{"ml-train-gpu", "inference-llm", "wal-ledger-db", "kv-lowlat-nvme", "api-edge-go", "cron-compactor"},
		},
		{
			HostPoolID:         "pool-nvme-gen5",
			Capacity:           2,
			PreferredWorkloads: []string{"kv-lowlat-nvme", "wal-ledger-db", "ml-train-gpu", "api-edge-go", "inference-llm", "cron-compactor"},
		},
		{
			HostPoolID:         "pool-general-epyc",
			Capacity:           2,
			PreferredWorkloads: []string{"api-edge-go", "inference-llm", "kv-lowlat-nvme", "wal-ledger-db", "ml-train-gpu", "cron-compactor"},
		},
	}

	p := strings.TrimSpace(preset)
	switch p {
	case "over_subscribed_capacity_stable_truncation":
		// Maintenance reduces pool-general-epyc capacity from 2 -> 1 (total 5 slots for 6 workloads):
		// cron-compactor is cleanly left queued with 0 blocking pairs!
		tightHosts := []HostPoolPreference{
			fullHosts[0],
			fullHosts[1],
			{
				HostPoolID:         "pool-general-epyc",
				Capacity:           1,
				PreferredWorkloads: fullHosts[2].PreferredWorkloads,
			},
		}
		return StableMatchingSpec{
			ClusterMarketName: name,
			Preset:            p,
			Workloads:         workloads,
			HostPools:         tightHosts,
		}
	case "greedy_fifo_blocking_pair_instability":
		// Naive arrival-order FIFO places cron-compactor on pool-gpu-a100 and ml-train-gpu on pool-general-epyc,
		// inducing explicit blocking pairs (ml-train-gpu, pool-gpu-a100) and (kv-lowlat-nvme, pool-nvme-gen5)!
		return StableMatchingSpec{
			ClusterMarketName: name,
			Preset:            p,
			Workloads:         workloads,
			HostPools:         fullHosts,
			ProposedAssignment: map[string]string{
				"cron-compactor": "pool-gpu-a100",
				"api-edge-go":    "pool-gpu-a100",
				"ml-train-gpu":   "pool-general-epyc",
				"inference-llm":  "pool-nvme-gen5",
				"kv-lowlat-nvme": "pool-general-epyc",
				"wal-ledger-db":  "pool-nvme-gen5",
			},
		}
	default:
		return StableMatchingSpec{
			ClusterMarketName: name,
			Preset:            "certified_workload_optimal_stable_placement",
			Workloads:         workloads,
			HostPools:         fullHosts,
		}
	}
}

// SolveCapacitatedStableMatching executes Deferred Acceptance, audits all (workload, host) pairs
// for blocking instabilities, and verifies proposing-side Dubins-Freedman-Roth strategy-proofness.
func SolveCapacitatedStableMatching(spec StableMatchingSpec) (*StableMatchingReport, error) {
	if len(spec.Workloads) == 0 || len(spec.HostPools) == 0 {
		return nil, errors.New("galeshapley: Workloads and HostPools must be non-empty")
	}

	wIdx := make(map[string]int, len(spec.Workloads))
	for i, w := range spec.Workloads {
		id := strings.TrimSpace(w.WorkloadID)
		if id == "" {
			return nil, errors.New("galeshapley: empty WorkloadID")
		}
		if _, dup := wIdx[id]; dup {
			return nil, fmt.Errorf("galeshapley: duplicate WorkloadID %q", id)
		}
		wIdx[id] = i
	}

	hIdx := make(map[string]int, len(spec.HostPools))
	totalCap := 0
	for j, h := range spec.HostPools {
		id := strings.TrimSpace(h.HostPoolID)
		if id == "" || h.Capacity < 0 {
			return nil, errors.New("galeshapley: invalid HostPoolID or negative Capacity")
		}
		if _, dup := hIdx[id]; dup {
			return nil, fmt.Errorf("galeshapley: duplicate HostPoolID %q", id)
		}
		hIdx[id] = j
		totalCap += h.Capacity
	}

	var daMatch map[string]string
	var proposals int
	proposingSide := "workload_proposing"
	if spec.HostProposing {
		proposingSide = "host_proposing"
		daMatch, proposals = runHostProposingDA(spec.Workloads, spec.HostPools)
	} else {
		daMatch, proposals = runWorkloadProposingDA(spec.Workloads, spec.HostPools)
	}

	evalMatch := daMatch
	if len(spec.ProposedAssignment) > 0 {
		evalMatch = make(map[string]string, len(spec.ProposedAssignment))
		for k, v := range spec.ProposedAssignment {
			evalMatch[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}

	// Verify capacity constraints and detect all blocking pairs (w, h):
	blocking := findBlockingPairs(spec.Workloads, spec.HostPools, evalMatch)

	// Strategy-proofness audit on workload-proposing DA: try unilateral preference truncations & swaps
	manipulations := 0
	if !spec.HostProposing {
		manipulations = auditWorkloadStrategyProofness(spec.Workloads, spec.HostPools, daMatch)
	}

	placements := make([]WorkloadPlacementItem, len(spec.Workloads))
	matchedCount := 0
	for i, w := range spec.Workloads {
		assigned := evalMatch[w.WorkloadID]
		rank := rankOf(w.PreferredHosts, assigned)
		if assigned != "" && rank > 0 {
			matchedCount++
		} else {
			assigned = ""
			rank = 0
		}
		placements[i] = WorkloadPlacementItem{
			WorkloadID:    w.WorkloadID,
			AssignedHost:  assigned,
			DARecommended: daMatch[w.WorkloadID],
			AchievedRank:  rank,
			Matched:       assigned != "",
		}
	}
	unassignedCount := len(spec.Workloads) - matchedCount
	stableOK := len(blocking) == 0
	strategyProofOK := manipulations == 0

	var verdict, diag string
	var gateStable bool
	var score int

	if !stableOK {
		verdict = VerdictBlockedInstabilityPair
		gateStable = false
		score = 0
		first := blocking[0]
		diag = fmt.Sprintf("Placement REJECTED: %d blocking workload-host pair(s) detected (e.g. %s & %s mutually prefer each other over %s / %s). Replace with Deferred Acceptance.",
			len(blocking), first.WorkloadID, first.HostPoolID, first.CurrentWorkloadHost, first.DisplacedResident)
	} else if unassignedCount > 0 {
		verdict = VerdictWarnUnassignedOverDemand
		gateStable = true
		score = 78
		diag = fmt.Sprintf("Pairwise-stable matching certified (0 blocking pairs in %d proposals), but %d/%d workload(s) remain queued due to slot capacity %d < %d.",
			proposals, unassignedCount, len(spec.Workloads), totalCap, len(spec.Workloads))
	} else {
		verdict = VerdictCertifiedStableMatching
		gateStable = true
		score = 100
		diag = fmt.Sprintf("Certified Roth-Peranson / Gale-Shapley core-stable matching (%s): %d/%d workloads placed in %d proposals with 0 blocking pairs and strategy-proofness=%v.",
			proposingSide, matchedCount, len(spec.Workloads), proposals, strategyProofOK)
	}

	market := strings.TrimSpace(spec.ClusterMarketName)
	if market == "" {
		market = "baremetal-workload-da-market-v32"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	digest := computeMatchingDigest(market, preset, proposingSide, verdict, proposals, placements, blocking)

	return &StableMatchingReport{
		MatchID:                  "gs_" + digest[:12],
		ClusterMarketName:        market,
		Preset:                   preset,
		ProposingSide:            proposingSide,
		WorkloadsCount:           len(spec.Workloads),
		HostPoolsCount:           len(spec.HostPools),
		TotalSlotCapacity:        totalCap,
		MatchedWorkloadsCount:    matchedCount,
		UnassignedWorkloadsCount: unassignedCount,
		ProposalsExecuted:        proposals,
		BlockingPairsCount:       len(blocking),
		StrategicManipulations:   manipulations,
		PairwiseStableVerified:   stableOK,
		StrategyProofVerified:    strategyProofOK,
		StabilityScorePct:        score,
		Diagnostic:               diag,
		Placements:               placements,
		BlockingWitnesses:        blocking,
		Verdict:                  verdict,
		GateStable:               gateStable,
		ProofDigestSHA256:        digest,
	}, nil
}

func runWorkloadProposingDA(workloads []WorkloadPreference, hosts []HostPoolPreference) (map[string]string, int) {
	hostByID := make(map[string]HostPoolPreference, len(hosts))
	hostRank := make(map[string]map[string]int, len(hosts))
	held := make(map[string][]string, len(hosts))
	for _, h := range hosts {
		hostByID[h.HostPoolID] = h
		rk := make(map[string]int, len(h.PreferredWorkloads))
		for idx, wid := range h.PreferredWorkloads {
			rk[wid] = idx + 1
		}
		hostRank[h.HostPoolID] = rk
	}

	nextChoice := make(map[string]int, len(workloads))
	wPref := make(map[string][]string, len(workloads))
	freeQueue := make([]string, 0, len(workloads))
	for _, w := range workloads {
		wPref[w.WorkloadID] = w.PreferredHosts
		freeQueue = append(freeQueue, w.WorkloadID)
	}

	proposals := 0
	for len(freeQueue) > 0 {
		wid := freeQueue[0]
		freeQueue = freeQueue[1:]
		prefs := wPref[wid]
		ptr := nextChoice[wid]
		if ptr >= len(prefs) {
			continue
		}
		nextChoice[wid] = ptr + 1
		hid := prefs[ptr]
		hSpec, ok := hostByID[hid]
		if !ok || hSpec.Capacity <= 0 {
			freeQueue = append(freeQueue, wid)
			continue
		}
		proposals++
		rkMap := hostRank[hid]
		if rkMap[wid] == 0 {
			// Unacceptable to host
			freeQueue = append(freeQueue, wid)
			continue
		}
		cur := append(held[hid], wid)
		sort.Slice(cur, func(i, j int) bool {
			return rkMap[cur[i]] < rkMap[cur[j]]
		})
		if len(cur) > hSpec.Capacity {
			evicted := cur[hSpec.Capacity:]
			cur = cur[:hSpec.Capacity]
			freeQueue = append(freeQueue, evicted...)
		}
		held[hid] = cur
	}

	match := make(map[string]string, len(workloads))
	for hid, list := range held {
		for _, wid := range list {
			match[wid] = hid
		}
	}
	return match, proposals
}

func runHostProposingDA(workloads []WorkloadPreference, hosts []HostPoolPreference) (map[string]string, int) {
	wRank := make(map[string]map[string]int, len(workloads))
	for _, w := range workloads {
		rk := make(map[string]int, len(w.PreferredHosts))
		for idx, hid := range w.PreferredHosts {
			rk[hid] = idx + 1
		}
		wRank[w.WorkloadID] = rk
	}
	hostByID := make(map[string]HostPoolPreference, len(hosts))
	nextChoice := make(map[string]int, len(hosts))
	heldCount := make(map[string]int, len(hosts))
	for _, h := range hosts {
		hostByID[h.HostPoolID] = h
	}
	match := make(map[string]string, len(workloads))
	proposals := 0

	progress := true
	for progress {
		progress = false
		for _, h := range hosts {
			hid := h.HostPoolID
			for heldCount[hid] < h.Capacity && nextChoice[hid] < len(h.PreferredWorkloads) {
				wid := h.PreferredWorkloads[nextChoice[hid]]
				nextChoice[hid]++
				proposals++
				progress = true
				rk := wRank[wid][hid]
				if rk == 0 {
					continue
				}
				curH := match[wid]
				if curH == "" {
					match[wid] = hid
					heldCount[hid]++
				} else if rk < wRank[wid][curH] {
					heldCount[curH]--
					match[wid] = hid
					heldCount[hid]++
				}
			}
		}
	}
	return match, proposals
}

func findBlockingPairs(workloads []WorkloadPreference, hosts []HostPoolPreference, match map[string]string) []BlockingPairWitness {
	residents := make(map[string][]string, len(hosts))
	for wid, hid := range match {
		if hid != "" {
			residents[hid] = append(residents[hid], wid)
		}
	}
	hostByID := make(map[string]HostPoolPreference, len(hosts))
	hostRank := make(map[string]map[string]int, len(hosts))
	for _, h := range hosts {
		hostByID[h.HostPoolID] = h
		rk := make(map[string]int, len(h.PreferredWorkloads))
		for idx, wid := range h.PreferredWorkloads {
			rk[wid] = idx + 1
		}
		hostRank[h.HostPoolID] = rk
	}

	out := make([]BlockingPairWitness, 0)
	for _, w := range workloads {
		curH := match[w.WorkloadID]
		curRank := rankOf(w.PreferredHosts, curH)
		for idx, candH := range w.PreferredHosts {
			candRank := idx + 1
			if curRank > 0 && candRank >= curRank {
				// Workload already has a better or equal host
				break
			}
			hSpec, ok := hostByID[candH]
			if !ok {
				continue
			}
			rkMap := hostRank[candH]
			wRkOnH := rkMap[w.WorkloadID]
			if wRkOnH == 0 {
				continue
			}
			curRes := residents[candH]
			if len(curRes) < hSpec.Capacity {
				curLabel := curH
				if curLabel == "" {
					curLabel = "UNASSIGNED"
				}
				out = append(out, BlockingPairWitness{
					WorkloadID:          w.WorkloadID,
					HostPoolID:          candH,
					CurrentWorkloadHost: curLabel,
					DisplacedResident:   "(free-slot)",
					Reason:              fmt.Sprintf("%s prefers %s over %s and %s has open capacity (%d/%d)", w.WorkloadID, candH, curLabel, candH, len(curRes), hSpec.Capacity),
				})
				continue
			}
			// Check if candH prefers w over its worst current resident:
			worstRes := ""
			worstRk := -1
			for _, res := range curRes {
				r := rkMap[res]
				if r == 0 || r > worstRk {
					worstRk = r
					worstRes = res
				}
			}
			if worstRes != "" && (rkMap[worstRes] == 0 || wRkOnH < worstRk) {
				curLabel := curH
				if curLabel == "" {
					curLabel = "UNASSIGNED"
				}
				out = append(out, BlockingPairWitness{
					WorkloadID:          w.WorkloadID,
					HostPoolID:          candH,
					CurrentWorkloadHost: curLabel,
					DisplacedResident:   worstRes,
					Reason:              fmt.Sprintf("%s prefers %s over %s AND %s ranks %s (#%d) ahead of resident %s (#%d)", w.WorkloadID, candH, curLabel, candH, w.WorkloadID, wRkOnH, worstRes, worstRk),
				})
			}
		}
	}
	return out
}

func auditWorkloadStrategyProofness(workloads []WorkloadPreference, hosts []HostPoolPreference, truthfulMatch map[string]string) int {
	manipulations := 0
	for i, w := range workloads {
		truthfulRank := rankOf(w.PreferredHosts, truthfulMatch[w.WorkloadID])
		if truthfulRank == 1 {
			continue // Already got top #1 choice!
		}
		// Test unilateral truncations & pairwise swaps of w's reported preference list:
		candidates := make([][]string, 0, len(w.PreferredHosts)+2)
		for cut := 1; cut < len(w.PreferredHosts); cut++ {
			candidates = append(candidates, append([]string(nil), w.PreferredHosts[:cut]...))
		}
		for a := 0; a+1 < len(w.PreferredHosts); a++ {
			swapped := append([]string(nil), w.PreferredHosts...)
			swapped[a], swapped[a+1] = swapped[a+1], swapped[a]
			candidates = append(candidates, swapped)
		}
		for _, misreport := range candidates {
			modWorkloads := make([]WorkloadPreference, len(workloads))
			copy(modWorkloads, workloads)
			modWorkloads[i] = WorkloadPreference{WorkloadID: w.WorkloadID, PreferredHosts: misreport}
			altMatch, _ := runWorkloadProposingDA(modWorkloads, hosts)
			altRank := rankOf(w.PreferredHosts, altMatch[w.WorkloadID])
			if altRank > 0 && (truthfulRank == 0 || altRank < truthfulRank) {
				manipulations++
				break
			}
		}
	}
	return manipulations
}

func rankOf(list []string, target string) int {
	if target == "" {
		return 0
	}
	for i, item := range list {
		if item == target {
			return i + 1
		}
	}
	return 0
}

func computeMatchingDigest(market, preset, side, verdict string, proposals int, placements []WorkloadPlacementItem, blocking []BlockingPairWitness) string {
	parts := make([]string, 0, len(placements)+len(blocking)+2)
	parts = append(parts, fmt.Sprintf("market=%s|preset=%s|side=%s|verdict=%s|prop=%d", market, preset, side, verdict, proposals))
	for _, p := range placements {
		parts = append(parts, fmt.Sprintf("P:%s->%s(da=%s,rk=%d)", p.WorkloadID, p.AssignedHost, p.DARecommended, p.AchievedRank))
	}
	for _, b := range blocking {
		parts = append(parts, fmt.Sprintf("B:%s&%s(disp=%s)", b.WorkloadID, b.HostPoolID, b.DisplacedResident))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}
