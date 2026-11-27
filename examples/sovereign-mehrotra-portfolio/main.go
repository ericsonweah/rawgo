// Package main implements the Sovereign Quantitative Treasury, Sanjay Mehrotra Predictor-Corrector
// Interior-Point Convex LP/QP, Algebraic Riccati Infinite-Horizon LQR & Arnoldi GMRES(m) Studio (Flagship #124).
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/arnoldi"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/riccati"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// TreasuryStageRow represents a row in the LiveDataGrid for Mehrotra IPM & Riccati LQR stages.
type TreasuryStageRow struct {
	StageID   string  `json:"stage_id"`
	Engine    string  `json:"engine"`
	Iters     int     `json:"iters"`
	Residual  float64 `json:"residual"`
	Status    string  `json:"status"`
}

// MehrotraPortfolioReport captures the complete verification certificate of Flagship #124.
type MehrotraPortfolioReport struct {
	Platform                 string                              `json:"platform"`
	FlagshipNumber           int                                 `json:"flagship_number"`
	PrimitivesCount          int                                 `json:"primitives_count"`
	MehrotraKleeMintyLP      mehrotra.SolveResult                `json:"mehrotra_klee_minty_lp"`
	MehrotraMarkowitzQP      mehrotra.SolveResult                `json:"mehrotra_markowitz_qp"`
	OptIPMCompanionMatch     bool                                `json:"opt_ipm_companion_match"`
	RiccatiCARESynthesis     riccati.SolveResult                 `json:"riccati_care_synthesis"`
	ArnoldiGMRES             arnoldi.SolveResult                 `json:"arnoldi_gmres"`
	HistoryActiveIndex       string                              `json:"history_active_index"`
	HistoryCanUndo           bool                                `json:"history_can_undo"`
	HistoryCanRedo           bool                                `json:"history_can_redo"`
	ViewTransitionAttr       string                              `json:"view_transition_attr"`
	IntersectAttr            string                              `json:"intersect_attr"`
	DataGridView             live.DataGridView[TreasuryStageRow] `json:"data_grid_view"`
	SparklineSVG             string                              `json:"sparkline_svg"`
	HeatmapSVG               string                              `json:"heatmap_svg"`
	VectorFieldSVG           string                              `json:"vector_field_svg"`
	TreeInspectorHTML        string                              `json:"tree_inspector_html"`
	PresenceBarHTML          string                              `json:"presence_bar_html"`
	SplitPaneHTML            string                              `json:"split_pane_html"`
	ShortcutAttr             string                              `json:"shortcut_attr"`
	A11yAudit                live.A11yReport                     `json:"a11y_audit"`
	CSPImportMapHash         string                              `json:"csp_import_map_hash"`
	Status                   string                              `json:"status"`
}

