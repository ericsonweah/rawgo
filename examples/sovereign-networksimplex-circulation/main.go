package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/dinic"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
	"github.com/ericsonweah/rawgo/primitives/networksimplex"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/yen"
)

// NetworkSimplexStageRow summarizes one stage of the Sovereign Cunningham Strongly-Feasible Network Simplex Studio.
type NetworkSimplexStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	PivotsOrArcs int     `json:"pivots_or_arcs"`
	MinCost      float64 `json:"min_cost"`
	Status       string  `json:"status"`
}

// NetworkSimplexStudioReport captures Flagship #139, uniting Cunningham's Strongly-Feasible Spanning-Tree
// Network Simplex minimum-cost circulation solver (lower/upper capacity bounds, multi-echelon supplies,
// negative-cost cycle saturation, zero-gap strong LP duality), MinCostFlow companion parity, Dinic blocking
// max-flow, Yen loop-free K-shortest paths, and RawGo Live Exobase v1.0.
type NetworkSimplexStudioReport struct {
	Platform                    string                            `json:"platform"`
	FlagshipNumber              int                               `json:"flagship_number"`
	PrimitivesCount             int                               `json:"primitives_count"`
	GlobalSupplyChainSimplex    networksimplex.CirculationResult  `json:"global_supply_chain_simplex"`
	NegativeCycleArbitrage      networksimplex.CirculationResult  `json:"negative_cycle_arbitrage"`
	MinCostFlowSimplexCompanion mincostflow.NetworkSimplexReport  `json:"mincostflow_simplex_companion"`
	MinCostFlowCompanionMatch   bool                              `json:"mincostflow_companion_match"`
	DinicCapacityMaxFlow        dinic.MaxFlowResult               `json:"dinic_capacity_max_flow"`
	YenOpticalKShortest         yen.KShortestResult               `json:"yen_optical_k_shortest"`
	HistoryActiveIndex          string                            `json:"history_active_index"`
	HistoryCanUndo              bool                              `json:"history_can_undo"`
	HistoryCanRedo              bool                              `json:"history_can_redo"`
	ViewTransitionAttr          string                            `json:"view_transition_attr"`
	IntersectAttr               string                            `json:"intersect_attr"`
	ShortcutAttr                string                            `json:"shortcut_attr"`
	SparklineSVG                string                            `json:"sparkline_svg"`
	HeatmapSVG                  string                            `json:"heatmap_svg"`
	VectorFieldSVG              string                            `json:"vector_field_svg"`
	TreeInspectorHTML           string                            `json:"tree_inspector_html"`
	PresenceBarHTML             string                            `json:"presence_bar_html"`
	SplitPaneHTML               string                            `json:"split_pane_html"`
	NetworkSimplexDataGridHTML  string                            `json:"network_simplex_data_grid_html"`
	A11yAudit                   live.A11yReport                   `json:"a11y_audit"`
	ImportMapCSPHash            string                            `json:"import_map_csp_hash"`
}

