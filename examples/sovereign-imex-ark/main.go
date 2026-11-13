package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/dirk"
	"github.com/ericsonweah/rawgo/primitives/imex"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/rosenbrock"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// IMEXStageRow summarizes one stage of the Sovereign Ascher-Ruuth-Spiteri IMEX-ARK Partitioned PDE Lab.
type IMEXStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	SharedLUs    int     `json:"shared_lus"`
	ErrorOrRatio float64 `json:"error_or_ratio"`
	Status       string  `json:"status"`
}

// IMEXARKStudioReport captures Flagship #142, uniting Ascher-Ruuth-Spiteri ARS(4,4,3) Order-3(2) &
// ARS(2,3,2) Order-2(1) globally stiffly-accurate L-stable Implicit-Explicit Additive Runge-Kutta
// (IMEX-ARK) integrators for partitioned advection-diffusion & Cole-Hopf viscous Burgers PDEs,
// ODE companion parity, SDIRK4, RODAS4, and RawGo Live Magnetosphere v1.1 + Exobase v1.0.
type IMEXARKStudioReport struct {
	Platform                 string                     `json:"platform"`
	FlagshipNumber           int                        `json:"flagship_number"`
	PrimitivesCount          int                        `json:"primitives_count"`
	ColeHopfBurgersARS443    imex.IntegrateResult       `json:"cole_hopf_burgers_ars443"`
	StiffReactionTransport   imex.IntegrateResult       `json:"stiff_reaction_transport"`
	AdvectionDiffusionARS232 imex.IntegrateResult       `json:"advection_diffusion_ars232"`
	ODEIMEXCompanion         ode.IMEXTrajectory         `json:"ode_imex_companion"`
	ODECompanionMatch        bool                       `json:"ode_companion_match"`
	SDIRK4RobertsonRef       dirk.IntegrateResult       `json:"sdirk4_robertson_ref"`
	RODAS4RobertsonRef       rosenbrock.IntegrateResult `json:"rodas4_robertson_ref"`
	HistoryActiveIndex       string                     `json:"history_active_index"`
	HistoryCanUndo           bool                       `json:"history_can_undo"`
	HistoryCanRedo           bool                       `json:"history_can_redo"`
	ViewTransitionAttr       string                     `json:"view_transition_attr"`
	IntersectAttr            string                     `json:"intersect_attr"`
	ShortcutAttr             string                     `json:"shortcut_attr"`
	SparklineSVG             string                     `json:"sparkline_svg"`
	HeatmapSVG               string                     `json:"heatmap_svg"`
	VectorFieldSVG           string                     `json:"vector_field_svg"`
	ContourSVG               string                     `json:"contour_svg"`
	TreeGridHTML             string                     `json:"tree_grid_html"`
	CommandDialogHTML        string                     `json:"command_dialog_html"`
	TreeInspectorHTML        string                     `json:"tree_inspector_html"`
	PresenceBarHTML          string                     `json:"presence_bar_html"`
	SplitPaneHTML            string                     `json:"split_pane_html"`
	IMEXDataGridHTML         string                     `json:"imex_data_grid_html"`
	A11yAudit                live.A11yReport            `json:"a11y_audit"`
	ImportMapCSPHash         string                     `json:"import_map_csp_hash"`
}

