// Package floydcycle implements Floyd's tortoise-and-hare and Brent's power-of-two
// teleportation O(1)-space cycle-finding certifiers for deterministic supervision
// state-transition automata, extracting exact transient tail mu and fundamental period lambda.
package floydcycle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// StateTransition defines one deterministic out-degree-1 state rule s -> NextState.
type StateTransition struct {
	StateName  string `json:"state_name"`
	NextState  string `json:"next_state"`
	IsLivelock bool   `json:"is_livelock"`
}

// FloydCycleSpec configures a Brent-Floyd O(1)-space state-machine orbit certification.
type FloydCycleSpec struct {
	MachineName       string            `json:"machine_name"`
	Preset            string            `json:"preset"`
	InitialState      string            `json:"initial_state"`
	MaxTransientMuCap int               `json:"max_transient_mu_cap"`
	MaxCyclePeriodCap int               `json:"max_cycle_period_cap"`
	Transitions       []StateTransition `json:"transitions"`
}

// OrbitTraceStep records one state along the rho-orbit (tail [0..mu-1] + cycle [mu..mu+lambda-1]).
type OrbitTraceStep struct {
	OrbitIndex        int    `json:"orbit_index"`
	StateName         string `json:"state_name"`
	NextState         string `json:"next_state"`
	PhaseRole         string `json:"phase_role"`
	ClampedPhasePct   int    `json:"clamped_phase_pct"`
}

// FloydCycleReport summarizes a Brent-Floyd O(1)-space state-machine orbit proof.
type FloydCycleReport struct {
	ProofID                string           `json:"proof_id"`
	MachineName            string           `json:"machine_name"`
	Preset                 string           `json:"preset"`
	TotalStatesCount       int              `json:"total_states_count"`
	InitialState           string           `json:"initial_state"`
	CycleEntryState        string           `json:"cycle_entry_state"`
	TransientTailMu        int              `json:"transient_tail_mu"`
	MaxTransientMuCap      int              `json:"max_transient_mu_cap"`
	CyclePeriodLambda      int              `json:"cycle_period_lambda"`
	MaxCyclePeriodCap      int              `json:"max_cycle_period_cap"`
	RhoOrbitLength         int              `json:"rho_orbit_length"`
	FloydTransitionEvals   int              `json:"floyd_transition_evals"`
	BrentTransitionEvals   int              `json:"brent_transition_evals"`
	BrentSavedEvals        int              `json:"brent_saved_evals"`
	OrbitUtilizationPct    float64          `json:"orbit_utilization_pct"`
	ClampedOrbitRingPct    int              `json:"clamped_orbit_ring_pct"`
	ContainsLivelockState  bool             `json:"contains_livelock_state"`
	BrentFloydAgreementOK  bool             `json:"brent_floyd_agreement_ok"`
	RhoIdentityVerified    bool             `json:"rho_identity_verified"`
	AssuranceScorePct      int              `json:"assurance_score_pct"`
	Diagnostic             string           `json:"diagnostic"`
	OrbitSteps             []OrbitTraceStep `json:"orbit_steps"`
	Verdict                string           `json:"verdict"`
	GateFloydCycleSafe     bool             `json:"gate_floyd_cycle_safe"`
	ProofDigestSHA256      string           `json:"proof_digest_sha256"`
}

