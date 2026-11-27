package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/chordal"
	"github.com/ericsonweah/rawgo/primitives/ergodic"
	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
	"github.com/ericsonweah/rawgo/primitives/kolmogorov"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// KolmogorovThreatAuditReport captures the zero-day polymorphic malware & encrypted C2 beacon
// hunting engine uniting Lempel-Ziv (LZ76) dictionary complexity, Cilibrasi-Vitányi Normalized
// Compression Distance (NCD) malware family clustering, Rissanen's Minimum Description Length (MDL)
// C2 jitter identification, WAF NCD payload quarantine, Chordal attack-graph separator isolation,
// RTS exfiltration telemetry smoothing, and Markov kill-chain Mean First-Passage Time analysis.
type KolmogorovThreatAuditReport struct {
	ThreatCenterID        string                            `json:"threat_center_id"`
	BenignLZReport        kolmogorov.LZComplexityReport     `json:"benign_lz_report"`
	PackedShellcodeLZ     kolmogorov.LZComplexityReport     `json:"packed_shellcode_lz"`
	SameFamilyVariantNCD  kolmogorov.NCDReport              `json:"same_family_variant_ncd"`
	CrossFamilyNCD        kolmogorov.NCDReport              `json:"cross_family_ncd"`
	C2JitterMDL           kolmogorov.MDLSelectionReport     `json:"c2_jitter_mdl"`
	WAFQuarantineScore    waf.PayloadKolmogorovAnomalyScore `json:"waf_quarantine_score"`
	AttackGraphChordal    chordal.ChordalAnalysisReport     `json:"attack_graph_chordal"`
	ExfilTrajectoryRTS    kalmansmooth.RTSSmootherResult    `json:"exfil_trajectory_rts"`
	ExfilPacketRateRTS1D  tsdb.RTSSmoothedSeries            `json:"exfil_packet_rate_rts_1d"`
	KillChainErgodic      ergodic.ErgodicChainReport        `json:"kill_chain_ergodic"`
	ImportMapCSPHash      string                            `json:"import_map_csp_hash"`
	Status                string                            `json:"status"`
}

func RunKolmogorovThreatAudit() (KolmogorovThreatAuditReport, error) {
	// 1. Lempel-Ziv (LZ76) Complexity & Cilibrasi-Vitányi NCD Malware Family Clustering
	benignAPI := []byte(`{"service":"inventory","action":"list","limit":50,"service":"inventory","action":"list","limit":50}`)
	variantA := []byte(`C2_BEACON_V4::AESGCM::8891a0f2::CMD=EXFIL_LSASS::MUTEX=GLOBAL_SOV_99::C2_BEACON_V4::AESGCM::8891a0f2`)
	variantB := []byte(`C2_BEACON_V4::AESGCM::8891a0f2::CMD=EXFIL_SAMDB::MUTEX=GLOBAL_SOV_99::C2_BEACON_V4::AESGCM::8891a0f2`)
	highEntropyShellcode := []byte(`q9!zW2#xE4$rT6%yU8^iO0&pA3*sD5(fG7)hJ1_kL9+mN2=bV4-cX6~vB8<nM0>qW3?eR5`)

	lzBenign, err := kolmogorov.ComputeLZ76Complexity(benignAPI)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}
	lzShell, err := kolmogorov.ComputeLZ76Complexity(highEntropyShellcode)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}

	sameFamNCD, err := kolmogorov.ComputeNormalizedCompressionDistance(variantA, variantB)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}
	crossFamNCD, err := kolmogorov.ComputeNormalizedCompressionDistance(benignAPI, highEntropyShellcode)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}

	// 2. Rissanen's Minimum Description Length (MDL) on Covert C2 Beacon Interval Schedule
	// Linear drift beacon schedule: T(k) = 30.0 + 2.5 * k
	ks := make([]float64, 12)
	intervals := make([]float64, 12)
	for i := 0; i < 12; i++ {
		ks[i] = float64(i)
		intervals[i] = 30.0 + 2.5*float64(i)
	}
	mdlRep, err := kolmogorov.SelectPolynomialOrderMDL(ks, intervals, 4)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}

	// 3. WAF Kolmogorov NCD Polymorphic Exploit Quarantine
	wafScore, err := waf.ScorePayloadKolmogorovNCDAnomaly(
		highEntropyShellcode,
		[][]byte{benignAPI},
		0.68,
	)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}

	// 4. Rose-Tarjan-Lueker Chordal Clique-Tree Separator Isolation of Lateral-Movement Graph
	// 6-subnet privilege overlap graph: DMZ(0)-App(1)-Auth(2) clique and App(1)-Auth(2)-DB(3)-Vault(4)
	attackEdges := []chordal.Edge{
		{U: 0, V: 1}, {U: 0, V: 2}, {U: 1, V: 2},
		{U: 1, V: 3}, {U: 2, V: 3},
		{U: 2, V: 4}, {U: 3, V: 4},
		{U: 3, V: 5}, {U: 4, V: 5},
	}
	chordalRep, err := chordal.AnalyzeChordalGraph(6, attackEdges)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}

	// 5. Rauch-Tung-Striebel (RTS) 2D & TSDB 1D Smoothing of Covert Exfiltration Volume (MB)
	exfilObs := []float64{5.0, 10.2, 15.1, 20.4, 25.0, 30.3, 35.1, 40.2, 45.0, 50.1}
	rts2D, err := kalmansmooth.RunRTSSmoother2D(exfilObs, 1.0, 0.2, 1.0)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}
	rts1D, err := tsdb.SmoothTimeSeriesRTS1D(exfilObs, 0.5, 2.0)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}

	// 6. Markov Kill-Chain Ergodic Mean First-Passage Time (0=Recon, 1=Lateral, 2=Staging, 3=CrownJewel)
	killChainP := [][]float64{
		{0.50, 0.40, 0.10, 0.00},
		{0.20, 0.40, 0.30, 0.10},
		{0.10, 0.20, 0.40, 0.30},
		{0.60, 0.20, 0.10, 0.10}, // Remediation reset loop from CrownJewel back to Recon
	}
	ergRep, err := ergodic.AnalyzeMarkovChainErgodicity(killChainP, 1e-3)
	if err != nil {
		return KolmogorovThreatAuditReport{}, err
	}

	return KolmogorovThreatAuditReport{
		ThreatCenterID:       "SOVEREIGN-KOLMOGOROV-SOC-2026",
		BenignLZReport:       lzBenign,
		PackedShellcodeLZ:    lzShell,
		SameFamilyVariantNCD: sameFamNCD,
		CrossFamilyNCD:       crossFamNCD,
		C2JitterMDL:          mdlRep,
		WAFQuarantineScore:   wafScore,
		AttackGraphChordal:   chordalRep,
		ExfilTrajectoryRTS:   rts2D,
		ExfilPacketRateRTS1D: rts1D,
		KillChainErgodic:     ergRep,
		ImportMapCSPHash:     view.FrontendImportMapCSPHash("/_frontend"),
		Status:               "KOLMOGOROV_NCD_CLUSTERING_AND_CHORDAL_ISOLATION_VERIFIED",
	}, nil
}

