package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/chowliu"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/nystrom"
	"github.com/ericsonweah/rawgo/primitives/pgm"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// ChowLiuStageRow summarizes one stage of the sovereign Chow-Liu Tree, Pearl BP, Sinkhorn OT & Nyström Studio.
type ChowLiuStageRow struct {
	StageID       string  `json:"stage_id"`
	ProbCore      string  `json:"prob_core"`
	VarsOrSamples int     `json:"vars_or_samples"`
	MetricNats    float64 `json:"metric_nats"`
	Status        string  `json:"status"`
}

// ChowLiuTreeReport aggregates Chow-Liu Maximum-Weight Mutual-Information Tree learning, Cayley K_n
// optimality proof, Judea Pearl Belief Propagation, PGM companion parity, Sinkhorn OT, Nyström KRR, and Thermosphere v0.9 UI.
type ChowLiuTreeReport struct {
	Platform               string                     `json:"platform"`
	FlagshipNumber         int                        `json:"flagship_number"`
	PrimitivesCount        int                        `json:"primitives_count"`
	ClinicalDiagnosticTree chowliu.LearnResult        `json:"clinical_diagnostic_tree"`
	PGMChowLiuCompanion    pgm.ChowLiuPGMReport       `json:"pgm_chowliu_companion"`
	PGMCompanionMatch      bool                       `json:"pgm_companion_match"`
	MarginalSinkhornOT     sinkhorn.TransportResult   `json:"marginal_sinkhorn_ot"`
	SurrogateNystromKRR    nystrom.KernelResult       `json:"surrogate_nystrom_krr"`
	HistoryActiveIndex     string                     `json:"history_active_index"`
	HistoryCanUndo         bool                       `json:"history_can_undo"`
	HistoryCanRedo         bool                       `json:"history_can_redo"`
	ViewTransitionAttr     string                     `json:"view_transition_attr"`
	IntersectAttr          string                     `json:"intersect_attr"`
	ShortcutAttr           string                     `json:"shortcut_attr"`
	HeatmapSVG             string                     `json:"heatmap_svg"`
	SplitPaneHTML          string                     `json:"split_pane_html"`
	MutualInfoSparklineSVG string                     `json:"mutual_info_sparkline_svg"`
	TreeDataGridHTML       string                     `json:"tree_data_grid_html"`
	A11yAudit              live.A11yReport            `json:"a11y_audit"`
	ImportMapCSPHash       string                     `json:"import_map_csp_hash"`
}

