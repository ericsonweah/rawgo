package cache_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
)

func TestAtomicConditionalOperationsUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	c := cache.New(2048)
	defer c.Close()

	// 1. Concurrent Add (NX): 64 goroutines race on the same key -> exact 1 winner
	const goroutines = 64
	var addWinners atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			ok, err := c.Add(ctx, "race:add:key", fmt.Sprintf("winner-%d", id), time.Minute)
			if err != nil {
				t.Errorf("Add error: %v", err)
			}
			if ok {
				addWinners.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if addWinners.Load() != 1 {
		t.Fatalf("concurrent Add winners = %d, want exact 1", addWinners.Load())
	}

	// 2. Concurrent Increment: 64 goroutines x 100 increments -> exact 6400
	startIncr := make(chan struct{})
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startIncr
			for j := 0; j < 100; j++ {
				if _, err := c.Increment(ctx, "race:counter", 1); err != nil {
					t.Errorf("Increment error: %v", err)
				}
			}
		}()
	}
	close(startIncr)
	wg.Wait()
	gotCount, ok, err := c.Get(ctx, "race:counter")
	if err != nil || !ok || gotCount != int64(6400) {
		t.Fatalf("concurrent Increment final = %v (ok=%v, err=%v), want 6400", gotCount, ok, err)
	}

	// 3. Concurrent Pull: 64 goroutines race to claim a one-time token -> exact 1 claim
	_ = c.Set(ctx, "race:ott", "secret-token-xyz", time.Minute)
	var pullClaims atomic.Int32
	startPull := make(chan struct{})
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startPull
			v, claimed, err := c.Pull(ctx, "race:ott")
			if err != nil {
				t.Errorf("Pull error: %v", err)
			}
			if claimed {
				if v != "secret-token-xyz" {
					t.Errorf("unexpected pulled value: %v", v)
				}
				pullClaims.Add(1)
			}
		}()
	}
	close(startPull)
	wg.Wait()
	if pullClaims.Load() != 1 {
		t.Fatalf("concurrent Pull claims = %d, want exact 1", pullClaims.Load())
	}

	// 4. Replace (XX) + CompareAndSwap optimistic concurrency loop + CompareAndSwapValue
	if replaced, _ := c.Replace(ctx, "missing:xx", "v1", time.Minute); replaced {
		t.Fatal("Replace on missing key must return false")
	}
	ver0, created, err := c.CompareAndSwap(ctx, "cas:doc", 0, 0, time.Minute)
	if err != nil || !created || ver0 == 0 {
		t.Fatalf("CAS create (expectedVersion=0) = ver %d, created=%v, err=%v", ver0, created, err)
	}
	if replaced, _ := c.Replace(ctx, "cas:doc", 10, time.Minute); !replaced {
		t.Fatal("Replace on existing key must succeed")
	}

	// 16 goroutines perform optimistic GetWithMeta -> CompareAndSwap retry loop (+1 each -> 26)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				meta, ok, err := c.GetWithMeta(ctx, "cas:doc")
				if err != nil || !ok {
					t.Errorf("GetWithMeta failed: ok=%v err=%v", ok, err)
					return
				}
				cur := meta.Value.(int)
				if _, swapped, err := c.CompareAndSwap(ctx, "cas:doc", meta.Version, cur+1, time.Minute); err != nil {
					t.Errorf("CompareAndSwap err: %v", err)
					return
				} else if swapped {
					return
				}
			}
		}()
	}
	wg.Wait()
	finalMeta, ok, _ := c.GetWithMeta(ctx, "cas:doc")
	if !ok || finalMeta.Value != 26 {
		t.Fatalf("CAS loop final value = %v, want 26", finalMeta.Value)
	}

	if swapped, _ := c.CompareAndSwapValue(ctx, "cas:doc", 999, 1000, time.Minute); swapped {
		t.Fatal("CompareAndSwapValue with wrong expectedValue must return false")
	}
	if swapped, _ := c.CompareAndSwapValue(ctx, "cas:doc", 26, 100, time.Minute); !swapped {
		t.Fatal("CompareAndSwapValue with matching expectedValue must succeed")
	}
}

