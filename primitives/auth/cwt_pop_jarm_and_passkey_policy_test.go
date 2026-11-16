package auth

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func deterministicP256KeyFromLabel(label string) *ecdsa.PrivateKey {
	sum := sha256.Sum256([]byte(label))
	d := new(big.Int).SetBytes(sum[:])
	// Ensure 1 <= d < N-1.
	d.Mod(d, new(big.Int).Sub(p256OrderN, big.NewInt(2)))
	d.Add(d, big.NewInt(1))
	curve := elliptic.P256()
	x, y := curve.ScalarBaseMult(d.Bytes())
	return &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{
			Curve: curve,
			X:     x,
			Y:     y,
		},
		D: d,
	}
}

func deterministicEd25519KeyFromLabel(label string) ed25519.PrivateKey {
	sum := sha256.Sum256([]byte(label))
	return ed25519.NewKeyFromSeed(sum[:])
}

func buildTestAuthenticatorData(rpID string, flags byte, signCount uint32, aaguidHex string, cosePubKey []byte) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	var buf bytes.Buffer
	buf.Write(rpHash[:])
	buf.WriteByte(flags)
	var sc [4]byte
	binary.BigEndian.PutUint32(sc[:], signCount)
	buf.Write(sc[:])

	if (flags & AuthDataFlagAT) != 0 {
		cleanHex := strings.ReplaceAll(aaguidHex, "-", "")
		aaguidBytes, err := hex.DecodeString(cleanHex)
		if err != nil || len(aaguidBytes) != 16 {
			panic("invalid test aaguidHex")
		}
		buf.Write(aaguidBytes)
		credID := []byte("rawgo-wave10-cred-id")
		var cidLen [2]byte
		binary.BigEndian.PutUint16(cidLen[:], uint16(len(credID)))
		buf.Write(cidLen[:])
		buf.Write(credID)
		buf.Write(cosePubKey)
	}
	return buf.Bytes()
}

// ============================================================================
// 1. RFC 8949 Deterministic CBOR & RFC 8747 CWT-PoP Tests
// ============================================================================

func TestDeterministicCBORCanonicalMapSortingAndFloatShortestForm(t *testing.T) {
	// RFC 8949 §4.2.1 canonical map key sorting:
	// Encoded keys must appear in bytewise lexicographic order:
	//   10    -> 0x0a
	//   100   -> 0x18 0x64
	//   -1    -> 0x20
	//   "z"   -> 0x61 0x7a
	//   "aa"  -> 0x62 0x61 0x61
	//   false -> 0xf4
	m := &CBORMap{
		Entries: []CBORMapEntry{
			{Key: "aa", Value: int64(5)},
			{Key: false, Value: int64(6)},
			{Key: int64(-1), Value: int64(3)},
			{Key: int64(100), Value: int64(2)},
			{Key: "z", Value: int64(4)},
			{Key: int64(10), Value: int64(1)},
		},
	}
	encoded, err := EncodeDeterministicCBOR(m)
	if err != nil {
		t.Fatalf("EncodeDeterministicCBOR failed: %v", err)
	}
	expectedHex := "a6" +
		"0a01" + // 10: 1
		"186402" + // 100: 2
		"2003" + // -1: 3
		"617a04" + // "z": 4
		"62616105" + // "aa": 5
		"f406" // false: 6
	if gotHex := hex.EncodeToString(encoded); gotHex != expectedHex {
		t.Fatalf("canonical CBOR map hex mismatch:\n got: %s\nwant: %s", gotHex, expectedHex)
	}

	// Duplicate deterministic keys must fail closed.
	dup := &CBORMap{
		Entries: []CBORMapEntry{
			{Key: "dup", Value: 1},
			{Key: "dup", Value: 2},
		},
	}
	if _, err := EncodeDeterministicCBOR(dup); err == nil {
		t.Fatal("expected error for duplicate CBOR map key")
	}

	// Shortest IEEE 754 float16 encoding for 1.5 -> 0xf93e00 (RFC 8949 Appendix A).
	f16Bytes, err := EncodeDeterministicCBOR(1.5)
	if err != nil {
		t.Fatalf("EncodeDeterministicCBOR(1.5) failed: %v", err)
	}
	if hex.EncodeToString(f16Bytes) != "f93e00" {
		t.Fatalf("expected 1.5 -> f93e00, got %x", f16Bytes)
	}
}

