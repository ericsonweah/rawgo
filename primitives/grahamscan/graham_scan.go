// Package grahamscan implements O(n log n) Graham Scan polar-angle monotone-stack
// 2D convex hull certification and lower-left latency-loss Pareto frontier extraction
// across multi-POP transit peering telemetry.
package grahamscan

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
)

// GrahamLinkPoint represents one candidate transit peering link in (LatencyMS, LossBps) space.
type GrahamLinkPoint struct {
	LinkName  string  `json:"link_name"`
	LatencyMS float64 `json:"latency_ms"`
	LossBps   float64 `json:"loss_bps"`
}

// GrahamScanSpec defines a multi-POP peering link geometry and SLA envelope.
type GrahamScanSpec struct {
	EnvelopeName    string            `json:"envelope_name"`
	Preset          string            `json:"preset,omitempty"`
	Links           []GrahamLinkPoint `json:"links"`
	LatencySLACapMS float64           `json:"latency_sla_cap_ms"`
	LossSLACapBps   float64           `json:"loss_sla_cap_bps"`
}

// GrahamHullVertexItem captures an extreme vertex on the CCW Graham convex hull or Pareto frontier.
type GrahamHullVertexItem struct {
	LinkName           string  `json:"link_name"`
	LatencyMS          float64 `json:"latency_ms"`
	LossBps            float64 `json:"loss_bps"`
	PolarAngleDeg      float64 `json:"polar_angle_deg"`
	IsExtremeHullPoint bool    `json:"is_extreme_hull_point"`
	IsParetoOptimal    bool    `json:"is_pareto_optimal"`
	MeetsSLAEnvelope   bool    `json:"meets_sla_envelope"`
	ClampedSLAUtilPct  int     `json:"clamped_sla_util_pct"`
}

// GrahamScanReport contains the machine-checkable Graham Scan CCW hull and Pareto envelope certificate.
type GrahamScanReport struct {
	ProofID                     string                 `json:"proof_id"`
	EnvelopeName                string                 `json:"envelope_name"`
	Preset                      string                 `json:"preset"`
	InputLinksCount             int                    `json:"input_links_count"`
	HullVerticesCount           int                    `json:"hull_vertices_count"`
	InteriorLinksCount          int                    `json:"interior_links_count"`
	CollinearPrunedCount        int                    `json:"collinear_pruned_count"`
	RightTurnPopsCount          int                    `json:"right_turn_pops_count"`
	ParetoFrontierCount         int                    `json:"pareto_frontier_count"`
	SLACompliantParetoCount     int                    `json:"sla_compliant_pareto_count"`
	AnchorPivotLink             string                 `json:"anchor_pivot_link"`
	BestParetoLink              string                 `json:"best_pareto_link"`
	BestParetoLatencyMS         float64                `json:"best_pareto_latency_ms"`
	BestParetoLossBps           float64                `json:"best_pareto_loss_bps"`
	ShoelaceHullArea            float64                `json:"shoelace_hull_area"`
	HullPerimeter               float64                `json:"hull_perimeter"`
	MinTurnCrossProduct         float64                `json:"min_turn_cross_product"`
	LatencySLACapMS             float64                `json:"latency_sla_cap_ms"`
	LossSLACapBps               float64                `json:"loss_sla_cap_bps"`
	BestFrontierUtilizationPct  float64                `json:"best_frontier_utilization_pct"`
	ClampedEnvelopeRingPct      int                    `json:"clamped_envelope_ring_pct"`
	StrictCCWHullVerified       bool                   `json:"strict_ccw_hull_verified"`
	AllPointsContainedVerified  bool                   `json:"all_points_contained_verified"`
	ParetoSLAFeasibleVerified   bool                   `json:"pareto_sla_feasible_verified"`
	AssuranceScorePct           int                    `json:"assurance_score_pct"`
	Diagnostic                  string                 `json:"diagnostic"`
	HullAndFrontierItems        []GrahamHullVertexItem `json:"hull_and_frontier_items"`
	Verdict                     string                 `json:"verdict"`
	GateGrahamHullSafe          bool                   `json:"gate_graham_hull_safe"`
	ProofDigestSHA256           string                 `json:"proof_digest_sha256"`
}

func cross2D(o, a, b GrahamLinkPoint) float64 {
	return (a.LatencyMS-o.LatencyMS)*(b.LossBps-o.LossBps) - (a.LossBps-o.LossBps)*(b.LatencyMS-o.LatencyMS)
}

func distSq2D(a, b GrahamLinkPoint) float64 {
	dx := a.LatencyMS - b.LatencyMS
	dy := a.LossBps - b.LossBps
	return dx*dx + dy*dy
}

