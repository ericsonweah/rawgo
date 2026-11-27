// Package paritygame implements Zielonka's recursive algorithm and monotone
// attractor decomposition for two-player infinite-duration turn-based Parity Games
// G = (V_0, V_1, E, Omega), synthesizing memoryless positional winning strategies
// for omega-regular reactive rollout controllers with closed-subgame cycle proofs.
package paritygame

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ParityVertex defines one state in the parity game (Owner 0 = Controller/Even, Owner 1 = Environment/Odd).
type ParityVertex struct {
	ID       string `json:"id"`
	Owner    int    `json:"owner"`    // 0 (Controller / Even) or 1 (Environment / Odd)
	Priority int    `json:"priority"` // Non-negative integer coloring Omega(v)
}

// ParityEdge defines a directed game transition From -> To with an action label.
type ParityEdge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Action string `json:"action"`
}

// ParityGameSpec configures a reactive controller synthesis instance.
type ParityGameSpec struct {
	ControllerName string         `json:"controller_name"`
	Preset         string         `json:"preset"`
	InitialVertex  string         `json:"initial_vertex"`
	Vertices       []ParityVertex `json:"vertices"`
	Edges          []ParityEdge   `json:"edges"`
}

// StrategyRuleItem records one synthesized memoryless positional decision sigma_i(u) = v.
type StrategyRuleItem struct {
	VertexID       string `json:"vertex_id"`
	Owner          int    `json:"owner"`
	Priority       int    `json:"priority"`
	WinningPlayer  int    `json:"winning_player"`
	ChosenTarget   string `json:"chosen_target"`
	ChosenAction   string `json:"chosen_action"`
}

// ParityCycleAudit records one elementary cycle induced by the winning positional strategy.
type ParityCycleAudit struct {
	CycleLabel  string `json:"cycle_label"`
	Winner      int    `json:"winner"`
	MaxPriority int    `json:"max_priority"`
	ParityValid bool   `json:"parity_valid"`
}

// ParityGameReport contains the exact W_0 / W_1 partition, memoryless controller strategy, and cycle proof.
type ParityGameReport struct {
	ProofID                     string             `json:"proof_id"`
	ControllerName              string             `json:"controller_name"`
	Preset                      string             `json:"preset"`
	InitialVertex               string             `json:"initial_vertex"`
	VerticesCount               int                `json:"vertices_count"`
	EdgesCount                  int                `json:"edges_count"`
	MaxPriorityD                int                `json:"max_priority_d"`
	DistinctPrioritiesCount     int                `json:"distinct_priorities_count"`
	ZielonkaRecursiveCalls      int                `json:"zielonka_recursive_calls"`
	AttractorFixpointSteps      int                `json:"attractor_fixpoint_steps"`
	WinningRegionW0             []string           `json:"winning_region_w0"`
	WinningRegionW1             []string           `json:"winning_region_w1"`
	InitialStateWonByController bool               `json:"initial_state_won_by_controller"`
	PositionalTrapVerified      bool               `json:"positional_trap_verified"`
	AllInducedCyclesParityValid bool               `json:"all_induced_cycles_parity_valid"`
	SynthesisScorePct           int                `json:"synthesis_score_pct"`
	Diagnostic                  string             `json:"diagnostic"`
	StrategyRules               []StrategyRuleItem `json:"strategy_rules"`
	InducedCycles               []ParityCycleAudit `json:"induced_cycles"`
	Verdict                     string             `json:"verdict"`
	GateSafe                    bool               `json:"gate_safe"`
	ProofDigestSHA256           string             `json:"proof_digest_sha256"`
}

