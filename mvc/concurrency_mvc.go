package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/concurrency"
	"github.com/ericsonweah/rawgo/primitives/event"
)

func (app *App) configureConcurrencyIntegration(customExecCfg *concurrency.ExecutorConfig, customBudgetCfg *concurrency.BudgetConfig) error {
	var bCfg concurrency.BudgetConfig
	if customBudgetCfg != nil {
		bCfg = *customBudgetCfg
	} else {
		bCfg = concurrency.BudgetConfig{
			Name:       "mvc-concurrency-budget",
			Capacity:   64,
			MaxWaiters: 256,
			Fairness:   concurrency.FairnessFIFO,
		}
	}
	budget, err := concurrency.NewBudget(bCfg)
	if err != nil {
		return err
	}
	app.ConcurrencyBudget = budget

	var eCfg concurrency.ExecutorConfig
	if customExecCfg != nil {
		eCfg = *customExecCfg
	} else {
		eCfg = concurrency.ExecutorConfig{
			Name:          "mvc-concurrency",
			MaxWorkers:    8,
			QueueCapacity: 128,
			MaxWaiters:    256,
			Budget:        budget,
			PanicPolicy:   concurrency.PanicRecoverAsError,
			NestedPolicy:  concurrency.NestedPolicyInlineOnSaturation,
		}
	}
	if eCfg.Budget == nil {
		eCfg.Budget = budget
	}

	userHooks := eCfg.Hooks
	eCfg.Hooks = concurrency.Hooks{
		OnAccept: func(ev concurrency.TaskEvent) {
			if userHooks.OnAccept != nil {
				userHooks.OnAccept(ev)
			}
			app.Metrics.Counter("rawgo_concurrency_accepted_total").Inc()
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "concurrency.task.accepted",
				Source: "concurrency",
				Payload: map[string]any{
					"executor":  ev.ExecutorName,
					"task_id":   ev.TaskID,
					"task_name": ev.TaskName,
					"weight":    ev.Weight,
				},
			})
		},
		OnReject: func(ev concurrency.TaskEvent, rejErr error) {
			if userHooks.OnReject != nil {
				userHooks.OnReject(ev, rejErr)
			}
			app.Metrics.Counter("rawgo_concurrency_rejected_total").Inc()
			errMsg := ""
			if rejErr != nil {
				errMsg = rejErr.Error()
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "concurrency.task.rejected",
				Source: "concurrency",
				Payload: map[string]any{
					"executor":  ev.ExecutorName,
					"task_name": ev.TaskName,
					"weight":    ev.Weight,
					"error":     errMsg,
				},
			})
		},
		OnStart: func(ev concurrency.TaskEvent) {
			if userHooks.OnStart != nil {
				userHooks.OnStart(ev)
			}
			app.Metrics.Counter("rawgo_concurrency_started_total").Inc()
		},
		OnComplete: func(ev concurrency.TaskEvent) {
			if userHooks.OnComplete != nil {
				userHooks.OnComplete(ev)
			}
			app.Metrics.Counter("rawgo_concurrency_completed_total").Inc()
			errMsg := ""
			if ev.Err != nil {
				errMsg = ev.Err.Error()
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "concurrency.task.completed",
				Source: "concurrency",
				Payload: map[string]any{
					"executor":      ev.ExecutorName,
					"task_id":       ev.TaskID,
					"task_name":     ev.TaskName,
					"outcome":       ev.Outcome.String(),
					"weight":        ev.Weight,
					"queue_wait_ms": float64(ev.Timing.QueueWait.Microseconds()) / 1000.0,
					"exec_ms":       float64(ev.Timing.ExecutionDuration.Microseconds()) / 1000.0,
					"error":         errMsg,
				},
			})
		},
		OnPanic: func(ev concurrency.TaskEvent, pErr *concurrency.PanicError) {
			if userHooks.OnPanic != nil {
				userHooks.OnPanic(ev, pErr)
			}
			app.Metrics.Counter("rawgo_concurrency_panicked_total").Inc()
			app.Logger.ErrorContext(context.Background(), "concurrency task panic recovered",
				slog.String("executor", ev.ExecutorName),
				slog.String("task_name", ev.TaskName),
				slog.Uint64("task_id", ev.TaskID),
				slog.String("error", pErr.Error()),
			)
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "concurrency.task.panicked",
				Source: "concurrency",
				Payload: map[string]any{
					"executor":  ev.ExecutorName,
					"task_id":   ev.TaskID,
					"task_name": ev.TaskName,
					"error":     pErr.Error(),
				},
			})
		},
		OnStateChange: func(from, to concurrency.ExecutorState) {
			if userHooks.OnStateChange != nil {
				userHooks.OnStateChange(from, to)
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "concurrency.state.changed",
				Source: "concurrency",
				Payload: map[string]any{
					"from": from.String(),
					"to":   to.String(),
				},
			})
		},
	}

	exec, err := concurrency.NewExecutor(eCfg)
	if err != nil {
		budget.Close()
		return err
	}
	app.Concurrency = exec

	app.Health.Register("concurrency", func(_ context.Context) error {
		st := app.Concurrency.Stats()
		if st.State == concurrency.StateTerminated {
			return concurrency.ErrExecutorClosed
		}
		if st.StuckTasks > 0 {
			return fmt.Errorf("concurrency executor has %d stuck task(s)", st.StuckTasks)
		}
		return nil
	})

	// Register reusable MVC business operations so HTTP controllers, CLI commands, and queue jobs
	// share the exact same concurrency logic.
	app.RegisterOperation("concurrency.stats", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return map[string]any{
			"executor": a.Concurrency.Stats(),
			"budget":   a.ConcurrencyBudget.Stats(),
		}, nil
	})

	app.RegisterOperation("concurrency.exec", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		if strings.TrimSpace(name) == "" {
			name = "mvc-task"
		}
		weight := int64(1)
		if w, ok := input["weight"].(int); ok && w > 0 {
			weight = int64(w)
		} else if wf, ok := input["weight"].(float64); ok && wf > 0 {
			weight = int64(wf)
		}
		payload, _ := input["payload"].(string)
		shouldPanic, _ := input["panic"].(bool)
		fut, err := concurrency.SubmitValue[map[string]any](a.Concurrency, ctx, func(taskCtx context.Context) (map[string]any, error) {
			if shouldPanic {
				panic("simulated panic in concurrency.exec")
			}
			if err := taskCtx.Err(); err != nil {
				return nil, err
			}
			return map[string]any{
				"name":    name,
				"weight":  weight,
				"payload": strings.ToUpper(strings.TrimSpace(payload)),
				"status":  "completed",
			}, nil
		}, concurrency.WithTaskName(name), concurrency.WithTaskWeight(weight))
		if err != nil {
			return nil, err
		}
		val, _, timing, waitErr := fut.Result(ctx)
		if waitErr != nil {
			return nil, waitErr
		}
		val["queue_wait_ns"] = timing.QueueWait.Nanoseconds()
		val["exec_ns"] = timing.ExecutionDuration.Nanoseconds()
		return val, nil
	})

	app.RegisterOperation("concurrency.fanout", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		var items []string
		if rawItems, ok := input["items"].([]string); ok {
			items = rawItems
		} else if anyItems, ok := input["items"].([]any); ok {
			for _, it := range anyItems {
				if s, ok := it.(string); ok {
					items = append(items, s)
				}
			}
		}
		mode := concurrency.CancelOnError
		if mStr, ok := input["mode"].(string); ok && strings.EqualFold(strings.TrimSpace(mStr), "collect_all") {
			mode = concurrency.CollectAll
		}
		rg, err := concurrency.NewResultGroup[string](ctx, concurrency.ResultGroupConfig[string]{
			GroupConfig: concurrency.GroupConfig{
				Name:     "mvc-fanout",
				Mode:     mode,
				Executor: a.Concurrency,
			},
			MaxRetainedResults: len(items) + 16,
		})
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			itemCopy := item
			if err := rg.Submit(ctx, func(_ context.Context) (string, error) {
				if strings.EqualFold(strings.TrimSpace(itemCopy), "FAIL") {
					return "", fmt.Errorf("item failed: %s", itemCopy)
				}
				return "processed:" + strings.TrimSpace(itemCopy), nil
			}); err != nil {
				return nil, err
			}
		}
		indexed, rep, waitErr := rg.Wait(ctx)
		results := make([]string, 0, len(indexed))
		for _, ir := range indexed {
			results = append(results, ir.Value)
		}
		return map[string]any{
			"results": results,
			"report":  rep,
		}, waitErr
	})

	app.RegisterOperation("concurrency.pipeline", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		var items []string
		if rawItems, ok := input["items"].([]string); ok {
			items = rawItems
		} else if anyItems, ok := input["items"].([]any); ok {
			for _, it := range anyItems {
				if s, ok := it.(string); ok {
					items = append(items, s)
				}
			}
		}
		orderPolicy := concurrency.OrderPreserveInput
		if ord, ok := input["order"].(string); ok && strings.EqualFold(strings.TrimSpace(ord), "unordered") {
			orderPolicy = concurrency.OrderUnordered
		}
		workers := 4
		if w, ok := input["workers"].(int); ok && w > 0 {
			workers = w
		} else if wf, ok := input["workers"].(float64); ok && wf > 0 {
			workers = int(wf)
		}
		src := concurrency.SourceFromSlice(ctx, items, 4)
		out, handle, err := concurrency.Pipe(ctx, src, concurrency.StageConfig{
			Name:             "mvc-pipeline-stage",
			Workers:          workers,
			OutputBuffer:     8,
			Order:            orderPolicy,
			MaxReorderBuffer: 16,
			Budget:           a.ConcurrencyBudget,
			ItemWeight:       1,
		}, func(_ context.Context, item string) (string, error) {
			if strings.EqualFold(strings.TrimSpace(item), "FAIL") {
				return "", fmt.Errorf("pipeline stage error on %q", item)
			}
			return "[" + strings.ToUpper(strings.TrimSpace(item)) + "]", nil
		})
		if err != nil {
			return nil, err
		}
		collected, collectErr := concurrency.CollectStream(ctx, out, len(items)+16, handle)
		if collectErr != nil {
			return nil, collectErr
		}
		return map[string]any{
			"order":   orderPolicy,
			"count":   len(collected),
			"outputs": collected,
		}, nil
	})

	app.RegisterOperation("concurrency.budget_check", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		weight := int64(2)
		if w, ok := input["weight"].(int); ok && w > 0 {
			weight = int64(w)
		} else if wf, ok := input["weight"].(float64); ok && wf > 0 {
			weight = int64(wf)
		}
		lease, err := a.ConcurrencyBudget.Acquire(ctx, weight)
		if err != nil {
			return nil, err
		}
		reservedDuring := a.ConcurrencyBudget.Stats().Reserved
		if weight > 1 {
			_ = lease.Shrink(1)
		}
		reservedAfterShrink := a.ConcurrencyBudget.Stats().Reserved
		lease.Release()
		return map[string]any{
			"reserved_during":       reservedDuring,
			"reserved_after_shrink": reservedAfterShrink,
			"reserved_after_rel":    a.ConcurrencyBudget.Stats().Reserved,
		}, nil
	})

	return nil
}

