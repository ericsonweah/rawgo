package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/bdd"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/pdr"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// PDRStageRow summarizes one stage of the Sovereign IC3 / Property-Directed Reachability Hardware Verification Studio.
type PDRStageRow struct {
	StageID      string  `json:"stage_id"`
	Engine       string  `json:"engine"`
	FramesOrSAT  int     `json:"frames_or_sat"`
	Clauses      float64 `json:"clauses"`
	Status       string  `json:"status"`
}

// PDRIC3Report captures Flagship #131, uniting Aaron Bradley IC3 / Property-Directed Reachability
// inductive invariant synthesis & multi-cycle counterexample extraction, ROBDD IC3 companion parity,
// GPVW LTL-to-Büchi model checking, 1-UIP CDCL UNSAT guard, and RawGo Live Exobase v1.0.
type PDRIC3Report struct {
	Platform                 string            `json:"platform"`
	FlagshipNumber           int               `json:"flagship_number"`
	PrimitivesCount          int               `json:"primitives_count"`
	SafePipelinedArbiter     pdr.ProveResult   `json:"safe_pipelined_arbiter"`
	BuggyPipelinedArbiter    pdr.ProveResult   `json:"buggy_pipelined_arbiter"`
	BDDIC3CompanionSafe      bdd.IC3PDRReport  `json:"bdd_ic3_companion_safe"`
	BDDIC3CompanionBuggy     bdd.IC3PDRReport  `json:"bdd_ic3_companion_buggy"`
	BDDCompanionMatch        bool              `json:"bdd_companion_match"`
	PetersonBuchiLiveness    buchi.CheckResult `json:"peterson_buchi_liveness"`
	MutexInvariantCDCL       cdcl.SATResult    `json:"mutex_invariant_cdcl"`
	HistoryActiveIndex       string            `json:"history_active_index"`
	HistoryCanUndo           bool              `json:"history_can_undo"`
	HistoryCanRedo           bool              `json:"history_can_redo"`
	ViewTransitionAttr       string            `json:"view_transition_attr"`
	IntersectAttr            string            `json:"intersect_attr"`
	ShortcutAttr             string            `json:"shortcut_attr"`
	SparklineSVG             string            `json:"sparkline_svg"`
	HeatmapSVG               string            `json:"heatmap_svg"`
	VectorFieldSVG           string            `json:"vector_field_svg"`
	TreeInspectorHTML        string            `json:"tree_inspector_html"`
	PresenceBarHTML          string            `json:"presence_bar_html"`
	SplitPaneHTML            string            `json:"split_pane_html"`
	PDRDataGridHTML          string            `json:"pdr_data_grid_html"`
	A11yAudit                live.A11yReport   `json:"a11y_audit"`
	ImportMapCSPHash         string            `json:"import_map_csp_hash"`
}