func TestRFC8747CWTPoP_ES256AndEdDSA_EndToEndAndAdversarialRejection(t *testing.T) {
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)

	issuerEC := deterministicP256KeyFromLabel("rawgo-v0160-cwt-issuer-p256")
	holderEC := deterministicP256KeyFromLabel("rawgo-v0160-cwt-holder-p256")
	wrongHolderEC := deterministicP256KeyFromLabel("rawgo-v0160-cwt-attacker-p256")

	issuerEd := deterministicEd25519KeyFromLabel("rawgo-v0160-cwt-issuer-ed25519")
	holderEd := deterministicEd25519KeyFromLabel("rawgo-v0160-cwt-holder-ed25519")

	cases := []struct {
		name         string
		issuerSigner crypto.Signer
		issuerPub    crypto.PublicKey
		holderSigner crypto.Signer
		holderPub    crypto.PublicKey
		cnfMode      CWTConfirmationMode
		wrapTags     bool
		detachCWT    bool
	}{
		{
			name:         "ES256_EmbeddedCOSEKey_Untagged",
			issuerSigner: issuerEC,
			issuerPub:    &issuerEC.PublicKey,
			holderSigner: holderEC,
			holderPub:    &holderEC.PublicKey,
			cnfMode:      CWTConfirmationCOSEKey,
			wrapTags:     false,
		},
		{
			name:         "EdDSA_EmbeddedCOSEKey_Tagged61And18",
			issuerSigner: issuerEd,
			issuerPub:    issuerEd.Public(),
			holderSigner: holderEd,
			holderPub:    holderEd.Public(),
			cnfMode:      CWTConfirmationCOSEKey,
			wrapTags:     true,
		},
		{
			name:         "ES256_ThumbprintKIDConfirmation_DetachedCWT",
			issuerSigner: issuerEC,
			issuerPub:    &issuerEC.PublicKey,
			holderSigner: holderEC,
			holderPub:    &holderEC.PublicKey,
			cnfMode:      CWTConfirmationKeyID,
			wrapTags:     false,
			detachCWT:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issued, err := IssuePoPCWT(PoPCWTIssueOptions{
				Issuer:           "https://id.rawgo.dev",
				Subject:          "acct_alice_42",
				Audience:         "https://api.rawgo.dev",
				Scope:            "ledger:write profile:read",
				IssuedAt:         now,
				TTL:              10 * time.Minute,
				IssuerSigner:     tc.issuerSigner,
				IssuerKeyID:      "issuer-k1",
				HolderPublicKey:  tc.holderPub,
				ConfirmationMode: tc.cnfMode,
				WrapCBORTags:     tc.wrapTags,
			})
			if err != nil {
				t.Fatalf("IssuePoPCWT failed: %v", err)
			}

			pres, err := CreateCWTPoPPresentation(CWTPoPPresentationOptions{
				CWT:                  issued.Raw,
				HolderSigner:         tc.holderSigner,
				Audience:             "https://api.rawgo.dev",
				Nonce:                "srv-nonce-998877",
				HTTPMethod:           "POST",
				TargetURI:            "https://API.rawgo.dev/v1/settlements?trace=1#frag",
				IssuedAt:             now.Add(5 * time.Second),
				TTL:                  2 * time.Minute,
				DetachCWT:            tc.detachCWT,
				IncludeHolderCOSEKey: tc.cnfMode == CWTConfirmationKeyID,
			})
			if err != nil {
				t.Fatalf("CreateCWTPoPPresentation failed: %v", err)
			}
			if pres.TargetURI != "https://api.rawgo.dev/v1/settlements" {
				t.Fatalf("expected canonical URI without query/fragment, got %q", pres.TargetURI)
			}

			replayCache := NewCWTPoPReplayCache(128)
			verifyOpts := CWTPoPVerifyOptions{
				TrustedIssuerKeys:   []crypto.PublicKey{tc.issuerPub},
				ExpectedIssuer:      "https://id.rawgo.dev",
				ExpectedCWTAudience: "https://api.rawgo.dev",
				ExpectedAudience:    "https://api.rawgo.dev",
				ExpectedNonce:       "srv-nonce-998877",
				ExpectedHTTPMethod:  "POST",
				ExpectedTargetURI:   "https://api.rawgo.dev/v1/settlements",
				ReplayCache:         replayCache,
				Now:                 func() time.Time { return now.Add(10 * time.Second) },
			}
			if tc.detachCWT {
				verifyOpts.DetachedCWT = issued.Raw
			}

			verified, err := VerifyCWTPoPPresentation(pres.Raw, verifyOpts)
			if err != nil {
				t.Fatalf("VerifyCWTPoPPresentation failed: %v", err)
			}
			if verified.Subject != "acct_alice_42" || verified.Scope != "ledger:write profile:read" {
				t.Fatalf("unexpected verified claims: %+v", verified)
			}
			if verified.HolderKeyThumbprint != issued.HolderKeyThumbprint {
				t.Fatal("holder thumbprint mismatch")
			}

			// 1. Exact replay of captured presentation MUST fail with ErrCWTPoPReplay.
			if _, err := VerifyCWTPoPPresentation(pres.Raw, verifyOpts); !errors.Is(err, ErrCWTPoPReplay) {
				t.Fatalf("expected ErrCWTPoPReplay on replay, got %v", err)
			}

			// 2. Replaying the same server nonce with a fresh PoP cti for the same CWT MUST also fail with ErrCWTPoPReplay!
			presSameNonce, err := CreateCWTPoPPresentation(CWTPoPPresentationOptions{
				CWT:                  issued.Raw,
				HolderSigner:         tc.holderSigner,
				Audience:             "https://api.rawgo.dev",
				Nonce:                "srv-nonce-998877",
				HTTPMethod:           "POST",
				TargetURI:            "https://api.rawgo.dev/v1/settlements",
				IssuedAt:             now.Add(8 * time.Second),
				DetachCWT:            tc.detachCWT,
				IncludeHolderCOSEKey: tc.cnfMode == CWTConfirmationKeyID,
			})
			if err != nil {
				t.Fatalf("CreateCWTPoPPresentation (same nonce) failed: %v", err)
			}
			if _, err := VerifyCWTPoPPresentation(presSameNonce.Raw, verifyOpts); !errors.Is(err, ErrCWTPoPReplay) {
				t.Fatalf("expected ErrCWTPoPReplay on reused (cwt_cti, nonce), got %v", err)
			}

			// 3. Stolen CWT signed by wrong holder key MUST fail closed with ErrInvalidCWTPoP.
			stolenPres, err := CreateCWTPoPPresentation(CWTPoPPresentationOptions{
				CWT:                  issued.Raw,
				HolderSigner:         wrongHolderEC,
				Audience:             "https://api.rawgo.dev",
				Nonce:                "fresh-nonce-stolen",
				HTTPMethod:           "POST",
				TargetURI:            "https://api.rawgo.dev/v1/settlements",
				IssuedAt:             now.Add(8 * time.Second),
				DetachCWT:            tc.detachCWT,
				IncludeHolderCOSEKey: true,
			})
			if err != nil {
				t.Fatalf("CreateCWTPoPPresentation (stolen) failed: %v", err)
			}
			stolenOpts := verifyOpts
			stolenOpts.ExpectedNonce = "fresh-nonce-stolen"
			if _, err := VerifyCWTPoPPresentation(stolenPres.Raw, stolenOpts); !errors.Is(err, ErrInvalidCWTPoP) {
				t.Fatalf("expected ErrInvalidCWTPoP for wrong holder key, got %v", err)
			}

			// 4. Expired CWT MUST fail closed with ErrExpiredCWT.
			freshPresForExp, err := CreateCWTPoPPresentation(CWTPoPPresentationOptions{
				CWT:                  issued.Raw,
				HolderSigner:         tc.holderSigner,
				Audience:             "https://api.rawgo.dev",
				Nonce:                "fresh-nonce-exp",
				HTTPMethod:           "POST",
				TargetURI:            "https://api.rawgo.dev/v1/settlements",
				IssuedAt:             now.Add(15 * time.Minute),
				DetachCWT:            tc.detachCWT,
				IncludeHolderCOSEKey: tc.cnfMode == CWTConfirmationKeyID,
			})
			if err != nil {
				t.Fatalf("CreateCWTPoPPresentation (expired) failed: %v", err)
			}
			expOpts := verifyOpts
			expOpts.ExpectedNonce = "fresh-nonce-exp"
			expOpts.Now = func() time.Time { return now.Add(15 * time.Minute) }
			if _, err := VerifyCWTPoPPresentation(freshPresForExp.Raw, expOpts); !errors.Is(err, ErrExpiredCWT) {
				t.Fatalf("expected ErrExpiredCWT for expired CWT, got %v", err)
			}

			// 5. Mismatched audience / HTTP method / target URI MUST fail closed.
			freshPresBind, err := CreateCWTPoPPresentation(CWTPoPPresentationOptions{
				CWT:                  issued.Raw,
				HolderSigner:         tc.holderSigner,
				Audience:             "https://api.rawgo.dev",
				Nonce:                "fresh-nonce-bind",
				HTTPMethod:           "POST",
				TargetURI:            "https://api.rawgo.dev/v1/settlements",
				IssuedAt:             now.Add(6 * time.Second),
				DetachCWT:            tc.detachCWT,
				IncludeHolderCOSEKey: tc.cnfMode == CWTConfirmationKeyID,
			})
			if err != nil {
				t.Fatalf("CreateCWTPoPPresentation (bind) failed: %v", err)
			}

			badAudOpts := verifyOpts
			badAudOpts.ReplayCache = nil
			badAudOpts.ExpectedNonce = "fresh-nonce-bind"
			badAudOpts.ExpectedAudience = "https://other.rawgo.dev"
			if _, err := VerifyCWTPoPPresentation(freshPresBind.Raw, badAudOpts); !errors.Is(err, ErrInvalidCWTPoP) {
				t.Fatalf("expected ErrInvalidCWTPoP on audience mismatch, got %v", err)
			}

			badURIOpts := verifyOpts
			badURIOpts.ReplayCache = nil
			badURIOpts.ExpectedNonce = "fresh-nonce-bind"
			badURIOpts.ExpectedTargetURI = "https://api.rawgo.dev/v1/admin/delete"
			if _, err := VerifyCWTPoPPresentation(freshPresBind.Raw, badURIOpts); !errors.Is(err, ErrInvalidCWTPoP) {
				t.Fatalf("expected ErrInvalidCWTPoP on URI mismatch, got %v", err)
			}

			badMethodOpts := verifyOpts
			badMethodOpts.ReplayCache = nil
			badMethodOpts.ExpectedNonce = "fresh-nonce-bind"
			badMethodOpts.ExpectedHTTPMethod = "DELETE"
			if _, err := VerifyCWTPoPPresentation(freshPresBind.Raw, badMethodOpts); !errors.Is(err, ErrInvalidCWTPoP) {
				t.Fatalf("expected ErrInvalidCWTPoP on HTTP method mismatch, got %v", err)
			}
		})
	}
}

