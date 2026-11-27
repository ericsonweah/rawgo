// Package mainlorentzsquares implements M. G. Main & R. J. Lorentz's
// (Journal of Algorithms 5(3):422-434, 1984, "An O(n log n) algorithm for finding
// all repetitions in a string") Divide-and-Conquer Forward/Backward Z-Function
// Longest-Common-Extension (LCE) All-Tandem-Repeats & Thue Square-Free Telemetry
// Verifier as RawGo's 591st standalone zero-dependency primitive.
//
// Key mathematical guarantees verified on every run:
//  1. Disjoint Left/Right LCE Decomposition: Every tandem repeat S[s..s+2p-1] crossing
//     midpoint m = (l + r)/2 is emitted once and only once in O(r - l) time via four
//     sentinel-free Z-function arrays (rev(u), v+u, rev(u)+rev(v), v) as compact blocks
//     (Period p, StartMin, StartMax).
//  2. Thue (1906) Square-Freeness & Exact Tandem Count: Total block count is O(n log n),
//     zero blocks certifies exact square-freeness over Sigma, and expanding blocks yields
//     the exact set of all tandem repeats without duplicates.
//  3. Exact Brute-Force Oracle Agreement: Verified identically against an independent
//     O(n^3) tandem-repeat oracle.
package mainlorentzsquares

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks mainlorentzsquares as RawGo's 591st standalone primitive.
const PrimitiveOrdinal = 591

// RepetitionBlock represents a contiguous family of tandem repeats of length 2*Period
// starting at every offset s in [StartMin .. StartMax] inclusive.
type RepetitionBlock struct {
	Period   int `json:"period"`
	StartMin int `json:"start_min"`
	StartMax int `json:"start_max"`
}

// TandemSquare represents an individual square S[Start .. Start+2*HalfLen-1].
type TandemSquare struct {
	Start   int `json:"start"`
	HalfLen int `json:"half_len"`
}

// TelemetryStream configures one distributed trace / event token stream audited by Main-Lorentz.
type TelemetryStream struct {
	StreamID string `json:"stream_id"`
	Trace    string `json:"trace"`
	Severity string `json:"severity"` // "nominal", "drift_warn", "storm_critical"
}

// MainLorentzSquaresSpec configures a Wave 92 (591st) Main-Lorentz All-Tandem-Repeats telemetry scan.
type MainLorentzSquaresSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	AnomalyScoreCap float64           `json:"anomaly_score_cap"`
	Streams         []TelemetryStream `json:"streams"`
}

// StreamSquareAudit captures per-stream Main-Lorentz LCE blocks, square-freeness, and oracle checks.
type StreamSquareAudit struct {
	StreamID               string `json:"stream_id"`
	LengthN                int    `json:"length_n"`
	Severity               string `json:"severity"`
	RepetitionBlocksCount  int    `json:"repetition_blocks_count"`
	TotalTandemSquares     int    `json:"total_tandem_squares"`
	PrimitiveRootedSquares int    `json:"primitive_rooted_squares"`
	LongestSquareLen2P     int    `json:"longest_square_len_2p"`
	ZCellsEvaluated        int    `json:"z_cells_evaluated"`
	ThueSquareFree         bool   `json:"thue_square_free"`
	NLogNBlockBoundOK      bool   `json:"n_log_n_block_bound_ok"`
	DisjointNoDuplicatesOK bool   `json:"disjoint_no_duplicates_ok"`
	OracleExactMatchOK     bool   `json:"oracle_exact_match_ok"`
	SquareStormTriggered   bool   `json:"square_storm_triggered"`
}

