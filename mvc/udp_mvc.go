package mvc

import (
	"context"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
)

func (app *App) configureUDPIntegration() error {
	addr := app.Config.String("UDP_ADDR", "127.0.0.1:0")
	maxPkt, _ := app.Config.Int("UDP_MAX_PACKET_BYTES", rawudp.DefaultMaxPacketBytes)

	cfg := rawudp.DefaultServerConfig()
	cfg.Addr = addr
	if maxPkt > 0 {
		cfg.MaxPacketBytes = maxPkt
		cfg.MaxResponseBytes = maxPkt
	}
	cfg.EventHook = func(ev rawudp.Event) {
		app.Metrics.Counter("rawgo_udp_events_total").Inc()
		if ev.Error != nil {
			app.Metrics.Counter("rawgo_udp_errors_total").Inc()
		}
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:   "udp." + string(ev.Type),
			Source: "udp",
			Metadata: map[string]any{
				"remote_addr": ev.RemoteAddr,
				"route":       ev.Route,
				"request_id":  ev.RequestID,
				"bytes":       ev.Bytes,
			},
		})
	}

	srv, err := rawudp.NewServer(cfg)
	if err != nil {
		return err
	}

	// Register reusable MVC business operation bridge route ("OP.EXEC :name")
	// so domain operations registered via app.RegisterOperation work identically over UDP!
	srv.Router().Route("OP.EXEC :name", func(c *rawudp.Context) error {
		opName := c.Param("name")
		var input map[string]any
		if len(c.Payload) > 0 {
			if err := c.BindJSON(&input); err != nil {
				return c.ReplyError(rawudp.ErrCodeBadRequest, err.Error())
			}
		}
		out, err := app.ExecuteOperation(c.Context(), opName, input)
		if err != nil {
			return c.ReplyError(rawudp.ErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawudp.StatusOK, map[string]any{
			"operation": opName,
			"result":    out,
		})
	})

	app.UDPServer = srv

	app.Router.Get("/api/udp/metrics", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, app.UDPServer.Metrics().Snapshot())
	}).Name("udp.metrics")

	return nil
}

// NewUDPServer constructs a *rawudp.Server configured with optional overrides.
func (app *App) NewUDPServer(opts ...func(*rawudp.ServerConfig)) (*rawudp.Server, error) {
	cfg := rawudp.DefaultServerConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return rawudp.NewServer(cfg)
}

// NewUDPClient constructs a *rawudp.Client targeting addr with optional overrides.
func (app *App) NewUDPClient(addr string, opts ...func(*rawudp.ClientConfig)) (*rawudp.Client, error) {
	cfg := rawudp.DefaultClientConfig(addr)
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return rawudp.NewClient(cfg)
}

// RegisterOperationAsUDPRoute binds a registered MVC business operation directly to a UDP route pattern.
func (app *App) RegisterOperationAsUDPRoute(routePattern, opName string) {
	app.UDPServer.Router().Route(routePattern, func(c *rawudp.Context) error {
		var input map[string]any
		if len(c.Payload) > 0 {
			if err := c.BindJSON(&input); err != nil {
				return c.ReplyError(rawudp.ErrCodeBadRequest, err.Error())
			}
		}
		if input == nil {
			input = make(map[string]any)
		}
		for k, v := range c.Params {
			input[k] = v
		}
		out, err := app.ExecuteOperation(c.Context(), opName, input)
		if err != nil {
			return c.ReplyError(rawudp.ErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawudp.StatusOK, out)
	})
}
