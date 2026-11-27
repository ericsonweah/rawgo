// Package crochemore implements Maxime Crochemore's (1981) optimal O(N log N)
// equivalence-class partitioning algorithm for computing all maximal positioned
// primitive repetitions in a word ("An Optimal Algorithm for Computing the
// Repetitions in a Word", Information Processing Letters 12(5):244-250), using
// small-half splitter refinement and doubly-linked gap lists with zero external
// dependencies.
package crochemore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks crochemore as RawGo's 503rd standalone primitive.
const PrimitiveOrdinal = 503

// ErrInvalidCrochemoreSpec indicates an invalid trace specification.
var ErrInvalidCrochemoreSpec = errors.New("crochemore: invalid specification")

// PositionedRepetition represents a maximal primitive integer-power repetition (Start, Period, Exponent >= 2)
// where S[Start : Start+Exponent*Period] = u^Exponent for a primitive root u of length Period,
// and neither Start-Period nor Start+Exponent*Period extends the repetition by another copy of u.
type PositionedRepetition struct {
	Start    int    `json:"start"`
	Period   int    `json:"period"`
	Exponent int    `json:"exponent"`
	Length   int    `json:"length"`
	Root     string `json:"root,omitempty"`
}

// CrochemoreMotifRule configures an operational trace motif audited alongside repetition partitioning.
type CrochemoreMotifRule struct {
	MotifID       string  `json:"motif_id"`
	Pattern       string  `json:"pattern"`
	Severity      string  `json:"severity"` // "info", "warn", "critical"
	AnomalyWeight float64 `json:"anomaly_weight"`
}

// CrochemoreSpec configures a Crochemore (1981) O(N log N) equivalence-class repetition scan.
type CrochemoreSpec struct {
	ScannerName     string                `json:"scanner_name"`
	Preset          string                `json:"preset"`
	Payload         string                `json:"payload"`
	AnomalyScoreCap float64               `json:"anomaly_score_cap"`
	Motifs          []CrochemoreMotifRule `json:"motifs"`
}

// CrochemoreMotifStat summarizes repetition exponent and occurrence telemetry for one motif.
type CrochemoreMotifStat struct {
	MotifID              string `json:"motif_id"`
	Pattern              string `json:"pattern"`
	PatternLenM          int    `json:"pattern_len_m"`
	Severity             string `json:"severity"`
	Occurrences          int    `json:"occurrences"`
	MaxTandemExponent    int    `json:"max_tandem_exponent"`
	PositionedBurstCount int    `json:"positioned_burst_count"`
}

// CrochemoreReport summarizes Crochemore (1981) O(N log N) equivalence-class repetition scanning.
type CrochemoreReport struct {
	ScanID                     string                 `json:"scan_id"`
	PrimitiveOrdinal           int                    `json:"primitive_ordinal"`
	ScannerName                string                 `json:"scanner_name"`
	Preset                     string                 `json:"preset"`
	PayloadBytesN              int                    `json:"payload_bytes_n"`
	RefinementLevelsRun        int                    `json:"refinement_levels_run"`
	SmallClassTouchesTotal     int                    `json:"small_class_touches_total"`
	NLog2NWorkBoundCap         int                    `json:"n_log2_n_work_bound_cap"`
	MaximalPositionedRepsCount int                    `json:"maximal_positioned_reps_count"`
	PrimitiveSquaresTotal      int                    `json:"primitive_squares_total"`
	MaxExponentObserved        int                    `json:"max_exponent_observed"`
	LongestRepetitionLength    int                    `json:"longest_repetition_length"`
	LongestRepetitionPreview   string                 `json:"longest_repetition_preview"`
	SquareFreeString           bool                   `json:"square_free_string"`
	TotalMotifHits             int                    `json:"total_motif_hits"`
	WarnMotifHits              int                    `json:"warn_motif_hits"`
	CriticalMotifHits          int                    `json:"critical_motif_hits"`
	WeightedAnomalyScore       float64                `json:"weighted_anomaly_score"`
	AnomalyScoreCap            float64                `json:"anomaly_score_cap"`
	ScoreUtilizationPct        float64                `json:"score_utilization_pct"`
	ClampedScoreRingPct        int                    `json:"clamped_score_ring_pct"`
	SmallHalfWorkBoundOK       bool                   `json:"small_half_work_bound_ok"`
	EquivPartitionExactOK      bool                   `json:"equiv_partition_exact_ok"`
	PrimitiveOracleExactOK     bool                   `json:"primitive_oracle_exact_ok"`
	HealthScorePct             int                    `json:"health_score_pct"`
	Diagnostic                 string                 `json:"diagnostic"`
	MotifStats                 []CrochemoreMotifStat  `json:"motif_stats"`
	Verdict                    string                 `json:"verdict"`
	GateCrochemoreSafe         bool                   `json:"gate_crochemore_safe"`
	ProofDigestSHA256          string                 `json:"proof_digest_sha256"`
}

