// Package byzquorum implements a zero-dependency Asymmetric Byzantine Quorum
// System & Fail-Prone Slice Verifier (Cachin & Tackmann B^3 consistency and
// availability model).
//
// Each participating node declares subjective quorum slices over the fleet
// universe. VerifyAsymmetricByzantineQuorum enumerates all minimal valid
// quorums closed under slice satisfaction, checks pairwise honest intersection
// (Q_i ∩ Q_j) \ F != ∅ across every admissible Byzantine fault set F of size
// up to MaxByzantineFaults, and verifies per-node liveness availability.
package byzquorum

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strings"
)

// Asymmetric Byzantine quorum verdicts.
const (
	VerdictCertifiedIntersection = "CERTIFIED_ASYMMETRIC_QUORUM_INTERSECTION"
	VerdictWarnFragileOverlap    = "WARN_FRAGILE_SINGLE_HONEST_OVERLAP"
	VerdictBlockedSplitBrain     = "BLOCKED_SPLIT_BRAIN_DISJOINT_QUORUMS"
)

// NodeSlicePolicy defines a host's subjective trust slices (any one slice suffices locally).
type NodeSlicePolicy struct {
	NodeID string     `json:"node_id"`
	Region string     `json:"region"`
	Slices [][]string `json:"slices"`
}

// AsymmetricQuorumSpec configures an asymmetric Byzantine quorum verification.
type AsymmetricQuorumSpec struct {
	ClusterName        string            `json:"cluster_name"`
	Preset             string            `json:"preset"`
	MaxByzantineFaults int               `json:"max_byzantine_faults"`
	Nodes              []NodeSlicePolicy `json:"nodes"`
}

// QuorumPairAudit records the worst-case honest intersection between two minimal quorums.
type QuorumPairAudit struct {
	PairLabel         string   `json:"pair_label"`
	QuorumA           []string `json:"quorum_a"`
	QuorumB           []string `json:"quorum_b"`
	RawOverlapCount   int      `json:"raw_overlap_count"`
	HonestOverlapMin  int      `json:"honest_overlap_min"`
	SafeB3Consistent  bool     `json:"safe_b3_consistent"`
}

// AsymmetricQuorumReport summarizes Cachin-Tackmann B^3 safety and liveness results.
type AsymmetricQuorumReport struct {
	ProofID                string            `json:"proof_id"`
	ClusterName            string            `json:"cluster_name"`
	Preset                 string            `json:"preset"`
	UniverseSize           int               `json:"universe_size"`
	MaxByzantineFaults     int               `json:"max_byzantine_faults"`
	MinimalQuorumsCount    int               `json:"minimal_quorums_count"`
	PairsEvaluated         int               `json:"pairs_evaluated"`
	DisjointOrUnsafePairs  int               `json:"disjoint_or_unsafe_pairs"`
	MinHonestOverlap       int               `json:"min_honest_overlap"`
	IntactHonestNodes      int               `json:"intact_honest_nodes"`
	LivenessAvailable      bool              `json:"liveness_available"`
	B3SafetyVerified       bool              `json:"b3_safety_verified"`
	ResilienceScorePct     int               `json:"resilience_score_pct"`
	PairAudits             []QuorumPairAudit `json:"pair_audits"`
	WitnessConflictFormula string            `json:"witness_conflict_formula"`
	Diagnostic             string            `json:"diagnostic,omitempty"`
	Verdict                string            `json:"verdict"`
	GateAllowed            bool              `json:"gate_allowed"`
	ProofDigestSHA256      string            `json:"proof_digest_sha256"`
	ProofHeadHex           string            `json:"proof_head_hex"`
	ProofTailHex           string            `json:"proof_tail_hex"`
}

// combSlices generates all k-element subsets of peers integrated with self.
func combSlices(self string, peers []string, k int) [][]string {
	var out [][]string
	n := len(peers)
	if k <= 0 || k > n {
		return [][]string{{self}}
	}
	var rec func(start int, cur []string)
	rec = func(start int, cur []string) {
		if len(cur) == k {
			s := append([]string{self}, cur...)
			out = append(out, s)
			return
		}
		for i := start; i <= n-(k-len(cur)); i++ {
			rec(i+1, append(cur, peers[i]))
		}
	}
	rec(0, nil)
	return out
}

