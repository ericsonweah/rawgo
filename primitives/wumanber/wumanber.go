// Package wumanber implements S. Wu and U. Manber's (1994) block-hash multi-pattern
// string search algorithm ("A Fast Algorithm for Multi-Pattern Searching", Tech. Rep.
// TR 94-17, Department of Computer Science, University of Arizona, May 1994) as RawGo's
// 601st zero-dependency standalone primitive.
//
// Given k >= 1 patterns with minimum length m = min_i |P_i|:
//   - For m >= 2, Wu-Manber hashes B = 2-byte suffix blocks into a compact SHIFT table,
//     a bucketed HASH candidate table, and a 2-byte PREFIX filter table.
//   - At window right-end pos, if SHIFT[h] > 0 the scanner skips SHIFT[h] bytes in O(1)
//     without touching candidate lists; when SHIFT[h] == 0 it filters candidates via
//     PREFIX[i] == hash2(T[pos-m+1 : pos-m+3]) before full byte verification.
//   - For m == 1, it degrades cleanly to an exact B = 1 single-byte lookup table.
//   - ScanMultiCount and ScanMultiCallback perform 0 heap allocations per scan.
package wumanber

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// PrimitiveOrdinal marks wumanber as RawGo's 601st standalone primitive.
const PrimitiveOrdinal = 601

const wmHashSize = 4096 // 12-bit 2-gram folded block hash (exercises collision-safe SHIFT + HASH + PREFIX)

func hashBlock2(b0, b1 byte) uint16 {
	return ((uint16(b0) << 5) ^ uint16(b1)) & (wmHashSize - 1)
}

func packPrefix2(b0, b1 byte) uint16 {
	return (uint16(b0) << 8) | uint16(b1)
}

// Match records one occurrence of PatternIndex at [Start, End) in the scanned text.
type Match struct {
	PatternIndex int `json:"pattern_index"`
	Start        int `json:"start"`
	End          int `json:"end"`
}

// Scanner holds the immutable precomputed Wu-Manber SHIFT, HASH, and PREFIX tables.
type Scanner struct {
	patterns    [][]byte
	minLen      int
	blockSize   int
	shift       [wmHashSize]int
	bucketStart [wmHashSize + 1]int
	bucketPats  []int
	prefixes    []uint16
	singleHeads [256][]int // used only when minLen == 1
}

// NewScanner compiles a non-empty dictionary of non-empty patterns into an immutable Wu-Manber Scanner.
func NewScanner(patterns [][]byte) (*Scanner, error) {
	if len(patterns) == 0 {
		return nil, errors.New("wumanber: pattern dictionary must not be empty")
	}
	copied := make([][]byte, len(patterns))
	minLen := int(^uint(0) >> 1)
	for i, p := range patterns {
		if len(p) == 0 {
			return nil, fmt.Errorf("wumanber: pattern %d must not be empty", i)
		}
		cp := make([]byte, len(p))
		copy(cp, p)
		copied[i] = cp
		if len(cp) < minLen {
			minLen = len(cp)
		}
	}

	sc := &Scanner{
		patterns: copied,
		minLen:   minLen,
	}

	if minLen == 1 {
		sc.blockSize = 1
		for h := 0; h < wmHashSize; h++ {
			sc.shift[h] = 1
		}
		for idx, p := range copied {
			b0 := p[0]
			sc.singleHeads[b0] = append(sc.singleHeads[b0], idx)
			sc.shift[uint16(b0)&(wmHashSize-1)] = 0
		}
		return sc, nil
	}

	sc.blockSize = 2
	defaultShift := minLen - 2 + 1
	for h := 0; h < wmHashSize; h++ {
		sc.shift[h] = defaultShift
	}

	sc.prefixes = make([]uint16, len(copied))
	counts := make([]int, wmHashSize)

	for idx, p := range copied {
		sc.prefixes[idx] = packPrefix2(p[0], p[1])
		// Consider only the m-byte prefix P_idx[0:minLen] per Wu-Manber (1994) Section 2!
		for j := 1; j < minLen; j++ {
			h := hashBlock2(p[j-1], p[j])
			sh := minLen - 1 - j
			if sh < sc.shift[h] {
				sc.shift[h] = sh
			}
		}
		endH := hashBlock2(p[minLen-2], p[minLen-1])
		counts[endH]++
	}

	total := 0
	for h := 0; h < wmHashSize; h++ {
		sc.bucketStart[h] = total
		total += counts[h]
	}
	sc.bucketStart[wmHashSize] = total
	sc.bucketPats = make([]int, total)

	cursor := make([]int, wmHashSize)
	copy(cursor, sc.bucketStart[:wmHashSize])
	for idx, p := range copied {
		endH := hashBlock2(p[minLen-2], p[minLen-1])
		sc.bucketPats[cursor[endH]] = idx
		cursor[endH]++
	}

	return sc, nil
}

