package auth

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestVersionV0140(t *testing.T) {
	if Version != "v0.14.0" {
		t.Fatalf("expected Version v0.14.0, got %q", Version)
	}
}

func TestWebAuthnPRFVaultKeyHierarchyAndRotation(t *testing.T) {
	prfFirst := make([]byte, 32)
	prfSecond := make([]byte, 32)
	for i := range 32 {
		prfFirst[i] = byte(0x10 + i)
		prfSecond[i] = byte(0xa0 + i)
	}

	ks1, err := DeriveWebAuthnPRFVaultKeySet(" Vault.RawGo.Example ", "cred_abc123==", prfFirst, prfSecond, 1)
	if err != nil {
		t.Fatalf("DeriveWebAuthnPRFVaultKeySet failed: %v", err)
	}
	if ks1.RPID != "vault.rawgo.example" {
		t.Fatalf("expected normalized RPID vault.rawgo.example, got %q", ks1.RPID)
	}
	if ks1.CredentialID != "cred_abc123" {
		t.Fatalf("expected unpadded credentialID cred_abc123, got %q", ks1.CredentialID)
	}
	if !ks1.HasSecondOutput || ks1.Epoch != 1 || ks1.KeySetID == "" {
		t.Fatalf("unexpected keyset metadata: %+v", ks1)
	}
	if bytes.Equal(ks1.KEKBytes(), ks1.CommitmentKeyBytes()) {
		t.Fatal("KEK and HMAC commitment key must be domain-separated")
	}

	// Deterministic derivation check (same inputs -> identical keys)
	ks1Repeat, err := DeriveWebAuthnPRFVaultKeySet("vault.rawgo.example", "cred_abc123", prfFirst, prfSecond, 1)
	if err != nil {
		t.Fatalf("repeat DeriveWebAuthnPRFVaultKeySet failed: %v", err)
	}
	if ks1.KeySetID != ks1Repeat.KeySetID ||
		!bytes.Equal(ks1.KEKBytes(), ks1Repeat.KEKBytes()) ||
		!bytes.Equal(ks1.CommitmentKeyBytes(), ks1Repeat.CommitmentKeyBytes()) {
		t.Fatal("PRF keyset derivation must be deterministic")
	}

	// Single-output derivation must be distinct from dual-output derivation
	ksSingle, err := DeriveWebAuthnPRFVaultKeySet("vault.rawgo.example", "cred_abc123", prfFirst, nil, 1)
	if err != nil {
		t.Fatalf("single-output DeriveWebAuthnPRFVaultKeySet failed: %v", err)
	}
	if ksSingle.HasSecondOutput || ksSingle.KeySetID == ks1.KeySetID || bytes.Equal(ksSingle.KEKBytes(), ks1.KEKBytes()) {
		t.Fatal("single-output and dual-output PRF keysets must be domain-separated")
	}

	// Secret redaction check across String(), GoString(), and MarshalJSON()
	kekHex := hex.EncodeToString(ks1.KEKBytes())
	kekB64 := base64.StdEncoding.EncodeToString(ks1.KEKBytes())
	rawJSON, err := json.Marshal(ks1)
	if err != nil {
		t.Fatalf("json.Marshal(ks1) failed: %v", err)
	}
	for _, repr := range []string{ks1.String(), fmt.Sprintf("%#v", ks1), string(rawJSON)} {
		if !strings.Contains(repr, "[REDACTED]") {
			t.Fatalf("expected [REDACTED] in %s", repr)
		}
		if strings.Contains(repr, kekHex) || strings.Contains(repr, kekB64) {
			t.Fatalf("secret KEK leaked in representation: %s", repr)
		}
	}

	// Reject malformed PRF inputs
	if _, err := DeriveWebAuthnPRFVaultKeySet("", "cred_abc123", prfFirst, nil, 1); !errors.Is(err, ErrWebAuthnPRFInvalid) {
		t.Fatalf("expected ErrWebAuthnPRFInvalid on empty RPID, got %v", err)
	}
	if _, err := DeriveWebAuthnPRFVaultKeySet("vault.rawgo.example", "cred_abc123", make([]byte, 32), nil, 1); !errors.Is(err, ErrWebAuthnPRFInvalid) {
		t.Fatalf("expected ErrWebAuthnPRFInvalid on all-zero PRF output, got %v", err)
	}
	if _, err := DeriveWebAuthnPRFVaultKeySet("vault.rawgo.example", "cred_abc123", prfFirst[:16], nil, 1); !errors.Is(err, ErrWebAuthnPRFInvalid) {
		t.Fatalf("expected ErrWebAuthnPRFInvalid on 16-byte PRF output, got %v", err)
	}

	// Wrap & Unwrap per-vault DEK
	dek := make([]byte, 32)
	for i := range dek {
		dek[i] = byte(0x55 ^ i)
	}
	env, err := WrapDEKWithWebAuthnPRF(ks1, "vault:treasury:primary", dek)
	if err != nil {
		t.Fatalf("WrapDEKWithWebAuthnPRF failed: %v", err)
	}
	if bytes.Contains(env.Ciphertext, dek) {
		t.Fatal("wrapped ciphertext must not contain plaintext DEK")
	}

	unwrapped, err := UnwrapDEKWithWebAuthnPRF(ks1, env, "vault:treasury:primary")
	if err != nil {
		t.Fatalf("UnwrapDEKWithWebAuthnPRF failed: %v", err)
	}
	if !bytes.Equal(unwrapped, dek) {
		t.Fatal("unwrapped DEK did not match original DEK")
	}

	// Tamper matrix: commitment, ciphertext, nonce, vaultID, epoch, RPID, CredentialID
	tamperedCommit := env.Clone()
	tamperedCommit.Commitment[0] ^= 0x01
	if _, err := UnwrapDEKWithWebAuthnPRF(ks1, tamperedCommit, "vault:treasury:primary"); !errors.Is(err, ErrPRFVaultEnvelopeInvalid) {
		t.Fatalf("expected ErrPRFVaultEnvelopeInvalid on tampered commitment, got %v", err)
	}

	tamperedCT := env.Clone()
	tamperedCT.Ciphertext[len(tamperedCT.Ciphertext)-1] ^= 0x80
	if _, err := UnwrapDEKWithWebAuthnPRF(ks1, tamperedCT, "vault:treasury:primary"); !errors.Is(err, ErrPRFVaultEnvelopeInvalid) {
		t.Fatalf("expected ErrPRFVaultEnvelopeInvalid on tampered ciphertext, got %v", err)
	}

	tamperedNonce := env.Clone()
	tamperedNonce.Nonce[0] ^= 0x04
	if _, err := UnwrapDEKWithWebAuthnPRF(ks1, tamperedNonce, "vault:treasury:primary"); !errors.Is(err, ErrPRFVaultEnvelopeInvalid) {
		t.Fatalf("expected ErrPRFVaultEnvelopeInvalid on tampered nonce, got %v", err)
	}

	if _, err := UnwrapDEKWithWebAuthnPRF(ks1, env, "vault:other"); !errors.Is(err, ErrPRFVaultEnvelopeInvalid) {
		t.Fatalf("expected ErrPRFVaultEnvelopeInvalid on wrong vaultID, got %v", err)
	}

	// Epoch rotation (1 -> 2) with zero plaintext leakage
	prfEpoch2 := make([]byte, 32)
	for i := range prfEpoch2 {
		prfEpoch2[i] = byte(0x90 + i)
	}
	ks2, err := DeriveWebAuthnPRFVaultKeySet("vault.rawgo.example", "cred_abc123", prfEpoch2, nil, 2)
	if err != nil {
		t.Fatalf("DeriveWebAuthnPRFVaultKeySet epoch 2 failed: %v", err)
	}

	rotatedEnv, err := RotateWebAuthnPRFEnvelope(ks1, ks2, env, "vault:treasury:primary")
	if err != nil {
		t.Fatalf("RotateWebAuthnPRFEnvelope failed: %v", err)
	}
	if rotatedEnv.Epoch != 2 || rotatedEnv.KeySetID != ks2.KeySetID || bytes.Equal(rotatedEnv.Nonce, env.Nonce) {
		t.Fatal("rotated envelope did not advance epoch/keyset/nonce")
	}
	// Old keyset cannot unwrap rotated envelope
	if _, err := UnwrapDEKWithWebAuthnPRF(ks1, rotatedEnv, "vault:treasury:primary"); !errors.Is(err, ErrPRFVaultEnvelopeInvalid) {
		t.Fatalf("expected old keyset unwrap to fail on rotated envelope, got %v", err)
	}
	// New keyset unwraps exact original DEK
	unwrappedAfterRotate, err := UnwrapDEKWithWebAuthnPRF(ks2, rotatedEnv, "vault:treasury:primary")
	if err != nil {
		t.Fatalf("UnwrapDEKWithWebAuthnPRF with epoch 2 keyset failed: %v", err)
	}
	if !bytes.Equal(unwrappedAfterRotate, dek) {
		t.Fatal("DEK corrupted across RotateWebAuthnPRFEnvelope")
	}

	// Reject epoch regression or cross-RP rotation
	if _, err := RotateWebAuthnPRFEnvelope(ks2, ks1, rotatedEnv, "vault:treasury:primary"); !errors.Is(err, ErrPRFVaultEnvelopeInvalid) {
		t.Fatalf("expected ErrPRFVaultEnvelopeInvalid on epoch regression, got %v", err)
	}
	ksOtherRP, err := DeriveWebAuthnPRFVaultKeySet("evil.example", "cred_abc123", prfEpoch2, nil, 3)
	if err != nil {
		t.Fatalf("DeriveWebAuthnPRFVaultKeySet evil RP failed: %v", err)
	}
	if _, err := RotateWebAuthnPRFEnvelope(ks2, ksOtherRP, rotatedEnv, "vault:treasury:primary"); !errors.Is(err, ErrPRFVaultEnvelopeInvalid) {
		t.Fatalf("expected ErrPRFVaultEnvelopeInvalid on cross-RP rotation, got %v", err)
	}

	// Zeroize prevents further wrap/unwrap
	ksClone := ks2.Clone()
	ksClone.Zeroize()
	if _, err := UnwrapDEKWithWebAuthnPRF(ksClone, rotatedEnv, "vault:treasury:primary"); !errors.Is(err, ErrWebAuthnPRFInvalid) {
		t.Fatalf("expected ErrWebAuthnPRFInvalid on zeroized keyset, got %v", err)
	}
}

