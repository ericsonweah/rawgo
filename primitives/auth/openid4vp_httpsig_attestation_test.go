package auth_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
)

func buildTBECDSACOSEKey(tb testing.TB, pub *ecdsa.PublicKey) []byte {
	tb.Helper()
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	pub.X.FillBytes(xBytes)
	pub.Y.FillBytes(yBytes)
	raw, err := auth.EncodeCBOR(map[int64]any{
		1:  int64(2),
		3:  auth.COSEAlgES256,
		-1: int64(1),
		-2: xBytes,
		-3: yBytes,
	})
	if err != nil {
		tb.Fatalf("EncodeCBOR ECDSA COSE_Key: %v", err)
	}
	return raw
}

func p256PublicJWK(pub *ecdsa.PublicKey) map[string]any {
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	pub.X.FillBytes(xBytes)
	pub.Y.FillBytes(yBytes)
	return map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   base64.RawURLEncoding.EncodeToString(xBytes),
		"y":   base64.RawURLEncoding.EncodeToString(yBytes),
	}
}

func newTestOAuth2VerifierServer(tb testing.TB, encKeys []auth.JWEKeyMaterial, issuerPub any, vpSigner any, vpSigningAlg string) *auth.OAuth2Server {
	tb.Helper()
	store := auth.NewMemoryStore()
	hasher, err := auth.NewPasswordHasher(auth.PasswordConfig{Algorithm: auth.AlgorithmPBKDF2SHA256, PBKDF2Iterations: 10000})
	if err != nil {
		tb.Fatalf("NewPasswordHasher: %v", err)
	}

	srv, err := auth.NewOAuth2Server(auth.OAuth2ServerConfig{
		Issuer:                   "https://verifier.rawgo.example",
		SigningKey:               []byte("0123456789abcdef0123456789abcdef"),
		Store:                    store,
		Hasher:                   hasher,
		VPTrustedIssuers:         map[string]any{"https://issuer.rawgo.example": issuerPub},
		VPResponseEncryptionKeys: encKeys,
		VPSigningKey:             vpSigner,
		VPSigningKID:             "vp-req-sig-1",
		VPSigningAlg:             vpSigningAlg,
		VPSessionTTL:             5 * time.Minute,
		VPMaxSessions:            256,
	})
	if err != nil {
		tb.Fatalf("NewOAuth2Server: %v", err)
	}
	return srv
}

// ============================================================================
// 1. OpenID4VP 1.0 & DCQL Tests
// ============================================================================

func TestOpenID4VPDCQLEvaluatorAndSets(t *testing.T) {
	queryJSON := `{
		"credentials": [
			{
				"id": "pid_cred",
				"format": "dc+sd-jwt",
				"meta": { "vct_values": ["urn:rawgo:credential:identity:1"] },
				"claims": [
					{ "id": "first_name", "path": ["given_name"] },
					{ "id": "country", "path": ["address", "country"], "values": ["US", "CA"] },
					{ "id": "second_nat", "path": ["nationalities", 1], "values": ["US"] }
				]
			},
			{
				"id": "emp_cred",
				"format": "vc+sd-jwt",
				"meta": { "vct_values": ["urn:rawgo:credential:employee:1"] },
				"claims": [
					{ "path": ["department"], "values": ["Cryptography"] }
				]
			},
			{
				"id": "mdl_cred",
				"format": "dc+sd-jwt",
				"meta": { "vct_values": ["urn:org.iso.18013.5.1.mDL"] },
				"claims": [
					{ "path": ["driving_privileges"] }
				]
			}
		],
		"credential_sets": [
			{
				"options": [["mdl_cred"], ["pid_cred", "emp_cred"]]
			},
			{
				"options": [["mdl_cred"]],
				"required": false
			}
		]
	}`

	var query auth.DCQLQuery
	if err := json.Unmarshal([]byte(queryJSON), &query); err != nil {
		t.Fatalf("json.Unmarshal DCQLQuery: %v", err)
	}
	if !query.CredentialSets[0].Required {
		t.Fatalf("expected omitted credential_sets[0].required to default to true")
	}
	if query.CredentialSets[1].Required {
		t.Fatalf("expected explicit credential_sets[1].required=false to be preserved")
	}

	walletCreds := []auth.DCQLCredential{
		{
			Format: auth.SDJWTTypDC,
			VCT:    "urn:rawgo:credential:identity:1",
			Claims: map[string]any{
				"given_name":    "Ada",
				"address":       map[string]any{"country": "US", "locality": "Boston"},
				"nationalities": []any{"GB", "US"},
			},
		},
		{
			Format: auth.SDJWTTypVC,
			VCT:    "urn:rawgo:credential:employee:1",
			Claims: map[string]any{
				"department": "Cryptography",
			},
		},
	}

	matchedByID, err := auth.MatchDCQLCredentials(query, walletCreds)
	if err != nil {
		t.Fatalf("MatchDCQLCredentials: %v", err)
	}
	evalRes, err := auth.EvaluateDCQLQuery(query, matchedByID)
	if err != nil {
		t.Fatalf("EvaluateDCQLQuery failed: %v", err)
	}
	if !evalRes.Satisfied {
		t.Fatalf("expected Satisfied=true")
	}
	if got := evalRes.DisclosedClaimsByID["pid_cred"]["first_name"]; got != "Ada" {
		t.Fatalf("expected first_name=Ada, got %#v", got)
	}
	if got := evalRes.DisclosedClaimsByID["pid_cred"]["country"]; got != "US" {
		t.Fatalf("expected country=US, got %#v", got)
	}
	if got := evalRes.DisclosedClaimsByID["pid_cred"]["second_nat"]; got != "US" {
		t.Fatalf("expected second_nat=US, got %#v", got)
	}
	if got := evalRes.DisclosedClaimsByID["emp_cred"]["department"]; got != "Cryptography" {
		t.Fatalf("expected department=Cryptography, got %#v", got)
	}

	// Unsatisfied required credential_set must return ErrDCQLNotSatisfied.
	unsatisfiedQuery := query
	unsatisfiedQuery.CredentialSets = []auth.DCQLCredentialSet{
		{Options: [][]string{{"mdl_cred"}}, Required: true},
	}
	if _, err := auth.EvaluateDCQLQuery(unsatisfiedQuery, matchedByID); !errors.Is(err, auth.ErrDCQLNotSatisfied) {
		t.Fatalf("expected ErrDCQLNotSatisfied, got %v", err)
	}

	// Wrong claim value filter must fail matching.
	wrongCountry := map[string]auth.DCQLCredential{
		"pid_cred": {
			Format: auth.SDJWTTypDC,
			VCT:    "urn:rawgo:credential:identity:1",
			Claims: map[string]any{
				"given_name":    "Ada",
				"address":       map[string]any{"country": "FR"},
				"nationalities": []any{"GB", "US"},
			},
		},
		"emp_cred": walletCreds[1],
	}
	if _, err := auth.EvaluateDCQLQuery(query, wrongCountry); !errors.Is(err, auth.ErrDCQLNotSatisfied) {
		t.Fatalf("expected ErrDCQLNotSatisfied on value filter mismatch, got %v", err)
	}

	// Invalid DCQL format must return ErrInvalidDCQLQuery.
	badQuery := auth.DCQLQuery{
		Credentials: []auth.DCQLCredentialQuery{{ID: "c1", Format: "jwt_vc_json"}},
	}
	if err := auth.ValidateDCQLQuery(badQuery); !errors.Is(err, auth.ErrInvalidDCQLQuery) {
		t.Fatalf("expected ErrInvalidDCQLQuery, got %v", err)
	}
}

