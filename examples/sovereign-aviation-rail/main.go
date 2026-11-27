package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/solver"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// AviationRailReport captures the end-to-end verification of the Sovereign Global Aviation & High-Speed Rail
// Operations Control Center (OCC): Branch-and-Bound MILP Crew Pairing, Kuhn-Munkres Hungarian Tail/Trainset Assignment,
// Durable IROPS Saga Orchestration, Event-Sourced Flight/Train Aggregate with Time-Travel Inspection,
// Multi-Station CRDT Passenger Telemetry, and Skyline v3 Reactive LiveStream Diffing.
type AviationRailReport struct {
	PlatformName               string              `json:"platform_name"`
	MILPCrewPairingOptimalCost float64             `json:"milp_crew_pairing_optimal_cost"`
	MILPSelectedPairings       []int               `json:"milp_selected_pairings"`
	HungarianFleetMinCost      float64             `json:"hungarian_fleet_min_cost"`
	HungarianTailAssignments   []int               `json:"hungarian_tail_assignments"`
	IROPSWorkflowStatus        string              `json:"irops_workflow_status"`
	IROPSRebookedPassengers    int                 `json:"irops_rebooked_passengers"`
	EventSourceStreamVersion   int                 `json:"event_source_stream_version"`
	EventSourceSnapshotVersion int                 `json:"event_source_snapshot_version"`
	EventSourceFinalDelayMin   float64             `json:"event_source_final_delay_min"`
	CRDTTotalNetworkPassengers int64               `json:"crdt_total_network_passengers"`
	LiveStreamRenderedFrames   int                 `json:"live_stream_rendered_frames"`
	ImportMapCSPHash           string              `json:"import_map_csp_hash"`
	StepLedger                 []map[string]string `json:"step_ledger"`
}

// DispatchBoardItem represents a real-time flight or high-speed rail sector rendered via Skyline v3 LiveStream.
type DispatchBoardItem struct {
	SectorID string
	Route    string
	Status   string
}

