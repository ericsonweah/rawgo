package mvc

import (
	"context"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/router"
)

// IssueJWTPair issues a coordinated Access + Refresh TokenPair using the MVC
// application's standalone rawgo-jwt Manager (app.JWTService).
func (app *App) IssueJWTPair(subject string, roles, scopes []string) (jwt.TokenPair, error) {
	pair, err := app.JWTService.IssueTokenPair(subject, roles, scopes)
	if err != nil {
		app.Metrics.Counter("rawgo_jwt_issue_failed_total").Inc()
		return jwt.TokenPair{}, err
	}
	app.Metrics.Counter("rawgo_jwt_issued_total").Inc()
	return pair, nil
}

// RotateJWTPair rotates a single-use refresh token via app.JWTService,
// automatically revoking the entire token family if refresh token reuse/replay
// is detected.
func (app *App) RotateJWTPair(ctx context.Context, refreshToken string, roles, scopes []string) (jwt.TokenPair, error) {
	pair, err := app.JWTService.RotateTokenPair(ctx, refreshToken, roles, scopes)
	if err != nil {
		app.Metrics.Counter("rawgo_jwt_rotation_failed_total").Inc()
		return jwt.TokenPair{}, err
	}
	app.Metrics.Counter("rawgo_jwt_rotated_total").Inc()
	return pair, nil
}

// VerifyJWTAccessToken verifies and validates a compact access token against
// app.JWTService and records telemetry metrics.
func (app *App) VerifyJWTAccessToken(ctx context.Context, token string) (*jwt.VerifiedToken[jwt.Claims], error) {
	vt, err := app.JWTService.VerifyAccessToken(ctx, token)
	if err != nil {
		app.Metrics.Counter("rawgo_jwt_verify_failed_total").Inc()
		return nil, err
	}
	app.Metrics.Counter("rawgo_jwt_verified_total").Inc()
	return vt, nil
}

// RevokeJWT revokes a specific JWT ID (jti) until its expiration time.
func (app *App) RevokeJWT(jti string, expiresAt time.Time) {
	if app.JWTRevocations != nil {
		app.JWTRevocations.RevokeJTI(jti, expiresAt)
	}
}

// RequireJWTScopes returns a router.Middleware that enforces that the request
// has been authenticated with a valid rawgo-jwt Bearer token containing all
// required scopes.
func (app *App) RequireJWTScopes(requiredScopes ...string) router.Middleware {
	scopeMW := jwt.RequireScopes(requiredScopes...)
	return func(next http.Handler) http.Handler {
		return scopeMW(next)
	}
}

// NewRotatingKeySet constructs a 4-state zero-downtime JWT RotatingKeySet (jwt v0.2.0).
func (app *App) NewRotatingKeySet(active *jwt.Key) (*jwt.RotatingKeySet, error) {
	return jwt.NewRotatingKeySet(active)
}

// ComputeJWKThumbprint computes the canonical RFC 7638 SHA-256 JWK thumbprint (jwt v0.2.0).
func (app *App) ComputeJWKThumbprint(jwk jwt.JWK) (string, error) {
	return jwt.ComputeRFC7638Thumbprint(jwk)
}
