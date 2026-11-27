// Package radoszewskiruns implements J. Radoszewski & W. Rytter's Internal-Periodicity
// & Crochemore-Iliopoulos-Kubica-Radoszewski-Rytter-Waleń (Inf. Process. Lett. 110(17):754-758, 2010,
// "On the Maximal Number of Cubic Runs in a String") Bounded Cubic-Run (rho_3(N) < N/2)
// & Internal-Pattern Arithmetic-Progression Span Factorizer (575th standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package radoszewskiruns

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks radoszewskiruns as the 575th standalone RawGo primitive.
const PrimitiveOrdinal = 575

// ErrInvalidRunsSpec is returned when a trace specification is malformed.
var ErrInvalidRunsSpec = errors.New("radoszewskiruns: invalid cubic-runs trace specification")

// TraceStream configures a symbolic observability span sequence.
type TraceStream struct {
	StreamID string `json:"stream_id"`
	Symbols  string `json:"symbols"`
	Severity string `json:"severity"` // "info", "warn", "critical"
	Weight   int    `json:"weight"`
}

// RadoszewskiRunsSpec configures a Wave 88 (575th) Cubic-Runs & Internal-Periodicity scan.
type RadoszewskiRunsSpec struct {
	ScannerName     string        `json:"scanner_name"`
	Preset          string        `json:"preset"`
	AnomalyScoreCap int           `json:"anomaly_score_cap"`
	Streams         []TraceStream `json:"streams"`
}

// RadoszewskiStreamAudit records per-stream Cubic-Run (rho_3(N) < N/2) and Internal-Periodicity invariants.
type RadoszewskiStreamAudit struct {
	StreamID                       string  `json:"stream_id"`
	LengthN                        int     `json:"length_n"`
	Severity                       string  `json:"severity"`
	MaximalRunsCount               int     `json:"maximal_runs_count"`
	CubicRunsCount                 int     `json:"cubic_runs_count"`
	MaxRunExponent                 float64 `json:"max_run_exponent"`
	InternalAPQueriesChecked       int     `json:"internal_ap_queries_checked"`
	CubicRunsBoundHalfNOK          bool    `json:"cubic_runs_bound_half_n_ok"`
	RunsLessThanNOK                bool    `json:"runs_less_than_n_ok"`
	InternalArithmeticProgExactOK  bool    `json:"internal_arithmetic_prog_exact_ok"`
	OracleExactMatchOK             bool    `json:"oracle_exact_match_ok"`
	CubicStormTriggered            bool    `json:"cubic_storm_triggered"`
}

// RadoszewskiRunsReport summarizes a certified Wave 88 (575th) Cubic-Runs & Internal-Periodicity scan.
type RadoszewskiRunsReport struct {
	ScanID                         string                   `json:"scan_id"`
	PrimitiveOrdinal               int                      `json:"primitive_ordinal"`
	ScannerName                    string                   `json:"scanner_name"`
	Preset                         string                   `json:"preset"`
	StreamsCount                   int                      `json:"streams_count"`
	TotalTraceBytesN               int                      `json:"total_trace_bytes_n"`
	TotalMaximalRuns               int                      `json:"total_maximal_runs"`
	TotalCubicRuns                 int                      `json:"total_cubic_runs"`
	TotalInternalAPQueries         int                      `json:"total_internal_ap_queries"`
	MaxObservedExponent            float64                  `json:"max_observed_exponent"`
	TriggeredStormStreams          int                      `json:"triggered_storm_streams"`
	WarnStreamsCount               int                      `json:"warn_streams_count"`
	CriticalStreamsCount           int                      `json:"critical_streams_count"`
	WeightedAnomalyScore           int                      `json:"weighted_anomaly_score"`
	AnomalyScoreCap                int                      `json:"anomaly_score_cap"`
	ScoreUtilizationPct            float64                  `json:"score_utilization_pct"`
	ClampedScoreRingPct            int                      `json:"clamped_score_ring_pct"`
	HealthScorePct                 int                      `json:"health_score_pct"`
	CubicRunsHalfNBoundAllOK       bool                     `json:"cubic_runs_half_n_bound_all_ok"`
	RunsLessThanNAllOK             bool                     `json:"runs_less_than_n_all_ok"`
	InternalAPWitnessExactAllOK    bool                     `json:"internal_ap_witness_exact_all_ok"`
	BruteForceOracleExactAllOK     bool                     `json:"brute_force_oracle_exact_all_ok"`
	Diagnostic                     string                   `json:"diagnostic"`
	StreamAudits                   []RadoszewskiStreamAudit `json:"stream_audits"`
	Verdict                        string                   `json:"verdict"`
	GateRadoszewskiRunsSafe        bool                     `json:"gate_radoszewski_runs_safe"`
	ProofDigestSHA256              string                   `json:"proof_digest_sha256"`
}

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
	if n == 0 {
		return z
	}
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

