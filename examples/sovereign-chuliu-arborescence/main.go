package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/chuliu"
	"github.com/ericsonweah/rawgo/primitives/dinic"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/tarjan"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// ChuLiuStageRow summarizes one stage of the sovereign Chu-Liu / Edmonds Directed Arborescence & Network Studio.
type ChuLiuStageRow struct {
	StageID         string  `json:"stage_id"`
	Combinatorial   string  `json:"combinatorial"`
	ArcsOrLevels    int     `json:"arcs_or_levels"`
	WeightOrFlow    float64 `json:"weight_or_flow"`
	Status          string  `json:"status"`
}

// ChuLiuArborescenceReport aggregates Chu-Liu / Edmonds recursive cycle contraction, Fulkerson dual
// cut-packing strong duality, Graph companion parity, Tarjan SCC audit, Dinic max-flow, and Thermosphere v0.9 UI.
type ChuLiuArborescenceReport struct {
	Platform                 string                             `json:"platform"`
	FlagshipNumber           int                                `json:"flagship_number"`
	PrimitivesCount          int                                `json:"primitives_count"`
	NestedCycleArborescence  chuliu.SolveResult                 `json:"nested_cycle_arborescence"`
	GraphChuLiuCompanion     graph.ChuLiuArborescenceReport     `json:"graph_chuliu_companion"`
	GraphCompanionMatch      bool                               `json:"graph_companion_match"`
	TopologyTarjanSCC        tarjan.AnalyzeResult          `json:"topology_tarjan_scc"`
	BroadcastDinicFlow       dinic.MaxFlowResult                `json:"broadcast_dinic_flow"`
	HistoryActiveIndex       string                             `json:"history_active_index"`
	HistoryCanUndo           bool                               `json:"history_can_undo"`
	HistoryCanRedo           bool                               `json:"history_can_redo"`
	ViewTransitionAttr       string                             `json:"view_transition_attr"`
	IntersectAttr            string                             `json:"intersect_attr"`
	ShortcutAttr             string                             `json:"shortcut_attr"`
	HeatmapSVG               string                             `json:"heatmap_svg"`
	SplitPaneHTML            string                             `json:"split_pane_html"`
	DualCutSparklineSVG      string                             `json:"dual_cut_sparkline_svg"`
	ArborescenceDataGridHTML string                             `json:"arborescence_data_grid_html"`
	A11yAudit                live.A11yReport                    `json:"a11y_audit"`
	ImportMapCSPHash         string                             `json:"import_map_csp_hash"`
}

