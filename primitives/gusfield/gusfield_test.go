package gusfield

import (
	"fmt"
	"testing"
)

func TestGusfieldRandomMultigraphsAllPairsFlowAndCutEquivalence(t *testing.T) {
	var state uint64 = 0x9e3779b97f4a7c15
	nextRand := func(limit int) int {
		state += 0x9e3779b97f4a7c15
		z := state
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		z ^= z >> 31
		return int(z % uint64(limit))
	}

	for g := 0; g < 30; g++ {
		n := 6 + nextRand(8) // n = 6..13 (up to 78 pairs per graph!)
		nodes := make([]string, n)
		for i := 0; i < n; i++ {
			nodes[i] = fmt.Sprintf("n-%d", i)
		}
		var edges []GusfieldEdge
		for i := 0; i < n; i++ {
			edges = append(edges, GusfieldEdge{
				From:     nodes[i],
				To:       nodes[(i+1)%n],
				Capacity: 1 + nextRand(10),
				HopMS:    4,
			})
		}
		for extra := 0; extra < n*2; extra++ {
			u := nextRand(n)
			v := nextRand(n)
			if u != v {
				edges = append(edges, GusfieldEdge{
					From:     nodes[u],
					To:       nodes[v],
					Capacity: 1 + nextRand(15),
					HopMS:    3,
				})
			}
		}

		rep, err := CertifyGusfield(GusfieldSpec{
			TopologyName:    fmt.Sprintf("gusfield-rand-%02d", g),
			Preset:          "custom",
			TargetPairFloor: 1,
			Nodes:           nodes,
			Edges:           edges,
		})
		if err != nil {
			t.Fatalf("graph %d error: %v", g, err)
		}
		if !rep.ExactNMinusOneCallsOK || !rep.AllPairsFlowEquivalentOK || !rep.AllTreeEdgesCutEquivalentOK {
			t.Fatalf("graph %d failed Gusfield Gomory-Hu cut-tree invariants: %+v", g, rep)
		}
	}
}

func TestCertifyGusfieldPresets(t *testing.T) {
	okRep, err := CertifyGusfield(PresetGusfieldSpec("certified_gusfield_allpairs_resilient", "gf-mesh-01"))
	if err != nil || okRep.Verdict != "CERTIFIED_GUSFIELD_CUTTREE_ALLPAIRS" || !okRep.GateGusfieldSafe || okRep.PrimitiveOrdinal != 506 {
		t.Fatalf("unexpected resilient report: %+v err=%v", okRep, err)
	}

	warnRep, err := CertifyGusfield(PresetGusfieldSpec("elevated_gusfield_pair_warn", "gf-mesh-warn"))
	if err != nil || warnRep.Verdict != "WARN_GUSFIELD_PAIR_MARGIN" || !warnRep.GateGusfieldSafe || warnRep.GlobalMinPairwiseCut != 11 {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	critRep, err := CertifyGusfield(PresetGusfieldSpec("degraded_gusfield_pair_choke", "gf-mesh-crit"))
	if err != nil || critRep.Verdict != "CRITICAL_GUSFIELD_PAIR_BOTTLENECK" || critRep.GateGusfieldSafe || critRep.GlobalMinPairwiseCut != 3 {
		t.Fatalf("unexpected critical report: %+v err=%v", critRep, err)
	}
}
