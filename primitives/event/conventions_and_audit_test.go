package event_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
)

type customClonablePayload struct {
	Tags []string
}

func (c *customClonablePayload) ClonePayload() any {
	if c == nil {
		return (*customClonablePayload)(nil)
	}
	cp := make([]string, len(c.Tags))
	copy(cp, c.Tags)
	return &customClonablePayload{Tags: cp}
}

func TestEventEnvelopeMetaConventionsAndTimestamps(t *testing.T) {
	occurred := time.Date(2026, 11, 13, 10, 15, 0, 123456000, time.UTC)
	published := occurred.Add(25 * time.Millisecond)

	kinds := []event.EventKind{
		event.KindDomain,
		event.KindOperational,
		event.KindAudit,
		event.KindRealtime,
		event.KindLifecycle,
	}
	guarantees := []event.DeliveryGuarantee{
		event.GuaranteeBestEffort,
		event.GuaranteeAsyncBounded,
		event.GuaranteeDurableOutbox,
		event.GuaranteeMandatoryAudit,
	}

	for i, kind := range kinds {
		g := guarantees[i%len(guarantees)]
		ev := event.Event{
			ID:      fmt.Sprintf("ev_meta_%d", i),
			Name:    "billing.invoice.updated",
			Payload: map[string]any{"invoice_id": "inv_99"},
		}.WithEnvelopeMeta(event.EventEnvelopeMeta{
			Kind:              kind,
			SchemaVersion:     2,
			CorrelationID:     "corr_abc_123",
			CausationID:       "cmd_xyz_789",
			ActorID:           "usr_42",
			TenantID:          "org_acme",
			ResourceType:      "invoice",
			ResourceID:        "inv_99",
			ResourceVersion:   7,
			OrderingKey:       "org_acme:invoice:inv_99",
			OccurredAt:        occurred,
			PublishedAt:       published,
			DeliveryGuarantee: g,
		})

		if ev.CoalesceKey != "org_acme:invoice:inv_99" {
			t.Fatalf("expected OrderingKey to populate empty CoalesceKey, got %q", ev.CoalesceKey)
		}
		if !ev.CreatedAt.Equal(occurred) {
			t.Fatalf("expected OccurredAt to populate empty CreatedAt, got %v", ev.CreatedAt)
		}

		got := ev.EnvelopeMeta()
		if got.Kind != kind ||
			got.SchemaVersion != 2 ||
			got.CorrelationID != "corr_abc_123" ||
			got.CausationID != "cmd_xyz_789" ||
			got.ActorID != "usr_42" ||
			got.TenantID != "org_acme" ||
			got.ResourceType != "invoice" ||
			got.ResourceID != "inv_99" ||
			got.ResourceVersion != 7 ||
			got.OrderingKey != "org_acme:invoice:inv_99" ||
			!got.OccurredAt.Equal(occurred) ||
			!got.PublishedAt.Equal(published) ||
			got.DeliveryGuarantee != g {
			t.Fatalf("unexpected extracted EventEnvelopeMeta: %+v", got)
		}

		uenv, err := ev.ToUniversalEnvelope()
		if err != nil {
			t.Fatalf("ToUniversalEnvelope failed: %v", err)
		}
		if uenv.Version != 2 ||
			uenv.OccurredAt != occurred.UnixMilli() ||
			uenv.EmittedAt != published.UnixMilli() ||
			uenv.Context.CorrelationID != "corr_abc_123" ||
			uenv.Context.CausationID == nil || *uenv.Context.CausationID != "cmd_xyz_789" ||
			uenv.Context.TenantID == nil || *uenv.Context.TenantID != "org_acme" ||
			uenv.Context.ActorID == nil || *uenv.Context.ActorID != "usr_42" ||
			uenv.Delivery.PartitionKey == nil || *uenv.Delivery.PartitionKey != "org_acme:invoice:inv_99" {
			t.Fatalf("UniversalEventEnvelope did not preserve EventEnvelopeMeta conventions: %+v", uenv)
		}
	}
}

