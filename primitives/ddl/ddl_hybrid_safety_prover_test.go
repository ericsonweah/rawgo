package ddl

import "testing"

func TestVerifyHybridThermalPowerSafety(t *testing.T) {
	safeRep, err := VerifyHybridThermalPowerSafety(HybridThermalSafetySpec{
		SystemName: "dvfs-safe-node",
		Preset:     "certified_dvfs_thermal_envelope",
	})
	if err != nil {
		t.Fatalf("certified_dvfs_thermal_envelope failed: %v", err)
	}
	if safeRep.Verdict != "CERTIFIED_HYBRID_INVARIANT_SAFE" || !safeRep.GateAllowed || !safeRep.InterSampleEnvelopeValid || safeRep.ThermalMarginC <= 5.0 {
		t.Fatalf("expected CERTIFIED_HYBRID_INVARIANT_SAFE with positive margin, got %+v", safeRep)
	}

	overRep, err := VerifyHybridThermalPowerSafety(HybridThermalSafetySpec{
		SystemName: "sluggish-poll-node",
		Preset:     "delayed_polling_thermal_overshoot",
	})
	if err != nil {
		t.Fatalf("delayed_polling_thermal_overshoot failed: %v", err)
	}
	if overRep.Verdict != "UNSAFE_CONTINUOUS_THERMAL_BREACH" || overRep.GateAllowed || overRep.InterSampleEnvelopeValid || overRep.WorstCasePeakTempC <= overRep.CriticalTempC {
		t.Fatalf("expected UNSAFE_CONTINUOUS_THERMAL_BREACH, got %+v", overRep)
	}

	inrushRep, err := VerifyHybridThermalPowerSafety(HybridThermalSafetySpec{
		SystemName: "inrush-cascade-node",
		Preset:     "rack_breaker_inrush_cascade",
	})
	if err != nil {
		t.Fatalf("rack_breaker_inrush_cascade failed: %v", err)
	}
	if inrushRep.Verdict != "UNSAFE_DISCRETE_GUARD_VIOLATION" || inrushRep.DiscreteCtrlValid || inrushRep.GateAllowed {
		t.Fatalf("expected UNSAFE_DISCRETE_GUARD_VIOLATION, got %+v", inrushRep)
	}
}
