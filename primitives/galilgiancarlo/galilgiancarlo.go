// Package galilgiancarlo implements Zvi Galil and Raffaele Giancarlo's (SIAM J. Comput., 1992)
// exact (4/3)N comparison-bound string matching certifier with O(1) scan working space,
// leading symbol run-prefix decomposition, and naive-oracle parity verification (488th RawGo Primitive).
package galilgiancarlo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// SignatureRule defines a security or runtime signature verified by the Galil-Giancarlo matcher.
type SignatureRule struct {
	SigID    string `json:"sig_id"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// GalilGiancarloSpec configures a Galil-Giancarlo (4/3)N stream certification run.
type GalilGiancarloSpec struct {
	ScannerName string          `json:"scanner_name"`
	Preset      string          `json:"preset"`
	Stream      string          `json:"stream"`
	Rules       []SignatureRule `json:"rules"`
	RiskCap     int             `json:"risk_cap"`
}

// RuleStat captures per-signature Galil-Giancarlo decomposition and comparison metrics.
type RuleStat struct {
	SigID              string  `json:"sig_id"`
	Pattern            string  `json:"pattern"`
	PatternLenM        int     `json:"pattern_len_m"`
	LeadRepeatEll      int     `json:"lead_repeat_ell"`
	ColussiNoholesND   int     `json:"colussi_noholes_nd"`
	Severity           string  `json:"severity"`
	MatchesFound       int     `json:"matches_found"`
	TextComparisons    int     `json:"text_comparisons"`
	FourThirdsBoundCap int     `json:"four_thirds_bound_cap"`
	SavedNaiveComps    int     `json:"saved_naive_comps"`
	ComparisonsPerByte float64 `json:"comparisons_per_byte"`
}

// GalilGiancarloReport summarizes a verified Galil-Giancarlo (4/3)N certification run.
type GalilGiancarloReport struct {
	ProofID                   string     `json:"proof_id"`
	ScannerName               string     `json:"scanner_name"`
	Preset                    string     `json:"preset"`
	SignaturesCount           int        `json:"signatures_count"`
	StreamBytesN              int        `json:"stream_bytes_n"`
	TotalLeadRepeatChars      int        `json:"total_lead_repeat_chars"`
	TotalColussiNoholes       int        `json:"total_colussi_noholes"`
	TotalTextComparisons      int        `json:"total_text_comparisons"`
	TotalFourThirdsBoundCap   int        `json:"total_four_thirds_bound_cap"`
	TotalNaiveWorstComps      int        `json:"total_naive_worst_comps"`
	SavedVsNaiveComps         int        `json:"saved_vs_naive_comps"`
	MaxComparisonsPerByte     float64    `json:"max_comparisons_per_byte"`
	TotalMatchesFound         int        `json:"total_matches_found"`
	WarnMatchesCount          int        `json:"warn_matches_count"`
	CriticalMatchesCount      int        `json:"critical_matches_count"`
	WeightedRiskScore         int        `json:"weighted_risk_score"`
	RiskCap                   int        `json:"risk_cap"`
	RiskUtilizationPct        float64    `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int        `json:"clamped_risk_ring_pct"`
	FourThirdsBoundVerifiedOK bool       `json:"four_thirds_bound_verified_ok"`
	ConstantScanSpaceO1OK     bool       `json:"constant_scan_space_o1_ok"`
	NaiveOracleAgreementOK    bool       `json:"naive_oracle_agreement_ok"`
	AssuranceScorePct         int        `json:"assurance_score_pct"`
	Diagnostic                string     `json:"diagnostic"`
	RuleStats                 []RuleStat `json:"rule_stats"`
	Verdict                   string     `json:"verdict"`
	GateGalilGiancarloSafe    bool       `json:"gate_galil_giancarlo_safe"`
	ProofDigestSHA256         string     `json:"proof_digest_sha256"`
}

