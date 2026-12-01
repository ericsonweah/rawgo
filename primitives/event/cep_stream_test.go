package event

import (
	"context"
	"testing"
	"time"
)

func TestCEPEngineTumblingSlidingSessionWindowsWatermarksLateRefinementsPatternMatchingAndStreamJoins(t *testing.T) {
	ctx := context.Background()
	cep := NewCEPEngine()

	base := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

	// 1. Register a 10s Tumbling Window with 2s MaxOutOfOrderness and 5s AllowedLateness
	if err := cep.RegisterWindowPipeline(WindowSpec{
		Name:         "orders_tumbling_10s",
		TopicPattern: "orders.placed",
		Type:         WindowTumbling,
		Size:         10 * time.Second,
		KeyField:     "region",
		Watermark: WatermarkPolicy{
			MaxOutOfOrderness: 2 * time.Second,
			AllowedLateness:   5 * time.Second,
		},
		Aggregations: []WindowAggregation{
			{Name: "order_count", Func: WindowAggCount},
			{Name: "revenue_sum", Func: WindowAggSum, Field: "amount"},
			{Name: "revenue_avg", Func: WindowAggAvg, Field: "amount"},
			{Name: "revenue_max", Func: WindowAggMax, Field: "amount"},
			{Name: "distinct_customers", Func: WindowAggCountDistinct, Field: "customer_id"},
		},
		RetainEvents: true,
	}); err != nil {
		t.Fatalf("RegisterWindowPipeline tumbling failed: %v", err)
	}

	// 2. Register a 10s Sliding Window advancing every 5s
	if err := cep.RegisterWindowPipeline(WindowSpec{
		Name:         "orders_sliding_10s_5s",
		TopicPattern: "orders.placed",
		Type:         WindowSliding,
		Size:         10 * time.Second,
		Slide:        5 * time.Second,
		KeyField:     "region",
		Watermark: WatermarkPolicy{
			MaxOutOfOrderness: 2 * time.Second,
			AllowedLateness:   5 * time.Second,
		},
		Aggregations: []WindowAggregation{
			{Name: "order_count", Func: WindowAggCount},
			{Name: "revenue_sum", Func: WindowAggSum, Field: "amount"},
		},
	}); err != nil {
		t.Fatalf("RegisterWindowPipeline sliding failed: %v", err)
	}

	// 3. Register a Session Window with 5s inactivity Gap (and test out-of-order session merging!)
	if err := cep.RegisterWindowPipeline(WindowSpec{
		Name:         "user_activity_sessions",
		TopicPattern: "user.click",
		Type:         WindowSession,
		Gap:          5 * time.Second,
		KeyField:     "user_id",
		Watermark: WatermarkPolicy{
			MaxOutOfOrderness: 1 * time.Second,
			AllowedLateness:   10 * time.Second,
		},
		Aggregations: []WindowAggregation{
			{Name: "clicks", Func: WindowAggCount},
			{Name: "first_page", Func: WindowAggFirst, Field: "page"},
			{Name: "last_page", Func: WindowAggLast, Field: "page"},
		},
	}); err != nil {
		t.Fatalf("RegisterWindowPipeline session failed: %v", err)
	}

	// Ingest events for Tumbling & Sliding windows in [12:00:00, 12:00:10)
	cep.Ingest(ctx, StreamEvent{
		ID:        "ord-1",
		Name:      "orders.placed",
		TenantID:  "acme",
		EventTime: base.Add(1 * time.Second),
		Payload:   map[string]any{"region": "us-east", "customer_id": "c1", "amount": 100.0},
	})
	cep.Ingest(ctx, StreamEvent{
		ID:        "ord-2",
		Name:      "orders.placed",
		TenantID:  "acme",
		EventTime: base.Add(6 * time.Second),
		Payload:   map[string]any{"region": "us-east", "customer_id": "c2", "amount": 200.0},
	})

	// Advance event time to 12:00:13 -> Watermark becomes 12:00:11, closing [12:00:00, 12:00:10)!
	cep.Ingest(ctx, StreamEvent{
		ID:        "ord-3",
		Name:      "orders.placed",
		TenantID:  "acme",
		EventTime: base.Add(13 * time.Second),
		Payload:   map[string]any{"region": "us-east", "customer_id": "c1", "amount": 50.0},
	})

	var tumblingEmissions []WindowEmission
	for _, em := range cep.RecentWindowEmissions() {
		if em.PipelineName == "orders_tumbling_10s" && em.WindowStart.Equal(base) {
			tumblingEmissions = append(tumblingEmissions, em)
		}
	}
	if len(tumblingEmissions) != 1 {
		t.Fatalf("expected 1 initial tumbling emission for [0s, 10s), got %d", len(tumblingEmissions))
	}
	initEm := tumblingEmissions[0]
	if initEm.EventCount != 2 || initEm.Revision != 1 || initEm.IsLateRefinement {
		t.Fatalf("unexpected initial tumbling emission: %+v", initEm)
	}
	if initEm.Aggregates["revenue_sum"] != 300.0 || initEm.Aggregates["distinct_customers"] != 2 {
		t.Fatalf("unexpected aggregates on initial emission: %+v", initEm.Aggregates)
	}

	// Now send an OUT-OF-ORDER late event at t=4s (Watermark is 11s <= WindowEnd 10s + AllowedLateness 5s = 15s)
	// This MUST trigger a late refinement (Revision=2, IsLateRefinement=true) with updated sum=450!
	cep.Ingest(ctx, StreamEvent{
		ID:        "ord-late-refinement",
		Name:      "orders.placed",
		TenantID:  "acme",
		EventTime: base.Add(4 * time.Second),
		Payload:   map[string]any{"region": "us-east", "customer_id": "c3", "amount": 150.0},
	})

	tumblingEmissions = nil
	for _, em := range cep.RecentWindowEmissions() {
		if em.PipelineName == "orders_tumbling_10s" && em.WindowStart.Equal(base) {
			tumblingEmissions = append(tumblingEmissions, em)
		}
	}
	if len(tumblingEmissions) != 2 {
		t.Fatalf("expected 2 emissions (initial + late refinement) for [0s, 10s), got %d", len(tumblingEmissions))
	}
	lateEm := tumblingEmissions[1]
	if !lateEm.IsLateRefinement || lateEm.Revision != 2 || lateEm.EventCount != 3 || lateEm.Aggregates["revenue_sum"] != 450.0 {
		t.Fatalf("expected late refinement Revision=2 EventCount=3 revenue_sum=450, got %+v", lateEm)
	}

	// Advance event time to 12:00:20 -> Watermark becomes 12:00:18 (> 15s purge horizon for [0s, 10s))
	cep.Ingest(ctx, StreamEvent{
		ID:        "ord-4",
		Name:      "orders.placed",
		TenantID:  "acme",
		EventTime: base.Add(20 * time.Second),
		Payload:   map[string]any{"region": "us-east", "customer_id": "c4", "amount": 75.0},
	})

	// Now send a too-late event at t=3s -> must be dropped and recorded in RecentLateEvents!
	cep.Ingest(ctx, StreamEvent{
		ID:        "ord-too-late",
		Name:      "orders.placed",
		TenantID:  "acme",
		EventTime: base.Add(3 * time.Second),
		Payload:   map[string]any{"region": "us-east", "customer_id": "c5", "amount": 999.0},
	})
	if len(cep.RecentLateEvents()) == 0 || cep.Stats().DroppedLateEvents == 0 {
		t.Fatalf("expected too-late event to be recorded in RecentLateEvents, stats=%+v", cep.Stats())
	}

	// Test Session Window + out-of-order session bridge merging:
	// Click 1 at t=0s (session [0s, 5s]), Click 2 at t=8s (session [8s, 13s] - separate because gap is 5s).
	// Then out-of-order Click 3 at t=4s bridges [0s, 5s] and [8s, 13s] (since 4s+5s = 9s >= 8s) into a single merged session [0s, 13s]!
	cep.Ingest(ctx, StreamEvent{
		ID:        "clk-1",
		Name:      "user.click",
		TenantID:  "acme",
		EventTime: base.Add(0 * time.Second),
		Payload:   map[string]any{"user_id": "u1", "page": "/home"},
	})
	cep.Ingest(ctx, StreamEvent{
		ID:        "clk-2",
		Name:      "user.click",
		TenantID:  "acme",
		EventTime: base.Add(8 * time.Second),
		Payload:   map[string]any{"user_id": "u1", "page": "/checkout"},
	})
	cep.Ingest(ctx, StreamEvent{
		ID:        "clk-bridge",
		Name:      "user.click",
		TenantID:  "acme",
		EventTime: base.Add(4 * time.Second),
		Payload:   map[string]any{"user_id": "u1", "page": "/cart"},
	})
	// Advance watermark past 13s to emit the merged session
	cep.AdvanceWatermark(ctx, base.Add(15*time.Second))

	var sessEmissions []WindowEmission
	for _, em := range cep.RecentWindowEmissions() {
		if em.PipelineName == "user_activity_sessions" {
			sessEmissions = append(sessEmissions, em)
		}
	}
	if len(sessEmissions) != 2 {
		t.Fatalf("expected 2 session window emissions (initial [0s,5s] + merged late refinement [0s,13s]), got %d (%+v)", len(sessEmissions), sessEmissions)
	}
	mergedSess := sessEmissions[len(sessEmissions)-1]
	if mergedSess.EventCount != 3 || !mergedSess.IsLateRefinement || mergedSess.Revision != 2 || mergedSess.Aggregates["first_page"] != "/home" || mergedSess.Aggregates["last_page"] != "/checkout" {
		t.Fatalf("unexpected merged session window aggregates: %+v", mergedSess)
	}

	// 4. Test Temporal Sequence Pattern Matching (FOLLOWED BY / WITHIN + DSL + NOT veto)
	// Pattern A: 2 failed logins FOLLOWED BY login_success FOLLOWED BY wire_transfer(amount>=5000) WITHIN 5m
	if _, err := cep.RegisterPatternDSL(
		"account_takeover_wire",
		"fail:auth.login_failed[2] FOLLOWED BY ok:auth.login_succeeded FOLLOWED BY NOT auth.mfa_challenged FOLLOWED BY xfer:payment.wire_transfer{amount>=5000} WITHIN 5m",
		"user_id",
	); err != nil {
		t.Fatalf("RegisterPatternDSL failed: %v", err)
	}

	// User "victim-1": 2 failed logins -> login_succeeded -> wire_transfer(8500) within 2 minutes -> MATCHES!
	cep.Ingest(ctx, StreamEvent{Name: "auth.login_failed", TenantID: "acme", EventTime: base.Add(10 * time.Second), Payload: map[string]any{"user_id": "victim-1"}})
	cep.Ingest(ctx, StreamEvent{Name: "auth.login_failed", TenantID: "acme", EventTime: base.Add(20 * time.Second), Payload: map[string]any{"user_id": "victim-1"}})
	cep.Ingest(ctx, StreamEvent{Name: "auth.login_succeeded", TenantID: "acme", EventTime: base.Add(30 * time.Second), Payload: map[string]any{"user_id": "victim-1"}})
	cep.Ingest(ctx, StreamEvent{Name: "payment.wire_transfer", TenantID: "acme", EventTime: base.Add(60 * time.Second), Payload: map[string]any{"user_id": "victim-1", "amount": 8500.0}})

	// User "safe-user": 2 failed logins -> login_succeeded -> auth.mfa_challenged (VETO!) -> wire_transfer(9000) -> DOES NOT MATCH!
	cep.Ingest(ctx, StreamEvent{Name: "auth.login_failed", TenantID: "acme", EventTime: base.Add(10 * time.Second), Payload: map[string]any{"user_id": "safe-user"}})
	cep.Ingest(ctx, StreamEvent{Name: "auth.login_failed", TenantID: "acme", EventTime: base.Add(15 * time.Second), Payload: map[string]any{"user_id": "safe-user"}})
	cep.Ingest(ctx, StreamEvent{Name: "auth.login_succeeded", TenantID: "acme", EventTime: base.Add(20 * time.Second), Payload: map[string]any{"user_id": "safe-user"}})
	cep.Ingest(ctx, StreamEvent{Name: "auth.mfa_challenged", TenantID: "acme", EventTime: base.Add(25 * time.Second), Payload: map[string]any{"user_id": "safe-user"}})
	cep.Ingest(ctx, StreamEvent{Name: "payment.wire_transfer", TenantID: "acme", EventTime: base.Add(40 * time.Second), Payload: map[string]any{"user_id": "safe-user", "amount": 9000.0}})

	matches := cep.RecentPatternMatches()
	if len(matches) != 1 || matches[0].Key != "victim-1" || len(matches[0].MatchedEvents) != 4 {
		t.Fatalf("expected exactly 1 pattern match for victim-1 with 4 matched events, got %+v", matches)
	}

	// 5. Test Stateful Stream Joins (Inner Join + Left Outer Join with UnmatchedLeft timeout)
	if err := cep.RegisterStreamJoin(StreamJoinSpec{
		Name:          "order_shipment_left_join",
		JoinType:      JoinLeftOuter,
		LeftTopic:     "order.created",
		RightTopic:    "order.shipped",
		LeftKeyField:  "order_id",
		RightKeyField: "order_id",
		Within:        30 * time.Second,
		Watermark: WatermarkPolicy{
			MaxOutOfOrderness: 2 * time.Second,
		},
	}); err != nil {
		t.Fatalf("RegisterStreamJoin failed: %v", err)
	}

	// Order "ord-matched" is created at t=10s and shipped at t=22s (within 30s) -> matched Join output!
	// Order "ord-unshipped" is created at t=12s and NEVER shipped -> when watermark passes 42s, emits UnmatchedLeft=true!
	cep.Ingest(ctx, StreamEvent{
		ID:        "left-1",
		Name:      "order.created",
		TenantID:  "acme",
		EventTime: base.Add(10 * time.Second),
		Payload:   map[string]any{"order_id": "ord-matched", "total": 120.0},
	})
	cep.Ingest(ctx, StreamEvent{
		ID:        "left-2",
		Name:      "order.created",
		TenantID:  "acme",
		EventTime: base.Add(12 * time.Second),
		Payload:   map[string]any{"order_id": "ord-unshipped", "total": 340.0},
	})
	cep.Ingest(ctx, StreamEvent{
		ID:        "right-1",
		Name:      "order.shipped",
		TenantID:  "acme",
		EventTime: base.Add(22 * time.Second),
		Payload:   map[string]any{"order_id": "ord-matched", "carrier": "UPS"},
	})

	// Advance watermark to t=50s so left-2 (at t=12s + 30s within = 42s) expires and emits UnmatchedLeft
	cep.AdvanceWatermark(ctx, base.Add(50*time.Second))

	joins := cep.RecentJoinedEvents()
	if len(joins) != 2 {
		t.Fatalf("expected 2 join emissions (1 matched + 1 unmatched left outer), got %d (%+v)", len(joins), joins)
	}
	if joins[0].Key != "ord-matched" || joins[0].UnmatchedLeft || joins[0].Projected["carrier"] != "UPS" {
		t.Fatalf("unexpected matched join output: %+v", joins[0])
	}
	if joins[1].Key != "ord-unshipped" || !joins[1].UnmatchedLeft || joins[1].Right != nil {
		t.Fatalf("expected unmatched left outer join for ord-unshipped, got %+v", joins[1])
	}
}

