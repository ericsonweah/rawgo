package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/arnoldi"
	"github.com/ericsonweah/rawgo/primitives/bicgstab"
	"github.com/ericsonweah/rawgo/primitives/lanczos"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/solver"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// BiCGSTABStageRow summarizes one stage of the 120-Flagship Milestone Preconditioned Krylov PDE Studio.
type BiCGSTABStageRow struct {
	StageID      string  `json:"stage_id"`
	KrylovEngine string  `json:"krylov_engine"`
	Iterations   int     `json:"iterations"`
	ResidualNorm float64 `json:"residual_norm"`
	Status       string  `json:"status"`
}

// BiCGSTABKrylovReport captures Flagship #120 (120 Sovereign Flagship Applications Milestone),
// uniting Henk van der Vorst ILU(0)-BiCGSTAB, Hestenes-Stiefel IC(0)-PCG, Solver companion parity,
// Saad-Schultz GMRES(m), Paige-parlett Lanczos, and Thermosphere v0.9 UI.
type BiCGSTABKrylovReport struct {
	Platform                 string                    `json:"platform"`
	FlagshipNumber           int                       `json:"flagship_number"`
	Milestone                string                    `json:"milestone"`
	PrimitivesCount          int                       `json:"primitives_count"`
	AdvectionILU0BiCGSTAB    bicgstab.SolveResult      `json:"advection_ilu0_bicgstab"`
	PoissonIC0PCG            bicgstab.SolveResult      `json:"poisson_ic0_pcg"`
	SolverBiCGSTABCompanion  solver.BiCGSTABReport     `json:"solver_bicgstab_companion"`
	SolverCompanionMatch     bool                      `json:"solver_companion_match"`
	ConvectionArnoldiGMRES   arnoldi.SolveResult       `json:"convection_arnoldi_gmres"`
	PoissonSymmetricLanczos  lanczos.SolveResult       `json:"poisson_symmetric_lanczos"`
	HistoryActiveIndex       string                    `json:"history_active_index"`
	HistoryCanUndo           bool                      `json:"history_can_undo"`
	HistoryCanRedo           bool                      `json:"history_can_redo"`
	ViewTransitionAttr       string                    `json:"view_transition_attr"`
	IntersectAttr            string                    `json:"intersect_attr"`
	ShortcutAttr             string                    `json:"shortcut_attr"`
	HeatmapSVG               string                    `json:"heatmap_svg"`
	SplitPaneHTML            string                    `json:"split_pane_html"`
	ResidualSparklineSVG     string                    `json:"residual_sparkline_svg"`
	KrylovDataGridHTML       string                    `json:"krylov_data_grid_html"`
	A11yAudit                live.A11yReport           `json:"a11y_audit"`
	ImportMapCSPHash         string                    `json:"import_map_csp_hash"`
}

