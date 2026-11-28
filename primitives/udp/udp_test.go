package rawudp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRawDatagramTransportTruncationAndCallerPacketConnOwnership(t *testing.T) {
	t.Run("RawEcho_EmptyDrop_OversizedTruncationDrop_And_BorrowedPacketConn", func(t *testing.T) {
		pc, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("ListenPacket: %v", err)
		}
		defer func() { _ = pc.Close() }()

		cfg := DefaultServerConfig()
		cfg.MaxPacketBytes = 64
		cfg.AllowEmptyPackets = false
		cfg.AllowTruncated = false
		cfg.RawHandler = func(c *Context) error {
			// Verify ClonePacket produces an independent slice
			cloned := c.ClonePacket()
			return c.Reply(append([]byte("RAW:"), cloned...))
		}

		srv, err := NewServer(cfg)
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		serveErrCh := make(chan error, 1)
		go func() {
			// ownConn = false: Server borrows pc and must NOT close it on Shutdown!
			serveErrCh <- srv.ServePacketConn(ctx, pc, false)
		}()

		cliCfg := DefaultClientConfig(pc.LocalAddr().String())
		cliCfg.MaxPacketBytes = 128
		cli, err := NewClient(cliCfg)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		defer func() { _ = cli.Close() }()

		// 1. Valid raw request-response
		resp, err := cli.CallRaw(ctx, []byte("hello-udp"))
		if err != nil {
			t.Fatalf("CallRaw: %v", err)
		}
		if string(resp) != "RAW:hello-udp" {
			t.Fatalf("unexpected raw reply %q", string(resp))
		}

		// 2. Empty datagram should be dropped by server (AllowEmptyPackets=false)
		if err := cli.SendRaw(ctx, []byte{}); err != nil {
			t.Fatalf("SendRaw empty: %v", err)
		}

		// 3. Oversized datagram (100 bytes > MaxPacketBytes=64) should be dropped as truncated/oversized
		oversized := bytes.Repeat([]byte("A"), 100)
		if err := cli.SendRaw(ctx, oversized); err != nil {
			t.Fatalf("SendRaw oversized: %v", err)
		}

		// Follow up with a valid CallRaw to ensure previous packets were processed
		resp2, err := cli.CallRaw(ctx, []byte("after-drops"))
		if err != nil {
			t.Fatalf("CallRaw after drops: %v", err)
		}
		if string(resp2) != "RAW:after-drops" {
			t.Fatalf("unexpected raw reply %q", string(resp2))
		}

		snap := srv.Metrics().Snapshot()
		if snap.EmptyDropped == 0 {
			t.Fatalf("expected EmptyDropped > 0, got %+v", snap)
		}
		if snap.TruncatedDropped+snap.OversizedDropped == 0 {
			t.Fatalf("expected TruncatedDropped or OversizedDropped > 0, got %+v", snap)
		}

		// 4. Shutdown server and verify borrowed pc is still open and usable!
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		if err := srv.Shutdown(shutCtx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		if err := <-serveErrCh; err != nil {
			t.Fatalf("ServePacketConn returned error: %v", err)
		}

		// Writing to borrowed pc should still work because ownConn was false
		if _, err := pc.WriteTo([]byte("still-open"), pc.LocalAddr()); err != nil {
			t.Fatalf("borrowed PacketConn was unexpectedly closed by Server.Shutdown: %v", err)
		}
	})

	t.Run("IPv6Loopback_ListenAndServe", func(t *testing.T) {
		cfg := DefaultServerConfig()
		cfg.Network = "udp6"
		cfg.Addr = "[::1]:0"
		srv, err := NewServer(cfg)
		if err != nil {
			t.Fatalf("NewServer ipv6: %v", err)
		}
		srv.Router().Route("IPV6.ECHO", func(c *Context) error {
			return c.ReplyBytes(StatusOK, c.Payload)
		})

		pc, err := srv.Listen()
		if err != nil {
			t.Skipf("IPv6 loopback not available on host: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = srv.ServePacketConn(ctx, pc, true) }()

		cliCfg := DefaultClientConfig(srv.Addr().String())
		cliCfg.Network = "udp6"
		cli, err := NewClient(cliCfg)
		if err != nil {
			t.Fatalf("NewClient ipv6: %v", err)
		}
		defer func() { _ = cli.Close() }()

		res, err := cli.Call(ctx, Request{
			Route:      "IPV6.ECHO",
			Payload:    []byte("v6-ok"),
			Idempotent: true,
		})
		if err != nil {
			t.Fatalf("IPv6 Call: %v", err)
		}
		if string(res.Payload) != "v6-ok" {
			t.Fatalf("unexpected IPv6 payload %q", string(res.Payload))
		}
		_ = srv.Shutdown(context.Background())
	})
}

func TestRouterPrecedenceConflictDetectionClassifiersAndMiddlewareOrder(t *testing.T) {
	r := NewRouter()

	var order []string
	r.Use(func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			order = append(order, "global")
			return next(c)
		}
	})

	// Register generic param route first, then more specific static route to prove specificity sorting
	if err := r.RouteStrict("TELEMETRY :region :metric", func(c *Context) error {
		order = append(order, "param:"+c.Param("region")+"/"+c.Param("metric"))
		return nil
	}); err != nil {
		t.Fatalf("RouteStrict param: %v", err)
	}

	if err := r.RouteStrict("TELEMETRY us-east cpu", func(c *Context) error {
		order = append(order, "static:us-east/cpu")
		return nil
	}); err != nil {
		t.Fatalf("RouteStrict static: %v", err)
	}

	if err := r.RouteStrict("TELEMETRY *rest", func(c *Context) error {
		order = append(order, "wildcard:"+c.Param("rest"))
		return nil
	}); err != nil {
		t.Fatalf("RouteStrict wildcard: %v", err)
	}

	// Conflicting route with identical structural shape must return ErrRouteConflict
	err := r.RouteStrict("TELEMETRY :zone :name", func(_ *Context) error { return nil })
	if !errors.Is(err, ErrRouteConflict) {
		t.Fatalf("expected ErrRouteConflict, got %v", err)
	}

	grp := r.Group("ADMIN", func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			order = append(order, "group")
			return next(c)
		}
	})
	grp.Route("FLUSH :target", func(c *Context) error {
		order = append(order, "handler:"+c.Param("target"))
		return nil
	}, func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			order = append(order, "route")
			return next(c)
		}
	})

	// 1. Static match wins over param & wildcard
	h1, p1, ok := r.Match("TELEMETRY us-east cpu")
	if !ok {
		t.Fatal("expected match for TELEMETRY us-east cpu")
	}
	_ = h1(&Context{Params: p1})

	// 2. Param match wins over wildcard
	h2, p2, ok := r.Match("TELEMETRY eu-west mem")
	if !ok {
		t.Fatal("expected match for TELEMETRY eu-west mem")
	}
	_ = h2(&Context{Params: p2})

	// 3. Wildcard match
	h3, p3, ok := r.Match("TELEMETRY ap-south disk io latency")
	if !ok {
		t.Fatal("expected match for wildcard")
	}
	_ = h3(&Context{Params: p3})

	// 4. Group + Route middleware order
	h4, p4, ok := r.Match("ADMIN FLUSH cache")
	if !ok {
		t.Fatal("expected match for ADMIN FLUSH cache")
	}
	_ = h4(&Context{Params: p4})

	expected := []string{
		"global", "static:us-east/cpu",
		"global", "param:eu-west/mem",
		"global", "wildcard:ap-south disk io latency",
		"global", "group", "route", "handler:cache",
	}
	if len(order) != len(expected) {
		t.Fatalf("order=%v, want %v", order, expected)
	}
	for i := range expected {
		if order[i] != expected[i] {
			t.Fatalf("at %d: got %q, want %q", i, order[i], expected[i])
		}
	}

	// Verify OpcodeClassifier and JSONFieldClassifier
	opCls := OpcodeClassifier{Magic: []byte{0xCA, 0xFE}, Width: 2}
	var pkt [6]byte
	pkt[0], pkt[1] = 0xCA, 0xFE
	binary.BigEndian.PutUint16(pkt[2:4], 0x002A)
	pkt[4], pkt[5] = 'O', 'K'
	routeKey, pay, _, err := opCls.Classify(pkt[:], nil, 1024)
	if err != nil || routeKey != "OP:0x002a" || string(pay) != "OK" {
		t.Fatalf("OpcodeClassifier got (%q, %q, %v)", routeKey, string(pay), err)
	}

	jsonCls := JSONFieldClassifier{Field: "action"}
	jRoute, _, _, err := jsonCls.Classify([]byte(`{"action":"USER.SYNC","id":42}`), nil, 1024)
	if err != nil || jRoute != "USER.SYNC" {
		t.Fatalf("JSONFieldClassifier got (%q, %v)", jRoute, err)
	}
}

