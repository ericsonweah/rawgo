// Package tarjanbridge implements Tarjan's O(V + E) single-pass DFS lowlink
// algorithm for certifying single-point-of-failure articulation hosts, cut-edge
// bridges, and 2-edge-connected biconnected failover blocks across bare-metal topologies.
package tarjanbridge

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
)

// TarjanFabricEdge represents an undirected physical/RDMA link between two hosts.
type TarjanFabricEdge struct {
	EdgeLabel   string  `json:"edge_label"`
	HostU       string  `json:"host_u"`
	HostV       string  `json:"host_v"`
	BandwidthGb float64 `json:"bandwidth_gb"`
}

// TarjanBridgeSpec defines a bare-metal cluster interconnect graph for SPOF certification.
type TarjanBridgeSpec struct {
	FabricName         string             `json:"fabric_name"`
	Preset             string             `json:"preset,omitempty"`
	Hosts              []string           `json:"hosts"`
	Links              []TarjanFabricEdge `json:"links"`
	MinCoreSurvivalPct float64            `json:"min_core_survival_pct"`
}

// TarjanHostLowlinkItem captures per-host DFS discovery, lowlink, 2-ECC block, and SPOF role.
type TarjanHostLowlinkItem struct {
	HostName             string `json:"host_name"`
	DiscoveryOrder       int    `json:"discovery_order"`
	LowlinkValue         int    `json:"lowlink_value"`
	Degree               int    `json:"degree"`
	TwoEdgeBlockID       int    `json:"two_edge_block_id"`
	IsArticulationHost   bool   `json:"is_articulation_host"`
	IncidentBridgesCount int    `json:"incident_bridges_count"`
	ResilienceRole       string `json:"resilience_role"`
	ClampedRedundancyPct int    `json:"clamped_redundancy_pct"`
}

// TarjanBridgeReport contains the machine-checkable Tarjan lowlink SPOF & 2-ECC certificate.
type TarjanBridgeReport struct {
	ProofID                   string                  `json:"proof_id"`
	FabricName                string                  `json:"fabric_name"`
	Preset                    string                  `json:"preset"`
	HostsCount                int                     `json:"hosts_count"`
	LinksCount                int                     `json:"links_count"`
	ConnectedComponents       int                     `json:"connected_components"`
	BridgesCount              int                     `json:"bridges_count"`
	ArticulationHostsCount    int                     `json:"articulation_hosts_count"`
	TwoEdgeBlocksCount        int                     `json:"two_edge_blocks_count"`
	LargestTwoEdgeBlockHosts  int                     `json:"largest_two_edge_block_hosts"`
	CriticalBridges           []string                `json:"critical_bridges"`
	ArticulationHosts         []string                `json:"articulation_hosts"`
	LargestBlockSurvivalPct   float64                 `json:"largest_block_survival_pct"`
	MinCoreSurvivalPct        float64                 `json:"min_core_survival_pct"`
	ClampedSurvivalRingPct    int                     `json:"clamped_survival_ring_pct"`
	GraphConnectedVerified    bool                    `json:"graph_connected_verified"`
	LowlinkDeletionVerified   bool                    `json:"lowlink_deletion_verified"`
	ZeroBridgeBiconnectedOK   bool                    `json:"zero_bridge_biconnected_ok"`
	AssuranceScorePct         int                     `json:"assurance_score_pct"`
	Diagnostic                string                  `json:"diagnostic"`
	HostItems                 []TarjanHostLowlinkItem `json:"host_items"`
	Verdict                   string                  `json:"verdict"`
	GateTarjanBridgeSafe      bool                    `json:"gate_tarjan_bridge_safe"`
	ProofDigestSHA256         string                  `json:"proof_digest_sha256"`
}

