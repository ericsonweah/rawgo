package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/bdd"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/spatial"
	"github.com/ericsonweah/rawgo/primitives/spectral"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// EDASiliconSummary captures the verified state of the Sovereign Semiconductor EDA,
// Logic Equivalence (#SAT/ROBDD), Petri-Net Timing & Spectral Placement Foundry.
type EDASiliconSummary struct {
	TapeoutID string `json:"tapeout_id"`

	// 1. Canonical ROBDD Formal Logic Equivalence Checking (LEC) & #SAT Model Counting
	ALUSpecEquivalentToGateNetlist bool   `json:"alu_spec_equivalent_to_gate_netlist"`
	CarryOutSatCount               uint64 `json:"carry_out_sat_count"`
	ROBDDNodeCount                 int    `json:"robdd_node_count"`

	// 2. E-Graph Equality Saturation RTL Datapath Strength Reduction
	RTLOriginalExpr   string  `json:"rtl_original_expr"`
	RTLOptimizedExpr  string  `json:"rtl_optimized_expr"`
	RTLOptimalLatency float64 `json:"rtl_optimal_latency"`
	EGraphClasses     int     `json:"egraph_classes"`

	// 3. Cousot-Cousot Abstract Interpretation & DBM Timing/Buffer Bounds Verification
	HLSWideningIters       int   `json:"hls_widening_iters"`
	HLSSRAMBoundsSafe      bool  `json:"hls_sram_bounds_safe"`
	DBMClockSkewConsistent bool  `json:"dbm_clock_skew_consistent"`
	DBMMaxStageSkewPs      int64 `json:"dbm_max_stage_skew_ps"`

	// 4. Petri-Net Network-on-Chip (NoC) Router Deadlock & Token Conservation Prover
	NoCReachableStates int  `json:"noc_reachable_states"`
	NoCDeadlockFree    bool `json:"noc_deadlock_free"`
	NoCKBound          int  `json:"noc_k_bound"`
	NoCInvariantsHold  bool `json:"noc_invariants_hold"`

	// 5. Spectral Fiedler VLSI Die Min-Cut Partitioning & Hungarian Pin Assignment
	FiedlerLambda2         float64 `json:"fiedler_lambda2"`
	CheegerConductance     float64 `json:"cheeger_conductance"`
	CheegerInequalityHolds bool    `json:"cheeger_inequality_holds"`
	HungarianRoutingCostUm float64 `json:"hungarian_routing_cost_um"`

	// 6. Hilbert R-Tree Macro DRC Check & Sutherland-Hodgman Lithography Reticle Clipping
	DRCIntersectingMacros int     `json:"drc_intersecting_macros"`
	ReticleClippedAreaUm2 float64 `json:"reticle_clipped_area_um2"`
	FrontendImportMapHash string  `json:"frontend_import_map_hash"`
}

