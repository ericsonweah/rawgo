package cache_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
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

func TestRawGoRedisPillar1AllDataStructuresAndAOFCompaction(t *testing.T) {
	ctx := context.Background()
	aofPath := filepath.Join(t.TempDir(), "appendonly.aof")

	eng, err := cache.NewRedisEngine(cache.RedisOptions{
		AOFPath: aofPath,
		AOFSync: true,
	})
	if err != nil {
		t.Fatalf("NewRedisEngine: %v", err)
	}
	defer eng.Close()

	// 1. Strings & Counters
	if res := eng.Execute(ctx, "SET", "counter:ops", "10"); res.Str != "OK" {
		t.Fatalf("SET counter:ops = %+v", res)
	}
	if res := eng.Execute(ctx, "SET", "counter:ops", "99", "NX"); !res.IsNull() {
		t.Fatalf("SET NX on existing key should return Null, got %+v", res)
	}
	if res := eng.Execute(ctx, "INCRBY", "counter:ops", "5"); res.Int != 15 {
		t.Fatalf("INCRBY = %d, want 15", res.Int)
	}
	if res := eng.Execute(ctx, "DECR", "counter:ops"); res.Int != 14 {
		t.Fatalf("DECR = %d, want 14", res.Int)
	}
	eng.Execute(ctx, "MSET", "k1", "v1", "k2", "v2")
	if got := eng.Execute(ctx, "MGET", "k1", "k2", "missing").AsStringSlice(); len(got) != 3 || got[0] != "v1" || got[1] != "v2" || got[2] != "" {
		t.Fatalf("MGET = %v", got)
	}
	if res := eng.Execute(ctx, "GETDEL", "k2"); res.Str != "v2" {
		t.Fatalf("GETDEL k2 = %+v", res)
	}
	if res := eng.Execute(ctx, "EXISTS", "k1", "k2"); res.Int != 1 {
		t.Fatalf("EXISTS k1 k2 = %d, want 1", res.Int)
	}

	// WrongType enforcement
	if res := eng.Execute(ctx, "LPUSH", "k1", "item"); res.Type != cache.RedisTypeError {
		t.Fatalf("expected WRONGTYPE on LPUSH against string key, got %+v", res)
	}

	// 2. Hashes
	if res := eng.Execute(ctx, "HSET", "incident:101", "title", "DB Spike", "severity", "critical", "retries", "2"); res.Int != 3 {
		t.Fatalf("HSET = %d, want 3", res.Int)
	}
	if res := eng.Execute(ctx, "HINCRBY", "incident:101", "retries", "3"); res.Int != 5 {
		t.Fatalf("HINCRBY = %d, want 5", res.Int)
	}
	hmap := eng.Execute(ctx, "HGETALL", "incident:101").AsStringMap()
	if hmap["title"] != "DB Spike" || hmap["retries"] != "5" {
		t.Fatalf("HGETALL = %v", hmap)
	}

	// 3. Lists / Deques
	eng.Execute(ctx, "RPUSH", "queue:tasks", "t1", "t2")
	eng.Execute(ctx, "LPUSH", "queue:tasks", "t0")
	if items := eng.Execute(ctx, "LRANGE", "queue:tasks", "0", "-1").AsStringSlice(); len(items) != 3 || items[0] != "t0" || items[2] != "t2" {
		t.Fatalf("LRANGE = %v", items)
	}
	if popped := eng.Execute(ctx, "LPOP", "queue:tasks").Str; popped != "t0" {
		t.Fatalf("LPOP = %q, want t0", popped)
	}

	// 4. Sets
	eng.Execute(ctx, "SADD", "tags:inc1", "db", "prod", "urgent")
	eng.Execute(ctx, "SADD", "tags:inc2", "prod", "network")
	if inter := eng.Execute(ctx, "SINTER", "tags:inc1", "tags:inc2").AsStringSlice(); len(inter) != 1 || inter[0] != "prod" {
		t.Fatalf("SINTER = %v, want [prod]", inter)
	}
	if diff := eng.Execute(ctx, "SDIFF", "tags:inc1", "tags:inc2").AsStringSlice(); len(diff) != 2 || diff[0] != "db" || diff[1] != "urgent" {
		t.Fatalf("SDIFF = %v, want [db urgent]", diff)
	}

	// 5. Sorted Sets (ZSET)
	eng.Execute(ctx, "ZADD", "leaderboard", "100", "alice", "250", "bob", "175", "charlie")
	eng.Execute(ctx, "ZINCRBY", "leaderboard", "60", "alice") // alice -> 160
	top := eng.Execute(ctx, "ZREVRANGE", "leaderboard", "0", "1").AsStringSlice()
	if len(top) != 2 || top[0] != "bob" || top[1] != "charlie" {
		t.Fatalf("ZREVRANGE top 2 = %v, want [bob charlie]", top)
	}
	if rank := eng.Execute(ctx, "ZREVRANK", "leaderboard", "alice").Int; rank != 2 {
		t.Fatalf("ZREVRANK alice = %d, want 2", rank)
	}
	if byScore := eng.Execute(ctx, "ZRANGEBYSCORE", "leaderboard", "150", "200").AsStringSlice(); len(byScore) != 2 || byScore[0] != "alice" || byScore[1] != "charlie" {
		t.Fatalf("ZRANGEBYSCORE = %v, want [alice charlie]", byScore)
	}

	// 6. Redis Streams
	id1 := eng.Execute(ctx, "XADD", "stream:audit", "*", "actor", "ericson", "action", "deploy").Str
	id2 := eng.Execute(ctx, "XADD", "stream:audit", "*", "actor", "system", "action", "scale").Str
	if id1 == "" || id2 == "" || id2 < id1 {
		t.Fatalf("XADD IDs = %q, %q", id1, id2)
	}
	if xlen := eng.Execute(ctx, "XLEN", "stream:audit").Int; xlen != 2 {
		t.Fatalf("XLEN = %d, want 2", xlen)
	}
	entries := eng.Execute(ctx, "XRANGE", "stream:audit", "-", "+").Array
	if len(entries) != 2 {
		t.Fatalf("XRANGE count = %d, want 2", len(entries))
	}

	// 7. SCAN cursor pagination
	scanRes := eng.Execute(ctx, "SCAN", "0", "MATCH", "*", "COUNT", "20").Array
	if len(scanRes) != 2 || scanRes[0].Str != "0" || len(scanRes[1].Array) < 6 {
		t.Fatalf("SCAN result = %+v", scanRes)
	}

	// 8. AOF Compaction (RewriteAOF) + Crash Recovery Reload
	if err := eng.RewriteAOF(); err != nil {
		t.Fatalf("RewriteAOF: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reloaded, err := cache.NewRedisEngine(cache.RedisOptions{
		AOFPath: aofPath,
	})
	if err != nil {
		t.Fatalf("Reload NewRedisEngine: %v", err)
	}
	defer reloaded.Close()

	if got := reloaded.Execute(ctx, "GET", "counter:ops").Str; got != "14" {
		t.Fatalf("reloaded counter:ops = %q, want 14", got)
	}
	if got := reloaded.Execute(ctx, "HGET", "incident:101", "title").Str; got != "DB Spike" {
		t.Fatalf("reloaded HGET incident:101 title = %q, want DB Spike", got)
	}
	if got := reloaded.Execute(ctx, "LRANGE", "queue:tasks", "0", "-1").AsStringSlice(); len(got) != 2 || got[0] != "t1" || got[1] != "t2" {
		t.Fatalf("reloaded LRANGE = %v, want [t1 t2]", got)
	}
	if got := reloaded.Execute(ctx, "ZSCORE", "leaderboard", "bob").Str; got != "250" {
		t.Fatalf("reloaded ZSCORE bob = %q, want 250", got)
	}
	if got := reloaded.Execute(ctx, "XLEN", "stream:audit").Int; got != 2 {
		t.Fatalf("reloaded XLEN stream:audit = %d, want 2", got)
	}
}

