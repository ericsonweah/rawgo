// Package kmp implements Knuth, Morris & Pratt's (1977, SIAM J. Comput. 6(2):323-350)
// O(N + M) prefix-border (pi-table) exact frame scanner with certified <= 2N
// streaming character comparison bounds for host supervision logs.
package kmp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// FrameSignature defines one telemetry or protocol frame pattern scanned via KMP.
type FrameSignature struct {
	RuleID        string `json:"rule_id"`
	Pattern       string `json:"pattern"`
	Role          string `json:"role"` // "CANARY_SYNC", "FALLBACK_WARN", "CRITICAL_DESYNC"
	PenaltyWeight int    `json:"penalty_weight"`
}

// KMPSpec configures a Knuth-Morris-Pratt O(N + M) prefix-border certification run.
type KMPSpec struct {
	ScannerName  string           `json:"scanner_name"`
	Preset       string           `json:"preset"`
	PenaltyCap   int              `json:"penalty_cap"`
	Signatures   []FrameSignature `json:"signatures"`
	FrameStream  string           `json:"frame_stream"`
}

// KMPMatchHit records one exact frame occurrence and the border-table statistics for its rule.
type KMPMatchHit struct {
	HitIndex         int    `json:"hit_index"`
	RuleID           string `json:"rule_id"`
	Pattern          string `json:"pattern"`
	Role             string `json:"role"`
	StartByteOffset  int    `json:"start_byte_offset"`
	EndByteOffset    int    `json:"end_byte_offset"`
	MaxBorderPi      int    `json:"max_border_pi"`
	ClampedOffsetPct int    `json:"clamped_offset_pct"`
}

// KMPReport summarizes a Knuth-Morris-Pratt O(N + M) prefix-border stream proof.
type KMPReport struct {
	ProofID                     string        `json:"proof_id"`
	ScannerName                 string        `json:"scanner_name"`
	Preset                      string        `json:"preset"`
	SignaturesCount             int           `json:"signatures_count"`
	TotalPatternBytesM          int           `json:"total_pattern_bytes_m"`
	StreamBytesN                int           `json:"stream_bytes_n"`
	MaxPrefixBorderPi           int           `json:"max_prefix_border_pi"`
	TotalPrepComparisons        int           `json:"total_prep_comparisons"`
	TotalScanComparisons        int           `json:"total_scan_comparisons"`
	BorderFallbackShifts        int           `json:"border_fallback_shifts"`
	MaxRuleComparisonsPerByte   float64       `json:"max_rule_comparisons_per_byte"`
	TotalMatchesCount           int           `json:"total_matches_count"`
	FallbackWarnMatches         int           `json:"fallback_warn_matches"`
	CriticalDesyncMatches       int           `json:"critical_desync_matches"`
	WeightedPenaltyScore        int           `json:"weighted_penalty_score"`
	PenaltyCap                  int           `json:"penalty_cap"`
	PenaltyUtilizationPct       float64       `json:"penalty_utilization_pct"`
	ClampedPenaltyRingPct       int           `json:"clamped_penalty_ring_pct"`
	BorderMaximalityVerified    bool          `json:"border_maximality_verified"`
	LinearTwoNBoundVerified     bool          `json:"linear_two_n_bound_verified"`
	NaiveSubstringAgreementOK   bool          `json:"naive_substring_agreement_ok"`
	AssuranceScorePct           int           `json:"assurance_score_pct"`
	Diagnostic                  string        `json:"diagnostic"`
	Matches                     []KMPMatchHit `json:"matches"`
	Verdict                     string        `json:"verdict"`
	GateKMPSafe                 bool          `json:"gate_kmp_safe"`
	ProofDigestSHA256           string        `json:"proof_digest_sha256"`
}