// MainLorentzSquaresReport summarizes a Wave 92 (591st) Main-Lorentz All-Repetitions telemetry audit.
type MainLorentzSquaresReport struct {
	ScanID                     string              `json:"scan_id"`
	PrimitiveOrdinal           int                 `json:"primitive_ordinal"`
	ScannerName                string              `json:"scanner_name"`
	Preset                     string              `json:"preset"`
	StreamsCount               int                 `json:"streams_count"`
	TotalTraceBytesN           int                 `json:"total_trace_bytes_n"`
	TotalRepetitionBlocks      int                 `json:"total_repetition_blocks"`
	TotalTandemSquares         int                 `json:"total_tandem_squares"`
	TotalPrimitiveSquares      int                 `json:"total_primitive_squares"`
	SquareFreeStreamsCount     int                 `json:"square_free_streams_count"`
	LongestSquareObserved2P    int                 `json:"longest_square_observed_2p"`
	TriggeredStormStreams      int                 `json:"triggered_storm_streams"`
	WarnStreamsCount           int                 `json:"warn_streams_count"`
	CriticalStreamsCount       int                 `json:"critical_streams_count"`
	WeightedAnomalyScore       float64             `json:"weighted_anomaly_score"`
	AnomalyScoreCap            float64             `json:"anomaly_score_cap"`
	ScoreUtilizationPct        float64             `json:"score_utilization_pct"`
	ClampedAssurancePct        int                 `json:"clamped_assurance_pct"`
	HealthScorePct             int                 `json:"health_score_pct"`
	NLogNBlockBoundAllOK       bool                `json:"n_log_n_block_bound_all_ok"`
	DisjointNoDuplicatesAllOK  bool                `json:"disjoint_no_duplicates_all_ok"`
	OracleExactAllOK           bool                `json:"oracle_exact_all_ok"`
	StreamAudits               []StreamSquareAudit `json:"stream_audits"`
	Diagnostic                 string              `json:"diagnostic"`
	Verdict                    string              `json:"verdict"`
	GateMainLorentzSquaresSafe bool                `json:"gate_main_lorentz_squares_safe"`
	ProofDigestSHA256          string              `json:"proof_digest_sha256"`
}

func computeZFunction(b []byte) []int {
	n := len(b)
	z := make([]int, n)
	if n == 0 {
		return z
	}
	z[0] = n
	l, r := 0, 0
	for i := 1; i < n; i++ {
		zi := 0
		if i <= r {
			zi = z[i-l]
			if i+zi-1 > r {
				zi = r - i + 1
			}
		}
		for i+zi < n && b[zi] == b[i+zi] {
			zi++
		}
		if i+zi-1 > r {
			l = i
			r = i + zi - 1
		}
		z[i] = zi
	}
	return z
}

func reverseBytes(b []byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[len(b)-1-i] = b[i]
	}
	return out
}

func zAt(z []int, idx int) int {
	if idx < 0 || idx >= len(z) {
		return 0
	}
	return z[idx]
}