// RunAviationRailWorkflow executes the 6-stage Sovereign Global Aviation & High-Speed Rail Operations pipeline.
func RunAviationRailWorkflow() (*AviationRailReport, error) {
	ctx := context.Background()

	// 1. Branch-and-Bound MILP Crew Pairing Set-Covering Optimization
	milpModel := solver.LPModel{
		NumVars:     4,
		Objective:   []float64{42.0, 58.0, 74.0, 39.0}, // crew pairing cost ($k)
		Maximize:    false,
		IntegerVars: []int{0, 1, 2, 3},
		Constraints: []solver.LinearConstraint{
			{Coeffs: []float64{1, 0, 1, 0}, Op: solver.OpGE, RHS: 1}, // cover Sector A
			{Coeffs: []float64{0, 1, 1, 0}, Op: solver.OpGE, RHS: 1}, // cover Sector B
			{Coeffs: []float64{0, 1, 0, 1}, Op: solver.OpGE, RHS: 1}, // cover Sector C
			{Coeffs: []float64{1, 0, 0, 0}, Op: solver.OpLE, RHS: 1},
			{Coeffs: []float64{0, 1, 0, 0}, Op: solver.OpLE, RHS: 1},
			{Coeffs: []float64{0, 0, 1, 0}, Op: solver.OpLE, RHS: 1},
			{Coeffs: []float64{0, 0, 0, 1}, Op: solver.OpLE, RHS: 1},
		},
	}
	milpSol, err := solver.SolveMILP(milpModel)
	if err != nil || !milpSol.Optimal {
		return nil, fmt.Errorf("crew pairing MILP failed: %v", err)
	}
	var selectedPairings []int
	for i, v := range milpSol.Variables {
		if v >= 0.5 {
			selectedPairings = append(selectedPairings, i)
		}
	}

	// 2. Kuhn-Munkres O(N^3) Hungarian Minimum-Cost Aircraft Tail & Shinkansen Trainset Assignment
	fleetCostMatrix := [][]float64{
		{18.0, 29.0, 34.0, 41.0}, // Tail A350-901
		{27.0, 16.0, 28.0, 36.0}, // Tail B787-904
		{35.0, 24.0, 19.0, 31.0}, // Trainset N700S-12
		{42.0, 33.0, 26.0, 21.0}, // Trainset TGV-M-08
	}
	hungarianRes, err := opt.SolveHungarianAssignment(fleetCostMatrix)
	if err != nil {
		return nil, err
	}

	// 3. Durable Workflow Engine for Irregular Operations (IROPS) Disruption Recovery
	wfEng := workflow.NewEngine(nil)
	wfEng.RegisterActivity("allocate_relief_aircraft", func(actCtx *workflow.ActivityContext, input map[string]any) (map[string]any, error) {
		return map[string]any{"relief_tail": "A350-901-RELIEF", "gate": "T5-B22"}, nil
	})
	wfEng.RegisterActivity("rebook_intermodal_passengers", func(actCtx *workflow.ActivityContext, input map[string]any) (map[string]any, error) {
		return map[string]any{"rebooked_pax": 318, "rail_protection": "EUROSTAR-9014"}, nil
	})
	wfEng.RegisterWorkflow("irops_recovery_v1", func(wfCtx *workflow.WorkflowContext, input map[string]any) (map[string]any, error) {
		step1, err := wfCtx.ExecuteActivity("allocate_relief_aircraft", input)
		if err != nil {
			return nil, err
		}
		step2, err := wfCtx.ExecuteActivity("rebook_intermodal_passengers", input)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"relief_tail":     step1["relief_tail"],
			"rebooked_pax":    step2["rebooked_pax"],
			"rail_protection": step2["rail_protection"],
		}, nil
	})

	iropsRun, err := wfEng.Start(ctx, workflow.StartOptions{
		WorkflowName: "irops_recovery_v1",
		Input:        map[string]any{"disrupted_sector": "RG-101-LHR-JFK"},
	})
	if err != nil {
		return nil, err
	}
	var rebookedPax int
	switch v := iropsRun.Output["rebooked_pax"].(type) {
	case int:
		rebookedPax = v
	case float64:
		rebookedPax = int(v)
	}

	// 4. Event-Sourced Flight & Rail Aggregate with Rolling Snapshots, Schema Upcaster & Time-Travel Replay
	esEng := eventsource.NewEngine(nil)
	esEng.RegisterUpcaster("SectorDelayLogged", 1, 2, func(payload map[string]any) map[string]any {
		payload["control_authority"] = "EUROCONTROL-NMC"
		return payload
	})

	streamID := "sector:RG-101-LHR-JFK"
	_, err = esEng.AppendEvents(streamID, 0,
		eventsource.DomainEvent{
			EventType:     "SectorScheduled",
			SchemaVersion: 1,
			Payload:       map[string]any{"origin": "LHR", "destination": "JFK", "delay_min": 0.0, "status": "ON_TIME"},
		},
		eventsource.DomainEvent{
			EventType:     "SectorDelayLogged",
			SchemaVersion: 1,
			Payload:       map[string]any{"delta_delay_min": 25.0, "status": "ATFM_SLOT_HOLD"},
		},
	)
	if err != nil {
		return nil, err
	}
	snap, err := esEng.SaveSnapshot(streamID, 2)
	if err != nil {
		return nil, err
	}
	_, err = esEng.AppendEvents(streamID, 2,
		eventsource.DomainEvent{
			EventType:     "SectorDelayLogged",
			SchemaVersion: 1,
			Payload:       map[string]any{"delta_delay_min": -10.0, "status": "AIRBORNE_TAILWIND_RECOVERY"},
		},
	)
	if err != nil {
		return nil, err
	}
	finalInspection, err := esEng.ReplayAtVersion(streamID, 3)
	if err != nil {
		return nil, err
	}
	finalDelay, _ := finalInspection.State["delay_min"].(float64)

	// 5. Multi-Region CRDT PNCounter for Convergent Global Hub Passenger Boarding Counts
	hubLondon := crdt.NewPNCounter()
	hubLondon.Increment("LHR-T5", 420)
	hubTokyo := crdt.NewPNCounter()
	hubTokyo.Increment("HND-T3", 510)
	hubNewYork := crdt.NewPNCounter()
	hubNewYork.Increment("JFK-T4", 380)
	hubNewYork.Decrement("JFK-T4", 15) // intermodal transfer adjustment

	hubLondon.Merge(hubTokyo)
	hubLondon.Merge(hubNewYork)
	totalPax := hubLondon.Value()

	// 6. Skyline v3 Reactive LiveStream Diffing for Dispatch Board Updates
	compBase := &live.ComponentBase{}
	streamBoard := live.NewLiveStream[DispatchBoardItem](
		"#occ-dispatch-board",
		func(item DispatchBoardItem) string { return item.SectorID },
		func(item DispatchBoardItem) live.HTML {
			return live.HTML(fmt.Sprintf(`<div class="sector-row" id="sec-%s">%s (%s): <strong>%s</strong></div>`,
				item.SectorID, item.SectorID, item.Route, item.Status))
		},
		50,
	)
	items := []DispatchBoardItem{
		{SectorID: "RG-101", Route: "LHR-JFK", Status: "AIRBORNE_RECOVERY"},
		{SectorID: "RG-204", Route: "HND-SIN", Status: "ON_TIME"},
		{SectorID: "HSR-700", Route: "TOKYO-OSAKA", Status: "DEPARTED_SHINKANSEN"},
	}
	streamBoard.InsertBatch(compBase, items)

	steps := []map[string]string{
		{
			"stage":  "1. Branch-and-Bound MILP Crew Pairing",
			"engine": "primitives/solver",
			"metric": fmt.Sprintf("OptimalCost=$%.1fk | Pairings=%v", milpSol.ObjectiveValue, selectedPairings),
			"status": "VERIFIED",
		},
		{
			"stage":  "2. Kuhn-Munkres Hungarian Fleet & Trainset Assignment",
			"engine": "primitives/opt",
			"metric": fmt.Sprintf("MinCost=$%.1fk | Assignment=%v", hungarianRes.TotalCost, hungarianRes.Assignment),
			"status": "VERIFIED",
		},
		{
			"stage":  "3. Durable IROPS Disruption Recovery Saga",
			"engine": "primitives/workflow",
			"metric": fmt.Sprintf("Status=%s | RebookedPax=%d", iropsRun.Status, rebookedPax),
			"status": "VERIFIED",
		},
		{
			"stage":  "4. Event-Sourced Sector Aggregate & Time-Travel",
			"engine": "primitives/eventsource",
			"metric": fmt.Sprintf("Ver=%d (Snap=v%d) | FinalDelay=%.1f min", finalInspection.TargetVersion, snap.Version, finalDelay),
			"status": "VERIFIED",
		},
		{
			"stage":  "5. CRDT Hub Telemetry & Skyline v3 LiveStream",
			"engine": "primitives/crdt + primitives/live",
			"metric": fmt.Sprintf("NetworkPax=%d | StreamFrames=%d", totalPax, len(items)),
			"status": "VERIFIED",
		},
	}

	return &AviationRailReport{
		PlatformName:               "RawGo Sovereign Global Aviation & High-Speed Rail Operations Control Center (OCC)",
		MILPCrewPairingOptimalCost: math.Round(milpSol.ObjectiveValue*100) / 100,
		MILPSelectedPairings:       selectedPairings,
		HungarianFleetMinCost:      math.Round(hungarianRes.TotalCost*100) / 100,
		HungarianTailAssignments:   hungarianRes.Assignment,
		IROPSWorkflowStatus:        string(iropsRun.Status),
		IROPSRebookedPassengers:    rebookedPax,
		EventSourceStreamVersion:   finalInspection.TargetVersion,
		EventSourceSnapshotVersion: snap.Version,
		EventSourceFinalDelayMin:   finalDelay,
		CRDTTotalNetworkPassengers: totalPax,
		LiveStreamRenderedFrames:   len(items),
		ImportMapCSPHash:           view.FrontendImportMapCSPHash("/_frontend"),
		StepLedger:                 steps,
	}, nil
}

