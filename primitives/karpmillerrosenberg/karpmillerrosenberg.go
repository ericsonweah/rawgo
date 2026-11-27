// Package karpmillerrosenberg implements Richard M. Karp, Raymond E. Miller, and
// Arnold L. Rosenberg's (1972, Proc. 4th ACM STOC pp. 125-136, "Rapid Identification
// of Repeated Patterns in Strings, Trees and Arrays") O(N log N) prefix-doubling
// equivalence-naming repeated-motif detector as RawGo's 527th standalone zero-dependency primitive.
//
// KMR builds canonical integer equivalence-class ranks rank[k][i] for power-of-two lengths 2^k
// via deterministic pair renumbering (rank[k-1][i], rank[k-1][i + 2^{k-1}]), and tests equality
// of arbitrary length-L substrings in O(1) via overlapping 2^floor(log2 L) block pairs.
package karpmillerrosenberg

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/karpmillerrosenberg.
const PrimitiveOrdinal = 527

// TraceSpanStream defines a multi-span trace string inspected for repeated livelock motifs.
type TraceSpanStream struct {
	StreamID        string `json:"stream_id"`
	TraceText       string `json:"trace_text"`
	Severity        string `json:"severity"` // "benign", "warn", "critical"
	RepeatThreshold int    `json:"repeat_threshold"`
	Weight          int    `json:"weight"`
}