// PresetParityGameSpec returns one of three canonical omega-regular rollout parity games.
func PresetParityGameSpec(preset, controllerName string) ParityGameSpec {
	name := strings.TrimSpace(controllerName)
	if name == "" {
		name = "zielonka-rollout-parity-v36"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_omega_liveness_winning_controller"
	}

	switch p {
	case "deep_alternation_recovery_loop_warn":
		// Priority index up to d=6 with peripheral dead-end degraded sink (in W_1) while init stays in W_0.
		return ParityGameSpec{
			ControllerName: name,
			Preset:         p,
			InitialVertex:  "canary_boot",
			Vertices: []ParityVertex{
				{ID: "canary_boot", Owner: 0, Priority: 1},
				{ID: "env_probe_jitter", Owner: 1, Priority: 3},
				{ID: "ctrl_epoch_fence", Owner: 0, Priority: 2},
				{ID: "env_quorum_stall", Owner: 1, Priority: 5},
				{ID: "ctrl_wal_replay", Owner: 0, Priority: 4},
				{ID: "cutover_steady", Owner: 0, Priority: 6},
				{ID: "unenced_split_trap", Owner: 1, Priority: 3},
			},
			Edges: []ParityEdge{
				{From: "canary_boot", To: "env_probe_jitter", Action: "arm_fenced_canary"},
				{From: "canary_boot", To: "unenced_split_trap", Action: "skip_epoch_fence"},
				{From: "env_probe_jitter", To: "ctrl_epoch_fence", Action: "socket_jitter"},
				{From: "env_probe_jitter", To: "env_quorum_stall", Action: "leader_hiccup"},
				{From: "ctrl_epoch_fence", To: "cutover_steady", Action: "promote_fenced"},
				{From: "env_quorum_stall", To: "ctrl_wal_replay", Action: "lease_timeout_fair"},
				{From: "ctrl_wal_replay", To: "ctrl_epoch_fence", Action: "reconcile_wal"},
				{From: "cutover_steady", To: "env_probe_jitter", Action: "steady_heartbeat"},
				{From: "unenced_split_trap", To: "unenced_split_trap", Action: "perpetual_split_brain"},
			},
		}
	case "unrealizable_liveness_starvation_env_wins":
		// Missing fairness assumption allows Environment (Player 1) at env_fault_gate to loop forever on odd priority 3!
		return ParityGameSpec{
			ControllerName: name,
			Preset:         p,
			InitialVertex:  "canary_boot",
			Vertices: []ParityVertex{
				{ID: "canary_boot", Owner: 0, Priority: 1},
				{ID: "env_fault_gate", Owner: 1, Priority: 3},
				{ID: "ctrl_retry_drain", Owner: 0, Priority: 2},
				{ID: "cutover_steady", Owner: 0, Priority: 4},
			},
			Edges: []ParityEdge{
				{From: "canary_boot", To: "env_fault_gate", Action: "stage_canary"},
				{From: "env_fault_gate", To: "ctrl_retry_drain", Action: "persistent_backpressure_stall"},
				{From: "env_fault_gate", To: "cutover_steady", Action: "nominal_ack"},
				{From: "ctrl_retry_drain", To: "env_fault_gate", Action: "retry_backoff"},
				{From: "cutover_steady", To: "env_fault_gate", Action: "health_poll"},
			},
		}
	default:
		// All vertices won by Controller (W_0 = V, W_1 = empty): every adversarial transient fault is steered into even priority 2 or 4!
		return ParityGameSpec{
			ControllerName: name,
			Preset:         "certified_omega_liveness_winning_controller",
			InitialVertex:  "canary_boot",
			Vertices: []ParityVertex{
				{ID: "canary_boot", Owner: 0, Priority: 1},
				{ID: "env_mesh_check", Owner: 1, Priority: 1},
				{ID: "ctrl_fast_promote", Owner: 0, Priority: 4},
				{ID: "ctrl_safe_rollback", Owner: 0, Priority: 2},
				{ID: "env_post_cutover", Owner: 1, Priority: 1},
				{ID: "steady_serving", Owner: 0, Priority: 2},
			},
			Edges: []ParityEdge{
				{From: "canary_boot", To: "env_mesh_check", Action: "launch_shadow_canary"},
				{From: "env_mesh_check", To: "ctrl_fast_promote", Action: "slo_green"},
				{From: "env_mesh_check", To: "ctrl_safe_rollback", Action: "transient_5xx_spike"},
				{From: "ctrl_fast_promote", To: "env_post_cutover", Action: "atomic_sni_cutover"},
				{From: "ctrl_safe_rollback", To: "env_mesh_check", Action: "drain_and_reseed"},
				{From: "env_post_cutover", To: "steady_serving", Action: "steady_traffic"},
				{From: "env_post_cutover", To: "ctrl_safe_rollback", Action: "late_regression_alert"},
				{From: "steady_serving", To: "env_post_cutover", Action: "continuous_watch"},
			},
		}
	}
}

