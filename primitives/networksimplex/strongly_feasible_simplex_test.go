package networksimplex

import (
	"errors"
	"math/rand"
	"testing"
)

func buildDegenerateAssignmentProblem(side int, seed int64) NetworkSimplexProblem {
	rng := rand.New(rand.NewSource(seed))
	n := 2 * side
	supply := make([]int64, n)
	for i := 0; i < side; i++ {
		supply[i] = 1
		supply[side+i] = -1
	}
	arcs := make([]NetworkSimplexArc, 0, side*side)
	for i := 0; i < side; i++ {
		for j := 0; j < side; j++ {
			arcs = append(arcs, NetworkSimplexArc{
				Tail:       i,
				Head:       side + j,
				LowerBound: 0,
				Capacity:   1,
				UnitCost:   int64(rng.Intn(40) - 10),
			})
		}
	}
	return NetworkSimplexProblem{
		NumNodes: n,
		Supply:   supply,
		Arcs:     arcs,
	}
}

func buildLargeTransshipmentProblem(echelonSize int, seed int64) NetworkSimplexProblem {
	rng := rand.New(rand.NewSource(seed))
	// 4 echelons: plants -> regional hubs -> metro depots -> retail stores
	n := 4 * echelonSize
	supply := make([]int64, n)
	var arcs []NetworkSimplexArc

	// Generate a guaranteed-feasible baseline flow across echelons + lateral transshipment + parallel multigraph arcs.
	for e := 0; e < 3; e++ {
		baseU := e * echelonSize
		baseV := (e + 1) * echelonSize
		for i := 0; i < echelonSize; i++ {
			u := baseU + i
			for deg := 0; deg < 4; deg++ {
				v := baseV + ((i*3 + deg*7) % echelonSize)
				lo := int64(rng.Intn(3))
				f := lo + int64(1+rng.Intn(10))
				capU := f + int64(5+rng.Intn(15))
				cost := int64(rng.Intn(50) - 8)
				arcs = append(arcs, NetworkSimplexArc{
					Tail:       u,
					Head:       v,
					LowerBound: lo,
					Capacity:   capU,
					UnitCost:   cost,
				})
				supply[u] += f
				supply[v] -= f
			}
		}
	}
	// Lateral arcs within middle echelons + parallel express arcs.
	for i := 0; i < echelonSize; i++ {
		u := echelonSize + i
		v := echelonSize + ((i + 1) % echelonSize)
		arcs = append(arcs,
			NetworkSimplexArc{Tail: u, Head: v, LowerBound: 0, Capacity: 25, UnitCost: 2},
			NetworkSimplexArc{Tail: u, Head: v, LowerBound: 0, Capacity: 15, UnitCost: 7}, // parallel higher-cost overflow arc
		)
	}
	return NetworkSimplexProblem{
		NumNodes: n,
		Supply:   supply,
		Arcs:     arcs,
	}
}

