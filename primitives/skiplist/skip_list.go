// Package skiplist implements William Pugh's (1990, CACM 33(6):668-676)
// multi-level SkipList with express-lane forward pointers and certified O(log N)
// pointer-hop lookup verification for inter-POP routing tables.
package skiplist

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strings"
)

const maxSkipLevels = 12

// SkipRouteEntry defines one route key and optional explicit tower height.
type SkipRouteEntry struct {
	RouteKey   int    `json:"route_key"`
	RouteLabel string `json:"route_label"`
	TowerLevel int    `json:"tower_level"`
}

// SkipListSpec configures a Pugh multi-level SkipList certification run.
type SkipListSpec struct {
	TableName     string           `json:"table_name"`
	Preset        string           `json:"preset"`
	MaxAvgHopsCap float64          `json:"max_avg_hops_cap"`
	Routes        []SkipRouteEntry `json:"routes"`
}

// SkipExpressNode summarizes a high-tower express-lane node in the SkipList.
type SkipExpressNode struct {
	RouteKey          int    `json:"route_key"`
	RouteLabel        string `json:"route_label"`
	TowerLevel        int    `json:"tower_level"`
	ExpressLookupHops int    `json:"express_lookup_hops"`
	ClampedTowerPct   int    `json:"clamped_tower_pct"`
}

// SkipListReport summarizes a Pugh SkipList express-lane & tower-hierarchy proof.
type SkipListReport struct {
	ProofID                string            `json:"proof_id"`
	TableName              string            `json:"table_name"`
	Preset                 string            `json:"preset"`
	NodesCount             int               `json:"nodes_count"`
	ActiveTopLevel         int               `json:"active_top_level"`
	TotalForwardPointers   int               `json:"total_forward_pointers"`
	AvgExpressHops         float64           `json:"avg_express_hops"`
	AvgLevel0LinearHops    float64           `json:"avg_level0_linear_hops"`
	MaxAvgHopsCap          float64           `json:"max_avg_hops_cap"`
	HopUtilizationPct      float64           `json:"hop_utilization_pct"`
	ClampedHopRingPct      int               `json:"clamped_hop_ring_pct"`
	TowerSubsetSortedOK    bool              `json:"tower_subset_sorted_ok"`
	ExpressSpeedupVerified bool              `json:"express_speedup_verified"`
	ExactLookupAgreementOK bool              `json:"exact_lookup_agreement_ok"`
	AssuranceScorePct      int               `json:"assurance_score_pct"`
	Diagnostic             string            `json:"diagnostic"`
	ExpressNodes           []SkipExpressNode `json:"express_nodes"`
	Verdict                string            `json:"verdict"`
	GateSkipListSafe       bool              `json:"gate_skip_list_safe"`
	ProofDigestSHA256      string            `json:"proof_digest_sha256"`
}

// PresetSkipListSpec returns one of three deterministic Pugh SkipList routing tables.
func PresetSkipListSpec(preset, tableName string) SkipListSpec {
	name := strings.TrimSpace(tableName)
	if name == "" {
		name = "pugh-skiplist-express-v61"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_skiplist_pugh_express_lanes_optimal"
	}

	switch p {
	case "sparse_upper_tower_skew_near_cap_warn":
		// 32 routes where only every 8th node promotes to level 2: exact avg hops = 6.00 / 6.60 (90.9% warn band)!
		routes := make([]SkipRouteEntry, 32)
		for i := 0; i < 32; i++ {
			k := (i + 1) * 10
			lvl := 1
			if (i+1)%8 == 0 {
				lvl = 2
			}
			routes[i] = SkipRouteEntry{
				RouteKey:   k,
				RouteLabel: fmt.Sprintf("skip-pop-%03d", k),
				TowerLevel: lvl,
			}
		}
		return SkipListSpec{
			TableName:     name,
			Preset:        p,
			MaxAvgHopsCap: 6.60,
			Routes:        routes,
		}

	case "collapsed_level1_degenerate_chain_breach":
		// Degenerate single-level list (all towers = 1): avg hops = 12.50 > 6.60 cap!
		routes := make([]SkipRouteEntry, 24)
		for i := 0; i < 24; i++ {
			k := (i + 1) * 10
			routes[i] = SkipRouteEntry{
				RouteKey:   k,
				RouteLabel: fmt.Sprintf("skip-pop-%03d", k),
				TowerLevel: 1,
			}
		}
		return SkipListSpec{
			TableName:     name,
			Preset:        p,
			MaxAvgHopsCap: 6.60,
			Routes:        routes,
		}

	default:
		// 31 routes with geometric p=1/2 dyadic tower heights (levels 1..5): avg hops = 3.58 / 6.00 (59.7% safe) vs 16.0 linear!
		routes := make([]SkipRouteEntry, 31)
		for i := 0; i < 31; i++ {
			k := (i + 1) * 10
			lvl := min(maxSkipLevels, 1+bits.TrailingZeros64(uint64(i+1)))
			routes[i] = SkipRouteEntry{
				RouteKey:   k,
				RouteLabel: fmt.Sprintf("skip-pop-%03d", k),
				TowerLevel: lvl,
			}
		}
		return SkipListSpec{
			TableName:     name,
			Preset:        "certified_skiplist_pugh_express_lanes_optimal",
			MaxAvgHopsCap: 6.00,
			Routes:        routes,
		}
	}
}

