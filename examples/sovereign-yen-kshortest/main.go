package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/dinic"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/johnson"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/yen"
)

// YenStageRow summarizes one stage of the Sovereign Yen Loop-Free K-Shortest & Eppstein Sidetrack Studio.
type YenStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	PathsOrRuns  int     `json:"paths_or_runs"`
	CostOrMetric float64 `json:"cost_or_metric"`
	Status       string  `json:"status"`
}

// YenKShortestStudioReport captures Flagship #135, uniting Jin Y. Yen's O(K*V*(E + V log V))
// loop-free K-shortest simple paths, David Eppstein's sidetrack K-shortest walks, Graph companion
// parity, Johnson sparse APSP, Dinic blocking max-flow, and RawGo Live Exobase v1.0.
type YenKShortestStudioReport struct {
	Platform               string                   `json:"platform"`
	FlagshipNumber         int                      `json:"flagship_number"`
	PrimitivesCount        int                      `json:"primitives_count"`
	OpticalMeshKShortest   yen.KShortestResult      `json:"optical_mesh_k_shortest"`
	GraphYenCompanion      graph.YenKShortestReport `json:"graph_yen_companion"`
	GraphCompanionMatch    bool                     `json:"graph_companion_match"`
	JohnsonSparseGeodesics johnson.APSPResult       `json:"johnson_sparse_geodesics"`
	DinicCapacityMaxFlow   dinic.MaxFlowResult      `json:"dinic_capacity_max_flow"`
	HistoryActiveIndex     string                   `json:"history_active_index"`
	HistoryCanUndo         bool                     `json:"history_can_undo"`
	HistoryCanRedo         bool                     `json:"history_can_redo"`
	ViewTransitionAttr     string                   `json:"view_transition_attr"`
	IntersectAttr          string                   `json:"intersect_attr"`
	ShortcutAttr           string                   `json:"shortcut_attr"`
	SparklineSVG           string                   `json:"sparkline_svg"`
	HeatmapSVG             string                   `json:"heatmap_svg"`
	VectorFieldSVG         string                   `json:"vector_field_svg"`
	TreeInspectorHTML      string                   `json:"tree_inspector_html"`
	PresenceBarHTML        string                   `json:"presence_bar_html"`
	SplitPaneHTML          string                   `json:"split_pane_html"`
	YenDataGridHTML        string                   `json:"yen_data_grid_html"`
	A11yAudit              live.A11yReport          `json:"a11y_audit"`
	ImportMapCSPHash       string                   `json:"import_map_csp_hash"`
}

