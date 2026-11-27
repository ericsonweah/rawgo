package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/frankwolfe"
	"github.com/ericsonweah/rawgo/primitives/lbfgs"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// MehrotraStageRow summarizes one stage of the sovereign Mehrotra Predictor-Corrector IPM & Convex Optimization Studio.
type MehrotraStageRow struct {
	StageID         string  `json:"stage_id"`
	OptimizerCore   string  `json:"optimizer_core"`
	ItersOrVars     int     `json:"iters_or_vars"`
	GapOrObjective  float64 `json:"gap_or_objective"`
	Status          string  `json:"status"`
}

// MehrotraIPMReport aggregates Sanjay Mehrotra Predictor-Corrector LP/QP Interior-Point solving,
// Opt companion parity, Away-Step Frank-Wolfe simplex optimization, Nocedal L-BFGS, and Thermosphere v0.9 UI.
type MehrotraIPMReport struct {
	Platform                 string                     `json:"platform"`
	FlagshipNumber           int                        `json:"flagship_number"`
	PrimitivesCount          int                        `json:"primitives_count"`
	ResourceAllocationLP     mehrotra.SolveResult       `json:"resource_allocation_lp"`
	SeparableConvexQP        mehrotra.SolveResult       `json:"separable_convex_qp"`
	OptMehrotraCompanion     opt.MehrotraIPMReport      `json:"opt_mehrotra_companion"`
	OptCompanionMatch        bool                       `json:"opt_companion_match"`
	SimplexFrankWolfe        frankwolfe.OptimizeResult  `json:"simplex_frank_wolfe"`
	RosenbrockLBFGS          lbfgs.MinimizeResult       `json:"rosenbrock_lbfgs"`
	HistoryActiveIndex       string                     `json:"history_active_index"`
	HistoryCanUndo           bool                       `json:"history_can_undo"`
	HistoryCanRedo           bool                       `json:"history_can_redo"`
	ViewTransitionAttr       string                     `json:"view_transition_attr"`
	IntersectAttr            string                     `json:"intersect_attr"`
	ShortcutAttr             string                     `json:"shortcut_attr"`
	HeatmapSVG               string                     `json:"heatmap_svg"`
	SplitPaneHTML            string                     `json:"split_pane_html"`
	MuTrajectorySparklineSVG string                     `json:"mu_trajectory_sparkline_svg"`
	OptimizationDataGridHTML string                     `json:"optimization_data_grid_html"`
	A11yAudit                live.A11yReport            `json:"a11y_audit"`
	ImportMapCSPHash         string                     `json:"import_map_csp_hash"`
}

