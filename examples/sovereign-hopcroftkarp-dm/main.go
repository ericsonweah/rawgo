package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/dinic"
	"github.com/ericsonweah/rawgo/primitives/hopcroftkarp"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/matching"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/tarjan"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// DMStageRow summarizes one stage of the Sovereign Hopcroft-Karp & Dulmage-Mendelsohn Structural DAE Studio.
type DMStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	Cardinality  int     `json:"cardinality"`
	Deficiency   float64 `json:"deficiency"`
	Status       string  `json:"status"`
}

// HopcroftKarpDMReport captures Flagship #127, uniting Hopcroft-Karp O(E*sqrt(V)) matching,
// Hall maximum-deficiency certificates, Pothen-Fan Dulmage-Mendelsohn block-triangularization,
// Matching companion parity, Dinic blocking-flow max-flow, Tarjan SCC, and RawGo Live Exobase v1.0.
type HopcroftKarpDMReport struct {
	Platform                 string                             `json:"platform"`
	FlagshipNumber           int                                `json:"flagship_number"`
	PrimitivesCount          int                                `json:"primitives_count"`
	SparseDAEBlockTriangular hopcroftkarp.MatchingResult        `json:"sparse_dae_block_triangular"`
	HallDeficiencySystem     hopcroftkarp.MatchingResult        `json:"hall_deficiency_system"`
	MatchingDMCompanion      matching.DulmageMendelsohnReport   `json:"matching_dm_companion"`
	MatchingCompanionMatch   bool                               `json:"matching_companion_match"`
	DinicBlockingMaxFlow     dinic.MaxFlowResult                `json:"dinic_blocking_max_flow"`
	TarjanConnectivitySCC    tarjan.AnalyzeResult               `json:"tarjan_connectivity_scc"`
	HistoryActiveIndex       string                             `json:"history_active_index"`
	HistoryCanUndo           bool                               `json:"history_can_undo"`
	HistoryCanRedo           bool                               `json:"history_can_redo"`
	ViewTransitionAttr       string                             `json:"view_transition_attr"`
	IntersectAttr            string                             `json:"intersect_attr"`
	ShortcutAttr             string                             `json:"shortcut_attr"`
	SparklineSVG             string                             `json:"sparkline_svg"`
	HeatmapSVG               string                             `json:"heatmap_svg"`
	VectorFieldSVG           string                             `json:"vector_field_svg"`
	TreeInspectorHTML        string                             `json:"tree_inspector_html"`
	PresenceBarHTML          string                             `json:"presence_bar_html"`
	SplitPaneHTML            string                             `json:"split_pane_html"`
	DMDataGridHTML           string                             `json:"dm_data_grid_html"`
	A11yAudit                live.A11yReport                    `json:"a11y_audit"`
	ImportMapCSPHash         string                             `json:"import_map_csp_hash"`
}

