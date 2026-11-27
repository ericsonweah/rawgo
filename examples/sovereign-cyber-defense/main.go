package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/automata"
	"github.com/ericsonweah/rawgo/primitives/gossip"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/lsm"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sharding"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// CyberDefenseReport summarizes a full verification pass across all 8 Cyber-Defense & Storage primitives.
type CyberDefenseReport struct {
	ClusterID                string  `json:"cluster_id"`
	CypherMatchedThreatNodes int     `json:"cypher_matched_threat_nodes"`
	DijkstraAttackPathWeight float64 `json:"dijkstra_attack_path_weight"`
	PageRankNodesEvaluated   int     `json:"pagerank_nodes_evaluated"`
	AhoCorasickHits          int     `json:"aho_corasick_hits"`
	SuffixAutomatonLCS       string  `json:"suffix_automaton_lcs"`
	PhiHealthyScore          float64 `json:"phi_healthy_score"`
	PhiSuspectScore          float64 `json:"phi_suspect_score"`
	MerkleAntiEntropySynced  bool    `json:"merkle_anti_entropy_synced"`
	LSMSSTableRecovered      bool    `json:"lsm_sstable_recovered"`
	BoundedRingBalanced      bool    `json:"bounded_ring_balanced"`
	HRWRebalanceMoves        int     `json:"hrw_rebalance_moves"`
	ShamirThresholdUnsealed  bool    `json:"shamir_threshold_unsealed"`
	EnvelopeRewrappedVersion int     `json:"envelope_rewrapped_version"`
	ImportMapCSPHash         string  `json:"import_map_csp_hash"`
}

// CyberDefensePlatform coordinates the 8 RawGo primitives for global threat-intelligence & Shamir KMS.
type CyberDefensePlatform struct {
	mu         sync.RWMutex
	clusterID  string
	rt         *router.Router
	lastReport CyberDefenseReport
	scanCount  int
}

// NewCyberDefensePlatform initializes the Global Threat-Intelligence Graph, LSM Storage & Shamir KMS Mesh.
func NewCyberDefensePlatform() (*CyberDefensePlatform, error) {
	cd := &CyberDefensePlatform{
		clusterID: "CYBER-DEFENSE-SOC-GLOBAL-01",
	}
	if _, err := cd.ExecuteDefenseCycle(context.Background()); err != nil {
		return nil, err
	}
	cd.setupRouter()
	return cd, nil
}

