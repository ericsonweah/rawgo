package petri

import "testing"

func TestPetriNetMutualExclusionDeadlockFreeAndCounterexampleTrace(t *testing.T) {
	// 1. Safe 2-Process Mutual Exclusion Petri-Net with a shared Mutex token
	safeNet := NewNet("mutex-safe-protocol")
	safeNet.AddPlace("p1_idle", 1, 1, false)
	safeNet.AddPlace("p1_crit", 0, 1, false)
	safeNet.AddPlace("p2_idle", 1, 1, false)
	safeNet.AddPlace("p2_crit", 0, 1, false)
	safeNet.AddPlace("mutex", 1, 1, false)

	safeNet.AddTransition("p1_enter", map[string]int{"p1_idle": 1, "mutex": 1}, map[string]int{"p1_crit": 1}, nil)
	safeNet.AddTransition("p1_exit", map[string]int{"p1_crit": 1}, map[string]int{"p1_idle": 1, "mutex": 1}, nil)
	safeNet.AddTransition("p2_enter", map[string]int{"p2_idle": 1, "mutex": 1}, map[string]int{"p2_crit": 1}, nil)
	safeNet.AddTransition("p2_exit", map[string]int{"p2_crit": 1}, map[string]int{"p2_idle": 1, "mutex": 1}, nil)

	inv := InvariantSpec{
		Name:      "mutual_exclusion_critical_section",
		Places:    []string{"p1_crit", "p2_crit"},
		MaxTokens: 1,
	}
	rep := safeNet.Explore(1000, inv)
	if !rep.DeadlockFree || !rep.QuasiLive || !rep.InvariantsVerified || rep.KBound != 1 || rep.ReachableStates != 3 {
		t.Fatalf("unexpected verification report for safe mutex net: %+v", rep)
	}

	// 2. Deadlocking Coffman Lock-Ordering Petri-Net (Lock A then Lock B vs Lock B then Lock A)
	deadlockNet := NewNet("coffman-circular-wait")
	deadlockNet.AddPlace("t1_start", 1, 1, false)
	deadlockNet.AddPlace("t1_holds_a", 0, 1, false)
	deadlockNet.AddPlace("t1_crit", 0, 1, false)
	deadlockNet.AddPlace("t2_start", 1, 1, false)
	deadlockNet.AddPlace("t2_holds_b", 0, 1, false)
	deadlockNet.AddPlace("t2_crit", 0, 1, false)
	deadlockNet.AddPlace("lock_a", 1, 1, false)
	deadlockNet.AddPlace("lock_b", 1, 1, false)

	deadlockNet.AddTransition("t1_acq_a", map[string]int{"t1_start": 1, "lock_a": 1}, map[string]int{"t1_holds_a": 1}, nil)
	deadlockNet.AddTransition("t1_acq_b", map[string]int{"t1_holds_a": 1, "lock_b": 1}, map[string]int{"t1_crit": 1}, nil)
	deadlockNet.AddTransition("t1_rel", map[string]int{"t1_crit": 1}, map[string]int{"t1_start": 1, "lock_a": 1, "lock_b": 1}, nil)

	deadlockNet.AddTransition("t2_acq_b", map[string]int{"t2_start": 1, "lock_b": 1}, map[string]int{"t2_holds_b": 1}, nil)
	deadlockNet.AddTransition("t2_acq_a", map[string]int{"t2_holds_b": 1, "lock_a": 1}, map[string]int{"t2_crit": 1}, nil)
	deadlockNet.AddTransition("t2_rel", map[string]int{"t2_crit": 1}, map[string]int{"t2_start": 1, "lock_a": 1, "lock_b": 1}, nil)

	dlRep := deadlockNet.Explore(1000)
	if dlRep.DeadlockFree || len(dlRep.DeadlockMarkings) != 1 || len(dlRep.DeadlockTrace) != 2 {
		t.Fatalf("expected Coffman circular-wait deadlock with 2-step trace, got %+v", dlRep)
	}
}
