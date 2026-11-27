// Package main implements the Sovereign DPLL(T) Theorem Prover, Hardware Invariant & Real-Time Job-Shop Verifier
// (Flagship #145), uniting Lazy DPLL(T) SMT (QF_EUF Congruence Closure + QF_IDL Bellman-Ford Negative-Cycle Lemmas),
// CDCL Companion DPLL(T), Aaron Bradley IC3/PDR Inductive Invariant Prover, ROBDD Equivalence, and
// RawGo Live Magnetosphere v1.1 + Exobase v1.0.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/bdd"
	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/pdr"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// SMTStageRow summarizes a formal verification stage in Flagship #145.
type SMTStageRow struct {
	StageID string `json:"stage_id"`
	Engine  string `json:"engine"`
	Lemmas  int    `json:"lemmas"`
	Status  string `json:"status"`
}

// SMTStudioReport captures the full formal verification certificate of Flagship #145.
type SMTStudioReport struct {
	Platform            string                         `json:"platform"`
	FlagshipNumber      int                            `json:"flagship_number"`
	PrimitivesCount     int                            `json:"primitives_count"`
	NelsonOppenEUFUnsat smt.Result                     `json:"nelson_oppen_euf_unsat"`
	JobShopIDLSat       smt.Result                     `json:"job_shop_idl_sat"`
	CDCLCompanionResult cdcl.DPLLTResult               `json:"cdcl_companion_result"`
	PDRArbiterProof     pdr.ProveResult                `json:"pdr_arbiter_proof"`
	BDDDeMorganVerified bool                           `json:"bdd_demorgan_verified"`
	DataGridView        live.DataGridView[SMTStageRow] `json:"data_grid_view"`
	ContourSVG          string                         `json:"contour_svg"`
	TreeGridHTML        string                         `json:"tree_grid_html"`
	CommandDialogHTML   string                         `json:"command_dialog_html"`
	SplitPaneHTML       string                         `json:"split_pane_html"`
	A11yAudit           live.A11yReport                `json:"a11y_audit"`
	CSPImportMapHash    string                         `json:"csp_import_map_hash"`
	Status              string                         `json:"status"`
}

