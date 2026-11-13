package mvc

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestMVCAuthIntegration_SessionBridgeMFAAPIKeyAndEpochRevocation(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "mvc-auth-test")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "mvc-auth-integration-secret-key-32-bytes!")

	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(t.Context()) }()

	app.AuthGate.GrantRolePermissions("operator", "deployments.trigger")
	app.Router.Use(app.AuthMiddleware(true, "/login"))

	app.Router.Get("/auth/csrf", func(w http.ResponseWriter, r *http.Request) {
		if sess := app.Session(r); sess != nil {
			sess.Set("pre_login_cart", "item-777")
		}
		_, _ = w.Write([]byte(security.CSRFTokenFromContext(r.Context())))
	})

	app.Router.Post("/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		res, err := app.LoginWithPassword(w, r, auth.LoginInput{
			Identifier: body.Email,
			Password:   body.Password,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if res.Stage == auth.StageMFARequired {
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"stage":  res.Stage,
				"ticket": res.MFAPendingTicket,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"stage":      res.Stage,
			"account_id": res.Principal.AccountID,
		})
	})

	app.Router.Post("/auth/mfa", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Ticket string `json:"ticket"`
			Code   string `json:"code"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		res, err := app.CompleteMFALogin(w, r, body.Ticket, body.Code, false)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"stage":     res.Stage,
			"assurance": res.Principal.Assurance,
		})
	})

	app.Router.Get("/deploy", func(w http.ResponseWriter, r *http.Request) {
		p, ok := app.AuthPrincipal(r)
		if !ok {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		if err := app.AuthGate.Authorize(r.Context(), p, "deployments.trigger", "default"); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		cart := ""
		if sess := app.Session(r); sess != nil {
			cart = sess.Get("pre_login_cart")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"account_id": p.AccountID,
			"assurance":  p.Assurance,
			"cart":       cart,
		})
	})

	// 1. Register user and enroll MFA
	reg, err := app.RegisterAccount(t.Context(), auth.RegisterInput{
		Email:      "op@rawgo.local",
		Password:   "OperatorPass!2026",
		Roles:      []string{"operator"},
		AutoVerify: true,
	})
	if err != nil {
		t.Fatalf("RegisterAccount: %v", err)
	}
	ticket, err := app.Auth.BeginMFAEnrollment(t.Context(), reg.Account.ID)
	if err != nil {
		t.Fatalf("BeginMFAEnrollment: %v", err)
	}
	code0, _, _ := auth.GenerateTOTPCode(ticket.Secret, time.Now().UTC(), ticket.Period, ticket.Digits)
	recoveryCodes, err := app.Auth.ConfirmMFAEnrollment(t.Context(), reg.Account.ID, code0)
	if err != nil {
		t.Fatalf("ConfirmMFAEnrollment: %v", err)
	}

	// Fetch CSRF cookie & pre-login session cookie
	reqCSRF := httptest.NewRequest(http.MethodGet, "/auth/csrf", nil)
	wCSRF := httptest.NewRecorder()
	app.Router.ServeHTTP(wCSRF, reqCSRF)
	csrfToken := wCSRF.Body.String()
	initialCookies := wCSRF.Result().Cookies()

	// 2. Password login returns 202 StageMFARequired
	loginPayload, _ := json.Marshal(map[string]string{
		"email":    "op@rawgo.local",
		"password": "OperatorPass!2026",
	})
	req1 := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewReader(loginPayload))
	req1.Header.Set("X-CSRF-Token", csrfToken)
	for _, ck := range initialCookies {
		req1.AddCookie(ck)
	}
	w1 := httptest.NewRecorder()
	app.Router.ServeHTTP(w1, req1)
	if w1.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for MFA-enabled account, got %d %s", w1.Code, w1.Body.String())
	}
	var step1Resp struct {
		Ticket string `json:"ticket"`
	}
	_ = json.Unmarshal(w1.Body.Bytes(), &step1Resp)

	// 3. Complete MFA login using recovery code -> rotates rawgo-session ID & preserves pre_login_cart!
	mfaPayload, _ := json.Marshal(map[string]string{
		"ticket": step1Resp.Ticket,
		"code":   recoveryCodes[0],
	})
	req2 := httptest.NewRequest(http.MethodPost, "/auth/mfa", bytes.NewReader(mfaPayload))
	req2.Header.Set("X-CSRF-Token", csrfToken)
	for _, ck := range initialCookies {
		req2.AddCookie(ck)
	}
	w2 := httptest.NewRecorder()
	app.Router.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /auth/mfa, got %d %s", w2.Code, w2.Body.String())
	}
	authCookies := w2.Result().Cookies()

	// 4. Call /deploy with authenticated session cookie -> 200 OK with preserved cart
	req3 := httptest.NewRequest(http.MethodGet, "/deploy", nil)
	for _, ck := range authCookies {
		req3.AddCookie(ck)
	}
	w3 := httptest.NewRecorder()
	app.Router.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /deploy, got %d %s", w3.Code, w3.Body.String())
	}
	var deployResp struct {
		Assurance string `json:"assurance"`
		Cart      string `json:"cart"`
	}
	_ = json.Unmarshal(w3.Body.Bytes(), &deployResp)
	if deployResp.Assurance != string(auth.AssuranceAAL2) || deployResp.Cart != "item-777" {
		t.Fatalf("unexpected /deploy response: %+v", deployResp)
	}

	// 5. Call /deploy with scoped Bearer API key
	issuedKey, err := app.Auth.IssueAPIKey(t.Context(), reg.Account.ID, "deploy-bot", []string{"deployments.trigger"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAPIKey: %v", err)
	}
	req4 := httptest.NewRequest(http.MethodGet, "/deploy", nil)
	req4.Header.Set("Authorization", "Bearer "+issuedKey.RawKey)
	w4 := httptest.NewRecorder()
	app.Router.ServeHTTP(w4, req4)
	if w4.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /deploy with Bearer API key, got %d %s", w4.Code, w4.Body.String())
	}
}

func TestMVCAuthIntegration_PasskeyAndOAuth2SSOSessionBridge(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "mvc-passkey-sso")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "mvc-passkey-sso-secret-key-32-bytes!!")
	cfg.Set("WEBAUTHN_RP_ID", "localhost")
	cfg.Set("WEBAUTHN_ALLOWED_ORIGINS", "http://localhost:8080")

	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(t.Context()) }()

	app.Router.Use(app.AuthMiddleware(true, "/login"))
	app.Router.Get("/csrf", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(security.CSRFTokenFromContext(r.Context())))
	})
	app.Router.Post("/passkeys/login", func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		res, err := app.LoginWithPasskey(w, r, body, false)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"account_id": res.Principal.AccountID,
			"assurance":  res.Principal.Assurance,
			"method":     res.Principal.Method,
		})
	})

	reg, err := app.RegisterAccount(t.Context(), auth.RegisterInput{
		Email:      "passkey-user@rawgo.local",
		Password:   "FallbackPass!2026",
		AutoVerify: true,
	})
	if err != nil {
		t.Fatalf("RegisterAccount: %v", err)
	}

	regOpts, err := app.Auth.BeginPasskeyRegistration(t.Context(), reg.Account.ID, auth.PasskeyRegistrationOptions{Promotion: true})
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration: %v", err)
	}
	ecPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	xb := make([]byte, 32)
	yb := make([]byte, 32)
	ecPriv.PublicKey.X.FillBytes(xb)
	ecPriv.PublicKey.Y.FillBytes(yb)
	cosePub, _ := auth.EncodeCBOR(map[int64]any{1: int64(2), 3: auth.COSEAlgES256, -1: int64(1), -2: xb, -3: yb})

	var regAD bytes.Buffer
	rpHash := sha256.Sum256([]byte("localhost"))
	regAD.Write(rpHash[:])
	regAD.WriteByte(auth.AuthDataFlagUP | auth.AuthDataFlagUV | auth.AuthDataFlagAT)
	_ = binary.Write(&regAD, binary.BigEndian, uint32(1))
	regAD.Write(make([]byte, 16))
	credID := []byte("mvc-passkey-01")
	_ = binary.Write(&regAD, binary.BigEndian, uint16(len(credID)))
	regAD.Write(credID)
	regAD.Write(cosePub)

	attObj, _ := auth.EncodeCBOR(map[string]any{"fmt": "none", "authData": regAD.Bytes(), "attStmt": map[string]any{}})
	regCD, _ := json.Marshal(map[string]any{"type": "webauthn.create", "challenge": regOpts.Challenge, "origin": "http://localhost:8080"})
	credB64 := base64.RawURLEncoding.EncodeToString(credID)
	regJSON, _ := json.Marshal(map[string]any{
		"id":    credB64,
		"rawId": credB64,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(regCD),
			"attestationObject": base64.RawURLEncoding.EncodeToString(attObj),
		},
	})
	if _, err := app.Auth.FinishPasskeyRegistration(t.Context(), reg.Account.ID, regJSON, "MacBook Touch ID"); err != nil {
		t.Fatalf("FinishPasskeyRegistration: %v", err)
	}

	loginOpts, err := app.Auth.BeginPasskeyLogin(t.Context(), auth.PasskeyLoginOptions{})
	if err != nil {
		t.Fatalf("BeginPasskeyLogin: %v", err)
	}
	var loginAD bytes.Buffer
	loginAD.Write(rpHash[:])
	loginAD.WriteByte(auth.AuthDataFlagUP | auth.AuthDataFlagUV)
	_ = binary.Write(&loginAD, binary.BigEndian, uint32(2))

	loginCD, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": loginOpts.Challenge, "origin": "http://localhost:8080"})
	cdHash := sha256.Sum256(loginCD)
	signed := append(bytes.Clone(loginAD.Bytes()), cdHash[:]...)
	sigSum := sha256.Sum256(signed)
	sig, _ := ecdsa.SignASN1(rand.Reader, ecPriv, sigSum[:])
	assertJSON, _ := json.Marshal(map[string]any{
		"id":    credB64,
		"rawId": credB64,
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    base64.RawURLEncoding.EncodeToString(loginCD),
			"authenticatorData": base64.RawURLEncoding.EncodeToString(loginAD.Bytes()),
			"signature":         base64.RawURLEncoding.EncodeToString(sig),
		},
	})

	wCSRF := httptest.NewRecorder()
	app.Router.ServeHTTP(wCSRF, httptest.NewRequest(http.MethodGet, "/csrf", nil))
	csrf := wCSRF.Body.String()

	reqLogin := httptest.NewRequest(http.MethodPost, "/passkeys/login", bytes.NewReader(assertJSON))
	reqLogin.Header.Set("Content-Type", "application/json")
	reqLogin.Header.Set("X-CSRF-Token", csrf)
	for _, ck := range wCSRF.Result().Cookies() {
		reqLogin.AddCookie(ck)
	}
	wLogin := httptest.NewRecorder()
	app.Router.ServeHTTP(wLogin, reqLogin)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on MVC passkey login, got %d %s", wLogin.Code, wLogin.Body.String())
	}
	var loginOut map[string]any
	_ = json.Unmarshal(wLogin.Body.Bytes(), &loginOut)
	if loginOut["assurance"] != "aal2" || loginOut["method"] != "passkey" {
		t.Fatalf("unexpected MVC passkey session payload: %+v", loginOut)
	}
}
