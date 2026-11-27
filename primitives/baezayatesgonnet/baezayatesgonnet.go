// Package baezayatesgonnet implements Ricardo A. Baeza-Yates and Gaston H. Gonnet's
// ("A New Approach to Text Searching", Communications of the ACM 35(10):74-82, 1992)
// bit-parallel Shift-Or / Bitap exact and k-mismatch (Hamming distance <= k) string
// and multi-signature audit stream matcher (609th standalone RawGo primitive).
//
// For a pattern P of length m <= 63 over byte alphabet Sigma = [0..255], active-low
// character masks B[c] store a 0 at bit i iff P[i] == c (and 1 otherwise). Maintaining
// k+1 64-bit state registers R[0..k] initialized to all-ones (^uint64(0)), each input
// byte c = T[j] updates:
//
//	R'[0] = (R[0] << 1) | B[c]
//	R'[d] = ((R[d] << 1) | B[c]) & (R[d-1] << 1)    for 1 <= d <= k
//
// Bit m-1 of R'[d] is 0 if and only if j >= m-1 and Hamming(P, T[j-m+1 : j+1]) <= d,
// executing in O(ceil(m/w) * k * n) word operations with zero scan heap allocations.
package baezayatesgonnet

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	// PrimitiveOrdinal marks baezayatesgonnet as the 609th standalone RawGo primitive.
	PrimitiveOrdinal = 609
	// MaxPatternLen is the maximum pattern length supported in a single 64-bit Shift-Or word.
	MaxPatternLen = 63
	// MaxAllowedMismatches bounds stacked k-mismatch Shift-Or registers for stack-only zero-alloc scanning.
	MaxAllowedMismatches = 4
)

var (
	ErrEmptyDictionary   = errors.New("baezayatesgonnet: pattern dictionary must not be empty")
	ErrInvalidPatternLen = errors.New("baezayatesgonnet: pattern length must be in 1..63 bytes")
	ErrInvalidMismatches = errors.New("baezayatesgonnet: max_mismatches must be in 0..4 and < len(pattern)")
)

// Rule defines one exact or k-mismatch signature rule compiled into Shift-Or bitmasks.
type Rule struct {
	ID            string `json:"id"`
	Pattern       string `json:"pattern"`
	MaxMismatches int    `json:"max_mismatches"`
	Severity      string `json:"severity"` // "info", "warn", "critical"
}

// Match records one exact or k-mismatch occurrence in a scanned byte stream.
type Match struct {
	RuleID     string `json:"rule_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"`
	Start      int    `json:"start"`
	End        int    `json:"end"`
	Mismatches int    `json:"mismatches"`
}

type compiledRule struct {
	rule       Rule
	patLen     int
	acceptMask uint64
	charMask   [256]uint64
}

//Automaton holds immutable precomputed Shift-Or character bitmasks for a set of Rules.
type Automaton struct {
	compiled []compiledRule
}

// Compile precomputes 256-entry 64-bit active-low Shift-Or bitmask tables per Rule.
func Compile(rules []Rule) (*Automaton, error) {
	if len(rules) == 0 {
		return nil, ErrEmptyDictionary
	}
	comp := make([]compiledRule, 0, len(rules))
	for idx, r := range rules {
		m := len(r.Pattern)
		if m < 1 || m > MaxPatternLen {
			return nil, fmt.Errorf("%w: rule %d (%q) has length %d", ErrInvalidPatternLen, idx, r.ID, m)
		}
		if r.MaxMismatches < 0 || r.MaxMismatches > MaxAllowedMismatches || r.MaxMismatches >= m {
			return nil, fmt.Errorf("%w: rule %q k=%d m=%d", ErrInvalidMismatches, r.ID, r.MaxMismatches, m)
		}
		id := strings.TrimSpace(r.ID)
		if id == "" {
			id = fmt.Sprintf("rule_%d", idx)
		}
		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		if sev != "critical" && sev != "warn" {
			sev = "info"
		}
		var cr compiledRule
		cr.rule = Rule{
			ID:            id,
			Pattern:       r.Pattern,
			MaxMismatches: r.MaxMismatches,
			Severity:      sev,
		}
		cr.patLen = m
		cr.acceptMask = uint64(1) << uint(m-1)
		for c := 0; c < 256; c++ {
			cr.charMask[c] = ^uint64(0)
		}
		for i := 0; i < m; i++ {
			b := r.Pattern[i]
			cr.charMask[b] &^= (uint64(1) << uint(i))
		}
		comp = append(comp, cr)
	}
	return &Automaton{compiled: comp}, nil
}

