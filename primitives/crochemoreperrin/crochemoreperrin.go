// Package crochemoreperrin implements the Crochemore-Perrin (JACM 1991) Two-Way
// Critical-Factorization O(1)-auxiliary-space linear-time string matcher and
// release-stream certifier (480th standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies (100% Go standard library).
package crochemoreperrin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// CrochemorePerrinRule defines one release-stream signature certified via Two-Way critical factorization.
type CrochemorePerrinRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// CrochemorePerrinSpec configures a Crochemore-Perrin critical-factorization certification run.
type CrochemorePerrinSpec struct {
	ScannerName string                 `json:"scanner_name"`
	Preset      string                 `json:"preset"`
	Stream      string                 `json:"stream"`
	Signatures  []CrochemorePerrinRule `json:"signatures"`
	RiskCap     int                    `json:"risk_cap"`
}

// CrochemorePerrinRuleStat records per-signature critical-factorization and comparison telemetry.
type CrochemorePerrinRuleStat struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	CriticalCutIndex   int     `json:"critical_cut_index"`
	LocalPeriodR       int     `json:"local_period_r"`
	GlobalPeriodP      int     `json:"global_period_p"`
	PeriodicLeftCase   bool    `json:"periodic_left_case"`
	Severity           string  `json:"severity"`
	MatchesFound       int     `json:"matches_found"`
	CharComparisons    int     `json:"char_comparisons"`
	TwoWayLinearCap2N  int     `json:"twoway_linear_cap_2n"`
	CompsPerByteRatio  float64 `json:"comps_per_byte_ratio"`
	ClampedHeadroomPct int     `json:"clamped_headroom_pct"`
}

