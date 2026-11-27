package ukkonenlcp

import "testing"

func TestUkkonenLCPPhiConservationAndPresets(t *testing.T) {
	repOK, err := ScanUkkonenLCP(PresetUkkonenLCPSpec("certified_ukkonenlcp_phi_conservation_clean", "clean-ukl"))
	if err != nil || !repOK.GateUkkonenLCPSafe || repOK.Verdict != "CERTIFIED_UKKONEN_PLCP_CONSERVATION_CLEAN" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.PhiPLCPLinearBoundOK || !repOK.SuffixLinkConservationOK || !repOK.DualAutomatonSAOracleOK || repOK.DistinctViaPLCP != repOK.DistinctViaSuffixLinks {
		t.Fatalf("expected PLCP == SuffixLink conservation, got %+v", repOK)
	}

	repWarn, err := ScanUkkonenLCP(PresetUkkonenLCPSpec("branching_repeat_burst_near_cap_warn", "warn-ukl"))
	if err != nil || !repWarn.GateUkkonenLCPSafe || repWarn.Verdict != "WARN_UKKONEN_PLCP_REPEAT_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBreach, err := ScanUkkonenLCP(PresetUkkonenLCPSpec("supermaximal_cascade_storm_breach", "breach-ukl"))
	if err != nil || repBreach.GateUkkonenLCPSafe || repBreach.Verdict != "BREACH_UKKONEN_PLCP_CASCADE_CAP" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBreach)
	}
}
