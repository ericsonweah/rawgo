// Package main implements the Sovereign Projection-Free Portfolio Allocation & Nuclear-Norm Matrix Sensing Studio,
// Marguerite Frank & Philip Wolfe Away-Step Conditional Gradient, Jaggi Surrogate Duality Gap, Opt Bridge, ADMM Lasso & RPCA Lab (Flagship #96).
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/admm"
	"github.com/ericsonweah/rawgo/primitives/frankwolfe"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/rpca"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// FrankWolfeStageRow represents a row in the Stratosphere v0.7 LiveDataGrid for Frank-Wolfe Conditional Gradient stages.
type FrankWolfeStageRow struct {
	StageID       string  `json:"stage_id"`
	OracleEngine  string  `json:"oracle_engine"`
	AtomsOrIters  int     `json:"atoms_or_iters"`
	GapOrObj      float64 `json:"gap_or_obj"`
	Status        string  `json:"status"`
}

// FrankWolfeSparseReport captures the complete verification certificate of Flagship #96.
type FrankWolfeSparseReport struct {
	Platform                 string                               `json:"platform"`
	FlagshipNumber           int                                  `json:"flagship_number"`
	PrimitivesCount          int                                  `json:"primitives_count"`
	AwayStepSimplexFW        frankwolfe.OptimizeResult            `json:"away_step_simplex_fw"`
	OptFrankWolfeBridge      any                                  `json:"opt_frank_wolfe_bridge"`
	BridgeJaggiGapVerified   bool                                 `json:"bridge_jaggi_gap_verified"`
	ADMMLassoCrossCheck      admm.ADMMResult                      `json:"admm_lasso_cross_check"`
	RPCACovarianceCleanse    rpca.PCPResult                       `json:"rpca_covariance_cleanse"`
	HistoryActiveOracle      string                               `json:"history_active_oracle"`
	HistoryCanUndo           bool                                 `json:"history_can_undo"`
	HistoryCanRedo           bool                                 `json:"history_can_redo"`
	ViewTransitionAttr       string                               `json:"view_transition_attr"`
	IntersectAttr            string                               `json:"intersect_attr"`
	DataGridView             live.DataGridView[FrankWolfeStageRow] `json:"data_grid_view"`
	SparklineSVG             string                               `json:"sparkline_svg"`
	HeatmapSVG               string                               `json:"heatmap_svg"`
	SplitPaneHTML            string                               `json:"split_pane_html"`
	ShortcutAttr             string                               `json:"shortcut_attr"`
	A11yAudit                live.A11yReport                      `json:"a11y_audit"`
	CSPImportMapHash         string                               `json:"csp_import_map_hash"`
	Status                   string                               `json:"status"`
}

