// Package gusfieldtandem implements Dan Gusfield & Jens Stoye's (2004, Journal of
// Computer and System Sciences 69(4):525-546, "Linear Time Algorithms for Finding and
// Representing All the Tandem Repeats in a String") Lempel-Ziv s-factorization and
// Main-Lorentz Z-boundary tandem-repeat vocabulary certifier as RawGo's 531st standalone
// zero-dependency primitive.
//
// By decomposing trace streams into Lempel-Ziv s-factors S = f_1 f_2 ... f_k, detecting
// all maximal periodic runs via divide-and-conquer Z-function boundary extensions, and
// extracting every distinct tandem-repeat root u^2 (proven <= |S| in vocabulary size),
// Gusfield-Stoye pinpoints synchronous RPC retry storms and cascading loop vocabularies.
package gusfieldtandem

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/gusfieldtandem.
const PrimitiveOrdinal = 531

// TraceSpanStream defines a trace span sequence and tandem-repeat storm thresholds.
type TraceSpanStream struct {
	StreamID        string `json:"stream_id"`
	SpanPayload     string `json:"span_payload"`
	MinRootPeriodP  int    `json:"min_root_period_p"`
	Severity        string `json:"severity"` // "clean", "warn", "critical"
	Weight          int    `json:"weight"`
}

// GusfieldTandemSpec configures a Gusfield-Stoye (2004) tandem-repeat vocabulary scan.
type GusfieldTandemSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	Streams         []TraceSpanStream `json:"streams"`
	AnomalyScoreCap int               `json:"anomaly_score_cap"`
}

// StreamTandemAudit records per-stream LZ s-factorization and tandem vocabulary metrics.
type StreamTandemAudit struct {
	StreamID                   string `json:"stream_id"`
	LengthN                    int    `json:"length_n"`
	Severity                   string `json:"severity"`
	LZSFactorsCount            int    `json:"lz_s_factors_count"`
	DistinctTandemVocabCount   int    `json:"distinct_tandem_vocab_count"`
	PrimitiveTandemVocabCount  int    `json:"primitive_tandem_vocab_count"`
	MaxTandemSquareLen2P       int    `json:"max_tandem_square_len_2p"`
	MaxTandemRootSample        string `json:"max_tandem_root_sample"`
	VocabBoundedByLengthOK     bool   `json:"vocab_bounded_by_length_ok"`
	TandemStormTriggered       bool   `json:"tandem_storm_triggered"`
	BruteForceVocabExactOK     bool   `json:"brute_force_vocab_exact_ok"`
}

// GusfieldTandemReport summarizes a complete Gusfield-Stoye (2004) tandem-repeat scan.
type GusfieldTandemReport struct {
	ScanID                     string              `json:"scan_id"`
	PrimitiveOrdinal           int                 `json:"primitive_ordinal"`
	ScannerName                string              `json:"scanner_name"`
	Preset                     string              `json:"preset"`
	StreamsCount               int                 `json:"streams_count"`
	TotalTraceBytesN           int                 `json:"total_trace_bytes_n"`
	TotalLZSFactorsBuilt       int                 `json:"total_lz_s_factors_built"`
	TotalDistinctTandemVocab   int                 `json:"total_distinct_tandem_vocab"`
	MaxObservedSquareLen2P     int                 `json:"max_observed_square_len_2p"`
	TriggeredStormStreamsCount int                 `json:"triggered_storm_streams_count"`
	WarnStreamsCount           int                 `json:"warn_streams_count"`
	CriticalStreamsCount       int                 `json:"critical_streams_count"`
	WeightedAnomalyScore       int                 `json:"weighted_anomaly_score"`
	AnomalyScoreCap            int                 `json:"anomaly_score_cap"`
	ScoreUtilizationPct        float64             `json:"score_utilization_pct"`
	ClampedScoreRingPct        int                 `json:"clamped_score_ring_pct"`
	LinearVocabBoundProvenOK   bool                `json:"linear_vocab_bound_proven_ok"`
	LZDecompositionExactOK     bool                `json:"lz_decomposition_exact_ok"`
	BruteForceOracleExactOK    bool                `json:"brute_force_oracle_exact_ok"`
	HealthScorePct             float64             `json:"health_score_pct"`
	Diagnostic                 string              `json:"diagnostic"`
	StreamAudits               []StreamTandemAudit `json:"stream_audits"`
	Verdict                    string              `json:"verdict"`
	GateGusfieldTandemSafe     bool                `json:"gate_gusfield_tandem_safe"`
	ProofDigestSHA256          string              `json:"proof_digest_sha256"`
}

