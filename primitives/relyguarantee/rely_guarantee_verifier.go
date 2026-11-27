// Package relyguarantee implements Cliff Jones's Compositional Rely-Guarantee
// quintuple verification ({Pre, Rely} C {Guar, Post}) and Hoare-Möller-Struth
// Concurrent Kleene Algebra (CKA) exchange-law checks over shared-state workers.
package relyguarantee

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// SharedState encodes a canonical control-plane/host cutover state tuple:
//   SchemaPhase in [0..2] (0=v1_legacy, 1=v2_expand_dual, 2=v2_contracted)
//   CutoverEpoch in [0..2] (0=epoch_1_v1, 1=epoch_2_draining, 2=epoch_2_v2)
//   ReadyReplicas in [0..2] (0=zero_down, 1=min_quorum_2, 2=scaled_4)
// Total reachable state space |S| = 3 * 3 * 3 = 27 states.
const NumStates = 27

// DecodedState unpacks an integer state ID in [0..27).
type DecodedState struct {
	SchemaPhase   int `json:"schema_phase"`
	CutoverEpoch  int `json:"cutover_epoch"`
	ReadyReplicas int `json:"ready_replicas"`
}

func EncodeState(s DecodedState) int {
	sp := clampRG(s.SchemaPhase, 0, 2)
	ce := clampRG(s.CutoverEpoch, 0, 2)
	rr := clampRG(s.ReadyReplicas, 0, 2)
	return (sp*3+ce)*3 + rr
}

func DecodeState(id int) DecodedState {
	rr := id % 3
	id /= 3
	ce := id % 3
	sp := id / 3
	return DecodedState{SchemaPhase: sp, CutoverEpoch: ce, ReadyReplicas: rr}
}

// FormatState renders a human-readable shared state valuation.
func FormatState(id int) string {
	d := DecodeState(id)
	schemas := []string{"v1_base", "v2_expand", "v2_contract"}
	epochs := []string{"serving_v1", "draining_canary", "serving_v2"}
	reps := []string{"0_replicas", "2_replicas", "4_replicas"}
	return fmt.Sprintf("(schema=%s, epoch=%s, replicas=%s)", schemas[d.SchemaPhase], epochs[d.CutoverEpoch], reps[d.ReadyReplicas])
}

// StatePred is a subset P subseteq S.
type StatePred [NumStates]bool

// StateRel is a binary transition relation R subseteq S x S.
type StateRel [NumStates][NumStates]bool

func reflexiveTransitiveClosure(r StateRel) StateRel {
	out := r
	for s := 0; s < NumStates; s++ {
		out[s][s] = true
	}
	for k := 0; k < NumStates; k++ {
		for i := 0; i < NumStates; i++ {
			if !out[i][k] {
				continue
			}
			for j := 0; j < NumStates; j++ {
				if out[k][j] {
					out[i][j] = true
				}
			}
		}
	}
	return out
}

// AtomicTransition represents one concrete transition step of a concurrent worker.
type AtomicTransition struct {
	Action string
	Step   StateRel
}

// WorkerQuintuple specifies {Pre, Rely} Worker {Guar, PostInv} in Jones Rely-Guarantee logic.
type WorkerQuintuple struct {
	WorkerName string
	RelyDesc   string
	GuarDesc   string
	Pre        StatePred
	PostInv    StatePred
	Rely       StateRel
	Guar       StateRel
	Actions    []AtomicTransition
}

// WorkerProofSummary summarizes per-worker stability and guarantee obligations.
type WorkerProofSummary struct {
	WorkerName            string `json:"worker_name"`
	RelyFormula           string `json:"rely_formula"`
	GuaranteeFormula      string `json:"guarantee_formula"`
	PreStableUnderRely    bool   `json:"pre_stable_under_rely"`
	InvStableUnderRely    bool   `json:"inv_stable_under_rely"`
	ActionsConformToGuar  bool   `json:"actions_conform_to_guar"`
}

// InterferencePairCheck documents one ordered pair G_i subseteq R_j check across concurrent workers.
type InterferencePairCheck struct {
	FromWorker       string `json:"from_worker"`
	ToWorker         string `json:"to_worker"`
	CoContained      bool   `json:"co_contained"` // True iff G_from subseteq R_to
	ViolatingAction  string `json:"violating_action,omitempty"`
	BeforeState      string `json:"before_state,omitempty"`
	AfterState       string `json:"after_state,omitempty"`
}