// ExecuteDefenseCycle runs an end-to-end verification across all 8 Cyber-Defense & Storage primitives.
func (cd *CyberDefensePlatform) ExecuteDefenseCycle(ctx context.Context) (CyberDefenseReport, error) {
	cd.mu.Lock()
	defer cd.mu.Unlock()
	cd.scanCount++

	// 1. Property Graph Engine: Cypher Pattern Matching, Dijkstra Shortest Attack Path & PageRank (primitives/graph)
	gEng := graph.NewEngine()
	nodes := []graph.Node{
		{ID: "h-edge", Labels: []string{"Host", "Ingress"}, Properties: map[string]any{"name": "EdgeGateway", "risk": 95}},
		{ID: "h-bastion", Labels: []string{"Host", "Pivot"}, Properties: map[string]any{"name": "BastionJump", "risk": 84}},
		{ID: "h-vault", Labels: []string{"Host", "Core"}, Properties: map[string]any{"name": "CrownVault", "risk": 99}},
	}
	for _, n := range nodes {
		if _, err := gEng.UpsertNode(n); err != nil {
			return CyberDefenseReport{}, fmt.Errorf("graph upsert node: %w", err)
		}
	}
	edges := []graph.Edge{
		{From: "h-edge", To: "h-bastion", Type: "LATERAL", Weight: 1.0},
		{From: "h-bastion", To: "h-vault", Type: "LATERAL", Weight: 1.5},
		{From: "h-edge", To: "h-vault", Type: "LATERAL", Weight: 10.0},
	}
	for _, e := range edges {
		if _, err := gEng.UpsertEdge(e); err != nil {
			return CyberDefenseReport{}, fmt.Errorf("graph upsert edge: %w", err)
		}
	}
	cypherRes, err := gEng.ExecuteCypher(ctx, `MATCH (a:Host {name: "EdgeGateway"})-[:LATERAL*1..2]->(b:Host) WHERE b.risk >= 80 AND a.id <> b.id RETURN a.id, b.id, b.name ORDER BY b.risk DESC LIMIT 5`)
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("graph cypher: %w", err)
	}
	dijkstraPath, err := gEng.ShortestPathDijkstra("h-edge", "h-vault", "LATERAL")
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("graph dijkstra: %w", err)
	}
	ranks := gEng.PageRank(graph.PageRankOptions{DampingFactor: 0.85, MaxIterations: 100, Tolerance: 1e-7})

	// 2. Deep Packet Inspection: Aho-Corasick Multi-Pattern Trie & Suffix Automaton LCS (primitives/automata)
	ac := automata.BuildAhoCorasick([]string{"he", "she", "his", "hers"})
	acMatches := ac.Scan("ahishers")
	sam := automata.BuildSuffixAutomaton("rawgo-zero-dependency-autonomous-engine")
	lcsStr, _ := sam.LongestCommonSubstring("high-speed-zero-dependency-autonomous-runtime")

	// 3. Epidemic Gossip: Hayashibara Phi-Accrual Detector, SWIM Refutation & Merkle Anti-Entropy (primitives/gossip)
	phiDet := gossip.NewPhiAccrualDetector(20, 10.0)
	for i := int64(0); i <= 10; i++ {
		phiDet.RecordHeartbeat("sensor-eu-1", i*100)
	}
	phiHealthy := phiDet.Phi("sensor-eu-1", 1050)
	phiSuspect := phiDet.Phi("sensor-eu-1", 1800)

	ae1 := gossip.NewAntiEntropyStore("soc-node-a")
	ae2 := gossip.NewAntiEntropyStore("soc-node-b")
	ae1.Put("ioc:ip:198.51.100.7", "block-v2", 200)
	ae2.Put("ioc:ip:198.51.100.7", "block-v1", 100)
	ae2.Put("ioc:domain:c2.example", "sinkhole-v1", 300)
	diffBuckets := ae1.DiffBuckets(ae2.ComputeDigest())
	ae1.Merge(ae2.EntriesForBuckets(diffBuckets))
	ae2.Merge(ae1.EntriesForBuckets(diffBuckets))
	merkleSynced := ae1.ComputeDigest().RootHash == ae2.ComputeDigest().RootHash

	// 4. Log-Structured Merge-Tree Storage Engine with Bloom Filters & WAL Recovery (primitives/lsm)
	tmpDir, err := os.MkdirTemp("", "rawgo-cyber-lsm-*")
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("lsm tempdir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	lsmEng, err := lsm.Open(lsm.Options{
		Dir:                    tmpDir,
		MemTableFlushThreshold: 1024,
		BlockKeys:              8,
		BloomBitsPerKey:        12,
		L0CompactionTrigger:    3,
		MaxLevels:              4,
	})
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("lsm open: %w", err)
	}
	for i := 0; i < 40; i++ {
		_ = lsmEng.Put([]byte(fmt.Sprintf("ioc:2026:%04d", i)), []byte("quarantined"))
	}
	_ = lsmEng.Put([]byte("wal:ioc:critical"), []byte("active-mitigation"))
	_ = lsmEng.Close()

	lsmReopen, err := lsm.Open(lsm.Options{
		Dir:                    tmpDir,
		MemTableFlushThreshold: 1024,
		BlockKeys:              8,
		BloomBitsPerKey:        12,
		L0CompactionTrigger:    3,
		MaxLevels:              4,
	})
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("lsm reopen: %w", err)
	}
	gotWAL, walFound, _ := lsmReopen.Get([]byte("wal:ioc:critical"))
	_ = lsmReopen.Close()
	lsmOK := walFound && string(gotWAL) == "active-mitigation"

	// 5. Bounded-Load Consistent Hashing & Rendezvous HRW Sharding (primitives/sharding)
	ring := sharding.NewConsistentRing(64)
	ring.AddNode("soc-shard-a")
	ring.AddNode("soc-shard-b")
	ring.AddNode("soc-shard-c")
	loads := map[string]int{"soc-shard-a": 0, "soc-shard-b": 0, "soc-shard-c": 0}
	for i := 0; i < 30; i++ {
		n := ring.LocateBounded("hot-ddos-flow", loads, 0.25)
		loads[n]++
	}
	balanced := loads["soc-shard-a"] > 0 && loads["soc-shard-b"] > 0 && loads["soc-shard-c"] > 0
	moves := sharding.PlanRebalance(100, []string{"s1", "s2", "s3"}, []string{"s1", "s2", "s3", "s4"})

	// 6. Shamir GF(2^8) Threshold KMS Vault & Envelope Rewrapping (primitives/vault)
	v := vault.New()
	shares, err := v.Initialize(3, 5)
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("vault init: %w", err)
	}
	_, _ = v.CreateKey("threat-intel-kek")
	v.Seal()
	_, _, _ = v.SubmitUnsealShare(shares[0])
	_, _, _ = v.SubmitUnsealShare(shares[2])
	unsealed, _, err := v.SubmitUnsealShare(shares[4])
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("vault unseal: %w", err)
	}
	aad := []byte("soc:global|classification:tlp-red")
	secretIOC := []byte(`{"apt_group":"UNC-2026","c2":"198.51.100.7"}`)
	envV1, err := v.EncryptEnvelope("threat-intel-kek", secretIOC, aad)
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("vault encrypt: %w", err)
	}
	_, _ = v.RotateKey("threat-intel-kek")
	envV2, err := v.RewrapEnvelope(envV1)
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("vault rewrap: %w", err)
	}
	decV2, err := v.DecryptEnvelope(envV2, aad)
	if err != nil {
		return CyberDefenseReport{}, fmt.Errorf("vault decrypt: %w", err)
	}

	report := CyberDefenseReport{
		ClusterID:                cd.clusterID,
		CypherMatchedThreatNodes: len(cypherRes.Rows),
		DijkstraAttackPathWeight: dijkstraPath.TotalWeight,
		PageRankNodesEvaluated:   len(ranks),
		AhoCorasickHits:          len(acMatches),
		SuffixAutomatonLCS:       lcsStr,
		PhiHealthyScore:          phiHealthy,
		PhiSuspectScore:          phiSuspect,
		MerkleAntiEntropySynced:  merkleSynced,
		LSMSSTableRecovered:      lsmOK,
		BoundedRingBalanced:      balanced,
		HRWRebalanceMoves:        len(moves),
		ShamirThresholdUnsealed:  unsealed && bytes.Equal(decV2, secretIOC),
		EnvelopeRewrappedVersion: envV2.KeyVersion,
		ImportMapCSPHash:         view.FrontendImportMapCSPHash("/_frontend"),
	}
	cd.lastReport = report
	return report, nil
}

