// Package reversecolussi implements L. Colussi's (Journal of Algorithms, 1994)
// Reverse Colussi (RC) two-phase exact pattern-matching certifier (517th standalone RawGo primitive).
//
// Zero external dependencies; zero sibling RawGo primitive imports.
package reversecolussi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// PrimitiveOrdinal marks reversecolussi as the 517th standalone RawGo primitive.
const PrimitiveOrdinal = 517

// Verdict constants for Reverse Colussi (1994) host signature certification.
const (
	VerdictCertifiedReverseColussiClean = "CERTIFIED_REVERSECOLUSSI_TWO_PHASE_CLEAN"
	VerdictWarnReverseColussiDrift      = "WARN_REVERSECOLUSSI_DRIFT"
	VerdictCriticalReverseColussiBreach = "CRITICAL_REVERSECOLUSSI_BREACH"
)

// RCSignature defines one byte/ASCII signature rule for Reverse Colussi scanning.
type RCSignature struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // info | warn | critical
	Weight   int    `json:"weight"`
}

// ReverseColussiSpec configures a Reverse Colussi (1994) certification run.
type ReverseColussiSpec struct {
	ScannerName string        `json:"scanner_name"`
	Preset      string        `json:"preset"`
	StreamText  string        `json:"stream_text"`
	Signatures  []RCSignature `json:"signatures"`
	RiskCap     int           `json:"risk_cap"`
}

// RCRuleAudit captures per-signature two-phase Reverse Colussi telemetry.
type RCRuleAudit struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	Severity           string  `json:"severity"`
	NoHolesCountND     int     `json:"no_holes_count_nd"`
	HolesCount         int     `json:"holes_count"`
	Phase1ShiftsCount  int     `json:"phase1_shifts_count"`
	Phase2ShiftsCount  int     `json:"phase2_shifts_count"`
	PrefixCarrySkipped int     `json:"prefix_carry_skipped"`
	MeanStrideLength   float64 `json:"mean_stride_length"`
	MatchesFound       int     `json:"matches_found"`
	ByteComparisons    int     `json:"byte_comparisons"`
	LinearBound2NOK    bool    `json:"linear_bound_2n_ok"`
	NaiveWorstComps    int     `json:"naive_worst_comps"`
	SavedVsNaiveComps  int     `json:"saved_vs_naive_comps"`
}

// ReverseColussiReport summarizes a certified Reverse Colussi (1994) two-phase scan.
type ReverseColussiReport struct {
	ProofID                 string        `json:"proof_id"`
	PrimitiveOrdinal        int           `json:"primitive_ordinal"`
	ScannerName             string        `json:"scanner_name"`
	Preset                  string        `json:"preset"`
	SignaturesCount         int           `json:"signatures_count"`
	StreamBytesN            int           `json:"stream_bytes_n"`
	TotalPhase1Shifts       int           `json:"total_phase1_shifts"`
	TotalPhase2Shifts       int           `json:"total_phase2_shifts"`
	TotalPrefixCarrySkipped int           `json:"total_prefix_carry_skipped"`
	OverallMeanStrideLength float64       `json:"overall_mean_stride_length"`
	TotalByteComparisons    int           `json:"total_byte_comparisons"`
	TotalNaiveWorstComps    int           `json:"total_naive_worst_comps"`
	SavedVsNaiveComps       int           `json:"saved_vs_naive_comps"`
	MeanComparisonsPerByte  float64       `json:"mean_comparisons_per_byte"`
	TotalMatchesFound       int           `json:"total_matches_found"`
	WarnMatchesCount        int           `json:"warn_matches_count"`
	CriticalMatchesCount    int           `json:"critical_matches_count"`
	WeightedRiskScore       int           `json:"weighted_risk_score"`
	RiskCap                 int           `json:"risk_cap"`
	RiskUtilizationPct      float64       `json:"risk_utilization_pct"`
	ClampedRiskRingPct      int           `json:"clamped_risk_ring_pct"`
	PartitionBijectionOK    bool          `json:"partition_bijection_ok"`
	Phase2PeriodShiftOK     bool          `json:"phase2_period_shift_ok"`
	LinearWorstCase2NOK     bool          `json:"linear_worst_case_2n_ok"`
	BruteForceOracleExactOK bool          `json:"brute_force_oracle_exact_ok"`
	AssuranceScorePct       int           `json:"assurance_score_pct"`
	Diagnostic              string        `json:"diagnostic"`
	RuleStats               []RCRuleAudit `json:"rule_stats"`
	Verdict                 string        `json:"verdict"`
	GateReverseColussiSafe  bool          `json:"gate_reverse_colussi_safe"`
	ProofDigestSHA256       string        `json:"proof_digest_sha256"`
}