type gameCtx struct {
	n              int
	idOf           []string
	idxOf          map[string]int
	owner          []int
	prio           []int
	outEdges       [][]edgeRef
	inEdges        [][]int
	recursiveCalls int
	attrSteps      int
}

type edgeRef struct {
	to     int
	action string
}

// SynthesizeParityController solves G = (V_0, V_1, E, Omega) via Zielonka's recursive algorithm
// and machine-checks closed-subgame trap invariants and induced cycle parities.
func SynthesizeParityController(spec ParityGameSpec) (*ParityGameReport, error) {
	n := len(spec.Vertices)
	if n == 0 || len(spec.Edges) == 0 {
		return nil, errors.New("paritygame: vertices and edges must be non-empty")
	}

	g := &gameCtx{
		n:        n,
		idOf:     make([]string, n),
		idxOf:    make(map[string]int, n),
		owner:    make([]int, n),
		prio:     make([]int, n),
		outEdges: make([][]edgeRef, n),
		inEdges:  make([][]int, n),
	}

	maxPrio := 0
	prioSet := make(map[int]bool)
	for i, v := range spec.Vertices {
		id := strings.TrimSpace(v.ID)
		if id == "" {
			return nil, errors.New("paritygame: empty vertex ID")
		}
		if _, dup := g.idxOf[id]; dup {
			return nil, fmt.Errorf("paritygame: duplicate vertex %q", id)
		}
		if v.Owner != 0 && v.Owner != 1 {
			return nil, fmt.Errorf("paritygame: vertex %q owner must be 0 or 1", id)
		}
		if v.Priority < 0 {
			return nil, fmt.Errorf("paritygame: vertex %q priority must be >= 0", id)
		}
		g.idOf[i] = id
		g.idxOf[id] = i
		g.owner[i] = v.Owner
		g.prio[i] = v.Priority
		if v.Priority > maxPrio {
			maxPrio = v.Priority
		}
		prioSet[v.Priority] = true
	}

	initIdx, ok := g.idxOf[strings.TrimSpace(spec.InitialVertex)]
	if !ok {
		return nil, fmt.Errorf("paritygame: initial_vertex %q not found", spec.InitialVertex)
	}

	for _, e := range spec.Edges {
		u, okU := g.idxOf[strings.TrimSpace(e.From)]
		w, okW := g.idxOf[strings.TrimSpace(e.To)]
		if !okU || !okW {
			return nil, fmt.Errorf("paritygame: edge %q -> %q references unknown vertex", e.From, e.To)
		}
		g.outEdges[u] = append(g.outEdges[u], edgeRef{to: w, action: e.Action})
		g.inEdges[w] = append(g.inEdges[w], u)
	}
	for u := 0; u < n; u++ {
		if len(g.outEdges[u]) == 0 {
			return nil, fmt.Errorf("paritygame: vertex %q is a deadlock sink (parity games require total outgoing edges)", g.idOf[u])
		}
	}

	active := make([]bool, n)
	for i := 0; i < n; i++ {
		active[i] = true
	}

	w0, w1, sig0, sig1 := g.zielonka(active)

	// Collect W_0 and W_1 names
	var w0Names, w1Names []string
	for u := 0; u < n; u++ {
		if w0[u] {
			w0Names = append(w0Names, g.idOf[u])
		}
		if w1[u] {
			w1Names = append(w1Names, g.idOf[u])
		}
	}

	// Verify exact partition & closed-trap property + induce strategy rules
	trapOK := len(w0Names)+len(w1Names) == n
	rules := make([]StrategyRuleItem, 0, n)
	chosenNext := make([]int, n)
	for u := 0; u < n; u++ {
		chosenNext[u] = -1
		if w0[u] && w1[u] {
			trapOK = false
		}
		winPlayer := 0
		if w1[u] {
			winPlayer = 1
		}
		winRegion := w0
		sig := sig0
		if winPlayer == 1 {
			winRegion = w1
			sig = sig1
		}

		if g.owner[u] == winPlayer {
			tgt := sig[u]
			actLabel := ""
			validEdge := false
			for _, er := range g.outEdges[u] {
				if er.to == tgt {
					validEdge = true
					actLabel = er.action
					break
				}
			}
			if !validEdge || !winRegion[tgt] {
				trapOK = false
			}
			chosenNext[u] = tgt
			rules = append(rules, StrategyRuleItem{
				VertexID:      g.idOf[u],
				Owner:         g.owner[u],
				Priority:      g.prio[u],
				WinningPlayer: winPlayer,
				ChosenTarget:  g.idOf[tgt],
				ChosenAction:  actLabel,
			})
		} else {
			// Opponent vertex inside winRegion: ALL outgoing edges must stay inside winRegion!
			firstTgt := g.outEdges[u][0].to
			firstAct := g.outEdges[u][0].action
			for _, er := range g.outEdges[u] {
				if !winRegion[er.to] {
					trapOK = false
				}
			}
			rules = append(rules, StrategyRuleItem{
				VertexID:      g.idOf[u],
				Owner:         g.owner[u],
				Priority:      g.prio[u],
				WinningPlayer: winPlayer,
				ChosenTarget:  g.idOf[firstTgt],
				ChosenAction:  firstAct + " (all env moves trapped)",
			})
		}
	}

	// Enumerate elementary cycles in G_{sigma_0}[W_0] and G_{sigma_1}[W_1] and verify parity!
	cycles0, ok0 := g.verifyInducedCycles(w0, 0, sig0)
	cycles1, ok1 := g.verifyInducedCycles(w1, 1, sig1)
	allCycles := append(cycles0, cycles1...)
	cyclesOK := ok0 && ok1

	initWon := w0[initIdx]
	verdict := "CERTIFIED_PARITY_WINNING_STRATEGY"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Certified Zielonka memoryless winning strategy on %s: init %s in W_0 (%d/%d states, %d cycles even-verified).",
		spec.ControllerName, spec.InitialVertex, len(w0Names), n, len(cycles0))

	if !initWon || !trapOK || !cyclesOK {
		verdict = "VIOLATED_ENV_ODD_CYCLE_WINNING_TRAP"
		gateSafe = false
		score = 18
		oddExample := "odd-priority livelock"
		if len(cycles1) > 0 {
			oddExample = fmt.Sprintf("%s (max_prio=%d)", cycles1[0].CycleLabel, cycles1[0].MaxPriority)
		}
		diag = fmt.Sprintf("Controller UNREALIZABLE from %s: state lies in Environment W_1 (%d states) via %s.",
			spec.InitialVertex, len(w1Names), oddExample)
	} else if maxPrio >= 6 || len(w1Names) > 0 {
		verdict = "WARN_HIGH_ALTERNATION_RECOVERY_LATENCY"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Controller wins from %s (W_0=%d, W_1=%d), but priority index d=%d requires %d Zielonka recursions to evade W_1 traps.",
			spec.InitialVertex, len(w0Names), len(w1Names), maxPrio, g.recursiveCalls)
	}

	canon := fmt.Sprintf("paritygame:v1|ctrl=%s|preset=%s|init=%s|w0=%s|w1=%s|calls=%d|verdict=%s",
		spec.ControllerName, spec.Preset, spec.InitialVertex,
		strings.Join(w0Names, ","), strings.Join(w1Names, ","), g.recursiveCalls, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &ParityGameReport{
		ProofID:                     "pg_" + digest[:12],
		ControllerName:              spec.ControllerName,
		Preset:                      spec.Preset,
		InitialVertex:               spec.InitialVertex,
		VerticesCount:               n,
		EdgesCount:                  len(spec.Edges),
		MaxPriorityD:                maxPrio,
		DistinctPrioritiesCount:     len(prioSet),
		ZielonkaRecursiveCalls:      g.recursiveCalls,
		AttractorFixpointSteps:      g.attrSteps,
		WinningRegionW0:             w0Names,
		WinningRegionW1:             w1Names,
		InitialStateWonByController: initWon,
		PositionalTrapVerified:      trapOK,
		AllInducedCyclesParityValid: cyclesOK,
		SynthesisScorePct:           score,
		Diagnostic:                  diag,
		StrategyRules:               rules,
		InducedCycles:               allCycles,
		Verdict:                     verdict,
		GateSafe:                    gateSafe,
		ProofDigestSHA256:           digest,
	}, nil
}

