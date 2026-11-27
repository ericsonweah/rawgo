// Package fraenkelsquares implements A. S. Fraenkel & J. Simpson's
// (Journal of Combinatorial Theory, Series A 82(1):112-120, 1998, "How Many Squares Can a
// String Contain?") & L. Ilie's (Theoretical Computer Science 380(3):373-376, 2007,
// "A Note on the Number of Squares in a Word") Rightmost-Occurrence Three-Squares Prefix Lemma
// (at most 2 rightmost-occurring distinct squares start at any position i) & Tight
// Distinct-Squares (sigma(N) <= 2N - 2) Span Certifier (583rd standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package fraenkelsquares

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks fraenkelsquares as the 583rd standalone RawGo primitive.
const PrimitiveOrdinal = 583

// ErrInvalidSquaresSpec is returned when a trace specification is malformed.
var ErrInvalidSquaresSpec = errors.New("fraenkelsquares: invalid distinct-squares trace specification")

// TraceStream configures a symbolic observability span sequence.
type TraceStream struct {
	StreamID string `json:"stream_id"`
	Symbols  string `json:"symbols"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// FraenkelSquaresSpec configures a Wave 90 (583rd) Three-Squares Prefix Lemma & Distinct-Squares scan.
type FraenkelSquaresSpec struct {
	ScannerName     string        `json:"scanner_name"`
	Preset          string        `json:"preset"`
	AnomalyScoreCap int           `json:"anomaly_score_cap"`
	Streams         []TraceStream `json:"streams"`
}

// FraenkelStreamAudit records per-stream Three-Squares Prefix Lemma (maxRightmost <= 2) & Ilie sigma(N) <= 2N - 2 invariants.
type FraenkelStreamAudit struct {
	StreamID                       string  `json:"stream_id"`
	LengthN                        int     `json:"length_n"`
	Severity                       string  `json:"severity"`
	TotalDistinctSquares           int     `json:"total_distinct_squares"`
	DistinctPrimitiveSquares       int     `json:"distinct_primitive_squares"`
	MaxRightmostSquaresAtSinglePos int     `json:"max_rightmost_squares_at_single_pos"`
	TightUpperBoundTwoNMinusTwo    int     `json:"tight_upper_bound_two_n_minus_two"`
	SquareDensityRatio             float64 `json:"square_density_ratio"`
	ThreeSquaresPrefixLemmaOK      bool    `json:"three_squares_prefix_lemma_ok"`
	IlieTwoNMinusTwoBoundOK        bool    `json:"ilie_two_n_minus_two_bound_ok"`
	OracleExactMatchOK             bool    `json:"oracle_exact_match_ok"`
	SquareCascadeTriggered         bool    `json:"square_cascade_triggered"`
}

// FraenkelSquaresReport summarizes a certified Wave 90 (583rd) Fraenkel-Simpson & Ilie scan.
type FraenkelSquaresReport struct {
	ScanID                         string                `json:"scan_id"`
	PrimitiveOrdinal               int                   `json:"primitive_ordinal"`
	ScannerName                    string                `json:"scanner_name"`
	Preset                         string                `json:"preset"`
	StreamsCount                   int                   `json:"streams_count"`
	TotalTraceBytesN               int                   `json:"total_trace_bytes_n"`
	TotalDistinctSquares           int                   `json:"total_distinct_squares"`
	TotalDistinctPrimitiveSquares  int                   `json:"total_distinct_primitive_squares"`
	MaxRightmostAtAnyPosition      int                   `json:"max_rightmost_at_any_position"`
	TriggeredCascadeStreams        int                   `json:"triggered_cascade_streams"`
	WarnStreamsCount               int                   `json:"warn_streams_count"`
	CriticalStreamsCount           int                   `json:"critical_streams_count"`
	WeightedAnomalyScore           int                   `json:"weighted_anomaly_score"`
	AnomalyScoreCap                int                   `json:"anomaly_score_cap"`
	ScoreUtilizationPct            float64               `json:"score_utilization_pct"`
	ClampedScoreRingPct            int                   `json:"clamped_score_ring_pct"`
	HealthScorePct                 int                   `json:"health_score_pct"`
	ThreeSquaresLemmaAllOK         bool                  `json:"three_squares_lemma_all_ok"`
	IlieBoundAllOK                 bool                  `json:"ilie_bound_all_ok"`
	OracleExactAllOK               bool                  `json:"oracle_exact_all_ok"`
	Diagnostic                     string                `json:"diagnostic"`
	StreamAudits                   []FraenkelStreamAudit `json:"stream_audits"`
	Verdict                        string                `json:"verdict"`
	GateFraenkelSquaresSafe        bool                  `json:"gate_fraenkel_squares_safe"`
	ProofDigestSHA256              string                `json:"proof_digest_sha256"`
}

func isPrimitiveWord(u []byte) bool {
	m := len(u)
	if m == 0 {
		return false
	}
	for d := 1; d <= m/2; d++ {
		if m%d != 0 {
			continue
		}
		rep := true
		for i := d; i < m; i++ {
			if u[i] != u[i-d] {
				rep = false
				break
			}
		}
		if rep {
			return false
		}
	}
	return true
}

func lceForward(s []byte, i, j int) int {
	n := len(s)
	k := 0
	for i+k < n && j+k < n && s[i+k] == s[j+k] {
		k++
	}
	return k
}

func lceBackward(s []byte, i, j int) int {
	k := 0
	for i-k >= 0 && j-k >= 0 && s[i-k] == s[j-k] {
		k++
	}
	return k
}

// analyzeRightmostSquares uses Main-Lorentz / LCE run intervals to locate the rightmost start
// position r(w) of every distinct square w = u^2 in s, verifying Fraenkel & Simpson's (1998)
// Three-Squares Prefix Lemma: for every index i, at most 2 distinct squares have r(w) == i!
func analyzeRightmostSquares(s []byte) (distinctAll int, distinctPrim int, maxRightmostAtPos int) {
	n := len(s)
	if n < 2 {
		return 0, 0, 0
	}

	// Map each distinct square w = u^2 -> rightmost start index r(w)
	rightmostOf := make(map[string]int)
	primSet := make(map[string]struct{})

	// Enumerate maximal runs via LCE jumps over half-periods p = 1..n/2
	for p := 1; 2*p <= n; p++ {
		for center := 0; center+p < n; center += p {
			j := center + p
			l1 := lceBackward(s, center, j)
			l2 := lceForward(s, center+1, j+1)
			if l1+l2 < p {
				continue
			}
			runStart := max(0, center-l1+1)
			runEnd := min(n-2*p, center+l2-p+1)
			for pos := runStart; pos <= runEnd; pos++ {
				sq := string(s[pos : pos+2*p])
				if prev, ok := rightmostOf[sq]; !ok || pos > prev {
					rightmostOf[sq] = pos
				}
				if isPrimitiveWord(s[pos : pos+p]) {
					primSet[sq] = struct{}{}
				}
			}
		}
	}

	rightmostCountAt := make([]int, n)
	for _, rPos := range rightmostOf {
		rightmostCountAt[rPos]++
		if rightmostCountAt[rPos] > maxRightmostAtPos {
			maxRightmostAtPos = rightmostCountAt[rPos]
		}
	}
	return len(rightmostOf), len(primSet), maxRightmostAtPos
}

func naiveDistinctSquaresOracle(s []byte) (int, int) {
	n := len(s)
	allSq := make(map[string]struct{})
	primSq := make(map[string]struct{})
	for i := 0; i < n; i++ {
		for p := 1; i+2*p <= n; p++ {
			eq := true
			for k := 0; k < p; k++ {
				if s[i+k] != s[i+p+k] {
					eq = false
					break
				}
			}
			if eq {
				w := string(s[i : i+2*p])
				allSq[w] = struct{}{}
				if isPrimitiveWord(s[i : i+p]) {
					primSq[w] = struct{}{}
				}
			}
		}
	}
	return len(allSq), len(primSq)
}

// PresetFraenkelSquaresSpec returns canonical deterministic presets for Wave 90 (583rd).
func PresetFraenkelSquaresSpec(preset, scannerName string) FraenkelSquaresSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "fraenkelsquares-v94"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_fraenkel_square_free_traces"
	}

	switch p {
	case "adversarial_fraenkel_double_rightmost_storm":
		return FraenkelSquaresSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 85,
			Streams: []TraceStream{
				// Classic word achieving 2 rightmost squares at index 0 (e.g. Fibonacci / Sturmian cascade)
				{StreamID: "otel_sturmian_retry", Symbols: "abaababaabaababaababa", Severity: "critical", Weight: 55},
				{StreamID: "rpc_tandem_flood", Symbols: "aaaaaaaaaaaa", Severity: "critical", Weight: 50},
				{StreamID: "steady_probe", Symbols: "abcdefghijkl", Severity: "info", Weight: 5},
			},
		}
	case "degraded_fraenkel_mild_tandem_drift":
		return FraenkelSquaresSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 85,
			Streams: []TraceStream{
				{StreamID: "otel_tandem_poll", Symbols: "abacababacabxy", Severity: "warn", Weight: 32},
				{StreamID: "edge_keepalive", Symbols: "abcdefghijk", Severity: "info", Weight: 10},
			},
		}
	default:
		p = "clean_fraenkel_square_free_traces"
		return FraenkelSquaresSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 85,
			Streams: []TraceStream{
				// Square-free Zimin/Thue-Morse inspired clean trace spans!
				{StreamID: "ingress_span_a", Symbols: "abacabadabacabae", Severity: "info", Weight: 10},
				{StreamID: "worker_span_b", Symbols: "abcabacbcabcbabc", Severity: "info", Weight: 10},
				{StreamID: "vault_span_c", Symbols: "pqrstuvwx_yz01234", Severity: "info", Weight: 10},
			},
		}
	}
}

// ScanFraenkelSquares executes Wave 90 (583rd) Fraenkel-Simpson Three-Squares Prefix Lemma & Ilie bound certification.
func ScanFraenkelSquares(spec FraenkelSquaresSpec) (*FraenkelSquaresReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "fraenkelsquares-v94"
	}
	if len(spec.Streams) == 0 || spec.AnomalyScoreCap <= 0 {
		return nil, ErrInvalidSquaresSpec
	}

	var (
		audits          = make([]FraenkelStreamAudit, 0, len(spec.Streams))
		totalN          int
		totalAllSq      int
		totalPrimSq     int
		maxRightmostAny int
		cascadeStreams  int
		warnStreams     int
		critStreams     int
		anomalyScore    int
		lemmaAllOK      = true
		ilieAllOK       = true
		oracleAllOK     = true
	)

	for _, st := range spec.Streams {
		raw := []byte(st.Symbols)
		n := len(raw)
		if n < 2 {
			return nil, ErrInvalidSquaresSpec
		}

		allSq, primSq, maxRight := analyzeRightmostSquares(raw)
		orcAll, orcPrim := naiveDistinctSquaresOracle(raw)

		ilieCap := 2*n - 2
		// Fraenkel & Simpson (1998): at most 2 distinct squares can have their rightmost occurrence at any index i!
		lemmaOK := maxRight <= 2
		ilieOK := allSq <= ilieCap
		orcOK := allSq == orcAll && primSq == orcPrim

		if !lemmaOK {
			lemmaAllOK = false
		}
		if !ilieOK {
			ilieAllOK = false
		}
		if !orcOK {
			oracleAllOK = false
		}

		if maxRight > maxRightmostAny {
			maxRightmostAny = maxRight
		}

		density := math.Round((float64(allSq)/float64(n))*10000) / 10000
		cascade := allSq >= 5 || maxRight >= 2
		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		if cascade {
			cascadeStreams++
			if sev == "critical" {
				critStreams++
				anomalyScore += st.Weight
			} else {
				warnStreams++
				anomalyScore += st.Weight / 2
			}
		} else if allSq > 0 && sev == "warn" {
			warnStreams++
			anomalyScore += st.Weight
		}

		totalN += n
		totalAllSq += allSq
		totalPrimSq += primSq

		audits = append(audits, FraenkelStreamAudit{
			StreamID:                       st.StreamID,
			LengthN:                        n,
			Severity:                       st.Severity,
			TotalDistinctSquares:           allSq,
			DistinctPrimitiveSquares:       primSq,
			MaxRightmostSquaresAtSinglePos: maxRight,
			TightUpperBoundTwoNMinusTwo:    ilieCap,
			SquareDensityRatio:             density,
			ThreeSquaresPrefixLemmaOK:      lemmaOK,
			IlieTwoNMinusTwoBoundOK:        ilieOK,
			OracleExactMatchOK:             orcOK,
			SquareCascadeTriggered:         cascade,
		})
	}

	utilPct := math.Round((float64(anomalyScore)/float64(spec.AnomalyScoreCap))*10000) / 100
	clampedRing := int(math.Round(math.Min(100, math.Max(0, utilPct))))

	verdict := "CLEAN"
	gateSafe := false
	health := 100
	var diag string
	if !lemmaAllOK || !ilieAllOK || !oracleAllOK || critStreams > 0 || anomalyScore > spec.AnomalyScoreCap {
		verdict = "SQUARE_CASCADE_BREACH"
		gateSafe = false
		health = max(14, 100-min(86, anomalyScore))
		diag = fmt.Sprintf("FraenkelSquares(583rd) cascade breach on %s: squares=%d maxRightmost=%d<=2 score=%d/%d",
			name, totalAllSq, maxRightmostAny, anomalyScore, spec.AnomalyScoreCap)
	} else if warnStreams > 0 {
		verdict = "MILD_TANDEM_DRIFT"
		gateSafe = true
		health = max(70, 100-anomalyScore)
		diag = fmt.Sprintf("FraenkelSquares(583rd) mild tandem drift on %s: squares=%d prim=%d maxRightmost=%d<=2",
			name, totalAllSq, totalPrimSq, maxRightmostAny)
	} else {
		verdict = "CLEAN"
		gateSafe = true
		health = 100
		diag = fmt.Sprintf("FraenkelSquares(583rd) certified %d streams (%dB): squares=%d<=2N-2, maxRightmostAtPos=%d<=2",
			len(spec.Streams), totalN, totalAllSq, maxRightmostAny)
	}

	canon := fmt.Sprintf("fraenkelsquares:583|%s|%s|%d|%d|%d|%d|%d|%v|%v|%v|%s",
		name, spec.Preset, totalN, totalAllSq, totalPrimSq, maxRightmostAny, anomalyScore,
		lemmaAllOK, ilieAllOK, oracleAllOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &FraenkelSquaresReport{
		ScanID:                        "frk_" + digest[:12],
		PrimitiveOrdinal:              PrimitiveOrdinal,
		ScannerName:                   name,
		Preset:                        spec.Preset,
		StreamsCount:                  len(spec.Streams),
		TotalTraceBytesN:              totalN,
		TotalDistinctSquares:          totalAllSq,
		TotalDistinctPrimitiveSquares: totalPrimSq,
		MaxRightmostAtAnyPosition:     maxRightmostAny,
		TriggeredCascadeStreams:       cascadeStreams,
		WarnStreamsCount:              warnStreams,
		CriticalStreamsCount:          critStreams,
		WeightedAnomalyScore:          anomalyScore,
		AnomalyScoreCap:               spec.AnomalyScoreCap,
		ScoreUtilizationPct:           utilPct,
		ClampedScoreRingPct:           clampedRing,
		HealthScorePct:                health,
		ThreeSquaresLemmaAllOK:        lemmaAllOK,
		IlieBoundAllOK:                ilieAllOK,
		OracleExactAllOK:              oracleAllOK,
		Diagnostic:                    diag,
		StreamAudits:                  audits,
		Verdict:                       verdict,
		GateFraenkelSquaresSafe:       gateSafe,
		ProofDigestSHA256:             digest,
	}, nil
}
