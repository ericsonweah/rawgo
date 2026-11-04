package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"rawgo.local/primitives/auth"
)

func TestStandaloneShowcase_EndToEndBrowserAPIAndMFAWorkflows(t *testing.T) {
	srv, err := NewShowcaseServer(auth.TestPasswordHasher())
	if err != nil {
		t.Fatalf("NewShowcaseServer: %v", err)
	}
	handler := srv.Handler()

	// 1. Register a new admin account in tenant "acme"
	regBody, _ := json.Marshal(map[string]any{
		"tenant_id": "acme",
		"email":     "admin@acme.example",
		"password":  "StandaloneAdminPass!2026",
		"roles":     []string{"admin"},
	})
	reqReg := httptest.NewRequest(http.MethodPost, "/register", bytes.NewReader(regBody))
	wReg := httptest.NewRecorder()
	handler.ServeHTTP(wReg, reqReg)
	if wReg.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created on /register, got %d %s", wReg.Code, wReg.Body.String())
	}

	// 2. Retrieve verification challenge from inbox and verify email
	notif, ok := srv.Inbox.LastForTarget("admin@acme.example", auth.PurposeEmailVerification)
	if !ok {
		t.Fatalf("expected verification challenge in inbox")
	}
	verBody, _ := json.Marshal(map[string]any{"token": notif.RawToken})
	reqVer := httptest.NewRequest(http.MethodPost, "/verify-email", bytes.NewReader(verBody))
	wVer := httptest.NewRecorder()
	handler.ServeHTTP(wVer, reqVer)
	if wVer.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /verify-email, got %d %s", wVer.Code, wVer.Body.String())
	}

	// 3. Login with unsafe open-redirect return_to must be rejected (400)
	badLogin, _ := json.Marshal(map[string]any{
		"tenant_id":  "acme",
		"identifier": "admin@acme.example",
		"password":   "StandaloneAdminPass!2026",
		"return_to":  "//evil.example.com/phish",
	})
	reqBadLogin := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(badLogin))
	wBadLogin := httptest.NewRecorder()
	handler.ServeHTTP(wBadLogin, reqBadLogin)
	if wBadLogin.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unsafe return_to, got %d", wBadLogin.Code)
	}

	// 4. Valid login establishes session cookie
	goodLogin, _ := json.Marshal(map[string]any{
		"tenant_id":  "acme",
		"identifier": "admin@acme.example",
		"password":   "StandaloneAdminPass!2026",
		"return_to":  "/projects",
	})
	reqLogin := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(goodLogin))
	wLogin := httptest.NewRecorder()
	handler.ServeHTTP(wLogin, reqLogin)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /login, got %d %s", wLogin.Code, wLogin.Body.String())
	}
	sessionCookie := wLogin.Result().Cookies()[0]

	// 5. Access /admin/audit before MFA (AAL1) -> rejected with 403 Forbidden
	reqAuditAAL1 := httptest.NewRequest(http.MethodGet, "/admin/audit", nil)
	reqAuditAAL1.AddCookie(sessionCookie)
	wAuditAAL1 := httptest.NewRecorder()
	handler.ServeHTTP(wAuditAAL1, reqAuditAAL1)
	if wAuditAAL1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /admin/audit before MFA, got %d", wAuditAAL1.Code)
	}

	// 6. Enroll & Confirm MFA -> elevates session to AAL2
	reqEnroll := httptest.NewRequest(http.MethodPost, "/mfa/enroll", nil)
	reqEnroll.AddCookie(sessionCookie)
	wEnroll := httptest.NewRecorder()
	handler.ServeHTTP(wEnroll, reqEnroll)
	if wEnroll.Code != http.StatusOK {
		t.Fatalf("expected 200 on /mfa/enroll, got %d", wEnroll.Code)
	}
	var ticket auth.MFAEnrollmentTicket
	_ = json.Unmarshal(wEnroll.Body.Bytes(), &ticket)

	totpCode, _, _ := auth.GenerateTOTPCode(ticket.Secret, time.Now().UTC(), ticket.Period, ticket.Digits)
	confirmBody, _ := json.Marshal(map[string]any{"code": totpCode})
	reqConfirm := httptest.NewRequest(http.MethodPost, "/mfa/confirm", bytes.NewReader(confirmBody))
	reqConfirm.AddCookie(sessionCookie)
	wConfirm := httptest.NewRecorder()
	handler.ServeHTTP(wConfirm, reqConfirm)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("expected 200 on /mfa/confirm, got %d %s", wConfirm.Code, wConfirm.Body.String())
	}
	aal2Cookie := wConfirm.Result().Cookies()[0]

	// Now /admin/audit succeeds with 200 OK!
	reqAuditAAL2 := httptest.NewRequest(http.MethodGet, "/admin/audit", nil)
	reqAuditAAL2.AddCookie(aal2Cookie)
	wAuditAAL2 := httptest.NewRecorder()
	handler.ServeHTTP(wAuditAAL2, reqAuditAAL2)
	if wAuditAAL2.Code != http.StatusOK {
		t.Fatalf("expected 200 on /admin/audit with AAL2 session, got %d %s", wAuditAAL2.Code, wAuditAAL2.Body.String())
	}

	// 7. Issue scoped API key and call /api/projects with Bearer header
	keyBody, _ := json.Marshal(map[string]any{
		"name":   "ci-reader",
		"scopes": []string{"projects.read"},
	})
	reqKey := httptest.NewRequest(http.MethodPost, "/api/keys", bytes.NewReader(keyBody))
	reqKey.AddCookie(aal2Cookie)
	wKey := httptest.NewRecorder()
	handler.ServeHTTP(wKey, reqKey)
	if wKey.Code != http.StatusCreated {
		t.Fatalf("expected 201 on /api/keys, got %d", wKey.Code)
	}
	var issued auth.IssuedAPIKey
	_ = json.Unmarshal(wKey.Body.Bytes(), &issued)

	// Same tenant ("acme") succeeds
	reqProj := httptest.NewRequest(http.MethodGet, "/api/projects?tenant_id=acme", nil)
	reqProj.Header.Set("Authorization", "Bearer "+issued.RawKey)
	wProj := httptest.NewRecorder()
	handler.ServeHTTP(wProj, reqProj)
	if wProj.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/projects with Bearer key, got %d %s", wProj.Code, wProj.Body.String())
	}

	// Cross-tenant ("globex") is denied with 403 Forbidden
	reqCross := httptest.NewRequest(http.MethodGet, "/api/projects?tenant_id=globex", nil)
	reqCross.Header.Set("Authorization", "Bearer "+issued.RawKey)
	wCross := httptest.NewRecorder()
	handler.ServeHTTP(wCross, reqCross)
	if wCross.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-tenant /api/projects request, got %d", wCross.Code)
	}
}