// attractor computes Attr_player(target, subgame) and returns (attrSet, strategyOnAttr).
func (g *gameCtx) attractor(player int, target, subgame []bool) ([]bool, map[int]int) {
	attr := make([]bool, g.n)
	strat := make(map[int]int)
	queue := make([]int, 0, g.n)

	for u := 0; u < g.n; u++ {
		if subgame[u] && target[u] {
			attr[u] = true
			queue = append(queue, u)
		}
	}

	for head := 0; head < len(queue); head++ {
		w := queue[head]
		g.attrSteps++
		for _, u := range g.inEdges[w] {
			if !subgame[u] || attr[u] {
				continue
			}
			if g.owner[u] == player {
				attr[u] = true
				strat[u] = w
				queue = append(queue, u)
			} else {
				allIn := true
				hasSubEdge := false
				for _, er := range g.outEdges[u] {
					if !subgame[er.to] {
						continue
					}
					hasSubEdge = true
					if !attr[er.to] {
						allIn = false
						break
					}
				}
				if hasSubEdge && allIn {
					attr[u] = true
					queue = append(queue, u)
				}
			}
		}
	}
	return attr, strat
}

func (g *gameCtx) zielonka(subgame []bool) (w0, w1 []bool, sig0, sig1 []int) {
	g.recursiveCalls++
	w0 = make([]bool, g.n)
	w1 = make([]bool, g.n)
	sig0 = make([]int, g.n)
	sig1 = make([]int, g.n)
	for i := 0; i < g.n; i++ {
		sig0[i] = -1
		sig1[i] = -1
	}

	maxP := -1
	empty := true
	for u := 0; u < g.n; u++ {
		if subgame[u] {
			empty = false
			if g.prio[u] > maxP {
				maxP = g.prio[u]
			}
		}
	}
	if empty {
		return w0, w1, sig0, sig1
	}

	player := maxP % 2
	opponent := 1 - player

	uSet := make([]bool, g.n)
	for u := 0; u < g.n; u++ {
		if subgame[u] && g.prio[u] == maxP {
			uSet[u] = true
		}
	}

	attrA, stratA := g.attractor(player, uSet, subgame)
	remA := make([]bool, g.n)
	for u := 0; u < g.n; u++ {
		remA[u] = subgame[u] && !attrA[u]
	}

	subW0, subW1, subSig0, subSig1 := g.zielonka(remA)
	oppW := subW1
	if opponent == 0 {
		oppW = subW0
	}
	oppEmpty := true
	for u := 0; u < g.n; u++ {
		if oppW[u] {
			oppEmpty = false
			break
		}
	}

	if oppEmpty {
		// Player wins entire subgame!
		winW := w0
		winSig := sig0
		subWinSig := subSig0
		if player == 1 {
			winW = w1
			winSig = sig1
			subWinSig = subSig1
		}
		for u := 0; u < g.n; u++ {
			if !subgame[u] {
				continue
			}
			winW[u] = true
			if g.owner[u] != player {
				continue
			}
			if remA[u] {
				winSig[u] = subWinSig[u]
			} else if tgt, ok := stratA[u]; ok {
				winSig[u] = tgt
			} else {
				// u in U: pick any edge staying inside subgame
				for _, er := range g.outEdges[u] {
					if subgame[er.to] {
						winSig[u] = er.to
						break
					}
				}
			}
		}
		return w0, w1, sig0, sig1
	}

	// Opponent wins at least oppW; attract to oppW in subgame
	attrB, stratB := g.attractor(opponent, oppW, subgame)
	remB := make([]bool, g.n)
	for u := 0; u < g.n; u++ {
		remB[u] = subgame[u] && !attrB[u]
	}
	remW0, remW1, remSig0, remSig1 := g.zielonka(remB)

	for u := 0; u < g.n; u++ {
		if remB[u] {
			w0[u] = remW0[u]
			w1[u] = remW1[u]
			sig0[u] = remSig0[u]
			sig1[u] = remSig1[u]
		} else if attrB[u] {
			if opponent == 0 {
				w0[u] = true
				if g.owner[u] == 0 {
					if oppW[u] {
						sig0[u] = subSig0[u]
					} else if tgt, ok := stratB[u]; ok {
						sig0[u] = tgt
					}
				}
			} else {
				w1[u] = true
				if g.owner[u] == 1 {
					if oppW[u] {
						sig1[u] = subSig1[u]
					} else if tgt, ok := stratB[u]; ok {
						sig1[u] = tgt
					}
				}
			}
		}
	}
	return w0, w1, sig0, sig1
}