func TestClonePayloadSafeAndSubscriberIsolation(t *testing.T) {
	ctx := context.Background()

	// 1. Direct ClonePayloadSafe across map[string]any, map[string]string, []any, []byte, PayloadCloner
	origBytes := []byte("raw-frame")
	clonedBytes := event.ClonePayloadSafe(origBytes).([]byte)
	clonedBytes[0] = 'X'
	if !bytes.Equal(origBytes, []byte("raw-frame")) {
		t.Fatalf("[]byte clone aliased original: %q", origBytes)
	}

	origStrMap := map[string]string{"env": "prod"}
	clonedStrMap := event.ClonePayloadSafe(origStrMap).(map[string]string)
	clonedStrMap["env"] = "dev"
	if origStrMap["env"] != "prod" {
		t.Fatalf("map[string]string clone aliased original")
	}

	origCustom := &customClonablePayload{Tags: []string{"alpha"}}
	clonedCustom := event.ClonePayloadSafe(origCustom).(*customClonablePayload)
	clonedCustom.Tags[0] = "mutated"
	if origCustom.Tags[0] != "alpha" {
		t.Fatalf("PayloadCloner aliased original")
	}

	// 2. Bus IsolateSubscriberPayloads across multiple synchronous subscribers + flight recorder
	cfg := event.DefaultConfig()
	cfg.IsolateSubscriberPayloads = true
	bus := event.NewDispatcher(cfg)

	var secondSawStatus string
	var secondSawNested string
	var secondSawSliceElem string

	bus.Subscribe("account.updated", func(_ context.Context, ev event.Event) error {
		m := ev.Payload.(map[string]any)
		m["status"] = "CORRUPTED_BY_SUB_1"
		m["nested"].(map[string]any)["role"] = "HACKED"
		m["items"].([]any)[0] = "TAMPERED"
		ev.Metadata["trace"] = "CORRUPTED_META"
		return nil
	}, event.SubscribeOptions{Priority: 10})

	bus.Subscribe("account.updated", func(_ context.Context, ev event.Event) error {
		m := ev.Payload.(map[string]any)
		secondSawStatus = m["status"].(string)
		secondSawNested = m["nested"].(map[string]any)["role"].(string)
		secondSawSliceElem = m["items"].([]any)[0].(string)
		return nil
	}, event.SubscribeOptions{Priority: 1})

	err := bus.Publish(ctx, event.Event{
		Name: "account.updated",
		Payload: map[string]any{
			"status": "active",
			"nested": map[string]any{"role": "owner"},
			"items":  []any{"unchanged", 42},
		},
		Metadata: map[string]any{
			"trace": "clean_trace",
		},
	})
	if err != nil {
		t.Fatalf("Publish failed: %v", err)
	}

	if secondSawStatus != "active" || secondSawNested != "owner" || secondSawSliceElem != "unchanged" {
		t.Fatalf("subscriber 1 mutation leaked into subscriber 2: status=%q role=%q item=%q",
			secondSawStatus, secondSawNested, secondSawSliceElem)
	}

	recent := bus.Recent(1)
	if len(recent) != 1 {
		t.Fatalf("expected 1 flight recorder entry, got %d", len(recent))
	}
	recMap := recent[0].Event.Payload.(map[string]any)
	if recMap["status"] != "active" ||
		recMap["nested"].(map[string]any)["role"] != "owner" ||
		recMap["items"].([]any)[0] != "unchanged" ||
		recent[0].Event.Metadata["trace"] != "clean_trace" {
		t.Fatalf("flight recorder entry corrupted by subscriber mutation: %+v", recent[0].Event)
	}

	// 3. Per-call PublishOptions{IsolateSubscriberPayloads: true} on async bus
	asyncBus := event.NewBus(false)
	asyncBus.StartAsyncWorkers(2, 16)
	defer func() { _ = asyncBus.Close(ctx) }()

	var mu sync.Mutex
	seenValues := make([]string, 0, 2)
	for i := 0; i < 2; i++ {
		idx := i
		asyncBus.Subscribe("cart.checked_out", func(_ context.Context, ev event.Event) error {
			m := ev.Payload.(map[string]any)
			mu.Lock()
			seenValues = append(seenValues, m["coupon"].(string))
			mu.Unlock()
			m["coupon"] = fmt.Sprintf("mutated_%d", idx)
			return nil
		}, event.SubscribeOptions{Serial: true})
	}

	receipt, _, err := asyncBus.PublishAsyncWithReport(ctx, event.Event{
		Name:    "cart.checked_out",
		Payload: map[string]any{"coupon": "SAVE20"},
	}, event.PublishOptions{IsolateSubscriberPayloads: true})
	if err != nil {
		t.Fatalf("PublishAsyncWithReport: %v", err)
	}
	if _, err := receipt.Wait(ctx); err != nil {
		t.Fatalf("receipt.Wait: %v", err)
	}
	if len(seenValues) != 2 || seenValues[0] != "SAVE20" || seenValues[1] != "SAVE20" {
		t.Fatalf("expected isolated async subscriber payloads, got %v", seenValues)
	}
}

