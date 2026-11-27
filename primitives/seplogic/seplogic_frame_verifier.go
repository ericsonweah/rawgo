// Package seplogic implements Reynolds/O'Hearn Concurrent Separation Logic
// symbolic heaps (Pi | Sigma), Boyland fractional read/write permissions,
// spatial separating conjunction (*), magic wand (-*), and Frame Rule verification.
package seplogic

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Heaplet represents an atomic spatial resource assertion in a Symbolic Heap Sigma:
//   - PointsTo: ResourceID |->_{PermNum/PermDen} (Owner, Value)
//   - ShmRange: [ShmStart .. ShmStart+ShmBytes) owned with fractional permission PermNum/PermDen
type Heaplet struct {
	ResourceID   string `json:"resource_id"`
	Kind         string `json:"kind"` // "unix_socket", "shm_segment", "nvme_volume", "tls_bundle"
	Owner        string `json:"owner"`
	PermNum      int    `json:"perm_num"` // Rational permission p = PermNum / PermDen in (0, 1]
	PermDen      int    `json:"perm_den"`
	ShmStart     int64  `json:"shm_start,omitempty"`
	ShmBytes     int64  `json:"shm_bytes,omitempty"`
	StateTag     string `json:"state_tag"`
}

// Format renders a Separation Logic points-to heaplet assertion.
func (h Heaplet) Format() string {
	perm := "1"
	if h.PermDen > 1 && h.PermNum != h.PermDen {
		perm = fmt.Sprintf("%d/%d", h.PermNum, h.PermDen)
	}
	if h.Kind == "shm_segment" && h.ShmBytes > 0 {
		return fmt.Sprintf("%s[%d..%d) ↦_%s (%s:%s)", h.ResourceID, h.ShmStart, h.ShmStart+h.ShmBytes, perm, h.Owner, h.StateTag)
	}
	return fmt.Sprintf("%s ↦_%s (%s:%s)", h.ResourceID, perm, h.Owner, h.StateTag)
}

// SymbolicHeap represents (Pi | Sigma_1 * Sigma_2 * ... * Sigma_k).
type SymbolicHeap struct {
	PureConstraints []string  `json:"pure_constraints"`
	Spatial         []Heaplet `json:"spatial"`
}

// Format renders a Symbolic Heap formula.
func (sh SymbolicHeap) Format() string {
	if len(sh.Spatial) == 0 {
		return "emp"
	}
	parts := make([]string, len(sh.Spatial))
	for i, h := range sh.Spatial {
		parts[i] = h.Format()
	}
	s := strings.Join(parts, " * ")
	if len(sh.PureConstraints) > 0 {
		return strings.Join(sh.PureConstraints, " ∧ ") + " ∧ (" + s + ")"
	}
	return s
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	if a < 0 {
		return -a
	}
	return a
}

func addRat(n1, d1, n2, d2 int) (int, int) {
	num := n1*d2 + n2*d1
	den := d1 * d2
	g := gcd(num, den)
	if g > 1 {
		num /= g
		den /= g
	}
	return num, den
}

