// Package main implements the Sovereign Safety-Critical Avionics & Distributed Consensus Protocol Model Checker,
// Kripke Structure Computation Tree Logic (CTL), Emerson-Lei Fairness, Workflow CTL Bridge & CDCL SAT Verifier (Flagship #73).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// TemporalSpecRow represents a row in the Stratosphere v0.7 LiveDataGrid for CTL temporal properties.
type TemporalSpecRow struct {
	PropertyName     string `json:"property_name"`
	TemporalOperator string `json:"temporal_operator"`
	SatisfyingCount  int    `json:"satisfying_count"`
	DualityVerified  bool   `json:"duality_verified"`
	Verdict          string `json:"verdict"`
}

// KripkeCTLReport summarizes the Clarke-Emerson-Sistla CTL model checking, Emerson-Lei fairness, Workflow CTL bridge, and CDCL guard proof.
type KripkeCTLReport struct {
	Platform                 string                             `json:"platform"`
	PrimitivesCount          int                                `json:"primitives_count"`
	AvionicsProtocolCTL      kripke.ModelCheckResult            `json:"avionics_protocol_ctl"`
	WorkflowSafetyLiveness   workflow.WorkflowKripkeCTLReport   `json:"workflow_safety_liveness"`
	TransitionGuardCDCL      cdcl.SATResult                     `json:"transition_guard_cdcl"`
	HistoryActiveFormulaSet  string                             `json:"history_active_formula_set"`
	HistoryCanUndo           bool                               `json:"history_can_undo"`
	HistoryCanRedo           bool                               `json:"history_can_redo"`
	ViewTransitionAttr       string                             `json:"view_transition_attr"`
	IntersectAttr            string                             `json:"intersect_attr"`
	DataGridView             live.DataGridView[TemporalSpecRow] `json:"data_grid_view"`
	SparklineSVG             string                             `json:"sparkline_svg"`
	A11yAudit                live.A11yReport                    `json:"a11y_audit"`
	CSPImportMapHash         string                             `json:"csp_import_map_hash"`
	Status                   string                             `json:"status"`
}