// CrochemorePerrinReport summarizes a Crochemore-Perrin Two-Way certification proof (480th Milestone).
type CrochemorePerrinReport struct {
	ProofID                    string                     `json:"proof_id"`
	ScannerName                string                     `json:"scanner_name"`
	Preset                     string                     `json:"preset"`
	SignaturesCount            int                        `json:"signatures_count"`
	StreamBytesN               int                        `json:"stream_bytes_n"`
	PeriodicSignaturesCount    int                        `json:"periodic_signatures_count"`
	NonPeriodicSignaturesCount int                        `json:"non_periodic_signatures_count"`
	AuxWorkingWordsPerRule     int                        `json:"aux_working_words_per_rule"`
	TotalCharComparisons       int                        `json:"total_char_comparisons"`
	TotalTwoWayLinearCap       int                        `json:"total_twoway_linear_cap"`
	SavedAuxTableBytesVsKMP    int                        `json:"saved_aux_table_bytes_vs_kmp"`
	TotalMatchesFound          int                        `json:"total_matches_found"`
	ShiftWarnMatches           int                        `json:"shift_warn_matches"`
	CriticalBreachMatches      int                        `json:"critical_breach_matches"`
	WeightedRiskScore          int                        `json:"weighted_risk_score"`
	RiskCap                    int                        `json:"risk_cap"`
	RiskUtilizationPct         float64                    `json:"risk_utilization_pct"`
	ClampedRiskRingPct         int                        `json:"clamped_risk_ring_pct"`
	CriticalFactTheoremOK      bool                       `json:"critical_fact_theorem_ok"`
	LinearTwoNBoundOK          bool                       `json:"linear_two_n_bound_ok"`
	NaiveOracleAgreementOK     bool                       `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct          int                        `json:"assurance_score_pct"`
	Diagnostic                 string                     `json:"diagnostic"`
	RuleStats                  []CrochemorePerrinRuleStat `json:"rule_stats"`
	Verdict                    string                     `json:"verdict"`
	GateCrochemorePerrinSafe   bool                       `json:"gate_crochemore_perrin_safe"`
	ProofDigestSHA256          string                     `json:"proof_digest_sha256"`
}

// maximalSuffix computes (ell, p) where P[ell+1:] is the lexicographically maximal suffix of P
// under standard order (rev=false) or reverse alphabet order (rev=true), in O(m) time and O(1) space.
func maximalSuffix(pat []byte, rev bool) (ell int, p int) {
	m := len(pat)
	ell = -1
	j := 0
	k := 1
	p = 1
	for j+k < m {
		a := pat[j+k]
		b := pat[ell+k]
		less := a < b
		if rev {
			less = a > b
		}
		if less {
			j += k
			k = 1
			p = j - ell
		} else if a == b {
			if k != p {
				k++
			} else {
				j += p
				k = 1
			}
		} else {
			ell = j
			j = ell + 1
			k = 1
			p = 1
		}
	}
	return ell, p
}

// CriticalFactorization computes the Crochemore-Perrin critical cut index c in [0, m-1],
// stride period, and whether the left factor P[0:c] is a suffix of P[c:c+p] (periodic case).
func CriticalFactorization(pat []byte) (cut int, stride int, periodic bool) {
	m := len(pat)
	if m == 0 {
		return 0, 1, false
	}
	ell1, p1 := maximalSuffix(pat, false)
	ell2, p2 := maximalSuffix(pat, true)
	ell, p := ell1, p1
	if ell2 > ell1 {
		ell, p = ell2, p2
	}
	cut = ell + 1 // in [0, m-1]
	if cut == 0 {
		// Left factor is empty; right scan alone advances by p when P[0:m] is 1-periodic, or max(0,m)+1?
		// Wait: if cut == 0, ell == -1, meaning both orders chose index 0 => pat is monochrome (all equal bytes, p == 1).
		if p <= m && bytes.Equal(pat[:cut], pat[p:p+cut]) {
			return 0, p, true
		}
		return 0, m, false
	}
	if cut+p <= m && bytes.Equal(pat[:cut], pat[p:p+cut]) {
		return cut, p, true
	}
	if m-cut > cut {
		stride = m - cut + 1
	} else {
		stride = cut + 1
	}
	return cut, stride, false
}

func globalMinimalPeriod(pat []byte) int {
	m := len(pat)
	for p := 1; p <= m; p++ {
		ok := true
		for i := 0; i+p < m; i++ {
			if pat[i] != pat[i+p] {
				ok = false
				break
			}
		}
		if ok {
			return p
		}
	}
	return m
}

// localMinimalPeriod computes the shortest local repetition r >= 1 centered across cut in [0, m-1].
func localMinimalPeriod(pat []byte, cut int) int {
	m := len(pat)
	if m <= 1 || cut <= 0 || cut >= m {
		return globalMinimalPeriod(pat)
	}
	for r := 1; r <= m; r++ {
		lo := cut - r
		if lo < 0 {
			lo = 0
		}
		hi := m - 1 - r
		if cut-1 < hi {
			hi = cut - 1
		}
		ok := true
		for i := lo; i <= hi; i++ {
			if pat[i] != pat[i+r] {
				ok = false
				break
			}
		}
		if ok {
			return r
		}
	}
	return m
}

// SearchTwoWay finds all occurrences of pat in text in O(N) time and O(1) auxiliary space,
// returning match starting indices, character comparisons, critical cut, local period, global period, and periodic flag.
func SearchTwoWay(text, pat []byte) (matches []int, comps int, cut int, localR int, globalP int, periodic bool) {
	n, m := len(text), len(pat)
	if m == 0 || n < m {
		cut, _, periodic = CriticalFactorization(pat)
		return nil, 0, cut, localMinimalPeriod(pat, cut), globalMinimalPeriod(pat), periodic
	}
	cut, stride, periodic := CriticalFactorization(pat)
	ell := cut - 1
	localR = localMinimalPeriod(pat, cut)
	globalP = globalMinimalPeriod(pat)

	pos := 0
	if periodic {
		memory := -1
		for pos <= n-m {
			i := ell + 1
			if memory+1 > i {
				i = memory + 1
			}
			for i < m {
				comps++
				if pat[i] != text[pos+i] {
					break
				}
				i++
			}
			if i < m {
				pos += i - ell
				memory = -1
			} else {
				j := ell
				for j > memory {
					comps++
					if pat[j] != text[pos+j] {
						break
					}
					j--
				}
				if j <= memory {
					matches = append(matches, pos)
				}
				pos += stride
				memory = m - stride - 1
			}
		}
	} else {
		for pos <= n-m {
			i := ell + 1
			for i < m {
				comps++
				if pat[i] != text[pos+i] {
					break
				}
				i++
			}
			if i < m {
				pos += i - ell
			} else {
				j := ell
				for j >= 0 {
					comps++
					if pat[j] != text[pos+j] {
						break
					}
					j--
				}
				if j < 0 {
					matches = append(matches, pos)
				}
				pos += stride
			}
		}
	}
	return matches, comps, cut, localR, globalP, periodic
}

func naiveMatchPositions(text, pat []byte) []int {
	var out []int
	n, m := len(text), len(pat)
	if m == 0 || n < m {
		return out
	}
	for i := 0; i <= n-m; i++ {
		if bytes.Equal(text[i:i+m], pat) {
			out = append(out, i)
		}
	}
	return out
}

// PresetCrochemorePerrinSpec returns deterministic release-stream certification presets.
func PresetCrochemorePerrinSpec(preset, scannerName string) CrochemorePerrinSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "crochemore-perrin-v69"
	}
	switch strings.TrimSpace(preset) {
	case "critical_factor_shift_near_cap_warn":
		stream := strings.Repeat("hdr=v2;oci=sha256:480fpl;abaababa_retry=1;slsa=ok;abacabac_shift=1;", 12)
		return CrochemorePerrinSpec{
			ScannerName: name,
			Preset:      "critical_factor_shift_near_cap_warn",
			Stream:      stream,
			RiskCap:     100,
			Signatures: []CrochemorePerrinRule{
				{SigID: "CP-SIG-01", Pattern: "oci=sha256:480fpl", Severity: "info", Weight: 1},
				{SigID: "CP-SIG-02", Pattern: "abaababa_retry=1", Severity: "warn", Weight: 4},
				{SigID: "CP-SIG-03", Pattern: "abacabac_shift=1", Severity: "warn", Weight: 2},
				{SigID: "CP-SIG-04", Pattern: "HOST_ROOT_ESCAPE", Severity: "critical", Weight: 30},
			},
		}
	case "critical_tamper_twoway_breach":
		stream := strings.Repeat("hdr=v2;oci=sha256:480fpl;HOST_ROOT_ESCAPE=1;UNSIGNED_ELF_INJECT=1;", 10)
		return CrochemorePerrinSpec{
			ScannerName: name,
			Preset:      "critical_tamper_twoway_breach",
			Stream:      stream,
			RiskCap:     100,
			Signatures: []CrochemorePerrinRule{
				{SigID: "CP-SIG-01", Pattern: "oci=sha256:480fpl", Severity: "info", Weight: 1},
				{SigID: "CP-SIG-02", Pattern: "abaababa_retry=1", Severity: "warn", Weight: 4},
				{SigID: "CP-SIG-03", Pattern: "HOST_ROOT_ESCAPE=1", Severity: "critical", Weight: 15},
				{SigID: "CP-SIG-04", Pattern: "UNSIGNED_ELF_INJECT=1", Severity: "critical", Weight: 15},
			},
		}
	default:
		stream := strings.Repeat("hdr=v2;oci=sha256:480fpl;abaababa_clean=ok;slsa_provenance=verified;rawxapp=nonroot;", 11)
		return CrochemorePerrinSpec{
			ScannerName: name,
			Preset:      "certified_crochemore_perrin_twoway_clean",
			Stream:      stream,
			RiskCap:     100,
			Signatures: []CrochemorePerrinRule{
				{SigID: "CP-SIG-01", Pattern: "abaababa_clean=ok", Severity: "info", Weight: 1},
				{SigID: "CP-SIG-02", Pattern: "oci=sha256:480fpl", Severity: "info", Weight: 1},
				{SigID: "CP-SIG-03", Pattern: "abacabac_shift=1", Severity: "warn", Weight: 5},
				{SigID: "CP-SIG-04", Pattern: "HOST_ROOT_ESCAPE", Severity: "critical", Weight: 30},
			},
		}
	}
}

// CertifyCrochemorePerrin executes Crochemore-Perrin Two-Way stream certification and theorem verification.
func CertifyCrochemorePerrin(spec CrochemorePerrinSpec) (*CrochemorePerrinReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("crochemoreperrin: scanner_name is required")
	}
	if len(spec.Stream) == 0 {
		return nil, errors.New("crochemoreperrin: non-empty stream is required")
	}
	if len(spec.Signatures) == 0 {
		return nil, errors.New("crochemoreperrin: at least one signature is required")
	}
	riskCap := spec.RiskCap
	if riskCap <= 0 {
		riskCap = 100
	}

	text := []byte(spec.Stream)
	n := len(text)
	critOK := true
	boundOK := true
	oracleOK := true

	stats := make([]CrochemorePerrinRuleStat, 0, len(spec.Signatures))
	periodicCnt := 0
	nonPeriodicCnt := 0
	totalComps := 0
	totalLinearCap := 0
	savedTableBytes := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	weightedRisk := 0

	for _, sig := range spec.Signatures {
		pat := []byte(sig.Pattern)
		if len(pat) == 0 {
			return nil, fmt.Errorf("crochemoreperrin: empty pattern in %s", sig.SigID)
		}
		matches, comps, cut, localR, globalP, periodic := SearchTwoWay(text, pat)
		naive := naiveMatchPositions(text, pat)

		if localR != globalP || cut < 0 || cut >= len(pat) {
			critOK = false
		}
		twoNCap := 2 * n
		if n >= len(pat) && 2*n-len(pat) > n {
			twoNCap = 2*n - len(pat)
		}
		if comps > twoNCap {
			boundOK = false
		}
		if len(matches) != len(naive) {
			oracleOK = false
		} else {
			for idx := range matches {
				if matches[idx] != naive[idx] {
					oracleOK = false
					break
				}
			}
		}

		if periodic {
			periodicCnt++
		} else {
			nonPeriodicCnt++
		}
		totalComps += comps
		totalLinearCap += twoNCap
		// KMP/Colussi allocate O(m) int slices (8 bytes/entry); Two-Way uses O(1) scalar registers.
		savedTableBytes += len(pat) * 8
		mc := len(matches)
		totalMatches += mc
		switch sig.Severity {
		case "critical":
			critMatches += mc
		case "warn":
			warnMatches += mc
		}
		w := sig.Weight
		if w <= 0 {
			w = 1
		}
		weightedRisk += mc * w

		ratio := float64(comps) / float64(n)
		headroom := 100 - int((float64(comps)*100.0)/float64(twoNCap))
		if headroom < 0 {
			headroom = 0
		} else if headroom > 100 {
			headroom = 100
		}
		stats = append(stats, CrochemorePerrinRuleStat{
			SigID:              sig.SigID,
			Pattern:            sig.Pattern,
			PatternLenM:        len(pat),
			CriticalCutIndex:   cut,
			LocalPeriodR:       localR,
			GlobalPeriodP:      globalP,
			PeriodicLeftCase:   periodic,
			Severity:           sig.Severity,
			MatchesFound:       mc,
			CharComparisons:    comps,
			TwoWayLinearCap2N:  twoNCap,
			CompsPerByteRatio:  ratio,
			ClampedHeadroomPct: headroom,
		})
	}

	utilPct := (float64(weightedRisk) * 100.0) / float64(riskCap)
	ringPct := int(utilPct + 0.5)
	if ringPct < 0 {
		ringPct = 0
	} else if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_CROCHEMORE_PERRIN_TWOWAY_CLEAN"
	safe := true
	if !critOK || !boundOK || !oracleOK || critMatches > 0 || weightedRisk > riskCap {
		verdict = "BREACH_CROCHEMORE_PERRIN_TAMPER"
		safe = false
	} else if warnMatches > 0 || utilPct >= 75.0 {
		verdict = "WARN_CROCHEMORE_PERRIN_SHIFT_NEAR_CAP"
		safe = true
	}

	assurance := 100
	if !safe {
		assurance = 25
	} else if verdict == "WARN_CROCHEMORE_PERRIN_SHIFT_NEAR_CAP" {
		assurance = 84
	}

	diag := fmt.Sprintf("Crochemore-Perrin Two-Way %s on %s: N=%dB, rules=%d (periodic=%d/nonperiodic=%d), comps=%d<=%d (O(1) space, saved %dB tables), risk=%d/%d.",
		verdict, name, n, len(stats), periodicCnt, nonPeriodicCnt, totalComps, totalLinearCap, savedTableBytes, weightedRisk, riskCap)

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, n, totalComps, weightedRisk, critOK, boundOK, oracleOK, verdict)))
	digest := hex.EncodeToString(sum[:])

	return &CrochemorePerrinReport{
		ProofID:                    "cp_" + digest[:12],
		ScannerName:                name,
		Preset:                     spec.Preset,
		SignaturesCount:            len(stats),
		StreamBytesN:               n,
		PeriodicSignaturesCount:    periodicCnt,
		NonPeriodicSignaturesCount: nonPeriodicCnt,
		AuxWorkingWordsPerRule:     4,
		TotalCharComparisons:       totalComps,
		TotalTwoWayLinearCap:       totalLinearCap,
		SavedAuxTableBytesVsKMP:    savedTableBytes,
		TotalMatchesFound:          totalMatches,
		ShiftWarnMatches:           warnMatches,
		CriticalBreachMatches:      critMatches,
		WeightedRiskScore:          weightedRisk,
		RiskCap:                    riskCap,
		RiskUtilizationPct:         utilPct,
		ClampedRiskRingPct:         ringPct,
		CriticalFactTheoremOK:      critOK,
		LinearTwoNBoundOK:          boundOK,
		NaiveOracleAgreementOK:     oracleOK,
		AssuranceScorePct:          assurance,
		Diagnostic:                 diag,
		RuleStats:                  stats,
		Verdict:                    verdict,
		GateCrochemorePerrinSafe:   safe,
		ProofDigestSHA256:          digest,
	}, nil
}