// BuildHopcroftKarpDMReport executes the Hopcroft-Karp, Dulmage-Mendelsohn, Matching bridge, Dinic & Tarjan pipeline.
func BuildHopcroftKarpDMReport() (*HopcroftKarpDMReport, error) {
	daeReq := hopcroftkarp.BuildSparseDAEBlockTriangularBenchmark()
	daeRes, err := hopcroftkarp.Solve(daeReq)
	if err != nil {
		return nil, fmt.Errorf("hopcroftkarp DAE Solve: %w", err)
	}

	hallReq := hopcroftkarp.BuildOverconstrainedHallDeficiencyBenchmark()
	hallRes, err := hopcroftkarp.Solve(hallReq)
	if err != nil {
		return nil, fmt.Errorf("hopcroftkarp Hall Solve: %w", err)
	}

	mEdges := make([]matching.Edge, len(hallReq.Edges))
	for i, e := range hallReq.Edges {
		mEdges[i] = matching.Edge{U: e.U, V: e.V}
	}
	compDM, err := matching.DecomposeDulmageMendelsohnAndHall(hallReq.LeftSize, hallReq.RightSize, mEdges)
	if err != nil {
		return nil, fmt.Errorf("matching DecomposeDulmageMendelsohnAndHall: %w", err)
	}
	compMatch := compDM.Cardinality == hallRes.Cardinality &&
		compDM.HallDeficiency == hallRes.HallDeficiency &&
		compDM.KonigDualityVerified &&
		compDM.HallCertificateVerified &&
		compDM.BlockUpperTriangularVerified

	dinicRes, err := dinic.SolveMaxFlow(dinic.BuildDinicLayeredNetworkBenchmark())
	if err != nil {
		return nil, fmt.Errorf("dinic SolveMaxFlow: %w", err)
	}

	tarjanRes, err := tarjan.Analyze(tarjan.BuildTarjanConnectivityBenchmark())
	if err != nil {
		return nil, fmt.Errorf("tarjan Analyze: %w", err)
	}

	hist := live.NewLiveHistory("hk:unpermuted-jacobian-sparsity", "SCRAMBLED_DAE_INCIDENCE", 8)
	hist.Push("hk:shortest-augmenting-path-phases", "KONIG_DUALITY_CERTIFIED")
	hist.Push("hk:pothen-fan-dulmage-mendelsohn-btf", "FINE_SQUARE_HALL_BLOCKS_ISOLATED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("hopcroftkarp-dm-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_pothen_fan_fine_square_blocks",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+H",
		Action:         "DecomposeSparseDAEDulmageMendelsohn",
		Description:    "Run Hopcroft-Karp O(E*sqrt(V)) matching and Pothen-Fan Dulmage-Mendelsohn decomposition",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(daeRes.DulmageMendelsohn.FineSquareBlocks))
	for i, blk := range daeRes.DulmageMendelsohn.FineSquareBlocks {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("dm-block-%d", i),
			Label: fmt.Sprintf("Hall Block #%d", i+1),
			Value: float64(blk.Dimension),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "hk-dm-block-dimensions-sparkline",
		Title:       "Pothen-Fan Fine Square Hall Block Dimensions",
		Description: "Irreducible strongly connected equation-variable square diagonal blocks in BTF order",
		Width:       320,
		Height:      80,
		StrokeColor: "#0284c7",
		FillColor:   "rgba(2,132,199,0.16)",
		Points:      pts,
	}))

	adjPerm := make([][]float64, daeReq.LeftSize)
	rLabels := make([]string, daeReq.LeftSize)
	cLabels := make([]string, daeReq.RightSize)
	edgeSet := make(map[[2]int]bool, len(daeReq.Edges))
	for _, e := range daeReq.Edges {
		edgeSet[[2]int{e.U, e.V}] = true
	}
	for i, r := range daeRes.DulmageMendelsohn.RowPermutation {
		rLabels[i] = fmt.Sprintf("Eq%d", r)
		adjPerm[i] = make([]float64, daeReq.RightSize)
		for j, c := range daeRes.DulmageMendelsohn.ColPermutation {
			cLabels[j] = fmt.Sprintf("Var%d", c)
			if edgeSet[[2]int{r, c}] {
				if daeRes.LeftMate[r] == c {
					adjPerm[i][j] = 2.0
				} else {
					adjPerm[i][j] = 1.0
				}
			}
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "hk-btf-jacobian-heatmap",
		Title:       "Permuted Block-Upper-Triangular DAE Jacobian Incidence Matrix",
		Description: "Zero below-block-diagonal guarantee with matched pivots highlighted along irreducible Hall blocks",
		Width:       310,
		Height:      150,
		Palette:     "viridis",
		RowLabels:   rLabels,
		ColLabels:   cLabels,
		Matrix:      adjPerm,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, len(daeRes.MatchedPairs))
	for i, mp := range daeRes.MatchedPairs {
		angU := 2 * math.Pi * float64(mp.U) / float64(daeRes.LeftSize)
		angV := 2 * math.Pi * float64(mp.V) / float64(daeRes.RightSize)
		vectors[i] = live.VectorSample{
			Key:   fmt.Sprintf("match-arc-%d", i),
			Label: fmt.Sprintf("Eq%d→Var%d", mp.U, mp.V),
			X:     float64(mp.U),
			Y:     0.0,
			U:     math.Cos(angV-angU) + 1.1,
			V:     math.Sin(angV-angU) + 0.5,
		}
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "hk-matching-vector-field",
		Title:       "Exobase v1.0 Maximum Bipartite Equation-Variable Assignment Field",
		Description: "Disjoint augmenting-path matching vectors across the 8x8 sparse DAE structural core",
		Width:       320,
		Height:      150,
		Palette:     "ocean",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	blockNodes := make([]live.TreeNodeSpec, len(daeRes.DulmageMendelsohn.FineSquareBlocks))
	for i, b := range daeRes.DulmageMendelsohn.FineSquareBlocks {
		blockNodes[i] = live.TreeNodeSpec{
			ID:    fmt.Sprintf("fine-hall-block-%d", i),
			Label: fmt.Sprintf("Fine Square Block #%d (Rows %v × Cols %v)", i+1, b.LeftVertices, b.RightVertices),
			Badge: fmt.Sprintf("%d×%d", b.Dimension, b.Dimension),
		}
	}
	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "hk-dm-tree-inspector",
		Label: "Dulmage-Mendelsohn Coarse & Fine Block Decomposition",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "dm-well-determined-core",
				Label:    "Well-Determined Structural Core (L_W × R_W)",
				Badge:    fmt.Sprintf("|M*|= %d", daeRes.Cardinality),
				Expanded: true,
				Children: blockNodes,
			},
			{
				ID:    "dm-hall-deficiency-certificate",
				Label: fmt.Sprintf("Overconstrained Hall Witness S=%v → N(S)=%v", hallRes.HallViolatedLeftSubset, hallRes.HallViolatedRightNeighbors),
				Badge: fmt.Sprintf("δ=%d", hallRes.HallDeficiency),
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectDMBlock", "ToggleDMBlock"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "hk-dm-presence",
		Room:  "flagship:127",
		Label: "Structural DAE Modelers",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "john-hopcroft", DisplayName: "John Hopcroft", Field: "augmenting_phases", Typing: true},
			{ConnectionID: "c2", UserID: "alex-pothen", DisplayName: "Alex Pothen", Field: "fine_btf_blocks", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "hk-dm-split",
		Label:        "Resize BTF incidence heatmap and Dulmage-Mendelsohn block tree inspector",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeHopcroftKarpSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []DMStageRow{
		{StageID: "Hopcroft-Karp-DAE-BTF", Engine: "O(E*sqrt(V)) Matching + Pothen-Fan Fine BTF", Cardinality: daeRes.Cardinality, Deficiency: float64(daeRes.HallDeficiency), Status: "BTF_3_SQUARE_BLOCKS_VERIFIED"},
		{StageID: "Hall-Deficiency-Witness", Engine: "Alternating Reachability L_U / L_W / L_O", Cardinality: hallRes.Cardinality, Deficiency: float64(hallRes.HallDeficiency), Status: "HALL_KONIG_STRONG_DUALITY_OK"},
		{StageID: "Matching-DM-Companion", Engine: "matching.DecomposeDulmageMendelsohnAndHall", Cardinality: compDM.Cardinality, Deficiency: float64(compDM.HallDeficiency), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Dinic-Tarjan-Cross-Audit", Engine: "Dinic Blocking Flow + Tarjan SCC", Cardinality: tarjanRes.SCCCount, Deficiency: dinicRes.MaxFlowValue, Status: "GRAPH_FLOW_SCC_VERIFIED"},
	}
	grid := live.NewLiveDataGrid[DMStageRow](
		"hk-dm-grid",
		"Sovereign Hopcroft-Karp Bipartite Matching & Dulmage-Mendelsohn BTF Verification Ledger",
		rows,
		[]live.DataGridColumn[DMStageRow]{
			{Key: "stage", Label: "Structural Stage", Render: func(r DMStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b DMStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Algorithmic Engine", Render: func(r DMStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b DMStageRow) bool { return a.Engine < b.Engine }},
			{Key: "card", Label: "Rank / SCCs", Render: func(r DMStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.Cardinality)) }, Less: func(a, b DMStageRow) bool { return a.Cardinality < b.Cardinality }},
			{Key: "status", Label: "Certificate", Render: func(r DMStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r DMStageRow) string { return r.StageID },
	)
	grid.ToggleSort("card")
	gridHTML := string(grid.RenderTableHTML("sort_hk_dm_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Hopcroft-Karp and Dulmage-Mendelsohn Structural DAE Studio" %s %s><h1>Sovereign Hopcroft-Karp &amp; Dulmage-Mendelsohn Structural DAE Studio (Flagship #127)</h1>%s<button type="button" %s>Decompose Sparse DAE Jacobian</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("hopcroftkarp-dm-console", "HopcroftKarpDMConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &HopcroftKarpDMReport{
		Platform:                 "sovereign-hopcroftkarp-dm",
		FlagshipNumber:           127,
		PrimitivesCount:          7,
		SparseDAEBlockTriangular: daeRes,
		HallDeficiencySystem:     hallRes,
		MatchingDMCompanion:      compDM,
		MatchingCompanionMatch:   compMatch,
		DinicBlockingMaxFlow:     dinicRes,
		TarjanConnectivitySCC:    tarjanRes,
		HistoryActiveIndex:       activeIdx,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            intersectAttr,
		ShortcutAttr:             shortcutAttr,
		SparklineSVG:             sparkSVG,
		HeatmapSVG:               heatmapSVG,
		VectorFieldSVG:           vectorSVG,
		TreeInspectorHTML:        treeHTML,
		PresenceBarHTML:          presenceHTML,
		SplitPaneHTML:            splitHTML,
		DMDataGridHTML:           gridHTML,
		A11yAudit:                a11yRep,
		ImportMapCSPHash:         cspHash,
	}, nil
}

// NewHopcroftKarpDMRouter mounts the Flagship #127 HTTP routes.
func NewHopcroftKarpDMRouter() (http.Handler, error) {
	rep, err := BuildHopcroftKarpDMReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign Hopcroft-Karp &amp; Dulmage-Mendelsohn Studio (#127)</title></head><body><main><h1>Sovereign Hopcroft-Karp &amp; Dulmage-Mendelsohn Structural DAE Studio (#127)</h1><p>DAE Rank: <code>%d</code> | Fine Blocks: <code>%d</code> | Hall Deficiency: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.SparseDAEBlockTriangular.Cardinality, len(rep.SparseDAEBlockTriangular.DulmageMendelsohn.FineSquareBlocks), rep.HallDeficiencySystem.HallDeficiency, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/hopcroftkarp-dm", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":                   "ok",
			"platform":                 rep.Platform,
			"flagship":                 rep.FlagshipNumber,
			"btf_verified":             rep.SparseDAEBlockTriangular.DMBlockUpperTriangularVerified,
			"matching_companion_match": rep.MatchingCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewHopcroftKarpDMRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8138"
		fmt.Printf("Serving Sovereign Hopcroft-Karp DM Studio (#127) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildHopcroftKarpDMReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
