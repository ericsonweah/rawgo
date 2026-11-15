package deploy

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrUnsatisfiablePlacement indicates that no valid replica assignment can satisfy all
	// failure-domain anti-affinity, quorum survivability, and node capacity constraints.
	ErrUnsatisfiablePlacement = errors.New("deploy: unsatisfiable failure-domain placement policy")

	// ErrInvalidFencingConfig indicates invalid Ed25519 key material, TTL, or empty resource/holder IDs.
	ErrInvalidFencingConfig = errors.New("deploy: invalid fencing lease configuration")

	// ErrLeaseHeldByAnother indicates another holder currently owns an unexpired fencing lease on the resource.
	ErrLeaseHeldByAnother = errors.New("deploy: fencing lease currently held by another active holder")

	// ErrLeaseNotHeld indicates the caller does not hold an active lease on the resource.
	ErrLeaseNotHeld = errors.New("deploy: fencing lease is not held by caller")

	// ErrInvalidFencingSignature indicates Ed25519 signature verification failed on a SignedFencingLease.
	ErrInvalidFencingSignature = errors.New("deploy: invalid Ed25519 signature on fencing lease")

	// ErrFencingLeaseExpired indicates a SignedFencingLease's ExpiresAt wall-clock deadline has passed.
	ErrFencingLeaseExpired = errors.New("deploy: fencing lease has expired")

	// ErrStaleFencingToken indicates a SignedFencingLease carries an epoch strictly older than the
	// target's observed high-water fencing token (superseded zombie coordinator).
	ErrStaleFencingToken = errors.New("deploy: stale fencing token superseded by newer epoch")
)

const (
	defaultFencingLeaseTTL = 30 * time.Second
	fencingDomainPrefix    = "rawgo-fencing-lease-v1\x00"
)

// =============================================================================
// 1. Multi-Region Failure-Domain Anti-Affinity Placement & Rebalancer
// =============================================================================

// FailureDomainNode describes a candidate compute host and its hierarchical failure domain
// (Region -> Zone -> Rack -> NodeID) along with CPU/memory capacity and operational health.
type FailureDomainNode struct {
	NodeID           string            `json:"node_id"`
	Region           string            `json:"region"`
	Zone             string            `json:"zone"`
	Rack             string            `json:"rack"`
	CapacityCPU      int               `json:"capacity_cpu"`
	CapacityMemoryMB int               `json:"capacity_memory_mb"`
	UsedCPU          int               `json:"used_cpu"`
	UsedMemoryMB     int               `json:"used_memory_mb"`
	Healthy          bool              `json:"healthy"`
	Cordoned         bool              `json:"cordoned"`
	Labels           map[string]string `json:"labels,omitempty"`
}

// PlacementPolicy defines replica count, hierarchical failure-domain spread requirements,
// per-replica resource demands, and single-region / single-zone quorum survivability invariants.
type PlacementPolicy struct {
	ReplicaCount               int  `json:"replica_count"`
	MinDistinctRegions         int  `json:"min_distinct_regions"`
	MinDistinctZones           int  `json:"min_distinct_zones"`
	MaxReplicasPerZone         int  `json:"max_replicas_per_zone"`
	MaxReplicasPerNode         int  `json:"max_replicas_per_node"` // default 1 when <= 0
	RequireRackSpread          bool `json:"require_rack_spread"`
	RequiredCPUPerReplica      int  `json:"required_cpu_per_replica"`
	RequiredMemoryMBPerReplica int  `json:"required_memory_mb_per_replica"`
	SurviveSingleRegionLoss    bool `json:"survive_single_region_loss"`
	SurviveSingleZoneLoss      bool `json:"survive_single_zone_loss"`
}

// ReplicaAssignment binds one logical replica index to a physical FailureDomainNode.
type ReplicaAssignment struct {
	ReplicaIndex int    `json:"replica_index"`
	NodeID       string `json:"node_id"`
	Region       string `json:"region"`
	Zone         string `json:"zone"`
	Rack         string `json:"rack"`
}

// PlacementPlan summarizes a deterministic failure-domain placement and its blast-radius invariants.
type PlacementPlan struct {
	Assignments                 []ReplicaAssignment `json:"assignments"`
	RegionDistribution          map[string]int      `json:"region_distribution"`
	ZoneDistribution            map[string]int      `json:"zone_distribution"`
	RackDistribution            map[string]int      `json:"rack_distribution"`
	NodeDistribution            map[string]int      `json:"node_distribution"`
	MaxRegionFailureBlastRadius int                 `json:"max_region_failure_blast_radius"`
	MaxZoneFailureBlastRadius   int                 `json:"max_zone_failure_blast_radius"`
	QuorumMajority              int                 `json:"quorum_majority"`
	QuorumSafeUnderRegionLoss   bool                `json:"quorum_safe_under_region_loss"`
	QuorumSafeUnderZoneLoss     bool                `json:"quorum_safe_under_zone_loss"`
}

// ReplicaMigration describes one replica placement mutation computed by RebalanceFailureDomainPlacement.
type ReplicaMigration struct {
	ReplicaIndex int    `json:"replica_index"`
	FromNodeID   string `json:"from_node_id,omitempty"`
	FromRegion   string `json:"from_region,omitempty"`
	FromZone     string `json:"from_zone,omitempty"`
	ToNodeID     string `json:"to_node_id"`
	ToRegion     string `json:"to_region"`
	ToZone       string `json:"to_zone"`
	Reason       string `json:"reason"`
}

// PlacementRebalancePlan reports the repaired PlacementPlan and the minimal set of ReplicaMigrations.
type PlacementRebalancePlan struct {
	Plan           *PlacementPlan      `json:"plan"`
	Assignments    []ReplicaAssignment `json:"assignments"`
	Moves          []ReplicaMigration  `json:"moves"`
	PreservedCount int                 `json:"preserved_count"`
	EvictedCount   int                 `json:"evicted_count"`
}

// QuorumMajority returns floor(replicaCount/2) + 1 for replicaCount >= 1 (or 0 when <= 0).
func QuorumMajority(replicaCount int) int {
	if replicaCount <= 0 {
		return 0
	}
	return (replicaCount / 2) + 1
}

type normalizedPlacementBounds struct {
	replicaCount int
	quorum       int
	maxPerNode   int
	maxPerZone   int
	maxPerRegion int
	reqCPU       int
	reqMemMB     int
}

