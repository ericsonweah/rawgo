package mvc

import (
	"context"
	"time"

	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// RegisterWave9DefenseAndGovernanceRuntime composes standalone RawGo primitives/waf (OWASP-core edge WAF),
// primitives/resilience (adaptive circuit breakers, bulkheads & outlier ejection),
// primitives/sql (pre-cutover schema migration checksum & hazard gate), and
// primitives/iam (Just-In-Time ephemeral privilege leases) onto an MVC App.
func (a *App) RegisterWave9DefenseAndGovernanceRuntime(
	wafReg *waf.HostWAFRegistry,
	resReg *resilience.HostResilienceRegistry,
) {
	if a == nil {
		return
	}
	if wafReg != nil {
		a.RegisterOperation("edge_waf.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return wafReg.HostMetrics(host), nil
		})
	}
	if resReg != nil {
		a.RegisterOperation("edge_resilience.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return resReg.HostMetrics(host), nil
		})
	}
	a.RegisterOperation("schema_migration.evaluate_gate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		specs, _ := input["specs"].([]rawsql.SchemaMigrationSpec)
		applied, _ := input["applied"].([]rawsql.AppliedMigrationRecord)
		return rawsql.EvaluatePreCutoverMigrationGate(specs, applied), nil
	})
	a.RegisterOperation("iam_jit.issue_and_verify", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(iam.JITGrantSpec)
		secret, _ := input["secret"].([]byte)
		approver, _ := input["approver"].(string)
		now, _ := input["now"].(time.Time)
		lease, err := iam.NewJITGrant(spec, secret, now)
		if err != nil {
			return nil, err
		}
		if lease.Status == "pending_approval" && approver != "" {
			lease, err = iam.ApproveAndMintJITLease(lease, approver, secret, now)
			if err != nil {
				return nil, err
			}
		}
		if lease.Token != "" {
			if _, err := iam.VerifyJITCapabilityToken(lease.Token, secret, nil, now); err != nil {
				return nil, err
			}
		}
		return lease, nil
	})
}
