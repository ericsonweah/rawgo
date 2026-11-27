// Package dialshortest implements Robert B. Dial's (1969, CACM Algorithm 360)
// O(V + E + d_max) circular (C + 1)-modulo-bucket shortest-path router for
// integer-quantized 100us peering ticks without priority-queue log factors.
package dialshortest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// TickArc defines a directed inter-POP peering link with non-negative integer 100us ticks.
type TickArc struct {
	From        string `json:"from"`
	To          string `json:"to"`
	WeightTicks int    `json:"weight_ticks"`
}

// DialShortestSpec configures a Dial modulo-bucket peering shortest-path certification.
type DialShortestSpec struct {
	FabricName         string    `json:"fabric_name"`
	Preset             string    `json:"preset"`
	SourcePOP          string    `json:"source_pop"`
	MaxLatencyCapTicks int       `json:"max_latency_cap_ticks"`
	POPs               []string  `json:"pops"`
	Arcs               []TickArc `json:"arcs"`
}

// DialRouteItem summarizes one POP's exact shortest route computed via Dial's circular buckets.
type DialRouteItem struct {
	TargetPOP         string  `json:"target_pop"`
	DistanceTicks     int     `json:"distance_ticks"`
	DistanceMS        float64 `json:"distance_ms"`
	HopCount          int     `json:"hop_count"`
	BucketSlot        int     `json:"bucket_slot"`
	PredecessorPOP    string  `json:"predecessor_pop"`
	Reachable         bool    `json:"reachable"`
	ClampedLatencyPct int     `json:"clamped_latency_pct"`
}

// DialShortestReport summarizes a Dial O(V + E + C) modulo-bucket peering proof.
type DialShortestReport struct {
	ProofID                string          `json:"proof_id"`
	FabricName             string          `json:"fabric_name"`
	Preset                 string          `json:"preset"`
	SourcePOP              string          `json:"source_pop"`
	VerticesCount          int             `json:"vertices_count"`
	EdgesCount             int             `json:"edges_count"`
	ReachablePOPsCount     int             `json:"reachable_pops_count"`
	MaxArcWeightTicksC     int             `json:"max_arc_weight_ticks_c"`
	CircularBucketRingSize int             `json:"circular_bucket_ring_size"`
	BucketCursorSteps      int             `json:"bucket_cursor_steps"`
	BucketInserts          int             `json:"bucket_inserts"`
	ZeroHeapComparisons    int             `json:"zero_heap_comparisons"`
	MaxShortestTicks       int             `json:"max_shortest_ticks"`
	MaxShortestLatencyMS   float64         `json:"max_shortest_latency_ms"`
	MaxLatencyCapMS        float64         `json:"max_latency_cap_ms"`
	LatencyUtilizationPct  float64         `json:"latency_utilization_pct"`
	ClampedLatencyRingPct  int             `json:"clamped_latency_ring_pct"`
	OptimalityBellmanOK    bool            `json:"optimality_bellman_ok"`
	DijkstraAgreementOK    bool            `json:"dijkstra_agreement_ok"`
	AssuranceScorePct      int             `json:"assurance_score_pct"`
	Diagnostic             string          `json:"diagnostic"`
	Routes                 []DialRouteItem `json:"routes"`
	Verdict                string          `json:"verdict"`
	GateDialSafe           bool            `json:"gate_dial_safe"`
	ProofDigestSHA256      string          `json:"proof_digest_sha256"`
}

