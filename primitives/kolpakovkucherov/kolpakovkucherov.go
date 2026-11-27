// Package kolpakovkucherov implements Roman Kolpakov & Gregory Kucherov's (1999)
// maximal runs (maximal fractional periodicities of exponent >= 2) detector
// ("Finding Maximal Repetitions in a Word in Linear Time", 40th IEEE FOCS,
// pp. 596-604), certifying the Run Theorem bounds rho(N) < N and sum(e) < 2N
// with zero external dependencies.
package kolpakovkucherov

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks kolpakovkucherov as RawGo's 507th standalone primitive.
const PrimitiveOrdinal = 507

// ErrInvalidKolpakovSpec indicates an invalid trace specification.
var ErrInvalidKolpakovSpec = errors.New("kolpakovkucherov: invalid specification")

// MaximalRun represents a maximal periodicity S[Left : Right+1] with shortest
// primitive period Period >= 1 and length Length = Right - Left + 1 >= 2*Period,
// which cannot be extended by 1 character left or right while preserving Period.
type MaximalRun struct {
	Left             int     `json:"left"`
	Right            int     `json:"right"`
	Period           int     `json:"period"`
	Length           int     `json:"length"`
	IntegerPower     int     `json:"integer_power"`
	RemainderTail    int     `json:"remainder_tail"`
	FractionalExp    float64 `json:"fractional_exp"`
	RootPreview      string  `json:"root_preview,omitempty"`
}

// KolpakovMotifRule configures an operational trace motif audited alongside maximal runs.
type KolpakovMotifRule struct {
	MotifID       string  `json:"motif_id"`
	Pattern       string  `json:"pattern"`
	Severity      string  `json:"severity"` // "info", "warn", "critical"
	AnomalyWeight float64 `json:"anomaly_weight"`
}

// KolpakovSpec configures a Kolpakov-Kucherov maximal runs trace scan.
type KolpakovSpec struct {
	ScannerName     string              `json:"scanner_name"`
	Preset          string              `json:"preset"`
	Payload         string              `json:"payload"`
	AnomalyScoreCap float64             `json:"anomaly_score_cap"`
	Motifs          []KolpakovMotifRule `json:"motifs"`
}

// KolpakovMotifStat summarizes maximal fractional run telemetry for one motif.
type KolpakovMotifStat struct {
	MotifID           string  `json:"motif_id"`
	Pattern           string  `json:"pattern"`
	PatternLenM       int     `json:"pattern_len_m"`
	Severity          string  `json:"severity"`
	Occurrences       int     `json:"occurrences"`
	MaxFractionalExp  float64 `json:"max_fractional_exp"`
	MatchingRunsCount int     `json:"matching_runs_count"`
}

// KolpakovReport summarizes Kolpakov-Kucherov (1999) maximal runs trace certification.
type KolpakovReport struct {
	ScanID                      string              `json:"scan_id"`
	PrimitiveOrdinal            int                 `json:"primitive_ordinal"`
	ScannerName                 string              `json:"scanner_name"`
	Preset                      string              `json:"preset"`
	PayloadBytesN               int                 `json:"payload_bytes_n"`
	MaximalRunsCount            int                 `json:"maximal_runs_count"`
	FractionalTailRunsCount     int                 `json:"fractional_tail_runs_count"`
	SumOfExponents              float64             `json:"sum_of_exponents"`
	MaxFractionalExpObserved    float64             `json:"max_fractional_exp_observed"`
	LongestRunLength            int                 `json:"longest_run_length"`
	LongestRunPreview           string              `json:"longest_run_preview"`
	ZArrayEvaluationsTotal      int                 `json:"z_array_evaluations_total"`
	TotalMotifHits              int                 `json:"total_motif_hits"`
	WarnMotifHits               int                 `json:"warn_motif_hits"`
	CriticalMotifHits           int                 `json:"critical_motif_hits"`
	WeightedAnomalyScore        float64             `json:"weighted_anomaly_score"`
	AnomalyScoreCap             float64             `json:"anomaly_score_cap"`
	ScoreUtilizationPct         float64             `json:"score_utilization_pct"`
	ClampedScoreRingPct         int                 `json:"clamped_score_ring_pct"`
	RunTheoremRhoLessThanNOK    bool                `json:"run_theorem_rho_less_than_n_ok"`
	SumExponentsBoundOK         bool                `json:"sum_exponents_bound_ok"`
	BruteForceRunsOracleExactOK bool                `json:"brute_force_runs_oracle_exact_ok"`
	HealthScorePct              int                 `json:"health_score_pct"`
	Diagnostic                  string              `json:"diagnostic"`
	MotifStats                  []KolpakovMotifStat `json:"motif_stats"`
	Verdict                     string              `json:"verdict"`
	GateKolpakovSafe            bool                `json:"gate_kolpakov_safe"`
	ProofDigestSHA256           string              `json:"proof_digest_sha256"`
}

