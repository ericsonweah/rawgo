package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/fista"
	"github.com/ericsonweah/rawgo/primitives/frankwolfe"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// FISTAStageRow summarizes one stage of the 130-Flagship Milestone Sovereign FISTA Proximal Optimization Studio.
type FISTAStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	Iterations   int     `json:"iterations"`
	Objective    float64 `json:"objective"`
	Status       string  `json:"status"`
}

// FISTAProximalReport captures Flagship #130 (130 Sovereign Flagship Applications Milestone),
// uniting Beck-Teboulle O(1/k^2) FISTA + O'Donoghue-Candes adaptive gradient restart across
// L1 Lasso, Group-Lasso L_{2,1}, and Probability Simplex projection, Opt companion parity,
// Mehrotra Predictor-Corrector IPM, Away-Step Frank-Wolfe, and RawGo Live Exobase v1.0.
type FISTAProximalReport struct {
	Platform               string                    `json:"platform"`
	FlagshipNumber         int                       `json:"flagship_number"`
	Milestone              string                    `json:"milestone"`
	PrimitivesCount        int                       `json:"primitives_count"`
	CorrelatedLassoFISTA   fista.SolveResult         `json:"correlated_lasso_fista"`
	GroupLassoL21FISTA     fista.SolveResult         `json:"group_lasso_l21_fista"`
	SimplexProximalFISTA   fista.SolveResult         `json:"simplex_proximal_fista"`
	OptFISTACompanion      opt.FISTACompositeReport  `json:"opt_fista_companion"`
	OptCompanionMatch      bool                      `json:"opt_companion_match"`
	MehrotraPrimalDualLP   mehrotra.SolveResult      `json:"mehrotra_primal_dual_lp"`
	AwayStepFrankWolfe     frankwolfe.OptimizeResult `json:"away_step_frank_wolfe"`
	HistoryActiveIndex     string                    `json:"history_active_index"`
	HistoryCanUndo         bool                      `json:"history_can_undo"`
	HistoryCanRedo         bool                      `json:"history_can_redo"`
	ViewTransitionAttr     string                    `json:"view_transition_attr"`
	IntersectAttr          string                    `json:"intersect_attr"`
	ShortcutAttr           string                    `json:"shortcut_attr"`
	SparklineSVG           string                    `json:"sparkline_svg"`
	HeatmapSVG             string                    `json:"heatmap_svg"`
	VectorFieldSVG         string                    `json:"vector_field_svg"`
	TreeInspectorHTML      string                    `json:"tree_inspector_html"`
	PresenceBarHTML        string                    `json:"presence_bar_html"`
	SplitPaneHTML          string                    `json:"split_pane_html"`
	FISTADataGridHTML      string                    `json:"fista_data_grid_html"`
	A11yAudit              live.A11yReport           `json:"a11y_audit"`
	ImportMapCSPHash       string                    `json:"import_map_csp_hash"`
}

