// Package bannai implements Bannai, I, Inenaga, Matsubara, Shinohara & Takeda's
// (2017) Lyndon-Array & LCE algorithm and proof of the Runs Theorem rho(N) < N
// ("The \"Runs\" Theorem", SIAM Journal on Computing 46(5):1726-1740), extracting
// every maximal periodicity via complementary (<_0, <_1) Lyndon roots and O(1)
// RMQ longest common extension queries with zero external dependencies.
package bannai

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

// PrimitiveOrdinal marks bannai as RawGo's 511th standalone primitive.
const PrimitiveOrdinal = 511

// ErrInvalidBannaiSpec indicates an invalid trace specification.
var ErrInvalidBannaiSpec = errors.New("bannai: invalid specification")

// BannaiRun represents a maximal run extracted from its canonical Lyndon root.
type BannaiRun struct {
	Left            int     `json:"left"`
	Right           int     `json:"right"`
	Period          int     `json:"period"`
	Length          int     `json:"length"`
	LyndonRootStart int     `json:"lyndon_root_start"`
	AlphabetOrder   string  `json:"alphabet_order"` // "forward_<0" or "inverted_<1"
	FractionalExp   float64 `json:"fractional_exp"`
	LyndonRoot      string  `json:"lyndon_root,omitempty"`
}

// BannaiMotifRule configures an operational trace motif audited alongside Lyndon runs.
type BannaiMotifRule struct {
	MotifID       string  `json:"motif_id"`
	Pattern       string  `json:"pattern"`
	Severity      string  `json:"severity"` // "info", "warn", "critical"
	AnomalyWeight float64 `json:"anomaly_weight"`
}

// BannaiSpec configures a Bannai et al. (2017) Lyndon-Runs trace scan.
type BannaiSpec struct {
	ScannerName     string            `json:"scanner_name"`
	Preset          string            `json:"preset"`
	Payload         string            `json:"payload"`
	AnomalyScoreCap float64           `json:"anomaly_score_cap"`
	Motifs          []BannaiMotifRule `json:"motifs"`
}

// BannaiMotifStat summarizes Lyndon-anchored maximal run telemetry for one motif.
type BannaiMotifStat struct {
	MotifID           string  `json:"motif_id"`
	Pattern           string  `json:"pattern"`
	PatternLenM       int     `json:"pattern_len_m"`
	Severity          string  `json:"severity"`
	Occurrences       int     `json:"occurrences"`
	MaxFractionalExp  float64 `json:"max_fractional_exp"`
	LyndonRunsMatched int     `json:"lyndon_runs_matched"`
}

// BannaiReport summarizes Bannai et al. (2017) Lyndon-Runs Theorem certification.
type BannaiReport struct {
	ScanID                     string            `json:"scan_id"`
	PrimitiveOrdinal           int               `json:"primitive_ordinal"`
	ScannerName                string            `json:"scanner_name"`
	Preset                     string            `json:"preset"`
	PayloadBytesN              int               `json:"payload_bytes_n"`
	MaximalRunsCount           int               `json:"maximal_runs_count"`
	NonUnitLyndonRootsCount    int               `json:"non_unit_lyndon_roots_count"`
	ForwardOrderRunsCount      int               `json:"forward_order_runs_count"`
	InvertedOrderRunsCount     int               `json:"inverted_order_runs_count"`
	SumOfExponents             float64           `json:"sum_of_exponents"`
	MaxFractionalExpObserved   float64           `json:"max_fractional_exp_observed"`
	LCEQueriesExecuted         int               `json:"lce_queries_executed"`
	TotalMotifHits             int               `json:"total_motif_hits"`
	WarnMotifHits              int               `json:"warn_motif_hits"`
	CriticalMotifHits          int               `json:"critical_motif_hits"`
	WeightedAnomalyScore       float64           `json:"weighted_anomaly_score"`
	AnomalyScoreCap            float64           `json:"anomaly_score_cap"`
	ScoreUtilizationPct        float64           `json:"score_utilization_pct"`
	ClampedScoreRingPct        int               `json:"clamped_score_ring_pct"`
	ComplementaryUnitLyndonOK  bool              `json:"complementary_unit_lyndon_ok"`
	BannaiRhoStrictLessNOK     bool              `json:"bannai_rho_strict_less_n_ok"`
	RunsSetOracleExactOK       bool              `json:"runs_set_oracle_exact_ok"`
	HealthScorePct             int               `json:"health_score_pct"`
	Diagnostic                 string            `json:"diagnostic"`
	MotifStats                 []BannaiMotifStat `json:"motif_stats"`
	Verdict                    string            `json:"verdict"`
	GateBannaiSafe             bool              `json:"gate_bannai_safe"`
	ProofDigestSHA256          string            `json:"proof_digest_sha256"`
}

