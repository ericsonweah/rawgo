package kirkpatrickseidel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// KSPeeringSample represents one multi-POP peering observation (LatencyMS, JitterMS).
type KSPeeringSample struct {
	SampleLabel string  `json:"sample_label"`
	LatencyMS   float64 `json:"latency_ms"`
	JitterMS    float64 `json:"jitter_ms"`
}

// KirkpatrickSeidelSpec configures Kirkpatrick-Seidel "Marriage-Before-Conquest" O(n log h) bridge hull certification.
type KirkpatrickSeidelSpec struct {
	CloudName       string            `json:"cloud_name"`
	Preset          string            `json:"preset"`
	Samples         []KSPeeringSample `json:"samples"`
	MaxLatencyCapMS float64           `json:"max_latency_cap_ms"`
	MaxJitterCapMS  float64           `json:"max_jitter_cap_ms"`
}

// KSExtremeVertexItem records one extreme counterclockwise vertex assembled from upper and lower bridges.
type KSExtremeVertexItem struct {
	HullOrderIndex   int     `json:"hull_order_index"`
	SampleLabel      string  `json:"sample_label"`
	ChainOrigin      string  `json:"chain_origin"`
	LatencyMS        float64 `json:"latency_ms"`
	JitterMS         float64 `json:"jitter_ms"`
	OutgoingEdgeLen  float64 `json:"outgoing_edge_len"`
	ClampedExcursPct int     `json:"clamped_excurs_pct"`
}

// KirkpatrickSeidelReport summarizes Kirkpatrick-Seidel O(n log h) prune-and-search bridge hull certification.
type KirkpatrickSeidelReport struct {
	ProofID                  string                `json:"proof_id"`
	CloudName                string                `json:"cloud_name"`
	Preset                   string                `json:"preset"`
	TotalSamplesN            int                   `json:"total_samples_n"`
	HullVerticesH            int                   `json:"hull_vertices_h"`
	UpperBridgesCount        int                   `json:"upper_bridges_count"`
	LowerBridgesCount        int                   `json:"lower_bridges_count"`
	MedianSlopeStepsCount    int                   `json:"median_slope_steps_count"`
	PrunedBridgePointsCount  int                   `json:"pruned_bridge_points_count"`
	InteriorDiscardedCount   int                   `json:"interior_discarded_count"`
	MaxHullLatencyMS         float64               `json:"max_hull_latency_ms"`
	MaxHullJitterMS          float64               `json:"max_hull_jitter_ms"`
	MaxLatencyCapMS          float64               `json:"max_latency_cap_ms"`
	MaxJitterCapMS           float64               `json:"max_jitter_cap_ms"`
	ShoelaceHullArea         float64               `json:"shoelace_hull_area"`
	HullPerimeter            float64               `json:"hull_perimeter"`
	EnvelopeUtilizationPct   float64               `json:"envelope_utilization_pct"`
	ClampedEnvelopeRingPct   int                   `json:"clamped_envelope_ring_pct"`
	AllPointsEnclosedOK      bool                  `json:"all_points_enclosed_ok"`
	StrictCCWHullOK          bool                  `json:"strict_ccw_hull_ok"`
	BridgeHalfspaceOptimalOK bool                  `json:"bridge_halfspace_optimal_ok"`
	AssuranceScorePct        int                   `json:"assurance_score_pct"`
	Diagnostic               string                `json:"diagnostic"`
	ExtremeVertices          []KSExtremeVertexItem `json:"extreme_vertices"`
	Verdict                  string                `json:"verdict"`
	GateKSBridgeSafe         bool                  `json:"gate_ks_bridge_safe"`
	ProofDigestSHA256        string                `json:"proof_digest_sha256"`
}

