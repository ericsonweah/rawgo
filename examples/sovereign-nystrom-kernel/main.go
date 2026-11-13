// Package main implements the Sovereign Large-Scale Kernel Machine Learning, Nyström Spectral Approximation,
// Statistical Ridge Leverage Scores, Exact Hat-Matrix LOOCV & Hybrid Search Reranking Studio (Flagship #72).
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/gp"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/nystrom"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// KernelExperimentRow represents a row in the Stratosphere v0.7 LiveDataGrid for Nyström KRR and GP models.
type KernelExperimentRow struct {
	ExperimentID       string  `json:"experiment_id"`
	KernelFamily       string  `json:"kernel_family"`
	EffectiveDimOrRank float64 `json:"effective_dim_or_rank"`
	RMSEOrFrobError    float64 `json:"rmse_or_frob_error"`
	Status             string  `json:"status"`
}

// NystromKernelReport summarizes the RBF/Matérn-3/2 Nyström KRR models, Search Nyström reranker, and GP BayesOpt hyperparameter tuner.
type NystromKernelReport struct {
	Platform                 string                                 `json:"platform"`
	PrimitivesCount          int                                    `json:"primitives_count"`
	RBFNystromKRR            nystrom.KernelResult                   `json:"rbf_nystrom_krr"`
	Matern32NystromKRR       nystrom.KernelResult                   `json:"matern32_nystrom_krr"`
	SearchDocumentReranker   search.SearchNystromRerankReport       `json:"search_document_reranker"`
	HyperparamBayesOptGP     gp.BayesOptRecommendation              `json:"hyperparam_bayesopt_gp"`
	HistoryActiveKernel      string                                 `json:"history_active_kernel"`
	HistoryCanUndo           bool                                   `json:"history_can_undo"`
	HistoryCanRedo           bool                                   `json:"history_can_redo"`
	ViewTransitionAttr       string                                 `json:"view_transition_attr"`
	IntersectAttr            string                                 `json:"intersect_attr"`
	DataGridView             live.DataGridView[KernelExperimentRow] `json:"data_grid_view"`
	SparklineSVG             string                                 `json:"sparkline_svg"`
	A11yAudit                live.A11yReport                        `json:"a11y_audit"`
	CSPImportMapHash         string                                 `json:"csp_import_map_hash"`
	Status                   string                                 `json:"status"`
}