func TestEvictionPoliciesMemoryBudgetsAndLifecycle(t *testing.T) {
	ctx := context.Background()

	// 1. Scan-resistant PolicyClockTinyLFU with RejectColdAdmissions: hot working set survives cold scan flood
	scanCache := cache.NewWithOptions(cache.Options{
		MaxCapacity:          512,
		Policy:               cache.PolicyClockTinyLFU,
		RejectColdAdmissions: true,
	})
	defer scanCache.Close()

	for i := 0; i < 128; i++ {
		k := fmt.Sprintf("hot:%d", i)
		_ = scanCache.Set(ctx, k, "hot-val", time.Minute)
		// Build frequency reputation on the working set
		for r := 0; r < 8; r++ {
			_, _, _ = scanCache.Get(ctx, k)
		}
	}
	// Flood with 2000 single-hit cold scan keys (4x total cache capacity!)
	for i := 0; i < 2000; i++ {
		_ = scanCache.Set(ctx, fmt.Sprintf("cold:scan:%d", i), "one-hit-wonder", time.Minute)
	}
	survived := 0
	for i := 0; i < 128; i++ {
		if ok, _ := scanCache.Has(ctx, fmt.Sprintf("hot:%d", i)); ok {
			survived++
		}
	}
	if survived < 120 || scanCache.Stats().RejectedAdmissions == 0 {
		t.Fatalf("TinyLFU scan resistance: survived=%d/128, rejected=%d", survived, scanCache.Stats().RejectedAdmissions)
	}

	// 2. PolicyLRU, PolicyLFU, PolicyFIFO, PolicyRandom on single-item-per-shard or bounded caches
	for _, pol := range []cache.EvictionPolicy{cache.PolicyLRU, cache.PolicyLFU, cache.PolicyFIFO, cache.PolicyRandom} {
		pc := cache.NewWithOptions(cache.Options{MaxCapacity: 64, Policy: pol})
		for i := 0; i < 200; i++ {
			k := fmt.Sprintf("pol:%d:k:%d", pol, i)
			_ = pc.Set(ctx, k, i, time.Minute)
			if i%3 == 0 {
				_, _, _ = pc.Get(ctx, k)
			}
		}
		if pc.Stats().Entries > 64 {
			t.Fatalf("policy %v exceeded MaxCapacity 64: got %d", pol, pc.Stats().Entries)
		}
		_ = pc.Close()
	}

	// 3. MaxBytes, MaxEntryBytes, Key validation, OnEvict lock-safety, Touch/TTL/Has, CleanupInterval, and Close()
	var evictedReasons sync.Map
	var c *cache.Cache
	c = cache.NewWithOptions(cache.Options{
		MaxCapacity:     1000,
		MaxBytes:        2048,
		MaxEntryBytes:   512,
		MaxKeyBytes:     64,
		CleanupInterval: 15 * time.Millisecond,
		OnEvict: func(key string, value any, reason cache.EvictReason) {
			// Verify OnEvict runs OUTSIDE shard locks by safely calling back into c.Stats() and c.Has()
			_ = c.Stats()
			_, _ = c.Has(ctx, key)
			evictedReasons.Store(reason, true)
		},
	})

	if err := c.Set(ctx, "", "v", time.Minute); !errors.Is(err, cache.ErrInvalidKey) {
		t.Fatalf("empty key err = %v, want ErrInvalidKey", err)
	}
	if err := c.Set(ctx, "bad\x00key", "v", time.Minute); !errors.Is(err, cache.ErrInvalidKey) {
		t.Fatalf("nul key err = %v, want ErrInvalidKey", err)
	}
	if err := c.Set(ctx, strings.Repeat("k", 65), "v", time.Minute); !errors.Is(err, cache.ErrInvalidKey) {
		t.Fatalf("oversized key err = %v, want ErrInvalidKey", err)
	}
	if err := c.Set(ctx, "huge", make([]byte, 600), time.Minute); !errors.Is(err, cache.ErrEntryTooLarge) {
		t.Fatalf("oversized entry err = %v, want ErrEntryTooLarge", err)
	}

	// Trigger MaxBytes eviction
	for i := 0; i < 30; i++ {
		_ = c.Set(ctx, fmt.Sprintf("buf:%d", i), make([]byte, 128), time.Minute)
	}
	if _, seen := evictedReasons.Load(cache.EvictReasonBytes); !seen {
		t.Fatalf("expected EvictReasonBytes to be observed under MaxBytes=2048")
	}

	// TTL, Touch, and background active expiration sweep
	_ = c.Set(ctx, "short:lived", "ephemeral", 20*time.Millisecond)
	if rem, ok, _ := c.TTL(ctx, "short:lived"); !ok || rem <= 0 {
		t.Fatalf("TTL expected >0, got %v ok=%v", rem, ok)
	}
	if touched, _ := c.Touch(ctx, "short:lived", 35*time.Millisecond); !touched {
		t.Fatal("Touch on live key should succeed")
	}
	time.Sleep(65 * time.Millisecond)
	if c.Stats().ExpiredCleaned == 0 {
		t.Fatalf("expected background reaper to clean expired key, stats=%+v", c.Stats())
	}

	beforeG := runtime.NumGoroutine()
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, _, err := c.Get(ctx, "any"); !errors.Is(err, cache.ErrClosed) {
		t.Fatalf("Get after Close = %v, want ErrClosed", err)
	}
	time.Sleep(10 * time.Millisecond)
	if afterG := runtime.NumGoroutine(); afterG > beforeG+2 {
		t.Fatalf("goroutine count grew unexpectedly after Close: before=%d after=%d", beforeG, afterG)
	}
}

