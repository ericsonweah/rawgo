package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/resilience"
)

// ResilienceIntegrationConfig allows customizing MVC's composed rawgo-resilience policies.
type ResilienceIntegrationConfig struct {
	RetryConfig        *resilience.RetryConfig
	RetryBudgetConfig  *resilience.RetryBudgetConfig
	BreakerConfig      *resilience.CircuitBreakerConfig
	BulkheadConfig     *resilience.BulkheadConfig
	RateLimiterConfig  *resilience.RateLimiterConfig
	KeyedRateConfig    *resilience.KeyedRateLimiterConfig
	KeyedBreakerConfig *resilience.KeyedCircuitBreakersConfig
	KeyedBulkheadCfg   *resilience.KeyedBulkheadsConfig
}

// KeyedRegistryStats summarizes active keys, evictions, and overflows for a keyed registry.
type KeyedRegistryStats struct {
	ActiveKeys int    `json:"active_keys"`
	Evictions  uint64 `json:"evictions_total"`
	Overflows  uint64 `json:"overflow_total"`
}

// ResilienceInspectionReport is the JSON snapshot returned by ResilienceSnapshot and MountResilienceInspector.
type ResilienceInspectionReport struct {
	Pipeline         resilience.PipelineSnapshot         `json:"pipeline"`
	HTTPRoundTripper resilience.HTTPSnapshot             `json:"http_round_tripper"`
	KeyedRateLimiter resilience.KeyedRateLimiterSnapshot `json:"keyed_rate_limiter"`
	KeyedBreakers    KeyedRegistryStats                  `json:"keyed_circuit_breakers"`
	KeyedBulkheads   KeyedRegistryStats                  `json:"keyed_bulkheads"`
}