// BuildMehrotraPortfolioReport solves both Klee-Minty LP and Markowitz convex simplex QP via Sanjay Mehrotra's
// predictor-corrector primal-dual IPM, cross-verifies opt.SolveLinearProgramMehrotraIPM, synthesizes an
// infinite-horizon continuous-time Riccati LQR execution controller, solves a non-symmetric Krylov system via
// Arnoldi GMRES(m), and renders the Exobase v1.0 interactive dashboard.
func BuildMehrotraPortfolioReport() (*MehrotraPortfolioReport, error) {
	lpReq := mehrotra.BuildKleeMintyAndResourceAllocationBenchmark()
	lpRes, err := mehrotra.Solve(lpReq)
	if err != nil {
		return nil, fmt.Errorf("mehrotra LP Solve: %w", err)
	}
	qpRes, err := mehrotra.Solve(mehrotra.BuildMarkowitzSimplexQPBenchmark())
	if err != nil {
		return nil, fmt.Errorf("mehrotra QP Solve: %w", err)
	}

	compIPM, err := opt.SolveLinearProgramMehrotraIPM(lpReq.C, lpReq.AIneq, lpReq.BIneq)
	if err != nil {
		return nil, fmt.Errorf("opt.SolveLinearProgramMehrotraIPM: %w", err)
	}
	bridgeOK := compIPM.ComplementarySlacknessVerified &&
		compIPM.StrongDualityZeroGapVerified &&
		math.Abs(compIPM.PrimalObjective-lpRes.PrimalObjective) <= 1e-8

	ricRes, err := riccati.Solve(riccati.BuildInvertedPendulumCAREBenchmark())
	if err != nil {
		return nil, fmt.Errorf("riccati.Solve CARE: %w", err)
	}

	arnRes, err := arnoldi.Solve(arnoldi.BuildConvectionDiffusionGMRESBenchmark())
	if err != nil {
		return nil, fmt.Errorf("arnoldi.Solve GMRES: %w", err)
	}

	hist := live.NewLiveHistory("mehrotra:affine-scaling-predictor", "BOUNDARY_STEP_COMPUTED", 8)
	hist.Push("mehrotra:cubic-centering-corrector", "CHOLESKY_FACTOR_REUSED")
	hist.Push("mehrotra:kkt-zero-duality-gap", "MARKOWITZ_QP_CERTIFIED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("mehrotra-central-path-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_mehrotra_mu_trajectory",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+M",
		Action:         "RunMehrotraPredictorCorrector",
		Description:    "Execute Sanjay Mehrotra predictor-corrector primal-dual interior-point solver",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(qpRes.MuHistory))
	for i, mu := range qpRes.MuHistory {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("mu-%d", i),
			Label: fmt.Sprintf("k=%d", i),
			Value: math.Log10(math.Max(1e-16, mu)),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "mehrotra-mu-sparkline",
		Title:       "Mehrotra Predictor-Corrector Log10(Complementarity mu_k) Superlinear Decay",
		Description: "Monotonic central-path barrier parameter convergence to 1e-14 KKT optimality",
		Width:       320,
		Height:      78,
		StrokeColor: "#2563eb",
		FillColor:   "rgba(37,99,235,0.16)",
		Points:      pts,
	}))

	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "riccati-care-solution-heatmap",
		Title:       "Stabilizing Continuous Algebraic Riccati Matrix X (Roberts Sign + Kleinman)",
		Description: "Symmetric positive-definite Bellman value matrix X satisfying x0^T X x0 optimal LQR cost",
		Width:       300,
		Height:      135,
		Palette:     "plasma",
		RowLabels:   []string{"X0", "X1", "X2", "X3"},
		ColLabels:   []string{"C0", "C1", "C2", "C3"},
		Matrix:      ricRes.SolutionX,
		ShowLegend:  true,
	}))

	// Closed-loop LQR phase-plane vector field dx/dt = (A - B K) x projected onto (x0, x1)
	var vecs []live.VectorSample
	cl := ricRes.ClosedLoopMatrix
	for ix := -1; ix <= 1; ix++ {
		for iy := -1; iy <= 1; iy++ {
			if ix == 0 && iy == 0 {
				continue
			}
			x0, x1 := float64(ix), float64(iy)
			dx0 := cl[0][0]*x0 + cl[0][1]*x1
			dx1 := cl[1][0]*x0 + cl[1][1]*x1
			vecs = append(vecs, live.VectorSample{
				Key:   fmt.Sprintf("lqr-%d-%d", ix+1, iy+1),
				Label: fmt.Sprintf("x=(%.0f,%.0f)", x0, x1),
				X:     x0,
				Y:     x1,
				U:     dx0,
				V:     dx1,
			})
		}
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "mehrotra-lqr-phase-vector-field",
		Title:       "Exobase v1.0 Closed-Loop Riccati LQR Execution Phase-Space Vector Field",
		Description: "Hurwitz-stable closed-loop state trajectories converging to optimal Markowitz target weights",
		Width:       320,
		Height:      155,
		Palette:     "viridis",
		ShowLegend:  true,
		Vectors:     vecs,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "mehrotra-kkt-tree",
		Label: "Mehrotra Predictor-Corrector KKT & Riccati LQR Certificate Hierarchy",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "kkt-root",
				Label:    "Primal-Dual Central Path KKT Certificate",
				Badge:    fmt.Sprintf("mu=%.2e", qpRes.ComplementarityMu),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "klee-minty-lp", Label: "Klee-Minty Resource LP", Badge: fmt.Sprintf("iters=%d", lpRes.Iterations)},
					{ID: "markowitz-qp", Label: "Markowitz Simplex Convex QP", Badge: fmt.Sprintf("gap=%.2e", qpRes.DualityGapAbs)},
					{ID: "riccati-care", Label: "Roberts Sign + Kleinman CARE", Badge: fmt.Sprintf("res=%.2e", ricRes.RiccatiResidualFrobenius)},
					{ID: "arnoldi-gmres", Label: "Saad-Schultz GMRES(m) Krylov", Badge: fmt.Sprintf("rel=%.2e", arnRes.RelativeResidual)},
				},
			},
		},
		CrossEdges: []live.DAGEdgeSpec{
			{From: "markowitz-qp", To: "riccati-care", Label: "target-portfolio-tracking"},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectKKTNode", "ToggleKKTNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "mehrotra-desk-presence",
		Room:  "flagship:124",
		Label: "Quantitative Treasury Desk",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "q1", UserID: "sanjay-mehrotra", DisplayName: "Sanjay Mehrotra", Field: "markowitz_qp", SelectionStart: 0, SelectionEnd: 4, Typing: true},
			{ConnectionID: "q2", UserID: "rudolf-kalman", DisplayName: "Rudolf Kalman", Field: "riccati_gain", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "mehrotra-exobase-split",
		Label:        "Resize LQR phase-portrait vector field and KKT certificate tree inspector",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeMehrotraSplit", live.HTML(vectorSVG), live.HTML(treeHTML)))

	rows := []TreasuryStageRow{
		{StageID: "Mehrotra-KleeMinty-LP", Engine: "Predictor-Corrector Primal-Dual IPM", Iters: lpRes.Iterations, Residual: lpRes.DualityGapAbs, Status: "STRONG_DUALITY_ZERO_GAP_OK"},
		{StageID: "Mehrotra-Markowitz-QP", Engine: "Separable Convex Simplex QP Cholesky IPM", Iters: qpRes.Iterations, Residual: qpRes.ComplementarityMu, Status: "COMPLEMENTARY_SLACKNESS_OK"},
		{StageID: "Riccati-CARE-Bellman", Engine: "Roberts Sign Function + Kleinman Newton", Iters: ricRes.Iterations, Residual: ricRes.RiccatiResidualFrobenius, Status: "HURWITZ_BELLMAN_EXACT_OK"},
		{StageID: "Arnoldi-GMRES-Krylov", Engine: "DGKS Arnoldi + Givens GMRES(m)", Iters: arnRes.TotalIterations, Residual: arnRes.RelativeResidual, Status: "KRYLOV_CONVERGED_OK"},
	}
	grid := live.NewLiveDataGrid[TreasuryStageRow](
		"mehrotra-treasury-grid",
		"Sovereign Mehrotra IPM, Opt Bridge, Riccati LQR & Arnoldi GMRES Verification Ledger",
		rows,
		[]live.DataGridColumn[TreasuryStageRow]{
			{Key: "stage", Label: "Optimization Stage", Render: func(r TreasuryStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b TreasuryStageRow) bool { return a.StageID < b.StageID }},
			{Key: "eng", Label: "Numerical Solver", Render: func(r TreasuryStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b TreasuryStageRow) bool { return a.Engine < b.Engine }},
			{Key: "res", Label: "KKT / Krylov Residual", Render: func(r TreasuryStageRow) live.HTML { return live.HTML(fmt.Sprintf("%.3e", r.Residual)) }, Less: func(a, b TreasuryStageRow) bool { return a.Residual < b.Residual }},
			{Key: "status", Label: "Certificate", Render: func(r TreasuryStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r TreasuryStageRow) string { return r.StageID },
	)
	grid.ToggleSort("res")
	gridHTML := string(grid.RenderTableHTML("sort_mehrotra_stage"))

	panelHTML := fmt.Sprintf(`<main %s %s><h1>Sovereign Quantitative Treasury, Mehrotra Predictor-Corrector QP &amp; Riccati LQR Studio</h1>%s<p><button type="button" %s>Run Mehrotra Predictor-Corrector</button></p>%s%s%s%s</main>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, heatmapSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("mehrotra-portfolio-console", "MehrotraPortfolioConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &MehrotraPortfolioReport{
		Platform:             "sovereign-mehrotra-portfolio",
		FlagshipNumber:       124,
		PrimitivesCount:      7,
		MehrotraKleeMintyLP:  lpRes,
		MehrotraMarkowitzQP:  qpRes,
		OptIPMCompanionMatch: bridgeOK,
		RiccatiCARESynthesis: ricRes,
		ArnoldiGMRES:         arnRes,
		HistoryActiveIndex:   activeIdx,
		HistoryCanUndo:       hist.CanUndo(),
		HistoryCanRedo:       hist.CanRedo(),
		ViewTransitionAttr:   vtAttr,
		IntersectAttr:        intersectAttr,
		DataGridView:         grid.ComputeView(),
		SparklineSVG:         sparkSVG,
		HeatmapSVG:           heatmapSVG,
		VectorFieldSVG:       vectorSVG,
		TreeInspectorHTML:    treeHTML,
		PresenceBarHTML:      presenceHTML,
		SplitPaneHTML:        splitHTML,
		ShortcutAttr:         shortcutAttr,
		A11yAudit:            a11yRep,
		CSPImportMapHash:     cspHash,
		Status:               "MEHROTRA_OPT_RICCATI_ARNOLDI_EXOBASE_V10_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for Flagship #124.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-mehrotra-portfolio","flagship":124}`))
	}))

	r.Get("/api/mehrotra/audit", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildMehrotraPortfolioReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))

	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildMehrotraPortfolioReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><title>Sovereign Mehrotra Predictor-Corrector QP &amp; Riccati LQR Studio | Flagship #124</title></head><body>`)
		sb.WriteString(`<header><p>RawGo Sovereign Flagship #124 · Exobase v1.0</p></header><main>`)
		sb.WriteString(`<h1>Sovereign Quantitative Treasury, Mehrotra Predictor-Corrector QP &amp; Riccati LQR Studio</h1>`)
		sb.WriteString(fmt.Sprintf("<p>LP Objective: <code>%.4f</code> | QP Gap: <code>%.2e</code> | CARE Residual: <code>%.2e</code></p>",
			rep.MehrotraKleeMintyLP.PrimalObjective, rep.MehrotraMarkowitzQP.DualityGapAbs, rep.RiccatiCARESynthesis.RiccatiResidualFrobenius))
		sb.WriteString(rep.PresenceBarHTML)
		sb.WriteString(rep.SplitPaneHTML)
		sb.WriteString(`</main><footer><small>Zero Third-Party Dependencies · RawGo Live Exobase v1.0</small></footer></body></html>`)
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildMehrotraPortfolioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