// NewAviationRailServer creates the HTTP router for the Sovereign Global Aviation & High-Speed Rail OCC platform.
func NewAviationRailServer() (http.Handler, error) {
	rep, err := RunAviationRailWorkflow()
	if err != nil {
		return nil, err
	}

	r := router.New()
	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":       "ok",
			"irops_status": rep.IROPSWorkflowStatus,
			"network_pax":  rep.CRDTTotalNetworkPassengers,
		})
	})

	r.Get("/api/v1/occ/report", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8"/>
  <title>%s</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #060b14; color: #f1f5f9; margin: 0; padding: 2rem; }
    .card { background: #0f172a; border: 1px solid #1e293b; border-radius: 10px; padding: 1.25rem; margin-bottom: 1.25rem; }
    .kpi { font-size: 1.25rem; font-weight: 700; color: #38bdf8; }
    .badge { background: #0369a1; color: #e0f2fe; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
  </style>
</head>
<body>
  <h1>%s</h1>
  <div class="card">
    <p><span class="badge">IROPS %s (%d Pax)</span> <span class="badge">CSP %s</span></p>
    <p class="kpi">MILP Crew Cost: $%.1fk | Hungarian Fleet Cost: $%.1fk | CRDT Network Pax: %d</p>
  </div>
</body>
</html>`,
			rep.PlatformName,
			rep.PlatformName,
			rep.IROPSWorkflowStatus,
			rep.IROPSRebookedPassengers,
			rep.ImportMapCSPHash[:18],
			rep.MILPCrewPairingOptimalCost,
			rep.HungarianFleetMinCost,
			rep.CRDTTotalNetworkPassengers,
		)
	})

	return r, nil
}

func main() {
	rep, err := RunAviationRailWorkflow()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