func TestCWTPoPReplayCacheConcurrentRaceSafety(t *testing.T) {
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	issuerEd := deterministicEd25519KeyFromLabel("race-issuer")
	holderEd := deterministicEd25519KeyFromLabel("race-holder")

	issued, err := IssuePoPCWT(PoPCWTIssueOptions{
		Issuer:          "https://id.rawgo.dev",
		Subject:         "acct_race",
		IssuedAt:        now,
		IssuerSigner:    issuerEd,
		HolderPublicKey: holderEd.Public(),
	})
	if err != nil {
		t.Fatalf("IssuePoPCWT: %v", err)
	}
	pres, err := CreateCWTPoPPresentation(CWTPoPPresentationOptions{
		CWT:          issued.Raw,
		HolderSigner: holderEd,
		Audience:     "https://api.rawgo.dev",
		Nonce:        "race-nonce-1",
		HTTPMethod:   "GET",
		TargetURI:    "https://api.rawgo.dev/v1/me",
		IssuedAt:     now,
	})
	if err != nil {
		t.Fatalf("CreateCWTPoPPresentation: %v", err)
	}

	cache := NewCWTPoPReplayCache(64)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, vErr := VerifyCWTPoPPresentation(pres.Raw, CWTPoPVerifyOptions{
				TrustedIssuerKeys:  []crypto.PublicKey{issuerEd.Public()},
				ExpectedIssuer:     "https://id.rawgo.dev",
				ExpectedAudience:   "https://api.rawgo.dev",
				ExpectedNonce:      "race-nonce-1",
				ExpectedHTTPMethod: "GET",
				ExpectedTargetURI:  "https://api.rawgo.dev/v1/me",
				ReplayCache:        cache,
				Now:                func() time.Time { return now.Add(time.Second) },
			})
			if vErr == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := wins.Load(); got != 1 {
		t.Fatalf("expected exactly 1 concurrent verification to win single-use replay check, got %d", got)
	}
}

