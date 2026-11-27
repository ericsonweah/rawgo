// Package zalgorithm implements Dan Gusfield's (1997, Algorithms on Strings,
// Trees, and Sequences, Section 1.4) linear-time O(N + M) Z-Box [L, R]
// prefix-substring scanner for observability motif localization.
package zalgorithm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// ZMotifRule defines one telemetry motif scanned via Gusfield's Z-algorithm.
type ZMotifRule struct {
	MotifID     string `json:"motif_id"`
	Pattern     string `json:"pattern"`
	Severity    string `json:"severity"` // "STEADY_MOTIF", "TANDEM_WARN", "CASCADE_BREACH"
	ScoreWeight int    `json:"score_weight"`
}

// ZAlgorithmSpec configures a Gusfield Z-Box [L, R] motif scan.
type ZAlgorithmSpec struct {
	ScannerName   string       `json:"scanner_name"`
	Preset        string       `json:"preset"`
	MotifScoreCap int          `json:"motif_score_cap"`
	Motifs        []ZMotifRule `json:"motifs"`
	Payload       string       `json:"payload"`
}

// ZMotifStat summarizes per-motif Z-box reuse and explicit comparison counts.
type ZMotifStat struct {
	MotifID            string  `json:"motif_id"`
	Pattern            string  `json:"pattern"`
	Severity           string  `json:"severity"`
	Occurrences        int     `json:"occurrences"`
	ZBoxReuses         int     `json:"z_box_reuses"`
	ExplicitComps      int     `json:"explicit_comps"`
	CompsPerConcatByte float64 `json:"comps_per_concat_byte"`
}

// ZAlgorithmReport summarizes a Gusfield Z-Box [L, R] linear-time telemetry scan.
type ZAlgorithmReport struct {
	ScanID                    string       `json:"scan_id"`
	ScannerName               string       `json:"scanner_name"`
	Preset                    string       `json:"preset"`
	MotifsCount               int          `json:"motifs_count"`
	PayloadBytesN             int          `json:"payload_bytes_n"`
	TotalZBoxReuses           int          `json:"total_z_box_reuses"`
	TotalExplicitComps        int          `json:"total_explicit_comps"`
	MaxCompsPerConcatByte     float64      `json:"max_comps_per_concat_byte"`
	TotalOccurrences          int          `json:"total_occurrences"`
	WarnMotifsFound           int          `json:"warn_motifs_found"`
	CriticalMotifsFound       int          `json:"critical_motifs_found"`
	WeightedMotifScore        int          `json:"weighted_motif_score"`
	MotifScoreCap             int          `json:"motif_score_cap"`
	ScoreUtilizationPct       float64      `json:"score_utilization_pct"`
	ClampedScoreRingPct       int          `json:"clamped_score_ring_pct"`
	ZArrayExactVerified       bool         `json:"z_array_exact_verified"`
	LinearTwoNCompsVerified   bool         `json:"linear_two_n_comps_verified"`
	NaiveMotifAgreementOK     bool         `json:"naive_motif_agreement_ok"`
	HealthScorePct            int          `json:"health_score_pct"`
	Diagnostic                string       `json:"diagnostic"`
	MotifStats                []ZMotifStat `json:"motif_stats"`
	Verdict                   string       `json:"verdict"`
	GateZAlgorithmSafe        bool         `json:"gate_z_algorithm_safe"`
	ProofDigestSHA256         string       `json:"proof_digest_sha256"`
}

