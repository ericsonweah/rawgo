package edmondsblossom

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// FailoverPeerLink defines an undirected active-standby RDMA/NVMe failover cable between two hosts.
type FailoverPeerLink struct {
	LinkLabel   string  `json:"link_label"`
	HostU       string  `json:"host_u"`
	HostV       string  `json:"host_v"`
	BandwidthGb float64 `json:"bandwidth_gb"`
}

// EdmondsBlossomSpec configures Edmonds shrinking-blossom general-graph maximum matching & Tutte-Berge certification.
type EdmondsBlossomSpec struct {
	ClusterName       string             `json:"cluster_name"`
	Preset            string             `json:"preset"`
	Hosts             []string           `json:"hosts"`
	Links             []FailoverPeerLink `json:"links"`
	MinCoverageCapPct float64            `json:"min_coverage_cap_pct"`
}

// BlossomPairItem reports one matched active-standby host pair or exposed host status.
type BlossomPairItem struct {
	PairLabel        string  `json:"pair_label"`
	HostA            string  `json:"host_a"`
	HostB            string  `json:"host_b"`
	BandwidthGb      float64 `json:"bandwidth_gb"`
	PairStatus       string  `json:"pair_status"` // MATCHED_ACTIVE_STANDBY, EXPOSED_ODD_COMPONENT
	ClampedBandPct   int     `json:"clamped_band_pct"`
}

// EdmondsBlossomReport captures Edmonds blossom contractions and Gallai-Edmonds / Tutte-Berge optimality certificates.
type EdmondsBlossomReport struct {
	ProofID                   string            `json:"proof_id"`
	ClusterName               string            `json:"cluster_name"`
	Preset                    string            `json:"preset"`
	HostsCount                int               `json:"hosts_count"`
	LinksCount                int               `json:"links_count"`
	MaxMatchingCardinality    int               `json:"max_matching_cardinality"`
	PairedHostsCount          int               `json:"paired_hosts_count"`
	ExposedHostsCount         int               `json:"exposed_hosts_count"`
	BlossomsContracted        int               `json:"blossoms_contracted"`
	AugmentationsApplied      int               `json:"augmentations_applied"`
	GallaiBarrierSetA         []string          `json:"gallai_barrier_set_a"`
	OddComponentsCount        int               `json:"odd_components_count"`
	TutteBergeDeficiency      int               `json:"tutte_berge_deficiency"`
	TutteBergeUpperBoundPairs int               `json:"tutte_berge_upper_bound_pairs"`
	PairedCoveragePct         float64           `json:"paired_coverage_pct"`
	MinCoverageCapPct         float64           `json:"min_coverage_cap_pct"`
	ClampedCoverageRingPct    int               `json:"clamped_coverage_ring_pct"`
	ValidDisjointMatchingOK   bool              `json:"valid_disjoint_matching_ok"`
	TutteBergeEqualityOK      bool              `json:"tutte_berge_equality_ok"`
	AssuranceScorePct         int               `json:"assurance_score_pct"`
	Diagnostic                string            `json:"diagnostic"`
	Pairings                  []BlossomPairItem `json:"pairings"`
	Verdict                   string            `json:"verdict"`
	GateBlossomSafe           bool              `json:"gate_blossom_safe"`
	ProofDigestSHA256         string            `json:"proof_digest_sha256"`
}