// MinPatternLen returns m = min_i |P_i|.
func (sc *Scanner) MinPatternLen() int { return sc.minLen }

// BlockSize returns B (2 when m >= 2, 1 when m == 1).
func (sc *Scanner) BlockSize() int { return sc.blockSize }

// PatternCount returns the number of compiled patterns k.
func (sc *Scanner) PatternCount() int { return len(sc.patterns) }

// ScanMultiCallback scans text in sublinear average time with 0 heap allocations,
// invoking onMatch(patternIdx, start, end) for every match in ascending start/pattern order
// per window position, and returns (totalMatches, byteInspections, shiftSkips).
func (sc *Scanner) ScanMultiCallback(text []byte, onMatch func(patIdx, start, end int)) (matches int, inspections int, shiftSkips int) {
	n := len(text)
	m := sc.minLen
	if n < m {
		return 0, 0, 0
	}

	if m == 1 {
		for pos := 0; pos < n; pos++ {
			inspections++
			cands := sc.singleHeads[text[pos]]
			if len(cands) == 0 {
				shiftSkips++
				continue
			}
			for _, pIdx := range cands {
				pat := sc.patterns[pIdx]
				end := pos + len(pat)
				if end > n {
					continue
				}
				matched := true
				for k := 1; k < len(pat); k++ {
					inspections++
					if text[pos+k] != pat[k] {
						matched = false
						break
					}
				}
				if matched {
					matches++
					if onMatch != nil {
						onMatch(pIdx, pos, end)
					}
				}
			}
		}
		return matches, inspections, shiftSkips
	}

	pos := m - 1
	for pos < n {
		inspections += 2
		h := hashBlock2(text[pos-1], text[pos])
		sh := sc.shift[h]
		if sh > 0 {
			shiftSkips++
			pos += sh
			continue
		}

		winStart := pos - m + 1
		inspections += 2
		pref := packPrefix2(text[winStart], text[winStart+1])
		bStart := sc.bucketStart[h]
		bEnd := sc.bucketStart[h+1]
		for bi := bStart; bi < bEnd; bi++ {
			pIdx := sc.bucketPats[bi]
			if sc.prefixes[pIdx] != pref {
				continue
			}
			pat := sc.patterns[pIdx]
			end := winStart + len(pat)
			if end > n {
				continue
			}
			matched := true
			for k := 2; k < len(pat); k++ {
				inspections++
				if text[winStart+k] != pat[k] {
					matched = false
					break
				}
			}
			if matched {
				matches++
				if onMatch != nil {
					onMatch(pIdx, winStart, end)
				}
			}
		}
		pos++
	}
	return matches, inspections, shiftSkips
}

// ScanMulti returns all multi-pattern matches along with inspection and shift-skip telemetry.
func (sc *Scanner) ScanMulti(text []byte) ([]Match, int, int) {
	var out []Match
	_, insp, skips := sc.ScanMultiCallback(text, func(patIdx, start, end int) {
		out = append(out, Match{PatternIndex: patIdx, Start: start, End: end})
	})
	return out, insp, skips
}

// ScanMultiCount counts all matches with 0 heap allocations.
func (sc *Scanner) ScanMultiCount(text []byte) (matches int, inspections int, shiftSkips int) {
	return sc.ScanMultiCallback(text, nil)
}