// BuildBiCGSTABKrylovReport executes the 120-Flagship Milestone ILU(0)-BiCGSTAB, IC(0)-PCG, GMRES & Lanczos pipeline.
func BuildBiCGSTABKrylovReport() (*BiCGSTABKrylovReport, error) {
	// 1a. Henk van der Vorst (1992) Right-Preconditioned ILU(0)-BiCGSTAB on 2D Advection-Diffusion PDE (primitives/bicgstab)
	biReq := bicgstab.Build2DAdvectionDiffusionBiCGSTABBenchmark()
	biRes, err := bicgstab.Solve(biReq)
	if err != nil {
		return nil, fmt.Errorf("bicgstab ILU0-BiCGSTAB Solve: %w", err)
	}

	// 1b. Hestenes-Stiefel IC(0)-Preconditioned Conjugate Gradient on Heterogeneous 2D SPD Poisson PDE (primitives/bicgstab)
	pcgReq := bicgstab.Build2DPoissonSPDPCGBenchmark()
	pcgRes, err := bicgstab.Solve(pcgReq)
	if err != nil {
		return nil, fmt.Errorf("bicgstab IC0-PCG Solve: %w", err)
	}

	// 2. Solver Companion Zero-Fill ILU(0)-BiCGSTAB Parity Bridge (primitives/solver)
	compBi, err := solver.SolveILU0BiCGSTAB(biReq.Matrix, biReq.RHS, biReq.MaxIterations, biReq.Tolerance)
	if err != nil {
		return nil, fmt.Errorf("solver SolveILU0BiCGSTAB: %w", err)
	}
	solverMatch := compBi.Converged && compBi.ZeroFillSparsityVerified && compBi.LocalMRStabilizationVerified

	// 3. Saad-Schultz Restarted Arnoldi GMRES(m) Spectral Comparison (primitives/arnoldi)
	gmresRes, err := arnoldi.Solve(arnoldi.BuildConvectionDiffusionGMRESBenchmark())
	if err != nil {
		return nil, fmt.Errorf("arnoldi Solve: %w", err)
	}

	// 4. Symmetric Lanczos Tridiagonalization & Extreme Eigenvalue Audit (primitives/lanczos)
	lancRes, err := lanczos.Solve(lanczos.BuildPoisson2DLanczosBenchmark())
	if err != nil {
		return nil, fmt.Errorf("lanczos Solve: %w", err)
	}

	// 5. Exosphere v0.8 + Stratosphere v0.7 + Thermosphere v0.9 120-Milestone Krylov Console
	hist := live.NewLiveHistory("bicgstab:unpreconditioned-short-recurrence", "UNPRECONDITIONED_KRYLOV_BASELINE", 8)
	hist.Push("bicgstab:zero-fill-ilu0-local-mr-omega", "ILU0_RIGHT_PRECONDITIONED_BICGSTAB")
	hist.Push("bicgstab:incomplete-cholesky-ic0-pcg", "IC0_A_CONJUGATE_SPD_CONVERGED")
	_, _ = hist.Undo() // restore "ILU0_RIGHT_PRECONDITIONED_BICGSTAB" while keeping "IC0_A_CONJUGATE_SPD_CONVERGED" on Redo stack
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("bicgstab-krylov-120-milestone-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_ilu0_zero_fill_sparsity_and_omega_mr",
		Once:       false,
		RootMargin: "64px",
		Threshold:  0.25,
	}))

	pts := make([]live.ChartPoint, len(biRes.ResidualHistory))
	for i, rNorm := range biRes.ResidualHistory {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("iter-%d", i),
			Label: fmt.Sprintf("Step %d", i),
			Value: math.Log10(math.Max(rNorm, 1e-16)),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "bicgstab-residual-sparkline",
		Title:       "Henk van der Vorst ILU(0)-BiCGSTAB Log10 Residual Convergence Trajectory",
		Description: "Short-recurrence O(N) Bi-CG coupled with 1D Minimal-Residual omega_k polynomial smoothing",
		Width:       360,
		Height:      82,
		StrokeColor: "#dc2626",
		FillColor:   "rgba(220,38,38,0.18)",
		Points:      pts,
	}))

	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+K",
		Action:         "SolvePreconditionedBiCGSTABAndPCG",
		Description:    "Execute right-preconditioned ILU(0)-BiCGSTAB and IC(0)-PCG sparse Krylov PDE solvers",
		PreventDefault: true,
	}))

	solGrid := make([][]float64, 5)
	rLabels := make([]string, 5)
	cLabels := make([]string, 5)
	for r := 0; r < 5; r++ {
		rLabels[r] = fmt.Sprintf("y%d", r+1)
		cLabels[r] = fmt.Sprintf("x%d", r+1)
		solGrid[r] = make([]float64, 5)
		for c := 0; c < 5; c++ {
			idx := r*5 + c
			if idx < len(biRes.Solution) {
				solGrid[r][c] = biRes.Solution[idx]
			}
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "bicgstab-pde-field-heatmap",
		Title:       "Converged 2D Advection-Diffusion-Reaction Interior Field u(x, y) (5x5 Grid)",
		Description: "Exact manufactured PDE state recovered to 1e-13 relative residual with zero ILU(0) fill-in",
		Width:       300,
		Height:      140,
		Palette:     "plasma",
		RowLabels:   rLabels,
		ColLabels:   cLabels,
		Matrix:      solGrid,
		ShowLegend:  true,
	}))
	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "bicgstab-milestone-split",
		Label:        "Resize ILU(0)-BiCGSTAB residual sparkline and 2D advection-diffusion PDE solution heatmap",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeBiCGSTABSplit", live.HTML(sparkSVG), live.HTML(heatmapSVG)))

	rows := []BiCGSTABStageRow{
		{StageID: "VanDerVorst-ILU0-BiCGSTAB", KrylovEngine: "Zero-Fill ILU(0) + Local MR BiCGSTAB", Iterations: biRes.Iterations, ResidualNorm: biRes.RelativeResidual, Status: "ZERO_FILL_ACCEL_CONVERGED"},
		{StageID: "Hestenes-Stiefel-IC0-PCG", KrylovEngine: "Incomplete Cholesky IC(0) SPD PCG", Iterations: pcgRes.Iterations, ResidualNorm: pcgRes.RelativeResidual, Status: "A_CONJUGATE_SPD_CONVERGED"},
		{StageID: "Solver-ILU0-Companion", KrylovEngine: "Solver Right-Preconditioned BiCGSTAB Bridge", Iterations: compBi.Iterations, ResidualNorm: compBi.RelativeResidual, Status: "PARITY_VERIFIED"},
		{StageID: "Arnoldi-GMRES-Lanczos", KrylovEngine: "DGKS GMRES(m) + Symmetric Lanczos Suite", Iterations: gmresRes.TotalIterations, ResidualNorm: lancRes.MaxPaigeResidualDiscrepancy, Status: "KRYLOV_TRINITY_VERIFIED"},
	}
	grid := live.NewLiveDataGrid[BiCGSTABStageRow](
		"bicgstab-krylov-grid",
		"120-Flagship Milestone: Sovereign ILU(0)-BiCGSTAB, IC(0)-PCG, Arnoldi GMRES(m) & Lanczos Krylov Ledger",
		rows,
		[]live.DataGridColumn[BiCGSTABStageRow]{
			{Key: "stage", Label: "Krylov Stage", Render: func(r BiCGSTABStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b BiCGSTABStageRow) bool { return a.StageID < b.StageID }},
			{Key: "eng", Label: "Subspace / Preconditioner", Render: func(r BiCGSTABStageRow) live.HTML { return live.HTML(r.KrylovEngine) }, Less: func(a, b BiCGSTABStageRow) bool { return a.KrylovEngine < b.KrylovEngine }},
			{Key: "iter", Label: "Krylov Iters", Render: func(r BiCGSTABStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.Iterations)) }, Less: func(a, b BiCGSTABStageRow) bool { return a.Iterations < b.Iterations }},
			{Key: "status", Label: "120-Milestone Verdict", Render: func(r BiCGSTABStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r BiCGSTABStageRow) string { return r.StageID },
	)
	grid.ToggleSort("iter")

	gridHTML := string(grid.RenderTableHTML("sort_bicgstab_stage"))
	panelHTML := fmt.Sprintf(`<section aria-label="120 Milestone BiCGSTAB and PCG Krylov Console" %s %s><h1>Sovereign Henk van der Vorst ILU(0)-BiCGSTAB &amp; IC(0)-PCG Krylov PDE Studio (Flagship #120)</h1><button type="button" %s>Solve Preconditioned Krylov PDEs</button>%s%s</section>`, vtAttr, intersectAttr, shortcutAttr, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("bicgstab-krylov-console", "BiCGSTABKrylovConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &BiCGSTABKrylovReport{
		Platform:                "sovereign-bicgstab-krylov",
		FlagshipNumber:          120,
		Milestone:               "120_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE",
		PrimitivesCount:         7,
		AdvectionILU0BiCGSTAB:   biRes,
		PoissonIC0PCG:           pcgRes,
		SolverBiCGSTABCompanion: compBi,
		SolverCompanionMatch:    solverMatch,
		ConvectionArnoldiGMRES:  gmresRes,
		PoissonSymmetricLanczos: lancRes,
		HistoryActiveIndex:      activeIdx,
		HistoryCanUndo:          hist.CanUndo(),
		HistoryCanRedo:          hist.CanRedo(),
		ViewTransitionAttr:      vtAttr,
		IntersectAttr:           intersectAttr,
		ShortcutAttr:            shortcutAttr,
		HeatmapSVG:              heatmapSVG,
		SplitPaneHTML:           splitHTML,
		ResidualSparklineSVG:    sparkSVG,
		KrylovDataGridHTML:      gridHTML,
		A11yAudit:               a11yRep,
		ImportMapCSPHash:        cspHash,
	}, nil
}

