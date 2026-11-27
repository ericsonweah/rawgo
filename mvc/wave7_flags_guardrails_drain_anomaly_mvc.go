package mvc

import (
	"context"
	"time"

	"github.com/ericsonweah/rawgo/primitives/anomaly"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

// RegisterWave7AutonomousGovernance composes standalone RawGo primitives/feature (signed feature flags),
// primitives/policy (change-freeze & 4-eyes quorum guardrails), primitives/discovery (host pool drain & circuit ejection),
// and primitives/tsdb + primitives/anomaly (Gorilla time-series rollups & streaming EWMA/MAD anomaly scoring) onto an MVC App.
func (a *App) RegisterWave7AutonomousGovernance(
	flagsEng *feature.Engine,
	poolCoord *discovery.HostPoolCoordinator,
	tsEng *tsdb.Engine,
) {
	if a == nil {
		return
	}
	if flagsEng != nil {
		a.RegisterOperation("feature_flags.evaluate_batch", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			keys, _ := input["keys"].([]string)
			evalCtx, _ := input["context"].(feature.EvalContext)
			return flagsEng.EvaluateBatch(keys, evalCtx), nil
		})
	}
	a.RegisterOperation("guardrail.evaluate_gate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		pol, _ := input["policy"].(policy.EnvironmentGuardrailPolicy)
		req, _ := input["request"].(policy.GuardrailGateContext)
		return policy.EvaluateGuardrailGate(pol, req), nil
	})
	if poolCoord != nil {
		a.RegisterOperation("host_pool.select_eligible", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			candidates, _ := input["candidates"].([]string)
			now, _ := input["now"].(time.Time)
			eligible, states := poolCoord.SelectEligibleNodes(candidates, now)
			return map[string]any{
				"eligible": eligible,
				"states":   states,
			}, nil
		})
	}
	a.RegisterOperation("telemetry.evaluate_anomaly", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		metric, _ := input["metric"].(string)
		samples, _ := input["samples"].([]anomaly.MetricSamplePoint)
		zWarn, _ := input["z_warn"].(float64)
		zCrit, _ := input["z_crit"].(float64)
		if tsEng != nil && len(samples) > 0 {
			last := samples[len(samples)-1]
			_ = tsEng.Ingest(metric, map[string]string{"source": "mvc"}, last.Timestamp.UnixMilli(), last.Value)
		}
		return anomaly.EvaluateMetricWindow(metric, samples, zWarn, zCrit), nil
	})
}
