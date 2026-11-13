package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/evt"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/matroid"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// SubseaBackboneReport summarizes the multi-domain subsea cable + LEO backbone synthesis, submodular ground-station selection, and optical handover verification.
type SubseaBackboneReport struct {
	TopologyID                      string      `json:"topology_id"`
	MatroidIntersectionRank         int         `json:"matroid_intersection_rank"`
	MatroidIntersectionAugments     int         `json:"matroid_intersection_augments"`
	MatroidIntersectionIsForest     bool        `json:"matroid_intersection_is_forest"`
	ConsortiumColorUsage            map[int]int `json:"consortium_color_usage"`
	RadoEdmondsMaxCapacityTbps      float64     `json:"rado_edmonds_max_capacity_tbps"`
	SubmodularSelectedStations      []int       `json:"submodular_selected_stations"`
	SubmodularCoveredPopulationM    float64     `json:"submodular_covered_population_m"`
	GraphBackboneSpanningRank       int         `json:"graph_backbone_spanning_rank"`
	OpticalHandoverTargetReachable  bool        `json:"optical_handover_target_reachable"`
	OpticalHandoverWitnessActions   []string    `json:"optical_handover_witness_actions"`
	RepeaterNoiseGPDExpectedShortMs float64     `json:"repeater_noise_gpd_expected_short_ms"`
	ImportMapCSPHash                string      `json:"import_map_csp_hash"`
}

