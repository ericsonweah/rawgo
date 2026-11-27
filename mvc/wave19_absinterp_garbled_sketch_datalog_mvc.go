package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/datalog"
	"github.com/ericsonweah/rawgo/primitives/garbled"
	"github.com/ericsonweah/rawgo/primitives/sketch"
)

// Wave19RuntimeBundle composes standalone Abstract Interpretation & Octagon Guardrail Verifier,
// Yao Garbled Circuits Multi-Cloud SLA Reserve Auction, Streaming Count-Min/HyperLogLog DDoS Sketch Telemetry,
// and Stratified Semi-Naive Datalog Provenance Authorization onto mvc.App.
type Wave19RuntimeBundle struct {
	VerifyGuardrails      func(spec absinterp.GuardrailVerifierSpec) (*absinterp.GuardrailVerificationReport, error)
	EvaluateSLAAuction    func(spec garbled.SLAReserveAuctionSpec) (*garbled.SLAReserveAuctionReport, error)
	AnalyzeDDoSSketches   func(spec sketch.DDoSSketchTelemetrySpec) (*sketch.DDoSSketchTelemetryReport, error)
	EvaluateDatalogAuthz  func(spec datalog.DeductiveAuthzSpec) (*datalog.DeductiveAuthzReport, error)
}

// RegisterWave19AbsInterpGarbledSketchAndDatalogRuntime wires the Wave 19 standalone primitives onto mvc.App.
func (a *App) RegisterWave19AbsInterpGarbledSketchAndDatalogRuntime() Wave19RuntimeBundle {
	bundle := Wave19RuntimeBundle{
		VerifyGuardrails:     absinterp.VerifyAutoscalerAndRateLimiterGuardrails,
		EvaluateSLAAuction:   garbled.EvaluateMultiCloudSLAReserveAuction,
		AnalyzeDDoSSketches:  sketch.AnalyzeStreamingDDoSSketchWindow,
		EvaluateDatalogAuthz: datalog.EvaluateDeductiveAuthzProvenance,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/sketch/ddos-probe", func(w http.ResponseWriter, r *http.Request) {
		preset := r.URL.Query().Get("preset")
		rep, err := sketch.AnalyzeStreamingDDoSSketchWindow(sketch.DDoSSketchTelemetrySpec{
			WindowLabel: "mvc-edge-probe",
			Preset:      preset,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	a.RegisterOperation("wave19.absinterp.verify_guardrails", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(absinterp.GuardrailVerifierSpec)
		return absinterp.VerifyAutoscalerAndRateLimiterGuardrails(spec)
	})

	a.RegisterOperation("wave19.garbled.sla_auction", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(garbled.SLAReserveAuctionSpec)
		return garbled.EvaluateMultiCloudSLAReserveAuction(spec)
	})

	a.RegisterOperation("wave19.sketch.ddos_window", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(sketch.DDoSSketchTelemetrySpec)
		return sketch.AnalyzeStreamingDDoSSketchWindow(spec)
	})

	a.RegisterOperation("wave19.datalog.authz_provenance", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(datalog.DeductiveAuthzSpec)
		return datalog.EvaluateDeductiveAuthzProvenance(spec)
	})

	return bundle
}
