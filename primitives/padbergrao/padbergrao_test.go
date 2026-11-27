package padbergrao

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestPadbergRaoCrossCheckedAgainstExhaustive2PowVOracleAcross30RandomTopologies(t *testing.T) {
	rng := rand.New(rand.NewSource(19820526))

	for trial := 0; trial < 30; trial++ {
		vCount := 4 + (trial % 7) // 4..10 vertices
		var links []LinkSpec
		for i := 1; i < vCount; i++ {
			p := rng.Intn(i)
			links = append(links, LinkSpec{
				NodeU:        fmt.Sprintf("v%02d", p),
				NodeV:        fmt.Sprintf("v%02d", i),
				CapacityGbps: 5 * (1 + rng.Intn(8)),
			})
		}
		extra := 3 + rng.Intn(9)
		for e := 0; e < extra; e++ {
			u := rng.Intn(vCount)
			v := rng.Intn(vCount)
			if u == v {
				v = (u + 1) % vCount
			}
			links = append(links, LinkSpec{
				NodeU:        fmt.Sprintf("v%02d", u),
				NodeV:        fmt.Sprintf("v%02d", v),
				CapacityGbps: 5 * (1 + rng.Intn(6)),
			})
		}

		// Pick random even subset T of size 2, 4, or 6 (<= vCount)
		perm := rng.Perm(vCount)
		tSize := 2
		if vCount >= 6 && trial%2 == 1 {
			tSize = 4
		}
		if vCount >= 8 && trial%3 == 0 {
			tSize = 6
		}
		var terms []string
		for i := 0; i < tSize; i++ {
			terms = append(terms, fmt.Sprintf("v%02d", perm[i]))
		}

		rep, err := CertifyPadbergRao(PadbergRaoSpec{
			TopologyName:        fmt.Sprintf("rand-oddcut-%02d", trial),
			Preset:              "random_fuzz",
			Links:               links,
			OddTerminals:        terms,
			MinOddCutTargetGbps: 20,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyPadbergRao failed: %v", trial, err)
		}
		if !rep.GomoryHuTreeCutsExactOK || !rep.OddCutParityAndCapacityOK || !rep.ExhaustiveOracleExactOK {
			t.Fatalf("trial %d Padberg-Rao theorem invariant failed: %+v", trial, rep)
		}
	}
}

func TestPadbergRaoPresetsAndLeafVsVoterDistinction(t *testing.T) {
	passSpec := PresetPadbergRaoSpec("resilient_quorum_odd_cut", "quorum-pass")
	passRep, err := CertifyPadbergRao(passSpec)
	if err != nil {
		t.Fatalf("CertifyPadbergRao(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 526 || passRep.Verdict != "PASS" || !passRep.GatePadbergRaoSafe {
		t.Fatalf("unexpected pass report: %+v", passRep)
	}
	// Crucial property: non-voter leaf has 15 Gbps cut, whereas T-odd voter cut is 85 Gbps!
	if passRep.GlobalAnyMinCutGbps >= passRep.PadbergRaoOddMinCutGbps {
		t.Fatalf("expected GlobalAnyMinCutGbps (%d) < PadbergRaoOddMinCutGbps (%d)",
			passRep.GlobalAnyMinCutGbps, passRep.PadbergRaoOddMinCutGbps)
	}
	passRep2, _ := CertifyPadbergRao(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := CertifyPadbergRao(PresetPadbergRaoSpec("warn_quorum_odd_margin", "quorum-warn"))
	if err != nil || warnRep.Verdict != "WARN_PADBERGRAO_ODD_MARGIN" || !warnRep.GatePadbergRaoSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	chokeRep, err := CertifyPadbergRao(PresetPadbergRaoSpec("choke_odd_voter_isolation", "quorum-choke"))
	if err != nil || chokeRep.Verdict != "BLOCK_PADBERGRAO_ODD_CUT_BREACH" || chokeRep.GatePadbergRaoSafe || chokeRep.PadbergRaoOddMinCutGbps != 20 {
		t.Fatalf("unexpected choke report: %+v err=%v", chokeRep, err)
	}
}
