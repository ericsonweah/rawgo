package maxplus

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Verdict constants for Max-Plus Tropical Semiring & Karp Cycle-Mean Timed Event-Graph analysis.
const (
	VerdictCertifiedTropicalBounded = "CERTIFIED_TROPICAL_CYCLE_MEAN_BOUNDED"
	VerdictWarnCriticalCircuitGraze = "WARN_CRITICAL_CIRCUIT_ZERO_SLACK_GRAZE"
	VerdictViolatedTropicalSLABreach = "VIOLATED_TROPICAL_CYCLE_SLA_BREACH"
)

// negInf represents the tropical additive identity epsilon = -infinity (absent arc).
const negInf = -1e15

// TropicalArc defines a precedence/feedback constraint x_to(k) >= x_from(k - tokens) + delay_ms.
// In 1-step state-expanded Timed Event-Graph matrix form x(k+1) = A (x) x(k), a 1-token arc
// from j -> i has entry A[i][j] = delay_ms; 0-token DAG arcs are resolved via Kleene closure A_0^* (+) A_1!
type TropicalArc struct {
	FromStage string  `json:"from_stage"`
	ToStage   string  `json:"to_stage"`
	DelayMS   float64 `json:"delay_ms"`
	Tokens    int     `json:"tokens"` // 0 = intra-epoch precedence, 1 = inter-epoch feedback buffer
}

// MaxPlusSpec configures a synchronized multi-stage release Timed Event-Graph over (max, +).
type MaxPlusSpec struct {
	PipelineName        string        `json:"pipeline_name"`
	Preset              string        `json:"preset"`
	CyclePeriodBudgetMS float64       `json:"cycle_period_budget_ms"`
	HorizonEpochs       int           `json:"horizon_epochs"`
	Stages              []string      `json:"stages"`
	Arcs                []TropicalArc `json:"arcs"`
}

// StageSlackAudit reports earliest-start, latest-start, tropical eigenvector coordinate, and slack per stage.
type StageSlackAudit struct {
	StageIndex       int     `json:"stage_index"`
	StageName        string  `json:"stage_name"`
	EarliestEpochMS  float64 `json:"earliest_epoch_ms"`
	LatestEpochMS    float64 `json:"latest_epoch_ms"`
	SlackMS          float64 `json:"slack_ms"`
	EigenCoordV      float64 `json:"eigen_coord_v"`
	OnCriticalCycle  bool    `json:"on_critical_cycle"`
}

// CycleAudit records an elementary directed circuit in the expanded 1-token tropical matrix M = A_0^* (x) A_1.
type CycleAudit struct {
	CircuitLabel string  `json:"circuit_label"`
	LengthEdges  int     `json:"length_edges"`
	TotalWeight  float64 `json:"total_weight"`
	CycleMeanMS  float64 `json:"cycle_mean_ms"`
	IsCritical   bool    `json:"is_critical"`
}