func TestRecursiveSecretRedactionInMapsFlightRecorderAndClientExport(t *testing.T) {
	ctx := context.Background()
	raw := map[string]any{
		"username":      "ada",
		"author":        "Ada Lovelace", // must NOT be falsely redacted as authorization
		"session_id":    "sess_public_1", // must NOT be falsely redacted as ssn
		"password":      "hunter2",
		"clientSecret":  "sec_live_999",
		"access_token":  "tok_jwt_xyz",
		"api_key":       "rk_live_123",
		"privateKey":    "-----BEGIN PRIVATE KEY-----",
		"Set-Cookie":    "sid=secretcookie",
		"Authorization": "Bearer supersecret",
		"db_credential": "postgres://u:p@host/db",
		"customer_ssn":  "123-45-6789",
		"card_number":   "4111-1111-1111-1111",
		"nested": []any{
			map[string]any{
				"refreshToken": "rt_secret",
				"safe_field":   "visible",
			},
			map[string]string{
				"x-api-key": "k_secret",
				"region":    "us-east",
			},
		},
	}

	redacted := event.RedactSensitiveMap(raw)

	// Original map must remain untouched
	if raw["password"] != "hunter2" {
		t.Fatalf("RedactSensitiveMap mutated input map in place")
	}

	// Non-sensitive fields preserved
	if redacted["username"] != "ada" || redacted["author"] != "Ada Lovelace" || redacted["session_id"] != "sess_public_1" {
		t.Fatalf("non-sensitive fields unexpectedly modified: %+v", redacted)
	}

	// All 10 required secret/PII categories redacted
	sensitiveKeys := []string{
		"password", "clientSecret", "access_token", "api_key", "privateKey",
		"Set-Cookie", "Authorization", "db_credential", "customer_ssn", "card_number",
	}
	for _, k := range sensitiveKeys {
		if redacted[k] != event.RedactedPlaceholder {
			t.Fatalf("expected key %q to be redacted, got %#v", k, redacted[k])
		}
	}

	nestedSlice := redacted["nested"].([]any)
	if nestedSlice[0].(map[string]any)["refreshToken"] != event.RedactedPlaceholder ||
		nestedSlice[0].(map[string]any)["safe_field"] != "visible" {
		t.Fatalf("nested map[string]any redaction failed: %+v", nestedSlice[0])
	}
	if nestedSlice[1].(map[string]string)["x-api-key"] != event.RedactedPlaceholder ||
		nestedSlice[1].(map[string]string)["region"] != "us-east" {
		t.Fatalf("nested map[string]string redaction failed: %+v", nestedSlice[1])
	}

	// Flight recorder retention redacts automatically
	bus := event.NewBus(false)
	_ = bus.Publish(ctx, event.Event{
		Name:    "auth.login.attempted",
		Payload: raw,
		Metadata: map[string]any{
			"authorization": "Bearer meta-secret",
			"request_id":    "req_1",
		},
	})
	rec := bus.Recent(1)
	if len(rec) != 1 {
		t.Fatalf("expected 1 recorded event")
	}
	recPayload := rec[0].Event.Payload.(map[string]any)
	if recPayload["password"] != event.RedactedPlaceholder ||
		rec[0].Event.Metadata["authorization"] != event.RedactedPlaceholder ||
		rec[0].Event.Metadata["request_id"] != "req_1" {
		t.Fatalf("flight recorder retained unredacted secret: %+v", rec[0].Event)
	}

	// Client export via ToUniversalEnvelope redacts automatically
	uenv, err := (event.Event{
		Name:     "user.session.updated",
		Payload:  raw,
		Metadata: map[string]any{"cookie": "raw_cookie=1", "tenant": "acme"},
	}).ToUniversalEnvelope()
	if err != nil {
		t.Fatalf("ToUniversalEnvelope: %v", err)
	}
	expPayload := uenv.Content.Payload.(map[string]any)
	if expPayload["password"] != event.RedactedPlaceholder ||
		expPayload["card_number"] != event.RedactedPlaceholder ||
		uenv.Metadata["cookie"] != event.RedactedPlaceholder ||
		uenv.Metadata["tenant"] != "acme" {
		t.Fatalf("ToUniversalEnvelope leaked sensitive data: payload=%+v meta=%+v", expPayload, uenv.Metadata)
	}
}

