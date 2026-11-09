package discovery

import "sort"

// Origin: RawGo Discovery Rendezvous (HRW) Shard Selector (synchronized with primitives/sharding).
// Maintains standalone independence of primitives/discovery while allowing service discovery
// queries to deterministically route partition keys across healthy registered instances.

// SelectRendezvousInstances ranks candidate instance IDs for shardKey using Highest Random Weight (HRW)
// hashing and returns up to topK instance IDs.
func SelectRendezvousInstances(shardKey string, instanceIDs []string, topK int) []string {
	if len(instanceIDs) == 0 || topK <= 0 {
		return nil
	}
	type weighted struct {
		id    string
		score uint64
	}
	ranked := make([]weighted, len(instanceIDs))
	for i, id := range instanceIDs {
		h := uint64(14695981039346656037)
		combined := shardKey + "|" + id
		for j := 0; j < len(combined); j++ {
			h ^= uint64(combined[j])
			h *= 1099511628211
		}
		h ^= h >> 30
		h *= 0xbf58476d1ce4e5b9
		h ^= h >> 27
		h *= 0x94d049bb133111eb
		h ^= h >> 31
		ranked[i] = weighted{id: id, score: h}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].id < ranked[j].id
	})
	if topK > len(ranked) {
		topK = len(ranked)
	}
	out := make([]string, topK)
	for i := 0; i < topK; i++ {
		out[i] = ranked[i].id
	}
	return out
}
