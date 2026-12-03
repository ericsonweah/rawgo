package admin

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRESTRateLimiterConcurrentTake proves the sharded buckets never over-admit under contention (-race).
func TestRESTRateLimiterConcurrentTake(t *testing.T) {
	var l restRateLimiter
	const keys, workers, perWorker, capacity = 8, 64, 100, 500
	allowed := make([]atomic.Int64, keys)
	now := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				k := (w + i) % keys
				if ok, _, _ := l.take("rule|user:"+strconv.Itoa(k), capacity, 1e-9, 1, now); ok {
					allowed[k].Add(1)
				}
			}
		}(w)
	}
	wg.Wait()
	for k := range allowed {
		if got := allowed[k].Load(); got != capacity {
			t.Fatalf("key %d admitted %d requests, want exactly %d", k, got, capacity)
		}
	}
}

// TestRESTRateLimiterBoundedShards proves per-shard eviction keeps memory bounded.
func TestRESTRateLimiterBoundedShards(t *testing.T) {
	var l restRateLimiter
	now := time.Now()
	for i := 0; i < restRateShardCount*restRateShardMaxBuckets+2000; i++ {
		l.take("rule|ip:"+strconv.Itoa(i), 10, 1, 1, now.Add(time.Duration(i)))
	}
	for i := range l.shards {
		if n := len(l.shards[i].buckets); n > restRateShardMaxBuckets {
			t.Fatalf("shard %d holds %d buckets, cap %d", i, n, restRateShardMaxBuckets)
		}
	}
}

func BenchmarkRESTRateLimiterTake(b *testing.B) {
	var l restRateLimiter
	keys := make([]string, 1024)
	for i := range keys {
		keys[i] = "api-reads|user:" + strconv.Itoa(i)
	}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			l.take(keys[i&1023], 1e9, 1e9, 1, time.Now())
			i++
		}
	})
}

func BenchmarkProcessInteractivityDirectives(b *testing.B) {
	src := `<div data-wp-interactive="acme/cart"><span data-wp-text="state.count">0</span>` +
		`<ul><template data-wp-each--p="state.items"><li data-wp-text="context.p"></li></template></ul>` +
		`<p class="note">Static paragraph with <a href="/x">a link</a> copied verbatim.</p></div>`
	states := map[string]map[string]any{"acme/cart": {"count": 3, "items": []any{"a", "b", "c"}}}
	b.ReportAllocs()
	for b.Loop() {
		ProcessInteractivityDirectives(src, states)
	}
}
