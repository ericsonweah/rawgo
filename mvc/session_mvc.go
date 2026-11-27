package mvc

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/session"
)

// Session retrieves the active *session.Session from r.Context().
func (app *App) Session(r *http.Request) *session.Session {
	if r == nil {
		return nil
	}
	return session.FromContext(r.Context())
}

// LoginSession rotates the session ID to prevent session fixation (preserving
// pre-login cart/flash state and original AbsoluteLifetime ceiling), binds userID,
// stamps the step-up authentication timestamp, and optionally sets a human-readable
// device name.
func (app *App) LoginSession(r *http.Request, userID string, deviceName ...string) (*session.Session, error) {
	if r == nil {
		return nil, errors.New("mvc: nil request")
	}
	sess := session.FromContext(r.Context())
	if sess == nil && app.Sessions != nil {
		var err error
		sess, err = app.Sessions.LoadRequest(r)
		if err != nil {
			return nil, err
		}
	}
	if sess == nil {
		return nil, errors.New("mvc: no session available on request context")
	}
	if err := sess.Regenerate(r.Context()); err != nil {
		return nil, err
	}
	sess.SetUserID(strings.TrimSpace(userID))
	sess.MarkAuthenticatedNow()
	if len(deviceName) > 0 && strings.TrimSpace(deviceName[0]) != "" {
		sess.SetDeviceName(deviceName[0])
	}
	if app.LiveEngine != nil {
		app.LiveEngine.ClearRevocation(sess.ID(), strings.TrimSpace(userID))
	}
	return sess, nil
}

// LogoutSession destroys the active session in the backing Store and marks the
// session cookie for immediate removal.
func (app *App) LogoutSession(r *http.Request) error {
	if r == nil {
		return nil
	}
	sess := session.FromContext(r.Context())
	if sess == nil {
		return nil
	}
	sid := sess.ID()
	err := sess.Destroy(r.Context())
	if sid != "" {
		if app.LiveEngine != nil {
			app.LiveEngine.RevokeSession(sid)
		}
		app.revokeWSSession(sid)
	}
	return err
}

// SessionCSRFToken returns a BREACH-resistant masked CSRF token bound to the
// current request's session.
func (app *App) SessionCSRFToken(r *http.Request) string {
	sess := app.Session(r)
	if sess == nil {
		return ""
	}
	return sess.CSRFToken()
}

// SessionCSRFMiddleware returns a middleware that validates session-bound
// BREACH-resistant CSRF tokens on state-changing HTTP methods.
func (app *App) SessionCSRFMiddleware(onError http.HandlerFunc) func(http.Handler) http.Handler {
	return app.Sessions.CSRFMiddleware(onError)
}

// SessionStepUpMiddleware returns a middleware enforcing that the session was
// authenticated within maxAge (Step-Up / Sudo mode).
func (app *App) SessionStepUpMiddleware(maxAge time.Duration, onStepUpRequired http.HandlerFunc) func(http.Handler) http.Handler {
	return app.Sessions.RequireRecentAuthMiddleware(maxAge, onStepUpRequired)
}

// ListUserDevices lists all active device sessions for userID, marking the current
// session ID if provided.
func (app *App) ListUserDevices(ctx context.Context, userID string, currentSessionID ...string) ([]session.DeviceSession, error) {
	return app.Sessions.ListUserSessions(ctx, userID, currentSessionID...)
}

// RevokeOtherUserDevices revokes all other active sessions belonging to the same
// authenticated user while keeping the current request's session alive.
func (app *App) RevokeOtherUserDevices(r *http.Request) (int, error) {
	sess := app.Session(r)
	if sess == nil {
		return 0, nil
	}
	var otherIDs []string
	if app.Sessions != nil && sess.UserID() != "" {
		if devices, err := app.Sessions.ListUserSessions(r.Context(), sess.UserID(), sess.ID()); err == nil {
			for _, dev := range devices {
				if !dev.Current && dev.ID != "" {
					otherIDs = append(otherIDs, dev.ID)
				}
			}
		}
	}
	n, err := sess.DestroyOtherSessions(r.Context())
	for _, id := range otherIDs {
		if app.LiveEngine != nil {
			app.LiveEngine.RevokeSession(id)
		}
		app.revokeWSSession(id)
	}
	if sess.UserID() != "" {
		app.revokeWSUser(sess.UserID(), sess.ID())
	}
	return n, err
}