// PresetFloydCycleSpec returns one of three deterministic 16-state supervision automata.
func PresetFloydCycleSpec(preset, machineName string) FloydCycleSpec {
	name := strings.TrimSpace(machineName)
	if name == "" {
		name = "brent-floyd-supervision-v58"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_brent_floyd_steady_heartbeat_orbit"
	}

	switch p {
	case "long_transient_warmup_orbit_near_cap_warn":
		// 7-step cold-cache warmup tail (mu = 7 vs cap = 8 -> 87.5% warn band) into 5-state quorum heartbeat cycle (lambda = 5 <= 6).
		return FloydCycleSpec{
			MachineName:       name,
			Preset:            p,
			InitialState:      "boot-0",
			MaxTransientMuCap: 8,
			MaxCyclePeriodCap: 6,
			Transitions: []StateTransition{
				{StateName: "boot-0", NextState: "tls-pin-1"},
				{StateName: "tls-pin-1", NextState: "cgroup-2"},
				{StateName: "cgroup-2", NextState: "seccomp-3"},
				{StateName: "seccomp-3", NextState: "snapshot-4"},
				{StateName: "snapshot-4", NextState: "wal-replay-5"},
				{StateName: "wal-replay-5", NextState: "warm-cache-6"},
				{StateName: "warm-cache-6", NextState: "hb-leader"},
				{StateName: "hb-leader", NextState: "hb-quorum"},
				{StateName: "hb-quorum", NextState: "hb-lease"},
				{StateName: "hb-lease", NextState: "hb-metrics"},
				{StateName: "hb-metrics", NextState: "hb-commit"},
				{StateName: "hb-commit", NextState: "hb-leader"},
				{StateName: "idle-a", NextState: "hb-leader"},
				{StateName: "idle-b", NextState: "idle-a"},
				{StateName: "drain-0", NextState: "hb-lease"},
				{StateName: "drain-1", NextState: "drain-0"},
			},
		}

	case "unauthorized_flap_livelock_cycle_breach":
		// 2-step tail into a 9-state crash-restart livelock loop (lambda = 9 > cap 6, ContainsLivelockState = true).
		return FloydCycleSpec{
			MachineName:       name,
			Preset:            p,
			InitialState:      "boot-0",
			MaxTransientMuCap: 8,
			MaxCyclePeriodCap: 6,
			Transitions: []StateTransition{
				{StateName: "boot-0", NextState: "probe-1"},
				{StateName: "probe-1", NextState: "flap-oom-0"},
				{StateName: "flap-oom-0", NextState: "flap-backoff-1", IsLivelock: true},
				{StateName: "flap-backoff-1", NextState: "flap-respawn-2", IsLivelock: true},
				{StateName: "flap-respawn-2", NextState: "flap-bind-3", IsLivelock: true},
				{StateName: "flap-bind-3", NextState: "flap-timeout-4", IsLivelock: true},
				{StateName: "flap-timeout-4", NextState: "flap-fence-5", IsLivelock: true},
				{StateName: "flap-fence-5", NextState: "flap-abort-6", IsLivelock: true},
				{StateName: "flap-abort-6", NextState: "flap-kill-7", IsLivelock: true},
				{StateName: "flap-kill-7", NextState: "flap-reset-8", IsLivelock: true},
				{StateName: "flap-reset-8", NextState: "flap-oom-0", IsLivelock: true},
				{StateName: "hb-leader", NextState: "hb-quorum"},
				{StateName: "hb-quorum", NextState: "hb-leader"},
				{StateName: "spare-0", NextState: "hb-leader"},
				{StateName: "spare-1", NextState: "spare-0"},
				{StateName: "spare-2", NextState: "spare-1"},
			},
		}

	default:
		// Certified 4-step boot tail (mu = 4 / 8 = 50%) into 4-state steady heartbeat cycle (lambda = 4 / 6 = 66.7%).
		return FloydCycleSpec{
			MachineName:       name,
			Preset:            "certified_brent_floyd_steady_heartbeat_orbit",
			InitialState:      "boot-init",
			MaxTransientMuCap: 8,
			MaxCyclePeriodCap: 6,
			Transitions: []StateTransition{
				{StateName: "boot-init", NextState: "tls-pin"},
				{StateName: "tls-pin", NextState: "cgroup-mount"},
				{StateName: "cgroup-mount", NextState: "warm-probe"},
				{StateName: "warm-probe", NextState: "hb-leader"},
				{StateName: "hb-leader", NextState: "hb-quorum"},
				{StateName: "hb-quorum", NextState: "hb-lease"},
				{StateName: "hb-lease", NextState: "hb-commit"},
				{StateName: "hb-commit", NextState: "hb-leader"},
				{StateName: "standby-0", NextState: "hb-leader"},
				{StateName: "standby-1", NextState: "standby-0"},
				{StateName: "canary-0", NextState: "warm-probe"},
				{StateName: "canary-1", NextState: "canary-0"},
				{StateName: "audit-0", NextState: "hb-quorum"},
				{StateName: "audit-1", NextState: "audit-0"},
				{StateName: "reconcile-0", NextState: "hb-lease"},
				{StateName: "reconcile-1", NextState: "reconcile-0"},
			},
		}
	}
}

