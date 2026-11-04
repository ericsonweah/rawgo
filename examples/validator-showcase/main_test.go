package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidatorShowcaseEndToEnd(t *testing.T) {
	srv, err := NewShowcaseServer()
	if err != nil {
		t.Fatalf("NewShowcaseServer: %v", err)
	}
	h := srv.Handler()

	// 1. Invalid registration (mismatched password, missing admin_invite_code, duplicate email) -> 422
	badReg := `{
		"username": "Bad User",
		"email": "existing@rawgo.dev",
		"password": "Strong!Pass99",
		"password_confirm": "Mismatch!Pass99",
		"role": "admin"
	}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/register", strings.NewReader(badReg))
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid registration, got %d: %s", rec1.Code, rec1.Body.String())
	}
	body1 := rec1.Body.String()
	for _, field := range []string{`"username"`, `"email"`, `"password_confirm"`, `"admin_invite_code"`} {
		if !strings.Contains(body1, field) {
			t.Errorf("expected field error %s in 422 response: %s", field, body1)
		}
	}
	if strings.Contains(body1, "Mismatch!Pass99") {
		t.Fatalf("expected sensitive password_confirm value to be redacted from 422 response: %s", body1)
	}

	// 2. Valid registration -> 201 Created
	goodReg := `{
		"username": "ada-lovelace",
		"email": "ada@rawgo.dev",
		"password": "Strong!Pass99",
		"password_confirm": "Strong!Pass99",
		"role": "admin",
		"admin_invite_code": "INV2026"
	}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/register", strings.NewReader(goodReg))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("expected 201 on valid registration, got %d: %s", rec2.Code, rec2.Body.String())
	}

	// 3. Nested order validation with indexed collection errors -> 422
	badOrder := `{
		"customer_id": "550e8400-e29b-41d4-a716-446655440000",
		"currency": "USD",
		"promo_code": "SAVE10",
		"enterprise_grant": "ENT99",
		"shipping": {"street": "10 Downing St", "city": "London", "country": "GB"},
		"items": [{"sku": "BAD-SKU", "quantity": 0, "unit_cost": 15.0}]
	}`
	req3 := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(badOrder))
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusUnprocessableEntity || !strings.Contains(rec3.Body.String(), `"items[0].sku"`) {
		t.Fatalf("expected indexed items[0].sku error in 422 order response, got %d: %s", rec3.Code, rec3.Body.String())
	}

	// 4. Partial profile PATCH validation -> 200 OK
	req4 := httptest.NewRequest(http.MethodPatch, "/api/profile", strings.NewReader(`{"website":"https://rawgo.dev/ada"}`))
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid partial PATCH, got %d: %s", rec4.Code, rec4.Body.String())
	}
}
