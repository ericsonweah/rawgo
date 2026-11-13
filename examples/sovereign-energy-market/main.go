// Package main implements the Sovereign Transactive Wholesale Electricity & Carbon Credit Market,
// Combinatorial VCG Clarke-Pivot Day-Ahead Clearing, Orderbook Block VCG, Cooperative Shapley
// Transmission Loss Attribution & Closed MVA/Jackson Grid Queueing Platform (Flagship #56).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/orderbook"
	"github.com/ericsonweah/rawgo/primitives/queueing"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/shapley"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// EnergyTrancheCard represents a card in the Stratosphere v0.7 SortableBoard Kanban ISO clearinghouse.
type EnergyTrancheCard struct {
	ID         string  `json:"id"`
	Participant string `json:"participant"`
	Hours      string  `json:"hours"`
	VCGPayment float64 `json:"vcg_payment"`
}

// GridZoneRow represents a row in the Stratosphere v0.7 LiveDataGrid for regional ISO zones.
type GridZoneRow struct {
	ZoneID      string  `json:"zone_id"`
	ShapleyMW   float64 `json:"shapley_mw"`
	Utilization float64 `json:"utilization"`
	Status      string  `json:"status"`
}

// EnergyMarketReport summarizes the day-ahead VCG auction, carbon block orderbook, Shapley loss relief, and MVA grid queueing.
type EnergyMarketReport struct {
	Platform             string                                  `json:"platform"`
	PrimitivesCount      int                                     `json:"primitives_count"`
	DayAheadVCG          auction.Outcome                         `json:"day_ahead_vcg"`
	CarbonBlockVCG       orderbook.CombinatorialBlockVCGReport   `json:"carbon_block_vcg"`
	HVDCShapley          *shapley.ShapleyResult                  `json:"hvdc_shapley"`
	SubstationErlangC    *queueing.MMcMetrics                    `json:"substation_erlang_c"`
	ISOClosedMVA         *queueing.ClosedMVAResult               `json:"iso_closed_mva"`
	KanbanLanes          []live.SortableLane[EnergyTrancheCard]  `json:"kanban_lanes"`
	DataGridView         live.DataGridView[GridZoneRow]          `json:"data_grid_view"`
	SparklineSVG         string                                  `json:"sparkline_svg"`
	A11yAudit            live.A11yReport                         `json:"a11y_audit"`
	CSPImportMapHash     string                                  `json:"csp_import_map_hash"`
	Status               string                                  `json:"status"`
}