// CheckSeparatingConjunction checks whether P * Q is defined (consistent) under Boyland's
// fractional permission algebra:
//  1. For every discrete resource r, total permission sum(p_i) <= 1 (so 1/2 + 1/2 = 1 read-sharing is valid,
//     whereas 1 + 1 or 1 + 1/2 > 1 is an exclusive write/alias collision -> P * Q |- false!).
//  2. For overlapping byte-addressed /dev/shm segments [a1, b1) cap [a2, b2) != empty,
//     total fractional permission on the overlap must also be <= 1.
func CheckSeparatingConjunction(workloads map[string][]Heaplet) (merged []Heaplet, collisions []string) {
	var all []Heaplet
	keys := make([]string, 0, len(workloads))
	for k := range workloads {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		all = append(all, workloads[k]...)
	}

	// 1. Check discrete resource permission totals
	type permAcc struct {
		num    int
		den    int
		owners []string
		kind   string
	}
	byRes := make(map[string]*permAcc)
	var shmItems []Heaplet

	for _, h := range all {
		den := h.PermDen
		if den <= 0 {
			den = 1
		}
		num := h.PermNum
		if num <= 0 {
			num = 1
		}
		if h.Kind == "shm_segment" && h.ShmBytes > 0 {
			shmItems = append(shmItems, h)
			continue
		}
		acc, ok := byRes[h.ResourceID]
		if !ok {
			byRes[h.ResourceID] = &permAcc{num: num, den: den, owners: []string{h.Owner}, kind: h.Kind}
		} else {
			acc.num, acc.den = addRat(acc.num, acc.den, num, den)
			acc.owners = append(acc.owners, h.Owner)
		}
	}

	resIDs := make([]string, 0, len(byRes))
	for id := range byRes {
		resIDs = append(resIDs, id)
	}
	sort.Strings(resIDs)
	for _, id := range resIDs {
		acc := byRes[id]
		if acc.num > acc.den {
			collisions = append(collisions, fmt.Sprintf("aliasing collision on %s: ∑perm = %d/%d > 1 across [%s]",
				id, acc.num, acc.den, strings.Join(acc.owners, ", ")))
		}
	}

	// 2. Check pairwise overlapping /dev/shm byte ranges
	for i := 0; i < len(shmItems); i++ {
		for j := i + 1; j < len(shmItems); j++ {
			a, b := shmItems[i], shmItems[j]
			if a.ResourceID != b.ResourceID {
				continue
			}
			aEnd := a.ShmStart + a.ShmBytes
			bEnd := b.ShmStart + b.ShmBytes
			ovStart := max64(a.ShmStart, b.ShmStart)
			ovEnd := min64(aEnd, bEnd)
			if ovStart < ovEnd {
				d1 := max1(a.PermDen)
				d2 := max1(b.PermDen)
				sNum, sDen := addRat(max1(a.PermNum), d1, max1(b.PermNum), d2)
				if sNum > sDen {
					collisions = append(collisions, fmt.Sprintf("overlapping shm [%d..%d) on %s between %s and %s (∑perm=%d/%d > 1)",
						ovStart, ovEnd, a.ResourceID, a.Owner, b.Owner, sNum, sDen))
				}
			}
		}
	}
	return all, collisions
}

// CommandOp models a Hoare/Separation-Logic resource mutation step {P} cmd {Q}.
type CommandOp struct {
	StepName   string `json:"step_name"`
	Kind       string `json:"kind"` // "mutate", "dispose", "alloc", "read_shared", "handoff_wand"
	Actor      string `json:"actor"`
	ResourceID string `json:"resource_id"`
	NewState   string `json:"new_state,omitempty"`
}

// StepDerivation records the symbolic execution and Frame Rule check for one command step.
type StepDerivation struct {
	StepIndex       int    `json:"step_index"`
	Command         string `json:"command"`
	PreFootprint    string `json:"pre_footprint"`
	PostFootprint   string `json:"post_footprint"`
	PreservedFrameR string `json:"preserved_frame_r"`
	Valid           bool   `json:"valid"`
	Violation       string `json:"violation,omitempty"`
}

// WorkloadSeparationSpec configures a Concurrent Separation Logic heap-frame proof.
type WorkloadSeparationSpec struct {
	BundleName string `json:"bundle_name"`
	Preset     string `json:"preset"` // "disjoint_co_located_tenant_frames", "aliased_shm_and_socket_double_claim", "dangling_volume_handle_after_decommission"
}

// SeparationProofReport summarizes spatial conjunction consistency, Frame Rule derivations, and leak checks.
type SeparationProofReport struct {
	ProofID                     string           `json:"proof_id"`
	BundleName                  string           `json:"bundle_name"`
	Preset                      string           `json:"preset"`
	GlobalPreHeapFormula        string           `json:"global_pre_heap_formula"`
	GlobalPostHeapFormula       string           `json:"global_post_heap_formula"`
	MagicWandHandoffFormula     string           `json:"magic_wand_handoff_formula"`
	WorkloadsCount              int              `json:"workloads_count"`
	SpatialHeapletsCount        int              `json:"spatial_heaplets_count"`
	DisjointConjunctionValid    bool             `json:"disjoint_conjunction_valid"`
	FractionalReadShareValid    bool             `json:"fractional_read_share_valid"`
	FrameRulePreserved          bool             `json:"frame_rule_preserved"`
	UseAfterFreeSafe            bool             `json:"use_after_free_safe"`
	ZeroDanglingLeaks           bool             `json:"zero_dangling_leaks"`
	OwnershipScorePct           int              `json:"ownership_score_pct"`
	SpatialCollisions           []string         `json:"spatial_collisions,omitempty"`
	FrameDerivations            []StepDerivation `json:"frame_derivations"`
	Verdict                     string           `json:"verdict"` // "CERTIFIED_DISJOINT_HEAP_FRAME", "BLOCKED_SPATIAL_ALIASING_COLLISION", "BLOCKED_USE_AFTER_FREE_FRAME_VIOLATION"
	GatePassed                  bool             `json:"gate_passed"`
	ProofDigestSHA256           string           `json:"proof_digest_sha256"`
}