func validateAndCompilePlacementBounds(policy PlacementPolicy) (normalizedPlacementBounds, error) {
	if policy.ReplicaCount <= 0 {
		return normalizedPlacementBounds{}, fmt.Errorf("%w: replica_count (%d) must be >= 1", ErrUnsatisfiablePlacement, policy.ReplicaCount)
	}
	if policy.RequiredCPUPerReplica < 0 || policy.RequiredMemoryMBPerReplica < 0 {
		return normalizedPlacementBounds{}, fmt.Errorf("%w: required CPU/memory per replica cannot be negative", ErrUnsatisfiablePlacement)
	}
	if policy.MinDistinctRegions > policy.ReplicaCount {
		return normalizedPlacementBounds{}, fmt.Errorf("%w: min_distinct_regions (%d) exceeds replica_count (%d)",
			ErrUnsatisfiablePlacement, policy.MinDistinctRegions, policy.ReplicaCount)
	}
	if policy.MinDistinctZones > policy.ReplicaCount {
		return normalizedPlacementBounds{}, fmt.Errorf("%w: min_distinct_zones (%d) exceeds replica_count (%d)",
			ErrUnsatisfiablePlacement, policy.MinDistinctZones, policy.ReplicaCount)
	}

	maxPerNode := policy.MaxReplicasPerNode
	if maxPerNode <= 0 {
		maxPerNode = 1
	}

	quorum := QuorumMajority(policy.ReplicaCount)
	maxPerRegion := policy.ReplicaCount
	if policy.SurviveSingleRegionLoss {
		allowed := policy.ReplicaCount - quorum
		if allowed < 1 {
			return normalizedPlacementBounds{}, fmt.Errorf("%w: survive_single_region_loss cannot be met with replica_count=%d (quorum=%d)",
				ErrUnsatisfiablePlacement, policy.ReplicaCount, quorum)
		}
		maxPerRegion = allowed
	}

	maxPerZone := policy.ReplicaCount
	if policy.MaxReplicasPerZone > 0 && policy.MaxReplicasPerZone < maxPerZone {
		maxPerZone = policy.MaxReplicasPerZone
	}
	if policy.SurviveSingleZoneLoss {
		allowed := policy.ReplicaCount - quorum
		if allowed < 1 {
			return normalizedPlacementBounds{}, fmt.Errorf("%w: survive_single_zone_loss cannot be met with replica_count=%d (quorum=%d)",
				ErrUnsatisfiablePlacement, policy.ReplicaCount, quorum)
		}
		if allowed < maxPerZone {
			maxPerZone = allowed
		}
	}

	return normalizedPlacementBounds{
		replicaCount: policy.ReplicaCount,
		quorum:       quorum,
		maxPerNode:   maxPerNode,
		maxPerZone:   maxPerZone,
		maxPerRegion: maxPerRegion,
		reqCPU:       policy.RequiredCPUPerReplica,
		reqMemMB:     policy.RequiredMemoryMBPerReplica,
	}, nil
}

type preparedNode struct {
	node    FailureDomainNode
	zoneKey string
	rackKey string
}

func prepareCandidateNodes(nodes []FailureDomainNode) ([]preparedNode, map[string]int, error) {
	if len(nodes) == 0 {
		return nil, nil, fmt.Errorf("%w: node inventory is empty", ErrUnsatisfiablePlacement)
	}
	cleaned := make([]FailureDomainNode, len(nodes))
	seenNodeID := make(map[string]struct{}, len(nodes))
	zoneRegions := make(map[string]string, len(nodes))
	qualifyZone := false

	for i, raw := range nodes {
		raw.NodeID = strings.TrimSpace(raw.NodeID)
		raw.Region = strings.TrimSpace(raw.Region)
		raw.Zone = strings.TrimSpace(raw.Zone)
		raw.Rack = strings.TrimSpace(raw.Rack)
		if raw.NodeID == "" {
			return nil, nil, fmt.Errorf("%w: nodes[%d] has empty NodeID", ErrUnsatisfiablePlacement, i)
		}
		if _, dup := seenNodeID[raw.NodeID]; dup {
			return nil, nil, fmt.Errorf("%w: duplicate NodeID %q", ErrUnsatisfiablePlacement, raw.NodeID)
		}
		seenNodeID[raw.NodeID] = struct{}{}
		if raw.Region == "" {
			raw.Region = "default-region"
		}
		if raw.Zone == "" {
			raw.Zone = raw.Region + "-default-zone"
		}
		if prevReg, exists := zoneRegions[raw.Zone]; exists && prevReg != raw.Region {
			qualifyZone = true
		} else {
			zoneRegions[raw.Zone] = raw.Region
		}
		cleaned[i] = raw
	}

	sort.Slice(cleaned, func(i, j int) bool {
		if cleaned[i].Region != cleaned[j].Region {
			return cleaned[i].Region < cleaned[j].Region
		}
		if cleaned[i].Zone != cleaned[j].Zone {
			return cleaned[i].Zone < cleaned[j].Zone
		}
		if cleaned[i].Rack != cleaned[j].Rack {
			return cleaned[i].Rack < cleaned[j].Rack
		}
		return cleaned[i].NodeID < cleaned[j].NodeID
	})

	out := make([]preparedNode, len(cleaned))
	idxByID := make(map[string]int, len(cleaned))
	for i, n := range cleaned {
		zk := n.Zone
		if qualifyZone {
			zk = n.Region + "/" + n.Zone
		}
		rk := zk + "/" + n.Rack
		if n.Rack == "" {
			rk = zk + "/node:" + n.NodeID
		}
		out[i] = preparedNode{
			node:    n,
			zoneKey: zk,
			rackKey: rk,
		}
		idxByID[n.NodeID] = i
	}
	return out, idxByID, nil
}

func nodeBaseSchedulable(n FailureDomainNode) (bool, string) {
	if !n.Healthy {
		return false, "node_unhealthy"
	}
	if n.Cordoned {
		return false, "node_cordoned"
	}
	if n.UsedCPU < 0 || n.UsedMemoryMB < 0 {
		return false, "invalid_negative_usage"
	}
	if n.CapacityCPU > 0 && n.UsedCPU > n.CapacityCPU {
		return false, "node_overloaded"
	}
	if n.CapacityMemoryMB > 0 && n.UsedMemoryMB > n.CapacityMemoryMB {
		return false, "node_overloaded"
	}
	return true, ""
}

func nodeHasCapacityFor(n FailureDomainNode, nextReplicaCountOnNode int, bounds normalizedPlacementBounds) bool {
	if bounds.reqCPU > 0 || n.CapacityCPU > 0 {
		if n.UsedCPU+nextReplicaCountOnNode*bounds.reqCPU > n.CapacityCPU {
			return false
		}
	}
	if bounds.reqMemMB > 0 || n.CapacityMemoryMB > 0 {
		if n.UsedMemoryMB+nextReplicaCountOnNode*bounds.reqMemMB > n.CapacityMemoryMB {
			return false
		}
	}
	return true
}