// PresetZAlgorithmSpec returns one of three deterministic Gusfield Z-Box telemetry payloads.
func PresetZAlgorithmSpec(preset, scannerName string) ZAlgorithmSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "gusfield-zbox-motif-v61"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_gusfield_zbox_motif_clean"
	}

	motifs := []ZMotifRule{
		{MotifID: "zm-quorum-ok", Pattern: "zbox_hb_quorum", Severity: "STEADY_MOTIF", ScoreWeight: 4},
		{MotifID: "zm-wal-ready", Pattern: "zbox_wal_ready", Severity: "STEADY_MOTIF", ScoreWeight: 4},
		{MotifID: "zm-jitter-w", Pattern: "ababab_jitter", Severity: "TANDEM_WARN", ScoreWeight: 18},
		{MotifID: "zm-stall-w", Pattern: "aabaab_stall", Severity: "TANDEM_WARN", ScoreWeight: 18},
		{MotifID: "zm-splitbrain", Pattern: "zbox_splitbrain", Severity: "CASCADE_BREACH", ScoreWeight: 34},
		{MotifID: "zm-fence-err", Pattern: "zbox_fence_err", Severity: "CASCADE_BREACH", ScoreWeight: 34},
	}

	switch p {
	case "periodic_tandem_repeat_motif_near_cap_warn":
		// Tandem repeats ("abababab_jitter", "aabaabaab_stall") heavily exercise [L, R] Z-box reuse!
		return ZAlgorithmSpec{
			ScannerName:   name,
			Preset:        p,
			MotifScoreCap: 40,
			Motifs:        motifs,
			Payload:       "win=11 base=zbox_hb_quorum tandem1=abababab_jitter tandem2=aabaabaab_stall state=damped",
		}

	case "critical_zbox_cascade_burst_breach":
		return ZAlgorithmSpec{
			ScannerName:   name,
			Preset:        p,
			MotifScoreCap: 40,
			Motifs:        motifs,
			Payload:       "win=22 alert=zbox_splitbrain fence=zbox_fence_err tandem=ababab_jitter",
		}

	default:
		return ZAlgorithmSpec{
			ScannerName:   name,
			Preset:        "certified_gusfield_zbox_motif_clean",
			MotifScoreCap: 40,
			Motifs:        motifs,
			Payload:       "win=00 hb=zbox_hb_quorum wal=zbox_wal_ready echo=zbox_hb_quorum_steady",
		}
	}
}

func computeZBox(s string) ([]int, int, int, bool) {
	n := len(s)
	z := make([]int, n)
	l, r := 0, 0
	reuses := 0
	comps := 0

	for k := 1; k < n; k++ {
		if k <= r {
			rem := r - k + 1
			reuses++
			if z[k-l] < rem {
				z[k] = z[k-l]
				continue
			}
			z[k] = rem
		}
		for k+z[k] < n {
			comps++
			if s[z[k]] != s[k+z[k]] {
				break
			}
			z[k]++
		}
		if k+z[k]-1 > r {
			l = k
			r = k + z[k] - 1
		}
	}

	// Verify exact LCP definition at every position k >= 1
	exactOK := true
	for k := 1; k < n; k++ {
		lcp := 0
		for k+lcp < n && s[lcp] == s[k+lcp] {
			lcp++
		}
		if z[k] != lcp {
			exactOK = false
			break
		}
	}
	return z, reuses, comps, exactOK
}