type rmqLCP struct {
	n    int
	rank []int
	st   [][]int
}

func buildRMQLCP(s []byte) *rmqLCP {
	n := len(s)
	if n == 0 {
		return &rmqLCP{}
	}
	sa := make([]int, n)
	rk := make([]int, n)
	tmp := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
		rk[i] = int(s[i]) + 1
	}
	for k := 1; k < n; k <<= 1 {
		less := func(i, j int) bool {
			if rk[sa[i]] != rk[sa[j]] {
				return rk[sa[i]] < rk[sa[j]]
			}
			ri, rj := 0, 0
			if sa[i]+k < n {
				ri = rk[sa[i]+k]
			}
			if sa[j]+k < n {
				rj = rk[sa[j]+k]
			}
			return ri < rj
		}
		sort.Slice(sa, less)
		tmp[sa[0]] = 1
		for i := 1; i < n; i++ {
			prev, cur := sa[i-1], sa[i]
			p1, c1 := rk[prev], rk[cur]
			p2, c2 := 0, 0
			if prev+k < n {
				p2 = rk[prev+k]
			}
			if cur+k < n {
				c2 = rk[cur+k]
			}
			if p1 == c1 && p2 == c2 {
				tmp[cur] = tmp[prev]
			} else {
				tmp[cur] = tmp[prev] + 1
			}
		}
		copy(rk, tmp)
		if rk[sa[n-1]] == n {
			break
		}
	}

	inv := make([]int, n)
	for i, pos := range sa {
		inv[pos] = i
	}
	lcp := make([]int, max(0, n-1))
	h := 0
	for i := 0; i < n; i++ {
		r := inv[i]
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
	var st [][]int
	if m > 0 {
		lg := bits.Len(uint(m))
		st = make([][]int, lg)
		st[0] = lcp
		for j := 1; j < lg; j++ {
			span := 1 << j
			half := 1 << (j - 1)
			row := make([]int, m-span+1)
			for i := 0; i+span <= m; i++ {
				row[i] = min(st[j-1][i], st[j-1][i+half])
			}
			st[j] = row
		}
	}
	return &rmqLCP{n: n, rank: inv, st: st}
}

func (o *rmqLCP) query(i, j int) int {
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
	k := bits.Len(uint(span)) - 1
	return min(o.st[k][ri], o.st[k][rj-(1<<k)])
}

// ComputeLyndonArray computes the longest Lyndon prefix length ell[i] at every i in 0..n-1
// under either standard order (invert=false) or inverted byte order (invert=true) via
// Next Smaller Suffix (NSS) monotone stack over inverse suffix ranks (Bannai et al. Lemma 3.2).
func ComputeLyndonArray(s []byte, invert bool) []int {
	n := len(s)
	if n == 0 {
		return nil
	}
	mapped := make([]int, n)
	for i, b := range s {
		if invert {
			mapped[i] = 256 - int(b) // strictly > 0 so EOF (0) remains strictly smallest!
		} else {
			mapped[i] = int(b) + 1 // strictly > 0 so EOF (0) remains strictly smallest!
		}
	}

	sa := make([]int, n)
	rk := make([]int, n)
	tmp := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
		rk[i] = mapped[i]
	}
	for k := 1; k < n; k <<= 1 {
		sort.Slice(sa, func(i, j int) bool {
			if rk[sa[i]] != rk[sa[j]] {
				return rk[sa[i]] < rk[sa[j]]
			}
			ri, rj := 0, 0
			if sa[i]+k < n {
				ri = rk[sa[i]+k]
			}
			if sa[j]+k < n {
				rj = rk[sa[j]+k]
			}
			return ri < rj
		})
		tmp[sa[0]] = 1
		for i := 1; i < n; i++ {
			prev, cur := sa[i-1], sa[i]
			p1, c1 := rk[prev], rk[cur]
			p2, c2 := 0, 0
			if prev+k < n {
				p2 = rk[prev+k]
			}
			if cur+k < n {
				c2 = rk[cur+k]
			}
			if p1 == c1 && p2 == c2 {
				tmp[cur] = tmp[prev]
			} else {
				tmp[cur] = tmp[prev] + 1
			}
		}
		copy(rk, tmp)
		if rk[sa[n-1]] == n {
			break
		}
	}

	isa := make([]int, n)
	for rankIdx, pos := range sa {
		isa[pos] = rankIdx
	}

	// Monotone increasing ISA stack from right to left finds NSS[i] = min{ j > i : isa[j] < isa[i] }
	ell := make([]int, n)
	stack := make([]int, 0, n)
	for i := n - 1; i >= 0; i-- {
		for len(stack) > 0 && isa[stack[len(stack)-1]] > isa[i] {
			stack = stack[:len(stack)-1]
		}
		nss := n
		if len(stack) > 0 {
			nss = stack[len(stack)-1]
		}
		ell[i] = nss - i
		stack = append(stack, i)
	}
	return ell
}

