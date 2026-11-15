package auth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGNAPInteractiveLifecycleDetachedJWSAndContinuationReplayRevocation(t *testing.T) {
	t0 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	now := t0

	srv, err := NewGNAPServer(GNAPServerConfig{
		BaseURL:        "https://gnap.rawgo.example",
		ContinueTTL:    10 * time.Minute,
		InteractTTL:    10 * time.Minute,
		AccessTokenTTL: 15 * time.Minute,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewGNAPServer failed: %v", err)
	}
	handler := srv.Handler()

	// Client generates ES256 instance key
	clientPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	clientJWK, clientJKT, err := PublicJWKFromPublicKey(&clientPriv.PublicKey, "client-es256-1")
	if err != nil {
		t.Fatalf("PublicJWKFromPublicKey: %v", err)
	}

	clientNonce := "client-finish-nonce-9f8e7d6c5b4a"
	txPayload := map[string]any{
		"access_token": map[string]any{
			"label": "treasury-api",
			"access": []map[string]any{
				{
					"type":      "payment-initiation",
					"actions":   []string{"create", "read"},
					"locations": []string{"https://api.rawgo.example/payments"},
					"datatypes": []string{"application/json"},
				},
			},
		},
		"client": map[string]any{
			"key": map[string]any{
				"proof": "jwsd",
				"jwk":   clientJWK,
			},
		},
		"interact": map[string]any{
			"start": []string{"redirect", "user_code"},
			"finish": map[string]any{
				"method":      "redirect",
				"uri":         "https://app.client.example/gnap/cb",
				"nonce":       clientNonce,
				"hash_method": "sha-256",
			},
		},
	}
	txBody, _ := json.Marshal(txPayload)

	txURL := "https://gnap.rawgo.example/gnap/tx"
	jwsProof1, err := CreateGNAPDetachedJWS(GNAPDetachedJWSOptions{
		PrivateKey: clientPriv,
		KID:        "client-es256-1",
		Method:     http.MethodPost,
		URI:        txURL,
		Body:       txBody,
		Nonce:      "nonce-tx-0001",
		Created:    now,
	})
	if err != nil {
		t.Fatalf("CreateGNAPDetachedJWS: %v", err)
	}

	// 1. POST /gnap/tx
	req1 := httptest.NewRequest(http.MethodPost, txURL, bytes.NewReader(txBody))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Detached-JWS", jwsProof1)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("POST /gnap/tx status = %d, body = %s", rec1.Code, rec1.Body.String())
	}

	var txResp GNAPTxResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &txResp); err != nil {
		t.Fatalf("decode GNAPTxResponse: %v", err)
	}
	if txResp.Interact == nil || txResp.Interact.Redirect == "" || txResp.Interact.UserCode == "" || txResp.Interact.Finish == "" {
		t.Fatalf("incomplete interact response: %+v", txResp.Interact)
	}
	if txResp.Continue == nil || txResp.Continue.AccessToken.Value == "" {
		t.Fatalf("missing continue handle: %+v", txResp)
	}

	// 1b. Replaying the exact same Detached-JWS nonce must be rejected!
	reqReplay := httptest.NewRequest(http.MethodPost, txURL, bytes.NewReader(txBody))
	reqReplay.Header.Set("Content-Type", "application/json")
	reqReplay.Header.Set("Detached-JWS", jwsProof1)
	recReplay := httptest.NewRecorder()
	handler.ServeHTTP(recReplay, reqReplay)
	if recReplay.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed Detached-JWS nonce, got %d", recReplay.Code)
	}

	// 2. Poll POST /gnap/continue/{id} BEFORE approval -> rotates single-use continuation token!
	contURI := txResp.Continue.URI
	contTok1 := txResp.Continue.AccessToken.Value
	pollJWS, err := CreateGNAPDetachedJWS(GNAPDetachedJWSOptions{
		PrivateKey:  clientPriv,
		KID:         "client-es256-1",
		Method:      http.MethodPost,
		URI:         contURI,
		AccessToken: contTok1,
		Nonce:       "nonce-poll-0002",
		Created:     now,
	})
	if err != nil {
		t.Fatalf("CreateGNAPDetachedJWS poll: %v", err)
	}
	reqPoll := httptest.NewRequest(http.MethodPost, contURI, nil)
	reqPoll.Header.Set("Authorization", "GNAP "+contTok1)
	reqPoll.Header.Set("Detached-JWS", pollJWS)
	recPoll := httptest.NewRecorder()
	handler.ServeHTTP(recPoll, reqPoll)
	if recPoll.Code != http.StatusOK {
		t.Fatalf("poll /gnap/continue status = %d, body = %s", recPoll.Code, recPoll.Body.String())
	}
	var pollResp GNAPTxResponse
	_ = json.Unmarshal(recPoll.Body.Bytes(), &pollResp)
	if pollResp.AccessToken != nil {
		t.Fatalf("expected no access_token before user approval")
	}
	contTok2 := pollResp.Continue.AccessToken.Value
	if contTok2 == "" || contTok2 == contTok1 {
		t.Fatalf("expected rotated continuation token, got %q", contTok2)
	}

	// 3. Approve interaction & verify RFC 9635 §4.2.3 interaction hash!
	approval, err := srv.ApproveInteraction(txResp.TxID, "user:alice-42", nil)
	if err != nil {
		t.Fatalf("ApproveInteraction: %v", err)
	}
	computedHash, err := ComputeGNAPInteractHash(clientNonce, txResp.Interact.Finish, approval.InteractRef, txURL)
	if err != nil {
		t.Fatalf("ComputeGNAPInteractHash: %v", err)
	}
	if computedHash != approval.Hash {
		t.Fatalf("interact hash mismatch: computed=%q expected=%q", computedHash, approval.Hash)
	}
	if err := VerifyGNAPInteractHash(approval.Hash, clientNonce, txResp.Interact.Finish, approval.InteractRef, txURL, "sha-256"); err != nil {
		t.Fatalf("VerifyGNAPInteractHash failed: %v", err)
	}
	if err := VerifyGNAPInteractHash(approval.Hash+"tamper", clientNonce, txResp.Interact.Finish, approval.InteractRef, txURL, "sha-256"); !errors.Is(err, ErrGNAPInteractHashMismatch) {
		t.Fatalf("expected ErrGNAPInteractHashMismatch on tampered hash, got %v", err)
	}

	// 4. Complete continuation with interact_ref & hash -> receive key-bound GNAP access_token!
	contBody, _ := json.Marshal(GNAPContinueRequest{
		InteractRef: approval.InteractRef,
		Hash:        computedHash,
	})
	finJWS, err := CreateGNAPDetachedJWS(GNAPDetachedJWSOptions{
		PrivateKey:  clientPriv,
		KID:         "client-es256-1",
		Method:      http.MethodPost,
		URI:         contURI,
		Body:        contBody,
		AccessToken: contTok2,
		Nonce:       "nonce-fin-0003",
		Created:     now,
	})
	if err != nil {
		t.Fatalf("CreateGNAPDetachedJWS finish: %v", err)
	}
	reqFin := httptest.NewRequest(http.MethodPost, contURI, bytes.NewReader(contBody))
	reqFin.Header.Set("Content-Type", "application/json")
	reqFin.Header.Set("Authorization", "GNAP "+contTok2)
	reqFin.Header.Set("Detached-JWS", finJWS)
	recFin := httptest.NewRecorder()
	handler.ServeHTTP(recFin, reqFin)
	if recFin.Code != http.StatusOK {
		t.Fatalf("finish /gnap/continue status = %d, body = %s", recFin.Code, recFin.Body.String())
	}

	var finResp GNAPTxResponse
	_ = json.Unmarshal(recFin.Body.Bytes(), &finResp)
	if finResp.AccessToken == nil || finResp.AccessToken.Value == "" {
		t.Fatalf("expected key-bound access_token on continuation completion: %+v", finResp)
	}
	at1 := finResp.AccessToken.Value

	// 5. Introspect issued token -> active=true, jkt matches
	intro1 := srv.IntrospectAccessToken(at1)
	if !intro1.Active || intro1.KeyJKT != clientJKT || intro1.Subject != "user:alice-42" || len(intro1.Access) != 1 {
		t.Fatalf("unexpected introspection response: %+v", intro1)
	}

	// 6. Exercise GNAPResourceMiddleware on protected resource endpoint
	resMux := http.NewServeMux()
	resMux.Handle("POST /payments", srv.GNAPResourceMiddleware("payment-initiation", "create")(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			info, ok := GNAPTokenFromContext(r.Context())
			if !ok || info.Subject != "user:alice-42" {
				t.Errorf("missing GNAP token context")
			}
			w.WriteHeader(http.StatusCreated)
		}),
	))
	payBody := []byte(`{"amount":5000,"currency":"USD"}`)
	payURI := "https://api.rawgo.example/payments"
	payJWS, _ := CreateGNAPDetachedJWS(GNAPDetachedJWSOptions{
		PrivateKey:  clientPriv,
		KID:         "client-es256-1",
		Method:      http.MethodPost,
		URI:         payURI,
		Body:        payBody,
		AccessToken: at1,
		Nonce:       "nonce-res-0004",
		Created:     now,
	})
	reqPay := httptest.NewRequest(http.MethodPost, payURI, bytes.NewReader(payBody))
	reqPay.Header.Set("Authorization", "GNAP "+at1)
	reqPay.Header.Set("Detached-JWS", payJWS)
	recPay := httptest.NewRecorder()
	resMux.ServeHTTP(recPay, reqPay)
	if recPay.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created from GNAP resource server, got %d: %s", recPay.Code, recPay.Body.String())
	}

	// 7. Rotate key-bound GNAP access token (/gnap/token/rotate)
	rotURI := "https://gnap.rawgo.example/gnap/token/rotate"
	rotJWS, _ := CreateGNAPDetachedJWS(GNAPDetachedJWSOptions{
		PrivateKey:  clientPriv,
		KID:         "client-es256-1",
		Typ:         GNAPBindingRotationJWSType,
		Method:      http.MethodPost,
		URI:         rotURI,
		AccessToken: at1,
		Nonce:       "nonce-rot-0005",
		Created:     now,
	})
	reqRot := httptest.NewRequest(http.MethodPost, rotURI, nil)
	reqRot.Header.Set("Authorization", "GNAP "+at1)
	reqRot.Header.Set("Detached-JWS", rotJWS)
	recRot := httptest.NewRecorder()
	handler.ServeHTTP(recRot, reqRot)
	if recRot.Code != http.StatusOK {
		t.Fatalf("POST /gnap/token/rotate status = %d, body = %s", recRot.Code, recRot.Body.String())
	}
	var rotBody struct {
		AccessToken GNAPIssuedAccessToken `json:"access_token"`
	}
	_ = json.Unmarshal(recRot.Body.Bytes(), &rotBody)
	at2 := rotBody.AccessToken.Value
	if at2 == "" || at2 == at1 {
		t.Fatalf("expected fresh rotated access token, got %q", at2)
	}
	if srv.IntrospectAccessToken(at1).Active {
		t.Fatalf("expected rotated-out token at1 to be inactive")
	}
	if !srv.IntrospectAccessToken(at2).Active {
		t.Fatalf("expected rotated-in token at2 to be active")
	}

	// 8. CRITICAL SECURITY INVARIANT: Presenting a consumed continuation token (`contTok1`)
	// MUST immediately reject (401) AND revoke the entire grant + active access token `at2`!
	stolenJWS, _ := CreateGNAPDetachedJWS(GNAPDetachedJWSOptions{
		PrivateKey:  clientPriv,
		KID:         "client-es256-1",
		Method:      http.MethodPost,
		URI:         contURI,
		AccessToken: contTok1, // ALREADY CONSUMED!
		Nonce:       "nonce-stolen-0006",
		Created:     now,
	})
	reqStolen := httptest.NewRequest(http.MethodPost, contURI, nil)
	reqStolen.Header.Set("Authorization", "GNAP "+contTok1)
	reqStolen.Header.Set("Detached-JWS", stolenJWS)
	recStolen := httptest.NewRecorder()
	handler.ServeHTTP(recStolen, reqStolen)
	if recStolen.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when presenting consumed continuation token, got %d", recStolen.Code)
	}
	if srv.IntrospectAccessToken(at2).Active {
		t.Fatalf("expected active access token at2 to be IMMEDIATELY revoked upon consumed continuation token replay")
	}
}

