package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

// ReconcileRouter multiplexes reconciliation attempts by resource Kind (or "namespace/kind")
// to registered reconcile.HandlerFunc controllers while delegating all queuing, single-flight
// serialization, backoff, uncertainty tracking, and lifecycle management to a single
// *reconcile.Engine instance.
type ReconcileRouter struct {
	mu             sync.RWMutex
	byKind         map[string]reconcile.HandlerFunc
	byNamespaced   map[string]reconcile.HandlerFunc
	defaultHandler reconcile.HandlerFunc
}

// NewReconcileRouter creates a new ReconcileRouter.
func NewReconcileRouter() *ReconcileRouter {
	return &ReconcileRouter{
		byKind:       make(map[string]reconcile.HandlerFunc),
		byNamespaced: make(map[string]reconcile.HandlerFunc),
		defaultHandler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			rev := attempt.KnownDesiredRevision
			if rev == "" {
				rev = "v1"
			}
			return reconcile.Converged(rev,
				reconcile.WithDesiredRevision(rev),
				reconcile.WithResultIncarnation(attempt.KnownIncarnation),
				reconcile.WithNote("default mvc reconciler noop convergence"),
			), nil
		},
	}
}

// RegisterKind registers a reconcile.HandlerFunc for all keys matching kind.
func (r *ReconcileRouter) RegisterKind(kind string, handler reconcile.HandlerFunc) {
	if r == nil || handler == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byKind[strings.TrimSpace(kind)] = handler
}

