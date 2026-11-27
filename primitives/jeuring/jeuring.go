// Package jeuring implements Johan Jeuring's (1994, Science of Computer Programming
// 22(1-2):137-165, "The Derivation of On-Line Algorithms, with an Application to Finding
// Palindromes") online linear-time streaming maximal palindromic suffix, prefix, and
// center-radius symmetry detector as RawGo's 523rd standalone zero-dependency primitive.
//
// Processing each trace byte S[i] strictly online (i = 0..N-1) over 2N+1 inter-character/character
// centers c in 0..2N, Jeuring's online invariant maintains the active leftmost center c_tail whose
// palindrome reaches the current right stream boundary i+1, reusing reflected center radii R[2*c0 - c]
// without re-inspecting mirrored characters. Total online character comparisons are bounded by <= 3N.
package jeuring

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal is the canonical RawGo ordinal for primitives/jeuring.
const PrimitiveOrdinal = 523

// TraceStreamWindow defines an observability span token stream audited online for palindromic rollback loops.
type TraceStreamWindow struct {
	StreamID   string `json:"stream_id"`
	Tokens     string `json:"tokens"`
	Severity   string `json:"severity"` // "benign", "warn", "critical"
	MinLoopLen int    `json:"min_loop_len"`
	Weight     int    `json:"weight"`
}

// JeuringSpec configures a Jeuring (1994) online palindromic trace symmetry scan.
type JeuringSpec struct {
	ScannerName     string              `json:"scanner_name"`
	Preset          string              `json:"preset"`
	Streams         []TraceStreamWindow `json:"streams"`
	AnomalyScoreCap int                 `json:"anomaly_score_cap"`
}

// OnlineResult holds the complete online prefix trajectory and finalized center radii for one string S[0..N-1].
type OnlineResult struct {
	LengthN                  int
	LongestPalSuffixByPos    []int // length N: longest palindromic suffix of S[0..i]
	LongestPalPrefixLen      int   // longest palindromic prefix of S[0..N-1]
	MaxPalindromeLen         int   // longest palindromic substring length in S
	MaxPalindromeSample      string
	CenterLengths            []int // length 2N+1: maximal palindrome length centered at c in 0..2N
	MirrorReflectionSkips    int
	ByteComparisons          int
	LinearBound3NSatisfiedOK bool
}

// StreamAudit records per-stream online Jeuring invariants and rollback-symmetry metrics.
type StreamAudit struct {
	StreamID              string  `json:"stream_id"`
	LengthN               int     `json:"length_n"`
	Severity              string  `json:"severity"`
	LongestPalPrefixLen   int     `json:"longest_pal_prefix_len"`
	FinalPalSuffixLen     int     `json:"final_pal_suffix_len"`
	MaxPalindromeLen      int     `json:"max_palindrome_len"`
	MaxPalindromeSample   string  `json:"max_palindrome_sample"`
	SymmetryRatioPct      float64 `json:"symmetry_ratio_pct"`
	MirrorReflectionSkips int     `json:"mirror_reflection_skips"`
	ByteComparisons       int     `json:"byte_comparisons"`
	LinearBound3NOK       bool    `json:"linear_bound_3n_ok"`
	OnlineOracleExactOK   bool    `json:"online_oracle_exact_ok"`
	RollbackLoopTriggered bool    `json:"rollback_loop_triggered"`
}