func (app *App) configureResilienceIntegration(custom *ResilienceIntegrationConfig) error {
	hooks := resilience.Hooks{
		OnAttemptComplete: func(ev resilience.AttemptCompleteEvent) {
			app.Metrics.Counter("rawgo_resilience_attempts_total").Inc()
			if ev.Err != nil {
				app.Metrics.Counter("rawgo_resilience_attempt_failures_total").Inc()
			}
		},
		OnRetryDelay: func(ev resilience.RetryDelayEvent) {
			app.Metrics.Counter("rawgo_resilience_retries_scheduled_total").Inc()
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "resilience.retry.scheduled",
				Source: "resilience",
				Payload: map[string]any{
					"operation":    ev.Operation,
					"next_attempt": ev.NextAttempt,
					"delay_ms":     float64(ev.Delay.Microseconds()) / 1000.0,
					"cause_err":    errorString(ev.Cause),
				},
			})
		},
		OnExhausted: func(ev resilience.ExhaustedEvent) {
			app.Metrics.Counter("rawgo_resilience_exhausted_total").Inc()
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "resilience.retry.exhausted",
				Source: "resilience",
				Payload: map[string]any{
					"operation":   ev.Operation,
					"attempts":    ev.Attempts,
					"stop_reason": string(ev.StopReason),
					"effect":      string(ev.Effect),
					"error":       errorString(ev.Err),
				},
			})
		},
		OnUncertainOutcome: func(ev resilience.UncertainOutcomeEvent) {
			app.Metrics.Counter("rawgo_resilience_uncertain_outcomes_total").Inc()
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "resilience.outcome.uncertain",
				Source: "resilience",
				Payload: map[string]any{
					"operation":           ev.Operation,
					"attempt":             ev.Attempt,
					"effect":              string(ev.Effect),
					"reconciliation_hint": ev.ReconciliationHint,
					"error":               errorString(ev.Err),
				},
			})
		},
		OnBreakerStateChange: func(ev resilience.BreakerTransitionEvent) {
			app.Metrics.Counter("rawgo_resilience_breaker_transitions_total").Inc()
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "resilience.breaker.transition",
				Source: "resilience",
				Payload: map[string]any{
					"breaker":    ev.Name,
					"from_state": string(ev.From),
					"to_state":   string(ev.To),
					"generation": ev.Generation,
					"reason":     ev.Reason,
				},
			})
		},
		OnAdmissionRejected: func(ev resilience.AdmissionRejectedEvent) {
			app.Metrics.Counter("rawgo_resilience_admission_rejected_total").Inc()
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "resilience.admission.rejected",
				Source: "resilience",
				Payload: map[string]any{
					"policy_name": ev.PolicyName,
					"key":         ev.Key,
					"in_flight":   ev.InFlight,
					"waiters":     ev.Waiters,
					"reason":      errorString(ev.Reason),
				},
			})
		},
	}

	var rbCfg resilience.RetryBudgetConfig
	if custom != nil && custom.RetryBudgetConfig != nil {
		rbCfg = *custom.RetryBudgetConfig
	} else {
		rbCfg = resilience.RetryBudgetConfig{
			RetryRatio:       0.2,
			BurstRetries:     10,
			MinRetriesPerSec: 2,
		}
	}
	rb, err := resilience.NewRetryBudget(rbCfg)
	if err != nil {
		return err
	}

	var rCfg resilience.RetryConfig
	if custom != nil && custom.RetryConfig != nil {
		rCfg = *custom.RetryConfig
	} else {
		rCfg = resilience.DefaultRetryConfig("mvc-retry")
		rCfg.Budget = rb
	}
	rCfg.Hooks = mergeResilienceHooks(rCfg.Hooks, hooks)
	retryer, err := resilience.NewRetryer(rCfg)
	if err != nil {
		return err
	}

	var cbCfg resilience.CircuitBreakerConfig
	if custom != nil && custom.BreakerConfig != nil {
		cbCfg = *custom.BreakerConfig
	} else {
		cbCfg = resilience.DefaultCircuitBreakerConfig("mvc-circuit-breaker")
	}
	cbCfg.Hooks = mergeResilienceHooks(cbCfg.Hooks, hooks)
	breaker, err := resilience.NewCircuitBreaker(cbCfg)
	if err != nil {
		return err
	}

	var bhCfg resilience.BulkheadConfig
	if custom != nil && custom.BulkheadConfig != nil {
		bhCfg = *custom.BulkheadConfig
	} else {
		bhCfg = resilience.DefaultBulkheadConfig("mvc-bulkhead")
	}
	bhCfg.Hooks = mergeResilienceHooks(bhCfg.Hooks, hooks)
	bulkhead, err := resilience.NewBulkhead(bhCfg)
	if err != nil {
		return err
	}

	var rlCfg resilience.RateLimiterConfig
	if custom != nil && custom.RateLimiterConfig != nil {
		rlCfg = *custom.RateLimiterConfig
	} else {
		rlCfg = resilience.DefaultRateLimiterConfig("mvc-rate-limiter")
	}
	rlCfg.Hooks = mergeResilienceHooks(rlCfg.Hooks, hooks)
	limiter, err := resilience.NewRateLimiter(rlCfg)
	if err != nil {
		return err
	}

	pipe, err := resilience.NewPipeline(resilience.PipelineConfig{
		Name:           "mvc-resilience-pipeline",
		Order:          resilience.OrderStandard,
		Retryer:        retryer,
		CircuitBreaker: breaker,
		RateLimiter:    limiter,
		Bulkhead:       bulkhead,
	})
	if err != nil {
		return err
	}
	app.Resilience = pipe
	app.ResilienceBulkhead = bulkhead

	httpCfg := resilience.DefaultHTTPConfig(pipe)
	httpClient, rt, err := resilience.NewHTTPClient(httpCfg)
	if err != nil {
		return err
	}
	app.ResilienceHTTPClient = httpClient
	app.ResilienceRoundTripper = rt

	var krlCfg resilience.KeyedRateLimiterConfig
	if custom != nil && custom.KeyedRateConfig != nil {
		krlCfg = *custom.KeyedRateConfig
	} else {
		krlCfg = resilience.KeyedRateLimiterConfig{
			MaxKeys:        1024,
			IdleTTL:        5 * time.Minute,
			OverflowPolicy: resilience.OverflowSharedPolicy,
			Template:       rlCfg,
		}
	}
	krl, err := resilience.NewKeyedRateLimiter(krlCfg)
	if err != nil {
		return err
	}
	app.ResilienceKeyedRateLimiter = krl

	var kcbCfg resilience.KeyedCircuitBreakersConfig
	if custom != nil && custom.KeyedBreakerConfig != nil {
		kcbCfg = *custom.KeyedBreakerConfig
	} else {
		kcbCfg = resilience.KeyedCircuitBreakersConfig{
			MaxKeys:        512,
			IdleTTL:        10 * time.Minute,
			OverflowPolicy: resilience.OverflowSharedPolicy,
			Template:       cbCfg,
		}
	}
	kcb, err := resilience.NewKeyedCircuitBreakers(kcbCfg)
	if err != nil {
		return err
	}
	app.ResilienceKeyedBreakers = kcb

	var kbhCfg resilience.KeyedBulkheadsConfig
	if custom != nil && custom.KeyedBulkheadCfg != nil {
		kbhCfg = *custom.KeyedBulkheadCfg
	} else {
		kbhCfg = resilience.KeyedBulkheadsConfig{
			MaxKeys:        512,
			IdleTTL:        10 * time.Minute,
			OverflowPolicy: resilience.OverflowSharedPolicy,
			Template:       bhCfg,
		}
	}
	kbh, err := resilience.NewKeyedBulkheads(kbhCfg)
	if err != nil {
		return err
	}
	app.ResilienceKeyedBulkheads = kbh

	return nil
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func mergeResilienceHooks(user, mvcHooks resilience.Hooks) resilience.Hooks {
	return resilience.Hooks{
		OnAttemptStart: user.OnAttemptStart,
		OnAttemptComplete: func(ev resilience.AttemptCompleteEvent) {
			if user.OnAttemptComplete != nil {
				user.OnAttemptComplete(ev)
			}
			if mvcHooks.OnAttemptComplete != nil {
				mvcHooks.OnAttemptComplete(ev)
			}
		},
		OnRetryDelay: func(ev resilience.RetryDelayEvent) {
			if user.OnRetryDelay != nil {
				user.OnRetryDelay(ev)
			}
			if mvcHooks.OnRetryDelay != nil {
				mvcHooks.OnRetryDelay(ev)
			}
		},
		OnExhausted: func(ev resilience.ExhaustedEvent) {
			if user.OnExhausted != nil {
				user.OnExhausted(ev)
			}
			if mvcHooks.OnExhausted != nil {
				mvcHooks.OnExhausted(ev)
			}
		},
		OnUncertainOutcome: func(ev resilience.UncertainOutcomeEvent) {
			if user.OnUncertainOutcome != nil {
				user.OnUncertainOutcome(ev)
			}
			if mvcHooks.OnUncertainOutcome != nil {
				mvcHooks.OnUncertainOutcome(ev)
			}
		},
		OnBreakerStateChange: func(ev resilience.BreakerTransitionEvent) {
			if user.OnBreakerStateChange != nil {
				user.OnBreakerStateChange(ev)
			}
			if mvcHooks.OnBreakerStateChange != nil {
				mvcHooks.OnBreakerStateChange(ev)
			}
		},
		OnAdmissionRejected: func(ev resilience.AdmissionRejectedEvent) {
			if user.OnAdmissionRejected != nil {
				user.OnAdmissionRejected(ev)
			}
			if mvcHooks.OnAdmissionRejected != nil {
				mvcHooks.OnAdmissionRejected(ev)
			}
		},
		OnRateWait:     user.OnRateWait,
		OnRateRejected: user.OnRateRejected,
		OnPanic:        user.OnPanic,
	}
}

