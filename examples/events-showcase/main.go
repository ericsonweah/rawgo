package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
)

// OrderPlaced is a strongly typed domain event payload.
type OrderPlaced struct {
	OrderID     string `json:"order_id"`
	CustomerID  string `json:"customer_id"`
	AmountCents int64  `json:"amount_cents"`
}

// ShowcaseSummary captures the verified results of all four standalone rawgo-events scenarios.
type ShowcaseSummary struct {
	// Scenario 1: Multi-subscriber pub/sub, wildcards, typed topics, Once, and subscription cleanup
	MultiSubscriberOrder []string `json:"multi_subscriber_order"`
	PostCleanupOrder     []string `json:"post_cleanup_order"`

	// Scenario 2: Ordered synchronous handling and visible handler errors / panics
	SyncFailureOrder      []string `json:"sync_failure_order"`
	SyncFailedSubscribers []string `json:"sync_failed_subscribers"`
	SyncPanickedCount     int      `json:"sync_panicked_count"`

	// Scenario 3: Bounded async under slow subscriber, overload, partial admission, and cancellation
	FastSubscriberCompleted int                  `json:"fast_subscriber_completed"`
	SlowSubscriberCompleted int                  `json:"slow_subscriber_completed"`
	PartialAdmissionOutcome event.PublishOutcome `json:"partial_admission_outcome"`
	QueuedCanceledCount     int                  `json:"queued_canceled_count"`
	CoalescedCount          uint64               `json:"coalesced_count"`
	EvictedCount            uint64               `json:"evicted_count"`

	// Scenario 4: Graceful shutdown and diagnostic reporting of unfinished stuck work
	StuckShutdownTimedOut       bool           `json:"stuck_shutdown_timed_out"`
	StuckActiveWorkersRemaining int            `json:"stuck_active_workers_remaining"`
	StuckAbandonedQueued        int            `json:"stuck_abandoned_queued"`
	StuckOccupiedSubscriptions  []uint64       `json:"stuck_occupied_subscriptions"`
	FinalStats                  event.BusStats `json:"final_stats"`
}

