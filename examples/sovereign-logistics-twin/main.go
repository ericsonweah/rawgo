package main

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/mechanism"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/pareto"
	"github.com/ericsonweah/rawgo/primitives/pgm"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// LogisticsTwinAuditReport summarizes the end-to-end verification of the Global Supply-Chain Digital Twin,
// VCG Mechanism Design Auction, Causal Do-Calculus, Pareto Multi-Objective Routing & Operations Research Platform.
type LogisticsTwinAuditReport struct {
	TwinNetworkID              string   `json:"twin_network_id"`
	VCGSocialWelfare           float64  `json:"vcg_social_welfare"`
	VCGTotalClarkeRevenue      float64  `json:"vcg_total_clarke_revenue"`
	GaleShapleyBlockingPairs   int      `json:"gale_shapley_blocking_pairs"`
	CausalBackdoorValid        bool     `json:"causal_backdoor_valid"`
	CausalBackdoorATE          float64  `json:"causal_backdoor_ate"`
	CausalNaiveDiff            float64  `json:"causal_naive_diff"`
	ParetoNumFronts            int      `json:"pareto_num_fronts"`
	ParetoRank0Routes          int      `json:"pareto_rank0_routes"`
	ParetoHypervolume2D        float64  `json:"pareto_hypervolume_2d"`
	HungarianOptimalFleetCost  float64  `json:"hungarian_optimal_fleet_cost"`
	SimplexPortAllocation      []float64 `json:"simplex_port_allocation"`
	ErlangCPortUtilization     float64  `json:"erlang_c_port_utilization"`
	ErlangCWaitProb            float64  `json:"erlang_c_wait_prob"`
	SimulatedCustomersServed   int      `json:"simulated_customers_served"`
	BayesianDisruptionPosterior float64 `json:"bayesian_disruption_posterior"`
	ViterbiHiddenRegimePath    []int    `json:"viterbi_hidden_regime_path"`
	ImportMapCSPHash           string   `json:"import_map_csp_hash"`
}

// LogisticsTwinEngine coordinates all 8 standalone primitives for the Global Supply-Chain Digital Twin.
type LogisticsTwinEngine struct {
	TwinNetworkID string
}

// NewLogisticsTwinEngine constructs a new Global Supply-Chain Digital Twin Engine.
func NewLogisticsTwinEngine() *LogisticsTwinEngine {
	return &LogisticsTwinEngine{
		TwinNetworkID: "RAWGO-GLOBAL-SUPPLY-CHAIN-TWIN-v2026.11",
	}
}