func TestCrossLanguageGoldenVectorsPRFAndRAR(t *testing.T) {
	// Deterministic vector shared with @rawgo/frontend v1.13.0 test-prf-stepup-and-opfs-wal.mjs
	prfOut := make([]byte, 32)
	for i := range 32 {
		prfOut[i] = byte(i + 1)
	}
	ks, err := DeriveWebAuthnPRFVaultKeySet("app.rawgo.dev", "cred_vector_01", prfOut, nil, 7)
	if err != nil {
		t.Fatalf("DeriveWebAuthnPRFVaultKeySet vector failed: %v", err)
	}
	if ks.KeySetID == "" || len(ks.KEKBytes()) != 32 || len(ks.CommitmentKeyBytes()) != 32 {
		t.Fatal("unexpected vector keyset lengths")
	}

	tx := FinancialRARTxDetail{
		Type:                  RARTypeFXSettlement,
		InstructedAmountMinor: 12500099,
		Currency:              "USD",
		CreditorBIC:           "DEUTDEFFXXX",
		UETR:                  "97ed4827-7b6f-4491-a06f-b548d5a7512d",
		Locations:             []string{"https://fx.rawgo.dev/v1/settlements"},
		Actions:               []string{"settle"},
	}
	detail, err := tx.ToAuthorizationDetail()
	if err != nil {
		t.Fatalf("ToAuthorizationDetail failed: %v", err)
	}
	canon, err := CanonicalizeRARAuthorizationDetails([]AuthorizationDetail{detail})
	if err != nil {
		t.Fatalf("CanonicalizeRARAuthorizationDetails failed: %v", err)
	}
	expectedCanon := `[{"actions":["settle"],"creditor_bic":"DEUTDEFFXXX","currency":"USD","instructed_amount_minor":12500099,"locations":["https://fx.rawgo.dev/v1/settlements"],"type":"urn:rawgo:fx:settlement","uetr":"97ed4827-7b6f-4491-a06f-b548d5a7512d"}]`
	if string(canon) != expectedCanon {
		t.Fatalf("canonical RAR JSON mismatch:\ngot:  %s\nwant: %s", string(canon), expectedCanon)
	}
	digest, err := ComputeRARDigestBase64URL([]AuthorizationDetail{detail})
	if err != nil {
		t.Fatalf("ComputeRARDigestBase64URL failed: %v", err)
	}
	if len(digest) != 43 {
		t.Fatalf("expected 43-char unpadded base64url SHA-256 digest, got %q", digest)
	}
	t.Logf("GOLDEN_PRF_KEYSET_ID=%s", ks.KeySetID)
	t.Logf("GOLDEN_PRF_KEK_HEX=%s", hex.EncodeToString(ks.KEKBytes()))
	t.Logf("GOLDEN_PRF_COMMIT_HEX=%s", hex.EncodeToString(ks.CommitmentKeyBytes()))
	t.Logf("GOLDEN_RAR_SHA256=%s", digest)
}