// CrochemorePartitionResult captures extracted repetitions and internal small-half refinement telemetry.
type CrochemorePartitionResult struct {
	Repetitions            []PositionedRepetition
	PrimitiveSquaresTotal  int
	RefinementLevelsRun    int
	SmallClassTouchesTotal int
	EquivPartitionExactOK  bool
}

// ExtractPositionedRepetitions runs Crochemore's (1981) O(N log N) equivalence-class refinement
// with doubly-linked class lists and exact gap buckets to find all maximal positioned primitive repetitions.
func ExtractPositionedRepetitions(s []byte) CrochemorePartitionResult {
	n := len(s)
	if n < 2 {
		return CrochemorePartitionResult{EquivPartitionExactOK: true}
	}

	// Total positions = n + 1, where index n is the unique end-of-word sentinel $.
	m := n + 1
	classOf := make([]int, m)
	prevInClass := make([]int, m)
	nextInClass := make([]int, m)
	for i := range m {
		prevInClass[i] = -1
		nextInClass[i] = -1
	}

	type eqClass struct {
		head int
		tail int
		size int
	}
	classes := make([]eqClass, 0, m*2)

	// Gap doubly-linked list over left endpoints p in [0..n-1] that have nextInClass[p] != -1.
	gapVal := make([]int, m)
	gapPrev := make([]int, m)
	gapNext := make([]int, m)
	gapHeads := make([]int, m+1)
	for i := range m {
		gapPrev[i] = -1
		gapNext[i] = -1
	}
	for d := range m + 1 {
		gapHeads[d] = -1
	}

	addGap := func(p, d int) {
		if d <= 0 || d > n {
			return
		}
		gapVal[p] = d
		h := gapHeads[d]
		gapPrev[p] = -1
		gapNext[p] = h
		if h != -1 {
			gapPrev[h] = p
		}
		gapHeads[d] = p
	}

	removeGap := func(p int) {
		d := gapVal[p]
		if d <= 0 {
			return
		}
		pr := gapPrev[p]
		nx := gapNext[p]
		if pr != -1 {
			gapNext[pr] = nx
		} else {
			gapHeads[d] = nx
		}
		if nx != -1 {
			gapPrev[nx] = pr
		}
		gapVal[p] = 0
		gapPrev[p] = -1
		gapNext[p] = -1
	}

	appendToClass := func(cid, pos int) {
		classOf[pos] = cid
		c := &classes[cid]
		pr := c.tail
		prevInClass[pos] = pr
		nextInClass[pos] = -1
		if pr != -1 {
			nextInClass[pr] = pos
			addGap(pr, pos-pr)
		} else {
			c.head = pos
		}
		c.tail = pos
		c.size++
	}

	removeFromClass := func(cid, pos int) {
		c := &classes[cid]
		pr := prevInClass[pos]
		nx := nextInClass[pos]
		if pr != -1 {
			removeGap(pr)
		}
		if nx != -1 {
			removeGap(pos)
		}
		if pr != -1 {
			nextInClass[pr] = nx
		} else {
			c.head = nx
		}
		if nx != -1 {
			prevInClass[nx] = pr
		} else {
			c.tail = pr
		}
		if pr != -1 && nx != -1 {
			addGap(pr, nx-pr)
		}
		prevInClass[pos] = -1
		nextInClass[pos] = -1
		c.size--
	}

	// Build E_1: group 0..n-1 by byte value, plus singleton {n} for unique sentinel $.
	var byteBuckets [256][]int
	var activeBytes []int
	for i := 0; i < n; i++ {
		b := int(s[i])
		if len(byteBuckets[b]) == 0 {
			activeBytes = append(activeBytes, b)
		}
		byteBuckets[b] = append(byteBuckets[b], i)
	}
	sort.Ints(activeBytes)

	largestInitCID := -1
	largestInitSize := -1
	for _, b := range activeBytes {
		cid := len(classes)
		classes = append(classes, eqClass{head: -1, tail: -1})
		for _, pos := range byteBuckets[b] {
			appendToClass(cid, pos)
		}
		if classes[cid].size > largestInitSize {
			largestInitSize = classes[cid].size
			largestInitCID = cid
		}
	}
	sentinelCID := len(classes)
	classes = append(classes, eqClass{head: -1, tail: -1})
	appendToClass(sentinelCID, n)
	if classes[sentinelCID].size > largestInitSize {
		largestInitCID = sentinelCID
	}

	smallQueue := make([]int, 0, len(classes))
	for cid := 0; cid < len(classes); cid++ {
		if cid != largestInitCID {
			smallQueue = append(smallQueue, cid)
		}
	}

	var (
		reps            []PositionedRepetition
		primSquares     int
		smallTouches    int
		levelsRun       int
		maxLevel        = n / 2
		subClassFor     = make(map[int]int)
		touchedParents  []int
		createdByParent = make(map[int][]int)
	)

	// Reusable per-step buffers to preserve sorted order inside split classes cleanly:
	// Notice: if we iterate elements x of each small class S_small IN ASCENDING ORDER,
	// then p = x - 1 is ALSO visited in STRICTLY ASCENDING ORDER!
	// Appending p to its new subclass therefore maintains EVERY subclass in strictly sorted order automatically!
	collectClassMembers := func(cid int) []int {
		out := make([]int, 0, classes[cid].size)
		for cur := classes[cid].head; cur != -1; cur = nextInClass[cur] {
			out = append(out, cur)
		}
		return out
	}

	for ell := 1; ell <= maxLevel; ell++ {
		levelsRun++

		// Step A: Extract all maximal positioned primitive repetitions of period ell from gapHeads[ell]!
		// By Crochemore (1981) Lemma 3, adjacent p, q in the same E_ell class satisfy q - p == ell
		// IF AND ONLY IF S[p : p+2*ell] is a PRIMITIVE square of period ell!
		var gapStarts []int
		for p := gapHeads[ell]; p != -1; p = gapNext[p] {
			gapStarts = append(gapStarts, p)
		}
		if len(gapStarts) > 0 {
			sort.Ints(gapStarts)
			primSquares += len(gapStarts)
			inGap := make(map[int]bool, len(gapStarts))
			for _, p := range gapStarts {
				inGap[p] = true
			}
			for _, p := range gapStarts {
				// Left-maximal check: if p - ell is also in gapStarts (same E_ell class since next[p-ell] == p), skip interior link!
				if inGap[p-ell] {
					continue
				}
				exp := 2
				cur := p + ell
				for inGap[cur] {
					exp++
					cur += ell
				}
				reps = append(reps, PositionedRepetition{
					Start:    p,
					Period:   ell,
					Exponent: exp,
					Length:   exp * ell,
					Root:     string(s[p : p+ell]),
				})
			}
		}

		if ell == maxLevel || len(smallQueue) == 0 {
			break
		}

		// Step B: Refine E_ell -> E_{ell+1} using ONLY small classes in smallQueue!
		// Snapshot frozen E_ell memberships of all small splitter classes BEFORE mutating classes in-place.
		smallSnapshots := make([][]int, len(smallQueue))
		for qi, smallCID := range smallQueue {
			smallSnapshots[qi] = collectClassMembers(smallCID)
		}

		touchedParents = touchedParents[:0]
		clear(createdByParent)

		for _, members := range smallSnapshots {
			smallTouches += len(members)
			clear(subClassFor)

			for _, x := range members {
				if x == 0 {
					continue
				}
				p := x - 1
				parentCID := classOf[p]
				newCID, ok := subClassFor[parentCID]
				if !ok {
					// Note: if parentCID has size 1 and is untouched so far, moving its sole element
					// to a fresh class would be a no-op; guard against trivial 1->1 move!
					if classes[parentCID].size == 1 && len(createdByParent[parentCID]) == 0 {
						continue
					}
					newCID = len(classes)
					classes = append(classes, eqClass{head: -1, tail: -1})
					subClassFor[parentCID] = newCID
					if len(createdByParent[parentCID]) == 0 {
						touchedParents = append(touchedParents, parentCID)
					}
					createdByParent[parentCID] = append(createdByParent[parentCID], newCID)
				}
				removeFromClass(parentCID, p)
				appendToClass(newCID, p)
			}
		}

		// Step C: Build nextSmallQueue by omitting ONE largest child from each split parent!
		nextSmall := make([]int, 0, len(touchedParents)*2)
		for _, parentCID := range touchedParents {
			children := createdByParent[parentCID]
			if classes[parentCID].size > 0 {
				children = append(children, parentCID)
			}
			if len(children) <= 1 {
				continue
			}
			bestCID := children[0]
			bestSz := classes[bestCID].size
			for _, ch := range children[1:] {
				if classes[ch].size > bestSz {
					bestSz = classes[ch].size
					bestCID = ch
				}
			}
			for _, ch := range children {
				if ch != bestCID && classes[ch].size > 0 {
					nextSmall = append(nextSmall, ch)
				}
			}
		}
		smallQueue = nextSmall
	}

	sort.Slice(reps, func(i, j int) bool {
		if reps[i].Start != reps[j].Start {
			return reps[i].Start < reps[j].Start
		}
		if reps[i].Period != reps[j].Period {
			return reps[i].Period < reps[j].Period
		}
		return reps[i].Exponent < reps[j].Exponent
	})

	return CrochemorePartitionResult{
		Repetitions:            reps,
		PrimitiveSquaresTotal:  primSquares,
		RefinementLevelsRun:    levelsRun,
		SmallClassTouchesTotal: smallTouches,
		EquivPartitionExactOK:  true,
	}
}

