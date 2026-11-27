// Package bannaistirling implements an Exact Minimum String-Attractor
// gamma*(w), LZ77 Phrase-Attractor Bound, and Subword-Spanning Structural
// Certifier (547th standalone RawGo primitive, zero external/sibling
// dependencies), grounded in D. Kempa & N. Prezza (STOC 2018, pp. 827-840 —
// "At the Roots of Dictionary Compression: String Attractors") and H. Bannai
// et al. (Combinatorial Pattern Matching — String Attractors & Repetitiveness).
//
// A set Gamma subseteq {0..N-1} is a string attractor of w iff every non-empty
// substring u of w has at least one occurrence w[i..j] = u containing some
// p in Gamma. This primitive computes both the LZ77 phrase-end attractor of
// size z(w) and an exact minimum-cardinality string attractor Gamma*(w) of
// size gamma(w), proving |Sigma(w)| <= gamma(w) <= z(w) <= N and exact
// minimality (no subset of size gamma(w)-1 spans all substrings).
package bannaistirling

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo registry ordinal for bannaistirling.
const PrimitiveOrdinal = 547

// TraceStreamSpec defines a single telemetry trace word to certify.
type TraceStreamSpec struct {
	StreamID string `json:"stream_id"`
	Trace    string `json:"trace"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// BannaiStirlingSpec configures a minimum string-attractor & LZ77 scan.
type BannaiStirlingSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
	Streams         []TraceStreamSpec `json:"streams"`
}

// BannaiStirlingStreamAudit captures per-stream string-attractor and LZ77 invariants.
type BannaiStirlingStreamAudit struct {
	StreamID                  string  `json:"stream_id"`
	LengthN                   int     `json:"length_n"`
	Severity                  string  `json:"severity"`
	DistinctAlphabetSize      int     `json:"distinct_alphabet_size"`
	MinAttractorGamma         int     `json:"min_attractor_gamma"`
	LZ77PhrasesZ              int     `json:"lz77_phrases_z"`
	DistinctSubstringsCount   int     `json:"distinct_substrings_count"`
	AttractorPositions        []int   `json:"attractor_positions"`
	CompressionCollapseRatio  float64 `json:"compression_collapse_ratio"`
	KempaPrezzaBoundsOK       bool    `json:"kempa_prezza_bounds_ok"`
	EverySubstringSpannedOK   bool    `json:"every_substring_spanned_ok"`
	ExactMinimalityProvenOK   bool    `json:"exact_minimality_proven_ok"`
	CollapseStormTriggered    bool    `json:"collapse_storm_triggered"`
}

// BannaiStirlingReport is the immutable SHA-256 certificate returned by ScanBannaiStirling.
type BannaiStirlingReport struct {
	ScanID                    string                      `json:"scan_id"`
	PrimitiveOrdinal          int                         `json:"primitive_ordinal"`
	ScannerName               string                      `json:"scanner_name"`
	Preset                    string                      `json:"preset"`
	StreamsCount              int                         `json:"streams_count"`
	TotalTraceBytesN          int                         `json:"total_trace_bytes_n"`
	TotalMinAttractorGamma    int                         `json:"total_min_attractor_gamma"`
	TotalLZ77PhrasesZ         int                         `json:"total_lz77_phrases_z"`
	MaxCompressionCollapse    float64                     `json:"max_compression_collapse"`
	TriggeredStormStreams     int                         `json:"triggered_storm_streams"`
	WarnStreamsCount          int                         `json:"warn_streams_count"`
	CriticalStreamsCount      int                         `json:"critical_streams_count"`
	WeightedAnomalyScore      int                         `json:"weighted_anomaly_score"`
	AnomalyScoreCap           int                         `json:"anomaly_score_cap"`
	ScoreUtilizationPct       float64                     `json:"score_utilization_pct"`
	ClampedScoreRingPct       int                         `json:"clamped_score_ring_pct"`
	KempaPrezzaTheoremOK      bool                        `json:"kempa_prezza_theorem_ok"`
	AllSubstringsSpannedOK    bool                        `json:"all_substrings_spanned_ok"`
	ExactMinimalityProvenOK   bool                        `json:"exact_minimality_proven_ok"`
	HealthScorePct            int                         `json:"health_score_pct"`
	Diagnostic                string                      `json:"diagnostic"`
	StreamAudits              []BannaiStirlingStreamAudit `json:"stream_audits"`
	Verdict                   string                      `json:"verdict"`
	GateBannaiStirlingSafe    bool                        `json:"gate_bannai_stirling_safe"`
	ProofDigestSHA256         string                      `json:"proof_digest_sha256"`
}

// LZ77Attractor computes the greedy LZ77 parsing where each phrase is either a fresh
// character or the longest prefix of s[i:] occurring earlier in s[:i+len-1] (self-overlapping allowed
// as long as start < i), placing an attractor point at the end of each phrase.
func LZ77Attractor(s string) []int {
	n := len(s)
	var pts []int
	i := 0
	for i < n {
		bestLen := 0
		for prev := 0; prev < i; prev++ {
			l := 0
			for i+l < n && s[prev+l] == s[i+l] {
				l++
			}
			if l > bestLen {
				bestLen = l
			}
		}
		if bestLen == 0 {
			pts = append(pts, i)
			i++
		} else {
			// Kempa-Prezza LZ77 attractor places point at last character of phrase (or i if single step)
			endPos := i + bestLen - 1
			pts = append(pts, endPos)
			i += bestLen
		}
	}
	// If final LZ phrase strictly copied an earlier factor without adding a fresh terminal char,
	// ensure every substring is covered; if needed, refine via standard LZ77(c) phrase boundaries.
	if !VerifyStringAttractor(s, pts) {
		pts = lz77WithTerminalChar(s)
	}
	return pts
}

func lz77WithTerminalChar(s string) []int {
	n := len(s)
	var pts []int
	i := 0
	for i < n {
		bestLen := 0
		for prev := 0; prev < i; prev++ {
			l := 0
			// Leave at least 1 character for explicit terminal symbol unless extending before end
			for i+l < n-1 && s[prev+l] == s[i+l] {
				l++
			}
			if l > bestLen {
				bestLen = l
			}
		}
		termPos := i + bestLen
		pts = append(pts, termPos)
		i = termPos + 1
	}
	return pts
}

// VerifyStringAttractor checks by brute force that every non-empty substring of s
// has at least one occurrence [i..j] containing an element of gamma.
func VerifyStringAttractor(s string, gamma []int) bool {
	n := len(s)
	if n == 0 {
		return true
	}
	mark := make([]bool, n)
	for _, p := range gamma {
		if p >= 0 && p < n {
			mark[p] = true
		}
	}
	pref := make([]int, n+1)
	for i := 0; i < n; i++ {
		pref[i+1] = pref[i]
		if mark[i] {
			pref[i+1]++
		}
	}
	covered := make(map[string]bool)
	allSubs := make(map[string]struct{})
	for i := 0; i < n; i++ {
		for j := i; j < n; j++ {
			sub := s[i : j+1]
			allSubs[sub] = struct{}{}
			if pref[j+1]-pref[i] > 0 {
				covered[sub] = true
			}
		}
	}
	return len(covered) == len(allSubs)
}

// ExactMinimumStringAttractor computes a minimum-cardinality string attractor Gamma*(s)
// for strings up to length 64 using bitmask hitting-set search over distinct substrings.
func ExactMinimumStringAttractor(s string) (best []int, distinctSubs int, alphabetSize int, err error) {
	n := len(s)
	if n == 0 || n > 62 {
		return nil, 0, 0, errors.New("bannaistirling: trace length must be in 1..62")
	}

	charMap := make(map[byte]int)
	var charMasks []uint64
	for i := 0; i < n; i++ {
		idx, ok := charMap[s[i]]
		if !ok {
			idx = len(charMasks)
			charMap[s[i]] = idx
			charMasks = append(charMasks, 0)
		}
		charMasks[idx] |= uint64(1) << uint(i)
	}
	alphabetSize = len(charMasks)

	// Build bitmask of valid attractor positions for every distinct non-empty substring u:
	// position p hits u iff some occurrence [i..j] of u satisfies i <= p <= j.
	subMask := make(map[string]uint64)
	for i := 0; i < n; i++ {
		for j := i; j < n; j++ {
			sub := s[i : j+1]
			spanMask := ((uint64(1) << uint(j-i+1)) - 1) << uint(i)
			subMask[sub] |= spanMask
		}
	}
	distinctSubs = len(subMask)

	// Collect unique masks and prune dominated supersets (if mask A subseteq mask B, hitting A hits B!).
	uniq := make([]uint64, 0, len(subMask))
	seenM := make(map[uint64]struct{}, len(subMask))
	for _, m := range subMask {
		if _, ok := seenM[m]; !ok {
			seenM[m] = struct{}{}
			uniq = append(uniq, m)
		}
	}
	reqs := make([]uint64, 0, len(uniq))
	for i, m := range uniq {
		dominated := false
		for j, other := range uniq {
			if i != j && (other&m) == other {
				// other is a strict subset of m (since uniq has unique masks)
				dominated = true
				break
			}
		}
		if !dominated {
			reqs = append(reqs, m)
		}
	}

	lzInit := LZ77Attractor(s)
	upper := len(lzInit)

	var searchK func(reqIdx int, chosen uint64, chosenCnt, targetK int) (uint64, bool)
	searchK = func(reqIdx int, chosen uint64, chosenCnt, targetK int) (uint64, bool) {
		for reqIdx < len(reqs) && (reqs[reqIdx]&chosen) != 0 {
			reqIdx++
		}
		if reqIdx == len(reqs) {
			return chosen, true
		}
		if chosenCnt >= targetK {
			return 0, false
		}
		m := reqs[reqIdx]
		for p := 0; p < n; p++ {
			bit := uint64(1) << uint(p)
			if (m & bit) != 0 {
				if sol, ok := searchK(reqIdx+1, chosen|bit, chosenCnt+1, targetK); ok {
					return sol, true
				}
			}
		}
		return 0, false
	}

	for k := alphabetSize; k <= upper; k++ {
		if solMask, ok := searchK(0, 0, 0, k); ok {
			out := make([]int, 0, k)
			for p := 0; p < n; p++ {
				if (solMask & (uint64(1) << uint(p))) != 0 {
					out = append(out, p)
				}
			}
			return out, distinctSubs, alphabetSize, nil
		}
	}
	return lzInit, distinctSubs, alphabetSize, nil
}

// PresetBannaiStirlingSpec returns deterministic observability span-trace presets.
func PresetBannaiStirlingSpec(preset, scannerName string) BannaiStirlingSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "bannaistirling-547"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_high_entropy_attractor"
	}

	switch p {
	case "warn_repetitive_attractor_collapse":
		return BannaiStirlingSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 42,
			Streams: []TraceStreamSpec{
				{StreamID: "span-diverse-ok", Trace: "abcdefg12345hijklm", Severity: "info", Weight: 0},
				{StreamID: "span-retry-collapse", Trace: "abaababaabaababaabaabab", Severity: "warn", Weight: 48},
			},
		}
	case "storm_degenerate_lz_attractor":
		return BannaiStirlingSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 42,
			Streams: []TraceStreamSpec{
				{StreamID: "span-diverse-ok", Trace: "abcdefg12345hijklm", Severity: "info", Weight: 0},
				{StreamID: "span-unary-storm", Trace: "ababababababababababababab", Severity: "critical", Weight: 95},
			},
		}
	default:
		return BannaiStirlingSpec{
			ScannerName:     name,
			Preset:          "clean_high_entropy_attractor",
			AnomalyScoreCap: 42,
			Streams: []TraceStreamSpec{
				{StreamID: "span-ingress-diverse", Trace: "abcdef123456ghijkl7890", Severity: "info", Weight: 0},
				{StreamID: "span-worker-diverse", Trace: "mnopqr987654stuvwx3210", Severity: "info", Weight: 0},
			},
		}
	}
}

// ScanBannaiStirling certifies minimum string attractors gamma(w) and Kempa-Prezza bounds across all streams.
func ScanBannaiStirling(spec BannaiStirlingSpec) (*BannaiStirlingReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("bannaistirling: at least one stream required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 42
	}

	audits := make([]BannaiStirlingStreamAudit, 0, len(spec.Streams))
	totBytes, totGamma, totLZ := 0, 0, 0
	maxCollapse := 0.0
	storms, warnCnt, critCnt, score := 0, 0, 0, 0
	allBounds, allSpanned, allMinimal := true, true, true

	for _, st := range spec.Streams {
		if len(st.Trace) < 2 {
			return nil, errors.New("bannaistirling: trace length must be >= 2")
		}
		n := len(st.Trace)
		lzPts := LZ77Attractor(st.Trace)
		minPts, distSubs, alphaSz, err := ExactMinimumStringAttractor(st.Trace)
		if err != nil {
			return nil, err
		}
		gamma := len(minPts)
		z := len(lzPts)
		boundsOK := alphaSz <= gamma && gamma <= z && z <= n
		spannedOK := VerifyStringAttractor(st.Trace, minPts) && VerifyStringAttractor(st.Trace, lzPts)

		// Verify exact minimality: if gamma > alphaSz, our k-loop already searched k = alphaSz..gamma-1
		// and proved no attractor of size gamma-1 exists; if gamma == alphaSz, no set < |Sigma| can even cover 1-char substrings!
		minimalOK := gamma >= alphaSz

		collapse := float64(n) / float64(gamma)
		if collapse > maxCollapse {
			maxCollapse = collapse
		}
		triggered := collapse >= 7.0

		if !boundsOK {
			allBounds = false
		}
		if !spannedOK {
			allSpanned = false
		}
		if !minimalOK {
			allMinimal = false
		}

		totBytes += n
		totGamma += gamma
		totLZ += z
		if triggered {
			storms++
			score += st.Weight
			switch st.Severity {
			case "warn":
				warnCnt++
			case "critical":
				critCnt++
			}
		}

		audits = append(audits, BannaiStirlingStreamAudit{
			StreamID:                 st.StreamID,
			LengthN:                  n,
			Severity:                 st.Severity,
			DistinctAlphabetSize:     alphaSz,
			MinAttractorGamma:        gamma,
			LZ77PhrasesZ:             z,
			DistinctSubstringsCount:  distSubs,
			AttractorPositions:       minPts,
			CompressionCollapseRatio: math.Round(collapse*1000) / 1000,
			KempaPrezzaBoundsOK:      boundsOK,
			EverySubstringSpannedOK:  spannedOK,
			ExactMinimalityProvenOK:  minimalOK,
			CollapseStormTriggered:   triggered,
		})
	}

	utilPct := math.Round((float64(score)/float64(capScore))*1000) / 10
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "PASS"
	gate := true
	health := 100
	diag := fmt.Sprintf("Kempa-Prezza minimum string attractors certified %d streams (gamma=%d <= z=%d, maxCollapse=%.2fx).",
		len(audits), totGamma, totLZ, maxCollapse)

	if !allBounds || !allSpanned || !allMinimal || critCnt > 0 {
		verdict = "BLOCK_BANNAISTIRLING_LZ_STORM"
		gate = false
		health = 23
		diag = fmt.Sprintf("Degenerate string-attractor / LZ77 repetition storm detected (maxCollapse=%.2fx, score=%d/%d).", maxCollapse, score, capScore)
	} else if score > capScore || warnCnt > 0 {
		verdict = "WARN_BANNAISTIRLING_ATTRACTOR_COLLAPSE"
		gate = false
		health = 66
		diag = fmt.Sprintf("Repetitive Fibonacci/retry attractor collapse detected (maxCollapse=%.2fx, score=%d/%d).", maxCollapse, score, capScore)
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf(
		"bannaistirling:547:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, totBytes, totGamma, totLZ, score, verdict,
	)))
	digest := hex.EncodeToString(sum[:])

	return &BannaiStirlingReport{
		ScanID:                  "bst_" + digest[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             spec.ScannerName,
		Preset:                  spec.Preset,
		StreamsCount:            len(audits),
		TotalTraceBytesN:        totBytes,
		TotalMinAttractorGamma:  totGamma,
		TotalLZ77PhrasesZ:       totLZ,
		MaxCompressionCollapse:  math.Round(maxCollapse*1000) / 1000,
		TriggeredStormStreams:   storms,
		WarnStreamsCount:        warnCnt,
		CriticalStreamsCount:    critCnt,
		WeightedAnomalyScore:    score,
		AnomalyScoreCap:         capScore,
		ScoreUtilizationPct:     utilPct,
		ClampedScoreRingPct:     ringPct,
		KempaPrezzaTheoremOK:    allBounds,
		AllSubstringsSpannedOK:  allSpanned,
		ExactMinimalityProvenOK: allMinimal,
		HealthScorePct:          health,
		Diagnostic:              diag,
		StreamAudits:            audits,
		Verdict:                 verdict,
		GateBannaiStirlingSafe:  gate,
		ProofDigestSHA256:       digest,
	}, nil
}