func TestOpenID4VPCeremonyDirectPostEncryptedJWTAndReplay(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	issuerPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey issuer: %v", err)
	}
	holderPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey holder: %v", err)
	}
	vpReqSignerPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey vpReqSigner: %v", err)
	}
	verifierECDHPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ecdh.P256.GenerateKey: %v", err)
	}
	verifierRSAPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}

	encKeyECDH := auth.JWEKeyMaterial{
		KID:            "vp-enc-p256",
		Alg:            auth.JWEAlgECDHESA256KW,
		Use:            "enc",
		ECDHPrivateKey: verifierECDHPriv,
	}
	encKeyRSA := auth.JWEKeyMaterial{
		KID:           "vp-enc-rsa",
		Alg:           auth.JWEAlgRSAOAEP256,
		Use:           "enc",
		RSAPrivateKey: verifierRSAPriv,
	}

	srv := newTestOAuth2VerifierServer(t, []auth.JWEKeyMaterial{encKeyECDH, encKeyRSA}, &issuerPriv.PublicKey, vpReqSignerPriv, "ES256")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	issuedSDJWT, err := auth.IssueSDJWT(issuerPriv, auth.SDJWTIssueOptions{
		Issuer:                   "https://issuer.rawgo.example",
		Subject:                  "acct-ada",
		VerifiableCredentialType: "urn:rawgo:credential:identity:1",
		KID:                      "issuer-key-1",
		Alg:                      "ES256",
		Typ:                      auth.SDJWTTypDC,
		IssuedAt:                 now.Add(-time.Minute),
		ExpiresAt:                now.Add(time.Hour),
		HolderPublicJWK:          p256PublicJWK(&holderPriv.PublicKey),
		SelectiveClaims: map[string]any{
			"given_name": "Ada",
			"email":      "ada@rawgo.dev",
			"tax_id":     "999-00-1234",
		},
	})
	if err != nil {
		t.Fatalf("IssueSDJWT: %v", err)
	}

	dcql := auth.DCQLQuery{
		Credentials: []auth.DCQLCredentialQuery{
			{
				ID:     "pid_cred",
				Format: auth.SDJWTTypDC,
				Meta:   auth.DCQLCredentialMeta{VCTValues: []string{"urn:rawgo:credential:identity:1"}},
				Claims: []auth.DCQLClaimQuery{
					{ID: "given_name", Path: []any{"given_name"}},
					{ID: "email", Path: []any{"email"}, Values: []any{"ada@rawgo.dev"}},
				},
			},
		},
	}

	// -------------------------------------------------------------------------
	// Flow A: direct_post HTTP ceremony + signed Request Object + replay check
	// -------------------------------------------------------------------------
	createBody, _ := json.Marshal(auth.VPCreateSessionRequest{
		ResponseMode:      auth.VPResponseModeDirectPost,
		DCQLQuery:         dcql,
		SignRequestObject: true,
	})
	resp, err := http.Post(ts.URL+"/oauth/vp/request", "application/json", bytes.NewReader(createBody))
	if err != nil {
		t.Fatalf("POST /oauth/vp/request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		rawErr, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201 Created, got %d: %s", resp.StatusCode, string(rawErr))
	}
	var createdSession auth.VPAuthorizationRequest
	if err := json.NewDecoder(resp.Body).Decode(&createdSession); err != nil {
		t.Fatalf("Decode VPAuthorizationRequest: %v", err)
	}
	if createdSession.RequestID == "" || createdSession.Nonce == "" || createdSession.State == "" || createdSession.RequestObject == "" {
		t.Fatalf("incomplete VPAuthorizationRequest: %+v", createdSession)
	}

	// Poll pending result before wallet submission.
	pendingResp, err := http.Get(ts.URL + "/oauth/vp/result?id=" + url.QueryEscape(createdSession.RequestID))
	if err != nil {
		t.Fatalf("GET /oauth/vp/result (pending): %v", err)
	}
	var pendingResult auth.VPVerificationResult
	_ = json.NewDecoder(pendingResp.Body).Decode(&pendingResult)
	_ = pendingResp.Body.Close()
	if pendingResult.Status != auth.VPSessionStatusPending {
		t.Fatalf("expected pending status, got %q", pendingResult.Status)
	}

	// Fetch signed Request Object via GET /oauth/vp/request?id=...
	reqObjResp, err := http.Get(ts.URL + "/oauth/vp/request?id=" + url.QueryEscape(createdSession.RequestID))
	if err != nil {
		t.Fatalf("GET /oauth/vp/request: %v", err)
	}
	reqObjBytes, _ := io.ReadAll(reqObjResp.Body)
	_ = reqObjResp.Body.Close()
	if !strings.HasPrefix(reqObjResp.Header.Get("Content-Type"), "application/oauth-authz-req+jwt") {
		t.Fatalf("expected application/oauth-authz-req+jwt Content-Type, got %q", reqObjResp.Header.Get("Content-Type"))
	}
	if strings.Count(string(reqObjBytes), ".") != 2 {
		t.Fatalf("expected 3-part signed JWS Request Object, got %q", string(reqObjBytes))
	}

	// Selectively disclose ONLY given_name and email (withholding tax_id) and sign kb+jwt.
	filteredSDJWT, err := auth.SelectSDJWTDisclosures(issuedSDJWT, []string{"given_name", "email"})
	if err != nil {
		t.Fatalf("SelectSDJWTDisclosures: %v", err)
	}
	presentedSDJWT, err := auth.CreateSDJWTPresentation(
		filteredSDJWT,
		holderPriv,
		"ES256",
		createdSession.ClientID,
		createdSession.Nonce,
		now,
	)
	if err != nil {
		t.Fatalf("CreateSDJWTPresentation: %v", err)
	}

	vpTokenJSON, _ := json.Marshal(map[string]string{"pid_cred": presentedSDJWT})
	form := url.Values{
		"vp_token": {string(vpTokenJSON)},
		"state":    {createdSession.State},
	}
	postResp, err := http.PostForm(ts.URL+"/oauth/vp/response", form)
	if err != nil {
		t.Fatalf("POST /oauth/vp/response (direct_post): %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from POST /oauth/vp/response, got %d", postResp.StatusCode)
	}

	// Replay of the exact same VP session MUST fail!
	replayResp, err := http.PostForm(ts.URL+"/oauth/vp/response", form)
	if err != nil {
		t.Fatalf("replay POST /oauth/vp/response: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request on replayed VP session, got %d", replayResp.StatusCode)
	}

	// Poll verified result via GET /oauth/vp/result?id=...
	verResp, err := http.Get(ts.URL + "/oauth/vp/result?id=" + url.QueryEscape(createdSession.RequestID))
	if err != nil {
		t.Fatalf("GET /oauth/vp/result (verified): %v", err)
	}
	var verifiedResult auth.VPVerificationResult
	if err := json.NewDecoder(verResp.Body).Decode(&verifiedResult); err != nil {
		t.Fatalf("Decode verified VPVerificationResult: %v", err)
	}
	_ = verResp.Body.Close()
	if verifiedResult.Status != auth.VPSessionStatusVerified {
		t.Fatalf("expected verified status, got %q (%s)", verifiedResult.Status, verifiedResult.Error)
	}
	if verifiedResult.DisclosedClaims["pid_cred"]["given_name"] != "Ada" {
		t.Fatalf("expected verified given_name=Ada, got %#v", verifiedResult.DisclosedClaims)
	}
	if _, leaked := verifiedResult.Credentials["pid_cred"].Claims["tax_id"]; leaked {
		t.Fatalf("undisclosed tax_id claim must not appear in verified disclosed credentials")
	}

	// -------------------------------------------------------------------------
	// Flow B: direct_post.jwt (JWE-encrypted response to client_metadata.jwks)
	// -------------------------------------------------------------------------
	createJWTModeBody, _ := json.Marshal(auth.VPCreateSessionRequest{
		ResponseMode: auth.VPResponseModeDirectPostJWT,
		DCQLQuery:    dcql,
	})
	respB, err := http.Post(ts.URL+"/oauth/vp/request", "application/json", bytes.NewReader(createJWTModeBody))
	if err != nil {
		t.Fatalf("POST /oauth/vp/request (direct_post.jwt): %v", err)
	}
	var reqB auth.VPAuthorizationRequest
	_ = json.NewDecoder(respB.Body).Decode(&reqB)
	_ = respB.Body.Close()
	if reqB.ClientMetadata == nil || reqB.ClientMetadata.JWKS == nil || len(reqB.ClientMetadata.JWKS.Keys) == 0 {
		t.Fatalf("expected client_metadata.jwks in direct_post.jwt authorization request")
	}
	verifierPubMat, err := auth.ParseJWEPublicKeyFromJWK(reqB.ClientMetadata.JWKS.Keys[0])
	if err != nil {
		t.Fatalf("ParseJWEPublicKeyFromJWK: %v", err)
	}

	presB, err := auth.CreateSDJWTPresentation(filteredSDJWT, holderPriv, "ES256", reqB.ClientID, reqB.Nonce, now)
	if err != nil {
		t.Fatalf("CreateSDJWTPresentation B: %v", err)
	}
	compactRespJWE, err := auth.EncryptVPAuthorizationResponseJWE(
		auth.VPAuthorizationResponsePayload{
			VPToken: map[string]any{"pid_cred": presB},
			State:   reqB.State,
		},
		verifierPubMat,
		auth.JWEAlgECDHESA256KW,
		auth.JWEEncA256GCM,
	)
	if err != nil {
		t.Fatalf("EncryptVPAuthorizationResponseJWE: %v", err)
	}

	postB, err := http.PostForm(ts.URL+"/oauth/vp/response", url.Values{"response": {compactRespJWE}})
	if err != nil {
		t.Fatalf("POST /oauth/vp/response (direct_post.jwt): %v", err)
	}
	_ = postB.Body.Close()
	if postB.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for direct_post.jwt, got %d", postB.StatusCode)
	}
	resB, err := srv.GetVPResult(reqB.RequestID)
	if err != nil || resB.Status != auth.VPSessionStatusVerified {
		t.Fatalf("expected verified direct_post.jwt session, got %+v (err=%v)", resB, err)
	}

	// -------------------------------------------------------------------------
	// Flow C: Wrong nonce and wrong aud in kb+jwt MUST be strictly rejected
	// -------------------------------------------------------------------------
	sessWrongNonce, err := srv.CreateVPSession(auth.VPCreateSessionRequest{
		ResponseMode: auth.VPResponseModeDirectPost,
		DCQLQuery:    dcql,
	})
	if err != nil {
		t.Fatalf("CreateVPSession wrong nonce: %v", err)
	}
	badNoncePres, err := auth.CreateSDJWTPresentation(filteredSDJWT, holderPriv, "ES256", sessWrongNonce.ClientID, "attacker-forged-nonce", now)
	if err != nil {
		t.Fatalf("CreateSDJWTPresentation badNonce: %v", err)
	}
	badNonceTokenJSON, _ := json.Marshal(map[string]string{"pid_cred": badNoncePres})
	if _, err := srv.SubmitVPResponse(auth.VPResponseSubmission{
		VPToken: string(badNonceTokenJSON),
		State:   sessWrongNonce.State,
	}); !errors.Is(err, auth.ErrInvalidVPToken) {
		t.Fatalf("expected ErrInvalidVPToken on wrong kb+jwt nonce, got %v", err)
	}

	sessWrongAud, err := srv.CreateVPSession(auth.VPCreateSessionRequest{
		ResponseMode: auth.VPResponseModeDirectPost,
		DCQLQuery:    dcql,
	})
	if err != nil {
		t.Fatalf("CreateVPSession wrong aud: %v", err)
	}
	badAudPres, err := auth.CreateSDJWTPresentation(filteredSDJWT, holderPriv, "ES256", "https://evil-verifier.example", sessWrongAud.Nonce, now)
	if err != nil {
		t.Fatalf("CreateSDJWTPresentation badAud: %v", err)
	}
	badAudTokenJSON, _ := json.Marshal(map[string]string{"pid_cred": badAudPres})
	if _, err := srv.SubmitVPResponse(auth.VPResponseSubmission{
		VPToken: string(badAudTokenJSON),
		State:   sessWrongAud.State,
	}); !errors.Is(err, auth.ErrInvalidVPToken) {
		t.Fatalf("expected ErrInvalidVPToken on wrong kb+jwt aud, got %v", err)
	}
}

