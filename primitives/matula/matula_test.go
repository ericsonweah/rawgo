package matula_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/matula"
)

func TestRandomCapacitatedGraphs30SandwichAndApproxBound(t *testing.T) {
	rng := rand.New(rand.NewSource(5182026))
	for trial := 0; trial < 30; trial++ {
		vCount := 6 + rng.Intn(8) // 6..13 vertices
		var edges []matula.MatulaEdge
		// Ensure connectivity via a random spanning cycle + extra chords
		perm := rng.Perm(vCount)
		for i := 0; i < vCount; i++ {
			u := fmt.Sprintf("n%02d", perm[i])
			v := fmt.Sprintf("n%02d", perm[(i+1)%vCount])
			edges = append(edges, matula.MatulaEdge{
				NodeU:        u,
				NodeV:        v,
				CapacityGbps: 1 + rng.Intn(40),
			})
		}
		extra := vCount + rng.Intn(vCount*2)
		for e := 0; e < extra; e++ {
			a := rng.Intn(vCount)
			b := rng.Intn(vCount)
			if a == b {
				continue
			}
			edges = append(edges, matula.MatulaEdge{
				NodeU:        fmt.Sprintf("n%02d", a),
				NodeV:        fmt.Sprintf("n%02d", b),
				CapacityGbps: 1 + rng.Intn(50),
			})
		}

		eps := 0.20 + 0.15*float64(trial%4)
		rep, err := matula.CertifyMatula(matula.MatulaSpec{
			TopologyName:            fmt.Sprintf("rand-mesh-%02d", trial),
			Preset:                  "custom",
			Epsilon:                 eps,
			MinResilienceTargetGbps: 1,
			Edges:                   edges,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyMatula failed: %v", trial, err)
		}
		if !rep.TwoPlusEpsilonBoundVerifiedOK || !rep.LowerUpperSandwichVerifiedOK || !rep.CutPartitionCapacityVerifiedOK {
			t.Fatalf("trial %d invariant failure: lb=%d ek=%d ub=%d ratio=%.4f (2+eps=%.2f) cutOK=%v",
				trial, rep.MatulaLowerBoundGbps, rep.EdmondsKarpExactMinCutGbps, rep.MatulaUpperCutGbps,
				rep.ObservedApproxRatio, rep.TheoreticalFactorBound, rep.CutPartitionCapacityVerifiedOK)
		}
	}
}

func TestCanonicalPresets(t *testing.T) {
	opt, err := matula.CertifyMatula(matula.PresetMatulaSpec("certified_matula_resilient", "mesh-518"))
	if err != nil || !opt.GateMatulaSafe || opt.Verdict != matula.VerdictCertifiedMatulaResilient || opt.PrimitiveOrdinal != 518 {
		t.Fatalf("unexpected resilient preset: %+v err=%v", opt, err)
	}
	warn, err := matula.CertifyMatula(matula.PresetMatulaSpec("elevated_matula_margin_warn", "warn-518"))
	if err != nil || !warn.GateMatulaSafe || warn.Verdict != matula.VerdictWarnMatulaMargin {
		t.Fatalf("unexpected margin-warn preset: %+v err=%v", warn, err)
	}
	crit, err := matula.CertifyMatula(matula.PresetMatulaSpec("degraded_matula_partition_risk", "crit-518"))
	if err != nil || crit.GateMatulaSafe || crit.Verdict != matula.VerdictCriticalMatulaPartition {
		t.Fatalf("unexpected partition-risk preset: %+v err=%v", crit, err)
	}
}
