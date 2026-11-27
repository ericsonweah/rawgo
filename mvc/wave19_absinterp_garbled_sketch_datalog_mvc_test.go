package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/datalog"
	"github.com/ericsonweah/rawgo/primitives/garbled"
	"github.com/ericsonweah/rawgo/primitives/sketch"
)

func TestWave19MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave19MVC",
		"APP_SECRET": "wave19-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	bundle := app.RegisterWave19AbsInterpGarbledSketchAndDatalogRuntime()
	_ = bundle

	// 1. Abstract Interpretation & Octagon Guardrail Verifier
	absOut, err := app.ExecuteOperation(ctx, "wave19.absinterp.verify_guardrails", map[string]any{
		"spec": absinterp.GuardrailVerifierSpec{PolicyName: "mvc-pid", Preset: "clamped_hysteresis_autoscaler"},
	})
	if err != nil {
		t.Fatalf("wave19.absinterp.verify_guardrails: %v", err)
	}
	absRep := absOut.(*absinterp.GuardrailVerificationReport)
	if !absRep.GatePassed || absRep.SafetyScorePct != 100 {
		t.Fatalf("expected PROVEN_BOUNDED_STABLE 100%%, got %+v", absRep)
	}

	// 2. Garbled Circuits Multi-Cloud SLA Reserve Auction
	gcOut, err := app.ExecuteOperation(ctx, "wave19.garbled.sla_auction", map[string]any{
		"spec": garbled.SLAReserveAuctionSpec{AuctionLabel: "mvc-sla", Preset: "competitive_baremetal_reserve_clear"},
	})
	if err != nil {
		t.Fatalf("wave19.garbled.sla_auction: %v", err)
	}
	gcRep := gcOut.(*garbled.SLAReserveAuctionReport)
	if !gcRep.ReserveCleared || gcRep.Verdict != "CLEARED_PRIVATE_RESERVE" {
		t.Fatalf("expected CLEARED_PRIVATE_RESERVE, got %+v", gcRep)
	}

	// 3. Streaming Count-Min / HyperLogLog DDoS Sketch Telemetry + HTTP route
	skOut, err := app.ExecuteOperation(ctx, "wave19.sketch.ddos_window", map[string]any{
		"spec": sketch.DDoSSketchTelemetrySpec{WindowLabel: "mvc-ddos", Preset: "volumetric_syn_amplification_flood"},
	})
	if err != nil {
		t.Fatalf("wave19.sketch.ddos_window: %v", err)
	}
	skRep := skOut.(*sketch.DDoSSketchTelemetryReport)
	if !skRep.MitigationTriggered || skRep.Verdict != "MITIGATED_VOLUMETRIC_HEAVY_HITTER" {
		t.Fatalf("expected MITIGATED_VOLUMETRIC_HEAVY_HITTER, got %+v", skRep)
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/sketch/ddos-probe?preset=organic_multi_tenant_traffic", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	var httpRep sketch.DDoSSketchTelemetryReport
	if err := json.Unmarshal(rec.Body.Bytes(), &httpRep); err != nil || httpRep.Verdict != "NOMINAL_SUBLINEAR_CLEAN" {
		t.Fatalf("unexpected /_rawgo/sketch/ddos-probe response: %+v err=%v", httpRep, err)
	}

	// 4. Stratified Semi-Naive Datalog Authorization & Provenance
	dlOut, err := app.ExecuteOperation(ctx, "wave19.datalog.authz_provenance", map[string]any{
		"spec": datalog.DeductiveAuthzSpec{PolicyLabel: "mvc-authz", Preset: "transitive_jit_delegation_allow"},
	})
	if err != nil {
		t.Fatalf("wave19.datalog.authz_provenance: %v", err)
	}
	dlRep := dlOut.(*datalog.DeductiveAuthzReport)
	if !dlRep.Authorized || dlRep.Verdict != "ALLOW_PROVENANCE_CERTIFIED" || len(dlRep.MinimalRevocationCuts) == 0 {
		t.Fatalf("expected ALLOW_PROVENANCE_CERTIFIED with minimal revocation cuts, got %+v", dlRep)
	}
}