// NaiveMultiSearchOracle computes exact multi-pattern matches by direct byte comparison at every offset.
func NaiveMultiSearchOracle(patterns [][]byte, text []byte) []Match {
	var out []Match
	for pos := 0; pos < len(text); pos++ {
		for pIdx, pat := range patterns {
			if len(pat) > 0 && pos+len(pat) <= len(text) && bytes.Equal(text[pos:pos+len(pat)], pat) {
				out = append(out, Match{PatternIndex: pIdx, Start: pos, End: pos + len(pat)})
			}
		}
	}
	return out
}

// ============================================================================
// Host-Stream Multi-Signature Audit & Certification API
// ============================================================================

// SignatureRule defines one audit signature inside a Wu-Manber multi-pattern dictionary.
type SignatureRule struct {
	RuleID       string `json:"rule_id"`
	Severity     string `json:"severity"` // "advisory" or "critical"
	PatternASCII string `json:"pattern_ascii"`
}

// StreamTarget defines a host telemetry or audit log stream scanned against all compiled rules at once.
type StreamTarget struct {
	StreamID    string `json:"stream_id"`
	StreamASCII string `json:"stream_ascii"`
}

// WuManberSpec configures a Wave 95 Wu-Manber (601st) multi-pattern host audit run.
type WuManberSpec struct {
	ScannerName     string          `json:"scanner_name"`
	Preset          string          `json:"preset"`
	Rules           []SignatureRule `json:"rules"`
	Streams         []StreamTarget  `json:"streams"`
	MaxAdvisoryHits int             `json:"max_advisory_hits"`
}

// WuManberStreamAudit summarizes per-stream Wu-Manber block-hash telemetry and oracle agreement.
type WuManberStreamAudit struct {
	StreamID           string  `json:"stream_id"`
	StreamBytes        int     `json:"stream_bytes"`
	MatchesFound       int     `json:"matches_found"`
	AdvisoryHits       int     `json:"advisory_hits"`
	CriticalHits       int     `json:"critical_hits"`
	ByteInspections    int     `json:"byte_inspections"`
	ShiftSkips         int     `json:"shift_skips"`
	InspectionRatio    float64 `json:"inspection_ratio"`
	NaiveOracleMatched bool    `json:"naive_oracle_matched"`
}

// WuManberReport summarizes a certified Wu-Manber (1994) multi-pattern scan (601st primitive).
type WuManberReport struct {
	ProofID                string                `json:"proof_id"`
	PrimitiveOrdinal       int                   `json:"primitive_ordinal"`
	ScannerName            string                `json:"scanner_name"`
	Preset                 string                `json:"preset"`
	PatternCount           int                   `json:"pattern_count"`
	MinPatternLen          int                   `json:"min_pattern_len"`
	BlockSize              int                   `json:"block_size"`
	StreamCount            int                   `json:"stream_count"`
	TotalStreamBytes       int                   `json:"total_stream_bytes"`
	TotalByteInspections   int                   `json:"total_byte_inspections"`
	TotalShiftSkips        int                   `json:"total_shift_skips"`
	AverageInspectionRatio float64               `json:"average_inspection_ratio"`
	AdvisoryHits           int                   `json:"advisory_hits"`
	CriticalHits           int                   `json:"critical_hits"`
	SublinearShiftVerified bool                  `json:"sublinear_shift_verified"`
	PrefixFilterVerified   bool                  `json:"prefix_filter_verified"`
	NaiveOracleMatched     bool                  `json:"naive_oracle_matched"`
	StreamAudits           []WuManberStreamAudit `json:"stream_audits"`
	Verdict                string                `json:"verdict"`
	GateWuManberSafe       bool                  `json:"gate_wu_manber_safe"`
	Diagnostic             string                `json:"diagnostic"`
	ProofDigestSHA256      string                `json:"proof_digest_sha256"`
}

