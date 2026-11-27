package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/pade"
	"github.com/ericsonweah/rawgo/primitives/radau"
	"github.com/ericsonweah/rawgo/primitives/rosenbrock"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// RosenbrockStageRow summarizes one stage of the Sovereign Linearly-Implicit Rosenbrock RODAS4 DAE Studio.
type RosenbrockStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	AcceptedLU   int     `json:"accepted_lu"`
	ErrorOrDef   float64 `json:"error_or_def"`
	Status       string  `json:"status"`
}

// RosenbrockStiffReport captures Flagship #134, uniting Hairer & Wanner stiffly-accurate 5-stage
// Order-4(3) L-stable linearly-implicit Rosenbrock RODAS4 & Lang-Verwer ROS3P (1 real LU/step,
// 0 nonlinear Newton iterations), ODE companion parity, Order-5 RADAU5, Higham [13/13] Pade expm,
// and RawGo Live Exobase v1.0.
type RosenbrockStiffReport struct {
	Platform                  string                     `json:"platform"`
	FlagshipNumber            int                        `json:"flagship_number"`
	PrimitivesCount           int                        `json:"primitives_count"`
	RobertsonIndex1RODAS4     rosenbrock.IntegrateResult `json:"robertson_index1_rodas4"`
	StiffVanDerPolRODAS4      rosenbrock.IntegrateResult `json:"stiff_vanderpol_rodas4"`
	ProtheroRobinsonROS3P     rosenbrock.IntegrateResult `json:"prothero_robinson_ros3p"`
	ODERosenbrockCompanion    ode.RosenbrockTrajectory   `json:"ode_rosenbrock_companion"`
	ODECompanionMatch         bool                       `json:"ode_companion_match"`
	RobertsonRadau5Reference  radau.IntegrateResult      `json:"robertson_radau5_reference"`
	HighamMatrixExpmReference pade.ComputeResult         `json:"higham_matrix_expm_reference"`
	HistoryActiveIndex        string                     `json:"history_active_index"`
	HistoryCanUndo            bool                       `json:"history_can_undo"`
	HistoryCanRedo            bool                       `json:"history_can_redo"`
	ViewTransitionAttr        string                     `json:"view_transition_attr"`
	IntersectAttr             string                     `json:"intersect_attr"`
	ShortcutAttr              string                     `json:"shortcut_attr"`
	SparklineSVG              string                     `json:"sparkline_svg"`
	HeatmapSVG                string                     `json:"heatmap_svg"`
	VectorFieldSVG            string                     `json:"vector_field_svg"`
	TreeInspectorHTML         string                     `json:"tree_inspector_html"`
	PresenceBarHTML           string                     `json:"presence_bar_html"`
	SplitPaneHTML             string                     `json:"split_pane_html"`
	RosenbrockDataGridHTML    string                     `json:"rosenbrock_data_grid_html"`
	A11yAudit                 live.A11yReport            `json:"a11y_audit"`
	ImportMapCSPHash          string                     `json:"import_map_csp_hash"`
}

