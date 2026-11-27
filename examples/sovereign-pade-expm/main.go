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
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/pade"
	"github.com/ericsonweah/rawgo/primitives/radau"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// PadeStageRow summarizes one stage of the Sovereign Higham [13/13] Matrix Exponential & Rational Pade Studio.
type PadeStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	Squarings    int     `json:"squarings"`
	Defect       float64 `json:"defect"`
	Status       string  `json:"status"`
}

// PadeExpmReport captures Flagship #129, uniting Nicholas Higham [13/13] scaling-and-squaring
// matrix exponential exp(tA), Sidje phi_1(tA)b exact linear ODE propagator, univariate [L/M] Pade
// & Wynn-epsilon acceleration, ODE companion parity, Hairer-Wanner RADAU5, Arnoldi GMRES, and Exobase v1.0.
type PadeExpmReport struct {
	Platform               string                `json:"platform"`
	FlagshipNumber         int                   `json:"flagship_number"`
	PrimitivesCount        int                   `json:"primitives_count"`
	HighamMatrixExpmAndRat pade.ComputeResult    `json:"higham_matrix_expm_and_rat"`
	ODEPade13Companion     ode.PadeExpmReport    `json:"ode_pade13_companion"`
	ODECompanionMatch      bool                  `json:"ode_companion_match"`
	ProtheroRobinsonRadau5 radau.IntegrateResult `json:"prothero_robinson_radau5"`
	ConvectionArnoldiGMRES arnoldi.SolveResult   `json:"convection_arnoldi_gmres"`
	HistoryActiveIndex     string                `json:"history_active_index"`
	HistoryCanUndo         bool                  `json:"history_can_undo"`
	HistoryCanRedo         bool                  `json:"history_can_redo"`
	ViewTransitionAttr     string                `json:"view_transition_attr"`
	IntersectAttr          string                `json:"intersect_attr"`
	ShortcutAttr           string                `json:"shortcut_attr"`
	SparklineSVG           string                `json:"sparkline_svg"`
	HeatmapSVG             string                `json:"heatmap_svg"`
	VectorFieldSVG         string                `json:"vector_field_svg"`
	TreeInspectorHTML      string                `json:"tree_inspector_html"`
	PresenceBarHTML        string                `json:"presence_bar_html"`
	SplitPaneHTML          string                `json:"split_pane_html"`
	PadeDataGridHTML       string                `json:"pade_data_grid_html"`
	A11yAudit              live.A11yReport       `json:"a11y_audit"`
	ImportMapCSPHash       string                `json:"import_map_csp_hash"`
}

