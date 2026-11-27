package reconcile

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestVersionV020(t *testing.T) {
	if Version != "0.3.0" {
		t.Fatalf("Version = %q, want %q", Version, "0.3.0")
	}
}

func TestDurableSagaCoordinator_InMemoryAndPivotSemantics(t *testing.T) {
	ctx := context.Background()
	clk := NewManualClock(time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC))

	coord, err := OpenDurableSagaCoordinator(DurableSagaConfig{
		StoragePath: "", // In-memory mode
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("OpenDurableSagaCoordinator in-memory failed: %v", err)
	}
	defer coord.Close()

	// 1. Pre-pivot definite failure triggers LIFO reverse compensation
	var compensated []string
	errDeclined := errors.New("card declined before commit")
	if err := coord.RegisterSaga(DurableSagaDef{
		Name: "checkout-compensatable",
		Steps: []DurableSagaStep{
			{
				Name:           "reserve-inventory",
				IdempotencyKey: "idem-inv",
				Action: func(_ context.Context, sc *DurableStepContext) (map[string]any, error) {
					return map[string]any{"reservation_id": "res_101"}, nil
				},
				Compensate: func(_ context.Context, sc *DurableStepContext) (map[string]any, error) {
					compensated = append(compensated, sc.StepName)
					return nil, nil
				},
			},
			{
				Name:           "hold-shipping-slot",
				IdempotencyKey: "idem-ship",
				Action: func(_ context.Context, sc *DurableStepContext) (map[string]any, error) {
					return map[string]any{"slot_id": "slot_202"}, nil
				},
				Compensate: func(_ context.Context, sc *DurableStepContext) (map[string]any, error) {
					compensated = append(compensated, sc.StepName)
					return nil, nil
				},
			},
			{
				Name:           "authorize-payment",
				IdempotencyKey: "idem-pay",
				Action: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) {
					return nil, errDeclined
				},
				Compensate: func(_ context.Context, sc *DurableStepContext) (map[string]any, error) {
					compensated = append(compensated, sc.StepName)
					return nil, nil
				},
			},
		},
	}); err != nil {
		t.Fatalf("RegisterSaga failed: %v", err)
	}

	run, err := coord.Execute(ctx, "saga-lifo-1", "checkout-compensatable", map[string]any{"order_id": "ord_1"})
	if !errors.Is(err, errDeclined) {
		t.Fatalf("expected errDeclined, got %v", err)
	}
	if run.Status != SagaStatusCompensated {
		t.Fatalf("expected SagaStatusCompensated, got %s", run.Status)
	}
	wantComp := []string{"hold-shipping-slot", "reserve-inventory"}
	if !reflect.DeepEqual(compensated, wantComp) {
		t.Fatalf("compensation order = %v, want strict LIFO %v", compensated, wantComp)
	}

	// Idempotent terminal return on duplicate sagaID
	dupRun, err := coord.Execute(ctx, "saga-lifo-1", "checkout-compensatable", nil)
	if err != nil || dupRun.Status != SagaStatusCompensated {
		t.Fatalf("expected idempotent terminal return for compensated saga, got status=%s err=%v", dupRun.Status, err)
	}

	// 2. PivotStepIndex point-of-no-return: post-pivot failure forward-retries rather than compensating
	var prePivotCompensated atomic.Int32
	var postPivotCalls atomic.Int32
	if err := coord.RegisterSaga(DurableSagaDef{
		Name:           "wire-settlement",
		PivotStepIndex: PivotStep(1),
		Steps: []DurableSagaStep{
			{
				Name: "lock-ledger",
				Action: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) {
					return map[string]any{"locked": true}, nil
				},
				Compensate: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) {
					prePivotCompensated.Add(1)
					return nil, nil
				},
			},
			{
				Name: "execute-swift-wire", // Pivot step (index 1)
				Action: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) {
					return map[string]any{"wire_ref": "swift_999"}, nil
				},
			},
			{
				Name:         "emit-receipt", // Post-pivot step (index 2)
				Idempotent:   true,
				MaxRetries:   1,
				RetryBackoff: time.Millisecond,
				Action: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) {
					n := postPivotCalls.Add(1)
					if n <= 2 {
						return nil, errors.New("receipt service temporarily unavailable")
					}
					return map[string]any{"receipt": "rcpt_999"}, nil
				},
			},
		},
	}); err != nil {
		t.Fatalf("RegisterSaga wire-settlement failed: %v", err)
	}

	postFailRun, err := coord.Execute(ctx, "saga-pivot-1", "wire-settlement", nil)
	if !errors.Is(err, ErrSagaPostPivotFailed) {
		t.Fatalf("expected ErrSagaPostPivotFailed, got %v", err)
	}
	if postFailRun.Status != SagaStatusFailedPostPivot || !postFailRun.PivotPassed {
		t.Fatalf("expected failed_post_pivot with PivotPassed=true, got status=%s pivotPassed=%v",
			postFailRun.Status, postFailRun.PivotPassed)
	}
	if prePivotCompensated.Load() != 0 {
		t.Fatalf("pre-pivot step must NEVER be compensated after pivot passed, got %d", prePivotCompensated.Load())
	}

	// Resume forward-retries the post-pivot step to completion
	completedRun, err := coord.Resume(ctx, "saga-pivot-1")
	if err != nil {
		t.Fatalf("Resume post-pivot saga failed: %v", err)
	}
	if completedRun.Status != SagaStatusCompleted {
		t.Fatalf("expected SagaStatusCompleted after Resume, got %s", completedRun.Status)
	}
	if completedRun.State["receipt"] != "rcpt_999" {
		t.Fatalf("expected receipt output in state, got %+v", completedRun.State)
	}
}