func TestStronglyFeasibleSimplexMultigraphParallelArcsAndParity(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	// Directed multigraph with parallel tiered-tariff arcs, lower bounds, signed costs, and self-loops.
	prob := NetworkSimplexProblem{
		NumNodes: 6,
		Supply:   []int64{30, 20, 0, 0, -25, -25},
		Arcs: []NetworkSimplexArc{
			{Tail: 0, Head: 2, LowerBound: 5, Capacity: 15, UnitCost: 2, Label: "tier1-cheap"},
			{Tail: 0, Head: 2, LowerBound: 0, Capacity: 25, UnitCost: 8, Label: "tier2-spot"},
			{Tail: 0, Head: 3, LowerBound: 0, Capacity: 25, UnitCost: 5},
			{Tail: 1, Head: 2, LowerBound: 0, Capacity: 20, UnitCost: 4},
			{Tail: 1, Head: 3, LowerBound: 3, Capacity: 25, UnitCost: 3},
			{Tail: 2, Head: 3, LowerBound: 0, Capacity: 15, UnitCost: -3, Label: "rebate-corridor"},
			{Tail: 2, Head: 4, LowerBound: 4, Capacity: 30, UnitCost: 6},
			{Tail: 3, Head: 4, LowerBound: 0, Capacity: 25, UnitCost: 3},
			{Tail: 3, Head: 5, LowerBound: 5, Capacity: 35, UnitCost: 4},
			{Tail: 2, Head: 5, LowerBound: 0, Capacity: InfiniteCapacity, UnitCost: 12, Label: "uncapacitated-backup"},
			{Tail: 2, Head: 2, LowerBound: 1, Capacity: 6, UnitCost: -2, Label: "negative-self-loop"},
			{Tail: 3, Head: 3, LowerBound: 2, Capacity: 9, UnitCost: 5, Label: "positive-self-loop"},
		},
		BlockSize: 4,
	}

	res, err := SolveNetworkSimplex(prob)
	if err != nil {
		t.Fatalf("SolveNetworkSimplex failed: %v", err)
	}
	if err := VerifyComplementarySlackness(res); err != nil {
		t.Fatalf("VerifyComplementarySlackness failed: %v", err)
	}
	// Verify negative finite self-loop saturated at Capacity=6 and positive self-loop stayed at LowerBound=2.
	if res.Flows[10] != 6 || res.Flows[11] != 2 {
		t.Fatalf("unexpected self-loop flows: got (%d, %d), want (6, 2)", res.Flows[10], res.Flows[11])
	}

	// Cross-verify against v0.1.0 Solve on GlobalSupplyChain benchmark across multiple BlockSizes.
	legacyReq := BuildGlobalSupplyChainCirculationBenchmark()
	legacyRes, err := Solve(legacyReq)
	if err != nil {
		t.Fatalf("legacy Solve failed: %v", err)
	}

	v2Arcs := make([]NetworkSimplexArc, len(legacyReq.Arcs))
	for i, a := range legacyReq.Arcs {
		v2Arcs[i] = NetworkSimplexArc{
			Tail:       a.From,
			Head:       a.To,
			LowerBound: a.Lower,
			Capacity:   a.Upper,
			UnitCost:   a.Cost,
			Label:      a.Label,
		}
	}
	for _, bs := range []int{1, 3, 8, 64, 0} {
		r2, err := SolveNetworkSimplex(NetworkSimplexProblem{
			NumNodes:  legacyReq.NumVertices,
			Supply:    legacyReq.Supplies,
			Arcs:      v2Arcs,
			BlockSize: bs,
		})
		if err != nil {
			t.Fatalf("SolveNetworkSimplex(BlockSize=%d) failed: %v", bs, err)
		}
		if r2.OptimalCost != legacyRes.PrimalMinCost {
			t.Fatalf("BlockSize=%d OptimalCost=%d, want %d", bs, r2.OptimalCost, legacyRes.PrimalMinCost)
		}
		if err := VerifyComplementarySlackness(r2); err != nil {
			t.Fatalf("BlockSize=%d VerifyComplementarySlackness failed: %v", bs, err)
		}
	}
}

func TestDegenerateAssignmentAntiCyclingAndTransshipment(t *testing.T) {
	// 35x35 bipartite assignment (70 nodes, 1,225 arcs) exhibits heavy primal degeneracy (>50% degenerate pivots).
	assignProb := buildDegenerateAssignmentProblem(35, 20261116)
	var refCost int64
	for idx, bs := range []int{1, 16, 64, 0} {
		assignProb.BlockSize = bs
		res, err := SolveNetworkSimplex(assignProb)
		if err != nil {
			t.Fatalf("assignment BlockSize=%d failed: %v", bs, err)
		}
		if err := VerifyComplementarySlackness(res); err != nil {
			t.Fatalf("assignment BlockSize=%d slackness failed: %v", bs, err)
		}
		if res.DegeneratePivots == 0 {
			t.Fatalf("expected degenerate pivots on unit-supply assignment problem")
		}
		if idx == 0 {
			refCost = res.OptimalCost
		} else if res.OptimalCost != refCost {
			t.Fatalf("assignment BlockSize=%d OptimalCost=%d != refCost=%d", bs, res.OptimalCost, refCost)
		}
	}

	// 200-node multi-echelon transshipment network.
	transProb := buildLargeTransshipmentProblem(50, 998877)
	transRes, err := SolveNetworkSimplex(transProb)
	if err != nil {
		t.Fatalf("transshipment SolveNetworkSimplex failed: %v", err)
	}
	if err := VerifyComplementarySlackness(transRes); err != nil {
		t.Fatalf("transshipment VerifyComplementarySlackness failed: %v", err)
	}
}

