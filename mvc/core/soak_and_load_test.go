package core_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// RuntimeTelemetrySnapshot captures Go runtime/metrics GC STW histograms, heap bytes,
// OS resident memory (RSS), open file descriptors, and live goroutine count.
type RuntimeTelemetrySnapshot struct {
	CapturedAt      time.Time
	Goroutines      int
	OpenFDs         int
	CurrentRSSBytes uint64
	PeakRSSBytes    uint64
	HeapObjectsByte uint64
	TotalMemoryByte uint64
	GCCyclesTotal   uint64
	GCPauseBuckets  []float64
	GCPauseCounts   []uint64
}

// RuntimeTelemetrySummary reports the delta between two snapshots, including interpolated
// GC STW pause percentiles (p50, p95, p99, max) in microseconds.
type RuntimeTelemetrySummary struct {
	Duration        time.Duration
	GCCyclesDelta   uint64
	GCPauseP50Micro float64
	GCPauseP95Micro float64
	GCPauseP99Micro float64
	GCPauseMaxMicro float64
	HeapLiveMiB     float64
	RuntimeTotalMiB float64
	CurrentRSSMiB   float64
	PeakRSSMiB      float64
	GoroutinesStart int
	GoroutinesEnd   int
	OpenFDsStart    int
	OpenFDsEnd      int
}