func TestDurableSagaCoordinator_WALBarrierCrashQuarantineAndOracleSweep(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	walPath := filepath.Join(tmpDir, "saga.wal")
	crashedWALCopy := filepath.Join(tmpDir, "crashed_copy.wal")

	coord, err := OpenDurableSagaCoordinator(DurableSagaConfig{
		StoragePath:         walPath,
		CompactionThreshold: 4, // Exercise automatic atomic .tmp compaction as well
	})
	if err != nil {
		t.Fatalf("OpenDurableSagaCoordinator failed: %v", err)
	}

	// Verify exclusive flock prevents concurrent open on the same WAL path
	if _, lockErr := OpenDurableSagaCoordinator(DurableSagaConfig{StoragePath: walPath}); !errors.Is(lockErr, ErrLedgerLocked) {
		t.Fatalf("expected ErrLedgerLocked on second open, got %v", lockErr)
	}

	// Capture an exact byte-for-byte snapshot of the WAL right after the pre-dispatch
	// StepStatusInFlight fsync barrier of step index 1 ("charge-card") BEFORE Action runs,
	// simulating a hard kill -9 mid-flight while the external RPC is in progress!
	coord.afterInFlightBarrierHook = func(run DurableSagaRun, stepIndex int) {
		if run.SagaID == "saga-crash-1" && stepIndex == 1 {
			raw, readErr := os.ReadFile(walPath)
			if readErr != nil {
				t.Errorf("failed reading WAL after in-flight barrier: %v", readErr)
				return
			}
			if writeErr := os.WriteFile(crashedWALCopy, raw, 0o600); writeErr != nil {
				t.Errorf("failed writing crashed WAL snapshot: %v", writeErr)
			}
		}
	}

	var oracleMode atomic.Int32 // 0=still_uncertain, 1=confirmed_applied, 2=confirmed_absent
	var step0Compensated atomic.Int32
	var step1ActionCalls atomic.Int32
	var step2ActionCalls atomic.Int32

	makeSagaDef := func() DurableSagaDef {
		return DurableSagaDef{
			Name: "payment-pipeline",
			Steps: []DurableSagaStep{
				{
					Name:           "reserve-stock",
					IdempotencyKey: "idem-stock-1",
					Action: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) {
						return map[string]any{"stock_tx": "stk_1"}, nil
					},
					Compensate: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) {
						step0Compensated.Add(1)
						return map[string]any{"stock_released": true}, nil
					},
				},
				{
					Name:           "charge-card",
					IdempotencyKey: "idem-charge-1",
					Action: func(_ context.Context, sc *DurableStepContext) (map[string]any, error) {
						step1ActionCalls.Add(1)
						sc.SetExternalRef("gw_req_77")
						if sc.SagaID == "saga-uncertain-transport" || sc.SagaID == "saga-absent-transport" || sc.SagaID == "saga-still-uncertain" {
							return nil, fmt.Errorf("%w: TLS read timeout after sending POST /charges", ErrEffectUncertain)
						}
						return map[string]any{"charge_id": "ch_ok"}, nil
					},
					Compensate: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) {
						t.Errorf("charge-card Compensate must NOT run when charge was never committed or confirmed absent")
						return nil, nil
					},
					InspectExternal: func(_ context.Context, sc *DurableStepContext) (EffectResolution, error) {
						if sc.FencingToken == 0 {
							return ResolutionStillUncertain, errors.New("missing fencing token on step context")
						}
						switch sc.SagaID {
						case "saga-crash-1", "saga-uncertain-transport":
							if oracleMode.Load() == 1 {
								sc.Set("charge_id", "ch_recovered_by_oracle")
								sc.SetExternalRef("gw_charge_verified_88")
								sc.SetAuditNote("payment gateway confirmed charge succeeded")
								return ResolutionConfirmedApplied, nil
							}
							sc.SetAuditNote("payment gateway reconciliation endpoint still pending")
							return ResolutionStillUncertain, nil
						case "saga-absent-transport":
							sc.SetAuditNote("payment gateway confirmed no charge for idempotency key")
							return ResolutionConfirmedAbsent, nil
						default:
							sc.SetAuditNote("still awaiting upstream settlement report")
							return ResolutionStillUncertain, nil
						}
					},
				},
				{
					Name:           "dispatch-fulfillment",
					IdempotencyKey: "idem-ship-1",
					Action: func(_ context.Context, sc *DurableStepContext) (map[string]any, error) {
						step2ActionCalls.Add(1)
						chID, _ := sc.Get("charge_id")
						return map[string]any{"shipment_for": chID}, nil
					},
				},
			},
		}
	}

	if err := coord.RegisterSaga(makeSagaDef()); err != nil {
		t.Fatalf("RegisterSaga failed: %v", err)
	}

	// Run 1: Normal run on coord1 (which also writes crashedWALCopy right at step 1's pre-dispatch barrier!)
	okRun, err := coord.Execute(ctx, "saga-crash-1", "payment-pipeline", map[string]any{"amount": 4999})
	if err != nil || okRun.Status != SagaStatusCompleted {
		t.Fatalf("expected saga-crash-1 on live coord to complete, got status=%s err=%v", okRun.Status, err)
	}

	// Run 2: Uncertain transport error on step 1 -> immediately quarantined, zero compensation, zero step 2
	uRun1, err := coord.Execute(ctx, "saga-uncertain-transport", "payment-pipeline", nil)
	if !errors.Is(err, ErrEffectUncertain) {
		t.Fatalf("expected ErrEffectUncertain, got %v", err)
	}
	if uRun1.Status != SagaStatusQuarantinedUncertain {
		t.Fatalf("expected SagaStatusQuarantinedUncertain, got %s", uRun1.Status)
	}
	if step0Compensated.Load() != 0 {
		t.Fatalf("must NOT prematurely compensate step 0 when step 1 is uncertain")
	}

	// Run 3: Uncertain transport error that oracle will confirm ABSENT -> LIFO compensate to SagaStatusCompensated
	uRun2, err := coord.Execute(ctx, "saga-absent-transport", "payment-pipeline", nil)
	if !errors.Is(err, ErrEffectUncertain) || uRun2.Status != SagaStatusQuarantinedUncertain {
		t.Fatalf("expected quarantined uncertain for saga-absent-transport, got status=%s err=%v", uRun2.Status, err)
	}

	// Run 4: Uncertain transport error that stays STILL UNCERTAIN
	uRun3, err := coord.Execute(ctx, "saga-still-uncertain", "payment-pipeline", nil)
	if !errors.Is(err, ErrEffectUncertain) || uRun3.Status != SagaStatusQuarantinedUncertain {
		t.Fatalf("expected quarantined uncertain for saga-still-uncertain, got status=%s err=%v", uRun3.Status, err)
	}

	// Close and reopen coord to prove WAL + snapshot compaction durability!
	if err := coord.Compact(); err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	if err := coord.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	coordReopened, err := OpenDurableSagaCoordinator(DurableSagaConfig{StoragePath: walPath})
	if err != nil {
		t.Fatalf("reopen coord failed: %v", err)
	}
	defer coordReopened.Close()
	if err := coordReopened.RegisterSaga(makeSagaDef()); err != nil {
		t.Fatalf("RegisterSaga on reopened coord failed: %v", err)
	}

	// Blind Resume/Execute on quarantined saga MUST fail with ErrUncertainEffectPending
	if _, err := coordReopened.Resume(ctx, "saga-uncertain-transport"); !errors.Is(err, ErrUncertainEffectPending) {
		t.Fatalf("expected ErrUncertainEffectPending on blind Resume, got %v", err)
	}

	// Sweep pass 1 with oracleMode=0:
	// - saga-uncertain-transport -> StillUncertain
	// - saga-absent-transport -> ConfirmedAbsent -> LIFO compensates step 0 -> SagaStatusCompensated!
	// - saga-still-uncertain -> StillUncertain
	sweep1, err := coordReopened.SweepUncertainSagas(ctx)
	if err != nil {
		t.Fatalf("SweepUncertainSagas pass 1 failed: %v", err)
	}
	if sweep1.Inspected != 3 || sweep1.ConfirmedAbsent != 1 || sweep1.StillUncertain != 2 || sweep1.ConfirmedApplied != 0 {
		t.Fatalf("unexpected sweep1 counts: %+v", sweep1)
	}
	if step0Compensated.Load() != 1 {
		t.Fatalf("expected step 0 compensated exactly once for saga-absent-transport, got %d", step0Compensated.Load())
	}
	absRun, ok := coordReopened.GetRun("saga-absent-transport")
	if !ok || absRun.Status != SagaStatusCompensated || absRun.Steps[1].Status != StepStatusAbortedAbsent {
		t.Fatalf("unexpected saga-absent-transport state after sweep: %+v", absRun)
	}

	// Sweep pass 2 with oracleMode=1:
	// - saga-uncertain-transport -> ConfirmedApplied -> marks step 1 committed WITHOUT re-running step 1 Action,
	//   then runs step 2 ("dispatch-fulfillment") to SagaStatusCompleted!
	// - saga-still-uncertain -> remains SagaStatusQuarantinedUncertain with structured audit trail!
	prevStep1Calls := step1ActionCalls.Load()
	oracleMode.Store(1)
	sweep2, err := coordReopened.SweepUncertainSagas(ctx)
	if err != nil {
		t.Fatalf("SweepUncertainSagas pass 2 failed: %v", err)
	}
	if sweep2.Inspected != 2 || sweep2.ConfirmedApplied != 1 || sweep2.StillUncertain != 1 {
		t.Fatalf("unexpected sweep2 counts: %+v", sweep2)
	}
	if step1ActionCalls.Load() != prevStep1Calls {
		t.Fatalf("ConfirmedApplied must NOT re-invoke step 1 Action (calls went %d -> %d)",
			prevStep1Calls, step1ActionCalls.Load())
	}
	appliedRun, ok := coordReopened.GetRun("saga-uncertain-transport")
	if !ok || appliedRun.Status != SagaStatusCompleted {
		t.Fatalf("expected saga-uncertain-transport to complete after ConfirmedApplied, got %+v", appliedRun)
	}
	if appliedRun.State["shipment_for"] != "ch_recovered_by_oracle" {
		t.Fatalf("expected step 2 to observe oracle-recovered charge_id, got %+v", appliedRun.State)
	}
	stillRun, ok := coordReopened.GetRun("saga-still-uncertain")
	if !ok || stillRun.Status != SagaStatusQuarantinedUncertain || len(stillRun.AuditTrail) < 4 {
		t.Fatalf("expected saga-still-uncertain to remain quarantined with audit trail, got %+v", stillRun)
	}

	// Now verify CRASH RECOVERY on crashedWALCopy (captured right after StepStatusInFlight fsync!):
	crashCoord, err := OpenDurableSagaCoordinator(DurableSagaConfig{StoragePath: crashedWALCopy})
	if err != nil {
		t.Fatalf("OpenDurableSagaCoordinator on crashedWALCopy failed: %v", err)
	}
	defer crashCoord.Close()

	crashedRun, ok := crashCoord.GetRun("saga-crash-1")
	if !ok {
		t.Fatalf("expected saga-crash-1 in crashed WAL")
	}
	if crashedRun.Status != SagaStatusQuarantinedUncertain {
		t.Fatalf("expected crashed in_flight run to recover into SagaStatusQuarantinedUncertain, got %s", crashedRun.Status)
	}
	if crashedRun.Steps[1].Status != StepStatusUncertain || crashedRun.Steps[1].FencingToken == 0 {
		t.Fatalf("expected step 1 StepStatusUncertain with non-zero FencingToken, got %+v", crashedRun.Steps[1])
	}

	// Register saga & sweep crashed coordinator -> oracle confirms applied -> completes step 2 cleanly!
	if err := crashCoord.RegisterSaga(makeSagaDef()); err != nil {
		t.Fatalf("RegisterSaga on crashCoord failed: %v", err)
	}
	crashSweep, err := crashCoord.SweepUncertainSagas(ctx)
	if err != nil || crashSweep.ConfirmedApplied != 1 {
		t.Fatalf("crashCoord SweepUncertainSagas failed: %+v, err=%v", crashSweep, err)
	}
	recoveredFinal, _ := crashCoord.GetRun("saga-crash-1")
	if recoveredFinal.Status != SagaStatusCompleted {
		t.Fatalf("expected crashed saga to reach SagaStatusCompleted after oracle sweep, got %s", recoveredFinal.Status)
	}
	if recoveredFinal.Steps[2].FencingToken <= recoveredFinal.Steps[1].FencingToken {
		t.Fatalf("expected monotonic FencingToken across crash recovery: step1=%d step2=%d",
			recoveredFinal.Steps[1].FencingToken, recoveredFinal.Steps[2].FencingToken)
	}
}