func nodeUtilizationScore(n FailureDomainNode, assignedOnNode int, bounds normalizedPlacementBounds) (ratio float64, rawLoad int) {
	effCPU := n.UsedCPU + assignedOnNode*bounds.reqCPU
	effMem := n.UsedMemoryMB + assignedOnNode*bounds.reqMemMB
	rawLoad = effCPU + effMem

	var terms int
	var sum float64
	if n.CapacityCPU > 0 {
		sum += float64(effCPU) / float64(n.CapacityCPU)
		terms++
	}
	if n.CapacityMemoryMB > 0 {
		sum += float64(effMem) / float64(n.CapacityMemoryMB)
		terms++
	}
	if terms > 0 {
		return sum / float64(terms), rawLoad
	}
	return float64(rawLoad), rawLoad
}

type placementWorkingState struct {
	nodeCount   map[string]int
	rackCount   map[string]int
	zoneCount   map[string]int
	regionCount map[string]int
}

func newPlacementWorkingState(nNodes int) *placementWorkingState {
	return &placementWorkingState{
		nodeCount:   make(map[string]int, nNodes),
		rackCount:   make(map[string]int, nNodes),
		zoneCount:   make(map[string]int, 16),
		regionCount: make(map[string]int, 8),
	}
}

func (st *placementWorkingState) record(pn preparedNode) {
	st.nodeCount[pn.node.NodeID]++
	st.rackCount[pn.rackKey]++
	st.zoneCount[pn.zoneKey]++
	st.regionCount[pn.node.Region]++
}

func (st *placementWorkingState) unrecord(pn preparedNode) {
	if v := st.nodeCount[pn.node.NodeID] - 1; v <= 0 {
		delete(st.nodeCount, pn.node.NodeID)
	} else {
		st.nodeCount[pn.node.NodeID] = v
	}
	if v := st.rackCount[pn.rackKey] - 1; v <= 0 {
		delete(st.rackCount, pn.rackKey)
	} else {
		st.rackCount[pn.rackKey] = v
	}
	if v := st.zoneCount[pn.zoneKey] - 1; v <= 0 {
		delete(st.zoneCount, pn.zoneKey)
	} else {
		st.zoneCount[pn.zoneKey] = v
	}
	if v := st.regionCount[pn.node.Region] - 1; v <= 0 {
		delete(st.regionCount, pn.node.Region)
	} else {
		st.regionCount[pn.node.Region] = v
	}
}

func selectNextBestCandidate(
	candidates []preparedNode,
	st *placementWorkingState,
	policy PlacementPolicy,
	bounds normalizedPlacementBounds,
	remainingToPlace int,
) (int, string) {
	bestIdx := -1
	var (
		healthyCount       int
		capacityOKCount    int
		nodeCapOKCount     int
		rackOKCount        int
		zoneCapOKCount     int
		regionCapOKCount   int
	)

	needNewRegions := 0
	if policy.MinDistinctRegions > len(st.regionCount) {
		needNewRegions = policy.MinDistinctRegions - len(st.regionCount)
	}
	forceFreshRegion := needNewRegions >= remainingToPlace && needNewRegions > 0

	needNewZones := 0
	if policy.MinDistinctZones > len(st.zoneCount) {
		needNewZones = policy.MinDistinctZones - len(st.zoneCount)
	}
	forceFreshZone := needNewZones >= remainingToPlace && needNewZones > 0

	betterCandidate := func(a, b preparedNode) bool {
		// If remaining slots equal unmet MinDistinctZones, prefer a fresh zone immediately.
		if forceFreshZone {
			aFreshZ := st.zoneCount[a.zoneKey] == 0
			bFreshZ := st.zoneCount[b.zoneKey] == 0
			if aFreshZ != bFreshZ {
				return aFreshZ
			}
		}
		// 1. Spread round-robin across Regions first.
		ra, rb := st.regionCount[a.node.Region], st.regionCount[b.node.Region]
		if ra != rb {
			return ra < rb
		}
		// 2. Spread across least-populated Zones next.
		za, zb := st.zoneCount[a.zoneKey], st.zoneCount[b.zoneKey]
		if za != zb {
			return za < zb
		}
		// 3. Spread across least-populated Racks next.
		ka, kb := st.rackCount[a.rackKey], st.rackCount[b.rackKey]
		if ka != kb {
			return ka < kb
		}
		// 4. Deterministic Region -> Zone -> least-loaded NodeID (with Rack spread).
		if a.node.Region != b.node.Region {
			return a.node.Region < b.node.Region
		}
		if a.zoneKey != b.zoneKey {
			return a.zoneKey < b.zoneKey
		}
		loadA, rawA := nodeUtilizationScore(a.node, st.nodeCount[a.node.NodeID], bounds)
		loadB, rawB := nodeUtilizationScore(b.node, st.nodeCount[b.node.NodeID], bounds)
		const eps = 1e-9
		if loadA+eps < loadB || loadB+eps < loadA {
			return loadA < loadB
		}
		if rawA != rawB {
			return rawA < rawB
		}
		if a.node.Rack != b.node.Rack {
			return a.node.Rack < b.node.Rack
		}
		return a.node.NodeID < b.node.NodeID
	}

	for i, cand := range candidates {
		if ok, _ := nodeBaseSchedulable(cand.node); !ok {
			continue
		}
		healthyCount++

		curOnNode := st.nodeCount[cand.node.NodeID]
		if !nodeHasCapacityFor(cand.node, curOnNode+1, bounds) {
			continue
		}
		capacityOKCount++

		if curOnNode >= bounds.maxPerNode {
			continue
		}
		nodeCapOKCount++

		if policy.RequireRackSpread {
			if cand.node.Rack == "" && st.rackCount[cand.rackKey] > 0 {
				continue
			}
			if st.rackCount[cand.rackKey] >= 1 {
				continue
			}
		}
		rackOKCount++

		if st.zoneCount[cand.zoneKey] >= bounds.maxPerZone {
			continue
		}
		if forceFreshZone && st.zoneCount[cand.zoneKey] > 0 {
			continue
		}
		zoneCapOKCount++

		if st.regionCount[cand.node.Region] >= bounds.maxPerRegion {
			continue
		}
		if forceFreshRegion && st.regionCount[cand.node.Region] > 0 {
			continue
		}
		regionCapOKCount++

		if bestIdx < 0 || betterCandidate(cand, candidates[bestIdx]) {
			bestIdx = i
		}
	}

	if bestIdx >= 0 {
		return bestIdx, ""
	}

	switch {
	case healthyCount == 0:
		return -1, "no healthy uncordoned non-overloaded nodes available"
	case capacityOKCount == 0:
		return -1, fmt.Sprintf("insufficient CPU/memory capacity across healthy nodes (need cpu=%d mem_mb=%d per replica)",
			bounds.reqCPU, bounds.reqMemMB)
	case nodeCapOKCount == 0:
		return -1, fmt.Sprintf("max_replicas_per_node (%d) exhausted across eligible nodes", bounds.maxPerNode)
	case rackOKCount == 0:
		return -1, "require_rack_spread exhausted available distinct racks"
	case zoneCapOKCount == 0:
		if forceFreshZone {
			return -1, fmt.Sprintf("min_distinct_zones (%d) cannot be satisfied with available zones (%d)",
				policy.MinDistinctZones, len(st.zoneCount))
		}
		if policy.SurviveSingleZoneLoss {
			return -1, fmt.Sprintf("survive_single_zone_loss cap (%d per zone for quorum=%d) exhausted available zones",
				bounds.maxPerZone, bounds.quorum)
		}
		return -1, fmt.Sprintf("max_replicas_per_zone (%d) exhausted available zones", bounds.maxPerZone)
	default:
		if forceFreshRegion {
			return -1, fmt.Sprintf("min_distinct_regions (%d) cannot be satisfied with available regions (%d)",
				policy.MinDistinctRegions, len(st.regionCount))
		}
		return -1, fmt.Sprintf("survive_single_region_loss cap (%d per region for quorum=%d) exhausted available regions (%d)",
			bounds.maxPerRegion, bounds.quorum, len(st.regionCount))
	}
}

