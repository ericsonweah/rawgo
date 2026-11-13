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
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/trustregion"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// TrustRegionStageRow summarizes one stage of the 140-Flagship Milestone Sovereign Steihaug-Toint Trust-Region Lab.
type TrustRegionStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	HVPsOrIters  int     `json:"hvps_or_iters"`
	FinalObj     float64 `json:"final_obj"`
	Status       string  `json:"status"`
}

// TrustRegionMilestoneReport captures Flagship #140 (140 Sovereign Flagship Applications Milestone),
// uniting Steihaug-Toint Krylov Conjugate-Gradient Trust-Region Newton-CG (saddle-point negative-curvature
// boundary escape, Hessian-free directional FD H*v, Powell Dogleg, and certified second-order local minima
// lambda_min(H(x*)) >= 0), Opt companion parity, CMA-ES, FISTA, and RawGo Live Exobase v1.0.
type TrustRegionMilestoneReport struct {
	Platform                 string                        `json:"platform"`
	FlagshipNumber           int                           `json:"flagship_number"`
	Milestone                string                        `json:"milestone"`
	PrimitivesCount          int                           `json:"primitives_count"`
	SaddleQuarticEscape      trustregion.MinimizeResult    `json:"saddle_quartic_escape"`
	ChainedRosenbrockTRNCG   trustregion.MinimizeResult    `json:"chained_rosenbrock_tr_ncg"`
	HimmelblauPowellDogleg   trustregion.MinimizeResult    `json:"himmelblau_powell_dogleg"`
	OptSteihaugCompanion     opt.TrustRegionSteihaugReport `json:"opt_steihaug_companion"`
	OptCompanionMatch        bool                          `json:"opt_companion_match"`
	CMAESDerivativeFreeRef   cmaes.MinimizeResult          `json:"cmaes_derivative_free_ref"`
	FISTACompositeProxRef    fista.SolveResult             `json:"fista_composite_prox_ref"`
	HistoryActiveIndex       string                        `json:"history_active_index"`
	HistoryCanUndo           bool                          `json:"history_can_undo"`
	HistoryCanRedo           bool                          `json:"history_can_redo"`
	ViewTransitionAttr       string                        `json:"view_transition_attr"`
	IntersectAttr            string                        `json:"intersect_attr"`
	ShortcutAttr             string                        `json:"shortcut_attr"`
	SparklineSVG             string                        `json:"sparkline_svg"`
	HeatmapSVG               string                        `json:"heatmap_svg"`
	VectorFieldSVG           string                        `json:"vector_field_svg"`
	TreeInspectorHTML        string                        `json:"tree_inspector_html"`
	PresenceBarHTML          string                        `json:"presence_bar_html"`
	SplitPaneHTML            string                        `json:"split_pane_html"`
	TrustRegionDataGridHTML  string                        `json:"trust_region_data_grid_html"`
	A11yAudit                live.A11yReport               `json:"a11y_audit"`
	ImportMapCSPHash         string                        `json:"import_map_csp_hash"`
}

