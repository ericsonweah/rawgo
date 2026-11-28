package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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
)

func shortUnixSocketPath(t *testing.T, prefix string) string {
	t.Helper()
	base := "/tmp"
	if st, err := os.Stat(base); err != nil || !st.IsDir() {
		base = os.TempDir()
	}
	sock := filepath.Join(base, fmt.Sprintf("rg_%s_%d.sock", prefix, time.Now().UnixNano()))
	_ = os.Remove(sock)
	t.Cleanup(func() { _ = os.Remove(sock) })
	return sock
}

func TestBidirectionalHostCallbacksAndCancellation(t *testing.T) {
	sock := shortUnixSocketPath(t, "bidi")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	srv := NewServer(DefaultServerConfig("polyglot-worker"))
	var reverseCancelObserved atomic.Bool

	// 1. Worker operation that makes nested & concurrent CallPeer invocations back to the Go host!
	srv.Handle("worker.enrich", func(ctx context.Context, call *CallContext) (*CallResponse, error) {
		var wg sync.WaitGroup
		var vals [3]string
		var errs [3]error
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				resp, cErr := call.CallPeer(ctx, CallRequest{
					Operation:   "host.kv.get",
					ContentType: "application/json",
					TraceID:     call.TraceID,
					Payload:     []byte(fmt.Sprintf(`{"key":"k-%d"}`, idx)),
				})
				if cErr != nil {
					errs[idx] = cErr
					return
				}
				vals[idx] = string(resp.Payload)
			}(i)
		}
		wg.Wait()
		for i, e := range errs {
			if e != nil {
				return nil, fmt.Errorf("CallPeer[%d] failed: %w", i, e)
			}
		}
		out, _ := json.Marshal(map[string]any{
			"trace_id": call.TraceID,
			"host_kv":  vals,
			"input":    string(call.Payload),
		})
		return &CallResponse{
			Status:      200,
			ContentType: "application/json",
			Payload:     out,
		}, nil
	})

	// 2. Worker operation that starts a slow CallPeer and cancels its context, verifying FrameCancel reaches HostHandler!
	srv.Handle("worker.cancel_host_call", func(ctx context.Context, call *CallContext) (*CallResponse, error) {
		subCtx, subCancel := context.WithTimeout(ctx, 45*time.Millisecond)
		defer subCancel()
		_, cErr := call.CallPeer(subCtx, CallRequest{
			Operation: "host.slow_op",
			Payload:   []byte("wait"),
		})
		if cErr == nil {
			return nil, errors.New("expected CallPeer deadline cancellation")
		}
		return &CallResponse{Status: 200, Payload: []byte("cancelled-cleanly")}, nil
	})

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	go func() { _ = srv.Serve(srvCtx, ln) }()

	// Verify Client WITH HostHandler supports concurrent bidirectional traffic in both directions.
	cfg := DefaultClientConfig(TargetEndpoint{Network: "unix", Address: sock})
	cfg.RequiredCapabilities = []string{CapUnary, CapBidirectional}
	cfg.HostHandler = func(ctx context.Context, call *CallContext) (*CallResponse, error) {
		switch call.Operation {
		case "host.kv.get":
			var body struct {
				Key string `json:"key"`
			}
			_ = json.Unmarshal(call.Payload, &body)
			return &CallResponse{
				Status:      200,
				ContentType: "text/plain",
				Payload:     []byte("val:" + body.Key + ":" + call.TraceID),
			}, nil
		case "host.slow_op":
			select {
			case <-ctx.Done():
				reverseCancelObserved.Store(true)
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
				return &CallResponse{Status: 200, Payload: []byte("too-late")}, nil
			}
		default:
			return nil, &BridgeError{Category: CategorySelectionRejected, Code: "NO_SUCH_HOST_OP", Message: call.Operation}
		}
	}

	cli, err := DialClient(context.Background(), cfg)
	if err != nil {
		t.Fatalf("DialClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	// Run 8 concurrent worker.enrich calls, each firing 3 reverse host.kv.get callbacks = 24 callbacks!
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			traceID := fmt.Sprintf("trace-%d", n)
			resp, cErr := cli.Call(context.Background(), CallRequest{
				Operation:   "worker.enrich",
				TraceID:     traceID,
				ContentType: "text/plain",
				Payload:     []byte(fmt.Sprintf("req-%d", n)),
			})
			if cErr != nil {
				errCh <- cErr
				return
			}
			var decoded struct {
				TraceID string   `json:"trace_id"`
				HostKV  []string `json:"host_kv"`
			}
			if uErr := json.Unmarshal(resp.Payload, &decoded); uErr != nil {
				errCh <- uErr
				return
			}
			if decoded.TraceID != traceID || len(decoded.HostKV) != 3 {
				errCh <- fmt.Errorf("unexpected response: %+v", decoded)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent bidirectional call error: %v", e)
	}

	snap := cli.Metrics().Snapshot()
	if snap.HostCallbacksHandled != 24 {
		t.Fatalf("expected 24 HostCallbacksHandled, got %d", snap.HostCallbacksHandled)
	}

	// Verify reverse FrameCancel propagation from worker -> host!
	cResp, err := cli.Call(context.Background(), CallRequest{Operation: "worker.cancel_host_call"})
	if err != nil || string(cResp.Payload) != "cancelled-cleanly" {
		t.Fatalf("worker.cancel_host_call failed: resp=%v err=%v", cResp, err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for !reverseCancelObserved.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !reverseCancelObserved.Load() {
		t.Fatalf("expected HostHandler ctx cancellation via reverse FrameCancel")
	}

	// Verify Client WITHOUT HostHandler deterministically returns HOST_CALLBACKS_DISABLED without dropping conn!
	noHostCfg := DefaultClientConfig(TargetEndpoint{Network: "unix", Address: sock})
	noHostCli, err := DialClient(context.Background(), noHostCfg)
	if err != nil {
		t.Fatalf("DialClient(noHost): %v", err)
	}
	defer func() { _ = noHostCli.Close() }()

	_, disabledErr := noHostCli.Call(context.Background(), CallRequest{Operation: "worker.enrich", Payload: []byte("x")})
	if disabledErr == nil || !strings.Contains(disabledErr.Error(), "HOST_CALLBACKS_DISABLED") {
		t.Fatalf("expected HOST_CALLBACKS_DISABLED error when HostHandler is nil, got %v", disabledErr)
	}
	if err := noHostCli.Ping(context.Background()); err != nil {
		t.Fatalf("expected connection to remain healthy after structured HOST_CALLBACKS_DISABLED, got %v", err)
	}
}

func TestFastCGIRelayKeepAliveSecurityAndUncertainNonReplay(t *testing.T) {
	sock := shortUnixSocketPath(t, "fcgi")
	rawLn, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = rawLn.Close() }()

	var acceptedConns atomic.Int64
	countingLn := &connCountingListener{Listener: rawLn, count: &acceptedConns}

	var dropNextInFlight atomic.Bool
	var upstreamHits atomic.Int64

	fcgiSrv := NewFastCGIServer(func(ctx context.Context, params map[string]string, stdin []byte, stdout, stderr io.Writer) int {
		upstreamHits.Add(1)
		if dropNextInFlight.Swap(false) {
			// Simulate abrupt php-fpm worker crash mid-execution AFTER receiving request bytes!
			panic("simulated worker crash")
		}
		if _, badProxy := params["HTTP_PROXY"]; badProxy {
			_, _ = io.WriteString(stdout, "Status: 500 Internal Server Error\r\nContent-Type: text/plain\r\n\r\nHTTPOXY_LEAKED")
			return 1
		}
		_, _ = io.WriteString(stderr, "notice: rendered cleanly")

		if params["REQUEST_URI"] == "/redirect" {
			_, _ = io.WriteString(stdout, "Location: https://rawgo.example/welcome\r\n\r\n")
			return 0
		}

		respPayload, _ := json.Marshal(map[string]any{
			"script_filename": params["SCRIPT_FILENAME"],
			"script_name":     params["SCRIPT_NAME"],
			"method":          params["REQUEST_METHOD"],
			"traceparent":     params["HTTP_TRACEPARENT"],
			"large_hdr_len":   len(params["HTTP_X_LARGE_META"]),
			"body":            string(stdin),
		})
		_, _ = io.WriteString(stdout, "Status: 201 Created\r\n")
		_, _ = io.WriteString(stdout, "Content-Type: application/json\r\n")
		_, _ = io.WriteString(stdout, "Set-Cookie: rg_a=1; Path=/; HttpOnly\r\n")
		_, _ = io.WriteString(stdout, "Set-Cookie: rg_b=2; Path=/; Secure\r\n\r\n")
		// Write in 2 chunks to exercise streaming FCGI_STDOUT delivery.
		mid := len(respPayload) / 2
		_, _ = stdout.Write(respPayload[:mid])
		_, _ = stdout.Write(respPayload[mid:])
		return 0
	})

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	go func() { _ = fcgiSrv.Serve(srvCtx, countingLn) }()

	var capturedStderr []string
	var stderrMu sync.Mutex
	docRoot := t.TempDir()
	frontController := filepath.Join(docRoot, "public", "index.php")
	cfg := DefaultFastCGIConfig(TargetEndpoint{Network: "unix", Address: sock}, docRoot, frontController)
	cfg.MaxPoolSize = 4
	cfg.StderrCallback = func(_ *http.Request, msg string) {
		stderrMu.Lock()
		capturedStderr = append(capturedStderr, msg)
		stderrMu.Unlock()
	}

	relay, err := NewFastCGIRelay(cfg)
	if err != nil {
		t.Fatalf("NewFastCGIRelay: %v", err)
	}
	defer func() { _ = relay.Close() }()

	// 1. Execute 3 sequential requests — all 3 MUST reuse 1 pooled FCGI_KEEP_CONN socket!
	largeVal := strings.Repeat("Z", 340) // >127 bytes -> exercises 4-byte FastCGI length encoding!
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/wp-json/rawpress/v1/posts?page=1", strings.NewReader(fmt.Sprintf(`{"seq":%d}`, i)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
		req.Header.Set("Proxy", "http://attacker.invalid:9999") // httpoxy attack attempt!
		req.Header.Set("X-Large-Meta", largeVal)

		rec := httptest.NewRecorder()
		relay.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("iter %d: expected 201 Created, got %d (%s)", i, rec.Code, rec.Body.String())
		}
		cookies := rec.Result().Cookies()
		if len(cookies) != 2 {
			t.Fatalf("expected 2 Set-Cookie headers preserved, got %d", len(cookies))
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode response JSON: %v", err)
		}
		if out["traceparent"] != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" {
			t.Fatalf("expected W3C traceparent propagated to HTTP_TRACEPARENT, got %v", out["traceparent"])
		}
		if int(out["large_hdr_len"].(float64)) != len(largeVal) {
			t.Fatalf("expected 4-byte length header of %d bytes, got %v", len(largeVal), out["large_hdr_len"])
		}
	}
	if got := acceptedConns.Load(); got != 1 {
		t.Fatalf("expected FCGI_KEEP_CONN pooling to use 1 socket across 3 sequential requests, got %d", got)
	}
	stderrMu.Lock()
	stderrCount := len(capturedStderr)
	stderrMu.Unlock()
	if stderrCount != 3 {
		t.Fatalf("expected 3 FCGI_STDERR captures, got %d", stderrCount)
	}

	// 2. Location header without explicit Status -> 302 Found.
	redirRec := httptest.NewRecorder()
	relay.ServeHTTP(redirRec, httptest.NewRequest(http.MethodGet, "/redirect", nil))
	if redirRec.Code != http.StatusFound || redirRec.Header().Get("Location") != "https://rawgo.example/welcome" {
		t.Fatalf("expected 302 redirect, got %d loc=%q", redirRec.Code, redirRec.Header().Get("Location"))
	}

	// 3. Path traversal rejected BEFORE write (400 Bad Request, zero upstream hits added).
	hitsBeforeTraversal := upstreamHits.Load()
	travRec := httptest.NewRecorder()
	travReq := httptest.NewRequest(http.MethodGet, "/blog/../../etc/passwd", nil)
	relay.ServeHTTP(travRec, travReq)
	if travRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request on .. path traversal, got %d", travRec.Code)
	}
	if upstreamHits.Load() != hitsBeforeTraversal {
		t.Fatalf("path traversal must never reach FastCGI upstream")
	}

	// 4. Mid-flight upstream disconnect after request dispatch -> 502 + X-RawGo-Bridge-Uncertain: true + ZERO silent replay!
	crashSock := shortUnixSocketPath(t, "fcgi_crash")
	crashLn, err := net.Listen("unix", crashSock)
	if err != nil {
		t.Fatalf("listen crash unix: %v", err)
	}
	defer func() { _ = crashLn.Close() }()

	var crashAttempts atomic.Int64
	go func() {
		for {
			c, aErr := crashLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				// Read the FCGI_BEGIN_REQUEST header so request bytes are dispatched, then sever socket!
				var buf [16]byte
				_, _ = io.ReadFull(conn, buf[:])
				crashAttempts.Add(1)
			}(c)
		}
	}()

	crashRelay, err := NewFastCGIRelay(DefaultFastCGIConfig(
		TargetEndpoint{Network: "unix", Address: crashSock},
		docRoot,
		frontController,
	))
	if err != nil {
		t.Fatalf("NewFastCGIRelay(crash): %v", err)
	}
	defer func() { _ = crashRelay.Close() }()

	crashRec := httptest.NewRecorder()
	crashRelay.ServeHTTP(crashRec, httptest.NewRequest(http.MethodPost, "/checkout", strings.NewReader("charge=1")))
	if crashRec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 Bad Gateway on mid-flight disconnect, got %d", crashRec.Code)
	}
	if crashRec.Header().Get("X-RawGo-Bridge-Uncertain") != "true" {
		t.Fatalf("expected X-RawGo-Bridge-Uncertain: true header on mid-flight FastCGI disconnect")
	}
	if got := crashAttempts.Load(); got != 1 {
		t.Fatalf("CRITICAL: non-idempotent FastCGI request must NEVER be silently replayed after dispatch (attempts=%d)", got)
	}
	if crashRelay.Metrics().Snapshot().UncertainOutcomes != 1 {
		t.Fatalf("expected UncertainOutcomes == 1, got %d", crashRelay.Metrics().Snapshot().UncertainOutcomes)
	}
}

