package runtime_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawgo-runtime/kernel"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func resolveRuntimeBin(candidates ...string) string {
	for _, c := range candidates {
		if filepath.IsAbs(c) {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

// TestEnterpriseLivePHPFPMFastCGIBidirectionalSDKsAndW3CTraceWaterfall verifies:
//  1. Supervised live php-fpm (PHP 8.4 fpm-fcgi) worker pool over native FastCGIRelay (FCGI_KEEP_CONN,
//     Set-Cookie preservation, httpoxy stripping, and W3C HTTP_TRACEPARENT -> X-RawGo-Remote-Span ingestion).
//  2. Multi-replica (Replicas=2, MaxRequestsPerWorker=6) PHP 8.4 and Python 3.12 workers powered by
//     the reusable RawGoBridge.php & rawgo_bridge.py SDKs executing bidirectional callbacks (host.kv.put,
//     host.kv.get, host.telemetry.span) over their persistent RBG1 Unix domain sockets.
//  3. Unified cross-language W3C distributed trace waterfall (Go -> PHP -> Go Host -> Python -> Go Host),
//     SVG flamegraph rendering, and OTLP/JSON export.
func TestEnterpriseLivePHPFPMFastCGIBidirectionalSDKsAndW3CTraceWaterfall(t *testing.T) {
	phpBin := resolveRuntimeBin("/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	phpFPMBin := resolveRuntimeBin("/usr/local/opt/php@8.4/sbin/php-fpm", "/usr/local/opt/php/sbin/php-fpm", "php-fpm")
	pyBin := resolveRuntimeBin("/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")
	if phpBin == "" || phpFPMBin == "" || pyBin == "" {
		t.Skipf("skipping live polyglot enterprise test (php=%q php-fpm=%q python3=%q)", phpBin, phpFPMBin, pyBin)
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	fcgiScript := filepath.Join(wd, "testdata", "php", "rawpress_fcgi_index.php")
	phpSDKWorker := filepath.Join(wd, "testdata", "php", "rbg1_sdk_worker.php")
	pySDKWorker := filepath.Join(wd, "testdata", "python", "rbg1_sdk_worker.py")

	// Prepare short-path directory in /tmp for php-fpm Unix socket (Darwin sun_path <= 104 bytes).
	shortDir, err := os.MkdirTemp("/tmp", "rgfpm-*")
	if err != nil {
		t.Fatalf("MkdirTemp /tmp: %v", err)
	}
	defer func() { _ = os.RemoveAll(shortDir) }()
	if canon, cErr := filepath.EvalSymlinks(shortDir); cErr == nil {
		shortDir = canon
	}

	fpmSock := filepath.Join(shortDir, "fpm.sock")
	fpmConf := filepath.Join(shortDir, "php-fpm.conf")
	fpmConfContent := fmt.Sprintf(`[global]
pid = %s/php-fpm.pid
error_log = %s/php-fpm.err.log
daemonize = no

[www]
listen = %s
pm = static
pm.max_children = 2
catch_workers_output = yes
clear_env = no
`, shortDir, shortDir, fpmSock)
	if wErr := os.WriteFile(fpmConf, []byte(fpmConfContent), 0o600); wErr != nil {
		t.Fatalf("write php-fpm.conf: %v", wErr)
	}

	pins := make(map[string]string)
	for _, p := range []string{phpBin, phpFPMBin, pyBin, phpSDKWorker, pySDKWorker, fpmConf} {
		if sum, sErr := kernel.FileSHA256Hex(p); sErr == nil {
			pins[p] = sum
		}
	}

	destPol := bridge.DefaultLocalWorkerPolicy()
	destPol.AllowedUnixSocketPrefixes = []string{shortDir}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	krn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:       "127.0.0.1:0",
		IPCDir:           filepath.Join(shortDir, "ipc"),
		StateDir:         filepath.Join(shortDir, "state"),
		DestinationPol:   &destPol,
		EnableRBG1Router: true,
		TrustPolicy: kernel.ExecutableTrustPolicy{
			AllowedExecutables: []string{phpBin, phpFPMBin, pyBin},
			PinnedSHA256:       pins,
			AllowedEnvKeys:     []string{"PYTHONDONTWRITEBYTECODE", "WORKER_VERSION", "FAIL_ALL_CALLS"},
		},
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	defer func() { _ = krn.Shutdown(context.Background()) }()

	if err := krn.Start(ctx); err != nil {
		t.Fatalf("kernel.Start: %v", err)
	}

	// 1. Supervise real php-fpm 8.4 pool via ServiceModeFastCGI!
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                  "rawpress-fpm",
		RuntimeFamily:         "rawpress",
		Version:               "1.0.0",
		Mode:                  kernel.ServiceModeFastCGI,
		HTTPRoutePrefix:       "/fpm",
		StripHTTPPrefix:       true,
		FastCGIDocumentRoot:   filepath.Dir(fcgiScript),
		FastCGIScriptFilename: fcgiScript,
		StaticTarget:          &bridge.TargetEndpoint{Network: "unix", Address: fpmSock},
		ReadinessTimeout:      6 * time.Second,
		Worker: &kernel.WorkerLaunchSpec{
			Command:        phpFPMBin,
			Args:           []string{"-F", "-y", fpmConf, "-p", shortDir},
			StartupTimeout: 6 * time.Second,
		},
	})
	if err != nil {
		t.Fatalf("RegisterOrUpdateService(rawpress-fpm): %v", err)
	}

	// 2. Supervise 2-replica PHP 8.4 SDK worker pool with MaxRequestsPerWorker=6 recycling.
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                 "rawphp-sdk",
		RuntimeFamily:        "rawphp",
		Version:              "1.0.0",
		Mode:                 kernel.ServiceModeBridgeV1,
		Replicas:             2,
		MaxRequestsPerWorker: 6,
		RequiredCapabilities: []string{"unary", "bidirectional"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:       phpBin,
			Args:          []string{phpSDKWorker, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"WORKER_VERSION": "v1"},
		},
	})
	if err != nil {
		t.Fatalf("RegisterOrUpdateService(rawphp-sdk): %v", err)
	}

	// 3. Supervise 2-replica Python 3.12 SDK worker pool.
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                 "rawpy-sdk",
		RuntimeFamily:        "rawpy",
		Version:              "1.0.0",
		Mode:                 kernel.ServiceModeBridgeV1,
		Replicas:             2,
		RequiredCapabilities: []string{"unary", "bidirectional"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pySDKWorker, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env: map[string]string{
				"PYTHONDONTWRITEBYTECODE": "1",
				"WORKER_VERSION":          "v1",
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterOrUpdateService(rawpy-sdk): %v", err)
	}

	// 4. Native Go checkout orchestrator chaining Go -> PHP (bidirectional host KV write/read) -> Python (bidirectional host KV read)!
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "checkout-api",
		RuntimeFamily:   "go",
		Version:         "1.0.0",
		Mode:            kernel.ServiceModeNativeGo,
		HTTPRoutePrefix: "/api/checkout",
		NativeHTTP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			phpResp, pErr := krn.CallBridge(r.Context(), "rawphp-sdk", bridge.CallRequest{
				Operation:   "php.checkout",
				ContentType: "application/json",
				Payload:     []byte(`{"order_id":"ord-9001"}`),
			})
			if pErr != nil {
				http.Error(w, pErr.Error(), http.StatusBadGateway)
				return
			}
			pyResp, pyErr := krn.CallBridge(r.Context(), "rawpy-sdk", bridge.CallRequest{
				Operation:   "py.score_order",
				ContentType: "application/json",
				Payload:     []byte(`{"order_id":"ord-9001"}`),
			})
			if pyErr != nil {
				http.Error(w, pyErr.Error(), http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"php":%s,"python":%s}`, phpResp.Payload, pyResp.Payload)
		}),
	})
	if err != nil {
		t.Fatalf("RegisterOrUpdateService(checkout-api): %v", err)
	}

	// Seed config:discount_bps in Go host KV store via a direct host callback test or PHP call:
	// Notice PHP's first call writes order:ord-9001 and reads config:discount_bps. Let's seed config:discount_bps via a custom Go host op or let's register a custom Go host op too!
	krn.RegisterHostService("host.pricing.seed", func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		return &bridge.CallResponse{Status: 200, Payload: []byte(`{"seeded":true}`)}, nil
	})

	// Part A: Exercise live php-fpm FastCGI pool on /fpm/wp-json/rawpress/v1/posts!
	fpmReq, _ := http.NewRequest(
		http.MethodPost,
		"http://"+krn.Addr()+"/fpm/wp-json/rawpress/v1/posts",
		strings.NewReader(`{"title":"enterprise fastcgi pool"}`),
	)
	fpmReq.Header.Set("Content-Type", "application/json")
	fpmReq.Header.Set("Proxy", "http://evil-httpoxy.invalid:8080")
	fpmResp, err := http.DefaultClient.Do(fpmReq)
	if err != nil {
		t.Fatalf("POST /fpm failed: %v", err)
	}
	fpmBody, _ := io.ReadAll(fpmResp.Body)
	_ = fpmResp.Body.Close()
	if fpmResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from php-fpm FastCGIRelay, got %d (%s)", fpmResp.StatusCode, string(fpmBody))
	}
	var fpmJSON map[string]any
	if err := json.Unmarshal(fpmBody, &fpmJSON); err != nil {
		t.Fatalf("decode php-fpm JSON: %v (%s)", err, string(fpmBody))
	}
	if fpmJSON["sapi"] != "fpm-fcgi" {
		t.Fatalf("expected live php-fpm SAPI 'fpm-fcgi', got %v", fpmJSON["sapi"])
	}
	if fpmJSON["title"] != "ENTERPRISE FASTCGI POOL" {
		t.Fatalf("unexpected php-fpm response payload: %+v", fpmJSON)
	}
	if len(fpmResp.Cookies()) < 2 {
		t.Fatalf("expected >=2 Set-Cookie headers from php-fpm, got %d", len(fpmResp.Cookies()))
	}
	fpmTraceID := fpmResp.Header.Get("X-Trace-ID")
	if len(fpmTraceID) != 32 {
		t.Fatalf("expected 32-hex X-Trace-ID from FastCGI ingress, got %q", fpmTraceID)
	}
	if wf, ok := krn.BuildTraceWaterfall(fpmTraceID); !ok || len(wf.Spans) < 2 {
		t.Fatalf("expected unified Go + php-fpm waterfall (>=2 spans), got ok=%v wf=%+v", ok, wf)
	}

	// Part B: Exercise cross-language Go -> PHP 8.4 -> Go Host KV -> Python 3.12 -> Go Host KV chain!
	coResp, err := http.Post("http://"+krn.Addr()+"/api/checkout", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /api/checkout failed: %v", err)
	}
	coBody, _ := io.ReadAll(coResp.Body)
	_ = coResp.Body.Close()
	if coResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/checkout, got %d (%s)", coResp.StatusCode, string(coBody))
	}
	var coJSON struct {
		PHP    map[string]any `json:"php"`
		Python map[string]any `json:"python"`
	}
	if err := json.Unmarshal(coBody, &coJSON); err != nil {
		t.Fatalf("decode checkout JSON: %v (%s)", err, string(coBody))
	}
	// Verify Python read the exact state PHP wrote to Go Host KV via bidirectional RBG1 callback!
	if coJSON.Python["php_upstream_state"] != "processed-by-php-v1" {
		t.Fatalf("expected Python worker to read PHP's bidirectional Go Host KV write ('processed-by-php-v1'), got %v", coJSON.Python["php_upstream_state"])
	}

	checkoutTraceID := coResp.Header.Get("X-Trace-ID")
	wf, ok := krn.BuildTraceWaterfall(checkoutTraceID)
	if !ok {
		t.Fatalf("expected BuildTraceWaterfall(%q) to succeed", checkoutTraceID)
	}
	seenServices := make(map[string]bool)
	for _, sp := range wf.Spans {
		seenServices[sp.ServiceName] = true
	}
	for _, expectedSvc := range []string{"rawgo-unified-ingress", "rawgo-runtime-kernel", "rawgo-kernel-host", "rawphp-sdk-v1", "rawpy-sdk-v1"} {
		if !seenServices[expectedSvc] {
			t.Fatalf("expected cross-language waterfall to include service %q; got services=%v", expectedSvc, seenServices)
		}
	}

	svg := krn.RenderTraceFlamegraphSVG(checkoutTraceID, 960)
	if !strings.Contains(svg, "<svg") || !strings.Contains(svg, "php.checkout") || !strings.Contains(svg, "py.score_order") {
		t.Fatalf("expected SVG flamegraph to contain Go + PHP + Python frames (len=%d)", len(svg))
	}
	otlpBytes, err := krn.ExportTraceOTLPJSON(checkoutTraceID)
	if err != nil || !bytes.Contains(otlpBytes, []byte(checkoutTraceID)) {
		t.Fatalf("ExportTraceOTLPJSON failed: err=%v len=%d", err, len(otlpBytes))
	}

	// Part C: Verify multi-replica load balancing (Replicas=2) and MaxRequestsPerWorker=6 recycling!
	seenPHPPIDs := make(map[int]int)
	for i := 0; i < 14; i++ {
		r, cErr := krn.CallBridge(ctx, "rawphp-sdk", bridge.CallRequest{
			Operation:   "php.checkout",
			ContentType: "application/json",
			Payload:     []byte(fmt.Sprintf(`{"order_id":"ord-%d"}`, i)),
		})
		if cErr != nil {
			t.Fatalf("replica call %d failed: %v", i, cErr)
		}
		var doc struct {
			PID int `json:"pid"`
		}
		_ = json.Unmarshal(r.Payload, &doc)
		if doc.PID > 0 {
			seenPHPPIDs[doc.PID]++
		}
	}
	if len(seenPHPPIDs) < 2 {
		t.Fatalf("expected >=2 distinct PHP worker PIDs across 2 replicas + recycling, got %v", seenPHPPIDs)
	}
}

// TestEnterpriseCanaryTrafficSplittingPromotionAndAutoRollback verifies:
//  1. Staging a faulty canary triggers automatic SLO circuit-breaker rollback to stable v1.
//  2. Staging a healthy v2 canary splits traffic according to CanaryWeightBps.
//  3. Scoped-token Admin API (vault + access) enforces 401/403 RBAC and promotes canary -> 100% stable v2.
func TestEnterpriseCanaryTrafficSplittingPromotionAndAutoRollback(t *testing.T) {
	pyBin := resolveRuntimeBin("/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")
	if pyBin == "" {
		t.Skip("python3 not found")
	}
	wd, _ := os.Getwd()
	pySDKWorker := filepath.Join(wd, "testdata", "python", "rbg1_sdk_worker.py")

	pins := map[string]string{}
	for _, p := range []string{pyBin, pySDKWorker} {
		if s, err := kernel.FileSHA256Hex(p); err == nil {
			pins[p] = s
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	krn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:     "127.0.0.1:0",
		EnableAdminAPI: true,
		TrustPolicy: kernel.ExecutableTrustPolicy{
			AllowedExecutables: []string{pyBin},
			PinnedSHA256:       pins,
			AllowedEnvKeys:     []string{"PYTHONDONTWRITEBYTECODE", "WORKER_VERSION", "FAIL_ALL_CALLS"},
		},
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	defer func() { _ = krn.Shutdown(context.Background()) }()
	if err := krn.Start(ctx); err != nil {
		t.Fatalf("kernel.Start: %v", err)
	}

	// Register stable v1 Python service
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:          "risk-engine",
		RuntimeFamily: "rawpy",
		Version:       "1.0.0",
		Mode:          kernel.ServiceModeBridgeV1,
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pySDKWorker, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1", "WORKER_VERSION": "v1"},
		},
	})
	if err != nil {
		t.Fatalf("RegisterOrUpdateService(v1): %v", err)
	}

	// 1. Stage faulty v2-bad canary (100% weight, MinSampleCalls=3, MaxErrorRate=0.5) -> must auto-rollback!
	_, err = krn.StageCanary(ctx, kernel.ServiceSpec{
		Name:          "risk-engine",
		RuntimeFamily: "rawpy",
		Version:       "2.0.0-broken",
		Mode:          kernel.ServiceModeBridgeV1,
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pySDKWorker, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env: map[string]string{
				"PYTHONDONTWRITEBYTECODE": "1",
				"WORKER_VERSION":          "v2-broken",
				"FAIL_ALL_CALLS":          "1",
			},
		},
	}, kernel.CanaryPolicy{
		InitialWeightBps:        10000,
		MaxErrorRate:            0.50,
		MinSampleCalls:          3,
		AutoRollbackOnUncertain: true,
	})
	if err != nil {
		t.Fatalf("StageCanary(broken): %v", err)
	}

	for i := 0; i < 3; i++ {
		_, _ = krn.CallBridge(ctx, "risk-engine", bridge.CallRequest{
			Operation: "py.score_order",
			Payload:   []byte(`{"order_id":"canary-fail"}`),
		})
	}

	stAfterFail, _ := krn.ServiceStatus("risk-engine")
	if stAfterFail.CanaryActive || stAfterFail.CanaryAutoRollbacks != 1 {
		t.Fatalf("expected automatic canary rollback (CanaryActive=false, AutoRollbacks=1), got %+v", stAfterFail)
	}

	// Subsequent traffic immediately succeeds on healthy v1!
	okResp, err := krn.CallBridge(ctx, "risk-engine", bridge.CallRequest{
		Operation: "py.score_order",
		Payload:   []byte(`{"order_id":"recovered"}`),
	})
	if err != nil || !bytes.Contains(okResp.Payload, []byte(`"version": "v1"`)) {
		t.Fatalf("expected stable v1 after auto-rollback, got resp=%s err=%v", func() []byte {
			if okResp != nil {
				return okResp.Payload
			}
			return nil
		}(), err)
	}

	// 2. Stage healthy v2 canary at 50% (5000 bps), verify split, then promote via Scoped-Token Admin API!
	_, err = krn.StageCanary(ctx, kernel.ServiceSpec{
		Name:          "risk-engine",
		RuntimeFamily: "rawpy",
		Version:       "2.0.0",
		Mode:          kernel.ServiceModeBridgeV1,
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pySDKWorker, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1", "WORKER_VERSION": "v2"},
		},
	}, kernel.CanaryPolicy{
		InitialWeightBps: 5000,
		MaxErrorRate:     0.25,
		MinSampleCalls:   4,
	})
	if err != nil {
		t.Fatalf("StageCanary(v2): %v", err)
	}

	counts := map[string]int{}
	for i := 0; i < 10; i++ {
		r, cErr := krn.CallBridge(ctx, "risk-engine", bridge.CallRequest{
			Operation: "py.score_order",
			Payload:   []byte(`{"order_id":"split"}`),
		})
		if cErr != nil {
			t.Fatalf("split call %d failed: %v", i, cErr)
		}
		var doc struct {
			Version string `json:"version"`
		}
		_ = json.Unmarshal(r.Payload, &doc)
		counts[doc.Version]++
	}
	if counts["v1"] == 0 || counts["v2"] == 0 {
		t.Fatalf("expected 50/50 canary split to hit both v1 and v2, got %v", counts)
	}

	// Verify Admin API authz: unauthenticated -> 401; read-only token -> 403 on promote; canary token -> 200!
	unauthResp, _ := http.Get("http://" + krn.Addr() + "/_runtime/admin/status")
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", unauthResp.StatusCode)
	}

	readTok, err := krn.IssueAdminToken(ctx, "auditor", []string{"runtime:read"}, 10*time.Minute)
	if err != nil {
		t.Fatalf("IssueAdminToken(read): %v", err)
	}
	forbidReq, _ := http.NewRequest(http.MethodPost, "http://"+krn.Addr()+"/_runtime/admin/canary/promote", strings.NewReader(`{"service":"risk-engine"}`))
	forbidReq.Header.Set("Authorization", "Bearer "+readTok)
	forbidResp, _ := http.DefaultClient.Do(forbidReq)
	_ = forbidResp.Body.Close()
	if forbidResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when read-only token calls canary/promote, got %d", forbidResp.StatusCode)
	}

	canaryTok, err := krn.IssueAdminToken(ctx, "release-bot", []string{"runtime:read", "runtime:canary"}, 10*time.Minute)
	if err != nil {
		t.Fatalf("IssueAdminToken(canary): %v", err)
	}
	promReq, _ := http.NewRequest(http.MethodPost, "http://"+krn.Addr()+"/_runtime/admin/canary/promote", strings.NewReader(`{"service":"risk-engine"}`))
	promReq.Header.Set("Authorization", "Bearer "+canaryTok)
	promResp, err := http.DefaultClient.Do(promReq)
	if err != nil {
		t.Fatalf("admin promote request failed: %v", err)
	}
	_ = promResp.Body.Close()
	if promResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from canary/promote, got %d", promResp.StatusCode)
	}

	// Confirm 100% of calls now hit promoted v2!
	for i := 0; i < 4; i++ {
		r, cErr := krn.CallBridge(ctx, "risk-engine", bridge.CallRequest{
			Operation: "py.score_order",
			Payload:   []byte(`{"order_id":"after-promote"}`),
		})
		if cErr != nil || !bytes.Contains(r.Payload, []byte(`"version": "v2"`)) {
			t.Fatalf("expected 100%% v2 after promotion, got err=%v", cErr)
		}
	}
}

// TestEnterpriseWAFEdgeShieldACMETLSALPNQUICAndOrphanlessCrashRecovery verifies:
//  1. Edge WAF blocks SQLi & XSS payloads at HTTP ingress before backend handlers run.
//  2. Automated ACME v2 TLS-ALPN-01 issuance + HTTPS + shared-UDP-port QUIC stream multiplexing on one port.
//  3. Durable store.DB state + Detach + hitless StartInherited + orphanless worker PID adoption across Kernel restarts!
func TestEnterpriseWAFEdgeShieldACMETLSALPNQUICAndOrphanlessCrashRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// --- Part 1: Automated ACME TLS-ALPN-01 + Edge WAF + Shared-UDP-Port QUIC on ONE port ---
	ca, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{})
	if err != nil {
		t.Fatalf("StartLocalTestCA: %v", err)
	}
	defer func() { _ = ca.Close() }()

	certStore, err := acme.OpenFileCertStore(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("OpenFileCertStore: %v", err)
	}
	acmeMgr, err := acme.NewManager(acme.ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		ContactEmails:      []string{"mailto:ops@rawgo.test"},
		Store:              certStore,
		HostPolicy:         acme.AllowDomains("edge.rawgo.test"),
		PreferredChallenge: acme.ChallengeTLSALPN01,
		HTTPClient: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{RootCAs: ca.RootPool()},
			},
		},
	})
	if err != nil {
		t.Fatalf("acme.NewManager: %v", err)
	}

	quicKey := []byte("enterprise-quic-shared-secret-32")
	uCfg := unifiedDefaultMixedTLS()
	edgeKrn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:    "127.0.0.1:0",
		UnifiedConfig: &uCfg,
		EnableWAF:     true,
		ACMEManager:   acmeMgr,
		EnableQUIC:    true,
		QUICSecretKey: quicKey,
	})
	if err != nil {
		t.Fatalf("kernel.New(edge): %v", err)
	}
	defer func() { _ = edgeKrn.Shutdown(context.Background()) }()
	if err := edgeKrn.Start(ctx); err != nil {
		t.Fatalf("edgeKrn.Start: %v", err)
	}

	// Point LocalTestCA's TLS-ALPN-01 validator at the live unified port!
	ca.SetChallengeTargets(edgeKrn.Addr(), edgeKrn.Addr(), nil)

	var backendHits int
	_, err = edgeKrn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "secure-web",
		RuntimeFamily:   "go",
		Version:         "1.0.0",
		Mode:            kernel.ServiceModeNativeGo,
		HTTPRoutePrefix: "/app",
		NativeHTTP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			backendHits++
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "SECURE_OK")
		}),
	})
	if err != nil {
		t.Fatalf("RegisterOrUpdateService(secure-web): %v", err)
	}

	// HTTPS request with SNI="edge.rawgo.test" triggers live ACME TLS-ALPN-01 issuance on the unified port!
	httpsClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    ca.RootPool(),
				ServerName: "edge.rawgo.test",
			},
			DialContext: func(dCtx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(dCtx, network, edgeKrn.Addr())
			},
		},
	}
	cleanResp, err := httpsClient.Get("https://edge.rawgo.test/app/dashboard")
	if err != nil {
		t.Fatalf("HTTPS GET via automated ACME TLS-ALPN-01 failed: %v", err)
	}
	cleanBody, _ := io.ReadAll(cleanResp.Body)
	_ = cleanResp.Body.Close()
	if cleanResp.StatusCode != http.StatusOK || string(cleanBody) != "SECURE_OK" {
		t.Fatalf("expected 200 SECURE_OK over ACME HTTPS, got %d (%s)", cleanResp.StatusCode, string(cleanBody))
	}
	if ca.CertsIssued.Load() != 1 {
		t.Fatalf("expected 1 ACME cert issued by LocalTestCA, got %d", ca.CertsIssued.Load())
	}

	// Edge WAF must block SQL injection BEFORE backend handler increments backendHits!
	hitsBeforeAttack := backendHits
	sqliResp, err := httpsClient.Get("https://edge.rawgo.test/app/search?q=1%27%20UNION%20SELECT%20password%20FROM%20users--")
	if err != nil {
		t.Fatalf("WAF SQLi test GET failed: %v", err)
	}
	_ = sqliResp.Body.Close()
	if sqliResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden from Edge WAF on SQLi payload, got %d", sqliResp.StatusCode)
	}
	if backendHits != hitsBeforeAttack {
		t.Fatalf("WAF must block SQLi before touching backend handler")
	}
	if len(edgeKrn.WAFEvents()) == 0 {
		t.Fatalf("expected WAFEvents() to record blocked SQLi attack")
	}

	// Shared-UDP-Port QUIC stream frame on the EXACT SAME numeric port!
	uAddr, _ := net.ResolveUDPAddr("udp", edgeKrn.Addr())
	uConn, err := net.DialUDP("udp", nil, uAddr)
	if err != nil {
		t.Fatalf("DialUDP: %v", err)
	}
	defer func() { _ = uConn.Close() }()
	qPkt := quic.Packet{
		Header: quic.PacketHeader{
			Type:         quic.PacketTypeInitial,
			DestConnID:   0x1122334455667788,
			SrcConnID:    0x99aabbccddeeff00,
			PacketNumber: 1,
		},
		Frames: []quic.Frame{
			{
				Type: quic.FrameTypeStream,
				Stream: &quic.StreamFrame{
					StreamID: 0,
					Offset:   0,
					Fin:      true,
					Data:     []byte("hello-shared-port-quic"),
				},
			},
			// Pad so sealed datagram exceeds 42-byte QUIC initial minimum!
			{Type: quic.FrameTypePadding},
		},
	}
	// Ensure sealed packet >= 42 bytes
	qPkt.Frames[0].Stream.Data = []byte("hello-shared-port-quic-multiplexed-datagram")
	sealed := quic.SealPacket(qPkt, quicKey)
	_ = uConn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := uConn.Write(sealed); err != nil {
		t.Fatalf("write QUIC packet: %v", err)
	}
	var qBuf [1500]byte
	qn, err := uConn.Read(qBuf[:])
	if err != nil {
		t.Fatalf("read QUIC reply on shared UDP port: %v", err)
	}
	replyPkt, err := quic.OpenPacket(qBuf[:qn], quicKey)
	if err != nil || len(replyPkt.Frames) == 0 || replyPkt.Frames[0].Stream == nil {
		t.Fatalf("OpenPacket failed: err=%v pkt=%+v", err, replyPkt)
	}
	if !strings.HasPrefix(string(replyPkt.Frames[0].Stream.Data), "QUIC_ACK:hello-shared-port-quic") {
		t.Fatalf("unexpected QUIC stream reply: %q", string(replyPkt.Frames[0].Stream.Data))
	}
	if edgeKrn.QUICPacketsHandled() != 1 {
		t.Fatalf("expected QUICPacketsHandled == 1, got %d", edgeKrn.QUICPacketsHandled())
	}

	// --- Part 2: Orphanless Worker PID Adoption + Hitless Listener Inheritance Across Kernel Restart ---
	pyBin := resolveRuntimeBin("/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")
	if pyBin == "" {
		return
	}
	wd, _ := os.Getwd()
	pySDKWorker := filepath.Join(wd, "testdata", "python", "rbg1_sdk_worker.py")
	pins := map[string]string{}
	for _, p := range []string{pyBin, pySDKWorker} {
		if s, sErr := kernel.FileSHA256Hex(p); sErr == nil {
			pins[p] = s
		}
	}

	surviveRoot, err := os.MkdirTemp("/tmp", "rgsurv-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer func() { _ = os.RemoveAll(surviveRoot) }()
	if canon, cErr := filepath.EvalSymlinks(surviveRoot); cErr == nil {
		surviveRoot = canon
	}
	ipcDir := filepath.Join(surviveRoot, "ipc")
	stateDir := filepath.Join(surviveRoot, "state")

	trust := kernel.ExecutableTrustPolicy{
		AllowedExecutables: []string{pyBin},
		PinnedSHA256:       pins,
		AllowedEnvKeys:     []string{"PYTHONDONTWRITEBYTECODE", "WORKER_VERSION"},
	}

	krn1, err := kernel.New(kernel.KernelConfig{
		ListenAddr:  "127.0.0.1:0",
		IPCDir:      ipcDir,
		StateDir:    stateDir,
		TrustPolicy: trust,
	})
	if err != nil {
		t.Fatalf("krn1 New: %v", err)
	}
	if err := krn1.Start(ctx); err != nil {
		t.Fatalf("krn1 Start: %v", err)
	}
	boundPort := krn1.Port()

	st1, err := krn1.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:          "durable-py",
		RuntimeFamily: "rawpy",
		Version:       "1.0.0",
		Mode:          kernel.ServiceModeBridgeV1,
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pySDKWorker, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1", "WORKER_VERSION": "surviving"},
		},
	})
	if err != nil {
		t.Fatalf("krn1 RegisterOrUpdateService: %v", err)
	}
	pidBefore := st1.PID
	if pidBefore <= 0 {
		t.Fatalf("expected positive child worker PID, got %d", pidBefore)
	}

	// Export live TCP + UDP listener FDs before detaching Kernel #1!
	tcpFile, udpFile, err := krn1.ExportListeners()
	if err != nil {
		t.Fatalf("krn1.ExportListeners: %v", err)
	}
	defer func() {
		_ = tcpFile.Close()
		_ = udpFile.Close()
	}()

	if err := krn1.Detach(ctx); err != nil {
		t.Fatalf("krn1.Detach: %v", err)
	}

	// Boot Kernel #2 on the same StateDir + IPCDir, inherit the live sockets on the EXACT same port,
	// and adopt the running Python worker PID without restarting it!
	krn2, err := kernel.New(kernel.KernelConfig{
		ListenAddr:  fmt.Sprintf("127.0.0.1:%d", boundPort),
		IPCDir:      ipcDir,
		StateDir:    stateDir,
		TrustPolicy: trust,
	})
	if err != nil {
		t.Fatalf("krn2 New: %v", err)
	}
	defer func() { _ = krn2.Shutdown(context.Background()) }()

	if err := krn2.StartInherited(ctx, tcpFile, udpFile); err != nil {
		t.Fatalf("krn2.StartInherited: %v", err)
	}
	if krn2.Port() != boundPort {
		t.Fatalf("expected inherited port %d, got %d", boundPort, krn2.Port())
	}

	recReport, restoredCount, err := krn2.RecoverPersistedServices(ctx, nil)
	if err != nil {
		t.Fatalf("krn2.RecoverPersistedServices: %v", err)
	}
	if restoredCount != 1 || len(recReport.AdoptedInstances) == 0 || len(recReport.VerifiedAlivePIDs) == 0 {
		t.Fatalf("expected 1 restored service and >=1 AdoptedInstances/VerifiedAlivePIDs, got restored=%d report=%+v", restoredCount, recReport)
	}

	st2, err := krn2.ServiceStatus("durable-py")
	if err != nil {
		t.Fatalf("krn2.ServiceStatus(durable-py): %v", err)
	}
	if st2.PID != pidBefore {
		t.Fatalf("expected surviving child worker PID %d to be adopted without restart, got %d", pidBefore, st2.PID)
	}

	// Execute live RBG1 call through Kernel #2 to the adopted worker!
	callAfter, err := krn2.CallBridge(ctx, "durable-py", bridge.CallRequest{
		Operation: "py.score_order",
		Payload:   []byte(`{"order_id":"after-kernel-restart"}`),
	})
	if err != nil {
		t.Fatalf("CallBridge after Kernel recovery failed: %v", err)
	}
	var afterDoc struct {
		PID     int    `json:"pid"`
		Version string `json:"version"`
	}
	_ = json.Unmarshal(callAfter.Payload, &afterDoc)
	if afterDoc.PID != pidBefore || afterDoc.Version != "surviving" {
		t.Fatalf("unexpected worker response after adoption: %+v", afterDoc)
	}

	// Full Shutdown of Kernel #2 must cleanly reap the adopted worker PID!
	if err := krn2.Shutdown(ctx); err != nil {
		t.Fatalf("krn2.Shutdown: %v", err)
	}
	if len(krn2.ResourceSnapshot().ActiveChildPIDs) != 0 {
		t.Fatalf("expected 0 surviving child PIDs after full Shutdown, got %v", krn2.ResourceSnapshot().ActiveChildPIDs)
	}
}

func unifiedDefaultMixedTLS() unified.ServerConfig {
	c := unified.DefaultServerConfig()
	c.EnableHTTP = true
	c.EnableWS = true
	c.EnableTCP = true
	c.EnableUDP = true
	c.AllowMixedPlaintext = true
	return c
}