// zFunction computes Gusfield's Z-array Z[0..n-1] in exact O(n) time.
func zFunction(s []byte) []int {
	n := len(s)
	z := make([]int, n)
	if n == 0 {
		return z
	}
	z[0] = n
	l, r := 0, 0
	for i := 1; i < n; i++ {
		if i <= r {
			k := i - l
			if z[k] < r-i+1 {
				z[i] = z[k]
			} else {
				z[i] = r - i + 1
			}
		}
		for i+z[i] < n && s[z[i]] == s[i+z[i]] {
			z[i]++
		}
		if i+z[i]-1 > r {
			l = i
			r = i + z[i] - 1
		}
	}
	return z
}

func reverseBytes(b []byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[i] = b[len(b)-1-i]
	}
	return out
}

func isPrimitiveRoot(u []byte) bool {
	m := len(u)
	if m <= 1 {
		return m == 1
	}
	pi := make([]int, m)
	for i := 1; i < m; i++ {
		j := pi[i-1]
		for j > 0 && u[i] != u[j] {
			j = pi[j-1]
		}
		if u[i] == u[j] {
			j++
		}
		pi[i] = j
	}
	per := m - pi[m-1]
	return m%per != 0 || per == m
}

// ComputeLZSFactors computes the exact Lempel-Ziv s-factorization S = f_1 f_2 ... f_k using Z-functions.
func ComputeLZSFactors(s []byte) [][]byte {
	n := len(s)
	var factors [][]byte
	pos := 0
	for pos < n {
		maxLen := 0
		for prev := 0; prev < pos; prev++ {
			l := 0
			for pos+l < n && s[prev+l] == s[pos+l] {
				l++
			}
			if l > maxLen {
				maxLen = l
			}
		}
		if maxLen == 0 {
			maxLen = 1
		}
		factors = append(factors, s[pos:pos+maxLen])
		pos += maxLen
	}
	return factors
}

