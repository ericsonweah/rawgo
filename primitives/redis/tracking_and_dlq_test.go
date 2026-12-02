package redis

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRedisV020XAutoClaimJustIDDeadLetterSweeperCASTxAndTrackingCache(t *testing.T) {
	srv, err := NewMiniServer()
	if err != nil {
		t.Fatalf("StartMiniServer: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()
	cl := NewClient(Options{
		Addr:     srv.Addr(),
		Protocol: 3,
	})
	defer func() { _ = cl.Close() }()

	// 1. XAUTOCLAIM JUSTID + Dead-Letter PEL Sweeper
	cmd := NewCommands(cl)
	if err := cmd.XGroupCreateMkStream(ctx, "payments", "workers", "0"); err != nil {
		t.Fatalf("XGroupCreateMkStream: %v", err)
	}
	id1, err := cmd.XAdd(ctx, XAddArgs{
		Stream:    "payments",
		ValuesMap: map[string]any{"tx": "p-100", "amount": "5000"},
	})
	if err != nil {
		t.Fatalf("XAdd: %v", err)
	}

	// Deliver twice without XACK so DeliveryCount reaches 2
	_, err = cmd.XReadGroup(ctx, XReadGroupArgs{
		Group:    "workers",
		Consumer: "c1",
		Streams:  []string{"payments", ">"},
		Count:    1,
	})
	if err != nil {
		t.Fatalf("XReadGroup: %v", err)
	}
	_, _ = cmd.XClaim(ctx, "payments", "workers", "c2", 0, id1)

	justRes, err := cmd.XAutoClaimResult(ctx, XAutoClaimArgs{
		Stream:   "payments",
		Group:    "workers",
		Consumer: "c3",
		MinIdle:  0,
		Start:    "0-0",
		Count:    10,
		JustID:   true,
	})
	if err != nil {
		t.Fatalf("XAutoClaimResult(JustID): %v", err)
	}
	if len(justRes.ClaimedIDs) != 1 || justRes.ClaimedIDs[0] != id1 {
		t.Fatalf("expected ClaimedIDs=[%s], got %+v", id1, justRes)
	}

	moved, err := cmd.SweepStreamDeadLetters(ctx, DeadLetterSweepConfig{
		Stream:        "payments",
		Group:         "workers",
		DLQStream:     "payments:dlq",
		MinIdle:       0,
		MaxDeliveries: 2,
	})
	if err != nil || moved != 1 {
		t.Fatalf("SweepStreamDeadLetters: moved=%d err=%v", moved, err)
	}
	dlqMsgs, err := cmd.XRange(ctx, "payments:dlq", "-", "+", 10)
	if err != nil || len(dlqMsgs) != 1 || dlqMsgs[0].Values["_dlq_original_id"] != id1 {
		t.Fatalf("unexpected DLQ messages: %+v err=%v", dlqMsgs, err)
	}

	// 2. Lua-free CompareAndSwapTx & CompareAndDeleteTx
	if _, err := cl.Do(ctx, "SET", "fence:1", "tok-v1"); err != nil {
		t.Fatalf("SET: %v", err)
	}
	if ok, err := cl.CompareAndSwapTx(ctx, "fence:1", "wrong-tok", "tok-v2", time.Minute); err != nil || ok {
		t.Fatalf("expected CAS mismatch false, got ok=%v err=%v", ok, err)
	}
	if ok, err := cl.CompareAndSwapTx(ctx, "fence:1", "tok-v1", "tok-v2", time.Minute); err != nil || !ok {
		t.Fatalf("expected CAS match true, got ok=%v err=%v", ok, err)
	}
	if ok, err := cl.CompareAndDeleteTx(ctx, "fence:1", "tok-v1"); err != nil || ok {
		t.Fatalf("expected CAD stale token false, got ok=%v err=%v", ok, err)
	}
	if ok, err := cl.CompareAndDeleteTx(ctx, "fence:1", "tok-v2"); err != nil || !ok {
		t.Fatalf("expected CAD matching token true, got ok=%v err=%v", ok, err)
	}

	// 3. ClientTrackingCache L1 hits + RESP3 Push invalidation
	tc := NewClientTrackingCache(cl, 256, time.Minute)
	_, _ = cl.Do(ctx, "SET", "cfg:mode", "canary")
	v1, err := tc.Get(ctx, "cfg:mode")
	if err != nil || v1 != "canary" {
		t.Fatalf("tc.Get miss->fetch: %q %v", v1, err)
	}
	v2, err := tc.Get(ctx, "cfg:mode")
	if err != nil || v2 != "canary" || tc.Stats().L1Hits != 1 {
		t.Fatalf("expected L1 hit: v=%q stats=%+v", v2, tc.Stats())
	}
	// Simulate RESP3 ">2\r\n$10\r\ninvalidate\r\n*1\r\n$8\r\ncfg:mode\r\n" push frame
	tc.HandlePushFrame(Value{
		Type: TypePush,
		Array: []Value{
			BulkStringValue("invalidate"),
			ArrayValue(BulkStringValue("cfg:mode")),
		},
	})
	_, _ = cl.Do(ctx, "SET", "cfg:mode", "stable")
	v3, err := tc.Get(ctx, "cfg:mode")
	if err != nil || v3 != "stable" || tc.Stats().Invalidations != 1 {
		t.Fatalf("expected post-invalidation fresh value 'stable', got %q stats=%+v", v3, tc.Stats())
	}

	// 4. Per-key singleflight miss coalescing under concurrent stampede
	_, _ = cl.Do(ctx, "SET", "cfg:stampede", "coalesced")
	srv.SetResponseDelay(8 * time.Millisecond)
	var wg sync.WaitGroup
	errs := make(chan error, 24)
	for g := 0; g < 24; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, gErr := tc.Get(ctx, "cfg:stampede")
			if gErr != nil {
				errs <- gErr
				return
			}
			if got != "coalesced" {
				errs <- ErrProtocol
			}
		}()
	}
	wg.Wait()
	srv.SetResponseDelay(0)
	close(errs)
	for gErr := range errs {
		t.Fatalf("concurrent stampede Get failed: %v", gErr)
	}
	// Earlier test did 2 remote fetches (initial + post-invalidation); stampede of 24 must add only 1!
	if st := tc.Stats(); st.RemoteFetches != 3 {
		t.Fatalf("expected singleflight to coalesce 24 misses into 1 remote fetch (total 3), got %+v", st)
	}
}

func TestRedisCLISelfTest(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("self-test --json exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true, got %s", out.String())
	}
}

func BenchmarkClientTrackingCacheL1Hit(b *testing.B) {
	srv, _ := NewMiniServer()
	defer srv.Close()
	ctx := context.Background()
	cl := NewClient(Options{Addr: srv.Addr()})
	defer func() { _ = cl.Close() }()
	_, _ = cl.Do(ctx, "SET", "hot:k", "value-123")

	tc := NewClientTrackingCache(cl, 1024, time.Hour)
	_, _ = tc.Get(ctx, "hot:k")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = tc.Get(ctx, "hot:k")
	}
}

func BenchmarkRedisCompareAndSwapTxLoopback(b *testing.B) {
	srv, _ := NewMiniServer()
	defer srv.Close()
	ctx := context.Background()
	cl := NewClient(Options{Addr: srv.Addr()})
	defer func() { _ = cl.Close() }()
	_, _ = cl.Do(ctx, "SET", "cas:k", "0")
	cur := "0"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		next := "1"
		if cur == "1" {
			next = "0"
		}
		_, _ = cl.CompareAndSwapTx(ctx, "cas:k", cur, next, 0)
		cur = next
	}
}
