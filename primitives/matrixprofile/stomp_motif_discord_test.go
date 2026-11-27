package matrixprofile

import "testing"

func TestAnalyzeLatencyWaveformMatrixProfile(t *testing.T) {
	nomRep, err := AnalyzeLatencyWaveformMatrixProfile(MatrixProfileAnomalySpec{
		StreamLabel:   "nominal-carrier",
		Preset:        "nominal_diurnal_heartbeat_wave",
		WindowLengthM: 20,
	})
	if err != nil {
		t.Fatalf("nominal_diurnal_heartbeat_wave failed: %v", err)
	}
	if nomRep.Verdict != "WAVEFORM_MOTIF_REGULAR_NOMINAL" || nomRep.DiscordDetected || !nomRep.ProfileExactVerified {
		t.Fatalf("expected verified WAVEFORM_MOTIF_REGULAR_NOMINAL, got %+v", nomRep)
	}

	gcRep, err := AnalyzeLatencyWaveformMatrixProfile(MatrixProfileAnomalySpec{
		StreamLabel:   "gc-sawtooth-masked",
		Preset:        "amplitude_masked_gc_stall_discord",
		WindowLengthM: 20,
	})
	if err != nil {
		t.Fatalf("amplitude_masked_gc_stall_discord failed: %v", err)
	}
	if gcRep.Verdict != "ANOMALY_SUBSEQUENCE_DISCORD_DETECTED" || !gcRep.DiscordDetected || !gcRep.StaticThresholdEvaded || !gcRep.ProfileExactVerified {
		t.Fatalf("expected ANOMALY_SUBSEQUENCE_DISCORD_DETECTED with StaticThresholdEvaded=true, got %+v", gcRep)
	}

	chirpRep, err := AnalyzeLatencyWaveformMatrixProfile(MatrixProfileAnomalySpec{
		StreamLabel:   "retry-chirp-discord",
		Preset:        "microburst_retry_harmonic_shift",
		WindowLengthM: 20,
	})
	if err != nil {
		t.Fatalf("microburst_retry_harmonic_shift failed: %v", err)
	}
	if chirpRep.Verdict != "ANOMALY_SUBSEQUENCE_DISCORD_DETECTED" || !chirpRep.DiscordDetected || !chirpRep.ProfileExactVerified {
		t.Fatalf("expected ANOMALY_SUBSEQUENCE_DISCORD_DETECTED for retry chirp, got %+v", chirpRep)
	}
}