// PresetEdmondsBlossomSpec returns deterministic non-bipartite bare-metal failover matching presets.
func PresetEdmondsBlossomSpec(preset, clusterName string) EdmondsBlossomSpec {
	name := strings.TrimSpace(clusterName)
	if name == "" {
		name = "edmonds-blossom-rdma-v49"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_blossom_perfect_failover_paired"
	}

	switch p {
	case "odd_blossom_single_exposed_warn":
		// 10 hosts: 6-node stem-and-blossom (contracts odd triangle {1,2,3} to match all 6) + 3-leaf star at h6 leaving 2 exposed (80% >= 75% cap => WARN).
		hosts := []string{
			"h0_stem_a", "h1_base_a", "h2_petal_a", "h3_petal_b", "h4_leaf_in", "h5_leaf_out",
			"h6_hub_star", "h7_blade_1", "h8_blade_2", "h9_blade_3",
		}
		links := []FailoverPeerLink{
			{LinkLabel: "rdma_0_1", HostU: "h0_stem_a", HostV: "h1_base_a", BandwidthGb: 200},
			{LinkLabel: "rdma_1_2", HostU: "h1_base_a", HostV: "h2_petal_a", BandwidthGb: 200},
			{LinkLabel: "rdma_2_3", HostU: "h2_petal_a", HostV: "h3_petal_b", BandwidthGb: 200},
			{LinkLabel: "rdma_3_1_odd", HostU: "h3_petal_b", HostV: "h1_base_a", BandwidthGb: 180},
			{LinkLabel: "rdma_4_0_stem", HostU: "h4_leaf_in", HostV: "h0_stem_a", BandwidthGb: 160},
			{LinkLabel: "rdma_2_5_exit", HostU: "h2_petal_a", HostV: "h5_leaf_out", BandwidthGb: 160},
			{LinkLabel: "rdma_6_7", HostU: "h6_hub_star", HostV: "h7_blade_1", BandwidthGb: 100},
			{LinkLabel: "rdma_6_8", HostU: "h6_hub_star", HostV: "h8_blade_2", BandwidthGb: 100},
			{LinkLabel: "rdma_6_9", HostU: "h6_hub_star", HostV: "h9_blade_3", BandwidthGb: 100},
		}
		return EdmondsBlossomSpec{
			ClusterName:       name,
			Preset:            p,
			Hosts:             hosts,
			Links:             links,
			MinCoverageCapPct: 75.0,
		}

	case "tutte_deficiency_quorum_breach":
		// 8 hosts choked through a 2-node Gallai-Edmonds barrier A = {h0_spine_a, h1_spine_b} isolating 6 blades: c_odd(G-A)=6, |A|=2 => deficiency=4 (50% < 75% cap!).
		hosts := []string{
			"h0_spine_a", "h1_spine_b", "h2_leaf_1", "h3_leaf_2",
			"h4_leaf_3", "h5_leaf_4", "h6_leaf_5", "h7_leaf_6",
		}
		links := []FailoverPeerLink{
			{LinkLabel: "spine_xconn", HostU: "h0_spine_a", HostV: "h1_spine_b", BandwidthGb: 200},
			{LinkLabel: "uplink_0_2", HostU: "h0_spine_a", HostV: "h2_leaf_1", BandwidthGb: 100},
			{LinkLabel: "uplink_0_3", HostU: "h0_spine_a", HostV: "h3_leaf_2", BandwidthGb: 100},
			{LinkLabel: "uplink_0_4", HostU: "h0_spine_a", HostV: "h4_leaf_3", BandwidthGb: 100},
			{LinkLabel: "uplink_1_5", HostU: "h1_spine_b", HostV: "h5_leaf_4", BandwidthGb: 100},
			{LinkLabel: "uplink_1_6", HostU: "h1_spine_b", HostV: "h6_leaf_5", BandwidthGb: 100},
			{LinkLabel: "uplink_1_7", HostU: "h1_spine_b", HostV: "h7_leaf_6", BandwidthGb: 100},
		}
		return EdmondsBlossomSpec{
			ClusterName:       name,
			Preset:            p,
			Hosts:             hosts,
			Links:             links,
			MinCoverageCapPct: 75.0,
		}

	default:
		// 8 hosts with classic Edmonds stem-and-odd-triangle blossom {h1, h2, h3} + pentagon peer ring: contracts odd blossom to achieve 8/8 (100%) perfect failover pairing!
		hosts := []string{
			"h0_nvme_stem", "h1_rdma_base", "h2_rdma_petal1", "h3_rdma_petal2",
			"h4_nvme_west", "h5_nvme_east", "h6_fabric_a", "h7_fabric_b",
		}
		links := []FailoverPeerLink{
			{LinkLabel: "rdma_0_1", HostU: "h0_nvme_stem", HostV: "h1_rdma_base", BandwidthGb: 200},
			{LinkLabel: "rdma_1_2", HostU: "h1_rdma_base", HostV: "h2_rdma_petal1", BandwidthGb: 200},
			{LinkLabel: "rdma_2_3", HostU: "h2_rdma_petal1", HostV: "h3_rdma_petal2", BandwidthGb: 200},
			{LinkLabel: "rdma_3_1_blossom", HostU: "h3_rdma_petal2", HostV: "h1_rdma_base", BandwidthGb: 190},
			{LinkLabel: "rdma_4_0_stem", HostU: "h4_nvme_west", HostV: "h0_nvme_stem", BandwidthGb: 180},
			{LinkLabel: "rdma_2_5_exit", HostU: "h2_rdma_petal1", HostV: "h5_nvme_east", BandwidthGb: 180},
			{LinkLabel: "rdma_5_6_mesh", HostU: "h5_nvme_east", HostV: "h6_fabric_a", BandwidthGb: 160},
			{LinkLabel: "rdma_6_7_pair", HostU: "h6_fabric_a", HostV: "h7_fabric_b", BandwidthGb: 200},
		}
		return EdmondsBlossomSpec{
			ClusterName:       name,
			Preset:            "certified_blossom_perfect_failover_paired",
			Hosts:             hosts,
			Links:             links,
			MinCoverageCapPct: 85.0,
		}
	}
}

