package runtime_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawgo-runtime/kernel"
	"github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func resolveSiblingFrameworkRoot(envKey, relFallback, markerRel string) string {
	if fromEnv := strings.TrimSpace(os.Getenv(envKey)); fromEnv != "" {
		if st, err := os.Stat(filepath.Join(fromEnv, markerRel)); err == nil && !st.IsDir() {
			abs, aErr := filepath.Abs(fromEnv)
			if aErr == nil {
				return abs
			}
			return fromEnv
		}
		return ""
	}
	abs, err := filepath.Abs(relFallback)
	if err != nil {
		return ""
	}
	if st, sErr := os.Stat(filepath.Join(abs, markerRel)); sErr == nil && !st.IsDir() {
		return abs
	}
	return ""
}

// buildRPU1PingProbe constructs a valid 24-byte RawPy RPU1 v1 PING datagram:
// !4sBBBBQHH ("RPU1", ver=1, msg_type=5 PING, flags=0, route_len=0, req_id=1, status=0, payload_len=4) + "ping".
func buildRPU1PingProbe() []byte {
	var pkt [24]byte
	copy(pkt[0:4], "RPU1")
	pkt[4] = 1 // version = 1
	pkt[5] = 5 // msg_type = PING
	pkt[6] = 0 // flags = 0
	pkt[7] = 0 // route_len = 0
	binary.BigEndian.PutUint64(pkt[8:16], 1)
	binary.BigEndian.PutUint16(pkt[16:18], 0)
	binary.BigEndian.PutUint16(pkt[18:20], 4)
	copy(pkt[20:24], "ping")
	return pkt[:]
}

// callRFC6455TextWS performs a zero-dependency RFC 6455 HTTP/1.1 WebSocket upgrade, sends one
// masked UTF-8 text frame, reads one unmasked server text frame, and closes cleanly.
func callRFC6455TextWS(ctx context.Context, addr, reqPath, textMsg string) (string, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", fmt.Errorf("dial %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	}

	var keyRaw [16]byte
	if _, err := rand.Read(keyRaw[:]); err != nil {
		return "", err
	}
	secKey := base64.StdEncoding.EncodeToString(keyRaw[:])
	sum := sha1.Sum([]byte(secKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	wantAccept := base64.StdEncoding.EncodeToString(sum[:])

	handshake := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n",
		reqPath, addr, secKey,
	)
	if _, err := io.WriteString(conn, handshake); err != nil {
		return "", fmt.Errorf("write upgrade request: %w", err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		return "", fmt.Errorf("read upgrade response: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return "", fmt.Errorf("expected 101 Switching Protocols, got %d", resp.StatusCode)
	}
	if gotAccept := strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")); gotAccept != wantAccept {
		return "", fmt.Errorf("Sec-WebSocket-Accept mismatch: got %q want %q", gotAccept, wantAccept)
	}

	payload := []byte(textMsg)
	if len(payload) > 125 {
		return "", fmt.Errorf("test helper supports <=125B client frame, got %d", len(payload))
	}
	var maskKey [4]byte
	_, _ = rand.Read(maskKey[:])
	frame := make([]byte, 0, 6+len(payload))
	frame = append(frame, 0x81, byte(0x80|len(payload)))
	frame = append(frame, maskKey[:]...)
	for i, b := range payload {
		frame = append(frame, b^maskKey[i%4])
	}
	if _, err := conn.Write(frame); err != nil {
		return "", fmt.Errorf("write ws frame: %w", err)
	}

	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return "", fmt.Errorf("read ws frame header: %w", err)
	}
	opcode := hdr[0] & 0x0F
	if opcode != 0x01 {
		return "", fmt.Errorf("expected text opcode 0x1, got 0x%x", opcode)
	}
	masked := (hdr[1] & 0x80) != 0
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return "", err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return "", err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var srvMask [4]byte
	if masked {
		if _, err := io.ReadFull(br, srvMask[:]); err != nil {
			return "", err
		}
	}
	replyBytes := make([]byte, length)
	if _, err := io.ReadFull(br, replyBytes); err != nil {
		return "", fmt.Errorf("read ws payload: %w", err)
	}
	if masked {
		for i := range replyBytes {
			replyBytes[i] ^= srvMask[i%4]
		}
	}

	// Best-effort normal close frame (masked, empty).
	_, _ = conn.Write([]byte{0x88, 0x80, 1, 2, 3, 4})
	return string(replyBytes), nil
}