func TestCEPAttachBusIdleAndNonMatchingFastPaths(t *testing.T) {
	ctx := context.Background()
	bus := NewDispatcher(DispatcherConfig{HistoryLimit: -1})
	cep := NewCEPEngine()
	if _, err := cep.AttachBus(bus, "**", false); err != nil {
		t.Fatalf("AttachBus: %v", err)
	}

	type samplePayload struct {
		OrderID string  `json:"order_id"`
		Amount  float64 `json:"amount"`
	}
	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	if err := bus.Publish(ctx, Event{
		ID:        "ev-idle-1",
		Name:      "system.heartbeat",
		CreatedAt: ts,
		Payload:   samplePayload{OrderID: "ord-1", Amount: 42.5},
	}); err != nil {
		t.Fatalf("Publish idle: %v", err)
	}
	st := cep.Stats()
	if st.EventsIngested != 1 || !st.MaxObservedTime.Equal(ts) {
		t.Fatalf("expected EventsIngested=1 and MaxObservedTime=%v, got %+v", ts, st)
	}

	// Register a strict pattern and verify strict contiguity still aborts partial runs on intervening non-matching events.
	if _, err := cep.RegisterPatternDSL("strict-seq", "step.one => step.two WITHIN 10s", "key"); err != nil {
		t.Fatalf("RegisterPatternDSL: %v", err)
	}
	_ = bus.Publish(ctx, Event{Name: "step.one", CreatedAt: ts.Add(time.Second), Payload: map[string]any{"key": "k1"}})
	if cep.Stats().OpenPatternStates != 1 {
		t.Fatalf("expected 1 open pattern state after step.one, got %d", cep.Stats().OpenPatternStates)
	}
	_ = bus.Publish(ctx, Event{Name: "unrelated.intervening", CreatedAt: ts.Add(2 * time.Second), Payload: map[string]any{"key": "k1"}})
	if cep.Stats().OpenPatternStates != 0 {
		t.Fatalf("expected strict contiguity to abort open pattern state on intervening event, got %d", cep.Stats().OpenPatternStates)
	}
}

func BenchmarkCEPAttachBusIdleStructPayload(b *testing.B) {
	ctx := context.Background()
	bus := NewDispatcher(DispatcherConfig{HistoryLimit: -1})
	cep := NewCEPEngine()
	_, _ = cep.AttachBus(bus, "**", false)
	type deployPayload struct {
		App     string `json:"app"`
		Version string `json:"version"`
	}
	ev := Event{
		ID:        "ev-bench-1",
		Name:      "deployment.queued",
		CreatedAt: time.Now().UTC(),
		Payload:   deployPayload{App: "billing-api", Version: "1.4.2"},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = bus.Publish(ctx, ev)
	}
}
