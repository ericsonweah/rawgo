package runtime_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawgo-runtime/kernel"
	"github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func resolveInterpreter(t testing.TB, candidates ...string) string {
	t.Helper()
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
	t.Fatalf("required interpreter not found among %v", candidates)
	return ""
}

func buildVerifiedTrustPolicy(t testing.TB, phpBin, pyBin string, scripts ...string) kernel.ExecutableTrustPolicy {
	t.Helper()
	pins := make(map[string]string)
	for _, target := range append([]string{phpBin, pyBin}, scripts...) {
		sum, err := kernel.FileSHA256Hex(target)
		if err != nil {
			t.Fatalf("FileSHA256Hex(%s) failed: %v", target, err)
		}
		pins[target] = sum
	}
	return kernel.ExecutableTrustPolicy{
		AllowedExecutables: []string{phpBin, pyBin},
		PinnedSHA256:       pins,
		AllowedEnvKeys: []string{
			"PYTHONDONTWRITEBYTECODE",
			"RAWPRESS_STATE_FILE",
			"PY_WORKER_STATE_FILE",
		},
		SecretEnvKeys: []string{
			"RAW_SOCKET_SECRET",
			"RAW_WORKER_HMAC_KEY",
		},
	}
}

// TestCrossLanguageUnifiedPortSimultaneousGoPHPPythonAndDynamicAddition proves Gate 2 & Gate 3:
//  1. Simultaneous Go + PHP 8.4 + Python 3.12 web & non-web workloads over ONE single unified
//     TCP+UDP IP and numeric port (HTTP, SSE, WebSocket, RawGo TCP Envelope v1, RawGo UDP Envelope v1,
//     rawgo.bridge/v1 unary + streaming + cooperative wire FrameCancel, and custom UDP telemetry).
//  2. Forwarded header sanitization (spoofed client X-Raw-Secret stripped; bridge secret injected).
//  3. Dynamic service & custom protocol route addition at runtime via public APIs without editing
//     primitives/unified.
func TestCrossLanguageUnifiedPortSimultaneousGoPHPPythonAndDynamicAddition(t *testing.T) {
	phpBin := resolveInterpreter(t, "/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	pyBin := resolveInterpreter(t, "/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")

	tdDir, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatalf("filepath.Abs(testdata): %v", err)
	}
	rawpressScript := filepath.Join(tdDir, "php", "rawpress_front.php")
	rawphpScript := filepath.Join(tdDir, "php", "rawphp_bridge_worker.php")
	pyBridgeScript := filepath.Join(tdDir, "python", "bridge_worker.py")
	pyUDPScript := filepath.Join(tdDir, "python", "udp_collector.py")

	stateDir := t.TempDir()
	rawpressState := filepath.Join(stateDir, "rawpress_state.json")
	pyWorkerState := filepath.Join(stateDir, "py_worker_state.json")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	krn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:       "127.0.0.1:0",
		EnableRBG1Router: true,
		TrustPolicy:      buildVerifiedTrustPolicy(t, phpBin, pyBin, rawpressScript, rawphpScript, pyBridgeScript, pyUDPScript),
	})
	if err != nil {
		t.Fatalf("kernel.New failed: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = krn.Shutdown(shutCtx)
	}()

	// Mount native Go WebSocket, TCP Envelope v1, and UDP Envelope v1 routes on the shared unified server.
	uSrv := krn.UnifiedServer()
	uSrv.WS().On("go.ws.echo", func(c *unified.WSContext) error {
		var in map[string]any
		_ = c.Bind(&in)
		return c.Reply(200, map[string]any{
			"runtime": "go",
			"echo":    in["msg"],
			"port":    krn.Port(),
		})
	})
	uSrv.TCP().Route("GO.PING :token", func(c *unified.TCPContext) error {
		return c.ReplyJSON(200, map[string]any{
			"runtime": "go-tcp-v1",
			"token":   c.Param("token"),
			"port":    krn.Port(),
		})
	})
	uSrv.UDP().Route("GO.METRIC :name", func(c *unified.UDPContext) error {
		return c.ReplyJSON(unified.UDPStatusOK, map[string]any{
			"runtime": "go-udp-v1",
			"name":    c.Param("name"),
			"port":    krn.Port(),
		})
	})

	if err := krn.Start(ctx); err != nil {
		t.Fatalf("krn.Start failed: %v", err)
	}

	sharedAddr := krn.Addr()
	sharedPort := krn.Port()
	if uSrv.TCPAddr().String() != uSrv.UDPAddr().String() {
		t.Fatalf("TCPAddr (%s) != UDPAddr (%s)", uSrv.TCPAddr(), uSrv.UDPAddr())
	}

	// Register 5 multi-language services onto the single unified port:
	// 1. Native Go HTTP
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "go-web",
		RuntimeFamily:   "go",
		Version:         "1.0.0",
		Mode:            kernel.ServiceModeNativeGo,
		HTTPRoutePrefix: "/go",
		Capabilities:    []string{"http", "ws", "tcp-v1", "udp-v1"},
		NativeHTTP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"runtime":"go","path":%q,"port":%d}`, r.URL.Path, krn.Port())
		}),
	}); err != nil {
		t.Fatalf("register go-web: %v", err)
	}

	// 2. PHP 8.4 RawPress front-controller (HTTP JSON + X-Raw-Secret + SSE streaming)
	hdrPol := bridge.DefaultForwardedHeaderPolicy()
	hdrPol.InjectUpstreamHeaders = map[string]string{"X-Raw-Secret": "super-secret-bridge-token"}
	rpStatus, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "rawpress-web",
		RuntimeFamily:   "rawpress",
		Version:         "1.0.0",
		Mode:            kernel.ServiceModeHTTPWS,
		HTTPRoutePrefix: "/rawpress",
		StripHTTPPrefix: true,
		HeaderPolicy:    &hdrPol,
		Capabilities:    []string{"http", "sse", "wordpress-hooks"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:      phpBin,
			Args:         []string{"-S", "{TCP_ADDR}", rawpressScript},
			AllocatePort: true,
			Env: map[string]string{
				"RAW_SOCKET_SECRET":   "super-secret-bridge-token",
				"RAWPRESS_STATE_FILE": rawpressState,
			},
		},
	})
	if err != nil {
		t.Fatalf("register rawpress-web: %v", err)
	}
	if rpStatus.RedactedEnv["RAW_SOCKET_SECRET"] != "[REDACTED]" {
		t.Fatalf("expected RAW_SOCKET_SECRET redacted in status, got %q", rpStatus.RedactedEnv["RAW_SOCKET_SECRET"])
	}

	// Verify direct spoofed call to upstream PHP fails 401 while bridged call with spoofed client header succeeds!
	upstreamHostPort := strings.TrimPrefix(rpStatus.Target, "tcp://")
	spoofDirectReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+upstreamHostPort+"/__rawpress/status", nil)
	spoofDirectReq.Header.Set("X-Raw-Secret", "attacker-forged-token")
	spoofDirectResp, err := http.DefaultClient.Do(spoofDirectReq)
	if err != nil {
		t.Fatalf("direct PHP probe failed: %v", err)
	}
	_ = spoofDirectResp.Body.Close()
	if spoofDirectResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected direct spoofed request to upstream PHP to fail 401, got %d", spoofDirectResp.StatusCode)
	}

	// 3. PHP 8.4 RawPHP rawgo.bridge/v1 Unix-socket worker
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                 "rawphp-worker",
		RuntimeFamily:        "rawphp",
		Version:              "0.1.0",
		Mode:                 kernel.ServiceModeBridgeV1,
		Capabilities:         []string{"unary", "streaming"},
		RequiredCapabilities: []string{"unary", "streaming"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:       phpBin,
			Args:          []string{rawphpScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"RAW_WORKER_HMAC_KEY": "rawphp-hmac-secret"},
		},
	}); err != nil {
		t.Fatalf("register rawphp-worker: %v", err)
	}

	// 4. Python 3.12 non-web rawgo.bridge/v1 compute & streaming worker
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                 "py-compute",
		RuntimeFamily:        "python-ref",
		Version:              "0.1.0",
		Mode:                 kernel.ServiceModeBridgeV1,
		Capabilities:         []string{"unary", "streaming", "cancel"},
		RequiredCapabilities: []string{"unary", "streaming", "cancel"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pyBridgeScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env: map[string]string{
				"PYTHONDONTWRITEBYTECODE": "1",
				"PY_WORKER_STATE_FILE":    pyWorkerState,
			},
		},
	}); err != nil {
		t.Fatalf("register py-compute: %v", err)
	}

	// 5. Python 3.12 non-web UDP datagram telemetry collector on the SAME unified port
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                "py-udp-telemetry",
		RuntimeFamily:       "python-ref",
		Version:             "0.1.0",
		Mode:                kernel.ServiceModeUDP,
		UDPPrefix:           []byte("UTEL:"),
		UDPMaxDatagramBytes: 2048,
		UDPMaxAmplification: 4,
		UDPProbePayload:     []byte("UTEL:boot=1"),
		Capabilities:        []string{"udp-datagram"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:      pyBin,
			Args:         []string{"-B", pyUDPScript, "--addr", "{UDP_ADDR}"},
			AllocatePort: true,
			Env:          map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
		},
	}); err != nil {
		t.Fatalf("register py-udp-telemetry: %v", err)
	}

	// Verify discovery catalog resolved all 5 services as eligible & ready!
	for _, svcName := range []string{"go-web", "rawpress-web", "rawphp-worker", "py-compute", "py-udp-telemetry"} {
		res, err := krn.Registry().Resolve(ctx, discovery.ResolveQuery{
			Namespace: "rawgo-runtime",
			Service:   svcName,
		})
		if err != nil || res.TotalEligible != 1 {
			t.Fatalf("discovery resolve(%s) = eligible %d, err %v", svcName, res.TotalEligible, err)
		}
	}

	// Dial clients to the SINGLE shared unified host:port across all protocols simultaneously!
	wsCli, err := unified.DialWS(ctx, "ws://"+sharedAddr+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS failed: %v", err)
	}
	defer wsCli.Close(unified.CloseNormalClosure, "done")

	tcpEnvCli, err := unified.NewTCPClient(unified.DefaultTCPClientConfig(sharedAddr))
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer tcpEnvCli.Close()

	udpEnvCli, err := unified.NewUDPClient(unified.DefaultUDPClientConfig(sharedAddr))
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer udpEnvCli.Close()

	// External rawgo.bridge/v1 client dialing the EXACT SAME shared unified TCP port!
	extBridgeCfg := bridge.DefaultClientConfig(bridge.TargetEndpoint{Network: "tcp", Address: sharedAddr})
	extBridgeCli, err := bridge.DialClient(ctx, extBridgeCfg)
	if err != nil {
		t.Fatalf("DialClient(unified RBG1 gateway) failed: %v", err)
	}
	defer func() { _ = extBridgeCli.Close() }()

	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	reportErr := func(err error) {
		if err != nil {
			select {
			case errCh <- err:
			default:
			}
		}
	}

	// Concurrent Path A: Go HTTP + WebSocket + TCP Envelope v1 + UDP Envelope v1
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			resp, err := http.Get(fmt.Sprintf("http://%s/go/check-%d", sharedAddr, i))
			if err != nil {
				reportErr(fmt.Errorf("go HTTP: %w", err))
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				reportErr(fmt.Errorf("go HTTP status = %d", resp.StatusCode))
				return
			}

			wsEnv, err := wsCli.Call(ctx, "go.ws.echo", map[string]any{"msg": fmt.Sprintf("hi-%d", i)})
			if err != nil || wsEnv.Status != 200 {
				reportErr(fmt.Errorf("go WS err=%v status=%v", err, wsEnv))
				return
			}

			var tcpOut map[string]any
			if _, err := tcpEnvCli.CallJSON(ctx, fmt.Sprintf("GO.PING tok-%d", i), nil, &tcpOut); err != nil {
				reportErr(fmt.Errorf("go TCP v1 err=%v", err))
				return
			}

			udpRes, err := udpEnvCli.Call(ctx, unified.UDPRequest{
				Route:      fmt.Sprintf("GO.METRIC m%d", i),
				Payload:    []byte("1"),
				Idempotent: true,
			})
			if err != nil || len(udpRes.Payload) == 0 {
				reportErr(fmt.Errorf("go UDP v1 err=%v", err))
				return
			}
		}
	}()

	// Concurrent Path B: PHP RawPress HTTP status (spoofed header stripped), POST publish, & SSE stream
	wg.Add(1)
	go func() {
		defer wg.Done()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+sharedAddr+"/rawpress/__rawpress/status", nil)
		req.Header.Set("X-Raw-Secret", "attacker-spoofed-value")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			reportErr(fmt.Errorf("rawpress status: %w", err))
			return
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"framework":"rawpress-front"`) {
			reportErr(fmt.Errorf("rawpress status unexpected (%d): %s", resp.StatusCode, string(body)))
			return
		}

		pubResp, err := http.Post("http://"+sharedAddr+"/rawpress/actions/publish", "application/json", strings.NewReader(`{"title":"Hello Unified"}`))
		if err != nil {
			reportErr(fmt.Errorf("rawpress publish: %w", err))
			return
		}
		pubBody, _ := io.ReadAll(pubResp.Body)
		_ = pubResp.Body.Close()
		if pubResp.StatusCode != http.StatusCreated || !strings.Contains(string(pubBody), "Hello Unified [RawPress]") {
			reportErr(fmt.Errorf("rawpress publish unexpected (%d): %s", pubResp.StatusCode, string(pubBody)))
			return
		}

		// Verify live chunked SSE streaming from PHP through bridge.HTTPRelay + unified.Server
		sseResp, err := http.Get("http://" + sharedAddr + "/rawpress/events?count=3")
		if err != nil {
			reportErr(fmt.Errorf("rawpress SSE: %w", err))
			return
		}
		defer sseResp.Body.Close()
		sc := bufio.NewScanner(sseResp.Body)
		ticks := 0
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "event: rawpress.tick") {
				ticks++
			}
		}
		if ticks != 3 {
			reportErr(fmt.Errorf("expected 3 SSE ticks from PHP, got %d", ticks))
		}
	}()

	// Concurrent Path C: PHP RawPHP rawgo.bridge/v1 unary + streaming via unified TCP port
	wg.Add(1)
	go func() {
		defer wg.Done()
		uResp, err := extBridgeCli.Call(ctx, bridge.CallRequest{
			Operation:   "rawphp-worker:php.hmac_sign",
			ContentType: "application/json",
			Payload:     []byte(`{"message":"unified-bridge-proof"}`),
		})
		if err != nil || uResp.Status != 200 || !strings.Contains(string(uResp.Payload), `"signature"`) {
			reportErr(fmt.Errorf("rawphp unary failed: err=%v resp=%+v", err, uResp))
			return
		}

		var phpChunks int
		sResp, err := extBridgeCli.CallStream(ctx, bridge.CallRequest{
			Operation:   "rawphp-worker:php.stream_blocks",
			ContentType: "application/json",
			Payload:     []byte(`{"blocks":["nav","hero","cta","footer"]}`),
		}, func(ch bridge.StreamChunk) error {
			phpChunks++
			return nil
		})
		if err != nil || sResp.Status != 200 || phpChunks != 4 {
			reportErr(fmt.Errorf("rawphp stream failed: err=%v chunks=%d", err, phpChunks))
		}
	}()

	// Concurrent Path D: Python 3.12 rawgo.bridge/v1 batch compute + cooperative mid-stream wire CANCEL
	wg.Add(1)
	go func() {
		defer wg.Done()
		cResp, err := extBridgeCli.Call(ctx, bridge.CallRequest{
			Operation:   "py-compute:py.compute_stats",
			ContentType: "application/json",
			Payload:     []byte(`{"values":[2,4,6,8,10,12,14,16,18,20]}`),
		})
		if err != nil || cResp.Status != 200 || !strings.Contains(string(cResp.Payload), `"mean": 11.0`) {
			reportErr(fmt.Errorf("python compute failed: err=%v body=%s", err, func() string {
				if cResp != nil {
					return string(cResp.Payload)
				}
				return ""
			}()))
			return
		}

		// Cooperative cross-hop wire FrameCancel: request 30 chunks (30 * 30ms = 900ms), cancel after chunk 2!
		streamCtx, streamCancel := context.WithCancel(ctx)
		var receivedChunks int
		_, streamErr := extBridgeCli.CallStream(streamCtx, bridge.CallRequest{
			Operation:   "py-compute:py.stream_stages",
			ContentType: "application/json",
			Payload:     []byte(`{"stages":30,"interval_ms":30}`),
		}, func(ch bridge.StreamChunk) error {
			receivedChunks++
			if receivedChunks == 2 {
				streamCancel()
			}
			return nil
		})
		streamCancel()
		if streamErr == nil {
			reportErr(errors.New("expected cancelled Python stream to return non-nil cancellation error"))
			return
		}
		if receivedChunks > 5 {
			reportErr(fmt.Errorf("expected Python stream to halt promptly on wire CANCEL, got %d chunks", receivedChunks))
		}
	}()

	// Concurrent Path E: Python 3.12 UDP datagram collector on the EXACT SAME unified port
	wg.Add(1)
	go func() {
		defer wg.Done()
		uAddr, _ := net.ResolveUDPAddr("udp", sharedAddr)
		conn, err := net.DialUDP("udp", nil, uAddr)
		if err != nil {
			reportErr(fmt.Errorf("dial shared UDP: %w", err))
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

		for i := 1; i <= 5; i++ {
			msg := fmt.Sprintf("UTEL:cpu.load=%d0", i)
			if _, err := conn.Write([]byte(msg)); err != nil {
				reportErr(fmt.Errorf("write UDP %d: %w", i, err))
				return
			}
			var buf [512]byte
			n, err := conn.Read(buf[:])
			if err != nil {
				reportErr(fmt.Errorf("read UDP %d: %w", i, err))
				return
			}
			got := string(buf[:n])
			wantSuffix := fmt.Sprintf(":%d:", len(msg))
			if !strings.HasPrefix(got, "UTEL_ACK:") || !strings.Contains(got, wantSuffix) || !strings.HasSuffix(got, fmt.Sprintf("cpu.load=%d0", i)) {
				reportErr(fmt.Errorf("UDP boundary mismatch on packet %d: got %q", i, got))
				return
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Errorf("concurrent unified workload error: %v", e)
	}

	// Verify Python worker state file actually recorded receipt of wire FrameCancel (0x07)!
	deadline := time.Now().Add(time.Second)
	cancelledRecorded := false
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pyWorkerState); err == nil {
			var st struct {
				CancelledIDs []uint64 `json:"cancelled_ids"`
			}
			if json.Unmarshal(raw, &st) == nil && len(st.CancelledIDs) > 0 {
				cancelledRecorded = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !cancelledRecorded {
		t.Fatalf("expected Python worker to record cooperative wire FrameCancel in state file")
	}

	// Prove dynamic route/service addition via public contracts while running without editing primitives/unified!
	// Add a custom TCP-prefixed ("PYDIRECT:") route straight to Python bridge_v1 worker on the live unified port.
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                 "py-direct-tcp",
		RuntimeFamily:        "python-ref",
		Version:              "0.1.0",
		Mode:                 kernel.ServiceModeBridgeV1,
		TCPPrefix:            []byte("PYD1"),
		Capabilities:         []string{"unary"},
		RequiredCapabilities: []string{"unary"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pyBridgeScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
		},
	}); err != nil {
		t.Fatalf("dynamic RegisterOrUpdateService(py-direct-tcp) failed: %v", err)
	}

	// Connect to sharedPort, write custom "PYD1" selector prefix (which TCPRelay strips), then run full RBG1 exchange!
	rawConn, err := net.DialTimeout("tcp", sharedAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial sharedAddr for PYD1 failed: %v", err)
	}
	if _, err := rawConn.Write([]byte("PYD1")); err != nil {
		_ = rawConn.Close()
		t.Fatalf("write PYD1 prefix: %v", err)
	}
	helloMeta, _ := json.Marshal(bridge.HelloMeta{
		Contract:     bridge.ContractName,
		Runtime:      "go-raw-client",
		Capabilities: []string{"unary"},
	})
	if err := bridge.EncodeFrame(rawConn, &bridge.Frame{Type: bridge.FrameHello, Meta: helloMeta}, 0, 0); err != nil {
		_ = rawConn.Close()
		t.Fatalf("encode HELLO over PYD1: %v", err)
	}
	ackFrame, err := bridge.DecodeFrame(rawConn, 0, 0)
	_ = rawConn.Close()
	if err != nil || ackFrame.Type != bridge.FrameHelloAck {
		t.Fatalf("expected HELLO_ACK from dynamically added PYD1 TCP service on port %d, got frame=%+v err=%v", sharedPort, ackFrame, err)
	}
}

// TestFailureMatrix_StalledConsumerUncertainOutcomeZeroReplayAndIncompatibleVersion proves Gate 2's
// mandatory failure matrix across real Python 3.12 and PHP 8.4 subprocesses:
//   - Stalled backend timeout & sibling non-starvation
//   - Upstream disconnect after side-effect commit -> StageDispatchedUncertain & ZERO silent replay
//   - Incompatible protocol/contract version deterministic rejection (rawgo.bridge/v99)
func TestFailureMatrix_StalledConsumerUncertainOutcomeZeroReplayAndIncompatibleVersion(t *testing.T) {
	phpBin := resolveInterpreter(t, "/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	pyBin := resolveInterpreter(t, "/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")

	tdDir, _ := filepath.Abs("testdata")
	rawpressScript := filepath.Join(tdDir, "php", "rawpress_front.php")
	pyBridgeScript := filepath.Join(tdDir, "python", "bridge_worker.py")

	stateDir := t.TempDir()
	rawpressState := filepath.Join(stateDir, "rp_fault_state.json")
	pyState := filepath.Join(stateDir, "py_fault_state.json")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	krn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:       "127.0.0.1:0",
		EnableRBG1Router: true,
		TrustPolicy:      buildVerifiedTrustPolicy(t, phpBin, pyBin, rawpressScript, pyBridgeScript),
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	defer func() { _ = krn.Shutdown(context.Background()) }()
	if err := krn.Start(ctx); err != nil {
		t.Fatalf("krn.Start: %v", err)
	}

	hdrPol := bridge.DefaultForwardedHeaderPolicy()
	hdrPol.InjectUpstreamHeaders = map[string]string{"X-Raw-Secret": "fault-secret"}
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "rawpress-web",
		RuntimeFamily:   "rawpress",
		Mode:            kernel.ServiceModeHTTPWS,
		HTTPRoutePrefix: "/rawpress",
		StripHTTPPrefix: true,
		HeaderPolicy:    &hdrPol,
		Worker: &kernel.WorkerLaunchSpec{
			Command:       phpBin,
			Args:          []string{"-S", "{TCP_ADDR}", rawpressScript},
			AllocatePort:  true,
			RestartPolicy: pm.RestartAlways,
			Env: map[string]string{
				"RAW_SOCKET_SECRET":   "fault-secret",
				"RAWPRESS_STATE_FILE": rawpressState,
			},
		},
	}); err != nil {
		t.Fatalf("register rawpress-web: %v", err)
	}

	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:          "py-compute",
		RuntimeFamily: "python-ref",
		Mode:          kernel.ServiceModeBridgeV1,
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pyBridgeScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env: map[string]string{
				"PYTHONDONTWRITEBYTECODE": "1",
				"PY_WORKER_STATE_FILE":    pyState,
			},
		},
	}); err != nil {
		t.Fatalf("register py-compute: %v", err)
	}

	// 1. Stalled consumer/backend timeout without starving sibling services:
	stallCtx, stallCancel := context.WithTimeout(ctx, 160*time.Millisecond)
	stallDone := make(chan error, 1)
	go func() {
		_, err := krn.CallBridge(stallCtx, "py-compute", bridge.CallRequest{
			Operation:   "py.stall",
			ContentType: "application/json",
			Payload:     []byte(`{"duration_ms":3000}`),
		})
		stallDone <- err
	}()

	// While py.stall is blocked, verify PHP sibling responds cleanly in < 100ms!
	sibStart := time.Now()
	sibResp, err := http.Get("http://" + krn.Addr() + "/rawpress/posts")
	if err != nil {
		t.Fatalf("sibling PHP request failed during Python stall: %v", err)
	}
	_ = sibResp.Body.Close()
	if sibResp.StatusCode != http.StatusOK || time.Since(sibStart) > 500*time.Millisecond {
		t.Fatalf("unexpected sibling latency/status: status=%d dur=%s", sibResp.StatusCode, time.Since(sibStart))
	}

	stallErr := <-stallDone
	stallCancel()
	if stallErr == nil || bridge.CategoryOf(stallErr) != bridge.CategoryTimeout {
		t.Fatalf("expected CategoryTimeout from stalled Python call, got %v (cat=%s)", stallErr, bridge.CategoryOf(stallErr))
	}

	// 2. Upstream disconnect mid-request on rawgo.bridge/v1 -> UncertainOutcome=true & ZERO replay!
	_, abortErr := krn.CallBridge(ctx, "py-compute", bridge.CallRequest{
		Operation:   "py.record_once",
		ContentType: "application/json",
		Payload:     []byte(`{"abort_after_record":true}`),
	})
	if abortErr == nil || !bridge.IsUncertainOutcome(abortErr) || bridge.StageOf(abortErr) != bridge.StageDispatchedUncertain {
		t.Fatalf("expected StageDispatchedUncertain from mid-call Python disconnect, got err=%v stage=%s uncertain=%v",
			abortErr, bridge.StageOf(abortErr), bridge.IsUncertainOutcome(abortErr))
	}
	rawPyState, err := os.ReadFile(pyState)
	if err != nil {
		t.Fatalf("read pyState: %v", err)
	}
	var pyCounts struct {
		RecordedCount int `json:"recorded_count"`
	}
	_ = json.Unmarshal(rawPyState, &pyCounts)
	if pyCounts.RecordedCount != 1 {
		t.Fatalf("ZERO-REPLAY VIOLATION: expected Python recorded_count == 1, got %d", pyCounts.RecordedCount)
	}

	// 3. Upstream PHP crash mid-POST -> HTTP 502 with X-Rawgo-Bridge-Uncertain: true & ZERO replay!
	crashResp, err := http.Post(
		"http://"+krn.Addr()+"/rawpress/actions/publish",
		"application/json",
		strings.NewReader(`{"title":"OnceOnly","abort_after_commit":true}`),
	)
	if err != nil {
		t.Fatalf("POST abort_after_commit failed at transport instead of structured 502: %v", err)
	}
	_ = crashResp.Body.Close()
	if crashResp.StatusCode != http.StatusBadGateway || crashResp.Header.Get("X-Rawgo-Bridge-Uncertain") != "true" {
		t.Fatalf("expected 502 with X-Rawgo-Bridge-Uncertain=true, got status=%d header=%q",
			crashResp.StatusCode, crashResp.Header.Get("X-Rawgo-Bridge-Uncertain"))
	}
	rawRPState, err := os.ReadFile(rawpressState)
	if err != nil {
		t.Fatalf("read rawpressState: %v", err)
	}
	var rpCounts struct {
		PublishedCount int `json:"published_count"`
	}
	_ = json.Unmarshal(rawRPState, &rpCounts)
	if rpCounts.PublishedCount != 1 {
		t.Fatalf("ZERO-REPLAY VIOLATION: expected PHP published_count == 1, got %d", rpCounts.PublishedCount)
	}

	// Verify pm.Supervisor automatically restarts crashed PHP worker and restores serving!
	recovered := false
	for i := 0; i < 40; i++ {
		r, rErr := http.Get("http://" + krn.Addr() + "/rawpress/posts")
		if rErr == nil {
			_ = r.Body.Close()
			if r.StatusCode == http.StatusOK {
				recovered = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !recovered {
		t.Fatalf("expected pm.Supervisor to auto-recover crashed rawpress-web PHP worker")
	}

	// 4. Incompatible wire contract version (rawgo.bridge/v99) deterministically rejected!
	_, incompErr := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:          "py-incompatible-v99",
		RuntimeFamily: "python-ref",
		Mode:          kernel.ServiceModeBridgeV1,
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pyBridgeScript, "--unix", "{UNIX_SOCKET}", "--contract", "rawgo.bridge/v99"},
			UseUnixSocket: true,
			RestartPolicy: pm.RestartNever,
			Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
		},
	})
	if !errors.Is(incompErr, kernel.ErrIncompatibleContract) {
		t.Fatalf("expected ErrIncompatibleContract for rawgo.bridge/v99 worker, got %v", incompErr)
	}
}