// MaxPlusReport summarizes Karp maximum cycle mean, Kleene star eigenvector verification, and stage slacks.
type MaxPlusReport struct {
	ProofID                   string            `json:"proof_id"`
	PipelineName              string            `json:"pipeline_name"`
	Preset                    string            `json:"preset"`
	StagesCount               int               `json:"stages_count"`
	ArcsCount                 int               `json:"arcs_count"`
	KarpCycleMeanMS           float64           `json:"karp_cycle_mean_ms"`
	ExactEnumeratedMeanMS     float64           `json:"exact_enumerated_mean_ms"`
	CyclePeriodBudgetMS       float64           `json:"cycle_period_budget_ms"`
	ThroughputCyclesPerMin    float64           `json:"throughput_cycles_per_min"`
	BudgetUtilizationPct      float64           `json:"budget_utilization_pct"`
	CriticalCircuit           string            `json:"critical_circuit"`
	CriticalStagesCount       int               `json:"critical_stages_count"`
	EigenvectorResidual       float64           `json:"eigenvector_residual"`
	KarpExactAgreement        bool              `json:"karp_exact_agreement"`
	KleeneStarConverged       bool              `json:"kleene_star_converged"`
	EigenEquationVerified     bool              `json:"eigen_equation_verified"`
	PerformanceScorePct       int               `json:"performance_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	StageAudits               []StageSlackAudit `json:"stage_audits"`
	TopCircuits               []CycleAudit      `json:"top_circuits"`
	Verdict                   string            `json:"verdict"`
	GateSafe                  bool              `json:"gate_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// PresetMaxPlusSpec returns deterministic 6-stage release Timed Event-Graph regimes for Wave 31.
func PresetMaxPlusSpec(preset, pipelineName string) MaxPlusSpec {
	name := strings.TrimSpace(pipelineName)
	if name == "" {
		name = "release-dag-tropical-teg-v35"
	}
	stages := []string{
		"git-fetch",
		"compile-go",
		"layer-seal",
		"canary-stage",
		"health-barrier",
		"cutover-commit",
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "tight_critical_circuit_bottleneck_warn":
		// Intra-epoch DAG: 0->1 (12ms) -> 2 (9ms) -> 3 (11ms) -> 4 (14ms) -> 5 (8ms)
		// Feedback 1-token arcs:
		// 4 -> 3 has 1-token recycle 41.5ms => M[3][3] >= M[3][4]? Wait: M = A0^* (x) A1:
		// Path 3 ->(14ms,0tok) 4 ->(41.5ms,1tok) 3 gives 1-epoch self-loop weight 55.5ms in [88%, 100%] of 60ms!
		return MaxPlusSpec{
			PipelineName:        name,
			Preset:              p,
			CyclePeriodBudgetMS: 60.0,
			HorizonEpochs:       12,
			Stages:              stages,
			Arcs: []TropicalArc{
				{FromStage: "git-fetch", ToStage: "compile-go", DelayMS: 12.0, Tokens: 0},
				{FromStage: "compile-go", ToStage: "layer-seal", DelayMS: 9.0, Tokens: 0},
				{FromStage: "layer-seal", ToStage: "canary-stage", DelayMS: 11.0, Tokens: 0},
				{FromStage: "canary-stage", ToStage: "health-barrier", DelayMS: 14.0, Tokens: 0},
				{FromStage: "health-barrier", ToStage: "cutover-commit", DelayMS: 8.0, Tokens: 0},
				// 1-token recycle locks
				{FromStage: "compile-go", ToStage: "git-fetch", DelayMS: 16.0, Tokens: 1},
				{FromStage: "health-barrier", ToStage: "canary-stage", DelayMS: 41.5, Tokens: 1},
				{FromStage: "cutover-commit", ToStage: "compile-go", DelayMS: 14.0, Tokens: 1},
				{FromStage: "cutover-commit", ToStage: "git-fetch", DelayMS: 2.0, Tokens: 1},
			},
		}
	case "violated_positive_feedback_cycle_breach":
		// Unbuffered global lock: cutover-commit -> git-fetch (1-token 42ms) after 54ms forward chain = 96.0ms > 60.0ms SLA!
		return MaxPlusSpec{
			PipelineName:        name,
			Preset:              p,
			CyclePeriodBudgetMS: 60.0,
			HorizonEpochs:       12,
			Stages:              stages,
			Arcs: []TropicalArc{
				{FromStage: "git-fetch", ToStage: "compile-go", DelayMS: 14.0, Tokens: 0},
				{FromStage: "compile-go", ToStage: "layer-seal", DelayMS: 11.0, Tokens: 0},
				{FromStage: "layer-seal", ToStage: "canary-stage", DelayMS: 10.0, Tokens: 0},
				{FromStage: "canary-stage", ToStage: "health-barrier", DelayMS: 12.0, Tokens: 0},
				{FromStage: "health-barrier", ToStage: "cutover-commit", DelayMS: 9.0, Tokens: 0},
				{FromStage: "cutover-commit", ToStage: "git-fetch", DelayMS: 42.0, Tokens: 1},
				{FromStage: "health-barrier", ToStage: "canary-stage", DelayMS: 36.0, Tokens: 1},
			},
		}
	default:
		// Certified pipelined TEG: each 1-token feedback loop is tightly decoupled:
		// - git-fetch ->(10) compile-go ->(18, 1tok) git-fetch = 28ms
		// - compile-go ->(8) layer-seal ->(9) canary-stage ->(15, 1tok) compile-go = 32ms
		// - canary-stage ->(11) health-barrier ->(31, 1tok) canary-stage = 42ms (critical circuit <= 60ms!)
		// - health-barrier ->(7) cutover-commit ->(22, 1tok) health-barrier = 29ms
		// - cutover-commit ->(4, 1tok) git-fetch (2-epoch cycle mean = (10+8+9+11+7+4)/1 = 49? Wait: make cutover -> layer-seal 4ms -> 9+11+7+4 = 31ms, and layer-seal -> git-fetch 1tok 12ms -> (10+8+12)/1 = 30ms!)
		if p == "" {
			p = "certified_sub_sla_tropical_pipeline"
		}
		return MaxPlusSpec{
			PipelineName:        name,
			Preset:              p,
			CyclePeriodBudgetMS: 60.0,
			HorizonEpochs:       12,
			Stages:              stages,
			Arcs: []TropicalArc{
				{FromStage: "git-fetch", ToStage: "compile-go", DelayMS: 10.0, Tokens: 0},
				{FromStage: "compile-go", ToStage: "layer-seal", DelayMS: 8.0, Tokens: 0},
				{FromStage: "layer-seal", ToStage: "canary-stage", DelayMS: 9.0, Tokens: 0},
				{FromStage: "canary-stage", ToStage: "health-barrier", DelayMS: 11.0, Tokens: 0},
				{FromStage: "health-barrier", ToStage: "cutover-commit", DelayMS: 7.0, Tokens: 0},
				// Pipelined 1-token stage-level feedback buffers
				{FromStage: "compile-go", ToStage: "git-fetch", DelayMS: 18.0, Tokens: 1},
				{FromStage: "layer-seal", ToStage: "git-fetch", DelayMS: 12.0, Tokens: 1},
				{FromStage: "canary-stage", ToStage: "compile-go", DelayMS: 15.0, Tokens: 1},
				{FromStage: "health-barrier", ToStage: "canary-stage", DelayMS: 31.0, Tokens: 1},
				{FromStage: "cutover-commit", ToStage: "layer-seal", DelayMS: 8.0, Tokens: 1},
			},
		}
	}
}

func tropAdd(a, b float64) float64 {
	if a <= negInf/2 && b <= negInf/2 {
		return negInf
	}
	if a > b {
		return a
	}
	return b
}

func tropMul(a, b float64) float64 {
	if a <= negInf/2 || b <= negInf/2 {
		return negInf
	}
	return a + b
}

func newTropMatrix(n int) [][]float64 {
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			m[i][j] = negInf
		}
	}
	return m
}

