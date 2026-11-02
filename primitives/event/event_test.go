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