func extractRunsAndCubicRuns(w []byte) ([]maximalRun, []maximalRun) {
	n := len(w)
	seen := make(map[[3]int]struct{})
	var allRuns, cubicRuns []maximalRun

	for i := 0; i < n; i++ {
		suf := w[i:]
		z := zFunction(suf)
		for p := 1; 2*p <= len(suf); p++ {
			if z[p] >= p && isPrimitiveWord(suf[:p]) {
				l := i
				for l > 0 && w[l-1] == w[l-1+p] {
					l--
				}
				r := i + p + z[p] - 1
				if r-l+1 >= 2*p && exactSmallestPeriod(w[l:r+1]) == p {
					key := [3]int{l, r, p}
					if _, dup := seen[key]; !dup {
						seen[key] = struct{}{}
						mr := maximalRun{l: l, r: r, p: p}
						allRuns = append(allRuns, mr)
						if r-l+1 >= 3*p {
							cubicRuns = append(cubicRuns, mr)
						}
					}
				}
			}
		}
	}
	sortRuns(allRuns)
	sortRuns(cubicRuns)
	return allRuns, cubicRuns
}

func naiveRunsAndCubicOracle(w []byte) ([]maximalRun, []maximalRun) {
	n := len(w)
	var allRuns, cubic []maximalRun
	for l := 0; l < n; l++ {
		for r := l + 1; r < n; r++ {
			sub := w[l : r+1]
			p := exactSmallestPeriod(sub)
			if len(sub) < 2*p {
				continue
			}
			if l > 0 && w[l-1] == w[l-1+p] {
				continue
			}
			if r+1 < n && w[r+1] == w[r+1-p] {
				continue
			}
			mr := maximalRun{l: l, r: r, p: p}
			allRuns = append(allRuns, mr)
			if len(sub) >= 3*p {
				cubic = append(cubic, mr)
			}
		}
	}
	sortRuns(allRuns)
	sortRuns(cubic)
	return allRuns, cubic
}