func TestMandatoryAuditVsOperationalTelemetryPolicies(t *testing.T) {
	ctx := context.Background()

	// 1. Unconfigured PublishAudit must fail closed rather than silently dropping
	emptyBus := event.NewBus(false)
	if err := emptyBus.PublishAudit(ctx, event.Event{Name: "audit.admin.role_granted"}); !errors.Is(err, event.ErrAuditSinkFailed) {
		t.Fatalf("expected ErrAuditSinkFailed when no AuditSink or subscriber is registered, got %v", err)
	}

	// 2. PublishAudit never drops under saturated async worker backpressure, and surfaces AuditSink failures synchronously
	cfg := event.DefaultConfig()
	cfg.PanicPolicy = event.PanicPropagate // also verify PublishOperational isolates panics even when PanicPropagate is set!
	cfg.MaxTrackedTopics = 8
	bus := event.NewDispatcher(cfg)

	// Saturate async queue completely with 1 blocked worker and queue capacity 1
	blockCh := make(chan struct{})
	_ = bus.StartAsync(event.AsyncConfig{
		Workers:         1,
		QueueCapacity:   1,
		AdmissionPolicy: event.AdmissionReject,
	})
	bus.Subscribe("bg.slow", func(_ context.Context, _ event.Event) error {
		<-blockCh
		return nil
	})
	_ = bus.PublishAsync(ctx, event.Event{Name: "bg.slow"})
	_ = bus.PublishAsync(ctx, event.Event{Name: "bg.slow"})

	var sinkMu sync.Mutex
	var auditRecords []event.Event
	failSink := false
	bus.RegisterAuditSink(event.AuditSinkFunc(func(_ context.Context, ev event.Event) error {
		if failSink {
			return errors.New("disk full on audit volume")
		}
		sinkMu.Lock()
		auditRecords = append(auditRecords, ev)
		sinkMu.Unlock()
		return nil
	}))

	// Audit succeeds synchronously despite saturated async queue
	if err := bus.PublishAudit(ctx, event.Event{
		Name:    "audit.key.rotated",
		Payload: map[string]any{"key_id": "k_1"},
	}); err != nil {
		t.Fatalf("PublishAudit failed under async backpressure: %v", err)
	}
	if len(auditRecords) != 1 {
		t.Fatalf("expected 1 persisted audit record, got %d", len(auditRecords))
	}
	auditMeta := auditRecords[0].EnvelopeMeta()
	if auditMeta.Kind != event.KindAudit ||
		auditMeta.DeliveryGuarantee != event.GuaranteeMandatoryAudit ||
		auditMeta.PublishedAt.IsZero() {
		t.Fatalf("unexpected audit envelope metadata: %+v", auditMeta)
	}

	// Failing AuditSink returns explicit synchronous ErrAuditSinkFailed
	failSink = true
	err := bus.PublishAudit(ctx, event.Event{Name: "audit.key.deleted"})
	if !errors.Is(err, event.ErrAuditSinkFailed) {
		t.Fatalf("expected ErrAuditSinkFailed on sink error, got %v", err)
	}

	// 3. PublishOperational is non-blocking under saturated async queue and cardinality-bounded
	bus.Subscribe("metrics.dynamic.*", func(_ context.Context, _ event.Event) error {
		return nil
	})
	for i := 0; i < 200; i++ {
		outcome := bus.PublishOperational(ctx, event.Event{
			Name:    fmt.Sprintf("metrics.dynamic.endpoint_%d", i),
			Payload: i,
		})
		if outcome != event.OutcomeAccepted && outcome != event.OutcomeDropped {
			t.Fatalf("unexpected non-blocking operational outcome: %s", outcome)
		}
	}

	topicSnap := bus.TopicMetrics()
	if topicSnap.MaxTopics != 8 || topicSnap.TrackedTopics != 8 {
		t.Fatalf("expected TopicMetricsLimiter to cap TrackedTopics at 8, got %+v", topicSnap)
	}
	if topicSnap.OverflowTotal != 192 || topicSnap.Counts[event.OverflowTopicBucket] != 192 {
		t.Fatalf("expected 192 overflowed dynamic topics in %q, got %+v", event.OverflowTopicBucket, topicSnap)
	}

	close(blockCh)
	_ = bus.ShutdownAsyncWorkers(ctx)

	// 4. Synchronous PublishOperational is panic-isolated even when Bus PanicPolicy == PanicPropagate
	bus.Subscribe("metrics.panicking", func(_ context.Context, _ event.Event) error {
		panic("telemetry collector bug")
	})
	opOutcome := bus.PublishOperational(ctx, event.Event{Name: "metrics.panicking"})
	if opOutcome != event.OutcomeFailed {
		t.Fatalf("expected panic-isolated OutcomeFailed, got %s", opOutcome)
	}

	stats := bus.Stats()
	if stats.AuditPublishedTotal != 1 || stats.AuditFailedTotal != 1 || stats.OperationalPublishedTotal != 201 {
		t.Fatalf("unexpected audit/operational stats: %+v", stats)
	}
}

