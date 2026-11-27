package vass

import (
	"sync"
	"testing"
)

func buildUnboundedDoublerVASS() *VASS {
	// 3-state, 3-counter VASS:
	//   Counters: c0 (work), c1 (accumulated), c2 (bounded permit <= 1)
	//   q0: drains c0 -> produces 2 in c1 (doubling!) while holding permit c2=1
	//   q0 -> q1: swaps mode (consumes permit c2=1 -> 0)
	//   q1: moves c1 -> c0 and restores permit at q1 -> q0
	//   q0 -> q2: commits when c2 == 1 (consumes permit c2=1 -> 0; c2 can NEVER reach 2!)
	return &VASS{
		States:         []string{"PumpMode", "ReloadMode", "Committed"},
		Dimension:      3,
		Counters:       []string{"c0", "c1", "permit"},
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		Transitions: []VASSTransition{
			// t0: PumpMode self-loop: (-1, +2, 0) requiring permit >= 1 (Pre=[1,0,1], Post=[0,2,1])
			{Name: "double_step", From: 0, To: 0, Pre: []int{1, 0, 1}, Post: []int{0, 2, 1}},
			// t1: PumpMode -> ReloadMode (consumes permit)
			{Name: "enter_reload", From: 0, To: 1, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
			// t2: ReloadMode self-loop: transfers c1 -> c0
			{Name: "transfer_back", From: 1, To: 1, Delta: []int{1, -1, 0}},
			// t3: ReloadMode -> PumpMode (restores permit)
			{Name: "exit_reload", From: 1, To: 0, Pre: []int{0, 0, 0}, Post: []int{0, 0, 1}},
			// t4: PumpMode -> Committed (consumes permit)
			{Name: "commit", From: 0, To: 2, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
		},
	}
}

func TestDecideBackwardCoverabilityUnboundedVASS(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected vass Version v0.2.0, got %q", Version)
	}

	sys := buildUnboundedDoublerVASS()

	// 1. Coverable target (Committed, [0, 6, 0]) requires multiple unbounded doubling rounds:
	//    (1,0,1) -> (0,2,1) -> reload -> (2,0,1) -> (0,4,1) -> reload -> (4,0,1) -> (1,6,1) -> commit -> (1,6,0) >= (0,6,0)!
	repCov, err := DecideBackwardCoverabilityVASS(BackwardCoverabilityQuery{
		System:         sys,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 6, 0},
	})
	if err != nil {
		t.Fatalf("DecideBackwardCoverabilityVASS(coverable) failed: %v", err)
	}
	if !repCov.Coverable || !repCov.WitnessVerified || !repCov.AntichainVerified {
		t.Fatalf("expected (Committed, [0,6,0]) to be coverable with verified witness & antichain, got %+v", repCov)
	}
	if len(repCov.FinalMarking) != 3 || repCov.FinalMarking[1] < 6 {
		t.Fatalf("expected simulated final marking c1 >= 6, got %v", repCov.FinalMarking)
	}

	// 2. Uncoverable target (Committed, [0, 2, 1]) on the SAME infinite-state VASS:
	//    Even though c0 and c1 are unbounded, entering Committed consumes the single permit (c2=0),
	//    so permit >= 1 at Committed is UNCOVERABLE! Backward set saturation terminates cleanly by Dickson's Lemma!
	repUncov, err := DecideBackwardCoverabilityVASS(BackwardCoverabilityQuery{
		System:         sys,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 2, 1},
	})
	if err != nil {
		t.Fatalf("DecideBackwardCoverabilityVASS(uncoverable) failed: %v", err)
	}
	if repUncov.Coverable || !repUncov.AntichainVerified || repUncov.TotalBasisElements == 0 {
		t.Fatalf("expected (Committed, [0,2,1]) to be proven uncoverable with finite antichain basis, got %+v", repUncov)
	}
}

