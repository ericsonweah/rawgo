package mvc

import (
	"context"
	"time"

	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// RegisterWave10ObservabilityWasmDriftAndPQCRuntime composes standalone RawGo primitives/telemetry (W3C traces & waterfalls),
// primitives/wasm (fuel-metered edge WebAssembly plugins), primitives/reconcile (desired-state drift & self-healing),
// and primitives/pqc (hybrid Ed25519 + NIST FIPS 204 ML-DSA artifact attestations) onto an MVC App.
func (a *App) RegisterWave10ObservabilityWasmDriftAndPQCRuntime(
	traceReg *telemetry.HostTraceRegistry,
	wasmReg *wasm.HostEdgeWasmRegistry,
) {
	if a == nil {
		return
	}
	if traceReg != nil {
		a.RegisterOperation("w3c_traces.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return traceReg.HostMetrics(host), nil
		})
	}
	if wasmReg != nil {
		a.RegisterOperation("edge_wasm.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return wasmReg.HostMetrics(host), nil
		})
	}
	a.RegisterOperation("reconcile.evaluate_drift", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		specs, _ := input["specs"].([]reconcile.ResourceSpec)
		now, _ := input["now"].(time.Time)
		return reconcile.EvaluateDesiredStateDrift(specs, now), nil
	})
	a.RegisterOperation("pqc.sign_and_verify", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		key, _ := input["key"].(pqc.HybridPQCSigningKey)
		subject, _ := input["subject"].(string)
		shaHex, _ := input["artifact_sha256"].(string)
		now, _ := input["now"].(time.Time)
		att, err := pqc.SignHybridPQCArtifact(key, subject, shaHex, now)
		if err != nil {
			return nil, err
		}
		if err := pqc.VerifyHybridPQCArtifact(att, key.Ed25519PubHex, key.MLDSAPubBase64); err != nil {
			return nil, err
		}
		return att, nil
	})
}