func TestUnbalancedInfeasibleUnboundedAndSlacknessTampering(t *testing.T) {
	// 1. ErrUnbalancedSupply
	_, err := SolveNetworkSimplex(NetworkSimplexProblem{
		NumNodes: 3,
		Supply:   []int64{10, 5, -10},
		Arcs: []NetworkSimplexArc{
			{Tail: 0, Head: 2, LowerBound: 0, Capacity: 20, UnitCost: 1},
		},
	})
	if !errors.Is(err, ErrUnbalancedSupply) {
		t.Fatalf("expected ErrUnbalancedSupply, got %v", err)
	}

	// 2. ErrInfeasibleNetwork (cut capacity < supply, even with an unrelated infinite negative cycle elsewhere)
	_, err = SolveNetworkSimplex(NetworkSimplexProblem{
		NumNodes: 5,
		Supply:   []int64{25, -25, 0, 0, 0},
		Arcs: []NetworkSimplexArc{
			{Tail: 0, Head: 1, LowerBound: 0, Capacity: 10, UnitCost: 2},
			{Tail: 2, Head: 3, LowerBound: 0, Capacity: InfiniteCapacity, UnitCost: -5},
			{Tail: 3, Head: 4, LowerBound: 0, Capacity: InfiniteCapacity, UnitCost: -5},
			{Tail: 4, Head: 2, LowerBound: 0, Capacity: InfiniteCapacity, UnitCost: 1},
		},
	})
	if !errors.Is(err, ErrInfeasibleNetwork) {
		t.Fatalf("expected ErrInfeasibleNetwork, got %v", err)
	}

	// 3. ErrNegativeCostCycle on feasible network with uncapacitated negative directed cycle
	_, err = SolveNetworkSimplex(NetworkSimplexProblem{
		NumNodes: 4,
		Supply:   []int64{10, 0, 0, -10},
		Arcs: []NetworkSimplexArc{
			{Tail: 0, Head: 1, LowerBound: 0, Capacity: 20, UnitCost: 3},
			{Tail: 1, Head: 2, LowerBound: 0, Capacity: InfiniteCapacity, UnitCost: -6},
			{Tail: 2, Head: 1, LowerBound: 0, Capacity: InfiniteCapacity, UnitCost: 2}, // cycle 1->2->1 cost = -4/unit
			{Tail: 2, Head: 3, LowerBound: 0, Capacity: 20, UnitCost: 4},
		},
	})
	if !errors.Is(err, ErrNegativeCostCycle) {
		t.Fatalf("expected ErrNegativeCostCycle, got %v", err)
	}

	// 4. VerifyComplementarySlackness rejects perturbed primal flow or perturbed dual potential.
	validProb := buildDegenerateAssignmentProblem(8, 42)
	validRes, err := SolveNetworkSimplex(validProb)
	if err != nil {
		t.Fatalf("SolveNetworkSimplex failed: %v", err)
	}
	validRes.Potentials[0] += 7
	if err := VerifyComplementarySlackness(validRes); !errors.Is(err, ErrComplementarySlacknessViolation) {
		t.Fatalf("expected ErrComplementarySlacknessViolation on perturbed potential, got %v", err)
	}
	validRes.Potentials[0] -= 7
	validRes.Flows[0]++
	if err := VerifyComplementarySlackness(validRes); !errors.Is(err, ErrComplementarySlacknessViolation) {
		t.Fatalf("expected ErrComplementarySlacknessViolation on perturbed flow, got %v", err)
	}
}

func BenchmarkSolveNetworkSimplex_Transshipment200Nodes(b *testing.B) {
	prob := buildLargeTransshipmentProblem(50, 20261116) // 200 nodes, 700 arcs
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := SolveNetworkSimplex(prob)
		if err != nil || res.NumNodes != 200 {
			b.Fatal(err)
		}
	}
}

func BenchmarkSolveNetworkSimplex_DegenerateAssignment80Nodes(b *testing.B) {
	prob := buildDegenerateAssignmentProblem(40, 20261116) // 80 nodes, 1,600 arcs
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := SolveNetworkSimplex(prob)
		if err != nil || res.NumNodes != 80 {
			b.Fatal(err)
		}
	}
}
