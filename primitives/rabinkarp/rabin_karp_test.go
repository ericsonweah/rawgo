package rabinkarp

import "testing"

func TestCertifyRabinKarpPresets(t *testing.T) {
	okRep, err := CertifyRabinKarp(PresetRabinKarpSpec("certified_rabin_karp_rolling_stream_clean", "prod-rk"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_RABIN_KARP_ROLLING_CLEAN" || !okRep.GateRabinKarpSafe || !okRep.RollingHornerExactOK || !okRep.LasVegasOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_RABIN_KARP_ROLLING_CLEAN, got %+v", okRep)
	}

	warnRep, err := CertifyRabinKarp(PresetRabinKarpSpec("collision_dense_advisory_stream_near_cap_warn", "warn-rk"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_RABIN_KARP_SPURIOUS_COLLISION_NEAR_CAP" || !warnRep.GateRabinKarpSafe || !warnRep.RollingHornerExactOK {
		t.Fatalf("expected WARN_RABIN_KARP_SPURIOUS_COLLISION_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifyRabinKarp(PresetRabinKarpSpec("critical_tampered_chunk_signature_breach", "breach-rk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_RABIN_KARP_CRITICAL_CHUNK_BREACH" || brkRep.GateRabinKarpSafe {
		t.Fatalf("expected VIOLATED_RABIN_KARP_CRITICAL_CHUNK_BREACH, got %+v", brkRep)
	}
}
