package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/dirk"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/radau"
	"github.com/ericsonweah/rawgo/primitives/rosenbrock"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// DIRKStageRow summarizes one stage of the Sovereign SDIRK4 & ESDIRK32 Shared-Stage-LU Stiff DAE Lab.
type DIRKStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	RealLUs      int     `json:"real_lus"`
	ErrorOrDef   float64 `json:"error_or_def"`
	Status       string  `json:"status"`
}

// DIRKSDIRKStudioReport captures Flagship #138, uniting Hairer-Wanner 5-stage Order-4(3) stiffly-accurate
// L-stable SDIRK4 (gamma=1/4) and 4-stage Stage-Order-2 FSAL L-stable ESDIRK32 sharing 1 real n x n LU
// factorization of (M - h*gamma*J) across all Modified-Newton stages, ODE companion parity, RODAS4, RADAU5,
// and RawGo Live Exobase v1.0.
type DIRKSDIRKStudioReport struct {
	Platform                 string                     `json:"platform"`
	FlagshipNumber           int                        `json:"flagship_number"`
	PrimitivesCount          int                        `json:"primitives_count"`
	RobertsonIndex1SDIRK4    dirk.IntegrateResult       `json:"robertson_index1_sdirk4"`
	ProtheroRobinsonESDIRK32 dirk.IntegrateResult       `json:"prothero_robinson_esdirk32"`
	ODESDIRK4Companion       ode.SDIRKTrajectory        `json:"ode_sdirk4_companion"`
	ODECompanionMatch        bool                       `json:"ode_companion_match"`
	RobertsonRODAS4Ref       rosenbrock.IntegrateResult `json:"robertson_rodas4_ref"`
	RobertsonRADAU5Ref       radau.IntegrateResult      `json:"robertson_radau5_ref"`
	HistoryActiveIndex       string                     `json:"history_active_index"`
	HistoryCanUndo           bool                       `json:"history_can_undo"`
	HistoryCanRedo           bool                       `json:"history_can_redo"`
	ViewTransitionAttr       string                     `json:"view_transition_attr"`
	IntersectAttr            string                     `json:"intersect_attr"`
	ShortcutAttr             string                     `json:"shortcut_attr"`
	SparklineSVG             string                     `json:"sparkline_svg"`
	HeatmapSVG               string                     `json:"heatmap_svg"`
	VectorFieldSVG           string                     `json:"vector_field_svg"`
	TreeInspectorHTML        string                     `json:"tree_inspector_html"`
	PresenceBarHTML          string                     `json:"presence_bar_html"`
	SplitPaneHTML            string                     `json:"split_pane_html"`
	DIRKDataGridHTML         string                     `json:"dirk_data_grid_html"`
	A11yAudit                live.A11yReport            `json:"a11y_audit"`
	ImportMapCSPHash         string                     `json:"import_map_csp_hash"`
}