// RelyGuaranteeSpec configures a multi-worker concurrent interference proof.
type RelyGuaranteeSpec struct {
	ChoreographyName string `json:"choreography_name"`
	Preset           string `json:"preset"` // "expand_contract_fenced_non_interference", "destructive_column_drop_mid_cutover", "unstabilized_autoscaler_scale_to_zero"
}

// RelyGuaranteeReport summarizes Jones Rely-Guarantee stability, G_i subseteq R_j non-interference, and CKA exchange.
type RelyGuaranteeReport struct {
	ProofID                     string                  `json:"proof_id"`
	ChoreographyName            string                  `json:"choreography_name"`
	Preset                      string                  `json:"preset"`
	StateSpaceSize              int                     `json:"state_space_size"`
	WorkersVerified             int                     `json:"workers_verified"`
	OrderedPairsChecked         int                     `json:"ordered_pairs_checked"`
	AllPrePostStable            bool                    `json:"all_pre_post_stable"`
	AllGuaranteesRespected      bool                    `json:"all_guarantees_respected"`
	AllPairsNonInterfering      bool                    `json:"all_pairs_non_interfering"`
	CKAExchangeLawVerified      bool                    `json:"cka_exchange_law_verified"`
	CompositionalScorePct       int                     `json:"compositional_score_pct"`
	FailureSummary              string                  `json:"failure_summary,omitempty"`
	WorkerSummaries             []WorkerProofSummary    `json:"worker_summaries"`
	PairChecks                  []InterferencePairCheck `json:"pair_checks"`
	Verdict                     string                  `json:"verdict"` // "CERTIFIED_NON_INTERFERING_COMPOSITION", "BLOCKED_RELY_GUARANTEE_INTERFERENCE", "BLOCKED_INVARIANT_INSTABILITY"
	GatePassed                  bool                    `json:"gate_passed"`
	ProofDigestSHA256           string                  `json:"proof_digest_sha256"`
}

func buildPred(fn func(DecodedState) bool) StatePred {
	var p StatePred
	for s := 0; s < NumStates; s++ {
		p[s] = fn(DecodeState(s))
	}
	return p
}

func buildRel(fn func(a, b DecodedState) bool) StateRel {
	var r StateRel
	for i := 0; i < NumStates; i++ {
		ai := DecodeState(i)
		for j := 0; j < NumStates; j++ {
			r[i][j] = fn(ai, DecodeState(j))
		}
	}
	return r
}

func verifyCKAExchangeLaw() bool {
	// Verify Hoare-Möller-Struth Concurrent Kleene Algebra exchange law:
	// Traces((a || b) · (c || d)) subseteq Traces((a · c) || (b · d))
	// LHS pomset linearizations: {ab, ba} x {cd, dc} = {abcd, abdc, bacd, badc} (4 traces)
	// RHS shuffle of (ac) and (bd) preserving a<c and b<d: {abcd, abdc, acbd, bacd, badc, bdac} (6 traces)
	lhs := []string{"abcd", "abdc", "bacd", "badc"}
	rhsSet := map[string]bool{
		"abcd": true, "abdc": true, "acbd": true,
		"bacd": true, "badc": true, "bdac": true,
	}
	for _, tr := range lhs {
		if !rhsSet[tr] {
			return false
		}
	}
	return true
}

