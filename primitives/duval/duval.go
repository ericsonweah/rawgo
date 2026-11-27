// Package duval implements Jean-Pierre Duval's (J. Algorithms, 1983) O(N) in-place
// Chen-Fox-Lyndon (CFL) unique non-increasing Lyndon word factorization (S = w_1 >= w_2 >= ... >= w_p)
// and Booth-Duval minimal cyclic rotation canonicalization for telemetry ring logs.
package duval

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// LyndonFactor represents one Lyndon word w_r in the unique Chen-Fox-Lyndon factorization.
type LyndonFactor struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Word  string `json:"word"`
}

// AnomalyRule defines a telemetry motif matched over canonicalized log rings.
type AnomalyRule struct {
	MotifID  string `json:"motif_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
}

// DuvalSpec configures a Duval Chen-Fox-Lyndon telemetry factorization & cyclic ring scan.
type DuvalSpec struct {
	ScannerName     string        `json:"scanner_name"`
	Preset          string        `json:"preset"`
	Payload         string        `json:"payload"`
	CyclicRingChunk string        `json:"cyclic_ring_chunk"`
	Rules           []AnomalyRule `json:"rules"`
	AnomalyScoreCap int           `json:"anomaly_score_cap"`
}

// MotifHitStat summarizes motif occurrences and enclosing CFL Lyndon factor coordinates.
type MotifHitStat struct {
	MotifID             string `json:"motif_id"`
	Pattern             string `json:"pattern"`
	Severity            string `json:"severity"`
	Occurrences         int    `json:"occurrences"`
	FirstOffset         int    `json:"first_offset"`
	EnclosingFactorIdx  int    `json:"enclosing_factor_idx"`
	EnclosingFactorLen  int    `json:"enclosing_factor_len"`
}

// DuvalReport captures the certified Duval CFL factorization & minimal cyclic rotation scan.
type DuvalReport struct {
	ScanID                      string         `json:"scan_id"`
	ScannerName                 string         `json:"scanner_name"`
	Preset                      string         `json:"preset"`
	PayloadBytesN               int            `json:"payload_bytes_n"`
	LyndonFactorsCount          int            `json:"lyndon_factors_count"`
	MaxLyndonFactorLen          int            `json:"max_lyndon_factor_len"`
	CFLComparisonsCount         int            `json:"cfl_comparisons_count"`
	TwoNComparisonCap           int            `json:"two_n_comparison_cap"`
	CanonicalRotationStart      int            `json:"canonical_rotation_start"`
	CanonicalRotationPreview    string         `json:"canonical_rotation_preview"`
	TotalMotifHits              int            `json:"total_motif_hits"`
	WarnMotifHits               int            `json:"warn_motif_hits"`
	CriticalMotifHits           int            `json:"critical_motif_hits"`
	WeightedAnomalyScore        int            `json:"weighted_anomaly_score"`
	AnomalyScoreCap             int            `json:"anomaly_score_cap"`
	ScoreUtilizationPct         float64        `json:"score_utilization_pct"`
	ClampedScoreRingPct         int            `json:"clamped_score_ring_pct"`
	CFLUniqueMonotoneLyndonOK   bool           `json:"cfl_unique_monotone_lyndon_ok"`
	TwoNLinearComparisonsOK     bool           `json:"two_n_linear_comparisons_ok"`
	CyclicRotationOracleExactOK bool           `json:"cyclic_rotation_oracle_exact_ok"`
	HealthScorePct              int            `json:"health_score_pct"`
	Diagnostic                  string         `json:"diagnostic"`
	MotifStats                  []MotifHitStat `json:"motif_stats"`
	Verdict                     string         `json:"verdict"`
	GateDuvalSafe               bool           `json:"gate_duval_safe"`
	ProofDigestSHA256           string         `json:"proof_digest_sha256"`
}

// FactorizeCFL computes the unique Chen-Fox-Lyndon factorization S = w_1 ... w_p (w_1 >= ... >= w_p)
// in <= 2N character comparisons and O(1) auxiliary indices (i, j, k).
func FactorizeCFL(s string) ([]LyndonFactor, int) {
	n := len(s)
	if n == 0 {
		return nil, 0
	}
	var factors []LyndonFactor
	comps := 0
	i := 0
	for i < n {
		j, k := i+1, i
		for j < n {
			comps++
			if s[k] > s[j] {
				break
			}
			if s[k] < s[j] {
				k = i
			} else {
				k++
			}
			j++
		}
		period := j - k
		for i <= k {
			factors = append(factors, LyndonFactor{
				Start: i,
				End:   i + period,
				Word:  s[i : i+period],
			})
			i += period
		}
	}
	return factors, comps
}

// MinimalCyclicRotation computes the lexicographically smallest cyclic shift of s (and its starting index)
// in O(N) time using Duval's CFL scan over s + s.
func MinimalCyclicRotation(s string) (int, string) {
	n := len(s)
	if n == 0 {
		return 0, ""
	}
	doubled := s + s
	i, ans := 0, 0
	for i < n {
		ans = i
		j, k := i+1, i
		for j < 2*n && doubled[k] <= doubled[j] {
			if doubled[k] < doubled[j] {
				k = i
			} else {
				k++
			}
			j++
		}
		period := j - k
		for i <= k {
			i += period
		}
	}
	return ans, doubled[ans : ans+n]
}

// IsLyndonWord checks directly whether w is non-empty and strictly smaller than all its proper non-empty suffixes.
func IsLyndonWord(w string) bool {
	if len(w) == 0 {
		return false
	}
	for q := 1; q < len(w); q++ {
		if !(w < w[q:]) {
			return false
		}
	}
	return true
}

func directOracleMinRotation(s string) string {
	n := len(s)
	if n == 0 {
		return ""
	}
	best := s
	for r := 1; r < n; r++ {
		cand := s[r:] + s[:r]
		if cand < best {
			best = cand
		}
	}
	return best
}

// PresetDuvalSpec returns deterministic clean, Lyndon-tie warn, or anomaly-storm breach Duval presets.
func PresetDuvalSpec(preset, scannerName string) DuvalSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "duval-cfl-v72"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_duval_cfl_lyndon_clean"
	}

	baseSeg := "trace_lyndon=ok|span=edge_tls13|status=200|"
	ring := "status=200|ring_canon=lyndon_ok|trace_epoch=72|"

	switch p {
	case "lyndon_necklace_tie_near_cap_warn":
		payload := strings.Repeat(baseSeg, 6) +
			strings.Repeat("lyndon_preperiod_retry_warn=1|", 4) +
			strings.Repeat(baseSeg, 4)
		return DuvalSpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			CyclicRingChunk: ring,
			AnomalyScoreCap: 100,
			Rules: []AnomalyRule{
				{MotifID: "CFL-494-01", Pattern: "trace_lyndon=ok", Severity: "info"},
				{MotifID: "CFL-494-02", Pattern: "lyndon_preperiod_retry_warn=1", Severity: "warn"},
				{MotifID: "CFL-494-03", Pattern: "lyndon_panic_deadlock_storm=1", Severity: "critical"},
			},
		}
	case "critical_duval_cfl_storm_breach":
		payload := strings.Repeat(baseSeg, 5) +
			"lyndon_preperiod_retry_warn=1|lyndon_panic_deadlock_storm=1|lyndon_panic_deadlock_storm=1|" +
			strings.Repeat(baseSeg, 3)
		return DuvalSpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			CyclicRingChunk: ring,
			AnomalyScoreCap: 100,
			Rules: []AnomalyRule{
				{MotifID: "CFL-494-01", Pattern: "trace_lyndon=ok", Severity: "info"},
				{MotifID: "CFL-494-02", Pattern: "lyndon_preperiod_retry_warn=1", Severity: "warn"},
				{MotifID: "CFL-494-03", Pattern: "lyndon_panic_deadlock_storm=1", Severity: "critical"},
			},
		}
	default:
		return DuvalSpec{
			ScannerName:     name,
			Preset:          "certified_duval_cfl_lyndon_clean",
			Payload:         strings.Repeat(baseSeg, 9),
			CyclicRingChunk: ring,
			AnomalyScoreCap: 100,
			Rules: []AnomalyRule{
				{MotifID: "CFL-494-01", Pattern: "trace_lyndon=ok", Severity: "info"},
				{MotifID: "CFL-494-02", Pattern: "lyndon_preperiod_retry_warn=1", Severity: "warn"},
				{MotifID: "CFL-494-03", Pattern: "lyndon_panic_deadlock_storm=1", Severity: "critical"},
			},
		}
	}
}

// ScanDuval executes Duval's O(N) CFL factorization & minimal cyclic rotation, verifying mathematical invariants.
func ScanDuval(spec DuvalSpec) (*DuvalReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("duval: scanner_name is required")
	}
	if len(spec.Payload) == 0 {
		return nil, errors.New("duval: payload must be non-empty")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("duval: at least one rule is required")
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 100
	}

	factors, comps := FactorizeCFL(spec.Payload)
	n := len(spec.Payload)
	twoNCap := 2 * n
	twoNOK := comps <= twoNCap

	var rebuilt strings.Builder
	monotoneLyndonOK := len(factors) > 0
	maxFactorLen := 0
	for idx, f := range factors {
		rebuilt.WriteString(f.Word)
		if len(f.Word) > maxFactorLen {
			maxFactorLen = len(f.Word)
		}
		if !IsLyndonWord(f.Word) {
			monotoneLyndonOK = false
		}
		if idx > 0 && factors[idx-1].Word < f.Word {
			monotoneLyndonOK = false
		}
	}
	if rebuilt.String() != spec.Payload {
		monotoneLyndonOK = false
	}

	ring := spec.CyclicRingChunk
	if ring == "" {
		ring = spec.Payload[:min(64, n)]
	}
	rotIdx, canonRing := MinimalCyclicRotation(ring)
	rotOracleOK := canonRing == directOracleMinRotation(ring)
	preview := canonRing
	if len(preview) > 36 {
		preview = preview[:36]
	}

	totalHits := 0
	warnHits := 0
	critHits := 0
	score := 0
	mStats := make([]MotifHitStat, 0, len(spec.Rules))

	for idx, r := range spec.Rules {
		cnt := 0
		firstOff := -1
		if len(r.Pattern) > 0 {
			searchFrom := 0
			for {
				rel := strings.Index(spec.Payload[searchFrom:], r.Pattern)
				if rel < 0 {
					break
				}
				abs := searchFrom + rel
				if firstOff == -1 {
					firstOff = abs
				}
				cnt++
				searchFrom = abs + 1
			}
		}
		encIdx := 0
		encLen := 0
		if firstOff >= 0 {
			for fi, f := range factors {
				if firstOff >= f.Start && firstOff < f.End {
					encIdx = fi
					encLen = f.End - f.Start
					break
				}
			}
		} else {
			firstOff = 0
		}

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		totalHits += cnt
		switch sev {
		case "critical":
			critHits += cnt
			score += cnt * 65
		case "warn":
			warnHits += cnt
			score += cnt * 19
		default:
			sev = "info"
			score += cnt * 2
		}
		mID := strings.TrimSpace(r.MotifID)
		if mID == "" {
			mID = fmt.Sprintf("CFL-%02d", idx+1)
		}
		mStats = append(mStats, MotifHitStat{
			MotifID:            mID,
			Pattern:            r.Pattern,
			Severity:           sev,
			Occurrences:        cnt,
			FirstOffset:        firstOff,
			EnclosingFactorIdx: encIdx,
			EnclosingFactorLen: encLen,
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

	verdict := "CERTIFIED_DUVAL_CFL_LYNDON_CLEAN"
	safe := monotoneLyndonOK && twoNOK && rotOracleOK && critHits == 0 && score <= capScore
	health := 100
	switch {
	case !monotoneLyndonOK || !twoNOK || !rotOracleOK || critHits > 0 || score > capScore:
		verdict = "BREACH_DUVAL_CFL_ANOMALY_CAP"
		safe = false
		health = 24
	case warnHits > 0 || score >= int(float64(capScore)*0.70):
		verdict = "WARN_DUVAL_LYNDON_TIE_NEAR_CAP"
		safe = true
		health = 84
	}

	diag := fmt.Sprintf(
		"Duval CFL %s on %s: N=%dB, factors=%d (maxLen=%d), comps=%d<=%d, rotStart=%d, score=%d/%d.",
		verdict, name, n, len(factors), maxFactorLen, comps, twoNCap, rotIdx, score, capScore,
	)

	digestMaterial := fmt.Sprintf("%s|%s|%d|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, n, len(factors), comps, rotIdx, score, monotoneLyndonOK, twoNOK, rotOracleOK, verdict)
	sum := sha256.Sum256([]byte(digestMaterial))
	digestHex := hex.EncodeToString(sum[:])

	return &DuvalReport{
		ScanID:                      "duv_" + digestHex[:12],
		ScannerName:                 name,
		Preset:                      spec.Preset,
		PayloadBytesN:               n,
		LyndonFactorsCount:          len(factors),
		MaxLyndonFactorLen:          maxFactorLen,
		CFLComparisonsCount:         comps,
		TwoNComparisonCap:           twoNCap,
		CanonicalRotationStart:      rotIdx,
		CanonicalRotationPreview:    preview,
		TotalMotifHits:              totalHits,
		WarnMotifHits:               warnHits,
		CriticalMotifHits:           critHits,
		WeightedAnomalyScore:        score,
		AnomalyScoreCap:             capScore,
		ScoreUtilizationPct:         utilPct,
		ClampedScoreRingPct:         ringPct,
		CFLUniqueMonotoneLyndonOK:   monotoneLyndonOK,
		TwoNLinearComparisonsOK:     twoNOK,
		CyclicRotationOracleExactOK: rotOracleOK,
		HealthScorePct:              health,
		Diagnostic:                  diag,
		MotifStats:                  mStats,
		Verdict:                     verdict,
		GateDuvalSafe:               safe,
		ProofDigestSHA256:           digestHex,
	}, nil
}