// FindMainLorentzBlocks computes all tandem-repeat blocks in s[0..n-1] in O(n log n) time
// using Main & Lorentz's (1984) sentinel-free divide-and-conquer Z-function LCE recursion.
func FindMainLorentzBlocks(s []byte) ([]RepetitionBlock, int) {
	var blocks []RepetitionBlock
	zCells := 0

	var rec func(l, r int)
	rec = func(l, r int) {
		if r-l < 2 {
			return
		}
		mid := (l + r) / 2
		rec(l, mid)
		rec(mid, r)

		u := s[l:mid]
		v := s[mid:r]
		n1 := len(u)
		n2 := len(v)

		ru := reverseBytes(u)
		rv := reverseBytes(v)

		vu := make([]byte, 0, n2+n1)
		vu = append(vu, v...)
		vu = append(vu, u...)

		rurv := make([]byte, 0, n1+n2)
		rurv = append(rurv, ru...)
		rurv = append(rurv, rv...)

		zRU := computeZFunction(ru)
		zVU := computeZFunction(vu)
		zRURV := computeZFunction(rurv)
		zV := computeZFunction(v)
		zCells += len(zRU) + len(zVU) + len(zRURV) + len(zV)

		// Case L: crossing squares with s <= mid - p (1 <= p <= n1).
		for p := 1; p <= n1; p++ {
			q := n1 - p
			k1 := 0
			if p < n1 {
				k1 = zAt(zRU, p)
			}
			k2 := zAt(zVU, n2+q)
			if k2 > n2 {
				k2 = n2
			}
			if k2 > p {
				k2 = p
			}
			if k2 < 1 {
				continue
			}
			d1Min := p - k2
			if d1Min < 0 {
				d1Min = 0
			}
			d1Max := k1
			if p-1 < d1Max {
				d1Max = p - 1
			}
			if d1Min <= d1Max {
				blocks = append(blocks, RepetitionBlock{
					Period:   p,
					StartMin: l + (n1 - p - d1Max),
					StartMax: l + (n1 - p - d1Min),
				})
			}
		}

		// Case R: crossing squares with mid - p + 1 <= s <= mid - 1 (2 <= p <= n2).
		for p := 2; p <= n2; p++ {
			k1 := zAt(zRURV, n1+(n2-p))
			if k1 > n1 {
				k1 = n1
			}
			if k1 > p {
				k1 = p
			}
			k2 := 0
			if p < n2 {
				k2 = zAt(zV, p)
			}
			d1Min := p - k2
			if d1Min < 1 {
				d1Min = 1
			}
			d1Max := k1
			if p-1 < d1Max {
				d1Max = p - 1
			}
			if d1Min <= d1Max {
				blocks = append(blocks, RepetitionBlock{
					Period:   p,
					StartMin: mid - d1Max,
					StartMax: mid - d1Min,
				})
			}
		}
	}

	rec(0, len(s))
	return blocks, zCells
}

func isPrimitiveWord(w []byte) bool {
	m := len(w)
	if m <= 1 {
		return m == 1
	}
	for p := 1; p <= m/2; p++ {
		if m%p != 0 {
			continue
		}
		periodic := true
		for i := p; i < m; i++ {
			if w[i] != w[i-p] {
				periodic = false
				break
			}
		}
		if periodic {
			return false
		}
	}
	return true
}

// ExpandBlocksToSquares expands Main-Lorentz blocks into sorted TandemSquares and reports
// whether all emitted (Start, HalfLen) pairs were strictly disjoint (no duplicates).
func ExpandBlocksToSquares(blocks []RepetitionBlock) ([]TandemSquare, bool) {
	total := 0
	for _, b := range blocks {
		total += b.StartMax - b.StartMin + 1
	}
	out := make([]TandemSquare, 0, total)
	for _, b := range blocks {
		for st := b.StartMin; st <= b.StartMax; st++ {
			out = append(out, TandemSquare{Start: st, HalfLen: b.Period})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		return out[i].HalfLen < out[j].HalfLen
	})
	disjoint := true
	for i := 1; i < len(out); i++ {
		if out[i] == out[i-1] {
			disjoint = false
			break
		}
	}
	return out, disjoint
}

// BruteForceSquaresOracle enumerates all tandem repeats S[i..i+2p-1] by independent O(n^3) scan.
func BruteForceSquaresOracle(s []byte) []TandemSquare {
	n := len(s)
	var out []TandemSquare
	for start := 0; start < n; start++ {
		for p := 1; start+2*p <= n; p++ {
			eq := true
			for k := 0; k < p; k++ {
				if s[start+k] != s[start+p+k] {
					eq = false
					break
				}
			}
			if eq {
				out = append(out, TandemSquare{Start: start, HalfLen: p})
			}
		}
	}
	return out
}

