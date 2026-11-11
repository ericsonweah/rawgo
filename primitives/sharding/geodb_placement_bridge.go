package sharding

import (
	"errors"
	"strings"
	"sync"
)

// ErrSovereignZoneEmpty indicates no physical shard nodes are registered in the required sovereignty zone.
var ErrSovereignZoneEmpty = errors.New("sharding: no nodes registered in required sovereignty zone")

// SovereignRingRouter isolates consistent-hash rings and Rendezvous replica placement by data-sovereignty zone.
type SovereignRingRouter struct {
	mu       sync.RWMutex
	replicas int
	rings    map[string]*ConsistentRing
	nodes    map[string][]string
}

// NewSovereignRingRouter creates a multi-zone shard placement router.
func NewSovereignRingRouter(vnodesPerNode int) *SovereignRingRouter {
	if vnodesPerNode <= 0 {
		vnodesPerNode = 64
	}
	return &SovereignRingRouter{
		replicas: vnodesPerNode,
		rings:    make(map[string]*ConsistentRing),
		nodes:    make(map[string][]string),
	}
}

// RegisterZoneNode registers a shard node strictly within a sovereignty zone (e.g. "EU-ONLY", "US-ONLY").
func (s *SovereignRingRouter) RegisterZoneNode(zone, nodeID string) {
	z := strings.ToUpper(strings.TrimSpace(zone))
	n := strings.TrimSpace(nodeID)
	if z == "" || n == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ring, ok := s.rings[z]
	if !ok {
		ring = NewConsistentRing(s.replicas)
		s.rings[z] = ring
	}
	ring.AddNode(n)
	for _, existing := range s.nodes[z] {
		if existing == n {
			return
		}
	}
	s.nodes[z] = append(s.nodes[z], n)
}

// LocateSovereignShard locates the primary shard node and up to replicaCount distinct replica nodes strictly inside zone.
func (s *SovereignRingRouter) LocateSovereignShard(zone, partitionKey string, replicaCount int) (primary string, replicas []string, err error) {
	z := strings.ToUpper(strings.TrimSpace(zone))
	s.mu.RLock()
	defer s.mu.RUnlock()

	ring, ok := s.rings[z]
	zoneNodes := s.nodes[z]
	if !ok || len(zoneNodes) == 0 {
		return "", nil, ErrSovereignZoneEmpty
	}
	primary = ring.Locate(partitionKey)
	if replicaCount <= 0 {
		return primary, nil, nil
	}
	ranked := RendezvousTopK(partitionKey, zoneNodes, replicaCount+1)
	for _, cand := range ranked {
		if cand != primary && len(replicas) < replicaCount {
			replicas = append(replicas, cand)
		}
	}
	return primary, replicas, nil
}
