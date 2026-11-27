package timedauto

import (
	"errors"
	"sync"
	"testing"
)

func TestExtraLUPlusCoarserThanNormalizeKAndDeadClockReduction(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %q", Version)
	}

	// Automaton with asymmetric L/U bounds and a dead clock z in post-handshake states:
	// - x has large upper bound U(x)=200 in "looping" and lower bound L(x)=40 on exit, then becomes dead in "done".
	// - tick resets every 10ms in "looping".
	// - audit is reset at entry and ONLY checked in "init" (dead in "looping", "done", and "unreachable_err").
	ta := &TimedAutomaton{
		Clocks: []string{"x", "tick", "audit"},
		Locations: []Location{
			{Name: "init", Invariants: []ClockConstraint{{Clock: "audit", Op: "<=", Bound: 5}}},
			{Name: "looping", Invariants: []ClockConstraint{{Clock: "x", Op: "<=", Bound: 200}, {Clock: "tick", Op: "<=", Bound: 10}}},
			{Name: "done"},
			{Name: "unreachable_err"},
		},
		InitialLocation: "init",
		Edges: []Edge{
			{
				Source: "init",
				Target: "looping",
				Action: "start",
				Guards: []ClockConstraint{{Clock: "audit", Op: ">=", Bound: 1}},
				Resets: []string{"x", "tick"},
			},
			{
				Source: "looping",
				Target: "looping",
				Action: "step_tick",
				Guards: []ClockConstraint{{Clock: "tick", Op: "==", Bound: 10}},
				Resets: []string{"tick"},
			},
			{
				Source: "looping",
				Target: "done",
				Action: "finish",
				Guards: []ClockConstraint{{Clock: "x", Op: ">=", Bound: 40}},
			},
			{
				// Unreachable: invariant x <= 200 blocks x > 250
				Source: "looping",
				Target: "unreachable_err",
				Action: "overflow",
				Guards: []ClockConstraint{{Clock: "x", Op: ">", Bound: 250}},
			},
		},
	}

	bounds, err := ComputeLocationLUBounds(ta)
	if err != nil {
		t.Fatalf("ComputeLocationLUBounds failed: %v", err)
	}
	// At "looping", "audit" is never referenced again -> dead clock (L=-1, U=-1)!
	if bounds.L["looping"][2] != NoClockBound || bounds.U["looping"][2] != NoClockBound {
		t.Fatalf("expected 'audit' to be dead at 'looping', got L=%v U=%v", bounds.L["looping"], bounds.U["looping"])
	}
	// At "init", x and tick are reset on the only outgoing edge "start" -> dead at "init"!
	if bounds.L["init"][0] != NoClockBound || bounds.U["init"][0] != NoClockBound {
		t.Fatalf("expected 'x' (reset on start) to be killed/dead at 'init', got L=%v U=%v", bounds.L["init"], bounds.U["init"])
	}

	luRes, err := VerifyTimedSafetyWithWitness(ta, TimedSafetySpec{
		UnsafeLocation: "unreachable_err",
		Extrapolation:  ExtrapolationExtraLUPlus,
	})
	if err != nil {
		t.Fatalf("ExtraLUPlus safety check failed: %v", err)
	}
	kRes, err := VerifyTimedSafetyWithWitness(ta, TimedSafetySpec{
		UnsafeLocation: "unreachable_err",
		Extrapolation:  ExtrapolationNormalizeK,
	})
	if err != nil {
		t.Fatalf("NormalizeK safety check failed: %v", err)
	}

	if !luRes.Safe || !kRes.Safe {
		t.Fatalf("expected both ExtraLUPlus and NormalizeK to prove SAFE, got lu=%+v k=%+v", luRes, kRes)
	}
	if luRes.ExploredZones >= kRes.ExploredZones {
		t.Fatalf("expected ExtraLUPlus (%d zones) to explore strictly fewer zones than NormalizeK (%d zones)",
			luRes.ExploredZones, kRes.ExploredZones)
	}
	if len(luRes.ReachableLocations) != len(kRes.ReachableLocations) {
		t.Fatalf("reachable location mismatch: LU=%v vs K=%v", luRes.ReachableLocations, kRes.ReachableLocations)
	}
}