// RegisterNamespaceKind registers a reconcile.HandlerFunc for keys matching namespace and kind.
func (r *ReconcileRouter) RegisterNamespaceKind(namespace, kind string, handler reconcile.HandlerFunc) {
	if r == nil || handler == nil {
		return
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byNamespaced[ns+"/"+strings.TrimSpace(kind)] = handler
}

// SetDefault sets the fallback reconcile.HandlerFunc used when no Kind-specific handler matches.
func (r *ReconcileRouter) SetDefault(handler reconcile.HandlerFunc) {
	if r == nil || handler == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.defaultHandler = handler
}

// Handle dispatches attempt to the matching registered reconcile.HandlerFunc.
func (r *ReconcileRouter) Handle(ctx context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
	r.mu.RLock()
	nsKey := attempt.Key.Namespace + "/" + attempt.Key.Kind
	h, ok := r.byNamespaced[nsKey]
	if !ok {
		h, ok = r.byKind[attempt.Key.Kind]
	}
	if !ok {
		h = r.defaultHandler
	}
	r.mu.RUnlock()

	if h == nil {
		return reconcile.PermanentError(fmt.Errorf("no reconciler registered for kind %q", attempt.Key.Kind)), nil
	}
	return h(ctx, attempt)
}

// RegisterReconciler registers a reconcile.HandlerFunc for a resource Kind on app.ReconcileRouter.
func (app *App) RegisterReconciler(kind string, handler reconcile.HandlerFunc) {
	if app.ReconcileRouter != nil {
		app.ReconcileRouter.RegisterKind(kind, handler)
	}
}

// RegisterNamespacedReconciler registers a reconcile.HandlerFunc for a specific (namespace, kind) pair.
func (app *App) RegisterNamespacedReconciler(namespace, kind string, handler reconcile.HandlerFunc) {
	if app.ReconcileRouter != nil {
		app.ReconcileRouter.RegisterNamespaceKind(namespace, kind, handler)
	}
}

// SetDefaultReconciler sets the fallback reconcile.HandlerFunc on app.ReconcileRouter.
func (app *App) SetDefaultReconciler(handler reconcile.HandlerFunc) {
	if app.ReconcileRouter != nil {
		app.ReconcileRouter.SetDefault(handler)
	}
}

func (app *App) configureReconcileIntegration(customCfg *reconcile.Config) error {
	router := NewReconcileRouter()
	app.ReconcileRouter = router

	var cfg reconcile.Config
	if customCfg != nil {
		cfg = *customCfg
		if cfg.Handler != nil {
			router.SetDefault(cfg.Handler)
		}
	} else {
		cfg = reconcile.DefaultConfig(router.Handle)
		cfg.Name = "mvc-reconcile"
		cfg.MinAttemptInterval = time.Millisecond
	}
	cfg.Handler = router.Handle

	if cfg.EffectLedger == nil {
		ledgerPath := filepath.Join(app.DataDir, "reconcile", "effects.ndjson")
		ledger, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{
			Path:                ledgerPath,
			CompactionThreshold: 256,
		})
		if err != nil {
			return err
		}
		cfg.EffectLedger = ledger
		app.ReconcileLedger = ledger
	}

	userHooks := cfg.Hooks
	cfg.Hooks = reconcile.Hooks{
		OnTrigger: func(ev reconcile.TriggerEvent) {
			if userHooks.OnTrigger != nil {
				userHooks.OnTrigger(ev)
			}
			app.Metrics.Counter("rawgo_reconcile_triggers_total").Inc()
			if ev.Coalesced {
				app.Metrics.Counter("rawgo_reconcile_triggers_coalesced_total").Inc()
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "reconcile.trigger",
				Source: "reconcile",
				Payload: map[string]any{
					"key":              ev.Key.String(),
					"reason":           ev.Reason,
					"source":           ev.Source,
					"desired_revision": ev.DesiredRevision,
					"incarnation":      ev.Incarnation,
					"coalesced":        ev.Coalesced,
				},
			})
		},
		OnAttemptStart: func(ev reconcile.AttemptStartEvent) {
			if userHooks.OnAttemptStart != nil {
				userHooks.OnAttemptStart(ev)
			}
			app.Metrics.Counter("rawgo_reconcile_attempts_started_total").Inc()
		},
		OnAttemptComplete: func(ev reconcile.AttemptCompleteEvent) {
			if userHooks.OnAttemptComplete != nil {
				userHooks.OnAttemptComplete(ev)
			}
			app.Metrics.Counter("rawgo_reconcile_attempts_completed_total").Inc()
			switch ev.Outcome {
			case reconcile.OutcomeConverged, reconcile.OutcomeConvergedAbsent:
				app.Metrics.Counter("rawgo_reconcile_converged_total").Inc()
			case reconcile.OutcomeTransientError, reconcile.OutcomePermanentError:
				app.Metrics.Counter("rawgo_reconcile_failures_total").Inc()
			case reconcile.OutcomeUncertain:
				app.Metrics.Counter("rawgo_reconcile_uncertain_total").Inc()
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "reconcile.attempt.completed",
				Source: "reconcile",
				Payload: map[string]any{
					"key":               ev.Key.String(),
					"attempt_id":        ev.AttemptID,
					"fencing_token":     ev.FencingToken,
					"outcome":           string(ev.Outcome),
					"phase":             string(ev.Phase),
					"desired_revision":  ev.DesiredRevision,
					"observed_revision": ev.ObservedRevision,
					"incarnation":       ev.Incarnation,
					"duration_ms":       float64(ev.Duration.Microseconds()) / 1000.0,
					"dirty_requeued":    ev.DirtyRequeued,
					"error":             ev.ErrorText,
				},
			})
		},
		OnPhaseTransition: func(ev reconcile.PhaseTransitionEvent) {
			if userHooks.OnPhaseTransition != nil {
				userHooks.OnPhaseTransition(ev)
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "reconcile.phase.transition",
				Source: "reconcile",
				Payload: map[string]any{
					"key":    ev.Key.String(),
					"from":   string(ev.From),
					"to":     string(ev.To),
					"reason": ev.Reason,
				},
			})
		},
		OnUncertainEffect: func(rec reconcile.EffectRecord) {
			if userHooks.OnUncertainEffect != nil {
				userHooks.OnUncertainEffect(rec)
			}
			app.Logger.WarnContext(context.Background(), "reconcile external effect outcome is uncertain",
				slog.String("key", rec.Key.String()),
				slog.String("operation_id", rec.OperationID),
				slog.String("step", rec.Step),
				slog.String("error", rec.ErrorText),
			)
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "reconcile.effect.uncertain",
				Source: "reconcile",
				Payload: map[string]any{
					"key":          rec.Key.String(),
					"operation_id": rec.OperationID,
					"step":         rec.Step,
					"error":        rec.ErrorText,
				},
			})
		},
		OnPanic: func(pErr *reconcile.PanicError) {
			if userHooks.OnPanic != nil {
				userHooks.OnPanic(pErr)
			}
			app.Metrics.Counter("rawgo_reconcile_panics_total").Inc()
			app.Logger.ErrorContext(context.Background(), "reconcile panic recovered",
				slog.String("key", pErr.Key.String()),
				slog.String("boundary", pErr.Boundary),
				slog.String("error", pErr.Error()),
			)
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "reconcile.panic",
				Source: "reconcile",
				Payload: map[string]any{
					"key":      pErr.Key.String(),
					"boundary": pErr.Boundary,
					"error":    pErr.Error(),
				},
			})
		},
		OnAdmissionRejected: func(key reconcile.Key, err error) {
			if userHooks.OnAdmissionRejected != nil {
				userHooks.OnAdmissionRejected(key, err)
			}
			app.Metrics.Counter("rawgo_reconcile_rejected_total").Inc()
		},
		OnResync: func(rep reconcile.ResyncReport) {
			if userHooks.OnResync != nil {
				userHooks.OnResync(rep)
			}
			app.Metrics.Counter("rawgo_reconcile_resyncs_total").Inc()
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "reconcile.resync",
				Source: "reconcile",
				Payload: map[string]any{
					"pages_read":      rep.PagesRead,
					"keys_discovered": rep.KeysDiscovered,
					"keys_triggered":  rep.KeysTriggered,
					"keys_coalesced":  rep.KeysCoalesced,
					"truncated":       rep.Truncated,
				},
			})
		},
		OnSourceStateChange: userHooks.OnSourceStateChange,
	}

	eng, err := reconcile.NewEngine(cfg)
	if err != nil {
		if app.ReconcileLedger != nil {
			_ = app.ReconcileLedger.Close()
		}
		return err
	}
	app.Reconcile = eng

	app.Health.Register("reconcile", func(_ context.Context) error {
		st := app.Reconcile.Stats()
		if st.Stopped {
			return reconcile.ErrEngineStopped
		}
		if st.StuckKeys > 0 {
			return fmt.Errorf("reconcile engine has %d stuck key(s)", st.StuckKeys)
		}
		return nil
	})

	// Register reusable MVC business operations so HTTP controllers, CLI commands, and queue jobs
	// share the exact same reconciliation logic.
	app.RegisterOperation("reconcile.trigger", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		key, opts, err := parseReconcileTriggerInput(input)
		if err != nil {
			return nil, err
		}
		return a.Reconcile.Trigger(ctx, key, opts...)
	})

	app.RegisterOperation("reconcile.sync", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		key, opts, err := parseReconcileTriggerInput(input)
		if err != nil {
			return nil, err
		}
		return a.Reconcile.ReconcileSync(ctx, key, opts...)
	})

	app.RegisterOperation("reconcile.inspect", func(_ context.Context, a *App, input map[string]any) (any, error) {
		key, err := parseReconcileKeyInput(input)
		if err != nil {
			return nil, err
		}
		st, ok := a.Reconcile.InspectKey(key)
		if !ok {
			return nil, reconcile.ErrKeyNotFound
		}
		return st, nil
	})

	app.RegisterOperation("reconcile.list", func(_ context.Context, a *App, input map[string]any) (any, error) {
		var filter reconcile.KeyFilter
		if ns, ok := input["namespace"].(string); ok {
			filter.Namespace = strings.TrimSpace(ns)
		}
		if kind, ok := input["kind"].(string); ok {
			filter.Kind = strings.TrimSpace(kind)
		}
		if phase, ok := input["phase"].(string); ok {
			filter.Phase = reconcile.Phase(strings.TrimSpace(phase))
		}
		if stuck, ok := input["only_stuck"].(bool); ok {
			filter.OnlyStuck = stuck
		}
		if limit, ok := input["limit"].(int); ok {
			filter.Limit = limit
		}
		return a.Reconcile.ListKeys(filter), nil
	})

	app.RegisterOperation("reconcile.stats", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return map[string]any{
			"stats":     a.Reconcile.Stats(),
			"telemetry": a.Reconcile.TelemetrySummary(),
		}, nil
	})

	app.RegisterOperation("reconcile.resync", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		return a.Reconcile.RunResync(ctx)
	})

	app.RegisterOperation("reconcile.reset_failure", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		key, opts, err := parseReconcileTriggerInput(input)
		if err != nil {
			return nil, err
		}
		if err := a.Reconcile.ResetFailureState(ctx, key, opts...); err != nil {
			return nil, err
		}
		st, _ := a.Reconcile.InspectKey(key)
		return st, nil
	})

	app.RegisterOperation("reconcile.resolve_uncertain", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		key, err := parseReconcileKeyInput(input)
		if err != nil {
			return nil, err
		}
		resRaw, _ := input["resolution"].(string)
		extRef, _ := input["external_ref"].(string)
		note, _ := input["note"].(string)
		var meta map[string]string
		if m, ok := input["metadata"].(map[string]string); ok {
			meta = m
		}
		if err := a.Reconcile.ResolveUncertainEffect(ctx, key, reconcile.EffectResolution(strings.TrimSpace(resRaw)), extRef, meta, note); err != nil {
			return nil, err
		}
		st, _ := a.Reconcile.InspectKey(key)
		return st, nil
	})

	app.RegisterOperation("reconcile.cancel_key", func(_ context.Context, a *App, input map[string]any) (any, error) {
		key, err := parseReconcileKeyInput(input)
		if err != nil {
			return nil, err
		}
		reason, _ := input["reason"].(string)
		if reason == "" {
			reason = "mvc_cancel"
		}
		ok := a.Reconcile.CancelKey(key, reason)
		return map[string]any{"key": key.String(), "canceled": ok}, nil
	})

	return nil
}