// PresetGrahamScanSpec returns deterministic multi-POP peering link clouds.
func PresetGrahamScanSpec(preset, envelopeName string) GrahamScanSpec {
	name := envelopeName
	if name == "" {
		name = "graham-pareto-peering-v50"
	}
	switch preset {
	case "collinear_boundary_tight_pareto_warn":
		// Valid convex hull with 2 collinear boundary points along LossBps=19.0
		// and best Pareto frontier link at 32.0ms vs 35.0ms SLA cap (91.4% >= 86%).
		return GrahamScanSpec{
			EnvelopeName: name,
			Preset:       preset,
			Links: []GrahamLinkPoint{
				{LinkName: "iad_edge_tight_01", LatencyMS: 32.0, LossBps: 19.0},
				{LinkName: "ord_collinear_02", LatencyMS: 42.0, LossBps: 19.0},
				{LinkName: "dfw_collinear_03", LatencyMS: 52.0, LossBps: 19.0},
				{LinkName: "sjc_outer_04", LatencyMS: 58.0, LossBps: 34.0},
				{LinkName: "sea_outer_05", LatencyMS: 40.0, LossBps: 42.0},
				{LinkName: "ewr_west_06", LatencyMS: 31.5, LossBps: 31.0},
				{LinkName: "atl_mid_07", LatencyMS: 44.0, LossBps: 27.0},
				{LinkName: "den_mid_08", LatencyMS: 46.0, LossBps: 33.0},
				{LinkName: "mia_collinear_09", LatencyMS: 37.0, LossBps: 19.0},
			},
			LatencySLACapMS: 35.0,
			LossSLACapBps:   22.0,
		}
	case "degenerate_collinear_or_sla_envelope_breach":
		// All 6 links lie on a single degraded collinear ray well above SLA caps.
		return GrahamScanSpec{
			EnvelopeName: name,
			Preset:       preset,
			Links: []GrahamLinkPoint{
				{LinkName: "deg_pop_01", LatencyMS: 50.0, LossBps: 28.0},
				{LinkName: "deg_pop_02", LatencyMS: 54.0, LossBps: 30.0},
				{LinkName: "deg_pop_03", LatencyMS: 58.0, LossBps: 32.0},
				{LinkName: "deg_pop_04", LatencyMS: 62.0, LossBps: 34.0},
				{LinkName: "deg_pop_05", LatencyMS: 66.0, LossBps: 36.0},
				{LinkName: "deg_pop_06", LatencyMS: 70.0, LossBps: 38.0},
			},
			LatencySLACapMS: 35.0,
			LossSLACapBps:   20.0,
		}
	default:
		if preset == "" {
			preset = "certified_graham_hull_pareto_envelope_safe"
		}
		return GrahamScanSpec{
			EnvelopeName: name,
			Preset:       preset,
			Links: []GrahamLinkPoint{
				{LinkName: "iad_direct_01", LatencyMS: 12.0, LossBps: 14.0},
				{LinkName: "ord_fiber_02", LatencyMS: 15.0, LossBps: 6.0},
				{LinkName: "ewr_wave_03", LatencyMS: 24.0, LossBps: 3.0},
				{LinkName: "atl_metro_04", LatencyMS: 42.0, LossBps: 5.0},
				{LinkName: "dfw_core_05", LatencyMS: 48.0, LossBps: 22.0},
				{LinkName: "den_west_06", LatencyMS: 30.0, LossBps: 32.0},
				{LinkName: "ash_peering_07", LatencyMS: 14.0, LossBps: 26.0},
				{LinkName: "cmh_inner_08", LatencyMS: 25.0, LossBps: 15.0},
				{LinkName: "pit_inner_09", LatencyMS: 32.0, LossBps: 18.0},
			},
			LatencySLACapMS: 36.0,
			LossSLACapBps:   22.0,
		}
	}
}