// FindRunsBannai extracts all maximal runs in S using Bannai et al.'s (2017) 2N Lyndon-root LCE algorithm.
func FindRunsBannai(s []byte) (runs []BannaiRun, ell0 []int, ell1 []int, lceQueries int) {
	n := len(s)
	if n == 0 {
		return nil, nil, nil, 0
	}
	ell0 = ComputeLyndonArray(s, false)
	ell1 = ComputeLyndonArray(s, true)
	if n < 2 {
		return nil, ell0, ell1, 0
	}

	fwd := buildRMQLCP(s)
	revBytes := make([]byte, n)
	for i := 0; i < n; i++ {
		revBytes[i] = s[n-1-i]
	}
	rev := buildRMQLCP(revBytes)

	lcsPref := func(a, b int) int {
		if a <= 0 || b <= 0 {
			return 0
		}
		return rev.query(n-a, n-b)
	}

	seen := make(map[[2]int]BannaiRun)

	for ord := 0; ord < 2; ord++ {
		ell := ell0
		label := "forward_<0"
		if ord == 1 {
			ell = ell1
			label = "inverted_<1"
		}
		for i := 0; i < n; i++ {
			p := ell[i]
			j := i + p
			if j >= n {
				// Even if j == n, cannot form >= 2*p unless l1 >= p!
				if j > n {
					continue
				}
			}
			l1 := lcsPref(i, j)
			l2 := 0
			if j < n {
				l2 = fwd.query(i, j)
			}
			lceQueries += 2
			if l1+l2 < p {
				continue
			}
			left := i - l1
			right := j + l2 - 1
			length := right - left + 1
			if length < 2*p {
				continue
			}
			// Note: every Lyndon word S[i:j] is primitive, so when l1 < p (leftmost Lyndon root in the run),
			// p is GUARANTEED to be the shortest period of S[left : right+1]!
			if l1 >= p {
				continue
			}
			key := [2]int{left, right}
			if prev, exists := seen[key]; !exists || p < prev.Period {
				root := string(s[i:j])
				if len(root) > 24 {
					root = root[:21] + "..."
				}
				seen[key] = BannaiRun{
					Left:            left,
					Right:           right,
					Period:          p,
					Length:          length,
					LyndonRootStart: i,
					AlphabetOrder:   label,
					FractionalExp:   math.Round((float64(length)/float64(p))*10000.0) / 10000.0,
					LyndonRoot:      root,
				}
			}
		}
	}

	runs = make([]BannaiRun, 0, len(seen))
	for _, r := range seen {
		runs = append(runs, r)
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].Left != runs[j].Left {
			return runs[i].Left < runs[j].Left
		}
		return runs[i].Right < runs[j].Right
	})
	return runs, ell0, ell1, lceQueries
}

func naiveRunsOracle(s []byte) [][3]int {
	n := len(s)
	var out [][3]int
	for l := 0; l < n; l++ {
		for r := l + 1; r < n; r++ {
			length := r - l + 1
			p := length
			for cand := 1; cand <= length/2; cand++ {
				ok := true
				for k := cand; k < length; k++ {
					if s[l+k] != s[l+k-cand] {
						ok = false
						break
					}
				}
				if ok {
					p = cand
					break
				}
			}
			if length < 2*p {
				continue
			}
			if l > 0 && s[l-1] == s[l+p-1] {
				continue
			}
			if r+1 < n && s[r+1] == s[r-p+1] {
				continue
			}
			out = append(out, [3]int{l, r, p})
		}
	}
	return out
}