func TestAuthorizedRealtimeSubscriptionGateAndRedaction(t *testing.T) {
	ctx := context.Background()
	bus := event.NewBus(false)

	var tenantAReceived []event.Event
	var tenantBReceived []event.Event

	subA := bus.SubscribeAuthorized("realtime.orders.*", func(_ context.Context, _ uint64, ev event.Event) bool {
		return ev.EnvelopeMeta().TenantID == "tenant_a"
	}, func(_ context.Context, ev event.Event) error {
		m := ev.Payload.(map[string]any)
		tenantAReceived = append(tenantAReceived, ev)
		// Mutate payload to verify Tenant A cannot corrupt any other subscriber
		m["order_id"] = "MUTATED"
		return nil
	})

	subB := bus.SubscribeAuthorized("realtime.orders.*", func(_ context.Context, _ uint64, ev event.Event) bool {
		return ev.EnvelopeMeta().TenantID == "tenant_b"
	}, func(_ context.Context, ev event.Event) error {
		tenantBReceived = append(tenantBReceived, ev)
		return nil
	})

	ev := event.Event{
		Name: "realtime.orders.paid",
		Payload: map[string]any{
			"order_id":     "ord_777",
			"api_key":      "sk_live_do_not_leak",
			"card_number":  "4242-4242-4242-4242",
			"total_amount": 89.50,
		},
		Metadata: map[string]any{
			"session_token": "tok_secret_session",
		},
	}.WithEnvelopeMeta(event.EventEnvelopeMeta{
		TenantID: "tenant_a",
		ActorID:  "user_1",
	})

	// Per-publish authorizer additionally restricts by subscription ID allowlist
	rep, err := bus.PublishAuthorizedRealtime(ctx, ev, func(_ context.Context, subID uint64, _ event.Event) bool {
		return subID == subA.Subscription.ID() || subID == subB.Subscription.ID()
	})
	if err != nil {
		t.Fatalf("PublishAuthorizedRealtime failed: %v", err)
	}
	if rep.Outcome != event.OutcomePartial || rep.CompletedDeliveries != 1 || rep.RejectedDeliveries != 1 {
		t.Fatalf("expected OutcomePartial (1 authorized, 1 unauthorized), got %+v", rep)
	}
	if len(tenantAReceived) != 1 || len(tenantBReceived) != 0 {
		t.Fatalf("unexpected delivery counts: A=%d B=%d", len(tenantAReceived), len(tenantBReceived))
	}

	delivered := tenantAReceived[0].Payload.(map[string]any)
	if delivered["api_key"] != event.RedactedPlaceholder ||
		delivered["card_number"] != event.RedactedPlaceholder ||
		tenantAReceived[0].Metadata["session_token"] != event.RedactedPlaceholder {
		t.Fatalf("realtime subscriber received unredacted secret: %+v", tenantAReceived[0])
	}
	if tenantAReceived[0].EnvelopeMeta().Kind != event.KindRealtime {
		t.Fatalf("expected KindRealtime on delivered event, got %q", tenantAReceived[0].EnvelopeMeta().Kind)
	}

	stats := bus.Stats()
	if stats.RealtimeAuthorizedTotal != 1 || stats.RealtimeDeniedTotal != 1 {
		t.Fatalf("unexpected realtime auth telemetry: %+v", stats)
	}
}

type reentrantClonablePayload struct {
	bus        *event.Bus
	label      string
	clonesSeen *atomic.Int32
}

