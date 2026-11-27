package rawtcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// =============================================================================
// Test Helpers: Fragmented Reader, Short Writer, and Ephemeral X.509 PKI
// =============================================================================

type tricklingReader struct {
	data  []byte
	pos   int
	chunk int
}

func (r *tricklingReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := r.chunk
	if n <= 0 || n > len(p) {
		n = len(p)
	}
	if r.pos+n > len(r.data) {
		n = len(r.data) - r.pos
	}
	copy(p[:n], r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

type failingShortWriter struct {
	limit int
	wrote int
}

func (w *failingShortWriter) Write(p []byte) (int, error) {
	if w.wrote >= w.limit {
		return 0, errors.New("simulated transport break")
	}
	rem := w.limit - w.wrote
	if len(p) > rem {
		w.wrote += rem
		return rem, errors.New("simulated mid-write disconnect")
	}
	w.wrote += len(p)
	return len(p), nil
}

type testPKI struct {
	caPEM         []byte
	serverCertPEM []byte
	serverKeyPEM  []byte
	clientCertPEM []byte
	clientKeyPEM  []byte
}

func generateTestPKI(t *testing.T, clientCN string, clientOU string) testPKI {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Test Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	makeLeaf := func(serial int64, cn, ou string, isServer bool) ([]byte, []byte) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate leaf key: %v", err)
		}
		var ous []string
		if ou != "" {
			ous = []string{ou}
		}
		spiffeURI, _ := url.Parse("spiffe://rawgo.local/service/" + cn)
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: cn, OrganizationalUnit: ous},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
			DNSNames:     []string{"localhost", cn},
			URIs:         []*url.URL{spiffeURI},
		}
		if isServer {
			tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		} else {
			tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		if err != nil {
			t.Fatalf("create leaf cert: %v", err)
		}
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatalf("marshal leaf key: %v", err)
		}
		certBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		keyBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
		return certBytes, keyBytes
	}

	sCert, sKey := makeLeaf(2, "localhost", "server", true)
	cCert, cKey := makeLeaf(3, clientCN, clientOU, false)
	return testPKI{
		caPEM:         caPEM,
		serverCertPEM: sCert,
		serverKeyPEM:  sKey,
		clientCertPEM: cCert,
		clientKeyPEM:  cKey,
	}
}

// =============================================================================
// 1. Framing, Wire Protocol, Fragmentation, Coalescing, and Truncation Tests
// =============================================================================

