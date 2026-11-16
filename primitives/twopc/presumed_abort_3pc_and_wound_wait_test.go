package twopc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPresumedAbortDurable2PCBinaryAndJSONWALRecoveryAndOptimizations(t *testing.T) {
	for _, format := range []WALFormat{WALFormatBinary, WALFormatJSON} {
		t.Run(fmt.Sprintf("format_%d", format), func(t *testing.T) {
			walPath := filepath.Join(t.TempDir(), "coord.wal")
			fileStore, err := OpenFileWALStore(walPath, format)
			if err != nil {
				t.Fatalf("OpenFileWALStore: %v", err)
			}
			defer fileStore.Close()

			dc := NewDurableCoordinator(fileStore)
			ctx := context.Background()

			// 1. One-Phase Commit (1PC) optimization: 1 cohort => 0 coordinator WAL writes!
			var onePhaseCalled bool
			res1PC, err := dc.Execute(ctx, "tx-1pc", []DurableParticipant{
				{
					ID:             "single-shard",
					OnePhaseCommit: func(context.Context, string) error { onePhaseCalled = true; return nil },
				},
			})
			if err != nil || !onePhaseCalled || !res1PC.OnePhaseOptimized || res1PC.ForcedWALWrites != 0 || fileStore.TotalRecordCount() != 0 {
				t.Fatalf("expected 1PC optimization with 0 WAL records, got res=%+v totalRecs=%d err=%v",
					res1PC, fileStore.TotalRecordCount(), err)
			}

			// 2. 100% Read-Only optimization: all VoteReadOnly => 0 Phase 2 messages, 0 WAL records!
			var roCommitCalls int
			resRO, err := dc.Execute(ctx, "tx-readonly", []DurableParticipant{
				{
					ID:      "replica-a",
					Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteReadOnly, nil },
					Commit:  func(context.Context, string) error { roCommitCalls++; return nil },
				},
				{
					ID:      "replica-b",
					Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteReadOnly, nil },
					Commit:  func(context.Context, string) error { roCommitCalls++; return nil },
				},
			})
			if err != nil || !resRO.ReadOnlyOptimized || roCommitCalls != 0 || fileStore.ForcedSyncCount() != 0 {
				t.Fatalf("expected ReadOnly optimization with 0 commits & 0 syncs, got res=%+v commits=%d err=%v",
					resRO, roCommitCalls, err)
			}

			// 3. Presumed-Abort on VoteNo: aborts ONLY VoteYes cohorts, writes ZERO WAL records, inquiry returns ABORTED!
			var abortedCohorts []string
			resAbort, err := dc.Execute(ctx, "tx-abort-pra", []DurableParticipant{
				{
					ID:      "mut-1",
					Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteYes, nil },
					Abort:   func(context.Context, string) error { abortedCohorts = append(abortedCohorts, "mut-1"); return nil },
				},
				{
					ID:      "ro-skip",
					Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteReadOnly, nil },
					Abort:   func(context.Context, string) error { abortedCohorts = append(abortedCohorts, "ro-skip"); return nil },
				},
				{
					ID:      "mut-2-no",
					Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteNo, nil },
					Abort:   func(context.Context, string) error { abortedCohorts = append(abortedCohorts, "mut-2-no"); return nil },
				},
			})
			if !errors.Is(err, ErrParticipantAborted) || resAbort.State != StateAborted {
				t.Fatalf("expected ErrParticipantAborted, got res=%+v err=%v", resAbort, err)
			}
			if !reflect.DeepEqual(abortedCohorts, []string{"mut-1"}) {
				t.Fatalf("expected Abort sent ONLY to VoteYes cohort [mut-1], got %v", abortedCohorts)
			}
			if fileStore.ForcedSyncCount() != 0 || fileStore.TotalRecordCount() != 0 {
				t.Fatalf("expected Presumed-Abort to write 0 WAL records on Phase 1 abort, got syncs=%d recs=%d",
					fileStore.ForcedSyncCount(), fileStore.TotalRecordCount())
			}
			if got := dc.PresumedAbortInquiry("tx-abort-pra"); got != StateAborted {
				t.Fatalf("expected PresumedAbortInquiry=ABORTED for forgotten tx, got %s", got)
			}
			if got := dc.PresumedAbortInquiry("tx-never-existed"); got != StateAborted {
				t.Fatalf("expected PresumedAbortInquiry=ABORTED for unknown tx, got %s", got)
			}

			// 4. Mixed VoteYes + VoteReadOnly Commit: 1 forced COMMIT write, Phase 2 sent ONLY to VoteYes cohorts!
			var committedCohorts []string
			resMixed, err := dc.Execute(ctx, "tx-mixed-commit", []DurableParticipant{
				{
					ID:      "shard-write-1",
					Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteYes, nil },
					Commit:  func(context.Context, string) error { committedCohorts = append(committedCohorts, "shard-write-1"); return nil },
				},
				{
					ID:      "shard-ro-2",
					Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteReadOnly, nil },
					Commit:  func(context.Context, string) error { committedCohorts = append(committedCohorts, "shard-ro-2"); return nil },
				},
				{
					ID:      "shard-write-3",
					Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteYes, nil },
					Commit:  func(context.Context, string) error { committedCohorts = append(committedCohorts, "shard-write-3"); return nil },
				},
			})
			if err != nil || resMixed.State != StateCommitted || !resMixed.ReadOnlyOptimized || fileStore.ForcedSyncCount() != 1 {
				t.Fatalf("expected mixed commit with 1 forced sync, got res=%+v syncs=%d err=%v",
					resMixed, fileStore.ForcedSyncCount(), err)
			}
			if !reflect.DeepEqual(committedCohorts, []string{"shard-write-1", "shard-write-3"}) {
				t.Fatalf("expected Phase 2 Commit sent ONLY to mutating cohorts, got %v", committedCohorts)
			}
		})
	}

	// 5. Simulated Coordinator Crash + Torn Tail + Deterministic In-Doubt Recovery
	memStore := NewMemoryWALStore(WALFormatBinary)
	ctx := context.Background()
	// Completed transaction (PREPARED + COMMIT + END)
	_ = memStore.Append(WALRecord{Type: WALRecordPrepared, TxID: "tx-done", Participants: []string{"p1", "p2"}}, false)
	_ = memStore.Append(WALRecord{Type: WALRecordCommit, TxID: "tx-done", Participants: []string{"p1", "p2"}}, true)
	_ = memStore.Append(WALRecord{Type: WALRecordEnd, TxID: "tx-done"}, false)
	// Crashed AFTER PREPARED but BEFORE COMMIT decision -> must be Presumed-Aborted!
	_ = memStore.Append(WALRecord{Type: WALRecordPrepared, TxID: "tx-in-doubt-abort", Participants: []string{"p1", "p2"}}, false)
	// Crashed AFTER forced COMMIT decision but BEFORE END -> must be Re-Committed!
	_ = memStore.Append(WALRecord{Type: WALRecordPrepared, TxID: "tx-in-doubt-commit", Participants: []string{"p1", "p2"}}, false)
	_ = memStore.Append(WALRecord{Type: WALRecordCommit, TxID: "tx-in-doubt-commit", Participants: []string{"p1", "p2"}}, true)
	// Torn incomplete tail bytes from power loss during crash
	memStore.InjectTornTail([]byte{'R', 'G', 'W', 'L', 0x00, 0x00, 0x00, 0x25, 0x02, 0xde, 0xad})

	syncsBeforeRecovery := memStore.ForcedSyncCount()
	var recoveredCommits []string
	var recoveredAborts []string
	dir := map[string]DurableParticipant{
		"p1": {
			ID:     "p1",
			Commit: func(_ context.Context, txID string) error { recoveredCommits = append(recoveredCommits, "p1:"+txID); return nil },
			Abort:  func(_ context.Context, txID string) error { recoveredAborts = append(recoveredAborts, "p1:"+txID); return nil },
		},
		"p2": {
			ID:     "p2",
			Commit: func(_ context.Context, txID string) error { recoveredCommits = append(recoveredCommits, "p2:"+txID); return nil },
			Abort:  func(_ context.Context, txID string) error { recoveredAborts = append(recoveredAborts, "p2:"+txID); return nil },
		},
	}

	rep, err := RecoverInDoubtTransactions(ctx, memStore, dir)
	if err != nil {
		t.Fatalf("RecoverInDoubtTransactions: %v", err)
	}
	if rep.AlreadyCompletedCount != 1 ||
		!reflect.DeepEqual(rep.PresumedAbortedTxIDs, []string{"tx-in-doubt-abort"}) ||
		!reflect.DeepEqual(rep.RecommittedTxIDs, []string{"tx-in-doubt-commit"}) {
		t.Fatalf("unexpected recovery report: %+v", rep)
	}
	if !reflect.DeepEqual(recoveredAborts, []string{"p2:tx-in-doubt-abort", "p1:tx-in-doubt-abort"}) {
		t.Fatalf("expected reverse-order presumed abort on tx-in-doubt-abort, got %v", recoveredAborts)
	}
	if !reflect.DeepEqual(recoveredCommits, []string{"p1:tx-in-doubt-commit", "p2:tx-in-doubt-commit"}) {
		t.Fatalf("expected re-commit on tx-in-doubt-commit, got %v", recoveredCommits)
	}
	// Presumed-Abort recovery must NOT issue any forced abort log sync!
	if memStore.ForcedSyncCount() != syncsBeforeRecovery {
		t.Fatalf("expected 0 forced WAL syncs during recovery, got %d -> %d", syncsBeforeRecovery, memStore.ForcedSyncCount())
	}
}