func TestDurableSagaCoordinator_WALCorruptionAndTornTail(t *testing.T) {
	tmpDir := t.TempDir()
	walPath := filepath.Join(tmpDir, "corrupt.wal")

	coord, err := OpenDurableSagaCoordinator(DurableSagaConfig{StoragePath: walPath})
	if err != nil {
		t.Fatal(err)
	}
	_ = coord.RegisterSaga(DurableSagaDef{
		Name: "simple",
		Steps: []DurableSagaStep{
			{
				Name: "s1",
				Action: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) {
					return map[string]any{"ok": true}, nil
				},
			},
		},
	})
	if _, err := coord.Execute(context.Background(), "run-1", "simple", nil); err != nil {
		t.Fatal(err)
	}
	if err := coord.Close(); err != nil {
		t.Fatal(err)
	}

	validBytes, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Append a 7-byte torn tail header: non-strict mode truncates cleanly and recovers run-1!
	tornPath := filepath.Join(tmpDir, "torn.wal")
	if err := os.WriteFile(tornPath, append(append([]byte(nil), validBytes...), []byte("RSW\x01\x99\x00\x00")...), 0o600); err != nil {
		t.Fatal(err)
	}
	// StrictTornTail=true must reject it
	if _, err := OpenDurableSagaCoordinator(DurableSagaConfig{StoragePath: tornPath, StrictTornTail: true}); !errors.Is(err, ErrCorruptLedger) {
		t.Fatalf("expected ErrCorruptLedger under StrictTornTail, got %v", err)
	}
	// Default StrictTornTail=false truncates torn tail and recovers intact frames
	tc, err := OpenDurableSagaCoordinator(DurableSagaConfig{StoragePath: tornPath})
	if err != nil {
		t.Fatalf("expected torn tail truncation to succeed, got %v", err)
	}
	if r, ok := tc.GetRun("run-1"); !ok || r.Status != SagaStatusCompleted {
		t.Fatalf("expected run-1 intact after torn-tail recovery, got ok=%v status=%s", ok, r.Status)
	}
	_ = tc.Close()

	// 2. Flip a byte inside a complete frame payload: CRC32C MUST detect corruption with ErrCorruptLedger!
	bitFlipPath := filepath.Join(tmpDir, "bitflip.wal")
	corrupted := append([]byte(nil), validBytes...)
	corrupted[len(corrupted)-5] ^= 0xFF
	if err := os.WriteFile(bitFlipPath, corrupted, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenDurableSagaCoordinator(DurableSagaConfig{StoragePath: bitFlipPath}); !errors.Is(err, ErrCorruptLedger) {
		t.Fatalf("expected ErrCorruptLedger on CRC32C payload bit-flip, got %v", err)
	}
}