// ============================================================================
// 2. RFC 9421 HTTP Message Signatures & RFC 9530 Content-Digest Tests
// ============================================================================

func TestRFC9421HTTPSignaturesAlgorithmsMiddlewareAndReplay(t *testing.T) {
	fixedNow := time.Unix(1760000000, 0).UTC()

	// RFC 9530 Appendix A.1 SHA-256 test vector
	jsonBody := []byte(`{"hello": "world"}`)
	expectedDigest := "sha-256=:X48E9qOokqqrvdts8nOJRJN3OWDUoyWxBf7kbu9DBPE=:"
	if got := auth.ComputeContentDigestSHA256(jsonBody); got != expectedDigest {
		t.Fatalf("ComputeContentDigestSHA256 mismatch: got %q, want %q", got, expectedDigest)
	}

	// VerifyContentDigestSHA256 preserves r.Body for downstream handlers.
	reqDigest := httptest.NewRequest(http.MethodPost, "https://api.rawgo.example/orders?fast=1", bytes.NewReader(jsonBody))
	reqDigest.Header.Set("Content-Digest", expectedDigest)
	verifiedBody, err := auth.VerifyContentDigestSHA256(reqDigest, 4096)
	if err != nil {
		t.Fatalf("VerifyContentDigestSHA256: %v", err)
	}
	if !bytes.Equal(verifiedBody, jsonBody) {
		t.Fatalf("verified body mismatch")
	}
	downstreamRead, err := io.ReadAll(reqDigest.Body)
	if err != nil || !bytes.Equal(downstreamRead, jsonBody) {
		t.Fatalf("expected downstream r.Body to remain readable, got %q (err=%v)", string(downstreamRead), err)
	}

	// BuildRFC9421SignatureBase across derived components, @status, multi-headers, and CRLF injection defense.
	reqBase := httptest.NewRequest(http.MethodPost, "https://API.RawGo.Example:443/v1/orders?limit=10&sort=asc", nil)
	reqBase.Header.Set("Content-Type", "application/json")
	reqBase.Header.Set("Content-Digest", expectedDigest)
	reqBase.Header.Add("X-Multi", " alpha ")
	reqBase.Header.Add("X-Multi", "beta")

	sigBase, err := auth.BuildRFC9421SignatureBase(reqBase, auth.RFC9421SignatureParams{
		Components: []string{
			"@method", "@target-uri", "@authority", "@scheme",
			"@request-target", "@path", "@query", "@status",
			"content-type", "content-digest", "x-multi",
		},
		Created: 1760000000,
		Expires: 1760000300,
		KeyID:   "key-p256-1",
		Alg:     auth.HTTPSigAlgECDSAP256SHA256,
		Nonce:   "nonce-xyz",
		Status:  201,
	})
	if err != nil {
		t.Fatalf("BuildRFC9421SignatureBase: %v", err)
	}
	wantBase := strings.Join([]string{
		`"@method": POST`,
		`"@target-uri": https://api.rawgo.example/v1/orders?limit=10&sort=asc`,
		`"@authority": api.rawgo.example`,
		`"@scheme": https`,
		`"@request-target": /v1/orders?limit=10&sort=asc`,
		`"@path": /v1/orders`,
		`"@query": ?limit=10&sort=asc`,
		`"@status": 201`,
		`"content-type": application/json`,
		`"content-digest": ` + expectedDigest,
		`"x-multi": alpha, beta`,
		`"@signature-params": ("@method" "@target-uri" "@authority" "@scheme" "@request-target" "@path" "@query" "@status" "content-type" "content-digest" "x-multi");created=1760000000;expires=1760000300;keyid="key-p256-1";alg="ecdsa-p256-sha256";nonce="nonce-xyz"`,
	}, "\n")
	if sigBase != wantBase {
		t.Fatalf("signature base mismatch:\ngot:\n%s\nwant:\n%s", sigBase, wantBase)
	}

	// Reject CRLF newline injection in header values.
	reqInjected := httptest.NewRequest(http.MethodGet, "https://api.rawgo.example/v1/orders", nil)
	reqInjected.Header["X-Injected"] = []string{"clean\r\n\"@method\": DELETE"}
	if _, err := auth.BuildRFC9421SignatureBase(reqInjected, auth.RFC9421SignatureParams{
		Components: []string{"x-injected"},
		Created:    1760000000,
	}); !errors.Is(err, auth.ErrInvalidHTTPSignature) {
		t.Fatalf("expected ErrInvalidHTTPSignature on CRLF header injection, got %v", err)
	}

	// Generate keys for all 5 RFC 9421 algorithms.
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	hmacSecret := []byte("0123456789abcdef0123456789abcdef")

	verifyKeys := map[string]any{
		"k-ed25519": &edPub, // let's pass edPub directly below
		"k-p256":    &ecPriv.PublicKey,
		"k-rsapss":  &rsaPriv.PublicKey,
		"k-rsav15":  &rsaPriv.PublicKey,
		"k-hmac":    hmacSecret,
	}
	verifyKeys["k-ed25519"] = edPub

	nonceCache := auth.NewHTTPSignatureNonceCache(1024, 10*time.Minute)
	verifyOpts := auth.HTTPSignatureVerifyOptions{
		VerificationKeys:     verifyKeys,
		RequiredComponents:   []string{"@method", "@path", "content-digest"},
		RequireContentDigest: true,
		RequireNonce:         true,
		MaxAge:               5 * time.Minute,
		NonceCache:           nonceCache,
		Now:                  func() time.Time { return fixedNow },
	}

	middleware := auth.HTTPSignatureMiddleware(verifyOpts)
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sigInfo, ok := auth.HTTPSignatureFromContext(r.Context())
		if !ok || sigInfo == nil {
			t.Errorf("expected VerifiedHTTPSignature in context")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		bodyBytes, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keyid": sigInfo.KeyID,
			"alg":   sigInfo.Alg,
			"body":  string(bodyBytes),
		})
	}))

	algCases := []struct {
		alg   string
		keyID string
		priv  any
	}{
		{alg: auth.HTTPSigAlgEd25519, keyID: "k-ed25519", priv: edPriv},
		{alg: auth.HTTPSigAlgECDSAP256SHA256, keyID: "k-p256", priv: ecPriv},
		{alg: auth.HTTPSigAlgRSAPSSSHA512, keyID: "k-rsapss", priv: rsaPriv},
		{alg: auth.HTTPSigAlgRSAV15SHA256, keyID: "k-rsav15", priv: rsaPriv},
		{alg: auth.HTTPSigAlgHMACSHA256, keyID: "k-hmac", priv: hmacSecret},
	}

	for _, tc := range algCases {
		req := httptest.NewRequest(http.MethodPost, "https://api.rawgo.example/v1/transfer", bytes.NewReader(jsonBody))
		req.Header.Set("Content-Type", "application/json")
		err := auth.SignHTTPRequest(req, auth.HTTPSignatureSignOptions{
			KeyID:         tc.keyID,
			Alg:           tc.alg,
			PrivateKey:    tc.priv,
			Components:    []string{"@method", "@path", "content-type", "content-digest"},
			Created:       fixedNow,
			Expires:       fixedNow.Add(2 * time.Minute),
			GenerateNonce: true,
		})
		if err != nil {
			t.Fatalf("SignHTTPRequest(%s): %v", tc.alg, err)
		}

		// For ecdsa-p256-sha256, assert RFC 9421 §3.3.3 exact 64-byte raw r || s signature encoding.
		if tc.alg == auth.HTTPSigAlgECDSAP256SHA256 {
			sigHdr := req.Header.Get("Signature")
			rawB64 := strings.TrimSuffix(strings.TrimPrefix(sigHdr, "sig1=:"), ":")
			decodedSig, decErr := base64.StdEncoding.DecodeString(rawB64)
			if decErr != nil || len(decodedSig) != 64 {
				t.Fatalf("RFC 9421 §3.3.3 requires 64-byte raw r||s P-256 signature, got len=%d (err=%v)", len(decodedSig), decErr)
			}
			// Verify ASN.1 DER signature is strictly rejected for ecdsa-p256-sha256.
			sum := sha256.Sum256([]byte("test-base"))
			derSig, _ := ecdsa.SignASN1(rand.Reader, ecPriv, sum[:])
			if len(derSig) != 64 {
				if err := auth.VerifyRFC9421SignatureBase("test-base", auth.HTTPSigAlgECDSAP256SHA256, &ecPriv.PublicKey, derSig); !errors.Is(err, auth.ErrInvalidHTTPSignature) {
					t.Fatalf("expected ASN.1 DER P-256 signature to be rejected")
				}
			}
		}

		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("HTTPSignatureMiddleware(%s) status=%d body=%s", tc.alg, rr.Code, rr.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		if out["alg"] != tc.alg || out["body"] != string(jsonBody) {
			t.Fatalf("unexpected middleware response for %s: %+v", tc.alg, out)
		}
	}

	// 1. Content-Digest tamper rejection
	tamperedReq := httptest.NewRequest(http.MethodPost, "https://api.rawgo.example/v1/transfer", bytes.NewReader(jsonBody))
	_ = auth.SignHTTPRequest(tamperedReq, auth.HTTPSignatureSignOptions{
		KeyID:         "k-ed25519",
		Alg:           auth.HTTPSigAlgEd25519,
		PrivateKey:    edPriv,
		Components:    []string{"@method", "@path", "content-digest"},
		Created:       fixedNow,
		Expires:       fixedNow.Add(time.Minute),
		GenerateNonce: true,
	})
	tamperedReq.Body = io.NopCloser(strings.NewReader(`{"hello": "tampered"}`))
	if _, err := auth.VerifyHTTPRequestSignature(tamperedReq, verifyOpts); !errors.Is(err, auth.ErrInvalidContentDigest) {
		t.Fatalf("expected ErrInvalidContentDigest on tampered body, got %v", err)
	}

	// 2. Nonce replay rejection (concurrent race-safe check)
	replayReqTemplate := httptest.NewRequest(http.MethodPost, "https://api.rawgo.example/v1/transfer", bytes.NewReader(jsonBody))
	_ = auth.SignHTTPRequest(replayReqTemplate, auth.HTTPSignatureSignOptions{
		KeyID:      "k-p256",
		Alg:        auth.HTTPSigAlgECDSAP256SHA256,
		PrivateKey: ecPriv,
		Components: []string{"@method", "@path", "content-digest"},
		Created:    fixedNow,
		Expires:    fixedNow.Add(time.Minute),
		Nonce:      "unique-nonce-replay-check",
	})

	var wg sync.WaitGroup
	successCount := 0
	replayErrCount := 0
	var mu sync.Mutex
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cloned := httptest.NewRequest(http.MethodPost, "https://api.rawgo.example/v1/transfer", bytes.NewReader(jsonBody))
			cloned.Header = replayReqTemplate.Header.Clone()
			_, vErr := auth.VerifyHTTPRequestSignature(cloned, verifyOpts)
			mu.Lock()
			defer mu.Unlock()
			if vErr == nil {
				successCount++
			} else if errors.Is(vErr, auth.ErrHTTPSignatureReplayed) {
				replayErrCount++
			}
		}()
	}
	wg.Wait()
	if successCount != 1 || replayErrCount != 7 {
		t.Fatalf("expected 1 success and 7 ErrHTTPSignatureReplayed in concurrent replay race, got success=%d replay=%d", successCount, replayErrCount)
	}

	// 3. Expired signature rejection
	expiredReq := httptest.NewRequest(http.MethodPost, "https://api.rawgo.example/v1/transfer", bytes.NewReader(jsonBody))
	_ = auth.SignHTTPRequest(expiredReq, auth.HTTPSignatureSignOptions{
		KeyID:         "k-ed25519",
		Alg:           auth.HTTPSigAlgEd25519,
		PrivateKey:    edPriv,
		Components:    []string{"@method", "@path", "content-digest"},
		Created:       fixedNow.Add(-10 * time.Minute),
		Expires:       fixedNow.Add(-1 * time.Second),
		GenerateNonce: true,
	})
	if _, err := auth.VerifyHTTPRequestSignature(expiredReq, verifyOpts); !errors.Is(err, auth.ErrHTTPSignatureExpired) {
		t.Fatalf("expected ErrHTTPSignatureExpired, got %v", err)
	}

	// 4. Missing required component rejection
	missingCompReq := httptest.NewRequest(http.MethodPost, "https://api.rawgo.example/v1/transfer", bytes.NewReader(jsonBody))
	_ = auth.SignHTTPRequest(missingCompReq, auth.HTTPSignatureSignOptions{
		KeyID:         "k-ed25519",
		Alg:           auth.HTTPSigAlgEd25519,
		PrivateKey:    edPriv,
		Components:    []string{"@method", "content-digest"}, // omits @path
		Created:       fixedNow,
		Expires:       fixedNow.Add(time.Minute),
		GenerateNonce: true,
	})
	if _, err := auth.VerifyHTTPRequestSignature(missingCompReq, verifyOpts); !errors.Is(err, auth.ErrHTTPSignatureMissingComponent) {
		t.Fatalf("expected ErrHTTPSignatureMissingComponent, got %v", err)
	}
}

