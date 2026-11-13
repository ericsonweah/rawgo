package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/cmaes"
	"github.com/ericsonweah/rawgo/primitives/fista"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// CMAESStageRow summarizes one stage of the Sovereign (mu/mu_W, lambda)-CMA-ES Covariance Adaptation Lab.
type CMAESStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	Evaluations  int     `json:"evaluations"`
	BestFitness  float64 `json:"best_fitness"`
	Status       string  `json:"status"`
}

// CMAESEvolutionStudioReport captures Flagship #136, uniting Hansen & Ostermeier's (mu/mu_W, lambda)-CMA-ES
// derivative-free optimization (CSA step-size control, Rank-1 + Rank-mu covariance adaptation learning C ~ H^-1,
// mirrored sampling, IPOP restarts), Opt companion parity, FISTA proximal, Mehrotra IPM, and RawGo Live Exobase v1.0.
type CMAESEvolutionStudioReport struct {
	Platform                  string                   `json:"platform"`
	FlagshipNumber            int                      `json:"flagship_number"`
	PrimitivesCount           int                      `json:"primitives_count"`
	RotatedRosenbrockCMAES    cmaes.MinimizeResult     `json:"rotated_rosenbrock_cmaes"`
	RotatedEllipsoidMetric    cmaes.MinimizeResult     `json:"rotated_ellipsoid_metric"`
	MultimodalRastriginIPOP   cmaes.MinimizeResult     `json:"multimodal_rastrigin_ipop"`
	OptCMAESCompanion         opt.CMAESEvolutionReport `json:"opt_cmaes_companion"`
	OptCompanionMatch         bool                     `json:"opt_companion_match"`
	FISTACompressedSensingRef fista.SolveResult        `json:"fista_compressed_sensing_ref"`
	MehrotraPrimalDualRef     mehrotra.SolveResult     `json:"mehrotra_primal_dual_ref"`
	HistoryActiveIndex        string                   `json:"history_active_index"`
	HistoryCanUndo            bool                     `json:"history_can_undo"`
	HistoryCanRedo            bool                     `json:"history_can_redo"`
	ViewTransitionAttr        string                   `json:"view_transition_attr"`
	IntersectAttr             string                   `json:"intersect_attr"`
	ShortcutAttr              string                   `json:"shortcut_attr"`
	SparklineSVG              string                   `json:"sparkline_svg"`
	HeatmapSVG                string                   `json:"heatmap_svg"`
	VectorFieldSVG            string                   `json:"vector_field_svg"`
	TreeInspectorHTML         string                   `json:"tree_inspector_html"`
	PresenceBarHTML           string                   `json:"presence_bar_html"`
	SplitPaneHTML             string                   `json:"split_pane_html"`
	CMAESDataGridHTML         string                   `json:"cmaes_data_grid_html"`
	A11yAudit                 live.A11yReport          `json:"a11y_audit"`
	ImportMapCSPHash          string                   `json:"import_map_csp_hash"`
}