// PresetKirkpatrickSeidelSpec returns deterministic 20-sample clouds for Kirkpatrick-Seidel O(n log h) bridge hull certification.
func PresetKirkpatrickSeidelSpec(preset, name string) KirkpatrickSeidelSpec {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "ks-marriage-bridge-v55"
	}
	cleanPreset := strings.TrimSpace(preset)
	if cleanPreset == "" {
		cleanPreset = "certified_kirkpatrick_seidel_bridge_safe"
	}

	base := []KSPeeringSample{
		{SampleLabel: "ks_west_anchor", LatencyMS: 10.2, JitterMS: 1.5},
		{SampleLabel: "ks_south_low", LatencyMS: 19.5, JitterMS: 0.8},
		{SampleLabel: "ks_southeast_edge", LatencyMS: 27.4, JitterMS: 1.6},
		{SampleLabel: "ks_east_bound", LatencyMS: 28.5, JitterMS: 3.4},
		{SampleLabel: "ks_north_crest", LatencyMS: 20.8, JitterMS: 4.6},
		{SampleLabel: "ks_northwest_shoulder", LatencyMS: 12.1, JitterMS: 4.1},
		// 14 interior POP samples pruned via median-slope pairing & bridge abscissa elimination:
		{SampleLabel: "ks_inner_iad_01", LatencyMS: 14.0, JitterMS: 2.2},
		{SampleLabel: "ks_inner_iad_02", LatencyMS: 15.6, JitterMS: 2.9},
		{SampleLabel: "ks_inner_ord_03", LatencyMS: 16.8, JitterMS: 1.9},
		{SampleLabel: "ks_inner_ord_04", LatencyMS: 18.1, JitterMS: 3.3},
		{SampleLabel: "ks_inner_dfw_05", LatencyMS: 19.4, JitterMS: 2.5},
		{SampleLabel: "ks_inner_sjc_06", LatencyMS: 21.0, JitterMS: 1.8},
		{SampleLabel: "ks_inner_sea_07", LatencyMS: 22.3, JitterMS: 3.1},
		{SampleLabel: "ks_inner_fra_08", LatencyMS: 23.7, JitterMS: 2.4},
		{SampleLabel: "ks_inner_ams_09", LatencyMS: 24.9, JitterMS: 3.0},
		{SampleLabel: "ks_inner_lhr_10", LatencyMS: 25.8, JitterMS: 2.1},
		{SampleLabel: "ks_inner_cdg_11", LatencyMS: 17.2, JitterMS: 3.7},
		{SampleLabel: "ks_inner_mad_12", LatencyMS: 13.4, JitterMS: 2.8},
		{SampleLabel: "ks_inner_zrh_13", LatencyMS: 22.9, JitterMS: 3.6},
		{SampleLabel: "ks_inner_nrt_14", LatencyMS: 26.2, JitterMS: 2.7},
	}

	switch cleanPreset {
	case "steep_bridge_slope_flare_near_sla_warn":
		flare := make([]KSPeeringSample, len(base))
		copy(flare, base)
		flare[3] = KSPeeringSample{SampleLabel: "ks_flare_east_bridge", LatencyMS: 38.2, JitterMS: 4.1}
		flare[2] = KSPeeringSample{SampleLabel: "ks_southeast_edge", LatencyMS: 31.0, JitterMS: 1.5}
		return KirkpatrickSeidelSpec{
			CloudName:       cleanName,
			Preset:          cleanPreset,
			Samples:         flare,
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	case "kirkpatrick_bridge_outlier_sla_breach":
		burst := make([]KSPeeringSample, len(base))
		copy(burst, base)
		burst[3] = KSPeeringSample{SampleLabel: "ks_route_flap_burst", LatencyMS: 54.0, JitterMS: 10.4}
		return KirkpatrickSeidelSpec{
			CloudName:       cleanName,
			Preset:          cleanPreset,
			Samples:         burst,
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	default:
		return KirkpatrickSeidelSpec{
			CloudName:       cleanName,
			Preset:          "certified_kirkpatrick_seidel_bridge_safe",
			Samples:         base,
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	}
}

type ksPoint struct {
	idx   int
	label string
	x     float64
	y     float64
}

type ksBridgeStats struct {
	bridges       int
	slopeSteps    int
	prunedPoints  int
	interiorDrops int
}

type ksEdge struct {
	u ksPoint
	v ksPoint
}

func cross2D(a, b, c ksPoint) float64 {
	return (b.x-a.x)*(c.y-a.y) - (b.y-a.y)*(c.x-a.x)
}

// upperBridge implements Kirkpatrick & Seidel's linear-time prune-and-search upper bridge finder across x = a.
func upperBridge(pts []ksPoint, a float64, st *ksBridgeStats) (ksPoint, ksPoint) {
	cand := make([]ksPoint, len(pts))
	copy(cand, pts)

	for len(cand) > 2 {
		st.slopeSteps++
		sort.Slice(cand, func(i, j int) bool {
			if math.Abs(cand[i].x-cand[j].x) > 1e-12 {
				return cand[i].x < cand[j].x
			}
			return cand[i].y < cand[j].y
		})

		type pair struct {
			l     ksPoint
			r     ksPoint
			slope float64
		}
		var nextCand []ksPoint
		var pairs []pair

		i := 0
		for i+1 < len(cand) {
			p1 := cand[i]
			p2 := cand[i+1]
			i += 2
			if math.Abs(p1.x-p2.x) <= 1e-12 {
				// Same x: for upper hull, keep only the higher point.
				if p1.y >= p2.y {
					nextCand = append(nextCand, p1)
				} else {
					nextCand = append(nextCand, p2)
				}
				st.prunedPoints++
				continue
			}
			pairs = append(pairs, pair{l: p1, r: p2, slope: (p2.y - p1.y) / (p2.x - p1.x)})
		}
		if i < len(cand) {
			nextCand = append(nextCand, cand[i])
		}
		if len(pairs) == 0 {
			cand = nextCand
			continue
		}

		slopes := make([]float64, len(pairs))
		for idx, pr := range pairs {
			slopes[idx] = pr.slope
		}
		sort.Float64s(slopes)
		medK := slopes[len(slopes)/2]

		maxIntercept := -math.MaxFloat64
		for _, p := range cand {
			val := p.y - medK*p.x
			if val > maxIntercept {
				maxIntercept = val
			}
		}
		pk := ksPoint{x: math.MaxFloat64}
		pm := ksPoint{x: -math.MaxFloat64}
		for _, p := range cand {
			if math.Abs((p.y-medK*p.x)-maxIntercept) <= 1e-9 {
				if p.x < pk.x || (math.Abs(p.x-pk.x) <= 1e-12 && p.y > pk.y) {
					pk = p
				}
				if p.x > pm.x || (math.Abs(p.x-pm.x) <= 1e-12 && p.y > pm.y) {
					pm = p
				}
			}
		}

		if pk.x <= a+1e-12 && pm.x > a+1e-12 {
			st.bridges++
			return pk, pm
		}

		const slopeEps = 1e-9
		if pm.x <= a+1e-12 {
			// Optimal bridge slope < medK: prune left endpoints of LARGE and EQUAL pairs.
			for _, pr := range pairs {
				if pr.slope >= medK-slopeEps {
					nextCand = append(nextCand, pr.r)
					st.prunedPoints++
				} else {
					nextCand = append(nextCand, pr.l, pr.r)
				}
			}
		} else {
			// pk.x > a: optimal bridge slope > medK: prune right endpoints of SMALL and EQUAL pairs.
			for _, pr := range pairs {
				if pr.slope <= medK+slopeEps {
					nextCand = append(nextCand, pr.l)
					st.prunedPoints++
				} else {
					nextCand = append(nextCand, pr.l, pr.r)
				}
			}
		}
		cand = nextCand
	}

	if len(cand) == 2 {
		if cand[0].x > cand[1].x {
			cand[0], cand[1] = cand[1], cand[0]
		}
		st.bridges++
		return cand[0], cand[1]
	}
	return cand[0], cand[0]
}

func connectUpper(kPt, mPt ksPoint, pts []ksPoint, st *ksBridgeStats, out *[]ksPoint) {
	if kPt.idx == mPt.idx || math.Abs(kPt.x-mPt.x) <= 1e-12 {
		return
	}
	if len(pts) <= 2 {
		*out = append(*out, mPt)
		return
	}
	xs := make([]float64, len(pts))
	for i, p := range pts {
		xs[i] = p.x
	}
	sort.Float64s(xs)
	// Pick median x such that at least one point is <= a and at least one is > a.
	mid := (len(xs) - 1) / 2
	a := 0.5 * (xs[mid] + xs[mid+1])
	if math.Abs(xs[mid]-xs[mid+1]) <= 1e-12 {
		for idx := 0; idx+1 < len(xs); idx++ {
			if xs[idx+1]-xs[idx] > 1e-12 {
				a = 0.5 * (xs[idx] + xs[idx+1])
				break
			}
		}
	}

	pi, pj := upperBridge(pts, a, st)

	var leftPts []ksPoint
	var rightPts []ksPoint
	for _, p := range pts {
		if p.x <= pi.x+1e-12 {
			leftPts = append(leftPts, p)
		} else if p.x >= pj.x-1e-12 {
			rightPts = append(rightPts, p)
		} else {
			st.interiorDrops++
		}
	}

	if pi.idx != kPt.idx {
		connectUpper(kPt, pi, leftPts, st, out)
	}
	*out = append(*out, pj)
	if pj.idx != mPt.idx {
		connectUpper(pj, mPt, rightPts, st, out)
	}
}

func computeUpperChain(all []ksPoint, st *ksBridgeStats) ([]ksPoint, []ksEdge) {
	pMin := all[0]
	pMax := all[0]
	for _, p := range all[1:] {
		if p.x < pMin.x || (math.Abs(p.x-pMin.x) <= 1e-12 && p.y > pMin.y) {
			pMin = p
		}
		if p.x > pMax.x || (math.Abs(p.x-pMax.x) <= 1e-12 && p.y > pMax.y) {
			pMax = p
		}
	}
	if pMin.idx == pMax.idx {
		return []ksPoint{pMin}, nil
	}

	cand := []ksPoint{pMin, pMax}
	for _, p := range all {
		if p.idx == pMin.idx || p.idx == pMax.idx {
			continue
		}
		if p.x > pMin.x+1e-12 && p.x < pMax.x-1e-12 && cross2D(pMin, pMax, p) > 1e-11 {
			cand = append(cand, p)
		} else {
			st.interiorDrops++
		}
	}

	chain := []ksPoint{pMin}
	connectUpper(pMin, pMax, cand, st, &chain)
	edges := make([]ksEdge, 0, len(chain)-1)
	for i := 0; i+1 < len(chain); i++ {
		edges = append(edges, ksEdge{u: chain[i], v: chain[i+1]})
	}
	return chain, edges
}

// CertifyKirkpatrickSeidel executes Kirkpatrick-Seidel O(n log h) marriage-before-conquest bridge hull certification.
func CertifyKirkpatrickSeidel(spec KirkpatrickSeidelSpec) (*KirkpatrickSeidelReport, error) {
	n := len(spec.Samples)
	if n < 3 {
		return nil, errors.New("kirkpatrickseidel: at least 3 peering samples required")
	}
	if spec.MaxLatencyCapMS <= 0 || spec.MaxJitterCapMS <= 0 {
		return nil, errors.New("kirkpatrickseidel: positive SLA latency and jitter caps required")
	}

	pts := make([]ksPoint, n)
	negPts := make([]ksPoint, n)
	for i, s := range spec.Samples {
		lbl := strings.TrimSpace(s.SampleLabel)
		if lbl == "" {
			lbl = fmt.Sprintf("sample_%d", i)
		}
		pts[i] = ksPoint{idx: i, label: lbl, x: s.LatencyMS, y: s.JitterMS}
		// Negating both x and y maps the lower hull (left-to-right) onto an upper hull problem!
		negPts[i] = ksPoint{idx: i, label: lbl, x: -s.LatencyMS, y: -s.JitterMS}
	}

	var upStats ksBridgeStats
	upperChain, upperEdges := computeUpperChain(pts, &upStats)

	var loStats ksBridgeStats
	negLowerChain, _ := computeUpperChain(negPts, &loStats)
	// negLowerChain goes from min(-x)=rightmost to max(-x)=leftmost along lower hull;
	// reversing it gives leftmost-to-rightmost lower hull!
	lowerChain := make([]ksPoint, len(negLowerChain))
	for i := range negLowerChain {
		origIdx := negLowerChain[len(negLowerChain)-1-i].idx
		lowerChain[i] = pts[origIdx]
	}

	// Assemble counterclockwise polygon: lowerChain (left -> right) + upperChain reversed (right -> left).
	type taggedVert struct {
		pt     ksPoint
		origin string
	}
	var rawHull []taggedVert
	seenIdx := make(map[int]bool)
	for _, p := range lowerChain {
		if !seenIdx[p.idx] {
			seenIdx[p.idx] = true
			rawHull = append(rawHull, taggedVert{pt: p, origin: "LOWER_BRIDGE"})
		}
	}
	for i := len(upperChain) - 1; i >= 0; i-- {
		p := upperChain[i]
		if !seenIdx[p.idx] {
			seenIdx[p.idx] = true
			rawHull = append(rawHull, taggedVert{pt: p, origin: "UPPER_BRIDGE"})
		}
	}

	h := len(rawHull)
	if h < 3 {
		return nil, errors.New("kirkpatrickseidel: degenerate collinear peering sample cloud")
	}

	// Verify strict CCW turns, full sample enclosure, and bridge half-space optimality.
	strictCCW := true
	enclosedOK := true
	area2 := 0.0
	perim := 0.0
	maxLat := 0.0
	maxJit := 0.0

	for i := 0; i < h; i++ {
		prev := rawHull[(i+h-1)%h].pt
		cur := rawHull[i].pt
		nxt := rawHull[(i+1)%h].pt
		if cross2D(prev, cur, nxt) <= 1e-9 {
			strictCCW = false
		}
		area2 += cur.x*nxt.y - nxt.x*cur.y
		perim += math.Hypot(nxt.x-cur.x, nxt.y-cur.y)
		if cur.x > maxLat {
			maxLat = cur.x
		}
		if cur.y > maxJit {
			maxJit = cur.y
		}
		for _, s := range pts {
			if cross2D(cur, nxt, s) < -1e-8 {
				enclosedOK = false
			}
		}
	}

	bridgeOptimal := true
	for _, e := range upperEdges {
		for _, s := range pts {
			// Upper bridge from left e.u to right e.v has all points on or below it: cross(e.u, e.v, s) <= 0.
			if cross2D(e.u, e.v, s) > 1e-8 {
				bridgeOptimal = false
			}
		}
	}

	extreme := make([]KSExtremeVertexItem, h)
	for i := 0; i < h; i++ {
		cur := rawHull[i]
		nxt := rawHull[(i+1)%h].pt
		edgeLen := math.Hypot(nxt.x-cur.pt.x, nxt.y-cur.pt.y)
		latPct := 100.0 * cur.pt.x / spec.MaxLatencyCapMS
		jitPct := 100.0 * cur.pt.y / spec.MaxJitterCapMS
		exc := math.Max(latPct, jitPct)
		extreme[i] = KSExtremeVertexItem{
			HullOrderIndex:   i,
			SampleLabel:      cur.pt.label,
			ChainOrigin:      cur.origin,
			LatencyMS:        cur.pt.x,
			JitterMS:         cur.pt.y,
			OutgoingEdgeLen:  edgeLen,
			ClampedExcursPct: ksClampInt(int(math.Round(exc)), 5, 100),
		}
	}

	latUtil := 100.0 * maxLat / spec.MaxLatencyCapMS
	jitUtil := 100.0 * maxJit / spec.MaxJitterCapMS
	envUtil := math.Max(latUtil, jitUtil)
	ringPct := ksClampInt(int(math.Round(envUtil)), 0, 100)
	area := 0.5 * math.Abs(area2)

	totalSlopeSteps := upStats.slopeSteps + loStats.slopeSteps
	totalPruned := upStats.prunedPoints + loStats.prunedPoints
	totalInterior := upStats.interiorDrops + loStats.interiorDrops

	verdict := "CERTIFIED_KIRKPATRICK_SEIDEL_BRIDGE_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf(
		"Kirkpatrick-Seidel O(n log h) marriage-before-conquest certified h=%d/%d vertices (%d upper + %d lower bridges, %d median-slope steps, %d pruned, util=%.1f%%).",
		h, n, upStats.bridges, loStats.bridges, totalSlopeSteps, totalPruned, envUtil,
	)

	if !strictCCW || !enclosedOK || !bridgeOptimal || maxLat > spec.MaxLatencyCapMS || maxJit > spec.MaxJitterCapMS {
		verdict = "VIOLATED_KIRKPATRICK_SEIDEL_SLA_BREACH"
		gateSafe = false
		score = 33
		diag = fmt.Sprintf(
			"Kirkpatrick-Seidel bridge SLA breach: envelope peak (%.1fms, %.1fms) exceeds cap (%.1fms, %.1fms), util=%.1f%%.",
			maxLat, maxJit, spec.MaxLatencyCapMS, spec.MaxJitterCapMS, envUtil,
		)
	} else if envUtil >= 85.0 {
		verdict = "WARN_BRIDGE_SLOPE_FLARE_NEAR_SLA_CAP"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf(
			"Kirkpatrick-Seidel bridge flare warning: peak envelope %.1f%% >= 85%% SLA cap (%.1fms / %.1fms).",
			envUtil, maxLat, spec.MaxLatencyCapMS,
		)
	}

	cleanCloud := strings.TrimSpace(spec.CloudName)
	if cleanCloud == "" {
		cleanCloud = "ks-marriage-bridge-v55"
	}
	cleanPreset := strings.TrimSpace(spec.Preset)
	if cleanPreset == "" {
		cleanPreset = "custom"
	}

	var db strings.Builder
	fmt.Fprintf(&db, "cloud=%s|preset=%s|n=%d|h=%d|ub=%d|lb=%d|area=%.4f|verdict=%s",
		cleanCloud, cleanPreset, n, h, upStats.bridges, loStats.bridges, area, verdict)
	for _, ev := range extreme {
		fmt.Fprintf(&db, "|%d:%s(%.2f,%.2f)", ev.HullOrderIndex, ev.SampleLabel, ev.LatencyMS, ev.JitterMS)
	}
	sum := sha256.Sum256([]byte(db.String()))
	digestHex := hex.EncodeToString(sum[:])

	return &KirkpatrickSeidelReport{
		ProofID:                  "ksbh_" + digestHex[:12],
		CloudName:                cleanCloud,
		Preset:                   cleanPreset,
		TotalSamplesN:            n,
		HullVerticesH:            h,
		UpperBridgesCount:        upStats.bridges,
		LowerBridgesCount:        loStats.bridges,
		MedianSlopeStepsCount:    totalSlopeSteps,
		PrunedBridgePointsCount:  totalPruned,
		InteriorDiscardedCount:   totalInterior,
		MaxHullLatencyMS:         maxLat,
		MaxHullJitterMS:          maxJit,
		MaxLatencyCapMS:          spec.MaxLatencyCapMS,
		MaxJitterCapMS:           spec.MaxJitterCapMS,
		ShoelaceHullArea:         area,
		HullPerimeter:            perim,
		EnvelopeUtilizationPct:   envUtil,
		ClampedEnvelopeRingPct:   ringPct,
		AllPointsEnclosedOK:      enclosedOK,
		StrictCCWHullOK:          strictCCW,
		BridgeHalfspaceOptimalOK: bridgeOptimal,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		ExtremeVertices:          extreme,
		Verdict:                  verdict,
		GateKSBridgeSafe:         gateSafe,
		ProofDigestSHA256:        digestHex,
	}, nil
}

func ksClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