type connCountingListener struct {
	net.Listener
	count *atomic.Int64
}

func (l *connCountingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.count.Add(1)
	}
	return c, err
}

func FuzzFastCGICodec(f *testing.F) {
	f.Add([]byte{0x0b, 0x03, 'S', 'C', 'R', 'I', 'P', 'T', '_', 'N', 'A', 'M', 'E', '/', 'o', 'k'})
	f.Add(EncodeFastCGINameValues(map[string]string{
		"SCRIPT_FILENAME": "/var/www/index.php",
		"HTTP_X_BIG":      strings.Repeat("A", 300),
		"EMPTY":           "",
	}))
	f.Add([]byte{0x80, 0x00, 0x01, 0x00, 0x01})

	f.Fuzz(func(t *testing.T, raw []byte) {
		decoded, err := DecodeFastCGINameValues(raw)
		if err != nil {
			return
		}
		reencoded := EncodeFastCGINameValues(decoded)
		roundTrip, err := DecodeFastCGINameValues(reencoded)
		if err != nil {
			t.Fatalf("round-trip DecodeFastCGINameValues failed: %v", err)
		}
		if len(roundTrip) != len(decoded) {
			t.Fatalf("round-trip map len mismatch: %d vs %d", len(roundTrip), len(decoded))
		}
		for k, v := range decoded {
			if roundTrip[k] != v {
				t.Fatalf("round-trip mismatch for key %q", k)
			}
		}
	})
}

