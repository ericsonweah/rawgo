package koopman

import "testing"

func TestForecastTelemetryKoopmanSpectrum(t *testing.T) {
	stableRep, err := ForecastTelemetryKoopmanSpectrum(KoopmanSpectralSpec{
		ObservableWindow: "stable-attractor",
		Preset:           "damped_attractor_stable_spectrum",
	})
	if err != nil {
		t.Fatalf("damped_attractor_stable_spectrum failed: %v", err)
	}
	if stableRep.Verdict != "SPECTRAL_ATTRACTOR_STABLE" || stableRep.InstabilityDetected || !stableRep.TraceConservationVerified || stableRep.DynamicSpectralRadius >= 1.0 {
		t.Fatalf("expected SPECTRAL_ATTRACTOR_STABLE with radius < 1.0, got %+v", stableRep)
	}

	runawayRep, err := ForecastTelemetryKoopmanSpectrum(KoopmanSpectralSpec{
		ObservableWindow: "hopf-queue-runaway",
		Preset:           "supercritical_hopf_queue_runaway",
		ForecastSteps:    16,
	})
	if err != nil {
		t.Fatalf("supercritical_hopf_queue_runaway failed: %v", err)
	}
	if runawayRep.Verdict != "INSTABILITY_EIGENMODE_FORECAST" || !runawayRep.InstabilityDetected || !runawayRep.TraceConservationVerified || runawayRep.DynamicSpectralRadius <= 1.04 {
		t.Fatalf("expected INSTABILITY_EIGENMODE_FORECAST with radius > 1.04, got %+v", runawayRep)
	}

	flutterRep, err := ForecastTelemetryKoopmanSpectrum(KoopmanSpectralSpec{
		ObservableWindow: "autoscaler-cache-flutter",
		Preset:           "undamped_oscillatory_flutter_mode",
	})
	if err != nil {
		t.Fatalf("undamped_oscillatory_flutter_mode failed: %v", err)
	}
	if flutterRep.Verdict != "OSCILLATORY_FLUTTER_DETECTED" || !flutterRep.InstabilityDetected || flutterRep.DominantFrequencyHz <= 0.04 {
		t.Fatalf("expected OSCILLATORY_FLUTTER_DETECTED, got %+v", flutterRep)
	}
}