// RunBoundedTask submits fn to app.Concurrency with the given name and weight and waits for completion.
func (app *App) RunBoundedTask(ctx context.Context, name string, weight int64, fn concurrency.TaskFunc) (concurrency.TaskTiming, error) {
	fut, err := app.Concurrency.Submit(ctx, fn, concurrency.WithTaskName(name), concurrency.WithTaskWeight(weight))
	if err != nil {
		return concurrency.TaskTiming{}, err
	}
	_, _, timing, waitErr := fut.Result(ctx)
	return timing, waitErr
}

// NewTaskGroup creates a scoped *concurrency.TaskGroup backed by app.Concurrency.
func (app *App) NewTaskGroup(ctx context.Context, mode concurrency.GroupMode, maxConcurrency int) (*concurrency.TaskGroup, error) {
	return concurrency.NewTaskGroup(ctx, concurrency.GroupConfig{
		Name:           "mvc-task-group",
		Mode:           mode,
		MaxConcurrency: maxConcurrency,
		Executor:       app.Concurrency,
	})
}

// AcquireConcurrencyBudget acquires weight units from app.ConcurrencyBudget.
func (app *App) AcquireConcurrencyBudget(ctx context.Context, weight int64) (*concurrency.Lease, error) {
	return app.ConcurrencyBudget.Acquire(ctx, weight)
}

