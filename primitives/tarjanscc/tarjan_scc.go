// Package tarjanscc implements Tarjan's O(V + E) single-pass DFS low-link
// Strongly Connected Components (SCC) condensation, topological rollout wave
// layering, and Aspvall-Plass-Tarjan linear-time 2-SAT guard satisfiability
// with exact contradiction cycle extraction.
package tarjanscc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// DependencyEdge represents a rollout precedence edge FromService -> ToService
// (FromService must roll out before ToService).
type DependencyEdge struct {
	FromService string `json:"from_service"`
	ToService   string `json:"to_service"`
}

// GuardClause2SAT represents (LitA OR LitB) where a literal is "flag" or "!flag".
type GuardClause2SAT struct {
	LitA string `json:"lit_a"`
	LitB string `json:"lit_b"`
}

// TarjanSCCSpec configures a Tarjan SCC DAG condensation + 2-SAT verification.
type TarjanSCCSpec struct {
	GraphName           string            `json:"graph_name"`
	Preset              string            `json:"preset"`
	Services            []string          `json:"services"`
	Dependencies        []DependencyEdge  `json:"dependencies"`
	GuardVars           []string          `json:"guard_vars"`
	Clauses2SAT         []GuardClause2SAT `json:"clauses_2sat"`
	MaxAllowedSCCSize   int               `json:"max_allowed_scc_size"`
	MaxRolloutWavesCap  int               `json:"max_rollout_waves_cap"`
}

// SCCWaveComponent summarizes one condensed SCC in the quotient rollout DAG.
type SCCWaveComponent struct {
	ComponentID       int      `json:"component_id"`
	WaveDepth         int      `json:"wave_depth"`
	Members           []string `json:"members"`
	MemberCount       int      `json:"member_count"`
	IsCyclicLockstep  bool     `json:"is_cyclic_lockstep"`
	ClampedWaveBarPct int      `json:"clamped_wave_bar_pct"`
}

// GuardAssignmentItem summarizes the 2-SAT truth assignment for one rollout guard flag.
type GuardAssignmentItem struct {
	VarName       string `json:"var_name"`
	AssignedValue bool   `json:"assigned_value"`
	Conflicted    bool   `json:"conflicted"`
}

// TarjanSCCReport certifies O(V + E) SCC quotient DAG acyclicity and 2-SAT guard realizability.
type TarjanSCCReport struct {
	ProofID                     string                `json:"proof_id"`
	GraphName                   string                `json:"graph_name"`
	Preset                      string                `json:"preset"`
	ServicesCount               int                   `json:"services_count"`
	DependenciesCount           int                   `json:"dependencies_count"`
	SCCCount                    int                   `json:"scc_count"`
	MaxSCCSize                  int                   `json:"max_scc_size"`
	RolloutWavesCount           int                   `json:"rollout_waves_count"`
	MaxRolloutWavesCap          int                   `json:"max_rollout_waves_cap"`
	Clauses2SATCount            int                   `json:"clauses_2sat_count"`
	WaveBudgetUtilizationPct    float64               `json:"wave_budget_utilization_pct"`
	ClampedWaveRingPct          int                   `json:"clamped_wave_ring_pct"`
	QuotientDAGAcyclicVerified  bool                  `json:"quotient_dag_acyclic_verified"`
	TwoSATSatisfiable           bool                  `json:"two_sat_satisfiable"`
	AllClausesVerified          bool                  `json:"all_clauses_verified"`
	ContradictionWitness        string                `json:"contradiction_witness,omitempty"`
	AssuranceScorePct           int                   `json:"assurance_score_pct"`
	Diagnostic                  string                `json:"diagnostic"`
	CondensedComponents         []SCCWaveComponent    `json:"condensed_components"`
	GuardAssignments            []GuardAssignmentItem `json:"guard_assignments"`
	Verdict                     string                `json:"verdict"`
	GateRealizable              bool                  `json:"gate_realizable"`
	ProofDigestSHA256           string                `json:"proof_digest_sha256"`
}

