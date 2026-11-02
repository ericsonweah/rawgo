package event_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rawgo.local/primitives/event"
)

func TestPriorityOrderingWildcardsUnsubscribeAndErrorPropagation(t *testing.T) {
	bus := event.NewBus(false)
	ctx := context.Background()

	var order []string
	bus.Subscribe("incident.created", func(ctx context.Context, ev event.Event) error {
		order = append(order, "low")
		return nil
	}, event.SubscribeOptions{Priority: 10})

	bus.Subscribe("incident.*", func(ctx context.Context, ev event.Event) error {
		order = append(order, "high-wildcard")
		return nil
	}, event.SubscribeOptions{Priority: 100})

	subOnce := bus.Subscribe("incident.created", func(ctx context.Context, ev event.Event) error {
		order = append(order, "once-medium")
		return nil
	}, event.SubscribeOptions{Priority: 50, Once: true})
	_ = subOnce

	subCancel := bus.Subscribe("incident.created", func(ctx context.Context, ev event.Event) error {
		order = append(order, "cancelled")
		return nil
	}, event.SubscribeOptions{Priority: 75})
	subCancel.Unsubscribe()

	if err := bus.Publish(ctx, event.Event{Name: "incident.created", Payload: "inc-1"}); err != nil {
		t.Fatalf("Publish 1: %v", err)
	}
	if strings.Join(order, ",") != "high-wildcard,once-medium,low" {
		t.Fatalf("order 1 = %v, want [high-wildcard once-medium low]", order)
	}

	// Second publish should not trigger Once listener
	order = nil
	if err := bus.Publish(ctx, event.Event{Name: "incident.created", Payload: "inc-2"}); err != nil {
		t.Fatalf("Publish 2: %v", err)
	}
	if strings.Join(order, ",") != "high-wildcard,low" {
		t.Fatalf("order 2 = %v, want [high-wildcard low]", order)
	}

	// Error and panic recovery propagation
	bus.Subscribe("incident.failed", func(ctx context.Context, ev event.Event) error {
		return errors.New("listener explicit failure")
	})
	bus.Subscribe("incident.failed", func(ctx context.Context, ev event.Event) error {
		panic("listener panic boom")
	})
	err := bus.Publish(ctx, event.Event{Name: "incident.failed"})
	if err == nil || !strings.Contains(err.Error(), "listener explicit failure") || !strings.Contains(err.Error(), "listener panic boom") {
		t.Fatalf("expected combined error + recovered panic, got %v", err)
	}
}

func TestBoundedAsyncDispatchAndLifecycle(t *testing.T) {
	bus := event.NewBus(false)
	ctx := context.Background()

	// Before StartAsyncWorkers, PublishAsync returns ErrAsyncNotStarted
	if err := bus.PublishAsync(ctx, event.Event{Name: "job.done"}); !errors.Is(err, event.ErrAsyncNotStarted) {
		t.Fatalf("expected ErrAsyncNotStarted, got %v", err)
	}

	var processed atomic.Int32
	bus.Subscribe("job.done", func(ctx context.Context, ev event.Event) error {
		processed.Add(1)
		return nil
	})

	bus.StartAsyncWorkers(2, 8)
	for i := 0; i < 5; i++ {
		if err := bus.PublishAsync(ctx, event.Event{Name: "job.done"}); err != nil {
			t.Fatalf("PublishAsync %d: %v", i, err)
		}
	}

	shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := bus.ShutdownAsyncWorkers(shutCtx); err != nil {
		t.Fatalf("ShutdownAsyncWorkers: %v", err)
	}
	if processed.Load() != 5 {
		t.Errorf("processed = %d, want 5", processed.Load())
	}
}

type DeploymentCompletedEvent struct {
	Service string
	Version string
}

func (DeploymentCompletedEvent) EventName() string {
	return "deployment.completed"
}

