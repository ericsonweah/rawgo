package cache_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rawgo.local/primitives/cache"
)

func TestCacheTTLTagsPrefixRememberAndBackendFailure(t *testing.T) {
	c := cache.New(100)
	ctx := context.Background()

	// 1. Set and Get with TTL expiry
	if err := c.Set(ctx, "project:1", "Core", 25*time.Millisecond, "projects"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	val, ok, err := c.Get(ctx, "project:1")
	if err != nil || !ok || val != "Core" {
		t.Fatalf("Get = %v, ok=%v, err=%v", val, ok, err)
	}
	time.Sleep(35 * time.Millisecond)
	if _, ok, _ := c.Get(ctx, "project:1"); ok {
		t.Fatal("expected project:1 to expire after TTL")
	}

	// 2. Tag and Prefix invalidation
	_ = c.Set(ctx, "inc:1", "Open", time.Minute, "incidents", "team-a")
	_ = c.Set(ctx, "inc:2", "Acked", time.Minute, "incidents", "team-b")
	_ = c.Set(ctx, "user:1", "Alice", time.Minute, "users")

	removed, err := c.InvalidateTag(ctx, "team-a")
	if err != nil || removed != 1 {
		t.Fatalf("InvalidateTag(team-a) removed=%d, err=%v", removed, err)
	}
	if _, ok, _ := c.Get(ctx, "inc:1"); ok {
		t.Error("inc:1 should have been invalidated by tag team-a")
	}
	if _, ok, _ := c.Get(ctx, "inc:2"); !ok {
		t.Error("inc:2 should still be cached")
	}

	removedPrefix, _ := c.InvalidatePrefix(ctx, "inc:")
	if removedPrefix != 1 {
		t.Errorf("InvalidatePrefix(inc:) removed=%d, want 1", removedPrefix)
	}

	// 3. Concurrent Remember stampede coalescing
	var loaderCalls atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := c.Remember(ctx, "dashboard:summary", time.Minute, func(ctx context.Context) (any, error) {
				loaderCalls.Add(1)
				time.Sleep(15 * time.Millisecond)
				return "computed-summary", nil
			}, "dashboard")
			if err != nil || v != "computed-summary" {
				t.Errorf("Remember returned %v, err=%v", v, err)
			}
		}()
	}
	wg.Wait()
	if loaderCalls.Load() != 1 {
		t.Errorf("concurrent Remember called loader %d times, want 1", loaderCalls.Load())
	}

	// 4. Backend loader failure must NOT be cached
	_, err = c.Remember(ctx, "flaky:key", time.Minute, func(ctx context.Context) (any, error) {
		return nil, errors.New("backend db unavailable")
	})
	if err == nil {
		t.Fatal("expected loader error")
	}
	val, err = c.Remember(ctx, "flaky:key", time.Minute, func(ctx context.Context) (any, error) {
		return "recovered-value", nil
	})
	if err != nil || val != "recovered-value" {
		t.Fatalf("retry after failed Remember: val=%v, err=%v", val, err)
	}
}

func TestDistributedRESP2CacheClientAndMultiNodeSharing(t *testing.T) {
	srv, err := cache.NewTestRESPServer()
	if err != nil {
		t.Fatalf("NewTestRESPServer: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()
	rc := cache.NewRESPClient(srv.Addr(), "test-pass", time.Second)
	if err := rc.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	// Two separate Cache instances (simulating 2 application nodes) sharing the TCP RESP2 backend
	nodeA := cache.New(100).WithRESPBackend(rc)
	nodeB := cache.New(100).WithRESPBackend(rc)

	if err := nodeA.Set(ctx, "cluster:leader", "node-a", time.Minute); err != nil {
		t.Fatalf("nodeA.Set: %v", err)
	}

	// nodeB has an empty local L1 map, so Get hits the remote TCP RESP2 server!
	val, ok, err := nodeB.Get(ctx, "cluster:leader")
	if err != nil || !ok || val != "node-a" {
		t.Fatalf("nodeB.Get(cluster:leader) = %v, ok=%v, err=%v", val, ok, err)
	}

	// Delete on nodeB removes it from the RESP server; direct RESP Get returns false
	if err := nodeB.Delete(ctx, "cluster:leader"); err != nil {
		t.Fatalf("nodeB.Delete: %v", err)
	}
	if _, found, err := rc.Get(ctx, "cluster:leader"); err != nil || found {
		t.Errorf("expected cluster:leader to be deleted from RESP server, found=%v, err=%v", found, err)
	}
}

func BenchmarkCacheGetHit(b *testing.B) {
	c := cache.New(1024)
	ctx := context.Background()
	_ = c.Set(ctx, "hot:key", "cached-value", time.Minute)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = c.Get(ctx, "hot:key")
	}
}