// CompiledReverseColussi holds the precomputed hmin/kmin/h two-phase order and rcShift/rcGs tables.
type CompiledReverseColussi struct {
	pat      []byte
	hmin     []int       // length m: rightmost u >= s with P[u] != P[u-s], or -1 if s is a period
	kmin     []int       // length m: smallest s with hmin[s] == u, else 0
	h        []int       // length m: [0..nd-1] noholes sorted by kmin ascending, [nd..m-1] holes descending
	nd       int         // count of Phase 1 (noholes) positions
	rcShift  [][256]int  // [nd][256] Phase 1 bad-character + matched-noholes safe shift
	rcGs     []int       // length m+1: Phase 2 ([nd..m-1]) smallest period > h[r], and rcGs[m] = smallest period
	bijectOK bool
	periodOK bool
}

// Compile builds the Reverse Colussi (1994) two-phase tables for a non-empty pattern.
func Compile(pattern []byte) (*CompiledReverseColussi, error) {
	m := len(pattern)
	if m == 0 {
		return nil, errors.New("reversecolussi: pattern must be non-empty")
	}
	pat := append([]byte(nil), pattern...)
	hmin := make([]int, m)
	hmin[0] = -1
	for s := 1; s < m; s++ {
		best := -1
		for u := m - 1; u >= s; u-- {
			if pat[u] != pat[u-s] {
				best = u
				break
			}
		}
		hmin[s] = best
	}

	kmin := make([]int, m)
	for u := 0; u < m; u++ {
		for s := 1; s < m; s++ {
			if hmin[s] == u {
				kmin[u] = s
				break
			}
		}
	}

	h := make([]int, 0, m)
	for s := 1; s < m; s++ {
		u := hmin[s]
		if u >= 0 && kmin[u] == s {
			h = append(h, u)
		}
	}
	nd := len(h)
	for u := m - 1; u >= 0; u-- {
		if kmin[u] == 0 {
			h = append(h, u)
		}
	}

	seen := make([]bool, m)
	bijectOK := len(h) == m
	for _, u := range h {
		if u < 0 || u >= m || seen[u] {
			bijectOK = false
			break
		}
		seen[u] = true
	}

	isPeriod := func(s int) bool {
		if s >= m {
			return true
		}
		for u := s; u < m; u++ {
			if pat[u] != pat[u-s] {
				return false
			}
		}
		return true
	}

	// Phase 1 shift table: matched h[0..r-1] and observed c != P[h[r]] at h[r].
	rcShift := make([][256]int, nd)
	for r := 0; r < nd; r++ {
		for c := 0; c < 256; c++ {
			bestS := m
			for s := 1; s <= m; s++ {
				ok := true
				for q := 0; q < r; q++ {
					if h[q] >= s && pat[h[q]-s] != pat[h[q]] {
						ok = false
						break
					}
				}
				if ok && h[r] >= s && pat[h[r]-s] != byte(c) {
					ok = false
				}
				if ok {
					bestS = s
					break
				}
			}
			rcShift[r][c] = bestS
		}
	}

	// Phase 2 good-suffix period table: all positions > h[r] matched; need smallest period s > h[r].
	rcGs := make([]int, m+1)
	periodOK := true
	for r := nd; r < m; r++ {
		bestP := m
		for s := h[r] + 1; s <= m; s++ {
			if isPeriod(s) {
				bestP = s
				break
			}
		}
		if bestP <= h[r] || bestP > m || !isPeriod(bestP) {
			periodOK = false
		}
		rcGs[r] = bestP
	}
	bestFullPeriod := m
	for s := 1; s <= m; s++ {
		if isPeriod(s) {
			bestFullPeriod = s
			break
		}
	}
	if bestFullPeriod < 1 || bestFullPeriod > m || !isPeriod(bestFullPeriod) {
		periodOK = false
	}
	rcGs[m] = bestFullPeriod

	return &CompiledReverseColussi{
		pat:      pat,
		hmin:     hmin,
		kmin:     kmin,
		h:        h,
		nd:       nd,
		rcShift:  rcShift,
		rcGs:     rcGs,
		bijectOK: bijectOK,
		periodOK: periodOK,
	}, nil
}

