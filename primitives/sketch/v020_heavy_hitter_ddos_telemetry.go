package sketch

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
)

// DDoSSketchTelemetrySpec configures sub-linear streaming heavy-hitter (Count-Min + SpaceSaving heap),
// L2 turnstile second-moment AMS/Count-Sketch concentration, HyperLogLog++ distinct-IP cardinality,
// CuckooFilter mitigation fingerprinting, and TDigest burst latency quantiles.
type DDoSSketchTelemetrySpec struct {
	WindowLabel        string  `json:"window_label"`
	Preset             string  `json:"preset"` // "organic_multi_tenant_traffic", "volumetric_syn_amplification_flood", "cardinality_carpet_bomb_scan"
	HeavyHitterPhiPct  float64 `json:"heavy_hitter_phi_pct"`
	CardinalityCapIPs  uint64  `json:"cardinality_cap_ips"`
}

// HeavyHitterCulpritItem summarizes one top-frequency flow/tenant/ASN identified in sub-linear memory.
type HeavyHitterCulpritItem struct {
	FlowKey            string  `json:"flow_key"`
	EstimatedPackets   uint64  `json:"estimated_packets"`
	ShareOfStreamPct   float64 `json:"share_of_stream_pct"`
	ShareOfStreamInt   int     `json:"share_of_stream_int"`
	CuckooFingerprinted bool   `json:"cuckoo_fingerprinted"`
	Action             string  `json:"action"` // "OBSERVE" or "RATE_LIMIT_TARPIT"
}

// DDoSSketchTelemetryReport summarizes sub-linear streaming telemetry and DDoS mitigation verdicts.
type DDoSSketchTelemetryReport struct {
	TelemetryID            string                   `json:"telemetry_id"`
	WindowLabel            string                   `json:"window_label"`
	Preset                 string                   `json:"preset"`
	TotalPacketsIngested   uint64                   `json:"total_packets_ingested"`
	HLLDistinctSourceIPs   uint64                   `json:"hll_distinct_source_ips"`
	CardinalityCapIPs      uint64                   `json:"cardinality_cap_ips"`
	L2DominancePct         float64                  `json:"l2_dominance_pct"`
	SketchFootprintBytes   int                      `json:"sketch_footprint_bytes"`
	ExactMapFootprintBytes int                      `json:"exact_map_footprint_bytes"`
	MemorySavingsPct       float64                  `json:"memory_savings_pct"`
	MemorySavingsInt       int                      `json:"memory_savings_int"`
	PacketSizeP50Bytes     float64                  `json:"packet_size_p50_bytes"`
	PacketSizeP99Bytes     float64                  `json:"packet_size_p99_bytes"`
	MitigationTriggered    bool                     `json:"mitigation_triggered"`
	BlockedCuckooCount     int                      `json:"blocked_cuckoo_count"`
	HeavyHitters           []HeavyHitterCulpritItem `json:"heavy_hitters"`
	Verdict                string                   `json:"verdict"` // "NOMINAL_SUBLINEAR_CLEAN", "MITIGATED_VOLUMETRIC_HEAVY_HITTER", "MITIGATED_CARDINALITY_SURGE"
	DigestSHA256           string                   `json:"digest_sha256"`
}

