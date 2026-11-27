// Package iliopoulosruns implements the Crochemore-Iliopoulos-Kubica-Radoszewski-Rytter-Waleń
// (J. Discrete Algorithms 25:14-21, 2014 / Theoret. Comput. Sci. 412(27):2931-2941, 2011)
// Three-Squares Lemma (|u1| + |u2| <= |u3|) & Prefix-Normal Maximal Runs Factorizer
// (571st standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package iliopoulosruns

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks iliopoulosruns as the 571st standalone RawGo primitive.
const PrimitiveOrdinal = 571

// ErrInvalidRunsSpec is returned when a trace specification is malformed.
var ErrInvalidRunsSpec = errors.New("iliopoulosruns: invalid runs trace specification")

// TraceStream configures a symbolic observability span sequence.
type TraceStream struct {
	StreamID string `json:"stream_id"`
	Symbols  string `json:"symbols"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// IliopoulosRunsSpec configures a Wave 87 (571st) Three-Squares & Prefix-Normal Runs scan.
type IliopoulosRunsSpec struct {
	ScannerName     string        `json:"scanner_name"`
	Preset          string        `json:"preset"`
	AnomalyScoreCap int           `json:"anomaly_score_cap"`
	Streams         []TraceStream `json:"streams"`
}

// IliopoulosStreamAudit records per-stream Three-Squares, Prefix-Normal, and Maximal-Runs invariants.
type IliopoulosStreamAudit struct {
	StreamID                       string  `json:"stream_id"`
	LengthN                        int     `json:"length_n"`
	Severity                       string  `json:"severity"`
	CoStartingPrimitiveSquaresMax  int     `json:"co_starting_primitive_squares_max"`
	ThreeSquaresTriplesChecked     int     `json:"three_squares_triples_checked"`
	MaximalRunsCount               int     `json:"maximal_runs_count"`
	MaxRunExponent                 float64 `json:"max_run_exponent"`
	PrefixNormalDominantDensityPct float64 `json:"prefix_normal_dominant_density_pct"`
	ThreeSquaresLemmaAllOK         bool    `json:"three_squares_lemma_all_ok"`
	RunsLessThanNOK                bool    `json:"runs_less_than_n_ok"`
	PrefixNormalEnvelopeMonotoneOK bool    `json:"prefix_normal_envelope_monotone_ok"`
	OracleExactMatchOK             bool    `json:"oracle_exact_match_ok"`
	StormTriggered                 bool    `json:"storm_triggered"`
}

// IliopoulosRunsReport summarizes a certified Wave 87 (571st) Three-Squares & Prefix-Normal Runs scan.
type IliopoulosRunsReport struct {
	ScanID                        string                  `json:"scan_id"`
	PrimitiveOrdinal              int                     `json:"primitive_ordinal"`
	ScannerName                   string                  `json:"scanner_name"`
	Preset                        string                  `json:"preset"`
	StreamsCount                  int                     `json:"streams_count"`
	TotalTraceBytesN              int                     `json:"total_trace_bytes_n"`
	TotalThreeSquaresTriples      int                     `json:"total_three_squares_triples"`
	MaxCoStartingPrimitiveSquares int                     `json:"max_co_starting_primitive_squares"`
	TotalMaximalRuns              int                     `json:"total_maximal_runs"`
	MaxObservedExponent           float64                 `json:"max_observed_exponent"`
	TriggeredStormStreams         int                     `json:"triggered_storm_streams"`
	WarnStreamsCount              int                     `json:"warn_streams_count"`
	CriticalStreamsCount          int                     `json:"critical_streams_count"`
	WeightedAnomalyScore          int                     `json:"weighted_anomaly_score"`
	AnomalyScoreCap               int                     `json:"anomaly_score_cap"`
	ScoreUtilizationPct           float64                 `json:"score_utilization_pct"`
	ClampedScoreRingPct           int                     `json:"clamped_score_ring_pct"`
	HealthScorePct                int                     `json:"health_score_pct"`
	ThreeSquaresLemmaAllOK        bool                    `json:"three_squares_lemma_all_ok"`
	RunsLessThanNAllOK            bool                    `json:"runs_less_than_n_all_ok"`
	PrefixNormalMonotoneAllOK     bool                    `json:"prefix_normal_monotone_all_ok"`
	BruteForceOracleExactAllOK    bool                    `json:"brute_force_oracle_exact_all_ok"`
	Diagnostic                    string                  `json:"diagnostic"`
	StreamAudits                  []IliopoulosStreamAudit `json:"stream_audits"`
	Verdict                       string                  `json:"verdict"`
	GateIliopoulosRunsSafe        bool                    `json:"gate_iliopoulos_runs_safe"`
	ProofDigestSHA256             string                  `json:"proof_digest_sha256"`
}

// maximalRun represents an exact maximal periodicity W[l..r] with minimal period p and length >= 2p.
type maximalRun struct {
	l, r, p int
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

func zFunction(s []byte) []int {
	n := len(s)
	z := make([]int, n)
	z[0] = n
	l, r := 0, 0
	for i := 1; i < n; i++ {
		if i < r {
			z[i] = min(r-i, z[i-l])
		}
		for i+z[i] < n && s[z[i]] == s[i+z[i]] {
			z[i]++
		}
		if i+z[i] > r {
			l = i
			r = i + z[i]
		}
	}
	return z
}

// extractMaximalRunsViaZAndThreeSquares extracts all maximal runs in W using Z-extension
// anchored on primitive prefix squares and verifies the Three-Squares Lemma at every index i.
func extractMaximalRunsViaZAndThreeSquares(w []byte) ([]maximalRun, int, int, bool) {
	n := len(w)
	maxCoSq := 0
	triples := 0
	lemmaOK := true

	seen := make(map[[3]int]struct{})
	var runs []maximalRun

	for i := 0; i < n; i++ {
		suf := w[i:]
		z := zFunction(suf)
		var primRoots []int
		for p := 1; 2*p <= len(suf); p++ {
			if z[p] >= p && isPrimitiveWord(suf[:p]) {
				primRoots = append(primRoots, p)
			}
		}
		if len(primRoots) > maxCoSq {
			maxCoSq = len(primRoots)
		}
		// Three-Squares Lemma (Crochemore & Rytter 1995 / Iliopoulos et al.):
		// For any three primitive squares u1^2, u2^2, u3^2 starting at i with |u1| < |u2| < |u3|,
		// |u1| + |u2| <= |u3|!
		for a := 0; a+2 < len(primRoots); a++ {
			for b := a + 1; b+1 < len(primRoots); b++ {
				for c := b + 1; c < len(primRoots); c++ {
					triples++
					if primRoots[a]+primRoots[b] > primRoots[c] {
						lemmaOK = false
					}
				}
			}
		}

		// Extend each primitive square w[i : i+2p] maximally left and right to obtain its canonical run
		for _, p := range primRoots {
			l := i
			for l > 0 && w[l-1] == w[l-1+p] {
				l--
			}
			r := i + p + z[p] - 1
			if r-l+1 >= 2*p {
				// Verify p is minimal period of w[l : r+1]
				minP := exactSmallestPeriod(w[l : r+1])
				if minP == p {
					key := [3]int{l, r, p}
					if _, dup := seen[key]; !dup {
						seen[key] = struct{}{}
						runs = append(runs, maximalRun{l: l, r: r, p: p})
					}
				}
			}
		}
	}

	sortRuns(runs)
	return runs, maxCoSq, triples, lemmaOK
}

func exactSmallestPeriod(s []byte) int {
	n := len(s)
	for p := 1; p <= n; p++ {
		ok := true
		for i := 0; i+p < n; i++ {
			if s[i] != s[i+p] {
				ok = false
				break
			}
		}
		if ok {
			return p
		}
	}
	return n
}

func naiveRunsOracle(w []byte) []maximalRun {
	n := len(w)
	var out []maximalRun
	for l := 0; l < n; l++ {
		for r := l + 1; r < n; r++ {
			sub := w[l : r+1]
			p := exactSmallestPeriod(sub)
			if len(sub) < 2*p {
				continue
			}
			// Left maximality
			if l > 0 && w[l-1] == w[l-1+p] {
				continue
			}
			// Right maximality
			if r+1 < n && w[r+1] == w[r+1-p] {
				continue
			}
			out = append(out, maximalRun{l: l, r: r, p: p})
		}
	}
	sortRuns(out)
	return out
}

func sortRuns(rs []maximalRun) {
	for i := 1; i < len(rs); i++ {
		cur := rs[i]
		j := i - 1
		for j >= 0 && (rs[j].l > cur.l || (rs[j].l == cur.l && (rs[j].r > cur.r || (rs[j].r == cur.r && rs[j].p > cur.p)))) {
			rs[j+1] = rs[j]
			j--
		}
		rs[j+1] = cur
	}
}

func equalRuns(a, b []maximalRun) bool {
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

// prefixNormalEnvelope computes F_dom(k) = max_{0 <= i <= n-k} count_dom(w[i : i+k]) for k = 1..n,
// verifying non-decreasing monotonicity F_dom(k) <= F_dom(k+1) <= F_dom(k)+1 and returning peak density %.
func prefixNormalEnvelope(w []byte) (bool, float64) {
	n := len(w)
	if n == 0 {
		return true, 0
	}
	var freq [256]int
	dom := w[0]
	for _, b := range w {
		freq[b]++
		if freq[b] > freq[dom] {
			dom = b
		}
	}
	pref := make([]int, n+1)
	for i, b := range w {
		pref[i+1] = pref[i]
		if b == dom {
			pref[i+1]++
		}
	}
	prevF := 0
	monotoneOK := true
	for k := 1; k <= n; k++ {
		fk := 0
		for i := 0; i+k <= n; i++ {
			if c := pref[i+k] - pref[i]; c > fk {
				fk = c
			}
		}
		if fk < prevF || fk > prevF+1 {
			monotoneOK = false
		}
		prevF = fk
	}
	densityPct := math.Round((float64(freq[dom])/float64(n))*10000) / 100
	return monotoneOK, densityPct
}

func permuteTernary(s string, shift int) string {
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'c' {
			out[i] = byte('a' + (int(c-'a')+shift)%3)
		} else {
			out[i] = c
		}
	}
	return string(out)
}

// PresetIliopoulosRunsSpec returns canonical deterministic presets for Wave 87 (571st).
func PresetIliopoulosRunsSpec(preset, scannerName string) IliopoulosRunsSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "iliopoulosruns-v91"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_iliopoulos_threesquares_traces"
	}

	// Square-free Hall-Thue ternary sequence & cyclic alphabet isomorphisms (0 squares, 0 runs)
	const hallThue0 = "cabcbacbcacbacabcbabcacba"
	hallThue1 := permuteTernary(hallThue0, 1)
	hallThue2 := permuteTernary(hallThue0, 2)

	switch p {
	case "warn_iliopoulos_threesquares_drift":
		return IliopoulosRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 100,
			Streams: []TraceStream{
				{StreamID: "edge_proxy_spans", Symbols: hallThue0, Severity: "info", Weight: 10},
				{StreamID: "retry_backoff_spans", Symbols: "cabcbacbcacba" + "abcabcabc" + "cab", Severity: "warn", Weight: 35},
				{StreamID: "tls_handshake_spans", Symbols: hallThue2, Severity: "info", Weight: 10},
			},
		}
	case "storm_iliopoulos_threesquares_cascade":
		return IliopoulosRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 100,
			Streams: []TraceStream{
				{StreamID: "fib_cascade_spans", Symbols: "abaababaabaababaababaabaababaabaab", Severity: "critical", Weight: 65},
				{StreamID: "retry_storm_spans", Symbols: string(bytes.Repeat([]byte("ab"), 12)), Severity: "critical", Weight: 65},
				{StreamID: "edge_proxy_spans", Symbols: hallThue1, Severity: "info", Weight: 10},
			},
		}
	default:
		return IliopoulosRunsSpec{
			ScannerName:     name,
			Preset:          "clean_iliopoulos_threesquares_traces",
			AnomalyScoreCap: 100,
			Streams: []TraceStream{
				{StreamID: "edge_proxy_spans", Symbols: hallThue0, Severity: "info", Weight: 10},
				{StreamID: "worker_queue_spans", Symbols: hallThue1, Severity: "info", Weight: 10},
				{StreamID: "tls_sni_spans", Symbols: hallThue2, Severity: "info", Weight: 10},
			},
		}
	}
}

// CertifySpanThreeSquares scans a preset trace suite using IliopoulosRuns (571st).
func CertifySpanThreeSquares(preset string) (*IliopoulosRunsReport, error) {
	return ScanIliopoulosRuns(PresetIliopoulosRunsSpec(preset, "span-571-"+preset))
}

// ScanIliopoulosRuns executes the Three-Squares & Prefix-Normal Runs certifier (571st).
func ScanIliopoulosRuns(spec IliopoulosRunsSpec) (*IliopoulosRunsReport, error) {
	if strings.TrimSpace(spec.ScannerName) == "" || len(spec.Streams) == 0 || spec.AnomalyScoreCap <= 0 {
		return nil, ErrInvalidRunsSpec
	}

	audits := make([]IliopoulosStreamAudit, 0, len(spec.Streams))
	totalN := 0
	totalTriples := 0
	maxCoSq := 0
	totalRuns := 0
	maxExp := 0.0
	stormCnt := 0
	warnCnt := 0
	critCnt := 0
	score := 0

	allLemma := true
	allRunsBound := true
	allMonotone := true
	allOracle := true

	for _, st := range spec.Streams {
		w := []byte(st.Symbols)
		if strings.TrimSpace(st.StreamID) == "" || len(w) < 2 {
			return nil, ErrInvalidRunsSpec
		}
		runs, coSq, triples, lemmaOK := extractMaximalRunsViaZAndThreeSquares(w)
		want := naiveRunsOracle(w)
		oracleOK := equalRuns(runs, want)
		runsBoundOK := len(runs) < len(w)
		monoOK, domPct := prefixNormalEnvelope(w)

		streamMaxExp := 0.0
		for _, r := range runs {
			exp := float64(r.r-r.l+1) / float64(r.p)
			if exp > streamMaxExp {
				streamMaxExp = exp
			}
		}
		if streamMaxExp > maxExp {
			maxExp = streamMaxExp
		}
		if coSq > maxCoSq {
			maxCoSq = coSq
		}

		storm := len(runs) >= 6 || streamMaxExp >= 4.0
		if storm {
			stormCnt++
		}
		if len(runs) > 0 {
			switch strings.ToLower(strings.TrimSpace(st.Severity)) {
			case "critical":
				critCnt++
				score += st.Weight
			case "warn":
				warnCnt++
				score += st.Weight
			default:
				warnCnt++
				score += max(15, st.Weight)
			}
		}

		if !lemmaOK {
			allLemma = false
		}
		if !runsBoundOK {
			allRunsBound = false
		}
		if !monoOK {
			allMonotone = false
		}
		if !oracleOK {
			allOracle = false
		}

		totalN += len(w)
		totalTriples += triples
		totalRuns += len(runs)

		audits = append(audits, IliopoulosStreamAudit{
			StreamID:                       st.StreamID,
			LengthN:                        len(w),
			Severity:                       st.Severity,
			CoStartingPrimitiveSquaresMax:  coSq,
			ThreeSquaresTriplesChecked:     triples,
			MaximalRunsCount:               len(runs),
			MaxRunExponent:                 math.Round(streamMaxExp*100) / 100,
			PrefixNormalDominantDensityPct: domPct,
			ThreeSquaresLemmaAllOK:         lemmaOK,
			RunsLessThanNOK:                runsBoundOK,
			PrefixNormalEnvelopeMonotoneOK: monoOK,
			OracleExactMatchOK:             oracleOK,
			StormTriggered:                 storm,
		})
	}

	utilPct := math.Round((float64(score)/float64(spec.AnomalyScoreCap))*10000) / 100
	ringPct := int(math.Round(math.Min(100, math.Max(6, utilPct))))
	if score == 0 {
		ringPct = 100
	}

	verdict := "PASS"
	gateSafe := true
	health := 100
	if !allLemma || !allRunsBound || !allMonotone || !allOracle || critCnt > 0 || stormCnt > 0 || score >= spec.AnomalyScoreCap {
		verdict = "BLOCK_ILIOPOULOSRUNS_SQUARE_STORM"
		gateSafe = false
		health = 20
	} else if warnCnt > 0 || totalRuns > 0 {
		verdict = "WARN_ILIOPOULOSRUNS_PREFIX_DRIFT"
		gateSafe = false
		health = 70
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "iliopoulosruns:571:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, totalN, totalRuns, totalTriples, score, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%v", a.StreamID, a.MaximalRunsCount, a.CoStartingPrimitiveSquaresMax, a.OracleExactMatchOK)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	diag := fmt.Sprintf(
		"IliopoulosRuns(571st) streams=%d N=%d maxCoSq=%d triples=%d runs=%d (maxExp=%.2f) verdict=%s · sha256=%s…",
		len(audits), totalN, maxCoSq, totalTriples, totalRuns, maxExp, verdict, digest[:12],
	)

	return &IliopoulosRunsReport{
		ScanID:                        "ilr_" + digest[:16],
		PrimitiveOrdinal:              PrimitiveOrdinal,
		ScannerName:                   spec.ScannerName,
		Preset:                        spec.Preset,
		StreamsCount:                  len(audits),
		TotalTraceBytesN:              totalN,
		TotalThreeSquaresTriples:      totalTriples,
		MaxCoStartingPrimitiveSquares: maxCoSq,
		TotalMaximalRuns:              totalRuns,
		MaxObservedExponent:           math.Round(maxExp*100) / 100,
		TriggeredStormStreams:         stormCnt,
		WarnStreamsCount:              warnCnt,
		CriticalStreamsCount:          critCnt,
		WeightedAnomalyScore:          score,
		AnomalyScoreCap:               spec.AnomalyScoreCap,
		ScoreUtilizationPct:           utilPct,
		ClampedScoreRingPct:           ringPct,
		HealthScorePct:                health,
		ThreeSquaresLemmaAllOK:        allLemma,
		RunsLessThanNAllOK:            allRunsBound,
		PrefixNormalMonotoneAllOK:     allMonotone,
		BruteForceOracleExactAllOK:    allOracle,
		Diagnostic:                    diag,
		StreamAudits:                  audits,
		Verdict:                       verdict,
		GateIliopoulosRunsSafe:        gateSafe,
		ProofDigestSHA256:             digest,
	}, nil
}