// CertifyFloydCycle executes Floyd's tortoise-hare and Brent's teleporting cycle algorithms in O(1) space.
func CertifyFloydCycle(spec FloydCycleSpec) (*FloydCycleReport, error) {
	name := strings.TrimSpace(spec.MachineName)
	if name == "" {
		return nil, errors.New("floydcycle: machine_name is required")
	}
	n := len(spec.Transitions)
	if n < 2 {
		return nil, errors.New("floydcycle: at least 2 state transitions are required")
	}
	if spec.MaxTransientMuCap < 0 || spec.MaxCyclePeriodCap < 1 {
		return nil, errors.New("floydcycle: invalid mu or lambda cap")
	}

	idxByName := make(map[string]int, n)
	names := make([]string, n)
	livelock := make([]bool, n)
	for i, tr := range spec.Transitions {
		st := strings.TrimSpace(tr.StateName)
		if st == "" {
			return nil, errors.New("floydcycle: empty state_name")
		}
		if _, dup := idxByName[st]; dup {
			return nil, fmt.Errorf("floydcycle: duplicate state %q", st)
		}
		idxByName[st] = i
		names[i] = st
		livelock[i] = tr.IsLivelock
	}

	nextIdx := make([]int, n)
	for i, tr := range spec.Transitions {
		nx, ok := idxByName[strings.TrimSpace(tr.NextState)]
		if !ok {
			return nil, fmt.Errorf("floydcycle: state %q points to unknown next_state %q", names[i], tr.NextState)
		}
		nextIdx[i] = nx
	}

	s0, okS0 := idxByName[strings.TrimSpace(spec.InitialState)]
	if !okS0 {
		return nil, fmt.Errorf("floydcycle: unknown initial_state %q", spec.InitialState)
	}

	// 1. Floyd's Tortoise-and-Hare O(1) pointer algorithm
	floydEvals := 0
	stepFloyd := func(x int) int {
		floydEvals++
		return nextIdx[x]
	}
	tortoise := stepFloyd(s0)
	hare := stepFloyd(stepFloyd(s0))
	for tortoise != hare {
		tortoise = stepFloyd(tortoise)
		hare = stepFloyd(stepFloyd(hare))
	}
	floydMu := 0
	tortoise = s0
	for tortoise != hare {
		tortoise = stepFloyd(tortoise)
		hare = stepFloyd(hare)
		floydMu++
	}
	floydEntry := tortoise
	floydLambda := 1
	hare = stepFloyd(tortoise)
	for tortoise != hare {
		hare = stepFloyd(hare)
		floydLambda++
	}

	// 2. Brent's Power-of-Two Teleportation O(1) pointer algorithm
	brentEvals := 0
	stepBrent := func(x int) int {
		brentEvals++
		return nextIdx[x]
	}
	power := 1
	brentLambda := 1
	bTort := s0
	bHare := stepBrent(s0)
	for bTort != bHare {
		if power == brentLambda {
			bTort = bHare
			power *= 2
			brentLambda = 0
		}
		bHare = stepBrent(bHare)
		brentLambda++
	}
	bTort = s0
	bHare = s0
	for i := 0; i < brentLambda; i++ {
		bHare = stepBrent(bHare)
	}
	brentMu := 0
	for bTort != bHare {
		bTort = stepBrent(bTort)
		bHare = stepBrent(bHare)
		brentMu++
	}
	brentEntry := bTort

	// 3. Independent visited-index reference oracle
	seenAt := make(map[int]int, n+1)
	cur := s0
	stepIdx := 0
	for {
		if firstIdx, seen := seenAt[cur]; seen {
			refMu := firstIdx
			refLambda := stepIdx - firstIdx
			refEntry := cur
			agreeOK := floydMu == brentMu && floydLambda == brentLambda && floydEntry == brentEntry &&
				brentMu == refMu && brentLambda == refLambda && brentEntry == refEntry
			rhoLen := refMu + refLambda

			// Build canonical rho-orbit trace [0 .. mu + lambda - 1]
			orbitSteps := make([]OrbitTraceStep, rhoLen)
			hasLivelock := false
			walk := s0
			for k := 0; k < rhoLen; k++ {
				nx := nextIdx[walk]
				role := "TRANSIENT_TAIL"
				if k >= refMu {
					role = "STEADY_CYCLE"
					if k == refMu {
						role = "CYCLE_ENTRY_MU"
					}
					if livelock[walk] {
						hasLivelock = true
						role = "LIVELOCK_LOOP"
					}
				}
				pct := max(0, min(100, int(math.Round(float64(k+1)*100.0/float64(max(1, rhoLen))))))
				orbitSteps[k] = OrbitTraceStep{
					OrbitIndex:      k,
					StateName:       names[walk],
					NextState:       names[nx],
					PhaseRole:       role,
					ClampedPhasePct: pct,
				}
				walk = nx
			}
			rhoIdentityOK := walk == refEntry && rhoLen <= n

			muRatio := 0.0
			if spec.MaxTransientMuCap > 0 {
				muRatio = float64(refMu) * 100.0 / float64(spec.MaxTransientMuCap)
			} else if refMu > 0 {
				muRatio = 120.0
			}
			lamRatio := float64(refLambda) * 100.0 / float64(spec.MaxCyclePeriodCap)
			utilPct := math.Max(muRatio, lamRatio)
			clampedRingPct := max(0, min(100, int(math.Round(utilPct))))
			savedEvals := max(0, floydEvals-brentEvals)

			verdict := "CERTIFIED_BRENT_FLOYD_STEADY_ORBIT_EXACT"
			gateSafe := true
			score := 100
			var diag string

			if hasLivelock || !agreeOK || !rhoIdentityOK || refMu > spec.MaxTransientMuCap || refLambda > spec.MaxCyclePeriodCap {
				verdict = "VIOLATED_LIVELOCK_CYCLE_OR_PERIOD_BREACH"
				gateSafe = false
				score = 24
				diag = fmt.Sprintf("State-machine livelock or cap breach on %s: mu=%d (cap=%d), lambda=%d (cap=%d), livelock=%t, entry=%s.",
					name, refMu, spec.MaxTransientMuCap, refLambda, spec.MaxCyclePeriodCap, hasLivelock, names[refEntry])
			} else if utilPct >= 84.0 {
				verdict = "WARN_EXTENDED_TRANSIENT_TAIL_NEAR_CAP"
				gateSafe = true
				score = 85
				diag = fmt.Sprintf("Extended warmup orbit near cap on %s: mu=%d/%d, lambda=%d/%d (entry=%s, Brent=%d vs Floyd=%d evals).",
					name, refMu, spec.MaxTransientMuCap, refLambda, spec.MaxCyclePeriodCap, names[refEntry], brentEvals, floydEvals)
			} else {
				diag = fmt.Sprintf("Certified O(1)-space Brent-Floyd steady orbit on %s: mu=%d, lambda=%d (entry=%s, Brent=%d vs Floyd=%d evals, -%d).",
					name, refMu, refLambda, names[refEntry], brentEvals, floydEvals, savedEvals)
			}

			canon := fmt.Sprintf("floydcycle|v1|%s|%s|%s|%s|%d|%d|%d|%d|%t|%t|%t|%s",
				name, spec.Preset, names[s0], names[refEntry], refMu, refLambda,
				floydEvals, brentEvals, hasLivelock, agreeOK, rhoIdentityOK, verdict)
			sum := sha256.Sum256([]byte(canon))
			digest := hex.EncodeToString(sum[:])

			return &FloydCycleReport{
				ProofID:               "flc_" + digest[:12],
				MachineName:           name,
				Preset:                spec.Preset,
				TotalStatesCount:      n,
				InitialState:          names[s0],
				CycleEntryState:       names[refEntry],
				TransientTailMu:       refMu,
				MaxTransientMuCap:     spec.MaxTransientMuCap,
				CyclePeriodLambda:     refLambda,
				MaxCyclePeriodCap:     spec.MaxCyclePeriodCap,
				RhoOrbitLength:        rhoLen,
				FloydTransitionEvals:  floydEvals,
				BrentTransitionEvals:  brentEvals,
				BrentSavedEvals:       savedEvals,
				OrbitUtilizationPct:   math.Round(utilPct*10) / 10,
				ClampedOrbitRingPct:   clampedRingPct,
				ContainsLivelockState: hasLivelock,
				BrentFloydAgreementOK: agreeOK,
				RhoIdentityVerified:   rhoIdentityOK,
				AssuranceScorePct:     score,
				Diagnostic:            diag,
				OrbitSteps:            orbitSteps,
				Verdict:               verdict,
				GateFloydCycleSafe:    gateSafe,
				ProofDigestSHA256:     digest,
			}, nil
		}
		seenAt[cur] = stepIdx
		cur = nextIdx[cur]
		stepIdx++
	}
}