// SearchStats records exact matches and operational counters for one Reverse Colussi scan.
type SearchStats struct {
	Matches            []int
	ByteComparisons    int
	Phase1Shifts       int
	Phase2Shifts       int
	PrefixCarrySkipped int
	WindowsVisited     int
	TotalShiftAdvance  int
}

// Search scans text using the two-phase Reverse Colussi (1994) state machine.
func (rc *CompiledReverseColussi) Search(text []byte) SearchStats {
	n := len(text)
	m := len(rc.pat)
	var st SearchStats
	if n < m {
		return st
	}

	j := 0
	rem := 0
	for j <= n-m {
		st.WindowsVisited++

		// Phase 1: noholes positions h[0..nd-1]
		r := 0
		phase1Mismatch := false
		var badChar byte
		for r < rc.nd {
			pos := rc.h[r]
			if pos < rem {
				st.PrefixCarrySkipped++
				r++
				continue
			}
			st.ByteComparisons++
			c := text[j+pos]
			if c != rc.pat[pos] {
				phase1Mismatch = true
				badChar = c
				break
			}
			r++
		}

		if phase1Mismatch {
			shift := rc.rcShift[r][badChar]
			st.Phase1Shifts++
			st.TotalShiftAdvance += shift
			j += shift
			rem = 0
			continue
		}

		// Phase 2: holes positions h[nd..m-1] (strictly decreasing, so break as soon as h[r] < rem)
		for r < m && rc.h[r] >= rem {
			st.ByteComparisons++
			if text[j+rc.h[r]] != rc.pat[rc.h[r]] {
				break
			}
			r++
		}
		if r < m && rc.h[r] < rem {
			st.PrefixCarrySkipped += m - r
			r = m
		}

		if r == m {
			st.Matches = append(st.Matches, j)
			shift := rc.rcGs[m]
			st.Phase2Shifts++
			st.TotalShiftAdvance += shift
			j += shift
			rem = m - shift
		} else {
			shift := rc.rcGs[r]
			st.Phase2Shifts++
			st.TotalShiftAdvance += shift
			j += shift
			if shift < m {
				rem = m - shift
			} else {
				rem = 0
			}
		}
	}
	return st
}

func naiveMatches(text, pat []byte) []int {
	var out []int
	n, m := len(text), len(pat)
	for i := 0; i <= n-m; i++ {
		match := true
		for k := 0; k < m; k++ {
			if text[i+k] != pat[k] {
				match = false
				break
			}
		}
		if match {
			out = append(out, i)
		}
	}
	return out
}

