package stm

import (
	"errors"
	"sync"
	"testing"
)

func TestSTMAtomicTransfersOrElseAndConcurrentConservation(t *testing.T) {
	acctA := NewTVar(1000)
	acctB := NewTVar(1000)
	acctC := NewTVar(0)

	// 1. Concurrent atomic transfers between A, B, and C must strictly conserve total sum = 2000
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := Atomically(func(tx *Tx) error {
				a := acctA.Read(tx)
				b := acctB.Read(tx)
				acctA.Write(tx, a-10)
				acctB.Write(tx, b+10)
				return nil
			})
			if err != nil {
				t.Errorf("transfer A->B failed: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			_, err := Atomically(func(tx *Tx) error {
				b := acctB.Read(tx)
				c := acctC.Read(tx)
				acctB.Write(tx, b-5)
				acctC.Write(tx, c+5)
				return nil
			})
			if err != nil {
				t.Errorf("transfer B->C failed: %v", err)
			}
		}()
	}
	wg.Wait()

	var total int
	_, _ = Atomically(func(tx *Tx) error {
		total = acctA.Read(tx) + acctB.Read(tx) + acctC.Read(tx)
		return nil
	})
	if total != 2000 {
		t.Fatalf("expected conserved total 2000 across concurrent STM transactions, got %d", total)
	}

	// 2. Composable OrElse fallback when primary calls Retry()
	primaryWallet := NewTVar(20)
	backupWallet := NewTVar(500)
	_, err := Atomically(func(tx *Tx) error {
		return OrElse(tx, func(sub *Tx) error {
			bal := primaryWallet.Read(sub)
			primaryWallet.Write(sub, bal-100) // speculative write that must be discarded!
			if bal < 100 {
				return sub.Retry()
			}
			return nil
		}, func(sub *Tx) error {
			bal := backupWallet.Read(sub)
			backupWallet.Write(sub, bal-100)
			return nil
		})
	})
	if err != nil {
		t.Fatalf("OrElse transaction failed: %v", err)
	}

	var pBal, bBal int
	_, _ = Atomically(func(tx *Tx) error {
		pBal = primaryWallet.Read(tx)
		bBal = backupWallet.Read(tx)
		return nil
	})
	if pBal != 20 || bBal != 400 {
		t.Fatalf("expected primaryWallet=20 (untouched) and backupWallet=400, got p=%d b=%d", pBal, bBal)
	}

	// 3. Aborted transaction rolls back all buffered writes
	_, err = Atomically(func(tx *Tx) error {
		backupWallet.Write(tx, 999999)
		return errors.New("abort")
	})
	if err == nil {
		t.Fatalf("expected error from aborted transaction")
	}
	_, _ = Atomically(func(tx *Tx) error {
		bBal = backupWallet.Read(tx)
		return nil
	})
	if bBal != 400 {
		t.Fatalf("expected aborted write rolled back, got %d", bBal)
	}
}