func parseReconcileKeyInput(input map[string]any) (reconcile.Key, error) {
	if input == nil {
		return reconcile.Key{}, reconcile.ErrInvalidKey
	}
	if k, ok := input["key"].(reconcile.Key); ok {
		return k, k.Valid()
	}
	if raw, ok := input["key"].(string); ok && strings.TrimSpace(raw) != "" {
		return reconcile.ParseKey(raw)
	}
	ns, _ := input["namespace"].(string)
	kind, _ := input["kind"].(string)
	name, _ := input["name"].(string)
	k := reconcile.NewKey(ns, kind, name)
	return k, k.Valid()
}

func parseReconcileTriggerInput(input map[string]any) (reconcile.Key, []reconcile.TriggerOption, error) {
	key, err := parseReconcileKeyInput(input)
	if err != nil {
		return reconcile.Key{}, nil, err
	}
	var opts []reconcile.TriggerOption
	if reason, ok := input["reason"].(string); ok && strings.TrimSpace(reason) != "" {
		opts = append(opts, reconcile.WithReason(reason))
	}
	if source, ok := input["source"].(string); ok && strings.TrimSpace(source) != "" {
		opts = append(opts, reconcile.WithSource(source))
	}
	if rev, ok := input["desired_revision"].(string); ok && strings.TrimSpace(rev) != "" {
		opts = append(opts, reconcile.WithTriggerDesiredRevision(rev))
	}
	if inc, ok := input["incarnation"].(string); ok && strings.TrimSpace(inc) != "" {
		opts = append(opts, reconcile.WithTriggerIncarnation(inc))
	}
	if reset, ok := input["reset_backoff"].(bool); ok && reset {
		opts = append(opts, reconcile.WithResetBackoff(true))
	}
	if delayMs, ok := input["delay_ms"].(int); ok && delayMs > 0 {
		opts = append(opts, reconcile.WithTriggerDelay(time.Duration(delayMs)*time.Millisecond))
	} else if delayFloat, ok := input["delay_ms"].(float64); ok && delayFloat > 0 {
		opts = append(opts, reconcile.WithTriggerDelay(time.Duration(delayFloat)*time.Millisecond))
	}
	return key, opts, nil
}

