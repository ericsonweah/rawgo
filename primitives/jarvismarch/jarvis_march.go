// Package jarvismarch implements O(n*h) output-sensitive Jarvis March (Gift-Wrapping)
// extreme-hull and support-hyperplane certification across dense multi-POP peering
// latency-jitter telemetry clouds without sorting interior samples.
package jarvismarch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
)

// JarvisSamplePoint represents one peering telemetry observation (LatencyMS, JitterMS).
type JarvisSamplePoint struct {
	SampleLabel string  `json:"sample_label"`
	LatencyMS   float64 `json:"latency_ms"`
	JitterMS    float64 `json:"jitter_ms"`
}

// JarvisMarchSpec defines a dense peering point cloud and outer SLA support caps.
type JarvisMarchSpec struct {
	CloudName       string              `json:"cloud_name"`
	Preset          string              `json:"preset,omitempty"`
	Samples         []JarvisSamplePoint `json:"samples"`
	MaxLatencyCapMS float64             `json:"max_latency_cap_ms"`
	MaxJitterCapMS  float64             `json:"max_jitter_cap_ms"`
}

// JarvisWrappedVertexItem captures one extreme vertex discovered along the CCW gift-wrap boundary.
type JarvisWrappedVertexItem struct {
	WrapStepIndex     int     `json:"wrap_step_index"`
	SampleLabel       string  `json:"sample_label"`
	LatencyMS         float64 `json:"latency_ms"`
	JitterMS          float64 `json:"jitter_ms"`
	OutgoingEdgeLen   float64 `json:"outgoing_edge_len"`
	SupportStatus     string  `json:"support_status"`
	ClampedExcursPct  int     `json:"clamped_excurs_pct"`
}

// JarvisMarchReport contains the machine-checkable Jarvis March O(n*h) gift-wrapping certificate.
type JarvisMarchReport struct {
	ProofID                   string                    `json:"proof_id"`
	CloudName                 string                    `json:"cloud_name"`
	Preset                    string                    `json:"preset"`
	TotalSamplesN             int                       `json:"total_samples_n"`
	HullVerticesH             int                       `json:"hull_vertices_h"`
	InteriorSkippedCount      int                       `json:"interior_skipped_count"`
	OrientationComparisons    int                       `json:"orientation_comparisons"`
	OutputSensitivityPct      float64                   `json:"output_sensitivity_pct"`
	AnchorLeftmostSample      string                    `json:"anchor_leftmost_sample"`
	MaxHullLatencyMS          float64                   `json:"max_hull_latency_ms"`
	MaxHullJitterMS           float64                   `json:"max_hull_jitter_ms"`
	MaxLatencyCapMS           float64                   `json:"max_latency_cap_ms"`
	MaxJitterCapMS            float64                   `json:"max_jitter_cap_ms"`
	ShoelaceWrappedArea       float64                   `json:"shoelace_wrapped_area"`
	WrappedPerimeter          float64                   `json:"wrapped_perimeter"`
	EnvelopeUtilizationPct    float64                   `json:"envelope_utilization_pct"`
	ClampedEnvelopeRingPct    int                       `json:"clamped_envelope_ring_pct"`
	SupportHyperplaneVerified bool                      `json:"support_hyperplane_verified"`
	StrictCCWWrapVerified     bool                      `json:"strict_ccw_wrap_verified"`
	SLAEnvelopeSafeVerified   bool                      `json:"sla_envelope_safe_verified"`
	AssuranceScorePct         int                       `json:"assurance_score_pct"`
	Diagnostic                string                    `json:"diagnostic"`
	WrappedVertices           []JarvisWrappedVertexItem `json:"wrapped_vertices"`
	Verdict                   string                    `json:"verdict"`
	GateJarvisSafe            bool                      `json:"gate_jarvis_safe"`
	ProofDigestSHA256         string                    `json:"proof_digest_sha256"`
}

func crossJarvis(o, a, b JarvisSamplePoint) float64 {
	return (a.LatencyMS-o.LatencyMS)*(b.JitterMS-o.JitterMS) - (a.JitterMS-o.JitterMS)*(b.LatencyMS-o.LatencyMS)
}