// PresetTarjanSCCSpec returns deterministic microservice dependency + 2-SAT rollout presets.
func PresetTarjanSCCSpec(preset, graphName string) TarjanSCCSpec {
	name := strings.TrimSpace(graphName)
	if name == "" {
		name = "tarjanscc-rollout-2sat-v43"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_tarjan_dag_2sat_condensation"
	}

	services := []string{"vault-kms", "pg-ledger", "redis-session", "auth-idp", "billing-api", "edge-gateway"}
	vars := []string{"mtls_v2", "dual_write", "shadow_read", "http3_quic"}

	switch p {
	case "coupled_tight_entangled_scc_wave_warn":
		return TarjanSCCSpec{
			GraphName:          name,
			Preset:             p,
			Services:           services,
			MaxAllowedSCCSize:  2, // atomic co-cutover pair permitted with warning
			MaxRolloutWavesCap: 6,
			Dependencies: []DependencyEdge{
				{FromService: "vault-kms", ToService: "pg-ledger"},
				{FromService: "pg-ledger", ToService: "redis-session"},
				{FromService: "redis-session", ToService: "pg-ledger"}, // 2-node lockstep co-deployment pair!
				{FromService: "redis-session", ToService: "auth-idp"},
				{FromService: "auth-idp", ToService: "billing-api"},
				{FromService: "billing-api", ToService: "edge-gateway"},
			},
			GuardVars: vars,
			Clauses2SAT: []GuardClause2SAT{
				{LitA: "mtls_v2", LitB: "dual_write"},
				{LitA: "!dual_write", LitB: "shadow_read"},
				{LitA: "!shadow_read", LitB: "http3_quic"},
				{LitA: "mtls_v2", LitB: "!http3_quic"},
			},
		}
	case "circular_dependency_2sat_contradiction_breach":
		return TarjanSCCSpec{
			GraphName:          name,
			Preset:             p,
			Services:           services,
			MaxAllowedSCCSize:  1,
			MaxRolloutWavesCap: 6,
			Dependencies: []DependencyEdge{
				{FromService: "vault-kms", ToService: "pg-ledger"},
				{FromService: "pg-ledger", ToService: "auth-idp"},
				{FromService: "auth-idp", ToService: "billing-api"},
				{FromService: "billing-api", ToService: "edge-gateway"},
				{FromService: "edge-gateway", ToService: "auth-idp"}, // 3-service circular deadlock!
			},
			GuardVars: vars,
			Clauses2SAT: []GuardClause2SAT{
				{LitA: "mtls_v2", LitB: "dual_write"},
				{LitA: "!mtls_v2", LitB: "dual_write"},  // forces dual_write = true
				{LitA: "!dual_write", LitB: "shadow_read"},
				{LitA: "!dual_write", LitB: "!shadow_read"}, // forces dual_write = false -> UNSAT!
			},
		}
	default:
		return TarjanSCCSpec{
			GraphName:          name,
			Preset:             "certified_tarjan_dag_2sat_condensation",
			Services:           services,
			MaxAllowedSCCSize:  1,
			MaxRolloutWavesCap: 6,
			Dependencies: []DependencyEdge{
				{FromService: "vault-kms", ToService: "pg-ledger"},
				{FromService: "vault-kms", ToService: "redis-session"},
				{FromService: "pg-ledger", ToService: "auth-idp"},
				{FromService: "redis-session", ToService: "auth-idp"},
				{FromService: "pg-ledger", ToService: "billing-api"},
				{FromService: "auth-idp", ToService: "edge-gateway"},
				{FromService: "billing-api", ToService: "edge-gateway"},
			},
			GuardVars: vars,
			Clauses2SAT: []GuardClause2SAT{
				{LitA: "mtls_v2", LitB: "!http3_quic"},
				{LitA: "dual_write", LitB: "!shadow_read"},
				{LitA: "mtls_v2", LitB: "dual_write"},
				{LitA: "!shadow_read", LitB: "http3_quic"},
				{LitA: "mtls_v2", LitB: "mtls_v2"},
			},
		}
	}
}