func TestGNAPHTTPSigEd25519UserCodeAndRevoke(t *testing.T) {
	now := time.Date(2026, 11, 15, 11, 0, 0, 0, time.UTC)
	srv, err := NewGNAPServer(GNAPServerConfig{
		BaseURL: "https://gnap.rawgo.example",
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewGNAPServer: %v", err)
	}
	handler := srv.Handler()

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	jwk, _, err := PublicJWKFromPublicKey(edPub, "ed-client-1")
	if err != nil {
		t.Fatalf("PublicJWKFromPublicKey: %v", err)
	}

	txReqBody, _ := json.Marshal(map[string]any{
		"access_token": map[string]any{
			"access": []map[string]any{
				{
					"type":      "ledger-audit",
					"actions":   []string{"read"},
					"locations": []string{"https://api.rawgo.example/ledger"},
					"datatypes": []string{"application/xml"},
				},
			},
		},
		"client": map[string]any{
			"key": map[string]any{
				"proof": "httpsig",
				"jwk":   jwk,
			},
		},
		"interact": map[string]any{
			"start": []string{"user_code"},
		},
	})

	txURL := "https://gnap.rawgo.example/gnap/tx"
	reqTx := httptest.NewRequest(http.MethodPost, txURL, bytes.NewReader(txReqBody))
	reqTx.Header.Set("Content-Type", "application/json")
	if err := SignGNAPRequestHTTPSig(reqTx, edPriv, "ed-client-1", "", now); err != nil {
		t.Fatalf("SignGNAPRequestHTTPSig: %v", err)
	}
	recTx := httptest.NewRecorder()
	handler.ServeHTTP(recTx, reqTx)
	if recTx.Code != http.StatusOK {
		t.Fatalf("POST /gnap/tx (httpsig) status = %d: %s", recTx.Code, recTx.Body.String())
	}

	var txResp GNAPTxResponse
	_ = json.Unmarshal(recTx.Body.Bytes(), &txResp)
	if txResp.Interact == nil || len(txResp.Interact.UserCode) != 9 {
		t.Fatalf("expected XXXX-XXXX user_code, got %+v", txResp.Interact)
	}

	// Approve by user_code
	approval, err := srv.ApproveByUserCode(txResp.Interact.UserCode, "auditor:99", nil)
	if err != nil {
		t.Fatalf("ApproveByUserCode: %v", err)
	}

	// Continue via httpsig
	contBody, _ := json.Marshal(GNAPContinueRequest{InteractRef: approval.InteractRef})
	reqCont := httptest.NewRequest(http.MethodPost, txResp.Continue.URI, bytes.NewReader(contBody))
	reqCont.Header.Set("Content-Type", "application/json")
	if err := SignGNAPRequestHTTPSig(reqCont, edPriv, "ed-client-1", txResp.Continue.AccessToken.Value, now); err != nil {
		t.Fatalf("SignGNAPRequestHTTPSig continue: %v", err)
	}
	recCont := httptest.NewRecorder()
	handler.ServeHTTP(recCont, reqCont)
	if recCont.Code != http.StatusOK {
		t.Fatalf("POST /gnap/continue (httpsig) status = %d: %s", recCont.Code, recCont.Body.String())
	}

	var contResp GNAPTxResponse
	_ = json.Unmarshal(recCont.Body.Bytes(), &contResp)
	at := contResp.AccessToken.Value
	if at == "" {
		t.Fatalf("missing issued token")
	}

	// Introspect via HTTP POST /gnap/introspect
	introBody, _ := json.Marshal(map[string]string{"token": at})
	reqIntro := httptest.NewRequest(http.MethodPost, "https://gnap.rawgo.example/gnap/introspect", bytes.NewReader(introBody))
	reqIntro.Header.Set("Content-Type", "application/json")
	recIntro := httptest.NewRecorder()
	handler.ServeHTTP(recIntro, reqIntro)
	var introResp GNAPIntrospectResponse
	_ = json.Unmarshal(recIntro.Body.Bytes(), &introResp)
	if !introResp.Active || introResp.Subject != "auditor:99" {
		t.Fatalf("expected active introspected token, got %+v", introResp)
	}

	// Wrong key proof on /gnap/token/revoke must fail with 401
	_, wrongPriv, _ := ed25519.GenerateKey(rand.Reader)
	revokeURL := "https://gnap.rawgo.example/gnap/token/revoke"
	reqBadRev := httptest.NewRequest(http.MethodPost, revokeURL, nil)
	_ = SignGNAPRequestHTTPSig(reqBadRev, wrongPriv, "ed-client-1", at, now)
	recBadRev := httptest.NewRecorder()
	handler.ServeHTTP(recBadRev, reqBadRev)
	if recBadRev.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong key proof during revoke, got %d", recBadRev.Code)
	}

	// Legitimate key-bound /gnap/token/revoke succeeds and deactivates token
	reqRev := httptest.NewRequest(http.MethodPost, revokeURL, nil)
	_ = SignGNAPRequestHTTPSig(reqRev, edPriv, "ed-client-1", at, now)
	recRev := httptest.NewRecorder()
	handler.ServeHTTP(recRev, reqRev)
	if recRev.Code != http.StatusOK {
		t.Fatalf("POST /gnap/token/revoke status = %d: %s", recRev.Code, recRev.Body.String())
	}
	if srv.IntrospectAccessToken(at).Active {
		t.Fatalf("expected revoked token to report active=false")
	}
}