func TestAnalyzeVASSBoundednessAndRackoffWitnesses(t *testing.T) {
	// 1. Unbounded multi-state VASS: counters 0 and 1 reach Omega (-1) while counter 2 has tight bound 1!
	unbSys := buildUnboundedDoublerVASS()
	repUnb, err := AnalyzeVASSBoundedness(unbSys, 5000)
	if err != nil {
		t.Fatalf("AnalyzeVASSBoundedness(unbounded) failed: %v", err)
	}
	if repUnb.Bounded || !repUnb.CertificateVerified || repUnb.PumpingWitness == nil || !repUnb.PumpingWitness.WitnessVerified {
		t.Fatalf("expected unbounded VASS with forward-verified omega-pumping witness, got %+v", repUnb)
	}
	if repUnb.CounterBounds[0] != Omega || repUnb.CounterBounds[1] != Omega || repUnb.CounterBounds[2] != 1 {
		t.Fatalf("expected bounds [Omega, Omega, 1], got %v", repUnb.CounterBounds)
	}
	if !vecStrictlyLess(repUnb.PumpingWitness.BaseMarking, repUnb.PumpingWitness.PumpedMarking) {
		t.Fatalf("expected strict pumping dominance m < m', got m=%v m'=%v",
			repUnb.PumpingWitness.BaseMarking, repUnb.PumpingWitness.PumpedMarking)
	}

	// 2. Bounded Petri-net mutex lifted via VASSFromPetriNet:
	mutexNet := &VASSNet{
		Places:      []string{"Idle", "CS", "Mutex"},
		Transitions: []string{"Acquire", "Release"},
		Pre:         [][]int{{1, 0, 1}, {0, 1, 0}},
		Post:        [][]int{{0, 1, 0}, {1, 0, 1}},
		Initial:     []int{3, 0, 1},
	}
	boundedVASS, err := VASSFromPetriNet(mutexNet)
	if err != nil {
		t.Fatalf("VASSFromPetriNet failed: %v", err)
	}
	repBnd, err := AnalyzeVASSBoundedness(boundedVASS, 5000)
	if err != nil {
		t.Fatalf("AnalyzeVASSBoundedness(bounded) failed: %v", err)
	}
	if !repBnd.Bounded || !repBnd.DeadlockFree || !repBnd.CertificateVerified || repBnd.PumpingWitness != nil {
		t.Fatalf("expected bounded deadlock-free mutex VASS, got %+v", repBnd)
	}
	// Reachable markings: (3,0,1) <-> (2,1,0) => exactly 2 reachable configurations, CS bound == 1!
	if repBnd.ReachableConfigurationsCount != 2 || repBnd.CounterBounds[1] != 1 {
		t.Fatalf("expected 2 reachable states and CS bound 1, got count=%d bounds=%v",
			repBnd.ReachableConfigurationsCount, repBnd.CounterBounds)
	}
}

