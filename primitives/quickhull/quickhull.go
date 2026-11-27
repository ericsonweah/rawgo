package quickhull

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// QuickhullSample represents one multi-POP peering observation (LatencyMS, JitterMS).
type QuickhullSample struct {
	SampleLabel string  `json:"sample_label"`
	LatencyMS   float64 `json:"latency_ms"`
	JitterMS    float64 `json:"jitter_ms"`
}

// QuickhullSpec configures Barber-Dobkin-Huhdanpaa Quickhull farthest-apex peering hull certification.
type QuickhullSpec struct {
	CloudName       string            `json:"cloud_name"`
	Preset          string            `json:"preset"`
	Samples         []QuickhullSample `json:"samples"`
	MaxLatencyCapMS float64           `json:"max_latency_cap_ms"`
	MaxJitterCapMS  float64           `json:"max_jitter_cap_ms"`
}

// QuickhullExtremeVertex records one counterclockwise extreme vertex discovered via Quickhull facet expansion.
type QuickhullExtremeVertex struct {
	HullOrderIndex   int     `json:"hull_order_index"`
	SampleLabel      string  `json:"sample_label"`
	DiscoveryRole    string  `json:"discovery_role"`
	LatencyMS        float64 `json:"latency_ms"`
	JitterMS         float64 `json:"jitter_ms"`
	OutgoingEdgeLen  float64 `json:"outgoing_edge_len"`
	ClampedExcursPct int     `json:"clamped_excurs_pct"`
}

// QuickhullReport summarizes Barber-Dobkin-Huhdanpaa Quickhull farthest-point halfspace-partition certification.
type QuickhullReport struct {
	ProofID                     string                   `json:"proof_id"`
	CloudName                   string                   `json:"cloud_name"`
	Preset                      string                   `json:"preset"`
	TotalSamplesN               int                      `json:"total_samples_n"`
	HullVerticesH               int                      `json:"hull_vertices_h"`
	RecursiveFacetCalls         int                      `json:"recursive_facet_calls"`
	FarthestApexSelections      int                      `json:"farthest_apex_selections"`
	TriangleInteriorPrunedCount int                      `json:"triangle_interior_pruned_count"`
	MaxRecursionDepth           int                      `json:"max_recursion_depth"`
	MaxHullLatencyMS            float64                  `json:"max_hull_latency_ms"`
	MaxHullJitterMS             float64                  `json:"max_hull_jitter_ms"`
	MaxLatencyCapMS             float64                  `json:"max_latency_cap_ms"`
	MaxJitterCapMS              float64                  `json:"max_jitter_cap_ms"`
	ShoelaceHullArea            float64                  `json:"shoelace_hull_area"`
	HullPerimeter               float64                  `json:"hull_perimeter"`
	EnvelopeUtilizationPct      float64                  `json:"envelope_utilization_pct"`
	ClampedEnvelopeRingPct      int                      `json:"clamped_envelope_ring_pct"`
	AllPointsEnclosedOK         bool                     `json:"all_points_enclosed_ok"`
	StrictCCWHullOK             bool                     `json:"strict_ccw_hull_ok"`
	FacetOutwardNormalsOK       bool                     `json:"facet_outward_normals_ok"`
	AssuranceScorePct           int                      `json:"assurance_score_pct"`
	Diagnostic                  string                   `json:"diagnostic"`
	ExtremeVertices             []QuickhullExtremeVertex `json:"extreme_vertices"`
	Verdict                     string                   `json:"verdict"`
	GateQuickhullSafe           bool                     `json:"gate_quickhull_safe"`
	ProofDigestSHA256           string                   `json:"proof_digest_sha256"`
}