// PresetBannaiSpec returns deterministic observability presets for Bannai et al. (2017) Lyndon-Runs scanning.
func PresetBannaiSpec(preset, scannerName string) BannaiSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "bannai-lyndonruns-v76"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_bannai_lyndon_clean"
	}

	switch p {
	case "elevated_bannai_lyndon_warn":
		payload := "INIT_OK|TLS_SNI_OK|" +
			strings.Repeat("QUEUE_STALL|", 3) + "QUEUE_ST" +
			"DRAIN_COMPLETE|PROMOTE_OK|"
		return BannaiSpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			AnomalyScoreCap: 100.0,
			Motifs: []BannaiMotifRule{
				{MotifID: "BN-QUEUE-STALL", Pattern: "QUEUE_STALL|", Severity: "warn", AnomalyWeight: 9.0},
				{MotifID: "BN-DEADLOCK-LOOP", Pattern: "LOCK_SPIN|", Severity: "critical", AnomalyWeight: 38.0},
				{MotifID: "BN-PROMOTE-OK", Pattern: "PROMOTE_OK|", Severity: "info", AnomalyWeight: 1.0},
			},
		}

	case "critical_bannai_lyndon_storm":
		payload := "INIT_OK|" +
			strings.Repeat("LOCK_SPIN|", 4) + "LOCK_SP" +
			strings.Repeat("QUEUE_STALL|", 3) + "ABORT_FENCE|"
		return BannaiSpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			AnomalyScoreCap: 100.0,
			Motifs: []BannaiMotifRule{
				{MotifID: "BN-DEADLOCK-LOOP", Pattern: "LOCK_SPIN|", Severity: "critical", AnomalyWeight: 36.0},
				{MotifID: "BN-QUEUE-STALL", Pattern: "QUEUE_STALL|", Severity: "warn", AnomalyWeight: 8.0},
				{MotifID: "BN-ABORT-FENCE", Pattern: "ABORT_FENCE|", Severity: "warn", AnomalyWeight: 10.0},
			},
		}

	default:
		payload := "INIT_OK|VERIFY_AGENT|STAGE_REL_512|PROBE_200|CUTOVER_ATOMIC|AUDIT_MERKLE_OK|"
		return BannaiSpec{
			ScannerName:     name,
			Preset:          "certified_bannai_lyndon_clean",
			Payload:         payload,
			AnomalyScoreCap: 100.0,
			Motifs: []BannaiMotifRule{
				{MotifID: "BN-DEADLOCK-LOOP", Pattern: "LOCK_SPIN|", Severity: "critical", AnomalyWeight: 36.0},
				{MotifID: "BN-QUEUE-STALL", Pattern: "QUEUE_STALL|", Severity: "warn", AnomalyWeight: 8.0},
				{MotifID: "BN-PROBE-200", Pattern: "PROBE_200|", Severity: "info", AnomalyWeight: 1.0},
			},
		}
	}
}