// TestRealCheckedOutFrameworksAndNonWebWorkloadsSimultaneousUnifiedPort exercises the REAL
// checked-out sibling frameworks (RawPHP, RawPress, and RawPy web + non-web RPT1/RPU1) through
// their authentic application bootstraps concurrently on ONE single rawgo-unified IP:port without
// mutating a single file in any sibling repository.
func TestRealCheckedOutFrameworksAndNonWebWorkloadsSimultaneousUnifiedPort(t *testing.T) {
	phpBin := resolveRuntimeBin("/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	phpFPMBin := resolveRuntimeBin("/usr/local/opt/php@8.4/sbin/php-fpm", "/usr/local/opt/php/sbin/php-fpm", "php-fpm")
	pyBin := resolveRuntimeBin("/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")
	if phpBin == "" || phpFPMBin == "" || pyBin == "" {
		t.Skipf("skipping real sibling framework profile: missing runtime interpreter (php=%q php-fpm=%q python3=%q)", phpBin, phpFPMBin, pyBin)
	}

	rawphpRoot := resolveSiblingFrameworkRoot("RAWGO_RAWPHP_ROOT", filepath.Join("..", "..", "..", "..", "php", "rawphp"), filepath.Join("packages", "mvc", "autoload.php"))
	rawpressRoot := resolveSiblingFrameworkRoot("RAWGO_RAWPRESS_ROOT", filepath.Join("..", "..", "..", "..", "php", "rawpress"), filepath.Join("bootstrap", "app.php"))
	rawpyRoot := resolveSiblingFrameworkRoot("RAWGO_RAWPY_ROOT", filepath.Join("..", "..", "..", "..", "python", "RawPy"), filepath.Join("examples", "inventory_app", "app.py"))
	if rawphpRoot == "" || rawpressRoot == "" || rawpyRoot == "" {
		t.Skipf("skipping real sibling framework profile: checkout unavailable (rawphp=%q rawpress=%q rawpy=%q)", rawphpRoot, rawpressRoot, rawpyRoot)
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	rawphpDaemonScript := filepath.Join(wd, "testdata", "php", "real_rawphp_mvc_daemon.php")
	rawpressRunnerScript := filepath.Join(wd, "testdata", "php", "real_rawpress_runner.php")
	rawpyMVCRunnerScript := filepath.Join(wd, "testdata", "python", "real_rawpy_mvc_runner.py")
	rawpyNonWebScript := filepath.Join(wd, "testdata", "python", "real_rawpy_nonweb_workers.py")

	// Short Unix socket & ephemeral storage root in /tmp (macOS sun_path <= 104 chars).
	shortDir, err := os.MkdirTemp("/tmp", "rgreal-*")
	if err != nil {
		t.Fatalf("MkdirTemp /tmp: %v", err)
	}
	defer func() { _ = os.RemoveAll(shortDir) }()
	if canon, cErr := filepath.EvalSymlinks(shortDir); cErr == nil {
		shortDir = canon
	}

	rawphpTmp := filepath.Join(shortDir, "rawphp-tmp")
	rawpressStorage := filepath.Join(shortDir, "rawpress-storage")
	rawpyTmp := filepath.Join(shortDir, "rawpy-tmp")
	for _, d := range []string{rawphpTmp, rawpressStorage, rawpyTmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("MkdirAll(%s): %v", d, err)
		}
	}

	// Prepare php-fpm pool config pointing at real_rawpress_runner.php with ephemeral storage env.
	fpmSock := filepath.Join(shortDir, "rawpress-fpm.sock")
	fpmConf := filepath.Join(shortDir, "rawpress-fpm.conf")
	fpmSecret := "rawpress-fpm-bridge-token-9f8e"
	fpmConfContent := fmt.Sprintf(`[global]
pid = %s/php-fpm.pid
error_log = %s/php-fpm.err.log
daemonize = no

[rawpress]
listen = %s
pm = static
pm.max_children = 2
catch_workers_output = yes
clear_env = no
env[RAWPRESS_ROOT] = %s
env[RAWPRESS_STORAGE_DIR] = %s
env[RAW_SOCKET_SECRET] = %s
`, shortDir, shortDir, fpmSock, rawpressRoot, rawpressStorage, fpmSecret)
	if err := os.WriteFile(fpmConf, []byte(fpmConfContent), 0o600); err != nil {
		t.Fatalf("write rawpress-fpm.conf: %v", err)
	}

	pins := make(map[string]string)
	for _, target := range []string{
		phpBin,
		phpFPMBin,
		pyBin,
		rawphpDaemonScript,
		rawpressRunnerScript,
		rawpyMVCRunnerScript,
		rawpyNonWebScript,
		fpmConf,
	} {
		sum, hErr := kernel.FileSHA256Hex(target)
		if hErr != nil {
			t.Fatalf("FileSHA256Hex(%s): %v", target, hErr)
		}
		pins[target] = sum
	}

	destPol := bridge.DefaultLocalWorkerPolicy()
	destPol.AllowedUnixSocketPrefixes = []string{shortDir}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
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
			AllowedEnvKeys: []string{
				"PYTHONDONTWRITEBYTECODE",
				"RAWPHP_ROOT",
				"RAWPHP_TMP_DIR",
				"RAWPRESS_ROOT",
				"RAWPRESS_STORAGE_DIR",
				"RAWPY_ROOT",
				"RAWPY_TMP_DIR",
			},
			SecretEnvKeys: []string{
				"RAW_SOCKET_SECRET",
			},
		},
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = krn.Shutdown(shutCtx)
	}()

	// Native Go HTTP + WebSocket + TCP Envelope v1 + UDP Envelope v1 on the shared unified server.
	uSrv := krn.UnifiedServer()
	uSrv.WS().On("go.ping", func(c *unified.WSContext) error {
		return c.Reply(200, map[string]any{"runtime": "go", "port": krn.Port()})
	})
	uSrv.TCP().Route("GO.CHECK :id", func(c *unified.TCPContext) error {
		return c.ReplyJSON(200, map[string]any{"runtime": "go-tcp", "id": c.Param("id"), "port": krn.Port()})
	})
	uSrv.UDP().Route("GO.PULSE :id", func(c *unified.UDPContext) error {
		return c.ReplyJSON(unified.UDPStatusOK, map[string]any{"runtime": "go-udp", "id": c.Param("id"), "port": krn.Port()})
	})

	if err := krn.Start(ctx); err != nil {
		t.Fatalf("krn.Start: %v", err)
	}
	sharedAddr := krn.Addr()
	if uSrv.TCPAddr().String() != uSrv.UDPAddr().String() {
		t.Fatalf("expected identical TCP and UDP bound address, got TCP=%s UDP=%s", uSrv.TCPAddr(), uSrv.UDPAddr())
	}

	// 1. Register Native Go HTTP service
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "go-core",
		RuntimeFamily:   "go",
		Version:         "1.0.0",
		Mode:            kernel.ServiceModeNativeGo,
		HTTPRoutePrefix: "/go",
		Capabilities:    []string{"http", "ws", "tcp-v1", "udp-v1"},
		NativeHTTP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"ok":true,"framework":"RawGo","port":%d}`, krn.Port())
		}),
	}); err != nil {
		t.Fatalf("register go-core: %v", err)
	}

	// 2. Register REAL RawPHP (RawPHP\Mvc\Application v1.2.0 + Validator + HttpServer)
	rawphpSecret := "rawphp-mvc-bridge-token-7a6b"
	rawphpHdrPol := bridge.DefaultForwardedHeaderPolicy()
	rawphpHdrPol.InjectUpstreamHeaders = map[string]string{"X-Raw-Secret": rawphpSecret}
	rawphpStatus, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:             "rawphp-mvc",
		RuntimeFamily:    "rawphp",
		Version:          "1.2.0",
		Mode:             kernel.ServiceModeHTTPWS,
		HTTPRoutePrefix:  "/rawphp",
		StripHTTPPrefix:  true,
		HeaderPolicy:     &rawphpHdrPol,
		ReadinessTimeout: 20 * time.Second,
		Capabilities:     []string{"http", "rawphp-mvc", "rawphp-validation"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:        phpBin,
			Args:           []string{rawphpDaemonScript, "--addr", "{TCP_ADDR}"},
			AllocatePort:   true,
			StartupTimeout: 20 * time.Second,
			Env: map[string]string{
				"RAWPHP_ROOT":       rawphpRoot,
				"RAWPHP_TMP_DIR":    rawphpTmp,
				"RAW_SOCKET_SECRET": rawphpSecret,
			},
		},
	})
	if err != nil {
		t.Fatalf("register rawphp-mvc: %v", err)
	}

	// 3. Register REAL RawPress (Laravel 12 + Jetstream + Livewire 3 over supervised php-fpm FastCGI v1)
	rawpressHdrPol := bridge.DefaultForwardedHeaderPolicy()
	rawpressHdrPol.InjectUpstreamHeaders = map[string]string{"X-Raw-Secret": fpmSecret}
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                  "rawpress-fpm",
		RuntimeFamily:         "rawpress",
		Version:               "1.0.0",
		Mode:                  kernel.ServiceModeFastCGI,
		HTTPRoutePrefix:       "/rawpress",
		StripHTTPPrefix:       true,
		HeaderPolicy:          &rawpressHdrPol,
		FastCGIDocumentRoot:   filepath.Dir(rawpressRunnerScript),
		FastCGIScriptFilename: rawpressRunnerScript,
		StaticTarget:          &bridge.TargetEndpoint{Network: "unix", Address: fpmSock},
		ReadinessTimeout:      25 * time.Second,
		Capabilities:          []string{"fastcgi", "laravel-12", "jetstream", "livewire-3"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:        phpFPMBin,
			Args:           []string{"-F", "-y", fpmConf, "-p", shortDir},
			StartupTimeout: 25 * time.Second,
		},
	}); err != nil {
		t.Fatalf("register rawpress-fpm: %v", err)
	}

	// 4. Register REAL RawPy Web/MVC + WebSocket (examples/inventory_app seeded SQLite + /ws/inventory)
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:             "rawpy-mvc",
		RuntimeFamily:    "rawpy",
		Version:          "0.1.0rc1",
		Mode:             kernel.ServiceModeHTTPWS,
		HTTPRoutePrefix:  "/rawpy",
		StripHTTPPrefix:  true,
		ReadinessTimeout: 35 * time.Second,
		Capabilities:     []string{"http", "websocket", "rawpy-mvc", "rawpy-db-sqlite"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:        pyBin,
			Args:           []string{"-B", rawpyMVCRunnerScript, "--addr", "{TCP_ADDR}"},
			AllocatePort:   true,
			StartupTimeout: 35 * time.Second,
			Env: map[string]string{
				"PYTHONDONTWRITEBYTECODE": "1",
				"RAWPY_ROOT":              rawpyRoot,
				"RAWPY_TMP_DIR":           rawpyTmp,
			},
		},
	}); err != nil {
		t.Fatalf("register rawpy-mvc: %v", err)
	}

	// 5. Dynamically register REAL RawPy Non-Web RPT1 TCP Worker + RPU1 UDP Collector via public APIs!
	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:             "rawpy-tcp-rpt1",
		RuntimeFamily:    "rawpy",
		Version:          "0.1.0rc1",
		Mode:             kernel.ServiceModeRawTCP,
		TCPPrefix:        []byte("RPT1"),
		ReadinessTimeout: 20 * time.Second,
		Capabilities:     []string{"tcp-rpt1", "rpc", "streaming"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:        pyBin,
			Args:           []string{"-B", rawpyNonWebScript, "--mode", "tcp-server", "--addr", "{TCP_ADDR}"},
			AllocatePort:   true,
			StartupTimeout: 20 * time.Second,
			Env: map[string]string{
				"PYTHONDONTWRITEBYTECODE": "1",
				"RAWPY_ROOT":              rawpyRoot,
			},
		},
	}); err != nil {
		t.Fatalf("register rawpy-tcp-rpt1: %v", err)
	}

	if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:                "rawpy-udp-rpu1",
		RuntimeFamily:       "rawpy",
		Version:             "0.1.0rc1",
		Mode:                kernel.ServiceModeUDP,
		UDPPrefix:           []byte("RPU1"),
		UDPMaxDatagramBytes: 2048,
		UDPMaxAmplification: 4,
		UDPProbePayload:     buildRPU1PingProbe(),
		ReadinessTimeout:    20 * time.Second,
		Capabilities:        []string{"udp-rpu1", "hmac-sha256", "telemetry"},
		Worker: &kernel.WorkerLaunchSpec{
			Command:        pyBin,
			Args:           []string{"-B", rawpyNonWebScript, "--mode", "udp-server", "--addr", "{UDP_ADDR}"},
			AllocatePort:   true,
			StartupTimeout: 20 * time.Second,
			Env: map[string]string{
				"PYTHONDONTWRITEBYTECODE": "1",
				"RAWPY_ROOT":              rawpyRoot,
			},
		},
	}); err != nil {
		t.Fatalf("register rawpy-udp-rpu1: %v", err)
	}

	// Confirm all 6 services are registered and ready in rawgo-discovery.
	for _, svc := range []string{"go-core", "rawphp-mvc", "rawpress-fpm", "rawpy-mvc", "rawpy-tcp-rpt1", "rawpy-udp-rpu1"} {
		res, dErr := krn.Registry().Resolve(ctx, discovery.ResolveQuery{
			Namespace: "rawgo-runtime",
			Service:   svc,
		})
		if dErr != nil || res.TotalEligible != 1 {
			t.Fatalf("discovery resolve(%s) = eligible %d, err %v", svc, res.TotalEligible, dErr)
		}
	}

	noRedirectClient := &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Verify direct spoofed request to upstream RawPHP daemon is rejected 401!
	rawphpUpstream := strings.TrimPrefix(rawphpStatus.Target, "tcp://")
	spoofReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+rawphpUpstream+"/identity", nil)
	spoofReq.Header.Set("X-Raw-Secret", "forged-attacker-secret")
	spoofResp, err := noRedirectClient.Do(spoofReq)
	if err != nil {
		t.Fatalf("direct spoof probe to RawPHP failed: %v", err)
	}
	_ = spoofResp.Body.Close()
	if spoofResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 from direct spoofed RawPHP probe, got %d", spoofResp.StatusCode)
	}

	// Exercise ALL real frameworks + non-web workloads SIMULTANEOUSLY on sharedAddr!
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	pushErr := func(err error) {
		if err != nil {
			select {
			case errCh <- err:
			default:
			}
		}
	}

	// Worker A: Real RawPHP MVC + Validation (spoof stripping, 422 validation error, 201 order creation)
	wg.Add(1)
	go func() {
		defer wg.Done()
		idReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+sharedAddr+"/rawphp/identity", nil)
		idReq.Header.Set("X-Raw-Secret", "attacker-spoof-attempt")
		idResp, err := noRedirectClient.Do(idReq)
		if err != nil {
			pushErr(fmt.Errorf("rawphp identity GET: %w", err))
			return
		}
		idBody, _ := io.ReadAll(idResp.Body)
		_ = idResp.Body.Close()
		if idResp.StatusCode != http.StatusOK {
			pushErr(fmt.Errorf("rawphp identity status=%d body=%s", idResp.StatusCode, string(idBody)))
			return
		}
		var idJSON map[string]any
		if err := json.Unmarshal(idBody, &idJSON); err != nil {
			pushErr(fmt.Errorf("rawphp identity json: %w", err))
			return
		}
		if idJSON["framework"] != "RawPHP" || idJSON["secret_verified"] != true {
			pushErr(fmt.Errorf("unexpected rawphp identity payload: %v", idJSON))
			return
		}

		// Invalid order -> expect 422 from RawPHP\Validation\Validator
		badReq, _ := http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			"http://"+sharedAddr+"/rawphp/orders",
			bytes.NewBufferString(`{"sku":"x","quantity":"not-an-int"}`),
		)
		badReq.Header.Set("Content-Type", "application/json")
		badResp, err := noRedirectClient.Do(badReq)
		if err != nil {
			pushErr(fmt.Errorf("rawphp invalid order POST: %w", err))
			return
		}
		badBody, _ := io.ReadAll(badResp.Body)
		_ = badResp.Body.Close()
		if badResp.StatusCode != http.StatusUnprocessableEntity {
			pushErr(fmt.Errorf("expected RawPHP 422 validation failure, got %d (%s)", badResp.StatusCode, string(badBody)))
			return
		}

		// Valid order -> expect 201 with trimmed+uppercased SKU and coerced integer quantity
		goodReq, _ := http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			"http://"+sharedAddr+"/rawphp/orders",
			bytes.NewBufferString(`{"sku":"  rawgo-kit-01  ","quantity":"7"}`),
		)
		goodReq.Header.Set("Content-Type", "application/json")
		goodResp, err := noRedirectClient.Do(goodReq)
		if err != nil {
			pushErr(fmt.Errorf("rawphp valid order POST: %w", err))
			return
		}
		goodBody, _ := io.ReadAll(goodResp.Body)
		_ = goodResp.Body.Close()
		if goodResp.StatusCode != http.StatusCreated {
			pushErr(fmt.Errorf("expected RawPHP 201 Created, got %d (%s)", goodResp.StatusCode, string(goodBody)))
			return
		}
		var goodJSON struct {
			OK    bool `json:"ok"`
			Order struct {
				SKU      string `json:"sku"`
				Quantity int    `json:"quantity"`
			} `json:"order"`
			TotalOrders int `json:"total_orders"`
		}
		if err := json.Unmarshal(goodBody, &goodJSON); err != nil {
			pushErr(fmt.Errorf("rawphp valid order json: %w", err))
			return
		}
		if !goodJSON.OK || goodJSON.Order.SKU != "RAWGO-KIT-01" || goodJSON.Order.Quantity != 7 || goodJSON.TotalOrders != 1 {
			pushErr(fmt.Errorf("unexpected RawPHP order response: %s", string(goodBody)))
			return
		}
	}()

	// Worker B: Real RawPress over pooled php-fpm FastCGI v1 (/rawpress/up, /rawpress/, /rawpress/dashboard)
	wg.Add(1)
	go func() {
		defer wg.Done()
		upResp, err := noRedirectClient.Get("http://" + sharedAddr + "/rawpress/up")
		if err != nil {
			pushErr(fmt.Errorf("rawpress /up GET: %w", err))
			return
		}
		upBody, _ := io.ReadAll(upResp.Body)
		_ = upResp.Body.Close()
		if upResp.StatusCode != http.StatusOK {
			pushErr(fmt.Errorf("rawpress /up status=%d body=%s", upResp.StatusCode, string(upBody)))
			return
		}
		if upResp.Header.Get("X-RawGo-Framework") != "RawPress" || upResp.Header.Get("X-RawGo-PHP-SAPI") != "fpm-fcgi" {
			pushErr(fmt.Errorf("unexpected RawPress headers: %v", upResp.Header))
			return
		}

		homeResp, err := noRedirectClient.Get("http://" + sharedAddr + "/rawpress/")
		if err != nil {
			pushErr(fmt.Errorf("rawpress / GET: %w", err))
			return
		}
		homeBody, _ := io.ReadAll(homeResp.Body)
		_ = homeResp.Body.Close()
		if homeResp.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(string(homeBody)), "<html") {
			pushErr(fmt.Errorf("rawpress / status=%d len=%d", homeResp.StatusCode, len(homeBody)))
			return
		}

		dashResp, err := noRedirectClient.Get("http://" + sharedAddr + "/rawpress/dashboard")
		if err != nil {
			pushErr(fmt.Errorf("rawpress /dashboard GET: %w", err))
			return
		}
		_ = dashResp.Body.Close()
		if dashResp.StatusCode != http.StatusFound || !strings.Contains(dashResp.Header.Get("Location"), "/login") {
			pushErr(fmt.Errorf("expected RawPress Sanctum/Jetstream 302 -> /login on /dashboard, got %d Location=%q", dashResp.StatusCode, dashResp.Header.Get("Location")))
			return
		}
	}()

	// Worker C: Real RawPy Web/MVC (/rawpy/healthz, /rawpy/login) + RFC 6455 WebSocket (/rawpy/ws/inventory)
	wg.Add(1)
	go func() {
		defer wg.Done()
		hzResp, err := noRedirectClient.Get("http://" + sharedAddr + "/rawpy/healthz")
		if err != nil {
			pushErr(fmt.Errorf("rawpy /healthz GET: %w", err))
			return
		}
		hzBody, _ := io.ReadAll(hzResp.Body)
		_ = hzResp.Body.Close()
		if hzResp.StatusCode != http.StatusOK {
			pushErr(fmt.Errorf("rawpy /healthz status=%d body=%s", hzResp.StatusCode, string(hzBody)))
			return
		}
		var hzJSON map[string]any
		if err := json.Unmarshal(hzBody, &hzJSON); err != nil || hzJSON["status"] != "ok" {
			pushErr(fmt.Errorf("unexpected rawpy /healthz payload: %s", string(hzBody)))
			return
		}

		loginResp, err := noRedirectClient.Get("http://" + sharedAddr + "/rawpy/login")
		if err != nil {
			pushErr(fmt.Errorf("rawpy /login GET: %w", err))
			return
		}
		loginBody, _ := io.ReadAll(loginResp.Body)
		_ = loginResp.Body.Close()
		if loginResp.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(string(loginBody)), "csrf") {
			pushErr(fmt.Errorf("unexpected rawpy /login status=%d", loginResp.StatusCode))
			return
		}

		wsReply, err := callRFC6455TextWS(ctx, sharedAddr, "/rawpy/ws/inventory", "summary")
		if err != nil {
			pushErr(fmt.Errorf("rawpy /ws/inventory upgrade/call failed: %w", err))
			return
		}
		var wsJSON struct {
			Type    string         `json:"type"`
			Summary map[string]any `json:"summary"`
		}
		if err := json.Unmarshal([]byte(wsReply), &wsJSON); err != nil {
			pushErr(fmt.Errorf("rawpy /ws/inventory json decode: %w (%s)", err, wsReply))
			return
		}
		totalProds, _ := wsJSON.Summary["total_products"].(float64)
		if wsJSON.Type != "inventory.summary" || totalProds < 1 {
			pushErr(fmt.Errorf("unexpected rawpy /ws/inventory reply: %s", wsReply))
			return
		}
	}()

	// Worker D: Real RawPy Non-Web AsyncTCPClient (RPT1) + AsyncUDPClient (RPU1 + HMAC-SHA256) against sharedAddr!
	wg.Add(1)
	go func() {
		defer wg.Done()
		cmd := exec.CommandContext(ctx, pyBin, "-B", rawpyNonWebScript, "--mode", "verify-clients", "--addr", sharedAddr)
		cmd.Env = []string{
			"PATH=/usr/local/bin:/usr/bin:/bin",
			"PYTHONDONTWRITEBYTECODE=1",
			"RAWPY_ROOT=" + rawpyRoot,
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			pushErr(fmt.Errorf("rawpy non-web client verifier failed: %w\noutput: %s", err, string(out)))
			return
		}
		var ver struct {
			OK         bool `json:"ok"`
			TCPRPT1    struct {
				Unary struct {
					OK   bool    `json:"ok"`
					Sum  float64 `json:"sum"`
					Mean float64 `json:"mean"`
				} `json:"unary"`
				StreamChunks int `json:"stream_chunks"`
			} `json:"tcp_rpt1"`
			UDPRPU1 struct {
				Snapshot struct {
					OK              bool    `json:"ok"`
					IngestedPackets int     `json:"ingested_packets"`
					OnewayPackets   int     `json:"oneway_packets"`
					MetricsSum      float64 `json:"metrics_sum"`
				} `json:"snapshot"`
			} `json:"udp_rpu1"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &ver); err != nil {
			pushErr(fmt.Errorf("rawpy non-web verifier JSON parse failed: %w (%s)", err, string(out)))
			return
		}
		if !ver.OK || !ver.TCPRPT1.Unary.OK || ver.TCPRPT1.Unary.Sum != 100.0 || ver.TCPRPT1.StreamChunks != 4 {
			pushErr(fmt.Errorf("unexpected RPT1 result: %s", string(out)))
			return
		}
		if !ver.UDPRPU1.Snapshot.OK || ver.UDPRPU1.Snapshot.IngestedPackets != 2 || ver.UDPRPU1.Snapshot.OnewayPackets != 1 || ver.UDPRPU1.Snapshot.MetricsSum != 40.0 {
			pushErr(fmt.Errorf("unexpected RPU1 result: %s", string(out)))
			return
		}
	}()

	// Worker E: Native Go HTTP + WebSocket + TCP Envelope v1 + UDP Envelope v1 concurrently on sharedAddr!
	wg.Add(1)
	go func() {
		defer wg.Done()
		wsCli, err := unified.DialWS(ctx, "ws://"+sharedAddr+"/ws", unified.DefaultWSClientConfig())
		if err != nil {
			pushErr(fmt.Errorf("go DialWS: %w", err))
			return
		}
		defer wsCli.Close(unified.CloseNormalClosure, "done")

		tcpCli, err := unified.NewTCPClient(unified.DefaultTCPClientConfig(sharedAddr))
		if err != nil {
			pushErr(fmt.Errorf("go NewTCPClient: %w", err))
			return
		}
		defer tcpCli.Close()

		udpCli, err := unified.NewUDPClient(unified.DefaultUDPClientConfig(sharedAddr))
		if err != nil {
			pushErr(fmt.Errorf("go NewUDPClient: %w", err))
			return
		}
		defer udpCli.Close()

		for i := 0; i < 4; i++ {
			r, err := noRedirectClient.Get("http://" + sharedAddr + "/go/status")
			if err != nil {
				pushErr(fmt.Errorf("go HTTP GET: %w", err))
				return
			}
			_ = r.Body.Close()
			if r.StatusCode != http.StatusOK {
				pushErr(fmt.Errorf("go HTTP status=%d", r.StatusCode))
				return
			}
			if env, err := wsCli.Call(ctx, "go.ping", nil); err != nil || env.Status != 200 {
				pushErr(fmt.Errorf("go WS Call err=%v env=%v", err, env))
				return
			}
			var tcpRes map[string]any
			if _, err := tcpCli.CallJSON(ctx, fmt.Sprintf("GO.CHECK c%d", i), nil, &tcpRes); err != nil {
				pushErr(fmt.Errorf("go TCP CallJSON: %w", err))
				return
			}
			if _, err := udpCli.Call(ctx, unified.UDPRequest{
				Route:      fmt.Sprintf("GO.PULSE p%d", i),
				Payload:    []byte("1"),
				Idempotent: true,
			}); err != nil {
				pushErr(fmt.Errorf("go UDP Call: %w", err))
				return
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent real-framework unified-port verification failed: %v", e)
	}

	// Fault Isolation & Recovery Proof across Real Frameworks:
	// Stop rawphp-mvc while RawPress (php-fpm) and RawPy MVC serve continuous concurrent traffic!
	stopSib := make(chan struct{})
	var sibOK, sibErr atomic.Int64
	var sibWG sync.WaitGroup
	sibWG.Add(2)
	go func() {
		defer sibWG.Done()
		for {
			select {
			case <-stopSib:
				return
			default:
			}
			r, err := noRedirectClient.Get("http://" + sharedAddr + "/rawpress/up")
			if err != nil {
				sibErr.Add(1)
				continue
			}
			_ = r.Body.Close()
			if r.StatusCode == http.StatusOK {
				sibOK.Add(1)
			} else {
				sibErr.Add(1)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()
	go func() {
		defer sibWG.Done()
		for {
			select {
			case <-stopSib:
				return
			default:
			}
			r, err := noRedirectClient.Get("http://" + sharedAddr + "/rawpy/healthz")
			if err != nil {
				sibErr.Add(1)
				continue
			}
			_ = r.Body.Close()
			if r.StatusCode == http.StatusOK {
				sibOK.Add(1)
			} else {
				sibErr.Add(1)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()

	if err := krn.StopService(ctx, "rawphp-mvc"); err != nil {
		t.Fatalf("StopService(rawphp-mvc): %v", err)
	}
	stoppedResp, err := noRedirectClient.Get("http://" + sharedAddr + "/rawphp/identity")
	if err != nil {
		t.Fatalf("stopped rawphp-mvc probe failed: %v", err)
	}
	_ = stoppedResp.Body.Close()
	if stoppedResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 while rawphp-mvc is stopped, got %d", stoppedResp.StatusCode)
	}

	recDur, err := krn.RestartService(ctx, "rawphp-mvc")
	if err != nil {
		t.Fatalf("RestartService(rawphp-mvc) failed: %v", err)
	}
	if recDur > 3*time.Second {
		t.Fatalf("RestartService(rawphp-mvc) exceeded 3s budget: %s", recDur)
	}
	t.Logf("Measured real RawPHP MVC recovery duration: %s", recDur)

	close(stopSib)
	sibWG.Wait()
	if sibErr.Load() != 0 || sibOK.Load() < 4 {
		t.Fatalf("real sibling frameworks experienced errors during RawPHP restart: ok=%d err=%d", sibOK.Load(), sibErr.Load())
	}

	// Verify recovered RawPHP MVC accepts a second order cleanly!
	recOrderReq, _ := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		"http://"+sharedAddr+"/rawphp/orders",
		bytes.NewBufferString(`{"sku":"rawgo-kit-02","quantity":3}`),
	)
	recOrderReq.Header.Set("Content-Type", "application/json")
	recOrderResp, err := noRedirectClient.Do(recOrderReq)
	if err != nil {
		t.Fatalf("post-recovery RawPHP order failed: %v", err)
	}
	recOrderBody, _ := io.ReadAll(recOrderResp.Body)
	_ = recOrderResp.Body.Close()
	if recOrderResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 after RawPHP recovery, got %d (%s)", recOrderResp.StatusCode, string(recOrderBody))
	}

	// Deterministic Shutdown & Zero-Leak Reclamation Check
	noRedirectClient.CloseIdleConnections()
	if err := krn.Shutdown(ctx); err != nil {
		t.Fatalf("krn.Shutdown: %v", err)
	}
	postSnap := krn.ResourceSnapshot()
	if len(postSnap.ActiveChildPIDs) != 0 || len(postSnap.UnixSocketFiles) != 0 || postSnap.ActiveBridgePools != 0 || postSnap.UnifiedActiveTCPConns != 0 {
		t.Fatalf("expected 0 leaked child PIDs/sockets/conns after Shutdown, got %+v", postSnap)
	}
}
