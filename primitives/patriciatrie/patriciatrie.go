// Package patriciatrie implements Morrison's (JACM 1968) PATRICIA crit-bit
// path-compressed binary radix trie and IPv4 CIDR Longest-Prefix-Match (LPM)
// routing verifier with zero external or sibling dependencies.
package patriciatrie

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strconv"
	"strings"
)

// PatriciaRouteEntry defines one CIDR prefix route.
type PatriciaRouteEntry struct {
	CIDR       string `json:"cidr"`
	NextHop    string `json:"next_hop"`
	RouteLabel string `json:"route_label"`
}

// PatriciaProbeSpec defines a destination IPv4 address probe for LPM verification.
type PatriciaProbeSpec struct {
	ProbeLabel string `json:"probe_label"`
	DestIP     string `json:"dest_ip"`
}

// PatriciaSpec configures a PATRICIA crit-bit radix routing certification run.
type PatriciaSpec struct {
	TableName      string               `json:"table_name"`
	Preset         string               `json:"preset"`
	Routes         []PatriciaRouteEntry `json:"routes"`
	Probes         []PatriciaProbeSpec  `json:"probes"`
	MaxSplitOpsCap int                  `json:"max_split_ops_cap"`
}

// PatriciaProbeStat records Longest-Prefix-Match telemetry per probe destination.
type PatriciaProbeStat struct {
	ProbeLabel       string `json:"probe_label"`
	DestIPText       string `json:"dest_ip_text"`
	MatchedCIDR      string `json:"matched_cidr"`
	NextHop          string `json:"next_hop"`
	MatchedPrefixLen int    `json:"matched_prefix_len"`
	BitTestsExecuted int    `json:"bit_tests_executed"`
	ClampedDepthPct  int    `json:"clamped_depth_pct"`
}

// PatriciaReport certifies Morrison PATRICIA crit-bit invariants and LPM oracle parity.
type PatriciaReport struct {
	ProofID                    string              `json:"proof_id"`
	TableName                  string              `json:"table_name"`
	Preset                     string              `json:"preset"`
	RoutesCount                int                 `json:"routes_count"`
	InternalBranchNodes        int                 `json:"internal_branch_nodes"`
	MaxCritBitDepth            int                 `json:"max_crit_bit_depth"`
	MaxAllowedDepth40          int                 `json:"max_allowed_depth_40"`
	RadixSplitOps              int                 `json:"radix_split_ops"`
	MaxSplitOpsCap             int                 `json:"max_split_ops_cap"`
	ProbesEvaluated            int                 `json:"probes_evaluated"`
	AvgProbeBitTests           float64             `json:"avg_probe_bit_tests"`
	SplitUtilizationPct        float64             `json:"split_utilization_pct"`
	ClampedSplitRingPct        int                 `json:"clamped_split_ring_pct"`
	StrictCritBitMonotoneOK    bool                `json:"strict_crit_bit_monotone_ok"`
	ZeroUnaryBranchNodesOK     bool                `json:"zero_unary_branch_nodes_ok"`
	LinearOracleLPMAgreementOK bool                `json:"linear_oracle_lpm_agreement_ok"`
	AssuranceScorePct          int                 `json:"assurance_score_pct"`
	Diagnostic                 string              `json:"diagnostic"`
	ProbeStats                 []PatriciaProbeStat `json:"probe_stats"`
	Verdict                    string              `json:"verdict"`
	GatePatriciaSafe           bool                `json:"gate_patricia_safe"`
	ProofDigestSHA256          string              `json:"proof_digest_sha256"`
}

func parseIPv4(s string) (uint32, error) {
	parts := strings.Split(strings.TrimSpace(s), ".")
	if len(parts) != 4 {
		return 0, fmt.Errorf("patriciatrie: invalid IPv4 %q", s)
	}
	var out uint32
	for _, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || v > 255 {
			return 0, fmt.Errorf("patriciatrie: invalid IPv4 octet %q", p)
		}
		out = (out << 8) | uint32(v)
	}
	return out, nil
}