func TestVerifyTimedSafetyWithWitnessStrictFractionalAndReplayRejection(t *testing.T) {
	// Strict open-interval timed automaton requiring non-integer rational delays:
	// s0 --(x > 1 && x < 2, reset y)--> s1 --(y > 0 && x < 2)--> breach
	// Total elapsed time must satisfy 1 < t_1 < t_2 < 2 (e.g., t_1 = 3/2 = 1.5, t_2 = 7/4 = 1.75)!
	ta := &TimedAutomaton{
		Clocks: []string{"x", "y"},
		Locations: []Location{
			{Name: "s0", Invariants: []ClockConstraint{{Clock: "x", Op: "<=", Bound: 2}}},
			{Name: "s1", Invariants: []ClockConstraint{{Clock: "x", Op: "<=", Bound: 2}}},
			{Name: "urgent_hop", Urgent: true},
			{Name: "breach"},
		},
		InitialLocation: "s0",
		Edges: []Edge{
			{
				Source: "s0",
				Target: "s1",
				Action: "a1",
				Guards: []ClockConstraint{
					{Clock: "x", Op: ">", Bound: 1},
					{Clock: "x", Op: "<", Bound: 2},
				},
				Resets: []string{"y"},
			},
			{
				Source: "s1",
				Target: "urgent_hop",
				Action: "a2",
				Guards: []ClockConstraint{
					{Clock: "y", Op: ">", Bound: 0},
					{Clock: "x", Op: "<", Bound: 2},
				},
			},
			{
				Source: "urgent_hop",
				Target: "breach",
				Action: "immediate_alarm",
			},
		},
	}

	spec := TimedSafetySpec{
		UnsafeLocation: "breach",
		UnsafeGuards:   []ClockConstraint{{Clock: "x", Op: "<", Bound: 2}},
	}
	res, err := VerifyTimedSafetyWithWitness(ta, spec)
	if err != nil {
		t.Fatalf("VerifyTimedSafetyWithWitness failed: %v", err)
	}
	if res.Safe || !res.UnsafeReachable {
		t.Fatalf("expected breach to be reachable, got %+v", res)
	}
	if len(res.CounterexampleTrace) != 4 {
		t.Fatalf("expected 4 trace steps (s0, s1, urgent_hop, breach), got %d", len(res.CounterexampleTrace))
	}
	if res.CounterexampleTrace[2].Delay != 0 {
		t.Fatalf("expected zero delay at urgent_hop, got %v", res.CounterexampleTrace[2].Delay)
	}
	if !(res.TotalTraceDuration > 1.0 && res.TotalTraceDuration < 2.0) {
		t.Fatalf("expected strict fractional total duration in (1, 2), got %v (%s)",
			res.TotalTraceDuration, res.TotalTraceDurationRational.String())
	}
	if err := ReplayConcreteTimedTrace(ta, res.CounterexampleTrace, spec); err != nil {
		t.Fatalf("independent ReplayConcreteTimedTrace failed on valid witness: %v", err)
	}

	// Tamper 1: non-zero delay at Urgent location MUST fail closed in ReplayConcreteTimedTrace!
	badUrgent := append([]TimedTraceStep(nil), res.CounterexampleTrace...)
	badUrgent[2].Delay = 0.25
	badUrgent[2].DelayRational = NewTimedRational(1, 4)
	if err := ReplayConcreteTimedTrace(ta, badUrgent, spec); !errors.Is(err, ErrInvalidTrace) {
		t.Fatalf("expected ErrInvalidTrace on positive delay in urgent location, got %v", err)
	}

	// Tamper 2: violate strict guard x > 1 on step 0 by setting delay = 1 (boundary x == 1)!
	badGuard := append([]TimedTraceStep(nil), res.CounterexampleTrace...)
	badGuard[0].Delay = 1.0
	badGuard[0].DelayRational = NewTimedRational(1, 1)
	badGuard[0].ExitClocks = map[string]float64{"x": 1.0, "y": 1.0}
	badGuard[0].ExitClocksRational = map[string]TimedRational{"x": NewTimedRational(1, 1), "y": NewTimedRational(1, 1)}
	if err := ReplayConcreteTimedTrace(ta, badGuard, spec); !errors.Is(err, ErrInvalidTrace) {
		t.Fatalf("expected ErrInvalidTrace on violated strict guard x > 1, got %v", err)
	}
}

