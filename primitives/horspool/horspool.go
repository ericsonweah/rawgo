// Package horspool implements R. Nigel Horspool's (1980, Software: Practice and
// Experience 10(6):501-506) sublinear string matcher using a 256-entry last-byte
// bad-character shift table with certified strictly-positive window progress.
package horspool

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// HorspoolSignature defines one release-frame or supervision signature scanned by Horspool.
type HorspoolSignature struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"` // "NOMINAL_SYNC", "SHORT_SHIFT_WARN", "CRITICAL_BREACH"
	RiskWeight int    `json:"risk_weight"`
}

// HorspoolSpec configures a Boyer-Moore-Horspool stream certification run.
type HorspoolSpec struct {
	ScannerName string              `json:"scanner_name"`
	Preset      string              `json:"preset"`
	RiskCap     int                 `json:"risk_cap"`
	Signatures  []HorspoolSignature `json:"signatures"`
	FrameStream string              `json:"frame_stream"`
}

// HorspoolRuleStat records per-signature Horspool skip efficiency and match counts.
type HorspoolRuleStat struct {
	SigID               string  `json:"sig_id"`
	Pattern             string  `json:"pattern"`
	Severity            string  `json:"severity"`
	MatchesFound        int     `json:"matches_found"`
	WindowAlignments    int     `json:"window_alignments"`
	ByteComparisons     int     `json:"byte_comparisons"`
	SublinearSkippedPct float64 `json:"sublinear_skipped_pct"`
	ClampedSkipPct      int     `json:"clamped_skip_pct"`
}

