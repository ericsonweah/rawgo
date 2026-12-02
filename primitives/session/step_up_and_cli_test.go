package session_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
)

func TestScopedStepUpGrantsSubnetBindingOneTimeConsumptionAndCLI(t *testing.T) {
	ctx := context.Background()
	mgr, err := session.NewManager(session.Options{
		Secret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	mux := http.NewServeMux()
	mux.Handle("/login", mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.SetUserID("usr-77")
		w.WriteHeader(http.StatusOK)
	})))
	mux.Handle("/stepup/webauthn", mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if _, err := s.ElevateStepUp(r.Context(), session.StepUpGrantOptions{
			Scope:             "keys:export",
			AssuranceLevel:    session.AssuranceAAL3,
			AMR:               []string{"webauthn", "hwk"},
			TTL:               5 * time.Minute,
			OneTime:           true,
			BindClientNetwork: true,
			RotateSessionID:   true,
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})))
	mux.Handle("/keys/export", mgr.Middleware(mgr.RequireScopedStepUpMiddleware(session.StepUpRequirement{
		Scope:            "keys:export",
		MinAssurance:     session.AssuranceAAL3,
		AnyRequiredAMR:   []string{"webauthn"},
		EnforceIPBinding: true,
		ConsumeOneTime:   true,
	}, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("EXPORTED"))
	}))))

	// 1. Login at AAL1 -> /keys/export returns 403 with X-Session-StepUp-Scope & X-Session-StepUp-AAL headers.
	rLogin := httptest.NewRequest(http.MethodPost, "/login", nil)
	rLogin.RemoteAddr = "198.51.100.12:40000"
	wLogin := httptest.NewRecorder()
	mux.ServeHTTP(wLogin, rLogin)
	loginCookie := wLogin.Result().Cookies()[0]

	rDenied := httptest.NewRequest(http.MethodPost, "/keys/export", nil)
	rDenied.RemoteAddr = "198.51.100.12:40001"
	rDenied.AddCookie(loginCookie)
	wDenied := httptest.NewRecorder()
	mux.ServeHTTP(wDenied, rDenied)
	if wDenied.Code != http.StatusForbidden || wDenied.Header().Get("X-Session-StepUp-Scope") != "keys:export" || wDenied.Header().Get("X-Session-StepUp-AAL") != session.AssuranceAAL3 {
		t.Fatalf("expected 403 step-up challenge headers, got code=%d hdr=%v", wDenied.Code, wDenied.Header())
	}

	// 2. Complete WebAuthn step-up -> rotates session cookie.
	rStep := httptest.NewRequest(http.MethodPost, "/stepup/webauthn", nil)
	rStep.RemoteAddr = "198.51.100.12:40002"
	rStep.AddCookie(loginCookie)
	wStep := httptest.NewRecorder()
	mux.ServeHTTP(wStep, rStep)
	if wStep.Code != http.StatusOK {
		t.Fatalf("stepup failed: %d %s", wStep.Code, wStep.Body.String())
	}
	steppedCookie := wStep.Result().Cookies()[0]

	// 3. Attempt from a different /24 network (203.0.113.99) -> rejected by EnforceIPBinding without consuming grant!
	rDrift := httptest.NewRequest(http.MethodPost, "/keys/export", nil)
	rDrift.RemoteAddr = "203.0.113.99:50000"
	rDrift.AddCookie(steppedCookie)
	wDrift := httptest.NewRecorder()
	mux.ServeHTTP(wDrift, rDrift)
	if wDrift.Code != http.StatusForbidden || !strings.Contains(wDrift.Body.String(), session.ErrStepUpIPDrift.Error()) {
		t.Fatalf("expected 403 ErrStepUpIPDrift from foreign subnet, got %d %s", wDrift.Code, wDrift.Body.String())
	}

	// 4. Legitimate request from original /24 subnet (198.51.100.88) succeeds and consumes OneTime grant!
	rOK := httptest.NewRequest(http.MethodPost, "/keys/export", nil)
	rOK.RemoteAddr = "198.51.100.88:40003"
	rOK.AddCookie(steppedCookie)
	wOK := httptest.NewRecorder()
	mux.ServeHTTP(wOK, rOK)
	if wOK.Code != http.StatusOK || wOK.Body.String() != "EXPORTED" {
		t.Fatalf("expected 200 EXPORTED, got %d %s", wOK.Code, wOK.Body.String())
	}
	afterExportCookies := wOK.Result().Cookies()
	latestCookie := steppedCookie
	if len(afterExportCookies) > 0 {
		latestCookie = afterExportCookies[0]
	}

	// 5. Replay of consumed OneTime grant fails with 403!
	rReplay := httptest.NewRequest(http.MethodPost, "/keys/export", nil)
	rReplay.RemoteAddr = "198.51.100.88:40004"
	rReplay.AddCookie(latestCookie)
	wReplay := httptest.NewRecorder()
	mux.ServeHTTP(wReplay, rReplay)
	if wReplay.Code != http.StatusForbidden {
		t.Fatalf("expected 403 after OneTime step-up consumed, got %d", wReplay.Code)
	}

	// 6. Verify CLI self-test & bench.
	var out, errBuf bytes.Buffer
	if code := session.RunCLI(ctx, []string{"self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI self-test exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true, got %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := session.RunCLI(ctx, []string{"bench", "--ops", "2000", "--workers", "4", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI bench exit=%d stderr=%s", code, errBuf.String())
	}
	_ = errors.Is(nil, session.ErrStepUpAMRMissing)
}