// JeuringReport summarizes a complete Jeuring (1994) online palindromic symmetry audit.
type JeuringReport struct {
	ScanID                     string        `json:"scan_id"`
	PrimitiveOrdinal           int           `json:"primitive_ordinal"`
	ScannerName                string        `json:"scanner_name"`
	Preset                     string        `json:"preset"`
	StreamsCount               int           `json:"streams_count"`
	TotalStreamBytesN          int           `json:"total_stream_bytes_n"`
	MaxPalindromeObservedLen   int           `json:"max_palindrome_observed_len"`
	TotalMirrorReflectionSkips int           `json:"total_mirror_reflection_skips"`
	TotalByteComparisons       int           `json:"total_byte_comparisons"`
	NaiveCubicOracleComps      int           `json:"naive_cubic_oracle_comps"`
	RollbackLoopsCount         int           `json:"rollback_loops_count"`
	WarnLoopsCount             int           `json:"warn_loops_count"`
	CriticalLoopsCount         int           `json:"critical_loops_count"`
	WeightedAnomalyScore       int           `json:"weighted_anomaly_score"`
	AnomalyScoreCap            int           `json:"anomaly_score_cap"`
	ScoreUtilizationPct        float64       `json:"score_utilization_pct"`
	ClampedScoreRingPct        int           `json:"clamped_score_ring_pct"`
	AllStreamsLinear3NOK       bool          `json:"all_streams_linear_3n_ok"`
	OnlinePrefixSuffixExactOK  bool          `json:"online_prefix_suffix_exact_ok"`
	AllCentersMaximalExactOK   bool          `json:"all_centers_maximal_exact_ok"`
	HealthScorePct             float64       `json:"health_score_pct"`
	Diagnostic                 string        `json:"diagnostic"`
	StreamAudits               []StreamAudit `json:"stream_audits"`
	Verdict                    string        `json:"verdict"`
	GateJeuringSafe            bool          `json:"gate_jeuring_safe"`
	ProofDigestSHA256          string        `json:"proof_digest_sha256"`
}

// ScanOnline executes Jeuring's (1994) online linear-time palindrome state machine byte-by-byte.
//
// Center indexing over S[0..N-1]:
//   - Center c in 0..2N represents half-integer position c/2 in [0..N].
//   - Even c = 2k is the boundary before S[k] (even-length palindromes); odd c = 2k+1 is S[k] (odd-length palindromes).
//   - A palindrome of character length L centered at c has (c + L) % 2 == 0 and spans S[(c-L)/2 .. (c+L)/2 - 1].
func ScanOnline(s string) OnlineResult {
	n := len(s)
	if n == 0 {
		return OnlineResult{
			CenterLengths:            []int{0},
			LinearBound3NSatisfiedOK: true,
		}
	}

	centerLen := make([]int, 2*n+1)
	palSuffix := make([]int, n)

	// Active tail palindrome: centered at cTail, currently spanning right edge r = i (so length = 2*i - cTail).
	cTail := 0
	pivotCenter := 0
	pivotRight := 0 // exclusive right byte index of pivotCenter's palindrome
	mirrorSkips := 0
	byteComps := 0
	longestPref := 1

	for i := 0; i < n; i++ {
		// Advance cTail until we find the leftmost center <= 2*i+1 whose palindrome extends to include S[i].
		for {
			curSuffixLen := 2*i - cTail // length of suffix S[i-curSuffixLen .. i-1] centered at cTail (before adding S[i])
			if cTail > pivotCenter && i <= pivotRight && cTail < 2*i {
				mirrorC := 2*pivotCenter - cTail
				mirrorLen := centerLen[mirrorC]
				if mirrorLen < curSuffixLen {
					// Case 1 (strictly inside): finalized to mirrorLen without character comparison.
					centerLen[cTail] = mirrorLen
					mirrorSkips++
					cTail++
					continue
				}
				if mirrorLen > curSuffixLen {
					// Case 2 (extends past pivotLeft): s[pivotLeft-1] == s[leftIdx] while s[pivotLeft-1] != s[i],
					// so s[leftIdx] != s[i] by transitivity — finalized to curSuffixLen without character comparison!
					centerLen[cTail] = curSuffixLen
					mirrorSkips++
					cTail++
					continue
				}
			}

			if cTail == 2*i+1 {
				// Single character S[i] itself is always a palindrome of length 1 (zero comparison needed).
				pivotCenter = cTail
				pivotRight = i + 1
				break
			}

			leftIdx := cTail - i - 1
			if leftIdx >= 0 {
				byteComps++
				if s[leftIdx] == s[i] {
					pivotCenter = cTail
					pivotRight = i + 1
					if leftIdx == 0 && (i+1) > longestPref {
						longestPref = i + 1
					}
					break
				}
			}

			// Failed to extend across S[i] (or hit left boundary leftIdx < 0):
			// cTail's maximal palindrome ends at i, so its exact length is curSuffixLen!
			centerLen[cTail] = curSuffixLen
			cTail++
		}

		palSuffix[i] = 2*(i+1) - cTail
	}

	// Finalize remaining tail centers cTail .. 2*n at stream end i = n in O(N) with zero character comparisons:
	// pivotCenter == cTail is a palindrome spanning [cTail-n .. n], so every c > cTail mirrors across cTail
	// clamped by the right stream boundary 2*n - c.
	centerLen[cTail] = 2*n - cTail
	for c := cTail + 1; c <= 2*n; c++ {
		maxReachLen := 2*n - c
		mirrorC := 2*cTail - c
		if mirrorC >= 0 && centerLen[mirrorC] < maxReachLen {
			centerLen[c] = centerLen[mirrorC]
			mirrorSkips++
		} else {
			centerLen[c] = maxReachLen
		}
	}

	maxLen := 0
	bestStart := 0
	for c, L := range centerLen {
		if L > maxLen {
			maxLen = L
			bestStart = (c - L) / 2
		}
	}
	sample := s[bestStart : bestStart+maxLen]
	if len(sample) > 24 {
		sample = sample[:24]
	}

	return OnlineResult{
		LengthN:                  n,
		LongestPalSuffixByPos:    palSuffix,
		LongestPalPrefixLen:      longestPref,
		MaxPalindromeLen:         maxLen,
		MaxPalindromeSample:      sample,
		CenterLengths:            centerLen,
		MirrorReflectionSkips:    mirrorSkips,
		ByteComparisons:          byteComps,
		LinearBound3NSatisfiedOK: byteComps <= 3*n,
	}
}