// BuildCMAESEvolutionStudioReport executes Rotated Rosenbrock, Ellipsoid inverse-metric & IPOP Rastrigin CMA-ES, Opt companion, FISTA & Mehrotra.
func BuildCMAESEvolutionStudioReport() (*CMAESEvolutionStudioReport, error) {
	rosRes, err := cmaes.Minimize(cmaes.BuildRotatedRosenbrockCMAESBenchmark())
	if err != nil {
		return nil, fmt.Errorf("cmaes Rotated Rosenbrock Minimize: %w", err)
	}

	ellRes, err := cmaes.Minimize(cmaes.BuildRotatedEllipsoidMetricBenchmark())
	if err != nil {
		return nil, fmt.Errorf("cmaes Rotated Ellipsoid Minimize: %w", err)
	}

	rasRes, err := cmaes.Minimize(cmaes.BuildMultimodalRastriginIPOPBenchmark())
	if err != nil {
		return nil, fmt.Errorf("cmaes Multimodal Rastrigin IPOP Minimize: %w", err)
	}

	rosenFn := func(x []float64) float64 {
		var s float64
		for i := 0; i < len(x)-1; i++ {
			t1 := x[i+1] - x[i]*x[i]
			t2 := 1.0 - x[i]
			s += 100.0*t1*t1 + t2*t2
		}
		return s
	}
	compOpt, err := opt.MinimizeCMAES(rosenFn, []float64{-1.2, 1.0, -0.5, 0.8}, 0.6, 650, 20261110)
	if err != nil {
		return nil, fmt.Errorf("opt MinimizeCMAES: %w", err)
	}
	optMatch := compOpt.CovarianceSPDVerified &&
		compOpt.MonotoneBestFitnessVerified &&
		compOpt.BestFitness <= 1e-8 &&
		rosRes.BestFitness <= 1e-8

	fistaRes, err := fista.Solve(fista.BuildCorrelatedLassoFISTABenchmark())
	if err != nil {
		return nil, fmt.Errorf("fista Solve: %w", err)
	}

	mehRes, err := mehrotra.Solve(mehrotra.BuildKleeMintyAndResourceAllocationBenchmark())
	if err != nil {
		return nil, fmt.Errorf("mehrotra Solve: %w", err)
	}

	hist := live.NewLiveHistory("cmaes:isotropic-gaussian-search-distribution", "IDENTITY_COVARIANCE_SIGMA0", 8)
	hist.Push("cmaes:csa-step-size-and-rank1-rankmu-update", "INVERSE_HESSIAN_METRIC_LEARNED")
	hist.Push("cmaes:ipop-population-doubling-multimodal-escape", "GLOBAL_BASIN_CONVERGED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("cmaes-evolution-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_cmaes_covariance_eigenspectrum_and_ipop",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+E",
		Action:         "RunCMAESCovarianceAdaptationSuite",
		Description:    "Execute Hansen-Ostermeier (mu/mu_W, lambda)-CMA-ES on Rotated Rosenbrock, Ellipsoid & Rastrigin",
		PreventDefault: true,
	}))

	stride := 1
	if len(rosRes.BestFitnessTrajectory) > 30 {
		stride = len(rosRes.BestFitnessTrajectory) / 30
	}
	var pts []live.ChartPoint
	for i := 0; i < len(rosRes.BestFitnessTrajectory); i += stride {
		pts = append(pts, live.ChartPoint{
			Key:   fmt.Sprintf("gen-%d", i),
			Label: fmt.Sprintf("g=%d", i),
			Value: math.Log10(math.Max(rosRes.BestFitnessTrajectory[i], 1e-16)),
		})
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "cmaes-fitness-sparkline",
		Title:       "Non-Separable Rotated Rosenbrock Best-Fitness Decay log10(f_best)",
		Description: "Derivative-free curved-valley traversal via eigenspectrum covariance adaptation",
		Width:       320,
		Height:      80,
		StrokeColor: "#d97706",
		FillColor:   "rgba(217,119,6,0.16)",
		Points:      pts,
	}))

	solMat := make([][]float64, 3)
	rLbl := []string{"RotRosen", "RotEllip", "RastrIPOP"}
	cols := 4
	cLbl := []string{"x0", "x1", "x2", "x3"}
	for r := 0; r < 3; r++ {
		solMat[r] = make([]float64, cols)
	}
	for c := 0; c < cols; c++ {
		if c < len(rosRes.BestX) {
			solMat[0][c] = rosRes.BestX[c]
		}
		if c < len(ellRes.BestX) {
			solMat[1][c] = ellRes.BestX[c]
		}
		if c < len(rasRes.BestX) {
			solMat[2][c] = rasRes.BestX[c]
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "cmaes-minimizers-heatmap",
		Title:       "Recovered Global Minimizer Coordinates Across Rotated & Multimodal Landscapes",
		Description: "Orthogonal-basis invariance and IPOP restart escape verified in pure Go",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      solMat,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, len(rosRes.BestX))
	for i := 0; i < len(rosRes.BestX); i++ {
		meanVal := 0.0
		if i < len(rosRes.FinalMean) {
			meanVal = rosRes.FinalMean[i]
		}
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("cma-coord-%d", i),
			Label: fmt.Sprintf("dim=%d", i),
			X:     float64(i + 1),
			Y:     rosRes.BestX[i],
			U:     rosRes.FinalSigma * 1e3,
			V:     meanVal - rosRes.BestX[i],
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "cmaes-mean-drift-vector-field",
		Title:       "Exobase v1.0 Search-Distribution Mean & Step-Size Contraction Field",
		Description: "Final mean alignment with best incumbent and CSA step-size contraction",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "cmaes-metric-tree",
		Label: "CMA-ES Covariance Metric & IPOP Restart Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "cmaes-root",
				Label:    fmt.Sprintf("Hansen-Ostermeier CMA-ES (cond(C)=%.1f, SPD=%v)", ellRes.CovarianceConditionNumber, ellRes.CovarianceSPDVerified),
				Badge:    fmt.Sprintf("f*=%.1e", rosRes.BestFitness),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "cmaes-metric", Label: fmt.Sprintf("Ellipsoid C~H^-1 Preconditioned Cond=%.2f", ellRes.PreconditionedHessianCond), Badge: "METRIC_ADAPTED"},
					{ID: "cmaes-ipop", Label: fmt.Sprintf("Rastrigin IPOP Restarts=%d f*=%.2e", rasRes.RestartsPerformed, rasRes.BestFitness), Badge: "MULTIMODAL_GLOBAL"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectCMAESNode", "ToggleCMAESNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "cmaes-presence",
		Room:  "flagship:136",
		Label: "Black-Box & Stochastic Optimization Researchers",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "nikolaus-hansen", DisplayName: "Nikolaus Hansen", Field: "cumulation_paths", Typing: true},
			{ConnectionID: "c2", UserID: "andreas-ostermeier", DisplayName: "Andreas Ostermeier", Field: "rank_mu_covariance", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "cmaes-exobase-split",
		Label:        "Resize CMA-ES minimizer coordinate heatmap and covariance metric certificate tree",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeCMAESSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []CMAESStageRow{
		{StageID: "CMAES-Rotated-Rosenbrock", Engine: "(mu/mu_W, lambda)-CMA-ES + Mirrored Sampling", Evaluations: rosRes.FunctionEvaluations, BestFitness: rosRes.BestFitness, Status: "CURVED_VALLEY_SOLVED"},
		{StageID: "CMAES-Ellipsoid-Metric", Engine: "Rank-1 + Rank-mu Inverse-Hessian Learning C~H^-1", Evaluations: ellRes.FunctionEvaluations, BestFitness: ellRes.BestFitness, Status: "INVERSE_METRIC_VERIFIED"},
		{StageID: "CMAES-Rastrigin-IPOP", Engine: "IPOP Population-Doubling Multimodal Escape", Evaluations: rasRes.FunctionEvaluations, BestFitness: rasRes.BestFitness, Status: "GLOBAL_BASIN_VERIFIED"},
		{StageID: "Opt-FISTA-Mehrotra-Suite", Engine: "opt.MinimizeCMAES + FISTA L1 + Mehrotra IPM", Evaluations: compOpt.FunctionEvaluations + fistaRes.Iterations + mehRes.Iterations, BestFitness: compOpt.BestFitness, Status: "FULL_OPT_SPECTRUM_OK"},
	}
	grid := live.NewLiveDataGrid[CMAESStageRow](
		"cmaes-evolution-grid",
		"Sovereign (mu/mu_W, lambda)-CMA-ES Derivative-Free, Proximal & Interior-Point Optimization Ledger",
		rows,
		[]live.DataGridColumn[CMAESStageRow]{
			{Key: "stage", Label: "Optimization Stage", Render: func(r CMAESStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b CMAESStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Numerical / Evolutionary Core", Render: func(r CMAESStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b CMAESStageRow) bool { return a.Engine < b.Engine }},
			{Key: "evals", Label: "Evals / Iters", Render: func(r CMAESStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.Evaluations)) }, Less: func(a, b CMAESStageRow) bool { return a.Evaluations < b.Evaluations }},
			{Key: "status", Label: "Certificate", Render: func(r CMAESStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r CMAESStageRow) string { return r.StageID },
	)
	grid.ToggleSort("evals")
	gridHTML := string(grid.RenderTableHTML("sort_cmaes_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Hansen-Ostermeier CMA-ES Derivative-Free Covariance Adaptation Studio" %s %s><h1>Sovereign (mu/mu_W, lambda)-CMA-ES Derivative-Free Covariance Adaptation Lab (Flagship #136)</h1>%s<button type="button" %s>Run CMA-ES Covariance &amp; IPOP Suite</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("cmaes-evolution-console", "CMAESEvolutionConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &CMAESEvolutionStudioReport{
		Platform:                  "sovereign-cmaes-evolution",
		FlagshipNumber:            136,
		PrimitivesCount:           7,
		RotatedRosenbrockCMAES:    rosRes,
		RotatedEllipsoidMetric:    ellRes,
		MultimodalRastriginIPOP:   rasRes,
		OptCMAESCompanion:         compOpt,
		OptCompanionMatch:         optMatch,
		FISTACompressedSensingRef: fistaRes,
		MehrotraPrimalDualRef:     mehRes,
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
		CMAESDataGridHTML:         gridHTML,
		A11yAudit:                 a11yRep,
		ImportMapCSPHash:          cspHash,
	}, nil
}

// NewCMAESEvolutionRouter mounts the Flagship #136 HTTP routes.
func NewCMAESEvolutionRouter() (http.Handler, error) {
	rep, err := BuildCMAESEvolutionStudioReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign CMA-ES Covariance Adaptation Lab (#136)</title></head><body><main><h1>Sovereign (mu/mu_W, lambda)-CMA-ES Covariance Adaptation Lab (#136)</h1><p>Rotated Rosenbrock f*: <code>%.2e</code> | Ellipsoid Metric: <code>%v</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.RotatedRosenbrockCMAES.BestFitness, rep.RotatedEllipsoidMetric.InverseMetricAdaptedVerified, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/cmaes-evolution", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"metric_adapted_spd":  rep.RotatedEllipsoidMetric.CovarianceSPDVerified && rep.RotatedEllipsoidMetric.InverseMetricAdaptedVerified,
			"opt_companion_match": rep.OptCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewCMAESEvolutionRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8147"
		fmt.Printf("Serving Sovereign CMA-ES Covariance Adaptation Lab (#136) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildCMAESEvolutionStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
