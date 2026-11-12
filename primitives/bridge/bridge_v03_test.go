package bridge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBridgeV03_BidirectionalEventPushAndSessionPublish(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var srvReceived []*EventMessage
	var srvMu sync.Mutex
	srvRecvCh := make(chan *EventMessage, 4)

	srvCfg := DefaultServerConfig("event-worker")
	srvCfg.EventHandler = func(_ context.Context, ev *EventMessage) {
		srvMu.Lock()
		srvReceived = append(srvReceived, ev)
		srvMu.Unlock()
		srvRecvCh <- ev
	}
	srv := NewServer(srvCfg)
	srv.Handle("order.place", func(ctx context.Context, cc *CallContext) (*CallResponse, error) {
		// Push an asynchronous FrameEvent directly over the active session before returning unary response!
		if err := cc.PublishEvent(ctx, EventMessage{
			EventID:     "evt-srv-inline-1",
			Topic:       "orders.created",
			Source:      "event-worker",
			TraceID:     cc.TraceID,
			ContentType: "application/json",
			Headers:     map[string]string{"x-origin": "call-context"},
			Payload:     []byte(`{"order_id":"ORD-900"}`),
		}); err != nil {
			return nil, err
		}
		return &CallResponse{
			Status:      200,
			ContentType: "application/json",
			Payload:     []byte(`{"accepted":true}`),
		}, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	cliRecvCh := make(chan *EventMessage, 8)
	cliCfg := DefaultClientConfig(TargetEndpoint{Network: "tcp", Address: ln.Addr().String()})
	cliCfg.EventHandler = func(_ context.Context, ev *EventMessage) {
		cliRecvCh <- ev
	}
	cli, err := DialClient(ctx, cliCfg)
	if err != nil {
		t.Fatalf("DialClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	if !cli.SupportsEventPush() {
		t.Fatalf("expected SupportsEventPush() == true after v1.2 handshake")
	}

	// 1. Client -> Server asynchronous FrameEvent push.
	if err := cli.PublishEvent(ctx, EventMessage{
		EventID:     "evt-cli-1",
		Topic:       "inventory.reserved",
		Source:      "host-mesh",
		TraceID:     "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		ContentType: "application/json",
		Payload:     []byte(`{"sku":"RAW-1"}`),
	}); err != nil {
		t.Fatalf("cli.PublishEvent: %v", err)
	}

	select {
	case got := <-srvRecvCh:
		if got.Topic != "inventory.reserved" || got.EventID != "evt-cli-1" || string(got.Payload) != `{"sku":"RAW-1"}` {
			t.Fatalf("unexpected server event: %+v payload=%q", got, got.Payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server EventHandler")
	}

	// 2. Unary call during which Server pushes an inline FrameEvent via CallContext.PublishEvent.
	resp, err := cli.Call(ctx, CallRequest{
		Operation:   "order.place",
		TraceID:     "trace-inline-42",
		ContentType: "application/json",
		Payload:     []byte(`{"sku":"RAW-1"}`),
	})
	if err != nil {
		t.Fatalf("cli.Call: %v", err)
	}
	if resp.Status != 200 || string(resp.Payload) != `{"accepted":true}` {
		t.Fatalf("unexpected unary response: %+v", resp)
	}

	select {
	case got := <-cliRecvCh:
		if got.Topic != "orders.created" || got.TraceID != "trace-inline-42" || got.Headers["x-origin"] != "call-context" {
			t.Fatalf("unexpected client inline event: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for client EventHandler inline push")
	}

	// 3. Server.BroadcastEvent fan-out to all connected event_push sessions.
	delivered, err := srv.BroadcastEvent(ctx, EventMessage{
		EventID: "evt-bcast-1",
		Topic:   "system.config.reloaded",
		Source:  "event-worker",
		Payload: []byte(`{"epoch":2}`),
	})
	if err != nil || delivered != 1 {
		t.Fatalf("srv.BroadcastEvent delivered=%d err=%v", delivered, err)
	}

	select {
	case got := <-cliRecvCh:
		if got.Topic != "system.config.reloaded" || got.EventID != "evt-bcast-1" {
			t.Fatalf("unexpected broadcast event: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for broadcast event")
	}

	cliSnap := cli.Metrics().Snapshot()
	srvSnap := srv.Metrics().Snapshot()
	if cliSnap.EventsSent != 1 || cliSnap.EventsReceived != 2 {
		t.Fatalf("unexpected client event metrics: %+v", cliSnap)
	}
	if srvSnap.EventsSent != 2 || srvSnap.EventsReceived != 1 {
		t.Fatalf("unexpected server event metrics: %+v", srvSnap)
	}
}

func TestBridgeV03_ClientPoolEnsureConnectedAndBroadcastEvent(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var srvEvents atomic.Int64
	srvCfg := DefaultServerConfig("pool-target")
	srvCfg.EventHandler = func(_ context.Context, _ *EventMessage) {
		srvEvents.Add(1)
	}
	srv := NewServer(srvCfg)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	poolCfg := DefaultClientConfig(TargetEndpoint{Network: "tcp", Address: ln.Addr().String()})
	poolCfg.MaxPoolSize = 3
	pool, err := NewClientPool(poolCfg)
	if err != nil {
		t.Fatalf("NewClientPool: %v", err)
	}
	defer func() { _ = pool.Close() }()

	if err := pool.EnsureConnected(ctx, 3); err != nil {
		t.Fatalf("EnsureConnected(3): %v", err)
	}

	delivered, err := pool.BroadcastEvent(ctx, EventMessage{
		EventID: "pool-bcast-1",
		Topic:   "cache.invalidate",
		Payload: []byte(`{"prefix":"users:"}`),
	})
	if err != nil || delivered != 3 {
		t.Fatalf("pool.BroadcastEvent delivered=%d err=%v (expected 3)", delivered, err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for srvEvents.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := srvEvents.Load(); got != 3 {
		t.Fatalf("expected 3 events received across 3 pooled connections, got %d", got)
	}
}

func TestBridgeV03_OverloadDropsEventsWithoutBlockingUnaryCalls(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	srv := NewServer(DefaultServerConfig("fast-rpc-and-events"))
	srv.Handle("echo", func(_ context.Context, cc *CallContext) (*CallResponse, error) {
		return &CallResponse{Status: 200, Payload: cc.Payload}, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	blockEvents := make(chan struct{})
	cliCfg := DefaultClientConfig(TargetEndpoint{Network: "tcp", Address: ln.Addr().String()})
	cliCfg.MaxEventsInFlight = 2
	cliCfg.EventHandler = func(_ context.Context, _ *EventMessage) {
		<-blockEvents
	}
	cli, err := DialClient(ctx, cliCfg)
	if err != nil {
		t.Fatalf("DialClient: %v", err)
	}
	defer func() {
		close(blockEvents)
		_ = cli.Close()
	}()

	// Flood 20 FrameEvent pushes while MaxEventsInFlight=2 is intentionally stalled.
	for i := 0; i < 20; i++ {
		_, _ = srv.BroadcastEvent(ctx, EventMessage{
			EventID: fmt.Sprintf("flood-%d", i),
			Topic:   "telemetry.burst",
			Payload: []byte("x"),
		})
	}

	// Prove unary Call over the exact same multiplexed TCP connection completes rapidly without HOL blocking!
	callCtx, callCancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer callCancel()
	resp, err := cli.Call(callCtx, CallRequest{
		Operation: "echo",
		Payload:   []byte("unblocked-rpc"),
	})
	if err != nil {
		t.Fatalf("unary Call blocked or failed during event saturation: %v", err)
	}
	if string(resp.Payload) != "unblocked-rpc" {
		t.Fatalf("unexpected unary payload %q", resp.Payload)
	}

	snap := cli.Metrics().Snapshot()
	if snap.EventsDropped == 0 {
		t.Fatalf("expected EventsDropped > 0 under MaxEventsInFlight=2 saturation, got %+v", snap)
	}
}

func TestBridgeV03_LegacyPeerWithoutEventPushRejectedBeforeWrite(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	srvCfg := DefaultServerConfig("legacy-v1-0-worker")
	srvCfg.DisableEventPush = true
	srv := NewServer(srvCfg)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	cli, err := DialClient(ctx, DefaultClientConfig(TargetEndpoint{Network: "tcp", Address: ln.Addr().String()}))
	if err != nil {
		t.Fatalf("DialClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	if cli.SupportsEventPush() {
		t.Fatal("expected SupportsEventPush() == false against DisableEventPush server")
	}

	pubErr := cli.PublishEvent(ctx, EventMessage{
		Topic:   "orders.created",
		Payload: []byte(`{}`),
	})
	if pubErr == nil {
		t.Fatal("expected PublishEvent error against peer lacking event_push")
	}
	var be *BridgeError
	if !errors.As(pubErr, &be) || be.Code != "EVENT_PUSH_UNSUPPORTED" || be.Stage != StageBeforeWrite || be.Uncertain {
		t.Fatalf("expected deterministic StageBeforeWrite EVENT_PUSH_UNSUPPORTED BridgeError, got %+v (%v)", be, pubErr)
	}
}