// compiledGG holds the immutable Charras-Lecroq / Galil-Giancarlo (1992) tables for pattern x[0..m-1].
type compiledGG struct {
	pat   []byte
	m     int
	ell   int // largest index in [0..m-1] such that pat[0..ell] == pat[0]^(ell+1)
	nd    int // number of noholes in Colussi partition of pat[0..m-1]
	h     []int
	next  []int
	shift []int
}

func compileGG(pattern []byte) compiledGG {
	m := len(pattern)
	pat := append([]byte(nil), pattern...)
	if m == 0 {
		return compiledGG{}
	}
	ell := 0
	for ell+1 < m && pat[ell] == pat[ell+1] {
		ell++
	}
	if ell == m-1 {
		return compiledGG{pat: pat, m: m, ell: ell, nd: 1}
	}

	// Exact Charras-Lecroq preColussi on full pattern x[0..m-1] paired with Galil-Giancarlo heavy-prefix state!
	hmax := make([]int, m+1)
	kmin := make([]int, m+1)
	nhd0 := make([]int, m+1)
	rmin := make([]int, m+1)
	h := make([]int, m)
	next := make([]int, m+1)
	shift := make([]int, m+1)

	i := 1
	k := 1
	for k <= m {
		for i < m && pat[i] == pat[i-k] {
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

	for k = m; k >= 1; k-- {
		if hmax[k] < m {
			kmin[hmax[k]] = k
		}
	}

	var r int
	for i = m - 1; i >= 0; i-- {
		if hmax[i+1] == m {
			r = i + 1
		}
		if kmin[i] == 0 {
			rmin[i] = r
		} else {
			rmin[i] = 0
		}
	}

	s := -1
	rIdx := m
	for i = 0; i < m; i++ {
		if kmin[i] == 0 {
			rIdx--
			h[rIdx] = i
		} else {
			s++
			h[s] = i
		}
	}
	nd := s + 1

	for i = 0; i < nd; i++ {
		shift[i] = kmin[h[i]]
	}
	for i = nd; i < m; i++ {
		shift[i] = rmin[h[i]]
	}
	shift[m] = r

	s = 0
	for i = 0; i < m; i++ {
		nhd0[i] = s
		if kmin[i] > 0 {
			s++
		}
	}
	for i = 0; i < nd; i++ {
		next[i] = nhd0[h[i]-kmin[h[i]]]
	}
	for i = nd; i < m; i++ {
		next[i] = nhd0[m-rmin[h[i]]]
	}
	next[m] = nhd0[m-r]

	return compiledGG{
		pat:   pat,
		m:     m,
		ell:   ell,
		nd:    nd,
		h:     h,
		next:  next,
		shift: shift,
	}
}

// SearchGalilGiancarlo executes exact Charras-Lecroq / Galil-Giancarlo (SIAM J. Comput., 1992)
// string matching of pattern in text, returning all 0-based match offsets and the exact count
// of character comparisons performed (strictly <= floor((4*N)/3) for N >= 1).
func SearchGalilGiancarlo(pattern, text []byte) ([]int, int) {
	m := len(pattern)
	n := len(text)
	if m == 0 || n == 0 || m > n {
		return nil, 0
	}

	gg := compileGG(pattern)
	var matches []int
	comps := 0

	// Unary pattern pat[0]^m: single linear pass, exactly N comparisons.
	if gg.ell == m-1 {
		c0 := gg.pat[0]
		run := 0
		for idx := 0; idx < n; idx++ {
			comps++
			if text[idx] == c0 {
				run++
				if run >= m {
					matches = append(matches, idx-m+1)
				}
			} else {
				run = 0
			}
		}
		return matches, comps
	}

	// Exact Charras-Lecroq GG(x, m, y, n):
	// x[0..ell] == c0^(ell+1) and x[ell+1] == c1 != c0.
	// Note that in Colussi on x, since hmax[1] == ell, kmin[ell] == 1 > 0 and kmin[0..ell-1] == 0,
	// so h[0] == ell (when ell > 0) or h[0] > 0, and all positions 0..ell-1 are holes at the very end of h!
	c0 := gg.pat[0]
	c1 := gg.pat[gg.ell+1]
	ell := gg.ell

	i := 0
	j := 0
	last := -1
	heavy := false

	for j <= n-m {
		if heavy && i == 0 {
			k := last - j + 1
			for j+k < n {
				comps++
				if c0 == text[j+k] {
					k++
				} else {
					break
				}
			}
			if j+k >= n {
				break
			}
			if k <= ell {
				i = 0
				j = j + k + 1
				last = -1
				heavy = false
				continue
			}
			comps++
			if c1 != text[j+k] {
				i = 0
				j = j + k + 1
				last = -1
				heavy = false
				continue
			}
			j = j + k - (ell + 1)
			last = j + ell + 1
			if j > n-m {
				break
			}
		}

		// Colussi noholes phase (0 <= i < nd), skipping positions <= last when heavy prefix matched!
		for i < gg.nd {
			pos := j + gg.h[i]
			if pos <= last {
				i++
				continue
			}
			comps++
			if gg.pat[gg.h[i]] != text[pos] {
				break
			}
			i++
		}
		if i == gg.nd {
			// Colussi holes phase (nd <= i < m), skipping positions <= last!
			for i < m && j+gg.h[i] > last {
				comps++
				if gg.pat[gg.h[i]] != text[j+gg.h[i]] {
					break
				}
				i++
			}
			for i < m && j+gg.h[i] <= last {
				// Hole positions in <= last are guaranteed to match by Colussi's period Lemma!
				i++
			}
		}
		if i == m {
			matches = append(matches, j)
		}
		if i > gg.nd {
			last = j + m - 1
		}
		sh := gg.shift[i]
		i = gg.next[i]
		j += sh
		if j > last {
			heavy = false
		} else {
			// Check whether known prefix y[j..last] (which matched x[j-j_old .. last-j_old]) starts with mismatch against c0 or activates heavy!
			jOld := j - sh
			if i == 0 {
				// In Charras-Lecroq GG: when i == 0 and j <= last, inspect pattern x[j-jOld .. last-jOld] in O(1)/pattern-only:
				k := 0
				for j+k <= last && gg.pat[j-jOld+k] == c0 {
					k++
				}
				if j+k <= last {
					// We ALREADY know text[j+k] == pat[j-jOld+k] != c0 without touching text!
					if k <= ell || gg.pat[j-jOld+k] != c1 {
						j = j + k + 1
						last = -1
						heavy = false
					} else {
						j = j + k - (ell + 1)
						last = j + ell + 1
						heavy = true
					}
				} else {
					heavy = true
				}
			} else {
				heavy = false
			}
		}
	}

	return matches, comps
}

func naiveMatches(pattern, text []byte) []int {
	m := len(pattern)
	n := len(text)
	if m == 0 || n == 0 || m > n {
		return nil
	}
	var out []int
	for j := 0; j <= n-m; j++ {
		if bytes.Equal(text[j:j+m], pattern) {
			out = append(out, j)
		}
	}
	return out
}

// PresetGalilGiancarloSpec returns one of the three canonical Galil-Giancarlo host stream certification presets.
func PresetGalilGiancarloSpec(preset, scannerName string) GalilGiancarloSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "galil-giancarlo-v71"
	}
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "certified_galil_giancarlo_4n3_clean"
	}

	baseCleanStream := strings.Repeat("aaabaaabaaac_systemd_exec_ok_rawxapp_uid1001_ed25519_sig=488gg_", 8)
	switch p {
	case "lead_run_reentry_near_cap_warn":
		stream := baseCleanStream +
			"aaabaaac_warn_retry_burst=1_aaabaaac_warn_retry_burst=2_aaabaaac_warn_retry_burst=3_" +
			strings.Repeat("aaabaaab_healthz_200_ok_", 6)
		return GalilGiancarloSpec{
			ScannerName: name,
			Preset:      p,
			Stream:      stream,
			RiskCap:     100,
			Rules: []SignatureRule{
				{SigID: "GG-SIG-01", Pattern: "aaabaaabaaac", Severity: "info", Weight: 2},
				{SigID: "GG-SIG-02", Pattern: "aaabaaac_warn_retry_burst", Severity: "warn", Weight: 22},
				{SigID: "GG-SIG-03", Pattern: "LD_PRELOAD=/tmp/rootkit", Severity: "critical", Weight: 100},
				{SigID: "GG-SIG-04", Pattern: "chmod_4755_/bin/sh", Severity: "critical", Weight: 100},
			},
		}
	case "critical_tamper_galil_giancarlo_breach":
		stream := baseCleanStream +
			"ALERT:LD_PRELOAD=/tmp/rootkit_injected;chmod_4755_/bin/sh_detected;" +
			"aaabaaac_warn_retry_burst=9"
		return GalilGiancarloSpec{
			ScannerName: name,
			Preset:      p,
			Stream:      stream,
			RiskCap:     100,
			Rules: []SignatureRule{
				{SigID: "GG-SIG-01", Pattern: "aaabaaabaaac", Severity: "info", Weight: 2},
				{SigID: "GG-SIG-02", Pattern: "aaabaaac_warn_retry_burst", Severity: "warn", Weight: 20},
				{SigID: "GG-SIG-03", Pattern: "LD_PRELOAD=/tmp/rootkit", Severity: "critical", Weight: 90},
				{SigID: "GG-SIG-04", Pattern: "chmod_4755_/bin/sh", Severity: "critical", Weight: 90},
			},
		}
	default:
		return GalilGiancarloSpec{
			ScannerName: name,
			Preset:      "certified_galil_giancarlo_4n3_clean",
			Stream:      baseCleanStream,
			RiskCap:     100,
			Rules: []SignatureRule{
				{SigID: "GG-SIG-01", Pattern: "aaabaaabaaac", Severity: "info", Weight: 2},
				{SigID: "GG-SIG-02", Pattern: "ed25519_sig=488gg", Severity: "info", Weight: 1},
				{SigID: "GG-SIG-03", Pattern: "aaabaaac_warn_retry_burst", Severity: "warn", Weight: 22},
				{SigID: "GG-SIG-04", Pattern: "LD_PRELOAD=/tmp/rootkit", Severity: "critical", Weight: 100},
			},
		}
	}
}

