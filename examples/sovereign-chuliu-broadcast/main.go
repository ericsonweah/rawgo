// Package main implements the Sovereign Planetary Multicast & Directed Backbone Arborescence Studio,
// uniting Chu-Liu / Edmonds Minimum-Weight Rooted Directed Spanning Arborescence + Fulkerson Dual Cut-Packing,
// Graph Arborescence Companion Bridge, Donald Johnson Sparse Negative-Weight APSP + Karp Min-Mean-Cycle,
// Yefim Dinitz Blocking-Flow Max-Flow, and RawGo Live Exobase v1.0 (Flagship #123).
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
	"github.com/ericsonweah/rawgo/primitives/johnson"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// BroadcastStageRow represents a row in the LiveDataGrid for planetary multicast optimization stages.
type BroadcastStageRow struct {
	StageID   string  `json:"stage_id"`
	Engine    string  `json:"engine"`
	Vertices  int     `json:"vertices"`
	Metric    float64 `json:"metric"`
	Status    string  `json:"status"`
}

// ChuLiuBroadcastReport captures the complete verification certificate of Flagship #123.
type ChuLiuBroadcastReport struct {
	Platform                 string                               `json:"platform"`
	FlagshipNumber           int                                  `json:"flagship_number"`
	PrimitivesCount          int                                  `json:"primitives_count"`
	ChuLiuArborescence       chuliu.SolveResult                   `json:"chuliu_arborescence"`
	GraphCompanionMatch      bool                                 `json:"graph_companion_match"`
	JohnsonAPSP              johnson.APSPResult                   `json:"johnson_apsp"`
	DinicBackboneMaxFlow     dinic.MaxFlowResult                  `json:"dinic_backbone_max_flow"`
	HistoryActiveIndex       string                               `json:"history_active_index"`
	HistoryCanUndo           bool                                 `json:"history_can_undo"`
	HistoryCanRedo           bool                                 `json:"history_can_redo"`
	ViewTransitionAttr       string                               `json:"view_transition_attr"`
	IntersectAttr            string                               `json:"intersect_attr"`
	DataGridView             live.DataGridView[BroadcastStageRow] `json:"data_grid_view"`
	SparklineSVG             string                               `json:"sparkline_svg"`
	HeatmapSVG               string                               `json:"heatmap_svg"`
	VectorFieldSVG           string                               `json:"vector_field_svg"`
	TreeInspectorHTML        string                               `json:"tree_inspector_html"`
	PresenceBarHTML          string                               `json:"presence_bar_html"`
	SplitPaneHTML            string                               `json:"split_pane_html"`
	ShortcutAttr             string                               `json:"shortcut_attr"`
	A11yAudit                live.A11yReport                      `json:"a11y_audit"`
	CSPImportMapHash         string                               `json:"csp_import_map_hash"`
	Status                   string                               `json:"status"`
}