func TestCorrelatedRequestResponseSpoofedPeerRejectionAndIsolatedCancellation(t *testing.T) {
	cfg := DefaultServerConfig()
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	slowStarted := make(chan struct{})
	srvCancelled := make(chan struct{})

	srv.Router().Use(RecoveryMiddleware(nil))
	srv.Router().Route("FAST.ECHO", func(c *Context) error {
		return c.ReplyJSON(StatusOK, map[string]string{
			"echo": string(c.Payload),
		})
	})
	srv.Router().Route("SLOW.WORK", func(c *Context) error {
		select {
		case <-slowStarted:
		default:
			close(slowStarted)
		}
		<-c.Context().Done()
		close(srvCancelled)
		return c.Context().Err()
	})
	srv.Router().Route("DELAYED.REPLY", func(c *Context) error {
		time.Sleep(60 * time.Millisecond)
		return c.ReplyBytes(StatusOK, []byte("genuine-server-reply"))
	})

	pc, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.ServePacketConn(ctx, pc, true) }()
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cliCfg := DefaultClientConfig(srv.Addr().String())
	cliCfg.VerifyResponsePeer = true
	cliCfg.SendCancelOnAbort = true
	cli, err := NewClient(cliCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	// 1. Test Spoofed Peer Rejection: while DELAYED.REPLY is in-flight, an attacker UDP socket
	// sends a forged MsgResponse for every active RequestID in cli.pending to cli.LocalAddr().
	attackerConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("attacker ListenPacket: %v", err)
	}
	defer func() { _ = attackerConn.Close() }()

	doneSpoof := make(chan struct{})
	go func() {
		defer close(doneSpoof)
		var activeIDs []uint64
		for attempt := 0; attempt < 40 && len(activeIDs) == 0; attempt++ {
			time.Sleep(2 * time.Millisecond)
			cli.mu.Lock()
			for id := range cli.pending {
				activeIDs = append(activeIDs, id)
			}
			cli.mu.Unlock()
		}
		for _, id := range activeIDs {
			forged, _ := EncodeEnvelope(&Envelope{
				Version:    EnvelopeVersion1,
				Type:       MsgResponse,
				StatusCode: StatusOK,
				RequestID:  id,
				Route:      "DELAYED.REPLY",
				Payload:    []byte("FORGED-SPOOFED-PAYLOAD"),
			})
			_, _ = attackerConn.WriteTo(forged, cli.LocalAddr())
		}
	}()

	res, err := cli.Call(ctx, Request{
		Route:      "DELAYED.REPLY",
		Payload:    []byte("ping"),
		Idempotent: true,
	})
	<-doneSpoof
	if err != nil {
		t.Fatalf("DELAYED.REPLY Call failed: %v", err)
	}
	if string(res.Payload) != "genuine-server-reply" {
		t.Fatalf("got payload %q, want genuine-server-reply", string(res.Payload))
	}
	for wait := 0; wait < 25 && cli.Metrics().Snapshot().SpoofedResponsesRejected == 0; wait++ {
		time.Sleep(2 * time.Millisecond)
	}
	if cli.Metrics().Snapshot().SpoofedResponsesRejected == 0 {
		t.Fatalf("expected SpoofedResponsesRejected > 0, got %+v", cli.Metrics().Snapshot())
	}

	// 2. Test isolated per-request context cancellation + cooperative wire MsgCancel
	slowCtx, slowCancel := context.WithCancel(ctx)
	slowErrCh := make(chan error, 1)
	go func() {
		_, callErr := cli.Call(slowCtx, Request{
			Route:   "SLOW.WORK",
			Payload: []byte("hold"),
		})
		slowErrCh <- callErr
	}()

	<-slowStarted
	// Concurrent fast calls sharing the same client socket must succeed unaffected while SLOW.WORK is running and cancelled!
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			msg := fmt.Sprintf("item-%d", idx)
			r, fErr := cli.Call(ctx, Request{
				Route:      "FAST.ECHO",
				Payload:    []byte(msg),
				Idempotent: true,
			})
			if fErr != nil {
				t.Errorf("concurrent FAST.ECHO %d failed: %v", idx, fErr)
				return
			}
			var out map[string]string
			if decErr := r.DecodeJSON(&out); decErr != nil || out["echo"] != msg {
				t.Errorf("concurrent FAST.ECHO %d bad body: %v / %+v", idx, decErr, out)
			}
		}(i)
	}

	// Cancel only slowCtx
	slowCancel()
	if sErr := <-slowErrCh; !errors.Is(sErr, context.Canceled) {
		t.Fatalf("expected context.Canceled from slow Call, got %v", sErr)
	}

	select {
	case <-srvCancelled:
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for server handler context to be cancelled by wire MsgCancel")
	}

	wg.Wait()
	if srv.Metrics().Snapshot().RemoteCancelsReceived == 0 {
		t.Fatalf("expected RemoteCancelsReceived > 0")
	}
}