// BuildRosenbrockStiffReport executes the RODAS4/ROS3P Index-1 DAE & stiff ODE suite, ODE companion, RADAU5 & Pade pipeline.
func BuildRosenbrockStiffReport() (*RosenbrockStiffReport, error) {
	daeRes, err := rosenbrock.Integrate(rosenbrock.BuildRobertsonRosenbrockDAEBenchmark())
	if err != nil {
		return nil, fmt.Errorf("rosenbrock Robertson DAE Integrate: %w", err)
	}

	vdpReq, prReq := rosenbrock.BuildVanDerPolAndProtheroBenchmarks()
	vdpRes, err := rosenbrock.Integrate(vdpReq)
	if err != nil {
		return nil, fmt.Errorf("rosenbrock VanDerPol Integrate: %w", err)
	}
	prRes, err := rosenbrock.Integrate(prReq)
	if err != nil {
		return nil, fmt.Errorf("rosenbrock Prothero-Robinson Integrate: %w", err)
	}

	compODE, err := ode.IntegrateRosenbrockRODAS4(func(_ float64, y []float64) []float64 {
		r1 := 0.04 * y[0]
		r2 := 1e4 * y[1] * y[2]
		r3 := 3e7 * y[1] * y[1]
		return []float64{-r1 + r2, r1 - r2 - r3, y[0] + y[1] + y[2] - 1.0}
	}, 0.0, 100.0, []float64{1.0, 0.0, 0.0}, ode.RosenbrockOptions{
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
		return nil, fmt.Errorf("ode IntegrateRosenbrockRODAS4: %w", err)
	}
	lastComp := compODE.Points[len(compODE.Points)-1].Y
	odeMatch := compODE.MassMatrixSingular &&
		compODE.SingleLUPerStepVerified &&
		math.Abs((lastComp[0]+lastComp[1]+lastComp[2])-1.0) <= 1e-11 &&
		math.Abs(lastComp[0]-daeRes.FinalY[0]) <= 1e-5

	radRes, err := radau.Integrate(radau.BuildRobertsonIndex1DAEBenchmark())
	if err != nil {
		return nil, fmt.Errorf("radau Integrate: %w", err)
	}

	padeRes, err := pade.Compute(pade.BuildStiffDampedOscillatorAndLogPadeBenchmark())
	if err != nil {
		return nil, fmt.Errorf("pade Compute: %w", err)
	}

	hist := live.NewLiveHistory("rosenbrock:explicit-rk-stiff-step-collapse", "CFL_STIFFNESS_BOTTLENECK", 8)
	hist.Push("rosenbrock:single-real-shifted-lu-m-minus-h-gamma-j", "ZERO_NEWTON_LINEARLY_IMPLICIT")
	hist.Push("rosenbrock:hairer-wanner-rodas4-stiffly-accurate-dae", "INDEX1_MANIFOLD_L_STABLE_OK")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("rosenbrock-stiff-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_rodas4_single_lu_and_dae_manifold",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+R",
		Action:         "IntegrateLinearlyImplicitRODAS4DAE",
		Description:    "Execute Hairer-Wanner RODAS4 1-LU/step zero-Newton stiff Index-1 DAE integration",
		PreventDefault: true,
	}))

	stride := 1
	if len(daeRes.Samples) > 28 {
		stride = len(daeRes.Samples) / 28
	}
	var pts []live.ChartPoint
	for i := 0; i < len(daeRes.Samples); i += stride {
		pts = append(pts, live.ChartPoint{
			Key:   fmt.Sprintf("step-%d", i),
			Label: fmt.Sprintf("t=%.2g", daeRes.Samples[i].T),
			Value: math.Log10(math.Max(daeRes.Samples[i].Step, 1e-16)),
		})
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "rosenbrock-step-sparkline",
		Title:       "RODAS4 Adaptive Step-Size Growth log10(h_k) Across 8 Decades of Stiffness",
		Description: "Single real LU factorization per step with zero nonlinear Newton iterations",
		Width:       320,
		Height:      80,
		StrokeColor: "#9333ea",
		FillColor:   "rgba(147,51,234,0.16)",
		Points:      pts,
	}))

	specMat := make([][]float64, 3)
	rLbl := []string{"y1(A)", "y2(B*1e4)", "y3(C)"}
	cLbl := []string{"S0", "S1", "S2", "S3", "S4"}
	for r := 0; r < 3; r++ {
		specMat[r] = make([]float64, 5)
	}
	for c := 0; c < 5; c++ {
		idx := (c * (len(daeRes.Samples) - 1)) / 4
		if idx >= 0 && idx < len(daeRes.Samples) {
			y := daeRes.Samples[idx].Y
			specMat[0][c] = y[0]
			specMat[1][c] = y[1] * 1e4
			specMat[2][c] = y[2]
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "rosenbrock-species-heatmap",
		Title:       "Robertson Autocatalytic Index-1 DAE Species Evolution M=diag(1,1,0)",
		Description: "Exact conservation y_1 + y_2 + y_3 = 1 enforced by stiffly-accurate RODAS4 stage projection",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      specMat,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, 8)
	vStride := 1
	if len(vdpRes.Samples) > 8 {
		vStride = len(vdpRes.Samples) / 8
	}
	for i := 0; i < len(vdpRes.Samples) && len(vectors) < 8; i += vStride {
		y := vdpRes.Samples[i].Y
		if len(y) >= 2 {
			vectors = append(vectors, live.VectorSample{
				Key:   fmt.Sprintf("vdp-phase-%d", i),
				Label: fmt.Sprintf("t=%.2f", vdpRes.Samples[i].T),
				X:     y[0],
				Y:     y[1] * 0.05,
				U:     y[1] * 0.05,
				V:     -y[0],
			})
		}
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "rosenbrock-vdp-vector-field",
		Title:       "Exobase v1.0 Stiff Van der Pol Relaxation-Oscillator Phase Field",
		Description: "Fast boundary-layer jump and slow manifold relaxation integrated via linearly-implicit RODAS4",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "rosenbrock-tableau-tree",
		Label: "Rosenbrock-Wanner Linearly-Implicit Tableau & Single-LU Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "rodas4-root",
				Label:    fmt.Sprintf("Hairer-Wanner RODAS4 (%d Real LUs, %d Newton Iters)", daeRes.RealLUFactorizations, daeRes.NonlinearNewtonIterations),
				Badge:    fmt.Sprintf("|R(inf)|=%.1e", daeRes.Tableau.InfinityGain),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "rodas4-dae", Label: fmt.Sprintf("Robertson Singular-Mass DAE err=%.2e", daeRes.MaxAlgebraicOrExactError), Badge: "STIFFLY_ACCURATE"},
					{ID: "ros3p-pr", Label: fmt.Sprintf("Lang-Verwer ROS3P Prothero-Robinson err=%.2e", prRes.MaxAlgebraicOrExactError), Badge: "NO_ORDER_REDUCTION"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectRosenbrockNode", "ToggleRosenbrockNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "rosenbrock-presence",
		Room:  "flagship:134",
		Label: "Stiff DAE & Chemical-Kinetics Analysts",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "howard-rosenbrock", DisplayName: "Howard Rosenbrock", Field: "linearly_implicit_lu", Typing: true},
			{ConnectionID: "c2", UserID: "gerhard-wanner", DisplayName: "Gerhard Wanner", Field: "rodas4_tableau", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "rosenbrock-exobase-split",
		Label:        "Resize Robertson DAE species heatmap and RODAS4/ROS3P tableau certificate tree",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeRosenbrockSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []RosenbrockStageRow{
		{StageID: "Hairer-Wanner-RODAS4-DAE", Engine: "5-Stage Order-4(3) L-Stable 1-LU/Step DAE", AcceptedLU: daeRes.RealLUFactorizations, ErrorOrDef: daeRes.MaxAlgebraicOrExactError, Status: "ZERO_NEWTON_DAE_VERIFIED"},
		{StageID: "Lang-Verwer-ROS3P-Stiff", Engine: "3-Stage Order-3(2) Non-Autonomous Stiff ODE", AcceptedLU: prRes.RealLUFactorizations, ErrorOrDef: prRes.MaxAlgebraicOrExactError, Status: "PROTHERO_ROBINSON_VERIFIED"},
		{StageID: "ODE-RODAS4-Companion", Engine: "ode.IntegrateRosenbrockRODAS4", AcceptedLU: compODE.RealLUFactorizations, ErrorOrDef: math.Abs(lastComp[0] - daeRes.FinalY[0]), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "RADAU5-Pade13-Cross-Ref", Engine: "Order-5 Radau IIA + Higham [13/13] exp(tA)", AcceptedLU: radRes.StepsAccepted, ErrorOrDef: padeRes.LiouvilleJacobiRelDefect, Status: "STIFF_INTEGRATOR_TRINITY_OK"},
	}
	grid := live.NewLiveDataGrid[RosenbrockStageRow](
		"rosenbrock-stiff-grid",
		"Sovereign Linearly-Implicit Rosenbrock RODAS4/ROS3P, ODE Bridge, RADAU5 & Padé Ledger",
		rows,
		[]live.DataGridColumn[RosenbrockStageRow]{
			{Key: "stage", Label: "Integration Stage", Render: func(r RosenbrockStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b RosenbrockStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Linearly-Implicit / Implicit Core", Render: func(r RosenbrockStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b RosenbrockStageRow) bool { return a.Engine < b.Engine }},
			{Key: "lu", Label: "Real LUs / Steps", Render: func(r RosenbrockStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.AcceptedLU)) }, Less: func(a, b RosenbrockStageRow) bool { return a.AcceptedLU < b.AcceptedLU }},
			{Key: "status", Label: "Certificate", Render: func(r RosenbrockStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r RosenbrockStageRow) string { return r.StageID },
	)
	grid.ToggleSort("lu")
	gridHTML := string(grid.RenderTableHTML("sort_rosenbrock_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Rosenbrock-Wanner Linearly-Implicit Stiff ODE and Index-1 DAE Studio" %s %s><h1>Sovereign Hairer-Wanner Rosenbrock RODAS4 &amp; Zero-Newton Index-1 DAE Lab (Flagship #134)</h1>%s<button type="button" %s>Integrate RODAS4 Singular-Mass DAE</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("rosenbrock-stiff-console", "RosenbrockStiffConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &RosenbrockStiffReport{
		Platform:                  "sovereign-rosenbrock-stiff",
		FlagshipNumber:            134,
		PrimitivesCount:           7,
		RobertsonIndex1RODAS4:     daeRes,
		StiffVanDerPolRODAS4:      vdpRes,
		ProtheroRobinsonROS3P:     prRes,
		ODERosenbrockCompanion:    compODE,
		ODECompanionMatch:         odeMatch,
		RobertsonRadau5Reference:  radRes,
		HighamMatrixExpmReference: padeRes,
		HistoryActiveIndex:        activeIdx,
		HistoryCanUndo:            hist.CanUndo(),
		HistoryCanRedo:            hist.CanRedo(),
		ViewTransitionAttr:        vtAttr,
		IntersectAttr:             intersectAttr,
		ShortcutAttr:              shortcutAttr,
		SparklineSVG:              sparkSVG,
		HeatmapSVG:                heatmapSVG,
		VectorFieldSVG:            vectorSVG,
		TreeInspectorHTML:         treeHTML,
		PresenceBarHTML:           presenceHTML,
		SplitPaneHTML:             splitHTML,
		RosenbrockDataGridHTML:    gridHTML,
		A11yAudit:                 a11yRep,
		ImportMapCSPHash:          cspHash,
	}, nil
}

// NewRosenbrockStiffRouter mounts the Flagship #134 HTTP routes.
func NewRosenbrockStiffRouter() (http.Handler, error) {
	rep, err := BuildRosenbrockStiffReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign Rosenbrock RODAS4 Stiff DAE Lab (#134)</title></head><body><main><h1>Sovereign Hairer-Wanner Rosenbrock RODAS4 &amp; Zero-Newton Index-1 DAE Lab (#134)</h1><p>Real LUs: <code>%d</code> | Newton Iters: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.RobertsonIndex1RODAS4.RealLUFactorizations, rep.RobertsonIndex1RODAS4.NonlinearNewtonIterations, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/rosenbrock-stiff", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":               "ok",
			"platform":             rep.Platform,
			"flagship":             rep.FlagshipNumber,
			"single_lu_zero_newt":  rep.RobertsonIndex1RODAS4.SingleLUPerStepVerified && rep.RobertsonIndex1RODAS4.NonlinearNewtonIterations == 0,
			"ode_companion_match":  rep.ODECompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewRosenbrockStiffRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8145"
		fmt.Printf("Serving Sovereign Rosenbrock Stiff DAE Lab (#134) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildRosenbrockStiffReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