func bruteForceJeuringOracle(s string) (palSuffix []int, longestPref int, centerLen []int) {
	n := len(s)
	isPal := func(l, r int) bool {
		for l < r {
			if s[l] != s[r] {
				return false
			}
			l++
			r--
		}
		return true
	}
	palSuffix = make([]int, n)
	for i := 0; i < n; i++ {
		for start := 0; start <= i; start++ {
			if isPal(start, i) {
				palSuffix[i] = i - start + 1
				break
			}
		}
		if isPal(0, i) {
			longestPref = i + 1
		}
	}
	centerLen = make([]int, 2*n+1)
	for c := 0; c <= 2*n; c++ {
		if c%2 == 0 {
			lp, rp := c/2-1, c/2
			L := 0
			for lp >= 0 && rp < n && s[lp] == s[rp] {
				L += 2
				lp--
				rp++
			}
			centerLen[c] = L
		} else {
			lp, rp := c/2-1, c/2+1
			L := 1
			for lp >= 0 && rp < n && s[lp] == s[rp] {
				L += 2
				lp--
				rp++
			}
			centerLen[c] = L
		}
	}
	return palSuffix, longestPref, centerLen
}

func eqInts(a, b []int) bool {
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

func mirrorTrace(half string) string {
	b := []byte(half)
	out := make([]byte, 2*len(b))
	copy(out, b)
	for i := 0; i < len(b); i++ {
		out[len(b)+i] = b[len(b)-1-i]
	}
	return string(out)
}

// PresetJeuringSpec returns deterministic observability span symmetry presets.
func PresetJeuringSpec(preset, scannerName string) JeuringSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		p = "acyclic_trace_pipeline"
	}
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "jeuring-span-guard"
	}

	switch p {
	case "warn_retry_mirror_bounce", "drift":
		return JeuringSpec{
			ScannerName:     name,
			Preset:          "warn_retry_mirror_bounce",
			AnomalyScoreCap: 70,
			Streams: []TraceStreamWindow{
				{StreamID: "span-checkout-api", Tokens: "INGRESS>AUTH>LEDGER>SETTLE>ACK", Severity: "benign", MinLoopLen: 9, Weight: 10},
				{StreamID: "span-cache-retry", Tokens: mirrorTrace("EDGE>PROXY>CACHE>DB") + ">COMMIT", Severity: "warn", MinLoopLen: 14, Weight: 28},
				{StreamID: "span-worker-poll", Tokens: "DEQUEUE>VALIDATE>STORE>NOTIFY", Severity: "benign", MinLoopLen: 9, Weight: 10},
			},
		}
	case "storm_palindromic_rollback_loop", "storm":
		return JeuringSpec{
			ScannerName:     name,
			Preset:          "storm_palindromic_rollback_loop",
			AnomalyScoreCap: 70,
			Streams: []TraceStreamWindow{
				{StreamID: "span-saga-pingpong-01", Tokens: mirrorTrace("TX_BEGIN_SHARD1_SHARD2_LOCK"), Severity: "critical", MinLoopLen: 12, Weight: 48},
				{StreamID: "span-mesh-bounce-02", Tokens: "PRE_" + mirrorTrace("MESH_HOP1_HOP2_HOP3_ABORT") + "_END", Severity: "critical", MinLoopLen: 12, Weight: 48},
				{StreamID: "span-cache-mirror-03", Tokens: mirrorTrace("GW_AUTH_DB"), Severity: "warn", MinLoopLen: 10, Weight: 20},
			},
		}
	default:
		return JeuringSpec{
			ScannerName:     name,
			Preset:          "acyclic_trace_pipeline",
			AnomalyScoreCap: 70,
			Streams: []TraceStreamWindow{
				{StreamID: "span-ingress-01", Tokens: "INGRESS>TLS13>WAF>ROUTER>CTRL>SQLITE>RESP200", Severity: "benign", MinLoopLen: 10, Weight: 15},
				{StreamID: "span-deploy-02", Tokens: "FETCH_GIT>BUILD_STATIC>STAGE>HEALTHZ>CUTOVER", Severity: "benign", MinLoopLen: 10, Weight: 15},
				{StreamID: "span-billing-03", Tokens: "METER_USAGE>TARIFF_SOLVE>LEDGER_SEAL>RECEIPT", Severity: "benign", MinLoopLen: 10, Weight: 15},
			},
		}
	}
}

