package mvc

import (
	"context"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/tcp"
)

func (app *App) configureTCPIntegration() error {
	addr := app.Config.String("TCP_ADDR", "127.0.0.1:0")
	maxFrame, _ := app.Config.Int("TCP_MAX_FRAME_BYTES", 1<<20)

	cfg := rawtcp.DefaultServerConfig()
	cfg.Addr = addr
	if maxFrame > 0 {
		cfg.MaxFrameBytes = maxFrame
	}
	cfg.EventHook = func(ev rawtcp.Event) {
		app.Metrics.Counter("rawgo_tcp_events_total").Inc()
		if ev.Error != nil {
			app.Metrics.Counter("rawgo_tcp_errors_total").Inc()
		}
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:   "tcp." + string(ev.Type),
			Source: "tcp",
			Metadata: map[string]any{
				"conn_id":     ev.ConnID,
				"remote_addr": ev.RemoteAddr,
				"route":       ev.Route,
			},
		})
	}

	srv, err := rawtcp.NewServer(cfg)
	if err != nil {
		return err
	}

	// Register reusable MVC business operation bridge route ("OP.EXEC :name")
	// so domain operations registered via app.RegisterOperation work identically over TCP!
	srv.Router().Route("OP.EXEC :name", func(c *rawtcp.Context) error {
		opName := c.Param("name")
		var input map[string]any
		if len(c.Envelope.Payload) > 0 {
			if err := c.Bind(&input); err != nil {
				return c.ReplyError(rawtcp.ErrCodeBadRequest, err.Error())
			}
		}
		out, err := app.ExecuteOperation(c.Context(), opName, input)
		if err != nil {
			return c.ReplyError(rawtcp.ErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{
			"operation": opName,
			"result":    out,
		})
	})

	app.TCPServer = srv

	app.Router.Get("/api/tcp/metrics", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, app.TCPServer.Metrics().Snapshot())
	}).Name("tcp.metrics")

	return nil
}

// NewTCPServer constructs a *rawtcp.Server configured with optional overrides.
func (app *App) NewTCPServer(opts ...func(*rawtcp.ServerConfig)) (*rawtcp.Server, error) {
	cfg := rawtcp.DefaultServerConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return rawtcp.NewServer(cfg)
}

// NewTCPClient constructs a *rawtcp.Client targeting addr with optional overrides.
func (app *App) NewTCPClient(addr string, opts ...func(*rawtcp.ClientConfig)) (*rawtcp.Client, error) {
	cfg := rawtcp.DefaultClientConfig(addr)
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return rawtcp.NewClient(cfg)
}
