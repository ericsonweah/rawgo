package weintraubcyclecanceling

import (
	"math"
	"math/rand"
	"testing"
)

func sspBellmanFordOracle(n, s, t int, reqFlow int64, arcs []ArcSpec) (int64, bool) {
	type edge struct {
		to, rev   int
		cap, cost int64
	}
	g := make([][]edge, n)
	for _, a := range arcs {
		fi := len(g[a.From])
		ri := len(g[a.To])
		g[a.From] = append(g[a.From], edge{to: a.To, rev: ri, cap: a.Capacity, cost: a.UnitCost})
		g[a.To] = append(g[a.To], edge{to: a.From, rev: fi, cap: 0, cost: -a.UnitCost})
	}
	var flow, totalCost int64
	const inf = math.MaxInt64 / 4
	for flow < reqFlow {
		dist := make([]int64, n)
		pu := make([]int, n)
		pe := make([]int, n)
		for i := range dist {
			dist[i] = inf
			pu[i] = -1
		}
		dist[s] = 0
		for it := 0; it < n-1; it++ {
			changed := false
			for u := 0; u < n; u++ {
				if dist[u] == inf {
					continue
				}
				for ei, e := range g[u] {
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
		if pu[t] == -1 {
			return 0, false
		}
		push := reqFlow - flow
		for v := t; v != s; v = pu[v] {
			u := pu[v]
			if g[u][pe[v]].cap < push {
				push = g[u][pe[v]].cap
			}
		}
		for v := t; v != s; v = pu[v] {
			u := pu[v]
			ei := pe[v]
			rev := g[u][ei].rev
			g[u][ei].cap -= push
			g[v][rev].cap += push
			totalCost += push * g[u][ei].cost
		}
		flow += push
	}
	return totalCost, true
}

func TestPresetsAndDisjointCycleDescent(t *testing.T) {
	opt, err := CertifyWeintraubCycle(PresetWeintraubCycleSpec("clean_weintraub_assignment_optimal", "test-opt"))
	if err != nil {
		t.Fatalf("optimal preset failed: %v", err)
	}
	if !opt.GateWeintraubSafe || opt.Verdict != VerdictWeintraubOptimal || opt.PrimitiveOrdinal != 614 {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}
	if opt.MinimumTotalCostUSD >= opt.InitialFeasibleCostUSD || opt.NegativeCyclesCanceled == 0 || !opt.PrimalConservationVerified || !opt.DualComplementarySlacknessOK {
		t.Fatalf("expected strict cycle-canceling descent & dual slackness, got %+v", opt)
	}

	warnRep, err := CertifyWeintraubCycle(PresetWeintraubCycleSpec("margin_weintraub_tariff_warn", "test-warn"))
	if err != nil || warnRep.Verdict != VerdictWeintraubTariffWarn || warnRep.GateWeintraubSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	breach, err := CertifyWeintraubCycle(PresetWeintraubCycleSpec("choke_weintraub_cost_breach", "test-breach"))
	if err != nil || breach.Verdict != VerdictWeintraubCostBreach || breach.GateWeintraubSafe {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}

func TestRandomSignedCostNetworksMatchSSPOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(6141974))
	feasibleTrials := 0

	for trial := 0; trial < 280; trial++ {
		n := 5 + rng.Intn(6)
		var arcs []ArcSpec
		// Build a DAG so initial networks have no pre-existing negative-cost free cycles, with signed arc costs!
		for u := 0; u < n; u++ {
			for v := u + 1; v < n; v++ {
				if rng.Float64() < 0.65 {
					arcs = append(arcs, ArcSpec{
						From:     u,
						To:       v,
						Capacity: int64(1 + rng.Intn(12)),
						UnitCost: int64(-8 + rng.Intn(28)),
					})
				}
			}
		}
		reqFlow := int64(1 + rng.Intn(10))
		wantCost, ok := sspBellmanFordOracle(n, 0, n-1, reqFlow, arcs)
		if !ok {
			continue
		}
		feasibleTrials++

		rep, err := CertifyWeintraubCycle(WeintraubCycleSpec{
			TopologyName: "rand-dag",
			NodeCount:    n,
			Source:       0,
			Sink:         n - 1,
			RequiredFlow: reqFlow,
			Arcs:         arcs,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyWeintraubCycle failed: %v", trial, err)
		}
		if rep.MinimumTotalCostUSD != wantCost || !rep.PrimalConservationVerified || !rep.DualComplementarySlacknessOK || !rep.CostMonotonicityVerified {
			t.Fatalf("trial %d mismatch: got=%d want=%d rep=%+v", trial, rep.MinimumTotalCostUSD, wantCost, rep)
		}
	}
	if feasibleTrials < 200 {
		t.Fatalf("expected >= 200 feasible trials, got %d", feasibleTrials)
	}
}
