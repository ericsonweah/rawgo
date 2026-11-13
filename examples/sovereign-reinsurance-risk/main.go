package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/evt"
	"github.com/ericsonweah/rawgo/primitives/fca"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/shapley"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// ReinsuranceRiskReport summarizes the end-to-end actuarial EVT, Shapley syndicate attribution, and Ganter FCA underwriting audit.
type ReinsuranceRiskReport struct {
	TreatyID                   string             `json:"treaty_id"`
	GPDThresholdMusd           float64            `json:"gpd_threshold_musd"`
	GPDShapeXi                 float64            `json:"gpd_shape_xi"`
	GPDVaR995Musd              float64            `json:"gpd_var_995_musd"`
	GPDExpectedShortfallMusd   float64            `json:"gpd_expected_shortfall_musd"`
	HillTailIndexGamma         float64            `json:"hill_tail_index_gamma"`
	HillParetoAlpha            float64            `json:"hill_pareto_alpha"`
	GEV100YearReturnLevelMusd  float64            `json:"gev_100_year_return_level_musd"`
	MonitorTailSLOBreached     bool               `json:"monitor_tail_slo_breached"`
	ShapleySyndicateAllocation map[string]float64 `json:"shapley_syndicate_allocation"`
	ShapleyEfficiencyError     float64            `json:"shapley_efficiency_error"`
	ShapleyInCore              bool               `json:"shapley_in_core"`
	LeadSyndicateBanzhafPower  float64            `json:"lead_syndicate_banzhaf_power"`
	AnalyticsTotalAttribution  float64            `json:"analytics_total_attribution"`
	FCAConceptCount            int                `json:"fca_concept_count"`
	FCAHasseEdgeCount          int                `json:"fca_hasse_edge_count"`
	FCAImplicationCount        int                `json:"fca_implication_count"`
	MinedRBACRoleCount         int                `json:"mined_rbac_role_count"`
	ImportMapCSPHash           string             `json:"import_map_csp_hash"`
}

