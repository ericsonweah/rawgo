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
	if app.LiveEngine != nil && sid != "" {
		app.LiveEngine.RevokeSession(sid)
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
	if app.LiveEngine != nil {
		for _, id := range otherIDs {
			app.LiveEngine.RevokeSession(id)
		}
	}
	return n, err
}

// RevokeAllUserDevices revokes all active sessions for userID across all devices.
func (app *App) RevokeAllUserDevices(ctx context.Context, userID string) (int, error) {
	n, err := app.Sessions.DestroyUserSessions(ctx, userID)
	if app.LiveEngine != nil && strings.TrimSpace(userID) != "" {
		app.LiveEngine.RevokeUser(strings.TrimSpace(userID))
	}
	return n, err
}

// SessionStats returns live operational and security counters from the App's session Manager.
func (app *App) SessionStats() session.SessionStats {
	return app.Sessions.Stats()
}