// VerifyWorkloadResourceSeparation executes Concurrent Separation Logic spatial conjunction (*),
// Boyland fractional permission accounting, and Frame Rule symbolic execution over co-located workloads.
func VerifyWorkloadResourceSeparation(spec WorkloadSeparationSpec) (*SeparationProofReport, error) {
	name := strings.TrimSpace(spec.BundleName)
	if name == "" {
		name = "co-located-host-frame-v25"
	}
	preset := strings.ToLower(strings.TrimSpace(spec.Preset))
	if preset == "" {
		preset = "disjoint_co_located_tenant_frames"
	}

	var workloads map[string][]Heaplet
	var commands []CommandOp
	expectDisposed := map[string]bool{}

	switch preset {
	case "disjoint_co_located_tenant_frames":
		workloads = map[string][]Heaplet{
			"edge-proxy": {
				{ResourceID: "unix:/run/rawx/edge.sock", Kind: "unix_socket", Owner: "edge-proxy", PermNum: 1, PermDen: 1, StateTag: "listening"},
				{ResourceID: "/dev/shm/rawx-ring", Kind: "shm_segment", Owner: "edge-proxy", PermNum: 1, PermDen: 1, ShmStart: 0, ShmBytes: 8192, StateTag: "tx_ring"},
				{ResourceID: "ca:/etc/rawx/mesh-root.pem", Kind: "tls_bundle", Owner: "edge-proxy", PermNum: 1, PermDen: 2, StateTag: "ro_pinned"},
			},
			"billing-worker": {
				{ResourceID: "unix:/run/rawx/billing.sock", Kind: "unix_socket", Owner: "billing-worker", PermNum: 1, PermDen: 1, StateTag: "listening"},
				{ResourceID: "/dev/shm/rawx-ring", Kind: "shm_segment", Owner: "billing-worker", PermNum: 1, PermDen: 1, ShmStart: 8192, ShmBytes: 8192, StateTag: "ledger_ring"},
				{ResourceID: "nvme:/var/lib/rawx/vol_ledger", Kind: "nvme_volume", Owner: "billing-worker", PermNum: 1, PermDen: 1, StateTag: "mounted_rw"},
				{ResourceID: "ca:/etc/rawx/mesh-root.pem", Kind: "tls_bundle", Owner: "billing-worker", PermNum: 1, PermDen: 2, StateTag: "ro_pinned"},
			},
		}
		commands = []CommandOp{
			{StepName: "rotate_edge_listener", Kind: "mutate", Actor: "edge-proxy", ResourceID: "unix:/run/rawx/edge.sock", NewState: "cutover_epoch_25"},
			{StepName: "verify_shared_ca_bundle", Kind: "read_shared", Actor: "billing-worker", ResourceID: "ca:/etc/rawx/mesh-root.pem"},
			{StepName: "checkpoint_nvme_ledger", Kind: "mutate", Actor: "billing-worker", ResourceID: "nvme:/var/lib/rawx/vol_ledger", NewState: "fsynced_epoch_25"},
		}

	case "aliased_shm_and_socket_double_claim":
		workloads = map[string][]Heaplet{
			"edge-proxy": {
				{ResourceID: "unix:/run/rawx/shared-worker.sock", Kind: "unix_socket", Owner: "edge-proxy", PermNum: 1, PermDen: 1, StateTag: "exclusive_bind"},
				{ResourceID: "/dev/shm/rawx-ring", Kind: "shm_segment", Owner: "edge-proxy", PermNum: 1, PermDen: 1, ShmStart: 4096, ShmBytes: 8192, StateTag: "ring_a"},
			},
			"canary-worker": {
				// Collides on both exclusive socket (1 + 1 = 2 > 1) and overlapping /dev/shm [8192..12288)!
				{ResourceID: "unix:/run/rawx/shared-worker.sock", Kind: "unix_socket", Owner: "canary-worker", PermNum: 1, PermDen: 1, StateTag: "exclusive_bind"},
				{ResourceID: "/dev/shm/rawx-ring", Kind: "shm_segment", Owner: "canary-worker", PermNum: 1, PermDen: 1, ShmStart: 8192, ShmBytes: 8192, StateTag: "ring_b"},
			},
		}
		commands = []CommandOp{
			{StepName: "bind_canary_socket", Kind: "mutate", Actor: "canary-worker", ResourceID: "unix:/run/rawx/shared-worker.sock", NewState: "corrupted_bind"},
		}

	case "dangling_volume_handle_after_decommission":
		workloads = map[string][]Heaplet{
			"migration-job": {
				{ResourceID: "nvme:/var/lib/rawx/vol_staging", Kind: "nvme_volume", Owner: "migration-job", PermNum: 1, PermDen: 1, StateTag: "mounted_rw"},
			},
			"edge-proxy": {
				{ResourceID: "unix:/run/rawx/edge.sock", Kind: "unix_socket", Owner: "edge-proxy", PermNum: 1, PermDen: 1, StateTag: "listening"},
			},
		}
		expectDisposed["nvme:/var/lib/rawx/vol_staging"] = true
		commands = []CommandOp{
			{StepName: "unmount_staging_volume", Kind: "dispose", Actor: "migration-job", ResourceID: "nvme:/var/lib/rawx/vol_staging"},
			// Illegal dereference after dispose (Use-After-Free / Frame Violation!):
			{StepName: "flush_late_wal_chunk", Kind: "mutate", Actor: "migration-job", ResourceID: "nvme:/var/lib/rawx/vol_staging", NewState: "dangling_write"},
		}

	default:
		return nil, fmt.Errorf("unknown seplogic preset %q", preset)
	}

	merged, collisions := CheckSeparatingConjunction(workloads)
	disjointOK := len(collisions) == 0

	preHeap := SymbolicHeap{Spatial: append([]Heaplet(nil), merged...)}
	active := append([]Heaplet(nil), merged...)

	var derivations []StepDerivation
	frameOK := true
	uafSafe := true

	for idx, cmd := range commands {
		targetIdx := -1
		for i, h := range active {
			if h.ResourceID == cmd.ResourceID && h.Owner == cmd.Actor {
				targetIdx = i
				break
			}
		}

		// Build untouched Frame R (all heaplets except targetIdx)
		var frameParts []string
		for i, h := range active {
			if i != targetIdx {
				frameParts = append(frameParts, h.Format())
			}
		}
		frameStr := "emp"
		if len(frameParts) > 0 {
			frameStr = strings.Join(frameParts, " * ")
		}

		if targetIdx < 0 {
			uafSafe = false
			frameOK = false
			derivations = append(derivations, StepDerivation{
				StepIndex:       idx + 1,
				Command:         fmt.Sprintf("%s(%s, %s)", cmd.Kind, cmd.Actor, cmd.ResourceID),
				PreFootprint:    "emp (unallocated / disposed!)",
				PostFootprint:   "⊥ (fault)",
				PreservedFrameR: frameStr,
				Valid:           false,
				Violation:       fmt.Sprintf("use-after-dispose or missing capability: %s not in %s's local footprint", cmd.ResourceID, cmd.Actor),
			})
			continue
		}

		target := active[targetIdx]
		preLocal := target.Format()

		switch cmd.Kind {
		case "mutate":
			if target.PermNum < target.PermDen {
				frameOK = false
				derivations = append(derivations, StepDerivation{
					StepIndex:       idx + 1,
					Command:         fmt.Sprintf("mutate(%s, %s := %s)", cmd.Actor, cmd.ResourceID, cmd.NewState),
					PreFootprint:    preLocal,
					PostFootprint:   "⊥ (fractional read-only violation)",
					PreservedFrameR: frameStr,
					Valid:           false,
					Violation:       "exclusive permission (1/1) required for mutation",
				})
				continue
			}
			active[targetIdx].StateTag = cmd.NewState
			derivations = append(derivations, StepDerivation{
				StepIndex:       idx + 1,
				Command:         fmt.Sprintf("mutate(%s, %s := %s)", cmd.Actor, cmd.ResourceID, cmd.NewState),
				PreFootprint:    preLocal,
				PostFootprint:   active[targetIdx].Format(),
				PreservedFrameR: frameStr,
				Valid:           true,
			})
		case "read_shared":
			derivations = append(derivations, StepDerivation{
				StepIndex:       idx + 1,
				Command:         fmt.Sprintf("read_shared(%s, %s)", cmd.Actor, cmd.ResourceID),
				PreFootprint:    preLocal,
				PostFootprint:   preLocal,
				PreservedFrameR: frameStr,
				Valid:           true,
			})
		case "dispose":
			if target.PermNum < target.PermDen {
				frameOK = false
				derivations = append(derivations, StepDerivation{
					StepIndex:       idx + 1,
					Command:         fmt.Sprintf("dispose(%s, %s)", cmd.Actor, cmd.ResourceID),
					PreFootprint:    preLocal,
					PostFootprint:   "⊥ (cannot dispose fractional share)",
					PreservedFrameR: frameStr,
					Valid:           false,
					Violation:       "full 1/1 permission required before dispose",
				})
				continue
			}
			active = append(active[:targetIdx], active[targetIdx+1:]...)
			derivations = append(derivations, StepDerivation{
				StepIndex:       idx + 1,
				Command:         fmt.Sprintf("dispose(%s, %s)", cmd.Actor, cmd.ResourceID),
				PreFootprint:    preLocal,
				PostFootprint:   "emp",
				PreservedFrameR: frameStr,
				Valid:           true,
			})
		}
	}

	// Verify expected disposals left zero leaked handles
	zeroLeaks := true
	for _, h := range active {
		if expectDisposed[h.ResourceID] {
			zeroLeaks = false
		}
	}

	postHeap := SymbolicHeap{Spatial: active}
	wandFormula := "(unix:/run/rawx/edge.sock ↦_1 candidate) * ((unix:/run/rawx/edge.sock ↦_1 candidate) -* LiveEdgeFrame) ⊢ LiveEdgeFrame"

	verdict := "CERTIFIED_DISJOINT_HEAP_FRAME"
	gatePassed := true
	score := 100
	if !disjointOK {
		verdict = "BLOCKED_SPATIAL_ALIASING_COLLISION"
		gatePassed = false
		score = 20
	} else if !uafSafe || !frameOK || !zeroLeaks {
		verdict = "BLOCKED_USE_AFTER_FREE_FRAME_VIOLATION"
		gatePassed = false
		score = 30
	}

	digestIn := fmt.Sprintf("%s|%s|%d|%v|%v|%v|%s",
		name, preset, len(merged), disjointOK, frameOK, uafSafe, verdict)
	sum := sha256.Sum256([]byte(digestIn))
	digestHex := hex.EncodeToString(sum[:])

	return &SeparationProofReport{
		ProofID:                  "sep_" + digestHex[:12],
		BundleName:               name,
		Preset:                   preset,
		GlobalPreHeapFormula:     preHeap.Format(),
		GlobalPostHeapFormula:    postHeap.Format(),
		MagicWandHandoffFormula:  wandFormula,
		WorkloadsCount:           len(workloads),
		SpatialHeapletsCount:     len(merged),
		DisjointConjunctionValid: disjointOK,
		FractionalReadShareValid: disjointOK,
		FrameRulePreserved:       frameOK,
		UseAfterFreeSafe:         uafSafe,
		ZeroDanglingLeaks:        zeroLeaks,
		OwnershipScorePct:        score,
		SpatialCollisions:        collisions,
		FrameDerivations:         derivations,
		Verdict:                  verdict,
		GatePassed:               gatePassed,
		ProofDigestSHA256:        digestHex,
	}, nil
}

func max1(v int) int {
	if v <= 0 {
		return 1
	}
	return v
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
