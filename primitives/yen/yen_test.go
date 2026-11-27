package yen

import (
	"math"
	"math/rand"
	"testing"
)

func TestOpticalMeshKShortestBenchmarkAndWalkSeparation(t *testing.T) {
	req := BuildOpticalMeshKShortestBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve failed: %v", err)
	}
	if !res.Reachable || len(res.SimplePaths) != 6 || len(res.WalkPaths) != 6 {
		t.Fatalf("unexpected path counts: simple=%d walks=%d reachable=%v", len(res.SimplePaths), len(res.WalkPaths), res.Reachable)
	}
	if !res.LoopFreeSimpleVerified {
		t.Fatalf("expected LoopFreeSimpleVerified=true")
	}
	if !res.MonotoneCostVerified {
		t.Fatalf("expected MonotoneCostVerified=true")
	}
	if !res.SidetrackTelescopingVerified {
		t.Fatalf("expected SidetrackTelescopingVerified=true")
	}
	if !res.ExhaustiveOracleVerified {
		t.Fatalf("expected ExhaustiveOracleVerified=true")
	}
	if res.WalkStrictlyBeatsSimpleAt == 0 {
		t.Fatalf("expected cycled walk to strictly undercut a higher-rank simple path, Simple=%+v Walks=%+v", res.SimplePaths, res.WalkPaths)
	}
	if math.Abs(res.ShortestDistance-6.0) > 1e-12 {
		t.Fatalf("expected shortest distance 6.0 (0->1->2->8), got %v", res.ShortestDistance)
	}
}

func TestParallelMultiEdgesPreservedByYenAndEppstein(t *testing.T) {
	// Two parallel arcs 0->1 (weights 1, 2) and two parallel arcs 1->2 (weights 10, 20)
	// yield 4 distinct simple paths of costs 11, 12, 21, 22.
	req := KShortestRequest{
		NumVertices:      3,
		Source:           0,
		Sink:             2,
		K:                5,
		Mode:             "both",
		VerifyExhaustive: true,
		Arcs: []Arc{
			{ID: 100, From: 0, To: 1, Weight: 1},
			{ID: 101, From: 0, To: 1, Weight: 2},
			{ID: 200, From: 1, To: 2, Weight: 10},
			{ID: 201, From: 1, To: 2, Weight: 20},
		},
	}
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve parallel multi-edges failed: %v", err)
	}
	if len(res.SimplePaths) != 4 {
		t.Fatalf("expected exactly 4 simple paths on 2x2 parallel dipole, got %d", len(res.SimplePaths))
	}
	want := []float64{11, 12, 21, 22}
	for i, w := range want {
		if math.Abs(res.SimplePaths[i].Cost-w) > 1e-12 {
			t.Fatalf("rank %d simple cost=%v want %v", i+1, res.SimplePaths[i].Cost, w)
		}
		if math.Abs(res.WalkPaths[i].Cost-w) > 1e-12 {
			t.Fatalf("rank %d walk cost=%v want %v", i+1, res.WalkPaths[i].Cost, w)
		}
	}
	if !res.LoopFreeSimpleVerified || !res.ExhaustiveOracleVerified || !res.SidetrackTelescopingVerified {
		t.Fatalf("verification flags failed: %+v", res)
	}
}

func TestRandomizedGraphsAgainstExhaustiveOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(20261110))
	for trial := 0; trial < 35; trial++ {
		n := 6 + rng.Intn(4)
		var arcs []Arc
		id := 1
		for u := 0; u < n; u++ {
			for v := 0; v < n; v++ {
				if u == v {
					continue
				}
				if rng.Float64() < 0.38 {
					w := math.Round((0.2+rng.Float64()*9.8)*100) / 100
					arcs = append(arcs, Arc{ID: id, From: u, To: v, Weight: w})
					id++
				}
			}
		}
		res, err := Solve(KShortestRequest{
			NumVertices:      n,
			Source:           0,
			Sink:             n - 1,
			K:                7,
			Arcs:             arcs,
			Mode:             "both",
			VerifyExhaustive: true,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !res.LoopFreeSimpleVerified || !res.MonotoneCostVerified || !res.SidetrackTelescopingVerified || !res.ExhaustiveOracleVerified {
			t.Fatalf("trial %d certificate failure: %+v", trial, res)
		}
	}
}

func TestUnreachableAndValidationErrors(t *testing.T) {
	res, err := Solve(KShortestRequest{
		NumVertices: 4,
		Source:      0,
		Sink:        3,
		K:           3,
		Arcs:        []Arc{{ID: 1, From: 0, To: 1, Weight: 1.5}, {ID: 2, From: 2, To: 3, Weight: 2.5}},
	})
	if err != nil {
		t.Fatalf("unexpected error on disconnected graph: %v", err)
	}
	if res.Reachable || len(res.SimplePaths) != 0 || len(res.WalkPaths) != 0 {
		t.Fatalf("expected unreachable empty result, got %+v", res)
	}

	if _, err := Solve(KShortestRequest{NumVertices: 3, Source: 0, Sink: 0, K: 2}); err == nil {
		t.Fatalf("expected error when Source == Sink")
	}
	if _, err := Solve(KShortestRequest{
		NumVertices: 3, Source: 0, Sink: 2, K: 2,
		Arcs: []Arc{{ID: 1, From: 0, To: 2, Weight: -1.0}},
	}); err == nil {
		t.Fatalf("expected error on negative arc weight")
	}
}
