package geodb

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// NodeRole identifies whether a regional database instance is a writable PRIMARY or read-only REPLICA.
type NodeRole string

const (
	RolePrimary NodeRole = "PRIMARY"
	RoleReplica NodeRole = "REPLICA"
)

// RegionNode describes a geo-distributed database instance and its replication/latency state.
type RegionNode struct {
	NodeID     string          `json:"node_id"`
	Region     string          `json:"region"` // e.g., "eu-central-1", "us-east-1"
	Zone       SovereigntyZone `json:"zone"`   // e.g., ZoneEUOnly, ZoneUSOnly
	Role       NodeRole        `json:"role"`
	Healthy    bool            `json:"healthy"`
	LatencyMs  float64         `json:"latency_ms"`
	AppliedLSN uint64          `json:"applied_lsn"`
	AppliedHLC HLCTimestamp    `json:"applied_hlc"`
}

// TableResidencyPolicy pins a table or collection to a mandatory data-sovereignty zone.
type TableResidencyPolicy struct {
	Table                      string          `json:"table"`
	RequiredZone               SovereigntyZone `json:"required_zone"`
	AllowCrossZoneReadReplicas bool            `json:"allow_cross_zone_read_replicas"`
}

// QueryIntent represents an incoming SQL or document query to be compiled and routed.
type QueryIntent struct {
	SQL          string          `json:"sql"`
	Table        string          `json:"table"`
	PartitionKey string          `json:"partition_key,omitempty"`
	RequiredZone SovereigntyZone `json:"required_zone,omitempty"`
	CallerRegion string          `json:"caller_region,omitempty"`
	CausalToken  string          `json:"causal_token,omitempty"`
	ForcePrimary bool            `json:"force_primary,omitempty"`
}

// CompiledRoutePlan is the output of query residency compilation and causal replica selection.
type CompiledRoutePlan struct {
	IsWrite                     bool            `json:"is_write"`
	Table                       string          `json:"table"`
	EnforcedZone                SovereigntyZone `json:"enforced_zone"`
	SelectedNode                RegionNode      `json:"selected_node"`
	CandidateReplicasConsidered int             `json:"candidate_replicas_considered"`
	FencedStaleReplicas         int             `json:"fenced_stale_replicas"`
	UsedCausalFallbackToPrimary bool            `json:"used_causal_fallback_to_primary"`
	CompiledSQL                 string          `json:"compiled_sql"`
	IssuedCausalToken           string          `json:"issued_causal_token,omitempty"`
}

// GeoRouter enforces data-residency pinning at query compilation time, performs latency-aware
// read/write splitting, and guarantees Read-Your-Own-Writes via LSN/HLC causal token fencing.
type GeoRouter struct {
	mu       sync.RWMutex
	nodes    map[string]RegionNode
	policies map[string]TableResidencyPolicy
	clock    *HLCClock
}

// NewGeoRouter creates a new multi-region GeoRouter.
func NewGeoRouter(coordinatorID string) *GeoRouter {
	if strings.TrimSpace(coordinatorID) == "" {
		coordinatorID = "geodb-coord-1"
	}
	return &GeoRouter{
		nodes:    make(map[string]RegionNode),
		policies: make(map[string]TableResidencyPolicy),
		clock:    NewHLCClock(coordinatorID),
	}
}

// RegisterNode adds or updates a regional primary or replica node in the topology.
func (r *GeoRouter) RegisterNode(node RegionNode) {
	r.mu.Lock()
	r.nodes[strings.TrimSpace(node.NodeID)] = node
	r.mu.Unlock()
}

// UpdateNodeState updates the health, EWMA latency, and replication LSN/HLC watermark of nodeID.
func (r *GeoRouter) UpdateNodeState(nodeID string, healthy bool, latencyMs float64, appliedLSN uint64, appliedHLC HLCTimestamp) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.nodes[strings.TrimSpace(nodeID)]
	if !ok {
		return false
	}
	n.Healthy = healthy
	n.LatencyMs = latencyMs
	n.AppliedLSN = appliedLSN
	n.AppliedHLC = appliedHLC
	r.nodes[strings.TrimSpace(nodeID)] = n
	return true
}

