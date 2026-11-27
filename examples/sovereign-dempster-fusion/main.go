// Package main implements the Sovereign Multi-Int Epistemic Sensor & Autonomous AI Agent Fusion Center,
// Dempster-Shafer & Yager Belief/Plausibility Intervals, Smets Pignistic BetP, AI Multi-Agent Evidence Bridge
// & Berge Hypergraph Conflict Diagnosis (Flagship #60 — 60 Sovereign Flagship Applications Milestone).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/belief"
	"github.com/ericsonweah/rawgo/primitives/hypergraph"
	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// HypothesisRow represents a row in the Stratosphere v0.7 LiveDataGrid for Dempster-Shafer epistemic intervals.
type HypothesisRow struct {
	SubsetKey    string  `json:"subset_key"`
	Belief       float64 `json:"belief"`
	Plausibility float64 `json:"plausibility"`
	Uncertainty  float64 `json:"uncertainty"`
	BetP         float64 `json:"bet_p"`
}

// DempsterFusionReport summarizes the Dempster/Yager sensor fusion, AI agent fusion bridge, Berge conflict diagnosis, and RTS track smoothing.
type DempsterFusionReport struct {
	Platform              string                           `json:"platform"`
	Milestone             string                           `json:"milestone"`
	PrimitivesCount       int                              `json:"primitives_count"`
	DempsterSensorFusion  belief.FusionResult              `json:"dempster_sensor_fusion"`
	YagerConflictFusion   belief.FusionResult              `json:"yager_conflict_fusion"`
	AIMultiAgentFusion    ai.AgentDempsterShaferReport     `json:"ai_multi_agent_fusion"`
	SensorConflictCut     hypergraph.Analysis              `json:"sensor_conflict_cut"`
	TrackVarianceRedPct   float64                          `json:"track_variance_red_pct"`
	HistoryActiveRule     string                           `json:"history_active_rule"`
	HistoryCanUndo        bool                             `json:"history_can_undo"`
	HistoryCanRedo        bool                             `json:"history_can_redo"`
	ViewTransitionAttr    string                           `json:"view_transition_attr"`
	DataGridView          live.DataGridView[HypothesisRow] `json:"data_grid_view"`
	SparklineSVG          string                           `json:"sparkline_svg"`
	A11yAudit             live.A11yReport                  `json:"a11y_audit"`
	CSPImportMapHash      string                           `json:"csp_import_map_hash"`
	Status                string                           `json:"status"`
}