// PresetQuickhullSpec returns deterministic 20-sample clouds for Barber-Dobkin-Huhdanpaa Quickhull certification.
func PresetQuickhullSpec(preset, name string) QuickhullSpec {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "quickhull-apex-peering-v56"
	}
	cleanPreset := strings.TrimSpace(preset)
	if cleanPreset == "" {
		cleanPreset = "certified_quickhull_farthest_apex_safe"
	}

	base := []QuickhullSample{
		{SampleLabel: "qh_west_anchor", LatencyMS: 9.8, JitterMS: 1.7},
		{SampleLabel: "qh_south_trough", LatencyMS: 18.6, JitterMS: 0.7},
		{SampleLabel: "qh_southeast_knee", LatencyMS: 27.1, JitterMS: 1.5},
		{SampleLabel: "qh_east_anchor", LatencyMS: 29.0, JitterMS: 3.3},
		{SampleLabel: "qh_north_apex", LatencyMS: 20.4, JitterMS: 4.8},
		{SampleLabel: "qh_northwest_ridge", LatencyMS: 11.9, JitterMS: 4.2},
		// 14 interior points eliminated inside Quickhull triangle partitions:
		{SampleLabel: "qh_inner_iad_01", LatencyMS: 13.8, JitterMS: 2.3},
		{SampleLabel: "qh_inner_iad_02", LatencyMS: 15.2, JitterMS: 2.8},
		{SampleLabel: "qh_inner_ord_03", LatencyMS: 16.5, JitterMS: 1.8},
		{SampleLabel: "qh_inner_ord_04", LatencyMS: 17.9, JitterMS: 3.2},
		{SampleLabel: "qh_inner_dfw_05", LatencyMS: 19.2, JitterMS: 2.4},
		{SampleLabel: "qh_inner_sjc_06", LatencyMS: 20.8, JitterMS: 1.7},
		{SampleLabel: "qh_inner_sea_07", LatencyMS: 22.1, JitterMS: 3.0},
		{SampleLabel: "qh_inner_fra_08", LatencyMS: 23.5, JitterMS: 2.5},
		{SampleLabel: "qh_inner_ams_09", LatencyMS: 24.7, JitterMS: 2.9},
		{SampleLabel: "qh_inner_lhr_10", LatencyMS: 25.6, JitterMS: 2.0},
		{SampleLabel: "qh_inner_cdg_11", LatencyMS: 17.0, JitterMS: 3.6},
		{SampleLabel: "qh_inner_mad_12", LatencyMS: 13.1, JitterMS: 2.9},
		{SampleLabel: "qh_inner_zrh_13", LatencyMS: 22.6, JitterMS: 3.5},
		{SampleLabel: "qh_inner_nrt_14", LatencyMS: 26.0, JitterMS: 2.6},
	}

	switch cleanPreset {
	case "farthest_apex_flare_near_sla_warn":
		flare := make([]QuickhullSample, len(base))
		copy(flare, base)
		flare[3] = QuickhullSample{SampleLabel: "qh_flare_east_apex", LatencyMS: 38.4, JitterMS: 4.0}
		flare[2] = QuickhullSample{SampleLabel: "qh_southeast_knee", LatencyMS: 30.8, JitterMS: 1.4}
		return QuickhullSpec{
			CloudName:       cleanName,
			Preset:          cleanPreset,
			Samples:         flare,
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	case "quickhull_outlier_apex_sla_breach":
		burst := make([]QuickhullSample, len(base))
		copy(burst, base)
		burst[3] = QuickhullSample{SampleLabel: "qh_route_flap_apex", LatencyMS: 54.5, JitterMS: 10.6}
		return QuickhullSpec{
			CloudName:       cleanName,
			Preset:          cleanPreset,
			Samples:         burst,
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	default:
		return QuickhullSpec{
			CloudName:       cleanName,
			Preset:          "certified_quickhull_farthest_apex_safe",
			Samples:         base,
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	}
}

type qhPoint struct {
	idx   int
	label string
	x     float64
	y     float64
	role  string
}

type qhStats struct {
	facetCalls     int
	apexSelections int
	interiorPruned int
	maxDepth       int
}

func qhCross(a, b, c qhPoint) float64 {
	return (b.x-a.x)*(c.y-a.y) - (b.y-a.y)*(c.x-a.x)
}

// findHull recursively expands directed facet (a -> b) against candidate points strictly to the left of (a -> b),
// appending vertices in counterclockwise order along (a -> ... -> b) (excluding a, including b at caller).
func findHull(a, b qhPoint, pts []qhPoint, depth int, st *qhStats, out *[]qhPoint) {
	st.facetCalls++
	if depth > st.maxDepth {
		st.maxDepth = depth
	}
	if len(pts) == 0 {
		return
	}

	// Pick farthest point c maximizing signed area cross(a, b, c) (tie-breaking by max apex angle / lexicographic).
	bestIdx := -1
	bestArea := -1.0
	for i, p := range pts {
		cr := qhCross(a, b, p)
		if cr > bestArea+1e-12 {
			bestArea = cr
			bestIdx = i
		}
	}
	if bestIdx < 0 || bestArea <= 1e-11 {
		st.interiorPruned += len(pts)
		return
	}

	st.apexSelections++
	apex := pts[bestIdx]
	apex.role = "FARTHEST_FACET_APEX"

	var leftAC []qhPoint
	var leftCB []qhPoint
	for i, p := range pts {
		if i == bestIdx {
			continue
		}
		if qhCross(a, apex, p) > 1e-11 {
			leftAC = append(leftAC, p)
		} else if qhCross(apex, b, p) > 1e-11 {
			leftCB = append(leftCB, p)
		} else {
			// Strictly inside or on triangle (a, apex, b): pruned immediately!
			st.interiorPruned++
		}
	}

	// Note: walking counterclockwise around the exterior:
	// If (a -> b) has exterior on its LEFT, then points left of (a -> b) lie outside (a -> b).
	// Wait: if exterior is on the LEFT of (a -> b), then going CCW around the hull goes b -> apex -> a!
	// Conversely, if we traverse from right-to-left (for upper hull) or left-to-right (for lower hull):
	// Specifically, if points lie to the LEFT of directed segment (u -> v), then triangle (u, v, apex) is CCW (u -> v -> apex),
	// so the boundary replacing chord (u -> v) while keeping interior on the RIGHT (or CCW walk) is:
	// Wait: let's check orientation!
	// Suppose pMin = (0, 0), pMax = (10, 0), and upper point apex = (5, 5):
	// qhCross(pMin, pMax, apex) = (10)*(5) - (0)*(5) = +50 > 0!
	// In a COUNTERCLOCKWISE polygon, the bottom goes pMin -> pMax, and the top goes pMax -> apex -> pMin!
	// So from pMin to pMax along the UPPER chain (left-to-right), the order is pMin -> leftAC -> apex -> leftCB -> pMax,
	// and then reversing the upper chain gives pMax -> right-to-left -> pMin (CCW)!
	findHull(a, apex, leftAC, depth+1, st, out)
	*out = append(*out, apex)
	findHull(apex, b, leftCB, depth+1, st, out)
}

// CertifyQuickhull executes Barber-Dobkin-Huhdanpaa Quickhull farthest-point halfspace-partition certification.
func CertifyQuickhull(spec QuickhullSpec) (*QuickhullReport, error) {
	n := len(spec.Samples)
	if n < 3 {
		return nil, errors.New("quickhull: at least 3 peering samples required")
	}
	if spec.MaxLatencyCapMS <= 0 || spec.MaxJitterCapMS <= 0 {
		return nil, errors.New("quickhull: positive SLA latency and jitter caps required")
	}

	pts := make([]qhPoint, n)
	for i, s := range spec.Samples {
		lbl := strings.TrimSpace(s.SampleLabel)
		if lbl == "" {
			lbl = fmt.Sprintf("sample_%d", i)
		}
		pts[i] = qhPoint{idx: i, label: lbl, x: s.LatencyMS, y: s.JitterMS, role: "INTERIOR_SAMPLE"}
	}

	// Find horizontal anchor extremes pMin (min x, then min y) and pMax (max x, then max y).
	minIdx, maxIdx := 0, 0
	for i := 1; i < n; i++ {
		if pts[i].x < pts[minIdx].x || (math.Abs(pts[i].x-pts[minIdx].x) <= 1e-12 && pts[i].y < pts[minIdx].y) {
			minIdx = i
		}
		if pts[i].x > pts[maxIdx].x || (math.Abs(pts[i].x-pts[maxIdx].x) <= 1e-12 && pts[i].y > pts[maxIdx].y) {
			maxIdx = i
		}
	}
	if minIdx == maxIdx {
		return nil, errors.New("quickhull: degenerate coincident peering cloud")
	}

	pMin := pts[minIdx]
	pMin.role = "EXTREME_ANCHOR_CHORD"
	pMax := pts[maxIdx]
	pMax.role = "EXTREME_ANCHOR_CHORD"

	var upperSet []qhPoint // strictly left of (pMin -> pMax), i.e., above chord
	var lowerSet []qhPoint // strictly left of (pMax -> pMin), i.e., below chord
	var st qhStats

	for i, p := range pts {
		if i == minIdx || i == maxIdx {
			continue
		}
		cr := qhCross(pMin, pMax, p)
		if cr > 1e-11 {
			upperSet = append(upperSet, p)
		} else if cr < -1e-11 {
			lowerSet = append(lowerSet, p)
		} else {
			st.interiorPruned++
		}
	}

	// Lower hull in CCW order from pMin -> pMax:
	// Note: for (pMax -> pMin), points below chord have qhCross(pMax, pMin, p) > 0!
	// Calling findHull(pMax, pMin, lowerSet) produces points in order from pMax -> ... -> pMin (left-to-right reversed),
	// wait: let's check pMin=(0,0), pMax=(10,0), south=(5,-5):
	// a = pMax=(10,0), b = pMin=(0,0), apex = south=(5,-5).
	// qhCross(a, apex, p) = qhCross((10,0), (5,-5), p): for p=(8,-4), cross = (-5)*(-4) - (-5)*(-2) = 20 - 10 = +10 > 0 (right half, closer to pMax!).
	// So findHull(pMax, pMin, lowerSet) produces points from pMax -> south -> pMin (clockwise)!
	// Reversing that gives pMin -> south -> pMax (COUNTERCLOCKWISE)!
	var upperLeftToRight []qhPoint
	findHull(pMin, pMax, upperSet, 1, &st, &upperLeftToRight)

	var lowerRightToLeft []qhPoint
	findHull(pMax, pMin, lowerSet, 1, &st, &lowerRightToLeft)

	// Assemble strict CCW hull:
	// Start at pMin -> reverse(lowerRightToLeft) -> pMax -> reverse(upperLeftToRight)!
	var hull []qhPoint
	hull = append(hull, pMin)
	for i := len(lowerRightToLeft) - 1; i >= 0; i-- {
		hull = append(hull, lowerRightToLeft[i])
	}
	hull = append(hull, pMax)
	for i := len(upperLeftToRight) - 1; i >= 0; i-- {
		hull = append(hull, upperLeftToRight[i])
	}

	h := len(hull)
	if h < 3 {
		return nil, errors.New("quickhull: collinear peering sample cloud")
	}

	strictCCW := true
	enclosedOK := true
	normalsOK := true
	area2 := 0.0
	perim := 0.0
	maxLat := 0.0
	maxJit := 0.0

	// Compute centroid strictly inside hull to verify outward facet normals (n_i . (p - v_i) <= 0 for all p).
	cx, cy := 0.0, 0.0
	for _, v := range hull {
		cx += v.x
		cy += v.y
	}
	cx /= float64(h)
	cy /= float64(h)

	for i := 0; i < h; i++ {
		prev := hull[(i+h-1)%h]
		cur := hull[i]
		nxt := hull[(i+1)%h]
		if qhCross(prev, cur, nxt) <= 1e-9 {
			strictCCW = false
		}
		area2 += cur.x*nxt.y - nxt.x*cur.y
		dx := nxt.x - cur.x
		dy := nxt.y - cur.y
		perim += math.Hypot(dx, dy)
		// Outward normal for CCW edge (cur -> nxt) is (dy, -dx).
		nx, ny := dy, -dx
		if nx*(cx-cur.x)+ny*(cy-cur.y) >= -1e-9 {
			normalsOK = false
		}
		if cur.x > maxLat {
			maxLat = cur.x
		}
		if cur.y > maxJit {
			maxJit = cur.y
		}
		for _, p := range pts {
			if qhCross(cur, nxt, p) < -1e-8 {
				enclosedOK = false
			}
		}
	}

	extreme := make([]QuickhullExtremeVertex, h)
	for i := 0; i < h; i++ {
		cur := hull[i]
		nxt := hull[(i+1)%h]
		edgeLen := math.Hypot(nxt.x-cur.x, nxt.y-cur.y)
		latPct := 100.0 * cur.x / spec.MaxLatencyCapMS
		jitPct := 100.0 * cur.y / spec.MaxJitterCapMS
		exc := math.Max(latPct, jitPct)
		extreme[i] = QuickhullExtremeVertex{
			HullOrderIndex:   i,
			SampleLabel:      cur.label,
			DiscoveryRole:    cur.role,
			LatencyMS:        cur.x,
			JitterMS:         cur.y,
			OutgoingEdgeLen:  edgeLen,
			ClampedExcursPct: qhClampInt(int(math.Round(exc)), 5, 100),
		}
	}

	latUtil := 100.0 * maxLat / spec.MaxLatencyCapMS
	jitUtil := 100.0 * maxJit / spec.MaxJitterCapMS
	envUtil := math.Max(latUtil, jitUtil)
	ringPct := qhClampInt(int(math.Round(envUtil)), 0, 100)
	area := 0.5 * math.Abs(area2)

	verdict := "CERTIFIED_QUICKHULL_FARTHEST_APEX_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf(
		"Barber-Dobkin-Huhdanpaa Quickhull certified h=%d/%d vertices (%d apex selections, %d triangle-interior points pruned, depth=%d, util=%.1f%%).",
		h, n, st.apexSelections, st.interiorPruned, st.maxDepth, envUtil,
	)

	if !strictCCW || !enclosedOK || !normalsOK || maxLat > spec.MaxLatencyCapMS || maxJit > spec.MaxJitterCapMS {
		verdict = "VIOLATED_QUICKHULL_ENVELOPE_SLA_BREACH"
		gateSafe = false
		score = 32
		diag = fmt.Sprintf(
			"Quickhull SLA breach: farthest-apex envelope peak (%.1fms, %.1fms) exceeds cap (%.1fms, %.1fms), util=%.1f%%.",
			maxLat, maxJit, spec.MaxLatencyCapMS, spec.MaxJitterCapMS, envUtil,
		)
	} else if envUtil >= 85.0 {
		verdict = "WARN_QUICKHULL_APEX_FLARE_NEAR_SLA_CAP"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf(
			"Quickhull apex flare warning: peak envelope %.1f%% >= 85%% SLA cap (%.1fms / %.1fms).",
			envUtil, maxLat, spec.MaxLatencyCapMS,
		)
	}

	cleanCloud := strings.TrimSpace(spec.CloudName)
	if cleanCloud == "" {
		cleanCloud = "quickhull-apex-peering-v56"
	}
	cleanPreset := strings.TrimSpace(spec.Preset)
	if cleanPreset == "" {
		cleanPreset = "custom"
	}

	var db strings.Builder
	fmt.Fprintf(&db, "cloud=%s|preset=%s|n=%d|h=%d|apex=%d|pruned=%d|area=%.4f|verdict=%s",
		cleanCloud, cleanPreset, n, h, st.apexSelections, st.interiorPruned, area, verdict)
	for _, ev := range extreme {
		fmt.Fprintf(&db, "|%d:%s(%.2f,%.2f)", ev.HullOrderIndex, ev.SampleLabel, ev.LatencyMS, ev.JitterMS)
	}
	sum := sha256.Sum256([]byte(db.String()))
	digestHex := hex.EncodeToString(sum[:])

	return &QuickhullReport{
		ProofID:                     "qhul_" + digestHex[:12],
		CloudName:                   cleanCloud,
		Preset:                      cleanPreset,
		TotalSamplesN:               n,
		HullVerticesH:               h,
		RecursiveFacetCalls:         st.facetCalls,
		FarthestApexSelections:      st.apexSelections,
		TriangleInteriorPrunedCount: st.interiorPruned,
		MaxRecursionDepth:           st.maxDepth,
		MaxHullLatencyMS:            maxLat,
		MaxHullJitterMS:             maxJit,
		MaxLatencyCapMS:             spec.MaxLatencyCapMS,
		MaxJitterCapMS:              spec.MaxJitterCapMS,
		ShoelaceHullArea:            area,
		HullPerimeter:               perim,
		EnvelopeUtilizationPct:      envUtil,
		ClampedEnvelopeRingPct:      ringPct,
		AllPointsEnclosedOK:         enclosedOK,
		StrictCCWHullOK:             strictCCW,
		FacetOutwardNormalsOK:       normalsOK,
		AssuranceScorePct:           score,
		Diagnostic:                  diag,
		ExtremeVertices:             extreme,
		Verdict:                     verdict,
		GateQuickhullSafe:           gateSafe,
		ProofDigestSHA256:           digestHex,
	}, nil
}

func qhClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
