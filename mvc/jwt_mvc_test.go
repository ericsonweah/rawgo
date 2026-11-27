package mvc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestMVCJWTIntegration_IssueVerifyRotateRevokeAndMiddleware(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-mvc-jwt-test")
	cfg.Set("APP_SECRET", "mvc-jwt-secret-key-at-least-32-bytes-long")
	cfg.Set("APP_PREVIOUS_SECRET", "mvc-jwt-previous-key-at-least-32-bytes")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{
				ID:       userID,
				Username: "jwt-user",
				Roles:    []string{"admin"},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	app.Router.Handle(http.MethodGet, "/api/jwt-protected", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vt, ok := jwt.ClaimsFromContext(r.Context())
		if !ok {
			http.Error(w, "missing jwt claims", http.StatusUnauthorized)
			return
		}
		p, ok := security.PrincipalFromContext(r.Context())
		if !ok || p.ID != vt.Registered.Subject {
			http.Error(w, "missing resolved principal", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok:" + vt.Registered.Subject))
	}), app.RequireJWTScopes("orders:write"))

	// 1. Issue token pair via MVC helper.
	pair1, err := app.IssueJWTPair("user-mvc-101", []string{"admin"}, []string{"orders:read", "orders:write"})
	if err != nil {
		t.Fatalf("IssueJWTPair: %v", err)
	}

	// 2. Access protected route via Bearer token.
	req := httptest.NewRequest(http.MethodGet, "/api/jwt-protected", nil)
	req.Header.Set("Authorization", "Bearer "+pair1.AccessToken)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok:user-mvc-101" {
		t.Fatalf("GET /api/jwt-protected status=%d body=%q", rec.Code, rec.Body.String())
	}

	// 3. Rotate refresh token via MVC helper.
	pair2, err := app.RotateJWTPair(context.Background(), pair1.RefreshToken, []string{"admin"}, []string{"orders:read", "orders:write"})
	if err != nil {
		t.Fatalf("RotateJWTPair: %v", err)
	}

	// 4. Verify that replaying pair1.RefreshToken is rejected (revoked / reuse detected).
	if _, err := app.RotateJWTPair(context.Background(), pair1.RefreshToken, []string{"admin"}, []string{"orders:read"}); err == nil {
		t.Fatalf("expected error when replaying already-rotated refresh token")
	}

	// 5. Revoke pair2.AccessJTI and verify that it is immediately rejected.
	app.RevokeJWT(pair2.AccessJTI, time.Now().UTC().Add(time.Hour))
	if _, err := app.VerifyJWTAccessToken(context.Background(), pair2.AccessToken); !errors.Is(err, jwt.ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked after RevokeJWT, got %v", err)
	}
}