// PresetKMPSpec returns one of three deterministic KMP prefix-border telemetry scenarios.
func PresetKMPSpec(preset, scannerName string) KMPSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "kmp-prefix-border-v60"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_kmp_border_frame_sync_clean"
	}

	// Self-overlapping periodic prefixes ("ababab_sync", "aabaab_hb", "abab_flap")
	// exercise nontrivial pi[q] > 0 border fallbacks without ever backing up the input cursor!
	sigs := []FrameSignature{
		{RuleID: "kmp-sync-abab", Pattern: "ababab_sync", Role: "CANARY_SYNC", PenaltyWeight: 3},
		{RuleID: "kmp-hb-aab", Pattern: "aabaab_hb", Role: "CANARY_SYNC", PenaltyWeight: 3},
		{RuleID: "kmp-flap-warn", Pattern: "abab_flap", Role: "FALLBACK_WARN", PenaltyWeight: 18},
		{RuleID: "kmp-stall-warn", Pattern: "aaaaab_stall", Role: "FALLBACK_WARN", PenaltyWeight: 18},
		{RuleID: "kmp-desync-crit", Pattern: "corrupt_magic", Role: "CRITICAL_DESYNC", PenaltyWeight: 32},
		{RuleID: "kmp-fence-crit", Pattern: "panic_fence", Role: "CRITICAL_DESYNC", PenaltyWeight: 32},
	}

	switch p {
	case "periodic_self_overlap_fallback_near_cap_warn":
		// Heavy partial self-overlaps ("aaaaaaab_stall", "abababab_flap") trigger repeated pi[q-1] fallbacks
		// and 2 warn hits (18 + 18 = 36 / 40 = 90.0% warn band), while comparisons/byte stays <= 2.0!
		return KMPSpec{
			ScannerName: name,
			Preset:      p,
			PenaltyCap:  40,
			Signatures:  sigs,
			FrameStream: "seq=10 pre=abababa_miss hit1=abab_flap pad=aaaaaaaab_stall ok=aabaab_hb",
		}

	case "critical_frame_desync_or_ioc_breach":
		return KMPSpec{
			ScannerName: name,
			Preset:      p,
			PenaltyCap:  40,
			Signatures:  sigs,
			FrameStream: "seq=20 err=corrupt_magic state=abab_flap fatal=panic_fence halt=1",
		}

	default:
		// Clean supervision stream: 2 "ababab_sync" + 1 "aabaab_hb" = 9 / 40 (22.5% safe)
		return KMPSpec{
			ScannerName: name,
			Preset:      "certified_kmp_border_frame_sync_clean",
			PenaltyCap:  40,
			Signatures:  sigs,
			FrameStream: "seq=01 sync=ababab_sync beat=aabaab_hb sync2=ababab_sync steady=true",
		}
	}
}

func buildPrefixBorderTable(pat string) ([]int, int, int, bool) {
	m := len(pat)
	pi := make([]int, m)
	k := 0
	comps := 0
	maxPi := 0

	for q := 1; q < m; q++ {
		for k > 0 {
			comps++
			if pat[k] == pat[q] {
				break
			}
			k = pi[k-1]
		}
		if k == 0 {
			comps++
		}
		if pat[k] == pat[q] {
			k++
		}
		pi[q] = k
		if k > maxPi {
			maxPi = k
		}
	}

	// Verify exact border maximality on every prefix pat[0 : q+1]
	maximalOK := true
	for q := 0; q < m; q++ {
		b := pi[q]
		if b < 0 || b > q || pat[:b] != pat[q+1-b:q+1] {
			maximalOK = false
			break
		}
		for cand := b + 1; cand <= q; cand++ {
			if pat[:cand] == pat[q+1-cand:q+1] {
				maximalOK = false
				break
			}
		}
		if !maximalOK {
			break
		}
	}
	return pi, comps, maxPi, maximalOK
}