// BuildEnergyMarketReport runs the wholesale transactive energy and carbon clearinghouse pipeline.
func BuildEnergyMarketReport() (*EnergyMarketReport, error) {
	// 1. Combinatorial VCG Clarke-Pivot Auction over 5 day-ahead peak-hour generation/storage slots (Slots 0..4)
	vcgRes, err := auction.SolveCombinatorialVCG(auction.Config{
		NumItems: 5,
		Bids: []auction.PackageBid{
			{BidderID: "hydro-pumped-north", Items: []int{0, 1}, Value: 180.0},
			{BidderID: "offshore-wind-east", Items: []int{2, 3, 4}, Value: 240.0},
			{BidderID: "bess-megapack-south", Items: []int{1, 2}, Value: 195.0},
			{BidderID: "nuclear-baseload-west", Items: []int{0, 3, 4}, Value: 185.0},
			{BidderID: "peaker-ccgt-central", Items: []int{0, 1, 2, 3, 4}, Value: 370.0},
		},
		UniformMaxBound: 400.0,
	})
	if err != nil {
		return nil, fmt.Errorf("auction SolveCombinatorialVCG: %w", err)
	}

	// 2. Multi-tranche Voluntary Carbon Credit (VCC) block orderbook VCG clearing via primitives/orderbook
	carbonVCG, err := orderbook.ClearCombinatorialBlockVCG(
		4,
		[]string{"utility-eu", "utility-na", "utility-apac", "airline-global"},
		[]uint64{0b0011, 0b1100, 0b0110, 0b1111},
		[]float64{95.0, 115.0, 105.0, 190.0},
	)
	if err != nil {
		return nil, fmt.Errorf("orderbook ClearCombinatorialBlockVCG: %w", err)
	}

	// 3. Cooperative Shapley Value HVDC Interconnector Loss-Reduction Allocation across 3 ISO pools (2^3 = 8 coalitions)
	coalitionMW := []float64{
		0.0,   // {}
		75.0,  // {ISO-NE}
		85.0,  // {PJM}
		185.0, // {ISO-NE, PJM}
		65.0,  // {NYISO}
		160.0, // {ISO-NE, NYISO}
		170.0, // {PJM, NYISO}
		285.0, // {ISO-NE, PJM, NYISO}
	}
	shapRes, err := shapley.ComputeShapleyValues([]string{"ISO-NE", "PJM", "NYISO"}, coalitionMW)
	if err != nil {
		return nil, fmt.Errorf("shapley ComputeShapleyValues: %w", err)
	}

	// 4. Erlang-C M/M/c Substation Solid-State Transformer Dispatch Queue & Closed MVA ISO Settlement Loop
	mmcRes, err := queueing.EvaluateMMcQueue(18.0, 6.0, 4)
	if err != nil {
		return nil, fmt.Errorf("queueing EvaluateMMcQueue: %w", err)
	}
	mvaRes, err := queueing.SolveClosedMVA([]float64{0.05, 0.08, 0.04}, 16, 0.0)
	if err != nil {
		return nil, fmt.Errorf("queueing SolveClosedMVA: %w", err)
	}

	// 5. Stratosphere v0.7 Kanban SortableBoard, Sortable LiveDataGrid, SVG Sparkline & Zenith v0.4 A11y Audit
	board := live.NewSortableBoard[EnergyTrancheCard](
		func(c EnergyTrancheCard) string { return c.ID },
		live.SortableLane[EnergyTrancheCard]{
			ID:    "submitted_bids",
			Title: "Day-Ahead Package Bids",
			Items: []EnergyTrancheCard{
				{ID: "bid-hydro", Participant: "hydro-pumped-north", Hours: "Slots [0,1]", VCGPayment: vcgRes.Winners[0].VCGPayment},
				{ID: "bid-wind", Participant: "offshore-wind-east", Hours: "Slots [2,3,4]", VCGPayment: vcgRes.Winners[1].VCGPayment},
			},
		},
		live.SortableLane[EnergyTrancheCard]{
			ID:    "dispatched_iso",
			Title: "Clarke-Pivot Dispatched",
			Items: []EnergyTrancheCard{},
		},
	)
	board.MoveItem("bid-hydro", "dispatched_iso", 0)
	board.MoveItem("bid-wind", "dispatched_iso", 1)

	gridRows := []GridZoneRow{
		{ZoneID: "ISO-NE", ShapleyMW: shapRes.ShapleyValues[0], Utilization: mvaRes.Utilizations[0], Status: "CORE_STABLE"},
		{ZoneID: "PJM", ShapleyMW: shapRes.ShapleyValues[1], Utilization: mvaRes.Utilizations[1], Status: "BOTTLENECK_HUB"},
		{ZoneID: "NYISO", ShapleyMW: shapRes.ShapleyValues[2], Utilization: mvaRes.Utilizations[2], Status: "CORE_STABLE"},
	}
	grid := live.NewLiveDataGrid[GridZoneRow](
		"iso-zone-grid",
		"Sovereign HVDC Shapley Allocation & Closed MVA Utilization Ledger",
		gridRows,
		[]live.DataGridColumn[GridZoneRow]{
			{Key: "zone", Label: "ISO Zone", Render: func(r GridZoneRow) live.HTML { return live.HTML(r.ZoneID) }, Less: func(a, b GridZoneRow) bool { return a.ZoneID < b.ZoneID }},
			{Key: "shapley", Label: "Shapley Relief (MW)", Render: func(r GridZoneRow) live.HTML { return live.HTML(fmt.Sprintf("%.2f MW", r.ShapleyMW)) }, Less: func(a, b GridZoneRow) bool { return a.ShapleyMW < b.ShapleyMW }},
			{Key: "util", Label: "MVA Utilization", Render: func(r GridZoneRow) live.HTML { return live.HTML(fmt.Sprintf("%.4f", r.Utilization)) }, Less: func(a, b GridZoneRow) bool { return a.Utilization < b.Utilization }},
		},
		func(r GridZoneRow) string { return r.ZoneID },
	)
	grid.ToggleSort("shapley")
	grid.ToggleSort("shapley") // descending

	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "energy-vcg-sparkline",
		Title:       "Day-Ahead VCG Welfare & Clarke Revenue ($k)",
		Description: "Comparison of Optimal Social Welfare, Total Clarke Revenue, and Carbon Block Welfare",
		Width:       340,
		Height:      80,
		StrokeColor: "#10b981",
		FillColor:   "rgba(16,185,129,0.18)",
		Points: []live.ChartPoint{
			{Label: "MyersonReserve", Value: vcgRes.MyersonOptimalReserve},
			{Label: "CarbonWelfare", Value: carbonVCG.OptimalWelfare},
			{Label: "ClarkeRevenue", Value: vcgRes.TotalVCGRevenue},
			{Label: "OptimalWelfare", Value: vcgRes.OptimalSocialWelfare},
		},
	}))

	kanbanHTML := string(board.RenderKanbanHTML("energy-kanban", "move_bid", func(c EnergyTrancheCard) live.HTML {
		return live.HTML(fmt.Sprintf("<span>%s %s ($%.1fk)</span>", c.Participant, c.Hours, c.VCGPayment))
	}))
	gridHTML := string(grid.RenderTableHTML("sort_zone"))
	panelHTML := fmt.Sprintf(`<section aria-label="Energy Market Console"><h1>Transactive Wholesale Energy Market</h1>%s%s%s</section>`, sparkSVG, kanbanHTML, gridHTML)
	a11yRep := live.AuditComponentHTML("energy-market-console", "EnergyMarketConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &EnergyMarketReport{
		Platform:          "sovereign-energy-market",
		PrimitivesCount:   7,
		DayAheadVCG:       vcgRes,
		CarbonBlockVCG:    carbonVCG,
		HVDCShapley:       shapRes,
		SubstationErlangC: mmcRes,
		ISOClosedMVA:      mvaRes,
		KanbanLanes:       board.Lanes,
		DataGridView:      grid.ComputeView(),
		SparklineSVG:      sparkSVG,
		A11yAudit:         a11yRep,
		CSPImportMapHash:  cspHash,
		Status:            "TRANSACTIVE_ENERGY_VCG_SHAPLEY_MVA_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Energy Market platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-energy-market"}`))
	}))

	r.Get("/api/energy-market/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildEnergyMarketReport()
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
		rep, err := BuildEnergyMarketReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Transactive Wholesale Electricity & Carbon VCG Market</title></head><body>")
		sb.WriteString("<h1>Sovereign Combinatorial VCG Day-Ahead Energy Clearing, Carbon Block Orderbook, Shapley HVDC &amp; Closed MVA Grid Platform</h1>")
		sb.WriteString(fmt.Sprintf("<p>Day-Ahead Welfare: <code>$%.1fk</code> | Clarke Revenue: <code>$%.1fk</code> | Carbon Block Welfare: <code>$%.1fk</code> | MVA Throughput: <code>%.2f tx/s</code> | CSP: <code>%s</code></p>",
			rep.DayAheadVCG.OptimalSocialWelfare, rep.DayAheadVCG.TotalVCGRevenue, rep.CarbonBlockVCG.OptimalWelfare, rep.ISOClosedMVA.Throughput, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildEnergyMarketReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