func buildAndVerifyPlacementPlan(
	assignments []ReplicaAssignment,
	prepared []preparedNode,
	idxByID map[string]int,
	policy PlacementPolicy,
	bounds normalizedPlacementBounds,
) (*PlacementPlan, error) {
	sort.Slice(assignments, func(i, j int) bool {
		return assignments[i].ReplicaIndex < assignments[j].ReplicaIndex
	})

	regionDist := make(map[string]int)
	zoneDist := make(map[string]int)
	rackDist := make(map[string]int)
	nodeDist := make(map[string]int)

	maxReg := 0
	maxZone := 0
	for _, a := range assignments {
		pn := prepared[idxByID[a.NodeID]]
		regionDist[a.Region]++
		if regionDist[a.Region] > maxReg {
			maxReg = regionDist[a.Region]
		}
		zoneDist[pn.zoneKey]++
		if zoneDist[pn.zoneKey] > maxZone {
			maxZone = zoneDist[pn.zoneKey]
		}
		rackLabel := a.Rack
		if rackLabel == "" {
			rackLabel = pn.rackKey
		}
		rackDist[rackLabel]++
		nodeDist[a.NodeID]++
	}

	if policy.MinDistinctRegions > 0 && len(regionDist) < policy.MinDistinctRegions {
		return nil, fmt.Errorf("%w: min_distinct_regions=%d not met (assigned %d regions)",
			ErrUnsatisfiablePlacement, policy.MinDistinctRegions, len(regionDist))
	}
	if policy.MinDistinctZones > 0 && len(zoneDist) < policy.MinDistinctZones {
		return nil, fmt.Errorf("%w: min_distinct_zones=%d not met (assigned %d zones)",
			ErrUnsatisfiablePlacement, policy.MinDistinctZones, len(zoneDist))
	}

	quorumSafeRegion := (bounds.replicaCount - maxReg) >= bounds.quorum
	quorumSafeZone := (bounds.replicaCount - maxZone) >= bounds.quorum

	if policy.SurviveSingleRegionLoss && !quorumSafeRegion {
		return nil, fmt.Errorf("%w: survive_single_region_loss violated (replica_count=%d max_in_single_region=%d quorum=%d)",
			ErrUnsatisfiablePlacement, bounds.replicaCount, maxReg, bounds.quorum)
	}
	if policy.SurviveSingleZoneLoss && !quorumSafeZone {
		return nil, fmt.Errorf("%w: survive_single_zone_loss violated (replica_count=%d max_in_single_zone=%d quorum=%d)",
			ErrUnsatisfiablePlacement, bounds.replicaCount, maxZone, bounds.quorum)
	}

	return &PlacementPlan{
		Assignments:                 assignments,
		RegionDistribution:          regionDist,
		ZoneDistribution:            zoneDist,
		RackDistribution:            rackDist,
		NodeDistribution:            nodeDist,
		MaxRegionFailureBlastRadius: maxReg,
		MaxZoneFailureBlastRadius:   maxZone,
		QuorumMajority:              bounds.quorum,
		QuorumSafeUnderRegionLoss:   quorumSafeRegion,
		QuorumSafeUnderZoneLoss:     quorumSafeZone,
	}, nil
}

// PlanFailureDomainPlacement deterministically assigns policy.ReplicaCount replicas across healthy,
// uncordoned nodes with sufficient CPU/RAM capacity, spreading round-robin across
// Region -> Zone -> Rack -> least-loaded NodeID and verifying quorum survivability.
func PlanFailureDomainPlacement(nodes []FailureDomainNode, policy PlacementPolicy) (*PlacementPlan, error) {
	bounds, err := validateAndCompilePlacementBounds(policy)
	if err != nil {
		return nil, err
	}
	prepared, idxByID, err := prepareCandidateNodes(nodes)
	if err != nil {
		return nil, err
	}

	st := newPlacementWorkingState(len(prepared))
	assignments := make([]ReplicaAssignment, 0, bounds.replicaCount)

	for r := 0; r < bounds.replicaCount; r++ {
		rem := bounds.replicaCount - r
		candIdx, diag := selectNextBestCandidate(prepared, st, policy, bounds, rem)
		if candIdx < 0 {
			return nil, fmt.Errorf("%w: placed %d of %d replicas: %s",
				ErrUnsatisfiablePlacement, r, bounds.replicaCount, diag)
		}
		chosen := prepared[candIdx]
		st.record(chosen)
		assignments = append(assignments, ReplicaAssignment{
			ReplicaIndex: r,
			NodeID:       chosen.node.NodeID,
			Region:       chosen.node.Region,
			Zone:         chosen.node.Zone,
			Rack:         chosen.node.Rack,
		})
	}

	return buildAndVerifyPlacementPlan(assignments, prepared, idxByID, policy, bounds)
}