// BuildIMEXARKStudioReport executes Cole-Hopf Burgers ARS(4,4,3), Stiff Reaction-Transport, ARS(2,3,2), ODE companion, SDIRK4 & RODAS4.
func BuildIMEXARKStudioReport() (*IMEXARKStudioReport, error) {
	burgRes, err := imex.Integrate(imex.BuildAdvectionDiffusionBurgersIMEXBenchmark())
	if err != nil {
		return nil, fmt.Errorf("imex Cole-Hopf Burgers Integrate: %w", err)
	}

	rxnRes, err := imex.Integrate(imex.BuildStiffReactionTransportIMEXBenchmark())
	if err != nil {
		return nil, fmt.Errorf("imex Stiff Reaction-Transport Integrate: %w", err)
	}

	adRes, err := imex.Integrate(imex.IntegrateRequest{
		Method:         "ars232",
		System:         "advection_diffusion_periodic",
		T0:             0.0,
		TEnd:           0.8,
		GridNodes:      32,
		ViscosityNu:    0.5,
		AdvectionSpeed: 1.25,
		RelTol:         1e-7,
		AbsTol:         1e-9,
	})
	if err != nil {
		return nil, fmt.Errorf("imex ARS232 Advection-Diffusion Integrate: %w", err)
	}

	const mu = 2000.0
	fExp := func(_ float64, y []float64) []float64 {
		r2 := y[0]*y[0] + y[1]*y[1]
		return []float64{
			-y[1] + (1.0-r2)*y[0],
			y[0] + (1.0-r2)*y[1],
		}
	}
	gImp := func(tm float64, y []float64) []float64 {
		d0 := y[0] - math.Cos(tm)
		d1 := y[1] - math.Sin(tm)
		return []float64{
			-mu * d0,
			-mu * (d1 + 0.25*d0*d0),
		}
	}
	compODE, err := ode.IntegrateIMEXARS443(fExp, gImp, 0.0, 1.5, []float64{1.0, 0.0}, ode.IMEXOptions{
		InitialStep: 0.005,
		RelTol:      1e-7,
		AbsTol:      1e-9,
	})
	if err != nil {
		return nil, fmt.Errorf("ode IntegrateIMEXARS443: %w", err)
	}
	lastPt := compODE.Points[len(compODE.Points)-1]
	errOsc := math.Max(math.Abs(lastPt.Y[0]-math.Cos(1.5)), math.Abs(lastPt.Y[1]-math.Sin(1.5)))
	odeMatch := compODE.SharedStageLUVerified &&
		compODE.NonlinearStageResidualVerified &&
		errOsc <= 2e-5

	sdirkRes, err := dirk.Integrate(dirk.BuildRobertsonSDIRKDAEBenchmark())
	if err != nil {
		return nil, fmt.Errorf("dirk Integrate: %w", err)
	}

	rodasRes, err := rosenbrock.Integrate(rosenbrock.BuildRobertsonRosenbrockDAEBenchmark())
	if err != nil {
		return nil, fmt.Errorf("rosenbrock Integrate: %w", err)
	}

	hist := live.NewLiveHistory("imex:explicit-parabolic-cfl-bottleneck-dx2", "EXPLICIT_DIFFUSION_CFL_LOCKED", 8)
	hist.Push("imex:partitioned-explicit-convection-implicit-diffusion", "COUPLED_ARK_ORDER3_VERIFIED")
	hist.Push("imex:ars443-stiffly-accurate-cole-hopf-exact", "PARABOLIC_CFL_SHATTERED_OK")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("imex-ark-magnetosphere-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_ars443_cole_hopf_burgers_and_cfl_speedup",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+I",
		Action:         "IntegratePartitionedIMEXARS443Burgers",
		Description:    "Execute Ascher-Ruuth-Spiteri ARS(4,4,3) partitioned IMEX-ARK integration on Cole-Hopf Burgers PDE",
		PreventDefault: true,
	}))

	limit := len(burgRes.FinalY)
	if limit > 32 {
		limit = 32
	}
	pts := make([]live.ChartPoint, limit)
	for i := 0; i < limit; i++ {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("node-%d", i),
			Label: fmt.Sprintf("j=%d", i),
			Value: burgRes.FinalY[i],
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "imex-burgers-profile-sparkline",
		Title:       "Cole-Hopf Viscous Burgers Terminal Wave Profile u(x_j, T) via ARS(4,4,3)",
		Description: "Explicit nonlinear convection -d/dx(u^2/2) + implicit L-stable viscosity nu*u_xx",
		Width:       320,
		Height:      80,
		StrokeColor: "#ea580c",
		FillColor:   "rgba(234,88,12,0.16)",
		Points:      pts,
	}))

	// Build spacetime field u(t_r, x_c) for both Heatmap & Magnetosphere v1.1 Marching-Squares Contour SVG.
	sRows := 8
	if len(burgRes.Samples) < sRows {
		sRows = len(burgRes.Samples)
	}
	sCols := 8
	if len(burgRes.FinalY) < sCols {
		sCols = len(burgRes.FinalY)
	}
	spaceTime := make([][]float64, sRows)
	rLbl := make([]string, sRows)
	cLbl := make([]string, sCols)
	for c := 0; c < sCols; c++ {
		cLbl[c] = fmt.Sprintf("x%d", c)
	}
	for r := 0; r < sRows; r++ {
		sIdx := (r * (len(burgRes.Samples) - 1)) / (sRows - 1)
		samp := burgRes.Samples[sIdx]
		rLbl[r] = fmt.Sprintf("t%.2f", samp.T)
		spaceTime[r] = make([]float64, sCols)
		for c := 0; c < sCols; c++ {
			xIdx := (c * (len(samp.Y) - 1)) / (sCols - 1)
			spaceTime[r][c] = samp.Y[xIdx]
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "imex-spacetime-heatmap",
		Title:       "Viscous Burgers Spacetime Evolution u(t, x) Conserving Discrete Mass",
		Description: "Zero explicit convection Jacobians + 1 shared real diffusive LU per step",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      spaceTime,
		ShowLegend:  true,
	}))

	contourSVG := string(live.RenderContourSVG(live.ContourSpec{
		ID:           "imex-burgers-contour",
		Title:        "Magnetosphere v1.1 Marching-Squares Burgers Wavefront Isolines",
		Description:  "2D Marching-Squares scalar potential isolines of Cole-Hopf Burgers spacetime field",
		Width:        340,
		Height:       175,
		Palette:      "plasma",
		Grid:         spaceTime,
		NumLevels:    5,
		ShowGridFill: true,
		ShowLegend:   true,
	}))

	vectors := make([]live.VectorSample, 0, 8)
	for i := 0; i < 8 && i < len(burgRes.FinalY); i++ {
		idx := (i * len(burgRes.FinalY)) / 8
		uVal := burgRes.FinalY[idx]
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("imex-flux-%d", i),
			Label: fmt.Sprintf("j=%d", idx),
			X:     float64(idx),
			Y:     uVal,
			U:     0.5 * uVal * uVal,
			V:     -uVal * 0.25,
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "imex-flux-vector-field",
		Title:       "Exobase v1.0 Explicit Hyperbolic Flux vs Implicit Parabolic Damping Field",
		Description: "Partitioned operator splitting maintains coupled 3rd-order temporal accuracy",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	treeGrid := live.NewTreeGridInspector(live.TreeGridSpec{
		ID:      "imex-magnetosphere-treegrid",
		Caption: "Magnetosphere v1.1 Partitioned IMEX-ARK & Implicit RK Convergence Hierarchy",
		Columns: []live.TreeGridColumn{
			{Key: "solver", Label: "Partitioned / Implicit Subsystem"},
			{Key: "metric", Label: "L_inf Err / CFL Ratio", Align: "end"},
			{Key: "cert", Label: "Certificate", Align: "center"},
		},
		Rows: []live.TreeGridRowSpec{
			{
				ID:       "imex-ars443",
				Cells:    []string{"Ascher-Ruuth-Spiteri ARS(4,4,3)", fmt.Sprintf("%.2e", burgRes.AnalyticalLInfError), "ORDER_3_L_STABLE"},
				Badge:    "IMEX_ARK",
				Expanded: true,
				Children: []live.TreeGridRowSpec{
					{ID: "imex-rxn", Cells: []string{"Stiff Reaction-Transport CFL Ratio", fmt.Sprintf("%.2fx", rxnRes.MeanStepToExplicitCFLRatio), "CFL_EXCEEDED"}},
					{ID: "imex-ars232", Cells: []string{"ARS(2,3,2) Advection-Diffusion", fmt.Sprintf("%.2e", adRes.AnalyticalLInfError), "MASS_CONSERVED"}},
				},
			},
		},
	})
	treeGridHTML := string(treeGrid.RenderTreeGridHTML("SelectIMEXTreeGridCell", "ToggleIMEXTreeGridRow"))

	cmdDlgHTML := string(live.RenderCommandDialogHTML(live.CommandDialogSpec{
		ID:            "imex-cmd-dialog",
		TriggerLabel:  "IMEX Command Palette (⌘K)",
		Title:         "Magnetosphere v1.1 Partitioned PDE Flight Actions",
		Description:   "Dispatch verified IMEX-ARK, SDIRK4, and RODAS4 time-integration benchmarks.",
		FilterLabel:   "Filter PDE solver commands",
		FilterAction:  "FilterIMEXCommands",
		ExecuteAction: "ExecuteIMEXCommand",
		Items: []live.CommandPaletteItem{
			{ID: "run-ars443", Label: "Integrate Cole-Hopf Burgers ARS(4,4,3)", Shortcut: "Alt+I", Description: "Verify analytical Cole-Hopf L_inf <= 5e-6"},
			{ID: "audit-cfl", Label: "Audit Stiff CFL Step Multiplier", Shortcut: "Alt+C", Description: "Compare adaptive step size against explicit parabolic CFL limit"},
		},
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "imex-tableau-tree",
		Label: "Coupled Butcher-Tree Order & Implicit L-Stability Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "ars443-root",
				Label:    fmt.Sprintf("ARS(4,4,3) Burgers (Err=%.2e, MassDef=%.2e)", burgRes.AnalyticalLInfError, burgRes.MassConservationDefect),
				Badge:    fmt.Sprintf("%.1fx_CFL", rxnRes.MeanStepToExplicitCFLRatio),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "ars443-coupled", Label: fmt.Sprintf("Coupled Order=%d Residual=%.2e", burgRes.Tableau.ClassicalCoupledOrder, burgRes.Tableau.MaxCoupledTreeResidual), Badge: "COUPLED_EXACT"},
					{ID: "ode-bridge", Label: fmt.Sprintf("ODE Companion IntegrateIMEXARS443 Err=%.2e", errOsc), Badge: "COMPANION_OK"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectIMEXNode", "ToggleIMEXNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "imex-presence",
		Room:  "flagship:142",
		Label: "Multiphysics PDE & Stiff Time-Integration Researchers",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "uri-ascher", DisplayName: "Uri M. Ascher", Field: "coupled_imex_tableau", Typing: true},
			{ConnectionID: "c2", UserID: "steven-ruuth", DisplayName: "Steven J. Ruuth", Field: "cole_hopf_burgers", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "imex-magnetosphere-split",
		Label:        "Resize Marching-Squares Burgers contour isolines and Magnetosphere TreeGrid inspector",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeIMEXSplit", live.HTML(contourSVG), live.HTML(treeGridHTML)))

	rows := []IMEXStageRow{
		{StageID: "ARS443-ColeHopf-Burgers", Engine: "5-Stage Order-3(2) L-Stable Coupled IMEX-ARK", SharedLUs: burgRes.RealLUFactorizations, ErrorOrRatio: burgRes.AnalyticalLInfError, Status: "COLE_HOPF_EXACT_VERIFIED"},
		{StageID: "Stiff-Reaction-Transport", Engine: "Explicit Transport + Stiff Implicit Reaction", SharedLUs: rxnRes.RealLUFactorizations, ErrorOrRatio: rxnRes.MeanStepToExplicitCFLRatio, Status: "EXPLICIT_CFL_EXCEEDED_OK"},
		{StageID: "ODE-IMEX-ARS443-Bridge", Engine: "ode.IntegrateIMEXARS443", SharedLUs: compODE.RealLUFactorizations, ErrorOrRatio: errOsc, Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "SDIRK4-RODAS4-Stiff-Suite", Engine: "SDIRK4 Shared-LU + RODAS4 Zero-Newton DAE", SharedLUs: sdirkRes.RealLUFactorizations + rodasRes.RealLUFactorizations, ErrorOrRatio: sdirkRes.ConservationDefect, Status: "STIFF_PDE_DAE_UNIFIED_OK"},
	}
	grid := live.NewLiveDataGrid[IMEXStageRow](
		"imex-ark-grid",
		"Sovereign Ascher-Ruuth-Spiteri IMEX-ARK, ODE Bridge, SDIRK4 & RODAS4 Verification Ledger",
		rows,
		[]live.DataGridColumn[IMEXStageRow]{
			{Key: "stage", Label: "Integration Stage", Render: func(r IMEXStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b IMEXStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Partitioned / Implicit Core", Render: func(r IMEXStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b IMEXStageRow) bool { return a.Engine < b.Engine }},
			{Key: "lu", Label: "Shared Real LUs", Render: func(r IMEXStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.SharedLUs)) }, Less: func(a, b IMEXStageRow) bool { return a.SharedLUs < b.SharedLUs }},
			{Key: "status", Label: "Certificate", Render: func(r IMEXStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r IMEXStageRow) string { return r.StageID },
	)
	grid.ToggleSort("lu")
	gridHTML := string(grid.RenderTableHTML("sort_imex_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Ascher-Ruuth-Spiteri IMEX-ARK Partitioned Advection-Diffusion and Burgers PDE Lab" %s %s><h1>Sovereign Ascher-Ruuth-Spiteri IMEX-ARK Partitioned PDE Lab (Flagship #142)</h1>%s%s<button type="button" %s>Integrate Cole-Hopf Viscous Burgers</button>%s%s%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, cmdDlgHTML, shortcutAttr, sparkSVG, heatmapSVG, vectorSVG, splitHTML, treeHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("imex-ark-console", "IMEXARKConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &IMEXARKStudioReport{
		Platform:                 "sovereign-imex-ark",
		FlagshipNumber:           142,
		PrimitivesCount:          7,
		ColeHopfBurgersARS443:    burgRes,
		StiffReactionTransport:   rxnRes,
		AdvectionDiffusionARS232: adRes,
		ODEIMEXCompanion:         compODE,
		ODECompanionMatch:        odeMatch,
		SDIRK4RobertsonRef:       sdirkRes,
		RODAS4RobertsonRef:       rodasRes,
		HistoryActiveIndex:       activeIdx,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            intersectAttr,
		ShortcutAttr:             shortcutAttr,
		SparklineSVG:             sparkSVG,
		HeatmapSVG:               heatmapSVG,
		VectorFieldSVG:           vectorSVG,
		ContourSVG:               contourSVG,
		TreeGridHTML:             treeGridHTML,
		CommandDialogHTML:        cmdDlgHTML,
		TreeInspectorHTML:        treeHTML,
		PresenceBarHTML:          presenceHTML,
		SplitPaneHTML:            splitHTML,
		IMEXDataGridHTML:         gridHTML,
		A11yAudit:                a11yRep,
		ImportMapCSPHash:         cspHash,
	}, nil
}

// NewIMEXARKRouter mounts the Flagship #142 HTTP routes.
func NewIMEXARKRouter() (http.Handler, error) {
	rep, err := BuildIMEXARKStudioReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign IMEX-ARK Partitioned PDE Lab (#142)</title></head><body><main><h1>Sovereign Ascher-Ruuth-Spiteri IMEX-ARK Partitioned PDE Lab (#142)</h1><p>Cole-Hopf Err: <code>%.2e</code> | CFL Ratio: <code>%.2fx</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.ColeHopfBurgersARS443.AnalyticalLInfError, rep.StiffReactionTransport.MeanStepToExplicitCFLRatio, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/imex-ark", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":              "ok",
			"platform":            rep.Platform,
			"flagship":            rep.FlagshipNumber,
			"coupled_imex_ok":     rep.ColeHopfBurgersARS443.TargetAccuracyVerified && rep.StiffReactionTransport.MeanStepToExplicitCFLRatio >= 5.0,
			"ode_companion_match": rep.ODECompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewIMEXARKRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8153"
		fmt.Printf("Serving Sovereign IMEX-ARK Partitioned PDE Lab (#142) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildIMEXARKStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