func (cd *CyberDefensePlatform) setupRouter() {
	rt := router.New()

	rt.Get("/api/cyber-defense/status", func(w http.ResponseWriter, r *http.Request) {
		cd.mu.RLock()
		rep := cd.lastReport
		cd.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Get("/clusters/:clusterId/:panel", func(w http.ResponseWriter, r *http.Request) {
		clusterID := router.Param(r, "clusterId")
		panel := router.Param(r, "panel")
		cd.mu.RLock()
		rep := cd.lastReport
		cd.mu.RUnlock()

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html><head>%s</head><body><section data-cluster=%q data-panel=%q><h1>Cyber Defense [%s]</h1><p>Cypher Hits: %d | AC Matches: %d | Shamir Unsealed: %v</p></section></body></html>`,
			view.FrontendImportMap("/_frontend"), clusterID, panel, panel,
			rep.CypherMatchedThreatNodes, rep.AhoCorasickHits, rep.ShamirThresholdUnsealed)
	})

	rt.MustCompile()
	cd.rt = rt
}

// Handler returns the compiled Radix-Trie HTTP router for the Global Cyber-Defense platform.
func (cd *CyberDefensePlatform) Handler() http.Handler {
	return cd.rt
}

func main() {
	cd, err := NewCyberDefensePlatform()
	if err != nil {
		panic(err)
	}
	r := cd.lastReport
	fmt.Printf("=== RawGo Global Threat-Intelligence Graph, LSM Storage & Shamir KMS Mesh (%s) ===\n", r.ClusterID)
	fmt.Printf("[Graph/DPI]   Cypher Threats: %d | Dijkstra Path: %.1f | Aho-Corasick: %d | SAM LCS: %q\n",
		r.CypherMatchedThreatNodes, r.DijkstraAttackPathWeight, r.AhoCorasickHits, r.SuffixAutomatonLCS)
	fmt.Printf("[Gossip/LSM]  Phi Healthy=%.2f Suspect=%.2f | Merkle Synced=%v | LSM WAL Recovered=%v\n",
		r.PhiHealthyScore, r.PhiSuspectScore, r.MerkleAntiEntropySynced, r.LSMSSTableRecovered)
	fmt.Printf("[Shard/Vault] Bounded Ring=%v (HRW Moves=%d) | Shamir 3-of-5 Unsealed=%v (Envelope KEK v%d)\n",
		r.BoundedRingBalanced, r.HRWRebalanceMoves, r.ShamirThresholdUnsealed, r.EnvelopeRewrappedVersion)
}
