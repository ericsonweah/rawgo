// Package monotonechain implements A. M. Andrew's (1979) polar-angle-free
// O(n log n) lexicographic Lower/Upper Monotone Chain convex envelope algorithm
// paired with directional Minkowski support-function certification across
// multi-POP peering latency-jitter telemetry clouds.
package monotonechain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
)

// MonotoneSamplePoint represents one peering telemetry observation (LatencyMS, JitterMS).
type MonotoneSamplePoint struct {
	SampleLabel string  `json:"sample_label"`
	LatencyMS   float64 `json:"latency_ms"`
	JitterMS    float64 `json:"jitter_ms"`
}

// MonotoneChainSpec defines a multi-POP peering cloud and SLA support bounds.
type MonotoneChainSpec struct {
	CloudName       string                `json:"cloud_name"`
	Preset          string                `json:"preset,omitempty"`
	Samples         []MonotoneSamplePoint `json:"samples"`
	MaxLatencyCapMS float64               `json:"max_latency_cap_ms"`
	MaxJitterCapMS  float64               `json:"max_jitter_cap_ms"`
}

// MonotoneChainVertexItem captures one extreme vertex along the Lower or Upper chain.
type MonotoneChainVertexItem struct {
	HullOrderIndex   int     `json:"hull_order_index"`
	SampleLabel      string  `json:"sample_label"`
	ChainMembership  string  `json:"chain_membership"`
	LatencyMS        float64 `json:"latency_ms"`
	JitterMS         float64 `json:"jitter_ms"`
	EdgeSpanLen      float64 `json:"edge_span_len"`
	ClampedStressPct int     `json:"clamped_stress_pct"`
}

// MonotoneChainReport contains the machine-checkable Andrew Monotone Chain envelope certificate.
type MonotoneChainReport struct {
	ProofID                   string                    `json:"proof_id"`
	CloudName                 string                    `json:"cloud_name"`
	Preset                    string                    `json:"preset"`
	InputSamplesCount         int                       `json:"input_samples_count"`
	UniqueSortedCount         int                       `json:"unique_sorted_count"`
	LowerChainVertices        int                       `json:"lower_chain_vertices"`
	UpperChainVertices        int                       `json:"upper_chain_vertices"`
	TotalHullVertices         int                       `json:"total_hull_vertices"`
	ConcaveTurnsPopped        int                       `json:"concave_turns_popped"`
	MaxHullLatencyMS          float64                   `json:"max_hull_latency_ms"`
	MaxHullJitterMS           float64                   `json:"max_hull_jitter_ms"`
	MaxLatencyCapMS           float64                   `json:"max_latency_cap_ms"`
	MaxJitterCapMS            float64                   `json:"max_jitter_cap_ms"`
	EnvelopeShoelaceArea      float64                   `json:"envelope_shoelace_area"`
	EnvelopePerimeter         float64                   `json:"envelope_perimeter"`
	EnvelopeUtilizationPct    float64                   `json:"envelope_utilization_pct"`
	ClampedEnvelopeRingPct    int                       `json:"clamped_envelope_ring_pct"`
	LexicographicOrderOK      bool                      `json:"lexicographic_order_ok"`
	MinkowskiSupportVerified  bool                      `json:"minkowski_support_verified"`
	StrictCCWChainsVerified   bool                      `json:"strict_ccw_chains_verified"`
	AssuranceScorePct         int                       `json:"assurance_score_pct"`
	Diagnostic                string                    `json:"diagnostic"`
	HullVertices              []MonotoneChainVertexItem `json:"hull_vertices"`
	Verdict                   string                    `json:"verdict"`
	GateMonotoneChainSafe     bool                      `json:"gate_monotone_chain_safe"`
	ProofDigestSHA256         string                    `json:"proof_digest_sha256"`
}

func crossMonotone(o, a, b MonotoneSamplePoint) float64 {
	return (a.LatencyMS-o.LatencyMS)*(b.JitterMS-o.JitterMS) - (a.JitterMS-o.JitterMS)*(b.LatencyMS-o.LatencyMS)
}

func edgeDistMonotone(a, b MonotoneSamplePoint) float64 {
	return math.Hypot(a.LatencyMS-b.LatencyMS, a.JitterMS-b.JitterMS)
}

