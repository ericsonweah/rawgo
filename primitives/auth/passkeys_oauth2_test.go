package auth_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
)

func buildECDSACOSEKey(t *testing.T, pub *ecdsa.PublicKey) []byte {
	t.Helper()
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	pub.X.FillBytes(xBytes)
	pub.Y.FillBytes(yBytes)
	raw, err := auth.EncodeCBOR(map[int64]any{
		1:  int64(2),               // kty: EC2
		3:  auth.COSEAlgES256,      // alg: -7
		-1: int64(1),               // crv: P-256
		-2: xBytes,                 // x
		-3: yBytes,                 // y
	})
	if err != nil {
		t.Fatalf("EncodeCBOR ECDSA COSE_Key: %v", err)
	}
	return raw
}

func buildEd25519COSEKey(t *testing.T, pub ed25519.PublicKey) []byte {
	t.Helper()
	raw, err := auth.EncodeCBOR(map[int64]any{
		1:  int64(1),               // kty: OKP
		3:  auth.COSEAlgEdDSA,      // alg: -8
		-1: int64(6),               // crv: Ed25519
		-2: []byte(pub),            // x
	})
	if err != nil {
		t.Fatalf("EncodeCBOR Ed25519 COSE_Key: %v", err)
	}
	return raw
}

func buildRSACOSEKey(t *testing.T, pub *rsa.PublicKey) []byte {
	t.Helper()
	eBig := big.NewInt(int64(pub.E))
	raw, err := auth.EncodeCBOR(map[int64]any{
		1:  int64(3),               // kty: RSA
		3:  auth.COSEAlgRS256,      // alg: -257
		-1: pub.N.Bytes(),          // n
		-2: eBig.Bytes(),           // e
	})
	if err != nil {
		t.Fatalf("EncodeCBOR RSA COSE_Key: %v", err)
	}
	return raw
}

func buildAuthDataBytes(rpID string, flags byte, signCount uint32, aaguidHex string, credID, coseKey []byte) []byte {
	var buf bytes.Buffer
	rpHash := sha256.Sum256([]byte(rpID))
	buf.Write(rpHash[:])
	buf.WriteByte(flags)
	var sc [4]byte
	binary.BigEndian.PutUint32(sc[:], signCount)
	buf.Write(sc[:])
	if (flags & auth.AuthDataFlagAT) != 0 {
		cleanHex := strings.ReplaceAll(aaguidHex, "-", "")
		aaguidBytes, _ := hex.DecodeString(cleanHex)
		if len(aaguidBytes) != 16 {
			aaguidBytes = make([]byte, 16)
		}
		buf.Write(aaguidBytes)
		var cl [2]byte
		binary.BigEndian.PutUint16(cl[:], uint16(len(credID)))
		buf.Write(cl[:])
		buf.Write(credID)
		buf.Write(coseKey)
	}
	return buf.Bytes()
}