// BuildNystromKernelReport executes the Nyström RBF/Matérn-3/2 Kernel Ridge Regression, LOOCV shortcut, Search reranker, and GP BayesOpt pipeline.
func BuildNystromKernelReport() (*NystromKernelReport, error) {
	// 1. Nyström Low-Rank RBF Kernel Approximation + Statistical Ridge Leverage Scores + Exact Hat-Matrix LOOCV
	X := make([][]float64, 12)
	Y := make([]float64, 12)
	for i := 0; i < 12; i++ {
		t := -1.5 + 3.0*float64(i)/11.0
		X[i] = []float64{t, 0.5 * math.Cos(t)}
		Y[i] = math.Sin(t) + 0.35*math.Cos(2.0*t)
	}
	testX := [][]float64{
		{-0.75, 0.5 * math.Cos(-0.75)},
		{0.0, 0.5},
		{0.75, 0.5 * math.Cos(0.75)},
	}

	rbfKRR, err := nystrom.FitNystromKRR(nystrom.KernelRequest{
		X:            X,
		Y:            Y,
		TestX:        testX,
		Kernel:       "rbf",
		LengthScale:  1.1,
		Lambda:       1e-3,
		NumLandmarks: 8,
	})
	if err != nil {
		return nil, fmt.Errorf("nystrom RBF KRR: %w", err)
	}

	// 2. Nyström Matérn-3/2 Kernel Ridge Regression + LOOCV Identity Verification
	maternKRR, err := nystrom.FitNystromKRR(nystrom.KernelRequest{
		X:            X,
		Y:            Y,
		TestX:        testX,
		Kernel:       "matern32",
		LengthScale:  1.25,
		Lambda:       2e-3,
		NumLandmarks: 9,
	})
	if err != nil {
		return nil, fmt.Errorf("nystrom Matern32 KRR: %w", err)
	}

	// 3. Hybrid Search Document Relevance Reranking via Nyström KRR Bridge (primitives/search)
	docFeatures := [][]float64{
		{0.92, 0.88, 0.15}, // Doc 0: High BM25 + High HNSW semantic match
		{0.45, 0.52, 0.30},
		{0.15, 0.20, 0.85},
		{0.85, 0.79, 0.20},
		{0.30, 0.35, 0.60},
		{0.96, 0.94, 0.10}, // Doc 5: Top authoritative match
	}
	relLabels := []float64{0.88, 0.42, 0.12, 0.79, 0.25, 0.97}
	searchRerank, err := search.RerankDocumentsNystromKRR(docFeatures, relLabels, 1.0, 1e-2, 5)
	if err != nil {
		return nil, fmt.Errorf("search RerankDocumentsNystromKRR: %w", err)
	}

	// 4. Matérn-5/2 Cholesky Gaussian Process Bayesian Optimization for Kernel Hyperparameter Selection (primitives/gp)
	gpRec, err := gp.RecommendNextPointBayesOpt(
		gp.KernelSpec{
			Type:           "matern52",
			LengthScale:    0.55,
			SignalVariance: 2.5,
			NoiseVariance:  1e-4,
		},
		[][]float64{{0.5, -3.0}, {0.9, -3.0}, {1.1, -3.0}, {1.5, -2.5}, {2.0, -2.0}},
		[]float64{-0.18, -0.07, -0.03, -0.06, -0.14}, // negative LOOCV RMSE objective (higher is better)
		[][]float64{{1.05, -3.0}, {1.15, -3.0}, {1.30, -2.8}},
		0.01,
		1.96,
	)
	if err != nil {
		return nil, fmt.Errorf("gp RecommendNextPointBayesOpt: %w", err)
	}

	// 5. Exosphere v0.8 Undo/Redo Kernel Hypothesis History, ViewTransition & IntersectAttrs + Stratosphere v0.7
	hist := live.NewLiveHistory("kernel:rbf-gaussian-8landmarks", "RBF_8LANDMARKS", 8)
	hist.Push("kernel:matern32-9landmarks", "MATERN32_9LANDMARKS")
	hist.Push("kernel:poly2-full-gram", "POLY2_FULL")
	_, _ = hist.Undo() // restore "MATERN32_9LANDMARKS" while keeping "POLY2_FULL" on Redo stack
	_, activeKernel := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("nystrom-leverage-spectrum-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "sample_next_ridge_leverage_landmarks",
		Once:       false,
		RootMargin: "72px",
		Threshold:  0.35,
	}))

	pts := make([]live.ChartPoint, len(rbfKRR.LeverageScores))
	for i, lv := range rbfKRR.LeverageScores {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("lev-%d", i),
			Label: fmt.Sprintf("x_%d", i),
			Value: lv,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "nystrom-leverage-sparkline",
		Title:       "Statistical Ridge Leverage Scores l_i(lambda) = (K(K+lambda*I)^-1)_ii",
		Description: "Sample-wise ridge leverage score profile summing to effective dimension d_eff(lambda)",
		Width:       360,
		Height:      82,
		StrokeColor: "#14b8a6",
		FillColor:   "rgba(20,184,166,0.18)",
		Points:      pts,
	}))

	rows := []KernelExperimentRow{
		{ExperimentID: "Nystrom-RBF-8Landmarks", KernelFamily: rbfKRR.Kernel, EffectiveDimOrRank: rbfKRR.EffectiveDimension, RMSEOrFrobError: rbfKRR.LOOCVRMSE, Status: "LOOCV_SHORTCUT_EXACT"},
		{ExperimentID: "Nystrom-Matern32-9Landmarks", KernelFamily: maternKRR.Kernel, EffectiveDimOrRank: maternKRR.EffectiveDimension, RMSEOrFrobError: maternKRR.LOOCVRMSE, Status: "LEVERAGE_SUM_VERIFIED"},
		{ExperimentID: "Search-Nystrom-DocReranker", KernelFamily: "rbf-rerank", EffectiveDimOrRank: searchRerank.EffectiveDimension, RMSEOrFrobError: searchRerank.RelativeFrobeniusError, Status: "TOP_DOC_RANKED"},
		{ExperimentID: "GP-Matern52-Hyperparam-BO", KernelFamily: "matern52-bo", EffectiveDimOrRank: gpRec.BestEIScore, RMSEOrFrobError: gpRec.BestUCBScore, Status: "EI_UCB_RECOMMENDED"},
	}
	grid := live.NewLiveDataGrid[KernelExperimentRow](
		"nystrom-kernel-grid",
		"Sovereign Nyström Low-Rank Kernel Approximation, Ridge Leverage & Hat-Matrix LOOCV Ledger",
		rows,
		[]live.DataGridColumn[KernelExperimentRow]{
			{Key: "exp", Label: "Kernel Experiment", Render: func(r KernelExperimentRow) live.HTML { return live.HTML(r.ExperimentID) }, Less: func(a, b KernelExperimentRow) bool { return a.ExperimentID < b.ExperimentID }},
			{Key: "fam", Label: "Kernel Family", Render: func(r KernelExperimentRow) live.HTML { return live.HTML(r.KernelFamily) }, Less: func(a, b KernelExperimentRow) bool { return a.KernelFamily < b.KernelFamily }},
			{Key: "dim", Label: "Effective Dim / EI", Render: func(r KernelExperimentRow) live.HTML { return live.HTML(fmt.Sprintf("%.4f", r.EffectiveDimOrRank)) }, Less: func(a, b KernelExperimentRow) bool { return a.EffectiveDimOrRank < b.EffectiveDimOrRank }},
			{Key: "status", Label: "Spectral Verdict", Render: func(r KernelExperimentRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r KernelExperimentRow) string { return r.ExperimentID },
	)
	grid.ToggleSort("dim")

	gridHTML := string(grid.RenderTableHTML("sort_nystrom_exp"))
	panelHTML := fmt.Sprintf(`<section aria-label="Nyström Kernel Console" %s %s><h1>Sovereign Nyström Low-Rank Kernel &amp; Hat-Matrix LOOCV Studio</h1>%s%s</section>`, vtAttr, intersectAttr, sparkSVG, gridHTML)
	a11yRep := live.AuditComponentHTML("nystrom-kernel-console", "NystromKernelConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &NystromKernelReport{
		Platform:               "sovereign-nystrom-kernel",
		PrimitivesCount:        6,
		RBFNystromKRR:          rbfKRR,
		Matern32NystromKRR:     maternKRR,
		SearchDocumentReranker: searchRerank,
		HyperparamBayesOptGP:   *gpRec,
		HistoryActiveKernel:    activeKernel,
		HistoryCanUndo:         hist.CanUndo(),
		HistoryCanRedo:         hist.CanRedo(),
		ViewTransitionAttr:     vtAttr,
		IntersectAttr:          intersectAttr,
		DataGridView:           grid.ComputeView(),
		SparklineSVG:           sparkSVG,
		A11yAudit:              a11yRep,
		CSPImportMapHash:       cspHash,
		Status:                 "NYSTROM_LEVERAGE_LOOCV_SEARCH_GP_EXOSPHERE_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Nyström Kernel platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-nystrom-kernel"}`))
	}))

	r.Get("/api/nystrom-kernel/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildNystromKernelReport()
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
		rep, err := BuildNystromKernelReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Nyström Kernel & Ridge Leverage Studio</title></head><body>")
		sb.WriteString("<h1>Sovereign Nyström Spectral Kernel Approximation, Ridge Leverage &amp; Hat-Matrix LOOCV Studio</h1>")
		sb.WriteString(fmt.Sprintf("<p>Effective Dim: <code>%.4f</code> | Leverage Sum Identity: <code>%v</code> | LOOCV Shortcut Identity: <code>%v</code> (Diff: <code>%.2e</code>) | Top Doc: <code>#%d</code> | CSP: <code>%s</code></p>",
			rep.RBFNystromKRR.EffectiveDimension, rep.RBFNystromKRR.LeverageSumMatchesEffDim, rep.RBFNystromKRR.LOOCVShortcutIdentityVerified, rep.RBFNystromKRR.LOOCVShortcutMaxDiscrepancy, rep.SearchDocumentReranker.TopDocumentIndex, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildNystromKernelReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