// MountConcurrencyEndpoints mounts JSON inspection and execution endpoints for rawgo-concurrency
// under basePath (default "/api/concurrency") on app.Router.
func (app *App) MountConcurrencyEndpoints(basePath string) {
	base := strings.TrimRight(strings.TrimSpace(basePath), "/")
	if base == "" {
		base = "/api/concurrency"
	}

	app.Router.Handle(http.MethodGet, base+"/stats", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := app.ExecuteOperation(r.Context(), "concurrency.stats", nil)
		writeConcurrencyJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/exec", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeConcurrencyJSONResponse(w, nil, err)
			return
		}
		res, err := app.ExecuteOperation(r.Context(), "concurrency.exec", body)
		writeConcurrencyJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/fanout", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeConcurrencyJSONResponse(w, nil, err)
			return
		}
		res, err := app.ExecuteOperation(r.Context(), "concurrency.fanout", body)
		writeConcurrencyJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/pipeline", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeConcurrencyJSONResponse(w, nil, err)
			return
		}
		res, err := app.ExecuteOperation(r.Context(), "concurrency.pipeline", body)
		writeConcurrencyJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/budget-check", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeConcurrencyJSONResponse(w, nil, err)
			return
		}
		res, err := app.ExecuteOperation(r.Context(), "concurrency.budget_check", body)
		writeConcurrencyJSONResponse(w, res, err)
	}))
}