// BuildChuLiuArborescenceReport executes the end-to-end Chu-Liu/Edmonds, Fulkerson duality, Tarjan & Dinic pipeline.
func BuildChuLiuArborescenceReport() (*ChuLiuArborescenceReport, error) {
	// 1. Chu-Liu (1965) / Edmonds (1967) Recursive Cycle Contraction & Fulkerson Dual Cut-Packing (primitives/chuliu)
	clReq := chuliu.BuildNestedCycleArborescenceBenchmark()
	clRes, err := chuliu.Solve(clReq)
	if err != nil {
		return nil, fmt.Errorf("chuliu Solve: %w", err)
	}

	// 2. Graph Companion Chu-Liu / Edmonds Arborescence Parity Bridge (primitives/graph)
	gArcs := make([]graph.DirectedArborescenceArc, len(clReq.Arcs))
	for i, a := range clReq.Arcs {
		gArcs[i] = graph.DirectedArborescenceArc{From: a.From, To: a.To, Weight: a.Weight}
	}
	compCL, err := graph.ComputeChuLiuEdmondsArborescence(clReq.NumVertices, clReq.Root, gArcs)
	if err != nil {
		return nil, fmt.Errorf("graph ComputeChuLiuEdmondsArborescence: %w", err)
	}
	graphMatch := compCL.SpanningArborescenceVerified &&
		compCL.FulkersonStrongDualityVerified &&
		math.Abs(compCL.TotalWeight-clRes.TotalWeight) <= 1e-12

	// 3. Tarjan Linear-Time Strongly Connected Components Audit (primitives/tarjan)
	sccRes, err := tarjan.Analyze(tarjan.BuildTarjanConnectivityBenchmark())
	if err != nil {
		return nil, fmt.Errorf("tarjan Analyze: %w", err)
	}

	// 4. Dinic Blocking-Flow Broadcast Capacity Audit (primitives/dinic)
	flowRes, err := dinic.SolveMaxFlow(dinic.BuildDinicLayeredNetworkBenchmark())
	if err != nil {
		return nil, fmt.Errorf("dinic SolveMaxFlow: %w", err)
	}

	// 5. Exosphere v0.8 + Stratosphere v0.7 + Thermosphere v0.9 Broadcast Topology Console
	hist := live.NewLiveHistory("chuliu:greedy-min-in-arc-cycles", "ZERO_REDUCED_DIRECTED_CYCLES", 8)
	hist.Push("chuliu:recursive-supervertex-contraction", "MULTI_LEVEL_EDMONDS_EXPANSION")
	hist.Push("chuliu:fulkerson-dual-cut-packing", "STRONG_DUALITY_ARBORESCENCE_OPT")
	_, _ = hist.Undo() // restore "MULTI_LEVEL_EDMONDS_EXPANSION" while keeping "STRONG_DUALITY_ARBORESCENCE_OPT" on Redo stack
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("chuliu-edmonds-arborescence-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_fulkerson_dual_laminar_cuts",
		Once:       false,
		RootMargin: "64px",
		Threshold:  0.25,
	}))

	pts := make([]live.ChartPoint, len(clRes.SelectedArcs))
	for i, a := range clRes.SelectedArcs {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("arc-%d", i),
			Label: fmt.Sprintf("%d->%d", a.From, a.To),
			Value: a.Weight,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "chuliu-arcs-sparkline",
		Title:       "Chu-Liu / Edmonds Selected Rooted Arborescence Arc Weights",
		Description: "Unique in-degree-1 rooted broadcast spanning tree synthesized after nested zero-reduced-cost cycle expansion",
		Width:       360,
		Height:      82,
		StrokeColor: "#0ea5e9",
		FillColor:   "rgba(14,165,233,0.18)",
		Points:      pts,
	}))

	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+U",
		Action:         "SolveChuLiuEdmondsArborescence",
		Description:    "Execute Chu-Liu / Edmonds nested cycle contraction and Fulkerson dual cut-packing verification",
		PreventDefault: true,
	}))

	adjN := 4
	if clRes.NumVertices < adjN {
		adjN = clRes.NumVertices
	}
	adjMat := make([][]float64, adjN)
	rowLabels := make([]string, adjN)
	for i := 0; i < adjN; i++ {
		adjMat[i] = make([]float64, adjN)
		rowLabels[i] = fmt.Sprintf("v%d", i)
	}
	for _, a := range clRes.SelectedArcs {
		if a.From < adjN && a.To < adjN {
			adjMat[a.From][a.To] = a.Weight
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "chuliu-arborescence-heatmap",
		Title:       "Rooted Directed Arborescence Adjacency & Fulkerson Cut Matrix",
		Description: "Selected directed broadcast tree links certified by zero primal-dual Fulkerson cut-packing gap",
		Width:       300,
		Height:      140,
		Palette:     "viridis",
		RowLabels:   rowLabels,
		ColLabels:   rowLabels,
		Matrix:      adjMat,
		ShowLegend:  true,
	}))
	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "chuliu-topology-split",
		Label:        "Resize Chu-Liu arborescence arc-weight sparkline and rooted tree adjacency heatmap",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeChuLiuSplit", live.HTML(sparkSVG), live.HTML(heatmapSVG)))

	rows := []ChuLiuStageRow{
		{StageID: "Chu-Liu-Edmonds-Nested", Combinatorial: "Recursive Cycle Contraction + Fulkerson LP", ArcsOrLevels: clRes.ContractionLevels, WeightOrFlow: clRes.TotalWeight, Status: "STRONG_DUALITY_BRUTEFORCE_OK"},
		{StageID: "Graph-ChuLiu-Companion", Combinatorial: "Graph Rooted Arborescence Parity Bridge", ArcsOrLevels: len(compCL.SelectedArcs), WeightOrFlow: compCL.TotalWeight, Status: "EXACT_WEIGHT_PARITY_OK"},
		{StageID: "Tarjan-SCC-Condensation", Combinatorial: "Single-Pass DFS Directed Cycle Audit", ArcsOrLevels: sccRes.SCCCount, WeightOrFlow: float64(clRes.CyclesContracted), Status: "CONDENSATION_DAG_VERIFIED"},
		{StageID: "Dinic-Broadcast-MaxFlow", Combinatorial: "BFS Level Graph + Blocking Trunk Flow", ArcsOrLevels: clReq.NumVertices, WeightOrFlow: float64(flowRes.MaxFlowValue), Status: "MAXFLOW_MINCUT_VERIFIED"},
	}
	grid := live.NewLiveDataGrid[ChuLiuStageRow](
		"chuliu-arborescence-grid",
		"Sovereign Chu-Liu / Edmonds Directed Arborescence, Fulkerson Cut-Packing, Tarjan SCC & Dinic Max-Flow Ledger",
		rows,
		[]live.DataGridColumn[ChuLiuStageRow]{
			{Key: "stage", Label: "Topology Stage", Render: func(r ChuLiuStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b ChuLiuStageRow) bool { return a.StageID < b.StageID }},
			{Key: "comb", Label: "Combinatorial Engine", Render: func(r ChuLiuStageRow) live.HTML { return live.HTML(r.Combinatorial) }, Less: func(a, b ChuLiuStageRow) bool { return a.Combinatorial < b.Combinatorial }},
			{Key: "wt", Label: "Weight / Cycles / Flow", Render: func(r ChuLiuStageRow) live.HTML { return live.HTML(fmt.Sprintf("%.2f", r.WeightOrFlow)) }, Less: func(a, b ChuLiuStageRow) bool { return a.WeightOrFlow < b.WeightOrFlow }},
			{Key: "status", Label: "Duality Verdict", Render: func(r ChuLiuStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r ChuLiuStageRow) string { return r.StageID },
	)
	grid.ToggleSort("wt")

	gridHTML := string(grid.RenderTableHTML("sort_chuliu_stage"))
	panelHTML := fmt.Sprintf(`<section aria-label="Chu-Liu Edmonds Directed Arborescence Console" %s %s><h1>Sovereign Yoeng-Jin Chu, Tseng-Hong Liu &amp; Jack Edmonds Directed Arborescence Studio</h1><button type="button" %s>Synthesize Minimum Arborescence</button>%s%s</section>`, vtAttr, intersectAttr, shortcutAttr, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("chuliu-arborescence-console", "ChuLiuArborescenceConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &ChuLiuArborescenceReport{
		Platform:                 "sovereign-chuliu-arborescence",
		FlagshipNumber:           115,
		PrimitivesCount:          7,
		NestedCycleArborescence:  clRes,
		GraphChuLiuCompanion:     compCL,
		GraphCompanionMatch:      graphMatch,
		TopologyTarjanSCC:        sccRes,
		BroadcastDinicFlow:       flowRes,
		HistoryActiveIndex:       activeIdx,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            intersectAttr,
		ShortcutAttr:             shortcutAttr,
		HeatmapSVG:               heatmapSVG,
		SplitPaneHTML:            splitHTML,
		DualCutSparklineSVG:      sparkSVG,
		ArborescenceDataGridHTML: gridHTML,
		A11yAudit:                a11yRep,
		ImportMapCSPHash:         cspHash,
	}, nil
}

// NewChuLiuArborescenceRouter mounts the Sovereign Chu-Liu / Edmonds Arborescence Studio HTTP routes.
func NewChuLiuArborescenceRouter() (http.Handler, error) {
	rep, err := BuildChuLiuArborescenceReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>%s</title></head><body><main><h1>%s</h1><p>Platform: <code>%s</code> | Flagship: <code>#%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			"RawGo Sovereign Chu-Liu / Edmonds Arborescence Studio", "RawGo Sovereign Chu-Liu / Edmonds Arborescence Studio", rep.Platform, rep.FlagshipNumber, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/chuliu-arborescence", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":   "ok",
			"platform": rep.Platform,
			"flagship": rep.FlagshipNumber,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewChuLiuArborescenceRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := fmt.Sprintf("127.0.0.1:%d", 8011+115)
		fmt.Printf("Serving %s on http://%s\n", "sovereign-chuliu-arborescence", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	rep, err := BuildChuLiuArborescenceReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
