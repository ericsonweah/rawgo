package mvc

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

type trackedWSSession struct {
	mvcSessionID string
	userID       string
}

func (app *App) registerTrackedWSSession(wsSessionID, mvcSessionID, userID string) {
	if app == nil || wsSessionID == "" {
		return
	}
	app.wsSessionsMu.Lock()
	if app.wsSessions == nil {
		app.wsSessions = make(map[string]trackedWSSession)
	}
	app.wsSessions[wsSessionID] = trackedWSSession{
		mvcSessionID: mvcSessionID,
		userID:       userID,
	}
	app.wsSessionsMu.Unlock()
}

func (app *App) unregisterTrackedWSSession(wsSessionID string) {
	if app == nil || wsSessionID == "" {
		return
	}
	app.wsSessionsMu.Lock()
	delete(app.wsSessions, wsSessionID)
	app.wsSessionsMu.Unlock()
}

func (app *App) revokeWSSession(mvcSessionID string) {
	if app == nil || app.WSServer == nil || strings.TrimSpace(mvcSessionID) == "" {
		return
	}
	target := strings.TrimSpace(mvcSessionID)
	var wsIDs []string
	app.wsSessionsMu.RLock()
	for wsID, tr := range app.wsSessions {
		if tr.mvcSessionID == target {
			wsIDs = append(wsIDs, wsID)
		}
	}
	app.wsSessionsMu.RUnlock()
	for _, wsID := range wsIDs {
		if wsSess, ok := app.WSServer.Hub().GetSession(wsID); ok && wsSess != nil {
			_ = wsSess.Close(1008, "session revoked")
		}
	}
}

func (app *App) revokeWSUser(userID string, exceptMVCSessionID ...string) {
	if app == nil || app.WSServer == nil || strings.TrimSpace(userID) == "" {
		return
	}
	targetUser := strings.TrimSpace(userID)
	keepSID := ""
	if len(exceptMVCSessionID) > 0 {
		keepSID = strings.TrimSpace(exceptMVCSessionID[0])
	}
	var wsIDs []string
	app.wsSessionsMu.RLock()
	for wsID, tr := range app.wsSessions {
		if tr.userID == targetUser && (keepSID == "" || tr.mvcSessionID != keepSID) {
			wsIDs = append(wsIDs, wsID)
		}
	}
	app.wsSessionsMu.RUnlock()
	for _, wsID := range wsIDs {
		if wsSess, ok := app.WSServer.Hub().GetSession(wsID); ok && wsSess != nil {
			_ = wsSess.Close(1008, "session revoked")
		}
	}
}

func (app *App) validateWSSessionContext(ctx context.Context, wsSess *rawws.Session) (context.Context, error) {
	if wsSess == nil {
		return ctx, nil
	}
	uid := strings.TrimSpace(wsSess.Principal())
	if uid == "anonymous" {
		uid = ""
	}
	sid := strings.TrimSpace(wsSess.GetMeta("mvc_session_id"))
	if sid != "" && uid != "" {
		if err := app.ValidateLivePrincipal(ctx, live.Principal{
			UserID:    uid,
			SessionID: sid,
			Meta: map[string]string{
				"mvc_session":    "1",
				"security_epoch": wsSess.GetMeta("security_epoch"),
			},
		}); err != nil {
			_ = wsSess.Close(1008, "session expired or revoked")
			return ctx, err
		}
	}
	tenantID := strings.TrimSpace(wsSess.GetMeta("tenant_id"))
	var roles []string
	if rawRoles := strings.TrimSpace(wsSess.GetMeta("roles")); rawRoles != "" {
		for _, r := range strings.Split(rawRoles, ",") {
			if tr := strings.TrimSpace(r); tr != "" {
				roles = append(roles, tr)
			}
		}
	}
	if uid != "" {
		attrs := map[string]string{}
		if tenantID != "" {
			attrs["tenant_id"] = tenantID
		}
		ctx = security.WithPrincipal(ctx, &security.Principal{
			ID:         uid,
			Roles:      roles,
			Attributes: attrs,
		})
	}
	if tenantID != "" {
		ctx = store.WithTenant(ctx, tenantID)
	}
	return ctx, nil
}