func TestFramersFragmentedCoalescedAndTruncated(t *testing.T) {
	t.Run("LengthPrefixedFramer_FragmentedAndCoalesced", func(t *testing.T) {
		f := NewLengthPrefixedFramer(4)
		var wire bytes.Buffer
		msgs := [][]byte{
			[]byte("alpha"),
			[]byte(""),
			bytes.Repeat([]byte("B"), 2048),
			[]byte("omega"),
		}
		for _, m := range msgs {
			if err := f.WriteFrame(&wire, m); err != nil {
				t.Fatalf("WriteFrame: %v", err)
			}
		}

		// Read back 1 byte at a time via tricklingReader to exercise fragmented + coalesced boundaries.
		br := bufio.NewReaderSize(&tricklingReader{data: wire.Bytes(), chunk: 1}, 16)
		for i, want := range msgs {
			got, err := f.ReadFrame(br, 4096)
			if err != nil {
				t.Fatalf("frame %d ReadFrame error: %v", i, err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("frame %d mismatch: got %d bytes, want %d bytes", i, len(got), len(want))
			}
		}
		// Clean EOF at frame boundary must return io.EOF.
		if _, err := f.ReadFrame(br, 4096); !errors.Is(err, io.EOF) {
			t.Fatalf("expected clean io.EOF at boundary, got %v", err)
		}
	})

	t.Run("LengthPrefixedFramer_TruncatedAndOversized", func(t *testing.T) {
		f := NewLengthPrefixedFramer(4)
		// 1. Mid-header truncation (only 2 of 4 length bytes).
		brHdr := bufio.NewReader(bytes.NewReader([]byte{0x00, 0x00}))
		_, err := f.ReadFrame(brHdr, 1024)
		if !errors.Is(err, ErrTruncatedFrame) {
			t.Fatalf("expected ErrTruncatedFrame on truncated header, got %v", err)
		}

		// 2. Mid-payload truncation (declares 10 bytes, only 4 bytes present).
		brBody := bufio.NewReader(bytes.NewReader([]byte{0x00, 0x00, 0x00, 0x0A, 'a', 'b', 'c', 'd'}))
		_, err = f.ReadFrame(brBody, 1024)
		if !errors.Is(err, ErrTruncatedFrame) {
			t.Fatalf("expected ErrTruncatedFrame on truncated body, got %v", err)
		}

		// 3. Oversized frame rejected before allocation.
		brHuge := bufio.NewReader(bytes.NewReader([]byte{0x7F, 0xFF, 0xFF, 0xFF}))
		_, err = f.ReadFrame(brHuge, 1024)
		if !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge, got %v", err)
		}
	})

	t.Run("LineFramer_DelimiterTruncationAndInjectionProtection", func(t *testing.T) {
		f := NewLineFramer('\n')
		f.UseCRLF = true

		// Reject embedded newline injection on WriteFrame.
		var out bytes.Buffer
		if err := f.WriteFrame(&out, []byte("PING\nADMIN DROP")); !errors.Is(err, ErrMalformedFrame) {
			t.Fatalf("expected ErrMalformedFrame for embedded newline, got %v", err)
		}

		// Reject unterminated line at EOF by default.
		brUnterm := bufio.NewReader(bytes.NewReader([]byte("PARTIAL_COMMAND_WITHOUT_NEWLINE")))
		if _, err := f.ReadFrame(brUnterm, 1024); !errors.Is(err, ErrTruncatedFrame) {
			t.Fatalf("expected ErrTruncatedFrame on unterminated line at EOF, got %v", err)
		}

		// Reject line exceeding maxFrameBytes across small buffer reads.
		brLong := bufio.NewReaderSize(bytes.NewReader([]byte(strings.Repeat("A", 200)+"\n")), 32)
		if _, err := f.ReadFrame(brLong, 64); !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge, got %v", err)
		}
	})

	t.Run("EnvelopeProtocol_ValidationCompressionAndShortWrite", func(t *testing.T) {
		orig := &Envelope{
			Version:       EnvelopeVersion1,
			Flags:         FlagCompressed | FlagIdempotent,
			Type:          MsgRequest,
			CorrelationID: 987654321,
			Route:         "ORDERS.CREATE",
			Meta:          map[string]string{"tenant": "acme", "idempotency_key": "idem-99"},
			Payload:       bytes.Repeat([]byte(`{"sku":"BOOK-1","qty":2}`), 40),
		}
		raw, err := EncodeEnvelope(orig, 64<<10)
		if err != nil {
			t.Fatalf("EncodeEnvelope: %v", err)
		}
		ef := NewEnvelopeFramer()
		br := bufio.NewReader(&tricklingReader{data: raw, chunk: 3})
		readRaw, err := ef.ReadFrame(br, 64<<10)
		if err != nil {
			t.Fatalf("EnvelopeFramer.ReadFrame: %v", err)
		}
		dec, err := DecodeEnvelope(readRaw, 64<<10)
		if err != nil {
			t.Fatalf("DecodeEnvelope: %v", err)
		}
		if dec.CorrelationID != orig.CorrelationID || dec.Route != orig.Route || !bytes.Equal(dec.Payload, orig.Payload) {
			t.Fatalf("decoded envelope mismatch: %+v", dec)
		}

		// Zip-bomb protection: decode with tiny maxDecompressedBytes must fail with ErrFrameTooLarge.
		if _, err := DecodeEnvelope(readRaw, 32); !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge on compressed payload exceeding maxDecompressedBytes, got %v", err)
		}

		// Unsupported version rejection.
		badVer := append([]byte(nil), raw...)
		badVer[2] = 99
		if _, err := DecodeEnvelope(badVer, 64<<10); !errors.Is(err, ErrUnsupportedVersion) {
			t.Fatalf("expected ErrUnsupportedVersion, got %v", err)
		}

		// Unsupported flags rejection.
		badFlags := append([]byte(nil), raw...)
		badFlags[3] = 0x80
		if _, err := DecodeEnvelope(badFlags, 64<<10); !errors.Is(err, ErrUnsupportedFlags) {
			t.Fatalf("expected ErrUnsupportedFlags, got %v", err)
		}

		// Short write detection on failing writer.
		sw := &failingShortWriter{limit: 10}
		wErr := ef.WriteFrame(sw, raw)
		if !errors.Is(wErr, ErrShortWrite) {
			t.Fatalf("expected ErrShortWrite on partial write failure, got %v", wErr)
		}
		var te *TCPError
		if !errors.As(wErr, &te) || te.Stage != StageWriteInProgress {
			t.Fatalf("expected StageWriteInProgress on short write, got %+v", te)
		}
	})
}

// =============================================================================
// 2. Deterministic Routing, Precedence, Conflict Detection, and Middleware Order
// =============================================================================

func TestRouterPrecedenceConflictDetectionAndMiddlewareOrder(t *testing.T) {
	rt := NewRouter()
	var trace []string

	_ = rt.Use(func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			trace = append(trace, "global-before")
			err := next(ctx)
			trace = append(trace, "global-after")
			return err
		}
	})

	kvGroup := rt.Group("KV", func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			trace = append(trace, "group-before")
			err := next(ctx)
			trace = append(trace, "group-after")
			return err
		}
	}).WithMeta("required_role", "kv-reader")

	// Register parameterized route first, then more specific static route to verify
	// deterministic specificity sorting regardless of registration order.
	kvGroup.Route("GET :ns/:key", func(ctx *Context) error {
		trace = append(trace, fmt.Sprintf("param:%s/%s", ctx.Param("ns"), ctx.Param("key")))
		return nil
	}, func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			trace = append(trace, "route-before")
			err := next(ctx)
			trace = append(trace, "route-after")
			return err
		}
	})

	kvGroup.Route("GET system/health", func(ctx *Context) error {
		trace = append(trace, "static-health")
		return nil
	})

	// Conflict detection: registering a structurally identical route ("KV GET :org/:id") must return ErrRouteConflict.
	err := kvGroup.RegisterRoute("GET :org/:id", func(ctx *Context) error { return nil })
	if !errors.Is(err, ErrRouteConflict) {
		t.Fatalf("expected ErrRouteConflict for structurally ambiguous route, got %v", err)
	}

	// Verify static route wins over ":ns/:key".
	trace = nil
	ctx1 := NewContext(context.Background(), nil, &Envelope{Route: "KV GET system/health"})
	if err := rt.Dispatch(ctx1); err != nil {
		t.Fatalf("Dispatch static: %v", err)
	}
	wantStatic := "global-before,group-before,static-health,group-after,global-after"
	if got := strings.Join(trace, ","); got != wantStatic {
		t.Fatalf("static trace mismatch: got %q, want %q", got, wantStatic)
	}

	// Verify parameterized route and outer-to-inner middleware order.
	trace = nil
	ctx2 := NewContext(context.Background(), nil, &Envelope{Route: "KV GET users/42"})
	if err := rt.Dispatch(ctx2); err != nil {
		t.Fatalf("Dispatch param: %v", err)
	}
	wantParam := "global-before,group-before,route-before,param:users/42,route-after,group-after,global-after"
	if got := strings.Join(trace, ","); got != wantParam {
		t.Fatalf("param trace mismatch: got %q, want %q", got, wantParam)
	}
	if ctx2.RouteMeta["required_role"] != "kv-reader" {
		t.Fatalf("expected inherited group metadata required_role=kv-reader, got %v", ctx2.RouteMeta)
	}

	// Verify Freeze prevents post-serve route mutations.
	rt.Freeze()
	if err := rt.RegisterRoute("PING", func(ctx *Context) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed when mutating frozen router, got %v", err)
	}
}

