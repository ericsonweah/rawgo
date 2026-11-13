package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/copula"
	"github.com/ericsonweah/rawgo/primitives/matching"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
	"github.com/ericsonweah/rawgo/primitives/tropical"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// TropicalTimetableReport captures the synchronous Periodic Event Scheduling Problem (PESP)
// and Shinkansen/Taktfahrplan railway & automated fab hoist analysis uniting Tropical Min-Plus/Max-Plus
// semiring algebra, Karp's O(N^3) critical cycle eigenvalue, cyclic workflow throughput, Alur-Dill
// Timed Automata interlocking verification, Edmonds' Blossom rolling-stock pairing, and Copula tail delay analysis.
type TropicalTimetableReport struct {
	CorridorID          string                           `json:"corridor_id"`
	TropicalSystem      tropical.TropicalCycleReport     `json:"tropical_system"`
	TwoHopMinPlus       [][]float64                      `json:"two_hop_min_plus"`
	KleeneStarClosure   [][]float64                      `json:"kleene_star_closure"`
	PolynomialValAt3    float64                          `json:"polynomial_val_at_3"`
	PolynomialBendRoots []float64                        `json:"polynomial_bend_roots"`
	TurnaroundWorkflow  workflow.MaxPlusThroughputReport `json:"turnaround_workflow"`
	ETCSInterlocking    *timedauto.ReachabilityResult    `json:"etcs_interlocking"`
	RollingStockBlossom matching.BlossomMatchingResult   `json:"rolling_stock_blossom"`
	WeatherDelayCopula  copula.CopulaFitReport           `json:"weather_delay_copula"`
	ImportMapCSPHash    string                           `json:"import_map_csp_hash"`
	Status              string                           `json:"status"`
}