// ============================================================================
// 3. FIDO2 / WebAuthn Attestation Verification (`packed` + `fido-u2f` + `none`)
// ============================================================================

type testAttestationPKI struct {
	rootPool        *x509.CertPool
	intermediateDER []byte
	leafDER         []byte
	leafPriv        *ecdsa.PrivateKey
}

func buildTestAttestationPKI(tb testing.TB, certAAGUIDHex string, criticalExt bool, now time.Time) testAttestationPKI {
	tb.Helper()

	rootPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("ecdsa.GenerateKey root: %v", err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Test FIDO Root CA", Organization: []string{"RawGo"}},
		NotBefore:             now.Add(-24 * time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            2,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootPriv.PublicKey, rootPriv)
	if err != nil {
		tb.Fatalf("CreateCertificate root: %v", err)
	}
	rootCert, err := x509.ParseCertificate(rootDER)
	if err != nil {
		tb.Fatalf("ParseCertificate root: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(rootCert)

	interPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("ecdsa.GenerateKey intermediate: %v", err)
	}
	interTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "RawGo Test Authenticator Attestation SubCA", Organization: []string{"RawGo"}},
		NotBefore:             now.Add(-12 * time.Hour),
		NotAfter:              now.Add(12 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	interDER, err := x509.CreateCertificate(rand.Reader, interTmpl, rootCert, &interPriv.PublicKey, rootPriv)
	if err != nil {
		tb.Fatalf("CreateCertificate intermediate: %v", err)
	}
	interCert, err := x509.ParseCertificate(interDER)
	if err != nil {
		tb.Fatalf("ParseCertificate intermediate: %v", err)
	}

	leafPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("ecdsa.GenerateKey leaf: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(3),
		Subject:               pkix.Name{CommonName: "RawGo Hardware Security Key", OrganizationalUnit: []string{"Authenticator Attestation"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  false,
	}
	if certAAGUIDHex != "" {
		aaguidBytes, decErr := hex.DecodeString(strings.ReplaceAll(certAAGUIDHex, "-", ""))
		if decErr != nil || len(aaguidBytes) != 16 {
			tb.Fatalf("invalid test AAGUID %q", certAAGUIDHex)
		}
		octetVal := append([]byte{0x04, 0x10}, aaguidBytes...)
		leafTmpl.ExtraExtensions = []pkix.Extension{
			{
				Id:       asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 45724, 1, 1, 4},
				Critical: criticalExt,
				Value:    octetVal,
			},
		}
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, interCert, &leafPriv.PublicKey, interPriv)
	if err != nil {
		tb.Fatalf("CreateCertificate leaf: %v", err)
	}

	return testAttestationPKI{
		rootPool:        pool,
		intermediateDER: interDER,
		leafDER:         leafDER,
		leafPriv:        leafPriv,
	}
}

func TestWebAuthnPackedAndFIDOU2FAttestation(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	yubiKeyAAGUID := "2fc0579f-8113-47ea-b116-bb5a8db9202a"
	clientDataJSON := []byte(`{"type":"webauthn.create","challenge":"dGVzdC1jaGFsbGVuZ2U","origin":"https://app.rawgo.example"}`)
	cdHash := sha256.Sum256(clientDataJSON)

	pki := buildTestAttestationPKI(t, yubiKeyAAGUID, false, now)

	credPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey cred: %v", err)
	}
	cosePub := buildECDSACOSEKey(t, &credPriv.PublicKey)
	authData := buildAuthDataBytes(
		"app.rawgo.example",
		auth.AuthDataFlagUP|auth.AuthDataFlagUV|auth.AuthDataFlagAT,
		1,
		yubiKeyAAGUID,
		[]byte("hw-cred-packed-1"),
		cosePub,
	)

	signed := append(bytes.Clone(authData), cdHash[:]...)
	signedDigest := sha256.Sum256(signed)
	packedSig, err := ecdsa.SignASN1(rand.Reader, pki.leafPriv, signedDigest[:])
	if err != nil {
		t.Fatalf("ecdsa.SignASN1 packed: %v", err)
	}
	packedAttObj, err := auth.EncodeCBOR(map[string]any{
		"fmt":      "packed",
		"authData": authData,
		"attStmt": map[string]any{
			"alg": auth.COSEAlgES256,
			"sig": packedSig,
			"x5c": []any{pki.leafDER, pki.intermediateDER},
		},
	})
	if err != nil {
		t.Fatalf("EncodeCBOR packed: %v", err)
	}

	// 1a. Packed full x5c chain + OID 1.3.6.1.4.1.45724.1.1.4 AAGUID match + TrustedAttestationRoots + AllowedAAGUIDs
	verifiedPacked, err := auth.VerifyWebAuthnAttestationObject(packedAttObj, clientDataJSON, auth.WebAuthnAttestationPolicy{
		RequireAttestation:        true,
		AllowedAttestationFormats: []string{"packed"},
		TrustedAttestationRoots:   pki.rootPool,
		AllowedAAGUIDs:            []string{"2fc0579f811347eab116bb5a8db9202a"}, // 32-hex normalization check
		Now:                       now,
	})
	if err != nil {
		t.Fatalf("VerifyWebAuthnAttestationObject(packed x5c): %v", err)
	}
	if verifiedPacked.Format != auth.AttestationFormatPacked || verifiedPacked.AttestationType != auth.AttestationTypeBasic || verifiedPacked.AAGUID != yubiKeyAAGUID {
		t.Fatalf("unexpected VerifiedAttestationResult: %+v", verifiedPacked)
	}

	// 1b. OID 1.3.6.1.4.1.45724.1.1.4 AAGUID mismatch MUST be rejected with ErrWebAuthnAttestationInvalid!
	mismatchedAuthData := buildAuthDataBytes(
		"app.rawgo.example",
		auth.AuthDataFlagUP|auth.AuthDataFlagUV|auth.AuthDataFlagAT,
		1,
		"fbfc3007-154e-4ecc-8c0b-6e020557d7bd", // differs from cert OID extension AAGUID
		[]byte("hw-cred-mismatch"),
		cosePub,
	)
	mismatchedSigned := append(bytes.Clone(mismatchedAuthData), cdHash[:]...)
	mismatchedDigest := sha256.Sum256(mismatchedSigned)
	mismatchedSig, _ := ecdsa.SignASN1(rand.Reader, pki.leafPriv, mismatchedDigest[:])
	mismatchedAttObj, _ := auth.EncodeCBOR(map[string]any{
		"fmt":      "packed",
		"authData": mismatchedAuthData,
		"attStmt": map[string]any{
			"alg": auth.COSEAlgES256,
			"sig": mismatchedSig,
			"x5c": []any{pki.leafDER, pki.intermediateDER},
		},
	})
	if _, err := auth.VerifyWebAuthnAttestationObject(mismatchedAttObj, clientDataJSON, auth.WebAuthnAttestationPolicy{
		RequireAttestation:      true,
		TrustedAttestationRoots: pki.rootPool,
		Now:                     now,
	}); !errors.Is(err, auth.ErrWebAuthnAttestationInvalid) {
		t.Fatalf("expected ErrWebAuthnAttestationInvalid on OID id-fido-gen-ce-aaguid mismatch, got %v", err)
	}

	// 1c. Critical OID 1.3.6.1.4.1.45724.1.1.4 extension MUST be rejected per WebAuthn §8.2.1!
	critPKI := buildTestAttestationPKI(t, yubiKeyAAGUID, true, now)
	critSig, _ := ecdsa.SignASN1(rand.Reader, critPKI.leafPriv, signedDigest[:])
	critAttObj, _ := auth.EncodeCBOR(map[string]any{
		"fmt":      "packed",
		"authData": authData,
		"attStmt": map[string]any{
			"alg": auth.COSEAlgES256,
			"sig": critSig,
			"x5c": []any{critPKI.leafDER, critPKI.intermediateDER},
		},
	})
	if _, err := auth.VerifyWebAuthnAttestationObject(critAttObj, clientDataJSON, auth.WebAuthnAttestationPolicy{
		RequireAttestation:      true,
		TrustedAttestationRoots: critPKI.rootPool,
		Now:                     now,
	}); !errors.Is(err, auth.ErrWebAuthnAttestationInvalid) {
		t.Fatalf("expected ErrWebAuthnAttestationInvalid on critical id-fido-gen-ce-aaguid, got %v", err)
	}

	// 1d. Untrusted X.509 root CA MUST be rejected!
	otherPKI := buildTestAttestationPKI(t, yubiKeyAAGUID, false, now)
	if _, err := auth.VerifyWebAuthnAttestationObject(packedAttObj, clientDataJSON, auth.WebAuthnAttestationPolicy{
		RequireAttestation:      true,
		TrustedAttestationRoots: otherPKI.rootPool,
		Now:                     now,
	}); !errors.Is(err, auth.ErrWebAuthnAttestationInvalid) {
		t.Fatalf("expected ErrWebAuthnAttestationInvalid on untrusted X.509 root, got %v", err)
	}

	// 2. Packed Self-Attestation (x5c absent): verified with credential's own COSE public key!
	selfSig, err := ecdsa.SignASN1(rand.Reader, credPriv, signedDigest[:])
	if err != nil {
		t.Fatalf("ecdsa.SignASN1 self: %v", err)
	}
	selfAttObj, _ := auth.EncodeCBOR(map[string]any{
		"fmt":      "packed",
		"authData": authData,
		"attStmt": map[string]any{
			"alg": auth.COSEAlgES256,
			"sig": selfSig,
		},
	})
	verifiedSelf, err := auth.VerifyWebAuthnAttestationObject(selfAttObj, clientDataJSON, auth.WebAuthnAttestationPolicy{
		RequireAttestation: true,
		Now:                now,
	})
	if err != nil {
		t.Fatalf("VerifyWebAuthnAttestationObject(packed self): %v", err)
	}
	if verifiedSelf.AttestationType != auth.AttestationTypeSelf {
		t.Fatalf("expected AttestationType=self, got %q", verifiedSelf.AttestationType)
	}
	// Self-attestation must fail when TrustedAttestationRoots is configured without AllowSelfAttestation.
	if _, err := auth.VerifyWebAuthnAttestationObject(selfAttObj, clientDataJSON, auth.WebAuthnAttestationPolicy{
		RequireAttestation:      true,
		TrustedAttestationRoots: pki.rootPool,
		Now:                     now,
	}); !errors.Is(err, auth.ErrWebAuthnAttestationInvalid) {
		t.Fatalf("expected ErrWebAuthnAttestationInvalid for self-attestation under TrustedAttestationRoots, got %v", err)
	}

	// 3. fmt="none": succeeds when RequireAttestation=false, fails when RequireAttestation=true
	noneAttObj, _ := auth.EncodeCBOR(map[string]any{
		"fmt":      "none",
		"authData": authData,
		"attStmt":  map[string]any{},
	})
	if _, err := auth.VerifyWebAuthnAttestationObject(noneAttObj, clientDataJSON, auth.WebAuthnAttestationPolicy{
		RequireAttestation: false,
		Now:                now,
	}); err != nil {
		t.Fatalf("expected fmt=none to succeed when RequireAttestation=false, got %v", err)
	}
	if _, err := auth.VerifyWebAuthnAttestationObject(noneAttObj, clientDataJSON, auth.WebAuthnAttestationPolicy{
		RequireAttestation: true,
		Now:                now,
	}); !errors.Is(err, auth.ErrWebAuthnAttestationInvalid) {
		t.Fatalf("expected ErrWebAuthnAttestationInvalid for fmt=none when RequireAttestation=true, got %v", err)
	}

	// 4. fmt="fido-u2f": single x5c P-256 certificate signing 0x00 || rpIdHash(32) || cdHash(32) || credID || 0x04||X||Y(65)
	u2fRootPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	u2fCertTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(99),
		Subject:               pkix.Name{CommonName: "RawGo FIDO U2F Token Attestation"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	u2fCertDER, err := x509.CreateCertificate(rand.Reader, u2fCertTmpl, u2fCertTmpl, &u2fRootPriv.PublicKey, u2fRootPriv)
	if err != nil {
		t.Fatalf("CreateCertificate u2f: %v", err)
	}
	u2fCert, _ := x509.ParseCertificate(u2fCertDER)
	u2fPool := x509.NewCertPool()
	u2fPool.AddCert(u2fCert)

	u2fCredID := []byte("u2f-key-handle-001")
	u2fAuthData := buildAuthDataBytes(
		"app.rawgo.example",
		auth.AuthDataFlagUP|auth.AuthDataFlagAT,
		0,
		"00000000-0000-0000-0000-000000000000",
		u2fCredID,
		cosePub,
	)
	var u2fPubPoint [65]byte
	u2fPubPoint[0] = 0x04
	credPriv.PublicKey.X.FillBytes(u2fPubPoint[1:33])
	credPriv.PublicKey.Y.FillBytes(u2fPubPoint[33:65])
	rpHash := sha256.Sum256([]byte("app.rawgo.example"))

	var u2fVerificationBuf bytes.Buffer
	u2fVerificationBuf.WriteByte(0x00)
	u2fVerificationBuf.Write(rpHash[:])
	u2fVerificationBuf.Write(cdHash[:])
	u2fVerificationBuf.Write(u2fCredID)
	u2fVerificationBuf.Write(u2fPubPoint[:])
	u2fDigest := sha256.Sum256(u2fVerificationBuf.Bytes())
	u2fSig, err := ecdsa.SignASN1(rand.Reader, u2fRootPriv, u2fDigest[:])
	if err != nil {
		t.Fatalf("ecdsa.SignASN1 u2f: %v", err)
	}
	u2fAttObj, _ := auth.EncodeCBOR(map[string]any{
		"fmt":      "fido-u2f",
		"authData": u2fAuthData,
		"attStmt": map[string]any{
			"sig": u2fSig,
			"x5c": []any{u2fCertDER},
		},
	})
	verifiedU2F, err := auth.VerifyWebAuthnAttestationObject(u2fAttObj, clientDataJSON, auth.WebAuthnAttestationPolicy{
		RequireAttestation:        true,
		AllowedAttestationFormats: []string{"fido-u2f"},
		TrustedAttestationRoots:   u2fPool,
		Now:                       now,
	})
	if err != nil {
		t.Fatalf("VerifyWebAuthnAttestationObject(fido-u2f): %v", err)
	}
	if verifiedU2F.Format != auth.AttestationFormatFIDOU2F || verifiedU2F.AttestationType != auth.AttestationTypeBasic {
		t.Fatalf("unexpected fido-u2f result: %+v", verifiedU2F)
	}

	// 5. End-to-end Authenticator.BeginPasskeyRegistration + FinishPasskeyRegistration with enterprise attestation policy
	store := auth.NewMemoryStore()
	hasher, _ := auth.NewPasswordHasher(auth.PasswordConfig{Algorithm: auth.AlgorithmPBKDF2SHA256, PBKDF2Iterations: 10000})
	authn, err := auth.NewAuthenticator(auth.Config{
		Store:  store,
		Hasher: hasher,
		Clock:  func() time.Time { return now },
		WebAuthn: auth.WebAuthnConfig{
			RPID:                      "app.rawgo.example",
			RPDisplayName:             "RawGo Enterprise",
			AllowedOrigins:            []string{"https://app.rawgo.example"},
			AttestationConveyance:     auth.AttestationConveyanceDirect,
			RequireAttestation:        true,
			AllowedAttestationFormats: []string{auth.AttestationFormatPacked},
			TrustedAttestationRoots:   pki.rootPool,
			AllowedAAGUIDs:            []string{yubiKeyAAGUID},
		},
	})
	if err != nil {
		t.Fatalf("NewAuthenticator enterprise WebAuthn: %v", err)
	}
	acct := &auth.Account{
		ID:            "acct-enterprise-1",
		TenantID:      "default",
		Email:         "secops@rawgo.example",
		Status:        auth.StatusActive,
		EmailVerified: true,
		SecurityEpoch: 1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	_ = store.CreateAccount(ctx, acct)

	creationOpts, err := authn.BeginPasskeyRegistration(ctx, acct.ID, auth.PasskeyRegistrationOptions{})
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration: %v", err)
	}
	if creationOpts.Attestation != auth.AttestationConveyanceDirect {
		t.Fatalf("expected Attestation=%q, got %q", auth.AttestationConveyanceDirect, creationOpts.Attestation)
	}

	regClientDataRaw, _ := json.Marshal(map[string]any{
		"type":      "webauthn.create",
		"challenge": creationOpts.Challenge,
		"origin":    "https://app.rawgo.example",
	})
	regCDHash := sha256.Sum256(regClientDataRaw)
	regCredID := []byte("enterprise-yubikey-01")
	regAuthData := buildAuthDataBytes(
		"app.rawgo.example",
		auth.AuthDataFlagUP|auth.AuthDataFlagUV|auth.AuthDataFlagAT,
		1,
		yubiKeyAAGUID,
		regCredID,
		cosePub,
	)
	regSigned := append(bytes.Clone(regAuthData), regCDHash[:]...)
	regDigest := sha256.Sum256(regSigned)
	regSig, _ := ecdsa.SignASN1(rand.Reader, pki.leafPriv, regDigest[:])
	regAttObj, _ := auth.EncodeCBOR(map[string]any{
		"fmt":      "packed",
		"authData": regAuthData,
		"attStmt": map[string]any{
			"alg": auth.COSEAlgES256,
			"sig": regSig,
			"x5c": []any{pki.leafDER, pki.intermediateDER},
		},
	})
	credJSON, _ := json.Marshal(map[string]any{
		"id":    base64.RawURLEncoding.EncodeToString(regCredID),
		"rawId": base64.RawURLEncoding.EncodeToString(regCredID),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(regClientDataRaw),
			"attestationObject": base64.RawURLEncoding.EncodeToString(regAttObj),
			"transports":        []string{"usb", "nfc"},
		},
	})

	var savedCred *auth.PasskeyCredential
	savedCred, err = authn.FinishPasskeyRegistration(ctx, acct.ID, credJSON, "Hardware YubiKey")
	if err != nil {
		t.Fatalf("FinishPasskeyRegistration enterprise: %v", err)
	}
	if savedCred.AAGUID != yubiKeyAAGUID || savedCred.AttestationFormat != auth.AttestationFormatPacked || savedCred.AttestationType != auth.AttestationTypeBasic {
		t.Fatalf("expected populated AAGUID/AttestationFormat/AttestationType, got %+v", savedCred)
	}
}

// ============================================================================
// 4. Representative Benchmarks
// ============================================================================

func BenchmarkOpenID4VPVerifyDirectPostJWT(b *testing.B) {
	now := time.Now().UTC().Truncate(time.Second)
	issuerPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	holderPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	verifierECDHPriv, _ := ecdh.P256().GenerateKey(rand.Reader)

	encKey := auth.JWEKeyMaterial{
		KID:            "bench-vp-enc",
		Alg:            auth.JWEAlgECDHESA256KW,
		Use:            "enc",
		ECDHPrivateKey: verifierECDHPriv,
	}
	srv := newTestOAuth2VerifierServer(b, []auth.JWEKeyMaterial{encKey}, &issuerPriv.PublicKey, nil, "")

	issuedSDJWT, err := auth.IssueSDJWT(issuerPriv, auth.SDJWTIssueOptions{
		Issuer:                   "https://issuer.rawgo.example",
		Subject:                  "acct-bench",
		VerifiableCredentialType: "urn:rawgo:credential:identity:1",
		KID:                      "issuer-key-1",
		Alg:                      "ES256",
		Typ:                      auth.SDJWTTypDC,
		IssuedAt:                 now.Add(-time.Minute),
		ExpiresAt:                now.Add(24 * time.Hour),
		HolderPublicJWK:          p256PublicJWK(&holderPriv.PublicKey),
		SelectiveClaims:          map[string]any{"given_name": "Ada", "email": "ada@rawgo.dev"},
	})
	if err != nil {
		b.Fatalf("IssueSDJWT: %v", err)
	}
	dcql := auth.DCQLQuery{
		Credentials: []auth.DCQLCredentialQuery{
			{
				ID:     "pid_cred",
				Format: auth.SDJWTTypDC,
				Meta:   auth.DCQLCredentialMeta{VCTValues: []string{"urn:rawgo:credential:identity:1"}},
				Claims: []auth.DCQLClaimQuery{{Path: []any{"given_name"}}},
			},
		},
	}

	pubJWK, _ := encKey.PublicJWK()
	pubMat, _ := auth.ParseJWEPublicKeyFromJWK(pubJWK)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sess, err := srv.CreateVPSession(auth.VPCreateSessionRequest{
			ResponseMode: auth.VPResponseModeDirectPostJWT,
			DCQLQuery:    dcql,
		})
		if err != nil {
			b.Fatalf("CreateVPSession: %v", err)
		}
		pres, err := auth.CreateSDJWTPresentation(issuedSDJWT, holderPriv, "ES256", sess.ClientID, sess.Nonce, now)
		if err != nil {
			b.Fatalf("CreateSDJWTPresentation: %v", err)
		}
		jwe, err := auth.EncryptVPAuthorizationResponseJWE(
			auth.VPAuthorizationResponsePayload{
				VPToken: map[string]any{"pid_cred": pres},
				State:   sess.State,
			},
			pubMat,
			auth.JWEAlgECDHESA256KW,
			auth.JWEEncA256GCM,
		)
		if err != nil {
			b.Fatalf("EncryptVPAuthorizationResponseJWE: %v", err)
		}
		if _, err := srv.SubmitVPResponse(auth.VPResponseSubmission{Response: jwe}); err != nil {
			b.Fatalf("SubmitVPResponse: %v", err)
		}
	}
}

func BenchmarkRFC9421SignVerifyECDSAP256(b *testing.B) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	bodyBytes := []byte(`{"order_id":"ord-1001","amount":12500,"currency":"USD"}`)
	fixedNow := time.Unix(1760000000, 0).UTC()
	verifyOpts := auth.HTTPSignatureVerifyOptions{
		VerificationKeys:     map[string]any{"k-p256": &priv.PublicKey},
		RequiredComponents:   []string{"@method", "@path", "content-digest"},
		RequireContentDigest: true,
		Now:                  func() time.Time { return fixedNow },
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, _ := http.NewRequest(http.MethodPost, "https://api.rawgo.example/v1/orders", bytes.NewReader(bodyBytes))
		if err := auth.SignHTTPRequest(req, auth.HTTPSignatureSignOptions{
			KeyID:      "k-p256",
			Alg:        auth.HTTPSigAlgECDSAP256SHA256,
			PrivateKey: priv,
			Components: []string{"@method", "@path", "content-digest"},
			Created:    fixedNow,
			Expires:    fixedNow.Add(5 * time.Minute),
		}); err != nil {
			b.Fatalf("SignHTTPRequest: %v", err)
		}
		if _, err := auth.VerifyHTTPRequestSignature(req, verifyOpts); err != nil {
			b.Fatalf("VerifyHTTPRequestSignature: %v", err)
		}
	}
}