// ============================================================================
// 2. OAuth 2.0 / FAPI 2.0 JARM Tests
// ============================================================================

func TestOAuth2JARM_AllResponseModesErrorSigningCSRFAndReplay(t *testing.T) {
	now := time.Date(2026, 11, 16, 11, 0, 0, 0, time.UTC)
	asEC := deterministicP256KeyFromLabel("rawgo-v0160-jarm-as-p256")
	asEd := deterministicEd25519KeyFromLabel("rawgo-v0160-jarm-as-ed25519")

	modes := []struct {
		mode          string
		respType      string
		effectiveMode string
		signer        crypto.Signer
		pub           crypto.PublicKey
	}{
		{"query.jwt", "code", JARMResponseModeQueryJWT, asEC, &asEC.PublicKey},
		{"fragment.jwt", "code", JARMResponseModeFragmentJWT, asEd, asEd.Public()},
		{"form_post.jwt", "code", JARMResponseModeFormPostJWT, asEC, &asEC.PublicKey},
		{"jwt", "code", JARMResponseModeQueryJWT, asEd, asEd.Public()},
		{"jwt", "code id_token", JARMResponseModeFragmentJWT, asEC, &asEC.PublicKey},
	}

	for _, tc := range modes {
		t.Run(tc.mode+"_"+tc.respType, func(t *testing.T) {
			issued, err := IssueJARMAuthorizationResponse(JARMIssueOptions{
				Issuer:       "https://auth.rawgo.dev",
				ClientID:     "fapi-client-01",
				RedirectURI:  "https://rp.example.org/cb?existing=1",
				ResponseMode: tc.mode,
				ResponseType: tc.respType,
				State:        "csrf-state-xyz",
				Code:         "ac_live_987654321",
				Scope:        "openid payments",
				IssuedAt:     now,
				TTL:          5 * time.Minute,
				Signer:       tc.signer,
				KeyID:        "as-jarm-k1",
			})
			if err != nil {
				t.Fatalf("IssueJARMAuthorizationResponse failed: %v", err)
			}
			if issued.EffectiveMode != tc.effectiveMode {
				t.Fatalf("expected EffectiveMode=%q, got %q", tc.effectiveMode, issued.EffectiveMode)
			}

			// Verify HTTP writer & token extraction across modes.
			rec := httptest.NewRecorder()
			if err := issued.WriteHTTP(rec); err != nil {
				t.Fatalf("WriteHTTP failed: %v", err)
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("expected Cache-Control: no-store")
			}

			var extractedJWT string
			if tc.effectiveMode == JARMResponseModeFormPostJWT {
				if rec.Code != http.StatusOK || !strings.Contains(issued.FormPostHTML, "name=\"response\"") {
					t.Fatalf("unexpected form_post.jwt HTTP response: code=%d", rec.Code)
				}
				extractedJWT = issued.ResponseJWT
			} else {
				if rec.Code != http.StatusFound {
					t.Fatalf("expected 302 Found, got %d", rec.Code)
				}
				tok, gotMode, err := ExtractJARMResponseToken(issued.RedirectURL, tc.effectiveMode)
				if err != nil || gotMode != tc.effectiveMode || tok != issued.ResponseJWT {
					t.Fatalf("ExtractJARMResponseToken mismatch: mode=%q err=%v", gotMode, err)
				}
				extractedJWT = tok
			}

			jarmCache := NewJARMReplayCache(128)
			vOpts := JARMVerifyOptions{
				TrustedIssuerKeys: []crypto.PublicKey{tc.pub},
				ExpectedIssuer:    "https://auth.rawgo.dev",
				ExpectedClientID:  "fapi-client-01",
				ExpectedState:     "csrf-state-xyz",
				ReplayCache:       jarmCache,
				Now:               func() time.Time { return now.Add(15 * time.Second) },
			}

			verified, err := VerifyJARMAuthorizationResponse(extractedJWT, vOpts)
			if err != nil {
				t.Fatalf("VerifyJARMAuthorizationResponse failed: %v", err)
			}
			code, err := verified.RequireCode()
			if err != nil || code != "ac_live_987654321" {
				t.Fatalf("RequireCode mismatch: code=%q err=%v", code, err)
			}

			// Single-use `jti` replay MUST fail with ErrJARMReplay!
			if _, err := VerifyJARMAuthorizationResponse(extractedJWT, vOpts); !errors.Is(err, ErrJARMReplay) {
				t.Fatalf("expected ErrJARMReplay on second redemption, got %v", err)
			}

			// Wrong `state` MUST fail with ErrJARMStateMismatch!
			badStateOpts := vOpts
			badStateOpts.ReplayCache = nil
			badStateOpts.ExpectedState = "wrong-csrf-state"
			if _, err := VerifyJARMAuthorizationResponse(extractedJWT, badStateOpts); !errors.Is(err, ErrJARMStateMismatch) {
				t.Fatalf("expected ErrJARMStateMismatch, got %v", err)
			}

			// Wrong `client_id` audience MUST fail with ErrInvalidJARMResponse!
			badAudOpts := vOpts
			badAudOpts.ReplayCache = nil
			badAudOpts.ExpectedClientID = "other-client"
			if _, err := VerifyJARMAuthorizationResponse(extractedJWT, badAudOpts); !errors.Is(err, ErrInvalidJARMResponse) {
				t.Fatalf("expected ErrInvalidJARMResponse on aud mismatch, got %v", err)
			}
		})
	}

	// Signed OAuth error response (`access_denied`) & XSS scheme rejection.
	errResp, err := IssueJARMAuthorizationResponse(JARMIssueOptions{
		Issuer:           "https://auth.rawgo.dev",
		ClientID:         "fapi-client-01",
		RedirectURI:      "https://rp.example.org/cb",
		ResponseMode:     JARMResponseModeFormPostJWT,
		State:            "state-err-1",
		Error:            "access_denied",
		ErrorDescription: "User declined payment consent",
		IssuedAt:         now,
		Signer:           asEd,
	})
	if err != nil {
		t.Fatalf("IssueJARMAuthorizationResponse(error) failed: %v", err)
	}
	vErrResp, err := VerifyJARMAuthorizationResponse(errResp.ResponseJWT, JARMVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{asEd.Public()},
		ExpectedIssuer:    "https://auth.rawgo.dev",
		ExpectedClientID:  "fapi-client-01",
		ExpectedState:     "state-err-1",
		Now:               func() time.Time { return now.Add(5 * time.Second) },
	})
	if err != nil || !vErrResp.IsError() {
		t.Fatalf("expected authenticated OAuth error JARM verification, got err=%v", err)
	}
	if _, err := vErrResp.RequireCode(); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected RequireCode() to unwrap ErrAccessDenied, got %v", err)
	}

	// Reject javascript: XSS redirect_uri!
	if _, err := IssueJARMAuthorizationResponse(JARMIssueOptions{
		Issuer:       "https://auth.rawgo.dev",
		ClientID:     "fapi-client-01",
		RedirectURI:  "javascript:alert(1)",
		ResponseMode: JARMResponseModeFormPostJWT,
		Code:         "c1",
		Signer:       asEd,
	}); !errors.Is(err, ErrInvalidJARMResponse) {
		t.Fatalf("expected javascript: redirect_uri rejection, got %v", err)
	}
}

