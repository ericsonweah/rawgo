package auth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestOpenID4VCI10FullLifecycleAndOpenID4VPComposition(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	currentNow := now
	issuerKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey issuer: %v", err)
	}

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                 "https://issuer.rawgo.example",
		CredentialSigningKey:   issuerKey,
		CredentialSigningKID:   "issuer-vci-p256-1",
		CredentialSigningAlg:   "ES256",
		UseVCISubpathEndpoints: true,
		VPTrustedIssuerKeys:    &issuerKey.PublicKey,
		Clock:                  func() time.Time { return currentNow },
		Clients: []OAuthClientConfig{
			{
				ClientID:          "wallet-client",
				Public:            true,
				RedirectURIs:      []string{"https://wallet.rawgo.example/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode, GrantTypePreAuthorizedCode},
				AllowedScopes:     []string{"openid", "profile", "email"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	_, statusURI, err := srv.RegisterStatusList("vci-main", 128, 2)
	if err != nil {
		t.Fatalf("RegisterStatusList: %v", err)
	}

	handler := srv.Handler()

	// 1. Discover OpenID4VCI 1.0 Credential Issuer Metadata (`GET /.well-known/openid-credential-issuer`).
	metaReq := httptest.NewRequest(http.MethodGet, "/.well-known/openid-credential-issuer", nil)
	metaRec := httptest.NewRecorder()
	handler.ServeHTTP(metaRec, metaReq)
	if metaRec.Code != http.StatusOK {
		t.Fatalf("metadata status=%d body=%s", metaRec.Code, metaRec.Body.String())
	}
	var meta CredentialIssuerMetadata
	if err := json.Unmarshal(metaRec.Body.Bytes(), &meta); err != nil {
		t.Fatalf("decode metadata: %v", err)
	}
	if meta.CredentialIssuer != "https://issuer.rawgo.example" ||
		meta.CredentialEndpoint != "https://issuer.rawgo.example/oauth/vci/credential" ||
		meta.BatchCredentialEndpoint != "https://issuer.rawgo.example/oauth/vci/batch_credential" ||
		meta.DeferredCredentialEndpoint != "https://issuer.rawgo.example/oauth/vci/deferred_credential" ||
		meta.NonceEndpoint != "https://issuer.rawgo.example/oauth/vci/nonce" {
		t.Fatalf("unexpected OpenID4VCI 1.0 metadata endpoints: %+v", meta)
	}
	sdCfg, okSD := meta.CredentialConfigurationsSupported["IdentityCredential"]
	mdocCfg, okMDOC := meta.CredentialConfigurationsSupported["MobileDrivingLicense"]
	if !okSD || sdCfg.Format != CredentialFormatSDJWTVC || !okMDOC || mdocCfg.Format != CredentialFormatMSOMDOC {
		t.Fatalf("missing dc+sd-jwt or mso_mdoc credential configurations: %+v", meta.CredentialConfigurationsSupported)
	}
	if len(sdCfg.CryptographicBindingMethodsSupported) < 2 || len(sdCfg.ProofTypesSupported["jwt"].ProofSigningAlgValuesSupported) != 2 {
		t.Fatalf("unexpected binding methods or proof algs: %+v", sdCfg)
	}

	// 2. Create Credential Offer (`pre-authorized_code` + `tx_code` PIN + `authorization_code` issuer_state).
	offer, offerURI, err := srv.CreateCredentialOffer(CredentialOfferOptions{
		CredentialConfigurationIDs: []string{"IdentityCredential", "MobileDrivingLicense"},
		IncludePreAuthorizedCode:   true,
		TxCode: &TxCodeSpec{
			InputMode:   "numeric",
			Length:      6,
			Description: "Enter the 6-digit verification PIN",
		},
		TxCodeValue:              "482910",
		IncludeAuthorizationCode: true,
		IssuerState:              "iss-state-vci-01",
		Subject:                  "holder-alice-01",
		TenantID:                 "acme-gov",
		Claims: map[string]any{
			"given_name":  "Alice",
			"family_name": "Holder",
			"age_over_21": true,
		},
		MDOCNameSpaces: map[string]map[string]any{
			MDOCDefaultNamespaceMDL: {
				"family_name":     "Holder",
				"given_name":      "Alice",
				"document_number": "DL-998877",
				"age_over_21":     true,
			},
		},
		Status: &StatusListReference{
			URI: statusURI,
			Idx: 7,
		},
	})
	if err != nil {
		t.Fatalf("CreateCredentialOffer: %v", err)
	}
	if strings.Contains(offerURI, "482910") {
		t.Fatalf("secret TxCodeValue MUST NOT appear in serialized credential offer URI: %s", offerURI)
	}
	parsedOffer, err := ParseCredentialOffer(offerURI)
	if err != nil {
		t.Fatalf("ParseCredentialOffer: %v", err)
	}
	if parsedOffer.Grants == nil || parsedOffer.Grants.PreAuthorizedCode == nil || parsedOffer.Grants.AuthorizationCode == nil {
		t.Fatalf("expected both pre-authorized_code and authorization_code grants in offer: %+v", parsedOffer)
	}
	pac := parsedOffer.Grants.PreAuthorizedCode.PreAuthorizedCode

	// 3a. Missing tx_code -> 400 invalid_grant.
	postTokenForm := func(vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	missingTxRec := postTokenForm(url.Values{
		"grant_type":          {GrantTypePreAuthorizedCode},
		"pre-authorized_code": {pac},
		"client_id":           {"wallet-client"},
	})
	if missingTxRec.Code != http.StatusBadRequest || !strings.Contains(missingTxRec.Body.String(), `"invalid_grant"`) {
		t.Fatalf("expected 400 invalid_grant on missing tx_code, got %d %s", missingTxRec.Code, missingTxRec.Body.String())
	}

	// 3b. Wrong tx_code -> 400 invalid_grant.
	wrongTxRec := postTokenForm(url.Values{
		"grant_type":          {GrantTypePreAuthorizedCode},
		"pre-authorized_code": {pac},
		"tx_code":             {"000000"},
		"client_id":           {"wallet-client"},
	})
	if wrongTxRec.Code != http.StatusBadRequest || !strings.Contains(wrongTxRec.Body.String(), `"invalid_grant"`) {
		t.Fatalf("expected 400 invalid_grant on wrong tx_code, got %d %s", wrongTxRec.Code, wrongTxRec.Body.String())
	}

	// 3c. Valid pre-authorized_code + tx_code -> 200 OK with access_token + fresh c_nonce!
	validTokenRec := postTokenForm(url.Values{
		"grant_type":          {GrantTypePreAuthorizedCode},
		"pre-authorized_code": {pac},
		"tx_code":             {"482910"},
		"client_id":           {"wallet-client"},
	})
	if validTokenRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on valid pre-authorized_code, got %d %s", validTokenRec.Code, validTokenRec.Body.String())
	}
	var tokResp TokenResponse
	if err := json.Unmarshal(validTokenRec.Body.Bytes(), &tokResp); err != nil {
		t.Fatalf("decode TokenResponse: %v", err)
	}
	if tokResp.AccessToken == "" || tokResp.CNonce == "" || tokResp.CNonceExpiresIn <= 0 {
		t.Fatalf("expected access_token + c_nonce in pre-authorized_code response: %+v", tokResp)
	}

	// 3d. Replaying pre-authorized_code MUST fail with 400 invalid_grant!
	replayPACRec := postTokenForm(url.Values{
		"grant_type":          {GrantTypePreAuthorizedCode},
		"pre-authorized_code": {pac},
		"tx_code":             {"482910"},
		"client_id":           {"wallet-client"},
	})
	if replayPACRec.Code != http.StatusBadRequest || !strings.Contains(replayPACRec.Body.String(), `"invalid_grant"`) {
		t.Fatalf("expected 400 invalid_grant on pre-authorized_code replay, got %d %s", replayPACRec.Code, replayPACRec.Body.String())
	}

	// 4. Single credential issuance (`dc+sd-jwt`) using c_nonce from token endpoint + ES256 header jwk.
	holderSDKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	holderSDJWK, _, _ := publicJWKFromSignerOrVerifier(&holderSDKey.PublicKey, "")
	delete(holderSDJWK, "use")
	delete(holderSDJWK, "alg")
	delete(holderSDJWK, "kid")

	sdProofJWT, err := signCompactAsymmetricJWS(
		map[string]any{
			"typ": OpenID4VCIProofJWTType,
			"alg": "ES256",
			"jwk": holderSDJWK,
		},
		map[string]any{
			"iss":   "wallet-client",
			"aud":   offer.CredentialIssuer,
			"iat":   currentNow.Unix(),
			"nonce": tokResp.CNonce,
		},
		"ES256",
		holderSDKey,
	)
	if err != nil {
		t.Fatal(err)
	}

	singleReqBody, _ := json.Marshal(CredentialRequest{
		CredentialConfigurationID: "IdentityCredential",
		Proof: &CredentialProof{
			ProofType: "jwt",
			JWT:       sdProofJWT,
		},
	})
	singleReq := httptest.NewRequest(http.MethodPost, "/oauth/vci/credential", bytes.NewReader(singleReqBody))
	singleReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	singleReq.Header.Set("Content-Type", "application/json")
	singleRec := httptest.NewRecorder()
	handler.ServeHTTP(singleRec, singleReq)
	if singleRec.Code != http.StatusOK {
		t.Fatalf("single dc+sd-jwt issuance failed: %d %s", singleRec.Code, singleRec.Body.String())
	}
	var singleCredResp CredentialResponse
	if err := json.Unmarshal(singleRec.Body.Bytes(), &singleCredResp); err != nil {
		t.Fatal(err)
	}
	if singleCredResp.Format != CredentialFormatSDJWTVC || singleCredResp.Credential == "" || singleCredResp.CNonce == "" {
		t.Fatalf("unexpected single CredentialResponse: %+v", singleCredResp)
	}

	// 5. Batch credential issuance (`POST /oauth/vci/batch_credential`) issuing BOTH `dc+sd-jwt` (Ed25519 did:jwk)
	// and `mso_mdoc` (ES256 P-256) bound to distinct holder keys using a fresh c_nonce from POST /oauth/vci/nonce!
	nonceReq := httptest.NewRequest(http.MethodPost, "/oauth/vci/nonce", nil)
	nonceRec := httptest.NewRecorder()
	handler.ServeHTTP(nonceRec, nonceReq)
	if nonceRec.Code != http.StatusOK || nonceRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("POST /oauth/vci/nonce failed: %d", nonceRec.Code)
	}
	var nonceResp struct {
		CNonce string `json:"c_nonce"`
	}
	_ = json.Unmarshal(nonceRec.Body.Bytes(), &nonceResp)

	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	edJWK, _, _ := publicJWKFromSignerOrVerifier(edPub, "")
	delete(edJWK, "use")
	delete(edJWK, "alg")
	delete(edJWK, "kid")
	edJWKJSON, _ := json.Marshal(edJWK)
	didJWK := "did:jwk:" + base64.RawURLEncoding.EncodeToString(edJWKJSON) + "#0"

	batchProof1, err := signCompactAsymmetricJWS(
		map[string]any{
			"typ": OpenID4VCIProofJWTType,
			"alg": "EdDSA",
			"kid": didJWK,
		},
		map[string]any{
			"iss":   "wallet-client",
			"aud":   offer.CredentialIssuer,
			"iat":   currentNow.Unix(),
			"nonce": nonceResp.CNonce,
		},
		"EdDSA",
		edPriv,
	)
	if err != nil {
		t.Fatal(err)
	}

	mdocDeviceKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	mdocDeviceJWK, _, _ := publicJWKFromSignerOrVerifier(&mdocDeviceKey.PublicKey, "")
	delete(mdocDeviceJWK, "use")
	delete(mdocDeviceJWK, "alg")
	delete(mdocDeviceJWK, "kid")

	batchProof2, err := signCompactAsymmetricJWS(
		map[string]any{
			"typ": OpenID4VCIProofJWTType,
			"alg": "ES256",
			"jwk": mdocDeviceJWK,
		},
		map[string]any{
			"iss":   "wallet-client",
			"aud":   offer.CredentialIssuer,
			"iat":   currentNow.Unix(),
			"nonce": nonceResp.CNonce,
		},
		"ES256",
		mdocDeviceKey,
	)
	if err != nil {
		t.Fatal(err)
	}

	batchBody, _ := json.Marshal(BatchCredentialRequest{
		CredentialRequests: []CredentialRequest{
			{
				CredentialConfigurationID: "IdentityCredential",
				Proof:                     &CredentialProof{ProofType: "jwt", JWT: batchProof1},
			},
			{
				CredentialConfigurationID: "MobileDrivingLicense",
				Proof:                     &CredentialProof{ProofType: "jwt", JWT: batchProof2},
			},
		},
	})
	batchHTTPReq := httptest.NewRequest(http.MethodPost, "/oauth/vci/batch_credential", bytes.NewReader(batchBody))
	batchHTTPReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	batchHTTPReq.Header.Set("Content-Type", "application/json")
	batchRec := httptest.NewRecorder()
	handler.ServeHTTP(batchRec, batchHTTPReq)
	if batchRec.Code != http.StatusOK {
		t.Fatalf("batch_credential failed: %d %s", batchRec.Code, batchRec.Body.String())
	}
	var batchResp BatchCredentialResponse
	if err := json.Unmarshal(batchRec.Body.Bytes(), &batchResp); err != nil {
		t.Fatal(err)
	}
	if len(batchResp.CredentialResponses) != 2 ||
		batchResp.CredentialResponses[0].Format != CredentialFormatSDJWTVC ||
		batchResp.CredentialResponses[1].Format != CredentialFormatMSOMDOC {
		t.Fatalf("unexpected batch responses: %+v", batchResp)
	}
	issuedMDOC := batchResp.CredentialResponses[1].Credential

	// 6. Deferred credential issuance (`202 Accepted` -> `issuance_pending` -> `CompleteDeferredCredential` -> `200 OK`).
	defProof, _ := signCompactAsymmetricJWS(
		map[string]any{"typ": OpenID4VCIProofJWTType, "alg": "ES256", "jwk": holderSDJWK},
		map[string]any{"iss": "wallet-client", "aud": offer.CredentialIssuer, "iat": currentNow.Unix(), "nonce": batchResp.CNonce},
		"ES256",
		holderSDKey,
	)
	defInitBody, _ := json.Marshal(CredentialRequest{
		CredentialConfigurationID: "IdentityCredential",
		Deferred:                  true,
		Proof:                     &CredentialProof{ProofType: "jwt", JWT: defProof},
	})
	defInitReq := httptest.NewRequest(http.MethodPost, "/oauth/vci/credential", bytes.NewReader(defInitBody))
	defInitReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	defInitRec := httptest.NewRecorder()
	handler.ServeHTTP(defInitRec, defInitReq)
	if defInitRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for deferred issuance, got %d %s", defInitRec.Code, defInitRec.Body.String())
	}
	var defInitResp CredentialResponse
	_ = json.Unmarshal(defInitRec.Body.Bytes(), &defInitResp)
	if defInitResp.TransactionID == "" {
		t.Fatalf("missing transaction_id in 202 Accepted response")
	}

	pollDefBody, _ := json.Marshal(DeferredCredentialRequest{TransactionID: defInitResp.TransactionID})
	pollPendingReq := httptest.NewRequest(http.MethodPost, "/oauth/vci/deferred_credential", bytes.NewReader(pollDefBody))
	pollPendingReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	pollPendingRec := httptest.NewRecorder()
	handler.ServeHTTP(pollPendingRec, pollPendingReq)
	if pollPendingRec.Code != http.StatusBadRequest || !strings.Contains(pollPendingRec.Body.String(), `"issuance_pending"`) {
		t.Fatalf("expected 400 issuance_pending before completion, got %d %s", pollPendingRec.Code, pollPendingRec.Body.String())
	}

	if err := srv.CompleteDeferredCredential(defInitResp.TransactionID, nil); err != nil {
		t.Fatalf("CompleteDeferredCredential: %v", err)
	}
	pollReadyReq := httptest.NewRequest(http.MethodPost, "/oauth/vci/deferred_credential", bytes.NewReader(pollDefBody))
	pollReadyReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	pollReadyRec := httptest.NewRecorder()
	handler.ServeHTTP(pollReadyRec, pollReadyReq)
	if pollReadyRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on ready deferred credential, got %d %s", pollReadyRec.Code, pollReadyRec.Body.String())
	}
	var redeemedResp CredentialResponse
	_ = json.Unmarshal(pollReadyRec.Body.Bytes(), &redeemedResp)
	if redeemedResp.Credential == "" {
		t.Fatalf("expected minted credential in deferred response")
	}

	// 7. End-to-End OpenID4VP 1.0 Presentation of BOTH the issued `dc+sd-jwt` AND `mso_mdoc` credentials!
	vpSess, err := srv.CreateVPSession(VPCreateSessionRequest{
		DCQLQuery: DCQLQuery{
			Credentials: []DCQLCredentialQuery{
				{
					ID:     "cred_sdjwt",
					Format: CredentialFormatSDJWTVC,
					Meta:   DCQLCredentialMeta{VCTValues: []string{defaultCredentialVCT}},
					Claims: []DCQLClaimQuery{
						{Path: []any{"given_name"}},
						{Path: []any{"age_over_21"}},
					},
				},
				{
					ID:     "cred_mdl",
					Format: CredentialFormatMSOMDOC,
					Meta:   DCQLCredentialMeta{DoctypeValue: MDOCDefaultDocTypeMDL},
					Claims: []DCQLClaimQuery{
						{Path: []any{MDOCDefaultNamespaceMDL, "document_number"}},
						{Path: []any{MDOCDefaultNamespaceMDL, "age_over_21"}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateVPSession: %v", err)
	}

	filteredSD, err := SelectSDJWTDisclosures(singleCredResp.Credential, []string{"given_name", "age_over_21"})
	if err != nil {
		t.Fatalf("SelectSDJWTDisclosures: %v", err)
	}
	sdPresentation, err := CreateSDJWTPresentation(
		filteredSD,
		holderSDKey,
		"ES256",
		vpSess.ClientID,
		vpSess.Nonce,
		currentNow,
	)
	if err != nil {
		t.Fatalf("CreateSDJWTPresentation: %v", err)
	}

	mdocPresentation, err := CreateMDOCDevicePresentation(MDOCPresentationOptions{
		MDOC: issuedMDOC,
		SelectiveClaims: map[string][]string{
			MDOCDefaultNamespaceMDL: {"document_number", "age_over_21"},
		},
		DeviceSigner: mdocDeviceKey,
		ClientID:     vpSess.ClientID,
		ResponseURI:  vpSess.ResponseURI,
		Nonce:        vpSess.Nonce,
	})
	if err != nil {
		t.Fatalf("CreateMDOCDevicePresentation: %v", err)
	}

	vpTokenJSON, _ := json.Marshal(map[string]any{
		"cred_sdjwt": sdPresentation,
		"cred_mdl":   mdocPresentation,
	})
	vpForm := url.Values{
		"state":    {vpSess.State},
		"vp_token": {string(vpTokenJSON)},
	}
	vpRespReq := httptest.NewRequest(http.MethodPost, "/oauth/vp/response", strings.NewReader(vpForm.Encode()))
	vpRespReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	vpRespRec := httptest.NewRecorder()
	handler.ServeHTTP(vpRespRec, vpRespReq)
	if vpRespRec.Code != http.StatusOK {
		t.Fatalf("OpenID4VP response failed: %d %s", vpRespRec.Code, vpRespRec.Body.String())
	}

	vpResult, err := srv.GetVPResult(vpSess.RequestID)
	if err != nil || vpResult.Status != VPSessionStatusVerified {
		t.Fatalf("GetVPResult failed: err=%v result=%+v", err, vpResult)
	}
	if vpResult.Credentials["cred_sdjwt"].Claims["given_name"] != "Alice" {
		t.Fatalf("unexpected verified SD-JWT claims: %#v", vpResult.Credentials["cred_sdjwt"].Claims)
	}
	mdlVerified := vpResult.MDOCCredentials["cred_mdl"]
	if mdlVerified == nil || mdlVerified.NameSpaces[MDOCDefaultNamespaceMDL]["document_number"] != "DL-998877" {
		t.Fatalf("unexpected verified mdoc claims: %#v", mdlVerified)
	}
}

func TestOpenID4VCINegativeKeyProofVectors(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	holderKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	holderJWK, _, _ := publicJWKFromSignerOrVerifier(&holderKey.PublicKey, "")
	delete(holderJWK, "use")
	delete(holderJWK, "alg")
	delete(holderJWK, "kid")

	issuer := "https://issuer.rawgo.example"
	used := map[string]bool{}
	consumeOnce := func(n string) bool {
		if n != "fresh-cnonce-1" || used[n] {
			return false
		}
		used[n] = true
		return true
	}

	validProof, err := signCompactAsymmetricJWS(
		map[string]any{"typ": OpenID4VCIProofJWTType, "alg": "ES256", "jwk": holderJWK},
		map[string]any{"aud": issuer, "iat": now.Unix(), "nonce": "fresh-cnonce-1"},
		"ES256",
		holderKey,
	)
	if err != nil {
		t.Fatal(err)
	}
	vp, err := VerifyOpenID4VCIKeyProof(validProof, issuer, consumeOnce)
	if err != nil || vp.Alg != "ES256" {
		t.Fatalf("expected valid proof to pass, got err=%v", err)
	}

	// 1. Replayed c_nonce MUST fail with invalid_proof!
	if _, err := VerifyOpenID4VCIKeyProof(validProof, issuer, consumeOnce); !errors.Is(err, ErrInvalidCredentialProof) || !strings.Contains(err.Error(), "invalid_proof") {
		t.Fatalf("expected invalid_proof on replayed c_nonce, got %v", err)
	}

	// 2. Wrong audience MUST fail!
	wrongAudProof, _ := signCompactAsymmetricJWS(
		map[string]any{"typ": OpenID4VCIProofJWTType, "alg": "ES256", "jwk": holderJWK},
		map[string]any{"aud": "https://evil.example", "iat": now.Unix(), "nonce": "fresh-cnonce-2"},
		"ES256",
		holderKey,
	)
	if _, err := VerifyOpenID4VCIKeyProof(wrongAudProof, issuer, func(string) bool { return true }); !errors.Is(err, ErrInvalidCredentialProof) {
		t.Fatalf("expected invalid_proof on wrong aud, got %v", err)
	}

	// 3. alg: "none" MUST fail!
	noneHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"typ":"openid4vci-proof+jwt","alg":"none"}`))
	nonePay := base64.RawURLEncoding.EncodeToString([]byte(`{"aud":"https://issuer.rawgo.example","iat":` + jsonNumberStr(now.Unix()) + `,"nonce":"n1"}`))
	if _, err := VerifyOpenID4VCIKeyProof(noneHdr+"."+nonePay+".sig", issuer, func(string) bool { return true }); !errors.Is(err, ErrInvalidCredentialProof) {
		t.Fatalf("expected alg:none rejection, got %v", err)
	}

	// 4. Symmetric alg: "HS256" MUST fail!
	hsHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"typ":"openid4vci-proof+jwt","alg":"HS256"}`))
	mac := hmac.New(sha256.New, []byte("0123456789abcdef0123456789abcdef"))
	_, _ = mac.Write([]byte(hsHdr + "." + nonePay))
	hsSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if _, err := VerifyOpenID4VCIKeyProof(hsHdr+"."+nonePay+"."+hsSig, issuer, func(string) bool { return true }); !errors.Is(err, ErrInvalidCredentialProof) {
		t.Fatalf("expected symmetric HS256 rejection, got %v", err)
	}

	// 5. Private key material "d" leaked inside header jwk MUST fail!
	jwkWithPrivate := map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   holderJWK["x"],
		"y":   holderJWK["y"],
		"d":   base64.RawURLEncoding.EncodeToString(holderKey.D.Bytes()),
	}
	privLeakProof, _ := signCompactAsymmetricJWS(
		map[string]any{"typ": OpenID4VCIProofJWTType, "alg": "ES256", "jwk": jwkWithPrivate},
		map[string]any{"aud": issuer, "iat": now.Unix(), "nonce": "n2"},
		"ES256",
		holderKey,
	)
	if _, err := VerifyOpenID4VCIKeyProof(privLeakProof, issuer, func(string) bool { return true }); !errors.Is(err, ErrInvalidCredentialProof) {
		t.Fatalf("expected rejection when private 'd' is embedded in proof header jwk, got %v", err)
	}
}

func TestTokenExchangeRFC8693MultiHopDelegationAndDownscoping(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 13, 0, 0, 0, time.UTC)

	edgeSecret := "edge-gateway-secret-0123456789abcdef"
	riskSecret := "risk-service-secret-0123456789abcdef"
	rogueSecret := "rogue-service-secret-0123456789abcdef"

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer: "https://auth.rawgo.example",
		Clock:  func() time.Time { return now },
		TokenExchangePolicy: &TokenExchangePolicy{
			AllowImpersonation: false,
			AllowedAudiences: []string{
				"https://risk.internal.example",
				"https://ledger.internal.example",
			},
			IssuedTokenTTL: 3 * time.Minute,
		},
		Clients: []OAuthClientConfig{
			{
				ClientID:          "edge-gateway",
				ClientSecretHash:  HashClientSecretSHA256(edgeSecret),
				AllowedGrantTypes: []string{GrantTypeClientCredentials, GrantTypeTokenExchange},
				AllowedScopes:     []string{"svc:act"},
			},
			{
				ClientID:          "risk-service",
				ClientSecretHash:  HashClientSecretSHA256(riskSecret),
				AllowedGrantTypes: []string{GrantTypeClientCredentials, GrantTypeTokenExchange},
				AllowedScopes:     []string{"svc:act"},
			},
			{
				ClientID:          "rogue-service",
				ClientSecretHash:  HashClientSecretSHA256(rogueSecret),
				AllowedGrantTypes: []string{GrantTypeClientCredentials, GrantTypeTokenExchange},
				AllowedScopes:     []string{"svc:act"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}
	handler := srv.Handler()

	// Mint initial User subject_token constrained with `may_act` allowing ONLY `edge-gateway` as first hop!
	userToken, err := srv.MintSubjectTokenWithMayAct(
		"user-alice-99",
		"web-spa",
		"openid orders:read orders:write payments:initiate",
		map[string]any{
			"sub":       "edge-gateway",
			"client_id": "edge-gateway",
		},
		15*time.Minute,
	)
	if err != nil {
		t.Fatalf("MintSubjectTokenWithMayAct: %v", err)
	}

	// Obtain actor tokens for EdgeGateway, RiskService, and RogueService.
	edgeActorResp, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeClientCredentials,
		ClientID:     "edge-gateway",
		ClientSecret: edgeSecret,
		Scopes:       []string{"svc:act"},
	})
	if err != nil {
		t.Fatal(err)
	}
	riskActorResp, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeClientCredentials,
		ClientID:     "risk-service",
		ClientSecret: riskSecret,
		Scopes:       []string{"svc:act"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rogueActorResp, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeClientCredentials,
		ClientID:     "rogue-service",
		ClientSecret: rogueSecret,
		Scopes:       []string{"svc:act"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. RogueService attempting to exchange Alice's token MUST fail `may_act` enforcement (`access_denied`)!
	rogueForm := url.Values{
		"grant_type":         {GrantTypeTokenExchange},
		"subject_token":      {userToken},
		"subject_token_type": {TokenTypeAccessToken},
		"actor_token":        {rogueActorResp.AccessToken},
		"actor_token_type":   {TokenTypeAccessToken},
		"audience":           {"https://risk.internal.example"},
		"scope":              {"orders:read"},
	}
	rogueReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(rogueForm.Encode()))
	rogueReq.SetBasicAuth("rogue-service", rogueSecret)
	rogueReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rogueRec := httptest.NewRecorder()
	handler.ServeHTTP(rogueRec, rogueReq)
	if rogueRec.Code != http.StatusBadRequest || !strings.Contains(rogueRec.Body.String(), `"access_denied"`) {
		t.Fatalf("expected 400 access_denied on may_act violation, got %d %s", rogueRec.Code, rogueRec.Body.String())
	}

	// 2. Scope privilege escalation (`orders:admin` not in subject_token) MUST fail with `invalid_scope`!
	escalateForm := url.Values{
		"grant_type":         {GrantTypeTokenExchange},
		"subject_token":      {userToken},
		"subject_token_type": {TokenTypeAccessToken},
		"actor_token":        {edgeActorResp.AccessToken},
		"actor_token_type":   {TokenTypeAccessToken},
		"audience":           {"https://risk.internal.example"},
		"scope":              {"orders:read orders:admin"},
	}
	escReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(escalateForm.Encode()))
	escReq.SetBasicAuth("edge-gateway", edgeSecret)
	escReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	escRec := httptest.NewRecorder()
	handler.ServeHTTP(escRec, escReq)
	if escRec.Code != http.StatusBadRequest || !strings.Contains(escRec.Body.String(), `"invalid_scope"`) {
		t.Fatalf("expected 400 invalid_scope on privilege escalation, got %d %s", escRec.Code, escRec.Body.String())
	}

	// 3. Disallowed target audience MUST fail with `invalid_target`!
	badAudForm := url.Values{
		"grant_type":         {GrantTypeTokenExchange},
		"subject_token":      {userToken},
		"subject_token_type": {TokenTypeAccessToken},
		"actor_token":        {edgeActorResp.AccessToken},
		"actor_token_type":   {TokenTypeAccessToken},
		"audience":           {"https://untrusted.external.example"},
		"scope":              {"orders:read"},
	}
	badAudReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(badAudForm.Encode()))
	badAudReq.SetBasicAuth("edge-gateway", edgeSecret)
	badAudReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badAudRec := httptest.NewRecorder()
	handler.ServeHTTP(badAudRec, badAudReq)
	if badAudRec.Code != http.StatusBadRequest || !strings.Contains(badAudRec.Body.String(), `"invalid_target"`) {
		t.Fatalf("expected 400 invalid_target on disallowed audience, got %d %s", badAudRec.Code, badAudRec.Body.String())
	}

	// 4. Hop 1 (`User -> EdgeGateway -> RiskService`): downscoped to `orders:read payments:initiate`.
	hop1Form := url.Values{
		"grant_type":           {GrantTypeTokenExchange},
		"subject_token":        {userToken},
		"subject_token_type":   {TokenTypeAccessToken},
		"actor_token":          {edgeActorResp.AccessToken},
		"actor_token_type":     {TokenTypeAccessToken},
		"requested_token_type": {TokenTypeAccessToken},
		"audience":             {"https://risk.internal.example"},
		"scope":                {"orders:read payments:initiate"},
	}
	hop1Req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(hop1Form.Encode()))
	hop1Req.SetBasicAuth("edge-gateway", edgeSecret)
	hop1Req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hop1Rec := httptest.NewRecorder()
	handler.ServeHTTP(hop1Rec, hop1Req)
	if hop1Rec.Code != http.StatusOK {
		t.Fatalf("Hop 1 token exchange failed: %d %s", hop1Rec.Code, hop1Rec.Body.String())
	}
	var hop1Resp TokenResponse
	_ = json.Unmarshal(hop1Rec.Body.Bytes(), &hop1Resp)
	if hop1Resp.IssuedTokenType != TokenTypeAccessToken || hop1Resp.TokenType != "Bearer" || hop1Resp.ExpiresIn != 180 {
		t.Fatalf("unexpected Hop 1 TokenResponse: %+v", hop1Resp)
	}

	// 5. Hop 2 (`EdgeGateway-delegated token -> RiskService -> LedgerService`): further downscoped to `orders:read`!
	hop2Form := url.Values{
		"grant_type":         {GrantTypeTokenExchange},
		"subject_token":      {hop1Resp.AccessToken},
		"subject_token_type": {TokenTypeAccessToken},
		"actor_token":        {riskActorResp.AccessToken},
		"actor_token_type":   {TokenTypeAccessToken},
		"resource":           {"https://ledger.internal.example"},
		"scope":              {"orders:read"},
	}
	hop2Req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(hop2Form.Encode()))
	hop2Req.SetBasicAuth("risk-service", riskSecret)
	hop2Req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hop2Rec := httptest.NewRecorder()
	handler.ServeHTTP(hop2Rec, hop2Req)
	if hop2Rec.Code != http.StatusOK {
		t.Fatalf("Hop 2 token exchange failed: %d %s", hop2Rec.Code, hop2Rec.Body.String())
	}
	var hop2Resp TokenResponse
	_ = json.Unmarshal(hop2Rec.Body.Bytes(), &hop2Resp)

	hop2Claims, err := srv.VerifyAccessToken(
		ctx,
		hop2Resp.AccessToken,
		"https://auth.rawgo.example",
		"https://ledger.internal.example",
		[]string{"orders:read"},
	)
	if err != nil {
		t.Fatalf("VerifyAccessToken on Hop 2 token: %v", err)
	}
	if hop2Claims.Subject != "user-alice-99" || hop2Claims.Scope != "orders:read" {
		t.Fatalf("unexpected Hop 2 subject/scope: %+v", hop2Claims)
	}

	chain := ExtractDelegationChain(map[string]any{"act": hop2Claims.Act})
	if len(chain) != 2 ||
		chain[0].Subject != "risk-service" || chain[0].ClientID != "risk-service" ||
		chain[1].Subject != "edge-gateway" || chain[1].ClientID != "edge-gateway" {
		t.Fatalf("expected 2-hop nested act chain [risk-service -> edge-gateway], got %+v", chain)
	}
}