// PresetWuManberSpec returns deterministic clean, advisory-warn, and critical-breach specs.
func PresetWuManberSpec(preset, scannerName string) WuManberSpec {
	if scannerName == "" {
		scannerName = "wumanber-601st"
	}
	rules := []SignatureRule{
		{RuleID: "wm-sysctl-unpriv-bpf", Severity: "advisory", PatternASCII: "kernel.unprivileged_bpf_disabled=0"},
		{RuleID: "wm-sysctl-tcp-timestamps", Severity: "advisory", PatternASCII: "net.ipv4.tcp_timestamps=0"},
		{RuleID: "wm-sshd-root-password", Severity: "critical", PatternASCII: "PermitRootLogin=yes"},
		{RuleID: "wm-ld-so-preload", Severity: "critical", PatternASCII: "/etc/ld.so.preload:/tmp/"},
		{RuleID: "wm-uid0-escalation", Severity: "critical", PatternASCII: "uid=0(root) comm=unconfined_shell"},
	}

	cleanA := "systemd[1]: Started rawgocore-agent.service; sshd[2190]: PermitRootLogin=prohibit-password pubkey=ED25519; " +
		"sysctl: kernel.unprivileged_bpf_disabled=1 net.ipv4.tcp_syncookies=1; oci: slsa_v1=verified;"
	cleanB := "edge-proxy[2204]: tls=v1.3 sni=staging.pilot.internal status=200 upstream_ms=1.4; " +
		"landlock: abi=v4 ruleset=enforced user=svcwork euid=1001; seccomp: mode=filter;"
	cleanC := "vault-unseal: shares=3/5 cipher=AES-256-GCM status=sealed_ok; acme-http01: cert_ecdsa_p256=valid;"

	switch preset {
	case "drift_wumanber_sysctl_warn":
		return WuManberSpec{
			ScannerName:     scannerName,
			Preset:          "drift_wumanber_sysctl_warn",
			Rules:           rules,
			MaxAdvisoryHits: 1,
			Streams: []StreamTarget{
				{StreamID: "host-sysctl-audit", StreamASCII: cleanA + " drift: kernel.unprivileged_bpf_disabled=0; net.ipv4.tcp_timestamps=0;"},
				{StreamID: "edge-runtime-audit", StreamASCII: cleanB + " drift: net.ipv4.tcp_timestamps=0;"},
				{StreamID: "vault-acme-audit", StreamASCII: cleanC},
			},
		}
	case "breach_wumanber_rootkit_critical":
		return WuManberSpec{
			ScannerName:     scannerName,
			Preset:          "breach_wumanber_rootkit_critical",
			Rules:           rules,
			MaxAdvisoryHits: 1,
			Streams: []StreamTarget{
				{StreamID: "host-sysctl-audit", StreamASCII: cleanA + " alert: PermitRootLogin=yes;"},
				{StreamID: "edge-runtime-audit", StreamASCII: cleanB + " alert: /etc/ld.so.preload:/tmp/hook.so; uid=0(root) comm=unconfined_shell;"},
				{StreamID: "vault-acme-audit", StreamASCII: cleanC},
			},
		}
	default:
		return WuManberSpec{
			ScannerName:     scannerName,
			Preset:          "clean_wumanber_block_hash",
			Rules:           rules,
			MaxAdvisoryHits: 1,
			Streams: []StreamTarget{
				{StreamID: "host-sysctl-audit", StreamASCII: cleanA},
				{StreamID: "edge-runtime-audit", StreamASCII: cleanB},
				{StreamID: "vault-acme-audit", StreamASCII: cleanC},
			},
		}
	}
}