// ScanBannai executes Bannai et al.'s (2017) Lyndon-Runs detector and certifies
// complementary unit Lyndon lengths min(ell_0[i], ell_1[i]) == 1 and rho(N) < N.
func ScanBannai(spec BannaiSpec) (*BannaiReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "bannai-lyndonruns-v76"
	}
	if len(spec.Payload) == 0 {
		return nil, fmt.Errorf("%w: empty payload", ErrInvalidBannaiSpec)
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 || math.IsNaN(capScore) || math.IsInf(capScore, 0) {
		capScore = 100.0
	}

	raw := []byte(spec.Payload)
	n := len(raw)
	runs, ell0, ell1, lceCnt := FindRunsBannai(raw)

	compUnitOK := true
	nonUnitRoots := 0
	for i := 0; i < n; i++ {
		if min(ell0[i], ell1[i]) != 1 {
			compUnitOK = false
		}
		if ell0[i] > 1 {
			nonUnitRoots++
		}
		if ell1[i] > 1 {
			nonUnitRoots++
		}
	}

	rhoOK := len(runs) < n
	oracleOK := true
	if n <= 900 {
		want := naiveRunsOracle(raw)
		if len(runs) != len(want) {
			oracleOK = false
		} else {
			for k := range runs {
				if runs[k].Left != want[k][0] || runs[k].Right != want[k][1] || runs[k].Period != want[k][2] {
					oracleOK = false
					break
				}
			}
		}
	}

	fwdCnt := 0
	invCnt := 0
	sumExp := 0.0
	maxExp := 0.0
	for _, r := range runs {
		if r.AlphabetOrder == "forward_<0" {
			fwdCnt++
		} else {
			invCnt++
		}
		sumExp += r.FractionalExp
		if r.FractionalExp > maxExp {
			maxExp = r.FractionalExp
		}
	}
	sumExp = math.Round(sumExp*1000.0) / 1000.0

	var (
		motifStats = make([]BannaiMotifStat, 0, len(spec.Motifs))
		totHits    int
		warnHits   int
		critHits   int
		score      float64
	)
	for idx, mf := range spec.Motifs {
		if len(mf.Pattern) == 0 {
			return nil, fmt.Errorf("%w: empty motif pattern %d", ErrInvalidBannaiSpec, idx)
		}
		mID := strings.TrimSpace(mf.MotifID)
		if mID == "" {
			mID = fmt.Sprintf("BN-MOTIF-%02d", idx+1)
		}
		sev := strings.ToLower(strings.TrimSpace(mf.Severity))
		if sev == "" {
			sev = "info"
		}
		occ := strings.Count(spec.Payload, mf.Pattern)
		maxMExp := 0.0
		matchedRuns := 0
		if occ > 0 {
			maxMExp = 1.0
		}
		for _, r := range runs {
			seg := spec.Payload[r.Left : r.Right+1]
			if strings.Contains(seg, mf.Pattern) {
				matchedRuns++
				if r.FractionalExp > maxMExp {
					maxMExp = r.FractionalExp
				}
			}
		}
		w := mf.AnomalyWeight
		if w <= 0 {
			w = 4.0
		}
		totHits += occ
		switch sev {
		case "warn":
			warnHits += occ
		case "critical":
			critHits += occ
		}
		score += float64(occ) * w * (1.0 + max(0.0, maxMExp-1.0)*0.45)

		motifStats = append(motifStats, BannaiMotifStat{
			MotifID:           mID,
			Pattern:           mf.Pattern,
			PatternLenM:       len(mf.Pattern),
			Severity:          sev,
			Occurrences:       occ,
			MaxFractionalExp:  maxMExp,
			LyndonRunsMatched: matchedRuns,
		})
	}

	score = math.Round(score*100.0) / 100.0
	utilPct := math.Round((score/capScore)*1000.0) / 10.0
	ringPct := int(math.Round(min(100.0, max(0.0, utilPct))))

	verdict := "CERTIFIED_BANNAI_LYNDON_RUNS_CLEAN"
	gateSafe := true
	health := 99
	if !compUnitOK || !rhoOK || !oracleOK || critHits > 0 || score > capScore {
		verdict = "CRITICAL_BANNAI_LYNDON_STORM"
		gateSafe = false
		health = 31
	} else if warnHits > 0 || utilPct >= 40.0 {
		verdict = "WARN_BANNAI_LYNDON_BURST"
		gateSafe = true
		health = 84
	}

	diag := fmt.Sprintf(
		"Bannai et al.(2017) Lyndon-Runs: N=%d runs=%d (<N=%t) roots>1=%d (<0:%d, <1:%d) sum_exp=%.2f max_exp=%.2f -> %s",
		n, len(runs), rhoOK, nonUnitRoots, fwdCnt, invCnt, sumExp, maxExp, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "bannai:v1:%d:%s:%s:%d:%d:%d:%.3f:%.4f:%.2f:%t:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, n, len(runs), nonUnitRoots, sumExp, maxExp, score,
		compUnitOK, rhoOK, oracleOK, verdict)
	for _, ms := range motifStats {
		_, _ = fmt.Fprintf(h, "|%s:%d:%.4f:%d", ms.MotifID, ms.Occurrences, ms.MaxFractionalExp, ms.LyndonRunsMatched)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &BannaiReport{
		ScanID:                    "bn17_" + digest[:12],
		PrimitiveOrdinal:          PrimitiveOrdinal,
		ScannerName:               name,
		Preset:                    spec.Preset,
		PayloadBytesN:             n,
		MaximalRunsCount:          len(runs),
		NonUnitLyndonRootsCount:   nonUnitRoots,
		ForwardOrderRunsCount:     fwdCnt,
		InvertedOrderRunsCount:    invCnt,
		SumOfExponents:            sumExp,
		MaxFractionalExpObserved:  maxExp,
		LCEQueriesExecuted:        lceCnt,
		TotalMotifHits:            totHits,
		WarnMotifHits:             warnHits,
		CriticalMotifHits:         critHits,
		WeightedAnomalyScore:      score,
		AnomalyScoreCap:           capScore,
		ScoreUtilizationPct:       utilPct,
		ClampedScoreRingPct:       ringPct,
		ComplementaryUnitLyndonOK: compUnitOK,
		BannaiRhoStrictLessNOK:    rhoOK,
		RunsSetOracleExactOK:      oracleOK,
		HealthScorePct:            health,
		Diagnostic:                diag,
		MotifStats:                motifStats,
		Verdict:                   verdict,
		GateBannaiSafe:            gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