func computeZInt(a []int) []int {
	n := len(a)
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
		for i+z[i] < n && a[z[i]] == a[i+z[i]] {
			z[i]++
		}
		if i+z[i] > r {
			l = i
			r = i + z[i]
		}
	}
	return z
}

// lcpOracle supports O(1) LCP queries over a byte slice via prefix-doubling suffix array + Kasai + RMQ.
type lcpOracle struct {
	n    int
	rank []int
	st   [][]int
}

func buildLCPOracle(s []byte) *lcpOracle {
	n := len(s)
	if n == 0 {
		return &lcpOracle{}
	}
	sa := make([]int, n)
	rk := make([]int, n)
	tmp := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
		rk[i] = int(s[i])
	}
	for k := 1; k < n; k <<= 1 {
		less := func(i, j int) bool {
			if rk[sa[i]] != rk[sa[j]] {
				return rk[sa[i]] < rk[sa[j]]
			}
			ri, rj := -1, -1
			if sa[i]+k < n {
				ri = rk[sa[i]+k]
			}
			if sa[j]+k < n {
				rj = rk[sa[j]+k]
			}
			return ri < rj
		}
		sort.Slice(sa, less)
		tmp[sa[0]] = 0
		for i := 1; i < n; i++ {
			prev, cur := sa[i-1], sa[i]
			same := rk[prev] == rk[cur]
			if same {
				rp, rc := -1, -1
				if prev+k < n {
					rp = rk[prev+k]
				}
				if cur+k < n {
					rc = rk[cur+k]
				}
				same = rp == rc
			}
			if same {
				tmp[cur] = tmp[prev]
			} else {
				tmp[cur] = tmp[prev] + 1
			}
		}
		copy(rk, tmp)
		if rk[sa[n-1]] == n-1 {
			break
		}
	}

	// Kasai O(N) adjacent LCP array
	lcp := make([]int, max(0, n-1))
	h := 0
	for i := 0; i < n; i++ {
		r := rk[i]
		if r == n-1 {
			h = 0
			continue
		}
		j := sa[r+1]
		for i+h < n && j+h < n && s[i+h] == s[j+h] {
			h++
		}
		lcp[r] = h
		if h > 0 {
			h--
		}
	}

	m := len(lcp)
	if m == 0 {
		return &lcpOracle{n: n, rank: rk}
	}
	levels := bits.Len(uint(m))
	st := make([][]int, levels)
	st[0] = lcp
	for lv := 1; lv < levels; lv++ {
		half := 1 << (lv - 1)
		span := 1 << lv
		row := make([]int, m-span+1)
		for i := 0; i+span <= m; i++ {
			row[i] = min(st[lv-1][i], st[lv-1][i+half])
		}
		st[lv] = row
	}
	return &lcpOracle{n: n, rank: rk, st: st}
}

func (o *lcpOracle) query(i, j int) int {
	if i < 0 || j < 0 || i >= o.n || j >= o.n {
		return 0
	}
	if i == j {
		return o.n - i
	}
	ri, rj := o.rank[i], o.rank[j]
	if ri > rj {
		ri, rj = rj, ri
	}
	span := rj - ri
	lv := bits.Len(uint(span)) - 1
	return min(o.st[lv][ri], o.st[lv][rj-(1<<lv)])
}

