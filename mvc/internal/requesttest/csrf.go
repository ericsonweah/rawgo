// Package requesttest provides real HTTP protocol fixtures for MVC tests.
package requesttest

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/security"
)

// AddCSRF sends a signed cookie and matching submission token issued by the
// actual application protector. Authentication and CSRF middleware still run.
func AddCSRF(t testing.TB, protector *security.CSRFProtector, request *http.Request) {
	t.Helper()
	w := httptest.NewRecorder()
	protector.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("CSRF bootstrap cookies: %d", len(cookies))
	}
	request.AddCookie(cookies[0])
	request.Header.Set("X-CSRF-Token", cookies[0].Value)
}