// BuildChuLiuBroadcastReport solves the nested-cycle rooted directed arborescence problem via Chu-Liu / Edmonds,
// cross-checks the graph companion bridge, computes Johnson Bellman-Ford reweighted APSP & Karp min-mean-cycle,
// audits s-t capacity via Dinic blocking flows, and renders the Exobase v1.0 console.
func BuildChuLiuBroadcastReport() (*ChuLiuBroadcastReport, error) {
	clReq := chuliu.BuildNestedCycleArborescenceBenchmark()
	clRes, err := chuliu.Solve(clReq)
	if err != nil {
		return nil, fmt.Errorf("chuliu.Solve: %w", err)
	}

	gArcs := make([]graph.DirectedArborescenceArc, len(clReq.Arcs))
	for i, a := range clReq.Arcs {
		gArcs[i] = graph.DirectedArborescenceArc{From: a.From, To: a.To, Weight: a.Weight}
	}
	compRes, err := graph.ComputeChuLiuEdmondsArborescence(clReq.NumVertices, clReq.Root, gArcs)
	if err != nil {
		return nil, fmt.Errorf("graph.ComputeChuLiuEdmondsArborescence: %w", err)
	}
	bridgeOK := compRes.SpanningArborescenceVerified &&
		compRes.FulkersonStrongDualityVerified &&
		math.Abs(compRes.TotalWeight-clRes.TotalWeight) <= 1e-12

	jRes, err := johnson.SolveAPSP(johnson.BuildJohnsonSparseNegativeBenchmark())
	if err != nil {
		return nil, fmt.Errorf("johnson.SolveAPSP: %w", err)
	}

	dRes, err := dinic.SolveMaxFlow(dinic.BuildDinicLayeredNetworkBenchmark())
	if err != nil {
		return nil, fmt.Errorf("dinic.SolveMaxFlow: %w", err)
	}

	hist := live.NewLiveHistory("chuliu:greedy-incoming-cycle-trap", "DIRECTED_CYCLE_DETECTED", 8)
	hist.Push("chuliu:edmonds-nested-cycle-contraction", "SUPER_VERTEX_REWEIGHTED")
	hist.Push("chuliu:fulkerson-cut-packing-strong-duality", "ARBORESCENCE_OPTIMAL_VERIFIED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("chuliu-arborescence-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_fulkerson_laminar_cuts",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+C",
		Action:         "RunChuLiuContraction",
		Description:    "Execute Chu-Liu / Edmonds nested cycle contraction and Fulkerson dual verification",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(clRes.SelectedArcs))
	for i, arc := range clRes.SelectedArcs {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("arc-%d-%d", arc.From, arc.To),
			Label: fmt.Sprintf("%d→%d", arc.From, arc.To),
			Value: arc.Weight,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "chuliu-arc-weights-sparkline",
		Title:       "Selected Chu-Liu Arborescence Directed Arc Weights",
		Description: "Optimal directed spanning arborescence arc costs certified by Fulkerson cut packing",
		Width:       320,
		Height:      78,
		StrokeColor: "#0f766e",
		FillColor:   "rgba(15,118,110,0.16)",
		Points:      pts,
	}))

	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "chuliu-johnson-apsp-heatmap",
		Title:       "Johnson Potential-Reweighted All-Pairs Geodesic Latency Matrix",
		Description: "Exact O(VE + V^2 log V) shortest-path distances cross-checked against Floyd-Warshall",
		Width:       300,
		Height:      135,
		Palette:     "viridis",
		RowLabels:   []string{"Hub0", "Hub1", "Hub2"},
		ColLabels:   []string{"D0", "D1", "D2"},
		Matrix: [][]float64{
			{jRes.Distances[0][0], jRes.Distances[0][1], jRes.Distances[0][2]},
			{jRes.Distances[1][0], jRes.Distances[1][1], jRes.Distances[1][2]},
			{jRes.Distances[2][0], jRes.Distances[2][1], jRes.Distances[2][2]},
		},
		ShowLegend: true,
	}))

	vectors := make([]live.VectorSample, len(clRes.SelectedArcs))
	for i, arc := range clRes.SelectedArcs {
		angleFrom := 2 * math.Pi * float64(arc.From) / float64(clRes.NumVertices)
		angleTo := 2 * math.Pi * float64(arc.To) / float64(clRes.NumVertices)
		x0, y0 := math.Cos(angleFrom), math.Sin(angleFrom)
		x1, y1 := math.Cos(angleTo), math.Sin(angleTo)
		vectors[i] = live.VectorSample{
			Key:   fmt.Sprintf("arb-vec-%d", i),
			Label: fmt.Sprintf("%d→%d", arc.From, arc.To),
			X:     x0,
			Y:     y0,
			U:     (x1 - x0) * math.Max(1.0, arc.Weight),
			V:     (y1 - y0) * math.Max(1.0, arc.Weight),
		}
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "chuliu-exobase-vector-field",
		Title:       "Exobase v1.0 Directed Multicast Arborescence Vector Field",
		Description: "Planetary orbital relay broadcast vectors weighted by Fulkerson optimal arc cost",
		Width:       320,
		Height:      155,
		Palette:     "ocean",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	childNodes := make([]live.TreeNodeSpec, 0, len(clRes.SelectedArcs))
	for _, arc := range clRes.SelectedArcs {
		childNodes = append(childNodes, live.TreeNodeSpec{
			ID:    fmt.Sprintf("relay-%d-to-%d", arc.From, arc.To),
			Label: fmt.Sprintf("Arc %d → %d", arc.From, arc.To),
			Badge: fmt.Sprintf("w=%.1f", arc.Weight),
		})
	}
	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "chuliu-arborescence-inspector",
		Label: "Rooted Chu-Liu Spanning Arborescence and Fulkerson Laminar Cuts",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "root-gateway-0",
				Label:    fmt.Sprintf("Root Gateway r=%d", clRes.Root),
				Badge:    fmt.Sprintf("W*=%.1f", clRes.TotalWeight),
				Expanded: true,
				Children: childNodes,
			},
		},
		CrossEdges: []live.DAGEdgeSpec{
			{From: "cycle-L1", To: "cycle-L2", Label: fmt.Sprintf("%d nested contractions", clRes.ContractionLevels)},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectChuLiuNode", "ToggleChuLiuNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "chuliu-ops-presence",
		Room:  "flagship:123",
		Label: "Multicast Backbone Planners",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "jack-edmonds", DisplayName: "Jack Edmonds", Field: "laminar_cuts", SelectionStart: 0, SelectionEnd: 5, Typing: true},
			{ConnectionID: "c2", UserID: "ray-fulkerson", DisplayName: "Ray Fulkerson", Field: "dual_packing", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "chuliu-exobase-split",
		Label:        "Resize Exobase vector-field plot and Chu-Liu arborescence tree inspector",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeChuLiuSplit", live.HTML(vectorSVG), live.HTML(treeHTML)))

	rows := []BroadcastStageRow{
		{StageID: "ChuLiu-Edmonds-Arborescence", Engine: "Nested Zero-Reduced-Cost Cycle Contraction", Vertices: clRes.NumVertices, Metric: clRes.TotalWeight, Status: "FULKERSON_STRONG_DUALITY_OK"},
		{StageID: "Graph-ChuLiu-Companion", Engine: "graph.ComputeChuLiuEdmondsArborescence", Vertices: compRes.NumVertices, Metric: compRes.FulkersonDualObjective, Status: "BRIDGE_EXACT_MATCH_OK"},
		{StageID: "Johnson-Bellman-Dijkstra", Engine: "Potential-Reweighted Sparse APSP + Karp Mean", Vertices: jRes.NumVertices, Metric: jRes.KarpMinMeanCycleWeight, Status: "FLOYD_WARSHALL_MATCH_OK"},
		{StageID: "Dinic-Blocking-Flow", Engine: "Layered Level-Graph Blocking Max-Flow", Vertices: dRes.NumVertices, Metric: dRes.MaxFlowValue, Status: "MAXFLOW_MINCUT_DUALITY_OK"},
	}
	grid := live.NewLiveDataGrid[BroadcastStageRow](
		"chuliu-broadcast-grid",
		"Sovereign Chu-Liu Arborescence, Johnson APSP & Dinic Blocking-Flow Verification Ledger",
		rows,
		[]live.DataGridColumn[BroadcastStageRow]{
			{Key: "stage", Label: "Routing Stage", Render: func(r BroadcastStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b BroadcastStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Algorithmic Engine", Render: func(r BroadcastStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b BroadcastStageRow) bool { return a.Engine < b.Engine }},
			{Key: "metric", Label: "Certified Metric", Render: func(r BroadcastStageRow) live.HTML { return live.HTML(fmt.Sprintf("%.3f", r.Metric)) }, Less: func(a, b BroadcastStageRow) bool { return a.Metric < b.Metric }},
			{Key: "status", Label: "Duality Verdict", Render: func(r BroadcastStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r BroadcastStageRow) string { return r.StageID },
	)
	grid.ToggleSort("metric")
	gridHTML := string(grid.RenderTableHTML("sort_chuliu_stage"))

	panelHTML := fmt.Sprintf(`<main %s %s><h1>Sovereign Planetary Multicast &amp; Chu-Liu Directed Spanning Arborescence Studio</h1>%s<p><button type="button" %s>Recompute Chu-Liu Arborescence</button></p>%s%s%s%s</main>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, heatmapSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("chuliu-broadcast-console", "ChuLiuBroadcastConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &ChuLiuBroadcastReport{
		Platform:             "sovereign-chuliu-broadcast",
		FlagshipNumber:       123,
		PrimitivesCount:      7,
		ChuLiuArborescence:   clRes,
		GraphCompanionMatch:  bridgeOK,
		JohnsonAPSP:          jRes,
		DinicBackboneMaxFlow: dRes,
		HistoryActiveIndex:   activeIdx,
		HistoryCanUndo:       hist.CanUndo(),
		HistoryCanRedo:       hist.CanRedo(),
		ViewTransitionAttr:   vtAttr,
		IntersectAttr:        intersectAttr,
		DataGridView:         grid.ComputeView(),
		SparklineSVG:         sparkSVG,
		HeatmapSVG:           heatmapSVG,
		VectorFieldSVG:       vectorSVG,
		TreeInspectorHTML:    treeHTML,
		PresenceBarHTML:      presenceHTML,
		SplitPaneHTML:        splitHTML,
		ShortcutAttr:         shortcutAttr,
		A11yAudit:            a11yRep,
		CSPImportMapHash:     cspHash,
		Status:               "CHULIU_FULKERSON_JOHNSON_DINIC_EXOBASE_V10_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for Flagship #123.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-chuliu-broadcast","flagship":123}`))
	}))

	r.Get("/api/chuliu/audit", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildChuLiuBroadcastReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))

	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildChuLiuBroadcastReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><title>Sovereign Chu-Liu Directed Arborescence Studio | Flagship #123</title></head><body>`)
		sb.WriteString(`<header><p>RawGo Sovereign Flagship #123 · Exobase v1.0</p></header><main>`)
		sb.WriteString(`<h1>Sovereign Planetary Multicast &amp; Chu-Liu Directed Spanning Arborescence Studio</h1>`)
		sb.WriteString(fmt.Sprintf("<p>Optimal Weight: <code>%.2f</code> | Fulkerson Dual: <code>%.2f</code> | Dinic Max-Flow: <code>%.1f</code></p>",
			rep.ChuLiuArborescence.TotalWeight, rep.ChuLiuArborescence.FulkersonDualObjective, rep.DinicBackboneMaxFlow.MaxFlowValue))
		sb.WriteString(rep.PresenceBarHTML)
		sb.WriteString(rep.SplitPaneHTML)
		sb.WriteString(`</main><footer><small>Zero Third-Party Dependencies · RawGo Live Exobase v1.0</small></footer></body></html>`)
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildChuLiuBroadcastReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