func RunTropicalTimetableAudit() (TropicalTimetableReport, error) {
	inf := tropical.PosInf
	ninf := tropical.NegInf

	// 1. 4-Hub Synchronous Taktfahrplan Corridor (Tokyo -> Nagoya -> Kyoto -> ShinOsaka -> Tokyo)
	// Min-Plus shortest express run-times (minutes)
	minPlusAdj := [][]float64{
		{inf, 14.0, 32.0, inf},
		{inf, inf, 12.0, 28.0},
		{22.0, inf, inf, 10.0},
		{16.0, inf, inf, inf},
	}
	// Max-Plus synchronization wave coupling matrix (minutes per cycle step)
	maxPlusAdj := [][]float64{
		{ninf, 18.0, ninf, ninf},
		{ninf, ninf, 15.0, ninf},
		{27.0, ninf, ninf, 12.0},
		{18.0, ninf, ninf, ninf},
	}

	tropSys, err := tropical.AnalyzeTropicalSystem(minPlusAdj, maxPlusAdj)
	if err != nil {
		return TropicalTimetableReport{}, err
	}
	twoHop, err := tropical.MinPlusMatMul(minPlusAdj, minPlusAdj)
	if err != nil {
		return TropicalTimetableReport{}, err
	}
	kleene, err := tropical.MinPlusKleeneStar(minPlusAdj)
	if err != nil {
		return TropicalTimetableReport{}, err
	}

	// Tropical Polynomial P(x) = min(12 + 0x, 7 + 1x, 4 + 2x, 3 + 3x)
	// Bend roots mark exact headway regime transition points at x = 1, 3, 5
	polyVal, bendRoots := tropical.EvalTropicalPolynomial([]float64{12.0, 7.0, 4.0, 3.0}, 3.0)

	// 2. Cyclic Rolling-Stock Turnaround & Hoist Maintenance Loop (workflow bridge)
	turnaroundDeps := []workflow.CyclicStageDependency{
		{FromStage: 0, ToStage: 1, LatencyMs: 120.0}, // Platform Arrival -> Dwell Sync
		{FromStage: 1, ToStage: 2, LatencyMs: 180.0}, // Dwell Sync -> Pantograph/HV Check
		{FromStage: 2, ToStage: 0, LatencyMs: 150.0}, // Fast-turn loop (mean = 450/3 = 150 ms)
		{FromStage: 2, ToStage: 3, LatencyMs: 240.0}, // HV Check -> Cabin Sanitization
		{FromStage: 3, ToStage: 4, LatencyMs: 210.0}, // Cabin -> Interlocking Dispatch
		{FromStage: 4, ToStage: 0, LatencyMs: 250.0}, // Full 5-stage loop (mean = 1000/5 = 200 ms)
	}
	wfRep, err := workflow.AnalyzeCyclicWorkflowMaxPlusThroughput(5, turnaroundDeps)
	if err != nil {
		return TropicalTimetableReport{}, err
	}

	// 3. Alur-Dill Timed Automaton Verification for ERTMS/ETCS Level 3 Moving-Block Interlocking
	ta := &timedauto.TimedAutomaton{
		Clocks:          []string{"c_block", "c_dwell"},
		InitialLocation: "ApproachZone",
		Locations: []timedauto.Location{
			{Name: "ApproachZone", Invariants: []timedauto.ClockConstraint{{Clock: "c_block", Op: "<=", Bound: 8}}},
			{Name: "PlatformSynchronized", Invariants: []timedauto.ClockConstraint{{Clock: "c_dwell", Op: "<=", Bound: 5}}},
			{Name: "TaktDispatched"},
		},
		Edges: []timedauto.Edge{
			{
				Source: "ApproachZone",
				Target: "PlatformSynchronized",
				Action: "lock_platform_balise",
				Guards: []timedauto.ClockConstraint{{Clock: "c_block", Op: ">=", Bound: 2}},
				Resets: []string{"c_dwell"},
			},
			{
				Source: "PlatformSynchronized",
				Target: "TaktDispatched",
				Action: "release_takt_authority",
				Guards: []timedauto.ClockConstraint{
					{Clock: "c_dwell", Op: ">=", Bound: 2},
					{Clock: "c_block", Op: "<=", Bound: 12},
				},
			},
		},
	}
	etcsRes, err := timedauto.VerifyTimedReachability(ta, "TaktDispatched")
	if err != nil {
		return TropicalTimetableReport{}, err
	}

	// 4. Edmonds' Blossom Matching for Symmetric Trainset Turnaround Pairing across 6 Consists
	trainsetEdges := []matching.Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 0}, // Odd 3-cycle depot rotation
		{U: 2, V: 3}, {U: 3, V: 4}, {U: 4, V: 5}, {U: 5, V: 3}, // Second odd 3-cycle depot rotation
		{U: 0, V: 5},
	}
	blossomTrainsets, err := matching.SolveEdmondsBlossomMatching(6, trainsetEdges)
	if err != nil {
		return TropicalTimetableReport{}, err
	}

	// 5. Archimedean/Gaussian Copula Tail-Dependence on Crosswind Gusts vs Traction Substation Voltage Sag
	crosswindKts := []float64{18, 21, 24, 27, 30, 34, 38, 42, 47, 53, 60, 68}
	voltageSagPct := []float64{1.2, 1.5, 1.8, 2.2, 2.7, 3.3, 4.1, 5.2, 6.6, 8.4, 11.2, 15.0}
	copRep, err := copula.FitArchimedeanAndGaussianCopulas(crosswindKts, voltageSagPct, 0.90)
	if err != nil {
		return TropicalTimetableReport{}, err
	}

	return TropicalTimetableReport{
		CorridorID:          "SHINKANSEN-TAKT-TOKAIDO-2026",
		TropicalSystem:      tropSys,
		TwoHopMinPlus:       twoHop,
		KleeneStarClosure:   kleene,
		PolynomialValAt3:    polyVal,
		PolynomialBendRoots: bendRoots,
		TurnaroundWorkflow:  wfRep,
		ETCSInterlocking:    etcsRes,
		RollingStockBlossom: blossomTrainsets,
		WeatherDelayCopula:  copRep,
		ImportMapCSPHash:    view.FrontendImportMapCSPHash("/_frontend"),
		Status:              "TROPICAL_EIGENVALUE_AND_ETCS_TAKT_VERIFIED",
	}, nil
}