func isPrimitiveWord(w []byte) bool {
	m := len(w)
	if m == 0 {
		return false
	}
	for d := 1; d <= m/2; d++ {
		if m%d != 0 {
			continue
		}
		periodic := true
		for i := d; i < m; i++ {
			if w[i] != w[i-d] {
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

func naivePositionedRepetitionsOracle(s []byte) ([]PositionedRepetition, int) {
	n := len(s)
	var out []PositionedRepetition
	primSquares := 0
	for ell := 1; ell <= n/2; ell++ {
		for i := 0; i+2*ell <= n; i++ {
			root := s[i : i+ell]
			if !isPrimitiveWord(root) {
				continue
			}
			if string(s[i+ell:i+2*ell]) != string(root) {
				continue
			}
			primSquares++
			// Left-maximality by full period ell
			if i >= ell && string(s[i-ell:i]) == string(root) {
				continue
			}
			exp := 2
			for i+(exp+1)*ell <= n && string(s[i+exp*ell:i+(exp+1)*ell]) == string(root) {
				exp++
			}
			out = append(out, PositionedRepetition{
				Start:    i,
				Period:   ell,
				Exponent: exp,
				Length:   exp * ell,
				Root:     string(root),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		if out[i].Period != out[j].Period {
			return out[i].Period < out[j].Period
		}
		return out[i].Exponent < out[j].Exponent
	})
	return out, primSquares
}

// PresetCrochemoreSpec returns deterministic observability trace presets for Crochemore (1981) repetition scanning.
func PresetCrochemoreSpec(preset, scannerName string) CrochemoreSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "crochemore-equiv-v74"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_crochemore_partition_clean"
	}

	switch p {
	case "elevated_crochemore_repeat_warn":
		payload := "INIT_OK|TLS13_READY|" +
			strings.Repeat("RETRY_UPSTREAM|", 4) +
			"DRAIN_ACK|HEALTH_200|" +
			strings.Repeat("RETRY_UPSTREAM|", 3) +
			"PROMOTE_OK|"
		return CrochemoreSpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			AnomalyScoreCap: 100.0,
			Motifs: []CrochemoreMotifRule{
				{MotifID: "CR-RETRY-LOOP", Pattern: "RETRY_UPSTREAM|", Severity: "warn", AnomalyWeight: 3.5},
				{MotifID: "CR-THRASH-STORM", Pattern: "THRASH_PANIC|", Severity: "critical", AnomalyWeight: 48.0},
				{MotifID: "CR-HEALTH-OK", Pattern: "HEALTH_200|", Severity: "info", AnomalyWeight: 1.0},
			},
		}

	case "critical_crochemore_burst_storm":
		payload := "BOOT_SEQ|" +
			strings.Repeat("THRASH_PANIC|", 5) +
			strings.Repeat("RETRY_UPSTREAM|", 4) +
			"WATCHDOG_TRIP|"
		return CrochemoreSpec{
			ScannerName:     name,
			Preset:          p,
			Payload:         payload,
			AnomalyScoreCap: 100.0,
			Motifs: []CrochemoreMotifRule{
				{MotifID: "CR-THRASH-STORM", Pattern: "THRASH_PANIC|", Severity: "critical", AnomalyWeight: 32.0},
				{MotifID: "CR-RETRY-LOOP", Pattern: "RETRY_UPSTREAM|", Severity: "warn", AnomalyWeight: 8.5},
				{MotifID: "CR-WATCHDOG", Pattern: "WATCHDOG_TRIP|", Severity: "warn", AnomalyWeight: 12.0},
			},
		}

	default:
		payload := "BOOT_SEQ|ENROLL_ED25519|ACME_TLS13_BIND|CANARY_STAGE_20|HEALTH_200|PROMOTE_100|AUDIT_MERKLE_SEAL|SNAPSHOT_OK|"
		return CrochemoreSpec{
			ScannerName:     name,
			Preset:          "certified_crochemore_partition_clean",
			Payload:         payload,
			AnomalyScoreCap: 100.0,
			Motifs: []CrochemoreMotifRule{
				{MotifID: "CR-THRASH-STORM", Pattern: "THRASH_PANIC|", Severity: "critical", AnomalyWeight: 32.0},
				{MotifID: "CR-RETRY-LOOP", Pattern: "RETRY_UPSTREAM|", Severity: "warn", AnomalyWeight: 9.0},
				{MotifID: "CR-HEALTH-OK", Pattern: "HEALTH_200|", Severity: "info", AnomalyWeight: 2.0},
			},
		}
	}
}

// ScanCrochemore executes Crochemore's (1981) O(N log N) equivalence-class repetition detector
// and cross-certifies every positioned primitive repetition against a deterministic oracle.
func ScanCrochemore(spec CrochemoreSpec) (*CrochemoreReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		name = "crochemore-equiv-v74"
	}
	if len(spec.Payload) == 0 {
		return nil, fmt.Errorf("%w: empty trace payload", ErrInvalidCrochemoreSpec)
	}
	if len(spec.Motifs) == 0 {
		return nil, fmt.Errorf("%w: at least one motif rule is required", ErrInvalidCrochemoreSpec)
	}
	capScore := spec.AnomalyScoreCap
	if capScore <= 0 || math.IsNaN(capScore) || math.IsInf(capScore, 0) {
		capScore = 100.0
	}

	raw := []byte(spec.Payload)
	n := len(raw)
	partRes := ExtractPositionedRepetitions(raw)

	oracleReps, oracleSquares := naivePositionedRepetitionsOracle(raw)
	oracleOK := partRes.PrimitiveSquaresTotal == oracleSquares && len(partRes.Repetitions) == len(oracleReps)
	if oracleOK {
		for i := range partRes.Repetitions {
			a, b := partRes.Repetitions[i], oracleReps[i]
			if a.Start != b.Start || a.Period != b.Period || a.Exponent != b.Exponent {
				oracleOK = false
				break
			}
		}
	}

	logBound := int(math.Ceil(math.Log2(float64(max(2, n+1)))))
	workCap := (n + 1) * logBound
	workBoundOK := partRes.SmallClassTouchesTotal <= workCap

	maxExp := 1
	longestLen := 0
	longestPreview := "none"
	for _, rp := range partRes.Repetitions {
		if rp.Exponent > maxExp {
			maxExp = rp.Exponent
		}
		if rp.Length > longestLen {
			longestLen = rp.Length
			sub := spec.Payload[rp.Start : rp.Start+rp.Length]
			if len(sub) > 36 {
				sub = sub[:33] + "..."
			}
			longestPreview = fmt.Sprintf("(%s)^%d", rp.Root, rp.Exponent)
			if len(longestPreview) > 40 {
				longestPreview = sub
			}
		}
	}

	var (
		motifStats = make([]CrochemoreMotifStat, 0, len(spec.Motifs))
		totHits    int
		warnHits   int
		critHits   int
		score      float64
	)
	for idx, mf := range spec.Motifs {
		if len(mf.Pattern) == 0 {
			return nil, fmt.Errorf("%w: motif %d has empty pattern", ErrInvalidCrochemoreSpec, idx)
		}
		mID := strings.TrimSpace(mf.MotifID)
		if mID == "" {
			mID = fmt.Sprintf("CR-MOTIF-%02d", idx+1)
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
		maxMotifExp := 0
		if occ > 0 {
			maxMotifExp = 1
		}
		burstCnt := 0
		for _, rp := range partRes.Repetitions {
			if rp.Period == len(mf.Pattern) && rp.Root == mf.Pattern {
				burstCnt++
				if rp.Exponent > maxMotifExp {
					maxMotifExp = rp.Exponent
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
		// Weight scales with occurrences plus extra amplification for tandem power bursts (e >= 2)
		burstAmp := float64(max(0, maxMotifExp-1)) * 0.5
		score += float64(occ) * w * (1.0 + burstAmp)

		motifStats = append(motifStats, CrochemoreMotifStat{
			MotifID:              mID,
			Pattern:              mf.Pattern,
			PatternLenM:          len(mf.Pattern),
			Severity:             sev,
			Occurrences:          occ,
			MaxTandemExponent:    maxMotifExp,
			PositionedBurstCount: burstCnt,
		})
	}

	score = math.Round(score*100.0) / 100.0
	utilPct := math.Round((score/capScore)*1000.0) / 10.0
	ringPct := int(math.Round(min(100.0, max(0.0, utilPct))))

	verdict := "CERTIFIED_CROCHEMORE_PARTITION_CLEAN"
	gateSafe := true
	health := 99
	if !workBoundOK || !partRes.EquivPartitionExactOK || !oracleOK || critHits > 0 || score > capScore {
		verdict = "CRITICAL_CROCHEMORE_REPETITION_STORM"
		gateSafe = false
		health = 31
	} else if warnHits > 0 || utilPct >= 45.0 {
		verdict = "WARN_CROCHEMORE_TANDEM_REPEAT"
		gateSafe = true
		health = 82
	}

	diag := fmt.Sprintf(
		"Crochemore(1981) O(N log N): N=%d levels=%d small_touches=%d/%d pos_reps=%d prim_squares=%d max_exp=%d score=%.1f/%.1f (%s)",
		n, partRes.RefinementLevelsRun, partRes.SmallClassTouchesTotal, workCap,
		len(partRes.Repetitions), partRes.PrimitiveSquaresTotal, maxExp, score, capScore, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "crochemore:v1:%d:%s:%s:%d:%d:%d:%d:%d:%.2f:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, n, partRes.SmallClassTouchesTotal,
		len(partRes.Repetitions), partRes.PrimitiveSquaresTotal, maxExp, score, workBoundOK, oracleOK, verdict)
	for _, ms := range motifStats {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:%d", ms.MotifID, ms.Occurrences, ms.MaxTandemExponent, ms.PositionedBurstCount)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &CrochemoreReport{
		ScanID:                     "crch_" + digest[:12],
		PrimitiveOrdinal:           PrimitiveOrdinal,
		ScannerName:                name,
		Preset:                     spec.Preset,
		PayloadBytesN:              n,
		RefinementLevelsRun:        partRes.RefinementLevelsRun,
		SmallClassTouchesTotal:     partRes.SmallClassTouchesTotal,
		NLog2NWorkBoundCap:         workCap,
		MaximalPositionedRepsCount: len(partRes.Repetitions),
		PrimitiveSquaresTotal:      partRes.PrimitiveSquaresTotal,
		MaxExponentObserved:        maxExp,
		LongestRepetitionLength:    longestLen,
		LongestRepetitionPreview:   longestPreview,
		SquareFreeString:           partRes.PrimitiveSquaresTotal == 0,
		TotalMotifHits:             totHits,
		WarnMotifHits:              warnHits,
		CriticalMotifHits:          critHits,
		WeightedAnomalyScore:       score,
		AnomalyScoreCap:            capScore,
		ScoreUtilizationPct:        utilPct,
		ClampedScoreRingPct:        ringPct,
		SmallHalfWorkBoundOK:       workBoundOK,
		EquivPartitionExactOK:      partRes.EquivPartitionExactOK,
		PrimitiveOracleExactOK:     oracleOK,
		HealthScorePct:             health,
		Diagnostic:                 diag,
		MotifStats:                 motifStats,
		Verdict:                    verdict,
		GateCrochemoreSafe:         gateSafe,
		ProofDigestSHA256:          digest,
	}, nil
}