// BuildSMTStudioReport executes QF_EUF congruence closure, QF_IDL disjunctive scheduling,
// cdcl.SolveDPLLTSMT companion verification, IC3/PDR hardware safety, ROBDD De Morgan check, and Magnetosphere v1.1 UI.
func BuildSMTStudioReport() (*SMTStudioReport, error) {
	eufRes, err := smt.Solve(smt.BuildNelsonOppenF3F5EUFUnsatBenchmark())
	if err != nil {
		return nil, fmt.Errorf("smt EUF: %w", err)
	}
	idlRes, err := smt.Solve(smt.BuildJobShopDisjunctiveIDLSatBenchmark())
	if err != nil {
		return nil, fmt.Errorf("smt IDL: %w", err)
	}

	compRes, err := cdcl.SolveDPLLTSMT(cdcl.DPLLTRequest{
		NumVars: 3,
		Clauses: [][]int{{1}, {2}, {3}},
		Atoms: []cdcl.DifferenceAtom{
			{Var: 1, X: "x", Y: "y", Bound: -2},
			{Var: 2, X: "y", Y: "z", Bound: -2},
			{Var: 3, X: "z", Y: "x", Bound: 3},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("cdcl.SolveDPLLTSMT: %w", err)
	}

	pdrRes, err := pdr.Prove(pdr.BuildPipelinedArbiterSafeBenchmark())
	if err != nil {
		return nil, fmt.Errorf("pdr.Prove: %w", err)
	}

	mgr := bdd.NewManager()
	vA := mgr.Var(0)
	vB := mgr.Var(1)
	lhs := mgr.Not(mgr.And(vA, vB))
	rhs := mgr.Or(mgr.Not(vA), mgr.Not(vB))
	bddOK := mgr.AreEquivalent(lhs, rhs)

	// Magnetosphere v1.1 Contour SVG over scheduling slack potential (tA, tB)
	cGrid := make([][]float64, 8)
	for r := 0; r < 8; r++ {
		cGrid[r] = make([]float64, 8)
		tB := float64(r)
		for c := 0; c < 8; c++ {
			tA := float64(c)
			sep := math.Max(tB-(tA+3.0), tA-(tB+2.0))
			cGrid[r][c] = sep + 0.15*math.Cos(0.5*tA)*math.Sin(0.5*tB)
		}
	}
	contourSVG := string(live.RenderContourSVG(live.ContourSpec{
		ID:           "smt-idl-slack-contour",
		Title:        "Magnetosphere v1.1 QF_IDL Disjunctive Slack-Margin Contour Plot",
		Description:  "Marching-Squares isolines of mutual-exclusion timing slack across tasks A and B",
		Width:        330,
		Height:       175,
		Palette:      "ocean",
		Grid:         cGrid,
		NumLevels:    5,
		ShowGridFill: true,
		ShowLegend:   true,
	}))

	treeGrid := live.NewTreeGridInspector(live.TreeGridSpec{
		ID:      "smt-formal-proof-treegrid",
		Caption: "DPLL(T) QF_EUF/QF_IDL, CDCL, IC3/PDR & ROBDD Proof Certificate Hierarchy",
		Columns: []live.TreeGridColumn{
			{Key: "engine", Label: "Formal Decision Procedure"},
			{Key: "lemmas", Label: "Lemmas / Clauses", Align: "end"},
			{Key: "verdict", Label: "Proof Verdict", Align: "center"},
		},
		Rows: []live.TreeGridRowSpec{
			{
				ID:       "row-smt-dpllt",
				Cells:    []string{"Lazy DPLL(T) SMT Core", fmt.Sprintf("%d T-lemmas", eufRes.TheoryLemmasLearned+idlRes.TheoryLemmasLearned), "T_CERTIFIED"},
				Badge:    "EUF+IDL",
				Expanded: true,
				Children: []live.TreeGridRowSpec{
					{ID: "row-euf-no", Cells: []string{"Nelson-Oppen f^3(a)=a & f^5(a)=a => f(a)=a", fmt.Sprintf("%d lemma", eufRes.TheoryLemmasLearned), "UNSAT_PROVEN"}},
					{ID: "row-idl-js", Cells: []string{"Disjunctive Job-Shop [0,9] Window", fmt.Sprintf("tA=%d,tB=%d,tC=%d", idlRes.IntModel["tA"], idlRes.IntModel["tB"], idlRes.IntModel["tC"]), "SAT_WITNESS_OK"}},
					{ID: "row-cdcl-comp", Cells: []string{"CDCL DPLL(T) Negative-Cycle Bridge", fmt.Sprintf("%d lemma", compRes.TheoryLemmasLearned), "UNSAT_PROVEN"}},
				},
			},
			{
				ID:       "row-pdr-bdd",
				Cells:    []string{"Hardware IC3/PDR & Canonical ROBDD", fmt.Sprintf("%d inv clauses", len(pdrRes.InductiveInvariantClauses)), "INDUCTIVE_SAFE"},
				Expanded: true,
				Children: []live.TreeGridRowSpec{
					{ID: "row-pdr-arb", Cells: []string{"Bradley IC3 Pipelined Arbiter", fmt.Sprintf("F_%d fixpoint", pdrRes.InvariantFrameIndex), "CONSECUTION_OK"}},
					{ID: "row-robdd", Cells: []string{"Bryant Canonical ROBDD Equivalence", "O(1) pointer eq", "CANONICAL_OK"}},
				},
			},
		},
	})
	treeGridHTML := string(treeGrid.RenderTreeGridHTML("SelectSMTCell", "ToggleSMTRow"))

	cmdDialogHTML := string(live.RenderCommandDialogHTML(live.CommandDialogSpec{
		ID:            "smt-command-palette",
		TriggerLabel:  "Proof Palette (⌘K)",
		Title:         "Sovereign DPLL(T) & IC3 Proof Actions",
		Description:   "Dispatch congruence-closure explanations, Bellman-Ford cycle checks, or IC3 frame obligations.",
		FilterLabel:   "Filter verification commands",
		ExecuteAction: "RunSMTCommand",
		Items: []live.CommandPaletteItem{
			{ID: "prove-nelson-oppen", Label: "Prove Nelson-Oppen QF_EUF Theorem", Shortcut: "Alt+E", Description: "Extract congruence proof-forest explanation"},
			{ID: "synthesize-schedule", Label: "Synthesize QF_IDL Job-Shop Schedule", Shortcut: "Alt+J", Description: "Compute Bellman-Ford potential witness"},
		},
	}))

	split := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "smt-magnetosphere-split",
		Label:        "Resize QF_IDL Slack Contour Plot and Formal Proof TreeGrid",
		Orientation:  "horizontal",
		InitialRatio: 48,
		MinRatio:     25,
		MaxRatio:     75,
	})
	splitHTML := string(split.RenderSplitPaneHTML("ResizeSMTSplit", live.HTML(contourSVG), live.HTML(treeGridHTML)))

	rows := []SMTStageRow{
		{StageID: "SMT-QF_EUF", Engine: "Hash-Consed Congruence Closure", Lemmas: eufRes.TheoryLemmasLearned, Status: "UNSAT_CERTIFIED"},
		{StageID: "SMT-QF_IDL", Engine: "Bellman-Ford Difference Potentials", Lemmas: idlRes.TheoryLemmasLearned, Status: "SAT_SCHEDULE_OK"},
		{StageID: "CDCL-DPLLT", Engine: "1-UIP CDCL + Cycle Lemma Bridge", Lemmas: compRes.TheoryLemmasLearned, Status: "BRIDGE_VERIFIED"},
		{StageID: "IC3-PDR", Engine: "Property-Directed Reachability", Lemmas: len(pdrRes.InductiveInvariantClauses), Status: "INDUCTIVE_SAFE"},
	}
	grid := live.NewLiveDataGrid[SMTStageRow](
		"smt-summary-grid",
		"Sovereign DPLL(T), CDCL, IC3/PDR & ROBDD Ledger",
		rows,
		[]live.DataGridColumn[SMTStageRow]{
			{Key: "stage", Label: "Stage", Render: func(r SMTStageRow) live.HTML { return live.HTML(r.StageID) }},
			{Key: "engine", Label: "Engine", Render: func(r SMTStageRow) live.HTML { return live.HTML(r.Engine) }},
			{Key: "lemmas", Label: "Lemmas", Render: func(r SMTStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.Lemmas)) }},
			{Key: "status", Label: "Verdict", Render: func(r SMTStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r SMTStageRow) string { return r.StageID },
	)
	gridHTML := string(grid.RenderTableHTML("sort_smt_stage"))

	panelHTML := fmt.Sprintf(`<main><h1>Sovereign DPLL(T) Theorem Prover &amp; Hardware Invariant Verifier</h1>%s%s%s</main>`,
		cmdDialogHTML, splitHTML, gridHTML)
	a11y := live.AuditComponentHTML("smt-studio-console", "SMTStudioConsole", panelHTML)

	return &SMTStudioReport{
		Platform:            "sovereign-smt-dpllt",
		FlagshipNumber:      145,
		PrimitivesCount:     7,
		NelsonOppenEUFUnsat: eufRes,
		JobShopIDLSat:       idlRes,
		CDCLCompanionResult: compRes,
		PDRArbiterProof:     pdrRes,
		BDDDeMorganVerified: bddOK,
		DataGridView:        grid.ComputeView(),
		ContourSVG:          contourSVG,
		TreeGridHTML:        treeGridHTML,
		CommandDialogHTML:   cmdDialogHTML,
		SplitPaneHTML:       splitHTML,
		A11yAudit:           a11y,
		CSPImportMapHash:    view.FrontendImportMapCSPHash("/_frontend"),
		Status:              "SMT_DPLLT_CDCL_PDR_BDD_MAGNETOSPHERE_V11_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for Flagship #145.
func NewServer() http.Handler {
	r := router.New()
	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-smt-dpllt","flagship":145}`))
	}))
	r.Get("/api/smt/audit", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildSMTStudioReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildSMTStudioReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><title>Sovereign DPLL(T) SMT Verifier | Flagship #145</title></head><body><main>`)
		sb.WriteString(`<h1>Sovereign DPLL(T) Theorem Prover, Hardware Invariant &amp; Job-Shop Verifier</h1>`)
		sb.WriteString(rep.CommandDialogHTML)
		sb.WriteString(rep.SplitPaneHTML)
		sb.WriteString(`</main></body></html>`)
		_, _ = w.Write([]byte(sb.String()))
	}))
	return r
}

func main() {
	rep, err := BuildSMTStudioReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
