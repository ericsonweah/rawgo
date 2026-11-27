package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	rawbridge "github.com/ericsonweah/rawgo/primitives/bridge"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// MountBridgeHTTPRoute mounts a validated bridge.HTTPRelay (supporting HTTP/1.1, SSE streaming,
// and RFC 6455 WebSocket upgrades) under routePrefix on the MVC App's shared UnifiedServer.
func (app *App) MountBridgeHTTPRoute(routePrefix string, cfg rawbridge.HTTPRelayConfig) (*rawbridge.HTTPRelay, error) {
	if app == nil || app.UnifiedServer == nil {
		return nil, errors.New("mvc: UnifiedServer is not initialized")
	}
	if !strings.HasPrefix(routePrefix, "/") {
		return nil, errors.New("mvc: bridge HTTP routePrefix must begin with '/'")
	}
	relay, err := rawbridge.NewHTTPRelay(cfg)
	if err != nil {
		return nil, err
	}
	app.UnifiedServer.MountHTTPHandler(routePrefix, relay)
	return relay, nil
}

// MountBridgeTCPService registers a custom TCPService on the MVC App's shared UnifiedServer
// backed by a validated bridge.TCPRelay (can be called before startup or dynamically while running).
func (app *App) MountBridgeTCPService(name string, prefix []byte, cfg rawbridge.TCPRelayConfig, maxConns int) (*rawbridge.TCPRelay, error) {
	if app == nil || app.UnifiedServer == nil {
		return nil, errors.New("mvc: UnifiedServer is not initialized")
	}
	relay, err := rawbridge.NewTCPRelay(cfg)
	if err != nil {
		return nil, err
	}
	if err := app.UnifiedServer.RegisterTCPService(rawunified.TCPService{
		Name:               name,
		Prefix:             prefix,
		MaxConcurrentConns: maxConns,
		ConnHandler:        relay.HandleConn,
	}); err != nil {
		_ = relay.Shutdown(context.Background())
		return nil, err
	}
	return relay, nil
}

// MountBridgeUDPService registers a custom UDPService on the MVC App's shared UnifiedServer
// backed by a validated bridge.UDPRelay (preserving 1-to-1 datagram boundaries).
func (app *App) MountBridgeUDPService(name string, prefix []byte, cfg rawbridge.UDPRelayConfig, maxInFlight int) (*rawbridge.UDPRelay, error) {
	if app == nil || app.UnifiedServer == nil {
		return nil, errors.New("mvc: UnifiedServer is not initialized")
	}
	relay, err := rawbridge.NewUDPRelay(cfg)
	if err != nil {
		return nil, err
	}
	if err := app.UnifiedServer.RegisterUDPService(rawunified.UDPService{
		Name:        name,
		Prefix:      prefix,
		MaxInFlight: maxInFlight,
		Handler:     relay.HandlePacket,
	}); err != nil {
		_ = relay.Shutdown(context.Background())
		return nil, err
	}
	return relay, nil
}

// MountBridgeV1OperationsServer registers a rawgo.bridge/v1 ("RBG1") server on the MVC App's
// shared UnifiedServer TCP listener so external Python, PHP, or Go bridge clients can invoke
// reusable MVC business operations (app.ExecuteOperation) over the shared unified port.
func (app *App) MountBridgeV1OperationsServer(serviceName string) (*rawbridge.Server, error) {
	if app == nil || app.UnifiedServer == nil {
		return nil, errors.New("mvc: UnifiedServer is not initialized")
	}
	if strings.TrimSpace(serviceName) == "" {
		serviceName = "mvc-bridge-v1"
	}
	srv := rawbridge.NewServer(rawbridge.DefaultServerConfig(serviceName))
	srv.Handle("op.exec", func(ctx context.Context, call *rawbridge.CallContext) (*rawbridge.CallResponse, error) {
		var req struct {
			Operation string         `json:"operation"`
			Input     map[string]any `json:"input"`
		}
		if len(call.Payload) > 0 {
			if err := json.Unmarshal(call.Payload, &req); err != nil {
				return nil, &rawbridge.BridgeError{
					Category: rawbridge.CategorySelectionRejected,
					Code:     "INVALID_JSON",
					Stage:    rawbridge.StageConfirmed,
					Message:  err.Error(),
				}
			}
		}
		out, err := app.ExecuteOperation(ctx, req.Operation, req.Input)
		if err != nil {
			return nil, &rawbridge.BridgeError{
				Category: rawbridge.CategoryUpstreamProtocolError,
				Code:     "OPERATION_FAILED",
				Stage:    rawbridge.StageConfirmed,
				Message:  err.Error(),
			}
		}
		body, _ := json.Marshal(map[string]any{
			"transport": "rawgo.bridge/v1",
			"operation": req.Operation,
			"result":    out,
		})
		return &rawbridge.CallResponse{
			Status:      http.StatusOK,
			ContentType: "application/json",
			Payload:     body,
		}, nil
	})

	if err := app.UnifiedServer.RegisterTCPService(rawunified.TCPService{
		Name:        serviceName,
		Prefix:      rawbridge.WireMagicBytes[:],
		ConnHandler: srv.HandleConn,
	}); err != nil {
		return nil, err
	}
	return srv, nil
}

// NewBridgeWorkerPool constructs a validated rawgo.bridge/v1 ClientPool so MVC controllers,
// CLI commands, and background jobs can call external PHP/Python/Go bridge workers directly.
func (app *App) NewBridgeWorkerPool(cfg rawbridge.ClientConfig) (*rawbridge.ClientPool, error) {
	return rawbridge.NewClientPool(cfg)
}