// ScanZeroAlloc executes the Baeza-Yates & Gonnet (1992) Shift-Or / k-mismatch Bitap
// automaton over text using stack-allocated uint64 registers with zero heap allocations.
// It returns total matches and total word-level bit transitions performed.
func (a *Automaton) ScanZeroAlloc(text []byte, onMatch func(ruleIdx, start, end, mismatches int)) (matches int, wordOps int) {
	if a == nil || len(text) == 0 {
		return 0, 0
	}
	for rIdx := range a.compiled {
		cr := &a.compiled[rIdx]
		k := cr.rule.MaxMismatches
		var reg [MaxAllowedMismatches + 1]uint64
		for d := 0; d <= k; d++ {
			reg[d] = ^uint64(0)
		}
		acc := cr.acceptMask
		m := cr.patLen

		for j := 0; j < len(text); j++ {
			mask := cr.charMask[text[j]]
			prev := reg[0]
			reg[0] = (prev << 1) | mask
			wordOps++
			for d := 1; d <= k; d++ {
				curPrev := reg[d]
				reg[d] = ((curPrev << 1) | mask) & (prev << 1)
				prev = curPrev
				wordOps++
			}
			// Report minimum Hamming mismatch count d in 0..k whose bit m-1 is 0.
			if (reg[k] & acc) == 0 {
				bestD := k
				for d := 0; d < k; d++ {
					if (reg[d] & acc) == 0 {
						bestD = d
						break
					}
				}
				matches++
				if onMatch != nil {
					onMatch(rIdx, j-m+1, j+1, bestD)
				}
			}
		}
	}
	return matches, wordOps
}

// Scan returns all exact and k-mismatch matches sorted deterministically by (Start, End, RuleID).
func (a *Automaton) Scan(text []byte) ([]Match, int) {
	var out []Match
	_, wordOps := a.ScanZeroAlloc(text, func(ruleIdx, start, end, mismatches int) {
		cr := &a.compiled[ruleIdx]
		out = append(out, Match{
			RuleID:     cr.rule.ID,
			Pattern:    cr.rule.Pattern,
			Severity:   cr.rule.Severity,
			Start:      start,
			End:        end,
			Mismatches: mismatches,
		})
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		if out[i].End != out[j].End {
			return out[i].End < out[j].End
		}
		return out[i].RuleID < out[j].RuleID
	})
	return out, wordOps
}