// PresetMainLorentzSquaresSpec returns deterministic Wave 92 (591st) telemetry presets.
func PresetMainLorentzSquaresSpec(preset, scannerName string) MainLorentzSquaresSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "main-lorentz-squares-591"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_main_lorentz_square_free_traces"
	}
	// Note: "abcacbabcabacbcabacabcbabcacba" is a classical Leech/Thue ternary square-free word!
	switch p {
	case "drift_main_lorentz_tandem_warn":
		return MainLorentzSquaresSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 35.0,
			Streams: []TelemetryStream{
				{StreamID: "span-ingress-thue-free", Trace: "acbcabacabcbabcacbabcbacbcabac", Severity: "nominal"},
				{StreamID: "span-retry-double-echo", Trace: "abcbacbcabretryretryabcbac", Severity: "drift_warn"},
				{StreamID: "span-db-pool-handoff", Trace: "bacbcabacabcbabcacbabcbacbcaba", Severity: "nominal"},
			},
		}
	case "storm_main_lorentz_square_critical":
		return MainLorentzSquaresSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 35.0,
			Streams: []TelemetryStream{
				{StreamID: "span-ingress-thue-free", Trace: "acbcabacabcbabcacbabcbacbcabac", Severity: "nominal"},
				{StreamID: "span-queue-retry-loop", Trace: "abacabadabacabaretryretryretry", Severity: "drift_warn"},
				{StreamID: "span-lock-convoy-storm", Trace: "locklocklocklocklocklocklock", Severity: "storm_critical"},
			},
		}
	default:
		return MainLorentzSquaresSpec{
			ScannerName:     name,
			Preset:          "clean_main_lorentz_square_free_traces",
			AnomalyScoreCap: 35.0,
			Streams: []TelemetryStream{
				{StreamID: "span-ingress-thue-01", Trace: "cbacbcabacabcbabcacbabcbacbcab", Severity: "nominal"},
				{StreamID: "span-worker-thue-02", Trace: "acbcabacabcbabcacbabcbacbcabac", Severity: "nominal"},
				{StreamID: "span-storage-thue-03", Trace: "bacbcabacabcbabcacbabcbacbcaba", Severity: "nominal"},
			},
		}
	}
}

