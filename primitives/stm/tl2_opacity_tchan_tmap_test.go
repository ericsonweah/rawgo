package stm

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSTMVersionV020(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version = %q, got %q", "v0.2.0", Version)
	}
}

func TestTL2OpacityPreventsMidTransactionZombieReads(t *testing.T) {
	// Invariant: varA and varB are ALWAYS equal in every committed state.
	// Without TL2 read-stamp opacity, a transaction that reads varA, gets preempted while
	// a writer commits (varA+1, varB+1), and then reads varB would observe varA != varB
	// mid-transaction (which could trigger division-by-zero or slice bounds panics before commit!).
	varA := NewTVar(100)
	varB := NewTVar(100)

	var zombieReads atomic.Int64
	stopWriters := make(chan struct{})
	var writerWG sync.WaitGroup

	for w := 0; w < 4; w++ {
		writerWG.Add(1)
		go func() {
			defer writerWG.Done()
			for {
				select {
				case <-stopWriters:
					return
				default:
				}
				_, _ = Atomically(func(tx *Tx) error {
					cur := varA.Read(tx)
					varA.Write(tx, cur+1)
					varB.Write(tx, cur+1)
					return nil
				})
			}
		}()
	}

	var readerWG sync.WaitGroup
	for r := 0; r < 8; r++ {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			for i := 0; i < 250; i++ {
				_, err := Atomically(func(tx *Tx) error {
					a := varA.Read(tx)
					runtime.Gosched() // Maximize window for concurrent writers to commit between reads!
					b := varB.Read(tx)
					if a != b {
						zombieReads.Add(1)
					}
					return nil
				})
				if err != nil {
					t.Errorf("reader transaction failed: %v", err)
				}
			}
		}()
	}

	readerWG.Wait()
	close(stopWriters)
	writerWG.Wait()

	if z := zombieReads.Load(); z != 0 {
		t.Fatalf("TL2 opacity violated: observed %d mid-transaction zombie reads where varA != varB", z)
	}
}