func TestNonBlockingThreePhaseCommitAndAutonomousTimeoutTermination(t *testing.T) {
	coord := NewThreePCCoordinator(200 * time.Millisecond)
	ctx := context.Background()

	// 1. Full 3PC Commit: CanCommit -> PreCommit -> DoCommit
	var phases []string
	mkCohort := func(id string) ThreePCParticipant {
		return ThreePCParticipant{
			ID:        id,
			CanCommit: func(context.Context, string) (bool, error) { phases = append(phases, "can:"+id); return true, nil },
			PreCommit: func(context.Context, string) error { phases = append(phases, "pre:"+id); return nil },
			DoCommit:  func(context.Context, string) error { phases = append(phases, "do:"+id); return nil },
			Abort:     func(context.Context, string) error { phases = append(phases, "abort:"+id); return nil },
		}
	}
	res, err := coord.Execute(ctx, "3pc-ok", []ThreePCParticipant{mkCohort("c1"), mkCohort("c2")})
	if err != nil || res.State != StateCommitted {
		t.Fatalf("expected 3PC StateCommitted, got %+v err=%v", res, err)
	}
	wantPhases := []string{"can:c1", "can:c2", "pre:c1", "pre:c2", "do:c1", "do:c2"}
	if !reflect.DeepEqual(phases, wantPhases) {
		t.Fatalf("expected strict 3PC barrier ordering %v, got %v", wantPhases, phases)
	}

	// 2. Phase 2 PreCommit timeout triggers safe unanimous Abort before any cohort reaches DoCommit
	var abortedInP2 []string
	resP2Fail, err := coord.Execute(ctx, "3pc-p2-timeout", []ThreePCParticipant{
		{
			ID:        "c1",
			CanCommit: func(context.Context, string) (bool, error) { return true, nil },
			PreCommit: func(context.Context, string) error { return nil },
			Abort:     func(context.Context, string) error { abortedInP2 = append(abortedInP2, "c1"); return nil },
		},
		{
			ID:        "c2-slow",
			CanCommit: func(context.Context, string) (bool, error) { return true, nil },
			PreCommit: func(pCtx context.Context, _ string) error {
				<-pCtx.Done()
				return pCtx.Err()
			},
			Abort: func(context.Context, string) error { abortedInP2 = append(abortedInP2, "c2-slow"); return nil },
		},
	})
	if !errors.Is(err, ErrPreCommitFailed) || resP2Fail.State != StateAborted || len(abortedInP2) != 2 {
		t.Fatalf("expected ErrPreCommitFailed & both cohorts aborted, got res=%+v aborted=%v err=%v", resP2Fail, abortedInP2, err)
	}

	// 3. Autonomous Termination Case A: Coordinator crashed before any cohort received PreCommit (all UNCERTAIN) => ABORT
	var autoAborted []string
	cohortsA := []ThreePCParticipant{
		{ID: "n1", Abort: func(context.Context, string) error { autoAborted = append(autoAborted, "n1"); return nil }},
		{ID: "n2", Abort: func(context.Context, string) error { autoAborted = append(autoAborted, "n2"); return nil }},
	}
	autoResA, err := TerminateAutonomous3PC(ctx, "3pc-crash-uncertain", map[string]TxState{
		"n1": StateUncertain,
		"n2": StateUncertain,
	}, cohortsA)
	if err != nil || autoResA.State != StateAborted || !autoResA.AutonomousTerminated || len(autoAborted) != 2 {
		t.Fatalf("expected autonomous ABORT when all cohorts are UNCERTAIN, got %+v err=%v", autoResA, err)
	}

	// 4. Autonomous Termination Case B: Coordinator crashed mid-PreCommit (n1 PRECOMMITTED, n2 UNCERTAIN) => COMMIT
	var autoPre, autoDo []string
	cohortsB := []ThreePCParticipant{
		{
			ID:        "n1",
			PreCommit: func(context.Context, string) error { autoPre = append(autoPre, "n1"); return nil },
			DoCommit:  func(context.Context, string) error { autoDo = append(autoDo, "n1"); return nil },
		},
		{
			ID:        "n2",
			PreCommit: func(context.Context, string) error { autoPre = append(autoPre, "n2"); return nil },
			DoCommit:  func(context.Context, string) error { autoDo = append(autoDo, "n2"); return nil },
		},
	}
	autoResB, err := TerminateAutonomous3PC(ctx, "3pc-crash-precommitted", map[string]TxState{
		"n1": StatePreCommitted,
		"n2": StateUncertain,
	}, cohortsB)
	if err != nil || autoResB.State != StateCommitted || !reflect.DeepEqual(autoPre, []string{"n2"}) || len(autoDo) != 2 {
		t.Fatalf("expected n2 promoted to PreCommit and both committed, got res=%+v pre=%v do=%v err=%v",
			autoResB, autoPre, autoDo, err)
	}
}

