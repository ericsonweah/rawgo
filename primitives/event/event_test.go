package event_test

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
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

func TestConcurrentOneShotAtomicClaimAndFailureSemantics(t *testing.T) {
	bus := event.NewBus(false)
	bus.StartAsyncWorkers(4, 64)
	defer func() { _ = bus.ShutdownAsyncWorkers(context.Background()) }()

	var syncCount atomic.Int32
	var asyncCount atomic.Int32

	subSync := bus.Subscribe("order.paid.sync", func(ctx context.Context, ev event.Event) error {
		syncCount.Add(1)
		return errors.New("handler error after claim")
	}, event.SubscribeOptions{Once: true})

	subAsync := bus.Subscribe("order.paid.async", func(ctx context.Context, ev event.Event) error {
		asyncCount.Add(1)
		return nil
	}, event.SubscribeOptions{Once: true})

	// Pre-canceled context before admission must NOT consume the one-shot claim
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := bus.Publish(canceledCtx, event.Event{Name: "order.paid.sync"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if !subSync.IsActive() {
		t.Fatalf("expected subSync to remain active when publication is rejected before admission")
	}

	// Race 64 concurrent publishers against both sync and async Once subscriptions
	const racers = 64
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(racers)
	for i := 0; i < racers; i++ {
		go func(idx int) {
			defer wg.Done()
			<-startGate
			_ = bus.Publish(context.Background(), event.Event{Name: "order.paid.sync", Payload: idx})
			_ = bus.PublishAsync(context.Background(), event.Event{Name: "order.paid.async", Payload: idx})
		}(i)
	}
	close(startGate)
	wg.Wait()

	if err := bus.ShutdownAsyncWorkers(context.Background()); err != nil {
		t.Fatalf("ShutdownAsyncWorkers: %v", err)
	}
	if syncCount.Load() != 1 {
		t.Fatalf("sync Once listener invoked %d times under 64 concurrent publishers, want 1", syncCount.Load())
	}
	if asyncCount.Load() != 1 {
		t.Fatalf("async Once listener invoked %d times under 64 concurrent publishers, want 1", asyncCount.Load())
	}
	if subSync.IsActive() || subAsync.IsActive() {
		t.Fatalf("expected Once subscriptions to be inactive after claim")
	}
}

func TestUnsubscribeIdempotencyQueuedSkipAndQuiescence(t *testing.T) {
	bus := event.NewBus(false)
	ctx := context.Background()

	// 1. Wait / UnsubscribeWait quiescence and self-reentrancy protection
	entered := make(chan struct{})
	release := make(chan struct{})
	var selfWaitErr error

	var sub event.Subscription
	sub = bus.Subscribe("task.long", func(c context.Context, ev event.Event) error {
		// Calling UnsubscribeWait from inside the callback itself must return ErrReentrantWait
		selfWaitErr = sub.UnsubscribeWait(c)
		close(entered)
		<-release
		return nil
	})

	publishDone := make(chan error, 1)
	go func() {
		publishDone <- bus.Publish(ctx, event.Event{Name: "task.long"})
	}()

	<-entered
	if !errors.Is(selfWaitErr, event.ErrReentrantWait) {
		t.Fatalf("expected ErrReentrantWait on self-reentrant UnsubscribeWait, got %v", selfWaitErr)
	}

	// External Wait with tight timeout times out while handler is still blocked
	shortCtx, shortCancel := context.WithTimeout(ctx, 15*time.Millisecond)
	defer shortCancel()
	if err := sub.Wait(shortCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded while handler still in-flight, got %v", err)
	}

	// Release handler and verify Wait succeeds immediately
	close(release)
	if err := sub.UnsubscribeWait(ctx); err != nil {
		t.Fatalf("UnsubscribeWait after release: %v", err)
	}
	// Idempotent repeated Unsubscribe
	sub.Unsubscribe()
	sub.Unsubscribe()
	if err := <-publishDone; err != nil {
		t.Fatalf("Publish failed: %v", err)
	}

	// 2. Queued async delivery skipped if Unsubscribe happens before worker dequeues it
	bus.StartAsyncWorkers(1, 16)
	defer func() { _ = bus.ShutdownAsyncWorkers(ctx) }()

	blockerEntered := make(chan struct{})
	blockerRelease := make(chan struct{})
	bus.Subscribe("worker.hold", func(c context.Context, ev event.Event) error {
		close(blockerEntered)
		<-blockerRelease
		return nil
	})
	var queuedInvoked atomic.Int32
	subQueued := bus.Subscribe("queued.item", func(c context.Context, ev event.Event) error {
		queuedInvoked.Add(1)
		return nil
	})

	if err := bus.PublishAsync(ctx, event.Event{Name: "worker.hold"}); err != nil {
		t.Fatalf("PublishAsync blocker: %v", err)
	}
	<-blockerEntered

	receipt, _, err := bus.PublishAsyncWithReport(ctx, event.Event{Name: "queued.item"})
	if err != nil {
		t.Fatalf("PublishAsyncWithReport queued.item: %v", err)
	}
	// Unsubscribe while item is still sitting in the queue
	subQueued.Unsubscribe()
	close(blockerRelease)

	rep, err := receipt.Wait(ctx)
	if err != nil {
		t.Fatalf("receipt.Wait: %v", err)
	}
	if queuedInvoked.Load() != 0 || rep.SkippedUnsubscribed != 1 {
		t.Fatalf("expected queued unsubscribed callback to be skipped (invoked=%d, skipped=%d)",
			queuedInvoked.Load(), rep.SkippedUnsubscribed)
	}
}

func TestReentrancyNestedOperationsAndDepthGuard(t *testing.T) {
	cfg := event.DefaultConfig()
	cfg.MaxPublishDepth = 6
	bus := event.NewDispatcher(cfg)
	ctx := context.Background()

	// 1. Nested Subscribe, self-Unsubscribe, and nested Publish
	var nestedReached bool
	var parentSub event.Subscription
	parentSub = bus.Subscribe("stage.1", func(c context.Context, ev event.Event) error {
		parentSub.Unsubscribe()
		bus.Subscribe("stage.2", func(c2 context.Context, ev2 event.Event) error {
			nestedReached = true
			return nil
		}, event.SubscribeOptions{Once: true})
		return bus.Publish(c, event.Event{Name: "stage.2"})
	})
	if err := bus.Publish(ctx, event.Event{Name: "stage.1"}); err != nil {
		t.Fatalf("stage.1 publish failed: %v", err)
	}
	if !nestedReached || parentSub.IsActive() {
		t.Fatalf("expected nestedReached=true and parentSub unsubscribed")
	}

	// 2. Recursive cycle protection (ping <-> pong) bounded by MaxPublishDepth
	bus.Subscribe("cycle.ping", func(c context.Context, ev event.Event) error {
		return bus.Publish(c, event.Event{Name: "cycle.pong"})
	})
	bus.Subscribe("cycle.pong", func(c context.Context, ev event.Event) error {
		return bus.Publish(c, event.Event{Name: "cycle.ping"})
	})
	err := bus.Publish(ctx, event.Event{Name: "cycle.ping"})
	if !errors.Is(err, event.ErrMaxPublishDepthExceeded) {
		t.Fatalf("expected ErrMaxPublishDepthExceeded on recursive cycle, got %v", err)
	}

	// 3. Reentrant Shutdown from inside an async worker returns ErrReentrantLifecycle instead of deadlocking
	if err := bus.StartAsync(event.AsyncConfig{Workers: 1, QueueCapacity: 1}); err != nil {
		t.Fatalf("StartAsync: %v", err)
	}
	reentrantErrCh := make(chan error, 1)
	bus.Subscribe("worker.reentrant.shutdown", func(c context.Context, ev event.Event) error {
		_, sErr := bus.Shutdown(c)
		reentrantErrCh <- sErr
		return nil
	})
	if err := bus.PublishAsync(ctx, event.Event{Name: "worker.reentrant.shutdown"}); err != nil {
		t.Fatalf("PublishAsync: %v", err)
	}
	if rErr := <-reentrantErrCh; !errors.Is(rErr, event.ErrReentrantLifecycle) {
		t.Fatalf("expected ErrReentrantLifecycle when calling Shutdown inside worker, got %v", rErr)
	}
	_ = bus.ShutdownAsyncWorkers(ctx)
}

func TestHandlerConcurrencySerializationAndBoundedConcurrency(t *testing.T) {
	bus := event.NewBus(false)
	ctx := context.Background()

	var activeSerial atomic.Int32
	var maxSerial atomic.Int32
	var serialRuns atomic.Int32

	var activeBounded atomic.Int32
	var maxBounded atomic.Int32

	readyGate := make(chan struct{})
	bus.Subscribe("work.concurrent", func(c context.Context, ev event.Event) error {
		cur := activeSerial.Add(1)
		for {
			prev := maxSerial.Load()
			if cur <= prev || maxSerial.CompareAndSwap(prev, cur) {
				break
			}
		}
		runtime.Gosched()
		serialRuns.Add(1)
		activeSerial.Add(-1)
		return nil
	}, event.SubscribeOptions{Serial: true})

	bus.Subscribe("work.concurrent", func(c context.Context, ev event.Event) error {
		cur := activeBounded.Add(1)
		for {
			prev := maxBounded.Load()
			if cur <= prev || maxBounded.CompareAndSwap(prev, cur) {
				break
			}
		}
		runtime.Gosched()
		activeBounded.Add(-1)
		return nil
	}, event.SubscribeOptions{MaxConcurrent: 3})

	const publishers = 24
	var wg sync.WaitGroup
	wg.Add(publishers)
	for i := 0; i < publishers; i++ {
		go func() {
			defer wg.Done()
			<-readyGate
			_ = bus.Publish(ctx, event.Event{Name: "work.concurrent"})
		}()
	}
	close(readyGate)
	wg.Wait()

	if maxSerial.Load() != 1 || serialRuns.Load() != publishers {
		t.Fatalf("expected Serial listener max concurrency 1 (got %d) and %d runs (got %d)",
			maxSerial.Load(), publishers, serialRuns.Load())
	}
	if maxBounded.Load() > 3 || maxBounded.Load() < 1 {
		t.Fatalf("expected MaxConcurrent:3 listener max concurrency in [1..3], got %d", maxBounded.Load())
	}
}

func TestAdmissionPoliciesBackpressureAndByteBudget(t *testing.T) {
	cfg := event.DefaultConfig()
	cfg.MaxSubscriptions = 3
	bus := event.NewDispatcher(cfg)
	ctx := context.Background()

	// 1. MaxSubscriptions enforcement
	s1, err := bus.SubscribeWithError("t.1", func(context.Context, event.Event) error { return nil })
	if err != nil {
		t.Fatalf("s1: %v", err)
	}
	s2, err := bus.SubscribeWithError("t.2", func(context.Context, event.Event) error { return nil })
	if err != nil {
		t.Fatalf("s2: %v", err)
	}
	s3, err := bus.SubscribeWithError("t.3", func(context.Context, event.Event) error { return nil })
	if err != nil {
		t.Fatalf("s3: %v", err)
	}
	if _, err := bus.SubscribeWithError("t.4", func(context.Context, event.Event) error { return nil }); !errors.Is(err, event.ErrSubscriptionLimitReached) {
		t.Fatalf("expected ErrSubscriptionLimitReached, got %v", err)
	}
	s1.Unsubscribe()
	s2.Unsubscribe()
	s3.Unsubscribe()

	// 2. AdmissionReject, MaxQueuedBytes, AdmissionWait, AdmissionDropNewest, AdmissionDropOldest, AdmissionCoalesce
	if err := bus.StartAsync(event.AsyncConfig{
		Workers:         1,
		QueueCapacity:   2,
		MaxQueuedBytes:  1024,
		AdmissionPolicy: event.AdmissionReject,
	}); err != nil {
		t.Fatalf("StartAsync: %v", err)
	}
	defer func() { _ = bus.ShutdownAsyncWorkers(ctx) }()

	holdWorker := make(chan struct{})
	releaseWorker := make(chan struct{})
	var receivedPayloads []string
	var recMu sync.Mutex

	bus.Subscribe(" overload.topic ", func(c context.Context, ev event.Event) error {
		if ev.Payload == "block" {
			close(holdWorker)
			<-releaseWorker
			return nil
		}
		recMu.Lock()
		if s, ok := ev.Payload.(string); ok {
			receivedPayloads = append(receivedPayloads, s)
		}
		recMu.Unlock()
		return nil
	})

	// Occupy the single worker
	if err := bus.PublishAsync(ctx, event.Event{Name: "overload.topic", Payload: "block"}); err != nil {
		t.Fatalf("block publish: %v", err)
	}
	<-holdWorker

	// Fill the 2-slot queue
	if err := bus.PublishAsync(ctx, event.Event{Name: "overload.topic", Payload: "item-1", CoalesceKey: "k1"}); err != nil {
		t.Fatalf("item-1: %v", err)
	}
	if err := bus.PublishAsync(ctx, event.Event{Name: "overload.topic", Payload: "item-2", CoalesceKey: "k2"}); err != nil {
		t.Fatalf("item-2: %v", err)
	}

	// Queue is now at capacity (2/2): default AdmissionReject returns ErrAsyncQueueFull
	if err := bus.PublishAsync(ctx, event.Event{Name: "overload.topic", Payload: "item-overflow"}); !errors.Is(err, event.ErrAsyncQueueFull) {
		t.Fatalf("expected ErrAsyncQueueFull, got %v", err)
	}

	// AdmissionDropNewest returns ErrAsyncDropped and increments DeliveriesDroppedTotal
	dropNewest := event.AdmissionDropNewest
	_, repDrop, err := bus.PublishAsyncWithReport(ctx, event.Event{Name: "overload.topic", Payload: "drop-me"}, event.PublishOptions{
		AdmissionPolicy: &dropNewest,
	})
	if !errors.Is(err, event.ErrAsyncDropped) || repDrop.Outcome != event.OutcomeDropped {
		t.Fatalf("expected ErrAsyncDropped + OutcomeDropped, got err=%v outcome=%s", err, repDrop.Outcome)
	}

	// AdmissionCoalesce updates "k2" in place without requiring a new slot
	coalescePol := event.AdmissionCoalesce
	_, repCoal, err := bus.PublishAsyncWithReport(ctx, event.Event{
		Name:        "overload.topic",
		Payload:     "item-2-updated",
		CoalesceKey: "k2",
	}, event.PublishOptions{AdmissionPolicy: &coalescePol})
	if err != nil || repCoal.Outcome != event.OutcomeCoalesced || repCoal.CoalescedDeliveries != 1 {
		t.Fatalf("expected OutcomeCoalesced, got err=%v rep=%+v", err, repCoal)
	}

	// AdmissionDropOldest evicts "item-1" and enqueues "item-3"
	dropOldest := event.AdmissionDropOldest
	_, repEvict, err := bus.PublishAsyncWithReport(ctx, event.Event{
		Name:    "overload.topic",
		Payload: "item-3",
	}, event.PublishOptions{AdmissionPolicy: &dropOldest})
	if err != nil || repEvict.Outcome != event.OutcomeAccepted {
		t.Fatalf("expected OutcomeAccepted on DropOldest, got err=%v rep=%+v", err, repEvict)
	}

	// AdmissionWait with short deadline times out while worker is still held
	waitPol := event.AdmissionWait
	waitCtx, cancelWait := context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancelWait()
	if _, _, err := bus.PublishAsyncWithReport(waitCtx, event.Event{Name: "overload.topic", Payload: "wait-timeout"}, event.PublishOptions{
		AdmissionPolicy: &waitPol,
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on AdmissionWait timeout, got %v", err)
	}

	// Release worker and drain
	close(releaseWorker)
	if err := bus.ShutdownAsyncWorkers(ctx); err != nil {
		t.Fatalf("ShutdownAsyncWorkers: %v", err)
	}

	recMu.Lock()
	got := strings.Join(receivedPayloads, ",")
	recMu.Unlock()
	if got != "item-2-updated,item-3" {
		t.Fatalf("received payloads = %q, want %q", got, "item-2-updated,item-3")
	}

	// Verify byte budget enforcement after restarting workers
	if err := bus.StartAsync(event.AsyncConfig{
		Workers:         1,
		QueueCapacity:   16,
		MaxQueuedBytes:  512,
		AdmissionPolicy: event.AdmissionReject,
	}); err != nil {
		t.Fatalf("StartAsync 2: %v", err)
	}
	err = bus.PublishAsync(ctx, event.Event{
		Name:    "overload.topic",
		Payload: make([]byte, 1024), // exceeds 512-byte budget
	})
	if !errors.Is(err, event.ErrAsyncByteBudgetExceeded) || !errors.Is(err, event.ErrAsyncQueueFull) {
		t.Fatalf("expected ErrAsyncByteBudgetExceeded wrapping ErrAsyncQueueFull, got %v", err)
	}
}

func TestSlowSubscriberIsolationAndPartialVsAtomicAdmission(t *testing.T) {
	bus := event.NewBus(false)
	ctx := context.Background()

	if err := bus.StartAsync(event.AsyncConfig{
		Workers:         2,
		QueueCapacity:   16,
		AdmissionPolicy: event.AdmissionReject,
	}); err != nil {
		t.Fatalf("StartAsync: %v", err)
	}
	defer func() { _ = bus.ShutdownAsyncWorkers(ctx) }()

	slowEntered := make(chan struct{})
	slowRelease := make(chan struct{})
	var slowCount atomic.Int32
	var fastCount atomic.Int32
	fastDone := make(chan struct{})

	// Slow subscriber has MaxPending: 1 (only 1 in-flight/queued at a time)
	bus.Subscribe("telemetry.pulse", func(c context.Context, ev event.Event) error {
		if slowCount.Add(1) == 1 {
			close(slowEntered)
			<-slowRelease
		}
		return nil
	}, event.SubscribeOptions{Name: "slow-sub", Priority: 100, MaxPending: 1})

	// Fast subscriber has ample pending capacity
	bus.Subscribe("telemetry.pulse", func(c context.Context, ev event.Event) error {
		if fastCount.Add(1) == 4 {
			close(fastDone)
		}
		return nil
	}, event.SubscribeOptions{Name: "fast-sub", Priority: 10, MaxPending: 16})

	// 1st publish: both slow-sub and fast-sub accept
	_, rep1, err := bus.PublishAsyncWithReport(ctx, event.Event{Name: "telemetry.pulse"})
	if err != nil || rep1.Outcome != event.OutcomeAccepted || rep1.AcceptedDeliveries != 2 {
		t.Fatalf("publish 1: err=%v rep=%+v", err, rep1)
	}
	<-slowEntered

	// 2nd, 3rd, 4th publish with default PartialAdmission: slow-sub is full (Rejected), fast-sub is Accepted!
	for i := 2; i <= 4; i++ {
		_, rep, pErr := bus.PublishAsyncWithReport(ctx, event.Event{Name: "telemetry.pulse"})
		if !errors.Is(pErr, event.ErrAsyncQueueFull) || rep.Outcome != event.OutcomePartial {
			t.Fatalf("publish %d expected OutcomePartial + ErrAsyncQueueFull, got err=%v rep=%+v", i, pErr, rep)
		}
		if rep.AcceptedDeliveries != 1 || rep.RejectedDeliveries != 1 {
			t.Fatalf("publish %d expected Accepted=1 Rejected=1, got %+v", i, rep)
		}
	}

	// Fast subscriber completes all 4 deliveries while slow subscriber is still blocked on the 1st!
	select {
	case <-fastDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("fast subscriber was blocked by slow subscriber")
	}

	// Now test AtomicAdmission: true while slow-sub is still occupied -> entire publication is rejected (0 accepted)
	atomicTrue := true
	_, repAtomic, err := bus.PublishAsyncWithReport(ctx, event.Event{Name: "telemetry.pulse"}, event.PublishOptions{
		AtomicAdmission: &atomicTrue,
	})
	if !errors.Is(err, event.ErrAsyncQueueFull) || repAtomic.Outcome != event.OutcomeRejected || repAtomic.AcceptedDeliveries != 0 {
		t.Fatalf("expected AtomicAdmission OutcomeRejected with 0 accepted, got err=%v rep=%+v", err, repAtomic)
	}

	close(slowRelease)
	if err := bus.ShutdownAsyncWorkers(ctx); err != nil {
		t.Fatalf("ShutdownAsyncWorkers: %v", err)
	}
	if fastCount.Load() != 4 || slowCount.Load() != 1 {
		t.Fatalf("counts: fast=%d (want 4), slow=%d (want 1)", fastCount.Load(), slowCount.Load())
	}
}

func TestContextCancellationStagesAndNoSilentDetachment(t *testing.T) {
	bus := event.NewBus(false)
	ctx := context.Background()

	// 1. Mid-fanout cancellation in synchronous Publish
	ctxMid, cancelMid := context.WithCancel(ctx)
	var secondRan bool
	bus.Subscribe("sync.cancel", func(c context.Context, ev event.Event) error {
		cancelMid()
		return nil
	}, event.SubscribeOptions{Priority: 20})
	bus.Subscribe("sync.cancel", func(c context.Context, ev event.Event) error {
		secondRan = true
		return nil
	}, event.SubscribeOptions{Priority: 10})

	repSync, err := bus.PublishWithReport(ctxMid, event.Event{Name: "sync.cancel"})
	if !errors.Is(err, context.Canceled) || secondRan || repSync.CanceledDeliveries != 1 || repSync.Outcome != event.OutcomePartial {
		t.Fatalf("expected partial outcome with 2nd handler canceled, got err=%v secondRan=%v rep=%+v", err, secondRan, repSync)
	}

	// 2. Queued async delivery canceled before worker dequeues it (no silent context.WithoutCancel)
	bus.StartAsyncWorkers(1, 16)
	defer func() { _ = bus.ShutdownAsyncWorkers(ctx) }()

	holdEntered := make(chan struct{})
	holdRelease := make(chan struct{})
	bus.Subscribe("async.hold", func(c context.Context, ev event.Event) error {
		close(holdEntered)
		<-holdRelease
		return nil
	})
	var asyncTargetRan atomic.Int32
	bus.Subscribe("async.cancel_queued", func(c context.Context, ev event.Event) error {
		asyncTargetRan.Add(1)
		return nil
	})

	_ = bus.PublishAsync(ctx, event.Event{Name: "async.hold"})
	<-holdEntered

	queuedCtx, cancelQueued := context.WithCancel(ctx)
	receiptQueued, _, err := bus.PublishAsyncWithReport(queuedCtx, event.Event{Name: "async.cancel_queued"})
	if err != nil {
		t.Fatalf("PublishAsyncWithReport queued: %v", err)
	}

	detachedCtx, cancelDetached := context.WithCancel(ctx)
	receiptDetached, _, err := bus.PublishAsyncWithReport(detachedCtx, event.Event{Name: "async.cancel_queued"}, event.PublishOptions{
		DetachContext: true,
	})
	if err != nil {
		t.Fatalf("PublishAsyncWithReport detached: %v", err)
	}

	// Cancel both contexts while both items are sitting in the queue
	cancelQueued()
	cancelDetached()
	close(holdRelease)

	repQ, qErr := receiptQueued.Wait(ctx)
	if !errors.Is(qErr, context.Canceled) || repQ.Outcome != event.OutcomeCanceled || repQ.CanceledDeliveries != 1 {
		t.Fatalf("expected non-detached queued task to be canceled, got err=%v rep=%+v", qErr, repQ)
	}

	repD, dErr := receiptDetached.Wait(ctx)
	if dErr != nil || repD.Outcome != event.OutcomeCompleted || asyncTargetRan.Load() != 1 {
		t.Fatalf("expected explicitly detached task to complete, got err=%v rep=%+v ran=%d", dErr, repD, asyncTargetRan.Load())
	}
}

func TestHandlerErrorIdentityPanicPoliciesAndObservationHooks(t *testing.T) {
	var publishHookCount atomic.Int32
	var startHookCount atomic.Int32
	var completeHookCount atomic.Int32

	cfg := event.DefaultConfig()
	cfg.StopOnFirstError = false
	bus := event.NewDispatcher(cfg)

	// Install hooks that also test panic and reentrancy protection
	bus.SetHooks(event.ObservationHooks{
		OnPublish: func(info event.PublishTelemetry) {
			publishHookCount.Add(1)
			panic("hook panic must be recovered safely")
		},
		OnDeliveryStart: func(info event.DeliveryTelemetry) {
			startHookCount.Add(1)
		},
		OnDeliveryComplete: func(info event.DeliveryTelemetry) {
			completeHookCount.Add(1)
		},
	})

	subA := bus.Subscribe("audit.action", func(ctx context.Context, ev event.Event) error {
		return errors.New("db write failed")
	}, event.SubscribeOptions{Name: "audit-db", Priority: 20})

	subB := bus.Subscribe("audit.action", func(ctx context.Context, ev event.Event) error {
		panic("nil pointer deref")
	}, event.SubscribeOptions{Name: "audit-indexer", Priority: 10})

	err := bus.Publish(context.Background(), event.Event{Name: "audit.action"})
	if err == nil {
		t.Fatalf("expected joined error from failing and panicking handlers")
	}
	hErrs := event.HandlerErrors(err)
	if len(hErrs) != 2 {
		t.Fatalf("expected 2 HandlerError entries, got %d (%v)", len(hErrs), err)
	}
	if hErrs[0].SubscriptionID != subA.ID() || hErrs[0].SubscriberName != "audit-db" || hErrs[0].Panicked {
		t.Fatalf("unexpected hErrs[0]: %+v", hErrs[0])
	}
	if hErrs[1].SubscriptionID != subB.ID() || hErrs[1].SubscriberName != "audit-indexer" || !hErrs[1].Panicked || !errors.Is(hErrs[1], event.ErrHandlerPanic) {
		t.Fatalf("unexpected hErrs[1]: %+v", hErrs[1])
	}
	if publishHookCount.Load() != 1 || startHookCount.Load() != 2 || completeHookCount.Load() != 2 {
		t.Fatalf("unexpected hook counts: pub=%d start=%d complete=%d",
			publishHookCount.Load(), startHookCount.Load(), completeHookCount.Load())
	}

	// Verify StopOnFirstError = true stops after first handler
	busStop := event.NewBus(true)
	var secondCalled bool
	busStop.Subscribe("stop.test", func(ctx context.Context, ev event.Event) error {
		return errors.New("first failed")
	}, event.SubscribeOptions{Priority: 10})
	busStop.Subscribe("stop.test", func(ctx context.Context, ev event.Event) error {
		secondCalled = true
		return nil
	}, event.SubscribeOptions{Priority: 5})
	if err := busStop.Publish(context.Background(), event.Event{Name: "stop.test"}); err == nil || secondCalled {
		t.Fatalf("expected StopOnFirstError to stop after first handler (err=%v secondCalled=%v)", err, secondCalled)
	}
}

func TestShutdownCancelPendingStuckHandlerDiagnosticsAndClose(t *testing.T) {
	bus := event.NewBus(false)
	ctx := context.Background()

	if err := bus.StartAsync(event.AsyncConfig{Workers: 1, QueueCapacity: 8}); err != nil {
		t.Fatalf("StartAsync: %v", err)
	}

	stuckEntered := make(chan struct{})
	stuckRelease := make(chan struct{})
	stuckSub := bus.Subscribe("job.stuck", func(c context.Context, ev event.Event) error {
		if ev.Payload == "first" {
			close(stuckEntered)
			// Intentionally ignore c.Done() until stuckRelease is closed
			<-stuckRelease
		}
		return nil
	}, event.SubscribeOptions{Name: "stuck-worker-sub"})

	_ = bus.PublishAsync(ctx, event.Event{Name: "job.stuck", Payload: "first"})
	<-stuckEntered

	// Enqueue 3 more items that will sit behind the stuck handler
	for i := 0; i < 3; i++ {
		if err := bus.PublishAsync(ctx, event.Event{Name: "job.stuck", Payload: "queued"}); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}

	// Attempt shutdown with a short deadline while stuckSub ignores cancellation
	shutCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	rep, err := bus.Shutdown(shutCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected Shutdown to return error wrapping DeadlineExceeded, got %v", err)
	}
	var shutErr *event.ShutdownError
	if !errors.As(err, &shutErr) {
		t.Fatalf("expected *event.ShutdownError, got %T", err)
	}
	if !rep.TimedOut || rep.ActiveWorkersRemaining != 1 || rep.AbandonedQueuedDeliveries != 3 {
		t.Fatalf("unexpected ShutdownReport: %+v", rep)
	}
	if len(rep.OccupiedSubscriptions) != 1 || rep.OccupiedSubscriptions[0] != stuckSub.ID() {
		t.Fatalf("expected OccupiedSubscriptions=[%d], got %v", stuckSub.ID(), rep.OccupiedSubscriptions)
	}

	// Now release the stuck handler and verify clean Close
	close(stuckRelease)
	if err := bus.Close(ctx); err != nil {
		t.Fatalf("Close after releasing stuck handler: %v", err)
	}

	// Post-close calls must return ErrDispatcherClosed
	if err := bus.Publish(ctx, event.Event{Name: "job.stuck"}); !errors.Is(err, event.ErrDispatcherClosed) {
		t.Fatalf("expected ErrDispatcherClosed on Publish after Close, got %v", err)
	}
	if err := bus.PublishAsync(ctx, event.Event{Name: "job.stuck"}); !errors.Is(err, event.ErrDispatcherClosed) {
		t.Fatalf("expected ErrDispatcherClosed on PublishAsync after Close, got %v", err)
	}
	if _, err := bus.SubscribeWithError("job.stuck", func(context.Context, event.Event) error { return nil }); !errors.Is(err, event.ErrDispatcherClosed) {
		t.Fatalf("expected ErrDispatcherClosed on SubscribeWithError after Close, got %v", err)
	}
}

func TestTypedTopicAndIndependentDispatcherIsolation(t *testing.T) {
	type OrderCreated struct {
		OrderID string
		Amount  int
	}
	orderTopic := event.NewTopic[OrderCreated]("orders.created")

	busA := event.NewBus(false)
	busB := event.NewBus(false)
	ctx := context.Background()

	var sumA, sumB int
	subA := orderTopic.Subscribe(busA, func(ctx context.Context, p OrderCreated, ev event.Event) error {
		sumA += p.Amount
		return nil
	})
	subB := orderTopic.Subscribe(busB, func(ctx context.Context, p OrderCreated, ev event.Event) error {
		sumB += p.Amount * 10
		return nil
	})
	defer subA.Unsubscribe()
	defer subB.Unsubscribe()

	if err := orderTopic.Publish(ctx, busA, OrderCreated{OrderID: "ord_1", Amount: 25}); err != nil {
		t.Fatalf("busA publish: %v", err)
	}
	if err := orderTopic.Publish(ctx, busB, OrderCreated{OrderID: "ord_2", Amount: 4}); err != nil {
		t.Fatalf("busB publish: %v", err)
	}
	if sumA != 25 || sumB != 40 {
		t.Fatalf("dispatcher cross-talk or mismatch: sumA=%d (want 25), sumB=%d (want 40)", sumA, sumB)
	}
}

func TestDispatchContextOutlivesPublishAndAsyncHandoff(t *testing.T) {
	type customCtxKey struct{}
	bus := event.NewBus(false)
	bus.StartAsyncWorkers(4, 512)
	defer func() { _ = bus.ShutdownAsyncWorkers(context.Background()) }()

	var asyncHandled atomic.Int64
	var bgChecks atomic.Int64

	bus.Subscribe("child.async", func(ctx context.Context, ev event.Event) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if got, _ := ctx.Value(customCtxKey{}).(string); got != "req-val" {
			t.Errorf("child.async missing context value: got %q", got)
		}
		asyncHandled.Add(1)
		return nil
	})

	var bgWG sync.WaitGroup
	bus.Subscribe("parent.sync", func(ctx context.Context, ev event.Event) error {
		detached := context.WithoutCancel(ctx)
		bgWG.Add(1)
		go func(c context.Context) {
			defer bgWG.Done()
			runtime.Gosched()
			_ = c.Err()
			_, _ = c.Deadline()
			if got, _ := c.Value(customCtxKey{}).(string); got == "req-val" {
				bgChecks.Add(1)
			}
		}(detached)
		return bus.PublishAsync(ctx, event.Event{Name: "child.async", Payload: ev.Payload})
	})
	bus.Subscribe("parent.sync", func(ctx context.Context, ev event.Event) error {
		_, _, err := bus.PublishAsyncWithReport(ctx, event.Event{Name: "child.async", Payload: ev.Payload}, event.PublishOptions{DetachContext: true})
		return err
	})

	baseCtx := context.WithValue(context.Background(), customCtxKey{}, "req-val")
	var pubWG sync.WaitGroup
	for g := 0; g < 8; g++ {
		pubWG.Add(1)
		go func() {
			defer pubWG.Done()
			for i := 0; i < 25; i++ {
				if err := bus.Publish(baseCtx, event.Event{Name: "parent.sync", Payload: i}); err != nil {
					t.Errorf("Publish failed: %v", err)
					return
				}
			}
		}()
	}
	pubWG.Wait()
	bgWG.Wait()

	deadline := time.Now().Add(3 * time.Second)
	for asyncHandled.Load() < 400 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if asyncHandled.Load() != 400 {
		t.Fatalf("asyncHandled = %d, want 400", asyncHandled.Load())
	}
	if bgChecks.Load() != 200 {
		t.Fatalf("bgChecks = %d, want 200", bgChecks.Load())
	}
}