// runTarjanDFS executes single-pass O(V + E) Tarjan SCC decomposition.
// Note: Tarjan emits SCCs in reverse topological order (sink SCCs have sccID 0, source SCCs have sccID K-1).
func runTarjanDFS(n int, adj [][]int) (sccOf []int, sccs [][]int) {
	index := make([]int, n)
	lowlink := make([]int, n)
	onStack := make([]bool, n)
	sccOf = make([]int, n)
	for i := 0; i < n; i++ {
		index[i] = -1
		sccOf[i] = -1
	}
	var stack []int
	curIdx := 0

	var strongConnect func(v int)
	strongConnect = func(v int) {
		index[v] = curIdx
		lowlink[v] = curIdx
		curIdx++
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if index[w] == -1 {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] && index[w] < lowlink[v] {
				lowlink[v] = index[w]
			}
		}

		if lowlink[v] == index[v] {
			compID := len(sccs)
			var comp []int
			for {
				top := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[top] = false
				sccOf[top] = compID
				comp = append(comp, top)
				if top == v {
					break
				}
			}
			sccs = append(sccs, comp)
		}
	}

	for v := 0; v < n; v++ {
		if index[v] == -1 {
			strongConnect(v)
		}
	}
	return sccOf, sccs
}

func bfsShortestPath(n, src, dst int, adj [][]int) []int {
	parent := make([]int, n)
	for i := range parent {
		parent[i] = -1
	}
	parent[src] = src
	q := []int{src}
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		if u == dst {
			break
		}
		for _, w := range adj[u] {
			if parent[w] == -1 {
				parent[w] = u
				q = append(q, w)
			}
		}
	}
	if parent[dst] == -1 {
		return nil
	}
	var path []int
	for cur := dst; cur != src; cur = parent[cur] {
		path = append(path, cur)
	}
	path = append(path, src)
	slices.Reverse(path)
	return path
}