func TestNewUDPRelayZeroBackgroundGoroutinesBeforeTraffic(t *testing.T) {
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	before := runtime.NumGoroutine()

	relays := make([]*UDPRelay, 16)
	for i := range relays {
		r, err := NewUDPRelay(DefaultUDPRelayConfig(TargetEndpoint{
			Network: "udp",
			Address: "127.0.0.1:19999",
		}))
		if err != nil {
			t.Fatalf("NewUDPRelay: %v", err)
		}
		relays[i] = r
	}

	afterConstruct := runtime.NumGoroutine()
	if afterConstruct > before+2 {
		t.Fatalf("NewUDPRelay spawned background goroutines before traffic: before=%d after=%d", before, afterConstruct)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, r := range relays {
		if err := r.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown before traffic failed: %v", err)
		}
	}
}

func TestFastCGIRelayStripPathPrefixRewritesRequestURI(t *testing.T) {
	sock := shortUnixSocketPath(t, "fcgi_strip")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	fcgiSrv := NewFastCGIServer(func(_ context.Context, params map[string]string, _ []byte, stdout, _ io.Writer) int {
		out, _ := json.Marshal(map[string]string{
			"request_uri":      params["REQUEST_URI"],
			"script_name":      params["SCRIPT_NAME"],
			"query_string":     params["QUERY_STRING"],
			"forwarded_prefix": params["HTTP_X_FORWARDED_PREFIX"],
		})
		_, _ = io.WriteString(stdout, "Status: 200 OK\r\nContent-Type: application/json\r\n\r\n")
		_, _ = stdout.Write(out)
		return 0
	})
	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	go func() { _ = fcgiSrv.Serve(srvCtx, ln) }()

	docRoot := t.TempDir()
	cfg := DefaultFastCGIConfig(TargetEndpoint{Network: "unix", Address: sock}, docRoot, filepath.Join(docRoot, "index.php"))
	cfg.StripPathPrefix = "/rawpress"

	relay, err := NewFastCGIRelay(cfg)
	if err != nil {
		t.Fatalf("NewFastCGIRelay: %v", err)
	}
	defer func() { _ = relay.Close() }()

	rec := httptest.NewRecorder()
	relay.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rawpress/up?probe=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json decode: %v", err)
	}
	if got["request_uri"] != "/up?probe=1" || got["script_name"] != "/up" || got["query_string"] != "probe=1" || got["forwarded_prefix"] != "/rawpress" {
		t.Fatalf("unexpected CGI params after StripPathPrefix: %+v", got)
	}
}