func TestStampedeSingleflightCancelledLeaderNegativeCacheAndRefreshAhead(t *testing.T) {
	ctx := context.Background()
	c := cache.NewWithOptions(cache.Options{
		MaxCapacity:       512,
		DefaultTTL:        80 * time.Millisecond,
		NegativeTTL:       60 * time.Millisecond,
		TTLJitterRatio:    0.1,
		RefreshAheadRatio: 0.4, // refresh when < 40% TTL remains
		DefaultLoader: func(ctx context.Context, key string) (any, error) {
			if key == "rt:missing" {
				return nil, cache.ErrNotFound
			}
			return "loaded:" + key, nil
		},
	})
	defer c.Close()

	// 1. Cancelled-leader survival: Caller 1 cancels at 10ms, Caller 2 waits 500ms on a 45ms loader
	var sfCalls atomic.Int32
	slowLoader := func(lctx context.Context) (any, error) {
		sfCalls.Add(1)
		select {
		case <-time.After(45 * time.Millisecond):
			return "survived-value", nil
		case <-lctx.Done():
			return nil, lctx.Err()
		}
	}

	ctxShort, cancelShort := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancelShort()
	ctxLong, cancelLong := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancelLong()

	type res struct {
		val any
		err error
		dur time.Duration
	}
	chShort := make(chan res, 1)
	chLong := make(chan res, 1)

	go func() {
		t0 := time.Now()
		v, err := c.Remember(ctxShort, "sf:key", time.Minute, slowLoader)
		chShort <- res{v, err, time.Since(t0)}
	}()
	time.Sleep(2 * time.Millisecond) // ensure short-timeout caller becomes leader while long caller joins
	go func() {
		t0 := time.Now()
		v, err := c.Remember(ctxLong, "sf:key", time.Minute, slowLoader)
		chLong <- res{v, err, time.Since(t0)}
	}()

	rShort := <-chShort
	rLong := <-chLong
	if !errors.Is(rShort.err, context.DeadlineExceeded) || rShort.dur > 38*time.Millisecond {
		t.Fatalf("short caller expected fast DeadlineExceeded, got err=%v dur=%v", rShort.err, rShort.dur)
	}
	if rLong.err != nil || rLong.val != "survived-value" {
		t.Fatalf("long caller expected survived-value, got val=%v err=%v", rLong.val, rLong.err)
	}
	if sfCalls.Load() != 1 {
		t.Fatalf("expected exact 1 loader execution, got %d", sfCalls.Load())
	}

	// 2. Sole waiter cancellation promptly cancels loader context
	aborted := make(chan error, 1)
	ctxAbort, cancelAbort := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancelAbort()
	_, err := c.Remember(ctxAbort, "sf:abort", time.Minute, func(lctx context.Context) (any, error) {
		<-lctx.Done()
		aborted <- lctx.Err()
		return nil, lctx.Err()
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	select {
	case lerr := <-aborted:
		if lerr == nil {
			t.Fatal("expected non-nil loader cancellation error")
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("loader context was not cancelled promptly when sole caller cancelled")
	}

	// 3. Negative caching (ErrNotFound) + Read-Through DefaultLoader
	valRT, ok, err := c.Get(ctx, "rt:item1")
	if err != nil || !ok || valRT != "loaded:rt:item1" {
		t.Fatalf("read-through Get = %v, ok=%v, err=%v", valRT, ok, err)
	}
	var negLoads atomic.Int32
	for i := 0; i < 5; i++ {
		_, nerr := c.Remember(ctx, "neg:user:999", time.Minute, func(context.Context) (any, error) {
			negLoads.Add(1)
			return nil, cache.ErrNotFound
		})
		if !errors.Is(nerr, cache.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", nerr)
		}
	}
	if negLoads.Load() != 1 || c.Stats().NegativeHits < 4 {
		t.Fatalf("negative cache expected 1 load and >=4 negative hits, got loads=%d stats=%+v", negLoads.Load(), c.Stats())
	}

	// 4. Proactive Refresh-Ahead + Bounded Warm
	var raGen atomic.Int32
	raLoader := func(context.Context) (any, error) {
		return fmt.Sprintf("gen-%d", raGen.Add(1)), nil
	}
	vGen1, _ := c.Remember(ctx, "ra:feed", 80*time.Millisecond, raLoader)
	if vGen1 != "gen-1" {
		t.Fatalf("initial Remember = %v, want gen-1", vGen1)
	}
	// Sleep past 60% of 80ms (~55ms) so <40% remains, still fresh!
	time.Sleep(55 * time.Millisecond)
	vImmediate, _ := c.Remember(ctx, "ra:feed", 80*time.Millisecond, raLoader)
	if vImmediate != "gen-1" {
		t.Fatalf("refresh-ahead hit should return gen-1 immediately, got %v", vImmediate)
	}
	time.Sleep(15 * time.Millisecond)
	vGen2, ok, _ := c.Get(ctx, "ra:feed")
	if !ok || vGen2 != "gen-2" || c.Stats().RefreshAheadRuns < 1 {
		t.Fatalf("after refresh-ahead Get = %v (ok=%v), runs=%d; want gen-2", vGen2, ok, c.Stats().RefreshAheadRuns)
	}

	warmKeys := make([]string, 24)
	for i := range warmKeys {
		warmKeys[i] = fmt.Sprintf("warm:%d", i)
	}
	if err := c.Warm(ctx, warmKeys, time.Minute, 6, func(_ context.Context, k string) (any, error) {
		return "v:" + k, nil
	}, "warmed"); err != nil {
		t.Fatalf("Warm failed: %v", err)
	}
	gotMany, err := c.GetMany(ctx, warmKeys...)
	if err != nil || len(gotMany) != 24 {
		t.Fatalf("GetMany after Warm = %d items, err=%v", len(gotMany), err)
	}
	deleted, err := c.DeleteMany(ctx, warmKeys[:10]...)
	if err != nil || deleted != 10 {
		t.Fatalf("DeleteMany = %d, err=%v; want 10", deleted, err)
	}
}

func TestFileBackendCompactionCorruptionAndSnapshots(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cache.rcdb")

	fb, err := cache.NewFileBackend(cache.FileBackendOptions{Path: dbPath, SyncWrites: true})
	if err != nil {
		t.Fatalf("NewFileBackend: %v", err)
	}

	c1 := cache.New(256).WithDistributedBackend(fb)
	if err := cache.SetTyped(ctx, c1, "acct:1", cachedProfile{ID: "1", Name: "Grace Hopper", Role: "admiral"}, 5*time.Minute, "navy"); err != nil {
		t.Fatalf("SetTyped: %v", err)
	}
	for i := 0; i < 40; i++ {
		_ = c1.Set(ctx, "churn:key", fmt.Sprintf("iteration-%d", i), time.Minute)
	}
	_ = c1.Delete(ctx, "churn:key")
	_ = c1.Close()

	infoBefore, _ := os.Stat(dbPath)
	if err := fb.Compact(); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	infoAfter, _ := os.Stat(dbPath)
	if infoAfter.Size() >= infoBefore.Size() {
		t.Fatalf("expected Compact() to shrink log from %d bytes, got %d", infoBefore.Size(), infoAfter.Size())
	}
	_ = fb.Close()

	// Reopen FileBackend in a fresh Cache instance -> L2->L1 promotion recovers typed struct + tags
	fb2, err := cache.NewFileBackend(cache.FileBackendOptions{Path: dbPath})
	if err != nil {
		t.Fatalf("reopen NewFileBackend: %v", err)
	}
	c2 := cache.New(256).WithDistributedBackend(fb2)
	prof, ok, err := cache.GetTyped[cachedProfile](ctx, c2, "acct:1")
	if err != nil || !ok || prof.Name != "Grace Hopper" {
		t.Fatalf("recovered GetTyped = %+v, ok=%v, err=%v", prof, ok, err)
	}
	if n, _ := c2.InvalidateTag(ctx, "navy"); n != 1 {
		t.Fatalf("expected tag 'navy' to be preserved across disk promotion, removed=%d", n)
	}
	_ = c2.Close()
	_ = fb2.Close()

	// Snapshot export/import with AES-256-GCM + Gzip enabled
	key := []byte("0123456789abcdef0123456789abcdef")
	defer cache.ZeroizeBytes(key)
	snapPath := filepath.Join(dir, "encrypted.snap")

	src, err := cache.NewChecked(cache.Options{
		MaxCapacity:            128,
		CompressThresholdBytes: 32,
		EncryptionKey:          key,
	})
	if err != nil {
		t.Fatalf("NewChecked: %v", err)
	}
	_ = cache.SetTyped(ctx, src, "secret:cfg", cachedProfile{ID: "s1", Name: strings.Repeat("Confidential-", 10), Role: "root"}, time.Minute, "sec")
	saved, err := src.SaveSnapshot(ctx, snapPath)
	if err != nil || saved != 1 {
		t.Fatalf("SaveSnapshot = %d, err=%v", saved, err)
	}
	_ = src.Close()

	rawSnap, _ := os.ReadFile(snapPath)
	if bytes.Contains(rawSnap, []byte("Confidential")) {
		t.Fatal("snapshot on disk leaked plaintext despite AES-256-GCM EncryptionKey")
	}

	dst, _ := cache.NewChecked(cache.Options{
		MaxCapacity:            128,
		CompressThresholdBytes: 32,
		EncryptionKey:          key,
	})
	defer dst.Close()
	loaded, err := dst.LoadSnapshot(ctx, snapPath)
	if err != nil || loaded != 1 {
		t.Fatalf("LoadSnapshot = %d, err=%v", loaded, err)
	}
	gotSec, ok, err := cache.GetTyped[cachedProfile](ctx, dst, "secret:cfg")
	if err != nil || !ok || !strings.HasPrefix(gotSec.Name, "Confidential-") {
		t.Fatalf("restored encrypted snapshot = %+v, ok=%v, err=%v", gotSec, ok, err)
	}

	// Corrupt a byte inside the record payload of dbPath -> replay detects CRC32 mismatch
	rawDB, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	rawDB[len(rawDB)-2] ^= 0xFF
	corruptPath := filepath.Join(dir, "corrupt.rcdb")
	_ = os.WriteFile(corruptPath, rawDB, 0o600)
	if _, err := cache.NewFileBackend(cache.FileBackendOptions{Path: corruptPath}); !errors.Is(err, cache.ErrIntegrityFailure) {
		t.Fatalf("expected ErrIntegrityFailure on corrupted CRC32 file, got %v", err)
	}
}

func TestCodecsCompressionZipBombAndKeyBoundAESGCMEncryption(t *testing.T) {
	ctx := context.Background()
	eng, _ := cache.NewRedisEngine()
	defer eng.Close()

	// 1. GobCodec + Gzip compression + MaxDecompressedBytes zip-bomb defense
	gobReader := cache.NewWithOptions(cache.Options{
		MaxCapacity:            128,
		Codec:                  cache.GobCodec{},
		CompressThresholdBytes: 64,
		MaxDecompressedBytes:   2048,
	}).WithRedisEngine(eng)
	defer gobReader.Close()

	gobWriter := cache.NewWithOptions(cache.Options{
		MaxCapacity:            128,
		Codec:                  cache.GobCodec{},
		CompressThresholdBytes: 64,
		MaxDecompressedBytes:   65536,
	}).WithRedisEngine(eng)
	defer gobWriter.Close()

	repetitive := strings.Repeat("rawgo-zero-dependency-cache-", 20) // 560 bytes -> compresses < 120 bytes
	if err := cache.SetTyped(ctx, gobWriter, "gob:small", cachedProfile{ID: "g1", Name: repetitive, Role: "eng"}, time.Minute); err != nil {
		t.Fatalf("gobWriter SetTyped: %v", err)
	}
	rawWire := eng.Execute(ctx, "GET", "gob:small").Str
	if len(rawWire) >= len(repetitive) {
		t.Fatalf("expected compressed wire envelope (%dB) < raw string (%dB)", len(rawWire), len(repetitive))
	}
	gotGob, ok, err := cache.GetTyped[cachedProfile](ctx, gobReader, "gob:small")
	if err != nil || !ok || gotGob.Name != repetitive {
		t.Fatalf("gobReader GetTyped = ok:%v err:%v", ok, err)
	}

	// Write payload that decompresses to 8 KiB (> gobReader's MaxDecompressedBytes=2048) -> rejected!
	bombStr := strings.Repeat("Z", 8192)
	_ = gobWriter.Set(ctx, "gob:bomb", bombStr, time.Minute)
	if _, _, err := gobReader.Get(ctx, "gob:bomb"); !errors.Is(err, cache.ErrEntryTooLarge) {
		t.Fatalf("expected ErrEntryTooLarge zip-bomb rejection, got %v", err)
	}

	// 2. AES-256-GCM key-bound AAD prevents cross-key substitution & plaintext downgrade attacks
	encKey := []byte("super-secret-32-byte-aes-gcm-key")
	if _, badErr := cache.NewChecked(cache.Options{EncryptionKey: []byte("short")}); badErr == nil {
		t.Fatal("expected error for invalid 5-byte AES key")
	}

	secNodeA, err := cache.NewChecked(cache.Options{MaxCapacity: 128, EncryptionKey: encKey, NodeID: "sec-A"})
	if err != nil {
		t.Fatalf("NewChecked: %v", err)
	}
	secNodeA.WithRedisEngine(eng)
	defer secNodeA.Close()

	secNodeB, _ := cache.NewChecked(cache.Options{MaxCapacity: 128, EncryptionKey: encKey, NodeID: "sec-B"})
	secNodeB.WithRedisEngine(eng)
	defer secNodeB.Close()

	_ = secNodeA.Set(ctx, "tenantA:token", "nuclear-launch-code-777", time.Minute)
	wireCipher := eng.Execute(ctx, "GET", "tenantA:token").Str
	if strings.Contains(wireCipher, "nuclear") {
		t.Fatal("L2 wire value leaked plaintext!")
	}
	if v, ok, err := secNodeB.Get(ctx, "tenantA:token"); err != nil || !ok || v != "nuclear-launch-code-777" {
		t.Fatalf("secNodeB legit decrypt = %v, ok=%v, err=%v", v, ok, err)
	}

	// Attack 1: Attacker with L2 Redis access copies tenantA's valid ciphertext onto tenantB's key
	eng.Execute(ctx, "SET", "tenantB:token", wireCipher)
	if _, _, err := secNodeB.Get(ctx, "tenantB:token"); !errors.Is(err, cache.ErrIntegrityFailure) {
		t.Fatalf("expected cross-key AAD substitution attack to fail with ErrIntegrityFailure, got %v", err)
	}

	// Attack 2: Attacker injects unencrypted v1 envelope into L2 while EncryptionKey is required
	eng.Execute(ctx, "SET", "tenantB:downgrade", `{"injected":true}`)
	if _, _, err := secNodeB.Get(ctx, "tenantB:downgrade"); !errors.Is(err, cache.ErrIntegrityFailure) {
		t.Fatalf("expected plaintext downgrade injection to fail with ErrIntegrityFailure, got %v", err)
	}
}

type failingBackend struct {
	fail atomic.Bool
}

func (f *failingBackend) Get(context.Context, string) (string, bool, error) {
	if f.fail.Load() {
		return "", false, errors.New("l2 network unreachable")
	}
	return "", false, nil
}
func (f *failingBackend) PTTL(context.Context, string) (time.Duration, error) { return 0, nil }
func (f *failingBackend) Set(context.Context, string, string, time.Duration) error {
	if f.fail.Load() {
		return errors.New("l2 write timeout")
	}
	return nil
}
func (f *failingBackend) Del(context.Context, ...string) (int64, error) { return 0, nil }
func (f *failingBackend) Publish(context.Context, string, string) error { return nil }
func (f *failingBackend) Subscribe(context.Context, string, func(string)) (io.Closer, error) {
	return nil, nil
}

func TestWriteBehindModesFailOpenAndHealthChecks(t *testing.T) {
	ctx := context.Background()
	eng, _ := cache.NewRedisEngine()
	defer eng.Close()

	// 1. WriteModeBehind asynchronously persists to L2 and FlushWriteBehind barriers cleanly
	wb := cache.NewWithOptions(cache.Options{
		MaxCapacity:           256,
		WriteMode:             cache.WriteModeBehind,
		WriteBehindBufferSize: 64,
		WriteBehindWorkers:    2,
	}).WithRedisEngine(eng)

	for i := 0; i < 25; i++ {
		if err := wb.Set(ctx, fmt.Sprintf("wb:%d", i), fmt.Sprintf("val-%d", i), time.Minute); err != nil {
			t.Fatalf("WriteBehind Set: %v", err)
		}
	}
	if err := wb.FlushWriteBehind(ctx); err != nil {
		t.Fatalf("FlushWriteBehind: %v", err)
	}
	if wb.Stats().WriteBehindQueued < 25 {
		t.Fatalf("expected WriteBehindQueued >= 25, got %+v", wb.Stats())
	}
	// Verify L2 received the async writes by reading from a fresh node
	reader := cache.New(64).WithRedisEngine(eng)
	defer reader.Close()
	if v, ok, err := reader.Get(ctx, "wb:24"); err != nil || !ok || v != "val-24" {
		t.Fatalf("L2 reader after FlushWriteBehind = %v, ok=%v, err=%v", v, ok, err)
	}
	_ = wb.Close()

	// 2. FailOpenL2 graceful degradation & HealthChecks
	fb := &failingBackend{}
	fb.fail.Store(true)

	degradedCache := cache.NewWithOptions(cache.Options{
		MaxCapacity: 64,
		FailOpenL2:  true,
	}).WithDistributedBackend(fb)
	defer degradedCache.Close()

	if err := degradedCache.Set(ctx, "local:survives", "ok", time.Minute); err != nil {
		t.Fatalf("FailOpenL2 Set returned error: %v", err)
	}
	if v, ok, err := degradedCache.Get(ctx, "local:survives"); err != nil || !ok || v != "ok" {
		t.Fatalf("FailOpenL2 Get = %v, ok=%v, err=%v", v, ok, err)
	}
	hs := degradedCache.CheckHealth(ctx)
	if !hs.Healthy || !hs.Degraded || hs.L2Error == "" {
		t.Fatalf("FailOpenL2 CheckHealth = %+v, expected Healthy=true Degraded=true", hs)
	}
	if err := degradedCache.HealthCheck(ctx); err != nil {
		t.Fatalf("FailOpenL2 HealthCheck should pass when degraded, got %v", err)
	}

	strictCache := cache.NewWithOptions(cache.Options{
		MaxCapacity: 64,
		FailOpenL2:  false,
	}).WithDistributedBackend(fb)
	defer strictCache.Close()
	if err := strictCache.HealthCheck(ctx); err == nil {
		t.Fatal("FailOpenL2=false HealthCheck should fail when L2 fails")
	}
}

func TestNamespacesAndHardenedHTTPMiddlewareSecurity(t *testing.T) {
	ctx := context.Background()
	c := cache.New(512)
	defer c.Close()

	// 1. Hierarchical Namespace isolation
	acme := c.Namespace("tenant:acme")
	acmeBilling := acme.Sub("billing")
	globex := c.Namespace("tenant:globex")

	_ = acme.Set(ctx, "plan", "enterprise", time.Minute)
	_ = acmeBilling.Set(ctx, "invoice:1", "$1200", time.Minute)
	_ = globex.Set(ctx, "plan", "starter", time.Minute)

	if v, ok, _ := acmeBilling.Get(ctx, "invoice:1"); !ok || v != "$1200" {
		t.Fatalf("acmeBilling.Get = %v, ok=%v", v, ok)
	}
	flushed, err := acme.Flush(ctx)
	if err != nil || flushed != 2 {
		t.Fatalf("acme.Flush = %d, err=%v; want 2", flushed, err)
	}
	if ok, _ := acmeBilling.Has(ctx, "invoice:1"); ok {
		t.Fatal("acme.Flush should have evicted nested acmeBilling keys")
	}
	if v, ok, _ := globex.Get(ctx, "plan"); !ok || v != "starter" {
		t.Fatalf("globex namespace must remain untouched by acme.Flush, got %v ok=%v", v, ok)
	}

	// 2. Hardened HTTPMiddleware: Web Cache Deception defense, MaxBodyBytes spillover, weak ETag, miss coalescing
	var upstreamHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/profile", func(w http.ResponseWriter, r *http.Request) {
		n := upstreamHits.Add(1)
		if r.URL.Query().Get("setcookie") == "1" {
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "secret"})
		}
		if r.URL.Query().Get("private") == "1" {
			w.Header().Set("Cache-Control", "private, max-age=60")
		}
		if r.URL.Query().Get("huge") == "1" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(strings.Repeat("X", 4096)))
			return
		}
		if r.URL.Query().Get("slow") == "1" {
			time.Sleep(20 * time.Millisecond)
		}
		w.Header().Add("X-Multi", "one")
		w.Header().Add("X-Multi", "two")
		_, _ = fmt.Fprintf(w, "body-gen-%d", n)
	})

	mw := c.HTTPMiddleware(cache.HTTPCacheOptions{
		TTL:          time.Minute,
		MaxBodyBytes: 1024, // 1 KiB cap to test streaming spillover
		Tags:         []string{"web"},
	})(mux)

	// (a) Request with Authorization header MUST bypass shared cache
	reqAuth := httptest.NewRequest(http.MethodGet, "/profile", nil)
	reqAuth.Header.Set("Authorization", "Bearer user-secret-jwt")
	recAuth := httptest.NewRecorder()
	mw.ServeHTTP(recAuth, reqAuth)
	if recAuth.Header().Get("X-RawGo-Cache") != "BYPASS" {
		t.Fatalf("Authorization request expected BYPASS, got %q", recAuth.Header().Get("X-RawGo-Cache"))
	}

	// (b) Request with Cookie header MUST bypass shared cache
	reqCookie := httptest.NewRequest(http.MethodGet, "/profile", nil)
	reqCookie.Header.Set("Cookie", "session_id=abc")
	recCookie := httptest.NewRecorder()
	mw.ServeHTTP(recCookie, reqCookie)
	if recCookie.Header().Get("X-RawGo-Cache") != "BYPASS" {
		t.Fatalf("Cookie request expected BYPASS, got %q", recCookie.Header().Get("X-RawGo-Cache"))
	}

	// (c) Response with Set-Cookie MUST NOT be stored in shared cache
	reqSetCookie := httptest.NewRequest(http.MethodGet, "/profile?setcookie=1", nil)
	recSetCookie1 := httptest.NewRecorder()
	mw.ServeHTTP(recSetCookie1, reqSetCookie)
	recSetCookie2 := httptest.NewRecorder()
	mw.ServeHTTP(recSetCookie2, httptest.NewRequest(http.MethodGet, "/profile?setcookie=1", nil))
	if recSetCookie2.Header().Get("X-RawGo-Cache") == "HIT" {
		t.Fatal("Set-Cookie response must NEVER be cached and replayed to other clients!")
	}

	// (d) Response with Cache-Control: private MUST NOT be cached
	mw.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/profile?private=1", nil))
	recPriv2 := httptest.NewRecorder()
	mw.ServeHTTP(recPriv2, httptest.NewRequest(http.MethodGet, "/profile?private=1", nil))
	if recPriv2.Header().Get("X-RawGo-Cache") == "HIT" {
		t.Fatal("Cache-Control: private response must NEVER be cached in shared middleware!")
	}

	// (e) Response exceeding MaxBodyBytes (4096 > 1024) streams directly without caching
	recHuge := httptest.NewRecorder()
	mw.ServeHTTP(recHuge, httptest.NewRequest(http.MethodGet, "/profile?huge=1", nil))
	if recHuge.Body.Len() != 4096 || recHuge.Header().Get("X-RawGo-Cache") != "BYPASS-LARGE" {
		t.Fatalf("oversized body len=%d header=%q", recHuge.Body.Len(), recHuge.Header().Get("X-RawGo-Cache"))
	}

	// (f) Concurrent GET stampede coalescing + MultiHeaders + RFC 9110 weak If-None-Match list
	beforeSlow := upstreamHits.Load()
	var wg sync.WaitGroup
	var etag string
	var etagMu sync.Mutex
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			mw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/profile?slow=1", nil))
			if vals := rec.Header().Values("X-Multi"); len(vals) != 2 {
				t.Errorf("expected 2 X-Multi headers, got %v", vals)
			}
			etagMu.Lock()
			if etag == "" {
				etag = rec.Header().Get("ETag")
			}
			etagMu.Unlock()
		}()
	}
	wg.Wait()
	if delta := upstreamHits.Load() - beforeSlow; delta != 1 {
		t.Fatalf("expected 16 concurrent GET misses to coalesce into 1 upstream call, got %d", delta)
	}

	// Weak ETag inside comma-separated If-None-Match list -> 304 Not Modified
	reqCond := httptest.NewRequest(http.MethodGet, "/profile?slow=1", nil)
	reqCond.Header.Set("If-None-Match", `"unrelated", W/`+etag)
	recCond := httptest.NewRecorder()
	mw.ServeHTTP(recCond, reqCond)
	if recCond.Code != http.StatusNotModified {
		t.Fatalf("weak ETag list expected 304, got %d", recCond.Code)
	}
}