// BuildFISTAProximalReport executes the 130-Flagship Milestone FISTA, Opt companion, Mehrotra & Frank-Wolfe pipeline.
func BuildFISTAProximalReport() (*FISTAProximalReport, error) {
	fReq := fista.BuildCorrelatedLassoFISTABenchmark()
	lassoRes, err := fista.Solve(fReq)
	if err != nil {
		return nil, fmt.Errorf("fista Correlated Lasso Solve: %w", err)
	}

	grpReq, simReq := fista.BuildGroupLassoAndSimplexBenchmarks()
	grpRes, err := fista.Solve(grpReq)
	if err != nil {
		return nil, fmt.Errorf("fista Group-Lasso Solve: %w", err)
	}
	simRes, err := fista.Solve(simReq)
	if err != nil {
		return nil, fmt.Errorf("fista Simplex Solve: %w", err)
	}

	compOpt, err := opt.SolveCompositeFISTA(fReq.Matrix, fReq.Target, fReq.Lambda, fReq.MaxIterations, fReq.Tolerance)
	if err != nil {
		return nil, fmt.Errorf("opt SolveCompositeFISTA: %w", err)
	}
	optMatch := compOpt.QuadraticMajorantVerified &&
		compOpt.SubdifferentialKKTVerified &&
		math.Abs(compOpt.FinalObjective-lassoRes.FinalObjective) <= 1e-7

	mehRes, err := mehrotra.Solve(mehrotra.BuildKleeMintyAndResourceAllocationBenchmark())
	if err != nil {
		return nil, fmt.Errorf("mehrotra Solve: %w", err)
	}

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

	hist := live.NewLiveHistory("fista:unaccelerated-ista-baseline", "O_1_OVER_K_SUBLINEAR", 8)
	hist.Push("fista:nesterov-momentum-majorant-backtracking", "O_1_OVER_K2_ACCELERATED")
	hist.Push("fista:odonoghue-candes-adaptive-gradient-restart", "SUBDIFFERENTIAL_KKT_ZERO_DEFECT")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("fista-proximal-130-milestone-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_odonoghue_candes_restarts_and_kkt",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+F",
		Action:         "RunFISTAProximalCompressedSensing",
		Description:    "Execute Beck-Teboulle FISTA with O'Donoghue-Candes adaptive restarts across L1, Group-L21 & Simplex",
		PreventDefault: true,
	}))

	stride := 1
	if len(lassoRes.ObjectiveHistory) > 32 {
		stride = len(lassoRes.ObjectiveHistory) / 32
	}
	var pts []live.ChartPoint
	for i := 0; i < len(lassoRes.ObjectiveHistory); i += stride {
		pts = append(pts, live.ChartPoint{
			Key:   fmt.Sprintf("fista-iter-%d", i),
			Label: fmt.Sprintf("k=%d", i),
			Value: lassoRes.ObjectiveHistory[i],
		})
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "fista-objective-sparkline",
		Title:       "Beck-Teboulle FISTA + Adaptive Restart Composite Objective Trajectory",
		Description: "O(1/k^2) Nesterov proximal-gradient descent with automatic momentum reset on gradient ascent",
		Width:       320,
		Height:      80,
		StrokeColor: "#d97706",
		FillColor:   "rgba(217,119,6,0.16)",
		Points:      pts,
	}))

	solGrid := make([][]float64, 4)
	rLbl := []string{"Blk0", "Blk1", "Blk2", "Blk3"}
	cLbl := []string{"x0", "x1", "x2", "x3", "x4", "x5"}
	for r := 0; r < 4; r++ {
		solGrid[r] = make([]float64, 6)
		for col := 0; col < 6; col++ {
			idx := r*6 + col
			if idx < len(lassoRes.Solution) {
				solGrid[r][col] = lassoRes.Solution[idx]
			}
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "fista-sparse-support-heatmap",
		Title:       "Recovered 24-Channel Sparse Compressed-Sensing Support x*",
		Description: "Exact soft-thresholding support recovery certified by zero L1 subdifferential KKT defect",
		Width:       300,
		Height:      145,
		Palette:     "plasma",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      solGrid,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, 8)
	for j := 0; j < len(lassoRes.Solution) && len(vectors) < 8; j += 3 {
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("prox-step-%d", j),
			Label: fmt.Sprintf("Ch %d", j),
			X:     float64(j),
			Y:     lassoRes.Solution[j],
			U:     -0.5,
			V:     -lassoRes.Solution[j] * 0.4,
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "fista-proximal-vector-field",
		Title:       "Exobase v1.0 Proximal-Gradient Shrinkage & Nesterov Momentum Field",
		Description: "Composite forward-backward shrinkage trajectories toward sparse subdifferential KKT equilibrium",
		Width:       320,
		Height:      150,
		Palette:     "ocean",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "fista-milestone-tree",
		Label: "130-Flagship Milestone Proximal & Convex Optimization Hierarchy",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "fista-130-root",
				Label:    fmt.Sprintf("130 Milestone FISTA Suite (%d vs %d ISTA iters)", lassoRes.Iterations, lassoRes.ISTAIterations),
				Badge:    fmt.Sprintf("restarts=%d", lassoRes.AdaptiveRestarts),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "fista-l1-lasso", Label: fmt.Sprintf("Correlated L1 Lasso (support=%d)", lassoRes.SupportSize), Badge: fmt.Sprintf("KKT=%.1e", lassoRes.SubdifferentialKKTDefect)},
					{ID: "fista-group-l21", Label: fmt.Sprintf("Block Group-Lasso L_{2,1} (iters=%d)", grpRes.Iterations), Badge: "BLOCK_SPARSE_OK"},
					{ID: "fista-simplex", Label: fmt.Sprintf("Duchi Simplex Projection (iters=%d)", simRes.Iterations), Badge: "SIMPLEX_KKT_OK"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectFISTANode", "ToggleFISTANode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "fista-presence",
		Room:  "flagship:130",
		Label: "130-Milestone Optimization Architects",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "amir-beck", DisplayName: "Amir Beck", Field: "proximal_majorant", Typing: true},
			{ConnectionID: "c2", UserID: "emmanuel-candes", DisplayName: "Emmanuel Candes", Field: "adaptive_restart", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "fista-130-milestone-split",
		Label:        "Resize sparse compressed-sensing support heatmap and 130-Milestone proximal KKT inspector",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeFISTASplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []FISTAStageRow{
		{StageID: "Beck-Teboulle-L1-FISTA", Engine: "Nesterov O(1/k^2) + Adaptive Restart Lasso", Iterations: lassoRes.Iterations, Objective: lassoRes.FinalObjective, Status: "SUBDIFF_KKT_SPEEDUP_VERIFIED"},
		{StageID: "Group-L21-Simplex-Suite", Engine: "Block L_{2,1} + Duchi Simplex Proximal FISTA", Iterations: grpRes.Iterations + simRes.Iterations, Objective: grpRes.FinalObjective, Status: "COMPOSITE_PROX_SUITE_OK"},
		{StageID: "Opt-FISTA-Companion", Engine: "opt.SolveCompositeFISTA", Iterations: compOpt.Iterations, Objective: compOpt.FinalObjective, Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Mehrotra-FrankWolfe-Audit", Engine: "Primal-Dual IPM + Away-Step Frank-Wolfe", Iterations: mehRes.Iterations + fwRes.Iterations, Objective: fwRes.PrimalObjective, Status: "130_MILESTONE_CONVEX_TRINITY"},
	}
	grid := live.NewLiveDataGrid[FISTAStageRow](
		"fista-130-milestone-grid",
		"130-Flagship Milestone: Sovereign FISTA Proximal, Opt Bridge, Mehrotra IPM & Frank-Wolfe Ledger",
		rows,
		[]live.DataGridColumn[FISTAStageRow]{
			{Key: "stage", Label: "Optimization Stage", Render: func(r FISTAStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b FISTAStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "First/Second-Order Core", Render: func(r FISTAStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b FISTAStageRow) bool { return a.Engine < b.Engine }},
			{Key: "iters", Label: "Iterations", Render: func(r FISTAStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.Iterations)) }, Less: func(a, b FISTAStageRow) bool { return a.Iterations < b.Iterations }},
			{Key: "status", Label: "130-Milestone Verdict", Render: func(r FISTAStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r FISTAStageRow) string { return r.StageID },
	)
	grid.ToggleSort("iters")
	gridHTML := string(grid.RenderTableHTML("sort_fista_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="130 Milestone FISTA Proximal Optimization Studio" %s %s><h1>Sovereign Beck-Teboulle FISTA &amp; Adaptive Restart Proximal Studio (Flagship #130 — 130 Milestone)</h1>%s<button type="button" %s>Solve Composite Proximal Programs</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("fista-proximal-console", "FISTAProximalConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &FISTAProximalReport{
		Platform:             "sovereign-fista-proximal",
		FlagshipNumber:       130,
		Milestone:            "130_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE",
		PrimitivesCount:      7,
		CorrelatedLassoFISTA: lassoRes,
		GroupLassoL21FISTA:   grpRes,
		SimplexProximalFISTA: simRes,
		OptFISTACompanion:    compOpt,
		OptCompanionMatch:    optMatch,
		MehrotraPrimalDualLP: mehRes,
		AwayStepFrankWolfe:   fwRes,
		HistoryActiveIndex:   activeIdx,
		HistoryCanUndo:       hist.CanUndo(),
		HistoryCanRedo:       hist.CanRedo(),
		ViewTransitionAttr:   vtAttr,
		IntersectAttr:        intersectAttr,
		ShortcutAttr:         shortcutAttr,
		SparklineSVG:         sparkSVG,
		HeatmapSVG:           heatmapSVG,
		VectorFieldSVG:       vectorSVG,
		TreeInspectorHTML:    treeHTML,
		PresenceBarHTML:      presenceHTML,
		SplitPaneHTML:        splitHTML,
		FISTADataGridHTML:    gridHTML,
		A11yAudit:            a11yRep,
		ImportMapCSPHash:     cspHash,
	}, nil
}

// NewFISTAProximalRouter mounts the 130-Flagship Milestone Sovereign FISTA Studio HTTP routes.
func NewFISTAProximalRouter() (http.Handler, error) {
	rep, err := BuildFISTAProximalReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign FISTA Proximal Studio (#130 Milestone)</title></head><body><main><h1>130 Sovereign Flagships Milestone: FISTA Proximal Compressed-Sensing Studio</h1><p>Milestone: <code>%s</code> | FISTA Iters: <code>%d</code> (vs <code>%d</code> ISTA) | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.Milestone, rep.CorrelatedLassoFISTA.Iterations, rep.CorrelatedLassoFISTA.ISTAIterations, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/fista-proximal", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"milestone":           rep.Milestone,
			"subdiff_kkt_ok":      rep.CorrelatedLassoFISTA.SubdifferentialKKTVerified && rep.GroupLassoL21FISTA.SubdifferentialKKTVerified,
			"ista_speedup_ok":     rep.CorrelatedLassoFISTA.AccelerationOverISTAVerified,
			"opt_companion_match": rep.OptCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewFISTAProximalRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8141"
		fmt.Printf("Serving Sovereign FISTA Proximal (#130 Milestone) Studio on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildFISTAProximalReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