type adjEdge struct {
	to      int
	linkIdx int
}

// CertifyEdmondsBlossomMatching computes a maximum-cardinality matching via Edmonds shrinking-blossom BFS and certifies Tutte-Berge optimality.
func CertifyEdmondsBlossomMatching(spec EdmondsBlossomSpec) (*EdmondsBlossomReport, error) {
	n := len(spec.Hosts)
	if n < 2 {
		return nil, errors.New("edmondsblossom: at least 2 hosts required")
	}
	hostIdx := make(map[string]int, n)
	for i, h := range spec.Hosts {
		lbl := strings.TrimSpace(h)
		if lbl == "" {
			return nil, fmt.Errorf("edmondsblossom: empty host label at %d", i)
		}
		if _, dup := hostIdx[lbl]; dup {
			return nil, fmt.Errorf("edmondsblossom: duplicate host %q", lbl)
		}
		hostIdx[lbl] = i
	}

	adj := make([][]adjEdge, n)
	maxBand := 1.0
	for li, lk := range spec.Links {
		u, okU := hostIdx[strings.TrimSpace(lk.HostU)]
		v, okV := hostIdx[strings.TrimSpace(lk.HostV)]
		if !okU || !okV || u == v {
			return nil, fmt.Errorf("edmondsblossom: invalid link %d (%s - %s)", li, lk.HostU, lk.HostV)
		}
		adj[u] = append(adj[u], adjEdge{to: v, linkIdx: li})
		adj[v] = append(adj[v], adjEdge{to: u, linkIdx: li})
		if lk.BandwidthGb > maxBand {
			maxBand = lk.BandwidthGb
		}
	}

	capPct := spec.MinCoverageCapPct
	if capPct <= 0 {
		capPct = 80.0
	}
	name := strings.TrimSpace(spec.ClusterName)
	if name == "" {
		name = "edmonds-blossom-rdma-v49"
	}

	match := make([]int, n)
	for i := range match {
		match[i] = -1
	}

	blossomsContracted := 0
	augmentations := 0

	lca := func(a, b int, base, p []int) int {
		used := make([]bool, n)
		for {
			a = base[a]
			used[a] = true
			if match[a] == -1 {
				break
			}
			a = p[match[a]]
		}
		for {
			b = base[b]
			if used[b] {
				return b
			}
			b = p[match[b]]
		}
	}

	markPath := func(v, b, children int, base, p []int, blossom []bool) {
		for base[v] != b {
			blossom[base[v]] = true
			blossom[base[match[v]]] = true
			p[v] = children
			children = match[v]
			v = p[match[v]]
		}
	}

	findPath := func(root int) int {
		used := make([]bool, n) // EVEN / outer vertices in alternating tree
		p := make([]int, n)
		base := make([]int, n)
		for i := 0; i < n; i++ {
			p[i] = -1
			base[i] = i
		}
		used[root] = true
		q := make([]int, 0, n)
		q = append(q, root)

		for head := 0; head < len(q); head++ {
			v := q[head]
			for _, e := range adj[v] {
				to := e.to
				if base[v] == base[to] || match[v] == to {
					continue
				}
				if to == root || (match[to] != -1 && p[match[to]] != -1) {
					// Odd cycle detected: contract blossom onto LCA curbase!
					curbase := lca(v, to, base, p)
					blossom := make([]bool, n)
					markPath(v, curbase, to, base, p, blossom)
					markPath(to, curbase, v, base, p, blossom)
					blossomsContracted++
					for i := 0; i < n; i++ {
						if blossom[base[i]] {
							base[i] = curbase
							if !used[i] {
								used[i] = true
								q = append(q, i)
							}
						}
					}
				} else if p[to] == -1 {
					p[to] = v
					if match[to] == -1 {
						// Augmenting path found from root to exposed vertex `to`!
						cur := to
						for cur != -1 {
							pv := p[cur]
							nv := match[pv]
							match[cur] = pv
							match[pv] = cur
							cur = nv
						}
						return 1
					}
					w := match[to]
					used[w] = true
					q = append(q, w)
				}
			}
		}
		return 0
	}

	for i := 0; i < n; i++ {
		if match[i] == -1 {
			if findPath(i) == 1 {
				augmentations++
			}
		}
	}

	// Compute Gallai-Edmonds Decomposition (D(G), A(G), C(G)) for exact Tutte-Berge optimality certificate!
	// D(G): all vertices reachable from ANY exposed vertex via an even-length alternating path (including through blossoms).
	inD := computeGallaiEdmondsEvenSet(n, adj, match)
	inA := make([]bool, n)
	var barrierA []string
	barrierCount := 0
	for u := 0; u < n; u++ {
		if !inD[u] {
			continue
		}
		for _, e := range adj[u] {
			if !inD[e.to] && !inA[e.to] {
				inA[e.to] = true
			}
		}
	}
	for i := 0; i < n; i++ {
		if inA[i] {
			barrierA = append(barrierA, spec.Hosts[i])
			barrierCount++
		}
	}
	sort.Strings(barrierA)

	// Count odd connected components of G - A(G)
	visitedComp := make([]bool, n)
	oddComps := 0
	for i := 0; i < n; i++ {
		if inA[i] || visitedComp[i] {
			continue
		}
		compSize := 0
		cq := []int{i}
		visitedComp[i] = true
		for len(cq) > 0 {
			u := cq[0]
			cq = cq[1:]
			compSize++
			for _, e := range adj[u] {
				if !inA[e.to] && !visitedComp[e.to] {
					visitedComp[e.to] = true
					cq = append(cq, e.to)
				}
			}
		}
		if compSize%2 == 1 {
			oddComps++
		}
	}

	deficiency := oddComps - barrierCount
	if deficiency < 0 {
		deficiency = 0
	}
	tutteUpperPairs := (n - deficiency) / 2

	// Verify matching validity and build pairings list
	seen := make([]bool, n)
	validOK := true
	pairsCount := 0
	var pairings []BlossomPairItem

	for u := 0; u < n; u++ {
		v := match[u]
		if v == -1 {
			pairings = append(pairings, BlossomPairItem{
				PairLabel:      spec.Hosts[u] + " [UNPAIRED]",
				HostA:          spec.Hosts[u],
				HostB:          "NONE",
				BandwidthGb:    0,
				PairStatus:     "EXPOSED_ODD_COMPONENT",
				ClampedBandPct: 0,
			})
			continue
		}
		if v < 0 || v >= n || match[v] != u || u == v {
			validOK = false
			continue
		}
		if seen[u] || seen[v] {
			continue
		}
		seen[u] = true
		seen[v] = true
		pairsCount++

		bw := 0.0
		lbl := spec.Hosts[u] + " <-> " + spec.Hosts[v]
		foundEdge := false
		for _, e := range adj[u] {
			if e.to == v {
				bw = spec.Links[e.linkIdx].BandwidthGb
				lbl = spec.Links[e.linkIdx].LinkLabel + ": " + spec.Hosts[u] + " <-> " + spec.Hosts[v]
				foundEdge = true
				break
			}
		}
		if !foundEdge {
			validOK = false
		}
		pct := int(math.Round((bw / maxBand) * 100.0))
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		pairings = append(pairings, BlossomPairItem{
			PairLabel:      lbl,
			HostA:          spec.Hosts[u],
			HostB:          spec.Hosts[v],
			BandwidthGb:    bw,
			PairStatus:     "MATCHED_ACTIVE_STANDBY",
			ClampedBandPct: pct,
		})
	}

	pairedHosts := 2 * pairsCount
	exposedHosts := n - pairedHosts
	tutteOK := pairsCount == tutteUpperPairs && exposedHosts == deficiency

	covPct := (float64(pairedHosts) / float64(n)) * 100.0
	ringPct := int(math.Round(covPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_BLOSSOM_PERFECT_FAILOVER_PAIRED"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case !validOK || !tutteOK || covPct+1e-9 < capPct:
		verdict = "VIOLATED_TUTTE_BERGE_DEFICIENCY_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Tutte-Berge barrier |A|=%d -> c_odd(G-A)=%d capped matching at %d pairs (%d/%d=%.1f%% < %.1f%%) on %s.",
			barrierCount, oddComps, pairsCount, pairedHosts, n, covPct, capPct, name)
	case exposedHosts > 0:
		verdict = "WARN_ODD_COMPONENT_EXPOSED_STANDBY"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Edmonds blossom contracted %d odd cycle(s) on %s: %d pairs (%d/%d=%.1f%% >= %.1f%%), %d exposed Tutte node(s).",
			blossomsContracted, name, pairsCount, pairedHosts, n, covPct, capPct, exposedHosts)
	default:
		diag = fmt.Sprintf("Edmonds shrinking-blossom certified perfect 1-factor on %s: %d/%d hosts paired (%d blossom contraction(s), Tutte gap=0).",
			name, pairedHosts, n, blossomsContracted)
	}

	rep := &EdmondsBlossomReport{
		ClusterName:               name,
		Preset:                    spec.Preset,
		HostsCount:                n,
		LinksCount:                len(spec.Links),
		MaxMatchingCardinality:    pairsCount,
		PairedHostsCount:          pairedHosts,
		ExposedHostsCount:         exposedHosts,
		BlossomsContracted:        blossomsContracted,
		AugmentationsApplied:      augmentations,
		GallaiBarrierSetA:         barrierA,
		OddComponentsCount:        oddComps,
		TutteBergeDeficiency:      deficiency,
		TutteBergeUpperBoundPairs: tutteUpperPairs,
		PairedCoveragePct:         covPct,
		MinCoverageCapPct:         capPct,
		ClampedCoverageRingPct:    ringPct,
		ValidDisjointMatchingOK:   validOK,
		TutteBergeEqualityOK:      tutteOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		Pairings:                  pairings,
		Verdict:                   verdict,
		GateBlossomSafe:           gateSafe,
	}
	rep.ProofDigestSHA256 = computeEdmondsBlossomDigest(rep)
	rep.ProofID = "ebl_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func computeGallaiEdmondsEvenSet(n int, adj [][]adjEdge, match []int) []bool {
	inD := make([]bool, n)
	for root := 0; root < n; root++ {
		if match[root] != -1 {
			continue
		}
		used := make([]bool, n)
		p := make([]int, n)
		base := make([]int, n)
		for i := 0; i < n; i++ {
			p[i] = -1
			base[i] = i
		}
		lcaLocal := func(a, b int) int {
			vis := make([]bool, n)
			for {
				a = base[a]
				vis[a] = true
				if match[a] == -1 {
					break
				}
				a = p[match[a]]
			}
			for {
				b = base[b]
				if vis[b] {
					return b
				}
				b = p[match[b]]
			}
		}
		markLocal := func(v, b, children int, blossom []bool) {
			for base[v] != b {
				blossom[base[v]] = true
				blossom[base[match[v]]] = true
				p[v] = children
				children = match[v]
				v = p[match[v]]
			}
		}

		used[root] = true
		q := []int{root}
		for head := 0; head < len(q); head++ {
			v := q[head]
			for _, e := range adj[v] {
				to := e.to
				if base[v] == base[to] || match[v] == to {
					continue
				}
				if to == root || (match[to] != -1 && p[match[to]] != -1) {
					cb := lcaLocal(v, to)
					blossom := make([]bool, n)
					markLocal(v, cb, to, blossom)
					markLocal(to, cb, v, blossom)
					for i := 0; i < n; i++ {
						if blossom[base[i]] {
							base[i] = cb
							if !used[i] {
								used[i] = true
								q = append(q, i)
							}
						}
					}
				} else if p[to] == -1 && match[to] != -1 {
					p[to] = v
					w := match[to]
					if !used[w] {
						used[w] = true
						q = append(q, w)
					}
				}
			}
		}
		for i := 0; i < n; i++ {
			if used[i] {
				inD[i] = true
			}
		}
	}
	return inD
}

func computeEdmondsBlossomDigest(r *EdmondsBlossomReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|verdict=%s|n=%d|m=%d|blos=%d|def=%d|",
		r.ClusterName, r.Preset, r.Verdict, r.HostsCount, r.MaxMatchingCardinality, r.BlossomsContracted, r.TutteBergeDeficiency)
	for _, pr := range r.Pairings {
		fmt.Fprintf(&b, "%s:%s:%.2f|", pr.HostA, pr.HostB, pr.BandwidthGb)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