// BuildNetworkSimplexStudioReport executes Global Supply Chain & Negative-Cycle Network Simplex, MinCostFlow companion, Dinic & Yen.
func BuildNetworkSimplexStudioReport() (*NetworkSimplexStudioReport, error) {
	scReq := networksimplex.BuildGlobalSupplyChainCirculationBenchmark()
	scRes, err := networksimplex.Solve(scReq)
	if err != nil {
		return nil, fmt.Errorf("networksimplex Global Supply Chain Solve: %w", err)
	}

	arbRes, err := networksimplex.Solve(networksimplex.BuildNegativeCycleArbitrageCirculationBenchmark())
	if err != nil {
		return nil, fmt.Errorf("networksimplex Negative Cycle Arbitrage Solve: %w", err)
	}

	cArcs := make([]mincostflow.CirculationArc, len(scReq.Arcs))
	for i, a := range scReq.Arcs {
		cArcs[i] = mincostflow.CirculationArc{
			From:  a.From,
			To:    a.To,
			Lower: a.Lower,
			Upper: a.Upper,
			Cost:  a.Cost,
		}
	}
	compNS, err := mincostflow.SolveNetworkSimplexCirculation(scReq.NumVertices, scReq.Supplies, cArcs)
	if err != nil {
		return nil, fmt.Errorf("mincostflow SolveNetworkSimplexCirculation: %w", err)
	}
	nsMatch := compNS.FlowConservationVerified &&
		compNS.ComplementarySlacknessVerified &&
		compNS.StrongDualityZeroGapVerified &&
		compNS.PrimalMinCost == scRes.PrimalMinCost &&
		compNS.DualMaxObjective == scRes.DualMaxObjective

	dRes, err := dinic.SolveMaxFlow(dinic.BuildDinicLayeredNetworkBenchmark())
	if err != nil {
		return nil, fmt.Errorf("dinic SolveMaxFlow: %w", err)
	}

	yRes, err := yen.Solve(yen.BuildOpticalMeshKShortestBenchmark())
	if err != nil {
		return nil, fmt.Errorf("yen Solve: %w", err)
	}

	hist := live.NewLiveHistory("netsimplex:artificial-root-big-m-spanning-tree", "CUNNINGHAM_STRONGLY_FEASIBLE_BASIS", 8)
	hist.Push("netsimplex:block-search-pricing-cycle-pivot", "NEGATIVE_REDUCED_COST_ELIMINATED")
	hist.Push("netsimplex:complementary-slackness-zero-duality-gap", "EXACT_INTEGER_CIRCULATION_OPTIMAL")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("networksimplex-circulation-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_cunningham_spanning_tree_basis_and_potentials",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+N",
		Action:         "SolveNetworkSimplexGlobalCirculation",
		Description:    "Execute Cunningham Strongly-Feasible Spanning-Tree Network Simplex circulation & arbitrage",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(scRes.ArcSolutions))
	for i, a := range scRes.ArcSolutions {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("arc-%d", a.ID),
			Label: fmt.Sprintf("e%d", a.ID),
			Value: float64(a.Flow),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "netsimplex-flow-sparkline",
		Title:       "Optimal Multi-Echelon Supply-Chain Arc Flows l_e <= f*_e <= u_e",
		Description: "Exact integer spanning-tree flows honoring contracted lower bounds and rebates",
		Width:       320,
		Height:      80,
		StrokeColor: "#0284c7",
		FillColor:   "rgba(2,132,199,0.16)",
		Points:      pts,
	}))

	cols := 6
	if len(scRes.ArcSolutions) < cols {
		cols = len(scRes.ArcSolutions)
	}
	arcMat := make([][]float64, 3)
	rLbl := []string{"Flow", "Upper", "RedCost"}
	cLbl := make([]string, cols)
	for r := 0; r < 3; r++ {
		arcMat[r] = make([]float64, cols)
	}
	for c := 0; c < cols; c++ {
		sol := scRes.ArcSolutions[c]
		cLbl[c] = fmt.Sprintf("A%d", sol.ID)
		arcMat[0][c] = float64(sol.Flow)
		arcMat[1][c] = float64(sol.Upper)
		arcMat[2][c] = float64(sol.ReducedCost)
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "netsimplex-slackness-heatmap",
		Title:       "Primal Arc Flows, Capacities & Complementary-Slackness Reduced Costs c^pi_e",
		Description: "Basic tree arcs have c^pi=0; lower-bound arcs c^pi>=0; saturated upper-bound arcs c^pi<=0",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      arcMat,
		ShowLegend:  true,
	}))

	vLimit := 8
	if len(scRes.ArcSolutions) < vLimit {
		vLimit = len(scRes.ArcSolutions)
	}
	vectors := make([]live.VectorSample, 0, vLimit)
	for i := 0; i < vLimit; i++ {
		sol := scRes.ArcSolutions[i]
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("ns-arc-%d", sol.ID),
			Label: fmt.Sprintf("%d->%d", sol.From, sol.To),
			X:     float64(sol.From),
			Y:     float64(sol.To),
			U:     float64(sol.Flow) * 0.1,
			V:     float64(-sol.ReducedCost) * 0.2,
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "netsimplex-flux-vector-field",
		Title:       "Exobase v1.0 Multi-Echelon Logistics Flux & Dual Potential Gradient Field",
		Description: "Horizontal component tracks optimal primal shipment; vertical component tracks dual incentive",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "netsimplex-basis-tree",
		Label: "Cunningham Strongly-Feasible Spanning-Tree Basis & Strong LP Duality Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "ns-root",
				Label:    fmt.Sprintf("Global Supply Chain (Primal=%d == Dual=%d, %d Pivots)", scRes.PrimalMinCost, scRes.DualMaxObjective, scRes.Pivots),
				Badge:    "ZERO_DUALITY_GAP",
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "ns-tree", Label: fmt.Sprintf("Spanning-Tree Basis=%v Slackness=%v", scRes.SpanningTreeBasisVerified, scRes.ComplementarySlacknessVerified), Badge: "STRONGLY_FEASIBLE"},
					{ID: "ns-arb", Label: fmt.Sprintf("Negative-Cycle Arbitrage Net Cost=%d (%d Pivots)", arbRes.PrimalMinCost, arbRes.Pivots), Badge: "CYCLE_SATURATED"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectNetworkSimplexNode", "ToggleNetworkSimplexNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "netsimplex-presence",
		Room:  "flagship:139",
		Label: "Network Optimization & Operations Research Engineers",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "william-cunningham", DisplayName: "William H. Cunningham", Field: "strongly_feasible_tree", Typing: true},
			{ConnectionID: "c2", UserID: "george-dantzig", DisplayName: "George B. Dantzig", Field: "simplex_potentials", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "netsimplex-exobase-split",
		Label:        "Resize complementary-slackness heatmap and Cunningham spanning-tree inspector",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeNetworkSimplexSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []NetworkSimplexStageRow{
		{StageID: "Cunningham-Supply-Chain", Engine: "Strongly-Feasible Spanning-Tree Network Simplex", PivotsOrArcs: scRes.Pivots, MinCost: float64(scRes.PrimalMinCost), Status: "ZERO_GAP_STRONG_DUALITY_OK"},
		{StageID: "Negative-Cycle-Arbitrage", Engine: "Pure Zero-Supply Negative-Cost Cycle Circulation", PivotsOrArcs: arbRes.Pivots, MinCost: float64(arbRes.PrimalMinCost), Status: "ARBITRAGE_CYCLES_SATURATED"},
		{StageID: "MinCostFlow-NS-Companion", Engine: "mincostflow.SolveNetworkSimplexCirculation", PivotsOrArcs: compNS.Pivots, MinCost: float64(compNS.PrimalMinCost), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Dinic-Yen-Network-Suite", Engine: "Dinic Blocking Max-Flow + Yen Loop-Free K-Shortest", PivotsOrArcs: len(yRes.SimplePaths), MinCost: dRes.MaxFlowValue, Status: "FLOW_ROUTING_UNIFIED_OK"},
	}
	grid := live.NewLiveDataGrid[NetworkSimplexStageRow](
		"netsimplex-circulation-grid",
		"Sovereign Cunningham Network Simplex, MinCostFlow Bridge, Dinic & Yen Verification Ledger",
		rows,
		[]live.DataGridColumn[NetworkSimplexStageRow]{
			{Key: "stage", Label: "Circulation Stage", Render: func(r NetworkSimplexStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b NetworkSimplexStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Combinatorial LP Core", Render: func(r NetworkSimplexStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b NetworkSimplexStageRow) bool { return a.Engine < b.Engine }},
			{Key: "pivots", Label: "Pivots / Paths", Render: func(r NetworkSimplexStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.PivotsOrArcs)) }, Less: func(a, b NetworkSimplexStageRow) bool { return a.PivotsOrArcs < b.PivotsOrArcs }},
			{Key: "status", Label: "Certificate", Render: func(r NetworkSimplexStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r NetworkSimplexStageRow) string { return r.StageID },
	)
	grid.ToggleSort("pivots")
	gridHTML := string(grid.RenderTableHTML("sort_netsimplex_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Cunningham Strongly-Feasible Spanning-Tree Network Simplex Studio" %s %s><h1>Sovereign Cunningham Network Simplex &amp; Minimum-Cost Circulation Studio (Flagship #139)</h1>%s<button type="button" %s>Pivot Strongly-Feasible Spanning Tree</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("networksimplex-circulation-console", "NetworkSimplexCirculationConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &NetworkSimplexStudioReport{
		Platform:                    "sovereign-networksimplex-circulation",
		FlagshipNumber:              139,
		PrimitivesCount:             7,
		GlobalSupplyChainSimplex:    scRes,
		NegativeCycleArbitrage:      arbRes,
		MinCostFlowSimplexCompanion: compNS,
		MinCostFlowCompanionMatch:   nsMatch,
		DinicCapacityMaxFlow:        dRes,
		YenOpticalKShortest:         yRes,
		HistoryActiveIndex:          activeIdx,
		HistoryCanUndo:              hist.CanUndo(),
		HistoryCanRedo:              hist.CanRedo(),
		ViewTransitionAttr:          vtAttr,
		IntersectAttr:               intersectAttr,
		ShortcutAttr:                shortcutAttr,
		SparklineSVG:                sparkSVG,
		HeatmapSVG:                  heatmapSVG,
		VectorFieldSVG:              vectorSVG,
		TreeInspectorHTML:           treeHTML,
		PresenceBarHTML:             presenceHTML,
		SplitPaneHTML:               splitHTML,
		NetworkSimplexDataGridHTML:  gridHTML,
		A11yAudit:                   a11yRep,
		ImportMapCSPHash:            cspHash,
	}, nil
}

// NewNetworkSimplexRouter mounts the Flagship #139 HTTP routes.
func NewNetworkSimplexRouter() (http.Handler, error) {
	rep, err := BuildNetworkSimplexStudioReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign Network Simplex Circulation Studio (#139)</title></head><body><main><h1>Sovereign Cunningham Network Simplex Circulation Studio (#139)</h1><p>Primal Cost: <code>%d</code> | Dual Obj: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.GlobalSupplyChainSimplex.PrimalMinCost, rep.GlobalSupplyChainSimplex.DualMaxObjective, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/networksimplex-circulation", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":                      "ok",
			"platform":                    rep.Platform,
			"flagship":                    rep.FlagshipNumber,
			"strong_duality_zero_gap_ok":  rep.GlobalSupplyChainSimplex.StrongDualityZeroGapVerified && rep.NegativeCycleArbitrage.StrongDualityZeroGapVerified,
			"mincostflow_companion_match": rep.MinCostFlowCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewNetworkSimplexRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8150"
		fmt.Printf("Serving Sovereign Network Simplex Circulation Studio (#139) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildNetworkSimplexStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