// RunAudit executes the complete Supply-Chain Digital Twin verification suite.
func (e *LogisticsTwinEngine) RunAudit() (LogisticsTwinAuditReport, error) {
	// 1. VCG Combinatorial Freight Lane Procurement Auction & Gale-Shapley Terminal Matching (`primitives/mechanism`)
	vcgRes, err := mechanism.SolveVCGCombinatorialAuction(2, []mechanism.BundleBid{
		{BidderID: "carrier-maersk-eu", BundleMask: 1, Valuation: 85.0},   // Rotterdam->Hamburg lane
		{BidderID: "carrier-hapag-de", BundleMask: 2, Valuation: 95.0},    // Hamburg->Gdansk lane
		{BidderID: "carrier-msc-global", BundleMask: 3, Valuation: 160.0}, // Both lanes package bid
	})
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("mechanism vcg: %w", err)
	}
	gsMatch, err := mechanism.SolveGaleShapleyStableMatching(
		[][]int{{0, 1, 2}, {1, 0, 2}, {0, 2, 1}},
		[][]int{{1, 0, 2}, {0, 1, 2}, {0, 1, 2}},
	)
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("mechanism gale-shapley: %w", err)
	}

	// 2. Judea Pearl Structural Causal Model & Backdoor Adjustment ATE for Priority Customs Clearance (`primitives/causal`)
	dag := causal.NewCausalDAG()
	dag.AddEdge("WeatherSeverity", "PriorityReroute")
	dag.AddEdge("WeatherSeverity", "OnTimeDelivery")
	dag.AddEdge("PriorityReroute", "OnTimeDelivery")
	backdoorValid := dag.VerifyBackdoorCriterion("PriorityReroute", "OnTimeDelivery", []string{"WeatherSeverity"})

	var records []causal.DiscreteRecord
	for i := 0; i < 40; i++ {
		records = append(records, causal.DiscreteRecord{Stratum: "calm_sea", Treatment: 0, Outcome: 0.72})
	}
	for i := 0; i < 10; i++ {
		records = append(records, causal.DiscreteRecord{Stratum: "calm_sea", Treatment: 1, Outcome: 0.92})
	}
	for i := 0; i < 10; i++ {
		records = append(records, causal.DiscreteRecord{Stratum: "north_sea_gale", Treatment: 0, Outcome: 0.25})
	}
	for i := 0; i < 40; i++ {
		records = append(records, causal.DiscreteRecord{Stratum: "north_sea_gale", Treatment: 1, Outcome: 0.45})
	}
	causalRes, err := causal.EstimateBackdoorATE(records)
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("causal backdoor: %w", err)
	}

	// 3. NSGA-II Fast Non-Dominated Sorting & 2D Hypervolume for Cost vs Carbon Maritime Corridors (`primitives/pareto`)
	corridors := []pareto.Candidate{
		{ID: "corridor-suez-express", Objectives: []float64{1.2, 4.5}},
		{ID: "corridor-intermodal-rail", Objectives: []float64{2.1, 2.2}},
		{ID: "corridor-green-methanol", Objectives: []float64{4.2, 1.1}},
		{ID: "corridor-dominated-legacy", Objectives: []float64{3.6, 3.8}},
	}
	fronts, err := pareto.FastNonDominatedSort(corridors)
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("pareto sort: %w", err)
	}
	var rank0 []pareto.Candidate
	for _, idx := range fronts[0] {
		rank0 = append(rank0, corridors[idx])
	}
	hv2D := pareto.Hypervolume2D(rank0, [2]float64{5.0, 5.0})

	// 4. Kuhn-Munkres Hungarian Vessel-to-Berth Assignment & Simplex QP Port Allocation (`primitives/opt`)
	berthCosts := [][]float64{
		{90, 75, 75, 80},
		{35, 85, 55, 65},
		{125, 95, 90, 105},
		{45, 110, 95, 115},
	}
	hungarianRes, err := opt.SolveHungarianAssignment(berthCosts)
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("opt hungarian: %w", err)
	}
	qpRes, err := opt.SolveSimplexQP([][]float64{{1, 0}, {0, 1}}, []float64{-0.65, -0.35}, 200, 1e-9)
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("opt simplex qp: %w", err)
	}

	// 5. Discrete-Event M/M/c Container Gantry Crane Queueing & Erlang-C Waiting Probability (`primitives/sim`)
	mmcAnalytical, err := sim.SolveMMc(12.0, 5.0, 3)
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("sim mmc: %w", err)
	}
	simRun, err := sim.SimulateMMcQueue(sim.SimulationConfig{
		ArrivalRate:  12.0,
		ServiceRate:  5.0,
		Servers:      3,
		MaxCustomers: 1500,
		Seed:         2026,
	})
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("sim queue: %w", err)
	}

	// 6. Bayesian Network Port-Disruption Inference & Viterbi Hidden Congestion Regime Decoding (`primitives/pgm`)
	bn := pgm.NewBayesianNetwork()
	bn.AddVariable("TyphoonWarning", []string{"F", "T"})
	bn.AddVariable("CanalDraftRestriction", []string{"F", "T"})
	bn.AddVariable("PortCongestionAlert", []string{"F", "T"})
	_ = bn.AddFactor([]string{"TyphoonWarning"}, []float64{0.80, 0.20})
	_ = bn.AddFactor([]string{"TyphoonWarning", "CanalDraftRestriction"}, []float64{0.60, 0.40, 0.99, 0.01})
	_ = bn.AddFactor([]string{"CanalDraftRestriction", "TyphoonWarning", "PortCongestionAlert"}, []float64{
		1.0, 0.0,
		0.2, 0.8,
		0.1, 0.9,
		0.01, 0.99,
	})
	posterior, err := bn.QueryVariableElimination("TyphoonWarning", map[string]string{"PortCongestionAlert": "T"})
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("pgm ve: %w", err)
	}

	hmm := &pgm.HMM{
		NumStates: 2,
		NumObs:    3,
		Pi:        []float64{0.65, 0.35},
		A:         [][]float64{{0.75, 0.25}, {0.35, 0.65}},
		B:         [][]float64{{0.60, 0.30, 0.10}, {0.10, 0.35, 0.55}},
	}
	viterbiPath, _, err := hmm.ViterbiDecode([]int{0, 0, 2, 2})
	if err != nil {
		return LogisticsTwinAuditReport{}, fmt.Errorf("pgm viterbi: %w", err)
	}

	return LogisticsTwinAuditReport{
		TwinNetworkID:               e.TwinNetworkID,
		VCGSocialWelfare:            vcgRes.SocialWelfare,
		VCGTotalClarkeRevenue:       vcgRes.TotalRevenue,
		GaleShapleyBlockingPairs:    gsMatch.BlockingPairs,
		CausalBackdoorValid:         backdoorValid,
		CausalBackdoorATE:           causalRes.CausalBackdoorATE,
		CausalNaiveDiff:             causalRes.NaiveObservationalDiff,
		ParetoNumFronts:             len(fronts),
		ParetoRank0Routes:           len(rank0),
		ParetoHypervolume2D:         hv2D,
		HungarianOptimalFleetCost:   hungarianRes.TotalCost,
		SimplexPortAllocation:       qpRes.X,
		ErlangCPortUtilization:      mmcAnalytical.Utilization,
		ErlangCWaitProb:             mmcAnalytical.ErlangCProbWait,
		SimulatedCustomersServed:    simRun.CompletedRequests,
		BayesianDisruptionPosterior: posterior["T"],
		ViterbiHiddenRegimePath:     viterbiPath,
		ImportMapCSPHash:            view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewHTTPHandler mounts the Global Supply-Chain Digital Twin SSR dashboard and JSON endpoints.
func (e *LogisticsTwinEngine) NewHTTPHandler() http.Handler {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "ok",
			"service":         "sovereign-logistics-twin",
			"twin_network_id": e.TwinNetworkID,
		})
	})

	r.Get("/api/logistics/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		cspHash := view.FrontendImportMapCSPHash("/_frontend")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'self'; script-src 'self' '%s'; style-src 'self' 'unsafe-inline'", cspHash))
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Global Supply-Chain Digital Twin, VCG Auction, Causal Do-Calculus &amp; Operations Research</title>
  %s
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #070d12; color: #e2e8f0; margin: 2rem; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 1.25rem; }
    .card { background: #101c26; border: 1px solid #1f3647; border-radius: 10px; padding: 1.25rem; }
    .badge { display: inline-block; background: #047857; color: #a7f3d0; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
    code { color: #38bdf8; }
  </style>
</head>
<body>
  <h1>Global Supply-Chain Digital Twin &amp; Mechanism Design Platform</h1>
  <p><span class="badge">VCG + Do-Calculus + NSGA-II + Hungarian + M/M/c</span> Network: <code>%s</code></p>
  <div class="grid">
    <section class="card">
      <h2>VCG Combinatorial Auction &amp; Stable Matching</h2>
      <p>Social Welfare: <code>%.1f</code> | Clarke Pivot Revenue: <code>%.1f</code></p>
      <p>Gale-Shapley Blocking Pairs: <code>%d</code></p>
    </section>
    <section class="card">
      <h2>Pearl Causal Do-Calculus &amp; NSGA-II Pareto Front</h2>
      <p>Backdoor ATE: <code>+%.2f</code> (vs Confounded Naive <code>%.2f</code>)</p>
      <p>Pareto Rank-0 Corridors: <code>%d</code> | 2D Hypervolume: <code>%.2f</code></p>
    </section>
    <section class="card">
      <h2>Hungarian Assignment, M/M/c Port Queue &amp; Bayesian PGM</h2>
      <p>Optimal Vessel-to-Berth Cost: <code>%.1f</code> | Port Utilization: <code>%.1f%%</code></p>
      <p>Disruption Posterior P(Typhoon|Alert): <code>%.4f</code></p>
    </section>
  </div>
</body>
</html>`,
			view.FrontendImportMap("/_frontend"),
			html.EscapeString(rep.TwinNetworkID),
			rep.VCGSocialWelfare,
			rep.VCGTotalClarkeRevenue,
			rep.GaleShapleyBlockingPairs,
			rep.CausalBackdoorATE,
			rep.CausalNaiveDiff,
			rep.ParetoRank0Routes,
			rep.ParetoHypervolume2D,
			rep.HungarianOptimalFleetCost,
			rep.ErlangCPortUtilization*100.0,
			rep.BayesianDisruptionPosterior,
		)
	})

	r.MustCompile()
	return r
}

func main() {
	eng := NewLogisticsTwinEngine()
	if addr := os.Getenv("LISTEN_ADDR"); addr != "" {
		fmt.Printf("sovereign-logistics-twin listening on %s\n", addr)
		if err := http.ListenAndServe(addr, eng.NewHTTPHandler()); err != nil {
			panic(err)
		}
		return
	}
	rep, err := eng.RunAudit()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