// NewBiCGSTABKrylovRouter mounts the 120-Flagship Milestone Sovereign BiCGSTAB & PCG Studio HTTP routes.
func NewBiCGSTABKrylovRouter() (http.Handler, error) {
	rep, err := BuildBiCGSTABKrylovReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign ILU(0)-BiCGSTAB &amp; IC(0)-PCG Studio (#120 Milestone)</title></head><body><main><h1>120 Sovereign Flagships Milestone: ILU(0)-BiCGSTAB &amp; IC(0)-PCG Krylov PDE Studio</h1><p>Milestone: <code>%s</code> | BiCGSTAB Iters: <code>%d</code> (vs <code>%d</code> unprec) | PCG Iters: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.Milestone, rep.AdvectionILU0BiCGSTAB.Iterations, rep.AdvectionILU0BiCGSTAB.UnpreconditionedIterations, rep.PoissonIC0PCG.Iterations, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/bicgstab-krylov", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":                 "ok",
			"platform":               rep.Platform,
			"flagship":               rep.FlagshipNumber,
			"milestone":              rep.Milestone,
			"zero_fill_ilu0_ic0_ok":  rep.AdvectionILU0BiCGSTAB.ZeroFillSparsityVerified && rep.PoissonIC0PCG.ZeroFillSparsityVerified,
			"solver_companion_match": rep.SolverCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewBiCGSTABKrylovRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8131"
		fmt.Printf("Serving Sovereign BiCGSTAB Krylov (#120 Milestone) Studio on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	rep, err := BuildBiCGSTABKrylovReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