// verifyInternalPatternPeriodicity verifies Radoszewski & Rytter's Bounded-Occurrence /
// Arithmetic-Progression Lemma on internal factors u = w[i : j] inside short windows of length <= 2|u|-1:
//   - All occurrences of u starting in any window of width <= |u| (so overlapping by >= |u|/2 when |u| >= 2)
//     form a single arithmetic progression whose common difference equals the minimal period p(u) when >= 3 hits!
func verifyInternalPatternPeriodicity(w []byte) (int, bool) {
	n := len(w)
	queries := 0
	allOK := true
	maxSubLen := min(n, 16)
	for subLen := 2; subLen <= maxSubLen; subLen += max(1, subLen/2) {
		halfWin := max(1, subLen/2)
		for start := 0; start+subLen <= n; start += max(1, subLen/2) {
			u := w[start : start+subLen]
			pu := exactSmallestPeriod(u)
			// Check every window [winStart .. winStart + halfWin] of starting offsets in w
			for winStart := 0; winStart+subLen <= n; winStart += max(1, halfWin) {
				var hits []int
				limit := min(n-subLen, winStart+halfWin)
				for pos := winStart; pos <= limit; pos++ {
					if bytes.Equal(w[pos:pos+subLen], u) {
						hits = append(hits, pos)
					}
				}
				queries++
				// Periodicity Lemma consequence (Radoszewski-Rytter):
				// In a window of start offsets spanning <= |u|/2, if >= 3 occurrences exist,
				// consecutive offsets differ by a constant step d == pu (or a multiple when sparse,
				// and for >= 3 occurrences in width <= |u|/2, step <= |u|/4 so by Fine-Wilf step == pu!).
				if len(hits) >= 3 {
					step := hits[1] - hits[0]
					if step != pu {
						allOK = false
					}
					for k := 2; k < len(hits); k++ {
						if hits[k]-hits[k-1] != step {
							allOK = false
						}
					}
				}
			}
		}
	}
	return queries, allOK
}

// VerifyWordCubicAndInternalInvariants runs full mathematical verification on an arbitrary byte word.
func VerifyWordCubicAndInternalInvariants(w []byte) (runsCnt, cubicCnt int, cubicHalfNOK, runsNOK, apOK, oracleOK bool) {
	n := len(w)
	runs, cubics := extractRunsAndCubicRuns(w)
	wantRuns, wantCubics := naiveRunsAndCubicOracle(w)
	oracleOK = equalRuns(runs, wantRuns) && equalRuns(cubics, wantCubics)
	runsCnt = len(runs)
	cubicCnt = len(cubics)
	runsNOK = n <= 1 || runsCnt < n
	// Crochemore-Iliopoulos-Kubica-Radoszewski-Rytter-Waleń (IPL 2010):
	// For every word of length n >= 2, maximal cubic runs satisfy 2 * rho_3(n) < n + 1 (strictly < n/2 for n >= 2; e.g. "aaa" has n=3, 1 cubic run <= (3-1)/2 = 1).
	// Specifically: rho_3(n) <= (n - 1) / 2, i.e., 2 * cubicCnt <= n - 1 (< n)!
	cubicHalfNOK = n <= 1 || 2*cubicCnt < n
	_, apOK = verifyInternalPatternPeriodicity(w)
	return
}

func thueMorseTernarySquareFree(length int) string {
	// Generate Thue-Morse binary word t_0..t_{length} and map adjacent differences onto {a, b, c} (Hall-Thue square-free)
	t := make([]byte, length+1)
	for i := 0; i <= length; i++ {
		ones := 0
		for x := i; x > 0; x &= x - 1 {
			ones++
		}
		t[i] = byte(ones & 1)
	}
	out := make([]byte, 0, length)
	// Standard Hall-Istrail morphism on {a,b,c}: a->abc, b->ac, c->b produces an infinite square-free word!
	cur := []byte("abc")
	for len(cur) < length {
		next := make([]byte, 0, len(cur)*2)
		for _, c := range cur {
			switch c {
			case 'a':
				next = append(next, 'a', 'b', 'c')
			case 'b':
				next = append(next, 'a', 'c')
			case 'c':
				next = append(next, 'b')
			}
		}
		cur = next
	}
	out = append(out, cur[:length]...)
	return string(out)
}