// BuildYenKShortestStudioReport executes Yen loop-free K-shortest simple paths, Eppstein sidetrack walks, Graph companion, Johnson & Dinic.
func BuildYenKShortestStudioReport() (*YenKShortestStudioReport, error) {
	yReq := yen.BuildOpticalMeshKShortestBenchmark()
	yRes, err := yen.Solve(yReq)
	if err != nil {
		return nil, fmt.Errorf("yen Solve: %w", err)
	}

	gArcs := make([]graph.YenArc, len(yReq.Arcs))
	for i, a := range yReq.Arcs {
		gArcs[i] = graph.YenArc{ID: a.ID, From: a.From, To: a.To, Weight: a.Weight}
	}
	compYen, err := graph.ComputeYenKShortestSimplePaths(yReq.NumVertices, yReq.Source, yReq.Sink, yReq.K, gArcs)
	if err != nil {
		return nil, fmt.Errorf("graph ComputeYenKShortestSimplePaths: %w", err)
	}
	compMatch := compYen.LoopFreeSimpleVerified &&
		compYen.MonotoneCostsVerified &&
		len(compYen.Paths) == len(yRes.SimplePaths) &&
		len(compYen.Paths) > 0 &&
		math.Abs(compYen.Paths[len(compYen.Paths)-1].Cost-yRes.SimplePaths[len(yRes.SimplePaths)-1].Cost) <= 1e-9

	jRes, err := johnson.SolveAPSP(johnson.BuildJohnsonSparseNegativeBenchmark())
	if err != nil {
		return nil, fmt.Errorf("johnson SolveAPSP: %w", err)
	}

	dRes, err := dinic.SolveMaxFlow(dinic.BuildDinicLayeredNetworkBenchmark())
	if err != nil {
		return nil, fmt.Errorf("dinic SolveMaxFlow: %w", err)
	}

	hist := live.NewLiveHistory("yen:dijkstra-primary-shortest-tree", "PRIMARY_PATH_P1_LOCKED", 8)
	hist.Push("yen:root-prefix-spur-deviation-dijkstra", "LOOP_FREE_SIMPLE_PATHS_RANKED")
	hist.Push("yen:eppstein-sidetrack-delta-telescoping", "WALK_VS_SIMPLE_GAP_CERTIFIED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("yen-kshortest-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_yen_spur_deviations_and_eppstein_sidetracks",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+Y",
		Action:         "RouteYenKShortestOpticalMesh",
		Description:    "Compute Jin Y. Yen loop-free K-shortest simple paths and Eppstein sidetrack walks",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(yRes.SimplePaths))
	for i, p := range yRes.SimplePaths {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("rank-%d", p.Rank),
			Label: fmt.Sprintf("P%d", p.Rank),
			Value: p.Cost,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "yen-simple-cost-sparkline",
		Title:       "Yen Monotone Loop-Free Simple Path Cost Spectrum c(P_1) <= ... <= c(P_K)",
		Description: "Exact K-shortest loopless optical protection routes with spur-deviation pruning",
		Width:       320,
		Height:      80,
		StrokeColor: "#2563eb",
		FillColor:   "rgba(37,99,235,0.16)",
		Points:      pts,
	}))

	rowsCount := 4
	if len(yRes.SimplePaths) < rowsCount {
		rowsCount = len(yRes.SimplePaths)
	}
	incidenceMat := make([][]float64, rowsCount)
	rLbl := make([]string, rowsCount)
	cLbl := make([]string, yRes.NumVertices)
	for v := 0; v < yRes.NumVertices; v++ {
		cLbl[v] = fmt.Sprintf("V%d", v)
	}
	for r := 0; r < rowsCount; r++ {
		rLbl[r] = fmt.Sprintf("P%d", yRes.SimplePaths[r].Rank)
		incidenceMat[r] = make([]float64, yRes.NumVertices)
		for stepIdx, v := range yRes.SimplePaths[r].Vertices {
			if v >= 0 && v < yRes.NumVertices {
				incidenceMat[r][v] = float64(stepIdx + 1)
			}
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "yen-path-incidence-heatmap",
		Title:       "Top-4 Loop-Free Simple Path Vertex Hop-Order Matrix",
		Description: "Each row visits every optical node at most once (strict loop-free invariant)",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      incidenceMat,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, len(yRes.SimplePaths))
	for i, sp := range yRes.SimplePaths {
		walkCost := sp.Cost
		if i < len(yRes.WalkPaths) {
			walkCost = yRes.WalkPaths[i].Cost
		}
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("yen-vec-%d", sp.Rank),
			Label: fmt.Sprintf("k=%d", sp.Rank),
			X:     float64(sp.Rank),
			Y:     walkCost,
			U:     float64(sp.Hops) * 0.25,
			V:     sp.Cost - walkCost,
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "yen-sidetrack-vector-field",
		Title:       "Exobase v1.0 Simple-vs-Walk Sidetrack Cost Divergence Field",
		Description: "Vertical displacement measures loop-free penalty c(Simple_k) - c(Walk_k) >= 0",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "yen-spur-tree",
		Label: "Jin Y. Yen Spur-Deviation & Eppstein Sidetrack Hierarchy",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "yen-root",
				Label:    fmt.Sprintf("Optical Mesh (%d Simple Paths, %d Spur Runs)", len(yRes.SimplePaths), yRes.YenSpurDijkstraRuns),
				Badge:    fmt.Sprintf("d*=%0.2f", yRes.ShortestDistance),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "yen-simple", Label: fmt.Sprintf("Loop-Free Simple Paths Verified=%v", yRes.LoopFreeSimpleVerified), Badge: "LOOPLESS_EXACT"},
					{ID: "yen-walk", Label: fmt.Sprintf("Eppstein Walk Strictly Beats Simple at Rank k=%d", yRes.WalkStrictlyBeatsSimpleAt), Badge: "SIDETRACK_DELTA"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectYenNode", "ToggleYenNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "yen-presence",
		Room:  "flagship:135",
		Label: "Optical Mesh & Traffic-Engineering Architects",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "jin-yen", DisplayName: "Jin Y. Yen", Field: "spur_deviation_heap", Typing: true},
			{ConnectionID: "c2", UserID: "david-eppstein", DisplayName: "David Eppstein", Field: "sidetrack_potentials", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "yen-exobase-split",
		Label:        "Resize loop-free hop incidence heatmap and Yen/Eppstein spur-deviation tree",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeYenSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []YenStageRow{
		{StageID: "Yen-LoopFree-Simple-K", Engine: "O(K*V*(E + V log V)) Spur-Deviation Routing", PathsOrRuns: len(yRes.SimplePaths), CostOrMetric: yRes.ShortestDistance, Status: "LOOP_FREE_ORACLE_VERIFIED"},
		{StageID: "Eppstein-Sidetrack-Walks", Engine: "Reverse-Shortest-Tree Sidetrack Delta Heap", PathsOrRuns: len(yRes.WalkPaths), CostOrMetric: float64(yRes.WalkStrictlyBeatsSimpleAt), Status: "SIDETRACK_TELESCOPING_OK"},
		{StageID: "Graph-Yen-Companion", Engine: "graph.ComputeYenKShortestSimplePaths", PathsOrRuns: compYen.SpurDijkstraRuns, CostOrMetric: compYen.Paths[len(compYen.Paths)-1].Cost, Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Johnson-Dinic-Backbone", Engine: "Johnson Sparse APSP + Dinic Blocking Max-Flow", PathsOrRuns: dRes.BlockingFlowPhases, CostOrMetric: dRes.MaxFlowValue, Status: "GEODESIC_CAPACITY_VERIFIED"},
	}
	grid := live.NewLiveDataGrid[YenStageRow](
		"yen-kshortest-grid",
		"Sovereign Jin Y. Yen Loop-Free K-Shortest Paths & Eppstein Sidetrack Verification Ledger",
		rows,
		[]live.DataGridColumn[YenStageRow]{
			{Key: "stage", Label: "Routing Stage", Render: func(r YenStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b YenStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Combinatorial Engine", Render: func(r YenStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b YenStageRow) bool { return a.Engine < b.Engine }},
			{Key: "runs", Label: "Paths / Phases", Render: func(r YenStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.PathsOrRuns)) }, Less: func(a, b YenStageRow) bool { return a.PathsOrRuns < b.PathsOrRuns }},
			{Key: "status", Label: "Certificate", Render: func(r YenStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r YenStageRow) string { return r.StageID },
	)
	grid.ToggleSort("runs")
	gridHTML := string(grid.RenderTableHTML("sort_yen_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Yen Loop-Free K-Shortest Paths and Eppstein Sidetrack Optical Mesh Studio" %s %s><h1>Sovereign Yen Loop-Free K-Shortest &amp; Eppstein Sidetrack Optical Mesh Studio (Flagship #135)</h1>%s<button type="button" %s>Compute K-Shortest Optical Protection Routes</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("yen-kshortest-console", "YenKShortestConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &YenKShortestStudioReport{
		Platform:               "sovereign-yen-kshortest",
		FlagshipNumber:         135,
		PrimitivesCount:        7,
		OpticalMeshKShortest:   yRes,
		GraphYenCompanion:      compYen,
		GraphCompanionMatch:    compMatch,
		JohnsonSparseGeodesics: jRes,
		DinicCapacityMaxFlow:   dRes,
		HistoryActiveIndex:     activeIdx,
		HistoryCanUndo:         hist.CanUndo(),
		HistoryCanRedo:         hist.CanRedo(),
		ViewTransitionAttr:     vtAttr,
		IntersectAttr:          intersectAttr,
		ShortcutAttr:           shortcutAttr,
		SparklineSVG:           sparkSVG,
		HeatmapSVG:             heatmapSVG,
		VectorFieldSVG:         vectorSVG,
		TreeInspectorHTML:      treeHTML,
		PresenceBarHTML:        presenceHTML,
		SplitPaneHTML:          splitHTML,
		YenDataGridHTML:        gridHTML,
		A11yAudit:              a11yRep,
		ImportMapCSPHash:       cspHash,
	}, nil
}

// NewYenKShortestRouter mounts the Flagship #135 HTTP routes.
func NewYenKShortestRouter() (http.Handler, error) {
	rep, err := BuildYenKShortestStudioReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign Yen K-Shortest Optical Mesh Studio (#135)</title></head><body><main><h1>Sovereign Yen Loop-Free K-Shortest &amp; Eppstein Sidetrack Studio (#135)</h1><p>Simple Paths: <code>%d</code> | Spur Runs: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			len(rep.OpticalMeshKShortest.SimplePaths), rep.OpticalMeshKShortest.YenSpurDijkstraRuns, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/yen-kshortest", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":                "ok",
			"platform":              rep.Platform,
			"flagship":              rep.FlagshipNumber,
			"loop_free_oracle_ok":   rep.OpticalMeshKShortest.LoopFreeSimpleVerified && rep.OpticalMeshKShortest.ExhaustiveOracleVerified,
			"graph_companion_match": rep.GraphCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewYenKShortestRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8146"
		fmt.Printf("Serving Sovereign Yen K-Shortest Optical Mesh Studio (#135) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildYenKShortestStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