func TestConditionalBlockingRetryWatchesOnlyReadSetAndRespectsContext(t *testing.T) {
	watched := NewTVar(0)
	unrelated := NewTVar(0)

	var parkedAttempts atomic.Int64
	doneCh := make(chan int, 1)
	errCh := make(chan error, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	go func() {
		attempts, err := AtomicallyWithContext(ctx, func(tx *Tx) error {
			parkedAttempts.Add(1)
			v := watched.Read(tx)
			if v < 42 {
				return Retry(tx)
			}
			return nil
		})
		if err != nil {
			errCh <- err
			return
		}
		doneCh <- attempts
	}()

	// Wait until the consumer transaction has executed its initial attempt and parked on watched.
	deadline := time.Now().Add(time.Second)
	for parkedAttempts.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(15 * time.Millisecond)

	// Mutate `unrelated` 50 times: must NOT wake up the transaction parked on `watched`!
	for i := 1; i <= 50; i++ {
		_, _ = Atomically(func(tx *Tx) error {
			unrelated.Write(tx, i)
			return nil
		})
	}
	time.Sleep(15 * time.Millisecond)
	if got := parkedAttempts.Load(); got != 1 {
		t.Fatalf("expected parked transaction NOT to wake or busy-spin on unrelated TVar commits; attempts=%d, want 1", got)
	}

	// Now commit watched = 42 -> must deterministically wake the parked transaction!
	_, _ = Atomically(func(tx *Tx) error {
		watched.Write(tx, 42)
		return nil
	})

	select {
	case err := <-errCh:
		t.Fatalf("parked transaction returned error: %v", err)
	case totalAttempts := <-doneCh:
		if totalAttempts != 2 {
			t.Fatalf("expected exact wakeup with 2 attempts (initial + post-commit), got %d", totalAttempts)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for watched TVar commit to wake Retry() transaction")
	}

	// Verify context cancellation cleanly unparks a blocked Retry() transaction
	neverReady := NewTVar(false)
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer shortCancel()
	_, cancelErr := AtomicallyWithContext(shortCtx, func(tx *Tx) error {
		if !neverReady.Read(tx) {
			return Retry(tx)
		}
		return nil
	})
	if !errors.Is(cancelErr, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded on cancelled Retry, got %v", cancelErr)
	}
}

func TestAlwaysInvariantEnforcesCommitRollbackAndPreventsWriteSkew(t *testing.T) {
	checking := NewTVar(100)
	savings := NewTVar(100)

	// Register invariant: checking + savings >= 100 and neither negative.
	if err := AlwaysInvariant(func(tx *Tx) error {
		c := checking.Read(tx)
		s := savings.Read(tx)
		if c < 0 || s < 0 {
			return errors.New("negative balance")
		}
		if c+s < 100 {
			return errors.New("combined reserve below 100")
		}
		return nil
	}); err != nil {
		t.Fatalf("AlwaysInvariant registration failed: %v", err)
	}

	// 1. Valid withdrawal keeping reserve >= 100 succeeds
	if _, err := Atomically(func(tx *Tx) error {
		checking.Write(tx, 40) // 40 + 100 = 140 >= 100
		return nil
	}); err != nil {
		t.Fatalf("expected valid withdrawal to commit, got %v", err)
	}

	// 2. Violating withdrawal (checking = 40, setting savings = 20 -> 60 < 100) MUST automatically roll back!
	_, err := Atomically(func(tx *Tx) error {
		savings.Write(tx, 20)
		return nil
	})
	if !errors.Is(err, ErrInvariantViolated) {
		t.Fatalf("expected ErrInvariantViolated when breaking reserve invariant, got %v", err)
	}

	var curC, curS int
	_, _ = Atomically(func(tx *Tx) error {
		curC = checking.Read(tx)
		curS = savings.Read(tx)
		return nil
	})
	if curC != 40 || curS != 100 {
		t.Fatalf("expected rolled-back state (40, 100), got (%d, %d)", curC, curS)
	}
}

func TestTChanBoundedBackpressureAndComposableOrElseSelect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	chA := NewTChan[int](4)
	chB := NewTChan[int](4)

	const perChan = 100
	const totalItems = perChan * 2

	var prodWG sync.WaitGroup
	prodWG.Add(2)

	// Producer A pushes even numbers 0, 2, ..., 198
	go func() {
		defer prodWG.Done()
		for i := 0; i < perChan; i++ {
			val := i * 2
			if _, err := AtomicallyWithContext(ctx, func(tx *Tx) error {
				return chA.Send(tx, val)
			}); err != nil {
				t.Errorf("chA.Send(%d) failed: %v", val, err)
				return
			}
		}
	}()

	// Producer B pushes odd numbers 1, 3, ..., 199
	go func() {
		defer prodWG.Done()
		for i := 0; i < perChan; i++ {
			val := i*2 + 1
			if _, err := AtomicallyWithContext(ctx, func(tx *Tx) error {
				return chB.Send(tx, val)
			}); err != nil {
				t.Errorf("chB.Send(%d) failed: %v", val, err)
				return
			}
		}
	}()

	// Consumer selects atomically from EITHER chA OR chB using composable OrElse!
	seen := make([]bool, totalItems)
	for count := 0; count < totalItems; count++ {
		var got int
		_, err := AtomicallyWithContext(ctx, func(tx *Tx) error {
			return OrElse(tx,
				func(sub *Tx) error {
					v, err := chA.Recv(sub)
					if err != nil {
						return err
					}
					got = v
					return nil
				},
				func(sub *Tx) error {
					v, err := chB.Recv(sub)
					if err != nil {
						return err
					}
					got = v
					return nil
				},
			)
		})
		if err != nil {
			t.Fatalf("OrElse select Recv failed at item %d: %v", count, err)
		}
		if got < 0 || got >= totalItems || seen[got] {
			t.Fatalf("unexpected or duplicate item %d from OrElse TChan select", got)
		}
		seen[got] = true
	}

	prodWG.Wait()
}

func TestTMapStripedConcurrencyAndTransactionalRollback(t *testing.T) {
	tm := NewTMap[string, int]()

	const workers = 8
	const keysPerWorker = 50
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < keysPerWorker; k++ {
				key := fmt.Sprintf("w%d-k%d", workerID, k)
				_, err := Atomically(func(tx *Tx) error {
					tm.Put(tx, key, workerID*1000+k)
					return nil
				})
				if err != nil {
					t.Errorf("tm.Put(%s) failed: %v", key, err)
				}
			}
		}()
	}
	wg.Wait()

	var mapLen int
	_, _ = Atomically(func(tx *Tx) error {
		mapLen = tm.Len(tx)
		return nil
	})
	if mapLen != workers*keysPerWorker {
		t.Fatalf("TMap.Len = %d, want %d", mapLen, workers*keysPerWorker)
	}

	// Verify aborted transaction rolls back Put and Delete on TMap!
	_, err := Atomically(func(tx *Tx) error {
		tm.Put(tx, "ghost-key", 99999)
		tm.Delete(tx, "w0-k0")
		return errors.New("intentional rollback")
	})
	if err == nil {
		t.Fatal("expected intentional rollback error")
	}

	var ghostFound, w0Found bool
	var w0Val int
	_, _ = Atomically(func(tx *Tx) error {
		_, ghostFound = tm.Get(tx, "ghost-key")
		w0Val, w0Found = tm.Get(tx, "w0-k0")
		return nil
	})
	if ghostFound {
		t.Fatal("aborted Put('ghost-key') leaked into committed TMap")
	}
	if !w0Found || w0Val != 0 {
		t.Fatalf("aborted Delete('w0-k0') mutated committed TMap: found=%v val=%d", w0Found, w0Val)
	}

	// Verify committed Delete decrements Len cleanly
	var deleted bool
	_, _ = Atomically(func(tx *Tx) error {
		deleted = tm.Delete(tx, "w0-k0")
		return nil
	})
	if !deleted {
		t.Fatal("expected committed Delete('w0-k0') to return true")
	}
	_, _ = Atomically(func(tx *Tx) error {
		mapLen = tm.Len(tx)
		return nil
	})
	if mapLen != workers*keysPerWorker-1 {
		t.Fatalf("expected TMap.Len=%d after Delete, got %d", workers*keysPerWorker-1, mapLen)
	}
}

func BenchmarkTChanSendRecvAtomically(b *testing.B) {
	ch := NewTChan[int64](64)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = Atomically(func(tx *Tx) error {
			if err := ch.Send(tx, int64(i)); err != nil {
				return err
			}
			_, err := ch.Recv(tx)
			return err
		})
	}
}

func BenchmarkTMapPutGetAtomically(b *testing.B) {
	tm := NewTMap[int, int]()
	for k := 0; k < 256; k++ {
		_, _ = Atomically(func(tx *Tx) error {
			tm.Put(tx, k, k*10)
			return nil
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := i & 255
		_, _ = Atomically(func(tx *Tx) error {
			v, _ := tm.Get(tx, key)
			tm.Put(tx, key, v+1)
			return nil
		})
	}
}