// PresetRadoszewskiRunsSpec returns canonical deterministic presets for Wave 88 (575th).
func PresetRadoszewskiRunsSpec(preset, scannerName string) RadoszewskiRunsSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "radoszewskiruns-v92"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "clean_radoszewski_cubic_free_traces"
	}

	sqFree26 := thueMorseTernarySquareFree(26)

	switch p {
	case "warn_radoszewski_internal_period_drift":
		return RadoszewskiRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 100,
			Streams: []TraceStream{
				{StreamID: "span-gateway-ok", Symbols: sqFree26, Severity: "info", Weight: 10},
				// Square run (exponent 2.0, 0 cubic runs) -> WARN drift without cubic storm
				{StreamID: "span-retry-doublet", Symbols: "abcbac" + "abab" + "cbacba", Severity: "warn", Weight: 45},
				{StreamID: "span-storage-ok", Symbols: sqFree26[1:] + "a", Severity: "info", Weight: 10},
			},
		}
	case "storm_radoszewski_cubic_cascade":
		return RadoszewskiRunsSpec{
			ScannerName:     name,
			Preset:          p,
			AnomalyScoreCap: 100,
			Streams: []TraceStream{
				{StreamID: "span-cubic-loop-1", Symbols: "ababa" + "abcabcabcabc" + "babab", Severity: "critical", Weight: 65},
				{StreamID: "span-cubic-loop-2", Symbols: "aaaaaaaaaaaa" + "bcbcbcbcbc", Severity: "critical", Weight: 65},
				{StreamID: "span-gateway-ok", Symbols: sqFree26, Severity: "info", Weight: 10},
			},
		}
	default:
		return RadoszewskiRunsSpec{
			ScannerName:     name,
			Preset:          "clean_radoszewski_cubic_free_traces",
			AnomalyScoreCap: 100,
			Streams: []TraceStream{
				{StreamID: "span-ingress-hall", Symbols: sqFree26, Severity: "info", Weight: 15},
				{StreamID: "span-worker-hall", Symbols: thueMorseTernarySquareFree(28)[2:], Severity: "info", Weight: 15},
				{StreamID: "span-db-hall", Symbols: thueMorseTernarySquareFree(30)[4:], Severity: "info", Weight: 15},
			},
		}
	}
}

// CertifyPreset runs ScanRadoszewskiRuns on the named canonical preset.
func CertifyPreset(preset string) (*RadoszewskiRunsReport, error) {
	return ScanRadoszewskiRuns(PresetRadoszewskiRunsSpec(preset, "preset-"+preset))
}