// RebalanceFailureDomainPlacement evicts replicas on missing, unhealthy, cordoned, or overloaded
// nodes and repairs failure-domain anti-affinity skew while preserving stable healthy placements
// to minimize ReplicaMigration moves.
func RebalanceFailureDomainPlacement(
	current []ReplicaAssignment,
	nodes []FailureDomainNode,
	policy PlacementPolicy,
) (*PlacementRebalancePlan, error) {
	bounds, err := validateAndCompilePlacementBounds(policy)
	if err != nil {
		return nil, err
	}
	prepared, idxByID, err := prepareCandidateNodes(nodes)
	if err != nil {
		return nil, err
	}

	// Verify overall policy satisfiability and determine optimal blast-radius ceilings.
	idealPlan, err := PlanFailureDomainPlacement(nodes, policy)
	if err != nil {
		return nil, err
	}
	idealMaxRegion := idealPlan.MaxRegionFailureBlastRadius
	idealMaxZone := idealPlan.MaxZoneFailureBlastRadius

	type indexedSlot struct {
		orig         ReplicaAssignment
		hasOrig      bool
		retained     bool
		evictReason  string
		preparedNode int
	}

	slots := make([]indexedSlot, bounds.replicaCount)
	usedSlot := make([]bool, bounds.replicaCount)
	var extraCurrent []ReplicaAssignment

	for _, c := range current {
		c.NodeID = strings.TrimSpace(c.NodeID)
		if c.ReplicaIndex >= 0 && c.ReplicaIndex < bounds.replicaCount && !usedSlot[c.ReplicaIndex] {
			usedSlot[c.ReplicaIndex] = true
			slots[c.ReplicaIndex] = indexedSlot{orig: c, hasOrig: true}
		} else {
			extraCurrent = append(extraCurrent, c)
		}
	}
	for _, c := range extraCurrent {
		for sIdx := 0; sIdx < bounds.replicaCount; sIdx++ {
			if !usedSlot[sIdx] {
				usedSlot[sIdx] = true
				c.ReplicaIndex = sIdx
				slots[sIdx] = indexedSlot{orig: c, hasOrig: true}
				break
			}
		}
	}

	st := newPlacementWorkingState(len(prepared))

	// Phase 1: Retain healthy, uncordoned, capacity-valid placements obeying hard policy bounds.
	for i := 0; i < bounds.replicaCount; i++ {
		if !slots[i].hasOrig {
			slots[i].evictReason = "new_replica"
			continue
		}
		pIdx, exists := idxByID[slots[i].orig.NodeID]
		if !exists {
			slots[i].evictReason = "node_missing"
			continue
		}
		pn := prepared[pIdx]
		if ok, reason := nodeBaseSchedulable(pn.node); !ok {
			slots[i].evictReason = reason
			continue
		}
		curOnNode := st.nodeCount[pn.node.NodeID]
		if !nodeHasCapacityFor(pn.node, curOnNode+1, bounds) {
			slots[i].evictReason = "insufficient_capacity"
			continue
		}
		if curOnNode >= bounds.maxPerNode {
			slots[i].evictReason = "node_cap_exceeded"
			continue
		}
		if policy.RequireRackSpread && st.rackCount[pn.rackKey] >= 1 {
			slots[i].evictReason = "rack_spread_violation"
			continue
		}
		if st.zoneCount[pn.zoneKey] >= bounds.maxPerZone {
			slots[i].evictReason = "zone_cap_exceeded"
			continue
		}
		if st.regionCount[pn.node.Region] >= bounds.maxPerRegion {
			slots[i].evictReason = "region_cap_exceeded"
			continue
		}

		st.record(pn)
		slots[i].retained = true
		slots[i].preparedNode = pIdx
	}

	evictWorstRetainedWhere := func(reason string, pred func(pn preparedNode) bool) bool {
		victimSlot := -1
		var victimLoad float64
		var victimRaw int
		for i := bounds.replicaCount - 1; i >= 0; i-- {
			if !slots[i].retained {
				continue
			}
			pn := prepared[slots[i].preparedNode]
			if !pred(pn) {
				continue
			}
			load, raw := nodeUtilizationScore(pn.node, st.nodeCount[pn.node.NodeID], bounds)
			if victimSlot < 0 || load > victimLoad || (load == victimLoad && raw > victimRaw) {
				victimSlot = i
				victimLoad = load
				victimRaw = raw
			}
		}
		if victimSlot < 0 {
			return false
		}
		st.unrecord(prepared[slots[victimSlot].preparedNode])
		slots[victimSlot].retained = false
		slots[victimSlot].evictReason = reason
		return true
	}

	// Phase 2: Repair region/zone anti-affinity skew relative to achievable blast-radius bounds
	// and ensure enough open slots exist to satisfy MinDistinctRegions and MinDistinctZones.
	for {
		skewed := false
		for reg, cnt := range st.regionCount {
			if cnt > idealMaxRegion {
				targetReg := reg
				if evictWorstRetainedWhere("anti_affinity_skew", func(pn preparedNode) bool {
					return pn.node.Region == targetReg
				}) {
					skewed = true
					break
				}
			}
		}
		if !skewed {
			break
		}
	}
	for {
		skewed := false
		for zk, cnt := range st.zoneCount {
			if cnt > idealMaxZone {
				targetZK := zk
				if evictWorstRetainedWhere("anti_affinity_skew", func(pn preparedNode) bool {
					return pn.zoneKey == targetZK
				}) {
					skewed = true
					break
				}
			}
		}
		if !skewed {
			break
		}
	}

	retainedCount := func() int {
		c := 0
		for i := range slots {
			if slots[i].retained {
				c++
			}
		}
		return c
	}

	for policy.MinDistinctRegions > len(st.regionCount) &&
		(bounds.replicaCount-retainedCount()) < (policy.MinDistinctRegions-len(st.regionCount)) {
		if !evictWorstRetainedWhere("anti_affinity_region_spread", func(pn preparedNode) bool {
			return st.regionCount[pn.node.Region] > 1
		}) {
			break
		}
	}
	for policy.MinDistinctZones > len(st.zoneCount) &&
		(bounds.replicaCount-retainedCount()) < (policy.MinDistinctZones-len(st.zoneCount)) {
		if !evictWorstRetainedWhere("anti_affinity_zone_spread", func(pn preparedNode) bool {
			return st.zoneCount[pn.zoneKey] > 1
		}) {
			break
		}
	}

	// Phase 3: Fill open/evicted replica slots greedily; if heterogeneous node capacities ever block
	// completion from the retained subset, relax one retained replica at a time (guaranteed to terminate
	// because idealPlan succeeded from 0 retained).
	var finalAssignments []ReplicaAssignment
	var finalPlan *PlacementPlan

	for {
		trialState := newPlacementWorkingState(len(prepared))
		trialAssignments := make([]ReplicaAssignment, 0, bounds.replicaCount)
		var openIndices []int

		for i := 0; i < bounds.replicaCount; i++ {
			if slots[i].retained {
				pn := prepared[slots[i].preparedNode]
				trialState.record(pn)
				trialAssignments = append(trialAssignments, ReplicaAssignment{
					ReplicaIndex: i,
					NodeID:       pn.node.NodeID,
					Region:       pn.node.Region,
					Zone:         pn.node.Zone,
					Rack:         pn.node.Rack,
				})
			} else {
				openIndices = append(openIndices, i)
			}
		}

		failedOpen := false
		for pos, repIdx := range openIndices {
			rem := len(openIndices) - pos
			candIdx, _ := selectNextBestCandidate(prepared, trialState, policy, bounds, rem)
			if candIdx < 0 {
				failedOpen = true
				break
			}
			chosen := prepared[candIdx]
			trialState.record(chosen)
			trialAssignments = append(trialAssignments, ReplicaAssignment{
				ReplicaIndex: repIdx,
				NodeID:       chosen.node.NodeID,
				Region:       chosen.node.Region,
				Zone:         chosen.node.Zone,
				Rack:         chosen.node.Rack,
			})
		}

		if !failedOpen {
			plan, pErr := buildAndVerifyPlacementPlan(trialAssignments, prepared, idxByID, policy, bounds)
			if pErr == nil {
				finalAssignments = plan.Assignments
				finalPlan = plan
				break
			}
		}

		if !evictWorstRetainedWhere("rebalance_capacity_relaxation", func(preparedNode) bool { return true }) {
			// Fallback to idealPlan directly.
			finalPlan = idealPlan
			finalAssignments = idealPlan.Assignments
			break
		}
	}

	var moves []ReplicaMigration
	preserved := 0
	evicted := 0
	for i := 0; i < bounds.replicaCount; i++ {
		assigned := finalAssignments[i]
		if slots[i].hasOrig && slots[i].orig.NodeID == assigned.NodeID {
			preserved++
			continue
		}
		if slots[i].hasOrig {
			evicted++
			reason := slots[i].evictReason
			if reason == "" {
				reason = "rebalanced"
			}
			moves = append(moves, ReplicaMigration{
				ReplicaIndex: i,
				FromNodeID:   slots[i].orig.NodeID,
				FromRegion:   slots[i].orig.Region,
				FromZone:     slots[i].orig.Zone,
				ToNodeID:     assigned.NodeID,
				ToRegion:     assigned.Region,
				ToZone:       assigned.Zone,
				Reason:       reason,
			})
		} else {
			moves = append(moves, ReplicaMigration{
				ReplicaIndex: i,
				ToNodeID:     assigned.NodeID,
				ToRegion:     assigned.Region,
				ToZone:       assigned.Zone,
				Reason:       "new_replica",
			})
		}
	}

	return &PlacementRebalancePlan{
		Plan:           finalPlan,
		Assignments:    finalAssignments,
		Moves:          moves,
		PreservedCount: preserved,
		EvictedCount:   evicted,
	}, nil
}