// RunReinsuranceRiskPipeline executes the sovereign actuarial catastrophe tail-risk, Shapley syndicate, and FCA lattice pipeline.
func RunReinsuranceRiskPipeline() (*ReinsuranceRiskReport, error) {
	// 1. Extreme Value Theory (EVT): Peaks-Over-Threshold GPD, Hill Tail Index & 100-Year GEV Block Maxima (`primitives/evt`)
	catLossesMusd := []float64{
		12.0, 14.5, 18.2, 19.0, 21.4, 23.8, 25.0, 27.5, 29.1, 31.0,
		34.2, 36.8, 39.5, 42.0, 44.6, 48.0, 52.5, 58.0, 64.5, 72.0,
		81.5, 95.0, 112.0, 134.5, 162.0, 198.0, 245.0, 310.0,
	}
	gpdModel, err := evt.FitPeaksOverThresholdGPD(catLossesMusd, 50.0, 0.995)
	if err != nil {
		return nil, fmt.Errorf("EVT GPD fit failed: %w", err)
	}

	hillRes, err := evt.EstimateHillTailIndex(catLossesMusd, 8)
	if err != nil {
		return nil, fmt.Errorf("Hill tail estimator failed: %w", err)
	}

	annualBlockMaximaMusd := []float64{
		85.0, 92.5, 110.0, 128.0, 145.0, 160.0, 182.0, 210.0, 245.0, 290.0, 340.0, 410.0,
	}
	gevModel, err := evt.FitGEVBlockMaxima(annualBlockMaximaMusd, 100.0)
	if err != nil {
		return nil, fmt.Errorf("GEV block maxima fit failed: %w", err)
	}

	// Cross-primitive monitor tail SLO bridge (`primitives/monitor`)
	pricingEngineLatenciesMs := []float64{
		2.1, 2.4, 2.8, 3.0, 3.2, 3.5, 3.9, 4.1, 4.4, 4.8,
		5.2, 5.9, 6.8, 7.9, 9.4, 11.2, 13.5, 16.0, 19.2, 23.5,
	}
	tailSLO := monitor.EvaluateTailLatencyEVTSLO(pricingEngineLatenciesMs, 5.0, 120.0)

	// 2. Cooperative Game Theory: Shapley Value Capital Relief Attribution, Core Stability & Banzhaf Voting (`primitives/shapley`)
	syndicates := []string{"Syndicate-Alpha-NA", "Syndicate-Bravo-EU", "Syndicate-Charlie-APAC"}
	// Superadditive & convex diversification capital savings v(S) across 2^3 = 8 coalitions (in $M):
	coalitionSavings := []float64{
		0.0,   // {}
		20.0,  // {Alpha}
		25.0,  // {Bravo}
		55.0,  // {Alpha, Bravo}
		30.0,  // {Charlie}
		62.0,  // {Alpha, Charlie}
		70.0,  // {Bravo, Charlie}
		120.0, // {Alpha, Bravo, Charlie}
	}
	shapRes, err := shapley.ComputeShapleyValues(syndicates, coalitionSavings)
	if err != nil {
		return nil, fmt.Errorf("shapley attribution failed: %w", err)
	}

	votingRes, err := shapley.ComputeWeightedVotingPower(syndicates, []float64{45.0, 35.0, 20.0}, 60.0)
	if err != nil {
		return nil, fmt.Errorf("weighted voting power failed: %w", err)
	}

	// Cross-primitive analytics multi-touch Shapley bridge (`primitives/analytics`)
	analyticsAttr := analytics.ComputeMultiTouchShapleyAttribution(syndicates, coalitionSavings)

	// 3. Formal Concept Analysis (FCA): Ganter's Next-Closure Peril Lattice & RBAC Role Mining (`primitives/fca`, `primitives/access`)
	fctx := &fca.FormalContext{
		Objects:    []string{"Treaty-CatXL-Atlantic", "Treaty-Quake-Pacific", "Treaty-Flood-Continental", "Treaty-Retro-Global"},
		Attributes: []string{"Peril:Wind", "Peril:Surge", "Peril:Seismic", "Clause:Reinstatement", "Clause:AggregateStop"},
		Incidence: [][]bool{
			{true, true, false, true, false},
			{false, false, true, true, false},
			{false, true, false, false, true},
			{true, true, true, true, true},
		},
	}
	lattice, err := fca.ComputeConceptLattice(fctx)
	if err != nil {
		return nil, fmt.Errorf("FCA concept lattice failed: %w", err)
	}

	minedRoles := access.MineRBACRoleConcepts(fctx.Objects, fctx.Attributes, fctx.Incidence)

	return &ReinsuranceRiskReport{
		TreatyID:                   "LLOYDS-CAT-RETRO-2026-XL",
		GPDThresholdMusd:           gpdModel.Threshold,
		GPDShapeXi:                 math.Round(gpdModel.ShapeXi*1e4) / 1e4,
		GPDVaR995Musd:              math.Round(gpdModel.VaR*1e2) / 1e2,
		GPDExpectedShortfallMusd:   math.Round(gpdModel.ExpectedShortfall*1e2) / 1e2,
		HillTailIndexGamma:         math.Round(hillRes.TailGamma*1e4) / 1e4,
		HillParetoAlpha:            math.Round(hillRes.ParetoAlpha*1e4) / 1e4,
		GEV100YearReturnLevelMusd:  math.Round(gevModel.ReturnLevel*1e2) / 1e2,
		MonitorTailSLOBreached:     tailSLO.SLOBreached,
		ShapleySyndicateAllocation: shapRes.AttributionByID,
		ShapleyEfficiencyError:     shapRes.EfficiencyError,
		ShapleyInCore:              shapRes.ShapleyInCore,
		LeadSyndicateBanzhafPower:  math.Round(votingRes.NormalizedBanzhaf[0]*1e4) / 1e4,
		AnalyticsTotalAttribution:  analyticsAttr.TotalConversion,
		FCAConceptCount:            len(lattice.Concepts),
		FCAHasseEdgeCount:          len(lattice.HasseEdges),
		FCAImplicationCount:        len(lattice.Implications),
		MinedRBACRoleCount:         len(minedRoles),
		ImportMapCSPHash:           view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewReinsuranceRiskRouter builds the HTTP control plane router for the Sovereign Actuarial Reinsurance & Risk Platform.
func NewReinsuranceRiskRouter() *router.Router {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"service": "sovereign-reinsurance-risk",
		})
	})

	r.Get("/api/v1/reinsurance/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunReinsuranceRiskPipeline()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/dashboard", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunReinsuranceRiskPipeline()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>Sovereign Actuarial Reinsurance, EVT Tail-Risk &amp; Shapley Syndicate Platform</title></head>
<body>
  <h1>Sovereign Actuarial Reinsurance, EVT Tail-Risk &amp; Shapley Syndicate Platform</h1>
  <section id="evt-tail">
    <h2>Peaks-Over-Threshold GPD, Hill Tail Index &amp; 100-Year GEV Return Level</h2>
    <p>Treaty: <strong>%s</strong> (CSP: <code>%s</code>)</p>
    <p>GPD VaR(99.5%%): $%.2fM | Expected Shortfall (CVaR): $%.2fM | 100-Yr GEV Return Level: $%.2fM</p>
  </section>
  <section id="shapley-fca">
    <h2>Bondareva-Shapley Core Syndicate Attribution &amp; Ganter FCA Concept Lattice</h2>
    <p>Shapley In Core: <strong>%v</strong> | Lead Banzhaf Power: %.4f | FCA Concepts: %d (Hasse Edges: %d, Implications: %d)</p>
  </section>
</body>
</html>`,
			rep.TreatyID,
			rep.ImportMapCSPHash[:18],
			rep.GPDVaR995Musd,
			rep.GPDExpectedShortfallMusd,
			rep.GEV100YearReturnLevelMusd,
			rep.ShapleyInCore,
			rep.LeadSyndicateBanzhafPower,
			rep.FCAConceptCount,
			rep.FCAHasseEdgeCount,
			rep.FCAImplicationCount,
		)
	})

	return r
}

func main() {
	rep, err := RunReinsuranceRiskPipeline()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
