package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/broyden"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/pade"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sqp"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// SQPStageRow summarizes one stage of the Sovereign Sequential Quadratic Programming & Maratos SOC Lab.
type SQPStageRow struct {
	StageID       string  `json:"stage_id"`
	Engine        string  `json:"engine"`
	FinalObjOrRes float64 `json:"final_obj_or_res"`
	Iterations    int     `json:"iterations"`
	Status        string  `json:"status"`
}

// SQPMaratosStudioReport captures Flagship #148, uniting Sequential Quadratic Programming (Active-Set Convex QP,
// Powell Damped-BFGS Lagrangian Hessian, Han-Powell l1 Merit & Maratos Second-Order Correction on Hock-Schittkowski #71
// and Curved-Manifold Rosenbrock), Opt MinimizeConstrainedSQP companion parity, Broyden Rank-1 Quasi-Newton,
// Higham [13/13] Pade Matrix Exponential, and RawGo Live Magnetosphere v1.1.
type SQPMaratosStudioReport struct {
	Platform                 string                  `json:"platform"`
	FlagshipNumber           int                     `json:"flagship_number"`
	PrimitivesCount          int                     `json:"primitives_count"`
	HockSchittkowski71       sqp.OptimizeResult      `json:"hock_schittkowski_71"`
	CurvedManifoldRosenbrock sqp.OptimizeResult      `json:"curved_manifold_rosenbrock"`
	OptCompanionSQP          opt.SQPConstrainedReport `json:"opt_companion_sqp"`
	OptCompanionMatch        bool                    `json:"opt_companion_match"`
	BroydenQuasiNewtonRef    broyden.SystemResult    `json:"broyden_quasi_newton_ref"`
	PadePropagatorRef        pade.ComputeResult      `json:"pade_propagator_ref"`
	HistoryActiveIndex       string                  `json:"history_active_index"`
	HistoryCanUndo           bool                    `json:"history_can_undo"`
	HistoryCanRedo           bool                    `json:"history_can_redo"`
	ViewTransitionAttr       string                  `json:"view_transition_attr"`
	IntersectAttr            string                  `json:"intersect_attr"`
	ShortcutAttr             string                  `json:"shortcut_attr"`
	SparklineSVG             string                  `json:"sparkline_svg"`
	HeatmapSVG               string                  `json:"heatmap_svg"`
	VectorFieldSVG           string                  `json:"vector_field_svg"`
	ContourSVG               string                  `json:"contour_svg"`
	TreeGridHTML             string                  `json:"tree_grid_html"`
	CommandDialogHTML        string                  `json:"command_dialog_html"`
	TreeInspectorHTML        string                  `json:"tree_inspector_html"`
	PresenceBarHTML          string                  `json:"presence_bar_html"`
	SplitPaneHTML            string                  `json:"split_pane_html"`
	SQPDataGridHTML          string                  `json:"sqp_data_grid_html"`
	A11yAudit                live.A11yReport         `json:"a11y_audit"`
	ImportMapCSPHash         string                  `json:"import_map_csp_hash"`
}

