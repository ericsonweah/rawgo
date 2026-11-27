// Package chanhull implements Timothy M. Chan's (1996) optimal O(n log h)
// output-sensitive shattered-subhull convex envelope algorithm, combining
// double-exponential squaring guesses m_t = min(n, 2^(2^t)), mini-hull
// partitioning, and cyclic binary-searched tangent queries across peering clouds.
package chanhull

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
)

// ChanSamplePoint represents one peering telemetry observation (LatencyMS, JitterMS).
type ChanSamplePoint struct {
	SampleLabel string  `json:"sample_label"`
	LatencyMS   float64 `json:"latency_ms"`
	JitterMS    float64 `json:"jitter_ms"`
}

// ChanHullSpec defines a multi-POP peering stream and SLA outer caps.
type ChanHullSpec struct {
	CloudName       string            `json:"cloud_name"`
	Preset          string            `json:"preset,omitempty"`
	Samples         []ChanSamplePoint `json:"samples"`
	MaxLatencyCapMS float64           `json:"max_latency_cap_ms"`
	MaxJitterCapMS  float64           `json:"max_jitter_cap_ms"`
}

// ChanExtremeVertexItem captures one extreme vertex discovered during the converged squaring trial.
type ChanExtremeVertexItem struct {
	WrapStepIndex    int     `json:"wrap_step_index"`
	SampleLabel      string  `json:"sample_label"`
	SourceSubhullID  int     `json:"source_subhull_id"`
	LatencyMS        float64 `json:"latency_ms"`
	JitterMS         float64 `json:"jitter_ms"`
	OutgoingEdgeLen  float64 `json:"outgoing_edge_len"`
	ClampedExcursPct int     `json:"clamped_excurs_pct"`
}

// ChanHullReport contains the machine-checkable Timothy Chan O(n log h) envelope certificate.
type ChanHullReport struct {
	ProofID                   string                  `json:"proof_id"`
	CloudName                 string                  `json:"cloud_name"`
	Preset                    string                  `json:"preset"`
	TotalSamplesN             int                     `json:"total_samples_n"`
	HullVerticesH             int                     `json:"hull_vertices_h"`
	SquaringTrialsRun         int                     `json:"squaring_trials_run"`
	IncompleteSubhullTrials   int                     `json:"incomplete_subhull_trials"`
	ConvergedGuessM           int                     `json:"converged_guess_m"`
	FinalMiniHullsCount       int                     `json:"final_mini_hulls_count"`
	TangentQueriesCount       int                     `json:"tangent_queries_count"`
	MaxHullLatencyMS          float64                 `json:"max_hull_latency_ms"`
	MaxHullJitterMS           float64                 `json:"max_hull_jitter_ms"`
	MaxLatencyCapMS           float64                 `json:"max_latency_cap_ms"`
	MaxJitterCapMS            float64                 `json:"max_jitter_cap_ms"`
	ShoelaceHullArea          float64                 `json:"shoelace_hull_area"`
	HullPerimeter             float64                 `json:"hull_perimeter"`
	EnvelopeUtilizationPct    float64                 `json:"envelope_utilization_pct"`
	ClampedEnvelopeRingPct    int                     `json:"clamped_envelope_ring_pct"`
	SupportHalfspaceVerified  bool                    `json:"support_halfspace_verified"`
	StrictCCWHullVerified     bool                    `json:"strict_ccw_hull_verified"`
	SubhullClosureVerified    bool                    `json:"subhull_closure_verified"`
	AssuranceScorePct         int                     `json:"assurance_score_pct"`
	Diagnostic                string                  `json:"diagnostic"`
	ExtremeVertices           []ChanExtremeVertexItem `json:"extreme_vertices"`
	Verdict                   string                  `json:"verdict"`
	GateChanHullSafe          bool                    `json:"gate_chan_hull_safe"`
	ProofDigestSHA256         string                  `json:"proof_digest_sha256"`
}

func crossChan(o, a, b ChanSamplePoint) float64 {
	return (a.LatencyMS-o.LatencyMS)*(b.JitterMS-o.JitterMS) - (a.JitterMS-o.JitterMS)*(b.LatencyMS-o.LatencyMS)
}

func distSqChan(a, b ChanSamplePoint) float64 {
	dx := a.LatencyMS - b.LatencyMS
	dy := a.JitterMS - b.JitterMS
	return dx*dx + dy*dy
}