// ============================================================================
// 3. WebAuthn / FIDO2 Synced vs. Hardware-Bound Passkey Policy Engine Tests
// ============================================================================

func TestEvaluatePasskeyAuthenticatorPolicy_TiersAAGUIDAndCloneDetection(t *testing.T) {
	const (
		icloudAAGUID  = "fbfc3007-154e-4ecc-8c0b-6e020557d7bd"
		yubikeyAAGUID = "2fc0579f-8113-47ea-b116-bb5a8db9202a"
		bannedAAGUID  = "deadbeef-dead-beef-dead-beef00000001"
	)

	// 1. Multi-device synced passkey (UP=1, UV=1, BE=1, BS=1, signCount=0) -> ALLOWED in TierConsumerPasskey,
	//    DENIED in TierHighAssuranceHardwareBound!
	syncedFlags := AuthDataFlagUP | AuthDataFlagUV | AuthDataFlagBE | AuthDataFlagBS
	syncedAuthData := buildTestAuthenticatorData("app.rawgo.dev", syncedFlags, 0, "", nil)
	storedSynced := &PasskeyRecord{
		CredentialID:   "cred_icloud_1",
		AAGUID:         icloudAAGUID,
		SignCount:      0,
		BackupEligible: true,
		BackupState:    true,
	}

	consumerDec, err := EvaluatePasskeyAuthenticatorPolicy(
		PasskeyPolicyEvaluationInput{
			AuthenticatorData: syncedAuthData,
			StoredCredential:  storedSynced,
		},
		PasskeyAuthenticatorPolicy{
			Tier:         TierConsumerPasskey,
			ExpectedRPID: "app.rawgo.dev",
		},
	)
	if err != nil || !consumerDec.Allowed || !consumerDec.IsSyncedPasskey || !consumerDec.IsBackedUp || consumerDec.CounterMode != "synced_zero" {
		t.Fatalf("expected TierConsumerPasskey to allow synced passkey (0->0), got dec=%+v err=%v", consumerDec, err)
	}
	if consumerDec.AuthenticatorName != "iCloud Keychain" {
		t.Fatalf("expected AuthenticatorName=iCloud Keychain, got %q", consumerDec.AuthenticatorName)
	}

	if _, err := EvaluatePasskeyAuthenticatorPolicy(
		PasskeyPolicyEvaluationInput{
			AuthenticatorData: syncedAuthData,
			StoredCredential:  storedSynced,
		},
		PasskeyAuthenticatorPolicy{
			Tier: TierHighAssuranceHardwareBound,
		},
	); !errors.Is(err, ErrPasskeySyncedCredentialDisallowed) {
		t.Fatalf("expected TierHighAssuranceHardwareBound to reject synced BE=1 passkey, got %v", err)
	}

	// 2. Hardware security key (UP=1, UV=1, BE=0, BS=0, signCount 41 -> 42, YubiKey 5 AAGUID) -> ALLOWED in TierHighAssuranceHardwareBound!
	hwFlags := AuthDataFlagUP | AuthDataFlagUV
	hwAuthData42 := buildTestAuthenticatorData("app.rawgo.dev", hwFlags, 42, "", nil)
	storedHW := &PasskeyRecord{
		CredentialID:   "cred_yubi_1",
		AAGUID:         yubikeyAAGUID,
		SignCount:      41,
		BackupEligible: false,
		BackupState:    false,
	}

	hwDec, err := EvaluatePasskeyAuthenticatorPolicy(
		PasskeyPolicyEvaluationInput{
			AuthenticatorData: hwAuthData42,
			StoredCredential:  storedHW,
		},
		PasskeyAuthenticatorPolicy{
			Tier:           TierHighAssuranceHardwareBound,
			AllowedAAGUIDs: []string{yubikeyAAGUID},
			ExpectedRPID:   "app.rawgo.dev",
		},
	)
	if err != nil || !hwDec.Allowed || !hwDec.IsHardwareBound || hwDec.AssuranceACR != ACRPhishingResistantHardware {
		t.Fatalf("expected hardware key to pass TierHighAssuranceHardwareBound, got dec=%+v err=%v", hwDec, err)
	}

	// 3. Hardware key reporting signCount == 0 -> ALLOWED in TierConsumerPasskey (when prev=0), DENIED in TierHighAssuranceHardwareBound!
	hwZeroAuthData := buildTestAuthenticatorData("app.rawgo.dev", hwFlags, 0, "", nil)
	if _, err := EvaluatePasskeyAuthenticatorPolicy(
		PasskeyPolicyEvaluationInput{
			AuthenticatorData: hwZeroAuthData,
			PreviousSignCount: 0,
			AAGUID:            yubikeyAAGUID,
		},
		PasskeyAuthenticatorPolicy{
			Tier: TierHighAssuranceHardwareBound,
		},
	); !errors.Is(err, ErrPasskeyMonotonicCounterRequired) {
		t.Fatalf("expected ErrPasskeyMonotonicCounterRequired for signCount=0 in hardware-bound tier, got %v", err)
	}

	// 4. Clone counter stagnation (41 -> 41) or regression (41 -> 39 or 41 -> 0) MUST fail with ErrPasskeyClonedOrReplayed even in TierConsumerPasskey!
	for _, regressed := range []uint32{41, 39, 0} {
		clonedAuthData := buildTestAuthenticatorData("app.rawgo.dev", hwFlags, regressed, "", nil)
		if _, err := EvaluatePasskeyAuthenticatorPolicy(
			PasskeyPolicyEvaluationInput{
				AuthenticatorData: clonedAuthData,
				StoredCredential:  storedHW,
			},
			PasskeyAuthenticatorPolicy{
				Tier: TierConsumerPasskey,
			},
		); !errors.Is(err, ErrPasskeyClonedOrReplayed) {
			t.Fatalf("expected ErrPasskeyClonedOrReplayed for signCount 41 -> %d, got %v", regressed, err)
		}
	}

	// 5. Illegal WebAuthn flag state: BE=0, BS=1 MUST fail with ErrPasskeyInvalidAuthenticatorFlags!
	illegalFlagsData := buildTestAuthenticatorData("app.rawgo.dev", AuthDataFlagUP|AuthDataFlagUV|AuthDataFlagBS, 1, "", nil)
	if _, err := EvaluatePasskeyAuthenticatorPolicy(
		PasskeyPolicyEvaluationInput{AuthenticatorData: illegalFlagsData},
		PasskeyAuthenticatorPolicy{Tier: TierConsumerPasskey},
	); !errors.Is(err, ErrPasskeyInvalidAuthenticatorFlags) {
		t.Fatalf("expected ErrPasskeyInvalidAuthenticatorFlags for BE=0, BS=1, got %v", err)
	}

	// 6. BE mutation (registered BE=0 hardware credential later asserting BE=1) MUST fail closed!
	mutatedBEData := buildTestAuthenticatorData("app.rawgo.dev", AuthDataFlagUP|AuthDataFlagUV|AuthDataFlagBE, 43, "", nil)
	if _, err := EvaluatePasskeyAuthenticatorPolicy(
		PasskeyPolicyEvaluationInput{
			AuthenticatorData: mutatedBEData,
			StoredCredential:  storedHW, // registered with BackupEligible: false!
		},
		PasskeyAuthenticatorPolicy{Tier: TierConsumerPasskey},
	); !errors.Is(err, ErrPasskeyInvalidAuthenticatorFlags) {
		t.Fatalf("expected BE mutation rejection, got %v", err)
	}

	// 7. Missing UV (UV=0) & AAGUID denylist/allowlist enforcement!
	noUVData := buildTestAuthenticatorData("app.rawgo.dev", AuthDataFlagUP, 43, "", nil)
	if _, err := EvaluatePasskeyAuthenticatorPolicy(
		PasskeyPolicyEvaluationInput{AuthenticatorData: noUVData, StoredCredential: storedHW},
		PasskeyAuthenticatorPolicy{Tier: TierConsumerPasskey},
	); !errors.Is(err, ErrPasskeyUserVerificationRequired) {
		t.Fatalf("expected ErrPasskeyUserVerificationRequired for UV=0, got %v", err)
	}

	if _, err := EvaluatePasskeyAuthenticatorPolicy(
		PasskeyPolicyEvaluationInput{
			AuthenticatorData: hwAuthData42,
			PreviousSignCount: 41,
			AAGUID:            bannedAAGUID,
		},
		PasskeyAuthenticatorPolicy{
			Tier:          TierConsumerPasskey,
			DeniedAAGUIDs: []string{bannedAAGUID},
		},
	); !errors.Is(err, ErrPasskeyAAGUIDDisallowed) {
		t.Fatalf("expected ErrPasskeyAAGUIDDisallowed for denylisted AAGUID, got %v", err)
	}
}