func TestCBORDecoderBoundsAndMalformedInputs(t *testing.T) {
	// 1. Indefinite-length array (0x9f ... 0xff) must be rejected.
	if _, err := auth.DecodeCBOR([]byte{0x9f, 0x01, 0xff}); !errors.Is(err, auth.ErrPasskeyInvalidAttestation) {
		t.Fatalf("expected ErrPasskeyInvalidAttestation on indefinite CBOR array, got %v", err)
	}
	// 2. Trailing bytes must be rejected by DecodeCBOR.
	valid, err := auth.EncodeCBOR(map[string]any{"fmt": "none"})
	if err != nil {
		t.Fatalf("EncodeCBOR: %v", err)
	}
	if _, err := auth.DecodeCBOR(append(bytes.Clone(valid), 0x00)); !errors.Is(err, auth.ErrPasskeyInvalidAttestation) {
		t.Fatalf("expected trailing bytes rejection, got %v", err)
	}
	// 3. Unhashable byte-string map keys must NEVER panic and must reject duplicate keys.
	// 0xa2 (map of 2), 0x42 0xaa 0xbb (bstr key), 0x01, 0x42 0xaa 0xbb (duplicate bstr key), 0x02
	dupMap := []byte{0xa2, 0x42, 0xaa, 0xbb, 0x01, 0x42, 0xaa, 0xbb, 0x02}
	if _, err := auth.DecodeCBOR(dupMap); !errors.Is(err, auth.ErrPasskeyInvalidAttestation) {
		t.Fatalf("expected duplicate CBOR key rejection, got %v", err)
	}
	// 4. Invalid backup flags (BE=0, BS=1) must be rejected in ParseAuthenticatorData.
	badAuthData := buildAuthDataBytes("localhost", auth.AuthDataFlagUP|auth.AuthDataFlagBS, 0, "", nil, nil)
	if _, err := auth.ParseAuthenticatorData(badAuthData); !errors.Is(err, auth.ErrPasskeyInvalidAttestation) {
		t.Fatalf("expected invalid BE=0/BS=1 rejection, got %v", err)
	}
	// 5. Invalid P-256 curve point (off-curve X/Y) must be rejected.
	badEC, _ := auth.EncodeCBOR(map[int64]any{
		1:  int64(2),
		3:  auth.COSEAlgES256,
		-1: int64(1),
		-2: bytes.Repeat([]byte{0x11}, 32),
		-3: bytes.Repeat([]byte{0x22}, 32),
	})
	if _, err := auth.ParseCOSEPublicKey(badEC); !errors.Is(err, auth.ErrPasskeyInvalidAttestation) {
		t.Fatalf("expected off-curve P-256 key rejection, got %v", err)
	}
}

func TestCOSEAlgorithmsAndPackedX5CAttestation(t *testing.T) {
	payload := []byte("authenticator-data-and-client-data-hash")

	// EdDSA (Ed25519)
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	edCOSE := buildEd25519COSEKey(t, edPub)
	parsedEd, err := auth.ParseCOSEPublicKey(edCOSE)
	if err != nil {
		t.Fatalf("ParseCOSEPublicKey EdDSA: %v", err)
	}
	edSig := ed25519.Sign(edPriv, payload)
	if err := parsedEd.Verify(payload, edSig); err != nil {
		t.Fatalf("EdDSA Verify failed: %v", err)
	}

	// RS256 (RSA 2048)
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	rsaCOSE := buildRSACOSEKey(t, &rsaPriv.PublicKey)
	parsedRSA, err := auth.ParseCOSEPublicKey(rsaCOSE)
	if err != nil {
		t.Fatalf("ParseCOSEPublicKey RS256: %v", err)
	}
	digest := sha256.Sum256(payload)
	rsaSig, err := rsa.SignPKCS1v15(rand.Reader, rsaPriv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("rsa.SignPKCS1v15: %v", err)
	}
	if err := parsedRSA.Verify(payload, rsaSig); err != nil {
		t.Fatalf("RS256 Verify failed: %v", err)
	}

	// Packed x5c attestation with ES256 certificate
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: "Test Authenticator Attestation"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	certDER, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &ecPriv.PublicKey, ecPriv)
	if err != nil {
		t.Fatalf("x509.CreateCertificate: %v", err)
	}
	coseBytes := buildECDSACOSEKey(t, &ecPriv.PublicKey)
	authData := buildAuthDataBytes(
		"example.com",
		auth.AuthDataFlagUP|auth.AuthDataFlagUV|auth.AuthDataFlagAT,
		1,
		"2fc0579f-8113-47ea-b116-bb5a8db9202a",
		[]byte("yubikey-cred-1"),
		coseBytes,
	)
	cdHash := sha256.Sum256([]byte(`{"type":"webauthn.create"}`))
	signed := append(bytes.Clone(authData), cdHash[:]...)
	signedSum := sha256.Sum256(signed)
	attSig, err := ecdsa.SignASN1(rand.Reader, ecPriv, signedSum[:])
	if err != nil {
		t.Fatalf("ecdsa.SignASN1: %v", err)
	}
	attObj, err := auth.EncodeCBOR(map[string]any{
		"fmt":      "packed",
		"authData": authData,
		"attStmt": map[string]any{
			"alg": auth.COSEAlgES256,
			"sig": attSig,
			"x5c": []any{certDER},
		},
	})
	if err != nil {
		t.Fatalf("EncodeCBOR packed x5c: %v", err)
	}
	parsedAtt, err := auth.ParseAndVerifyAttestationObject(attObj, cdHash)
	if err != nil {
		t.Fatalf("ParseAndVerifyAttestationObject packed x5c: %v", err)
	}
	if got := auth.KnownAuthenticatorName(parsedAtt.AuthData.AAGUID); got != "YubiKey 5 Series" {
		t.Fatalf("expected YubiKey 5 Series UX hint, got %q", got)
	}
}

