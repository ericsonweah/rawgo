package mvc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/bft"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/workflow"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

// Wave14RuntimeBundle composes standalone Zero-Knowledge Quota/Solvency Proofs, BFT + MPC Threshold Key Ceremonies,
// Deterministic Temporal Workflow Sagas, and Columnar OLAP Telemetry Lakehouse rollups onto mvc.App.
type Wave14RuntimeBundle struct {
	ThresholdMPC *mpc.ThresholdCeremonyCoordinator
	BFTLedger    *bft.BFTCeremonyLedger
	Saga         *workflow.SagaOrchestrator
	Lakehouse    *olap.TelemetryLakehouse
	ProveZKP     func(scopeID, auditID string, quotas []zkp.QuotaMetricWitness, assets, liabilities []int64, minBuf int64, bits int) (*zkp.SolvencyAndQuotaAuditBundle, []zkp.LiabilityInclusionOpening, error)
	VerifyZKP    func(b *zkp.SolvencyAndQuotaAuditBundle) (zkp.SolvencyAndQuotaVerificationReport, error)
}

// RegisterWave14ZKPBFTCeremonySagaAndOLAPLakehouseRuntime wires the Wave 14 standalone primitives onto mvc.App.
func (a *App) RegisterWave14ZKPBFTCeremonySagaAndOLAPLakehouseRuntime(
	mpcCoord *mpc.ThresholdCeremonyCoordinator,
	bftLedger *bft.BFTCeremonyLedger,
	saga *workflow.SagaOrchestrator,
	lakehouse *olap.TelemetryLakehouse,
) Wave14RuntimeBundle {
	if mpcCoord == nil {
		mpcCoord = mpc.NewThresholdCeremonyCoordinator()
	}
	if bftLedger == nil {
		bftLedger = bft.NewBFTCeremonyLedger("")
	}
	if saga == nil {
		saga = workflow.NewSagaOrchestrator(nil, nil)
	}
	if lakehouse == nil {
		lakehouse = olap.NewTelemetryLakehouse()
	}
	bundle := Wave14RuntimeBundle{
		ThresholdMPC: mpcCoord,
		BFTLedger:    bftLedger,
		Saga:         saga,
		Lakehouse:    lakehouse,
		ProveZKP:     zkp.ProveSolvencyAndQuotaCompliance,
		VerifyZKP:    zkp.VerifySolvencyAndQuotaCompliance,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/olap/rollup", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		res, err := lakehouse.QueryRollup(q.Get("scope_id"), olap.LakehouseRollupQuery{
			GroupByDimension: q.Get("group_by"),
			FilterService:    q.Get("service"),
			FilterRegion:     q.Get("region"),
		})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(res)
	})

	a.RegisterOperation("wave14.zkp.audit", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		auditID, _ := input["audit_id"].(string)
		quotas, _ := input["quotas"].([]zkp.QuotaMetricWitness)
		assets, _ := input["assets_minor"].([]int64)
		liabs, _ := input["liabilities_minor"].([]int64)
		minBuf, _ := input["min_buffer_minor"].(int64)
		bundleProof, _, err := zkp.ProveSolvencyAndQuotaCompliance(scope, auditID, quotas, assets, liabs, minBuf, 20)
		if err != nil {
			return nil, err
		}
		return zkp.VerifySolvencyAndQuotaCompliance(bundleProof)
	})

	a.RegisterOperation("wave14.saga.execute", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		runID, _ := input["run_id"].(string)
		name, _ := input["saga_name"].(string)
		tenant, _ := input["tenant_id"].(string)
		failStep, _ := input["fail_step_id"].(string)
		return saga.ExecuteSaga(ctx, runID, name, tenant, workflow.DefaultDeploymentSagaSteps(failStep))
	})

	return bundle
}