func TestX25519MLKEM768HybridEnvelopeAndTamperRejection(t *testing.T) {
	pub, priv, err := GenerateX25519MLKEM768KeyPair()
	if err != nil {
		t.Fatalf("GenerateX25519MLKEM768KeyPair: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%v %#v", priv, priv), string(priv.pub.X25519PublicKey)) || !strings.Contains(priv.String(), "REDACTED") {
		t.Fatalf("expected private key String()/GoString() to be redacted: %s", priv.String())
	}

	// Verify binary serialization round-trip of both public and private keys
	pubRaw, err := pub.Bytes()
	if err != nil {
		t.Fatalf("pub.Bytes: %v", err)
	}
	parsedPub, err := ParseX25519MLKEM768PublicKey(pubRaw, pub.KID)
	if err != nil {
		t.Fatalf("ParseX25519MLKEM768PublicKey: %v", err)
	}
	privSeed, err := priv.Bytes()
	if err != nil {
		t.Fatalf("priv.Bytes: %v", err)
	}
	parsedPriv, err := ParseX25519MLKEM768PrivateKey(privSeed, priv.KID())
	if err != nil {
		t.Fatalf("ParseX25519MLKEM768PrivateKey: %v", err)
	}

	plaintext := []byte(`{"sub":"treasury-svc-01","secret":"quantum-safe-settlement-grant"}`)
	aad := []byte("ctx:gnap:treasury:v1")

	env, err := SealHybridPQEnvelope(parsedPub, plaintext, aad)
	if err != nil {
		t.Fatalf("SealHybridPQEnvelope: %v", err)
	}
	if len(env.MLKEMCiphertext) != 1088 || len(env.X25519EphemeralPub) != 32 || len(env.Nonce) != 12 {
		t.Fatalf("unexpected hybrid envelope sizes: mlkem=%d x25519=%d nonce=%d",
			len(env.MLKEMCiphertext), len(env.X25519EphemeralPub), len(env.Nonce))
	}

	opened, err := OpenHybridPQEnvelope(parsedPriv, env, aad)
	if err != nil {
		t.Fatalf("OpenHybridPQEnvelope: %v", err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Fatalf("decrypted payload mismatch: got %q", string(opened))
	}

	// Compact wire round-trip
	compact, err := env.EncodeCompact()
	if err != nil {
		t.Fatalf("EncodeCompact: %v", err)
	}
	decEnv, err := DecodeHybridPQEnvelopeCompact(compact)
	if err != nil {
		t.Fatalf("DecodeHybridPQEnvelopeCompact: %v", err)
	}
	opened2, err := OpenHybridPQEnvelope(priv, decEnv, aad)
	if err != nil || !bytes.Equal(opened2, plaintext) {
		t.Fatalf("compact round-trip failed: %v", err)
	}

	// Exhaustive bit-flip tamper checks across every cryptographic component!
	t.Run("MLKEM768CiphertextBitFlip", func(t *testing.T) {
		for _, idx := range []int{0, 544, 1087} {
			bad := env.Clone()
			bad.MLKEMCiphertext[idx] ^= 0x01
			if _, err := OpenHybridPQEnvelope(priv, bad, aad); !errors.Is(err, ErrInvalidPQHybridEnvelope) {
				t.Fatalf("expected ErrInvalidPQHybridEnvelope on ML-KEM ciphertext bit-flip at %d, got %v", idx, err)
			}
		}
	})

	t.Run("X25519EphemeralShareBitFlip", func(t *testing.T) {
		for _, idx := range []int{0, 15, 31} {
			bad := env.Clone()
			bad.X25519EphemeralPub[idx] ^= 0x04
			if _, err := OpenHybridPQEnvelope(priv, bad, aad); !errors.Is(err, ErrInvalidPQHybridEnvelope) {
				t.Fatalf("expected ErrInvalidPQHybridEnvelope on X25519 share bit-flip at %d, got %v", idx, err)
			}
		}
	})

	t.Run("AADBitFlip", func(t *testing.T) {
		badAAD := bytes.Clone(aad)
		badAAD[len(badAAD)-1] ^= 0x01
		if _, err := OpenHybridPQEnvelope(priv, env, badAAD); !errors.Is(err, ErrInvalidPQHybridEnvelope) {
			t.Fatalf("expected ErrInvalidPQHybridEnvelope on AAD tamper, got %v", err)
		}
	})

	t.Run("GCMTagAndCiphertextBitFlip", func(t *testing.T) {
		// Payload byte flip
		badBody := env.Clone()
		badBody.Ciphertext[0] ^= 0x80
		if _, err := OpenHybridPQEnvelope(priv, badBody, aad); !errors.Is(err, ErrInvalidPQHybridEnvelope) {
			t.Fatalf("expected ErrInvalidPQHybridEnvelope on ciphertext body bit-flip, got %v", err)
		}
		// Final byte of 16-byte GCM authentication tag
		badTag := env.Clone()
		badTag.Ciphertext[len(badTag.Ciphertext)-1] ^= 0x01
		if _, err := OpenHybridPQEnvelope(priv, badTag, aad); !errors.Is(err, ErrInvalidPQHybridEnvelope) {
			t.Fatalf("expected ErrInvalidPQHybridEnvelope on GCM tag bit-flip, got %v", err)
		}
	})

	t.Run("WrongRecipientPrivateKey", func(t *testing.T) {
		_, otherPriv, _ := GenerateX25519MLKEM768KeyPair()
		otherEnv := env.Clone()
		otherEnv.KID = otherPriv.KID()
		if _, err := OpenHybridPQEnvelope(otherPriv, otherEnv, aad); !errors.Is(err, ErrInvalidPQHybridEnvelope) {
			t.Fatalf("expected ErrInvalidPQHybridEnvelope with wrong recipient key, got %v", err)
		}
	})
}

func TestPQHybridConfidentialTokenIssueAndVerify(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	recipientPub, recipientPriv, err := GenerateX25519MLKEM768KeyPair()
	if err != nil {
		t.Fatalf("GenerateX25519MLKEM768KeyPair: %v", err)
	}
	issuerPub, issuerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}

	rights := []AccessRight{{
		Type:      "fx-pvp-settlement",
		Actions:   []string{"execute", "status"},
		Locations: []string{"https://desk.rawgo.example/pvp"},
	}}

	tok, err := IssuePQHybridConfidentialToken(PQHybridTokenIssueOptions{
		Issuer:        "https://gnap.rawgo.example",
		Subject:       "inst:cls-member-07",
		Audience:      "https://desk.rawgo.example",
		IssuedAt:      now,
		TTL:           10 * time.Minute,
		Access:        rights,
		ClientKeyJKT:  "jkt_thumbprint_abc123",
		ExtraClaims:   map[string]any{"tier": "institutional"},
		Signer:        issuerPriv,
		SigningKeyID:  "as-ed25519-k1",
		RecipientPub:  recipientPub,
		AdditionalAAD: []byte("tenant:global-fx"),
	})
	if err != nil {
		t.Fatalf("IssuePQHybridConfidentialToken: %v", err)
	}
	if !strings.HasPrefix(tok, "pqh1.") {
		t.Fatalf("expected pqh1. compact token prefix, got %q", tok)
	}

	verified, err := VerifyPQHybridConfidentialToken(tok, PQHybridTokenVerifyOptions{
		ExpectedIssuer:   "https://gnap.rawgo.example",
		ExpectedAudience: "https://desk.rawgo.example",
		VerifyKey:        issuerPub,
		RecipientPriv:    recipientPriv,
		AdditionalAAD:    []byte("tenant:global-fx"),
		Now:              func() time.Time { return now.Add(2 * time.Minute) },
	})
	if err != nil {
		t.Fatalf("VerifyPQHybridConfidentialToken: %v", err)
	}
	if verified.Subject != "inst:cls-member-07" || verified.ClientKeyJKT != "jkt_thumbprint_abc123" ||
		len(verified.Access) != 1 || verified.Access[0].Type != "fx-pvp-settlement" {
		t.Fatalf("unexpected verified token claims: %+v", verified)
	}

	// Audience mismatch must fail already at envelope AAD decryption!
	if _, err := VerifyPQHybridConfidentialToken(tok, PQHybridTokenVerifyOptions{
		ExpectedIssuer:   "https://gnap.rawgo.example",
		ExpectedAudience: "https://wrong-aud.example",
		VerifyKey:        issuerPub,
		RecipientPriv:    recipientPriv,
		AdditionalAAD:    []byte("tenant:global-fx"),
		Now:              func() time.Time { return now },
	}); !errors.Is(err, ErrInvalidPQHybridEnvelope) {
		t.Fatalf("expected ErrInvalidPQHybridEnvelope on audience AAD mismatch, got %v", err)
	}

	// Expired token must fail with ErrTokenExpired
	if _, err := VerifyPQHybridConfidentialToken(tok, PQHybridTokenVerifyOptions{
		ExpectedIssuer:   "https://gnap.rawgo.example",
		ExpectedAudience: "https://desk.rawgo.example",
		VerifyKey:        issuerPub,
		RecipientPriv:    recipientPriv,
		AdditionalAAD:    []byte("tenant:global-fx"),
		ClockSkew:        5 * time.Second,
		Now:              func() time.Time { return now.Add(20 * time.Minute) },
	}); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}

	// Wrong issuer signature key must fail with ErrInvalidToken
	wrongIssuerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := VerifyPQHybridConfidentialToken(tok, PQHybridTokenVerifyOptions{
		ExpectedIssuer:   "https://gnap.rawgo.example",
		ExpectedAudience: "https://desk.rawgo.example",
		VerifyKey:        wrongIssuerPub,
		RecipientPriv:    recipientPriv,
		AdditionalAAD:    []byte("tenant:global-fx"),
		Now:              func() time.Time { return now },
	}); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken with wrong issuer VerifyKey, got %v", err)
	}
}