// CaptureRuntimeTelemetrySnapshot samples stdlib runtime/metrics and OS rusage/FD state.
func CaptureRuntimeTelemetrySnapshot() RuntimeTelemetrySnapshot {
	samples := []metrics.Sample{
		{Name: "/gc/pauses:seconds"},
		{Name: "/gc/cycles/total:gc-cycles"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/total:bytes"},
	}
	metrics.Read(samples)

	curRSS, peakRSS, openFDs := sampleProcessMemoryAndFDs()
	snap := RuntimeTelemetrySnapshot{
		CapturedAt:      time.Now(),
		Goroutines:      runtime.NumGoroutine(),
		OpenFDs:         openFDs,
		CurrentRSSBytes: curRSS,
		PeakRSSBytes:    peakRSS,
	}

	if samples[0].Value.Kind() == metrics.KindFloat64Histogram {
		h := samples[0].Value.Float64Histogram()
		snap.GCPauseBuckets = append([]float64(nil), h.Buckets...)
		snap.GCPauseCounts = append([]uint64(nil), h.Counts...)
	}
	if samples[1].Value.Kind() == metrics.KindUint64 {
		snap.GCCyclesTotal = samples[1].Value.Uint64()
	}
	if samples[2].Value.Kind() == metrics.KindUint64 {
		snap.HeapObjectsByte = samples[2].Value.Uint64()
	}
	if samples[3].Value.Kind() == metrics.KindUint64 {
		snap.TotalMemoryByte = samples[3].Value.Uint64()
	}
	return snap
}

// DiffRuntimeTelemetry computes GC STW pause percentiles across only the GC pauses
// that occurred between before and after, alongside memory/FD/goroutine telemetry.
func DiffRuntimeTelemetry(before, after RuntimeTelemetrySnapshot) RuntimeTelemetrySummary {
	var deltaCounts []uint64
	if len(before.GCPauseCounts) == len(after.GCPauseCounts) && len(after.GCPauseCounts) > 0 {
		deltaCounts = make([]uint64, len(after.GCPauseCounts))
		for i := range after.GCPauseCounts {
			if after.GCPauseCounts[i] >= before.GCPauseCounts[i] {
				deltaCounts[i] = after.GCPauseCounts[i] - before.GCPauseCounts[i]
			}
		}
	}

	p50Sec := histogramPercentile(after.GCPauseBuckets, deltaCounts, 0.50)
	p95Sec := histogramPercentile(after.GCPauseBuckets, deltaCounts, 0.95)
	p99Sec := histogramPercentile(after.GCPauseBuckets, deltaCounts, 0.99)
	maxSec := histogramMaxNonZeroUpper(after.GCPauseBuckets, deltaCounts)

	var gcDelta uint64
	if after.GCCyclesTotal >= before.GCCyclesTotal {
		gcDelta = after.GCCyclesTotal - before.GCCyclesTotal
	}

	const mib = 1024.0 * 1024.0
	return RuntimeTelemetrySummary{
		Duration:        after.CapturedAt.Sub(before.CapturedAt),
		GCCyclesDelta:   gcDelta,
		GCPauseP50Micro: p50Sec * 1e6,
		GCPauseP95Micro: p95Sec * 1e6,
		GCPauseP99Micro: p99Sec * 1e6,
		GCPauseMaxMicro: maxSec * 1e6,
		HeapLiveMiB:     float64(after.HeapObjectsByte) / mib,
		RuntimeTotalMiB: float64(after.TotalMemoryByte) / mib,
		CurrentRSSMiB:   float64(after.CurrentRSSBytes) / mib,
		PeakRSSMiB:      float64(after.PeakRSSBytes) / mib,
		GoroutinesStart: before.Goroutines,
		GoroutinesEnd:   after.Goroutines,
		OpenFDsStart:    before.OpenFDs,
		OpenFDsEnd:      after.OpenFDs,
	}
}

func histogramPercentile(buckets []float64, counts []uint64, q float64) float64 {
	if len(counts) == 0 || len(buckets) < len(counts)+1 {
		return 0
	}
	var total uint64
	for _, c := range counts {
		total += c
	}
	if total == 0 {
		return 0
	}
	target := float64(total) * q
	var cum uint64
	for i, c := range counts {
		if c == 0 {
			continue
		}
		prev := cum
		cum += c
		if float64(cum) >= target {
			lo := buckets[i]
			hi := buckets[i+1]
			if math.IsInf(lo, -1) || lo < 0 {
				lo = 0
			}
			if math.IsInf(hi, 1) {
				return lo
			}
			frac := (target - float64(prev)) / float64(c)
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
			return lo + frac*(hi-lo)
		}
	}
	return 0
}

func histogramMaxNonZeroUpper(buckets []float64, counts []uint64) float64 {
	if len(counts) == 0 || len(buckets) < len(counts)+1 {
		return 0
	}
	for i := len(counts) - 1; i >= 0; i-- {
		if counts[i] > 0 {
			hi := buckets[i+1]
			if math.IsInf(hi, 1) {
				lo := buckets[i]
				if lo < 0 || math.IsInf(lo, -1) {
					return 0
				}
				return lo
			}
			return hi
		}
	}
	return 0
}

// SoakIntervalPoint records a periodic steady-state telemetry checkpoint during extended soak runs.
type SoakIntervalPoint struct {
	ElapsedSec  float64
	CumRequests uint64
	IntervalRPS float64
	Telemetry   RuntimeTelemetrySummary
}

// SocketLoadResult summarizes a multi-connection external-style keep-alive HTTP load run.
type SocketLoadResult struct {
	Label       string
	Concurrency int
	Protocol    string
	Duration    time.Duration
	Requests    uint64
	Errors      uint64
	ReqPerSec   float64
	LatP50Micro float64
	LatP95Micro float64
	LatP99Micro float64
	Telemetry   RuntimeTelemetrySummary
	TimeSeries  []SoakIntervalPoint
}

func runMultiClientSocketLoad(
	t testing.TB,
	label string,
	handler http.Handler,
	tlsCfg *tls.Config,
	clientTLSCfg *tls.Config,
	concurrency int,
	duration time.Duration,
	path string,
	authHeader string,
) SocketLoadResult {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	scheme := "http"
	protoLabel := "HTTP/1.1"
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
		scheme = "https"
		protoLabel = "TLS+HTTP/2"
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Serve(ln)
	}()
	defer func() {
		shCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
		<-srvDone
	}()

	tr := &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        concurrency * 2,
		MaxIdleConnsPerHost: concurrency * 2,
		MaxConnsPerHost:     concurrency * 2,
		IdleConnTimeout:     30 * time.Second,
		DisableCompression:  true,
		TLSClientConfig:     clientTLSCfg,
		ForceAttemptHTTP2:   clientTLSCfg != nil,
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   5 * time.Second,
	}
	targetURL := scheme + "://" + ln.Addr().String() + path

	// Warm up connection pool before timing & GC snapshot.
	var warmWG sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		warmWG.Add(1)
		go func() {
			defer warmWG.Done()
			req, rErr := http.NewRequest(http.MethodGet, targetURL, nil)
			if rErr != nil {
				return
			}
			if authHeader != "" {
				req.Header.Set("Authorization", authHeader)
			}
			if resp, dErr := client.Do(req); dErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
	}
	warmWG.Wait()

	runtime.GC()
	beforeSnap := CaptureRuntimeTelemetrySnapshot()

	start := time.Now()
	deadline := start.Add(duration)

	workerSamples := make([][]int64, concurrency)
	var totalReqs atomic.Uint64
	var totalErrs atomic.Uint64

	var timeSeries []SoakIntervalPoint
	stopSampler := make(chan struct{})
	samplerDone := make(chan struct{})
	if duration >= 3*time.Second {
		tickDur := duration / 4
		if tickDur < 2*time.Second {
			tickDur = 2 * time.Second
		} else if tickDur > 60*time.Second {
			tickDur = 60 * time.Second
		}
		go func() {
			defer close(samplerDone)
			ticker := time.NewTicker(tickDur)
			defer ticker.Stop()
			prevSnap := beforeSnap
			var prevReqs uint64
			for {
				select {
				case <-stopSampler:
					return
				case <-ticker.C:
					curSnap := CaptureRuntimeTelemetrySnapshot()
					curReqs := totalReqs.Load()
					dt := curSnap.CapturedAt.Sub(prevSnap.CapturedAt).Seconds()
					rps := 0.0
					if dt > 0 {
						rps = float64(curReqs-prevReqs) / dt
					}
					timeSeries = append(timeSeries, SoakIntervalPoint{
						ElapsedSec:  curSnap.CapturedAt.Sub(start).Seconds(),
						CumRequests: curReqs,
						IntervalRPS: rps,
						Telemetry:   DiffRuntimeTelemetry(prevSnap, curSnap),
					})
					prevSnap = curSnap
					prevReqs = curReqs
				}
			}
		}()
	} else {
		close(samplerDone)
	}

	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wIdx := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]int64, 0, 2048)
			var buf [256]byte
			for time.Now().Before(deadline) {
				req, rErr := http.NewRequest(http.MethodGet, targetURL, nil)
				if rErr != nil {
					totalErrs.Add(1)
					continue
				}
				if authHeader != "" {
					req.Header.Set("Authorization", authHeader)
				}
				t0 := time.Now()
				resp, dErr := client.Do(req)
				elapsedNano := time.Since(t0).Nanoseconds()
				if dErr != nil {
					totalErrs.Add(1)
					continue
				}
				for {
					_, readErr := resp.Body.Read(buf[:])
					if readErr != nil {
						break
					}
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					totalErrs.Add(1)
					continue
				}
				totalReqs.Add(1)
				if len(local) < 32768 {
					local = append(local, elapsedNano)
				}
			}
			workerSamples[wIdx] = local
		}()
	}
	wg.Wait()
	close(stopSampler)
	<-samplerDone
	elapsed := time.Since(start)
	afterSnap := CaptureRuntimeTelemetrySnapshot()

	totalSamples := 0
	for _, s := range workerSamples {
		totalSamples += len(s)
	}
	merged := make([]int64, 0, totalSamples)
	for _, s := range workerSamples {
		merged = append(merged, s...)
	}
	slices.Sort(merged)

	latPctMicro := func(q float64) float64 {
		if len(merged) == 0 {
			return 0
		}
		idx := int(float64(len(merged)-1) * q)
		if idx < 0 {
			idx = 0
		} else if idx >= len(merged) {
			idx = len(merged) - 1
		}
		return float64(merged[idx]) / 1e3
	}

	reqs := totalReqs.Load()
	rps := 0.0
	if elapsed > 0 {
		rps = float64(reqs) / elapsed.Seconds()
	}

	return SocketLoadResult{
		Label:       label,
		Concurrency: concurrency,
		Protocol:    protoLabel,
		Duration:    elapsed,
		Requests:    reqs,
		Errors:      totalErrs.Load(),
		ReqPerSec:   rps,
		LatP50Micro: latPctMicro(0.50),
		LatP95Micro: latPctMicro(0.95),
		LatP99Micro: latPctMicro(0.99),
		Telemetry:   DiffRuntimeTelemetry(beforeSnap, afterSnap),
		TimeSeries:  timeSeries,
	}
}

