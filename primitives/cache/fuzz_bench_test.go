package cache_test

import (
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cache"
)

func FuzzEnvelopeCodecCompressionAndEncryption(f *testing.F) {
	f.Add("user:1", "hello-world", "tag1")
	f.Add("doc:large", "rawgo-cache-zero-dependency-compression-payload-rawgo-cache-zero-dependency", "docs")
	f.Add("bad\x00key", "val", "")

	encKey := []byte("0123456789abcdef0123456789abcdef")
	f.Fuzz(func(t *testing.T, key, payload, tag string) {
		ctx := context.Background()
		eng, err := cache.NewRedisEngine()
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()

		c, err := cache.NewChecked(cache.Options{
			MaxCapacity:            64,
			MaxKeyBytes:            256,
			CompressThresholdBytes: 24,
			EncryptionKey:          encKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		c.WithRedisEngine(eng)
		defer c.Close()

		setErr := c.Set(ctx, key, payload, time.Minute, tag)
		if setErr != nil {
			return
		}

		// Read from a second node sharing L2 + EncryptionKey to fuzz full L2 decode/decrypt/decompress
		peer, _ := cache.NewChecked(cache.Options{
			MaxCapacity:            64,
			MaxKeyBytes:            256,
			CompressThresholdBytes: 24,
			EncryptionKey:          encKey,
		})
		peer.WithRedisEngine(eng)
		defer peer.Close()

		got, ok, err := peer.Get(ctx, key)
		if err != nil || !ok || got != payload {
			t.Fatalf("round-trip mismatch for key %q: got=%v ok=%v err=%v", key, got, ok, err)
		}
	})
}

func FuzzFileBackendWire(f *testing.F) {
	f.Add([]byte("RCFB1\n\x01"))
	f.Add([]byte("RCFB1\ncorrupted-record-bytes-1234567890"))
	f.Add([]byte("NOT_MAGIC"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		p := filepath.Join(t.TempDir(), "fuzz.rcdb")
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		fb, err := cache.NewFileBackend(cache.FileBackendOptions{Path: p})
		if err == nil {
			_ = fb.Close()
		}
	})
}

func FuzzNamespaceAndHTTPETagMatching(f *testing.F) {
	f.Add("tenantA", "item1", `W/"abc", "def"`)
	f.Add("::nested::", ":sub:", `*`)

	f.Fuzz(func(t *testing.T, nsPrefix, subKey, inmHeader string) {
		ctx := context.Background()
		c := cache.New(64)
		defer c.Close()

		ns := c.Namespace(nsPrefix)
		_ = ns.Set(ctx, subKey, "v", time.Minute)
		_, _, _ = ns.Get(ctx, subKey)

		mw := c.HTTPMiddleware(cache.HTTPCacheOptions{TTL: time.Minute})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("hello"))
		}))
		// Seed cache
		mw.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/fuzz", nil))
		// Probe arbitrary If-None-Match header
		req := httptest.NewRequest(http.MethodGet, "/fuzz", nil)
		req.Header.Set("If-None-Match", inmHeader)
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK && rec.Code != http.StatusNotModified {
			t.Fatalf("unexpected HTTP status %d", rec.Code)
		}
	})
}

func BenchmarkCacheGetHitNonExpiring(b *testing.B) {
	c := cache.New(4096)
	defer c.Close()
	ctx := context.Background()
	_ = c.Set(ctx, "hot:forever", "cached-value", 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = c.Get(ctx, "hot:forever")
	}
}

func BenchmarkCacheGetHitTTL(b *testing.B) {
	c := cache.New(4096)
	defer c.Close()
	ctx := context.Background()
	_ = c.Set(ctx, "hot:ttl", "cached-value", time.Minute)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = c.Get(ctx, "hot:ttl")
	}
}

func BenchmarkCacheParallelGetHit(b *testing.B) {
	c := cache.New(8192)
	defer c.Close()
	ctx := context.Background()
	var keys [256]string
	for i := 0; i < 256; i++ {
		keys[i] = fmt.Sprintf("item:%d", i)
		_ = c.Set(ctx, keys[i], "parallel-value", 0)
	}
	var seq atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		idx := int(seq.Add(1))
		for pb.Next() {
			_, _, _ = c.Get(ctx, keys[idx&255])
			idx++
		}
	})
}