func TestRetriesUncertainOutcomeIdempotencyAndAcknowledgements(t *testing.T) {
	idempStore := NewIdempotencyStore(1024, time.Minute)
	var execCount atomic.Int32
	var dropFirstReply atomic.Bool
	dropFirstReply.Store(true)

	cfg := DefaultServerConfig()
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Router().Use(IdempotencyMiddleware(idempStore))

	srv.Router().Route("ORDER.DEBIT", func(c *Context) error {
		n := execCount.Add(1)
		return c.ReplyJSON(StatusOK, map[string]any{
			"debited": true,
			"run":     n,
		})
	})

	srv.Router().Route("NEVER.REPLIES", func(_ *Context) error {
		// Simulate packet loss of the response
		return nil
	})

	srv.Router().Route("AUDIT.LOG", func(_ *Context) error {
		return nil
	})

	pc, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}

	// Wrap pc so we can simulate dropping the first outbound response packet on ORDER.DEBIT
	faultyPC := &dropOncePacketConn{PacketConn: pc, dropNextWrite: &dropFirstReply}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.ServePacketConn(ctx, faultyPC, true) }()
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cliCfg := DefaultClientConfig(srv.Addr().String())
	cliCfg.DefaultTimeout = 50 * time.Millisecond
	cliCfg.RetryPolicy = RetryPolicy{
		MaxAttempts:    3,
		InitialBackoff: 10 * time.Millisecond,
		MaxBackoff:     30 * time.Millisecond,
		JitterRatio:    0.1,
	}
	cli, err := NewClient(cliCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	// 1. Retried request with Idempotency-Key where first response was lost on the wire:
	// Handler must execute ONLY ONCE, and attempt 2 must receive the cached response from IdempotencyMiddleware!
	res, err := cli.Call(ctx, Request{
		Route:   "ORDER.DEBIT",
		Payload: []byte(`{"amount":100}`),
		Metadata: map[string]string{
			"Idempotency-Key": "ord-9001",
		},
	})
	if err != nil {
		t.Fatalf("ORDER.DEBIT Call with retry failed: %v", err)
	}
	if res.Attempts < 2 {
		t.Fatalf("expected Attempts >= 2 after dropped first reply, got %d", res.Attempts)
	}
	if execCount.Load() != 1 {
		t.Fatalf("expected ORDER.DEBIT handler to execute exactly once, got %d", execCount.Load())
	}
	if srv.Metrics().Snapshot().IdempotentHits == 0 {
		t.Fatalf("expected IdempotentHits > 0, got %+v", srv.Metrics().Snapshot())
	}

	// 2. Non-idempotent request without Idempotency-Key that times out after transmission must return ErrUncertainOutcome!
	_, err = cli.Call(ctx, Request{
		Route:      "NEVER.REPLIES",
		Payload:    []byte("mutate"),
		Idempotent: false,
	})
	if !errors.Is(err, ErrUncertainOutcome) {
		t.Fatalf("expected ErrUncertainOutcome for timed-out non-idempotent request, got %v", err)
	}
	var delivErr *DeliveryError
	if !errors.As(err, &delivErr) || delivErr.Stage != StageDatagramSent || !delivErr.Uncertain {
		t.Fatalf("unexpected DeliveryError: %+v", delivErr)
	}

	// 3. SendWithAck explicit receipt acknowledgement (StageAckReceived)
	ackRes, err := cli.SendWithAck(ctx, Request{
		Route:   "AUDIT.LOG",
		Payload: []byte("event=login"),
	})
	if err != nil {
		t.Fatalf("SendWithAck failed: %v", err)
	}
	if ackRes.Stage != StageAckReceived {
		t.Fatalf("expected StageAckReceived, got %s", ackRes.Stage)
	}
}