// ExecuteResilient executes fn through the MVC application's composed resilience.Pipeline.
func (app *App) ExecuteResilient(ctx context.Context, fn func(attemptCtx context.Context) error, opts ...resilience.CallOption) error {
	if app.Resilience == nil {
		return fn(ctx)
	}
	return app.Resilience.Execute(ctx, fn, opts...)
}

// ExecuteResilientValue executes a typed callback through app.Resilience.
func ExecuteResilientValue[T any](app *App, ctx context.Context, fn func(attemptCtx context.Context) (T, error), opts ...resilience.CallOption) (T, error) {
	if app.Resilience == nil {
		return fn(ctx)
	}
	return resilience.ExecutePipelineValue(app.Resilience, ctx, fn, opts...)
}

// ExecuteResilientOperation invokes a registered MVC business operation inside app.Resilience,
// making it reusable across HTTP controllers, CLI commands, and background jobs.
func (app *App) ExecuteResilientOperation(ctx context.Context, name string, input map[string]any, opts ...resilience.CallOption) (any, error) {
	callOpts := append([]resilience.CallOption{resilience.WithOperationName(name)}, opts...)
	return ExecuteResilientValue(app, ctx, func(attemptCtx context.Context) (any, error) {
		return app.ExecuteOperation(attemptCtx, name, input)
	}, callOpts...)
}

// ResilienceAdmissionMiddleware returns an inbound net/http admission middleware backed by
// app.ResilienceKeyedRateLimiter and app.ResilienceBulkhead (unless overridden in cfg)
// that never automatically reruns or replays inbound HTTP handlers.
func (app *App) ResilienceAdmissionMiddleware(cfg resilience.HTTPAdmissionConfig) func(http.Handler) http.Handler {
	if cfg.RateLimiter == nil && cfg.KeyedRateLimiter == nil {
		cfg.KeyedRateLimiter = app.ResilienceKeyedRateLimiter
	}
	if cfg.Bulkhead == nil && cfg.KeyedBulkheads == nil {
		cfg.Bulkhead = app.ResilienceBulkhead
	}
	return resilience.HTTPAdmissionMiddleware(cfg)
}

