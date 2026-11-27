// Package colussi implements Colussi's (Information and Computation 1994) partitioned
// nohole/hole two-phase tight O(N) string-matching algorithm (476th RawGo Primitive)
// guaranteeing <= (3*N)/2 character comparisons via 100% Go standard library.
package colussi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ColussiRuleSpec defines one release-stream signature verified via Colussi partitioned matching.
type ColussiRuleSpec struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"`
	RiskWeight int    `json:"risk_weight"`
}

// ColussiSpec configures a multi-signature Colussi partitioned stream certification run.
type ColussiSpec struct {
	ScannerName string            `json:"scanner_name"`
	Preset      string            `json:"preset"`
	StreamText  string            `json:"stream_text"`
	Rules       []ColussiRuleSpec `json:"rules"`
	RiskCap     int               `json:"risk_cap"`
}

// ColussiRuleStat records per-signature nohole/hole partition counts and comparison telemetry.
type ColussiRuleStat struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	NoholesCountND     int     `json:"noholes_count_nd"`
	HolesCount         int     `json:"holes_count"`
	Severity           string  `json:"severity"`
	MatchesFound       int     `json:"matches_found"`
	CharComparisons    int     `json:"char_comparisons"`
	FloorThreeHalvesN  int     `json:"floor_three_halves_n"`
	CompsPerByteRatio  float64 `json:"comps_per_byte_ratio"`
	ClampedHeadroomPct int     `json:"clamped_headroom_pct"`
}