// PresetAsymmetricQuorumSpec returns one of three canonical multi-region fleet quorum topologies.
func PresetAsymmetricQuorumSpec(preset, clusterName string) AsymmetricQuorumSpec {
	name := strings.TrimSpace(clusterName)
	if name == "" {
		name = "global-b3-quorum-fleet-v30"
	}
	all6 := []string{"iad-1", "iad-2", "fra-1", "fra-2", "nrt-1", "sfo-1"}
	regions := map[string]string{
		"iad-1": "us-east", "iad-2": "us-east",
		"fra-1": "eu-central", "fra-2": "eu-central",
		"nrt-1": "ap-northeast", "sfo-1": "us-west",
	}

	switch strings.TrimSpace(preset) {
	case "fragile_single_honest_bridge":
		// Quorums of size 4 over 6 nodes -> pairwise overlap >= 2; minus f=1 fault -> MinHonestOverlap == 1!
		nodes := make([]NodeSlicePolicy, len(all6))
		for i, id := range all6 {
			var peers []string
			for _, p := range all6 {
				if p != id {
					peers = append(peers, p)
				}
			}
			nodes[i] = NodeSlicePolicy{
				NodeID: id,
				Region: regions[id],
				Slices: combSlices(id, peers, 3), // self + 3 peers = 4-node quorums
			}
		}
		return AsymmetricQuorumSpec{
			ClusterName:        name,
			Preset:             "fragile_single_honest_bridge",
			MaxByzantineFaults: 1,
			Nodes:              nodes,
		}
	case "split_brain_disjoint_trust_cliques":
		// Two insular 3-node cliques ({iad-1,iad-2,sfo-1} and {fra-1,fra-2,nrt-1}) with zero cross-ocean overlap!
		west := []string{"iad-1", "iad-2", "sfo-1"}
		east := []string{"fra-1", "fra-2", "nrt-1"}
		var nodes []NodeSlicePolicy
		for _, id := range west {
			nodes = append(nodes, NodeSlicePolicy{NodeID: id, Region: regions[id], Slices: [][]string{west}})
		}
		for _, id := range east {
			nodes = append(nodes, NodeSlicePolicy{NodeID: id, Region: regions[id], Slices: [][]string{east}})
		}
		return AsymmetricQuorumSpec{
			ClusterName:        name,
			Preset:             "split_brain_disjoint_trust_cliques",
			MaxByzantineFaults: 1,
			Nodes:              nodes,
		}
	default:
		// 5-of-6 asymmetric slices across 6 nodes: any two 5-quorums overlap in >= 4 nodes; minus f=1 -> >= 3 honest!
		nodes := make([]NodeSlicePolicy, len(all6))
		for i, id := range all6 {
			var peers []string
			for _, p := range all6 {
				if p != id {
					peers = append(peers, p)
				}
			}
			nodes[i] = NodeSlicePolicy{
				NodeID: id,
				Region: regions[id],
				Slices: combSlices(id, peers, 4), // self + 4 peers = 5-node quorums
			}
		}
		return AsymmetricQuorumSpec{
			ClusterName:        name,
			Preset:             "certified_multi_region_b3_quorum",
			MaxByzantineFaults: 1,
			Nodes:              nodes,
		}
	}
}