// ResilienceSnapshot returns a complete point-in-time inspection report of all MVC resilience policies.
func (app *App) ResilienceSnapshot() ResilienceInspectionReport {
	var rep ResilienceInspectionReport
	if app.Resilience != nil {
		rep.Pipeline = app.Resilience.Snapshot()
	}
	if app.ResilienceRoundTripper != nil {
		rep.HTTPRoundTripper = app.ResilienceRoundTripper.Snapshot()
	}
	if app.ResilienceKeyedRateLimiter != nil {
		rep.KeyedRateLimiter = app.ResilienceKeyedRateLimiter.Snapshot()
	}
	if app.ResilienceKeyedBreakers != nil {
		k, ev, ov := app.ResilienceKeyedBreakers.Stats()
		rep.KeyedBreakers = KeyedRegistryStats{ActiveKeys: k, Evictions: ev, Overflows: ov}
	}
	if app.ResilienceKeyedBulkheads != nil {
		k, ev, ov := app.ResilienceKeyedBulkheads.Stats()
		rep.KeyedBulkheads = KeyedRegistryStats{ActiveKeys: k, Evictions: ev, Overflows: ov}
	}
	return rep
}

// MountResilienceInspector mounts a diagnostic JSON endpoint at GET <basePath>/snapshot.
func (app *App) MountResilienceInspector(basePath string) {
	prefix := "/" + strings.Trim(strings.TrimSpace(basePath), "/")
	if prefix == "/" {
		prefix = "/_resilience"
	}
	app.Router.Handle(http.MethodGet, prefix+"/snapshot", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(app.ResilienceSnapshot())
	})).Name("resilience.snapshot")
	_ = fmt.Sprintf("mounted %s/snapshot", prefix)
}

// NewAdaptiveThrottle constructs a Google SRE Chapter 21 client-side resilience.AdaptiveThrottle
// wired to MVC's admission-rejected metrics and event bus when Hooks are not already supplied.
func (app *App) NewAdaptiveThrottle(cfg resilience.AdaptiveThrottleConfig) (*resilience.AdaptiveThrottle, error) {
	if app != nil && cfg.Hooks.OnAdmissionRejected == nil {
		cfg.Hooks.OnAdmissionRejected = func(ev resilience.AdmissionRejectedEvent) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_resilience_adaptive_throttle_rejects_total").Inc()
			}
			if app.Events != nil {
				_ = app.Events.Publish(context.Background(), event.Event{
					Name:   "resilience.adaptive_throttle.rejected",
					Source: "resilience",
					Payload: map[string]any{
						"policy_name": ev.PolicyName,
						"reason":      errorString(ev.Reason),
					},
				})
			}
		}
	}
	return resilience.NewAdaptiveThrottle(cfg)
}

// NewAIMDBulkhead constructs an RTT-gradient / congestion-aware resilience.AIMDBulkhead
// wired to MVC's admission-rejected metrics when Hooks are not already supplied.
func (app *App) NewAIMDBulkhead(cfg resilience.AIMDBulkheadConfig) (*resilience.AIMDBulkhead, error) {
	if app != nil && cfg.Hooks.OnAdmissionRejected == nil {
		cfg.Hooks.OnAdmissionRejected = func(ev resilience.AdmissionRejectedEvent) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_resilience_aimd_bulkhead_rejects_total").Inc()
			}
		}
	}
	return resilience.NewAIMDBulkhead(cfg)
}

// ExecuteHedged executes fn with replay-safe speculative tail-latency hedging via resilience.ExecuteHedged.
func ExecuteHedged[T any](
	app *App,
	ctx context.Context,
	cfg resilience.HedgedCallConfig,
	fn func(ctx context.Context, leg int) (T, error),
) (T, error) {
	if app != nil && app.Metrics != nil {
		userLaunched := cfg.OnHedgeLaunched
		cfg.OnHedgeLaunched = func(delay time.Duration) {
			app.Metrics.Counter("rawgo_resilience_hedges_launched_total").Inc()
			if userLaunched != nil {
				userLaunched(delay)
			}
		}
	}
	return resilience.ExecuteHedged(ctx, cfg, fn)
}