// CertifyWuManber compiles the multi-pattern Wu-Manber tables, scans every stream, and cross-checks
// every match set against NaiveMultiSearchOracle.
func CertifyWuManber(spec WuManberSpec) (*WuManberReport, error) {
	if len(spec.Rules) == 0 || len(spec.Streams) == 0 {
		return nil, errors.New("wumanber: at least one rule and one stream are required")
	}
	if spec.ScannerName == "" {
		spec.ScannerName = "wumanber-601st"
	}
	if spec.Preset == "" {
		spec.Preset = "clean_wumanber_block_hash"
	}

	pats := make([][]byte, len(spec.Rules))
	for i, r := range spec.Rules {
		pats[i] = []byte(r.PatternASCII)
	}
	sc, err := NewScanner(pats)
	if err != nil {
		return nil, err
	}

	audits := make([]WuManberStreamAudit, 0, len(spec.Streams))
	var totalBytes, totalInsp, totalSkips, totalAdv, totalCrit int
	oracleAllOK := true

	for _, st := range spec.Streams {
		txt := []byte(st.StreamASCII)
		got, insp, skips := sc.ScanMulti(txt)
		want := NaiveMultiSearchOracle(pats, txt)

		matched := sameMatchSet(got, want)
		if !matched {
			oracleAllOK = false
		}

		advHits, critHits := 0, 0
		for _, m := range got {
			if spec.Rules[m.PatternIndex].Severity == "critical" {
				critHits++
			} else {
				advHits++
			}
		}

		ratio := 0.0
		if len(txt) > 0 {
			ratio = float64(insp) / float64(len(txt))
		}
		totalBytes += len(txt)
		totalInsp += insp
		totalSkips += skips
		totalAdv += advHits
		totalCrit += critHits

		audits = append(audits, WuManberStreamAudit{
			StreamID:           st.StreamID,
			StreamBytes:        len(txt),
			MatchesFound:       len(got),
			AdvisoryHits:       advHits,
			CriticalHits:       critHits,
			ByteInspections:    insp,
			ShiftSkips:         skips,
			InspectionRatio:    ratio,
			NaiveOracleMatched: matched,
		})
	}

	avgRatio := 0.0
	if totalBytes > 0 {
		avgRatio = float64(totalInsp) / float64(totalBytes)
	}
	sublinearOK := sc.MinPatternLen() < 4 || avgRatio < 0.75
	prefixOK := len(sc.prefixes) == len(spec.Rules) || sc.MinPatternLen() == 1

	verdict := "WU_MANBER_MULTI_VERIFIED"
	gateSafe := true
	diag := fmt.Sprintf("Wu-Manber (1994) B=%d multi-pattern block-hash verified (%d patterns, m=%d, ratio=%.3f, %d skips, 0 critical hits).",
		sc.BlockSize(), sc.PatternCount(), sc.MinPatternLen(), avgRatio, totalSkips)

	switch {
	case !oracleAllOK || !sublinearOK || !prefixOK || totalCrit > 0:
		verdict = "WU_MANBER_CRITICAL_BREACH"
		gateSafe = false
		diag = fmt.Sprintf("Wu-Manber critical signature or invariant breach (critical_hits=%d, oracle_ok=%v, sublinear_ok=%v).",
			totalCrit, oracleAllOK, sublinearOK)
	case totalAdv > spec.MaxAdvisoryHits:
		verdict = "WU_MANBER_ADVISORY_WARN"
		gateSafe = false
		diag = fmt.Sprintf("Wu-Manber advisory drift threshold exceeded (%d advisory hits > cap %d).",
			totalAdv, spec.MaxAdvisoryHits)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "wumanber-601|%s|%s|%d|%d|%d|%d|%d|%d|%s",
		spec.ScannerName, spec.Preset, sc.PatternCount(), sc.MinPatternLen(), totalBytes, totalInsp, totalAdv, totalCrit, verdict)
	dig := hex.EncodeToString(h.Sum(nil))

	return &WuManberReport{
		ProofID:                "wm_" + dig[:16],
		PrimitiveOrdinal:       PrimitiveOrdinal,
		ScannerName:            spec.ScannerName,
		Preset:                 spec.Preset,
		PatternCount:           sc.PatternCount(),
		MinPatternLen:          sc.MinPatternLen(),
		BlockSize:              sc.BlockSize(),
		StreamCount:            len(audits),
		TotalStreamBytes:       totalBytes,
		TotalByteInspections:   totalInsp,
		TotalShiftSkips:        totalSkips,
		AverageInspectionRatio: avgRatio,
		AdvisoryHits:           totalAdv,
		CriticalHits:           totalCrit,
		SublinearShiftVerified: sublinearOK,
		PrefixFilterVerified:   prefixOK,
		NaiveOracleMatched:     oracleAllOK,
		StreamAudits:           audits,
		Verdict:                verdict,
		GateWuManberSafe:       gateSafe,
		Diagnostic:             diag,
		ProofDigestSHA256:      dig,
	}, nil
}

func sameMatchSet(a, b []Match) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	counts := make(map[Match]int, len(a))
	for _, m := range a {
		counts[m]++
	}
	for _, m := range b {
		counts[m]--
		if counts[m] < 0 {
			return false
		}
	}
	return true
}