func (p *reentrantClonablePayload) ClonePayload() any {
	if p == nil {
		return (*reentrantClonablePayload)(nil)
	}
	p.clonesSeen.Add(1)
	// Must never self-deadlock on q.mu when called during PublishAsync / PublishAsyncWithReport!
	_ = p.bus.Stats()
	_ = p.bus.PublishAsync(context.Background(), event.Event{
		Name:    "side.cloner.audit",
		Payload: p.label,
	})
	return &reentrantClonablePayload{
		bus:        p.bus,
		label:      p.label,
		clonesSeen: p.clonesSeen,
	}
}

func TestAsyncPublishAuthorizerAndPayloadClonerReentrantNoDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cfg := event.DefaultConfig()
	cfg.IsolateSubscriberPayloads = true
	bus := event.NewDispatcher(cfg)
	if err := bus.StartAsync(event.AsyncConfig{
		Workers:         2,
		QueueCapacity:   64,
		AdmissionPolicy: event.AdmissionReject,
	}); err != nil {
		t.Fatalf("StartAsync: %v", err)
	}
	defer func() { _ = bus.Close(ctx) }()

	var sideClonerCount atomic.Int32
	var sideAuthCount atomic.Int32
	var mainDelivered atomic.Int32
	var clonesSeen atomic.Int32

	bus.Subscribe("side.cloner.audit", func(_ context.Context, _ event.Event) error {
		sideClonerCount.Add(1)
		return nil
	})
	bus.Subscribe("side.auth.audit", func(_ context.Context, _ event.Event) error {
		sideAuthCount.Add(1)
		return nil
	})

	// Authorized subscriber whose SubscriptionAuthorizer calls bus.Stats() and bus.PublishAsync(...)
	bus.SubscribeAuthorized("realtime.feed.*", func(authCtx context.Context, subID uint64, ev event.Event) bool {
		st := bus.Stats()
		if st.QueueCapacity <= 0 {
			return false
		}
		if err := bus.PublishAsync(authCtx, event.Event{
			Name:    "side.auth.audit",
			Payload: fmt.Sprintf("sub_%d:%s", subID, ev.Name),
		}); err != nil {
			return false
		}
		return true
	}, func(_ context.Context, _ event.Event) error {
		mainDelivered.Add(1)
		return nil
	})

	// Ordinary isolated subscriber (exercises PayloadCloner outside q.mu as well)
	bus.Subscribe("realtime.feed.*", func(_ context.Context, _ event.Event) error {
		mainDelivered.Add(1)
		return nil
	})

	receipt, rep, err := bus.PublishAsyncWithReport(ctx, event.Event{
		Name: "realtime.feed.item",
		Payload: &reentrantClonablePayload{
			bus:        bus,
			label:      "item_1",
			clonesSeen: &clonesSeen,
		},
	}, event.PublishOptions{IsolateSubscriberPayloads: true})
	if err != nil {
		t.Fatalf("PublishAsyncWithReport failed: %v", err)
	}
	if rep.AcceptedDeliveries != 2 {
		t.Fatalf("expected 2 accepted deliveries, got %+v", rep)
	}
	if _, err := receipt.Wait(ctx); err != nil {
		t.Fatalf("receipt.Wait timed out or failed: %v", err)
	}

	if err := bus.ShutdownAsyncWorkers(ctx); err != nil {
		t.Fatalf("ShutdownAsyncWorkers: %v", err)
	}

	if mainDelivered.Load() != 2 {
		t.Fatalf("expected 2 main deliveries completed, got %d", mainDelivered.Load())
	}
	if clonesSeen.Load() < 2 || sideClonerCount.Load() < 2 {
		t.Fatalf("expected PayloadCloner side async events to complete, clones=%d side=%d", clonesSeen.Load(), sideClonerCount.Load())
	}
	if sideAuthCount.Load() != 1 {
		t.Fatalf("expected 1 SubscriptionAuthorizer side async event, got %d", sideAuthCount.Load())
	}
}

