package cache

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// plainLRUCache is a textbook strict-LRU baseline of identical capacity for ScanResistanceTest comparison.
type plainLRUNode[K comparable, V any] struct {
	key  K
	val  V
	prev *plainLRUNode[K, V]
	next *plainLRUNode[K, V]
}

type plainLRUCache[K comparable, V any] struct {
	cap   int
	items map[K]*plainLRUNode[K, V]
	list  wtLRUList[K, V]
	head  *plainLRUNode[K, V]
	tail  *plainLRUNode[K, V]
}

func newPlainLRUCache[K comparable, V any](capacity int) *plainLRUCache[K, V] {
	return &plainLRUCache[K, V]{
		cap:   capacity,
		items: make(map[K]*plainLRUNode[K, V], capacity),
	}
}

func (l *plainLRUCache[K, V]) pushFront(n *plainLRUNode[K, V]) {
	n.prev = nil
	n.next = l.head
	if l.head != nil {
		l.head.prev = n
	}
	l.head = n
	if l.tail == nil {
		l.tail = n
	}
}

func (l *plainLRUCache[K, V]) remove(n *plainLRUNode[K, V]) {
	if n.prev != nil {
		n.prev.next = n.next
	} else if l.head == n {
		l.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else if l.tail == n {
		l.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (l *plainLRUCache[K, V]) Get(key K) (V, bool) {
	var zero V
	n, ok := l.items[key]
	if !ok {
		return zero, false
	}
	if l.head != n {
		l.remove(n)
		l.pushFront(n)
	}
	return n.val, true
}

func (l *plainLRUCache[K, V]) Peek(key K) bool {
	_, ok := l.items[key]
	return ok
}

func (l *plainLRUCache[K, V]) Set(key K, val V) {
	if n, ok := l.items[key]; ok {
		n.val = val
		if l.head != n {
			l.remove(n)
			l.pushFront(n)
		}
		return
	}
	n := &plainLRUNode[K, V]{key: key, val: val}
	l.items[key] = n
	l.pushFront(n)
	if len(l.items) > l.cap && l.tail != nil {
		victim := l.tail
		l.remove(victim)
		delete(l.items, victim.key)
	}
}

func TestWTinyLFUScanResistance(t *testing.T) {
	const cacheCap = 300
	wt := NewSWRSWRWTinyLFUCache[int, int](cacheCap, SWRWTinyLFUOptions[int, int]{
		SampleWindow: 3000, // exercises periodic 0.5x SWAR aging multiple times during trace
	})
	lru := newPlainLRUCache[int, int](cacheCap)

	wCap, probCap, protCap := wt.SegmentCapacities()
	if wCap != 3 || probCap != 60 || protCap != 237 {
		t.Fatalf("expected 1%%/20%%/80%% segment split (3, 60, 237), got (%d, %d, %d)", wCap, probCap, protCap)
	}

	rng := rand.New(rand.NewSource(20261116))
	zipf := rand.NewZipf(rng, 1.18, 1.0, 4000)

	var wtZipfHits, lruZipfHits, totalZipfOps int
	scanKeyBase := 1_000_000

	// Phase 1: Warm both caches with 6,000 Zipfian accesses
	for i := 0; i < 6000; i++ {
		k := int(zipf.Uint64())
		if _, ok := wt.Get(k); !ok {
			wt.Set(k, k*10)
		}
		if _, ok := lru.Get(k); !ok {
			lru.Set(k, k*10)
		}
	}

	// Phase 2: Alternate 12 rounds of (600-key one-hit-wonder scan burst + 400 Zipfian queries)
	for round := 0; round < 12; round++ {
		// Inject a full scan burst (2x cache capacity) of cold one-hit wonders!
		for s := 0; s < 600; s++ {
			sk := scanKeyBase + round*10000 + s
			if _, ok := wt.Get(sk); !ok {
				wt.Set(sk, sk)
			}
			if _, ok := lru.Get(sk); !ok {
				lru.Set(sk, sk)
			}
		}

		// Immediately after the scan burst on round 0, verify hot top-50 keys survived in WTinyLFU
		// while plain LRU was completely wiped out by the 600-key scan!
		if round == 0 {
			wtHotRetained := 0
			lruHotRetained := 0
			for hotK := 0; hotK < 50; hotK++ {
				if _, ok := wt.Peek(hotK); ok {
					wtHotRetained++
				}
				if lru.Peek(hotK) {
					lruHotRetained++
				}
			}
			if lruHotRetained != 0 {
				t.Fatalf("expected plain LRU to retain 0/50 hot keys after 600-key scan, got %d", lruHotRetained)
			}
			if wtHotRetained < 45 {
				t.Fatalf("expected WTinyLFU to retain >= 45/50 hot Zipf keys across scan burst, got %d", wtHotRetained)
			}
		}

		// Measure Zipfian hit rate following each scan burst
		for q := 0; q < 400; q++ {
			k := int(zipf.Uint64())
			totalZipfOps++
			if _, ok := wt.Get(k); ok {
				wtZipfHits++
			} else {
				wt.Set(k, k*10)
			}
			if _, ok := lru.Get(k); ok {
				lruZipfHits++
			} else {
				lru.Set(k, k*10)
			}
		}
	}

	wtHitRate := float64(wtZipfHits) / float64(totalZipfOps)
	lruHitRate := float64(lruZipfHits) / float64(totalZipfOps)
	st := wt.Stats()

	t.Logf("ScanResistanceTest (cap=%d): WTinyLFU Zipf hitRate=%.2f%% vs PlainLRU=%.2f%% (rejectedAdmissions=%d, halvings=%d)",
		cacheCap, wtHitRate*100, lruHitRate*100, st.RejectedAdmissions, st.SketchHalvings)

	if st.SketchHalvings < 3 {
		t.Fatalf("expected periodic 0.5x sketch halvings >= 3, got %d", st.SketchHalvings)
	}
	if st.RejectedAdmissions < 3000 {
		t.Fatalf("expected TinyLFU to reject thousands of cold scan admissions, got %d", st.RejectedAdmissions)
	}
	if wtHitRate < lruHitRate+0.18 {
		t.Fatalf("expected WTinyLFU hit rate (%.3f) to exceed PlainLRU (%.3f) by >= 18 percentage points", wtHitRate, lruHitRate)
	}
}

func TestWTinyLFUTTLExpirationEvictCallbackAndGenerics(t *testing.T) {
	type tenantKey struct {
		Tenant string
		ID     int
	}

	var mu sync.Mutex
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	var evictedKeys []tenantKey

	c := NewSWRSWRWTinyLFUCache[tenantKey, string](16, SWRWTinyLFUOptions[tenantKey, string]{
		DefaultTTL: 5 * time.Second,
		Clock: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		OnEvict: func(k tenantKey, _ string) {
			mu.Lock()
			evictedKeys = append(evictedKeys, k)
			mu.Unlock()
		},
	})

	k1 := tenantKey{Tenant: "acme", ID: 1}
	k2 := tenantKey{Tenant: "acme", ID: 2}
	c.Set(k1, "alpha")
	c.SetWithTTL(k2, "beta", 2*time.Second)

	if v, ok := c.Get(k1); !ok || v != "alpha" {
		t.Fatalf("expected hit for k1, got (%q, %v)", v, ok)
	}

	mu.Lock()
	now = now.Add(3 * time.Second)
	mu.Unlock()

	if _, ok := c.Get(k2); ok {
		t.Fatalf("expected k2 (2s TTL) to be expired at t+3s")
	}
	if v, ok := c.Get(k1); !ok || v != "alpha" {
		t.Fatalf("expected k1 (5s TTL) to remain alive at t+3s, got (%q, %v)", v, ok)
	}

	if !c.Delete(k1) {
		t.Fatalf("expected Delete(k1) == true")
	}
	mu.Lock()
	evCount := len(evictedKeys)
	mu.Unlock()
	if evCount != 2 {
		t.Fatalf("expected 2 OnEvict invocations (expired k2 + deleted k1), got %d", evCount)
	}
}

func TestSingleflightGroupCoalescingCancellationPanicAndForget(t *testing.T) {
	sf := NewSingleflightGroup[string, int]()

	// 1. 64 concurrent callers coalesce into EXACTLY 1 underlying loader invocation!
	var loaderInvocations atomic.Int64
	gate := make(chan struct{})
	const numCallers = 64
	var wg sync.WaitGroup
	wg.Add(numCallers)

	errs := make([]error, numCallers)
	vals := make([]int, numCallers)
	sharedFlags := make([]bool, numCallers)

	for i := 0; i < numCallers; i++ {
		go func(idx int) {
			defer wg.Done()
			v, shared, err := sf.Do(context.Background(), "hot-key", func(ctx context.Context) (int, error) {
				loaderInvocations.Add(1)
				<-gate
				return 4242, nil
			})
			vals[idx] = v
			sharedFlags[idx] = shared
			errs[idx] = err
		}(i)
	}

	// Wait until flight is registered, then release gate
	deadline := time.Now().Add(2 * time.Second)
	for sf.InFlight() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(5 * time.Millisecond) // allow all 64 goroutines to attach
	close(gate)
	wg.Wait()

	if got := loaderInvocations.Load(); got != 1 {
		t.Fatalf("expected exactly 1 loader invocation across %d callers, got %d", numCallers, got)
	}
	for i := 0; i < numCallers; i++ {
		if errs[i] != nil || vals[i] != 4242 || !sharedFlags[i] {
			t.Fatalf("caller %d got val=%d shared=%v err=%v", i, vals[i], sharedFlags[i], errs[i])
		}
	}

	// 2. Partial context cancellation does NOT abort healthy waiters!
	slowGate := make(chan struct{})
	startedCh := make(chan struct{})
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancelShort()

	var healthyVal int
	var healthyErr error
	var wgCancel sync.WaitGroup
	wgCancel.Add(2)

	go func() {
		defer wgCancel.Done()
		_, _, err := sf.Do(shortCtx, "cancel-test", func(ldrCtx context.Context) (int, error) {
			close(startedCh)
			select {
			case <-slowGate:
				return 777, nil
			case <-ldrCtx.Done():
				return 0, ldrCtx.Err()
			}
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("expected DeadlineExceeded on cancelled caller, got %v", err)
		}
	}()

	<-startedCh
	go func() {
		defer wgCancel.Done()
		healthyVal, _, healthyErr = sf.Do(context.Background(), "cancel-test", func(ctx context.Context) (int, error) {
			return 999, nil
		})
	}()

	time.Sleep(30 * time.Millisecond) // let shortCtx expire first!
	close(slowGate)
	wgCancel.Wait()

	if healthyErr != nil || healthyVal != 777 {
		t.Fatalf("expected healthy waiter to receive 777 despite first caller cancelling, got (%d, %v)", healthyVal, healthyErr)
	}

	// 3. Panic safety: panicking loader converts to *SingleflightPanicError without hanging!
	_, _, pErr := sf.Do(context.Background(), "panic-key", func(context.Context) (int, error) {
		panic("boom inside loader")
	})
	var sfPanic *SingleflightPanicError[string]
	if !errors.As(pErr, &sfPanic) || sfPanic.Key != "panic-key" {
		t.Fatalf("expected *SingleflightPanicError, got %T (%v)", pErr, pErr)
	}

	// 4. Forget(key) detaches an in-flight call so the next caller invokes a fresh loader!
	holdFirst := make(chan struct{})
	firstStarted := make(chan struct{})
	var firstDone sync.WaitGroup
	firstDone.Add(1)
	go func() {
		defer firstDone.Done()
		_, _, _ = sf.Do(context.Background(), "forget-key", func(context.Context) (int, error) {
			close(firstStarted)
			<-holdFirst
			return 1, nil
		})
	}()
	<-firstStarted
	sf.Forget("forget-key")

	v2, _, err2 := sf.Do(context.Background(), "forget-key", func(context.Context) (int, error) {
		return 2, nil
	})
	close(holdFirst)
	firstDone.Wait()
	if err2 != nil || v2 != 2 {
		t.Fatalf("expected fresh execution returning 2 after Forget, got (%d, %v)", v2, err2)
	}
}

func TestSWRLoaderStaleWhileRevalidate(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	var loadSeq atomic.Int32
	refreshDone := make(chan struct{}, 4)

	c := NewSWRSWRWTinyLFUCache[string, int](64, SWRWTinyLFUOptions[string, int]{
		Clock: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
	})
	swr := NewSWRLoader(c, 10*time.Second, 20*time.Second, func(_ context.Context, _ string) (int, error) {
		n := int(loadSeq.Add(1) * 100)
		select {
		case refreshDone <- struct{}{}:
		default:
		}
		return n, nil
	})

	// 1. Cold miss loads 100 synchronously
	v, isStale, err := swr.Get(context.Background(), "feed")
	if err != nil || isStale || v != 100 {
		t.Fatalf("expected cold load (100, stale=false), got (%d, %v, %v)", v, isStale, err)
	}
	<-refreshDone

	// 2. Advance 15s (past 10s freshTTL, inside 10s+20s stale window): returns stale 100 immediately & refreshes to 200!
	mu.Lock()
	now = now.Add(15 * time.Second)
	mu.Unlock()

	vStale, isStale, err := swr.Get(context.Background(), "feed")
	if err != nil || !isStale || vStale != 100 {
		t.Fatalf("expected stale hit (100, stale=true), got (%d, %v, %v)", vStale, isStale, err)
	}

	select {
	case <-refreshDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background SWR refresh")
	}
	// Wait briefly for SetWithSWR after loader return
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if peekV, ok := c.Peek("feed"); ok && peekV == 200 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	vFresh, isStale, err := swr.Get(context.Background(), "feed")
	if err != nil || isStale || vFresh != 200 {
		t.Fatalf("expected refreshed fresh hit (200, stale=false), got (%d, %v, %v)", vFresh, isStale, err)
	}
}

func BenchmarkWTinyLFUGetHit(b *testing.B) {
	c := NewSWRSWRWTinyLFUCache[int, int](1024)
	for i := 0; i < 1024; i++ {
		c.Set(i, i*2)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = c.Get(i & 1023)
	}
}

func BenchmarkWTinyLFUZipfMixed(b *testing.B) {
	c := NewSWRSWRWTinyLFUCache[uint64, uint64](512)
	rng := rand.New(rand.NewSource(99))
	zipf := rand.NewZipf(rng, 1.15, 1.0, 4096)
	keys := make([]uint64, 4096)
	for i := range keys {
		keys[i] = zipf.Uint64()
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := keys[i&4095]
		if _, ok := c.Get(k); !ok {
			c.Set(k, k)
		}
	}
}

func TestCacheCLISelfTest(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("self-test --json exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true, got %s", out.String())
	}
}
