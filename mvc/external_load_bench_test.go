package mvc_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

type externalBenchRow struct {
	Target      string
	Driver      string
	Concurrency int
	Requests    int
	ReqPerSec   float64
	P50Millis   float64
	P95Millis   float64
	P99Millis   float64
}

var (
	abRPSRe = regexp.MustCompile(`Requests per second:\s+([0-9.]+)`)
	abP50Re = regexp.MustCompile(`(?m)^\s*50%\s+([0-9.]+)`)
	abP95Re = regexp.MustCompile(`(?m)^\s*95%\s+([0-9.]+)`)
	abP99Re = regexp.MustCompile(`(?m)^\s*99%\s+([0-9.]+)`)
)

func runExternalApacheBench(t *testing.T, abBin, label, urlStr, authHeader string, concurrency, totalReqs int) (externalBenchRow, bool) {
	t.Helper()
	args := []string{"-s", "5", "-k", "-c", strconv.Itoa(concurrency), "-n", strconv.Itoa(totalReqs)}
	if authHeader != "" {
		args = append(args, "-H", "Authorization: "+authHeader)
	}
	args = append(args, urlStr)

	abCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	outBytes, err := exec.CommandContext(abCtx, abBin, args...).CombinedOutput()
	out := string(outBytes)
	if err != nil {
		// On macOS ephemeral port exhaustion or ulimit caps at c=256, log and fall back gracefully.
		t.Logf("supplemental ab (%s c=%d) skipped/errored: %v (%s)", label, concurrency, err, strings.TrimSpace(out))
		return externalBenchRow{}, false
	}

	parseFloat := func(re *regexp.Regexp) float64 {
		m := re.FindStringSubmatch(out)
		if len(m) < 2 {
			return 0
		}
		v, _ := strconv.ParseFloat(m[1], 64)
		return v
	}
	rps := parseFloat(abRPSRe)
	if rps <= 0 {
		return externalBenchRow{}, false
	}
	return externalBenchRow{
		Target:      label,
		Driver:      "ab -k (HTTP/1.1)",
		Concurrency: concurrency,
		Requests:    totalReqs,
		ReqPerSec:   rps,
		P50Millis:   parseFloat(abP50Re),
		P95Millis:   parseFloat(abP95Re),
		P99Millis:   parseFloat(abP99Re),
	}, true
}

func runConcurrentH2SocketLoad(t *testing.T, label, addr, path, authHeader string, clientTLS *tls.Config, concurrency int, dur time.Duration) externalBenchRow {
	t.Helper()
	tr := &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        concurrency * 2,
		MaxIdleConnsPerHost: concurrency * 2,
		MaxConnsPerHost:     concurrency * 2,
		TLSClientConfig:     clientTLS,
		ForceAttemptHTTP2:   clientTLS != nil,
		DisableCompression:  true,
	}
	defer tr.CloseIdleConnections()
	cli := &http.Client{Transport: tr, Timeout: 5 * time.Second}

	scheme := "http"
	proto := "Go-Socket HTTP/1.1"
	if clientTLS != nil {
		scheme = "https"
		proto = "Go-Socket TLS+H2"
	}
	urlStr := scheme + "://" + addr + path

	// Warm connection pool
	var warm sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		warm.Add(1)
		go func() {
			defer warm.Done()
			req, _ := http.NewRequest(http.MethodGet, urlStr, nil)
			if authHeader != "" {
				req.Header.Set("Authorization", authHeader)
			}
			if resp, err := cli.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
	}
	warm.Wait()

	start := time.Now()
	deadline := start.Add(dur)
	var reqs atomic.Uint64
	var errs atomic.Uint64
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf [256]byte
			for time.Now().Before(deadline) {
				req, _ := http.NewRequest(http.MethodGet, urlStr, nil)
				if authHeader != "" {
					req.Header.Set("Authorization", authHeader)
				}
				resp, err := cli.Do(req)
				if err != nil {
					errs.Add(1)
					continue
				}
				for {
					if _, rErr := resp.Body.Read(buf[:]); rErr != nil {
						break
					}
				}
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					reqs.Add(1)
				} else {
					errs.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	if errs.Load() > 0 && reqs.Load() == 0 {
		t.Fatalf("%s (%s c=%d): all requests failed (errs=%d)", label, proto, concurrency, errs.Load())
	}
	n := int(reqs.Load())
	return externalBenchRow{
		Target:      label,
		Driver:      proto,
		Concurrency: concurrency,
		Requests:    n,
		ReqPerSec:   float64(n) / elapsed.Seconds(),
	}
}

