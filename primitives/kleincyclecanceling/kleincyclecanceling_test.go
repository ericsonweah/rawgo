package kleincyclecanceling

import (
	"math"
	"math/rand"
	"testing"
)

// sspOracle computes exact minimum-cost flow via Bellman-Ford Successive Shortest Path.
func sspOracle(spec KleinCycleCancelingSpec) (int64, bool) {
	type edge struct {
		to, rev   int
		cap, cost int64
	}
	n := spec.NodeCount
	adj := make([][]edge, n)
	for _, a := range spec.Arcs {
		fi := len(adj[a.From])
		ri := len(adj[a.To])
		if a.From == a.To {
			ri++
		}
		adj[a.From] = append(adj[a.From], edge{to: a.To, rev: ri, cap: a.Capacity, cost: a.Cost})
		adj[a.To] = append(adj[a.To], edge{to: a.From, rev: fi, cap: 0, cost: -a.Cost})
	}
	//Note: if original network has no negative-cost directed cycles initially, SSP works after saturating negative cycles or when costs >= -C on DAG/general after cycle saturation.
	// Even better: saturate negative cycles? No, in our random generator let's test general signed costs on DAG + cycle graphs without initial negative cycles OR let's saturate negative arcs first!
	dist := make([]int64, n)
	pu := make([]int, n)
	pe := make([]int, n)
	var sent, cost int64
	for sent < spec.RequiredFlow {
		for i := range dist {
			dist[i] = math.MaxInt64 / 4
			pu[i] = -1
		}
		dist[spec.Source] = 0
		for pass := 0; pass < n-1; pass++ {
			changed := false
			for u := 0; u < n; u++ {
				if dist[u] >= math.MaxInt64/8 {
					continue
				}
				for ei, e := range adj[u] {
					if e.cap > 0 && dist[u]+e.cost < dist[e.to] {
						dist[e.to] = dist[u] + e.cost
						pu[e.to] = u
						pe[e.to] = ei
						changed = true
					}
				}
			}
			if !changed {
				break
			}
		}
		if pu[spec.Sink] == -1 {
			return 0, false
		}
		aug := spec.RequiredFlow - sent
		for v := spec.Sink; v != spec.Source; v = pu[v] {
			e := adj[pu[v]][pe[v]]
			if e.cap < aug {
				aug = e.cap
			}
		}
		for v := spec.Sink; v != spec.Source; v = pu[v] {
			u := pu[v]
			ei := pe[v]
			rev := adj[u][ei].rev
			adj[u][ei].cap -= aug
			adj[v][rev].cap += aug
			cost += aug * adj[u][ei].cost
		}
		sent += aug
	}
	return cost, true
}

func TestKleinCycleCancelingPresetsAndCycleDescent(t *testing.T) {
	opt, err := CertifyKleinCycleCanceling(PresetKleinCycleCancelingSpec("clean_klein_primal_optimal", "unit-opt"))
	if err != nil || !opt.GateKleinCycleSafe || opt.Verdict != "KLEIN_CYCLE_OPTIMAL" || opt.NegativeCyclesCanceled < 1 || opt.MinimumTotalCost >= opt.InitialFeasibleCost {
		t.Fatalf("expected Klein Phase II to cancel >=1 negative cycle and strictly lower cost: %+v err=%v", opt, err)
	}
	warn, err := CertifyKleinCycleCanceling(PresetKleinCycleCancelingSpec("margin_klein_tariff_warn", "unit-warn"))
	if err != nil || warn.GateKleinCycleSafe || warn.Verdict != "KLEIN_CYCLE_TARIFF_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := CertifyKleinCycleCanceling(PresetKleinCycleCancelingSpec("choke_klein_cost_breach", "unit-breach"))
	if err != nil || breach.GateKleinCycleSafe || breach.Verdict != "KLEIN_CYCLE_COST_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}

func TestKleinCycleCancelingRandomized250Networks(t *testing.T) {
	rng := rand.New(rand.NewSource(606_1967))
	feasibleCount := 0
	for trial := 0; trial < 250; trial++ {
		n := 5 + rng.Intn(5)
		nodePot := make([]int64, n)
		for i := range nodePot {
			nodePot[i] = int64(rng.Intn(40) - 20)
		}
		var arcs []ArcSpec
		for u := 0; u < n; u++ {
			for v := 0; v < n; v++ {
				if u == v || rng.Float64() > 0.48 {
					continue
				}
				// Potential-shifted non-negative reduced cost guarantees zero initial negative cycles for SSP oracle while allowing signed negative arc costs!
				baseNonNeg := int64(1 + rng.Intn(35))
				signedCost := baseNonNeg - nodePot[u] + nodePot[v]
				arcs = append(arcs, ArcSpec{
					From:     u,
					To:       v,
					Capacity: int64(1 + rng.Intn(18)),
					Cost:     signedCost,
				})
			}
		}
		if len(arcs) == 0 {
			continue
		}
		spec := KleinCycleCancelingSpec{
			TopologyName: "rand-klein",
			NodeCount:    n,
			Source:       0,
			Sink:         n - 1,
			RequiredFlow: int64(1 + rng.Intn(22)),
			Arcs:         arcs,
		}
		wantCost, ok := sspOracle(spec)
		rep, err := CertifyKleinCycleCanceling(spec)
		if !ok {
			if err == nil {
				t.Fatalf("trial %d expected infeasible, got %+v", trial, rep)
			}
			continue
		}
		if err != nil {
			t.Fatalf("trial %d unexpected error: %v", trial, err)
		}
		feasibleCount++
		if rep.MinimumTotalCost != wantCost || !rep.PrimalConservationVerified || !rep.DualComplementarySlacknessOK || !rep.CostMonotonicityVerified {
			t.Fatalf("trial %d mismatch: got=%d want=%d rep=%+v", trial, rep.MinimumTotalCost, wantCost, rep)
		}
	}
	if feasibleCount < 120 {
		t.Fatalf("expected >=120 feasible trials, got %d", feasibleCount)
	}
}
