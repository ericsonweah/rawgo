package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (app *App) configureRPCIntegration() error {
	if app == nil {
		return nil
	}

	srvCfg := rpc.DefaultServerConfig()
	if strings.TrimSpace(app.DataDir) != "" {
		idemStore, err := rpc.OpenFileIdempotencyStore(
			filepath.Join(app.DataDir, "rpc", "idempotency.json"),
			rpc.DefaultIdempotencyConfig(),
		)
		if err != nil {
			return err
		}
		srvCfg.Idempotency = idemStore
		fenceStore, err := rpc.OpenFileEpochFenceStore(filepath.Join(app.DataDir, "rpc", "epoch_fence.json"))
		if err != nil {
			return err
		}
		app.RPCEpochFence = fenceStore
	}
	srvCfg.EnableHTTPIntrospection = app.Config == nil || app.Config.String("APP_ENV", "development") != "production"
	srvCfg.Hooks = rpc.Hooks{
		OnCallStart: func(_ context.Context, _ *rpc.CallInfo) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_rpc_calls_started_total").Inc()
			}
		},
		OnCallFinish: func(ctx context.Context, rec rpc.CallRecord) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_rpc_calls_total").Inc()
				if rec.Error != nil || rec.Code != rpc.CodeOK {
					app.Metrics.Counter("rawgo_rpc_errors_total").Inc()
				}
			}
			if app.Logger != nil {
				attrs := []any{
					slog.String("service", rec.Service),
					slog.String("method", rec.Method),
					slog.String("version", rec.NegotiatedVersion),
					slog.String("transport", rec.Transport),
					slog.String("correlation_id", rec.CorrelationID),
					slog.Float64("duration_ms", float64(rec.Duration.Microseconds())/1000.0),
				}
				if rec.Error != nil {
					attrs = append(attrs, slog.String("error", rec.Error.Error()))
					app.Logger.ErrorContext(ctx, "rpc call failed", attrs...)
				} else {
					app.Logger.InfoContext(ctx, "rpc call completed", attrs...)
				}
			}
			if app.Events != nil {
				evName := "rpc.call.completed"
				payload := map[string]any{
					"service":        rec.Service,
					"method":         rec.Method,
					"version":        rec.NegotiatedVersion,
					"transport":      rec.Transport,
					"correlation_id": rec.CorrelationID,
					"duration_ms":    float64(rec.Duration.Microseconds()) / 1000.0,
					"code":           rec.Code.String(),
				}
				if rec.Error != nil || rec.Code != rpc.CodeOK {
					evName = "rpc.call.failed"
					if rec.Error != nil {
						payload["error"] = rec.Error.Error()
					}
					payload["error_code"] = rec.Code.String()
				}
				_ = app.Events.Publish(context.WithoutCancel(ctx), event.Event{
					Name:     evName,
					Source:   "rpc",
					Payload:  payload,
					Metadata: payload,
				})
			}
		},
		OnOverload: func(ctx context.Context, service, method, reason string) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_rpc_overloads_total").Inc()
			}
			if app.Events != nil {
				payload := map[string]any{
					"service": service,
					"method":  method,
					"reason":  reason,
				}
				_ = app.Events.Publish(ctx, event.Event{
					Name:     "rpc.overload",
					Source:   "rpc",
					Payload:  payload,
					Metadata: payload,
				})
			}
		},
		OnPanic: func(ctx context.Context, service, method string, _ any) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_rpc_panics_total").Inc()
			}
			if app.Events != nil {
				payload := map[string]any{
					"service": service,
					"method":  method,
				}
				_ = app.Events.Publish(ctx, event.Event{
					Name:     "rpc.panic",
					Source:   "rpc",
					Payload:  payload,
					Metadata: payload,
				})
			}
		},
	}

	srv, err := rpc.NewServer(srvCfg)
	if err != nil {
		return err
	}
	cli, err := rpc.NewInProcessClient(srv)
	if err != nil {
		return err
	}
	app.RPCServer = srv
	app.RPCClient = cli

	if app.Health != nil {
		app.Health.Register("rpc", func(_ context.Context) error {
			if app.RPCServer == nil {
				return errors.New("rpc server not initialized")
			}
			return nil
		})
	}

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and background jobs.
	app.RegisterOperation("rpc.call", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		if a.RPCClient == nil {
			return nil, errors.New("mvc: rpc client is not configured")
		}
		service, _ := input["service"].(string)
		method, _ := input["method"].(string)
		version, _ := input["version"].(string)
		idemKey, _ := input["idempotency_key"].(string)
		payloadVal := input["payload"]

		var rawReq []byte
		switch v := payloadVal.(type) {
		case []byte:
			rawReq = v
		case json.RawMessage:
			rawReq = v
		default:
			var merr error
			rawReq, merr = json.Marshal(v)
			if merr != nil {
				return nil, merr
			}
		}

		meta := rpc.Metadata{}
		if m, ok := input["metadata"].(map[string]string); ok {
			for k, val := range m {
				meta[k] = val
			}
		}

		inResp, err := a.RPCClient.CallRaw(ctx, service, method, rawReq, rpc.CallOptions{
			Version:        version,
			IdempotencyKey: idemKey,
			Metadata:       meta,
		})
		if err != nil {
			return nil, err
		}
		var decoded any
		if len(inResp.RawPayload) > 0 {
			if uerr := json.Unmarshal(inResp.RawPayload, &decoded); uerr != nil {
				decoded = string(inResp.RawPayload)
			}
		}
		return map[string]any{
			"data":               decoded,
			"negotiated_version": inResp.NegotiatedVersion,
			"metadata":           inResp.Metadata,
		}, nil
	})

	app.RegisterOperation("rpc.methods", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		if a.RPCServer == nil {
			return nil, errors.New("mvc: rpc server is not configured")
		}
		return a.RPCServer.Registry().Descriptors(), nil
	})

	app.RegisterOperation("rpc.metrics", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		if a.RPCServer == nil {
			return nil, errors.New("mvc: rpc server is not configured")
		}
		return a.RPCServer.Metrics().Snapshot(), nil
	})

	return nil
}

// MountRPCEndpoints mounts the rawgo-rpc Server HTTP handler onto app.Router under basePath.
func (app *App) MountRPCEndpoints(basePath string) {
	if app == nil || app.Router == nil || app.RPCServer == nil {
		return
	}
	prefix := "/" + strings.Trim(strings.TrimSpace(basePath), "/")
	if prefix == "/" {
		prefix = "/api/rpc"
	}
	app.Router.Mount(prefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, prefix)
		if rel == "" {
			rel = "/"
		} else if !strings.HasPrefix(rel, "/") {
			rel = "/" + rel
		}
		if !strings.HasPrefix(rel, "/rpc/") && rel != "/rpc" {
			rel = "/rpc" + rel
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = rel
		app.RPCServer.ServeHTTP(w, r2)
	}))
}

// NewRPCClient constructs a standalone rawgo-rpc Client wired with the given configuration.
func (app *App) NewRPCClient(cfg rpc.ClientConfig) (*rpc.Client, error) {
	return rpc.NewClient(cfg)
}