func BenchmarkGNAPInteractiveGrantAndRotate(b *testing.B) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	srv, _ := NewGNAPServer(GNAPServerConfig{
		BaseURL: "https://gnap.rawgo.example",
		Now:     func() time.Time { return now },
	})
	handler := srv.Handler()
	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	jwk, _, _ := PublicJWKFromPublicKey(edPub, "bench-ed-1")

	txBody, _ := json.Marshal(map[string]any{
		"access_token": map[string]any{
			"access": []map[string]any{{"type": "payments", "actions": []string{"read"}}},
		},
		"client": map[string]any{
			"key": map[string]any{"proof": "jwsd", "jwk": jwk},
		},
		"interact": map[string]any{
			"start": []string{"redirect"},
			"finish": map[string]any{
				"method": "redirect",
				"uri":    "https://client.example/cb",
				"nonce":  "bench-client-nonce-1234",
			},
		},
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		jwsTx, _ := CreateGNAPDetachedJWS(GNAPDetachedJWSOptions{
			PrivateKey: edPriv,
			KID:        "bench-ed-1",
			Method:     http.MethodPost,
			URI:        "https://gnap.rawgo.example/gnap/tx",
			Body:       txBody,
			Nonce:      fmt.Sprintf("bench-tx-nonce-%d", i),
			Created:    now,
		})
		req := httptest.NewRequest(http.MethodPost, "https://gnap.rawgo.example/gnap/tx", bytes.NewReader(txBody))
		req.Header.Set("Detached-JWS", jwsTx)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		var txResp GNAPTxResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &txResp)
		app, _ := srv.ApproveInteraction(txResp.TxID, "user:bench", nil)

		cBody, _ := json.Marshal(GNAPContinueRequest{InteractRef: app.InteractRef, Hash: app.Hash})
		jwsCont, _ := CreateGNAPDetachedJWS(GNAPDetachedJWSOptions{
			PrivateKey:  edPriv,
			KID:         "bench-ed-1",
			Method:      http.MethodPost,
			URI:         txResp.Continue.URI,
			Body:        cBody,
			AccessToken: txResp.Continue.AccessToken.Value,
			Nonce:       fmt.Sprintf("bench-cont-nonce-%d", i),
			Created:     now,
		})
		reqC := httptest.NewRequest(http.MethodPost, txResp.Continue.URI, bytes.NewReader(cBody))
		reqC.Header.Set("Authorization", "GNAP "+txResp.Continue.AccessToken.Value)
		reqC.Header.Set("Detached-JWS", jwsCont)
		recC := httptest.NewRecorder()
		handler.ServeHTTP(recC, reqC)
	}
}