func tropMatMul(a, b [][]float64) [][]float64 {
	n := len(a)
	c := newTropMatrix(n)
	for i := 0; i < n; i++ {
		for k := 0; k < n; k++ {
			if a[i][k] <= negInf/2 {
				continue
			}
			for j := 0; j < n; j++ {
				if b[k][j] <= negInf/2 {
					continue
				}
				c[i][j] = tropAdd(c[i][j], a[i][k]+b[k][j])
			}
		}
	}
	return c
}

// kleeneStar computes B^* = I (+) B (+) B^2 (+) ... via tropical Floyd-Warshall and checks for positive cycles.
func kleeneStar(b [][]float64) ([][]float64, bool) {
	n := len(b)
	star := newTropMatrix(n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			star[i][j] = b[i][j]
		}
		star[i][i] = tropAdd(star[i][i], 0.0)
	}
	for k := 0; k < n; k++ {
		for i := 0; i < n; i++ {
			if star[i][k] <= negInf/2 {
				continue
			}
			for j := 0; j < n; j++ {
				if star[k][j] <= negInf/2 {
					continue
				}
				cand := star[i][k] + star[k][j]
				if cand > star[i][j]+1e-12 {
					star[i][j] = cand
				}
			}
		}
	}
	for i := 0; i < n; i++ {
		if star[i][i] > 1e-9 {
			return star, false
		}
	}
	return star, true
}