// CertifyReverseColussi runs all signatures across StreamText and produces a SHA-256-attested receipt.
func CertifyReverseColussi(spec ReverseColussiSpec) (*ReverseColussiReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "reversecolussi-scanner"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "certified_reversecolussi_clean"
	}
	if len(spec.Signatures) == 0 {
		return nil, errors.New("reversecolussi: at least one signature is required")
	}
	stream := []byte(spec.StreamText)
	if len(stream) == 0 {
		return nil, errors.New("reversecolussi: stream_text must be non-empty")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	n := len(stream)
	ruleAudits := make([]RCRuleAudit, 0, len(spec.Signatures))
	totalP1 := 0
	totalP2 := 0
	totalSkip := 0
	totalWindows := 0
	totalAdvance := 0
	totalComps := 0
	totalNaive := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0

	allBijectOK := true
	allPeriodOK := true
	allLinear2NOK := true
	allOracleExactOK := true

	for idx, sig := range spec.Signatures {
		sigID := strings.TrimSpace(sig.SigID)
		if sigID == "" {
			sigID = fmt.Sprintf("rc-sig-%02d", idx+1)
		}
		pat := []byte(sig.Pattern)
		rc, err := Compile(pat)
		if err != nil {
			return nil, err
		}
		if !rc.bijectOK {
			allBijectOK = false
		}
		if !rc.periodOK {
			allPeriodOK = false
		}

		st := rc.Search(stream)
		oracle := naiveMatches(stream, pat)
		if len(st.Matches) != len(oracle) {
			allOracleExactOK = false
		} else {
			for i := range st.Matches {
				if st.Matches[i] != oracle[i] {
					allOracleExactOK = false
					break
				}
			}
		}

		bound2NOK := st.ByteComparisons <= 2*n
		if !bound2NOK {
			allLinear2NOK = false
		}

		naiveWorst := 0
		if n >= len(pat) {
			naiveWorst = (n - len(pat) + 1) * len(pat)
		}
		saved := naiveWorst - st.ByteComparisons
		if saved < 0 {
			saved = 0
		}
		meanStride := 1.0
		if st.WindowsVisited > 0 {
			meanStride = float64(st.TotalShiftAdvance) / float64(st.WindowsVisited)
		}

		sev := strings.ToLower(strings.TrimSpace(sig.Severity))
		if sev == "" {
			sev = "info"
		}
		w := sig.Weight
		if w < 0 {
			w = 0
		}
		hitCnt := len(st.Matches)
		totalMatches += hitCnt
		if sev == "warn" {
			warnMatches += hitCnt
		} else if sev == "critical" {
			critMatches += hitCnt
		}
		riskScore += hitCnt * w

		totalP1 += st.Phase1Shifts
		totalP2 += st.Phase2Shifts
		totalSkip += st.PrefixCarrySkipped
		totalWindows += st.WindowsVisited
		totalAdvance += st.TotalShiftAdvance
		totalComps += st.ByteComparisons
		totalNaive += naiveWorst

		ruleAudits = append(ruleAudits, RCRuleAudit{
			SigID:              sigID,
			Pattern:            sig.Pattern,
			PatternLenM:        len(pat),
			Severity:           sev,
			NoHolesCountND:     rc.nd,
			HolesCount:         len(pat) - rc.nd,
			Phase1ShiftsCount:  st.Phase1Shifts,
			Phase2ShiftsCount:  st.Phase2Shifts,
			PrefixCarrySkipped: st.PrefixCarrySkipped,
			MeanStrideLength:   meanStride,
			MatchesFound:       hitCnt,
			ByteComparisons:    st.ByteComparisons,
			LinearBound2NOK:    bound2NOK,
			NaiveWorstComps:    naiveWorst,
			SavedVsNaiveComps:  saved,
		})
	}

	overallStride := 1.0
	if totalWindows > 0 {
		overallStride = float64(totalAdvance) / float64(totalWindows)
	}
	savedTotal := totalNaive - totalComps
	if savedTotal < 0 {
		savedTotal = 0
	}
	meanCompsPerByte := float64(totalComps) / float64(n*len(spec.Signatures))
	riskUtil := (float64(riskScore) / float64(riskCap)) * 100.0
	clampedRing := int(riskUtil + 0.5)
	if clampedRing < 0 {
		clampedRing = 0
	} else if clampedRing > 100 {
		clampedRing = 100
	}

	verdict := VerdictCertifiedReverseColussiClean
	gateSafe := true
	assurance := 100
	if !allBijectOK || !allPeriodOK || !allLinear2NOK || !allOracleExactOK || critMatches > 0 || riskScore > riskCap {
		verdict = VerdictCriticalReverseColussiBreach
		gateSafe = false
		assurance = 34
	} else if warnMatches > 0 || riskScore > riskCap/2 {
		verdict = VerdictWarnReverseColussiDrift
		gateSafe = true
		assurance = 78
	}

	diag := fmt.Sprintf(
		"ReverseColussi(1994) scanned %dB across %d rules: comps=%d/%d (%.3f/B), stride=%.2f, carry_skips=%d, risk=%d/%d (%s).",
		n, len(spec.Signatures), totalComps, totalNaive, meanCompsPerByte, overallStride, totalSkip, riskScore, riskCap, verdict,
	)

	digestPayload := fmt.Sprintf(
		"reversecolussi:v1|ord=%d|name=%s|preset=%s|n=%d|p1=%d|p2=%d|skip=%d|comps=%d|matches=%d|risk=%d/%d|verdict=%s",
		PrimitiveOrdinal, name, preset, n, totalP1, totalP2, totalSkip, totalComps, totalMatches, riskScore, riskCap, verdict,
	)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &ReverseColussiReport{
		ProofID:                 "rc_" + digestHex[:12],
		PrimitiveOrdinal:        PrimitiveOrdinal,
		ScannerName:             name,
		Preset:                  preset,
		SignaturesCount:         len(spec.Signatures),
		StreamBytesN:            n,
		TotalPhase1Shifts:       totalP1,
		TotalPhase2Shifts:       totalP2,
		TotalPrefixCarrySkipped: totalSkip,
		OverallMeanStrideLength: overallStride,
		TotalByteComparisons:    totalComps,
		TotalNaiveWorstComps:    totalNaive,
		SavedVsNaiveComps:       savedTotal,
		MeanComparisonsPerByte:  meanCompsPerByte,
		TotalMatchesFound:       totalMatches,
		WarnMatchesCount:        warnMatches,
		CriticalMatchesCount:    critMatches,
		WeightedRiskScore:       riskScore,
		RiskCap:                 riskCap,
		RiskUtilizationPct:      riskUtil,
		ClampedRiskRingPct:      clampedRing,
		PartitionBijectionOK:    allBijectOK,
		Phase2PeriodShiftOK:     allPeriodOK,
		LinearWorstCase2NOK:     allLinear2NOK,
		BruteForceOracleExactOK: allOracleExactOK,
		AssuranceScorePct:       assurance,
		Diagnostic:              diag,
		RuleStats:               ruleAudits,
		Verdict:                 verdict,
		GateReverseColussiSafe:  gateSafe,
		ProofDigestSHA256:       digestHex,
	}, nil
}