func TestMerkleDriftTree_HierarchyDiffAndEngineTrigger(t *testing.T) {
	// 1. Order-independent RootHash determinism
	tForward := NewMerkleDriftTree(128)
	tReverse := NewMerkleDriftTree(128)
	const nKeys = 500
	for i := 0; i < nKeys; i++ {
		k := NewKey("prod", "Route", fmt.Sprintf("route-%04d", i))
		tForward.Upsert(k, []byte(fmt.Sprintf(`{"weight":%d}`, i)))
	}
	for i := nKeys - 1; i >= 0; i-- {
		k := NewKey("prod", "Route", fmt.Sprintf("route-%04d", i))
		tReverse.Upsert(k, []byte(fmt.Sprintf(`{"weight":%d}`, i)))
	}
	if tForward.RootHash() != tReverse.RootHash() {
		t.Fatalf("RootHash must be independent of insertion order: %x != %x", tForward.RootHash(), tReverse.RootHash())
	}

	// O(1) root equality skip
	sameDiff := DiffMerkleTrees(tForward, tReverse)
	if !sameDiff.InSync() || sameDiff.BucketsSkipped != 128 || sameDiff.BucketsInspected != 0 {
		t.Fatalf("expected O(1) root skip (128 skipped, 0 inspected), got %+v", sameDiff)
	}

	// 2. 10,000 keys with 5 drifted, 2 missing in observed, 3 extra in observed
	desired := NewMerkleDriftTree(256)
	observed := NewMerkleDriftTree(256)
	for i := 0; i < 10_000; i++ {
		k := NewKey("prod", "Pod", fmt.Sprintf("pod-%05d", i))
		spec := []byte(fmt.Sprintf(`{"image":"app:v1","ordinal":%d}`, i))
		desired.Upsert(k, spec)
		observed.Upsert(k, spec)
	}

	driftedIndices := []int{17, 1042, 4099, 7777, 9901}
	var wantDrifted []Key
	for _, idx := range driftedIndices {
		k := NewKey("prod", "Pod", fmt.Sprintf("pod-%05d", idx))
		observed.Upsert(k, []byte(`{"image":"app:STALE"}`))
		wantDrifted = append(wantDrifted, k)
	}
	sortKeySlice(wantDrifted)

	missingKeys := []Key{
		NewKey("prod", "Pod", "pod-00200"),
		NewKey("prod", "Pod", "pod-08500"),
	}
	for _, k := range missingKeys {
		observed.Delete(k)
	}
	sortKeySlice(missingKeys)

	extraKeys := []Key{
		NewKey("prod", "Pod", "orphan-a"),
		NewKey("prod", "Pod", "orphan-b"),
		NewKey("prod", "Pod", "orphan-c"),
	}
	for _, k := range extraKeys {
		observed.Upsert(k, []byte(`{"orphan":true}`))
	}
	sortKeySlice(extraKeys)

	diff := DiffMerkleTrees(desired, observed)
	if !reflect.DeepEqual(diff.DriftedKeys, wantDrifted) {
		t.Fatalf("DriftedKeys = %v, want %v", diff.DriftedKeys, wantDrifted)
	}
	if !reflect.DeepEqual(diff.MissingInObserved, missingKeys) {
		t.Fatalf("MissingInObserved = %v, want %v", diff.MissingInObserved, missingKeys)
	}
	if !reflect.DeepEqual(diff.ExtraInObserved, extraKeys) {
		t.Fatalf("ExtraInObserved = %v, want %v", diff.ExtraInObserved, extraKeys)
	}
	if diff.BucketsSkipped+diff.BucketsInspected != 256 {
		t.Fatalf("BucketsSkipped (%d) + BucketsInspected (%d) != 256", diff.BucketsSkipped, diff.BucketsInspected)
	}
	// At most 10 keys changed -> at most 10 buckets inspected, >= 246 buckets skipped!
	if diff.BucketsInspected > 10 || diff.BucketsSkipped < 246 {
		t.Fatalf("expected subtree pruning to inspect <= 10 buckets, got inspected=%d skipped=%d",
			diff.BucketsInspected, diff.BucketsSkipped)
	}

	// 3. Concurrent cross-diff deadlock & race safety
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if id%2 == 0 {
					_ = DiffMerkleTrees(desired, observed)
				} else {
					_ = DiffMerkleTrees(observed, desired)
				}
			}
		}(g)
	}
	wg.Wait()

	// 4. Engine.TriggerMerkleDiff triggers ONLY drifted/missing/extra keys
	ctx := context.Background()
	var reconciledMu sync.Mutex
	reconciledKeys := make(map[Key]int)

	eng, err := NewEngine(Config{
		Name:               "merkle-engine",
		MaxWorkers:         4,
		MinAttemptInterval: 0,
		Handler: func(_ context.Context, a *Attempt) (Result, error) {
			reconciledMu.Lock()
			reconciledKeys[a.Key]++
			reconciledMu.Unlock()
			return Converged("synced"), nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer eng.Shutdown(ctx)

	desSmall := NewMerkleDriftTree(64)
	obsSmall := NewMerkleDriftTree(64)
	for i := 0; i < 1000; i++ {
		k := NewKey("default", "ConfigMap", fmt.Sprintf("cfg-%04d", i))
		payload := []byte(fmt.Sprintf("v1-%d", i))
		desSmall.Upsert(k, payload)
		obsSmall.Upsert(k, payload)
	}
	kDrift := NewKey("default", "ConfigMap", "cfg-0042")
	kMissing := NewKey("default", "ConfigMap", "cfg-0500")
	kExtra := NewKey("default", "ConfigMap", "cfg-extra")
	obsSmall.Upsert(kDrift, []byte("stale"))
	obsSmall.Delete(kMissing)
	obsSmall.Upsert(kExtra, []byte("orphan"))

	triggered, err := eng.TriggerMerkleDiff(ctx, desSmall, obsSmall)
	if err != nil {
		t.Fatalf("TriggerMerkleDiff failed: %v", err)
	}
	if triggered != 3 {
		t.Fatalf("TriggerMerkleDiff triggered = %d, want 3", triggered)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if eng.Stats().AttemptsConverged >= 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	reconciledMu.Lock()
	defer reconciledMu.Unlock()
	if len(reconciledKeys) != 3 || reconciledKeys[kDrift] != 1 || reconciledKeys[kMissing] != 1 || reconciledKeys[kExtra] != 1 {
		t.Fatalf("expected ONLY the 3 changed keys to be reconciled, got %+v", reconciledKeys)
	}
}

// ============================================================================
// Benchmarks: MerkleDriftTree (10,000 keys, 5 drifted) vs Full Linear Map Scan
// ============================================================================

func BenchmarkDiffMerkleTrees_10000Keys_5Drifted(b *testing.B) {
	desired := NewMerkleDriftTree(512)
	observed := NewMerkleDriftTree(512)
	for i := 0; i < 10_000; i++ {
		k := NewKey("prod", "Workload", fmt.Sprintf("svc-%05d", i))
		spec := []byte(fmt.Sprintf(`{"replicas":3,"version":"v1.4.2","id":%d}`, i))
		desired.Upsert(k, spec)
		observed.Upsert(k, spec)
	}
	for _, idx := range []int{101, 2345, 5001, 7890, 9993} {
		k := NewKey("prod", "Workload", fmt.Sprintf("svc-%05d", idx))
		observed.Upsert(k, []byte(`{"replicas":1,"version":"v1.4.1","drifted":true}`))
	}
	_ = desired.RootHash()
	_ = observed.RootHash()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := DiffMerkleTrees(desired, observed)
		if len(res.DriftedKeys) != 5 {
			b.Fatalf("expected 5 drifted keys, got %d", len(res.DriftedKeys))
		}
	}
}

func BenchmarkLinearMapScan_10000Keys_5Drifted(b *testing.B) {
	desiredMap := make(map[Key][32]byte, 10_000)
	observedMap := make(map[Key][32]byte, 10_000)
	for i := 0; i < 10_000; i++ {
		k := NewKey("prod", "Workload", fmt.Sprintf("svc-%05d", i))
		dig := sha256.Sum256([]byte(fmt.Sprintf(`{"replicas":3,"version":"v1.4.2","id":%d}`, i)))
		desiredMap[k] = dig
		observedMap[k] = dig
	}
	for _, idx := range []int{101, 2345, 5001, 7890, 9993} {
		k := NewKey("prod", "Workload", fmt.Sprintf("svc-%05d", idx))
		observedMap[k] = sha256.Sum256([]byte(`{"replicas":1,"version":"v1.4.1","drifted":true}`))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var drifted, missing, extra []Key
		for k, dDig := range desiredMap {
			oDig, ok := observedMap[k]
			if !ok {
				missing = append(missing, k)
			} else if dDig != oDig {
				drifted = append(drifted, k)
			}
		}
		for k := range observedMap {
			if _, ok := desiredMap[k]; !ok {
				extra = append(extra, k)
			}
		}
		sort.Slice(drifted, func(a, c int) bool { return compareKeys(drifted[a], drifted[c]) < 0 })
		if len(drifted) != 5 || len(missing) != 0 || len(extra) != 0 {
			b.Fatalf("unexpected linear diff result: drifted=%d", len(drifted))
		}
	}
}

func BenchmarkDiffMerkleTrees_10000Keys_0Drifted_RootMatch(b *testing.B) {
	desired := NewMerkleDriftTree(512)
	observed := NewMerkleDriftTree(512)
	for i := 0; i < 10_000; i++ {
		k := NewKey("prod", "Workload", fmt.Sprintf("svc-%05d", i))
		spec := []byte(fmt.Sprintf(`{"replicas":3,"id":%d}`, i))
		desired.Upsert(k, spec)
		observed.Upsert(k, spec)
	}
	_ = desired.RootHash()
	_ = observed.RootHash()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := DiffMerkleTrees(desired, observed)
		if !res.InSync() {
			b.Fatal("expected trees in sync")
		}
	}
}

func BenchmarkDurableSagaCoordinator_InMemory3Step(b *testing.B) {
	ctx := context.Background()
	coord, err := OpenDurableSagaCoordinator(DurableSagaConfig{})
	if err != nil {
		b.Fatal(err)
	}
	defer coord.Close()

	_ = coord.RegisterSaga(DurableSagaDef{
		Name: "bench-saga",
		Steps: []DurableSagaStep{
			{Name: "s1", Action: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) { return nil, nil }},
			{Name: "s2", Action: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) { return nil, nil }},
			{Name: "s3", Action: func(_ context.Context, _ *DurableStepContext) (map[string]any, error) { return nil, nil }},
		},
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := coord.Execute(ctx, fmt.Sprintf("bench-%d", i), "bench-saga", nil); err != nil {
			b.Fatal(err)
		}
	}
}