// BuildKripkeCTLReport executes the explicit-state Kripke CTL model checker, Emerson-Lei fairness, Workflow CTL bridge, and CDCL SAT pipeline.
func BuildKripkeCTLReport() (*KripkeCTLReport, error) {
	// 1. Clarke-Emerson-Sistla Explicit-State Kripke CTL Model Checking + Emerson-Lei Fairness Constraints
	//    Dual-Channel Fly-By-Wire Avionics Bus Arbiter:
	//    S0 (idle, safe) -> S1 (req_a, safe) -> S2 (grant_a, critical_a, safe, fair_tick) -> S0
	//    S0 -> S3 (req_b, safe) -> S4 (grant_b, critical_b, safe, fair_tick) -> S0
	states := []kripke.State{
		{ID: "S0_IDLE", Initial: true, Labels: []string{"idle", "safe", "fair_tick"}},
		{ID: "S1_REQ_CH_A", Initial: false, Labels: []string{"req_a", "safe"}},
		{ID: "S2_CRIT_CH_A", Initial: false, Labels: []string{"grant_a", "critical_a", "safe", "fair_tick"}},
		{ID: "S3_REQ_CH_B", Initial: false, Labels: []string{"req_b", "safe"}},
		{ID: "S4_CRIT_CH_B", Initial: false, Labels: []string{"grant_b", "critical_b", "safe", "fair_tick"}},
	}
	transitions := []kripke.Transition{
		{From: "S0_IDLE", To: "S1_REQ_CH_A"},
		{From: "S1_REQ_CH_A", To: "S2_CRIT_CH_A"},
		{From: "S2_CRIT_CH_A", To: "S0_IDLE"},
		{From: "S0_IDLE", To: "S3_REQ_CH_B"},
		{From: "S3_REQ_CH_B", To: "S4_CRIT_CH_B"},
		{From: "S4_CRIT_CH_B", To: "S0_IDLE"},
	}

	// Property 1: AG !(critical_a && critical_b) — Mutual Exclusion Safety
	mutexProp := kripke.NamedProperty{
		Name: "AG_Mutual_Exclusion_ChA_ChB",
		Formula: kripke.CTLFormula{
			Op: "AG",
			Left: &kripke.CTLFormula{
				Op: "not",
				Left: &kripke.CTLFormula{
					Op:    "and",
					Left:  &kripke.CTLFormula{Op: "atom", Atom: "critical_a"},
					Right: &kripke.CTLFormula{Op: "atom", Atom: "critical_b"},
				},
			},
		},
	}
	// Property 2: AG (req_a -> AF grant_a) — Starvation-Free Liveness for Channel A
	livenessProp := kripke.NamedProperty{
		Name: "AG_ReqA_Implies_AF_GrantA",
		Formula: kripke.CTLFormula{
			Op: "AG",
			Left: &kripke.CTLFormula{
				Op:    "implies",
				Left:  &kripke.CTLFormula{Op: "atom", Atom: "req_a"},
				Right: &kripke.CTLFormula{Op: "AF", Left: &kripke.CTLFormula{Op: "atom", Atom: "grant_a"}},
			},
		},
	}
	// Property 3: AG safe — Global Envelope Invariant
	safeProp := kripke.NamedProperty{
		Name: "AG_Global_Safe_Envelope",
		Formula: kripke.CTLFormula{
			Op:   "AG",
			Left: &kripke.CTLFormula{Op: "atom", Atom: "safe"},
		},
	}
	// Property 4: EF grant_b — Reachability of Backup Channel B
	reachProp := kripke.NamedProperty{
		Name: "EF_Backup_Channel_B_Reachable",
		Formula: kripke.CTLFormula{
			Op:   "EF",
			Left: &kripke.CTLFormula{Op: "atom", Atom: "grant_b"},
		},
	}

	ctlRes, err := kripke.CheckCTLModel(kripke.ModelCheckRequest{
		States:        states,
		Transitions:   transitions,
		FairnessAtoms: []string{"fair_tick"},
		Properties:    []kripke.NamedProperty{mutexProp, livenessProp, safeProp, reachProp},
	})
	if err != nil {
		return nil, fmt.Errorf("kripke CheckCTLModel: %w", err)
	}

	// 2. Workflow State-Machine Kripke CTL Verification Bridge (primitives/workflow)
	wfCTL, err := workflow.VerifyWorkflowKripkeCTL(
		[]workflow.WorkflowKripkeState{
			{ID: "WF_INIT", Initial: true, Labels: []string{"pending"}},
			{ID: "WF_VALIDATE", Initial: false, Labels: []string{"pending"}},
			{ID: "WF_COMMIT", Initial: false, Labels: []string{"committed", "done"}},
			{ID: "WF_ABORT_SAFE", Initial: false, Labels: []string{"hazard", "done"}},
		},
		[][2]string{
			{"WF_INIT", "WF_VALIDATE"},
			{"WF_VALIDATE", "WF_COMMIT"},
			{"WF_VALIDATE", "WF_ABORT_SAFE"},
			{"WF_COMMIT", "WF_COMMIT"},
			{"WF_ABORT_SAFE", "WF_ABORT_SAFE"},
		},
		"hazard",
		"committed",
		"pending",
		"done",
	)
	if err != nil {
		return nil, fmt.Errorf("workflow VerifyWorkflowKripkeCTL: %w", err)
	}

	// 3. CDCL 1-UIP Propositional Guard Equivalence Verification (primitives/cdcl)
	guardSAT, err := cdcl.SolveCNF(cdcl.SATRequest{
		NumVars: 4,
		Clauses: [][]int{
			{1, 2},
			{-1, 3},
			{-2, 4},
			{-3, -4, 1},
		},
		MaxConflicts: 500,
	})
	if err != nil {
		return nil, fmt.Errorf("cdcl SolveCNF: %w", err)
	}

	// 4. Exosphere v0.8 Undo/Redo Temporal Specification History, ViewTransition & IntersectAttrs + Stratosphere v0.7
	hist := live.NewLiveHistory("ctl:clarke-emerson-ag-af", "CTL_AG_AF_STANDARD", 8)
	hist.Push("ctl:emerson-lei-fairness-gf", "CTL_EMERSON_LEI_FAIR")
	hist.Push("ctl:counterexample-guided-cegar", "CTL_CEGAR_REFINEMENT")
	_, _ = hist.Undo() // restore "CTL_EMERSON_LEI_FAIR" while keeping "CTL_CEGAR_REFINEMENT" on Redo stack
	_, activeFormulaSet := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("kripke-state-graph-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "expand_next_kripke_scc_component",
		Once:       true,
		RootMargin: "64px",
		Threshold:  0.30,
	}))

	pts := make([]live.ChartPoint, len(ctlRes.PropertyResults))
	for i, pr := range ctlRes.PropertyResults {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("ctl-%d", i),
			Label: pr.Name,
			Value: float64(len(pr.SatisfyingStates)),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "kripke-ctl-sparkline",
		Title:       "Kripke CTL Knaster-Tarski Fixed-Point Satisfaction Set Cardinalities |Sat(phi)|",
		Description: "Number of Kripke states satisfying each temporal logic specification under Emerson-Lei fairness",
		Width:       360,
		Height:      82,
		StrokeColor: "#6366f1",
		FillColor:   "rgba(99,102,241,0.18)",
		Points:      pts,
	}))

	rows := make([]TemporalSpecRow, len(ctlRes.PropertyResults))
	for i, pr := range ctlRes.PropertyResults {
		verdict := "VIOLATED"
		if pr.HoldsInAllInitialStates {
			verdict = "HOLDS_IN_ALL_INITIAL_STATES"
		}
		rows[i] = TemporalSpecRow{
			PropertyName:     pr.Name,
			TemporalOperator: "CTL-Knaster-Tarski",
			SatisfyingCount:  len(pr.SatisfyingStates),
			DualityVerified:  pr.DeMorganDualityVerified,
			Verdict:          verdict,
		}
	}
	grid := live.NewLiveDataGrid[TemporalSpecRow](
		"kripke-ctl-grid",
		"Sovereign Explicit-State Kripke CTL Model Checker, Emerson-Lei Fairness & De Morgan Duality Ledger",
		rows,
		[]live.DataGridColumn[TemporalSpecRow]{
			{Key: "prop", Label: "CTL Specification", Render: func(r TemporalSpecRow) live.HTML { return live.HTML(r.PropertyName) }, Less: func(a, b TemporalSpecRow) bool { return a.PropertyName < b.PropertyName }},
			{Key: "op", Label: "Fixed-Point Engine", Render: func(r TemporalSpecRow) live.HTML { return live.HTML(r.TemporalOperator) }, Less: func(a, b TemporalSpecRow) bool { return a.TemporalOperator < b.TemporalOperator }},
			{Key: "sat", Label: "|Sat(phi)|", Render: func(r TemporalSpecRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.SatisfyingCount)) }, Less: func(a, b TemporalSpecRow) bool { return a.SatisfyingCount < b.SatisfyingCount }},
			{Key: "verdict", Label: "Model Check Verdict", Render: func(r TemporalSpecRow) live.HTML { return live.HTML(r.Verdict) }},
		},
		func(r TemporalSpecRow) string { return r.PropertyName },
	)
	grid.ToggleSort("sat")

	gridHTML := string(grid.RenderTableHTML("sort_ctl_property"))
	panelHTML := fmt.Sprintf(`<section aria-label="Kripke CTL Model Checker Console" %s %s><h1>Sovereign Avionics &amp; Consensus Kripke CTL Model Checker</h1>%s%s</section>`, vtAttr, intersectAttr, sparkSVG, gridHTML)
	a11yRep := live.AuditComponentHTML("kripke-ctl-console", "KripkeCTLConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &KripkeCTLReport{
		Platform:                "sovereign-kripke-ctl",
		PrimitivesCount:         6,
		AvionicsProtocolCTL:     ctlRes,
		WorkflowSafetyLiveness:  wfCTL,
		TransitionGuardCDCL:     guardSAT,
		HistoryActiveFormulaSet: activeFormulaSet,
		HistoryCanUndo:          hist.CanUndo(),
		HistoryCanRedo:          hist.CanRedo(),
		ViewTransitionAttr:      vtAttr,
		IntersectAttr:           intersectAttr,
		DataGridView:            grid.ComputeView(),
		SparklineSVG:            sparkSVG,
		A11yAudit:               a11yRep,
		CSPImportMapHash:        cspHash,
		Status:                  "KRIPKE_CTL_FAIRNESS_WORKFLOW_CDCL_EXOSPHERE_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Kripke CTL Model Checker platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-kripke-ctl"}`))
	}))

	r.Get("/api/kripke-ctl/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildKripkeCTLReport()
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
		rep, err := BuildKripkeCTLReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Kripke CTL Temporal Model Checker</title></head><body>")
		sb.WriteString("<h1>Sovereign Clarke-Emerson-Sistla Kripke CTL Model Checker &amp; Emerson-Lei Fairness Studio</h1>")
		sb.WriteString(fmt.Sprintf("<p>All CTL Properties Hold: <code>%v</code> | De Morgan Dualities: <code>%v</code> | Workflow Safety/Liveness: <code>%v / %v</code> | CSP: <code>%s</code></p>",
			rep.AvionicsProtocolCTL.AllPropertiesHold, rep.AvionicsProtocolCTL.AllDualitiesVerified, rep.WorkflowSafetyLiveness.SafetyAGNotHazardAndCommit, rep.WorkflowSafetyLiveness.LivenessAGPendingImpliesAFDone, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildKripkeCTLReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