// =============================================================================
// 3. Raw-Stream Server & Exclusive Client Mode
// =============================================================================

func TestRawStreamServerAndExclusiveClientPool(t *testing.T) {
	cfg := DefaultServerConfig()
	cfg.RawHandler = func(ctx context.Context, conn *Conn) error {
		br := conn.Reader()
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return err
			}
			reply := "RAW_ECHO:" + line
			if _, err := writeAll(conn.RawConn(), []byte(reply)); err != nil {
				return err
			}
		}
	}
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	cCfg := DefaultClientConfig(ln.Addr().String())
	cCfg.Framer = NewLineFramer('\n')
	cCfg.PoolMaxActive = 2
	cCfg.PoolMaxIdle = 2
	client, err := NewClient(cCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	// Checkout exclusive connection, exchange raw line, release back to pool, and verify reuse.
	cc1, err := client.AcquireExclusive(ctx)
	if err != nil {
		t.Fatalf("AcquireExclusive 1: %v", err)
	}
	gen1 := cc1.Generation()
	resp, err := cc1.RoundTripFrame(ctx, []byte("hello-stream"))
	if err != nil || string(resp) != "RAW_ECHO:hello-stream" {
		t.Fatalf("RoundTripFrame 1: resp=%q err=%v", string(resp), err)
	}
	cc1.Release()

	cc2, err := client.AcquireExclusive(ctx)
	if err != nil {
		t.Fatalf("AcquireExclusive 2: %v", err)
	}
	if cc2.Generation() != gen1 {
		t.Fatalf("expected healthy exclusive connection reuse (gen %d), got gen %d", gen1, cc2.Generation())
	}
	// Mark cc2 tainted and verify Release evicts it so the next checkout dials a fresh generation.
	cc2.MarkTainted()
	cc2.Release()

	cc3, err := client.AcquireExclusive(ctx)
	if err != nil {
		t.Fatalf("AcquireExclusive 3: %v", err)
	}
	if cc3.Generation() == gen1 {
		t.Fatalf("expected tainted connection to be evicted and replaced with new generation")
	}
	cc3.Release()
	if client.Metrics().Snapshot().CorruptedConnsEvicted == 0 {
		t.Fatalf("expected CorruptedConnsEvicted > 0")
	}
}

// =============================================================================
// 4. Multiplexed Concurrency, Isolated Cancellation, Push, and Streaming
// =============================================================================

