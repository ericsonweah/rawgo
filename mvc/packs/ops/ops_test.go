package ops_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/mtl"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

func TestOpsPackGirardLinearSagaQuarantineAndMTLSLA(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "OpsLinearSagaTest")
	cfg.Set("APP_SECRET", "ops-linear-saga-secret-2026-test-key")
	cfg.Set("DATA_DIR", t.TempDir())

	pack := opspack.New()
	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	escrow := sessiontype.LinearAtom("EscrowToken")
	settled := sessiontype.LinearAtom("SettledReceipt")

	// 1. Statically reject a double-spend (Contraction) saga BEFORE workflow registration!
	_, err = pack.VerifyAndRegisterLinearSaga("broken_doublespend_saga", opspack.LinearSagaSpec{
		Sequent: sessiontype.LinearSequentRequest{
			Linear: []sessiontype.LinearProp{escrow},
			Goal:   sessiontype.LinearTensor(escrow, escrow),
		},
	}, nil)
	if err == nil {
		t.Fatalf("expected double-spend Contraction saga to be rejected statically")
	}

	// 2. Statically verify and register a 3-party Buyer-Seller-EscrowBank linear saga
	reg, err := pack.VerifyAndRegisterLinearSaga("escrow_settlement_saga", opspack.LinearSagaSpec{
		Sequent: sessiontype.LinearSequentRequest{
			Linear: []sessiontype.LinearProp{
				escrow,
				sessiontype.LinearLolli(escrow, settled),
			},
			Goal: settled,
		},
		Choreography: sessiontype.BuildThreePartyEscrowSagaChoreography(),
	}, func(wc *workflow.WorkflowContext, input map[string]any) (map[string]any, error) {
		if _, mErr := wc.MintLinearToken("escrow_tok_1", "EscrowToken", input); mErr != nil {
			return nil, mErr
		}
		res, qErr := wc.AwaitQuarantineResolution("escrow_tok_1", "wire_dispatch", "post-send socket timeout")
		if qErr != nil {
			return nil, qErr
		}
		return map[string]any{"resolution": string(res.Resolution)}, nil
	})
	if err != nil || !reg.LinearProof.Provable || reg.ChoreographyReport == nil || !reg.ChoreographyReport.DeadlockFree {
		t.Fatalf("VerifyAndRegisterLinearSaga failed: err=%v reg=%+v", err, reg)
	}

	// 3. Start workflow -> enters StatusQuarantined -> reconcile via ReconcileQuarantinedSaga -> StatusCompleted!
	run, sErr := pack.Workflows.Start(ctx, workflow.StartOptions{
		RunID:        "ops_saga_run_1",
		WorkflowName: "escrow_settlement_saga",
	})
	if !errors.Is(sErr, workflow.ErrWorkflowQuarantined) || run.Status != workflow.StatusQuarantined {
		t.Fatalf("expected StatusQuarantined, got status=%s err=%v", run.Status, sErr)
	}

	resolved, rErr := pack.ReconcileQuarantinedSaga(ctx, "ops_saga_run_1", "escrow_tok_1", workflow.ResolutionConfirmedNotExecuted, map[string]any{
		"reconciled_by": "fednow_camt053_audit",
	})
	if rErr != nil || resolved.Status != workflow.StatusCompleted {
		t.Fatalf("expected reconciled saga to complete via compensation, got status=%s err=%v", resolved.Status, rErr)
	}

	// 4. Evaluate quantitative Metric Temporal Logic SLA across fleet traces
	sla := opspack.EvaluateSagaFleetSLA([]mtl.NamedSignalTrace{
		{
			TraceID: "ops_saga_run_1",
			Samples: []mtl.SignalSample{
				{Time: 0, Values: map[string]float64{"latency_ms": 35, "unconsumed_tokens": 1}},
				{Time: 4, Values: map[string]float64{"latency_ms": 120, "unconsumed_tokens": 0}},
			},
		},
	}, 10.0, 200.0, 8.0)
	if sla.BreachCount != 0 || sla.MinRobustness < 0 {
		t.Fatalf("expected positive MTL SLA robustness, got %+v", sla)
	}
}

