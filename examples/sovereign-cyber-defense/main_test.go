package main

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSovereignCyberDefenseGraphAutomataGossipLSMShardingAndVault(t *testing.T) {
	cd, err := NewCyberDefensePlatform()
	if err != nil {
		t.Fatalf("NewCyberDefensePlatform failed: %v", err)
	}

	srv := httptest.NewServer(cd.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/cyber-defense/status")
	if err != nil {
		t.Fatalf("GET /api/cyber-defense/status failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var rep CyberDefenseReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}

	if rep.CypherMatchedThreatNodes != 2 || math.Abs(rep.DijkstraAttackPathWeight-2.5) > 1e-6 || rep.PageRankNodesEvaluated != 3 {
		t.Fatalf("unexpected Graph metrics: %+v", rep)
	}
	if rep.AhoCorasickHits != 4 || rep.SuffixAutomatonLCS != "-zero-dependency-autonomous-" {
		t.Fatalf("unexpected Automata DPI metrics: %+v", rep)
	}
	if rep.PhiHealthyScore >= 1.0 || rep.PhiSuspectScore < 8.0 || !rep.MerkleAntiEntropySynced {
		t.Fatalf("unexpected Gossip / Anti-Entropy metrics: %+v", rep)
	}
	if !rep.LSMSSTableRecovered || !rep.BoundedRingBalanced || rep.HRWRebalanceMoves < 15 {
		t.Fatalf("unexpected LSM / Sharding metrics: %+v", rep)
	}
	if !rep.ShamirThresholdUnsealed || rep.EnvelopeRewrappedVersion != 2 {
		t.Fatalf("unexpected Shamir Vault metrics: %+v", rep)
	}
	if !strings.HasPrefix(rep.ImportMapCSPHash, "'sha256-") {
		t.Fatalf("expected valid ImportMapCSPHash, got %q", rep.ImportMapCSPHash)
	}

	// Verify Radix-Trie Router & Isomorphic View ImportMap SSR
	ssrResp, err := http.Get(srv.URL + "/clusters/SOC-01/threat-graph")
	if err != nil {
		t.Fatalf("GET /clusters/SOC-01/threat-graph failed: %v", err)
	}
	defer ssrResp.Body.Close()
	if ssrResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on SSR route, got %d", ssrResp.StatusCode)
	}
	bodyBytes, _ := io.ReadAll(ssrResp.Body)
	if !strings.Contains(string(bodyBytes), `<script type="importmap">`) || !strings.Contains(string(bodyBytes), `data-cluster="SOC-01"`) {
		t.Fatalf("expected importmap and cluster parameter in SSR HTML, got %s", string(bodyBytes))
	}
}