// KarpMillerRosenbergSpec configures a KMR (1972) repeated-motif observability scan.
type KarpMillerRosenbergSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	Streams         []TraceSpanStream `json:"streams"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
}

// KMRIndex holds all power-of-two equivalence-class levels rank[k][0..N-2^k].
type KMRIndex struct {
	Text   string
	N      int
	Levels [][]int // Levels[k] has length N - (1<<k) + 1
}

// StreamAudit records per-stream KMR doubling levels, longest repeated motif, and oracle checks.
type StreamAudit struct {
	StreamID               string `json:"stream_id"`
	LengthN                int    `json:"length_n"`
	Severity               string `json:"severity"`
	DoublingLevelsCount    int    `json:"doubling_levels_count"`
	MaxRepeatedMotifLen    int    `json:"max_repeated_motif_len"`
	MaxRepeatedMotifSample string `json:"max_repeated_motif_sample"`
	MaxMotifOccurrences    int    `json:"max_motif_occurrences"`
	DistinctCharClasses    int    `json:"distinct_char_classes"`
	LivelockMotifTriggered bool   `json:"livelock_motif_triggered"`
	EquivalenceBijectionOK bool   `json:"equivalence_bijection_ok"`
	BruteForceOracleOK     bool   `json:"brute_force_oracle_ok"`
}

// KarpMillerRosenbergReport summarizes a KMR (1972) repeated-motif trace audit.
type KarpMillerRosenbergReport struct {
	ScanID                      string        `json:"scan_id"`
	PrimitiveOrdinal            int           `json:"primitive_ordinal"`
	ScannerName                 string        `json:"scanner_name"`
	Preset                      string        `json:"preset"`
	StreamsCount                int           `json:"streams_count"`
	TotalTraceBytesN            int           `json:"total_trace_bytes_n"`
	TotalDoublingLevelsBuilt    int           `json:"total_doubling_levels_built"`
	MaxRepeatedMotifObservedLen int           `json:"max_repeated_motif_observed_len"`
	TriggeredMotifsCount        int           `json:"triggered_motifs_count"`
	WarnMotifsCount             int           `json:"warn_motifs_count"`
	CriticalMotifsCount         int           `json:"critical_motifs_count"`
	WeightedAnomalyScore        int           `json:"weighted_anomaly_score"`
	AnomalyScoreCap             int           `json:"anomaly_score_cap"`
	ScoreUtilizationPct         float64       `json:"score_utilization_pct"`
	ClampedScoreRingPct         int           `json:"clamped_score_ring_pct"`
	DoublingEquivalenceProvenOK bool          `json:"doubling_equivalence_proven_ok"`
	BruteForceOracleExactOK     bool          `json:"brute_force_oracle_exact_ok"`
	HealthScorePct              float64       `json:"health_score_pct"`
	Diagnostic                  string        `json:"diagnostic"`
	StreamAudits                []StreamAudit `json:"stream_audits"`
	Verdict                     string        `json:"verdict"`
	GateKMRSafe                 bool          `json:"gate_kmr_safe"`
	ProofDigestSHA256           string        `json:"proof_digest_sha256"`
}

type pairPos struct {
	a, b int
	pos  int
}

// BuildKMR constructs Karp-Miller-Rosenberg equivalence classes for all 2^k <= len(s).
func BuildKMR(s string) *KMRIndex {
	n := len(s)
	if n == 0 {
		return &KMRIndex{Text: s, N: 0}
	}

	// Level 0 (length 1)
	var present [256]bool
	for i := 0; i < n; i++ {
		present[s[i]] = true
	}
	var charRank [256]int
	cid := 0
	for b := 0; b < 256; b++ {
		if present[b] {
			charRank[b] = cid
			cid++
		}
	}
	lvl0 := make([]int, n)
	for i := 0; i < n; i++ {
		lvl0[i] = charRank[s[i]]
	}
	levels := [][]int{lvl0}

	for k := 1; (1 << k) <= n; k++ {
		half := 1 << (k - 1)
		span := 1 << k
		cnt := n - span + 1
		prev := levels[k-1]
		items := make([]pairPos, cnt)
		for i := 0; i < cnt; i++ {
			items[i] = pairPos{a: prev[i], b: prev[i+half], pos: i}
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].a != items[j].a {
				return items[i].a < items[j].a
			}
			if items[i].b != items[j].b {
				return items[i].b < items[j].b
			}
			return items[i].pos < items[j].pos
		})
		cur := make([]int, cnt)
		cls := 0
		for idx, it := range items {
			if idx > 0 && (it.a != items[idx-1].a || it.b != items[idx-1].b) {
				cls++
			}
			cur[it.pos] = cls
		}
		levels = append(levels, cur)
	}

	return &KMRIndex{
		Text:   s,
		N:      n,
		Levels: levels,
	}
}

// MaxRepeatAtLength checks whether s contains any repeated substring of length L >= 1 using O(1) KMR pair keys,
// returning (exists, earliestPos, maxCount).
func (idx *KMRIndex) MaxRepeatAtLength(L int) (bool, int, int) {
	if L <= 0 || L >= idx.N {
		return false, 0, 0
	}
	k := 0
	for (1 << (k + 1)) <= L {
		k++
	}
	block := 1 << k
	lvl := idx.Levels[k]
	cnt := idx.N - L + 1

	type key struct{ a, b int }
	freq := make(map[key]int, cnt)
	firstPos := make(map[key]int, cnt)

	bestCount := 1
	bestPos := -1
	for i := 0; i < cnt; i++ {
		ky := key{a: lvl[i], b: lvl[i+L-block]}
		if _, seen := firstPos[ky]; !seen {
			firstPos[ky] = i
		}
		freq[ky]++
	}
	for ky, c := range freq {
		if c >= 2 {
			p := firstPos[ky]
			if c > bestCount || (c == bestCount && (bestPos == -1 || p < bestPos)) {
				bestCount = c
				bestPos = p
			}
		}
	}
	if bestPos == -1 {
		return false, 0, 1
	}
	return true, bestPos, bestCount
}

// LongestRepeatedSubstring finds the exact maximum length L of a substring occurring >= 2 times via binary search over KMR keys.
func (idx *KMRIndex) LongestRepeatedSubstring() (maxLen int, sample string, occurrences int) {
	if idx.N <= 1 {
		return 0, "", 1
	}
	lo, hi := 1, idx.N-1
	bestL := 0
	bestPos := 0
	bestOcc := 1
	for lo <= hi {
		mid := (lo + hi) / 2
		ok, pos, occ := idx.MaxRepeatAtLength(mid)
		if ok {
			bestL = mid
			bestPos = pos
			bestOcc = occ
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if bestL == 0 {
		return 0, "", 1
	}
	samp := idx.Text[bestPos : bestPos+bestL]
	if len(samp) > 28 {
		samp = samp[:28]
	}
	return bestL, samp, bestOcc
}

// VerifyBijection checks that at every doubling level k, rank[k][i] == rank[k][j] iff Text[i:i+2^k] == Text[j:j+2^k].
func (idx *KMRIndex) VerifyBijection() bool {
	for k, lvl := range idx.Levels {
		span := 1 << k
		classRep := make(map[int]string)
		seenStr := make(map[string]int)
		for i, c := range lvl {
			sub := idx.Text[i : i+span]
			if rep, ok := classRep[c]; ok {
				if rep != sub {
					return false
				}
			} else {
				if _, dup := seenStr[sub]; dup {
					return false
				}
				classRep[c] = sub
				seenStr[sub] = c
			}
		}
	}
	return true
}

func bruteForceLongestRepeatLen(s string) int {
	n := len(s)
	for L := n - 1; L >= 1; L-- {
		seen := make(map[string]struct{}, n-L+1)
		for i := 0; i <= n-L; i++ {
			sub := s[i : i+L]
			if _, ok := seen[sub]; ok {
				return L
			}
			seen[sub] = struct{}{}
		}
	}
	return 0
}

// PresetKarpMillerRosenbergSpec returns deterministic multi-span observability motif presets.
func PresetKarpMillerRosenbergSpec(preset, scannerName string) KarpMillerRosenbergSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "unique_span_correlation"
	}
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "kmr-motif-guard"
	}

	switch p {
	case "warn_repeated_poll_motif", "drift":
		return KarpMillerRosenbergSpec{
			ScannerName:     name,
			Preset:          "warn_repeated_poll_motif",
			AnomalyScoreCap: 70,
			Streams: []TraceSpanStream{
				{StreamID: "trace-auth-01", TraceText: "INGRESS/VERIFY_JWT/LOAD_ORG/RENDER_200", Severity: "benign", RepeatThreshold: 12, Weight: 12},
				{StreamID: "trace-poll-backoff-02", TraceText: "QUEUE_POLL_MISS_SLEEP250|QUEUE_POLL_MISS_SLEEP250|ACK", Severity: "warn", RepeatThreshold: 16, Weight: 30},
				{StreamID: "trace-ledger-03", TraceText: "BEGIN_TX/DEBIT_WALLET/SEAL_PROOF/COMMIT", Severity: "benign", RepeatThreshold: 12, Weight: 12},
			},
		}
	case "storm_livelock_trace_cycle", "storm":
		return KarpMillerRosenbergSpec{
			ScannerName:     name,
			Preset:          "storm_livelock_trace_cycle",
			AnomalyScoreCap: 70,
			Streams: []TraceSpanStream{
				{StreamID: "trace-livelock-saga-01", TraceText: "ACQUIRE_LOCK_ABORT_DEADLOCK_RETRY#ACQUIRE_LOCK_ABORT_DEADLOCK_RETRY#ACQUIRE_LOCK_ABORT_DEADLOCK_RETRY", Severity: "critical", RepeatThreshold: 20, Weight: 48},
				{StreamID: "trace-cas-spin-02", TraceText: "CAS_EPOCH_CONFLICT_BACKOFF_0MS!CAS_EPOCH_CONFLICT_BACKOFF_0MS!CAS_EPOCH_CONFLICT_BACKOFF_0MS", Severity: "critical", RepeatThreshold: 20, Weight: 48},
				{StreamID: "trace-cache-miss-03", TraceText: "MISS_REFILL_LOCK/MISS_REFILL_LOCK/DONE", Severity: "warn", RepeatThreshold: 14, Weight: 22},
			},
		}
	default:
		return KarpMillerRosenbergSpec{
			ScannerName:     name,
			Preset:          "unique_span_correlation",
			AnomalyScoreCap: 70,
			Streams: []TraceSpanStream{
				{StreamID: "trace-edge-01", TraceText: "TLS13_ALPN_H2/SNI_MATCH/WAF_PASS/UPSTREAM_200", Severity: "benign", RepeatThreshold: 12, Weight: 15},
				{StreamID: "trace-deploy-02", TraceText: "CLONE_SHA/COMPILE_GO/STAGE_PORT/PROBE_READY/PROMOTE", Severity: "benign", RepeatThreshold: 12, Weight: 15},
				{StreamID: "trace-audit-03", TraceText: "HASH_PREV/SIGN_ED25519/APPEND_WAL/FLUSH_OK", Severity: "benign", RepeatThreshold: 12, Weight: 15},
			},
		}
	}
}

// ScanKarpMillerRosenberg executes KMR (1972) prefix-doubling repeated-motif detection across all streams.
func ScanKarpMillerRosenberg(spec KarpMillerRosenbergSpec) (*KarpMillerRosenbergReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("karpmillerrosenberg: at least one trace stream is required")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "kmr-motif-guard"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	capVal := spec.AnomalyScoreCap
	if capVal <= 0 {
		capVal = 70
	}

	allBijectionOK := true
	allOracleOK := true

	var (
		totBytes   int
		totLevels  int
		maxMotif   int
		trigCount  int
		warnCount  int
		critCount  int
		score      int
	)

	audits := make([]StreamAudit, 0, len(spec.Streams))
	for i, st := range spec.Streams {
		if len(st.TraceText) == 0 {
			return nil, fmt.Errorf("karpmillerrosenberg: stream[%d] trace_text must be non-empty", i)
		}
		kmr := BuildKMR(st.TraceText)
		bijOK := kmr.VerifyBijection()
		if !bijOK {
			allBijectionOK = false
		}
		bestL, samp, occ := kmr.LongestRepeatedSubstring()
		oracleOK := true
		if kmr.N <= 256 {
			oracleOK = bestL == bruteForceLongestRepeatLen(st.TraceText)
			if !oracleOK {
				allOracleOK = false
			}
		}

		thresh := st.RepeatThreshold
		if thresh <= 0 {
			thresh = 12
		}
		triggered := bestL >= thresh
		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		if sev == "" {
			sev = "benign"
		}
		if triggered {
			trigCount++
			w := st.Weight
			if w <= 0 {
				w = 20
			}
			switch sev {
			case "critical":
				critCount++
				score += w
			case "warn":
				warnCount++
				score += w
			default:
				score += w / 2
			}
		}

		totBytes += kmr.N
		totLevels += len(kmr.Levels)
		if bestL > maxMotif {
			maxMotif = bestL
		}

		charClasses := 0
		if len(kmr.Levels) > 0 {
			for _, v := range kmr.Levels[0] {
				if v+1 > charClasses {
					charClasses = v + 1
				}
			}
		}
		sid := strings.TrimSpace(st.StreamID)
		if sid == "" {
			sid = fmt.Sprintf("stream-%02d", i+1)
		}
		audits = append(audits, StreamAudit{
			StreamID:               sid,
			LengthN:                kmr.N,
			Severity:               sev,
			DoublingLevelsCount:    len(kmr.Levels),
			MaxRepeatedMotifLen:    bestL,
			MaxRepeatedMotifSample: samp,
			MaxMotifOccurrences:    occ,
			DistinctCharClasses:    charClasses,
			LivelockMotifTriggered: triggered,
			EquivalenceBijectionOK: bijOK,
			BruteForceOracleOK:     oracleOK,
		})
	}

	utilPct := math.Round((float64(score)/float64(capVal))*1000) / 10
	clampedRing := int(math.Round(utilPct))
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	invariantsOK := allBijectionOK && allOracleOK
	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("Karp-Miller-Rosenberg (1972) built %d doubling levels across %d B (maxMotif=%d B, zero livelock cycles).",
		totLevels, totBytes, maxMotif)

	if !invariantsOK || critCount > 0 || score > capVal {
		verdict = "BLOCK_KMR_LIVELOCK_CYCLE"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: KMR detected %d critical / %d warn repeated livelock trace motifs (maxMotif=%d B, score=%d/%d).",
			critCount, warnCount, maxMotif, score, capVal)
	} else if warnCount > 0 || trigCount > 0 {
		verdict = "WARN_KMR_REPEATED_MOTIF"
		gateSafe = true
		diag = fmt.Sprintf("Warning: KMR detected %d non-critical repeated polling motif(s) (maxMotif=%d B, score=%d/%d).",
			trigCount, maxMotif, score, capVal)
	}

	health := 100.0
	if !invariantsOK {
		health = 0.0
	} else if !gateSafe {
		health = 39.0
	} else if verdict != "PASS" {
		health = 86.0
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "kmr:v1|ord=%d|name=%s|preset=%s|streams=%d|bytes=%d|lvls=%d|max=%d|score=%d/%d|verdict=%s",
		PrimitiveOrdinal, name, preset, len(audits), totBytes, totLevels, maxMotif, score, capVal, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%v", a.StreamID, a.MaxRepeatedMotifLen, a.MaxMotifOccurrences, a.LivelockMotifTriggered)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &KarpMillerRosenbergReport{
		ScanID:                      "kmr_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		ScannerName:                 name,
		Preset:                      preset,
		StreamsCount:                len(audits),
		TotalTraceBytesN:            totBytes,
		TotalDoublingLevelsBuilt:    totLevels,
		MaxRepeatedMotifObservedLen: maxMotif,
		TriggeredMotifsCount:        trigCount,
		WarnMotifsCount:             warnCount,
		CriticalMotifsCount:         critCount,
		WeightedAnomalyScore:        score,
		AnomalyScoreCap:             capVal,
		ScoreUtilizationPct:         utilPct,
		ClampedScoreRingPct:         clampedRing,
		DoublingEquivalenceProvenOK: allBijectionOK,
		BruteForceOracleExactOK:     allOracleOK,
		HealthScorePct:              health,
		Diagnostic:                  diag,
		StreamAudits:                audits,
		Verdict:                     verdict,
		GateKMRSafe:                 gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
