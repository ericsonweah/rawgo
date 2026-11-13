package event_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
)

func ExampleBus_Publish() {
	bus := event.NewBus(false)
	ctx := context.Background()

	subAudit := bus.Subscribe("user.*", func(ctx context.Context, ev event.Event) error {
		fmt.Printf("[audit] %s payload=%v\n", ev.Name, ev.Payload)
		return nil
	}, event.SubscribeOptions{Name: "audit-logger", Priority: 100})
	defer subAudit.Unsubscribe()

	subWelcome := bus.Subscribe("user.registered", func(ctx context.Context, ev event.Event) error {
		fmt.Printf("[welcome-once] %v\n", ev.Payload)
		return nil
	}, event.SubscribeOptions{Name: "welcome-mailer", Priority: 50, Once: true})
	defer subWelcome.Unsubscribe()

	_ = bus.Publish(ctx, event.Event{Name: "user.registered", Payload: "alice@example.com"})
	_ = bus.Publish(ctx, event.Event{Name: "user.registered", Payload: "bob@example.com"})

	// Output:
	// [audit] user.registered payload=alice@example.com
	// [welcome-once] alice@example.com
	// [audit] user.registered payload=bob@example.com
}

func ExampleBus_orderedSynchronousErrors() {
	bus := event.NewBus(false)
	ctx := context.Background()

	bus.Subscribe("invoice.issued", func(ctx context.Context, ev event.Event) error {
		return errors.New("ledger write failed")
	}, event.SubscribeOptions{Name: "ledger-writer", Priority: 20})

	bus.Subscribe("invoice.issued", func(ctx context.Context, ev event.Event) error {
		panic("webhook formatter panic")
	}, event.SubscribeOptions{Name: "webhook-notifier", Priority: 10})

	rep, err := bus.PublishWithReport(ctx, event.Event{Name: "invoice.issued", Payload: "inv_1001"})
	fmt.Printf("outcome=%s matched=%d failed=%d panicked=%d\n",
		rep.Outcome, rep.MatchedSubscribers, rep.FailedDeliveries, rep.PanickedDeliveries)
	for _, he := range event.HandlerErrors(err) {
		fmt.Printf("subscriber=%s panicked=%v cause=%v\n", he.SubscriberName, he.Panicked, he.Unwrap())
	}

	// Output:
	// outcome=failed matched=2 failed=2 panicked=1
	// subscriber=ledger-writer panicked=false cause=ledger write failed
	// subscriber=webhook-notifier panicked=true cause=event: listener panic: webhook formatter panic
}

func ExampleBus_boundedAsyncSlowSubscriber() {
	bus := event.NewBus(false)
	ctx := context.Background()

	_ = bus.StartAsync(event.AsyncConfig{
		Workers:         2,
		QueueCapacity:   8,
		AdmissionPolicy: event.AdmissionReject,
	})
	defer func() { _ = bus.ShutdownAsyncWorkers(ctx) }()

	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})

	bus.Subscribe("order.placed", func(ctx context.Context, ev event.Event) error {
		close(slowStarted)
		<-releaseSlow
		return nil
	}, event.SubscribeOptions{Name: "slow-warehouse", Priority: 20, MaxPending: 1})

	bus.Subscribe("order.placed", func(ctx context.Context, ev event.Event) error {
		return nil
	}, event.SubscribeOptions{Name: "fast-metrics", Priority: 10, MaxPending: 8})

	// First event is accepted for both subscribers
	_, rep1, _ := bus.PublishAsyncWithReport(ctx, event.Event{Name: "order.placed", Payload: "ord_1"})
	<-slowStarted

	// Second event hits slow-warehouse MaxPending=1, resulting in partial admission (fast-metrics still accepts)
	_, rep2, err2 := bus.PublishAsyncWithReport(ctx, event.Event{Name: "order.placed", Payload: "ord_2"})
	close(releaseSlow)
	_ = bus.ShutdownAsyncWorkers(ctx)

	fmt.Printf("pub1: outcome=%s accepted=%d\n", rep1.Outcome, rep1.AcceptedDeliveries)
	fmt.Printf("pub2: outcome=%s accepted=%d rejected=%d queue_full=%v\n",
		rep2.Outcome, rep2.AcceptedDeliveries, rep2.RejectedDeliveries, errors.Is(err2, event.ErrAsyncQueueFull))

	// Output:
	// pub1: outcome=accepted accepted=2
	// pub2: outcome=partial accepted=1 rejected=1 queue_full=true
}

func ExampleBus_gracefulShutdownAndStuckHandler() {
	bus := event.NewBus(false)
	ctx := context.Background()
	_ = bus.StartAsync(event.AsyncConfig{Workers: 1, QueueCapacity: 4})

	started := make(chan struct{})
	release := make(chan struct{})

	bus.Subscribe("report.export", func(ctx context.Context, ev event.Event) error {
		if ev.Payload == "stuck" {
			close(started)
			<-release
		}
		return nil
	}, event.SubscribeOptions{Name: "exporter"})

	_ = bus.PublishAsync(ctx, event.Event{Name: "report.export", Payload: "stuck"})
	<-started
	_ = bus.PublishAsync(ctx, event.Event{Name: "report.export", Payload: "queued-1"})
	_ = bus.PublishAsync(ctx, event.Event{Name: "report.export", Payload: "queued-2"})

	shutCtx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	rep, err := bus.Shutdown(shutCtx)
	fmt.Printf("timed_out=%v active_workers=%d abandoned_queued=%d deadline_exceeded=%v\n",
		rep.TimedOut, rep.ActiveWorkersRemaining, rep.AbandonedQueuedDeliveries, errors.Is(err, context.DeadlineExceeded))

	close(release)
	_ = bus.Close(ctx)

	// Output:
	// timed_out=true active_workers=1 abandoned_queued=2 deadline_exceeded=true
}
