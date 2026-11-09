package mtl

import (
	"math"
	"testing"
)

func TestAllenIntervalAlgebraPathConsistencyAndMTLQuantitativeRobustness(t *testing.T) {
	// 1. Verify Allen basic interval relation inference
	if r := InferAllenRelation(0, 2, 3, 5); r != AllenBefore {
		t.Fatalf("expected Before, got %v", r)
	}
	if r := InferAllenRelation(0, 3, 3, 6); r != AllenMeets {
		t.Fatalf("expected Meets, got %v", r)
	}
	if r := InferAllenRelation(2, 4, 1, 6); r != AllenDuring {
		t.Fatalf("expected During, got %v", r)
	}

	// 2. Verify Allen path-consistency inference:
	// Interval 0 Before Interval 1, and Interval 1 Meets Interval 2 => Interval 0 MUST be Before Interval 2!
	net := NewAllenNetwork(3)
	net.AddConstraint(0, 1, AllenBefore)
	net.AddConstraint(1, 2, AllenMeets)
	consistent, iters := net.PropagatePathConsistency()
	if !consistent || iters < 1 {
		t.Fatalf("expected consistent Allen network, got consistent=%v iters=%d", consistent, iters)
	}
	if net.Matrix[0][2] != AllenBefore {
		t.Fatalf("expected transitive deduction R[0][2] == Before, got %v", net.Matrix[0][2])
	}

	// Contradictory constraint: assert Interval 2 Before Interval 0 -> inconsistent!
	net.AddConstraint(2, 0, AllenBefore)
	if ok, _ := net.PropagatePathConsistency(); ok {
		t.Fatalf("expected cycle 0 < 1 m 2 < 0 to be detected as inconsistent")
	}

	// 3. Verify Metric Temporal Logic (MTL) Quantitative Robustness:
	// Formula: Always_[0, 3] ( request_rate >= 100 -> Eventually_[0, 1] ( cpu_headroom >= 20 ) )
	// Encoded via equivalence: Always_[0, 3] ( (request_rate <= 100) OR Eventually_[0, 1] (cpu_headroom >= 20) )
	trace := []SignalSample{
		{Time: 0.0, Values: map[string]float64{"request_rate": 80, "cpu_headroom": 35}},
		{Time: 1.0, Values: map[string]float64{"request_rate": 140, "cpu_headroom": 15}},
		{Time: 2.0, Values: map[string]float64{"request_rate": 130, "cpu_headroom": 28}},
		{Time: 3.0, Values: map[string]float64{"request_rate": 90, "cpu_headroom": 32}},
	}

	formula := &MTLFormula{
		Op:    "always",
		Start: 0.0,
		End:   3.0,
		Left: &MTLFormula{
			Op: "or",
			Left: &MTLFormula{
				Op:        "leq",
				Signal:    "request_rate",
				Threshold: 100.0,
			},
			Right: &MTLFormula{
				Op:    "eventually",
				Start: 0.0,
				End:   1.0,
				Left: &MTLFormula{
					Op:        "geq",
					Signal:    "cpu_headroom",
					Threshold: 20.0,
				},
			},
		},
	}

	rho := EvaluateMTLRobustness(trace, formula, 0)
	// At t=0: max(100-80=20, max(35-20=15, 15-20=-5)=15) = 20
	// At t=1: max(100-140=-40, max(15-20=-5, 28-20=8)=8) = 8
	// At t=2: max(100-130=-30, max(28-20=8, 32-20=12)=12) = 12
	// At t=3: max(100-90=10, 32-20=12) = 12
	// Overall Always_[0,3] robustness = min(20, 8, 12, 12) = +8.0!
	if math.Abs(rho-8.0) > 1e-9 {
		t.Fatalf("expected MTL quantitative robustness +8.0, got %f", rho)
	}
}