// =============================================================================
// 2. Monotonic Epoch Fencing-Token Lease Coordinator & FencedResourceGuard
// =============================================================================

// SignedFencingLease carries a monotonically increasing FencingToken signed with Ed25519
// over canonical (resourceID || holderID || fencingToken || expiresAtUnixNano).
type SignedFencingLease struct {
	ResourceID        string    `json:"resource_id"`
	HolderID          string    `json:"holder_id"`
	FencingToken      uint64    `json:"fencing_token"`
	IssuedAt          time.Time `json:"issued_at"`
	ExpiresAt         time.Time `json:"expires_at"`
	ExpiresAtUnixNano int64     `json:"expires_at_unix_nano"`
	PublicKeyHex      string    `json:"public_key_hex"`
	Signature         []byte    `json:"signature"`
	SignatureHex      string    `json:"signature_hex"`
}

func cloneSignedFencingLease(l SignedFencingLease) SignedFencingLease {
	if len(l.Signature) > 0 {
		l.Signature = append([]byte(nil), l.Signature...)
	}
	return l
}

// appendCanonicalFencingMessage encodes ("rawgo-fencing-lease-v1\x00" || len32(resourceID) ||
// resourceID || len32(holderID) || holderID || uint64be(fencingToken) || uint64be(expiresAtUnixNano))
// into dst without heap allocations when dst has sufficient capacity.
func appendCanonicalFencingMessage(dst []byte, resourceID, holderID string, fencingToken uint64, expiresAtUnixNano int64) []byte {
	var u32 [4]byte
	var u64 [8]byte

	dst = append(dst, fencingDomainPrefix...)

	binary.BigEndian.PutUint32(u32[:], uint32(len(resourceID)))
	dst = append(dst, u32[:]...)
	dst = append(dst, resourceID...)

	binary.BigEndian.PutUint32(u32[:], uint32(len(holderID)))
	dst = append(dst, u32[:]...)
	dst = append(dst, holderID...)

	binary.BigEndian.PutUint64(u64[:], fencingToken)
	dst = append(dst, u64[:]...)

	binary.BigEndian.PutUint64(u64[:], uint64(expiresAtUnixNano))
	dst = append(dst, u64[:]...)
	return dst
}

type activeFencingLeaseRecord struct {
	holderID      string
	fencingToken  uint64
	issuedAt      time.Time
	expiresAt     time.Time
	expiresAtNano int64
}

// FencingLeaseCoordinator issues Ed25519-signed, strictly monotonically increasing FencingTokens
// per resource to prevent split-brain mutations from partitioned or GC-paused zombie coordinators.
type FencingLeaseCoordinator struct {
	// Now is an injectable clock (defaults to time.Now) enabling deterministic zero-sleep testing.
	Now func() time.Time

	signingKey ed25519.PrivateKey
	pubKey     ed25519.PublicKey
	pubKeyHex  string
	defaultTTL time.Duration

	mu              sync.Mutex
	epochByResource map[string]uint64
	activeLeases    map[string]activeFencingLeaseRecord
}

// NewFencingLeaseCoordinator constructs a FencingLeaseCoordinator with zero background goroutines.
func NewFencingLeaseCoordinator(signingKey ed25519.PrivateKey, defaultTTL time.Duration) (*FencingLeaseCoordinator, error) {
	if len(signingKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: expected %d-byte Ed25519 private key, got %d",
			ErrInvalidFencingConfig, ed25519.PrivateKeySize, len(signingKey))
	}
	if defaultTTL < 0 {
		return nil, fmt.Errorf("%w: defaultTTL (%s) cannot be negative", ErrInvalidFencingConfig, defaultTTL)
	}
	if defaultTTL == 0 {
		defaultTTL = defaultFencingLeaseTTL
	}
	keyCopy := append(ed25519.PrivateKey(nil), signingKey...)
	pub := append(ed25519.PublicKey(nil), keyCopy.Public().(ed25519.PublicKey)...)
	return &FencingLeaseCoordinator{
		Now:             time.Now,
		signingKey:      keyCopy,
		pubKey:          pub,
		pubKeyHex:       hex.EncodeToString(pub),
		defaultTTL:      defaultTTL,
		epochByResource: make(map[string]uint64),
		activeLeases:    make(map[string]activeFencingLeaseRecord),
	}, nil
}

