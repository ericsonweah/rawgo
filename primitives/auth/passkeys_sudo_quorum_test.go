package auth

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestFIDO2ConstrainedSudoReauthOwnershipAndDualControlQuorum(t *testing.T) {
	eng := NewFIDO2SudoQuorumEngine("localhost", "http://localhost:8080", nil)

	// User without registered passkeys must NOT get empty allowCredentials!
	if _, err := eng.BeginSudoReauth("usr_no_keys", "org_1", "vault.rotate"); !errors.Is(err, ErrSudoNoRegisteredPasskeys) {
		t.Fatalf("expected ErrSudoNoRegisteredPasskeys, got %v", err)
	}

	aliceAuth, aliceCredID, err := eng.ProvisionHardwareSecurityKey("usr_alice", "alice@acme.io", "Alice YubiKey 5")
	if err != nil {
		t.Fatalf("ProvisionHardwareSecurityKey alice: %v", err)
	}
	bobAuth, _, err := eng.ProvisionHardwareSecurityKey("usr_bob", "bob@acme.io", "Bob TouchID Passkey")
	if err != nil {
		t.Fatalf("ProvisionHardwareSecurityKey bob: %v", err)
	}

	// 1. Constrained options strictly list Alice's credential ID in allowCredentials
	aliceOpts, err := eng.BeginSudoReauth("usr_alice", "org_1", "vault.master.rotate")
	if err != nil {
		t.Fatalf("BeginSudoReauth alice: %v", err)
	}
	if len(aliceOpts.AllowCredentials) != 1 || aliceOpts.AllowCredentials[0].ID != normalizeBase64URLID(aliceCredID) {
		t.Fatalf("expected constrained allowCredentials=[%s], got %+v", aliceCredID, aliceOpts.AllowCredentials)
	}

	// 2. Account-mixing attack: Bob signs Alice's challenge with Bob's valid passkey -> MUST fail with ErrSudoCredentialOwnerMismatch!
	bobReqRaw, _ := json.Marshal(map[string]any{
		"challenge": aliceOpts.Challenge,
		"rpId":      aliceOpts.RPID,
	})
	bobCrossAssertion, err := bobAuth.GetAssertion(bobReqRaw, "http://localhost:8080")
	if err != nil {
		t.Fatalf("bob GetAssertion: %v", err)
	}
	if _, err := eng.VerifySudoReauth(aliceOpts.CeremonyID, "usr_alice", "http://localhost:8080", bobCrossAssertion); !errors.Is(err, ErrSudoCredentialOwnerMismatch) {
		t.Fatalf("expected ErrSudoCredentialOwnerMismatch on cross-account passkey, got %v", err)
	}

	// 3. Valid Alice reauth -> mints hardware ACR sudo ticket
	aliceOpts2, _ := eng.BeginSudoReauth("usr_alice", "org_1", "vault.master.rotate")
	aliceReqRaw, _ := json.Marshal(aliceOpts2)
	aliceAssertion, err := aliceAuth.GetAssertion(aliceReqRaw, "http://localhost:8080")
	if err != nil {
		t.Fatalf("alice GetAssertion: %v", err)
	}
	aliceTicket, err := eng.VerifySudoReauth(aliceOpts2.CeremonyID, "usr_alice", "http://localhost:8080", aliceAssertion)
	if err != nil || aliceTicket.ACR != ACRPhishingResistantHardware {
		t.Fatalf("VerifySudoReauth alice failed: %v ticket=%+v", err, aliceTicket)
	}

	// 4. Open 2-of-2 Dual-Control ceremony with Alice (#1), ensure Alice cannot self-approve slot #2, then seal with Bob (#2)!
	cer, err := eng.CreateDualControlRequest(
		"org_1",
		"vault.master.rotate",
		"env:production",
		"Scheduled HSM epoch rollover",
		"usr_alice",
		"alice@acme.io",
		2,
		&aliceTicket,
	)
	if err != nil {
		t.Fatalf("CreateDualControlRequest: %v", err)
	}
	if cer.Status != "pending_quorum" || cer.CurrentApprovals != 1 {
		t.Fatalf("expected 1/2 pending_quorum, got %+v", cer)
	}
	if _, err := eng.ApproveDualControlRequest(cer.RequestID, "usr_alice", "alice@acme.io", aliceTicket); !errors.Is(err, ErrDualControlDistinctApproverRequired) {
		t.Fatalf("expected ErrDualControlDistinctApproverRequired on self second approval, got %v", err)
	}

	bobOpts, _ := eng.BeginSudoReauth("usr_bob", "org_1", "vault.master.rotate")
	bobReqRaw2, _ := json.Marshal(bobOpts)
	bobAssert2, _ := bobAuth.GetAssertion(bobReqRaw2, "http://localhost:8080")
	bobTicket, err := eng.VerifySudoReauth(bobOpts.CeremonyID, "usr_bob", "http://localhost:8080", bobAssert2)
	if err != nil {
		t.Fatalf("VerifySudoReauth bob: %v", err)
	}

	sealed, err := eng.ApproveDualControlRequest(cer.RequestID, "usr_bob", "bob@acme.io", bobTicket)
	if err != nil {
		t.Fatalf("ApproveDualControlRequest bob: %v", err)
	}
	if sealed.Status != "quorum_sealed" || sealed.ProgressPct != 100 || sealed.PermitTokenHex == "" {
		t.Fatalf("expected 2-of-2 quorum_sealed with Ed25519 permit, got %+v", sealed)
	}
}