// PresetTarjanBridgeSpec returns deterministic 8-host bare-metal RDMA interconnect topologies.
func PresetTarjanBridgeSpec(preset, fabricName string) TarjanBridgeSpec {
	name := fabricName
	if name == "" {
		name = "tarjan-biconnected-rdma-v51"
	}
	hosts := []string{
		"rack0_host_a",
		"rack0_host_b",
		"rack1_host_c",
		"rack1_host_d",
		"rack2_host_e",
		"rack2_host_f",
		"rack3_host_g",
		"rack3_host_h",
	}

	switch preset {
	case "leaf_tether_single_articulation_warn":
		// 7-host biconnected ring+chords (a..g) plus single leaf tether g--h:
		// 1 bridge, 1 articulation host (g), largest 2-ECC = 7/8 = 87.5% >= 85.0% floor.
		return TarjanBridgeSpec{
			FabricName: name,
			Preset:     preset,
			Hosts:      hosts,
			Links: []TarjanFabricEdge{
				{EdgeLabel: "tor_ab", HostU: "rack0_host_a", HostV: "rack0_host_b", BandwidthGb: 100},
				{EdgeLabel: "tor_bc", HostU: "rack0_host_b", HostV: "rack1_host_c", BandwidthGb: 100},
				{EdgeLabel: "tor_cd", HostU: "rack1_host_c", HostV: "rack1_host_d", BandwidthGb: 100},
				{EdgeLabel: "tor_de", HostU: "rack1_host_d", HostV: "rack2_host_e", BandwidthGb: 100},
				{EdgeLabel: "tor_ef", HostU: "rack2_host_e", HostV: "rack2_host_f", BandwidthGb: 100},
				{EdgeLabel: "tor_fg", HostU: "rack2_host_f", HostV: "rack3_host_g", BandwidthGb: 100},
				{EdgeLabel: "tor_ga", HostU: "rack3_host_g", HostV: "rack0_host_a", BandwidthGb: 100},
				{EdgeLabel: "chord_ac", HostU: "rack0_host_a", HostV: "rack1_host_c", BandwidthGb: 100},
				{EdgeLabel: "chord_df", HostU: "rack1_host_d", HostV: "rack2_host_f", BandwidthGb: 100},
				{EdgeLabel: "tether_gh", HostU: "rack3_host_g", HostV: "rack3_host_h", BandwidthGb: 50},
			},
			MinCoreSurvivalPct: 85.0,
		}
	case "spine_isthmus_split_or_partition_breach":
		// Two 4-host rings joined by a single critical spine bridge d--e:
		// cutting d--e splits cluster 4/4 (50.0% < 85.0% floor).
		return TarjanBridgeSpec{
			FabricName: name,
			Preset:     preset,
			Hosts:      hosts,
			Links: []TarjanFabricEdge{
				{EdgeLabel: "west_ab", HostU: "rack0_host_a", HostV: "rack0_host_b", BandwidthGb: 100},
				{EdgeLabel: "west_bc", HostU: "rack0_host_b", HostV: "rack1_host_c", BandwidthGb: 100},
				{EdgeLabel: "west_cd", HostU: "rack1_host_c", HostV: "rack1_host_d", BandwidthGb: 100},
				{EdgeLabel: "west_da", HostU: "rack1_host_d", HostV: "rack0_host_a", BandwidthGb: 100},
				{EdgeLabel: "spine_isthmus_de", HostU: "rack1_host_d", HostV: "rack2_host_e", BandwidthGb: 40},
				{EdgeLabel: "east_ef", HostU: "rack2_host_e", HostV: "rack2_host_f", BandwidthGb: 100},
				{EdgeLabel: "east_fg", HostU: "rack2_host_f", HostV: "rack3_host_g", BandwidthGb: 100},
				{EdgeLabel: "east_gh", HostU: "rack3_host_g", HostV: "rack3_host_h", BandwidthGb: 100},
				{EdgeLabel: "east_he", HostU: "rack3_host_h", HostV: "rack2_host_e", BandwidthGb: 100},
			},
			MinCoreSurvivalPct: 85.0,
		}
	default:
		if preset == "" {
			preset = "certified_biconnected_zero_spof_fabric"
		}
		// 8-host ring + 4 cross-rack chords: 3-regular biconnected fabric, 0 bridges, 0 articulation hosts.
		return TarjanBridgeSpec{
			FabricName: name,
			Preset:     preset,
			Hosts:      hosts,
			Links: []TarjanFabricEdge{
				{EdgeLabel: "ring_ab", HostU: "rack0_host_a", HostV: "rack0_host_b", BandwidthGb: 100},
				{EdgeLabel: "ring_bc", HostU: "rack0_host_b", HostV: "rack1_host_c", BandwidthGb: 100},
				{EdgeLabel: "ring_cd", HostU: "rack1_host_c", HostV: "rack1_host_d", BandwidthGb: 100},
				{EdgeLabel: "ring_de", HostU: "rack1_host_d", HostV: "rack2_host_e", BandwidthGb: 100},
				{EdgeLabel: "ring_ef", HostU: "rack2_host_e", HostV: "rack2_host_f", BandwidthGb: 100},
				{EdgeLabel: "ring_fg", HostU: "rack2_host_f", HostV: "rack3_host_g", BandwidthGb: 100},
				{EdgeLabel: "ring_gh", HostU: "rack3_host_g", HostV: "rack3_host_h", BandwidthGb: 100},
				{EdgeLabel: "ring_ha", HostU: "rack3_host_h", HostV: "rack0_host_a", BandwidthGb: 100},
				{EdgeLabel: "chord_ae", HostU: "rack0_host_a", HostV: "rack2_host_e", BandwidthGb: 200},
				{EdgeLabel: "chord_bf", HostU: "rack0_host_b", HostV: "rack2_host_f", BandwidthGb: 200},
				{EdgeLabel: "chord_cg", HostU: "rack1_host_c", HostV: "rack3_host_g", BandwidthGb: 200},
				{EdgeLabel: "chord_dh", HostU: "rack1_host_d", HostV: "rack3_host_h", BandwidthGb: 200},
			},
			MinCoreSurvivalPct: 85.0,
		}
	}
}