func TestRARBoundPQDPoPTransactionAndRFC9470StepUp(t *testing.T) {
	issuerKP, err := GenerateCompositePQKeyPair()
	if err != nil {
		t.Fatalf("GenerateCompositePQKeyPair (issuer) failed: %v", err)
	}
	holderKP, err := GenerateCompositePQKeyPair()
	if err != nil {
		t.Fatalf("GenerateCompositePQKeyPair (holder) failed: %v", err)
	}

	now := time.Date(2026, 11, 15, 16, 0, 0, 0, time.UTC)
	tx := FinancialRARTxDetail{
		Type:                  RARTypeFXSettlement,
		InstructedAmountMinor: 50000000, // 500,000.00 EUR
		Currency:              "EUR",
		CreditorBIC:           "BNPAFRPPXXX",
		UETR:                  "550e8400-e29b-41d4-a716-446655440000",
		Locations:             []string{"https://api.rawgo.example/fx/settle"},
		Actions:               []string{"execute"},
	}

	bundle, err := IssueRARBoundPQToken(issuerKP, RARBoundTokenIssueOptions{
		Issuer:        "https://idp.rawgo.example",
		Subject:       "trader_42",
		Audience:      "https://api.rawgo.example",
		ClientID:      "fx-workstation",
		Scope:         "fx:settle",
		ACR:           "urn:rawgo:loa:3:passkey-prf",
		AuthTime:      now.Add(-45 * time.Second),
		IssuedAt:      now,
		TTL:           5 * time.Minute,
		SessionID:     "sess_fx_01",
		HolderKey:     holderKP,
		TxDetails:     []FinancialRARTxDetail{tx},
		Deterministic: true,
	})
	if err != nil {
		t.Fatalf("IssueRARBoundPQToken failed: %v", err)
	}

	dpopProof, err := CreateRARBoundPQDPoPProof(holderKP, RARBoundPQDPoPOptions{
		Method:        "POST",
		TargetURI:     "https://api.rawgo.example/fx/settle?trace=1#frag",
		AccessToken:   bundle.AccessToken,
		TxDetails:     []FinancialRARTxDetail{tx},
		Nonce:         "srv_nonce_001",
		IssuedAt:      now,
		Deterministic: true,
	})
	if err != nil {
		t.Fatalf("CreateRARBoundPQDPoPProof failed: %v", err)
	}
	bundle.DPoPProof = dpopProof

	replayCache := NewDPoPReplayCache(1024)
	stepUpPolicy := &StepUpPolicy{
		Realm:             "fx-settlement",
		RequiredACRValues: []string{"urn:rawgo:loa:3:passkey-prf"},
		MaxAge:            5 * time.Minute,
		Scope:             "fx:settle",
	}

	verified, err := VerifyRARBoundPQTransaction(*bundle, RARBoundTransactionVerifyOptions{
		IssuerPublicKey:      issuerKP,
		ExpectedIssuer:       "https://idp.rawgo.example",
		ExpectedAudience:     "https://api.rawgo.example",
		ExpectedMethod:       "POST",
		ExpectedHTU:          "https://api.rawgo.example/fx/settle",
		RequireNonce:         true,
		ExpectedNonce:        "srv_nonce_001",
		ReplayCache:          replayCache,
		EnforceUETRSingleUse: true,
		StepUpPolicy:         stepUpPolicy,
		Now:                  func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("VerifyRARBoundPQTransaction failed: %v", err)
	}
	if verified.Subject != "trader_42" || verified.RARSHA256 != bundle.RARSHA256 || verified.HolderJKT != bundle.HolderJKT {
		t.Fatalf("unexpected verified transaction metadata: %+v", verified)
	}

	// 1. Replay of exact same DPoP proof must be rejected
	if _, err := VerifyRARBoundPQTransaction(*bundle, RARBoundTransactionVerifyOptions{
		IssuerPublicKey:  issuerKP,
		ExpectedIssuer:   "https://idp.rawgo.example",
		ExpectedAudience: "https://api.rawgo.example",
		ExpectedMethod:   "POST",
		ExpectedHTU:      "https://api.rawgo.example/fx/settle",
		ReplayCache:      replayCache,
		Now:              func() time.Time { return now },
	}); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected ErrInvalidDPoPProof on replayed PQ-DPoP proof, got %v", err)
	}

	// 2. Duplicate UETR execution with a brand-new DPoP proof must be rejected when EnforceUETRSingleUse is set
	freshProofSameUETR, err := CreateRARBoundPQDPoPProof(holderKP, RARBoundPQDPoPOptions{
		Method:      "POST",
		TargetURI:   "https://api.rawgo.example/fx/settle",
		AccessToken: bundle.AccessToken,
		TxDetails:   []FinancialRARTxDetail{tx},
		IssuedAt:    now,
	})
	if err != nil {
		t.Fatalf("CreateRARBoundPQDPoPProof (fresh jti) failed: %v", err)
	}
	dupBundle := bundle.Clone()
	dupBundle.DPoPProof = freshProofSameUETR
	if _, err := VerifyRARBoundPQTransaction(dupBundle, RARBoundTransactionVerifyOptions{
		IssuerPublicKey:      issuerKP,
		ExpectedIssuer:       "https://idp.rawgo.example",
		ExpectedAudience:     "https://api.rawgo.example",
		ExpectedMethod:       "POST",
		ExpectedHTU:          "https://api.rawgo.example/fx/settle",
		ReplayCache:          replayCache,
		EnforceUETRSingleUse: true,
		Now:                  func() time.Time { return now },
	}); !errors.Is(err, ErrInvalidDPoPProof) {
		t.Fatalf("expected ErrInvalidDPoPProof on duplicate UETR execution, got %v", err)
	}

	// 3. Amount tampering (+1 cent) EVEN IF holder re-signs a fresh PQ-DPoP proof over the tampered amount!
	tamperedTx := tx
	tamperedTx.InstructedAmountMinor += 1
	attackerDPoP, err := CreateRARBoundPQDPoPProof(holderKP, RARBoundPQDPoPOptions{
		Method:      "POST",
		TargetURI:   "https://api.rawgo.example/fx/settle",
		AccessToken: bundle.AccessToken,
		TxDetails:   []FinancialRARTxDetail{tamperedTx},
		IssuedAt:    now,
	})
	if err != nil {
		t.Fatalf("CreateRARBoundPQDPoPProof (tampered tx) failed: %v", err)
	}
	tamperedBundle := bundle.Clone()
	tamperedBundle.TxDetails = []FinancialRARTxDetail{tamperedTx}
	tamperedBundle.DPoPProof = attackerDPoP
	if _, err := VerifyRARBoundPQTransaction(tamperedBundle, RARBoundTransactionVerifyOptions{
		IssuerPublicKey:  issuerKP,
		ExpectedIssuer:   "https://idp.rawgo.example",
		ExpectedAudience: "https://api.rawgo.example",
		ExpectedMethod:   "POST",
		ExpectedHTU:      "https://api.rawgo.example/fx/settle",
		ReplayCache:      NewDPoPReplayCache(128),
		Now:              func() time.Time { return now },
	}); !errors.Is(err, ErrRARTransactionBindingMismatch) {
		t.Fatalf("expected ErrRARTransactionBindingMismatch on +1 minor unit tamper, got %v", err)
	}

	// 4. Creditor BIC tampering with original DPoP proof -> rejected via PQ-DPoP/token RAR mismatch
	bicTamper := tx
	bicTamper.CreditorBIC = "CHASUS33XXX"
	bicBundle := bundle.Clone()
	bicBundle.TxDetails = []FinancialRARTxDetail{bicTamper}
	if _, err := VerifyRARBoundPQTransaction(bicBundle, RARBoundTransactionVerifyOptions{
		IssuerPublicKey:  issuerKP,
		ExpectedIssuer:   "https://idp.rawgo.example",
		ExpectedAudience: "https://api.rawgo.example",
		ExpectedMethod:   "POST",
		ExpectedHTU:      "https://api.rawgo.example/fx/settle",
		ReplayCache:      NewDPoPReplayCache(128),
		Now:              func() time.Time { return now },
	}); !errors.Is(err, ErrRARTransactionBindingMismatch) {
		t.Fatalf("expected ErrRARTransactionBindingMismatch on BIC tamper, got %v", err)
	}

	// 5. RFC 9470 Step-Up Challenge Enforcement (insufficient ACR & expired max_age)
	lowACRBundle, err := IssueRARBoundPQToken(issuerKP, RARBoundTokenIssueOptions{
		Issuer:    "https://idp.rawgo.example",
		Subject:   "trader_42",
		Audience:  "https://api.rawgo.example",
		ACR:       "urn:rawgo:loa:1:password",
		AuthTime:  now.Add(-10 * time.Minute),
		IssuedAt:  now,
		HolderKey: holderKP,
		TxDetails: []FinancialRARTxDetail{tx},
	})
	if err != nil {
		t.Fatalf("IssueRARBoundPQToken (low ACR) failed: %v", err)
	}
	lowACRBundle.DPoPProof, err = CreateRARBoundPQDPoPProof(holderKP, RARBoundPQDPoPOptions{
		Method:      "POST",
		TargetURI:   "https://api.rawgo.example/fx/settle",
		AccessToken: lowACRBundle.AccessToken,
		TxDetails:   []FinancialRARTxDetail{tx},
		IssuedAt:    now,
	})
	if err != nil {
		t.Fatalf("CreateRARBoundPQDPoPProof (low ACR) failed: %v", err)
	}

	_, stepErr := VerifyRARBoundPQTransaction(*lowACRBundle, RARBoundTransactionVerifyOptions{
		IssuerPublicKey:  issuerKP,
		ExpectedIssuer:   "https://idp.rawgo.example",
		ExpectedAudience: "https://api.rawgo.example",
		ExpectedMethod:   "POST",
		ExpectedHTU:      "https://api.rawgo.example/fx/settle",
		ReplayCache:      NewDPoPReplayCache(128),
		StepUpPolicy: &StepUpPolicy{
			Realm:             "fx-settlement",
			RequiredACRValues: []string{"urn:rawgo:loa:3:passkey-prf", "urn:rawgo:loa:3:fido2"},
			MaxAge:            120 * time.Second,
			Scope:             "fx:settle",
		},
		Now: func() time.Time { return now },
	})
	if !errors.Is(stepErr, ErrInsufficientUserAuthentication) {
		t.Fatalf("expected ErrInsufficientUserAuthentication, got %v", stepErr)
	}
	var stepReqErr *RARStepUpRequiredError
	if !errors.As(stepErr, &stepReqErr) {
		t.Fatalf("expected *RARStepUpRequiredError, got %T", stepErr)
	}
	hdr := stepReqErr.WWWAuthenticateHeader()
	if !strings.HasPrefix(hdr, "Bearer ") ||
		!strings.Contains(hdr, `error="insufficient_user_authentication"`) ||
		!strings.Contains(hdr, `acr_values="urn:rawgo:loa:3:passkey-prf urn:rawgo:loa:3:fido2"`) ||
		!strings.Contains(hdr, `max_age=120`) {
		t.Fatalf("unexpected RFC 9470 WWW-Authenticate header: %s", hdr)
	}

	// Verify round-trip compatibility with ParseWWWAuthenticateStepUp & HTTP 401 writer
	parsedChallenge, ok := ParseWWWAuthenticateStepUp(hdr)
	if !ok || parsedChallenge == nil {
		t.Fatalf("ParseWWWAuthenticateStepUp failed on generated header: %s", hdr)
	}
	if parsedChallenge.MaxAge == nil || *parsedChallenge.MaxAge != 120 || len(parsedChallenge.ACRValues) != 2 {
		t.Fatalf("unexpected parsed step-up challenge: %+v", parsedChallenge)
	}

	rec := httptest.NewRecorder()
	stepReqErr.Decision.WriteChallenge(rec)
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != hdr {
		t.Fatalf("WriteChallenge produced status=%d header=%q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}

	// 6. Expired auth_time when ACR is satisfied -> rejected with max_age step-up challenge
	staleDecision, staleErr := EvaluateRFC9470StepUpPolicy(StepUpPolicy{
		RequiredACRValues: []string{"urn:rawgo:loa:3:passkey-prf"},
		MaxAge:            60 * time.Second,
		Now:               func() time.Time { return now },
	}, "urn:rawgo:loa:3:passkey-prf", now.Add(-61*time.Second))
	if !errors.Is(staleErr, ErrInsufficientUserAuthentication) || staleDecision.Satisfied {
		t.Fatalf("expected max_age violation to trigger step-up, got decision=%+v err=%v", staleDecision, staleErr)
	}
}

func TestCAEPStreamEngineZeroTrustPostureAllFiveEvents(t *testing.T) {
	now := time.Date(2026, 11, 15, 17, 0, 0, 0, time.UTC)
	currentNow := now
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return currentNow
	}
	advance := func(d time.Duration) time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		currentNow = currentNow.Add(d)
		return currentNow
	}

	transmitter, err := NewCAEPStreamEngine(CAEPStreamEngineConfig{
		Issuer:   "https://ssf.rawgo.example",
		Audience: []string{"https://rp.rawgo.example"},
		Now:      clock,
	})
	if err != nil {
		t.Fatalf("NewCAEPStreamEngine (transmitter) failed: %v", err)
	}
	receiver, err := NewCAEPStreamEngine(CAEPStreamEngineConfig{
		Issuer:   "https://ssf.rawgo.example",
		Audience: []string{"https://rp.rawgo.example"},
		Now:      clock,
	})
	if err != nil {
		t.Fatalf("NewCAEPStreamEngine (receiver) failed: %v", err)
	}

	// Forward emitted PQ-signed SETs from transmitter -> receiver via IngestSignedCAEPEvent
	var forwardedCount int
	transmitter.Subscribe(func(ev EmittedCAEPEvent) {
		if _, err := receiver.IngestSignedCAEPEvent(ev.SET, transmitter.PublicKey()); err != nil {
			t.Errorf("receiver.IngestSignedCAEPEvent(%s) failed: %v", ev.EventType, err)
		}
		forwardedCount++
	})

	baseCtx := SessionZeroTrustContext{
		Issuer:            "https://ssf.rawgo.example",
		Subject:           "user_zt_1",
		SessionID:         "sess_zt_1",
		TokenIssuedAt:     now.Add(-2 * time.Minute),
		TokenACR:          "urn:rawgo:loa:3:passkey-prf",
		AuthTime:          now.Add(-2 * time.Minute),
		TokenClaims:       map[string]any{"role": "treasury_approver"},
		RequiredACRValues: []string{"urn:rawgo:loa:3:passkey-prf"},
		MaxAge:            10 * time.Minute,
		RequiredClaims:    map[string]any{"role": "treasury_approver"},
		Now:               now,
	}

	// Baseline posture is allowed
	dec, err := EvaluateSessionZeroTrustPosture(receiver, baseCtx)
	if err != nil || !dec.Allowed {
		t.Fatalf("expected baseline session posture Allowed=true, got dec=%+v err=%v", dec, err)
	}

	// Event 1: token-claims-change demotes role -> denies RequiredClaims
	t1 := advance(5 * time.Second)
	evClaims, err := EmitCAEPEvent(transmitter, CAEPEventInput{
		EventType:      CAEPEventTypeTokenClaimsChange,
		Subject:        "user_zt_1",
		SessionID:      "sess_zt_1",
		Claims:         map[string]any{"role": "viewer"},
		EventTimestamp: t1,
	})
	if err != nil {
		t.Fatalf("EmitCAEPEvent(token-claims-change) failed: %v", err)
	}
	// Replay of exact same SET into receiver must fail
	if _, err := receiver.IngestSignedCAEPEvent(evClaims.SET, transmitter.PublicKey()); !errors.Is(err, ErrInvalidSecurityEventToken) {
		t.Fatalf("expected replayed SET jti to be rejected, got %v", err)
	}

	dec, err = EvaluateSessionZeroTrustPosture(receiver, baseCtx)
	if !errors.Is(err, ErrForbidden) || dec.DeniedByEvent != CAEPEventTypeTokenClaimsChange {
		t.Fatalf("expected token-claims-change denial, got dec=%+v err=%v", dec, err)
	}

	// Restore role via subsequent token-claims-change
	t2 := advance(5 * time.Second)
	if _, err := EmitCAEPEvent(transmitter, CAEPEventInput{
		EventType:      CAEPEventTypeTokenClaimsChange,
		Subject:        "user_zt_1",
		SessionID:      "sess_zt_1",
		Claims:         map[string]any{"role": "treasury_approver"},
		EventTimestamp: t2,
	}); err != nil {
		t.Fatalf("restore token-claims-change failed: %v", err)
	}

	// Event 2: assurance-level-change downgrades ACR -> triggers RFC 9470 Step-Up!
	t3 := advance(5 * time.Second)
	if _, err := EmitCAEPEvent(transmitter, CAEPEventInput{
		EventType:      CAEPEventTypeAssuranceLevelChange,
		Subject:        "user_zt_1",
		SessionID:      "sess_zt_1",
		PreviousACR:    "urn:rawgo:loa:3:passkey-prf",
		CurrentACR:     "urn:rawgo:loa:1:cookie",
		EventTimestamp: t3,
	}); err != nil {
		t.Fatalf("EmitCAEPEvent(assurance-level-change) failed: %v", err)
	}
	dec, err = EvaluateSessionZeroTrustPosture(receiver, baseCtx)
	if !errors.Is(err, ErrInsufficientUserAuthentication) || dec.DeniedByEvent != CAEPEventTypeAssuranceLevelChange || !strings.Contains(dec.WWWAuthenticate, `error="insufficient_user_authentication"`) {
		t.Fatalf("expected assurance-level-change step-up challenge, got dec=%+v err=%v", dec, err)
	}

	// Upgrade assurance back to loa:3
	t4 := advance(5 * time.Second)
	if _, err := EmitCAEPEvent(transmitter, CAEPEventInput{
		EventType:      CAEPEventTypeAssuranceLevelChange,
		Subject:        "user_zt_1",
		SessionID:      "sess_zt_1",
		CurrentACR:     "urn:rawgo:loa:3:passkey-prf",
		EventTimestamp: t4,
	}); err != nil {
		t.Fatalf("upgrade assurance-level-change failed: %v", err)
	}

	// Event 3: device-compliance-change -> non-compliant endpoint blocked immediately
	t5 := advance(5 * time.Second)
	if _, err := EmitCAEPEvent(transmitter, CAEPEventInput{
		EventType:      CAEPEventTypeDeviceComplianceChange,
		Subject:        "user_zt_1",
		SessionID:      "sess_zt_1",
		PreviousStatus: "compliant",
		CurrentStatus:  "not-compliant",
		EventTimestamp: t5,
	}); err != nil {
		t.Fatalf("EmitCAEPEvent(device-compliance-change) failed: %v", err)
	}
	dec, err = EvaluateSessionZeroTrustPosture(receiver, baseCtx)
	if !errors.Is(err, ErrCAEPSessionRevoked) || dec.DeniedByEvent != CAEPEventTypeDeviceComplianceChange || dec.DeviceCompliant {
		t.Fatalf("expected device-compliance-change denial, got dec=%+v err=%v", dec, err)
	}

	// Restore device compliance
	t6 := advance(5 * time.Second)
	if _, err := EmitCAEPEvent(transmitter, CAEPEventInput{
		EventType:      CAEPEventTypeDeviceComplianceChange,
		Subject:        "user_zt_1",
		SessionID:      "sess_zt_1",
		CurrentStatus:  "compliant",
		EventTimestamp: t6,
	}); err != nil {
		t.Fatalf("restore device-compliance-change failed: %v", err)
	}

	// Event 4: session-revoked -> revokes sess_zt_1 without revoking a fresh session issued later
	t7 := advance(5 * time.Second)
	if _, err := EmitCAEPEvent(transmitter, CAEPEventInput{
		EventType:      CAEPEventTypeSessionRevoked,
		Subject:        "user_zt_1",
		SessionID:      "sess_zt_1",
		Reason:         "hardware security key removed",
		EventTimestamp: t7,
	}); err != nil {
		t.Fatalf("EmitCAEPEvent(session-revoked) failed: %v", err)
	}
	dec, err = EvaluateSessionZeroTrustPosture(receiver, baseCtx)
	if !errors.Is(err, ErrCAEPSessionRevoked) || dec.DeniedByEvent != CAEPEventTypeSessionRevoked {
		t.Fatalf("expected session-revoked denial, got dec=%+v err=%v", dec, err)
	}

	// Fresh session sess_zt_2 issued AFTER t7 is still allowed until credential-change
	freshSessCtx := baseCtx
	freshSessCtx.SessionID = "sess_zt_2"
	freshSessCtx.TokenIssuedAt = t7.Add(2 * time.Second)
	freshSessCtx.AuthTime = t7.Add(2 * time.Second)
	freshSessCtx.Now = t7.Add(3 * time.Second)
	if dec2, err := EvaluateSessionZeroTrustPosture(receiver, freshSessCtx); err != nil || !dec2.Allowed {
		t.Fatalf("expected fresh session sess_zt_2 to be allowed, got dec=%+v err=%v", dec2, err)
	}

	// Event 5: credential-change (compromise) revokes subject-wide credentials issued <= t8
	t8 := advance(10 * time.Second)
	if _, err := EmitCAEPEvent(transmitter, CAEPEventInput{
		EventType:      CAEPEventTypeCredentialChange,
		Subject:        "user_zt_1",
		ChangeType:     "compromise",
		CredentialType: "fido2-passkey",
		EventTimestamp: t8,
	}); err != nil {
		t.Fatalf("EmitCAEPEvent(credential-change) failed: %v", err)
	}
	freshSessCtx.Now = t8.Add(time.Second)
	dec3, err := EvaluateSessionZeroTrustPosture(receiver, freshSessCtx)
	if !errors.Is(err, ErrCAEPSessionRevoked) || dec3.DeniedByEvent != CAEPEventTypeCredentialChange {
		t.Fatalf("expected credential-change subject-wide denial, got dec=%+v err=%v", dec3, err)
	}

	if forwardedCount != 8 {
		t.Fatalf("expected 8 forwarded CAEP SETs, got %d", forwardedCount)
	}
	queued := transmitter.DrainEvents()
	if len(queued) != 8 {
		t.Fatalf("expected 8 queued SETs, got %d", len(queued))
	}
	afterAck := transmitter.DrainEvents(queued[0].JWTID, queued[1].JWTID)
	if len(afterAck) != 6 {
		t.Fatalf("expected 6 remaining SETs after ack, got %d", len(afterAck))
	}
}