func writeConcurrencyJSONResponse(w http.ResponseWriter, data any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, concurrency.ErrOverloaded):
			status = http.StatusTooManyRequests
		case errors.Is(err, concurrency.ErrExecutorClosed), errors.Is(err, concurrency.ErrBudgetClosed), errors.Is(err, concurrency.ErrGroupClosed):
			status = http.StatusServiceUnavailable
		case errors.Is(err, concurrency.ErrWeightExceedsCapacity), errors.Is(err, concurrency.ErrInvalidWeight), errors.Is(err, concurrency.ErrInvalidConfig):
			status = http.StatusUnprocessableEntity
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, concurrency.ErrShutdownTimeout):
			status = http.StatusGatewayTimeout
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "data": data})
		return
	}
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(data)
}

// StartConcurrencyTimeouts returns the default graceful drain timeout for concurrency subsystems.
func (app *App) StartConcurrencyTimeouts() time.Duration {
	return 5 * time.Second
}

// NewWorkStealingPool constructs a concurrency.WorkStealingPool with per-worker LIFO deques
// and peer FIFO stealing using the standalone concurrency v0.2.0 public API.
func (app *App) NewWorkStealingPool(cfg concurrency.WorkStealingConfig) (*concurrency.WorkStealingPool, error) {
	return concurrency.NewWorkStealingPool(cfg)
}

// RunNursery executes body inside a lexically scoped concurrency.Nursery that guarantees
// zero leaked child goroutines when RunNursery returns.
func (app *App) RunNursery(ctx context.Context, cfg concurrency.NurseryConfig, body func(n *concurrency.Nursery) error) error {
	return concurrency.RunNursery(ctx, cfg, body)
}