// MountReconcileEndpoints mounts JSON inspection and administrative reconciliation endpoints
// under basePath (default "/api/reconcile") on app.Router.
func (app *App) MountReconcileEndpoints(basePath string) {
	base := strings.TrimRight(strings.TrimSpace(basePath), "/")
	if base == "" {
		base = "/api/reconcile"
	}

	app.Router.Handle(http.MethodGet, base+"/stats", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := app.ExecuteOperation(r.Context(), "reconcile.stats", nil)
		writeReconcileJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodGet, base+"/keys", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		res, err := app.ExecuteOperation(r.Context(), "reconcile.list", map[string]any{
			"namespace":  q.Get("namespace"),
			"kind":       q.Get("kind"),
			"phase":      q.Get("phase"),
			"only_stuck": q.Get("only_stuck") == "true",
		})
		writeReconcileJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodGet, base+"/inspect", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		res, err := app.ExecuteOperation(r.Context(), "reconcile.inspect", map[string]any{
			"key":       q.Get("key"),
			"namespace": q.Get("namespace"),
			"kind":      q.Get("kind"),
			"name":      q.Get("name"),
		})
		writeReconcileJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/trigger", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeReconcileJSONResponse(w, nil, err)
			return
		}
		res, err := app.ExecuteOperation(r.Context(), "reconcile.trigger", body)
		writeReconcileJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/sync", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeReconcileJSONResponse(w, nil, err)
			return
		}
		res, err := app.ExecuteOperation(r.Context(), "reconcile.sync", body)
		writeReconcileJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/resync", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := app.ExecuteOperation(r.Context(), "reconcile.resync", nil)
		writeReconcileJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/reset-failure", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeReconcileJSONResponse(w, nil, err)
			return
		}
		res, err := app.ExecuteOperation(r.Context(), "reconcile.reset_failure", body)
		writeReconcileJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/resolve-uncertain", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeReconcileJSONResponse(w, nil, err)
			return
		}
		res, err := app.ExecuteOperation(r.Context(), "reconcile.resolve_uncertain", body)
		writeReconcileJSONResponse(w, res, err)
	}))

	app.Router.Handle(http.MethodPost, base+"/cancel", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeReconcileJSONResponse(w, nil, err)
			return
		}
		res, err := app.ExecuteOperation(r.Context(), "reconcile.cancel_key", body)
		writeReconcileJSONResponse(w, res, err)
	}))
}

