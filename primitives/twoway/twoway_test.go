package twoway_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/twoway"
)

func TestCrochemorePerrinTwoWayCriticalFactorizationAndPresets(t *testing.T) {
	// Classic periodic pattern "GCAGAGAG" from Crochemore-Perrin 1991 paper
	matches, ell, period, _, comps, err := twoway.SearchAll([]byte("GCATCGCAGAGAGTATACAGTACG"), []byte("GCAGAGAG"))
	if err != nil {
		t.Fatalf("SearchAll: %v", err)
	}
	if len(matches) != 1 || matches[0] != 5 || ell < 0 || period < 1 || comps > 40 {
		t.Fatalf("unexpected Crochemore-Perrin match result: matches=%v ell=%d period=%d comps=%d", matches, ell, period, comps)
	}

	clean, err := twoway.ScanTwoWay(twoway.PresetTwoWaySpec("certified_twoway_critical_factorization_clean", "test-tw-clean"))
	if err != nil {
		t.Fatalf("ScanTwoWay(clean): %v", err)
	}
	if !clean.GateTwoWaySafe || clean.Verdict != "CERTIFIED_TWOWAY_CRITICAL_FACTOR_CLEAN" || !clean.CriticalSplitBoundOK || !clean.TwoNComparisonBoundOK || !clean.NaiveOracleExactOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := twoway.ScanTwoWay(twoway.PresetTwoWaySpec("periodic_telemetry_burst_near_cap_warn", "test-tw-warn"))
	if err != nil {
		t.Fatalf("ScanTwoWay(warn): %v", err)
	}
	if !warnRep.GateTwoWaySafe || warnRep.Verdict != "WARN_TWOWAY_PERIODIC_BURST_NEAR_CAP" || warnRep.WarnFactorsFound == 0 {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breach, err := twoway.ScanTwoWay(twoway.PresetTwoWaySpec("critical_reflection_cascade_breach", "test-tw-breach"))
	if err != nil {
		t.Fatalf("ScanTwoWay(breach): %v", err)
	}
	if breach.GateTwoWaySafe || breach.Verdict != "BREACH_TWOWAY_CRITICAL_CASCADE" || breach.CriticalFactorsFound == 0 {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