// CertifyKMP builds KMP prefix-border tables and scans FrameStream with certified <= 2N comparisons per rule.
func CertifyKMP(spec KMPSpec) (*KMPReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("kmp: scanner_name is required")
	}
	if len(spec.Signatures) < 1 {
		return nil, errors.New("kmp: at least 1 signature is required")
	}
	if spec.PenaltyCap < 1 {
		return nil, errors.New("kmp: penalty_cap must be >= 1")
	}

	stream := spec.FrameStream
	n := len(stream)
	totalM := 0
	totalPrepComps := 0
	totalScanComps := 0
	totalFallbacks := 0
	maxPiGlobal := 0
	maxRuleCompPerByte := 0.0
	borderMaximalAll := true
	twoNBoundAll := true

	var matches []KMPMatchHit
	warnHits := 0
	critHits := 0
	penaltyScore := 0

	for idx, sig := range spec.Signatures {
		if sig.Pattern == "" {
			return nil, fmt.Errorf("kmp: empty pattern at index %d", idx)
		}
		m := len(sig.Pattern)
		totalM += m
		pi, prepC, maxPi, maxOK := buildPrefixBorderTable(sig.Pattern)
		totalPrepComps += prepC
		if maxPi > maxPiGlobal {
			maxPiGlobal = maxPi
		}
		if !maxOK {
			borderMaximalAll = false
		}

		q := 0
		ruleComps := 0
		for i := 0; i < n; i++ {
			matched := false
			for q > 0 {
				ruleComps++
				if sig.Pattern[q] == stream[i] {
					q++
					matched = true
					break
				}
				q = pi[q-1]
				totalFallbacks++
			}
			if !matched {
				ruleComps++
				if sig.Pattern[0] == stream[i] {
					q = 1
				}
			}
			if q == m {
				startOff := i - m + 1
				pct := 0
				if n > 0 {
					pct = max(0, min(100, int(math.Round(float64(i+1)*100.0/float64(n)))))
				}
				if sig.Role == "FALLBACK_WARN" {
					warnHits++
				} else if sig.Role == "CRITICAL_DESYNC" {
					critHits++
				}
				penaltyScore += sig.PenaltyWeight
				matches = append(matches, KMPMatchHit{
					HitIndex:         len(matches),
					RuleID:           sig.RuleID,
					Pattern:          sig.Pattern,
					Role:             sig.Role,
					StartByteOffset:  startOff,
					EndByteOffset:    i,
					MaxBorderPi:      maxPi,
					ClampedOffsetPct: pct,
				})
				q = pi[q-1]
				if q > 0 {
					totalFallbacks++
				}
			}
		}

		totalScanComps += ruleComps
		if n > 0 {
			ratio := float64(ruleComps) / float64(n)
			if ratio > maxRuleCompPerByte {
				maxRuleCompPerByte = ratio
			}
			if ruleComps > 2*n {
				twoNBoundAll = false
			}
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].StartByteOffset != matches[j].StartByteOffset {
			return matches[i].StartByteOffset < matches[j].StartByteOffset
		}
		return matches[i].RuleID < matches[j].RuleID
	})
	for i := range matches {
		matches[i].HitIndex = i
	}

	// Independent naive substring oracle cross-check
	var kmpKeys, naiveKeys []string
	for _, h := range matches {
		kmpKeys = append(kmpKeys, fmt.Sprintf("%s@%d..%d", h.RuleID, h.StartByteOffset, h.EndByteOffset))
	}
	for _, sig := range spec.Signatures {
		plen := len(sig.Pattern)
		for i := 0; i+plen <= n; i++ {
			if stream[i:i+plen] == sig.Pattern {
				naiveKeys = append(naiveKeys, fmt.Sprintf("%s@%d..%d", sig.RuleID, i, i+plen-1))
			}
		}
	}
	sort.Strings(kmpKeys)
	sort.Strings(naiveKeys)
	naiveOK := len(kmpKeys) == len(naiveKeys)
	if naiveOK {
		for i := range kmpKeys {
			if kmpKeys[i] != naiveKeys[i] {
				naiveOK = false
				break
			}
		}
	}

	utilPct := float64(penaltyScore) * 100.0 / float64(spec.PenaltyCap)
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_KMP_BORDER_LINEAR_CLEAN"
	gateSafe := true
	score := 100
	var diag string

	if critHits > 0 || !borderMaximalAll || !twoNBoundAll || !naiveOK || penaltyScore > spec.PenaltyCap {
		verdict = "VIOLATED_KMP_FRAME_DESYNC_OR_IOC_BREACH"
		gateSafe = false
		score = 23
		diag = fmt.Sprintf("KMP frame desync or penalty breach on %s: crit=%d, penalty=%d/%d, max_comp/byte=%.2f.",
			name, critHits, penaltyScore, spec.PenaltyCap, maxRuleCompPerByte)
	} else if utilPct >= 82.0 || warnHits > 0 {
		verdict = "WARN_KMP_BORDER_FALLBACK_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("KMP self-overlap fallback warning on %s: penalty=%d/%d (%.1f%%), fallbacks=%d, max_comp/byte=%.2f<=2.",
			name, penaltyScore, spec.PenaltyCap, utilPct, totalFallbacks, maxRuleCompPerByte)
	} else {
		diag = fmt.Sprintf("Certified KMP O(N+M) frame sync on %s: %d hits, max_pi=%d, max_comp/byte=%.2f<=2.0.",
			name, len(matches), maxPiGlobal, maxRuleCompPerByte)
	}

	canon := fmt.Sprintf("kmp|v1|%s|%s|%d|%d|%d|%d|%d|%d|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Signatures), n, totalScanComps, totalFallbacks,
		len(matches), penaltyScore, borderMaximalAll, twoNBoundAll, naiveOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &KMPReport{
		ProofID:                   "kmp_" + digest[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		SignaturesCount:           len(spec.Signatures),
		TotalPatternBytesM:        totalM,
		StreamBytesN:              n,
		MaxPrefixBorderPi:         maxPiGlobal,
		TotalPrepComparisons:      totalPrepComps,
		TotalScanComparisons:      totalScanComps,
		BorderFallbackShifts:      totalFallbacks,
		MaxRuleComparisonsPerByte: math.Round(maxRuleCompPerByte*1000) / 1000,
		TotalMatchesCount:         len(matches),
		FallbackWarnMatches:       warnHits,
		CriticalDesyncMatches:     critHits,
		WeightedPenaltyScore:      penaltyScore,
		PenaltyCap:                spec.PenaltyCap,
		PenaltyUtilizationPct:     math.Round(utilPct*10) / 10,
		ClampedPenaltyRingPct:     clampedRingPct,
		BorderMaximalityVerified:  borderMaximalAll,
		LinearTwoNBoundVerified:   twoNBoundAll,
		NaiveSubstringAgreementOK: naiveOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		Matches:                   matches,
		Verdict:                   verdict,
		GateKMPSafe:               gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