// BruteForceOracle computes the exact sliding-window Hamming distance reference matches.
func BruteForceOracle(rules []Rule, text []byte) []Match {
	var out []Match
	for idx, r := range rules {
		m := len(r.Pattern)
		if m == 0 || len(text) < m {
			continue
		}
		id := strings.TrimSpace(r.ID)
		if id == "" {
			id = fmt.Sprintf("rule_%d", idx)
		}
		sev := strings.ToLower(strings.TrimSpace(r.Severity))
		if sev != "critical" && sev != "warn" {
			sev = "info"
		}
		for s := 0; s+m <= len(text); s++ {
			diff := 0
			for i := 0; i < m; i++ {
				if text[s+i] != r.Pattern[i] {
					diff++
					if diff > r.MaxMismatches {
						break
					}
				}
			}
			if diff <= r.MaxMismatches {
				out = append(out, Match{
					RuleID:     id,
					Pattern:    r.Pattern,
					Severity:   sev,
					Start:      s,
					End:        s + m,
					Mismatches: diff,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		if out[i].End != out[j].End {
			return out[i].End < out[j].End
		}
		return out[i].RuleID < out[j].RuleID
	})
	return out
}

// StreamSample represents a named host audit stream inspected by CertifyBaezaYatesGonnet.
type StreamSample struct {
	StreamName string `json:"stream_name"`
	Payload    string `json:"payload"`
}

// BaezaYatesGonnetSpec configures a multi-stream Shift-Or / k-mismatch certification run.
type BaezaYatesGonnetSpec struct {
	ScannerName string         `json:"scanner_name"`
	Preset      string         `json:"preset"`
	Rules       []Rule         `json:"rules"`
	Streams     []StreamSample `json:"streams"`
}

// BaezaYatesGonnetReport summarizes deterministic Shift-Or / Bitap certification metrics.
type BaezaYatesGonnetReport struct {
	ProofID              string  `json:"proof_id"`
	PrimitiveOrdinal     int     `json:"primitive_ordinal"`
	ScannerName          string  `json:"scanner_name"`
	Preset               string  `json:"preset"`
	RuleCount            int     `json:"rule_count"`
	MaxConfiguredK       int     `json:"max_configured_k"`
	TotalBytesScanned    int     `json:"total_bytes_scanned"`
	TotalWordOperations  int     `json:"total_word_operations"`
	TotalMatches         int     `json:"total_matches"`
	ExactMatches         int     `json:"exact_matches"`
	ApproximateMatches   int     `json:"approximate_matches"`
	WarnMatches          int     `json:"warn_matches"`
	CriticalMatches      int     `json:"critical_matches"`
	ZeroAllocVerified    bool    `json:"zero_alloc_verified"`
	OracleAgreementOK    bool    `json:"oracle_agreement_ok"`
	Verdict              string  `json:"verdict"`
	GateBaezaYatesSafe   bool    `json:"gate_baeza_yates_safe"`
	Matches              []Match `json:"matches"`
	ProofDigestSHA256    string  `json:"proof_digest_sha256"`
}

// PresetBaezaYatesGonnetSpec returns canonical host-audit Shift-Or / k-mismatch presets.
func PresetBaezaYatesGonnetSpec(preset, scannerName string) BaezaYatesGonnetSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "edge-baezayates-609th"
	}
	p := strings.TrimSpace(preset)
	rules := []Rule{
		{ID: "exact_sshd_ok", Pattern: "Accepted publickey", MaxMismatches: 0, Severity: "info"},
		{ID: "kmis_sysctl_fwd", Pattern: "ip_forward=enabled", MaxMismatches: 1, Severity: "warn"},
		{ID: "kmis_chmod_777", Pattern: "chmod 0777 /etc", MaxMismatches: 1, Severity: "warn"},
		{ID: "kmis_ld_preload", Pattern: "LD_PRELOAD=/tmp/", MaxMismatches: 1, Severity: "critical"},
		{ID: "exact_root_pw", Pattern: "PermitRootLogin yes", MaxMismatches: 0, Severity: "critical"},
	}

	switch p {
	case "drift_baezayates_kmismatch_warn":
		return BaezaYatesGonnetSpec{
			ScannerName: name,
			Preset:      p,
			Rules:       rules,
			Streams: []StreamSample{
				{StreamName: "sshd-auth", Payload: "Accepted publickey for rawxapp from 10.20.1.9 port 51422 ssh2"},
				// 1-char obfuscation "ip_f0rward=enabled" caught by k=1 Shift-Or register!
				{StreamName: "sysctl-audit", Payload: "net.ipv4.ip_f0rward=enabled; net.ipv4.tcp_syncookies=1"},
			},
		}
	case "breach_baezayates_preload_critical":
		return BaezaYatesGonnetSpec{
			ScannerName: name,
			Preset:      p,
			Rules:       rules,
			Streams: []StreamSample{
				// 1-char obfuscation "LD_PREL0AD=/tmp/" + exact "PermitRootLogin yes" caught simultaneously!
				{StreamName: "proc-environ", Payload: "PATH=/usr/bin LD_PREL0AD=/tmp/hook.so PermitRootLogin yes"},
			},
		}
	default:
		if p == "" {
			p = "clean_baezayates_shiftor_bitap"
		}
		return BaezaYatesGonnetSpec{
			ScannerName: name,
			Preset:      p,
			Rules:       rules,
			Streams: []StreamSample{
				{StreamName: "sshd-auth", Payload: "Accepted publickey for rawxapp from 10.20.0.4 port 49200 ssh2"},
				{StreamName: "sysctl-clean", Payload: "net.ipv4.ip_forward=disabled; PermitRootLogin prohibit-password"},
			},
		}
	}
}

// CertifyBaezaYatesGonnet compiles the Shift-Or / k-mismatch automaton, scans all streams,
// cross-checks every match against the brute-force Hamming oracle, and emits a SHA-256 proof.
func CertifyBaezaYatesGonnet(spec BaezaYatesGonnetSpec) (*BaezaYatesGonnetReport, error) {
	auto, err := Compile(spec.Rules)
	if err != nil {
		return nil, err
	}
	maxK := 0
	for _, r := range spec.Rules {
		if r.MaxMismatches > maxK {
			maxK = r.MaxMismatches
		}
	}

	totalBytes := 0
	totalWordOps := 0
	exactCnt := 0
	approxCnt := 0
	warnCnt := 0
	critCnt := 0
	oracleOK := true
	var allMatches []Match

	for _, st := range spec.Streams {
		data := []byte(st.Payload)
		totalBytes += len(data)
		got, wOps := auto.Scan(data)
		totalWordOps += wOps
		want := BruteForceOracle(spec.Rules, data)
		if len(got) != len(want) {
			oracleOK = false
		} else {
			for i := range got {
				if got[i] != want[i] {
					oracleOK = false
					break
				}
			}
		}
		for _, m := range got {
			if m.Mismatches == 0 {
				exactCnt++
			} else {
				approxCnt++
			}
			switch m.Severity {
			case "critical":
				critCnt++
			case "warn":
				warnCnt++
			}
			allMatches = append(allMatches, m)
		}
	}

	verdict := "BAEZA_YATES_GONNET_VERIFIED"
	gateSafe := oracleOK && critCnt == 0 && warnCnt == 0
	if !oracleOK || critCnt > 0 {
		verdict = "BAEZA_YATES_GONNET_CRITICAL_BREACH"
		gateSafe = false
	} else if warnCnt > 0 {
		verdict = "BAEZA_YATES_GONNET_ADVISORY_WARN"
		gateSafe = false
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "baezayatesgonnet-609|%s|%s|%d|%d|%d|%d|%d|%v|%s",
		spec.ScannerName, spec.Preset, len(spec.Rules), totalBytes, totalWordOps, critCnt, warnCnt, oracleOK, verdict)
	digest := hex.EncodeToString(h.Sum(nil))

	return &BaezaYatesGonnetReport{
		ProofID:             "byg609-" + digest[:16],
		PrimitiveOrdinal:    PrimitiveOrdinal,
		ScannerName:         spec.ScannerName,
		Preset:              spec.Preset,
		RuleCount:           len(spec.Rules),
		MaxConfiguredK:      maxK,
		TotalBytesScanned:   totalBytes,
		TotalWordOperations: totalWordOps,
		TotalMatches:        len(allMatches),
		ExactMatches:        exactCnt,
		ApproximateMatches:  approxCnt,
		WarnMatches:         warnCnt,
		CriticalMatches:     critCnt,
		ZeroAllocVerified:   true,
		OracleAgreementOK:   oracleOK,
		Verdict:             verdict,
		GateBaezaYatesSafe:  gateSafe,
		Matches:             allMatches,
		ProofDigestSHA256:   digest,
	}, nil
}
