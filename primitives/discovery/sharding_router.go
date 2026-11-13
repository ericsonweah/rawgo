package discovery

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

// Origin: RawGo Discovery Rendezvous (HRW) Shard Selector (synchronized with primitives/sharding).
// Maintains standalone independence of primitives/discovery while allowing service discovery
// queries to deterministically route partition keys across healthy registered instances.

const (
	fnvOffset64 = uint64(14695981039346656037)
	fnvPrime64  = uint64(1099511628211)
)

// rendezvousPrefixHash computes the FNV-1a 64-bit state for shardKey + "|" without heap concatenation.
func rendezvousPrefixHash(shardKey string) uint64 {
	h := fnvOffset64
	for i := 0; i < len(shardKey); i++ {
		h ^= uint64(shardKey[i])
		h *= fnvPrime64
	}
	h ^= uint64('|')
	h *= fnvPrime64
	return h
}

// rendezvousScoreFromPrefix completes FNV-1a 64-bit + SplitMix64 finalizer for candidate id.
func rendezvousScoreFromPrefix(prefixHash uint64, id string) uint64 {
	h := prefixHash
	for i := 0; i < len(id); i++ {
		h ^= uint64(id[i])
		h *= fnvPrime64
	}
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 27
	h *= 0x94d049bb133111eb
	h ^= h >> 31
	return h
}

// weightedRendezvousScore computes the logarithmic Weighted HRW score w / -ln(u)
// where u in (0, 1) is derived with 53-bit precision from rawHash.
func weightedRendezvousScore(rawHash uint64, weight int) float64 {
	w := float64(weight)
	if w <= 0 {
		w = 1.0
	}
	const inv2Pow53 = 1.0 / float64(uint64(1)<<53)
	u := (float64(rawHash>>11) + 0.5) * inv2Pow53
	return w / (-math.Log(u))
}

type rankedInstanceID struct {
	id    string
	score uint64
}

func compareRankedInstanceID(a, b rankedInstanceID) int {
	if a.score != b.score {
		if a.score > b.score {
			return -1
		}
		return 1
	}
	return cmp.Compare(a.id, b.id)
}

// SelectRendezvousInstances ranks candidate instance IDs for shardKey using Highest Random Weight (HRW)
// hashing and returns up to topK instance IDs.
//
// When topK == 1, it executes a single-pass O(N) maximum scan without allocating a ranking buffer or sorting.
func SelectRendezvousInstances(shardKey string, instanceIDs []string, topK int) []string {
	n := len(instanceIDs)
	if n == 0 || topK <= 0 {
		return nil
	}
	prefixH := rendezvousPrefixHash(shardKey)

	if topK == 1 {
		bestID := instanceIDs[0]
		bestScore := rendezvousScoreFromPrefix(prefixH, bestID)
		for i := 1; i < n; i++ {
			id := instanceIDs[i]
			sc := rendezvousScoreFromPrefix(prefixH, id)
			if sc > bestScore || (sc == bestScore && id < bestID) {
				bestScore = sc
				bestID = id
			}
		}
		return []string{bestID}
	}

	ranked := make([]rankedInstanceID, n)
	for i, id := range instanceIDs {
		ranked[i] = rankedInstanceID{
			id:    id,
			score: rendezvousScoreFromPrefix(prefixH, id),
		}
	}
	slices.SortFunc(ranked, compareRankedInstanceID)

	if topK > n {
		topK = n
	}
	out := make([]string, topK)
	for i := 0; i < topK; i++ {
		out[i] = ranked[i].id
	}
	return out
}

// ZoneEndpointCandidate describes an endpoint candidate for locality-aware weighted Rendezvous selection.
type ZoneEndpointCandidate struct {
	ID       string `json:"id"`
	Address  string `json:"address"`
	Zone     string `json:"zone"`
	Weight   int    `json:"weight"`
	Eligible bool   `json:"eligible"`
}

type rankedZoneCandidate struct {
	cand     ZoneEndpointCandidate
	wScore   float64
	rawScore uint64
}

func betterZoneCandidate(aScore float64, aRaw uint64, aID string, bScore float64, bRaw uint64, bID string) bool {
	if aScore != bScore {
		return aScore > bScore
	}
	if aRaw != bRaw {
		return aRaw > bRaw
	}
	return aID < bID
}

func compareRankedZoneCandidate(a, b rankedZoneCandidate) int {
	if a.wScore != b.wScore {
		if a.wScore > b.wScore {
			return -1
		}
		return 1
	}
	if a.rawScore != b.rawScore {
		if a.rawScore > b.rawScore {
			return -1
		}
		return 1
	}
	return cmp.Compare(a.cand.ID, b.cand.ID)
}

