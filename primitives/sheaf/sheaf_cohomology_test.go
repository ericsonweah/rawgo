package sheaf_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/sheaf"
)

func TestCellularSheafCohomologyDetector(t *testing.T) {
	okRep, err := sheaf.VerifyNetworkSheafCohomology(sheaf.SheafTopologySpec{
		MeshName: "prod-anycast-sheaf",
		Preset:   "global_section_harmonic_consensus",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_GLOBAL_SECTION_CONSISTENT" || !okRep.GatePassed || !okRep.ZeroCoboundaryVerified || okRep.DimensionH0GlobalSections < 1 {
		t.Fatalf("expected CERTIFIED_GLOBAL_SECTION_CONSISTENT, got %+v", okRep)
	}

	mtuRep, err := sheaf.VerifyNetworkSheafCohomology(sheaf.SheafTopologySpec{
		MeshName: "mtu-mismatch-drill",
		Preset:   "mtu_blackhole_edge_stalk_disagreement",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mtuRep.Verdict != "BLOCKED_COBOUNDARY_STALK_MISMATCH" || mtuRep.GatePassed || mtuRep.ZeroCoboundaryVerified {
		t.Fatalf("expected BLOCKED_COBOUNDARY_STALK_MISMATCH, got %+v", mtuRep)
	}

	h1Rep, err := sheaf.VerifyNetworkSheafCohomology(sheaf.SheafTopologySpec{
		MeshName: "mobius-bgp-drill",
		Preset:   "mobius_bgp_policy_h1_holonomy_frustration",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if h1Rep.Verdict != "BLOCKED_NON_ZERO_H1_SHEAF_COHOMOLOGY" || h1Rep.GatePassed || h1Rep.GlobalSectionExists || h1Rep.SmallestLaplacianLambda0 <= 0 {
		t.Fatalf("expected BLOCKED_NON_ZERO_H1_SHEAF_COHOMOLOGY, got %+v", h1Rep)
	}
}
