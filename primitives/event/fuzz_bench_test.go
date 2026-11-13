package event_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/event"
)

func FuzzMatchesTopic(f *testing.F) {
	seeds := [][2]string{
		{"*", "incident.created"},
		{"**", "a.b.c.d"},
		{"incident.*", "incident.created"},
		{"*.failed", "queue.job.failed"},
		{"store.*.committed", "store.tx.committed"},
		{"ops.**", "ops.region.us_east.scaled"},
		{"a.**.z", "a.b.c.z"},
		{"a.**.z", "a.z"},
		{"", "incident.created"},
		{"incident.created", ""},
	}
	for _, s := range seeds {
		f.Add(s[0], s[1])
	}

	f.Fuzz(func(t *testing.T, pattern, eventName string) {
		if len(pattern) > 128 || len(eventName) > 128 {
			return
		}
		if strings.Count(pattern, "**") > 3 {
			return
		}
		got := event.MatchesTopic(pattern, eventName)
		pTrim := strings.TrimSpace(pattern)
		eTrim := strings.TrimSpace(eventName)
		if pTrim == "" || eTrim == "" {
			if got {
				t.Fatalf("empty pattern=%q or eventName=%q matched", pattern, eventName)
			}
			return
		}
		if (pTrim == "*" || pTrim == "**" || pTrim == eTrim) && !got {
			t.Fatalf("expected pattern=%q to match eventName=%q", pattern, eventName)
		}
	})
}

func FuzzPublishAndSubscribeLifecycle(f *testing.F) {
	f.Add("order.*", "order.created", 10, true, false)
	f.Add("*.failed", "job.failed", -5, false, true)
	f.Add("a.*.c", "a.b.c", 0, false, false)

	f.Fuzz(func(t *testing.T, pattern, eventName string, priority int, once, async bool) {
		if len(pattern) > 64 || len(eventName) > 64 || strings.Count(pattern, "**") > 2 {
			return
		}
		bus := event.NewBus(false)
		ctx := context.Background()
		sub := bus.Subscribe(pattern, func(ctx context.Context, ev event.Event) error {
			return nil
		}, event.SubscribeOptions{Priority: priority, Once: once})

		if async {
			bus.StartAsyncWorkers(1, 8)
			_ = bus.PublishAsync(ctx, event.Event{Name: eventName, Payload: "fuzz"})
			_ = bus.ShutdownAsyncWorkers(ctx)
		} else {
			_ = bus.Publish(ctx, event.Event{Name: eventName, Payload: "fuzz"})
		}
		sub.Unsubscribe()
	})
}

func BenchmarkPublishSync1Sub(b *testing.B) {
	bus := event.NewBus(false)
	bus.Subscribe("order.created", func(ctx context.Context, ev event.Event) error { return nil })
	ctx := context.Background()
	ev := event.Event{Name: "order.created", Payload: 42}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = bus.Publish(ctx, ev)
	}
}

func BenchmarkPublishSyncNoHistory1Sub(b *testing.B) {
	cfg := event.DefaultConfig()
	cfg.HistoryLimit = -1
	bus := event.NewDispatcher(cfg)
	bus.Subscribe("order.created", func(ctx context.Context, ev event.Event) error { return nil })
	ctx := context.Background()
	ev := event.Event{ID: "ev_static", Name: "order.created", Payload: 42}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = bus.Publish(ctx, ev)
	}
}

func BenchmarkPublishSync8SubsWildcard(b *testing.B) {
	bus := event.NewBus(false)
	for i := 0; i < 6; i++ {
		bus.Subscribe("order.created", func(ctx context.Context, ev event.Event) error { return nil }, event.SubscribeOptions{Priority: i})
	}
	bus.Subscribe("order.*", func(ctx context.Context, ev event.Event) error { return nil })
	bus.Subscribe("*.created", func(ctx context.Context, ev event.Event) error { return nil })
	ctx := context.Background()
	ev := event.Event{Name: "order.created", Payload: 42}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = bus.Publish(ctx, ev)
	}
}

func BenchmarkMatchesTopicWildcard(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = event.MatchesTopic("store.*.committed", "store.tx.committed")
	}
}

func BenchmarkPublishParallelContention(b *testing.B) {
	bus := event.NewBus(false)
	bus.Subscribe("order.created", func(ctx context.Context, ev event.Event) error { return nil })
	ctx := context.Background()
	ev := event.Event{Name: "order.created", Payload: 42}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_ = bus.Publish(ctx, ev)
		}
	})
}

func BenchmarkPublishAsyncThroughput(b *testing.B) {
	cfg := event.DefaultConfig()
	cfg.HistoryLimit = -1
	bus := event.NewDispatcher(cfg)
	bus.Subscribe("order.created", func(ctx context.Context, ev event.Event) error { return nil })
	_ = bus.StartAsync(event.AsyncConfig{
		Workers:         4,
		QueueCapacity:   4096,
		AdmissionPolicy: event.AdmissionWait,
	})
	ctx := context.Background()
	ev := event.Event{ID: "ev_async", Name: "order.created", Payload: 42}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = bus.PublishAsync(ctx, ev)
	}
	b.StopTimer()
	_ = bus.ShutdownAsyncWorkers(ctx)
}

func BenchmarkPublishAsyncSaturationReject(b *testing.B) {
	cfg := event.DefaultConfig()
	cfg.HistoryLimit = -1
	bus := event.NewDispatcher(cfg)
	hold := make(chan struct{})
	bus.Subscribe("order.saturated", func(ctx context.Context, ev event.Event) error {
		<-hold
		return nil
	})
	_ = bus.StartAsync(event.AsyncConfig{
		Workers:         1,
		QueueCapacity:   1,
		AdmissionPolicy: event.AdmissionReject,
	})
	ctx := context.Background()
	ev := event.Event{ID: "ev_sat", Name: "order.saturated", Payload: 42}
	_ = bus.PublishAsync(ctx, ev)
	_ = bus.PublishAsync(ctx, ev)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = bus.PublishAsync(ctx, ev)
	}
	b.StopTimer()
	close(hold)
	_ = bus.ShutdownAsyncWorkers(ctx)
}