// FindAllMaximalRuns computes all maximal runs in s via Z-box midpoint extension and O(1) LCP/LCS global anchoring.
func FindAllMaximalRuns(s []byte) ([]MaximalRun, int) {
	n := len(s)
	if n < 2 {
		return nil, 0
	}
	fwdLCP := buildLCPOracle(s)
	revBytes := make([]byte, n)
	for i := 0; i < n; i++ {
		revBytes[i] = s[n-1-i]
	}
	revLCP := buildLCPOracle(revBytes)

	// globalLCS returns longest common suffix ending at i and j inclusive in s.
	globalLCS := func(i, j int) int {
		if i < 0 || j < 0 || i >= n || j >= n {
			return 0
		}
		return revLCP.query(n-1-i, n-1-j)
	}

	symbols := make([]int, n)
	for i, b := range s {
		symbols[i] = int(b)
	}

	minPeriodBySpan := make(map[[2]int]int)
	zEvals := 0

	recordCandidate := func(anchorPos, p int) {
		if p <= 0 || anchorPos < 0 || anchorPos+p >= n {
			return
		}
		// Extend maximally around (anchorPos, anchorPos+p) in O(1) via globalLCS and fwdLCP!
		leftExt := globalLCS(anchorPos, anchorPos+p)
		if leftExt == 0 {
			return
		}
		l := anchorPos - leftExt + 1
		rightExt := fwdLCP.query(anchorPos, anchorPos+p)
		r := anchorPos + p + rightExt - 1
		if r-l+1 < 2*p {
			return
		}
		key := [2]int{l, r}
		if prev, exists := minPeriodBySpan[key]; !exists || p < prev {
			minPeriodBySpan[key] = p
		}
	}

	var rec func(lo, hi int)
	rec = func(lo, hi int) {
		m := hi - lo
		if m < 2 {
			return
		}
		mid := lo + m/2
		uLen := mid - lo
		vLen := hi - mid
		rec(lo, mid)
		rec(mid, hi)

		u := symbols[lo:mid]
		v := symbols[mid:hi]

		// 1. Left-centered crossing runs (1 <= p <= uLen)
		revU := make([]int, uLen)
		for i := 0; i < uLen; i++ {
			revU[i] = u[uLen-1-i]
		}
		zRevU := computeZInt(revU)
		catLeft := make([]int, 0, vLen+1+m)
		catLeft = append(catLeft, v...)
		catLeft = append(catLeft, -1)
		catLeft = append(catLeft, u...)
		catLeft = append(catLeft, v...)
		zCatLeft := computeZInt(catLeft)
		zEvals += len(revU) + len(catLeft)

		for p := 1; p <= uLen; p++ {
			k1 := 0
			if p < uLen {
				k1 = zRevU[p]
			}
			k2 := zCatLeft[vLen+1+(uLen-p)]
			if k1+k2 >= p && k2 >= 1 {
				// Anchor at global mid - p (and mid) where s[mid-p] == s[mid] since k2 >= 1!
				recordCandidate(mid-p, p)
			}
		}

		// 2. Right-centered crossing runs (1 <= p <= vLen)
		zV := computeZInt(v)
		catRight := make([]int, 0, uLen+1+vLen+uLen)
		catRight = append(catRight, revU...)
		catRight = append(catRight, -1)
		for i := 0; i < vLen; i++ {
			catRight = append(catRight, v[vLen-1-i])
		}
		catRight = append(catRight, revU...)
		zCatRight := computeZInt(catRight)
		zEvals += len(v) + len(catRight)

		for p := 1; p <= vLen; p++ {
			k2 := 0
			if p < vLen {
				k2 = zV[p]
			}
			k1 := zCatRight[uLen+1+(vLen-p)]
			if k1+k2 >= p && k1 >= 1 {
				// Anchor at global mid - 1 (and mid - 1 + p) where s[mid-1] == s[mid-1+p] since k1 >= 1!
				recordCandidate(mid-1, p)
			}
		}
	}
	rec(0, n)

	runs := make([]MaximalRun, 0, len(minPeriodBySpan))
	for span, p := range minPeriodBySpan {
		l, r := span[0], span[1]
		length := r - l + 1
		root := string(s[l : l+p])
		if len(root) > 24 {
			root = root[:21] + "..."
		}
		runs = append(runs, MaximalRun{
			Left:          l,
			Right:         r,
			Period:        p,
			Length:        length,
			IntegerPower:  length / p,
			RemainderTail: length % p,
			FractionalExp: math.Round((float64(length)/float64(p))*10000.0) / 10000.0,
			RootPreview:   root,
		})
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].Left != runs[j].Left {
			return runs[i].Left < runs[j].Left
		}
		if runs[i].Right != runs[j].Right {
			return runs[i].Right < runs[j].Right
		}
		return runs[i].Period < runs[j].Period
	})
	return runs, zEvals
}