func TestMultiplexedConcurrencyIsolatedCancellationAndPush(t *testing.T) {
	sCfg := DefaultServerConfig()
	sCfg.MaxInFlightPerConn = 32
	srv, err := NewServer(sCfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	srv.Router().Route("WORK :delay_ms", func(ctx *Context) error {
		var d time.Duration
		_, _ = fmt.Sscanf(ctx.Param("delay_ms"), "%d", &d)
		time.Sleep(d * time.Millisecond)
		return ctx.ReplyString(200, "done:"+ctx.Param("delay_ms"))
	})

	srv.Router().Route("PUSH.TRIGGER", func(ctx *Context) error {
		if err := ctx.Conn.SendPush("EVENTS.ALERT", []byte("node-ready"), map[string]string{"severity": "info"}); err != nil {
			return err
		}
		return ctx.ReplyString(200, "pushed")
	})

	var streamBytesReceived atomic.Int64
	srv.Router().Route("STREAM.UPLOAD", func(ctx *Context) error {
		streamBytesReceived.Add(int64(len(ctx.Envelope.Payload)))
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	pushCh := make(chan *Envelope, 4)
	cCfg := DefaultClientConfig(ln.Addr().String())
	cCfg.PoolMaxActive = 1 // Force all concurrent calls onto a SINGLE multiplexed TCP connection!
	cCfg.MaxInFlightPerConn = 64
	cCfg.PushHandler = func(env *Envelope) {
		pushCh <- env.Clone()
	}
	client, err := NewClient(cCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	// Warm up the single connection with Ping.
	if _, err := client.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	// Launch Request A (slow on server: 80ms, but caller cancels after 15ms)
	// alongside Request B (takes 45ms, caller waits 2s) on the SAME shared connection.
	var wg sync.WaitGroup
	wg.Add(2)

	var errA, errB error
	var respB *Response

	go func() {
		defer wg.Done()
		shortCtx, shortCancel := context.WithTimeout(ctx, 15*time.Millisecond)
		defer shortCancel()
		_, errA = client.Call(shortCtx, Request{Route: "WORK 80"})
	}()

	go func() {
		defer wg.Done()
		respB, errB = client.Call(ctx, Request{Route: "WORK 45"})
	}()

	wg.Wait()

	if !errors.Is(errA, ErrTimeout) {
		t.Fatalf("expected Request A to fail with ErrTimeout, got %v", errA)
	}
	if errB != nil || respB == nil || string(respB.Payload) != "done:45" {
		t.Fatalf("expected sibling Request B on shared connection to succeed unaffected, got resp=%v err=%v", respB, errB)
	}

	// Wait briefly for Request A's late server response to arrive and verify it is cleanly discarded.
	time.Sleep(100 * time.Millisecond)
	if client.Metrics().Snapshot().LateResponsesDiscarded == 0 {
		t.Fatalf("expected LateResponsesDiscarded >= 1 after Request A's late response arrived")
	}

	// Verify Server-Initiated Push on the same connection.
	if _, err := client.Call(ctx, Request{Route: "PUSH.TRIGGER"}); err != nil {
		t.Fatalf("PUSH.TRIGGER: %v", err)
	}
	select {
	case pushed := <-pushCh:
		if pushed.Route != "EVENTS.ALERT" || string(pushed.Payload) != "node-ready" {
			t.Fatalf("unexpected push envelope: %+v", pushed)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for MsgServerPush")
	}

	// Verify bounded large-payload streaming (256 KiB in 16 KiB chunks).
	largeData := bytes.Repeat([]byte("S"), 256<<10)
	sentBytes, err := client.SendStream(ctx, "STREAM.UPLOAD", bytes.NewReader(largeData), 16<<10)
	if err != nil || sentBytes != int64(len(largeData)) {
		t.Fatalf("SendStream: sent=%d err=%v", sentBytes, err)
	}
	// Send a Ping to flush stream chunks on the connection.
	_, _ = client.Ping(ctx)
	if streamBytesReceived.Load() != int64(len(largeData)) {
		t.Fatalf("server stream bytes mismatch: got %d, want %d", streamBytesReceived.Load(), len(largeData))
	}
}

// =============================================================================
// 5. Reconnection vs Replay Separation & Idempotency Deduplication
// =============================================================================

func TestReconnectionVsOperationReplayAndIdempotency(t *testing.T) {
	sCfg := DefaultServerConfig()
	srv, err := NewServer(sCfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	idemStore := NewIdempotencyStore(time.Minute, 1000)
	_ = srv.Router().Use(IdempotencyMiddleware(idemStore, srv.Metrics()))

	var nonIdemExecutions atomic.Int32
	srv.Router().Route("PAYMENT.CHARGE", func(ctx *Context) error {
		cnt := nonIdemExecutions.Add(1)
		if cnt == 1 {
			// Simulate abrupt connection drop AFTER server received and executed the charge!
			_ = ctx.Conn.Close()
			return nil
		}
		return ctx.ReplyString(200, fmt.Sprintf("charged-%d", cnt))
	})

	var idemExecutions atomic.Int32
	srv.Router().Route("ORDER.PUT", func(ctx *Context) error {
		cnt := idemExecutions.Add(1)
		if ctx.Meta("simulate_drop") == "1" && cnt == 1 {
			// Simulate socket break right as handler tries to write the 200 response!
			_ = ctx.Conn.Close()
		}
		return ctx.ReplyString(200, fmt.Sprintf("order-created-%d", cnt))
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	cCfg := DefaultClientConfig(ln.Addr().String())
	cCfg.RetryPolicy = RetryPolicy{
		MaxAttempts:                3,
		InitialBackoff:             5 * time.Millisecond,
		MaxBackoff:                 20 * time.Millisecond,
		BackoffMultiplier:          2.0,
		RetryIdempotentOnUncertain: true,
	}
	client, err := NewClient(cCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	// Case 1: Non-idempotent operation drops after write (StageWriteCommitted).
	// Client MUST NOT replay it, returning ErrUncertainOutcome after 1 attempt!
	_, err = client.Call(ctx, Request{
		Route:      "PAYMENT.CHARGE",
		Idempotent: false,
	})
	if !errors.Is(err, ErrUncertainOutcome) {
		t.Fatalf("expected ErrUncertainOutcome for non-idempotent post-write disconnect, got %v", err)
	}
	if got := nonIdemExecutions.Load(); got != 1 {
		t.Fatalf("non-idempotent handler MUST NOT be replayed: executed %d times, want 1", got)
	}

	// Case 2: Idempotent operation with IdempotencyKey drops after first execution.
	// Client reconnects and replays safely, and server IdempotencyMiddleware returns cached result!
	resp, err := client.Call(ctx, Request{
		Route:          "ORDER.PUT",
		Idempotent:     true,
		IdempotencyKey: "order-777",
		Meta:           map[string]string{"simulate_drop": "1"},
	})
	if err != nil {
		t.Fatalf("expected idempotent retry to succeed after reconnect, got %v", err)
	}
	if string(resp.Payload) != "order-created-1" || resp.Attempts != 2 {
		t.Fatalf("unexpected idempotent response: payload=%q attempts=%d", string(resp.Payload), resp.Attempts)
	}
	if srv.Metrics().Snapshot().IdempotentReplays != 1 {
		t.Fatalf("expected server IdempotentReplays == 1, got %d", srv.Metrics().Snapshot().IdempotentReplays)
	}
}

// =============================================================================
// 6. TLS, Mutual TLS, Dynamic Cert Rotation, Authz, and Slow-Peer Protection
// =============================================================================

func TestMutualTLSAuthzCertRotationAndSlowPeerProtection(t *testing.T) {
	pki := generateTestPKI(t, "billing-worker", "admin")

	reloader, err := NewDynamicCertReloaderFromPEM(pki.serverCertPEM, pki.serverKeyPEM)
	if err != nil {
		t.Fatalf("NewDynamicCertReloaderFromPEM: %v", err)
	}

	sCfg := DefaultServerConfig()
	sCfg.ProductionMode = true
	sCfg.AllowInsecurePlaintext = false
	sCfg.FrameReadTimeout = 80 * time.Millisecond
	sCfg.TLS = &TLSConfig{
		Reloader:   reloader,
		CAPEM:      pki.caPEM,
		ClientAuth: tls.RequireAndVerifyClientCert,
	}

	srv, err := NewServer(sCfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	limiter := NewRateLimiter(100, 10, 100)
	_ = srv.Router().Use(
		AuthMiddleware(nil, srv.Metrics(), "PUBLIC.PING"),
		AuthorizeMiddleware(nil, srv.Metrics()),
		RateLimitMiddleware(limiter, nil, srv.Metrics()),
	)

	srv.Router().Route("ADMIN.ROTATE", func(ctx *Context) error {
		id := ctx.Conn.Identity()
		return ctx.ReplyString(200, "authorized:"+id.Principal)
	}, func(next HandlerFunc) HandlerFunc {
		return next
	})
	// Attach required_role metadata via group.
	secGroup := srv.Router().Group("VAULT").WithMeta("required_role", "super-root")
	secGroup.Route("READ", func(ctx *Context) error {
		return ctx.ReplyString(200, "secret")
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	// 1. Verify mTLS client with valid client certificate succeeds on ADMIN.ROTATE
	// and is denied (403 Forbidden) on VAULT READ (requires "super-root" role).
	cCfg := DefaultClientConfig(ln.Addr().String())
	cCfg.ProductionMode = true
	cCfg.AllowInsecurePlaintext = false
	cCfg.TLS = &TLSConfig{
		CertPEM:    pki.clientCertPEM,
		KeyPEM:     pki.clientKeyPEM,
		CAPEM:      pki.caPEM,
		ServerName: "localhost",
	}
	client, err := NewClient(cCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	resp, err := client.Call(ctx, Request{Route: "ADMIN.ROTATE"})
	if err != nil || string(resp.Payload) != "authorized:billing-worker" {
		t.Fatalf("ADMIN.ROTATE failed: resp=%v err=%v", resp, err)
	}

	_, err = client.Call(ctx, Request{Route: "VAULT READ"})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for VAULT READ without super-root role, got %v", err)
	}

	// 2. Verify zero-downtime certificate reload.
	if err := reloader.ReloadFromPEM(pki.serverCertPEM, pki.serverKeyPEM); err != nil {
		t.Fatalf("ReloadFromPEM: %v", err)
	}

	// 3. Verify slow-peer protection: open a TLS connection, send 2 bytes of a 28-byte
	// Envelope header, and stall past FrameReadTimeout (80ms). Server must abort the slow peer!
	clientTLS, err := cCfg.TLS.BuildClientTLS("localhost")
	if err != nil {
		t.Fatalf("BuildClientTLS: %v", err)
	}
	slowConn, err := tls.Dial("tcp", ln.Addr().String(), clientTLS)
	if err != nil {
		t.Fatalf("tls.Dial slowConn: %v", err)
	}
	defer slowConn.Close()

	_, _ = slowConn.Write([]byte{'R', 'T'}) // Start frame, then stall!
	time.Sleep(150 * time.Millisecond)

	if srv.Metrics().Snapshot().SlowPeerDisconnects == 0 {
		t.Fatalf("expected SlowPeerDisconnects >= 1 after slowloris frame stall")
	}
}

// =============================================================================
// 7. Graceful Shutdown Draining In-Flight Work
// =============================================================================

func TestGracefulShutdownDrainsInFlightWork(t *testing.T) {
	sCfg := DefaultServerConfig()
	srv, err := NewServer(sCfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	handlerStarted := make(chan struct{})
	srv.Router().Route("SLOW.OP", func(ctx *Context) error {
		close(handlerStarted)
		time.Sleep(80 * time.Millisecond)
		return ctx.ReplyString(200, "drained-cleanly")
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()

	client, err := NewClient(DefaultClientConfig(ln.Addr().String()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	var callResp *Response
	var callErr error
	callDone := make(chan struct{})
	go func() {
		defer close(callDone)
		callResp, callErr = client.Call(ctx, Request{Route: "SLOW.OP"})
	}()

	<-handlerStarted
	// Trigger graceful Shutdown while SLOW.OP handler is actively executing!
	shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shCancel()
	if err := srv.Shutdown(shCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	<-callDone
	if callErr != nil || callResp == nil || string(callResp.Payload) != "drained-cleanly" {
		t.Fatalf("expected in-flight request to drain and complete during Shutdown, got resp=%v err=%v", callResp, callErr)
	}
}

// =============================================================================
// 8. IPv6, Admission Limits, Opcode/JSON Classifiers, and Secret Redaction
// =============================================================================

func TestIPv6AdmissionLimitsClassifiersAndRedaction(t *testing.T) {
	t.Run("OpcodeAndJSONFieldClassifiers", func(t *testing.T) {
		rt := NewRouter()
		rt.OpcodeRoute(0x020A, func(ctx *Context) error {
			if string(ctx.Envelope.Payload) != "bin-body" {
				return fmt.Errorf("unexpected opcode payload: %q", string(ctx.Envelope.Payload))
			}
			return nil
		})
		oc := OpcodeClassifier{Width: 2}
		env, err := oc.Classify([]byte{0x02, 0x0A, 'b', 'i', 'n', '-', 'b', 'o', 'd', 'y'}, 1024)
		if err != nil {
			t.Fatalf("OpcodeClassifier.Classify: %v", err)
		}
		if err := rt.Dispatch(NewContext(context.Background(), nil, env)); err != nil {
			t.Fatalf("Dispatch opcode: %v", err)
		}

		jc := JSONFieldClassifier{Field: "action"}
		jEnv, err := jc.Classify([]byte(`{"action":"USERS GET 99","corr_id":55,"meta":{"authorization":"Bearer secret-jwt"}}`), 1024)
		if err != nil || jEnv.Route != "USERS GET 99" || jEnv.CorrelationID != 55 {
			t.Fatalf("JSONFieldClassifier: env=%+v err=%v", jEnv, err)
		}
		redacted := RedactSensitiveMeta(jEnv.Meta)
		if redacted["authorization"] != "[REDACTED]" {
			t.Fatalf("expected authorization to be redacted, got %q", redacted["authorization"])
		}
	})

	t.Run("MaxConnsAndRepeatedShutdownChurn", func(t *testing.T) {
		sCfg := DefaultServerConfig()
		sCfg.MaxConns = 2
		sCfg.MaxConnsPerIP = 2
		srv, err := NewServer(sCfg)
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		srv.Router().Route("PING", func(ctx *Context) error {
			return ctx.ReplyString(200, "PONG")
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		go func() { _ = srv.Serve(ctx, ln) }()

		// Open 2 connections (filling MaxConns=2), then open a 3rd raw socket and verify rejection.
		c1, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("Dial 1: %v", err)
		}
		defer c1.Close()
		c2, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("Dial 2: %v", err)
		}
		defer c2.Close()

		// Wait briefly for server accept loop to register c1 and c2.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) && srv.Metrics().Snapshot().ActiveConns < 2 {
			time.Sleep(5 * time.Millisecond)
		}

		c3, err := net.Dial("tcp", ln.Addr().String())
		if err == nil {
			_ = c3.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			var b [1]byte
			_, _ = c3.Read(b[:])
			_ = c3.Close()
		}

		if srv.Metrics().Snapshot().RejectedConns == 0 {
			t.Fatalf("expected RejectedConns >= 1 when exceeding MaxConns=2")
		}

		_ = c1.Close()
		_ = c2.Close()
		shCtx, shCancel := context.WithTimeout(context.Background(), time.Second)
		defer shCancel()
		if err := srv.Shutdown(shCtx); err != nil {
			t.Fatalf("Shutdown 1: %v", err)
		}
		// Repeated Shutdown and Close calls must be idempotent and safe.
		if err := srv.Shutdown(shCtx); err != nil {
			t.Fatalf("Shutdown 2: %v", err)
		}
		if err := srv.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if active := srv.Metrics().Snapshot().ActiveConns; active != 0 {
			t.Fatalf("expected ActiveConns == 0 after shutdown, got %d", active)
		}
	})
}

// =============================================================================
// 9. Cooperative Wire-Level MsgCancel, Protocol MsgAck (StageRemoteAcknowledged),
//    FixedLengthFramer, 1-Byte LengthPrefix, StreamAssembler, and Pool HealthCheck
// =============================================================================

func TestRemoteMsgCancelCooperativeServerHandlerCancellation(t *testing.T) {
	sCfg := DefaultServerConfig()
	sCfg.MaxInFlightPerConn = 1 // Deliberately 1 worker slot to prove inline MsgCancel unblocks a saturated slot!
	srv, err := NewServer(sCfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	handlerEntered := make(chan struct{})
	handlerCancelled := make(chan error, 1)
	srv.Router().Route("BLOCKING.TASK", func(ctx *Context) error {
		close(handlerEntered)
		<-ctx.Context().Done()
		handlerCancelled <- ctx.Context().Err()
		return nil
	})
	srv.Router().Route("FAST.PING", func(ctx *Context) error {
		return ctx.ReplyString(200, "fast-ok")
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	cCfg := DefaultClientConfig(ln.Addr().String())
	cCfg.PoolMaxActive = 1
	client, err := NewClient(cCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	callCtx, callCancel := context.WithCancel(ctx)
	callDone := make(chan error, 1)
	go func() {
		_, err := client.Call(callCtx, Request{Route: "BLOCKING.TASK"})
		callDone <- err
	}()

	<-handlerEntered
	// Cancel the client's request context; client sends MsgCancel over the wire!
	callCancel()

	select {
	case cErr := <-callDone:
		if !errors.Is(cErr, ErrCancelled) {
			t.Fatalf("expected ErrCancelled from client.Call, got %v", cErr)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for client.Call cancellation")
	}

	select {
	case srvCtxErr := <-handlerCancelled:
		if !errors.Is(srvCtxErr, context.Canceled) {
			t.Fatalf("expected server handler context to be Canceled via MsgCancel, got %v", srvCtxErr)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for server handler to receive MsgCancel")
	}

	// Because BLOCKING.TASK exited immediately on MsgCancel, the single worker slot (MaxInFlightPerConn=1)
	// is now free for FAST.PING on the exact same connection!
	resp, err := client.Call(ctx, Request{Route: "FAST.PING"})
	if err != nil || string(resp.Payload) != "fast-ok" {
		t.Fatalf("expected FAST.PING to succeed after MsgCancel freed slot, got resp=%v err=%v", resp, err)
	}
	if client.Metrics().Snapshot().RemoteCancelsSent == 0 || srv.Metrics().Snapshot().RemoteCancelsReceived == 0 {
		t.Fatalf("expected RemoteCancelsSent > 0 and RemoteCancelsReceived > 0")
	}
}

func TestProtocolAckStageRemoteAcknowledgedAndSendWithAck(t *testing.T) {
	sCfg := DefaultServerConfig()
	srv, err := NewServer(sCfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	var auditReceived atomic.Int32
	srv.Router().Route("AUDIT.EVENT", func(ctx *Context) error {
		auditReceived.Add(1)
		return nil
	})
	srv.Router().Route("SLOW.ACKED", func(ctx *Context) error {
		select {
		case <-time.After(200 * time.Millisecond):
			return ctx.ReplyString(200, "done")
		case <-ctx.Context().Done():
			return ctx.Context().Err()
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	client, err := NewClient(DefaultClientConfig(ln.Addr().String()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	// 1. Verify SendWithAck waits for protocol-level MsgAck and reports StageRemoteAcknowledged.
	ackResp, err := client.SendWithAck(ctx, Request{
		Route:   "AUDIT.EVENT",
		Payload: []byte(`{"action":"login"}`),
	})
	if err != nil {
		t.Fatalf("SendWithAck: %v", err)
	}
	if ackResp.Stage != StageRemoteAcknowledged {
		t.Fatalf("expected StageRemoteAcknowledged, got %s", ackResp.Stage)
	}

	// 2. Verify Call with AckRequired=true reports StageRemoteAcknowledged if timeout occurs after MsgAck.
	shortCtx, shortCancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer shortCancel()
	_, err = client.Call(shortCtx, Request{
		Route:       "SLOW.ACKED",
		AckRequired: true,
	})
	var te *TCPError
	if !errors.As(err, &te) || te.Stage != StageRemoteAcknowledged {
		t.Fatalf("expected TCPError with StageRemoteAcknowledged after protocol MsgAck, got %v", err)
	}
	if srv.Metrics().Snapshot().AcksSent < 2 || client.Metrics().Snapshot().AcksReceived < 2 {
		t.Fatalf("expected AcksSent >= 2 and AcksReceived >= 2")
	}
}

func TestFixedLengthFramer1ByteLengthPrefixAndStreamAssembler(t *testing.T) {
	t.Run("FixedLengthFramer_And_1ByteLengthPrefixedFramer", func(t *testing.T) {
		flf := NewFixedLengthFramer(8)
		var buf bytes.Buffer
		if err := flf.WriteFrame(&buf, []byte("SHORT")); !errors.Is(err, ErrInvalidLength) {
			t.Fatalf("expected ErrInvalidLength on wrong fixed frame length, got %v", err)
		}
		if err := flf.WriteFrame(&buf, []byte("12345678")); err != nil {
			t.Fatalf("FixedLengthFramer.WriteFrame: %v", err)
		}
		br := bufio.NewReader(&tricklingReader{data: buf.Bytes(), chunk: 2})
		got, err := flf.ReadFrame(br, 64)
		if err != nil || string(got) != "12345678" {
			t.Fatalf("FixedLengthFramer.ReadFrame: got=%q err=%v", string(got), err)
		}
		// Truncated fixed-length record at EOF must return ErrTruncatedFrame.
		brTrunc := bufio.NewReader(bytes.NewReader([]byte("1234")))
		if _, err := flf.ReadFrame(brTrunc, 64); !errors.Is(err, ErrTruncatedFrame) {
			t.Fatalf("expected ErrTruncatedFrame on partial fixed record, got %v", err)
		}

		// 1-byte LengthPrefixedFramer.
		lpf1 := NewLengthPrefixedFramer(1)
		var buf1 bytes.Buffer
		if err := lpf1.WriteFrame(&buf1, []byte("hello-1byte")); err != nil {
			t.Fatalf("lpf1.WriteFrame: %v", err)
		}
		got1, err := lpf1.ReadFrame(bufio.NewReader(&buf1), 255)
		if err != nil || string(got1) != "hello-1byte" {
			t.Fatalf("lpf1.ReadFrame: got=%q err=%v", string(got1), err)
		}
	})

	t.Run("StreamAssembler_And_BidirectionalServerSendStream", func(t *testing.T) {
		assembler := NewStreamAssembler(16, 64<<10, time.Minute)
		sCfg := DefaultServerConfig()
		srv, err := NewServer(sCfg)
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		_ = srv.Router().Use(StreamAssemblerMiddleware(assembler))

		reassembledCh := make(chan []byte, 1)
		srv.Router().Route("BLOB.UPLOAD", func(ctx *Context) error {
			reassembledCh <- append([]byte(nil), ctx.Envelope.Payload...)
			return nil
		})
		srv.Router().Route("BLOB.DOWNLOAD", func(ctx *Context) error {
			data := bytes.Repeat([]byte("D"), 48<<10)
			if _, err := ctx.Conn.SendStream(ctx.Context(), "BLOB.STREAM", bytes.NewReader(data), 12<<10); err != nil {
				return err
			}
			return ctx.ReplyString(200, "stream-dispatched")
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		go func() { _ = srv.Serve(ctx, ln) }()
		defer func() {
			shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer shCancel()
			_ = srv.Shutdown(shCtx)
		}()

		clientAssembler := NewStreamAssembler(8, 64<<10, time.Minute)
		clientReassembled := make(chan []byte, 1)
		cCfg := DefaultClientConfig(ln.Addr().String())
		cCfg.StreamHandler = func(env *Envelope) {
			if full, done, err := clientAssembler.ProcessChunk(1, env); err == nil && done {
				clientReassembled <- full.Payload
			}
		}
		client, err := NewClient(cCfg)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		defer client.Close()

		// 1. Client streams 40 KiB in 8 KiB chunks to server's StreamAssemblerMiddleware.
		uploadPayload := bytes.Repeat([]byte("U"), 40<<10)
		if _, err := client.SendStream(ctx, "BLOB.UPLOAD", bytes.NewReader(uploadPayload), 8<<10); err != nil {
			t.Fatalf("client.SendStream: %v", err)
		}
		select {
		case got := <-reassembledCh:
			if !bytes.Equal(got, uploadPayload) {
				t.Fatalf("reassembled upload mismatch: got %d bytes, want %d bytes", len(got), len(uploadPayload))
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for server StreamAssemblerMiddleware")
		}

		// 2. Server streams 48 KiB in 12 KiB chunks to client's StreamHandler + StreamAssembler.
		if _, err := client.Call(ctx, Request{Route: "BLOB.DOWNLOAD"}); err != nil {
			t.Fatalf("BLOB.DOWNLOAD: %v", err)
		}
		select {
		case gotDown := <-clientReassembled:
			if len(gotDown) != 48<<10 {
				t.Fatalf("reassembled download size mismatch: got %d, want %d", len(gotDown), 48<<10)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for client StreamAssembler")
		}

		// 3. Verify StreamAssembler rejects streams exceeding maxStreamBytes and out-of-order sequences.
		smallSA := NewStreamAssembler(4, 16, time.Minute)
		_, _, err = smallSA.ProcessChunk(1, &Envelope{StreamID: 7, CorrelationID: 1, Type: MsgStreamChunk, Payload: make([]byte, 32)})
		if !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge when exceeding maxStreamBytes, got %v", err)
		}
		_, _, _ = smallSA.ProcessChunk(1, &Envelope{StreamID: 8, CorrelationID: 1, Type: MsgStreamChunk, Payload: []byte("ok")})
		_, _, err = smallSA.ProcessChunk(1, &Envelope{StreamID: 8, CorrelationID: 3, Type: MsgStreamChunk, Payload: []byte("gap")})
		if !errors.Is(err, ErrMalformedFrame) {
			t.Fatalf("expected ErrMalformedFrame on out-of-order chunk sequence, got %v", err)
		}
	})
}

func TestClientPoolHealthCheckAndCleanupIdleConnections(t *testing.T) {
	sCfg := DefaultServerConfig()
	srv, err := NewServer(sCfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Router().Route("PING", func(ctx *Context) error {
		return ctx.ReplyString(200, "PONG")
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	var failNextHealthCheck atomic.Bool
	cCfg := DefaultClientConfig(ln.Addr().String())
	cCfg.Framer = NewLineFramer('\n')
	cCfg.PoolMaxIdleTime = 30 * time.Millisecond
	cCfg.HealthCheck = func(_ context.Context, _ *ClientConn) error {
		if failNextHealthCheck.Load() {
			return errors.New("health check rejected idle connection")
		}
		return nil
	}
	client, err := NewClient(cCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	cc1, err := client.AcquireExclusive(ctx)
	if err != nil {
		t.Fatalf("AcquireExclusive 1: %v", err)
	}
	gen1 := cc1.Generation()
	cc1.Release()

	// Reject cc1 via HealthCheck on next checkout -> must dial fresh generation!
	failNextHealthCheck.Store(true)
	cc2, err := client.AcquireExclusive(ctx)
	if err != nil {
		t.Fatalf("AcquireExclusive 2: %v", err)
	}
	if cc2.Generation() == gen1 {
		t.Fatalf("expected HealthCheck failure to evict gen %d and dial new connection", gen1)
	}
	cc2.Release()

	// Wait past PoolMaxIdleTime (30ms) and verify CleanupIdleConnections evicts the idle connection.
	time.Sleep(45 * time.Millisecond)
	if evicted := client.CleanupIdleConnections(); evicted != 1 {
		t.Fatalf("expected CleanupIdleConnections to evict 1 expired connection, got %d", evicted)
	}
}