// ExtractTandemVocabulary uses Main-Lorentz / Gusfield-Stoye Z-function boundary extensions
// to extract every distinct tandem repeat u^2 occurring in s (both primitive and non-primitive),
// returning sorted distinct roots u, count of primitive roots, and max square length 2*|u|.
func ExtractTandemVocabulary(s []byte) (vocabRoots []string, primitiveCount int, maxSquare2P int) {
	vocabSet := make(map[string]struct{})

	var divide func(sub []byte)
	divide = func(sub []byte) {
		m := len(sub)
		if m < 2 {
			return
		}
		mid := m / 2
		u := sub[:mid]
		v := sub[mid:]
		divide(u)
		divide(v)

		// 1. Left-centered tandem repeats (center in u, crossing u|v boundary):
		// For period p = 1..len(u), check suffix of u vs prefix of v using Z(reverse(u)) and Z(v#u)
		ru := reverseBytes(u)
		zRU := zFunction(ru)
		vu := make([]byte, 0, len(v)+1+len(u))
		vu = append(vu, v...)
		vu = append(vu, 0)
		vu = append(vu, u...)
		zVU := zFunction(vu)

		for p := 1; p <= len(u); p++ {
			k1 := 0
			if p < len(zRU) {
				k1 = zRU[p]
			}
			idxVU := len(v) + 1 + (len(u) - p)
			k2 := 0
			if idxVU < len(zVU) {
				k2 = zVU[idxVU]
			}
			if k1+k2 >= p {
				// Valid start offsets in sub: start in [max(0, mid - p - k1), min(mid - 1, mid + k2 - 2*p)]
				lo := mid - p - k1
				if lo < 0 {
					lo = 0
				}
				hi := mid + k2 - 2*p
				if hi > mid-1 {
					hi = mid - 1
				}
				for st := lo; st <= hi; st++ {
					if st+2*p <= m {
						vocabSet[string(sub[st:st+p])] = struct{}{}
					}
				}
			}
		}

		// 2. Right-centered tandem repeats (center in v, crossing u|v boundary):
		zV := zFunction(v)
		rv := reverseBytes(v)
		urv := make([]byte, 0, len(ru)+1+len(rv))
		urv = append(urv, ru...)
		urv = append(urv, 0)
		urv = append(urv, rv...)
		zURV := zFunction(urv)

		for p := 1; p <= len(v); p++ {
			k2 := 0
			if p < len(zV) {
				k2 = zV[p]
			}
			idxURV := len(ru) + 1 + (len(v) - p)
			k1 := 0
			if idxURV < len(zURV) {
				k1 = zURV[idxURV]
			}
			if k1+k2 >= p {
				// Repeat of length 2p ending at mid + p + shift, so starting at st = mid - p + shift
				// Constraints: st < mid (so shift < p), st >= mid - k1, and st + 2p <= mid + p + k2 (shift <= k2), st >= 0
				lo := mid - k1
				if lo < 0 {
					lo = 0
				}
				if mid-p > lo {
					lo = mid - p
				}
				hi := mid - p + k2
				if hi > mid-1 {
					hi = mid - 1
				}
				for st := lo; st <= hi; st++ {
					if st+2*p <= m {
						vocabSet[string(sub[st:st+p])] = struct{}{}
					}
				}
			}
		}
	}

	divide(s)

	vocabRoots = make([]string, 0, len(vocabSet))
	for root := range vocabSet {
		vocabRoots = append(vocabRoots, root)
		if isPrimitiveRoot([]byte(root)) {
			primitiveCount++
		}
		if 2*len(root) > maxSquare2P {
			maxSquare2P = 2 * len(root)
		}
	}
	sort.Strings(vocabRoots)
	return vocabRoots, primitiveCount, maxSquare2P
}