// PresetChanHullSpec returns deterministic 20-sample peering clouds with h = 5 > m_1 = 4,
// guaranteeing Trial 1 (m=4, K=5) halts early and Trial 2 (m=16, K=2) closes at h = 5.
func PresetChanHullSpec(preset, cloudName string) ChanHullSpec {
	name := cloudName
	if name == "" {
		name = "chan-subhull-peering-v54"
	}
	interior := []ChanSamplePoint{
		{SampleLabel: "sub_iad_01", LatencyMS: 14.5, JitterMS: 2.1},
		{SampleLabel: "sub_iad_02", LatencyMS: 16.0, JitterMS: 2.9},
		{SampleLabel: "sub_iad_03", LatencyMS: 17.5, JitterMS: 1.9},
		{SampleLabel: "sub_ewr_04", LatencyMS: 18.5, JitterMS: 3.4},
		{SampleLabel: "sub_ewr_05", LatencyMS: 19.5, JitterMS: 2.5},
		{SampleLabel: "sub_ewr_06", LatencyMS: 20.5, JitterMS: 3.1},
		{SampleLabel: "sub_ord_07", LatencyMS: 21.5, JitterMS: 1.8},
		{SampleLabel: "sub_ord_08", LatencyMS: 22.5, JitterMS: 3.6},
		{SampleLabel: "sub_ord_09", LatencyMS: 23.5, JitterMS: 2.3},
		{SampleLabel: "sub_dfw_10", LatencyMS: 24.5, JitterMS: 3.0},
		{SampleLabel: "sub_dfw_11", LatencyMS: 25.5, JitterMS: 2.2},
		{SampleLabel: "sub_atl_12", LatencyMS: 16.8, JitterMS: 3.7},
		{SampleLabel: "sub_cmh_13", LatencyMS: 26.2, JitterMS: 2.8},
		{SampleLabel: "sub_ash_14", LatencyMS: 18.0, JitterMS: 2.2},
		{SampleLabel: "sub_mia_15", LatencyMS: 22.0, JitterMS: 2.7},
	}

	switch preset {
	case "subhull_tangent_flare_near_sla_warn":
		// 5-vertex outer pentagon flaring to (38.0ms, 6.6ms) vs (42.0ms, 7.5ms) = 90.5% >= 85% warn.
		outer := []ChanSamplePoint{
			{SampleLabel: "chan_west_min", LatencyMS: 10.5, JitterMS: 1.4},
			{SampleLabel: "chan_low_south", LatencyMS: 27.5, JitterMS: 0.9},
			{SampleLabel: "chan_flare_east", LatencyMS: 38.0, JitterMS: 3.9},
			{SampleLabel: "chan_ridge_north", LatencyMS: 25.0, JitterMS: 6.6},
			{SampleLabel: "chan_northwest", LatencyMS: 12.2, JitterMS: 4.8},
		}
		return ChanHullSpec{
			CloudName:       name,
			Preset:          preset,
			Samples:         append(interior, outer...),
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	case "chan_outlier_burst_sla_breach":
		// 5-vertex outer pentagon with extreme route-flap outlier at (53.0ms, 10.2ms) > (42.0ms, 7.5ms) breach.
		outer := []ChanSamplePoint{
			{SampleLabel: "chan_west_min", LatencyMS: 10.5, JitterMS: 1.4},
			{SampleLabel: "chan_low_south", LatencyMS: 28.5, JitterMS: 0.9},
			{SampleLabel: "chan_burst_spike", LatencyMS: 53.0, JitterMS: 10.2},
			{SampleLabel: "chan_north_shoulder", LatencyMS: 24.0, JitterMS: 8.6},
			{SampleLabel: "chan_northwest", LatencyMS: 12.2, JitterMS: 4.9},
		}
		return ChanHullSpec{
			CloudName:       name,
			Preset:          preset,
			Samples:         append(interior, outer...),
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	default:
		if preset == "" {
			preset = "certified_chan_shattered_subhull_safe"
		}
		// Clean 5-vertex outer pentagon (h=5, n=20 -> m_1=4 halts, m_2=16 closes; util = 69.0% < 85%).
		outer := []ChanSamplePoint{
			{SampleLabel: "chan_west_min", LatencyMS: 10.5, JitterMS: 1.4},
			{SampleLabel: "chan_low_south", LatencyMS: 26.0, JitterMS: 0.9},
			{SampleLabel: "chan_east_bound", LatencyMS: 29.0, JitterMS: 3.3},
			{SampleLabel: "chan_peak_north", LatencyMS: 21.5, JitterMS: 4.8},
			{SampleLabel: "chan_northwest", LatencyMS: 12.2, JitterMS: 4.3},
		}
		return ChanHullSpec{
			CloudName:       name,
			Preset:          preset,
			Samples:         append(interior, outer...),
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	}
}

func buildMiniHullCCW(group []ChanSamplePoint) []ChanSamplePoint {
	pts := make([]ChanSamplePoint, len(group))
	copy(pts, group)
	sort.Slice(pts, func(i, j int) bool {
		if math.Abs(pts[i].LatencyMS-pts[j].LatencyMS) > 1e-12 {
			return pts[i].LatencyMS < pts[j].LatencyMS
		}
		return pts[i].JitterMS < pts[j].JitterMS
	})
	uniq := make([]ChanSamplePoint, 0, len(pts))
	for _, p := range pts {
		if len(uniq) == 0 || distSqChan(uniq[len(uniq)-1], p) > 1e-20 {
			uniq = append(uniq, p)
		}
	}
	if len(uniq) <= 2 {
		return uniq
	}
	lower := make([]ChanSamplePoint, 0, len(uniq))
	for _, p := range uniq {
		for len(lower) >= 2 && crossChan(lower[len(lower)-2], lower[len(lower)-1], p) <= 1e-10 {
			lower = lower[:len(lower)-1]
		}
		lower = append(lower, p)
	}
	upper := make([]ChanSamplePoint, 0, len(uniq))
	for i := len(uniq) - 1; i >= 0; i-- {
		p := uniq[i]
		for len(upper) >= 2 && crossChan(upper[len(upper)-2], upper[len(upper)-1], p) <= 1e-10 {
			upper = upper[:len(upper)-1]
		}
		upper = append(upper, p)
	}
	out := make([]ChanSamplePoint, 0, len(lower)+len(upper)-2)
	out = append(out, lower[:len(lower)-1]...)
	out = append(out, upper[:len(upper)-1]...)
	return out
}

// isBetterSupportRay returns true if ray cur->candB lies strictly clockwise of cur->candA
// (or collinear and farther from cur), which is the next CCW hull vertex from cur.
func isBetterSupportRay(cur, candA, candB ChanSamplePoint) bool {
	if distSqChan(cur, candB) <= 1e-20 {
		return false
	}
	if distSqChan(cur, candA) <= 1e-20 {
		return true
	}
	cr := crossChan(cur, candA, candB)
	if cr < -1e-9 {
		return true
	}
	if math.Abs(cr) <= 1e-9 && distSqChan(cur, candB) > distSqChan(cur, candA) {
		return true
	}
	return false
}

// rightTangentOnMiniHull finds the right-supporting tangent vertex on CCW mini-hull H from cur
// using O(log |H|) unimodal cyclic binary search when |H| > 8 (and exact O(|H|) scan when |H| <= 8).
func rightTangentOnMiniHull(cur ChanSamplePoint, mini []ChanSamplePoint) (ChanSamplePoint, int) {
	k := len(mini)
	if k <= 8 {
		best := mini[0]
		probes := 1
		for i := 1; i < k; i++ {
			probes++
			if isBetterSupportRay(cur, best, mini[i]) {
				best = mini[i]
			}
		}
		return best, probes
	}

	lo, hi := 0, k
	probes := 0
	best := mini[0]
	for hi-lo > 3 {
		mid := (lo + hi) / 2
		probes += 2
		candM := mini[mid%k]
		if isBetterSupportRay(cur, best, candM) {
			best = candM
		}
		nxt := mini[(mid+1)%k]
		prv := mini[(mid-1+k)%k]
		if isBetterSupportRay(cur, candM, nxt) {
			lo = mid
		} else if isBetterSupportRay(cur, candM, prv) {
			hi = mid
		} else {
			return candM, probes
		}
	}
	for i := lo; i <= hi; i++ {
		probes++
		cand := mini[(i%k+k)%k]
		if isBetterSupportRay(cur, best, cand) {
			best = cand
		}
	}
	return best, probes
}

// CertifyChanHull executes Timothy Chan's O(n log h) shattered-subhull algorithm
// with double-exponential squaring guesses m_t = min(n, 2^(2^t)).
func CertifyChanHull(spec ChanHullSpec) (*ChanHullReport, error) {
	n := len(spec.Samples)
	if n < 3 {
		return nil, errors.New("chanhull: at least 3 samples are required")
	}
	if spec.MaxLatencyCapMS <= 0 || spec.MaxJitterCapMS <= 0 {
		return nil, errors.New("chanhull: max_latency_cap_ms and max_jitter_cap_ms must be positive")
	}
	for i, s := range spec.Samples {
		if math.IsNaN(s.LatencyMS) || math.IsInf(s.LatencyMS, 0) || math.IsNaN(s.JitterMS) || math.IsInf(s.JitterMS, 0) {
			return nil, fmt.Errorf("chanhull: non-finite sample at %d", i)
		}
	}

	// Global leftmost anchor p_0 in O(n)
	p0 := spec.Samples[0]
	for _, s := range spec.Samples[1:] {
		if s.LatencyMS < p0.LatencyMS-1e-12 || (math.Abs(s.LatencyMS-p0.LatencyMS) <= 1e-12 && s.JitterMS < p0.JitterMS) {
			p0 = s
		}
	}

	trialsRun := 0
	incompleteTrials := 0
	convergedM := n
	finalMiniCnt := 1
	totalTangentProbes := 0
	closed := false
	var hullPts []ChanSamplePoint
	var hullSubIDs []int

	// Double-exponential squaring schedule: exp = 2, 4, 8, 16 -> m = 4, 16, 256, 65536...
	expBits := 2
	for guard := 0; guard < 8; guard++ {
		mGuess := n
		if expBits < 30 && (1<<expBits) < n {
			mGuess = 1 << expBits
		}
		trialsRun++

		// Partition n samples into ceil(n / mGuess) mini-hulls
		var miniHulls [][]ChanSamplePoint
		for start := 0; start < n; start += mGuess {
			end := min(n, start+mGuess)
			miniHulls = append(miniHulls, buildMiniHullCCW(spec.Samples[start:end]))
		}

		trialHull := []ChanSamplePoint{p0}
		trialSubID := []int{0}
		for gIdx, mh := range miniHulls {
			for _, v := range mh {
				if distSqChan(v, p0) <= 1e-20 {
					trialSubID[0] = gIdx
				}
			}
		}

		cur := p0
		trialClosed := false
		for step := 0; step < mGuess; step++ {
			var bestNext ChanSamplePoint
			bestSub := 0
			hasBest := false
			for gIdx, mh := range miniHulls {
				tang, pr := rightTangentOnMiniHull(cur, mh)
				totalTangentProbes += pr
				if distSqChan(cur, tang) <= 1e-20 {
					continue
				}
				if !hasBest || isBetterSupportRay(cur, bestNext, tang) {
					bestNext = tang
					bestSub = gIdx
					hasBest = true
				}
			}
			if !hasBest {
				break
			}
			if distSqChan(bestNext, p0) <= 1e-18 {
				trialClosed = true
				break
			}
			trialHull = append(trialHull, bestNext)
			trialSubID = append(trialSubID, bestSub)
			cur = bestNext
		}

		if trialClosed {
			closed = true
			convergedM = mGuess
			finalMiniCnt = len(miniHulls)
			hullPts = trialHull
			hullSubIDs = trialSubID
			break
		}
		incompleteTrials++
		if mGuess >= n {
			hullPts = trialHull
			hullSubIDs = trialSubID
			finalMiniCnt = len(miniHulls)
			break
		}
		expBits *= 2
	}

	h := len(hullPts)
	strictCCW := h >= 3
	supportOK := h >= 3
	area2 := 0.0
	perim := 0.0
	maxLat := 0.0
	maxJit := 0.0

	for k := 0; k < h; k++ {
		a := hullPts[k]
		b := hullPts[(k+1)%h]
		c := hullPts[(k+2)%h]
		if a.LatencyMS > maxLat {
			maxLat = a.LatencyMS
		}
		if a.JitterMS > maxJit {
			maxJit = a.JitterMS
		}
		area2 += a.LatencyMS*b.JitterMS - b.LatencyMS*a.JitterMS
		perim += math.Sqrt(distSqChan(a, b))
		if h >= 3 && crossChan(a, b, c) <= 1e-9 {
			strictCCW = false
		}
		for _, s := range spec.Samples {
			if crossChan(a, b, s) < -1e-7 {
				supportOK = false
				break
			}
		}
	}
	area := 0.5 * math.Abs(area2)
	if h < 3 {
		area = 0
	}

	items := make([]ChanExtremeVertexItem, h)
	for k := 0; k < h; k++ {
		pt := hullPts[k]
		nxt := hullPts[(k+1)%h]
		u := math.Max((pt.LatencyMS/spec.MaxLatencyCapMS)*100.0, (pt.JitterMS/spec.MaxJitterCapMS)*100.0)
		items[k] = ChanExtremeVertexItem{
			WrapStepIndex:    k,
			SampleLabel:      pt.SampleLabel,
			SourceSubhullID:  hullSubIDs[k],
			LatencyMS:        pt.LatencyMS,
			JitterMS:         pt.JitterMS,
			OutgoingEdgeLen:  math.Sqrt(distSqChan(pt, nxt)),
			ClampedExcursPct: max(8, min(100, int(math.Round(u)))),
		}
	}

	envUtilPct := math.Max((maxLat/spec.MaxLatencyCapMS)*100.0, (maxJit/spec.MaxJitterCapMS)*100.0)
	ringPct := max(0, min(100, int(math.Round(envUtilPct))))
	slaOK := maxLat <= spec.MaxLatencyCapMS && maxJit <= spec.MaxJitterCapMS

	verdict := "CERTIFIED_CHAN_SHATTERED_HULL_OPTIMAL"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Chan O(n log h) shattered hull certified: h=%d/%d in %d squaring trials (m*=%d, K=%d mini-hulls), max=(%.1fms, %.1fms), area=%.2f.",
		h, n, trialsRun, convergedM, finalMiniCnt, maxLat, maxJit, area)

	if !closed || !strictCCW || !supportOK || area <= 1e-6 || !slaOK {
		verdict = "VIOLATED_CHAN_ENVELOPE_SLA_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Chan shattered hull SLA breach: max=(%.1f/%.1fms, %.1f/%.1fms, %.1f%%), h=%d/%d, m*=%d.",
			maxLat, spec.MaxLatencyCapMS, maxJit, spec.MaxJitterCapMS, envUtilPct, h, n, convergedM)
	} else if envUtilPct >= 85.0 {
		verdict = "WARN_CHAN_SUBHULL_FLARE_NEAR_SLA_CAP"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Chan shattered hull valid near SLA cap: max=(%.1f/%.1fms, %.1f/%.1fms, %.1f%%), trials=%d (m*=%d, K=%d).",
			maxLat, spec.MaxLatencyCapMS, maxJit, spec.MaxJitterCapMS, envUtilPct, trialsRun, convergedM, finalMiniCnt)
	}

	name := spec.CloudName
	if name == "" {
		name = "chan-subhull-peering"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("chanhull|%s|%s|%d|%d|%d|%d|%.4f|%.2f|%s",
		name, preset, n, h, trialsRun, convergedM, area, envUtilPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &ChanHullReport{
		ProofID:                  "chn_" + digest[:12],
		CloudName:                name,
		Preset:                   preset,
		TotalSamplesN:            n,
		HullVerticesH:            h,
		SquaringTrialsRun:        trialsRun,
		IncompleteSubhullTrials:  incompleteTrials,
		ConvergedGuessM:          convergedM,
		FinalMiniHullsCount:      finalMiniCnt,
		TangentQueriesCount:      totalTangentProbes,
		MaxHullLatencyMS:         maxLat,
		MaxHullJitterMS:          maxJit,
		MaxLatencyCapMS:          spec.MaxLatencyCapMS,
		MaxJitterCapMS:           spec.MaxJitterCapMS,
		ShoelaceHullArea:         area,
		HullPerimeter:            perim,
		EnvelopeUtilizationPct:   envUtilPct,
		ClampedEnvelopeRingPct:   ringPct,
		SupportHalfspaceVerified: supportOK,
		StrictCCWHullVerified:    strictCCW,
		SubhullClosureVerified:   closed,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		ExtremeVertices:          items,
		Verdict:                  verdict,
		GateChanHullSafe:         gateSafe,
		ProofDigestSHA256:        digest,
	}, nil
}