func BenchmarkCacheParallelMixed80Read20Write(b *testing.B) {
	c := cache.New(8192)
	defer c.Close()
	ctx := context.Background()
	var keys [512]string
	for i := 0; i < 512; i++ {
		keys[i] = fmt.Sprintf("mix:%d", i)
		_ = c.Set(ctx, keys[i], i, time.Minute)
	}
	var seq atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		n := int(seq.Add(17))
		for pb.Next() {
			k := keys[n&511]
			if n%5 == 0 {
				_ = c.Set(ctx, k, n, time.Minute)
			} else {
				_, _, _ = c.Get(ctx, k)
			}
			n++
		}
	})
}

func BenchmarkCacheZipfHotKeyRemember(b *testing.B) {
	c := cache.New(4096)
	defer c.Close()
	ctx := context.Background()
	const keySpace = 2048
	keys := make([]string, keySpace)
	for i := range keys {
		keys[i] = fmt.Sprintf("zipf:%d", i)
	}
	loader := func(context.Context) (any, error) {
		return "computed", nil
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		rng := rand.New(rand.NewSource(time.Now().UnixNano()))
		zipf := rand.NewZipf(rng, 1.2, 1.0, keySpace-1)
		for pb.Next() {
			k := keys[zipf.Uint64()]
			_, _ = c.Remember(ctx, k, time.Minute, loader)
		}
	})
}

func BenchmarkCacheSetEvictClockTinyLFU(b *testing.B) {
	c := cache.NewWithOptions(cache.Options{
		MaxCapacity:          512,
		Policy:               cache.PolicyClockTinyLFU,
		RejectColdAdmissions: true,
	})
	defer c.Close()
	ctx := context.Background()
	keys := make([]string, 2048)
	for i := range keys {
		keys[i] = fmt.Sprintf("evict:%d", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = c.Set(ctx, keys[i&2047], i, 0)
	}
}

func BenchmarkCacheBulkGetMany64(b *testing.B) {
	c := cache.New(4096)
	defer c.Close()
	ctx := context.Background()
	keys := make([]string, 64)
	for i := range keys {
		keys[i] = fmt.Sprintf("bulk:%d", i)
		_ = c.Set(ctx, keys[i], i, time.Minute)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = c.GetMany(ctx, keys...)
	}
}

func BenchmarkCacheGzipEncryptedEnvelope(b *testing.B) {
	eng, _ := cache.NewRedisEngine()
	defer eng.Close()
	c, _ := cache.NewChecked(cache.Options{
		MaxCapacity:            1024,
		CompressThresholdBytes: 128,
		EncryptionKey:          []byte("0123456789abcdef0123456789abcdef"),
	})
	c.WithRedisEngine(eng)
	defer c.Close()
	ctx := context.Background()
	payload := "rawgo-cache-compressible-authenticated-payload-" +
		"rawgo-cache-compressible-authenticated-payload-" +
		"rawgo-cache-compressible-authenticated-payload-" +
		"rawgo-cache-compressible-authenticated-payload"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = c.Set(ctx, "sec:blob", payload, time.Minute)
	}
}

func BenchmarkPooledRESPClientGet(b *testing.B) {
	srv, err := cache.NewTestRESPServer()
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	rc := cache.NewRESPClient(srv.Addr(), "test-pass", time.Second)
	defer rc.Close()

	ctx := context.Background()
	_ = rc.Set(ctx, "bench:resp", "pooled-ok", time.Minute)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = rc.Get(ctx, "bench:resp")
	}
}

func BenchmarkFileBackendSetGet(b *testing.B) {
	p := filepath.Join(b.TempDir(), "bench.rcdb")
	fb, err := cache.NewFileBackend(cache.FileBackendOptions{Path: p, SyncWrites: false})
	if err != nil {
		b.Fatal(err)
	}
	defer fb.Close()

	ctx := context.Background()
	_ = fb.Set(ctx, "disk:hot", "persisted-value", time.Minute)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i&7 == 0 {
			_ = fb.Set(ctx, "disk:hot", "persisted-value", time.Minute)
		} else {
			_, _, _ = fb.Get(ctx, "disk:hot")
		}
	}
}