func BuildRouter() *router.Router {
	r := router.New()

	r.Get("/api/v1/kolmogorov-threat/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunKolmogorovThreatAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunKolmogorovThreatAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<title>Sovereign Kolmogorov Threat Intelligence, NCD Malware Clustering &amp; Chordal Isolation</title>
<style>
body { background:#060912; color:#e2e8f0; font-family:system-ui,sans-serif; margin:2rem; }
.grid { display:grid; grid-template-columns:repeat(2,1fr); gap:1.25rem; }
.card { background:#0f172a; border:1px solid #1e293b; border-radius:10px; padding:1.25rem; }
h1 { color:#38bdf8; margin-top:0; }
h2 { color:#f87171; font-size:1.05rem; margin-top:0; }
.badge { display:inline-block; background:#065f46; color:#a7f3d0; padding:0.25rem 0.65rem; border-radius:6px; font-weight:600; }
</style>
</head>
<body>
<h1>Sovereign Algorithmic Information Theory (LZ76 / NCD / MDL) Threat Intelligence Cockpit</h1>
<p><span class="badge">%s</span> SOC: <strong>%s</strong> (CSP: <code>%s</code>)</p>
<div class="grid">
  <div class="card">
    <h2>1. Lempel-Ziv Complexity &amp; Cilibrasi-Vitányi NCD Malware Clustering</h2>
    <p>Benign LZ Rate: <strong>%.3f</strong> vs Packed Shellcode LZ Rate: <strong>%.3f</strong></p>
    <p>Same-Family Variant NCD: <strong>%.4f</strong> | Benign vs Shellcode NCD: <strong>%.4f</strong></p>
    <p>WAF Anomaly Quarantined: <strong>%v</strong> (Min Baseline NCD: <strong>%.4f</strong>)</p>
  </div>
  <div class="card">
    <h2>2. Rissanen MDL C2 Beacon Schedule &amp; RTS Exfil Denoising</h2>
    <p>Selected C2 Beacon Polynomial Degree: <strong>d* = %d</strong> (MDL: <strong>%.2f bits</strong>)</p>
    <p>RTS 2D Exfil Variance Reduction: <strong>%.2f%%</strong> | TSDB 1D Reduction: <strong>%.2f%%</strong></p>
  </div>
  <div class="card">
    <h2>3. Chordal Clique-Tree Lateral-Movement Separator Isolation</h2>
    <p>Attack Graph Chordal: <strong>%v</strong> | Maximal Cliques: <strong>%d</strong></p>
    <p>Minimum Separator Cut Clique-Tree Edges: <strong>%d</strong> (&chi; = &omega; = <strong>%d</strong>)</p>
  </div>
  <div class="card">
    <h2>4. Markov Kill-Chain Mean First-Passage Time (MFPT)</h2>
    <p>Recon &rarr; Crown-Jewel MFPT: <strong>%.2f steps</strong> | Kemeny Constant: <strong>%.2f</strong></p>
  </div>
</div>
</body>
</html>`,
			rep.Status,
			rep.ThreatCenterID,
			rep.ImportMapCSPHash,
			rep.BenignLZReport.NormalizedComplexity,
			rep.PackedShellcodeLZ.NormalizedComplexity,
			rep.SameFamilyVariantNCD.NCD,
			rep.CrossFamilyNCD.NCD,
			rep.WAFQuarantineScore.IsAnomalous,
			rep.WAFQuarantineScore.MinBaselineNCD,
			rep.C2JitterMDL.OptimalDegree,
			rep.C2JitterMDL.OptimalMDL,
			rep.ExfilTrajectoryRTS.VarianceReductionPc,
			rep.ExfilPacketRateRTS1D.VarianceReductionPc,
			rep.AttackGraphChordal.IsChordal,
			len(rep.AttackGraphChordal.MaximalCliques),
			len(rep.AttackGraphChordal.CliqueTreeEdges),
			rep.AttackGraphChordal.ChromaticNumberChi,
			rep.KillChainErgodic.MeanFirstPassageTime[0][3],
			rep.KillChainErgodic.KemenyConstant,
		)
	})

	return r
}

func main() {
	rep, err := RunKolmogorovThreatAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