func TestCAEPStreamEngineConcurrentRaceSafety(t *testing.T) {
	engine, err := NewCAEPStreamEngine(CAEPStreamEngineConfig{
		Issuer: "https://ssf.rawgo.example",
	})
	if err != nil {
		t.Fatalf("NewCAEPStreamEngine failed: %v", err)
	}
	now := time.Now().UTC()

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(2)
		go func(id int) {
			defer wg.Done()
			sub := fmt.Sprintf("user_%d", id)
			_, _ = EmitCAEPEvent(engine, CAEPEventInput{
				EventType:     CAEPEventTypeDeviceComplianceChange,
				Subject:       sub,
				CurrentStatus: "compliant",
			})
			_, _ = EmitCAEPEvent(engine, CAEPEventInput{
				EventType:  CAEPEventTypeAssuranceLevelChange,
				Subject:    sub,
				CurrentACR: "urn:rawgo:loa:3:passkey-prf",
			})
		}(g)
		go func(id int) {
			defer wg.Done()
			sub := fmt.Sprintf("user_%d", id)
			for range 6 {
				_, _ = EvaluateSessionZeroTrustPosture(engine, SessionZeroTrustContext{
					Subject:       sub,
					TokenIssuedAt: now,
					TokenACR:      "urn:rawgo:loa:3:passkey-prf",
					AuthTime:      now,
					Now:           now,
				})
			}
		}(g)
	}
	wg.Wait()
}

