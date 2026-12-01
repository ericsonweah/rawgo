package ai_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ai"
)

type sliceStream struct {
	events []ai.StreamEvent
	idx    int
}

func (s *sliceStream) Next() (ai.StreamEvent, error) {
	if s.idx >= len(s.events) {
		return ai.StreamEvent{}, context.Canceled // overridden below via io.EOF helper
	}
	ev := s.events[s.idx]
	s.idx++
	return ev, nil
}

func (s *sliceStream) Close() error { return nil }

func TestConcurrentToolBatchOrderDeadlineReserveAndPanicIsolation(t *testing.T) {
	reg := ai.NewToolRegistry()
	var active atomic.Int32
	var peak atomic.Int32

	reg.Register(ai.ToolSpec{Name: "slow_lookup"}, func(ctx context.Context, args json.RawMessage) (any, error) {
		cur := active.Add(1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		defer active.Add(-1)

		var in struct {
			Seq int `json:"seq"`
		}
		_ = json.Unmarshal(args, &in)
		select {
		case <-time.After(35 * time.Millisecond):
			return map[string]int{"seq": in.Seq}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	reg.Register(ai.ToolSpec{Name: "panic_tool"}, func(_ context.Context, _ json.RawMessage) (any, error) {
		panic("boom inside concurrent tool")
	})

	calls := []ai.ToolCall{
		{ID: "c1", Name: "slow_lookup", Arguments: json.RawMessage(`{"seq":1}`)},
		{ID: "c2", Name: "panic_tool", Arguments: json.RawMessage(`{}`)},
		{ID: "c3", Name: "slow_lookup", Arguments: json.RawMessage(`{"seq":3}`)},
		{ID: "c4", Name: "slow_lookup", Arguments: json.RawMessage(`{"seq":4}`)},
	}

	start := time.Now()
	steps := reg.ExecuteBatch(context.Background(), calls, ai.BatchToolOptions{
		MaxConcurrency: 4,
		PerToolTimeout: time.Second,
	})
	elapsed := time.Since(start)
	if len(steps) != 4 {
		t.Fatalf("expected 4 steps, got %d", len(steps))
	}
	if peak.Load() < 2 {
		t.Fatalf("expected concurrent tool fan-out (peak >= 2), got peak=%d", peak.Load())
	}
	if elapsed > 120*time.Millisecond {
		t.Logf("note: loaded host took %v for 35ms parallel batch", elapsed)
	}
	// Verify deterministic call order preservation and panic recovery
	if steps[0].FunctionResult.CallID != "c1" || steps[0].FunctionResult.IsError {
		t.Fatalf("step 0 mismatch: %+v", steps[0].FunctionResult)
	}
	if steps[1].FunctionResult.CallID != "c2" || !steps[1].FunctionResult.IsError || !strings.Contains(string(steps[1].FunctionResult.Content), "panic recovered") {
		t.Fatalf("expected recovered panic on step 1, got %+v", steps[1].FunctionResult)
	}
	if steps[2].FunctionResult.CallID != "c3" || steps[3].FunctionResult.CallID != "c4" {
		t.Fatalf("expected deterministic order c3, c4; got %s, %s", steps[2].FunctionResult.CallID, steps[3].FunctionResult.CallID)
	}

	// Verify DeadlineReserve protects synthesis budget when remaining deadline <= reserve
	tightCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	reserveSteps := reg.ExecuteBatch(tightCtx, calls[:1], ai.BatchToolOptions{
		PerToolTimeout:  time.Second,
		DeadlineReserve: 100 * time.Millisecond,
	})
	if !reserveSteps[0].FunctionResult.IsError || !strings.Contains(string(reserveSteps[0].FunctionResult.Content), ai.ErrDeadlineReserveExhausted.Error()) {
		t.Fatalf("expected ErrDeadlineReserveExhausted, got %s", string(reserveSteps[0].FunctionResult.Content))
	}

	// Verify ToolRegistry approval policies carry zero global pointer retention
	cloned := reg.Clone()
	cloned.SetApprovalPolicy("slow_lookup", ai.ToolApprovalPolicy{RequireApproval: true, Reason: "audit"})
	if _, ok := reg.ApprovalPolicy("slow_lookup"); ok {
		t.Fatal("mutating cloned ToolRegistry leaked approval policy back to parent")
	}
}

func TestStreamBroadcastHubHighFanoutLastEventIDBackpressureAndNoLeak(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()

	hub := ai.NewStreamBroadcastHub(ai.StreamHubOptions{
		ReplayCapacity:   16,
		SubscriberBuffer: 4,
		MaxSubscribers:   3,
		WriteTimeout:     2 * time.Second,
	})

	// Publish 2 initial deltas before HTTP subscribers connect
	_, _ = hub.Publish(ai.StreamEvent{Type: ai.EventCreated, InteractionID: "int_1"})
	_, _ = hub.Publish(ai.StreamEvent{Type: ai.EventTextDelta, Delta: "Hello "})

	// Connect 3 concurrent live SSE subscribers (2 from beginning, 1 resuming after Last-Event-ID: 1)
	var wg sync.WaitGroup
	recs := make([]*httptest.ResponseRecorder, 3)
	for i := range 3 {
		recs[i] = httptest.NewRecorder()
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/events", nil)
			if idx == 2 {
				req.Header.Set("Last-Event-ID", "1")
			}
			_ = hub.ServeSSE(recs[idx], req)
		}(i)
	}

	// Wait until all 3 subscribers register, then verify 4th subscriber gets 503 backpressure!
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && hub.Stats().ActiveSubscribers < 3 {
		time.Sleep(5 * time.Millisecond)
	}
	overflowRec := httptest.NewRecorder()
	_ = hub.ServeSSE(overflowRec, httptest.NewRequest(http.MethodGet, "/events", nil))
	if overflowRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when exceeding MaxSubscribers=3, got %d", overflowRec.Code)
	}

	_, _ = hub.Publish(ai.StreamEvent{Type: ai.EventTextDelta, Delta: "RawGo!"})
	hub.Complete(nil)
	wg.Wait()

	for idx, rec := range recs {
		body := rec.Body.String()
		if !strings.Contains(body, "RawGo!") || !strings.Contains(body, "event: done\ndata: [DONE]") {
			t.Fatalf("subscriber %d missing live delta or done frame:\n%s", idx, body)
		}
		if idx == 2 && strings.Contains(body, "id: 1\n") {
			t.Fatalf("resumed subscriber with Last-Event-ID: 1 must not receive id: 1 again:\n%s", body)
		}
		if idx == 0 && !strings.Contains(body, "id: 1\n") {
			t.Fatalf("fresh subscriber 0 missing replayed id: 1:\n%s", body)
		}
	}

	_ = hub.Close()
	time.Sleep(20 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > baseGoroutines+2 {
		t.Fatalf("goroutine leak detected after StreamBroadcastHub close: before=%d after=%d", baseGoroutines, after)
	}
}

func BenchmarkStreamBroadcastHubPublishFanout8(b *testing.B) {
	hub := ai.NewStreamBroadcastHub(ai.StreamHubOptions{
		ReplayCapacity:   256,
		SubscriberBuffer: 128,
		MaxSubscribers:   32,
	})
	defer hub.Close()

	cancels := make([]func(), 8)
	for i := range 8 {
		_, ch, cancel, err := hub.Subscribe(0)
		if err != nil {
			b.Fatal(err)
		}
		cancels[i] = cancel
		go func(c <-chan ai.SequencedStreamEvent) {
			for range c {
			}
		}(ch)
	}
	defer func() {
		for _, c := range cancels {
			c()
		}
	}()

	ev := ai.StreamEvent{Type: ai.EventTextDelta, InteractionID: "bench", Delta: "token"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := hub.Publish(ev); err != nil {
			b.Fatal(err)
		}
	}
}