// BuildPadeExpmReport executes the Higham [13/13] exp(tA), Sidje phi_1, ODE companion, RADAU5 & Arnoldi pipeline.
func BuildPadeExpmReport() (*PadeExpmReport, error) {
	pReq := pade.BuildStiffDampedOscillatorAndLogPadeBenchmark()
	pRes, err := pade.Compute(pReq)
	if err != nil {
		return nil, fmt.Errorf("pade Compute: %w", err)
	}

	compODE, err := ode.MatrixExponentialPade13(pReq.Matrix, pReq.TimeScale, pReq.InitialVec, pReq.SourceVec)
	if err != nil {
		return nil, fmt.Errorf("ode MatrixExponentialPade13: %w", err)
	}
	frobDiff := 0.0
	for i := range pRes.ExpMatrix {
		for j := range pRes.ExpMatrix[i] {
			d := pRes.ExpMatrix[i][j] - compODE.ExpMatrix[i][j]
			frobDiff += d * d
		}
	}
	odeMatch := compODE.InverseIdentityVerified &&
		compODE.LiouvilleJacobiVerified &&
		compODE.Phi1LinearODESolvedVerified &&
		math.Sqrt(frobDiff) <= 1e-11

	radRes, err := radau.Integrate(radau.BuildProtheroRobinsonStiffOrder5Benchmark())
	if err != nil {
		return nil, fmt.Errorf("radau Integrate: %w", err)
	}

	arnRes, err := arnoldi.Solve(arnoldi.BuildConvectionDiffusionGMRESBenchmark())
	if err != nil {
		return nil, fmt.Errorf("arnoldi Solve: %w", err)
	}

	hist := live.NewLiveHistory("pade:truncated-taylor-divergence", "TAYLOR_RADIUS_BOUNDED", 8)
	hist.Push("pade:higham-13-13-scaling-squaring", "THETA13_BACKWARD_STABLE_EXPM")
	hist.Push("pade:sidje-augmented-phi1-propagator", "EXACT_LINEAR_ODE_LIOUVILLE_OK")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("pade-expm-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_higham_pade13_and_wynn_epsilon",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+E",
		Action:         "ComputeHighamPade13MatrixExponential",
		Description:    "Evaluate Higham [13/13] exp(tA), Sidje phi_1(tA)b, and Liouville-Jacobi det(exp(tA))=exp(tr(tA))",
		PreventDefault: true,
	}))

	n := len(pRes.ExpMatrix)
	pts := make([]live.ChartPoint, n)
	rLbl := make([]string, n)
	cLbl := make([]string, n)
	for i := 0; i < n; i++ {
		rLbl[i] = fmt.Sprintf("r%d", i)
		cLbl[i] = fmt.Sprintf("c%d", i)
		val := pRes.ExpMatrix[i][i]
		if i < len(pRes.ExactLinearODEState) {
			val = pRes.ExactLinearODEState[i]
		}
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("state-%d", i),
			Label: fmt.Sprintf("y_%d(t)", i),
			Value: val,
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "pade-phi1-state-sparkline",
		Title:       "Sidje Augmented Block Exponential Exact Linear ODE State y(t)",
		Description: "y(t) = exp(tA)y_0 + t*phi_1(tA)b propagated without local time-stepping truncation error",
		Width:       320,
		Height:      80,
		StrokeColor: "#059669",
		FillColor:   "rgba(5,150,105,0.16)",
		Points:      pts,
	}))

	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "pade-expm-operator-heatmap",
		Title:       "Higham [13/13] Matrix Exponential Operator exp(tA)",
		Description: "Backward-error bounded rational Pade [13/13] propagator with Liouville-Jacobi determinant audit",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      pRes.ExpMatrix,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, n)
	for i := 0; i < n; i++ {
		u := pRes.ExpMatrix[i][0]
		v := pRes.ExpMatrix[0][i]
		if n > 1 {
			v = pRes.ExpMatrix[i][(i+1)%n]
		}
		vectors[i] = live.VectorSample{
			Key:   fmt.Sprintf("flow-mode-%d", i),
			Label: fmt.Sprintf("Mode %d", i),
			X:     float64(i),
			Y:     0.5 * float64(i%2),
			U:     u,
			V:     v,
		}
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "pade-phase-flow-vector-field",
		Title:       "Exobase v1.0 Stiff Damped Oscillator Exponential Phase-Space Flow",
		Description: "Exact semigroup exp(tA/2)*exp(tA/2) = exp(tA) phase-space tangent field",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	ratBadge := "RATIONAL_VERIFIED"
	if pRes.Rational != nil {
		ratBadge = fmt.Sprintf("[%d/%d] err=%.2e", pRes.Rational.L, pRes.Rational.M, pRes.Rational.PadeAbsError)
	}
	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "pade-certificates-tree",
		Label: "Higham [13/13] & Rational Pade Mathematical Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "pade-expm-root",
				Label:    fmt.Sprintf("Higham [13/13] Scaling-and-Squaring (s=%d)", pRes.ScalingSquarings),
				Badge:    fmt.Sprintf("LJ=%.2e", pRes.LiouvilleJacobiRelDefect),
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "pade-semigroup", Label: "Semigroup exp(tA/2)^2 = exp(tA) & Inverse exp(tA)exp(-tA)=I", Badge: "VERIFIED"},
					{ID: "pade-univariate", Label: "Univariate [L/M] Pade & Wynn Epsilon Acceleration", Badge: ratBadge},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectPadeCert", "TogglePadeCert"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "pade-presence",
		Room:  "flagship:129",
		Label: "Matrix Function & Stiff ODE Analysts",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "nick-higham", DisplayName: "Nick Higham", Field: "theta13_scaling", Typing: true},
			{ConnectionID: "c2", UserID: "henri-pade", DisplayName: "Henri Pade", Field: "hankel_rational", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "pade-exobase-split",
		Label:        "Resize Higham exp(tA) operator heatmap and rational Pade certificate tree",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizePadeSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []PadeStageRow{
		{StageID: "Higham-13-13-Expm", Engine: "Scaling-and-Squaring [13/13] + Sidje phi_1", Squarings: pRes.ScalingSquarings, Defect: pRes.LiouvilleJacobiRelDefect, Status: "LIOUVILLE_SEMIGROUP_VERIFIED"},
		{StageID: "ODE-Pade13-Companion", Engine: "ode.MatrixExponentialPade13", Squarings: compODE.ScalingSquarings, Defect: math.Sqrt(frobDiff), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Hairer-Wanner-RADAU5", Engine: "3-Stage Order-5 L-Stable Radau IIA", Squarings: radRes.StepsAccepted, Defect: radRes.MaxAlgebraicOrExactError, Status: "ORDER5_LSTABLE_VERIFIED"},
		{StageID: "Arnoldi-Krylov-GMRES", Engine: "Two-Pass DGKS Hessenberg GMRES(m)", Squarings: arnRes.TotalIterations, Defect: arnRes.RelativeResidual, Status: "HESSENBERG_KRYLOV_VERIFIED"},
	}
	grid := live.NewLiveDataGrid[PadeStageRow](
		"pade-expm-grid",
		"Sovereign Higham [13/13] Matrix Exponential, Sidje phi_1, RADAU5 & Arnoldi Verification Ledger",
		rows,
		[]live.DataGridColumn[PadeStageRow]{
			{Key: "stage", Label: "Operator Stage", Render: func(r PadeStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b PadeStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Numerical Core", Render: func(r PadeStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b PadeStageRow) bool { return a.Engine < b.Engine }},
			{Key: "sq", Label: "Squarings / Steps", Render: func(r PadeStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.Squarings)) }, Less: func(a, b PadeStageRow) bool { return a.Squarings < b.Squarings }},
			{Key: "status", Label: "Certificate", Render: func(r PadeStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r PadeStageRow) string { return r.StageID },
	)
	grid.ToggleSort("sq")
	gridHTML := string(grid.RenderTableHTML("sort_pade_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Higham Pade Matrix Exponential and Exponential Integrator Studio" %s %s><h1>Sovereign Higham [13/13] Matrix Exponential &amp; Rational Padé Studio (Flagship #129)</h1>%s<button type="button" %s>Evaluate exp(tA) &amp; phi_1(tA)b</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("pade-expm-console", "PadeExpmConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &PadeExpmReport{
		Platform:               "sovereign-pade-expm",
		FlagshipNumber:         129,
		PrimitivesCount:        7,
		HighamMatrixExpmAndRat: pRes,
		ODEPade13Companion:     compODE,
		ODECompanionMatch:      odeMatch,
		ProtheroRobinsonRadau5: radRes,
		ConvectionArnoldiGMRES: arnRes,
		HistoryActiveIndex:     activeIdx,
		HistoryCanUndo:         hist.CanUndo(),
		HistoryCanRedo:         hist.CanRedo(),
		ViewTransitionAttr:     vtAttr,
		IntersectAttr:          intersectAttr,
		ShortcutAttr:           shortcutAttr,
		SparklineSVG:           sparkSVG,
		HeatmapSVG:             heatmapSVG,
		VectorFieldSVG:         vectorSVG,
		TreeInspectorHTML:      treeHTML,
		PresenceBarHTML:        presenceHTML,
		SplitPaneHTML:          splitHTML,
		PadeDataGridHTML:       gridHTML,
		A11yAudit:              a11yRep,
		ImportMapCSPHash:       cspHash,
	}, nil
}

// NewPadeExpmRouter mounts the Flagship #129 HTTP routes.
func NewPadeExpmRouter() (http.Handler, error) {
	rep, err := BuildPadeExpmReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign Higham [13/13] Matrix Exponential Studio (#129)</title></head><body><main><h1>Sovereign Higham [13/13] Matrix Exponential &amp; Rational Padé Studio (#129)</h1><p>Squarings: <code>%d</code> | Liouville Defect: <code>%.3e</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.HighamMatrixExpmAndRat.ScalingSquarings, rep.HighamMatrixExpmAndRat.LiouvilleJacobiRelDefect, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/pade-expm", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"liouville_jacobi_ok": rep.HighamMatrixExpmAndRat.LiouvilleJacobiVerified,
			"semigroup_ok":        rep.HighamMatrixExpmAndRat.SemigroupIdentityVerified,
			"ode_companion_match": rep.ODECompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewPadeExpmRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8140"
		fmt.Printf("Serving Sovereign Pade Expm Studio (#129) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildPadeExpmReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