func BenchmarkVerifyWebAuthnPackedAttestation(b *testing.B) {
	now := time.Now().UTC()
	yubiKeyAAGUID := "2fc0579f-8113-47ea-b116-bb5a8db9202a"
	pki := buildTestAttestationPKI(b, yubiKeyAAGUID, false, now)
	credPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cosePub := buildTBECDSACOSEKey(b, &credPriv.PublicKey)
	authData := buildAuthDataBytes(
		"app.rawgo.example",
		auth.AuthDataFlagUP|auth.AuthDataFlagUV|auth.AuthDataFlagAT,
		1,
		yubiKeyAAGUID,
		[]byte("bench-cred-1"),
		cosePub,
	)
	clientDataJSON := []byte(`{"type":"webauthn.create","challenge":"YmVuY2gtY2hhbGxlbmdl","origin":"https://app.rawgo.example"}`)
	cdHash := sha256.Sum256(clientDataJSON)
	signed := append(bytes.Clone(authData), cdHash[:]...)
	digest := sha256.Sum256(signed)
	sig, _ := ecdsa.SignASN1(rand.Reader, pki.leafPriv, digest[:])
	attObj, _ := auth.EncodeCBOR(map[string]any{
		"fmt":      "packed",
		"authData": authData,
		"attStmt": map[string]any{
			"alg": auth.COSEAlgES256,
			"sig": sig,
			"x5c": []any{pki.leafDER, pki.intermediateDER},
		},
	})
	policy := auth.WebAuthnAttestationPolicy{
		RequireAttestation:        true,
		AllowedAttestationFormats: []string{"packed"},
		TrustedAttestationRoots:   pki.rootPool,
		AllowedAAGUIDs:            []string{yubiKeyAAGUID},
		Now:                       now,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := auth.VerifyWebAuthnAttestationObject(attObj, clientDataJSON, policy); err != nil {
			b.Fatalf("VerifyWebAuthnAttestationObject: %v", err)
		}
	}
}