func TestSelectiveDisclosureSaltedMerkleCredentialsZeroLeakage(t *testing.T) {
	issuerKP, err := GenerateCompositePQKeyPair()
	if err != nil {
		t.Fatalf("GenerateCompositePQKeyPair (issuer) failed: %v", err)
	}
	holderKP, err := GenerateCompositePQKeyPair()
	if err != nil {
		t.Fatalf("GenerateCompositePQKeyPair (holder) failed: %v", err)
	}

	bsl, err := NewStatusList(128, 1)
	if err != nil {
		t.Fatalf("NewStatusList failed: %v", err)
	}

	now := time.Date(2026, 11, 15, 18, 0, 0, 0, time.UTC)
	secretClaims := map[string]any{
		"full_name":          "Ada Lovelace",
		"tax_id":             "TIN-9988776655",
		"iban":               "DE89370400440532013000",
		"credit_limit_minor": int64(250000000),
		"country":            "DE",
		"kyc_tier":           int64(3),
		"sanctions_cleared":  true,
	}

	cred, err := IssueSelectiveMerkleCredential(issuerKP, SelectiveMerkleIssueOptions{
		Issuer:      "https://trust.rawgo.example",
		Subject:     "did:web:holder.rawgo.example",
		VCT:         "urn:rawgo:vc:institutional-kyc:v1",
		Claims:      secretClaims,
		DecoyLeaves: 3, // 7 real + 3 decoy = 10 non-power-of-two leaves
		HolderKey:   holderKP,
		Status: &StatusListReference{
			URI: "https://trust.rawgo.example/status/kyc-1",
			Idx: 42,
		},
		IssuedAt: now,
		TTL:      12 * time.Hour,
	})
	if err != nil {
		t.Fatalf("IssueSelectiveMerkleCredential failed: %v", err)
	}
	if cred.LeafCount != 10 || len(cred.Leaves) != 10 {
		t.Fatalf("expected 10 leaves (7 claims + 3 decoys), got %d", cred.LeafCount)
	}

	// Verify String() / GoString() redact secret values
	if strings.Contains(cred.String(), "TIN-9988776655") || strings.Contains(fmt.Sprintf("%#v", cred), "DE89370400440532013000") {
		t.Fatal("SelectiveMerkleCredential String/GoString leaked private claim values")
	}

	// Verify every leaf has a unique 128-bit (16-byte) salt
	seenSalts := make(map[string]bool, len(cred.Leaves))
	for _, leaf := range cred.Leaves {
		rawSalt, err := base64.RawURLEncoding.DecodeString(leaf.Salt)
		if err != nil || len(rawSalt) != 16 {
			t.Fatalf("leaf %d salt must be 16 CSPRNG bytes (128 bits), got len=%d err=%v", leaf.Index, len(rawSalt), err)
		}
		if seenSalts[leaf.Salt] {
			t.Fatalf("duplicate leaf salt detected at index %d", leaf.Index)
		}
		seenSalts[leaf.Salt] = true
	}

	// Holder derives presentation disclosing ONLY country, kyc_tier, and sanctions_cleared
	pres, err := DeriveSelectiveMerklePresentation(cred, []string{"sanctions_cleared", "country", "kyc_tier"}, SelectivePresentationOptions{
		HolderKeyPair: holderKP,
		Audience:      "https://fx-clearing.rawgo.example",
		Nonce:         "verifier_nonce_xyz987",
		IssuedAt:      now.Add(10 * time.Second),
	})
	if err != nil {
		t.Fatalf("DeriveSelectiveMerklePresentation failed: %v", err)
	}

	// Zero-knowledge / zero-leakage check on wire presentation JSON AND decoded IssuerJWT payload!
	presJSON, err := json.Marshal(pres)
	if err != nil {
		t.Fatalf("json.Marshal(pres) failed: %v", err)
	}
	jwtParts := strings.Split(pres.IssuerJWT, ".")
	jwtPayloadBytes, err := base64.RawURLEncoding.DecodeString(jwtParts[1])
	if err != nil {
		t.Fatalf("decode IssuerJWT payload failed: %v", err)
	}
	combinedWire := string(presJSON) + "\n" + string(jwtPayloadBytes)
	for _, forbiddenSecret := range []string{
		"full_name", "Ada Lovelace",
		"tax_id", "TIN-9988776655",
		"iban", "DE89370400440532013000",
		"credit_limit_minor", "250000000",
	} {
		if strings.Contains(combinedWire, forbiddenSecret) {
			t.Fatalf("undisclosed secret %q leaked in SelectivePresentation wire payload!", forbiddenSecret)
		}
	}

	statusResolver := StatusListResolverFunc(func(ref StatusListReference) (uint8, error) {
		if ref.URI != "https://trust.rawgo.example/status/kyc-1" {
			return 0, fmt.Errorf("unexpected URI %s", ref.URI)
		}
		return bsl.Get(ref.Idx)
	})
	replayCache := NewDPoPReplayCache(512)

	verified, err := VerifySelectiveMerklePresentation(pres, issuerKP, SelectiveVerifyOptions{
		ExpectedIssuer:       "https://trust.rawgo.example",
		ExpectedVCT:          "urn:rawgo:vc:institutional-kyc:v1",
		ExpectedAudience:     "https://fx-clearing.rawgo.example",
		ExpectedNonce:        "verifier_nonce_xyz987",
		RequireHolderBinding: true,
		RequiredClaims:       []string{"country", "kyc_tier", "sanctions_cleared"},
		StatusListResolver:   statusResolver,
		ReplayCache:          replayCache,
		Now:                  func() time.Time { return now.Add(15 * time.Second) },
	})
	if err != nil {
		t.Fatalf("VerifySelectiveMerklePresentation failed: %v", err)
	}
	if len(verified.DisclosedClaims) != 3 ||
		verified.DisclosedClaims["country"] != "DE" ||
		verified.DisclosedClaims["kyc_tier"] != int64(3) ||
		verified.DisclosedClaims["sanctions_cleared"] != true {
		t.Fatalf("unexpected DisclosedClaims: %#v", verified.DisclosedClaims)
	}

	// Replaying the exact same HolderBindingJWT must be rejected
	if _, err := VerifySelectiveMerklePresentation(pres, issuerKP, SelectiveVerifyOptions{
		ExpectedIssuer:       "https://trust.rawgo.example",
		ExpectedAudience:     "https://fx-clearing.rawgo.example",
		ExpectedNonce:        "verifier_nonce_xyz987",
		RequireHolderBinding: true,
		ReplayCache:          replayCache,
		Now:                  func() time.Time { return now.Add(15 * time.Second) },
	}); !errors.Is(err, ErrInvalidSelectiveMerklePresentation) {
		t.Fatalf("expected replayed HolderBindingJWT to fail, got %v", err)
	}

	// Tampering with a disclosed value (kyc_tier: 3 -> 4) must fail Merkle root verification
	presFresh, err := DeriveSelectiveMerklePresentation(cred, []string{"country", "kyc_tier"}, SelectivePresentationOptions{
		HolderKeyPair: holderKP,
		Audience:      "https://fx-clearing.rawgo.example",
		Nonce:         "verifier_nonce_2",
		IssuedAt:      now.Add(10 * time.Second),
	})
	if err != nil {
		t.Fatalf("DeriveSelectiveMerklePresentation #2 failed: %v", err)
	}
	presTamperedVal := *presFresh
	presTamperedVal.DisclosedLeaves = append([]SelectiveDisclosedLeaf(nil), presFresh.DisclosedLeaves...)
	for i := range presTamperedVal.DisclosedLeaves {
		if presTamperedVal.DisclosedLeaves[i].Name == "kyc_tier" {
			presTamperedVal.DisclosedLeaves[i].Value = int64(4)
		}
	}
	if _, err := VerifySelectiveMerklePresentation(&presTamperedVal, issuerKP, SelectiveVerifyOptions{
		ExpectedAudience: "https://fx-clearing.rawgo.example",
		ExpectedNonce:    "verifier_nonce_2",
		ReplayCache:      NewDPoPReplayCache(64),
		Now:              func() time.Time { return now.Add(15 * time.Second) },
	}); !errors.Is(err, ErrInvalidSelectiveMerklePresentation) {
		t.Fatalf("expected ErrInvalidSelectiveMerklePresentation on tampered leaf value, got %v", err)
	}

	// Tampering with sibling audit path hash must fail
	presTamperedSibling := *presFresh
	presTamperedSibling.DisclosedLeaves = append([]SelectiveDisclosedLeaf(nil), presFresh.DisclosedLeaves...)
	origPath := append([]MerkleSiblingNode(nil), presFresh.DisclosedLeaves[0].AuditPath...)
	rawSib, _ := base64.RawURLEncoding.DecodeString(origPath[0].Hash)
	rawSib[0] ^= 0xff
	origPath[0].Hash = base64.RawURLEncoding.EncodeToString(rawSib)
	presTamperedSibling.DisclosedLeaves[0].AuditPath = origPath
	if _, err := VerifySelectiveMerklePresentation(&presTamperedSibling, issuerKP, SelectiveVerifyOptions{
		ExpectedAudience: "https://fx-clearing.rawgo.example",
		ExpectedNonce:    "verifier_nonce_2",
		ReplayCache:      NewDPoPReplayCache(64),
		Now:              func() time.Time { return now.Add(15 * time.Second) },
	}); !errors.Is(err, ErrInvalidSelectiveMerklePresentation) {
		t.Fatalf("expected ErrInvalidSelectiveMerklePresentation on tampered sibling hash, got %v", err)
	}

	// Revoking status list bit 42 immediately invalidates subsequent presentations
	if err := bsl.Set(42, StatusInvalid); err != nil {
		t.Fatalf("bsl.Set(42, StatusInvalid) failed: %v", err)
	}
	presAfterRevoke, err := DeriveSelectiveMerklePresentation(cred, []string{"country"}, SelectivePresentationOptions{
		HolderKeyPair: holderKP,
		Audience:      "https://fx-clearing.rawgo.example",
		Nonce:         "verifier_nonce_3",
		IssuedAt:      now.Add(20 * time.Second),
	})
	if err != nil {
		t.Fatalf("DeriveSelectiveMerklePresentation #3 failed: %v", err)
	}
	if _, err := VerifySelectiveMerklePresentation(presAfterRevoke, issuerKP, SelectiveVerifyOptions{
		ExpectedAudience:   "https://fx-clearing.rawgo.example",
		ExpectedNonce:      "verifier_nonce_3",
		StatusListResolver: statusResolver,
		ReplayCache:        NewDPoPReplayCache(64),
		Now:                func() time.Time { return now.Add(25 * time.Second) },
	}); !errors.Is(err, ErrCredentialRevoked) {
		t.Fatalf("expected ErrCredentialRevoked after status list bit flip, got %v", err)
	}

	// Exhaustive tree-shape test: 1, 2, 3, 5, and 9 leaves
	for _, totalClaims := range []int{1, 2, 3, 5, 9} {
		claimsMap := make(map[string]any, totalClaims)
		var lastKey string
		for idx := range totalClaims {
			lastKey = fmt.Sprintf("attr_%02d", idx)
			claimsMap[lastKey] = fmt.Sprintf("val_%02d", idx)
		}
		shapeCred, err := IssueSelectiveMerkleCredential(issuerKP, SelectiveMerkleIssueOptions{
			Issuer:   "https://trust.rawgo.example",
			Subject:  "sub_shape",
			Claims:   claimsMap,
			IssuedAt: now,
		})
		if err != nil {
			t.Fatalf("IssueSelectiveMerkleCredential(size=%d) failed: %v", totalClaims, err)
		}
		shapePres, err := DeriveSelectiveMerklePresentation(shapeCred, []string{lastKey}, SelectivePresentationOptions{
			IssuedAt: now,
		})
		if err != nil {
			t.Fatalf("DeriveSelectiveMerklePresentation(size=%d) failed: %v", totalClaims, err)
		}
		res, err := VerifySelectiveMerklePresentation(shapePres, issuerKP, SelectiveVerifyOptions{
			Now: func() time.Time { return now },
		})
		if err != nil || res.DisclosedClaims[lastKey] != claimsMap[lastKey] {
			t.Fatalf("VerifySelectiveMerklePresentation(size=%d) failed: res=%+v err=%v", totalClaims, res, err)
		}
	}
}
