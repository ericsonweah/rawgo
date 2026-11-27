package discovery

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// FuzzValidateAndNormalizeInstance fuzzes instance, endpoint, and metadata validation
// to ensure malformed or adversarial inputs never panic or bypass invariants.
func FuzzValidateAndNormalizeInstance(f *testing.F) {
	f.Add("default", "orders", "ord-1", "http", "http://10.0.1.10:8080", "tier", "backend")
	f.Add("prod-1", "payment_svc", "pay:node-9", "tcp", "192.168.1.50:9000", "zone", "us-east-1a")
	f.Add("", "", "", "http", "http://0.0.0.0:8080", "db_password", "secret")
	f.Add("bad/ns", "../svc", "id\x00bad", "ftp", "http://user:pass@127.0.0.1:8080?q=1#frag", "k\n", "v\r")

	limits := DefaultLimits()
	f.Fuzz(func(t *testing.T, ns, svc, id, proto, addr, metaKey, metaVal string) {
		inst := Instance{
			Namespace:  ns,
			Service:    svc,
			InstanceID: id,
			Endpoints: []Endpoint{
				{
					Name:     "default",
					Protocol: proto,
					Address:  addr,
				},
			},
			Metadata: map[string]string{
				metaKey: metaVal,
			},
		}
		norm, err := ValidateAndNormalizeInstance(inst, limits)
		if err == nil {
			if norm.Namespace == "" || norm.Service == "" || norm.InstanceID == "" || len(norm.Endpoints) == 0 {
				t.Fatalf("normalized instance missing required fields: %+v", norm)
			}
			// Mutating clone must not panic
			cp := norm.RedactedClone()
			_ = cp.Addr()
		}
	})
}

// FuzzServerControlPlaneRequests fuzzes the HTTP control plane with arbitrary JSON payloads.
func FuzzServerControlPlaneRequests(f *testing.F) {
	f.Add(`{"instance":{"namespace":"default","service":"orders","instance_id":"o-1","endpoints":[{"address":"http://10.0.0.1:8080"}]}}`)
	f.Add(`{"unknown_field":123}`)
	f.Add(`{invalid json`)
	f.Add(``)

	f.Fuzz(func(t *testing.T, rawJSON string) {
		reg, err := NewRegistry()
		if err != nil {
			t.Fatal(err)
		}
		defer reg.Shutdown(context.Background())

		srv, err := NewServer(ServerConfig{Registry: reg})
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/v1/register", "/v1/renew", "/v1/update", "/v1/deregister", "/v1/resolve"} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(rawJSON)))
			srv.ServeHTTP(rec, req)
			if rec.Code == 0 {
				t.Fatalf("expected non-zero HTTP status for %s", path)
			}
		}
	})
}

// FuzzWALRecoveryCorruptInputs fuzzes FileStore WAL recovery against arbitrary corrupt tail bytes.
func FuzzWALRecoveryCorruptInputs(f *testing.F) {
	f.Add([]byte{0x00, 0x00, 0x00, 0x10, 0x12, 0x34})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0x00, 0x00, 0x00, 0x00})
	f.Add([]byte("corrupt-wal-bytes-after-valid-record"))

	f.Fuzz(func(t *testing.T, corruptTail []byte) {
		tmpDir := t.TempDir()
		cfg := DefaultPersistenceConfig(tmpDir)
		cfg.SyncOnWrite = false
		cfg.TruncateCorruptTail = true

		fs1, err := NewFileStore(cfg)
		if err != nil {
			t.Fatal(err)
		}
		inst := testInstance("default", "svc", "id-1", "http://10.0.0.1:8080")
		inst.ExpiresAt = time.Now().UTC().Add(time.Minute)
		_ = fs1.AppendUpsert("reg-1", 1, 1, inst)
		_ = fs1.Close()

		walPath := filepath.Join(tmpDir, "wal.log")
		wf, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = wf.Write(corruptTail)
			_ = wf.Close()
		}

		fs2, err := NewFileStore(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer fs2.Close()
		_, _, _ = fs2.Recover(time.Now().UTC())
	})
}

// ============================================================================
// Benchmarks
// ============================================================================