// AnalyzeTropicalEventGraph solves x(k+1) = M (x) x(k) where M = A_0^* (x) A_1 over the (max, +) dioid.
func AnalyzeTropicalEventGraph(spec MaxPlusSpec) (*MaxPlusReport, error) {
	n := len(spec.Stages)
	if n < 2 || n > 16 {
		return nil, errors.New("maxplus: stages count must be in [2, 16]")
	}
	if spec.CyclePeriodBudgetMS <= 0 {
		return nil, errors.New("maxplus: cycle_period_budget_ms must be positive")
	}
	idxOf := make(map[string]int, n)
	for i, s := range spec.Stages {
		clean := strings.TrimSpace(s)
		if clean == "" {
			return nil, errors.New("maxplus: empty stage name")
		}
		idxOf[clean] = i
	}

	a0 := newTropMatrix(n)
	a1 := newTropMatrix(n)
	hasFeedback := false
	for _, arc := range spec.Arcs {
		u, okU := idxOf[strings.TrimSpace(arc.FromStage)]
		v, okV := idxOf[strings.TrimSpace(arc.ToStage)]
		if !okU || !okV {
			return nil, fmt.Errorf("maxplus: unknown stage in arc %q -> %q", arc.FromStage, arc.ToStage)
		}
		if arc.DelayMS < 0 {
			return nil, errors.New("maxplus: arc delay_ms must be non-negative")
		}
		switch arc.Tokens {
		case 0:
			// x_v(k) >= x_u(k) + delay => A0[v][u] = max(A0[v][u], delay)
			a0[v][u] = tropAdd(a0[v][u], arc.DelayMS)
		case 1:
			// x_v(k+1) >= x_u(k) + delay => A1[v][u] = max(A1[v][u], delay)
			a1[v][u] = tropAdd(a1[v][u], arc.DelayMS)
			hasFeedback = true
		default:
			return nil, errors.New("maxplus: arc tokens must be 0 or 1")
		}
	}
	if !hasFeedback {
		return nil, errors.New("maxplus: at least one 1-token feedback arc is required")
	}

	// Resolve 0-token intra-epoch precedence closure A0^* (must have no positive 0-token cycles!).
	a0Star, a0DAGOK := kleeneStar(a0)
	if !a0DAGOK {
		return nil, errors.New("maxplus: zero-token deadlock cycle with positive delay detected")
	}

	// State-transition recurrence x(k+1) = M (x) x(k) with M = A0^* (x) A1.
	// Entry M[i][j] means x_i(k+1) >= M[i][j] + x_j(k), i.e. dependency edge j -> i in epoch transition graph,
	// or equivalently in row-operator form d_{k+1}[i] = max_j (M[i][j] + d_k[j]).
	M := tropMatMul(a0Star, a1)

	// 1. Karp's Algorithm on M:
	// d[k][i] = max weight of a k-step walk ending at row i from uniform d[0][j] = 0.
	d := make([][]float64, n+1)
	d[0] = make([]float64, n)
	for k := 1; k <= n; k++ {
		d[k] = make([]float64, n)
		for i := 0; i < n; i++ {
			best := negInf
			for j := 0; j < n; j++ {
				best = tropAdd(best, tropMul(M[i][j], d[k-1][j]))
			}
			d[k][i] = best
		}
	}

	karpLambda := negInf
	for i := 0; i < n; i++ {
		if d[n][i] <= negInf/2 {
			continue
		}
		minAvg := math.Inf(1)
		valid := false
		for k := 0; k < n; k++ {
			if d[k][i] <= negInf/2 {
				continue
			}
			avg := (d[n][i] - d[k][i]) / float64(n-k)
			if avg < minAvg {
				minAvg = avg
				valid = true
			}
		}
		if valid && minAvg > karpLambda {
			karpLambda = minAvg
		}
	}
	if karpLambda <= negInf/2 {
		return nil, errors.New("maxplus: transition matrix M has no directed cycles")
	}

	// 2. Exact Elementary Directed Cycle Enumeration on graph G(M) where edge j -> i has weight M[i][j]:
	var circuits []CycleAudit
	visited := make([]bool, n)
	path := make([]int, 0, n+1)

	var dfsCycles func(start, cur int, weight float64)
	dfsCycles = func(start, cur int, weight float64) {
		for next := start; next < n; next++ {
			// Edge cur -> next corresponds to x_next(k+1) >= M[next][cur] + x_cur(k)
			w := M[next][cur]
			if w <= negInf/2 {
				continue
			}
			if next == start {
				L := len(path)
				tot := weight + w
				mean := tot / float64(L)
				names := make([]string, L+1)
				for idx, st := range path {
					names[idx] = spec.Stages[st]
				}
				names[L] = spec.Stages[start]
				circuits = append(circuits, CycleAudit{
					CircuitLabel: strings.Join(names, " -> "),
					LengthEdges:  L,
					TotalWeight:  tot,
					CycleMeanMS:  mean,
				})
			} else if !visited[next] {
				visited[next] = true
				path = append(path, next)
				dfsCycles(start, next, weight+w)
				path = path[:len(path)-1]
				visited[next] = false
			}
		}
	}
	for s := 0; s < n; s++ {
		visited[s] = true
		path = append(path[:0], s)
		dfsCycles(s, s, 0.0)
		visited[s] = false
	}

	sort.Slice(circuits, func(i, j int) bool {
		if math.Abs(circuits[i].CycleMeanMS-circuits[j].CycleMeanMS) > 1e-9 {
			return circuits[i].CycleMeanMS > circuits[j].CycleMeanMS
		}
		return circuits[i].CircuitLabel < circuits[j].CircuitLabel
	})

	enumLambda := karpLambda
	critCircuitLabel := spec.Stages[0]
	criticalStageSet := make(map[int]bool)
	if len(circuits) > 0 {
		enumLambda = circuits[0].CycleMeanMS
		critCircuitLabel = circuits[0].CircuitLabel
	}
	for i := range circuits {
		if math.Abs(circuits[i].CycleMeanMS-enumLambda) <= 1e-7 {
			circuits[i].IsCritical = true
			for idx, stName := range spec.Stages {
				if strings.Contains(circuits[i].CircuitLabel, stName) {
					criticalStageSet[idx] = true
				}
			}
		}
	}
	karpAgrees := math.Abs(karpLambda-enumLambda) <= 1e-6
	lambda := enumLambda

	// 3. Normalized matrix M_norm = M - lambda and Kleene Star M_norm^* for Tropical Eigenvector v:
	mNorm := newTropMatrix(n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if M[i][j] > negInf/2 {
				mNorm[i][j] = M[i][j] - lambda
			}
		}
	}
	mStar, kleeneOK := kleeneStar(mNorm)

	// Pick a critical node cStar with mNorm^+[cStar][cStar] == 0 and form v_i = mStar[i][cStar].
	// For strongly connected / reachable TEGs, M (x) v = lambda (x) v!
	mPlus := tropMatMul(mNorm, mStar)
	cStar := 0
	for i := 0; i < n; i++ {
		if math.Abs(mPlus[i][i]) <= 1e-7 {
			cStar = i
			criticalStageSet[i] = true
			break
		}
	}
	v := make([]float64, n)
	minV := math.Inf(1)
	for i := 0; i < n; i++ {
		v[i] = mStar[i][cStar]
		if v[i] > negInf/2 && v[i] < minV {
			minV = v[i]
		}
	}
	if !math.IsInf(minV, 0) {
		for i := 0; i < n; i++ {
			if v[i] > negInf/2 {
				v[i] -= minV
			} else {
				v[i] = 0
			}
		}
	}

	// Verify M (x) v == lambda + v across all stages that can reach / are reached by cStar:
	maxEigRes := 0.0
	for i := 0; i < n; i++ {
		lhs := negInf
		for j := 0; j < n; j++ {
			lhs = tropAdd(lhs, tropMul(M[i][j], v[j]))
		}
		if lhs > negInf/2 {
			res := math.Abs(lhs - (lambda + v[i]))
			if res > maxEigRes {
				maxEigRes = res
			}
		}
	}
	eigenOK := maxEigRes <= 1e-6

	// 4. Intra-epoch Earliest-Start E_i = max_j A0^*[i][j]*0 and Latest-Start L_i backward from terminal make-span:
	earliest := make([]float64, n)
	makespan := 0.0
	for i := 0; i < n; i++ {
		best := 0.0
		for j := 0; j < n; j++ {
			if a0Star[i][j] > best {
				best = a0Star[i][j]
			}
		}
		earliest[i] = best
		if best > makespan {
			makespan = best
		}
	}
	// Latest intra-epoch completion time without delaying makespan OR violating steady-state cycle period:
	horizonRef := math.Max(makespan, lambda)
	latest := make([]float64, n)
	for j := 0; j < n; j++ {
		minLatest := horizonRef
		for i := 0; i < n; i++ {
			if a0Star[i][j] > negInf/2 {
				cand := horizonRef - a0Star[i][j]
				if cand < minLatest {
					minLatest = cand
				}
			}
		}
		latest[j] = minLatest
	}

	stageAudits := make([]StageSlackAudit, n)
	for i := 0; i < n; i++ {
		slack := math.Max(0.0, latest[i]-earliest[i])
		onCrit := criticalStageSet[i]
		if onCrit {
			slack = 0.0
			latest[i] = earliest[i]
		}
		stageAudits[i] = StageSlackAudit{
			StageIndex:      i,
			StageName:       spec.Stages[i],
			EarliestEpochMS: earliest[i],
			LatestEpochMS:   latest[i],
			SlackMS:         slack,
			EigenCoordV:     v[i],
			OnCriticalCycle: onCrit,
		}
	}

	topCircuits := circuits
	if len(topCircuits) > 5 {
		topCircuits = topCircuits[:5]
	}

	utilPct := (lambda / spec.CyclePeriodBudgetMS) * 100.0
	throughputCPM := 60000.0 / math.Max(lambda, 1e-6)

	verdict := VerdictCertifiedTropicalBounded
	gateSafe := true
	score := int(math.Round(math.Max(0, math.Min(99, 100.0-utilPct*0.45))))
	diag := fmt.Sprintf("Certified tropical TEG cycle mean lambda*=%.2fms <= %.2fms SLA (%.1f%% utilization, %.1f cycles/min, critical=%s).",
		lambda, spec.CyclePeriodBudgetMS, utilPct, throughputCPM, critCircuitLabel)

	if lambda > spec.CyclePeriodBudgetMS+1e-9 || !kleeneOK || !karpAgrees {
		verdict = VerdictViolatedTropicalSLABreach
		gateSafe = false
		score = int(math.Max(0, math.Round(100.0-utilPct*0.85)))
		diag = fmt.Sprintf("Tropical TEG BREACHED cycle SLA: Karp lambda*=%.2fms > budget %.2fms (%.1f%% utilization on critical circuit %s).",
			lambda, spec.CyclePeriodBudgetMS, utilPct, critCircuitLabel)
	} else if utilPct >= 88.0 {
		verdict = VerdictWarnCriticalCircuitGraze
		gateSafe = true
		score = 73
		diag = fmt.Sprintf("Tropical critical circuit %s grazes SLA ceiling: lambda*=%.2fms in [88%%, 100%%] of %.2fms (%.1f%% utilization, %d zero-slack stages).",
			critCircuitLabel, lambda, spec.CyclePeriodBudgetMS, utilPct, len(criticalStageSet))
	}

	canon := fmt.Sprintf("maxplus|%s|%s|%.6f|%.6f|%.6f|%s|%s",
		spec.PipelineName, spec.Preset, lambda, enumLambda, spec.CyclePeriodBudgetMS, critCircuitLabel, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &MaxPlusReport{
		ProofID:                "mp_" + digest[:12],
		PipelineName:           spec.PipelineName,
		Preset:                 spec.Preset,
		StagesCount:            n,
		ArcsCount:              len(spec.Arcs),
		KarpCycleMeanMS:        lambda,
		ExactEnumeratedMeanMS:  enumLambda,
		CyclePeriodBudgetMS:    spec.CyclePeriodBudgetMS,
		ThroughputCyclesPerMin: throughputCPM,
		BudgetUtilizationPct:   utilPct,
		CriticalCircuit:        critCircuitLabel,
		CriticalStagesCount:    len(criticalStageSet),
		EigenvectorResidual:    maxEigRes,
		KarpExactAgreement:     karpAgrees,
		KleeneStarConverged:    kleeneOK,
		EigenEquationVerified:  eigenOK,
		PerformanceScorePct:    score,
		Diagnostic:             diag,
		StageAudits:            stageAudits,
		TopCircuits:            topCircuits,
		Verdict:                verdict,
		GateSafe:               gateSafe,
		ProofDigestSHA256:      digest,
	}, nil
}