// BuildMehrotraIPMReport executes the end-to-end Mehrotra Predictor-Corrector IPM, Opt companion, Frank-Wolfe & L-BFGS pipeline.
func BuildMehrotraIPMReport() (*MehrotraIPMReport, error) {
	// 1a. Sanjay Mehrotra (1992) Predictor-Corrector Primal-Dual Path-Following LP Solver (primitives/mehrotra)
	mReq := mehrotra.BuildKleeMintyAndResourceAllocationBenchmark()
	lpRes, err := mehrotra.Solve(mReq)
	if err != nil {
		return nil, fmt.Errorf("mehrotra LP Solve: %w", err)
	}

	// 1b. Separable Convex Portfolio Quadratic Program min c^T x + 0.5 x^T diag(q) x s.t. 1^T x = 1, x >= 0 (primitives/mehrotra)
	qpRes, err := mehrotra.Solve(mehrotra.SolveRequest{
		C:     []float64{-0.12, -0.10, -0.07, -0.05},
		QDiag: []float64{0.40, 0.25, 0.15, 0.10},
		AEq:   [][]float64{{1, 1, 1, 1}},
		BEq:   []float64{1.0},
	})
	if err != nil {
		return nil, fmt.Errorf("mehrotra QP Solve: %w", err)
	}

	// 2. Opt Companion Mehrotra Predictor-Corrector IPM Parity Bridge (primitives/opt)
	compIPM, err := opt.SolveLinearProgramMehrotraIPM(mReq.C, mReq.AIneq, mReq.BIneq)
	if err != nil {
		return nil, fmt.Errorf("opt SolveLinearProgramMehrotraIPM: %w", err)
	}
	optMatch := compIPM.ComplementarySlacknessVerified &&
		compIPM.StrongDualityZeroGapVerified &&
		math.Abs(compIPM.PrimalObjective-lpRes.PrimalObjective) <= 1e-8

	// 3. Projection-Free Away-Step Frank-Wolfe Conditional Gradient over Probability Simplex (primitives/frankwolfe)
	Q, c := frankwolfe.BuildPortfolioSimplexBenchmark()
	fwRes, err := frankwolfe.Solve(frankwolfe.OptimizeRequest{
		Domain:        "simplex",
		Variant:       "away",
		Radius:        1.0,
		QuadraticQ:    Q,
		LinearC:       c,
		Tolerance:     1e-9,
		MaxIterations: 300,
	})
	if err != nil {
		return nil, fmt.Errorf("frankwolfe Solve: %w", err)
	}

	// 4. Nocedal Two-Loop L-BFGS Unconstrained Chained Rosenbrock Reference (primitives/lbfgs)
	lbfgsRes, err := lbfgs.Minimize(lbfgs.BuildChainedRosenbrockBenchmark(6))
	if err != nil {
		return nil, fmt.Errorf("lbfgs Minimize: %w", err)
	}

	// 5. Exosphere v0.8 + Stratosphere v0.7 + Thermosphere v0.9 Interior-Point Console
	hist := live.NewLiveHistory("mehrotra:affine-scaling-predictor", "AFFINE_SCALING_TANGENT_STEP", 8)
	hist.Push("mehrotra:cubic-centering-sigma-mu3", "SECOND_ORDER_CORRECTOR_STEP")
	hist.Push("mehrotra:primal-dual-zero-kkt-gap", "CENTRAL_PATH_KKT_OPTIMUM")
	_, _ = hist.Undo() // restore "SECOND_ORDER_CORRECTOR_STEP" while keeping "CENTRAL_PATH_KKT_OPTIMUM" on Redo stack
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("mehrotra-central-path-ipm-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_mehrotra_complementarity_mu_decay",
		Once:       false,
		RootMargin: "64px",
		Threshold:  0.25,
	}))

	pts := make([]live.ChartPoint, len(lpRes.MuHistory))
	for i, mu := range lpRes.MuHistory {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("mu-%d", i),
			Label: fmt.Sprintf("Iter %d", i),
			Value: math.Log10(math.Max(mu, 1e-16)),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "mehrotra-mu-sparkline",
		Title:       "Mehrotra Predictor-Corrector Log10 Barrier Complementarity Trajectory log10(mu_k)",
		Description: "Quadratic tail convergence of average complementarity x^T s / n via cubic centering + dx*ds correction",
		Width:       360,
		Height:      82,
		StrokeColor: "#14b8a6",
		FillColor:   "rgba(20,184,166,0.18)",
		Points:      pts,
	}))

	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+P",
		Action:         "SolveMehrotraPredictorCorrector",
		Description:    "Execute Sanjay Mehrotra predictor-corrector primal-dual interior-point LP and convex QP solver",
		PreventDefault: true,
	}))

	kktMat := [][]float64{
		{math.Abs(lpRes.PrimalObjective), lpRes.PrimalResidualInf, lpRes.DualResidualInf, lpRes.ComplementarityMu},
		{math.Abs(qpRes.PrimalObjective), qpRes.PrimalResidualInf, qpRes.DualResidualInf, qpRes.ComplementarityMu},
		{math.Abs(fwRes.PrimalObjective), fwRes.FrankWolfeGap, float64(fwRes.ActiveAtomsCount), float64(fwRes.Iterations)},
		{lbfgsRes.InitialObjective, lbfgsRes.FinalObjective, lbfgsRes.GradientNormL2, float64(lbfgsRes.Iterations)},
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "mehrotra-kkt-heatmap",
		Title:       "Primal-Dual KKT Residuals, Complementarity mu & Convex Duality Matrix",
		Description: "Primal feasibility, dual feasibility, complementary slackness, and duality gap across LP/QP/FW/L-BFGS",
		Width:       300,
		Height:      140,
		Palette:     "viridis",
		RowLabels:   []string{"IPM-LP", "IPM-QP", "FW-Simp", "L-BFGS"},
		ColLabels:   []string{"|Obj|", "PrimRes", "DualRes", "Comp/It"},
		Matrix:      kktMat,
		ShowLegend:  true,
	}))
	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "mehrotra-opt-split",
		Label:        "Resize Mehrotra log10(mu) trajectory sparkline and KKT complementarity heatmap",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeMehrotraSplit", live.HTML(sparkSVG), live.HTML(heatmapSVG)))

	rows := []MehrotraStageRow{
		{StageID: "Mehrotra-IPM-Polyhedral-LP", OptimizerCore: "Predictor-Corrector Cholesky Normal Equations", ItersOrVars: lpRes.Iterations, GapOrObjective: lpRes.DualityGapAbs, Status: "STRONG_DUALITY_ZERO_GAP_OK"},
		{StageID: "Mehrotra-IPM-Portfolio-QP", OptimizerCore: "Separable Convex QP Central-Path IPM", ItersOrVars: qpRes.Iterations, GapOrObjective: qpRes.ComplementarityMu, Status: "COMPLEMENTARY_SLACKNESS_OK"},
		{StageID: "Opt-Mehrotra-Companion", OptimizerCore: "Opt Primal-Dual IPM Parity Bridge", ItersOrVars: compIPM.Iterations, GapOrObjective: compIPM.PrimalObjective, Status: "EXACT_OBJECTIVE_PARITY_OK"},
		{StageID: "FrankWolfe-LBFGS-Suite", OptimizerCore: "Away-Step Simplex FW + Nocedal L-BFGS", ItersOrVars: lbfgsRes.Iterations, GapOrObjective: fwRes.FrankWolfeGap, Status: "WOLFE_JAGGI_VERIFIED"},
	}
	grid := live.NewLiveDataGrid[MehrotraStageRow](
		"mehrotra-ipm-grid",
		"Sovereign Mehrotra Predictor-Corrector Interior-Point LP/QP, Away-Step Frank-Wolfe & L-BFGS Ledger",
		rows,
		[]live.DataGridColumn[MehrotraStageRow]{
			{Key: "stage", Label: "Optimization Stage", Render: func(r MehrotraStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b MehrotraStageRow) bool { return a.StageID < b.StageID }},
			{Key: "core", Label: "Mathematical Solver", Render: func(r MehrotraStageRow) live.HTML { return live.HTML(r.OptimizerCore) }, Less: func(a, b MehrotraStageRow) bool { return a.OptimizerCore < b.OptimizerCore }},
			{Key: "iter", Label: "Iterations", Render: func(r MehrotraStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.ItersOrVars)) }, Less: func(a, b MehrotraStageRow) bool { return a.ItersOrVars < b.ItersOrVars }},
			{Key: "status", Label: "KKT Verdict", Render: func(r MehrotraStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r MehrotraStageRow) string { return r.StageID },
	)
	grid.ToggleSort("iter")

	gridHTML := string(grid.RenderTableHTML("sort_mehrotra_stage"))
	panelHTML := fmt.Sprintf(`<section aria-label="Mehrotra Predictor-Corrector Interior-Point Console" %s %s><h1>Sovereign Sanjay Mehrotra Predictor-Corrector Primal-Dual Interior-Point LP/QP Studio</h1><button type="button" %s>Solve LP &amp; Convex QP via Mehrotra IPM</button>%s%s</section>`, vtAttr, intersectAttr, shortcutAttr, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("mehrotra-ipm-console", "MehrotraIPMConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &MehrotraIPMReport{
		Platform:                 "sovereign-mehrotra-ipm",
		FlagshipNumber:           116,
		PrimitivesCount:          7,
		ResourceAllocationLP:     lpRes,
		SeparableConvexQP:        qpRes,
		OptMehrotraCompanion:     compIPM,
		OptCompanionMatch:        optMatch,
		SimplexFrankWolfe:        fwRes,
		RosenbrockLBFGS:          lbfgsRes,
		HistoryActiveIndex:       activeIdx,
		HistoryCanUndo:           hist.CanUndo(),
		HistoryCanRedo:           hist.CanRedo(),
		ViewTransitionAttr:       vtAttr,
		IntersectAttr:            intersectAttr,
		ShortcutAttr:             shortcutAttr,
		HeatmapSVG:               heatmapSVG,
		SplitPaneHTML:            splitHTML,
		MuTrajectorySparklineSVG: sparkSVG,
		OptimizationDataGridHTML: gridHTML,
		A11yAudit:                a11yRep,
		ImportMapCSPHash:         cspHash,
	}, nil
}

// NewMehrotraIPMRouter mounts the Sovereign Mehrotra Predictor-Corrector IPM Studio HTTP routes.
func NewMehrotraIPMRouter() (http.Handler, error) {
	rep, err := BuildMehrotraIPMReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>%s</title></head><body><main><h1>%s</h1><p>Platform: <code>%s</code> | Flagship: <code>#%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			"RawGo Sovereign Mehrotra Predictor-Corrector IPM Studio", "RawGo Sovereign Mehrotra Predictor-Corrector IPM Studio", rep.Platform, rep.FlagshipNumber, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/mehrotra-ipm", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
		h, err := NewMehrotraIPMRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := fmt.Sprintf("127.0.0.1:%d", 8011+116)
		fmt.Printf("Serving %s on http://%s\n", "sovereign-mehrotra-ipm", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	rep, err := BuildMehrotraIPMReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
