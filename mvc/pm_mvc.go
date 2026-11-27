package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func (app *App) configurePMIntegration() error {
	stateDir := filepath.Join(app.DataDir, "pm")
	sup, err := pm.NewSupervisor(pm.SupervisorConfig{
		StateDir: stateDir,
		Observer: func(ev pm.LifecycleEvent) {
			app.Metrics.Counter("rawgo_pm_events_total").Inc()
			switch ev.NewState {
			case pm.StateCrashLoop:
				app.Metrics.Counter("rawgo_pm_crash_loops_total").Inc()
			case pm.StateBackoff:
				app.Metrics.Counter("rawgo_pm_restarts_total").Inc()
			}
			app.Logger.InfoContext(context.Background(), "pm lifecycle event",
				slog.String("event_type", ev.EventType),
				slog.String("instance_id", ev.InstanceID),
				slog.String("process_name", ev.ProcessName),
				slog.String("state", string(ev.NewState)),
				slog.Int("pid", ev.PID),
			)
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "pm." + ev.EventType,
				Source: "pm",
				Payload: map[string]any{
					"instance_id":  ev.InstanceID,
					"process_name": ev.ProcessName,
					"group":        ev.Group,
					"prev_state":   string(ev.PrevState),
					"new_state":    string(ev.NewState),
					"pid":          ev.PID,
					"exit_code":    ev.ExitCode,
					"signal":       ev.Signal,
					"message":      ev.Message,
				},
			})
		},
	})
	if err != nil {
		return err
	}
	app.ProcessManager = sup

	pmHealthCheck := func(_ context.Context) error {
		for _, st := range sup.List() {
			if st.State == pm.StateCrashLoop {
				return fmt.Errorf("process %s is in crash_loop", st.InstanceID)
			}
			if st.State == pm.StateDegraded {
				return fmt.Errorf("process %s is degraded", st.InstanceID)
			}
		}
		return nil
	}
	app.Health.Register("pm", pmHealthCheck)

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and queue jobs
	app.RegisterOperation("pm.list", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.ProcessManager.List(), nil
	})
	app.RegisterOperation("pm.status", func(_ context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		return a.ProcessManager.Status(name)
	})
	app.RegisterOperation("pm.start", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		if err := a.ProcessManager.Start(ctx, name); err != nil {
			return nil, err
		}
		return a.ProcessManager.Status(name)
	})
	app.RegisterOperation("pm.stop", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		if err := a.ProcessManager.Stop(ctx, name); err != nil {
			return nil, err
		}
		return a.ProcessManager.Status(name)
	})
	app.RegisterOperation("pm.restart", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		if err := a.ProcessManager.Restart(ctx, name); err != nil {
			return nil, err
		}
		return a.ProcessManager.Status(name)
	})
	app.RegisterOperation("pm.scale", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		instances, _ := input["instances"].(int)
		if instances == 0 {
			if f, ok := input["instances"].(float64); ok {
				instances = int(f)
			}
		}
		if err := a.ProcessManager.Scale(ctx, name, instances); err != nil {
			return nil, err
		}
		return a.ProcessManager.List(), nil
	})
	app.RegisterOperation("pm.logs", func(_ context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		stream, _ := input["stream"].(string)
		limit, _ := input["limit"].(int)
		if limit <= 0 {
			limit = 50
		}
		return a.ProcessManager.Logs(name, pm.StreamName(stream), limit)
	})
	app.RegisterOperation("pm.recover", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.ProcessManager.RecoverAndReconcile()
	})

	return nil
}

// RecoverManagedProcesses adopts surviving OS child processes from supervisor_state.json without restarting them.
func (app *App) RecoverManagedProcesses(secretProvider func(processName string) map[string]string) (*pm.RecoveryReport, error) {
	return app.ProcessManager.RecoverAndReconcileWithSecrets(secretProvider)
}

// DetachManagedProcesses closes supervisor file locks and monitors while leaving running child processes alive.
func (app *App) DetachManagedProcesses(ctx context.Context) error {
	return app.ProcessManager.Detach(ctx)
}

// RegisterManagedProcess registers a standalone OS process specification with the App's ProcessManager.
func (app *App) RegisterManagedProcess(spec pm.ProcessSpec) error {
	return app.ProcessManager.Register(spec)
}

// StartManagedProcesses starts all registered companion processes in topological dependency wave order.
func (app *App) StartManagedProcesses(ctx context.Context) error {
	return app.ProcessManager.StartAll(ctx)
}

// StopManagedProcesses stops all running companion processes in reverse dependency wave order.
func (app *App) StopManagedProcesses(ctx context.Context) error {
	return app.ProcessManager.StopAll(ctx)
}

// ProcessStatuses returns the current diagnostic snapshots for all managed companion processes.
func (app *App) ProcessStatuses() []pm.ProcessStatus {
	return app.ProcessManager.List()
}

// MountProcessManagerEndpoints mounts authenticated JSON inspection and lifecycle endpoints on app.Router under basePath.
func (app *App) MountProcessManagerEndpoints(basePath string) {
	prefix := "/" + strings.Trim(strings.TrimSpace(basePath), "/")
	if prefix == "/" {
		prefix = "/_pm"
	}
	authMW := security.RequireAuthMiddleware("/login")

	app.Router.Handle(http.MethodGet, prefix+"/processes", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"processes": app.ProcessManager.List(),
			"metrics":   app.ProcessManager.MetricsSnapshot(),
		})
	}), authMW).Name("pm.processes")

	app.Router.Handle(http.MethodGet, prefix+"/logs", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		stream := pm.StreamName(strings.TrimSpace(r.URL.Query().Get("stream")))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 {
			limit = 50
		}
		entries, err := app.ProcessManager.Logs(name, stream, limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(entries)
	}), authMW).Name("pm.logs")
}