// ColussiReport certifies nohole/hole partition bijection, <= floor(3N/2) comparisons, and oracle parity.
type ColussiReport struct {
	ProofID                   string            `json:"proof_id"`
	ScannerName               string            `json:"scanner_name"`
	Preset                    string            `json:"preset"`
	SignaturesCount           int               `json:"signatures_count"`
	StreamBytesN              int               `json:"stream_bytes_n"`
	TotalNoholesND            int               `json:"total_noholes_nd"`
	TotalHolesCount           int               `json:"total_holes_count"`
	TotalCharComparisons      int               `json:"total_char_comparisons"`
	TotalFloorThreeHalvesCap  int               `json:"total_floor_three_halves_cap"`
	SavedVsStandardKMPCeiling int               `json:"saved_vs_standard_kmp_ceiling"`
	TotalMatchesFound         int               `json:"total_matches_found"`
	HoleWarnMatches           int               `json:"hole_warn_matches"`
	CriticalBreachMatches     int               `json:"critical_breach_matches"`
	WeightedRiskScore         int               `json:"weighted_risk_score"`
	RiskCap                   int               `json:"risk_cap"`
	RiskUtilizationPct        float64           `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int               `json:"clamped_risk_ring_pct"`
	PartitionBijectionOK      bool              `json:"partition_bijection_ok"`
	ThreeHalvesFloorBoundOK   bool              `json:"three_halves_floor_bound_ok"`
	NaiveOracleAgreementOK    bool              `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct         int               `json:"assurance_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	RuleStats                 []ColussiRuleStat `json:"rule_stats"`
	Verdict                   string            `json:"verdict"`
	GateColussiSafe           bool              `json:"gate_colussi_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// BuildColussiTables partitions [0..m-1] into noholes (h[0..nd-1], ascending) and holes (h[nd..m-1], descending)
// and computes Colussi's shift[0..m] and next[0..m] tables.
func BuildColussiTables(pattern []byte) (h, shift, next []int, nd int) {
	m := len(pattern)
	if m == 0 {
		return nil, nil, nil, 0
	}
	hmax := make([]int, m+2)
	kmin := make([]int, m)
	rmin := make([]int, m)
	nhd0 := make([]int, m+1)
	h = make([]int, m)
	shift = make([]int, m+1)
	next = make([]int, m+1)

	// 1. Compute hmax[1..m]
	i := 1
	k := 1
	for k <= m {
		for i < m && pattern[i] == pattern[i-k] {
			i++
		}
		hmax[k] = i
		q := k + 1
		for q <= m && hmax[q-k]+k < i {
			hmax[q] = hmax[q-k] + k
			q++
		}
		k = q
		if k == i+1 {
			i = k
		}
	}

	// 2. Compute kmin[0..m-1]
	for k = m; k >= 1; k-- {
		if hmax[k] < m {
			kmin[hmax[k]] = k
		}
	}

	// 3. Compute rmin[0..m-1]
	r := m
	for idx := m - 1; idx >= 0; idx-- {
		if hmax[idx+1] == m {
			r = idx + 1
		}
		if kmin[idx] == 0 {
			rmin[idx] = r
		} else {
			rmin[idx] = 0
		}
	}

	// 4. Partition [0..m-1] into noholes (ascending) and holes (descending)
	s := m
	nd = 0
	for idx := 0; idx < m; idx++ {
		if kmin[idx] == 0 {
			s--
			h[s] = idx
		} else {
			h[nd] = idx
			nd++
		}
	}

	// 5. Compute nhd0[0..m] (# of noholes strictly less than idx)
	cnt := 0
	for idx := 0; idx < m; idx++ {
		nhd0[idx] = cnt
		if kmin[idx] > 0 {
			cnt++
		}
	}
	nhd0[m] = cnt

	// 6. Compute shift[0..m] and next[0..m]
	for idx := 0; idx < nd; idx++ {
		shift[idx] = kmin[h[idx]]
		next[idx] = nhd0[h[idx]-kmin[h[idx]]]
	}
	for idx := nd; idx < m; idx++ {
		shift[idx] = rmin[h[idx]]
		next[idx] = nhd0[m-rmin[h[idx]]]
	}
	// Full-match shift uses smallest period of P (r when scanning down to 0)
	fullPeriod := m
	for p := m; p >= 1; p-- {
		if hmax[p] == m {
			fullPeriod = p
		}
	}
	shift[m] = fullPeriod
	next[m] = nhd0[m-fullPeriod]
	return h, shift, next, nd
}

// SearchColussi locates all occurrences of pattern in text via Colussi's two-phase nohole/hole scan.
func SearchColussi(text, pattern []byte) (matches []int, comps int, nd int, bijectionOK bool, err error) {
	m := len(pattern)
	n := len(text)
	if m == 0 {
		return nil, 0, 0, false, errors.New("colussi: pattern must be non-empty")
	}
	h, shift, next, nd := BuildColussiTables(pattern)

	seen := make([]bool, m)
	bijectionOK = len(h) == m && nd >= 0 && nd <= m
	for _, pos := range h {
		if pos < 0 || pos >= m || seen[pos] {
			bijectionOK = false
			break
		}
		seen[pos] = true
	}

	if m > n {
		return nil, 0, nd, bijectionOK, nil
	}
	if m == 1 {
		b := pattern[0]
		for idx := 0; idx < n; idx++ {
			comps++
			if text[idx] == b {
				matches = append(matches, idx)
			}
		}
		return matches, comps, nd, bijectionOK, nil
	}

	j := 0
	i := 0
	last := -1
	for j <= n-m {
		for i < m && last < j+h[i] {
			comps++
			if pattern[h[i]] == text[j+h[i]] {
				i++
			} else {
				break
			}
		}
		if i == m || last >= j+h[i] {
			matches = append(matches, j)
			i = m
		}
		if i >= nd {
			last = j + m - 1
		}
		j += shift[i]
		i = next[i]
	}
	return matches, comps, nd, bijectionOK, nil
}

func naiveOffsets(text, pattern []byte) []int {
	var out []int
	n, m := len(text), len(pattern)
	if m == 0 || m > n {
		return out
	}
	for i := 0; i <= n-m; i++ {
		ok := true
		for j := 0; j < m; j++ {
			if text[i+j] != pattern[j] {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, i)
		}
	}
	return out
}

// PresetColussiSpec returns deterministic Colussi partitioned stream scenarios.
func PresetColussiSpec(preset, scannerName string) ColussiSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "colussi-partition-v68"
	}
	switch strings.TrimSpace(preset) {
	case "hole_shift_retry_near_cap_warn", "hole_warn":
		frame := "STREAM_V68::ABAB_HOLE_SHIFT_WARN::SLSA_VERIFIED::NONROOT_OK|"
		return ColussiSpec{
			ScannerName: name,
			Preset:      "hole_shift_retry_near_cap_warn",
			StreamText:  strings.Repeat(frame, 14),
			RiskCap:     100,
			Rules: []ColussiRuleSpec{
				{SigID: "COL-SIG-01", Pattern: "SLSA_VERIFIED", Severity: "info", RiskWeight: 1},
				{SigID: "COL-SIG-02", Pattern: "ABAB_HOLE_SHIFT_WARN", Severity: "warn", RiskWeight: 5},
				{SigID: "COL-SIG-03", Pattern: "HOST_ESCAPE_TAMPER", Severity: "critical", RiskWeight: 30},
			},
		}
	case "critical_tamper_colussi_breach", "tamper_breach":
		frame := "STREAM_V68::ABAB_HOLE_SHIFT_WARN::HOST_ESCAPE_TAMPER::ABORT|"
		return ColussiSpec{
			ScannerName: name,
			Preset:      "critical_tamper_colussi_breach",
			StreamText:  strings.Repeat(frame, 8),
			RiskCap:     100,
			Rules: []ColussiRuleSpec{
				{SigID: "COL-SIG-01", Pattern: "STREAM_V68", Severity: "info", RiskWeight: 1},
				{SigID: "COL-SIG-02", Pattern: "ABAB_HOLE_SHIFT_WARN", Severity: "warn", RiskWeight: 4},
				{SigID: "COL-SIG-03", Pattern: "HOST_ESCAPE_TAMPER", Severity: "critical", RiskWeight: 25},
			},
		}
	default:
		frame := "RELEASE_V68::ABABA_PARTITION_CLEAN::OCI_PINNED_256::SVCWORK_OK|"
		return ColussiSpec{
			ScannerName: name,
			Preset:      "certified_colussi_partition_bound_clean",
			StreamText:  strings.Repeat(frame, 14),
			RiskCap:     100,
			Rules: []ColussiRuleSpec{
				{SigID: "COL-SIG-01", Pattern: "ABABA_PARTITION_CLEAN", Severity: "info", RiskWeight: 1},
				{SigID: "COL-SIG-02", Pattern: "OCI_PINNED_256", Severity: "info", RiskWeight: 1},
				{SigID: "COL-SIG-03", Pattern: "ABAB_HOLE_SHIFT_WARN", Severity: "warn", RiskWeight: 6},
				{SigID: "COL-SIG-04", Pattern: "HOST_ESCAPE_TAMPER", Severity: "critical", RiskWeight: 30},
			},
		}
	}
}