func TestReentrantPublishInsideRealtimeAndOperationalDoesNotLeakDispatchContext(t *testing.T) {
	ctx := context.Background()

	// Part A: Listener inside PublishAuthorizedRealtime re-entrantly publishes an ordinary domain event
	// via bus.Publish(ctx, ...) and bus.PublishWithReport(ctx, ...) to an ordinary subscriber.
	bus := event.NewBus(false)

	var domainCount atomic.Int32
	var domainReportCount atomic.Int32
	var seenCorrelation string

	// Ordinary subscribers WITHOUT realtime allowlist membership
	bus.Subscribe("domain.order.indexed", func(_ context.Context, ev event.Event) error {
		domainCount.Add(1)
		seenCorrelation = ev.EnvelopeMeta().CorrelationID
		return nil
	})
	bus.Subscribe("domain.order.notified", func(_ context.Context, _ event.Event) error {
		domainReportCount.Add(1)
		return nil
	})

	var rtSub event.AuthorizedSubscriber
	rtSub = bus.SubscribeAuthorized("realtime.orders.*", func(_ context.Context, _ uint64, ev event.Event) bool {
		return ev.EnvelopeMeta().TenantID == "tenant_ok"
	}, func(listenerCtx context.Context, ev event.Event) error {
		corr := ev.EnvelopeMeta().CorrelationID
		// Re-entrant ordinary Publish must NOT inherit outer pubAuthorizer!
		if err := bus.Publish(listenerCtx, event.Event{
			Name:    "domain.order.indexed",
			Payload: "ord_100",
		}.WithEnvelopeMeta(event.EventEnvelopeMeta{CorrelationID: corr})); err != nil {
			return err
		}
		childRep, err := bus.PublishWithReport(listenerCtx, event.Event{
			Name:    "domain.order.notified",
			Payload: "ord_100",
		})
		if err != nil {
			return err
		}
		if childRep.Outcome != event.OutcomeCompleted || childRep.RejectedDeliveries != 0 {
			return fmt.Errorf("unexpected child PublishWithReport outcome: %+v", childRep)
		}
		return nil
	})

	// Strict per-publish realtime gate ONLY allows rtSub.Subscription.ID()!
	rep, err := bus.PublishAuthorizedRealtime(ctx, event.Event{
		Name:    "realtime.orders.created",
		Payload: map[string]any{"id": "ord_100"},
	}.WithEnvelopeMeta(event.EventEnvelopeMeta{
		TenantID:      "tenant_ok",
		CorrelationID: "corr_rt_99",
	}), func(_ context.Context, subID uint64, _ event.Event) bool {
		return subID == rtSub.Subscription.ID()
	})
	if err != nil {
		t.Fatalf("PublishAuthorizedRealtime failed (leaked pubAuthorizer?): %v", err)
	}
	if rep.Outcome != event.OutcomeCompleted || rep.CompletedDeliveries != 1 || rep.RejectedDeliveries != 0 {
		t.Fatalf("expected OutcomeCompleted on realtime publish, got %+v", rep)
	}
	if domainCount.Load() != 1 || domainReportCount.Load() != 1 {
		t.Fatalf("expected both re-entrant ordinary domain subscribers to run, got %d and %d", domainCount.Load(), domainReportCount.Load())
	}
	if seenCorrelation != "corr_rt_99" {
		t.Fatalf("expected correlation propagation corr_rt_99, got %q", seenCorrelation)
	}

	// Part B: Listener inside PublishOperational on a PanicPropagate bus:
	// - Outer PublishOperational isolates panics;
	// - Re-entrant bus.Publish(listenerCtx, childDomainEv) does NOT silently inherit recoverPanics=true
	//   when tested directly via a panic-propagating domain handler caught inside the operational listener.
	propCfg := event.DefaultConfig()
	propCfg.PanicPolicy = event.PanicPropagate
	propBus := event.NewDispatcher(propCfg)

	var childPanickedPropagated atomic.Bool
	propBus.Subscribe("domain.strict.invariant", func(_ context.Context, _ event.Event) error {
		panic("strict domain invariant violation")
	})
	propBus.Subscribe("ops.probe", func(listenerCtx context.Context, _ event.Event) error {
		defer func() {
			if r := recover(); r != nil {
				childPanickedPropagated.Store(true)
			}
		}()
		_ = propBus.Publish(listenerCtx, event.Event{Name: "domain.strict.invariant"})
		return nil
	})

	if out := propBus.PublishOperational(ctx, event.Event{Name: "ops.probe"}); out != event.OutcomeCompleted {
		t.Fatalf("expected ops.probe to complete after catching child panic, got %s", out)
	}
	if !childPanickedPropagated.Load() {
		t.Fatalf("expected re-entrant domain Publish on PanicPropagate bus NOT to inherit recoverPanics from PublishOperational")
	}
}