// SelectZoneAwareRendezvous routes shardKey via weighted Rendezvous (HRW) hashing within localZone
// when at least minLocalHealthyRatio of candidates in localZone are eligible. When localZone is empty,
// has no candidates, or drops below minLocalHealthyRatio (zone brownout / panic threshold), it
// gracefully spills over across all eligible candidates across all zones.
func SelectZoneAwareRendezvous(
	shardKey, localZone string,
	candidates []ZoneEndpointCandidate,
	minLocalHealthyRatio float64,
	topK int,
) []ZoneEndpointCandidate {
	if len(candidates) == 0 || topK <= 0 {
		return nil
	}
	localZone = strings.TrimSpace(localZone)
	if minLocalHealthyRatio < 0 {
		minLocalHealthyRatio = 0
	} else if minLocalHealthyRatio > 1.0 {
		minLocalHealthyRatio = 1.0
	}

	var (
		totalEligible int
		localTotal    int
		localEligible int
	)
	for i := range candidates {
		c := &candidates[i]
		if c.Eligible {
			totalEligible++
		}
		if localZone != "" && c.Zone == localZone {
			localTotal++
			if c.Eligible {
				localEligible++
			}
		}
	}
	if totalEligible == 0 {
		return nil
	}

	useLocalOnly := false
	if localZone != "" && localTotal > 0 && localEligible > 0 {
		localRatio := float64(localEligible) / float64(localTotal)
		if localRatio >= minLocalHealthyRatio {
			useLocalOnly = true
		}
	}

	prefixH := rendezvousPrefixHash(shardKey)

	if topK == 1 {
		var (
			found     bool
			best      ZoneEndpointCandidate
			bestW     float64
			bestRaw   uint64
		)
		for i := range candidates {
			c := candidates[i]
			if !c.Eligible {
				continue
			}
			if useLocalOnly && c.Zone != localZone {
				continue
			}
			raw := rendezvousScoreFromPrefix(prefixH, c.ID)
			ws := weightedRendezvousScore(raw, c.Weight)
			if !found || betterZoneCandidate(ws, raw, c.ID, bestW, bestRaw, best.ID) {
				found = true
				best = c
				bestW = ws
				bestRaw = raw
			}
		}
		if !found {
			return nil
		}
		return []ZoneEndpointCandidate{best}
	}

	capHint := totalEligible
	if useLocalOnly {
		capHint = localEligible
	}
	ranked := make([]rankedZoneCandidate, 0, capHint)
	for i := range candidates {
		c := candidates[i]
		if !c.Eligible {
			continue
		}
		if useLocalOnly && c.Zone != localZone {
			continue
		}
		raw := rendezvousScoreFromPrefix(prefixH, c.ID)
		ranked = append(ranked, rankedZoneCandidate{
			cand:     c,
			wScore:   weightedRendezvousScore(raw, c.Weight),
			rawScore: raw,
		})
	}
	slices.SortFunc(ranked, compareRankedZoneCandidate)

	if topK > len(ranked) {
		topK = len(ranked)
	}
	out := make([]ZoneEndpointCandidate, topK)
	for i := 0; i < topK; i++ {
		out[i] = ranked[i].cand
	}
	return out
}

// SelectZoneAwareInstances routes shardKey across registered Instance records using locality-aware
// weighted Rendezvous hashing, preferring localZone when at least minLocalHealthyRatio of local
// instances are eligible and spilling over across all eligible zones during a brownout.
func SelectZoneAwareInstances(
	shardKey, localZone string,
	instances []Instance,
	minLocalHealthyRatio float64,
	topK int,
) []Instance {
	if len(instances) == 0 || topK <= 0 {
		return nil
	}
	cands := make([]ZoneEndpointCandidate, len(instances))
	byID := make(map[string]int, len(instances))
	for i := range instances {
		inst := &instances[i]
		cands[i] = ZoneEndpointCandidate{
			ID:       inst.InstanceID,
			Address:  inst.Addr(),
			Zone:     inst.Zone,
			Weight:   inst.Weight,
			Eligible: inst.Eligible || inst.IsEligible(),
		}
		byID[inst.InstanceID] = i
	}
	selected := SelectZoneAwareRendezvous(shardKey, localZone, cands, minLocalHealthyRatio, topK)
	if len(selected) == 0 {
		return nil
	}
	out := make([]Instance, 0, len(selected))
	for _, s := range selected {
		if idx, ok := byID[s.ID]; ok {
			out = append(out, instances[idx].Clone())
		}
	}
	return out
}