// RunShowcase executes all four standalone rawgo-events workflows and returns a structured ShowcaseSummary.
func RunShowcase(ctx context.Context) (*ShowcaseSummary, error) {
	summary := &ShowcaseSummary{}
	orderTopic := event.NewTopic[OrderPlaced]("commerce.order.placed")

	// =========================================================================
	// Scenario 1: Plain Go multi-subscriber pub/sub, wildcards, Once & cleanup
	// =========================================================================
	bus1 := event.NewDispatcher(event.DefaultConfig())

	var activeRun []string
	subWildcard := bus1.Subscribe("commerce.**", func(ctx context.Context, ev event.Event) error {
		activeRun = append(activeRun, "audit:"+ev.Name)
		return nil
	}, event.SubscribeOptions{Name: "commerce-audit", Priority: 100})

	subOncePromo := orderTopic.Subscribe(bus1, func(ctx context.Context, ord OrderPlaced, ev event.Event) error {
		activeRun = append(activeRun, "first-order-promo:"+ord.OrderID)
		return nil
	}, event.SubscribeOptions{Name: "first-order-promo", Priority: 50, Once: true})

	subInventory := orderTopic.Subscribe(bus1, func(ctx context.Context, ord OrderPlaced, ev event.Event) error {
		activeRun = append(activeRun, "inventory:"+ord.OrderID)
		return nil
	}, event.SubscribeOptions{Name: "inventory-reserve", Priority: 10})

	if err := orderTopic.Publish(ctx, bus1, OrderPlaced{
		OrderID:     "ord_101",
		CustomerID:  "cust_1",
		AmountCents: 4900,
	}); err != nil {
		return nil, fmt.Errorf("scenario 1 publish 1: %w", err)
	}
	summary.MultiSubscriberOrder = append([]string(nil), activeRun...)
	activeRun = nil

	// Clean up the inventory subscription explicitly and wait for quiescence;
	// subOncePromo was already atomically claimed and removed on the first publish.
	if err := subInventory.UnsubscribeWait(ctx); err != nil {
		return nil, fmt.Errorf("scenario 1 UnsubscribeWait: %w", err)
	}
	_ = subOncePromo

	subWildcard2 := bus1.Subscribe("commerce.order.*", func(ctx context.Context, ev event.Event) error {
		activeRun = append(activeRun, "order-observer:"+ev.Name)
		return nil
	}, event.SubscribeOptions{Name: "order-observer", Priority: 20})

	if err := orderTopic.Publish(ctx, bus1, OrderPlaced{
		OrderID:     "ord_102",
		CustomerID:  "cust_2",
		AmountCents: 8200,
	}); err != nil {
		return nil, fmt.Errorf("scenario 1 publish 2: %w", err)
	}
	summary.PostCleanupOrder = append([]string(nil), activeRun...)
	subWildcard.Unsubscribe()
	subWildcard2.Unsubscribe()
	_ = bus1.Close(ctx)

	// =========================================================================
	// Scenario 2: Ordered synchronous handling and visible handler errors
	// =========================================================================
	bus2 := event.NewBus(false) // continue on error to collect all handler failures

	bus2.Subscribe("payment.settled", func(ctx context.Context, ev event.Event) error {
		summary.SyncFailureOrder = append(summary.SyncFailureOrder, "step1-ledger")
		return nil
	}, event.SubscribeOptions{Name: "step1-ledger", Priority: 100})

	bus2.Subscribe("payment.settled", func(ctx context.Context, ev event.Event) error {
		summary.SyncFailureOrder = append(summary.SyncFailureOrder, "step2-tax-service")
		return errors.New("tax rate lookup failed")
	}, event.SubscribeOptions{Name: "step2-tax-service", Priority: 50})

	bus2.Subscribe("payment.settled", func(ctx context.Context, ev event.Event) error {
		summary.SyncFailureOrder = append(summary.SyncFailureOrder, "step3- analytics")
		panic("nil analytics batch buffer")
	}, event.SubscribeOptions{Name: "step3-analytics", Priority: 25})

	bus2.Subscribe("payment.settled", func(ctx context.Context, ev event.Event) error {
		summary.SyncFailureOrder = append(summary.SyncFailureOrder, "step4-receipt")
		return nil
	}, event.SubscribeOptions{Name: "step4-receipt", Priority: 10})

	rep2, err2 := bus2.PublishWithReport(ctx, event.Event{Name: "payment.settled", Payload: "pay_900"})
	if err2 == nil {
		return nil, errors.New("scenario 2 expected aggregated handler error")
	}
	summary.SyncPanickedCount = rep2.PanickedDeliveries
	for _, he := range event.HandlerErrors(err2) {
		summary.SyncFailedSubscribers = append(summary.SyncFailedSubscribers, he.SubscriberName)
	}
	_ = bus2.Close(ctx)

	// =========================================================================
	// Scenario 3: Bounded async under slow subscriber, overload & cancellation
	// =========================================================================
	bus3 := event.NewDispatcher(event.DefaultConfig())
	if err := bus3.StartAsync(event.AsyncConfig{
		Workers:         2,
		QueueCapacity:   4,
		MaxQueuedBytes:  64 * 1024,
		AdmissionPolicy: event.AdmissionReject,
	}); err != nil {
		return nil, fmt.Errorf("scenario 3 StartAsync: %w", err)
	}

	slowEntered := make(chan struct{})
	slowRelease := make(chan struct{})
	var slowDone atomic.Int32
	var fastDone atomic.Int32
	var fastAllDone sync.WaitGroup
	fastAllDone.Add(3)

	bus3.Subscribe("sensor.reading", func(ctx context.Context, ev event.Event) error {
		if slowDone.Add(1) == 1 {
			close(slowEntered)
			<-slowRelease
		}
		return nil
	}, event.SubscribeOptions{Name: "slow-archiver", Priority: 50, MaxPending: 1, Serial: true})

	bus3.Subscribe("sensor.reading", func(ctx context.Context, ev event.Event) error {
		if fastDone.Add(1) <= 3 {
			fastAllDone.Done()
		}
		return nil
	}, event.SubscribeOptions{Name: "fast-alerter", Priority: 10, MaxPending: 8})

	// 1st async event: accepted by both slow-archiver and fast-alerter
	if _, _, err := bus3.PublishAsyncWithReport(ctx, event.Event{Name: "sensor.reading", Payload: 1}); err != nil {
		return nil, fmt.Errorf("scenario 3 pub 1: %w", err)
	}
	<-slowEntered

	// 2nd & 3rd async events: slow-archiver is at MaxPending=1, so PartialAdmission
	// rejects slow-archiver while fast-alerter accepts and completes immediately on Worker 2!
	_, repPartial, errPartial := bus3.PublishAsyncWithReport(ctx, event.Event{Name: "sensor.reading", Payload: 2})
	if !errors.Is(errPartial, event.ErrAsyncQueueFull) {
		return nil, fmt.Errorf("scenario 3 expected ErrAsyncQueueFull on partial overload, got %v", errPartial)
	}
	summary.PartialAdmissionOutcome = repPartial.Outcome

	_, _, _ = bus3.PublishAsyncWithReport(ctx, event.Event{Name: "sensor.reading", Payload: 3})

	// Wait for fast-alerter to complete all 3 readings while slow-archiver is still blocked
	fastAllDone.Wait()

	// Also demonstrate queued cancellation, coalescing, and drop-oldest on a saturated queue
	holdWorker2 := make(chan struct{})
	releaseWorker2 := make(chan struct{})
	bus3.Subscribe("batch.sync", func(ctx context.Context, ev event.Event) error {
		if ev.Payload == "hold" {
			close(holdWorker2)
			<-releaseWorker2
		}
		return nil
	}, event.SubscribeOptions{Name: "batch-worker"})

	_ = bus3.PublishAsync(ctx, event.Event{Name: "batch.sync", Payload: "hold"})
	<-holdWorker2

	// Both workers are now busy (Worker 1 on slow-archiver, Worker 2 on batch-worker).
	// 1) Enqueue oldest item that will later be evicted by AdmissionDropOldest:
	_ = bus3.PublishAsync(ctx, event.Event{Name: "batch.sync", Payload: "oldest-to-evict"})

	// 2) Enqueue an item with a cancelable context and cancel it while queued:
	cancelQueuedCtx, cancelQueued := context.WithCancel(ctx)
	defer cancelQueued()
	canceledReceipt, _, err := bus3.PublishAsyncWithReport(cancelQueuedCtx, event.Event{Name: "batch.sync", Payload: "will-cancel"})
	if err != nil {
		return nil, fmt.Errorf("scenario 3 enqueue cancelable: %w", err)
	}
	cancelQueued()

	// 3) Enqueue and coalesce in-place using AdmissionCoalesce:
	coalescePol := event.AdmissionCoalesce
	_, _, _ = bus3.PublishAsyncWithReport(ctx, event.Event{Name: "batch.sync", Payload: "v1", CoalesceKey: "state"}, event.PublishOptions{
		AdmissionPolicy: &coalescePol,
	})
	_, _, _ = bus3.PublishAsyncWithReport(ctx, event.Event{Name: "batch.sync", Payload: "v2", CoalesceKey: "state"}, event.PublishOptions{
		AdmissionPolicy: &coalescePol,
	})

	// 4) Fill remaining queue slot (4/4) and trigger AdmissionDropOldest (evicts "oldest-to-evict"):
	_ = bus3.PublishAsync(ctx, event.Event{Name: "batch.sync", Payload: "fill-slot-4"})
	dropOldestPol := event.AdmissionDropOldest
	_, _, _ = bus3.PublishAsyncWithReport(ctx, event.Event{Name: "batch.sync", Payload: "newest"}, event.PublishOptions{
		AdmissionPolicy: &dropOldestPol,
	})

	close(releaseWorker2)
	close(slowRelease)

	canceledRep, _ := canceledReceipt.Wait(ctx)
	summary.QueuedCanceledCount = canceledRep.CanceledDeliveries
	if err := bus3.ShutdownAsyncWorkers(ctx); err != nil {
		return nil, fmt.Errorf("scenario 3 ShutdownAsyncWorkers: %w", err)
	}
	stats3 := bus3.Stats()
	summary.FastSubscriberCompleted = int(fastDone.Load())
	summary.SlowSubscriberCompleted = int(slowDone.Load())
	summary.CoalescedCount = stats3.DeliveriesCoalescedTotal
	summary.EvictedCount = stats3.DeliveriesEvictedTotal
	_ = bus3.Close(ctx)

	// =========================================================================
	// Scenario 4: Graceful shutdown and unfinished work diagnostics
	// =========================================================================
	bus4 := event.NewDispatcher(event.DefaultConfig())
	if err := bus4.StartAsync(event.AsyncConfig{Workers: 1, QueueCapacity: 8}); err != nil {
		return nil, fmt.Errorf("scenario 4 StartAsync: %w", err)
	}

	stuckStarted := make(chan struct{})
	stuckRelease := make(chan struct{})
	stuckSub := bus4.Subscribe("archive.export", func(ctx context.Context, ev event.Event) error {
		if ev.Payload == "stuck-job" {
			close(stuckStarted)
			// Simulate a non-cooperative handler that ignores ctx.Done() until stuckRelease closes
			<-stuckRelease
		}
		return nil
	}, event.SubscribeOptions{Name: "non-cooperative-exporter"})

	_ = bus4.PublishAsync(ctx, event.Event{Name: "archive.export", Payload: "stuck-job"})
	<-stuckStarted
	_ = bus4.PublishAsync(ctx, event.Event{Name: "archive.export", Payload: "pending-1"})
	_ = bus4.PublishAsync(ctx, event.Event{Name: "archive.export", Payload: "pending-2"})

	shutCtx, cancelShut := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancelShut()
	shutReport, shutErr := bus4.Shutdown(shutCtx)
	if !errors.Is(shutErr, context.DeadlineExceeded) {
		return nil, fmt.Errorf("scenario 4 expected DeadlineExceeded, got %v", shutErr)
	}
	summary.StuckShutdownTimedOut = shutReport.TimedOut
	summary.StuckActiveWorkersRemaining = shutReport.ActiveWorkersRemaining
	summary.StuckAbandonedQueued = shutReport.AbandonedQueuedDeliveries
	summary.StuckOccupiedSubscriptions = shutReport.OccupiedSubscriptions
	_ = stuckSub

	// Release stuck handler and close cleanly
	close(stuckRelease)
	if err := bus4.Close(ctx); err != nil {
		return nil, fmt.Errorf("scenario 4 final Close: %w", err)
	}
	summary.FinalStats = bus4.Stats()

	return summary, nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	summary, err := RunShowcase(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "events-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