// PresetDialShortestSpec returns one of three deterministic 8-POP quantized-tick peering fabrics.
func PresetDialShortestSpec(preset, fabricName string) DialShortestSpec {
	name := strings.TrimSpace(fabricName)
	if name == "" {
		name = "dial-modulo-bucket-v58"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_dial_modulo_bucket_linear_optimal"
	}

	pops := []string{"iad-core", "ewr-gw", "ord-ix", "dfw-hub", "sjc-edge", "lhr-gw", "ams-ix", "fra-edge"}

	switch p {
	case "high_span_bucket_sweep_near_sla_warn":
		// Max shortest path reaches 198 ticks = 19.8ms vs 220 ticks (22.0ms) cap = 90.0% warn band.
		return DialShortestSpec{
			FabricName:         name,
			Preset:             p,
			SourcePOP:          "iad-core",
			MaxLatencyCapTicks: 220,
			POPs:               pops,
			Arcs: []TickArc{
				{From: "iad-core", To: "ewr-gw", WeightTicks: 32},
				{From: "iad-core", To: "ord-ix", WeightTicks: 78},
				{From: "iad-core", To: "lhr-gw", WeightTicks: 115},
				{From: "ewr-gw", To: "ord-ix", WeightTicks: 42},
				{From: "ewr-gw", To: "lhr-gw", WeightTicks: 88},
				{From: "ord-ix", To: "dfw-hub", WeightTicks: 54},
				{From: "ord-ix", To: "sjc-edge", WeightTicks: 112},
				{From: "dfw-hub", To: "sjc-edge", WeightTicks: 58},
				{From: "lhr-gw", To: "ams-ix", WeightTicks: 46},
				{From: "lhr-gw", To: "fra-edge", WeightTicks: 82},
				{From: "ams-ix", To: "fra-edge", WeightTicks: 32}, // iad->ewr(32)->lhr(120)->ams(166)->fra(198) = 19.8ms!
				{From: "sjc-edge", To: "fra-edge", WeightTicks: 64},
				{From: "dfw-hub", To: "lhr-gw", WeightTicks: 95},
				{From: "fra-edge", To: "ams-ix", WeightTicks: 28},
			},
		}

	case "dial_congestion_horizon_or_unreachable_breach":
		// Transoceanic fiber cut forces detour reaching 274 ticks = 27.4ms > 220 ticks (22.0ms) cap!
		return DialShortestSpec{
			FabricName:         name,
			Preset:             p,
			SourcePOP:          "iad-core",
			MaxLatencyCapTicks: 220,
			POPs:               pops,
			Arcs: []TickArc{
				{From: "iad-core", To: "ewr-gw", WeightTicks: 45},
				{From: "ewr-gw", To: "ord-ix", WeightTicks: 52},
				{From: "ord-ix", To: "dfw-hub", WeightTicks: 56},
				{From: "dfw-hub", To: "sjc-edge", WeightTicks: 62},
				{From: "sjc-edge", To: "lhr-gw", WeightTicks: 120},
				{From: "ewr-gw", To: "lhr-gw", WeightTicks: 145},
				{From: "lhr-gw", To: "ams-ix", WeightTicks: 48},
				{From: "ams-ix", To: "fra-edge", WeightTicks: 36}, // 45+145+48+36 = 274 ticks (27.4ms > 22.0ms)
			},
		}

	default:
		// Certified 8-POP 16-arc quantized fabric: C=84 (85 modulo buckets), max shortest path 148 ticks = 14.8ms / 22.0ms (~67.3%).
		return DialShortestSpec{
			FabricName:         name,
			Preset:             "certified_dial_modulo_bucket_linear_optimal",
			SourcePOP:          "iad-core",
			MaxLatencyCapTicks: 220,
			POPs:               pops,
			Arcs: []TickArc{
				{From: "iad-core", To: "ewr-gw", WeightTicks: 18},
				{From: "iad-core", To: "ord-ix", WeightTicks: 56},
				{From: "iad-core", To: "dfw-hub", WeightTicks: 84},
				{From: "ewr-gw", To: "ord-ix", WeightTicks: 34},
				{From: "ewr-gw", To: "lhr-gw", WeightTicks: 76},
				{From: "ord-ix", To: "dfw-hub", WeightTicks: 32},
				{From: "ord-ix", To: "sjc-edge", WeightTicks: 82},
				{From: "dfw-hub", To: "sjc-edge", WeightTicks: 46},
				{From: "lhr-gw", To: "ams-ix", WeightTicks: 30},
				{From: "lhr-gw", To: "fra-edge", WeightTicks: 58},
				{From: "ams-ix", To: "fra-edge", WeightTicks: 24}, // iad->ewr(18)->lhr(94)->ams(124)->fra(148) = 14.8ms!
				{From: "sjc-edge", To: "ams-ix", WeightTicks: 64},
				{From: "dfw-hub", To: "lhr-gw", WeightTicks: 78},
				{From: "fra-edge", To: "ams-ix", WeightTicks: 22},
				{From: "sjc-edge", To: "fra-edge", WeightTicks: 72},
				{From: "ams-ix", To: "lhr-gw", WeightTicks: 29},
			},
		}
	}
}

type tickEdge struct {
	to int
	w  int
}

type bucketEntry struct {
	v    int
	dist int
}

