package cache_test

import (
	"context"
	"fmt"
	"io"
	"math"
	"math/rand"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
)

func TestCacheVersionV020(t *testing.T) {
	if cache.Version != "0.2.0" {
		t.Fatalf("expected cache.Version = %q, got %q", "0.2.0", cache.Version)
	}
}

func TestWTinyLFUSegmentCapacitiesSketchHalvingAndSLRUPromotion(t *testing.T) {
	var evicted []string
	wt := cache.NewWTinyLFUCacheWithOptions(cache.WTinyLFUOptions[string, int]{
		Capacity:         1000,
		Shards:           1,
		SampleMultiplier: 10,
		OnEvict: func(k string, _ int) {
			evicted = append(evicted, k)
		},
	})

	winCap, probCap, protCap := wt.SegmentCapacities()
	if winCap != 10 || probCap != 198 || protCap != 792 {
		t.Fatalf("expected 1%%/20%%/80%% split (10, 198, 792), got (%d, %d, %d)", winCap, probCap, protCap)
	}

	// Verify 1-bit Doorkeeper + 4-bit CMS frequency progression
	if f := wt.EstimateFrequency("alpha"); f != 0 {
		t.Fatalf("expected unseen key frequency 0, got %d", f)
	}
	wt.Set("alpha", 100)
	if f := wt.EstimateFrequency("alpha"); f != 1 {
		t.Fatalf("expected first-sight Doorkeeper frequency 1, got %d", f)
	}
	for i := 0; i < 4; i++ {
		if v, ok := wt.Get("alpha"); !ok || v != 100 {
			t.Fatalf("expected hit for alpha")
		}
	}
	if f := wt.EstimateFrequency("alpha"); f != 5 {
		t.Fatalf("expected frequency 5 after 1 Set + 4 Gets, got %d", f)
	}

	// Verify Peek does not mutate frequency
	if v, ok := wt.Peek("alpha"); !ok || v != 100 {
		t.Fatalf("Peek failed")
	}
	if f := wt.EstimateFrequency("alpha"); f != 5 {
		t.Fatalf("Peek mutated frequency: got %d", f)
	}

	// Push alpha out of Window into Probation, then hit it in Probation to promote to Protected
	for i := 0; i < 15; i++ {
		wt.Set(fmt.Sprintf("fill:%d", i), i)
	}
	if _, ok := wt.Get("alpha"); !ok {
		t.Fatalf("expected alpha to survive Window -> Probation transition")
	}
	st := wt.Stats()
	if st.Promotions < 1 || st.ProtectedEntries < 1 {
		t.Fatalf("expected Probation -> Protected promotion, got promotions=%d protected=%d", st.Promotions, st.ProtectedEntries)
	}

	// Drive total sample accesses past W = 10 * 1000 = 10,000 to verify periodic SWAR halving
	for i := 0; i < 10_000; i++ {
		wt.Set(fmt.Sprintf("scan:%d", i), i)
	}
	stAfter := wt.Stats()
	if stAfter.SketchResets < 1 {
		t.Fatalf("expected periodic CMS halving at W=10*capacity, got SketchResets=%d", stAfter.SketchResets)
	}
	if stAfter.RejectedAdmissions == 0 {
		t.Fatalf("expected cold scan admissions to be rejected by TinyLFU duel")
	}
	if len(evicted) == 0 {
		t.Fatalf("expected OnEvict callbacks to fire")
	}

	// Zero-allocation check on WTinyLFUCache.Get hit
	wt.Set("hot-zero-alloc", 42)
	allocs := testing.AllocsPerRun(100, func() {
		_, _ = wt.Get("hot-zero-alloc")
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on WTinyLFUCache.Get hit, got %v", allocs)
	}
}

// generateZipfWithScanBursts builds a deterministic workload mixing a skewed Zipf(s=1.05)
// request stream over universeSize keys with periodic one-hit-wonder cold scan bursts.
func generateZipfWithScanBursts(seed int64, totalOps, universeSize, scanInterval, scanBurstLen int) []string {
	rng := rand.New(rand.NewSource(seed))
	zipf := rand.NewZipf(rng, 1.05, 10.0, uint64(universeSize-1))

	hotKeys := make([]string, universeSize)
	for i := range hotKeys {
		hotKeys[i] = "z:" + strconv.Itoa(i)
	}

	trace := make([]string, 0, totalOps)
	scanSeq := 0
	for len(trace) < totalOps {
		step := scanInterval
		if rem := totalOps - len(trace); rem < step {
			step = rem
		}
		for i := 0; i < step; i++ {
			trace = append(trace, hotKeys[zipf.Uint64()])
		}
		for j := 0; j < scanBurstLen && len(trace) < totalOps; j++ {
			scanSeq++
			trace = append(trace, "scan:"+strconv.Itoa(scanSeq))
		}
	}
	return trace
}

func TestWTinyLFUOutperformsLRUOnZipfScanBurstWorkload(t *testing.T) {
	ctx := context.Background()
	const (
		cacheCap     = 1024
		universeSize = 8192
		warmupOps    = 30000
		evalOps      = 60000
		scanInterval = 1024
		scanBurst    = 1100 // > cacheCap scan burst wipes out plain LRU while W-TinyLFU protects working set
	)

	trace := generateZipfWithScanBursts(20261116, warmupOps+evalOps, universeSize, scanInterval, scanBurst)

	// 1. Plain PolicyLRU on *Cache
	lruCache := cache.NewWithOptions(cache.Options{
		MaxCapacity: cacheCap,
		Policy:      cache.PolicyLRU,
	})
	defer lruCache.Close()

	// 2. PolicyWTinyLFU on *Cache
	wtCache := cache.NewWithOptions(cache.Options{
		MaxCapacity: cacheCap,
		Policy:      cache.PolicyWTinyLFU,
	})
	defer wtCache.Close()

	// 3. Generic sharded WTinyLFUCache[string, int]
	wtGeneric := cache.NewWTinyLFUCache[string, int](cacheCap)

	for i := 0; i < warmupOps; i++ {
		k := trace[i]
		if _, ok, _ := lruCache.Get(ctx, k); !ok {
			_ = lruCache.Set(ctx, k, 1, 0)
		}
		if _, ok, _ := wtCache.Get(ctx, k); !ok {
			_ = wtCache.Set(ctx, k, 1, 0)
		}
		if _, ok := wtGeneric.Get(k); !ok {
			wtGeneric.Set(k, 1)
		}
	}

	var lruHits, wtHits, wtGenHits int
	for i := warmupOps; i < len(trace); i++ {
		k := trace[i]
		if _, ok, _ := lruCache.Get(ctx, k); ok {
			lruHits++
		} else {
			_ = lruCache.Set(ctx, k, 1, 0)
		}
		if _, ok, _ := wtCache.Get(ctx, k); ok {
			wtHits++
		} else {
			_ = wtCache.Set(ctx, k, 1, 0)
		}
		if _, ok := wtGeneric.Get(k); ok {
			wtGenHits++
		} else {
			wtGeneric.Set(k, 1)
		}
	}

	lruRatio := float64(lruHits) / float64(evalOps)
	wtRatio := float64(wtHits) / float64(evalOps)
	wtGenRatio := float64(wtGenHits) / float64(evalOps)
	t.Logf("Zipf(s=1.05)+ScanBurst Hit Ratios (cap=%d): PolicyLRU=%.2f%%, PolicyWTinyLFU=%.2f%%, WTinyLFUCache=%.2f%%",
		cacheCap, lruRatio*100, wtRatio*100, wtGenRatio*100)

	// Both PolicyWTinyLFU and WTinyLFUCache must substantially outperform plain PolicyLRU.
	if wtRatio < lruRatio+0.12 {
		t.Fatalf("expected PolicyWTinyLFU (%.2f%%) to beat PolicyLRU (%.2f%%) by >= 12 percentage points",
			wtRatio*100, lruRatio*100)
	}
	if wtGenRatio < lruRatio+0.12 {
		t.Fatalf("expected WTinyLFUCache (%.2f%%) to beat PolicyLRU (%.2f%%) by >= 12 percentage points",
			wtGenRatio*100, lruRatio*100)
	}

	// Verify 0 allocs/op on *Cache.Get with PolicyWTinyLFU
	_ = wtCache.Set(ctx, "pinned-bench-key", "val", 0)
	allocs := testing.AllocsPerRun(100, func() {
		_, _, _ = wtCache.Get(ctx, "pinned-bench-key")
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on PolicyWTinyLFU Cache.Get hit, got %v", allocs)
	}
}

func TestCachePolicyWTinyLFUConditionalMutationsAndConcurrency(t *testing.T) {
	ctx := context.Background()
	c := cache.NewWithOptions(cache.Options{
		MaxCapacity: 256,
		Policy:      cache.PolicyWTinyLFU,
	})
	defer c.Close()

	added, err := c.Add(ctx, "k1", "v1", time.Minute, "tagA")
	if err != nil || !added {
		t.Fatalf("Add failed: added=%v err=%v", added, err)
	}
	if added2, _ := c.Add(ctx, "k1", "v2", time.Minute); added2 {
		t.Fatalf("second Add on fresh key should return false")
	}

	replaced, err := c.Replace(ctx, "k1", "v2", time.Minute, "tagA")
	if err != nil || !replaced {
		t.Fatalf("Replace failed: replaced=%v err=%v", replaced, err)
	}

	meta, ok, err := c.GetWithMeta(ctx, "k1")
	if err != nil || !ok || meta.Value != "v2" {
		t.Fatalf("GetWithMeta mismatch: %+v ok=%v err=%v", meta, ok, err)
	}

	newVer, swapped, err := c.CompareAndSwap(ctx, "k1", meta.Version, "v3", time.Minute, "tagA")
	if err != nil || !swapped || newVer == meta.Version {
		t.Fatalf("CompareAndSwap failed: swapped=%v err=%v", swapped, err)
	}

	if okVal, err := c.CompareAndSwapValue(ctx, "k1", "v3", "v4", time.Minute, "tagA"); err != nil || !okVal {
		t.Fatalf("CompareAndSwapValue failed: ok=%v err=%v", okVal, err)
	}

	if n, err := c.Increment(ctx, "counter", 5); err != nil || n != 5 {
		t.Fatalf("Increment init failed: n=%d err=%v", n, err)
	}
	if n, err := c.Increment(ctx, "counter", 3); err != nil || n != 8 {
		t.Fatalf("Increment add failed: n=%d err=%v", n, err)
	}

	if removed, err := c.InvalidateTag(ctx, "tagA"); err != nil || removed != 1 {
		t.Fatalf("InvalidateTag failed: removed=%d err=%v", removed, err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				k := fmt.Sprintf("conc:%d:%d", id, i%64)
				_ = c.Set(ctx, k, i, time.Minute)
				_, _, _ = c.Get(ctx, k)
			}
		}(g)
	}
	wg.Wait()
}

func TestXFetchFormulaAndZeroStampedeEarlyExpiration(t *testing.T) {
	// 1. Deterministic mathematical verification of now - delta * beta * ln(u) >= expiresAt
	baseNow := int64(1_700_000_000_000_000_000)
	delta := int64(10 * time.Millisecond) // 10ms compute cost
	expiresAt := baseNow + int64(20*time.Millisecond)

	// At u = 1.0, ln(1) = 0 -> never recomputes before hard expiry
	if cache.ShouldXFetchRecompute(baseNow, expiresAt, delta, 1.0, 1.0) {
		t.Fatalf("ShouldXFetchRecompute must be false when u=1.0 and entry is unexpired")
	}
	// At u = exp(-2.5) ~ 0.082085, -10ms * 1.0 * (-2.5) = 25ms >= 20ms remaining -> triggers early recompute!
	if !cache.ShouldXFetchRecompute(baseNow, expiresAt, delta, 1.0, math.Exp(-2.5)) {
		t.Fatalf("ShouldXFetchRecompute must be true when -delta*beta*ln(u) >= remaining TTL")
	}
	// At u = exp(-1.5) ~ 0.22313, -10ms * 1.0 * (-1.5) = 15ms < 20ms remaining -> false with beta=1.0, true with beta=2.0!
	if cache.ShouldXFetchRecompute(baseNow, expiresAt, delta, 1.0, math.Exp(-1.5)) {
		t.Fatalf("ShouldXFetchRecompute must be false when 15ms < 20ms")
	}
	if !cache.ShouldXFetchRecompute(baseNow, expiresAt, delta, 2.0, math.Exp(-1.5)) {
		t.Fatalf("ShouldXFetchRecompute must be true when beta=2.0 scales lead to 30ms >= 20ms")
	}

	// 2. End-to-end concurrent stampede prevention across multiple TTL windows
	ctx := context.Background()
	c := cache.NewWithOptions(cache.Options{
		MaxCapacity: 512,
		Policy:      cache.PolicyWTinyLFU,
	})
	defer c.Close()

	var loaderCalls atomic.Int64
	var activeLoaders atomic.Int32
	var maxConcurrentLoaders atomic.Int32

	loader := func(_ context.Context) (int64, error) {
		cur := activeLoaders.Add(1)
		for {
			prev := maxConcurrentLoaders.Load()
			if cur <= prev || maxConcurrentLoaders.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(12 * time.Millisecond) // measurable delta ~12ms
		gen := loaderCalls.Add(1)
		activeLoaders.Add(-1)
		return gen, nil
	}

	// Prime initial entry (cold miss #1)
	v0, err := cache.RememberTypedXFetch[int64](ctx, c, "xfetch:hot", 55*time.Millisecond, 2.0, loader, "xf")
	if err != nil || v0 != 1 {
		t.Fatalf("initial RememberTypedXFetch failed: v=%d err=%v", v0, err)
	}

	// Hammer across ~3 TTL cycles (~165ms) with 24 concurrent readers
	stopAt := time.Now().Add(170 * time.Millisecond)
	var wg sync.WaitGroup
	var latestVal atomic.Int64
	for g := 0; g < 24; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(stopAt) {
				v, rerr := cache.RememberTypedXFetch[int64](ctx, c, "xfetch:hot", 55*time.Millisecond, 2.0, loader, "xf")
				if rerr != nil {
					t.Errorf("RememberTypedXFetch error: %v", rerr)
					return
				}
				for {
					prev := latestVal.Load()
					if v <= prev || latestVal.CompareAndSwap(prev, v) {
						break
					}
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()

	st := c.Stats()
	if latestVal.Load() < 3 {
		t.Fatalf("expected XFetch to refresh entry across multiple TTL generations (>=3), got gen=%d", latestVal.Load())
	}
	if maxConcurrentLoaders.Load() != 1 {
		t.Fatalf("expected singleflight loader concurrency <= 1 (0 stampedes), got %d", maxConcurrentLoaders.Load())
	}
	if st.Misses != 1 {
		t.Fatalf("expected 0 cache-miss stampedes after initial seed (Misses == 1), got Misses=%d (XFetchRefreshes=%d)",
			st.Misses, st.XFetchRefreshes)
	}
	if st.XFetchRefreshes < 2 {
		t.Fatalf("expected >= 2 proactive XFetch refreshes, got %d", st.XFetchRefreshes)
	}
}

type countingL2Backend struct {
	mu      sync.RWMutex
	data    map[string]string
	getHits atomic.Int64
}

func newCountingL2Backend() *countingL2Backend {
	return &countingL2Backend{data: make(map[string]string)}
}

func (b *countingL2Backend) Get(_ context.Context, key string) (string, bool, error) {
	b.getHits.Add(1)
	b.mu.RLock()
	v, ok := b.data[key]
	b.mu.RUnlock()
	return v, ok, nil
}

func (b *countingL2Backend) PTTL(_ context.Context, key string) (time.Duration, error) {
	b.mu.RLock()
	_, ok := b.data[key]
	b.mu.RUnlock()
	if !ok {
		return -2 * time.Second, nil
	}
	return time.Minute, nil
}

func (b *countingL2Backend) Set(_ context.Context, key, value string, _ time.Duration) error {
	b.mu.Lock()
	b.data[key] = value
	b.mu.Unlock()
	return nil
}

func (b *countingL2Backend) Del(_ context.Context, keys ...string) (int64, error) {
	b.mu.Lock()
	var n int64
	for _, k := range keys {
		if _, ok := b.data[k]; ok {
			delete(b.data, k)
			n++
		}
	}
	b.mu.Unlock()
	return n, nil
}

func (b *countingL2Backend) Publish(_ context.Context, _, _ string) error { return nil }
func (b *countingL2Backend) Subscribe(_ context.Context, _ string, _ func(string)) (io.Closer, error) {
	return nopCloserTest{}, nil
}

type nopCloserTest struct{}

func (nopCloserTest) Close() error { return nil }

func TestCuckooFilterZeroAllocLookupDeletionsAndL2ShortCircuit(t *testing.T) {
	const itemCount = 3500
	cf := cache.NewCuckooFilter(itemCount)

	keys := make([][]byte, itemCount)
	strKeys := make([]string, itemCount)
	for i := 0; i < itemCount; i++ {
		s := fmt.Sprintf("cuckoo:item:%06d", i)
		strKeys[i] = s
		keys[i] = []byte(s)
		if !cf.Insert(keys[i]) {
			t.Fatalf("Insert failed at item %d (loadFactor=%.3f)", i, cf.LoadFactor())
		}
	}

	if cf.Count() != itemCount {
		t.Fatalf("expected Count()=%d, got %d", itemCount, cf.Count())
	}
	if lf := cf.LoadFactor(); lf <= 0 || lf > 1.0 {
		t.Fatalf("unexpected LoadFactor()=%f", lf)
	}

	// Zero false negatives across both Lookup([]byte) and LookupString(string)
	for i := 0; i < itemCount; i++ {
		if !cf.Lookup(keys[i]) {
			t.Fatalf("false negative on Lookup(%q)", strKeys[i])
		}
		if !cf.LookupString(strKeys[i]) {
			t.Fatalf("false negative on LookupString(%q)", strKeys[i])
		}
	}

	// Verify false positive rate is bounded well below 0.5% (theoretical ~0.012% for 4-slot 16-bit tags)
	falsePos := 0
	const probes = 10000
	for i := 0; i < probes; i++ {
		if cf.LookupString(fmt.Sprintf("absent:probe:%06d", i)) {
			falsePos++
		}
	}
	fpRate := float64(falsePos) / float64(probes)
	if fpRate > 0.005 {
		t.Fatalf("excessive false positive rate: %.4f (%d/%d)", fpRate, falsePos, probes)
	}

	// Verify 0 B/op, 0 allocs/op on Lookup and LookupString
	sampleBytes := keys[0]
	sampleStr := strKeys[0]
	if allocs := testing.AllocsPerRun(100, func() { _ = cf.Lookup(sampleBytes) }); allocs != 0 {
		t.Fatalf("expected 0 allocs/op for CuckooFilter.Lookup, got %v", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = cf.LookupString(sampleStr) }); allocs != 0 {
		t.Fatalf("expected 0 allocs/op for CuckooFilter.LookupString, got %v", allocs)
	}

	// Delete half the items and verify remaining half still has 0% false negatives
	for i := 0; i < itemCount/2; i++ {
		if !cf.Delete(keys[i]) {
			t.Fatalf("Delete failed for inserted key %d", i)
		}
	}
	if cf.Count() != itemCount-itemCount/2 {
		t.Fatalf("unexpected Count() after deletes: %d", cf.Count())
	}
	for i := itemCount / 2; i < itemCount; i++ {
		if !cf.LookupString(strKeys[i]) {
			t.Fatalf("false negative after peer deletions for key %q", strKeys[i])
		}
	}

	// Verify integration with *Cache: AttachCuckooFilter + CheckNegativeCuckoo short-circuits L2 misses
	ctx := context.Background()
	l2 := newCountingL2Backend()
	l2Filter := cache.NewCuckooFilter(1024)
	for i := 0; i < 50; i++ {
		k := fmt.Sprintf("l2:valid:%d", i)
		_ = l2.Set(ctx, k, fmt.Sprintf("val-%d", i), time.Minute)
		l2Filter.InsertString(k)
	}

	c := cache.New(256).WithDistributedBackend(l2).AttachCuckooFilter(l2Filter)
	defer c.Close()

	if !c.CheckNegativeCuckoo("definitely:missing:key") {
		t.Fatalf("expected CheckNegativeCuckoo=true for absent key")
	}
	if c.CheckNegativeCuckoo("l2:valid:0") {
		t.Fatalf("expected CheckNegativeCuckoo=false for registered L2 key")
	}

	// Query 1000 nonexistent keys: L2 backend should be spared almost 100% of lookups
	for i := 0; i < 1000; i++ {
		val, found, err := c.Get(ctx, fmt.Sprintf("attacker:miss:%d", i))
		if err != nil || found || val != nil {
			t.Fatalf("unexpected hit on missing key")
		}
	}
	if l2.getHits.Load() > 5 {
		t.Fatalf("expected Cuckoo filter to short-circuit >=99.5%% of L2 misses, but L2 saw %d Get calls", l2.getHits.Load())
	}
	if c.Stats().CuckooShortCircuits < 995 {
		t.Fatalf("expected CuckooShortCircuits >= 995, got %d", c.Stats().CuckooShortCircuits)
	}

	// Valid L2 key still promotes cleanly to L1!
	got, found, err := c.Get(ctx, "l2:valid:7")
	if err != nil || !found || got != "val-7" {
		t.Fatalf("expected L2 promotion for valid key, got=%v found=%v err=%v", got, found, err)
	}
}

// ============================================================================
// Track 3 Part A Benchmarks
// ============================================================================

func BenchmarkWTinyLFUCacheGetHit(b *testing.B) {
	wt := cache.NewWTinyLFUCache[string, string](4096)
	wt.Set("hot:wtlfu", "value")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = wt.Get("hot:wtlfu")
	}
}

func BenchmarkCachePolicyWTinyLFUGetHit(b *testing.B) {
	c := cache.NewWithOptions(cache.Options{
		MaxCapacity: 4096,
		Policy:      cache.PolicyWTinyLFU,
	})
	defer c.Close()
	ctx := context.Background()
	_ = c.Set(ctx, "hot:wtlfu", "value", 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = c.Get(ctx, "hot:wtlfu")
	}
}

func BenchmarkZipfScanBurstWTinyLFU(b *testing.B) {
	trace := generateZipfWithScanBursts(99, 32768, 8192, 1024, 1100)
	wt := cache.NewWTinyLFUCache[string, int](1024)
	for i := 0; i < 16384; i++ {
		k := trace[i]
		if _, ok := wt.Get(k); !ok {
			wt.Set(k, i)
		}
	}
	var hits int
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := trace[i&32767]
		if _, ok := wt.Get(k); ok {
			hits++
		} else {
			wt.Set(k, i)
		}
	}
	if b.N > 0 {
		b.ReportMetric(float64(hits)*100.0/float64(b.N), "hit_%")
	}
}

func BenchmarkZipfScanBurstPolicyWTinyLFU(b *testing.B) {
	ctx := context.Background()
	trace := generateZipfWithScanBursts(99, 32768, 8192, 1024, 1100)
	c := cache.NewWithOptions(cache.Options{
		MaxCapacity: 1024,
		Policy:      cache.PolicyWTinyLFU,
	})
	defer c.Close()
	for i := 0; i < 16384; i++ {
		k := trace[i]
		if _, ok, _ := c.Get(ctx, k); !ok {
			_ = c.Set(ctx, k, i, 0)
		}
	}
	var hits int
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := trace[i&32767]
		if _, ok, _ := c.Get(ctx, k); ok {
			hits++
		} else {
			_ = c.Set(ctx, k, i, 0)
		}
	}
	if b.N > 0 {
		b.ReportMetric(float64(hits)*100.0/float64(b.N), "hit_%")
	}
}

func BenchmarkZipfScanBurstLRU(b *testing.B) {
	ctx := context.Background()
	trace := generateZipfWithScanBursts(99, 32768, 8192, 1024, 1100)
	c := cache.NewWithOptions(cache.Options{
		MaxCapacity: 1024,
		Policy:      cache.PolicyLRU,
	})
	defer c.Close()
	for i := 0; i < 16384; i++ {
		k := trace[i]
		if _, ok, _ := c.Get(ctx, k); !ok {
			_ = c.Set(ctx, k, i, 0)
		}
	}
	var hits int
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := trace[i&32767]
		if _, ok, _ := c.Get(ctx, k); ok {
			hits++
		} else {
			_ = c.Set(ctx, k, i, 0)
		}
	}
	if b.N > 0 {
		b.ReportMetric(float64(hits)*100.0/float64(b.N), "hit_%")
	}
}

