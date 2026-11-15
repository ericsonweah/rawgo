package mvc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/cicd"
	"github.com/ericsonweah/rawgo/primitives/event"
)

func (app *App) configureCICDIntegration() error {
	stateDir := filepath.Join(app.DataDir, "cicd", "runs")
	stateStore, err := cicd.NewFileStateStore(stateDir)
	if err != nil {
		return err
	}
	app.CICD = cicd.NewEngine(cicd.EngineOptions{
		MaxConcurrency: 4,
		StateStore:     stateStore,
	})

	if app.Health != nil {
		app.Health.Register("cicd", func(_ context.Context) error {
			if app.CICD == nil {
				return errors.New("cicd engine not initialized")
			}
			return nil
		})
	}

	app.RegisterOperation("cicd.list_runs", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		return a.CICD.ListRuns()
	})

	app.RegisterOperation("cicd.get_run", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		runID := fmt.Sprintf("%v", input["run_id"])
		return a.CICD.GetRun(runID)
	})

	app.RegisterOperation("cicd.deploy", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		env := fmt.Sprintf("%v", input["environment"])
		ver := fmt.Sprintf("%v", input["version"])
		strat, _ := input["strategy"].(cicd.DeploymentStrategy)
		return a.DeployRelease(ctx, cicd.DeployRequest{
			Environment: env,
			Version:     ver,
			Strategy:    strat,
		})
	})

	return nil
}

// TriggerPipeline executes a CI/CD pipeline via app.CICD, records telemetry counters on app.Metrics,
// and publishes a "cicd.pipeline.completed" event on app.Events.
func (app *App) TriggerPipeline(ctx context.Context, spec cicd.PipelineSpec, opts cicd.RunOptions) (*cicd.PipelineRun, error) {
	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_cicd_runs_total").Inc()
	}
	run, err := app.CICD.ExecutePipeline(ctx, spec, opts)
	if err != nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_cicd_runs_failed_total").Inc()
	}
	if app.Events != nil && run != nil {
		_ = app.Events.Publish(ctx, event.Event{
			Name:   "cicd.pipeline.completed",
			Source: "cicd",
			Metadata: map[string]any{
				"run_id":      run.RunID,
				"pipeline_id": run.PipelineID,
				"status":      string(run.Status),
				"branch":      run.Branch,
			},
		})
	}
	return run, err
}

// DeployRelease coordinates an environment release via app.CICD.Deployments, records telemetry
// counters on app.Metrics, and publishes a "cicd.release.completed" event on app.Events.
func (app *App) DeployRelease(ctx context.Context, req cicd.DeployRequest) (*cicd.ReleaseRecord, error) {
	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_cicd_deployments_total").Inc()
	}
	rec, err := app.CICD.Deployments.Deploy(ctx, req)
	if err != nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_cicd_deployments_failed_total").Inc()
	}
	if app.Events != nil && rec != nil {
		_ = app.Events.Publish(ctx, event.Event{
			Name:   "cicd.release.completed",
			Source: "cicd",
			Metadata: map[string]any{
				"release_id":  rec.ReleaseID,
				"environment": rec.Environment,
				"version":     rec.Version,
				"status":      string(rec.Status),
				"rolled_back": rec.RolledBack,
			},
		})
	}
	return rec, err
}