func parseCIDR(cidr string) (maskedIP uint32, plen int, err error) {
	idx := strings.IndexByte(cidr, '/')
	if idx <= 0 {
		return 0, 0, fmt.Errorf("patriciatrie: invalid CIDR %q", cidr)
	}
	ip, err := parseIPv4(cidr[:idx])
	if err != nil {
		return 0, 0, err
	}
	plen, err = strconv.Atoi(strings.TrimSpace(cidr[idx+1:]))
	if err != nil || plen < 0 || plen > 32 {
		return 0, 0, fmt.Errorf("patriciatrie: invalid prefix length in %q", cidr)
	}
	if plen == 0 {
		return 0, 0, nil
	}
	mask := ^uint32(0) << uint(32-plen)
	return ip & mask, plen, nil
}

// critNode implements Morrison's crit-bit tree over 40-bit route descriptors:
// top 32 bits = masked IPv4 prefix, bottom 8 bits = prefix length (0..32).
type critNode struct {
	isInternal bool
	critBit    int // 0..39 from MSB of 40-bit key
	left       *critNode
	right      *critNode
	key40      uint64
	route      PatriciaRouteEntry
	maskedIP   uint32
	prefixLen  int
}

func bitAt40(k uint64, bitIdx int) uint64 {
	return (k >> uint(39-bitIdx)) & 1
}

type CritBitTree struct {
	root          *critNode
	leaves        int
	internalNodes int
	splitOps      int
}

func (t *CritBitTree) Insert(maskedIP uint32, plen int, entry PatriciaRouteEntry) bool {
	key40 := (uint64(maskedIP) << 8) | uint64(plen)
	if t.root == nil {
		t.root = &critNode{
			key40:     key40,
			route:     entry,
			maskedIP:  maskedIP,
			prefixLen: plen,
		}
		t.leaves = 1
		return true
	}

	// Walk down ignoring prefix lengths to find closest leaf
	cur := t.root
	for cur.isInternal {
		if bitAt40(key40, cur.critBit) == 0 {
			cur = cur.left
		} else {
			cur = cur.right
		}
	}
	diff := cur.key40 ^ key40
	if diff == 0 {
		cur.route = entry
		return false
	}
	// Highest differing bit within 40-bit key (MSB = bit 0, LSB = bit 39)
	leadZeros64 := bits.LeadingZeros64(diff)
	newCrit := leadZeros64 - 24 // since key40 uses bits 39..0 (top 24 bits of uint64 are 0)

	newLeaf := &critNode{
		key40:     key40,
		route:     entry,
		maskedIP:  maskedIP,
		prefixLen: plen,
	}
	t.leaves++
	t.internalNodes++
	t.splitOps++

	parentPtr := &t.root
	for (*parentPtr).isInternal && (*parentPtr).critBit < newCrit {
		if bitAt40(key40, (*parentPtr).critBit) == 0 {
			parentPtr = &(*parentPtr).left
		} else {
			parentPtr = &(*parentPtr).right
		}
	}
	branch := &critNode{
		isInternal: true,
		critBit:    newCrit,
	}
	if bitAt40(key40, newCrit) == 0 {
		branch.left = newLeaf
		branch.right = *parentPtr
	} else {
		branch.left = *parentPtr
		branch.right = newLeaf
	}
	*parentPtr = branch
	return true
}

func (t *CritBitTree) verify(n *critNode, parentCrit int, depth int) (monotoneOK bool, noUnaryOK bool, maxDepth int, internalCnt int, leafCnt int) {
	if n == nil {
		return true, true, depth, 0, 0
	}
	if !n.isInternal {
		return true, true, depth, 0, 1
	}
	if n.left == nil || n.right == nil {
		return false, false, depth, 1, 0
	}
	mOK := n.critBit > parentCrit && n.critBit >= 0 && n.critBit < 40
	lm, lu, ld, li, ll := t.verify(n.left, n.critBit, depth+1)
	rm, ru, rd, ri, rl := t.verify(n.right, n.critBit, depth+1)
	return mOK && lm && rm, lu && ru, max(ld, rd), 1 + li + ri, ll + rl
}

