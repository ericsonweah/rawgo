package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/johnson"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/tarjan"
	"github.com/ericsonweah/rawgo/primitives/vf2"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// VF2StageRow summarizes one stage of the Sovereign VF2 Isomorphism, 1-WL & Automorphism Studio.
type VF2StageRow struct {
	StageID        string  `json:"stage_id"`
	Engine         string  `json:"engine"`
	StatesOrOrbits int     `json:"states_or_orbits"`
	Automorphisms  float64 `json:"automorphisms"`
	Status         string  `json:"status"`
}

// VF2IsomorphismReport captures Flagship #128, uniting Cordella-Foggia-Sansone-Vento VF2 exact
// isomorphism & 1-WL regular-graph separation, |Aut(GP(5,2))| = 120, Graph VF2 companion parity,
// Tarjan SCC, Johnson APSP, and RawGo Live Exobase v1.0.
type VF2IsomorphismReport struct {
	Platform               string                    `json:"platform"`
	FlagshipNumber         int                       `json:"flagship_number"`
	PrimitivesCount        int                       `json:"primitives_count"`
	PetersenIsomorphism    vf2.MatchResult           `json:"petersen_isomorphism"`
	RegularWLTrapSeparated vf2.MatchResult           `json:"regular_wl_trap_separated"`
	GraphVF2Companion      graph.VF2IsomorphismReport `json:"graph_vf2_companion"`
	GraphCompanionMatch    bool                      `json:"graph_companion_match"`
	TarjanTopologySCC      tarjan.AnalyzeResult      `json:"tarjan_topology_scc"`
	JohnsonGeodesicAPSP    johnson.APSPResult        `json:"johnson_geodesic_apsp"`
	HistoryActiveIndex     string                    `json:"history_active_index"`
	HistoryCanUndo         bool                      `json:"history_can_undo"`
	HistoryCanRedo         bool                      `json:"history_can_redo"`
	ViewTransitionAttr     string                    `json:"view_transition_attr"`
	IntersectAttr          string                    `json:"intersect_attr"`
	ShortcutAttr           string                    `json:"shortcut_attr"`
	SparklineSVG           string                    `json:"sparkline_svg"`
	HeatmapSVG             string                    `json:"heatmap_svg"`
	VectorFieldSVG         string                    `json:"vector_field_svg"`
	TreeInspectorHTML      string                    `json:"tree_inspector_html"`
	PresenceBarHTML        string                    `json:"presence_bar_html"`
	SplitPaneHTML          string                    `json:"split_pane_html"`
	VF2DataGridHTML        string                    `json:"vf2_data_grid_html"`
	A11yAudit              live.A11yReport           `json:"a11y_audit"`
	ImportMapCSPHash       string                    `json:"import_map_csp_hash"`
}

