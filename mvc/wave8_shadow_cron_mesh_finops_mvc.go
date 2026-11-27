package mvc

import (
	"context"
	"time"

	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

// RegisterWave8AutonomousRuntime composes standalone RawGo primitives/proxy (shadow/dark-traffic diff mirroring),
// primitives/scheduler (leased single-runner cron jobs), primitives/servicemesh (SPIFFE mTLS workload SVIDs),
// and primitives/payment (FinOps showback ledgers & burn-rate quota alerts) onto an MVC App.
func (a *App) RegisterWave8AutonomousRuntime(
	shadowReg *proxy.HostShadowDiffRegistry,
	cronDisp *scheduler.LeasedCronDispatcher,
) {
	if a == nil {
		return
	}
	if shadowReg != nil {
		a.RegisterOperation("shadow_mirror.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return shadowReg.HostMetrics(host), nil
		})
	}
	if cronDisp != nil {
		a.RegisterOperation("workload_cron.preview_and_claim", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
			jobID, _ := input["job_id"].(string)
			expr, _ := input["expression"].(string)
			tz, _ := input["time_zone"].(string)
			after, _ := input["after"].(time.Time)
			runs, canon, err := scheduler.ValidateAndPreviewCron(expr, tz, after, 3)
			if err != nil {
				return nil, err
			}
			var tok scheduler.LeaseToken
			var claimed bool
			if len(runs) > 0 && jobID != "" {
				tok, claimed, err = cronDisp.ClaimSlot(ctx, jobID, runs[0], 30*time.Second)
				if err != nil {
					return nil, err
				}
			}
			return map[string]any{
				"canonical_expr": canon,
				"next_runs":      runs,
				"claimed":        claimed,
				"fencing_token":  tok.FencingToken,
			}, nil
		})
	}
	a.RegisterOperation("mesh_identity.issue_svid", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		ca, _ := input["ca"].(servicemesh.MeshTrustCA)
		envID, _ := input["env_id"].(string)
		svcSlug, _ := input["service_slug"].(string)
		ttl, _ := input["ttl"].(time.Duration)
		now, _ := input["now"].(time.Time)
		return servicemesh.IssueWorkloadSVID(ca, envID, svcSlug, ttl, now)
	})
	a.RegisterOperation("finops.evaluate_burn", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["budget"].(payment.FinOpsBudgetSpec)
		rates, _ := input["rates"].(payment.FinOpsRateCard)
		usage, _ := input["usage"].([]payment.FinOpsUsageRecord)
		now, _ := input["now"].(time.Time)
		return payment.EvaluateFinOpsBurn(spec, rates, usage, now), nil
	})
}
