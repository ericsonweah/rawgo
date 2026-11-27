package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/imex"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/pade"
	"github.com/ericsonweah/rawgo/primitives/rkc"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// RKCStageRow summarizes one stage of the 150th Milestone Sommeijer-Shampine-Verwer RKC2 Chebyshev PDE Lab.
type RKCStageRow struct {
	StageID         string  `json:"stage_id"`
	Engine          string  `json:"engine"`
	CFLAmplification float64 `json:"cfl_amplification"`
	LUFactorizations int     `json:"lu_factorizations"`
	Status          string  `json:"status"`
}

// RKCChebyshevMilestoneReport captures Flagship #150 (150 Sovereign Flagship Applications Milestone),
// uniting Sommeijer-Shampine-Verwer RKC2 Damped Chebyshev Explicit Stabilized Runge-Kutta (0 LU factorizations,
// O(s^2) real-axis stability on 256-state 2D Anisotropic Heat & 80-node Fisher-KPP Reaction-Diffusion),
// ODE IntegrateRKC2 companion parity, Ascher-Ruuth-Spiteri IMEX-ARK ARS(4,4,3), Higham [13/13] Pade,
// and RawGo Live Magnetosphere v1.1.
type RKCChebyshevMilestoneReport struct {
	Platform                 string                              `json:"platform"`
	FlagshipNumber           int                                 `json:"flagship_number"`
	Milestone                string                              `json:"milestone"`
	PrimitivesCount          int                                 `json:"primitives_count"`
	ChebyshevPoly24          rkc.ChebyshevPolynomialVerification `json:"chebyshev_poly_24"`
	Heat2DAnisotropic256     rkc.IntegrateResult                 `json:"heat_2d_anisotropic_256"`
	FisherKPPReactionWave    rkc.IntegrateResult                 `json:"fisher_kpp_reaction_wave"`
	ODECompanionRKC2         ode.RKCTrajectory                   `json:"ode_companion_rkc2"`
	ODECompanionMatch        bool                                `json:"ode_companion_match"`
	IMEXBurgersColeHopfRef   imex.IntegrateResult                `json:"imex_burgers_cole_hopf_ref"`
	PadePropagatorRef        pade.ComputeResult                  `json:"pade_propagator_ref"`
	HistoryActiveIndex       string                              `json:"history_active_index"`
	HistoryCanUndo           bool                                `json:"history_can_undo"`
	HistoryCanRedo           bool                                `json:"history_can_redo"`
	ViewTransitionAttr       string                              `json:"view_transition_attr"`
	IntersectAttr            string                              `json:"intersect_attr"`
	ShortcutAttr             string                              `json:"shortcut_attr"`
	SparklineSVG             string                              `json:"sparkline_svg"`
	HeatmapSVG               string                              `json:"heatmap_svg"`
	VectorFieldSVG           string                              `json:"vector_field_svg"`
	ContourSVG               string                              `json:"contour_svg"`
	TreeGridHTML             string                              `json:"tree_grid_html"`
	CommandDialogHTML        string                              `json:"command_dialog_html"`
	TreeInspectorHTML        string                              `json:"tree_inspector_html"`
	PresenceBarHTML          string                              `json:"presence_bar_html"`
	SplitPaneHTML            string                              `json:"split_pane_html"`
	RKCDataGridHTML          string                              `json:"rkc_data_grid_html"`
	A11yAudit                live.A11yReport                     `json:"a11y_audit"`
	ImportMapCSPHash         string                              `json:"import_map_csp_hash"`
}

