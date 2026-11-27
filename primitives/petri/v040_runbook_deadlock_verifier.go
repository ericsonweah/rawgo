package petri

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

// RunbookPlaceSpec describes a Place in a multi-service runbook Petri-Net topology.
type RunbookPlaceSpec struct {
	ID            string `json:"id"`
	InitialTokens int    `json:"initial_tokens"`
	Capacity      int    `json:"capacity"`
	Terminal      bool   `json:"terminal"`
}

// RunbookTransitionSpec describes an atomic step/handoff in a multi-service runbook Petri-Net.
type RunbookTransitionSpec struct {
	ID      string         `json:"id"`
	Inputs  map[string]int `json:"inputs"`
	Outputs map[string]int `json:"outputs"`
}

// RunbookTopologySpec defines a multi-service startup/migration/failover runbook for Petri-Net verification.
type RunbookTopologySpec struct {
	RunbookName string                  `json:"runbook_name"`
	Preset      string                  `json:"preset,omitempty"`
	Places      []RunbookPlaceSpec      `json:"places,omitempty"`
	Transitions []RunbookTransitionSpec `json:"transitions,omitempty"`
}

// RunbookPlaceSummary reports reachability bounds and siphon membership for one runbook place.
type RunbookPlaceSummary struct {
	PlaceID       string `json:"place_id"`
	InitialTokens int    `json:"initial_tokens"`
	MaxTokens     int    `json:"max_tokens"`
	IsOmega       bool   `json:"is_omega"`
	InEmptySiphon bool   `json:"in_empty_siphon"`
}

// RunbookVerificationReport certifies deadlock freedom, Commoner Siphon-Trap property,
// Farkas P/T invariants, and Karp-Miller boundedness for a multi-service runbook.
type RunbookVerificationReport struct {
	CertID                       string                `json:"cert_id"`
	RunbookName                  string                `json:"runbook_name"`
	Preset                       string                `json:"preset"`
	PlaceCount                   int                   `json:"place_count"`
	TransitionCount              int                   `json:"transition_count"`
	ReachableMarkings            int                   `json:"reachable_markings"`
	EdgesExplored                int                   `json:"edges_explored"`
	DeadlockFree                 bool                  `json:"deadlock_free"`
	QuasiLive                    bool                  `json:"quasi_live"`
	IsBounded                    bool                  `json:"is_bounded"`
	KBound                       int                   `json:"k_bound"`
	CommonerSiphonTrapHolds      bool                  `json:"commoner_siphon_trap_holds"`
	MinimalSiphonCount           int                   `json:"minimal_siphon_count"`
	MinimalTrapCount             int                   `json:"minimal_trap_count"`
	FarkasConservative           bool                  `json:"farkas_conservative"`
	FarkasConsistent             bool                  `json:"farkas_consistent"`
	PInvariantCount              int                   `json:"p_invariant_count"`
	TInvariantCount              int                   `json:"t_invariant_count"`
	DeadlockTrace                []string              `json:"deadlock_trace,omitempty"`
	DeadTransitions              []string              `json:"dead_transitions,omitempty"`
	ViolatingSiphon              []string              `json:"violating_siphon,omitempty"`
	UnboundedOmegaPlaces         []string              `json:"unbounded_omega_places,omitempty"`
	PlaceSummaries               []RunbookPlaceSummary `json:"place_summaries"`
	Verdict                      string                `json:"verdict"` // "CERTIFIED_DEADLOCK_FREE", "BLOCKED_CIRCULAR_DEADLOCK", "BLOCKED_UNBOUNDED_LEAK"
	GateAllowed                  bool                  `json:"gate_allowed"`
	ProofDigestSHA256            string                `json:"proof_digest_sha256"`
	VerifiedAt                   string                `json:"verified_at"`
}