// HorspoolReport summarizes a Boyer-Moore-Horspool sublinear stream certification proof.
type HorspoolReport struct {
	ProofID                      string             `json:"proof_id"`
	ScannerName                  string             `json:"scanner_name"`
	Preset                       string             `json:"preset"`
	SignaturesCount              int                `json:"signatures_count"`
	StreamBytesN                 int                `json:"stream_bytes_n"`
	TotalByteComparisons         int                `json:"total_byte_comparisons"`
	NaiveBaselineBytes           int                `json:"naive_baseline_bytes"`
	SublinearSkippedBytes        int                `json:"sublinear_skipped_bytes"`
	SublinearSkipRatioPct        float64            `json:"sublinear_skip_ratio_pct"`
	TotalWindowJumps             int                `json:"total_window_jumps"`
	TotalMatchesFound            int                `json:"total_matches_found"`
	ShortShiftWarnMatches        int                `json:"short_shift_warn_matches"`
	CriticalBreachMatches        int                `json:"critical_breach_matches"`
	WeightedRiskScore            int                `json:"weighted_risk_score"`
	RiskCap                      int                `json:"risk_cap"`
	RiskUtilizationPct           float64            `json:"risk_utilization_pct"`
	ClampedRiskRingPct           int                `json:"clamped_risk_ring_pct"`
	ShiftTableStrictlyPositiveOK bool               `json:"shift_table_strictly_positive_ok"`
	SublinearByteSkipVerified    bool               `json:"sublinear_byte_skip_verified"`
	NaiveOracleAgreementOK       bool               `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct            int                `json:"assurance_score_pct"`
	Diagnostic                   string             `json:"diagnostic"`
	RuleStats                    []HorspoolRuleStat `json:"rule_stats"`
	Verdict                      string             `json:"verdict"`
	GateHorspoolSafe             bool               `json:"gate_horspool_safe"`
	ProofDigestSHA256            string             `json:"proof_digest_sha256"`
}

// PresetHorspoolSpec returns one of three deterministic Boyer-Moore-Horspool stream scenarios.
func PresetHorspoolSpec(preset, scannerName string) HorspoolSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "horspool-lastbyte-v62"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_horspool_sublinear_stream_clean"
	}

	sigs := []HorspoolSignature{
		{SigID: "hp-bundle-ok", Pattern: "HORSPOOL_BUNDLE_VERIFIED", Severity: "NOMINAL_SYNC", RiskWeight: 4},
		{SigID: "hp-epoch-ok", Pattern: "HORSPOOL_EPOCH_QUORUM_OK", Severity: "NOMINAL_SYNC", RiskWeight: 4},
		{SigID: "hp-retry-w", Pattern: "HORSPOOL_RETRY_BURST_WARN", Severity: "SHORT_SHIFT_WARN", RiskWeight: 18},
		{SigID: "hp-skew-w", Pattern: "HORSPOOL_LEASE_SKEW_WARN", Severity: "SHORT_SHIFT_WARN", RiskWeight: 18},
		{SigID: "hp-forged-c", Pattern: "HORSPOOL_ROOTKIT_EXEC_ERR", Severity: "CRITICAL_BREACH", RiskWeight: 35},
		{SigID: "hp-corrupt-c", Pattern: "HORSPOOL_MAGIC_CORRUPT_ERR", Severity: "CRITICAL_BREACH", RiskWeight: 35},
	}

	switch p {
	case "short_shift_repetitive_tail_near_cap_warn":
		return HorspoolSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     40,
			Signatures:  sigs,
			FrameStream: strings.Repeat("telemetry_padding_frame_alpha=0042_steady_check ", 6) +
				" sync=HORSPOOL_BUNDLE_VERIFIED warn1=HORSPOOL_RETRY_BURST_WARN " +
				strings.Repeat("telemetry_padding_frame_beta=0084_steady_check ", 5) +
				" warn2=HORSPOOL_LEASE_SKEW_WARN tail=done",
		}

	case "critical_frame_tamper_signature_breach":
		return HorspoolSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     40,
			Signatures:  sigs,
			FrameStream: strings.Repeat("telemetry_padding_frame_gamma=0099_steady_check ", 5) +
				" breach1=HORSPOOL_ROOTKIT_EXEC_ERR breach2=HORSPOOL_MAGIC_CORRUPT_ERR warn=HORSPOOL_RETRY_BURST_WARN",
		}

	default:
		return HorspoolSpec{
			ScannerName: name,
			Preset:      "certified_horspool_sublinear_stream_clean",
			RiskCap:     40,
			Signatures:  sigs,
			FrameStream: strings.Repeat("supervision_heartbeat_channel_slot_clean_ok=1024 ", 7) +
				" hdr=HORSPOOL_BUNDLE_VERIFIED " +
				strings.Repeat("supervision_heartbeat_channel_slot_clean_ok=2048 ", 7) +
				" quorum=HORSPOOL_EPOCH_QUORUM_OK end=ok",
		}
	}
}

func buildHorspoolShiftTable(pat string) ([256]int, bool) {
	var shift [256]int
	m := len(pat)
	for c := 0; c < 256; c++ {
		shift[c] = m
	}
	// Horspool rule: populate 0 .. m-2 only so shift[pat[m-1]] >= 1 always holds!
	for j := 0; j < m-1; j++ {
		shift[pat[j]] = m - 1 - j
	}
	valid := true
	for c := 0; c < 256; c++ {
		if shift[c] < 1 || shift[c] > m {
			valid = false
			break
		}
	}
	for j := 0; j < m-1; j++ {
		if shift[pat[j]] > m-1-j {
			valid = false
			break
		}
	}
	return shift, valid
}

// CertifyHorspool executes Boyer-Moore-Horspool sublinear scanning and verifies shift safety.
func CertifyHorspool(spec HorspoolSpec) (*HorspoolReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("horspool: scanner_name is required")
	}
	if len(spec.Signatures) < 1 {
		return nil, errors.New("horspool: at least 1 signature is required")
	}
	if spec.RiskCap < 1 {
		return nil, errors.New("horspool: risk_cap must be >= 1")
	}

	stream := spec.FrameStream
	n := len(stream)
	if n < 1 {
		return nil, errors.New("horspool: frame_stream must not be empty")
	}

	stats := make([]HorspoolRuleStat, len(spec.Signatures))
	totalComps := 0
	naiveBaseline := len(spec.Signatures) * n
	totalJumps := 0
	totalMatches := 0
	warnHits := 0
	critHits := 0
	riskScore := 0
	shiftPositiveOK := true

	var hpKeys, naiveKeys []string

	for idx, sig := range spec.Signatures {
		pat := sig.Pattern
		m := len(pat)
		if m < 1 {
			return nil, fmt.Errorf("horspool: empty pattern at index %d", idx)
		}

		for i := 0; i+m <= n; i++ {
			if stream[i:i+m] == pat {
				naiveKeys = append(naiveKeys, fmt.Sprintf("%s@%d", sig.SigID, i))
			}
		}

		shift, tblOK := buildHorspoolShiftTable(pat)
		if !tblOK {
			shiftPositiveOK = false
		}

		comps := 0
		alignments := 0
		found := 0

		s := 0
		for s+m <= n {
			alignments++
			j := m - 1
			for j >= 0 {
				comps++
				if stream[s+j] != pat[j] {
					break
				}
				j--
			}
			if j < 0 {
				found++
				totalMatches++
				hpKeys = append(hpKeys, fmt.Sprintf("%s@%d", sig.SigID, s))
				if sig.Severity == "SHORT_SHIFT_WARN" {
					warnHits++
				} else if sig.Severity == "CRITICAL_BREACH" {
					critHits++
				}
				riskScore += sig.RiskWeight
			}
			step := shift[stream[s+m-1]]
			if step < 1 {
				shiftPositiveOK = false
				step = 1
			}
			s += step
			totalJumps++
		}

		totalComps += comps
		skipPct := 0.0
		if n > 0 && comps < n {
			skipPct = float64(n-comps) * 100.0 / float64(n)
		}
		stats[idx] = HorspoolRuleStat{
			SigID:               sig.SigID,
			Pattern:             pat,
			Severity:            sig.Severity,
			MatchesFound:        found,
			WindowAlignments:    alignments,
			ByteComparisons:     comps,
			SublinearSkippedPct: math.Round(skipPct*10) / 10,
			ClampedSkipPct:      max(0, min(100, int(math.Round(skipPct)))),
		}
	}

	sort.Strings(hpKeys)
	sort.Strings(naiveKeys)
	oracleOK := len(hpKeys) == len(naiveKeys)
	if oracleOK {
		for i := range hpKeys {
			if hpKeys[i] != naiveKeys[i] {
				oracleOK = false
				break
			}
		}
	}

	skippedBytes := max(0, naiveBaseline-totalComps)
	skipRatioPct := 0.0
	if naiveBaseline > 0 {
		skipRatioPct = float64(skippedBytes) * 100.0 / float64(naiveBaseline)
	}
	sublinearOK := totalComps < naiveBaseline && skipRatioPct >= 50.0

	utilPct := float64(riskScore) * 100.0 / float64(spec.RiskCap)
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_HORSPOOL_SUBLINEAR_SHIFT_CLEAN"
	gateSafe := true
	score := 100
	var diag string

	if critHits > 0 || !shiftPositiveOK || !oracleOK || riskScore > spec.RiskCap {
		verdict = "VIOLATED_HORSPOOL_TAMPER_SIGNATURE_BREACH"
		gateSafe = false
		score = 22
		diag = fmt.Sprintf("Horspool critical frame breach on %s: crit=%d, risk=%d/%d, skipped=%.1f%%.",
			name, critHits, riskScore, spec.RiskCap, skipRatioPct)
	} else if utilPct >= 82.0 || warnHits > 0 {
		verdict = "WARN_HORSPOOL_SHORT_SHIFT_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Horspool warning near risk cap on %s: risk=%d/%d (%.1f%%), skipped=%.1f%% (%d jumps).",
			name, riskScore, spec.RiskCap, utilPct, skipRatioPct, totalJumps)
	} else {
		diag = fmt.Sprintf("Certified Horspool last-byte sublinear stream on %s: skipped=%.1f%% (%d/%d bytes), %d hits.",
			name, skipRatioPct, skippedBytes, naiveBaseline, totalMatches)
	}

	canon := fmt.Sprintf("horspool|v1|%s|%s|%d|%d|%d|%d|%d|%d|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Signatures), n, totalComps, skippedBytes,
		totalMatches, riskScore, shiftPositiveOK, sublinearOK, oracleOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &HorspoolReport{
		ProofID:                      "hsp_" + digest[:12],
		ScannerName:                  name,
		Preset:                       spec.Preset,
		SignaturesCount:              len(spec.Signatures),
		StreamBytesN:                 n,
		TotalByteComparisons:         totalComps,
		NaiveBaselineBytes:           naiveBaseline,
		SublinearSkippedBytes:        skippedBytes,
		SublinearSkipRatioPct:        math.Round(skipRatioPct*10) / 10,
		TotalWindowJumps:             totalJumps,
		TotalMatchesFound:            totalMatches,
		ShortShiftWarnMatches:        warnHits,
		CriticalBreachMatches:        critHits,
		WeightedRiskScore:            riskScore,
		RiskCap:                      spec.RiskCap,
		RiskUtilizationPct:           math.Round(utilPct*10) / 10,
		ClampedRiskRingPct:           clampedRingPct,
		ShiftTableStrictlyPositiveOK: shiftPositiveOK,
		SublinearByteSkipVerified:    sublinearOK,
		NaiveOracleAgreementOK:       oracleOK,
		AssuranceScorePct:            score,
		Diagnostic:                   diag,
		RuleStats:                    stats,
		Verdict:                      verdict,
		GateHorspoolSafe:             gateSafe,
		ProofDigestSHA256:            digest,
	}, nil
}
