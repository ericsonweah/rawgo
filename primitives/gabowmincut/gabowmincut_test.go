package gabowmincut

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestGabowMinCutCrossCheckedAgainstEdmondsKarpAcross30RandomTopologies(t *testing.T) {
	rng := rand.New(rand.NewSource(19910522))

	for trial := 0; trial < 30; trial++ {
		vCount := 4 + (trial % 6) // 4..9 vertices
		var links []LinkSpec
		// Seed a random spanning backbone + random chords (including parallel multiedges)
		for i := 1; i < vCount; i++ {
			p := rng.Intn(i)
			capVal := (1 + rng.Intn(5)) * 5
			links = append(links, LinkSpec{
				NodeU:        fmt.Sprintf("n%02d", p),
				NodeV:        fmt.Sprintf("n%02d", i),
				CapacityGbps: capVal,
			})
		}
		extra := 3 + rng.Intn(8)
		for e := 0; e < extra; e++ {
			u := rng.Intn(vCount)
			v := rng.Intn(vCount)
			if u == v {
				v = (u + 1) % vCount
			}
			capVal := (1 + rng.Intn(4)) * 5
			links = append(links, LinkSpec{
				NodeU:        fmt.Sprintf("n%02d", u),
				NodeV:        fmt.Sprintf("n%02d", v),
				CapacityGbps: capVal,
			})
		}

		rep, err := CertifyGabowMinCut(GabowMinCutSpec{
			TopologyName:            fmt.Sprintf("rand-mesh-%02d", trial),
			Preset:                  "random_fuzz",
			Links:                   links,
			MinResilienceTargetGbps: 15,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyGabowMinCut failed: %v", trial, err)
		}
		if !rep.CompleteKIntersectionProvenOK || !rep.CutDualityEqualityVerifiedOK || !rep.EdmondsKarpCrossCheckExactOK {
			t.Fatalf("trial %d duality/invariant mismatch: gabow=%d ek=%d k=%d q=%d rep=%+v",
				trial, rep.GabowExactMinCutGbps, rep.EdmondsKarpExactMinCutGbps, rep.CompleteIntersectionsPackedK, rep.CapacityQuantumGbps, rep)
		}
	}
}

func TestGabowMinCutPresetsAndDeterminism(t *testing.T) {
	passSpec := PresetGabowMinCutSpec("hypercube_redundant_backbone", "core-q3")
	passRep, err := CertifyGabowMinCut(passSpec)
	if err != nil {
		t.Fatalf("CertifyGabowMinCut(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 522 || passRep.Verdict != "PASS" || !passRep.GateGabowMinCutSafe || passRep.GabowExactMinCutGbps != 80 {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	passRep2, _ := CertifyGabowMinCut(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := CertifyGabowMinCut(PresetGabowMinCutSpec("warn_tight_arborescence_margin", "prism-warn"))
	if err != nil {
		t.Fatalf("CertifyGabowMinCut(warn): %v", err)
	}
	if warnRep.Verdict != "WARN_GABOW_ARBOR_MARGIN" || !warnRep.GateGabowMinCutSafe || warnRep.GabowExactMinCutGbps != 60 {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	chokeRep, err := CertifyGabowMinCut(PresetGabowMinCutSpec("choke_bridge_cut_breach", "bridge-choke"))
	if err != nil {
		t.Fatalf("CertifyGabowMinCut(choke): %v", err)
	}
	if chokeRep.Verdict != "BLOCK_GABOW_CUT_CHOKE" || chokeRep.GateGabowMinCutSafe || chokeRep.GabowExactMinCutGbps != 20 {
		t.Fatalf("unexpected choke report: %+v", chokeRep)
	}
}
