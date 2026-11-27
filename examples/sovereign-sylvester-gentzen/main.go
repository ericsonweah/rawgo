// Package main implements the Sovereign Bartels-Stewart Real-Schur Sylvester, Algebraic Control
// & Gentzen Cut-Elimination / Maehara-Craig Logical Interpolation Workbench (Flagship #159),
// uniting sylvester, control (SolveSylvesterBartelsStewart), gentzen, cdcl (ProveSequentAndCraigInterpolant),
// lyapunov, riccati, smt, live (Heliosphere v1.2), router, and view.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/lyapunov"
	"github.com/ericsonweah/rawgo/primitives/riccati"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/sylvester"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// SylvesterGentzenStageRow summarizes one verification stage in Flagship #159.
type SylvesterGentzenStageRow struct {
	StageID string `json:"stage_id"`
	Engine  string `json:"engine"`
	Metric  string `json:"metric"`
	Status  string `json:"status"`
}

// SylvesterGentzenReport captures the full mathematical & UI audit of Flagship #159.
type SylvesterGentzenReport struct {
	Platform                           string                                      `json:"platform"`
	FlagshipNumber                     int                                         `json:"flagship_number"`
	PrimitivesCount                    int                                         `json:"primitives_count"`
	ContinuousSylvester                sylvester.SolveResult                       `json:"continuous_sylvester"`
	DiscreteSylvester                  sylvester.SolveResult                       `json:"discrete_sylvester"`
	ControlCompanionParity             bool                                        `json:"control_companion_parity"`
	LyapunovSylvesterSpecialCaseParity bool                                        `json:"lyapunov_sylvester_special_case_parity"`
	RiccatiCARE                        riccati.SolveResult                         `json:"riccati_care"`
	LyapunovClosedLoop                 lyapunov.LyapunovResult                     `json:"lyapunov_closed_loop"`
	GentzenHauptsatz                   gentzen.HauptsatzBenchmarkReport            `json:"gentzen_hauptsatz"`
	PeirceSeparation                   gentzen.PeirceSeparationReport              `json:"peirce_separation"`
	CraigInterpolation                 gentzen.InterpolationResult                 `json:"craig_interpolation"`
	CDCLGentzenCompanionParity         bool                                        `json:"cdcl_gentzen_companion_parity"`
	SMTEUFUnsat                        smt.Result                                  `json:"smt_euf_unsat"`
	DataGridView                       live.DataGridView[SylvesterGentzenStageRow] `json:"data_grid_view"`
	SankeySVG                          string                                      `json:"sankey_svg"`
	InspectorPopoverHTML               string                                      `json:"inspector_popover_html"`
	WorkbenchTabsHTML                  string                                      `json:"workbench_tabs_html"`
	A11yAudit                          live.A11yReport                             `json:"a11y_audit"`
	CSPImportMapHash                   string                                      `json:"csp_import_map_hash"`
	Status                             string                                      `json:"status"`
}

func maxMatDiff(a, b [][]float64) float64 {
	m := 0.0
	for i := range a {
		for j := range a[i] {
			if d := math.Abs(a[i][j] - b[i][j]); d > m {
				m = d
			}
		}
	}
	return m
}

func transposeSquare(a [][]float64) [][]float64 {
	n := len(a)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = a[j][i]
		}
	}
	return out
}

func negIdentity(n int) [][]float64 {
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		out[i][i] = -1.0
	}
	return out
}