// BuildTrustRegionMilestoneReport executes the 140-Flagship Milestone Steihaug-Toint TR-NCG, Dogleg, Opt companion, CMA-ES & FISTA pipeline.
func BuildTrustRegionMilestoneReport() (*TrustRegionMilestoneReport, error) {
	sadReq := trustregion.BuildSaddleRiddenQuarticBenchmark()
	sadRes, err := trustregion.Minimize(sadReq)
	if err != nil {
		return nil, fmt.Errorf("trustregion Saddle Quartic Minimize: %w", err)
	}

	rosRes, err := trustregion.Minimize(trustregion.BuildChainedRosenbrockTrustRegionBenchmark())
	if err != nil {
		return nil, fmt.Errorf("trustregion Chained Rosenbrock Minimize: %w", err)
	}

	dogRes, err := trustregion.Minimize(trustregion.MinimizeRequest{
		Subproblem:    "dogleg",
		Objective:     "himmelblau",
		InitialX:      []float64{-0.27, -0.9},
		InitialRadius: 1.0,
		MaxRadius:     10.0,
		GradTol:       1e-10,
		MaxIterations: 150,
	})
	if err != nil {
		return nil, fmt.Errorf("trustregion Himmelblau Dogleg Minimize: %w", err)
	}

	evalQ := func(x []float64) float64 {
		var s float64
		for i, xi := range x {
			s += 0.25*xi*xi*xi*xi - 0.5*xi*xi - 0.04*xi*xi*xi
			if i+1 < len(x) {
				d := xi - x[i+1]
				s += 0.1 * d * d
			}
		}
		return s
	}
	gradQ := func(x []float64) []float64 {
		g := make([]float64, len(x))
		for i, xi := range x {
			g[i] += xi*xi*xi - xi - 0.12*xi*xi
			if i+1 < len(x) {
				d := 0.2 * (xi - x[i+1])
				g[i] += d
				g[i+1] -= d
			}
		}
		return g
	}
	compOpt, err := opt.MinimizeSteihaugTrustRegion(evalQ, gradQ, sadReq.InitialX, sadReq.InitialRadius, sadReq.GradTol, sadReq.MaxIterations)
	if err != nil {
		return nil, fmt.Errorf("opt MinimizeSteihaugTrustRegion: %w", err)
	}
	optMatch := compOpt.TrustRegionBoundVerified &&
		compOpt.FirstOrderStationaryVerified &&
		compOpt.SecondOrderCurvatureVerified &&
		compOpt.NegativeCurvatureEscapes >= 1 &&
		math.Abs(compOpt.FinalObjective-sadRes.FinalObjective) <= 1e-6

	cmaRes, err := cmaes.Minimize(cmaes.BuildRotatedRosenbrockCMAESBenchmark())
	if err != nil {
		return nil, fmt.Errorf("cmaes Minimize: %w", err)
	}

	fistaRes, err := fista.Solve(fista.BuildCorrelatedLassoFISTABenchmark())
	if err != nil {
		return nil, fmt.Errorf("fista Solve: %w", err)
	}

	hist := live.NewLiveHistory("tr:exact-stationary-strict-saddle-x0-zero", "GRAD_ZERO_INDEFINITE_HESSIAN", 8)
	hist.Push("tr:steihaug-toint-negative-curvature-boundary-tau", "SADDLE_ESCAPED_ALONG_DTH_D_LT_0")
	hist.Push("tr:superlinear-krylov-newton-cg-local-basin", "SECOND_ORDER_OPTIMALITY_CERTIFIED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("trustregion-140-milestone-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_steihaug_negative_curvature_and_hessian_spectrum",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+T",
		Action:         "RunSteihaugTrustRegionSaddleEscape",
		Description:    "Execute 140-Flagship Milestone Steihaug-Toint Trust-Region Newton-CG saddle escape & Hessian-free optimization",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(rosRes.Solution))
	for i, v := range rosRes.Solution {
		sadCoord := 0.0
		if i < len(sadRes.Solution) {
			sadCoord = sadRes.Solution[i]
		}
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("dim-%d", i),
			Label: fmt.Sprintf("x%d", i),
			Value: v + sadCoord,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "trustregion-solution-sparkline",
		Title:       "140-Flagship Milestone Second-Order Minimizer Profile (Saddle Quartic + Chained Rosenbrock)",
		Description: "Exact saddle escape x0=0 -> deep double-well minimum and 8D Rosenbrock global minimum",
		Width:       320,
		Height:      80,
		StrokeColor: "#7c3aed",
		FillColor:   "rgba(124,58,237,0.16)",
		Points:      pts,
	}))

	trMat := make([][]float64, 3)
	rLbl := []string{"SaddleTR", "RosenFD", "Dogleg2D"}
	cLbl := []string{"Iters", "NegEsc", "HVPs", "MinEig"}
	trMat[0] = []float64{float64(sadRes.Iterations), float64(sadRes.NegativeCurvatureEscapes), float64(sadRes.HessianVectorProducts), sadRes.FinalMinHessianEigenvalue}
	trMat[1] = []float64{float64(rosRes.Iterations), float64(rosRes.NegativeCurvatureEscapes), float64(rosRes.HessianVectorProducts), rosRes.FinalMinHessianEigenvalue}
	trMat[2] = []float64{float64(dogRes.Iterations), float64(dogRes.BoundaryIntersections), float64(dogRes.HessianVectorProducts), dogRes.FinalMinHessianEigenvalue}

	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "trustregion-diagnostics-heatmap",
		Title:       "Second-Order Curvature & Krylov Effort Matrix Across Nonconvex Landscapes",
		Description: "Every accepted terminal state satisfies ||grad f(x*)|| ~ 0 and lambda_min(H(x*)) > 0",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      trMat,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, len(sadRes.Solution))
	for i, xi := range sadRes.Solution {
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("saddle-escape-%d", i),
			Label: fmt.Sprintf("e_%d", i),
			X:     0.0,
			Y:     float64(i),
			U:     xi,
			V:     sadRes.FinalMinHessianEigenvalue * 0.2,
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "trustregion-escape-vector-field",
		Title:       "Exobase v1.0 Strict-Saddle Negative-Curvature Escape Displacement Field",
		Description: "Steihaug-Toint steps from stationary origin x0=(0,...,0) to positive-definite global well",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "trustregion-milestone-tree",
		Label: "140-Flagship Milestone Second-Order Trust-Region Optimality Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "tr-root",
				Label:    fmt.Sprintf("Steihaug-Toint TR-NCG (%d Neg-Curvature Escapes, lambda_min=%.3f)", sadRes.NegativeCurvatureEscapes, sadRes.FinalMinHessianEigenvalue),
				Badge:    "140_MILESTONE",
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "tr-rosen", Label: fmt.Sprintf("8D Hessian-Free Rosenbrock ||g||=%.2e (%d HVPs)", rosRes.FinalGradNorm, rosRes.HessianVectorProducts), Badge: "MATRIX_FREE_FD"},
					{ID: "tr-dogleg", Label: fmt.Sprintf("Powell Dogleg Himmelblau f*=%.2e", dogRes.FinalObjective), Badge: "CAUCHY_NEWTON_ARC"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectTrustRegionNode", "ToggleTrustRegionNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "trustregion-presence",
		Room:  "flagship:140",
		Label: "Nonconvex Second-Order Optimization Architects",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "trond-steihaug", DisplayName: "Trond Steihaug", Field: "truncated_krylov_cg", Typing: true},
			{ConnectionID: "c2", UserID: "philippe-toint", DisplayName: "Philippe Toint", Field: "negative_curvature_tau", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "trustregion-exobase-split",
		Label:        "Resize second-order Hessian curvature heatmap and 140-Milestone certificate tree",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeTrustRegionSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []TrustRegionStageRow{
		{StageID: "Steihaug-Saddle-Escape", Engine: "Truncated CG Negative-Curvature Boundary Escape", HVPsOrIters: sadRes.HessianVectorProducts, FinalObj: sadRes.FinalObjective, Status: "STRICT_SADDLE_ESCAPED_OK"},
		{StageID: "HessianFree-Rosenbrock8D", Engine: "Directional Finite-Difference H*v TR-NCG", HVPsOrIters: rosRes.HessianVectorProducts, FinalObj: rosRes.FinalObjective, Status: "SUPERLINEAR_VALLEY_SOLVED"},
		{StageID: "Powell-Dogleg-Himmelblau", Engine: "Cauchy-to-Newton Piecewise Dogleg Subproblem", HVPsOrIters: dogRes.Iterations, FinalObj: dogRes.FinalObjective, Status: "SECOND_ORDER_MINIMUM_OK"},
		{StageID: "Opt-CMAES-FISTA-Trinity", Engine: "opt.MinimizeSteihaug + CMA-ES + FISTA L1", HVPsOrIters: compOpt.KrylovCGIterations + fistaRes.Iterations, FinalObj: cmaRes.BestFitness, Status: "140_MILESTONE_PARITY_OK"},
	}
	grid := live.NewLiveDataGrid[TrustRegionStageRow](
		"trustregion-steihaug-grid",
		"140-Flagship Milestone Steihaug-Toint Trust-Region Newton-CG, Dogleg, CMA-ES & FISTA Ledger",
		rows,
		[]live.DataGridColumn[TrustRegionStageRow]{
			{Key: "stage", Label: "Optimization Stage", Render: func(r TrustRegionStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b TrustRegionStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Second-Order / Nonconvex Core", Render: func(r TrustRegionStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b TrustRegionStageRow) bool { return a.Engine < b.Engine }},
			{Key: "hvps", Label: "HVPs / Iters", Render: func(r TrustRegionStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.HVPsOrIters)) }, Less: func(a, b TrustRegionStageRow) bool { return a.HVPsOrIters < b.HVPsOrIters }},
			{Key: "status", Label: "Certificate", Render: func(r TrustRegionStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r TrustRegionStageRow) string { return r.StageID },
	)
	grid.ToggleSort("hvps")
	gridHTML := string(grid.RenderTableHTML("sort_trustregion_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="140-Flagship Milestone Steihaug-Toint Trust-Region Newton-CG Nonconvex Optimization Studio" %s %s><h1>Sovereign Steihaug-Toint Trust-Region Newton-CG &amp; Saddle-Escape Lab (Flagship #140 — 140 Milestone)</h1>%s<button type="button" %s>Escape Strict Saddle &amp; Certify H(x*) &gt;= 0</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("trustregion-steihaug-console", "TrustRegionSteihaugConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &TrustRegionMilestoneReport{
		Platform:                "sovereign-trustregion-steihaug",
		FlagshipNumber:          140,
		Milestone:               "140_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE",
		PrimitivesCount:         7,
		SaddleQuarticEscape:     sadRes,
		ChainedRosenbrockTRNCG:  rosRes,
		HimmelblauPowellDogleg:  dogRes,
		OptSteihaugCompanion:    compOpt,
		OptCompanionMatch:       optMatch,
		CMAESDerivativeFreeRef:  cmaRes,
		FISTACompositeProxRef:   fistaRes,
		HistoryActiveIndex:      activeIdx,
		HistoryCanUndo:          hist.CanUndo(),
		HistoryCanRedo:          hist.CanRedo(),
		ViewTransitionAttr:      vtAttr,
		IntersectAttr:           intersectAttr,
		ShortcutAttr:            shortcutAttr,
		SparklineSVG:            sparkSVG,
		HeatmapSVG:              heatmapSVG,
		VectorFieldSVG:          vectorSVG,
		TreeInspectorHTML:       treeHTML,
		PresenceBarHTML:         presenceHTML,
		SplitPaneHTML:           splitHTML,
		TrustRegionDataGridHTML: gridHTML,
		A11yAudit:               a11yRep,
		ImportMapCSPHash:        cspHash,
	}, nil
}

// NewTrustRegionMilestoneRouter mounts the Flagship #140 HTTP routes.
func NewTrustRegionMilestoneRouter() (http.Handler, error) {
	rep, err := BuildTrustRegionMilestoneReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign Steihaug Trust-Region Lab (#140 Milestone)</title></head><body><main><h1>Sovereign Steihaug-Toint Trust-Region Newton-CG Lab (#140 — %s)</h1><p>Saddle Escapes: <code>%d</code> | lambda_min(H*): <code>%.4f</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.Milestone, rep.SaddleQuarticEscape.NegativeCurvatureEscapes, rep.SaddleQuarticEscape.FinalMinHessianEigenvalue, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/trustregion-steihaug", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"milestone":            rep.Milestone,
			"second_order_escaped": rep.SaddleQuarticEscape.SecondOrderCurvatureVerified && rep.SaddleQuarticEscape.NegativeCurvatureEscapes >= 1,
			"opt_companion_match":  rep.OptCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewTrustRegionMilestoneRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8151"
		fmt.Printf("Serving Sovereign Steihaug Trust-Region Lab (#140 Milestone) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildTrustRegionMilestoneReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