// CondenseTarjanSCC runs Tarjan O(V + E) SCC condensation + Aspvall-Plass-Tarjan 2-SAT verification.
func CondenseTarjanSCC(spec TarjanSCCSpec) (*TarjanSCCReport, error) {
	nSvc := len(spec.Services)
	if nSvc < 2 {
		return nil, errors.New("tarjanscc: at least two services are required")
	}
	svcIdx := make(map[string]int, nSvc)
	for i, sv := range spec.Services {
		clean := strings.TrimSpace(sv)
		if clean == "" {
			return nil, errors.New("tarjanscc: empty service name")
		}
		svcIdx[clean] = i
	}

	depAdj := make([][]int, nSvc)
	for _, ed := range spec.Dependencies {
		u, okU := svcIdx[strings.TrimSpace(ed.FromService)]
		v, okV := svcIdx[strings.TrimSpace(ed.ToService)]
		if !okU || !okV {
			return nil, fmt.Errorf("tarjanscc: unknown service in dependency %s->%s", ed.FromService, ed.ToService)
		}
		depAdj[u] = append(depAdj[u], v)
	}

	rawSCCOf, rawSCCs := runTarjanDFS(nSvc, depAdj)
	kSCC := len(rawSCCs)

	// Reverse rawSCCs so topological order is 0 .. kSCC-1 (source SCCs first, sink SCCs last).
	topoSCCs := make([][]int, kSCC)
	topoIDOf := make([]int, nSvc)
	for rawID, comp := range rawSCCs {
		topoID := kSCC - 1 - rawID
		sortedComp := append([]int(nil), comp...)
		slices.Sort(sortedComp)
		topoSCCs[topoID] = sortedComp
		for _, v := range sortedComp {
			topoIDOf[v] = topoID
		}
	}
	_ = rawSCCOf

	// Verify quotient DAG acyclicity (every inter-SCC edge must have topoID[u] < topoID[v])
	// and compute exact rollout wave depth (longest path in quotient DAG + 1).
	dagAcyclic := true
	waveDepth := make([]int, kSCC)
	maxWave := 0
	maxSCCSize := 0
	var cyclicWitness string

	for c := 0; c < kSCC; c++ {
		if len(topoSCCs[c]) > maxSCCSize {
			maxSCCSize = len(topoSCCs[c])
		}
		if len(topoSCCs[c]) > 1 && cyclicWitness == "" {
			names := make([]string, len(topoSCCs[c]))
			for i, v := range topoSCCs[c] {
				names[i] = spec.Services[v]
			}
			names = append(names, spec.Services[topoSCCs[c][0]])
			cyclicWitness = strings.Join(names, " -> ")
		}
		for _, u := range topoSCCs[c] {
			for _, v := range depAdj[u] {
				cv := topoIDOf[v]
				if cv == c {
					continue
				}
				if cv < c {
					dagAcyclic = false
				} else if waveDepth[c]+1 > waveDepth[cv] {
					waveDepth[cv] = waveDepth[c] + 1
				}
			}
		}
		if waveDepth[c]+1 > maxWave {
			maxWave = waveDepth[c] + 1
		}
	}

	maxWavesCap := spec.MaxRolloutWavesCap
	if maxWavesCap <= 0 {
		maxWavesCap = nSvc
	}
	maxAllowedSCC := spec.MaxAllowedSCCSize
	if maxAllowedSCC <= 0 {
		maxAllowedSCC = 1
	}

	compItems := make([]SCCWaveComponent, kSCC)
	for c := 0; c < kSCC; c++ {
		members := make([]string, len(topoSCCs[c]))
		for i, v := range topoSCCs[c] {
			members[i] = spec.Services[v]
		}
		barPct := clampInt(int(math.Round((float64(waveDepth[c]+1)/float64(max(1, maxWave)))*100.0)), 10, 100)
		compItems[c] = SCCWaveComponent{
			ComponentID:       c,
			WaveDepth:         waveDepth[c],
			Members:           members,
			MemberCount:       len(members),
			IsCyclicLockstep:  len(members) > 1,
			ClampedWaveBarPct: barPct,
		}
	}

	// 2. Aspvall-Plass-Tarjan O(V + E) 2-SAT solver on guard variables.
	nVars := len(spec.GuardVars)
	varIdx := make(map[string]int, nVars)
	for i, gv := range spec.GuardVars {
		varIdx[strings.TrimSpace(gv)] = i
	}
	parseLit := func(raw string) (int, error) {
		s := strings.TrimSpace(raw)
		neg := false
		if strings.HasPrefix(s, "!") {
			neg = true
			s = strings.TrimSpace(s[1:])
		}
		idx, ok := varIdx[s]
		if !ok {
			return 0, fmt.Errorf("tarjanscc: unknown 2-SAT variable %q", s)
		}
		if neg {
			return 2*idx + 1, nil
		}
		return 2 * idx, nil
	}
	litLabel := func(lit int) string {
		v := spec.GuardVars[lit/2]
		if lit%2 == 1 {
			return "!" + v
		}
		return v
	}

	impAdj := make([][]int, 2*nVars)
	for _, cl := range spec.Clauses2SAT {
		la, errA := parseLit(cl.LitA)
		if errA != nil {
			return nil, errA
		}
		lb, errB := parseLit(cl.LitB)
		if errB != nil {
			return nil, errB
		}
		// (la OR lb) <=> (!la -> lb) AND (!lb -> la)
		impAdj[la^1] = append(impAdj[la^1], lb)
		impAdj[lb^1] = append(impAdj[lb^1], la)
	}

	twoSATComp, _ := runTarjanDFS(2*nVars, impAdj)
	twoSATSolveOK := true
	conflictVar := -1
	assigns := make([]GuardAssignmentItem, nVars)

	for i, gv := range spec.GuardVars {
		posSCC := twoSATComp[2*i]
		negSCC := twoSATComp[2*i+1]
		conf := posSCC == negSCC
		if conf {
			twoSATSolveOK = false
			if conflictVar == -1 {
				conflictVar = i
			}
		}
		// Smaller raw Tarjan SCC index means closer to sink in implication graph!
		val := posSCC < negSCC
		assigns[i] = GuardAssignmentItem{
			VarName:       gv,
			AssignedValue: val,
			Conflicted:    conf,
		}
	}

	allClausesOK := twoSATSolveOK
	if twoSATSolveOK {
		evalLit := func(raw string) bool {
			lit, _ := parseLit(raw)
			v := assigns[lit/2].AssignedValue
			if lit%2 == 1 {
				return !v
			}
			return v
		}
		for _, cl := range spec.Clauses2SAT {
			if !evalLit(cl.LitA) && !evalLit(cl.LitB) {
				allClausesOK = false
				break
			}
		}
	} else if conflictVar >= 0 {
		fwd := bfsShortestPath(2*nVars, 2*conflictVar, 2*conflictVar+1, impAdj)
		bwd := bfsShortestPath(2*nVars, 2*conflictVar+1, 2*conflictVar, impAdj)
		var chain []string
		for _, l := range fwd {
			chain = append(chain, litLabel(l))
		}
		if len(bwd) > 1 {
			for _, l := range bwd[1:] {
				chain = append(chain, litLabel(l))
			}
		}
		twoSATTrace := strings.Join(chain, " => ")
		if cyclicWitness != "" {
			cyclicWitness = cyclicWitness + " | 2-SAT: " + twoSATTrace
		} else {
			cyclicWitness = twoSATTrace
		}
	}

	waveUtilPct := (float64(maxWave) / float64(max(1, maxWavesCap))) * 100.0
	if !twoSATSolveOK || maxSCCSize > maxAllowedSCC {
		waveUtilPct = 100.0
	}
	ringPct := clampInt(int(math.Round(waveUtilPct)), 0, 100)

	verdict := "CERTIFIED_TARJAN_DAG_2SAT_REALIZABLE"
	gateRealizable := true
	score := 99
	diag := fmt.Sprintf("Tarjan O(V+E) condensed %d services into %d singleton DAG waves (%d levels <= %d cap) and satisfied all %d 2-SAT guard clauses.",
		nSvc, kSCC, maxWave, maxWavesCap, len(spec.Clauses2SAT))

	if !dagAcyclic || !twoSATSolveOK || !allClausesOK || maxSCCSize > maxAllowedSCC || maxWave > maxWavesCap {
		verdict = "VIOLATED_TARJAN_CYCLE_OR_2SAT_UNSAT"
		gateRealizable = false
		score = 18
		diag = fmt.Sprintf("Tarjan deadlock/contradiction witness (max SCC=%d > %d, 2-SAT=%v): %s.",
			maxSCCSize, maxAllowedSCC, twoSATSolveOK, cyclicWitness)
	} else if maxSCCSize > 1 || waveUtilPct >= 80.0 {
		verdict = "WARN_TARJAN_COUPLED_SCC_LOCKSTEP"
		gateRealizable = true
		score = 83
		diag = fmt.Sprintf("Tarjan condensed %d SCCs across %d/%d waves (max lockstep SCC=%d: %s); 2-SAT guards satisfied.",
			kSCC, maxWave, maxWavesCap, maxSCCSize, cyclicWitness)
	}

	gname := strings.TrimSpace(spec.GraphName)
	if gname == "" {
		gname = "tarjanscc-rollout-2sat-v43"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}

	digestPayload := fmt.Sprintf("tarjanscc|%s|%s|%d|%d|%d|%v|%s|%s",
		gname, preset, kSCC, maxSCCSize, maxWave, twoSATSolveOK, cyclicWitness, verdict)
	sum := sha256.Sum256([]byte(digestPayload))
	digestHex := hex.EncodeToString(sum[:])

	return &TarjanSCCReport{
		ProofID:                    "tscc_" + digestHex[:12],
		GraphName:                  gname,
		Preset:                     preset,
		ServicesCount:              nSvc,
		DependenciesCount:          len(spec.Dependencies),
		SCCCount:                   kSCC,
		MaxSCCSize:                 maxSCCSize,
		RolloutWavesCount:          maxWave,
		MaxRolloutWavesCap:         maxWavesCap,
		Clauses2SATCount:           len(spec.Clauses2SAT),
		WaveBudgetUtilizationPct:   round4(waveUtilPct),
		ClampedWaveRingPct:         ringPct,
		QuotientDAGAcyclicVerified: dagAcyclic,
		TwoSATSatisfiable:          twoSATSolveOK,
		AllClausesVerified:         allClausesOK,
		ContradictionWitness:       cyclicWitness,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		CondensedComponents:        compItems,
		GuardAssignments:           assigns,
		Verdict:                    verdict,
		GateRealizable:             gateRealizable,
		ProofDigestSHA256:          digestHex,
	}, nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round4(v float64) float64 {
	return math.Round(v*1e4) / 1e4
}