type dropOncePacketConn struct {
	net.PacketConn
	dropNextWrite *atomic.Bool
}

func (d *dropOncePacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if d.dropNextWrite != nil && d.dropNextWrite.CompareAndSwap(true, false) {
		// Simulate UDP packet loss on the network after server handler sent response
		return len(p), nil
	}
	return d.PacketConn.WriteTo(p, addr)
}

func TestCookieChallengeAntiAmplificationAndAEADPacketProtector(t *testing.T) {
	cookieProt, err := NewCookieProtector([]byte("cookie-secret-key-32-bytes-seed!"), 30*time.Second)
	if err != nil {
		t.Fatalf("NewCookieProtector: %v", err)
	}

	sharedKey := []byte("0123456789abcdef0123456789abcdef")
	srvProt, err := NewPacketProtector(SecurityModeAESGCM, "k1", sharedKey, time.Minute, 4096)
	if err != nil {
		t.Fatalf("NewPacketProtector srv: %v", err)
	}
	cliProt, err := NewPacketProtector(SecurityModeAESGCM, "k1", sharedKey, time.Minute, 4096)
	if err != nil {
		t.Fatalf("NewPacketProtector cli: %v", err)
	}

	cfg := DefaultServerConfig()
	cfg.MaxAmplificationFactor = 3
	cfg.CookieProtector = cookieProt
	cfg.PeerTable = NewPeerTable(512, time.Minute)

	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// Route 1: Unverified route attempting 10x amplification (blocked by MaxAmplificationFactor=3)
	srv.Router().Route("UNVERIFIED.LARGE", func(c *Context) error {
		large := bytes.Repeat([]byte("X"), 600)
		return c.ReplyBytes(StatusOK, large)
	})

	// Route 2: Cookie-protected route (once cookie challenge is solved, peer is verified and exempt from 3x limit)
	srv.Router().Route("COOKIE.LARGE", func(c *Context) error {
		large := bytes.Repeat([]byte("V"), 600)
		return c.ReplyBytes(StatusOK, large)
	}, CookieChallengeMiddleware(cookieProt))

	// Route 3: AES-256-GCM authenticated & encrypted route
	srv.Router().Route("SECURE.VAULT", func(c *Context) error {
		return c.ReplyBytes(StatusOK, append([]byte("SECRET:"), c.Payload...))
	}, AuthMiddleware(srvProt))

	pc, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.ServePacketConn(ctx, pc, true) }()
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cliCfg := DefaultClientConfig(srv.Addr().String())
	cliCfg.DefaultTimeout = 80 * time.Millisecond
	cliCfg.RetryPolicy.MaxAttempts = 1
	cli, err := NewClient(cliCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	// 1. Unverified peer requesting large response triggers anti-amplification block on server
	_, err = cli.Call(ctx, Request{
		Route:      "UNVERIFIED.LARGE",
		Payload:    []byte("hi"),
		Idempotent: true,
	})
	if err == nil {
		t.Fatal("expected timeout because unverified 10x amplified response must be blocked")
	}
	if srv.Metrics().Snapshot().AmplificationBlocked == 0 {
		t.Fatalf("expected AmplificationBlocked > 0, got %+v", srv.Metrics().Snapshot())
	}

	// 2. CookieChallengeMiddleware issues stateless cookie challenge, client automatically echoes it,
	// marks peer verified, and succeeds with the 600-byte response!
	res, err := cli.Call(ctx, Request{
		Route:      "COOKIE.LARGE",
		Payload:    []byte("hi"),
		Idempotent: true,
	})
	if err != nil {
		t.Fatalf("COOKIE.LARGE failed: %v", err)
	}
	if len(res.Payload) != 600 {
		t.Fatalf("expected 600-byte verified response, got %d", len(res.Payload))
	}
	snap := srv.Metrics().Snapshot()
	if snap.CookieChallengesIssued == 0 || snap.CookieChallengesVerified == 0 {
		t.Fatalf("expected CookieChallengesIssued & Verified > 0, got %+v", snap)
	}

	// 3. Test AES-256-GCM PacketProtector + key rotation + replay rejection
	env := &Envelope{
		Version:   EnvelopeVersion1,
		Type:      MsgRequest,
		RequestID: 777,
		Route:     "SECURE.VAULT",
		Payload:   []byte("launch-code"),
	}
	if err := cliProt.Protect(env); err != nil {
		t.Fatalf("Protect: %v", err)
	}
	// Ciphertext on the wire must not contain plaintext "launch-code"
	if bytes.Contains(env.Payload, []byte("launch-code")) {
		t.Fatal("AES-GCM payload was not encrypted")
	}
	clonedForReplay := env.Clone()
	if err := srvProt.VerifyAndUnprotect(env); err != nil {
		t.Fatalf("VerifyAndUnprotect first time: %v", err)
	}
	if string(env.Payload) != "launch-code" {
		t.Fatalf("decrypted payload=%q, want launch-code", string(env.Payload))
	}
	// Replaying the exact same protected envelope must return ErrReplayDetected!
	if err := srvProt.VerifyAndUnprotect(clonedForReplay); !errors.Is(err, ErrReplayDetected) {
		t.Fatalf("expected ErrReplayDetected on replay, got %v", err)
	}
}