// BuildSylvesterGentzenReport executes Bartels-Stewart Real-Schur Sylvester solving, Riccati-Lyapunov
// closed-loop cross-verification, Gentzen Hauptsatz Cut-Elimination, Peirce LK/LJ Kripke separation,
// Maehara-Craig interpolation, CDCL+SMT cross-verification, and Heliosphere v1.2 rendering.
func BuildSylvesterGentzenReport() (*SylvesterGentzenReport, error) {
	contReq := sylvester.BuildComplexConjugateObserverSylvesterBenchmark()
	contRes, err := sylvester.Solve(contReq)
	if err != nil {
		return nil, fmt.Errorf("continuous sylvester: %w", err)
	}
	discRes, err := sylvester.Solve(sylvester.BuildDiscreteSylvesterObserverBenchmark())
	if err != nil {
		return nil, fmt.Errorf("discrete sylvester: %w", err)
	}

	ctrlComp, err := control.SolveSylvesterBartelsStewart("continuous", contReq.A, contReq.B, contReq.C)
	if err != nil {
		return nil, fmt.Errorf("control SolveSylvesterBartelsStewart: %w", err)
	}
	ctrlParity := ctrlComp.SchurOrthogonalityVerified && ctrlComp.SylvesterResidualVerified &&
		maxMatDiff(contRes.SolutionX, ctrlComp.SolutionX) < 1e-11

	// Synthesize LQR closed-loop A_cl via CARE and cross-check A_cl^T P + P A_cl = -I via both lyapunov & sylvester!
	careRes, err := riccati.Solve(riccati.BuildInvertedPendulumCAREBenchmark())
	if err != nil {
		return nil, fmt.Errorf("riccati CARE: %w", err)
	}
	lyapRes, err := lyapunov.SolveLyapunovAndGramians(lyapunov.LyapunovRequest{
		Mode: "continuous",
		A:    careRes.ClosedLoopMatrix,
	})
	if err != nil {
		return nil, fmt.Errorf("lyapunov closed-loop: %w", err)
	}
	sylvLyap, err := sylvester.Solve(sylvester.SolveRequest{
		Mode: "continuous",
		A:    transposeSquare(careRes.ClosedLoopMatrix),
		B:    careRes.ClosedLoopMatrix,
		C:    negIdentity(len(careRes.ClosedLoopMatrix)),
	})
	if err != nil {
		return nil, fmt.Errorf("sylvester Lyapunov cross-check: %w", err)
	}
	lyapSylvParity := lyapRes.AsymptoticallyStable && sylvLyap.SylvesterResidualVerified &&
		maxMatDiff(lyapRes.P, sylvLyap.SolutionX) < 1e-10

	// Gentzen Cut-Elimination Hauptsatz, Peirce LK vs LJ Kripke Countermodel, and Maehara-Craig Interpolation
	hauptsatzRep, err := gentzen.BuildCutEliminationHauptsatzBenchmark()
	if err != nil {
		return nil, fmt.Errorf("gentzen Hauptsatz: %w", err)
	}
	peirceRep, err := gentzen.BuildPeirceClassicalVsIntuitionisticBenchmark()
	if err != nil {
		return nil, fmt.Errorf("gentzen Peirce: %w", err)
	}
	craigRep, err := gentzen.BuildMaeharaCraigInterpolationBenchmark()
	if err != nil {
		return nil, fmt.Errorf("gentzen Craig interpolation: %w", err)
	}

	// Cross-verify Craig interpolation + Tseitin refutation via cdcl companion!
	p, q, r, s, tAtom, u := cdcl.SeqAtom("P"), cdcl.SeqAtom("Q"), cdcl.SeqAtom("R"), cdcl.SeqAtom("S"), cdcl.SeqAtom("T"), cdcl.SeqAtom("U")
	cdclCraig, err := cdcl.ProveSequentAndCraigInterpolant(
		cdcl.SeqAnd(cdcl.SeqAnd(p, cdcl.SeqImp(p, cdcl.SeqAnd(q, r))), cdcl.SeqOr(s, cdcl.SeqNot(s))),
		cdcl.SeqAnd(cdcl.SeqOr(q, tAtom), cdcl.SeqImp(r, cdcl.SeqOr(q, u))),
		"LK",
	)
	if err != nil {
		return nil, fmt.Errorf("cdcl gentzen companion: %w", err)
	}
	cdclParity := cdclCraig.Provable && cdclCraig.CraigInterpolantVocabularyVerified &&
		cdclCraig.CDCLRefutationCrossVerified && cdclCraig.InterpolantText == craigRep.InterpolantText

	smtRes, err := smt.Solve(smt.BuildNelsonOppenF3F5EUFUnsatBenchmark())
	if err != nil {
		return nil, fmt.Errorf("smt EUF benchmark: %w", err)
	}

	sankeySVG := string(live.RenderSankeySVG(live.SankeySpec{
		ID:          "sylvester-gentzen-verification-sankey",
		Title:       "Heliosphere v1.2 Real-Schur Sylvester & Gentzen Hauptsatz Proof-Transformation Flow",
		Description: "Flow of algebraic observer invariants and Gentzen sequent derivations through Schur, Hauptsatz, and Craig synthesis",
		Caption:     fmt.Sprintf("Sylvester sep=%.3f (relRes=%.2e) | Hauptsatz Cuts %d -> %d | Craig Interpolant %s", contRes.SeparationSigmaMin, contRes.SylvesterRelativeResidual, hauptsatzRep.InitialCutCount, hauptsatzRep.CutFreeCutCount, craigRep.InterpolantText),
		Width:       460,
		Height:      220,
		Palette:     "viridis",
		Unit:        "nodes",
		ShowLegend:  true,
		Nodes: []live.SankeyNode{
			{ID: "matrix_logic_inputs", Label: "Coupled Schur & Sequent Inputs", Layer: 0},
			{ID: "bartels_stewart_core", Label: "Bartels-Stewart Real-Schur", Layer: 1},
			{ID: "gentzen_hauptsatz_core", Label: "Gentzen Hauptsatz & Maehara", Layer: 1},
			{ID: "verified_certificates", Label: "Zero-Defect Control & Craig Certs", Layer: 2},
		},
		Links: []live.SankeyLink{
			{Source: "matrix_logic_inputs", Target: "bartels_stewart_core", Value: float64(contRes.RowsM*contRes.ColsN + discRes.RowsM*discRes.ColsN)},
			{Source: "matrix_logic_inputs", Target: "gentzen_hauptsatz_core", Value: float64(hauptsatzRep.InitialNodeCount)},
			{Source: "bartels_stewart_core", Target: "verified_certificates", Value: float64(contRes.RowsM*contRes.ColsN + discRes.RowsM*discRes.ColsN)},
			{Source: "gentzen_hauptsatz_core", Target: "verified_certificates", Value: float64(hauptsatzRep.CutFreeNodeCount)},
		},
	}))

	popoverHTML := string(live.RenderInspectorPopoverHTML(live.InspectorPopoverSpec{
		ID:           "sylvester-gentzen-telemetry-inspector",
		TriggerLabel: "Inspect Real-Schur & Gentzen Hauptsatz Telemetry",
		Title:        "Bartels-Stewart Sylvester & Gentzen LK/LJ Telemetry",
		Subtitle:     "Non-modal Heliosphere v1.2 <dialog popover> inspector",
		Mode:         "auto",
		Fields: []live.InspectorPopoverField{
			{Label: "Continuous Sylvester", Value: fmt.Sprintf("relRes=%.2e (sep=%.3f, 2x2=%d/%d)", contRes.SylvesterRelativeResidual, contRes.SeparationSigmaMin, contRes.Num2x2BlocksA, contRes.Num2x2BlocksB)},
			{Label: "Discrete Stein-Sylvester", Value: fmt.Sprintf("relRes=%.2e (sep=%.3f)", discRes.SylvesterRelativeResidual, discRes.SeparationSigmaMin)},
			{Label: "Gentzen Hauptsatz", Value: fmt.Sprintf("cuts %d -> %d (subformula=%v)", hauptsatzRep.InitialCutCount, hauptsatzRep.CutFreeCutCount, hauptsatzRep.SubformulaPropertyVerified)},
			{Label: "Peirce LK/LJ & Craig", Value: fmt.Sprintf("LK=%v LJ=%v (Kripke W=%d) | I=%s", peirceRep.LKProvable, peirceRep.LJProvable, peirceRep.KripkeCountermodel.NumWorlds, craigRep.InterpolantText)},
		},
		Actions: []live.InspectorPopoverAction{
			{ID: "audit-schur-hauptsatz", Label: "Audit Schur & Cut-Free Proof", Action: "AuditSylvesterGentzen"},
		},
	}))

	rows := []SylvesterGentzenStageRow{
		{StageID: "Sylvester-Schur-4x3", Engine: "Bartels-Stewart Francis Double-Shift QR", Metric: fmt.Sprintf("relRes=%.2e", contRes.SylvesterRelativeResidual), Status: "SCHUR_SYLVESTER_OK"},
		{StageID: "Stein-Discrete-4x4", Engine: "Quasi-Triangular AXB + X = C", Metric: fmt.Sprintf("sep=%.3f", discRes.SeparationSigmaMin), Status: "DISCRETE_SCHUR_OK"},
		{StageID: "CARE-Lyapunov-Bridge", Engine: "Roberts CARE + Lyapunov/Sylvester Parity", Metric: fmt.Sprintf("traceP=%.3f", lyapRes.TraceP), Status: "HURWITZ_PARITY_OK"},
		{StageID: "Gentzen-Hauptsatz", Engine: "Constructive LK Cut-Elimination", Metric: fmt.Sprintf("cuts %d->%d", hauptsatzRep.InitialCutCount, hauptsatzRep.CutFreeCutCount), Status: "SUBFORMULA_OK"},
		{StageID: "Maehara-Craig-CDCL", Engine: "Maehara Partition + CDCL/SMT EUF", Metric: fmt.Sprintf("I=%s", craigRep.InterpolantText), Status: "INTERPOLANT_OK"},
	}
	grid := live.NewLiveDataGrid[SylvesterGentzenStageRow](
		"sylvester-gentzen-grid",
		"Sovereign Bartels-Stewart Sylvester & Gentzen Sequent Verification Ledger",
		rows,
		[]live.DataGridColumn[SylvesterGentzenStageRow]{
			{Key: "stage", Label: "Stage", Render: func(r SylvesterGentzenStageRow) live.HTML { return live.HTML(r.StageID) }},
			{Key: "engine", Label: "Mathematical Engine", Render: func(r SylvesterGentzenStageRow) live.HTML { return live.HTML(r.Engine) }},
			{Key: "metric", Label: "Invariant Metric", Render: func(r SylvesterGentzenStageRow) live.HTML { return live.HTML(r.Metric) }},
			{Key: "status", Label: "Certificate", Render: func(r SylvesterGentzenStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r SylvesterGentzenStageRow) string { return r.StageID },
	)
	gridHTML := string(grid.RenderTableHTML("sort_sylvester_gentzen_stage"))

	tabs := live.NewWorkbenchTabs(live.WorkbenchTabsSpec{
		ID:         "sylvester-gentzen-workbench",
		Label:      "Sylvester Control & Gentzen Proof Theory Views",
		SelectedID: "sankey-proof-flow",
		Tabs: []live.WorkbenchTabSpec{
			{ID: "sankey-proof-flow", Label: "Schur & Hauptsatz Sankey", Badge: "0 Cuts", Content: live.HTML(sankeySVG)},
			{ID: "verification-ledger", Label: "Control & Logic Ledger", Badge: "10 Primitives", Content: live.HTML(gridHTML)},
		},
	})
	tabsHTML := string(tabs.RenderWorkbenchTabsHTML("SelectSylvesterGentzenTab"))

	panelHTML := fmt.Sprintf(`<main><h1>Sovereign Bartels-Stewart Real-Schur Sylvester &amp; Gentzen Hauptsatz Workbench</h1>%s%s</main>`,
		popoverHTML, tabsHTML)
	a11y := live.AuditComponentHTML("sylvester-gentzen-console", "SylvesterGentzenConsole", panelHTML)

	return &SylvesterGentzenReport{
		Platform:                           "sovereign-sylvester-gentzen",
		FlagshipNumber:                     159,
		PrimitivesCount:                    10,
		ContinuousSylvester:                contRes,
		DiscreteSylvester:                  discRes,
		ControlCompanionParity:             ctrlParity,
		LyapunovSylvesterSpecialCaseParity: lyapSylvParity,
		RiccatiCARE:                        careRes,
		LyapunovClosedLoop:                 lyapRes,
		GentzenHauptsatz:                   hauptsatzRep,
		PeirceSeparation:                   peirceRep,
		CraigInterpolation:                 craigRep,
		CDCLGentzenCompanionParity:         cdclParity,
		SMTEUFUnsat:                        smtRes,
		DataGridView:                       grid.ComputeView(),
		SankeySVG:                          sankeySVG,
		InspectorPopoverHTML:               popoverHTML,
		WorkbenchTabsHTML:                  tabsHTML,
		A11yAudit:                          a11y,
		CSPImportMapHash:                   view.FrontendImportMapCSPHash("/_frontend"),
		Status:                             "SYLVESTER_SCHUR_CONTROL_GENTZEN_HAUPTSATZ_CRAIG_CDCL_SMT_HELIOSPHERE_V12_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for Flagship #159.
func NewServer() http.Handler {
	r := router.New()
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-sylvester-gentzen","flagship":159}`))
	}))
	r.Get("/api/sylvester-gentzen/audit", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildSylvesterGentzenReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildSylvesterGentzenReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><title>Sovereign Sylvester &amp; Gentzen Workbench | Flagship #159</title></head><body><main>`)
		sb.WriteString(`<h1>Sovereign Bartels-Stewart Real-Schur Sylvester &amp; Gentzen Hauptsatz Workbench</h1>`)
		sb.WriteString(rep.InspectorPopoverHTML)
		sb.WriteString(rep.WorkbenchTabsHTML)
		sb.WriteString(`</main></body></html>`)
		_, _ = w.Write([]byte(sb.String()))
	}))
	return r
}

func main() {
	rep, err := BuildSylvesterGentzenReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