// PublicKey returns a copy of the coordinator's Ed25519 public verification key.
func (c *FencingLeaseCoordinator) PublicKey() ed25519.PublicKey {
	if c == nil {
		return nil
	}
	return append(ed25519.PublicKey(nil), c.pubKey...)
}

func (c *FencingLeaseCoordinator) nowUTC() time.Time {
	if c != nil && c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *FencingLeaseCoordinator) signLease(resourceID, holderID string, token uint64, issuedAt, expiresAt time.Time) *SignedFencingLease {
	expNano := expiresAt.UnixNano()
	expNorm := time.Unix(0, expNano).UTC()

	var stackBuf [256]byte
	msg := appendCanonicalFencingMessage(stackBuf[:0], resourceID, holderID, token, expNano)
	sig := ed25519.Sign(c.signingKey, msg)

	return &SignedFencingLease{
		ResourceID:        resourceID,
		HolderID:          holderID,
		FencingToken:      token,
		IssuedAt:          issuedAt,
		ExpiresAt:         expNorm,
		ExpiresAtUnixNano: expNano,
		PublicKeyHex:      c.pubKeyHex,
		Signature:         sig,
		SignatureHex:      hex.EncodeToString(sig),
	}
}

// AcquireLease grants a lease on resourceID to holderID with a strictly monotonically increasing
// FencingToken (1, 2, 3, ...), rejecting competing holders with ErrLeaseHeldByAnother while an
// existing lease remains unexpired.
func (c *FencingLeaseCoordinator) AcquireLease(resourceID, holderID string, ttl time.Duration) (*SignedFencingLease, error) {
	if c == nil {
		return nil, ErrInvalidFencingConfig
	}
	resourceID = strings.TrimSpace(resourceID)
	holderID = strings.TrimSpace(holderID)
	if resourceID == "" || holderID == "" {
		return nil, fmt.Errorf("%w: resourceID and holderID are required", ErrInvalidFencingConfig)
	}
	if ttl < 0 {
		return nil, fmt.Errorf("%w: ttl (%s) cannot be negative", ErrInvalidFencingConfig, ttl)
	}
	if ttl == 0 {
		ttl = c.defaultTTL
	}

	now := c.nowUTC()
	nowNano := now.UnixNano()

	c.mu.Lock()
	if cur, exists := c.activeLeases[resourceID]; exists {
		if nowNano <= cur.expiresAtNano && cur.holderID != holderID {
			c.mu.Unlock()
			return nil, fmt.Errorf("%w: resource %q held by %q (token=%d) until %s",
				ErrLeaseHeldByAnother, resourceID, cur.holderID, cur.fencingToken, cur.expiresAt.Format(time.RFC3339Nano))
		}
	}

	nextToken := c.epochByResource[resourceID] + 1
	c.epochByResource[resourceID] = nextToken

	exp := now.Add(ttl)
	expNano := exp.UnixNano()
	c.activeLeases[resourceID] = activeFencingLeaseRecord{
		holderID:      holderID,
		fencingToken:  nextToken,
		issuedAt:      now,
		expiresAt:     time.Unix(0, expNano).UTC(),
		expiresAtNano: expNano,
	}
	c.mu.Unlock()

	return c.signLease(resourceID, holderID, nextToken, now, exp), nil
}

// RenewLease extends the expiration deadline of an active unexpired lease held by holderID
// at fencingToken, re-signing the updated ExpiresAt under the same FencingToken.
func (c *FencingLeaseCoordinator) RenewLease(resourceID, holderID string, fencingToken uint64, ttl time.Duration) (*SignedFencingLease, error) {
	if c == nil {
		return nil, ErrInvalidFencingConfig
	}
	resourceID = strings.TrimSpace(resourceID)
	holderID = strings.TrimSpace(holderID)
	if resourceID == "" || holderID == "" || fencingToken == 0 {
		return nil, fmt.Errorf("%w: resourceID, holderID, and non-zero fencingToken are required", ErrInvalidFencingConfig)
	}
	if ttl < 0 {
		return nil, fmt.Errorf("%w: ttl (%s) cannot be negative", ErrInvalidFencingConfig, ttl)
	}
	if ttl == 0 {
		ttl = c.defaultTTL
	}

	now := c.nowUTC()
	nowNano := now.UnixNano()

	c.mu.Lock()
	curEpoch := c.epochByResource[resourceID]
	cur, exists := c.activeLeases[resourceID]
	if !exists {
		c.mu.Unlock()
		if fencingToken < curEpoch {
			return nil, fmt.Errorf("%w: token %d < current epoch %d", ErrStaleFencingToken, fencingToken, curEpoch)
		}
		return nil, ErrLeaseNotHeld
	}
	if fencingToken < cur.fencingToken || fencingToken < curEpoch {
		c.mu.Unlock()
		return nil, fmt.Errorf("%w: token %d superseded by epoch %d", ErrStaleFencingToken, fencingToken, curEpoch)
	}
	if cur.holderID != holderID {
		c.mu.Unlock()
		if nowNano <= cur.expiresAtNano {
			return nil, fmt.Errorf("%w: resource %q held by %q", ErrLeaseHeldByAnother, resourceID, cur.holderID)
		}
		return nil, ErrLeaseNotHeld
	}
	if cur.fencingToken != fencingToken {
		c.mu.Unlock()
		return nil, ErrLeaseNotHeld
	}
	if nowNano > cur.expiresAtNano {
		delete(c.activeLeases, resourceID)
		c.mu.Unlock()
		return nil, ErrFencingLeaseExpired
	}

	exp := now.Add(ttl)
	expNano := exp.UnixNano()
	cur.expiresAt = time.Unix(0, expNano).UTC()
	cur.expiresAtNano = expNano
	c.activeLeases[resourceID] = cur
	c.mu.Unlock()

	return c.signLease(resourceID, holderID, fencingToken, now, exp), nil
}