func BenchmarkX25519MLKEM768SealOpen(b *testing.B) {
	pub, priv, err := GenerateX25519MLKEM768KeyPair()
	if err != nil {
		b.Fatal(err)
	}
	payload := []byte(`{"iss":"https://gnap.rawgo.example","sub":"acct:991","access":[{"type":"payments"}]}`)
	aad := []byte("rawgo-bench-aad")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		env, err := SealHybridPQEnvelope(pub, payload, aad)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := OpenHybridPQEnvelope(priv, env, aad); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPQHybridConfidentialToken(b *testing.B) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	pub, priv, _ := GenerateX25519MLKEM768KeyPair()
	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	rights := []AccessRight{{Type: "payments", Actions: []string{"create"}}}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tok, err := IssuePQHybridConfidentialToken(PQHybridTokenIssueOptions{
			Issuer:       "https://gnap.rawgo.example",
			Subject:      "user:bench",
			Audience:     "https://api.rawgo.example",
			IssuedAt:     now,
			TTL:          15 * time.Minute,
			Access:       rights,
			Signer:       edPriv,
			RecipientPub: pub,
		})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := VerifyPQHybridConfidentialToken(tok, PQHybridTokenVerifyOptions{
			ExpectedIssuer:   "https://gnap.rawgo.example",
			ExpectedAudience: "https://api.rawgo.example",
			VerifyKey:        edPub,
			RecipientPriv:    priv,
			Now:              func() time.Time { return now },
		}); err != nil {
			b.Fatal(err)
		}
	}
}
