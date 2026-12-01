package auth

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestVirtualPasskeyAuthenticatorAndManagementSignals(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	hasher, err := NewPasswordHasher(PasswordConfig{Algorithm: AlgorithmPBKDF2SHA256, PBKDF2Iterations: 10000})
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}
	authSvc, err := NewAuthenticator(Config{
		Store:  store,
		Hasher: hasher,
		WebAuthn: WebAuthnConfig{
			RPID:           "localhost",
			RPDisplayName:  "RawGo Auth Test",
			AllowedOrigins: []string{"http://localhost:8090"},
			ChallengeTTL:   2 * time.Minute,
		},
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	acct := &Account{
		ID:            "usr_ops_01",
		TenantID:      "default",
		Email:         "ops@firstprinciplelab.test",
		DisplayName:   "Ops Engineer",
		Status:        StatusActive,
		EmailVerified: true,
		SecurityEpoch: 1,
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	}
	if err := store.CreateAccount(ctx, acct); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	createOpts, err := authSvc.BeginPasskeyRegistration(ctx, acct.ID, PasskeyRegistrationOptions{
		Label: "MacBook Touch ID",
	})
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration: %v", err)
	}
	createRaw, _ := json.Marshal(createOpts)

	virt := NewVirtualPasskeyAuthenticator(VirtualPasskeyAuthenticatorOptions{
		AAGUID:             "fbfc3007-154e-4ecc-8c0b-6e020557d7bd",
		PreferredAlg:       COSEAlgES256,
		UserVerified:       true,
		BackupEligible:     true,
		BackupState:        true,
		IncrementSignCount: true,
	})
	attJSON, err := virt.CreateCredential(createRaw, "http://localhost:8090")
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}

	rec, err := authSvc.FinishPasskeyRegistration(ctx, acct.ID, attJSON, "MacBook Touch ID")
	if err != nil {
		t.Fatalf("FinishPasskeyRegistration: %v", err)
	}
	if rec.ProviderDisplayName != "iCloud Keychain" {
		t.Fatalf("expected iCloud Keychain provider, got %q", rec.ProviderDisplayName)
	}

	pks, err := store.ListAccountPasskeys(ctx, acct.ID)
	if err != nil || len(pks) != 1 {
		t.Fatalf("ListAccountPasskeys: err=%v len=%d", err, len(pks))
	}
	mgmt := FormatPasskeyManagementList("localhost", acct.ID, pks)
	if mgmt.RPID != "localhost" || !IsValidUnpaddedBase64URL(mgmt.UserID) {
		t.Fatalf("unexpected management payload: %+v", mgmt)
	}
	if len(mgmt.AllAcceptedCredentialIDs) != 1 || !IsValidUnpaddedBase64URL(mgmt.AllAcceptedCredentialIDs[0]) {
		t.Fatalf("invalid accepted credential IDs: %+v", mgmt.AllAcceptedCredentialIDs)
	}

	reqOpts, err := authSvc.BeginPasskeyLogin(ctx, PasskeyLoginOptions{
		ConditionalMediation: true,
	})
	if err != nil {
		t.Fatalf("BeginPasskeyLogin: %v", err)
	}
	reqRaw, _ := json.Marshal(reqOpts)
	assertionJSON, err := virt.GetAssertion(reqRaw, "http://localhost:8090")
	if err != nil {
		t.Fatalf("GetAssertion: %v", err)
	}

	loginRes, err := authSvc.FinishPasskeyLogin(ctx, assertionJSON, "127.0.0.1", "TestAgent/1.0", false)
	if err != nil {
		t.Fatalf("FinishPasskeyLogin: %v", err)
	}
	if loginRes.Account.ID != acct.ID {
		t.Fatalf("expected account %q, got %q", acct.ID, loginRes.Account.ID)
	}
}
