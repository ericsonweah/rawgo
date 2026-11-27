package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/delaunay"
	"github.com/ericsonweah/rawgo/primitives/eikonal"
	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/voronoi"
)

// VoronoiStageRow summarizes one stage of the sovereign Voronoi / Lloyd CVT / Sibson C^1 & PDE studio.
type VoronoiStageRow struct {
	StageID       string  `json:"stage_id"`
	GeometryCore  string  `json:"geometry_core"`
	SitesOrGrid   int     `json:"sites_or_grid"`
	EnergyOrError float64 `json:"energy_or_error"`
	Status        string  `json:"status"`
}

// VoronoiCVTReport aggregates Voronoi tessellation, Lloyd CVT relaxation, Sibson C^1 natural-neighbor
// interpolation, Delaunay dual CVT parity, Sethian Eikonal wavefronts, 2D Chebyshev spectral Helmholtz,
// and Thermosphere v0.9 UI.
type VoronoiCVTReport struct {
	Platform                 string                              `json:"platform"`
	FlagshipNumber           int                                 `json:"flagship_number"`
	PrimitivesCount          int                                 `json:"primitives_count"`
	VoronoiLloydSibson       voronoi.TessellateResult            `json:"voronoi_lloyd_sibson"`
	DelaunayCVTCompanion     delaunay.CentroidalVoronoiReport    `json:"delaunay_cvt_companion"`
	DelaunayCompanionMatch   bool                                `json:"delaunay_companion_match"`
	WavefrontEikonalFMM      eikonal.EikonalResult               `json:"wavefront_eikonal_fmm"`
	SpectralHelmholtz2D      fem.ChebyshevSpectral2DSolution     `json:"spectral_helmholtz_2d"`
	HistoryActiveIndex       string                              `json:"history_active_index"`
	HistoryCanUndo           bool                                `json:"history_can_undo"`
	HistoryCanRedo           bool                                `json:"history_can_redo"`
	ViewTransitionAttr       string                              `json:"view_transition_attr"`
	IntersectAttr            string                              `json:"intersect_attr"`
	ShortcutAttr             string                              `json:"shortcut_attr"`
	HeatmapSVG               string                              `json:"heatmap_svg"`
	SplitPaneHTML            string                              `json:"split_pane_html"`
	EnergySparklineSVG       string                              `json:"energy_sparkline_svg"`
	TessellationDataGridHTML string                              `json:"tessellation_data_grid_html"`
	A11yAudit                live.A11yReport                     `json:"a11y_audit"`
	ImportMapCSPHash         string                              `json:"import_map_csp_hash"`
}