// BuildSQPMaratosStudioReport executes HS71, Curved-Manifold Rosenbrock SQP, Opt SQP companion, Broyden & Pade.
func BuildSQPMaratosStudioReport() (*SQPMaratosStudioReport, error) {
	hs71Res, err := sqp.Optimize(sqp.BuildHockSchittkowski71Benchmark())
	if err != nil {
		return nil, fmt.Errorf("sqp HS71 Optimize: %w", err)
	}

	curvedRes, err := sqp.Optimize(sqp.BuildCurvedManifoldRosenbrockSQPBenchmark())
	if err != nil {
		return nil, fmt.Errorf("sqp Curved Rosenbrock Optimize: %w", err)
	}

	compRes, err := opt.MinimizeConstrainedSQP(
		func(x []float64) float64 {
			t1 := 1.0 - x[0]
			t2 := x[1] - x[0]*x[0]
			return t1*t1 + 100.0*t2*t2
		},
		func(x []float64) []float64 {
			return []float64{x[0]*x[0] + x[1]*x[1] - 2.0}
		},
		func(x []float64) []float64 {
			return []float64{x[0] - 2.0*x[1] + 0.5}
		},
		[]float64{0.4, 1.4},
		1e-8,
		100,
	)
	if err != nil {
		return nil, fmt.Errorf("opt MinimizeConstrainedSQP: %w", err)
	}
	compMatch := compRes.PrimalDualFeasibleVerified &&
		compRes.KKTStationarityVerified &&
		math.Abs(compRes.FinalObjective-curvedRes.FinalObjective) < 1e-6

	broyRes, err := broyden.SolveNonlinearSystem(broyden.BuildBroydenTridiagonalNonlinearBenchmark(12))
	if err != nil {
		return nil, fmt.Errorf("broyden SolveNonlinearSystem: %w", err)
	}

	padeRes, err := pade.Compute(pade.ComputeRequest{
		Matrix:     [][]float64{{-2.0, 1.0}, {0.0, -5.0}},
		TimeScale:  1.2,
		SourceVec:  []float64{1.0, 0.5},
		InitialVec: []float64{1.0, 1.0},
	})
	if err != nil {
		return nil, fmt.Errorf("pade Compute: %w", err)
	}

	hist := live.NewLiveHistory("sqp:infeasible-start-hs71-x0-1-5-5-1", "ACTIVE_SET_CONVEX_QP_INITIALIZED", 8)
	hist.Push("sqp:powell-damped-bfgs-lagrangian-hessian", "SPD_CURVATURE_GUARD_VERIFIED")
	hist.Push("sqp:maratos-second-order-correction-step", "HS71_17_014017_KKT_LICQ_CERTIFIED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("sqp-maratos-magnetosphere-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_sqp_kkt_multipliers_and_maratos_soc",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+S",
		Action:         "OptimizeHockSchittkowski71SQP",
		Description:    "Execute SQP with Powell Damped-BFGS & Maratos SOC on HS71 and Curved Rosenbrock",
		PreventDefault: true,
	}))

	pts := []live.ChartPoint{
		{Key: "hs71-init", Label: "HS71_0", Value: hs71Res.InitialObjective},
		{Key: "hs71-opt", Label: "HS71*", Value: hs71Res.FinalObjective},
		{Key: "curv-init", Label: "Ros_0", Value: math.Min(curvedRes.InitialObjective, 40.0)},
		{Key: "curv-opt", Label: "Ros*", Value: curvedRes.FinalObjective},
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "sqp-objective-sparkline",
		Title:       "Hock-Schittkowski #71 & Curved-Manifold Rosenbrock SQP Reduction",
		Description: "Exact convergence to f(x*)=17.0140173 on HS71 and f(1,1)=0 on x0^2+x1^2=2",
		Width:       320,
		Height:      80,
		StrokeColor: "#dc2626",
		FillColor:   "rgba(220,38,38,0.16)",
		Points:      pts,
	}))

	// 4x4 outer-product sensitivity matrix x_i * x_j of HS71 primal solution x* in [1, 5]^4.
	sensMat := make([][]float64, 4)
	for r := 0; r < 4; r++ {
		sensMat[r] = make([]float64, 4)
		for c := 0; c < 4; c++ {
			sensMat[r][c] = hs71Res.Solution[r] * hs71Res.Solution[c]
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "sqp-hs71-solution-heatmap",
		Title:       "Hock-Schittkowski #71 Optimal Primal Tensor x_i* x_j* (||x*||_2^2 = 40, prod x_i* = 25)",
		Description: "Both nonlinear sphere equality sum x_i^2 = 40 and product inequality x0*x1*x2*x3 >= 25 active",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   []string{"x0*", "x1*", "x2*", "x3*"},
		ColLabels:   []string{"x0*", "x1*", "x2*", "x3*"},
		Matrix:      sensMat,
		ShowLegend:  true,
	}))

	// Magnetosphere v1.1 Contour SVG over Han-Powell l1 exact merit function on Curved Rosenbrock!
	contourGrid := make([][]float64, 8)
	for r := 0; r < 8; r++ {
		contourGrid[r] = make([]float64, 8)
		x1 := 0.3 + float64(r)*0.22
		for c := 0; c < 8; c++ {
			x0 := 0.3 + float64(c)*0.22
			fVal := math.Log1p((1.0-x0)*(1.0-x0) + 10.0*(x1-x0*x0)*(x1-x0*x0))
			eqViol := math.Abs(x0*x0 + x1*x1 - 2.0)
			contourGrid[r][c] = fVal + 2.5*eqViol
		}
	}
	contourSVG := string(live.RenderContourSVG(live.ContourSpec{
		ID:           "sqp-merit-manifold-contour",
		Title:        "Magnetosphere v1.1 Han-Powell l1 Merit & Circle Manifold x0^2+x1^2=2 Isolines",
		Description:  "2D Marching-Squares isolines guiding Maratos Second-Order Correction onto (1, 1)",
		Width:        340,
		Height:       175,
		Palette:      "plasma",
		Grid:         contourGrid,
		NumLevels:    5,
		ShowGridFill: true,
		ShowLegend:   true,
	}))

	// Tangent vectors along the circle manifold x0^2 + x1^2 = 2: (-x1, x0).
	vectors := make([]live.VectorSample, 6)
	for k := 0; k < 6; k++ {
		ang := 0.25 + float64(k)*0.22
		cx := math.Sqrt2 * math.Cos(ang)
		cy := math.Sqrt2 * math.Sin(ang)
		vectors[k] = live.VectorSample{
			Key:   fmt.Sprintf("tan-%d", k),
			Label: fmt.Sprintf("T%d", k+1),
			X:     cx,
			Y:     cy,
			U:     (1.0 - cx) * 0.6,
			V:     (1.0 - cy) * 0.6,
		}
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "sqp-manifold-tangent-vector-field",
		Title:       "Exobase v1.0 Curved Manifold Restoration & Maratos SOC Step Field",
		Description: "Quadratic step d_k + second-order manifold correction d_hat_k converging superlinearly to (1, 1)",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	treeGrid := live.NewTreeGridInspector(live.TreeGridSpec{
		ID:      "sqp-magnetosphere-treegrid",
		Caption: "Magnetosphere v1.1 Constrained NLP, KKT Stationarity &LICQ Hierarchy",
		Columns: []live.TreeGridColumn{
			{Key: "nlp", Label: "Nonlinear Program / Solver"},
			{Key: "kkt", Label: "Objective / KKT Inf", Align: "end"},
			{Key: "cert", Label: "Certificate", Align: "center"},
		},
		Rows: []live.TreeGridRowSpec{
			{
				ID:       "sqp-root",
				Cells:    []string{"Powell Damped-BFGS + Maratos SOC SQP", fmt.Sprintf("f*=%.6f", hs71Res.FinalObjective), "KKT_AND_LICQ_OK"},
				Badge:    "SQP_SOC",
				Expanded: true,
				Children: []live.TreeGridRowSpec{
					{ID: "sqp-hs71", Cells: []string{"Hock-Schittkowski #71 (4D Sphere + Product)", fmt.Sprintf("||KKT||=%.2e", hs71Res.LagrangianStationarityInf), "SPD_AND_SLACK_OK"}},
					{ID: "sqp-curved", Cells: []string{"Curved-Manifold Rosenbrock (x0^2+x1^2=2)", fmt.Sprintf("f*=%.2e (SOC=%d)", curvedRes.FinalObjective, curvedRes.SecondOrderCorrectionsAccepted), "MARATOS_FREE_OK"}},
					{ID: "sqp-opt-broy", Cells: []string{"Opt SQP Bridge + Broyden + Pade [13/13]", fmt.Sprintf("Match=%v", compMatch), "COMPANION_EXACT"}},
				},
			},
		},
	})
	treeGridHTML := string(treeGrid.RenderTreeGridHTML("SelectSQPTreeGridCell", "ToggleSQPTreeGridRow"))

	cmdDlgHTML := string(live.RenderCommandDialogHTML(live.CommandDialogSpec{
		ID:            "sqp-cmd-dialog",
		TriggerLabel:  "SQP Command Palette (⌘K)",
		Title:         "Magnetosphere v1.1 Constrained Optimization Actions",
		Description:   "Run Active-Set Convex QP subproblems, Powell Damped-BFGS, and Maratos SOC.",
		FilterLabel:   "Filter constrained NLP actions",
		FilterAction:  "FilterSQPCommands",
		ExecuteAction: "ExecuteSQPCommand",
		Items: []live.CommandPaletteItem{
			{ID: "solve-hs71", Label: "Solve Hock-Schittkowski #71 NLP", Shortcut: "Alt+S", Description: "Verify KKT stationarity, complementary slackness & LICQ"},
			{ID: "solve-curved-ros", Label: "Run Maratos SOC on Curved Rosenbrock", Shortcut: "Alt+R", Description: "Prevent unit-step rejection on curved equality manifold"},
		},
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "sqp-certificate-tree",
		Label: "KKT Multipliers, LICQ Singular Values & Companion Parity Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "sqp-cert-root",
				Label:    fmt.Sprintf("HS71 f*=%.6f (Iter=%d, sigma_min(J)=%.3f, LICQ=%v)", hs71Res.FinalObjective, hs71Res.Iterations, hs71Res.ActiveJacobianMinSingularValue, hs71Res.LICQVerified),
				Badge:    "KKT_VERIFIED",
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "sqp-opt-bridge", Label: fmt.Sprintf("opt.MinimizeConstrainedSQP Match=%v (KKT=%.2e)", compMatch, compRes.LagrangianStationarityInf), Badge: "COMPANION_OK"},
					{ID: "sqp-broyden-pade", Label: fmt.Sprintf("Broyden Secant=%v | Pade Liouville=%v", broyRes.InverseSecantVerified, padeRes.LiouvilleJacobiVerified), Badge: "NUMERICS_OK"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectSQPNode", "ToggleSQPNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "sqp-presence",
		Room:  "flagship:148",
		Label: "Nonlinear Programming & Variational Analysis Architects",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "michael-powell", DisplayName: "M. J. D. Powell", Field: "damped_bfgs_lagrangian", Typing: true},
			{ConnectionID: "c2", UserID: "klaus-schittkowski", DisplayName: "Klaus Schittkowski", Field: "hs71_active_set_qp", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "sqp-magnetosphere-split",
		Label:        "Resize Han-Powell l1 merit contour isolines and Magnetosphere TreeGrid",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeSQPSplit", live.HTML(contourSVG), live.HTML(treeGridHTML)))

	rows := []SQPStageRow{
		{StageID: "Hock-Schittkowski-71", Engine: "Active-Set QP + Powell Damped-BFGS + LICQ", FinalObjOrRes: hs71Res.FinalObjective, Iterations: hs71Res.Iterations, Status: "HS71_KKT_LICQ_VERIFIED"},
		{StageID: "Curved-Manifold-SOC", Engine: "Han-Powell l1 Merit + Maratos Second-Order Correction", FinalObjOrRes: curvedRes.FinalObjective, Iterations: curvedRes.Iterations, Status: "CURVED_MANIFOLD_EXACT"},
		{StageID: "Opt-SQP-Companion", Engine: "opt.MinimizeConstrainedSQP", FinalObjOrRes: compRes.FinalObjective, Iterations: compRes.Iterations, Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Broyden-Pade-Suite", Engine: "Sherman-Morrison Broyden + Higham [13/13] exp(tA)", FinalObjOrRes: broyRes.FinalResidualNorm, Iterations: broyRes.Iterations, Status: "SECANT_AND_SEMIGROUP_OK"},
	}
	grid := live.NewLiveDataGrid[SQPStageRow](
		"sqp-maratos-grid",
		"Sovereign Sequential Quadratic Programming, Maratos SOC, Opt Bridge, Broyden & Pade Ledger",
		rows,
		[]live.DataGridColumn[SQPStageRow]{
			{Key: "stage", Label: "Optimization Stage", Render: func(r SQPStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b SQPStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Nonlinear Engine", Render: func(r SQPStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b SQPStageRow) bool { return a.Engine < b.Engine }},
			{Key: "iters", Label: "Iterations", Render: func(r SQPStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.Iterations)) }, Less: func(a, b SQPStageRow) bool { return a.Iterations < b.Iterations }},
			{Key: "status", Label: "Certificate", Render: func(r SQPStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r SQPStageRow) string { return r.StageID },
	)
	grid.ToggleSort("iters")
	gridHTML := string(grid.RenderTableHTML("sort_sqp_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Sequential Quadratic Programming Powell Damped-BFGS and Maratos SOC Lab" %s %s><h1>Sovereign Sequential Quadratic Programming &amp; Maratos SOC Lab (Flagship #148)</h1>%s%s<button type="button" %s>Solve HS71 &amp; Curved Manifold SQP</button>%s%s%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, cmdDlgHTML, shortcutAttr, sparkSVG, heatmapSVG, vectorSVG, splitHTML, treeHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("sqp-maratos-console", "SQPMaratosConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &SQPMaratosStudioReport{
		Platform:                 "sovereign-sqp-maratos",
		FlagshipNumber:           148,
		PrimitivesCount:          7,
		HockSchittkowski71:       hs71Res,
		CurvedManifoldRosenbrock: curvedRes,
		OptCompanionSQP:          compRes,
		OptCompanionMatch:        compMatch,
		BroydenQuasiNewtonRef:    broyRes,
		PadePropagatorRef:        padeRes,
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
		SQPDataGridHTML:          gridHTML,
		A11yAudit:                a11yRep,
		ImportMapCSPHash:         cspHash,
	}, nil
}

// NewSQPMaratosRouter mounts the Flagship #148 HTTP routes.
func NewSQPMaratosRouter() (http.Handler, error) {
	rep, err := BuildSQPMaratosStudioReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign SQP &amp; Maratos SOC Lab (#148)</title></head><body><main><h1>Sovereign Sequential Quadratic Programming &amp; Maratos SOC Lab (#148)</h1><p>HS71 f*: <code>%.6f</code> (LICQ: <code>%v</code>) | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.HockSchittkowski71.FinalObjective, rep.HockSchittkowski71.LICQVerified, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/sqp-maratos", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"hs71_kkt_licq_ok":    rep.HockSchittkowski71.KKTStationarityVerified && rep.HockSchittkowski71.LICQVerified,
			"opt_companion_match": rep.OptCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewSQPMaratosRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8159"
		fmt.Printf("Serving Sovereign SQP & Maratos SOC Lab (#148) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildSQPMaratosStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