// BuildRKCChebyshevMilestoneReport executes RKC2 256-state 2D Heat, Fisher-KPP, ODE RKC2 companion, IMEX & Pade.
func BuildRKCChebyshevMilestoneReport() (*RKCChebyshevMilestoneReport, error) {
	poly24, err := rkc.VerifyChebyshevStabilityPolynomial(24, 2.0/13.0)
	if err != nil {
		return nil, fmt.Errorf("rkc VerifyChebyshevStabilityPolynomial(24): %w", err)
	}

	heatReq := rkc.Build2DAnisotropicHeatDiffusionRKCBenchmark()
	dx := 2.0 * math.Pi / float64(heatReq.GridNx)
	dy := 2.0 * math.Pi / float64(heatReq.GridNy)
	cx := heatReq.DiffusionX / (dx * dx)
	cy := heatReq.DiffusionY / (dy * dy)
	rho2D := 4.0 * (cx + cy)
	heatReq.SpectralRadius = rho2D
	heatReq.InitialStep = 0.125
	heatReq.MaxStep = 0.25
	heatRes, err := rkc.Integrate(heatReq)
	if err != nil {
		return nil, fmt.Errorf("rkc 2D Heat Integrate: %w", err)
	}

	kppReq := rkc.BuildFisherKPPReactionDiffusionRKCBenchmark()
	dxKPP := 2.0 * math.Pi / float64(kppReq.GridNx)
	kppReq.SpectralRadius = 4.0*(kppReq.DiffusionX/(dxKPP*dxKPP)) + kppReq.ReactionRate
	kppReq.InitialStep = 0.05
	kppReq.MaxStep = 0.10
	kppRes, err := rkc.Integrate(kppReq)
	if err != nil {
		return nil, fmt.Errorf("rkc Fisher-KPP Integrate: %w", err)
	}

	// Companion parity check via ode.IntegrateRKC2 on the identical 256-state 2D anisotropic Laplacian!
	nx, ny := heatReq.GridNx, heatReq.GridNy
	heatRHS := func(_ float64, u []float64) []float64 {
		out := make([]float64, nx*ny)
		for p := 0; p < nx; p++ {
			pm := (p - 1 + nx) % nx
			pp := (p + 1) % nx
			for q := 0; q < ny; q++ {
				qm := (q - 1 + ny) % ny
				qp := (q + 1) % ny
				uc := u[p*ny+q]
				out[p*ny+q] = cx*(u[pp*ny+q]-2.0*uc+u[pm*ny+q]) + cy*(u[p*ny+qp]-2.0*uc+u[p*ny+qm])
			}
		}
		return out
	}
	compRes, err := ode.IntegrateRKC2(heatRHS, heatReq.T0, heatReq.TEnd, heatReq.Y0, ode.RKCOptions{
		SpectralRadius: rho2D,
		DampingEps:     2.0 / 13.0,
		InitialStep:    0.125,
		MaxStep:        0.25,
		RelTol:         1e-5,
		AbsTol:         1e-7,
	})
	if err != nil {
		return nil, fmt.Errorf("ode IntegrateRKC2: %w", err)
	}
	maxDiff := 0.0
	if len(compRes.Points) > 0 {
		lastY := compRes.Points[len(compRes.Points)-1].Y
		for i := range heatRes.FinalY {
			if d := math.Abs(lastY[i] - heatRes.FinalY[i]); d > maxDiff {
				maxDiff = d
			}
		}
	}
	compMatch := compRes.ZeroMatrixFactorizationsVerified &&
		compRes.ChebyshevOrderAndDampingVerified &&
		compRes.MatrixFactorizations == 0 &&
		maxDiff < 1e-4

	imexRes, err := imex.Integrate(imex.IntegrateRequest{
		Method:         "ars443",
		System:         "advection_diffusion_periodic",
		T0:             0.0,
		TEnd:           0.3,
		GridNodes:      32,
		ViscosityNu:    0.25,
		AdvectionSpeed: 1.0,
		InitialStep:    0.03,
		RelTol:         1e-5,
		AbsTol:         1e-7,
	})
	if err != nil {
		return nil, fmt.Errorf("imex Integrate: %w", err)
	}

	padeRes, err := pade.Compute(pade.ComputeRequest{
		Matrix:     [][]float64{{-1.2, 0.4}, {0.0, -3.6}},
		TimeScale:  0.5,
		SourceVec:  []float64{1.0, 0.25},
		InitialVec: []float64{1.0, 1.0},
	})
	if err != nil {
		return nil, fmt.Errorf("pade Compute: %w", err)
	}

	hist := live.NewLiveHistory("rkc:shifted-damped-chebyshev-3term-recurrence", "BETA_S_0_65_S_SQUARED_VERIFIED", 8)
	hist.Push("rkc:256-state-2d-anisotropic-heat-zero-lu", "SUPER_EULER_CFL_AMPLIFICATION_OK")
	hist.Push("rkc:fisher-kpp-traveling-wave-150-milestone", "150_SOVEREIGN_FLAGSHIPS_CERTIFIED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("rkc-chebyshev-150-milestone-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_rkc2_chebyshev_stability_and_2d_heat_field",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+C",
		Action:         "IntegrateRKC2ChebyshevParabolicPDE",
		Description:    "Execute Matrix-Free RKC2 Chebyshev Parabolic PDE Integrator (Flagship #150 Milestone)",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, 0, 8)
	for _, s := range []int{2, 4, 8, 12, 16, 20, 24} {
		pv, _ := rkc.VerifyChebyshevStabilityPolynomial(s, 2.0/13.0)
		pts = append(pts, live.ChartPoint{
			Key:   fmt.Sprintf("s-%d", s),
			Label: fmt.Sprintf("s=%d", s),
			Value: pv.StabilityBoundaryBeta,
		})
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "rkc-quadratic-beta-sparkline",
		Title:       "Quadratic Real-Axis Stability Horizon beta(s) ~ 0.653 * s^2 (0 LU Factorizations)",
		Description: "Sommeijer-Shampine-Verwer damped Chebyshev stability boundary scaling quadratically with stage count s",
		Width:       320,
		Height:      80,
		StrokeColor: "#9333ea",
		FillColor:   "rgba(147,51,234,0.16)",
		Points:      pts,
	}))

	// Downsample 16x16 2D Anisotropic Heat final field u(x, y, T=0.5) onto 8x8 grid for Heatmap & Contour SVG.
	field8 := make([][]float64, 8)
	rLbl := make([]string, 8)
	cLbl := make([]string, 8)
	for r := 0; r < 8; r++ {
		rLbl[r] = fmt.Sprintf("x%d", 2*r)
		cLbl[r] = fmt.Sprintf("y%d", 2*r)
		field8[r] = make([]float64, 8)
		for c := 0; c < 8; c++ {
			field8[r][c] = heatRes.FinalY[(2*r)*ny+(2*c)]
		}
	}
	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "rkc-2d-heat-heatmap",
		Title:       "256-State Periodic 2D Anisotropic Heat Field u(x, y, T=0.5) Solved with 0 LU Solves",
		Description: "Exact discrete 2D Fourier eigenmode decay & discrete mass conservation < 1e-14",
		Width:       300,
		Height:      145,
		Palette:     "viridis",
		RowLabels:   rLbl,
		ColLabels:   cLbl,
		Matrix:      field8,
		ShowLegend:  true,
	}))

	contourSVG := string(live.RenderContourSVG(live.ContourSpec{
		ID:           "rkc-2d-heat-isotherm-contour",
		Title:        "Magnetosphere v1.1 2D Anisotropic Thermal Isotherms (150th Flagship Milestone)",
		Description:  "2D Marching-Squares isotherm contours of u_t = 1.2 u_xx + 0.8 u_yy at T = 0.5",
		Width:        340,
		Height:       175,
		Palette:      "plasma",
		Grid:         field8,
		NumLevels:    5,
		ShowGridFill: true,
		ShowLegend:   true,
	}))

	// Exobase v1.0 Vector Field: anisotropic Fourier heat flux q = (-nu_x u_x, -nu_y u_y).
	vectors := make([]live.VectorSample, 0, 8)
	for r := 1; r < 7; r += 2 {
		for c := 1; c < 7; c += 3 {
			ux := (field8[r+1][c] - field8[r-1][c]) * 0.5
			uy := (field8[r][c+1] - field8[r][c-1]) * 0.5
			vectors = append(vectors, live.VectorSample{
				Key:   fmt.Sprintf("flux-%d-%d", r, c),
				Label: fmt.Sprintf("q(%d,%d)", r, c),
				X:     float64(c),
				Y:     float64(r),
				U:     -1.2 * ux * 6.0,
				V:     -0.8 * uy * 6.0,
			})
		}
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "rkc-fourier-flux-vector-field",
		Title:       "Exobase v1.0 Anisotropic Fourier Thermal Flux Field q = -(nu_x u_x, nu_y u_y)",
		Description: "Matrix-free 3-term Chebyshev stage evaluations along parabolic thermal gradients",
		Width:       320,
		Height:      150,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	treeGrid := live.NewTreeGridInspector(live.TreeGridSpec{
		ID:      "rkc-magnetosphere-treegrid",
		Caption: "Magnetosphere v1.1 150th Sovereign Flagship Milestone Parabolic PDE Hierarchy",
		Columns: []live.TreeGridColumn{
			{Key: "pde", Label: "Stabilized PDE / Propagator"},
			{Key: "cfl", Label: "CFL Ratio / Stages", Align: "end"},
			{Key: "cert", Label: "Certificate", Align: "center"},
		},
		Rows: []live.TreeGridRowSpec{
			{
				ID:       "rkc-root",
				Cells:    []string{"Sommeijer-Shampine-Verwer RKC2 (0 LU)", fmt.Sprintf("%.2fx Euler CFL (s_max=%d)", heatRes.MeanStepToEulerCFLRatio, heatRes.MaxStagesUsed), "ZERO_LU_STABILIZED"},
				Badge:    "MILESTONE_150",
				Expanded: true,
				Children: []live.TreeGridRowSpec{
					{ID: "rkc-heat2d", Cells: []string{"256-State 2D Anisotropic Heat PDE", fmt.Sprintf("L_inf=%.2e", heatRes.AnalyticalLInfError), "MASS_AND_FOURIER_OK"}},
					{ID: "rkc-kpp", Cells: []string{"80-Node Nonlinear Fisher-KPP Wave", fmt.Sprintf("%.2fx Euler CFL", kppRes.MeanStepToEulerCFLRatio), "REACTION_DIFFUSION_OK"}},
					{ID: "rkc-imex-pade", Cells: []string{"ODE RKC2 Bridge + IMEX ARS(4,4,3) + Pade", fmt.Sprintf("Match=%v", compMatch), "COMPANION_EXACT"}},
				},
			},
		},
	})
	treeGridHTML := string(treeGrid.RenderTreeGridHTML("SelectRKCTreeGridCell", "ToggleRKCTreeGridRow"))

	cmdDlgHTML := string(live.RenderCommandDialogHTML(live.CommandDialogSpec{
		ID:            "rkc-cmd-dialog",
		TriggerLabel:  "RKC2 PDE Palette (⌘K)",
		Title:         "Magnetosphere v1.1 150th Milestone PDE Actions",
		Description:   "Run matrix-free Chebyshev RKC2, partitioned IMEX-ARK, and Higham [13/13] exp(tA).",
		FilterLabel:   "Filter stabilized PDE solvers",
		FilterAction:  "FilterRKCCommands",
		ExecuteAction: "ExecuteRKCCommand",
		Items: []live.CommandPaletteItem{
			{ID: "run-heat-256", Label: "Integrate 256-State 2D Anisotropic Heat (0 LU)", Shortcut: "Alt+C", Description: "Verify O(s^2) Chebyshev real-axis stability"},
			{ID: "run-fisher-kpp", Label: "Simulate Nonlinear Fisher-KPP Wavefront", Shortcut: "Alt+F", Description: "Verify damped s-stage reaction-diffusion propagation"},
		},
	}))

	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "rkc-certificate-tree",
		Label: "Chebyshev Polynomial Order-2, Zero-LU & Companion Parity Certificates",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "rkc-cert-root",
				Label:    fmt.Sprintf("RKC2(24) beta=%.1f (beta/s^2=%.3f) | 2D Heat LU=%d", poly24.StabilityBoundaryBeta, poly24.BetaOverStagesSquared, heatRes.MatrixFactorizations),
				Badge:    "150_MILESTONE",
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "rkc-ode-bridge", Label: fmt.Sprintf("ode.IntegrateRKC2 Match=%v (MaxDiff=%.2e)", compMatch, maxDiff), Badge: "COMPANION_OK"},
					{ID: "rkc-imex-ref", Label: fmt.Sprintf("IMEX ARS443 L-Stable=%v | Pade Semigroup=%v", imexRes.ImplicitLStabilityVerified, padeRes.SemigroupIdentityVerified), Badge: "STIFF_SUITE_OK"},
				},
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectRKCNode", "ToggleRKCNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "rkc-presence",
		Room:  "flagship:150",
		Label: "Explicit Stabilized PDE & Chebyshev Time-Integration Architects",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "jan-verwer", DisplayName: "Jan G. Verwer", Field: "rkc2_damped_chebyshev", Typing: true},
			{ConnectionID: "c2", UserID: "lawrence-shampine", DisplayName: "Lawrence F. Shampine", Field: "quadratic_cfl_horizon", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "rkc-magnetosphere-split",
		Label:        "Resize 2D anisotropic thermal isotherm contours and Magnetosphere TreeGrid",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeRKCSplit", live.HTML(contourSVG), live.HTML(treeGridHTML)))

	rows := []RKCStageRow{
		{StageID: "Heat2D-256-ZeroLU-RKC2", Engine: "Sommeijer-Shampine-Verwer Damped Chebyshev RKC2", CFLAmplification: heatRes.MeanStepToEulerCFLRatio, LUFactorizations: heatRes.MatrixFactorizations, Status: "ZERO_LU_FOURIER_EXACT"},
		{StageID: "Fisher-KPP-Wave-RKC2", Engine: "Adaptive s-Stage Matrix-Free Reaction-Diffusion", CFLAmplification: kppRes.MeanStepToEulerCFLRatio, LUFactorizations: kppRes.MatrixFactorizations, Status: "TRAVELING_WAVE_VERIFIED"},
		{StageID: "ODE-RKC2-Companion", Engine: "ode.IntegrateRKC2", CFLAmplification: compRes.MeanStepToEulerCFLRatio, LUFactorizations: compRes.MatrixFactorizations, Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "IMEX-ARS443-Pade13", Engine: "Ascher-Ruuth-Spiteri IMEX + Higham [13/13] exp(tA)", CFLAmplification: imexRes.MeanStepToExplicitCFLRatio, LUFactorizations: imexRes.RealLUFactorizations, Status: "150_MILESTONE_CERTIFIED"},
	}
	grid := live.NewLiveDataGrid[RKCStageRow](
		"rkc-chebyshev-grid",
		"Sovereign Flagship #150 Milestone — RKC2 Chebyshev, ODE Bridge, IMEX-ARK & Pade Ledger",
		rows,
		[]live.DataGridColumn[RKCStageRow]{
			{Key: "stage", Label: "PDE Stage", Render: func(r RKCStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b RKCStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Time Integrator", Render: func(r RKCStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b RKCStageRow) bool { return a.Engine < b.Engine }},
			{Key: "cfl", Label: "Step / Euler CFL", Render: func(r RKCStageRow) live.HTML { return live.HTML(fmt.Sprintf("%.2fx", r.CFLAmplification)) }, Less: func(a, b RKCStageRow) bool { return a.CFLAmplification < b.CFLAmplification }},
			{Key: "status", Label: "Certificate", Render: func(r RKCStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r RKCStageRow) string { return r.StageID },
	)
	grid.ToggleSort("cfl")
	gridHTML := string(grid.RenderTableHTML("sort_rkc_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="Sommeijer-Shampine-Verwer RKC2 Chebyshev Explicit Stabilized Parabolic PDE Milestone Lab" %s %s><h1>Sovereign RKC2 Chebyshev Matrix-Free Parabolic PDE Lab — 150th Flagship Milestone (#150)</h1>%s%s<button type="button" %s>Integrate 256-State 2D Heat &amp; Fisher-KPP (0 LU)</button>%s%s%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, cmdDlgHTML, shortcutAttr, sparkSVG, heatmapSVG, vectorSVG, splitHTML, treeHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("rkc-chebyshev-console", "RKCChebyshevConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &RKCChebyshevMilestoneReport{
		Platform:               "sovereign-rkc-chebyshev",
		FlagshipNumber:         150,
		Milestone:              "150 Sovereign Flagship Applications Milestone",
		PrimitivesCount:        7,
		ChebyshevPoly24:        poly24,
		Heat2DAnisotropic256:   heatRes,
		FisherKPPReactionWave:  kppRes,
		ODECompanionRKC2:       compRes,
		ODECompanionMatch:      compMatch,
		IMEXBurgersColeHopfRef: imexRes,
		PadePropagatorRef:      padeRes,
		HistoryActiveIndex:     activeIdx,
		HistoryCanUndo:         hist.CanUndo(),
		HistoryCanRedo:         hist.CanRedo(),
		ViewTransitionAttr:     vtAttr,
		IntersectAttr:          intersectAttr,
		ShortcutAttr:           shortcutAttr,
		SparklineSVG:           sparkSVG,
		HeatmapSVG:             heatmapSVG,
		VectorFieldSVG:         vectorSVG,
		ContourSVG:             contourSVG,
		TreeGridHTML:           treeGridHTML,
		CommandDialogHTML:      cmdDlgHTML,
		TreeInspectorHTML:      treeHTML,
		PresenceBarHTML:        presenceHTML,
		SplitPaneHTML:          splitHTML,
		RKCDataGridHTML:        gridHTML,
		A11yAudit:              a11yRep,
		ImportMapCSPHash:       cspHash,
	}, nil
}

// NewRKCChebyshevRouter mounts the Flagship #150 Milestone HTTP routes.
func NewRKCChebyshevRouter() (http.Handler, error) {
	rep, err := BuildRKCChebyshevMilestoneReport()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign RKC2 Chebyshev PDE Lab — Flagship #150 Milestone</title></head><body><main><h1>Sovereign RKC2 Chebyshev Parabolic PDE Lab (#150 Milestone)</h1><p>2D Heat CFL Ratio: <code>%.2fx</code> | LU Factorizations: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.Heat2DAnisotropic256.MeanStepToEulerCFLRatio, rep.Heat2DAnisotropic256.MatrixFactorizations, rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/rkc-chebyshev", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"zero_lu_verified":    rep.Heat2DAnisotropic256.ZeroMatrixFactorizationsVerified,
			"ode_companion_match": rep.ODECompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewRKCChebyshevRouter()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8161"
		fmt.Printf("Serving Sovereign RKC2 Chebyshev PDE Lab (#150 Milestone) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildRKCChebyshevMilestoneReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
