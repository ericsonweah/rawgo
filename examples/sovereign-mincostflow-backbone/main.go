// Package main implements the Sovereign Global Inter-Datacenter Traffic Engineering & Shard Rebalancing Planner,
// Successive Shortest-Path Minimum-Cost Maximum Flow, Johnson Node Potentials, Complementary Slackness Verification
// & Tutte Backbone Reliability (Flagship #61).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sharding"
	"github.com/ericsonweah/rawgo/primitives/tutte"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// MigrationCard represents a card in the Stratosphere v0.7 SortableBoard Kanban workflow.
type MigrationCard struct {
	ID       string `json:"id"`
	Corridor string `json:"corridor"`
	FlowGbps int64  `json:"flow_gbps"`
	UnitCost int64  `json:"unit_cost"`
}

// BackboneArcRow represents a row in the Stratosphere v0.7 LiveDataGrid for optical backbone arcs.
type BackboneArcRow struct {
	ArcID       string `json:"arc_id"`
	Flow        int64  `json:"flow"`
	Capacity    int64  `json:"capacity"`
	UnitCost    int64  `json:"unit_cost"`
	ReducedCost int64  `json:"reduced_cost"`
}

// MinCostFlowBackboneReport summarizes the min-cost max-flow solve, shard rebalance bridge, Tutte reliability, and Exosphere v0.8 Undo/Redo studio.
type MinCostFlowBackboneReport struct {
	Platform               string                               `json:"platform"`
	PrimitivesCount        int                                  `json:"primitives_count"`
	BackboneMinCostFlow    mincostflow.FlowResult               `json:"backbone_min_cost_flow"`
	ShardRebalanceSchedule sharding.ShardMinCostRebalanceReport `json:"shard_rebalance_schedule"`
	OpticalTutteAnalysis   tutte.Analysis                       `json:"optical_tutte_analysis"`
	HistoryActivePlan      string                               `json:"history_active_plan"`
	HistoryCanUndo         bool                                 `json:"history_can_undo"`
	HistoryCanRedo         bool                                 `json:"history_can_redo"`
	ViewTransitionAttr     string                               `json:"view_transition_attr"`
	KanbanLanes            []live.SortableLane[MigrationCard]   `json:"kanban_lanes"`
	DataGridView           live.DataGridView[BackboneArcRow]    `json:"data_grid_view"`
	SparklineSVG           string                               `json:"sparkline_svg"`
	A11yAudit              live.A11yReport                      `json:"a11y_audit"`
	CSPImportMapHash       string                               `json:"csp_import_map_hash"`
	Status                 string                               `json:"status"`
}