func buildPresetRunbookNet(preset, customName string) (*Net, string) {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "circular_service_dependency_deadlock":
		name := defaultRunbookName(customName, "circular-auth-billing-lock-deadlock")
		n := NewNet(name)
		n.AddPlace("auth_svc_boot", 1, 0, false)
		n.AddPlace("auth_holds_db_lock", 0, 0, false)
		n.AddPlace("auth_ready", 0, 0, false)
		n.AddPlace("billing_svc_boot", 1, 0, false)
		n.AddPlace("billing_holds_redis_lock", 0, 0, false)
		n.AddPlace("billing_ready", 0, 0, false)
		n.AddPlace("db_schema_mutex", 1, 0, false)
		n.AddPlace("redis_warm_mutex", 1, 0, false)

		// Auth locks DB first, then requires Redis mutex; Billing locks Redis first, then requires DB mutex!
		n.AddTransition("auth_acquire_db", map[string]int{"auth_svc_boot": 1, "db_schema_mutex": 1}, map[string]int{"auth_holds_db_lock": 1}, nil)
		n.AddTransition("auth_acquire_redis", map[string]int{"auth_holds_db_lock": 1, "redis_warm_mutex": 1}, map[string]int{"auth_ready": 1}, nil)
		n.AddTransition("auth_recycle", map[string]int{"auth_ready": 1}, map[string]int{"auth_svc_boot": 1, "db_schema_mutex": 1, "redis_warm_mutex": 1}, nil)

		n.AddTransition("billing_acquire_redis", map[string]int{"billing_svc_boot": 1, "redis_warm_mutex": 1}, map[string]int{"billing_holds_redis_lock": 1}, nil)
		n.AddTransition("billing_acquire_db", map[string]int{"billing_holds_redis_lock": 1, "db_schema_mutex": 1}, map[string]int{"billing_ready": 1}, nil)
		n.AddTransition("billing_recycle", map[string]int{"billing_ready": 1}, map[string]int{"billing_svc_boot": 1, "db_schema_mutex": 1, "redis_warm_mutex": 1}, nil)
		return n, "circular_service_dependency_deadlock"

	case "unbounded_retry_token_leak":
		name := defaultRunbookName(customName, "unbounded-failover-retry-spawner")
		n := NewNet(name)
		n.AddPlace("supervisor_active", 1, 0, false)
		n.AddPlace("orphan_retry_workers", 0, 0, false)
		n.AddTransition("spawn_unbounded_retry", map[string]int{"supervisor_active": 1}, map[string]int{"supervisor_active": 1, "orphan_retry_workers": 1}, nil)
		n.AddTransition("gc_single_worker", map[string]int{"orphan_retry_workers": 2}, map[string]int{"orphan_retry_workers": 1}, nil)
		return n, "unbounded_retry_token_leak"

	default: // "ordered_db_cache_app_cutover"
		name := defaultRunbookName(customName, "fenced-db-cache-app-cutover")
		n := NewNet(name)
		n.AddPlace("cutover_idle", 1, 0, false)
		n.AddPlace("orchestrator_lease", 1, 0, false)
		n.AddPlace("db_migrated", 0, 0, false)
		n.AddPlace("cache_warmed", 0, 0, false)
		n.AddPlace("app_serving_canary", 0, 0, false)

		n.AddTransition("acquire_lease_and_migrate_db",
			map[string]int{"cutover_idle": 1, "orchestrator_lease": 1},
			map[string]int{"db_migrated": 1}, nil)
		n.AddTransition("abort_db_stage",
			map[string]int{"db_migrated": 1},
			map[string]int{"cutover_idle": 1, "orchestrator_lease": 1}, nil)
		n.AddTransition("warm_redis_cache",
			map[string]int{"db_migrated": 1},
			map[string]int{"cache_warmed": 1}, nil)
		n.AddTransition("promote_stateless_app",
			map[string]int{"cache_warmed": 1},
			map[string]int{"app_serving_canary": 1}, nil)
		n.AddTransition("complete_epoch_release_lease",
			map[string]int{"app_serving_canary": 1},
			map[string]int{"cutover_idle": 1, "orchestrator_lease": 1}, nil)
		return n, "ordered_db_cache_app_cutover"
	}
}

func defaultRunbookName(custom, fallback string) string {
	if strings.TrimSpace(custom) != "" {
		return strings.TrimSpace(custom)
	}
	return fallback
}

