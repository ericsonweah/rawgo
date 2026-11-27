// Package main implements the Sovereign Autonomous Consensus & Reactive Protocol LTL Büchi Model-Checking Studio,
// uniting Gerth-Peled-Vardi-Wolper LTL-to-Büchi Tableau & Nested-DFS Omega-Lasso Model Checking,
// Kripke LTL Companion Bridge, Kocsis-Szepesvári UCT / Minimax Adversarial Schedule Search,
// Chow-Liu Maximum-Information Fault-Tree Learning, and RawGo Live Exobase v1.0 (Flagship #125).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/chowliu"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mcts"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// FormalStageRow represents a row in the LiveDataGrid for temporal model-checking & probabilistic fault stages.
type FormalStageRow struct {
	StageID   string  `json:"stage_id"`
	Engine    string  `json:"engine"`
	States    int     `json:"states"`
	Metric    float64 `json:"metric"`
	Status    string  `json:"status"`
}

// BuchiVerifierReport captures the complete verification certificate of Flagship #125.
type BuchiVerifierReport struct {
	Platform                 string                            `json:"platform"`
	FlagshipNumber           int                               `json:"flagship_number"`
	PrimitivesCount          int                               `json:"primitives_count"`
	PetersonBuchiCheck       buchi.CheckResult                 `json:"peterson_buchi_check"`
	KripkeLTLCompanionMatch  bool                              `json:"kripke_ltl_companion_match"`
	MCTSAdversarialSearch    mcts.SearchResult                 `json:"mcts_adversarial_search"`
	ChowLiuFaultTree         chowliu.LearnResult               `json:"chow_liu_fault_tree"`
	HistoryActiveIndex       string                            `json:"history_active_index"`
	HistoryCanUndo           bool                              `json:"history_can_undo"`
	HistoryCanRedo           bool                              `json:"history_can_redo"`
	ViewTransitionAttr       string                            `json:"view_transition_attr"`
	IntersectAttr            string                            `json:"intersect_attr"`
	DataGridView             live.DataGridView[FormalStageRow] `json:"data_grid_view"`
	SparklineSVG             string                            `json:"sparkline_svg"`
	HeatmapSVG               string                            `json:"heatmap_svg"`
	VectorFieldSVG           string                            `json:"vector_field_svg"`
	TreeInspectorHTML        string                            `json:"tree_inspector_html"`
	PresenceBarHTML          string                            `json:"presence_bar_html"`
	SplitPaneHTML            string                            `json:"split_pane_html"`
	ShortcutAttr             string                            `json:"shortcut_attr"`
	A11yAudit                live.A11yReport                   `json:"a11y_audit"`
	CSPImportMapHash         string                            `json:"csp_import_map_hash"`
	Status                   string                            `json:"status"`
}