// RunSubseaBackbonePipeline executes the Edmonds-Lawler matroid intersection, Rado-Edmonds greedy, submodular coverage, and Timed Automaton optical handover pipeline.
func RunSubseaBackbonePipeline() (*SubseaBackboneReport, error) {
	// 1. Edmonds-Lawler Graphic ∩ Partition Matroid Intersection (`primitives/matroid` + `primitives/graph`)
	// 6 continental landing hubs (0: NYC, 1: LON, 2: FRA, 3: SIN, 4: TYO, 5: SYD)
	// 3 cable consortium colors (Color 1: Atlantic-Consortium, Color 2: Eurasia-Consortium, Color 3: Pacific-LEO-Consortium)
	// Per-consortium anti-monopoly quota: at most 2 cables per consortium in the spanning tree (Rank = 5 edges for 6 vertices)
	cables := []matroid.ColoredEdge{
		{ID: 101, U: 0, V: 1, Color: 1, Weight: 140.0},
		{ID: 102, U: 0, V: 2, Color: 1, Weight: 120.0},
		{ID: 103, U: 1, V: 2, Color: 1, Weight: 160.0},
		{ID: 201, U: 1, V: 3, Color: 2, Weight: 110.0},
		{ID: 202, U: 2, V: 3, Color: 2, Weight: 130.0},
		{ID: 203, U: 2, V: 4, Color: 2, Weight: 105.0},
		{ID: 301, U: 3, V: 4, Color: 3, Weight: 150.0},
		{ID: 302, U: 4, V: 5, Color: 3, Weight: 135.0},
		{ID: 303, U: 0, V: 5, Color: 3, Weight: 95.0},
	}
	consortiumQuotas := map[int]int{1: 2, 2: 2, 3: 2}

	interRes, err := matroid.IntersectGraphicAndPartitionMatroids(6, cables, consortiumQuotas)
	if err != nil {
		return nil, fmt.Errorf("matroid intersection failed: %w", err)
	}

	// Rado-Edmonds maximum-weight spanning forest capacity (Tbps)
	greedyRes, err := matroid.SolveRadoEdmondsGreedy(6, cables)
	if err != nil {
		return nil, fmt.Errorf("Rado-Edmonds greedy failed: %w", err)
	}

	// Nemhauser-Wolsey-Fisher (1 - 1/e) monotone submodular LEO gateway ground-station placement
	regionPopWeights := []float64{45.0, 60.0, 35.0, 80.0, 50.0, 40.0, 70.0, 30.0}
	stationFootprints := [][]int{
		{0, 1, 2},    // Station 0: North Atlantic Gateway
		{2, 3, 4},    // Station 1: Indo-Pacific Gateway
		{4, 5, 6},    // Station 2: East Asia & Oceania Gateway
		{1, 5, 7},    // Station 3: Polar Relay Gateway
		{0, 3, 6, 7}, // Station 4: Equatorial High-Elevation Gateway
	}
	submodRes, err := matroid.MaximizeSubmodularCoverage(regionPopWeights, stationFootprints, 3)
	if err != nil {
		return nil, fmt.Errorf("submodular coverage failed: %w", err)
	}

	// Cross-primitive graph backbone synthesis (`primitives/graph`)
	provLinks := make([]graph.ProviderLink, len(cables))
	for i, c := range cables {
		provLinks[i] = graph.ProviderLink{ID: c.ID, U: c.U, V: c.V, Provider: c.Color}
	}
	graphBackbone := graph.ComputeDiversifiedSpanningBackbone(6, provLinks, consortiumQuotas)

	// 2. Alur-Dill Timed Automaton Verification of Subsea-to-LEO Optical Wavelength Handover (`primitives/timedauto`)
	handoverTA := &timedauto.TimedAutomaton{
		Clocks:          []string{"c_detect", "c_switch"},
		InitialLocation: "PrimarySubseaLit",
		Locations: []timedauto.Location{
			{
				Name: "PrimarySubseaLit",
				Invariants: []timedauto.ClockConstraint{
					{Clock: "c_detect", Op: "<=", Bound: 15},
				},
			},
			{
				Name: "WavelengthReconfig",
				Invariants: []timedauto.ClockConstraint{
					{Clock: "c_switch", Op: "<=", Bound: 25},
					{Clock: "c_detect", Op: "<=", Bound: 40},
				},
			},
			{
				Name: "LEOLaserBypassLocked",
			},
		},
		Edges: []timedauto.Edge{
			{
				Source: "PrimarySubseaLit",
				Target: "WavelengthReconfig",
				Action: "shunt_fault_detected",
				Guards: []timedauto.ClockConstraint{
					{Clock: "c_detect", Op: ">=", Bound: 5},
				},
				Resets: []string{"c_switch"},
			},
			{
				Source: "WavelengthReconfig",
				Target: "LEOLaserBypassLocked",
				Action: "lock_coherent_optical_isl",
				Guards: []timedauto.ClockConstraint{
					{Clock: "c_switch", Op: ">=", Bound: 10},
					{Clock: "c_detect", Op: "<=", Bound: 35},
				},
				Resets: []string{"c_switch"},
			},
		},
	}
	taRes, err := timedauto.VerifyTimedReachability(handoverTA, "LEOLaserBypassLocked")
	if err != nil {
		return nil, fmt.Errorf("optical handover timed automaton failed: %w", err)
	}

	// 3. Peaks-Over-Threshold GPD Tail-Latency Audit on Trans-Oceanic EDFA Repeater Jitter (`primitives/evt`)
	jitterSamplesMs := []float64{
		38.1, 38.4, 38.9, 39.2, 39.5, 39.8, 40.1, 40.5, 40.9, 41.2,
		42.5, 44.0, 46.2, 49.0, 52.8, 57.5, 63.0, 71.0,
	}
	gpdJitter, err := evt.FitPeaksOverThresholdGPD(jitterSamplesMs, 42.0, 0.99)
	if err != nil {
		return nil, fmt.Errorf("repeater jitter EVT failed: %w", err)
	}

	return &SubseaBackboneReport{
		TopologyID:                      "GLOBAL-SUBSEA-LEO-MESH-2026",
		MatroidIntersectionRank:         interRes.Rank,
		MatroidIntersectionAugments:     interRes.Augmentations,
		MatroidIntersectionIsForest:     interRes.IsForest,
		ConsortiumColorUsage:            interRes.ColorCounts,
		RadoEdmondsMaxCapacityTbps:      greedyRes.TotalWeight,
		SubmodularSelectedStations:      submodRes.SelectedIndices,
		SubmodularCoveredPopulationM:    submodRes.TotalValue,
		GraphBackboneSpanningRank:       graphBackbone.SpanningRank,
		OpticalHandoverTargetReachable:  taRes.TargetReachable,
		OpticalHandoverWitnessActions:   taRes.WitnessActions,
		RepeaterNoiseGPDExpectedShortMs: math.Round(gpdJitter.ExpectedShortfall*1e2) / 1e2,
		ImportMapCSPHash:                view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewSubseaBackboneRouter creates the HTTP router for the Sovereign Subsea & LEO Backbone Planner.
func NewSubseaBackboneRouter() *router.Router {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"service": "sovereign-subsea-backbone",
		})
	})

	r.Get("/api/v1/backbone/plan", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunSubseaBackbonePipeline()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/dashboard", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunSubseaBackbonePipeline()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>Sovereign Subsea Optical &amp; LEO Backbone Planner</title></head>
<body>
  <h1>Sovereign Subsea Optical &amp; LEO Backbone Planner</h1>
  <section id="matroid-intersection">
    <h2>Edmonds-Lawler Graphic &cap; Partition Matroid Intersection &amp; Submodular Gateway Placement</h2>
    <p>Topology: <strong>%s</strong> (CSP: <code>%s</code>)</p>
    <p>Spanning Forest Rank: %d (IsForest: %v) | Rado-Edmonds Max Capacity: %.1f Tbps | Covered Pop: %.1fM</p>
  </section>
  <section id="optical-handover">
    <h2>Alur-Dill Optical Wavelength Handover &amp; Repeater EVT Tail Jitter</h2>
    <p>LEO Laser Bypass Reachable: <strong>%v</strong> | 99%% GPD Expected Shortfall: %.2f ms</p>
  </section>
</body>
</html>`,
			rep.TopologyID,
			rep.ImportMapCSPHash[:18],
			rep.MatroidIntersectionRank,
			rep.MatroidIntersectionIsForest,
			rep.RadoEdmondsMaxCapacityTbps,
			rep.SubmodularCoveredPopulationM,
			rep.OpticalHandoverTargetReachable,
			rep.RepeaterNoiseGPDExpectedShortMs,
		)
	})

	return r
}

func main() {
	rep, err := RunSubseaBackbonePipeline()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