// RunEDASiliconWorkflow executes the complete RTL-to-GDSII formal verification and physical design flow.
func RunEDASiliconWorkflow() (*EDASiliconSummary, error) {
	summary := &EDASiliconSummary{
		TapeoutID: "SOVEREIGN-RISCV-AI-TENSOR-CORE-2NM",
	}

	// =========================================================================
	// 1. Canonical ROBDD Formal Logic Equivalence Checking (LEC) & #SAT
	// =========================================================================
	mgr := bdd.NewManager()
	varMap := map[string]int{"a": 0, "b": 1, "cin": 2}
	rtlCout, varMap, err := mgr.CompileFormula("(a & b) | (cin & (a ^ b))", varMap)
	if err != nil {
		return nil, fmt.Errorf("bdd compile rtl: %w", err)
	}
	gateCout, varMap, err := mgr.CompileFormula("(a & b) | (a & cin) | (b & cin)", varMap)
	if err != nil {
		return nil, fmt.Errorf("bdd compile gate: %w", err)
	}
	deMorganLHS, varMap, err := mgr.CompileFormula("!(a & b)", varMap)
	if err != nil {
		return nil, err
	}
	deMorganRHS, varMap, err := mgr.CompileFormula("!a | !b", varMap)
	if err != nil {
		return nil, err
	}

	summary.ALUSpecEquivalentToGateNetlist = mgr.AreEquivalent(rtlCout, gateCout) && mgr.AreEquivalent(deMorganLHS, deMorganRHS)
	summary.CarryOutSatCount = mgr.SatCount(rtlCout, 3)
	summary.ROBDDNodeCount = mgr.NodeCount()

	// =========================================================================
	// 2. E-Graph Equality Saturation RTL Datapath Strength Reduction
	// =========================================================================
	eg := egraph.NewEGraph()
	rtlOrig := "(+ (/ (* (+ regA 0) 2) 2) (- regB regB))"
	origAST, err := egraph.ParseExpr(rtlOrig)
	if err != nil {
		return nil, fmt.Errorf("egraph parse: %w", err)
	}
	rootID := eg.AddExpr(origAST)
	satRep := eg.Saturate(egraph.StandardAlgebraicRules(), 15, 2000)
	optAST, optCost := eg.ExtractOptimal(rootID, egraph.DefaultAlgebraicCost)
	summary.RTLOriginalExpr = rtlOrig
	summary.RTLOptimizedExpr = optAST.String()
	summary.RTLOptimalLatency = optCost
	summary.EGraphClasses = satRep.Classes

	// =========================================================================
	// 3. Cousot-Cousot Abstract Interpretation & DBM Clock-Skew Verification
	// =========================================================================
	loopRep := absinterp.AnalyzeLoopFixpoint(absinterp.LoopAnalysisSpec{
		IndexVar:       "mac_cycle",
		InitLow:        0,
		InitHigh:       0,
		GuardUpperExcl: 64,
		StepLow:        1,
		StepHigh:       1,
		AuxVars: map[string]absinterp.AffineTransfer{
			"sram_addr": {InitLow: 0, InitHigh: 0, Scale: 1, Offset: 0},
		},
		ArrayLengths:  map[string]int64{"tensor_sram_bank0": 64},
		AccessOffsets: map[string]int64{"tensor_sram_bank0": 0},
	})
	summary.HLSWideningIters = loopRep.WideningIterations
	summary.HLSSRAMBoundsSafe = loopRep.ArrayBoundsSafe

	dbm := absinterp.NewDBM([]string{"clk_fetch", "clk_decode", "clk_exec"})
	dbm.SetIntervalBounds("clk_fetch", absinterp.NewInterval(0, 10))
	dbm.AddDiffConstraint("clk_decode", "clk_fetch", 35)
	dbm.AddDiffConstraint("clk_exec", "clk_decode", 40)
	summary.DBMClockSkewConsistent = dbm.CloseFloydWarshall()
	summary.DBMMaxStageSkewPs = dbm.MaxDiff("clk_exec", "clk_fetch")

	// =========================================================================
	// 4. Petri-Net Network-on-Chip (NoC) Credit Flow-Control Verification
	// =========================================================================
	noc := petri.NewNet("NoC-Virtual-Channel-Credit-Loop")
	noc.AddPlace("vc_free_credits", 2, 2, false)
	noc.AddPlace("flit_in_flight", 0, 2, false)
	noc.AddPlace("flit_delivered", 0, 2, false)
	noc.AddTransition("inject_flit",
		map[string]int{"vc_free_credits": 1},
		map[string]int{"flit_in_flight": 1},
		nil,
	)
	noc.AddTransition("route_crossbar",
		map[string]int{"flit_in_flight": 1},
		map[string]int{"flit_delivered": 1},
		nil,
	)
	noc.AddTransition("return_credit",
		map[string]int{"flit_delivered": 1},
		map[string]int{"vc_free_credits": 1},
		nil,
	)
	petriRep := noc.Explore(500, petri.InvariantSpec{
		Name:      "credit_conservation",
		Places:    []string{"vc_free_credits", "flit_in_flight", "flit_delivered"},
		MaxTokens: 2,
	})
	summary.NoCReachableStates = petriRep.ReachableStates
	summary.NoCDeadlockFree = petriRep.DeadlockFree
	summary.NoCKBound = petriRep.KBound
	summary.NoCInvariantsHold = petriRep.InvariantsVerified

	// =========================================================================
	// 5. Spectral Fiedler VLSI Die Min-Cut Partitioning & Hungarian Assignment
	// =========================================================================
	netlistGraph, err := spectral.NewWeightedGraph(6)
	if err != nil {
		return nil, fmt.Errorf("spectral graph: %w", err)
	}
	_ = netlistGraph.AddUndirectedEdge(0, 1, 5.0)
	_ = netlistGraph.AddUndirectedEdge(1, 2, 5.0)
	_ = netlistGraph.AddUndirectedEdge(0, 2, 5.0)
	_ = netlistGraph.AddUndirectedEdge(3, 4, 5.0)
	_ = netlistGraph.AddUndirectedEdge(4, 5, 5.0)
	_ = netlistGraph.AddUndirectedEdge(3, 5, 5.0)
	_ = netlistGraph.AddUndirectedEdge(2, 3, 1.0)
	bisect, err := spectral.ComputeFiedlerBisection(netlistGraph)
	if err != nil {
		return nil, fmt.Errorf("spectral bisection: %w", err)
	}
	summary.FiedlerLambda2 = bisect.AlgebraicConnectivity
	summary.CheegerConductance = bisect.Conductance
	summary.CheegerInequalityHolds = bisect.CheegerSatisfied

	wirelengthCost := [][]float64{
		{12.0, 45.0, 60.0, 80.0},
		{40.0, 15.0, 55.0, 70.0},
		{65.0, 50.0, 18.0, 42.0},
		{85.0, 68.0, 38.0, 14.0},
	}
	hungRes, err := opt.SolveHungarianAssignment(wirelengthCost)
	if err != nil {
		return nil, fmt.Errorf("opt hungarian: %w", err)
	}
	summary.HungarianRoutingCostUm = hungRes.TotalCost

	// =========================================================================
	// 6. Hilbert R-Tree Macro DRC & Sutherland-Hodgman Reticle Clipping
	// =========================================================================
	rtree := spatial.NewRTree(4)
	rtree.Insert(spatial.Entry{ID: "macro-sram-l1", Bounds: spatial.Rect{MinX: 10, MinY: 10, MaxX: 110, MaxY: 90}})
	rtree.Insert(spatial.Entry{ID: "macro-tensor-alu", Bounds: spatial.Rect{MinX: 120, MinY: 10, MaxX: 240, MaxY: 90}})
	rtree.Insert(spatial.Entry{ID: "macro-pll-clock", Bounds: spatial.Rect{MinX: 60, MinY: 50, MaxX: 150, MaxY: 130}})

	drcHits := rtree.SearchIntersect(spatial.Rect{MinX: 50, MinY: 40, MaxX: 160, MaxY: 100})
	summary.DRCIntersectingMacros = len(drcHits)

	waferPoly := []spatial.Point{{X: 0, Y: 0}, {X: 120, Y: 0}, {X: 120, Y: 80}, {X: 0, Y: 80}}
	reticleWindow := spatial.Rect{MinX: 10, MinY: 10, MaxX: 110, MaxY: 60}
	clipped := spatial.ClipPolygonSutherlandHodgman(waferPoly, reticleWindow)
	summary.ReticleClippedAreaUm2 = spatial.PolygonArea(clipped)
	summary.FrontendImportMapHash = view.FrontendImportMapCSPHash("/_frontend")

	return summary, nil
}