// CertifyGrahamScanHull executes O(n log n) Graham Scan convex hull construction,
// verifies CCW half-plane containment, and extracts the lower-left Pareto frontier.
func CertifyGrahamScanHull(spec GrahamScanSpec) (*GrahamScanReport, error) {
	k := len(spec.Links)
	if k < 3 {
		return nil, errors.New("grahamscan: at least 3 transit links are required")
	}
	if spec.LatencySLACapMS <= 0 || spec.LossSLACapBps <= 0 {
		return nil, errors.New("grahamscan: latency_sla_cap_ms and loss_sla_cap_bps must be positive")
	}
	for i, pt := range spec.Links {
		if math.IsNaN(pt.LatencyMS) || math.IsInf(pt.LatencyMS, 0) || math.IsNaN(pt.LossBps) || math.IsInf(pt.LossBps, 0) {
			return nil, fmt.Errorf("grahamscan: non-finite coordinates on link %d", i)
		}
	}

	pts := make([]GrahamLinkPoint, k)
	copy(pts, spec.Links)

	// Step 1: Anchor pivot P0 = lowest LossBps (y), tie-breaking by lowest LatencyMS (x)
	pivIdx := 0
	for i := 1; i < k; i++ {
		if pts[i].LossBps < pts[pivIdx].LossBps || (math.Abs(pts[i].LossBps-pts[pivIdx].LossBps) <= 1e-12 && pts[i].LatencyMS < pts[pivIdx].LatencyMS) {
			pivIdx = i
		}
	}
	pts[0], pts[pivIdx] = pts[pivIdx], pts[0]
	pivot := pts[0]

	// Step 2: Polar-angle sort around pivot using signed cross product
	rest := pts[1:]
	sort.Slice(rest, func(i, j int) bool {
		cr := cross2D(pivot, rest[i], rest[j])
		if math.Abs(cr) > 1e-9 {
			return cr > 0
		}
		return distSq2D(pivot, rest[i]) < distSq2D(pivot, rest[j])
	})

	// Prune radial collinear duplicates keeping the farthest extreme candidate along each ray
	filtered := make([]GrahamLinkPoint, 0, k)
	filtered = append(filtered, pivot)
	collinearPruned := 0
	for i := 0; i < len(rest); {
		j := i
		for j+1 < len(rest) && math.Abs(cross2D(pivot, rest[i], rest[j+1])) <= 1e-9 {
			collinearPruned++
			j++
		}
		if distSq2D(pivot, rest[j]) > 1e-18 {
			filtered = append(filtered, rest[j])
		} else {
			collinearPruned++
		}
		i = j + 1
	}

	// Step 3: Monotone CCW Graham stack sweep
	stack := make([]GrahamLinkPoint, 0, len(filtered))
	rightTurnPops := 0
	for _, cand := range filtered {
		for len(stack) >= 2 {
			cr := cross2D(stack[len(stack)-2], stack[len(stack)-1], cand)
			if cr > 1e-9 {
				break
			}
			if math.Abs(cr) <= 1e-9 {
				collinearPruned++
			} else {
				rightTurnPops++
			}
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, cand)
	}

	// Step 4: Verify strict CCW turns, Shoelace area, perimeter, and half-plane containment
	hLen := len(stack)
	strictCCW := hLen >= 3
	minTurnCross := 0.0
	if hLen >= 3 {
		minTurnCross = math.Inf(1)
		for i := 0; i < hLen; i++ {
			a := stack[i]
			b := stack[(i+1)%hLen]
			c := stack[(i+2)%hLen]
			cr := cross2D(a, b, c)
			if cr < minTurnCross {
				minTurnCross = cr
			}
			if cr <= 1e-9 {
				strictCCW = false
			}
		}
	}

	shoelaceSum := 0.0
	perimeter := 0.0
	if hLen >= 2 {
		for i := 0; i < hLen; i++ {
			a := stack[i]
			b := stack[(i+1)%hLen]
			shoelaceSum += a.LatencyMS*b.LossBps - b.LatencyMS*a.LossBps
			perimeter += math.Sqrt(distSq2D(a, b))
		}
	}
	area := 0.5 * math.Abs(shoelaceSum)
	if hLen < 3 {
		area = 0.0
	}

	allContained := hLen >= 3
	if hLen >= 3 {
		for _, q := range spec.Links {
			for i := 0; i < hLen; i++ {
				a := stack[i]
				b := stack[(i+1)%hLen]
				if cross2D(a, b, q) < -1e-7 {
					allContained = false
					break
				}
			}
			if !allContained {
				break
			}
		}
	}

	// Step 5: Lower-left (LatencyMS, LossBps) Pareto frontier extraction
	hullSet := make(map[string]bool, hLen)
	for _, hv := range stack {
		hullSet[hv.LinkName] = true
	}

	paretoSet := make(map[string]bool)
	paretoCount := 0
	slaParetoCount := 0
	bestLink := spec.Links[0]
	bestUtil := math.Inf(1)

	for i, p := range spec.Links {
		dominated := false
		for j, q := range spec.Links {
			if i == j {
				continue
			}
			if q.LatencyMS <= p.LatencyMS+1e-12 && q.LossBps <= p.LossBps+1e-12 &&
				(q.LatencyMS < p.LatencyMS-1e-12 || q.LossBps < p.LossBps-1e-12) {
				dominated = true
				break
			}
		}
		if !dominated {
			paretoSet[p.LinkName] = true
			paretoCount++
			latU := (p.LatencyMS / spec.LatencySLACapMS) * 100.0
			lossU := (p.LossBps / spec.LossSLACapBps) * 100.0
			u := math.Max(latU, lossU)
			if p.LatencyMS <= spec.LatencySLACapMS && p.LossBps <= spec.LossSLACapBps {
				slaParetoCount++
			}
			if u < bestUtil {
				bestUtil = u
				bestLink = p
			}
		}
	}
	if math.IsInf(bestUtil, 1) {
		bestUtil = 100.0
	}

	items := make([]GrahamHullVertexItem, 0, k)
	// Emit CCW hull vertices first in polar order, then any non-hull Pareto points
	emitted := make(map[string]bool, k)
	appendItem := func(pt GrahamLinkPoint) {
		if emitted[pt.LinkName] {
			return
		}
		emitted[pt.LinkName] = true
		ang := 0.0
		if pt.LinkName != pivot.LinkName {
			ang = math.Atan2(pt.LossBps-pivot.LossBps, pt.LatencyMS-pivot.LatencyMS) * 180.0 / math.Pi
		}
		u := math.Max((pt.LatencyMS/spec.LatencySLACapMS)*100.0, (pt.LossBps/spec.LossSLACapBps)*100.0)
		items = append(items, GrahamHullVertexItem{
			LinkName:           pt.LinkName,
			LatencyMS:          pt.LatencyMS,
			LossBps:            pt.LossBps,
			PolarAngleDeg:      ang,
			IsExtremeHullPoint: hullSet[pt.LinkName],
			IsParetoOptimal:    paretoSet[pt.LinkName],
			MeetsSLAEnvelope:   pt.LatencyMS <= spec.LatencySLACapMS && pt.LossBps <= spec.LossSLACapBps,
			ClampedSLAUtilPct:  max(4, min(100, int(math.Round(u)))),
		})
	}
	for _, hv := range stack {
		appendItem(hv)
	}
	for _, pt := range spec.Links {
		if paretoSet[pt.LinkName] {
			appendItem(pt)
		}
	}

	ringPct := max(0, min(100, int(math.Round(bestUtil))))
	paretoSLAOK := slaParetoCount >= 1

	verdict := "CERTIFIED_GRAHAM_HULL_PARETO_FRONTIER_SAFE"
	gateSafe := true
	score := 98
	diag := fmt.Sprintf("Graham Scan CCW hull & Pareto envelope certified: %d/%d extreme vertices, area=%.1f, SLA Pareto links=%d/%d, best=%s (%.1fms, %.1fbps, %.1f%% of SLA).",
		hLen, k, area, slaParetoCount, paretoCount, bestLink.LinkName, bestLink.LatencyMS, bestLink.LossBps, bestUtil)

	if !strictCCW || !allContained || area <= 1e-6 || !paretoSLAOK {
		verdict = "VIOLATED_DEGENERATE_HULL_OR_SLA_ENVELOPE_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Graham Scan envelope breach: hull_vertices=%d, strict_ccw=%v, area=%.2f, sla_pareto_links=%d, best_util=%.1f%%.",
			hLen, strictCCW, area, slaParetoCount, bestUtil)
	} else if collinearPruned > 0 || bestUtil >= 86.0 {
		verdict = "WARN_COLLINEAR_BOUNDARY_OR_PARETO_TIGHT"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Graham Scan hull certified with collinear/tight-SLA warning: collinear_pruned=%d, best=%s (%.1f%% of SLA cap), area=%.1f.",
			collinearPruned, bestLink.LinkName, bestUtil, area)
	}

	name := spec.EnvelopeName
	if name == "" {
		name = "graham-pareto-peering"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("grahamscan|%s|%s|%d|%d|%d|%d|%.4f|%.4f|%.2f|%s",
		name, preset, k, hLen, collinearPruned, slaParetoCount, area, perimeter, bestUtil, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &GrahamScanReport{
		ProofID:                    "grs_" + digest[:12],
		EnvelopeName:               name,
		Preset:                     preset,
		InputLinksCount:            k,
		HullVerticesCount:          hLen,
		InteriorLinksCount:         max(0, k-hLen),
		CollinearPrunedCount:       collinearPruned,
		RightTurnPopsCount:         rightTurnPops,
		ParetoFrontierCount:        paretoCount,
		SLACompliantParetoCount:    slaParetoCount,
		AnchorPivotLink:            pivot.LinkName,
		BestParetoLink:             bestLink.LinkName,
		BestParetoLatencyMS:        bestLink.LatencyMS,
		BestParetoLossBps:          bestLink.LossBps,
		ShoelaceHullArea:           area,
		HullPerimeter:              perimeter,
		MinTurnCrossProduct:        minTurnCross,
		LatencySLACapMS:            spec.LatencySLACapMS,
		LossSLACapBps:              spec.LossSLACapBps,
		BestFrontierUtilizationPct: bestUtil,
		ClampedEnvelopeRingPct:     ringPct,
		StrictCCWHullVerified:      strictCCW,
		AllPointsContainedVerified: allContained,
		ParetoSLAFeasibleVerified:  paretoSLAOK,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		HullAndFrontierItems:       items,
		Verdict:                    verdict,
		GateGrahamHullSafe:         gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