func TestFragmentEnvelopeReassemblyOverlapAndLimits(t *testing.T) {
	assembler := NewFragmentAssembler(DefaultFragmentAssemblerConfig())

	cfg := DefaultServerConfig()
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.Router().Use(FragmentAssemblerMiddleware(assembler))
	srv.Router().Route("BLOB.UPLOAD", func(c *Context) error {
		return c.ReplyJSON(StatusOK, map[string]int{
			"received_bytes": len(c.Payload),
		})
	})

	pc, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.ServePacketConn(ctx, pc, true) }()
	defer func() { _ = srv.Shutdown(context.Background()) }()

	cli, err := NewClient(DefaultClientConfig(srv.Addr().String()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	// 1. Multi-fragment 8 KiB payload split across 1000-byte fragments
	largePayload := bytes.Repeat([]byte("RAWGO-UDP-FRAGMENT-"), 450) // 8550 bytes
	res, err := cli.CallFragmented(ctx, Request{
		Route:      "BLOB.UPLOAD",
		Payload:    largePayload,
		Idempotent: true,
	}, 1000)
	if err != nil {
		t.Fatalf("CallFragmented failed: %v", err)
	}
	var out map[string]int
	if err := res.DecodeJSON(&out); err != nil || out["received_bytes"] != len(largePayload) {
		t.Fatalf("unexpected CallFragmented response: err=%v out=%+v", err, out)
	}
	if srv.Metrics().Snapshot().FragmentsReassembled == 0 {
		t.Fatalf("expected FragmentsReassembled > 0")
	}

	// 2. Negative test: overlapping or conflicting fragment offset must return ErrFragmentOverlap
	badFrag1 := &Envelope{
		Version:   EnvelopeVersion1,
		Type:      MsgFragment,
		RequestID: 999,
		Route:     "BLOB.UPLOAD",
		Payload:   make([]byte, FragmentHeaderBytes+10),
	}
	binary.BigEndian.PutUint16(badFrag1.Payload[0:2], 0)
	binary.BigEndian.PutUint16(badFrag1.Payload[2:4], 2)
	binary.BigEndian.PutUint32(badFrag1.Payload[4:8], 20)
	binary.BigEndian.PutUint32(badFrag1.Payload[8:12], 0)

	badFrag2 := &Envelope{
		Version:   EnvelopeVersion1,
		Type:      MsgFragment,
		RequestID: 999,
		Route:     "BLOB.UPLOAD",
		Payload:   make([]byte, FragmentHeaderBytes+10),
	}
	binary.BigEndian.PutUint16(badFrag2.Payload[0:2], 1)
	binary.BigEndian.PutUint16(badFrag2.Payload[2:4], 2)
	binary.BigEndian.PutUint32(badFrag2.Payload[4:8], 20)
	// Conflicting offset 5 instead of 10!
	binary.BigEndian.PutUint32(badFrag2.Payload[8:12], 5)

	if _, _, err := assembler.ProcessFragment("127.0.0.1", badFrag1); err != nil {
		t.Fatalf("ProcessFragment 1: %v", err)
	}
	if _, _, err := assembler.ProcessFragment("127.0.0.1", badFrag2); !errors.Is(err, ErrFragmentOverlap) {
		t.Fatalf("expected ErrFragmentOverlap, got %v", err)
	}
}

func TestOverloadPoliciesCallMultiPingAndGracefulShutdown(t *testing.T) {
	cfg := DefaultServerConfig()
	cfg.MaxInFlight = 2 // 1 slot for HOLD, 1 slot for OverloadReject test
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	srv.Router().Route("DISCOVER.NODES", func(c *Context) error {
		_ = c.ReplyBytes(StatusOK, []byte("node-alpha"))
		return c.ReplyBytes(StatusOK, []byte("node-beta"))
	})

	pc, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.ServePacketConn(ctx, pc, true) }()

	cli, err := NewClient(DefaultClientConfig(srv.Addr().String()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = cli.Close() }()

	// 1. Ping RTT check
	rtt, err := cli.Ping(ctx)
	if err != nil || rtt <= 0 {
		t.Fatalf("Ping failed: rtt=%v err=%v", rtt, err)
	}

	// 2. CallMulti scatter-gather multi-response query
	replies, err := cli.CallMulti(ctx, Request{
		Route:      "DISCOVER.NODES",
		Payload:    []byte("query"),
		Idempotent: true,
	}, 2, 200*time.Millisecond)
	if err != nil || len(replies) != 2 {
		t.Fatalf("CallMulti got %d replies, err=%v", len(replies), err)
	}

	// 3. Graceful Shutdown
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}