// NewEDASiliconServer creates the HTTP foundry dashboard and JSON verification endpoints.
func NewEDASiliconServer() (http.Handler, *EDASiliconSummary, error) {
	summary, err := RunEDASiliconWorkflow()
	if err != nil {
		return nil, nil, err
	}

	r := router.New()
	r.Get("/api/eda-silicon/summary", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(summary)
	})
	r.Get("/foundry/:dieID/signoff", func(w http.ResponseWriter, req *http.Request) {
		dieID := router.Param(req, "dieID")
		importMap := view.FrontendImportMap("/_frontend")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>RawGo Semiconductor EDA Signoff — %s</title>
  %s
</head>
<body>
  <main data-tapeout="%s" data-die="%s">
    <h1>Sovereign Semiconductor EDA, ROBDD LEC &amp; Spectral VLSI Foundry (%s)</h1>
    <section id="signoff">
      <p>ROBDD Logic Equivalence: %t (#SAT=%d, Nodes=%d) | E-Graph RTL: %s -&gt; %s</p>
      <p>HLS SRAM Bounds Safe: %t | DBM Max Clock Skew: %d ps | NoC Deadlock-Free: %t (%d states)</p>
      <p>Fiedler Lambda2: %.4f (Cheeger=%t) | Hungarian Wirelength: %.1f um | Reticle Area: %.0f um^2</p>
    </section>
  </main>
</body>
</html>`, dieID, importMap, summary.TapeoutID, dieID, dieID,
			summary.ALUSpecEquivalentToGateNetlist, summary.CarryOutSatCount, summary.ROBDDNodeCount,
			summary.RTLOriginalExpr, summary.RTLOptimizedExpr,
			summary.HLSSRAMBoundsSafe, summary.DBMMaxStageSkewPs, summary.NoCDeadlockFree, summary.NoCReachableStates,
			summary.FiedlerLambda2, summary.CheegerInequalityHolds, summary.HungarianRoutingCostUm, summary.ReticleClippedAreaUm2)
	})
	r.MustCompile()

	return r, summary, nil
}

func main() {
	summary, err := RunEDASiliconWorkflow()
	if err != nil {
		fmt.Fprintf(os.Stderr, "eda-silicon failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("=== RawGo Sovereign Semiconductor EDA, ROBDD LEC & Spectral VLSI Foundry (%s) ===\n", summary.TapeoutID)
	fmt.Printf("[LEC/EGraph]  ROBDD Equivalent=%t (#SAT=%d) | E-Graph=%q -> %q (Cost=%.1f)\n",
		summary.ALUSpecEquivalentToGateNetlist, summary.CarryOutSatCount, summary.RTLOriginalExpr, summary.RTLOptimizedExpr, summary.RTLOptimalLatency)
	fmt.Printf("[HLS/NoC]     SRAM Safe=%t | DBM MaxSkew=%d ps | NoC DeadlockFree=%t (States=%d, KBound=%d)\n",
		summary.HLSSRAMBoundsSafe, summary.DBMMaxStageSkewPs, summary.NoCDeadlockFree, summary.NoCReachableStates, summary.NoCKBound)
	fmt.Printf("[VLSI/Layout] Fiedler Lambda2=%.4f (Cheeger=%t) | Hungarian=%.1f um | DRC=%d | Reticle=%.0f um^2\n",
		summary.FiedlerLambda2, summary.CheegerInequalityHolds, summary.HungarianRoutingCostUm, summary.DRCIntersectingMacros, summary.ReticleClippedAreaUm2)
}