func generateLoopbackTLSConfigs(t testing.TB) (serverCfg *tls.Config, clientCfg *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("x509.CreateCertificate: %v", err)
	}
	cert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	pool := x509.NewCertPool()
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("x509.ParseCertificate: %v", err)
	}
	pool.AddCert(parsed)

	serverCfg = &tls.Config{
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"h2", "http/1.1"},
		MinVersion:   tls.VersionTLS13,
	}
	clientCfg = &tls.Config{
		RootCAs:    pool,
		ServerName: "127.0.0.1",
		NextProtos: []string{"h2", "http/1.1"},
		MinVersion: tls.VersionTLS13,
	}
	return serverCfg, clientCfg
}

func setupSoakSQLiteWALDB(t testing.TB, dir string) (*sql.DB, *sql.Stmt) {
	t.Helper()
	ctx := context.Background()
	dsn := filepath.Join(dir, "soak_orders.db")
	db, err := sqlite.Open(dsn)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(16)

	for _, q := range []string{
		`PRAGMA journal_mode = WAL`,
		`CREATE TABLE soak_orders (
			id INTEGER PRIMARY KEY,
			tenant_id TEXT NOT NULL,
			code TEXT NOT NULL,
			status TEXT NOT NULL,
			amount_cents INTEGER NOT NULL,
			note TEXT NOT NULL
		)`,
		`CREATE INDEX idx_soak_orders_tenant_status_code ON soak_orders(tenant_id, status, code)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			_ = db.Close()
			t.Fatalf("DDL %q: %v", q, err)
		}
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		_ = db.Close()
		t.Fatalf("BeginTx: %v", err)
	}
	ins, err := tx.PrepareContext(ctx, `INSERT INTO soak_orders(id, tenant_id, code, status, amount_cents, note) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		_ = db.Close()
		t.Fatalf("Prepare INSERT: %v", err)
	}
	for i := 0; i < 500; i++ {
		tenant := fmt.Sprintf("tenant-%02d", i%10)
		code := fmt.Sprintf("ORD-%04d", i+1)
		status := "archived"
		if (i/10)%2 == 0 {
			status = "open"
		}
		if _, err := ins.ExecContext(ctx, int64(i+1), tenant, code, status, int64((i+1)*125), "Steady-state WAL soak order record"); err != nil {
			_ = ins.Close()
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("seed %d: %v", i, err)
		}
	}
	_ = ins.Close()
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		t.Fatalf("Commit: %v", err)
	}

	selStmt, err := db.PrepareContext(ctx, `SELECT id, tenant_id, code, amount_cents FROM soak_orders WHERE tenant_id = ? AND status = ? ORDER BY code ASC LIMIT 20`)
	if err != nil {
		_ = db.Close()
		t.Fatalf("Prepare SELECT: %v", err)
	}
	return db, selStmt
}