// VerifyMultiServiceRunbookTopology constructs a Place/Transition Petri-Net for a multi-service
// operational runbook and verifies BFS deadlock freedom, Commoner's Siphon-Trap property,
// Farkas P/T structural invariants, and Karp-Miller \omega-boundedness.
func VerifyMultiServiceRunbookTopology(spec RunbookTopologySpec) (*RunbookVerificationReport, error) {
	var net *Net
	preset := strings.TrimSpace(spec.Preset)
	if len(spec.Places) > 0 && len(spec.Transitions) > 0 {
		if preset == "" {
			preset = "custom_topology"
		}
		net = NewNet(defaultRunbookName(spec.RunbookName, "custom-service-runbook"))
		for _, p := range spec.Places {
			net.AddPlace(p.ID, p.InitialTokens, p.Capacity, p.Terminal)
		}
		for _, tr := range spec.Transitions {
			net.AddTransition(tr.ID, tr.Inputs, tr.Outputs, nil)
		}
	} else {
		net, preset = buildPresetRunbookNet(preset, spec.RunbookName)
	}

	ver := net.Explore(1500)
	stRep, err := VerifyCommonerSiphonTrap(net)
	if err != nil {
		return nil, err
	}
	invRep, err := AnalyzeStructuralInvariants(net)
	if err != nil {
		return nil, err
	}
	bndRep, bndErr := CheckBoundedness(net)
	isBounded := true
	kBound := ver.KBound
	var omegaPlaces []string
	omegaSet := make(map[string]bool)
	if bndErr == nil && bndRep != nil {
		isBounded = bndRep.IsBounded
		if bndRep.IsBounded {
			kBound = bndRep.KBound
		}
		for _, up := range bndRep.UnboundedPlaces {
			omegaSet[up] = true
			omegaPlaces = append(omegaPlaces, up)
		}
		sort.Strings(omegaPlaces)
	}

	violatingSet := make(map[string]bool)
	var firstViolating []string
	if len(stRep.ViolatingSiphons) > 0 {
		firstViolating = append([]string(nil), stRep.ViolatingSiphons[0]...)
		for _, p := range firstViolating {
			violatingSet[p] = true
		}
	}

	summaries := make([]RunbookPlaceSummary, 0, len(net.placeOrder))
	for _, pID := range net.placeOrder {
		pl := net.Places[pID]
		summaries = append(summaries, RunbookPlaceSummary{
			PlaceID:       pID,
			InitialTokens: pl.InitialTokens,
			MaxTokens:     ver.MaxTokensByPlace[pID],
			IsOmega:       omegaSet[pID],
			InEmptySiphon: violatingSet[pID],
		})
	}

	verdict := "CERTIFIED_DEADLOCK_FREE"
	gateAllowed := true
	if !isBounded {
		verdict = "BLOCKED_UNBOUNDED_LEAK"
		gateAllowed = false
	} else if !ver.DeadlockFree || !stRep.CommonerPropertyHolds {
		verdict = "BLOCKED_CIRCULAR_DEADLOCK"
		gateAllowed = false
	}

	now := time.Now().UTC()
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%t|%t|%s",
		net.Name, preset, ver.ReachableStates, ver.DeadlockFree, isBounded, now.Format(time.RFC3339Nano))))

	return &RunbookVerificationReport{
		CertID:                  "ptr_" + hex.EncodeToString(digest[:6]),
		RunbookName:             net.Name,
		Preset:                  preset,
		PlaceCount:              len(net.Places),
		TransitionCount:         len(net.Transitions),
		ReachableMarkings:       ver.ReachableStates,
		EdgesExplored:           ver.EdgesExplored,
		DeadlockFree:            ver.DeadlockFree,
		QuasiLive:               ver.QuasiLive,
		IsBounded:               isBounded,
		KBound:                  kBound,
		CommonerSiphonTrapHolds: stRep.CommonerPropertyHolds,
		MinimalSiphonCount:      len(stRep.MinimalSiphons),
		MinimalTrapCount:        len(stRep.MinimalTraps),
		FarkasConservative:      invRep.IsConservative,
		FarkasConsistent:        invRep.IsConsistent,
		PInvariantCount:         len(invRep.MinimalPInvariants),
		TInvariantCount:         len(invRep.MinimalTInvariants),
		DeadlockTrace:           ver.DeadlockTrace,
		DeadTransitions:         ver.DeadTransitions,
		ViolatingSiphon:         firstViolating,
		UnboundedOmegaPlaces:    omegaPlaces,
		PlaceSummaries:          summaries,
		Verdict:                 verdict,
		GateAllowed:             gateAllowed,
		ProofDigestSHA256:       hex.EncodeToString(digest[:]),
		VerifiedAt:              now.Format(time.RFC3339),
	}, nil
}