// radixPrefixNode implements compressed binary prefix trie for O(W) IPv4 Longest-Prefix-Match.
type radixPrefixNode struct {
	prefixBits uint32
	prefixLen  int
	hasRoute   bool
	route      PatriciaRouteEntry
	children   [2]*radixPrefixNode
}

func bitAt32(ip uint32, pos int) int {
	return int((ip >> uint(31-pos)) & 1)
}

func commonPrefixBits32(a uint32, aLen int, b uint32, bLen int) int {
	limit := min(aLen, bLen)
	if limit == 0 {
		return 0
	}
	xor := a ^ b
	lz := bits.LeadingZeros32(xor)
	if lz > limit {
		return limit
	}
	return lz
}

type CompressedLPMTrie struct {
	root *radixPrefixNode
}

func (tr *CompressedLPMTrie) Insert(maskedIP uint32, plen int, entry PatriciaRouteEntry) {
	if tr.root == nil {
		tr.root = &radixPrefixNode{}
	}
	if plen == 0 {
		tr.root.hasRoute = true
		tr.root.route = entry
		return
	}
	cur := tr.root
	for {
		dir := bitAt32(maskedIP, cur.prefixLen)
		child := cur.children[dir]
		if child == nil {
			cur.children[dir] = &radixPrefixNode{
				prefixBits: maskedIP,
				prefixLen:  plen,
				hasRoute:   true,
				route:      entry,
			}
			return
		}
		lcp := commonPrefixBits32(maskedIP, plen, child.prefixBits, child.prefixLen)
		if lcp == child.prefixLen {
			if lcp == plen {
				child.hasRoute = true
				child.route = entry
				return
			}
			cur = child
			continue
		}
		// Split compressed edge at lcp
		midMask := uint32(0)
		if lcp > 0 {
			midMask = ^uint32(0) << uint(32-lcp)
		}
		mid := &radixPrefixNode{
			prefixBits: maskedIP & midMask,
			prefixLen:  lcp,
		}
		childDir := bitAt32(child.prefixBits, lcp)
		mid.children[childDir] = child
		if lcp == plen {
			mid.hasRoute = true
			mid.route = entry
		} else {
			newDir := bitAt32(maskedIP, lcp)
			mid.children[newDir] = &radixPrefixNode{
				prefixBits: maskedIP,
				prefixLen:  plen,
				hasRoute:   true,
				route:      entry,
			}
		}
		cur.children[dir] = mid
		return
	}
}

func (tr *CompressedLPMTrie) LongestPrefixMatch(ip uint32) (best PatriciaRouteEntry, bestLen int, matched bool, bitTests int) {
	if tr.root == nil {
		return PatriciaRouteEntry{}, -1, false, 0
	}
	cur := tr.root
	if cur.hasRoute {
		best = cur.route
		bestLen = 0
		matched = true
	}
	for cur.prefixLen < 32 {
		bitTests++
		dir := bitAt32(ip, cur.prefixLen)
		child := cur.children[dir]
		if child == nil {
			break
		}
		lcp := commonPrefixBits32(ip, 32, child.prefixBits, child.prefixLen)
		if lcp < child.prefixLen {
			break
		}
		if child.hasRoute {
			best = child.route
			bestLen = child.prefixLen
			matched = true
		}
		cur = child
	}
	return best, bestLen, matched, bitTests
}