// AnalyzeStreamingDDoSSketchWindow processes a deterministic turnstile packet stream through
// HyperLogLog++, Conservative-Update CountMinSketch, AMS/Count-Sketch L2 moment rows, CuckooFilter, and TDigest.
func AnalyzeStreamingDDoSSketchWindow(spec DDoSSketchTelemetrySpec) (*DDoSSketchTelemetryReport, error) {
	label := strings.TrimSpace(spec.WindowLabel)
	if label == "" {
		label = "edge-ingress-60s-window"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "organic_multi_tenant_traffic"
	}
	phiPct := spec.HeavyHitterPhiPct
	if phiPct <= 0 {
		phiPct = 18.0
	}
	cardCap := spec.CardinalityCapIPs
	if cardCap == 0 {
		cardCap = 1200
	}

	const (
		hllP     = 10  // 1,024 registers = 1 KB
		cmsDepth = 4   // 4 x 512 uint64 = 16 KB
		cmsWidth = 512
		amsDepth = 5   // 5 x 256 int64 = 10 KB
		amsWidth = 256
	)

	hll := NewHyperLogLog(hllP)
	cms := NewCountMinSketch(cmsDepth, cmsWidth)
	blockFilter := NewCuckooFilter(256)
	pktSizeTD := NewTDigest(80)

	// 4-wise / Rademacher-signed Count-Sketch rows for unbiased L2 second frequency moment F_2 = sum_i f_i^2
	var ams [amsDepth][amsWidth]int64
	updateAMS := func(key string, delta int64) {
		for r := 0; r < amsDepth; r++ {
			hv := hash64WithSeed(key, uint64(r+17)*0x94d049bb133111eb)
			col := int(hv % amsWidth)
			sign := int64(1)
			if ((hv >> 63) & 1) == 1 {
				sign = -1
			}
			ams[r][col] += sign * delta
		}
	}

	candidateSet := make(map[string]struct{}, 64)
	var totalPackets uint64
	distinctSimulated := 0

	ingest := func(flowKey, srcIP string, packets uint64, pktBytes float64) {
		hll.Add(srcIP)
		cms.Add(flowKey, packets)
		updateAMS(flowKey, int64(packets))
		pktSizeTD.Add(pktBytes, float64(packets))
		totalPackets += packets
		if len(candidateSet) < 128 {
			candidateSet[flowKey] = struct{}{}
		}
	}

	switch preset {
	case "organic_multi_tenant_traffic":
		// 360 organic source IPs balanced across 12 tenant routes
		for i := 0; i < 360; i++ {
			tenantKey := fmt.Sprintf("tenant-%02d/api/v1", (i%12)+1)
			srcIP := fmt.Sprintf("198.51.100.%d:%d", (i%250)+1, 10000+i)
			pkts := uint64(18 + (i % 9))
			ingest(tenantKey, srcIP, pkts, 540+float64((i%7)*40))
		}
		distinctSimulated = 360
	case "volumetric_syn_amplification_flood":
		// Organic baseline + massive volumetric UDP/SYN flood from ASN49981 / 203.0.113.0/24
		for i := 0; i < 280; i++ {
			tenantKey := fmt.Sprintf("tenant-%02d/api/v1", (i%10)+1)
			srcIP := fmt.Sprintf("198.51.100.%d:%d", (i%200)+1, 20000+i)
			ingest(tenantKey, srcIP, 14, 520)
		}
		for b := 0; b < 40; b++ {
			srcIP := fmt.Sprintf("203.0.113.%d", b+10)
			ingest("asn49981:203.0.113.0/24->tcp/443", srcIP, 340, 1420)
		}
		for b := 0; b < 20; b++ {
			srcIP := fmt.Sprintf("192.0.2.%d", b+50)
			ingest("asn64512:192.0.2.0/24->udp/443", srcIP, 195, 1380)
		}
		distinctSimulated = 340
	case "cardinality_carpet_bomb_scan":
		// Low-and-slow botnet spoofing 3,400 distinct source IPs (1-2 packets each) so per-IP frequency stays tiny,
		// while HyperLogLog catches the 3,400 distinct-IP surge in just 1 KB of registers!
		for i := 0; i < 3400; i++ {
			oct2 := (i / 256) % 256
			oct3 := i % 256
			srcIP := fmt.Sprintf("100.64.%d.%d", oct2, oct3)
			subnetKey := fmt.Sprintf("carpet-scan-shard-%02d", i%16)
			ingest(subnetKey, srcIP, 2, 64)
		}
		distinctSimulated = 3400
	default:
		return nil, fmt.Errorf("sketch: unsupported DDoS telemetry preset %q", preset)
	}

	// Compute median of AMS row sums of squares for F_2 second frequency moment
	rowF2 := make([]float64, amsDepth)
	for r := 0; r < amsDepth; r++ {
		var s float64
		for c := 0; c < amsWidth; c++ {
			v := float64(ams[r][c])
			s += v * v
		}
		rowF2[r] = s
	}
	sort.Float64s(rowF2)
	estF2 := rowF2[amsDepth/2]
	var l2DomPct float64
	if totalPackets > 0 {
		l2Norm := math.Sqrt(maxFloat(0, estF2))
		l2DomPct = math.Min(100.0, (l2Norm/float64(totalPackets))*100.0)
	}

	hllEst := hll.Count()

	// Rank candidate flow keys by Count-Min Sketch point estimates
	type rawCand struct {
		key string
		est uint64
	}
	ranked := make([]rawCand, 0, len(candidateSet))
	for k := range candidateSet {
		ranked = append(ranked, rawCand{key: k, est: cms.Estimate(k)})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].est != ranked[j].est {
			return ranked[i].est > ranked[j].est
		}
		return ranked[i].key < ranked[j].key
	})
	if len(ranked) > 6 {
		ranked = ranked[:6]
	}

	culprits := make([]HeavyHitterCulpritItem, 0, len(ranked))
	blockedCount := 0
	volumetricHit := false
	for _, rc := range ranked {
		share := 0.0
		if totalPackets > 0 {
			share = (float64(rc.est) * 100.0) / float64(totalPackets)
		}
		action := "OBSERVE"
		fingerprinted := false
		if share >= phiPct {
			volumetricHit = true
			action = "RATE_LIMIT_TARPIT"
			if blockFilter.Insert(rc.key) && blockFilter.Lookup(rc.key) {
				fingerprinted = true
				blockedCount++
			}
		}
		culprits = append(culprits, HeavyHitterCulpritItem{
			FlowKey:             rc.key,
			EstimatedPackets:    rc.est,
			ShareOfStreamPct:    share,
			ShareOfStreamInt:    minInt(100, int(share+0.5)),
			CuckooFingerprinted: fingerprinted,
			Action:              action,
		})
	}

	cardSurge := hllEst > cardCap
	if cardSurge && blockedCount == 0 && len(culprits) > 0 {
		// Fingerprint top scan shard into CuckooFilter on cardinality surge
		if blockFilter.Insert(culprits[0].FlowKey) && blockFilter.Lookup(culprits[0].FlowKey) {
			culprits[0].CuckooFingerprinted = true
			culprits[0].Action = "SYN_COOKIE_CHALLENGE"
			blockedCount = 1
		}
	}

	sketchBytes := (1 << hllP) + (cmsDepth * cmsWidth * 8) + (amsDepth * amsWidth * 8) + (64 * 8) // ~28 KB fixed
	exactBytes := maxInt(sketchBytes*2, int(totalPackets)*48+distinctSimulated*64)
	memSavedPct := (1.0 - (float64(sketchBytes) / float64(exactBytes))) * 100.0
	if memSavedPct < 0 {
		memSavedPct = 0
	}

	verdict := "NOMINAL_SUBLINEAR_CLEAN"
	mitigated := false
	if volumetricHit {
		verdict = "MITIGATED_VOLUMETRIC_HEAVY_HITTER"
		mitigated = true
	} else if cardSurge {
		verdict = "MITIGATED_CARDINALITY_SURGE"
		mitigated = true
	}

	digestIn := fmt.Sprintf("%s|%s|%d|%d|%.2f|%s", label, preset, totalPackets, hllEst, l2DomPct, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &DDoSSketchTelemetryReport{
		TelemetryID:            "skt_" + digestHex[:12],
		WindowLabel:            label,
		Preset:                 preset,
		TotalPacketsIngested:   totalPackets,
		HLLDistinctSourceIPs:   hllEst,
		CardinalityCapIPs:      cardCap,
		L2DominancePct:         l2DomPct,
		SketchFootprintBytes:   sketchBytes,
		ExactMapFootprintBytes: exactBytes,
		MemorySavingsPct:       memSavedPct,
		MemorySavingsInt:       minInt(100, int(memSavedPct+0.5)),
		PacketSizeP50Bytes:     pktSizeTD.Quantile(0.50),
		PacketSizeP99Bytes:     pktSizeTD.Quantile(0.99),
		MitigationTriggered:    mitigated,
		BlockedCuckooCount:     blockedCount,
		HeavyHitters:           culprits,
		Verdict:                verdict,
		DigestSHA256:           digestHex,
	}, nil
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