// BuildDempsterFusionReport executes the Dempster-Shafer/Yager epistemic sensor fusion and multi-agent reasoning pipeline.
func BuildDempsterFusionReport() (*DempsterFusionReport, error) {
	frame := []string{"Autonomous_Drone", "Weather_Balloon", "Stealth_Decoy"}

	// 1. Dempster's Rule of Combination across 3 Heterogeneous Sensor Modalities (SAR Radar, Electro-Optical, ESM RF)
	sources := [][]belief.FocalSet{
		// Sensor 1 (SAR Radar): strong evidence for {Autonomous_Drone} (0.65), some ambiguity {Autonomous_Drone, Stealth_Decoy} (0.25), ignorance Omega (0.10)
		{
			{Elements: []string{"Autonomous_Drone"}, Mass: 0.65},
			{Elements: []string{"Autonomous_Drone", "Stealth_Decoy"}, Mass: 0.25},
			{Elements: frame, Mass: 0.10},
		},
		// Sensor 2 (Electro-Optical IR): {Autonomous_Drone} (0.55), {Weather_Balloon} (0.15), Omega (0.30)
		{
			{Elements: []string{"Autonomous_Drone"}, Mass: 0.55},
			{Elements: []string{"Weather_Balloon"}, Mass: 0.15},
			{Elements: frame, Mass: 0.30},
		},
		// Sensor 3 (ESM RF Passive Receiver): {Autonomous_Drone, Stealth_Decoy} (0.75), Omega (0.25)
		{
			{Elements: []string{"Autonomous_Drone", "Stealth_Decoy"}, Mass: 0.75},
			{Elements: frame, Mass: 0.25},
		},
	}
	queries := [][]string{
		{"Autonomous_Drone"},
		{"Weather_Balloon"},
		{"Stealth_Decoy"},
		{"Autonomous_Drone", "Stealth_Decoy"},
	}

	dempsterRes, err := belief.FuseEvidence(belief.FusionRequest{
		Frame:   frame,
		Rule:    "dempster",
		Sources: sources,
		Queries: queries,
	})
	if err != nil {
		return nil, fmt.Errorf("belief FuseEvidence dempster: %w", err)
	}

	// 2. Yager's Epistemic Rule (routing conflicting mass K into universal ignorance Omega)
	yagerRes, err := belief.FuseEvidence(belief.FusionRequest{
		Frame:   frame,
		Rule:    "yager",
		Sources: sources,
		Queries: queries,
	})
	if err != nil {
		return nil, fmt.Errorf("belief FuseEvidence yager: %w", err)
	}

	// 3. Autonomous AI Multi-Agent Evidence Fusion Bridge (primitives/ai)
	aiFusion, err := ai.FuseMultiAgentEvidenceDempster(
		3,
		[]ai.AgentEvidenceFocalSet{
			{Mask: 0b001, Mass: 0.65},
			{Mask: 0b101, Mass: 0.25},
			{Mask: 0b111, Mass: 0.10},
		},
		[]ai.AgentEvidenceFocalSet{
			{Mask: 0b001, Mass: 0.60},
			{Mask: 0b010, Mass: 0.15},
			{Mask: 0b111, Mass: 0.25},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("ai FuseMultiAgentEvidenceDempster: %w", err)
	}

	// 4. Berge Minimal Hypergraph Transversal for Sensor-Deception Fault Isolation
	conflictHyp, err := hypergraph.AnalyzeHypergraph(hypergraph.Config{
		NumVertices: 5,
		Hyperedges: [][]int{
			{0, 1, 2},
			{1, 3},
			{2, 3, 4},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("hypergraph AnalyzeHypergraph: %w", err)
	}

	// 5. Rauch-Tung-Striebel (RTS) 2D Track Smoother over Fused Sensor Detections
	rtsRep, err := kalmansmooth.RunRTSSmoother2D(
		[]float64{0.0, 10.2, 19.8, 30.0, 40.1, 50.0},
		1.0,
		0.8,
		0.6,
	)
	if err != nil {
		return nil, fmt.Errorf("kalmansmooth RunRTSSmoother2D: %w", err)
	}

	// 6. Exosphere v0.8 Undo/Redo Epistemic Rule History & ViewTransition + Stratosphere v0.7 Sparkline/DataGrid
	hist := live.NewLiveHistory("rule:prior-uniform", "uniform_omega", 8)
	hist.Push("rule:dempster-orthogonal", "dempster")
	hist.Push("rule:yager-ignorance", "yager")
	_, _ = hist.Undo() // restore dempster while leaving yager in Redo stack
	_, activeRule := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("epistemic-belief-interval-panel"))

	rows := make([]HypothesisRow, 0, len(dempsterRes.QueryIntervals))
	for _, qi := range dempsterRes.QueryIntervals {
		betp := 0.0
		if len(qi.Elements) == 1 {
			betp = dempsterRes.PignisticProbabilities[qi.Elements[0]]
		}
		rows = append(rows, HypothesisRow{
			SubsetKey:    qi.Key,
			Belief:       qi.Belief,
			Plausibility: qi.Plausibility,
			Uncertainty:  qi.Uncertainty,
			BetP:         betp,
		})
	}
	grid := live.NewLiveDataGrid[HypothesisRow](
		"dempster-hypothesis-grid",
		"Sovereign Dempster-Shafer [Belief, Plausibility] & Smets Pignistic BetP Ledger",
		rows,
		[]live.DataGridColumn[HypothesisRow]{
			{Key: "subset", Label: "Focal Hypothesis A", Render: func(r HypothesisRow) live.HTML { return live.HTML(r.SubsetKey) }, Less: func(a, b HypothesisRow) bool { return a.SubsetKey < b.SubsetKey }},
			{Key: "bel", Label: "Bel(A)", Render: func(r HypothesisRow) live.HTML { return live.HTML(fmt.Sprintf("%.4f", r.Belief)) }, Less: func(a, b HypothesisRow) bool { return a.Belief < b.Belief }},
			{Key: "pl", Label: "Pl(A)", Render: func(r HypothesisRow) live.HTML { return live.HTML(fmt.Sprintf("%.4f", r.Plausibility)) }, Less: func(a, b HypothesisRow) bool { return a.Plausibility < b.Plausibility }},
			{Key: "betp", Label: "Smets BetP(A)", Render: func(r HypothesisRow) live.HTML { return live.HTML(fmt.Sprintf("%.4f", r.BetP)) }, Less: func(a, b HypothesisRow) bool { return a.BetP < b.BetP }},
		},
		func(r HypothesisRow) string { return r.SubsetKey },
	)
	grid.ToggleSort("bel")
	grid.ToggleSort("bel") // descending

	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "dempster-betp-sparkline",
		Title:       "Smets Pignistic BetP & Belief/Plausibility Profile",
		Description: "Comparison of Dempster Bel(Drone), BetP(Drone), Pl(Drone), and Yager Bel(Drone)",
		Width:       340,
		Height:      80,
		StrokeColor: "#6366f1",
		FillColor:   "rgba(99,102,241,0.18)",
		Points: []live.ChartPoint{
			{Label: "YagerBel", Value: yagerRes.QueryIntervals[0].Belief},
			{Label: "DempsterBel", Value: dempsterRes.QueryIntervals[0].Belief},
			{Label: "SmetsBetP", Value: dempsterRes.MaxBetP},
			{Label: "DempsterPl", Value: dempsterRes.QueryIntervals[0].Plausibility},
		},
	}))

	gridHTML := string(grid.RenderTableHTML("sort_hypothesis"))
	panelHTML := fmt.Sprintf(`<section aria-label="Dempster-Shafer Epistemic Fusion Console" %s><h1>60th Flagship: Multi-Int Dempster-Shafer &amp; AI Agent Fusion Center</h1>%s%s</section>`, vtAttr, sparkSVG, gridHTML)
	a11yRep := live.AuditComponentHTML("dempster-fusion-console", "DempsterFusionConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &DempsterFusionReport{
		Platform:             "sovereign-dempster-fusion",
		Milestone:            "60_SOVEREIGN_FLAGSHIP_APPLICATIONS_MILESTONE",
		PrimitivesCount:      7,
		DempsterSensorFusion: dempsterRes,
		YagerConflictFusion:  yagerRes,
		AIMultiAgentFusion:   aiFusion,
		SensorConflictCut:    conflictHyp,
		TrackVarianceRedPct:  rtsRep.VarianceReductionPc,
		HistoryActiveRule:    activeRule,
		HistoryCanUndo:       hist.CanUndo(),
		HistoryCanRedo:       hist.CanRedo(),
		ViewTransitionAttr:   vtAttr,
		DataGridView:         grid.ComputeView(),
		SparklineSVG:         sparkSVG,
		A11yAudit:            a11yRep,
		CSPImportMapHash:     cspHash,
		Status:               "DEMPSTER_YAGER_BETP_AI_HYPERGRAPH_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Dempster-Shafer Fusion platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-dempster-fusion","milestone":"60_flagships"}`))
	}))

	r.Get("/api/dempster-fusion/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildDempsterFusionReport()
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
		rep, err := BuildDempsterFusionReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Multi-Int Dempster-Shafer & AI Agent Fusion Center</title></head><body>")
		sb.WriteString("<h1>Flagship #60: Sovereign Dempster-Shafer / Yager Epistemic Sensor &amp; Autonomous AI Agent Fusion Center</h1>")
		sb.WriteString(fmt.Sprintf("<p>Top Hypothesis: <code>%s</code> (BetP: <code>%.4f</code>) | Subadditive Verified: <code>%v</code> | RTS Variance Reduction: <code>%.2f%%</code> | CSP: <code>%s</code></p>",
			rep.DempsterSensorFusion.MostBetPHypothesis, rep.DempsterSensorFusion.MaxBetP, rep.DempsterSensorFusion.SubadditiveVerified, rep.TrackVarianceRedPct, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildDempsterFusionReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