func TestParallelCompositionAndSettlementSLATimedSuite(t *testing.T) {
	// Verify unmatched binary channel send "orphan!" cannot fire unilaterally in parallel composition.
	sender := &TimedAutomaton{
		Clocks:          []string{"c1"},
		Locations:       []Location{{Name: "a0"}, {Name: "a1"}},
		InitialLocation: "a0",
		Edges: []Edge{
			{Source: "a0", Target: "a1", Action: "orphan!"},
		},
	}
	receiver := &TimedAutomaton{
		Clocks:          []string{"c2"},
		Locations:       []Location{{Name: "b0"}, {Name: "b1"}},
		InitialLocation: "b0",
		Edges: []Edge{
			{Source: "b0", Target: "b1", Action: "other_chan?"},
		},
	}
	prod, err := ComposeTimedAutomataProduct(sender, receiver)
	if err != nil {
		t.Fatalf("ComposeTimedAutomataProduct failed: %v", err)
	}
	if len(prod.Edges) != 0 {
		t.Fatalf("expected 0 synchronized edges for mismatched channels, got %d", len(prod.Edges))
	}

	rep, err := VerifySettlementSLATimedSuite()
	if err != nil {
		t.Fatalf("VerifySettlementSLATimedSuite failed: %v", err)
	}
	if !rep.AllChecksPassed {
		t.Fatalf("expected AllChecksPassed=true, got %+v", rep)
	}
	if !(rep.CompliantExtraLUPlusZones < rep.CompliantNormalizeKZones) {
		t.Fatalf("expected ExtraLUPlus zones (%d) < NormalizeK zones (%d)",
			rep.CompliantExtraLUPlusZones, rep.CompliantNormalizeKZones)
	}
	if !(rep.LaggingWitnessDurationMs > 300.0) {
		t.Fatalf("expected lagging Nostro counterexample duration > 300ms, got %v (%s)",
			rep.LaggingWitnessDurationMs, rep.LaggingWitnessRationalMs)
	}
}

func TestTimedAutoConcurrentRaceSafety(t *testing.T) {
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := VerifySettlementSLATimedSuite()
			if err != nil {
				errs <- err
				return
			}
			if !rep.AllChecksPassed {
				errs <- ErrInvalidTrace
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent race safety failure: %v", err)
	}
}

func BenchmarkExtraLUPlusSettlementSafety(b *testing.B) {
	safeEngine := BuildCLSPvPEngineAutomaton(240, 40, 300)
	safeMon := BuildLiquiditySLAMonitorAutomaton(300)
	prod, err := ComposeTimedAutomataProduct(safeEngine, safeMon)
	if err != nil {
		b.Fatal(err)
	}
	breachLocs := collectBreachLocations(prod)
	spec := TimedSafetySpec{
		UnsafeLocations: breachLocs,
		Extrapolation:   ExtrapolationExtraLUPlus,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := VerifyTimedSafetyWithWitness(prod, spec)
		if err != nil || !res.Safe {
			b.Fatalf("unexpected result: %v %+v", err, res)
		}
	}
}

func BenchmarkNormalizeKSettlementSafety(b *testing.B) {
	safeEngine := BuildCLSPvPEngineAutomaton(240, 40, 300)
	safeMon := BuildLiquiditySLAMonitorAutomaton(300)
	prod, err := ComposeTimedAutomataProduct(safeEngine, safeMon)
	if err != nil {
		b.Fatal(err)
	}
	breachLocs := collectBreachLocations(prod)
	spec := TimedSafetySpec{
		UnsafeLocations: breachLocs,
		Extrapolation:   ExtrapolationNormalizeK,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := VerifyTimedSafetyWithWitness(prod, spec)
		if err != nil || !res.Safe {
			b.Fatalf("unexpected result: %v %+v", err, res)
		}
	}
}

func BenchmarkVerifySettlementSLATimedSuite(b *testing.B) {
	for i := 0; i < b.N; i++ {
		rep, err := VerifySettlementSLATimedSuite()
		if err != nil || !rep.AllChecksPassed {
			b.Fatalf("suite failed: %v", err)
		}
	}
}