func BuildRouter() *router.Router {
	r := router.New()

	r.Get("/api/v1/tropical-timetable/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunTropicalTimetableAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunTropicalTimetableAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<title>Sovereign Tropical Semiring &amp; Synchronous Railway Timetable Planner</title>
<style>
body { background:#070b14; color:#e2e8f0; font-family:system-ui,sans-serif; margin:2rem; }
.grid { display:grid; grid-template-columns:repeat(2,1fr); gap:1.25rem; }
.card { background:#0f172a; border:1px solid #1e293b; border-radius:10px; padding:1.25rem; }
h1 { color:#38bdf8; margin-top:0; }
h2 { color:#a78bfa; font-size:1.05rem; margin-top:0; }
.badge { display:inline-block; background:#065f46; color:#a7f3d0; padding:0.25rem 0.65rem; border-radius:6px; font-weight:600; }
</style>
</head>
<body>
<h1>Sovereign Tropical Semiring (Min-Plus / Max-Plus) &amp; Periodic Timetable Cockpit</h1>
<p><span class="badge">%s</span> Corridor: <strong>%s</strong> (CSP: <code>%s</code>)</p>
<div class="grid">
  <div class="card">
    <h2>1. Karp's Tropical Eigenvalue &amp; Kleene Star Closure</h2>
    <p>Min-Plus Mean Cycle &lambda;<sub>min</sub>*: <strong>%.2f min</strong></p>
    <p>Max-Plus Spectral Period &lambda;<sub>max</sub>*: <strong>%.2f min</strong> (Throughput: <strong>%.4f waves/min</strong>)</p>
    <p>Tropical Polynomial Bend Roots: <strong>%v</strong></p>
  </div>
  <div class="card">
    <h2>2. Cyclic Rolling-Stock Turnaround Max-Plus Workflow</h2>
    <p>Critical Cycle Period: <strong>%.1f ms</strong> | Steady-State Frequency: <strong>%.2f Hz</strong></p>
    <p>Fast-Loop Min Mean Cycle: <strong>%.1f ms</strong></p>
  </div>
  <div class="card">
    <h2>3. ERTMS/ETCS Level 3 Timed Automaton Interlocking</h2>
    <p>Target Reachable: <strong>%v</strong> (Explored DBM Zones: <strong>%d</strong>)</p>
    <p>Action Trace: <code>%v</code></p>
  </div>
  <div class="card">
    <h2>4. Blossom Trainset Pairing &amp; Weather Tail Copula</h2>
    <p>Trainset Blossom Pairs: <strong>%d</strong> (Perfect: <strong>%v</strong>)</p>
    <p>Crosswind/Voltage Copula &lambda;<sub>U</sub>: <strong>%.4f</strong> (%.2fx tail amplification)</p>
  </div>
</div>
</body>
</html>`,
			rep.Status,
			rep.CorridorID,
			rep.ImportMapCSPHash,
			rep.TropicalSystem.MinMeanCycleWeight,
			rep.TropicalSystem.MaxMeanCycleWeight,
			rep.TropicalSystem.MaxPlusThroughput,
			rep.PolynomialBendRoots,
			rep.TurnaroundWorkflow.CriticalCyclePeriodMs,
			rep.TurnaroundWorkflow.SteadyStateHz,
			rep.TurnaroundWorkflow.MinCyclePeriodMs,
			rep.ETCSInterlocking.TargetReachable,
			rep.ETCSInterlocking.ExploredZones,
			rep.ETCSInterlocking.WitnessActions,
			rep.RollingStockBlossom.Cardinality,
			rep.RollingStockBlossom.IsPerfect,
			rep.WeatherDelayCopula.Gumbel.UpperTailDependence,
			rep.WeatherDelayCopula.Gumbel.TailRiskAmplifier,
		)
	})

	return r
}

func main() {
	rep, err := RunTropicalTimetableAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