type skipNode struct {
	key   int
	label string
	level int
	next  []*skipNode
}

// CertifySkipList builds Pugh's multi-level SkipList and verifies express-lane O(log N) search paths.
func CertifySkipList(spec SkipListSpec) (*SkipListReport, error) {
	name := strings.TrimSpace(spec.TableName)
	if name == "" {
		return nil, errors.New("skiplist: table_name is required")
	}
	if len(spec.Routes) < 2 {
		return nil, errors.New("skiplist: at least 2 routes are required")
	}
	if spec.MaxAvgHopsCap <= 0 {
		return nil, errors.New("skiplist: max_avg_hops_cap must be > 0")
	}

	head := &skipNode{level: maxSkipLevels, next: make([]*skipNode, maxSkipLevels)}
	seen := make(map[int]bool, len(spec.Routes))
	activeTop := 1
	totalPtrs := 0

	for idx, rt := range spec.Routes {
		if seen[rt.RouteKey] {
			return nil, fmt.Errorf("skiplist: duplicate route_key %d", rt.RouteKey)
		}
		seen[rt.RouteKey] = true
		lvl := rt.TowerLevel
		if lvl <= 0 {
			lvl = min(maxSkipLevels, 1+bits.TrailingZeros64(uint64(idx+1)))
		}
		if lvl > maxSkipLevels {
			lvl = maxSkipLevels
		}
		if lvl > activeTop {
			activeTop = lvl
		}
		totalPtrs += lvl

		var update [maxSkipLevels]*skipNode
		cur := head
		for l := maxSkipLevels - 1; l >= 0; l-- {
			for cur.next[l] != nil && cur.next[l].key < rt.RouteKey {
				cur = cur.next[l]
			}
			update[l] = cur
		}

		lbl := strings.TrimSpace(rt.RouteLabel)
		if lbl == "" {
			lbl = fmt.Sprintf("route-%d", rt.RouteKey)
		}
		nd := &skipNode{
			key:   rt.RouteKey,
			label: lbl,
			level: lvl,
			next:  make([]*skipNode, lvl),
		}
		for l := 0; l < lvl; l++ {
			nd.next[l] = update[l].next[l]
			update[l].next[l] = nd
		}
	}

	// Verify strict ascending order at every level AND tower subset hierarchy
	towerSortedOK := true
	levelSets := make([]map[*skipNode]bool, activeTop)
	for l := 0; l < activeTop; l++ {
		levelSets[l] = make(map[*skipNode]bool)
		prevK := math.MinInt
		for cur := head.next[l]; cur != nil; cur = cur.next[l] {
			if cur.key <= prevK || cur.level <= l {
				towerSortedOK = false
				break
			}
			prevK = cur.key
			levelSets[l][cur] = true
			if l > 0 && !levelSets[l-1][cur] {
				towerSortedOK = false
				break
			}
		}
	}
	if len(levelSets[0]) != len(spec.Routes) {
		towerSortedOK = false
	}

	// Measure express-lane hops vs level-0 linear hops across all keys
	totalExpressHops := 0
	totalLinearHops := 0
	lookupAgreeOK := true
	hopsByKey := make(map[int]int, len(spec.Routes))

	for _, rt := range spec.Routes {
		cur := head
		hops := 0
		for l := activeTop - 1; l >= 0; l-- {
			for cur.next[l] != nil && cur.next[l].key < rt.RouteKey {
				cur = cur.next[l]
				hops++
			}
		}
		found := cur.next[0]
		hops++
		if found == nil || found.key != rt.RouteKey {
			lookupAgreeOK = false
		}
		hopsByKey[rt.RouteKey] = hops
		totalExpressHops += hops

		linCur := head.next[0]
		linHops := 1
		for linCur != nil && linCur.key < rt.RouteKey {
			linCur = linCur.next[0]
			linHops++
		}
		if linCur == nil || linCur.key != rt.RouteKey {
			lookupAgreeOK = false
		}
		totalLinearHops += linHops
	}

	avgExpress := float64(totalExpressHops) / float64(len(spec.Routes))
	avgLinear := float64(totalLinearHops) / float64(len(spec.Routes))
	speedupOK := avgExpress < avgLinear

	// Collect top 4 highest-tower express nodes
	var allNodes []*skipNode
	for cur := head.next[0]; cur != nil; cur = cur.next[0] {
		allNodes = append(allNodes, cur)
	}
	// Stable selection of highest-level express nodes
	var expressNodes []SkipExpressNode
	for targetLvl := activeTop; targetLvl >= 1 && len(expressNodes) < 4; targetLvl-- {
		for _, nd := range allNodes {
			if nd.level == targetLvl {
				expressNodes = append(expressNodes, SkipExpressNode{
					RouteKey:          nd.key,
					RouteLabel:        nd.label,
					TowerLevel:        nd.level,
					ExpressLookupHops: hopsByKey[nd.key],
					ClampedTowerPct:   max(15, min(100, int(math.Round(float64(nd.level)*100.0/float64(max(1, activeTop)))))),
				})
				if len(expressNodes) >= 4 {
					break
				}
			}
		}
	}

	utilPct := avgExpress * 100.0 / spec.MaxAvgHopsCap
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_PUGH_SKIPLIST_EXPRESS_OPTIMAL"
	gateSafe := true
	score := 100
	var diag string

	if !towerSortedOK || !lookupAgreeOK || !speedupOK || avgExpress > spec.MaxAvgHopsCap {
		verdict = "VIOLATED_SKIPLIST_DEGENERATE_HOP_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("SkipList hop budget breach on %s: avg=%.2f > %.2f cap (top_lvl=%d, linear=%.1f).",
			name, avgExpress, spec.MaxAvgHopsCap, activeTop, avgLinear)
	} else if utilPct >= 84.0 {
		verdict = "WARN_SKIPLIST_TOWER_SKEW_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("SkipList sparse tower warning on %s: avg=%.2f/%.2f hops (%.1f%%), top_lvl=%d vs linear=%.1f.",
			name, avgExpress, spec.MaxAvgHopsCap, utilPct, activeTop, avgLinear)
	} else {
		diag = fmt.Sprintf("Certified Pugh SkipList express lanes on %s: avg=%.2f/%.2f hops (%.1f%%), top_lvl=%d vs linear=%.1f.",
			name, avgExpress, spec.MaxAvgHopsCap, utilPct, activeTop, avgLinear)
	}

	canon := fmt.Sprintf("skiplist|v1|%s|%s|%d|%d|%d|%.4f|%.4f|%t|%t|%t|%s",
		name, spec.Preset, len(spec.Routes), activeTop, totalPtrs,
		avgExpress, avgLinear, towerSortedOK, speedupOK, lookupAgreeOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &SkipListReport{
		ProofID:                "skp_" + digest[:12],
		TableName:              name,
		Preset:                 spec.Preset,
		NodesCount:             len(spec.Routes),
		ActiveTopLevel:         activeTop,
		TotalForwardPointers:   totalPtrs,
		AvgExpressHops:         math.Round(avgExpress*100) / 100,
		AvgLevel0LinearHops:    math.Round(avgLinear*100) / 100,
		MaxAvgHopsCap:          spec.MaxAvgHopsCap,
		HopUtilizationPct:      math.Round(utilPct*10) / 10,
		ClampedHopRingPct:      clampedRingPct,
		TowerSubsetSortedOK:    towerSortedOK,
		ExpressSpeedupVerified: speedupOK,
		ExactLookupAgreementOK: lookupAgreeOK,
		AssuranceScorePct:      score,
		Diagnostic:             diag,
		ExpressNodes:           expressNodes,
		Verdict:                verdict,
		GateSkipListSafe:       gateSafe,
		ProofDigestSHA256:      digest,
	}, nil
}
