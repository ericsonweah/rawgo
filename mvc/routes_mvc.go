package mvc

import (
	"context"
	"errors"

	"github.com/ericsonweah/rawgo/primitives/router"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

func (app *App) configureRoutesIntegration() {
	app.MessageDispatcher = router.NewDispatcher[map[string]any](router.DispatchOptions[map[string]any]{
		KeyMode:                router.KeyModeHierarchical,
		RecordMatchedRouteInfo: true,
		RecoverPanics:          true,
		Observer: func(ev router.DispatchEvent) {
			app.Metrics.Counter("rawgo_dispatch_messages_total").Inc()
			if ev.Err != nil {
				app.Metrics.Counter("rawgo_dispatch_errors_total").Inc()
			}
		},
	})

	app.CommandDispatcher = router.NewDispatcher[map[string]any](router.DispatchOptions[map[string]any]{
		KeyMode:                router.KeyModeCommand,
		RecordMatchedRouteInfo: true,
		RecoverPanics:          true,
		Observer: func(ev router.DispatchEvent) {
			app.Metrics.Counter("rawgo_dispatch_commands_total").Inc()
			if ev.Err != nil {
				app.Metrics.Counter("rawgo_dispatch_errors_total").Inc()
			}
		},
	})

	// Bridge MVC's dedicated WebSocket server (primitives/ws) to pure rawgo-routes MessageDispatcher.
	if app.WSServer != nil {
		app.WSServer.Router().On("dispatch.*topic", func(c *rawws.Context) error {
			topic := c.Param("topic")
			input := make(map[string]any)
			if len(c.Envelope().Payload) > 0 {
				if err := c.Bind(&input); err != nil {
					return c.ReplyError(400, rawws.CodeInvalidEnvelope, err.Error())
				}
			}
			if err := app.MessageDispatcher.Dispatch(c.Context(), topic, input); err != nil {
				switch {
				case errors.Is(err, router.ErrUnknownRoute):
					return c.ReplyError(404, rawws.ErrCodeRouteNotFound, err.Error())
				case errors.Is(err, router.ErrMalformedKey), errors.Is(err, router.ErrMalformedMessage):
					return c.ReplyError(400, rawws.CodeInvalidEnvelope, err.Error())
				default:
					return c.ReplyError(500, rawws.CodeInternal, err.Error())
				}
			}
			return c.Reply(200, input)
		})
	}

	// Bridge MVC's dedicated framed TCP server (primitives/tcp) to pure rawgo-routes CommandDispatcher.
	if app.TCPServer != nil {
		app.TCPServer.Router().Route("DISPATCH *cmd", func(c *rawtcp.Context) error {
			cmd := c.Param("cmd")
			input := make(map[string]any)
			if len(c.Envelope.Payload) > 0 {
				if err := c.Bind(&input); err != nil {
					return c.ReplyError(rawtcp.ErrCodeBadRequest, err.Error())
				}
			}
			if err := app.CommandDispatcher.Dispatch(c.Context(), cmd, input); err != nil {
				if errors.Is(err, router.ErrUnknownRoute) {
					return c.ReplyError(rawtcp.ErrCodeRouteNotFound, err.Error())
				}
				return c.ReplyError(rawtcp.ErrCodeBadRequest, err.Error())
			}
			return c.ReplyJSON(200, input)
		})
	}

	// Bridge MVC's dedicated UDP datagram server (primitives/udp) to pure rawgo-routes CommandDispatcher.
	if app.UDPServer != nil {
		app.UDPServer.Router().Route("DISPATCH *cmd", func(c *rawudp.Context) error {
			cmd := c.Param("cmd")
			input := make(map[string]any)
			if len(c.Payload) > 0 {
				if err := c.BindJSON(&input); err != nil {
					return c.ReplyError(rawudp.ErrCodeBadRequest, err.Error())
				}
			}
			if err := app.CommandDispatcher.Dispatch(c.Context(), cmd, input); err != nil {
				if errors.Is(err, router.ErrUnknownRoute) {
					return c.ReplyError(rawudp.ErrCodeNotFound, err.Error())
				}
				return c.ReplyError(rawudp.ErrCodeBadRequest, err.Error())
			}
			return c.ReplyJSON(rawudp.StatusOK, input)
		})
	}
}

// RegisterOperationOnDispatchers binds a reusable MVC business operation (registered via
// app.RegisterOperation) onto MessageDispatcher and/or CommandDispatcher, merging extracted
// route parameters into the operation input map.
func (app *App) RegisterOperationOnDispatchers(topicPattern, commandPattern, opName string) {
	invoke := func(ctx context.Context, msg map[string]any) error {
		if msg == nil {
			msg = make(map[string]any)
		}
		for k, v := range router.ParamsFromContext(ctx) {
			msg[k] = v
		}
		res, err := app.ExecuteOperation(ctx, opName, msg)
		if err != nil {
			return err
		}
		msg["result"] = res
		return nil
	}
	if topicPattern != "" && app.MessageDispatcher != nil {
		app.MessageDispatcher.Handle(topicPattern, invoke)
	}
	if commandPattern != "" && app.CommandDispatcher != nil {
		app.CommandDispatcher.Handle(commandPattern, invoke)
	}
}