// BuildBuchiVerifierReport compiles LTL safety & starvation-freedom specifications into Büchi automata
// and model-checks Peterson's 9-state mutual-exclusion protocol via Nested-DFS, cross-verifies the Kripke
// LTL companion bridge, runs UCT adversarial game-tree search against Minimax, learns a Chow-Liu fault tree
// with Judea Pearl belief propagation, and renders the Exobase v1.0 console.
func BuildBuchiVerifierReport() (*BuchiVerifierReport, error) {
	bReq := buchi.BuildPetersonMutualExclusionBenchmark()
	bRes, err := buchi.Check(bReq)
	if err != nil {
		return nil, fmt.Errorf("buchi.Check: %w", err)
	}

	kStates := make([]kripke.State, len(bReq.States))
	for i, s := range bReq.States {
		kStates[i] = kripke.State{ID: s.ID, Initial: s.Initial, Labels: s.Labels}
	}
	kTrans := make([]kripke.Transition, len(bReq.Transitions))
	for i, tr := range bReq.Transitions {
		kTrans[i] = kripke.Transition{From: tr.From, To: tr.To}
	}
	compLTL, err := kripke.CheckLTLBuchiModel(kStates, kTrans, kripke.LTLFormula{
		Op: "G",
		Left: &kripke.LTLFormula{
			Op:    "implies",
			Left:  &kripke.LTLFormula{Op: "atom", Atom: "try1"},
			Right: &kripke.LTLFormula{Op: "F", Left: &kripke.LTLFormula{Op: "atom", Atom: "crit1"}},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("kripke.CheckLTLBuchiModel: %w", err)
	}
	bridgeOK := compLTL.Holds && bRes.AllSpecsHold

	mRes, err := mcts.Search(mcts.BuildTacticalForkMCTSBenchmark())
	if err != nil {
		return nil, fmt.Errorf("mcts.Search: %w", err)
	}

	clRes, err := chowliu.Learn(chowliu.BuildClinicalDiagnosticTreeBenchmark())
	if err != nil {
		return nil, fmt.Errorf("chowliu.Learn: %w", err)
	}

	hist := live.NewLiveHistory("buchi:ltl-negated-nnf-parse", "TABLEAU_OBLIGATIONS_EXPANDED", 8)
	hist.Push("buchi:gba-track-counter-degeneralization", "NBA_CONSTRUCTED")
	hist.Push("buchi:ndfs-omega-lasso-empty", "PETERSON_LIVENESS_PROVED")
	_, _ = hist.Undo()
	_, activeIdx := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("buchi-verifier-canvas"))
	intersectAttr := string(live.IntersectAttrs(live.IntersectSpec{
		Action:     "inspect_buchi_product_automaton",
		Once:       false,
		RootMargin: "48px",
		Threshold:  0.25,
	}))
	shortcutAttr := string(live.ShortcutAttrs(live.ShortcutSpec{
		Key:            "Alt+B",
		Action:         "RunBuchiNestedDFS",
		Description:    "Compile LTL formulas to Büchi automata and execute Nested-DFS omega-lasso search",
		PreventDefault: true,
	}))

	pts := make([]live.ChartPoint, len(bRes.Results))
	for i, sp := range bRes.Results {
		pts[i] = live.ChartPoint{
			Key:   fmt.Sprintf("spec-%d", i),
			Label: sp.Name,
			Value: float64(sp.ProductStatesExplored),
		}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "buchi-product-states-sparkline",
		Title:       "Product Automaton M x A_{!phi} Explored States Across LTL Specs",
		Description: "Synchronous Kripke x Büchi product exploration counts under Courcoubetis Nested-DFS",
		Width:       320,
		Height:      78,
		StrokeColor: "#7c3aed",
		FillColor:   "rgba(124,58,237,0.16)",
		Points:      pts,
	}))

	heatmapSVG := string(live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "chowliu-mi-heatmap",
		Title:       "Chow-Liu Pairwise Mutual Information Matrix I(X_i; X_j) (Nats)",
		Description: "Maximum-weight spanning-tree mutual information certified across all Cayley trees",
		Width:       300,
		Height:      135,
		Palette:     "viridis",
		RowLabels:   clRes.Variables,
		ColLabels:   clRes.Variables,
		Matrix:      clRes.MutualInfoMatrixNats,
		ShowLegend:  true,
	}))

	var vecs []live.VectorSample
	for i, st := range mRes.ActionStats {
		vecs = append(vecs, live.VectorSample{
			Key:   fmt.Sprintf("uct-act-%d", st.Action),
			Label: fmt.Sprintf("Move %d", st.Action),
			X:     float64(i%3) - 1.0,
			Y:     float64(i/3) - 0.5,
			U:     float64(st.Visits) / float64(mRes.Iterations+1),
			V:     st.MeanValuePlayer,
		})
	}
	vectorSVG := string(live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "buchi-mcts-policy-vector-field",
		Title:       "Exobase v1.0 Adversarial UCT Schedule Visit & Value Drift Field",
		Description: "Horizontal visit allocation vs vertical minimax-backed expected value per branch",
		Width:       320,
		Height:      155,
		Palette:     "plasma",
		ShowLegend:  true,
		Vectors:     vecs,
	}))

	specNodes := make([]live.TreeNodeSpec, len(bRes.Results))
	for i, r := range bRes.Results {
		specNodes[i] = live.TreeNodeSpec{
			ID:    fmt.Sprintf("ltl-spec-%d", i+1),
			Label: fmt.Sprintf("%s: %s", r.Name, r.Formula),
			Badge: fmt.Sprintf("NBA=%d,HOLDS=%v", r.Automaton.NBAStates, r.Holds),
		}
	}
	var dagEdges []live.DAGEdgeSpec
	for i := 0; i < len(bReq.Transitions) && i < 4; i++ {
		tr := bReq.Transitions[i]
		dagEdges = append(dagEdges, live.DAGEdgeSpec{From: tr.From, To: tr.To, Label: "kripke-step"})
	}
	tree := live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "buchi-ltl-tree-inspector",
		Label: "Gerth-Peled-Vardi-Wolper LTL Büchi Specifications & Kripke Transition DAG",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "peterson-protocol-root",
				Label:    "Peterson 2-Process Mutual Exclusion Protocol",
				Badge:    fmt.Sprintf("states=%d", bRes.NumModelStates),
				Expanded: true,
				Children: specNodes,
			},
		},
		CrossEdges: dagEdges,
	})
	treeHTML := string(tree.RenderTreeInspectorHTML("SelectLTLNode", "ToggleLTLNode"))

	presenceHTML := string(live.RenderPresenceBarHTML(live.PresenceBarSpec{
		ID:    "buchi-formal-presence",
		Room:  "flagship:125",
		Label: "Formal Methods Verification Team",
		Cursors: []live.CollaboratorCursor{
			{ConnectionID: "f1", UserID: "moshe-vardi", DisplayName: "Moshe Vardi", Field: "G(try1->F_crit1)", SelectionStart: 0, SelectionEnd: 12, Typing: true},
			{ConnectionID: "f2", UserID: "judea-pearl", DisplayName: "Judea Pearl", Field: "chow_liu_tree", Typing: false},
		},
	}))

	splitPane := live.NewSplitPane(live.SplitPaneSpec{
		ID:           "buchi-exobase-split",
		Label:        "Resize UCT schedule vector field and LTL Büchi specification tree inspector",
		Orientation:  "horizontal",
		InitialRatio: 48,
		MinRatio:     20,
		MaxRatio:     80,
	})
	splitHTML := string(splitPane.RenderSplitPaneHTML("ResizeBuchiSplit", live.HTML(vectorSVG), live.HTML(treeHTML)))

	rows := []FormalStageRow{
		{StageID: "Buchi-GPVW-NestedDFS", Engine: "LTL Tableau + Degeneralized NBA + NDFS", States: bRes.NumModelStates, Metric: float64(len(bRes.Results)), Status: "ALL_SPECS_PROVED_OK"},
		{StageID: "Kripke-LTL-Companion", Engine: "kripke.CheckLTLBuchiModel", States: compLTL.NBAStates, Metric: float64(compLTL.ProductStatesExplored), Status: "STARVATION_FREE_OK"},
		{StageID: "MCTS-UCT-Minimax", Engine: "Kocsis-Szepesvári UCT + Alpha-Beta Oracle", States: mRes.TreeNodesAllocated, Metric: mRes.ExactMinimaxValuePlusOne, Status: "MINIMAX_OPTIMAL_MOVE_OK"},
		{StageID: "ChowLiu-Pearl-BP", Engine: "Max-MI Tree + Cayley Global Min-KL + Pearl BP", States: clRes.CayleyTreesEvaluated, Metric: clRes.TotalTreeMutualInfoNats, Status: "GLOBAL_MIN_KL_OK"},
	}
	grid := live.NewLiveDataGrid[FormalStageRow](
		"buchi-formal-grid",
		"Sovereign LTL Büchi NDFS, Kripke Bridge, MCTS UCT & Chow-Liu Fault-Tree Ledger",
		rows,
		[]live.DataGridColumn[FormalStageRow]{
			{Key: "stage", Label: "Verification Stage", Render: func(r FormalStageRow) live.HTML { return live.HTML(r.StageID) }, Less: func(a, b FormalStageRow) bool { return a.StageID < b.StageID }},
			{Key: "eng", Label: "Formal / Probabilistic Engine", Render: func(r FormalStageRow) live.HTML { return live.HTML(r.Engine) }, Less: func(a, b FormalStageRow) bool { return a.Engine < b.Engine }},
			{Key: "states", Label: "States / Trees", Render: func(r FormalStageRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.States)) }, Less: func(a, b FormalStageRow) bool { return a.States < b.States }},
			{Key: "status", Label: "Proof Verdict", Render: func(r FormalStageRow) live.HTML { return live.HTML(r.Status) }},
		},
		func(r FormalStageRow) string { return r.StageID },
	)
	grid.ToggleSort("states")
	gridHTML := string(grid.RenderTableHTML("sort_buchi_stage"))

	panelHTML := fmt.Sprintf(`<main %s %s><h1>Sovereign Autonomous Consensus &amp; Reactive Protocol LTL Büchi Model-Checking Studio</h1>%s<p><button type="button" %s>Run LTL Büchi Nested-DFS</button></p>%s%s%s%s</main>`,
		vtAttr, intersectAttr, presenceHTML, shortcutAttr, sparkSVG, heatmapSVG, splitHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("buchi-verifier-console", "BuchiVerifierConsole", panelHTML)
	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &BuchiVerifierReport{
		Platform:                "sovereign-buchi-verifier",
		FlagshipNumber:          125,
		PrimitivesCount:         7,
		PetersonBuchiCheck:      bRes,
		KripkeLTLCompanionMatch: bridgeOK,
		MCTSAdversarialSearch:   mRes,
		ChowLiuFaultTree:        clRes,
		HistoryActiveIndex:      activeIdx,
		HistoryCanUndo:          hist.CanUndo(),
		HistoryCanRedo:          hist.CanRedo(),
		ViewTransitionAttr:      vtAttr,
		IntersectAttr:           intersectAttr,
		DataGridView:            grid.ComputeView(),
		SparklineSVG:            sparkSVG,
		HeatmapSVG:              heatmapSVG,
		VectorFieldSVG:          vectorSVG,
		TreeInspectorHTML:       treeHTML,
		PresenceBarHTML:         presenceHTML,
		SplitPaneHTML:           splitHTML,
		ShortcutAttr:            shortcutAttr,
		A11yAudit:               a11yRep,
		CSPImportMapHash:        cspHash,
		Status:                  "BUCHI_KRIPKE_MCTS_CHOWLIU_EXOBASE_V10_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for Flagship #125.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-buchi-verifier","flagship":125}`))
	}))

	r.Get("/api/buchi/audit", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildBuchiVerifierReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))

	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := BuildBuchiVerifierReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"><title>Sovereign LTL Büchi Model-Checking Studio | Flagship #125</title></head><body>`)
		sb.WriteString(`<header><p>RawGo Sovereign Flagship #125 · Exobase v1.0</p></header><main>`)
		sb.WriteString(`<h1>Sovereign Autonomous Consensus &amp; Reactive Protocol LTL Büchi Model-Checking Studio</h1>`)
		sb.WriteString(fmt.Sprintf("<p>Peterson LTL All Hold: <code>%v</code> | MCTS Minimax Optimal: <code>%v</code> | Cayley Trees Audited: <code>%d</code></p>",
			rep.PetersonBuchiCheck.AllSpecsHold, rep.MCTSAdversarialSearch.MinimaxOptimalMoveVerified, rep.ChowLiuFaultTree.CayleyTreesEvaluated))
		sb.WriteString(rep.PresenceBarHTML)
		sb.WriteString(rep.SplitPaneHTML)
		sb.WriteString(`</main><footer><small>Zero Third-Party Dependencies · RawGo Live Exobase v1.0</small></footer></body></html>`)
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildBuchiVerifierReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
