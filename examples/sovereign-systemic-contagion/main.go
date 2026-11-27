package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/copula"
	"github.com/ericsonweah/rawgo/primitives/evt"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/pgm"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/treewidth"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// SystemicContagionReport captures the macroprudential clearinghouse audit uniting
// Archimedean/Gaussian copulas, Treewidth FPT ring-fencing, moralized PGM elimination,
// and Extreme Value Theory (GPD) margin-call stress testing.
type SystemicContagionReport struct {
	ClearinghouseID      string                       `json:"clearinghouse_id"`
	CopulaFit            copula.CopulaFitReport       `json:"copula_fit"`
	JointSLATelemetry    monitor.JointSLACopulaReport `json:"joint_sla_telemetry"`
	InterbankTreeDecomp  treewidth.TreeDecomposition  `json:"interbank_tree_decomp"`
	FirewallRingFence    treewidth.MWISResult         `json:"firewall_ring_fence"`
	SelectedFirewallGIBs []string                     `json:"selected_firewall_gibs"`
	MoralElimination     pgm.MoralEliminationSchedule `json:"moral_elimination"`
	MarginCallEVT        *evt.GPDModel                `json:"margin_call_evt"`
	ImportMapCSPHash     string                       `json:"import_map_csp_hash"`
	Status               string                       `json:"status"`
}

func RunSystemicContagionAudit() (SystemicContagionReport, error) {
	// 1. Correlated Sovereign Repo Spread (bps) vs Interbank Variation Margin Erosion ($B)
	repoSpreadsBps := []float64{
		14.0, 16.5, 19.0, 22.0, 25.5, 29.0, 34.0, 41.0,
		49.0, 62.0, 78.0, 96.0, 125.0, 168.0, 220.0, 295.0,
	}
	marginErosionB := []float64{
		1.1, 1.3, 1.5, 1.8, 2.2, 2.7, 3.3, 4.1,
		5.2, 6.8, 8.9, 11.5, 15.8, 22.4, 31.0, 44.5,
	}
	copFit, err := copula.FitArchimedeanAndGaussianCopulas(repoSpreadsBps, marginErosionB, 0.90)
	if err != nil {
		return SystemicContagionReport{}, err
	}

	// 2. Real-time Settlement Queue p99 Latency (ms) vs Collateral Buffer Utilization (%)
	settlementLatencyMs := []float64{
		4.2, 4.8, 5.5, 6.1, 7.0, 8.4, 10.2, 12.8, 16.5, 22.0, 31.5, 48.0,
	}
	collateralUtilPct := []float64{
		42.0, 45.0, 49.0, 53.0, 58.0, 64.0, 71.0, 78.0, 84.5, 90.2, 95.4, 98.8,
	}
	slaRep, err := monitor.EvaluateJointMetricSLATailRisk(settlementLatencyMs, collateralUtilPct, 0.90)
	if err != nil {
		return SystemicContagionReport{}, err
	}

	// 3. Robertson-Seymour Tree Decomposition & FPT Maximum-Weight Independent Set
	// on an 8-G-SIB interbank bilateral exposure network (Series-Parallel / Treewidth <= 2)
	bankNames := []string{
		"GSIB-0-Zurich", "GSIB-1-Frankfurt", "GSIB-2-London", "GSIB-3-NewYork",
		"GSIB-4-Tokyo", "GSIB-5-Singapore", "GSIB-6-Paris", "GSIB-7-Toronto",
	}
	exposureEdges := []treewidth.Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 0, V: 2},
		{U: 2, V: 3}, {U: 3, V: 4}, {U: 2, V: 4},
		{U: 4, V: 5}, {U: 5, V: 6}, {U: 4, V: 6},
		{U: 6, V: 7},
	}
	tier1CapitalWeights := []float64{95.0, 82.0, 120.0, 145.0, 110.0, 78.0, 105.0, 88.0}

	td, err := treewidth.BuildTreeDecomposition(len(bankNames), exposureEdges)
	if err != nil {
		return SystemicContagionReport{}, err
	}
	mwis, err := treewidth.SolveExactMWISOnTreeDecomposition(td, exposureEdges, tier1CapitalWeights)
	if err != nil {
		return SystemicContagionReport{}, err
	}
	var selectedBanks []string
	for _, idx := range mwis.SelectedVertices {
		selectedBanks = append(selectedBanks, bankNames[idx])
	}

	// 4. Moralized Markov Random Field Variable Elimination Schedule across clearing pools
	factors := [][]string{
		{"RepoPool-EU", "FXSwap-G10", "CCP-LCH"},
		{"FXSwap-G10", "Treasury-UST", "CCP-DTCC"},
		{"CCP-LCH", "CCP-DTCC", "PrimeBroker-Core"},
		{"PrimeBroker-Core", "SovereignCDS-Index"},
	}
	vars := []string{
		"RepoPool-EU", "FXSwap-G10", "CCP-LCH", "Treasury-UST",
		"CCP-DTCC", "PrimeBroker-Core", "SovereignCDS-Index",
	}
	moralSched, err := pgm.OptimizeMoralGraphEliminationOrder(vars, factors)
	if err != nil {
		return SystemicContagionReport{}, err
	}

	// 5. Extreme Value Theory (Peaks-Over-Threshold GPD) on intraday variation margin calls ($B)
	marginSamples := []float64{
		1.2, 1.5, 1.8, 2.1, 2.4, 2.7, 3.0, 3.3, 3.6, 3.9,
		4.2, 4.5, 4.8, 5.0, 5.8, 6.9, 8.4, 10.5, 13.8, 18.5,
		25.0, 34.5, 48.0,
	}
	gpdFit, err := evt.FitPeaksOverThresholdGPD(marginSamples, 5.0, 0.99)
	if err != nil {
		return SystemicContagionReport{}, err
	}

	return SystemicContagionReport{
		ClearinghouseID:      "BIS-FSB-CONTAGION-CORE-2026",
		CopulaFit:            copFit,
		JointSLATelemetry:    slaRep,
		InterbankTreeDecomp:  td,
		FirewallRingFence:    mwis,
		SelectedFirewallGIBs: selectedBanks,
		MoralElimination:     moralSched,
		MarginCallEVT:        gpdFit,
		ImportMapCSPHash:     view.FrontendImportMapCSPHash("/_frontend"),
		Status:               "MACROPRUDENTIAL_CONTAGION_RINGFENCE_VERIFIED",
	}, nil
}

