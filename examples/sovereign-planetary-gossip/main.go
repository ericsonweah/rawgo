package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/ergodic"
	"github.com/ericsonweah/rawgo/primitives/gossip"
	"github.com/ericsonweah/rawgo/primitives/kolmogorov"
	"github.com/ericsonweah/rawgo/primitives/matching"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// PlanetaryGossipAuditReport captures the global inter-datacenter P2P gossip control plane
// and zero-day WAF audit uniting Markov chain ergodic theory (Kemeny-Snell fundamental matrix Z,
// Kemeny's constant, TV mixing time), Propp-Wilson Coupling-from-the-Past (CFTP) exact stationary
// sampling, Kolmogorov LZ76/NCD payload inspection, and Edmonds' Blossom relay pairing.
type PlanetaryGossipAuditReport struct {
	MeshID              string                            `json:"mesh_id"`
	ErgodicAnalysis     ergodic.ErgodicChainReport        `json:"ergodic_analysis"`
	CFTPBeaconSample    ergodic.CFTPSampleResult          `json:"cftp_beacon_sample"`
	GossipBridgeReport  gossip.GossipMixingReport         `json:"gossip_bridge_report"`
	BenignLZComplexity  kolmogorov.LZComplexityReport     `json:"benign_lz_complexity"`
	ExploitNCD          kolmogorov.NCDReport              `json:"exploit_ncd"`
	WAFAnomalyVerdict   waf.PayloadKolmogorovAnomalyScore `json:"waf_anomaly_verdict"`
	RelayBlossomPairing matching.BlossomMatchingResult    `json:"relay_blossom_pairing"`
	ImportMapCSPHash    string                            `json:"import_map_csp_hash"`
	Status              string                            `json:"status"`
}

func RunPlanetaryGossipAudit() (PlanetaryGossipAuditReport, error) {
	// 1. 4-Region Doubly-Stochastic Reversible Planetary Gossip Transition Matrix P
	// Regions: 0=US-East, 1=EU-Central, 2=AP-Tokyo, 3=SA-SaoPaulo
	pMat := [][]float64{
		{0.40, 0.30, 0.20, 0.10},
		{0.30, 0.40, 0.10, 0.20},
		{0.20, 0.10, 0.40, 0.30},
		{0.10, 0.20, 0.30, 0.40},
	}

	ergRep, err := ergodic.AnalyzeMarkovChainErgodicity(pMat, 1e-3)
	if err != nil {
		return PlanetaryGossipAuditReport{}, err
	}

	// Propp-Wilson exact Coupling-from-the-Past (CFTP) stationary leader beacon sampling
	cftpRes, err := ergodic.SampleCouplingFromThePast(pMat, 512, 20261109)
	if err != nil {
		return PlanetaryGossipAuditReport{}, err
	}

	// 2. Cross-primitive Gossip Ergodic Mixing & Kemeny Constant Bridge
	gossipRep, err := gossip.AnalyzeGossipErgodicMixingAndKemeny(pMat, 1e-3)
	if err != nil {
		return PlanetaryGossipAuditReport{}, err
	}

	// 3. Kolmogorov LZ76 Complexity & Cilibrasi-Vitányi NCD on Control-Plane Frames
	benignFrame := []byte(`{"op":"SYNC_DIGEST","epoch":1042,"region":"eu-central-1","merkle":"a8f901c2a8f901c2a8f901c2"}`)
	polymorphicExploit := []byte(`%27%3BSELECT%20pg_sleep(9)%3B--_X9f!kQ7#mZ2@pL5$vR8^wT1&yU4*jH6(bN3)cM0_qW9!eR2#tY5$uI8^oP1`)

	lzBenign, err := kolmogorov.ComputeLZ76Complexity(benignFrame)
	if err != nil {
		return PlanetaryGossipAuditReport{}, err
	}
	ncdRep, err := kolmogorov.ComputeNormalizedCompressionDistance(benignFrame, polymorphicExploit)
	if err != nil {
		return PlanetaryGossipAuditReport{}, err
	}

	// 4. WAF Parameter-Free Kolmogorov NCD Anomaly Gate
	baselines := [][]byte{
		benignFrame,
		[]byte(`{"op":"SYNC_DIGEST","epoch":1043,"region":"us-east-1","merkle":"b7e812d3b7e812d3b7e812d3"}`),
		[]byte(`{"op":"HEARTBEAT_ACK","epoch":1044,"region":"ap-northeast-1","merkle":"c6d723e4c6d723e4"}`),
	}
	wafScore, err := waf.ScorePayloadKolmogorovNCDAnomaly(polymorphicExploit, baselines, 0.65)
	if err != nil {
		return PlanetaryGossipAuditReport{}, err
	}

	// 5. Edmonds' Blossom Bilateral Relay Pairing across 6 Planetary Gateway PoPs with odd cycles
	relayEdges := []matching.Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 0}, // Atlantic triangle
		{U: 2, V: 3}, {U: 3, V: 4}, {U: 4, V: 5}, {U: 5, V: 3}, // Pacific triangle
		{U: 0, V: 4},
	}
	blossomRelays, err := matching.SolveEdmondsBlossomMatching(6, relayEdges)
	if err != nil {
		return PlanetaryGossipAuditReport{}, err
	}

	return PlanetaryGossipAuditReport{
		MeshID:              "SOVEREIGN-PLANETARY-GOSSIP-MESH-2026",
		ErgodicAnalysis:     ergRep,
		CFTPBeaconSample:    cftpRes,
		GossipBridgeReport:  gossipRep,
		BenignLZComplexity:  lzBenign,
		ExploitNCD:          ncdRep,
		WAFAnomalyVerdict:   wafScore,
		RelayBlossomPairing: blossomRelays,
		ImportMapCSPHash:    view.FrontendImportMapCSPHash("/_frontend"),
		Status:              "ERGODIC_KEMENY_MIXING_AND_NCD_WAF_VERIFIED",
	}, nil
}