// PresetPatriciaSpec returns deterministic PATRICIA crit-bit CIDR routing scenarios.
func PresetPatriciaSpec(preset, tableName string) PatriciaSpec {
	name := strings.TrimSpace(tableName)
	if name == "" {
		name = "patricia-critbit-v64"
	}
	baseProbes := []PatriciaProbeSpec{
		{ProbeLabel: "iad-edge-ingress", DestIP: "10.24.8.42"},
		{ProbeLabel: "fra-mesh-gateway", DestIP: "10.48.192.17"},
		{ProbeLabel: "nrt-replica-vip", DestIP: "172.20.14.9"},
		{ProbeLabel: "fallback-transit", DestIP: "198.51.100.77"},
	}

	switch strings.TrimSpace(preset) {
	case "deep_nested_cidr_split_near_cap_warn", "depth_warn":
		routes := []PatriciaRouteEntry{
			{CIDR: "0.0.0.0/0", NextHop: "gw-default-transit", RouteLabel: "default-wan"},
			{CIDR: "10.0.0.0/8", NextHop: "gw-corp-core", RouteLabel: "corp-supernet"},
			{CIDR: "10.24.0.0/16", NextHop: "gw-iad-agg", RouteLabel: "iad-agg"},
			{CIDR: "10.24.8.0/24", NextHop: "gw-iad-rack08", RouteLabel: "iad-rack08"},
			{CIDR: "10.48.0.0/16", NextHop: "gw-fra-agg", RouteLabel: "fra-agg"},
			{CIDR: "10.48.192.0/24", NextHop: "gw-fra-rack12", RouteLabel: "fra-rack12"},
			{CIDR: "172.20.0.0/16", NextHop: "gw-nrt-agg", RouteLabel: "nrt-agg"},
			{CIDR: "172.20.14.0/24", NextHop: "gw-nrt-rack14", RouteLabel: "nrt-rack14"},
		}
		for i := 1; i <= 34; i++ {
			routes = append(routes, PatriciaRouteEntry{
				CIDR:       fmt.Sprintf("10.100.%d.0/24", i),
				NextHop:    fmt.Sprintf("gw-spoke-%02d", i),
				RouteLabel: fmt.Sprintf("spoke-cidr-%02d", i),
			})
		}
		return PatriciaSpec{
			TableName:      name,
			Preset:         "deep_nested_cidr_split_near_cap_warn",
			Routes:         routes,
			Probes:         baseProbes,
			MaxSplitOpsCap: 50,
		}
	case "excessive_prefix_split_budget_breach", "split_breach":
		routes := []PatriciaRouteEntry{
			{CIDR: "0.0.0.0/0", NextHop: "gw-default-transit", RouteLabel: "default-wan"},
			{CIDR: "10.24.8.0/24", NextHop: "gw-iad-rack08", RouteLabel: "iad-rack08"},
			{CIDR: "10.48.192.0/24", NextHop: "gw-fra-rack12", RouteLabel: "fra-rack12"},
			{CIDR: "172.20.14.0/24", NextHop: "gw-nrt-rack14", RouteLabel: "nrt-rack14"},
		}
		for i := 1; i <= 52; i++ {
			routes = append(routes, PatriciaRouteEntry{
				CIDR:       fmt.Sprintf("10.200.%d.0/24", i),
				NextHop:    fmt.Sprintf("gw-churn-%02d", i),
				RouteLabel: fmt.Sprintf("churn-cidr-%02d", i),
			})
		}
		return PatriciaSpec{
			TableName:      name,
			Preset:         "excessive_prefix_split_budget_breach",
			Routes:         routes,
			Probes:         baseProbes,
			MaxSplitOpsCap: 40,
		}
	default:
		routes := []PatriciaRouteEntry{
			{CIDR: "0.0.0.0/0", NextHop: "gw-default-transit", RouteLabel: "default-wan"},
			{CIDR: "10.0.0.0/8", NextHop: "gw-backbone-10", RouteLabel: "backbone-10"},
			{CIDR: "10.24.0.0/16", NextHop: "gw-iad-core", RouteLabel: "iad-core"},
			{CIDR: "10.24.8.0/24", NextHop: "gw-iad-pod08", RouteLabel: "iad-pod08"},
			{CIDR: "10.24.8.32/28", NextHop: "gw-iad-vip-slot", RouteLabel: "iad-vip-slot"},
			{CIDR: "10.48.0.0/16", NextHop: "gw-fra-core", RouteLabel: "fra-core"},
			{CIDR: "10.48.192.0/20", NextHop: "gw-fra-zone-c", RouteLabel: "fra-zone-c"},
			{CIDR: "10.48.192.0/25", NextHop: "gw-fra-mesh-192", RouteLabel: "fra-mesh-192"},
			{CIDR: "172.16.0.0/12", NextHop: "gw-apac-super", RouteLabel: "apac-super"},
			{CIDR: "172.20.0.0/16", NextHop: "gw-nrt-core", RouteLabel: "nrt-core"},
			{CIDR: "172.20.14.0/24", NextHop: "gw-nrt-pod14", RouteLabel: "nrt-pod14"},
			{CIDR: "192.168.0.0/16", NextHop: "gw-mgmt-lan", RouteLabel: "mgmt-lan"},
		}
		for i := 1; i <= 12; i++ {
			routes = append(routes, PatriciaRouteEntry{
				CIDR:       fmt.Sprintf("10.80.%d.0/24", i),
				NextHop:    fmt.Sprintf("gw-pop-%02d", i),
				RouteLabel: fmt.Sprintf("pop-edge-%02d", i),
			})
		}
		return PatriciaSpec{
			TableName:      name,
			Preset:         "certified_patricia_critbit_lpm_optimal",
			Routes:         routes,
			Probes:         baseProbes,
			MaxSplitOpsCap: 80,
		}
	}
}

