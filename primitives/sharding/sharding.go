package sharding

import (
	"fmt"
	"math"
	"sort"
	"sync"
)

func hash64(s string) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 27
	h *= 0x94d049bb133111eb
	h ^= h >> 31
	return h
}

type vnode struct {
	hash uint64
	node string
}

// ConsistentRing implements a virtual-node consistent hashing ring with Bounded-Load support.
type ConsistentRing struct {
	mu       sync.RWMutex
	replicas int
	nodes    map[string]bool
	ring     []vnode
}

// NewConsistentRing creates a consistent hash ring with replicas virtual nodes per physical node.
func NewConsistentRing(replicas int) *ConsistentRing {
	if replicas <= 0 {
		replicas = 64
	}
	return &ConsistentRing{
		replicas: replicas,
		nodes:    make(map[string]bool),
	}
}

// AddNode inserts a physical node and its virtual nodes onto the ring.
func (r *ConsistentRing) AddNode(node string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.nodes[node] {
		return
	}
	r.nodes[node] = true
	for i := 0; i < r.replicas; i++ {
		h := hash64(fmt.Sprintf("%s#%d", node, i))
		r.ring = append(r.ring, vnode{hash: h, node: node})
	}
	sort.Slice(r.ring, func(i, j int) bool {
		if r.ring[i].hash != r.ring[j].hash {
			return r.ring[i].hash < r.ring[j].hash
		}
		return r.ring[i].node < r.ring[j].node
	})
}

// RemoveNode removes a physical node and all of its virtual nodes from the ring.
func (r *ConsistentRing) RemoveNode(node string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.nodes[node] {
		return
	}
	delete(r.nodes, node)
	filtered := r.ring[:0]
	for _, vn := range r.ring {
		if vn.node != node {
			filtered = append(filtered, vn)
		}
	}
	r.ring = filtered
}

// Locate returns the primary physical node responsible for key.
func (r *ConsistentRing) Locate(key string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.ring) == 0 {
		return ""
	}
	h := hash64(key)
	idx := sort.Search(len(r.ring), func(i int) bool { return r.ring[i].hash >= h })
	if idx == len(r.ring) {
		idx = 0
	}
	return r.ring[idx].node
}

// LocateBounded implements Consistent Hashing with Bounded Loads (Mirrokni et al.):
// walks clockwise from key's hash and selects the first node whose current load is < ceil((totalLoad+1)*(1+epsilon)/numNodes).
func (r *ConsistentRing) LocateBounded(key string, loads map[string]int, epsilon float64) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.ring) == 0 || len(r.nodes) == 0 {
		return ""
	}
	if epsilon <= 0 {
		epsilon = 0.25
	}
	totalLoad := 0
	for _, l := range loads {
		totalLoad += l
	}
	capLimit := int(math.Ceil(float64(totalLoad+1) * (1.0 + epsilon) / float64(len(r.nodes))))
	if capLimit < 1 {
		capLimit = 1
	}

	h := hash64(key)
	start := sort.Search(len(r.ring), func(i int) bool { return r.ring[i].hash >= h })
	if start == len(r.ring) {
		start = 0
	}
	for step := 0; step < len(r.ring); step++ {
		cand := r.ring[(start+step)%len(r.ring)].node
		if loads[cand] < capLimit {
			return cand
		}
	}
	return r.ring[start].node
}

// RendezvousTopK ranks nodes for key using Highest Random Weight (HRW / Rendezvous) hashing and returns the top K nodes.
func RendezvousTopK(key string, nodes []string, k int) []string {
	if len(nodes) == 0 || k <= 0 {
		return nil
	}
	type scored struct {
		node  string
		score uint64
	}
	list := make([]scored, len(nodes))
	for i, n := range nodes {
		list[i] = scored{
			node:  n,
			score: hash64(key + "|" + n),
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].node < list[j].node
	})
	if k > len(list) {
		k = len(list)
	}
	out := make([]string, k)
	for i := 0; i < k; i++ {
		out[i] = list[i].node
	}
	return out
}

// JumpConsistentHash implements Lamping & Veach's fast, minimal-memory Jump Consistent Hash in [0, numBuckets).
func JumpConsistentHash(key uint64, numBuckets int32) int32 {
	if numBuckets <= 1 {
		return 0
	}
	var b int64 = -1
	var j int64 = 0
	for j < int64(numBuckets) {
		b = j
		key = key*2862933555777941757 + 1
		j = int64(float64(b+1) * (float64(int64(1)<<31) / float64((key>>33)+1)))
	}
	return int32(b)
}

// PartitionMove describes a single partition ownership transfer during cluster topology changes.
type PartitionMove struct {
	Partition int    `json:"partition"`
	FromNode  string `json:"from_node"`
	ToNode    string `json:"to_node"`
}

// PlanRebalance computes the minimal partition migrations for numPartitions when transitioning from oldNodes to newNodes.
func PlanRebalance(numPartitions int, oldNodes, newNodes []string) []PartitionMove {
	var moves []PartitionMove
	for p := 0; p < numPartitions; p++ {
		pkey := fmt.Sprintf("part-%d", p)
		oldOwner := ""
		if top := RendezvousTopK(pkey, oldNodes, 1); len(top) > 0 {
			oldOwner = top[0]
		}
		newOwner := ""
		if top := RendezvousTopK(pkey, newNodes, 1); len(top) > 0 {
			newOwner = top[0]
		}
		if oldOwner != "" && newOwner != "" && oldOwner != newOwner {
			moves = append(moves, PartitionMove{
				Partition: p,
				FromNode:  oldOwner,
				ToNode:    newOwner,
			})
		}
	}
	return moves
}
