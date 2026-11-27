package concurrency

import "testing"

func TestVerifySemaphoreProtocolVASSInConcurrency(t *testing.T) {
	// 1. Safe lock acquisition order: DeadlockFree == true, MaxActiveLocks == 1
	preSafe := [][]int{{1, 0, 1}, {0, 1, 0}}
	postSafe := [][]int{{0, 1, 0}, {1, 0, 1}}
	resSafe := VerifySemaphoreProtocolVASS(preSafe, postSafe, []int{3, 0, 1}, 1)
	if !resSafe.DeadlockFree || !resSafe.Bounded || resSafe.MaxActiveLocks != 1 {
		t.Fatalf("expected safe semaphore protocol to be bounded, deadlock-free, and mutex-preserving: %+v", resSafe)
	}

	// 2. Dining Philosophers AB-BA lock inversion:
	// Places: P0=WorkerA_Idle(1), P1=WorkerA_HasL1(0), P2=WorkerB_Idle(1), P3=WorkerB_HasL2(0), P4=Lock1(1), P5=Lock2(1)
	// T0: WorkerA takes Lock1 (P0+P4 -> P1)
	// T1: WorkerB takes Lock2 (P2+P5 -> P3)
	// T2: WorkerA takes Lock2 & finishes (P1+P5 -> P0+P4+P5)
	// T3: WorkerB takes Lock1 & finishes (P3+P4 -> P2+P4+P5)
	preDeadlock := [][]int{
		{1, 0, 0, 0, 1, 0},
		{0, 0, 1, 0, 0, 1},
		{0, 1, 0, 0, 0, 1},
		{0, 0, 0, 1, 1, 0},
	}
	postDeadlock := [][]int{
		{0, 1, 0, 0, 0, 0},
		{0, 0, 0, 1, 0, 0},
		{1, 0, 0, 0, 1, 1},
		{0, 0, 1, 0, 1, 1},
	}
	resDL := VerifySemaphoreProtocolVASS(preDeadlock, postDeadlock, []int{1, 0, 1, 0, 1, 1}, 1)
	if resDL.DeadlockFree {
		t.Fatalf("expected AB-BA lock-order inversion to be detected as a deadlock")
	}
}