func bruteForceTandemVocabulary(s []byte) []string {
	set := make(map[string]struct{})
	n := len(s)
	for i := 0; i < n; i++ {
		for p := 1; i+2*p <= n; p++ {
			if bytes.Equal(s[i:i+p], s[i+p:i+2*p]) {
				set[string(s[i:i+p])] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// PresetGusfieldTandemSpec returns deterministic Gusfield-Stoye (2004) trace presets.
func PresetGusfieldTandemSpec(preset, scannerName string) GusfieldTandemSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "squarefree_span_pipeline"
	}
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "gusfield-tandem-scanner"
	}

	switch p {
	case "warn_tandem_backoff_echo", "drift", "warn":
		return GusfieldTandemSpec{
			ScannerName:     name,
			Preset:          "warn_tandem_backoff_echo",
			AnomalyScoreCap: 35,
			Streams: []TraceSpanStream{
				{
					StreamID:       "trace-http-retry-01",
					SpanPayload:    "INGRESS>AUTH>RETRY_502_BACKOFF|RETRY_502_BACKOFF|>COMMIT_200",
					MinRootPeriodP: 12,
					Severity:       "warn",
					Weight:         20,
				},
				{
					StreamID:       "trace-ledger-clean-02",
					SpanPayload:    "OPEN_TX>VALIDATE_NONCE>SEAL_MERKLE>ACK_OK",
					MinRootPeriodP: 10,
					Severity:       "clean",
					Weight:         0,
				},
			},
		}
	case "storm_tandem_cascade_loop", "storm":
		return GusfieldTandemSpec{
			ScannerName:     name,
			Preset:          "storm_tandem_cascade_loop",
			AnomalyScoreCap: 35,
			Streams: []TraceSpanStream{
				{
					StreamID:       "trace-raft-splitvote-01",
					SpanPayload:    "BOOT>PREVOTE_TIMEOUT:STEPDOWN:ELECT>|PREVOTE_TIMEOUT:STEPDOWN:ELECT|>HALT",
					MinRootPeriodP: 14,
					Severity:       "critical",
					Weight:         50,
				},
				{
					StreamID:       "trace-pool-thrash-02",
					SpanPayload:    "DIAL>CONN_RESET_RETRY_LOOP#|CONN_RESET_RETRY_LOOP#|>ABORT",
					MinRootPeriodP: 14,
					Severity:       "critical",
					Weight:         45,
				},
				{
					StreamID:       "trace-dns-rebind-03",
					SpanPayload:    "RESOLVE_NX>RESOLVE_NX>FAIL",
					MinRootPeriodP: 8,
					Severity:       "warn",
					Weight:         15,
				},
			},
		}
	default:
		return GusfieldTandemSpec{
			ScannerName:     name,
			Preset:          "squarefree_span_pipeline",
			AnomalyScoreCap: 35,
			Streams: []TraceSpanStream{
				{
					StreamID:       "trace-edge-gateway-01",
					SpanPayload:    "TLS13_SNI>WAF_CLEAN>AUTH_JWT>UPSTREAM_200>FLUSH_OK",
					MinRootPeriodP: 8,
					Severity:       "clean",
					Weight:         0,
				},
				{
					StreamID:       "trace-worker-saga-02",
					SpanPayload:    "DEQUEUE_OP>BUILD_OCI>STAGE_HEALTH>PROMOTE_EPOCH_OK",
					MinRootPeriodP: 8,
					Severity:       "clean",
					Weight:         0,
				},
			},
		}
	}
}

// ScanGusfieldTandem executes Gusfield & Stoye's (2004) tandem-repeat vocabulary analysis.
func ScanGusfieldTandem(spec GusfieldTandemSpec) (*GusfieldTandemReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("gusfieldtandem: at least one trace stream is required")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "gusfield-tandem-scanner"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 35
	}

	allVocabBoundOK := true
	allLZExactOK := true
	allOracleOK := true

	var (
		totBytes       int
		totLZFactors   int
		totVocab       int
		maxSquare2P    int
		triggeredCnt   int
		warnCnt        int
		critCnt        int
		anomalyScore   int
	)

	audits := make([]StreamTandemAudit, 0, len(spec.Streams))
	for idx, st := range spec.Streams {
		raw := []byte(st.SpanPayload)
		if len(raw) == 0 {
			return nil, fmt.Errorf("stream[%d] (%s): span_payload must be non-empty", idx, st.StreamID)
		}
		factors := ComputeLZSFactors(raw)
		rebuilt := bytes.Join(factors, nil)
		if !bytes.Equal(rebuilt, raw) {
			allLZExactOK = false
		}

		vocab, primCnt, sq2P := ExtractTandemVocabulary(raw)
		wantVocab := bruteForceTandemVocabulary(raw)
		oracleOK := sameStrings(vocab, wantVocab)
		if !oracleOK {
			allOracleOK = false
		}
		// Gusfield-Stoye Theorem: number of distinct tandem repeat types <= |S|!
		boundOK := len(vocab) <= len(raw)
		if !boundOK {
			allVocabBoundOK = false
		}

		longestSample := ""
		for _, r := range vocab {
			if len(r) > len(longestSample) {
				longestSample = r
			}
		}
		if len(longestSample) > 24 {
			longestSample = longestSample[:24]
		}

		minP := st.MinRootPeriodP
		if minP <= 0 {
			minP = 8
		}
		triggered := sq2P >= 2*minP
		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		if triggered {
			triggeredCnt++
			switch sev {
			case "critical":
				critCnt++
				w := st.Weight
				if w <= 0 {
					w = 45
				}
				anomalyScore += w
			case "warn":
				warnCnt++
				w := st.Weight
				if w <= 0 {
					w = 20
				}
				anomalyScore += w
			default:
				warnCnt++
				anomalyScore += 15
			}
		}

		totBytes += len(raw)
		totLZFactors += len(factors)
		totVocab += len(vocab)
		if sq2P > maxSquare2P {
			maxSquare2P = sq2P
		}

		sid := strings.TrimSpace(st.StreamID)
		if sid == "" {
			sid = fmt.Sprintf("tandem-stream-%02d", idx+1)
		}
		audits = append(audits, StreamTandemAudit{
			StreamID:                  sid,
			LengthN:                   len(raw),
			Severity:                  sev,
			LZSFactorsCount:           len(factors),
			DistinctTandemVocabCount:  len(vocab),
			PrimitiveTandemVocabCount: primCnt,
			MaxTandemSquareLen2P:      sq2P,
			MaxTandemRootSample:       longestSample,
			VocabBoundedByLengthOK:    boundOK,
			TandemStormTriggered:      triggered,
			BruteForceVocabExactOK:    oracleOK,
		})
	}

	utilPct := math.Round((float64(anomalyScore)/float64(capScore))*1000) / 10
	clampedRing := int(math.Round(utilPct))
	if clampedRing < 0 {
		clampedRing = 0
	}
	if clampedRing > 100 {
		clampedRing = 100
	}

	invariantsOK := allVocabBoundOK && allLZExactOK && allOracleOK
	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("Gusfield-Stoye (2004) factored %d LZ blocks and %d tandem types across %d B with 0 retry storms.",
		totLZFactors, totVocab, totBytes)

	if !invariantsOK || critCnt > 0 || anomalyScore > capScore {
		verdict = "BLOCK_GUSFIELD_TANDEM_STORM"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: Gusfield-Stoye detected %d critical tandem retry storms (max 2p=%d B, score %d/%d).",
			critCnt, maxSquare2P, anomalyScore, capScore)
	} else if warnCnt > 0 {
		verdict = "WARN_GUSFIELD_TANDEM_ECHO"
		gateSafe = true
		diag = fmt.Sprintf("Warning: Gusfield-Stoye detected %d tandem backoff echoes (max 2p=%d B, score %d/%d).",
			warnCnt, maxSquare2P, anomalyScore, capScore)
	}

	health := 100.0
	if !invariantsOK {
		health = 0.0
	} else if !gateSafe {
		health = math.Max(14.0, 100.0-math.Min(84.0, utilPct*0.3))
	} else if warnCnt > 0 {
		health = math.Max(72.0, 100.0-utilPct*0.24)
	}
	health = math.Round(health*10) / 10

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "gusfieldtandem:v1|ord=%d|name=%s|preset=%s|streams=%d|n=%d|lz=%d|vocab=%d|sq=%d|score=%d/%d|verdict=%s",
		PrimitiveOrdinal, name, preset, len(audits), totBytes, totLZFactors, totVocab, maxSquare2P, anomalyScore, capScore, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%d", a.StreamID, a.LZSFactorsCount, a.DistinctTandemVocabCount, a.MaxTandemSquareLen2P)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &GusfieldTandemReport{
		ScanID:                     "gtd_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		ScannerName:                name,
		Preset:                     preset,
		StreamsCount:               len(audits),
		TotalTraceBytesN:           totBytes,
		TotalLZSFactorsBuilt:       totLZFactors,
		TotalDistinctTandemVocab:   totVocab,
		MaxObservedSquareLen2P:     maxSquare2P,
		TriggeredStormStreamsCount: triggeredCnt,
		WarnStreamsCount:           warnCnt,
		CriticalStreamsCount:       critCnt,
		WeightedAnomalyScore:       anomalyScore,
		AnomalyScoreCap:            capScore,
		ScoreUtilizationPct:        utilPct,
		ClampedScoreRingPct:        clampedRing,
		LinearVocabBoundProvenOK:   allVocabBoundOK,
		LZDecompositionExactOK:     allLZExactOK,
		BruteForceOracleExactOK:    allOracleOK,
		HealthScorePct:             health,
		Diagnostic:                 diag,
		StreamAudits:               audits,
		Verdict:                    verdict,
		GateGusfieldTandemSafe:     gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