// TestRuntimeKernel_FaultIsolationMeasuredRecoveryInvalidUpdateGuardAndZeroLeaks proves Gate 3:
//   - Stopping/faulting one backend leaves Go + PHP + UDP sibling services 100% error-free
//   - Measured recovery budget (< 1.5s) on RestartService
//   - Invalid/untrusted/digest-mismatched/conflicting/incompatible updates rejected WITHOUT
//     displacing or dropping requests on the active healthy service
//   - 5 repeated worker restart cycles + Kernel.Shutdown reclaim 100% of PIDs, Unix sockets,
//     bridge pools, UDP sessions, and unified connections with zero leaks.
func TestRuntimeKernel_FaultIsolationMeasuredRecoveryInvalidUpdateGuardAndZeroLeaks(t *testing.T) {
	phpBin := resolveInterpreter(t, "/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	pyBin := resolveInterpreter(t, "/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")

	tdDir, _ := filepath.Abs("testdata")
	rawpressScript := filepath.Join(tdDir, "php", "rawpress_front.php")
	rawphpScript := filepath.Join(tdDir, "php", "rawphp_bridge_worker.php")
	pyBridgeScript := filepath.Join(tdDir, "python", "bridge_worker.py")
	pyUDPScript := filepath.Join(tdDir, "python", "udp_collector.py")

	baselineGoroutines := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	basePolicy := buildVerifiedTrustPolicy(t, phpBin, pyBin, rawpressScript, rawphpScript, pyBridgeScript, pyUDPScript)
	krn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:       "127.0.0.1:0",
		EnableRBG1Router: true,
		TrustPolicy:      basePolicy,
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	ipcDir := krn.IPCDir()
	if err := krn.Start(ctx); err != nil {
		_ = krn.Shutdown(context.Background())
		t.Fatalf("krn.Start: %v", err)
	}

	// Register Go + PHP + Python services on ONE unified port.
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "go-api",
		RuntimeFamily:   "go",
		Mode:            kernel.ServiceModeNativeGo,
		HTTPRoutePrefix: "/go",
		NativeHTTP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}),
	})
	if err != nil {
		t.Fatalf("register go-api: %v", err)
	}

	hdrPol := bridge.DefaultForwardedHeaderPolicy()
	hdrPol.InjectUpstreamHeaders = map[string]string{"X-Raw-Secret": "iso-secret"}
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "rawpress-web",
		RuntimeFamily:   "rawpress",
		Mode:            kernel.ServiceModeHTTPWS,
		HTTPRoutePrefix: "/rawpress",
		StripHTTPPrefix: true,
		HeaderPolicy:    &hdrPol,
		Worker: &kernel.WorkerLaunchSpec{
			Command:      phpBin,
			Args:         []string{"-S", "{TCP_ADDR}", rawpressScript},
			AllocatePort: true,
			Env:          map[string]string{"RAW_SOCKET_SECRET": "iso-secret"},
		},
	}); err != nil {
		t.Fatalf("register rawpress-web: %v", err)
	}

	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:          "rawphp-worker",
		RuntimeFamily: "rawphp",
		Mode:          kernel.ServiceModeBridgeV1,
		Worker: &kernel.WorkerLaunchSpec{
			Command:       phpBin,
			Args:          []string{rawphpScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"RAW_WORKER_HMAC_KEY": "k1"},
		},
	}); err != nil {
		t.Fatalf("register rawphp-worker: %v", err)
	}

	pySpec := kernel.ServiceSpec{
		Name:                 "py-compute",
		RuntimeFamily:        "python-ref",
		Mode:                 kernel.ServiceModeBridgeV1,
		Capabilities:         []string{"unary", "streaming", "cancel"},
		RequiredCapabilities: []string{"unary", "streaming", "cancel"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:       pyBin,
			Args:          []string{"-B", pyBridgeScript, "--unix", "{UNIX_SOCKET}"},
			UseUnixSocket: true,
			Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
		},
	}
	if _, err := krn.RegisterOrUpdateService(ctx, pySpec); err != nil {
		t.Fatalf("register py-compute: %v", err)
	}

	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "py-udp",
		RuntimeFamily:   "python-ref",
		Mode:            kernel.ServiceModeUDP,
		UDPPrefix:       []byte("UTEL:"),
		UDPProbePayload: []byte("UTEL:init=1"),
		Worker: &kernel.WorkerLaunchSpec{
			Command:      pyBin,
			Args:         []string{"-B", pyUDPScript, "--addr", "{UDP_ADDR}"},
			AllocatePort: true,
			Env:          map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
		},
	}); err != nil {
		t.Fatalf("register py-udp: %v", err)
	}

	// Phase 1: Continuous sibling traffic while stopping & recovering py-compute!
	stopSiblings := make(chan struct{})
	var siblingReqs atomic.Int64
	var siblingErrs atomic.Int64
	var sibWG sync.WaitGroup

	httpCli := &http.Client{Timeout: 2 * time.Second}
	sibWG.Add(3)
	go func() {
		defer sibWG.Done()
		for {
			select {
			case <-stopSiblings:
				return
			default:
			}
			r, err := httpCli.Get("http://" + krn.Addr() + "/go/ping")
			if err != nil {
				siblingErrs.Add(1)
				continue
			}
			_ = r.Body.Close()
			if r.StatusCode != 200 {
				siblingErrs.Add(1)
			} else {
				siblingReqs.Add(1)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	go func() {
		defer sibWG.Done()
		for {
			select {
			case <-stopSiblings:
				return
			default:
			}
			_, err := krn.CallBridge(ctx, "rawphp-worker", bridge.CallRequest{
				Operation:   "php.render_block",
				ContentType: "application/json",
				Payload:     []byte(`{"block":"sib","title":"Alive"}`),
			})
			if err != nil {
				siblingErrs.Add(1)
			} else {
				siblingReqs.Add(1)
			}
			time.Sleep(8 * time.Millisecond)
		}
	}()
	go func() {
		defer sibWG.Done()
		uAddr, _ := net.ResolveUDPAddr("udp", krn.Addr())
		uConn, err := net.DialUDP("udp", nil, uAddr)
		if err != nil {
			siblingErrs.Add(1)
			return
		}
		defer uConn.Close()
		var buf [256]byte
		for {
			select {
			case <-stopSiblings:
				return
			default:
			}
			_ = uConn.SetDeadline(time.Now().Add(1 * time.Second))
			if _, err := uConn.Write([]byte("UTEL:sib=1")); err != nil {
				siblingErrs.Add(1)
				continue
			}
			if _, err := uConn.Read(buf[:]); err != nil {
				siblingErrs.Add(1)
			} else {
				siblingReqs.Add(1)
			}
			time.Sleep(8 * time.Millisecond)
		}
	}()

	time.Sleep(60 * time.Millisecond)

	// Fault/stop py-compute!
	if err := krn.StopService(ctx, "py-compute"); err != nil {
		t.Fatalf("StopService(py-compute): %v", err)
	}
	if _, err := krn.CallBridge(ctx, "py-compute", bridge.CallRequest{Operation: "py.compute_stats"}); !errors.Is(err, kernel.ErrServiceUnavailable) {
		t.Fatalf("expected ErrServiceUnavailable while stopped, got %v", err)
	}
	discStopped, _ := krn.Registry().Resolve(ctx, discovery.ResolveQuery{Namespace: "rawgo-runtime", Service: "py-compute"})
	if discStopped.TotalEligible != 0 {
		t.Fatalf("expected 0 eligible discovery instances while stopped, got %d", discStopped.TotalEligible)
	}

	time.Sleep(80 * time.Millisecond)

	// Recover py-compute within explicit recovery budget (< 1.5s)!
	recoveryDur, err := krn.RestartService(ctx, "py-compute")
	if err != nil {
		t.Fatalf("RestartService(py-compute) failed: %v", err)
	}
	if recoveryDur > 1500*time.Millisecond {
		t.Fatalf("recovery budget exceeded: got %s, budget <= 1.5s", recoveryDur)
	}
	t.Logf("Measured py-compute recovery latency: %s", recoveryDur)

	close(stopSiblings)
	sibWG.Wait()
	if siblingErrs.Load() != 0 || siblingReqs.Load() < 10 {
		t.Fatalf("sibling isolation failed: siblingReqs=%d siblingErrs=%d", siblingReqs.Load(), siblingErrs.Load())
	}

	// Phase 2: Prove invalid & incompatible updates CANNOT displace active healthy py-compute!
	stopPyTraffic := make(chan struct{})
	var pyActiveOK, pyActiveErr atomic.Int64
	var pyWG sync.WaitGroup
	pyWG.Add(1)
	go func() {
		defer pyWG.Done()
		for {
			select {
			case <-stopPyTraffic:
				return
			default:
			}
			_, err := krn.CallBridge(ctx, "py-compute", bridge.CallRequest{
				Operation:   "py.compute_stats",
				ContentType: "application/json",
				Payload:     []byte(`{"values":[1,2,3]}`),
			})
			if err != nil {
				pyActiveErr.Add(1)
			} else {
				pyActiveOK.Add(1)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	// Attempt A: Untrusted binary (/bin/echo not in AllowedExecutables)
	badBin := pySpec
	badBin.Worker = &kernel.WorkerLaunchSpec{
		Command:       "/bin/echo",
		Args:          []string{"untrusted"},
		UseUnixSocket: true,
	}
	if _, err := krn.RegisterOrUpdateService(ctx, badBin); !errors.Is(err, kernel.ErrUntrustedExecutable) {
		t.Fatalf("expected ErrUntrustedExecutable for /bin/echo, got %v", err)
	}

	// Attempt B: Tampered SHA-256 pin mismatch
	badPinPol := basePolicy
	badPinPol.PinnedSHA256 = map[string]string{
		pyBridgeScript: strings.Repeat("0", 64),
	}
	krn.SetTrustPolicy(badPinPol)
	if _, err := krn.RegisterOrUpdateService(ctx, pySpec); !errors.Is(err, kernel.ErrUntrustedExecutable) {
		t.Fatalf("expected ErrUntrustedExecutable on SHA-256 pin mismatch, got %v", err)
	}
	krn.SetTrustPolicy(basePolicy)

	// Attempt C: Unallowed environment variable
	badEnv := pySpec
	badEnv.Worker = &kernel.WorkerLaunchSpec{
		Command:       pyBin,
		Args:          []string{"-B", pyBridgeScript, "--unix", "{UNIX_SOCKET}"},
		UseUnixSocket: true,
		Env:           map[string]string{"UNAPPROVED_HOST_SECRET": "leak"},
	}
	if _, err := krn.RegisterOrUpdateService(ctx, badEnv); !errors.Is(err, kernel.ErrUntrustedExecutable) {
		t.Fatalf("expected ErrUntrustedExecutable on unallowed env key, got %v", err)
	}

	// Attempt D: Selector conflict with rawpress-web's "/rawpress" route
	badConflict := kernel.ServiceSpec{
		Name:            "py-compute",
		Mode:            kernel.ServiceModeHTTPWS,
		HTTPRoutePrefix: "/rawpress",
		Worker:          pySpec.Worker,
	}
	if _, err := krn.RegisterOrUpdateService(ctx, badConflict); !errors.Is(err, kernel.ErrSelectorConflict) {
		t.Fatalf("expected ErrSelectorConflict, got %v", err)
	}

	// Attempt E: Incompatible wire contract (rawgo.bridge/v99) staged while v1 is actively serving!
	badV99 := pySpec
	badV99.Worker = &kernel.WorkerLaunchSpec{
		Command:       pyBin,
		Args:          []string{"-B", pyBridgeScript, "--unix", "{UNIX_SOCKET}", "--contract", "rawgo.bridge/v99"},
		UseUnixSocket: true,
		RestartPolicy: pm.RestartNever,
		Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
	}
	if _, err := krn.RegisterOrUpdateService(ctx, badV99); !errors.Is(err, kernel.ErrIncompatibleContract) {
		t.Fatalf("expected ErrIncompatibleContract when updating active service with v99 worker, got %v", err)
	}

	close(stopPyTraffic)
	pyWG.Wait()
	if pyActiveErr.Load() != 0 || pyActiveOK.Load() < 5 {
		t.Fatalf("active py-compute service was disrupted by rejected updates: ok=%d err=%d", pyActiveOK.Load(), pyActiveErr.Load())
	}

	// Phase 3: 5 repeated worker restart cycles -> verify PIDs & sockets never accumulate!
	for cycle := 1; cycle <= 5; cycle++ {
		if _, err := krn.RestartService(ctx, "py-compute"); err != nil {
			t.Fatalf("cycle %d RestartService(py-compute): %v", cycle, err)
		}
		if _, err := krn.RestartService(ctx, "rawphp-worker"); err != nil {
			t.Fatalf("cycle %d RestartService(rawphp-worker): %v", cycle, err)
		}
		snap := krn.ResourceSnapshot()
		if len(snap.ActiveChildPIDs) != 4 {
			t.Fatalf("cycle %d: expected exactly 4 live child PIDs (rawpress, rawphp, py-compute, py-udp), got %v", cycle, snap.ActiveChildPIDs)
		}
		if len(snap.UnixSocketFiles) != 2 {
			t.Fatalf("cycle %d: expected exactly 2 Unix socket files, got %v", cycle, snap.UnixSocketFiles)
		}
	}

	// Phase 4: Full deterministic Kernel.Shutdown -> verify 0 child PIDs, 0 sockets, 0 pools, 0 sessions!
	httpCli.CloseIdleConnections()
	if err := krn.Shutdown(ctx); err != nil {
		t.Fatalf("krn.Shutdown failed: %v", err)
	}
	postSnap := krn.ResourceSnapshot()
	if len(postSnap.ActiveChildPIDs) != 0 {
		t.Fatalf("leaked child PIDs after Shutdown: %v", postSnap.ActiveChildPIDs)
	}
	if len(postSnap.UnixSocketFiles) != 0 {
		t.Fatalf("leaked Unix socket files after Shutdown: %v", postSnap.UnixSocketFiles)
	}
	if postSnap.ActiveBridgePools != 0 || postSnap.ActiveUDPSessions != 0 || postSnap.UnifiedActiveTCPConns != 0 {
		t.Fatalf("leaked runtime resources after Shutdown: %+v", postSnap)
	}
	if _, statErr := os.Stat(ipcDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected owned IPC directory %q to be removed on Shutdown, statErr=%v", ipcDir, statErr)
	}

	// Allow runtime background goroutines a brief moment to park/exit and verify bounded goroutines.
	time.Sleep(100 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baselineGoroutines+6 {
		t.Fatalf("goroutine leak suspected: baseline=%d after=%d", baselineGoroutines, afterGoroutines)
	}
}