// RevokeAllUserDevices revokes all active sessions for userID across all devices.
func (app *App) RevokeAllUserDevices(ctx context.Context, userID string) (int, error) {
	n, err := app.Sessions.DestroyUserSessions(ctx, userID)
	if strings.TrimSpace(userID) != "" {
		if app.LiveEngine != nil {
			app.LiveEngine.RevokeUser(strings.TrimSpace(userID))
		}
		app.revokeWSUser(strings.TrimSpace(userID))
	}
	return n, err
}

// SessionStats returns live operational and security counters from the App's session Manager.
func (app *App) SessionStats() session.SessionStats {
	return app.Sessions.Stats()
}

// BumpUserSecurityEpoch atomically increments the monotonic per-user SecurityEpoch in
// app.Sessions, invalidating all prior sessions for userID in O(1) without scanning keys,
// and notifies app.LiveEngine when active.
func (app *App) BumpUserSecurityEpoch(ctx context.Context, userID string) (uint64, error) {
	if app == nil || app.Sessions == nil {
		return 0, errors.New("mvc: session manager not initialized")
	}
	ep, err := app.Sessions.BumpUserSecurityEpoch(ctx, userID)
	if err == nil && strings.TrimSpace(userID) != "" {
		if app.LiveEngine != nil {
			app.LiveEngine.RevokeUser(strings.TrimSpace(userID))
		}
		app.revokeWSUser(strings.TrimSpace(userID))
	}
	return ep, err
}

// RotatePasswordAndPreserveSession bumps the authenticated user's monotonic SecurityEpoch
// to revoke all other sessions in O(1), rotates the current session's ID, and stamps the
// new epoch onto the current session so the active device stays signed in.
func (app *App) RotatePasswordAndPreserveSession(r *http.Request) (uint64, error) {
	if app == nil || app.Sessions == nil {
		return 0, errors.New("mvc: session manager not initialized")
	}
	sess := app.Session(r)
	if sess == nil {
		return 0, errors.New("mvc: no session available on request context")
	}
	uid := strings.TrimSpace(sess.UserID())
	ep, err := app.Sessions.RotatePasswordAndPreserveCurrent(r.Context(), sess)
	if err == nil && uid != "" {
		if app.LiveEngine != nil {
			app.LiveEngine.ClearRevocation(sess.ID(), uid)
		}
		app.revokeWSUser(uid, sess.ID())
	}
	return ep, err
}

// ListUserDeviceSessionsV2 lists active non-epoch-revoked device sessions with enriched
// DeviceMetadata (UA family, platform, IP prefix, AAL assurance, baseline risk signals).
func (app *App) ListUserDeviceSessionsV2(ctx context.Context, userID, currentSessionID string) ([]session.DeviceSessionInfo, error) {
	if app == nil || app.Sessions == nil {
		return nil, errors.New("mvc: session manager not initialized")
	}
	return app.Sessions.ListUserDeviceSessions(ctx, userID, currentSessionID)
}

// SessionAnomalyGuardMiddleware returns an inbound net/http middleware enforcing mid-session
// IP-prefix / UA-family / AssuranceLevel risk evaluation via app.Sessions.AnomalyGuardMiddleware.
func (app *App) SessionAnomalyGuardMiddleware(policy session.SessionAnomalyPolicy) func(http.Handler) http.Handler {
	if app == nil || app.Sessions == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return app.Sessions.AnomalyGuardMiddleware(policy)
}