func TestCAEPAndSharedSignalsLifecycleAndMiddleware(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 14, 0, 0, 0, time.UTC)
	currentNow := now

	ssfKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ssfPubJWK, _, _ := publicJWKFromSignerOrVerifier(&ssfKey.PublicKey, "ssf-key-1")

	// 1. Standalone IssueSecurityEventToken & VerifySecurityEventToken across subject identifier formats.
	setStr, err := IssueSecurityEventToken(SETIssueOptions{
		Signer:         ssfKey,
		KID:            "ssf-key-1",
		Issuer:         "https://idp.rawgo.example",
		Audience:       []string{"https://rp.rawgo.example"},
		IssuedAt:       currentNow,
		TransactionID:  "txn-caep-001",
		SubjectID:      SETSubjectID{Format: "iss_sub", Iss: "https://idp.rawgo.example", Sub: "acct-caep-1"},
		Events: map[string]map[string]any{
			CAEPEventSessionRevoked: {"reason": "admin_action"},
		},
	})
	if err != nil {
		t.Fatalf("IssueSecurityEventToken: %v", err)
	}
	verifiedSET, err := VerifySecurityEventToken(setStr, SETVerifyOptions{
		VerificationKey:  ssfPubJWK,
		ExpectedIssuer:   "https://idp.rawgo.example",
		ExpectedAudience: "https://rp.rawgo.example",
		Now:              func() time.Time { return currentNow },
	})
	if err != nil || verifiedSET.SubjectID.Sub != "acct-caep-1" {
		t.Fatalf("VerifySecurityEventToken failed: err=%v set=%+v", err, verifiedSET)
	}
	if _, hasExp := verifiedSET.RawClaims["exp"]; hasExp {
		t.Fatalf("RFC 8417 §2.2: exp MUST be omitted by default in secevent+jwt")
	}

	// Regular access/ID tokens MUST be strictly rejected when passed to VerifySecurityEventToken!
	forgedRegularJWT, _ := signCompactAsymmetricJWS(
		map[string]any{"alg": "ES256", "typ": "at+jwt", "kid": "ssf-key-1"},
		map[string]any{
			"iss":    "https://idp.rawgo.example",
			"aud":    "https://rp.rawgo.example",
			"jti":    "at-1",
			"iat":    currentNow.Unix(),
			"events": map[string]any{CAEPEventSessionRevoked: map[string]any{}},
			"sub_id": map[string]any{"format": "opaque", "id": "u1"},
		},
		"ES256",
		ssfKey,
	)
	if _, err := VerifySecurityEventToken(forgedRegularJWT, SETVerifyOptions{
		VerificationKey: ssfPubJWK,
		Now:             func() time.Time { return currentNow },
	}); !errors.Is(err, ErrInvalidSecurityEventToken) {
		t.Fatalf("expected regular access token typ=at+jwt to be rejected as SET, got %v", err)
	}

	// 2. Stand up OAuth2Server + Receiver Enforcer for RFC 8935 Push, RFC 8936 Poll, and CAEPMiddleware!
	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:               "https://idp.rawgo.example",
		CredentialSigningKey: ssfKey,
		CredentialSigningKID: "ssf-key-1",
		Clock:                func() time.Time { return currentNow },
		Clients: []OAuthClientConfig{
			{
				ClientID:          "spa-client",
				Public:            true,
				RedirectURIs:      []string{"https://app.rawgo.example/cb"},
				AllowedGrantTypes: []string{GrantTypeAuthorizationCode},
				AllowedScopes:     []string{"openid", "payments:transfer"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()

	// Create a downstream RP CAEPStateCache + RFC 8935 Push receiver httptest.Server!
	rpEnforcer := NewCAEPStateCache()
	rpReceiverHub := NewCAEPStreamHub(CAEPStreamHubConfig{
		Issuer:          "https://idp.rawgo.example",
		VerificationKey: ssfPubJWK,
		Enforcer:        rpEnforcer,
		Now:             func() time.Time { return currentNow },
	})
	pushReceiverSrv := httptest.NewServer(rpReceiverHub.PushReceiverHandler(SETVerifyOptions{
		VerificationKey:  ssfPubJWK,
		ExpectedIssuer:   "https://idp.rawgo.example",
		ExpectedAudience: "https://rp.rawgo.example",
		Now:              func() time.Time { return currentNow },
	}))
	defer pushReceiverSrv.Close()

	// Register BOTH an RFC 8936 Poll stream AND an RFC 8935 Push stream via POST /oauth/ssf/streams!
	createStreamReq := func(cfg CAEPStreamConfig) CAEPStreamConfig {
		b, _ := json.Marshal(cfg)
		r := httptest.NewRequest(http.MethodPost, "/oauth/ssf/streams", bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST /oauth/ssf/streams status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out CAEPStreamConfig
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	pollStream := createStreamReq(CAEPStreamConfig{
		Audience:       []string{"https://rp.rawgo.example"},
		DeliveryMethod: SSFDeliveryMethodPoll,
	})
	_ = createStreamReq(CAEPStreamConfig{
		Audience:       []string{"https://rp.rawgo.example"},
		DeliveryMethod: SSFDeliveryMethodPush,
		EndpointURL:    pushReceiverSrv.URL,
	})

	// Issue a valid AAL3 Passkey access token (valid for 15 minutes: exp > now).
	pkceVerifier := "caep-pkce-verifier-0123456789abcdefghijklmnopqrstuvwxyz"
	authzResp, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:            "spa-client",
		AccountID:           "acct-caep-live",
		RedirectURI:         "https://app.rawgo.example/cb",
		ResponseType:        "code",
		Scopes:              []string{"openid", "payments:transfer"},
		CodeChallenge:       ComputePKCES256Challenge(pkceVerifier),
		CodeChallengeMethod: "S256",
		ACR:                 ACRPhishingResistantHardware,
		AuthTime:            currentNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	tokResp, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeAuthorizationCode,
		ClientID:     "spa-client",
		Code:         authzResp.Code,
		RedirectURI:  "https://app.rawgo.example/cb",
		CodeVerifier: pkceVerifier,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Build an independent token inspector that validates the JWT signature & expiration without server-side revocation
	// so we explicitly prove CAEPMiddleware + rpEnforcer enforces real-time assurance downgrade & revocation on an unexpired JWT!
	statelessInspector := StepUpTokenInspectorFunc(func(r *http.Request) (*StepUpTokenInfo, error) {
		rawTok := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		claims, err := srv.parseAndVerifyAccessTokenJWT(rawTok)
		if err != nil || currentNow.Unix() >= claims.ExpiresAt {
			return nil, ErrInvalidToken
		}
		return stepUpInfoFromClaims(claims), nil
	})

	protected := CAEPMiddleware(
		rpEnforcer,
		statelessInspector,
		StepUpPolicy{
			RequiredACRs: []string{ACRPhishingResistantHardware},
			Scope:        "payments:transfer",
			Now:          func() time.Time { return currentNow },
		},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}),
	)

	callProtected := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/wire-transfer", nil)
		req.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		return rec
	}

	// Baseline: AAL3 token succeeds with 200 OK.
	if rec := callProtected(); rec.Code != http.StatusOK {
		t.Fatalf("expected initial 200 OK, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Advance clock +10s (token still has 14m50s before exp!) and publish CAEP `assurance-level-change` downgrading ACR to AAL1!
	// This automatically pushes via RFC 8935 (`application/secevent+jwt` -> `202 Accepted`) to `rpEnforcer` AND queues on `pollStream`!
	currentNow = currentNow.Add(10 * time.Second)
	pub1, err := srv.CAEPStreamHub().PublishCAEPEvent(ctx, PublishCAEPEventRequest{
		EventType: CAEPEventAssuranceLevelChange,
		SubjectID: SETSubjectID{
			Format: "iss_sub",
			Iss:    "https://idp.rawgo.example",
			Sub:    "acct-caep-live",
		},
		EventPayload: map[string]any{
			"previous_level":    ACRPhishingResistantHardware,
			"current_level":     ACRPassword,
			"change_direction":  "decrease",
			"initiating_entity": "policy",
		},
	})
	if err != nil {
		t.Fatalf("PublishCAEPEvent assurance-level-change: %v", err)
	}

	// Immediately call protected endpoint with the SAME unexpired token -> MUST get 401 RFC 9470 Step-Up challenge!
	downgradeRec := callProtected()
	wwwAuthStepUp := downgradeRec.Header().Get("WWW-Authenticate")
	if downgradeRec.Code != http.StatusUnauthorized ||
		!strings.Contains(wwwAuthStepUp, `error="insufficient_user_authentication"`) ||
		!strings.Contains(wwwAuthStepUp, `acr_values="`+ACRPhishingResistantHardware+`"`) {
		t.Fatalf("expected 401 RFC 9470 step-up challenge after CAEP assurance downgrade, got %d WWW-Authenticate=%q body=%s",
			downgradeRec.Code, wwwAuthStepUp, downgradeRec.Body.String())
	}

	// 4. Advance clock +10s and publish CAEP `session-revoked`!
	currentNow = currentNow.Add(10 * time.Second)
	pub2, err := srv.CAEPStreamHub().PublishCAEPEvent(ctx, PublishCAEPEventRequest{
		EventType: CAEPEventSessionRevoked,
		SubjectID: SETSubjectID{
			Format: "iss_sub",
			Iss:    "https://idp.rawgo.example",
			Sub:    "acct-caep-live",
		},
		EventPayload: map[string]any{
			"initiating_entity": "admin",
			"reason_admin":      "compromised_endpoint",
		},
	})
	if err != nil {
		t.Fatalf("PublishCAEPEvent session-revoked: %v", err)
	}

	// Immediately call protected endpoint -> MUST get 401 `error="invalid_token", error_description="caep_session_revoked"`!
	revokedRec := callProtected()
	wwwAuthRevoked := revokedRec.Header().Get("WWW-Authenticate")
	if revokedRec.Code != http.StatusUnauthorized ||
		!strings.Contains(wwwAuthRevoked, `error="invalid_token"`) ||
		!strings.Contains(wwwAuthRevoked, `error_description="caep_session_revoked"`) {
		t.Fatalf("expected 401 caep_session_revoked, got %d WWW-Authenticate=%q body=%s",
			revokedRec.Code, wwwAuthRevoked, revokedRec.Body.String())
	}

	// Also confirm OAuth2Server.VerifyAccessToken itself immediately rejects the revoked subject's unexpired token!
	if _, err := srv.VerifyAccessToken(ctx, tokResp.AccessToken, "", "", nil); !errors.Is(err, ErrCAEPSessionRevoked) {
		t.Fatalf("expected VerifyAccessToken to return ErrCAEPSessionRevoked, got %v", err)
	}

	// 5. Exercise RFC 8936 Poll + Ack lifecycle (`maxEvents: 1` -> `moreAvailable: true`, then `ack` both SETs -> empty!).
	returnImm := true
	poll1Body, _ := json.Marshal(SSFPollRequest{
		StreamID:          pollStream.StreamID,
		MaxEvents:         1,
		ReturnImmediately: &returnImm,
	})
	poll1Req := httptest.NewRequest(http.MethodPost, "/oauth/ssf/poll", bytes.NewReader(poll1Body))
	poll1Rec := httptest.NewRecorder()
	handler.ServeHTTP(poll1Rec, poll1Req)
	if poll1Rec.Code != http.StatusOK {
		t.Fatalf("poll 1 status=%d body=%s", poll1Rec.Code, poll1Rec.Body.String())
	}
	var poll1Resp SSFPollResponse
	_ = json.Unmarshal(poll1Rec.Body.Bytes(), &poll1Resp)
	if len(poll1Resp.Sets) != 1 || !poll1Resp.MoreAvailable || poll1Resp.Sets[pub1.JWTID] == "" {
		t.Fatalf("expected 1 SET (pub1) and moreAvailable=true, got %+v", poll1Resp)
	}

	// Ack pub1 and fetch next batch -> receives pub2 with moreAvailable=false.
	poll2Body, _ := json.Marshal(SSFPollRequest{
		StreamID:          pollStream.StreamID,
		Ack:               []string{pub1.JWTID},
		MaxEvents:         10,
		ReturnImmediately: &returnImm,
	})
	poll2Req := httptest.NewRequest(http.MethodPost, "/oauth/ssf/poll", bytes.NewReader(poll2Body))
	poll2Rec := httptest.NewRecorder()
	handler.ServeHTTP(poll2Rec, poll2Req)
	var poll2Resp SSFPollResponse
	_ = json.Unmarshal(poll2Rec.Body.Bytes(), &poll2Resp)
	if len(poll2Resp.Sets) != 1 || poll2Resp.MoreAvailable || poll2Resp.Sets[pub2.JWTID] == "" {
		t.Fatalf("expected 1 remaining SET (pub2) and moreAvailable=false, got %+v", poll2Resp)
	}

	// Ack pub2 -> queue is now completely empty!
	poll3Body, _ := json.Marshal(SSFPollRequest{
		StreamID:          pollStream.StreamID,
		Ack:               []string{pub2.JWTID},
		ReturnImmediately: &returnImm,
	})
	poll3Req := httptest.NewRequest(http.MethodPost, "/oauth/ssf/poll", bytes.NewReader(poll3Body))
	poll3Rec := httptest.NewRecorder()
	handler.ServeHTTP(poll3Rec, poll3Req)
	var poll3Resp SSFPollResponse
	_ = json.Unmarshal(poll3Rec.Body.Bytes(), &poll3Resp)
	if len(poll3Resp.Sets) != 0 || poll3Resp.MoreAvailable {
		t.Fatalf("expected empty poll queue after acknowledging all SETs, got %+v", poll3Resp)
	}
}

func BenchmarkOpenID4VCIIssueSDJWT(b *testing.B) {
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 15, 0, 0, 0, time.UTC)
	issuerKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	holderKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	holderJWK, _, _ := publicJWKFromSignerOrVerifier(&holderKey.PublicKey, "")
	delete(holderJWK, "use")
	delete(holderJWK, "alg")
	delete(holderJWK, "kid")

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:               "https://issuer.rawgo.example",
		CredentialSigningKey: issuerKey,
		Clock:                func() time.Time { return now },
	})
	if err != nil {
		b.Fatal(err)
	}
	tokenClaims := &AccessTokenClaims{
		Issuer:    "https://issuer.rawgo.example",
		Subject:   "holder-bench-1",
		ClientID:  "wallet-bench",
		TenantID:  "acme",
		JWTID:     "at_bench_1",
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(time.Hour).Unix(),
	}
	principal := &Principal{
		AccountID:   "holder-bench-1",
		Email:       "holder@rawgo.example",
		Username:    "holder1",
		DisplayName: "Bench Holder",
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cNonce, _, err := srv.IssueCredentialNonce()
		if err != nil {
			b.Fatal(err)
		}
		proofJWT, err := signCompactAsymmetricJWS(
			map[string]any{"typ": OpenID4VCIProofJWTType, "alg": "ES256", "jwk": holderJWK},
			map[string]any{"iss": "wallet-bench", "aud": "https://issuer.rawgo.example", "iat": now.Unix(), "nonce": cNonce},
			"ES256",
			holderKey,
		)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := srv.issueVerifiableCredentialInternal(ctx, principal, tokenClaims, CredentialRequest{
			CredentialConfigurationID: "IdentityCredential",
			Proof:                     &CredentialProof{ProofType: "jwt", JWT: proofJWT},
		}, true); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTokenExchangeRFC8693(b *testing.B) {
	now := time.Date(2026, 11, 15, 15, 0, 0, 0, time.UTC)
	signingKey := []byte("0123456789abcdef0123456789abcdef-rfc8693-key")

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:     "https://auth.rawgo.example",
		SigningKey: signingKey,
		Clock:      func() time.Time { return now },
	})
	if err != nil {
		b.Fatal(err)
	}
	subjToken, err := srv.MintSubjectTokenWithMayAct(
		"user-bench-99",
		"spa-app",
		"openid orders:read orders:write",
		map[string]any{"sub": "edge-gateway", "client_id": "edge-gateway"},
		time.Hour,
	)
	if err != nil {
		b.Fatal(err)
	}
	actorToken, err := srv.MintSubjectTokenWithMayAct(
		"edge-gateway",
		"edge-gateway",
		"svc:act",
		nil,
		time.Hour,
	)
	if err != nil {
		b.Fatal(err)
	}

	policy := TokenExchangePolicy{
		Issuer:           "https://auth.rawgo.example",
		SigningKey:       signingKey,
		AllowedAudiences: []string{"https://orders.internal.example"},
		IssuedTokenTTL:   5 * time.Minute,
		Now:              func() time.Time { return now },
	}
	req := TokenExchangeRequest{
		GrantType:        GrantTypeTokenExchange,
		ClientID:         "edge-gateway",
		SubjectToken:     subjToken,
		SubjectTokenType: TokenTypeAccessToken,
		ActorToken:       actorToken,
		ActorTokenType:   TokenTypeAccessToken,
		Audience:         "https://orders.internal.example",
		Scopes:           []string{"orders:read"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ExchangeToken(req, policy); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCAEPVerifySETAndEnforce(b *testing.B) {
	now := time.Date(2026, 11, 15, 15, 0, 0, 0, time.UTC)
	_, ssfPriv, _ := ed25519.GenerateKey(rand.Reader)
	ssfPubJWK, _, _ := publicJWKFromSignerOrVerifier(ssfPriv.Public(), "ssf-ed25519-1")

	setJWT, err := IssueSecurityEventToken(SETIssueOptions{
		Signer:   ssfPriv,
		KID:      "ssf-ed25519-1",
		Issuer:   "https://idp.rawgo.example",
		Audience: []string{"https://rp.rawgo.example"},
		IssuedAt: now,
		SubjectID: SETSubjectID{
			Format: "iss_sub",
			Iss:    "https://idp.rawgo.example",
			Sub:    "acct-bench-caep",
		},
		Events: map[string]map[string]any{
			CAEPEventSessionRevoked: {"event_timestamp": now.Unix()},
		},
	})
	if err != nil {
		b.Fatal(err)
	}

	cache := NewCAEPStateCache()
	verifyOpts := SETVerifyOptions{
		VerificationKey:  ssfPubJWK,
		ExpectedIssuer:   "https://idp.rawgo.example",
		ExpectedAudience: "https://rp.rawgo.example",
		Now:              func() time.Time { return now },
	}
	claims := &AccessTokenClaims{
		Issuer:    "https://idp.rawgo.example",
		Subject:   "acct-bench-caep",
		IssuedAt:  now.Unix() - 30,
		AuthTime:  now.Unix() - 30,
		ExpiresAt: now.Unix() + 900,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		verified, err := VerifySecurityEventToken(setJWT, verifyOpts)
		if err != nil {
			b.Fatal(err)
		}
		cache.IngestVerifiedSET(verified)
		if err := cache.CheckAccessTokenClaims(claims); !errors.Is(err, ErrCAEPSessionRevoked) {
			b.Fatalf("expected ErrCAEPSessionRevoked, got %v", err)
		}
	}
}

func jsonNumberStr(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