// ============================================================================
// 4. Cross-Language Golden Wire Vectors (Go v0.16.0 <-> @rawgo/frontend 1.15.0)
// ============================================================================

func TestCrossLanguageGoldenVectorsV0160(t *testing.T) {
	issuerEC := deterministicP256KeyFromLabel("rawgo-wave10-golden-issuer-p256")
	holderEC := deterministicP256KeyFromLabel("rawgo-wave10-golden-holder-p256")

	thumb, err := ComputeCOSEKeyThumbprint(&holderEC.PublicKey)
	if err != nil {
		t.Fatalf("ComputeCOSEKeyThumbprint: %v", err)
	}
	fixedNow := time.Unix(1763289000, 0).UTC()
	fixedCTI := []byte("wave10-cwt-cti01")

	issuedCWT, err := IssuePoPCWT(PoPCWTIssueOptions{
		Issuer:           "https://id.rawgo.dev",
		Subject:          "user_wave10",
		Audience:         "https://api.rawgo.dev",
		Scope:            "vault:read",
		CTI:              fixedCTI,
		IssuedAt:         fixedNow,
		ExpiresAt:        time.Unix(4102444800, 0).UTC(), // 2100-01-01T00:00:00Z so vector never expires in JS tests
		IssuerSigner:     issuerEC,
		IssuerKeyID:      "wave10-issuer-ec1",
		HolderPublicKey:  &holderEC.PublicKey,
		ConfirmationMode: CWTConfirmationCOSEKey,
	})
	if err != nil {
		t.Fatalf("IssuePoPCWT golden: %v", err)
	}

	jarmEd := deterministicEd25519KeyFromLabel("rawgo-wave10-golden-jarm-ed25519")
	jarmResp, err := IssueJARMAuthorizationResponse(JARMIssueOptions{
		Issuer:       "https://auth.rawgo.dev",
		ClientID:     "rawgo-spa-client",
		RedirectURI:  "https://app.rawgo.dev/oauth/callback",
		ResponseMode: JARMResponseModeQueryJWT,
		State:        "state-wave10-golden",
		Code:         "code_wave10_golden_xyz",
		Scope:        "openid profile",
		JTI:          "jti-wave10-golden-01",
		IssuedAt:     fixedNow,
		TTL:          10 * time.Minute,
		Signer:       jarmEd,
		KeyID:        "wave10-jarm-ed1",
	})
	if err != nil {
		t.Fatalf("IssueJARMAuthorizationResponse golden: %v", err)
	}

	var ix, iy, hx, hy [32]byte
	issuerEC.PublicKey.X.FillBytes(ix[:])
	issuerEC.PublicKey.Y.FillBytes(iy[:])
	holderEC.PublicKey.X.FillBytes(hx[:])
	holderEC.PublicKey.Y.FillBytes(hy[:])
	var hd [32]byte
	holderEC.D.FillBytes(hd[:])

	t.Logf("GOLDEN_HOLDER_THUMBPRINT_HEX=%x", thumb)
	t.Logf("GOLDEN_ISSUER_X_B64U=%s", base64.RawURLEncoding.EncodeToString(ix[:]))
	t.Logf("GOLDEN_ISSUER_Y_B64U=%s", base64.RawURLEncoding.EncodeToString(iy[:]))
	t.Logf("GOLDEN_HOLDER_X_B64U=%s", base64.RawURLEncoding.EncodeToString(hx[:]))
	t.Logf("GOLDEN_HOLDER_Y_B64U=%s", base64.RawURLEncoding.EncodeToString(hy[:]))
	t.Logf("GOLDEN_HOLDER_D_B64U=%s", base64.RawURLEncoding.EncodeToString(hd[:]))
	t.Logf("GOLDEN_CWT_B64U=%s", issuedCWT.Base64URL)
	t.Logf("GOLDEN_JARM_ED25519_X_B64U=%s", base64.RawURLEncoding.EncodeToString(jarmEd.Public().(ed25519.PublicKey)))
	t.Logf("GOLDEN_JARM_JWT=%s", jarmResp.ResponseJWT)
}