func TestWoundWaitLockManagerZeroDeadlockUnderHighContention(t *testing.T) {
	lm := NewWoundWaitLockManager()
	ctx := context.Background()

	// 1. Deterministic Older-Wounds-Younger vs Younger-Waits-For-Older verification
	tsOld := lm.BeginTx("tx-older")     // ts = 1
	tsYoung := lm.BeginTx("tx-younger") // ts = 2
	if tsOld >= tsYoung {
		t.Fatalf("expected tsOld < tsYoung, got %d >= %d", tsOld, tsYoung)
	}

	// Younger acquires resource "acct-1"; Older requests "acct-1" -> Younger is WOUNDED immediately!
	if err := lm.Acquire(ctx, "tx-younger", "acct-1", LockExclusive); err != nil {
		t.Fatalf("younger initial acquire: %v", err)
	}
	if err := lm.Acquire(ctx, "tx-older", "acct-1", LockExclusive); err != nil {
		t.Fatalf("older preempting younger should succeed immediately, got: %v", err)
	}
	if err := lm.Acquire(ctx, "tx-younger", "acct-2", LockExclusive); !errors.Is(err, ErrTransactionWounded) {
		t.Fatalf("expected wounded younger tx to receive ErrTransactionWounded, got %v", err)
	}
	lm.ReleaseAll("tx-younger", true)
	lm.RestartTx("tx-younger", tsYoung)

	// Now Older holds "acct-1"; restarted Younger requests "acct-1" -> Younger WAITS until Older releases!
	acquiredCh := make(chan error, 1)
	go func() {
		acquiredCh <- lm.Acquire(ctx, "tx-younger", "acct-1", LockExclusive)
	}()
	time.Sleep(15 * time.Millisecond)
	if ok, detail := lm.VerifyDeadlockFreeInvariant(); !ok {
		t.Fatalf("deadlock invariant violated while younger waits on older: %s", detail)
	}
	lm.ReleaseAll("tx-older")
	if err := <-acquiredCh; err != nil {
		t.Fatalf("expected younger to acquire lock once older released, got %v", err)
	}
	lm.ReleaseAll("tx-younger")

	// 2. Concurrent Multi-Resource Adversarial Contention Proof (Zero Deadlock Cycles & Zero Starvation)
	const (
		numWorkers    = 20
		txPerWorker   = 12
		numResources  = 8
	)
	var completed atomic.Int64
	stopInspector := make(chan struct{})
	inspectorErr := make(chan string, 1)

	go func() {
		for {
			select {
			case <-stopInspector:
				return
			default:
				if ok, detail := lm.VerifyDeadlockFreeInvariant(); !ok {
					select {
					case inspectorErr <- detail:
					default:
					}
					return
				}
				time.Sleep(500 * time.Microsecond)
			}
		}
	}()

	var wg sync.WaitGroup
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for k := 0; k < txPerWorker; k++ {
				txID := fmt.Sprintf("w%d-tx%d", workerID, k)
				birthTS := lm.BeginTx(txID)

				// Deliberately acquire 4 resources in worker-dependent conflicting orders (forward vs reverse!)
				keys := make([]string, 4)
				for i := 0; i < 4; i++ {
					var idx int
					if workerID%2 == 0 {
						idx = (workerID + k + i) % numResources
					} else {
						idx = (numResources*100 + workerID + k - i) % numResources
					}
					keys[i] = fmt.Sprintf("row-%d", idx)
				}

				for attempt := 0; ; attempt++ {
					wounded := false
					for idx, key := range keys {
						mode := LockExclusive
						if idx == 0 && (workerID+k)%3 == 0 {
							mode = LockShared
						}
						err := lm.Acquire(ctx, txID, key, mode)
						if errors.Is(err, ErrTransactionWounded) {
							wounded = true
							break
						}
						if err != nil {
							t.Errorf("unexpected Acquire error for %s: %v", txID, err)
							return
						}
					}
					if !wounded {
						lm.ReleaseAll(txID, false)
						completed.Add(1)
						break
					}
					// Roll back and restart with ORIGINAL birth timestamp (guarantees starvation freedom!)
					lm.ReleaseAll(txID, true)
					lm.RestartTx(txID, birthTS)
					if attempt > 2000 {
						t.Errorf("starvation detected for %s", txID)
						return
					}
				}
			}
		}(w)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case detail := <-inspectorErr:
		t.Fatalf("deadlock/monotonicity invariant failed: %s", detail)
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("timeout (deadlock!) waiting for Wound-Wait workers; completed=%d/%d stats=%+v",
			completed.Load(), numWorkers*txPerWorker, lm.Stats())
	}
	close(stopInspector)

	wantTotal := int64(numWorkers * txPerWorker)
	if completed.Load() != wantTotal {
		t.Fatalf("expected all %d transactions to commit without deadlock, got %d", wantTotal, completed.Load())
	}
	stats := lm.Stats()
	if stats.ActiveTransactions != 0 || stats.HeldResources != 0 || stats.WaitingRequests != 0 {
		t.Fatalf("expected clean lock table after completion, got %+v", stats)
	}
}

func BenchmarkDurable2PCPresumedAbortBinaryWAL(b *testing.B) {
	store := NewMemoryWALStore(WALFormatBinary)
	dc := NewDurableCoordinator(store, WithOnePhaseCommit(false))
	ctx := context.Background()
	cohorts := []DurableParticipant{
		{
			ID:      "orders",
			Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteYes, nil },
			Commit:  func(context.Context, string) error { return nil },
		},
		{
			ID:      "audit-ro",
			Prepare: func(context.Context, string) (VoteOutcome, error) { return VoteReadOnly, nil },
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := dc.Execute(ctx, "bench-tx", cohorts)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWoundWaitLockAcquireRelease(b *testing.B) {
	lm := NewWoundWaitLockManager()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lm.BeginTx("bench-tx")
		if err := lm.Acquire(ctx, "bench-tx", "res-a", LockExclusive); err != nil {
			b.Fatal(err)
		}
		if err := lm.Acquire(ctx, "bench-tx", "res-b", LockShared); err != nil {
			b.Fatal(err)
		}
		lm.ReleaseAll("bench-tx", false)
	}
}