// ScanJeuring executes Jeuring's (1994) online palindromic symmetry audit across all configured streams.
func ScanJeuring(spec JeuringSpec) (*JeuringReport, error) {
	if len(spec.Streams) == 0 {
		return nil, errors.New("jeuring: at least one trace stream is required")
	}
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "jeuring-span-guard"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	capVal := spec.AnomalyScoreCap
	if capVal <= 0 {
		capVal = 70
	}

	allBound3NOK := true
	allOnlineExactOK := true
	allCentersExactOK := true

	var (
		totalBytes       int
		maxPalGlobal     int
		totalMirrorSkips int
		totalComps       int
		naiveCubic       int
		loopsCount       int
		warnCount        int
		critCount        int
		score            int
	)

	audits := make([]StreamAudit, 0, len(spec.Streams))
	for idx, st := range spec.Streams {
		if len(st.Tokens) == 0 {
			return nil, fmt.Errorf("jeuring: stream[%d] tokens must be non-empty", idx)
		}
		res := ScanOnline(st.Tokens)
		wantSuf, wantPref, wantCenters := bruteForceJeuringOracle(st.Tokens)
		sufPrefOK := eqInts(res.LongestPalSuffixByPos, wantSuf) && res.LongestPalPrefixLen == wantPref
		centersOK := eqInts(res.CenterLengths, wantCenters)
		if !res.LinearBound3NSatisfiedOK {
			allBound3NOK = false
		}
		if !sufPrefOK {
			allOnlineExactOK = false
		}
		if !centersOK {
			allCentersExactOK = false
		}

		minLoop := st.MinLoopLen
		if minLoop <= 0 {
			minLoop = 10
		}
		triggered := res.MaxPalindromeLen >= minLoop
		sev := strings.ToLower(strings.TrimSpace(st.Severity))
		if sev == "" {
			sev = "benign"
		}
		if triggered {
			loopsCount++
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

		totalBytes += res.LengthN
		if res.MaxPalindromeLen > maxPalGlobal {
			maxPalGlobal = res.MaxPalindromeLen
		}
		totalMirrorSkips += res.MirrorReflectionSkips
		totalComps += res.ByteComparisons
		naiveCubic += (res.LengthN * (res.LengthN + 1) * (res.LengthN + 2)) / 6

		symPct := math.Round((float64(res.MaxPalindromeLen)/float64(res.LengthN))*1000) / 10
		finalSuf := 0
		if len(res.LongestPalSuffixByPos) > 0 {
			finalSuf = res.LongestPalSuffixByPos[len(res.LongestPalSuffixByPos)-1]
		}
		sid := strings.TrimSpace(st.StreamID)
		if sid == "" {
			sid = fmt.Sprintf("stream-%02d", idx+1)
		}
		audits = append(audits, StreamAudit{
			StreamID:              sid,
			LengthN:               res.LengthN,
			Severity:              sev,
			LongestPalPrefixLen:   res.LongestPalPrefixLen,
			FinalPalSuffixLen:     finalSuf,
			MaxPalindromeLen:      res.MaxPalindromeLen,
			MaxPalindromeSample:   res.MaxPalindromeSample,
			SymmetryRatioPct:      symPct,
			MirrorReflectionSkips: res.MirrorReflectionSkips,
			ByteComparisons:       res.ByteComparisons,
			LinearBound3NOK:       res.LinearBound3NSatisfiedOK,
			OnlineOracleExactOK:   sufPrefOK && centersOK,
			RollbackLoopTriggered: triggered,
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

	invariantsOK := allBound3NOK && allOnlineExactOK && allCentersExactOK
	verdict := "PASS"
	gateSafe := true
	diag := fmt.Sprintf("Jeuring (1994) online palindrome detector audited %d streams (%d B) in %d <= 3N comparisons (mirror skips=%d, zero rollback loops).",
		len(audits), totalBytes, totalComps, totalMirrorSkips)

	if !invariantsOK || critCount > 0 || score > capVal {
		verdict = "BLOCK_JEURING_ROLLBACK_STORM"
		gateSafe = false
		diag = fmt.Sprintf("Blocked: Jeuring detected %d critical / %d warn palindromic rollback loops (maxPal=%d B, score=%d/%d).",
			critCount, warnCount, maxPalGlobal, score, capVal)
	} else if warnCount > 0 || loopsCount > 0 {
		verdict = "WARN_JEURING_SYMMETRY_DRIFT"
		gateSafe = true
		diag = fmt.Sprintf("Warning: Jeuring detected %d non-critical symmetric retry bounce(s) (maxPal=%d B, score=%d/%d).",
			loopsCount, maxPalGlobal, score, capVal)
	}

	health := 100.0
	if !invariantsOK {
		health = 0.0
	} else if !gateSafe {
		health = 38.0
	} else if verdict != "PASS" {
		health = 85.0
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "jeuring:v1|ord=%d|name=%s|preset=%s|streams=%d|bytes=%d|maxpal=%d|skips=%d|comps=%d|score=%d/%d|verdict=%s",
		PrimitiveOrdinal, name, preset, len(audits), totalBytes, maxPalGlobal, totalMirrorSkips, totalComps, score, capVal, verdict)
	for _, a := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%d:%v", a.StreamID, a.MaxPalindromeLen, a.FinalPalSuffixLen, a.ByteComparisons, a.RollbackLoopTriggered)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &JeuringReport{
		ScanID:                     "jrg_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		ScannerName:                name,
		Preset:                     preset,
		StreamsCount:               len(audits),
		TotalStreamBytesN:          totalBytes,
		MaxPalindromeObservedLen:   maxPalGlobal,
		TotalMirrorReflectionSkips: totalMirrorSkips,
		TotalByteComparisons:       totalComps,
		NaiveCubicOracleComps:      naiveCubic,
		RollbackLoopsCount:         loopsCount,
		WarnLoopsCount:             warnCount,
		CriticalLoopsCount:         critCount,
		WeightedAnomalyScore:       score,
		AnomalyScoreCap:            capVal,
		ScoreUtilizationPct:        utilPct,
		ClampedScoreRingPct:        clampedRing,
		AllStreamsLinear3NOK:       allBound3NOK,
		OnlinePrefixSuffixExactOK:  allOnlineExactOK,
		AllCentersMaximalExactOK:   allCentersExactOK,
		HealthScorePct:             health,
		Diagnostic:                 diag,
		StreamAudits:               audits,
		Verdict:                    verdict,
		GateJeuringSafe:            gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