// ============================================================================
// 5. Benchmarks
// ============================================================================

func BenchmarkIssueAndVerifyCWTPoPEdDSA(b *testing.B) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	issuerEd := deterministicEd25519KeyFromLabel("bench-cwt-issuer")
	holderEd := deterministicEd25519KeyFromLabel("bench-cwt-holder")

	issued, err := IssuePoPCWT(PoPCWTIssueOptions{
		Issuer:          "https://id.rawgo.dev",
		Subject:         "bench-sub",
		Audience:        "https://api.rawgo.dev",
		IssuedAt:        now,
		IssuerSigner:    issuerEd,
		HolderPublicKey: holderEd.Public(),
	})
	if err != nil {
		b.Fatal(err)
	}
	vOpts := CWTPoPVerifyOptions{
		TrustedIssuerKeys:  []crypto.PublicKey{issuerEd.Public()},
		ExpectedIssuer:     "https://id.rawgo.dev",
		ExpectedAudience:   "https://api.rawgo.dev",
		ExpectedHTTPMethod: "POST",
		ExpectedTargetURI:  "https://api.rawgo.dev/v1/tx",
		Now:                func() time.Time { return now.Add(time.Second) },
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var cti [16]byte
		binary.BigEndian.PutUint64(cti[8:], uint64(i+1))
		pres, err := CreateCWTPoPPresentation(CWTPoPPresentationOptions{
			CWT:          issued.Raw,
			HolderSigner: holderEd,
			Audience:     "https://api.rawgo.dev",
			HTTPMethod:   "POST",
			TargetURI:    "https://api.rawgo.dev/v1/tx",
			CTI:          cti[:],
			IssuedAt:     now,
		})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := VerifyCWTPoPPresentation(pres.Raw, vOpts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkIssueAndVerifyJARMResponseES256(b *testing.B) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	asEC, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	vOpts := JARMVerifyOptions{
		TrustedIssuerKeys: []crypto.PublicKey{&asEC.PublicKey},
		ExpectedIssuer:    "https://auth.rawgo.dev",
		ExpectedClientID:  "bench-client",
		ExpectedState:     "bench-state",
		Now:               func() time.Time { return now.Add(time.Second) },
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := IssueJARMAuthorizationResponse(JARMIssueOptions{
			Issuer:       "https://auth.rawgo.dev",
			ClientID:     "bench-client",
			RedirectURI:  "https://rp.rawgo.dev/cb",
			ResponseMode: JARMResponseModeQueryJWT,
			State:        "bench-state",
			Code:         "bench-code-123",
			JTI:          "bench-jti",
			IssuedAt:     now,
			Signer:       asEC,
		})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := VerifyJARMAuthorizationResponse(resp.ResponseJWT, vOpts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEvaluatePasskeyAuthenticatorPolicy(b *testing.B) {
	authData := buildTestAuthenticatorData("app.rawgo.dev", AuthDataFlagUP|AuthDataFlagUV, 105, "", nil)
	stored := &PasskeyRecord{
		CredentialID:   "cred_bench",
		AAGUID:         "2fc0579f-8113-47ea-b116-bb5a8db9202a",
		SignCount:      104,
		BackupEligible: false,
	}
	policy := PasskeyAuthenticatorPolicy{
		Tier:           TierHighAssuranceHardwareBound,
		AllowedAAGUIDs: []string{"2fc0579f-8113-47ea-b116-bb5a8db9202a"},
		ExpectedRPID:   "app.rawgo.dev",
	}
	input := PasskeyPolicyEvaluationInput{
		AuthenticatorData: authData,
		StoredCredential:  stored,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := EvaluatePasskeyAuthenticatorPolicy(input, policy); err != nil {
			b.Fatal(err)
		}
	}
}