// ScanZAlgorithm executes Gusfield's O(N+M) Z-Box motif scan across all rules.
func ScanZAlgorithm(spec ZAlgorithmSpec) (*ZAlgorithmReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("zalgorithm: scanner_name is required")
	}
	if len(spec.Motifs) < 1 {
		return nil, errors.New("zalgorithm: at least 1 motif is required")
	}
	if spec.MotifScoreCap < 1 {
		return nil, errors.New("zalgorithm: motif_score_cap must be >= 1")
	}
	if strings.ContainsRune(spec.Payload, '\x00') {
		return nil, errors.New("zalgorithm: payload must not contain NUL sentinel byte")
	}

	text := spec.Payload
	n := len(text)
	stats := make([]ZMotifStat, len(spec.Motifs))

	totalReuses := 0
	totalComps := 0
	maxCompRatio := 0.0
	totalOcc := 0
	warnCount := 0
	critCount := 0
	motifScore := 0
	zExactAll := true
	twoNAll := true

	var zKeys, naiveKeys []string

	for idx, mf := range spec.Motifs {
		pat := mf.Pattern
		m := len(pat)
		if m < 1 || strings.ContainsRune(pat, '\x00') {
			return nil, fmt.Errorf("zalgorithm: invalid pattern at index %d", idx)
		}

		concat := pat + "\x00" + text
		z, reuses, comps, exactOK := computeZBox(concat)
		if !exactOK {
			zExactAll = false
		}
		if comps > 2*len(concat) {
			twoNAll = false
		}
		ratio := float64(comps) / float64(len(concat))
		if ratio > maxCompRatio {
			maxCompRatio = ratio
		}

		occ := 0
		for tIdx := 0; tIdx+m <= n; tIdx++ {
			if z[m+1+tIdx] == m {
				occ++
				totalOcc++
				zKeys = append(zKeys, fmt.Sprintf("%s@%d", mf.MotifID, tIdx))
				if mf.Severity == "TANDEM_WARN" {
					warnCount++
				} else if mf.Severity == "CASCADE_BREACH" {
					critCount++
				}
				motifScore += mf.ScoreWeight
			}
			if text[tIdx:tIdx+m] == pat {
				naiveKeys = append(naiveKeys, fmt.Sprintf("%s@%d", mf.MotifID, tIdx))
			}
		}

		totalReuses += reuses
		totalComps += comps
		stats[idx] = ZMotifStat{
			MotifID:            mf.MotifID,
			Pattern:            pat,
			Severity:           mf.Severity,
			Occurrences:        occ,
			ZBoxReuses:         reuses,
			ExplicitComps:      comps,
			CompsPerConcatByte: math.Round(ratio*1000) / 1000,
		}
	}

	sort.Strings(zKeys)
	sort.Strings(naiveKeys)
	naiveOK := len(zKeys) == len(naiveKeys)
	if naiveOK {
		for i := range zKeys {
			if zKeys[i] != naiveKeys[i] {
				naiveOK = false
				break
			}
		}
	}

	utilPct := float64(motifScore) * 100.0 / float64(spec.MotifScoreCap)
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_GUSFIELD_ZBOX_LINEAR_CLEAN"
	gateSafe := true
	score := 100
	var diag string

	if critCount > 0 || !zExactAll || !twoNAll || !naiveOK || motifScore > spec.MotifScoreCap {
		verdict = "VIOLATED_ZBOX_ANOMALY_BURST_BREACH"
		gateSafe = false
		score = 22
		diag = fmt.Sprintf("Gusfield Z-Box cascade breach on %s: crit=%d, score=%d/%d, reuses=%d.",
			name, critCount, motifScore, spec.MotifScoreCap, totalReuses)
	} else if utilPct >= 82.0 || warnCount > 0 {
		verdict = "WARN_ZBOX_PERIODIC_MOTIF_NEAR_CAP"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Gusfield Z-Box tandem repeat warning on %s: score=%d/%d (%.1f%%), reuses=%d, max_comp/B=%.2f.",
			name, motifScore, spec.MotifScoreCap, utilPct, totalReuses, maxCompRatio)
	} else {
		diag = fmt.Sprintf("Certified Gusfield O(N+M) Z-Box scan on %s: %d hits, %d [L,R] reuses, max_comp/B=%.2f<=2.",
			name, totalOcc, totalReuses, maxCompRatio)
	}

	canon := fmt.Sprintf("zalgorithm|v1|%s|%s|%d|%d|%d|%d|%d|%d|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Motifs), n, totalReuses, totalComps,
		totalOcc, motifScore, zExactAll, twoNAll, naiveOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &ZAlgorithmReport{
		ScanID:                  "zal_" + digest[:12],
		ScannerName:             name,
		Preset:                  spec.Preset,
		MotifsCount:             len(spec.Motifs),
		PayloadBytesN:           n,
		TotalZBoxReuses:         totalReuses,
		TotalExplicitComps:      totalComps,
		MaxCompsPerConcatByte:   math.Round(maxCompRatio*1000) / 1000,
		TotalOccurrences:        totalOcc,
		WarnMotifsFound:         warnCount,
		CriticalMotifsFound:     critCount,
		WeightedMotifScore:      motifScore,
		MotifScoreCap:           spec.MotifScoreCap,
		ScoreUtilizationPct:     math.Round(utilPct*10) / 10,
		ClampedScoreRingPct:     clampedRingPct,
		ZArrayExactVerified:     zExactAll,
		LinearTwoNCompsVerified: twoNAll,
		NaiveMotifAgreementOK:   naiveOK,
		HealthScorePct:          score,
		Diagnostic:              diag,
		MotifStats:              stats,
		Verdict:                 verdict,
		GateZAlgorithmSafe:      gateSafe,
		ProofDigestSHA256:       digest,
	}, nil
}