// ScanMainLorentzSquares executes Main & Lorentz's (591st) O(n log n) tandem-repeat & square-free audit.
func ScanMainLorentzSquares(spec MainLorentzSquaresSpec) (*MainLorentzSquaresReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("mainlorentzsquares: at least one telemetry stream is required")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "main-lorentz-squares-591"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 {
		capScore = 35.0
	}

	audits := make([]StreamSquareAudit, 0, len(spec.Streams))
	totalN := 0
	totalBlocks := 0
	totalSquares := 0
	totalPrimSquares := 0
	squareFreeStreams := 0
	longest2P := 0
	stormCount := 0
	warnCount := 0
	critCount := 0
	anomalyScore := 0.0

	boundAllOK := true
	disjointAllOK := true
	oracleAllOK := true

	for _, st := range spec.Streams {
		raw := []byte(st.Trace)
		n := len(raw)
		if n < 2 {
			return nil, fmt.Errorf("mainlorentzsquares stream %q: trace length must be >= 2", st.StreamID)
		}
		blocks, zCells := FindMainLorentzBlocks(raw)
		squares, disjointOK := ExpandBlocksToSquares(blocks)
		oracle := BruteForceSquaresOracle(raw)

		exactOK := len(squares) == len(oracle)
		if exactOK {
			for i := range squares {
				if squares[i] != oracle[i] {
					exactOK = false
					break
				}
			}
		}

		primCnt := 0
		max2P := 0
		for _, sq := range squares {
			if 2*sq.HalfLen > max2P {
				max2P = 2 * sq.HalfLen
			}
			if isPrimitiveWord(raw[sq.Start : sq.Start+sq.HalfLen]) {
				primCnt++
			}
		}
		if max2P > longest2P {
			longest2P = max2P
		}

		// Upper bound on Main-Lorentz crossing blocks: <= 2 * n * ceil(log2(n)+1).
		blockCap := 2 * n * (int(math.Ceil(math.Log2(float64(n)))) + 1)
		nlognOK := len(blocks) <= blockCap
		sqFree := len(blocks) == 0
		if sqFree {
			squareFreeStreams++
		}

		storm := len(squares) >= 6 || st.Severity == "storm_critical" && len(squares) > 0
		if storm {
			stormCount++
		}
		switch st.Severity {
		case "drift_warn":
			if len(squares) > 0 {
				warnCount++
				anomalyScore += float64(len(squares)) * 3.5
			}
		case "storm_critical":
			if len(squares) > 0 {
				critCount++
				anomalyScore += float64(len(squares)) * 4.5
			}
		default:
			anomalyScore += float64(len(squares)) * 1.5
		}

		boundAllOK = boundAllOK && nlognOK
		disjointAllOK = disjointAllOK && disjointOK
		oracleAllOK = oracleAllOK && exactOK

		totalN += n
		totalBlocks += len(blocks)
		totalSquares += len(squares)
		totalPrimSquares += primCnt

		audits = append(audits, StreamSquareAudit{
			StreamID:               st.StreamID,
			LengthN:                n,
			Severity:               st.Severity,
			RepetitionBlocksCount:  len(blocks),
			TotalTandemSquares:     len(squares),
			PrimitiveRootedSquares: primCnt,
			LongestSquareLen2P:     max2P,
			ZCellsEvaluated:        zCells,
			ThueSquareFree:         sqFree,
			NLogNBlockBoundOK:      nlognOK,
			DisjointNoDuplicatesOK: disjointOK,
			OracleExactMatchOK:     exactOK,
			SquareStormTriggered:   storm,
		})
	}

	utilPct := anomalyScore * 100.0 / capScore
	health := 99
	verdict := "MAIN_LORENTZ_SQUARE_FREE_HEALTHY"
	gateSafe := boundAllOK && disjointAllOK && oracleAllOK && critCount == 0 && warnCount == 0 && anomalyScore <= capScore
	if !boundAllOK || !disjointAllOK || !oracleAllOK || critCount > 0 || anomalyScore > capScore {
		verdict = "MAIN_LORENTZ_TANDEM_STORM"
		health = 27
		gateSafe = false
	} else if warnCount > 0 || totalSquares > 0 {
		verdict = "MAIN_LORENTZ_TANDEM_WARN"
		health = 72
		gateSafe = false
	}

	diag := fmt.Sprintf("Main-Lorentz(591st) audited %d streams (%dB): %d LCE blocks, %d tandem squares (%d primitive), %d/%d Thue square-free, anomaly=%.1f/%.1f",
		len(audits), totalN, totalBlocks, totalSquares, totalPrimSquares, squareFreeStreams, len(audits), anomalyScore, capScore)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "mainlorentzsquares-591|%s|%s|%d|%d|%d|%s|%t",
		name, preset, totalN, totalBlocks, totalSquares, verdict, gateSafe)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%t:%t:%t",
			a.StreamID, a.RepetitionBlocksCount, a.TotalTandemSquares, a.ThueSquareFree, a.DisjointNoDuplicatesOK, a.OracleExactMatchOK)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &MainLorentzSquaresReport{
		ScanID:                     "mls_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		ScannerName:                name,
		Preset:                     preset,
		StreamsCount:               len(audits),
		TotalTraceBytesN:           totalN,
		TotalRepetitionBlocks:      totalBlocks,
		TotalTandemSquares:         totalSquares,
		TotalPrimitiveSquares:      totalPrimSquares,
		SquareFreeStreamsCount:     squareFreeStreams,
		LongestSquareObserved2P:    longest2P,
		TriggeredStormStreams:      stormCount,
		WarnStreamsCount:           warnCount,
		CriticalStreamsCount:       critCount,
		WeightedAnomalyScore:       anomalyScore,
		AnomalyScoreCap:            capScore,
		ScoreUtilizationPct:        utilPct,
		ClampedAssurancePct:        health,
		HealthScorePct:             health,
		NLogNBlockBoundAllOK:       boundAllOK,
		DisjointNoDuplicatesAllOK:  disjointAllOK,
		OracleExactAllOK:           oracleAllOK,
		StreamAudits:               audits,
		Diagnostic:                 diag,
		Verdict:                    verdict,
		GateMainLorentzSquaresSafe: gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