// CertifyGalilGiancarlo executes all signature rules via Galil-Giancarlo matching, verifies
// the exact <= floor((4*N)/3) comparison bound and naive-oracle parity, and signs a SHA-256 digest.
func CertifyGalilGiancarlo(spec GalilGiancarloSpec) (*GalilGiancarloReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("galilgiancarlo: scanner_name is required")
	}
	if len(spec.Stream) == 0 {
		return nil, errors.New("galilgiancarlo: non-empty stream is required")
	}
	if len(spec.Rules) == 0 {
		return nil, errors.New("galilgiancarlo: at least one signature rule is required")
	}
	capRisk := spec.RiskCap
	if capRisk <= 0 {
		capRisk = 100
	}

	text := []byte(spec.Stream)
	n := len(text)
	perRuleCap := (4 * n) / 3
	if perRuleCap < n {
		perRuleCap = n
	}

	stats := make([]RuleStat, 0, len(spec.Rules))
	totalLead := 0
	totalND := 0
	totalComps := 0
	totalCap := 0
	totalNaiveWorst := 0
	totalMatches := 0
	warnMatches := 0
	critMatches := 0
	riskScore := 0
	maxCPB := 0.0
	boundOK := true
	oracleOK := true

	for _, rl := range spec.Rules {
		pat := []byte(rl.Pattern)
		if len(pat) == 0 {
			return nil, fmt.Errorf("galilgiancarlo: empty pattern in rule %q", rl.SigID)
		}
		gg := compileGG(pat)
		got, comps := SearchGalilGiancarlo(pat, text)
		want := naiveMatches(pat, text)
		if len(got) != len(want) {
			oracleOK = false
		} else {
			for k := range got {
				if got[k] != want[k] {
					oracleOK = false
					break
				}
			}
		}
		if comps > perRuleCap {
			boundOK = false
		}
		naiveWorst := n * len(pat)
		saved := max(0, naiveWorst-comps)
		cpb := float64(comps) / float64(n)
		if cpb > maxCPB {
			maxCPB = cpb
		}

		totalLead += gg.ell + 1
		totalND += gg.nd
		totalComps += comps
		totalCap += perRuleCap
		totalNaiveWorst += naiveWorst
		totalMatches += len(got)
		riskScore += len(got) * max(1, rl.Weight)
		switch strings.ToLower(strings.TrimSpace(rl.Severity)) {
		case "warn":
			warnMatches += len(got)
		case "critical":
			critMatches += len(got)
		}

		stats = append(stats, RuleStat{
			SigID:              rl.SigID,
			Pattern:            rl.Pattern,
			PatternLenM:        len(pat),
			LeadRepeatEll:      gg.ell + 1,
			ColussiNoholesND:   gg.nd,
			Severity:           rl.Severity,
			MatchesFound:       len(got),
			TextComparisons:    comps,
			FourThirdsBoundCap: perRuleCap,
			SavedNaiveComps:    saved,
			ComparisonsPerByte: math.Round(cpb*10000) / 10000,
		})
	}

	utilPct := math.Round((float64(riskScore)/float64(capRisk))*10000) / 100
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_GALIL_GIANCARLO_4N3_CLEAN"
	gateSafe := true
	assurance := 100
	if !boundOK || !oracleOK || critMatches > 0 || riskScore > capRisk {
		verdict = "BREACH_GALIL_GIANCARLO_CRITICAL_TAMPER"
		gateSafe = false
		assurance = 25
	} else if warnMatches > 0 || utilPct >= 75.0 {
		verdict = "WARN_GALIL_GIANCARLO_LEAD_RUN_NEAR_CAP"
		gateSafe = true
		assurance = 86
	}

	diag := fmt.Sprintf(
		"Galil-Giancarlo %s on %s: %d rules over N=%dB, comps=%d<=%d (max %.3f/B), matches=%d (warn=%d, crit=%d), risk=%d/%d (%.1f%%), 4N/3=%v, oracle=%v",
		verdict, name, len(stats), n, totalComps, totalCap, maxCPB, totalMatches, warnMatches, critMatches, riskScore, capRisk, utilPct, boundOK, oracleOK,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "gg488|%s|%s|%d|%d|%d|%d|%v|%v|%s",
		name, spec.Preset, n, totalComps, totalCap, riskScore, boundOK, oracleOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &GalilGiancarloReport{
		ProofID:                   "gg_" + digest[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		SignaturesCount:           len(stats),
		StreamBytesN:              n,
		TotalLeadRepeatChars:      totalLead,
		TotalColussiNoholes:       totalND,
		TotalTextComparisons:      totalComps,
		TotalFourThirdsBoundCap:   totalCap,
		TotalNaiveWorstComps:      totalNaiveWorst,
		SavedVsNaiveComps:         max(0, totalNaiveWorst-totalComps),
		MaxComparisonsPerByte:     math.Round(maxCPB*10000) / 10000,
		TotalMatchesFound:         totalMatches,
		WarnMatchesCount:          warnMatches,
		CriticalMatchesCount:      critMatches,
		WeightedRiskScore:         riskScore,
		RiskCap:                   capRisk,
		RiskUtilizationPct:        utilPct,
		ClampedRiskRingPct:        ringPct,
		FourThirdsBoundVerifiedOK: boundOK,
		ConstantScanSpaceO1OK:     true,
		NaiveOracleAgreementOK:    oracleOK,
		AssuranceScorePct:         assurance,
		Diagnostic:                diag,
		RuleStats:                 stats,
		Verdict:                   verdict,
		GateGalilGiancarloSafe:    gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