func BenchmarkRememberXFetchHit(b *testing.B) {
	ctx := context.Background()
	c := cache.New(4096)
	defer c.Close()
	loader := func(context.Context) (string, error) {
		return "xfetch-val", nil
	}
	_, _ = cache.RememberTypedXFetch[string](ctx, c, "xf:bench", time.Hour, 1.0, loader)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = cache.RememberTypedXFetch[string](ctx, c, "xf:bench", time.Hour, 1.0, loader)
	}
}

func BenchmarkCuckooFilterLookup(b *testing.B) {
	cf := cache.NewCuckooFilter(8192)
	key := []byte("user:session:bench:42")
	cf.Insert(key)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cf.Lookup(key)
	}
}

func BenchmarkCuckooFilterLookupString(b *testing.B) {
	cf := cache.NewCuckooFilter(8192)
	const key = "user:session:bench:42"
	cf.InsertString(key)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cf.LookupString(key)
	}
}

func BenchmarkCuckooFilterInsert(b *testing.B) {
	cf := cache.NewCuckooFilter(65536)
	var keys [4096][]byte
	for i := range keys {
		keys[i] = []byte(fmt.Sprintf("cf:ins:%d", i))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i&4095 == 0 && i > 0 {
			cf.Reset()
		}
		_ = cf.Insert(keys[i&4095])
	}
}
