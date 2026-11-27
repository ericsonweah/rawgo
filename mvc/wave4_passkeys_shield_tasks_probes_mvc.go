package mvc

import (
	"context"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/proxy"
)

// RegisterWave4PlatformOperations composes standalone RawGo primitives/auth (Passkey management & WebAuthn),
// primitives/proxy (EdgeShield), primitives/pm (bounded OneShotTask), and primitives/observe
// (SyntheticProbes + bearer-authenticated OpenMetrics) onto an MVC App through their public APIs.
func (a *App) RegisterWave4PlatformOperations(
	authSvc *auth.Authenticator,
	shield *proxy.EdgeShield,
	metricsBearerVerifier func(rawToken string) bool,
) {
	if a == nil {
		return
	}
	if a.Router != nil && a.Metrics != nil {
		a.Router.Handle(http.MethodGet, "/metrics/openmetrics", observe.OpenMetricsHandler(a.Metrics, metricsBearerVerifier))
	}
	if shield != nil {
		a.RegisterOperation("edge_shield.configure", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			pol, _ := input["policy"].(proxy.EdgeShieldPolicy)
			if err := shield.SetHostPolicy(pol, host); err != nil {
				return nil, err
			}
			return shield.Metrics(host), nil
		})
	}
	if authSvc != nil {
		a.RegisterOperation("passkeys.begin_login", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
			cond, _ := input["conditional"].(bool)
			return authSvc.BeginPasskeyLogin(ctx, auth.PasskeyLoginOptions{
				ConditionalMediation: cond,
			})
		})
	}
	a.RegisterOperation("release_task.exec", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		cmdStr, _ := input["command"].(string)
		args, _ := input["args"].([]string)
		workDir, _ := input["working_dir"].(string)
		envMap, _ := input["env"].(map[string]string)
		timeout, _ := input["timeout"].(time.Duration)
		res, err := pm.RunOneShotTask(ctx, pm.OneShotSpec{
			Command:    cmdStr,
			Args:       args,
			WorkingDir: workDir,
			Env:        envMap,
			Timeout:    timeout,
		})
		if err != nil {
			return nil, err
		}
		if app.Events != nil {
			_ = app.Events.Publish(ctx, event.Event{
				Name:    "release_task.completed",
				Source:  "pm",
				Payload: res,
			})
		}
		return res, nil
	})
	a.RegisterOperation("uptime_probe.run", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		target, _ := input["target"].(observe.SyntheticProbeTarget)
		res := observe.RunSyntheticProbe(ctx, target)
		if app.Metrics != nil && target.ID != "" {
			observe.RecordSyntheticProbeMetrics(app.Metrics, target.ID, res)
		}
		return res, nil
	})
}

// WrapWithEdgeShield wraps any http.Handler (such as App) with a standalone proxy.EdgeShield.
func WrapWithEdgeShield(shield *proxy.EdgeShield, h http.Handler) http.Handler {
	if shield == nil {
		return h
	}
	return shield.Wrap(h)
}