func distSqJarvis(a, b JarvisSamplePoint) float64 {
	dx := a.LatencyMS - b.LatencyMS
	dy := a.JitterMS - b.JitterMS
	return dx*dx + dy*dy
}

// PresetJarvisMarchSpec returns deterministic 16-sample peering clouds with sparse outer hulls (h = 5 << n = 16).
func PresetJarvisMarchSpec(preset, cloudName string) JarvisMarchSpec {
	name := cloudName
	if name == "" {
		name = "jarvis-giftwrap-peering-v52"
	}
	interior := []JarvisSamplePoint{
		{SampleLabel: "int_iad_01", LatencyMS: 16.0, JitterMS: 2.1},
		{SampleLabel: "int_iad_02", LatencyMS: 17.5, JitterMS: 2.6},
		{SampleLabel: "int_ewr_03", LatencyMS: 19.0, JitterMS: 1.9},
		{SampleLabel: "int_ewr_04", LatencyMS: 20.5, JitterMS: 3.1},
		{SampleLabel: "int_ord_05", LatencyMS: 21.0, JitterMS: 2.4},
		{SampleLabel: "int_ord_06", LatencyMS: 22.5, JitterMS: 2.8},
		{SampleLabel: "int_dfw_07", LatencyMS: 23.0, JitterMS: 1.8},
		{SampleLabel: "int_dfw_08", LatencyMS: 24.5, JitterMS: 3.3},
		{SampleLabel: "int_atl_09", LatencyMS: 18.5, JitterMS: 3.4},
		{SampleLabel: "int_cmh_10", LatencyMS: 25.0, JitterMS: 2.5},
		{SampleLabel: "int_ash_11", LatencyMS: 19.5, JitterMS: 2.2},
	}

	switch preset {
	case "outlier_flare_near_sla_boundary_warn":
		// 5-vertex outer hull with east-west burst vertex at 36.8ms / 40.0ms cap (92.0% >= 86.0% warn).
		outer := []JarvisSamplePoint{
			{SampleLabel: "hull_anchor_min", LatencyMS: 11.0, JitterMS: 1.2},
			{SampleLabel: "hull_low_jitter", LatencyMS: 27.0, JitterMS: 0.9},
			{SampleLabel: "hull_flare_east", LatencyMS: 36.8, JitterMS: 3.8},
			{SampleLabel: "hull_peak_north", LatencyMS: 24.0, JitterMS: 5.6},
			{SampleLabel: "hull_west_flank", LatencyMS: 12.5, JitterMS: 4.4},
		}
		return JarvisMarchSpec{
			CloudName:       name,
			Preset:          preset,
			Samples:         append(outer, interior...),
			MaxLatencyCapMS: 40.0,
			MaxJitterCapMS:  7.0,
		}
	case "extreme_jitter_spike_or_degenerate_breach":
		// Extreme route-flap outlier at (52.0ms, 10.4ms) breaches both 40.0ms latency and 7.0ms jitter caps.
		outer := []JarvisSamplePoint{
			{SampleLabel: "hull_anchor_min", LatencyMS: 11.0, JitterMS: 1.2},
			{SampleLabel: "hull_low_jitter", LatencyMS: 28.0, JitterMS: 1.0},
			{SampleLabel: "hull_flap_spike", LatencyMS: 52.0, JitterMS: 10.4},
			{SampleLabel: "hull_west_flank", LatencyMS: 12.5, JitterMS: 4.5},
		}
		return JarvisMarchSpec{
			CloudName:       name,
			Preset:          preset,
			Samples:         append(outer, interior...),
			MaxLatencyCapMS: 40.0,
			MaxJitterCapMS:  7.0,
		}
	default:
		if preset == "" {
			preset = "certified_jarvis_giftwrap_compact_cloud"
		}
		// Compact 5-vertex outer pentagon wrapping 11 interior samples (h=5, n=16 -> h/n=31.25%), max util = 70.0%.
		outer := []JarvisSamplePoint{
			{SampleLabel: "hull_anchor_min", LatencyMS: 11.0, JitterMS: 1.2},
			{SampleLabel: "hull_low_jitter", LatencyMS: 25.0, JitterMS: 0.9},
			{SampleLabel: "hull_east_bound", LatencyMS: 28.0, JitterMS: 3.2},
			{SampleLabel: "hull_peak_north", LatencyMS: 21.0, JitterMS: 4.6},
			{SampleLabel: "hull_west_flank", LatencyMS: 12.5, JitterMS: 4.1},
		}
		return JarvisMarchSpec{
			CloudName:       name,
			Preset:          preset,
			Samples:         append(outer, interior...),
			MaxLatencyCapMS: 40.0,
			MaxJitterCapMS:  7.0,
		}
	}
}