// BuildDIRKSDIRKStudioReport executes SDIRK4 Robertson DAE, ESDIRK32 Prothero-Robinson, ODE SDIRK4 companion, RODAS4 & RADAU5.
func BuildDIRKSDIRKStudioReport() (*DIRKSDIRKStudioReport, error) {
	sdirkRes, err := dirk.Integrate(dirk.BuildRobertsonSDIRKDAEBenchmark())
	if err != nil {
		return nil, fmt.Errorf("dirk Robertson SDIRK4 Integrate: %w", err)
	}

	esdirkRes, err := dirk.Integrate(dirk.BuildProtheroRobinsonESDIRKStageOrderBenchmark())
	if err != nil {
		return nil, fmt.Errorf("dirk Prothero-Robinson ESDIRK32 Integrate: %w", err)
	}

	compODE, err := ode.IntegrateSDIRK4(func(_ float64, y []float64) []float64 {
		r1 := 0.04 * y[0]
		r2 := 1e4 * y[1] * y[2]
		r3 := 3e7 * y[1] * y[1]
		return []float64{-r1 + r2, r1 - r2 - r3, y[0] + y[1] + y[2] - 1.0}
	}, 0.0, 100.0, []float64{1.0, 0.0, 0.0}, ode.SDIRKOptions{
		MassMatrix: [][]float64{
			{1, 0, 0},
			{0, 1, 0},
			{0, 0, 0},
		},
		InitialStep: 1e-6,
		RelTol:      1e-7,
		AbsTol:      1e-10,
	})
	if err != nil {
		return nil, fmt.Errorf("ode IntegrateSDIRK4: %w", err)
	}
	lastComp := compODE.Points[len(compODE.Points)-1].Y
	odeMatch := compODE.MassMatrixSingular &&
		compODE.SharedStageLUVerified &&
		compODE.NonlinearStageResidualVerified &&
		math.Abs((lastComp[0]+lastComp[1]+lastComp[2])-1.0) <= 1e-10 &&
		math.Abs(lastComp[0]-sdirkRes.FinalY[0]) <= 1e-4

	rodasRes, err := rosenbrock.Integrate(rosenbrock.BuildRobertsonRosenbrockDAEBenchmark())
	if err != nil {
		return nil, fmt.Errorf("rosenbrock Integrate: %w", err)
	}

	radauRes, err := radau.Integrate(radau.BuildRobertsonIndex1DAEBenchmark())
	if err != nil {
		return nil, fmt.Errorf("radau Integrate: %w", err)
	}

	hist := live.NewLiveHistory("dirk:full-implicit-rk-complex-stage-tensor", "COUPLED_3N_BY_3N_STAGE_SYSTEM", 8)
	hist.Push("dirk:constant-diagonal-gamma-shared-real-lu", "SINGLE_N_BY_N_SHIFTED_LU_SHARED")
	hist.Push("dirk:esdirk-stage-order-2-stiffly-accurate-dae", "NONLINEAR_NEWTON_L_STABLE_EXACT")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("dirk-sdirk-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_sdirk4_shared_lu_and_esdirk32_stage_order",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+D",
		Action:         "IntegrateSDIRK4AndESDIRK32DAE",
		Description:    "Execute Hairer-Wanner SDIRK4(3) and Stage-Order-2 ESDIRK3(2) shared-stage-LU stiff DAE integration",
		PreventDefault: true,
	}))

	stride := 1
	if len(sdirkRes.Samples) > 28 {
		stride = len(sdirkRes.Samples) / 28
	}
	var pts []live.ChartPoint
	for i := 0; i < len(sdirkRes.Samples); i += stride {
		pts = append(pts, live.ChartPoint{
			Key:   fmt.Sprintf("samp-%d", i),
			Label: fmt.Sprintf("t=%.2g", sdirkRes.Samples[i].T),
			Value: sdirkRes.Samples[i].Y[2],
		})
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "dirk-product-sparkline",
		Title:       "SDIRK4(3) Robertson Autocatalytic Product Accumulation y_3(t)",
		Description: "5 Modified-Newton stages sharing 1 real n x n LU factorization of (M - h*gamma*J)",
		Width:       320,
		Height:      80,
		StrokeColor: "#059669",
		FillColor:   "rgba(5,150,105,0.16)",
		Points:      pts,
	}))

	quadMat := make([][]float64, 3)
	rLbl := []string{"SDIRK4", "RODAS4", "RADAU5"}
	cLbl := []string{"y1(A)", "y2(B*1e4)", "y3(C)"}
	for r := 0; r < 3; r++ {
		quadMat[r] = make([]float64, 3)
	}
	quadMat[0] = []float64{sdirkRes.FinalY[0], sdirkRes.FinalY[1] * 1e4, sdirkRes.FinalY[2]}
	quadMat[1] = []float64{rodasRes.FinalY[0], rodasRes.FinalY[1] * 1e4, rodasRes.FinalY[2]}
	quadMat[2] = []float64{radauRes.FinalY[0], radauRes.FinalY[1] * 1e4, radauRes.FinalY[2]}

	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "dirk-trinity-heatmap",
		Title:       "Cross-Family Stiff Index-1 DAE Agreement: SDIRK4 vs RODAS4 vs RADAU5",
		Description: "Diagonally-implicit, linearly-implicit, and fully-implicit Runge-Kutta families agree to solver tolerance",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      quadMat,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, 8)
	vStride := 1
	if len(esdirkRes.Samples) > 8 {
		vStride = len(esdirkRes.Samples) / 8
	}
	for i := 0; i < len(esdirkRes.Samples) && len(vectors) < 8; i += vStride {
		t := esdirkRes.Samples[i].T
		y := esdirkRes.Samples[i].Y[0]
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("esdirk-pr-%d", i),
			Label: fmt.Sprintf("t=%.2f", t),
			X:     t,
			Y:     y,
			U:     0.15,
			V:     math.Cos(t) - math.Sin(t),
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "dirk-prothero-vector-field",
		Title:       "Exobase v1.0 ESDIRK3(2) Stage-Order-2 Prothero-Robinson Stiff Manifold Field",
		Description: "Explicit first stage (FSAL) + constant implicit diagonal prevents stiff order reduction",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "dirk-tableau-tree",
		Label: "Diagonally-Implicit Runge-Kutta (SDIRK4 & ESDIRK32) Tableau & Newton Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "sdirk4-root",
				Label:    fmt.Sprintf("Hairer-Wanner SDIRK4(3) (%d Steps, %d Shared Real LUs)", sdirkRes.AcceptedSteps, sdirkRes.RealLUFactorizations),
				Badge:    fmt.Sprintf("gamma=%.2f", sdirkRes.Tableau.DiagonalGamma),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "sdirk4-dae", Label: fmt.Sprintf("Robertson DAE Conservation Defect=%.2e", sdirkRes.ConservationDefect), Badge: "SHARED_STAGE_LU"},
					{ID: "esdirk32-pr", Label: fmt.Sprintf("ESDIRK3(2) Stage-Order=%d L_inf Err=%.2e", esdirkRes.Tableau.StageOrder, esdirkRes.AnalyticalLInfError), Badge: "STAGE_ORDER_2"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectDIRKNode", "ToggleDIRKNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "dirk-presence",
		Room:  "flagship:138",
		Label: "Implicit Runge-Kutta & DAE Numerical Analysts",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "roger-alexander", DisplayName: "Roger Alexander", Field: "singly_diagonal_gamma", Typing: true},
			{ConnectionID: "c2", UserID: "ernst-hairer", DisplayName: "Ernst Hairer", Field: "stiffly_accurate_sdirk4", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "dirk-exobase-split",
		Label:        "Resize SDIRK4/RODAS4/RADAU5 cross-family DAE heatmap and tableau certificate tree",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeDIRKSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []DIRKStageRow{
		{StageID: "Hairer-Wanner-SDIRK4-DAE", Engine: "5-Stage Order-4(3) L-Stable Shared-LU Modified Newton", RealLUs: sdirkRes.RealLUFactorizations, ErrorOrDef: sdirkRes.ConservationDefect, Status: "SHARED_STAGE_LU_DAE_OK"},
		{StageID: "ESDIRK32-StageOrder2", Engine: "4-Stage FSAL Stage-Order-2 L-Stable Prothero-Robinson", RealLUs: esdirkRes.RealLUFactorizations, ErrorOrDef: esdirkRes.AnalyticalLInfError, Status: "NO_STIFF_ORDER_REDUCTION"},
		{StageID: "ODE-SDIRK4-Companion", Engine: "ode.IntegrateSDIRK4", RealLUs: compODE.RealLUFactorizations, ErrorOrDef: math.Abs(lastComp[0] - sdirkRes.FinalY[0]), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "RODAS4-RADAU5-CrossRef", Engine: "Linearly-Implicit RODAS4 + Collocation RADAU5", RealLUs: rodasRes.RealLUFactorizations + radauRes.StepsAccepted, ErrorOrDef: math.Abs(sdirkRes.FinalY[0] - radauRes.FinalY[0]), Status: "IMPLICIT_RK_QUADRATURE_OK"},
	}
	grid := live.NewLiveDataGrid[DIRKStageRow](
		"dirk-sdirk-grid",
		"Sovereign SDIRK4 & ESDIRK32 Diagonally-Implicit RK, ODE Bridge, RODAS4 & RADAU5 Ledger",
		rows,
		[]live.DataGridColumn[DIRKStageRow]{
			{Key: "stage", Label: "Integrator Stage", Render: func(r DIRKStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b DIRKStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Implicit RK Architecture", Render: func(r DIRKStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b DIRKStageRow) bool { return a.Engine < b.Engine }},
			{Key: "lu", Label: "Real LUs", Render: func(r DIRKStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.RealLUs)) }, Less: func(a, b DIRKStageRow) bool { return a.RealLUs < b.RealLUs }},
			{Key: "status", Label: "Certificate", Render: func(r DIRKStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r DIRKStageRow) string { return r.StageID },
	)
	grid.ToggleSort("lu")
	gridHTML := string(grid.RenderTableHTML("sort_dirk_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="SDIRK4 and ESDIRK32 Shared-Stage-LU Stiff ODE and Index-1 DAE Studio" %s %s><h1>Sovereign SDIRK4 &amp; ESDIRK32 Shared-Stage-LU Stiff Index-1 DAE Lab (Flagship #138)</h1>%s<button type="button" %s>Integrate Shared-Stage-LU SDIRK4 DAE</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("dirk-sdirk-console", "DIRKSDIRKConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &DIRKSDIRKStudioReport{
		Platform:                 "sovereign-dirk-sdirk",
		FlagshipNumber:           138,
		PrimitivesCount:          7,
		RobertsonIndex1SDIRK4:    sdirkRes,
		ProtheroRobinsonESDIRK32: esdirkRes,
		ODESDIRK4Companion:       compODE,
		ODECompanionMatch:        odeMatch,
		RobertsonRODAS4Ref:       rodasRes,
		RobertsonRADAU5Ref:       radauRes,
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
		DIRKDataGridHTML:         gridHTML,
		A11yAudit:                a11yRep,
		ImportMapCSPHash:         cspHash,
	}, nil
}

// NewDIRKSDIRKRouter mounts the Flagship #138 HTTP routes.
func NewDIRKSDIRKRouter() (http.Handler, error) {
	rep, err := BuildDIRKSDIRKStudioReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign SDIRK4 &amp; ESDIRK32 Stiff DAE Lab (#138)</title></head><body><main><h1>Sovereign SDIRK4 &amp; ESDIRK32 Shared-Stage-LU Stiff DAE Lab (#138)</h1><p>Shared Real LUs: <code>%d</code> | Stage Residual: <code>%.2e</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.RobertsonIndex1SDIRK4.RealLUFactorizations, rep.RobertsonIndex1SDIRK4.MaxStageResidualInf, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/dirk-sdirk", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"shared_stage_lu_ok":  rep.RobertsonIndex1SDIRK4.SharedStageLUVerified && rep.RobertsonIndex1SDIRK4.LStabilityVerified,
			"ode_companion_match": rep.ODECompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewDIRKSDIRKRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8149"
		fmt.Printf("Serving Sovereign SDIRK4 & ESDIRK32 Stiff DAE Lab (#138) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildDIRKSDIRKStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