func writeReconcileJSONResponse(w http.ResponseWriter, data any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, reconcile.ErrKeyNotFound):
			status = http.StatusNotFound
		case errors.Is(err, reconcile.ErrQueueFull), errors.Is(err, reconcile.ErrMaxKeysExceeded):
			status = http.StatusTooManyRequests
		case errors.Is(err, reconcile.ErrEngineShuttingDown), errors.Is(err, reconcile.ErrEngineStopped):
			status = http.StatusServiceUnavailable
		case errors.Is(err, reconcile.ErrIncarnationMismatch), errors.Is(err, reconcile.ErrVersionConflict), errors.Is(err, reconcile.ErrUncertainEffectPending):
			status = http.StatusConflict
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(data)
}

// OpenDurableSagaCoordinator opens a crash-safe CRC32C WAL-backed reconcile.DurableSagaCoordinator
// defaulting StoragePath into filepath.Join(app.DataDir, "reconcile", "sagas.wal") when
// cfg.StoragePath is empty and app.DataDir is configured.
func (app *App) OpenDurableSagaCoordinator(cfg reconcile.DurableSagaConfig) (*reconcile.DurableSagaCoordinator, error) {
	if strings.TrimSpace(cfg.StoragePath) == "" && app != nil && strings.TrimSpace(app.DataDir) != "" {
		cfg.StoragePath = filepath.Join(app.DataDir, "reconcile", "sagas.wal")
	}
	return reconcile.OpenDurableSagaCoordinator(cfg)
}

// NewMerkleDriftTree constructs a 2-level SHA-256 reconcile.MerkleDriftTree for O(k log N)
// desired-vs-observed anti-entropy reconciliation.
func (app *App) NewMerkleDriftTree(fanout int) *reconcile.MerkleDriftTree {
	return reconcile.NewMerkleDriftTree(fanout)
}

// TriggerReconcileMerkleDiff diffs desired and observed MerkleDriftTrees and triggers
// reconciliation on app.Reconcile strictly for drifted, missing, or extra keys.
func (app *App) TriggerReconcileMerkleDiff(
	ctx context.Context,
	desired, observed *reconcile.MerkleDriftTree,
	opts ...reconcile.TriggerOption,
) (reconcile.DriftDiffResult, int, error) {
	diff := reconcile.DiffMerkleTrees(desired, observed)
	if app == nil || app.Reconcile == nil || diff.InSync() {
		return diff, 0, nil
	}
	triggered, err := app.Reconcile.TriggerMerkleDiff(ctx, desired, observed, opts...)
	return diff, triggered, err
}