func TestRawGoRedisPillar2TransactionsWatchLocksAndRateLimiting(t *testing.T) {
	ctx := context.Background()
	eng, err := cache.NewRedisEngine()
	if err != nil {
		t.Fatalf("NewRedisEngine: %v", err)
	}
	defer eng.Close()

	// 1. Optimistic WATCH + MULTI/EXEC commit
	eng.Execute(ctx, "SET", "acct:from", "500")
	eng.Execute(ctx, "SET", "acct:to", "100")

	tx := eng.Watch("acct:from")
	tx.Queue("DECRBY", "acct:from", "150").Queue("INCRBY", "acct:to", "150")
	res, err := tx.Exec(ctx)
	if err != nil || len(res) != 2 || res[0].Int != 350 || res[1].Int != 250 {
		t.Fatalf("tx.Exec commit = %+v, err=%v", res, err)
	}

	// 2. Concurrent modification triggers ErrWatchConflict
	txConflict := eng.Watch("acct:from")
	txConflict.Queue("DECRBY", "acct:from", "100").Queue("INCRBY", "acct:to", "100")
	// Concurrent writer mutates watched key before Exec
	eng.Execute(ctx, "SET", "acct:from", "999")
	if _, err := txConflict.Exec(ctx); !errors.Is(err, cache.ErrWatchConflict) {
		t.Fatalf("expected ErrWatchConflict, got %v", err)
	}
	if got := eng.Execute(ctx, "GET", "acct:to").Str; got != "250" {
		t.Fatalf("acct:to should remain 250 after aborted WATCH tx, got %s", got)
	}

	// 3. Distributed Lock (AcquireLock, RefreshLock, ReleaseLock with token verification)
	ok, err := eng.AcquireLock(ctx, "lock:billing", "worker-1-token", 200*time.Millisecond)
	if err != nil || !ok {
		t.Fatalf("AcquireLock worker-1: ok=%v, err=%v", ok, err)
	}
	ok2, _ := eng.AcquireLock(ctx, "lock:billing", "worker-2-token", 200*time.Millisecond)
	if ok2 {
		t.Fatal("worker-2 should not acquire lock held by worker-1")
	}
	if err := eng.ReleaseLock(ctx, "lock:billing", "worker-2-token"); !errors.Is(err, cache.ErrLockNotHeld) {
		t.Fatalf("ReleaseLock with wrong token should return ErrLockNotHeld, got %v", err)
	}
	if err := eng.RefreshLock(ctx, "lock:billing", "worker-1-token", time.Second); err != nil {
		t.Fatalf("RefreshLock worker-1: %v", err)
	}
	if err := eng.ReleaseLock(ctx, "lock:billing", "worker-1-token"); err != nil {
		t.Fatalf("ReleaseLock worker-1: %v", err)
	}
	ok3, _ := eng.AcquireLock(ctx, "lock:billing", "worker-2-token", 200*time.Millisecond)
	if !ok3 {
		t.Fatal("worker-2 should acquire lock after worker-1 released it")
	}

	// 4. Sliding-Window Rate Limiter (AllowRateLimit)
	for i := 1; i <= 3; i++ {
		rl := eng.AllowRateLimit(ctx, "rl:ip:10.0.0.1", 3, 60*time.Millisecond)
		if !rl.Allowed || rl.Remaining != 3-i {
			t.Fatalf("iter %d AllowRateLimit = %+v", i, rl)
		}
	}
	blocked := eng.AllowRateLimit(ctx, "rl:ip:10.0.0.1", 3, 60*time.Millisecond)
	if blocked.Allowed || blocked.Remaining != 0 {
		t.Fatalf("4th request should be rate-limited, got %+v", blocked)
	}
	time.Sleep(75 * time.Millisecond)
	afterWindow := eng.AllowRateLimit(ctx, "rl:ip:10.0.0.1", 3, 60*time.Millisecond)
	if !afterWindow.Allowed {
		t.Fatalf("request after sliding window should be allowed, got %+v", afterWindow)
	}
}