// ReleaseLease voluntarily releases an active lease held by holderID at fencingToken while
// permanently retaining the resource's monotonic epoch counter so future acquisitions increment.
func (c *FencingLeaseCoordinator) ReleaseLease(resourceID, holderID string, fencingToken uint64) error {
	if c == nil {
		return ErrInvalidFencingConfig
	}
	resourceID = strings.TrimSpace(resourceID)
	holderID = strings.TrimSpace(holderID)
	if resourceID == "" || holderID == "" || fencingToken == 0 {
		return ErrInvalidFencingConfig
	}

	nowNano := c.nowUTC().UnixNano()

	c.mu.Lock()
	defer c.mu.Unlock()

	curEpoch := c.epochByResource[resourceID]
	cur, exists := c.activeLeases[resourceID]
	if !exists {
		if fencingToken < curEpoch {
			return ErrStaleFencingToken
		}
		return ErrLeaseNotHeld
	}
	if fencingToken < cur.fencingToken || fencingToken < curEpoch {
		return ErrStaleFencingToken
	}
	if cur.holderID != holderID {
		if nowNano <= cur.expiresAtNano {
			return ErrLeaseHeldByAnother
		}
		return ErrLeaseNotHeld
	}
	if cur.fencingToken != fencingToken {
		return ErrLeaseNotHeld
	}
	delete(c.activeLeases, resourceID)
	return nil
}

// ForcePreemptExpiredOrRevoke reaps an expired lease on resourceID or (when forceRevokeUnexpired
// is true) forcibly revokes an unexpired lease so a successor coordinator can immediately acquire
// the next strictly higher FencingToken epoch.
func (c *FencingLeaseCoordinator) ForcePreemptExpiredOrRevoke(resourceID string, forceRevokeUnexpired bool) (bool, error) {
	if c == nil {
		return false, ErrInvalidFencingConfig
	}
	resourceID = strings.TrimSpace(resourceID)
	if resourceID == "" {
		return false, ErrInvalidFencingConfig
	}
	nowNano := c.nowUTC().UnixNano()

	c.mu.Lock()
	defer c.mu.Unlock()

	cur, exists := c.activeLeases[resourceID]
	if !exists {
		return false, nil
	}
	if nowNano <= cur.expiresAtNano && !forceRevokeUnexpired {
		return false, fmt.Errorf("%w: resource %q lease (token=%d) has not expired",
			ErrLeaseHeldByAnother, resourceID, cur.fencingToken)
	}
	delete(c.activeLeases, resourceID)
	return true, nil
}

// CurrentEpoch returns the highest FencingToken ever issued for resourceID (0 if never acquired).
func (c *FencingLeaseCoordinator) CurrentEpoch(resourceID string) uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epochByResource[strings.TrimSpace(resourceID)]
}

// FencedResourceGuard is a storage / shard target side fencing-token verifier that enforces
// Ed25519 lease authenticity, TTL freshness, and monotonic high-water token advancement.
type FencedResourceGuard struct {
	// Now is an optional clock used when callers pass a zero time.Time or via QuorumRolloutCoordinator.
	Now func() time.Time

	trustedPub      ed25519.PublicKey
	mu              sync.Mutex
	highWaterTokens map[string]uint64
}

// FencedTargetGuard is an alias for FencedResourceGuard.
type FencedTargetGuard = FencedResourceGuard

// NewFencedResourceGuard constructs a FencedResourceGuard trusting trustedPub.
func NewFencedResourceGuard(trustedPub ed25519.PublicKey) *FencedResourceGuard {
	var pubCopy ed25519.PublicKey
	if len(trustedPub) == ed25519.PublicKeySize {
		pubCopy = append(ed25519.PublicKey(nil), trustedPub...)
	}
	return &FencedResourceGuard{
		Now:             time.Now,
		trustedPub:      pubCopy,
		highWaterTokens: make(map[string]uint64),
	}
}

// NewFencedTargetGuard constructs a FencedTargetGuard trusting trustedPub.
func NewFencedTargetGuard(trustedPub ed25519.PublicKey) *FencedTargetGuard {
	return NewFencedResourceGuard(trustedPub)
}

func (g *FencedResourceGuard) nowUTC() time.Time {
	if g != nil && g.Now != nil {
		return g.Now().UTC()
	}
	return time.Now().UTC()
}

// HighWaterToken returns the highest validated FencingToken observed for resourceID.
func (g *FencedResourceGuard) HighWaterToken(resourceID string) uint64 {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.highWaterTokens[strings.TrimSpace(resourceID)]
}

// ValidateAndAdvance verifies lease's Ed25519 signature (ErrInvalidFencingSignature), enforces
// lease.FencingToken >= highWaterToken[resourceID] (ErrStaleFencingToken, even if lease.ExpiresAt
// has not yet elapsed!), verifies now <= lease.ExpiresAt (ErrFencingLeaseExpired), and advances
// highWaterToken[resourceID] atomically when a newer token arrives.
func (g *FencedResourceGuard) ValidateAndAdvance(lease SignedFencingLease, now time.Time) error {
	if g == nil || len(g.trustedPub) != ed25519.PublicKeySize {
		return ErrInvalidFencingSignature
	}
	resID := strings.TrimSpace(lease.ResourceID)
	holderID := strings.TrimSpace(lease.HolderID)
	if resID == "" || holderID == "" || lease.FencingToken == 0 {
		return ErrInvalidFencingSignature
	}

	expNano := lease.ExpiresAtUnixNano
	if !lease.ExpiresAt.IsZero() {
		tsNano := lease.ExpiresAt.UnixNano()
		if expNano == 0 {
			expNano = tsNano
		} else if expNano != tsNano {
			return ErrInvalidFencingSignature
		}
	}
	if expNano <= 0 {
		return ErrInvalidFencingSignature
	}

	var sig []byte
	var sigBuf [ed25519.SignatureSize]byte
	if len(lease.Signature) == ed25519.SignatureSize {
		sig = lease.Signature
	} else if len(lease.SignatureHex) == ed25519.SignatureSize*2 {
		n, err := hex.Decode(sigBuf[:], []byte(lease.SignatureHex))
		if err != nil || n != ed25519.SignatureSize {
			return ErrInvalidFencingSignature
		}
		sig = sigBuf[:]
	} else {
		return ErrInvalidFencingSignature
	}

	var stackBuf [256]byte
	msg := appendCanonicalFencingMessage(stackBuf[:0], resID, holderID, lease.FencingToken, expNano)
	if !ed25519.Verify(g.trustedPub, msg, sig) {
		return ErrInvalidFencingSignature
	}

	if now.IsZero() {
		now = g.nowUTC()
	}
	nowNano := now.UnixNano()

	g.mu.Lock()
	highWater := g.highWaterTokens[resID]
	if lease.FencingToken < highWater {
		g.mu.Unlock()
		return fmt.Errorf("%w: resource %q token %d < high-water %d",
			ErrStaleFencingToken, resID, lease.FencingToken, highWater)
	}
	if nowNano > expNano {
		g.mu.Unlock()
		return fmt.Errorf("%w: resource %q token %d expired at %d (now %d)",
			ErrFencingLeaseExpired, resID, lease.FencingToken, expNano, nowNano)
	}
	if lease.FencingToken > highWater {
		g.highWaterTokens[resID] = lease.FencingToken
	}
	g.mu.Unlock()
	return nil
}