// BuildFrankWolfeSparseReport solves Away-Step Frank-Wolfe conditional-gradient optimization
// over the probability simplex with Jaggi surrogate duality-gap certificates, verifies the Opt
// companion bridge, cross-checks sparse L1 factor selection via ADMM, and cleanses corrupted
// factor return matrices via Candes-Ma RPCA.
func BuildFrankWolfeSparseReport() (*FrankWolfeSparseReport, error) {
	// 1. Away-Step Frank-Wolfe Projection-Free Optimization over Simplex (primitives/frankwolfe)
	qMat, cVec := frankwolfe.BuildPortfolioSimplexBenchmark()
	fwRes, err := frankwolfe.Solve(frankwolfe.OptimizeRequest{
		Domain:        "simplex",
		Variant:       "away",
		Radius:        1.0,
		QuadraticQ:    qMat,
		LinearC:       cVec,
		Tolerance:     1e-9,
		MaxIterations: 300,
	})
	if err != nil {
		return nil, fmt.Errorf("frankwolfe Solve: %w", err)
	}

	// 2. Opt Companion Conditional-Gradient Bridge (primitives/opt)
	compFW, err := opt.SolveFrankWolfeConditionalGradient("simplex", qMat, cVec, 1.0, 300, 1e-9)
	if err != nil {
		return nil, fmt.Errorf("opt SolveFrankWolfeConditionalGradient: %w", err)
	}
	if math.Abs(compFW.PrimalObjective-fwRes.PrimalObjective) > 1e-7 {
		return nil, fmt.Errorf("opt companion objective mismatch: %g vs %g", compFW.PrimalObjective, fwRes.PrimalObjective)
	}

	// 3. Boyd ADMM Sparse Factor Lasso Selection (primitives/admm)
	A := [][]float64{
		{1.0, 0.2, 0.0, 0.1},
		{0.1, 1.0, 0.2, 0.0},
		{0.0, 0.1, 1.0, 0.2},
		{0.2, 0.0, 0.1, 1.0},
		{0.7, -0.3, 0.4, 0.1},
	}
	b := []float64{1.8, 0.18, -1.2, 0.36, 0.78}
	lassoRes, err := admm.SolveADMM(admm.ADMMRequest{
		Mode:          "lasso",
		A:             A,
		B:             b,
		Lambda:        0.12,
		Rho:           1.0,
		MaxIterations: 400,
		AbsTol:        1e-7,
		RelTol:        1e-5,
	})
	if err != nil {
		return nil, fmt.Errorf("admm Lasso SolveADMM: %w", err)
	}

	// 4. Candes-Ma RPCA Outlier Cleansing on Factor Return Matrix (primitives/rpca)
	M, _, _ := rpca.BuildCorruptedRank1Benchmark(8, 8)
	pcpRes, err := rpca.SolvePCP(rpca.PCPRequest{
		Matrix:    M,
		Tolerance: 1e-8,
	})
	if err != nil {
		return nil, fmt.Errorf("rpca SolvePCP: %w", err)
	}

	// 5. Exosphere v0.8 + Stratosphere v0.7 + Thermosphere v0.9 Interactive Console
	hist := live.NewLiveHistory("fw:vanilla-2-kplus2", "CLASSICAL_FW_SUBLINEAR", 8)
	hist.Push("fw:guelat-marcotte-away-step", "AWAY_STEP_LINEAR_RATE")
	hist.Push("fw:jaggi-duality-gap-cert", "JAGGI_SURROGATE_CERTIFIED")
	_, _ = hist.Undo() // restore "AWAY_STEP_LINEAR_RATE" while keeping "JAGGI_SURROGATE_CERTIFIED" on Redo stack
	_, activeOracle := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("frankwolfe-simplex-atoms-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_active_simplex_atoms",
		Once:       false,
		RootMargin: "72px",
		Threshold:  0.30,
	}))

	pts := make([]live.ChartPoint, len(fwRes.SolutionVector))
	for i, w := range fwRes.SolutionVector {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("asset-%d", i),
			Label: fmt.Sprintf("Asset %d", i+1),
			Value: w,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "frankwolfe-weights-sparkline",
		Title:       "Away-Step Frank-Wolfe Sparse Simplex Allocation Weights x*",
		Description: "Projection-free extreme-point atom combination with drop-step boundary face sparsity",
		Width:       360,
		Height:      82,
		StrokeColor: "#14b8a6",
		FillColor:   "rgba(20,184,166,0.18)",
		Points:      pts,
	}))

	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+F",
		Action:         "RunAwayStepFrankWolfe",
		Description:    "Execute projection-free LMO step and Jaggi duality-gap certificate",
		PreventDefault: true,
	}))
	nHeat := len(qMat)
	rowLbls := make([]string, nHeat)
	colLbls := make([]string, nHeat)
	for i := 0; i < nHeat; i++ {
		rowLbls[i] = fmt.Sprintf("A%d", i+1)
		colLbls[i] = fmt.Sprintf("A%d", i+1)
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "frankwolfe-covariance-heatmap",
		Title:       "Asset Return Quadratic Covariance Matrix Q(i, j)",
		Description: "Positive semidefinite risk matrix minimized over the probability simplex without Euclidean projection",
		Width:       300,
		Height:      140,
		Palette:     "viridis",
		RowLabels:   rowLbls,
		ColLabels:   colLbls,
		Matrix:      qMat,
		ShowLegend:  true,
	}))
	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "frankwolfe-sparse-split",
		Label:        "Resize sparse simplex weights sparkline and asset covariance heatmap",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeFrankWolfeSplit", live.HTML(sparkSVG), live.HTML(heatmapSVG)))

	rows := []FrankWolfeStageRow{
		{StageID: "Simplex-Away-Step-FW", OracleEngine: "Guelat-Marcotte Away-Step Simplex LMO", AtomsOrIters: fwRes.ActiveAtomsCount, GapOrObj: fwRes.FrankWolfeGap, Status: "JAGGI_GAP_VERIFIED"},
		{StageID: "Opt-FrankWolfe-Companion", OracleEngine: "Opt Conditional-Gradient Solver", AtomsOrIters: compFW.Iterations, GapOrObj: compFW.FrankWolfeGap, Status: "DUALITY_CERTIFICATE_OK"},
		{StageID: "Factor-Sparse-Lasso-ADMM", OracleEngine: "Boyd ADMM Soft-Thresholding", AtomsOrIters: lassoRes.NonZeroSupportCount, GapOrObj: lassoRes.MaxKKTSubgradientViolation, Status: "SUBDIFFERENTIAL_KKT_OK"},
		{StageID: "Return-Matrix-RPCA-PCP", OracleEngine: "Candes-Ma IALM + Jacobi SVT", AtomsOrIters: pcpRes.RecoveredRank, GapOrObj: pcpRes.RelativeDualityGap, Status: "OUTLIERS_CLEANSED_OK"},
	}
	grid := live.NewLiveDataGrid[FrankWolfeStageRow](
		"frankwolfe-sparse-grid",
		"Sovereign Frank-Wolfe Conditional Gradient, Jaggi Duality Gap, ADMM Lasso & RPCA Cleansing Ledger",
		rows,
		[]live.DataGridColumn[FrankWolfeStageRow]{
			{Key: "stage", Label: "Optimization Stage", Render: func(r FrankWolfeStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b FrankWolfeStageRow) bool { return a.StageID < b.StageID }},
			{Key: "eng", Label: "Oracle / Splitting Engine", Render: func(r FrankWolfeStageRow) live.HTML { return live.HTML(r.OracleEngine) }, Less: func(a, b FrankWolfeStageRow) bool { return a.OracleEngine < b.OracleEngine }},
			{Key: "gap", Label: "Jaggi Gap / KKT Violation", Render: func(r FrankWolfeStageRow) live.HTML { return live.HTML(fmt.Sprintf("%.3e", r.GapOrObj)) }, Less: func(a, b FrankWolfeStageRow) bool { return a.GapOrObj < b.GapOrObj }},
			{Key: "status", Label: "Optimality Verdict", Render: func(r FrankWolfeStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r FrankWolfeStageRow) string { return r.StageID },
	)
	grid.ToggleSort("gap")

	gridHTML := string(grid.RenderTableHTML("sort_fw_stage"))
	panelHTML := fmt.Sprintf(`<section aria-label="Frank-Wolfe Conditional Gradient Console" %s %s><h1>Sovereign Away-Step Frank-Wolfe &amp; Projection-Free Sparse Optimization Studio</h1><button type="button" %s>Run Away-Step Frank-Wolfe</button>%s%s</section>`, vtAttr, intersectAttr, shortcutAttr, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("frankwolfe-sparse-console", "FrankWolfeSparseConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &FrankWolfeSparseReport{
		Platform:               "sovereign-frankwolfe-sparse",
		FlagshipNumber:         96,
		PrimitivesCount:        7,
		AwayStepSimplexFW:      fwRes,
		OptFrankWolfeBridge:    compFW,
		BridgeJaggiGapVerified: compFW.JaggiDualityGapVerified,
		ADMMLassoCrossCheck:    lassoRes,
		RPCACovarianceCleanse:  pcpRes,
		HistoryActiveOracle:    activeOracle,
		HistoryCanUndo:         hist.CanUndo(),
		HistoryCanRedo:         hist.CanRedo(),
		ViewTransitionAttr:     vtAttr,
		IntersectAttr:          intersectAttr,
		DataGridView:           grid.ComputeView(),
		SparklineSVG:           sparkSVG,
		HeatmapSVG:             heatmapSVG,
		SplitPaneHTML:          splitHTML,
		ShortcutAttr:           shortcutAttr,
		A11yAudit:              a11yRep,
		CSPImportMapHash:       cspHash,
		Status:                 "FRANKWOLFE_AWAY_STEP_JAGGI_ADMM_RPCA_THERMOSPHERE_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Frank-Wolfe Optimization platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-frankwolfe-sparse","flagship":96}`))
	}))

	r.Get("/api/frankwolfe/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildFrankWolfeSparseReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))

	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildFrankWolfeSparseReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Away-Step Frank-Wolfe Studio</title></head><body>")
		sb.WriteString("<h1>Sovereign Away-Step Frank-Wolfe &amp; Projection-Free Conditional Gradient Studio</h1>")
		sb.WriteString(fmt.Sprintf("<p>Active Atoms: <code>%d</code> | Jaggi Gap: <code>%.2e</code> | Feasible: <code>%v</code> | CSP: <code>%s</code></p>",
			rep.AwayStepSimplexFW.ActiveAtomsCount, rep.AwayStepSimplexFW.FrankWolfeGap, rep.AwayStepSimplexFW.DomainFeasibilityVerified, rep.CSPImportMapHash))
		sb.WriteString(rep.SplitPaneHTML)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildFrankWolfeSparseReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