// SetTablePolicy configures the sovereignty zone residency policy for table.
func (r *GeoRouter) SetTablePolicy(policy TableResidencyPolicy) {
	r.mu.Lock()
	r.policies[strings.ToLower(strings.TrimSpace(policy.Table))] = policy
	r.mu.Unlock()
}

func isWriteSQL(sqlText string) bool {
	upper := strings.ToUpper(strings.TrimSpace(sqlText))
	for _, prefix := range []string{"INSERT", "UPDATE", "DELETE", "UPSERT", "CREATE", "ALTER", "DROP", "TRUNCATE", "REPLACE"} {
		if strings.HasPrefix(upper, prefix+" ") || upper == prefix {
			return true
		}
	}
	return false
}

// CompileAndRoute validates data-residency constraints, parses any causal consistency token,
// selects the optimal primary or caught-up read replica, and returns a CompiledRoutePlan.
func (r *GeoRouter) CompileAndRoute(intent QueryIntent) (CompiledRoutePlan, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	tableKey := strings.ToLower(strings.TrimSpace(intent.Table))
	pol, hasPolicy := r.policies[tableKey]

	// 1. Determine Enforced Sovereignty Zone and check for cross-zone residency conflict
	enforcedZone := intent.RequiredZone
	if hasPolicy && pol.RequiredZone != "" && pol.RequiredZone != ZoneGlobal {
		if enforcedZone != "" && enforcedZone != ZoneGlobal && enforcedZone != pol.RequiredZone {
			return CompiledRoutePlan{}, fmt.Errorf("%w: table %q requires %s residency, but query requested %s",
				ErrDataSovereigntyViolation, intent.Table, pol.RequiredZone, enforcedZone)
		}
		enforcedZone = pol.RequiredZone
	}
	if enforcedZone == "" {
		enforcedZone = ZoneGlobal
	}

	// 2. Parse optional CausalToken and verify token zone compatibility
	var hasCausal bool
	var causalTok CausalToken
	if strings.TrimSpace(intent.CausalToken) != "" {
		tok, err := ParseCausalToken(intent.CausalToken)
		if err != nil {
			return CompiledRoutePlan{}, err
		}
		if enforcedZone != ZoneGlobal && tok.Zone != "" && tok.Zone != ZoneGlobal && tok.Zone != enforcedZone {
			return CompiledRoutePlan{}, fmt.Errorf("%w: causal token zone %s conflicts with table residency %s",
				ErrDataSovereigntyViolation, tok.Zone, enforcedZone)
		}
		hasCausal = true
		causalTok = tok
	}

	isWrite := isWriteSQL(intent.SQL) || intent.ForcePrimary

	// 3. Collect healthy nodes in the allowed sovereignty zone
	var primaries []RegionNode
	var replicas []RegionNode
	for _, n := range r.nodes {
		if !n.Healthy {
			continue
		}
		zoneMatches := enforcedZone == ZoneGlobal || n.Zone == enforcedZone
		if !zoneMatches {
			// Check if read query can use cross-zone read replica
			if !isWrite && hasPolicy && pol.AllowCrossZoneReadReplicas {
				zoneMatches = true
			}
		}
		if !zoneMatches {
			continue
		}
		if n.Role == RolePrimary {
			primaries = append(primaries, n)
		} else {
			replicas = append(replicas, n)
		}
	}

	sortNodesByLatency := func(list []RegionNode) {
		sort.Slice(list, func(i, j int) bool {
			// Prefer exact caller region match if latencies are within 1ms, else lowest LatencyMs
			if list[i].LatencyMs != list[j].LatencyMs {
				return list[i].LatencyMs < list[j].LatencyMs
			}
			return list[i].NodeID < list[j].NodeID
		})
	}
	sortNodesByLatency(primaries)
	sortNodesByLatency(replicas)

	if isWrite {
		if len(primaries) == 0 {
			return CompiledRoutePlan{}, fmt.Errorf("%w: no writable primary in zone %s", ErrDataSovereigntyViolation, enforcedZone)
		}
		selected := primaries[0]
		compiled := fmt.Sprintf("/* rawgo_geodb: role=PRIMARY zone=%s node=%s region=%s */ %s",
			enforcedZone, selected.NodeID, selected.Region, strings.TrimSpace(intent.SQL))
		return CompiledRoutePlan{
			IsWrite:      true,
			Table:        intent.Table,
			EnforcedZone: enforcedZone,
			SelectedNode: selected,
			CompiledSQL:  compiled,
		}, nil
	}

	// 4. Read path: evaluate replicas in latency order and fence any replica lagging behind causalTok
	fencedCount := 0
	for _, rep := range replicas {
		if hasCausal && !SatisfiesCausalToken(rep.AppliedLSN, rep.AppliedHLC, causalTok) {
			fencedCount++
			continue
		}
		compiled := fmt.Sprintf("/* rawgo_geodb: role=REPLICA zone=%s node=%s region=%s lsn=%d */ %s",
			enforcedZone, rep.NodeID, rep.Region, rep.AppliedLSN, strings.TrimSpace(intent.SQL))
		return CompiledRoutePlan{
			IsWrite:                     false,
			Table:                       intent.Table,
			EnforcedZone:                enforcedZone,
			SelectedNode:                rep,
			CandidateReplicasConsidered: len(replicas),
			FencedStaleReplicas:         fencedCount,
			UsedCausalFallbackToPrimary: false,
			CompiledSQL:                 compiled,
		}, nil
	}

	// 5. Fallback to caught-up Primary in the sovereign zone if all replicas were fenced or none exist
	for _, prim := range primaries {
		if hasCausal && !SatisfiesCausalToken(prim.AppliedLSN, prim.AppliedHLC, causalTok) {
			fencedCount++
			continue
		}
		compiled := fmt.Sprintf("/* rawgo_geodb: role=PRIMARY_FALLBACK zone=%s node=%s region=%s lsn=%d */ %s",
			enforcedZone, prim.NodeID, prim.Region, prim.AppliedLSN, strings.TrimSpace(intent.SQL))
		return CompiledRoutePlan{
			IsWrite:                     false,
			Table:                       intent.Table,
			EnforcedZone:                enforcedZone,
			SelectedNode:                prim,
			CandidateReplicasConsidered: len(replicas),
			FencedStaleReplicas:         fencedCount,
			UsedCausalFallbackToPrimary: len(replicas) > 0 && fencedCount > 0,
			CompiledSQL:                 compiled,
		}, nil
	}

	return CompiledRoutePlan{}, ErrNoEligibleNode
}

// RecordWriteCommit advances the primary node's LSN/HLC watermark and issues a CausalToken for Read-Your-Own-Writes.
func (r *GeoRouter) RecordWriteCommit(nodeID, partitionKey string, newLSN uint64, physicalMs int64) (CausalToken, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.nodes[strings.TrimSpace(nodeID)]
	if !ok {
		return CausalToken{}, "", ErrNoEligibleNode
	}
	hlc := r.clock.Now(physicalMs)
	n.AppliedLSN = newLSN
	n.AppliedHLC = hlc
	r.nodes[strings.TrimSpace(nodeID)] = n

	tok := CausalToken{
		Zone:         n.Zone,
		PartitionKey: partitionKey,
		MinLSN:       newLSN,
		MinHLC:       hlc,
	}
	return tok, tok.Encode(), nil
}

// Nodes returns all registered RegionNodes sorted by NodeID.
func (r *GeoRouter) Nodes() []RegionNode {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]RegionNode, 0, len(r.nodes))
	for _, n := range r.nodes {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].NodeID < out[j].NodeID
	})
	return out
}