// PresetMonotoneChainSpec returns deterministic 14-sample peering clouds with distinct lower/upper chains.
func PresetMonotoneChainSpec(preset, cloudName string) MonotoneChainSpec {
	name := cloudName
	if name == "" {
		name = "monotone-chain-peering-v53"
	}
	interior := []MonotoneSamplePoint{
		{SampleLabel: "pop_iad_int1", LatencyMS: 15.5, JitterMS: 2.3},
		{SampleLabel: "pop_iad_int2", LatencyMS: 18.0, JitterMS: 3.1},
		{SampleLabel: "pop_ewr_int3", LatencyMS: 19.5, JitterMS: 2.0},
		{SampleLabel: "pop_ord_int4", LatencyMS: 21.0, JitterMS: 3.7},
		{SampleLabel: "pop_ord_int5", LatencyMS: 22.5, JitterMS: 2.6},
		{SampleLabel: "pop_dfw_int6", LatencyMS: 24.5, JitterMS: 3.3},
		{SampleLabel: "pop_atl_int7", LatencyMS: 17.0, JitterMS: 3.9},
		{SampleLabel: "pop_cmh_int8", LatencyMS: 25.5, JitterMS: 2.4},
	}

	switch preset {
	case "upper_pareto_ridge_near_sla_cap_warn":
		// 6-vertex bi-chain envelope where upper northeast vertex reaches (38.2ms, 6.7ms) vs (42.0ms, 7.5ms) = 91.0% warn.
		outer := []MonotoneSamplePoint{
			{SampleLabel: "west_anchor_0", LatencyMS: 10.0, JitterMS: 2.2},
			{SampleLabel: "low_south_1", LatencyMS: 17.5, JitterMS: 0.9},
			{SampleLabel: "low_southeast_2", LatencyMS: 29.0, JitterMS: 1.4},
			{SampleLabel: "east_ridge_3", LatencyMS: 38.2, JitterMS: 4.1},
			{SampleLabel: "up_northeast_4", LatencyMS: 26.0, JitterMS: 6.7},
			{SampleLabel: "up_northwest_5", LatencyMS: 13.5, JitterMS: 5.2},
		}
		return MonotoneChainSpec{
			CloudName:       name,
			Preset:          preset,
			Samples:         append(interior, outer...),
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	case "monotone_support_cone_sla_breach":
		// Upper-east congestion vertex (51.5ms, 9.8ms) breaches both 42.0ms latency and 7.5ms jitter SLA caps.
		outer := []MonotoneSamplePoint{
			{SampleLabel: "west_anchor_0", LatencyMS: 10.0, JitterMS: 2.2},
			{SampleLabel: "low_south_1", LatencyMS: 18.0, JitterMS: 1.0},
			{SampleLabel: "low_southeast_2", LatencyMS: 31.0, JitterMS: 1.6},
			{SampleLabel: "east_spike_3", LatencyMS: 51.5, JitterMS: 9.8},
			{SampleLabel: "up_northwest_4", LatencyMS: 13.5, JitterMS: 5.4},
		}
		return MonotoneChainSpec{
			CloudName:       name,
			Preset:          preset,
			Samples:         append(interior, outer...),
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	default:
		if preset == "" {
			preset = "certified_monotone_chain_bichain_safe"
		}
		// Clean 6-vertex hexagon (LowerChain=4, UpperChain=4 -> 6 CCW extreme vertices, 71.4% util <= 85%).
		outer := []MonotoneSamplePoint{
			{SampleLabel: "west_anchor_0", LatencyMS: 10.0, JitterMS: 2.2},
			{SampleLabel: "low_south_1", LatencyMS: 16.0, JitterMS: 1.0},
			{SampleLabel: "low_southeast_2", LatencyMS: 26.0, JitterMS: 1.3},
			{SampleLabel: "east_anchor_3", LatencyMS: 30.0, JitterMS: 3.4},
			{SampleLabel: "up_northeast_4", LatencyMS: 23.0, JitterMS: 5.1},
			{SampleLabel: "up_northwest_5", LatencyMS: 13.0, JitterMS: 4.7},
		}
		return MonotoneChainSpec{
			CloudName:       name,
			Preset:          preset,
			Samples:         append(interior, outer...),
			MaxLatencyCapMS: 42.0,
			MaxJitterCapMS:  7.5,
		}
	}
}

// CertifyMonotoneChainEnvelope executes Andrew's O(n log n) polar-angle-free
// lower/upper monotone chain construction and Minkowski support certification.
func CertifyMonotoneChainEnvelope(spec MonotoneChainSpec) (*MonotoneChainReport, error) {
	n := len(spec.Samples)
	if n < 3 {
		return nil, errors.New("monotonechain: at least 3 samples are required")
	}
	if spec.MaxLatencyCapMS <= 0 || spec.MaxJitterCapMS <= 0 {
		return nil, errors.New("monotonechain: max_latency_cap_ms and max_jitter_cap_ms must be positive")
	}
	pts := make([]MonotoneSamplePoint, n)
	for i, s := range spec.Samples {
		if math.IsNaN(s.LatencyMS) || math.IsInf(s.LatencyMS, 0) || math.IsNaN(s.JitterMS) || math.IsInf(s.JitterMS, 0) {
			return nil, fmt.Errorf("monotonechain: non-finite sample at %d", i)
		}
		pts[i] = s
	}

	// Step 1: Pure lexicographic sort (LatencyMS asc, JitterMS asc) — zero atan2 calls!
	sort.Slice(pts, func(i, j int) bool {
		if math.Abs(pts[i].LatencyMS-pts[j].LatencyMS) > 1e-12 {
			return pts[i].LatencyMS < pts[j].LatencyMS
		}
		if math.Abs(pts[i].JitterMS-pts[j].JitterMS) > 1e-12 {
			return pts[i].JitterMS < pts[j].JitterMS
		}
		return pts[i].SampleLabel < pts[j].SampleLabel
	})

	uniq := make([]MonotoneSamplePoint, 0, n)
	for _, p := range pts {
		if len(uniq) == 0 || edgeDistMonotone(uniq[len(uniq)-1], p) > 1e-11 {
			uniq = append(uniq, p)
		}
	}
	m := len(uniq)
	lexOK := true
	for i := 0; i < m-1; i++ {
		if uniq[i].LatencyMS > uniq[i+1].LatencyMS+1e-12 {
			lexOK = false
			break
		}
	}

	popped := 0
	lower := make([]MonotoneSamplePoint, 0, m)
	for i := 0; i < m; i++ {
		for len(lower) >= 2 && crossMonotone(lower[len(lower)-2], lower[len(lower)-1], uniq[i]) <= 1e-10 {
			lower = lower[:len(lower)-1]
			popped++
		}
		lower = append(lower, uniq[i])
	}

	upper := make([]MonotoneSamplePoint, 0, m)
	for i := m - 1; i >= 0; i-- {
		for len(upper) >= 2 && crossMonotone(upper[len(upper)-2], upper[len(upper)-1], uniq[i]) <= 1e-10 {
			upper = upper[:len(upper)-1]
			popped++
		}
		upper = append(upper, uniq[i])
	}

	var hull []MonotoneSamplePoint
	var chainRole []string
	if m <= 2 {
		hull = append(hull, uniq...)
		for range uniq {
			chainRole = append(chainRole, "DEGENERATE_ENDPOINT")
		}
	} else {
		for idx := 0; idx < len(lower)-1; idx++ {
			hull = append(hull, lower[idx])
			if idx == 0 {
				chainRole = append(chainRole, "WEST_SHARED_ANCHOR")
			} else {
				chainRole = append(chainRole, "LOWER_MONOTONE_CHAIN")
			}
		}
		for idx := 0; idx < len(upper)-1; idx++ {
			hull = append(hull, upper[idx])
			if idx == 0 {
				chainRole = append(chainRole, "EAST_SHARED_ANCHOR")
			} else {
				chainRole = append(chainRole, "UPPER_MONOTONE_CHAIN")
			}
		}
	}

	h := len(hull)
	strictCCW := h >= 3
	area2 := 0.0
	perim := 0.0
	maxLat := 0.0
	maxJit := 0.0
	for k := 0; k < h; k++ {
		a := hull[k]
		b := hull[(k+1)%h]
		c := hull[(k+2)%h]
		if a.LatencyMS > maxLat {
			maxLat = a.LatencyMS
		}
		if a.JitterMS > maxJit {
			maxJit = a.JitterMS
		}
		area2 += a.LatencyMS*b.JitterMS - b.LatencyMS*a.JitterMS
		perim += edgeDistMonotone(a, b)
		if h >= 3 && crossMonotone(a, b, c) <= 1e-9 {
			strictCCW = false
		}
	}
	area := 0.5 * math.Abs(area2)
	if h < 3 {
		area = 0
	}

	// Minkowski directional support function check across 16 compass angles:
	// max_{v in H} <d, v> == max_{p in S} <d, p>
	minkowskiOK := h >= 3
	for dir := 0; dir < 16 && minkowskiOK; dir++ {
		theta := (2.0 * math.Pi * float64(dir)) / 16.0
		dx, dy := math.Cos(theta), math.Sin(theta)
		supH := math.Inf(-1)
		for _, v := range hull {
			val := dx*v.LatencyMS + dy*v.JitterMS
			if val > supH {
				supH = val
			}
		}
		supS := math.Inf(-1)
		for _, p := range spec.Samples {
			val := dx*p.LatencyMS + dy*p.JitterMS
			if val > supS {
				supS = val
			}
		}
		if math.Abs(supH-supS) > 1e-8 {
			minkowskiOK = false
		}
	}

	items := make([]MonotoneChainVertexItem, h)
	for k := 0; k < h; k++ {
		pt := hull[k]
		nxt := hull[(k+1)%h]
		u := math.Max((pt.LatencyMS/spec.MaxLatencyCapMS)*100.0, (pt.JitterMS/spec.MaxJitterCapMS)*100.0)
		items[k] = MonotoneChainVertexItem{
			HullOrderIndex:   k,
			SampleLabel:      pt.SampleLabel,
			ChainMembership:  chainRole[k],
			LatencyMS:        pt.LatencyMS,
			JitterMS:         pt.JitterMS,
			EdgeSpanLen:      edgeDistMonotone(pt, nxt),
			ClampedStressPct: max(8, min(100, int(math.Round(u)))),
		}
	}

	envUtilPct := math.Max((maxLat/spec.MaxLatencyCapMS)*100.0, (maxJit/spec.MaxJitterCapMS)*100.0)
	ringPct := max(0, min(100, int(math.Round(envUtilPct))))
	slaOK := maxLat <= spec.MaxLatencyCapMS && maxJit <= spec.MaxJitterCapMS

	verdict := "CERTIFIED_MONOTONE_CHAIN_ENVELOPE_SAFE"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Andrew Monotone Chain certified: lower=%d, upper=%d -> h=%d/%d CCW vertices (popped=%d), Minkowski support=%v, area=%.2f.",
		len(lower), len(upper), h, n, popped, minkowskiOK, area)

	if !lexOK || !strictCCW || !minkowskiOK || area <= 1e-6 || !slaOK {
		verdict = "VIOLATED_MONOTONE_CHAIN_SLA_BREACH"
		gateSafe = false
		score = 20
		ringPct = 100
		diag = fmt.Sprintf("Monotone Chain SLA breach: max=(%.1f/%.1fms, %.1f/%.1fms, %.1f%%), h=%d (lower=%d, upper=%d).",
			maxLat, spec.MaxLatencyCapMS, maxJit, spec.MaxJitterCapMS, envUtilPct, h, len(lower), len(upper))
	} else if envUtilPct >= 85.0 {
		verdict = "WARN_UPPER_CHAIN_RIDGE_NEAR_SLA_CAP"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Monotone Chain envelope valid near SLA cap: max=(%.1f/%.1fms, %.1f/%.1fms, %.1f%%), lower=%d, upper=%d.",
			maxLat, spec.MaxLatencyCapMS, maxJit, spec.MaxJitterCapMS, envUtilPct, len(lower), len(upper))
	}

	name := spec.CloudName
	if name == "" {
		name = "monotone-chain-peering"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("monotonechain|%s|%s|%d|%d|%d|%d|%.4f|%.2f|%s",
		name, preset, n, len(lower), len(upper), h, area, envUtilPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &MonotoneChainReport{
		ProofID:                  "mch_" + digest[:12],
		CloudName:                name,
		Preset:                   preset,
		InputSamplesCount:        n,
		UniqueSortedCount:        m,
		LowerChainVertices:       len(lower),
		UpperChainVertices:       len(upper),
		TotalHullVertices:        h,
		ConcaveTurnsPopped:       popped,
		MaxHullLatencyMS:         maxLat,
		MaxHullJitterMS:          maxJit,
		MaxLatencyCapMS:          spec.MaxLatencyCapMS,
		MaxJitterCapMS:           spec.MaxJitterCapMS,
		EnvelopeShoelaceArea:     area,
		EnvelopePerimeter:        perim,
		EnvelopeUtilizationPct:   envUtilPct,
		ClampedEnvelopeRingPct:   ringPct,
		LexicographicOrderOK:     lexOK,
		MinkowskiSupportVerified: minkowskiOK,
		StrictCCWChainsVerified:  strictCCW,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		HullVertices:             items,
		Verdict:                  verdict,
		GateMonotoneChainSafe:    gateSafe,
		ProofDigestSHA256:        digest,
	}, nil
}