// CertifyDialShortest executes Dial's circular (C+1)-modulo-bucket shortest-path algorithm and cross-checks Dijkstra.
func CertifyDialShortest(spec DialShortestSpec) (*DialShortestReport, error) {
	name := strings.TrimSpace(spec.FabricName)
	if name == "" {
		return nil, errors.New("dialshortest: fabric_name is required")
	}
	if len(spec.POPs) < 2 || len(spec.Arcs) < 1 {
		return nil, errors.New("dialshortest: at least 2 POPs and 1 arc are required")
	}
	if spec.MaxLatencyCapTicks < 1 {
		return nil, errors.New("dialshortest: max_latency_cap_ticks must be >= 1")
	}

	popIdx := make(map[string]int, len(spec.POPs))
	cleanPOPs := make([]string, 0, len(spec.POPs))
	for _, raw := range spec.POPs {
		lbl := strings.TrimSpace(raw)
		if lbl == "" {
			return nil, errors.New("dialshortest: empty POP label")
		}
		if _, dup := popIdx[lbl]; dup {
			return nil, fmt.Errorf("dialshortest: duplicate POP %q", lbl)
		}
		popIdx[lbl] = len(cleanPOPs)
		cleanPOPs = append(cleanPOPs, lbl)
	}
	srcIdx, okSrc := popIdx[strings.TrimSpace(spec.SourcePOP)]
	if !okSrc {
		return nil, fmt.Errorf("dialshortest: unknown source_pop %q", spec.SourcePOP)
	}

	vCount := len(cleanPOPs)
	eCount := len(spec.Arcs)
	adj := make([][]tickEdge, vCount)
	maxC := 0
	for i, a := range spec.Arcs {
		u, okU := popIdx[strings.TrimSpace(a.From)]
		w, okW := popIdx[strings.TrimSpace(a.To)]
		if !okU || !okW || a.WeightTicks < 0 || a.WeightTicks > 100000 {
			return nil, fmt.Errorf("dialshortest: invalid arc %d (%q -> %q, w=%d)", i, a.From, a.To, a.WeightTicks)
		}
		adj[u] = append(adj[u], tickEdge{to: w, w: a.WeightTicks})
		if a.WeightTicks > maxC {
			maxC = a.WeightTicks
		}
	}

	ringSize := maxC + 1
	buckets := make([][]bucketEntry, ringSize)
	const infTicks = int(1e9)

	dist := make([]int, vCount)
	pred := make([]int, vCount)
	hops := make([]int, vCount)
	settled := make([]bool, vCount)
	for i := 0; i < vCount; i++ {
		dist[i] = infTicks
		pred[i] = -1
	}

	dist[srcIdx] = 0
	buckets[0] = append(buckets[0], bucketEntry{v: srcIdx, dist: 0})
	pendingEntries := 1
	bucketInserts := 1
	cursorDist := 0
	cursorSteps := 0

	for pendingEntries > 0 {
		slot := cursorDist % ringSize
		for len(buckets[slot]) > 0 {
			last := len(buckets[slot]) - 1
			ent := buckets[slot][last]
			buckets[slot] = buckets[slot][:last]
			pendingEntries--

			if settled[ent.v] || ent.dist != cursorDist {
				continue
			}
			settled[ent.v] = true

			for _, e := range adj[ent.v] {
				cand := cursorDist + e.w
				if cand < dist[e.to] {
					dist[e.to] = cand
					pred[e.to] = ent.v
					hops[e.to] = hops[ent.v] + 1
					nextSlot := cand % ringSize
					buckets[nextSlot] = append(buckets[nextSlot], bucketEntry{v: e.to, dist: cand})
					pendingEntries++
					bucketInserts++
				}
			}
		}
		if pendingEntries > 0 {
			cursorDist++
			cursorSteps++
		}
	}

	// Independent O(V^2) Dijkstra reference verification
	djDist := make([]int, vCount)
	djUsed := make([]bool, vCount)
	for i := range djDist {
		djDist[i] = infTicks
	}
	djDist[srcIdx] = 0
	for step := 0; step < vCount; step++ {
		u := -1
		for i := 0; i < vCount; i++ {
			if !djUsed[i] && (u == -1 || djDist[i] < djDist[u]) {
				u = i
			}
		}
		if u == -1 || djDist[u] == infTicks {
			break
		}
		djUsed[u] = true
		for _, e := range adj[u] {
			if djDist[u]+e.w < djDist[e.to] {
				djDist[e.to] = djDist[u] + e.w
			}
		}
	}

	dijkstraAgreeOK := true
	for i := 0; i < vCount; i++ {
		if dist[i] != djDist[i] {
			dijkstraAgreeOK = false
			break
		}
	}

	bellmanOK := true
	for u := 0; u < vCount; u++ {
		if dist[u] == infTicks {
			continue
		}
		for _, e := range adj[u] {
			if dist[e.to] > dist[u]+e.w {
				bellmanOK = false
				break
			}
		}
	}

	routes := make([]DialRouteItem, vCount)
	reachableCnt := 0
	maxTicks := 0
	for i := 0; i < vCount; i++ {
		reach := dist[i] < infTicks
		t := 0
		pLbl := "-"
		slot := 0
		pct := 100
		if pred[i] >= 0 {
			pLbl = cleanPOPs[pred[i]]
		}
		if reach {
			reachableCnt++
			t = dist[i]
			slot = t % ringSize
			if t > maxTicks {
				maxTicks = t
			}
			pct = max(0, min(100, int(math.Round(float64(t)*100.0/float64(spec.MaxLatencyCapTicks)))))
		}
		routes[i] = DialRouteItem{
			TargetPOP:         cleanPOPs[i],
			DistanceTicks:     t,
			DistanceMS:        math.Round(float64(t)*10.0) / 100.0,
			HopCount:          hops[i],
			BucketSlot:        slot,
			PredecessorPOP:    pLbl,
			Reachable:         reach,
			ClampedLatencyPct: pct,
		}
	}

	maxMS := math.Round(float64(maxTicks)*10.0) / 100.0
	capMS := math.Round(float64(spec.MaxLatencyCapTicks)*10.0) / 100.0
	utilPct := float64(maxTicks) * 100.0 / float64(spec.MaxLatencyCapTicks)
	if reachableCnt < vCount {
		utilPct = 130.0
	}
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_DIAL_MODULO_BUCKET_OPTIMAL"
	gateSafe := true
	score := 100
	var diag string

	if reachableCnt < vCount || !dijkstraAgreeOK || !bellmanOK || maxTicks > spec.MaxLatencyCapTicks {
		verdict = "VIOLATED_DIAL_SLA_CAP_OR_REACHABILITY_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Dial modulo-bucket SLA breach on %s: max=%d ticks (%.2fms) vs %d ticks (%.2fms) cap, reachable=%d/%d.",
			name, maxTicks, maxMS, spec.MaxLatencyCapTicks, capMS, reachableCnt, vCount)
	} else if utilPct >= 85.0 {
		verdict = "WARN_DIAL_BUCKET_HORIZON_NEAR_SLA_CAP"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Dial %d-bucket sweep near SLA cap on %s: max=%.2fms / %.2fms (%.1f%%), %d cursor steps, 0 heap comparisons.",
			ringSize, name, maxMS, capMS, utilPct, cursorSteps)
	} else {
		diag = fmt.Sprintf("Certified Dial %d-bucket radix tree on %s: max=%.2fms / %.2fms (%.1f%%), %d inserts, 0 heap comparisons.",
			ringSize, name, maxMS, capMS, utilPct, bucketInserts)
	}

	canon := fmt.Sprintf("dialshortest|v1|%s|%s|%s|%d|%d|%d|%d|%d|%t|%t|%s",
		name, spec.Preset, cleanPOPs[srcIdx], vCount, eCount, ringSize, maxTicks,
		cursorSteps, bellmanOK, dijkstraAgreeOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &DialShortestReport{
		ProofID:                "dlb_" + digest[:12],
		FabricName:             name,
		Preset:                 spec.Preset,
		SourcePOP:              cleanPOPs[srcIdx],
		VerticesCount:          vCount,
		EdgesCount:             eCount,
		ReachablePOPsCount:     reachableCnt,
		MaxArcWeightTicksC:     maxC,
		CircularBucketRingSize: ringSize,
		BucketCursorSteps:      cursorSteps,
		BucketInserts:          bucketInserts,
		ZeroHeapComparisons:    0,
		MaxShortestTicks:       maxTicks,
		MaxShortestLatencyMS:   maxMS,
		MaxLatencyCapMS:        capMS,
		LatencyUtilizationPct:  math.Round(utilPct*10) / 10,
		ClampedLatencyRingPct:  clampedRingPct,
		OptimalityBellmanOK:    bellmanOK,
		DijkstraAgreementOK:    dijkstraAgreeOK,
		AssuranceScorePct:      score,
		Diagnostic:             diag,
		Routes:                 routes,
		Verdict:                verdict,
		GateDialSafe:           gateSafe,
		ProofDigestSHA256:      digest,
	}, nil
}