func makeLoopbackTLS(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	parsed, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(parsed)

	srvTLS := &tls.Config{
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"h2", "http/1.1"},
		MinVersion:   tls.VersionTLS13,
	}
	cliTLS := &tls.Config{
		RootCAs:    pool,
		ServerName: "127.0.0.1",
		NextProtos: []string{"h2", "http/1.1"},
		MinVersion: tls.VersionTLS13,
	}
	return srvTLS, cliTLS
}

// TestExternalMultiConnectionComparison_Stdlib_Router_Unified_Core_MVC benchmarks
// Go 1.27 stdlib net/http.ServeMux, primitives/router, primitives/unified (HTTP/1.1 & TLS HTTP/2),
// mvc/core, and full mvc across c=64, c=128, and c=256 concurrent TCP connections, using both
// external OS-process ApacheBench (/usr/local/bin/ab -k, when available) and concurrent HTTP/1.1 + HTTP/2 sockets.
func TestExternalMultiConnectionComparison_Stdlib_Router_Unified_Core_MVC(t *testing.T) {
	ctx := context.Background()
	jsonBody := []byte(`{"id":"ord-42","status":"ok"}`)

	// 1. Go 1.27 stdlib net/http.ServeMux (baseline net/http pattern router floor)
	stdMux := http.NewServeMux()
	stdMux.HandleFunc("GET /api/orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		_ = r.PathValue("id")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jsonBody)
	})

	// 2. RawGo standalone primitives/router
	rawRouter := router.New(router.Options{})
	rawRouter.Get("/api/orders/:id", func(w http.ResponseWriter, r *http.Request) {
		_ = router.Param(r, "id")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jsonBody)
	})

	// 3. RawGo primitives/unified multiprotocol Server (HTTP/1.1 plaintext + TLS 1.3 HTTP/2)
	uCfg := unified.DefaultServerConfig()
	uCfg.EnableUDP = false
	uCfg.EnableWS = false
	uCfg.EnableTCP = true
	uCfg.MaxTCPConnections = 4096
	uCfg.MaxConnectionsPerIP = 4096
	uCfg.MaxPendingClassifications = 1024
	uCfg.HTTPConfig.MaxConcurrentRequests = 4096
	uCfg.HTTPConfig.MaxQueuedRequests = 2048
	uSrv, err := unified.NewServer(uCfg)
	if err != nil {
		t.Fatalf("unified.NewServer: %v", err)
	}
	uSrv.HTTP().Get("/api/orders/:id", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.Param(r, "id")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jsonBody)
	})
	if err := uSrv.Start(ctx); err != nil {
		t.Fatalf("uSrv.Start: %v", err)
	}
	defer func() {
		shCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_ = uSrv.Shutdown(shCtx)
	}()

	// Unified TLS 1.3 + HTTP/2 ALPN instance
	srvTLS, cliTLS := makeLoopbackTLS(t)
	uH2Cfg := uCfg
	uH2Cfg.TLSMode = unified.TLSModeRequired
	uH2Cfg.TLS = &unified.TLSConfig{
		Certificates: srvTLS.Certificates,
		MinVersion:   tls.VersionTLS13,
	}
	uH2Srv, err := unified.NewServer(uH2Cfg)
	if err != nil {
		t.Fatalf("unified.NewServer H2: %v", err)
	}
	uH2Srv.HTTP().Get("/api/orders/:id", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.Param(r, "id")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jsonBody)
	})
	if err := uH2Srv.Start(ctx); err != nil {
		t.Fatalf("uH2Srv.Start: %v", err)
	}
	defer func() {
		shCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_ = uH2Srv.Shutdown(shCtx)
	}()

	// 4. Lean mvc/core App
	coreCfg := config.New()
	coreCfg.Set("APP_NAME", "ExtLoadCore")
	coreCfg.Set("APP_SECRET", "ext-load-core-secret-key-2026-32b")
	coreCfg.Set("DATA_DIR", t.TempDir())
	coreApp, err := core.New(core.Options{Config: coreCfg})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = coreApp.Shutdown(ctx) }()
	core.RegisterTypedOperation(coreApp, "orders.get", func(_ context.Context, _ *core.App, id string) (string, error) {
		return id, nil
	})
	coreApp.Router.Get("/api/orders/:id", func(w http.ResponseWriter, r *http.Request) {
		_, _ = core.ExecuteTypedOperation[string, string](r.Context(), coreApp, "orders.get", router.Param(r, "id"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jsonBody)
	})
	coreTok, _ := coreApp.TokenSigner.Sign("bench-user", time.Hour, nil)
	coreAuth := "Bearer " + coreTok

	// 5. Full mvc App
	mvcCfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "ExtLoadMVC",
		"APP_SECRET": "ext-load-mvc-secret-key-2026-32byte",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	mvcApp, err := mvc.New(mvc.Options{Config: mvcCfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = mvcApp.Shutdown(ctx) }()
	mvcApp.Events.SetHistoryLimit(0)
	mvc.RegisterTypedOperation(mvcApp, "orders.get", func(_ context.Context, _ *mvc.App, id string) (string, error) {
		return id, nil
	})
	mvcApp.Router.Get("/api/orders/:id", func(w http.ResponseWriter, r *http.Request) {
		_, _ = mvc.ExecuteTypedOperation[string, string](r.Context(), mvcApp, "orders.get", router.Param(r, "id"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jsonBody)
	})
	mvcTok, _ := mvcApp.TokenSigner.Sign("bench-user", time.Hour, nil)
	mvcAuth := "Bearer " + mvcTok

	startPlainHTTP := func(h http.Handler) string {
		ln, lErr := net.Listen("tcp", "127.0.0.1:0")
		if lErr != nil {
			t.Fatalf("net.Listen: %v", lErr)
		}
		srv := &http.Server{Handler: h, IdleTimeout: 30 * time.Second}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() {
			shCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srv.Shutdown(shCtx)
		})
		return ln.Addr().String()
	}

	stdAddr := startPlainHTTP(stdMux)
	routerAddr := startPlainHTTP(rawRouter)
	unifiedAddr := uSrv.Addr()
	unifiedH2Addr := uH2Srv.Addr()
	coreAddr := startPlainHTTP(coreApp.Handler())
	mvcAddr := startPlainHTTP(mvcApp)

	concurrencies := []int{64, 128, 256}
	abReqs := 8000
	sockDur := 250 * time.Millisecond
	if strings.TrimSpace(os.Getenv("RAWGO_EXT_LOAD_FULL")) == "1" {
		abReqs = 20000
		sockDur = 500 * time.Millisecond
	}

	targets := []struct {
		label string
		addr  string
		auth  string
	}{
		{"Go 1.27 stdlib net/http.ServeMux", stdAddr, ""},
		{"RawGo primitives/router", routerAddr, ""},
		{"RawGo primitives/unified (L4+L7)", unifiedAddr, ""},
		{"RawGo mvc/core (Auth+Sec+TypedOp)", coreAddr, coreAuth},
		{"RawGo full mvc (292-prim+Trace+SLO)", mvcAddr, mvcAuth},
	}

	var rows []externalBenchRow
	abBin, abLookErr := exec.LookPath("ab")
	hasAB := abLookErr == nil

	for _, tgt := range targets {
		for _, c := range concurrencies {
			if hasAB {
				if row, ok := runExternalApacheBench(t, abBin, tgt.label, "http://"+tgt.addr+"/api/orders/ord-42", tgt.auth, c, abReqs); ok {
					rows = append(rows, row)
				}
			}
			rows = append(rows, runConcurrentH2SocketLoad(t, tgt.label, tgt.addr, "/api/orders/ord-42", tgt.auth, nil, c, sockDur))
		}
	}

	// Also test primitives/unified over TLS 1.3 + HTTP/2 at c=64, 128, 256!
	for _, c := range concurrencies {
		rows = append(rows, runConcurrentH2SocketLoad(t, "RawGo primitives/unified (TLS 1.3 H2)", unifiedH2Addr, "/api/orders/ord-42", "", cliTLS, c, sockDur))
	}

	var sb strings.Builder
	sb.WriteString("\n=== Multi-Connection External (ab -k) & Socket Load Comparison (c=64, 128, 256) ===\n")
	sb.WriteString("| Server / Framework | Load Driver | Conns | Requests | Req/sec | p50 (ms) | p95 (ms) | p99 (ms) |\n")
	sb.WriteString("| :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, r := range rows {
		p50, p95, p99 := "—", "—", "—"
		if r.P50Millis > 0 || r.P99Millis > 0 {
			p50 = fmt.Sprintf("%.1f", r.P50Millis)
			p95 = fmt.Sprintf("%.1f", r.P95Millis)
			p99 = fmt.Sprintf("%.1f", r.P99Millis)
		}
		fmt.Fprintf(&sb, "| %s | %s | %d | %d | %.0f | %s | %s | %s |\n",
			r.Target, r.Driver, r.Concurrency, r.Requests, r.ReqPerSec, p50, p95, p99)
	}
	t.Log(sb.String())
}