func BenchmarkRegisterAndRenew(b *testing.B) {
	ctx := context.Background()
	reg, _ := NewRegistry()
	defer reg.Shutdown(ctx)

	inst := testInstance("default", "orders", "ord-bench-1", "http://10.0.1.10:8080")
	regRes, err := reg.Register(ctx, RegisterRequest{
		Instance: inst,
		TTL:      30 * time.Second,
		OwnerID:  "bench-owner",
	})
	if err != nil {
		b.Fatal(err)
	}
	renewReq := RenewRequest{
		Namespace:  "default",
		Service:    "orders",
		InstanceID: "ord-bench-1",
		LeaseID:    regRes.LeaseID,
		OwnerID:    "bench-owner",
		Generation: regRes.Generation,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := reg.Renew(ctx, renewReq); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkResolveCatalogSizes(b *testing.B) {
	ctx := context.Background()
	for _, size := range []int{10, 50, 200} {
		b.Run(fmt.Sprintf("Instances_%d", size), func(b *testing.B) {
			limits := DefaultLimits()
			limits.MaxInstancesPerService = size + 10
			limits.MaxPageSize = size + 10
			reg, _ := NewRegistry(RegistryConfig{Limits: limits})
			defer reg.Shutdown(ctx)

			for i := 0; i < size; i++ {
				id := fmt.Sprintf("inst-%04d", i)
				addr := fmt.Sprintf("http://10.1.%d.%d:8080", (i/250)+1, (i%250)+1)
				if _, err := reg.Register(ctx, RegisterRequest{
					Instance: testInstance("default", "catalog", id, addr),
					TTL:      time.Hour,
				}); err != nil {
					b.Fatal(err)
				}
			}

			q := ResolveQuery{
				Namespace: "default",
				Service:   "catalog",
				Zone:      "us-east-1a",
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := reg.Resolve(ctx, q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkCachingResolverHit(b *testing.B) {
	ctx := context.Background()
	reg, _ := NewRegistry()
	defer reg.Shutdown(ctx)

	if _, err := reg.Register(ctx, RegisterRequest{
		Instance: testInstance("default", "orders", "ord-1", "http://10.0.1.1:8080"),
		TTL:      time.Hour,
	}); err != nil {
		b.Fatal(err)
	}
	cacheRes, _ := NewCachingResolver(reg, CacheConfig{
		MaxEntries: 128,
		TTL:        time.Minute,
	})
	q := ResolveQuery{Namespace: "default", Service: "orders"}
	_, _ = cacheRes.Resolve(ctx, q)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cacheRes.Resolve(ctx, q); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkExpireStale(b *testing.B) {
	ctx := context.Background()
	t0 := time.Date(2026, 11, 5, 18, 0, 0, 0, time.UTC)
	clk := newManualClock(t0)

	reg, _ := NewRegistry(RegistryConfig{Clock: clk.Now})
	defer reg.Shutdown(ctx)

	for i := 0; i < 64; i++ {
		id := fmt.Sprintf("inst-%03d", i)
		addr := fmt.Sprintf("http://10.2.0.%d:8080", i+1)
		if _, err := reg.Register(ctx, RegisterRequest{
			Instance: testInstance("default", "ephemeral", id, addr),
			TTL:      30 * time.Second,
		}); err != nil {
			b.Fatal(err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reg.ExpireStale()
	}
}

func BenchmarkWatchFanOutReadWriteMix(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reg, _ := NewRegistry()
	defer reg.Shutdown(context.Background())

	regRes, err := reg.Register(ctx, RegisterRequest{
		Instance: testInstance("default", "Realtime", "rt-1", "http://10.0.8.1:8080"),
		TTL:      time.Hour,
		OwnerID:  "bench-owner",
	})
	if err != nil {
		b.Fatal(err)
	}

	// Attach 8 active watchers draining events concurrently
	for wIdx := 0; wIdx < 8; wIdx++ {
		w, err := reg.Watch(ctx, WatchQuery{Service: "realtime", EligibilityOnly: true})
		if err != nil {
			b.Fatal(err)
		}
		go func(watcher Watcher) {
			for range watcher.Events() {
			}
		}(w)
	}

	q := ResolveQuery{Service: "realtime"}
	renewReq := RenewRequest{
		Service:    "realtime",
		InstanceID: "rt-1",
		LeaseID:    regRes.LeaseID,
		OwnerID:    "bench-owner",
		Generation: regRes.Generation,
	}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		step := 0
		for pb.Next() {
			step++
			if step%10 == 0 {
				_, _ = reg.Renew(ctx, renewReq)
			} else {
				_, _ = reg.Resolve(ctx, q)
			}
		}
	})
}
