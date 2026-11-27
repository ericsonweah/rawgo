package crypto

import "testing"

func TestObliviousBreachScreener2ServerXORAndSingleServerPaillierPIR(t *testing.T) {
	screener, err := NewObliviousBreachScreener(16, true)
	if err != nil {
		t.Fatalf("NewObliviousBreachScreener failed: %v", err)
	}
	screener.AddCompromisedSecret("compromised-stripe-webhook-secret-99")

	// 1. Compromised credential detected via 2-Server Information-Theoretic XOR-PIR.
	badRec, err := screener.ScreenSecretOblivious(
		"org_alpha",
		"prod-webhook-signing-key",
		"vault_secret",
		"compromised-stripe-webhook-secret-99",
		"xor_2server_it_pir",
	)
	if err != nil {
		t.Fatalf("ScreenSecretOblivious compromised XOR-PIR failed: %v", err)
	}
	if !badRec.Compromised || badRec.ActionVerdict != "ROTATION_REQUIRED" || !badRec.ZeroKnowledgeVerified || badRec.ServerInformationLeakBits != 0 {
		t.Fatalf("expected ROTATION_REQUIRED with zero-knowledge verification, got %+v", badRec)
	}
	if badRec.QueryShareAHex == badRec.QueryShareBHex {
		t.Fatalf("expected ShareA and ShareB to differ at exact target bucket bit: %s vs %s", badRec.QueryShareAHex, badRec.QueryShareBHex)
	}

	// 2. High-entropy clean secret verified clean via 2-Server XOR-PIR.
	cleanRec, err := screener.ScreenSecretOblivious(
		"org_alpha",
		"fresh-ed25519-jwt-seed",
		"vault_secret",
		"rxf_clean_9f4b2c8e1d7a6053_unbreached_v20!",
		"xor_2server_it_pir",
	)
	if err != nil {
		t.Fatalf("ScreenSecretOblivious clean XOR-PIR failed: %v", err)
	}
	if cleanRec.Compromised || cleanRec.ActionVerdict != "CLEAN_VERIFIED" || !cleanRec.ZeroKnowledgeVerified {
		t.Fatalf("expected CLEAN_VERIFIED, got %+v", cleanRec)
	}

	// 3. Single-server Paillier Homomorphic PIR consistency check for both compromised and clean secrets.
	heBad, err := screener.ScreenSecretOblivious(
		"org_alpha",
		"legacy-admin-pass",
		"operator_credential",
		"password123",
		"paillier_1server_he_pir",
	)
	if err != nil {
		t.Fatalf("ScreenSecretOblivious Paillier compromised failed: %v", err)
	}
	if !heBad.Compromised || heBad.ActionVerdict != "ROTATION_REQUIRED" {
		t.Fatalf("expected Paillier PIR ROTATION_REQUIRED for password123, got %+v", heBad)
	}

	heClean, err := screener.ScreenSecretOblivious(
		"org_alpha",
		"clean-passphrase",
		"operator_credential",
		"correct-horse-battery-staple-rawgo-2026-unique!",
		"paillier_1server_he_pir",
	)
	if err != nil {
		t.Fatalf("ScreenSecretOblivious Paillier clean failed: %v", err)
	}
	if heClean.Compromised || heClean.ActionVerdict != "CLEAN_VERIFIED" {
		t.Fatalf("expected Paillier PIR CLEAN_VERIFIED, got %+v", heClean)
	}
}