// VerifyAsymmetricByzantineQuorum enumerates minimal quorums and verifies Cachin-Tackmann B^3 safety & liveness.
func VerifyAsymmetricByzantineQuorum(spec AsymmetricQuorumSpec) (*AsymmetricQuorumReport, error) {
	n := len(spec.Nodes)
	if n < 2 || n > 14 {
		return nil, errors.New("byzquorum: fleet size must be in [2, 14] for exact subset enumeration")
	}
	if spec.MaxByzantineFaults < 0 || spec.MaxByzantineFaults >= n {
		return nil, errors.New("byzquorum: max_byzantine_faults must be in [0, len(nodes)-1]")
	}
	if strings.TrimSpace(spec.ClusterName) == "" {
		spec.ClusterName = "unnamed-byzquorum-cluster"
	}

	idToBit := make(map[string]int, n)
	bitToID := make([]string, n)
	for i, nd := range spec.Nodes {
		id := strings.TrimSpace(nd.NodeID)
		if id == "" {
			return nil, errors.New("byzquorum: empty node_id")
		}
		if _, exists := idToBit[id]; exists {
			return nil, fmt.Errorf("byzquorum: duplicate node_id %q", id)
		}
		idToBit[id] = i
		bitToID[i] = id
	}

	sliceMasks := make([][]uint32, n)
	for i, nd := range spec.Nodes {
		if len(nd.Slices) == 0 {
			return nil, fmt.Errorf("byzquorum: node %q has zero quorum slices", nd.NodeID)
		}
		for _, sl := range nd.Slices {
			m := uint32(1 << i)
			for _, pid := range sl {
				b, ok := idToBit[strings.TrimSpace(pid)]
				if !ok {
					return nil, fmt.Errorf("byzquorum: unknown peer %q in slice of %q", pid, nd.NodeID)
				}
				m |= (1 << b)
			}
			sliceMasks[i] = append(sliceMasks[i], m)
		}
	}

	isQuorum := func(q uint32) bool {
		if q == 0 {
			return false
		}
		for i := 0; i < n; i++ {
			if (q & (1 << i)) == 0 {
				continue
			}
			satisfied := false
			for _, sm := range sliceMasks[i] {
				if (q & sm) == sm {
					satisfied = true
					break
				}
			}
			if !satisfied {
				return false
			}
		}
		return true
	}

	// Enumerate all non-empty quorums and retain inclusion-minimal quorums
	var allQuorums []uint32
	totalMasks := uint32(1 << n)
	for mask := uint32(1); mask < totalMasks; mask++ {
		if isQuorum(mask) {
			allQuorums = append(allQuorums, mask)
		}
	}
	if len(allQuorums) == 0 {
		return nil, errors.New("byzquorum: no non-empty quorum exists under the specified slices")
	}

	var minQuorums []uint32
	for _, q := range allQuorums {
		minimal := true
		for _, other := range allQuorums {
			if other != q && (other&q) == other {
				minimal = false
				break
			}
		}
		if minimal {
			minQuorums = append(minQuorums, q)
		}
	}

	maskNames := func(m uint32) []string {
		var out []string
		for i := 0; i < n; i++ {
			if (m & (1 << i)) != 0 {
				out = append(out, bitToID[i])
			}
		}
		return out
	}

	// Enumerate all admissible Byzantine fault sets F with |F| <= f
	var faultMasks []uint32
	for fm := uint32(0); fm < totalMasks; fm++ {
		if bits.OnesCount32(fm) <= spec.MaxByzantineFaults {
			faultMasks = append(faultMasks, fm)
		}
	}

	// Check liveness under worst-case fault set F: every honest node must belong to a fault-free quorum
	livenessOK := true
	minIntact := n
	for _, fm := range faultMasks {
		honestMask := (totalMasks - 1) &^ fm
		intactHere := 0
		for i := 0; i < n; i++ {
			if (honestMask & (1 << i)) == 0 {
				continue
			}
			hasLiveQ := false
			for _, q := range allQuorums {
				if (q&(1<<i)) != 0 && (q&fm) == 0 {
					hasLiveQ = true
					break
				}
			}
			if hasLiveQ {
				intactHere++
			} else {
				livenessOK = false
			}
		}
		if intactHere < minIntact {
			minIntact = intactHere
		}
	}

	// Check pairwise B^3 quorum intersection across all minimal quorum pairs (including self-pairs under faults)
	minHonestOverlap := n
	unsafePairs := 0
	pairsEvaluated := 0
	var audits []QuorumPairAudit
	conflictFormula := ""

	for i := 0; i < len(minQuorums); i++ {
		for j := i; j < len(minQuorums); j++ {
			qa, qb := minQuorums[i], minQuorums[j]
			inter := qa & qb
			rawOverlap := bits.OnesCount32(inter)
			honestMin := rawOverlap - spec.MaxByzantineFaults
			if honestMin < 0 {
				honestMin = 0
			}
			pairsEvaluated++
			safe := honestMin >= 1
			if !safe {
				unsafePairs++
				if conflictFormula == "" {
					conflictFormula = fmt.Sprintf("Q_%d={%s} ∩ Q_%d={%s} = {%s} (honest_overlap=%d under f=%d)",
						i+1, strings.Join(maskNames(qa), ","),
						j+1, strings.Join(maskNames(qb), ","),
						strings.Join(maskNames(inter), ","),
						honestMin, spec.MaxByzantineFaults)
				}
			}
			if honestMin < minHonestOverlap {
				minHonestOverlap = honestMin
			}
			if len(audits) < 8 || !safe {
				if len(audits) < 10 {
					audits = append(audits, QuorumPairAudit{
						PairLabel:        fmt.Sprintf("Q%d∩Q%d", i+1, j+1),
						QuorumA:          maskNames(qa),
						QuorumB:          maskNames(qb),
						RawOverlapCount:  rawOverlap,
						HonestOverlapMin: honestMin,
						SafeB3Consistent: safe,
					})
				}
			}
		}
	}

	sort.Slice(audits, func(i, j int) bool {
		if audits[i].HonestOverlapMin != audits[j].HonestOverlapMin {
			return audits[i].HonestOverlapMin < audits[j].HonestOverlapMin
		}
		return audits[i].PairLabel < audits[j].PairLabel
	})
	if len(audits) > 6 {
		audits = audits[:6]
	}
	if conflictFormula == "" && len(audits) > 0 {
		conflictFormula = fmt.Sprintf("Tightest B^3 witness %s: {%s} ∩ {%s} retains >= %d honest nodes across all |F|<=%d",
			audits[0].PairLabel, strings.Join(audits[0].QuorumA, ","), strings.Join(audits[0].QuorumB, ","),
			minHonestOverlap, spec.MaxByzantineFaults)
	}

	b3Safe := unsafePairs == 0
	verdict := VerdictCertifiedIntersection
	gateAllowed := true
	score := 100
	diag := ""

	switch {
	case !b3Safe || !livenessOK:
		verdict = VerdictBlockedSplitBrain
		gateAllowed = false
		score = 22
		diag = fmt.Sprintf("Cachin-Tackmann B^3 consistency violated (%d disjoint/unsafe quorum pairs, liveness=%v): %s.",
			unsafePairs, livenessOK, conflictFormula)
	case minHonestOverlap == 1:
		verdict = VerdictWarnFragileOverlap
		gateAllowed = true
		score = 68
		diag = fmt.Sprintf("Asymmetric quorum intersection holds with single-node honest margin (min honest overlap = 1 under f=%d); expand cross-region slices to >= 5-of-6.",
			spec.MaxByzantineFaults)
	default:
		verdict = VerdictCertifiedIntersection
		gateAllowed = true
		score = 100
	}

	rep := &AsymmetricQuorumReport{
		ClusterName:            spec.ClusterName,
		Preset:                 spec.Preset,
		UniverseSize:           n,
		MaxByzantineFaults:     spec.MaxByzantineFaults,
		MinimalQuorumsCount:    len(minQuorums),
		PairsEvaluated:         pairsEvaluated,
		DisjointOrUnsafePairs:  unsafePairs,
		MinHonestOverlap:       minHonestOverlap,
		IntactHonestNodes:      minIntact,
		LivenessAvailable:      livenessOK,
		B3SafetyVerified:       b3Safe,
		ResilienceScorePct:     score,
		PairAudits:             audits,
		WitnessConflictFormula: conflictFormula,
		Diagnostic:             diag,
		Verdict:                verdict,
		GateAllowed:            gateAllowed,
	}

	canon, _ := json.Marshal(struct {
		Cluster string            `json:"cluster"`
		N       int               `json:"n"`
		F       int               `json:"f"`
		MinQ    int               `json:"min_q"`
		Overlap int               `json:"overlap"`
		Unsafe  int               `json:"unsafe"`
		Verdict string            `json:"verdict"`
		Audits  []QuorumPairAudit `json:"audits"`
	}{
		Cluster: rep.ClusterName,
		N:       rep.UniverseSize,
		F:       rep.MaxByzantineFaults,
		MinQ:    rep.MinimalQuorumsCount,
		Overlap: rep.MinHonestOverlap,
		Unsafe:  rep.DisjointOrUnsafePairs,
		Verdict: rep.Verdict,
		Audits:  rep.PairAudits,
	})
	sum := sha256.Sum256(canon)
	hexStr := hex.EncodeToString(sum[:])
	rep.ProofDigestSHA256 = hexStr
	rep.ProofHeadHex = hexStr[:12]
	rep.ProofTailHex = hexStr[len(hexStr)-12:]
	rep.ProofID = "byzquorum_" + hexStr[:14]
	return rep, nil
}