func shortestPeriodBrute(sub []byte) int {
	L := len(sub)
	for p := 1; p <= L; p++ {
		ok := true
		for i := p; i < L; i++ {
			if sub[i] != sub[i-p] {
				ok = false
				break
			}
		}
		if ok {
			return p
		}
	}
	return L
}

func naiveMaximalRunsOracle(s []byte) []MaximalRun {
	n := len(s)
	var out []MaximalRun
	for l := 0; l < n; l++ {
		for r := l + 1; r < n; r++ {
			sub := s[l : r+1]
			p := shortestPeriodBrute(sub)
			length := r - l + 1
			if length < 2*p {
				continue
			}
			// Left-maximal check
			if l > 0 && s[l-1] == s[l+p-1] {
				continue
			}
			// Right-maximal check
			if r+1 < n && s[r+1] == s[r-p+1] {
				continue
			}
			root := string(s[l : l+p])
			if len(root) > 24 {
				root = root[:21] + "..."
			}
			out = append(out, MaximalRun{
				Left:          l,
				Right:         r,
				Period:        p,
				Length:        length,
				IntegerPower:  length / p,
				RemainderTail: length % p,
				FractionalExp: math.Round((float64(length)/float64(p))*10000.0) / 10000.0,
				RootPreview:   root,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Left != out[j].Left {
			return out[i].Left < out[j].Left
		}
		if out[i].Right != out[j].Right {
			return out[i].Right < out[j].Right
		}
		return out[i].Period < out[j].Period
	})
	return out
}

// PresetKolpakovSpec returns deterministic observability presets for Kolpakov-Kucherov (1999) maximal runs.
func PresetKolpakovSpec(preset, scannerName string) KolpakovSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "kolpakov-runs-v75"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_kolpakov_runs_clean"
	}

	switch p {
	case "elevated_kolpakov_fractional_warn":
		// Includes fractional run: "BACKOFF_RPC|" repeated 3 times + fractional prefix "BACKOFF_" (exponent 3.6667!)
		payload := "BOOT_OK|TLS_READY|" +
			strings.Repeat("BACKOFF_RPC|", 3) + "BACKOFF_DRAIN_OK|HEALTH_200|" +
			strings.Repeat("BACKOFF_RPC|", 2) + "PROMOTE_100|"
		return KolpakovSpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			AnomalyScoreCap: 100.0,
			Motifs: []KolpakovMotifRule{
				{MotifID: "KK-BACKOFF-RUN", Pattern: "BACKOFF_RPC|", Severity: "warn", AnomalyWeight: 5.5},
				{MotifID: "KK-OOM-SPIRAL", Pattern: "OOM_THRASH|", Severity: "critical", AnomalyWeight: 38.0},
				{MotifID: "KK-HEALTH-OK", Pattern: "HEALTH_200|", Severity: "info", AnomalyWeight: 1.0},
			},
		}

	case "critical_kolpakov_run_storm":
		payload := "BOOT_OK|" +
			strings.Repeat("OOM_THRASH|", 4) + "OOM_TH" +
			strings.Repeat("BACKOFF_RPC|", 3) + "WATCHDOG_KILL|"
		return KolpakovSpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			AnomalyScoreCap: 100.0,
			Motifs: []KolpakovMotifRule{
				{MotifID: "KK-OOM-SPIRAL", Pattern: "OOM_THRASH|", Severity: "critical", AnomalyWeight: 35.0},
				{MotifID: "KK-BACKOFF-RUN", Pattern: "BACKOFF_RPC|", Severity: "warn", AnomalyWeight: 6.5},
				{MotifID: "KK-WATCHDOG", Pattern: "WATCHDOG_KILL|", Severity: "warn", AnomalyWeight: 10.0},
			},
		}

	default:
		payload := "BOOT_OK|ENROLL_HOST|ACME_CERT_ACTIVE|STAGE_CANDIDATE|HEALTH_200|CUTOVER_EPOCH_7|MERKLE_AUDIT_OK|"
		return KolpakovSpec{
			ScannerName:     name,
			Preset:          "certified_kolpakov_runs_clean",
			Payload:         payload,
			AnomalyScoreCap: 100.0,
			Motifs: []KolpakovMotifRule{
				{MotifID: "KK-OOM-SPIRAL", Pattern: "OOM_THRASH|", Severity: "critical", AnomalyWeight: 35.0},
				{MotifID: "KK-BACKOFF-RUN", Pattern: "BACKOFF_RPC|", Severity: "warn", AnomalyWeight: 6.0},
				{MotifID: "KK-HEALTH-OK", Pattern: "HEALTH_200|", Severity: "info", AnomalyWeight: 2.0},
			},
		}
	}
}