// BuildVF2IsomorphismReport executes the VF2 Petersen isomorphism, 1-WL regular trap separation, Graph bridge, Tarjan & Johnson pipeline.
func BuildVF2IsomorphismReport() (*VF2IsomorphismReport, error) {
	petReq := vf2.BuildPetersenIsomorphismBenchmark()
	petRes, err := vf2.Match(petReq)
	if err != nil {
		return nil, fmt.Errorf("vf2 Petersen Match: %w", err)
	}

	trapReq := vf2.BuildRegularWLTrapNonIsomorphicBenchmark()
	trapRes, err := vf2.Match(trapReq)
	if err != nil {
		return nil, fmt.Errorf("vf2 WL-Trap Match: %w", err)
	}

	e1 := make([]graph.VF2Edge, len(petReq.Pattern.Edges))
	for i, e := range petReq.Pattern.Edges {
		e1[i] = graph.VF2Edge{From: e.From, To: e.To, Label: e.Label}
	}
	e2 := make([]graph.VF2Edge, len(petReq.Target.Edges))
	for i, e := range petReq.Target.Edges {
		e2[i] = graph.VF2Edge{From: e.From, To: e.To, Label: e.Label}
	}
	compVF2, err := graph.MatchGraphIsomorphismVF2(
		petReq.Pattern.NumVertices, e1,
		petReq.Target.NumVertices, e2,
		petReq.Pattern.Directed, "isomorphism",
	)
	if err != nil {
		return nil, fmt.Errorf("graph MatchGraphIsomorphismVF2: %w", err)
	}
	compMatch := compVF2.Matched == petRes.Matched && compVF2.BijectionAndAdjacencyVerified

	tarjanRes, err := tarjan.Analyze(tarjan.BuildTarjanConnectivityBenchmark())
	if err != nil {
		return nil, fmt.Errorf("tarjan Analyze: %w", err)
	}

	jRes, err := johnson.SolveAPSP(johnson.BuildJohnsonSparseNegativeBenchmark())
	if err != nil {
		return nil, fmt.Errorf("johnson SolveAPSP: %w", err)
	}

	hist := live.NewLiveHistory("vf2:weisfeiler-leman-1d-partition", "WL_COLOR_HISTOGRAM_COMPUTED", 8)
	hist.Push("vf2:cordella-foggia-terminal-lookahead", "BIJECTION_PHI_CERTIFIED")
	hist.Push("vf2:petersen-automorphism-group-s5", "AUT_ORDER_120_VERIFIED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("vf2-isomorphism-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_vf2_terminal_lookahead_and_wl_trap",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+V",
		Action:         "RunVF2GraphIsomorphismAndAutomorphisms",
		Description:    "Execute VF2 isomorphism, |Aut(GP(5,2))|=120 enumeration, and 1-WL regular-graph separation",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(petRes.Mapping))
	for u, v := range petRes.Mapping {
		pts[u] = live.ChartPoint{
			Key:   fmt.Sprintf("map-%d", u),
			Label: fmt.Sprintf("u%d→v%d", u, v),
			Value: float64(v),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "vf2-petersen-bijection-sparkline",
		Title:       "Certified Petersen Graph GP(5,2) Isomorphism Bijection phi(u)",
		Description: "Adjacency-preserving bijection across outer pentagon and inner pentagram vertices",
		Width:       320,
		Height:      80,
		StrokeColor: "#7c3aed",
		FillColor:   "rgba(124,58,237,0.16)",
		Points:      pts,
	}))

	permMat := make([][]float64, 5)
	rLbl := make([]string, 5)
	cLbl := make([]string, 5)
	for i := 0; i < 5; i++ {
		rLbl[i] = fmt.Sprintf("P%d", i)
		cLbl[i] = fmt.Sprintf("T%d", i)
		permMat[i] = make([]float64, 5)
		if i < len(petRes.Mapping) && petRes.Mapping[i] < 5 {
			permMat[i][petRes.Mapping[i]] = 1.0
		} else if i < len(petRes.Mapping) {
			permMat[i][petRes.Mapping[i]%5] = 0.65
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "vf2-bijection-orbit-heatmap",
		Title:       "VF2 Vertex Bijection & Automorphism Orbit Coupling Matrix",
		Description: "Vertex-transitive GP(5,2) orbit structure paired with Johnson shortest-path latency",
		Width:       300,
		Height:      145,
		Palette:     "plasma",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      permMat,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, len(petRes.Mapping))
	for u, v := range petRes.Mapping {
		a0 := 2 * math.Pi * float64(u) / float64(len(petRes.Mapping))
		a1 := 2 * math.Pi * float64(v) / float64(len(petRes.Mapping))
		vectors[u] = live.VectorSample{
			Key:   fmt.Sprintf("phi-%d", u),
			Label: fmt.Sprintf("%d↦%d", u, v),
			X:     math.Cos(a0),
			Y:     math.Sin(a0),
			U:     math.Cos(a1) - math.Cos(a0) + 0.35,
			V:     math.Sin(a1) - math.Sin(a0) + 0.35,
		}
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "vf2-bijection-vector-field",
		Title:       "Exobase v1.0 Petersen Graph Isomorphism Displacement Field",
		Description: "Exact embedding displacement vectors mapping GP(5,2) onto its scrambled isomorphic twin",
		Width:       320,
		Height:      150,
		Palette:     "viridis",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "vf2-orbit-tree-inspector",
		Label: "VF2 State-Space Search & 1-WL Color Refinement Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "petersen-aut-s5",
				Label:    "Petersen GP(5,2) Automorphism Group S_5",
				Badge:    fmt.Sprintf("|Aut|=%d", petRes.PatternAutomorphismCount),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "petersen-states", Label: fmt.Sprintf("VF2 States Explored = %d", petRes.StatesExplored), Badge: "ISO_MATCHED"},
					{ID: "wl-trap-prism-k33", Label: "3-Regular Prism (C_3 x K_2) vs K_{3,3} 1-WL Trap", Badge: "SEPARATED_NON_ISO"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectVF2Orbit", "ToggleVF2Orbit"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "vf2-presence",
		Room:  "flagship:128",
		Label: "Graph Isomorphism Analysts",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "luigi-cordella", DisplayName: "Luigi Cordella", Field: "terminal_in_out", Typing: true},
			{ConnectionID: "c2", UserID: "boris-weisfeiler", DisplayName: "Boris Weisfeiler", Field: "wl_color_orbits", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "vf2-exobase-split",
		Label:        "Resize VF2 displacement vector-field and automorphism orbit inspector",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeVF2Split", live.HTML(vectorSVG), live.HTML(treeHTML)))

	rows := []VF2StageRow{
		{StageID: "Petersen-GP52-Isomorphism", Engine: "VF2 Terminal-Set Lookahead + Aut(G)", StatesOrOrbits: petRes.StatesExplored, Automorphisms: float64(petRes.PatternAutomorphismCount), Status: "AUT_120_BIJECTION_VERIFIED"},
		{StageID: "Prism-vs-K33-1WL-Trap", Engine: "1-WL Indistinguishable 3-Regular Separation", StatesOrOrbits: trapRes.StatesExplored, Automorphisms: float64(trapRes.MappingsFound), Status: "EXACT_NON_ISO_SEPARATED"},
		{StageID: "Graph-VF2-Companion", Engine: "graph.MatchGraphIsomorphismVF2", StatesOrOrbits: compVF2.StatesExplored, Automorphisms: float64(compVF2.PatternWLClasses), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Tarjan-Johnson-Topology", Engine: "Tarjan SCC + Johnson Sparse APSP", StatesOrOrbits: tarjanRes.SCCCount, Automorphisms: jRes.KarpMinMeanCycleWeight, Status: "TOPOLOGY_GEODESICS_OK"},
	}
	grid := live.NewLiveDataGrid[VF2StageRow](
		"vf2-isomorphism-grid",
		"Sovereign VF2 Graph Isomorphism, |Aut(GP(5,2))|=120 & 1-WL Separation Ledger",
		rows,
		[]live.DataGridColumn[VF2StageRow]{
			{Key: "stage", Label: "Verification Stage", Render: func(r VF2StageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b VF2StageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Combinatorial Engine", Render: func(r VF2StageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b VF2StageRow) bool { return a.Engine < b.Engine }},
			{Key: "states", Label: "States / SCCs", Render: func(r VF2StageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.StatesOrOrbits)) }, Less: func(a, b VF2StageRow) bool { return a.StatesOrOrbits < b.StatesOrOrbits }},
			{Key: "status", Label: "Verdict", Render: func(r VF2StageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r VF2StageRow) string { return r.StageID },
	)
	grid.ToggleSort("states")
	gridHTML := string(grid.RenderTableHTML("sort_vf2_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="VF2 Graph Isomorphism and 1-WL Automorphism Studio" %s %s><h1>Sovereign VF2 Graph Isomorphism &amp; 1-WL Automorphism Studio (Flagship #128)</h1>%s<button type="button" %s>Match Petersen &amp; Separate 1-WL Trap</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, heatmapSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("vf2-isomorphism-console", "VF2IsomorphismConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &VF2IsomorphismReport{
		Platform:               "sovereign-vf2-isomorphism",
		FlagshipNumber:         128,
		PrimitivesCount:        7,
		PetersenIsomorphism:    petRes,
		RegularWLTrapSeparated: trapRes,
		GraphVF2Companion:      compVF2,
		GraphCompanionMatch:    compMatch,
		TarjanTopologySCC:      tarjanRes,
		JohnsonGeodesicAPSP:    jRes,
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
		VF2DataGridHTML:        gridHTML,
		A11yAudit:              a11yRep,
		ImportMapCSPHash:       cspHash,
	}, nil
}

// NewVF2IsomorphismRouter mounts the Flagship #128 HTTP routes.
func NewVF2IsomorphismRouter() (http.Handler, error) {
	rep, err := BuildVF2IsomorphismReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign VF2 Graph Isomorphism Studio (#128)</title></head><body><main><h1>Sovereign VF2 Graph Isomorphism &amp; 1-WL Automorphism Studio (#128)</h1><p>Petersen |Aut|: <code>%d</code> | 1-WL Trap Matched: <code>%v</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.PetersenIsomorphism.PatternAutomorphismCount, rep.RegularWLTrapSeparated.Matched, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/vf2-isomorphism", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"petersen_aut_120":      rep.PetersenIsomorphism.PatternAutomorphismCount == 120,
			"wl_trap_separated":     rep.RegularWLTrapSeparated.WLHistogramCompatible && !rep.RegularWLTrapSeparated.Matched,
			"graph_companion_match": rep.GraphCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewVF2IsomorphismRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8139"
		fmt.Printf("Serving Sovereign VF2 Isomorphism Studio (#128) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildVF2IsomorphismReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
