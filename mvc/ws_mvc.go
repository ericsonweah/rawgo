package mvc

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func (app *App) configureWSIntegration() error {
	wsRouter := rawws.NewRouter()

	// Reusable MVC business operation bridge route ("op.exec.*name")
	// so domain operations registered via app.RegisterOperation work identically over WebSocket RPC!
	wsRouter.On("op.exec.*name", func(c *rawws.Context) error {
		opName := c.Param("name")
		var input map[string]any
		if len(c.Envelope().Payload) > 0 {
			if err := c.Bind(&input); err != nil {
				return c.ReplyError(400, rawws.CodeInvalidEnvelope, err.Error())
			}
		}
		out, err := app.ExecuteOperation(c.Context(), opName, input)
		if err != nil {
			return c.ReplyError(400, rawws.CodeInternal, err.Error())
		}
		return c.Reply(200, map[string]any{
			"operation": opName,
			"result":    out,
		})
	})

	wsRouter.On("system.ping", func(c *rawws.Context) error {
		return c.Reply(200, map[string]any{
			"pong":      true,
			"principal": c.Session().Principal(),
			"namespace": c.Session().Namespace(),
		})
	})

	cfg := rawws.DefaultServerConfig()
	cfg.Authenticator = func(r *http.Request) (string, string, map[string]string, time.Time, error) {
		principalID := "anonymous"
		namespace := strings.TrimSpace(r.Header.Get("X-Tenant"))
		if namespace == "" {
			namespace = "default"
		}
		meta := make(map[string]string)

		if p, ok := security.PrincipalFromContext(r.Context()); ok && p != nil {
			principalID = p.ID
			if len(p.Roles) > 0 {
				meta["roles"] = strings.Join(p.Roles, ",")
			}
		} else if sess := session.FromContext(r.Context()); sess != nil && sess.UserID() != "" {
			principalID = sess.UserID()
		} else if hdrUser := strings.TrimSpace(r.Header.Get("X-Principal")); hdrUser != "" {
			principalID = hdrUser
		}
		return principalID, namespace, meta, time.Time{}, nil
	}

	cfg.EventHook = func(ev rawws.DiagnosticEvent) {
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
	app.Router.Get("/api/ws/metrics", func(w http.ResponseWriter, _ *http.Request) {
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