func TestRawGoRedisPillar3PubSubChannelsAndPatterns(t *testing.T) {
	ctx := context.Background()
	eng, err := cache.NewRedisEngine()
	if err != nil {
		t.Fatalf("NewRedisEngine: %v", err)
	}
	defer eng.Close()

	exactSub := eng.Subscribe("incidents:critical")
	defer exactSub.Close()

	patternSub := eng.PSubscribe("incidents:*")
	defer patternSub.Close()

	delivered := eng.Publish(ctx, "incidents:critical", "database-primary-down")
	if delivered != 2 {
		t.Fatalf("Publish(incidents:critical) delivered=%d, want 2", delivered)
	}

	select {
	case msg := <-exactSub.C():
		if msg.Channel != "incidents:critical" || msg.Payload != "database-primary-down" {
			t.Fatalf("exactSub msg = %+v", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for exactSub")
	}

	select {
	case msg := <-patternSub.C():
		if msg.Pattern != "incidents:*" || msg.Channel != "incidents:critical" || msg.Payload != "database-primary-down" {
			t.Fatalf("patternSub msg = %+v", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for patternSub")
	}
}

func TestRawGoRedisPillar4TCPServerPooledClientAndPipeline(t *testing.T) {
	ctx := context.Background()
	eng, err := cache.NewRedisEngine(cache.RedisOptions{
		Password: "redis-super-secret",
	})
	if err != nil {
		t.Fatalf("NewRedisEngine: %v", err)
	}
	defer eng.Close()

	srv, err := cache.NewRedisServer("127.0.0.1:0", eng)
	if err != nil {
		t.Fatalf("NewRedisServer: %v", err)
	}
	defer srv.Close()

	client := cache.NewRedisClient(cache.RedisClientOptions{
		Addr:     srv.Addr(),
		Password: "redis-super-secret",
		PoolSize: 8,
		Timeout:  2 * time.Second,
	})
	defer client.Close()

	if err := client.Ping(ctx); err != nil {
		t.Fatalf("client.Ping: %v", err)
	}
	if err := client.Set(ctx, "service:status", "healthy", time.Minute); err != nil {
		t.Fatalf("client.Set: %v", err)
	}
	val, ok, err := client.Get(ctx, "service:status")
	if err != nil || !ok || val != "healthy" {
		t.Fatalf("client.Get = %q, ok=%v, err=%v", val, ok, err)
	}

	// Pipeline 5 commands in a single TCP round-trip
	pipe := client.Pipeline()
	pipe.Queue("INCR", "pipe:counter").
		Queue("INCRBY", "pipe:counter", "9").
		Queue("HSET", "pipe:hash", "env", "prod", "region", "us-east").
		Queue("HGETALL", "pipe:hash").
		Queue("GET", "service:status")

	replies, err := pipe.Exec(ctx)
	if err != nil {
		t.Fatalf("pipe.Exec: %v", err)
	}
	if len(replies) != 5 {
		t.Fatalf("len(replies) = %d, want 5", len(replies))
	}
	if replies[0].Int != 1 || replies[1].Int != 10 {
		t.Fatalf("pipeline counter replies = %+v, %+v", replies[0], replies[1])
	}
	if m := replies[3].AsStringMap(); m["env"] != "prod" || m["region"] != "us-east" {
		t.Fatalf("pipeline HGETALL = %v", m)
	}
	if replies[4].Str != "healthy" {
		t.Fatalf("pipeline GET = %q, want healthy", replies[4].Str)
	}

	// Embedded client zero-network mode shares the exact same API
	embedded := cache.NewEmbeddedRedisClient(eng)
	if n, err := embedded.Incr(ctx, "pipe:counter"); err != nil || n != 11 {
		t.Fatalf("embedded.Incr = %d, err=%v", n, err)
	}

	// Wire-protocol WATCH + MULTI/EXEC over TCP via client.Tx
	txRes, err := client.Tx(ctx, []string{"pipe:counter"}, func(p *cache.RedisPipeline) error {
		p.Queue("INCRBY", "pipe:counter", "4").Queue("GET", "pipe:counter")
		return nil
	})
	if err != nil || len(txRes) != 2 || txRes[1].Str != "15" {
		t.Fatalf("client.Tx commit = %+v, err=%v", txRes, err)
	}

	// Wire-protocol WATCH conflict over TCP when key is modified before EXEC
	_, err = client.Tx(ctx, []string{"pipe:counter"}, func(p *cache.RedisPipeline) error {
		// Another client/connection modifies pipe:counter after WATCH was sent
		eng.Execute(ctx, "SET", "pipe:counter", "999")
		p.Queue("INCR", "pipe:counter")
		return nil
	})
	if !errors.Is(err, cache.ErrWatchConflict) {
		t.Fatalf("expected ErrWatchConflict over TCP, got %v", err)
	}
}

func BenchmarkRedisEngineExecute(b *testing.B) {
	eng, _ := cache.NewRedisEngine()
	defer eng.Close()
	ctx := context.Background()
	eng.Execute(ctx, "SET", "bench:key", "100")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		eng.Execute(ctx, "INCR", "bench:key")
	}
}

func TestRawGoCachePillar1ShardedClockTinyLFUAndInvertedTagIndex(t *testing.T) {
	ctx := context.Background()
	c := cache.NewWithOptions(cache.Options{
		MaxCapacity: 64,
		MaxBytes:    32768,
	})
	defer c.Close()

	// Insert 128 items across the 64 shards to trigger Clock-TinyLFU capacity eviction
	for i := 0; i < 128; i++ {
		key := fmt.Sprintf("item:%d", i)
		_ = c.Set(ctx, key, fmt.Sprintf("payload-%d", i), time.Minute, "bulk")
	}

	st := c.Stats()
	if st.Entries > 64 {
		t.Fatalf("expected Entries <= 64 after capacity eviction, got %d", st.Entries)
	}
	if st.Evictions == 0 {
		t.Fatalf("expected Evictions > 0 after inserting 128 items into capacity 64, got %+v", st)
	}
	if st.BytesUsed <= 0 {
		t.Fatalf("expected BytesUsed > 0, got %d", st.BytesUsed)
	}

	// O(1) Inverted Tag Index via fluent TaggedCache
	tagged := c.Tags("incidents", "sev1")
	_ = tagged.Set(ctx, "inc:901", "Database Latency", time.Minute)
	_ = tagged.Set(ctx, "inc:902", "Packet Loss", time.Minute)

	flushed, err := c.Tags("sev1").Flush(ctx)
	if err != nil || flushed != 2 {
		t.Fatalf("TaggedCache.Flush(sev1) = %d, err=%v; want 2", flushed, err)
	}
	if _, ok, _ := c.Get(ctx, "inc:901"); ok {
		t.Fatal("inc:901 should have been evicted by O(1) tag flush")
	}
}

type cachedProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

func TestRawGoCachePillar2GenericsStaleWhileRevalidateAndFluentOps(t *testing.T) {
	ctx := context.Background()
	c := cache.New(1024)
	defer c.Close()

	// 1. Type-safe generics & TypedCache[T]
	profiles := cache.NewTyped[cachedProfile](c, "profile:")
	prof, err := profiles.Remember(ctx, "u-1", time.Minute, func(ctx context.Context) (cachedProfile, error) {
		return cachedProfile{ID: "u-1", Name: "Ada Lovelace", Role: "admin"}, nil
	}, "profiles")
	if err != nil || prof.Name != "Ada Lovelace" {
		t.Fatalf("profiles.Remember = %+v, err=%v", prof, err)
	}
	gotProf, ok, err := profiles.Get(ctx, "u-1")
	if err != nil || !ok || gotProf.Role != "admin" {
		t.Fatalf("profiles.Get = %+v, ok=%v, err=%v", gotProf, ok, err)
	}

	// 2. Stale-While-Revalidate (RememberTypedSWR)
	var version atomic.Int32
	loader := func(ctx context.Context) (string, error) {
		v := version.Add(1)
		return fmt.Sprintf("snapshot-v%d", v), nil
	}

	// Initial call populates v1 with freshTTL=30ms, staleTTL=250ms
	v1, err := cache.RememberTypedSWR[string](ctx, c, "swr:metrics", 30*time.Millisecond, 250*time.Millisecond, loader)
	if err != nil || v1 != "snapshot-v1" {
		t.Fatalf("initial RememberTypedSWR = %q, err=%v", v1, err)
	}

	// Wait until freshTTL has expired (45ms > 30ms), but still within staleTTL (280ms total)
	time.Sleep(45 * time.Millisecond)

	// Calling RememberTypedSWR must return stale "snapshot-v1" immediately AND trigger async background refresh to v2
	staleServed, err := cache.RememberTypedSWR[string](ctx, c, "swr:metrics", 30*time.Millisecond, 250*time.Millisecond, loader)
	if err != nil || staleServed != "snapshot-v1" {
		t.Fatalf("stale call RememberTypedSWR = %q, want snapshot-v1", staleServed)
	}
	if c.Stats().StaleHits < 1 {
		t.Fatalf("expected StaleHits >= 1, got %+v", c.Stats())
	}

	// Wait briefly for the background revalidation goroutine to finish updating the key to snapshot-v2
	time.Sleep(20 * time.Millisecond)
	refreshed, ok, err := cache.GetTyped[string](ctx, c, "swr:metrics")
	if err != nil || !ok || refreshed != "snapshot-v2" {
		t.Fatalf("after background SWR refresh GetTyped = %q, ok=%v, err=%v; want snapshot-v2", refreshed, ok, err)
	}

	// 3. Fluent Add (NX), Pull, Increment/Decrement, GetMany/SetMany
	added1, _ := c.Add(ctx, "once:lock", "owner-1", time.Minute)
	added2, _ := c.Add(ctx, "once:lock", "owner-2", time.Minute)
	if !added1 || added2 {
		t.Fatalf("Add NX: added1=%v, added2=%v; want true, false", added1, added2)
	}
	pulled, ok, _ := c.Pull(ctx, "once:lock")
	if !ok || pulled != "owner-1" {
		t.Fatalf("Pull = %v, ok=%v", pulled, ok)
	}
	if _, stillThere, _ := c.Get(ctx, "once:lock"); stillThere {
		t.Fatal("Pull should have deleted once:lock")
	}

	n1, _ := c.Increment(ctx, "hits:today", 5)
	n2, _ := c.Decrement(ctx, "hits:today", 2)
	if n1 != 5 || n2 != 3 {
		t.Fatalf("Increment/Decrement = %d, %d; want 5, 3", n1, n2)
	}
}

func TestRawGoCachePillar3MultiTierL1L2PromotionAndPubSubCoherence(t *testing.T) {
	ctx := context.Background()
	redisEng, err := cache.NewRedisEngine()
	if err != nil {
		t.Fatalf("NewRedisEngine: %v", err)
	}
	defer redisEng.Close()

	// Two independent application nodes with their own 64-shard L1 RAM caches backed by shared L2 RedisEngine
	nodeA := cache.NewWithOptions(cache.Options{MaxCapacity: 512, NodeID: "node-A"}).WithRedisEngine(redisEng)
	defer nodeA.Close()
	nodeB := cache.NewWithOptions(cache.Options{MaxCapacity: 512, NodeID: "node-B"}).WithRedisEngine(redisEng)
	defer nodeB.Close()

	// 1. Node A writes a tagged struct via SetTyped
	err = cache.SetTyped(ctx, nodeA, "feature:dark_mode", cachedProfile{ID: "f-1", Name: "Dark Mode", Role: "beta"}, time.Minute, "features")
	if err != nil {
		t.Fatalf("nodeA SetTyped: %v", err)
	}

	// 2. Node B has an empty L1; GetTyped fetches from L2 RedisEngine AND promotes it into Node B's L1 RAM
	feat, ok, err := cache.GetTyped[cachedProfile](ctx, nodeB, "feature:dark_mode")
	if err != nil || !ok || feat.Name != "Dark Mode" {
		t.Fatalf("nodeB GetTyped from L2 = %+v, ok=%v, err=%v", feat, ok, err)
	}
	if nodeB.Stats().L2Promotions != 1 {
		t.Fatalf("expected nodeB L2Promotions == 1, got %+v", nodeB.Stats())
	}

	// 3. Node A invalidates tag "features"; real-time Pub/Sub invalidation automatically evicts it from Node B's L1!
	_, _ = nodeA.InvalidateTag(ctx, "features")
	// Also delete from L2 or test key delete coherence
	_ = nodeA.Delete(ctx, "feature:dark_mode")

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if nodeB.Stats().CoherentEvicts >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if nodeB.Stats().CoherentEvicts < 1 {
		t.Fatalf("expected nodeB CoherentEvicts >= 1 after nodeA invalidation, got %+v", nodeB.Stats())
	}
	if _, ok, _ := cache.GetTyped[cachedProfile](ctx, nodeB, "feature:dark_mode"); ok {
		t.Fatal("expected feature:dark_mode to be evicted from nodeB L1 and L2")
	}
}

func TestRawGoCachePillar4HTTPResponseAndETagMiddleware(t *testing.T) {
	ctx := context.Background()
	c := cache.New(256)
	defer c.Close()

	var handlerCalls atomic.Int32
	baseHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := handlerCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"report":"summary","generation":%d}`, n)
	})

	cachedHandler := c.HTTPMiddleware(cache.HTTPCacheOptions{
		TTL:  time.Minute,
		Tags: []string{"http", "reports"},
	})(baseHandler)

	// 1. First GET -> MISS, computes ETag, executes handler (generation 1)
	req1 := httptest.NewRequest(http.MethodGet, "/api/reports?range=7d", nil)
	rec1 := httptest.NewRecorder()
	cachedHandler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || rec1.Header().Get("X-RawGo-Cache") != "MISS" {
		t.Fatalf("req1 status=%d, cache=%q", rec1.Code, rec1.Header().Get("X-RawGo-Cache"))
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header on cached 200 OK response")
	}

	// 2. Second GET -> HIT from L1 RAM without invoking baseHandler
	req2 := httptest.NewRequest(http.MethodGet, "/api/reports?range=7d", nil)
	rec2 := httptest.NewRecorder()
	cachedHandler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || rec2.Header().Get("X-RawGo-Cache") != "HIT" {
		t.Fatalf("req2 status=%d, cache=%q", rec2.Code, rec2.Header().Get("X-RawGo-Cache"))
	}
	if rec2.Body.String() != `{"report":"summary","generation":1}` || handlerCalls.Load() != 1 {
		t.Fatalf("req2 body=%q, handlerCalls=%d", rec2.Body.String(), handlerCalls.Load())
	}

	// 3. Third GET with matching If-None-Match -> 304 Not Modified with empty body
	req3 := httptest.NewRequest(http.MethodGet, "/api/reports?range=7d", nil)
	req3.Header.Set("If-None-Match", etag)
	rec3 := httptest.NewRecorder()
	cachedHandler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusNotModified || rec3.Body.Len() != 0 {
		t.Fatalf("req3 expected 304 Not Modified with empty body, got status=%d body=%q", rec3.Code, rec3.Body.String())
	}

	// 4. Invalidate tag "reports" -> next GET is a fresh MISS (generation 2)
	_, _ = c.InvalidateTag(ctx, "reports")
	req4 := httptest.NewRequest(http.MethodGet, "/api/reports?range=7d", nil)
	rec4 := httptest.NewRecorder()
	cachedHandler.ServeHTTP(rec4, req4)
	if rec4.Header().Get("X-RawGo-Cache") != "MISS" || rec4.Body.String() != `{"report":"summary","generation":2}` {
		t.Fatalf("req4 after tag invalidation: cache=%q body=%q", rec4.Header().Get("X-RawGo-Cache"), rec4.Body.String())
	}
}