func TestTypedEventsHierarchicalWildcardsMiddlewareAndFlightRecorder(t *testing.T) {
	bus := event.NewBus(false)
	bus.SetHistoryLimit(4)
	ctx := context.Background()

	// 1. Middleware interceptor enriching Metadata and tracking trace order
	var mwTrace []string
	bus.Use(func(next event.HandlerFunc) event.HandlerFunc {
		return func(ctx context.Context, ev event.Event) error {
			mwTrace = append(mwTrace, "before:"+ev.Name)
			if ev.Metadata == nil {
				ev.Metadata = make(map[string]any)
			}
			ev.Metadata["intercepted"] = true
			err := next(ctx, ev)
			mwTrace = append(mwTrace, "after:"+ev.Name)
			return err
		}
	})

	// 2. Hierarchical wildcards: "store.*.committed", "*.failed", "ops.**"
	var matchedMiddle, matchedSuffix, matchedDeep int
	bus.Subscribe("store.*.committed", func(ctx context.Context, ev event.Event) error {
		matchedMiddle++
		return nil
	})
	bus.Subscribe("*.failed", func(ctx context.Context, ev event.Event) error {
		matchedSuffix++
		return errors.New("handled failure")
	})
	bus.Subscribe("ops.**", func(ctx context.Context, ev event.Event) error {
		matchedDeep++
		return nil
	})

	_ = bus.Publish(ctx, event.Event{Name: "store.tx.committed"})
	_ = bus.Publish(ctx, event.Event{Name: "store.sql.committed"})
	_ = bus.Publish(ctx, event.Event{Name: "ops.region.us_east.scaled"})
	_ = bus.Publish(ctx, event.Event{Name: "queue.job.failed"})

	if matchedMiddle != 2 || matchedSuffix != 1 || matchedDeep != 1 {
		t.Fatalf("wildcard counts: middle=%d (want 2), suffix=%d (want 1), deep=%d (want 1)",
			matchedMiddle, matchedSuffix, matchedDeep)
	}

	// 3. Type-safe generic SubscribeTyped / PublishStruct
	var receivedDeploy DeploymentCompletedEvent
	var interceptedFlag bool
	event.SubscribeTyped[DeploymentCompletedEvent](bus, "deployment.completed", func(ctx context.Context, payload DeploymentCompletedEvent, ev event.Event) error {
		receivedDeploy = payload
		interceptedFlag, _ = ev.Metadata["intercepted"].(bool)
		return nil
	})

	if err := event.PublishStruct(ctx, bus, DeploymentCompletedEvent{Service: "api-gateway", Version: "v2.4.0"}); err != nil {
		t.Fatalf("PublishStruct: %v", err)
	}
	if receivedDeploy.Service != "api-gateway" || receivedDeploy.Version != "v2.4.0" || !interceptedFlag {
		t.Fatalf("unexpected typed event result: %+v (intercepted=%v)", receivedDeploy, interceptedFlag)
	}

	// 4. Flight Recorder ring buffer (limit=4, 5 events published) + DeadLetters + Stats
	recent := bus.Recent(10)
	if len(recent) != 4 {
		t.Fatalf("expected flight recorder ring buffer capped at 4, got %d", len(recent))
	}
	if recent[0].Event.Name != "deployment.completed" {
		t.Errorf("newest event = %q, want deployment.completed", recent[0].Event.Name)
	}
	storeEvents := bus.RecentByPattern("store.*", 10)
	if len(storeEvents) != 1 || storeEvents[0].Event.Name != "store.sql.committed" {
		t.Errorf("expected 1 retained store.* event in 4-entry window, got %+v", storeEvents)
	}
	dead := bus.DeadLetters()
	if len(dead) != 1 || dead[0].Event.Name != "queue.job.failed" {
		t.Fatalf("expected 1 dead letter for queue.job.failed, got %+v", dead)
	}
	stats := bus.Stats()
	if stats.PublishedTotal != 5 || stats.ErrorsTotal != 1 || stats.DeadLetterCount != 1 {
		t.Fatalf("unexpected BusStats: %+v", stats)
	}
}

