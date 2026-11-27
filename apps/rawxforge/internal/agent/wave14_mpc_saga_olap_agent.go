package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

func (ha *HostAgent) thresholdSharesPath() string {
	return filepath.Join(ha.HostDir, "threshold_shares.json")
}

func (ha *HostAgent) initHostSagaAndThresholdCustody() {
	sagaDir := filepath.Join(ha.HostDir, "sagas")
	_ = os.MkdirAll(sagaDir, 0o700)
	ha.SagaOrchestrator = workflow.NewSagaOrchestrator(nil, func(_ context.Context, direction string, step workflow.SagaStepSpec) (string, error) {
		markerPath := filepath.Join(sagaDir, sanitizeID(step.StepID)+"."+direction+".json")
		raw, _ := json.Marshal(map[string]any{
			"host_id":   ha.HostID,
			"direction": direction,
			"step_id":   step.StepID,
			"name":      step.Name,
			"at":        time.Now().UTC(),
		})
		_ = os.WriteFile(markerPath, raw, 0o600)
		return fmt.Sprintf("host:%s:%s:%s", ha.HostID, direction, step.StepID), nil
	})

	raw, err := os.ReadFile(ha.thresholdSharesPath())
	if err != nil || len(raw) == 0 {
		return
	}
	var saved map[string]mpc.CustodianPrivateShare
	if json.Unmarshal(raw, &saved) == nil {
		ha.shadowMu.Lock()
		for k, v := range saved {
			ha.thresholdShares[k] = v
		}
		ha.shadowMu.Unlock()
	}
}

func (ha *HostAgent) persistThresholdSharesLocked() {
	raw, err := json.MarshalIndent(ha.thresholdShares, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(ha.thresholdSharesPath(), raw, 0o600)
}

func (ha *HostAgent) rpcStoreHostThresholdShare(_ context.Context, req StoreHostThresholdShareReq) (StoreHostThresholdShareResp, error) {
	cerID := strings.TrimSpace(req.Share.CeremonyID)
	if cerID == "" || strings.TrimSpace(req.Share.ScalarHex) == "" || req.Share.Index < 1 {
		return StoreHostThresholdShareResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid custodian share")
	}
	custID := strings.TrimSpace(req.Share.CustodianID)
	if custID == "" {
		custID = ha.HostID
	}
	req.Share.CustodianID = custID

	ha.shadowMu.Lock()
	ha.thresholdShares[cerID+":"+custID] = req.Share
	ha.thresholdShares[cerID] = req.Share
	ha.persistThresholdSharesLocked()
	ha.shadowMu.Unlock()

	return StoreHostThresholdShareResp{
		HostID:      ha.HostID,
		CeremonyID:  cerID,
		CustodianID: custID,
		Index:       req.Share.Index,
		Stored:      true,
	}, nil
}

func (ha *HostAgent) rpcEvaluateHostThresholdShare(_ context.Context, req EvaluateHostThresholdShareReq) (EvaluateHostThresholdShareResp, error) {
	cerID := strings.TrimSpace(req.CeremonyID)
	if cerID == "" {
		return EvaluateHostThresholdShareResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "missing ceremony_id")
	}
	custID := strings.TrimSpace(req.CustodianID)

	ha.shadowMu.Lock()
	sh, ok := ha.thresholdShares[cerID+":"+custID]
	if !ok {
		sh, ok = ha.thresholdShares[cerID]
	}
	ha.shadowMu.Unlock()
	if !ok {
		return EvaluateHostThresholdShareResp{}, rpc.NewErrorf(rpc.CodeNotFound, "no custodian share sealed on host %s for ceremony %s", ha.HostID, cerID)
	}

	partial, err := mpc.ProducePartialEvaluation(sh, req.ChallengeTag)
	if err != nil {
		return EvaluateHostThresholdShareResp{}, rpc.NewErrorf(rpc.CodeInternal, "DLEQ partial evaluation failed: %v", err)
	}
	return EvaluateHostThresholdShareResp{
		HostID:  ha.HostID,
		Partial: partial,
	}, nil
}

func (ha *HostAgent) rpcExecuteHostWorkflowSaga(ctx context.Context, req ExecuteHostWorkflowSagaReq) (ExecuteHostWorkflowSagaResp, error) {
	var steps []workflow.SagaStepSpec
	if strings.TrimSpace(req.StepsJSON) != "" {
		if err := json.Unmarshal([]byte(req.StepsJSON), &steps); err != nil {
			return ExecuteHostWorkflowSagaResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid steps_json: %v", err)
		}
	}
	if len(steps) == 0 {
		steps = workflow.DefaultDeploymentSagaSteps("")
	}
	sum, err := ha.SagaOrchestrator.ExecuteSaga(ctx, req.RunID, req.SagaName, req.TenantID, steps)
	if err != nil {
		return ExecuteHostWorkflowSagaResp{}, rpc.NewErrorf(rpc.CodeInternal, "saga execution failed: %v", err)
	}
	return ExecuteHostWorkflowSagaResp{
		HostID:  ha.HostID,
		Summary: sum,
	}, nil
}

func (ha *HostAgent) rpcReplayHostWorkflowSaga(ctx context.Context, req ReplayHostWorkflowSagaReq) (ExecuteHostWorkflowSagaResp, error) {
	sum, err := ha.SagaOrchestrator.ReplaySaga(ctx, req.RunID)
	if err != nil {
		return ExecuteHostWorkflowSagaResp{}, rpc.NewErrorf(rpc.CodeNotFound, "saga replay failed: %v", err)
	}
	return ExecuteHostWorkflowSagaResp{
		HostID:  ha.HostID,
		Summary: sum,
	}, nil
}

func (ha *HostAgent) rpcIngestHostOLAPLakehouse(_ context.Context, req IngestHostOLAPLakehouseReq) (IngestHostOLAPLakehouseResp, error) {
	scope := strings.TrimSpace(req.ScopeID)
	if scope == "" {
		scope = ha.HostID
	}
	spans := req.Spans
	if len(spans) == 0 {
		cnt := req.SyntheticCount
		if cnt <= 0 {
			cnt = 120
		}
		spans = olap.SyntheticTelemetryBatch(ha.HostID, cnt)
	}
	blk, err := ha.OLAPLakehouse.IngestBatch(scope, spans)
	if err != nil {
		return IngestHostOLAPLakehouseResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "olap ingest failed: %v", err)
	}
	return IngestHostOLAPLakehouseResp{
		HostID: ha.HostID,
		Block:  blk,
	}, nil
}

func (ha *HostAgent) rpcQueryHostOLAPLakehouse(_ context.Context, req QueryHostOLAPLakehouseReq) (QueryHostOLAPLakehouseResp, error) {
	scope := strings.TrimSpace(req.ScopeID)
	if scope == "" {
		scope = ha.HostID
	}
	res, err := ha.OLAPLakehouse.QueryRollup(scope, req.Query)
	if err != nil {
		return QueryHostOLAPLakehouseResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "olap rollup failed: %v", err)
	}
	return QueryHostOLAPLakehouseResp{
		HostID: ha.HostID,
		Result: res,
	}, nil
}