// CertifyJarvisMarchHull executes O(n*h) output-sensitive gift-wrapping without sorting
// and certifies CCW support-hyperplane half-spaces and SLA bounds.
func CertifyJarvisMarchHull(spec JarvisMarchSpec) (*JarvisMarchReport, error) {
	n := len(spec.Samples)
	if n < 3 {
		return nil, errors.New("jarvismarch: at least 3 samples are required")
	}
	if spec.MaxLatencyCapMS <= 0 || spec.MaxJitterCapMS <= 0 {
		return nil, errors.New("jarvismarch: max_latency_cap_ms and max_jitter_cap_ms must be positive")
	}
	for i, s := range spec.Samples {
		if math.IsNaN(s.LatencyMS) || math.IsInf(s.LatencyMS, 0) || math.IsNaN(s.JitterMS) || math.IsInf(s.JitterMS, 0) {
			return nil, fmt.Errorf("jarvismarch: non-finite sample at %d", i)
		}
	}

	// Step 1: O(n) scan for leftmost (lowest LatencyMS, tie-broken by lowest JitterMS) anchor
	startIdx := 0
	for i := 1; i < n; i++ {
		if spec.Samples[i].LatencyMS < spec.Samples[startIdx].LatencyMS ||
			(math.Abs(spec.Samples[i].LatencyMS-spec.Samples[startIdx].LatencyMS) <= 1e-12 && spec.Samples[i].JitterMS < spec.Samples[startIdx].JitterMS) {
			startIdx = i
		}
	}

	// Step 2: O(n*h) Gift-Wrapping loop stepping purely from extreme vertex to extreme vertex
	hullIdx := make([]int, 0, n)
	cur := startIdx
	comparisons := 0
	for guard := 0; guard <= n; guard++ {
		hullIdx = append(hullIdx, cur)
		cand := (cur + 1) % n
		for r := 0; r < n; r++ {
			if r == cur {
				continue
			}
			comparisons++
			cr := crossJarvis(spec.Samples[cur], spec.Samples[cand], spec.Samples[r])
			if cr < -1e-9 || (math.Abs(cr) <= 1e-9 && distSqJarvis(spec.Samples[cur], spec.Samples[r]) > distSqJarvis(spec.Samples[cur], spec.Samples[cand])) {
				cand = r
			}
		}
		cur = cand
		if cur == startIdx {
			break
		}
	}

	h := len(hullIdx)
	strictCCW := h >= 3
	supportOK := h >= 3
	area2 := 0.0
	perim := 0.0
	maxLat := 0.0
	maxJit := 0.0

	for k := 0; k < h; k++ {
		a := spec.Samples[hullIdx[k]]
		b := spec.Samples[hullIdx[(k+1)%h]]
		c := spec.Samples[hullIdx[(k+2)%h]]
		if a.LatencyMS > maxLat {
			maxLat = a.LatencyMS
		}
		if a.JitterMS > maxJit {
			maxJit = a.JitterMS
		}
		area2 += a.LatencyMS*b.JitterMS - b.LatencyMS*a.JitterMS
		perim += math.Sqrt(distSqJarvis(a, b))
		if h >= 3 && crossJarvis(a, b, c) <= 1e-9 {
			strictCCW = false
		}
		for r := 0; r < n; r++ {
			if crossJarvis(a, b, spec.Samples[r]) < -1e-7 {
				supportOK = false
				break
			}
		}
	}
	area := 0.5 * math.Abs(area2)
	if h < 3 {
		area = 0
	}

	wrapped := make([]JarvisWrappedVertexItem, h)
	for k := 0; k < h; k++ {
		pt := spec.Samples[hullIdx[k]]
		nxt := spec.Samples[hullIdx[(k+1)%h]]
		u := math.Max((pt.LatencyMS/spec.MaxLatencyCapMS)*100.0, (pt.JitterMS/spec.MaxJitterCapMS)*100.0)
		st := "SUPPORT_SAFE"
		if pt.LatencyMS > spec.MaxLatencyCapMS || pt.JitterMS > spec.MaxJitterCapMS {
			st = "SLA_OUTLIER_BREACH"
		} else if u >= 86.0 {
			st = "BOUNDARY_FLARE_WARN"
		}
		wrapped[k] = JarvisWrappedVertexItem{
			WrapStepIndex:    k,
			SampleLabel:      pt.SampleLabel,
			LatencyMS:        pt.LatencyMS,
			JitterMS:         pt.JitterMS,
			OutgoingEdgeLen:  math.Sqrt(distSqJarvis(pt, nxt)),
			SupportStatus:    st,
			ClampedExcursPct: max(6, min(100, int(math.Round(u)))),
		}
	}

	outSensPct := (float64(h) / float64(n)) * 100.0
	envUtilPct := math.Max((maxLat/spec.MaxLatencyCapMS)*100.0, (maxJit/spec.MaxJitterCapMS)*100.0)
	ringPct := max(0, min(100, int(math.Round(envUtilPct))))
	slaOK := maxLat <= spec.MaxLatencyCapMS && maxJit <= spec.MaxJitterCapMS

	verdict := "CERTIFIED_JARVIS_GIFTWRAP_ENVELOPE_SAFE"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Jarvis March O(nh) gift-wrap certified: h=%d/%d extreme vertices (%.1f%% output-sensitive, %d orientation checks), max=(%.1fms, %.1fms), area=%.2f.",
		h, n, outSensPct, comparisons, maxLat, maxJit, area)

	if !strictCCW || !supportOK || area <= 1e-6 || !slaOK {
		verdict = "VIOLATED_GIFTWRAP_OUTLIER_SLA_BREACH"
		gateSafe = false
		score = 21
		ringPct = 100
		diag = fmt.Sprintf("Jarvis March envelope breach: max_latency=%.1f/%.1fms, max_jitter=%.1f/%.1fms, h=%d/%d, area=%.2f.",
			maxLat, spec.MaxLatencyCapMS, maxJit, spec.MaxJitterCapMS, h, n, area)
	} else if envUtilPct >= 86.0 {
		verdict = "WARN_HULL_FLARE_NEAR_SLA_BOUNDARY"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Jarvis March support hull valid with boundary flare warning: max=(%.1f/%.1fms, %.1f/%.1fms, %.1f%% util), h=%d/%d.",
			maxLat, spec.MaxLatencyCapMS, maxJit, spec.MaxJitterCapMS, envUtilPct, h, n)
	}

	name := spec.CloudName
	if name == "" {
		name = "jarvis-giftwrap-peering"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("jarvismarch|%s|%s|%d|%d|%d|%.4f|%.4f|%.2f|%s",
		name, preset, n, h, comparisons, area, perim, envUtilPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &JarvisMarchReport{
		ProofID:                   "jvm_" + digest[:12],
		CloudName:                 name,
		Preset:                    preset,
		TotalSamplesN:             n,
		HullVerticesH:             h,
		InteriorSkippedCount:      max(0, n-h),
		OrientationComparisons:    comparisons,
		OutputSensitivityPct:      outSensPct,
		AnchorLeftmostSample:      spec.Samples[startIdx].SampleLabel,
		MaxHullLatencyMS:          maxLat,
		MaxHullJitterMS:           maxJit,
		MaxLatencyCapMS:           spec.MaxLatencyCapMS,
		MaxJitterCapMS:            spec.MaxJitterCapMS,
		ShoelaceWrappedArea:       area,
		WrappedPerimeter:          perim,
		EnvelopeUtilizationPct:    envUtilPct,
		ClampedEnvelopeRingPct:    ringPct,
		SupportHyperplaneVerified: supportOK,
		StrictCCWWrapVerified:     strictCCW,
		SLAEnvelopeSafeVerified:   slaOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		WrappedVertices:           wrapped,
		Verdict:                   verdict,
		GateJarvisSafe:            gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
