package nagamochiibaraki_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/nagamochiibaraki"
)

func TestNagamochiIbarakiRandom30GraphsAndMALemma(t *testing.T) {
	rng := rand.New(rand.NewSource(73514))
	for trial := 0; trial < 30; trial++ {
		n := 5 + rng.Intn(7)
		var edges []nagamochiibaraki.EdgeSpec
		// Ensure connected base cycle + random chords
		for i := 0; i < n; i++ {
			edges = append(edges, nagamochiibaraki.EdgeSpec{
				NodeU:        fmt.Sprintf("n%02d", i),
				NodeV:        fmt.Sprintf("n%02d", (i+1)%n),
				CapacityGbps: 1 + rng.Intn(15),
			})
		}
		extra := 3 + rng.Intn(n*2)
		for e := 0; e < extra; e++ {
			u := rng.Intn(n)
			v := rng.Intn(n)
			if u == v {
				continue
			}
			edges = append(edges, nagamochiibaraki.EdgeSpec{
				NodeU:        fmt.Sprintf("n%02d", u),
				NodeV:        fmt.Sprintf("n%02d", v),
				CapacityGbps: 1 + rng.Intn(20),
			})
		}

		rep, err := nagamochiibaraki.CertifyNagamochiIbaraki(nagamochiibaraki.NagamochiIbarakiSpec{
			TopologyName:      fmt.Sprintf("rand-ni-%d", trial),
			Preset:            "custom",
			Edges:             edges,
			MinResilienceGbps: 4,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyNagamochiIbaraki: %v", trial, err)
		}
		if !rep.AllPhasesMALemmaVerifiedOK || !rep.GlobalMinCutOracleExactOK || !rep.SparseCertificatePreservesCut {
			t.Fatalf("trial %d failed Nagamochi-Ibaraki mathematical invariants: %+v", trial, rep)
		}
		if rep.GlobalMinCutGbps > rep.MinVertexDegreeGbps {
			t.Fatalf("trial %d global min cut %d > min degree %d", trial, rep.GlobalMinCutGbps, rep.MinVertexDegreeGbps)
		}
	}
}

func TestNagamochiIbarakiPresetsAndDeterminism(t *testing.T) {
	cases := []struct {
		preset      string
		wantVerdict string
		wantSafe    bool
	}{
		{"certified_nagamochi_resilient", "CERTIFIED_NAGAMOCHIIBARAKI_GLOBAL_MINCUT", true},
		{"elevated_nagamochi_margin_warn", "WARN_NAGAMOCHIIBARAKI_CUT_MARGIN", false},
		{"degraded_nagamochi_partition_risk", "CRITICAL_NAGAMOCHIIBARAKI_PARTITION_RISK", false},
	}
	for _, tc := range cases {
		spec := nagamochiibaraki.PresetNagamochiIbarakiSpec(tc.preset, "topo-"+tc.preset)
		r1, err := nagamochiibaraki.CertifyNagamochiIbaraki(spec)
		if err != nil {
			t.Fatalf("CertifyNagamochiIbaraki(%s): %v", tc.preset, err)
		}
		r2, err := nagamochiibaraki.CertifyNagamochiIbaraki(spec)
		if err != nil {
			t.Fatalf("CertifyNagamochiIbaraki(%s) replay: %v", tc.preset, err)
		}
		if r1.Verdict != tc.wantVerdict || r1.GateNagamochiIbarakiSafe != tc.wantSafe {
			t.Fatalf("%s: got verdict=%s safe=%v, want %s/%v", tc.preset, r1.Verdict, r1.GateNagamochiIbarakiSafe, tc.wantVerdict, tc.wantSafe)
		}
		if !r1.AllPhasesMALemmaVerifiedOK || !r1.GlobalMinCutOracleExactOK || !r1.SparseCertificatePreservesCut {
			t.Fatalf("%s: expected all Nagamochi-Ibaraki proof flags true: %+v", tc.preset, r1)
		}
		if r1.ProofDigestSHA256 != r2.ProofDigestSHA256 || r1.PrimitiveOrdinal != 514 {
			t.Fatalf("%s: non-deterministic digest or wrong ordinal: %+v", tc.preset, r1)
		}
	}
}