func (app *App) configureWSIntegration() error {
	wsRouter := rawws.NewRouter()

	// Reusable MVC business operation bridge route ("op.exec.*name")
	// so domain operations registered via app.RegisterOperation work identically over WebSocket RPC!
	wsRouter.On("op.exec.*name", func(c *rawws.Context) error {
		opCtx, vErr := app.validateWSSessionContext(c.Context(), c.Session())
		if vErr != nil {
			return c.ReplyError(401, rawws.CodeUnauthorized, vErr.Error())
		}
		opName := c.Param("name")
		var input map[string]any
		if len(c.Envelope().Payload) > 0 {
			if err := c.Bind(&input); err != nil {
				return c.ReplyError(400, rawws.CodeInvalidEnvelope, err.Error())
			}
		}
		out, err := app.ExecuteOperation(opCtx, opName, input)
		if err != nil {
			if errors.Is(err, ErrInspectorUnauthenticated) {
				return c.ReplyError(401, rawws.CodeUnauthorized, err.Error())
			}
			if errors.Is(err, ErrInspectorForbidden) {
				return c.ReplyError(403, rawws.CodeForbidden, err.Error())
			}
			return c.ReplyError(400, rawws.CodeInternal, err.Error())
		}
		return c.Reply(200, map[string]any{
			"operation": opName,
			"result":    out,
		})
	})

	wsRouter.On("system.ping", func(c *rawws.Context) error {
		if _, vErr := app.validateWSSessionContext(c.Context(), c.Session()); vErr != nil {
			return c.ReplyError(401, rawws.CodeUnauthorized, vErr.Error())
		}
		return c.Reply(200, map[string]any{
			"pong":      true,
			"principal": c.Session().Principal(),
			"namespace": c.Session().Namespace(),
		})
	})

	cfg := rawws.DefaultServerConfig()
	cfg.Authenticator = func(r *http.Request) (string, string, map[string]string, time.Time, error) {
		uid, tenantID, roles, _ := app.extractRealtimeIdentity(r.Context())
		for _, hdr := range []string{"X-Tenant", "X-Tenant-ID", "X-RawGo-Tenant"} {
			if reqTenant := strings.TrimSpace(r.Header.Get(hdr)); reqTenant != "" && reqTenant != tenantID {
				return "", "", nil, time.Time{}, errors.New("unauthorized tenant selection")
			}
		}
		if strings.TrimSpace(r.Header.Get("X-Principal")) != "" && uid == "" {
			return "", "", nil, time.Time{}, errors.New("unverified X-Principal header rejected")
		}

		principalID := "anonymous"
		if uid != "" {
			principalID = uid
		}
		namespace := tenantID
		if namespace == "" {
			namespace = "default"
		}
		meta := make(map[string]string)
		if tenantID != "" {
			meta["tenant_id"] = tenantID
		}
		if len(roles) > 0 {
			meta["roles"] = strings.Join(roles, ",")
		}
		var expiresAt time.Time
		if sess := session.FromContext(r.Context()); sess != nil && sess.UserID() != "" && uid != "" {
			meta["mvc_session_id"] = sess.ID()
			meta["mvc_user_id"] = uid
			if ep := strings.TrimSpace(sess.Get("security_epoch")); ep != "" {
				meta["security_epoch"] = ep
			}
			expiresAt = time.Now().UTC().Add(30 * time.Second)
		}
		return principalID, namespace, meta, expiresAt, nil
	}

	cfg.CredentialRevalidator = func(ctx context.Context, wsSess *rawws.Session) (time.Time, error) {
		if _, err := app.validateWSSessionContext(ctx, wsSess); err != nil {
			return time.Time{}, err
		}
		if wsSess != nil && wsSess.GetMeta("mvc_session_id") != "" {
			return time.Now().UTC().Add(30 * time.Second), nil
		}
		return time.Time{}, nil
	}

	cfg.RoomAuthorizer = func(ctx context.Context, wsSess *rawws.Session, room string, _ rawws.RoomPermission) error {
		authedCtx, err := app.validateWSSessionContext(ctx, wsSess)
		if err != nil {
			return err
		}
		uid := ""
		var roles []string
		tenantID := ""
		if wsSess != nil {
			if p := strings.TrimSpace(wsSess.Principal()); p != "" && p != "anonymous" {
				uid = p
			}
			tenantID = strings.TrimSpace(wsSess.GetMeta("tenant_id"))
			if rawRoles := strings.TrimSpace(wsSess.GetMeta("roles")); rawRoles != "" {
				roles = strings.Split(rawRoles, ",")
			}
		}
		return app.AuthorizeLiveRoom(authedCtx, live.Principal{
			UserID:   uid,
			TenantID: tenantID,
			Roles:    roles,
		}, room)
	}

	cfg.EventHook = func(ev rawws.DiagnosticEvent) {
		switch ev.Type {
		case rawws.EventUpgradeSuccess:
			uid := ev.Principal
			if uid == "anonymous" {
				uid = ""
			}
			var mvcSID string
			if ev.Meta != nil {
				mvcSID = ev.Meta["mvc_session_id"]
			}
			if mvcSID != "" || uid != "" {
				app.registerTrackedWSSession(ev.SessionID, mvcSID, uid)
			}
		case rawws.EventSessionClosed:
			app.unregisterTrackedWSSession(ev.SessionID)
		}
		app.Metrics.Counter("rawgo_ws_events_total").Inc()
		if ev.Code != "" {
			app.Metrics.Counter("rawgo_ws_errors_total").Inc()
		}
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:   string(ev.Type),
			Source: "ws",
			Metadata: map[string]any{
				"session_id":  ev.SessionID,
				"principal":   ev.Principal,
				"namespace":   ev.Namespace,
				"remote_addr": ev.RemoteAddr,
				"route":       ev.Route,
				"room":        ev.Room,
				"code":        string(ev.Code),
			},
		})
	}

	srv := rawws.NewServer(cfg, wsRouter)
	app.WSServer = srv

	app.Router.Handle(http.MethodGet, "/ws/v2", srv).Name("ws.v2")
	app.Router.Handle(http.MethodGet, "/assets/rawgo-ws.js", rawws.BrowserClientHandler()).Name("ws.browser.js")
	app.Router.Get("/api/ws/metrics", func(w http.ResponseWriter, r *http.Request) {
		uid, _, _, _ := app.extractRealtimeIdentity(r.Context())
		if uid == "" {
			http.Error(w, "401 authentication required", http.StatusUnauthorized)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, app.WSServer.Metrics())
	}).Name("ws.metrics")

	return nil
}

// NewWSServer constructs a *rawws.Server configured with optional overrides.
func (app *App) NewWSServer(router *rawws.Router, opts ...func(*rawws.ServerConfig)) *rawws.Server {
	cfg := rawws.DefaultServerConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return rawws.NewServer(cfg, router)
}

// DialWS connects a *rawws.Client to rawURL with optional ClientConfig overrides.
func (app *App) DialWS(ctx context.Context, rawURL string, opts ...func(*rawws.ClientConfig)) (*rawws.Client, error) {
	cfg := rawws.DefaultClientConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return rawws.Dial(ctx, rawURL, cfg)
}
