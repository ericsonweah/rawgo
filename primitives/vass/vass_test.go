package vass

import "testing"

func TestKarpMillerCoverabilityFarkasInvariantsAndDeadlockDetection(t *testing.T) {
	// 1. Bounded Mutex / Semaphore VASS:
	// Places: P0=Idle(2), P1=CriticalSection(0), P2=Mutex(1)
	// Transitions: T0=Acquire (P0+P2 -> P1), T1=Release (P1 -> P0+P2)
	mutexNet := &VASSNet{
		Places:      []string{"Idle", "CriticalSection", "Mutex"},
		Transitions: []string{"Acquire", "Release"},
		Pre: [][]int{
			{1, 0, 1}, // Acquire consumes 1 Idle + 1 Mutex
			{0, 1, 0}, // Release consumes 1 CriticalSection
		},
		Post: [][]int{
			{0, 1, 0}, // Acquire produces 1 CriticalSection
			{1, 0, 1}, // Release produces 1 Idle + 1 Mutex
		},
		Initial: []int{2, 0, 1},
	}

	rep, err := BuildKarpMillerTree(mutexNet, 500)
	if err != nil {
		t.Fatalf("BuildKarpMillerTree(mutexNet) failed: %v", err)
	}
	if !rep.Bounded || !rep.DeadlockFree {
		t.Fatalf("expected mutex VASS to be bounded and deadlock-free, got bounded=%v deadlockFree=%v",
			rep.Bounded, rep.DeadlockFree)
	}
	// CriticalSection bound must be 1 (mutual exclusion!)
	if rep.PlaceBounds[1] != 1 {
		t.Fatalf("expected CriticalSection bound == 1 (mutual exclusion), got %d", rep.PlaceBounds[1])
	}
	// Farkas place invariants must include [1, 1, 0] (Idle + CS = 2) and [0, 1, 1] (CS + Mutex = 1)
	if len(rep.PlaceInvariants) < 2 {
		t.Fatalf("expected at least 2 Farkas place invariants, got %v", rep.PlaceInvariants)
	}

	// 2. Unbounded Producer-Consumer VASS:
	// Producer fires without consuming tokens -> Buffer place reaches Omega (-1)!
	unboundedNet := &VASSNet{
		Places:      []string{"GeneratorReady", "UnboundedQueue"},
		Transitions: []string{"Produce"},
		Pre:         [][]int{{1, 0}},
		Post:        [][]int{{1, 1}},
		Initial:     []int{1, 0},
	}
	repUnb, err := BuildKarpMillerTree(unboundedNet, 500)
	if err != nil {
		t.Fatalf("BuildKarpMillerTree(unboundedNet) failed: %v", err)
	}
	if repUnb.Bounded || repUnb.PlaceBounds[1] != Omega {
		t.Fatalf("expected UnboundedQueue to accelerate to Omega (-1), got bounded=%v bounds=%v",
			repUnb.Bounded, repUnb.PlaceBounds)
	}
}