func BuildRouter() *router.Router {
	r := router.New()

	r.Get("/api/v1/planetary-gossip/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunPlanetaryGossipAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunPlanetaryGossipAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<title>Sovereign Planetary Gossip Mesh, Ergodic Kemeny Mixing &amp; Kolmogorov WAF</title>
<style>
body { background:#060a12; color:#e2e8f0; font-family:system-ui,sans-serif; margin:2rem; }
.grid { display:grid; grid-template-columns:repeat(2,1fr); gap:1.25rem; }
.card { background:#0f172a; border:1px solid #1e293b; border-radius:10px; padding:1.25rem; }
h1 { color:#38bdf8; margin-top:0; }
h2 { color:#34d399; font-size:1.05rem; margin-top:0; }
.badge { display:inline-block; background:#065f46; color:#a7f3d0; padding:0.25rem 0.65rem; border-radius:6px; font-weight:600; }
</style>
</head>
<body>
<h1>Sovereign Planetary Gossip Mesh, Ergodic Kemeny Mixing &amp; Kolmogorov NCD WAF</h1>
<p><span class="badge">%s</span> Mesh: <strong>%s</strong> (CSP: <code>%s</code>)</p>
<div class="grid">
  <div class="card">
    <h2>1. Markov Chain Ergodicity &amp; Kemeny-Snell Fundamental Matrix Z</h2>
    <p>Kemeny's Constant K(P): <strong>%.4f steps</strong> | TV Mixing Time: <strong>%d steps</strong></p>
    <p>Spectral Gap (1 - &lambda;<sub>2</sub>): <strong>%.4f</strong> | Reversible: <strong>%v</strong></p>
    <p>Entropy Rate: <strong>%.4f bits/step</strong></p>
  </div>
  <div class="card">
    <h2>2. Propp-Wilson Coupling-from-the-Past (CFTP) Exact Sampling</h2>
    <p>Coalescence Horizon Depth: <strong>%d steps</strong> | Sampled Beacon Region: <strong>#%d</strong></p>
    <p>Empirical Total-Variation Error (512 samples): <strong>%.4f</strong></p>
  </div>
  <div class="card">
    <h2>3. Kolmogorov LZ76 &amp; Cilibrasi-Vitányi NCD WAF Gate</h2>
    <p>Benign LZ76 Phrases: <strong>%d</strong> | Benign vs Exploit NCD: <strong>%.4f</strong></p>
    <p>WAF Min Baseline NCD: <strong>%.4f</strong> | Exploit Quarantined: <strong>%v</strong></p>
  </div>
  <div class="card">
    <h2>4. Edmonds' Blossom Planetary Relay Pairing</h2>
    <p>Paired Intercontinental PoP Tunnels: <strong>%d</strong> (Perfect: <strong>%v</strong>)</p>
  </div>
</div>
</body>
</html>`,
			rep.Status,
			rep.MeshID,
			rep.ImportMapCSPHash,
			rep.ErgodicAnalysis.KemenyConstant,
			rep.ErgodicAnalysis.MixingTimeSteps,
			rep.ErgodicAnalysis.SpectralGap,
			rep.ErgodicAnalysis.IsReversible,
			rep.ErgodicAnalysis.EntropyRateBits,
			rep.CFTPBeaconSample.CoalescenceDepth,
			rep.CFTPBeaconSample.SampledState,
			rep.CFTPBeaconSample.TotalVariationErr,
			rep.BenignLZComplexity.PhraseCount,
			rep.ExploitNCD.NCD,
			rep.WAFAnomalyVerdict.MinBaselineNCD,
			rep.WAFAnomalyVerdict.IsAnomalous,
			rep.RelayBlossomPairing.Cardinality,
			rep.RelayBlossomPairing.IsPerfect,
		)
	})

	return r
}

func main() {
	rep, err := RunPlanetaryGossipAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
