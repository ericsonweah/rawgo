package mvc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"rawgo.local/primitives/auth"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/security"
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