type adjInc struct {
	to      int
	edgeIdx int
}

func countBFSComponents(n int, adj [][]adjInc, skipEdge, skipVertex int) int {
	vis := make([]bool, n)
	if skipVertex >= 0 && skipVertex < n {
		vis[skipVertex] = true
	}
	comps := 0
	q := make([]int, 0, n)
	for s := 0; s < n; s++ {
		if vis[s] {
			continue
		}
		comps++
		vis[s] = true
		q = append(q[:0], s)
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			for _, inc := range adj[u] {
				if inc.edgeIdx == skipEdge || vis[inc.to] {
					continue
				}
				vis[inc.to] = true
				q = append(q, inc.to)
			}
		}
	}
	return comps
}

// CertifyTarjanBridgeResilience executes O(V + E) Tarjan DFS lowlink analysis and
// independently cross-checks every bridge and articulation vertex via deletion BFS.
func CertifyTarjanBridgeResilience(spec TarjanBridgeSpec) (*TarjanBridgeReport, error) {
	n := len(spec.Hosts)
	if n < 2 {
		return nil, errors.New("tarjanbridge: at least 2 hosts are required")
	}
	if spec.MinCoreSurvivalPct <= 0 || spec.MinCoreSurvivalPct > 100.0 {
		spec.MinCoreSurvivalPct = 85.0
	}

	idxOf := make(map[string]int, n)
	for i, h := range spec.Hosts {
		if h == "" {
			return nil, errors.New("tarjanbridge: empty host name")
		}
		if _, dup := idxOf[h]; dup {
			return nil, fmt.Errorf("tarjanbridge: duplicate host %q", h)
		}
		idxOf[h] = i
	}

	adj := make([][]adjInc, n)
	edgeU := make([]int, len(spec.Links))
	edgeV := make([]int, len(spec.Links))
	for eIdx, ln := range spec.Links {
		u, okU := idxOf[ln.HostU]
		v, okV := idxOf[ln.HostV]
		if !okU || !okV {
			return nil, fmt.Errorf("tarjanbridge: unknown endpoint on link %q", ln.EdgeLabel)
		}
		if u == v {
			continue
		}
		edgeU[eIdx] = u
		edgeV[eIdx] = v
		adj[u] = append(adj[u], adjInc{to: v, edgeIdx: eIdx})
		adj[v] = append(adj[v], adjInc{to: u, edgeIdx: eIdx})
	}

	disc := make([]int, n)
	low := make([]int, n)
	isArt := make([]bool, n)
	isBridge := make([]bool, len(spec.Links))
	timer := 0
	comps := 0

	var dfs func(u, parentEdge int, isRoot bool)
	dfs = func(u, parentEdge int, isRoot bool) {
		timer++
		disc[u] = timer
		low[u] = timer
		children := 0

		for _, inc := range adj[u] {
			if inc.edgeIdx == parentEdge {
				continue
			}
			v := inc.to
			if disc[v] == 0 {
				children++
				dfs(v, inc.edgeIdx, false)
				if low[v] < low[u] {
					low[u] = low[v]
				}
				if !isRoot && low[v] >= disc[u] {
					isArt[u] = true
				}
				if low[v] > disc[u] {
					isBridge[inc.edgeIdx] = true
				}
			} else if disc[v] < low[u] {
				low[u] = disc[v]
			}
		}
		if isRoot && children >= 2 {
			isArt[u] = true
		}
	}

	for i := 0; i < n; i++ {
		if disc[i] == 0 {
			comps++
			dfs(i, -1, true)
		}
	}

	// Partition into 2-edge-connected components by ignoring bridges
	blockID := make([]int, n)
	for i := range blockID {
		blockID[i] = -1
	}
	numBlocks := 0
	largestBlock := 0
	q := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if blockID[i] != -1 {
			continue
		}
		bID := numBlocks
		numBlocks++
		blockID[i] = bID
		q = append(q[:0], i)
		sz := 0
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			sz++
			for _, inc := range adj[u] {
				if isBridge[inc.edgeIdx] || blockID[inc.to] != -1 {
					continue
				}
				blockID[inc.to] = bID
				q = append(q, inc.to)
			}
		}
		if sz > largestBlock {
			largestBlock = sz
		}
	}

	// Independent deletion witness verification
	baseComps := countBFSComponents(n, adj, -1, -1)
	deletionVerified := baseComps == comps
	for eIdx := range spec.Links {
		if spec.Links[eIdx].HostU == spec.Links[eIdx].HostV {
			continue
		}
		after := countBFSComponents(n, adj, eIdx, -1)
		if (after > baseComps) != isBridge[eIdx] {
			deletionVerified = false
			break
		}
	}
	if deletionVerified && n > 2 {
		for u := 0; u < n; u++ {
			after := countBFSComponents(n, adj, -1, u)
			// Isolated vertex removal reduces component count by 1; non-isolated articulation increases it
			iso := len(adj[u]) == 0
			wantArt := !iso && after > baseComps
			if wantArt != isArt[u] {
				deletionVerified = false
				break
			}
		}
	}

	incBridgeCnt := make([]int, n)
	bridges := make([]string, 0)
	for eIdx, b := range isBridge {
		if b {
			lbl := spec.Links[eIdx].EdgeLabel
			if lbl == "" {
				lbl = fmt.Sprintf("%s--%s", spec.Links[eIdx].HostU, spec.Links[eIdx].HostV)
			}
			bridges = append(bridges, lbl)
			incBridgeCnt[edgeU[eIdx]]++
			incBridgeCnt[edgeV[eIdx]]++
		}
	}
	sort.Strings(bridges)

	artHosts := make([]string, 0)
	for i := 0; i < n; i++ {
		if isArt[i] {
			artHosts = append(artHosts, spec.Hosts[i])
		}
	}
	sort.Strings(artHosts)

	items := make([]TarjanHostLowlinkItem, n)
	for i := 0; i < n; i++ {
		role := "BICONNECTED_CORE"
		if isArt[i] {
			role = "ARTICULATION_CUT_HOST"
		} else if incBridgeCnt[i] > 0 {
			role = "BRIDGE_TETHERED_LEAF"
		}
		redPct := min(100, max(12, len(adj[i])*34-incBridgeCnt[i]*35))
		if isArt[i] {
			redPct = min(redPct, 58)
		}
		items[i] = TarjanHostLowlinkItem{
			HostName:             spec.Hosts[i],
			DiscoveryOrder:       disc[i],
			LowlinkValue:         low[i],
			Degree:               len(adj[i]),
			TwoEdgeBlockID:       blockID[i],
			IsArticulationHost:   isArt[i],
			IncidentBridgesCount: incBridgeCnt[i],
			ResilienceRole:       role,
			ClampedRedundancyPct: redPct,
		}
	}

	survivalPct := (float64(largestBlock) / float64(n)) * 100.0
	if comps > 1 {
		survivalPct = (float64(largestBlock) / float64(n)) * 100.0
	}
	ringPct := max(0, min(100, int(math.Round(survivalPct))))
	connectedOK := comps == 1
	zeroBridgeOK := connectedOK && len(bridges) == 0 && len(artHosts) == 0

	verdict := "CERTIFIED_TARJAN_BICONNECTED_ZERO_SPOF"
	gateSafe := true
	score := 99
	diag := fmt.Sprintf("Tarjan O(V+E) lowlink certified: %d hosts, %d links, bridges=0, articulation_hosts=0, 2-ECC core=%d/%d (%.1f%%), deletion_witness=%v.",
		n, len(spec.Links), largestBlock, n, survivalPct, deletionVerified)

	if !connectedOK || !deletionVerified || survivalPct < spec.MinCoreSurvivalPct {
		verdict = "VIOLATED_CRITICAL_BRIDGE_OR_PARTITION_BREACH"
		gateSafe = false
		score = 22
		diag = fmt.Sprintf("Tarjan SPOF breach: components=%d, bridges=%d (%v), articulation_hosts=%d (%v), largest_2ecc=%d/%d (%.1f%% < %.1f%% floor).",
			comps, len(bridges), bridges, len(artHosts), artHosts, largestBlock, n, survivalPct, spec.MinCoreSurvivalPct)
	} else if len(bridges) > 0 || len(artHosts) > 0 {
		verdict = "WARN_ARTICULATION_OR_LEAF_BRIDGE_EXPOSED"
		gateSafe = true
		score = 84
		diag = fmt.Sprintf("Tarjan core intact with leaf SPOF exposure: bridges=%d (%v), articulation_hosts=%d (%v), 2-ECC core=%d/%d (%.1f%% >= %.1f%% floor).",
			len(bridges), bridges, len(artHosts), artHosts, largestBlock, n, survivalPct, spec.MinCoreSurvivalPct)
	}

	name := spec.FabricName
	if name == "" {
		name = "tarjan-biconnected-rdma"
	}
	preset := spec.Preset
	if preset == "" {
		preset = "custom"
	}

	canon := fmt.Sprintf("tarjanbridge|%s|%s|%d|%d|%d|%d|%d|%d|%.2f|%s",
		name, preset, n, len(spec.Links), comps, len(bridges), len(artHosts), largestBlock, survivalPct, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &TarjanBridgeReport{
		ProofID:                  "tjb_" + digest[:12],
		FabricName:               name,
		Preset:                   preset,
		HostsCount:               n,
		LinksCount:               len(spec.Links),
		ConnectedComponents:      comps,
		BridgesCount:             len(bridges),
		ArticulationHostsCount:   len(artHosts),
		TwoEdgeBlocksCount:       numBlocks,
		LargestTwoEdgeBlockHosts: largestBlock,
		CriticalBridges:          bridges,
		ArticulationHosts:        artHosts,
		LargestBlockSurvivalPct:  survivalPct,
		MinCoreSurvivalPct:       spec.MinCoreSurvivalPct,
		ClampedSurvivalRingPct:   ringPct,
		GraphConnectedVerified:   connectedOK,
		LowlinkDeletionVerified:  deletionVerified,
		ZeroBridgeBiconnectedOK:  zeroBridgeOK,
		AssuranceScorePct:        score,
		Diagnostic:               diag,
		HostItems:                items,
		Verdict:                  verdict,
		GateTarjanBridgeSafe:     gateSafe,
		ProofDigestSHA256:        digest,
	}, nil
}