func BuildRouter() *router.Router {
	r := router.New()

	r.Get("/api/v1/contagion/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunSystemicContagionAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunSystemicContagionAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<title>Sovereign Systemic Contagion &amp; Copula Tail-Dependence Lab</title>
<style>
body { background:#060b14; color:#e2e8f0; font-family:system-ui,sans-serif; margin:2rem; }
.grid { display:grid; grid-template-columns:repeat(2,1fr); gap:1.25rem; }
.card { background:#0f172a; border:1px solid #1e293b; border-radius:10px; padding:1.25rem; }
h1 { color:#38bdf8; margin-top:0; }
h2 { color:#f59e0b; font-size:1.05rem; margin-top:0; }
.badge { display:inline-block; background:#065f46; color:#a7f3d0; padding:0.25rem 0.65rem; border-radius:6px; font-weight:600; }
</style>
</head>
<body>
<h1>Sovereign Systemic Contagion, Copula Tail-Dependence &amp; Treewidth Lab</h1>
<p><span class="badge">%s</span> Clearinghouse: <strong>%s</strong> (CSP: <code>%s</code>)</p>
<div class="grid">
  <div class="card">
    <h2>1. Archimedean &amp; Gaussian Copula Tail Dependence</h2>
    <p>Kendall's &tau;: <strong>%.4f</strong> | Recommended: <strong>%s</strong></p>
    <p>Gumbel &lambda;<sub>U</sub>: <strong>%.4f</strong> | Clayton &lambda;<sub>L</sub>: <strong>%.4f</strong></p>
    <p>Tail Risk Amplification (90%% Quantile): <strong>%.2fx</strong></p>
  </div>
  <div class="card">
    <h2>2. Robertson-Seymour Treewidth &amp; Exact FPT Ring-Fence</h2>
    <p>Treewidth: <strong>%d</strong> | Running Intersection Valid: <strong>%v</strong></p>
    <p>MWIS Isolated Tier-1 Capital: <strong>$%.1fB</strong> (%v)</p>
  </div>
  <div class="card">
    <h2>3. Moralized MRF Variable Elimination Schedule</h2>
    <p>Induced Clique Treewidth: <strong>%d</strong> | Fill Edges Added: <strong>%d</strong></p>
    <p>Elimination Order: <strong>%v</strong></p>
  </div>
  <div class="card">
    <h2>4. Intraday Margin-Call EVT (GPD) &amp; Joint SLA Monitor</h2>
    <p>99%% Margin VaR: <strong>$%.2fB</strong> | Expected Shortfall: <strong>$%.2fB</strong></p>
    <p>Settlement Telemetry Joint Breach Amplification: <strong>%.2fx</strong></p>
  </div>
</div>
</body>
</html>`,
			rep.Status,
			rep.ClearinghouseID,
			rep.ImportMapCSPHash,
			rep.CopulaFit.Summary.KendallsTau,
			rep.CopulaFit.RecommendedModel,
			rep.CopulaFit.Gumbel.UpperTailDependence,
			rep.CopulaFit.Clayton.LowerTailDependence,
			rep.CopulaFit.Gumbel.TailRiskAmplifier,
			rep.InterbankTreeDecomp.Width,
			rep.InterbankTreeDecomp.ValidRunningIntersection,
			rep.FirewallRingFence.TotalWeight,
			rep.SelectedFirewallGIBs,
			rep.MoralElimination.InducedTreewidth,
			rep.MoralElimination.FillEdgesAdded,
			rep.MoralElimination.EliminationOrder,
			rep.MarginCallEVT.VaR,
			rep.MarginCallEVT.ExpectedShortfall,
			rep.JointSLATelemetry.RiskAmplification,
		)
	})

	return r
}

func main() {
	rep, err := RunSystemicContagionAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