// CertifyPatriciaTrie builds both Morrison's crit-bit tree and compressed LPM radix trie,
// verifying zero unary branch nodes, strict crit-bit monotonicity, and LPM oracle parity.
func CertifyPatriciaTrie(spec PatriciaSpec) (*PatriciaReport, error) {
	name := strings.TrimSpace(spec.TableName)
	if name == "" {
		name = "patricia-critbit-v64"
	}
	if len(spec.Routes) < 2 {
		return nil, errors.New("patriciatrie: at least 2 routes are required")
	}
	splitCap := spec.MaxSplitOpsCap
	if splitCap <= 0 {
		splitCap = 80
	}

	type parsedRoute struct {
		masked uint32
		plen   int
		entry  PatriciaRouteEntry
	}
	var parsed []parsedRoute
	var cb CritBitTree
	var lpm CompressedLPMTrie

	for _, r := range spec.Routes {
		mIP, plen, err := parseCIDR(r.CIDR)
		if err != nil {
			return nil, err
		}
		if cb.Insert(mIP, plen, r) {
			parsed = append(parsed, parsedRoute{masked: mIP, plen: plen, entry: r})
		}
		lpm.Insert(mIP, plen, r)
	}

	monotoneOK, noUnaryOK, maxDepth, intCnt, leafCnt := cb.verify(cb.root, -1, 0)
	if leafCnt != len(parsed) || intCnt != len(parsed)-1 {
		noUnaryOK = false
	}

	linearLPM := func(ip uint32) (PatriciaRouteEntry, int, bool) {
		bestLen := -1
		var best PatriciaRouteEntry
		for _, pr := range parsed {
			var mask uint32
			if pr.plen > 0 {
				mask = ^uint32(0) << uint(32-pr.plen)
			}
			if (ip&mask) == pr.masked && pr.plen > bestLen {
				bestLen = pr.plen
				best = pr.entry
			}
		}
		return best, bestLen, bestLen >= 0
	}

	probes := spec.Probes
	if len(probes) == 0 {
		probes = []PatriciaProbeSpec{{ProbeLabel: "default-probe", DestIP: "10.24.8.42"}}
	}
	oracleOK := true
	totalBitTests := 0
	probeStats := make([]PatriciaProbeStat, 0, len(probes))
	for _, p := range probes {
		ip, err := parseIPv4(p.DestIP)
		if err != nil {
			return nil, err
		}
		gotRoute, gotLen, gotMatched, tests := lpm.LongestPrefixMatch(ip)
		wantRoute, wantLen, wantMatched := linearLPM(ip)
		if gotMatched != wantMatched || gotLen != wantLen || gotRoute.CIDR != wantRoute.CIDR || gotRoute.NextHop != wantRoute.NextHop || tests > 32 {
			oracleOK = false
		}
		totalBitTests += tests
		depthPct := min(100, max(10, int(math.Round((float64(tests)/16.0)*100.0))))
		probeStats = append(probeStats, PatriciaProbeStat{
			ProbeLabel:       p.ProbeLabel,
			DestIPText:       p.DestIP,
			MatchedCIDR:      gotRoute.CIDR,
			NextHop:          gotRoute.NextHop,
			MatchedPrefixLen: gotLen,
			BitTestsExecuted: tests,
			ClampedDepthPct:  depthPct,
		})
	}

	avgTests := math.Round((float64(totalBitTests)/float64(max(1, len(probeStats))))*100.0) / 100.0
	splitUtil := math.Round((float64(cb.splitOps)/float64(splitCap))*1000.0) / 10.0
	clampedRing := min(100, max(0, int(math.Round(splitUtil))))

	verdict := "CERTIFIED_PATRICIA_CRITBIT_LPM_OPTIMAL"
	gateSafe := true
	assurance := 100
	if !monotoneOK || !noUnaryOK || !oracleOK || maxDepth > 40 || cb.splitOps > splitCap {
		verdict = "BREACH_PATRICIA_SPLIT_BUDGET_EXCEEDED"
		gateSafe = false
		assurance = 25
	} else if splitUtil >= 70.0 {
		verdict = "WARN_PATRICIA_BITTEST_DEPTH_NEAR_CAP"
		gateSafe = true
		assurance = 85
	}

	canon := fmt.Sprintf("patriciatrie:v1|name=%s|preset=%s|routes=%d|internal=%d|depth=%d|splits=%d/%d|avgtests=%.2f|verdict=%s",
		name, spec.Preset, len(parsed), intCnt, maxDepth, cb.splitOps, splitCap, avgTests, verdict)
	sum := sha256.Sum256([]byte(canon))
	digestHex := hex.EncodeToString(sum[:])

	diag := fmt.Sprintf("PATRICIA Crit-Bit %s on %s: routes=%d, internal=%d (zero unary=%v), maxDepth=%d<=40, splits=%d/%d, avg LPM=%.2f bit tests.",
		verdict, name, len(parsed), intCnt, noUnaryOK, maxDepth, cb.splitOps, splitCap, avgTests)

	return &PatriciaReport{
		ProofID:                    "pat_" + digestHex[:12],
		TableName:                  name,
		Preset:                     spec.Preset,
		RoutesCount:                len(parsed),
		InternalBranchNodes:        intCnt,
		MaxCritBitDepth:            maxDepth,
		MaxAllowedDepth40:          40,
		RadixSplitOps:              cb.splitOps,
		MaxSplitOpsCap:             splitCap,
		ProbesEvaluated:            len(probeStats),
		AvgProbeBitTests:           avgTests,
		SplitUtilizationPct:        splitUtil,
		ClampedSplitRingPct:        clampedRing,
		StrictCritBitMonotoneOK:    monotoneOK,
		ZeroUnaryBranchNodesOK:     noUnaryOK,
		LinearOracleLPMAgreementOK: oracleOK,
		AssuranceScorePct:          assurance,
		Diagnostic:                 diag,
		ProbeStats:                 probeStats,
		Verdict:                    verdict,
		GatePatriciaSafe:           gateSafe,
		ProofDigestSHA256:          digestHex,
	}, nil
}