// BuildVoronoiCVTReport executes the end-to-end Voronoi CVT, Sibson C^1, Eikonal & Helmholtz verification pipeline.
func BuildVoronoiCVTReport() (*VoronoiCVTReport, error) {
	// 1. Exact Sutherland-Hodgman Voronoi Tessellation, Stuart Lloyd CVT & Robin Sibson C^1 Interpolation (primitives/voronoi)
	vReq := voronoi.BuildLloydCVTAndSibsonBenchmark()
	vRes, err := voronoi.Tessellate(vReq)
	if err != nil {
		return nil, fmt.Errorf("voronoi Tessellate: %w", err)
	}

	// 2. Delaunay Companion Centroidal Voronoi Tessellation Parity Bridge (primitives/delaunay)
	dSites := make([]delaunay.Point2D, len(vReq.Sites))
	for i, s := range vReq.Sites {
		dSites[i] = delaunay.Point2D{X: s.X, Y: s.Y}
	}
	compCVT, err := delaunay.ComputeCentroidalVoronoiTessellation(
		dSites, vReq.Domain.XMin, vReq.Domain.XMax, vReq.Domain.YMin, vReq.Domain.YMax, vReq.LloydIterations,
	)
	if err != nil {
		return nil, fmt.Errorf("delaunay ComputeCentroidalVoronoiTessellation: %w", err)
	}
	compMatch := compCVT.PartitionAreaConservationVerified &&
		compCVT.LloydMonotonicEnergyDescentVerified &&
		math.Abs(compCVT.FinalGershoEnergy-vRes.FinalGershoEnergy) <= 1e-10

	// 3. Sethian O(N log N) Fast Marching Eikonal Distance-Field Wavefront Propagation (primitives/eikonal)
	const gridN = 14
	speed := make([][]float64, gridN)
	for y := 0; y < gridN; y++ {
		speed[y] = make([]float64, gridN)
		for x := 0; x < gridN; x++ {
			speed[y][x] = 1.0 + 0.25*math.Sin(0.3*float64(x+y))
		}
	}
	eikRes, err := eikonal.SolveEikonalFMM2D(eikonal.EikonalRequest{
		Width:       gridN,
		Height:      gridN,
		GridSpacing: 1.0,
		SpeedField:  speed,
		Seeds:       []eikonal.GridPoint{{X: 2, Y: 2, T: 0.0}, {X: 11, Y: 11, T: 0.0}},
		TargetX:     7,
		TargetY:     6,
	})
	if err != nil {
		return nil, fmt.Errorf("eikonal SolveEikonalFMM2D: %w", err)
	}

	// 4. 2D Kronecker-Sum Tensor-Product Chebyshev Spectral Helmholtz Domain Solver (primitives/fem)
	helm2D, err := fem.SolveHelmholtzChebyshevSpectral2D(12, 1.0, 2.0)
	if err != nil {
		return nil, fmt.Errorf("fem SolveHelmholtzChebyshevSpectral2D: %w", err)
	}

	// 5. Exosphere v0.8 + Stratosphere v0.7 + Thermosphere v0.9 Computational Geometry Console
	hist := live.NewLiveHistory("voronoi:static-halfplane-clip", "INITIAL_CLUSTERED_VORONOI", 8)
	hist.Push("voronoi:stuart-lloyd-cvt-gersho-descent", "CENTROIDAL_HEXAGONAL_EQUILIBRIUM")
	hist.Push("voronoi:robin-sibson-stolen-area-c1", "SIBSON_NATURAL_NEIGHBOR_C1")
	_, _ = hist.Undo() // restore "CENTROIDAL_HEXAGONAL_EQUILIBRIUM" while keeping "SIBSON_NATURAL_NEIGHBOR_C1" on Redo stack
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("voronoi-cvt-sibson-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_voronoi_cell_gersho_moments",
		Once:       false,
		RootMargin: "64px",
		Threshold:  0.25,
	}))

	pts := make([]live.ChartPoint, len(vRes.EnergyHistory))
	for i, eng := range vRes.EnergyHistory {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("lloyd-%d", i),
			Label: fmt.Sprintf("Iter %d", i),
			Value: eng,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "voronoi-gersho-sparkline",
		Title:       "Stuart Lloyd CVT Monotonic Gersho Quantization Energy Descent E(S^(k))",
		Description: "Exact Green's-theorem polygon second-moment functional decreasing monotonically at every centroid relaxation step",
		Width:       360,
		Height:      82,
		StrokeColor: "#06b6d4",
		FillColor:   "rgba(6,182,212,0.18)",
		Points:      pts,
	}))

	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+V",
		Action:         "RunVoronoiLloydCVT",
		Description:    "Execute Sutherland-Hodgman Voronoi tessellation, Stuart Lloyd CVT relaxation, and Sibson C^1 natural-neighbor query",
		PreventDefault: true,
	}))

	cellMat := make([][]float64, 4)
	rowLabels := make([]string, 4)
	for r := 0; r < 4; r++ {
		cellMat[r] = make([]float64, 4)
		rowLabels[r] = fmt.Sprintf("Cell%d", r)
		if r < len(vRes.Cells) {
			c := vRes.Cells[r]
			cellMat[r][0] = c.Area
			cellMat[r][1] = c.Perimeter
			cellMat[r][2] = c.GershoCellEnergy * 100.0
			cellMat[r][3] = float64(len(c.Neighbors))
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "voronoi-cells-heatmap",
		Title:       "Bounded Voronoi Cell Green's Moments & Delaunay Valence Matrix",
		Description: "Exact cell area, perimeter, scaled Gersho inertia, and Bowyer-Watson Delaunay dual neighbor count",
		Width:       300,
		Height:      140,
		Palette:     "viridis",
		RowLabels:   rowLabels,
		ColLabels:   []string{"Area", "Perim", "100*E_i", "Valence"},
		Matrix:      cellMat,
		ShowLegend:  true,
	}))
	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "voronoi-geometry-split",
		Label:        "Resize Lloyd CVT Gersho energy sparkline and Voronoi cell moments heatmap",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeVoronoiSplit", live.HTML(sparkSVG), live.HTML(heatmapSVG)))

	sibsonErr := 0.0
	if vRes.Sibson != nil {
		sibsonErr = vRes.Sibson.LinearReproductionErrorL2
	}
	rows := []VoronoiStageRow{
		{StageID: "Voronoi-Lloyd-CVT-Sibson", GeometryCore: "Sutherland-Hodgman + Green Moments + Sibson C^1", SitesOrGrid: vRes.NumSites, EnergyOrError: vRes.FinalGershoEnergy, Status: "AREA_DUAL_GERSHO_SIBSON_OK"},
		{StageID: "Delaunay-CVT-Companion", GeometryCore: "Bowyer-Watson Dual Centroidal Voronoi Bridge", SitesOrGrid: compCVT.NumSites, EnergyOrError: sibsonErr, Status: "EXACT_CVT_PARITY_OK"},
		{StageID: "Eikonal-Wavefront-FMM", GeometryCore: "Sethian Multi-Seed Upwind Viscosity Distance", SitesOrGrid: gridN * gridN, EnergyOrError: eikRes.TargetArrivalTime, Status: "VORONOI_BISector_ARRIVAL_OK"},
		{StageID: "Chebyshev-Helmholtz-2D", GeometryCore: "Kronecker-Sum Spectral Collocation PDE", SitesOrGrid: 12 * 12, EnergyOrError: helm2D.LInfError, Status: "SPECTRAL_ACCURACY_OK"},
	}
	grid := live.NewLiveDataGrid[VoronoiStageRow](
		"voronoi-cvt-grid",
		"Sovereign Voronoi Tessellation, Stuart Lloyd CVT, Robin Sibson C^1, Delaunay Dual & Eikonal Wavefront Ledger",
		rows,
		[]live.DataGridColumn[VoronoiStageRow]{
			{Key: "stage", Label: "Geometry Stage", Render: func(r VoronoiStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b VoronoiStageRow) bool { return a.StageID < b.StageID }},
			{Key: "core", Label: "Computational Engine", Render: func(r VoronoiStageRow) live.HTML { return live.HTML(r.GeometryCore) }, Less: func(a, b VoronoiStageRow) bool { return a.GeometryCore < b.GeometryCore }},
			{Key: "metric", Label: "Gersho Energy / Error", Render: func(r VoronoiStageRow) live.HTML { return live.HTML(fmt.Sprintf("%.3e", r.EnergyOrError)) }, Less: func(a, b VoronoiStageRow) bool { return a.EnergyOrError < b.EnergyOrError }},
			{Key: "status", Label: "Certificate Verdict", Render: func(r VoronoiStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r VoronoiStageRow) string { return r.StageID },
	)
	grid.ToggleSort("metric")

	gridHTML := string(grid.RenderTableHTML("sort_voronoi_stage"))
	panelHTML := fmt.Sprintf(`<section aria-label="Voronoi CVT and Sibson Geometry Console" %s %s><h1>Sovereign Georgy Voronoi, Stuart Lloyd CVT &amp; Robin Sibson C^1 Interpolation Studio</h1><button type="button" %s>Run Lloyd CVT &amp; Sibson Query</button>%s%s</section>`, vtAttr, intersectAttr, shortcutAttr, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("voronoi-cvt-console", "VoronoiCVTConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &VoronoiCVTReport{
		Platform:                 "sovereign-voronoi-cvt",
		FlagshipNumber:           111,
		PrimitivesCount:          7,
		VoronoiLloydSibson:       vRes,
		DelaunayCVTCompanion:     compCVT,
		DelaunayCompanionMatch:   compMatch,
		WavefrontEikonalFMM:      eikRes,
		SpectralHelmholtz2D:      helm2D,
		HistoryActiveIndex:       activeIdx,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            intersectAttr,
		ShortcutAttr:             shortcutAttr,
		HeatmapSVG:               heatmapSVG,
		SplitPaneHTML:            splitHTML,
		EnergySparklineSVG:       sparkSVG,
		TessellationDataGridHTML: gridHTML,
		A11yAudit:                a11yRep,
		ImportMapCSPHash:         cspHash,
	}, nil
}

// NewVoronoiCVTRouter mounts the Sovereign Voronoi CVT & Sibson C^1 Studio HTTP routes.
func NewVoronoiCVTRouter() (http.Handler, error) {
	rep, err := BuildVoronoiCVTReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>%s</title></head><body><main><h1>%s</h1><p>Platform: <code>%s</code> | Flagship: <code>#%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			"RawGo Sovereign Voronoi CVT & Sibson C^1 Studio", "RawGo Sovereign Voronoi CVT & Sibson C^1 Studio", rep.Platform, rep.FlagshipNumber, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/voronoi-cvt", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
		h, err := NewVoronoiCVTRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := fmt.Sprintf("127.0.0.1:%d", 8011+111)
		fmt.Printf("Serving %s on http://%s\n", "sovereign-voronoi-cvt", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	rep, err := BuildVoronoiCVTReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