func TestCheckNecessaryReachabilityEquationAllPruningClasses(t *testing.T) {
	// VASS with:
	//   - States: q0, q1, q2 (where q2 has no incoming transitions -> disconnected!)
	//   - Counters (dim=3):
	//       c0 + c1 conserved (t0: (-2, +2, 0), t1: (+2, -2, 0)) -> BOTH sum invariant AND mod-2 parity invariant!
	//       c2 monotone increasing (t2: q0 -> q1 with (0, 0, +1), t3: q1 -> q0 with (0, 0, +1)) -> irreversible drift!
	sys := &VASS{
		States:         []string{"q0", "q1", "q2_isolated"},
		Dimension:      3,
		Counters:       []string{"c0", "c1", "c2_monotone"},
		InitialState:   0,
		InitialMarking: []int{4, 0, 2},
		Transitions: []VASSTransition{
			{Name: "even_fwd", From: 0, To: 0, Delta: []int{-2, 2, 0}},
			{Name: "even_rev", From: 0, To: 0, Delta: []int{2, -2, 0}},
			{Name: "hop_01", From: 0, To: 1, Delta: []int{0, 0, 1}},
			{Name: "hop_10", From: 1, To: 0, Delta: []int{0, 0, 1}},
		},
	}

	// Case 1: Control-state graph disconnection (q0 -/->* q2_isolated):
	r1, err := CheckNecessaryReachabilityEquation(ReachabilityEquationQuery{
		System:         sys,
		InitialState:   0,
		InitialMarking: []int{4, 0, 2},
		TargetState:    2,
		TargetMarking:  []int{4, 0, 2},
	})
	if err != nil {
		t.Fatalf("Case 1 failed: %v", err)
	}
	if !r1.ProvenUnreachable || r1.Reason != "control_graph_disconnected" || !r1.CertificateVerified {
		t.Fatalf("expected control_graph_disconnected certificate, got %+v", r1)
	}

	// Case 2: Rational conservation invariant violation (c0 + c1 changes from 4 to 6):
	r2, err := CheckNecessaryReachabilityEquation(ReachabilityEquationQuery{
		System:         sys,
		InitialState:   0,
		InitialMarking: []int{4, 0, 2},
		TargetState:    0,
		TargetMarking:  []int{4, 2, 2},
	})
	if err != nil {
		t.Fatalf("Case 2 failed: %v", err)
	}
	if !r2.ProvenUnreachable || r2.Reason != "rational_invariant_violation" || !r2.CertificateVerified {
		t.Fatalf("expected rational_invariant_violation certificate, got %+v", r2)
	}

	// Case 3: Integer lattice / modular GCD violation:
	//   (4, 0, 2) -> (3, 1, 2): c0 + c1 == 4 (rationally feasible via x_0 = 1/2!),
	//   yet every transition changes c0 and c1 by multiples of 2 => impossible over Z (ModularDivisor == 2)!
	r3, err := CheckNecessaryReachabilityEquation(ReachabilityEquationQuery{
		System:         sys,
		InitialState:   0,
		InitialMarking: []int{4, 0, 2},
		TargetState:    0,
		TargetMarking:  []int{3, 1, 2},
	})
	if err != nil {
		t.Fatalf("Case 3 failed: %v", err)
	}
	if !r3.ProvenUnreachable || r3.Reason != "integer_lattice_gcd_violation" ||
		!r3.RationalEquationFeasible || r3.IntegerEquationFeasible ||
		r3.ModularDivisor != 2 || !r3.CertificateVerified {
		t.Fatalf("expected integer_lattice_gcd_violation (mod 2) certificate, got %+v", r3)
	}

	// Case 4: Non-negative Farkas cone violation:
	//   (4, 0, 2) at q0 -> (2, 2, 0) at q0: integer solution exists (x_0=1, x_2=-1, x_3=-1),
	//   yet c2 can only increase so NO x >= 0 exists! Certified by exact integer Farkas dual y!
	r4, err := CheckNecessaryReachabilityEquation(ReachabilityEquationQuery{
		System:         sys,
		InitialState:   0,
		InitialMarking: []int{4, 0, 2},
		TargetState:    0,
		TargetMarking:  []int{2, 2, 0},
	})
	if err != nil {
		t.Fatalf("Case 4 failed: %v", err)
	}
	if !r4.ProvenUnreachable || r4.Reason != "nonnegative_farkas_violation" ||
		!r4.IntegerEquationFeasible || r4.NonNegativeRationalFeasible || !r4.CertificateVerified {
		t.Fatalf("expected nonnegative_farkas_violation certificate, got %+v", r4)
	}

	// Case 5: Genuinely reachable configuration (q0, [4,0,2]) -> (q1, [2,2,3]) via t0 + t2:
	r5, err := CheckNecessaryReachabilityEquation(ReachabilityEquationQuery{
		System:         sys,
		InitialState:   0,
		InitialMarking: []int{4, 0, 2},
		TargetState:    1,
		TargetMarking:  []int{2, 2, 3},
	})
	if err != nil {
		t.Fatalf("Case 5 failed: %v", err)
	}
	if !r5.PotentiallyReachable || r5.ProvenUnreachable || !r5.NonNegativeRationalFeasible || len(r5.RationalParikhWitness) != 4 {
		t.Fatalf("expected reachable state equation feasible, got %+v", r5)
	}

	// Concurrent safety across backward coverability, boundedness, and Farkas state equation:
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = DecideBackwardCoverabilityVASS(BackwardCoverabilityQuery{
				System:         buildUnboundedDoublerVASS(),
				InitialState:   0,
				InitialMarking: []int{1, 0, 1},
				TargetState:    2,
				TargetMarking:  []int{0, 4, 0},
			})
			_, _ = CheckNecessaryReachabilityEquation(ReachabilityEquationQuery{
				System:         sys,
				InitialState:   0,
				InitialMarking: []int{4, 0, 2},
				TargetState:    0,
				TargetMarking:  []int{2, 2, 0},
			})
		}()
	}
	wg.Wait()
}

func BenchmarkDecideBackwardCoverabilityVASS(b *testing.B) {
	sys := buildUnboundedDoublerVASS()
	q := BackwardCoverabilityQuery{
		System:         sys,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 8, 0},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := DecideBackwardCoverabilityVASS(q)
		if err != nil || !rep.Coverable {
			b.Fatalf("unexpected result: err=%v", err)
		}
	}
}

func BenchmarkAnalyzeVASSBoundedness(b *testing.B) {
	sys := buildUnboundedDoublerVASS()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := AnalyzeVASSBoundedness(sys, 2000)
		if err != nil || rep.Bounded {
			b.Fatalf("unexpected result: err=%v", err)
		}
	}
}

func BenchmarkCheckNecessaryReachabilityEquation(b *testing.B) {
	sys := buildUnboundedDoublerVASS()
	q := ReachabilityEquationQuery{
		System:         sys,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 4, 2},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := CheckNecessaryReachabilityEquation(q)
		if err != nil || !rep.ProvenUnreachable {
			b.Fatalf("unexpected result: err=%v", err)
		}
	}
}