// ScanKolpakovKucherov executes Kolpakov-Kucherov maximal runs detection and certifies
// the Run Theorem (rho(N) < N and sum(e) < 2N) plus exact brute-force oracle agreement.
func ScanKolpakovKucherov(spec KolpakovSpec) (*KolpakovReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "kolpakov-runs-v75"
	}
	if len(spec.Payload) == 0 {
		return nil, fmt.Errorf("%w: empty trace payload", ErrInvalidKolpakovSpec)
	}
	if len(spec.Motifs) == 0 {
		return nil, fmt.Errorf("%w: at least one motif rule is required", ErrInvalidKolpakovSpec)
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 || math.IsNaN(capScore) || math.IsInf(capScore, 0) {
		capScore = 100.0
	}

	raw := []byte(spec.Payload)
	n := len(raw)
	runs, zEvals := FindAllMaximalRuns(raw)
	oracle := naiveMaximalRunsOracle(raw)

	oracleOK := len(runs) == len(oracle)
	if oracleOK {
		for i := range runs {
			if runs[i].Left != oracle[i].Left || runs[i].Right != oracle[i].Right || runs[i].Period != oracle[i].Period {
				oracleOK = false
				break
			}
		}
	}

	rhoOK := len(runs) < n
	sumExp := 0.0
	maxExp := 1.0
	fracCnt := 0
	longestLen := 0
	longestPrev := "none"

	for _, rn := range runs {
		sumExp += float64(rn.Length) / float64(rn.Period)
		if rn.FractionalExp > maxExp {
			maxExp = rn.FractionalExp
		}
		if rn.RemainderTail > 0 {
			fracCnt++
		}
		if rn.Length > longestLen {
			longestLen = rn.Length
			longestPrev = fmt.Sprintf("(%s)^%.2f", rn.RootPreview, rn.FractionalExp)
		}
	}
	sumExp = math.Round(sumExp*1000.0) / 1000.0
	sumExpOK := sumExp < float64(2*n)

	var (
		motifStats = make([]KolpakovMotifStat, 0, len(spec.Motifs))
		totHits    int
		warnHits   int
		critHits   int
		score      float64
	)
	for idx, mf := range spec.Motifs {
		if len(mf.Pattern) == 0 {
			return nil, fmt.Errorf("%w: motif %d has empty pattern", ErrInvalidKolpakovSpec, idx)
		}
		mID := strings.TrimSpace(mf.MotifID)
		if mID == "" {
			mID = fmt.Sprintf("KK-MOTIF-%02d", idx+1)
		}
		sev := strings.ToLower(strings.TrimSpace(mf.Severity))
		if sev != "warn" && sev != "critical" {
			sev = "info"
		}
		w := mf.AnomalyWeight
		if w < 0 || math.IsNaN(w) || math.IsInf(w, 0) {
			w = 0
		}

		occ := strings.Count(spec.Payload, mf.Pattern)
		maxMotifExp := 0.0
		if occ > 0 {
			maxMotifExp = 1.0
		}
		matchRuns := 0
		for _, rn := range runs {
			if rn.Period == len(mf.Pattern) && strings.Contains(spec.Payload[rn.Left:rn.Right+1], mf.Pattern) {
				matchRuns++
				if rn.FractionalExp > maxMotifExp {
					maxMotifExp = rn.FractionalExp
				}
			}
		}

		totHits += occ
		switch sev {
		case "warn":
			warnHits += occ
		case "critical":
			critHits += occ
		}
		amp := max(0.0, maxMotifExp-1.0) * 0.45
		score += float64(occ) * w * (1.0 + amp)

		motifStats = append(motifStats, KolpakovMotifStat{
			MotifID:           mID,
			Pattern:           mf.Pattern,
			PatternLenM:       len(mf.Pattern),
			Severity:          sev,
			Occurrences:       occ,
			MaxFractionalExp:  maxMotifExp,
			MatchingRunsCount: matchRuns,
		})
	}

	score = math.Round(score*100.0) / 100.0
	utilPct := math.Round((score/capScore)*1000.0) / 10.0
	ringPct := int(math.Round(min(100.0, max(0.0, utilPct))))

	verdict := "CERTIFIED_KOLPAKOV_RUNS_CLEAN"
	gateSafe := true
	health := 99
	if !rhoOK || !sumExpOK || !oracleOK || critHits > 0 || score > capScore {
		verdict = "CRITICAL_KOLPAKOV_RUN_STORM"
		gateSafe = false
		health = 31
	} else if warnHits > 0 || utilPct >= 40.0 {
		verdict = "WARN_KOLPAKOV_FRACTIONAL_RUN"
		gateSafe = true
		health = 83
	}

	diag := fmt.Sprintf(
		"Kolpakov-Kucherov(1999) Runs: N=%d runs=%d (<N=%t) frac_tails=%d sum_exp=%.2f max_exp=%.2f score=%.1f/%.1f (%s)",
		n, len(runs), rhoOK, fracCnt, sumExp, maxExp, score, capScore, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "kolpakovkucherov:v1:%d:%s:%s:%d:%d:%d:%.3f:%.4f:%.2f:%t:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, n, len(runs), fracCnt, sumExp, maxExp, score,
		rhoOK, sumExpOK, oracleOK, verdict)
	for _, ms := range motifStats {
		_, _ = fmt.Fprintf(h, "|%s:%d:%.4f:%d", ms.MotifID, ms.Occurrences, ms.MaxFractionalExp, ms.MatchingRunsCount)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &KolpakovReport{
		ScanID:                      "kk99_" + digest[:12],
		PrimitiveOrdinal:            PrimitiveOrdinal,
		ScannerName:                 name,
		Preset:                      spec.Preset,
		PayloadBytesN:               n,
		MaximalRunsCount:            len(runs),
		FractionalTailRunsCount:     fracCnt,
		SumOfExponents:              sumExp,
		MaxFractionalExpObserved:    maxExp,
		LongestRunLength:            longestLen,
		LongestRunPreview:           longestPrev,
		ZArrayEvaluationsTotal:      zEvals,
		TotalMotifHits:              totHits,
		WarnMotifHits:               warnHits,
		CriticalMotifHits:           critHits,
		WeightedAnomalyScore:        score,
		AnomalyScoreCap:             capScore,
		ScoreUtilizationPct:         utilPct,
		ClampedScoreRingPct:         ringPct,
		RunTheoremRhoLessThanNOK:    rhoOK,
		SumExponentsBoundOK:         sumExpOK,
		BruteForceRunsOracleExactOK: oracleOK,
		HealthScorePct:              health,
		Diagnostic:                  diag,
		MotifStats:                  motifStats,
		Verdict:                     verdict,
		GateKolpakovSafe:            gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}