func TestPasskeyLifecycleCeremoniesCloneDetectionAndHTTPRoutes(t *testing.T) {
	ctx := context.Background()
	store := auth.NewMemoryStore()
	hasher, err := auth.NewPasswordHasher(auth.PasswordConfig{Algorithm: auth.AlgorithmPBKDF2SHA256, PBKDF2Iterations: 10000})
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}
	authn, err := auth.NewAuthenticator(auth.Config{
		Store:  store,
		Hasher: hasher,
		WebAuthn: auth.WebAuthnConfig{
			RPID:          "localhost",
			RPDisplayName: "RawGo Passkey Test",
			AllowedOrigins: []string{
				"http://localhost:8080",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	// Create passwordless account directly to also verify last-factor lockout protection.
	acct := &auth.Account{
		ID:            "acct-passkey-1",
		TenantID:      "default",
		Email:         "ada@example.com",
		DisplayName:   "Ada Lovelace",
		Status:        auth.StatusActive,
		EmailVerified: true,
		SecurityEpoch: 1,
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	}
	if err := store.CreateAccount(ctx, acct); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	// 1. Promotion=true sets authenticatorAttachment="platform"; Promotion=false omits it.
	promoOpts, err := authn.BeginPasskeyRegistration(ctx, acct.ID, auth.PasskeyRegistrationOptions{Promotion: true})
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration(Promotion=true): %v", err)
	}
	if promoOpts.AuthenticatorSelection.AuthenticatorAttachment != "platform" {
		t.Fatalf("expected platform attachment for promotion, got %q", promoOpts.AuthenticatorSelection.AuthenticatorAttachment)
	}

	regOpts, err := authn.BeginPasskeyRegistration(ctx, acct.ID, auth.PasskeyRegistrationOptions{Promotion: false})
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration(Promotion=false): %v", err)
	}
	if regOpts.AuthenticatorSelection.AuthenticatorAttachment != "" {
		t.Fatalf("expected empty attachment for non-promotion settings flow, got %q", regOpts.AuthenticatorSelection.AuthenticatorAttachment)
	}
	if regOpts.AuthenticatorSelection.UserVerification != "preferred" {
		t.Fatalf("expected default UV=preferred, got %q", regOpts.AuthenticatorSelection.UserVerification)
	}

	// Simulate P-256 synced passkey (iCloud Keychain AAGUID, BE=1, BS=1, signCount=1)
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	credIDBytes := []byte("icloud-passkey-cred-001")
	credIDB64 := base64.RawURLEncoding.EncodeToString(credIDBytes)
	cosePub := buildECDSACOSEKey(t, &ecPriv.PublicKey)
	regAuthData := buildAuthDataBytes(
		"localhost",
		auth.AuthDataFlagUP|auth.AuthDataFlagBE|auth.AuthDataFlagBS|auth.AuthDataFlagAT, // Note: UV=0 permitted when UV="preferred"!
		1,
		"fbfc3007-154e-4ecc-8c0b-6e020557d7bd",
		credIDBytes,
		cosePub,
	)
	attObj, err := auth.EncodeCBOR(map[string]any{
		"fmt":      "none",
		"authData": regAuthData,
		"attStmt":  map[string]any{},
	})
	if err != nil {
		t.Fatalf("EncodeCBOR none attObj: %v", err)
	}
	regClientData, _ := json.Marshal(map[string]any{
		"type":      "webauthn.create",
		"challenge": regOpts.Challenge,
		"origin":    "http://localhost:8080",
	})
	regPayload, _ := json.Marshal(map[string]any{
		"id":                      credIDB64,
		"rawId":                   credIDB64,
		"type":                    "public-key",
		"authenticatorAttachment": "platform",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(regClientData),
			"attestationObject": base64.RawURLEncoding.EncodeToString(attObj),
			"transports":        []string{"internal", "hybrid"},
		},
	})

	savedPK, err := authn.FinishPasskeyRegistration(ctx, acct.ID, regPayload, "")
	if err != nil {
		t.Fatalf("FinishPasskeyRegistration: %v", err)
	}
	if savedPK.ProviderDisplayName != "iCloud Keychain" || savedPK.Label != "iCloud Keychain" {
		t.Fatalf("unexpected passkey UX label: %+v", savedPK)
	}

	// Next registration options must populate excludeCredentials!
	nextRegOpts, err := authn.BeginPasskeyRegistration(ctx, acct.ID, auth.PasskeyRegistrationOptions{})
	if err != nil || len(nextRegOpts.ExcludeCredentials) != 1 || nextRegOpts.ExcludeCredentials[0].ID != credIDB64 {
		t.Fatalf("expected excludeCredentials with %q, got %+v (err=%v)", credIDB64, nextRegOpts, err)
	}

	// 2. Authenticate with UV=true and signCount=2 -> AssuranceAAL2!
	loginOpts, err := authn.BeginPasskeyLogin(ctx, auth.PasskeyLoginOptions{TenantID: "default"})
	if err != nil {
		t.Fatalf("BeginPasskeyLogin: %v", err)
	}
	loginClientData, _ := json.Marshal(map[string]any{
		"type":      "webauthn.get",
		"challenge": loginOpts.Challenge,
		"origin":    "http://localhost:8080",
	})
	loginAuthData := buildAuthDataBytes(
		"localhost",
		auth.AuthDataFlagUP|auth.AuthDataFlagUV|auth.AuthDataFlagBE|auth.AuthDataFlagBS,
		2,
		"",
		nil,
		nil,
	)
	cdHash := sha256.Sum256(loginClientData)
	signedAssertion := append(bytes.Clone(loginAuthData), cdHash[:]...)
	sigDigest := sha256.Sum256(signedAssertion)
	assertionSig, _ := ecdsa.SignASN1(rand.Reader, ecPriv, sigDigest[:])
	assertionPayload, _ := json.Marshal(map[string]any{
		"id":    credIDB64,
		"rawId": credIDB64,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(loginClientData),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(loginAuthData),
			"signature":         base64.RawURLEncoding.EncodeToString(assertionSig),
			"userHandle":        base64.RawURLEncoding.EncodeToString([]byte(acct.ID)),
		},
	})

	loginRes, err := authn.FinishPasskeyLogin(ctx, assertionPayload, "127.0.0.1", "TestBrowser/1.0", false)
	if err != nil {
		t.Fatalf("FinishPasskeyLogin: %v", err)
	}
	if loginRes.Principal.Method != auth.MethodPasskey || loginRes.Principal.Assurance != auth.AssuranceAAL2 {
		t.Fatalf("expected MethodPasskey + AssuranceAAL2, got %+v", loginRes.Principal)
	}

	// 3. Cloned authenticator detection: signCount=2 repeated on a fresh challenge must fail with ErrPasskeyClonedOrReplayed!
	cloneOpts, _ := authn.BeginPasskeyLogin(ctx, auth.PasskeyLoginOptions{TenantID: "default"})
	cloneCD, _ := json.Marshal(map[string]any{
		"type":      "webauthn.get",
		"challenge": cloneOpts.Challenge,
		"origin":    "http://localhost:8080",
	})
	cloneHash := sha256.Sum256(cloneCD)
	cloneSigned := append(bytes.Clone(loginAuthData), cloneHash[:]...) // still signCount=2!
	cloneDigest := sha256.Sum256(cloneSigned)
	cloneSig, _ := ecdsa.SignASN1(rand.Reader, ecPriv, cloneDigest[:])
	clonePayload, _ := json.Marshal(map[string]any{
		"id":    credIDB64,
		"rawId": credIDB64,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(cloneCD),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(loginAuthData),
			"signature":         base64.RawURLEncoding.EncodeToString(cloneSig),
		},
	})
	if _, err := authn.FinishPasskeyLogin(ctx, clonePayload, "127.0.0.1", "TestBrowser/1.0", false); !errors.Is(err, auth.ErrPasskeyClonedOrReplayed) {
		t.Fatalf("expected ErrPasskeyClonedOrReplayed on stale signCount, got %v", err)
	}

	// 4. Deleting the sole login factor on a passwordless account must fail with ErrCannotRemoveLastAuthFactor!
	if _, err := authn.DeletePasskey(ctx, acct.ID, credIDB64); !errors.Is(err, auth.ErrCannotRemoveLastAuthFactor) {
		t.Fatalf("expected ErrCannotRemoveLastAuthFactor, got %v", err)
	}

	// 5. Verify HTTP 404 on unknown credential so client invokes PublicKeyCredential.signalUnknownCredential!
	mux := http.NewServeMux()
	bridge := auth.NewSignedCookieSessionBridge([]byte("test-passkey-cookie-key-32-bytes!"), time.Hour, false)
	authn.MountPasskeyAndOAuthRoutes(mux, "/auth", auth.HTTPAuthHandlerOptions{SessionBridge: bridge})

	unkOpts, _ := authn.BeginPasskeyLogin(ctx, auth.PasskeyLoginOptions{TenantID: "default"})
	unkCD, _ := json.Marshal(map[string]any{
		"type":      "webauthn.get",
		"challenge": unkOpts.Challenge,
		"origin":    "http://localhost:8080",
	})
	unkID := base64.RawURLEncoding.EncodeToString([]byte("deleted-local-passkey"))
	unkBody, _ := json.Marshal(map[string]any{
		"id":    unkID,
		"rawId": unkID,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(unkCD),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(loginAuthData),
			"signature":         base64.RawURLEncoding.EncodeToString(assertionSig),
		},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/auth/passkeys/login/verify", bytes.NewReader(unkBody))
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected HTTP 404 for unknown passkey credential, got %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), unkID) {
		t.Fatalf("expected unknown_credential_id in 404 payload, got %s", rec.Body.String())
	}
}