// PresetReverseColussiSpec returns canonical clean, warn, and breach host-audit presets.
func PresetReverseColussiSpec(preset, scannerName string) ReverseColussiSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "reversecolussi-host-scanner"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	baseRules := []RCSignature{
		{SigID: "elf-ld-preload-hijack", Pattern: "LD_PRELOAD=/tmp/", Severity: "critical", Weight: 65},
		{SigID: "memfd-execve-implant", Pattern: "memfd_create:exec", Severity: "critical", Weight: 70},
		{SigID: "sudoers-nopasswd-drift", Pattern: "NOPASSWD:ALL_DRIFT", Severity: "warn", Weight: 32},
		{SigID: "rawxapp-nonroot-ok", Pattern: "uid=rawxapp(nonroot)", Severity: "info", Weight: 0},
	}

	switch p {
	case "elevated_reversecolussi_drift_warn", "warn":
		stream := strings.Repeat("telemetry=ok uid=rawxapp(nonroot) systemd=healthy ", 14) +
			"audit_notice=NOPASSWD:ALL_DRIFT audit_notice=NOPASSWD:ALL_DRIFT " +
			strings.Repeat("cgroup=isolated seccomp=enforced ", 12)
		return ReverseColussiSpec{
			ScannerName: name,
			Preset:      "elevated_reversecolussi_drift_warn",
			StreamText:  stream,
			Signatures:  baseRules,
			RiskCap:     100,
		}
	case "critical_reversecolussi_breach", "breach", "critical":
		stream := strings.Repeat("telemetry=ok uid=rawxapp(nonroot) ", 12) +
			"ALERT:LD_PRELOAD=/tmp/libhook.so ALERT:memfd_create:exec NOPASSWD:ALL_DRIFT " +
			strings.Repeat("edge=tls13_sni ", 12)
		return ReverseColussiSpec{
			ScannerName: name,
			Preset:      "critical_reversecolussi_breach",
			StreamText:  stream,
			Signatures:  baseRules,
			RiskCap:     100,
		}
	default:
		stream := strings.Repeat("telemetry=ok uid=rawxapp(nonroot) seccomp=strict tls=1.3 ", 22)
		return ReverseColussiSpec{
			ScannerName: name,
			Preset:      "certified_reversecolussi_clean",
			StreamText:  stream,
			Signatures:  baseRules,
			RiskCap:     100,
		}
	}
}