func (g *gameCtx) verifyInducedCycles(region []bool, winner int, sig []int) ([]ParityCycleAudit, bool) {
	var audits []ParityCycleAudit
	allOK := true

	adj := make([][]int, g.n)
	for u := 0; u < g.n; u++ {
		if !region[u] {
			continue
		}
		if g.owner[u] == winner {
			if sig[u] >= 0 && region[sig[u]] {
				adj[u] = []int{sig[u]}
			}
		} else {
			for _, er := range g.outEdges[u] {
				if region[er.to] {
					adj[u] = append(adj[u], er.to)
				}
			}
		}
	}

	// Find elementary cycles starting at smallest vertex index s inside region
	for s := 0; s < g.n; s++ {
		if !region[s] {
			continue
		}
		visited := make([]bool, g.n)
		path := []int{s}
		visited[s] = true

		var dfs func(cur int)
		dfs = func(cur int) {
			for _, nxt := range adj[cur] {
				if nxt < s {
					continue
				}
				if nxt == s {
					maxP := 0
					names := make([]string, len(path)+1)
					for i, idx := range path {
						names[i] = g.idOf[idx]
						if g.prio[idx] > maxP {
							maxP = g.prio[idx]
						}
					}
					names[len(path)] = g.idOf[s]
					valid := (maxP % 2) == winner
					if !valid {
						allOK = false
					}
					audits = append(audits, ParityCycleAudit{
						CycleLabel:  strings.Join(names, " -> "),
						Winner:      winner,
						MaxPriority: maxP,
						ParityValid: valid,
					})
				} else if !visited[nxt] {
					visited[nxt] = true
					path = append(path, nxt)
					dfs(nxt)
					path = path[:len(path)-1]
					visited[nxt] = false
				}
			}
		}
		dfs(s)
	}

	sort.Slice(audits, func(i, j int) bool {
		if audits[i].Winner != audits[j].Winner {
			return audits[i].Winner < audits[j].Winner
		}
		return audits[i].MaxPriority > audits[j].MaxPriority
	})
	return audits, allOK
}