func TestMultiProviderOAuth2PKCESSOLinkingAndLockout(t *testing.T) {
	ctx := context.Background()

	// Mock GitHub OAuth2 server where /user omits email and /user/emails supplies verified primary email.
	var lastCodeVerifier string
	mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			_ = r.ParseForm()
			lastCodeVerifier = r.FormValue("code_verifier")
			if r.FormValue("code") != "gh-valid-code" || len(lastCodeVerifier) < 32 {
				http.Error(w, "bad code/pkce", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"gho_mock_token_123","token_type":"bearer","scope":"read:user user:email"}`))
		case "/user":
			if r.Header.Get("Authorization") != "Bearer gho_mock_token_123" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":987654,"login":"octo-grace","name":"Grace Hopper","email":null}`))
		case "/user/emails":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"email":"unverified@example.com","primary":false,"verified":false},{"email":"grace@example.com","primary":true,"verified":true}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockGH.Close()

	ghCfg := auth.GitHubOAuth2Preset("gh-client-id", "gh-client-secret", "http://localhost:8080/auth/oauth/github/callback")
	ghCfg.AuthURL = mockGH.URL + "/login/oauth/authorize"
	ghCfg.TokenURL = mockGH.URL + "/login/oauth/access_token"
	ghCfg.UserInfoURL = mockGH.URL + "/user"
	ghCfg.EmailsURL = mockGH.URL + "/user/emails"
	ghCfg.HTTPClient = mockGH.Client()

	authn, err := auth.NewAuthenticator(auth.Config{
		Store:           auth.NewMemoryStore(),
		EncryptionKey:   []byte("oauth-token-meta-encryption-32b!"),
		OAuth2Providers: []auth.OAuth2ProviderConfig{ghCfg},
	})
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	// 1. Initiate OAuth2 + PKCE login flow
	begin, err := authn.BeginOAuth2Flow(ctx, auth.OAuth2BeginInput{
		Provider:  "github",
		TenantID:  "default",
		ReturnURL: "/dashboard",
	})
	if err != nil {
		t.Fatalf("BeginOAuth2Flow: %v", err)
	}
	parsedAuthURL, err := url.Parse(begin.AuthorizationURL)
	if err != nil || parsedAuthURL.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("expected PKCE S256 in auth URL: %q", begin.AuthorizationURL)
	}

	// Cross-provider state confusion must fail!
	_ = authn.RegisterOAuth2Provider(auth.GoogleOAuth2Preset("g-id", "g-sec", "http://localhost:8080/cb"))
	if _, err := authn.CompleteOAuth2Flow(ctx, "google", begin.State, "gh-valid-code"); !errors.Is(err, auth.ErrOIDCStateMismatch) {
		t.Fatalf("expected ErrOIDCStateMismatch when swapping provider on state, got %v", err)
	}

	// Re-initiate GitHub state since ConsumeChallenge burned the tampered attempt (single-use!).
	begin2, err := authn.BeginOAuth2Flow(ctx, auth.OAuth2BeginInput{
		Provider:  "github",
		TenantID:  "default",
		ReturnURL: "/dashboard",
	})
	if err != nil {
		t.Fatalf("BeginOAuth2Flow 2: %v", err)
	}
	cbRes, err := authn.CompleteOAuth2Flow(ctx, "github", begin2.State, "gh-valid-code")
	if err != nil {
		t.Fatalf("CompleteOAuth2Flow: %v", err)
	}
	if cbRes.Mode != "login" || cbRes.LoginResult == nil || cbRes.LoginResult.Account.Email != "grace@example.com" || !cbRes.LoginResult.Account.EmailVerified {
		t.Fatalf("unexpected OAuth2 provisioned account: %+v", cbRes.LoginResult)
	}

	links, err := authn.ListOAuthLinks(ctx, cbRes.LoginResult.Account.ID)
	if err != nil || len(links) != 1 || links[0].Username != "octo-grace" {
		t.Fatalf("expected 1 GitHub OAuth link, got %+v (err=%v)", links, err)
	}

	// Cannot unlink sole login factor on OAuth-only account!
	if err := authn.UnlinkOAuthIdentity(ctx, cbRes.LoginResult.Account.ID, "github"); !errors.Is(err, auth.ErrCannotRemoveLastAuthFactor) {
		t.Fatalf("expected ErrCannotRemoveLastAuthFactor on sole OAuth factor, got %v", err)
	}
}

func FuzzWebAuthnCBORAndAuthData(f *testing.F) {
	f.Add([]byte{0xa1, 0x63, 0x66, 0x6d, 0x74, 0x64, 0x6e, 0x6f, 0x6e, 0x65})
	f.Add([]byte{0xa2, 0x42, 0x01, 0x02, 0xf5, 0x03, 0x26})
	f.Add(bytes.Repeat([]byte{0x01}, 40))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = auth.DecodeCBOR(data)
		_, _ = auth.ParseAuthenticatorData(data)
		_, _ = auth.ParseCOSEPublicKey(data)
	})
}