func TestVerifyDistributedConsensusInvariantsPDRAndHotStuffBFT(t *testing.T) {
	safeRep, err := opspack.VerifyDistributedConsensusInvariants(opspack.ConsensusSafetyRequest{
		NumValidators:   4,
		ActualFaults:    1,
		MaxViews:        3,
		KInductionDepth: 8,
	})
	if err != nil {
		t.Fatalf("VerifyDistributedConsensusInvariants(4,1,3): %v", err)
	}
	if !safeRep.AllInvariantsCertified ||
		safeRep.QuorumTheorem.MinHonestOverlap != 1 ||
		safeRep.HotStuffModelCheck.ReachableStatesExplored < 20 {
		t.Fatalf("expected certified HotStuff + PDR + k-induction safety, got %+v", safeRep)
	}

	// Exceeding Byzantine budget f_actual=2 > f=1 must falsify both Quorum Intersection and HotStuff agreement!
	splitRep, err := opspack.VerifyDistributedConsensusInvariants(opspack.ConsensusSafetyRequest{
		NumValidators:   4,
		ActualFaults:    2,
		MaxViews:        2,
		KInductionDepth: 8,
	})
	if err != nil {
		t.Fatalf("VerifyDistributedConsensusInvariants(4,2,2): %v", err)
	}
	if splitRep.AllInvariantsCertified ||
		splitRep.QuorumTheorem.HonestIntersectionGuaranteed ||
		splitRep.HotStuffModelCheck.CrossViewAgreementVerified ||
		len(splitRep.HotStuffModelCheck.SplitBrainTrace) == 0 {
		t.Fatalf("expected split-brain falsification when actualFaults=2 > f=1, got %+v", splitRep)
	}
}

func TestVerifyKoopmanLQRAndLasserreGuard(t *testing.T) {
	rep, err := opspack.VerifyKoopmanLQRAndLasserreGuard(opspack.KoopmanLasserreGuardRequest{
		ClosedLoopSteps: 40,
		BallRadiusSq:    1.0,
	})
	if err != nil {
		t.Fatalf("VerifyKoopmanLQRAndLasserreGuard: %v", err)
	}
	if !rep.AllCertified || !rep.KoopmanStabilized ||
		rep.OpenLoopTerminalNorm <= 5.0 || rep.ClosedLoopTerminalNorm >= 1e-3 ||
		!rep.ConstrainedLasserre.GlobalOptimalityCertified || rep.ConstrainedLasserre.RankMd != 1 {
		t.Fatalf("unexpected Koopman-LQR + Lasserre guard report: %+v", rep)
	}
}

func TestVerifyDeterministicWasmPluginAndRaftReadIndex(t *testing.T) {
	rep, err := opspack.VerifyDeterministicWasmPluginAndRaftReadIndex(context.Background(), opspack.WasmWASIRaftGuardRequest{
		PluginInput: 30,
		EpochValue:  "ops-pack-v030-epoch",
	})
	if err != nil {
		t.Fatalf("VerifyDeterministicWasmPluginAndRaftReadIndex: %v", err)
	}
	if !rep.AllVerified ||
		!rep.WasmValidated ||
		!rep.WasmInvalidBytecodeRejected ||
		rep.WasmCallIndirectResult != 75 ||
		!rep.WasmSnapshotRestoredExact ||
		!rep.WASIQuotaEnforced ||
		len(rep.WASIDeterministicStateDigest) != 64 ||
		len(rep.RaftVotingMembers) != 4 ||
		!rep.RaftZeroWALWritesOnRead ||
		rep.RaftReadIndexRounds < 1 ||
		rep.RaftEpochValue != "ops-pack-v030-epoch" {
		t.Fatalf("unexpected Wasm + WASI + Raft guard report: %+v", rep)
	}
}

func TestOpsPackDurableGroupCommitRaftBatchOperation(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "OpsRaftBatchTest")
	cfg.Set("APP_SECRET", "ops-raft-batch-secret-2026-test-key")
	cfg.Set("DATA_DIR", t.TempDir())

	pack := opspack.New()
	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	out, err := app.ExecuteOperation(ctx, "ops.raft.propose_batch", map[string]any{
		"ops": []raft.CommandOp{
			{Op: "kv_put", Key: "cluster:region", Value: []byte("us-east")},
			{Op: "kv_put", Key: "cluster:state", Value: []byte("ready")},
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation ops.raft.propose_batch: %v", err)
	}
	resSlice, ok := out.([]raft.ApplyResult)
	if !ok || len(resSlice) != 2 || !resSlice[0].Applied || !resSlice[1].Applied {
		t.Fatalf("unexpected batch ApplyResults: %+v", out)
	}
	val, _, found, err := pack.RaftNode.LinearizableGet(ctx, "cluster:state")
	if err != nil || !found || string(val) != "ready" {
		t.Fatalf("LinearizableGet failed: val=%q found=%v err=%v", string(val), found, err)
	}
}