// ScanRadoszewskiRuns executes and certifies a Wave 88 (575th) Cubic-Runs & Internal-Periodicity scan.
func ScanRadoszewskiRuns(spec RadoszewskiRunsSpec) (*RadoszewskiRunsReport, error) {
	if strings.TrimSpace(spec.ScannerName) == "" || len(spec.Streams) == 0 || spec.AnomalyScoreCap <= 0 {
		return nil, ErrInvalidRunsSpec
	}

	audits := make([]RadoszewskiStreamAudit, 0, len(spec.Streams))
	totalN := 0
	totalRuns := 0
	totalCubics := 0
	totalAPQueries := 0
	maxExp := 0.0
	stormCnt := 0
	warnCnt := 0
	critCnt := 0
	score := 0
	allCubicHalfN := true
	allRunsN := true
	allAPOK := true
	allOracleOK := true

	for _, st := range spec.Streams {
		w := []byte(st.Symbols)
		n := len(w)
		if strings.TrimSpace(st.StreamID) == "" || n < 2 {
			return nil, ErrInvalidRunsSpec
		}
		runs, cubics := extractRunsAndCubicRuns(w)
		wantRuns, wantCubics := naiveRunsAndCubicOracle(w)
		oracleOK := equalRuns(runs, wantRuns) && equalRuns(cubics, wantCubics)
		runsNOK := len(runs) < n
		cubicHalfNOK := 2*len(cubics) < n
		apQ, apOK := verifyInternalPatternPeriodicity(w)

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

		if !cubicHalfNOK {
			allCubicHalfN = false
		}
		if !runsNOK {
			allRunsN = false
		}
		if !apOK {
			allAPOK = false
		}
		if !oracleOK {
			allOracleOK = false
		}

		cubicStorm := len(cubics) > 0 || streamMaxExp >= 3.0
		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		if cubicStorm || (sev == "critical" && len(runs) > 0) {
			stormCnt++
			critCnt++
			score += max(55, st.Weight)
		} else if len(runs) > 0 || sev == "warn" {
			warnCnt++
			score += max(25, st.Weight)
		}

		totalN += n
		totalRuns += len(runs)
		totalCubics += len(cubics)
		totalAPQueries += apQ

		audits = append(audits, RadoszewskiStreamAudit{
			StreamID:                      st.StreamID,
			LengthN:                       n,
			Severity:                      st.Severity,
			MaximalRunsCount:              len(runs),
			CubicRunsCount:                len(cubics),
			MaxRunExponent:                math.Round(streamMaxExp*100) / 100,
			InternalAPQueriesChecked:      apQ,
			CubicRunsBoundHalfNOK:         cubicHalfNOK,
			RunsLessThanNOK:               runsNOK,
			InternalArithmeticProgExactOK: apOK,
			OracleExactMatchOK:            oracleOK,
			CubicStormTriggered:           cubicStorm,
		})
	}

	scorePct := math.Round((float64(score)/float64(spec.AnomalyScoreCap))*10000) / 100
	clampedRing := int(math.Round(math.Min(100, math.Max(6, scorePct))))
	if score == 0 {
		clampedRing = 100
	}

	verdict := "PASS"
	gateSafe := true
	health := 100
	if !allCubicHalfN || !allRunsN || !allAPOK || !allOracleOK || stormCnt > 0 || score >= spec.AnomalyScoreCap {
		verdict = "BLOCK_RADOSZEWSKIRUNS_CUBIC_STORM"
		gateSafe = false
		health = 20
	} else if warnCnt > 0 || totalRuns > 0 || score > 0 {
		verdict = "WARN_RADOSZEWSKIRUNS_PERIOD_DRIFT"
		gateSafe = false
		health = 69
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "radoszewskiruns:575:%s:%s:%d:%d:%d:%d:%s",
		spec.ScannerName, spec.Preset, totalN, totalRuns, totalCubics, totalAPQueries, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%.2f:%v", a.StreamID, a.MaximalRunsCount, a.CubicRunsCount, a.MaxRunExponent, a.OracleExactMatchOK)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	diag := fmt.Sprintf(
		"RadoszewskiRuns(575th) streams=%d N=%d cubics=%d (<N/2) runs=%d (maxExp=%.2f) apQueries=%d verdict=%s · sha256=%s…",
		len(audits), totalN, totalCubics, totalRuns, math.Round(maxExp*100)/100, totalAPQueries, verdict, digest[:12],
	)

	return &RadoszewskiRunsReport{
		ScanID:                      "rdr_" + digest[:16],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		ScannerName:                 spec.ScannerName,
		Preset:                      spec.Preset,
		StreamsCount:                len(audits),
		TotalTraceBytesN:            totalN,
		TotalMaximalRuns:            totalRuns,
		TotalCubicRuns:              totalCubics,
		TotalInternalAPQueries:      totalAPQueries,
		MaxObservedExponent:         math.Round(maxExp*100) / 100,
		TriggeredStormStreams:       stormCnt,
		WarnStreamsCount:            warnCnt,
		CriticalStreamsCount:        critCnt,
		WeightedAnomalyScore:        score,
		AnomalyScoreCap:             spec.AnomalyScoreCap,
		ScoreUtilizationPct:         scorePct,
		ClampedScoreRingPct:         clampedRing,
		HealthScorePct:              health,
		CubicRunsHalfNBoundAllOK:    allCubicHalfN,
		RunsLessThanNAllOK:          allRunsN,
		InternalAPWitnessExactAllOK: allAPOK,
		BruteForceOracleExactAllOK:  allOracleOK,
		Diagnostic:                  diag,
		StreamAudits:                audits,
		Verdict:                     verdict,
		GateRadoszewskiRunsSafe:     gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