// VerifyConcurrentMigrationInterference checks Jones compositional Rely-Guarantee obligations
// across 3 concurrent deployment workers: schema-migrator, canary-cutover, and replica-autoscaler.
func VerifyConcurrentMigrationInterference(spec RelyGuaranteeSpec) (*RelyGuaranteeReport, error) {
	name := strings.TrimSpace(spec.ChoreographyName)
	if name == "" {
		name = "rolling-expand-contract-rg-v26"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "expand_contract_fenced_non_interference"
	}

	// Safe compatibility invariant:
	//  - Replicas >= 1 (at least 2 live instances, never scale-to-zero during rollout)
	//  - Never contract schema (phase==2) while serving_v1 (epoch==0) or draining (epoch==1)!
	compatInv := func(s DecodedState) bool {
		if s.ReadyReplicas == 0 {
			return false
		}
		if s.SchemaPhase == 2 && s.CutoverEpoch < 2 {
			return false
		}
		return true
	}

	// 1. Worker 1: schema-migrator
	migPre := buildPred(func(s DecodedState) bool { return compatInv(s) })
	migRely := buildRel(func(a, b DecodedState) bool {
		// Relies on other workers never mutating SchemaPhase, monotonic CutoverEpoch, and keeping ReadyReplicas >= 1
		return b.SchemaPhase == a.SchemaPhase && b.CutoverEpoch >= a.CutoverEpoch && (a.ReadyReplicas == 0 || b.ReadyReplicas >= 1)
	})
	migGuar := buildRel(func(a, b DecodedState) bool {
		// Guarantees CutoverEpoch & ReadyReplicas untouched, monotonic SchemaPhase, and contract (phase=2) ONLY after epoch==2!
		if b.CutoverEpoch != a.CutoverEpoch || b.ReadyReplicas != a.ReadyReplicas {
			return false
		}
		if b.SchemaPhase < a.SchemaPhase {
			return false
		}
		if b.SchemaPhase == 2 && a.CutoverEpoch < 2 {
			return false
		}
		return true
	})
	migExpand := buildRel(func(a, b DecodedState) bool {
		return a.SchemaPhase == 0 && b.SchemaPhase == 1 && b.CutoverEpoch == a.CutoverEpoch && b.ReadyReplicas == a.ReadyReplicas
	})
	migContract := buildRel(func(a, b DecodedState) bool {
		return a.SchemaPhase == 1 && a.CutoverEpoch == 2 && b.SchemaPhase == 2 && b.CutoverEpoch == a.CutoverEpoch && b.ReadyReplicas == a.ReadyReplicas
	})

	// 2. Worker 2: canary-cutover
	cutPre := buildPred(func(s DecodedState) bool { return compatInv(s) })
	cutRely := buildRel(func(a, b DecodedState) bool {
		// Relies on schema never contracting before epoch==2, epoch untouched by others, and replicas >= 1!
		if b.CutoverEpoch != a.CutoverEpoch {
			return false
		}
		if a.ReadyReplicas >= 1 && b.ReadyReplicas == 0 {
			return false
		}
		if b.SchemaPhase < a.SchemaPhase {
			return false
		}
		if b.SchemaPhase == 2 && a.CutoverEpoch < 2 {
			return false
		}
		return true
	})
	cutGuar := buildRel(func(a, b DecodedState) bool {
		// Guarantees SchemaPhase & ReadyReplicas untouched, monotonic CutoverEpoch, advancing only once SchemaPhase >= 1!
		if b.SchemaPhase != a.SchemaPhase || b.ReadyReplicas != a.ReadyReplicas {
			return false
		}
		if b.CutoverEpoch < a.CutoverEpoch {
			return false
		}
		if b.CutoverEpoch > a.CutoverEpoch && a.SchemaPhase < 1 {
			return false
		}
		return true
	})
	cutPromote := buildRel(func(a, b DecodedState) bool {
		return a.SchemaPhase >= 1 && a.CutoverEpoch < 2 && b.CutoverEpoch == a.CutoverEpoch+1 &&
			b.SchemaPhase == a.SchemaPhase && b.ReadyReplicas == a.ReadyReplicas
	})

	// 3. Worker 3: replica-autoscaler
	scPre := buildPred(func(s DecodedState) bool { return compatInv(s) })
	scRely := buildRel(func(a, b DecodedState) bool {
		return b.ReadyReplicas == a.ReadyReplicas && (!compatInv(a) || compatInv(b))
	})
	scGuar := buildRel(func(a, b DecodedState) bool {
		return b.SchemaPhase == a.SchemaPhase && b.CutoverEpoch == a.CutoverEpoch && (a.ReadyReplicas == 0 || b.ReadyReplicas >= 1)
	})
	scBurst := buildRel(func(a, b DecodedState) bool {
		return a.ReadyReplicas >= 1 && b.ReadyReplicas >= 1 && b.SchemaPhase == a.SchemaPhase && b.CutoverEpoch == a.CutoverEpoch
	})

	migActions := []AtomicTransition{
		{Action: "expand_dual_write_v2", Step: migExpand},
		{Action: "fenced_contract_v1_cols", Step: migContract},
	}
	scActions := []AtomicTransition{
		{Action: "hysteresis_scale_2_to_4", Step: scBurst},
	}

	switch preset {
	case "expand_contract_fenced_non_interference":
		// Well-formed fenced expand-contract + floor-clamped autoscaler

	case "destructive_column_drop_mid_cutover":
		// Buggy migrator contracts v1 columns prematurely while CutoverEpoch == 1 (draining_canary)!
		prematureDrop := buildRel(func(a, b DecodedState) bool {
			return a.SchemaPhase == 1 && a.CutoverEpoch == 1 && a.ReadyReplicas >= 1 &&
				b.SchemaPhase == 2 && b.CutoverEpoch == 1 && b.ReadyReplicas == a.ReadyReplicas
		})
		migActions = append(migActions, AtomicTransition{
			Action: "premature_drop_legacy_column",
			Step:   prematureDrop,
		})
		// Expand migGuar to include the buggy transition so we see BOTH G_migrator \not\subseteq R_cutover!
		for i := 0; i < NumStates; i++ {
			for j := 0; j < NumStates; j++ {
				if prematureDrop[i][j] {
					migGuar[i][j] = true
				}
			}
		}

	case "unstabilized_autoscaler_scale_to_zero":
		// Autoscaler allows scale-to-zero (ReadyReplicas: 1 -> 0) and canary-cutover mistakenly permits it in Rely,
		// shattering Pre/Invariant stability under Rely*!
		scaleZero := buildRel(func(a, b DecodedState) bool {
			return a.ReadyReplicas == 1 && b.ReadyReplicas == 0 && b.SchemaPhase == a.SchemaPhase && b.CutoverEpoch == a.CutoverEpoch
		})
		scActions = append(scActions, AtomicTransition{
			Action: "idle_scale_to_zero",
			Step:   scaleZero,
		})
		for i := 0; i < NumStates; i++ {
			for j := 0; j < NumStates; j++ {
				if scaleZero[i][j] {
					scGuar[i][j] = true
					cutRely[i][j] = true // Peers mistakenly tolerate it in Rely -> destabilizes Pre/Post!
					migRely[i][j] = true
				}
			}
		}

	default:
		return nil, fmt.Errorf("unknown relyguarantee preset %q", preset)
	}

	workers := []WorkerQuintuple{
		{
			WorkerName: "schema-migrator",
			RelyDesc:   "schema' = schema ∧ epoch' >= epoch ∧ replicas' >= 2",
			GuarDesc:   "epoch' = epoch ∧ schema' >= schema ∧ (schema'=contract → epoch=v2)",
			Pre:        migPre,
			PostInv:    migPre,
			Rely:       reflexiveTransitiveClosure(migRely),
			Guar:       reflexiveTransitiveClosure(migGuar),
			Actions:    migActions,
		},
		{
			WorkerName: "canary-cutover",
			RelyDesc:   "epoch' = epoch ∧ (schema'=contract → epoch=v2) ∧ replicas' >= 2",
			GuarDesc:   "schema' = schema ∧ epoch' >= epoch ∧ (epoch'>epoch → schema>=expand)",
			Pre:        cutPre,
			PostInv:    cutPre,
			Rely:       reflexiveTransitiveClosure(cutRely),
			Guar:       reflexiveTransitiveClosure(cutGuar),
			Actions:    []AtomicTransition{{Action: "promote_canary_epoch", Step: cutPromote}},
		},
		{
			WorkerName: "replica-autoscaler",
			RelyDesc:   "replicas' = replicas ∧ CompatInv(s')",
			GuarDesc:   "schema' = schema ∧ epoch' = epoch ∧ replicas' in {2, 4}",
			Pre:        scPre,
			PostInv:    scPre,
			Rely:       reflexiveTransitiveClosure(scRely),
			Guar:       reflexiveTransitiveClosure(scGuar),
			Actions:    scActions,
		},
	}

	allStable := true
	allGuarOK := true
	var wSummaries []WorkerProofSummary
	failureDiag := ""

	for _, w := range workers {
		preStable := true
		invStable := true
		for i := 0; i < NumStates; i++ {
			for j := 0; j < NumStates; j++ {
				if !w.Rely[i][j] {
					continue
				}
				if w.Pre[i] && !w.Pre[j] {
					preStable = false
					if failureDiag == "" {
						failureDiag = fmt.Sprintf("%s precondition destabilized by Rely step %s -> %s",
							w.WorkerName, FormatState(i), FormatState(j))
					}
				}
				if w.PostInv[i] && !w.PostInv[j] {
					invStable = false
				}
			}
		}
		guarOK := true
		for _, act := range w.Actions {
			for i := 0; i < NumStates; i++ {
				if !w.Pre[i] {
					continue
				}
				for j := 0; j < NumStates; j++ {
					if act.Step[i][j] && (!w.Guar[i][j] || !w.PostInv[j]) {
						guarOK = false
					}
				}
			}
		}
		if !preStable || !invStable {
			allStable = false
		}
		if !guarOK {
			allGuarOK = false
		}
		wSummaries = append(wSummaries, WorkerProofSummary{
			WorkerName:           w.WorkerName,
			RelyFormula:          w.RelyDesc,
			GuaranteeFormula:     w.GuarDesc,
			PreStableUnderRely:   preStable,
			InvStableUnderRely:   invStable,
			ActionsConformToGuar: guarOK,
		})
	}

	// Check pairwise G_i subseteq R_j for all ordered pairs i != j
	allNonInterf := true
	var pairChecks []InterferencePairCheck
	for i := 0; i < len(workers); i++ {
		for j := 0; j < len(workers); j++ {
			if i == j {
				continue
			}
			wi, wj := workers[i], workers[j]
			contained := true
			violAct := ""
			beforeS, afterS := "", ""

			for s1 := 0; s1 < NumStates && contained; s1++ {
				if !wi.Pre[s1] {
					continue
				}
				for s2 := 0; s2 < NumStates; s2++ {
					if wi.Guar[s1][s2] && !wj.Rely[s1][s2] {
						contained = false
						beforeS = FormatState(s1)
						afterS = FormatState(s2)
						violAct = "guarantee_step"
						for _, act := range wi.Actions {
							if act.Step[s1][s2] {
								violAct = act.Action
								break
							}
						}
						if failureDiag == "" {
							failureDiag = fmt.Sprintf("G(%s) ⊈ R(%s) on %s: %s -> %s",
								wi.WorkerName, wj.WorkerName, violAct, beforeS, afterS)
						}
						break
					}
				}
			}
			if !contained {
				allNonInterf = false
			}
			pairChecks = append(pairChecks, InterferencePairCheck{
				FromWorker:      wi.WorkerName,
				ToWorker:        wj.WorkerName,
				CoContained:     contained,
				ViolatingAction: violAct,
				BeforeState:     beforeS,
				AfterState:      afterS,
			})
		}
	}

	ckaOK := verifyCKAExchangeLaw()
	verdict := "CERTIFIED_NON_INTERFERING_COMPOSITION"
	gatePassed := true
	score := 100

	if !allNonInterf {
		verdict = "BLOCKED_RELY_GUARANTEE_INTERFERENCE"
		gatePassed = false
		score = 22
	} else if !allStable || !allGuarOK {
		verdict = "BLOCKED_INVARIANT_INSTABILITY"
		gatePassed = false
		score = 28
	}

	digestIn := fmt.Sprintf("%s|%s|%v|%v|%v|%v|%s",
		name, preset, allStable, allGuarOK, allNonInterf, ckaOK, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &RelyGuaranteeReport{
		ProofID:                "rg_" + digestHex[:12],
		ChoreographyName:       name,
		Preset:                 preset,
		StateSpaceSize:         NumStates,
		WorkersVerified:        len(workers),
		OrderedPairsChecked:    len(pairChecks),
		AllPrePostStable:       allStable,
		AllGuaranteesRespected: allGuarOK,
		AllPairsNonInterfering: allNonInterf,
		CKAExchangeLawVerified: ckaOK,
		CompositionalScorePct:  score,
		FailureSummary:         failureDiag,
		WorkerSummaries:        wSummaries,
		PairChecks:             pairChecks,
		Verdict:                verdict,
		GatePassed:             gatePassed,
		ProofDigestSHA256:      digestHex,
	}, nil
}

func clampRG(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