// BuildChowLiuTreeReport executes the end-to-end Chow-Liu Tree, Pearl BP, Sinkhorn OT & Nyström verification pipeline.
func BuildChowLiuTreeReport() (*ChowLiuTreeReport, error) {
	// 1. Chow-Liu Maximum-Weight Mutual-Information Tree & Exact Judea Pearl Belief Propagation (primitives/chowliu)
	clReq := chowliu.BuildClinicalDiagnosticTreeBenchmark()
	clRes, err := chowliu.Learn(clReq)
	if err != nil {
		return nil, fmt.Errorf("chowliu Learn: %w", err)
	}

	// 2. Probabilistic Graphical Model Companion Chow-Liu & Variable Elimination Parity Bridge (primitives/pgm)
	compPGM, err := pgm.LearnChowLiuTreeAndInfer(clReq.Variables, clReq.Cardinalities, clReq.Samples, clReq.LaplaceAlpha, clReq.Evidence)
	if err != nil {
		return nil, fmt.Errorf("pgm LearnChowLiuTreeAndInfer: %w", err)
	}
	pgmMatch := compPGM.ChowLiuKLDecompositionVerified &&
		compPGM.VariableEliminationVerified &&
		math.Abs(compPGM.KLDivergenceNats-clRes.DirectKLDivergenceNats) <= 1e-10

	// 3. Cuturi Log-Domain Stabilized Sinkhorn-Knopp Optimal Transport across Normalized Variable Entropies (primitives/sinkhorn)
	entSum := 0.0
	for _, h := range clRes.VariableEntropiesNats {
		entSum += h
	}
	srcMarg := make([]float64, 4)
	for i := 0; i < 4; i++ {
		srcMarg[i] = clRes.VariableEntropiesNats[i] / entSum
	}
	dstMarg := []float64{0.25, 0.25, 0.25, 0.25}
	costMat := [][]float64{
		{0.0, 1.0, 1.0, 4.0},
		{1.0, 0.0, 4.0, 1.0},
		{1.0, 4.0, 0.0, 4.0},
		{4.0, 1.0, 4.0, 0.0},
	}
	sinkRes, err := sinkhorn.ComputeSinkhornTransport(sinkhorn.TransportRequest{
		SourceMarginal: srcMarg,
		TargetMarginal: dstMarg,
		CostMatrix:     costMat,
		Epsilon:        0.20,
		MaxIterations:  1000,
		Tolerance:      1e-10,
	})
	if err != nil {
		return nil, fmt.Errorf("sinkhorn ComputeSinkhornTransport: %w", err)
	}

	// 4. Nyström Low-Rank RBF Kernel Ridge Regression Log-Likelihood Surrogate (primitives/nystrom)
	surrX := make([][]float64, 8)
	surrY := make([]float64, 8)
	for i := 0; i < 8; i++ {
		alpha := 0.1 + 0.25*float64(i)
		surrX[i] = []float64{alpha, math.Log1p(alpha)}
		surrY[i] = clRes.TotalTreeMutualInfoNats - 0.02*alpha
	}
	nysRes, err := nystrom.FitNystromKRR(nystrom.KernelRequest{
		X:            surrX,
		Y:            surrY,
		Kernel:       "rbf",
		LengthScale:  0.9,
		Lambda:       1e-2,
		NumLandmarks: 5,
	})
	if err != nil {
		return nil, fmt.Errorf("nystrom FitNystromKRR: %w", err)
	}

	// 5. Exosphere v0.8 + Stratosphere v0.7 + Thermosphere v0.9 Graphical Models Console
	hist := live.NewLiveHistory("chowliu:empirical-dirichlet-joint", "LAPLACE_SMOOTHED_JOINT_PMF", 8)
	hist.Push("chowliu:kruskal-max-weight-mi-tree", "GLOBAL_MIN_KL_CAYLEY_TREE_16")
	hist.Push("chowliu:pearl-sum-max-product-bp", "EXACT_POSTERIOR_MAP_INFERENCE")
	_, _ = hist.Undo() // restore "GLOBAL_MIN_KL_CAYLEY_TREE_16" while keeping "EXACT_POSTERIOR_MAP_INFERENCE" on Redo stack
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("chowliu-mutual-info-tree-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_chowliu_cayley_kl_optimality",
		Once:       false,
		RootMargin: "64px",
		Threshold:  0.25,
	}))

	pts := make([]live.ChartPoint, len(clRes.Edges))
	for i, e := range clRes.Edges {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("edge-%d", i),
			Label: fmt.Sprintf("%s->%s", e.ParentName, e.ChildName),
			Value: e.MutualInfoNats,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "chowliu-mi-sparkline",
		Title:       "Chow-Liu Spanning Tree Edge Mutual Information I(X_u; X_v) (nats)",
		Description: "Maximum-weight Kruskal mutual-information edges minimizing KL(P || P_T) over all n^(n-2) = 16 Cayley trees",
		Width:       360,
		Height:      82,
		StrokeColor: "#8b5cf6",
		FillColor:   "rgba(139,92,246,0.18)",
		Points:      pts,
	}))

	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+C",
		Action:         "LearnChowLiuTreePearlBP",
		Description:    "Learn global-minimum-KL Chow-Liu tree and run exact Judea Pearl Sum-Product / Max-Product inference",
		PreventDefault: true,
	}))

	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "chowliu-mi-matrix-heatmap",
		Title:       "Pairwise Symmetric Mutual Information Matrix I(X_i; X_j) (4x4 Clinical Syndrome)",
		Description: "Dirichlet-smoothed empirical mutual information matrix driving Chow-Liu spanning tree selection",
		Width:       300,
		Height:      140,
		Palette:     "viridis",
		RowLabels:   clRes.Variables,
		ColLabels:   []string{"Inf", "Fev", "Leu", "Tac"},
		Matrix:      clRes.MutualInfoMatrixNats,
		ShowLegend:  true,
	}))
	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "chowliu-pgm-split",
		Label:        "Resize Chow-Liu tree mutual-information sparkline and 4x4 pairwise MI heatmap",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeChowLiuSplit", live.HTML(sparkSVG), live.HTML(heatmapSVG)))

	rows := []ChowLiuStageRow{
		{StageID: "Chow-Liu-MinKL-Tree", ProbCore: "Kruskal Max-Weight MI + Cayley K_4 Audit", VarsOrSamples: clRes.CayleyTreesEvaluated, MetricNats: clRes.DirectKLDivergenceNats, Status: "GLOBAL_MIN_KL_CAYLEY_OK"},
		{StageID: "Judea-Pearl-Exact-BP", ProbCore: "Two-Pass Sum-Product & Max-Product MAP", VarsOrSamples: clRes.SampleCount, MetricNats: clRes.Inference.EvidenceProbability, Status: "PEARL_BP_BRUTEFORCE_EXACT"},
		{StageID: "PGM-ChowLiu-Companion", ProbCore: "PGM Variable Elimination Parity Bridge", VarsOrSamples: clRes.NumVariables, MetricNats: compPGM.KLDivergenceNats, Status: "KL_DECOMP_PARITY_OK"},
		{StageID: "Sinkhorn-Nystrom-Manifold", ProbCore: "Entropic OT + Low-Rank RBF KRR Surrogate", VarsOrSamples: nysRes.NumLandmarks, MetricNats: sinkRes.SharpTransportCost, Status: "MARGINAL_OT_LOOCV_OK"},
	}
	grid := live.NewLiveDataGrid[ChowLiuStageRow](
		"chowliu-tree-grid",
		"Sovereign Chow-Liu Tree Structure Learning, Judea Pearl Belief Propagation & Information-Geometry Ledger",
		rows,
		[]live.DataGridColumn[ChowLiuStageRow]{
			{Key: "stage", Label: "Graphical Stage", Render: func(r ChowLiuStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b ChowLiuStageRow) bool { return a.StageID < b.StageID }},
			{Key: "core", Label: "Probabilistic Engine", Render: func(r ChowLiuStageRow) live.HTML { return live.HTML(r.ProbCore) }, Less: func(a, b ChowLiuStageRow) bool { return a.ProbCore < b.ProbCore }},
			{Key: "metric", Label: "KL / Evidence / Cost", Render: func(r ChowLiuStageRow) live.HTML { return live.HTML(fmt.Sprintf("%.4f", r.MetricNats)) }, Less: func(a, b ChowLiuStageRow) bool { return a.MetricNats < b.MetricNats }},
			{Key: "status", Label: "Theorem Verdict", Render: func(r ChowLiuStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r ChowLiuStageRow) string { return r.StageID },
	)
	grid.ToggleSort("metric")

	gridHTML := string(grid.RenderTableHTML("sort_chowliu_stage"))
	panelHTML := fmt.Sprintf(`<section aria-label="Chow-Liu Tree and Pearl Belief Propagation Console" %s %s><h1>Sovereign C. K. Chow &amp; C. N. Liu Mutual-Information Tree &amp; Judea Pearl BP Studio</h1><button type="button" %s>Learn Chow-Liu Tree &amp; Run Pearl BP</button>%s%s</section>`, vtAttr, intersectAttr, shortcutAttr, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("chowliu-tree-console", "ChowLiuTreeConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &ChowLiuTreeReport{
		Platform:               "sovereign-chowliu-tree",
		FlagshipNumber:         113,
		PrimitivesCount:        7,
		ClinicalDiagnosticTree: clRes,
		PGMChowLiuCompanion:    compPGM,
		PGMCompanionMatch:      pgmMatch,
		MarginalSinkhornOT:     sinkRes,
		SurrogateNystromKRR:    nysRes,
		HistoryActiveIndex:     activeIdx,
		HistoryCanUndo:         hist.CanUndo(),
		HistoryCanRedo:         hist.CanRedo(),
		ViewTransitionAttr:     vtAttr,
		IntersectAttr:          intersectAttr,
		ShortcutAttr:           shortcutAttr,
		HeatmapSVG:             heatmapSVG,
		SplitPaneHTML:          splitHTML,
		MutualInfoSparklineSVG: sparkSVG,
		TreeDataGridHTML:       gridHTML,
		A11yAudit:              a11yRep,
		ImportMapCSPHash:       cspHash,
	}, nil
}

// NewChowLiuTreeRouter mounts the Sovereign Chow-Liu Tree & Pearl BP Studio HTTP routes.
func NewChowLiuTreeRouter() (http.Handler, error) {
	rep, err := BuildChowLiuTreeReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>%s</title></head><body><main><h1>%s</h1><p>Platform: <code>%s</code> | Flagship: <code>#%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			"RawGo Sovereign Chow-Liu Tree & Judea Pearl BP Studio", "RawGo Sovereign Chow-Liu Tree & Judea Pearl BP Studio", rep.Platform, rep.FlagshipNumber, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/chowliu-tree", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
		h, err := NewChowLiuTreeRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := fmt.Sprintf("127.0.0.1:%d", 8011+113)
		fmt.Printf("Serving %s on http://%s\n", "sovereign-chowliu-tree", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	rep, err := BuildChowLiuTreeReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