// TestCoreMultiClientLoadAndGCSoakTelemetry executes Tier C multi-connection socket load
// (c=64 & c=128 HTTP/1.1 + TLS HTTP/2), SQLite WAL + Queue sustained soak (configurable
// via RAWGO_SOAK_DURATION, e.g. RAWGO_SOAK_DURATION=24h on Linux), and mid-flight client
// cancellation churn, verifying zero goroutine/FD leaks and reporting GC STW p99 & RSS.
func TestCoreMultiClientLoadAndGCSoakTelemetry(t *testing.T) {
	soakDur := 600 * time.Millisecond
	if rawDur := strings.TrimSpace(os.Getenv("RAWGO_SOAK_DURATION")); rawDur != "" {
		parsed, err := time.ParseDuration(rawDur)
		if err != nil {
			t.Fatalf("invalid RAWGO_SOAK_DURATION %q: %v", rawDur, err)
		}
		soakDur = parsed
	}
	legDur := 350 * time.Millisecond
	if soakDur > 2*time.Second {
		legDur = 1 * time.Second
	}

	runtime.GC()
	time.Sleep(25 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()
	_, _, baseFDs := sampleProcessMemoryAndFDs()

	tmpDir := t.TempDir()
	sqlDB, selStmt := setupSoakSQLiteWALDB(t, tmpDir)
	defer func() {
		_ = selStmt.Close()
		_ = sqlDB.Close()
	}()

	// 1. Standalone net/http + primitives/router baseline (multi-connection socket load).
	secret := []byte("soak-and-socket-load-secret-2026")
	baseSigner, err := security.NewTokenSigner(secret)
	if err != nil {
		t.Fatalf("NewTokenSigner: %v", err)
	}
	baseTok, _ := baseSigner.Sign("bench-user", time.Hour, nil)
	baseAuth := "Bearer " + baseTok

	baseRouter := router.New(router.Options{})
	baseRouter.Handle(http.MethodGet, "/api/ping", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if _, vErr := baseSigner.Verify(strings.TrimPrefix(auth, "Bearer ")); vErr != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}))

	// 2. Lean mvc/core App with typed operation, SQLite WAL Page20 endpoint, and Queue worker.
	cfg := config.New()
	cfg.Set("APP_NAME", "CoreSoakApp")
	cfg.Set("APP_SECRET", string(secret))
	cfg.Set("DATA_DIR", filepath.Join(tmpDir, "core_data"))
	cfg.Set("QUEUE_WORKERS", "4")

	app, err := core.New(core.Options{
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}

	var processedJobs atomic.Uint64
	app.Queue.Register("audit.order_read", func(_ context.Context, _ queue.Job) error {
		processedJobs.Add(1)
		return nil
	})

	core.RegisterTypedOperation(app, "ping.fast", func(_ context.Context, _ *core.App, in string) (string, error) {
		return in, nil
	})

	app.Router.Handle(http.MethodGet, "/api/ping", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, _ := core.ExecuteTypedOperation[string, string](r.Context(), app, "ping.fast", "ok")
		_ = rawhttp.JSON(w, http.StatusOK, map[string]string{"status": res})
	}))

	serveOrders := func(enqueueAudit bool) http.HandlerFunc {
		var reqSeq atomic.Uint64
		return func(w http.ResponseWriter, r *http.Request) {
			rows, qErr := selStmt.QueryContext(r.Context(), "tenant-03", "open")
			if qErr != nil {
				if r.Context().Err() != nil {
					return
				}
				http.Error(w, qErr.Error(), http.StatusInternalServerError)
				return
			}
			count := 0
			var totalCents int64
			for rows.Next() {
				var id, cents int64
				var tenant, code string
				if sErr := rows.Scan(&id, &tenant, &code, &cents); sErr != nil {
					_ = rows.Close()
					http.Error(w, sErr.Error(), http.StatusInternalServerError)
					return
				}
				count++
				totalCents += cents
			}
			_ = rows.Close()

			if enqueueAudit {
				if seq := reqSeq.Add(1); seq%16 == 0 {
					_, _ = app.Queue.Enqueue(r.Context(), queue.Job{
						Type:    "audit.order_read",
						Queue:   "default",
						Payload: map[string]string{"tenant": "tenant-03"},
					})
				}
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"count":       count,
				"total_cents": totalCents,
			})
		}
	}
	app.Router.Handle(http.MethodGet, "/api/orders/read", serveOrders(false))
	app.Router.Handle(http.MethodGet, "/api/orders", serveOrders(true))

	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}

	coreTok, err := app.TokenSigner.Sign("bench-user", time.Hour, nil)
	if err != nil {
		t.Fatalf("app.TokenSigner.Sign: %v", err)
	}
	coreAuth := "Bearer " + coreTok
	srvTLS, cliTLS := generateLoopbackTLSConfigs(t)

	var results []SocketLoadResult
	results = append(results,
		runMultiClientSocketLoad(t, "router+net/http (API Ping)", baseRouter, nil, nil, 64, legDur, "/api/ping", baseAuth),
		runMultiClientSocketLoad(t, "mvc/core (API Ping)", app.Handler(), nil, nil, 64, legDur, "/api/ping", coreAuth),
		runMultiClientSocketLoad(t, "mvc/core (API Ping)", app.Handler(), nil, nil, 128, legDur, "/api/ping", coreAuth),
		runMultiClientSocketLoad(t, "mvc/core (API Ping)", app.Handler(), nil, nil, 256, legDur, "/api/ping", coreAuth),
		runMultiClientSocketLoad(t, "mvc/core (TLS 1.3 HTTP/2 Ping)", app.Handler(), srvTLS, cliTLS, 64, legDur, "/api/ping", coreAuth),
		runMultiClientSocketLoad(t, "mvc/core + SQLite WAL Page20 (Read)", app.Handler(), nil, nil, 64, soakDur, "/api/orders/read", coreAuth),
		runMultiClientSocketLoad(t, "mvc/core + SQLite WAL Page20 + Durable Queue", app.Handler(), nil, nil, 64, soakDur, "/api/orders", coreAuth),
	)

	for _, r := range results {
		if r.Requests == 0 || r.Errors > 0 {
			t.Fatalf("%s (c=%d) failed: requests=%d errors=%d", r.Label, r.Concurrency, r.Requests, r.Errors)
		}
	}

	// 3. Fault & mid-flight context-cancellation churn wave: verify zero leaked goroutines/FDs.
	churnLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("churn net.Listen: %v", err)
	}
	churnSrv := &http.Server{Handler: app.Handler()}
	churnDone := make(chan struct{})
	go func() {
		defer close(churnDone)
		_ = churnSrv.Serve(churnLn)
	}()

	churnTr := &http.Transport{MaxIdleConnsPerHost: 32}
	churnClient := &http.Client{Transport: churnTr}
	churnURL := "http://" + churnLn.Addr().String() + "/api/orders"

	var churnWG sync.WaitGroup
	for w := 0; w < 32; w++ {
		churnWG.Add(1)
		go func(workerID int) {
			defer churnWG.Done()
			for j := 0; j < 15; j++ {
				reqCtx, cancel := context.WithTimeout(context.Background(), time.Duration((workerID+j)%5)*time.Millisecond+200*time.Microsecond)
				req, rErr := http.NewRequestWithContext(reqCtx, http.MethodGet, churnURL, nil)
				if rErr == nil {
					req.Header.Set("Authorization", coreAuth)
					if resp, dErr := churnClient.Do(req); dErr == nil {
						_, _ = io.Copy(io.Discard, resp.Body)
						_ = resp.Body.Close()
					}
				}
				cancel()
			}
		}(w)
	}
	churnWG.Wait()
	churnTr.CloseIdleConnections()

	shCtx, shCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shCancel()
	_ = churnSrv.Shutdown(shCtx)
	<-churnDone

	if err := app.Shutdown(shCtx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}
	_ = selStmt.Close()
	_ = sqlDB.Close()

	// Allow net/http loopback background readLoop/writeLoop goroutines to settle, then verify zero leaks.
	var postGoroutines, postFDs int
	for attempt := 0; attempt < 20; attempt++ {
		runtime.GC()
		time.Sleep(25 * time.Millisecond)
		postGoroutines = runtime.NumGoroutine()
		_, _, postFDs = sampleProcessMemoryAndFDs()
		if postGoroutines <= baseGoroutines+4 && (baseFDs < 0 || postFDs <= baseFDs+6) {
			break
		}
	}

	if postGoroutines > baseGoroutines+6 {
		t.Fatalf("goroutine leak detected after load + cancellation churn + Shutdown: baseline=%d post=%d", baseGoroutines, postGoroutines)
	}
	if baseFDs >= 0 && postFDs > baseFDs+8 {
		t.Fatalf("FD leak detected after load + cancellation churn + Shutdown: baseline=%d post=%d", baseFDs, postFDs)
	}

	var sb strings.Builder
	sb.WriteString("\n=== Tier C: Multi-Connection Socket Load & runtime/metrics GC/RSS Telemetry ===\n")
	sb.WriteString("| Workload | Proto | Conns | Req/sec | p50 (µs) | p95 (µs) | p99 (µs) | GC Cycles | STW p50 (µs) | STW p99 (µs) | Live Heap (MiB) | OS RSS (MiB) |\n")
	sb.WriteString("| :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, r := range results {
		fmt.Fprintf(&sb, "| %s | %s | %d | %.0f | %.0f | %.0f | %.0f | %d | %.1f | %.1f | %.2f | %.2f |\n",
			r.Label,
			r.Protocol,
			r.Concurrency,
			r.ReqPerSec,
			r.LatP50Micro,
			r.LatP95Micro,
			r.LatP99Micro,
			r.Telemetry.GCCyclesDelta,
			r.Telemetry.GCPauseP50Micro,
			r.Telemetry.GCPauseP99Micro,
			r.Telemetry.HeapLiveMiB,
			r.Telemetry.CurrentRSSMiB,
		)
	}
	for _, r := range results {
		if len(r.TimeSeries) == 0 {
			continue
		}
		fmt.Fprintf(&sb, "\n=== Periodic Soak Time-Series (%s, total=%.1fs) ===\n", r.Label, r.Duration.Seconds())
		sb.WriteString("| Elapsed (s) | Cum Reqs | Interval Req/s | GC Cycles | STW p50 (µs) | STW p99 (µs) | Live Heap (MiB) | OS RSS (MiB) | Goroutines | Open FDs |\n")
		sb.WriteString("| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
		for _, pt := range r.TimeSeries {
			fmt.Fprintf(&sb, "| %.1f | %d | %.0f | %d | %.1f | %.1f | %.2f | %.2f | %d | %d |\n",
				pt.ElapsedSec,
				pt.CumRequests,
				pt.IntervalRPS,
				pt.Telemetry.GCCyclesDelta,
				pt.Telemetry.GCPauseP50Micro,
				pt.Telemetry.GCPauseP99Micro,
				pt.Telemetry.HeapLiveMiB,
				pt.Telemetry.CurrentRSSMiB,
				pt.Telemetry.GoroutinesEnd,
				pt.Telemetry.OpenFDsEnd,
			)
		}
	}
	fmt.Fprintf(&sb, "Post-Drain Leak Check: goroutines %d -> %d | open FDs %d -> %d | queue jobs processed=%d\n",
		baseGoroutines, postGoroutines, baseFDs, postFDs, processedJobs.Load())
	t.Log(sb.String())
}