// CertifyColussi executes Colussi two-phase matching and certifies partition bijection, <= (3N)/2 bound, and oracle parity.
func CertifyColussi(spec ColussiSpec) (*ColussiReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "colussi-partition-v68"
	}
	text := []byte(spec.StreamText)
	if len(text) == 0 {
		return nil, errors.New("colussi: stream_text must be non-empty")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("colussi: at least one rule is required")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	n := len(text)
	floorBound := max(1, (3*n)/2)
	totalND := 0
	totalHoles := 0
	totalComps := 0
	totalFloorCap := 0
	total2N := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0

	allBijectionOK := true
	allBoundOK := true
	allOracleOK := true

	stats := make([]ColussiRuleStat, 0, len(spec.Rules))
	for _, r := range spec.Rules {
		pat := []byte(r.Pattern)
		matches, comps, nd, bijOK, err := SearchColussi(text, pat)
		if err != nil {
			return nil, err
		}
		if !bijOK {
			allBijectionOK = false
		}
		if comps > floorBound {
			allBoundOK = false
		}
		oracle := naiveOffsets(text, pat)
		if len(matches) != len(oracle) {
			allOracleOK = false
		} else {
			for idx := range matches {
				if matches[idx] != oracle[idx] {
					allOracleOK = false
					break
				}
			}
		}

		holes := len(pat) - nd
		totalND += nd
		totalHoles += holes
		totalComps += comps
		totalFloorCap += floorBound
		total2N += 2 * n
		hits := len(matches)
		totalMatches += hits

		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		if sev == "" {
			sev = "info"
		}
		w := max(1, r.RiskWeight)
		switch sev {
		case "critical":
			critMatches += hits
			riskScore += hits * w
		case "warn":
			warnMatches += hits
			riskScore += hits * w
		default:
			sev = "info"
			riskScore += hits * w
		}

		ratio := math.Round((float64(comps)/float64(max(1, n)))*1000.0) / 1000.0
		headroom := min(100, max(10, int(math.Round((1.0-float64(comps)/float64(max(1, floorBound)))*100.0))))
		stats = append(stats, ColussiRuleStat{
			SigID:              r.SigID,
			Pattern:            r.Pattern,
			PatternLenM:        len(pat),
			NoholesCountND:     nd,
			HolesCount:         holes,
			Severity:           sev,
			MatchesFound:       hits,
			CharComparisons:    comps,
			FloorThreeHalvesN:  floorBound,
			CompsPerByteRatio:  ratio,
			ClampedHeadroomPct: headroom,
		})
	}

	riskUtil := math.Round((float64(riskScore)/float64(riskCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(riskUtil))))

	verdict := "CERTIFIED_COLUSSI_PARTITION_BOUND_CLEAN"
	gateSafe := true
	assurance := 100
	if !allBijectionOK || !allBoundOK || !allOracleOK || critMatches > 0 || riskScore > riskCap {
		verdict = "BREACH_COLUSSI_CRITICAL_TAMPER"
		gateSafe = false
		assurance = 24
	} else if warnMatches > 0 || riskUtil >= 65.0 {
		verdict = "WARN_COLUSSI_HOLE_SHIFT_NEAR_CAP"
		gateSafe = true
		assurance = 84
	}

	canon := fmt.Sprintf("colussi:v1|name=%s|preset=%s|n=%d|nd=%d|holes=%d|comps=%d/%d|hits=%d|risk=%d/%d|verdict=%s",
		name, spec.Preset, n, totalND, totalHoles, totalComps, totalFloorCap, totalMatches, riskScore, riskCap, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("Colussi Partitioned %s on %s: noholes=%d, holes=%d, comps=%d<=%d (saved %d vs 2N KMP), risk=%d/%d.",
		verdict, name, totalND, totalHoles, totalComps, totalFloorCap, max(0, total2N-totalComps), riskScore, riskCap)

	return &ColussiReport{
		ProofID:                   "col_" + digestHex[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		SignaturesCount:           len(stats),
		StreamBytesN:              n,
		TotalNoholesND:            totalND,
		TotalHolesCount:           totalHoles,
		TotalCharComparisons:      totalComps,
		TotalFloorThreeHalvesCap:  totalFloorCap,
		SavedVsStandardKMPCeiling: max(0, total2N-totalComps),
		TotalMatchesFound:         totalMatches,
		HoleWarnMatches:           warnMatches,
		CriticalBreachMatches:     critMatches,
		WeightedRiskScore:         riskScore,
		RiskCap:                   riskCap,
		RiskUtilizationPct:        riskUtil,
		ClampedRiskRingPct:        clampedRing,
		PartitionBijectionOK:      allBijectionOK,
		ThreeHalvesFloorBoundOK:   allBoundOK,
		NaiveOracleAgreementOK:    allOracleOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		RuleStats:                 stats,
		Verdict:                   verdict,
		GateColussiSafe:           gateSafe,
		ProofDigestSHA256:         digestHex,
	}, nil
}