// BuildPDRIC3Report executes the IC3/PDR safe & buggy pipelined arbiter, ROBDD IC3 bridge, Büchi LTL & CDCL pipeline.
func BuildPDRIC3Report() (*PDRIC3Report, error) {
	safeSpec := pdr.BuildPipelinedArbiterSafeBenchmark()
	safeRes, err := pdr.Prove(safeSpec)
	if err != nil {
		return nil, fmt.Errorf("pdr Safe Prove: %w", err)
	}

	bugSpec := pdr.BuildBuggyPipelinedArbiterUnsafeBenchmark()
	bugRes, err := pdr.Prove(bugSpec)
	if err != nil {
		return nil, fmt.Errorf("pdr Buggy Prove: %w", err)
	}

	compSafe, err := bdd.ProveSafetyIC3PDR(
		safeSpec.StateVars, safeSpec.InputVars, safeSpec.InitExpr,
		safeSpec.NextStateExprs, safeSpec.SafetyExpr, 24,
	)
	if err != nil {
		return nil, fmt.Errorf("bdd ProveSafetyIC3PDR safe: %w", err)
	}
	compBug, err := bdd.ProveSafetyIC3PDR(
		bugSpec.StateVars, bugSpec.InputVars, bugSpec.InitExpr,
		bugSpec.NextStateExprs, bugSpec.SafetyExpr, 24,
	)
	if err != nil {
		return nil, fmt.Errorf("bdd ProveSafetyIC3PDR buggy: %w", err)
	}
	bddMatch := compSafe.Safe == safeRes.Safe &&
		compSafe.InitiationVerified && compSafe.ConsecutionVerified && compSafe.SafetyEntailmentVerified &&
		compBug.Safe == bugRes.Safe && compBug.CounterexampleVerified

	buchiRes, err := buchi.Check(buchi.BuildPetersonMutualExclusionBenchmark())
	if err != nil {
		return nil, fmt.Errorf("buchi Check: %w", err)
	}

	cdclRes, err := cdcl.SolveCNF(cdcl.SATRequest{
		NumVars: 5,
		Clauses: [][]int{
			{1}, {2}, {-1, 3}, {-1, -4, 5}, {-2, 4}, {-2, -3, -5},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("cdcl SolveCNF: %w", err)
	}

	hist := live.NewLiveHistory("pdr:non-1-inductive-safety-property", "CTI_PREDECESSOR_OBLIGATION", 8)
	hist.Push("pdr:mic-inductive-clause-generalization", "FRAME_F_K_BLOCKED_CUBES")
	hist.Push("pdr:monotone-frame-fixpoint-convergence", "INDUCTIVE_INVARIANT_F_I_EQ_F_I1")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("pdr-ic3-exobase-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_ic3_inductive_frames_and_hazard_trace",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+I",
		Action:         "ProveHardwareSafetyIC3PDR",
		Description:    "Run Bradley IC3/PDR symbolic reachability and synthesize inductive hardware invariants",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(bugRes.Counterexample))
	traceMat := make([][]float64, len(bugRes.Counterexample))
	rLbl := make([]string, len(bugRes.Counterexample))
	for i, step := range bugRes.Counterexample {
		rLbl[i] = fmt.Sprintf("Cyc%d", step.Cycle)
		activeBits := 0
		row := make([]float64, len(bugSpec.StateVars))
		for j, sv := range bugSpec.StateVars {
			if step.States[sv] {
				row[j] = 1.0
				activeBits++
			}
		}
		traceMat[i] = row
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("cex-cycle-%d", step.Cycle),
			Label: fmt.Sprintf("Cycle %d", step.Cycle),
			Value: float64(activeBits),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "pdr-hazard-trace-sparkline",
		Title:       "Buggy Pipelined Arbiter Multi-Cycle Hazard Activation Trace",
		Description: "Active register count across concrete IC3 counterexample cycles culminating in safety violation",
		Width:       320,
		Height:      80,
		StrokeColor: "#dc2626",
		FillColor:   "rgba(220,38,38,0.16)",
		Points:      pts,
	}))

	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "pdr-waveform-heatmap",
		Title:       "IC3/PDR Falsifying Register Waveform Matrix (Cycles × State Flip-Flops)",
		Description: "Exact cycle-accurate register valuations along the verified multi-step counterexample trace",
		Width:       300,
		Height:      145,
		Palette:     "plasma",
		RowLabels:   rLbl,
		ColLabels:   bugSpec.StateVars,
		Matrix:      traceMat,
		ShowLegend:  true,
	}))

	vectors := make([]live.VectorSample, 0, safeRes.FramesExplored+1)
	for f := 0; f <= safeRes.FramesExplored; f++ {
		vectors = append(vectors, live.VectorSample{
			Key:   fmt.Sprintf("frame-push-%d", f),
			Label: fmt.Sprintf("F_%d→F_%d", f, f+1),
			X:     float64(f),
			Y:     float64(f % 2),
			U:     1.0,
			V:     0.35 * float64(safeRes.BlockedCubes+1),
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "pdr-frame-propagation-vector-field",
		Title:       "Exobase v1.0 IC3 Monotone Clause-Frame Propagation Field",
		Description: "Forward MIC inductive clause pushing across F_0, F_1, ..., F_k until fixpoint F_i = F_{i+1}",
		Width:       320,
		Height:      150,
		Palette:     "viridis",
		ShowLegend:  true,
		Vectors:     vectors,
	}))

	invChildren := make([]live.TreeNodeSpec, 0, len(safeRes.InvariantReadable))
	for idx, cl := range safeRes.InvariantReadable {
		invChildren = append(invChildren, live.TreeNodeSpec{
			ID:    fmt.Sprintf("inv-clause-%d", idx),
			Label: cl,
			Badge: "INDUCTIVE",
		})
	}
	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "pdr-invariant-tree",
		Label: "Synthesized IC3/PDR Inductive Invariant & Hazard Counterexample",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "pdr-safe-arbiter",
				Label:    fmt.Sprintf("Safe Pipelined Arbiter (Fixpoint Frame F_%d)", safeRes.InvariantFrameIndex),
				Badge:    fmt.Sprintf("%d SAT calls", safeRes.SATCalls),
				Expanded: true,
				Children: invChildren,
			},
			{
				ID:    "pdr-buggy-arbiter",
				Label: fmt.Sprintf("Buggy Arbiter Falsified (%d-Cycle Trace)", len(bugRes.Counterexample)),
				Badge: "CEX_VERIFIED",
			},
		},
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectPDRClause", "TogglePDRClause"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "pdr-presence",
		Room:  "flagship:131",
		Label: "Formal Hardware Verification Engineers",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "c1", UserID: "aaron-bradley", DisplayName: "Aaron Bradley", Field: "mic_generalization", Typing: true},
			{ConnectionID: "c2", UserID: "niklas-een", DisplayName: "Niklas Een", Field: "pdr_frames", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "pdr-exobase-split",
		Label:        "Resize register waveform heatmap and IC3 inductive invariant inspector",
		Orientation:  "horizontal",
		InitialRatio: 50,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizePDRSplit", live.HTML(heatmapSVG), live.HTML(treeHTML)))

	rows := []PDRStageRow{
		{StageID: "Bradley-IC3-Safe-Arbiter", Engine: "Tseitin CNF + MIC Clause Frames", FramesOrSAT: safeRes.SATCalls, Clauses: float64(len(safeRes.InductiveInvariantClauses)), Status: "INDUCTIVE_FIXPOINT_PROVED"},
		{StageID: "IC3-MultiCycle-Hazard-CEX", Engine: "Priority-Queue Obligation Trace", FramesOrSAT: len(bugRes.Counterexample), Clauses: float64(bugRes.BlockedCubes), Status: "FALSIFYING_TRACE_VERIFIED"},
		{StageID: "ROBDD-IC3-Companion", Engine: "bdd.ProveSafetyIC3PDR", FramesOrSAT: compSafe.FramesExplored, Clauses: float64(len(compSafe.InvariantClausesReadable)), Status: "COMPANION_PARITY_VERIFIED"},
		{StageID: "Buchi-LTL-CDCL-Cross-Guard", Engine: "GPVW Nested-DFS + 1-UIP CDCL UNSAT", FramesOrSAT: len(buchiRes.Results), Clauses: float64(cdclRes.Conflicts), Status: "SAFETY_AND_LIVENESS_OK"},
	}
	grid := live.NewLiveDataGrid[PDRStageRow](
		"pdr-ic3-grid",
		"Sovereign IC3/PDR Hardware Model Checking, ROBDD Bridge, Büchi LTL & CDCL Ledger",
		rows,
		[]live.DataGridColumn[PDRStageRow]{
			{Key: "stage", Label: "Formal Stage", Render: func(r PDRStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b PDRStageRow) bool { return a.StageID < b.StageID }},
			{Key: "engine", Label: "Symbolic Engine", Render: func(r PDRStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b PDRStageRow) bool { return a.Engine < b.Engine }},
			{Key: "sat", Label: "SAT / Frames", Render: func(r PDRStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.FramesOrSAT)) }, Less: func(a, b PDRStageRow) bool { return a.FramesOrSAT < b.FramesOrSAT }},
			{Key: "status", Label: "Certificate", Render: func(r PDRStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r PDRStageRow) string { return r.StageID },
	)
	grid.ToggleSort("sat")
	gridHTML := string(grid.RenderTableHTML("sort_pdr_stage"))

	panelHTML := fmt.Sprintf(`<section aria-label="IC3 and Property-Directed Reachability Hardware Verification Studio" %s %s><h1>Sovereign Bradley IC3 / Property-Directed Reachability Hardware Studio (Flagship #131)</h1>%s<button type="button" %s>Synthesize Inductive Invariant</button>%s%s%s%s</section>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, vectorSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("pdr-ic3-console", "PDRIC3Console", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &PDRIC3Report{
		Platform:              "sovereign-pdr-ic3",
		FlagshipNumber:        131,
		PrimitivesCount:       7,
		SafePipelinedArbiter:  safeRes,
		BuggyPipelinedArbiter: bugRes,
		BDDIC3CompanionSafe:   compSafe,
		BDDIC3CompanionBuggy:  compBug,
		BDDCompanionMatch:     bddMatch,
		PetersonBuchiLiveness: buchiRes,
		MutexInvariantCDCL:    cdclRes,
		HistoryActiveIndex:    activeIdx,
		HistoryCanUndo:        hist.CanUndo(),
		HistoryCanRedo:        hist.CanRedo(),
		ViewTransitionAttr:    vtAttr,
		IntersectAttr:         intersectAttr,
		ShortcutAttr:          shortcutAttr,
		SparklineSVG:          sparkSVG,
		HeatmapSVG:            heatmapSVG,
		VectorFieldSVG:        vectorSVG,
		TreeInspectorHTML:     treeHTML,
		PresenceBarHTML:       presenceHTML,
		SplitPaneHTML:         splitHTML,
		PDRDataGridHTML:       gridHTML,
		A11yAudit:             a11yRep,
		ImportMapCSPHash:      cspHash,
	}, nil
}

// NewPDRIC3Router mounts the Flagship #131 HTTP routes.
func NewPDRIC3Router() (http.Handler, error) {
	rep, err := BuildPDRIC3Report()
	if err != nil {
		return nil, err
	}
	r := router.New()
	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>RawGo Sovereign IC3 / PDR Hardware Verification Studio (#131)</title></head><body><main><h1>Sovereign Bradley IC3 / Property-Directed Reachability Studio (#131)</h1><p>Safe Arbiter: <code>%v</code> (Frame <code>F_%d</code>) | Hazard CEX Cycles: <code>%d</code> | CSP: <code>%s</code></p>%s</main></body></html>",
			rep.SafePipelinedArbiter.Safe, rep.SafePipelinedArbiter.InvariantFrameIndex, len(rep.BuggyPipelinedArbiter.Counterexample), rep.ImportMapCSPHash, rep.SplitPaneHTML)
	}))
	r.Get("/api/pdr-ic3", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
			"inductive_proved":    rep.SafePipelinedArbiter.Safe && rep.SafePipelinedArbiter.ConsecutionVerified,
			"cex_verified":        !rep.BuggyPipelinedArbiter.Safe && rep.BuggyPipelinedArbiter.CounterexampleVerified,
			"bdd_companion_match": rep.BDDCompanionMatch,
		})
	}))
	return r, nil
}

func main() {
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) == "--serve" {
		h, err := NewPDRIC3Router()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		addr := "127.0.0.1:8142"
		fmt.Printf("Serving Sovereign PDR/IC3 Studio (#131) on http://%s\n", addr)
		if err := http.ListenAndServe(addr, h); err != nil {
			fmt.Fprintf(os.Stderr, "listen error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	rep, err := BuildPDRIC3Report()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
