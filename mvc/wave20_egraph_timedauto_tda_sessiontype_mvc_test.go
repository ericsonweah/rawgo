package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/tda"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
)

func TestWave20MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave20MVC",
		"APP_SECRET": "wave20-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	_ = app.RegisterWave20EGraphTimedAutoTDAAndSessionTypeRuntime()

	// 1. E-Graph Equality Saturation + HTTP route
	egOut, err := app.ExecuteOperation(ctx, "wave20.egraph.optimize_routing", map[string]any{
		"spec": egraph.EdgeRoutingOptimizerSpec{PlanName: "mvc-waf", Preset: "redundant_waf_regex_and_route_chain"},
	})
	if err != nil {
		t.Fatalf("wave20.egraph.optimize_routing: %v", err)
	}
	egRep := egOut.(*egraph.EdgeRoutingOptimizationReport)
	if !egRep.EquivalenceVerified || egRep.LatencyReductionPct < 45.0 {
		t.Fatalf("expected >=45%% E-Graph latency reduction, got %+v", egRep)
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/egraph/optimize?preset=multi_region_header_canary_router", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	var httpRep egraph.EdgeRoutingOptimizationReport
	if err := json.Unmarshal(rec.Body.Bytes(), &httpRep); err != nil || !httpRep.EquivalenceVerified {
		t.Fatalf("unexpected /_rawgo/egraph/optimize response: %+v err=%v", httpRep, err)
	}

	// 2. Timed Automata DBM Lease/SLA Verifier
	taOut, err := app.ExecuteOperation(ctx, "wave20.timedauto.verify_lease", map[string]any{
		"spec": timedauto.LeaseFencingProtocolSpec{ProtocolName: "mvc-lease", Preset: "fenced_grace_disjoint_lease"},
	})
	if err != nil {
		t.Fatalf("wave20.timedauto.verify_lease: %v", err)
	}
	taRep := taOut.(*timedauto.LeaseFencingVerificationReport)
	if !taRep.GateAllowed || taRep.Verdict != "CERTIFIED_SPLIT_BRAIN_FREE" {
		t.Fatalf("expected CERTIFIED_SPLIT_BRAIN_FREE, got %+v", taRep)
	}

	// 3. TDA Persistent Homology Anomaly Detector
	tdaOut, err := app.ExecuteOperation(ctx, "wave20.tda.detect_phase_shift", map[string]any{
		"spec": tda.TopologicalAnomalySpec{WindowLabel: "mvc-3d", Preset: "phase_coupled_limit_cycle_oscillation"},
	})
	if err != nil {
		t.Fatalf("wave20.tda.detect_phase_shift: %v", err)
	}
	tdaRep := tdaOut.(*tda.TopologicalAnomalyReport)
	if !tdaRep.AnomalyDetected || tdaRep.Verdict != "ANOMALY_H1_LIMIT_CYCLE_DETECTED" {
		t.Fatalf("expected ANOMALY_H1_LIMIT_CYCLE_DETECTED, got %+v", tdaRep)
	}

	// 4. Multiparty Session Type Cutover Fidelity Checker
	stOut, err := app.ExecuteOperation(ctx, "wave20.sessiontype.verify_cutover", map[string]any{
		"spec": sessiontype.CutoverProtocolSpec{ProtocolName: "mvc-cutover", Preset: "well_typed_three_party_cutover"},
	})
	if err != nil {
		t.Fatalf("wave20.sessiontype.verify_cutover: %v", err)
	}
	stRep := stOut.(*sessiontype.CutoverProtocolFidelityReport)
	if !stRep.GatePassed || stRep.Verdict != "CERTIFIED_PROTOCOL_FIDELITY" {
		t.Fatalf("expected CERTIFIED_PROTOCOL_FIDELITY, got %+v", stRep)
	}
}