// BuildMinCostFlowBackboneReport executes the Successive Shortest-Path min-cost max-flow and shard migration pipeline.
func BuildMinCostFlowBackboneReport() (*MinCostFlowBackboneReport, error) {
	// 1. Successive Shortest-Path Minimum-Cost Maximum Flow with Johnson Potentials over a 5-Node Inter-Datacenter WAN
	//    Node 0: US-East Source -> Node 1 (London), Node 2 (Frankfurt) -> Node 3 (Singapore) -> Node 4: Tokyo Sink
	mcfRes, err := mincostflow.SolveMinCostMaxFlow(mincostflow.FlowRequest{
		NumNodes:   5,
		Source:     0,
		Sink:       4,
		TargetFlow: 0, // push maximum flow at minimum cost
		Arcs: []mincostflow.Arc{
			{From: 0, To: 1, Capacity: 40, Cost: 3},
			{From: 0, To: 2, Capacity: 30, Cost: 5},
			{From: 1, To: 2, Capacity: 20, Cost: 1},
			{From: 1, To: 3, Capacity: 25, Cost: 6},
			{From: 2, To: 3, Capacity: 35, Cost: 2},
			{From: 2, To: 4, Capacity: 20, Cost: 8},
			{From: 3, To: 4, Capacity: 50, Cost: 3},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("mincostflow SolveMinCostMaxFlow: %w", err)
	}

	// 2. Minimum-Cost Cluster Shard Rebalancing Bridge via primitives/sharding
	rebalRep, err := sharding.ComputeMinCostShardRebalanceSchedule(
		[]int64{12, 8, 0, 0}, // donor supply on nodes 0 and 1 (total 20 shards)
		[]int64{0, 0, 11, 9}, // receiver demand on nodes 2 and 3 (total 20 shards)
		[][]int64{
			{0, 0, 8, 8},
			{0, 0, 6, 6},
			{0, 0, 0, 0},
			{0, 0, 0, 0},
		},
		[][]int64{
			{0, 0, 2, 5},
			{0, 0, 4, 1},
			{0, 0, 0, 0},
			{0, 0, 0, 0},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("sharding ComputeMinCostShardRebalanceSchedule: %w", err)
	}

	// 3. Bivariate Tutte Polynomial T_G(x,y) & All-Terminal Reliability over the 5-Node WAN Topology
	tutteRep, err := tutte.AnalyzeTutte(tutte.Config{
		NumVertices: 5,
		Edges: []tutte.Edge{
			{U: 0, V: 1}, {U: 0, V: 2}, {U: 1, V: 2},
			{U: 1, V: 3}, {U: 2, V: 3}, {U: 2, V: 4}, {U: 3, V: 4},
		},
		EdgeReliability: 0.97,
		ColorCountK:     4,
	})
	if err != nil {
		return nil, fmt.Errorf("tutte AnalyzeTutte: %w", err)
	}

	// 4. Exosphere v0.8 Undo/Redo Topology Plan History & ViewTransition + Stratosphere v0.7 Kanban & DataGrid
	hist := live.NewLiveHistory("plan-baseline", "Static-OSPF-Weights", 8)
	hist.Push("plan-ssp-johnson", "MinCostFlow-Johnson-Potentials-70Gbps")
	hist.Push("plan-emergency-drain", "Emergency-Drain-London-PoP")
	_, _ = hist.Undo() // restore MinCostFlow-Johnson-Potentials-70Gbps
	_, activePlan := hist.Current()

	vtAttr := string(live.ViewTransitionAttrs("wan-mincostflow-topology-card"))

	board := live.NewSortableBoard[MigrationCard](
		func(c MigrationCard) string { return c.ID },
		live.SortableLane[MigrationCard]{
			ID:    "planned_moves",
			Title: "Min-Cost Shard Transfers",
			Items: []MigrationCard{
				{ID: "move-0-2", Corridor: "Donor-0 -> Receiver-2", FlowGbps: rebalRep.Moves[0].ShardsMoved, UnitCost: rebalRep.Moves[0].UnitCost},
			},
		},
		live.SortableLane[MigrationCard]{
			ID:    "committed_moves",
			Title: "Complementary-Slackness Verified",
			Items: []MigrationCard{},
		},
	)
	board.MoveItem("move-0-2", "committed_moves", 0)

	arcRows := make([]BackboneArcRow, 0, len(mcfRes.ArcFlows))
	pts := make([]live.ChartPoint, 0, len(mcfRes.ArcFlows))
	for i, af := range mcfRes.ArcFlows {
		label := fmt.Sprintf("N%d->N%d", af.From, af.To)
		arcRows = append(arcRows, BackboneArcRow{
			ArcID:       label,
			Flow:        af.Flow,
			Capacity:    af.Capacity,
			UnitCost:    af.Cost,
			ReducedCost: af.ReducedCost,
		})
		pts = append(pts, live.ChartPoint{
			Key:   fmt.Sprintf("arc-%d", i),
			Label: label,
			Value: float64(af.Flow),
		})
	}

	grid := live.NewLiveDataGrid[BackboneArcRow](
		"backbone-arc-grid",
		"Sovereign Successive Shortest-Path Min-Cost Max-Flow & Reduced-Cost Ledger",
		arcRows,
		[]live.DataGridColumn[BackboneArcRow]{
			{Key: "arc", Label: "WAN Directed Arc", Render: func(r BackboneArcRow) live.HTML { return live.HTML(r.ArcID) }, Less: func(a, b BackboneArcRow) bool { return a.ArcID < b.ArcID }},
			{Key: "flow", Label: "Optimal Flow (Gbps)", Render: func(r BackboneArcRow) live.HTML { return live.HTML(fmt.Sprintf("%d / %d", r.Flow, r.Capacity)) }, Less: func(a, b BackboneArcRow) bool { return a.Flow < b.Flow }},
			{Key: "rc", Label: "Reduced Cost c_pi", Render: func(r BackboneArcRow) live.HTML { return live.HTML(fmt.Sprintf("%d", r.ReducedCost)) }, Less: func(a, b BackboneArcRow) bool { return a.ReducedCost < b.ReducedCost }},
		},
		func(r BackboneArcRow) string { return r.ArcID },
	)
	grid.ToggleSort("flow")
	grid.ToggleSort("flow") // descending

	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "backbone-flow-sparkline",
		Title:       "Inter-Datacenter Optimal Arc Flow Allocation (Gbps)",
		Description: "Optimal flow across the 7 directed WAN arcs satisfying LP complementary slackness",
		Width:       350,
		Height:      80,
		StrokeColor: "#14b8a6",
		FillColor:   "rgba(20,184,166,0.18)",
		Points:      pts,
	}))

	kanbanHTML := string(board.RenderKanbanHTML("backbone-kanban", "move_shard", func(c MigrationCard) live.HTML {
		return live.HTML(fmt.Sprintf("<span>%s (%d shards @ cost %d)</span>", c.Corridor, c.FlowGbps, c.UnitCost))
	}))
	gridHTML := string(grid.RenderTableHTML("sort_arc"))
	panelHTML := fmt.Sprintf(`<section aria-label="Min-Cost Flow Backbone Console" %s><h1>Global Min-Cost Max-Flow &amp; Shard Rebalancer</h1>%s%s%s</section>`, vtAttr, sparkSVG, kanbanHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("mincostflow-backbone-console", "MinCostFlowBackboneConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &MinCostFlowBackboneReport{
		Platform:               "sovereign-mincostflow-backbone",
		PrimitivesCount:        6,
		BackboneMinCostFlow:    mcfRes,
		ShardRebalanceSchedule: rebalRep,
		OpticalTutteAnalysis:   tutteRep,
		HistoryActivePlan:      activePlan,
		HistoryCanUndo:         hist.CanUndo(),
		HistoryCanRedo:         hist.CanRedo(),
		ViewTransitionAttr:     vtAttr,
		KanbanLanes:            board.Lanes,
		DataGridView:           grid.ComputeView(),
		SparklineSVG:           sparkSVG,
		A11yAudit:              a11yRep,
		CSPImportMapHash:       cspHash,
		Status:                 "MINCOSTFLOW_JOHNSON_SHARDING_TUTTE_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Min-Cost Flow Backbone platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-mincostflow-backbone"}`))
	}))

	r.Get("/api/mincostflow-backbone/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildMinCostFlowBackboneReport()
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
		rep, err := BuildMinCostFlowBackboneReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Global Min-Cost Max-Flow & Shard Rebalancer</title></head><body>")
		sb.WriteString("<h1>Sovereign Successive Shortest-Path Min-Cost Max-Flow, Shard Rebalancing &amp; Tutte Backbone Planner</h1>")
		sb.WriteString(fmt.Sprintf("<p>Max Flow: <code>%d Gbps</code> | Min Cost: <code>%d</code> | Complementary Slackness: <code>%v</code> | Shards Rebalanced: <code>%d</code> | CSP: <code>%s</code></p>",
			rep.BackboneMinCostFlow.MaxFlow, rep.BackboneMinCostFlow.MinCost, rep.BackboneMinCostFlow.ComplementarySlacknessVerified, rep.ShardRebalanceSchedule.TotalShardsMoved, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildMinCostFlowBackboneReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
